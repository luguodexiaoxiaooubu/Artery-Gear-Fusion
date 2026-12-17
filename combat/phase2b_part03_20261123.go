package combat

import (
	"math"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART03", phase2bPart03Rules)
}

func part03ResolveItemShowStateID(overviewID, level, itemShow, fallback int32) int32 {
	for _, sp := range ActiveBuffSpecsForSkill(overviewID, level) {
		if sp.ItemShowID == itemShow && sp.StateID > 0 {
			return sp.StateID
		}
	}
	return fallback
}

func part03HasInfluenceState(f *CombatFighter, inf int32) bool {
	if f == nil || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == inf {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == inf {
				return true
			}
		}
	}
	return false
}

func part03BuffMatchesInfluence(b *CombatBuff, inf int32) bool {
	if b == nil || b.Duration < 0 {
		return false
	}
	if b.StateID == inf {
		return true
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == inf {
		return true
	}
	return false
}

func part03SnapshotInfluence(f *CombatFighter, inf int32) (maxSeq uint64, existed bool, oldDur int32) {
	if f == nil {
		return 0, false, 0
	}
	for _, b := range f.Buffs {
		if !part03BuffMatchesInfluence(b, inf) {
			continue
		}
		existed = true
		if b.Application.Seq >= maxSeq {
			maxSeq = b.Application.Seq
			oldDur = b.Duration
		}
	}
	return maxSeq, existed, oldDur
}

func part03MaxAppSeqByInf(f *CombatFighter, inf int32) uint64 {
	seq, _, _ := part03SnapshotInfluence(f, inf)
	return seq
}

func part03RevertInfluenceUpdate(e *CombatEngine, f *CombatFighter, inf int32, preSeq uint64, preExisted bool, preOldDur int32) {
	if f == nil || len(f.Buffs) == 0 {
		return
	}
	if !preExisted {
		e.removeFighterBuffsLocked(f, "part03_revert_inf", func(b *CombatBuff) bool {
			return part03BuffMatchesInfluence(b, inf) && b.Application.Seq > preSeq
		})
		return
	}
	for _, b := range f.Buffs {
		if part03BuffMatchesInfluence(b, inf) && b.Application.Seq > preSeq {
			b.Duration = preOldDur
		}
	}
}

func part03TargetDodgedOrDeflected(t *CombatFighter, res *SkillExecutionResult) bool {
	if t == nil || res == nil {
		return false
	}
	for _, d := range res.DeflectedUnits {
		if d.Side == t.Side && d.Pos == t.Position {
			return true
		}
	}
	for _, h := range res.TargetHits {
		if h.Side == t.Side && h.PosIndex == t.Position && h.IsDodged() {
			return true
		}
	}
	return false
}

func part03HasResistEffectFor(e *CombatEngine, t *CombatFighter) bool {
	if e == nil || t == nil {
		return false
	}
	side := string(t.Side)
	for _, w := range e.stagePostEffects {
		if w.Side == side && w.Pos == t.Position && w.EffectID == PseudoBuffEffectResist {
			return true
		}
	}
	return false
}

func part03MeiyingRule(requireGain, cleanseAllies bool) SkillFullModifierRule {
	rates := [6]float64{0.08, 0.08, 0.11, 0.11, 0.11, 0.15}
	rule := SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, passiveSk *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side || passiveSk == nil {
				return
			}
			if requireGain && part01CountGainBuffs(defender) <= 0 {
				return
			}
			push := float32(rates[part03LvIdx(passiveSk, len(rates))])
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(defender.Side)) {
				if ally != nil && !ally.IsDead {
					e.addProceedingLocked(ally, push)
				}
			}
		},
	}
	if cleanseAllies {
		// 15017214 EW30 原文：为全体己方目标解除 1 个减益状态，其后赋予全体友方目标〈攻击力上升〉和〈受伤减轻〉状态…
		// 在 PreCast（增益赋予前）执行全体清 1 减益，确保先清不可强化等减益且不破坏 skillall_part02 4 条规则契约。
		rule.PreCast = func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally != nil && !ally.IsDead {
					e.ExecuteDispelLocked(ally, 2, 1)
				}
			}
		}
	}
	return rule
}

func part03EnsureInfluenceMinDur(f *CombatFighter, inf int32, afterSeq uint64, minDur int32) {
	if f == nil || minDur <= 0 {
		return
	}
	for _, b := range f.Buffs {
		if part03BuffMatchesInfluence(b, inf) && b.Application.Seq > afterSeq && b.Duration > 0 && b.Duration < minDur {
			b.Duration = minDur
		}
	}
}

