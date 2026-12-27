package combat

import (
	"math"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART02", skillsFullModPart02Rules)
}

type part02RuntimeState struct {
	hadBuffBeforeCast  map[SkillFWActorRef]bool
	shieldBeforeDamage map[SkillFWActorRef]int32
	nonAttackCount     map[SkillFWActorRef]int32
	mod109TrigCount    map[SkillFWActorRef]int32
	mod109CleanseRound map[SkillFWActorRef]int32
	mod109CleanseUsed  map[SkillFWActorRef]bool
	mod111PreSeq       map[SkillFWActorRef]uint64
	karumiaDetonated   map[SkillFWActorRef]bool
}

// part02RuntimeStateLocked returns state owned by this battle. Callers already
// hold e.mu; the maps are lazily allocated so existing constructors need no
// extra initialization.
func (e *CombatEngine) part02RuntimeStateLocked() *part02RuntimeState {
	if e == nil {
		return nil
	}
	if e.part02Runtime == nil {
		e.part02Runtime = &part02RuntimeState{
			hadBuffBeforeCast:  make(map[SkillFWActorRef]bool),
			shieldBeforeDamage: make(map[SkillFWActorRef]int32),
			nonAttackCount:     make(map[SkillFWActorRef]int32),
			mod109TrigCount:    make(map[SkillFWActorRef]int32),
			mod109CleanseRound: make(map[SkillFWActorRef]int32),
			mod109CleanseUsed:  make(map[SkillFWActorRef]bool),
			mod111PreSeq:       make(map[SkillFWActorRef]uint64),
			karumiaDetonated:   make(map[SkillFWActorRef]bool),
		}
	}
	return e.part02Runtime
}

func (e *CombatEngine) resetPart02RuntimeLocked() {
	if e != nil {
		e.part02Runtime = nil
	}
}

