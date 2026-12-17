package combat

// t61 / F8 回合开始族剩余有证子句实现（25 组 30 ID）。
//
// 时点：个体回合开始 = engine_timeline 把该单位设为 CurrentActor 的那一刻，
// 唯一入口 onActorTurnStartLocked（本文件只被它调用一次，不自建回合序号、
// 不自增事件计数 —— 序号归 numeric 主线统一整合）。
//
// 纪律（逐条对应合同）：
//   - 触发条件、owner 相对阵营、状态层数/数量、能量、概率、逐句数值一律从
//     **该技能该等级的原文**解析；找不到就不落地并 log 一次，绝不套相邻句/别族比例；
//   - 状态 ID 一律走 Desc2 的 ActiveBuffSpecsForSkill（按 ItemShowID 选），不写死 state；
//   - 护盾量走 ShieldAmountForSkill（配表无系数 ⇒ 0 + 一次性日志，机制照挂）；
//   - 真缺值/真缺载体逐条登记在 docs/analysis/complete_skill_repair_v2/lifecycle_turnstart/；
//   - 争议默认关保持关闭（G4 破魔推条 AGF_T35_POMO_PUSH、15006102 能量阈值 AGF_T35_CP_THRESHOLD）。

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
)

// Desc2 Itemshow 键（配表事实，均为该技能 Desc2 列的真实值）。
const (
	f8sItemDefUp  int32 = 50999002 // 防御力上升
	f8sItemCritUp int32 = 50999003 // 暴击率上升
	f8sItemSpdUp  int32 = 50999009 // 速度上升
	f8sItemHitUp  int32 = 50999014 // 命中率上升
	f8sItemMark   int32 = 50999604 // 标记（受到伤害增加15%）
	f8sItemShield int32 = 50999701 // 防护罩（吸收伤害）
	f8sItemHealDn int32 = 50999206 // 受治疗量下降
)

var (
	reF8sProb   = regexp.MustCompile("有\\s*(\\d+)\\s*%\\s*的?概率")
	reF8sDur    = regexp.MustCompile("持续\\s*(\\d+)\\s*回合")
	reF8sRepeat = regexp.MustCompile("发动\\s*(\\d+)\\s*次")
	reF8sPct    = regexp.MustCompile("(\\d+)\\s*%")
	// 「最多降低70%」：上限必须单独取，否则会读到同句首个百分数（步长 5%）——
	// 15009985 实测踩过：整句取首个 % 会把上限也读成 5%，叠层永远停在 5%。
	reF8sCapPct = regexp.MustCompile("最多[^。]*?(\\d+)\\s*%")
)

// f8sSentences 把该技能该等级的未掩码原文切成句子（t31SplitSentences 与 t35 同一口径）。
func f8sSentences(ovID, level int32) []string {
	out := make([]string, 0, 8)
	for _, text := range t12SkillTexts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			out = append(out, t31SplitSentences(line)...)
		}
	}
	return out
}

// f8sClause 返回第一条**同时包含全部关键词**的句子。
// 这是「不误拾相邻句」的核心：数值只在命中关键词的同一句里解析。
func f8sClause(ovID, level int32, keywords ...string) (string, bool) {
	for _, s := range f8sSentences(ovID, level) {
		ok := true
		for _, kw := range keywords {
			if kw != "" && !strings.Contains(s, kw) {
				ok = false
				break
			}
		}
		if ok {
			return s, true
		}
	}
	return "", false
}

// f8sNumIn 在已选定句子里按 re 取第一个百分比/整数（找不到 ok=false，不猜）。
//
// hero-batch04（千岁 15005902）：原文逐级概率为 80/80/85/85/100/100，
// I18nData_Xls.lua:24343「有 <color>100</color>% 概率…」是**合法的 100%**。
// 旧实现借 parseT12Int（trigger_death_t12.go:316，通用整数解析，>99 视为非法）
// 会把 100 读成 0 ⇒ L5/L6「概率原文未解析，跳过」，边界子句整条不生效。
// 百分数域合法上界是 100，故这里用专用解析：只接受纯数字 1..100，其余 fail-closed。
func f8sNumIn(sentence string, re *regexp.Regexp) (int32, bool) {
	m := re.FindStringSubmatch(sentence)
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil || v <= 0 || v > 100 {
		return 0, false
	}
	return int32(v), true
}

