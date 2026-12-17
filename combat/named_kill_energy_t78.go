package combat

// t78 —— 具名「击杀充能」消费者（15006102「凯旋挥击」/ 15012403「光火流离」）。
//
// 原文（I18n，逐级同形）：
//   · 15006102 L1：「维尔贝娜在使用「战斧重劈」和「旋风猛袭」击败敌人时，增加 60 能量值。
//      若自身回合开始时能量值达到 100，消耗全部能量，并使自身进入〈怪力〉状态，持续 3 回合。…」
//   · 15012403 L1：「…使用「光火流离」击杀目标时，额外增加自身 40 能量值，并使自身获得〈追加回合〉。」
//
// 为什么必须逐级读 **I18n 原文** 而不是 config JSON：
//   15006102 的 JSON lv1Desc 是**已证降级**副本，写的是「增加3能量值 / 能量值达到5」；
//   I18n 原文是 60 / 100。t77 合同要求「逐级 I18n 原文优先于本族已证降级 JSON」，
//   故本文件解析 I18n 精确级原文（skilltext.DescFor，无 near 回落），只有 I18n 完全缺失该级
//   时才回落 JSON 精确文案，并在台账里标「降级源」。
//
// 口径（与 t35/t87 已审语义一致）：
//   · 触发主体 = **本持有者自己**（owner 守恒），触发技能 = 本次真正击杀的那次施放；
//   · 名称 → id 一律走 t78ResolveNamed（∩ 持有者技能表，唯一才执行），不造白名单；
//   · 「每击杀一个目标」逐次独立掷骰、每次各发一份 gain、各自夹 BaseCP（t87）；
//   · 只改 CP（不碰行动条/伤害），额外行动不充能由调用点的 !isExtraAction 域保证；
//   · 具名反解不唯一/未持有时 fail-closed：不充能，只登记日志与台账事件。

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

var (
	t78GainRe       = regexp.MustCompile(`(?:获得|增加)\s*(?:自身)?\s*([0-9]+)\s*(?:点)?\s*能量`)
	t78ChanceRe     = regexp.MustCompile(`([0-9]+)\s*%\s*(?:的)?概率`)
	reT78QuotedName = regexp.MustCompile(`「([^」]{1,16})」`)
	t78KillMark     = regexp.MustCompile(`击杀|击败`)
	t78MaskMark     = "＿"
)