var skillsFullModPart02Rules = map[int32]SkillFullModifierRule{
	15008084: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || !part01HasShield(actor) {
				return
			}
			tgt := part01FirstLivingTarget(e, actor, targets)
			if tgt == nil {
				return
			}
			part02TriggerRandomAllyAssistLocked(e, actor, tgt, "part02mod:15008084:assist")
		},
	},
	15009601: {
		CastDamageAmp: part02CorrosionAmp(0.15),
	},
	15009602: part02BasiliskS2Rule(),
	15009604: part02BasiliskS2Rule(),
	15009792: {
		IgnoreShare: true,
	},
	15010203: {
		CastDamageAmp: part02BurnAmp(0.15),
	},
	15010211: {
		CastDamageAmp: part02BurnAmp(0.15),
	},
	15010212: {
		CastDamageAmp:       part02BurnAmp(0.15),
		PostCastPreSnapshot: part02MarkDirectKillCoreBroken,
	},
	15010213: {
		CastDamageAmp:       part02BurnAmp(0.15),
		PostCastPreSnapshot: part02MarkDirectKillCoreBroken,
	},
	15010214: {
		CastDamageAmp:       part02BurnAmp(0.30),
		PostCastPreSnapshot: part02MarkDirectKillCoreBroken,
	},
	15010891: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			var burned *CombatFighter
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side && part01HasInfluence(t, 10003) {
					burned = t
					break
				}
			}
			if burned == nil {
				return
			}
			part02TriggerRandomAllyAssistLocked(e, actor, burned, "part02mod:15010891:assist")
		},
	},
	15011102: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || dealtDmg <= 0 {
				return
			}
			e.ExecuteDispelLocked(target, 1, 1)
		},
	},
	15012601: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part02RuntimeStateLocked()
			state.hadBuffBeforeCast[t35ActorRefForEngineLocked(e, actor)] = part01CountGainBuffs(actor) > 0
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			state := e.part02RuntimeStateLocked()
			key := t35ActorRefForEngineLocked(e, actor)
			had := state.hadBuffBeforeCast[key]
			delete(state.hadBuffBeforeCast, key)
			if isExtraAction || !had || sk.SkillLevel < 1 || sk.SkillLevel > 6 {
				return
			}
			pushes := [...]float32{0.05, 0.05, 0.07, 0.07, 0.10, 0.10}
			e.addProceedingLocked(actor, pushes[sk.SkillLevel-1])
		},
	},
	15012603: {
		IgnoreShare:   true,
		CastDamageAmp: part02Below70Amp,
	},
	15012604: {
		IgnoreShare:   true,
		CastDamageAmp: part02Below70Amp,
	},
	15012701: {
		OverridePower: func(_ *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, segSumEff float64) (float64, float64, bool) {
			if actor == nil || sk == nil || sk.SkillLevel < 1 || sk.SkillLevel > 8 || segSumEff <= 0 {
				return 0, 0, false
			}
			atkRates := [...]float64{0.530, 0.557, 0.557, 0.583, 0.583, 0.636, 0.636, 0.689}
			hpRates := [...]float64{0.085, 0.089, 0.089, 0.093, 0.093, 0.102, 0.102, 0.110}
			lv := sk.SkillLevel - 1
			base := (float64(actor.EffectiveAtk())*atkRates[lv] + float64(actor.EffectiveMaxHP())*hpRates[lv]) / segSumEff
			return base, 1.0, true
		},
	},
	15012703: {
		PostCastPreSnapshot: part02GrantHighestMaxHPAllyTaunt,
	},
	15012704: {
		PostCastPreSnapshot: part02GrantHighestMaxHPAllyTaunt,
	},
	15012803: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := e.part02RuntimeStateLocked()
			st.mod111PreSeq[t35ActorRefForEngineLocked(e, actor)] = e.buffApplySeq
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			st := e.part02RuntimeStateLocked()
			ref := t35ActorRefForEngineLocked(e, actor)
			preSeq := st.mod111PreSeq[ref]
			delete(st.mod111PreSeq, ref)
			hasAtkUp := part01HasInfluence(actor, 1) || part01HasInfluence(actor, 1001)
			hasDefUp := part01HasInfluence(actor, 2) || part01HasInfluence(actor, 1002)
			if !hasAtkUp || !hasDefUp {
				e.removeFighterBuffsLocked(actor, "part02mod:15012803:strip", func(b *CombatBuff) bool {
					return b.Application.Seq > preSeq &&
						((!hasAtkUp && b.StateID == 40102144) || (!hasDefUp && b.StateID == 40502124))
				})
			}
			if hasAtkUp {
				part01ApplySelfBuff(e, actor, 40102144, 2, "part02mod:15012803:pierce")
			}
			if hasDefUp {
				part01ApplySelfBuff(e, actor, 40502124, 2, "part02mod:15012803:dmgreduce")
			}
		},
	},
	15013002: {
		PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, passiveSk *CombatSkill) []AttrModifier {
			if passiveSk == nil || passiveSk.SkillLevel < 1 || passiveSk.SkillLevel > 6 {
				return nil
			}
			hpBonus := [...]int32{200, 250, 300, 300, 350, 400}
			return []AttrModifier{{Enum: config.BuffAttrHPVary, Value: hpBonus[passiveSk.SkillLevel-1]}}
		},
	},
	15013004: {
		PostCastPreSnapshot: part02MarkDirectKillCoreBroken,
	},
	15013801: {
		// User-authorized calibration on 2026-11-28: honor literal I18n 「全体目标」 for 15013801's
		// has-buff branch (75/75/85/85/100/100% chance to dispel 1 gain buff from all living enemies).
		// Primary target is dispelled in SkillAll after-action (after the !has-buff self-push gate),
		// so all other living enemies are dispelled here while primary's gain state is intact.
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil || sk.SkillLevel < 1 || sk.SkillLevel > 6 {
				return
			}
			primary := b02L05KatiePrimaryTargetLocked(e, actor, targets, res)
			if primary == nil || skillAllCountBuffs(primary, "buff") <= 0 {
				return
			}
			chances := [...]int32{750, 750, 850, 850, 1000, 1000}
			chance := chances[sk.SkillLevel-1]
			sourcePath := "Skilloverview_lv" + itoa32(sk.SkillLevel) + "Desc_15013801"
			rt := e.SkillFWLiveLocked()
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if foe == nil || foe == primary {
					continue
				}
				hit := false
				if skillAllRollHookForTest != nil {
					if out, handled := skillAllRollHookForTest(chance); handled {
						hit = out
					} else if isProbabilityRollerCustom() {
						hit = probabilityRoller(chance / 10)
					} else {
						hit = rt.rollPermilleLocked(foe, chance, SkillFWRollAxisDispel, "part02:15013801:dispel", sourcePath, uint16(foe.Position))
					}
				} else if isProbabilityRollerCustom() {
					hit = probabilityRoller(chance / 10)
				} else {
					hit = rt.rollPermilleLocked(foe, chance, SkillFWRollAxisDispel, "part02:15013801:dispel", sourcePath, uint16(foe.Position))
				}
				if hit {
					e.ExecuteDispelLocked(foe, 1, 1)
				}
			}
		},
	},
	15013803: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				spec := BuffSpecFromConfig(50138310, 0)
				if spec == nil {
					continue
				}
				spec.Uses = 1
				spec.Label = "part02mod:15013803:limited"
				spec.SourceSide = actor.Side
				spec.SourcePos = actor.Position
				e.applyBuffLocked(ally.Side, ally.Position, spec)
			}
		},
	},
	15013903: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part02RuntimeStateLocked()
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side && t.Shield > 0 {
					state.shieldBeforeDamage[t35ActorRefForEngineLocked(e, t)] = t.Shield
				}
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part02RuntimeStateLocked()
			for _, t := range targets {
				if t == nil {
					continue
				}
				key := t35ActorRefForEngineLocked(e, t)
				shieldAmt := state.shieldBeforeDamage[key]
				delete(state.shieldBeforeDamage, key)
				if shieldAmt > 0 && !t.IsDead && t.Side != actor.Side {
					skillFullDealBonusDamageLocked(e, actor, t, shieldAmt*3, res)
				}
			}
		},
	},
	15013912: part02ChunNonAtkRule(false),
	15013913: part02ChunNonAtkRule(false),
	15013914: part02ChunNonAtkRule(true),
	15014001: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element == 2 {
				return 0.85
			}
			return 1.0
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Element != 1 || dealtDmg <= 0 {
				return
			}
			healAmt := int32(int64(dealtDmg) * 20 / 100)
			if healAmt > 0 {
				skillFullHealFighterLocked(e, actor, actor, healAmt, res)
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil || sk.SkillLevel < 1 || sk.SkillLevel > 4 {
				return
			}
			hpPcts := [...]float64{0.064, 0.067, 0.073, 0.083}
			pct := hpPcts[sk.SkillLevel-1]
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side && t.Element == 2 {
					raw := int32(float64(t.EffectiveMaxHP()) * pct)
					if raw > 0 {
						skillFullDealBonusDamageLocked(e, actor, t, raw, res)
					}
					return
				}
			}
		},
	},
	15014003: {
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 {
			return 300
		},
	},
	15014301: part02KarumiaS1Rule(false, false, 1.0),
	15014311: part02KarumiaS1Rule(false, false, 1.0),
	15014312: part02KarumiaS1Rule(true, true, 1.0),
	// User-authorized calibration on 2026-11-28: 15014313/15014314 (Kalmia EW20/EW30 S1)
	// increase burn detonation damage by +30% (1.30x) on both S1 active and S3 passive detonation.
	15014313: part02KarumiaS1Rule(true, true, 1.30),
	15014314: part02KarumiaS1Rule(true, false, 1.30),
	15010702: part03SpiderCoverRule(false),
	15010704: part03SpiderCoverRule(true),
	15010914: {
		IncomingDR: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || e == nil || e.passivesDisabled || dmg <= 0 || defender == nil {
				return dmg
			}
			if !part02IsPierceAttack(e, attacker, defender, castSk) {
				return dmg
			}
			return part03ScaleDR(dmg, 0.30)
		},
		AllyOnAttackedHit: part02Mod109CleanseOnAttackedHit,
	},
	15010902: {
		AllyIncomingDR: func(e *CombatEngine, _, _, _ *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if ignoreDR || e == nil || isGroup || dmg <= 0 || passiveSk == nil {
				return dmg
			}
			if !e.executingCounter && !e.t35Draining {
				return dmg
			}
			dr := []float64{0.16, 0.18, 0.18, 0.20, 0.20, 0.24}[part03LvIdx(passiveSk, 6)]
			return part03ScaleDR(dmg, dr)
		},
		AllyPreAttackReaction: func(e *CombatEngine, _, attacker, holder *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || attacker == nil || holder == nil || holder.IsDead || attacker.Side == holder.Side || passiveSk == nil {
				return
			}
			if !e.executingCounter && !e.t35Draining {
				return
			}
			mhp := holder.EffectiveMaxHP()
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				hasShield := false
				for _, b := range ally.Buffs {
					if b != nil && isShieldBuffState(b.StateID) {
						hasShield = true
						break
					}
				}
				if !hasShield {
					amhp := ally.EffectiveMaxHP()
					ratio := 0.06
					if amhp > 0 && ally.HP*100 >= amhp*99 {
						ratio = 0.12
					}
					part03GrantAllyShield(e, holder, ally, 1, ratio, "part02:15010902:shield")
				}
				if heal := int32(float64(mhp) * 0.08); heal > 0 {
					skillFullHealFighterLocked(e, holder, ally, heal, res)
				}
				e.addProceedingLocked(ally, 0.05)
			}
			state := e.part02RuntimeStateLocked()
			key := t35ActorRefForEngineLocked(e, holder)
			cnt := state.mod109TrigCount[key] + 1
			state.mod109TrigCount[key] = cnt
			if cnt == 1 || (cnt-1)%4 == 0 {
				var lowest *CombatFighter
				lowRatio := math.MaxFloat64
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
					if ally == nil || ally.IsDead {
						continue
					}
					amhp := ally.EffectiveMaxHP()
					r := 1.0
					if amhp > 0 {
						r = float64(ally.HP) / float64(amhp)
					}
					if lowest == nil || r < lowRatio {
						lowest = ally
						lowRatio = r
					}
				}
				if lowest != nil {
					e.ExecuteDispelLocked(lowest, 2, 1)
					healPct := []float64{0.12, 0.12, 0.144, 0.144, 0.18, 0.18}[part03LvIdx(passiveSk, 6)]
					if heal := int32(float64(mhp) * healPct); heal > 0 {
						skillFullHealFighterLocked(e, holder, lowest, heal, res)
					}
				}
			}
		},
	},
	15014403: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			team := e.teamForSideLocked(actor.Side)
			pos4 := team[4]
			if pos4 != nil && !pos4.IsDead && pos4 != actor {
				e.ExecuteDispelLocked(pos4, 2, 2)
			}
			recs := []*CombatFighter{actor}
			if pos4 != nil && !pos4.IsDead && pos4 != actor {
				recs = append(recs, pos4)
			}
			for _, rec := range recs {
				if rec == nil || rec.IsDead {
					continue
				}
				if spec := BuffSpecFromConfig(40102134, 2); spec != nil {
					spec.SourceSide = actor.Side
					spec.SourcePos = actor.Position
					spec.Label = "part02:15014403:def"
					e.applyBuffLocked(rec.Side, rec.Position, spec)
				}
				part03GrantAllyShield(e, actor, rec, 2, 0.15, "part02:15014403:shield")
			}
		},
	},
}

