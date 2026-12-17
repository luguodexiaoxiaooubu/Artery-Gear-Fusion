package combat

import (
	"math"
	"strings"

	"server/config"
)

// hold_engine_calib_20261208.go consolidates user-authorized HOLD-FOR-USER engine calibrations
// owned by hold-engine:
//   - HOLD-CFG-04 (CFG-P2-02): bsInfluence consumers for 5 (狂暴/极度狂暴), 6/106 (受治疗量 +/-),
//     5999 (防卫模式/机甲模式), 5011 (不受克制关系影响), 5012 (无视固定抵抗), 5098 (不可指定),
//     20004 (强制属性克制判定), 20103 (猫球 51300060 攻击后宕机/降防载体).
//   - HOLD-ENG-04: AdvanceWave hygiene preserving Wave-1 opening 1208 Immunity & SuperCatBall
//     shields/buffs without stripping or double-stacking on Wave 2+.
//   - HOLD-ENG-03 (server half): single-branch SkillsSeg weight normalization helpers.
//
// All user-authorized calibration values are tagged [CALIBRATED-USER-AUTH-20261208].

const (
	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04: bsInfluence semantic codes.
	buffInfluenceBerserk5         int32 = 5     // 狂暴 / 极度狂暴 (50166819/50166820/150100005/150100006)
	buffInfluenceHealRecvUp6      int32 = 6     // 受治疗量上升 (50119130..32/50130240/150980206)
	buffInfluenceHealRecvDown106  int32 = 106   // 受治疗量下降 (50119120..22)
	buffInfluenceIgnoreElem5011   int32 = 5011  // 不受克制关系影响 (50140211/50166911/50176931/150000011/150901505/250606408)
	buffInfluenceIgnoreFixRes5012 int32 = 5012  // 无视固定抵抗 (50501012 侵染武装)
	buffInfluenceNoDesignate5098  int32 = 5098  // 不可指定载体 (50070220/50217240/50221210, 非隐匿无AOE减伤)
	buffInfluenceGuardMode5999    int32 = 5999  // 防卫模式/机甲模式 (50999023 -> buffItemShow=50016310)
	buffInfluenceForceAdv20004    int32 = 20004 // 强制克制判定 (50039803)
	buffInfluenceCatBall60_20103  int32 = 20103 // 猫球 51300060 攻击后宕机/降防载体 (250606010..16)

	buffStateGuardMode5999 int32 = 50999023
	waveKeepLabelPrefix          = "\x00wavekeep:"
)

// holdEngineHealReceivedInfluenceDeltaLocked resolves generic bsInfluence 6/106 heal-received
// modifiers (permille) for live buffs that do NOT already carry an explicit BuffAttrHealReceived
// modifier in b.Mods (preventing any duplication with 15011902's skill-injected per-level mods
// or 50130240's parsed 50999106 mod).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineHealReceivedInfluenceDeltaLocked(target *CombatFighter) int32 {
	if target == nil || len(target.Buffs) == 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	var delta int32
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 || b.StateID <= 0 {
			continue
		}
		hasExplicit := false
		for _, m := range b.Mods {
			if m.Enum == config.BuffAttrHealReceived && m.Value != 0 {
				hasExplicit = true
				break
			}
		}
		if hasExplicit {
			continue
		}
		if pm, ok := mgr.CalibratedHealReceivedInfluencePermille(b.StateID); ok {
			delta += pm
		}
	}
	return delta
}

// holdEngineEnrageDamageAmpLocked provides damage amplification for bsInfluence==5 carriers
// (狂暴 50999900 -> 1.25x, 极度狂暴 50999950 -> 1.50x) consistently across all four rows
// (50166819/50166820/150100005/150100006) without altering attribute-only checks.
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineEnrageDamageAmpLocked(actor *CombatFighter) float64 {
	if actor == nil || actor.IsDead || len(actor.Buffs) == 0 {
		return 1.0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 1.0
	}
	amp := 1.0
	for _, b := range actor.Buffs {
		if b == nil || b.Duration < 0 || b.StateID <= 0 {
			continue
		}
		def, ok := mgr.GetBuffState(b.StateID)
		if !ok || def == nil || def.Influence != buffInfluenceBerserk5 {
			continue
		}
		switch def.ItemShow {
		case 50999950: // 极度狂暴 (50166820 / 150100006)
			if 1.50 > amp {
				amp = 1.50
			}
		default: // 狂暴 (50166819 / 150100005)
			if 1.25 > amp {
				amp = 1.25
			}
		}
	}
	return amp
}

