package combat

// t82 / D2：条件事件的**真实消费者**（偏斜 / 每进行 N 次追加攻击 / RANK 门）。
//
// 依据：docs/analysis/complete_skill_repair_v2/conditional_event_requirements/REPORT_T81.md
// （t81 把 D2 的三类条件词分成「引擎已有事件、只是没接线」与「原规则缺证 unknown」）。
//
// 三条纪律（每一条都对应一份取证，违反即等于臆造规则）：
//  1. **偏斜不重掷**：只用引擎已有的偏斜事实——engine_skill.go 偏斜落点（deflected 分支）与
//     SkillExecutionResult.DeflectedUnits（t216：每次技能×目标只掷一次）。本文件不新增任何随机源。
//  2. **追加攻击次数用真实事件**：t60Action{Stageparam:4} 的**全部**产出点（实测 5 处，
//     named_active_t125 / text_derived_t60 / trigger_onhit_t12 / trigger_crit_t50 ×2）。
//     粒度 = 每次追加攻击**动作**；Stageparam=3（反击/追击）不计入。
//  3. **RANK 是文案内嵌显示标签，不是运行时事件**：客户端全量 Lua 对 "RANK" 0 命中；
//     rank 数值不在战斗快照里（types.go RankAura 只有属性光环）；rank→技能变体装配服务端不存在。
//     因此 RANKn 门在生产**不可求值**，恒 fail-closed；只有测试钩子能提供 rank 值，
//     禁止按 extraNum1（截断导出）或 id 白名单猜映射（t81 §C3/C4）。

import (
	"log"
	"strings"

	"server/config"
)

const (
	// T82CastDeflectSkill 15006093「…本次攻击产生偏斜时，使自身获得〈追加回合〉。本次攻击不会被反击。」
	// 施放方聚合条件；原文「本次攻击」⇒ 每**技能施放**判定一次，不是每段/每目标。
	T82CastDeflectSkill int32 = 15006093
	// T82VictimDeflectPassive 15901106 被动第二句「当受到攻击产生偏斜时，重置自身技能冷却时间，
	// 并使自身获得追加回合」——受击方视角，与 A1 同一偏斜事件源。
	T82VictimDeflectPassive int32 = 15901106
	// T82AdditionFamilySkill 15021703「RANK5后，队友每进行 5 次追加攻击后，使自身获得〈追加回合〉」。
	// 15021705/15021706（同位 rank 变体，无装配路径/未引用）不单独建技能；机制按**文本**判定，
	// 不按 id 白名单。
	T82AdditionFamilySkill int32 = 15021703
)

// t82PassiveCDResetMode 记录 15901106 子句②「重置自身技能冷却时间」的两种候选读法。
//
// U2（t81 §5）：原文用「重置」，但同表 t311 对 15904508-510 的实现是「全技能 -N 回合」，
// 两种口径不同，**未取证前不得照抄任一种**。默认取 unknown ⇒ 不实施 CD 变动（只发追加回合），
// 并在日志里显式登记；将来取证后只改这个常量 + 一个分支，不动条件链。
type t82CDResetMode int

const (
	t82CDResetUnknown  t82CDResetMode = iota // 未取证：不做任何 CD 变动（当前生效）
	t82CDResetToZero                         // 候选读法 A：全部技能 CD 归零
	t82CDResetMinusOne                       // 候选读法 B：全部技能 CD -1
)

var t82PassiveDeflectCDResetMode = t82CDResetToZero

// U3/U4：15021703 族的两个未裁定读法，做成**显式开关**（t81 §2.2 要求「不得隐式选择」）。
var (
	// t82AdditionCountIncludesSelf：原文「队友每进行 5 次追加攻击后」——
	// 持有者**自身**的追加攻击是否计入？「队友」字面排除自身（同表另有「己方目标」写法），
	// 故默认 false；翻开即成另一种读法，不改其它任何逻辑。
	t82AdditionCountIncludesSelf = false
	// t82AdditionCountPersistsAcrossRounds：计数是否跨回合保留。原文「每进行 5 次后」支持
	// 周期性消耗，但未明示是否在回合边界清空；默认保留（false 时在换回合的第一次计数处清空）。
	t82AdditionCountPersistsAcrossRounds = true
	// t82AdditionTriggerConsumesThreshold：触发后是否消耗已计的 5 次（周期性归零的读法）。
	// false = 只发一次、之后需要 total 再涨 5 次才可能再发（等价于不归零的读法）。
	t82AdditionTriggerConsumesThreshold = true
)

