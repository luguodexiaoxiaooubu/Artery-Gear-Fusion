package combat

import "server/config"

// enemy_cage_puppeteer_t225 implements the three "快速机动" enemy passives
// carried by the second-stage cage enemies.
//
// BossMark==4 -> "傀儡师" is an inference from the verified wave 29800008:
// the wave's fourth slot is 28860920, while isBossForWave maps that marker to
// CombatFighter.IsBoss. Both the verified wave marker and the mapped boss are
// checked before a round-end buff is applied.

const enemyCagePuppeteerAuraTagPrefix = "sfullmod:enemy-cage-puppeteer:"

type enemyCagePuppeteerAuraRule struct {
	AttrEnum int32
	Value    int32
}

var enemyCagePuppeteerAuraRules = map[int32]enemyCagePuppeteerAuraRule{
	15105905: {AttrEnum: config.BuffAttrAcc, Value: 500},
	15106005: {AttrEnum: config.BuffAttrAcc, Value: 150},
	15106105: {AttrEnum: config.BuffAttrRes, Value: 500},
}

func enemyCagePuppeteerDropAuras(f *CombatFighter) {
	if f == nil || len(f.SkillAllDerived) == 0 {
		return
	}
	kept := f.SkillAllDerived[:0]
	for _, entry := range f.SkillAllDerived {
		tag := entry.Key.Tag
		if len(tag) >= len(enemyCagePuppeteerAuraTagPrefix) &&
			tag[:len(enemyCagePuppeteerAuraTagPrefix)] == enemyCagePuppeteerAuraTagPrefix {
			continue
		}
		kept = append(kept, entry)
	}
	f.SkillAllDerived = kept
}

// enemyCagePuppeteerRefreshAurasLocked rebuilds the three source-scoped ally
// aura entries. The existing SkillAllDerived layer is read by EffectiveAcc and
// EffectiveRes, so no fake buff state is added. Rebuilding the complete layer
// makes repeated battle-start/turn-start refreshes idempotent.
func (e *CombatEngine) enemyCagePuppeteerRefreshAurasLocked() {
	if e == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			enemyCagePuppeteerDropAuras(f)
		}
	}
	if e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		targets := skillFullSortedFightersLocked(team)
		if len(targets) == 0 {
			continue
		}
		for _, holder := range targets {
			seen := map[int32]bool{}
			for _, slot := range skillFullSortedSkillSlots(holder) {
				sk := holder.Skills[slot]
				if sk == nil || seen[sk.OverviewID] {
					continue
				}
				rule, ok := enemyCagePuppeteerAuraRules[sk.OverviewID]
				if !ok {
					continue
				}
				seen[sk.OverviewID] = true
				entry := SkillAllDerivedAttr{
					Key: SkillAllDerivedKey{
						Owner: holder.skillFWActor,
						Tag:   enemyCagePuppeteerAuraTagPrefix + itoa32(sk.OverviewID),
					},
					Mods: []AttrModifier{{Enum: rule.AttrEnum, Value: rule.Value}},
				}
				for _, target := range targets {
					target.SkillAllDerived = append(target.SkillAllDerived, entry)
				}
			}
		}
	}
}

// enemyCagePuppeteerBossMarkFourTargetLocked resolves the "傀儡师" target from
// the current real EnemywaveData. IsBoss is also checked to keep the target
// aligned with the existing BossMark mapping rather than an arbitrary slot 4.
func (e *CombatEngine) enemyCagePuppeteerBossMarkFourTargetLocked(holder *CombatFighter) *CombatFighter {
	if e == nil || holder == nil || holder.Side != SideEnemy {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	battle, ok := mgr.GetBattle(e.BattleID)
	if !ok || battle == nil || e.Wave < 1 || int(e.Wave) > len(battle.EnemyWave) {
		return nil
	}
	wave, ok := mgr.GetEnemyWave(battle.EnemyWave[e.Wave-1])
	if !ok || wave == nil || wave.BossMark != 4 {
		return nil
	}
	target := e.teamForSideLocked(holder.Side)[wave.BossMark]
	if target == nil || target.IsDead || !target.IsBoss {
		return nil
	}
	return target
}

// enemyCagePuppeteerRoundEndLocked grants the Desc2 state to the verified
// BossMark==4 target. State id, probability and duration come from the
// exact skill cell through ActiveBuffSpecsForSkill.
func (e *CombatEngine) enemyCagePuppeteerRoundEndLocked(actor, holder *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || holder == nil || sk == nil || holder.IsDead || holder.SuppressPuppeteerRoundEndBuff || !t225IsOwn(actor, holder) {
		return
	}
	target := e.enemyCagePuppeteerBossMarkFourTargetLocked(holder)
	if target == nil {
		return
	}
	for _, active := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if active.StateID <= 0 || active.Probability < 100 {
			continue
		}
		duration := active.Duration
		if duration <= 0 {
			duration = 1
		}
		spec := BuffSpecFromConfig(active.StateID, duration)
		if spec == nil {
			continue
		}
		spec.Label = "t225:" + itoa32(sk.OverviewID) + ":puppeteer"
		spec.SourceSide = holder.Side
		spec.SourcePos = holder.Position
		e.applyBuffLocked(target.Side, target.Position, spec)
	}
}