// holdEngineHasInfluenceLocked checks whether a living fighter holds a non-expired buff
// whose BuffstateData.bsInfluence equals inf.
func holdEngineHasInfluenceLocked(f *CombatFighter, inf int32) bool {
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration < 0 || b.StateID <= 0 {
			continue
		}
		if def, ok := mgr.GetBuffState(b.StateID); ok && def != nil && def.Influence == inf {
			return true
		}
	}
	return false
}

// holdEngineHasInfluence5011IgnoreElement reports whether f carries a bsInfluence==5011
// ("不受克制关系影响") buff state (50140211/50166911/50176931/150000011/150901505/250606408).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineHasInfluence5011IgnoreElement(f *CombatFighter) bool {
	return holdEngineHasInfluenceLocked(f, buffInfluenceIgnoreElem5011)
}

// holdEngineHasInfluence5012IgnoreFixedResist reports whether f carries a bsInfluence==5012
// ("无视固定抵抗", 50501012 侵染武装) buff state.
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineHasInfluence5012IgnoreFixedResist(f *CombatFighter) bool {
	return holdEngineHasInfluenceLocked(f, buffInfluenceIgnoreFixRes5012)
}

// holdEngineHasInfluence5098NonDesignatable reports whether f carries a bsInfluence==5098
// non-designatable passive carrier (50070220/50217240/50221210); distinct from Stealth 5005
// (grants NO AoE -50% damage reduction).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineHasInfluence5098NonDesignatable(f *CombatFighter) bool {
	return holdEngineHasInfluenceLocked(f, buffInfluenceNoDesignate5098)
}

// holdEngineHasInfluence20004ForceAdvantage reports whether attacker carries a bsInfluence==20004
// carrier (50039803, 15003983 "本次攻击会以克制目标的属性进行判定").
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineHasInfluence20004ForceAdvantage(f *CombatFighter) bool {
	return holdEngineHasInfluenceLocked(f, buffInfluenceForceAdv20004)
}

// holdEngineHasGuardMode5999 reports whether f carries the visible 防卫模式/机甲模式 state
// (50999023, bsInfluence==5999, buffItemShow==50016310).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineHasGuardMode5999(f *CombatFighter) bool {
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration < 0 || b.StateID <= 0 {
			continue
		}
		if b.StateID == buffStateGuardMode5999 {
			return true
		}
		if mgr != nil {
			if def, ok := mgr.GetBuffState(b.StateID); ok && def != nil &&
				def.Influence == buffInfluenceGuardMode5999 && def.ItemShow == T67GuardStateID {
				return true
			}
		}
	}
	return false
}

// holdEngineGuard5999DamageMulLocked applies the -15% 防卫模式 team damage mitigation for
// bsInfluence==5999 (50999023 / buffItemShow=50016310) when t67GuardDamageMultiplier is not
// already active (avoiding double-stacking with 50016310/11/12).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func (e *CombatEngine) holdEngineGuard5999DamageMulLocked(target *CombatFighter, t67GuardMul float64) float64 {
	if e == nil || target == nil || t67GuardMul < 1.0 {
		return 1.0
	}
	team := e.teamForSideLocked(target.Side)
	for _, pos := range combatPositions() {
		if ally := team[pos]; ally != nil && !ally.IsDead && holdEngineHasGuardMode5999(ally) {
			return T67GuardDamageMultiplier
		}
	}
	return 1.0
}

// holdEngineCatBall60CarrierLevelLocked checks for direct bsInfluence==20103 passive carriers
// (250606010..250606016, SuperCatBall 51300060 lv1..7). Returns (level, true) ONLY when the
// actor does not already equip SuperCatBallID==51300060 (preventing double-triggers with
// supercat_passives_20261118.go:1288).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func holdEngineCatBall60CarrierLevelLocked(actor *CombatFighter) (int32, bool) {
	if actor == nil || actor.IsDead || len(actor.Buffs) == 0 || superCatCanonicalID(actor.SuperCatBallID) == 51300060 {
		return 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	bestLv := int32(0)
	for _, b := range actor.Buffs {
		if b == nil || b.Duration < 0 || b.StateID <= 0 {
			continue
		}
		def, ok := mgr.GetBuffState(b.StateID)
		if !ok || def == nil || def.Influence != buffInfluenceCatBall60_20103 {
			continue
		}
		lv := int32(1)
		if b.StateID >= 250606010 && b.StateID <= 250606016 {
			lv = b.StateID - 250606010 + 1
		}
		if lv > bestLv {
			bestLv = lv
		}
	}
	return bestLv, bestLv > 0
}

