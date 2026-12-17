package combat

import (
	"math"

	"server/config"
)

// HOLD-BOSS calibrated constants (all explicitly authorized by user on 2026-12-08).
const (
	// [CALIBRATED-USER-AUTH-20261208] HOLD-BOSS-01 (D2-08): WB Black Phoenix P2 15016678
	// Exact Black Phoenix BuffstateData IDs immediately following 15016678.lv1Passive (..50166841).
	holdBossStatePhoenixAtkUp     int32 = 50166842 // 攻击力上升 (50999001)
	holdBossStatePhoenixCritUp    int32 = 50166843 // 暴击率上升 (50999003)
	holdBossStatePhoenixCritDmgUp int32 = 50166844 // 暴击伤害上升 (50999004)
	holdBossPhoenixBuffDuration   int32 = 2        // [CALIBRATED-USER-AUTH-20261208] 2t duration
	holdBossPhoenixHitThreshold   int32 = 8000     // I18nData_Xls_1.lua:296 (<8000)

	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-01: unparameterized enemy shield carriers
	holdBossShieldState15003283 int32 = 40101143 // embedded Part01Verified 15003283 shield state
	holdBossShieldStateWB       int32 = 50001320 // embedded/BatchB 15016676 / 15904203 / 15904303 shield state

	// [CALIBRATED-USER-AUTH-20261208] Mode 1-4 calibrated ratios & caps
	holdBossNormalEnemyShieldPct float64 = 0.20    // 15003283: 20% caster MaxHP
	holdBossWBShieldMaxHPPct     float64 = 0.10    // WB shield: 10% Boss MaxHP
	holdBossWBShieldHighHPThresh int32   = 1000000 // MaxHP > 1e6 -> fallback to 150% ATK
	holdBossWBShieldAtkMul       float64 = 1.50    // WB shield high-HP fallback: 150% Boss ATK

	holdBossCentaurSpdBonusPerPt float64 = 0.0015 // +0.15% per SPD point
	holdBossCentaurSpdBonusCap   float64 = 0.75   // capped at +75%
	holdBossTwinWhiteLifesteal   float64 = 0.30   // 30% lifesteal to 1 other ally
	holdBossMissingHPPerPct      float64 = 0.50   // +0.5% per 1% missing HP (max +50%)
	holdBossIronCageStackMax     int32   = 10     // max 10 stacks
	holdBossIronCageStackPermil  int32   = 50     // +5% ATK & +5% SPD per stack

	holdBossPhoenixP1MaxHPPct     float64 = 0.05 // 15016677: 5% target MaxHP true bonus dmg
	holdBossSwallowP1AtkMul       float64 = 0.60 // 15016477: 0.6x ATK, 70% DEF pierce
	holdBossSwallowP1DefPierce    float64 = 0.70 // I18nData_Xls_1.lua:98
	holdBossOctopusP2AtkMul       float64 = 0.50 // 15017674: 0.5x ATK, 50% DEF pierce
	holdBossOctopusP2DefPierce    float64 = 0.50 // [CALIBRATED-USER-AUTH-20261208]
	holdBossWBBuffDebuffPerStack  float64 = 0.10 // +10%/stack
	holdBossWBBuffDebuffCap       float64 = 0.50 // max +50%
	holdBossTowerDebuffMaxStacks  int32   = 10   // +10%/stack up to 10 stacks
	holdBossDA2HitStackMax        int32   = 10   // +3% SPD/DEF per hit, max 10
	holdBossDA2HitStackPermil     int32   = 30   // +3% SPD/DEF
	holdBossDA2FieldTurnPeriod    int32   = 8    // I18nData_Xls_1.lua:27417: every 8 turns
	holdBossDA2AtkStackMax        int32   = 10   // +10% ATK per 8 turns, max 10
	holdBossDA2AtkStackPermil     int32   = 100  // +10% ATK
	holdBossDA4CastStackMax       int32   = 10   // +5% ATK/SPD per cast, max 10
	holdBossDA4CastStackPermil    int32   = 50   // +5% ATK/SPD
	holdBossLivingAllyAmpPerUnit  float64 = 0.15 // +15% per living ally (DA5 15901703, Spire 90F 15910408)
	holdBossDA6NoBuffAmp          float64 = 0.25 // +25% vs no-buff target (15901601)
	holdBossDA6AtkStackMax        int32   = 10   // +5% ATK post-attack, max 10 (15901603)
	holdBossDA6AtkStackPermil     int32   = 50   // +5% ATK
	holdBossDA7CritStackMax       int32   = 5    // +5%/crit stack, max 5 (+25%, 15900906)
	holdBossDA7CritStackAmp       float64 = 0.05 // +5% per crit stack (15900906)
	holdBossDA7CritDmgStackMax    int32   = 5    // +5% CritDmg post-action, max 5 (+25%, 15900907)
	holdBossDA7CritDmgStackPermil int32   = 50   // +5% CritDmg (permille, 15900907)
	holdBossDA8AtkStackMax        int32   = 10   // +5% ATK turn-end, max 10 (15902007/08)
	holdBossDA8AtkStackPermil     int32   = 50   // +5% ATK

	holdBossBlackFoxS1MissingPct float64 = 0.12 // 0.12% per 1% missing HP (15007581/84)
	holdBossBlackFoxS3MissingPct float64 = 0.30 // 0.30% per 1% missing HP (15007583/86)
	holdBossSingularityCritBonus float64 = 0.20 // +20% crit bonus dmg (15005081)
	holdBossSingularityHealPct   float64 = 0.15 // 15% ally MaxHP heal on <50% HP (15005084)
	holdBossWhiteFoxDebuffAmp    float64 = 0.10 // +10%/debuff dmg (15007683)
	holdBossWhiteFoxLifesteal    float64 = 0.10 // 10%/debuff lifesteal, capped 50% (15007683)
	holdBossWhiteFoxLifestealCap float64 = 0.50
	holdBossOniLifesteal         float64 = 0.20 // 20% lifesteal (15007481)
	holdBossOniLastHitRatio      float64 = 0.25 // +25% of last hit taken (15007484)
	holdBossOniLastHitAtkCap     float64 = 1.50 // capped at 1.5x ATK (15007484)
	holdBossPoppyShieldPct       float64 = 0.15 // 15% caster MaxHP shield 2t (15003485)
	holdBossPoppyTurnStartHeal   float64 = 0.30 // 30% last hit taken heal (15003485)
	holdBossPoppyEvery3AtkHeal   float64 = 0.15 // 15% caster MaxHP heal to other allies (15003486)
	holdBossPeacockAllyHealPct   float64 = 0.15 // 15% target missing HP ally heal (15005385)
	holdBossItenjinCritRateScale float64 = 0.50 // +50% of target CritRate as bonus dmg% (15005882)
	holdBossScorpionLifesteal    float64 = 0.30 // 30% lifesteal (15002181)
)

func holdBossPartitionFor(ovID int32) string {
	switch {
	case ovID > 0 && ovID <= 15007603:
		return "PART01"
	case ovID >= 15007604 && ovID <= 15014403:
		return "PART02"
	case ovID >= 15014404 && ovID <= 15019584:
		return "PART03"
	default:
		return "PART04"
	}
}

