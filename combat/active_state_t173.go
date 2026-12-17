package combat

// t173 —— 主动技能原文的两类语义细化（都只读**合法级精确原文**，不新增逐技能覆写表）。
//
// 1. 「对目标各自有 N% 的概率造成〈X〉」：概率按**每个目标**独立掷骰。
//    原文出处：15006503 lv1「…并对目标各自有<85%>的概率造成〈命中率下降〉状态，持续 2 回合」。
//    旧实现一次性掷骰后对全部目标生效，与本句「各自」不符。
// 2. 「有 N% 的概率减少「X」冷却时间 M 回合」：施放后的直接效果（不是状态挂载）。
//    原文出处：15005501 lv1「…有 50% 的概率减少「以牙还牙」冷却时间 1 回合」。
//    旧实现完全没有消费点（15005501 只在 t103 注释里出现过）。
//
// 纪律：
//   - 只认原文明确措辞（各自 + N% 概率 / 减少「名」冷却时间 N 回合），抽不到即不做；
//   - 名 → 技能 id 只用于**同一持有者自身技能**，且名字必须与配表 skillName 一致；
//   - 概率仍走既有 probabilityRoller 钩子（生产 rand，用例可固定），不新增随机源。

import (
	"regexp"
	"strconv"
	"sync"

	"server/config"
)

var (
	// 「各自有 85% 的概率」/「各自有85%概率」/「对目标各有 30% 的概率」/「对全体敌方目标各有 50% 的概率」
	reT173PerTarget = regexp.MustCompile(`(?:各自|对(?:全体敌方)?目标各有)[^。；]{0,12}?[0-9]+(?:\.[0-9]+)?\s*%[^。；]{0,6}?(?:概率|几率|机率)`)
	// 「有 50% 的概率减少「以牙还牙」冷却时间 1 回合」（兼容 I18n 标签剥离后「」两侧空格）。
	reT173NamedCD = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的概率减少\s*「([^」]{1,12})」\s*冷却时间\s*([0-9]+)\s*回合`)
	// 只解析主动段（第一个换行之前），与 t13/B4 一致。
	reT173NL = regexp.MustCompile(`\n`)
)

// t173NamedSkillIDs 具名技能名 → overviewID。来源：
//   - 15005502 skillName「以牙还牙」（I18n Skilloverview_skillName_15005502；
//     另见 combat/trigger_death_t12.go:31 对该技能 isPassive/skillPos 的既有取证）；
//   - 该名字在原文里只用于**持有者自身**技能，故映射到同一角色技能组内的 S2。
var t173NamedSkillIDs = map[string][]int32{
	"以牙还牙": {15005502},
}

type t173ParseState struct {
	perTarget bool
	namedName string
	namedProb int32
	namedCD   int32
}

var t173Cache sync.Map // "ovID/lv" -> t173ParseState

// t173Parse 解析该技能该合法级的主动段语义（只读精确原文）。
func t173Parse(overviewID, level int32) t173ParseState {
	key := strconv.Itoa(int(overviewID)) + "/" + strconv.Itoa(int(level))
	if v, ok := t173Cache.Load(key); ok {
		st, _ := v.(t173ParseState)
		return st
	}
	var st t173ParseState
	mgr := config.GetConfigManager()
	if mgr == nil {
		return st
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return st
	}
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		desc = ov.ActiveDescForParse(level)
	}
	if desc == "" {
		t173Cache.Store(key, st)
		return st
	}
	plain := stripSkillTextTags(desc)
	if i := reT173NL.FindStringIndex(plain); i != nil {
		plain = plain[:i[0]]
	}
	if reT173PerTarget.MatchString(plain) {
		st.perTarget = true
	}
	if m := reT173NamedCD.FindStringSubmatch(plain); m != nil {
		if prob, err := strconv.Atoi(m[1]); err == nil && prob > 0 && prob <= 100 {
			if cd, err := strconv.Atoi(m[3]); err == nil && cd > 0 && cd <= 10 {
				if _, ok := t173NamedSkillIDs[m[2]]; ok {
					st.namedName = m[2]
					st.namedProb = int32(prob)
					st.namedCD = int32(cd)
				}
			}
		}
	}
	t173Cache.Store(key, st)
	return st
}

// t173PerTargetRoll 报告该技能该等级是否按「各自」逐目标掷骰。
func t173PerTargetRoll(overviewID, level int32) bool {
	return t173Parse(overviewID, level).perTarget
}

// t173DebuffPerTargetRoll 判定主动状态落子是否按每个目标独立掷骰。
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-03：除原文显式含「各自/各有」技能外，
// 全部多目标 AoE 减益（TargetAmount < 0 或 TargetAmount > 1，例如匿刃幽灵 S2 15004802）
// 统一改为逐目标独立掷骰，消除全体减益一荣俱荣/一损俱损单掷骰。
func t173DebuffPerTargetRoll(sk *CombatSkill, sp ActiveBuffSpec) bool {
	if sk == nil {
		return false
	}
	if t173PerTargetRoll(sk.OverviewID, sk.SkillLevel) {
		return true
	}
	return sp.IsDebuff && (sk.TargetAmount < 0 || sk.TargetAmount > 1)
}

// t173ApplyNamedCDLocked 结算「有 N% 的概率减少「X」冷却时间 M 回合」。
// 返回实际减少的技能数（0 = 本技能无该句 / 掷骰未过 / 持有者没有该技能）。
func (e *CombatEngine) t173ApplyNamedCDLocked(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || actor == nil || sk == nil || actor.IsDead {
		return 0
	}
	st := t173Parse(sk.OverviewID, sk.SkillLevel)
	if st.namedProb <= 0 || st.namedName == "" {
		return 0
	}
	ids := t173NamedSkillIDs[st.namedName]
	if len(ids) == 0 {
		return 0
	}
	if st.namedProb < 100 && !e.rollActiveBuffProbabilityLocked(actor, st.namedProb, "t173:namedcd:"+itoa32(sk.OverviewID), 0) {
		return 0
	}
	n := 0
	for _, id := range ids {
		target := t12SkillByOverview(actor, id)
		// 「以牙还牙」在配表里 isPassive=1 但带 lvNCD（反击族的冷却载体），
		// 原文减的就是这条冷却；因此这里不以 IsPassive 过滤，只看是否有 CD 可减。
		if target == nil {
			continue
		}
		if target.CurrentCD <= 0 {
			continue
		}
		target.CurrentCD -= st.namedCD
		if target.CurrentCD < 0 {
			target.CurrentCD = 0
		}
		n++
	}
	return n
}

// T173PerTargetRollForTest / T173NamedCDForTest 只读暴露给用例，避免用例自造规则。
func T173PerTargetRollForTest(overviewID, level int32) bool {
	return t173PerTargetRoll(overviewID, level)
}

func T173NamedCDForTest(overviewID, level int32) (name string, prob, rounds int32, ok bool) {
	st := t173Parse(overviewID, level)
	return st.namedName, st.namedProb, st.namedCD, st.namedName != ""
}
