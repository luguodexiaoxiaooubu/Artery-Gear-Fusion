package combat

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
)

// t35：F7（回合结束）/F8（回合开始）剩余有证子句的**表驱动**接线。
//
// 设计原则（合同要求）：
//   - 时点用本树已建的个体回合开始/结束钩子，不用整巡或 NextRound 冒充；
//   - 每条的**数值一律从该技能自己的原文解析**（推进/击退 %、能量、概率、持续回合），
//     解析不到就不落地（记 log 一次），既不猜也不套别族比例；
//   - 状态 ID 一律走该技能 Desc2 的 ActiveBuffSpecsForSkill，不写死；
//   - 条件判定按状态/生命/资源事实，不按名字匹配；
//   - 原文未给机制承载的行（护盾量、减伤到时点、叠层上限、周期长度、破魔授予等）
//     不在本表内，逐条留给台账，不在此臆造。

type t35BTrigger int

const (
	t35BTrigSelfEnd    t35BTrigger = iota + 1 // 自身回合结束
	t35BTrigAnyEnd                            // 任意单位回合结束
	t35BTrigEnemyEnd                          // 敌方回合结束
	t35BTrigAllyEnd                           // 己方单位回合结束（15002383 窗口击退）
	t35BTrigSelfStart                         // 自身回合开始
	t35BTrigAnyStart                          // 任意单位回合开始
	t35BTrigEnemyStart                        // 敌方回合开始
)

type t35BCond int

const (
	t35BCondNone              t35BCond = iota + 1
	t35BCondEnemyAnyStun               // 任意敌方存在眩晕
	t35BCondEnemyShockAtLeast          // 敌方电击状态 ≥ N
	t35BCondEnemyShockAny              // 任意敌方存在电击状态
	t35BCondSelfNoDebuff               // 自身无减益
	t35BCondSelfHasDebuff              // 自身存在减益（15980341 第二分句）
	t35BCondAllyBelowHalf              // 有己方生命比例 < 50%
	t35BCondAllyAt1HP                  // 有己方生命值 == 1
	t35BCondNoOtherAllyAlive           // 无其他己方存活
	t35BCondCPAtLeast                  // 自身能量 ≥ N
	t35BCondCurseOnFoe                 // 任一敌方存在竖琴师诅咒
	t35BCondSelfStealth                // 自身存在隐匿
	t35BCondAllFoesCorroded            // 全部存活敌方带腐蚀（15009684）
	t35BCondSkillWindowCD              // 持有者该技能施放后 N 回合内（15002383 CD 窗口）
)

type t35BEffect int

const (
	t35BEffSelfProceed           t35BEffect = iota + 1 // 自身推进行动条
	t35BEffAllyProceed                                 // 全体己方（可含/不含自身）推进
	t35BEffEnemyKnock                                  // 全体敌方击退
	t35BEffExtraTurn                                   // 自身获得追加回合
	t35BEffAllCDDown                                   // 自身全部技能 CD -N
	t35BEffConsumeCP                                   // 消耗能量
	t35BEffStateSelf                                   // 对自身施加 Desc2 状态
	t35BEffStateRandomAlly                             // 对随机己方施加
	t35BEffStateRandomEnemy                            // 对随机敌方施加
	t35BEffStateEnemies                                // 对全体敌方施加
	t35BEffDispelRandomEnemyBuff                       // 解除随机 1 名有增益敌方角色的 1 个增益
	t35BEffStateCursedFoes                             // 对带诅咒的敌方施加 Desc2 状态
	t35BEffStateSelfAndFoes                            // 对自身及全体敌方施加 Desc2 状态
	t35BEffNextCounterMark                             // 标记下次受击必定反击（15005585）
	t35BEffReduceDebuffDuration                        // 己方全体减益持续时间 -1（15006385）
	t35BEffRemoveOwnDesc2State                         // 解除自身 Desc2 状态（15980341 第二分句）
	t35BEffDispelAllFoeBuffs                           // 解除随机 1 敌全部增益（15002484）
	t35BEffGuardOtherAllies                            // 他己方全体援护载体（15003282）
	t35BEffGuardHighestAtkAlly                         // 最高攻他己方援护载体（15003202）
	t35BEffRecordDR84                                  // 登记 15009684 腐蚀减伤窗口
	t35BEffResetHitDefStacks                           // 重置受击防御下降叠层（15910403/15600303）
)

type t35BRule struct {
	Trig   t35BTrigger
	Cond   t35BCond
	Eff    t35BEffect
	CondN  int32 // 条件阈值（电击数 / 能量）
	PerCnt bool  // 推进量按条件计数倍增（15007103「每存在1名」）
	// ConsumeAllCP 对应原文「消耗全部能量」（15006102）。单独成字段是因为该行同时有
	// 「消耗全部能量」+「进入状态」两个效果，不能靠一条 effect 表达。
	ConsumeAllCP bool
}

