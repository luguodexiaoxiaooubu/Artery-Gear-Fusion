package combat

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
)

var (
	combatTraceEnvOnce sync.Once
	combatTraceEnvOn   = true

	gaugeLogEnvOnce sync.Once
	gaugeLogEnvOn   = true

	combatTraceMu   sync.Mutex
	combatTraceSink = func(line string) { log.Println(line) }
)

// gaugeLogEnabled 报告是否输出行动条推拉轨迹 [GAUGE]（随战斗轨迹默认开启；设 AGF_LOG_GAUGE=0 或 AGF_LOG_COMBAT_TRACE=0 关闭）。
func gaugeLogEnabled() bool {
	if !combatTraceEnabled() {
		return false
	}
	gaugeLogEnvOnce.Do(func() {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("AGF_LOG_GAUGE"))) {
		case "0", "false", "off", "no", "n":
			gaugeLogEnvOn = false
		}
	})
	return gaugeLogEnvOn
}

// combatTraceEnabled 报告是否输出全链路战斗轨迹日志（默认开启；设 AGF_LOG_COMBAT_TRACE=0 关闭）。
func combatTraceEnabled() bool {
	combatTraceEnvOnce.Do(func() {
		switch strings.ToLower(strings.TrimSpace(os.Getenv("AGF_LOG_COMBAT_TRACE"))) {
		case "0", "false", "off", "no", "n":
			combatTraceEnvOn = false
		}
	})
	return combatTraceEnvOn
}

// setCombatTraceSink 仅供测试替换轨迹输出端，返回恢复函数。
func setCombatTraceSink(fn func(string)) func() {
	combatTraceMu.Lock()
	old := combatTraceSink
	if fn != nil {
		combatTraceSink = fn
	}
	combatTraceMu.Unlock()
	return func() {
		combatTraceMu.Lock()
		combatTraceSink = old
		combatTraceMu.Unlock()
	}
}

func emitCombatTraceLine(line string) {
	combatTraceMu.Lock()
	sink := combatTraceSink
	combatTraceMu.Unlock()
	sink(line)
}

// combatLogCtx 返回单场战斗关联上下文前缀（uid/peer_uid/sid + battle/wave/round）。
func combatLogCtx(e *CombatEngine) string {
	if e == nil {
		return ""
	}
	hasPeer := e.PeerUID > 0 && e.PeerUID != e.UID
	if e.SessionID != "" {
		if e.UID > 0 && hasPeer {
			return fmt.Sprintf("uid=%d peer_uid=%d sid=%s battle=%d w=%d/%d r=%d",
				e.UID, e.PeerUID, e.SessionID, e.BattleID, e.Wave, e.TotalWave, e.Round)
		}
		if e.UID > 0 {
			return fmt.Sprintf("uid=%d sid=%s battle=%d w=%d/%d r=%d",
				e.UID, e.SessionID, e.BattleID, e.Wave, e.TotalWave, e.Round)
		}
		if hasPeer {
			return fmt.Sprintf("peer_uid=%d sid=%s battle=%d w=%d/%d r=%d",
				e.PeerUID, e.SessionID, e.BattleID, e.Wave, e.TotalWave, e.Round)
		}
		return fmt.Sprintf("sid=%s battle=%d w=%d/%d r=%d", e.SessionID, e.BattleID, e.Wave, e.TotalWave, e.Round)
	}
	if hasPeer {
		return fmt.Sprintf("uid=%d peer_uid=%d battle=%d w=%d/%d r=%d",
			e.UID, e.PeerUID, e.BattleID, e.Wave, e.TotalWave, e.Round)
	}
	return fmt.Sprintf("uid=%d battle=%d w=%d/%d r=%d", e.UID, e.BattleID, e.Wave, e.TotalWave, e.Round)
}

func formatCompactBuffs(f *CombatFighter) string {
	if f == nil || len(f.Buffs) == 0 {
		return "[]"
	}
	parts := make([]string, 0, len(f.Buffs))
	for _, b := range f.Buffs {
		if b == nil || b.StateID == 0 {
			continue
		}
		var sb strings.Builder
		sb.WriteString(strconv.FormatInt(int64(b.StateID), 10))
		sb.WriteByte('(')
		sb.WriteString(strconv.FormatInt(int64(b.Duration), 10))
		if b.Uses > 0 {
			sb.WriteString("/u")
			sb.WriteString(strconv.FormatInt(int64(b.Uses), 10))
		}
		if b.TickValue > 0 && isShieldBuffState(b.StateID) {
			sb.WriteString("/s")
			sb.WriteString(strconv.FormatInt(int64(b.TickValue), 10))
		}
		sb.WriteByte(')')
		parts = append(parts, sb.String())
	}
	return "[" + strings.Join(parts, ",") + "]"
}

