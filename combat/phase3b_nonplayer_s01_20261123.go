package combat

import (
	"sync"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART01", phase3bS01Part01Rules)
	RegisterSkillFullModifierPartition("PART02", phase3bS01Part02Rules)
	RegisterSkillFullModifierPartition("PART03", phase3bS01Part03Rules)
	RegisterSkillFullModifierPartition("PART04", phase3bS01Part04Rules)
}

const (
	phase3bStateAtkUp        int32 = 50000001
	phase3bStateDefUp        int32 = 50000005
	phase3bStateCritUp       int32 = 50000009
	phase3bStateAtkDown      int32 = 50000017
	phase3bStateSpdDown      int32 = 50000049
	phase3bStateCritDown     int32 = 50000081
	phase3bStateStun         int32 = 50000201
	phase3bStateBurn         int32 = 50000351
	phase3bStateImmunity     int32 = 50000371
	phase3bStateCritDmgUp    int32 = 50000381
	phase3bStateResUp        int32 = 50000393
	phase3bStateHitUp        int32 = 50000397
	phase3bStateStealth      int32 = 50033250
	phase3bStatePower        int32 = 50061210
	phase3bStatePierceModule int32 = 50113311
	phase3bStateBind         int32 = 50999040
	phase3bStateImmortalUnch int32 = 150902006
)

var phase3bRaidTwoBuffChoices = []int32{
	phase3bStateAtkUp,
	phase3bStateCritDmgUp,
	phase3bStateHitUp,
	phase3bStateDefUp,
	phase3bStateResUp,
	phase3bStateImmunity,
	phase3bStatePierceModule,
}

type phase3bBuffSnap struct {
	ptr *CombatBuff
	dur int32
}

type phase3bS01EngineState struct {
	mu          sync.Mutex
	once5084    map[SkillFWActorRef]bool
	once7585    map[SkillFWActorRef]bool
	last5tTurn  map[SkillFWActorRef]uint64
	turn5tCount map[SkillFWActorRef]int32
	pre6691Spd  map[SkillFWActorRef][]phase3bBuffSnap
	low6691Hit  map[SkillFWActorRef]bool
	hadGain298  bool
	pre298Stun  map[SkillFWActorRef][]phase3bBuffSnap
}

func phase3bS01StateForEngine(e *CombatEngine) *phase3bS01EngineState {
	if e == nil {
		return nil
	}
	if st := e.phase3bS01State.Load(); st != nil {
		return st
	}
	st := &phase3bS01EngineState{
		once5084:    make(map[SkillFWActorRef]bool),
		once7585:    make(map[SkillFWActorRef]bool),
		last5tTurn:  make(map[SkillFWActorRef]uint64),
		turn5tCount: make(map[SkillFWActorRef]int32),
	}
	if e.phase3bS01State.CompareAndSwap(nil, st) {
		return st
	}
	return e.phase3bS01State.Load()
}

func phase3bSnapshotStateOnFoesLocked(e *CombatEngine, actor *CombatFighter, stateID int32) map[SkillFWActorRef][]phase3bBuffSnap {
	out := make(map[SkillFWActorRef][]phase3bBuffSnap)
	if e == nil || actor == nil {
		return out
	}
	for _, foe := range e.t47LivingFoesLocked(actor) {
		var list []phase3bBuffSnap
		for _, b := range foe.Buffs {
			if b != nil && b.StateID == stateID {
				list = append(list, phase3bBuffSnap{ptr: b, dur: b.Duration})
			}
		}
		if len(list) > 0 {
			out[t35ActorRefForEngineLocked(e, foe)] = list
		}
	}
	return out
}

func phase3bRestoreStateOnFoesLocked(e *CombatEngine, actor *CombatFighter, stateID int32, snap map[SkillFWActorRef][]phase3bBuffSnap, skip func(SkillFWActorRef) bool) {
	if e == nil || actor == nil {
		return
	}
	for _, foe := range e.t47LivingFoesLocked(actor) {
		ref := t35ActorRefForEngineLocked(e, foe)
		if skip != nil && skip(ref) {
			continue
		}
		allowed := make(map[*CombatBuff]phase3bBuffSnap)
		for _, s := range snap[ref] {
			allowed[s.ptr] = s
		}
		e.removeFighterBuffsLocked(foe, "phase3b_restore_state", func(b *CombatBuff) bool {
			if b.StateID == stateID {
				if orig, ok := allowed[b]; ok {
					b.Duration = orig.dur
					return false
				}
				return true
			}
			return false
		})
	}
}