// t35BoundaryRules 逐 ID 规则表。键 = 技能 OverviewID，值 = 该技能回合边界子句。
// 一个 ID 只登记其原文确实存在的边界子句；表内不出现即表示「本批不实现」。
var t35BoundaryRules = map[int32]t35BRule{
	// ---- F7 回合结束 ----
	15008584:  {Trig: t35BTrigEnemyEnd, Cond: t35BCondAllyBelowHalf, Eff: t35BEffExtraTurn},
	15007103:  {Trig: t35BTrigEnemyEnd, Cond: t35BCondAllyAt1HP, Eff: t35BEffSelfProceed, PerCnt: true},
	15005985:  {Trig: t35BTrigAnyEnd, Cond: t35BCondNone, Eff: t35BEffSelfProceed},
	15910605:  {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffStateSelf},
	15005902:  {Trig: t35BTrigSelfEnd, Cond: t35BCondSelfNoDebuff, Eff: t35BEffStateSelf},
	115000005: {Trig: t35BTrigAnyEnd, Cond: t35BCondNone, Eff: t35BEffStateRandomAlly},
	// ---- F8 回合开始 ----
	15102907: {Trig: t35BTrigSelfStart, Cond: t35BCondSelfNoDebuff, Eff: t35BEffStateSelf},
	15108707: {Trig: t35BTrigSelfStart, Cond: t35BCondSelfNoDebuff, Eff: t35BEffStateSelf},
	15108807: {Trig: t35BTrigSelfStart, Cond: t35BCondSelfNoDebuff, Eff: t35BEffStateSelf},
	15003082: {Trig: t35BTrigAnyStart, Cond: t35BCondNone, Eff: t35BEffStateSelf},
	15003085: {Trig: t35BTrigAnyStart, Cond: t35BCondNone, Eff: t35BEffStateSelf},
	15600306: {Trig: t35BTrigAnyStart, Cond: t35BCondNone, Eff: t35BEffStateSelf},
	// 15006102「若自身回合开始时能量值达到 N」：**阈值以 I18n 原文为准**（100），
	// 配表 JSON 的 5 是已证降级副本。t78 裁定后 CondN 仅作兜底，实际值由 t78CPThresholdN 解析。
	15006102: {Trig: t35BTrigSelfStart, Cond: t35BCondCPAtLeast, CondN: 5, Eff: t35BEffStateSelf, ConsumeAllCP: true},
	// 【t61/F8 移交】15004482 / 15004402 的回合开始子句由 turn_start_f8_impl.go 精确实现：
	// 原表驱动行会把两条并列子句的**两个** Desc2 状态一起挂到随机敌人身上
	// （15004402 的「命中率上升」按原文是给**自己**、且以「已有目标被标记」为条件），
	// 属误绑。此处移除，避免与精确实现双挂。
	// 15008284 原文「敌方回合开始时，若敌方角色存在电击状态，则会解除随机一名有增益状态的
	// 敌方角色的 1 个增益状态」——这是**净化**子句，不是状态赋予，不能走 Desc2 状态通道。
	15008284: {Trig: t35BTrigEnemyStart, Cond: t35BCondEnemyShockAny, Eff: t35BEffDispelRandomEnemyBuff},
	15005684: {Trig: t35BTrigSelfEnd, Cond: t35BCondEnemyShockAtLeast, CondN: 3, Eff: t35BEffExtraTurn},
	// D1-07: 15980141 原文「在自身受到攻击后…每回合限 1 次」已迁至 boss_audit_fixes_20261208.go OnAttackedHit。
	// ---- t35 batch2：F7 剩余有证子句（RESIDUAL_TRIGGERS.md F7 表逐句核对） ----
	15980341: {Trig: t35BTrigEnemyEnd, Cond: t35BCondSelfNoDebuff, Eff: t35BEffStateSelf},
	15003482: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffStateRandomAlly},
	15003485: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffStateRandomAlly},
	15002684: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffStateSelfAndFoes},
	15003684: {Trig: t35BTrigEnemyEnd, Cond: t35BCondSelfStealth, Eff: t35BEffSelfProceed},
	15003686: {Trig: t35BTrigEnemyEnd, Cond: t35BCondSelfStealth, Eff: t35BEffSelfProceed},
	15005585: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffNextCounterMark},
	15006385: {Trig: t35BTrigAllyEnd, Cond: t35BCondNone, Eff: t35BEffReduceDebuffDuration},
	// ---- t84：F-70-1/3/4/5/6 有证待机制落地 ----
	15009684: {Trig: t35BTrigSelfEnd, Cond: t35BCondAllFoesCorroded, Eff: t35BEffRecordDR84},
	15002484: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffDispelAllFoeBuffs},
	15002383: {Trig: t35BTrigAllyEnd, Cond: t35BCondSkillWindowCD, Eff: t35BEffEnemyKnock},
	15003282: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffGuardOtherAllies},
	15003202: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffGuardHighestAtkAlly},
	15910403: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffResetHitDefStacks},
	15600303: {Trig: t35BTrigSelfEnd, Cond: t35BCondNone, Eff: t35BEffResetHitDefStacks},
}

// t35BRemovalRules 互补解除子句（F-36-2）：与主规则同一时点触发、条件互补、
// 效果=解除自身该技能 Desc2 状态。ID 级完成口径拆分：grant（无减益→赋予）已落地主表，
// removal（有减益→解除）在此表实现；两者条件互斥，同一事件只走一条。
// 15980341 原文第二分句「若存在减益状态，则解除自身速度上升状态」。
var t35BRemovalRules = map[int32]t35BRule{
	15980341: {Trig: t35BTrigEnemyEnd, Cond: t35BCondSelfHasDebuff, Eff: t35BEffRemoveOwnDesc2State},
}

// t35Desc2ItemFilter 边界状态施加的 Desc2 item 白名单（F8 handoff C.2 同口径，先行落地约束结束侧）。
// 只列「同一技能不同时点状态不同」的 ID；不列即不过滤。
// 15005902 两条边界子句状态不同：F7-28 结束=速度上升 50999009；F8-15 开始=暴击率上升 50999003
// （开始子句由 F8 精确实现承接，本表不再另行路由，开始侧不在此过滤）。
var t35Desc2ItemFilter = map[int32]map[int32]bool{
	15005902: {50999009: true},
}

const (
	t35CentaurValorOverviewID int32 = 15980343
	t35CentaurSpeedUpItemID   int32 = 50999009
	t35CentaurAttackUpItemID  int32 = 50999001
)

// t35CPThresholdEnvKey 15006102 能量阈值规则的显式配置键。
//
// 【t24 变更：默认开，可显式关闭】此前本函数默认**关**，理由是「冲突未裁的 ID 一律默认关」。
// t24 核清后该理由对 15006102 **不再成立**：冲突已由 t78 裁定且证据完整——I18n
// Skilloverview_lv1Desc_15006102 逐级 6/6 全写「能量值达到 100」，客户端配表
// CombatConditionData_Xls 15006102 亦为「自身能量为100点以上时」（Lua 与 JSON 一致），
// 而 config lv1Desc 的「5」是同文件已证降级副本（同行「击败敌人增加 3」亦被降级）。
// ⇒ 阈值 100 是**已证原值**，不是争议值；继续默认关等于把已证规则挡在生产默认路径外。
//
// 因此本组按用户「全部实装」授权把**这一个已证技能**的规则纳入默认路径，
// 且只影响 15006102（调用点按 overviewID 精确判定），不全局启用其它未核规则
// （同文件的 G4 破魔推条 AGF_T35_POMO_PUSH 仍默认关，其冲突**确实未裁**，边界不动）。
//
// 显式配置语义（按既有含义保留，只是默认值反转）：
//   - 未设置 / 空串            ⇒ **开**（默认路径，t24 起）
//   - 1/true/on/yes            ⇒ 开（显式开启，与原语义一致）
//   - 0/false/off/no/disable…  ⇒ **关**（显式关闭，用于回滚 / 对照）
//
// 兼容说明：t35 既有用例 `t.Setenv("AGF_T35_CP_THRESHOLD","1")` 仍为「开」，语义不变；
// 该用例同时断言「默认关时不得消耗能量」，那一段在 t24 后由
// TestSkillsBatch03Lane03Default 以**未设置 env** 的默认路径重新表述（见该用例注释）。
const t35CPThresholdEnvKey = "AGF_T35_CP_THRESHOLD"

func t35CPThresholdEnabled() bool {
	return envSwitchT35CPThreshold.enabled()
}