func part02DetonateBurnLocked(e *CombatEngine, actor, target *CombatFighter, dmgFactor float64, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side {
		return
	}
	if dmgFactor <= 0 {
		dmgFactor = 1.0
	}
	mgr := config.GetConfigManager()
	skillFullDetonateDOTLocked(e, actor, target, func(stateID int32) bool {
		if mgr == nil {
			return false
		}
		st, ok := mgr.GetBuffState(stateID)
		return ok && st != nil && st.Influence == 10003
	}, 0, dmgFactor, res)
}

func part02KarumiaS1Rule(hasS3Passive, requireGainForS3 bool, detonateMul float64) SkillFullModifierRule {
	rule := SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			delete(e.part02RuntimeStateLocked().karumiaDetonated, t35ActorRefForEngineLocked(e, actor))
		},
		// 保留 PostCastPreSnapshot 兼容直接单测调用；完整施放路径已在 Slot 6（早于 Slot 8 15014302 追击）
		// 经 part02KarumiaPreReactionDetonateLocked 消费并置位 karumiaDetonated，避免回溯引爆追击刚挂的烧伤。
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			ref := t35ActorRefForEngineLocked(e, actor)
			st := e.part02RuntimeStateLocked()
			if st.karumiaDetonated[ref] {
				delete(st.karumiaDetonated, ref)
				return
			}
			if part01CountGainBuffs(actor) <= 0 {
				return
			}
			for _, t := range targets {
				part02DetonateBurnLocked(e, actor, t, detonateMul, res)
			}
		},
	}
	if hasS3Passive {
		rule.HolderPostCastPreSnapshot = func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil {
				return
			}
			if castSk.OverviewID != 15014303 && castSk.OverviewID != 15014304 {
				return
			}
			ref := t35ActorRefForEngineLocked(e, actor)
			st := e.part02RuntimeStateLocked()
			if st.karumiaDetonated[ref] {
				delete(st.karumiaDetonated, ref)
				return
			}
			if requireGainForS3 && part01CountGainBuffs(actor) <= 0 {
				return
			}
			for _, t := range targets {
				part02DetonateBurnLocked(e, actor, t, detonateMul, res)
			}
		}
	}
	return rule
}

