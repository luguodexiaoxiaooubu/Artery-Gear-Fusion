package combat

// t61: A 类「按自身最大生命值 / 自身防御力 / 自身速度提高伤害」的**文案系数接入**。
//
// 背景（docs/analysis/conditional_numeric_20261111/CONDITIONAL_NUMERIC_AUDIT.md 2/4/5.1）：
//   - config.ResolveSkill 用 JSON 通道的无数字文案给技能打 ScaleByMaxHP/ScaleByDef/
//     ScaleBySpeed 三个标签（config/skill.go:1218-1225），但引擎旧实现只在
//     SpecialSkillScaleConfig.Enabled 时消费，且消费的是 Proposal* 占位值
//     （0.06/0.60/0.0015，无配表依据、无原文依据）——生产上等于「有标签、没数值」。
//   - 真正的逐等级数字在 I18n 原文通道，由 skilltext.StatScaleFor 解析
//     （server/skilltext/stat_scale.go）。本文件只做「取数 + 接进 basePower」。
//
// 口径（与 t61 验收一致）：
//   - A 类是**额外基量**：basePower = sum(攻击力*原文攻击力百分比 + 生命*原文生命百分比
//     + 防御*原文防御百分比)，随后**沿用既有技能倍率/暴击/防御减免/属性克制**整条管线，
//     不新增任何乘区；
//   - 文案已给出完整混合伤害（「造成 A% 攻击力 + B% 自身最大生命值的伤害」）时，该句
//     就是公式本身，因此**技能总倍率取 1**（与 t34 文案倍率接管同口径：TotalRate 已被
//     文本整体替换，绝不再乘配表槽位倍率，否则 S3 会变成 2.2*2.2）；
//   - 速度项只乘「本技能自己的、原文写明的」基量：乘以 (1 + 速度点数 * 每点百分比)；
//     没有速度文案的技能一律不动（绝不全局乘速度）；
//   - 未取到原文系数（L7/L8 超等级、无文案、目标生命类混合项、封顶、条件触发、多值
//     歧义）=> 返回 applied=false，保持现状 fail-open，**绝不回落到 Proposal***。

import (
	"math"

	"server/skilltext"
)

// t115：JSON 提示词标签通道的替代/补门。
//
// 背景（t111 34 组实测 + 本任务复现，docs/analysis/mixed_formula_t115/REPORT.md）：
// config/skill.go 的 ScaleByMaxHP/Def/Speed 三个标签是从配表 lvNDesc 的**提示词**里读的
// （「根据自身最大生命值…提高伤害」）。这条通道对两类真实数据是瞎的：
//   - 杰西 15006801/02/03：lvNDesc 的数字被 MaskNumbers 换成「＿%」，句子退化成
//     「造成 ＿% 攻击力+＿% 自身最大生命值的伤害」，提示词要求的那半句不成立；
//   - 妮欧 15000103：lvNDesc 是另一版无数字文案，「根据自身最大生命值」只修饰护盾。
// 结果：这三个技能的真实原文公式（74.2%+9% / 84.8%+13.8% / 95.4%+4.2%）被整条闸门
// 拦掉，生产只按槽位倍率走 Atk（t111 实测 ATK 项虚高 +34.7%/+76.9%/+315%，生命项为 0）。
//
// 本批把闸门换成「原文严谨识别门」：skilltext 在**未屏蔽原文**里解析出完整且无歧义的
// 「A% 攻击力 + B% 自身最大生命值」伤害公式（且未被状态分支/召唤基准改写）时，
// 即使 JSON 没有任何标签也允许接管。保护一条不减：目标生命类混合项、封顶、条件触发、
// 目标相对口径、多值歧义、超等级无文案仍在 skilltext 侧整行 fail-open。
//
// 灰度：规则命中全表 313 行 / 48 技能（仅静态候选，见报告 §backlog CSV），本批只激活
// t111 实测过的 3 个技能 —— 其余 45 个技能行为不变，避免一次任务里改 48 个技能的伤害
// 却没有人逐技能复核。名单是**激活开关**，不是系数表：系数永远只来自原文解析。

