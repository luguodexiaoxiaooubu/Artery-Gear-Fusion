package combat

import "server/config"

func skillAllIsDebuffStateID(stateID int32) bool {
	if stateID <= 0 {
		return false
	}
	cfg, ok := config.GetConfigManager().GetBuffState(stateID)
	if !ok || cfg == nil {
		return false
	}
	return cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(stateID)
}

var skillAllResistHookForTest func(owner, target *CombatFighter, effect SkillAllEffect) (resisted, handled bool)

// SetSkillAllResistHookForTest lets tests deterministically override SkillAll
// status resistance rolls after fixed-resist checks without touching production
// EffectHitPermille when unset.
func SetSkillAllResistHookForTest(fn func(owner, target *CombatFighter, effect SkillAllEffect) (resisted, handled bool)) func() {
	prev := skillAllResistHookForTest
	skillAllResistHookForTest = fn
	return func() { skillAllResistHookForTest = prev }
}

func (rt *SkillFWLiveRuntime) skillAllResisted(owner, target *CombatFighter, e SkillAllEffect, key SkillFWRollKey) (bool, []SkillFWIssue) {
	isDebuff := e.Debuff
	if !isDebuff && e.Action == SkillFWOpApplyStatus && owner != nil && target != nil && (owner.Side == SideEnemy) != (target.Side == SideEnemy) {
		isDebuff = skillAllIsDebuffStateID(e.StateID)
	}
	if !isDebuff || e.IgnoreResistance {
		return false, nil
	}
	if rt.Engine.t68FixedResistBlocks(owner, target) {
		return true, nil
	}
	if skillAllResistHookForTest != nil {
		if resisted, handled := skillAllResistHookForTest(owner, target, e); handled {
			return resisted, nil
		}
	}
	key.Axis = SkillFWRollAxisStatusHit
	rec, issues := rt.RNG.SkillFWDrawBasisPoints(key, EffectHitPermilleInEngine(rt.Engine, owner, target), e.Source.Path+":EffectHitPermille")
	return !rec.Outcome, issues
}

// skillAllStatusMeta returns the live provenance of one attached instance.
func (rt *SkillFWLiveRuntime) skillAllStatusMeta(b *CombatBuff) (SkillFWLiveStatusMeta, bool) {
	if b == nil || rt.State == nil {
		return SkillFWLiveStatusMeta{}, false
	}
	meta, ok := rt.State.StatusMeta[b]
	return meta, ok
}

// skillAllStatusClass is the exact instance class filter shared by transfer and
// by the resist gate. It reads only the real BuffstateData row; an unknown row is
// never silently treated as transferable. stateID > 0 additionally pins one state.
func skillAllStatusClass(b *CombatBuff, kind string, stateID int32) bool {
	if b == nil || b.StateID <= 0 {
		return false
	}
	if stateID > 0 && b.StateID != stateID {
		return false
	}
	cfg, ok := config.GetConfigManager().GetBuffState(b.StateID)
	if !ok || cfg == nil {
		return false
	}
	debuff := cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(b.StateID)
	beneficial := cfg.Type == 1 || isShieldBuffState(b.StateID)
	switch kind {
	case "any", "state":
		return true
	case "debuff":
		return debuff && (stateID > 0 || isDisplayableBuffState(b.StateID))
	case "buff":
		return beneficial && (stateID > 0 || isDisplayableBuffState(b.StateID))
	}
	return false
}

