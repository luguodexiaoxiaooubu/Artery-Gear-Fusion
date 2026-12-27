package combat

import "math"

// DamageRoundMode explicitly selects how raw floating-point damage is converted to int32.
// Different combat pipelines preserve distinct original rounding rules (e.g. main/DOT/single-hit
// use truncation, while support firepower strikes use math.Round).
type DamageRoundMode uint8

const (
	RoundTrunc DamageRoundMode = iota
	RoundNearest
)

// DefenseMitigation computes the standard DEF mitigation multiplier `1 - def/(def+500)`,
// clamping non-positive effective defense to 0 (multiplier 1.0) and preventing negative results.
func DefenseMitigation(effectiveDef float64) float64 {
	if effectiveDef <= 0 {
		return 1.0
	}
	mitigation := 1.0 - effectiveDef/(effectiveDef+500.0)
	if mitigation < 0 {
		return 0
	}
	return mitigation
}

// ApplyCritMitigation subtracts target's super-cat and oath crit damage mitigation permilles
// from critMul, clamping the resulting multiplier to a minimum of 1.0.
func ApplyCritMitigation(critMul float64, target *CombatFighter) float64 {
	if target == nil {
		return critMul
	}
	if critMit := superCatCritMitPermille(target) + oathCritMitPermille(target); critMit > 0 {
		critMul -= float64(critMit) / 1000.0
		if critMul < 1.0 {
			critMul = 1.0
		}
	}
	return critMul
}

// BaseCritMultiplier computes actor's base critical multiplier (defaulting to 1.5 when <= 1.0)
// and applies target's crit damage mitigation when target is non-nil.
func BaseCritMultiplier(actor, target *CombatFighter) float64 {
	critMul := 1.5
	if actor != nil {
		if cm := float64(actor.EffectiveCritMul()) / 1000.0; cm > 1.0 {
			critMul = cm
		}
	}
	return ApplyCritMitigation(critMul, target)
}

// ApplyFlatDamageReduction800 applies the standard 20% incoming damage reduction buff
// (`* 800.0 / 1000.0`). Callers pass minOne explicitly to preserve pipeline-specific
// clamping semantics (true for main skill hits, false for DOT where min-1 runs afterward).
func ApplyFlatDamageReduction800(dmg int32, minOne bool) int32 {
	if dmg <= 0 {
		return dmg
	}
	out := int32(float64(dmg) * 800.0 / 1000.0)
	if minOne && out < 1 {
		return 1
	}
	return out
}

// boundedCombatInt32 truncates after the caller's chosen rounding step.
// Converting out-of-range floats directly to int32 is platform dependent.
func boundedCombatInt32(v float64) int32 {
	switch {
	case v >= math.MaxInt32:
		return math.MaxInt32
	case v <= math.MinInt32:
		return math.MinInt32
	case math.IsNaN(v):
		return 0
	}
	return int32(v)
}

func addHitBonus(dmg, bonus int32) int32 {
	return boundedHP(int64(dmg) + int64(bonus))
}

// FinalizeMitigatedDamage converts a raw floating-point damage value to int32 using
// the caller's explicit rounding mode (RoundTrunc vs RoundNearest) and optional min-1 clamp.
func FinalizeMitigatedDamage(raw float64, roundMode DamageRoundMode, minOne bool) int32 {
	var out int32
	switch roundMode {
	case RoundNearest:
		out = boundedCombatInt32(math.Round(raw))
	default:
		out = boundedCombatInt32(raw)
	}
	if minOne && out < 1 {
		return 1
	}
	return out
}