func phase3bS01SkillSlot(f *CombatFighter, target *CombatSkill) int32 {
	if f == nil || target == nil {
		return 0
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		if f.Skills[slot] == target {
			return slot
		}
	}
	return 0
}

func phase3bS01ApplyDebuffLocked(e *CombatEngine, actor, target *CombatFighter, stateID, itemShowID, dur int32, ignoreRes bool, label string) bool {
	if e == nil || actor == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	return e.applyStateWithResistGateLocked(actor, target, stateID, 100, dur, stateApplyOptions{
		ItemShowID:         itemShowID,
		Cause:              label,
		Label:              label,
		IgnoreResist:       ignoreRes,
		LegacyHostile:      true,
		QueueResistFloat:   true,
		IncludeAtkSnapshot: true,
	})
}

func phase3bS01ResetAllOwnCDsLocked(e *CombatEngine, f *CombatFighter, res *SkillExecutionResult) {
	if e == nil || f == nil {
		return
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.CurrentCD <= 0 {
			continue
		}
		sk.CurrentCD = 0
		if res != nil {
			if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
				res.CooldownUpdates = append(res.CooldownUpdates, entry)
			}
		}
	}
}

func (e *CombatEngine) resetSkillCDByOverviewLocked(f *CombatFighter, overviewID int32) {
	if f == nil || overviewID <= 0 {
		return
	}
	changed := false
	for _, slot := range skillFullSortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.OverviewID != overviewID || sk.CurrentCD == 0 {
			continue
		}
		sk.CurrentCD = 0
		changed = true
		if e != nil {
			if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
				e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
			}
		}
	}
	if changed && e != nil {
		f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	}
}

func newBlackFoxCounterAbove15PctRule(keyPrefix string) SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, passiveSk *CombatSkill, dealtDmg int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || passiveSk == nil {
				return
			}
			if e.executingCounter || t225HasControl(defender) {
				return
			}
			maxHP := defender.EffectiveMaxHP()
			if maxHP <= 0 || int64(dealtDmg)*100 <= int64(maxHP)*15 {
				return
			}
			slot := phase3bS01SkillSlot(defender, passiveSk)
			if slot == 0 {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            defender.ID,
				actorRef:         t35ActorRefForEngineLocked(e, defender),
				actorRefRequired: true,
				slot:             slot,
				targetPos:        attacker.Position,
				key:              t35EventKey(keyPrefix, defender.ID, attacker.ID),
				stageparam:       3,
				counter:          true,
				skill:            passiveSk,
			})
		},
	}
}

func phase3bS01NoCareerDefPassive(noCareer int32) func(*CombatEngine, *CombatFighter, *CombatSkill) []AttrModifier {
	return func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
		if e == nil || holder == nil || holder.IsDead || e.passivesDisabled {
			return nil
		}
		mgr := config.GetConfigManager()
		if mgr == nil {
			return nil
		}
		for _, foe := range e.t47LivingFoesLocked(holder) {
			if ag, ok := mgr.GetArmorGirl(foe.ID); ok && ag != nil && ag.Career == noCareer {
				return nil
			}
		}
		return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: 300}}
	}
}

// phase3bS01AssistRandomAllyRule migrated to skillall_batch_b_20261127.go (15000681 / 15005881).

func phase3bS01HitRateMinus200Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk != nil && ownerSk != nil && castSk == ownerSk {
				return -200
			}
			return 0
		},
	}
}

func phase3bS01ElementAmpRule(targetElement int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element == targetElement {
				return 1.50
			}
			return 1.0
		},
	}
}

