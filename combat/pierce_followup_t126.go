package combat

// t126 补齐「具名/条件贯穿」两条原文明写的规则（在 t115 逐技能贯穿之上，不改 t115 判定）。
//
// 一、具名贯穿升级（15000417 / 15019118）
//
//	15000417 原文（I18nData_Xls.lua Skilloverview_lv1Desc_15000417，逐字）：
//	  「使用「海妖莺歌」主动攻击敌方目标时，贯穿效果量提升，由 贯穿 目标 50% 防御力提升至
//	   贯穿 目标 70% 防御力。同时使用「海妖莺歌」主动攻击敌方目标后，赋予全体己方目标
//	   〈攻击力上升〉状态，持续 2 回合。」
//	15019118 原文（I18nData_Xls_1.lua Skilloverview_lv1Desc_15019118）：
//	  「使用「唤罡风」攻击敌方目标时，贯穿效果量提升，由 贯穿 目标 30% 防御力提升至
//	   贯穿 目标 50% 防御力。」
//
// 归属（配表逐行，见 docs/analysis/complete_skill_repair_v2/pierce_followup/REPORT.md）：
//   - 15000417 note=傀儡之王妮欧_2技能_RANK3，maxLevel=1，level1=[11000426]；
//     15000407 note=傀儡之王妮欧_2技能_RANK3，maxLevel=5，level1=[11000426]  ← 同一效果行
//   - 15019118 note=SP北斗黑狐2技能-RANK4，level1=[11019121]；
//     15019108 note=SP北斗黑狐2技能-RANK4，level1=[11019121]               ← 同一效果行
//
// 因此这两条**不是**「是否持有被动」的运行时分支：它们本身就是 RANK 变体的描述行，
// 与其对应的可施放变体共享同一条效果 id（11000426 / 11019121）。原文写「由 A 提升至 B」
// 是该变体相对基础变体的差值描述，本变体生效值是 B。
//   - 基础变体 15000402/15000405/15000406 文案只写 50% ⇒ t115 逐技能解析已经给 50%；
//   - 升级变体 15000407/15000408/15000409/15000410 文案只写 70% ⇒ 已给 70%；
//   - 描述行 15000417 文案同时写 50% 与 70% ⇒ t115 因「两个贯穿值」整行拒用（=0），
//     本文件按上述效果行归属取 B（70%），不再拒用。
// 同一技能的不同变体是**不同 skill id**（配表 note 的 _RANKn / 觉醒 后缀各占一行），
// 不存在同一 id 运行期升级，因此不会与 50% 变体重复。
//
// 二、条件额外贯穿（15405203 / 15405204）
//
//	15405203 原文：15019118 无此句；本句逐字取自 Skilloverview_lv1Desc_15405203：
//	  「对单体敌方目标造成 159% 攻击力的伤害，若有己方目标处于减益状态，则自身获得
//	   40% 额外贯穿。」
//	15405204（觉醒变体）原文：
//	  「…若有己方目标处于减益状态，则自身获得 40% 额外贯穿，同时每有 1 名除自身外
//	   己方目标处于减益状态，使自身额外获得一层 20% 额外贯穿，可叠加。」
//	L1–L6 除伤害倍率外逐字相同（159%/167.0%/174.9%/174.9%/190.8%/214.7%）。
//   - 门槛句「有己方目标处于减益状态」原文未写「除自身外」，而叠加句明确写「除自身外」
//     ⇒ 按原文字面对照：门槛含自身，叠加层数不含自身。
//   - 「可叠加」原文未给上限 ⇒ 不设上限；实际受队伍人数约束。
//   - 减益判定沿用本仓既有弱化判据 t61TargetHasDebuff（BuffstateData type==2 且
//     Duration>0），不另立标准；存活判定用 IsDead。
//   - 「额外贯穿」与模块 1002 / 套装 1218 / 子域 50999509 的合成：原文均未写叠加次序，
//     沿用既有逐次缩防（工程约定，见报告「未证」），本文件只在链尾追加一次。
//
// 以上所有数值均从原文解析，代码内不写死任何倍率/人数上限。

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
)