// part02KarumiaPreReactionDetonateLocked 在 Slot 6（S1 自身〈烧伤〉已挂完、Slot 8 15014302「灼心复燃」
// 追击尚未触发之前）执行地底恶龙烧伤引爆，并登记 karumiaDetonated 防止 Slot 9 二次/回溯引爆。
func (e *CombatEngine) part02KarumiaPreReactionDetonateLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive {
		return
	}
	detonateMul := 0.0
	requireGain := true
	matched := false
	switch sk.OverviewID {
	case 15014301, 15014311, 15014312:
		matched, detonateMul, requireGain = true, 1.0, true
	case 15014313, 15014314:
		matched, detonateMul, requireGain = true, 1.30, true
	case 15014303, 15014304:
		if !e.passivesDisabled {
			for _, slot := range skillFWLiveFighterSlots(actor) {
				hs := actor.Skills[slot]
				if hs == nil {
					continue
				}
				switch hs.OverviewID {
				case 15014312:
					matched, detonateMul, requireGain = true, 1.0, true
				case 15014313:
					matched, detonateMul, requireGain = true, 1.30, true
				case 15014314:
					matched, detonateMul, requireGain = true, 1.30, false
				}
			}
		}
	}
	if !matched {
		return
	}
	ref := t35ActorRefForEngineLocked(e, actor)
	e.part02RuntimeStateLocked().karumiaDetonated[ref] = true
	if requireGain && part01CountGainBuffs(actor) <= 0 {
		return
	}
	for _, t := range targets {
		part02DetonateBurnLocked(e, actor, t, detonateMul, res)
	}
}

