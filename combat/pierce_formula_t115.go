package combat

// t115：原文「贯穿」防御穿透与「目标每损失生命值，伤害提高」的只读消费层。
//
// 立项依据（t108 active audit §6 tier1 pierce_no_generic_parser 255 行 / 46 技能；
// docs/analysis/complete_skill_repair_v2/i18n_parallel_audit/active/）：
//   - 全仓贯穿百分比此前只存在于**模块/套装域**：engine_skill.go 的 1002 模块
//     （exclusiveWeaponPiercedDef 20%）、1218 套装（t61PiercedDef 18%）、
//     20001 子域 50999509（buffDefPierceLocked 20%），三者都是固定值；
//   - skilltext/stat_scale.go:28 明确把「贯穿 目标 N% 防御力」排除在基量解析之外，
//     因此**没有任何逐技能**的贯穿消费者。
//
// 本文件只做三件事，全部以原文为唯一数值来源：
//   1. 从 lvNDesc 原文解析贯穿比例（含「目标每 X 防御力，使贯穿效果的数值提升 Y%，
//      最多贯穿目标 Z% 防御力」的递增上限形态）；
//   2. 把比例作用到**段初 EffectiveDef**（与 1002/1218/50999509 完全同口径：只缩
//      防御项，不碰攻击力/倍率/暴击/减伤；见 engine_skill.go:512-519 既有链）；
//   3. 解析「目标每损失 N% 生命值，伤害提高 M%」并按目标当前生命比例给出乘区
//      （15006603 特种形态 / 15006606 原文逐字）。
//
// 纪律（与 B12/B14 同）：
//   - 判不出来就返回零值，绝不代填、绝不用槽位默认或邻近等级近似；
//   - 不猜叠加：多源贯穿（模块+套装+子域+本层）按既有链**逐次缩防**（t61/t62/t17
//     既有约定），该叠加方式原文未写，属工程约定，已在报告 §未证清单列明；
//   - 只认「贯穿 目标/敌人 … % 防御」这一明确句式；「贯穿所有敌人」「以骑枪贯穿敌人」
//     一类是**演出动词**（穿透战场），不是防御穿透，必须排除（t115 报告 §2 已分类）；
//   - 「贯穿伤害」（不计算防御/不被视为技能伤害/不受伤害减轻）是**另一族语义**，
//     本文件不实现（护盾交互无原文，见报告 §未证）。

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"server/config"
	"server/skilltext"
)

// t115PierceSpec 是一条原文给出的贯穿规格。零值 = 该技能原文没有贯穿条款。
type t115PierceSpec struct {
	// BasePct：原文「贯穿 目标 N% 防御（力）」的 N。
	BasePct float64
	// StepDef / StepPct / CapPct：递增形态「目标每 StepDef 防御力，使贯穿效果的
	// 数值提升 StepPct（个百分点），最多贯穿目标 CapPct% 防御力」。三者同时非零才生效。
	StepDef float64
	StepPct float64
	CapPct  float64
	// TargetElement：若贯穿条款限定目标核心属性（如 15014001「对电磁目标：贯穿目标 20% 防御力」），
	// 记录目标属性枚举（1=热熔 2=苍晶 3=电磁）；0 表示无目标属性限制。
	TargetElement int32
}

// t115PierceRe 只认「贯穿 目标/敌人 N% 防御[力]」：中间允许空白与颜色标签被剥掉后
// 留下的空格（原文形如「<color>贯穿</color>目标<color>40%</color>防御力」）。
var t115PierceRe = regexp.MustCompile(`贯穿\s*(?:目标|敌人)?\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*(?:的\s*)?防御`)