// composeHoldBossModifierRule chains ext onto an already-registered base rule
// without dropping any existing hook.
func composeHoldBossModifierRule(base, ext SkillFullModifierRule) SkillFullModifierRule {
	out := base
	if ext.PreCast != nil {
		prev, add := base.PreCast, ext.PreCast
		if prev == nil {
			out.PreCast = add
		} else {
			out.PreCast = func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
				prev(e, actor, sk, targets, res)
				add(e, actor, sk, targets, res)
			}
		}
	}
	if ext.CastDamageAmp != nil {
		prev, add := base.CastDamageAmp, ext.CastDamageAmp
		if prev == nil {
			out.CastDamageAmp = add
		} else {
			out.CastDamageAmp = func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, isGroup bool) float64 {
				m1 := prev(e, actor, target, sk, isGroup)
				m2 := add(e, actor, target, sk, isGroup)
				if m1 <= 0 {
					m1 = 1.0
				}
				if m2 <= 0 {
					m2 = 1.0
				}
				return m1 * m2
			}
		}
	}
	if ext.HolderDamageAmp != nil {
		prev, add := base.HolderDamageAmp, ext.HolderDamageAmp
		if prev == nil {
			out.HolderDamageAmp = add
		} else {
			out.HolderDamageAmp = func(e *CombatEngine, holder, target *CombatFighter, castSk, passiveSk *CombatSkill, isGroup bool) float64 {
				m1 := prev(e, holder, target, castSk, passiveSk, isGroup)
				m2 := add(e, holder, target, castSk, passiveSk, isGroup)
				if m1 <= 0 {
					m1 = 1.0
				}
				if m2 <= 0 {
					m2 = 1.0
				}
				return m1 * m2
			}
		}
	}
	if ext.CritDamageDelta != nil {
		prev, add := base.CritDamageDelta, ext.CritDamageDelta
		if prev == nil {
			out.CritDamageDelta = add
		} else {
			out.CritDamageDelta = func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill) int32 {
				return prev(e, actor, target, sk) + add(e, actor, target, sk)
			}
		}
	}
	if ext.HitRateDelta != nil {
		prev, add := base.HitRateDelta, ext.HitRateDelta
		if prev == nil {
			out.HitRateDelta = add
		} else {
			out.HitRateDelta = func(e *CombatEngine, actor, target *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
				return prev(e, actor, target, castSk, ownerSk) + add(e, actor, target, castSk, ownerSk)
			}
		}
	}
	if ext.EvasionDelta != nil {
		prev, add := base.EvasionDelta, ext.EvasionDelta
		if prev == nil {
			out.EvasionDelta = add
		} else {
			out.EvasionDelta = func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill) int32 {
				return prev(e, defender, attacker, castSk, passiveSk) + add(e, defender, attacker, castSk, passiveSk)
			}
		}
	}
	if ext.IncomingDR != nil {
		prev, add := base.IncomingDR, ext.IncomingDR
		if prev == nil {
			out.IncomingDR = add
		} else {
			out.IncomingDR = func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
				d := prev(e, defender, attacker, castSk, passiveSk, dmg, isGroup, ignoreDR)
				return add(e, defender, attacker, castSk, passiveSk, d, isGroup, ignoreDR)
			}
		}
	}
	if ext.OnAttackedHit != nil {
		prev, add := base.OnAttackedHit, ext.OnAttackedHit
		if prev == nil {
			out.OnAttackedHit = add
		} else {
			out.OnAttackedHit = func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dealtDmg int32, wasCrit, isGroup, landed bool, res *SkillExecutionResult) {
				prev(e, defender, attacker, castSk, passiveSk, dealtDmg, wasCrit, isGroup, landed, res)
				add(e, defender, attacker, castSk, passiveSk, dealtDmg, wasCrit, isGroup, landed, res)
			}
		}
	}
	if ext.PostHit != nil {
		prev, add := base.PostHit, ext.PostHit
		if prev == nil {
			out.PostHit = add
		} else {
			out.PostHit = func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, wasCrit bool, res *SkillExecutionResult) {
				prev(e, actor, target, sk, dealtDmg, wasCrit, res)
				add(e, actor, target, sk, dealtDmg, wasCrit, res)
			}
		}
	}
	if ext.PostCastPreSnapshot != nil {
		prev, add := base.PostCastPreSnapshot, ext.PostCastPreSnapshot
		if prev == nil {
			out.PostCastPreSnapshot = add
		} else {
			out.PostCastPreSnapshot = func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult) {
				prev(e, actor, sk, targets, directKills, isExtraAction, res)
				add(e, actor, sk, targets, directKills, isExtraAction, res)
			}
		}
	}
	if ext.HolderPostCastPreSnapshot != nil {
		prev, add := base.HolderPostCastPreSnapshot, ext.HolderPostCastPreSnapshot
		if prev == nil {
			out.HolderPostCastPreSnapshot = add
		} else {
			out.HolderPostCastPreSnapshot = func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult) {
				prev(e, actor, castSk, passiveSk, targets, directKills, isExtraAction, res)
				add(e, actor, castSk, passiveSk, targets, directKills, isExtraAction, res)
			}
		}
	}
	if ext.PostCastAfterReset != nil {
		prev, add := base.PostCastAfterReset, ext.PostCastAfterReset
		if prev == nil {
			out.PostCastAfterReset = add
		} else {
			out.PostCastAfterReset = func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult) {
				prev(e, actor, sk, targets, directKills, isExtraAction, res)
				add(e, actor, sk, targets, directKills, isExtraAction, res)
			}
		}
	}
	if ext.PassiveDerived != nil {
		prev, add := base.PassiveDerived, ext.PassiveDerived
		if prev == nil {
			out.PassiveDerived = add
		} else {
			out.PassiveDerived = func(e *CombatEngine, holder *CombatFighter, passiveSk *CombatSkill) []AttrModifier {
				m1 := prev(e, holder, passiveSk)
				m2 := add(e, holder, passiveSk)
				if len(m1) == 0 {
					return m2
				}
				if len(m2) == 0 {
					return m1
				}
				merged := make([]AttrModifier, 0, len(m1)+len(m2))
				merged = append(merged, m1...)
				merged = append(merged, m2...)
				return merged
			}
		}
	}
	return out
}

func registerOrComposeHoldBossRule(ovID int32, patch SkillFullModifierRule) {
	if existing, ok := registeredSkillFullModifiers[ovID]; ok {
		registeredSkillFullModifiers[ovID] = composeHoldBossModifierRule(existing, patch)
		return
	}
	RegisterSkillFullModifierPartition(holdBossPartitionFor(ovID), map[int32]SkillFullModifierRule{
		ovID: patch,
	})
}

