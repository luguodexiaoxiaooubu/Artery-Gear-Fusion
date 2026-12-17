package combat

import (
	"sync"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART04", phase3bS04Modifiers)
}

const (
	phase3bS04StateAtkUp          int32 = 50000001
	phase3bS04StateAtkUpLarge     int32 = 150902411
	phase3bS04StateDefDownPerm    int32 = 150902423
	phase3bS04StateInvinciblePerm int32 = 150902603
	phase3bS04StateSpdUp          int32 = 50000013
	phase3bS04StateDefDown        int32 = 50000033
	phase3bS04StateSpdDown        int32 = 50000049
	phase3bS04StateUnbuffable     int32 = 50000271
	phase3bS04StateBurn           int32 = 50000351
	phase3bS04StateSkillJam       int32 = 150903018

	// phase3bS04StateNightWitchImmortal 是夜之魔女 15902104/15902108 在开战时
	// 由 lv1Passive 挂载的永久不屈（BuffstateData.bsInfluence=5004，Duration=0、
	// bsType=0 双重不可驱散）。变身时点必须由本族显式摘除，否则 resolveFatalOutcome
	// 会一直把致命伤害钳在 HP=1，Boss 永远无法被击杀。
	phase3bS04StateNightWitchImmortal int32 = 150902110
	// phase3bS04NightWitchHitThreshold 对应原文「自身受到 10 次攻击后」。
	phase3bS04NightWitchHitThreshold int32 = 10

	phase3bS04TwinWhiteAuraTag = "part04:twinwhite:defdown"
)

var phase3bS04Modifiers = map[int32]SkillFullModifierRule{
	15901805: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			if tgt := phase3bS04PickSlot1Enemy(e, actor, targets); tgt != nil {
				part04RunExtraSkill(e, actor, 1, sk, tgt.Position, 4, false, false, "part04:15901805:follow")
			}
		},
	},
	15902201: phase3bS04NightWitchFollowRule(),
	15902204: phase3bS04NightWitchFollowRule(),
	15902207: phase3bS04NightWitchFollowRule(),
	15902401: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.t35Draining || actor == nil || actor.IsDead || sk == nil || target == nil || target.IsDead || target.HP <= 0 || target.Side == actor.Side {
				return
			}
			mhp := target.EffectiveMaxHP()
			if mhp <= 0 || int64(target.HP)*2 >= int64(mhp) {
				return
			}
			if tgt := phase3bS04PickSlot1Enemy(e, actor, []*CombatFighter{target}); tgt != nil {
				part04RunExtraSkill(e, actor, 1, sk, tgt.Position, 4, false, false, "part04:15902401:blackflame")
			}
		},
	},
	15902408: phase3bS04DeepGhostPassiveRule(false, false, false),
	15902409: phase3bS04DeepGhostPassiveRule(false, false, false),
	15902410: phase3bS04DeepGhostPassiveRule(false, false, false),
	15902411: phase3bS04DeepGhostPassiveRule(true, false, false),
	15902429: phase3bS04DeepGhostPassiveRule(false, true, true),
	15902430: phase3bS04DeepGhostPassiveRule(false, true, true),
	15902431: phase3bS04DeepGhostPassiveRule(false, true, true),
	15902432: phase3bS04DeepGhostPassiveRule(false, true, false),
	// 15902604 migrated to skillall_batch_b_20261127.go.
	15902104: phase3bS04NightWitchMorphRule(),
	15902108: phase3bS04NightWitchMorphRule(),
	15902605: phase3bS04ScorpionInvincibleRule(0),
	15902614: phase3bS04ScorpionInvincibleRule(250),
	15902615: phase3bS04ScorpionInvincibleRule(500),
	15902616: phase3bS04ScorpionInvincibleRule(750),
	15902607: {
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			state.castCounts[k]++
			if state.castCounts[k]%4 != 0 {
				return
			}
			picked := phase3PickRandomN(e, part04SortedLivingTeam(e, actor.Side), 1, "part04:15902607:spdup")
			if len(picked) > 0 {
				part04ApplyBuffDirect(e, actor, picked[0], phase3bS04StateSpdUp, 1, "part04:15902607:spdup")
			}
		},
	},
	15902608: {
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || castSk == nil || castSk.OverviewID != 15111401 {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			state.castCounts[k]++
			if state.castCounts[k]%5 != 0 {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				if helper := part04PickAssistAlly(e, actor, "random"); helper != nil {
					part04RunAssistSlot1(e, helper, tgt, "part04:15902608:assist")
				}
			}
		},
	},
	15903907: phase3bS04UncrownedPassiveRule(0.05, false, false, false),
	15903908: phase3bS04UncrownedPassiveRule(0.05, true, true, false),
	15903909: phase3bS04UncrownedPassiveRule(0.10, true, false, true),
	// 15904201, 15910703, 15910706 migrated to skillall_batch_b_20261127.go.
	15904202: phase3bS04KrakenNonBalancedRule(),
	15904302: phase3bS04KrakenNonBalancedRule(),
	15920703: {},
	15980344: part04ElemAffinityPassiveRule(3, 1, 2, 250, false),
	15980345: part04ElemAffinityPassiveRule(3, 1, 2, 500, false),
	115000016: {
		IncomingDR: func(_ *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || defender == nil || attacker == nil || defender.Element == 0 || attacker.Element == 0 {
				return dmg
			}
			if attacker.Element == defender.Element {
				return part04ScaleDR(dmg, 20)
			}
			if ElementBeats(defender.Element, attacker.Element) == 1 {
				return part04ScaleDR(dmg, 30)
			}
			return dmg
		},
	},
	15910201: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			e.part04RuntimeStateLocked().s04PreCastBuffSeq[part04Key(e, actor)] = e.buffApplySeq
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			preSeq, ok := state.s04PreCastBuffSeq[k]
			delete(state.s04PreCastBuffSeq, k)
			if !ok {
				return
			}
			for i, tgt := range targets {
				if tgt == nil || tgt.IsDead || tgt.Side == actor.Side {
					continue
				}
				var fresh []*CombatBuff
				for _, b := range tgt.Buffs {
					if b == nil || b.Application.Seq <= preSeq {
						continue
					}
					if part04StateHasInfluence(b.StateID, 10002) || part04StateItemShow(b.StateID) == 50999802 {
						fresh = append(fresh, b)
					}
				}
				if len(fresh) == 0 {
					continue
				}
				want := int(1 + e.rollUniformIndexLocked(actor, 2, SkillFWRollAxisTrigger, "part04:15910201:rand2", "part04:15910201", uint16(i)))
				if len(fresh) > want {
					drop := make(map[*CombatBuff]bool, len(fresh)-want)
					for _, extra := range fresh[want:] {
						drop[extra] = true
					}
					kept := tgt.Buffs[:0]
					for _, b := range tgt.Buffs {
						if !drop[b] {
							kept = append(kept, b)
						}
					}
					tgt.Buffs = kept
				} else if len(fresh) < want {
					sample := fresh[0]
					e.ensureSameCastStateInstancesLocked(tgt, SameCastInstanceRequest{
						StateID: sample.StateID,
						Want:    want,
						Dur:     sample.Duration,
						Samples: []*CombatBuff{sample},
						Reason:  "part04:15910201:rand2",
					})
				}
			}
		},
	},
}