// t115PierceStepRe 匹配递增形态的整句；必须同时拿到「每 X 防御力」与「提升 Y%」。
var t115PierceStepRe = regexp.MustCompile(`目标每\s*([0-9]+(?:\.[0-9]+)?)\s*防御力?\s*[，,]?\s*使\s*贯穿\s*效果的数值提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// t115PierceCapRe 匹配上限子句「最多 贯穿 目标 Z% 防御力」。
var t115PierceCapRe = regexp.MustCompile(`最多\s*贯穿\s*(?:目标|敌人)?\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*(?:的\s*)?防御`)

// t115PerLossRe 匹配「目标每损失 N% 生命值，伤害提高 M%」（15006603 特种形态逐字）。
var t115PerLossRe = regexp.MustCompile(`目标每损失\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*生命值\s*[，,]?\s*伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// t115ParsePierceDesc 从一条技能原文里解析贯穿规格。同一句里出现多个「贯穿 目标 N%
// 防御」时（例如 15000417「由 50% 提升至 70%」的被动改写句）**不做选择**，
// 直接放弃 —— 那两个数分别属于「被改写前/后」，谁生效取决于持有者是否拥有该被动，
// 原文没有给出可判条件，属未证缺口（报告 §未证 第 2 条），不在此代填。
var t115PierceFullRe = regexp.MustCompile(`贯穿\s*(?:目标|敌人)?\s*全部\s*(?:的\s*)?防御`)
var t115AdditionalDmgPierceRe = regexp.MustCompile(`追加伤害\s*贯穿\s*(?:目标|敌人)?\s*(?:[0-9]+(?:\.[0-9]+)?\s*%|全部)\s*(?:的\s*)?防御力?`)

func t115ParsePierceDesc(desc string) t115PierceSpec {
	return t115ParsePierceDescEx(desc, false)
}

func t115ParsePierceDescEx(desc string, allowRuntimeGatedCond bool) t115PierceSpec {
	if desc == "" {
		return t115PierceSpec{}
	}
	s := stripSkillTextTags(desc)
	s = t115AdditionalDmgPierceRe.ReplaceAllString(s, "")
	// Strip trailing quoted sub-skill / followup definitions when an active cast clause
	// precedes them (e.g., 15000211..14 main 40%+step piercing before on-kill AoE followup).
	primarySeg := s
	for _, marker := range []string{"；使用「", "。使用「", "；若", "。第九次"} {
		if i := strings.Index(primarySeg, marker); i > 0 {
			primarySeg = primarySeg[:i]
		}
	}
	if strings.Contains(s, "提升至") {
		primarySeg = s // keep multi-value passive upgrade descriptions fail-closed
	}
	if t115PierceFullRe.MatchString(primarySeg) &&
		!strings.Contains(primarySeg, "若") && !strings.Contains(primarySeg, "如果") && !strings.Contains(primarySeg, "第九次") {
		return t115PierceSpec{BasePct: 100}
	}
	bases := t115PierceRe.FindAllStringSubmatch(s, -1)
	if len(bases) > 2 && primarySeg != s {
		bases = t115PierceRe.FindAllStringSubmatch(primarySeg, -1)
		s = primarySeg
	}
	// 两条命中是允许的一种形态：基础值 + 「最多 贯穿 目标 Z% 防御力」的上限子句
	// （15000203 逐字如此）。除此之外的多个贯穿值（如 15000417「由 50% 提升至 70%」）
	// 属于被动改写前后两值、原文未给判定条件 ⇒ 整条拒用。
	if len(bases) == 2 && t115PierceCapRe.MatchString(s) {
		bases = bases[:1]
	}
	if len(bases) != 1 {
		return t115PierceSpec{}
	}
	// Fail-closed when the sentence containing the pierce clause is gated by a
	// conditional prefix ("若"/"如果"/"能量达到"/"处于…时"/"大于等于…时") or embedded
	// sub-skill definition ("「…」：").
	if t115PierceSentenceHasLeadingConditionEx(s, bases[0][0], allowRuntimeGatedCond) {
		return t115PierceSpec{}
	}
	base, err := strconv.ParseFloat(bases[0][1], 64)
	if err != nil || base <= 0 || base > 100 {
		return t115PierceSpec{}
	}
	spec := t115PierceSpec{BasePct: base, TargetElement: t115TargetElementForClause(s, bases[0][0])}
	if m := t115PierceStepRe.FindStringSubmatch(s); m != nil {
		stepDef, e1 := strconv.ParseFloat(m[1], 64)
		stepPct, e2 := strconv.ParseFloat(m[2], 64)
		if e1 == nil && e2 == nil && stepDef > 0 && stepPct > 0 {
			capPct := 100.0 // 原文不写上界时，贯穿不可能超过 100% 防御（语义上限，非数值代填）
			if cm := t115PierceCapRe.FindStringSubmatch(s); cm != nil {
				if v, e3 := strconv.ParseFloat(cm[1], 64); e3 == nil && v > 0 && v <= 100 {
					capPct = v
				}
			}
			spec.StepDef, spec.StepPct, spec.CapPct = stepDef, stepPct, capPct
		}
	}
	return spec
}

// t115PierceSentenceHasLeadingCondition reports whether the sentence containing
// pierceMatch has a conditional gate ("若"/"如果"/"能量达到"/"处于…时"/"大于等于…时")
// or belongs to an embedded sub-skill definition ("「…」：") preceding the pierce
// clause within that same sentence (B-P0-06: 15009701 / 15011303/11..14 / 15904103).
func t115PierceSentenceHasLeadingCondition(text, pierceMatch string) bool {
	return t115PierceSentenceHasLeadingConditionEx(text, pierceMatch, false)
}

func t115PierceSentenceHasLeadingConditionEx(text, pierceMatch string, allowRuntimeGatedCond bool) bool {
	if text == "" || pierceMatch == "" {
		return false
	}
	idx := strings.Index(text, pierceMatch)
	if idx < 0 {
		return false
	}
	start := 0
	for i := idx; i > 0; {
		r, sz := utf8.DecodeLastRuneInString(text[:i])
		if r == '。' || r == '；' || r == '\n' {
			start = i
			break
		}
		i -= sz
	}
	prefix := text[start:idx]
	if strings.Contains(prefix, "若") || strings.Contains(prefix, "如果") || strings.Contains(prefix, "能量达到") {
		return true
	}
	compact := strings.ReplaceAll(prefix, " ", "")
	if strings.Contains(compact, "」：") || strings.Contains(compact, "」:") {
		return true
	}
	if !allowRuntimeGatedCond && strings.Contains(prefix, "时") && (strings.Contains(prefix, "处于") || strings.Contains(prefix, "大于等于")) {
		return true
	}
	return false
}

// t115PiercePct 给出对某个具体防御值实际生效的贯穿百分比。
//   - 无递增形态：直接返回 BasePct；
//   - 有递增形态：BasePct + floor(防御/StepDef)×StepPct，上限 CapPct。
//     原文「目标每 300 防御力，使贯穿效果的数值提升 10%」是**台阶式**（每满 300 加一次），
//     不是线性比例，故用整数台阶。
func t115PiercePct(spec t115PierceSpec, targetDef int32) float64 {
	if spec.BasePct <= 0 {
		return 0
	}
	pct := spec.BasePct
	if spec.StepDef > 0 && spec.StepPct > 0 && targetDef > 0 {
		steps := float64(targetDef) / spec.StepDef
		pct += float64(int64(steps)) * spec.StepPct
		if spec.CapPct > 0 && pct > spec.CapPct {
			pct = spec.CapPct
		}
	}
	if pct > 100 {
		pct = 100
	}
	return pct
}

// t115ApplyPierce 把贯穿百分比作用到段初 EffectiveDef：只缩防御项。
func t115ApplyPierce(eDef int32, pct float64) int32 {
	if eDef <= 0 || pct <= 0 {
		return eDef
	}
	if pct > 100 {
		pct = 100
	}
	out := int32(float64(eDef) * (1 - pct/100))
	if out < 0 {
		out = 0
	}
	return out
}

// t115FormClause 处理「一条原文写两套形态」的技能（15006603 / 15006606 攻城蜘蛛）。
//
// 原文（I18n Skilloverview_lvNDesc_15006603，逐字）：第一行「攻城形态下，…贯穿 50% 防御。」，
// 第二行「特种形态下，…目标每损失 1% 生命值，伤害提高 0.5%，击杀目标时获得〈追加回合〉。」
// **两个技能 id 的 lvNDesc 完全相同**（15006606 逐字等于 15006603），因此形态不能从文案区分，
// 只能从配表形态链区分：
//   - SkilloverviewData 15006603 note=攻城蜘蛛_atk3，evolSkill=[15006606]；
//   - SkilloverviewData 15006606 note=攻城蜘蛛_车下_atk3（车下=特种形态），evolSkill=[15006603]。
//
// 即 15006603 = 攻城形态本体，15006606 = 它的形态技能（特种）。
//
// 纪律：形态无法判定时返回空串 ⇒ 上层一律不生效（fail-closed），绝不把两套形态的条款
// 叠加到同一次施放（否则攻城形态会白吃特种形态的「每损失 1% 增伤 0.5%」）。
func t115FormClause(desc string, overviewID int32) string {
	if !strings.Contains(desc, "攻城形态下") || !strings.Contains(desc, "特种形态下") {
		return desc
	}
	lines := strings.Split(desc, "\n")
	var siege, special string
	for _, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		switch {
		case strings.HasPrefix(trimmed, "攻城形态下"):
			siege = trimmed
		case strings.HasPrefix(trimmed, "特种形态下"):
			special = trimmed
		}
	}
	switch overviewID {
	case 15006603: // 攻城形态本体（note=攻城蜘蛛_atk3）
		return siege
	case 15006606: // 形态技能（note=攻城蜘蛛_车下_atk3，特种形态）
		return special
	}
	return ""
}

