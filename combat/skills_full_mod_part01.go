package combat

import (
	"fmt"
	"server/config"
	"server/skilltext"
)

func init() {
	RegisterSkillFullModifierPartition("PART01", skillsFullModPart01Rules)
}

func ghostHunterFollowupRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		HolderPostCastPreSnapshot: func(e *CombatEngine, holder *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if isExtraAction || castSk == nil || castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 {
				return
			}
			target := p12PrimaryOpponentTargetLocked(e, holder, res, targets)
			p12Run19002GhostFollowupLocked(e, holder, passiveSk, castSk, target, res, "post-cast")
		},
		OnAttackedHit: func(e *CombatEngine, holder, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _ bool, _ bool, landed bool, res *SkillExecutionResult) {
			if !landed || attacker == nil || attacker.IsDead {
				return
			}
			if p12CurrentCastIsExtraLocked(e) {
				return
			}
			p12Run19002GhostFollowupLocked(e, holder, passiveSk, castSk, attacker, res, "attacked")
		},
	}
}

func p12CurrentCastIsExtraLocked(e *CombatEngine) bool {
	if e == nil {
		return false
	}
	rt := e.SkillFWLiveLocked()
	return rt != nil && rt.currentResult != nil && rt.currentResult.Request.CastInput != nil && rt.currentResult.Request.CastInput.isExtraCast()
}

func p12PrimaryOpponentTargetLocked(e *CombatEngine, holder *CombatFighter, res *SkillExecutionResult, targets []*CombatFighter) *CombatFighter {
	if e == nil || holder == nil || res == nil {
		return nil
	}
	for _, hit := range res.TargetHits {
		if hit.MainTarget && hit.Side != holder.Side {
			if cand := e.teamForSideLocked(hit.Side)[hit.PosIndex]; cand != nil && !cand.IsDead {
				return cand
			}
		}
	}
	for _, target := range targets {
		if target != nil && !target.IsDead && target.Side != holder.Side {
			return target
		}
	}
	return part01FirstLivingFoe(e, holder)
}

var p12GhostHunterOverviewIDs = map[int32]bool{
	15019003: true,
	15019004: true,
	15019011: true,
	15019012: true,
	15019013: true,
	15019014: true,
}

// p12Resolve19002GhostHunterLocked returns the actual active skill held in the
// live slot. The overview whitelist and the exact original name are both
// required, so another skill renamed at display time cannot be substituted.
func p12Resolve19002GhostHunterLocked(holder *CombatFighter) (int32, *CombatSkill, bool) {
	if holder == nil || holder.IsDead {
		return 0, nil, false
	}
	for _, slot := range skillFullSortedSkillSlots(holder) {
		sk := holder.Skills[slot]
		if sk == nil || sk.IsPassive || !p12GhostHunterOverviewIDs[sk.OverviewID] {
			continue
		}
		name, ok := skilltext.SkillNameByOverview(sk.OverviewID)
		if !ok || name != "幽灵猎手" {
			continue
		}
		return slot, sk, true
	}
	return 0, nil, false
}

func p12Run19002GhostFollowupLocked(e *CombatEngine, holder *CombatFighter, passiveSk, castSk *CombatSkill, target *CombatFighter, res *SkillExecutionResult, source string) bool {
	if e == nil || holder == nil || holder.IsDead || passiveSk == nil || passiveSk.OverviewID != 15019002 || castSk == nil || target == nil || target.IsDead || holder.Side == target.Side || res == nil {
		return false
	}
	slot, ghost, ok := p12Resolve19002GhostHunterLocked(holder)
	if !ok || ghost.Cost <= 0 || holder.CP < ghost.Cost {
		return false
	}
	parentKey := res.roundPushCastKey
	if parentKey == "" {
		if rt := e.SkillFWLiveLocked(); rt != nil && rt.currentResult != nil {
			parentKey = rt.currentResult.Request.Key
		}
	}
	if parentKey == "" {
		return false
	}
	return e.t35RunExtraLocked(t35ExtraReq{
		actor:            holder.ID,
		actorRef:         t35ActorRefForEngineLocked(e, holder),
		actorRefRequired: true,
		slot:             slot,
		targetPos:        target.Position,
		key:              "p12:15019002:" + source + ":" + parentKey + ":" + itoa32(target.ID),
		stageparam:       4,
		spendEnergy:      true,
		skill:            ghost,
	})
}