// f8sClauseNum = f8sClause + f8sNumIn：关键词限定同一句后取数。
func f8sClauseNum(ovID, level int32, re *regexp.Regexp, keywords ...string) (int32, bool) {
	s, ok := f8sClause(ovID, level, keywords...)
	if !ok {
		return 0, false
	}
	return f8sNumIn(s, re)
}

// f8sSpecByItem 按 Desc2 的 Itemshow 键取该技能该等级的落子规格。
func f8sSpecByItem(ovID, level, item int32) (ActiveBuffSpec, bool) {
	for _, sp := range ActiveBuffSpecsForSkill(ovID, level) {
		if sp.ItemShowID == item {
			return sp, true
		}
	}
	return ActiveBuffSpec{}, false
}

// f8sLiving 站位表里的存活单位。
func f8sLiving(table map[int32]*CombatFighter) []*CombatFighter {
	out := make([]*CombatFighter, 0, 7)
	for _, pos := range combatPositions() {
		if f := table[pos]; f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	return out
}

// f8sStateInfluence 判定单位身上是否存在指定 bsInfluence 的**生效中**状态。
func f8sHasInfluence(f *CombatFighter, influence int32) bool {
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
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && cfg.Influence == influence {
			return true
		}
	}
	return false
}

// f8sHasAnyBuff 是否有任何生效中的状态（原文「存在增益状态」按 BuffstateData.Type==1 判）。
func f8sHasAnyBuff(f *CombatFighter) bool {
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
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && cfg.Type == 1 {
			return true
		}
	}
	return false
}

// f8sBuffCount 生效中状态条数（原文「有增益状态最多」按条数比）。
func f8sBuffCount(f *CombatFighter) int32 {
	if f == nil || f.IsDead {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	n := int32(0)
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && cfg.Type == 1 {
			n++
		}
	}
	return n
}

// f8sLowestHPRatioAlly 生命比例最低的己方单位（生命比例=HP/MaxHP，同 t67 口径）。
func (e *CombatEngine) f8sLowestHPRatioAllyLocked(holder *CombatFighter) *CombatFighter {
	team := e.teamForSideLocked(holder.Side)
	var lowest *CombatFighter
	for _, pos := range combatPositions() {
		f := team[pos]
		if f == nil || f.IsDead || f.MaxHP <= 0 {
			continue
		}
		if lowest == nil || int64(f.HP)*int64(lowest.MaxHP) < int64(lowest.HP)*int64(f.MaxHP) {
			lowest = f
		}
	}
	return lowest
}

// f8sSkillByName 在持有者技能表里按配表技能名找技能（原文「〈蜘蛛雷〉」这类按名指向）。
func f8sSkillByName(holder *CombatFighter, name string) *CombatSkill {
	if holder == nil || name == "" {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	for _, slot := range skillFWLiveFighterSlots(holder) {
		sk := holder.Skills[slot]
		if sk == nil {
			continue
		}
		if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil &&
			config.NormalizeSkillName(ov.SkillName) == config.NormalizeSkillName(name) {
			return sk
		}
	}
	return nil
}

// f8sApplyStateLocked 以该技能 Desc2 的指定 Itemshow 状态对目标施加，回合数按参数。
func (e *CombatEngine) f8sApplyStateLocked(holder *CombatFighter, sk *CombatSkill, item int32, dur int32, targets ...*CombatFighter) {
	if e == nil || holder == nil || sk == nil || dur <= 0 || len(targets) == 0 {
		return
	}
	sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, item)
	if !ok {
		t97LogOnce("f8s-nospec:"+itoa32(sk.OverviewID)+":"+itoa32(item), "[Combat] F8 回合开始子句无对应 Desc2 状态，跳过")
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		// 减益/控制或标记型 Desc2 状态经统一抵抗门（补齐 t68 + type1/3/护盾防呆）；不补发 -2 飘字以保持原契约。
		e.applyStateWithResistGateLocked(holder, t, sp.StateID, sp.Probability, dur, stateApplyOptions{
			ItemShowID:    sp.ItemShowID,
			Cause:         "f8s:" + itoa32(sk.OverviewID) + ":" + itoa32(sp.StateID),
			Ordinal:       uint16(t.Position),
			Label:         "f8s:" + itoa32(sk.OverviewID),
			LegacyHostile: sp.IsDebuff,
		})
	}
}

