package combat

import (
	"maps"
	"slices"
)

var t12ProceedOrder = slices.Sorted(maps.Keys(t12OnHitProceedSkills))

// t12：受击 / 暴击 / 击杀三类「当场触发」族。
// 族编号与 trigger_death_t12.go 文件头一致（D/E/F/G）。
//
// 【触发点选择】
// 全部挂在 executeSkillInternal 的真实结算流程里，而不是任何探针：
//   · 族 E（受到伤害后）/ 族 D（被攻击时）：主伤害段落命中的每个目标，
//     landedDamage && 目标存活 —— 与 t60 反击、t60 协战同一时点（engine_skill.go:907-911）。
//     这样 DOT / 反伤 / 5053 分担**不会**误触发（它们是另外的扣血路径，
//     原文的「受到伤害」「被攻击」在这些路径上有没有触发权属未知，不猜）。
//   · 族 F（暴击）：castCritOccurred（engine_skill.go:583）—— 一次施放整体掷骰一次，
//     与「攻击触发暴击时」的「一次攻击」口径一致，也与 t213 暴击减 CD 同源。
//   · 族 G（击杀）：directKills（engine_skill.go:872）—— 本技能的本次施放实际击杀数，
//     与「若「双刃回旋斩」击杀了目标」的技能自指口径一致。
//
// 【概率纪律】
// 族 D 的掷骰走可注入的 t12CounterRollFn（默认 t52Roll），测试可精确控制通过/不通过，
// **不存在**「概率没通过 → 误判成没实现」的观测风险。

// t12CounterRollFn 族 D 的反击掷骰注入点（生产恒为 t52Roll）。
var t12CounterRollFn = t52Roll

// SetT12CounterRollForTest 供测试注入确定性骰子（返回恢复函数）。
func SetT12CounterRollForTest(fn func(int32) bool) func() {
	old := t12CounterRollFn
	if fn == nil {
		t12CounterRollFn = t52Roll
	} else {
		t12CounterRollFn = fn
	}
	return func() { t12CounterRollFn = old }
}

// t12OnHitTriggersLocked 在「主伤害命中的目标存活」时派发受击类族（E → D）。
//
// 顺序：E（行动条推进，立即生效）先于 D（反击/追击，入队为后续 stage）。
// 两者互不依赖，固定顺序只为可复现。
func (e *CombatEngine) t12OnHitTriggersLocked(victim, attacker *CombatFighter, landedDamage bool) {
	e.t12OnHitTriggersWithPolicyLocked(victim, attacker, landedDamage, true)
}

func (e *CombatEngine) t12OnHitTriggersWithPolicyLocked(victim, attacker *CombatFighter, landedDamage, allowCounter bool) {
	if e == nil || victim == nil || attacker == nil || !landedDamage {
		return
	}
	if victim.IsDead || victim.Side == attacker.Side {
		return
	}
	e.t12OnHitProceedLocked(victim)
	e.t12OnHitCounterWithPolicyLocked(victim, attacker, allowCounter)
	// t61/F8：15200494「受到攻击后，为自身赋予防御力上升，在下回合开始时解除」的授予侧
	// （解除侧在个体回合开始 f8sExpireHitGrantedDefUpLocked）。
	e.f8sOnHitGrantLocked(victim, attacker)
	// t91/F-70-5：15910403/15600303「每次受到攻击后自身防御下降」的叠层登记（新 S 族，
	// 置于 E→D 之后；与既有三族互不依赖，固定顺序只为可复现）。
	e.t35RegisterHitDefStacksLocked(victim, attacker)
	// t114 受击扩展批（G1b/G28/G30/G32/G3，见 lifecycle_text_t114_hit*.go）。
	e.t114OnAttackedLocked(victim, attacker)
	// t302 受击电击批：15008285 延长自身造成的电击 / 15003182 概率电击 / 15900911 每第 N 次受击。
	// t317/t302：受击次数是**唯一自增点**（15900911 每第 2 次电击 / 15003182 每 3 次护盾共用），
	// 先计数再派发，避免两条子句各加一次导致次数翻倍。
	hitsTaken := e.t317CountHitLocked(victim)
	e.t302OnAttackedLocked(victim, attacker, hitsTaken)
	e.t317ShieldOnHitLocked(victim, hitsTaken)
	// t182：15003102 受击护盾/必中电击（+L2-L4 额外电击独立门）与 15009982 受击防御力上升。
	e.t182OnHitGrantLocked(victim, attacker)
	// b02-lane03 组03：15002102 族「受到攻击时增加 N 能量值」+「受到攻击时，增加自身 P%
	// 攻击力，最多叠加 M 次，自身使用攻击技能后重新叠加」。时点与上面 t296 的
	// 「受到攻击时有 N% 概率获得追加回合」完全同域（真实命中、目标存活、异阵营），
	// 数值逐级从原文解析，不是 buff（见 skills_batch02_lane03.go 段注释）。
	e.l03OnAttackedStackLocked(victim, attacker)
	// b02-lane03 组03：15002102 族「受到攻击时增加 N 能量值并有 P% 的概率使自身获得〈追加回合〉」。
	// t296 的 reT296ExtraTurn 要求「受到攻击时有 N%…」直接相连，本句中间夹了能量句，
	// 整句匹配失败 ⇒ 这里按本句完整结构另取一次（同域、同真实命中事实）。
	e.l03TefelHitExtraTurnLocked(victim, l03AtkStackHolder(victim))
	if !e.passivesDisabled {
		e.heroBatch06JessieStandLocked(victim)
		e.heroBatch06ShuraAttackedShieldLocked(victim)
	}
}

