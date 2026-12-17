package combat

// t16(H3/G2)：15012902「根据自身最大生命值为己方单体目标恢复生命值；目标生命值低于 50% 时
// 恢复量翻倍；目标生命值高于 50% 时额外为全体己方目标恢复生命值」的唯一合同实现。
//
// 合同（t48 原作者 append，逐字）：B0=R(lv)% 主治疗；施放前目标 HP<50% 仅 B0×2；
// >50% 另给全己方 8%×施法者 MaxHP；=50% 只 B0（不翻倍、不给 B2）；R 逐级取原文。
//
// 为什么必须独立于 t97：该技能后缀含「时」「翻倍」，t97 按条件条款整条拒收（ok=false），
// 于是主治疗会回落到配表攻击力段倍率（口径错误）。这里只从原文取 R、阈值与 8% 三个数，
// 基量固定为**施法者**最大生命值，写点仍走 heal 分支既有的禁疗/钳制/RecordHeal/trace。

import (
	"log"
	"regexp"
	"strconv"
	"strings"

	"server/config"
)

var (
	t16H3BaseRe = regexp.MustCompile(`恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*自身最大生命值`)
	// JSON 通道写「额外为全体己方目标恢复生命值」，I18n 通道写「为全体己方目标恢复 8% 自身最大生命值的血量」，
	// 所以「额外」必须可选；但**必须**要求「% 自身最大生命值」紧跟数字，否则「为全体己方目标恢复 16%
	// 自身最大生命值的血量」这类**单笔**群体治疗（15010903 实测）会被当成追加支误伤。
	t16H3ExtraRe = regexp.MustCompile(`为全体己方目标恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*自身最大生命值`)
	// t16H3DoubleRe 是三支合同的判定锚（低于 N% 时恢复量翻倍）。它与 8% 追加支**同时存在**，
	// 才说明这是「主治疗 + 条件翻倍 + 群体追加」的双支同文技能（15012902）；全文 334 条含
	// 「为全体己方目标恢复」的单笔技能不具备该措辞。
	t16H3DoubleRe = regexp.MustCompile(`目标生命值低于\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*时[^。]{0,6}翻倍`)
)

// t16H3Spec 是原文解析结果：主治疗比例、全体追加比例、分支阈值（均为百分数）。
type t16H3Spec struct {
	R         float64
	Extra     float64
	Threshold float64
}

func t16H3SpecFor(ovID, level int32) (t16H3Spec, bool) {
	if ovID <= 0 || level <= 0 {
		return t16H3Spec{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return t16H3Spec{}, false
	}
	ov, ok := mgr.GetSkillOverview(ovID)
	if !ok || ov == nil {
		return t16H3Spec{}, false
	}
	if ov.MaxLevel > 0 && level > ov.MaxLevel {
		return t16H3Spec{}, false
	}
	// 比例只在 I18n 原文里（server 配表 JSON 的 desc 无数字），两通道都扫；
	// 但必须挑**能匹配出比例**的那条——JSON 那条写的是「根据自身最大生命值…恢复生命值」，无数字。
	var desc, extraSrc string
	var m []string
	for _, text := range t97SkillTexts(ovID, level) {
		s := stripSkillTextTags(t97FirstLine(text))
		if m == nil {
			if mm := t16H3BaseRe.FindStringSubmatch(s); mm != nil {
				desc, m = s, mm
			}
		}
		if extraSrc == "" && strings.Contains(s, "全体己方目标") {
			extraSrc = s
		}
	}
	if desc == "" || m == nil {
		return t16H3Spec{}, false
	}
	r, err := strconv.ParseFloat(m[1], 64)
	if err != nil || r <= 0 || r > 100 {
		return t16H3Spec{}, false
	}
	sp := t16H3Spec{R: r}
	// 三支合同必须「翻倍锚 + 8% 追加支」同时成立，缺一即不接管（保持原通道，绝不误伤单笔群体治疗）。
	dm := t16H3DoubleRe.FindStringSubmatch(desc)
	if dm == nil {
		return t16H3Spec{}, false
	}
	thr, err2 := strconv.ParseFloat(dm[1], 64)
	if err2 != nil || thr <= 0 || thr >= 100 {
		return t16H3Spec{}, false
	}
	sp.Threshold = thr
	em := t16H3ExtraRe.FindStringSubmatch(desc)
	if em == nil && extraSrc != "" {
		em = t16H3ExtraRe.FindStringSubmatch(extraSrc)
	}
	if em == nil {
		return t16H3Spec{}, false
	}
	ev, err3 := strconv.ParseFloat(em[1], 64)
	if err3 != nil || ev <= 0 || ev > 100 {
		return t16H3Spec{}, false
	}
	sp.Extra = ev
	return sp, true
}

// t16H3ApplyMainLocked 在主治疗落点前改写本次治疗量（B0，必要时 ×2），并记录本施放的口径。
// 调用点：engine_skill.go 的 heal 分支内、HealAmountForSkill 之后、禁疗检查之前。
func t16H3ApplyMainLocked(actor, target *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) (int32, bool) {
	if actor == nil || target == nil || sk == nil || res == nil || actor.MaxHP <= 0 || target.MaxHP <= 0 {
		return 0, false
	}
	sp, ok := t16H3SpecFor(sk.OverviewID, sk.SkillLevel)
	if !ok || sp.Extra <= 0 || sp.Threshold <= 0 {
		return 0, false
	}
	ratio := float64(target.HP) / float64(target.MaxHP) * 100.0
	switch {
	case ratio < sp.Threshold:
		res.t16H3Mark = 2 // 低于阈值：仅 B0×2
	case ratio > sp.Threshold:
		res.t16H3Mark = 3 // 高于阈值：B0（不翻倍）+ 收尾追加支
	default:
		res.t16H3Mark = 1 // 恰等于阈值：只 B0
	}
	r := sp.R
	if res.t16H3Mark == 2 {
		r *= 2
	}
	amount := int32(float64(actor.MaxHP) * r / 100.0)
	if amount < 0 {
		amount = 0
	}
	return amount, true
}

// t16H3AllAlliesLocked 收尾支：高于阈值时额外为全体己方（含主目标）恢复 Extra%×施放者 MaxHP。
// 每次施放只结算一次；禁疗/钳制/RecordHeal/trace 与主治疗同一套写点。
func (e *CombatEngine) t16H3AllAlliesLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) int {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead || actor.MaxHP <= 0 {
		return 0
	}
	if res.t16H3Mark != 3 {
		return 0
	}
	res.t16H3Mark = 9 // 已结算，防重入
	sp, ok := t16H3SpecFor(sk.OverviewID, sk.SkillLevel)
	if !ok || sp.Extra <= 0 {
		return 0
	}
	amount := int32(float64(actor.MaxHP) * sp.Extra / 100.0)
	if amount <= 0 {
		return 0
	}
	team := e.teamForSideLocked(actor.Side)
	applied := 0
	total := int32(0)
	for _, pos := range combatPositions() {
		t := team[pos]
		if t == nil || t.IsDead {
			continue
		}
		actual, _ := e.applyFighterHealLocked(actor, t, sk, amount, "heal")
		if actual <= 0 {
			continue
		}
		e.ensureDamageTelLocked().RecordHeal(actor, t, int64(actual))
		res.TargetHits = append(res.TargetHits, e.healHit(t, actual))
		applied++
		total += actual
	}
	if applied > 0 {
		log.Printf("[Combat] H3 全体追加治疗 battleId=%d skill=%d lv=%d targets=%d healed=%d",
			e.BattleID, sk.OverviewID, sk.SkillLevel, applied, total)
	}
	return applied
}
