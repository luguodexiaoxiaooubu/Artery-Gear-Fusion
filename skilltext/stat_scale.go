package skilltext

// t61：A 类「按自身最大生命值 / 自身防御力 / 自身速度提高伤害」的**逐技能原文系数**。
//
// 为什么需要本文件（证据边界，详见
// docs/analysis/conditional_numeric_20261111/CONDITIONAL_NUMERIC_AUDIT.md §2.4、§4、§5.1）：
//   - 配表 SkilloverviewData_Xls 的 53 个字段全是 desc/等级/引用类，**没有任何生命/防御/
//     速度系数列**（tools/query_config.py --schema 实测）；客户端 Lua 里也没有这条公式。
//   - JSON 通道 lvNDesc 是**无数字版**（「造成伤害，根据自身最大生命值提高伤害」），
//     config.ResolveSkill 据此打 ScaleByMaxHP/ScaleByDef/ScaleBySpeed 三个标签
//     （server/config/skill.go:1218-1225）；这三条标签在战斗里**恒不生效**：
//     engine_skill.go 旧实现在 SpecialSkillScaleConfig.Enabled=false 时完全跳过，启用时
//     用的是 Proposal* 占位值（0.06/0.60/0.0015，无配表依据、无原文依据）。
//   - 真正的逐等级数字只在 I18n 原文通道里，形如：
//     15000101 L1「造成 95.4% 攻击力+4.2% 自身最大生命值伤害」→ atk 0.954 + maxhp 0.042；
//     15001201 L3「造成 55.4% 攻击力+83.1% 自身防御力的伤害」→ atk 0.554 + def 0.831；
//     15001701 L1「自身每 1 点速度，使伤害提高 0.075%」→ 每点 0.00075。
//
// 解析纪律（宁缺勿错）：
//   - 解析范围是**全文**（去富文本标签后按「换行/。」切句，再按「，/；」切小段）：文案
//     常把伤害写在第二句（例 15004603「进入「修罗模式」。对单体敌方目标造成
//     143.1% 攻击力+28.6% 自身最大生命值的伤害…」），只读首句会漏掉这类行；
//   - 速度项同样在全文范围取，但只认紧贴「每 N 点速度」的那一小句 + 紧随的一小句，
//     避免把同句里无关的附加效果（「攻击时若目标处于〈防护罩〉状态…额外 +35%」）当条件；
//   - 伤害项只认**「造成…伤害」那一段**（按「，」「；」切段后定位），并且整句不得含
//     目标最大生命值 / 目标已损失生命值 / 目标当前生命值（B 类混合项，另批处理）、
//     「最多/至多/上限」（封顶口径未定）——命中即整体不可用；
//   - 自身防御力必须写「自身（的）防御力」，避免把「贯穿 目标 50% 防御力」误当基量；
//   - 同一段里同一基准出现两个不同数值 ⇒ 多效果歧义 ⇒ 不可用（绝不取第一个充数）；
//   - 速度只认「每 N 点速度…X%」，且命中所在段无封顶/条件词；
//   - 取不到就返回 Applied=false（调用方 fail-open 保持现状），**绝不回落到 Proposal***。
//
// 与 config 的分工：config 只负责打标签（ScaleBy*），本文件只负责「该技能该等级原文给了
// 多少」，战斗侧把两者配对消费；因此本文件不 import config，也不改任何配表/数值。

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// StatScale 是一个（技能概述, 等级）在原文里显式写出的 A 类系数。
//
// 全部是**比例**（0.042 = 4.2%），不是百分数刻度：调用方直接乘基量。
// AtkPct 是同一句里的「N% 攻击力」主项；0 表示该句没有显式攻击力项。
type StatScale struct {
	AtkPct   float64 // 0.954 = 95.4% 攻击力
	MaxHPPct float64 // 0.042 = 4.2% 自身最大生命值
	DefPct   float64 // 0.831 = 83.1% 自身防御力
	SpeedPct float64 // 0.00075 = 每 1 点速度 +0.075% 伤害
	Applied  bool    // 至少取到一个基量系数（MaxHP/Def/Speed）且通过全部闸门
	Reason   string  // Applied=false 时说明原因（日志/报告用，不参与计算）

	// SelfHPMixedText = t115「原文严谨识别门」的结论：该行原文给出**完整且无歧义**的
	// 「A% 攻击力 + B% 自身最大生命值的伤害」公式（纯 ATK+MaxHP，无防御/速度项），
	// 且原文没有把这条公式改写成状态分支（半血 / 已损失生命值），也没有由召唤单位打出。
	//
	// 它只回答「原文够不够清楚」，**不**回答「今天是否激活」——激活名单在消费侧
	// （combat/stat_scale.go 的 t115 名单），因为「规则命中」与「本批放量」是两件事。
	SelfHPMixedText bool
	// SelfHPMixedWhy = 门未通过时的精确原因（仅当原文确有混合公式但被排除时填写）。
	SelfHPMixedWhy string
}