// t78ClauseTexts 取当级**I18n 精确原文**分句（失败才回落 config 精确文案）。
// 返回分句与来源标记（"i18n" / "json_degraded"）。
func t78ClauseTexts(ovID, level int32) (clauses []string, source string) {
	if level <= 0 {
		level = 1
	}
	text, ok := skilltext.DescFor(ovID, level)
	if ok && strings.TrimSpace(text) != "" {
		source = "i18n"
	} else {
		mgr := config.GetConfigManager()
		if mgr == nil {
			return nil, ""
		}
		ov, ok2 := mgr.GetSkillOverview(ovID)
		if !ok2 || ov == nil {
			return nil, ""
		}
		text = ov.ActiveDescForExactParse(level)
		source = "json_degraded"
	}
	plain := stripSkillTextTags(text)
	parts := strings.FieldsFunc(plain, func(r rune) bool {
		return r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out, source
}

// t78KillClause 是「具名击杀充能」子句的解析结果。
type t78KillClause struct {
	Names     []string // 原文「」里的触发技能名（按出现顺序）
	Gain      int32
	Chance    int32
	ExtraTurn bool   // 「并使自身获得〈追加回合〉」
	Source    string // i18n / json_degraded
}

// t78NamedKillClause 解析持有者该技能的具名击杀充能子句。ok=false ⇒ fail-closed。
func t78NamedKillClause(ovID, level int32) (t78KillClause, bool) {
	clauses, source := t78ClauseTexts(ovID, level)
	for _, clause := range clauses {
		if !t78KillMark.MatchString(clause) || !strings.Contains(clause, "能量") {
			continue
		}
		if !strings.Contains(clause, "「") {
			continue // 非具名子句归 t35KillEnergyClause（既有通道）
		}
		if strings.Contains(clause, t78MaskMark) {
			return t78KillClause{}, false // 数值被掩码：不猜
		}
		m := t78GainRe.FindStringSubmatch(clause)
		if m == nil {
			return t78KillClause{}, false
		}
		gain, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil || gain <= 0 || gain > 1000 {
			return t78KillClause{}, false
		}
		out := t78KillClause{Gain: int32(gain), Chance: 100, Source: source}
		for _, nm := range reT78QuotedName.FindAllStringSubmatch(clause, -1) {
			if n := strings.TrimSpace(nm[1]); n != "" {
				out.Names = append(out.Names, n)
			}
		}
		if len(out.Names) == 0 {
			return t78KillClause{}, false
		}
		if strings.Contains(clause, "概率") {
			pm := t78ChanceRe.FindStringSubmatch(clause)
			if pm == nil {
				return t78KillClause{}, false
			}
			p, e2 := strconv.ParseInt(pm[1], 10, 32)
			if e2 != nil || p <= 0 || p > 100 {
				return t78KillClause{}, false
			}
			out.Chance = int32(p)
		}
		if strings.Contains(clause, "追加回合") {
			out.ExtraTurn = true
		}
		return out, true
	}
	return t78KillClause{}, false
}

// t78NamedKillEnergyLocked 结算「具名击杀充能」。acting = 本次真正击杀的那次施放技能。
// 返回日志事件（"gain:<ov>:<金额>" / "extra-turn:<ov>" / "unresolved:<ov>:<name>:<status>"）。
func (e *CombatEngine) t78NamedKillEnergyLocked(killer *CombatFighter, acting *CombatSkill, kills int) []string {
	if e == nil || killer == nil || acting == nil || kills <= 0 || killer.IsDead {
		return nil
	}
	var events []string
	for _, slot := range t114SortedSlots(killer) {
		sk := killer.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		if t47EnergyKillSkills[sk.OverviewID] || t47EnergyOnNamedKillSkills[sk.OverviewID] {
			// t47 名单内的 id 由 t47 发放（含 #17 具名组），这里跳过，避免双充能。
			// 15006102 属 t47 #17：数值口径在 t47 侧改成「I18n 原文优先」（见 t78I18nMatchInt）。
			continue
		}
		clause, ok := t78NamedKillClause(sk.OverviewID, sk.SkillLevel)
		if !ok {
			continue
		}
		// 名称逐条反解：
		//   · unique      ⇒ 计入允许集合（触发技能必须是它）；
		//   · not_held    ⇒ 持有者技能组里没有这一招（如只带「战斧重劈」没带「旋风猛袭」），
		//                   原文列举的是**并集**，缺一招不影响另一招成立 ⇒ 跳过，不算失败；
		//   · multi/unknown ⇒ 无法唯一定位（同名多槽 / 全库无候选）⇒ fail-closed，不充能。
		allowed := make(map[int32]struct{}, len(clause.Names))
		bad := false
		for _, nm := range clause.Names {
			t := t78ResolveNamed(killer, nm)
			switch t.Status {
			case t78NameUnique:
				allowed[t.Held[0].OverviewID] = struct{}{}
			case t78NameNotHeld:
				continue
			default:
				events = append(events, "unresolved:"+itoa32(sk.OverviewID)+":"+nm+":"+t.Status.String())
				t275LogOnce("t78:kill:unresolved:"+itoa32(sk.OverviewID)+":"+nm,
					"[Combat] t78 具名击杀充能名称未唯一绑定 skill=%d name=%s status=%s",
					sk.OverviewID, nm, t.Status.String())
				bad = true
			}
			if bad {
				break
			}
		}
		if bad || len(allowed) == 0 {
			continue
		}
		if _, hit := allowed[acting.OverviewID]; !hit {
			continue // 本次击杀不是原文指定的具名技能打的 ⇒ 不充能
		}
		var added int32
		for i := 0; i < kills; i++ {
			if clause.Chance < 100 && !e.rollT35CounterPercentLocked(killer, clause.Chance, "t78:killenergy:"+itoa32(sk.OverviewID), uint16(i)) {
				continue
			}
			if n := e.t35AddCPLocked(killer, clause.Gain); n > 0 {
				added += n
			}
		}
		if added > 0 {
			events = append(events, "gain:"+itoa32(sk.OverviewID)+":"+itoa32(added))
		}
		if clause.ExtraTurn {
			// 追加回合走 t39 唯一文案入口（5115 禁制 / 死亡边界 / 队列去重都在里面）。
			e.t39QueueExtraTurnLocked(killer)
			events = append(events, "extra-turn:"+itoa32(sk.OverviewID))
		}
	}
	return events
}

// reT78CPThreshold 匹配「能量值达到 N」（15006102）——配表 JSON 副本写 5，原文写 100。
var reT78CPThreshold = regexp.MustCompile("能量值达到\\s*(\\d+)")

// t78CPThresholdN 返回「能量值达到 N」的 N：**I18n 精确原文优先**，解析失败才回落调用方给的配表值。
//
// 依据（逐级同一句）：I18n Skilloverview_lvNDesc_15006102「若自身回合开始时能量值达到 100」；
// 配表 JSON 同字段是「能量值达到5」——已证降级副本（同一行「击败敌人增加」也被降成 3）。
// 裁决：客户端可见原文优先于降级 JSON 导出（本任务口径），冲突不再挂起。
func t78CPThresholdN(ovID, level, fallback int32) int32 {
	if level <= 0 {
		level = 1
	}
	if txt, ok := skilltext.DescFor(ovID, level); ok {
		if m := reT78CPThreshold.FindStringSubmatch(stripSkillTextTags(txt)); m != nil {
			if v, e := strconv.ParseInt(m[1], 10, 32); e == nil && v > 0 && v <= 1000 {
				return int32(v)
			}
		}
	}
	return fallback
}

// t78NamedKillAllowedIDs 把「原文点名的触发技能」反解成**持有者已装备槽位里唯一命中的 overviewID 集合**。
//
// 语义（与击杀充能消费端一致）：
//   - 名字唯一命中且被持有 ⇒ 该 overviewID 进入允许集合；
//   - 名字未被持有（unknown_not_held）⇒ 不进入（不跨单位借）；
//   - 多义（unknown_multi_held）/ 0 候选（unknown_no_candidate）⇒ 不进入（fail-closed，不按 id 最小者硬选）。
//
// 返回 ok=false 表示「原文一条可用名字都解析不出来」，调用方可回落到既有的逐 ID 名单。
func t78NamedKillAllowedIDs(holder *CombatFighter, carrier *CombatSkill) (map[int32]bool, bool) {
	if holder == nil || carrier == nil {
		return nil, false
	}
	clause, ok := t78NamedKillClause(carrier.OverviewID, carrier.SkillLevel)
	if !ok || len(clause.Names) == 0 {
		return nil, false
	}
	allow := make(map[int32]bool, len(clause.Names))
	for _, name := range clause.Names {
		tgt := t78ResolveNamed(holder, name)
		if tgt.Status != t78NameUnique {
			continue
		}
		for _, held := range tgt.Held {
			if held != nil {
				allow[held.OverviewID] = true
			}
		}
	}
	if len(allow) == 0 {
		return nil, false
	}
	return allow, true
}

// t78I18nMatchInt 在**I18n 精确原文**里跑正则取第 1 个捕获组的整数；取不到时回落 t12MatchInt。
//
// 用途：t47 #17（15006102）原本用 t12MatchInt，而 t12SkillTexts 以 JSON lvNDesc 优先，
// 15006102 的 JSON 是**已证降级**副本（写「增加3能量值」），I18n 原文才是 60。
// 本函数只改「值从哪来」，不改任何句式与资格判定。
func t78I18nMatchInt(ovID, level int32, re *regexp.Regexp) (int32, bool) {
	if level <= 0 {
		level = 1
	}
	if txt, ok := skilltext.DescFor(ovID, level); ok {
		plain := stripSkillTextTags(txt)
		if m := re.FindStringSubmatch(plain); m != nil {
			if v, e := strconv.ParseInt(m[1], 10, 32); e == nil && v > 0 && v <= 1000 {
				return int32(v), true
			}
		}
	}
	return t12MatchInt(ovID, level, re)
}

// T78NamedKillClauseForTest 只供测试：暴露解析结果与来源。
func T78NamedKillClauseForTest(ovID, level int32) (gain int32, chance int32, names []string, extraTurn bool, source string, ok bool) {
	c, ok2 := t78NamedKillClause(ovID, level)
	if !ok2 {
		return 0, 0, nil, false, "", false
	}
	return c.Gain, c.Chance, c.Names, c.ExtraTurn, c.Source, true
}
