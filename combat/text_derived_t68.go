package combat

// t68：1217 侵染套装与“固定抵抗”最小实现。
// 文本事实：2 件套生效、无视固定抵抗、各类演习玩法不生效。
// 这里把“固定抵抗”建模为独立的绝对点数 FixedResist，与比例 Res/EffectiveRes
// 分离；不把比例 res 当概率公式，也不发明新的随机抵抗。
//
// 【消费点 vs 来源 —— t47 注释更正，勿删】
//   - 消费点（真实存在，两处）：
//     ① 本文件 t68FixedResistBlocks：active_buffs.go 在 debuff 挂载前调用，读 target.FixedResist；
//     ② buff_query.go 的 EffectHitFixedResistPermille=1300（13%，t41 实装），
//     经 effectHitResisted ← active_buffs.go 的 debuffResisted 在**生产路径**真实生效。
//     ⇒ 原文「1217 无视固定抵抗」在生产里实际只能绕过 ②的 13%；①的输入见下，恒为 0。
//   - 来源（未接，禁止无证据接源）：CombatFighter.FixedResist 在全仓**没有任何生产写入点**，
//     赋值只出现在测试夹具（text_derived_t68_test.go）；配表与协议均无「固定抵抗」列 ⇒ 生产恒 0、
//     t68 门恒定放行。在拿到原文或抓包证据前，禁止从 Res/等级/属性推导填充，也禁止据此改任何概率常数。

const T68ExerciseBattleType int32 = 7 // EnumBattle.trail（项目现有试炼玩法）

func t68HasInfiltrator(f *CombatFighter) bool {
	return f != nil && hasT52SuitBuff(f, SuitBuffUnfix)
}

// t68FixedResistBlocks 只判定固定抵抗；比例抵抗仍由 debuffResisted() 原入口处理。
// T68FixedResistBlocks 是 t68 固定抵抗门的只读导出，供 simclient 验收场景复用；
// 生产路径仍只经 active_buffs.go 的 t68FixedResistBlocks 调用。
func (e *CombatEngine) T68FixedResistBlocks(caster, target *CombatFighter) bool {
	return e.t68FixedResistBlocks(caster, target)
}

func (e *CombatEngine) t68FixedResistBlocks(caster, target *CombatFighter) bool {
	if target == nil || target.FixedResist <= 0 {
		return false
	}
	if e != nil && e.isExerciseBattle() {
		return true // 演习：1217 不生效，固定抵抗照常
	}
	if t68HasInfiltrator(caster) {
		return false // 非演习：1217 越过固定抵抗
	}
	return true
}