// fail-open 原因（写进 Reason，供一次性日志与审计核对）。
const (
	StatScaleNoText       = "no_text"
	StatScaleTargetHPTerm = "target_hp_basis" // B 类混合项（目标最大生命值/已损失/当前）
	StatScaleCapped       = "capped"          // 最多/至多/上限
	// StatScaleRelative：文案含**目标相对**口径（「自身速度每比目标高 1 点，额外提高 0.25%
	// 伤害」）。相对项是条件增量，只取绝对项等于把公式吃残（自身快于目标时系统性偏低），
	// 因此整行 fail-open，不做部分接管（t68 review M1：15009011-14 共 24 行）。
	StatScaleRelative      = "relative_basis"
	StatScaleConditional   = "conditional" // 若/时/后/当
	StatScaleAmbiguous     = "ambiguous"   // 同基准两个不同数值
	StatScaleNoBasis       = "no_basis"    // 只有攻击力项，没有 MaxHP/Def/Speed
	StatScalePctOutOfRange = "pct_out_of_range"

	// StatScaleDamageBranch（t115）：伤害公式被**状态分支**改写。实例 15006803
	// 「自身生命值低于一半时，伤害加成值由 15.9% 自身最大生命值变为 50.9% 自身已损失
	// 生命值」——生命项随自身血量档位换基准，只取任一支都是半条公式，故整行不给公式。
	StatScaleDamageBranch = "damage_branch"
	// StatScaleSummonDamage（t115）：伤害由召唤单位打出。实例 15006803/15006804
	// 「召唤白兔僚机一起攻击，对单体敌方目标造成…」——伤害基准是本体属性还是召唤物属性
	// 未证，取本体属性属于猜测，故整行不给公式。
	StatScaleSummonDamage = "summon_damage"
)

var (
	// statAtkPctRe 攻击力主项：只认「N% 攻击力」（数值紧贴「攻击力」）。
	statAtkPctRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
	// statMaxHPPctRe 自身最大生命值项。
	statMaxHPPctRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*自身最大生命值`)
	// statDefPctRe 自身防御力项：必须写「自身（的）防御力」，排除「贯穿 目标 50% 防御力」。
	statDefPctRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*自身的?防御力`)
	// statSpeedPctRe 速度项：「每 N 点速度，使伤害提高 X%」（数值可能在下一个逗号段；N 省略时按 1 处理）。
	statSpeedPctRe = regexp.MustCompile(`每\s*([0-9]+(?:\.[0-9]+)?)?\s*点速度[^。；]{0,20}?([0-9]+(?:\.[0-9]+)?)\s*%`)

	// statScaleCache key = ovID*100+level。
	statScaleCache sync.Map
)

// statScaleKey 与 t97 的缓存键同形（ovID*100+level）。
func statScaleKey(ovID, level int32) int64 {
	if level < 0 {
		level = 0
	}
	return int64(ovID)*100 + int64(level%100)
}

type statScaleCacheKey struct {
	tbl   *DescTable
	ovID  int32
	level int32
}

// StatScaleFor 返回该技能该等级在**未屏蔽原文**里显式写出的 A 类系数。
//
// 文本源与 t97 治疗/护盾解析器一致：DescTable.LookupNear（I18n 原文），不读 config 的
// 屏蔽版（MaskNumbers 会把数字换成「＿」，见 skilltext/desc.go:213-218）。
func StatScaleFor(ovID, level int32) StatScale {
	if ovID <= 0 || level <= 0 {
		return StatScale{Reason: StatScaleNoText}
	}
	key := statScaleCacheKey{tbl: DefaultDescTable(), ovID: ovID, level: level}
	if v, ok := statScaleCache.Load(key); ok {
		return v.(StatScale)
	}
	res := statScaleParse(ovID, level)
	statScaleCache.Store(key, res)
	return res
}

