package combat

import "server/config"

// rtaActiveFrenzyStageLocked 返回当前战斗激活的 RTA 危险度上升（Battle Frenzy）阶数（0=未激活/非狂暴，1..11=对应阶段）。
func (e *CombatEngine) rtaActiveFrenzyStageLocked() int32 {
	if e == nil || e.passivesDisabled {
		return 0
	}
	ext := e.activeExtFieldRuleLocked()
	if ext == nil || !isRTAFrenzyRuleKind(ext.kind) {
		return 0
	}
	st := ext.stage
	if st < 0 {
		return 0
	}
	if st > rtaFrenzyMaxStage {
		return rtaFrenzyMaxStage
	}
	return st
}

// rtaFieldDamageAmpLocked 返回当前 RTA 狂暴 / 竞技场天气对本次技能估算的真实乘法增伤系数。
// 直接复用权威函数 arenaFieldRuleDamageAmpWithCounterLocked，覆盖：
//   - 10101 / 10200 危险度上升第 1..11 阶（+0% ~ +200% 技能伤害）；
//   - 10200 单体攻击额外 +21.2% 倍率；
//   - 竞技场天气 20/40/60/80 等常规增减伤。
func (e *CombatEngine) rtaFieldDamageAmpLocked(actor, target *CombatFighter, sk *CombatSkill, prof rtaSkillProfile) float64 {
	if e == nil || actor == nil {
		return 1.0
	}
	amount := int32(1)
	if prof.isAOE {
		amount = 2
	}
	mul := e.arenaFieldRuleDamageAmpWithCounterLocked(actor, target, sk, amount, false)
	if mul <= 0 {
		return 1.0
	}
	return mul
}

// rtaEffectiveHealReceivedMulLocked 纯只读计算目标当前受治疗量最终缩放倍率（[0.0, 2.0]），
// 与 heal.go:535-551 的 applyHealReceivedModifiersLocked 严格同源：
// 覆盖 RTA 狂暴第 1..11 阶减疗（-5% ~ -100%）、HealReceivedDownPermille、以及全部受疗 Buff/被动。
func (e *CombatEngine) rtaEffectiveHealReceivedMulLocked(target *CombatFighter) float64 {
	if target == nil || target.IsDead {
		return 0
	}
	buffMod := effectiveFlatAttrFighter(0, target, config.BuffAttrHealReceived, -1<<31)
	var ruleMod int64
	if e != nil {
		ruleMod = int64(e.skillFullHealReceivedDeltaLocked(target))
	}
	ruleMod += int64(t311HealReceivedPermille(target))
	ruleMod += int64(heroAuditDuelHealReceivedDeltaPermille(target))
	ruleMod += int64(holdEngineHealReceivedInfluenceDeltaLocked(target))

	if target.HealReceivedDownPermille == 0 && buffMod == 0 && ruleMod == 0 {
		return 1.0
	}
	scale10k := int64(10000) -
		int64(target.HealReceivedDownPermille) +
		int64(buffMod)*10 +
		ruleMod*10
	if scale10k <= 0 {
		return 0
	}
	mul := float64(scale10k) / 10000.0
	if mul > 2.0 {
		mul = 2.0
	}
	return mul
}

// rtaEstimateCritStatsLocked 按 damage_kernel.go 与 buff_query.go 真源计算预期暴击概率与暴伤倍率，
// 完整对齐 EffectiveCrit / EffectiveCritRes / EffectiveCritTaken / 属性克制暴击加成 /
// EffectiveCritMul / superCatCritMitPermille / oathCritMitPermille。
func rtaEstimateCritStatsLocked(
	actor, target *CombatFighter,
	elemRel int,
	oathCritRes, oathCritMit, superCatCritMit int32,
	addCritUp bool,
	prof rtaSkillProfile,
) (critProb, critMul float64) {
	if actor == nil {
		return 0, 1.5
	}
	critBps := actor.EffectiveCrit()
	if target != nil {
		critBps = critBps - target.EffectiveCritRes() + target.EffectiveCritTaken()
	}
	if elemRel == 1 {
		critBps += ElementAdvantageCritBasisPoints
	}
	if addCritUp {
		critBps += 3000
	}
	if !prof.alwaysCrit && oathCritRes > 0 {
		critBps -= oathCritRes
	}
	critProb = float64(critBps) / 10000.0
	if critProb < 0 {
		critProb = 0
	} else if critProb > 1 {
		critProb = 1
	}
	if actor.CritForbidden || prof.cannotCrit {
		critProb = 0
	} else if prof.alwaysCrit {
		critProb = 1.0
	}

	critMulRaw := actor.EffectiveCritMul()
	if critMulRaw <= 1000 {
		critMulRaw = 1500
	}
	if addCritUp {
		critMulRaw += 300
		if critMulRaw > MaxEffectiveCritMulPermille {
			critMulRaw = MaxEffectiveCritMulPermille
		}
	}
	totalMit := oathCritMit + superCatCritMit
	if totalMit > 0 {
		critMulRaw -= totalMit
	}
	if critMulRaw < 1000 {
		critMulRaw = 1000
	}
	critMul = float64(critMulRaw) / 1000.0
	return critProb, critMul
}