func part02IsPierceAttack(e *CombatEngine, attacker, defender *CombatFighter, castSk *CombatSkill) bool {
	if defender != nil && defender.T114PiercedPending {
		return true
	}
	if attacker == nil || castSk == nil || castSk.IsPassive {
		return false
	}
	if castSk.SkillType == 2 || castSk.SkillType == 3 {
		return false
	}
	if SnapshotDamageIgnoreDefense(castSk, defender).Apply(1000) < 1000 {
		return true
	}
	if exclusiveWeaponPiercedDef(attacker, defender, 1000) < 1000 ||
		t61PiercedDef(attacker, castSk, 1000) < 1000 ||
		e.buffDefPierceLocked(attacker, 1000) < 1000 ||
		e.skillFullDefPierceLocked(attacker, defender, castSk, 1000) < 1000 ||
		superCatPreAttackDefPierce(attacker, defender, castSk.TargetAmount == -1 || castSk.TargetAmount > 1) > 0 {
		return true
	}
	if castSk.OverviewID == b03FeidiS3 {
		return true
	}
	if t126SkillBasePiercePct(castSk, 1000) > 0 {
		return true
	}
	if extra, ok := e.t126ConditionalExtraPiercePctLocked(attacker, castSk); ok && extra > 0 {
		return true
	}
	return false
}

func part02CountInfluence(f *CombatFighter, inf int32) int32 {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	cnt := int32(0)
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == inf {
			cnt++
		}
	}
	return cnt
}

func part02BasiliskS2Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: part02CorrosionAmp(0.15),
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for idx, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side {
					continue
				}
				turns := int32(1)
				if e.rollUniformIndexLocked(t, 2, SkillFWRollAxisTrigger, "part02:basilisk-s2:extend", "part02:basilisk-s2", uint16(idx)) == 1 {
					turns = 2
				}
				part02ExtendFiniteDebuffs(t, turns)
			}
		},
	}
}

func part02CorrosionAmp(perStack float64) func(*CombatEngine, *CombatFighter, *CombatFighter, *CombatSkill, bool) float64 {
	return func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
		cnt := part02CountInfluence(target, 10001)
		if cnt <= 0 {
			return 1.0
		}
		return 1.0 + perStack*float64(cnt)
	}
}

