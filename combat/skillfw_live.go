package combat

import (
	"fmt"
	"log"
	"reflect"
	"slices"
)

// SkillFWLiveRuntime owns orchestration metadata for exactly one CombatEngine.
// No SkillFWBattleState is constructed here. All methods require Engine.mu held
// exclusively; they never reacquire it or call a public locking engine API.
type SkillFWLiveRuntime struct {
	trace         *skillFWTrace
	eventFrames   map[skillFWEventFrame]map[skillAllEventKey]bool
	allLimits     map[skillAllLimitKey]skillAllLimitStamp
	allRoundClock uint64
	ownerTurns    map[SkillFWActorRef]uint64
	// periodicOwner and periodicStartSeq bound the buff applications eligible
	// for the currently selected owner's periodic window. The pointer carries
	// selection presence because sequence zero is a valid cutoff.
	periodicOwner    *CombatFighter
	periodicStartSeq uint64
	skillFWOperationCursor
	pendingRequests []skillFWRequestID
	reactionDepth   int
	currentResult   *SkillFWLiveResult // active orchestration frame, restored after nested cast
	installIssues   []SkillFWIssue     // latest candidate diagnostics; readiness derives from Blocking

	allStartEmitted                       map[skillAllStartKey]bool // battle-start / wave-start per-(owner,effect,wave) guard
	Engine                                *CombatEngine
	State                                 *SkillFWLiveState
	RNG                                   *SkillFWBattleRNG
	Definitions                           SkillFWDefinitionSource
	Loadout                               SkillFWResolvedLoadout
	Economy                               SkillFWEconomySource
	programs                              map[skillFWLiveProgramKey]skillFWLiveProgram
	eventMaskAll                          uint16
	eventMaskReady                        bool
	eventMaskDefs                         SkillFWDefinitionSource
	eventMaskRules                        string
	eventMaskEvictGen                     uint64
	castDepth                             int
	compatRequestSeq                      uint64 // every new compatibility call, including admission rejection
	supportActions                        map[string]skillFWLiveSupportResult
	supportSeq                            uint64
	castSeq, settlementSeq, invocationSeq uint64
	eventSeq                              int64
	lastTurnEndEmitTurnID                 uint64
	lastTurnEndEmitActor                  SkillFWActorRef
	gens                                  map[skillFWSlotKey]uint32
	casts                                 map[string]SkillFWLiveResult
	settlements                           map[string]SkillFWLiveResult
	superCatNextAtkArmedFrame             *SkillFWLiveResult
	activeCompatSeq                       uint64
}

// afterPeriodicStart reports whether seq belongs to the current selected
// owner's periodic window: the owner must still be selected and the buff
// application sequence must be strictly after that selection's turn-start
// settlement cutoff. A zero cutoff is valid; the owner pointer, not the
// sequence, carries selection presence.
func (rt *SkillFWLiveRuntime) afterPeriodicStart(owner *CombatFighter, seq uint64) bool {
	return rt != nil && owner != nil && rt.periodicOwner == owner && seq > rt.periodicStartSeq
}

// SkillFWLiveLocked returns the persistent runtime. Constructors/ingress call
// this once the battle's fighters exist; retries must reuse this same runtime.
func (e *CombatEngine) SkillFWLiveLocked() *SkillFWLiveRuntime {
	if e.skillFWLive != nil {
		return e.skillFWLive
	}
	rt := &SkillFWLiveRuntime{Engine: e, RNG: SkillFWNewBattleRNG(int64(e.BattleID), skillFWBattleSeed(e)),
		allRoundClock: uint64(uint32(e.Round)),
		gens:          make(map[skillFWSlotKey]uint32), casts: make(map[string]SkillFWLiveResult), settlements: make(map[string]SkillFWLiveResult)}
	rt.State = &SkillFWLiveState{Runtime: rt, commits: make(map[uint64]skillFWCommitRecord), castActors: make(map[uint64]SkillFWActorRef),
		deltas: make(map[SkillFWDeltaIdemKey]skillFWIdemRecord), StatusMeta: make(map[*CombatBuff]SkillFWLiveStatusMeta)}
	if e.actedThisRound == nil {
		e.actedThisRound = make(map[string]bool)
	}
	e.skillFWLive = rt
	// #21：本场战斗 RNG 种子只打一次 —— 同 battleId 重开是否 reroll 全靠这里可审计。
	// SessionID 含登录 token，只下发长度与摘要（不可还原），完整实例 ID 见
	// network 层 "BattleStart bound play instance" 日志。
	if !e.shadowSim {
		log.Printf("[COMBAT] rng seed battleId=%d uid=%d sessionLen=%d sessionDigest=%08x seed=%#x",
			e.BattleID, e.UID, len(e.SessionID), uint32(skillFWStringHash(e.SessionID)), rt.RNG.SkillFWSeed())
	}
	for _, f := range rt.FightersLocked() {
		rt.ActorLocked(f)
	}
	return rt
}

