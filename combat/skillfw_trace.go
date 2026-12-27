package combat

import (
	"strings"
)

// SkillFWTraceMax bounds retained facts per battle. Tracing is opt-in and
// uses the existing battle lock. No request payload, fighter or panic escapes.
const SkillFWTraceMax = 4096

type SkillFWTraceEntry struct {
	ActorID                                       int32 // Native requests without a bound generation still carry a fighter ID.
	ID, Parent                                    uint64
	Kind, Status                                  string
	Wave, Round                                   int32
	CastID, SettlementID, SupportID, InvocationID uint64
	Actor, Target                                 SkillFWActorRef
	Effect                                        SkillFWEffectKey
	Operation                                     SkillFWOpKind
	Event, Cause                                  string
	Issue                                         SkillFWIssueCode
	AppliedCount                                  int32
	Axis                                          SkillFWAxisResult
	Outcome                                       SkillFWEffectOutcome
}
type SkillFWTraceSnapshot struct {
	Dropped uint64
	Entries []SkillFWTraceEntry
}

type skillFWTrace struct {
	skillFWTraceCausality
	ring        []SkillFWTraceEntry
	seq, active uint64
}

// SkillFWTraceEnableLocked starts a new trace. Reject a mid-dispatch reset
// so parent IDs cannot be spliced across sessions. Zero disables and releases.
func (rt *SkillFWLiveRuntime) SkillFWTraceEnableLocked(capacity int) bool {
	if rt.trace != nil && rt.trace.active != 0 || rt.Engine != nil && (rt.Engine.t35Draining || len(rt.Engine.t35Queue) > 0) {
		return false
	}
	if capacity < 0 || capacity > SkillFWTraceMax || len(rt.pendingRequests) > 0 || rt.reactionDepth != 0 || rt.currentResult != nil {
		return false
	}
	if capacity == 0 {
		rt.trace = nil
		return true
	}
	rt.trace = &skillFWTrace{ring: make([]SkillFWTraceEntry, capacity)}
	return true
}
func (rt *SkillFWLiveRuntime) SkillFWTraceSnapshotLocked() SkillFWTraceSnapshot {
	t := rt.trace
	if t == nil {
		return SkillFWTraceSnapshot{}
	}
	cap := uint64(len(t.ring))
	n := min(cap, t.seq)
	s := SkillFWTraceSnapshot{Dropped: t.seq - n, Entries: make([]SkillFWTraceEntry, n)}
	for i := range s.Entries {
		s.Entries[i] = t.ring[(s.Dropped+uint64(i))%cap]
	}
	return s
}

// Keep the active parent outside the ring. An overwritten scope must restore
// its caller but may never overwrite a newer record in its old slot.
type skillFWTraceScope struct {
	book       *skillFWTrace
	id, parent uint64
	start      int
}

