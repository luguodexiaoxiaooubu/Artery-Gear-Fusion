package combat

// Bound synchronous stack growth only. This does not limit siblings, ordinary
// turns, or the separate FIFO for extra attacks. Per-skill limits still apply.
const skillFWMaxDispatchDepth = 64

// SkillFWOp.Seq is a one-based uint16.
const skillFWMaxOperationSeq = 1<<16 - 1

type skillFWRequestKind uint8

const (
	liveCastRequest skillFWRequestKind = iota
	liveSettlementRequest
	liveSupportRequest
)

type skillFWRequestID struct {
	kind skillFWRequestKind
	key  string
}

// The terminal ledger cannot detect a reentrant request during preparation,
// execution or projection. Never publish a refusal under the outer request key.
func (rt *SkillFWLiveRuntime) admissionIssue(id skillFWRequestID) []SkillFWIssue {
	if len(rt.pendingRequests)+rt.reactionDepth >= skillFWMaxDispatchDepth {
		return skillFWLiveIssue(SkillFWCodeInvocationAborted, "synchronous reaction depth exceeded")
	}
	for _, pending := range rt.pendingRequests {
		if pending == id {
			return skillFWLiveIssue(SkillFWCodeLegacyReentered, "live request already in progress")
		}
	}
	return nil
}

func (rt *SkillFWLiveRuntime) leaveRequestLocked() {
	i := len(rt.pendingRequests) - 1
	rt.pendingRequests[i] = skillFWRequestID{}
	rt.pendingRequests = rt.pendingRequests[:i]
}

// Operations are a history in admission order. The active operation can be
// earlier in the slice once a nested event has finished. Keep the index, not
// a pointer into a slice which may be reallocated while executing an effect.
type skillFWOperationCursor struct {
	currentInvocation uint64
	opIndex           int
	lastActiveInv     uint64
	activeOpSubSeq    uint16
}

func (rt *SkillFWLiveRuntime) operationLocked(res *SkillFWLiveResult) SkillFWOp {
	if rt.currentResult == res && rt.currentInvocation != 0 {
		return res.Operations[rt.opIndex]
	}
	// Synthetic or already completed frames have no active cursor.
	return res.Operations[len(res.Operations)-1]
}

func (rt *SkillFWLiveRuntime) recordOpLocked(history *SkillFWOpSequence, op SkillFWLiveOperation) SkillFWOp {
	rt.invocationSeq++
	entry := SkillFWOp{Seq: uint16(len(*history) + 1), Kind: op.Kind, Effect: op.Effect, InvocationID: rt.invocationSeq,
		Targets: append([]SkillFWActorRef(nil), op.Targets...)}
	*history = append(*history, entry)
	return entry
}

func (rt *SkillFWLiveRuntime) beginOpLocked(res *SkillFWLiveResult, op SkillFWLiveOperation) SkillFWOp {
	entry := rt.recordOpLocked(&res.Operations, op)
	rt.skillFWOperationCursor = skillFWOperationCursor{currentInvocation: entry.InvocationID, opIndex: len(res.Operations) - 1}
	return entry
}

// Effects are synchronous. Completion records use postorder, so a reaction
// finishes before the event which triggered it. Failed attempts retain facts.
func (rt *SkillFWLiveRuntime) finishOpLocked(res *SkillFWLiveResult, owner SkillFWActorRef, entry SkillFWOp, causal, executor string, includeTargets bool) {
	rt.eventSeq++
	ev := SkillFWEventRecord{Seq: rt.eventSeq, CastID: res.CastID, Actor: owner, TriggerOwner: owner,
		Source: entry.Effect, CausalKey: causal, ExecutorID: executor}
	if includeTargets && len(entry.Targets) > 0 {
		ev.PrimaryTarget = entry.Targets[0]
		ev.CurrentTarget = entry.Targets[len(entry.Targets)-1]
	}
	res.Events = append(res.Events, ev)
}

type skillFWEventFrame struct{ cast, settlement uint64 }

// A replay can reconstruct the same logical frame in a fresh Go value.
// Only accepted deliveries allocate an entry. Unnumbered frames stay local.
func (rt *SkillFWLiveRuntime) bindEventFrameLocked(res *SkillFWLiveResult) {
	id := skillFWEventFrame{res.CastID, res.SettlementID}
	if id == (skillFWEventFrame{}) {
		return
	}
	if history := rt.eventFrames[id]; history != nil {
		res.deliveries = history
	} else if res.deliveries != nil {
		if rt.eventFrames == nil {
			rt.eventFrames = make(map[skillFWEventFrame]map[skillAllEventKey]bool)
		}
		rt.eventFrames[id] = res.deliveries
	}
}

func (rt *SkillFWLiveRuntime) deliveredLocked(res *SkillFWLiveResult, key skillAllEventKey) bool {
	rt.bindEventFrameLocked(res)
	return res.deliveries[key]
}

func (rt *SkillFWLiveRuntime) claimDeliveryLocked(res *SkillFWLiveResult, key skillAllEventKey) bool {
	rt.bindEventFrameLocked(res)
	first := res.deliveries == nil
	if !res.claimEventLocked(key) {
		return false
	}
	if first {
		rt.bindEventFrameLocked(res)
	}
	return true
}

func (res *SkillFWLiveResult) claimEventLocked(key skillAllEventKey) bool {
	if res.deliveries[key] {
		return false
	}
	if res.deliveries == nil {
		res.deliveries = make(map[skillAllEventKey]bool)
	}
	res.deliveries[key] = true
	return true
}