// skillAllRemoveStatus removes real attached instances only. StateSource "tagged"
// is the exact-source form: the instance must carry this effect's author-frozen
// ApplyTag and have been produced by this actor, and a cast never consumes a
// lifetime it created itself (so "next attack" starts at the following cast).
func (rt *SkillFWLiveRuntime) skillAllRemoveStatus(owner, target *CombatFighter, e SkillAllEffect, event SkillAllEvent, res *SkillFWLiveResult) int {
	source := owner
	if e.StateSource == "event-actor" {
		source = event.Actor
	}
	// "tagged" is producer-scoped (the instance must have been produced by this
	// owner); "tagged-holder" is holder-scoped, so the beneficiary's own skill can
	// consume the lifetime even after the producer died. Both skip the cast that
	// created the instance.
	tagged := e.StateSource == "tagged" || e.StateSource == "tagged-holder"
	holderScoped := e.StateSource == "tagged-holder"
	cast := uint64(0)
	if res != nil {
		cast = res.CastID
	}
	removed := 0
	removedStates := make([]int32, 0, 2)
	rt.State.discardBuffsIntoLocked(target, target.Buffs[:0], func(b *CombatBuff) bool {
		match := b != nil && (tagged || b.StateID == e.StateID)
		if match && tagged {
			meta, known := rt.skillAllStatusMeta(b)
			match = known && owner != nil && e.ApplyTag != "" && meta.Tag == e.ApplyTag &&
				(holderScoped || meta.Source == owner.skillFWActor)
			if match && cast != 0 && meta.CreatedCast == cast {
				match = false
			}
		} else if match && e.StateSource != "any" {
			match = source != nil && b.SourceSide == source.Side && b.SourcePos == source.Position
			if meta, ok := rt.State.StatusMeta[b]; ok {
				match = source != nil && meta.Source == source.skillFWActor
			}
		}
		if match && (e.Count < 0 || removed < e.Count) {
			removedStates = append(removedStates, b.StateID)
			removed++
			return true
		}
		return false
	})
	if removed > 0 {
		rt.Engine.syncShieldAfterBuffLossLocked(target)
		// One wire per removed instance, in removal order, using the existing
		// dispel/cleanse presentation rule of that instance's own class. A mixed
		// removal therefore shows each instance's real effect instead of one
		// arbitrary category.
		for _, stateID := range removedStates {
			id := BuffEffectDispelBuff
			if cfg, ok := config.GetConfigManager().GetBuffState(stateID); ok && cfg != nil {
				if cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(stateID) {
					id = BuffEffectCleanseDebuff
				}
			}
			rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: id})
		}
	}
	return removed
}

// skillAllAdjustStatusDuration extends or shortens finite-duration (Duration>0)
// matching status instances on target. Permanent (Duration<=0) buffs are never modified;
// shortening an instance to <=0 removes it cleanly and syncs shield backing.
func (rt *SkillFWLiveRuntime) skillAllAdjustStatusDuration(owner, target *CombatFighter, e SkillAllEffect, turns int32, shorten bool, roll SkillFWRollKey) (int, []SkillFWIssue) {
	if owner == nil || target == nil || turns <= 0 {
		return 0, nil
	}
	if e.Debuff && !e.IgnoreResistance {
		resisted, issues := rt.skillAllResisted(owner, target, e, roll)
		if len(issues) > 0 || resisted {
			if resisted && rt.Engine != nil {
				rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist})
			}
			return 0, issues
		}
	}
	changed := 0
	expired := 0
	rt.State.discardBuffsIntoLocked(target, target.Buffs[:0], func(b *CombatBuff) bool {
		if b == nil {
			return true
		}
		if b.Duration <= 0 || !skillAllStatusClass(b, e.StatusFilter, e.StateID) || (e.Count > 0 && changed >= e.Count) {
			return false
		}
		changed++
		if !shorten {
			b.Duration += turns
			if rt.State != nil {
				if meta, ok := rt.State.StatusMeta[b]; ok {
					rt.State.bindStatusMetaLocked(b, meta)
				}
			}
			return false
		}
		b.Duration -= turns
		if b.Duration <= 0 {
			expired++
			return true
		}
		return false
	})
	if expired > 0 && rt.Engine != nil {
		rt.Engine.syncShieldAfterBuffLossLocked(target)
	}
	return changed, nil
}

type skillAllLimitKey struct {
	Owner  SkillFWActorRef
	Effect SkillFWEffectKey
	Clock  string
}
type skillAllLimitStamp struct {
	Window, Next uint64
	Count        int32
	// Period fields are the independent per (owner, effect, clock) counter. They
	// are advanced only by real clock advances: a duplicate causal delivery or a
	// replayed cast sees the same clock value and therefore adds and consumes
	// nothing.
	PeriodTick  uint64
	PeriodCount uint64
}

