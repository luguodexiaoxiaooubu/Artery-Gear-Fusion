package combat

import (
	"log"
	"regexp"

	"server/skilltext"
)

// 第二批组04（B02-G04）：10000026 恶魔戈雅 / 10000027 星之魔法少女艾莉卡 /
// 10000028 苍鹭古蕾 / 10000030 短角蜥戴恩 / 10000032 磁暴兔安迪 的**本组缺口消费**。
//
// 本文件只补既有通用消费者覆盖不到、且原始文案明确的子句，逐条注明取自哪个通道：
//
//	A. 15002804「…持续 2 回合；同时击退目标行动条 30%」——击退**完全没生效**。
//	   根因：通用 t113（skilltext/gauge_cooldown_t113.go）的击退正则要求「击退<作用域>N% 行动条」，
//	   且 F1 前向辖域规则把前一句「有 80% 的概率…」的条件传染到本句 ⇒ 整条不接管；
//	   15003601 同措辞（15%+隐匿 25%）已由 hero_batch01 专项实现，本文件显式让位。
//	   本文件按**本次实际伤害目标**击退原文百分比（JSON 与 I18n 两份原文同值 30%，逐级恒定）。
//
//	B. 15003203 / 15003204「获得 3 回合防护罩状态」+「3 回合状态抵抗上升状态」——
//	   引擎按 JSON 展示串（ActiveDescForExactParse 优先 lvNDesc）解析不出「N 回合防护罩」这种措辞，
//	   状态落到默认 d=1（实测 3203 L1 盾 d=1、3204 L6 盾/状态抵抗上升 d=1）。
//	   本文件按 itemshow（50999701 防护罩 / 50999011 状态抵抗上升）逐级写回原文回合数。
//	   数值通道：盾的回合数只在 JSON lvNDesc（「获得3回合防护罩状态」）里，
//	   I18n 原文只写「获得自身最大生命值 25.8% 的〈防护罩〉状态」；
//	   状态抵抗上升两份都写 3 回合（I18n「3 回合的〈状态抵抗上升〉」）。
//
//	C. 15003003 / 15003004「若目标生命值低于最大生命值的 X%，则「炎锯惊魂」的伤害提高（至）4 倍」——
//	   **全树零消费者**（grep「伤害提高至/伤害提高 N」无任何 damage 乘区实现）。
//	   本文件按逐级原文取阈值与倍数，作为逐目标独立乘区（与 t226 同位置：只乘本段伤害，
//	   不动 TotalRate/skillMul，避免与文案倍率通道双乘）；判据时点=本次伤害结算前的目标 HP。
//
//	D. 15002701「有 25% 的概率解除目标 1 个增益状态」——t229 明确记为 U1 未实现，
//	   通用 ParseDispelSpecFromDesc 只认「解除强化/个强化状态」等措辞，本句是「增益状态」⇒ 恒 miss。
//	   本文件按逐级原文取概率与个数，对本次实际伤害目标各自掷骰后走 ExecuteDispelLocked（TargetType=1）。
//
// 【边界纪律】
//   - 只作用于 b02L04OwnedSkills 白名单（本组五位全部可达技能，含觉醒替换版），其它技能零波及；
//   - 超等级/非法等级（无精确等级原文）⇒ 对应子句 fail-closed 不生效，绝不左右借用别的等级数字；
//   - 数值全部逐级从 t144ExactTexts（JSON 未掩码原文 + I18n 原文）解析，不写家族常量；
//   - 每条都显式让位/去重：通用门已生效的（t113 EnemyKnockFor、control_dispel）不重复结算。
var b02L04OwnedSkills = map[int32]bool{
	// 10000026 恶魔戈雅
	15002601: true, 15002602: true, 15002603: true, 15002604: true,
	// 10000027 星之魔法少女艾莉卡
	15002701: true, 15002702: true, 15002703: true, 15002704: true,
	// 10000028 苍鹭古蕾（觉醒 15002804 替换 S2）
	15002801: true, 15002802: true, 15002803: true, 15002804: true,
	// 10000030 短角蜥戴恩
	15003001: true, 15003002: true, 15003003: true, 15003004: true,
	// 10000032 磁暴兔安迪
	15003201: true, 15003202: true, 15003203: true, 15003204: true,
}

// 本组涉及的 itemshow 行（SkilloverviewDesc2 原值，不是状态号）：
const (
	b02L04ShieldItem int32 = 50999701 // 〈防护罩〉
	b02L04ResUpItem  int32 = 50999011 // 〈状态抵抗上升〉
	b02L04TauntItem  int32 = 50999607 // 〈挑衅〉
)