func part03NanainS2Rule(allyShield bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			snap := part03Mod178Snap{
				preSelfShieldSeq: part03MaxAppSeqByInf(actor, 5099),
				targets:          make(map[part03BattleActorKey]part03Mod178TargetSnap, len(targets)),
			}
			for _, t := range targets {
				if t == nil || t.Side == actor.Side {
					continue
				}
				atkSeq, atkEx, atkDur := part03SnapshotInfluence(t, 101)
				hitSeq, hitEx, hitDur := part03SnapshotInfluence(t, 114)
				snap.targets[part03ActorKey(e, t)] = part03Mod178TargetSnap{
					preAtkSeq:     atkSeq,
					preAtkExisted: atkEx,
					preAtkOldDur:  atkDur,
					preHitSeq:     hitSeq,
					preHitExisted: hitEx,
					preHitOldDur:  hitDur,
					preTauntSeq:   part03MaxAppSeqByInf(t, 5107),
				}
			}
			e.part03RuntimeStateLocked().mod178Snap[part03ActorKey(e, actor)] = snap
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			snap := e.part03RuntimeStateLocked().mod178Snap[part03ActorKey(e, actor)]
			// 无论通用 Desc2 路径是否先挂了 1 回合护盾，此处均按 2 回合 / 16% MaxHP 取 max 幂等落盘。
			part03GrantAllyShield(e, actor, actor, 2, 0.16, "part03:150178:selfshield")
			if allyShield {
				var best *CombatFighter
				var bestAtk int32
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
					if ally == nil || ally.IsDead || ally == actor {
						continue
					}
					if a := ally.EffectiveAtk(); best == nil || a > bestAtk {
						best = ally
						bestAtk = a
					}
				}
				if best != nil {
					part03GrantAllyShield(e, actor, best, 2, 0.16, "part03:15017804:allyshield")
				}
			}
			atkStateID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999201, 50000017)
			hitStateID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999214, 50000065)
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || part03TargetDodgedOrDeflected(t, res) {
					continue
				}
				ts := snap.targets[part03ActorKey(e, t)]
				part03EnsureInfluenceMinDur(t, 5107, ts.preTauntSeq, 2)
				gotAtk := part03MaxAppSeqByInf(t, 101) > ts.preAtkSeq
				gotHit := part03MaxAppSeqByInf(t, 114) > ts.preHitSeq
				if gotAtk && gotHit {
					pick := e.rollUniformIndexLocked(t, 2, SkillFWRollAxisTargetSelection, "part03:150178:oneof2", "part03:150178", 0)
					if pick == 0 {
						part03RevertInfluenceUpdate(e, t, 114, ts.preHitSeq, ts.preHitExisted, ts.preHitOldDur)
						part03EnsureInfluenceMinDur(t, 101, ts.preAtkSeq, 2)
					} else {
						part03RevertInfluenceUpdate(e, t, 101, ts.preAtkSeq, ts.preAtkExisted, ts.preAtkOldDur)
						part03EnsureInfluenceMinDur(t, 114, ts.preHitSeq, 2)
					}
					continue
				}
				if gotAtk {
					part03EnsureInfluenceMinDur(t, 101, ts.preAtkSeq, 2)
					continue
				}
				if gotHit {
					part03EnsureInfluenceMinDur(t, 114, ts.preHitSeq, 2)
					continue
				}
				if !gotAtk && !gotHit && !part03HasResistEffectFor(e, t) {
					pick := e.rollUniformIndexLocked(t, 2, SkillFWRollAxisTargetSelection, "part03:150178:oneof2fill", "part03:150178", 0)
					sid := atkStateID
					if pick == 1 {
						sid = hitStateID
					}
					e.applyStateWithResistGateLocked(actor, t, sid, 100, 2, stateApplyOptions{
						Cause:            "part03:150178:oneof2:res",
						Label:            "part03:150178:oneof2",
						LegacyHostile:    true,
						QueueResistFloat: true,
					})
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.part03RuntimeStateLocked().mod178Snap, part03ActorKey(e, actor))
			}
		},
	}
}

func part03KattyS3Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			preSeq, preEx, preDur := part03SnapshotInfluence(actor, 10004)
			e.part03RuntimeStateLocked().mod190HOTSnap[part03ActorKey(e, actor)] = part03Mod190HOTSnap{
				preSeq:     preSeq,
				preExisted: preEx,
				preOldDur:  preDur,
			}
			atkID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999001, 40102124)
			part01ApplySelfBuff(e, actor, atkID, 3, "part03:150190:atkup")
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			snap := e.part03RuntimeStateLocked().mod190HOTSnap[part03ActorKey(e, actor)]
			if !isExtraAction {
				if part03MaxAppSeqByInf(actor, 10004) > snap.preSeq {
					part03RevertInfluenceUpdate(e, actor, 10004, snap.preSeq, snap.preExisted, snap.preOldDur)
				}
				return
			}
			if !part03HasInfluenceState(actor, 10004) {
				hotID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999804, 40402154)
				part01ApplySelfBuff(e, actor, hotID, 1, "part03:150190:hot")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.part03RuntimeStateLocked().mod190HOTSnap, part03ActorKey(e, actor))
			}
		},
	}
}

