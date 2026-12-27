package combat

import (
	"runtime"
	"sync"
	"weak"

	"server/config"
	"server/skilltext"
)

func init() {
	RegisterSkillFullModifierPartition("PART04", phase3bS03Part04Rules)
}

type phase3bS03RoundPairKey struct {
	round part04BattleRoundKey
	other SkillFWActorRef
}

type phase3bS03RuntimeState struct {
	battleID       int32
	cageAtkDownSeq map[part04BattleActorKey]map[part04BattleActorKey]uint64
	cageCastDmg    map[part04BattleActorKey]int32
	s1701AtkSeq    map[part04BattleActorKey]map[part04BattleActorKey]uint64
	s1219CDRound   map[part04BattleRoundKey]bool
	s1219PushRound map[phase3bS03RoundPairKey]bool
	s1219AtkStacks map[part04BattleActorKey]int32
}

var (
	// #28（B6-T4 §3.2）：包级可变 map 不在 init 期分配（combat_no_pkg_make_map 门禁），
	// 改持锁懒初始化 —— 读 nil map / delete nil map 合法，只有写入前需要 make，
	// 分配时机从 init 推迟到首次真正使用，语义与原实现完全等价（同一把锁保护）。
	phase3bS03RuntimeMu  sync.Mutex
	phase3bS03RuntimeMap map[weak.Pointer[CombatEngine]]*phase3bS03RuntimeState
)

func newPhase3bS03RuntimeState(battleID int32) *phase3bS03RuntimeState {
	return &phase3bS03RuntimeState{
		battleID:       battleID,
		cageAtkDownSeq: make(map[part04BattleActorKey]map[part04BattleActorKey]uint64),
		cageCastDmg:    make(map[part04BattleActorKey]int32),
		s1701AtkSeq:    make(map[part04BattleActorKey]map[part04BattleActorKey]uint64),
		s1219CDRound:   make(map[part04BattleRoundKey]bool),
		s1219PushRound: make(map[phase3bS03RoundPairKey]bool),
		s1219AtkStacks: make(map[part04BattleActorKey]int32),
	}
}

func phase3bS03MaxAppSeqByInf(f *CombatFighter, inf int32) uint64 {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	var maxSeq uint64
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == inf {
			if b.Application.Seq > maxSeq {
				maxSeq = b.Application.Seq
			}
		}
	}
	return maxSeq
}

func (e *CombatEngine) phase3bS03RuntimeLocked() *phase3bS03RuntimeState {
	if e == nil {
		return nil
	}
	wp := weak.Make(e)
	phase3bS03RuntimeMu.Lock()
	defer phase3bS03RuntimeMu.Unlock()
	if phase3bS03RuntimeMap == nil {
		// 首次使用才分配；仍在同一把锁内，语义与 init 期分配完全等价。
		phase3bS03RuntimeMap = make(map[weak.Pointer[CombatEngine]]*phase3bS03RuntimeState)
	}
	if st, ok := phase3bS03RuntimeMap[wp]; ok && st != nil {
		if st.battleID != e.BattleID {
			st = newPhase3bS03RuntimeState(e.BattleID)
			phase3bS03RuntimeMap[wp] = st
		}
		return st
	}
	st := newPhase3bS03RuntimeState(e.BattleID)
	phase3bS03RuntimeMap[wp] = st
	runtime.AddCleanup(e, func(k weak.Pointer[CombatEngine]) {
		phase3bS03RuntimeMu.Lock()
		delete(phase3bS03RuntimeMap, k)
		phase3bS03RuntimeMu.Unlock()
	}, wp)
	return st
}

func phase3bS03TargetDodged(res *SkillExecutionResult, target *CombatFighter) bool {
	if res == nil || target == nil {
		return false
	}
	for _, h := range res.TargetHits {
		if h.Side == target.Side && h.PosIndex == target.Position && h.IsDodged() {
			return true
		}
	}
	return false
}

func phase3bS03AddPostActionSelfGaugeLocked(e *CombatEngine, actor *CombatFighter, permille int64, isExtraAction bool) {
	addPostActionSelfGaugeLocked(e, actor, permille, isExtraAction)
}

func phase3bS03HoldsCagePassive(actor *CombatFighter) bool {
	return skillFullFighterHoldsSkillLocked(actor, 15900408, 15900414) != nil
}