func (rt *SkillFWLiveRuntime) traceOpen(f SkillFWTraceEntry) skillFWTraceScope {
	t := rt.trace
	t.seq++
	caller := t.active
	f.ID, f.Parent, f.Status = t.seq, caller, "running"
	if caller == 0 && t.turn != 0 && rt.Engine != nil && rt.Engine.CurrentActor != nil &&
		f.Actor != (SkillFWActorRef{}) && rt.Engine.CurrentActor.skillFWActor == f.Actor &&
		(f.Kind == "cast" || f.Kind == "settlement" || f.Kind == "queued" || f.Kind == "request") {
		f.Parent = t.turn
	}
	if rt.Engine != nil {
		f.Wave, f.Round = rt.Engine.Wave, rt.Engine.Round
	}
	t.active = f.ID
	t.ring[(f.ID-1)%uint64(len(t.ring))] = f
	return skillFWTraceScope{book: t, id: f.ID, parent: caller}
}
func (s skillFWTraceScope) entry() *SkillFWTraceEntry {
	if s.book == nil {
		return nil
	}
	f := &s.book.ring[(s.id-1)%uint64(len(s.book.ring))]
	if f.ID != s.id {
		return nil
	}
	return f
}
func (s skillFWTraceScope) close(status string, issues []SkillFWIssue) {
	if s.book == nil {
		return
	}
	s.book.active = s.parent
	if f := s.entry(); f != nil {
		f.Status = status
		for _, issue := range issues {
			if issue.Blocking {
				f.Issue = issue.Code
				break
			}
		}
	}
}
func (rt *SkillFWLiveRuntime) traceCached(r *SkillFWLiveResult) {
	if rt.trace == nil {
		return
	}
	rt.traceOpen(SkillFWTraceEntry{Kind: "request", Actor: r.Request.Actor, CastID: r.CastID, SettlementID: r.SettlementID}).close("replayed", r.Issues)
}
func (rt *SkillFWLiveRuntime) traceMismatch(actor SkillFWActorRef, id int32) {
	if rt.trace == nil {
		return
	}
	rt.traceOpen(SkillFWTraceEntry{Kind: "request", Actor: actor, ActorID: id, Issue: SkillFWCodeIdemKeyMismatch}).close("mismatch", nil)
}
func (rt *SkillFWLiveRuntime) traceSuppressed(r *SkillFWLiveResult, owner SkillFWActorRef, k SkillFWEffectKey, event SkillAllEvent, status string) {
	if rt.trace == nil {
		return
	}
	scope := rt.traceOpen(SkillFWTraceEntry{Kind: "event", Actor: owner, CastID: r.CastID, SettlementID: r.SettlementID, Effect: k, Event: skillFWTraceText(event.Name), Cause: skillFWTraceText(event.Causal)})
	scope.close(status, nil)
}
func skillFWTraceText(v string) string {
	prefix := v[:min(128, len(v))]
	// Strip incomplete or invalid encodings, including a final split rune.
	return strings.Clone(strings.ToValidUTF8(prefix, ""))
}
func (rt *SkillFWLiveRuntime) traceOperation(r *SkillFWLiveResult, op SkillFWLiveOperation, entry SkillFWOp) skillFWTraceScope {
	f := SkillFWTraceEntry{Kind: "operation", Actor: r.Request.Actor, CastID: r.CastID, SettlementID: r.SettlementID, InvocationID: entry.InvocationID, Effect: entry.Effect, Operation: op.Kind}
	if len(entry.Targets) > 0 {
		f.Target = entry.Targets[0]
	}
	if step, ok := op.Data.(SkillAllStep); ok {
		f.Actor = step.Owner
		if step.Event.Name != "" {
			f.Kind = "event"
			f.Event = skillFWTraceText(step.Event.Name)
			f.Cause = skillFWTraceText(step.Event.Causal)
		}
	}
	s := rt.traceOpen(f)
	s.start = len(r.Effects)
	return s
}
func (s skillFWTraceScope) finishOperation(rt *SkillFWLiveRuntime, r *SkillFWLiveResult, inv uint64, issues []SkillFWIssue) {
	if s.book == nil {
		return
	}
	// Nested events share the frame. Attribute facts only to their own invocation.
	for i := s.start; i < len(r.Effects); i++ {
		fact := &r.Effects[i]
		if fact.InvocationID != inv {
			continue
		}
		f := SkillFWTraceEntry{Kind: "effect", Actor: fact.Actor, CastID: r.CastID, SettlementID: r.SettlementID, InvocationID: inv, Effect: fact.Effect, Outcome: fact.Outcome, AppliedCount: fact.AppliedCount}
		if len(fact.Targets) > 0 {
			f.Target = fact.Targets[0]
		}
		if len(fact.Axes) == 0 {
			rt.traceOpen(f).close("recorded", fact.Issues)
		}
		for _, axis := range fact.Axes {
			f.Axis = axis
			rt.traceOpen(f).close("recorded", fact.Issues)
		}
	}
	status := "completed"
	if skillFWHasBlockingIssue(issues) {
		status = "blocked"
	}
	s.close(status, issues)
}