// t82RankProvider 是 rank 数值的唯一提供者。**生产恒为 nil**：战斗快照没有 rank 字段
// （t81 §C2：types.go 只有 RankAura/RankAuraMods 属性光环），因此 RANKn 门在生产不可求值。
// 只有测试钩子可以注入，用来验证「门开时机制成立、门关时不下发」。
var t82RankProvider func(f *CombatFighter) (int32, bool)

// SetT82RankProviderForTest 只供测试注入 rank 来源，返回恢复函数。生产代码不得调用。
func SetT82RankProviderForTest(fn func(f *CombatFighter) (int32, bool)) func() {
	old := t82RankProvider
	t82RankProvider = fn
	return func() { t82RankProvider = old }
}

// SetT82AdditionPoliciesForTest 只供测试切换 U3/U4 的三个显式开关，返回恢复函数。
func SetT82AdditionPoliciesForTest(includesSelf, persistsAcrossRounds, consumesThreshold bool) func() {
	oSelf, oPersist, oConsume := t82AdditionCountIncludesSelf, t82AdditionCountPersistsAcrossRounds, t82AdditionTriggerConsumesThreshold
	t82AdditionCountIncludesSelf = includesSelf
	t82AdditionCountPersistsAcrossRounds = persistsAcrossRounds
	t82AdditionTriggerConsumesThreshold = consumesThreshold
	return func() {
		t82AdditionCountIncludesSelf = oSelf
		t82AdditionCountPersistsAcrossRounds = oPersist
		t82AdditionTriggerConsumesThreshold = oConsume
	}
}

// t82RankAtLeast 判定单位 rank 是否 ≥ need。
// need<=0（原文无 RANK 门）恒成立；否则**只有** provider 明确给出值才成立（fail-closed）。
func t82RankAtLeast(f *CombatFighter, need int32) bool {
	if need <= 0 {
		return true
	}
	if f == nil {
		return false
	}
	if t82RankProvider != nil {
		r, ok := t82RankProvider(f)
		return ok && r >= need
	}
	return f.Rank >= need
}

// t82ClauseWithExtraTurn 返回原文里**含追加回合的那一句**（同一口径与
// extraTurnGrantForSkill 一致：按 ；;。\n 切句，取第一句命中）。
func t82ClauseWithExtraTurn(desc string) string {
	for _, part := range strings.FieldsFunc(desc, func(r rune) bool {
		return r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
	}) {
		if strings.Contains(part, "追加回合") || strings.Contains(part, "额外回合") {
			return strings.TrimSpace(part)
		}
	}
	return ""
}