func phase3bS03CageMinionCount(e *CombatEngine, actor *CombatFighter) int {
	return len(phase3OtherLivingAllies(e, actor))
}

func phase3bS03CageRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || !phase3bS03HoldsCagePassive(actor) {
				return
			}
			st := e.phase3bS03RuntimeLocked()
			st.cageCastDmg[part04Key(e, actor)] = 0
			if phase3bS03CageMinionCount(e, actor) != 1 {
				return
			}
			part04PulseCrit(e, actor, 10000)
			seqMap := make(map[part04BattleActorKey]uint64, len(targets))
			for _, t := range targets {
				if t != nil && t.Side != actor.Side {
					seqMap[part04Key(e, t)] = phase3bS03MaxAppSeqByInf(t, 101)
				}
			}
			st.cageAtkDownSeq[part04Key(e, actor)] = seqMap
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || target == nil || target.Side == actor.Side {
				return
			}
			if !phase3bS03HoldsCagePassive(actor) {
				return
			}
			st := e.phase3bS03RuntimeLocked()
			ak := part04Key(e, actor)
			if dealtDmg > 0 {
				st.cageCastDmg[ak] += dealtDmg
			}
			if target.IsDead || phase3bS03CageMinionCount(e, actor) < 3 {
				return
			}
			if part04DeflectCountFromRes(res, target.Side, target.Position) {
				return
			}
			if phase3bS03IgnoresMaxHpBonusDamage(e, target) {
				return
			}
			beforeHits := 0
			if res != nil {
				beforeHits = len(res.TargetHits)
			}
			part04BonusMaxHpPct(e, actor, target, 0.50, res)
			if res != nil {
				for i := beforeHits; i < len(res.TargetHits); i++ {
					h := res.TargetHits[i]
					if h.Side == target.Side && h.PosIndex == target.Position && h.DamageValue > 0 {
						st.cageCastDmg[ak] += h.DamageValue
					}
				}
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || !phase3bS03HoldsCagePassive(actor) {
				return
			}
			count := phase3bS03CageMinionCount(e, actor)
			if count == 2 || count >= 3 {
				// User-authorized calibration (2026-11-28): 15900408/15900414 30% effective-damage lifesteal on 2+ minions.
				totalDmg := e.phase3bS03RuntimeLocked().cageCastDmg[part04Key(e, actor)]
				if totalDmg > 0 {
					rawHeal := int32(int64(totalDmg) * 30 / 100)
					if rawHeal > 0 {
						skillFullHealFighterLocked(e, actor, actor, rawHeal, res)
					}
				}
				return
			}
			if count != 1 {
				return
			}
			seqMap := e.phase3bS03RuntimeLocked().cageAtkDownSeq[part04Key(e, actor)]
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || part04DeflectCountFromRes(res, t.Side, t.Position) || phase3bS03TargetDodged(res, t) {
					continue
				}
				if phase3bS03MaxAppSeqByInf(t, 101) <= seqMap[part04Key(e, t)] {
					part04ApplyDebuffWithResist(e, actor, t, 50000017, 2, 100, false, "p3b:15900408:atkdn")
				}
				part04ApplyDebuffWithResist(e, actor, t, 50000033, 2, 100, false, "p3b:15900408:defdn")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			part04RestoreCrit(e, actor)
			st := e.phase3bS03RuntimeLocked()
			ak := part04Key(e, actor)
			delete(st.cageAtkDownSeq, ak)
			delete(st.cageCastDmg, ak)
		},
	}
}

func phase3bS03HarpFollowUp(e *CombatEngine, actor *CombatFighter, targets []*CombatFighter, isExtraAction bool, defaultOv int32, tag string) {
	if e == nil || isExtraAction || actor == nil || actor.IsDead || e.t35Draining {
		return
	}
	if len(phase3OtherLivingAllies(e, actor)) == 0 {
		return
	}
	tgt := part04FirstLivingEnemy(e, actor, targets)
	if tgt == nil {
		return
	}
	var followSk *CombatSkill
	followSlot := int32(3)
	for _, slot := range skillFullSortedSkillSlots(actor) {
		s := actor.Skills[slot]
		if s != nil && !s.IsPassive && (s.OverviewID == 15901703 || s.OverviewID == 15901707 || s.OverviewID == defaultOv) {
			followSk = s
			followSlot = slot
			break
		}
	}
	if followSk == nil {
		nameIDs := make(map[int32]bool)
		for _, id := range skilltext.SkillNameIDs("致新世界") {
			nameIDs[id] = true
		}
		for _, slot := range skillFullSortedSkillSlots(actor) {
			s := actor.Skills[slot]
			if s != nil && !s.IsPassive && (nameIDs[s.OverviewID] || t47NameMatches(s.Name, "致新世界")) {
				followSk = s
				followSlot = slot
				break
			}
		}
	}
	if followSk == nil {
		if mgr := config.GetConfigManager(); mgr != nil {
			if rs := mgr.ResolveSkill(defaultOv, 1); rs != nil {
				followSk = skillFromResolved(rs)
			}
		}
	}
	if followSk == nil {
		return
	}
	part04RunExtraSkill(e, actor, followSlot, followSk, tgt.Position, 4, false, false, tag)
}

