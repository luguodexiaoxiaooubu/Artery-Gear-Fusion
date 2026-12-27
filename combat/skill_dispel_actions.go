package combat

// t-dispel-steal：多子句驱散接管 + 主动偷取真转移（dispel-steal 专属文件）。
//
// 背景（已证实）：t199DispelSpecForActor（enemy_status_t199.go:111-173）只取首句，
// active_buffs.go:908-939 只执行一个 spec；t248DispelClausesForSkill 已产出全部子句
// 但生产没有调用。本文件复用 t248 结果，逐句按原文方向/数量/概率/顺序执行；
// 多句接管后旧单句路径不再执行（由接线点跳过），单句沿用既有 t199。
//
// 原文依据（client_dump/configs_lua）：
//   - 15007483 I18nData_Xls.lua:25700「清除自身 2 个减益状态，解除目标 2 个增益状态，
//     对单体敌方目标造成伤害」→ 自身净化 + 目标驱散双子句。
//   - 15904703 I18nData_Xls_1.lua:28167「无视目标状态抵抗解除全体目标 2 个增益状态，
//     各有 65% 概率造成〈不可恢复〉…清除自身 2 个减益状态」→ 全体驱散 + 自身净化。
//   - 15000802 I18nData_Xls.lua:20755 第三句「解除全体敌方目标的〈防护罩〉状态」→
//     parser 不识别（无增益/减益方向词），在此补条目；驱散语义走既有
//     ExecuteDispelLocked（control_dispel.go:322 护盾归属 TargetType=1，_unchanging 豁免）。
//   - 15108102 I18nData_Xls_1.lua:6186「偷取目标 1 个增益状态赋予自身」；
//     15111402 I18nData_Xls_1.lua:27907「偷取目标 1 个增益状态后，造成〈眩晕〉1 回合」。
//     主动偷取需真转移（目标移除、自己增加、剩余持续保持），原 t227StealLocked 是
//     被动通道且排除护盾，不得复用其禁偷口径。
//
// 证据纪律：BuffstateData_Xls 全表字段仅
// id/bsType/bsInfluence/buffItemShow/bsIcon/bsAddEffect/bsSustainEffect/bsFloatType/
// bsFloatText/soundID（已用 query_config.py 查 schema），没有「不可偷」原始字段；
// 可移除判定 = 驱散核心既有口径（Duration>0、非 isUnchangingBuffState、bsType 匹配，
// 护盾 bsType==0 归属增益侧见 control_dispel.go:322）。现有代码排除护盾不是原版
// 不可偷的证据，故护盾可偷（_unchanging 除外）；转移金额无原版数值证据处一律
// 沿用受害者实例值，不编造。

import (
	"strconv"
	"strings"

	"server/config"
)

// dispelStealClause 多子句管线的一句：驱散/净化/除罩/偷取的统一表达。
// Count<=0 表示全部；Probability 0/100 均按必定处理（t52Roll 短路）。
type dispelStealClause struct {
	Self        bool
	TargetType  int32
	Count       int
	Probability int32
	Shorten     int
	ShieldStrip bool
	Steal       bool
}

