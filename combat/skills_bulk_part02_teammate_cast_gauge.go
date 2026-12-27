package combat

// SkillsBulkPart02TeammateActiveCastGaugeLocked handles 15013802/15013804.
// Call it exactly once from the committed, non-extra AfterCast step while
// rt.currentResult still names the actor's cast.
func (e *CombatEngine) SkillsBulkPart02TeammateActiveCastGaugeLocked(caster *CombatFighter, cast *CombatSkill) int {
	if e == nil || caster == nil || caster.IsDead || cast == nil || cast.IsPassive || e.passivesDisabled {
		return 0
	}
	rt := e.SkillFWLiveLocked()
	frame := rt.currentResult
	if frame == nil || frame.Request.Actor != caster.skillFWActor {
		return 0
	}
	if frame.Request.CastInput != nil && frame.Request.CastInput.isExtraCast() {
		return 0
	}
	if rt.allLimits == nil {
		rt.allLimits = make(map[skillAllLimitKey]skillAllLimitStamp)
	}
	triggered := 0
	for _, holder := range rt.FightersLocked() {
		if holder == nil || holder.IsDead || holder == caster {
			continue
		}
		if (holder.Side == SideEnemy) != (caster.Side == SideEnemy) {
			continue
		}
		for _, slot := range skillFWLiveFighterSlots(holder) {
			held := holder.Skills[slot]
			if held == nil || held.OverviewID != 15013802 && held.OverviewID != 15013804 || held.SkillLevel < 1 || held.SkillLevel > 6 {
				continue
			}
			effectKey := SkillFWEffectKey{Skill: SkillFWLiveSkillKey(holder.usesEnemySkillDefinitions(), held.OverviewID, held.SkillLevel), Slot: uint16(slot)}
			idem := skillAllEventKey{Cast: frame.CastID, Settlement: frame.SettlementID, Event: "part02-teammate-active-cast", Causal: frame.Request.Key, Owner: holder.skillFWActor, Effect: effectKey}
			if !rt.claimDeliveryLocked(frame, idem) {
				continue
			}
			counterKey := skillAllLimitKey{Owner: holder.skillFWActor, Effect: effectKey, Clock: "part02-teammate-active-cast"}
			stamp := rt.allLimits[counterKey]
			stamp.Count++
			rt.allLimits[counterKey] = stamp
			if stamp.Count != 1 && (stamp.Count-1)%3 != 0 {
				continue
			}
			pct := [...]int32{35, 40, 40, 40, 40, 50}[held.SkillLevel-1]
			e.addProceedingLocked(holder, float32(pct)/100.0)
			triggered++
		}
	}
	return triggered
}