var (
	// t126UpgradeLeadRe 描述行的引导句：「使用「X」…」。
	t126UpgradeLeadRe = regexp.MustCompile(`使用\s*「[^」]+」`)
	// t126UpgradeFromRe 「由 贯穿 目标 A% 防御力」。
	t126UpgradeFromRe = regexp.MustCompile(`由\s*贯穿\s*(?:目标|敌人)?\s*([0-9.]+)\s*%\s*防御力?`)
	// t126UpgradeToRe 「提升至 贯穿 目标 B% 防御力」。
	t126UpgradeToRe = regexp.MustCompile(`提升至\s*贯穿\s*(?:目标|敌人)?\s*([0-9.]+)\s*%\s*防御力?`)
	// t126CondBaseRe 门槛句给出的基础额外贯穿。
	t126CondBaseRe = regexp.MustCompile(`若有己方目标处于减益状态[，,]\s*则自身获得\s*([0-9.]+)\s*%\s*额外贯穿`)
	// t126CondPerAllyRe 每名除自身外减益友军追加的一层额外贯穿。
	t126CondPerAllyRe = regexp.MustCompile(`每有\s*1\s*名除自身外己方目标处于减益状态[^。]*?额外获得一层\s*([0-9.]+)\s*%\s*额外贯穿`)
)

// t126UpgradePiercePct 从「由 贯穿 目标 A% 防御力 提升至 贯穿 目标 B% 防御力」解析
// (A, B)。导引句必须是「使用「…」」形式，避免把别的句子误当升级。
func t126UpgradePiercePct(desc string) (from, to float64, ok bool) {
	s := stripSkillTextTags(desc)
	if s == "" || !strings.Contains(s, "提升至") || !t126UpgradeLeadRe.MatchString(s) {
		return 0, 0, false
	}
	fm := t126UpgradeFromRe.FindStringSubmatch(s)
	tm := t126UpgradeToRe.FindStringSubmatch(s)
	if fm == nil || tm == nil {
		return 0, 0, false
	}
	f, e1 := strconv.ParseFloat(fm[1], 64)
	tv, e2 := strconv.ParseFloat(tm[1], 64)
	if e1 != nil || e2 != nil || f <= 0 || tv <= f || tv > 100 {
		return 0, 0, false
	}
	return f, tv, true
}

// t126ParseConditionalPierce 解析条件型额外贯穿：base=门槛给出的百分点，
// perAlly=每名除自身外减益友军追加的百分点（无该句时为 0）。
func t126ParseConditionalPierce(desc string) (base, perAlly float64, ok bool) {
	s := stripSkillTextTags(desc)
	m := t126CondBaseRe.FindStringSubmatch(s)
	if m == nil {
		return 0, 0, false
	}
	b, err := strconv.ParseFloat(m[1], 64)
	if err != nil || b <= 0 || b > 100 {
		return 0, 0, false
	}
	if pm := t126CondPerAllyRe.FindStringSubmatch(s); pm != nil {
		if v, e := strconv.ParseFloat(pm[1], 64); e == nil && v > 0 && v <= 100 {
			perAlly = v
		}
	}
	return b, perAlly, true
}

// t126SkillDesc 取该技能当前等级的原文（I18n 优先，JSON lvNDesc 兜底，与 t115 同源）。
func t126SkillDesc(sk *CombatSkill) string {
	if sk == nil {
		return ""
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return ""
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return ""
	}
	return t115DescForSkill(ov, sk.SkillLevel, sk.OverviewID)
}

// t126SkillBasePiercePct 该技能自身的无条件贯穿百分点：优先 t115 逐技能解析（单值/台阶型），
// 其次「由 A 提升至 B」描述行取 B。两者互斥，不会相加。
func t126SkillBasePiercePct(sk *CombatSkill, eDef int32) float64 {
	return t126SkillBasePiercePctForTarget(sk, nil, eDef)
}

