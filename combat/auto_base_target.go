package combat

import "server/config"

// EquippedAutoPlan reads the active form, including awakened/replaced skills.
// A saved slot with Condition=0 is explicitly unconditional and never merged.
func EquippedAutoPlan(actor *CombatFighter) []SkillPlanSlot {
	if actor == nil {
		return nil
	}
	out := make([]SkillPlanSlot, 0, len(actor.Skills))
	for _, key := range skillFWLiveFighterSlots(actor) {
		sk := actor.Skills[key]
		if sk == nil || sk.IsPassive || isBattleStartOnlyPseudoActive(sk) {
			continue
		}
		pos := sk.SkillPos
		if pos <= 0 {
			pos = key
		}
		slot := SkillPlanSlot{SkillPos: pos, SkillID: sk.OverviewID, Index: sk.AutoOrder}
		if sk.OverviewID > 0 {
			if ov, ok := config.GetConfigManager().GetSkillOverview(sk.OverviewID); ok && ov != nil {
				slot.Condition = ov.DefaultAutoCondition
				slot.Priority = ov.DefaultAutoPriority
			}
		}
		out = append(out, slot)
	}
	return out
}

// AutoBaseTarget applies only to an unclaimed single-target anchor.
// The caller has already excluded illegal, hidden and self-only targets.
func (e *CombatEngine) AutoBaseTarget(actor *CombatFighter, sk *CombatSkill, pool map[int32]*CombatFighter) *CombatFighter {
	target, _ := e.AutoBaseTargetWithPolicy(actor, sk, pool)
	return target
}

// AutoBaseTargetWithPolicy exposes the applied priority without a second random draw.
func (e *CombatEngine) AutoBaseTargetWithPolicy(actor *CombatFighter, sk *CombatSkill, pool map[int32]*CombatFighter) (*CombatFighter, int32) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID <= 0 || sk.TargetAmount != 1 {
		return nil, 0
	}
	ov, ok := config.GetConfigManager().GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil || !ov.HasBaseAutoPriority {
		return nil, 0
	}
	list := aliveSortedByPosition(pool)
	if len(list) == 0 {
		return nil, 0
	}
	if ov.BaseAutoPriority != 0 {
		return autoBaseRank(actor, list, ov.BaseAutoPriority), ov.BaseAutoPriority
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if draw := e.chooseRandomFightersLocked(list, 1, "auto_base_priority", "auto_target"); len(draw) > 0 {
		return draw[0], 0
	}
	return nil, 0
}

// AutoReviveTarget shares the execution-time ban/core checks. An empty
// candidate list leaves the skill's live-ally support branch available.
func (e *CombatEngine) AutoReviveTarget(actor *CombatFighter, sk *CombatSkill, manualSide string, manualPos, priority int32) *CombatFighter {
	if e == nil || actor == nil || sk == nil || (sk.OverviewID != t42ReviveSingleSkill && !t42Is150124ReviveSkill(sk.OverviewID)) {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	var best *CombatFighter
	var score int32
	for _, u := range e.t42RevivableDeadAlliesLocked(actor) {
		if manualPos == u.Position && manualSide == string(u.Side) {
			return u
		}
		var v int32
		if priority > 0 {
			v, _ = selectPriorityScore(actor, u, priority)
		}
		if best == nil || v < score {
			best, score = u, v
		}
	}
	return best
}

// The two pools passed to the chooser are actor-relative. Reuse the same
// core/ban predicate as execution, including when only the caster is alive.
func autoAllyAvailable(actor *CombatFighter, sk *CombatSkill, allies, foes map[int32]*CombatFighter) bool {
	if !t42Is150124ReviveSkill(sk.OverviewID) {
		return !ExcludesSelfAllySkill(sk) || hasOtherAliveAlly(actor, allies)
	}
	view := CombatEngine{Players: allies, Enemies: foes}
	if actor.Side == SideEnemy {
		view.Players, view.Enemies = foes, allies
	}
	return len(view.t42RevivableDeadAlliesLocked(actor)) > 0
}
