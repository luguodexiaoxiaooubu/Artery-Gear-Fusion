package combat

import "maps"

// IDs are local to one trace. The real queues are authoritative. A fresh
// trace owns no earlier turn metadata, and cannot start during a t35 drain.
type skillFWTraceCausality struct {
	turn, pops, selected uint64
	turns                map[uint64]skillFWTurnOrigin
	chases               map[SkillFWActorRef]uint64
}
type skillFWTurnOrigin struct{ ordinal, id uint64 }

func (e *CombatEngine) traceBook() *skillFWTrace {
	if e.skillFWLive != nil {
		return e.skillFWLive.trace
	}
	return nil
}

// A delayed parent is a fact about the entry, not the scope to restore.
func (rt *SkillFWLiveRuntime) traceLinked(f SkillFWTraceEntry, parent uint64) skillFWTraceScope {
	s := rt.traceOpen(f)
	if parent != 0 {
		s.entry().Parent = parent
	}
	return s
}

func (e *CombatEngine) traceExtra(req t35ExtraReq, status string) uint64 {
	if e != nil && e.observations != nil {
		e.observeLocked(BattleEvent{Kind: "extra_attack", Reason: status, Actor: int32(req.actorRef.Pos), Slot: req.slot, Target: req.targetPos, Counter: req.counter})
	}
	if e.traceBook() == nil {
		return 0
	}
	s := e.skillFWLive.traceOpen(SkillFWTraceEntry{Kind: "queued", Event: "extra-attack", Actor: req.actorRef, ActorID: req.actor})
	s.close(status, nil)
	return s.id
}
func (e *CombatEngine) traceRunExtra(req t35ExtraReq, run func(t35ExtraReq) *SkillExecutionResult) *SkillExecutionResult {
	if e != nil && e.observations != nil {
		e.observeLocked(BattleEvent{Kind: "extra_attack", Reason: "dispatch", Actor: int32(req.actorRef.Pos), Slot: req.slot, Target: req.targetPos, Counter: req.counter})
	}
	if e.traceBook() == nil {
		return run(req)
	}
	e.traceBook().finishQueue(req.traceParent, "consumed")
	s := e.skillFWLive.traceLinked(SkillFWTraceEntry{Kind: "dispatch", Event: "extra-attack", Actor: req.actorRef, ActorID: req.actor}, req.traceParent)
	status := "interrupted"
	defer func() { s.close(status, nil) }()
	res := run(req)
	status = "aborted"
	if res != nil && res.ErrorCode == 0 {
		status = "completed"
	}
	return res
}

func (e *CombatEngine) traceTurnQueued(actor *CombatFighter) {
	if e != nil && e.observations != nil && actor != nil {
		e.observeLocked(BattleEvent{Kind: "extra_turn", Reason: "queued", Actor: actor.Position, ActorSide: actor.Side})
	}
	t := e.traceBook()
	if t == nil {
		return
	}
	s := e.skillFWLive.traceOpen(SkillFWTraceEntry{Kind: "queued", Event: "extra-turn", Actor: actor.skillFWActor, ActorID: actor.ID})
	s.close("queued", nil)
	// Index by absolute FIFO position, including pre-enable and dead entries.
	// Check the ordinal on reuse so a clipped link cannot point into the future.
	if t.turns == nil {
		t.turns = make(map[uint64]skillFWTurnOrigin)
	}
	n := t.pops + uint64(len(e.extraTurnQueue))
	t.turns[n%uint64(len(t.ring))] = skillFWTurnOrigin{n, s.id}
}
func (e *CombatEngine) traceTurnPopped(alive bool) {
	t := e.traceBook()
	if t == nil {
		return
	}
	t.pops++
	t.selected = 0
	i := t.pops % uint64(len(t.ring))
	if link := t.turns[i]; link.ordinal == t.pops {
		delete(t.turns, i)
		t.selected = link.id
	}
	if alive {
		t.finishQueue(t.selected, "consumed")
	} else {
		t.finishQueue(t.selected, "skipped")
		e.skillFWLive.traceLinked(SkillFWTraceEntry{Kind: "dispatch", Event: "extra-turn"}, t.selected).close("skipped", nil)
		t.selected = 0
	}
}