func (rt *SkillFWLiveRuntime) skillAllClock(owner SkillFWActorRef, e SkillAllEffect) uint64 {
	switch e.TriggerClock {
	case "battle":
		return 0
	case "wave":
		return uint64(rt.Engine.Wave)
	case "owner-turn", "owner-turn-start", "owner-turn-end":
		// The existing per-owner turn counter, read at the boundary the clock names.
		return rt.ownerTurns[owner]
	case "round":
		return uint64(uint32(rt.Engine.Wave))<<32 | uint64(uint32(rt.Engine.Round))
	case "action-turn", "global-turn-end", "field-turn-end":
		// The existing per-actor turn counter (Engine.roundStartTurnID advances
		// once per admitted actor turn), read at that turn's end boundary.
		// field-turn-end shares the physical clock but seeds presence on the first
		// observed boundary so a newly admitted owner does not inherit pre-entry time.
		return rt.Engine.roundStartTurnID
	case "opponent-turn-end":
		// Periods on this clock are advanced once by each already-filtered
		// OwnerRole=actor-enemy turn-end delivery. The physical turn ID cannot be
		// used because it also includes the owner's own turns.
		return rt.Engine.roundStartTurnID
	default:
		return rt.Engine.roundStartTurnID
	}
}

// skillAllPeriodClock returns the real advance counter consumed by Period.
// Round periods use the lifecycle-owned single-battle cumulative round while
// MaxTriggers and Cooldown continue to use skillAllClock's packed round identity.
func (rt *SkillFWLiveRuntime) skillAllPeriodClock(owner SkillFWActorRef, e SkillAllEffect) uint64 {
	if e.TriggerClock == "round" {
		return rt.allRoundClock
	}
	return rt.skillAllClock(owner, e)
}

func (rt *SkillFWLiveRuntime) skillAllEnsureLimits() {
	if rt.allLimits == nil {
		rt.allLimits = make(map[skillAllLimitKey]skillAllLimitStamp)
	}
}

// skillAllPeriodClockAdvance converts the monotonic period clock into the number
// of real advances since the previous observation. The first observation seeds
// from the clock's zero point. Re-reading the same value never advances Period.
func skillAllPeriodClockAdvance(previous, current uint64, seen bool) uint64 {
	if !seen {
		return current
	}
	if current <= previous {
		return 0
	}
	return current - previous
}