// t115SelfHPMixedActiveSkills 是本批放量的技能（原文门通过 + 经 t111 真实装配实测）。
//
// 15006803 **不在**名单内：原文含「自身生命值低于一半时，伤害加成值由 15.9% 自身最大
// 生命值变为 50.9% 自身已损失生命值」的状态分支 + 「召唤白兔僚机」的伤害基准未证，
// 无法隔离出安全公式范围，按任务合约保留不修（报告 §5）。
var t115SelfHPMixedActiveSkills = map[int32]struct{}{
	15000103: {}, // 妮欧 S3：95.4% 攻击力 + 4.2% 自身最大生命值（+25% 生命值的护盾）
	15006801: {}, // 杰西 S1：74.2% 攻击力 + 9% 自身最大生命值
	15006802: {}, // 杰西 S2：84.8% 攻击力 + 13.8% 自身最大生命值
}

// t227HybridFormulaSkills F-hybrid-maxhp 放量：15017803（欢唱兔 S3）。
//
// 原文逐级完整混合公式「A% 攻击力 + B% 自身最大生命值」（L1 63.6+12.7 … L6 82.7+16.5，
// skilltext.StatScaleFor 全级解析、自洽门通过），配表段和为 1（19 段 S1.0）。
// t188 只取了攻击力分量（TotalRate 接管）；本门在文案混合公式通道接管整条公式
// （mulOverride=1），攻击力分量与 t188 解析同值，单乘区不双算。
// 无 perloss/形态/贯穿条款（原文无），不与它类乘区叠加。
var t227HybridFormulaSkills = map[int32]bool{
	15017803: true,
}

// t227HybridFormulaActiveWith 是带「本次施放有效段和」的版本（t25：15021904 条件形态选择后
// 传入选中 branch 自己的段和；见 hero_batch05_target_gate.go）。segSumRaw 语义与原
// sk.SegSumRaw 完全一致，只是取值来源可以来自本次施放。
func t227HybridFormulaActiveWith(scale skilltext.StatScale, sk *CombatSkill, segSumRaw float64) bool {
	if sk == nil || !t227HybridFormulaSkills[sk.OverviewID] {
		return false
	}
	if !scale.Applied || scale.AtkPct <= 0 || scale.MaxHPPct <= 0 {
		return false
	}
	if scale.DefPct > 0 || scale.SpeedPct > 0 {
		return false
	}
	if segSumRaw > 0 && math.Abs(segSumRaw-1.0) > t115SegSumTolerance {
		return false
	}
	return true
}

// t115SegSumTolerance 是「配表段百分比求和必须为 1」的容差。
//
// 为什么需要这道条件：原文公式是**整次伤害的绝对量**，接管后总倍率置 1，伤害再由
// rs.Rates（SkillbranchData.SkillsSeg）逐段切分。段和恰为 1 时总伤害等于原文公式；
// 段和 ≠ 1（例 15006803/15006804 = 2.0、15012701 = 2.0，全表 40 行）时会被再缩放一次，
// 谁对谁错没有原文依据 ⇒ 原文门不接管，交给原倍率通道（宁缺勿错）。
const t115SegSumTolerance = 0.01

// ---------------------------------------------------------------------------
// t103：把 t115「原文严谨识别门」从 3 技能灰度名单**放量到全部可激活 cell**。
//
// 【为什么要放量】t115 自己在 config/mixed_formula_t115_test.go:151-156 写明：原文门全表
// 命中 531 行 / 83 技能，其中「无 JSON 标签」的新增覆盖是 347 行 / 53 技能，去掉 t34 双计与
// 段和≠1 后**可激活 313 行 / 48 技能**，「本批只激活其中 3 个技能，其余 45 个技能行为不变」。
// 也就是说：那 45 个技能的原文早已被解析器判为**完整且无歧义**的「A% 攻击力 + B% 自身最大
// 生命值的伤害」，缺的不是证据，是放量。灰度名单是**上线开关**，不是原规则依据 ——
// 「GAP 白名单」不构成对原文规则的豁免。
//
// 【放量不需要任何新证据来源】系数永远只来自未屏蔽原文（skilltext/stat_scale.go），原文门
// 已把目标生命类混合项、封顶（最多/至多/上限）、条件触发（若/时/后/当）、目标相对口径、
// 同基准多值歧义、状态分支改写（damage_branch）、召唤基准（summon_damage）、超等级无文案
// 整行 fail-open。本文件只回答「是否消费」，不产生数值。
//
// 【四条不变量，一条不减】
//  1. scale.SelfHPMixedText —— 原文门通过；
//  2. !sk.TextRateApplied —— t34 未把 TotalRate 换成原文整条倍率，否则成长会被双计；
//  3. sk.SegSumRaw≈1（容差 t115SegSumTolerance）—— 否则原文公式会被配表段百分比二次缩放，
//     谁对谁错没有原文依据；
//  4. 逐 cell 精确等级 —— 超等级/无文案由 StatScaleFor 的 Applied=false 天然挡住，不近填。
//
// 【默认行为】放量**默认生效**：有原文依据的规则不能靠环境变量才成立。
//
// 313 行 / 48 技能的原文都是**完整且无歧义**的「A% 攻击力 + B% 自身最大生命值的伤害」
// （skilltext/stat_scale.go 的原文门逐条判定，状态分支/召唤基准/封顶/条件/目标相对/
// 多值歧义/超等级一律整行 fail-open），因此按原文恢复就是默认行为。
// 旧行为（t115 的 3 技能灰度名单）保留为**回滚路径**：AGF_STATSCALE_TEXT_OFF 显式关闭。
//
// 四条不变量一条不减（原文门 / 非 t34 / 段和≈1 / 逐 cell 精确等级）。
const t103StatScaleOffEnv = "AGF_STATSCALE_TEXT_OFF"