var phase3bS03Part04Rules = map[int32]SkillFullModifierRule{
	// 15900408 / 15900414: 「嗜虐」 (15900402/04/09/10) quantified minion-count clauses only.
	15900402: phase3bS03CageRule(),
	15900404: phase3bS03CageRule(),
	15900409: phase3bS03CageRule(),
	15900410: phase3bS03CageRule(),

	// 15900704 Mark 2t migrated to skillall_batch_b_20261127.go; target priority most-debuffed remains in phase3bS03EnemyAITargetPosLocked.

	// 15900901 / 15900997: push other living allies 10% (part04 owns SkillAll Mark 50999604).
	15900901: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range phase3OtherLivingAllies(e, actor) {
				e.addProceedingLocked(ally, 0.10)
			}
		},
	},
	15900997: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range phase3OtherLivingAllies(e, actor) {
				e.addProceedingLocked(ally, 0.10)
			}
		},
	},

	// 15900917 / 15900921: extend target debuffs by 1 turn (part04 owns SkillAll DefUp 50999002).
	15900917: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if part04DeflectCountFromRes(res, target.Side, target.Position) {
				return
			}
			phase3bS03ExtendDebuffsLocked(target, 1)
		},
	},
	15900921: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if part04DeflectCountFromRes(res, target.Side, target.Position) {
				return
			}
			phase3bS03ExtendDebuffsLocked(target, 1)
		},
	},

	// 15901219: enemy basic attack triggers -1 CD (1/round), +10% push (1/enemy/round), +15% target next-turn ATK (max 4).
	15901219: {
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, ally *CombatFighter, castSk, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || ally == nil || ally.IsDead {
				return
			}
			if attacker == nil || attacker.Side == ally.Side || castSk == nil || castSk.IsPassive || castSk.SkillPos != 1 {
				return
			}
			st := e.phase3bS03RuntimeLocked()
			rk := part04RoundKey(e, ally)
			if !st.s1219CDRound[rk] {
				st.s1219CDRound[rk] = true
				part04AdjustAllCDsWithResultLocked(e, ally, -1, res)
			}
			ek := phase3bS03RoundPairKey{round: rk, other: t35ActorRefForEngineLocked(e, attacker)}
			if !st.s1219PushRound[ek] {
				st.s1219PushRound[ek] = true
				e.addProceedingLocked(ally, 0.10)
			}
			if defender != nil && !defender.IsDead {
				dk := part04Key(e, defender)
				hasAtkStack := false
				for _, b := range defender.Buffs {
					if b != nil && b.Label == "p3b:15901219:atk" && b.Duration > 0 {
						hasAtkStack = true
						break
					}
				}
				if !hasAtkStack {
					st.s1219AtkStacks[dk] = 0
				}
				if st.s1219AtkStacks[dk] < 4 {
					st.s1219AtkStacks[dk]++
				}
				stacks := st.s1219AtkStacks[dk]
				spec := &BuffSpec{
					StateID:    0,
					Duration:   1,
					Label:      "p3b:15901219:atk",
					SourceSide: ally.Side,
					SourcePos:  ally.Position,
					Mods:       []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: 150 * stacks}},
				}
				e.applyBuffLocked(defender.Side, defender.Position, spec)
			}
		},
	},

	// 15901701: 2-target AtkDown 2t + other-ally-alive follow-up 「致新世界」 (15901703).
	15901701: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			seqMap := make(map[part04BattleActorKey]uint64, len(targets))
			for _, t := range targets {
				if t != nil && t.Side != actor.Side {
					seqMap[part04Key(e, t)] = phase3bS03MaxAppSeqByInf(t, 101)
				}
			}
			e.phase3bS03RuntimeLocked().s1701AtkSeq[part04Key(e, actor)] = seqMap
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			seqMap := e.phase3bS03RuntimeLocked().s1701AtkSeq[part04Key(e, actor)]
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || part04DeflectCountFromRes(res, t.Side, t.Position) || phase3bS03TargetDodged(res, t) {
					continue
				}
				if phase3bS03MaxAppSeqByInf(t, 101) <= seqMap[part04Key(e, t)] {
					part04ApplyDebuffWithResist(e, actor, t, 50000017, 2, 100, false, "p3b:15901701:atkdn")
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.phase3bS03RuntimeLocked().s1701AtkSeq, part04Key(e, actor))
			}
			phase3bS03HarpFollowUp(e, actor, targets, isExtraAction, 15901703, "p3b:15901701:follow")
		},
	},

	// 15901706: other-ally-alive follow-up 「致新世界」 (15901707).
	15901706: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			phase3bS03HarpFollowUp(e, actor, targets, isExtraAction, 15901707, "p3b:15901706:follow")
		},
	},
}