// installHoldBossCalibRules is invoked from wave2_np_a_20261123.go:init()
// (strictly after phase3b_* and skills_full_mod_part01..04 have registered their rules)
// so every overlapping ID composes cleanly without duplicating any partition entry.
func installHoldBossCalibRules() {
	// =========================================================================
	// 1. HOLD-BOSS-01 (D2-08): WB Black Phoenix P2 15016678
	// I18nData_Xls_1.lua:296: 受击伤害 < 8000 时 5 选 1：
	//   AtkUp(50166842 2t) / CritRateUp(50166843 2t) / CritDmgUp(50166844 2t) /
	//   +20% ATB / cleanse 2 debuffs.
	// =========================================================================
	registerOrComposeHoldBossRule(15016678, SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, dealtDmg int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side {
				return
			}
			if dealtDmg <= 0 || dealtDmg >= holdBossPhoenixHitThreshold {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(defender)
			ord := st.s15016678RollSeq[ref]
			st.s15016678RollSeq[ref] = ord + 1
			pick := e.rollUniformIndexLocked(defender, 5, SkillFWRollAxisTrigger, "holdboss:15016678:pick", "holdboss:15016678", ord)
			switch pick {
			case 0:
				// [CALIBRATED-USER-AUTH-20261208] 2t duration
				part04ApplyBuffDirect(e, defender, defender, holdBossStatePhoenixAtkUp, holdBossPhoenixBuffDuration, "holdboss:15016678:atkup")
			case 1:
				// [CALIBRATED-USER-AUTH-20261208] 2t duration
				part04ApplyBuffDirect(e, defender, defender, holdBossStatePhoenixCritUp, holdBossPhoenixBuffDuration, "holdboss:15016678:critup")
			case 2:
				// [CALIBRATED-USER-AUTH-20261208] 2t duration
				part04ApplyBuffDirect(e, defender, defender, holdBossStatePhoenixCritDmgUp, holdBossPhoenixBuffDuration, "holdboss:15016678:critdmgup")
			case 3:
				e.addProceedingLocked(defender, 0.20)
			case 4:
				e.ExecuteDispelLocked(defender, 2, 2)
			}
		},
	})

	// =========================================================================
	// 2. HOLD-ENG-01 (B2-9a): 4 unparameterized enemy shield carriers
	//   - 15003283: 20% caster MaxHP (3t, StateID 40101143)
	//   - 15016676: 10% Boss MaxHP (or 150% ATK if MaxHP > 1e6) (3t, StateID 50001320, gated on enemy dmg > 0)
	//   - 15904203: 10% Boss MaxHP (or 150% ATK if MaxHP > 1e6) (2t, StateID 50001320)
	//   - 15904303: 10% Boss MaxHP (or 150% ATK if MaxHP > 1e6) (2t, StateID 50001320)
	// =========================================================================
	registerOrComposeHoldBossRule(15003283, SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 20% caster MaxHP
			shield := int32(math.Round(float64(actor.EffectiveMaxHP()) * holdBossNormalEnemyShieldPct))
			if shield <= 0 {
				return
			}
			spec := ShieldBuffSpec(holdBossShieldState15003283, 3, shield, "holdboss:15003283:shield")
			spec.SourceSide = actor.Side
			spec.SourcePos = actor.Position
			e.applyActionSelfBuffLocked(actor.Side, actor.Position, spec)
		},
	})
	registerOrComposeHoldBossRule(15016676, SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			if !holdBossResHasEnemyDamage(actor, res) {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 10% Boss MaxHP (or 150% ATK if MaxHP > 1e6)
			shield := holdBossWBShieldAmt(actor)
			if shield <= 0 {
				return
			}
			spec := ShieldBuffSpec(holdBossShieldStateWB, 3, shield, "holdboss:15016676:shield")
			spec.SourceSide = actor.Side
			spec.SourcePos = actor.Position
			e.applyActionSelfBuffLocked(actor.Side, actor.Position, spec)
		},
	})
	for _, wbOctoShieldID := range []int32{15904203, 15904303} {
		ovID := wbOctoShieldID
		registerOrComposeHoldBossRule(ovID, SkillFullModifierRule{
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				// [CALIBRATED-USER-AUTH-20261208] 10% Boss MaxHP (or 150% ATK if MaxHP > 1e6)
				shield := holdBossWBShieldAmt(actor)
				if shield <= 0 {
					return
				}
				spec := ShieldBuffSpec(holdBossShieldStateWB, 2, shield, "holdboss:"+itoa32(ovID)+":shield")
				spec.SourceSide = actor.Side
				spec.SourcePos = actor.Position
				e.applyActionSelfBuffLocked(actor.Side, actor.Position, spec)
			},
			// Snapshot shield presence BEFORE absorbShieldLocked so a shield-breaking hit
			// still satisfies "目标攻击时，若自身处于防护罩状态" / "自身处于防护罩状态时，受到攻击".
			IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _, _ bool) int32 {
				if e != nil && defender != nil {
					ref := e.bossAuditActorRefLocked(defender)
					if part04HasShield(defender) {
						e.bossAuditStateLocked().s15904203PreShield[ref] = true
					} else {
						delete(e.bossAuditStateLocked().s15904203PreShield, ref)
					}
				}
				return dmg
			},
			OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, _ int32, _, _, _ bool, _ *SkillExecutionResult) {
				if e == nil || defender == nil {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(defender)
				hadPreShield := st.s15904203PreShield[ref]
				delete(st.s15904203PreShield, ref)
				// If shield is still intact, the base part04 rule already fired — yield to avoid double-fire.
				if !hadPreShield || part04HasShield(defender) || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side {
					return
				}
				if ovID == 15904203 {
					part04ApplyDebuffWithResist(e, defender, attacker, 50000331, 2, 100, false, "part04:15904203:shock")
					return
				}
				if e.executingCounter {
					return
				}
				rk := part04RoundKey(e, defender)
				p04 := e.part04RuntimeStateLocked()
				if p04.s2016CounterRound[rk] {
					return
				}
				p04.s2016CounterRound[rk] = true
				if s1 := defender.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, defender, 1, s1, attacker.Position, 3, true, false, "part04:15904303:counter")
				}
			},
		})
	}

	// =========================================================================
	// 3. Mode 1 (#1-#5): Target Annihilation Bosses
	// =========================================================================
	// #1 Centaur 15980342/44/45 (passives) & 15980325..27 (active S2 fallback when passive absent)
	for _, id := range []int32{15980342, 15980344, 15980345} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			HolderDamageAmp: func(e *CombatEngine, holder, _ *CombatFighter, castSk, _ *CombatSkill, _ bool) float64 {
				if e != nil && e.passivesDisabled {
					return 1.0
				}
				if !holdBossIsSelfAttacking(e, holder, castSk) {
					return 1.0
				}
				return holdBossCentaurSpeedAmp(holder)
			},
		})
	}
	for _, id := range []int32{15980325, 15980326, 15980327} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
				if actor == nil {
					return 1.0
				}
				// Yield when passive 15980342/44/45 already scales all attacks so zero double-scaling occurs.
				if skillFullFighterHoldsSkillLocked(actor, 15980342, 15980344, 15980345) != nil {
					return 1.0
				}
				return holdBossCentaurSpeedAmp(actor)
			},
		})
	}

	// #2 Twin White 15981822/24: S2 30% lifesteal to 1 other living ally (fallback self if solo)
	for _, id := range []int32{15981822, 15981824} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
				if e == nil || actor == nil {
					return
				}
				delete(e.bossAuditStateLocked().s15981822CastDmg, e.bossAuditActorRefLocked(actor))
			},
			PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, _ bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || target == nil || target.Side == actor.Side || dealtDmg <= 0 {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(actor)
				st.s15981822CastDmg[ref] += dealtDmg
			},
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(actor)
				totalDmg := st.s15981822CastDmg[ref]
				delete(st.s15981822CastDmg, ref)
				if totalDmg <= 0 {
					return
				}
				// [CALIBRATED-USER-AUTH-20261208] 30% lifesteal to 1 other living ally (I18nData_Xls_1.lua:27507)
				healAmt := int32(math.Round(float64(totalDmg) * holdBossTwinWhiteLifesteal))
				if healAmt <= 0 {
					return
				}
				var others []*CombatFighter
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally != nil && ally != actor && !ally.IsDead {
						others = append(others, ally)
					}
				}
				recipient := actor
				if picked := wave2NpALowestHPRatioAllies(others, 1); len(picked) > 0 {
					recipient = picked[0]
				}
				e.applyFighterHealLocked(actor, recipient, sk, healAmt, "holdboss:twinwhite:lifesteal")
			},
		})
	}

	// #3 Twin Black 15981853..55: S2 +0.5%/1% actor missing HP
	for _, id := range []int32{15981853, 15981854, 15981855} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
				// [CALIBRATED-USER-AUTH-20261208] +0.5% per 1% actor missing HP
				return 1.0 + holdBossMissingHPPerPct*holdBossMissingHPFrac(actor)
			},
		})
	}

	// #4 Iron Cage 15980441..43: 「兴奋」stacking +5% ATK & +5% SPD per hit, max 10 stacks, cleared on own turn end
	for _, id := range []int32{15980441, 15980442, 15980443} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
				if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(defender)
				if st.s15980441Stacks[ref] < holdBossIronCageStackMax {
					st.s15980441Stacks[ref]++
					e.skillFullRefreshFighterDerivedLocked(defender)
				}
			},
			PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
				if e == nil || e.passivesDisabled || holder == nil {
					return nil
				}
				stacks := e.bossAuditStateLocked().s15980441Stacks[e.bossAuditActorRefLocked(holder)]
				if stacks <= 0 {
					return nil
				}
				// [CALIBRATED-USER-AUTH-20261208] +5% ATK & +5% SPD per stack (max 10)
				return []AttrModifier{
					{Enum: config.BuffAttrAtkVary, Value: stacks * holdBossIronCageStackPermil},
					{Enum: config.BuffAttrSpdVary, Value: stacks * holdBossIronCageStackPermil},
				}
			},
		})
	}

	// #5 Iron Cage Minion 15101409: cleanse 1 ally debuff per I18nData_Xls_1.lua:5235
	registerOrComposeHoldBossRule(15101409, SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			e.bossAuditStateLocked().s15101409PreEffLen[e.bossAuditActorRefLocked(actor)] = len(e.stagePostEffects)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(actor)
			preLen := st.s15101409PreEffLen[ref]
			delete(st.s15101409PreEffLen, ref)
			// If active dispel/t199 already executed a cleanse during this cast, avoid double-cleansing.
			if phase3bS02HasPostEffectFor(e, preLen, "", 0, BuffEffectCleanseDebuff) {
				return
			}
			var recipient *CombatFighter
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side == actor.Side {
					recipient = t
					break
				}
			}
			if recipient == nil {
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally != nil && !ally.IsDead && skillFullFighterHoldsSkillLocked(ally, 15980441, 15980442, 15980443) != nil {
						recipient = ally
						break
					}
				}
			}
			if recipient == nil {
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally != nil && ally != actor && !ally.IsDead {
						recipient = ally
						break
					}
				}
			}
			if recipient != nil {
				// [CALIBRATED-USER-AUTH-20261208] cleanse 1 ally debuff
				e.ExecuteDispelLocked(recipient, 2, 1)
			}
		},
	})

	// =========================================================================
	// 4. Mode 2 (#6, #8-#10): World Bosses
	// =========================================================================
	// #6 Black Phoenix P1 15016677: post-attack 5% target MaxHP DEF-ignoring bonus dmg
	registerOrComposeHoldBossRule(15016677, SkillFullModifierRule{
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || holdBossTargetDodged(res, t) {
					continue
				}
				if phase3bImmuneToMaxHPDmgLocked(e, t) {
					continue
				}
				// [CALIBRATED-USER-AUTH-20261208] 5% target MaxHP bonus dmg (ignores DEF per I18nData_Xls_1.lua:293)
				dmg := int32(math.Round(float64(t.EffectiveMaxHP()) * holdBossPhoenixP1MaxHPPct))
				if dmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, t, dmg, res)
				}
			}
		},
	})

	// #8 Yellow Swallow P1 15016477: post-attack (when buffed) 70% DEF-pierce 0.6x ATK bonus dmg
	registerOrComposeHoldBossRule(15016477, SkillFullModifierRule{
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			if part01CountGainBuffs(actor) <= 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 0.6x ATK with 70% DEF pierce (I18nData_Xls_1.lua:98)
			raw := float64(actor.EffectiveAtk()) * holdBossSwallowP1AtkMul
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || holdBossTargetDodged(res, t) {
					continue
				}
				dmg := skillFullMitigatedRawDamage(raw, t.EffectiveDef(), holdBossSwallowP1DefPierce)
				if dmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, t, dmg, res)
				}
			}
		},
	})

	// #9 Purple Octopus P2 15017674: post-attack DEF-pierce 0.5x ATK bonus dmg
	registerOrComposeHoldBossRule(15017674, SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 0.5x ATK with 50% DEF pierce (I18nData_Xls_1.lua:835)
			raw := float64(actor.EffectiveAtk()) * holdBossOctopusP2AtkMul
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || holdBossTargetDodged(res, t) {
					continue
				}
				dmg := skillFullMitigatedRawDamage(raw, t.EffectiveDef(), holdBossOctopusP2DefPierce)
				if dmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, t, dmg, res)
				}
			}
		},
	})

	// #10 WB buff/debuff (+10%/stack, max +50%) & missing-HP (+0.5%/1% missing HP) scaling
	// Swallow 15016461..66, 15016471..76, 15016481..86 + White Phoenix 15016694: self gain buff scaling
	for _, id := range []int32{
		15016461, 15016462, 15016463, 15016464, 15016465, 15016466,
		15016471, 15016472, 15016473, 15016474, 15016475, 15016476,
		15016481, 15016482, 15016483, 15016484, 15016485, 15016486,
		15016694,
	} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
				if actor == nil {
					return 1.0
				}
				// [CALIBRATED-USER-AUTH-20261208] +10%/self buff, max +50%
				bonus := math.Min(holdBossWBBuffDebuffCap, float64(part01CountGainBuffs(actor))*holdBossWBBuffDebuffPerStack)
				return 1.0 + bonus
			},
		})
	}
	// Purple Octopus 15017671 & Blue Octopus 15904301: target debuff count scaling
	for _, id := range []int32{15017671, 15904301} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
				if target == nil {
					return 1.0
				}
				// [CALIBRATED-USER-AUTH-20261208] +10%/target debuff, max +50%
				bonus := math.Min(holdBossWBBuffDebuffCap, float64(bossAuditCountDebuffs(target))*holdBossWBBuffDebuffPerStack)
				return 1.0 + bonus
			},
		})
	}
	// Black Phoenix 15016673: actor missing-HP scaling
	registerOrComposeHoldBossRule(15016673, SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			// [CALIBRATED-USER-AUTH-20261208] +0.5% per 1% actor missing HP
			return 1.0 + holdBossMissingHPPerPct*holdBossMissingHPFrac(actor)
		},
	})

	// =========================================================================
	// 5. Mode 3 (#12-#20): Dark Zone 1-8 & Spire 85F/90F
	// =========================================================================
	// #12 DA1 15900704/06: +10%/target debuff
	for _, id := range []int32{15900704, 15900706} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
				if target == nil {
					return 1.0
				}
				cnt := bossAuditCountDebuffs(target)
				if cnt > holdBossTowerDebuffMaxStacks {
					cnt = holdBossTowerDebuffMaxStacks
				}
				// [CALIBRATED-USER-AUTH-20261208] +10%/target debuff
				return 1.0 + float64(cnt)*0.10
			},
		})
	}

	// #13 DA2 15901010: hit +3% SPD/DEF (max 10, reset on own turn end) + every 8 field turns +10% ATK (max 10)
	registerOrComposeHoldBossRule(15901010, SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(defender)
			if st.s15901010HitStacks[ref] < holdBossDA2HitStackMax {
				st.s15901010HitStacks[ref]++
				e.skillFullRefreshFighterDerivedLocked(defender)
			}
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil {
				return nil
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(holder)
			hitStacks := st.s15901010HitStacks[ref]
			atkStacks := st.s15901010AtkStacks[ref]
			if hitStacks <= 0 && atkStacks <= 0 {
				return nil
			}
			var mods []AttrModifier
			if hitStacks > 0 {
				// [CALIBRATED-USER-AUTH-20261208] +3% SPD & +3% DEF per hit (max 10)
				mods = append(mods,
					AttrModifier{Enum: config.BuffAttrSpdVary, Value: hitStacks * holdBossDA2HitStackPermil},
					AttrModifier{Enum: config.BuffAttrDefVary, Value: hitStacks * holdBossDA2HitStackPermil},
				)
			}
			if atkStacks > 0 {
				// [CALIBRATED-USER-AUTH-20261208] +10% ATK every 8 field turns (max 10)
				mods = append(mods, AttrModifier{Enum: config.BuffAttrAtkVary, Value: atkStacks * holdBossDA2AtkStackPermil})
			}
			return mods
		},
	})

	// #14 DA4 15901105: own-turn cast +5% ATK/SPD (max 10)
	registerOrComposeHoldBossRule(15901105, SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(actor)
			if st.s15901105Stacks[ref] < holdBossDA4CastStackMax {
				st.s15901105Stacks[ref]++
				e.skillFullRefreshFighterDerivedLocked(actor)
			}
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || holder == nil {
				return nil
			}
			stacks := e.bossAuditStateLocked().s15901105Stacks[e.bossAuditActorRefLocked(holder)]
			if stacks <= 0 {
				return nil
			}
			// [CALIBRATED-USER-AUTH-20261208] +5% ATK & +5% SPD per cast (max 10)
			return []AttrModifier{
				{Enum: config.BuffAttrAtkVary, Value: stacks * holdBossDA4CastStackPermil},
				{Enum: config.BuffAttrSpdVary, Value: stacks * holdBossDA4CastStackPermil},
			}
		},
	})

	// #15 DA5 15901703 & #19 Spire 90F 15910408: +15%/living ally on caster's side.
	// Applied directly via holdBossExtraDamageAmpLocked (called from skillFullDamageAmpLocked)
	// so 15901703 (T42 revive) and 15910408 (Batch-A SkillAll) stay excluded from Part04 modifier registration.

	// #16 DA6 15901601 (+25% vs no-buff) & 15901603 (+10%/self buff + post-attack +5% ATK max 10)
	registerOrComposeHoldBossRule(15901601, SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && part01CountGainBuffs(target) == 0 {
				// [CALIBRATED-USER-AUTH-20261208] +25% vs target without gain buffs
				return 1.0 + holdBossDA6NoBuffAmp
			}
			return 1.0
		},
	})
	registerOrComposeHoldBossRule(15901603, SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if actor == nil {
				return 1.0
			}
			cnt := int32(part01CountGainBuffs(actor))
			if cnt > holdBossTowerDebuffMaxStacks {
				cnt = holdBossTowerDebuffMaxStacks
			}
			// [CALIBRATED-USER-AUTH-20261208] +10%/self gain buff
			return 1.0 + float64(cnt)*0.10
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(actor)
			if st.s15901603AtkStacks[ref] < holdBossDA6AtkStackMax {
				st.s15901603AtkStacks[ref]++
				e.skillFullRefreshFighterDerivedLocked(actor)
			}
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || holder == nil {
				return nil
			}
			stacks := e.bossAuditStateLocked().s15901603AtkStacks[e.bossAuditActorRefLocked(holder)]
			if stacks <= 0 {
				return nil
			}
			// [CALIBRATED-USER-AUTH-20261208] +5% ATK per attack (max 10)
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: stacks * holdBossDA6AtkStackPermil}}
		},
	})

	// #17 DA7 15900906 (+5%/crit stack max 5, reset on cast) & 15900907 (post-action +5% CritDmg max 5)
	registerOrComposeHoldBossRule(15900906, SkillFullModifierRule{
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e == nil || actor == nil {
				return 1.0
			}
			stacks := e.bossAuditStateLocked().s15900906CritStacks[e.bossAuditActorRefLocked(actor)]
			if stacks <= 0 {
				return 1.0
			}
			// [CALIBRATED-USER-AUTH-20261208] +5%/crit stack (max 5 -> +25%)
			return 1.0 + float64(stacks)*holdBossDA7CritStackAmp
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(actor)
			if castSk.OverviewID == 15900906 {
				delete(st.s15900906CritStacks, ref)
				return
			}
			if holdBossResHasEnemyCrit(actor, res) && st.s15900906CritStacks[ref] < holdBossDA7CritStackMax {
				st.s15900906CritStacks[ref]++
			}
		},
	})
	registerOrComposeHoldBossRule(15900907, SkillFullModifierRule{
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || isExtraAction || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(actor)
			if st.s15900907CritDmgStacks[ref] < holdBossDA7CritDmgStackMax {
				st.s15900907CritDmgStacks[ref]++
				e.skillFullRefreshFighterDerivedLocked(actor)
			}
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil {
				return nil
			}
			stacks := e.bossAuditStateLocked().s15900907CritDmgStacks[e.bossAuditActorRefLocked(holder)]
			if stacks <= 0 {
				return nil
			}
			// [CALIBRATED-USER-AUTH-20261208] +5% CritDmg post-action (max 5 -> +25%)
			return []AttrModifier{{Enum: config.BuffAttrCritMul, Value: stacks * holdBossDA7CritDmgStackPermil}}
		},
	})

	// #18 DA8 15902001/03 (+10%/target buff) & 15902007/08 (own turn-end +5% ATK max 10)
	for _, id := range []int32{15902001, 15902003} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
				if target == nil {
					return 1.0
				}
				cnt := int32(part01CountGainBuffs(target))
				if cnt > holdBossTowerDebuffMaxStacks {
					cnt = holdBossTowerDebuffMaxStacks
				}
				// [CALIBRATED-USER-AUTH-20261208] +10%/target gain buff
				return 1.0 + float64(cnt)*0.10
			},
		})
	}
	registerOrComposeHoldBossRule(15902007, SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil {
				return nil
			}
			stacks := e.bossAuditStateLocked().s15902007AtkStacks[e.bossAuditActorRefLocked(holder)]
			if stacks <= 0 {
				return nil
			}
			// [CALIBRATED-USER-AUTH-20261208] +5% ATK per own turn end (max 10)
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: stacks * holdBossDA8AtkStackPermil}}
		},
	})
	registerOrComposeHoldBossRule(15902008, SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil {
				return nil
			}
			// Yield if 15902007 is still preserved on the fighter post-morph so stacks never double-apply.
			if skillFullFighterHoldsSkillLocked(holder, 15902007) != nil {
				return nil
			}
			stacks := e.bossAuditStateLocked().s15902007AtkStacks[e.bossAuditActorRefLocked(holder)]
			if stacks <= 0 {
				return nil
			}
			// [CALIBRATED-USER-AUTH-20261208] +5% ATK per own turn end (max 10)
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: stacks * holdBossDA8AtkStackPermil}}
		},
	})

	// #20 Spire 85F 15010293: +0.5%/1% target missing HP
	registerOrComposeHoldBossRule(15010293, SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			// [CALIBRATED-USER-AUTH-20261208] +0.5% per 1% target missing HP
			return 1.0 + holdBossMissingHPPerPct*holdBossMissingHPFrac(target)
		},
	})

	// =========================================================================
	// 6. Mode 4 (#22-#29): Weekly / Alienated Waypoint Bosses
	//    (#21 15006692 in wave2_np_a_20261123.go, #25 15008384 in wave2_np_a_20261123.go,
	//     #27 15009384 in phase3b_nonplayer_s02_20261123.go)
	// =========================================================================
	// #22 G2-5 Black Fox 15007581/84 (0.12%) & 15007583/86 (0.30%) per 1% actor missing HP
	for _, id := range []int32{15007581, 15007584} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
				// [CALIBRATED-USER-AUTH-20261208] 0.12% per 1% actor missing HP (matching player Beidou)
				return 1.0 + holdBossBlackFoxS1MissingPct*holdBossMissingHPFrac(actor)
			},
		})
	}
	for _, id := range []int32{15007583, 15007586} {
		registerOrComposeHoldBossRule(id, SkillFullModifierRule{
			CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
				// [CALIBRATED-USER-AUTH-20261208] 0.30% per 1% actor missing HP (matching player Beidou)
				return 1.0 + holdBossBlackFoxS3MissingPct*holdBossMissingHPFrac(actor)
			},
		})
	}

	// #23 G2-4 Singularity 15005081 (+20% crit bonus dmg) & 15005084 (<50% HP once heal other allies 15% MaxHP)
	registerOrComposeHoldBossRule(15005081, SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, wasCrit bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || !wasCrit || dealtDmg <= 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] +20% crit bonus damage
			bonus := int32(math.Round(float64(dealtDmg) * holdBossSingularityCritBonus))
			if bonus < 1 {
				bonus = 1
			}
			skillFullDealBonusDamageLocked(e, actor, target, bonus, res)
		},
	})
	registerOrComposeHoldBossRule(15005084, SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, passiveSk *CombatSkill, dealtDmg int32, _, _, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || dealtDmg <= 0 {
				return
			}
			maxHP := defender.EffectiveMaxHP()
			if maxHP <= 0 {
				return
			}
			if int64(defender.HP)*2 > int64(maxHP) || int64(defender.HP+dealtDmg)*2 <= int64(maxHP) {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(defender)
			if st.s15005084HealOnce[ref] {
				return
			}
			st.s15005084HealOnce[ref] = true
			// [CALIBRATED-USER-AUTH-20261208] heal all other living allies 15% of their MaxHP
			for _, ally := range part04SortedLivingTeam(e, defender.Side) {
				if ally == nil || ally == defender || ally.IsDead {
					continue
				}
				if healAmt := int32(math.Round(float64(ally.EffectiveMaxHP()) * holdBossSingularityHealPct)); healAmt > 0 {
					e.applyFighterHealLocked(defender, ally, passiveSk, healAmt, "holdboss:15005084:ally_heal")
				}
			}
		},
	})

	// #24 G3-4 White Fox 15007683: +10%/debuff dmg & 10%/debuff lifesteal (capped 50%)
	registerOrComposeHoldBossRule(15007683, SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			var maxDeb int32
			for _, t := range targets {
				if t != nil && t.Side != actor.Side {
					if d := bossAuditCountDebuffs(t); d > maxDeb {
						maxDeb = d
					}
				}
			}
			e.bossAuditStateLocked().s15007683PreDebuffs[e.bossAuditActorRefLocked(actor)] = maxDeb
		},
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			deb := bossAuditCountDebuffs(target)
			if deb > holdBossTowerDebuffMaxStacks {
				deb = holdBossTowerDebuffMaxStacks
			}
			// [CALIBRATED-USER-AUTH-20261208] +10%/debuff dmg
			return 1.0 + float64(deb)*holdBossWhiteFoxDebuffAmp
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side || dealtDmg <= 0 {
				return
			}
			deb := bossAuditCountDebuffs(target)
			if deb == 0 && target.IsDead {
				deb = e.bossAuditStateLocked().s15007683PreDebuffs[e.bossAuditActorRefLocked(actor)]
			}
			if deb <= 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 10%/debuff lifesteal (capped 50%)
			pct := math.Min(holdBossWhiteFoxLifestealCap, float64(deb)*holdBossWhiteFoxLifesteal)
			if healAmt := int32(math.Round(float64(dealtDmg) * pct)); healAmt > 0 {
				e.applyFighterHealLocked(actor, actor, sk, healAmt, "holdboss:15007683:lifesteal")
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.bossAuditStateLocked().s15007683PreDebuffs, e.bossAuditActorRefLocked(actor))
			}
		},
	})

	// #26 G12-3 Onikanabou 15007481 (+0.5%/1% missing HP + 20% lifesteal) & 15007484 (+25% last hit taken capped 1.5x ATK)
	registerOrComposeHoldBossRule(15007481, SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			// [CALIBRATED-USER-AUTH-20261208] +0.5%/1% actor missing HP
			return 1.0 + holdBossMissingHPPerPct*holdBossMissingHPFrac(actor)
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side || dealtDmg <= 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 20% lifesteal
			if healAmt := int32(math.Round(float64(dealtDmg) * holdBossOniLifesteal)); healAmt > 0 {
				e.applyFighterHealLocked(actor, actor, sk, healAmt, "holdboss:15007481:lifesteal")
			}
		},
	})
	registerOrComposeHoldBossRule(15007484, SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, dealtDmg int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side || dealtDmg <= 0 {
				return
			}
			e.bossAuditStateLocked().s15007484LastHitDmg[e.bossAuditActorRefLocked(defender)] = dealtDmg
		},
		HolderDamageAmp: func(e *CombatEngine, holder, _ *CombatFighter, castSk, _ *CombatSkill, _ bool) float64 {
			if e == nil || e.passivesDisabled || !holdBossIsSelfAttacking(e, holder, castSk) {
				return 1.0
			}
			lastHit := e.bossAuditStateLocked().s15007484LastHitDmg[e.bossAuditActorRefLocked(holder)]
			atk := holder.EffectiveAtk()
			if lastHit <= 0 || atk <= 0 {
				return 1.0
			}
			// [CALIBRATED-USER-AUTH-20261208] +25% of last hit taken, capped at 1.5x ATK
			bonus := math.Min(float64(lastHit)*holdBossOniLastHitRatio, float64(atk)*holdBossOniLastHitAtkCap)
			return 1.0 + bonus/float64(atk)
		},
	})

	// #28 G14-2 Poppy Knight 15003485 (last hit recorder; shield & turn-start heal in lifecycle hooks) & 15003486 (every 3 attacks heal other allies 15% MaxHP)
	registerOrComposeHoldBossRule(15003485, SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, dealtDmg int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side || dealtDmg <= 0 {
				return
			}
			e.bossAuditStateLocked().s15003485LastHitDmg[e.bossAuditActorRefLocked(defender)] = dealtDmg
		},
	})
	registerOrComposeHoldBossRule(15003486, SkillFullModifierRule{
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			st := e.bossAuditStateLocked()
			ref := e.bossAuditActorRefLocked(actor)
			st.s15003486AtkCount[ref]++
			if st.s15003486AtkCount[ref]%3 != 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] every 3 attacks heal other living allies 15% caster MaxHP
			healAmt := int32(math.Round(float64(actor.EffectiveMaxHP()) * holdBossPoppyEvery3AtkHeal))
			if healAmt <= 0 {
				return
			}
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally == nil || ally == actor || ally.IsDead {
					continue
				}
				e.applyFighterHealLocked(actor, ally, passiveSk, healAmt, "holdboss:15003486:ally_heal")
			}
		},
	})

	// #29a G15-5 Peacock 15005385: heal other living allies 15% of target missing HP
	registerOrComposeHoldBossRule(15005385, SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			var totalMissing int64
			var cnt int64
			for _, t := range targets {
				if t == nil || t.Side == actor.Side {
					continue
				}
				mhp := int64(t.EffectiveMaxHP())
				if mhp <= 0 {
					mhp = int64(t.MaxHP)
				}
				miss := mhp - int64(t.HP)
				if miss < 0 {
					miss = 0
				}
				totalMissing += miss
				cnt++
			}
			if cnt == 0 || totalMissing <= 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 15% of target missing HP (averaged across AoE targets)
			avgMissing := float64(totalMissing) / float64(cnt)
			healAmt := int32(math.Round(avgMissing * holdBossPeacockAllyHealPct))
			if healAmt <= 0 {
				return
			}
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally == nil || ally == actor || ally.IsDead {
					continue
				}
				e.applyFighterHealLocked(actor, ally, sk, healAmt, "holdboss:15005385:ally_heal")
			}
		},
	})

	// #29b G14-4 Itenjin 15005882: +50% of target CritRate as bonus dmg%
	registerOrComposeHoldBossRule(15005882, SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			critFrac := float64(target.EffectiveCrit()) / 10000.0
			if critFrac <= 0 {
				return 1.0
			}
			// [CALIBRATED-USER-AUTH-20261208] +50% of target CritRate bonus dmg%
			return 1.0 + holdBossItenjinCritRateScale*critFrac
		},
	})

	// #29c G1-5 Black Scorpion 15002181: 30% lifesteal
	registerOrComposeHoldBossRule(15002181, SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side || dealtDmg <= 0 {
				return
			}
			// [CALIBRATED-USER-AUTH-20261208] 30% lifesteal
			if healAmt := int32(math.Round(float64(dealtDmg) * holdBossScorpionLifesteal)); healAmt > 0 {
				e.applyFighterHealLocked(actor, actor, sk, healAmt, "holdboss:15002181:lifesteal")
			}
		},
	})
}