var skillsFullModPart01Rules = map[int32]SkillFullModifierRule{
	15000191: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.executingCounter || actor == nil || target == nil || actor.IsDead || target.IsDead || actor.Side == target.Side || sk == nil || sk.SkillLevel != 1 {
				return
			}
			if !part01HasDebuff(target) {
				return
			}
			for _, slot := range skillFullSortedSkillSlots(actor) {
				child := actor.Skills[slot]
				if child != nil && !child.IsPassive && child.OverviewID == 15000192 && child.SkillLevel == 1 {
					e.t35RunExtraLocked(t35ExtraReq{
						actor:            actor.ID,
						actorRef:         t35ActorRefForEngineLocked(e, actor),
						actorRefRequired: true,
						slot:             slot,
						targetPos:        target.Position,
						key:              t35EventKey("part01mod:15000191:15000192", actor.ID, target.ID),
						stageparam:       4,
						skill:            child,
						damageOnly:       true,
					})
					return
				}
			}
		},
	},
	15000685: {
		AllyIncomingDR: func(_ *CombatEngine, defender, _, holder *CombatFighter, _, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || holder == nil || holder.IsDead || defender == nil || part01HasDebuff(defender) {
				return dmg
			}
			return part01ScaleDR(dmg, 10)
		},
	},
	15000804: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if part01HasShield(target) {
				return 1.35
			}
			return 1.0
		},
	},
	15000907: {
		IncomingDR:      part01ShuraIncomingDR,
		HolderDamageAmp: part01ShuraHolderDamageAmp,
	},
	15000908: {
		CastDamageAmp: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			return part01ShuraS3DamageAmp(e, actor, target, 0.002, 0.03, 1.15)
		},
	},
	15000909: {
		IncomingDR:      part01ShuraIncomingDR,
		HolderDamageAmp: part01ShuraHolderDamageAmp,
	},
	15000910: {
		CastDamageAmp: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			return part01ShuraS3DamageAmp(e, actor, target, 0.005, 0.05, 1.35)
		},
	},
	15003082: {
		PassiveDerived: func(_ *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if part01HasDebuff(holder) {
				return []AttrModifier{{Enum: config.BuffAttrRes, Value: 600}}
			}
			return nil
		},
	},
	15003085: {
		PassiveDerived: func(_ *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if part01HasDebuff(holder) {
				return []AttrModifier{{Enum: config.BuffAttrRes, Value: 1000}}
			}
			return nil
		},
	},
	15003682: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || !part01HasStealth(actor) {
				return
			}
			s1 := actor.Skills[1]
			if s1 == nil || s1.IsPassive {
				return
			}
			tgt := part01FirstLivingTarget(e, actor, targets)
			if tgt == nil {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            actor.ID,
				actorRef:         t35ActorRefForEngineLocked(e, actor),
				actorRefRequired: true,
				slot:             1,
				targetPos:        tgt.Position,
				key:              t35EventKey("part01mod:15003682:s1", actor.ID, tgt.ID),
				stageparam:       4,
				skill:            s1,
			})
		},
	},
	15003686: {
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || !part01HasStealth(defender) {
				return dmg
			}
			return part01ScaleDR(dmg, 15)
		},
	},
	15003781: {
		PostHit: func(_ *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if actor == nil || actor.IsDead || target == nil {
				return
			}
			if !part01HasInfluence(target, 109) {
				return
			}
			part01ExtendGainBuffs(actor, 1)
		},
	},
	15003884: {
		WasCritIncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _, wasCrit, ignoreDR bool) int32 {
			if ignoreDR || !wasCrit || dmg <= 0 {
				return dmg
			}
			return part01ScaleDR(dmg, 25)
		},
	},
	15004301: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, sk *CombatSkill, _ bool) float64 {
			if sk == nil || target == nil {
				return 1.0
			}
			maxHP := target.EffectiveMaxHP()
			if maxHP <= 0 || target.HP >= maxHP {
				return 1.0
			}
			lostPct := int64(maxHP-target.HP) * 100 / int64(maxHP)
			if lostPct <= 0 {
				return 1.0
			}
			return 1.0 + 0.002*float64(lostPct)
		},
	},
	15004484: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dealtDmg int32, _ bool, _ bool, landed bool, _ *SkillExecutionResult) {
			if e == nil || !landed || defender == nil || defender.IsDead || dealtDmg <= 0 {
				return
			}
			maxHP := defender.EffectiveMaxHP()
			if maxHP <= 0 || int64(dealtDmg)*100 <= int64(maxHP)*15 {
				return
			}
			part01ApplySelfBuff(e, defender, 40102114, 1, "part01mod:15004484")
		},
	},
	15004692: {
		CannotBeCounter: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill) bool {
			return heroBatch06ShuraInMode(actor)
		},
	},
	15004712: part01BurnDualPassiveRule(8, 15, 1.10),
	15004713: part01BurnDualPassiveRule(8, 15, 1.10),
	15004714: part01BurnDualPassiveRule(16, 30, 1.20),
	15004803: {CastDamageAmp: part01TargetGainAmp},
	15004804: {CastDamageAmp: part01TargetGainAmp},
	15004811: {CastDamageAmp: part01TargetGainAmp},
	15004812: {CastDamageAmp: part01TargetGainAmp},
	15004813: {CastDamageAmp: part01TargetGainAmp},
	15004814: {CastDamageAmp: part01TargetGainAmp},
	// 刀狩行光 S3（15005103）：攻击前有 75%/75%/80%/80%/90%/90%/100%/100% 概率对主目标外随机 1 名存活敌方
	// 施加〈共感领域〉(50051310) 2 回合，使本次 S3 主击当场触发共感反噬；单敌时池为空直接跳过。
	15005103: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			var mainTarget *CombatFighter
			if len(targets) > 0 {
				mainTarget = targets[0]
			}
			var others []*CombatFighter
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if foe != nil && !foe.IsDead && foe != mainTarget {
					others = append(others, foe)
				}
			}
			if len(others) == 0 {
				return
			}
			picked := others[e.rollUniformIndexLocked(actor, int32(len(others)), SkillFWRollAxisTargetSelection, "part01:15005103:empathy-pick", "part01:15005103:empathy-pick", 0)]
			probs := [8]int32{75, 75, 80, 80, 90, 90, 100, 100}
			idx := int(sk.SkillLevel) - 1
			if idx < 0 {
				idx = 0
			} else if idx >= len(probs) {
				idx = len(probs) - 1
			}
			e.applyStateWithResistGateLocked(actor, picked, 50051310, probs[idx], 2, stateApplyOptions{
				Cause:              "part01:15005103:empathy",
				Label:              "part01:15005103:empathy",
				LegacyHostile:      true,
				IncludeAtkSnapshot: true,
			})
		},
	},
	// 15005314：实机受击减伤（12%/30%）由 attacked_reduction_t299.go 唯一路径按「取最大」结算，
	// 仅在直接单测调用 skillFullIncomingDRLocked（castSk == nil）时返回对应减伤，绝不在真实命中双乘。
	15005314: {
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if castSk != nil || e == nil || ignoreDR || dmg <= 0 || defender == nil {
				return dmg
			}
			anyBurn, allBurn := part01EnemyBurnStatus(e, defender)
			if allBurn {
				return part01ScaleDR(dmg, 30)
			}
			if anyBurn {
				return part01ScaleDR(dmg, 12)
			}
			return dmg
		},
	},
	15006091: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk == ownerSk {
				return 500
			}
			return 0
		},
	},
	// 15005584（敌方被动）：受到攻击时有 20% 概率使用「以牙还牙」（15005582）反击。
	15005584: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || passiveSk == nil || passiveSk.SkillLevel <= 0 {
				return
			}
			if attacker == nil || attacker.IsDead || attacker.Side == defender.Side {
				return
			}
			if !e.t296AllowCounterLocked(attacker, castSk) || IsFighterStunned(defender) || fighterHasSkillLock(defender) || t35CounterQueuedFor(e, defender) {
				return
			}
			var counterSlot int32
			var counterSk *CombatSkill
			for _, slot := range skillFullSortedSkillSlots(defender) {
				if sk := defender.Skills[slot]; sk != nil && !sk.IsPassive && sk.OverviewID == 15005582 {
					counterSlot = slot
					counterSk = sk
					break
				}
			}
			if counterSk == nil {
				return
			}
			if !e.rollActiveBuffProbabilityLocked(defender, 20, "part01mod:15005584:counter", 0) {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            defender.ID,
				actorRef:         t35ActorRefForEngineLocked(e, defender),
				actorRefRequired: true,
				slot:             counterSlot,
				targetPos:        attacker.Position,
				key:              t35EventKey("part01mod:15005584:counter", defender.ID, attacker.ID),
				stageparam:       3,
				counter:          true,
				skill:            counterSk,
			})
		},
	},
	15006092: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk == ownerSk {
				return 500
			}
			return 0
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil || directKills <= 0 {
				return
			}
			ref := actor.skillFWActor
			if !isExtraAction {
				delete(e.chaseKillCounts, ref)
			}
			used := e.chaseKillCounts[ref]
			if used >= 3 {
				return
			}
			tgt := part01FirstLivingFoe(e, actor)
			if tgt == nil {
				return
			}
			if e.chaseKillCounts == nil {
				e.chaseKillCounts = make(map[SkillFWActorRef]int32)
			}
			e.chaseKillCounts[ref] = used + 1
			var slot int32
			for _, s := range skillFullSortedSkillSlots(actor) {
				if cur := actor.Skills[s]; cur != nil && cur.OverviewID == 15006092 {
					slot = s
					break
				}
			}
			if slot == 0 {
				slot = 1
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            actor.ID,
				actorRef:         t35ActorRefForEngineLocked(e, actor),
				actorRefRequired: true,
				slot:             slot,
				targetPos:        tgt.Position,
				key:              fmt.Sprintf("part01mod:15006092:%d:%d:%d", actor.ID, tgt.ID, used+1),
				stageparam:       4,
				skill:            sk,
			})
		},
	},
	15006094: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, dealtDmg int32, _ bool, _ bool, landed bool, _ *SkillExecutionResult) {
			if e == nil || !landed || defender == nil || defender.IsDead {
				return
			}
			if attacker != nil && !attacker.IsDead && attacker.Side != defender.Side && !e.executingCounter && part01CountGainBuffs(defender) > 0 {
				counterSlot, counterSk := part01FindCounterSkill(defender, 15006091)
				if counterSk != nil {
					e.t35RunExtraLocked(t35ExtraReq{
						actor:            defender.ID,
						actorRef:         t35ActorRefForEngineLocked(e, defender),
						actorRefRequired: true,
						slot:             counterSlot,
						targetPos:        attacker.Position,
						key:              t35EventKey("part01mod:15006094:counter", defender.ID, attacker.ID),
						stageparam:       3,
						counter:          true,
						skill:            counterSk,
					})
				}
			}
			if dealtDmg > 23000 && e.t296OncePerRound(defender, 15006094, "karma") {
				e.ExecuteDispelLocked(defender, 2, 2)
				part01ApplySelfBuff(e, defender, 40102124, 2, "part01mod:15006094:karma")
			}
		},
	},
	15006214: {
		PreCast: func(e *CombatEngine, _ *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			p2bPart01PreCast15006214(e, sk, targets)
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			p2bPart01PostHit15006214(e, actor, target)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			p2bPart01PostCast15006214(e, actor, sk, targets, res)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			// Guard against double-counting if t103SelfGaugePush or SkillAll already handled 15006214 self-push.
			if p, ok := t103SelfGaugePush(sk); ok && p > 0 {
				return
			}
			if e.skillFWLive != nil && e.skillFWLive.SkillAllOwnsSelfGaugeLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), 500) {
				return
			}
			e.addProceedingLocked(actor, 0.50)
		},
	},
	15007093: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil {
				return
			}
			switch target.Element {
			case 1:
				part01ApplySelfBuff(e, actor, 50000009, 2, "part01mod:15007093:fire")
			case 2:
				part01ApplySelfBuff(e, actor, 40102124, 2, "part01mod:15007093:crystal")
			case 3:
				part01ApplySelfBuff(e, actor, 40102106, 2, "part01mod:15007093:thunder")
			}
		},
	},
	15007094: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil {
				return
			}
			switch target.Element {
			case 1:
				part01ApplySelfBuff(e, actor, 50000009, 2, "part01mod:15007094:fire")
				part01ApplySelfBuff(e, actor, 40102144, 2, "part01mod:15007094:fire2")
			case 2:
				part01ApplySelfBuff(e, actor, 40102124, 2, "part01mod:15007094:crystal")
				part01ApplySelfBuff(e, actor, 40102125, 2, "part01mod:15007094:crystal2")
			case 3:
				part01ApplySelfBuff(e, actor, 40102106, 2, "part01mod:15007094:thunder")
				part01ApplySelfBuff(e, actor, 50000087, 2, "part01mod:15007094:thunder2")
			}
		},
	},
	15002885: {
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || e.executingCounter || actor == nil || actor.IsDead || castSk == nil || passiveSk == nil {
				return
			}
			for _, t := range targets {
				if t != nil && t.Side != actor.Side && !t.IsDead && t.Proceeding <= 0 {
					e.t39QueueExtraTurnLocked(actor)
					return
				}
			}
		},
	},
	15007096: {
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill, dmg int32, isGroup bool, ignoreDR bool) int32 {
			if ignoreDR || !isGroup || dmg <= 0 {
				return dmg
			}
			return part01ScaleDR(dmg, 20)
		},
	},
	15007097: {
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill, dmg int32, isGroup bool, ignoreDR bool) int32 {
			if ignoreDR || !isGroup || dmg <= 0 {
				return dmg
			}
			return part01ScaleDR(dmg, 30)
		},
	},
}

