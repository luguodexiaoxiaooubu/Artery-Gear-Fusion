package skilltext

// t103：B 类混合项「A% 攻击力 + B% 目标生命值」的**原文系数**解析。
//
// 【为什么需要本文件】
//   - A 类（自身最大生命/自身防御/自身速度）已由 stat_scale.go 接管；
//   - B 类（**目标**最大生命值 / 已损失生命值 / 当前生命值）在 skilltext/stat_scale.go:70
//     与 combat/stat_scale.go:22,46 被显式列为「另批处理」并整行 fail-open ⇒ 生产上
//     这类技能的生命项恒为 0，只剩槽位倍率的攻击项（t102 台账：393 个原文子句、
//     覆盖 pending 集 866→474 中的绝大多数）。
//
// 【纪律（宁缺勿错）】
//   - 只认「造成 … A% [攻击力] + B% 目标(最大|已损失|当前)生命值 的伤害」这一种**单实例完整公式**；
//   - 出现封顶（最多/至多/上限）、条件（若/当/时/则）、相对口径（高于自身/低于自身）、
//     或「附加…伤害」（那是另一次伤害实例，不是本公式）⇒ 整行不给系数；
//   - 同一段里同一基量出现两个不同数值 ⇒ 不用；
//   - 精确等级取值（DescFor，**不用** LookupNear）：该级没有 key 就 fail-open，
//     绝不把上一级数值下拉给这一级。
//
// 【不升格】本文件只回答「原文写了多少」，不回答「原版怎么算」。基量口径
// （最大生命值 = 目标有效最大生命；已损失 = 有效最大 - 当前 HP；当前 = 当前 HP）写在
// combat/target_hp_mix_t103.go 的消费点注释里，属**实现口径**，不是原版证明。

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// TargetHPBasis 是 B 类混合项的生命基量口径。
type TargetHPBasis int

const (
	_                    TargetHPBasis = iota
	TargetHPBasisMax                   // 目标最大生命值
	TargetHPBasisLost                  // 目标已损失生命值
	TargetHPBasisCurrent               // 目标当前生命值
)

// String 便于日志/台账输出。
func (b TargetHPBasis) String() string {
	switch b {
	case TargetHPBasisMax:
		return "target_maxhp"
	case TargetHPBasisLost:
		return "target_losthp"
	case TargetHPBasisCurrent:
		return "target_curhp"
	}
	return "none"
}

// TargetHPMixed 是一条（技能概述, 等级）在原文里显式写出的 B 类混合公式。
type TargetHPMixed struct {
	AtkPct  float64 // 0.954 = 95.4% 攻击力（0 表示原文该公式没有攻击力项）
	HPPct   float64 // 0.042 = 4.2% 目标生命值
	Basis   TargetHPBasis
	Applied bool
	Reason  string // Applied=false 时的精确原因（不参与计算，只给日志/台账）
}

// B 类 fail-open 原因码（与 stat_scale.go 的原因码同一命名风格，便于台账聚合）。
const (
	THNoText        = "no_text"
	THNoFormula     = "no_formula"
	THCapped        = "capped"
	THConditional   = "conditional"
	THRelative      = "relative_basis"
	THAttached      = "attached_damage_instance"
	THAmbiguous     = "ambiguous"
	THPctOutOfRange = "pct_out_of_range"
)

var (
	// thFormulaRe 匹配「A% [攻击力] + B% 目标<基量>生命值」。
	thFormulaRe = regexp.MustCompile("([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*(?:攻击力)?\\s*[+＋]\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*(?:的)?\\s*目标(最大|已损失|当前)生命值")
	thCapRe     = regexp.MustCompile("(最多|至多|上限)")
	thCondRe    = regexp.MustCompile("(若|如果|当[^。；]{0,6}时|时，|则)")
	thRelRe     = regexp.MustCompile("(高于自身|低于自身|高于目标|超出部分|超出)")
	thCache     sync.Map // key = ovID*100+level
)

func thKey(ovID, level int32) int64 { return int64(ovID)*100 + int64(level%100) }