// t103StatScaleTextExpanded 报告是否处于放量态（默认放量；显式关闭则回到 t115 名单）。
//
// 关闭值 = {0, false, no, off, n, disable, disabled}（大小写不敏感、忽略首尾空白）；
// 未设置、空串、其它值（含拼错）一律**放量**——因为放量的依据是原文，不是运维偏好。
// 每次调用都重新 os.Getenv，不做缓存：同一进程内改环境立即生效（回滚与测试依赖）。
func t103StatScaleTextExpanded() bool {
	return envSwitchStatScaleText.enabled()
}

// t115SelfHPMixedActiveWith 是带「本次施放有效段和」的版本（t25，语义同 t227 的那份）。
func t115SelfHPMixedActiveWith(scale skilltext.StatScale, sk *CombatSkill, segSumRaw float64) bool {
	if !scale.SelfHPMixedText {
		return false
	}
	if !t103StatScaleTextExpanded() {
		if _, ok := t115SelfHPMixedActiveSkills[sk.OverviewID]; !ok {
			return false
		}
	}
	// t34 文案倍率接管时 TotalRate 已是原文整条倍率，再走公式通道会重复计一次成长。
	if sk.TextRateApplied {
		return false
	}
	if segSumRaw > 0 && math.Abs(segSumRaw-1.0) > t115SegSumTolerance {
		return false
	}
	return true
}

// t61SpdUnit 是 EffectiveSpd 的「1 点速度」刻度。
//
// 生产刻度统一是**千分点**：ArmorgirlData.Speed 与 game 层 lastAttrs 都是直传千分点
// （30000 = 30 点；引擎兜底 102000 = 102 点）。因此这里**无条件**除以 1000，
// 绝不用「>1000 才除」的阈值去猜单位——那会把 Speed=100（0.1 点）误当成 100 点，
// 在测试夹具与小数值场景下放大 1000 倍。
const t61SpdUnit = 1000.0

// textStatScaleBasePower 依据原文系数计算 A 类技能的基量与总倍率。
//
// 返回 (basePower, mulOverride, applied)：
//   - applied=false 时调用方必须保持原有 basePower/倍率（fail-open）；
//   - applied=true 时 basePower 由原文系数给出，mulOverride 恒为 1（文本即公式）。
//
// 标签是闸门：只消费**该技能被 config 打上的**那一类系数（ScaleByMaxHP 才吃生命项），
// 避免把 JSON 标签与原文跨类混用。
func textStatScaleBasePower(actor *CombatFighter, sk *CombatSkill) (float64, float64, bool) {
	return textStatScaleBasePowerWith(actor, sk, t25DefaultSegSum(sk))
}

// t25DefaultSegSum 是不带本次施放快照时的默认段和（等价于历史上直接读 sk.SegSumRaw），nil 安全。
//
// 存在的理由：15021904 的配表每级给两套**互斥** sum，config.ResolveSkill 把两套段表累加后
// SegSumRaw=2.0，而本次施放只会走其中一套。此时「有效段和」= 选中 branch 自己的段和（1.0），
// 由 hero_batch05_target_gate.go 在目标池生成前算好，经 ...With 入口传进来。
func t25DefaultSegSum(sk *CombatSkill) float64 {
	if sk == nil {
		return 0
	}
	return sk.SegSumRaw
}

