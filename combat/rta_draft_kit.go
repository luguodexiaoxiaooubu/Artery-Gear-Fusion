package combat

import "server/config"

// RTADraftKit is a projection of the live skill profiles for draft evaluation.
// It carries no combat state, rolled equipment or player-specific skill levels.
type RTADraftKit struct {
	Burn, Shock, Corrosion, Ignite, Discharge, ExplodeAll bool
	Active                                                int
	AOE, Single, Pierce, Break, Execute, Uncounterable    bool
	Push, Pull, Extra, Assist, Reset, Extend              bool
	Strip, Control, DOT, Detonate, Morph                  bool
	Protect, Revive, DenyRevive, Heal, Cleanse, Immune    bool
}

func InspectRTADraftKit(id int32) RTADraftKit {
	var k RTADraftKit
	skills := BuildAGSkills(id, nil)
	for i := int32(1); i <= 8; i++ {
		sk := skills[i]
		if sk == nil || sk.IsPassive {
			continue
		}
		k.Active++
		p := analyzeRTASkillProfile(sk)
		typed := rtaSkillProfile{isEnemyPool: sk.BoxType == 1}
		readRTAStructuredEffects(sk, sk.SkillLevel, config.GetConfigManager(), &typed, &k)
		k.Ignite = k.Ignite || typed.detonatesBurn || p.detonatesBurn
		k.Discharge = k.Discharge || typed.detonatesShock || p.detonatesShock
		k.ExplodeAll = k.ExplodeAll || typed.detonatesAllDOT || p.detonatesAllDOT
		attack := sk.BoxType == 1 && !p.isPureSupportSkill
		k.AOE = k.AOE || attack && p.isAOE
		k.Single = k.Single || attack && !p.isAOE
		k.Pierce = k.Pierce || p.ignoresDef || p.pierceBaseFrac > 0
		k.Break = k.Break || p.grantsDefDown
		k.Execute = k.Execute || p.killResetsSelfCD || p.killTriggerValue > 0
		k.Uncounterable = k.Uncounterable || attack && p.staticNoCounter
		k.Push = k.Push || p.pushesAllyGauge || p.grantsAllyExtraTurn
		k.Pull = k.Pull || p.pullsEnemyGauge
		k.Extra = k.Extra || p.grantsExtraTurn || p.grantsAllyExtraTurn
		k.Assist = k.Assist || p.triggersAllyAssist
		k.Reset = k.Reset || p.reducesAllyCD > 0 && !p.isSelfOnlyCDCut
		k.Extend = k.Extend || p.extendsEnemyCD > 0
		k.Strip = k.Strip || p.dispelsEnemy || p.dispelsAllEnemies
		k.Control = k.Control || p.appliesHardCC
		k.DOT = k.DOT || typed.appliesDOT || p.appliesDOT
		k.Detonate = k.Ignite || k.Discharge || k.ExplodeAll
		k.Morph = k.Morph || p.isMorph
		k.Protect = k.Protect || p.grantsShield || p.grantsTeamImmortal || (p.grantsInvincible && !p.grantsSelfInvinc)
		k.Revive = k.Revive || p.isRevive || p.isAttackRevive
		k.DenyRevive = k.DenyRevive || p.inflictsCoreBroken
		k.Heal = k.Heal || p.isHeal
		k.Cleanse = k.Cleanse || p.cleansesTeamAll || p.cleansesAllies && !p.cleansesSelfOnly
		k.Immune = k.Immune || p.grantsImmunity
	}
	return k
}