var (
	// 「同时击退目标行动条 30%」（JSON/I18n 同措辞；作用域词只有「目标」）
	reB02L04KnockTarget = regexp.MustCompile("同时击退目标行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// 「获得 3 回合防护罩状态」（JSON 通道）
	reB02L04ShieldTurns = regexp.MustCompile("获得\\s*(\\d+)\\s*回合\\s*防护罩")
	// 「3 回合状态抵抗上升状态」/「3 回合的〈状态抵抗上升〉」（JSON 与 I18n）
	reB02L04ResUpTurns = regexp.MustCompile("(\\d+)\\s*回合\\s*(?:的\\s*)?[〈「]?\\s*状态抵抗上升")
	// 「挑衅…持续 N 回合」（I18n 原文优先）
	reB02L04TauntTurns = regexp.MustCompile("挑衅[^。]*?持续\\s*(\\d+)\\s*回合")
	// 「若目标生命值低于最大生命值的 X%，则「炎锯惊魂」的伤害提高（至）N 倍」
	reB02L04LowHPDmg = regexp.MustCompile("若目标生命值低于最大生命值的\\s*(\\d+)\\s*%\\s*[，,]?\\s*则[^。]*?伤害提高(?:至)?\\s*(\\d+)\\s*倍")
	// 「有 25% 的概率解除目标 1 个增益状态」
	reB02L04EricaDispel = regexp.MustCompile("有\\s*(\\d+)\\s*%\\s*的概率解除目标\\s*(\\d+)\\s*个增益状态")
)

// b02L04TextGroups 在候选原文（JSON 未掩码 + I18n 原文）里找第一个命中，返回捕获组。
// 超等级/非法等级时 t144ExactTexts 返回空 ⇒ ok=false（fail-closed，不就近借用）。
func b02L04TextGroups(overviewID, level int32, re *regexp.Regexp) ([]string, bool) {
	if !b02L04OwnedSkills[overviewID] || level <= 0 {
		return nil, false
	}
	return t12Match(overviewID, level, re)
}

// ---------------------------------------------------------------------------
// B. 防护罩 / 状态抵抗上升 的原文持续回合
// ---------------------------------------------------------------------------

// b02L04ApplyShieldDurations 在 ActiveBuffSpecsForSkill 尾部（heroBatch06ApplyCountSemantics 之后、
// 整条链最末）按原文写回〈防护罩〉〈状态抵抗上升〉的持续回合。
//
// 为什么放最末：其它门（t338/t278/batch8/t21 组06）都只处理各自名单，本组三个技能不在其中；
// 放在链尾可以保证「原文回合数」是最后写下的值，不会在上游被默认值 1 覆盖。
// 只写 Duration，Probability/StateID/IsDebuff/HasMods 一概不动。
func b02L04ApplyShieldDurations(overviewID, level int32, out []ActiveBuffSpec) []ActiveBuffSpec {
	if len(out) == 0 || !b02L04OwnedSkills[overviewID] {
		return out
	}
	for i := range out {
		var (
			re   *regexp.Regexp
			turn int32
			ok   bool
		)
		switch out[i].ItemShowID {
		case b02L04ShieldItem:
			re = reB02L04ShieldTurns
		case b02L04ResUpItem:
			re = reB02L04ResUpTurns
		case b02L04TauntItem:
			if overviewID != 15003201 {
				continue
			}
			re = reB02L04TauntTurns
		default:
			continue
		}
		if out[i].ItemShowID == b02L04TauntItem {
			if raw, okd := skilltext.DescFor(overviewID, level); okd && raw != "" {
				if m := re.FindStringSubmatch(stripSkillTextTags(raw)); len(m) >= 2 {
					turn, ok = parseT12IntOK(m[1])
				}
			}
		}
		if !ok {
			if m, okm := b02L04TextGroups(overviewID, level, re); okm {
				turn, ok = parseT12IntOK(m[1])
			}
		}
		minTurn := int32(2)
		if out[i].ItemShowID == b02L04TauntItem {
			minTurn = 1
		}
		if !ok || turn < minTurn || turn > 10 {
			// 原文没给回合数 / 越界 ⇒ 保持解析器原值（不猜）。
			continue
		}
		out[i].Duration = turn
	}
	return out
}

// parseT12IntOK 是 parseT12Int 的「带回 ok」包装：正整数才算取到。
func parseT12IntOK(s string) (int32, bool) {
	v := parseT12Int(s, 0)
	if v <= 0 {
		return 0, false
	}
	return v, true
}

// ---------------------------------------------------------------------------
// A. 15002804「同时击退目标行动条 N%」
// ---------------------------------------------------------------------------

// b02L04TargetKnockLocked 对本次**实际伤害目标**逐个击退原文百分比。
//
// 让位规则（防双扣）：
//   - 通用 t113 已接管（skilltext.EnemyKnockFor ok）⇒ 让位；
//   - t216 具名刀反族已接管（t113FamilyOwnsKnock）⇒ 让位；
//   - 15003601 同措辞但含「隐匿额外击退 25%」的**整套**语义，由 hero_batch01 专项结算 ⇒ 让位；
//   - 本条只在常规行动收尾域被调用（与 t113/heroB04 同一域），额外行动不重复触发。
func (e *CombatEngine) b02L04TargetKnockLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.SkillLevel <= 0 {
		return
	}
	if !b02L04OwnedSkills[sk.OverviewID] {
		return
	}
	if sk.OverviewID != 15002804 {
		return
	}
	if _, _, ok := skilltext.EnemyKnockFor(sk.OverviewID, sk.SkillLevel); ok {
		return
	}
	if t113FamilyOwnsKnock(sk) {
		return
	}
	m, ok := b02L04TextGroups(sk.OverviewID, sk.SkillLevel, reB02L04KnockTarget)
	if !ok {
		log.Printf("[b02L04] %d lv=%d 击退系数未解析 ⇒ 不击退", sk.OverviewID, sk.SkillLevel)
		return
	}
	pct := parseT12Float(m[1])
	if pct <= 0 || pct > 100 {
		return
	}
	k := float32(pct) / 100.0
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		// addProceedingLocked 内自带 5109 束缚免疫、[0,1] 钳制与 t114 艾莉卡击退减弱。
		e.addProceedingLocked(t, -k)
	}
}

