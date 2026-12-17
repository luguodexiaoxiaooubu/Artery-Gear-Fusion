package combat

// t103：技能文案「…造成…伤害，推进自身 N% 行动条」的战斗侧消费。
//
// 解析与严格门在 skilltext/gauge_push_t103.go（同句、无条件、无封顶、无歧义、精确等级）；
// 本文件只做两件事：一是开关，二是把比例换算成行动条量纲后交给既有注入点。
//
// 【为什么挂在 postActionProceeding 而不是直接 addProceedingLocked】
// engine_skill.go:1305-1309 在常规行动结束时先 actor.Proceeding = 0.0 再把
// postActionProceeding 注入；如果在这之前直接 addProceedingLocked，会被那次归零吞掉。
// 因此「推进自身 N% 行动条」这类**挂在本次施放自身**的条款必须累加进 postActionProceeding，
// 与既有的 15010802「按复活数拉条」同一通道（engine_skill.go:1244），不新开乘区/通道。
//
// 【判定域】与 t12 族 F/G、t47、t93、t213 同一域（!isExtraAction && sk != nil）：
// 额外行动（追击/援助/反击）不重复推进。原文没有区分「常规行动/额外行动」，
// 但本树所有文案驱动的推条都用这一域，保持一致优于自创第二套时序。

import (
	"server/skilltext"
)

// t103GaugePushSwitchEnv 是文案推条消费的开关（默认生效，可回滚）。
const t103GaugePushSwitchEnv = "AGF_GAUGE_PUSH"

// t103GaugePushDisabled 报告开关是否显式关闭。
//
// 与 AGF_TARGETHP_MIX 同一口径：未设置 = 生效；0/false/no/off/n/disable/disabled = 关闭。
// 每次调用重新读环境，不缓存（测试与热切换依赖）。
func t103GaugePushDisabled() bool {
	return !envSwitchGaugePush103.enabled()
}

// t103SelfGaugePush 返回本次施放应推进自身的行动条比例（0.08 = 8%）。
//
// ok=false 表示：开关关闭 / 技能为空 / 原文门未通过 —— 三种情况都**不改变**现状。
func t103SelfGaugePush(sk *CombatSkill) (float32, bool) {
	if sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return 0, false
	}
	if t103GaugePushDisabled() {
		return 0, false
	}
	pct, ok := skilltext.SelfGaugePushFor(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 || pct > 1.0 {
		return 0, false
	}
	return float32(pct), true
}