func phase3bS01FindChongTianQuan(actor *CombatFighter) (int32, *CombatSkill) {
	if actor == nil {
		return 0, nil
	}
	for _, wantID := range []int32{15009581, 15009501} {
		for _, slot := range skillFullSortedSkillSlots(actor) {
			sk := actor.Skills[slot]
			if sk != nil && !sk.IsPassive && sk.OverviewID == wantID && sk.SkillLevel > 0 {
				return slot, sk
			}
		}
	}
	if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive && s1.SkillLevel > 0 {
		return 1, s1
	}
	return 0, nil
}

var phase3bS01Part01Rules = map[int32]SkillFullModifierRule{
	// 15000681 migrated to skillall_batch_b_20261127.go.
	// 15005084 H芙克希被动：HP 从 >50% 降至 <=50% 时，全战 1 次隐匿 1t + 重置全部技能 CD（治疗比例未配置保持 UNKNOWN）。
	15005084: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dealtDmg int32, _, _, _ bool, res *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || dealtDmg <= 0 {
				return
			}
			maxHP := defender.EffectiveMaxHP()
			if maxHP <= 0 {
				return
			}
			if int64(defender.HP)*2 > int64(maxHP) || int64(defender.HP+dealtDmg)*2 <= int64(maxHP) {
				return
			}
			st := phase3bS01StateForEngine(e)
			ref := t35ActorRefForEngineLocked(e, defender)
			st.mu.Lock()
			already := st.once5084[ref]
			if !already {
				st.once5084[ref] = true
			}
			st.mu.Unlock()
			if already {
				return
			}
			part01ApplySelfBuff(e, defender, phase3bStateStealth, 1, "p3b:15005084:stealth")
			phase3bS01ResetAllOwnCDsLocked(e, defender, res)
		},
	},
	// 15005881 migrated to skillall_batch_b_20261127.go.
	// 15006181 航点红榴骑士1技能：本次攻击命中率减少 20%。
	15006181: phase3bS01HitRateMinus200Rule(),
	// 15006182 航点红榴骑士2技能：本次攻击命中率减少 20%；处于〈怪力〉期间其他攻击未被闪避时追加「凯旋挥击」。
	15006182: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk != nil && ownerSk != nil && castSk == ownerSk {
				return -200
			}
			return 0
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || castSk == nil || passiveSk == nil || res == nil {
				return
			}
			if castSk.OverviewID == 15006182 || castSk.IsPassive || castSk.Heals || (castSk.BoxType != 0 && castSk.BoxType != 1) {
				return
			}
			if !part03HasState(actor, phase3bStatePower) {
				return
			}
			nonEvaded := false
			for _, h := range res.TargetHits {
				if !h.IsDodged() && h.DmgType != 5 {
					nonEvaded = true
					break
				}
			}
			if !nonEvaded {
				return
			}
			tgt := part01FirstLivingTarget(e, actor, targets)
			if tgt == nil {
				return
			}
			slot := phase3bS01SkillSlot(actor, passiveSk)
			if slot == 0 {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            actor.ID,
				actorRef:         t35ActorRefForEngineLocked(e, actor),
				actorRefRequired: true,
				slot:             slot,
				targetPos:        tgt.Position,
				key:              t35EventKey("p3b:15006182:sweep", actor.ID, tgt.ID),
				stageparam:       4,
				skill:            passiveSk,
			})
		},
	},
	// 15006183 航点红榴骑士3技能：本次攻击命中率减少 20%。
	15006183: phase3bS01HitRateMinus200Rule(),
	// 15006691 航点攻城蜘蛛1技能：伤害 < 目标最大生命 15% 时解除全部增益 + 速度下降 2 回合（part04 无条件 Desc2 50000049 在高伤分支通过 PreCast/PostCastPreSnapshot 回退屏蔽）。
	15006691: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := phase3bS01StateForEngine(e)
			snap := phase3bSnapshotStateOnFoesLocked(e, actor, phase3bStateSpdDown)
			st.mu.Lock()
			st.pre6691Spd = snap
			st.low6691Hit = make(map[SkillFWActorRef]bool)
			st.mu.Unlock()
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || p2bPart01TargetDeflectedInRes(res, target) {
				return
			}
			maxHP := target.EffectiveMaxHP()
			if maxHP <= 0 || int64(dealtDmg)*100 >= int64(maxHP)*15 {
				return
			}
			st := phase3bS01StateForEngine(e)
			ref := t35ActorRefForEngineLocked(e, target)
			st.mu.Lock()
			if st.low6691Hit == nil {
				st.low6691Hit = make(map[SkillFWActorRef]bool)
			}
			st.low6691Hit[ref] = true
			st.mu.Unlock()
			e.ExecuteDispelLocked(target, 1, -1)
			phase3bS01ApplyDebuffLocked(e, actor, target, phase3bStateSpdDown, 50999209, 2, false, "p3b:15006691:slow")
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := phase3bS01StateForEngine(e)
			st.mu.Lock()
			snap := st.pre6691Spd
			low := st.low6691Hit
			st.pre6691Spd = nil
			st.low6691Hit = nil
			st.mu.Unlock()
			phase3bRestoreStateOnFoesLocked(e, actor, phase3bStateSpdDown, snap, func(ref SkillFWActorRef) bool {
				return low[ref]
			})
		},
	},
	// 15006882 航点王牌骑士2技能：100% 概率无视目标抗性造成〈眩晕〉1 回合（part04 已占 SkillAll，这里补无视抗性）。
	15006882: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || p2bPart01TargetDeflectedInRes(res, target) {
				return
			}
			phase3bS01ApplyDebuffLocked(e, actor, target, phase3bStateStun, 50999602, 1, true, "p3b:15006882:stun")
		},
	},
	// 15006883 航点王牌骑士3技能：造成目标最大生命值 70% 的伤害（贯穿全部防御已由 t115 处理）。
	15006883: {
		OverridePower: func(e *CombatEngine, _, target *CombatFighter, _ *CombatSkill, segSumEff float64) (float64, float64, bool) {
			if target == nil || phase3bImmuneToMaxHPDmgLocked(e, target) {
				return 0, 0, false
			}
			mul := 1.0
			if segSumEff > 0 {
				mul = 1.0 / segSumEff
			}
			return float64(target.EffectiveMaxHP()) * 0.70, mul, true
		},
	},
	// 15007582 航点黑狐北斗2技能：受击 > 15% 最大生命值全体反击（致命 1HP 可解除不屈+15007583 CD 重置由 t249LethalBlackFoxLocked 承接）。
	15007582: newBlackFoxCounterAbove15PctRule("p3b:15007582:counter"),
	// 15007585 高难航点黑狐北斗2技能：受击 > 15% 最大生命值全体反击（致命 1HP 不可解除不屈+15007586 CD 重置由 phase3bLethal15007585Locked 提供挂点）。
	15007585: newBlackFoxCounterAbove15PctRule("p3b:15007585:counter"),
}

