package combat

import (
	"sync"

	"server/config"
)

const (
	phase3bS02StateAtkUp        int32 = 50000001 // 攻击力上升 (50999001)
	phase3bS02StateDefUp        int32 = 50000005 // 防御力上升 (50999002)
	phase3bS02StateCritUp       int32 = 50000009 // 暴击率上升 (50999003)
	phase3bS02StateSpdUp        int32 = 50000013 // 速度上升 (50999009)
	phase3bS02StateAtkDown      int32 = 50000017 // 攻击力下降 (50999201)
	phase3bS02StateDefDown      int32 = 50000033 // 防御力下降 (50999202)
	phase3bS02StateSpdDown      int32 = 50000049 // 速度下降 (50999209)
	phase3bS02StateHitDown      int32 = 50000065 // 命中率下降 (50999214)
	phase3bS02StateInvincible   int32 = 50000101 // 无敌 (50999501)
	phase3bS02StateStun         int32 = 50000201 // 眩晕 (50999602)
	phase3bS02StateTaunt        int32 = 50000211 // 挑衅 (50999607)
	phase3bS02StateDowntime     int32 = 50000221 // 宕机 (50999601)
	phase3bS02StateMark         int32 = 50000251 // 标记 (50999604)
	phase3bS02StateCorrosion    int32 = 50000311 // 腐蚀 (50999801)
	phase3bS02StateElectric     int32 = 50000331 // 电击 (50999802)
	phase3bS02StateImmunity     int32 = 50000371 // 免疫 (50999503)
	phase3bS02StateResUp        int32 = 50000393 // 状态抵抗上升 (50999011)
	phase3bS02StateDmgReduction int32 = 50000401 // 受伤减轻 (50999511)
	phase3bS02StateCounter      int32 = 50093842 // 反击率上升 (50999013)

	phase3bS02State15102606AtkUp  int32 = 150102604 // 攻击力上升50%，不能被解除 (50999051)
	phase3bS02State15102606CritUp int32 = 150102605 // 暴击率上升50%，不能被解除 (50999053)
)

var (
	phase3bS02Pool6809 = [6]int32{
		phase3bS02StateAtkUp,
		phase3bS02StateDefUp,
		phase3bS02StateCritUp,
		phase3bS02StateImmunity,
		phase3bS02StateSpdUp,
		phase3bS02StateDmgReduction,
	}
	phase3bS02Pool6909 = [6]int32{
		phase3bS02StateAtkUp,
		phase3bS02StateDefUp,
		phase3bS02StateCritUp,
		phase3bS02StateImmunity,
		phase3bS02StateSpdUp,
		phase3bS02StateResUp,
	}
)

type phase3bS02ActorSkillKey struct {
	ref SkillFWActorRef
	ov  int32
}

type phase3bS02EngineState struct {
	mu               sync.Mutex
	preSeq           map[part04BattleActorKey]uint64
	prePostEffLen    map[part04BattleActorKey]int
	preMarked        map[part04BattleActorKey]map[*CombatFighter]bool
	castCounts       map[phase3bS02ActorSkillKey]int32
	immortalStunPend map[part04BattleActorKey]bool
	crackTurnCounts  map[part04BattleActorKey]int32
	amberTurnCounts  map[part04BattleActorKey]int32
	defZeroActive    map[part04BattleActorKey]bool
}

func (e *CombatEngine) phase3bS02StateLocked() *phase3bS02EngineState {
	if e == nil {
		return nil
	}
	if st := e.phase3bS02State.Load(); st != nil {
		return st
	}
	st := &phase3bS02EngineState{
		preSeq:           make(map[part04BattleActorKey]uint64),
		prePostEffLen:    make(map[part04BattleActorKey]int),
		preMarked:        make(map[part04BattleActorKey]map[*CombatFighter]bool),
		castCounts:       make(map[phase3bS02ActorSkillKey]int32),
		immortalStunPend: make(map[part04BattleActorKey]bool),
		crackTurnCounts:  make(map[part04BattleActorKey]int32),
		amberTurnCounts:  make(map[part04BattleActorKey]int32),
		defZeroActive:    make(map[part04BattleActorKey]bool),
	}
	if e.phase3bS02State.CompareAndSwap(nil, st) {
		return st
	}
	return e.phase3bS02State.Load()
}

func init() {
	RegisterSkillFullModifierPartition("PART04", phase3bS02Rules)
}

