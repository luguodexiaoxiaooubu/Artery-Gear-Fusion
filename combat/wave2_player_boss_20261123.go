package combat

import (
	"sync"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART01", wave2T1Part01Rules)
	RegisterSkillFullModifierPartition("PART03", wave2T1Part03Rules)
}

// 15016696 pool (50166863..50166867) migrated to skillall_batch_b_20261127.go.

// 生命线缇安特（10000049）随机增益池（按用户拍板口径：持续 2 回合、1 个/2 个各 50% 不重复、护盾 15% 施法者 MaxHP、HOT 15% 目标 MaxHP）。
var (
	wave2T1Pool15004902 = []int32{
		50049220, // 攻击力大幅上升
		50049221, // 暴击率上升
		50049222, // 暴击伤害上升
		50049223, // 贯穿模块
		50049224, // 状态命中上升
		50049225, // 命中率上升
		50049226, // 速度上升
	}
	wave2T1Pool15004903 = []int32{
		50049310, // 防御力上升
		50049311, // 回避率上升
		50049312, // 防护罩
		50049313, // 状态抗性上升
		50049314, // 持续恢复
		50049315, // 免疫
	}
)

const (
	wave2T1TiantBuffDur     int32   = 2
	wave2T1TiantShieldRatio float64 = 0.15
	wave2T1TiantHOTRatio    float64 = 0.15
)

func wave2T1ApplyRandomBuffPoolLocked(e *CombatEngine, actor *CombatFighter, targets []*CombatFighter, pool []int32, label string) {
	if e == nil || actor == nil || len(targets) == 0 || len(pool) == 0 {
		return
	}
	seen := make(map[*CombatFighter]bool, len(targets))
	for _, t := range targets {
		if t == nil || t.IsDead || seen[t] {
			continue
		}
		seen[t] = true
		count := int32(1)
		if e.rollUniformIndexLocked(t, 2, SkillFWRollAxisTrigger, label+":count", label, uint16(t.Position)) == 1 {
			count = 2
		}
		avail := make([]int32, len(pool))
		copy(avail, pool)
		for step := int32(0); step < count && len(avail) > 0; step++ {
			pickIdx := int(e.rollUniformIndexLocked(t, int32(len(avail)), SkillFWRollAxisTrigger, label+":pick", label, uint16(int32(t.Position)*10+step)))
			if pickIdx < 0 || pickIdx >= len(avail) {
				pickIdx = 0
			}
			sid := avail[pickIdx]
			avail = append(avail[:pickIdx], avail[pickIdx+1:]...)

			var spec *BuffSpec
			if sid == 50049312 {
				shieldAmt := int32(float64(actor.EffectiveMaxHP()) * wave2T1TiantShieldRatio)
				if actor.EffectiveMaxHP() > 0 && shieldAmt < 1 {
					shieldAmt = 1
				}
				spec = ShieldBuffSpec(sid, wave2T1TiantBuffDur, shieldAmt, label)
			} else {
				spec = BuffSpecFromConfig(sid, wave2T1TiantBuffDur)
				if spec != nil && sid == 50049314 {
					hotAmt := int32(float64(t.EffectiveMaxHP()) * wave2T1TiantHOTRatio)
					if t.EffectiveMaxHP() > 0 && hotAmt < 1 {
						hotAmt = 1
					}
					spec.TickValue = hotAmt
				}
			}
			if spec == nil {
				continue
			}
			spec.Label = label
			spec.SourceSide = actor.Side
			spec.SourcePos = actor.Position
			e.applyBuffLocked(t.Side, t.Position, spec)
		}
	}
}

type wave2T1EngineState struct {
	mu             sync.Mutex
	katieAtkStacks map[SkillFWActorRef]int32
	last5tTurn     map[SkillFWActorRef]uint64
	turn5tCount    map[SkillFWActorRef]int32
}

func wave2T1StateForEngine(e *CombatEngine) *wave2T1EngineState {
	if e == nil {
		return nil
	}
	if st := e.wave2T1State.Load(); st != nil {
		return st
	}
	st := &wave2T1EngineState{
		katieAtkStacks: make(map[SkillFWActorRef]int32),
		last5tTurn:     make(map[SkillFWActorRef]uint64),
		turn5tCount:    make(map[SkillFWActorRef]int32),
	}
	if e.wave2T1State.CompareAndSwap(nil, st) {
		return st
	}
	return e.wave2T1State.Load()
}