// holdBossOnActorTurnStartLocked runs HOLD-BOSS turn-start triggers:
//   - Mode 4 #28: Poppy Knight 15003485 heals 30% of last hit taken on own turn start.
func (e *CombatEngine) holdBossOnActorTurnStartLocked(actor *CombatFighter) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead {
		return
	}
	if sk := skillFullFighterHoldsSkillLocked(actor, 15003485); sk != nil {
		st := e.bossAuditStateLocked()
		ref := e.bossAuditActorRefLocked(actor)
		if lastDmg := st.s15003485LastHitDmg[ref]; lastDmg > 0 {
			delete(st.s15003485LastHitDmg, ref)
			// [CALIBRATED-USER-AUTH-20261208] 30% of last hit taken heal
			if healAmt := int32(math.Round(float64(lastDmg) * holdBossPoppyTurnStartHeal)); healAmt > 0 {
				e.applyFighterHealLocked(actor, actor, sk, healAmt, "holdboss:15003485:turnstart_heal")
			}
		}
	}
}

// holdBossOnActorTurnEndLocked runs HOLD-BOSS turn-end lifecycle triggers:
//   - Mode 1 #4: Iron Cage 15980441..43 clears hit stacks on own turn end.
//   - Mode 3 #13: DA2 15901010 resets hit SPD/DEF stacks on own turn end; every 8 field turns grants +10% ATK stack (max 10).
//   - Mode 3 #18: DA8 15902007/08 grants +5% ATK stack (max 10) on own turn end.
//   - Mode 4 #28: Poppy Knight 15003485 grants/upgrades 15% caster MaxHP 2t shield on random living ally at own turn end.
func (e *CombatEngine) holdBossOnActorTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	st := e.bossAuditStateLocked()
	actorRef := e.bossAuditActorRefLocked(actor)

	// Always clear own temporary hit stacks at own turn end.
	if st.s15980441Stacks[actorRef] > 0 {
		delete(st.s15980441Stacks, actorRef)
		e.skillFullRefreshFighterDerivedLocked(actor)
	}
	if st.s15901010HitStacks[actorRef] > 0 {
		delete(st.s15901010HitStacks, actorRef)
		e.skillFullRefreshFighterDerivedLocked(actor)
	}

	if e.passivesDisabled {
		return
	}

	// DA8 15902007/08: own turn end -> +5% ATK stack (max 10).
	if !actor.IsDead && skillFullFighterHoldsSkillLocked(actor, 15902007, 15902008) != nil {
		if st.s15902007AtkStacks[actorRef] < holdBossDA8AtkStackMax {
			st.s15902007AtkStacks[actorRef]++
			e.skillFullRefreshFighterDerivedLocked(actor)
		}
	}

	// Poppy Knight 15003485: own turn end -> 15% caster MaxHP shield 2t to random living ally.
	if !actor.IsDead && skillFullFighterHoldsSkillLocked(actor, 15003485) != nil {
		// [CALIBRATED-USER-AUTH-20261208] 15% caster MaxHP shield 2t
		if shieldAmt := int32(math.Round(float64(actor.EffectiveMaxHP()) * holdBossPoppyShieldPct)); shieldAmt > 0 {
			allies := part04SortedLivingTeam(e, actor.Side)
			upgraded := false
			for _, ally := range allies {
				if ally == nil || ally.IsDead {
					continue
				}
				var zeroShieldState int32
				for _, b := range ally.Buffs {
					if b != nil && b.Duration > 0 && isShieldBuffState(b.StateID) && b.TickValue == 0 &&
						b.SourceSide == actor.Side && b.SourcePos == actor.Position && b.Application.Round == e.Round {
						zeroShieldState = b.StateID
						break
					}
				}
				if zeroShieldState > 0 {
					spec := ShieldBuffSpec(zeroShieldState, 2, shieldAmt, "holdboss:15003485:shield")
					spec.SourceSide = actor.Side
					spec.SourcePos = actor.Position
					e.applyBuffLocked(ally.Side, ally.Position, spec)
					upgraded = true
					break
				}
			}
			if !upgraded && len(allies) > 0 {
				pick := e.rollUniformIndexLocked(actor, int32(len(allies)), SkillFWRollAxisTargetSelection, "holdboss:15003485:ally", "holdboss:15003485", 0)
				target := allies[pick]
				spec := ShieldBuffSpec(holdBossShieldStateWB, 2, shieldAmt, "holdboss:15003485:shield")
				spec.SourceSide = actor.Side
				spec.SourcePos = actor.Position
				e.applyBuffLocked(target.Side, target.Position, spec)
			}
		}
	}

	// DA2 15901010: every 8 global field turn ends -> +10% ATK stack (max 10).
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, holder := range skillFullSortedFightersLocked(team) {
			if holder == nil || holder.IsDead || skillFullFighterHoldsSkillLocked(holder, 15901010) == nil {
				continue
			}
			href := e.bossAuditActorRefLocked(holder)
			st.s15901010FieldTurns[href]++
			if st.s15901010FieldTurns[href]%holdBossDA2FieldTurnPeriod == 0 && st.s15901010AtkStacks[href] < holdBossDA2AtkStackMax {
				st.s15901010AtkStacks[href]++
				e.skillFullRefreshFighterDerivedLocked(holder)
			}
		}
	}
}

