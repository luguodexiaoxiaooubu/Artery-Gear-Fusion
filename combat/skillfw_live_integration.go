package combat

import (
	"fmt"
	"google.golang.org/protobuf/proto"
	"reflect"
	"server/config"
	"server/pb"
)

// SkillFWLiveCastInput is the immutable ingress payload. Replay compares this
// before resolving today's actor, binding, turn, skill or stage queues.
type SkillFWLiveCastInput struct {
	ActorID, SkillIndex, TargetPosition int32
	ActorRef                            SkillFWActorRef
	ActorRefBound                       bool
	ForcedCasts                         []BuffCast
	Explicit, Extra                     bool
	ExtraPaysEnergy                     bool
	Override                            *CombatSkill
}

func (rt *SkillFWLiveRuntime) ActionCastKeyForActorLocked(actor SkillFWActorRef) string {
	e := rt.Engine
	return fmt.Sprintf("action:b%d:w%d:r%d:t%d:a:%d:%d:%d",
		e.BattleID, e.Wave, e.Round, e.roundStartTurnID, actor.Side, actor.Pos, actor.Gen)
}

// LiveActorRefLocked resolves an explicit fighter only when it is still the
// exact living instance stored in this battle and its generation is current.
func (rt *SkillFWLiveRuntime) LiveActorRefLocked(f *CombatFighter) (SkillFWActorRef, bool) {
	if rt == nil || rt.Engine == nil || f == nil || f.IsDead {
		return SkillFWActorRef{}, false
	}
	if rt.Engine.Players[f.Position] != f && rt.Engine.Enemies[f.Position] != f {
		return SkillFWActorRef{}, false
	}
	ref := rt.ActorLocked(f)
	resolved, ok := rt.FighterLocked(ref)
	if !ok || resolved != f || resolved.IsDead {
		return SkillFWActorRef{}, false
	}
	return ref, true
}

// Support has its own request identity and bill, not a fictitious fighter or
// CastEnvelope. It retains only results/operations, never a second battle model.
type skillFWLiveSupportResult struct {
	Action     int32
	ID         uint64
	Committed  bool
	Cost       int32
	Operations SkillFWOpSequence
	Bag        *pb.CombatRoundDataBag
	Error      int32
}
type skillFWLiveSupportState struct {
	Unit   *SupportUnit
	Action int32
}
type skillFWLiveSupportDamage struct {
	Unit   *SupportUnit
	Action int32
}
type skillFWLiveSupportPending struct {
	Unit   *SupportUnit
	Action int32
}

func (rt *SkillFWLiveRuntime) prepareSupportLocked(action int32) (*SupportUnit, int32, []SkillFWLiveOperation) {
	e := rt.Engine
	if !e.supportEnabled || len(e.supportUnits) == 0 {
		return nil, 0, nil
	}
	var unit *SupportUnit
	switch action {
	case SupportActionRecall:
		for _, u := range e.supportUnits {
			if u != nil && u.SupportType == 2 && u.Active {
				unit = u
				break
			}
		}
	case SupportActionFirepower:
		unit = e.supportUnitByTypeLocked(1)
	case SupportActionFloating:
		if u := e.supportUnitByTypeLocked(2); u != nil && !u.Active {
			unit = u
		}
	case SupportActionAssist:
		unit = e.supportUnitByTypeLocked(3)
	default:
		return nil, 0, nil
	}
	if unit == nil || unit.SkillSumID <= 0 || unit.OverviewID <= 0 {
		return nil, 0, nil
	}
	cost := int32(0)
	if action != SupportActionRecall {
		if e.supportPt < unit.SupportCheck || e.supportPt < unit.SupportCost {
			return nil, 0, nil
		}
		cost = unit.SupportCost
	}
	ops := []SkillFWLiveOperation{{Kind: SkillFWOpSupport, Data: skillFWLiveSupportState{unit, action}}}
	if action == SupportActionFirepower {
		ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpDamage, Data: skillFWLiveSupportDamage{unit, action}})
	} else {
		ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpSupport, Data: skillFWLiveSupportPending{unit, action}})
	}
	return unit, cost, ops
}