var phase3bS02Rules = map[int32]SkillFullModifierRule{
	// Conditional crit (Corrosion-gated) + strip bogus Desc2 50999801 leak.
	15102702: phase3bS02Skill15102702Rule(),

	// 15% extra turn (mirroring 15106999) + restore 100% SpdDown 2t (active_buffs misreads 15% from extra-turn clause).
	// 15106902 / 15106904 migrated to skillall_batch_b_20261127.go.

	// Conditional / multi-clause Desc2 gates (PreCast seq + PostCastPreSnapshot stripping).
	15101501: phase3bS02DispelGatedElectricRule(),
	15103304: phase3bS02MarkGatedDebuffRule(phase3bS02StateDefDown, 102, 50999202),
	15103408: phase3bS02MarkGatedDebuffRule(phase3bS02StateSpdDown, 109, 50999209),
	15103413: phase3bS02MarkGatedDebuffRule(phase3bS02StateDefDown, 102, 50999202),
	15103414: phase3bS02MarkGatedDebuffRule(phase3bS02StateHitDown, 114, 50999214),
	15103407: phase3bS02OneOfTwoAccOrSpdRule(),
	15105902: phase3bS02FromCast2DebuffRule(phase3bS02StateDefDown, 102, 50999202),
	15105904: phase3bS02FromCast2DebuffRule(phase3bS02StateDefDown, 102, 50999202),
	15106002: phase3bS02FromCast2DebuffRule(phase3bS02StateAtkDown, 101, 50999201),
	15106004: phase3bS02FromCast2DebuffRule(phase3bS02StateAtkDown, 101, 50999201),
	// 15107307, 15110001, 15101603, 15107206..15107315 migrated to skillall_batch_b_20261127.go.
	15102605: phase3bS02HitCleanseSpdUp2tCDRule(),
	// 15108205 on-hit +10% self push is already executed by attacked_events_t296.go.
	15103403: phase3bS02Heal25MaxHPRule(),
	15103504: phase3bS02CleanseSuccessSelfPushRule(0.15),
	15107205: phase3bS02RandomAllyPushAndAssistRule(0.10),
	15107308: phase3bS02RandomAllyPushAndAssistRule(0.10),
	15110103: phase3bS02HorrorShowChaseRule(),
	15108711: phase3bS02Skill15108711Rule(),
	15101507: phase3bS02GunnerCounterDebuffRule(15101507),
	15105007: phase3bS02GunnerCounterDebuffRule(15105007),
	15105207: phase3bS02GunnerCounterDebuffRule(15105207),
	15103402: phase3bS02OctopusFiveDebuffsRule(),
}

// --- Shared Helpers ---

func phase3bS02RecordPreSeq(e *CombatEngine, actor *CombatFighter) uint64 {
	if e == nil || actor == nil {
		return 0
	}
	st := e.phase3bS02StateLocked()
	st.mu.Lock()
	defer st.mu.Unlock()
	k := part04Key(e, actor)
	st.preSeq[k] = e.buffApplySeq
	st.prePostEffLen[k] = len(e.stagePostEffects)
	return e.buffApplySeq
}

func phase3bS02TakePreSeq(e *CombatEngine, actor *CombatFighter) (uint64, int) {
	if e == nil || actor == nil {
		return 0, 0
	}
	st := e.phase3bS02StateLocked()
	st.mu.Lock()
	defer st.mu.Unlock()
	k := part04Key(e, actor)
	seq := st.preSeq[k]
	effLen := st.prePostEffLen[k]
	delete(st.preSeq, k)
	delete(st.prePostEffLen, k)
	return seq, effLen
}

func phase3bS02StripAppliedAfterSeq(e *CombatEngine, f *CombatFighter, preSeq uint64, pred func(*CombatBuff) bool) {
	e.removeFighterBuffsLocked(f, "phase3b_s02_strip", func(b *CombatBuff) bool {
		return b.Application.Seq > preSeq && pred(b)
	})
}

func phase3bS02TargetDodgedOrDeflected(res *SkillExecutionResult, target *CombatFighter) bool {
	if target == nil || target.IsDead {
		return true
	}
	if part04DeflectCountFromRes(res, target.Side, target.Position) {
		return true
	}
	if res != nil {
		for _, hit := range res.TargetHits {
			if hit.Side == target.Side && hit.PosIndex == target.Position && hit.IsDodged() {
				return true
			}
		}
	}
	return false
}

func phase3bS02ApplyDebuffWithResist(e *CombatEngine, actor, target *CombatFighter, stateID, dur, probPct int32, label string, ordinal uint16) bool {
	if e == nil || actor == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	if probPct < 100 && !e.rollActiveBuffProbabilityLocked(target, probPct, label+":prob", ordinal) {
		return false
	}
	return e.applyStateWithResistGateLocked(actor, target, stateID, probPct, dur, stateApplyOptions{
		Cause:              label,
		Ordinal:            ordinal,
		Label:              label,
		LegacyHostile:      true,
		QueueResistFloat:   true,
		IncludeAtkSnapshot: true,
	})
}