// dispelStealClausesForSkill 取该 (id, level) 的全部执行子句：t248 全部子句 +
// shield-strip 补充条目 + 偷取子句。顺序按原文先后。
func dispelStealClausesForSkill(overviewID, level int32) []dispelStealClause {
	var out []dispelStealClause
	for _, c := range t248DispelClausesForSkill(overviewID, level) {
		out = append(out, dispelStealClause{
			Self:        c.Self,
			TargetType:  c.TargetType,
			Count:       c.Count,
			Probability: c.Probability,
			Shorten:     c.Shorten,
		})
	}
	text := t199ExactText(overviewID, level)
	if text == "" {
		return out
	}
	for _, clause := range reT248Split.Split(t199ActiveSection(text), -1) {
		clause = strings.TrimSpace(clause)
		if clause == "" {
			continue
		}
		// 15000802 第三句：「解除全体敌方目标的〈防护罩〉状态」。
		// 有驱散动词 + 防护罩 + 无方向词（增益/减益）→ 全体增益侧移除。
		// t248 因无方向词整句丢弃，此处补条目（公共 parser 小 hunk 见施工报告）。
		// B-P0-02：必须先过滤否定修饰词（如 15017687「不可解除的防护罩」）与自身方向（如 15016675「解除自身防护罩」），
		// 严禁把自盾或不可解除盾误判为扒光敌方全队护盾。
		if strings.Contains(clause, "防护罩") && reT248Verb.MatchString(clause) &&
			!t199IsNonActionDispelClause(clause) &&
			!strings.Contains(clause, "自身") && !strings.Contains(clause, "自己") &&
			!strings.Contains(clause, "增益") && !strings.Contains(clause, "强化") &&
			!strings.Contains(clause, "减益") && !strings.Contains(clause, "弱化") {
			out = append(out, dispelStealClause{TargetType: 1, Count: 0, Probability: 100, ShieldStrip: true})
			continue
		}
		// 主动偷取：「偷取目标 N 个增益状态」。t248 动词表无「偷取」，此处补条目。
		if strings.Contains(clause, "偷取") && (strings.Contains(clause, "增益") || strings.Contains(clause, "强化")) {
			c := dispelStealClause{TargetType: 1, Probability: 100, Steal: true}
			if strings.Contains(clause, "全部") || strings.Contains(clause, "所有") {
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
			out = append(out, c)
		}
	}
	return out
}

// dispelStealTakesOver 多句/偷取是否接管：>=2 子句或含偷取子句时接管，
// 单句返回 false（调用方走既有 t199 单句路径）。
func dispelStealTakesOver(overviewID, level int32) bool {
	cs := dispelStealClausesForSkill(overviewID, level)
	if len(cs) == 0 {
		return false
	}
	for _, c := range cs {
		if c.Steal {
			return true
		}
	}
	return len(cs) >= 2
}

// dispelStealMultiLocked 多子句执行（调用方持 e.mu）。接管时逐句按原文顺序执行，
// 返回 true（调用方跳过旧单句路径）；不接管返回 false。
// 接线点（主控串行接入）：active_buffs.go:908
// `if dispelSpec := t199DispelSpecForActor(actor, sk); ...` 之前插入：
//
//	if e.dispelStealMultiLocked(actor, sk, liveTargets) {
//	} else if dispelSpec := t199DispelSpecForActor(actor, sk); dispelSpec.IsDispel {
func (e *CombatEngine) dispelStealMultiLocked(actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter) bool {
	if e == nil || actor == nil || sk == nil {
		return false
	}
	// 组03 神乐 15008101：净化语义由 combat/hero_batch03.go 的 b03KaguraS1CleanseLocked 独占。
	// t248 对该原文给出两句「清除我方随机目标 1 个 / 清除 2 个不同目标的减益状态」，
	// 于是 >=2 子句会让本函数接管；但 t248 无法表达「按等级的概率（75/80/80/90/90/100/100/100）、
	// 随机挑目标、以及只有持有破魔才变 2 个**不同**目标」这三个条件，实测会多净化 1 名己方
	// （3 名全部被清）。此处让出，避免双执行。
	if sk.OverviewID == b03KaguraS1 {
		return false
	}
	if !dispelStealTakesOver(sk.OverviewID, sk.SkillLevel) {
		return false
	}
	clauses := dispelStealClausesForSkill(sk.OverviewID, sk.SkillLevel)
	if rt := e.skillFWLive; rt != nil && rt.skillAllOwnsDispelMultiLocked(actor, sk, clauses) {
		return true
	}
	rt := e.SkillFWLiveLocked()
	label := "dispel-steal:" + itoa32(sk.OverviewID)
	for clIdx, cl := range clauses {
		switch {
		case cl.Steal:
			for _, t := range liveTargets {
				if t == nil || t.IsDead {
					continue
				}
				if !e.rollT52PercentLocked(t, cl.Probability, label+":steal:"+itoa32(int32(clIdx)), uint16(t.Position)) {
					continue
				}
				e.stealBuffsLocked(actor, t, int32(cl.Count), label)
			}
		case cl.ShieldStrip:
			for _, t := range liveTargets {
				if t == nil || t.IsDead {
					continue
				}
				if !e.rollT52PercentLocked(t, cl.Probability, label+":shieldstrip:"+itoa32(int32(clIdx)), uint16(t.Position)) {
					continue
				}
				line := SkillFWDeltaLine{
					Field:      SkillFWFieldShieldStrip,
					Op:         SkillFWDeltaRemove,
					Provenance: SkillFWWriteProvenance{Ownership: SkillFWOwnNew, Display: label},
				}
				rt.ApplyActiveBuffDeltaLocked(actor, t, sk, []SkillFWDeltaLine{line})
			}
		case cl.Self:
			if actor.IsDead {
				continue
			}
			if !e.rollT52PercentLocked(actor, cl.Probability, label+":self:"+itoa32(int32(clIdx)), uint16(actor.Position)) {
				continue
			}
			if cl.Shorten > 0 {
				e.applyActiveShortenDeltaLocked(actor, actor, sk, cl.Shorten, label)
			} else {
				e.applyActiveDispelDeltaLocked(actor, actor, sk, cl.TargetType, cl.Count, label)
			}
		default:
			if cl.TargetType == 1 {
				for _, t := range liveTargets {
					if t == nil || t.IsDead {
						continue
					}
					if !e.rollT52PercentLocked(t, cl.Probability, label+":dispel:"+itoa32(int32(clIdx)), uint16(t.Position)) {
						continue
					}
					if cl.Shorten > 0 {
						e.applyActiveShortenDeltaLocked(actor, t, sk, cl.Shorten, label)
					} else {
						e.applyActiveDispelDeltaLocked(actor, t, sk, 1, cl.Count, label)
					}
				}
			} else {
				cleanseTargets := liveTargets
				if picked, ok := e.margotCleanseT146TargetsLocked(actor, sk, liveTargets); ok {
					cleanseTargets = picked
				} else if sk.BoxType == 1 || len(cleanseTargets) == 0 {
					cleanseTargets = []*CombatFighter{actor}
				}
				for _, t := range cleanseTargets {
					if t == nil || t.IsDead {
						continue
					}
					if !e.rollT52PercentLocked(t, cl.Probability, label+":cleanse:"+itoa32(int32(clIdx)), uint16(t.Position)) {
						continue
					}
					e.applyActiveDispelDeltaLocked(actor, t, sk, 2, cl.Count, label)
				}
			}
		}
	}
	return true
}

// stealBuffsLocked 真转移：从 victim 身上取至多 count 个可移除增益（count<=0 为全部），
// 目标移除、holder 增加、剩余持续保持。调用方持 e.mu。返回实际转移数。
//
// 可移除口径 = 驱散核心既有口径（control_dispel.go）：Duration>0、非
// isUnchangingBuffState、bsType==1（护盾 bsInfluence==5099 归属增益侧，_unchanging 除外）。
// BuffstateData 无「不可偷」原始字段（schema 已核对），故不另设护盾禁偷。
// 转移实例沿用受害者值：Duration/Mods/EffectID/TickValue/SourceAtkSnapshot 照搬；
// SourceSide/SourcePos 改写为 holder（新持有者；原版无规则，见报告缺口）。
func (e *CombatEngine) stealBuffsLocked(holder, victim *CombatFighter, count int32, label string) int {
	if e == nil || holder == nil || victim == nil || holder.IsDead || victim.IsDead {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	var picks []*CombatBuff
	for _, b := range victim.Buffs {
		if b == nil {
			continue
		}
		if count > 0 && int32(len(picks)) >= count {
			break
		}
		if b.Duration <= 0 || isUnchangingBuffState(b.StateID) || !isDisplayableBuffState(b.StateID) {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || st.Type == 3 {
			continue
		}
		if st.Type != 1 && !isShieldBuffState(b.StateID) {
			continue
		}
		picks = append(picks, b)
	}
	if len(picks) == 0 {
		return 0
	}
	rt := e.SkillFWLiveLocked()
	prov := SkillFWWriteProvenance{Ownership: SkillFWOwnNew, Display: label}
	removeLines := make([]SkillFWDeltaLine, 0, len(picks))
	for _, b := range picks {
		removeLines = append(removeLines, SkillFWDeltaLine{
			Field: SkillFWFieldStatus,
			Op:    SkillFWDeltaRemove,
			Buff: &SkillFWStatusInstance{
				StateID:       b.StateID,
				Space:         SkillFWSpaceBuffState,
				ApplyIdentity: b.Application.Seq,
			},
			Provenance: prov,
		})
	}
	rmOut, _, rmOK := rt.ApplyActiveBuffDeltaLocked(holder, victim, nil, removeLines)
	if !rmOK || rmOut.AppliedLines == 0 {
		return 0
	}
	holderRef := rt.ActorLocked(holder)
	addLines := make([]SkillFWDeltaLine, 0, len(picks))
	for _, b := range picks {
		isShield := isShieldBuffState(b.StateID)
		var effectRef SkillFWEffectPresentationRef
		var mods []AttrModifier
		var replaceMods bool
		var param1 float32
		var srcAtk int32
		var shieldTick int32
		if isShield {
			shieldTick = b.TickValue
			if shieldTick < 0 {
				shieldTick = 0
			}
			if shieldTick > 0 {
				effectRef = SkillFWEffectPresentationRef{Space: SkillFWSpaceBuffEffect, ID: PseudoBuffEffectShield}
				param1 = float32(shieldTick)
			}
		} else {
			if b.EffectID > 0 || (b.EffectID <= -1 && b.EffectID >= -4) {
				effectRef = SkillFWEffectPresentationRef{Space: SkillFWSpaceBuffEffect, ID: b.EffectID}
			}
			mods = append([]AttrModifier(nil), b.Mods...)
			replaceMods = true
			param1 = float32(b.TickValue)
			srcAtk = b.SourceAtkSnapshot
		}
		skipFirst := e.inStage && e.CurrentActor == holder && !isDebuffBuffState(b.StateID)
		st := &SkillFWStatusInstance{
			StateID:           b.StateID,
			Space:             SkillFWSpaceBuffState,
			Source:            holderRef,
			Applied:           SkillFWAppliedPayload{Value: int64(b.TickValue)},
			Remaining:         SkillFWLifetime{Total: b.Duration, Remaining: b.Duration},
			IsNew:             true,
			IsDebuff:          isDebuffBuffState(b.StateID),
			SkipFirstTick:     skipFirst,
			ShieldTick:        shieldTick,
			Uses:              b.Uses,
			Label:             label,
			Mods:              mods,
			ReplaceMods:       replaceMods,
			Param1:            param1,
			SourceAtkSnapshot: srcAtk,
			EffectRef:         effectRef,
			Provenance:        prov,
		}
		addLines = append(addLines, SkillFWDeltaLine{
			Field:      SkillFWFieldStatus,
			Op:         SkillFWDeltaAdd,
			Value:      int64(b.TickValue),
			Buff:       st,
			EffectRef:  effectRef,
			Provenance: prov,
		})
	}
	addOut, _, addOK := rt.ApplyActiveBuffDeltaLocked(holder, holder, nil, addLines)
	if !addOK {
		return 0
	}
	return addOut.AppliedLines
}