func part01ScaleDR(dmg, pct int32) int32 {
	if dmg <= 0 || pct <= 0 {
		return dmg
	}
	if pct >= 100 {
		return 0
	}
	res := int32(int64(dmg) * int64(100-pct) / 100)
	if res < 1 {
		return 1
	}
	return res
}

func part01ShuraIncomingDR(_ *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
	// Live attack hits (castSk != nil) already apply 15000907/15000909 DR via t299ReductionPctLocked
	// (max-of-DRs rule); skip here to avoid double-reducing on real casts while preserving direct API callers.
	if castSk != nil || ignoreDR || dmg <= 0 || defender == nil {
		return dmg
	}
	switch {
	case defender.CP >= 60:
		return part01ScaleDR(dmg, 32)
	case defender.CP >= 40:
		return part01ScaleDR(dmg, 24)
	case defender.CP >= 20:
		return part01ScaleDR(dmg, 16)
	default:
		return dmg
	}
}

func part01ShuraHolderDamageAmp(e *CombatEngine, holder, target *CombatFighter, castSk, _ *CombatSkill, _ bool) float64 {
	if e == nil || holder == nil || holder.IsDead || castSk == nil {
		return 1.0
	}
	var attacker *CombatFighter
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
		if part01FighterOwnsSkill(ally, castSk) {
			attacker = ally
			break
		}
	}
	if attacker == nil || attacker.CP <= 0 {
		return 1.0
	}
	amp := (attacker.CP / 20) * 5
	if amp > 25 {
		amp = 25
	}
	if target != nil && target.CP <= 0 {
		amp += 15
	}
	return 1.0 + float64(amp)/100.0
}