func phase3bS02HasPostEffectFor(e *CombatEngine, startIdx int, side UnitSide, pos int32, effectID int32) bool {
	if e == nil || startIdx < 0 || startIdx >= len(e.stagePostEffects) {
		return false
	}
	wantSide := string(side)
	for _, w := range e.stagePostEffects[startIdx:] {
		if w.EffectID == effectID && (side == "" || (w.Side == wantSide && w.Pos == pos)) {
			return true
		}
	}
	return false
}

func phase3bS02HasStateOrInfluence(b *CombatBuff, stateID, inf, itemShow int32) bool {
	if b == nil {
		return false
	}
	if b.StateID == stateID {
		return true
	}
	if inf != 0 && part04StateHasInfluence(b.StateID, inf) {
		return true
	}
	if itemShow != 0 && part04StateItemShow(b.StateID) == itemShow {
		return true
	}
	return false
}

// --- Per-Skill Rules ---

// 15102702: 若目标处于 腐蚀 状态，命中时必定触发暴击；剥离配表 Desc2=50999801 的误挂腐蚀。
func phase3bS02Skill15102702Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			phase3bS02RecordPreSeq(e, actor)
			for _, t := range targets {
				if part04HasInfluence(t, 10001) {
					part04PulseCrit(e, actor, 10000)
					return
				}
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			preSeq, _ := phase3bS02TakePreSeq(e, actor)
			for _, t := range targets {
				phase3bS02StripAppliedAfterSeq(e, t, preSeq, func(b *CombatBuff) bool {
					return phase3bS02HasStateOrInfluence(b, phase3bS02StateCorrosion, 10001, 50999801)
				})
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	}
}

// phase3bS02ExtraTurn15Rule migrated to skillall_batch_b_20261127.go.

// 15101501: 解除目标 1 个增益状态。解除成功时，对目标额外造成 电击 状态，持续 2 回合。
func phase3bS02DispelGatedElectricRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			phase3bS02RecordPreSeq(e, actor)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			preSeq, effLen := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil {
				return
			}
			for _, t := range targets {
				if t == nil {
					continue
				}
				if !phase3bS02HasPostEffectFor(e, effLen, t.Side, t.Position, BuffEffectDispelBuff) {
					phase3bS02StripAppliedAfterSeq(e, t, preSeq, func(b *CombatBuff) bool {
						return phase3bS02HasStateOrInfluence(b, phase3bS02StateElectric, 10002, 50999802)
					})
				}
			}
		},
	}
}

// 15103304 / 15103408 / 15103413 / 15103414: 造成标记 2t；若目标已处于标记状态，才造成第 2 个减益。
func phase3bS02MarkGatedDebuffRule(secondState, secondInf, secondItemShow int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			phase3bS02RecordPreSeq(e, actor)
			snap := make(map[*CombatFighter]bool, len(targets))
			for _, t := range targets {
				if t != nil {
					snap[t] = part04HasInfluence(t, 5104)
				}
			}
			st := e.phase3bS02StateLocked()
			st.mu.Lock()
			st.preMarked[part04Key(e, actor)] = snap
			st.mu.Unlock()
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			preSeq, effLen := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil || sk == nil {
				return
			}
			st := e.phase3bS02StateLocked()
			st.mu.Lock()
			k := part04Key(e, actor)
			snap := st.preMarked[k]
			delete(st.preMarked, k)
			st.mu.Unlock()
			for i, t := range targets {
				if t == nil {
					continue
				}
				wasMarked := snap[t]
				if !wasMarked {
					phase3bS02StripAppliedAfterSeq(e, t, preSeq, func(b *CombatBuff) bool {
						return !phase3bS02HasStateOrInfluence(b, phase3bS02StateMark, 5104, 50999604)
					})
				}
				if phase3bS02TargetDodgedOrDeflected(res, t) || t.Side == actor.Side {
					continue
				}
				resisted := phase3bS02HasPostEffectFor(e, effLen, t.Side, t.Position, PseudoBuffEffectResist)
				hasMarkAfter := false
				hasSecondAfter := false
				for _, b := range t.Buffs {
					if b == nil || b.Application.Seq <= preSeq {
						continue
					}
					if phase3bS02HasStateOrInfluence(b, phase3bS02StateMark, 5104, 50999604) {
						hasMarkAfter = true
					}
					if phase3bS02HasStateOrInfluence(b, secondState, secondInf, secondItemShow) {
						hasSecondAfter = true
					}
				}
				if !hasMarkAfter && !resisted {
					phase3bS02ApplyDebuffWithResist(e, actor, t, phase3bS02StateMark, 2, 100, "part04:"+itoa32(sk.OverviewID)+":mark", uint16(i))
				}
				if wasMarked && !hasSecondAfter && !resisted {
					phase3bS02ApplyDebuffWithResist(e, actor, t, secondState, 2, 100, "part04:"+itoa32(sk.OverviewID)+":second", uint16(i))
				}
			}
		},
	}
}

