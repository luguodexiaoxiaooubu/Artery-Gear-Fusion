package combat

// t103：B 类混合项「A% 攻击力 + B% 目标生命值」的**生产消费点**。
//
// 【为什么单独成文件而不并进 stat_scale.go】
//   - A 类（自身最大生命/防御/速度）是**施放者**属性，在 basePower 里算一次即可；
//   - B 类的基量是**目标**属性，逐目标不同，必须在逐目标结算处（engine_skill.go 的
//     target 循环）取值，不能在 actor 级 basePower 里算。
//     把两者放一起会让「一次算好、全目标共用」的假设泄漏到 B 类上。
//
// 【接入口】engine_skill.go 每个目标的段结算前调用 targetHPBasePower：
//   - ok=true ⇒ 该目标的 basePower 与 targetMul 被原文公式整体替换（mul 恒 1，
//     与 t115 的「文本即公式」同口径：绝不再乘槽位倍率，否则 2.2*2.2）；
//   - ok=false ⇒ 调用方必须逐字保持原 basePower/targetMul（fail-open）。
//
// 【基量口径（实现口径，不是原版证明）】
//   - 目标最大生命值 = target.EffectiveMaxHP()（含 buff 的最大生命）
//   - 目标已损失生命值 = EffectiveMaxHP() - target.HP（夹到 >=0）
//   - 目标当前生命值   = target.HP（夹到 >=0）
//   三者在原版是否走「有效最大生命」未知；本实现与既有 DOT 三基量
//   （combat/buff_tick.go:714-760，DOTBasisTargetMaxHP 用 EffectiveMaxHP）同源。
//
// 【四道门（全部满足才接管）】
//  1. 原文严谨门通过（skilltext.TargetHPMixedFor.Applied，精确等级、无封顶/条件/相对/附加）；
//  2. 本技能未被 t34 文案倍率整体接管（sk.TextRateApplied=false），避免重复计一次成长；
//  3. 配表段百分比和 ≈1（与 t115 同一容差）：段和≠1 时接管会被再缩放一次，谁对谁错无原文依据；
//  4. 目标存在且存活。
//
// 【回滚】AGF_TARGETHP_MIX=0（或 false/no/off/disable）⇒ 全表回到本任务之前：B 类
// 仍然整行 fail-open。默认开启（与 AGF_TEXT_DAMAGE 同款语义，每次现读环境变量）。

import (
	"server/skilltext"
)

// t103TargetHPMixSwitchEnv 是 B 类混合项的独立回滚开关。
const t103TargetHPMixSwitchEnv = "AGF_TARGETHP_MIX"

// t103TargetHPMixEnabled 报告 B 类通道是否生效（默认 true）。
func t103TargetHPMixEnabled() bool {
	return envSwitchTargetHPMix.enabled()
}

// t103TargetHPSegSumTolerance 与 t115 同一容差（配表段百分比求和必须为 1）。
const t103TargetHPSegSumTolerance = 0.01

// targetHPBasePower 返回该目标在原文 B 类公式下的 (basePower, mulOverride)。
// ok=false 时调用方必须保持原有 basePower/targetMul。
// t103FormCoupledExcluded 是**形态耦合**技能 id：同一段 lvNDesc 里同时写着攻城形态与特种形态
// 两套公式（数字不同），实际生效取决于单位当前形态，而形态链由配表 evolSkill 决定：
//
//	15006603 = 攻城蜘蛛_atk3（攻城本体）  evolSkill=[15006606]
//	15006606 = 攻城蜘蛛_车下_atk3（车下/特种） evolSkill=[15006603]
//
// 原文两段逐字相同（t115 HANDOFF_TO_103_DUAL_FORM 已核），但**攻城行只属于攻城形态**。
// 本消费点按段抽取「A% 攻击力 + B% 目标最大生命值」拿到的是**攻城行**，因此对 15006606
// 接管会造成形态污染（把攻城伤害算到车下形态上）。⇒ 车下 id 一律不接管，等形态 consumer
// 生成后按当前形态选段（由 t115/t122 的形态链统一处理，本文件不猜形态）。
var t103FormCoupledExcluded = map[int32]struct{}{
	15006606: {}, // 攻城蜘蛛_车下_atk3：攻城行不得用于车下形态
}