// ---------------------------------------------------------------------------
// C. 15003003 / 15003004「目标低血 ⇒ 伤害提高至 N 倍」
// ---------------------------------------------------------------------------

// b02L04LowHpDamageMultiplier 返回本次命中该目标的低血增伤倍数（默认 1.0）。
//
// 口径（实现选择，逐条披露）：
//   - 阈值与倍数**逐级**取原文（t144ExactTexts：JSON 未掩码原文优先、I18n 原文兜底）；
//   - 判据时点 = 本次伤害结算前该目标的 HP（原文「若目标生命值低于最大生命值的 X%」，
//     单体单段技能下与结算后无差；多段技能每段都按结算前 HP 判一次，不累积）；
//   - 「提高至 N 倍」= 总伤害 ×N（不是 ×(N+1)）：I18n 原文写「提高至」，
//     JSON 写「提高 N 倍」，取「至」的乘数语义，并把该二义性登记为未知；
//   - 只做独立乘区（与 t226 同位置），不改 TotalRate/skillMul/段表。
func b02L04LowHpDamageMultiplier(sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || target == nil || target.MaxHP <= 0 {
		return 1.0
	}
	if !b02L04OwnedSkills[sk.OverviewID] || sk.SkillLevel <= 0 {
		return 1.0
	}
	if sk.OverviewID != 15003003 && sk.OverviewID != 15003004 {
		return 1.0
	}
	m, ok := b02L04TextGroups(sk.OverviewID, sk.SkillLevel, reB02L04LowHPDmg)
	if !ok {
		return 1.0
	}
	thr := parseT12Float(m[1])
	mul := parseT12Float(m[2])
	if thr <= 0 || thr >= 100 || mul <= 1 || mul > 10 {
		return 1.0
	}
	if float64(target.HP)*100.0 >= thr*float64(target.MaxHP) {
		return 1.0
	}
	return mul
}

// ---------------------------------------------------------------------------
// D. 15002701「有 P% 的概率解除目标 K 个增益状态」
// ---------------------------------------------------------------------------

// b02L04EricaS1DispelLocked 对本次实际伤害目标各自掷骰驱散 P% / K 个增益。
//
// 与通用驱散链的关系：ParseDispelSpecFromDesc 对「解除目标 1 个增益状态」恒 miss
// （它只认「解除强化 / 个强化状态」等措辞，见 control_dispel.go:386-420），因此这里不会双驱散；
// 概率走 probabilityRoller（生产 rand，用例可固定），个数逐级取原文。
func (e *CombatEngine) b02L04EricaS1DispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.SkillLevel <= 0 {
		return
	}
	if sk.OverviewID != 15002701 {
		return
	}
	m, ok := b02L04TextGroups(sk.OverviewID, sk.SkillLevel, reB02L04EricaDispel)
	if !ok {
		return
	}
	prob, okp := parseT12IntOK(m[1])
	count, okc := parseT12IntOK(m[2])
	if !okp || !okc || prob > 100 || count <= 0 || count > 5 {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		if !e.rollActiveBuffProbabilityLocked(t, prob, "b02L04:15002701:dispel", uint16(t.Position)) {
			continue
		}
		if removed := e.ExecuteDispelLocked(t, 1, int(count)); len(removed) > 0 {
			log.Printf("[b02L04] 15002701 驱散 actor=%d target=%d p=%d count=%d removed=%d",
				actor.ID, t.ID, prob, count, len(removed))
		}
	}
}