func phase3bS03ExtendDebuffsLocked(target *CombatFighter, turns int32) int {
	if target == nil || target.IsDead || turns <= 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	extended := 0
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 || b.Uses > 0 {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || st.Type != 2 {
			continue
		}
		b.Duration += turns
		extended++
	}
	return extended
}

// ---- Coordinator 1-line merge hookups for IDs already in skills_full_mod_part04.go or core engine files ----

// phase3bS03BattleStartLocked implements 15900325: at battle start, apply
// undispellable Attract Fire (50999036) to opposing team's front-row slot 1.
// Hookup: call from battle_start_t311.go (t311BattleStartPassivesLocked).
func (e *CombatEngine) phase3bS03BattleStartLocked(f *CombatFighter) {
	if e == nil || e.passivesDisabled || f == nil || f.IsDead {
		return
	}
	if skillFullFighterHoldsSkillLocked(f, 15900325) == nil {
		return
	}
	if !e.t216BattleStartStampOnce(f, 15900325, 'w') {
		return
	}
	foeSide := SideEnemy
	if f.Side == SideEnemy {
		foeSide = e.playerSide
	}
	foe1 := e.teamForSideLocked(foeSide)[1]
	if foe1 == nil || foe1.IsDead {
		return
	}
	spec := BuffSpecFromConfig(50999036, 0)
	if spec == nil {
		spec = &BuffSpec{StateID: 50999036, Duration: 0}
	}
	spec.SourceSide = f.Side
	spec.SourcePos = f.Position
	spec.Label = "p3b:15900325:attractfire"
	e.applyBuffLocked(foe1.Side, foe1.Position, spec)
}

// phase3bS03S900915Rule merges 15900915/15900919/15900923 (+20/40/60% ATK + post-attack
// if any enemy has debuff -> self Immunity 1t + +10/20/20% gauge push).
// Hookup: skills_full_mod_part04.go:3204-3212.
func phase3bS03S900915Rule(atkVary int32, pushPermille int64) SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) []AttrModifier {
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: atkVary}}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if part04CountBuffsByType(foe, 2) > 0 {
					part04ApplyBuffDirect(e, actor, actor, 50000371, 1, "p3b:15900915:imm")
					phase3bS03AddPostActionSelfGaugeLocked(e, actor, pushPermille, isExtraAction)
					return
				}
			}
		},
	}
}

// phase3bS03HolderDefPierceLocked returns 0.50 extra defense pierce for 15901017
// when any living opposing fighter lacks a shield.
// Hookup: skills_full_modifiers.go (skillFullDefPierceLocked).
func phase3bS03HolderDefPierceLocked(e *CombatEngine, actor *CombatFighter) float64 {
	if e == nil || e.passivesDisabled || actor == nil {
		return 0
	}
	return part04S901017Pierce(e, actor)
}

// phase3bS03AllySharePct returns 20% permanent ally damage share for
// 15901418/15901419/15901426/15901427/15901428.
// Hookup: residual_named_t182.go (t182SharePctFor).
func phase3bS03AllySharePct(holder *CombatFighter) (float64, bool) {
	if holder == nil || holder.IsDead {
		return 0, false
	}
	if skillFullFighterHoldsSkillLocked(holder, 15901418, 15901419, 15901426, 15901427, 15901428) != nil {
		return 20, true
	}
	return 0, false
}