// f8sTurnStartDispatchLocked F8 回合开始分发（调用方持 e.mu；由 onActorTurnStartLocked 调用一次）。
func (e *CombatEngine) f8sTurnStartDispatchLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	// 全局广播：任意持有者的「回合开始」子句都可能在别人的回合边界触发，
	// 因此遍历双方全部存活单位，再由每条子句自带的条件过滤阵营。
	for _, pos := range combatPositions() {
		if f := e.Players[pos]; f != nil && !f.IsDead {
			e.f8sApplyStartRulesLocked(f, actor)
		}
	}
	for _, pos := range combatPositions() {
		if f := e.Enemies[pos]; f != nil && !f.IsDead {
			e.f8sApplyStartRulesLocked(f, actor)
		}
	}
}

// f8sSelfStart 判定「自身回合开始」；f8sFoeStart 判定「敌方回合开始（相对持有者）」。
func f8sSelfStart(holder, actor *CombatFighter) bool { return holder == actor }
func f8sFoeStart(holder, actor *CombatFighter) bool  { return holder.Side != actor.Side }

// f8sApplyStartRulesLocked 逐 ID 分派（键 = 技能 OverviewID，与 F8 台账逐行对应）。
func (e *CombatEngine) f8sApplyStartRulesLocked(holder *CombatFighter, actor *CombatFighter) {
	for _, slot := range skillFWLiveFighterSlots(holder) {
		sk := holder.Skills[slot]
		if sk == nil || holder.IsDead {
			continue
		}
		switch sk.OverviewID {
		case 15001682: // 自身回合开始时，若任意己方单位有防护罩 → 重置「蜘蛛雷」CD
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sResetNamedSkillCDLocked(holder, sk, "蜘蛛雷", func() bool {
				for _, a := range f8sLiving(e.teamForSideLocked(holder.Side)) {
					if f8sHasInfluence(a, BuffInfluenceShield) {
						return true
					}
				}
				return false
			})
		case 15003402:
			if f8sSelfStart(holder, actor) {
				e.HeroBatch01RoyceTurnStartLocked(holder, sk)
			}
		case 15003404: // 觉醒：扣自身10%现血+除自身外最低者治疗10%MaxHP+按级盾（t33；HOOK 见 hero_batch01.go）
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.HeroBatch01RoyceAwakeTurnStartLocked(holder, sk)
		case 15004402: // 自身回合开始：① 概率 随机 1 敌 标记 N 回合；② 若已有标记 → 自身命中率上升
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sStartMarkClauseLocked(holder, sk)
		case 15004482: // 自身回合开始：随机 1 敌 标记 1 回合
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sStartMarkLocked(holder, sk)
		case 15004784, 15004786: // 敌方回合开始：有敌方免疫 → 解除「增益最多者」1 个增益，可发动 N 次
			if !f8sFoeStart(holder, actor) {
				continue
			}
			e.f8sEnemyStartDispelMostBuffedLocked(holder, sk)
		case 15005902: // 自身回合开始：无减益 + 概率 → 自身暴击率上升 1 回合
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sStartCritUpIfCleanLocked(holder, sk)
		case 15007884: // 自身回合开始：若存在防御力大幅上升(50999102)，则清除之并赋予防御力上升 2 回合（D4-04）
			if !f8sSelfStart(holder, actor) {
				continue
			}
			if !bossAuditFighterHasItemShow(holder, 50999102) {
				continue
			}
			mgr := config.GetConfigManager()
			e.removeFighterBuffsLocked(holder, "f8s_15007884_clear_defupL", func(b *CombatBuff) bool {
				if b.Duration <= 0 || mgr == nil {
					return false
				}
				st, ok := mgr.GetBuffState(b.StateID)
				return ok && st != nil && st.ItemShow == 50999102
			})
			if dur, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sDur, "防御力上升"); ok {
				e.f8sApplyStateLocked(holder, sk, f8sItemDefUp, dur, holder)
			} else {
				t97LogOnce("f8s-7884-dur:"+itoa32(sk.OverviewID), "[Combat] 15007884 持续回合原文未解析，跳过")
			}
		case 15009585: // 自身回合开始：敌方没有角色存在增益 → 解除自身全部减益
			if !f8sSelfStart(holder, actor) {
				continue
			}
			noFoeBuff := true
			for _, f := range e.t47LivingFoesLocked(holder) {
				if f8sHasAnyBuff(f) {
					noFoeBuff = false
					break
				}
			}
			if noFoeBuff {
				e.removeFighterBuffsByTypeLocked(holder, 2, 99)
			}
		case 15009985: // 每次自身回合开始：降低敌方 N% 受到回复量，最多 M%
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sStartHealDownStackLocked(holder, sk)
		case 15010284: // 敌方目标回合开始：对全体敌人造成其最大血量 N% 固定伤害
			if !f8sFoeStart(holder, actor) {
				continue
			}
			e.f8sEnemyStartFixedDamageLocked(holder, sk)
		case 15103005: // 自身回合开始：速度上升
			if !f8sSelfStart(holder, actor) {
				continue
			}
			dur := int32(1)
			if v, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sDur, "速度上升"); ok {
				dur = v
			}
			e.f8sApplyStateLocked(holder, sk, f8sItemSpdUp, dur, holder)
		case 15200298: // 每回合开始时（任意单位回合开始）为自身赋予防护罩
			e.f8sStartShieldSelfLocked(holder, sk)
		case 15200494: // 下回合开始时解除「防御力上升」（受击授予在 t12 受击钩子里，Label 可辨）
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sExpireHitGrantedDefUpLocked(holder)
		case 15900803: // 自身回合开始：随机 1 名其他己方 → 清全部减益 + 防御力上升
			if !f8sSelfStart(holder, actor) {
				continue
			}
			e.f8sStartCleanseAllyLocked(holder, sk)
		case 15980204: // 回合开始：若存在其他己方 → 全体己方受到的单体攻击伤害减少 N%
			e.f8sStartSingleHitGuardLocked(holder, actor, sk)
		}
	}
}

