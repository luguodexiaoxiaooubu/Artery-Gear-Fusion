package combat

// EnableBattleRecording starts an isolated, in-memory diagnostic window.
// Call between actions. Zero disables and clears it. Invalid sizes leave it intact.
func (e *CombatEngine) EnableBattleRecording(capacity int) bool {
	if e == nil || capacity < 0 || capacity > 4096 {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.observations = newBattleBuffer(capacity)
	return true
}

func (e *CombatEngine) BattleRecording() BattleRecording {
	if e == nil {
		return BattleRecording{}
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.observations.snapshot()
}

func (e *CombatEngine) IsRecordingBattle() bool {
	if e == nil {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.observations != nil
}

// Never retain the raw player side. It can encode a player account.
func battleTeam(side UnitSide) UnitSide {
	switch side {
	case SideEnemy:
		return "enemy"
	case "":
		return ""
	default:
		return "ally"
	}
}
func (e *CombatEngine) observeLocked(v BattleEvent) {
	if e == nil || e.observations == nil {
		return
	}
	v.Round = e.Round
	v.Wave = e.Wave
	v.ActorSide = battleTeam(v.ActorSide)
	v.TargetSide = battleTeam(v.TargetSide)
	e.observations.add(v)
}

// RecordAutoDecision is used outside e.mu by the online and offline controllers.
// The caller supplies only stable reason codes from the selected branch.
func (e *CombatEngine) RecordAutoDecision(actor *CombatFighter, slot SkillPlanSlot, reason string, target int32) {
	if e == nil || actor == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.observations == nil {
		return
	}
	switch reason {
	case "unavailable", "cooldown", "locked", "no_ally", "energy", "special_gate", "condition", "basic_fallback", "selected", "boss_only", "self", "revive", "focus", "custom", "boss", "base", "fallback", "actor", "accepted", "rejected":
	default:
		reason = "unknown"
	}
	if reason == "selected" || reason == "basic_fallback" {
		for _, pos := range combatPositions() {
			if f := e.Players[pos]; f != nil && !f.IsDead {
				e.observeLocked(BattleEvent{Kind: "ally", Target: f.Position, TargetSide: f.Side, Before: f.HP, MaxHP: f.MaxHP, Slot: slot.SkillPos})
			}
		}
	}
	e.observeLocked(BattleEvent{Kind: "auto", Reason: reason, Actor: actor.Position, ActorSide: actor.Side, Slot: slot.SkillPos, Skill: slot.SkillID, Condition: slot.Condition, Priority: slot.Priority, Target: target})
}

func (e *CombatEngine) observeCastLocked(kind string, actor *CombatFighter, sk *CombatSkill, target int32, extra, nested bool, res *SkillExecutionResult) {
	if e == nil || e.observations == nil || actor == nil {
		return
	}
	v := BattleEvent{Kind: kind, Actor: actor.Position, ActorSide: actor.Side, Before: actor.HP, Target: target, Extra: extra, Nested: nested}
	if sk != nil {
		v.Slot = sk.SkillPos
		v.Skill = sk.OverviewID
	}
	if res != nil {
		v.Error = res.ErrorCode
		v.Value = int32(len(res.TargetHits))
		v.Deaths = int32(len(res.DeadUnits))
	}
	e.observeLocked(v)
}

func (e *CombatEngine) observeSupportLocked(reason string, before int32) {
	if e == nil || e.observations == nil {
		return
	}
	e.observeLocked(BattleEvent{Kind: "support", Reason: reason, Before: before, After: e.supportPt, Active: e.hasActiveSupportLocked(), NextStrike: e.supportNextStrikeRound, Duration: e.supportGuard.invincibleRounds})
}

func (e *CombatEngine) observeBuffLocked(action string, f *CombatFighter, b *CombatBuff, extra string) {
	if e == nil || e.observations == nil || f == nil || b == nil {
		return
	}
	v := BattleEvent{Kind: "status", Reason: action, ActorSide: b.SourceSide, Actor: b.SourcePos, TargetSide: f.Side, Target: f.Position, State: b.StateID, Duration: b.Duration, Uses: b.Uses, Value: b.TickValue, Application: uint64(b.Application.Seq), SkipFirst: b.SkipFirstTick}
	switch extra {
	case "reason=innate_immunity", "reason=immunity_or_ban_increase", "reason=support_immunity", "limited_invincible":
		v.Detail = extra
	}
	if len(extra) >= 14 && extra[:14] == "shield_broken:" {
		v.Detail = "shield_broken"
	}
	if action == "expire" && extra == "" {
		v.Clock = "turn"
	}
	if extra == "clock=wave" {
		v.Clock = "wave"
	} else if extra == "clock=turn" {
		v.Clock = "turn"
	}
	e.observeLocked(v)
}

func (t *damageTrace) observe() {
	e := t.Engine
	if e == nil || e.observations == nil {
		return
	}
	source := t.Source
	switch source {
	case "skill", "aux", "reflect", "weapon", "special", "dot", "heal", "regen", "hp_cost", "empathy", "t225_dmg", "t216mei", "rogue", "bonus", "b03_aux":
	default:
		source = "other"
	}
	v := BattleEvent{Kind: "damage", Reason: source, State: t.BuffID, Before: t.HpBefore, After: t.HpAfter, Value: t.Raw, Attack: t.BaseAtk, Multiplier: t.SkillMul, Defense: t.Def, Mitigation: t.Mitigation, Weapon: t.AfterWeapon, Cat: t.AfterSuperCat, Reduced: t.AfterReduce, Final: t.AfterDmgReduce, Absorb: t.ShieldAbsorb, Reflected: t.Reflected, Invincible: t.Invincible, Dodged: t.Dodged, Marked: t.Marked}
	if t.Heal {
		v.Kind = "heal"
		v.Value = t.requestedHeal
		v.Effective = v.After - v.Before
		if t.requestedHeal > 0 {
			v.Excess = max(0, v.Value-v.Effective)
		}
	}
	if t.Actor != nil {
		v.Actor = t.Actor.Position
		v.ActorSide = t.Actor.Side
	}
	if t.Target != nil {
		v.Target = t.Target.Position
		v.TargetSide = t.Target.Side
	}
	if t.Skill != nil {
		v.Skill = t.Skill.OverviewID
		v.Slot = t.Skill.SkillPos
	}
	e.observeLocked(v)
	for i, val := range t.SegVals {
		s := BattleEvent{Kind: "segment", Reason: v.Reason, State: v.State, Detail: v.Kind, Actor: v.Actor, ActorSide: v.ActorSide, Target: v.Target, TargetSide: v.TargetSide, Skill: v.Skill, Slot: v.Slot, Index: int32(i + 1), Value: val}
		if i < len(t.Rates) {
			s.Multiplier = t.Rates[i]
		}
		if i < len(t.CritMuls) {
			s.Critical = t.CritMuls[i]
		}
		e.observeLocked(s)
	}
}

// FirstBattleDifference returns a zero-based event index. Truncated recordings
// cannot prove equality even when their retained suffixes match.
func FirstBattleDifference(a, b BattleRecording) (index int, reason string) {
	if a.Dropped != 0 || b.Dropped != 0 {
		return -1, "truncated"
	}
	for i := 0; i < len(a.Events) && i < len(b.Events); i++ {
		if a.Events[i] != b.Events[i] {
			return i, "event"
		}
	}
	if len(a.Events) != len(b.Events) {
		return min(len(a.Events), len(b.Events)), "length"
	}
	return -1, ""
}