// wave2T1ShockDetonateRule, wave2T1DealtEnemyDamage, wave2T1PickTwoDistinct migrated to skillall_batch_b_20261127.go.

func wave2T1FindYeYouDan(actor *CombatFighter) (int32, *CombatSkill) {
	if actor == nil || len(actor.Skills) == 0 {
		return 0, nil
	}
	for _, want := range []int32{15016994, 15016991} {
		for _, slot := range skillFullSortedSkillSlots(actor) {
			if sk := actor.Skills[slot]; sk != nil && sk.OverviewID == want {
				return slot, sk
			}
		}
	}
	if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
		return 1, s1
	}
	return 0, nil
}

func (e *CombatEngine) wave2T1PickHighestProceedingFoeLocked(actor *CombatFighter) *CombatFighter {
	var best *CombatFighter
	for _, f := range e.t47LivingFoesLocked(actor) {
		if best == nil || f.Proceeding > best.Proceeding || (f.Proceeding == best.Proceeding && f.Position < best.Position) {
			best = f
		}
	}
	return best
}

func (e *CombatEngine) wave2T1PickLowestSpdFoeLocked(actor *CombatFighter) *CombatFighter {
	var best *CombatFighter
	bestSpd := int32(0)
	for _, f := range e.t47LivingFoesLocked(actor) {
		spd := f.EffectiveSpd()
		if best == nil || spd < bestSpd || (spd == bestSpd && f.Position < best.Position) {
			best, bestSpd = f, spd
		}
	}
	return best
}

var wave2T1Part01Rules = map[int32]SkillFullModifierRule{
	// 15003103 / 15003104 / 15003183 / 15005603 migrated to skillall_batch_b_20261127.go.

	// 15004902 / 15004903 / 15004904 生命线缇安特随机 1-2 增益池。
	15004902: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			wave2T1ApplyRandomBuffPoolLocked(e, actor, targets, wave2T1Pool15004902, "wave2:15004902:rand")
		},
	},
	15004903: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if len(targets) == 0 && e != nil && actor != nil {
				targets = t16AllLivingAllies(e, actor)
			}
			wave2T1ApplyRandomBuffPoolLocked(e, actor, targets, wave2T1Pool15004903, "wave2:15004903:rand")
		},
	},
	15004904: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			wave2T1ApplyRandomBuffPoolLocked(e, actor, targets, wave2T1Pool15004902, "wave2:15004904:rand")
		},
	},

	// 15003902 凯蒂「猫咪步伐」：
	//   - 子句 A：每次攻击提高自身技能伤害 +5%，上限 5 层（+25%）（external wiki wikiru.jp / user-authorized calibration on 2026-11-28）。
	//     叠层存入引擎私有状态（不向 fighter.Buffs 写入状态）。
	//   - 子句 B：50%/50% 随机击退目标 15..20% 或推进自身 20..25%（user-authorized calibration on 2026-11-28），
	//     转由 skills_batch02_lane05.go:b02L05KatieStepPostCastLocked 结算。
	15003902: {
		HolderDamageAmp: func(e *CombatEngine, holder, _ *CombatFighter, castSk, _ *CombatSkill, _ bool) float64 {
			if e == nil || holder == nil || holder.IsDead || castSk == nil || !part01FighterOwnsSkill(holder, castSk) {
				return 1.0
			}
			st := wave2T1StateForEngine(e)
			ref := t35ActorRefForEngineLocked(e, holder)
			st.mu.Lock()
			stacks := st.katieAtkStacks[ref]
			st.mu.Unlock()
			if stacks <= 0 {
				return 1.0
			}
			if stacks > 5 {
				stacks = 5
			}
			return 1.0 + 0.05*float64(stacks)
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			if res == nil || len(res.TargetHits) == 0 {
				return
			}
			st := wave2T1StateForEngine(e)
			ref := t35ActorRefForEngineLocked(e, actor)
			st.mu.Lock()
			if st.katieAtkStacks[ref] < 5 {
				st.katieAtkStacks[ref]++
			}
			st.mu.Unlock()
			e.b02L05KatieStepPostCastLocked(actor, castSk, passiveSk, targets, isExtraAction, res)
		},
	},
}