// t82VictimDeflectExtraTurn 判定一条**被动**原文是否是「受到攻击产生偏斜时…获得追加回合」。
// 只认同句同时出现「受到攻击」「偏斜」「追加回合/额外回合」；受击方视角的被动只走这一条。
func t82VictimDeflectExtraTurn(sk *CombatSkill) bool {
	if sk == nil || !sk.IsPassive {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return false
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	clause := t82ClauseWithExtraTurn(stripSkillTextTags(ov.ActiveDescForExactParse(lv)))
	if clause == "" {
		return false
	}
	return strings.Contains(clause, "受到攻击") && strings.Contains(clause, "偏斜")
}

// t82OnDeflectedVictimLocked 受击方偏斜落点（engine_skill.go 的 deflected 分支同一事件）。
//
// 复用的偏斜事实：该单位刚被判为偏斜（元素劣势 50% / 待发偏斜 / 强制偏斜三源之一），
// 本函数**不掷任何骰**。效果按原文只发「追加回合」；「重置技能冷却」因 U2 未裁定不实施。
func (e *CombatEngine) t82OnDeflectedVictimLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || victim.IsDead || e.passivesDisabled {
		return
	}
	for _, slot := range skillFWLiveFighterSlots(victim) {
		sk := victim.Skills[slot]
		if !t82VictimDeflectExtraTurn(sk) {
			continue
		}
		switch t82PassiveDeflectCDResetMode {
		case t82CDResetToZero, t82CDResetMinusOne:
			n := int32(0)
			changed := false
			for _, slot2 := range skillFWLiveFighterSlots(victim) {
				s2 := victim.Skills[slot2]
				if s2 == nil || s2.IsPassive || s2.CurrentCD <= 0 {
					continue
				}
				if t82PassiveDeflectCDResetMode == t82CDResetMinusOne {
					s2.CurrentCD--
				} else {
					s2.CurrentCD = n
				}
				changed = true
				if entry := buildCdlistEntry(victim, s2, e.Players, e.Enemies); entry != nil {
					e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
				}
			}
			if changed {
				victim.SkillListPb = BuildSkillListPb(victim, e.Players, e.Enemies)
			}
		default:
			t275LogOnce("t82:passive:"+itoa32(sk.OverviewID),
				"[Combat] t82 15901106 子句②「重置自身技能冷却时间」读法未裁定（U2）⇒ 本次只发追加回合 skill=%d", sk.OverviewID)
		}
		e.t39QueueExtraTurnPostLocked(victim)
		log.Printf("[T82] 受击偏斜→追加回合 holder=%s side=%s pos=%d attacker=%s#%d",
			victim.Name, victim.Side, victim.Position, attacker.Side, attacker.Position)
		return
	}
}

// ---- B 族：每进行 N 次追加攻击 ----

