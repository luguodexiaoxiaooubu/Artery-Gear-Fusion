package combat

// t226：阵亡事件上的「行动条/能量/冷却/治疗/授予」消费者（event_death_v1 专属增量）。
//
// 设计原则（与 lifecycle_text_v1 零复写）：
//   - 只在既有 onUnitDiedLocked 总线末尾追加一次调用，不新建第二套死亡事件；
//   - 每类机制一个**参数化**消费者，数值全部从合法级原文解析（t12SkillTexts 走 exact-level），
//     不为单个技能或单个等级复制分支；
//   - 目标归属按原文严格区分：自身 / 全体己方 / 除自身外 / 敌方。

import (
	"regexp"

	"server/skilltext"
)

const (
	// 15000502「队友死亡时，推进自身行动条 N%，并重置「X」的冷却时间」。
	t226AllyDeathProceedSkill int32 = 15000502
	// 15001502「战场中有目标阵亡时，为自身清除 1 个减益状态，增加 N 能量值，并减少技能冷却时间 N 回合，
	//          同时赋予自身 M% 攻击力的〈防护罩〉，持续 K 回合」。
	t226AnyDeathCompositeSkill int32 = 15001502
	// 15021702 / 15021711-14「有敌方目标死亡时，为全体己方目标恢复 M% 自身最大生命值的血量」。
	t226EnemyDeathHealSkill int32 = 15021702
	// 15100311-13「自身回合外，有敌方目标死亡时，清空自身技能冷却时间」。
	t226OutOfTurnResetSkill int32 = 15100311
)