func part01ShuraS3DamageAmp(e *CombatEngine, actor, target *CombatFighter, selfStep, allyStep, zeroTargetMul float64) float64 {
	if e == nil || actor == nil {
		return 1.0
	}
	mult := 1.0
	if actor.CP > 0 {
		mult *= 1.0 + float64(actor.CP)*selfStep
	}
	steps := int32(0)
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
		if ally == actor || ally.CP <= 0 {
			continue
		}
		capped := ally.CP
		if capped > 100 {
			capped = 100
		}
		steps += capped / 20
	}
	if steps > 0 {
		mult *= 1.0 + float64(steps)*allyStep
	}
	if target != nil && target.CP <= 0 {
		mult *= zeroTargetMul
	}
	return mult
}

func part01BurnDualPassiveRule(anyDR, allDR int32, atkAmp float64) SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if e == nil || ignoreDR || dmg <= 0 || defender == nil {
				return dmg
			}
			anyBurn, allBurn := part01EnemyBurnStatus(e, defender)
			if allBurn {
				return part01ScaleDR(dmg, allDR)
			}
			if anyBurn {
				return part01ScaleDR(dmg, anyDR)
			}
			return dmg
		},
		HolderDamageAmp: func(e *CombatEngine, holder, _ *CombatFighter, castSk, _ *CombatSkill, _ bool) float64 {
			if e == nil || holder == nil || !part01FighterOwnsSkill(holder, castSk) {
				return 1.0
			}
			anyBurn, _ := part01EnemyBurnStatus(e, holder)
			if anyBurn {
				return atkAmp
			}
			return 1.0
		},
	}
}