// t82AdditionRuleFor 返回该技能文本里的「追加攻击计数」条款参数。
// 第二个返回值为 false 表示该技能没有这类条款（或阈值被掩码 ⇒ 不可求值）。
func t82AdditionRuleFor(sk *CombatSkill) (threshold int32, rankNeed int32, ok bool) {
	if sk == nil || sk.IsPassive {
		return 0, 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, 0, false
	}
	ov, ok2 := mgr.GetSkillOverview(sk.OverviewID)
	if !ok2 || ov == nil {
		return 0, 0, false
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	clause := t82ClauseWithExtraTurn(stripSkillTextTags(ov.ActiveDescForExactParse(lv)))
	if clause == "" {
		return 0, 0, false
	}
	// 与语法层共用同一份判定（单一真源）：条件族由 t35ParseExtraTurnRule 认出，
	// 阈值/RANK 门从 rule 读，避免「解析器认了、消费者另写一套」。
	rule := t35ParseExtraTurnRule(clause)
	if !rule.has(t82CondAllyExtraAttackThreshold) {
		return 0, 0, false
	}
	// 掩码 ＿ 或非数字 ⇒ rule.AdditionThreshold 保持 0 ⇒ 不可求值（t81「掩码不得猜」）。
	return rule.AdditionThreshold, rule.RankNeed, true
}

// t82RankNeedIn 取「RANK<n>后」的 n；无 RANK 门返回 0（= 不设门）。
func t82RankNeedIn(clause string) int32 {
	i := strings.Index(clause, "RANK")
	if i < 0 {
		return 0
	}
	if v, ok := t35LeadingInt(clause[i+len("RANK"):]); ok {
		return v
	}
	return 0
}

// t82NoteExtraAttackLocked 每次**追加攻击动作**入队后调用（唯一计数入口）。
// 调用点：t60Action{Stageparam:4} 的 5 个真实产出点；调用方持 e.mu。
func (e *CombatEngine) t82NoteExtraAttackLocked(performer *CombatFighter) {
	if e == nil || performer == nil {
		return
	}
	if !t82AdditionCountPersistsAcrossRounds && e.t82AdditionRound != e.Round {
		e.t82AdditionCounts = nil
		e.t82AdditionConsumed = nil
	}
	if e.t82AdditionCounts == nil {
		e.t82AdditionCounts = map[string]int32{}
	}
	e.t82AdditionCounts[actorKey(performer)]++
	e.t82AdditionRound = e.Round
	e.t82CheckAdditionHoldersLocked(performer.Side)
}

// t82CheckAdditionHoldersLocked 阈值判定：同侧每个「条款成立」的持有者独立累计/独立发。
func (e *CombatEngine) t82CheckAdditionHoldersLocked(side UnitSide) {
	team := e.teamForSideLocked(side)
	if len(team) == 0 {
		return
	}
	for _, pos := range combatPositions() {
		holder := team[pos]
		if holder == nil || holder.IsDead {
			continue
		}
		for _, slot := range skillFWLiveFighterSlots(holder) {
			sk := holder.Skills[slot]
			threshold, rankNeed, ok := t82AdditionRuleFor(sk)
			if !ok {
				continue
			}
			if threshold <= 0 {
				t275LogOnce("t82:addition:masked:"+itoa32(sk.OverviewID),
					"[Combat] t82 追加攻击次数被掩码（不可求值，不下发） skill=%d lv=%d", sk.OverviewID, sk.SkillLevel)
				continue
			}
			if !t82RankAtLeast(holder, rankNeed) {
				// rank 数值不在战斗快照里 ⇒ 生产恒走这里（fail-closed，不猜映射）。
				t275LogOnce("t82:addition:rank:"+itoa32(sk.OverviewID),
					"[Combat] t82 RANK%d 门不可求值（战斗快照无 rank，不下发） skill=%d lv=%d holder=%s",
					rankNeed, sk.OverviewID, sk.SkillLevel, holder.Name)
				continue
			}
			hkey := actorKey(holder)
			total := e.t82AdditionTotalForLocked(holder)
			consumed := e.t82AdditionConsumed[hkey]
			if total-consumed < threshold {
				continue
			}
			if t82AdditionTriggerConsumesThreshold {
				if e.t82AdditionConsumed == nil {
					e.t82AdditionConsumed = map[string]int32{}
				}
				e.t82AdditionConsumed[hkey] = consumed + threshold
			} else if e.t82AdditionConsumed != nil {
				e.t82AdditionConsumed[hkey] = total
			}
			e.t39QueueExtraTurnLocked(holder)
			log.Printf("[T82] 队友追加攻击达 %d 次→追加回合 holder=%s side=%s pos=%d total=%d",
				threshold, holder.Name, holder.Side, holder.Position, total)
		}
	}
}

// t82AdditionTotalForLocked 统计该持有者视角的「队友追加攻击次数」。
// U3 由 t82AdditionCountIncludesSelf 决定是否把持有者自身算进来。
func (e *CombatEngine) t82AdditionTotalForLocked(holder *CombatFighter) int32 {
	if e == nil || holder == nil {
		return 0
	}
	self := actorKey(holder)
	prefix := string(holder.Side) + "#"
	var total int32
	for k, c := range e.t82AdditionCounts {
		if !strings.HasPrefix(k, prefix) {
			continue
		}
		if !t82AdditionCountIncludesSelf && k == self {
			continue
		}
		total += c
	}
	return total
}

// ---- 只读观察（跨包探针/台账用；生产路径不调用）----

// ExportT82AdditionCountForTest 返回某单位已计「追加攻击次数」（本人作为执行者）。
func ExportT82AdditionCountForTest(e *CombatEngine, side UnitSide, pos int32) int32 {
	if e == nil {
		return 0
	}
	return e.t82AdditionCounts[actorKeyFor(side, pos)]
}

// ExportT82AdditionTotalForTest 返回某单位视角的「队友追加攻击总次数」（含 U3 口径）。
func ExportT82AdditionTotalForTest(e *CombatEngine, f *CombatFighter) int32 {
	if e == nil {
		return 0
	}
	return e.t82AdditionTotalForLocked(f)
}

// ExportT82AdditionConsumedForTest 返回某持有者已消耗的阈值次数。
func ExportT82AdditionConsumedForTest(e *CombatEngine, side UnitSide, pos int32) int32 {
	if e == nil {
		return 0
	}
	return e.t82AdditionConsumed[actorKeyFor(side, pos)]
}

// ExportT82AdditionRuleForTest 返回某技能的追加攻击条款参数（threshold, rankNeed, ok）。
func ExportT82AdditionRuleForTest(sk *CombatSkill) (int32, int32, bool) {
	return t82AdditionRuleFor(sk)
}

// ExportT82VictimDeflectClauseForTest 报告某技能文本是否命中「受击偏斜→追加回合」。
func ExportT82VictimDeflectClauseForTest(sk *CombatSkill) bool { return t82VictimDeflectExtraTurn(sk) }
