package combat

// The live model represents permanence with a nonpositive Duration. Detached
// statuses use Total, so a finite clock can arrive with zero turns remaining.
type statusClockStep struct {
	remaining       int32
	ticked, expired bool
}

// Excluded application sequences are filtered before this step. The first
// eligible visit consumes skip, even for a paused or permanent instance.
func stepStatusClock(remaining int32, skip, paused, finite bool) statusClockStep {
	step := statusClockStep{remaining: remaining}
	if skip || paused || !finite {
		return step
	}
	if remaining > 0 {
		step.remaining--
		step.ticked = true
	}
	step.expired = step.remaining <= 0
	return step
}

func (b *CombatBuff) periodicAtOwnerStart() bool {
	if b == nil || b.Duration <= 0 || b.EffectID == PseudoBuffEffectShield || isShieldBuffState(b.StateID) {
		return false
	}
	if inf, ok := resolveBuffInfluence(&BuffSpec{EffectID: b.EffectID}); ok {
		return IsHPGainInfluence(inf) || (b.TickValue > 0 && IsHPLossInfluence(inf))
	}
	return b.StateID == buffStateCorrosion150980101 || isDOTOrHOTBuffState(b.StateID)
}

func refreshedDuration(old, incoming int32) int32 {
	if old > 0 && incoming > 0 {
		return max(old, incoming)
	}
	return incoming
}

// A shield amount and its clock must stay paired. Distinct expiration
// windows compete for the largest remaining amount, never add together.
func (b *CombatBuff) refreshTarget(incoming *CombatBuff) bool {
	return b != nil && !b.IndependentInstance && b.StateID == incoming.StateID &&
		// A support aura must be removable without consuming another source's state.
		(b.Label == "support-aura") == (incoming.Label == "support-aura") &&
		(b.Duration > 0) == (incoming.Duration > 0) &&
		(b.Uses > 0 || incoming.Uses > 0 || !isShieldBuffState(b.StateID) || b.Duration <= 0 ||
			(b.Duration == incoming.Duration && b.SkipFirstTick == incoming.SkipFirstTick)) &&
		(b.StateID != 0 || b.Label == incoming.Label)
}

// Incoming owns its modifiers. Keep the destination pointer and label. Only a
// new application replaces its identity. A transfer keeps the destination key.
func (b *CombatBuff) refreshPayload(incoming *CombatBuff) {
	b.Duration = refreshedDuration(b.Duration, incoming.Duration)
	b.IsNew = true
	b.Mods = incoming.Mods
	b.EffectID = incoming.EffectID
	if isShieldBuffState(incoming.StateID) {
		b.TickValue = max(b.TickValue, incoming.TickValue)
	} else {
		b.TickValue = incoming.TickValue
	}
	b.SourceAtkSnapshot = incoming.SourceAtkSnapshot
	if incoming.Uses > 0 {
		b.Uses = incoming.Uses
	}
	b.SourceSide, b.SourcePos = incoming.SourceSide, incoming.SourcePos
	b.sourceID, b.sourceShowID = incoming.sourceID, incoming.sourceShowID
	b.detachedSourcePos = incoming.detachedSourcePos
	b.SkipFirstTick = incoming.SkipFirstTick
}

func (e *CombatEngine) nextBuffSequenceLocked() uint64 {
	e.buffApplySeq++
	return e.buffApplySeq
}

func (e *CombatEngine) buffCastKeyLocked(side UnitSide, pos, stateID int32) BuffApplicationKey {
	return BuffApplicationKey{
		SessionID: e.SessionID, Round: e.Round, Action: e.currentActionIdentityLocked(),
		TargetSide: side, TargetPos: pos, BuffID: stateID,
	}
}

func (f *CombatFighter) sameCastInstances(stateID int32, key BuffApplicationKey) (count int, latest *CombatBuff) {
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Uses == 0 && sameCastApplication(b.Application, key) {
			count++
			if latest == nil || b.Application.Seq > latest.Application.Seq {
				latest = b
			}
		}
	}
	return count, latest
}

// A zero identity is the legacy remove-by-state request. A stale nonzero
// identity cannot consume a later application, even during death cleanup.
func (want *SkillFWStatusInstance) matchesApplication(stateID int32, seq uint64) bool {
	return want.StateID == stateID && (want.ApplyIdentity == 0 || want.ApplyIdentity == seq)
}

// Record the effective duration once at application time. A shorter refresh
// can inherit a longer remaining lifetime. Subsequent ticks only change b.
func (s *SkillFWLiveState) bindStatusMetaLocked(b *CombatBuff, meta SkillFWLiveStatusMeta) {
	if b.Duration <= 0 || meta.Total < b.Duration {
		meta.Total = b.Duration
	}
	s.StatusMeta[b] = meta
}

func (step statusClockStep) record(out *SkillFWLifecycleOutcome) {
	if out == nil {
		return
	}
	if step.ticked {
		out.Ticked++
	}
	if step.expired {
		out.Expired++
	}
}