func phase3bS04PickSlot1Enemy(e *CombatEngine, actor *CombatFighter, targets []*CombatFighter) *CombatFighter {
	if e != nil && actor != nil {
		foes := e.teamForSideLocked(t225FoeSide(e, actor))
		if f1 := t261MaskHiddenPositions(foes)[1]; f1 != nil && !f1.IsDead && f1.HP > 0 {
			return f1
		}
	}
	return part04FirstLivingEnemy(e, actor, targets)
}

func phase3bS04NightWitchFollowRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			if part04CountBuffsByType(actor, 1) <= 0 {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				part04RunExtraSkill(e, actor, 1, sk, tgt.Position, 4, false, true, "part04:"+itoa32(sk.OverviewID)+":escape")
			}
		},
	}
}

// ---------------------------------------------------------------------------
// 夜之魔女 15902104 / 15902108「自我包扎」变身族（魔法少女艾莉卡活动 3-10 / BOSS 挑战 3~4 层）
//
// 原文（I18nData_Xls_1，15902104/15902108 逐字同句）：
//
//	「不会被直接击败，自身受到 10 次攻击后或回合结束时生命值 1 时，为自身清除
//	 全部 减益状态，恢复一半生命值，减少自身冷却时间后，变换形态。」
//
// 「不会被直接击败」由开战被动载荷 150902110（bsInfluence=5004，Duration=0、
// bsType=0 双重不可驱散）承担，但变身前该状态永不到期也不可驱散 ⇒ 必须在变身
// 原子序列里显式摘除，否则 resolveFatalOutcomeLocked 永远把致命伤害钳在 HP=1。
//
// 触发点全部落在本文件既有接入面（不新增第二套回合末/受击事件）：
//   - 受击：phase3bS04Modifiers[15902104/15902108].OnAttackedHit（skills_full_modifiers
//     的受击总线，同一 e.mu）；
//   - 回合末：phase3bS04OnTurnEndLocked（turn_boundary_t35.go:65 已接入
//     onActorTurnEndLocked，任意角色回合结束都会扫全场）。
//
// 一次性门控按「场次+波次+单位」记录：每场/每波最多变身 1 次。
// ---------------------------------------------------------------------------