var phase2bPart03Rules = map[int32]SkillFullModifierRule{
	15016201: {
		// HERO-P1-28: 改挂 PostCastAfterReset，确保拉莉斯自身那份 +3%/+5% 推条在 Proceeding=0 之后生效不被抹除。
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || sk == nil {
				return
			}
			if _, ok := e.buffStateInfluenceLocked(actor, func(inf int32) bool { return inf == 5007 }); !ok {
				return
			}
			// 50162211 is already handled by skillall_part02_rules in after-action; only fill other bsInfluence=5007 variants (e.g. 50162610).
			if part03HasState(actor, 50162211) {
				return
			}
			push := []float32{0.03, 0.03, 0.03, 0.03, 0.05, 0.05}[part03LvIdx(sk, 6)]
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally != nil && !ally.IsDead {
					e.addProceedingLocked(ally, push)
				}
			}
		},
	},
	15016504: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part01ApplySelfBuff(e, actor, 50165210, 2, "part03:15016504:reflect")
		},
	},
	15017202: part03MeiyingRule(true, false),
	15017204: part03MeiyingRule(true, false),
	15017211: part03MeiyingRule(false, false),
	15017212: part03MeiyingRule(false, false),
	15017213: part03MeiyingRule(false, false),
	15017214: part03MeiyingRule(false, true),
	15017401: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			_, hasSpdUp := e.buffStateInfluenceLocked(actor, func(inf int32) bool { return inf == 9 })
			snap := part03Mod17401Snap{
				hasSpdUp:      hasSpdUp,
				preDefDownSeq: make(map[part03BattleActorKey]uint64, len(targets)),
			}
			for _, t := range targets {
				if t != nil && t.Side != actor.Side {
					snap.preDefDownSeq[part03ActorKey(e, t)] = part03MaxAppSeqByInf(t, 102)
				}
			}
			e.part03RuntimeStateLocked().mod17401Snap[part03ActorKey(e, actor)] = snap
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			snap, ok := e.part03RuntimeStateLocked().mod17401Snap[part03ActorKey(e, actor)]
			if !ok || !snap.hasSpdUp {
				return
			}
			base := []int{20, 20, 30, 30, 40, 40}[part03LvIdx(sk, 6)]
			want := base + 30
			needPct := int32(math.Round(float64(want-base) / float64(100-base) * 100.0))
			defDownID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999202, 50000033)
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || part03TargetDodgedOrDeflected(t, res) {
					continue
				}
				if part03MaxAppSeqByInf(t, 102) > snap.preDefDownSeq[part03ActorKey(e, t)] {
					continue
				}
				if part03HasResistEffectFor(e, t) {
					continue
				}
				if !e.rollActiveBuffProbabilityLocked(t, needPct, "part03:15017401:defdn", 0) {
					continue
				}
				e.applyStateWithResistGateLocked(actor, t, defDownID, 100, 2, stateApplyOptions{
					Cause:            "part03:15017401:defdn:res",
					Label:            "part03:15017401:defdn",
					LegacyHostile:    true,
					QueueResistFloat: true,
				})
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.part03RuntimeStateLocked().mod17401Snap, part03ActorKey(e, actor))
			}
		},
	},
	15017802: part03NanainS2Rule(false),
	15017804: part03NanainS2Rule(true),
	15019003: part03KattyS3Rule(),
	15019004: part03KattyS3Rule(),
	15019012: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && sk != nil {
				atkID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999001, 40102124)
				part01ApplySelfBuff(e, actor, atkID, 3, "part03:15019012:atkup")
			}
		},
	},
	15019201: {
		OverridePower: func(_ *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, segSumEff float64) (float64, float64, bool) {
			if actor == nil || sk == nil || actor.Shield <= 0 {
				return 0, 0, false
			}
			atkRates := [8]float64{1.06, 1.113, 1.113, 1.166, 1.166, 1.272, 1.272, 1.378}
			shieldRates := [8]float64{1.272, 1.336, 1.336, 1.399, 1.399, 1.526, 1.526, 1.654}
			idx := part03LvIdx(sk, len(atkRates))
			bp := float64(actor.EffectiveAtk())*atkRates[idx] + float64(actor.Shield)*shieldRates[idx]
			mul := 1.0
			if segSumEff > 0 {
				mul = 1.0 / segSumEff
			}
			return bp, mul, true
		},
	},
}