// t12OnHitProceedLocked 族 E：受到伤害后推进自身行动条 N%。
// 每个命中事件推一次；7 个 ID 的原文与百分比逐条从原文解析，不写死 50。
func (e *CombatEngine) t12OnHitProceedLocked(victim *CombatFighter) {
	if victim == nil || victim.IsDead {
		return
	}
	for _, ovID := range t12ProceedOrder {
		sk := t12SkillByOverview(victim, ovID)
		if sk == nil {
			continue
		}
		pct, ok := t12MatchInt(ovID, sk.SkillLevel, reT12OnHitProceed)
		if !ok || pct > 100 {
			continue
		}
		// addProceedingLocked 自身处理 5109 束缚免推条、上下限夹取与「无变化不产表现」。
		e.addProceedingLocked(victim, float32(pct)/100.0)
	}
}

// t12OnHitCounterLocked 族 D：被攻击时 N% 概率反击敌方；
// 反击时若该技能不在冷却中，则用该技能追击；在冷却中则自身全部技能 CD -1。
func (e *CombatEngine) t12OnHitCounterLocked(victim, attacker *CombatFighter) {
	e.t12OnHitCounterWithPolicyLocked(victim, attacker, true)
}

func (e *CombatEngine) t12OnHitCounterWithPolicyLocked(victim, attacker *CombatFighter, allowCounter bool) {
	if victim == nil || attacker == nil || victim.IsDead || attacker.IsDead {
		return
	}
	if victim.Side == attacker.Side {
		return
	}
	// t35：15005585 的「下次受击必定反击」一次性标记在本函数消费：跳过概率掷骰一次。
	// 标记无论成功与否都在下一次受击结算（是敌方攻击）时清除；若持有者没有以牙还牙技能则不反击。
	forced := victim.T35ForceCounterOnce
	victim.T35ForceCounterOnce = false
	// 禁止本次反击不改变下一次有效受击消费标记的时点。
	if !allowCounter {
		return
	}
	sk := t12SkillByOverview(victim, T12OnHitCounterSkill)
	if sk == nil {
		return
	}
	if !forced {
		pct, ok := t12MatchInt(T12OnHitCounterSkill, sk.SkillLevel, reT12OnHitCounter)
		if !ok || pct > 100 {
			return
		}
		if !e.rollT12CounterPercentLocked(victim, pct, "t12:onhit:counter", uint16(victim.Position)) {
			return
		}
	}

	// ① 反击本体：与 t60 反击同源（普攻单次伤害 + stageparam=3 COUNTER）。
	// 同时触发 t114 G20：友方受到单体反击时持有者推条（15010911/12）。
	e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam:       3,
		Actor:            victim,
		Target:           attacker,
		Skill:            t60UsableBasicSkill(victim),
		Rate:             1.0,
		Kind:             oathAttackCounter,
		NotifySpecialHit: true,
	})

	// ② 分支：以牙还牙可用 → 追击；否则自身全部技能 CD -1。
	if sk.CurrentCD <= 0 {
		rate := sk.TotalRate
		if rate <= 0 {
			rate = 1.0
		}
		// stageparam=4（ADDITION）是本仓唯一「追加一次攻击」的段类型（t60 协战同型）。
		e.queueSingleHitActionLocked(singleHitActionSpec{
			Stageparam:       4,
			Actor:            victim,
			Target:           attacker,
			Skill:            sk,
			Rate:             rate,
			Kind:             oathAttackFollowup,
			NotifySpecialHit: true,
		})
		// 「使用该技能」= 该技能进入冷却：与真实施放同口径（成功施放 CurrentCD=Cooldown），
		// 由持有者自己回合开始 tick 递减。
		// 若不计冷却，则该被动会在每次受击都追击一次，与原文「若不在冷却中」自相矛盾。
		sk.CurrentCD = sk.Cooldown
		return
	}
	t12ReduceAllCooldownsLocked(victim, 1)
}