// phase3bS04NightWitchKey 是夜之魔女变身族的战内身份键。
// ref 由 SkillFW 运行时签发（复活复用原 Gen，换波下发新 Gen）；side/pos/wave 是
// Gen 缺席（无 live runtime 的直调夹具）时的稳定兜底，保证不同单位/不同波次不串账。
type phase3bS04NightWitchKey struct {
	ref  SkillFWActorRef
	side UnitSide
	pos  int32
	wave int32
}

// phase3bS04NightWitchWaveKey 是「每场/每波最多变身 1 次」的门控键：
// 不含 Gen，因此同一波次内即便单位被复活/重建也不会二次变身。
type phase3bS04NightWitchWaveKey struct {
	side UnitSide
	pos  int32
	wave int32
}

type phase3bS04NightWitchState struct {
	mu sync.Mutex
	// hits 按施放 CastID 去重后的真实受击次数（15902104 持有者）。
	hits map[phase3bS04NightWitchKey]int32
	// lastCast 记录该持有者最近一次已计入的施放 CastID：同一 CastID 的多段伤害/
	// 重复 observer dispatch 只算 1 次「受到攻击」。
	lastCast map[phase3bS04NightWitchKey]uint64
	// morphed 是按波次的一次性门控。
	morphed map[phase3bS04NightWitchWaveKey]bool
}

func phase3bS04NightWitchStateForEngine(e *CombatEngine) *phase3bS04NightWitchState {
	if e == nil {
		return nil
	}
	if st := e.phase3bS04NightWitchState.Load(); st != nil {
		return st
	}
	st := &phase3bS04NightWitchState{
		hits:     make(map[phase3bS04NightWitchKey]int32),
		lastCast: make(map[phase3bS04NightWitchKey]uint64),
		morphed:  make(map[phase3bS04NightWitchWaveKey]bool),
	}
	if e.phase3bS04NightWitchState.CompareAndSwap(nil, st) {
		return st
	}
	return e.phase3bS04NightWitchState.Load()
}

func phase3bS04IsNightWitchMorphSkill(ovID int32) bool {
	return ovID == 15902104 || ovID == 15902108
}

func phase3bS04NightWitchKeyFor(e *CombatEngine, f *CombatFighter) phase3bS04NightWitchKey {
	if f == nil {
		return phase3bS04NightWitchKey{}
	}
	k := phase3bS04NightWitchKey{ref: t35ActorRefForEngineLocked(e, f), side: f.Side, pos: f.Position}
	if e != nil {
		k.wave = e.Wave
	}
	return k
}

func phase3bS04NightWitchWaveKeyFor(e *CombatEngine, f *CombatFighter) phase3bS04NightWitchWaveKey {
	if f == nil {
		return phase3bS04NightWitchWaveKey{}
	}
	k := phase3bS04NightWitchWaveKey{side: f.Side, pos: f.Position}
	if e != nil {
		k.wave = e.Wave
	}
	return k
}

// phase3bS04NightWitchMorphRule 注册 15902104 / 15902108 的受击侧触发：
// 真实落地的攻击命中按 CastID 去重累计，达到 10 次即执行一次性变身。
func phase3bS04NightWitchMorphRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _ bool, _ bool, landed bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
				return
			}
			if !landed || castSk == nil || castSk.IsPassive {
				return
			}
			if attacker == nil || attacker.Side == defender.Side {
				return
			}
			if !phase3bS04IsNightWitchMorphSkill(passiveSk.OverviewID) {
				return
			}
			st := phase3bS04NightWitchStateForEngine(e)
			k := phase3bS04NightWitchKeyFor(e, defender)
			wk := phase3bS04NightWitchWaveKeyFor(e, defender)
			var castID uint64
			if e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
				castID = e.skillFWLive.currentResult.CastID
			}
			st.mu.Lock()
			if st.morphed[wk] {
				st.mu.Unlock()
				return
			}
			// CastID 非零时按施放去重（多段技能只算 1 次）；直调夹具无 live 帧时
			// 退化为逐次 dispatch 计数 —— 与 t225ClaimTrueAttackCast 同口径。
			if castID != 0 && st.lastCast[k] == castID {
				st.mu.Unlock()
				return
			}
			if castID != 0 {
				st.lastCast[k] = castID
			}
			st.hits[k]++
			hits := st.hits[k]
			st.mu.Unlock()
			if hits < phase3bS04NightWitchHitThreshold {
				return
			}
			e.phase3bS04NightWitchMorphLocked(defender, passiveSk, res)
		},
	}
}

