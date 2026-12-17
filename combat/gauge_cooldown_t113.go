package combat

// t113:友方推进/敌方击退/敌方冷却延长的战斗侧消费(补 t103 自身推条之外).
//
// 【时点】只在常规行动收尾(!isExtraAction)生效,与 t103/postActionProceeding、
// t12/t47/t213 同一判定域:额外行动(追击/援助/反击)不触发.原文没有区分
// 常规/额外行动,但本树文案驱动的推条/减CD 统一用此域,保持一致.
// 【通道】行动条走既有 addProceedingLocked(5109 束缚免疫、[0,1]钳制、
// beInfluence=1 Param1=绝对值随包下发);自身份额累加进 postActionProceeding
// (引擎先 Proceeding=0 再注入,直接加会被归零吞掉,见 engine_skill.go).
// 冷却走 CurrentCD+=N(只改 CurrentCD)+buildCdlistEntry+CooldownUpdates,
// 与 t47/t50/appendCastCooldownLocked 同通道.
// 【开关】AGF_GAUGE_COOLDOWN_T113:未设置=生效;0/false/no/off/n/disable/disabled=关闭.

import (
	"log"

	"server/skilltext"
)

const t113SwitchEnv = "AGF_GAUGE_COOLDOWN_T113"

func t113Disabled() bool {
	return !envSwitchGaugeCooldown113.enabled()
}

func t113LivingAllies(actor *CombatFighter, e *CombatEngine) []*CombatFighter {
	return e.livingAlliesOrderedLocked(actor, false)
}

func t113LivingEnemies(actor *CombatFighter, e *CombatEngine) []*CombatFighter {
	return e.livingEnemiesOrderedLocked(actor)
}

// t113LowestSpdFoe 在「当前存活的敌对池」里选 EffectiveSpd 最低者（唯一一个）。
//
// 【池】与 t113LivingEnemies 同口径：actor 的敌方侧、IsDead 排除。敌人施放时池为 e.Players。
// 【并列】由 skillsParallelB02LowestSpeedOpponent 统一按 Position 最小者处理；原版并列规则
// unknown，此处只保留工程既有位置序，不造新随机权重。
// 【空池】返回 nil，调用方不动作（不退回 cast_targets，也不退回 all_enemies）。
func t113LowestSpdFoe(actor *CombatFighter, e *CombatEngine) *CombatFighter {
	return skillsParallelB02LowestSpeedOpponent(actor, t113LivingEnemies(actor, e))
}

// t113LowestSpdOwnedElsewhere 判定「同一次施放里是否已有 typed producer 声明了这条击退」。
//
// 【为什么必须查完整 audience】SkillAllOwnsEnemyKnockLocked 的判据含
// e.Audience == audience（skillall_dispatch.go:226），是**严格相等**匹配：
// 只查 prior 通道会漏掉 typed 的新选择器 ⇒ 同一句被 typed 与本支各扣一次
// （= 双 producer）。故这里同时查 selected、enemies 与 lowest-spd-enemy。
// 【这是工程兼容策略，不是原文已证规则】命中前提限定为同一 SkillFWSkillKey、同一冻结
// 金额（-lk‰）、Replaces=="cast-enemy-knock"、Verified 源；在此基础上把受众闭包放宽为
// {selected, enemies, lowest-spd-enemy}，取「宁缺不重」的保守让位。原版对「不同受众是否算同一条击退」
// **没有**可引用的证据，故此处不作任何原版语义结论。若将来新增受众不同的 typed 规则，
// 必须重新审核该让位是否仍然正确，不得沿用本条默认成立。
//
// 【当前事实】15110002/L1 现在由 skills_parallel_b02_lowest_speed.go 编译为 typed
// lowest-spd-enemy 规则；本函数在开关关闭或 typed 规则缺失时仍保留原回退行为。
func t113LowestSpdOwnedElsewhere(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, lk float64) bool {
	if e == nil || e.skillFWLive == nil || actor == nil || sk == nil {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	amount := -int64(lk*1000 + 0.5)
	for _, audience := range []string{"selected", "enemies", "lowest-spd-enemy"} {
		if e.skillFWLive.SkillAllOwnsEnemyKnockLocked(key, amount, audience) {
			return true
		}
	}
	return false
}

func t113ExtendCooldownLocked(e *CombatEngine, f *CombatFighter, n int32, res *SkillExecutionResult) {
	if f == nil || f.IsDead || n <= 0 || res == nil {
		return
	}
	if fighterImmuneToCooldownExtend(f) {
		if e != nil {
			// #21：延 CD 免疫此前静默（只飘 -3），补日志便于核对门禁来源。
			log.Printf("[COMBAT] immune gate kind=cd-extend battleId=%d side=%s pos=%d rounds=%d",
				e.BattleID, f.Side, f.Position, n)
			e.queueImmunityFloatLocked(f)
		}
		return
	}
	changed := false
	for _, sk := range f.Skills {
		if sk == nil || sk.IsPassive {
			continue
		}
		sk.CurrentCD += n
		changed = true
		if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
			res.CooldownUpdates = append(res.CooldownUpdates, entry)
		}
	}
	if changed {
		f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	}
}