var (
	reT35PushPct  = regexp.MustCompile("推进[^。]*?(" + t97NumPat + ")\\s*%")
	reT35KnockPct = regexp.MustCompile("击退[^。]*?(" + t97NumPat + ")\\s*%")
	reT35CPCost   = regexp.MustCompile("消耗\\s*(" + t97NumPat + ")\\s*能量")
	reT35CDDown   = regexp.MustCompile("冷却时间?\\s*减少\\s*(" + t97NumPat + ")")
	reT35ProbPct  = regexp.MustCompile("有\\s*(" + t97NumPat + ")\\s*%\\s*的?概率")
	reT35DurTurns = regexp.MustCompile("持续\\s*(" + t97NumPat + ")\\s*回合")
)

// t35TriggerPhrase 返回规则对应的原文触发短语，用于把数值解析**限定在同一条子句内**。
//
// 反例事实（t35 实测）：15004603 lv1 原文既有「自身受到攻击时，消耗20能量值」又有
// 「自身回合结束时，消耗15能量值」；整段匹配会取到前面的 20，把回合结束子句的 15 读错。
func t35TriggerPhrase(trig t35BTrigger) string {
	switch trig {
	case t35BTrigSelfEnd, t35BTrigAnyEnd, t35BTrigEnemyEnd, t35BTrigAllyEnd:
		return "回合结束"
	case t35BTrigSelfStart, t35BTrigAnyStart, t35BTrigEnemyStart:
		return "回合开始"
	}
	return ""
}

// t35TextNumIn 在**句子**范围内解析数值：句子必须包含 mustContain，再在该句内匹配 re。
// 找不到返回 ok=false（不猜、不跨句取值）。
func t35TextNumIn(ovID, level int32, re *regexp.Regexp, mustContain string) (float64, bool) {
	for _, text := range t12SkillTexts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				if mustContain != "" && !strings.Contains(sentence, mustContain) {
					continue
				}
				m := re.FindStringSubmatch(sentence)
				if len(m) < 2 {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
				if err == nil {
					return v, true
				}
			}
		}
	}
	return 0, false
}