// ResetStatScaleCacheForTest 清空缓存（仅供测试在切换配表/文案后重新解析）。
func ResetStatScaleCacheForTest() {
	statScaleCache.Range(func(k, _ any) bool {
		statScaleCache.Delete(k)
		return true
	})
}

func statScaleParse(ovID, level int32) StatScale {
	// 精确等级取值：L7/L8 等超等级必须 fail-open（LookupNear 会回落到 L6 的数值，
	// 那等于给不存在的等级套上一级系数，属于伪造数值）。
	raw, ok := DefaultDescTable().Lookup(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		return StatScale{Reason: StatScaleNoText}
	}

	// 目标相对口径必须整行拒（t68 review M1）：15009011-14 的「自身每 1 点速度提高 0.2%
	// 伤害，自身速度每比目标高 1 点额外提高 0.25% 伤害」里，第二项是**相对目标**的条件
	// 增量；只取绝对项得到的不是完整公式（自身快于目标时系统性偏低），故不部分接管。
	if statHasRelativeBasis(raw) {
		return StatScale{Reason: StatScaleRelative}
	}
	text := StripMarkup(raw)

	// 速度项：允许跨一个逗号（「每 1 点速度，使伤害提高 0.075%」），但命中所在的句段
	// 不得带封顶/条件词。整篇只接受**唯一**速度系数（多值 ⇒ 歧义 ⇒ 不可用）。
	speedPct := 0.0
	speedSeen := false
	for _, win := range statSpeedWindows(text) {
		if strings.Contains(win, "最多") || strings.Contains(win, "至多") || strings.Contains(win, "上限") {
			return StatScale{Reason: StatScaleCapped}
		}
		if statHasCondition(win) {
			return StatScale{Reason: StatScaleConditional}
		}
	}
	for _, m := range statSpeedPctRe.FindAllStringSubmatch(text, -1) {
		divisor := 1.0
		if m[1] != "" {
			d, err := strconv.ParseFloat(m[1], 64)
			if err != nil || d <= 0 {
				return StatScale{Reason: StatScalePctOutOfRange}
			}
			divisor = d
		}
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil || v <= 0 || v > 100 {
			return StatScale{Reason: StatScalePctOutOfRange}
		}
		perPoint := (v / 100.0) / divisor
		if speedSeen && math.Abs(perPoint-speedPct) > 1e-9 {
			return StatScale{Reason: StatScaleAmbiguous}
		}
		speedPct = perPoint
		speedSeen = true
	}

	// 伤害项：逐句逐段找「造成…伤害」段。文本可能把伤害放在第二句之后
	// （例 15004603「进入「修罗模式」。对单体敌方目标造成 143.1% 攻击力+28.6% 自身
	// 最大生命值的伤害…」），因此不能只看首句；但每个候选段必须自身无条件、无封顶。
	best := StatScale{}
	found := false
	sawConditional := false
	// bestSentence 记录最终采用的那条伤害小句所在的整句，供 t115 原文严谨识别门
	// 在**句内**判断「召唤」类基准未证的写法（见 statDamageCandidate.sentence）。
	bestSentence := ""
	for _, cand := range statDamageCandidates(text) {
		seg := cand.segment
		// B 类混合项（目标生命）与封顶条款继续拒绝：本批不接管。
		if strings.Contains(seg, "目标最大生命值") || strings.Contains(seg, "目标已损失生命值") ||
			strings.Contains(seg, "目标当前生命值") || strings.Contains(seg, "已损失生命值") ||
			strings.Contains(seg, "当前生命值高于自身") {
			return StatScale{Reason: StatScaleTargetHPTerm}
		}
		if strings.Contains(seg, "最多") || strings.Contains(seg, "至多") || strings.Contains(seg, "上限") {
			return StatScale{Reason: StatScaleCapped}
		}
		// 治疗/护盾骑乘在同一小句里（「造成 X% 攻击力伤害并为自身恢复 Y% 自身最大生命值」）
		// 时，Y 属于治疗基准（t31/t97 通道），绝不能被当成伤害加项。
		if statHasHealRide(seg) {
			if statHasCondition(seg) {
				sawConditional = true
			}
			continue
		}
		if statHasCondition(seg) || statHasCondition(cand.prevSegment) {
			// 条件触发的加项不接管（B 类另批）：15015613「若自身受到过贯穿攻击，
			// 额外造成 12.7% 自身最大生命值的伤害」的条件写在**前一小句**，必须连前句一起查。
			sawConditional = true
			continue
		}
		atkPct, okA := statSinglePct(statAtkPctRe.FindAllStringSubmatch(seg, -1))
		if !okA {
			return StatScale{Reason: StatScaleAmbiguous}
		}
		hpPct, okH := statSinglePct(statMaxHPPctRe.FindAllStringSubmatch(seg, -1))
		if !okH {
			return StatScale{Reason: StatScaleAmbiguous}
		}
		defPct, okD := statSinglePct(statDefPctRe.FindAllStringSubmatch(seg, -1))
		if !okD {
			return StatScale{Reason: StatScaleAmbiguous}
		}
		if atkPct > 1000 || hpPct > 1000 || defPct > 1000 {
			return StatScale{Reason: StatScalePctOutOfRange}
		}
		if hpPct == 0 && defPct == 0 {
			// 纯攻击力段本身由文案倍率通道处理；但如果技能还有速度项，则攻击力项要
			// 留下来当速度乘区的基量（否则速度技能会没有基量可乘）。
			if speedSeen && !found {
				best = StatScale{AtkPct: atkPct / 100.0, SpeedPct: speedPct, Applied: true}
				found = true
				bestSentence = cand.sentence
			}
			continue
		}
		cur := StatScale{
			AtkPct:   atkPct / 100.0,
			MaxHPPct: hpPct / 100.0,
			DefPct:   defPct / 100.0,
			SpeedPct: speedPct,
			Applied:  true,
		}
		if !found {
			best, found = cur, true
			bestSentence = cand.sentence
			continue
		}
		// 第二段伤害给出不同系数 ⇒ 多效果歧义，宁缺勿错。
		if math.Abs(best.MaxHPPct-cur.MaxHPPct) > 1e-9 || math.Abs(best.DefPct-cur.DefPct) > 1e-9 || math.Abs(best.AtkPct-cur.AtkPct) > 1e-9 {
			return StatScale{Reason: StatScaleAmbiguous}
		}
	}
	if !found {
		if sawConditional {
			// 有伤害段但带触发条件：本批不接管（B 类另批），且不得退化成「只有速度项」。
			return StatScale{Reason: StatScaleConditional}
		}
		if speedSeen {
			// 只有速度项、没有生命/防御项：仍属 A 类（速度乘区），攻击力项缺失由调用方处理。
			return StatScale{SpeedPct: speedPct, Applied: true}
		}
		return StatScale{Reason: StatScaleNoBasis}
	}
	// 速度项可能写在**另一个小句**里（例「造成 100% 攻击力+5% 自身最大生命值的伤害，
	// 自身每 1 点速度使伤害提高 0.075%」）：此时处理伤害段那一刻 speedSeen 仍为 false，
	// 若直接返回 best 就会静默丢掉速度分量。这里统一回填，绝不因解析顺序丢弃原文项。
	out := statAttachSpeed(best, speedSeen, speedPct)
	// t115：回填速度**之后**再判原文严谨识别门，否则「速度项写在另一小句」的技能
	// 会被误判成纯 ATK+MaxHP 公式。
	out.SelfHPMixedText, out.SelfHPMixedWhy = statSelfHPMixed(out, text, bestSentence)
	return out
}