func t126SkillBasePiercePctForTarget(sk *CombatSkill, target *CombatFighter, eDef int32) float64 {
	if sk == nil || sk.IsPassive {
		return 0
	}
	if spec := t115SkillPierceSpecForTarget(sk, target); spec.BasePct > 0 {
		return t115PiercePct(spec, eDef)
	}
	if _, to, ok := t126UpgradePiercePct(t126SkillDesc(sk)); ok {
		return to
	}
	return 0
}

// t126OtherDebuffedAllyCountLocked 除 actor 自身外的存活减益友军数量。
func (e *CombatEngine) t126OtherDebuffedAllyCountLocked(actor *CombatFighter) float64 {
	if e == nil || actor == nil {
		return 0
	}
	n := 0.0
	for _, ally := range e.teamForSideLocked(actor.Side) {
		if ally == nil || ally == actor || ally.IsDead {
			continue
		}
		if t61TargetHasDebuff(ally) {
			n++
		}
	}
	return n
}

// t126AnyAllyDebuffLocked 「有己方目标处于减益状态」（原文未排除自身 ⇒ 含自身）。
func (e *CombatEngine) t126AnyAllyDebuffLocked(actor *CombatFighter) bool {
	if e == nil || actor == nil {
		return false
	}
	if !actor.IsDead && t61TargetHasDebuff(actor) {
		return true
	}
	return e.t126OtherDebuffedAllyCountLocked(actor) > 0
}

// t126ConditionalExtraPiercePctLocked 条件型额外贯穿百分点；条件不满足返回 (0,false)。
func (e *CombatEngine) t126ConditionalExtraPiercePctLocked(actor *CombatFighter, sk *CombatSkill) (float64, bool) {
	if e == nil || actor == nil || sk == nil || sk.IsPassive {
		return 0, false
	}
	base, perAlly, ok := t126ParseConditionalPierce(t126SkillDesc(sk))
	if !ok {
		return 0, false
	}
	if !e.t126AnyAllyDebuffLocked(actor) {
		return 0, false
	}
	pct := base
	if perAlly > 0 {
		pct += perAlly * e.t126OtherDebuffedAllyCountLocked(actor)
	}
	return pct, true
}

// t126PiercedDefLocked 段初 EffectiveDef 链的链尾一次缩防：无目标实例时对属性限定条款 fail-closed。
func (e *CombatEngine) t126PiercedDefLocked(actor *CombatFighter, sk *CombatSkill, eDef int32) int32 {
	return e.t126PiercedDefForTargetLocked(actor, nil, sk, eDef)
}

// t126PiercedDefForTargetLocked 段初 EffectiveDef 链的链尾一次缩防：技能自身贯穿（含目标属性限定与升级描述行）
// 与条件型额外贯穿统一在这里合成，只缩防御项，且只缩一次（不与 t115 重复相减）。
func (e *CombatEngine) t126PiercedDefForTargetLocked(actor, target *CombatFighter, sk *CombatSkill, eDef int32) int32 {
	if sk == nil || sk.IsPassive || eDef <= 0 {
		return eDef
	}
	pct := 0.0
	if !skillFullOwnsDefPierce(sk.OverviewID) {
		pct = t126SkillBasePiercePctForTarget(sk, target, eDef)
	}
	if sk.OverviewID == 15011303 || (sk.OverviewID >= 15011311 && sk.OverviewID <= 15011314) {
		spec, ok := t11303SpecFor(sk.OverviewID, sk.SkillLevel)
		// HERO-P1-12: S3 自身的 6 层贯穿（基础 20% / EW 30%）与〈贯穿模块〉状态（固定 20%）相互独立，
		// 持有〈贯穿模块〉时绝不得清零 S3 自身 6 层贯穿。
		if !ok || actor == nil || actor.T11302Stacks < spec.Th6 {
			pct = 0
		}
	}
	if h2YuiS1PierceGated(e, sk, actor) {
		pct = 0
	}
	if extra, ok := e.t126ConditionalExtraPiercePctLocked(actor, sk); ok {
		pct += extra
	}
	if pct <= 0 {
		return eDef
	}
	if pct > 100 {
		pct = 100
	}
	return t115ApplyPierce(eDef, pct)
}