// t35TextNum 从技能原文解析一个数值（找不到 ok=false，不猜）。
func t35TextNum(ovID, level int32, re *regexp.Regexp) (float64, bool) {
	m, hit := t12Match(ovID, level, re)
	if !hit || len(m) < 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

// t35BoundaryHoldersLocked 返回该时点需要检查的持有者集合。
// 回合结束/开始时点是**全局广播**：任意单位的子句都可能在别人的回合边界触发，
// 因此这里返回全部存活单位，再由 trigger 判定过滤。
func (e *CombatEngine) t35BoundaryHoldersLocked() []*CombatFighter {
	out := make([]*CombatFighter, 0, 14)
	for _, pos := range combatPositions() {
		if f := e.Players[pos]; f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	for _, pos := range combatPositions() {
		if f := e.Enemies[pos]; f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	return out
}

// t35TrigMatch 判断某规则对「进入/结束回合的单位 actor」是否成立（holder 为技能持有者）。
// 「敌方回合」按持有者的对侧判定（阵营对称），不是按进入回合的是哪一方。
func t35TrigMatch(trig t35BTrigger, holder, actor *CombatFighter) bool {
	if holder == nil || actor == nil {
		return false
	}
	switch trig {
	case t35BTrigSelfEnd, t35BTrigSelfStart:
		return holder == actor
	case t35BTrigAnyEnd, t35BTrigAnyStart:
		return true
	case t35BTrigAllyEnd:
		return holder.Side == actor.Side
	case t35BTrigEnemyEnd, t35BTrigEnemyStart:
		return holder.Side != actor.Side
	}
	return false
}

// t35F7DispatchLocked / t35F8DispatchLocked 回合结束/开始分发（调用方持 e.mu）。
func (e *CombatEngine) t35BoundaryDispatchLocked(actor *CombatFighter, start bool) {
	if e == nil || actor == nil {
		return
	}
	for _, holder := range e.t35BoundaryHoldersLocked() {
		for _, sk := range holder.Skills {
			if sk == nil {
				continue
			}
			if sk.OverviewID == t35CentaurValorOverviewID {
				if !start && t35TrigMatch(t35BTrigEnemyEnd, holder, actor) {
					e.t35ApplyCentaurValorLocked(holder, sk)
				}
				continue
			}
			rule, ok := t35BoundaryRules[sk.OverviewID]
			if !ok {
				continue
			}
			isStart := rule.Trig == t35BTrigSelfStart || rule.Trig == t35BTrigAnyStart || rule.Trig == t35BTrigEnemyStart
			if isStart != start {
				continue
			}
			if !t35TrigMatch(rule.Trig, holder, actor) {
				continue
			}
			e.t35ApplyBoundaryRuleLocked(holder, sk, rule)
			// F-36-2：互补解除子句（同一时点、条件互补，如 15980341 第二分句）。
			if rrule, ok := t35BRemovalRules[sk.OverviewID]; ok {
				isStartR := rrule.Trig == t35BTrigSelfStart || rrule.Trig == t35BTrigAnyStart || rrule.Trig == t35BTrigEnemyStart
				if isStartR == start && t35TrigMatch(rrule.Trig, holder, actor) {
					e.t35ApplyBoundaryRuleLocked(holder, sk, rrule)
				}
			}
		}
	}
}

// t35ApplyCentaurValorLocked applies the two independently thresholded clauses of
// 15980343 at the same enemy-turn-end dispatch used by 15980341.
func (e *CombatEngine) t35ApplyCentaurValorLocked(holder *CombatFighter, sk *CombatSkill) {
	if e == nil || e.passivesDisabled || holder == nil || holder.IsDead || sk == nil || sk.SkillLevel != 1 {
		return
	}
	debuffCount, ok := e.t35SelfDebuffCountLocked(holder)
	if !ok {
		return
	}
	e.t35ToggleDesc2ItemLocked(holder, sk, t35CentaurSpeedUpItemID, 2, debuffCount)
	e.t35ToggleDesc2ItemLocked(holder, sk, t35CentaurAttackUpItemID, 5, debuffCount)
}

// t35SelfDebuffCountLocked is the shared "debuff state count" predicate used by
// the existing self no/has-debuff conditions and 15980343's numeric thresholds.
func (e *CombatEngine) t35SelfDebuffCountLocked(holder *CombatFighter) (int32, bool) {
	if holder == nil {
		return 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	var count int32
	for _, b := range holder.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && (cfg.Type == 2 || cfg.Type == 4) {
			count++
		}
	}
	return count, true
}

// t35ToggleDesc2ItemLocked grants the exact Desc2 item below its threshold and
// removes only that item's state at or above it. The item-to-state mapping and
// one-turn default come from ActiveBuffSpecsForSkill, matching 15980341.
func (e *CombatEngine) t35ToggleDesc2ItemLocked(holder *CombatFighter, sk *CombatSkill, itemShowID, threshold, debuffCount int32) {
	for _, spec := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if spec.ItemShowID != itemShowID {
			continue
		}
		if debuffCount >= threshold {
			e.t35RemoveOwnDesc2ItemLocked(holder, spec.StateID)
			return
		}
		probability := spec.Probability
		if probability > 0 && !e.rollActiveBuffProbabilityLocked(holder, probability, "t35:centaur:prob", 0) {
			return
		}
		duration := spec.Duration
		if duration <= 0 {
			duration = 1
		}
		e.applyStateWithResistGateLocked(holder, holder, spec.StateID, spec.Probability, duration, stateApplyOptions{
			ItemShowID:    spec.ItemShowID,
			Cause:         "t35:centaur:resist",
			LegacyHostile: spec.IsDebuff,
		})
		return
	}
	t97LogOnce("t35b-centaur-nospec:"+itoa32(sk.OverviewID)+":"+itoa32(itemShowID), "[Combat] 15980343 边界状态无 Desc2 载体，跳过")
}

func (e *CombatEngine) t35RemoveOwnDesc2ItemLocked(holder *CombatFighter, stateID int32) {
	if holder == nil || stateID == 0 || len(holder.Buffs) == 0 {
		return
	}
	e.removeFighterBuffsLocked(holder, "t35_remove_own_desc2", func(buff *CombatBuff) bool {
		return buff.StateID == stateID && buff.Duration > 0 && !isUnchangingBuffState(buff.StateID)
	})
}

// t35ApplyBoundaryRuleLocked 执行一条边界子句：条件 → 效果。
func (e *CombatEngine) t35ApplyBoundaryRuleLocked(holder *CombatFighter, sk *CombatSkill, rule t35BRule) {
	if holder == nil || sk == nil || holder.IsDead {
		return
	}
	// 来源冲突未裁的 ID 一律默认关（与 G4 破魔推条同范式）：披露冲突不等于授权激活。
	if sk.OverviewID == 15006102 && !t35CPThresholdEnabled() {
		return
	}
	cnt, met := e.t35BoundaryCondLocked(holder, sk, rule)
	if !met {
		return
	}
	phrase := t35TriggerPhrase(rule.Trig)
	// 「消耗全部能量」是与状态效果并列的第二个效果（15006102），条件已过即结算。
	if rule.ConsumeAllCP {
		holder.CP = 0
	}
	switch rule.Eff {
	case t35BEffSelfProceed:
		pct, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35PushPct, phrase)
		if !ok {
			t97LogOnce("t35b-push:"+itoa32(sk.OverviewID), "[Combat] 回合边界推条比例原文未解析，跳过")
			return
		}
		if prob, okp := t35TextNum(sk.OverviewID, sk.SkillLevel, reT35ProbPct); okp && !e.rollActiveBuffProbabilityLocked(holder, int32(prob), "t35:self-proceed:prob", 0) {
			return
		}
		step := float32(pct / 100.0)
		if rule.PerCnt {
			step *= float32(cnt)
		}
		e.addProceedingLocked(holder, step)
	case t35BEffAllyProceed:
		pct, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35PushPct, phrase)
		if !ok {
			return
		}
		allies := e.teamForSideLocked(holder.Side)
		for _, pos := range combatPositions() {
			if f := allies[pos]; f != nil && !f.IsDead {
				e.addProceedingLocked(f, float32(pct/100.0))
			}
		}
	case t35BEffEnemyKnock:
		pct, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35KnockPct, phrase)
		if !ok {
			return
		}
		for _, f := range e.t47LivingFoesLocked(holder) {
			e.addProceedingLocked(f, -float32(pct/100.0))
		}
	case t35BEffExtraTurn:
		e.t39QueueExtraTurnLocked(holder)
	case t35BEffAllCDDown:
		n := int32(1)
		if v, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35CDDown, phrase); ok && v > 0 {
			n = int32(v)
		}
		t12ReduceAllCooldownsLocked(holder, n)
	case t35BEffConsumeCP:
		if rule.ConsumeAllCP {
			holder.CP = 0
			return
		}
		n, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35CPCost, phrase)
		if !ok || n <= 0 {
			return
		}
		holder.CP -= int32(n)
		if holder.CP < 0 {
			holder.CP = 0
		}
	case t35BEffStateSelf:
		if sk != nil && sk.OverviewID == 15910605 {
			e.bossAudit15910605TurnEndLocked(holder)
			return
		}
		e.t35ApplyDesc2StatesLocked(holder, sk, []*CombatFighter{holder})
	case t35BEffStateRandomAlly:
		targets := e.t35RandomLivingAlliesLocked(holder, 1)
		e.t35ApplyDesc2StatesLocked(holder, sk, targets)
	case t35BEffStateRandomEnemy:
		targets := e.t35RandomLivingFoesLocked(holder, 1)
		e.t35ApplyDesc2StatesLocked(holder, sk, targets)
	case t35BEffStateEnemies:
		e.t35ApplyDesc2StatesLocked(holder, sk, e.t47LivingFoesLocked(holder))
	case t35BEffDispelRandomEnemyBuff:
		// 目标池 = 「有增益状态的敌方角色」，从中随机 1 名，再解除其 1 个增益
		// （targetType=1 = 解除强化，与 control_dispel.go 的口径一致）。
		pool := make([]*CombatFighter, 0, 7)
		for _, f := range e.t47LivingFoesLocked(holder) {
			if len(f.Buffs) > 0 {
				pool = append(pool, f)
			}
		}
		if len(pool) == 0 {
			return
		}
		pick := pool[e.rollUniformIndexLocked(holder, int32(len(pool)), SkillFWRollAxisTargetSelection, "t35:dispel-random-enemy-buff", "t35:boundary", 0)]
		e.removeFighterBuffsByTypeLocked(pick, 1, 1)
	// F7-2 15980151/152 保留：时点+条件（诅咒判定）已具，缺 Desc2 载体
	// （lv1Desc2=null、level1={}，配表实查），状态轴补载体后加回表行即生效。
	case t35BEffStateCursedFoes:
		var targets []*CombatFighter
		for _, f := range e.t47LivingFoesLocked(holder) {
			if t35HasItemShow(f, t35CurseItemShowID) {
				targets = append(targets, f)
			}
		}
		e.t35ApplyDesc2StatesLocked(holder, sk, targets)
	case t35BEffStateSelfAndFoes:
		targets := []*CombatFighter{holder}
		targets = append(targets, e.t47LivingFoesLocked(holder)...)
		if sk.OverviewID == 15002684 {
			// 15002684（灼热之心）Desc2 误填 50999001（攻击力上升），原版 I18n 为「对自身及全体敌方单位造成〈烧伤〉状态，持续 2 回合」。
			const burnStateID int32 = 50000351
			gate := resistGateSpec{StateID: burnStateID, ItemShowID: 50999803, Duration: 2, Probability: 100, LegacyHostile: true}
			for ti, t := range targets {
				if t == nil || t.IsDead {
					continue
				}
				if t != holder {
					switch e.stateResistBlockLocked(holder, t, gate, "t35:15002684:burn", uint16(ti)) {
					case resistBlockedFixed:
						e.queueBuffEffectLocked(buffEffectWire{Side: string(t.Side), Pos: t.Position, EffectID: PseudoBuffEffectResist})
						continue
					case resistBlockedEffectHit:
						continue
					}
				}
				bs := BuffSpecFromConfig(burnStateID, 2).WithSourceAtkSnapshot(holder.EffectiveAtk())
				bs.IsDebuff = true
				e.applyBuffLocked(t.Side, t.Position, bs)
			}
			break
		}
		e.t35ApplyDesc2StatesLocked(holder, sk, targets)
	case t35BEffNextCounterMark:
		holder.T35ForceCounterOnce = true
	case t35BEffReduceDebuffDuration:
		mgr := config.GetConfigManager()
		if mgr == nil {
			return
		}
		allies := e.teamForSideLocked(holder.Side)
		for _, pos := range combatPositions() {
			f := allies[pos]
			if f == nil || f.IsDead {
				continue
			}
			e.removeFighterBuffsLocked(f, "t35_shorten_debuff", func(b *CombatBuff) bool {
				if b.Duration > 0 {
					if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && (cfg.Type == 2 || cfg.Type == 4) {
						b.Duration--
						// A finite status reaching zero expires; zero on a retained
						// instance would instead mean permanent to the consumers.
						return b.Duration == 0
					}
				}
				return false
			})
		}
	case t35BEffRemoveOwnDesc2State:
		e.t35RemoveOwnDesc2StatesLocked(holder, sk)
	case t35BEffDispelAllFoeBuffs:
		// F-70-3 15002484 前半「解除随机 1 个敌方目标的全部增益状态」：目标池与
		// 15008284 同口径（有 buff 的存活敌方），count<=0 即 removeAll 全解
		// （control_dispel.go removeAll := count <= 0）；targetType=1 只解增益，
		// 减益/标记/永久实例天然保留。驱散路径无抵抗门，「无视抵抗」对前半天然成立；
		// 后半状态无 Desc2/无可识别载体（lv1Passive 仅无 mods 标记），不臆造。
		pool := make([]*CombatFighter, 0, 7)
		for _, f := range e.t47LivingFoesLocked(holder) {
			if len(f.Buffs) > 0 {
				pool = append(pool, f)
			}
		}
		if len(pool) == 0 {
			return
		}
		pick := pool[e.rollUniformIndexLocked(holder, int32(len(pool)), SkillFWRollAxisTargetSelection, "t35:dispel-all-foe-buffs", "t35:boundary", 0)]
		e.removeFighterBuffsByTypeLocked(pick, 1, 0)
	case t35BEffGuardOtherAllies:
		// F-70-6 15003282「自己回合结束时，赋予自身 1 次保护状态，为下 1 次受到攻击的
		// 非自身友方目标提供援护」：引擎援护载体是受击者身上的 guard 族状态
		// （t85ShareDamageLocked + guardShareDamageLocked，只认受击者 buff），
		// 「赋予自身」按字面挂持有者则无人被覆盖，意图是覆盖他人；下 1 受击者授予时
		// 未知，故挂全部其他存活己方（Source=持有者，Duration=0 无时间界 + 单次标；
		// 「下 1 次」计数由分担侧按标消费移除，t91 已建）。
		e.t35GrantGuardLocked(holder, sk, false)
	case t35BEffGuardHighestAtkAlly:
		// F-70-6 15003202 后半「自己回合结束时，获得 1 次保护，仅对攻击力最高的
		// 其他己方战姬生效」：覆盖对象唯一（最高攻击他己方），挂其一人
		// （Source=持有者安迪，Duration=0 无时间界 + 单次标，分担侧按标消费，t91 已建）。
		e.t35GrantGuardLocked(holder, sk, true)
	case t35BEffRecordDR84:
		// F-70-1 15009684 后半「赋予自身 25% 伤害减免，直到下个自己回合开始」：
		// 减伤比与窗口登记在此（25% 文本解析，不写死）；消费在伤害链
		// （engine_skill t84 分支，×(1-pct)，最低 1，与 t98 同乘算区）。
		e.t84RecordDRLocked(holder, sk)
	case t35BEffResetHitDefStacks:
		// F-70-5 15910403/15600303「自身的回合结束时重置」：移除持有者身上本技能
		// Desc2 防御下降族（50999202）自源有时长实例；防御上升族（15600303 的
		// 50999102）与他源/永久实例保留。叠层登记需命中侧钩子（未建，见台账）。
		e.t35ResetHitDefStacksLocked(holder, sk)
	}
}

