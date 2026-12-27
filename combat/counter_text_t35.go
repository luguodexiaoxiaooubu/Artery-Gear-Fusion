package combat

// t35/D3：文本驱动的「概率反击」消费者。
//
// **本文件只补 B/C 两族；A 族由 t12 reT12OnHitCounter 覆盖（正则可命中同一措辞），本文件不再实现。**
//
// 分族归属（t87 按 t37 findings 固化）：
//   B 「友军受到攻击时，自身有 N% 概率反击」（无号位）    —— 15003584 族（7 格）   ⇒ 本文件
//   C 「自身受到攻击时有 N% 概率使其他己方目标反击」       —— 15003985 族（1 格）   ⇒ 本文件
//   A 「被攻击时有 N% 概率反击敌方」                      —— 15005502 族（6 格）   ⇒ **不在此实现**
//
// A 族为什么删：t12 族 D（trigger_death_t12.go 的 reT12OnHitCounter）的正则**能命中同一措辞**，
// 两处都实现会让同一次受击入队两段反击（t35 第一版实测阶段序列 [3 3 4]）。删除后由 t12 唯一承担。
// **双反击风险登记（保留）**：若将来改动 t12 的 A 族正则或它的门控（t67SkillNoCounter / 属性反击），
// 必须回来复核 15005502 这类单位是否仍只有一段反击；本文件的 t35CounterQueuedFor 只在该单位
// 已经有 Stageparam==3 段时让位，不能替 t12 兜底"是否该发"。
//
// t296（attacked_events_t296.go:27-30）另行覆盖（本文件不重复）：
//   · 「受到攻击时，若自身存在防御力上升状态，则有 N% 概率进行反击」
//   · 「己方 N 号位的友军受到攻击时，自身有 N% 概率反击」+ 低血提升分支（见 t35CounterPosQualMark）
//   · 「自身反击时将使用「X」进行反击」（具名，依赖名称映射，D4 unknown ⇒ 缺载体时不反击）
//
// 伤害口径沿用引擎既有的最小推断（t60 文件头：「伤害取反击者普攻同源单次伤害」）：
// 原文只给概率，没给伤害公式；因此用 singleHitDamageLocked(反击者, 攻击者, 反击者攻击力, 1.0)
// 与 t60QueueCounterLocked 完全同源，不自造倍率，也不递归触发新的反击。

import (
	"regexp"
	"strings"
)

var (
	// B：友军被打时自身反击，原文不写号位。
	// （A 族「被攻击时有 N% 概率反击敌方」不在此列：归 t12 reT12OnHitCounter，见文件头。）
	reT35CounterAllyAttacked = regexp.MustCompile("友军受到攻击时[，,]?\\s*自身有\\s*(\\d+)\\s*%\\s*概率\\s*反击")
	// C：自身被打时让**其他**己方目标反击。
	reT35CounterOtherAlly = regexp.MustCompile("自身受到攻击时[，,]?\\s*有\\s*(\\d+)\\s*%\\s*概率\\s*使其他己方目标\\s*反击")
)

// t35CounterPosQualMark 是「号位限定」的判别标记。
//
// t70 取证：t296（attacked_events_t296.go:27-30 的注释与实现）已经覆盖
// 「己方 N 号位的友军受到攻击时，自身有 N% 概率反击」以及其后的
// 「若其受到攻击后生命比例低于 X%，则使进行反击的概率提升至 Y%」分支。
// 该措辞**结构上也能被 B 族正则命中**（"友军受到攻击时，自身有 N% 概率反击" 是它的子串），
// 若本通道也认，就会对同一单位产生第二段反击（t35CounterQueuedFor 只能挡住后半段，
// 谁先入队取决于调用顺序，不能靠它保证一对一）。因此这里显式把带号位的分句让给 t296。
const t35CounterPosQualMark = "号位"

// t35TextRateAllyAttackedIn 是 B 族专用取率：跳过带「号位」限定的分句（归 t296），
// 其余口径与 t35TextRateIn 完全一致（未掩码、当级精确、掩码即不发）。
func t35TextRateAllyAttackedIn(ov, lv int32) (int32, bool) {
	for _, clause := range t35EnergyTexts(ov, lv) {
		if strings.Contains(clause, t35CounterPosQualMark) {
			continue
		}
		m := reT35CounterAllyAttacked.FindStringSubmatch(clause)
		if m == nil {
			continue
		}
		v, okv := t35LeadingInt(m[1])
		if !okv || v <= 0 || v > 100 {
			return 0, false
		}
		return v, true
	}
	return 0, false
}

// t35CounterRoll 概率掷骰（默认走生产 t52Roll；测试用 SetCounterRollForTest 固定/回滚）。
var t35CounterRoll = t52Roll

// SetCounterRollForTest 注入确定性反击骰子，返回恢复函数（defer 调用）。
func SetCounterRollForTest(fn func(int32) bool) func() {
	old := t35CounterRoll
	if fn == nil {
		t35CounterRoll = t52Roll
	} else {
		t35CounterRoll = fn
	}
	return func() { t35CounterRoll = old }
}