var (
	reT226Proceed    = regexp.MustCompile(`队友死亡时，推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reT226NamedReset = regexp.MustCompile(`并重置「([^」]+)」的冷却时间`)
	reT226Composite  = regexp.MustCompile(`战场中有目标阵亡时，为自身清除\s*([0-9]+)\s*个减益状态，增加\s*([0-9]+)\s*能量值，并减少技能冷却时间\s*([0-9]+)\s*回合`)
	reT226ShieldPct  = regexp.MustCompile(`赋予自身\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力的`)
	reT226Duration   = regexp.MustCompile(`持续\s*([0-9]+)\s*回合`)
	reT226HealAllies = regexp.MustCompile(`有敌方目标死亡时，为全体己方目标恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*自身最大生命值的血量`)
	reT226OutOfTurn  = regexp.MustCompile(`自身回合外，有敌方目标死亡时，清空自身技能`)
	reT226DeathStack = regexp.MustCompile(`场上有目标死亡时，攻击倍率提高\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*，最多叠加\s*([0-9]+)\s*次`)
)

// t226OnUnitDiedLocked 挂在 onUnitDiedLocked 末尾：dying 已经置 IsDead。
// 与 t12/t74/t114 的既有族不重叠（它们分别做「敌方倒下 CD」「击退行动条」「击倒减 CD」）。
func (e *CombatEngine) t226OnUnitDiedLocked(dying *CombatFighter) {
	if e == nil || dying == nil {
		return
	}
	e.eachFighterLocked(func(f *CombatFighter) {
		if f == nil || f.IsDead {
			return
		}
		e.t226AllyDeathProceedLocked(f, dying)
		e.t226AnyDeathCompositeLocked(f, dying)
		e.t226EnemyDeathHealLocked(f, dying)
		e.t226OutOfTurnResetLocked(f, dying)
		e.t226DeathStacksLocked(f, dying)
		e.skillFullOnUnitDiedLocked(f, dying)
	})
}

// t226AllyDeathProceedLocked：队友（不含自身）死亡 → 推进自身行动条 N% + 重置具名技能冷却。
func (e *CombatEngine) t226AllyDeathProceedLocked(holder, dying *CombatFighter) {
	if holder == nil || dying == nil || holder.Side != dying.Side || holder == dying {
		return
	}
	sk := t12SkillByOverview(holder, t226AllyDeathProceedSkill)
	if sk == nil {
		return
	}
	joined := t226Joined(sk.OverviewID, sk.SkillLevel)
	if joined == "" {
		return
	}
	if m := reT226Proceed.FindStringSubmatch(joined); m != nil {
		if milli := parseT12DecimalMilli(m[1]); milli > 0 {
			// 行动条注入单位是「比例」（1.0 = 满条），parseT12DecimalMilli 返回千分百分数（9.5% → 9500）⇒ 必须 /100000。
			e.addProceedingLocked(holder, float32(milli)/100000.0)
		}
	}
	if m := reT226NamedReset.FindStringSubmatch(joined); m != nil {
		name := m[1]
		// B02-G01(t2)：具名重置须同时认 I18n 显示名。配表 skillName 列常被清空
		// （如 15000503 原始名「猫球atk3」，I18n 显示名「糖糖炸弹」），只比 s.Name
		// 会让重置恒落空。SkillNameIDs 只做名字→候选 ov，不写死映射（skillname_t16 纪律）。
		dispIDs := make(map[int32]bool)
		for _, id := range skilltext.SkillNameIDs(name) {
			dispIDs[id] = true
		}
		for _, slot := range skillFWLiveFighterSlots(holder) {
			s := holder.Skills[slot]
			if s == nil {
				continue
			}
			if t47NameMatches(s.Name, name) || dispIDs[s.OverviewID] {
				s.CurrentCD = 0
			}
		}
	}
}

// t226AnyDeathCompositeLocked：任意目标阵亡 → 清 N 个减益 + 能量 +M + 全 CD -K + 护盾。
func (e *CombatEngine) t226AnyDeathCompositeLocked(holder, dying *CombatFighter) {
	if holder == nil || dying == nil {
		return
	}
	sk := t12SkillByOverview(holder, t226AnyDeathCompositeSkill)
	if sk == nil {
		// B03-G01（lane01/t2）：卡布拉 S2 觉醒/专武版同族同效（同槽位至多其一在位），按槽位升序扫描避免 map 序漂移。
		for _, slot := range skillFWLiveFighterSlots(holder) {
			cand := holder.Skills[slot]
			if cand != nil && cand.OverviewID != t226AnyDeathCompositeSkill && b03KabulaS2Family[cand.OverviewID] {
				sk = cand
				break
			}
		}
	}
	if sk == nil {
		return
	}
	joined := t226Joined(sk.OverviewID, sk.SkillLevel)
	if joined == "" {
		return
	}
	m := reT226Composite.FindStringSubmatch(joined)
	if m == nil {
		return
	}
	cleansed := int(parseT12Int(m[1], 0))
	energy := parseT12Int(m[2], 0)
	cdCut := parseT12Int(m[3], 0)
	if cleansed > 0 {
		// 减益 = BuffType 2（与 control_dispel 的既有分类一致）。
		_ = e.removeFighterBuffsByTypeLocked(holder, 2, cleansed)
	}
	if energy > 0 {
		e.t47AddEnergyLocked(holder, energy)
	}
	if cdCut > 0 {
		t12ReduceAllCooldownsLocked(holder, cdCut)
	}
	// 护盾子句：系数与持续都取原文，状态 id 取本技能 Desc2 的防护罩 itemshow 映射，
	// 盾量 = 系数 × 持有者攻击力（与 t202 同一口径）。
	if sm := reT226ShieldPct.FindStringSubmatch(joined); sm != nil {
		pct := parseT12Int(sm[1], 0)
		dur := int32(1)
		if dm := reT226Duration.FindStringSubmatch(joined); dm != nil {
			if d := parseT12Int(dm[1], 1); d > 0 {
				dur = d
			}
		}
		if pct > 0 {
			if state := t226ShieldState(sk); state != 0 {
				amount := int32(float64(holder.EffectiveAtk())*float64(pct)/100.0 + 0.5)
				e.applyBuffLocked(holder.Side, holder.Position,
					ShieldBuffSpec(state, dur, amount, "t226:15001502"))
			}
		}
	}
}

// t226EnemyDeathHealLocked：敌方目标死亡 → 全体己方（含自身）按持有者最大生命比例治疗。
func (e *CombatEngine) t226EnemyDeathHealLocked(holder, dying *CombatFighter) {
	if holder == nil || dying == nil || holder.Side == dying.Side {
		return
	}
	sk := t12SkillByOverview(holder, t226EnemyDeathHealSkill)
	var pct float64
	if sk != nil {
		if m := reT226HealAllies.FindStringSubmatch(t226Joined(sk.OverviewID, sk.SkillLevel)); m != nil {
			pct = float64(parseT12Int(m[1], 0))
		}
	}
	if pct <= 0 {
		// 专武变体（15021711-14）与基座同句，文案一致时共用同一消费者。
		for _, ovID := range []int32{15021711, 15021712, 15021713, 15021714} {
			s := t12SkillByOverview(holder, ovID)
			if s == nil {
				continue
			}
			if m := reT226HealAllies.FindStringSubmatch(t226Joined(s.OverviewID, s.SkillLevel)); m != nil {
				pct = float64(parseT12Int(m[1], 0))
				if pct > 0 {
					break
				}
			}
		}
	}
	if pct <= 0 {
		return
	}
	amount := int32(float64(holder.MaxHP)*pct/100.0 + 0.5)
	if amount <= 0 {
		return
	}
	e.eachFighterLocked(func(a *CombatFighter) {
		if a == nil || a.IsDead || a.Side != holder.Side {
			return
		}
		if actual, _ := e.applyFighterHealLocked(holder, a, nil, amount, "t226_death_heal"); actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(holder, a, int64(actual))
		}
	})
}

// t226OutOfTurnResetLocked：自身回合外敌方目标死亡 → 清空自身全部技能冷却。
func (e *CombatEngine) t226OutOfTurnResetLocked(holder, dying *CombatFighter) {
	if holder == nil || dying == nil || holder.Side == dying.Side {
		return
	}
	matched := false
	for _, ovID := range []int32{t226OutOfTurnResetSkill, 15100312, 15100313} {
		sk := t12SkillByOverview(holder, ovID)
		if sk == nil {
			continue
		}
		if reT226OutOfTurn.MatchString(t226Joined(sk.OverviewID, sk.SkillLevel)) {
			matched = true
			break
		}
	}
	if !matched {
		return
	}
	// 原文「**自身回合外**，有敌方目标死亡时」：死亡发生时不是该持有者的回合。
	if e.CurrentActor == holder {
		return
	}
	t12ResetAllCooldownsLocked(holder)
	// 原文后半句「并推进自身行动条 50%」：与清 CD 同一事件、同一份文本取数（不另写常数）。
	if pct, ok := t226OutOfTurnPushPct(holder); ok {
		e.addProceedingLocked(holder, float32(pct)/100.0)
	}
}

// t226Joined 用 exact-level 原文（t144 收敛后的唯一取源口）拼成一段，供本族正则匹配。
func t226Joined(overviewID, level int32) string {
	texts := t12SkillTexts(overviewID, level)
	joined := ""
	for _, s := range texts {
		joined += s
	}
	return joined
}

// t226ShieldState 从本技能 Desc2 的 itemshow 里取防护罩状态（50999701 一族）。
func t226ShieldState(sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if sp.ItemShowID == 50999701 && sp.StateID != 0 {
			return sp.StateID
		}
	}
	return 0
}

// t226DeathStacksLocked：阵亡事件上的两类叠层子句（层数是真实消费者，见 buff_query.go EffectiveAtk/EffectiveDef）。
func (e *CombatEngine) t226DeathStacksLocked(holder, dying *CombatFighter) {
	if holder == nil || dying == nil {
		return
	}
	if sk := t12SkillByOverview(holder, 15012403); sk != nil {
		if m := reT226DeathStack.FindStringSubmatch(t226Joined(sk.OverviewID, sk.SkillLevel)); m != nil {
			if capN := parseT12Int(m[2], 0); capN > 0 && holder.T226DeathAtkStacks < capN {
				holder.T226DeathAtkStacks++
			}
		}
	}
	// 15007095/96/97 与维多利亚专武变体的攻防叠层走同一生产者。
	e.b03L04DownStackLocked(holder)
}

// --- Consolidated from event_death_t226_mult.go ---

// t226DeathStackMultiplier 返回 15012403 的阵亡叠层伤害乘区（每层 +25%）。
func t226DeathStackMultiplier(f *CombatFighter) (float64, bool) {
	if f == nil || f.T226DeathAtkStacks <= 0 {
		return 1, false
	}
	return 1.0 + 0.25*float64(f.T226DeathAtkStacks), true
}