// TargetHPMixedFor 返回该技能该等级原文写出的 B 类混合公式；Applied=false 时调用方必须 fail-open。
func TargetHPMixedFor(ovID, level int32) TargetHPMixed {
	if ovID <= 0 || level <= 0 {
		return TargetHPMixed{Reason: THNoText}
	}
	k := thKey(ovID, level)
	if v, ok := thCache.Load(k); ok {
		return v.(TargetHPMixed)
	}
	r := thParse(ovID, level)
	thCache.Store(k, r)
	return r
}

// thSegmentAt 返回 sent 里包含 needle 的那一小段（按 ，,；;。 切）。
func thSegmentAt(sent, needle string) string {
	idx := strings.Index(sent, needle)
	if idx < 0 {
		return sent
	}
	rs := []rune(sent)
	ridx := len([]rune(sent[:idx]))
	n := len([]rune(needle))
	isSep := func(r rune) bool {
		switch r {
		case '，', ',', '；', ';', '。':
			return true
		}
		return false
	}
	start := 0
	for i := ridx - 1; i >= 0; i-- {
		if isSep(rs[i]) {
			start = i + 1
			break
		}
	}
	end := len(rs)
	for i := ridx + n; i < len(rs); i++ {
		if isSep(rs[i]) {
			end = i
			break
		}
	}
	if start > end {
		return sent
	}
	return string(rs[start:end])
}

func thParse(ovID, level int32) TargetHPMixed {
	raw, ok := DescFor(ovID, level) // 精确等级
	if !ok || strings.TrimSpace(raw) == "" {
		return TargetHPMixed{Reason: THNoText}
	}
	text := StripMarkup(raw)
	// 逐句找「造成」句；只有含「造成」的句子才可能是本公式。
	for _, sent := range splitSentences(text) {
		m := thFormulaRe.FindStringSubmatch(sent)
		if m == nil {
			continue
		}
		// 「附加…伤害」是另一次伤害实例（例：攻城形态「攻击附加目标当前生命值的 12% 的伤害」），
		// 与「造成 A% + B%」的单实例公式不是同一件事，整句不用。
		if strings.Contains(sent, "附加") {
			return TargetHPMixed{Reason: THAttached}
		}
		if thCapRe.MatchString(sent) {
			return TargetHPMixed{Reason: THCapped}
		}
		if thRelRe.MatchString(sent) {
			return TargetHPMixed{Reason: THRelative}
		}
		// 条件词只在**公式所在的那一小段**里判：同一句的后半句常是另一个效果
		// （例 15008201「…的伤害，获得 20 点能量值，攻击产生暴击时，额外获得 20 点能量值」
		//  ——「产生暴击时」修饰的是能量，不是本公式）。用整句判会把正确公式误杀。
		// 封顶/相对口径则按**整句**判（宁可多拒，不可少拒：漏拒会直接改伤害）。
		if thCondRe.MatchString(thSegmentAt(sent, m[0])) {
			return TargetHPMixed{Reason: THConditional}
		}
		if len(thFormulaRe.FindAllStringSubmatch(sent, -1)) > 1 {
			return TargetHPMixed{Reason: THAmbiguous}
		}
		atk, err1 := strconv.ParseFloat(m[1], 64)
		hp, err2 := strconv.ParseFloat(m[2], 64)
		if err1 != nil || err2 != nil {
			return TargetHPMixed{Reason: THNoFormula}
		}
		// 百分数合理性：攻击项 0..1000%，生命项 (0,100%]（原文最大生命值比例不会超过 100%）。
		if atk <= 0 || atk > 1000 || hp <= 0 || hp > 100 {
			return TargetHPMixed{Reason: THPctOutOfRange}
		}
		basis := TargetHPBasisMax
		switch m[3] {
		case "已损失":
			basis = TargetHPBasisLost
		case "当前":
			basis = TargetHPBasisCurrent
		}
		return TargetHPMixed{AtkPct: atk / 100.0, HPPct: hp / 100.0, Basis: basis, Applied: true}
	}
	return TargetHPMixed{Reason: THNoFormula}
}