var wave2T1Part03Rules = map[int32]SkillFullModifierRule{
	// 15016467 讨伐/世界Boss 1阶段被动：
	// - 自身有增益时 +30% 防御；敌方无强袭型(Career=1)时 +30% 防御
	// - 受击时推进自身行动条 +5%（自身有增益时 +10%）
	// - 5全局回合末清不可强化/2增益、切队清全buff/debuff、最大HP%伤害免疫由下方 helper / 挂点承接
	// - t299（攻击者每增益+10%伤、单次>20000伤清1增益）已有覆盖，不重复。
	15016467: {
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, passiveSk *CombatSkill) []AttrModifier {
			if e == nil || holder == nil || holder.IsDead || e.passivesDisabled {
				return nil
			}
			var mods []AttrModifier
			if part01CountGainBuffs(holder) > 0 {
				mods = append(mods, AttrModifier{Enum: config.BuffAttrDefVary, Value: 300})
			}
			if defMods := phase3bS01NoCareerDefPassive(1)(e, holder, passiveSk); len(defMods) > 0 {
				mods = append(mods, defMods...)
			}
			return mods
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || defender.IsDead {
				return
			}
			push := float32(0.05)
			if part01CountGainBuffs(defender) > 0 {
				push = 0.10
			}
			e.addProceedingLocked(defender, push)
		},
	},

	// 15016468 讨伐/世界Boss 2阶段被动：
	// - 敌方无强袭型(Career=1)时 +30% 防御
	// - 自身回合末清降防(bsInf=102)、5全局回合末清不可强化/2增益、切队清全buff/debuff、最大HP%伤害免疫由下方 helper / 挂点承接
	// - t299（-35%增伤、每增益+10%伤、单次>20000伤清1增益）已有覆盖，不重复。
	15016468: {
		PassiveDerived: phase3bS01NoCareerDefPassive(1),
	},

	// 15016676 / 15016696 migrated to skillall_batch_b_20261127.go.

	// 15016993 暗之魔法少女3技能：常规施放后，对行动条最高的存活敌方追加 1 次「夜幽弹」。
	15016993: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || e.executingCounter || actor == nil || actor.IsDead {
				return
			}
			slot, followSk := wave2T1FindYeYouDan(actor)
			if slot == 0 || followSk == nil {
				return
			}
			tgt := e.wave2T1PickHighestProceedingFoeLocked(actor)
			if tgt == nil {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            actor.ID,
				actorRef:         t35ActorRefForEngineLocked(e, actor),
				actorRefRequired: true,
				slot:             slot,
				targetPos:        tgt.Position,
				key:              t35EventKey("wave2:15016993:extra1", actor.ID, tgt.ID),
				stageparam:       4,
				skill:            followSk,
			})
		},
	},

	// 15016996 暗之魔法少女3技能(5层)：常规施放后，依次追加 2 次「夜幽弹」：
	// 第 1 次打行动条最高存活敌方，第 2 次重查存活敌方后打速度最低存活敌方。
	15016996: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || e.executingCounter || actor == nil || actor.IsDead {
				return
			}
			slot, followSk := wave2T1FindYeYouDan(actor)
			if slot == 0 || followSk == nil {
				return
			}
			if tgt1 := e.wave2T1PickHighestProceedingFoeLocked(actor); tgt1 != nil {
				e.t35RunExtraLocked(t35ExtraReq{
					actor:            actor.ID,
					actorRef:         t35ActorRefForEngineLocked(e, actor),
					actorRefRequired: true,
					slot:             slot,
					targetPos:        tgt1.Position,
					key:              t35EventKey("wave2:15016996:extra1", actor.ID, tgt1.ID),
					stageparam:       4,
					skill:            followSk,
				})
			}
			if actor.IsDead {
				return
			}
			if tgt2 := e.wave2T1PickLowestSpdFoeLocked(actor); tgt2 != nil {
				e.t35RunExtraLocked(t35ExtraReq{
					actor:            actor.ID,
					actorRef:         t35ActorRefForEngineLocked(e, actor),
					actorRefRequired: true,
					slot:             slot,
					targetPos:        tgt2.Position,
					key:              t35EventKey("wave2:15016996:extra2", actor.ID, tgt2.ID),
					stageparam:       4,
					skill:            followSk,
				})
			}
		},
	},
}

// ---- Coordinator shared-file hookup helpers ----

