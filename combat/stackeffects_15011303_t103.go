package combat

import (
	"regexp"
	"strconv"

	"server/skilltext"
)

// t103 / 15011303 族（15011303 / 15011311 / 15011312 / 15011313 / 15011314）叠层条件效果的真实状态身份。
// B09（task-53）：15011314 由 ArmorgirlData 10000113 -> 专武 1113 -> Exclusiveweaponlevellink 1113030 授予，
// 原文（I18nData_Xls）≥3 暴伤 3 回合、≥6 贯穿 30% + 贯穿模块 3 回合；仅扩两处上界，不碰开战+1/50%/默认+6 其余条款。
//
// 原文（C_BATCH_ORIGINAL_TEXT.csv 逐字，L1 例）：
//
//	「自身被动叠加次数大于等于 3 次时，在攻击前赋予自身〈暴击伤害上升〉状态，持续 2 回合；
//	  自身被动叠加次数大于等于 6 次时，贯穿目标 20% 防御力，并在攻击后额外赋予自身〈贯穿模块〉状态，持续 2 回合。」
//
// 状态身份（配表 BuffstateData，**已按 50113xxx = 重刃狮王玛奇 家族确认**）：
//   - 〈暴击伤害上升〉= 50113310：bsType=1, bsInfluence=4, buffItemShow=50999004,
//     bsIcon=buff_critdamageup, bsAddEffect=7000108（cMul +500 千分比 = +50% 暴击伤害）；
//   - 〈贯穿模块〉= 50113311：bsType=1, bsInfluence=20001, buffItemShow=50999509,
//     bsIcon=buff_piercing（与专武 1002 的 40102144 同 itemshow 语义，**乘区复用**不另造）。
//
// 层数来源见 passive_15011302_t103.go（原文「任意角色行动后…记录叠加层数」）。
const (
	t11303CritDmgUpStateID  int32 = 50113310
	t11303PierceModuleState int32 = 50113311
)

var (
	reT11303StackTh = regexp.MustCompile(`被动叠加次数大于等于\s*([0-9]+)\s*次`)
	// 原文含标记内空格：「〈贯穿 目标 20% 防御力〉」⇒ 允许「贯穿」与「目标」之间有空白。
	reT11303Pierce   = regexp.MustCompile(`贯穿\s*目标\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*防御力`)
	reT11303Duration = regexp.MustCompile(`持续\s*([0-9]+)\s*回合`)
)

// t11303StackEffectSpec 该技能该级的三条原值（阈值 / 回合 / 贯穿%）。
type t11303StackEffectSpec struct {
	Th3, Th6              int32
	CritRounds, PierceRds int32
	PiercePct             float64
}

// t11303SpecFor 逐技能逐级读原文；任一要素缺失 ⇒ ok=false（fail-open，不近填）。
func t11303SpecFor(ovID, level int32) (t11303StackEffectSpec, bool) {
	var out t11303StackEffectSpec
	if ovID < 15011303 || ovID > 15011314 || level <= 0 {
		return out, false
	}
	raw, ok := skilltext.DescFor(ovID, level) // 精确等级，不近填
	if !ok {
		return out, false
	}
	text := skilltext.StripMarkup(raw)
	ths := reT11303StackTh.FindAllStringSubmatch(text, -1)
	durs := reT11303Duration.FindAllStringSubmatch(text, -1)
	pm := reT11303Pierce.FindStringSubmatch(text)
	if len(ths) < 2 || len(durs) < 2 || len(pm) < 2 {
		return out, false
	}
	a, err1 := strconv.Atoi(ths[0][1])
	b, err2 := strconv.Atoi(ths[1][1])
	c, err3 := strconv.Atoi(durs[0][1])
	d, err4 := strconv.Atoi(durs[1][1])
	p, err5 := strconv.ParseFloat(pm[1], 64)
	if err1 != nil || err2 != nil || err3 != nil || err4 != nil || err5 != nil ||
		a <= 0 || b <= 0 || c <= 0 || d <= 0 || p <= 0 {
		return out, false
	}
	out.Th3, out.Th6 = int32(a), int32(b)
	out.CritRounds, out.PierceRds = int32(c), int32(d)
	out.PiercePct = p
	return out, true
}

// t11303StackOwner 该角色的 11303 族攻击技能（用于取贯穿%）。
func t11303StackOwner(f *CombatFighter) (int32, int32, bool) {
	if f == nil {
		return 0, 0, false
	}
	for _, sk := range f.Skills {
		if sk == nil || sk.IsPassive || sk.OverviewID < 15011303 || sk.OverviewID > 15011314 {
			continue
		}
		if _, ok := t11303SpecFor(sk.OverviewID, sk.SkillLevel); ok {
			return sk.OverviewID, sk.SkillLevel, true
		}
	}
	return 0, 0, false
}

// t11314OwnsActivePierceModule uses the same owner selection as the native
// module consumer; other owners and actors without the module keep legacy paths.
func t11314OwnsActivePierceModule(actor *CombatFighter) bool {
	if actor == nil || !actor.HasBuff(t11303PierceModuleState) {
		return false
	}
	owner, _, ok := t11303StackOwner(actor)
	return ok && owner == 15011314
}