// phase3bS04RemoveNightWitchImmortalLocked 摘除 5004 不屈 150902110：
// 既有 buff 实例 + 被动技能载荷同时清理。后者防的是「换波清 buff 后
// AttachPassiveSkills 按 f.Skills[*].Passives 原样重挂」这条通道。
func phase3bS04RemoveNightWitchImmortalLocked(e *CombatEngine, boss *CombatFighter, passiveSk *CombatSkill) {
	if boss == nil {
		return
	}
	if len(boss.Buffs) > 0 {
		e.removeFighterBuffsLocked(boss, "night_witch_remove_immortal", func(b *CombatBuff) bool {
			return b.StateID == phase3bS04StateNightWitchImmortal
		})
	}
	if passiveSk != nil && len(passiveSk.Passives) > 0 {
		kept := make([]int32, 0, len(passiveSk.Passives))
		for _, id := range passiveSk.Passives {
			if id == phase3bS04StateNightWitchImmortal {
				continue
			}
			kept = append(kept, id)
		}
		passiveSk.Passives = kept
	}
}

// phase3bS04NightWitchMorphCastLocked 构造主动形态的「变身」施放 profile。
// 沿用 t249（15902005）口径：
//   - IsPassive=false：走 runSpecialSkillLocked 的 SkillType==3 分支；
//   - Cooldown/CurrentCD=0：额外舞台不消费常规回合 CD；
//   - Passives=nil：主动施放绝不重贴 lv1Passive，否则 150902110 不屈会被挂回。
func phase3bS04NightWitchMorphCastLocked(boss *CombatFighter, passiveSk *CombatSkill) (*CombatSkill, int32) {
	if boss == nil || passiveSk == nil {
		return nil, 0
	}
	slot := int32(0)
	for _, s := range skillFullSortedSkillSlots(boss) {
		if cur := boss.Skills[s]; cur != nil && cur.OverviewID == passiveSk.OverviewID {
			slot = s
			break
		}
	}
	if slot == 0 {
		slot = passiveSk.SkillPos
	}
	if slot == 0 {
		slot = 4
	}
	base := passiveSk
	if base.SumID <= 0 || base.SkillType == 0 {
		lv := base.SkillLevel
		if lv <= 0 {
			lv = 1
		}
		if mgr := config.GetConfigManager(); mgr != nil {
			if rs := mgr.ResolveSkill(base.OverviewID, lv); rs != nil {
				if resolved := skillFromResolved(rs); resolved != nil {
					base = resolved
				}
			}
		}
	}
	morphCast := *base
	morphCast.IsPassive = false
	morphCast.Cooldown = 0
	morphCast.CurrentCD = 0
	morphCast.Passives = nil
	return &morphCast, slot
}