// RunSupportLocked owns Prepare -> support-pool Commit -> typed state/damage ->
// Project. A rejected preparation is pure. A duplicate never pays or attacks.
func (rt *SkillFWLiveRuntime) RunSupportLocked(key string, action int32) (*pb.CombatRoundDataBag, int32) {
	if key == "" {
		return nil, supportErrorCode
	}
	if previous, ok := rt.supportActions[key]; ok {
		if rt.trace != nil {
			state := "replayed"
			if previous.Action != action {
				state = "mismatch"
			}
			rt.traceOpen(SkillFWTraceEntry{Kind: "support", SupportID: previous.ID}).close(state, nil)
		}
		if previous.Action != action {
			return nil, supportErrorCode
		}
		if previous.Bag != nil {
			return proto.Clone(previous.Bag).(*pb.CombatRoundDataBag), previous.Error
		}
		return nil, previous.Error
	}
	id := skillFWRequestID{liveSupportRequest, key}
	if len(rt.admissionIssue(id)) != 0 {
		return nil, supportErrorCode
	}
	rt.pendingRequests = append(rt.pendingRequests, id)
	defer rt.leaveRequestLocked()
	if rt.supportActions == nil {
		rt.supportActions = make(map[string]skillFWLiveSupportResult)
	}
	rt.supportSeq++
	result := skillFWLiveSupportResult{ID: rt.supportSeq, Action: action, Error: supportErrorCode}
	var traceOp skillFWTraceScope
	if rt.trace != nil {
		request := rt.traceOpen(SkillFWTraceEntry{Kind: "support", SupportID: result.ID})
		defer func() {
			state := "completed"
			if traceOp.book != nil {
				traceOp.close("interrupted", nil)
			}
			if result.Error != int32(pb.Err_Success) {
				state = "aborted"
			}
			request.close(state, nil)
		}()
	}
	unit, cost, ops := rt.prepareSupportLocked(action)
	if unit == nil {
		rt.supportActions[key] = result
		return nil, result.Error
	}
	// Fee belongs to the battle support pool; it does not bind a player CP bill.
	rt.State.commitSupportEnergyLocked(cost)
	result.Cost = cost
	result.Committed = true
	// Energy has already been debited. If a handler unwinds, remember the
	// refusal without publishing an incomplete support bag or charging again.
	finished := false
	defer func() {
		if !finished {
			result.Bag = nil
			result.Error = supportErrorCode
			rt.supportActions[key] = result
		}
	}()
	e := rt.Engine
	for _, op := range ops {
		entry := rt.recordOpLocked(&result.Operations, op)
		if rt.trace != nil {
			traceOp = rt.traceOpen(SkillFWTraceEntry{Kind: "operation", SupportID: result.ID, InvocationID: entry.InvocationID, Effect: entry.Effect, Operation: op.Kind})
		}
		switch step := op.Data.(type) {
		case skillFWLiveSupportState:
			if step.Action == SupportActionRecall {
				step.Unit.Active = false
			} else if step.Unit.SupportType == 2 {
				step.Unit.Active = true
			}
			e.applySupportStateChangeLocked(step.Unit, step.Action)
		case skillFWLiveSupportDamage:
			result.Bag = e.buildSupportFirepowerBagLocked(step.Unit, step.Action)
		case skillFWLiveSupportPending:
			next := &pendingSupportAction{unit: step.Unit, action: step.Action}
			// 连续空行动可能攒满下一次入场所需的战术点。异位退场不能丢；
			// 同位重入则合并为新入场，避免 SPSKILL 把刚 PREPARE 的支援关掉。
			if old := e.pendingSupport; old.automaticExit() && old.unit != nil && old.unit.Pos != step.Unit.Pos {
				next.priorExit = old
			}
			e.pendingSupport = next
		}
		if rt.trace != nil {
			traceOp.close("completed", nil)
			traceOp = skillFWTraceScope{}
		}
	}
	result.Error = int32(pb.Err_Success)
	if result.Bag != nil {
		result.Bag = proto.Clone(result.Bag).(*pb.CombatRoundDataBag)
	}
	rt.supportActions[key] = result
	finished = true
	if result.Bag != nil {
		return proto.Clone(result.Bag).(*pb.CombatRoundDataBag), result.Error
	}
	return nil, result.Error
}