var phase3bS01Part02Rules = map[int32]SkillFullModifierRule{
	// 15009582 航点紫晶骑士萝丝梅莉2技能：目标存在增益状态时追加使用「冲天拳」并解除目标全部增益状态。
	15009582: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || e.executingCounter || actor == nil || actor.IsDead || target == nil || target.IsDead || actor.Side == target.Side {
				return
			}
			if p2bPart01TargetDeflectedInRes(res, target) || part01CountGainBuffs(target) == 0 {
				return
			}
			slot, chase := phase3bS01FindChongTianQuan(actor)
			if slot != 0 && chase != nil {
				e.t35RunExtraLocked(t35ExtraReq{
					actor:            actor.ID,
					actorRef:         t35ActorRefForEngineLocked(e, actor),
					actorRefRequired: true,
					slot:             slot,
					targetPos:        target.Position,
					key:              t35EventKey("p3b:15009582:chase", actor.ID, target.ID),
					stageparam:       4,
					skill:            chase,
				})
			}
			if !target.IsDead {
				e.ExecuteDispelLocked(target, 1, -1)
			}
		},
	},
	// 15010281 航点死亡苏利尔1技能：追加造成目标最大血量 10% 的固定伤害。
	15010281: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || phase3bImmuneToMaxHPDmgLocked(e, target) {
				return
			}
			bonus := int32(float64(target.EffectiveMaxHP()) * 0.10)
			if bonus > 0 {
				skillFullDealBonusDamageLocked(e, actor, target, bonus, res)
			}
		},
	},
}