// skillAllPeriodDue consumes at most one period window per clock advance. The
// counter is keyed per owner+effect+clock, so a global clock and an owner clock
// on the same skill can never share a count.
func (rt *SkillFWLiveRuntime) skillAllPeriodDue(owner SkillFWActorRef, key SkillFWEffectKey, e SkillAllEffect) bool {
	if e.Period <= 0 {
		return true
	}
	id := skillAllLimitKey{owner, key, e.TriggerClock}
	stamp, seen := rt.allLimits[id]
	now := rt.skillAllPeriodClock(owner, e)
	rt.skillAllEnsureLimits()
	// The counter is anchored on the named battle clock itself (its zero point),
	// so a period is measured from the start of the clock the frozen effect names
	// and never from a per-visit anchor. Two effects on two clocks therefore keep
	// two counts even when they are owned by the same actor.
	advanced := skillAllPeriodClockAdvance(stamp.PeriodTick, now, seen)
	switch e.TriggerClock {
	case "field-turn-end":
		if !seen && now > 0 {
			// This clock is specifically "while present". The first observed turn
			// end after admission contributes that one real boundary, not every
			// battle turn that happened before the owner entered the field.
			advanced = 1
		}
	case "opponent-turn-end":
		// SkillAllEmitLocked has already applied the exact actor-enemy owner
		// relation and the event/effect identity dedupe. Each execution therefore
		// represents one eligible opponent turn-end, and never a global turn-ID
		// delta that could include the owner or same-side actors.
		advanced = 1
	}
	if advanced > 0 {
		stamp.PeriodCount += advanced
		stamp.PeriodTick = now
	}
	// The remainder is kept: after firing, only one Period is subtracted, so a
	// clock that jumped by delta > Period carries its leftover until a later real
	// advance instead of settling repeatedly against the same clock value. A
	// single execution still settles at most one window because the due branch
	// consumes exactly one.
	due := advanced > 0 && stamp.PeriodCount >= uint64(e.Period)
	if due {
		stamp.PeriodCount -= uint64(e.Period)
	}
	rt.allLimits[id] = stamp
	return due
}
func (rt *SkillFWLiveRuntime) skillAllLimitAllows(owner SkillFWActorRef, key SkillFWEffectKey, e SkillAllEffect) bool {
	if e.MaxTriggers == 0 && e.Cooldown == 0 {
		return true
	}
	stamp, ok := rt.allLimits[skillAllLimitKey{owner, key, e.TriggerClock}]
	if !ok {
		return true
	}
	now := rt.skillAllClock(owner, e)
	return now >= stamp.Next && (e.MaxTriggers == 0 || now != stamp.Window || stamp.Count < e.MaxTriggers)
}
func (rt *SkillFWLiveRuntime) skillAllLimitRecord(owner SkillFWActorRef, key SkillFWEffectKey, e SkillAllEffect) {
	if e.MaxTriggers == 0 && e.Cooldown == 0 {
		return
	}
	rt.skillAllEnsureLimits()
	id := skillAllLimitKey{owner, key, e.TriggerClock}
	stamp := rt.allLimits[id]
	now := rt.skillAllClock(owner, e)
	if stamp.Window != now {
		stamp.Count = 0
	}
	stamp.Window = now
	stamp.Count++
	stamp.Next = now + uint64(e.Cooldown)
	rt.allLimits[id] = stamp
}

func (rt *SkillFWLiveRuntime) skillAllSummon(caster *CombatFighter, e SkillAllEffect, native *SkillExecutionResult) (int64, []SkillFWIssue) {
	mgr := config.GetConfigManager()
	for _, sp := range e.SummonSpecs {
		_, enemy := mgr.GetEnemy(sp.SummonID)
		_, girl := mgr.GetArmorGirl(sp.SummonID)
		if !enemy && !girl {
			return 0, skillFWLiveIssue(SkillFWCodeMissingRow, "summon grant references missing unit row")
		}
	}
	before := make(map[int32]*CombatFighter)
	team := rt.Engine.Enemies
	if caster.Side == rt.Engine.playerSide {
		team = rt.Engine.Players
	}
	for _, sp := range e.SummonSpecs {
		before[sp.PosIndex] = team[sp.PosIndex]
	}
	sk := &CombatSkill{SummonSpecs: append([]config.SummonSpec(nil), e.SummonSpecs...)}
	if native == nil {
		native = &SkillExecutionResult{}
	}
	rt.Engine.summonLocked(caster, sk, native)
	created := int64(0)
	castSkillID := int32(0)
	if rt.currentResult != nil {
		castSkillID = rt.currentResult.Plan.Definition.Key.ID
	} else if native != nil {
		castSkillID = native.SkillOvID
	}
	for pos, old := range before {
		unit := team[pos]
		if unit == nil || unit == old {
			continue
		}
		if castSkillID == rosePrincessS2P2 {
			unit.SuppressPuppeteerRoundEndBuff = true
		}
		rt.ActorLocked(unit)
		if e.SummonCooldown == "ready" {
			for _, skill := range unit.Skills {
				if skill != nil {
					skill.CurrentCD = 0
				}
			}
		}
		unit.SkillListPb = BuildSkillListPb(unit, rt.Engine.Players, rt.Engine.Enemies)
		rt.RefreshBindingLocked(unit)
		created++
	}
	if created > 0 {
		rt.Engine.SkillFWInstallLiveBattleLocked()
	}
	return created, nil
}