// 15103407: 对每名敌人分别产生 命中率下降 或 速度下降 状态，持续 2 回合。
func phase3bS02OneOfTwoAccOrSpdRule() SkillFullModifierRule {
	pool := [2]int32{phase3bS02StateHitDown, phase3bS02StateSpdDown}
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			phase3bS02RecordPreSeq(e, actor)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			preSeq, _ := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil {
				return
			}
			for i, t := range targets {
				if t == nil {
					continue
				}
				phase3bS02StripAppliedAfterSeq(e, t, preSeq, func(b *CombatBuff) bool {
					return phase3bS02HasStateOrInfluence(b, phase3bS02StateSpdDown, 109, 50999209) ||
						phase3bS02HasStateOrInfluence(b, phase3bS02StateHitDown, 114, 50999214)
				})
				if phase3bS02TargetDodgedOrDeflected(res, t) || t.Side == actor.Side {
					continue
				}
				pick := e.rollUniformIndexLocked(t, int32(len(pool)), SkillFWRollAxisTrigger, "part04:15103407:pick", "part04:15103407", uint16(i))
				phase3bS02ApplyDebuffWithResist(e, actor, t, pool[pick], 2, 100, "part04:15103407:debuff", uint16(i))
			}
		},
	}
}

// 15105902 / 15105904 / 15106002 / 15106004: 从第2次使用开始，追加造成 防御力下降 / 攻击力下降 2t。
func phase3bS02FromCast2DebuffRule(debuffState, debuffInf, debuffItem int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil || sk == nil {
				return
			}
			phase3bS02RecordPreSeq(e, actor)
			st := e.phase3bS02StateLocked()
			st.mu.Lock()
			ck := phase3bS02ActorSkillKey{ref: t35ActorRefForEngineLocked(e, actor), ov: sk.OverviewID}
			st.castCounts[ck]++
			st.mu.Unlock()
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			preSeq, _ := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil || sk == nil {
				return
			}
			st := e.phase3bS02StateLocked()
			st.mu.Lock()
			ck := phase3bS02ActorSkillKey{ref: t35ActorRefForEngineLocked(e, actor), ov: sk.OverviewID}
			cnt := st.castCounts[ck]
			st.mu.Unlock()
			if cnt >= 2 {
				return
			}
			for _, t := range targets {
				phase3bS02StripAppliedAfterSeq(e, t, preSeq, func(b *CombatBuff) bool {
					return phase3bS02HasStateOrInfluence(b, debuffState, debuffInf, debuffItem)
				})
			}
		},
	}
}

// phase3bS02Skill15107307Rule migrated to skillall_batch_b_20261127.go.

// phase3bS02PreHitSpdDownAtkDownRule migrated to skillall_batch_b_20261127.go.

// 15102605: 受到攻击时，若自身处于减益状态，则清除所有减益状态，并赋予自身 速度上升 2t，冷却时间 2 回合。
func phase3bS02HitCleanseSpdUp2tCDRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
				return
			}
			if passiveSk.CurrentCD > 0 || t239DebuffCount(defender) <= 0 {
				return
			}
			removed := e.ExecuteDispelLocked(defender, 2, -1)
			if len(removed) == 0 {
				return
			}
			part04ApplyBuffDirect(e, defender, defender, phase3bS02StateSpdUp, 2, "part04:15102605:spdup")
			cd := passiveSk.Cooldown
			if cd <= 0 {
				cd = 2
			}
			passiveSk.CurrentCD = cd
		},
	}
}

// phase3bS02PostCastDebuffRule migrated to skillall_batch_b_20261127.go.

// 15103403: 为全体己方目标恢复最大生命值的25%，并赋予目标防御力上升状态，持续 2 回合。
func phase3bS02Heal25MaxHPRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			phase3bS02RecordPreSeq(e, actor)
		},
		OverridePower: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, segSumEff float64) (float64, float64, bool) {
			if target == nil {
				return 0, 0, false
			}
			mul := 1.0
			if segSumEff > 0 {
				mul = 1.0 / segSumEff
			}
			return float64(target.EffectiveMaxHP()) * 0.25, mul, true
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			preSeq, _ := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil {
				return
			}
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				hasDefUp := false
				for _, b := range ally.Buffs {
					if b != nil && b.Application.Seq > preSeq && phase3bS02HasStateOrInfluence(b, phase3bS02StateDefUp, 2, 50999002) {
						hasDefUp = true
						break
					}
				}
				if !hasDefUp {
					part04ApplyBuffDirect(e, actor, ally, phase3bS02StateDefUp, 2, "part04:15103403:defup")
				}
			}
		},
	}
}