var phase3bS01Part03Rules = map[int32]SkillFullModifierRule{
	// 15016478 2阶段被动：敌方无战术型(Career=4)+30%防御；主阶段攻击后若有增益追加「饱和攻击」(15016475)（D2-07）。
	15016478: {
		PassiveDerived: phase3bS01NoCareerDefPassive(4),
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || isExtraAction || actor == nil || actor.IsDead || e.CurrentActor != actor {
				return
			}
			if castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			var tPos int32
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				tPos = tgt.Position
			}
			e.bossAuditTriggerSaturationLocked(actor, 15016475, tPos, false, "boss:15016478:saturation")
		},
	},
	// 15016483 1阶段3技能：对全体目标造成〈速度下降〉和〈束缚〉状态，持续 2 回合。
	// 15016483 migrated to skillall_batch_b_20261127.go.
	// 15016488 2阶段被动：敌方无战术型(Career=4)+30%防御；自身攻击或受击后若有增益追加「饱和攻击」(15016485)，自身每回合限 1 次（D2-07）。
	15016488: {
		PassiveDerived: phase3bS01NoCareerDefPassive(4),
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			if castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			var tPos int32
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				tPos = tgt.Position
			}
			e.bossAuditTriggerSaturationLocked(actor, 15016485, tPos, true, "boss:15016488:saturation:atk")
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || e.executingCounter || defender == nil || defender.IsDead || t225HasControl(defender) {
				return
			}
			var tPos int32
			if attacker != nil && !attacker.IsDead && attacker.Side != defender.Side {
				tPos = attacker.Position
			}
			e.bossAuditTriggerSaturationLocked(defender, 15016485, tPos, true, "boss:15016488:saturation:hit")
		},
	},
	// 15016665 四层玄鸟boss刘星谣2技能：仅当敌方存在无增益目标时赋予自身〈暴击率上升〉2 回合。
	15016665: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if part01CountGainBuffs(foe) == 0 {
					part01ApplySelfBuff(e, actor, phase3bStateCritUp, 2, "p3b:15016665:critup")
					return
				}
			}
		},
	},
	// 15016683 1阶段3技能：对苍晶(Element=2)目标伤害 +50%（D2-01）。
	15016683: phase3bS01ElementAmpRule(2),
	// 15016693 1阶段3技能：对热熔(Element=1)目标伤害 +50%。
	15016693: phase3bS01ElementAmpRule(1),
	// 15017672 总力boss-克拉肯-1阶段2技能：攻击非防卫型(Career!=2)目标时增加 50% 伤害。
	15017672: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			mgr := config.GetConfigManager()
			if mgr != nil {
				if ag, ok := mgr.GetArmorGirl(target.ID); ok && ag != nil && ag.Career == 2 {
					return 1.0
				}
			}
			return 1.50
		},
	},
	// 15017682 / 86 / 92 / 96：空 Desc2 主动 debuff 补全。
	// 15017682 / 15017686 / 15017692 / 15017696 migrated to skillall_batch_b_20261127.go.
}

func phase3bS01Push2Allies30Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range e.t35RandomLivingAlliesLocked(actor, 2) {
				if ally != nil && !ally.IsDead {
					e.addProceedingLocked(ally, 0.30)
				}
			}
		},
	}
}