// SkillFWWithLive is the cross-package lock owner for ingress/assembly. The
// callback may use locked runtime/state methods; it must not call public engine
// methods which acquire e.mu. Native protocol builders need locked variants.
func (e *CombatEngine) SkillFWWithLive(fn func(*SkillFWLiveRuntime)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn(e.SkillFWLiveLocked())
}

// FightersLocked enumerates live storage in deterministic side/position order.
// The returned pointers are the actual Players/Enemies values, not snapshots.
func (rt *SkillFWLiveRuntime) FightersLocked() []*CombatFighter {
	all := make([]*CombatFighter, 0, len(rt.Engine.Players)+len(rt.Engine.Enemies))
	return rt.fightersIntoLocked(all)
}

// fightersIntoLocked appends live fighters into buf in deterministic side/position
// order using insertion sort (avoids sort.Slice closure allocation on small teams).
func (rt *SkillFWLiveRuntime) fightersIntoLocked(buf []*CombatFighter) []*CombatFighter {
	for _, f := range rt.Engine.Players {
		buf = append(buf, f)
	}
	for _, f := range rt.Engine.Enemies {
		buf = append(buf, f)
	}
	for i := 1; i < len(buf); i++ {
		cur := buf[i]
		curEnemy := cur.Side == SideEnemy
		j := i - 1
		for j >= 0 {
			prev := buf[j]
			prevEnemy := prev.Side == SideEnemy
			if prevEnemy == curEnemy {
				if prev.Position <= cur.Position {
					break
				}
			} else if !prevEnemy {
				break
			}
			buf[j+1] = prev
			j--
		}
		buf[j+1] = cur
	}
	return buf
}

// ActorLocked registers a fighter on first entry. Revival keeps its Gen;
// replacement/summon at the same slot uses a new fighter and receives a new Gen.
func (rt *SkillFWLiveRuntime) ActorLocked(f *CombatFighter) SkillFWActorRef {
	side := int8(1)
	if f.Side == SideEnemy {
		side = 2
	}
	if f.skillFWActor.Gen != 0 && f.skillFWActor.Side == side && int32(f.skillFWActor.Pos) == f.Position {
		inSlot := (side == 1 && rt.Engine.Players[f.Position] == f) || (side == 2 && rt.Engine.Enemies[f.Position] == f)
		if !inSlot || rt.Engine.Players[f.Position] == f || rt.Engine.Enemies[f.Position] == f {
			// Guard against shallow struct clones carrying another fighter's Gen/ref.
			var slotted *CombatFighter
			if side == 1 {
				slotted = rt.Engine.Players[int32(f.skillFWActor.Pos)]
			} else {
				slotted = rt.Engine.Enemies[int32(f.skillFWActor.Pos)]
			}
			if !inSlot || slotted == f {
				return f.skillFWActor
			}
		}
	}
	slot := skillFWSlotKey{Side: side, Pos: int8(f.Position)}
	rt.gens[slot]++
	f.skillFWActor = SkillFWActorRef{Side: slot.Side, Pos: slot.Pos, Gen: rt.gens[slot]}
	f.skillFWBindingGen = 1
	return f.skillFWActor
}

// FighterLocked rejects a retired generation even if its position is reused.
func (rt *SkillFWLiveRuntime) FighterLocked(ref SkillFWActorRef) (*CombatFighter, bool) {
	var f *CombatFighter
	switch ref.Side {
	case 1:
		f = rt.Engine.Players[int32(ref.Pos)]
	case 2:
		f = rt.Engine.Enemies[int32(ref.Pos)]
	default:
		return nil, false
	}
	if f == nil || rt.ActorLocked(f) != ref {
		return nil, false
	}
	return f, true
}