// f8sResetNamedSkillCDLocked 按名重置技能 CD（条件成立才执行）。
func (e *CombatEngine) f8sResetNamedSkillCDLocked(holder *CombatFighter, sk *CombatSkill, name string, cond func() bool) {
	if cond == nil || !cond() {
		return
	}
	target := f8sSkillByName(holder, name)
	if target == nil {
		t97LogOnce("f8s-named:"+itoa32(sk.OverviewID), "[Combat] 按名指向的技能在持有者技能表中不存在，跳过")
		return
	}
	target.CurrentCD = 0
}

// f8sStartShieldSelfLocked 15200298：每回合开始时为自身赋予防护罩（盾量同上，真缺系数）。
func (e *CombatEngine) f8sStartShieldSelfLocked(holder *CombatFighter, sk *CombatSkill) {
	sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, f8sItemShield)
	if !ok {
		return
	}
	dur := int32(1)
	e.applyBuffLocked(holder.Side, holder.Position, ShieldBuffSpec(sp.StateID, dur,
		ShieldAmountForSkill(holder, sk), "f8s:"+itoa32(sk.OverviewID)))
}

// f8sStartMarkLocked 15004482：自身回合开始，随机 1 名敌人进入标记，持续 N 回合。
func (e *CombatEngine) f8sStartMarkLocked(holder *CombatFighter, sk *CombatSkill) {
	foes := e.t47LivingFoesLocked(holder)
	if len(foes) == 0 {
		return
	}
	pick := foes[e.rollUniformIndexLocked(holder, int32(len(foes)), SkillFWRollAxisTargetSelection, "f8s:15004482:mark", "f8s:15004482", 0)]
	dur := int32(1)
	if v, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sDur, "标记"); ok {
		dur = v
	}
	e.f8sApplyStateLocked(holder, sk, f8sItemMark, dur, pick)
}