var phase3bS01Part04Rules = map[int32]SkillFullModifierRule{
	// 15100103 / 05 / 07 / 99 推进随机 2 名己方目标行动条 30%（part04 已占 SkillAll 50999009，跨区合并待后续）。
	15100103: phase3bS01Push2Allies30Rule(),
	15100105: phase3bS01Push2Allies30Rule(),
	15100107: phase3bS01Push2Allies30Rule(),
	15100199: phase3bS01Push2Allies30Rule(),
	// 15100298：如自身存在增益状态，则对目标造成眩晕 1 回合（part02 已占 SkillAll 无条件落眩晕，无增益时通过 PreCast/PostCastPreSnapshot 回退）。
	15100298: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := phase3bS01StateForEngine(e)
			hadGain := part01CountGainBuffs(actor) > 0
			snap := phase3bSnapshotStateOnFoesLocked(e, actor, phase3bStateStun)
			st.mu.Lock()
			st.hadGain298 = hadGain
			st.pre298Stun = snap
			st.mu.Unlock()
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := phase3bS01StateForEngine(e)
			st.mu.Lock()
			hadGain := st.hadGain298
			snap := st.pre298Stun
			st.hadGain298 = false
			st.pre298Stun = nil
			st.mu.Unlock()
			if !hadGain {
				phase3bRestoreStateOnFoesLocked(e, actor, phase3bStateStun, snap, nil)
			}
		},
	},
	// 15100308 / 15100310 三色塔兄贵猫球2技能：全体 1 个烧伤 2 回合。
	// 15100308 / 15100310 migrated to skillall_batch_b_20261127.go.
}

// ---- Out-of-whitelist 1-line hookup helpers (tested directly; hookups reported to @coordinator) ----

// phase3bLethal15007585Locked handles 15007585 fatal survive at 1 HP +
// undispellable Immortal 3t (150902006) + reset 式神「黑权现」 (15007586) CD.
// Hookup target: buff_tick.go resolveFatalOutcomeLocked right after t249LethalBlackFoxLocked.
func (e *CombatEngine) phase3bLethal15007585Locked(f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || !f.IsDead || f.HP > 0 {
		return false
	}
	if skillFullFighterHoldsSkillLocked(f, 15007585) == nil {
		return false
	}
	if _, ok := e.buffStateInfluenceLocked(f, IsImmortalInfluence); ok {
		return false
	}
	st := phase3bS01StateForEngine(e)
	ref := t35ActorRefForEngineLocked(e, f)
	st.mu.Lock()
	used := st.once7585[ref]
	if !used {
		st.once7585[ref] = true
	}
	st.mu.Unlock()
	if used {
		return false
	}
	spec := BuffSpecFromConfig(phase3bStateImmortalUnch, 3)
	if spec == nil {
		return false
	}
	spec.Label = "p3b:15007585:immortal"
	spec.SourceSide = f.Side
	spec.SourcePos = f.Position
	f.HP = 1
	f.IsDead = false
	e.applyBuffLocked(f.Side, f.Position, spec)
	e.resetSkillCDByOverviewLocked(f, 15007586)
	return true
}

// phase3bAllySharePct15009382 returns 15% ally damage share for 15009382.
// Hookup target: residual_named_t182.go t182SharePctWithEngineLocked.
func phase3bAllySharePct15009382(holder, victim *CombatFighter) (float64, bool) {
	if holder == nil || victim == nil || holder.IsDead || holder.Side != victim.Side || holder == victim {
		return 0, false
	}
	if skillFullFighterHoldsSkillLocked(holder, 15009382) == nil {
		return 0, false
	}
	return 15.0, true
}

// phase3bGaugePushScaleLocked returns 1.20 when any living unit holds 15016667/68/69.
// Hookup target: engine_timeline.go addProceedingLocked (amount > 0).
func (e *CombatEngine) phase3bGaugePushScaleLocked(_ *CombatFighter) float32 {
	if e == nil || e.passivesDisabled {
		return 1.0
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range skillFullSortedFightersLocked(team) {
			if skillFullFighterHoldsSkillLocked(f, 15016667, 15016668, 15016669) != nil {
				return 1.20
			}
		}
	}
	return 1.0
}

// phase3bDeflectIncomingDRLocked applies -30% incoming damage on deflected hits for 15016677/78/87/88/97/98.
// Hookup target: skillfw_live_effects.go skillFWCastHitComputeDamageLocked after skillFullIncomingDRWithCritLocked.
func (e *CombatEngine) phase3bDeflectIncomingDRLocked(defender *CombatFighter, dmg int32, deflected, ignoreDR bool) int32 {
	if e == nil || e.passivesDisabled || !deflected || ignoreDR || dmg <= 0 || defender == nil || defender.IsDead {
		return dmg
	}
	if skillFullFighterHoldsSkillLocked(defender, 15016677, 15016678, 15016687, 15016688, 15016697, 15016698) == nil {
		return dmg
	}
	return part03ScaleDR(dmg, 0.30)
}