// statSelfHPMixed 是 t115「原文严谨识别门」：判断该行原文给出的公式是否
// **完整且无歧义**到可以不依赖 JSON 提示词标签直接接管。
//
// 必要条件（全部满足才算通过）：
//  1. 解析已 Applied，且同时有攻击力项与自身最大生命值项（缺一项就不是混合公式）；
//  2. 没有防御力/速度项——本门只认契约里写明的「ATK + 自身MaxHP」这一种混合形态，
//     防御/速度混合与相对口径仍归 t61 的标签通道，避免把两类口径混着放；
//  3. 原文没有把这条公式改写成状态分支（statBranchWords）；
//  4. 伤害句所在整句没有「召唤」——召唤物属性是否作为伤害基准未证。
//
// 它**不**判断「是否激活」：激活名单在 combat/stat_scale.go（t115 灰度），
// 这样才能做到「规则命中全表 48 技能、本批只放 3 个」而不靠宽泛拦截。
func statSelfHPMixed(s StatScale, text, damageSentence string) (bool, string) {
	if !s.Applied || s.AtkPct <= 0 || s.MaxHPPct <= 0 || s.DefPct > 0 || s.SpeedPct > 0 {
		return false, StatScaleNoBasis
	}
	if statHasDamageBranchWord(text) {
		return false, StatScaleDamageBranch
	}
	if strings.Contains(damageSentence, "召唤") {
		return false, StatScaleSummonDamage
	}
	return true, ""
}