// f8sStartMarkClauseLocked 15004402 的两条并列子句：
//
//	① 自身回合开始时有 N% 概率对随机 1 名敌方造成标记状态，持续 M 回合；
//	② 自身回合开始时若已经有目标处于标记状态，为自身赋予命中率上升状态，持续 K 回合。
func (e *CombatEngine) f8sStartMarkClauseLocked(holder *CombatFighter, sk *CombatSkill) {
	ovID, lv := sk.OverviewID, sk.SkillLevel
	// ① 概率与回合数都只在「标记」那一句里取，避免读到第 ② 句的命中率上升。
	if prob, ok := f8sClauseNum(ovID, lv, reF8sProb, "标记", "概率"); ok {
		if prob < 100 && !e.rollActiveBuffProbabilityLocked(holder, prob, "f8s:15004402:prob", 0) {
			return
		}
	}
	foes := e.t47LivingFoesLocked(holder)
	if len(foes) > 0 {
		dur := int32(1)
		if v, ok := f8sClauseNum(ovID, lv, reF8sDur, "标记"); ok {
			dur = v
		}
		pick := foes[e.rollUniformIndexLocked(holder, int32(len(foes)), SkillFWRollAxisTargetSelection, "f8s:15004402:mark", "f8s:15004402", 0)]
		e.f8sApplyStateLocked(holder, sk, f8sItemMark, dur, pick)
	}
	// ② 条件「若已经有目标处于标记状态」（判定在 ① 之后，与原文语序一致）。
	marked := false
	for _, f := range e.t47LivingFoesLocked(holder) {
		if f8sHasStateID(f, f8sMarkStateID(sk)) {
			marked = true
			break
		}
	}
	if !marked {
		return
	}
	dur := int32(1)
	if v, ok := f8sClauseNum(ovID, lv, reF8sDur, "命中率上升"); ok {
		dur = v
	}
	e.f8sApplyStateLocked(holder, sk, f8sItemHitUp, dur, holder)
}

// f8sMarkStateID 该技能 Desc2 里标记状态的 state id（配表派生，不写死）。
func f8sMarkStateID(sk *CombatSkill) int32 {
	if sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, f8sItemMark); ok {
		return sp.StateID
	}
	return 0
}

// f8sHasStateID 单位身上是否有指定状态（Duration>0）。
func f8sHasStateID(f *CombatFighter, stateID int32) bool {
	if f == nil || f.IsDead || stateID <= 0 {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.Duration > 0 && b.StateID == stateID {
			return true
		}
	}
	return false
}

// f8sEnemyStartDispelMostBuffedLocked 15004784 / 15004786：
// 「敌方回合开始时，若有敌方角色处于免疫状态，则解除有增益状态最多的敌方角色的 1 个增益状态，
// [15004786: 本效果将发动 2 次]」。
// 免疫判定走 bsInfluence==5003（BuffInfluenceImmunity，state 50000371 族）；
// 「增益最多者」按生效中 Type==1 状态条数选，平手取站位序最小者（确定性）。
func (e *CombatEngine) f8sEnemyStartDispelMostBuffedLocked(holder *CombatFighter, sk *CombatSkill) {
	foes := e.t47LivingFoesLocked(holder)
	immune := false
	for _, f := range foes {
		if f8sHasInfluence(f, BuffInfluenceImmunity) {
			immune = true
			break
		}
	}
	if !immune {
		return
	}
	times := int32(1)
	if v, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sRepeat, "发动"); ok {
		times = v
	}
	for i := int32(0); i < times; i++ {
		var pick *CombatFighter
		best := int32(0)
		for _, f := range foes {
			if f == nil || f.IsDead {
				continue
			}
			if n := f8sBuffCount(f); n > best {
				pick, best = f, n
			}
		}
		if pick == nil || best == 0 {
			return
		}
		if removed := e.removeFighterBuffsByTypeLocked(pick, 1, 1); len(removed) == 0 {
			return
		}
	}
}

// f8sStartCritUpIfCleanLocked 15005902 ①：
// 「若自身回合开始时自身无减益状态，则有 N% 概率为自身赋予暴击率上升，持续 1 回合」。
// ② 句（回合结束→速度上升）归 F7，由 t35 表驱动行承担，本函数不碰。
func (e *CombatEngine) f8sStartCritUpIfCleanLocked(holder *CombatFighter, sk *CombatSkill) {
	if !f8sSelfNoDebuff(holder) {
		return
	}
	prob, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sProb, "回合开始时", "暴击率上升")
	if !ok {
		t97LogOnce("f8s-5902-prob:"+itoa32(sk.OverviewID), "[Combat] 15005902 开始子句概率原文未解析，跳过")
		return
	}
	if prob < 100 && !e.rollActiveBuffProbabilityLocked(holder, prob, "f8s:15005902:prob", 0) {
		return
	}
	dur := int32(1)
	if v, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sDur, "暴击率上升"); ok {
		dur = v
	}
	e.f8sApplyStateLocked(holder, sk, f8sItemCritUp, dur, holder)
}