// --- Pure Calculation & Query Helpers ---

func holdBossWBShieldAmt(actor *CombatFighter) int32 {
	if actor == nil {
		return 0
	}
	maxHP := actor.EffectiveMaxHP()
	if maxHP > holdBossWBShieldHighHPThresh {
		amt := int32(math.Round(float64(actor.EffectiveAtk()) * holdBossWBShieldAtkMul))
		if amt < 1 {
			return 1
		}
		return amt
	}
	amt := int32(math.Round(float64(maxHP) * holdBossWBShieldMaxHPPct))
	if amt < 1 {
		return 1
	}
	return amt
}

func holdBossCentaurSpeedAmp(actor *CombatFighter) float64 {
	if actor == nil {
		return 1.0
	}
	spdPts := float64(actor.EffectiveSpd()) / t61SpdUnit
	if spdPts <= 0 {
		return 1.0
	}
	// [CALIBRATED-USER-AUTH-20261208] +0.15% per SPD point, capped at +75%
	bonus := spdPts * holdBossCentaurSpdBonusPerPt
	if bonus > holdBossCentaurSpdBonusCap {
		bonus = holdBossCentaurSpdBonusCap
	}
	return 1.0 + bonus
}

func holdBossMissingHPFrac(f *CombatFighter) float64 {
	if f == nil {
		return 0
	}
	mhp := f.EffectiveMaxHP()
	if mhp <= 0 {
		mhp = f.MaxHP
	}
	if mhp <= 0 {
		return 0
	}
	miss := float64(mhp-f.HP) / float64(mhp)
	if miss < 0 {
		return 0
	}
	if miss > 1 {
		return 1
	}
	return miss
}