// statHasDamageBranchWord 检查文案是否存在会改写伤害基量的分支词（如 15006803 的
// 「伤害加成值由…变为…自身已损失生命值」），但忽略纯治疗/护盾小句里的「已损失生命值」
// （如乌娜 15013001/15013003/15013004「为自身恢复 20%/35% 已损失生命值的血量」）。
func statHasDamageBranchWord(text string) bool {
	for _, sent := range statSplitSentences(text) {
		for _, seg := range statSplitSegments(sent) {
			if strings.Contains(seg, "伤害加成值") {
				return true
			}
			if !strings.Contains(seg, "已损失生命值") {
				continue
			}
			isPureHealOrShield := (strings.Contains(seg, "恢复") || strings.Contains(seg, "回复") ||
				strings.Contains(seg, "护盾") || strings.Contains(seg, "防护罩")) && !strings.Contains(seg, "伤害")
			if !isPureHealOrShield {
				return true
			}
		}
	}
	return false
}

// statAttachSpeed 把技能级速度项回填到已取到的伤害基量上。
//
// 为什么单独成函数：速度小句可能排在伤害小句**之后**（「造成 X% 攻击力+Y% 自身最大
// 生命值的伤害，自身每 1 点速度使伤害提高 Z%」），解析到伤害段的瞬间 speedSeen 还是
// false；如果直接返回就会静默丢掉速度分量。反过来，若同一段里已经带了速度项（
// best.SpeedPct != 0）则保持原值，避免重复乘算。
func statAttachSpeed(best StatScale, speedSeen bool, speedPct float64) StatScale {
	if best.Applied && speedSeen && best.SpeedPct == 0 && speedPct > 0 {
		best.SpeedPct = speedPct
	}
	return best
}

// statSpeedWindows 返回「每…点速度」所在小句及其**紧邻下一句**的拼接窗口。
// 为什么要带下一句：文案把它拆成「自身每 1 点速度，使伤害提高 0.075%」两小句，
// 只检查含「点速度」的那半句会漏掉后半句里的封顶/条件词；而检查整句又会误伤
// 同句里与本项无关的附加效果（如「攻击时若目标处于〈防护罩〉状态…额外提高 35%」）。
func statSpeedWindows(text string) []string {
	out := make([]string, 0, 4)
	for _, sentence := range statSplitSentences(text) {
		segs := statSplitSegments(sentence)
		for i, seg := range segs {
			if !strings.Contains(seg, "点速度") {
				continue
			}
			win := seg
			if i+1 < len(segs) {
				win += "，" + segs[i+1]
			}
			out = append(out, win)
		}
	}
	return out
}

// statDamageCandidate 是一个「造成…伤害」候选段及其前一小句。
// 前一小句用于检测「若…，额外造成…」这类把条件写在前半句的写法。
type statDamageCandidate struct {
	segment     string
	prevSegment string
	// sentence = 该段所在的整句（按换行/「。」切分）。t115 用它在**句内**判「召唤」：
	// 「召唤白兔僚机一起攻击，对单体敌方目标造成…伤害」把施法基准写在同句前半，
	// 只看伤害小句会漏掉；但也不能全篇扫「召唤」，否则会误伤「召唤后为自身回复」这类
	// 与伤害公式无关的句子。
	sentence string
}

// statDamageCandidates 返回文本里所有「造成…伤害」段（按句子→小句两级切分）。
func statDamageCandidates(text string) []statDamageCandidate {
	out := make([]statDamageCandidate, 0, 4)
	for _, sentence := range statSplitSentences(text) {
		segs := statSplitSegments(sentence)
		for i, seg := range segs {
			if strings.Contains(seg, "伤害") && (strings.Contains(seg, "造成") || strings.Contains(seg, "攻击力")) {
				prev := ""
				if i > 0 {
					prev = segs[i-1]
				}
				out = append(out, statDamageCandidate{segment: seg, prevSegment: prev, sentence: sentence})
			}
		}
	}
	return out
}