// t35RemoveOwnDesc2StatesLocked 解除持有者身上该技能 Desc2 表对应的状态实例（F-36-2）。
//
// 状态 ID 走 Desc2 解析 + t35Desc2ItemFilter（与赋予侧同源，不写死）；只移除有时长
// （Duration>0）的实例，不可解除状态（isUnchangingBuffState）保留；护盾联动重算与
// 驱散核心（removeFighterBuffsInternal）同口径；移除本身不另下发 wire（同驱散非盾移除）。
func (e *CombatEngine) t35RemoveOwnDesc2StatesLocked(holder *CombatFighter, sk *CombatSkill) {
	if holder == nil || sk == nil || len(holder.Buffs) == 0 {
		return
	}
	specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
	if allow, ok := t35Desc2ItemFilter[sk.OverviewID]; ok && len(allow) > 0 {
		filtered := make([]ActiveBuffSpec, 0, len(specs))
		for _, sp := range specs {
			if allow[sp.ItemShowID] {
				filtered = append(filtered, sp)
			}
		}
		specs = filtered
	}
	if len(specs) == 0 {
		t97LogOnce("t35b-rmnospec:"+itoa32(sk.OverviewID), "[Combat] 边界解除子句无 Desc2 状态表，跳过")
		return
	}
	want := make(map[int32]bool, len(specs))
	for _, sp := range specs {
		want[sp.StateID] = true
	}
	kept := make([]*CombatBuff, 0, len(holder.Buffs))
	shieldRemoved := false
	e.existingBuffStateLocked().discardBuffsIntoLocked(holder, kept, func(b *CombatBuff) bool {
		if b == nil {
			return true
		}
		if !want[b.StateID] || b.Duration <= 0 || isUnchangingBuffState(b.StateID) {
			return false
		}
		if isShieldBuffState(b.StateID) {
			shieldRemoved = true
		}
		return true
	})
	if shieldRemoved && e != nil {
		e.syncShieldAfterBuffLossLocked(holder)
	}
}

// t84ProtectOnceLabel 单次援护实例标记（F-70-6「下 1 次」计数载体）：授予时打标，
// 真实分担后由分担侧按标移除（t85ShareDamageLocked/guardShareDamageLocked）。
// 仅本授予产生的实例带标，其他技能的同族状态行为不变。Label 不进数值口径。
const t84ProtectOnceLabel = "t84:protect-once"