// holdEngineApplyCatBall20103PostHitLocked consumes direct bsInfluence==20103 carriers after an
// attacking hit, mirroring SuperCatBall 51300060 (15..30% Downtime 1t; if not Downtime, 30..60%
// DEF Down 1t) via engine replay-safe RNG.
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func (e *CombatEngine) holdEngineApplyCatBall20103PostHitLocked(actor, target *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead {
		return
	}
	lv, ok := holdEngineCatBall60CarrierLevelLocked(actor)
	if !ok {
		return
	}
	idx := superCatLvIdx(lv)
	if e.superCatRollPermilleLocked(target, sc51300060DownProb[idx], "hold:20103:downtime", 0) {
		e.superCatApplyDebuff(actor, target, scStateDowntime, 1, "hold:20103:downtime")
	}
	if !superCatFighterHasInfluence(target, 5101) && e.superCatRollPermilleLocked(target, sc51300060DefDnProb[idx], "hold:20103:defdown", 1) {
		e.superCatApplyDebuff(actor, target, scStateDefDown, 1, "hold:20103:defdown")
	}
}

// HoldEngineInfluenceSemantics reports the calibrated semantic consumer key for the
// HOLD-CFG-04 bsInfluence codes (diagnostics & regression assertions).
func HoldEngineInfluenceSemantics(stateID int32) string {
	mgr := config.GetConfigManager()
	if mgr == nil || stateID <= 0 {
		return ""
	}
	def, ok := mgr.GetBuffState(stateID)
	if !ok || def == nil {
		return ""
	}
	switch def.Influence {
	case buffInfluenceBerserk5:
		if def.ItemShow == 50999950 {
			return "enrage:extreme"
		}
		return "enrage:berserk"
	case buffInfluenceHealRecvUp6:
		return "heal_received:up"
	case buffInfluenceHealRecvDown106:
		return "heal_received:down"
	case buffInfluenceIgnoreElem5011:
		return "element:ignore_counter"
	case buffInfluenceIgnoreFixRes5012:
		return "resist:ignore_fixed"
	case buffInfluenceNoDesignate5098:
		return "target:non_designatable"
	case buffInfluenceGuardMode5999:
		if def.ItemShow == T67GuardStateID || stateID == buffStateGuardMode5999 {
			return "guard:defense_mode"
		}
		return "guard:passive_marker"
	case buffInfluenceForceAdv20004:
		return "element:force_advantage"
	case buffInfluenceCatBall60_20103:
		return "supercat:51300060_carrier"
	default:
		return ""
	}
}

// holdEngineIsWaveOpeningSuperCatID returns true for battle-start SuperCatBalls whose opening
// shield/immunity/stealth/emergency/acc buffs are granted once on Wave 1 and must NOT be
// stripped or double-reapplied on Wave 2+ AdvanceWave.
// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-04.
func holdEngineIsWaveOpeningSuperCatID(id int32) bool {
	switch superCatCanonicalID(id) {
	case 51300005, 51300014, 51300053, 51300056, 51300057:
		return true
	default:
		return false
	}
}

