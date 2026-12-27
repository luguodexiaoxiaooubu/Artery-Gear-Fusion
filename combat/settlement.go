package combat

import "math"

// The caller selects the shield pool and handles status bookkeeping and events.
// The split itself is identical for live units and detached SkillFW snapshots.
type shieldSplit struct {
	Absorbed, Remaining, ShieldAfter int32
}

func splitShield(shield, damage int32) shieldSplit {
	absorbed := max(0, min(shield, damage))
	return shieldSplit{Absorbed: absorbed, Remaining: damage - absorbed, ShieldAfter: shield - absorbed}
}

func boundedHP(value int64) int32 {
	return int32(max(int64(0), min(value, int64(math.MaxInt32))))
}

// Set replaces only the unbacked part. Add preserves the existing total.
func shieldAfterDelta(total, backed int32, op SkillFWDeltaOp, value int32) int32 {
	base := int64(total)
	if op == SkillFWDeltaSet {
		base = int64(backed)
	}
	return boundedHP(base + int64(value))
}

// HP damage is evaluated after absorption and any lethal guard, before death
// reactions. Main hits retain the transient negative HP until the fatal stage.
type damageSettlement struct {
	Before, Amount, Unclamped, After int32
}

func settleDamage(hp, amount int32) damageSettlement {
	raw := int32(max(math.MinInt32, min(math.MaxInt32, int64(hp)-int64(amount))))
	return damageSettlement{Before: hp, Amount: amount, Unclamped: raw, After: max(0, raw)}
}
func (d damageSettlement) effective() int32 { return max(0, d.Before-d.After) }
func (d damageSettlement) overkill() int32  { return d.Amount - d.effective() }

type healingSettlement struct {
	Before, Amount, After int32
}

func (h healingSettlement) effective() int32 { return max(0, h.After-h.Before) }
func (h healingSettlement) excess() int32    { return h.Amount - h.effective() }

// Amount is already modified. The cap comparison and pre-cap sum use int64
// arithmetic so the sum cannot wrap. Callers retain their eligibility checks,
// cap selection and choice of reported or effective healing.
func settleHealing[T int32 | int64](hp, amount, ceiling int32) healingSettlement {
	after := min(int64(ceiling), int64(hp)+int64(amount))
	return healingSettlement{Before: hp, Amount: amount, After: int32(after)}
}

// Bonus and rogue damage report the old life as exhausted on a form transition.
// A same-life rescue preserves the existing net HP change, including its sign.
func postFatalHit(f *CombatFighter, before, life int32) (hp, shield, loss int32) {
	if !f.IsDead && f.Life != life {
		return 0, 0, before
	}
	return f.HP, f.Shield, before - f.HP
}

// Detached snapshots track each backing separately, in status order.
func statusShieldAmount(s *SkillFWStatusInstance) int64 {
	if s == nil || s.EffectRef.Space != SkillFWSpaceBuffEffect || s.EffectRef.ID != -1 {
		return 0
	}
	return max(0, s.Applied.Value)
}
