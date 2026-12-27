package combat

import "math"

// RTABotStyle is a bounded preference among otherwise plausible actions.
// Zero preserves the neutral policy for timeouts and explicit level calls.
type RTABotStyle uint8

const (
	RTAStyleBalanced RTABotStyle = iota
	RTAStyleAggressive
	RTAStyleCautious
	RTAStyleControl
	RTAStyleCounter
	RTAStyleResource
	RTAStyleGambit
)

func (s RTABotStyle) preference(tc *rtaTurnCache, c *rtaApexCand, level uint8) float64 {
	if s == RTAStyleBalanced || c.delta.killedMask != 0 || c.delta.revivedAllyMask != 0 || tc.allyMinHPPct <= 25 {
		return 0
	}
	d, p := &c.delta, c.prof
	attack := c.sk.BoxType == 1
	pos := c.anchor.pos
	if pos <= 0 || pos >= 16 {
		return 0
	}
	foe := &tc.units[1][pos]
	if attack && !p.isAOE && rtaFlagsBlockDamage(foe.flags) && d.strippedImmunityMask == 0 {
		return 0
	}
	var bonus float64
	switch s {
	case RTAStyleAggressive:
		if attack && (c.grantsExtra || d.defBrokenMask != 0 || c.sk.SkillPos == 3) {
			bonus = 20
		}
	case RTAStyleCautious:
		if p.grantsShield || p.grantsInvincible || d.cleansedAllyMask != 0 {
			bonus = 19
		}
		if attack && !p.staticNoCounter {
			bonus -= math.Min(16, float64(foe.directCounterBps)/200)
		}
	case RTAStyleControl:
		if d.stunMask|d.cdExtendedMask|d.skillLockMask|d.strippedImmunityMask != 0 {
			bonus = 24
		}
	case RTAStyleCounter:
		if (p.grantsShield || p.grantsImmunity || p.grantsInvincible) && tc.aliveCnt[0] > 1 {
			bonus = 20
		}
		if attack && p.staticNoCounter && foe.directCounterBps > 0 {
			bonus = 14
		}
	case RTAStyleResource:
		if d.allyCDResetMask != 0 || d.allyCDReduceAmt > 0 || d.cleansedAllyMask != 0 {
			bonus = 21
		}
		if attack && c.sk.SkillPos == 1 && tc.frenzyStage < 7 {
			bonus += 9
		}
	case RTAStyleGambit:
		if tc.aliveCnt[0] < tc.aliveCnt[1] || tc.allyMinHPPct < 50 {
			if attack && (p.isAOE || c.grantsExtra || p.appliesHardCC) {
				bonus = 26
			}
		}
	}
	// Personalities are clearest at mid-tier. Higher tiers prioritize search.
	if level >= RTATacticalLevelApex {
		bonus *= 0.65
	}
	return bonus
}