// skillAllTransferStatus moves the real attached instances from their current
// holder to one receiver. It is never a dispel plus a freshly built copy: the
// same *CombatBuff pointer is detached and re-attached, so StateID, EffectID,
// remaining Duration, Uses, Mods, TickValue and the source snapshot all travel
// with it, and the provenance entry keyed by that pointer stays attached.
//
// A debuff crossing to the other side is a real application attempt, so it passes
// the same resistance/immunity primitive as ApplyStatus. A resisted instance stays
// on its holder: the source never loses what the receiver did not accept.
//
// No non-transferable class is invented here: BuffstateData has no such column
// (id/bsType/bsInfluence/buffItemShow/bsIcon/bsAddEffect/bsSustainEffect/
// bsFloatType/bsFloatText/soundID only), so transferability is exactly the
// author-frozen TransferKind/StateID filter plus that resistance gate.
func (rt *SkillFWLiveRuntime) skillAllTransferStatus(owner, target *CombatFighter, e SkillAllEffect, event SkillAllEvent, roll SkillFWRollKey) (int, []SkillFWIssue) {
	holder := owner
	switch e.TransferFrom {
	case "primary":
		// The committed cast's legal primary, retained even if it already died.
		if event.Selected != nil {
			holder = event.Selected
		} else if rt.currentResult != nil {
			if f, ok := rt.FighterLocked(rt.currentResult.Plan.Primary); ok {
				holder = f
			} else {
				holder = nil
			}
		}
	case "event-actor":
		holder = event.Actor
	case "event-target":
		holder = event.Target
	}
	if holder == nil || target == nil || holder == target {
		return 0, nil
	}
	instances := make([]*CombatBuff, 0, len(holder.Buffs))
	for _, b := range holder.Buffs {
		if !skillAllStatusClass(b, e.TransferKind, e.StateID) {
			continue
		}
		if e.Count >= 0 && len(instances) >= e.Count {
			break
		}
		instances = append(instances, b)
	}
	var issues []SkillFWIssue
	moved := 0
	for _, b := range instances {
		if skillAllStatusClass(b, "debuff", 0) && (holder.Side == SideEnemy) != (target.Side == SideEnemy) {
			probe := e
			probe.Debuff = true
			key := roll
			ref := target.skillFWActor
			key.Target = &ref
			resisted, ri := rt.skillAllResisted(owner, target, probe, key)
			issues = append(issues, ri...)
			if resisted {
				rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist})
				continue
			}
		}
		detached := false
		for i, cur := range holder.Buffs {
			if cur == b {
				holder.detachBuffAt(i)
				detached = true
				break
			}
		}
		if !detached {
			continue
		}
		// The receiver keeps the existing "same state does not stack" invariant: when
		// it already holds this StateID the moved instance merges with it by exactly
		// the refresh rule the normal application path uses (longer Duration wins,
		// positive Uses replaces the old count, shield takes max, the rest takes
		// the incoming value), and the provenance entry moves onto the surviving
		// pointer instead of leaving a stale key behind.
		if old := transferRefreshTarget(target, b); old != nil {
			old.refreshPayload(b)
			shield := isShieldBuffState(b.StateID)
			shieldBefore := target.Shield
			if shield {
				// Same acquisition rule as ApplyStatus: the receiver really gains the
				// shield this instance now carries (raised TickValue counted), and the
				// first packet carries the real post-gain scalar so the client bar
				// matches the server instead of keeping the pre-transfer smaller shield.
				rt.Engine.noteShieldGainLocked(target, &BuffSpec{StateID: old.StateID, EffectID: old.EffectID, TickValue: old.TickValue}, old)
				rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position,
					EffectID: old.EffectID, Param1: float32(target.Shield)})
			}
			rt.Engine.logBuffEventLocked("transfer_refresh", target, old, "")
			if target.Shield != shieldBefore || (shield && old.TickValue > 0) {
				rt.Engine.logShieldEventLocked("grant", target, shieldBefore, target.Shield, old.StateID, "transfer")
			}
			if meta, ok := rt.State.StatusMeta[b]; ok {
				delete(rt.State.StatusMeta, b)
				rt.State.bindStatusMetaLocked(old, meta)
			}
		} else {
			// Presentation: the instance really appears on the receiver, so the
			// existing buff-list builder must treat it as newly attached. Nothing else
			// about the instance is rewritten.
			b.IsNew = true
			shieldBefore := target.Shield
			target.attachBuffInstance(b)
			shield := isShieldBuffState(b.StateID)
			if shield {
				// Same gain rule the normal application path uses: the receiver really
				// gains the shield this instance carries, and the wire carries the real
				// post-gain scalar so the client bar matches the server.
				rt.Engine.noteShieldGainLocked(target, &BuffSpec{StateID: b.StateID, EffectID: b.EffectID, TickValue: b.TickValue}, b)
				rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position,
					EffectID: b.EffectID, Param1: float32(target.Shield)})
			}
			rt.Engine.logBuffEventLocked("transfer", target, b, "")
			if target.Shield != shieldBefore || (shield && b.TickValue > 0) {
				rt.Engine.logShieldEventLocked("grant", target, shieldBefore, target.Shield, b.StateID, "transfer")
			}
		}
		moved++
	}
	if moved > 0 {
		// The holder's shield backing follows the instance that just left it.
		rt.Engine.syncShieldAfterBuffLossLocked(holder)
		if len(target.Buffs) > 0 {
			rt.Engine.clipShieldBuffsLocked(target)
		}
	}
	return moved, issues
}