// 15103504: 为全体己方目标清除 1 个减益状态（t199），解除成功时推进自身行动条 15% 。
func phase3bS02CleanseSuccessSelfPushRule(push float32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			phase3bS02RecordPreSeq(e, actor)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			st := e.phase3bS02StateLocked()
			st.mu.Lock()
			effLen := st.prePostEffLen[part04Key(e, actor)]
			st.mu.Unlock()
			// t199 misclassifies 15103504 ("施法强化全体友军，为全体己方目标清除 1 个减益状态") as
			// TargetType=1 (because "强化" precedes "减益"), so cleanse all living allies here if not yet cleansed.
			if !phase3bS02HasPostEffectFor(e, effLen, "", 0, BuffEffectCleanseDebuff) {
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					e.ExecuteDispelLocked(ally, 2, 1)
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			_, effLen := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			cleansed := phase3bS02HasPostEffectFor(e, effLen, "", 0, BuffEffectCleanseDebuff)
			var prePushed float32
			if !isExtraAction {
				if t156Gauge := e.t156EnemyCastGaugeLocked(actor, sk); t156Gauge > 0 {
					prePushed = float32(t156Gauge)
				} else if p, ok := t103SelfGaugePush(sk); ok && p > 0 {
					prePushed = p
				}
			}
			if !cleansed {
				if prePushed > 0 {
					e.addProceedingBypassResistLocked(actor, -prePushed)
				}
				return
			}
			if prePushed <= 0 {
				e.addProceedingLocked(actor, push)
			}
		},
	}
}

// 15107205 / 15107308: 使随机 1 名可行动的友军行动条增加 10%（t125 已执行随机 1 名可行动友军援助攻击）。
func phase3bS02RandomAllyPushAndAssistRule(push float32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			var actionable []*CombatFighter
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally == actor || t225HasControl(ally) || fighterHasSkillLock(ally) {
					continue
				}
				actionable = append(actionable, ally)
			}
			if len(actionable) > 0 {
				pick := e.rollUniformIndexLocked(actor, int32(len(actionable)), SkillFWRollAxisTargetSelection, "part04:"+itoa32(sk.OverviewID)+":push", "part04:allypush", 0)
				e.addProceedingLocked(actionable[pick], push)
			}
		},
	}
}

// 15107206 / 15107208 / 15107309 / 15107311 / 15107313 / 15107315: 造成 N 个 腐蚀/电击 状态，持续 D 回合。
// phase3bS02MultiDOTRule migrated to skillall_batch_b_20261127.go.

// 15110103: 「恐怖节目」本体结算 —— 对全体敌方目标造成伤害，造成 攻击力下降 2t，并击退目标行动条 20% 。
func phase3bS02HorrorShowChaseRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for i, t := range targets {
				if phase3bS02TargetDodgedOrDeflected(res, t) || t.Side == actor.Side {
					continue
				}
				phase3bS02ApplyDebuffWithResist(e, actor, t, phase3bS02StateAtkDown, 2, 100, "part04:15110103:atkdown", uint16(i))
				e.addProceedingLocked(t, -0.20)
			}
		},
	}
}

// 15108711: 任意角色回合结束时，若自身生命低于 50%，则使自身防御力变为 0（ATK 上升无比例/持续，保持 fail-closed UNKNOWN）。
func phase3bS02Skill15108711Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if phase3bS02IsDefZeroForEngineLocked(e, holder) {
				return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: -100000}}
			}
			return nil
		},
	}
}

// --- Coordinator 1-line Hookup Helpers for Shared Engine Files & Already-Registered skills_full_mod_part04.go IDs ---

func phase3bS02IsDefZeroForEngineLocked(e *CombatEngine, f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || f.IsDead {
		return false
	}
	st := e.phase3bS02StateLocked()
	st.mu.Lock()
	defer st.mu.Unlock()
	return st.defZeroActive[part04Key(e, f)]
}

// phase3bS02DefZeroActive reports whether 15108711's DEF=0 condition is currently active
// on f (1-line hookup in buff_query.go:EffectiveDef for exact 0 vs floor 1).
func phase3bS02DefZeroActive(f *CombatFighter) bool {
	if f == nil || f.IsDead || skillFullFighterHoldsSkillLocked(f, 15108711) == nil {
		return false
	}
	return f.phase3bDefZeroActive
}