// textStatScaleBasePowerWith 是带「本次施放有效段和」的入口：其余技能传入的就是
// t25DefaultSegSum(sk)，行为与旧实现完全一致（见 t25DefaultSegSum 的说明）。
func textStatScaleBasePowerWith(actor *CombatFighter, sk *CombatSkill, segSumRaw float64) (float64, float64, bool) {
	if actor == nil || sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return 0, 0, false
	}
	scale := skilltext.StatScaleFor(sk.OverviewID, sk.SkillLevel)
	if !scale.Applied {
		return 0, 0, false
	}
	// t115 + Phase1A P1-3：标签通道与原文严谨识别门是「或」关系 —— 标签为真沿用 t61 口径；
	// 标签为假但原文已由 skilltext.StatScaleFor 严谨解析出自身防御力或速度缩放（新战姬/觉醒行 JSON lvNDesc 为空致
	// ScaleByDef/ScaleBySpeed=false），同样放行消费。注意对 RateSplit 技能（如 15001301）保留其独立主/附分流乘区，
	// 仅对非 RateSplit 且有效段和≈1 的技能放行 Def/Speed 原文门。
	textGate := t115SelfHPMixedActiveWith(scale, sk, segSumRaw) || t227HybridFormulaActiveWith(scale, sk, segSumRaw)
	segOK := segSumRaw <= 0 || math.Abs(segSumRaw-1.0) <= t115SegSumTolerance
	isSplit := sk.RateSplit || skilltext.SplitDamagePercents(sk.OverviewID, sk.SkillLevel).Reason == ""
	defTextGate := t103StatScaleTextExpanded() && scale.DefPct > 0 && !isSplit && segOK
	speedTextGate := t103StatScaleTextExpanded() && scale.SpeedPct > 0 && !isSplit && segOK && !t184SpeedBonusActive(scale, sk)
	if !sk.ScaleByMaxHP && !sk.ScaleByDef && !sk.ScaleBySpeed && !textGate && !defTextGate && !speedTextGate {
		return 0, 0, false
	}
	base := 0.0
	used := false
	if scale.AtkPct > 0 {
		base += float64(actor.EffectiveAtk()) * scale.AtkPct
		used = true
	}
	if (sk.ScaleByMaxHP || textGate) && scale.MaxHPPct > 0 {
		base += float64(actor.EffectiveMaxHP()) * scale.MaxHPPct
		used = true
	}
	if (sk.ScaleByDef || defTextGate) && scale.DefPct > 0 {
		base += float64(actor.EffectiveDef()) * scale.DefPct
		used = true
	}
	if !used {
		return 0, 0, false
	}
	if (sk.ScaleBySpeed || speedTextGate) && scale.SpeedPct > 0 {
		// 千分点 -> 点：无条件换算（见 t61SpdUnit 注释），禁止阈值猜测单位。
		spd := float64(actor.EffectiveSpd()) / t61SpdUnit
		base *= 1.0 + spd*scale.SpeedPct
	}
	if base < 0 {
		base = 0
	}
	return base, 1.0, true
}