func part01EnemyBurnStatus(e *CombatEngine, holder *CombatFighter) (anyBurn, allBurn bool) {
	foes := e.t47LivingFoesLocked(holder)
	if len(foes) == 0 {
		return false, false
	}
	burned := 0
	for _, f := range foes {
		if part01HasInfluence(f, 10003) {
			burned++
		}
	}
	return burned > 0, burned == len(foes)
}

func part01TargetGainAmp(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
	n := part01CountGainBuffs(target)
	if n <= 0 {
		return 1.0
	}
	return 1.40 + 0.10*float64(n)
}

func part01FighterOwnsSkill(f *CombatFighter, sk *CombatSkill) bool {
	if f == nil || sk == nil {
		return false
	}
	for _, s := range f.Skills {
		if s == sk || (s != nil && s.OverviewID == sk.OverviewID && s.SkillLevel == sk.SkillLevel && s.SkillPos == sk.SkillPos) {
			return true
		}
	}
	return false
}

func part01HasDebuff(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if isControlBuffState(b.StateID) {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && (st.Type == 2 || st.Type == 4) {
				return true
			}
		}
	}
	return false
}

func part01CountGainBuffs(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	count := 0
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if isShieldBuffState(b.StateID) {
			count++
			continue
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
				count++
			}
		}
	}
	return count
}

