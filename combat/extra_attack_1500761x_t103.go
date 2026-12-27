package combat

import (
	"regexp"

	"server/config"
)

// t103 / C2：15007611 / 15007612 / 15007613 / 15007614
// 原文（hot_evidence/C_TRUE_TEXT_CORRECTION.csv 逐字）：
//
//	自身进行追加攻击时，伤害提高 20%
//
// 这是**追加攻击的伤害倍率**子句，与同族「追加攻击时，电击状态触发概率提高至100%」是两条独立子句，
// 不能只调状态率而漏掉倍率。倍率按持有者该技能**当前等级**原文取（不套家族常量）。
var t103ExtraAttackDamageSkills = map[int32]bool{
	15007611: true,
	15007612: true,
	15007613: true,
	15007614: true,
}

var reT103ExtraAtkDmgPct = regexp.MustCompile(`自身进行追加攻击时，伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// t103ExtraAttackBonusLocked 追加攻击伤害加成（HERO-P2-05：严格限定追加攻击 stageparam==4，
// 排除反击 stageparam==3 与援助 stageparam==2）。
func (e *CombatEngine) t103ExtraAttackBonusLocked(actor *CombatFighter, isExtraAction, supportSkill bool, dmg int32) int32 {
	if !isExtraAction || supportSkill || actor == nil || dmg <= 0 {
		return dmg
	}
	if e != nil {
		if e.executingCounter || e.executingAssist {
			return dmg
		}
		if st := e.heroAuditState.Load(); st != nil && st.extraActionStageParam != 0 && st.extraActionStageParam != 4 {
			return dmg
		}
	}
	return t103ExtraAttackBonus(actor, isExtraAction, supportSkill, dmg)
}

// t103ExtraAttackBonus 追加攻击伤害加成（纯函数兼容壳，供单测直接调用）。
// 常规行动（!isExtraAction）与治疗分支（supportSkill）不参与 —— 与既有专武追加倍率同一口径。
func t103ExtraAttackBonus(actor *CombatFighter, isExtraAction, supportSkill bool, dmg int32) int32 {
	if !isExtraAction || supportSkill || actor == nil || dmg <= 0 {
		return dmg
	}
	pct, ok := t103ExtraAttackDamagePct(actor)
	if !ok {
		return dmg
	}
	out := boundedCombatInt32(float64(dmg) * (1.0 + pct/100.0))
	if out < 1 {
		out = 1
	}
	return out
}

// t103ExtraAttackDamagePct 取持有者追加伤害子句的原值百分比（未持有/超等级 ⇒ false）。
func t103ExtraAttackDamagePct(f *CombatFighter) (float64, bool) {
	if f == nil {
		return 0, false
	}
	mgr := config.GetConfigManager()
	for _, sk := range f.Skills {
		if sk == nil || !t103ExtraAttackDamageSkills[sk.OverviewID] {
			continue
		}
		// 合法等级门：超配表 maxLevel 一律不解析（防文本检索回落近填）。
		if mgr != nil {
			if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil && sk.SkillLevel > ov.MaxLevel {
				return 0, false
			}
		}
		if pct, ok := t35TextNum(sk.OverviewID, sk.SkillLevel, reT103ExtraAtkDmgPct); ok && pct > 0 && pct <= 200 {
			return pct, true
		}
		return 0, false
	}
	return 0, false
}