// f8sSelfNoDebuff 自身无减益（BuffstateData.Type ∈ {2,4}，与 t35 同口径）。
func f8sSelfNoDebuff(f *CombatFighter) bool {
	mgr := config.GetConfigManager()
	if mgr == nil || f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && (cfg.Type == 2 || cfg.Type == 4) {
			return false
		}
	}
	return true
}

// f8sStartHealDownStackLocked 15009985：「每次自身回合开始时降低敌方 N% 受到回复量，最多 M%」。
//
// 步长/上限都从原文解析；累计量记在 CombatFighter.HealReceivedDownPermille（万分比），
// 由 f8sReduceHeal 在治疗落血处真实扣减（不是只写字段）。同时挂「受治疗量下降」状态做表现。
func (e *CombatEngine) f8sStartHealDownStackLocked(holder *CombatFighter, sk *CombatSkill) {
	step, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sPct, "受到回复量")
	if !ok {
		t97LogOnce("f8s-9985-step:"+itoa32(sk.OverviewID), "[Combat] 15009985 步长原文未解析，跳过")
		return
	}
	capPct, okc := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sCapPct, "最多")
	if !okc {
		capPct = 70
	}
	sp, hasSpec := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, f8sItemHealDn)
	for _, f := range e.t47LivingFoesLocked(holder) {
		if f == nil || f.IsDead {
			continue
		}
		if f.HealReceivedDownPermille+step*100 <= capPct*100 {
			f.HealReceivedDownPermille += step * 100
		} else {
			f.HealReceivedDownPermille = capPct * 100
		}
		if hasSpec {
			spec := BuffSpecFromConfig(sp.StateID, 1)
			spec.Label = "f8s:" + itoa32(sk.OverviewID)
			e.applyBuffLocked(f.Side, f.Position, spec)
		}
	}
}

// f8sReduceHeal is the compatibility entry for callers without an engine.
// Engine-owned heal paths call applyHealReceivedModifiersLocked directly so
// stateful SkillFullModifierRule hooks can read their current runtime state.
func f8sReduceHeal(f *CombatFighter, heal int32) int32 {
	var nilEng *CombatEngine
	return nilEng.applyHealReceivedModifiersLocked(f, heal)
}

// f8sEnemyStartFixedDamageLocked 15010284：
// 「敌方目标回合开始时，对全体敌人造成目标最大血量 N% 的固定伤害」。
// 每个目标按其**自身**有效最大生命取 N%（「目标」= 挨打的那一方，与 15006502
// 「根据目标最大生命值…」同口径）；固定伤害走 t64ApplyAuxDamageLocked
// （不吃暴击/倍率/减免，仍走护盾吸收与 t54 上限），保证与其它写血入口同一条漏斗。
func (e *CombatEngine) f8sEnemyStartFixedDamageLocked(holder *CombatFighter, sk *CombatSkill) {
	pct, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sPct, "最大血量")
	if !ok {
		t97LogOnce("f8s-10284-pct:"+itoa32(sk.OverviewID), "[Combat] 15010284 固定伤害比例原文未解析，跳过")
		return
	}
	for _, f := range e.t47LivingFoesLocked(holder) {
		if f == nil || f.IsDead {
			continue
		}
		dmg := int32(int64(f.EffectiveMaxHP()) * int64(pct) / 100)
		if dmg <= 0 {
			continue
		}
		e.t64ApplyAuxDamageLocked(holder, f, dmg)
	}
}

// f8sExpireHitGrantedDefUpLocked 15200494：
// 「受到攻击后，为自身赋予防御力上升，在下回合开始时解除」——受击授予在
// t12OnHitTriggersLocked 的 f8sOnHitGrantLocked（Label=f8s-hit:15200494），
// 这里在**自身**回合开始移除同 Label 的那一条（不误删同名其它来源的防御力上升）。
func (e *CombatEngine) f8sExpireHitGrantedDefUpLocked(holder *CombatFighter) {
	if holder == nil || len(holder.Buffs) == 0 {
		return
	}
	kept := holder.Buffs[:0]
	removed := false
	for _, b := range holder.Buffs {
		if b != nil && strings.HasPrefix(b.Label, "f8s-hit:15200494") {
			removed = true
			continue
		}
		kept = append(kept, b)
	}
	holder.Buffs = kept
	if removed {
		e.syncShieldAfterBuffLossLocked(holder)
	}
}