func part01ExtendGainBuffs(f *CombatFighter, turns int32) {
	if f == nil || turns <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		// HERO-P2-06: 跳过次数型增益（b.Uses > 0），避免把限次状态延长成跨回合持久状态。
		if b == nil || b.Duration <= 0 || b.Uses > 0 {
			continue
		}
		isGain := isShieldBuffState(b.StateID)
		if !isGain && mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
				isGain = true
			}
		}
		if isGain {
			b.Duration += turns
		}
	}
}

func part01HasShield(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	if f.Shield > 0 {
		return true
	}
	for _, b := range f.Buffs {
		if b != nil && isShieldBuffState(b.StateID) {
			return true
		}
	}
	return false
}

func part01HasStealth(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && isStealthBuffState(b.StateID) {
			return true
		}
	}
	return false
}

func part01HasInfluence(f *CombatFighter, inf int32) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == inf {
			return true
		}
	}
	return false
}

func part01ApplySelfBuff(e *CombatEngine, target *CombatFighter, stateID, dur int32, label string) {
	if e == nil || target == nil || target.IsDead || stateID <= 0 || dur <= 0 {
		return
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return
	}
	spec.Label = label
	spec.SourceSide = target.Side
	spec.SourcePos = target.Position
	e.applyBuffLocked(target.Side, target.Position, spec)
}

func part01FirstLivingTarget(e *CombatEngine, actor *CombatFighter, targets []*CombatFighter) *CombatFighter {
	for _, t := range targets {
		if t != nil && !t.IsDead && t.Side != actor.Side {
			return t
		}
	}
	return part01FirstLivingFoe(e, actor)
}

func part01FirstLivingFoe(e *CombatEngine, actor *CombatFighter) *CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	foes := e.t47LivingFoesLocked(actor)
	if len(foes) == 0 {
		return nil
	}
	return foes[0]
}

func part01FindCounterSkill(f *CombatFighter, preferredOv int32) (int32, *CombatSkill) {
	if f == nil {
		return 0, nil
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		if sk := f.Skills[slot]; sk != nil && !sk.IsPassive && sk.OverviewID == preferredOv {
			return slot, sk
		}
	}
	if sk := f.Skills[1]; sk != nil && !sk.IsPassive {
		return 1, sk
	}
	return 0, nil
}