func part02BurnAmp(perStack float64) func(*CombatEngine, *CombatFighter, *CombatFighter, *CombatSkill, bool) float64 {
	return func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
		cnt := part02CountInfluence(target, 10003)
		if cnt <= 0 {
			return 1.0
		}
		return 1.0 + perStack*float64(cnt)
	}
}

func part02Below70Amp(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
	if target == nil || target.IsDead {
		return 1.0
	}
	maxHP := target.EffectiveMaxHP()
	if maxHP <= 0 || int64(target.HP)*100 >= int64(maxHP)*70 {
		return 1.0
	}
	extraPct := (int64(maxHP)*70 - int64(target.HP)*100) / int64(maxHP)
	bonus := 0.15
	if extraPct > 0 {
		add := 0.02 * float64(extraPct)
		if add > 0.60 {
			add = 0.60
		}
		bonus += add
	}
	return 1.0 + bonus
}

func part02MarkDirectKillCoreBroken(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
	if actor == nil {
		return
	}
	for _, t := range targets {
		if t != nil && t.IsDead && t.Side != actor.Side {
			t.T114CoreBroken = true
		}
	}
}

func part02GrantHighestMaxHPAllyTaunt(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
	if e == nil || actor == nil {
		return
	}
	var best *CombatFighter
	var bestMaxHP int32
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		mhp := ally.EffectiveMaxHP()
		if best == nil || mhp > bestMaxHP {
			best = ally
			bestMaxHP = mhp
		}
	}
	if best == nil {
		return
	}
	spec := BuffSpecFromConfig(40300002, 1)
	if spec == nil {
		return
	}
	spec.SourceSide = actor.Side
	spec.SourcePos = actor.Position
	spec.Label = "part02mod:150127:taunt"
	e.applyBuffLocked(best.Side, best.Position, spec)
}

func part02ExtendFiniteDebuffs(f *CombatFighter, turns int32) {
	if f == nil || turns <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		isDeb := isControlBuffState(b.StateID)
		if !isDeb && mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && (st.Type == 2 || st.Type == 4) {
				isDeb = true
			}
		}
		if isDeb {
			b.Duration += turns
		}
	}
}

func part02CanAssistLocked(f *CombatFighter) bool {
	if f == nil || f.IsDead || t225HasControl(f) {
		return false
	}
	return f.Skills[1] != nil && !f.Skills[1].IsPassive
}

func part02TriggerRandomAllyAssistLocked(e *CombatEngine, actor, target *CombatFighter, tag string) {
	if e == nil || actor == nil || target == nil || target.IsDead {
		return
	}
	var candidates []*CombatFighter
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
		if ally != actor && part02CanAssistLocked(ally) {
			candidates = append(candidates, ally)
		}
	}
	if len(candidates) == 0 {
		return
	}
	picked := candidates[e.rollUniformIndexLocked(target, int32(len(candidates)), SkillFWRollAxisTargetSelection, "part02:"+tag, "part02:"+tag, 0)]
	s1 := picked.Skills[1]
	e.t35RunExtraLocked(t35ExtraReq{
		actor:            picked.ID,
		actorRef:         t35ActorRefForEngineLocked(e, picked),
		actorRefRequired: true,
		slot:             1,
		targetPos:        target.Position,
		key:              t35EventKey(tag, picked.ID, target.ID),
		stageparam:       4,
		skill:            s1,
	})
}

func part02ChunNonAtkRule(withKnock bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil || isExtraAction {
				return
			}
			state := e.part02RuntimeStateLocked()
			key := t35ActorRefForEngineLocked(e, actor)
			state.nonAttackCount[key]++
			cnt := state.nonAttackCount[key]
			if cnt == 1 || (cnt-1)%3 == 0 {
				var best *CombatFighter
				var bestAtk int32
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
					if ally == nil || ally.IsDead {
						continue
					}
					atk := ally.EffectiveAtk()
					if best == nil || atk > bestAtk {
						best = ally
						bestAtk = atk
					}
				}
				if best != nil {
					e.addProceedingLocked(best, 0.10)
				}
			}
			if withKnock && cnt%3 == 0 {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					e.addProceedingLocked(foe, -0.10)
				}
			}
		},
	}
}
