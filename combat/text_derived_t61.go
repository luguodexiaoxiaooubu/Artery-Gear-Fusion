package combat

// t61：剩余套装文本推导规则（TEXT_T54_REMAINING_SETS.md）。
// 文本事实：
//   - 1213 剥蚀：目标有弱化状态时伤害 +30%；
//   - 1214 干扰：攻击命中后 15% 造成 1 回合封锁（bsInfluence=5103）；
//   - 1215 反应装甲：受到攻击后 20% 对攻击者造成 1 回合眩晕（5102）；
//   - 1216 反应引擎：每损失 10% 最大生命 +5% 行动条，2/4/6 件阶梯；
//   - 1217 侵染：无视固定抵抗，演习不生效。
//     【t47 注释更正】原注释写「当前无固定抵抗消费点」，已过期：消费点有两处——
//     ① t68 的绝对门 text_derived_t68.go: t68FixedResistBlocks（active_buffs.go 在 debuff 挂载前调用，
//        读 CombatFighter.FixedResist，但该字段无生产来源、恒 0）；
//     ② t41 的比例侧固定抵抗 buff_query.go 的 EffectHitFixedResistPermille=1300（13%，经
//        effectHitResisted ← debuffResisted 生产接线，真实生效）。
//     即生产上 1217 目前唯一能「绕过」的是 ②的 13%，因为 ①的输入恒为 0。来源未接，禁止臆造填充。
//   - 1218 装甲穿透：单体攻击额外 18% 贯穿，不可叠加。
// 未明处均为 text-derived 最小推断，参数集中在本文件。

const (
	T61PeelDamageMultiplier = 1.30 // 1213：弱化目标伤害 ×1.30 [文本]
	T61SealRatePercent      = 15   // 1214：封锁概率 15% [文本]
	T61ReactiveStunPercent  = 20   // 1215：眩晕概率 20% [文本]
	T61ExtraPierce          = 0.18 // 1218：单体额外贯穿 18% [文本]
	T61SealDuration         = int32(1)
	T61StunDuration         = int32(1)
)

var t61Roll = t52Roll // 可注入测试；与 t52 概率口径一致

// SetT61RollForTest 供跨包集成测试注入确定性骰子。
func SetT61RollForTest(fn func(int32) bool) func() {
	old := t61Roll
	t61Roll = fn
	return func() { t61Roll = old }
}

// t61TargetHasDebuff 判断目标是否有 Duration>0 的 bsType=2（弱化）状态。
// 弱化分类见 HelpData [100202]；不把 bsType=1 的增益算入。
func t61TargetHasDebuff(target *CombatFighter) bool {
	return fighterActiveDebuffCount(target) > 0
}

func t61PeelMultiplier(actor, target *CombatFighter) float64 {
	if hasT52SuitBuff(actor, SuitBuffVulnerable) && t61TargetHasDebuff(target) {
		return T61PeelDamageMultiplier
	}
	return 1.0
}

// t61PiercedDef 对单体攻击应用 1218 额外贯穿；多件同套只取一次（SuitBuffs 本身集合语义）。
func t61PiercedDef(actor *CombatFighter, sk *CombatSkill, eDef int32) int32 {
	if actor == nil || eDef <= 0 || !hasT52SuitBuff(actor, SuitBuffPenetrate) {
		return eDef
	}
	// nil = 普攻；TargetAmount==1 = 单体技能。TargetAmount==-1/0 的群体技能不吃。
	if sk != nil && sk.TargetAmount != 1 {
		return eDef
	}
	got := int32(float64(eDef) * (1.0 - T61ExtraPierce))
	if got < 0 {
		return 0
	}
	return got
}

// t61PostHitLocked 在主伤害结算后处理 1214/1215（默认非偏斜入口，保持测试兼容）。
func (e *CombatEngine) t61PostHitLocked(actor, target *CombatFighter) {
	e.t61PostHitWithDeflectLocked(actor, target, false)
}

// t61PostHitWithDeflectLocked 在主伤害结算后处理 1214/1215：
//   - 1214（干扰套装）：攻击侧效果，偏斜命中不得触发（HelpData 100102 desc6），
//     触发后经 stateResistBlockLocked 走效果命中/抵抗门（HelpData 104002 desc2/4）。
//   - 1215（反应装甲套装）：受击者反手眩晕攻击者，仍经 stateResistBlockLocked 走抵抗门。
func (e *CombatEngine) t61PostHitWithDeflectLocked(actor, target *CombatFighter, deflected bool) {
	if e == nil || actor == nil || target == nil || actor.IsDead {
		return
	}
	// 1214：攻击者四件套，非偏斜命中后 15% 封锁被攻击者 1 回合（经抵抗门）。
	if !deflected && !target.IsDead && hasT52SuitBuff(actor, SuitBuffEmp) && e.rollT61PercentLocked(target, T61SealRatePercent, "t61:1214:seal", uint16(target.Position)) {
		e.applyStateWithResistGateLocked(actor, target, SuitBuffSkillLock, T61SealRatePercent, T61SealDuration, stateApplyOptions{
			Cause:            "t61:1214:seal",
			Ordinal:          uint16(target.Position),
			Label:            "text:1214:seal",
			LegacyHostile:    true,
			QueueResistFloat: true,
			MarkSpecDebuff:   true,
			Spec: &BuffSpec{
				StateID: SuitBuffSkillLock, Duration: T61SealDuration,
				Label: "text:1214:seal", SourceSide: actor.Side, SourcePos: actor.Position,
				IsDebuff: true,
			},
		})
	}
	// 1215：受击者四件套，20% 反手眩晕攻击者 1 回合（经抵抗门）；死亡受击者不触发。
	if !target.IsDead && hasT52SuitBuff(target, SuitBuffReactive) && e.rollT61PercentLocked(actor, T61ReactiveStunPercent, "t61:1215:stun", uint16(actor.Position)) {
		e.applyStateWithResistGateLocked(target, actor, SuitBuffStun, T61ReactiveStunPercent, T61StunDuration, stateApplyOptions{
			Cause:            "t61:1215:stun",
			Ordinal:          uint16(actor.Position),
			Label:            "text:1215:stun",
			LegacyHostile:    true,
			QueueResistFloat: true,
			MarkSpecDebuff:   true,
			Spec: &BuffSpec{
				StateID: SuitBuffStun, Duration: T61StunDuration,
				Label: "text:1215:stun", SourceSide: target.Side, SourcePos: target.Position,
				IsDebuff: true,
			},
		})
	}
}

// t61ReactionCapFor 返回 1216 反应引擎激活的 2/4/6 件套数（1/2/3 组，对应每损 10% 最大生命推进 5%/10%/15%）。
func t61ReactionCapFor(f *CombatFighter) int32 {
	if hasT52SuitBuff(f, SuitBuffBoost3) {
		return 3
	}
	if hasT52SuitBuff(f, SuitBuffBoost2) {
		return 2
	}
	if hasT52SuitBuff(f, SuitBuffBoost1) {
		return 1
	}
	return 0
}