// t11303OwnsCritDmgItem 报告 15011303 族（15011303/11..14）是否由本文件接管
// Desc2 的 50999004（〈暴击伤害上升〉，需 ≥3 层）与 50999509（〈贯穿模块〉，需 ≥6 层）。
// 通用 active_buffs 落子必须跳过这两条，避免未达层数门槛时提前挂上，或在达标时双挂。
func t11303OwnsCritDmgItem(ovID, itemShowID int32) bool {
	if itemShowID != 50999004 && itemShowID != 50999509 {
		return false
	}
	return ovID == 15011303 || (ovID >= 15011311 && ovID <= 15011314)
}

// t11303ApplyBeforeAttackLocked 攻击前：层数 ≥Th3 ⇒ 自身〈暴击伤害上升〉CritRounds 回合。
func (e *CombatEngine) t11303ApplyBeforeAttackLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || sk.IsPassive {
		return
	}
	spec, ok := t11303SpecFor(sk.OverviewID, sk.SkillLevel)
	if !ok || actor.T11302Stacks < spec.Th3 {
		return
	}
	buff := BuffSpecFromConfig(t11303CritDmgUpStateID, spec.CritRounds)
	if sk.OverviewID == 15011314 {
		buff.SourceSide, buff.SourcePos = actor.Side, actor.Position
	}
	e.applyBuffLocked(actor.Side, actor.Position, buff)
}

// t11303ApplyPierceModule 攻击后：层数 ≥Th6 ⇒ 自身〈贯穿模块〉PierceRds 回合。
func (e *CombatEngine) t11303ApplyPierceModule(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || sk.IsPassive {
		return
	}
	spec, ok := t11303SpecFor(sk.OverviewID, sk.SkillLevel)
	if !ok || actor.T11302Stacks < spec.Th6 {
		return
	}
	buff := BuffSpecFromConfig(t11303PierceModuleState, spec.PierceRds)
	if sk.OverviewID == 15011314 {
		buff.SourceSide, buff.SourcePos = actor.Side, actor.Position
	}
	e.applyBuffLocked(actor.Side, actor.Position, buff)
}

// t11303PiercePctFor 持有〈贯穿模块〉(50113311 / Itemshow 50999509) 时的固定无视防御百分比：
// HERO-P1-12: 原文 Itemshow_description_50999509 恒为「所有攻击无视目标20%的防御」（不随 EW 改 30%，
// EW 的 30% 属于 6 层 S3 自身贯穿段，由 t126PiercedDefForTargetLocked 独立结算）。
func t11303PiercePctFor(actor *CombatFighter) float64 {
	if actor == nil || !actor.HasBuff(t11303PierceModuleState) {
		return 0
	}
	return 20
}

// ---- 玛奇 S1（15011301）被动叠层条件：≥3层〈不可恢复〉概率 +25%，≥6层无视状态抗性 ----
// 原文（I18nData_Xls 15011301 L1..L6）：
// 「自身被动叠加次数大于等于 3 次时，〈不可恢复〉的发生概率提升 25% ；
//
//	自身被动叠加次数大于等于 6 次时，〈不可恢复〉将无视状态抗性。」
const t11301BanHealShowID int32 = 50999606

var (
	reT11301ProbBonus    = regexp.MustCompile(`被动叠加次数大于等于\s*([0-9]+)\s*次时[^。；]*〈不可恢复〉的发生概率提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reT11301IgnoreResist = regexp.MustCompile(`被动叠加次数大于等于\s*([0-9]+)\s*次时[^。；]*〈不可恢复〉将无视状态抗性`)
)

type t11301StackSpec struct {
	ProbTh      int32
	ProbBonus   int32
	IgnoreResTh int32
}

func t11301SpecFor(ovID, level int32) (t11301StackSpec, bool) {
	var out t11301StackSpec
	if ovID != 15011301 || level <= 0 {
		return out, false
	}
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok {
		return out, false
	}
	text := skilltext.StripMarkup(raw)
	pm := reT11301ProbBonus.FindStringSubmatch(text)
	im := reT11301IgnoreResist.FindStringSubmatch(text)
	if len(pm) < 3 || len(im) < 2 {
		return out, false
	}
	pth, err1 := strconv.Atoi(pm[1])
	pbn, err2 := strconv.ParseFloat(pm[2], 64)
	ith, err3 := strconv.Atoi(im[1])
	if err1 != nil || err2 != nil || err3 != nil || pth <= 0 || pbn <= 0 || ith <= 0 {
		return out, false
	}
	out.ProbTh = int32(pth)
	out.ProbBonus = int32(pbn + 0.5)
	out.IgnoreResTh = int32(ith)
	return out, true
}

// t11301StackBonus 计算玛奇 S1 对〈不可恢复〉的叠层概率加成与无视状态抗性标志。
func t11301StackBonus(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) (probBonus int32, ignoreResist bool) {
	if actor == nil || sk == nil || sk.IsPassive || sk.OverviewID != 15011301 || sp.ItemShowID != t11301BanHealShowID {
		return 0, false
	}
	spec, ok := t11301SpecFor(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0, false
	}
	if actor.T11302Stacks >= spec.ProbTh {
		probBonus = spec.ProbBonus
	}
	if actor.T11302Stacks >= spec.IgnoreResTh {
		ignoreResist = true
	}
	return probBonus, ignoreResist
}