func targetHPBasePower(actor, target *CombatFighter, sk *CombatSkill) (float64, float64, bool) {
	return targetHPBasePowerWith(actor, target, sk, t25DefaultSegSum(sk))
}

// targetHPBasePowerWith 是带「本次施放有效段和」的入口（t25）：段和是门 3 的不变量，
// 15021904 这类「每级两套互斥 sum」的技能在本次施放里只走一套，必须传选中 branch 自己的
// 段和，否则原文公式会被拒用。其余技能传入 t25DefaultSegSum(sk)（= sk.SegSumRaw），行为不变。
func targetHPBasePowerWith(actor, target *CombatFighter, sk *CombatSkill, segSumRaw float64) (float64, float64, bool) {
	if actor == nil || target == nil || sk == nil {
		return 0, 0, false
	}
	if sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return 0, 0, false
	}
	if !t103TargetHPMixEnabled() {
		return 0, 0, false
	}
	// 门 0（t115 协调）：形态耦合 id 不接管 —— 段抽取拿到的是攻城行，不能算到车下形态上。
	if _, excluded := t103FormCoupledExcluded[sk.OverviewID]; excluded {
		return 0, 0, false
	}
	// t103 / C3（15011303 / 15011311-13）：**第三套基址**
	// 「A% 攻击力 + B% × max(0, 目标当前生命 − 自身当前生命)，差值封顶 N」。
	// 与 B1（目标生命值）和 15005501/5502（自身最大生命值）三套基址互不混用；
	// 差值口径与封顶都是原文逐字给的（"最多获得 12000 当前生命差值的加成"），不丢封顶、不换成目标生命值。
	if atkPct, diffPct, capv, okC := skilltext.CurrentHPDiffFor(sk.OverviewID, sk.SkillLevel); okC {
		if target.IsDead {
			return 0, 0, false
		}
		if sk.TextRateApplied && absF(sk.TotalRate-atkPct) > 1e-6 {
			// t34 写进来的总倍率必须与原文攻击项一致；否则两条通道读的不是同一句，让位。
			return 0, 0, false
		}
		diff := float64(target.HP) - float64(actor.HP)
		if diff < 0 {
			diff = 0
		}
		if diff > capv {
			diff = capv
		}
		base := float64(actor.EffectiveAtk())*atkPct + diff*diffPct
		return base, 1.0, true
	}
	// Phase2B：15402403（茉汀莉安 S3）「A% 攻击力 + B% 目标已损失生命值，最多获得 20000 目标已损失生命值的加成」
	// I18n Skilloverview_lv1..8Desc_15402403 逐级精确系数。
	if sk.OverviewID == 15402403 && sk.SkillLevel >= 1 && sk.SkillLevel <= 8 && !target.IsDead {
		atkRates := [...]float64{1.696, 1.866, 1.866, 1.866, 1.866, 1.866, 1.866, 2.205}
		lostRates := [...]float64{0.318, 0.318, 0.318, 0.424, 0.424, 0.530, 0.530, 0.530}
		idx := sk.SkillLevel - 1
		lost := float64(target.EffectiveMaxHP() - target.HP)
		if lost < 0 {
			lost = 0
		}
		if lost > 20000 {
			lost = 20000
		}
		base := float64(actor.EffectiveAtk())*atkRates[idx] + lost*lostRates[idx]
		return base, 1.0, true
	}
	// 门 2（t103 修正）：t34 已用文案倍率整体替换 TotalRate 时**不再一律让位**。
	//
	// 原实现一律 fail-open，实测导致 63 个 cell 只结算「A% 攻击力」而丢掉「B% 目标生命值」
	// 那一项（t34 只把文案里的 ATK% 写成 TotalRate，见 config/skill.go:1662-1670），
	// 属于**少算**而不是"已一致"。正确做法与 t61 A 类同一口径：把 ATK% 与 HP% 一起搬进
	// basePower，并把总倍率置 1（由 targetHPBasePower 返回的 mul 统一处理）。
	// 安全条件：t34 写入的 TotalRate 必须与原文解析出的 ATK% 相等（同一数值来源），
	// 否则说明两条通道读到的不是同一句，仍按 fail-open 处理，绝不猜。
	// 门 3（**保持原严谨拒用**）：段和必须 ≈1，否则 fail-open。
	//
	// 曾按主控建议改成"mul=1/SegSum 归一化"，前提是**有原证证明该句是整次总公式**、
	// SkillsSeg 只是比例。实测 76 个 B1 cell 的 SegSumRaw **全部 = 1.0000**（logs/b1_segsum.txt），
	// 归一化对真实生产 cell **零影响（N/A）**，且无任何一条原文/branch/客户端消费链能证明
	// 存在"整次总公式 + 非 1 段比例"的真实 cell。因此不放开该门，也不把归一化计为已恢复：
	// 无证放开会顺带复活 t5 绑定段的 445/156 异常，风险远大于收益。
	if segSumRaw > 0 && absF(segSumRaw-1.0) > t103TargetHPSegSumTolerance {
		return 0, 0, false
	}
	// （下方归一化系数保留为恒 1，等原证到位再启用；当前没有任何生产 cell 会用到 ≠1 的分支。）
	//
	// 原文「造成 A% 攻击力 + B% 目标生命值的伤害」是**整次伤害的总公式**；配表
	// SkillbranchData.SkillsSeg 给的是各段**比例**（每段乘 rate 再乘总倍率）。段和=2 意味着
	// 配表把比例写成了两倍（例 15006603/15006803/15012701），若直接把 basePower 乘各段 rate，
	// 总伤害会被放大 SegSum 倍 —— 那是缩放错误，不是"配表另有原意"。
	// 因此：mul = 1/SegSumRaw，使 Σ(basePower × rate × mul) = basePower = 原文总公式。
	// 若段和 ≤0（无段数据）则 mul 保持 1。
	//
	// 唯一不做归一化的情形：原文明确写「每段/每次」倍率（每段各自成式），此时整次总公式
	// 不成立 —— skilltext 侧已把这类行整行 fail-open（TargetHPMixedFor.Applied=false），
	// 不会走到这里，因此本文件不需要再猜。
	mix := skilltext.TargetHPMixedFor(sk.OverviewID, sk.SkillLevel)
	if !mix.Applied {
		return 0, 0, false
	}
	if sk.TextRateApplied {
		if absF(sk.TotalRate-mix.AtkPct) > 1e-6 {
			return 0, 0, false
		}
	}
	// 门 4：目标必须存活（死亡目标不再结算伤害基量）。
	if target.IsDead {
		return 0, 0, false
	}
	// segMul 恒 1：归一化按门 3 注释**未启用**（无原证；真实 cell 段和全为 1）。
	segMul := 1.0
	base := float64(actor.EffectiveAtk()) * mix.AtkPct
	hp := 0.0
	switch mix.Basis {
	case skilltext.TargetHPBasisMax:
		hp = float64(target.EffectiveMaxHP())
	case skilltext.TargetHPBasisLost:
		hp = float64(target.EffectiveMaxHP()) - float64(target.HP)
	case skilltext.TargetHPBasisCurrent:
		hp = float64(target.HP)
	}
	if hp < 0 {
		hp = 0
	}
	base += hp * mix.HPPct
	if base <= 0 {
		return 0, 0, false
	}
	return base, segMul, true
}

// absF 是本地绝对值（不引入 math 只为一行）。
func absF(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