// wave2T1OnTurnEndLocked executes turn-end clauses for 15016467 and 15016468:
//   - 15016468 own turn-end: cleanse DefDown (bsInfluence == 102).
//   - Both 15016467 / 15016468 every 5 global turn-ends (deduped by roundStartTurnID):
//     cleanse Unbuffable (5105) if present, else grant 2 distinct buffs from phase3bRaidTwoBuffChoices for 2t.
//   - Refreshes PassiveDerived after buff mutations.
//
// Hookup target: event_round_t225.go t225RoundDispatchLocked (!isStart branch, right after phase3bOnTurnEndLocked).
func (e *CombatEngine) wave2T1OnTurnEndLocked(actor *CombatFighter) {
	if e == nil || e.passivesDisabled {
		return
	}
	st := wave2T1StateForEngine(e)
	turnID := e.roundStartTurnID
	mutated := false
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, holder := range skillFullSortedFightersLocked(team) {
			if holder == nil || holder.IsDead {
				continue
			}
			sk := skillFullFighterHoldsSkillLocked(holder, 15016467, 15016468)
			if sk == nil {
				continue
			}
			if actor == holder && sk.OverviewID == 15016468 {
				if phase3bRemoveBuffsByInfluenceLocked(e, holder, 102) > 0 {
					mutated = true
				}
			}
			ref := t35ActorRefForEngineLocked(e, holder)
			st.mu.Lock()
			if turnID > 0 && st.last5tTurn[ref] == turnID {
				st.mu.Unlock()
				continue
			}
			st.last5tTurn[ref] = turnID
			st.turn5tCount[ref]++
			cnt := st.turn5tCount[ref]
			due := cnt%5 == 0
			st.mu.Unlock()
			if !due {
				continue
			}
			if _, hasBan := e.buffStateInfluenceLocked(holder, IsBanIncreaseInfluence); hasBan {
				phase3bRemoveBuffsByInfluenceLocked(e, holder, BuffInfluenceBanIncrease)
			} else {
				for _, sid := range phase3bPickTwoBuffStates(e, holder) {
					part01ApplySelfBuff(e, holder, sid, 2, "wave2:1501646x:5t")
				}
			}
			mutated = true
		}
	}
	if mutated {
		e.skillFullRefreshAllPassiveDerivedLocked()
	}
}

// wave2T1OnWorldBossTeamSwapLocked clears all gain (bsType==1) and debuff (bsType==2)
// statuses on any living holder of 15016467 / 15016468 when the player team swaps in World Boss relay,
// preserving bsType==0 passive markers, then syncs shields and PassiveDerived.
//
// Hookup target: worldboss_relay.go SwapWorldBossPlayerTeam (before e.mu.Unlock()).
func (e *CombatEngine) wave2T1OnWorldBossTeamSwapLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	changed := false
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range skillFullSortedFightersLocked(team) {
			if f == nil || f.IsDead {
				continue
			}
			if skillFullFighterHoldsSkillLocked(f, 15016467, 15016468, 15016477, 15016478, 15016487, 15016488) == nil {
				continue
			}
			kept := f.Buffs[:0]
			removed := 0
			for _, b := range f.Buffs {
				if b == nil {
					continue
				}
				if bs, ok := mgr.GetBuffState(b.StateID); ok && bs != nil && (bs.Type == 1 || bs.Type == 2) {
					removed++
					continue
				}
				kept = append(kept, b)
			}
			f.Buffs = kept
			if removed > 0 {
				e.syncShieldAfterBuffLossLocked(f)
				changed = true
			}
		}
	}
	if changed {
		e.skillFullRefreshAllPassiveDerivedLocked()
	}
}

// wave2T1EnemyAITargetPosLocked handles target priority for 15016993 and 15016996
// (highest-ATK living foe).
//
// Hookup target: ai.go enemyAITargetPosLocked (right after phase3bS03EnemyAITargetPosLocked).
func (e *CombatEngine) wave2T1EnemyAITargetPosLocked(actor *CombatFighter, sk *CombatSkill) (int32, bool) {
	if e == nil || actor == nil || sk == nil || sk.BoxType != 1 {
		return 0, false
	}
	switch sk.OverviewID {
	case 15016993, 15016996:
		if best := e.t182HighestAtkFoeLocked(actor); best != nil {
			return best.Position, true
		}
	}
	return 0, false
}