// RefreshBindingLocked records a skill-set revision without changing Actor.Gen.
// Call after the actual Skills map changes, never on each cast.
func (rt *SkillFWLiveRuntime) RefreshBindingLocked(f *CombatFighter) uint32 {
	rt.ActorLocked(f)
	f.skillFWBindingGen++
	return f.skillFWBindingGen
}

// RequestLocked makes an ingress-owned request. Key is supplied by the ingress
// and must survive retries; do not regenerate this value from the next turn.
func (rt *SkillFWLiveRuntime) RequestLocked(key string, boundary SkillFWRequestBoundary, actor *CombatFighter) SkillFWLiveRequest {
	return SkillFWLiveRequest{Key: key, Boundary: boundary, Actor: rt.ActorLocked(actor), Wave: rt.Engine.Wave, Round: rt.Engine.Round, TurnID: rt.Engine.roundStartTurnID}
}

func skillFWLiveIssue(code SkillFWIssueCode, message string) []SkillFWIssue {
	return []SkillFWIssue{SkillFWNewIssue(SkillFWClsExecutionRefuse, code, SkillFWEffectKey{}, message, true)}
}

// SkillFWRunCastLocked is the sole live cast control flow. Producers prepare
// business data; executor dispatches one typed operation at a time. No callback
// may invoke executeSkillLocked/ExecuteSkill or another entire legacy lifecycle.
func (rt *SkillFWLiveRuntime) SkillFWRunCastLocked(req SkillFWLiveRequest, prepare SkillFWLivePrepare, execute SkillFWLiveExecute, project SkillFWLiveProject) SkillFWLiveResult {
	return rt.runLocked(req, false, prepare, execute, project)
}

// SkillFWRunSettlementLocked has its own identity/results and cannot commit
// skill costs, cooldowns or action marks. Effects may still change resources.
func (rt *SkillFWLiveRuntime) SkillFWRunSettlementLocked(req SkillFWLiveRequest, prepare SkillFWLivePrepare, execute SkillFWLiveExecute, project SkillFWLiveProject) SkillFWLiveResult {
	return rt.runLocked(req, true, prepare, execute, project)
}