// phase3bS04NightWitchMorphLocked 执行一次性变身原子序列：
//  1. 置位单次门控（按场次+波次+单位，防重入）；
//  2. 清除自身全部减益（ExecuteDispelLocked 弱化全清，与既有变身族同源）；
//  3. 摘除 5004 不屈 150902110（buff 实例 + 被动载荷）；
//  4. 恢复一半生命值（EffectiveMaxHP()/2，沿用禁疗/受疗修正通道）；
//  5. 减少自身冷却时间（part04 既有 -1 口径）后通过 t35 额外舞台下发
//     SkillType=3 的 11902104/11902108（stageparam=4），同步客户端骨骼切换
//     与 ChangeFormSkill()，并刷新 SkillListPb。
//
// 返回是否真正执行（门控已置位或前置条件不满足时返回 false）。
func (e *CombatEngine) phase3bS04NightWitchMorphLocked(boss *CombatFighter, passiveSk *CombatSkill, res *SkillExecutionResult) bool {
	if e == nil || e.passivesDisabled || boss == nil || boss.IsDead || passiveSk == nil {
		return false
	}
	if !phase3bS04IsNightWitchMorphSkill(passiveSk.OverviewID) {
		return false
	}
	st := phase3bS04NightWitchStateForEngine(e)
	wk := phase3bS04NightWitchWaveKeyFor(e, boss)
	st.mu.Lock()
	if st.morphed[wk] {
		st.mu.Unlock()
		return false
	}
	st.morphed[wk] = true
	st.mu.Unlock()

	// 2) 清除自身全部减益状态。
	e.ExecuteDispelLocked(boss, 2, 0)
	// 3) 摘除不屈 150902110（buff + 被动载荷）。
	phase3bS04RemoveNightWitchImmortalLocked(e, boss, passiveSk)
	// 4) 恢复一半生命值（禁疗仍有效：清减益已先行，禁疗为减益会被一并清掉）。
	maxHP := boss.EffectiveMaxHP()
	rawHeal := maxHP / 2
	if rawHeal < 1 {
		rawHeal = 1
	}
	actualHeal := skillFullHealFighterLocked(e, boss, boss, rawHeal, res)
	// 5) 减少自身冷却时间 + 刷新技能列表，再按调用边界（6018 段内 vs 6016 回合边界）下发变身同步。
	part04AdjustAllCDsLocked(boss, -1)
	boss.SkillListPb = BuildSkillListPb(boss, e.Players, e.Enemies)

	morphCast, morphSlot := phase3bS04NightWitchMorphCastLocked(boss, passiveSk)
	if morphCast == nil || morphSlot == 0 {
		return true
	}
	if e.inStage {
		ran := e.t35RunExtraLocked(t35ExtraReq{
			actor:            boss.ID,
			actorRef:         t35ActorRefForEngineLocked(e, boss),
			actorRefRequired: true,
			slot:             morphSlot,
			targetPos:        boss.Position,
			stageparam:       4,
			key:              t35EventKey("part04:nightwitch:morph", boss.ID, passiveSk.OverviewID) + "|wave=" + itoa32(e.Wave),
			skill:            morphCast,
		})
		if !ran {
			e.morphLocked(boss, morphCast, nil)
		}
		return true
	}
	// B23: 回合结束 HP==1 边界变身发生在 AdvanceTimeline（即将下发 6016 RoundStart_S2C_Push），
	// 不得将 11902104/11902108 滞留在 6016 不消费的 pendingExtraStages 中（下一回合被击杀会被死人过滤吞掉）。
	// 直接就地切换形态并写入 6016 Preparebelist(51999998 治疗) + Patchlist(DelayDisplayPatch 重建形态单位)。
	e.morphLocked(boss, morphCast, nil)
	if actualHeal > 0 && IsValidBuffEffectID(genericHealBuffEffectID) {
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(boss.Side),
			Pos:      boss.Position,
			EffectID: genericHealBuffEffectID,
			Param1:   float32(actualHeal),
			Param2:   float32(boss.HP),
			Param3:   float32(boss.Shield),
		})
	}
	wave2NpBRecordBoundaryPatchLocked(e, boss)
	return true
}

func phase3bS04DeepGhostPassiveRule(upgradeAtkUp, permDefDown, gateS3Ready bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if permDefDown {
				phase3bS04SyncUndispellableDefDownLocked(e, holder, gateS3Ready)
			}
			return nil
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			if !isExtraAction && e.CurrentActor == actor {
				state := e.part04RuntimeStateLocked()
				k := part04Key(e, actor)
				state.s04WindowHits[k] = 0
				state.s04WindowCleanseUsed[k] = false
			}
			if permDefDown {
				phase3bS04SyncUndispellableDefDownLocked(e, actor, gateS3Ready)
			}
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || castSk == nil || castSk.IsPassive {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			if !permDefDown {
				state.attackedHits[k]++
				if state.attackedHits[k]%4 == 0 {
					if upgradeAtkUp && part04HasInfluence(defender, 1) {
						part04ApplyBuffDirect(e, defender, defender, phase3bS04StateAtkUpLarge, 2, "part04:15902411:atkupL")
					} else {
						part04ApplyBuffDirect(e, defender, defender, phase3bS04StateAtkUp, 2, "part04:15902408:atkup")
					}
				}
			} else {
				phase3bS04SyncUndispellableDefDownLocked(e, defender, gateS3Ready)
			}
			state.s04WindowHits[k]++
			if !state.s04WindowCleanseUsed[k] && state.s04WindowHits[k] >= 6 {
				state.s04WindowCleanseUsed[k] = true
				e.removeFighterBuffsByTypeLocked(defender, 2, 2)
				e.addProceedingLocked(defender, 0.50)
			}
		},
	}
}

func phase3bS04ScorpionInvincibleRule(accPermille int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			phase3bS04SyncScorpionInvincibleLocked(e, holder)
			if accPermille <= 0 {
				return nil
			}
			return []AttrModifier{{Enum: config.BuffAttrAcc, Value: accPermille}}
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			phase3bS04SyncScorpionInvincibleLocked(e, defender)
		},
	}
}