// statSplitSentences 先按换行/「。」切句，便于把「先加 buff，之后造成伤害」与
// 「第二句才是伤害」两种写法都覆盖到。
func statSplitSentences(text string) []string {
	out := make([]string, 0, 4)
	cur := strings.Builder{}
	for _, r := range text {
		switch r {
		case '\n', '。':
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	out = append(out, strings.TrimSpace(cur.String()))
	return out
}

// statSegmentAt 返回 needle 所在的段（用于把速度匹配对回它自己的小句）。
func statSegmentAt(clause, needle string) string {
	idx := strings.Index(clause, needle)
	if idx < 0 {
		return clause
	}
	offset := 0
	for _, seg := range statSplitSegments(clause) {
		if seg == "" {
			continue
		}
		start := strings.Index(clause[offset:], seg)
		if start < 0 {
			continue
		}
		start += offset
		if idx >= start && idx < start+len(seg)+1 {
			return seg
		}
		offset = start + len(seg)
	}
	return clause
}

func statSplitSegments(clause string) []string {
	out := make([]string, 0, 8)
	cur := strings.Builder{}
	for _, r := range clause {
		switch r {
		case '，', ',', '；', ';':
			out = append(out, strings.TrimSpace(cur.String()))
			cur.Reset()
		default:
			cur.WriteRune(r)
		}
	}
	out = append(out, strings.TrimSpace(cur.String()))
	return out
}

// statHealRideWords 是治疗/护盾基准的措辞：同一小句里出现即说明这半句不是纯伤害项，
// 其中「N% 自身最大生命值/防御力」属于治疗或护盾基量（t31 heal.go / t97），不得混入伤害加项。
var statHealRideWords = []string{"恢复", "治疗", "回复", "防护罩", "护盾"}

// statHasHealRide 判断一段是否含治疗/护盾骑乘措辞。
func statHasHealRide(seg string) bool {
	for _, w := range statHealRideWords {
		if strings.Contains(seg, w) {
			return true
		}
	}
	return false
}

// statCondWords 是**触发条件**措辞（不是顺序措辞）。
//
// 只收真正改变「是否发生」的词：若/当/时/受到/击杀/触发/命中时。
// 刻意不收孤立的「后」：「清除减益后」「经过瞄准后」「之后」都是同一次施放的顺序描述，
// 把它当条件会把 15001204、15001703 这类无条件伤害误判成条件（t54 在治疗侧踩过同坑）。
// 「受到/击杀/触发」已覆盖「受到攻击后」「击杀目标后」这类真正的前置条件。
var statCondWords = []string{"若", "当", "时", "受到", "击杀", "触发", "命中时"}

// statCondWhitelist 是与条件词同形但**不是**条件的固定搭配，判条件前先剔除。
var statCondWhitelist = []string{"同时", "暂时", "即时", "时之"}

// statRelativeWords 是**目标相对**口径的措辞：出现即说明存在「相对目标」的条件增量，
// 与「每 1 点速度提高 X%」的绝对线性项不是同一回事，不能只取绝对项。
var statRelativeWords = []string{"比目标高", "比目标低", "每比", "高于目标", "低于目标"}

// statHasRelativeBasis 判断整段文案是否含目标相对口径。
func statHasRelativeBasis(text string) bool {
	for _, w := range statRelativeWords {
		if strings.Contains(text, w) {
			return true
		}
	}
	return false
}

// statSeqWords 是**顺序**措辞而不是触发条件：先赋予 buff、之后造成伤害属于同一动作的
// 前后顺序（例 15001204「…；之后对单体敌方目标造成 76.3% 攻击力+76.3% 自身防御力的伤害」）。
// 判条件前先剔除这些词，避免把顺序描述误判成条件（t54 在治疗侧踩过同类坑）。
var statSeqWords = []string{"之后", "随后", "后再"}

// statHasCondition 判断一段是否含触发条件词。「每…点速度」里的「每」是逐点线性关系，
// 不在此列（速度项另有「每 1 点」模板保证语义）。
func statHasCondition(seg string) bool {
	s := seg
	for _, w := range statSeqWords {
		s = strings.ReplaceAll(s, w, "")
	}
	for _, w := range statCondWhitelist {
		s = strings.ReplaceAll(s, w, "")
	}
	for _, w := range statCondWords {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// statSinglePct 从匹配结果里取唯一百分比；两个不同值 ⇒ ok=false（多效果歧义）。
// 空匹配返回 (0,true)：表示该句没有这个基准项。
func statSinglePct(matches [][]string) (float64, bool) {
	var got float64
	seen := false
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, false
		}
		if seen && math.Abs(v-got) > 1e-9 {
			return 0, false
		}
		got = v
		seen = true
	}
	return got, true
}