// t35GrantGuardLocked 15003282/15003202 的援护载体授予（F-70-6）：状态走本技能 Desc2
// （50999507→50999028，inf=5053，被 t85ShareDamageLocked 与 guardShareDamageLocked
// 双重消费：受击者 20% 由施加者承担）。highestOnly=true 只挂攻击力最高的其他存活己方
// （15003202），否则挂全部其他存活己方（15003282，受击者授予时未知）。Source=持有者。
// 时长：原文无时长句，不借 dur1 冒充「1 次」——实例 Duration=0（无时间界，tick/驱散天然
// 保留），「下 1 次」计数由分担侧按 t84ProtectOnceLabel 消费移除实现（F-85-2 关闭项）；
// 覆盖上限天然为单次（每次分担即移除），不是无限多hit 保护。无其他存活己方时空操作。
// 概率：原文无概率门，按文本绝对口径无条件授予（15003202 spec.Probability=10 系防御句
// 误读，非授予概率，不改生产 probabilityRoller）。
func (e *CombatEngine) t35GrantGuardLocked(holder *CombatFighter, sk *CombatSkill, highestOnly bool) {
	if e == nil || holder == nil || sk == nil || holder.IsDead {
		return
	}
	specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
	if len(specs) == 0 {
		t97LogOnce("t35b-guardnospec:"+itoa32(sk.OverviewID), "[Combat] 援护授予无 Desc2 状态表，跳过")
		return
	}
	allies := e.teamForSideLocked(holder.Side)
	type cand struct {
		f   *CombatFighter
		atk int32
	}
	pool := make([]cand, 0, 7)
	for _, pos := range combatPositions() {
		f := allies[pos]
		if f == nil || f.IsDead || f == holder {
			continue
		}
		pool = append(pool, cand{f: f, atk: f.EffectiveAtk()})
	}
	if len(pool) == 0 {
		return
	}
	targets := make([]*CombatFighter, 0, len(pool))
	if highestOnly {
		best := pool[0]
		for _, c := range pool[1:] {
			// 并列取站位小者（确定性；原文未定并列，见台账）。
			if c.atk > best.atk {
				best = c
			}
		}
		targets = append(targets, best.f)
	} else {
		for _, c := range pool {
			targets = append(targets, c.f)
		}
	}
	for _, spec := range specs {
		// 不掷 spec.Probability：两技能授予句均无概率门；实测 15003202 spec.Probability=10
		// 恰为防御句“增加 10%”被概率解析器误读（parseActiveProbabilities 按 % 抓数），
		// 非配表授予概率。按文本绝对口径无条件授予，不改生产 probabilityRoller。
		for _, t := range targets {
			if t == nil || t.IsDead {
				continue
			}
			// 施加者记名走 BuffSpec 源坐标（援护分担按 buff 来源定位保护者）；
			// 不事后改写目标既有实例，避免误改他人来源的同状态。
			bs := BuffSpecFromConfig(spec.StateID, 0)
			bs.Label = t84ProtectOnceLabel
			bs.SourceSide = holder.Side
			bs.SourcePos = holder.Position
			e.applyBuffLocked(t.Side, t.Position, bs)
		}
	}
}

// t35HitDefStackSkills 受击叠层技能（F-70-5）：15910403/15600303。
var t35HitDefStackSkills = []int32{15910403, 15600303}

// t35RegisterHitDefStacksLocked 每次受击后登记防御下降叠层（F-70-5 前半，F-85-1 关闭项）：
// 受击者持有上表技能（合法等级，以持有者实际技能等级解析）时，按本技能本等级 Desc2
// 防御下降族（50999202）授予自源实例（Source=受击者自身，与重置侧同源约束；目标=受击者）。
// 时长取解析 spec.Duration（文本无时长时解析器 fail-open 为 1，与全边界授予同口径，见台账）；
// 同状态重复受击只刷新（applyBuffLocked 同源同态刷新语义），不做数值叠加——层数/每层降幅
// 无原文数值，不编造；防御下降的消费走既有 EffectiveDef（方向真实，数值恢复不计入：
// 施加的是配表态自身 mods，其作为“每次受击下降量”的充分性未证）。调用方持 e.mu
// （t12OnHitTriggersLocked 内，E→D 之后的新 S 族，顺序固定可复现）。
func (e *CombatEngine) t35RegisterHitDefStacksLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || attacker == nil || victim.IsDead {
		return
	}
	for _, ovID := range t35HitDefStackSkills {
		sk := t12SkillByOverview(victim, ovID)
		if sk == nil {
			continue
		}
		for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
			if sp.ItemShowID != t35DefDownItemShowID {
				continue
			}
			bs := BuffSpecFromConfig(sp.StateID, 1)
			if sp.Duration > 0 {
				bs.Duration = sp.Duration
			}
			bs.SourceSide = victim.Side
			bs.SourcePos = victim.Position
			e.applyBuffLocked(victim.Side, victim.Position, bs)
		}
	}
}

// reT35DRPct 解析「N% 伤害减免」减伤比（15009684：25%，文本解析，不写死）。
var reT35DRPct = regexp.MustCompile("(\\d+(?:\\.\\d+)?)\\s*%\\s*伤害减免")

// t84DRKey 15009684 减伤窗口记录键：当前战斗引擎内的持有者坐标（随 CombatEngine 生命周期回收）。
type t84DRKey struct {
	side UnitSide
	pos  int32
}

type t84DRRec struct {
	grantRound  int32
	pctPermille int32
}

type t84DREngineState struct {
	mu    sync.Mutex
	table map[t84DRKey]t84DRRec
}

func (e *CombatEngine) t84DRStateForEngine() *t84DREngineState {
	if e == nil {
		return nil
	}
	if st := e.t84DRState.Load(); st != nil {
		return st
	}
	st := &t84DREngineState{
		table: make(map[t84DRKey]t84DRRec),
	}
	if e.t84DRState.CompareAndSwap(nil, st) {
		return st
	}
	return e.t84DRState.Load()
}

// t84RecordDRLocked 登记 15009684 腐蚀减伤窗口（F-70-1）：减伤比从本技能本等级原文解析
// （解析失败记 log 一次且不登记，不猜）；窗口起点=当前 e.Round。调用方持 e.mu。
func (e *CombatEngine) t84RecordDRLocked(holder *CombatFighter, sk *CombatSkill) {
	if e == nil || holder == nil || sk == nil || holder.IsDead {
		return
	}
	pct, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35DRPct, "")
	if !ok || pct <= 0 || pct >= 100 {
		t97LogOnce("t84-drpct:"+itoa32(sk.OverviewID), "[Combat] 15009684 减伤比原文未解析，跳过登记")
		return
	}
	st := e.t84DRStateForEngine()
	st.mu.Lock()
	st.table[t84DRKey{side: holder.Side, pos: holder.Position}] = t84DRRec{
		grantRound:  e.Round,
		pctPermille: int32(pct * 10),
	}
	st.mu.Unlock()
}