func formatFighterInitSummary(f *CombatFighter) string {
	if f == nil {
		return "nil"
	}
	var slots []int32
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	skParts := make([]string, 0, len(slots))
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		skParts = append(skParts, fmt.Sprintf("%d:%d/lv%d", slot, sk.OverviewID, sk.SkillLevel))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s{hp=%d/%d atk=%d def=%d spd=%d",
		fighterTag(f), f.HP, f.MaxHP, f.EffectiveAtk(), f.EffectiveDef(), f.EffectiveSpd())
	if f.SuperCatBallID > 0 {
		fmt.Fprintf(&b, " supercat=%d/lv%d", f.SuperCatBallID, f.SuperCatSkillLv)
	}
	if f.WeaponID > 0 {
		fmt.Fprintf(&b, " ew=%d/t%d", f.WeaponID, f.WeaponTier)
	}
	fmt.Fprintf(&b, " skills=[%s]}", strings.Join(skParts, ","))
	return b.String()
}

func formatTeamInitSummary(units map[int32]*CombatFighter) string {
	if len(units) == 0 {
		return "[]"
	}
	positions := make([]int32, 0, len(units))
	for pos, f := range units {
		if f != nil {
			positions = append(positions, pos)
		}
	}
	sort.Slice(positions, func(i, j int) bool { return positions[i] < positions[j] })
	parts := make([]string, 0, len(positions))
	for _, pos := range positions {
		parts = append(parts, formatFighterInitSummary(units[pos]))
	}
	return "[" + strings.Join(parts, "; ") + "]"
}

// logBattleInitLocked 输出开战/切波快照 [BATTLE_INIT]（双方面板、超猫、专武、技能清单）。
func (e *CombatEngine) logBattleInitLocked() {
	if !combatTraceEnabled() || e == nil || e.shadowSim {
		return
	}
	emitCombatTraceLine(fmt.Sprintf("[BATTLE_INIT] %s players=%s enemies=%s",
		combatLogCtx(e), formatTeamInitSummary(e.Players), formatTeamInitSummary(e.Enemies)))
}

// logTurnStartLocked 输出行动开始或嵌套子施放入口快照 [TURN]。
func (e *CombatEngine) logTurnStartLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, isExtra, isNested bool) {
	if e != nil && e.shadowSim {
		return
	}
	e.observeCastLocked("cast_start", actor, sk, targetPos, isExtra, isNested, nil)
	if !combatTraceEnabled() || e == nil || actor == nil {
		return
	}
	emitCombatTraceLine(fmt.Sprintf("[TURN] %s actor=%s %s targetPos=%d extra=%t nested=%t hp=%d/%d shield=%d cp=%d buffs=%s",
		combatLogCtx(e), fighterTag(actor), skillTag(sk), targetPos, isExtra, isNested,
		actor.HP, actor.MaxHP, actor.Shield, actor.CP, formatCompactBuffs(actor)))
}

// logTurnSkipLocked 输出跳过回合日志 [TURN_SKIP]（眩晕/控制/无可用技能/死亡等）。
func (e *CombatEngine) logTurnSkipLocked(actor *CombatFighter, reason string) {
	if e != nil && e.shadowSim {
		return
	}
	if e != nil && e.observations != nil && actor != nil {
		e.observeLocked(BattleEvent{Kind: "skip", Reason: reason, Actor: actor.Position, ActorSide: actor.Side, Before: actor.HP})
	}
	if !combatTraceEnabled() || e == nil || actor == nil {
		return
	}
	emitCombatTraceLine(fmt.Sprintf("[TURN_SKIP] %s actor=%s reason=%s hp=%d/%d shield=%d buffs=%s",
		combatLogCtx(e), fighterTag(actor), reason, actor.HP, actor.MaxHP, actor.Shield, formatCompactBuffs(actor)))
}