func (s *SkillFWLiveState) commitSupportEnergyLocked(amount int32) {
	e := s.Runtime.Engine
	before := e.supportPt
	e.supportPt -= amount
	e.observeSupportLocked("cost", before)
	s.commandSeq++
	s.nextSnapshot()
}

type skillFWLiveProgramKey struct {
	Actor SkillFWActorRef
	Slot  int32
}
type skillFWLiveProgram struct {
	Skill     CombatSkill
	Source    *CombatSkill // identifies a binding change; never used for rule values
	Slot      int32
	SkillKey  SkillFWSkillKey
	EventMask uint16
	Binding   SkillFWFinalBinding
}

const (
	skillAllEventBitHit uint16 = 1 << iota
	skillAllEventBitTurnStart
	skillAllEventBitTurnEnd
	skillAllEventBitAfterCast
	skillAllEventBitDeath
	skillAllEventBitBattleStart
	skillAllEventBitWaveStart
	skillAllEventBitPart02TeammateCast
	skillAllEventBitOther
)

func skillAllEventBit(name string) uint16 {
	switch name {
	case "hit":
		return skillAllEventBitHit
	case "turn-start":
		return skillAllEventBitTurnStart
	case "turn-end":
		return skillAllEventBitTurnEnd
	case "after-cast":
		return skillAllEventBitAfterCast
	case "death":
		return skillAllEventBitDeath
	case "battle-start":
		return skillAllEventBitBattleStart
	case "wave-start":
		return skillAllEventBitWaveStart
	case "part02-teammate-active-cast":
		return skillAllEventBitPart02TeammateCast
	default:
		return skillAllEventBitOther
	}
}

// lookupSkillReadOnlyLocked fetches the frozen definition without deep-cloning
// when backed by *SkillFWRegistry. Callers MUST treat the returned definition
// as strictly read-only.
func (rt *SkillFWLiveRuntime) lookupSkillReadOnlyLocked(key SkillFWSkillKey) (*SkillFWDefinition, bool) {
	if rt == nil || rt.Definitions == nil {
		return nil, false
	}
	if ro, ok := rt.Definitions.(skillFWReadOnlyDefSource); ok {
		return ro.lookupSkillReadOnly(key, rt.Loadout.Rules)
	}
	def, ok := rt.Definitions.LookupSkill(key, rt.Loadout.Rules)
	if !ok {
		return nil, false
	}
	return &def, true
}

// ensureEventMasksLocked builds a per-program and battle-wide bitmask of
// installed SkillAll event rules so SkillAllEmitLocked / hasInstalledEventLocked
// can short-circuit in O(1) when no active skill listens to an event.
func (rt *SkillFWLiveRuntime) ensureEventMasksLocked() {
	if rt == nil || rt.Definitions == nil {
		return
	}
	var evictGen uint64
	if reg, ok := rt.Definitions.(*SkillFWRegistry); ok && reg != nil {
		evictGen = reg.evictGen.Load()
	}
	if rt.eventMaskReady &&
		rt.eventMaskDefs == rt.Definitions &&
		rt.eventMaskRules == rt.Loadout.Rules.SemanticIdentity &&
		rt.eventMaskEvictGen == evictGen {
		return
	}
	var allMask uint16
	for pk, prog := range rt.programs {
		key := prog.SkillKey
		if key.ID <= 0 {
			if f, ok := rt.FighterLocked(pk.Actor); ok && f != nil {
				key = SkillFWLiveSkillKey(f.usesEnemySkillDefinitions(), prog.Skill.OverviewID, prog.Skill.SkillLevel)
				prog.SkillKey = key
			}
		}
		var mask uint16
		if def, ok := rt.lookupSkillReadOnlyLocked(key); ok {
			for i := range def.Effects {
				if e := def.Effects[i].Payload.All; e != nil && e.Phase == "event" {
					mask |= skillAllEventBit(e.Event)
				}
			}
		}
		prog.EventMask = mask
		rt.programs[pk] = prog
		allMask |= mask
	}
	rt.eventMaskAll = allMask
	rt.eventMaskDefs = rt.Definitions
	rt.eventMaskRules = rt.Loadout.Rules.SemanticIdentity
	rt.eventMaskEvictGen = evictGen
	rt.eventMaskReady = true
}