// t115DescForSkill 取「本次施放实际适用」的原文子句：普通技能 = 整条 lvNDesc，
// 双形态技能 = 按形态链选中的那一行。
func t115DescForSkill(ov *config.SkillOverviewConfig, level, overviewID int32) string {
	if level <= 0 {
		level = 1
	}
	// 数值必须取**原文**：配表 JSON 的 lvNDesc 会被 MaskNumbers 处理成「＿%」
	// （config/skill.go:393 注释即此事实），直接用它解析不出贯穿百分比。
	// skilltext.DescFor 读的是 I18n 原文（与 stat_scale.go:141 / main_target.go:119 同源）。
	if raw, ok := skilltext.DescFor(overviewID, level); ok && raw != "" {
		return t115FormClause(raw, overviewID)
	}
	if ov == nil {
		return ""
	}
	return t115FormClause(ov.ActiveDescFor(level), overviewID)
}

// t115TargetElementForClause 解析贯穿子句前的目标属性限定（「对电磁目标：」等）。
// 枚举口径同全仓：1=热熔、2=苍晶、3=电磁；无属性限定返回 0。
func t115TargetElementForClause(s, clauseMatch string) int32 {
	idx := strings.Index(s, clauseMatch)
	if idx < 0 {
		return 0
	}
	segStart := 0
	for i := idx - 1; i >= 0; i-- {
		if s[i] == '\n' {
			segStart = i + 1
			break
		}
	}
	if j := strings.LastIndex(s[:idx], "。"); j >= 0 && j+len("。") > segStart {
		segStart = j + len("。")
	}
	if j := strings.LastIndex(s[:idx], "；"); j >= 0 && j+len("；") > segStart {
		segStart = j + len("；")
	}
	seg := strings.TrimSpace(s[segStart : idx+len(clauseMatch)])
	switch {
	case strings.Contains(seg, "对热熔目标"):
		return 1
	case strings.Contains(seg, "对苍晶目标"):
		return 2
	case strings.Contains(seg, "对电磁目标"):
		return 3
	default:
		return 0
	}
}