// logTurnEndLocked 输出施法结束快照（外层为 [TURN_END]，嵌套子施放为 [CAST_END]）。
func (e *CombatEngine) logTurnEndLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, isExtra, isNested bool, res *SkillExecutionResult) {
	if e != nil && e.shadowSim {
		return
	}
	e.observeCastLocked("cast_end", actor, sk, targetPos, isExtra, isNested, res)
	if !combatTraceEnabled() || e == nil || actor == nil {
		return
	}
	tag := "[TURN_END]"
	if isNested {
		tag = "[CAST_END]"
	}
	var errCode int32
	var hits, deaths int
	if res != nil {
		errCode = res.ErrorCode
		hits = len(res.TargetHits)
		deaths = len(res.DeadUnits)
	}
	emitCombatTraceLine(fmt.Sprintf("%s %s actor=%s %s hp=%d/%d shield=%d cp=%d err=%d hits=%d deaths=%d buffs=%s",
		tag, combatLogCtx(e), fighterTag(actor), skillTag(sk),
		actor.HP, actor.MaxHP, actor.Shield, actor.CP, errCode, hits, deaths, formatCompactBuffs(actor)))
}

// logBuffEventLocked 输出状态施加/刷新/拦截/过期/驱散轨迹 [BUFF]。
// 开战前静态常驻被动载体（Round<=0 或 StateInit 期 && Duration<=0 && 非护盾 && apply）跳过以控制噪声。
func (e *CombatEngine) logBuffEventLocked(action string, target *CombatFighter, buff *CombatBuff, extra string) {
	if e != nil && e.shadowSim {
		return
	}
	e.observeBuffLocked(action, target, buff, extra)
	if !combatTraceEnabled() || e == nil || target == nil || buff == nil {
		return
	}
	if buff.StateID == 0 && buff.Label == "" {
		return
	}
	if (e.Round <= 0 || e.State == StateInit) && buff.Duration <= 0 && !isShieldBuffState(buff.StateID) && action == "apply" {
		return
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[BUFF] %s act=%s target=%s state=%d dur=%d uses=%d shield=%d indep=%t label=%s",
		combatLogCtx(e), action, fighterTag(target), buff.StateID, buff.Duration, buff.Uses,
		buff.TickValue, buff.IndependentInstance, buff.Label)
	fmt.Fprintf(&sb, " sourceSide=%s sourcePos=%d appSeq=%d skipFirstTick=%t",
		buff.SourceSide, buff.SourcePos, buff.Application.Seq, buff.SkipFirstTick)
	if extra != "" {
		sb.WriteByte(' ')
		sb.WriteString(extra)
	}
	emitCombatTraceLine(sb.String())
}

// logShieldEventLocked 输出护盾数值变化轨迹 [SHIELD]。
func (e *CombatEngine) logShieldEventLocked(action string, target *CombatFighter, before, after, stateID int32, label string) {
	if e != nil && e.shadowSim {
		return
	}
	if e != nil && e.observations != nil && target != nil {
		backed, direct, support := shieldAuditAmounts(target)
		e.observeLocked(BattleEvent{Kind: "shield", Backed: backed, Direct: direct, Support: support, Reason: action, Target: target.Position, TargetSide: target.Side, Before: before, After: after, State: stateID})
	}
	if !combatTraceEnabled() || e == nil || target == nil {
		return
	}
	backed, direct, support := shieldAuditAmounts(target)
	emitCombatTraceLine(fmt.Sprintf("[SHIELD] %s act=%s target=%s shield=%d->%d state=%d label=%s backed=%d direct=%d support=%d",
		combatLogCtx(e), action, fighterTag(target), before, after, stateID, label, backed, direct, support))
}

// logGaugeEventLocked 输出行动条推拉数值轨迹 [GAUGE]。
func (e *CombatEngine) logGaugeEventLocked(target *CombatFighter, delta, before, after, wire float32) {
	if !gaugeLogEnabled() || e == nil || e.shadowSim || target == nil {
		return
	}
	emitCombatTraceLine(fmt.Sprintf("[GAUGE] %s target=%s delta=%+.3f proc=%.3f->%.3f wire=%.3f",
		combatLogCtx(e), fighterTag(target), delta, before, after, wire))
}