// phase3bS02Sync15102606BuffsLocked grants/clears undispellable AtkUp+CritUp (150102604/150102605)
// when all other allies are dead.
func (e *CombatEngine) phase3bS02Sync15102606BuffsLocked(holder *CombatFighter) {
	if e == nil || e.passivesDisabled || holder == nil || holder.IsDead {
		return
	}
	if skillFullFighterHoldsSkillLocked(holder, 15102606) == nil {
		return
	}
	solo := len(phase3OtherLivingAllies(e, holder)) == 0
	hasAtk := false
	hasCrit := false
	e.removeFighterBuffsLocked(holder, "phase3b_s02_15102606_sync", func(b *CombatBuff) bool {
		if b.StateID == phase3bS02State15102606AtkUp {
			if !solo {
				return true
			}
			hasAtk = true
		} else if b.StateID == phase3bS02State15102606CritUp {
			if !solo {
				return true
			}
			hasCrit = true
		}
		return false
	})
	if !solo {
		return
	}
	grant := func(stateID int32, label string) {
		spec := BuffSpecFromConfig(stateID, 0)
		if spec == nil {
			spec = &BuffSpec{StateID: stateID, Duration: 0}
		}
		spec.Duration = 0
		spec.Label = label
		spec.SourceSide = holder.Side
		spec.SourcePos = holder.Position
		e.applyBuffLocked(holder.Side, holder.Position, spec)
	}
	if !hasAtk {
		grant(phase3bS02State15102606AtkUp, "part04:15102606:atkup")
	}
	if !hasCrit {
		grant(phase3bS02State15102606CritUp, "part04:15102606:critup")
	}
}

// phase3bS02Skill15102606Rule replaces the inline 15102606 rule in skills_full_mod_part04.go:2668.
func phase3bS02Skill15102606Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && e != nil && defender != nil {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					if ally != defender {
						return part04ScaleDR(dmg, 20)
					}
				}
			}
			return dmg
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			e.phase3bS02Sync15102606BuffsLocked(holder)
			return nil
		},
	}
}

// phase3bS02NamedImmuneBlocks blocks 命中率下降 (bsInfluence=114) for 15102606
// via the centralized namedSkillImmunityTable in combat_immunity.go.
func phase3bS02NamedImmuneBlocks(f *CombatFighter, influence int32) bool {
	return namedSkillImmunityBlocksForIDs(f, influence, 15102606)
}

// phase3bS02ImmortalStunRule replaces part04ImmortalStunRule(false, true) for 15103412/15103507
// in skills_full_mod_part04.go:2681-2682 so cleanse-all / full-heal / max-CD runs AFTER 1t Stun ends.
func phase3bS02ImmortalStunRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, _ bool) int32 {
			if e == nil || defender == nil || dmg <= 0 || castSk == nil || castSk.IsPassive {
				return dmg
			}
			p04 := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			if p04.immortalUsed[k] {
				return dmg
			}
			if dmg >= defender.HP && defender.HP > 0 {
				p04.immortalUsed[k] = true
				st := e.phase3bS02StateLocked()
				st.mu.Lock()
				st.immortalStunPend[k] = true
				st.mu.Unlock()
				part04ApplyBuffDirect(e, defender, defender, phase3bS02StateStun, 1, "part04:immortal:stun")
				if defender.HP == 1 {
					return 0
				}
				return defender.HP - 1
			}
			return dmg
		},
	}
}

// phase3bS02OnStunExpiredLocked fires cleanse-all / full-heal / max-CD for 15103412/15103507
// when the 1t Stun expires in buff_tick.go:tickFighterBuffsLocked.
func (e *CombatEngine) phase3bS02OnStunExpiredLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || e.passivesDisabled {
		return
	}
	if skillFullFighterHoldsSkillLocked(f, 15103412, 15103507) == nil {
		return
	}
	st := e.phase3bS02StateLocked()
	k := part04Key(e, f)
	st.mu.Lock()
	pend := st.immortalStunPend[k]
	if pend {
		delete(st.immortalStunPend, k)
	}
	st.mu.Unlock()
	if !pend {
		return
	}
	e.removeFighterBuffsByTypeLocked(f, 2, -1)
	if f.EffectiveMaxHP() > f.HP {
		skillFullHealFighterLocked(e, f, f, f.EffectiveMaxHP()-f.HP, nil)
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		if s := f.Skills[slot]; s != nil && !s.IsPassive && s.Cooldown > 0 {
			s.CurrentCD = s.Cooldown
		}
	}
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
}

func (e *CombatEngine) phase3bS02BattleStartActorLocked(f *CombatFighter) {
	if e == nil || e.passivesDisabled || f == nil || f.IsDead {
		return
	}
	e.phase3bS02Sync15102606BuffsLocked(f)
}