func (rt *SkillFWLiveRuntime) runLocked(req SkillFWLiveRequest, settle bool, prepare SkillFWLivePrepare, execute SkillFWLiveExecute, project SkillFWLiveProject) SkillFWLiveResult {
	ledger := rt.casts
	if settle {
		ledger = rt.settlements
	}
	// Must precede all current-state checks, preparation, identity allocation/RNG.
	if previous, ok := ledger[req.Key]; ok {
		if previous.ingressSkill != nil && req.Skill == *previous.ingressSkill {
			req.Skill = previous.Request.Skill
		}
		if !reflect.DeepEqual(previous.Request, req) {
			rt.traceMismatch(req.Actor, 0)
			return SkillFWLiveResult{Request: req, Terminal: SkillFWTerminalAborted, Issues: skillFWLiveIssue(SkillFWCodeIdemKeyMismatch, "request key reused with a different payload")}
		}
		rt.traceCached(&previous)
		previous.Replayed = true
		return previous
	}
	res := SkillFWLiveResult{Request: req, Terminal: SkillFWTerminalAborted, ApplicationStart: rt.Engine.buffApplySeq}
	res.Request.Targets = slices.Clone(req.Targets)
	var traceOp skillFWTraceScope
	if rt.trace != nil {
		kind := "cast"
		if settle {
			kind = "settlement"
		}
		request := rt.traceOpen(SkillFWTraceEntry{Kind: kind, Actor: req.Actor})
		defer func() {
			if traceOp.book != nil {
				traceOp.close("interrupted", nil)
			}
			if f := request.entry(); f != nil {
				f.CastID, f.SettlementID = res.CastID, res.SettlementID
				f.Effect.Skill = res.Request.Skill
			}
			request.close(string(res.Terminal), res.Issues)
		}()
	}
	if req.Key == "" {
		res.Issues = skillFWLiveIssue(SkillFWCodeMissingRow, "live request requires a stable ingress key")
		return res
	}
	kind := liveCastRequest
	if settle {
		kind = liveSettlementRequest
	}
	id := skillFWRequestID{kind, req.Key}
	if issues := rt.admissionIssue(id); len(issues) > 0 {
		res.Issues = issues
		return res
	}
	rt.pendingRequests = append(rt.pendingRequests, id)
	defer rt.leaveRequestLocked()
	if settle != (req.Boundary == SkillFWBoundaryRoundAdvance) {
		res.Issues = skillFWLiveIssue(SkillFWCodeUnknownDomain, "cast and settlement boundaries cannot be interchanged")
		ledger[req.Key] = res
		return res
	}
	f, found := rt.FighterLocked(req.Actor)
	if !found {
		res.Issues = skillFWLiveIssue(SkillFWCodeMissingRow, "request actor generation is not in this battle")
		ledger[req.Key] = res
		return res
	}
	res.BindingGen = f.skillFWBindingGen
	if settle {
		rt.settlementSeq++
		res.SettlementID = rt.settlementSeq
		id := res.SettlementID
		res.Origin = SkillFWOriginRef{Kind: SkillFWOriginSettlement, SettlementID: &id}
	} else {
		rt.castSeq++
		res.CastID = rt.castSeq
		id := res.CastID
		res.Origin = SkillFWOriginRef{Kind: SkillFWOriginCast, CastID: &id}
	}
	res.Plan, res.Issues = prepare(rt, res.Request)
	if res.Plan.Binding.BindingGen != 0 {
		res.BindingGen = res.Plan.Binding.BindingGen
		if req.Skill != res.Plan.Definition.Key {
			original := req.Skill
			res.ingressSkill = &original
		}
		res.Request.Skill = res.Plan.Definition.Key
	}
	if skillFWHasBlockingIssue(res.Issues) {
		ledger[req.Key] = res
		return res
	}
	if settle {
		if len(res.Plan.Cost) != 0 {
			res.Issues = append(res.Issues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "settlement cannot carry CastCommit lines")...)
			ledger[req.Key] = res
			return res
		}
	} else {
		rt.State.SkillFWNoteCastActor(res.CastID, req.Actor)
		var issues []SkillFWIssue
		res.Commit, issues = rt.State.CommitCast(SkillFWCastCommit{CastID: res.CastID, Lines: res.Plan.Cost})
		res.Issues = append(res.Issues, issues...)
		if !res.Commit.Applied {
			ledger[req.Key] = res
			return res
		}
	}
	res.Terminal = SkillFWTerminalCompleted
	parent, cursor := rt.currentResult, rt.skillFWOperationCursor
	rt.currentResult, rt.skillFWOperationCursor = &res, skillFWOperationCursor{}
	// A panic after commitment still consumes the ingress key. Preserve partial
	// facts without swallowing the panic or executing projection a second time.
	finished := false
	defer func() {
		rt.currentResult, rt.skillFWOperationCursor = parent, cursor
		if !finished {
			res.Terminal = SkillFWTerminalPartialAbort
			res.Issues = append(res.Issues, skillFWLiveIssue(SkillFWCodeInvocationAborted, "interrupted after commitment")...)
			ledger[req.Key] = res
		}
	}()
	for _, op := range res.Plan.Operations {
		if len(res.Operations) >= skillFWMaxOperationSeq {
			res.Issues = append(res.Issues, skillFWLiveIssue(SkillFWCodeInvocationAborted, "operation sequence exhausted")...)
			res.Terminal = SkillFWTerminalPartialAbort
			break
		}
		entry := rt.beginOpLocked(&res, op)
		if rt.trace != nil {
			traceOp = rt.traceOperation(&res, op, entry)
		}
		issues := execute(rt, op, &res)
		if rt.trace != nil {
			traceOp.finishOperation(rt, &res, entry.InvocationID, issues)
			traceOp = skillFWTraceScope{}
		}
		res.Issues = append(res.Issues, issues...)
		rt.finishOpLocked(&res, req.Actor, entry, fmt.Sprintf("%s:%s:%d", res.Origin.Kind, req.Key, entry.InvocationID), "live:"+string(op.Kind), true)
		if skillFWHasBlockingIssue(issues) {
			res.Terminal = SkillFWTerminalPartialAbort
			break
		}
	}
	// Project partial facts as well. It must not run another business operation.
	projectionIssues := project(rt, &res)
	res.Issues = append(res.Issues, projectionIssues...)
	if skillFWHasBlockingIssue(res.Issues) {
		res.Terminal = SkillFWTerminalPartialAbort
	}
	ledger[req.Key] = res
	finished = true
	return res
}