// skillAllStampStatusTag marks the instance this effect just created with the
// author-frozen ApplyTag and the committing cast. The full provenance entry stays
// what applyLineLocked wrote; only the exact-source identity is added, so a later
// removal can address this producer's instance and nothing else.
func (rt *SkillFWLiveRuntime) skillAllStampStatusTag(target *CombatFighter, e SkillAllEffect, res *SkillFWLiveResult) {
	if target == nil || e.ApplyTag == "" || res == nil || rt.State == nil {
		return
	}
	for _, b := range target.Buffs {
		if b == nil || b.StateID != e.StateID {
			continue
		}
		if b.Application.Seq <= res.ApplicationStart {
			continue
		}
		if b.Application.TargetSide != target.Side || b.Application.TargetPos != target.Position {
			continue
		}
		meta := rt.State.StatusMeta[b]
		meta.Tag = e.ApplyTag
		meta.CreatedCast = res.CastID
		rt.State.bindStatusMetaLocked(b, meta)
	}
}

// skillAllSameState returns the receiver's instance of one StateID, so a transfer
// can merge by the existing refresh rule instead of creating a second instance.
func transferRefreshTarget(f *CombatFighter, incoming *CombatBuff) *CombatBuff {
	if !isShieldBuffState(incoming.StateID) {
		return skillAllSameState(f, incoming.StateID)
	}
	if !incoming.IndependentInstance {
		for _, b := range f.Buffs {
			if b.refreshTarget(incoming) {
				return b
			}
		}
	}
	return nil
}

func skillAllSameState(f *CombatFighter, stateID int32) *CombatBuff {
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID {
			return b
		}
	}
	return nil
}

// skillAllWeakenKnockbackLocked applies every frozen source-scoped
// "受到的行动条减少效果降低 N%" to a negative gauge amount (t33/t38).
//
// The frozen value keeps the original percentage scale (3% -> 3) and is converted
// to permille here; the total is capped at 1000‰ so a knockback can be fully
// negated but never inverted. It is a pure read of the derived ledger: it never
// writes state, so a replayed cast cannot recompute or double-count it, and the
// same amount always yields the same result. Only amount < 0 is touched, so
// positive gauge pushes are untouched.
func (e *CombatEngine) skillAllWeakenKnockbackLocked(actor *CombatFighter, amount float32) float32 {
	if actor == nil || amount >= 0 {
		return amount
	}
	percent := int32(0)
	for _, d := range actor.SkillAllDerived {
		for _, m := range d.Mods {
			if m.Enum == SkillAllAttrGaugeKnockReduce && m.Value > 0 {
				percent += m.Value
			}
		}
	}
	if percent <= 0 {
		return amount
	}
	permille := percent * 10
	if permille > 1000 {
		permille = 1000
	}
	return amount * float32(1000-permille) / 1000
}