func skillFWLiveEffectOwner(ownership SkillFWOwnershipMap, key SkillFWEffectKey) (SkillFWOwnership, bool) {
	for i := len(ownership.Entries) - 1; i >= 0; i-- {
		entry := ownership.Entries[i]
		if entry.Effect == key {
			return entry.Owner, true
		}
	}
	return "", false
}

func skillFWCloneLiveSkill(sk *CombatSkill) *CombatSkill {
	if sk == nil {
		return nil
	}
	v := *sk
	v.Rates = append([]float64(nil), sk.Rates...)
	v.Passives = append([]int32(nil), sk.Passives...)
	v.FormSkillIDs = append([]int32(nil), sk.FormSkillIDs...)
	v.EvolSkillIDs = append([]int32(nil), sk.EvolSkillIDs...)
	v.SummonSpecs = append([]config.SummonSpec(nil), sk.SummonSpecs...)
	return &v
}

// freezeProgramsLocked freezes only static rule inputs. CurrentCD, HP, CP and
// status clocks remain on the actual fighter; no battle state is duplicated.
func (rt *SkillFWLiveRuntime) freezeProgramsLocked() {
	rt.programs = make(map[skillFWLiveProgramKey]skillFWLiveProgram)
	rt.eventMaskReady = false
	for _, u := range rt.Loadout.Units {
		f, ok := rt.FighterLocked(u.Actor)
		if !ok {
			continue
		}
		isEnemy := f.usesEnemySkillDefinitions()
		for slot, sk := range f.Skills {
			if sk == nil {
				continue
			}
			rt.programs[skillFWLiveProgramKey{u.Actor, slot}] = skillFWLiveProgram{
				Skill:    *skillFWCloneLiveSkill(sk),
				Source:   sk,
				Slot:     slot,
				SkillKey: SkillFWLiveSkillKey(isEnemy, sk.OverviewID, sk.SkillLevel),
				Binding:  SkillFWCloneFinalBinding(u.Final),
			}
		}
	}
}

// installChangedBindingsLocked is called at entry/shape/wave boundaries, never
// after a replay hit. A slot identity changes only when the actual skill object
// or key is replaced; numerical/CD mutations do not silently recompile a rule.
func (rt *SkillFWLiveRuntime) installChangedBindingsLocked() {
	if rt.Definitions == nil {
		rt.Engine.SkillFWInstallLiveBattleLocked()
		return
	}
	changed := false
	for _, f := range rt.FightersLocked() {
		actor := rt.ActorLocked(f)
		count := 0
		for key := range rt.programs {
			if key.Actor == actor {
				count++
			}
		}
		unitChanged := count != len(f.Skills)
		for slot, sk := range f.Skills {
			old, ok := rt.programs[skillFWLiveProgramKey{actor, slot}]
			if !ok || old.Source != sk || sk != nil && (old.Skill.OverviewID != sk.OverviewID || old.Skill.SkillLevel != sk.SkillLevel) {
				unitChanged = true
			}
		}
		if unitChanged {
			rt.RefreshBindingLocked(f)
			changed = true
		}
	}
	if changed {
		rt.Engine.SkillFWInstallLiveBattleLocked()
	}
}

func (rt *SkillFWLiveRuntime) replayNativeLocked(key string, input SkillFWLiveCastInput) (*SkillExecutionResult, bool) {
	previous, ok := rt.casts[key]
	if !ok {
		return nil, false
	}
	if !reflect.DeepEqual(previous.Request.CastInput, &input) {
		rt.traceMismatch(input.ActorRef, input.ActorID)
		return &SkillExecutionResult{ErrorCode: 1001}, true
	}
	rt.traceCached(&previous)
	return previous.Native, true
}