// t12OnCritProceedDeltaLocked 族 F：计算攻击触发暴击时应推进自身行动条的比例（供归零后补回，避免被清零吞掉）。
func (e *CombatEngine) t12OnCritProceedDeltaLocked(actor *CombatFighter, castCritOccurred bool) float32 {
	if e == nil || actor == nil || actor.IsDead || !castCritOccurred {
		return 0
	}
	if e.skillFWLive != nil && e.skillFWLive.currentResult != nil &&
		e.skillFWLive.SkillAllHasActorEventRuleLocked(actor, "after-cast", SkillFWOpGauge) {
		return 0
	}
	sk := t12SkillByOverview(actor, T12OnCritProceedSkill)
	if sk == nil {
		return 0
	}
	pct, ok := t12MatchInt(T12OnCritProceedSkill, sk.SkillLevel, reT12OnCritProceed)
	if !ok || pct <= 0 || pct > 100 {
		return 0
	}
	return float32(pct) / 100.0
}

// t12OnCritTriggerLocked 族 F：攻击触发暴击时立即推进自身行动条 N%（直接单测及非归零上下文使用）。
func (e *CombatEngine) t12OnCritTriggerLocked(actor *CombatFighter, castCritOccurred bool) {
	if delta := e.t12OnCritProceedDeltaLocked(actor, castCritOccurred); delta > 0 {
		e.addProceedingLocked(actor, delta)
	}
}

// t12KillProceedDeltaLocked 族 G：计算该技能本次施放击杀过目标时应推进自身行动条的比例（供归零后补回）。
// kills 是**本技能本次施放**的击杀数（directKills），因此「若「双刃回旋斩」击杀了目标」
// 的技能自指条件天然成立，不需要额外的技能归属推导。
func (e *CombatEngine) t12KillProceedDeltaLocked(actor *CombatFighter, sk *CombatSkill, kills int) float32 {
	if e == nil || actor == nil || actor.IsDead || sk == nil || kills <= 0 {
		return 0
	}
	if sk.OverviewID != T12KillProceedSkill {
		return 0
	}
	pct, ok := t12MatchInt(T12KillProceedSkill, sk.SkillLevel, reT12KillProceed)
	if !ok || pct <= 0 || pct > 100 {
		return 0
	}
	return float32(pct) / 100.0
}

// t12KillProceedLocked 族 G：该技能本次施放击杀过目标 → 立即推进自身行动条 N%（直接单测及非归零上下文使用）。
func (e *CombatEngine) t12KillProceedLocked(actor *CombatFighter, sk *CombatSkill, kills int) {
	if delta := e.t12KillProceedDeltaLocked(actor, sk, kills); delta > 0 {
		e.addProceedingLocked(actor, delta)
	}
}