// phase3bS03S9014HolderPostCastLocked handles 15901418/15901419 non-crit
// -15% action gauge on all other living allies.
// Hookup: skills_full_mod_part04.go (part04S9014ShareRule HolderPostCastPreSnapshot).
func phase3bS03S9014HolderPostCastLocked(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || passiveSk == nil || res == nil {
		return
	}
	if passiveSk.OverviewID != 15901418 && passiveSk.OverviewID != 15901419 {
		return
	}
	if castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 || len(res.TargetHits) == 0 {
		return
	}
	for _, h := range res.TargetHits {
		if h.Side != actor.Side && h.DmgType == DmgTypeCrit {
			return
		}
	}
	for _, ally := range phase3OtherLivingAllies(e, actor) {
		e.addProceedingLocked(ally, -0.15)
	}
}

// phase3bS03OnUnitDiedLocked handles 15901428: when an ally dies, push self 15%.
// Hookup: skills_full_modifiers.go (skillFullOnUnitDiedLocked).
func (e *CombatEngine) phase3bS03OnUnitDiedLocked(holder, dying *CombatFighter) {
	if e == nil || e.passivesDisabled || holder == nil || dying == nil || holder.IsDead || holder == dying {
		return
	}
	if holder.Side == dying.Side && skillFullFighterHoldsSkillLocked(holder, 15901428) != nil {
		e.addProceedingLocked(holder, 0.15)
	}
	// 15902007（兴奋，非 15902008）：有己方目标死亡时，自身损失 10% 当前生命值。
	if holder.Side == dying.Side && skillFullFighterHoldsSkillLocked(holder, 15902007) != nil && holder.HP > 1 {
		if loss := holder.HP * 10 / 100; loss > 0 {
			skillFullSacrificeSelfHPLocked(holder, loss)
		}
	}
}

// phase3bS03AdjustKnockbackLocked reduces negative gauge injection for holders
// with verified knockback-reduction passives (50%: 15901507/08, 15902007/08,
// 15903804, 15903910, 15904004; 30%: 15903805).
// Hookup: engine_timeline.go (addProceedingLocked, under `if amount < 0`).
func (e *CombatEngine) phase3bS03AdjustKnockbackLocked(actor *CombatFighter, amount float32) float32 {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || amount >= 0 {
		return amount
	}
	if skillFullFighterHoldsSkillLocked(actor, 15901507, 15901508, 15902007, 15902008, 15903804, 15903910, 15904004) != nil {
		return amount * 0.50
	}
	if skillFullFighterHoldsSkillLocked(actor, 15903805) != nil {
		return amount * 0.70
	}
	return amount
}

// phase3bS03IgnoresMaxHpBonusDamage reports whether target holds a passive that
// ignores MaxHP-scaling bonus damage ("不受最大生命值伤害加成效果影响"):
// 15901604, 15902007, 15902008.
// Hookup: skillfw_live_effects.go (:639, :727, :732) & skills_full_mod_part04.go (part04BonusMaxHpPct).
func phase3bS03IgnoresMaxHpBonusDamage(e *CombatEngine, target *CombatFighter) bool {
	if e == nil || e.passivesDisabled || target == nil || target.IsDead {
		return false
	}
	return skillFullFighterHoldsSkillLocked(target, 15901604, 15902007, 15902008) != nil
}

// phase3bS03PickMostDebuffedFoeLocked returns the living opposing fighter with
// the highest active debuff count (ties broken by lowest Position).
func (e *CombatEngine) phase3bS03PickMostDebuffedFoeLocked(actor *CombatFighter) *CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	var best *CombatFighter
	var bestCnt int32 = -1
	for _, foe := range e.t47LivingFoesLocked(actor) {
		cnt := part04CountBuffsByType(foe, 2)
		if best == nil || cnt > bestCnt || (cnt == bestCnt && foe.Position < best.Position) {
			best = foe
			bestCnt = cnt
		}
	}
	return best
}