// DeltaLocked fills the active operation's origin and invocation once. Resource
// gains belong to effects (SkillFWFieldCP), never to CastCommit.
func (rt *SkillFWLiveRuntime) DeltaLocked(res *SkillFWLiveResult, target SkillFWActorRef, batch uint16, lines []SkillFWDeltaLine) SkillFWStateDelta {
	op := rt.operationLocked(res)
	id, scope := res.CastID, SkillFWIdemScopeCast
	if res.SettlementID != 0 {
		id, scope = res.SettlementID, SkillFWIdemScopeSettlement
	}
	return SkillFWStateDelta{IdemKey: SkillFWDeltaIdemKey{BattleID: int64(rt.Engine.BattleID), CastOrSettlementID: id, Scope: scope, Effect: op.Effect, InvocationID: op.InvocationID, Target: target, BatchSeq: batch}, Lines: lines}
}

// ActiveBuffDeltaLocked builds a collision-free SkillFWStateDelta for active_buffs
// and dispel/steal operations. Inside a committed SkillFWRunCast/Settlement frame,
// it binds to the active operation's CastID/SettlementID, Scope, Effect and
// InvocationID with a per-invocation monotonic BatchSeq (1,2,...); when called
// directly outside a live frame (rt.currentResult == nil, e.g. unit tests), it
// registers actor/target via ActorLocked and allocates a high-bit compat
// CastOrSettlementID ((1<<63)|seq) so repeated direct calls never collide.
func (rt *SkillFWLiveRuntime) ActiveBuffDeltaLocked(actor, target *CombatFighter, sk *CombatSkill, lines []SkillFWDeltaLine) (SkillFWStateDelta, bool) {
	if rt == nil || rt.Engine == nil || target == nil || len(lines) == 0 {
		return SkillFWStateDelta{}, false
	}
	targetRef := rt.ActorLocked(target)
	if actor != nil {
		rt.ActorLocked(actor)
	}
	var key SkillFWDeltaIdemKey
	if res := rt.currentResult; res != nil && len(res.Operations) > 0 {
		op := rt.operationLocked(res)
		id, scope := res.CastID, SkillFWIdemScopeCast
		if res.SettlementID != 0 {
			id, scope = res.SettlementID, SkillFWIdemScopeSettlement
		}
		if rt.lastActiveInv != op.InvocationID {
			rt.lastActiveInv = op.InvocationID
			rt.activeOpSubSeq = 0
		}
		rt.activeOpSubSeq++
		key = SkillFWDeltaIdemKey{
			BattleID:           int64(rt.Engine.BattleID),
			CastOrSettlementID: id,
			Scope:              scope,
			Effect:             op.Effect,
			InvocationID:       op.InvocationID,
			Target:             targetRef,
			BatchSeq:           rt.activeOpSubSeq,
		}
	} else {
		rt.activeCompatSeq++
		var skKey SkillFWSkillKey
		if sk != nil && sk.OverviewID > 0 {
			isEnemy := false
			if actor != nil {
				isEnemy = actor.usesEnemySkillDefinitions()
			} else {
				isEnemy = target.usesEnemySkillDefinitions()
			}
			skKey = SkillFWLiveSkillKey(isEnemy, sk.OverviewID, sk.SkillLevel)
		}
		key = SkillFWDeltaIdemKey{
			BattleID:           int64(rt.Engine.BattleID),
			CastOrSettlementID: (uint64(1) << 63) | rt.activeCompatSeq,
			Scope:              SkillFWIdemScopeCast,
			Effect:             SkillFWEffectKey{Skill: skKey, Slot: 6},
			InvocationID:       rt.activeCompatSeq,
			Target:             targetRef,
			BatchSeq:           1,
		}
	}
	return SkillFWStateDelta{IdemKey: key, Lines: lines}, true
}

// ApplyActiveBuffDeltaLocked builds a SkillFWStateDelta via ActiveBuffDeltaLocked
// and submits it through rt.State.ApplyDelta.
func (rt *SkillFWLiveRuntime) ApplyActiveBuffDeltaLocked(actor, target *CombatFighter, sk *CombatSkill, lines []SkillFWDeltaLine) (SkillFWDeltaOutcome, []SkillFWIssue, bool) {
	delta, ok := rt.ActiveBuffDeltaLocked(actor, target, sk, lines)
	if !ok {
		return SkillFWDeltaOutcome{}, nil, false
	}
	outs, issues := rt.State.ApplyDelta([]SkillFWStateDelta{delta})
	if len(outs) == 0 {
		return SkillFWDeltaOutcome{}, issues, false
	}
	return outs[0], issues, true
}