func (rt *SkillFWLiveRuntime) traceSelectTurn(u *CombatFighter, extra bool) {
	if e := rt.Engine; e != nil && e.observations != nil && u != nil {
		e.observeLocked(BattleEvent{Kind: "turn", Actor: u.Position, ActorSide: u.Side, Extra: extra, Before: u.HP})
	}
	t := rt.trace
	if t == nil {
		return
	}
	event := "turn"
	parent := uint64(0)
	if extra {
		event = "extra-turn"
		parent = t.selected
	}
	t.selected = 0
	s := rt.traceLinked(SkillFWTraceEntry{Kind: "dispatch", Event: event, Actor: u.skillFWActor, ActorID: u.ID}, parent)
	s.close("selected", nil)
	t.turn = s.id
}
func (e *CombatEngine) traceResetTurns() {
	if t := e.traceBook(); t != nil {
		// Only resident facts can be updated. Walk the bounded ring in
		// slot order, independent of map iteration and business queue size.
		if len(t.turns) > 0 {
			for i := range t.ring {
				f := &t.ring[i]
				if f.Event == "extra-turn" {
					t.finishQueue(f.ID, "reset")
				}
			}
		}
		t.turn, t.pops, t.selected = 0, 0, 0
		t.turns = nil
	}
}

func (e *CombatEngine) tracePendingChase(ref SkillFWActorRef) {
	t := e.traceBook()
	if t == nil || t.chases[ref] != 0 {
		return
	}
	s := e.skillFWLive.traceOpen(SkillFWTraceEntry{Kind: "queued", Event: "ryza-chase", Actor: ref})
	s.close("pending", nil)
	if t.chases == nil {
		t.chases = make(map[SkillFWActorRef]uint64)
	}
	// When capacity is exhausted at least one origin has already left
	// the ring. Evict only those origins, never a different live parent.
	if len(t.chases) == len(t.ring) {
		maps.DeleteFunc(t.chases, func(_ SkillFWActorRef, id uint64) bool {
			return s.id-id >= uint64(len(t.ring))
		})
	}
	t.chases[ref] = s.id
}
func (e *CombatEngine) traceTakeChase(ref SkillFWActorRef) uint64 {
	if t := e.traceBook(); t != nil {
		id := t.chases[ref]
		delete(t.chases, ref)
		t.finishQueue(id, "skipped")
		return id
	}
	return 0
}
func (e *CombatEngine) traceChase(ref SkillFWActorRef, parent uint64, run func() bool) {
	if e.traceBook() == nil {
		run()
		return
	}
	e.traceBook().finishQueue(parent, "consumed")
	s := e.skillFWLive.traceLinked(SkillFWTraceEntry{Kind: "dispatch", Event: "ryza-chase", Actor: ref}, parent)
	status := "interrupted"
	defer func() { s.close(status, nil) }()
	statusOK := run()
	status = "aborted"
	if statusOK {
		status = "completed"
	}
}

// Only rewrite the original queue fact if it is still resident. A recycled
// ring slot or a request already executing during panic must not be touched.
func (t *skillFWTrace) finishQueue(id uint64, status string) {
	if id == 0 {
		return
	}
	f := &t.ring[(id-1)%uint64(len(t.ring))]
	if f.ID == id && f.Kind == "queued" && (f.Status == "queued" || f.Status == "pending" || f.Status == "skipped" && f.Event == "ryza-chase") {
		f.Status = status
	}
}
func (e *CombatEngine) traceRollbackDrain(before map[SkillFWActorRef]uint64) {
	if t := e.traceBook(); t != nil {
		for _, req := range e.t35Queue {
			t.finishQueue(req.traceParent, "rolled-back")
		}
		if len(t.chases) > 0 {
			for i := range t.ring {
				f := &t.ring[i]
				if f.Event == "ryza-chase" && t.chases[f.Actor] == f.ID && before[f.Actor] != f.ID {
					t.finishQueue(f.ID, "rolled-back")
				}
			}
		}
		t.chases = before
	}
}

// SkillFWDiagnosticSnapshot is a detached, offline view. No runtime, fighter,
// request key, or writable slice from the live battle is exported.
type SkillFWDiagnosticSnapshot struct {
	Trace SkillFWTraceSnapshot
	Rolls []SkillFWRollRecord
}

// SkillFWDiagnosticsLocked is intended for explicitly enabled offline captures.
// Routine readers should use the bounded ledger page API instead.
func (rt *SkillFWLiveRuntime) SkillFWDiagnosticsLocked() SkillFWDiagnosticSnapshot {
	if rt.trace == nil {
		return SkillFWDiagnosticSnapshot{}
	}
	out := SkillFWDiagnosticSnapshot{Trace: rt.SkillFWTraceSnapshotLocked()}
	if rt.RNG != nil {
		out.Rolls = rt.RNG.SkillFWRollLedger()
	}
	return out
}