// t84DR84ActiveLocked 15009684 减伤窗口是否对目标生效（F-70-1，伤害链消费）：
// 同轮（授予轮剩余阶段）恒有效；次轮仅持有者本轮未行动前有效（=下个自己回合开始到期）；
// 更晚轮次删记录回 false。同轮额外追加回合启动属理论边际（记录无法区分同轮二次启动，
// 见台账），不按到期处理。调用方持 e.mu；表锁另取。
func (e *CombatEngine) t84DR84ActiveLocked(target *CombatFighter) (int32, bool) {
	if e == nil || target == nil || target.IsDead {
		return 0, false
	}
	st := e.t84DRState.Load()
	if st == nil {
		return 0, false
	}
	key := t84DRKey{side: target.Side, pos: target.Position}
	st.mu.Lock()
	rec, ok := st.table[key]
	if !ok {
		st.mu.Unlock()
		return 0, false
	}
	if e.Round < rec.grantRound || e.Round > rec.grantRound+1 {
		delete(st.table, key)
		st.mu.Unlock()
		return 0, false
	}
	if e.Round == rec.grantRound+1 && e.actedThisRound[actorKey(target)] {
		delete(st.table, key)
		st.mu.Unlock()
		return 0, false
	}
	st.mu.Unlock()
	return rec.pctPermille, true
}

// t84ClearDRTableForTest 保留供既有测试调用兼容；减伤窗口现已挂在各 CombatEngine 实例上，
// 不同战斗实例天然隔离且随引擎 GC 回收，无需清理全局表。
func t84ClearDRTableForTest() {}

// reT84DefUpPct 解析「防御力增加 N%」（15003202：lv1-6 为 10/11/12/14/16/20，文本解析）。
var reT84DefUpPct = regexp.MustCompile("防御力增加\\s*(" + t97NumPat + ")\\s*%")

// t84AndyDefBonusPct 持有者 15003202 技能等级对应的防御提升百分比（F-70-6，文本解析）。
// 无该技能或解析失败返回 ok=false（不猜，不断言默认 10%。调用方 EffectiveDef。
func t84AndyDefBonusPct(f *CombatFighter) (float64, bool) {
	if f == nil {
		return 0, false
	}
	for _, sk := range f.Skills {
		if sk == nil || sk.OverviewID != 15003202 {
			continue
		}
		if pct, ok := t35TextNum(sk.OverviewID, sk.SkillLevel, reT84DefUpPct); ok && pct > 0 && pct < 100 {
			return pct, true
		}
		return 0, false
	}
	return 0, false
}

// t35ResetHitDefStacksLocked 重置持有者身上本技能 Desc2 防御下降族（50999202）
// 自源有时长实例（F-70-5：15910403/15600303「自身的回合结束时重置」）。防御上升族
// （15600303 的 50999102 授予）、他源/永久/不可解除实例一律保留。叠层登记由命中侧
// t35RegisterHitDefStacksLocked 实现（t12OnHitTriggersLocked 内，t91 已建）；
// 本函数实现重置半；调用方持 e.mu。
func (e *CombatEngine) t35ResetHitDefStacksLocked(holder *CombatFighter, sk *CombatSkill) {
	if holder == nil || sk == nil || len(holder.Buffs) == 0 {
		return
	}
	specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
	want := make(map[int32]bool, len(specs))
	for _, sp := range specs {
		if sp.ItemShowID == t35DefDownItemShowID {
			want[sp.StateID] = true
		}
	}
	if len(want) == 0 {
		t97LogOnce("t35b-nostack:"+itoa32(sk.OverviewID), "[Combat] 重置子句无防御下降族 Desc2 状态，跳过")
		return
	}
	// 注意：此处不查 isUnchangingBuffState。本技能 Desc2 防御下降族（如 150902624）
	// 配表 bsType=0，按通用驱散口径属“不可解除”；但「自身的回合结束时重置”是文本明令的
	// 该机制自身生命周期（非外部驱散），且约束到自源+本技能 Desc2+有时长三重范围内。
	// 前例：t85 冰凝 1109 满层转眩晕同样无条件移除触发状态。永久实例仍保留。
	e.removeFighterBuffsLocked(holder, "t35_reset_hit_def_stacks", func(b *CombatBuff) bool {
		return want[b.StateID] && b.Duration > 0 && b.SourceSide == holder.Side && b.SourcePos == holder.Position
	})
}

// t35BoundaryCondLocked 求值条件；cnt 用于「每存在 1 名」型推进量与阈值比较。
func (e *CombatEngine) t35BoundaryCondLocked(holder *CombatFighter, sk *CombatSkill, rule t35BRule) (int32, bool) {
	switch rule.Cond {
	case t35BCondNone:
		return 0, true
	case t35BCondSelfNoDebuff:
		count, ok := e.t35SelfDebuffCountLocked(holder)
		return 0, ok && count == 0
	case t35BCondSelfHasDebuff:
		count, ok := e.t35SelfDebuffCountLocked(holder)
		return min(count, 1), ok && count > 0
	case t35BCondEnemyAnyStun:
		for _, f := range e.t47LivingFoesLocked(holder) {
			if t35HasState(f, t35StunStateID) {
				return 1, true
			}
		}
		return 0, false
	case t35BCondEnemyShockAny:
		for _, f := range e.t47LivingFoesLocked(holder) {
			if t35HasState(f, t35ShockStateID) {
				return 1, true
			}
		}
		return 0, false
	case t35BCondEnemyShockAtLeast:
		// 原文「存在 N 个以上的电击状态」数的是**状态个数**，不是带该状态的单位数。
		n := int32(0)
		for _, f := range e.t47LivingFoesLocked(holder) {
			for _, b := range f.Buffs {
				if b != nil && b.Duration > 0 && b.StateID == t35ShockStateID {
					n++
				}
			}
		}
		return n, n >= rule.CondN
	case t35BCondAllyBelowHalf:
		allies := e.teamForSideLocked(holder.Side)
		for _, pos := range combatPositions() {
			f := allies[pos]
			if f == nil || f.IsDead || f.MaxHP <= 0 {
				continue
			}
			if int64(f.HP)*2 < int64(f.MaxHP) {
				return 1, true
			}
		}
		return 0, false
	case t35BCondAllyAt1HP:
		n := int32(0)
		allies := e.teamForSideLocked(holder.Side)
		for _, pos := range combatPositions() {
			if f := allies[pos]; f != nil && !f.IsDead && f.HP == 1 {
				n++
			}
		}
		return n, n > 0
	case t35BCondNoOtherAllyAlive:
		allies := e.teamForSideLocked(holder.Side)
		for _, pos := range combatPositions() {
			if f := allies[pos]; f != nil && f != holder && !f.IsDead {
				return 0, false
			}
		}
		return 1, true
	case t35BCondCPAtLeast:
		need := rule.CondN
		if rule.ConsumeAllCP && sk != nil {
			// 15006102 族（「消耗全部能量」同行）：阈值读 I18n 原文，回落配表值。
			need = t78CPThresholdN(sk.OverviewID, sk.SkillLevel, need)
		}
		return holder.CP, holder.CP >= need
	case t35BCondCurseOnFoe:
		for _, f := range e.t47LivingFoesLocked(holder) {
			if t35HasItemShow(f, t35CurseItemShowID) {
				return 1, true
			}
		}
		return 0, false
	case t35BCondSelfStealth:
		if t35HasItemShow(holder, t35HiddenItemShowID) {
			return 1, true
		}
		return 0, false
	case t35BCondAllFoesCorroded:
		// F-70-1 15009684「若敌方全体目标都存在腐蚀状态」：存活敌方非空且人人带腐蚀族状态。
		foes := e.t47LivingFoesLocked(holder)
		if len(foes) == 0 {
			return 0, false
		}
		for _, f := range foes {
			if corrosionStackCount(f) == 0 {
				return 0, false
			}
		}
		return int32(len(foes)), true
	case t35BCondSkillWindowCD:
		// F-70-4 15002383「本技能使用后的 2 回合中」：施放后 CurrentCD=Cooldown
		// （自己回合开始 -1，TickCooldowns）；已用回合数
		// elapsed=Cooldown-CurrentCD，0<=elapsed<=2 为窗内。未用过/已转完
		// （CurrentCD=0）elapsed 越界，自然窗外，不另设标记。
		if sk == nil || sk.Cooldown < 0 {
			return 0, false
		}
		elapsed := sk.Cooldown - sk.CurrentCD
		if elapsed < 0 || elapsed > 2 {
			return 0, false
		}
		if elapsed != 0 && sk.CurrentCD <= 0 {
			return 0, false
		}
		return elapsed, true
	}
	return 0, false
}

