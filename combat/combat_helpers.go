package combat

import (
	"slices"
	"sort"

	"server/config"
)

// combat_helpers.go centralizes small, behavior-preserving fighter, skill,
// buff, gauge, and hit-damage utilities shared across combat subsystems.

// allLivingFightersLocked returns all living fighters across Players and Enemies.
func (e *CombatEngine) allLivingFightersLocked() []*CombatFighter {
	if e == nil {
		return nil
	}
	out := make([]*CombatFighter, 0, len(e.Players)+len(e.Enemies))
	for _, f := range e.Players {
		if f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	for _, f := range e.Enemies {
		if f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	return out
}

// foesTableLocked returns the opposing side's position map for holder.
func (e *CombatEngine) foesTableLocked(holder *CombatFighter) map[int32]*CombatFighter {
	if e == nil || holder == nil {
		return nil
	}
	if holder.Side == SideEnemy {
		return e.Players
	}
	return e.Enemies
}

// livingAlliesOrderedLocked returns living allies on actor's side ordered by
// ascending Position. When excludeSelf is true, actor is omitted.
func (e *CombatEngine) livingAlliesOrderedLocked(actor *CombatFighter, excludeSelf bool) []*CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	pool := e.teamForSideLocked(actor.Side)
	out := make([]*CombatFighter, 0, len(pool))
	for _, f := range pool {
		if f == nil || f.IsDead || f.Side != actor.Side {
			continue
		}
		if excludeSelf && f == actor {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out
}

// livingEnemiesOrderedLocked returns living opponents of actor ordered by ascending Position.
func (e *CombatEngine) livingEnemiesOrderedLocked(actor *CombatFighter) []*CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	pool := e.foesTableLocked(actor)
	out := make([]*CombatFighter, 0, len(pool))
	for _, f := range pool {
		if f == nil || f.IsDead {
			continue
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out
}

// sortedSkillSlots returns the fighter's skill slot keys in ascending order.
func sortedSkillSlots(f *CombatFighter) []int32 {
	if f == nil || len(f.Skills) == 0 {
		return nil
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	slices.Sort(slots)
	return slots
}

// fighterHasActiveState reports whether f holds a Duration>0 buff with StateID == stateID.
func fighterHasActiveState(f *CombatFighter, stateID int32) bool {
	if f == nil || stateID <= 0 {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.Duration > 0 && b.StateID == stateID {
			return true
		}
	}
	return false
}

// removeBuffStateLocked deletes all buff entries with StateID == stateID via the
// canonical removeFighterBuffsLocked path so shield accounting stays synchronized.
func removeBuffStateLocked(f *CombatFighter, stateID int32) {
	if f == nil || stateID <= 0 || len(f.Buffs) == 0 {
		return
	}
	(*CombatEngine)(nil).removeFighterBuffsLocked(f, "remove_state", func(b *CombatBuff) bool {
		return b.StateID == stateID
	})
}

// fighterHasActiveInfluence reports whether f has any Duration>0 buff whose
// BuffstateData.bsInfluence equals influence. When matchStateID is true, a buff
// whose StateID itself equals influence also matches.
func fighterHasActiveInfluence(f *CombatFighter, influence int32, matchStateID bool) bool {
	if f == nil || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if matchStateID && b.StateID == influence {
			return true
		}
		if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.influence == influence {
			return true
		}
	}
	return false
}

// fighterActiveDebuffCount returns the number of active (Duration>0) bsType==2 debuffs on f.
func fighterActiveDebuffCount(f *CombatFighter) int {
	if f == nil || len(f.Buffs) == 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.typ == 2 {
			n++
		}
	}
	return n
}

// fighterHasActiveDebuff reports whether f holds any active (Duration>0) bsType==2 debuff.
func fighterHasActiveDebuff(f *CombatFighter) bool {
	return fighterActiveDebuffCount(f) > 0
}

// sortInt32s sorts v in ascending order.
func sortInt32s(v []int32) {
	slices.Sort(v)
}

// addPostActionSelfGaugeLocked adds permille (1000 == 100%) to actor's action
// gauge, deferring into SkillFWLiveRuntime.PendingSelfGauge when a normal cast
// has not yet performed its post-action proceeding reset.
func addPostActionSelfGaugeLocked(e *CombatEngine, actor *CombatFighter, permille int64, isExtraAction bool) {
	if e == nil || actor == nil || actor.IsDead || permille == 0 {
		return
	}
	if !isExtraAction {
		if rt := e.SkillFWLiveLocked(); rt != nil && rt.currentResult != nil && !rt.currentResult.SelfGaugeResetDone {
			cur := rt.currentResult.PendingSelfGaugeActor
			if cur == (SkillFWActorRef{}) || cur == actor.skillFWActor {
				rt.currentResult.PendingSelfGauge += permille
				rt.currentResult.PendingSelfGaugeActor = actor.skillFWActor
				return
			}
		}
	}
	e.addProceedingLocked(actor, float32(permille)/1000.0)
}

// targetDeflectedInResult reports whether target is recorded in res.DeflectedUnits.
func targetDeflectedInResult(res *SkillExecutionResult, target *CombatFighter) bool {
	if res == nil || target == nil {
		return false
	}
	for _, d := range res.DeflectedUnits {
		if d.Side == target.Side && d.Pos == target.Position {
			return true
		}
	}
	return false
}

// scaleHitDamage updates dmg/reported and proportionally rescales segValues.
func scaleHitDamage(dmg, reported *int32, segValues *[]int32, next int32) {
	*dmg = next
	*reported = next
	*segValues = t54ScaleSegmentValues(*segValues, next)
}

// zeroHitDamage zeroes dmg, reported, and every element of segValues.
func zeroHitDamage(dmg, reported *int32, segValues []int32) {
	*dmg = 0
	*reported = 0
	for i := range segValues {
		segValues[i] = 0
	}
}
