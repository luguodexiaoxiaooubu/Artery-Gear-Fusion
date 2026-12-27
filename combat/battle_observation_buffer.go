package combat

// BattleEvent describes one observable battle event.
type BattleEvent struct {
	MaxHP                                                   int32
	Backed, Direct, Support                                 int32
	Clock, Detail                                           string
	Effective, Excess                                       int32
	Condition, Priority, Error, Deaths, Index, NextStrike   int32
	Active, SkipFirst, Counter, Invincible, Dodged, Marked  bool
	Application                                             uint64
	Attack                                                  int64
	Multiplier, Mitigation, Critical                        float64
	Defense, Weapon, Cat, Reduced, Final, Absorb, Reflected int32
	Seq                                                     uint64
	Kind, Reason                                            string
	Round, Wave                                             int32
	ActorSide, TargetSide                                   UnitSide
	Actor, Target, Skill, Slot                              int32
	State, Before, After, Uses                              int32
	Duration, Value                                         int32
	Nested, Extra                                           bool
}

// BattleRecording is an ordered snapshot of retained events and eviction count.
type BattleRecording struct {
	Events  []BattleEvent
	Dropped uint64
}

// battleBuffer is a fixed-capacity ring buffer of battle events.
// Callers are responsible for synchronizing access to it.
type battleBuffer struct {
	events  []BattleEvent
	start   int
	nextSeq uint64
	dropped uint64
}

// newBattleBuffer allocates a buffer with the given capacity.
// A nil buffer is returned when capacity is outside 1..4096.
func newBattleBuffer(capacity int) *battleBuffer {
	if capacity < 1 || capacity > 4096 {
		return nil
	}
	return &battleBuffer{
		events:  make([]BattleEvent, 0, capacity),
		nextSeq: 1,
	}
}

// add assigns the next sequence number and appends the event, evicting the
// oldest event when the buffer is full. It is safe to call on a nil receiver.
func (b *battleBuffer) add(event BattleEvent) {
	if b == nil {
		return
	}
	event.Seq = b.nextSeq
	b.nextSeq++

	if len(b.events) < cap(b.events) {
		b.events = append(b.events, event)
		return
	}

	b.events[b.start] = event
	b.start++
	if b.start == len(b.events) {
		b.start = 0
	}
	b.dropped++
}

// snapshot returns an isolated copy of the retained events in chronological
// order together with the cumulative number of evicted events.
func (b *battleBuffer) snapshot() BattleRecording {
	if b == nil || len(b.events) == 0 {
		return BattleRecording{}
	}

	events := make([]BattleEvent, len(b.events))
	n := copy(events, b.events[b.start:])
	copy(events[n:], b.events[:b.start])

	return BattleRecording{
		Events:  events,
		Dropped: b.dropped,
	}
}
