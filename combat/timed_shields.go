package combat

// A positive-duration Shield action is a timed grant. Preserve its original
// owner, roll, target and magnitude. Raw shield deltas have no such clock.
func timedShieldDelta(source SkillFWActorRef, stateID, turns int32, amount int64, skip bool) SkillFWDeltaLine {
	if stateID == 0 {
		stateID = buffStateShield
	}
	return SkillFWDeltaLine{Field: SkillFWFieldStatus, Op: SkillFWDeltaAdd, Buff: &SkillFWStatusInstance{
		StateID: stateID, Space: SkillFWSpaceBuffState, Source: source,
		Remaining: SkillFWLifetime{Total: turns, Remaining: turns}, Applied: SkillFWAppliedPayload{Value: amount},
		SkipFirstTick: skip,
	}}
}