func phase3bS04UncrownedPassiveRule(otherPush float32, selfPush, dispelOnTurnEnd, dispelOnTurnStart bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || castSk == nil || castSk.IsPassive {
				return
			}
			others := phase3OtherLivingAllies(e, defender)
			if picked := phase3PickRandomN(e, others, 1, "part04:1590390x:push"); len(picked) > 0 {
				e.addProceedingLocked(picked[0], otherPush)
			}
			if selfPush {
				e.addProceedingLocked(defender, 0.05)
			}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if dispelOnTurnEnd && e != nil && !isExtraAction && actor != nil && !actor.IsDead && e.CurrentActor == actor {
				phase3bS04DispelOneEnemyImmunityLocked(e, actor)
			}
		},
	}
}

func phase3bS04KrakenNonBalancedRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			if mgr := config.GetConfigManager(); mgr != nil {
				if ag, ok := mgr.GetArmorGirl(target.ID); ok && ag != nil && ag.Career != 3 {
					return 1.50
				}
			}
			return 1.0
		},
	}
}

func phase3bS04FighterHasState(f *CombatFighter, stateID int32) bool {
	return f.HasBuff(stateID)
}

func phase3bS04ApplyPermanentBuffDirect(e *CombatEngine, source, target *CombatFighter, stateID int32, label string) bool {
	if e == nil || target == nil || target.IsDead || stateID <= 0 {
		return false
	}
	spec := BuffSpecFromConfig(stateID, 0)
	if spec == nil {
		return false
	}
	if source != nil {
		spec.SourceSide = source.Side
		spec.SourcePos = source.Position
		spec.WithSourceAtkSnapshot(source.EffectiveAtk())
	}
	spec.Label = label
	return e.applyBuffLocked(target.Side, target.Position, spec)
}

func phase3bS04SyncScorpionInvincibleLocked(e *CombatEngine, holder *CombatFighter) {
	if e == nil || holder == nil {
		return
	}
	hasOtherAlly := false
	if !holder.IsDead {
		for _, ally := range part04SortedLivingTeam(e, holder.Side) {
			if ally != holder {
				hasOtherAlly = true
				break
			}
		}
	}
	if hasOtherAlly {
		if !phase3bS04FighterHasState(holder, phase3bS04StateInvinciblePerm) {
			phase3bS04ApplyPermanentBuffDirect(e, holder, holder, phase3bS04StateInvinciblePerm, "part04:15902605:invincible")
		}
	} else {
		e.removeFighterBuffsLocked(holder, "part04_15902605_remove_invincible", func(b *CombatBuff) bool {
			return b.StateID == phase3bS04StateInvinciblePerm
		})
	}
}

func phase3bS04SyncUndispellableDefDownLocked(e *CombatEngine, holder *CombatFighter, gateS3Ready bool) {
	if e == nil || holder == nil {
		return
	}
	shouldApply := !holder.IsDead && !e.passivesDisabled
	if shouldApply && gateS3Ready {
		if s3 := holder.Skills[3]; s3 != nil && s3.CurrentCD == 0 {
			shouldApply = false
		}
	}
	for _, foe := range e.t47LivingFoesLocked(holder) {
		if shouldApply {
			if !phase3bS04FighterHasState(foe, phase3bS04StateDefDownPerm) {
				phase3bS04ApplyPermanentBuffDirect(e, holder, foe, phase3bS04StateDefDownPerm, "part04:15902429:defdown")
			}
		} else {
			e.removeFighterBuffsLocked(foe, "part04_15902429_remove_defdown", func(b *CombatBuff) bool {
				return b.StateID == phase3bS04StateDefDownPerm
			})
		}
	}
}

// phase3bS04SyncTwinWhiteDefAuraLocked updates the conditional -30% DEF aura on
// opposing living units for 15981864 / 15981870 whenever holder has DefDown.
func phase3bS04SyncTwinWhiteDefAuraLocked(e *CombatEngine, holder *CombatFighter) {
	if e == nil || holder == nil {
		return
	}
	ownerRef := holder.skillFWActor
	active := !holder.IsDead && !e.passivesDisabled && part04HasInfluence(holder, 102)
	foes := e.teamForSideLocked(t225FoeSide(e, holder))
	for _, pos := range combatPositions() {
		foe := foes[pos]
		if foe == nil {
			continue
		}
		kept := foe.SkillAllDerived[:0]
		for _, entry := range foe.SkillAllDerived {
			if entry.Key.Tag == phase3bS04TwinWhiteAuraTag && entry.Key.Owner == ownerRef {
				continue
			}
			kept = append(kept, entry)
		}
		foe.SkillAllDerived = kept
		if active && !foe.IsDead {
			foe.SkillAllDerived = append(foe.SkillAllDerived, SkillAllDerivedAttr{
				Key:  SkillAllDerivedKey{Owner: ownerRef, Tag: phase3bS04TwinWhiteAuraTag},
				Mods: []AttrModifier{{Enum: config.BuffAttrDefVary, Value: -300}},
			})
		}
	}
}