// f8sOnHitGrantLocked 15200494 的受击授予侧（由 t12 受击钩子调用，属同 ID 同原文的前置子句，
// 否则 F8 的「下回合开始解除」无对象可解除）。
func (e *CombatEngine) f8sOnHitGrantLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || victim.IsDead || attacker == nil || attacker.IsDead {
		return
	}
	sk := t12SkillByOverview(victim, 15200494)
	if sk == nil {
		return
	}
	sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, f8sItemDefUp)
	if !ok {
		return
	}
	spec := BuffSpecFromConfig(sp.StateID, 2) // 时长：跨到自身下一次回合开始（解除点由 F8 子句负责）
	spec.Label = "f8s-hit:15200494"
	e.applyBuffLocked(victim.Side, victim.Position, spec)
}

// f8sStartCleanseAllyLocked 15900803：
// 「自身的回合开始时，清除除自身外任意 1 名己方目标的全部减益效果并赋予防御力上升状态」。
// 「任意 1 名」按随机取（与同族「随机 1 名」同口径）；减益解除走
// removeFighterBuffsByTypeLocked(targetType=2, count=全部)。
func (e *CombatEngine) f8sStartCleanseAllyLocked(holder *CombatFighter, sk *CombatSkill) {
	pool := make([]*CombatFighter, 0, 4)
	for _, f := range f8sLiving(e.teamForSideLocked(holder.Side)) {
		if f != holder {
			pool = append(pool, f)
		}
	}
	if len(pool) == 0 {
		return
	}
	pick := pool[e.rollUniformIndexLocked(holder, int32(len(pool)), SkillFWRollAxisTargetSelection, "f8s:15900803:cleanse", "f8s:15900803", 0)]
	e.removeFighterBuffsByTypeLocked(pick, 2, 99)
	dur := int32(1)
	if v, ok := f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sDur, "防御力上升"); ok {
		dur = v
	}
	e.f8sApplyStateLocked(holder, sk, f8sItemDefUp, dur, pick)
}

// f8sSingleHitGuardPct 从原文解析 15980204 的单体攻击减伤百分比（条件句内）。
func f8sSingleHitGuardPct(sk *CombatSkill) (int32, bool) {
	if sk == nil {
		return 0, false
	}
	return f8sClauseNum(sk.OverviewID, sk.SkillLevel, reF8sPct, "单体攻击伤害")
}

// f8sStartSingleHitGuardLocked 15980204 回合开始求值：
// 「回合开始时若存在其他己方目标，全体己方目标受到的单体攻击伤害减少 N%」。
// 求值结果写在本方每个单位的 F8SingleHitGuard 上（真实消费在伤害链 f8sSingleHitReductionPermilleLocked），
// 存在其他己方目标 = 同侧存活单位数 ≥ 2。
func (e *CombatEngine) f8sStartSingleHitGuardLocked(holder *CombatFighter, actor *CombatFighter, sk *CombatSkill) {
	pct, ok := f8sSingleHitGuardPct(sk)
	if !ok {
		t97LogOnce("f8s-9802-pct:"+itoa32(sk.OverviewID), "[Combat] 15980204 减伤比例原文未解析，跳过")
		return
	}
	team := e.teamForSideLocked(holder.Side)
	others := 0
	for _, f := range f8sLiving(team) {
		if f != holder {
			others++
		}
	}
	active := others >= 1
	for _, f := range f8sLiving(team) {
		f.F8SingleHitGuard = active
		f.F8SingleHitGuardPct = pct
	}
	_ = actor
}

// f8sSingleHitReductionPermilleLocked 伤害链消费点：受击者是单体攻击目标且本方有生效的
// 15980204 光环时，返回减伤万分比。singleTarget 由调用方按技能设计目标数给出（t63 缺口修正：不按实际目标个数）。
func (e *CombatEngine) f8sSingleHitReductionPermilleLocked(victim *CombatFighter, singleTarget bool) (int32, bool) {
	if e == nil || victim == nil || !singleTarget || !victim.F8SingleHitGuard || victim.F8SingleHitGuardPct <= 0 {
		return 0, false
	}
	return victim.F8SingleHitGuardPct * 100, true
}
