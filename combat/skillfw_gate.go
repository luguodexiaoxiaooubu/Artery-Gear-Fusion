package combat

// A verdict describes eligibility, never permission to execute a legacy cast.
// Use the caller's issues verbatim. Cached slices are immutable, and assembly
// copies borrowed issues before returning them to a mutable caller.
func skillFWDecision(key SkillFWEffectKey, enabled bool, issues []SkillFWIssue) SkillFWEnableDecision {
	owner := SkillFWOwnNew
	if !enabled {
		owner = SkillFWOwnLegacy
	}
	return SkillFWEnableDecision{Key: key, Enabled: enabled, Owner: owner, Issues: issues}
}

// Compilation, registry reads (including the sync.Once cache) and public
// gates agree on when the entire skill can run. Assembly still decides per slot.
func skillFWBuildSkillGateDecision(key SkillFWEffectKey, effects []SkillFWEnableDecision, issues []SkillFWIssue) SkillFWEnableDecision {
	enabled := len(effects) > 0 && !skillFWHasBlockingIssue(issues)
	for _, d := range effects {
		if !d.Enabled {
			enabled = false
			break
		}
	}
	return skillFWDecision(key, enabled, issues)
}

// Invalid keys, missing definitions and empty definitions all yield one
// skill-level entry. Preflight issues inform the reason but are not re-emitted.
func skillFWFreezeFallback(sk SkillFWSkillKey, pre, gate []SkillFWIssue, fallback SkillFWIssueCode) ([]SkillFWOwnershipEntry, []SkillFWIssue) {
	reasons := pre
	if len(gate) > 0 {
		reasons = make([]SkillFWIssue, 0, len(pre)+len(gate))
		reasons = append(reasons, pre...)
		reasons = append(reasons, gate...)
	}
	return []SkillFWOwnershipEntry{{Effect: SkillFWEffectKey{Skill: sk}, Owner: SkillFWOwnLegacy, Reason: skillFWJoinIssueCodes(reasons, string(fallback))}}, gate
}

// A custom source may supply a non-default owner on a passing decision.
// The assembly veto takes priority over a per-effect failure.
func skillFWFreezeEffect(dec SkillFWEnableDecision, preBlocked bool, preReason string) SkillFWOwnershipEntry {
	entry := SkillFWOwnershipEntry{Effect: dec.Key, Owner: dec.Owner, Reason: "gate_passed"}
	switch {
	case preBlocked:
		entry.Owner, entry.Reason = SkillFWOwnLegacy, preReason
	case !dec.Enabled:
		entry.Owner, entry.Reason = SkillFWOwnLegacy, skillFWJoinIssueCodes(dec.Issues, string(SkillFWCodeUnknownDomain))
	}
	return entry
}