func phase3bS04DispelOneEnemyImmunityLocked(e *CombatEngine, holder *CombatFighter) bool {
	if e == nil || holder == nil || holder.IsDead || e.passivesDisabled {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	var cands []*CombatFighter
	for _, foe := range e.t47LivingFoesLocked(holder) {
		for _, b := range foe.Buffs {
			if b == nil || b.Duration <= 0 {
				continue
			}
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type != 0 && IsImmunityInfluence(st.Influence) {
				cands = append(cands, foe)
				break
			}
		}
	}
	if len(cands) == 0 {
		return false
	}
	picked := phase3PickRandomN(e, cands, 1, "part04:15903908:imm")
	if len(picked) == 0 {
		return false
	}
	tgt := picked[0]
	removed := false
	e.removeFighterBuffsLocked(tgt, "phase3b_s04_dispel_imm", func(b *CombatBuff) bool {
		if !removed && b.Duration > 0 {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type != 0 && IsImmunityInfluence(st.Influence) {
				removed = true
				return true
			}
		}
		return false
	})
	if removed {
		e.queueBuffEffectLocked(buffEffectWire{Side: string(tgt.Side), Pos: tgt.Position, EffectID: BuffEffectDispelBuff})
	}
	return removed
}

func phase3bS04AnyOpponentHasDebuff(e *CombatEngine, holder *CombatFighter) bool {
	if e == nil || holder == nil {
		return false
	}
	for _, foe := range e.t47LivingFoesLocked(holder) {
		if part04CountBuffsByType(foe, 2) > 0 {
			return true
		}
	}
	return false
}

// phase3bS04OnTurnEndLocked handles verified Slice 04 per-actor turn-end triggers:
//   - 15905004: any enemy turn-end -> +10% self push
//   - 15903009/10/13/14: every 3/4 ally turn-ends if no debuffed enemy -> self SkillJam (+DefDown on 13/14) 1t
//   - 15903908: own turn-end -> dispel 1 enemy immunity
//   - 15980344/45: Crystal (Element==2) turn-end -> +20% self push
//   - 15902408..11/29..32: own turn-end resets 6-hit inter-turn window + refreshes S3-ready DefDown
func (e *CombatEngine) phase3bS04OnTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil || e.passivesDisabled {
		return
	}
	state := e.part04RuntimeStateLocked()
	e.eachFighterLocked(func(holder *CombatFighter) {
		if holder == nil || holder.IsDead {
			return
		}
		for _, slot := range skillFWLiveFighterSlots(holder) {
			sk := holder.Skills[slot]
			if sk == nil {
				continue
			}
			switch sk.OverviewID {
			case 15980344, 15980345:
				if actor.Element == 2 {
					e.addProceedingLocked(holder, 0.20)
				}
			case 15903908:
				if actor == holder {
					phase3bS04DispelOneEnemyImmunityLocked(e, holder)
				}
			case 15903009, 15903010, 15903013, 15903014:
				if actor.Side == holder.Side {
					k := part04Key(e, holder)
					state.s04ReporterAllyTurns[k]++
					thresh := int32(3)
					if sk.OverviewID == 15903010 || sk.OverviewID == 15903014 {
						thresh = 4
					}
					if state.s04ReporterAllyTurns[k]%thresh == 0 && !phase3bS04AnyOpponentHasDebuff(e, holder) {
						part04ApplyBuffDirect(e, holder, holder, phase3bS04StateSkillJam, 1, "part04:"+itoa32(sk.OverviewID)+":jam")
						if sk.OverviewID == 15903013 || sk.OverviewID == 15903014 {
							part04ApplyBuffDirect(e, holder, holder, phase3bS04StateDefDown, 1, "part04:"+itoa32(sk.OverviewID)+":defdn")
						}
					}
				}
			case 15902104, 15902108:
				// 「回合结束时生命值 1 时…变换形态」：任意角色回合结束都扫全场
				// （原文未限定自身回合，且玩家把 Boss 打到 1 HP 后当回合结束即变身
				// 体感最自然）。一次性门控在 morphLocked 内部。
				if !holder.IsDead && holder.HP == 1 {
					e.phase3bS04NightWitchMorphLocked(holder, sk, nil)
				}
			case 15901107:
				// 原文：「自身回合结束时，赋予全体敌方目标<禁止恢复>状态，持续2回合」
				if actor == holder {
					for _, foe := range e.t47LivingFoesLocked(holder) {
						part04ApplyDebuffWithResist(e, holder, foe, 50000291, 2, 100, false, "part04:15901107:banheal")
					}
				}
			case 15903707, 15903708, 15903709:
				// 原文：「自身处于任意持续伤害状态时，赋予自身防御力下降状态，任意角色回合结束时进行判定」
				if part04HasInfluence(holder, 10001) || part04HasInfluence(holder, 10002) || part04HasInfluence(holder, 10003) {
					part04ApplyBuffDirect(e, holder, holder, phase3bS04StateDefDown, 1, "part04:"+itoa32(sk.OverviewID)+":dot-defdn")
				}
			case 15902408, 15902409, 15902410, 15902411, 15902429, 15902430, 15902431, 15902432:
				if actor == holder {
					k := part04Key(e, holder)
					state.s04WindowHits[k] = 0
					state.s04WindowCleanseUsed[k] = false
				}
				if sk.OverviewID >= 15902429 {
					phase3bS04SyncUndispellableDefDownLocked(e, holder, sk.OverviewID != 15902432)
				}
			}
		}
	})
}