// resolveProgramLocked reads the installed Registry, FinalBinding, effect
// ownership and Economy for every production plan. A declined definition never
// invokes a legacy runner. Derived named reactions are explicitly compiled under
// their own frozen version, with the triggering actor's current FinalBinding.
func (rt *SkillFWLiveRuntime) resolveProgramLocked(ctx *skillFWLiveCastContext, req SkillFWLiveRequest) (skillFWLiveProgram, SkillFWDefinition, SkillFWCastEconomy, []SkillFWIssue) {
	var program skillFWLiveProgram
	var definition SkillFWDefinition
	source := rt.Definitions
	rules := rt.Loadout.Rules
	if ctx.derived {
		snapshot := skillFWCloneLiveSkill(ctx.sk)
		out, cost, gain, _, issues := SkillFWLiveCompileFighters([]*CombatFighter{{Side: ctx.actor.Side, skillsFromPlayerSquad: ctx.actor.skillsFromPlayerSquad, Skills: map[int32]*CombatSkill{ctx.skillIdx: snapshot}}})
		if skillFWHasBlockingIssue(issues) {
			return program, definition, SkillFWCastEconomy{}, issues
		}
		reg := NewSkillFWRegistry()
		if issues = reg.Register(out); skillFWHasBlockingIssue(issues) {
			return program, definition, SkillFWCastEconomy{}, issues
		}
		source, rules = reg, out.Rules
		for _, u := range rt.Loadout.Units {
			if u.Actor == req.Actor {
				program.Binding = SkillFWCloneFinalBinding(u.Final)
				break
			}
		}
		program.Skill = *snapshot
		econ := SkillFWNewLiveEconomy(cost, gain)
		economy, econIssues := econ.SkillFWEconomy(req.Skill, req.Skill.Level)
		var found bool
		definition, found = source.LookupSkill(req.Skill, rules)
		if !found {
			return program, definition, economy, skillFWLiveIssue(SkillFWCodeMissingRow, "derived skill definition is absent")
		}
		gate, gateIssues := source.GateSkill(definition)
		if !gate.Enabled || gate.Owner != SkillFWOwnNew {
			gateIssues = append(gateIssues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "derived skill is not owned by the new framework")...)
		}
		return program, definition, economy, append(econIssues, gateIssues...)
	}
	var ok bool
	program, ok = rt.programs[skillFWLiveProgramKey{req.Actor, ctx.skillIdx}]
	if !ok {
		return program, definition, SkillFWCastEconomy{}, skillFWLiveIssue(SkillFWCodeMissingRow, "actor has no frozen slot program")
	}
	// The final binding, not ShowID/display or a mutable CombatSkill, qualifies.
	qualified := false
	for _, key := range skillFWFlattenFinalBinding(program.Binding) {
		if key == req.Skill {
			qualified = true
			break
		}
	}
	if !qualified {
		return program, definition, SkillFWCastEconomy{}, skillFWLiveIssue(SkillFWCodeUnknownDomain, "skill is absent from the frozen final binding")
	}
	var gate SkillFWEnableDecision
	var issues []SkillFWIssue
	if fg, fast := source.(skillFWFastGateDefSource); fast {
		var defPtr *SkillFWDefinition
		var gateIss []SkillFWIssue
		defPtr, gate, gateIss, ok = fg.gateRegisteredSkillReadOnly(req.Skill, rules)
		if !ok {
			return program, definition, SkillFWCastEconomy{}, skillFWLiveIssue(SkillFWCodeMissingRow, "frozen skill/version is absent from Registry")
		}
		definition = *defPtr
		if len(gateIss) > 0 {
			issues = append(issues, gateIss...)
		}
	} else {
		definition, ok = source.LookupSkill(req.Skill, rules)
		if !ok {
			return program, definition, SkillFWCastEconomy{}, skillFWLiveIssue(SkillFWCodeMissingRow, "frozen skill/version is absent from Registry")
		}
		gate, issues = source.GateSkill(definition)
	}
	if !gate.Enabled || gate.Owner != SkillFWOwnNew {
		issues = append(issues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "definition declined; no legacy executor exists")...)
	}
	for _, effect := range definition.Effects {
		owner, found := skillFWLiveEffectOwner(rt.Loadout.Ownership, effect.Key)
		if !found || owner != SkillFWOwnNew {
			issues = append(issues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "effect is not owned by the installed new loadout")...)
		}
	}
	economy, econIssues := rt.Economy(req.Skill, req.Skill.Level)
	return program, definition, economy, append(issues, econIssues...)
}