// phase3bS02OnActorTurnEndLocked handles any-actor-turn-end clauses for
// 15106809/10, 15106909/10, and 15108711 (1-line hookup in turn_boundary_t35.go:onActorTurnEndLocked).
func (e *CombatEngine) phase3bS02OnActorTurnEndLocked(_ *CombatFighter) {
	if e == nil || e.passivesDisabled {
		return
	}
	allFighters := make([]*CombatFighter, 0, len(e.Players)+len(e.Enemies))
	allFighters = append(allFighters, skillFullSortedFightersLocked(e.Players)...)
	allFighters = append(allFighters, skillFullSortedFightersLocked(e.Enemies)...)
	for _, holder := range allFighters {
		if holder == nil || holder.IsDead {
			continue
		}
		e.phase3bS02TickCrackBossLocked(holder)
		e.phase3bS02TickAmberKnight15009384Locked(holder)
		e.phase3bS02TickDefZeroLocked(holder)
	}
}

// phase3bS02TickAmberKnight15009384Locked implements Mode 4 #27 (G12-4 Amber Knight 15009384):
// every 3 global turn ends, grant a random living ally CounterRateUp (50093842) for 1 turn.
func (e *CombatEngine) phase3bS02TickAmberKnight15009384Locked(holder *CombatFighter) {
	if e == nil || e.passivesDisabled || holder == nil || holder.IsDead {
		return
	}
	sk := skillFullFighterHoldsSkillLocked(holder, 15009384)
	if sk == nil || sk.SkillLevel <= 0 {
		return
	}
	st := e.phase3bS02StateLocked()
	k := part04Key(e, holder)
	st.mu.Lock()
	st.amberTurnCounts[k]++
	cnt := st.amberTurnCounts[k]
	st.mu.Unlock()
	// [CALIBRATED-USER-AUTH-20261208] Mode 4 #27: periodic trigger every 3 global turns
	if cnt%3 != 0 {
		return
	}
	allies := part04SortedLivingTeam(e, holder.Side)
	if len(allies) == 0 {
		return
	}
	target := allies[e.rollUniformIndexLocked(holder, int32(len(allies)), SkillFWRollAxisTargetSelection, "part04:15009384:ally", "part04:15009384", uint16(cnt))]
	part04ApplyBuffDirect(e, holder, target, phase3bS02StateCounter, 1, "part04:15009384:counter")
}

func (e *CombatEngine) phase3bS02TickCrackBossLocked(holder *CombatFighter) {
	if e == nil || e.passivesDisabled || holder == nil {
		return
	}
	sk := skillFullFighterHoldsSkillLocked(holder, 15106809, 15106810, 15106909, 15106910)
	if sk == nil || sk.SkillLevel <= 0 {
		return
	}
	interval := int32(3)
	if sk.OverviewID == 15106810 || sk.OverviewID == 15106910 {
		interval = 2
	}
	st := e.phase3bS02StateLocked()
	k := part04Key(e, holder)
	st.mu.Lock()
	st.crackTurnCounts[k]++
	cnt := st.crackTurnCounts[k]
	st.mu.Unlock()
	if cnt%interval != 0 {
		return
	}
	allies := part04SortedLivingTeam(e, holder.Side)
	if len(allies) == 0 {
		return
	}
	if sk.OverviewID == 15106809 || sk.OverviewID == 15106810 {
		var mostDebuffed *CombatFighter
		bestCnt := 0
		for _, a := range allies {
			if c := t239DebuffCount(a); c > bestCnt {
				bestCnt = c
				mostDebuffed = a
			}
		}
		doCleanse := mostDebuffed != nil && e.rollUniformIndexLocked(holder, 2, SkillFWRollAxisTrigger, "part04:crackboss:mode", "part04:crackboss", uint16(cnt)) == 0
		if doCleanse {
			e.ExecuteDispelLocked(mostDebuffed, 2, 1)
			return
		}
		target := allies[e.rollUniformIndexLocked(holder, int32(len(allies)), SkillFWRollAxisTargetSelection, "part04:crackboss:ally", "part04:crackboss", uint16(cnt))]
		buffID := phase3bS02Pool6809[e.rollUniformIndexLocked(holder, int32(len(phase3bS02Pool6809)), SkillFWRollAxisTrigger, "part04:crackboss:buff", "part04:crackboss", uint16(cnt))]
		part04ApplyBuffDirect(e, holder, target, buffID, 2, "part04:"+itoa32(sk.OverviewID)+":buff")
		return
	}
	target := allies[e.rollUniformIndexLocked(holder, int32(len(allies)), SkillFWRollAxisTargetSelection, "part04:crackboss:ally", "part04:crackboss", uint16(cnt))]
	buffID := phase3bS02Pool6909[e.rollUniformIndexLocked(holder, int32(len(phase3bS02Pool6909)), SkillFWRollAxisTrigger, "part04:crackboss:buff", "part04:crackboss", uint16(cnt))]
	part04ApplyBuffDirect(e, holder, target, buffID, 2, "part04:"+itoa32(sk.OverviewID)+":buff")
}