// t115SkillPierceSpec 取某技能某级的无条件原文贯穿规格（带目标属性限定者无 target 时返回零值）。
func t115SkillPierceSpec(sk *CombatSkill) t115PierceSpec {
	spec := t115RawSkillPierceSpec(sk)
	if spec.TargetElement != 0 {
		return t115PierceSpec{}
	}
	return spec
}

// t115SkillPierceSpecForTarget 取某技能某级针对具体目标的原文贯穿规格（校验 TargetElement）。
func t115SkillPierceSpecForTarget(sk *CombatSkill, target *CombatFighter) t115PierceSpec {
	spec := t115RawSkillPierceSpec(sk)
	if spec.TargetElement != 0 && (target == nil || target.Element != spec.TargetElement) {
		return t115PierceSpec{}
	}
	return spec
}

type t115PerLossSpec struct {
	stepPct float64
	upPct   float64
	ok      bool
}

var (
	t115PierceSpecCache  sync.Map // combatSkillTextParseKey -> t115PierceSpec
	t115PerLossSpecCache sync.Map // combatSkillTextParseKey -> t115PerLossSpec
)

func t115RawSkillPierceSpec(sk *CombatSkill) t115PierceSpec {
	if sk == nil {
		return t115PierceSpec{}
	}
	key, ok := combatSkillRawKey(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return t115PierceSpec{}
	}
	if v, hit := t115PierceSpecCache.Load(key); hit {
		return v.(t115PierceSpec)
	}
	// t126PiercedDefForTargetLocked explicitly runtime-gates 15009701 (stealth via h2YuiS1PierceGated)
	// and 15011303/15011311..14 (T11302Stacks >= 6 && !moduleConsumed); those families still read
	// their raw pierce % here while every unguarded "处于…时"/"大于等于…时" skill fails closed.
	runtimeGatedCond := sk.OverviewID == 15009701 || sk.OverviewID == 15011303 ||
		(sk.OverviewID >= 15011311 && sk.OverviewID <= 15011314)
	spec := t115ParsePierceDescEx(t115DescForSkill(key.ov, key.level, sk.OverviewID), runtimeGatedCond)
	t115PierceSpecCache.Store(key, spec)
	return spec
}