// phase3bS04OnTurnStartLocked handles 15903909 own turn-start immunity dispel
// and 15904637/15904638 own turn-start HP<70% SpeedUp(2t)+CritRateUp(1t).
func (e *CombatEngine) phase3bS04OnTurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return
	}
	if skillFullFighterHoldsSkillLocked(actor, 15903909) != nil {
		phase3bS04DispelOneEnemyImmunityLocked(e, actor)
	}
	if skillFullFighterHoldsSkillLocked(actor, 15904637, 15904638) != nil {
		if mhp := actor.EffectiveMaxHP(); mhp > 0 && int64(actor.HP)*100 < int64(mhp)*70 {
			part04ApplyBuffDirect(e, actor, actor, phase3bS04StateSpdUp, 2, "part04:15904637:spdup")
			part04ApplyBuffDirect(e, actor, actor, 50000009, 1, "part04:15904637:critup")
		}
	}
}

// phase3bS04OnAllyAttackCastLocked handles 15920703: every 3 ally attack casts
// triggers AoE Unbuffable + Speed Down for 2 turns.
func (e *CombatEngine) phase3bS04OnAllyAttackCastLocked(caster *CombatFighter, sk *CombatSkill) {
	if e == nil || caster == nil || sk == nil || sk.IsPassive || sk.BoxType != 1 || e.passivesDisabled {
		return
	}
	state := e.part04RuntimeStateLocked()
	for _, holder := range part04SortedLivingTeam(e, caster.Side) {
		if skillFullFighterHoldsSkillLocked(holder, 15920703) == nil {
			continue
		}
		k := part04Key(e, holder)
		state.s04HawkAllyAttacks[k]++
		if state.s04HawkAllyAttacks[k]%3 != 0 {
			continue
		}
		for _, foe := range e.t47LivingFoesLocked(holder) {
			part04ApplyDebuffWithResist(e, holder, foe, phase3bS04StateUnbuffable, 2, 100, false, "part04:15920703:unbuff")
			part04ApplyDebuffWithResist(e, holder, foe, phase3bS04StateSpdDown, 2, 100, false, "part04:15920703:spddown")
		}
	}
}

// phase3bS04DeflectDRLocked applies 115000016's -30% damage reduction when an incoming hit deflects.
func (e *CombatEngine) phase3bS04DeflectDRLocked(defender *CombatFighter, dmg int32, deflected, ignoreDR bool) int32 {
	if e == nil || e.passivesDisabled || ignoreDR || !deflected || dmg <= 0 || defender == nil {
		return dmg
	}
	if skillFullFighterHoldsSkillLocked(defender, 115000016) == nil {
		return dmg
	}
	return part04ScaleDR(dmg, 30)
}

// phase3bS04EnemyTargetsSlot1 reports whether sk prioritizes opposing slot 1
// (15902401/15902404/15902405, 15904202/15904302).
func phase3bS04EnemyTargetsSlot1(sk *CombatSkill) bool {
	if sk == nil || sk.BoxType != 1 || sk.SkillLevel != 1 {
		return false
	}
	switch sk.OverviewID {
	case 15017672, 15017675, 15902401, 15902404, 15902405, 15904202, 15904302, 15904305:
		return true
	}
	return false
}