func (e *CombatEngine) phase3bS02TickDefZeroLocked(holder *CombatFighter) {
	if e == nil || e.passivesDisabled || holder == nil {
		return
	}
	sk := skillFullFighterHoldsSkillLocked(holder, 15108711)
	if sk == nil || sk.SkillLevel <= 0 {
		return
	}
	mhp := holder.EffectiveMaxHP()
	below50 := mhp > 0 && int64(holder.HP)*2 < int64(mhp)
	st := e.phase3bS02StateLocked()
	k := part04Key(e, holder)
	st.mu.Lock()
	prev := st.defZeroActive[k]
	st.defZeroActive[k] = below50
	st.mu.Unlock()
	holder.phase3bDefZeroActive = below50
	if prev != below50 {
		e.skillFullRefreshFighterDerivedLocked(holder)
	}
}

// phase3bS02OnEnemyNonAttackCastLocked handles 15110103 chase 「恐怖节目」
// when an opposing unit uses a non-attack skill (1-line hookup in skillfw_live_cast.go:1195).
func (e *CombatEngine) phase3bS02OnEnemyNonAttackCastLocked(caster *CombatFighter, castSk *CombatSkill) {
	if e == nil || e.passivesDisabled || caster == nil || !h2IsNonAttackCast(castSk) {
		return
	}
	for _, holder := range e.t47LivingFoesLocked(caster) {
		if holder == nil || holder.IsDead || t225HasControl(holder) || fighterHasSkillLock(holder) {
			continue
		}
		var slot int32
		var passiveSk *CombatSkill
		for _, s := range skillFullSortedSkillSlots(holder) {
			if sk := holder.Skills[s]; sk != nil && sk.OverviewID == 15110103 && sk.SkillLevel > 0 {
				slot, passiveSk = s, sk
				break
			}
		}
		if passiveSk == nil {
			continue
		}
		syn := skillFWCloneLiveSkill(passiveSk)
		syn.IsPassive = false
		tgt := caster
		if tgt.IsDead {
			tgt = part04FirstLivingEnemy(e, holder, nil)
		}
		if tgt != nil {
			part04RunExtraSkill(e, holder, slot, syn, tgt.Position, 4, false, false, "part04:15110103:chase")
		}
	}
}

// 15101507 / 15105007 / 15105207: 受到单体攻击时，随机附加 1 个属性降低减益（2 回合，可抵抗，AoE 与偏斜/未命中不触发）。
func phase3bS02GunnerCounterDebuffRule(ovID int32) SkillFullModifierRule {
	pool := [4]int32{150101509, 150101510, 150101511, 150101512}
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, isGroup bool, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || isGroup || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || passiveSk == nil {
				return
			}
			pick := e.rollUniformIndexLocked(attacker, int32(len(pool)), SkillFWRollAxisTrigger, "part04:"+itoa32(ovID)+":pick", "part04:"+itoa32(ovID), 0)
			phase3bS02ApplyDebuffWithResist(e, defender, attacker, pool[pick], 2, 100, "part04:"+itoa32(ovID)+":debuff", 0)
		},
	}
}

// 15103402: 对每个命中的存活敌方分别随机施加 5 种减益之一，持续 2 回合（可抵抗）。
func phase3bS02OctopusFiveDebuffsRule() SkillFullModifierRule {
	pool := [5]int32{150103401, 150103402, 150103403, 150103404, 150103405}
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			phase3bS02RecordPreSeq(e, actor)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			preSeq, _ := phase3bS02TakePreSeq(e, actor)
			if e == nil || actor == nil {
				return
			}
			for i, t := range targets {
				if t == nil {
					continue
				}
				phase3bS02StripAppliedAfterSeq(e, t, preSeq, func(b *CombatBuff) bool {
					for _, id := range pool {
						if b.StateID == id {
							return true
						}
					}
					return false
				})
				if phase3bS02TargetDodgedOrDeflected(res, t) || t.Side == actor.Side {
					continue
				}
				pick := e.rollUniformIndexLocked(t, int32(len(pool)), SkillFWRollAxisTrigger, "part04:15103402:pick", "part04:15103402", uint16(i))
				phase3bS02ApplyDebuffWithResist(e, actor, t, pool[pick], 2, 100, "part04:15103402:debuff", uint16(i))
			}
		},
	}
}