// t115PerLossMultiplier 按「目标每损失 N% 生命值，伤害提高 M%」给出乘区。
// 15006603 特种形态 / 15006606 原文：每损失 1% 生命值，伤害提高 0.5%。
// 目标满血时乘区 = 1；损失 100% 时 = 1 + M×(100/N)/100。
func t115PerLossSpecFromDesc(desc string) t115PerLossSpec {
	if desc == "" {
		return t115PerLossSpec{}
	}
	m := t115PerLossRe.FindStringSubmatch(stripSkillTextTags(desc))
	if m == nil {
		return t115PerLossSpec{}
	}
	stepPct, e1 := strconv.ParseFloat(m[1], 64)
	upPct, e2 := strconv.ParseFloat(m[2], 64)
	if e1 != nil || e2 != nil || stepPct <= 0 || upPct <= 0 {
		return t115PerLossSpec{}
	}
	return t115PerLossSpec{stepPct: stepPct, upPct: upPct, ok: true}
}

func t115PerLossMultiplierFromSpec(spec t115PerLossSpec, target *CombatFighter) float64 {
	if !spec.ok || target == nil || target.MaxHP <= 0 {
		return 1
	}
	missingPct := float64(int64(target.MaxHP)-int64(target.HP)) / float64(target.MaxHP) * 100
	if missingPct <= 0 {
		return 1
	}
	if missingPct > 100 {
		missingPct = 100
	}
	return 1 + spec.upPct*(missingPct/spec.stepPct)/100
}

func t115PerLossMultiplier(desc string, target *CombatFighter) float64 {
	if target == nil || desc == "" || target.MaxHP <= 0 {
		return 1
	}
	return t115PerLossMultiplierFromSpec(t115PerLossSpecFromDesc(desc), target)
}

// t115PerLossForSkill 是 engine_skill.go 减伤乘区链的入口：只有当前技能的原文
// 确实写了「目标每损失…生命值，伤害提高…」才返回非 1 乘区。
func t115PerLossForSkill(sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || target == nil || sk.IsPassive || target.MaxHP <= 0 {
		return 1
	}
	key, ok := combatSkillRawKey(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 1
	}
	if v, hit := t115PerLossSpecCache.Load(key); hit {
		return t115PerLossMultiplierFromSpec(v.(t115PerLossSpec), target)
	}
	spec := t115PerLossSpecFromDesc(t115DescForSkill(key.ov, key.level, sk.OverviewID))
	t115PerLossSpecCache.Store(key, spec)
	return t115PerLossMultiplierFromSpec(spec, target)
}