// t35ShockStateID 电击：BuffstateData 50000331（buffItemShow=50999802、bsIcon=debuff_electric）。
const t35ShockStateID int32 = 50000331

// t35CurseItemShowID 竖琴师的诅咒：BuffstateData buffItemShow=50999901 家族
// （150100602/150980106/150980112，bsIcon=debuff_harpcurse，Type=2，配表实查）。
const t35CurseItemShowID int32 = 50999901

// t35HiddenItemShowID 隐匿：BuffstateData buffItemShow=50999505 家族（bsIcon=buff_hidden，配表实查）。
const t35HiddenItemShowID int32 = 50999505

// t35DefDownItemShowID 防御下降：BuffstateData buffItemShow=50999202 家族
// （50000033-48/50999049/50999060/50001210，Type=2，bsIcon=debuff_defdown，配表实查）。
const t35DefDownItemShowID int32 = 50999202

// t35HasItemShow 判定单位身上是否存在指定 buffItemShow 家族的状态（Duration>0）。
// 条件按「状态事实」判定，不按名字匹配；配表无 GetConfigManager 时按不成立处理（不冒进）。
func t35HasItemShow(f *CombatFighter, itemShow int32) bool {
	if f == nil || f.IsDead {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && cfg.ItemShow == itemShow {
			return true
		}
	}
	return false
}

// t35ApplyDesc2StatesLocked 按该技能的 Desc2 状态表对目标施加状态。
// 概率/回合数：原文有则按原文，否则按 spec；两者都没有则用 1 回合并 log 一次（不静默 0）。
func (e *CombatEngine) t35ApplyDesc2StatesLocked(holder *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if holder == nil || sk == nil || len(targets) == 0 {
		return
	}
	specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
	if allow, ok := t35Desc2ItemFilter[sk.OverviewID]; ok && len(allow) > 0 {
		filtered := make([]ActiveBuffSpec, 0, len(specs))
		for _, sp := range specs {
			if allow[sp.ItemShowID] {
				filtered = append(filtered, sp)
			}
		}
		specs = filtered
	}
	if len(specs) == 0 {
		t97LogOnce("t35b-nospec:"+itoa32(sk.OverviewID), "[Combat] 回合边界状态子句无 Desc2 状态表，跳过")
		return
	}
	// 概率/回合数同样限定在该技能自己的句子里（避免把相邻子句的数字读进来）。
	probText, hasProb := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35ProbPct, "")
	durText, hasDur := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT35DurTurns, "")
	for si, spec := range specs {
		prob := spec.Probability
		if hasProb {
			prob = int32(probText)
		}
		if prob > 0 && !e.rollActiveBuffProbabilityLocked(holder, prob, "t35:desc2-states:prob", uint16(si)) {
			continue
		}
		dur := spec.Duration
		if hasDur {
			dur = int32(durText)
		}
		if dur <= 0 {
			dur = 1
		}
		for ti, t := range targets {
			if t == nil || t.IsDead {
				continue
			}
			e.applyStateWithResistGateLocked(holder, t, spec.StateID, prob, dur, stateApplyOptions{
				ItemShowID:    spec.ItemShowID,
				Cause:         "t35:desc2-states:resist",
				Ordinal:       uint16(si*16 + ti),
				LegacyHostile: spec.IsDebuff,
			})
		}
	}
}

// t35RandomLivingAlliesLocked / t35RandomLivingFoesLocked 原文「随机 N 名」。
func (e *CombatEngine) t35RandomLivingAlliesLocked(holder *CombatFighter, n int) []*CombatFighter {
	allies := e.teamForSideLocked(holder.Side)
	return e.t35PickRandomLocked(allies, n, holder, "t35:random-allies")
}

func (e *CombatEngine) t35RandomLivingFoesLocked(holder *CombatFighter, n int) []*CombatFighter {
	return e.t35PickRandomLocked(e.t47FoesTableLocked(holder), n, nil, "t35:random-foes")
}

// t47FoesTableLocked 返回持有者的对侧站位表（阵营对称，与 teamForSideLocked 同口径）。
func (e *CombatEngine) t47FoesTableLocked(holder *CombatFighter) map[int32]*CombatFighter {
	return e.foesTableLocked(holder)
}

// t35PickRandomLocked 从站位表里经 battle RNG 随机取 n 个存活单位（不含 exclude）。
func (e *CombatEngine) t35PickRandomLocked(table map[int32]*CombatFighter, n int, exclude *CombatFighter, cause string) []*CombatFighter {
	pool := make([]*CombatFighter, 0, len(table))
	for _, pos := range combatPositions() {
		f := table[pos]
		if f == nil || f.IsDead || f == exclude {
			continue
		}
		pool = append(pool, f)
	}
	if len(pool) == 0 || n <= 0 {
		return nil
	}
	return e.chooseRandomFightersLocked(pool, int32(n), cause, "t35:pick-random")
}