// t113FamilyOwnsKnock 合并冲突消解：单一所有权登记。
//
// 15011212（迷途红刃·反逆横扫）的「其后击退全体敌方目标行动条 20%」在 t216 的施放侧
// (lifecycle_text_t216_knife.go:reT216KnifeKnock → t216KnifeConsumeLocked) 与 t113 的
// 通用 knock 解析里**读的是同一句原文**。两侧同时存在时同一次施放会 -20%×2
// （合并后实测 foe 0.7→0.3，原版语义 0.7→0.5；t216 用例 TestFullSkillLifecycleT216KnifeCast15112 复现）。
// 所有权归 t216：它必须自己掌握「每一次击退事实」才能按「每成功击退一个目标」累加自身推进，
// 通用路径无法提供该计数。故 t113 对 t216 已解析出击退的技能让位，不重复施加。
// 判据用 t216 自己的原文解析结果（不是硬编码 id），新增同族技能时自动归位。
func t113FamilyOwnsKnock(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	_, ok := t216ParsePct(sk.OverviewID, sk.SkillLevel, reT216KnifeKnock)
	return ok
}

// t113ApplyCastGaugeCooldown 本次常规施放收尾的文案推条/冷却延长.
// postAction 是 actor 自身的累加槽(引擎归零后注入);其余友方/敌方直接注入.
// targets 是本次施放的伤害目标集合(单体=该目标,全体=全体敌方时忽略改用全活敌).
func t113ApplyCastGaugeCooldown(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult, postAction *float32) {
	t113ApplyCastGaugeCooldownFiltered(e, actor, sk, targets, nil, nil, res, postAction)
}

func t113ApplyCastGaugeCooldownFiltered(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, deflectedTargets, dodgedTargets map[*CombatFighter]bool, res *SkillExecutionResult, postAction *float32) {
	if e == nil || actor == nil || sk == nil || res == nil || postAction == nil {
		return
	}
	if t113Disabled() {
		return
	}
	targetEvaded := func(t *CombatFighter) bool {
		if t == nil {
			return true
		}
		return deflectedTargets[t] || dodgedTargets[t]
	}
	if p, scope, ok := skilltext.AllyPushFor(sk.OverviewID, sk.SkillLevel); ok && p > 0 && p <= 1.0 {
		// t16(H4)：15010003 的「推进自身 50%」走 t103，「推进其他友军 15%」走本支且**不含施法者**。
		// scope 由 skilltext 按原文作用域词区分：all_allies 含施法者，other_allies 不含。
		if scope == "all_allies" || scope == "other_allies" {
			audience := "allies"
			if scope == "other_allies" {
				audience = "other-allies"
			}
			owned := e.skillFWLive != nil && e.skillFWLive.SkillAllOwnsAllyGaugeLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), int64(p*1000+0.5), audience)
			if !owned {
				for _, al := range t113LivingAllies(actor, e) {
					if al == actor {
						if scope == "all_allies" {
							*postAction += float32(p)
						}
						continue
					}
					e.addProceedingLocked(al, float32(p))
				}
			}
		}
	}
	if k, scope, ok := skilltext.EnemyKnockFor(sk.OverviewID, sk.SkillLevel); ok && k > 0 && k <= 1.0 && !t113FamilyOwnsKnock(sk) && sk.OverviewID != 15003601 {
		var list []*CombatFighter
		if scope == "all_enemies" {
			for _, t := range t113LivingEnemies(actor, e) {
				if !targetEvaded(t) {
					list = append(list, t)
				}
			}
		} else {
			for _, t := range targets {
				if t != nil && !t.IsDead && !targetEvaded(t) {
					list = append(list, t)
				}
			}
		}
		audience := "selected"
		if scope == "all_enemies" {
			audience = "enemies"
		}
		owned := e.skillFWLive != nil && e.skillFWLive.SkillAllOwnsEnemyKnockLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), -int64(k*1000+0.5), audience)
		if !owned {
			for _, t := range list {
				e.addProceedingLocked(t, -float32(k))
			}
		}
	}
	// N14-A：exact 15110002/L1「减少速度最低的目标行动条 10%」。
	// 这是**独立 selector**，不是通用 knock 的作用域：原文作用域词为「速度最低的」，
	// 三条 t113KnockRe 全部 miss（现网该 10% 静默缺失）。故在此显式接管。
	// 与上面 k/scope 分支天然互斥：15110002 的 EnemyKnockFor 恒 false，故不可能同时命中；
	// 本支也绝不 fallthrough 到 cast_targets/all_enemies，池只取 lowest_spd 单目标。
	if lk, sel, ok := skilltext.LowestSpdKnockFor(sk.OverviewID, sk.SkillLevel); ok && sel == "lowest_spd" && lk > 0 && lk <= 1.0 {
		lowest := t113LowestSpdFoe(actor, e)
		if lowest != nil && !targetEvaded(lowest) && !t113LowestSpdOwnedElsewhere(e, actor, sk, lk) {
			e.addProceedingLocked(lowest, -float32(lk))
		}
	}
	if n, scope, ok := skilltext.EnemyCDExtendFor(sk.OverviewID, sk.SkillLevel); ok && n >= 1 && n <= 10 {
		var list []*CombatFighter
		if scope == "all_enemies" {
			for _, t := range t113LivingEnemies(actor, e) {
				if !targetEvaded(t) {
					list = append(list, t)
				}
			}
		} else {
			for _, t := range targets {
				if t != nil && !t.IsDead && !targetEvaded(t) {
					list = append(list, t)
				}
			}
		}
		audience := "selected"
		if scope == "all_enemies" {
			audience = "enemies"
		}
		owned := e.skillFWLive != nil && e.skillFWLive.SkillAllOwnsEnemyCDExtendLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), n, audience)
		if !owned {
			for _, t := range list {
				t113ExtendCooldownLocked(e, t, n, res)
			}
		}
	}
}