// phase3bImmuneToMaxHPDmgLocked reports whether target holds a raid passive immune to target-maxHP% damage.
// Hookup target: skillfw_live_effects.go / target_hp_mix_t103.go maxHP% bonus damage checks.
func phase3bImmuneToMaxHPDmgLocked(e *CombatEngine, target *CombatFighter) bool {
	if e == nil || e.passivesDisabled || target == nil || target.IsDead {
		return false
	}
	return skillFullFighterHoldsSkillLocked(target,
		15016467, 15016468,
		15016477, 15016478, 15016487, 15016488,
		15016677, 15016678, 15016687, 15016688, 15016697, 15016698,
		15017677, 15017678, 15904207, 15904208, 15904307, 15904308,
	) != nil
}

func phase3bRemoveBuffsByInfluenceLocked(e *CombatEngine, target *CombatFighter, influences ...int32) int {
	if e == nil || target == nil || len(target.Buffs) == 0 || len(influences) == 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	want := make(map[int32]bool, len(influences))
	for _, inf := range influences {
		want[inf] = true
	}
	kept := target.Buffs[:0]
	removed := 0
	for _, b := range target.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && want[st.Influence] {
			removed++
			continue
		}
		kept = append(kept, b)
	}
	target.Buffs = kept
	if removed > 0 {
		e.syncShieldAfterBuffLossLocked(target)
	}
	return removed
}

func phase3bPickTwoBuffStates(e *CombatEngine, holder *CombatFighter) [2]int32 {
	n := len(phase3bRaidTwoBuffChoices)
	var h uint64 = 14695981039346656037
	if e != nil {
		h ^= uint64(e.BattleID)*1099511628211 ^ uint64(e.Round)*131 ^ uint64(e.roundStartTurnID)*17
	}
	if holder != nil {
		h ^= uint64(holder.Position)*31 ^ uint64(holder.ID)
	}
	h ^= h >> 13
	h *= 1099511628211
	i1 := int(h % uint64(n))
	h ^= h >> 13
	h *= 1099511628211
	i2 := int(h % uint64(n-1))
	if i2 >= i1 {
		i2++
	}
	return [2]int32{phase3bRaidTwoBuffChoices[i1], phase3bRaidTwoBuffChoices[i2]}
}

// phase3bOnTurnEndLocked executes turn-end clauses for 15016477/78/87/88
// (every 5 global turn-ends: cleanse 5105 unbuffable or grant 2 of 7 buffs 2t;
// 15016478 own turn-end cleanse AtkDown+AccDown; 15016488 own turn-end cleanse SpdDown)
// and refreshes PassiveDerived.
// Hookup target: event_round_t225.go t225RoundDispatchLocked (!isStart branch).
func (e *CombatEngine) phase3bOnTurnEndLocked(actor *CombatFighter) {
	if e == nil || e.passivesDisabled {
		return
	}
	e.skillFullRefreshAllPassiveDerivedLocked()
	st := phase3bS01StateForEngine(e)
	turnID := e.roundStartTurnID
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, holder := range skillFullSortedFightersLocked(team) {
			if holder == nil || holder.IsDead {
				continue
			}
			sk := skillFullFighterHoldsSkillLocked(holder, 15016477, 15016478, 15016487, 15016488)
			if sk == nil {
				continue
			}
			if actor == holder {
				switch sk.OverviewID {
				case 15016478:
					phase3bRemoveBuffsByInfluenceLocked(e, holder, 101, 114)
				case 15016488:
					phase3bRemoveBuffsByInfluenceLocked(e, holder, 109)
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
					part01ApplySelfBuff(e, holder, sid, 2, "p3b:150164xx:5t")
				}
			}
		}
	}
}