// phase3bS03EnemyAITargetPosLocked handles target priority for 15900704/06/11/14
// (most-debuffed foe) and 15900317 (highest-ATK foe).
// Hookup: ai.go (enemyAITargetPosLocked, right after taunt check).
func (e *CombatEngine) phase3bS03EnemyAITargetPosLocked(actor *CombatFighter, sk *CombatSkill) (int32, bool) {
	if e == nil || actor == nil || sk == nil || sk.BoxType != 1 {
		return 0, false
	}
	switch sk.OverviewID {
	case 15900704, 15900706, 15900711, 15900714:
		if best := e.phase3bS03PickMostDebuffedFoeLocked(actor); best != nil {
			return best.Position, true
		}
	case 15900317:
		if best := e.t182HighestAtkFoeLocked(actor); best != nil {
			return best.Position, true
		}
	}
	return 0, false
}

// phase3bS03ExpandTargetsLocked adjusts target sets for non-standard targetAmount
// skills: expands 15901701 from 1 to 2 living foes, and narrows 15902404/15902405
// ("对单体敌方目标造成伤害...优先攻击编队 1 号位的目标") whose Skillsum rows have
// targetAmount=-1 back to a single target (preferring living slot 1).
// Hookup: skillfw_live_cast.go (right after l04VicS1Targets).
func phase3bS03ExpandTargetsLocked(sk *CombatSkill, pool map[int32]*CombatFighter, chosen []*CombatFighter) []*CombatFighter {
	if sk == nil {
		return chosen
	}
	switch sk.OverviewID {
	case 15901701:
		return l04VicS1Targets(pool, chosen)
	case 15902404, 15902405:
		if len(chosen) <= 1 {
			return chosen
		}
		for _, f := range chosen {
			if f != nil && !f.IsDead && f.Position == 1 {
				return []*CombatFighter{f}
			}
		}
		return chosen[:1]
	default:
		return chosen
	}
}

// phase3bS03OwnsSpecialDesc2 prevents applyActiveSkillBuffsLocked from
// mis-applying 15901416's Desc2 共感领域 (50999613) onto revived allies or self.
// Hookup: revive_patch_t42.go (t42OwnsDesc2Payload).
func phase3bS03OwnsSpecialDesc2(ovID int32) bool {
	return ovID == 15901416
}

// phase3bS03Apply15901416Locked applies 15901416's ignore-resist 共感领域 (50051310, 2t)
// to 1 random living enemy without registering the T42 revive ID in PART04 modifiers.
func (e *CombatEngine) phase3bS03Apply15901416Locked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	foes := e.t47LivingFoesLocked(actor)
	if len(foes) == 0 {
		return
	}
	idx := e.rollUniformIndexLocked(actor, int32(len(foes)), SkillFWRollAxisTargetSelection, "p3b:15901416:empathy", "p3b:15901416", 0)
	part04ApplyBuffDirect(e, actor, foes[idx], 50051310, 2, "p3b:15901416:empathy")
}

// phase3bS03Apply15901702PostCastLocked applies 15901702's self SpdUp 1t
// ("复活己方 1 个单位，并赋予自身速度上升状态，持续 1 回合") without registering
// the T42 revive ID in PART04 modifiers.
func (e *CombatEngine) phase3bS03Apply15901702PostCastLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	part04ApplyBuffDirect(e, actor, actor, 50000013, 1, "p3b:15901702:spdup")
}

// phase3bS03Apply15901703PostCastLocked applies 15901703's battle-start self SpdDown 1t
// without registering the T42 revive ID in PART04 modifiers.
// When cast during the boss's own opening turn (CurrentActor == actor), mark SkipFirstTick=true
// so the same turn's 6019 RunActorRoundEndLocked does not immediately consume the 1-turn SpdDown
// before the boss begins refilling its action gauge.
func (e *CombatEngine) phase3bS03Apply15901703PostCastLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	opening := actor.T311OpeningReviveCastOvID == 15901703
	if !opening && e.Round != 0 {
		return
	}
	if opening {
		actor.T311OpeningReviveCastOvID = 0
	}
	if e.t216BattleStartStampOnce(actor, 15901703+50000, 'w') {
		if part04ApplyBuffDirect(e, actor, actor, 50000049, 1, "p3b:15901703:spddown") && e.CurrentActor == actor {
			for i := len(actor.Buffs) - 1; i >= 0; i-- {
				if b := actor.Buffs[i]; b != nil && b.StateID == 50000049 && b.Label == "p3b:15901703:spddown" {
					b.SkipFirstTick = true
					break
				}
			}
		}
	}
}