// applyWaveAdvanceBattleStartPassivesLocked runs battle-start passives on AdvanceWave (Wave 2+)
// while preserving players' Wave-1 opening 1208 Immunity & SuperCatBall shields/buffs without
// stripping or double-stacking them, and still running permanent suit/rank/wave-start passives
// and new-wave enemy passives.
//
// Must be called with e.mu held. Zero direct .Buffs / .Shield mutations (AST-guard compliant).
// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-04.
func (e *CombatEngine) applyWaveAdvanceBattleStartPassivesLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	type savedPlayerMask struct {
		fighter    *CombatFighter
		origSuit   []int32
		origCatID  int32
		origAccApp bool
		maskedSuit bool
		maskedCat  bool
	}
	type renamedBuff struct {
		buff      *CombatBuff
		origLabel string
	}

	var masks []savedPlayerMask
	var renamed []renamedBuff

	hasPreserved51300025 := false
	for _, pos := range combatPositions() {
		p := e.Players[pos]
		if p == nil {
			continue
		}
		for _, b := range p.Buffs {
			if b == nil {
				continue
			}
			if b.Label == "supercat:51300025:def" {
				hasPreserved51300025 = true
			}
			if b.Label == "equip_suit:1208:immune" || strings.HasPrefix(b.Label, "supercat:") {
				renamed = append(renamed, renamedBuff{buff: b, origLabel: b.Label})
				b.Label = waveKeepLabelPrefix + b.Label
			}
		}
	}

	for _, pos := range combatPositions() {
		p := e.Players[pos]
		if p == nil {
			continue
		}
		m := savedPlayerMask{
			fighter:    p,
			origSuit:   p.SuitBuffs,
			origCatID:  p.SuperCatBallID,
			origAccApp: p.SuperCatAccApplied,
		}
		if len(p.SuitBuffs) > 0 {
			filtered := make([]int32, 0, len(p.SuitBuffs))
			for _, id := range p.SuitBuffs {
				if id == SuitBuffImmuneTrigger || id == SuitBuffImmuneState {
					m.maskedSuit = true
					continue
				}
				filtered = append(filtered, id)
			}
			if m.maskedSuit {
				p.SuitBuffs = filtered
			}
		}
		if holdEngineIsWaveOpeningSuperCatID(p.SuperCatBallID) ||
			(superCatCanonicalID(p.SuperCatBallID) == 51300025 && hasPreserved51300025) {
			p.SuperCatBallID = 0
			m.maskedCat = true
		}
		if m.maskedSuit || m.maskedCat || m.origAccApp {
			masks = append(masks, m)
		}
	}

	defer func() {
		for _, rb := range renamed {
			rb.buff.Label = rb.origLabel
		}
		for _, m := range masks {
			if m.maskedSuit {
				m.fighter.SuitBuffs = m.origSuit
			}
			if m.maskedCat {
				m.fighter.SuperCatBallID = m.origCatID
			}
			if m.origAccApp {
				m.fighter.SuperCatAccApplied = true
			}
		}
	}()

	e.applyBattleStartPassivesCore()
}

// holdEngineIsMultiSumIntegerTotal distinguishes multi-Skillsum concatenated rate sums
// (e.g. Σ=2.0 on legacy two-sum fixtures / OverridePower rules) from broken single-branch
// SkillsSeg weight totals (e.g. 15002802/04 Σ=1.05, 15402503 Σ=0.90, 13200191 Σ=1.50,
// 13900321 Σ=1.40).
// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-03.
func holdEngineIsMultiSumIntegerTotal(sumPos float64) bool {
	if sumPos < 1.999 {
		return false
	}
	rounded := float64(int(sumPos + 0.5))
	diff := sumPos - rounded
	if diff < 0 {
		diff = -diff
	}
	return diff <= 0.001
}

// holdEngineNormalizeSegmentRates normalizes broken single-branch SkillsSeg weight arrays
// whose positive-rate sum deviates from 1.0 (e.g. 15002802/04 Σ=1.05, 15402503 Σ=0.90,
// 13200191 Σ=1.50, 13900321 Σ=1.40) so total damage sums strictly to 1.00 while preserving:
//   - exact segment count (len(out) == len(rates)) so wire SegCount stays aligned with client animations
//   - zero-weight dummy segments as 0 (so computeHitOffenseAndSegmentsLocked skips clamping them to 1)
//   - multi-sum integer totals (Σ >= 2.0) unchanged.
//
// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-03.
func holdEngineNormalizeSegmentRates(rates []float64, segSumEff float64) ([]float64, float64, bool) {
	if len(rates) == 0 {
		return rates, segSumEff, false
	}
	sumPos := 0.0
	for _, r := range rates {
		if r > 0 {
			sumPos += r
		}
	}
	if sumPos <= 0 || math.Abs(sumPos-1.0) <= 0.001 || holdEngineIsMultiSumIntegerTotal(sumPos) {
		return rates, segSumEff, false
	}
	out := make([]float64, len(rates))
	scale := 1.0 / sumPos
	for i, r := range rates {
		if r > 0 {
			out[i] = r * scale
		}
	}
	return out, 1.0, true
}