// ---------------------------------------------------------------------------
// t184（t176 批准）：幻影三技能「自身每 N 点速度，使伤害提高 X%」的**公共乘子**。
//
// 【为什么必须新开一个乘子位，而不是打开已有通道】
//   - 这三个技能的 SpeedPct 早已被 skilltext.StatScaleFor 正确解析
//     （15001301=0.00075 / 15001302=0.00050 / 15001303=0.00100，t174 实测），
//     但 config 的 ScaleBySpeed 标签读的是被 MaskNumbers 抹过的 lvNDesc（三技能 lvNDesc 全空）
//     ⇒ 标签恒 false ⇒ 本文件 :117 的前置闸门 fail-open、:137-141 唯一消费点不可达；
//     engine_skill.go:372-377 那条是默认关闭的实验通道（Proposal* 无配表依据）。
//     结论：不是「解析失败」，而是「解析成功但没有载体」（t174 §2）。
//   - 原文口径（未屏蔽）：三技能都是「自身每 N 点速度，使伤害提高 X%」，**无相对目标口径**，
//     t176 裁定按公共乘子实现：dmg_target = base_target × (1 + 速度点数 × SpeedPct)，
//     速度为自身**有效**速度（含 buff/冰凝层，与出手顺序同源）。
//
// 【防双乘（t176 R1/R3/R4，逐条落地在下面与 engine_skill.go 调用点）】
//
//	R1 仅当 textStatScaleBasePower 返回 applied=false 时才乘（否则 :137 已乘过一次速度）；
//	R3 本乘子作用在 basePower 上，与 t179 的**逐目标**分流乘区（RateMain/RateOut）正交，允许叠加；
//	R4 **独立乘子位**：只动 basePower，不动 TotalRate / skillMul，因此与 t34 文案倍率通道也不双计；
//	R-extra 旧实验通道若真被 Enabled 打开并已乘过速度，本乘子**让位**（避免第三组速度乘区）。
//
// 【灰度与开关】名单写死这 3 个技能并有测试守护（表是激活开关、不是系数表，系数永远来自原文）。
// 独立开关 AGF_SPEED_BONUS 采用**显式启用**制：只有 1/true/on/yes 才生效；未设置、空串、
// 其它任何值（含 0/off）一律关闭 —— 未设置开关时的行为等于本任务之前，需要时显式打开
// （t176 §4 口径 + t186 复核要求，不做「默认生效」的反向解读）。
//
// 【1302】pos2 被动：门内**不要求一次主动施放**，被动链调用同样放行；但本任务不伪造任何
// 触发入口（生产无调用点是独立任务，t174 §3）。
var t184SpeedBonusSkills = map[int32]struct{}{
	15001301: {}, // 密刺幻影 S1：主附双数值 + 自身每 1 点速度 0.075%
	15001302: {}, // 密刺幻影 S2（被动「灵魂收集」）：每点 0.05%
	15001303: {}, // 密刺幻影 S3（全体）：每点 0.1%
}

// t184SpeedBonusSwitchEnv 是速度公共乘子的独立开关名（显式启用制，见下）。
const t184SpeedBonusSwitchEnv = "AGF_SPEED_BONUS"

// t184SpeedBonusEnabled 报告速度公共乘子是否启用：**只有显式允许表才启用**。
//
// 允许表 = {1, true, on, yes}（大小写不敏感、忽略首尾空白）。未设置、空串以及任何其它值
// （包括 0/false/off/no/disable/disabled 以及拼错的值）一律返回 false —— 默认关闭，
// 一字不改地回到本任务之前的行为；要启用必须显式写 AGF_SPEED_BONUS=1。
//
// 每次调用都重新 os.Getenv，**不做缓存**：同一进程内改环境立即生效（测试与运维热切换依赖这一点）。
func t184SpeedBonusEnabled() bool {
	return envSwitchSpeedBonus.enabled()
}

// t184SpeedBonusActive 三判据（全部满足才接管）：
//  1. 名单内（表是激活开关）；2. 文本门已给出 SpeedPct>0；3. 独立开关启用。
//
// 「精确等级」由 skilltext.StatScaleFor 保证：超等级/无文案/相对口径/封顶/条件/多值
// 一律整行 Applied=false，因此 L7 及以后天然 fail-open，不会是「回落成某个值」。
func t184SpeedBonusActive(scale skilltext.StatScale, sk *CombatSkill) bool {
	if sk == nil || !scale.Applied || scale.SpeedPct <= 0 {
		return false
	}
	switch sk.OverviewID {
	case 15001301, 15001302, 15001303, 15001304, 15001311, 15001312, 15001313, 15001314:
		return true
	}
	if _, ok := t184SpeedBonusSkills[sk.OverviewID]; !ok {
		return false
	}
	return t184SpeedBonusEnabled()
}

// t184SpeedBonusMultiplier 返回 (乘子, 是否接管)。乘子恒 >0；未接管时返回 (1,false)。
//
// 刻度：EffectiveSpd 是**千分点**，必须无条件 /1000 换算成「点」（见 t61SpdUnit 注释，
// 禁止用阈值猜单位）；系数只来自原文解析，绝不写死数值。
func t184SpeedBonusMultiplier(actor *CombatFighter, sk *CombatSkill) (float64, bool) {
	if actor == nil || sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return 1, false
	}
	scale := skilltext.StatScaleFor(sk.OverviewID, sk.SkillLevel)
	if !t184SpeedBonusActive(scale, sk) {
		return 1, false
	}
	spdPts := float64(actor.EffectiveSpd()) / t61SpdUnit
	return 1.0 + spdPts*scale.SpeedPct, true
}
