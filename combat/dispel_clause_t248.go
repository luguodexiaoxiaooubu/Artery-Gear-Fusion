package combat

import (
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// t248: 句级驱散归属修复（t242 F1/F2）。
//
// 原实现 t199ParseDispel 的缺陷：
//   F1 子句只按 ；;。 切分，不按「，」切分，于是
//      "解除全体目标2个增益状态，各有65%概率对目标造成〈不可恢复〉状态" 被当成一句，
//      65% 被绑到"解除增益"上，掷骰失败就连本该必定执行的驱散一起跳过（24 cell）。
//   F2 只保留第一句可判子句（break），且结构体只能表达一个方向，于是
//      "清除自身2个减益状态，解除目标2个增益状态"（15007483 / 15904703）里的
//      自身净化（typ=2）被整条丢掉（2 cell）。
//
// 修复：按「，；;。」全切，逐子句独立解析动词/方向/数量/句内概率，返回全部子句；
// 概率只在本子句内出现才绑定，绝不跨子句借概率。

type t248DispelClause struct {
	Self        bool
	TargetType  int32
	Count       int
	Probability int32
	Shorten     int
}

var (
	reT248Split = regexp.MustCompile("[，,；;。\\n]")
	reT248Verb  = regexp.MustCompile("解除|驱散|净化|清除|移除|消除")
	reT248Count = regexp.MustCompile("([0-9]+|[一二两三四五])\\s*个(回合|次)?")
	reT248Dur   = regexp.MustCompile("缩短\\s*([0-9]+)\\s*回合")
	// t248 F1（原文取值口径）：句内百分比只有**直接修饰驱散动词**时才属于本句的驱散概率
	// （「有 N% 概率解除…」）。像「解除目标 1 个增益状态，有 65% 概率造成〈不可恢复〉」这种
	// 百分比修饰的是**状态施加**（走主动状态概率表），驱散必须无条件执行，否则会把 65 当驱散概率。
	// B-P1-01：允许「概率」与动词之间出现「额外」（如 15017903「有 50% 的概率额外清除全体目标 1 个增益状态」）。
	reT248ProbVerb = regexp.MustCompile("([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*的?\\s*(?:概率|几率|机率)\\s*(?:额外\\s*)?(?:解除|驱散|净化|清除|移除|消除)")
	t248Cache      sync.Map
)

// t248DispelClausesForSkill 取该 (id, level) 的全部驱散子句（合法级精确原文）。
func t248DispelClausesForSkill(overviewID, level int32) []t248DispelClause {
	key := strconv.Itoa(int(overviewID)) + "/" + strconv.Itoa(int(level))
	if v, ok := t248Cache.Load(key); ok {
		out, _ := v.([]t248DispelClause)
		return out
	}
	var out []t248DispelClause
	text := t199ExactText(overviewID, level)
	if text == "" {
		t248Cache.Store(key, out)
		return out
	}
	for _, sent := range t199Clauses(t199ActiveSection(text)) {
		sent = strings.TrimSpace(sent)
		// B-P0-03 / B-P1-02：跳过按敌方存活人数分支句（15405303/04）与延迟至下次技能后触发句（15600184）。
		if sent == "" || strings.Contains(sent, "回合开始时") || strings.Contains(sent, "回合结束时") ||
			strings.Contains(sent, "当敌方目标数目") || strings.Contains(sent, "下1次使用") || strings.Contains(sent, "下 1 次使用") {
			continue
		}
		for _, clause := range t199CommaClauses(sent) {
			clause = strings.TrimSpace(clause)
			if clause == "" || !reT248Verb.MatchString(clause) || t199IsNonActionDispelClause(clause) {
				continue
			}
			hasGain := t199HasGainWord(clause)
			hasLoss := strings.Contains(clause, "减益") || strings.Contains(clause, "弱化") || strings.Contains(clause, "负面")
			c := t248DispelClause{Probability: 100}
			switch {
			case hasGain:
				c.TargetType = 1
			case hasLoss:
				c.TargetType = 2
			default:
				continue
			}
			c.Self = strings.Contains(clause, "自身") || strings.Contains(clause, "自己")
			if t199IsAllCountClause(clause) {
				c.Count = 0
			} else if n, ok := t248CountInClause(clause); ok {
				c.Count = n
			} else {
				c.Count = 1
			}
			if m := reT248ProbVerb.FindStringSubmatch(clause); m != nil {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil {
					if v < 0 {
						v = 0
					}
					if v > 100 {
						v = 100
					}
					c.Probability = int32(v + 0.5)
				}
			}
			if m := reT248Dur.FindStringSubmatch(clause); m != nil {
				if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 10 {
					c.Shorten = v
				}
			}
			out = append(out, c)
		}
	}
	t248Cache.Store(key, out)
	return out
}

func t248CountInClause(clause string) (int, bool) {
	for _, m := range reT248Count.FindAllStringSubmatch(clause, -1) {
		if len(m) > 2 && m[2] != "" {
			continue
		}
		return t199CountValue(m[1]), true
	}
	return 0, false
}