// holdBossExtraDamageAmpLocked applies calibrated CastDamageAmp for boss skills
// deliberately kept outside Part04 modifier registration (15901703 T42 revive,
// 15910408 Batch-A migrated SkillAll rule).
func (e *CombatEngine) holdBossExtraDamageAmpLocked(actor, _ *CombatFighter, sk *CombatSkill) float64 {
	if e == nil || actor == nil || sk == nil {
		return 1.0
	}
	switch sk.OverviewID {
	case 15901703, 15910408:
		living := len(part04SortedLivingTeam(e, actor.Side))
		if living <= 0 {
			return 1.0
		}
		// [CALIBRATED-USER-AUTH-20261208] +15%/living ally (DA5 15901703 & Spire 90F 15910408)
		return 1.0 + float64(living)*holdBossLivingAllyAmpPerUnit
	default:
		return 1.0
	}
}

func holdBossFighterOwnsSkillPtr(f *CombatFighter, sk *CombatSkill) bool {
	if f == nil || sk == nil {
		return false
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		if f.Skills[slot] == sk {
			return true
		}
	}
	return false
}

func holdBossIsSelfAttacking(e *CombatEngine, holder *CombatFighter, castSk *CombatSkill) bool {
	if holder == nil || castSk == nil || castSk.IsPassive {
		return false
	}
	// Check exact skill-pointer ownership first (matches wave2_player_boss_20261123.go:191)
	// so self counters/chases keep amp while minion/clone assists during holder's turn do not steal it.
	if holdBossFighterOwnsSkillPtr(holder, castSk) {
		return true
	}
	if e == nil {
		return part01FighterOwnsSkill(holder, castSk)
	}
	team := skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side))
	for _, ally := range team {
		if ally == nil || ally.IsDead || ally == holder {
			continue
		}
		if holdBossFighterOwnsSkillPtr(ally, castSk) {
			return false
		}
	}
	holderOwns := part01FighterOwnsSkill(holder, castSk)
	otherOwns := false
	for _, ally := range team {
		if ally == nil || ally.IsDead || ally == holder {
			continue
		}
		if part01FighterOwnsSkill(ally, castSk) {
			otherOwns = true
			break
		}
	}
	if holderOwns && !otherOwns {
		return true
	}
	if !holderOwns && otherOwns {
		return false
	}
	// Only fall back to e.CurrentActor when castSk isn't uniquely owned by any living unit on holder.Side.
	if e.CurrentActor != nil {
		return e.CurrentActor == holder
	}
	return holderOwns
}

func holdBossResHasEnemyDamage(actor *CombatFighter, res *SkillExecutionResult) bool {
	if actor == nil || res == nil {
		return false
	}
	for _, h := range res.TargetHits {
		if h.Side != actor.Side && h.DamageValue > 0 {
			return true
		}
	}
	return false
}

func holdBossResHasEnemyCrit(actor *CombatFighter, res *SkillExecutionResult) bool {
	if actor == nil || res == nil {
		return false
	}
	for _, h := range res.TargetHits {
		if h.Side != actor.Side && h.DmgType == 3 && h.DamageValue > 0 {
			return true
		}
	}
	return false
}

func holdBossTargetDodged(res *SkillExecutionResult, target *CombatFighter) bool {
	if target == nil || res == nil {
		return false
	}
	for _, h := range res.TargetHits {
		if h.Side == target.Side && h.PosIndex == target.Position && h.IsDodged() {
			return true
		}
	}
	return false
}