// t35TextRateIn 在**未掩码、当级精确**原文（t35EnergyTexts 的分句结果）里取概率。
//
// 不能用 t12Match：它读的是 ActiveDescFor（展示通道），数字会被掩成 ＿，
// 「有25%概率反击」在那里匹配不到——这正是这三族长期无消费者的表现之一。
// 掩码/缺失（没有数值）一律返回 ok=false：不掷骰、不发效果。
func t35TextRateIn(ov, lv int32, re *regexp.Regexp) (int32, bool) {
	for _, clause := range t35EnergyTexts(ov, lv) {
		m := re.FindStringSubmatch(clause)
		if m == nil {
			continue
		}
		v, okv := t35LeadingInt(m[1])
		if !okv || v <= 0 || v > 100 {
			return 0, false
		}
		return v, true
	}
	return 0, false
}

// t35CounterQueuedFor 该单位在**本次施放**的队列里是否已经有反击段（Stageparam=3）。
//
// 用途是防双反击：15005502 这类单位可能同时满足「属性反击（Counter>0，t60）」与
// 「原文概率反击」，两条都掷中就会出现两段反击。原文只有一次反击，故先入队者优先，
// 后来的文本通道让位（既不吞掉既有通道，也不重复结算）。
func t35CounterQueuedFor(e *CombatEngine, f *CombatFighter) bool {
	if e == nil || f == nil {
		return false
	}
	for i := range e.t60Actions {
		a := e.t60Actions[i]
		if a.Stageparam == 3 && a.actorOwner == f && a.reviveSeq == f.reviveSeq && a.ActorSide == f.Side && a.ActorPos == f.Position {
			return true
		}
	}
	return false
}

// t35QueueTextCounterLocked 用「普攻同源单次伤害」发起一次 Stageparam=3 反击。
// 与 t60QueueCounterLocked 同一队列/同一伤害口径，只是触发源是原文概率而不是 Counter 属性。
func (e *CombatEngine) t35QueueTextCounterLocked(counterUnit, attacker *CombatFighter) bool {
	if e == nil || counterUnit == nil || attacker == nil {
		return false
	}
	if counterUnit.IsDead || attacker.IsDead || counterUnit.Side == attacker.Side {
		return false
	}
	if IsFighterStunned(counterUnit) || fighterHasSkillLock(counterUnit) {
		return false
	}
	if t35CounterQueuedFor(e, counterUnit) {
		return false
	}
	e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam:       3,
		Actor:            counterUnit,
		Target:           attacker,
		Skill:            t60UsableBasicSkill(counterUnit),
		Rate:             1.0,
		Kind:             oathAttackCounter,
		NotifySpecialHit: true,
	})
	e.T35TextCounterCount++
	return true
}

// t35OnAttackedCounterLocked 受击链的文本概率反击入口。
//
// victim = 本次被打到的单位；attacker = 出手方。三类规则各自的持有者不同：
//
//	A 持有者 = victim 本人（自身被攻击）；
//	B 持有者 = victim 的**其他**友军（友军被打，自身反击）；
//	C 持有者 = victim 本人，但**反击者是其他友军**。
//
// 骰子只在规则命中时掷，掷序固定为 A → B（位置升序）→ C，便于用例逐条断言。
func (e *CombatEngine) t35OnAttackedCounterLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead {
		return
	}
	if victim.Side == attacker.Side {
		return
	}
	// A 族（「被攻击时有 N% 概率反击」，15005502 等 6 格）不在此实现：
	// t12 族 D（trigger_death_t12.go:95 reT12OnHitCounter）已覆盖同一措辞，
	// 再写一遍就是双反击。本文件只补 t12/t296 都没覆盖的 B、C 两族。
	// B/C：遍历 victim 的存活友军（持有者视角）。
	for _, holder := range e.t296AliveAllies(victim, true) {
		for _, slot := range t114SortedSlots(holder) {
			sk := holder.Skills[slot]
			if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
				continue
			}
			if p, ok := t35TextRateAllyAttackedIn(sk.OverviewID, sk.SkillLevel); ok {
				if e.rollT35CounterPercentLocked(holder, p, "t35:counter:ally:"+itoa32(sk.OverviewID), uint16(holder.Position)) {
					if e.t35QueueTextCounterLocked(holder, attacker) {
						t275LogOnce("t35:counter:ally:"+itoa32(sk.OverviewID),
							"[Combat] t35 原文概率反击(友军被攻击) skill=%d lv=%d p=%d holder=pos%d",
							sk.OverviewID, sk.SkillLevel, p, holder.Position)
					}
				}
			}
		}
	}
	// C：victim 自己的「使其他己方目标反击」。
	for _, slot := range t114SortedSlots(victim) {
		sk := victim.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		p, ok := t35TextRateIn(sk.OverviewID, sk.SkillLevel, reT35CounterOtherAlly)
		if !ok {
			continue
		}
		if !e.rollT35CounterPercentLocked(victim, p, "t35:counter:other:"+itoa32(sk.OverviewID), uint16(victim.Position)) {
			continue
		}
		for _, ally := range e.t296AliveAllies(victim, true) {
			if e.t35QueueTextCounterLocked(ally, attacker) {
				t275LogOnce("t35:counter:other:"+itoa32(sk.OverviewID),
					"[Combat] t35 原文概率反击(其他己方) skill=%d lv=%d p=%d counter=pos%d",
					sk.OverviewID, sk.SkillLevel, p, ally.Position)
				break
			}
		}
	}
}
