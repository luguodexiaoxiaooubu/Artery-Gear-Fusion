package combat

import "math"

// rtaComboValue scores only consequences not captured by raw damage.
// Use the legal first action and its predicted effects, never invent a proc.
func rtaComboValue(tc *rtaTurnCache, c *rtaApexCand) float64 {
	a := tc.actor
	p := c.prof
	pos := c.anchor.pos
	if pos <= 0 || pos >= 16 || a == nil || c.sk == nil {
		return 0
	}
	self := &tc.units[0][a.Position]
	bit := uint16(1) << pos
	d := &c.delta
	if c.sk.BoxType == 1 {
		foe := &tc.units[1][pos]
		if d.killedMask != 0 {
			// Preserve a reset or a real follow-up. Never penalize a terminal kill.
			if p.killResetsSelfCD || c.grantsExtra {
				if tc.aliveCnt[1] > 1 {
					return 34
				}
			}
			if p.inflictsCoreBroken && tc.enemyHasReviver {
				return 44
			}
			return 0
		}
		if rtaFlagsBlockDamage(foe.flags) && d.strippedImmunityMask&bit == 0 {
			return 0
		}
		switch c.sk.OverviewID {
		case 15009002: // Sirius can convert a critical hit into a second cast.
			if c.grantsExtra && self.flags&rtaFlagForbidsExtra == 0 && readyRTAFinisher(a) {
				return 42 * math.Min(1, float64(a.Crit)/10000)
			}
		case 15004603, 15004607:
			if p.isMorph && len(a.MorphOriginSkills) == 0 {
				if self.debuffCnt > 0 && p.cleansesSelfOnly {
					return 50
				}
				if self.hpPct >= 55 && tc.aliveCnt[1] >= 2 {
					return 24
				}
			}
		case 15006803, 15006804:
			if p.grantsShield && tc.allyMinHPPct < 45 && self.flags&rtaFlagBanIncrease == 0 {
				return 28
			}
		}
		if d.defBrokenMask&bit != 0 && foe.flags&rtaFlagDefDown == 0 && tc.basePlan.count > 0 {
			next := tc.basePlan.steps[0]
			if next.side == a.Side && next.pos != a.Position && next.pos > 0 && next.pos < 16 && readyRTAFinisher(tc.units[0][next.pos].fighter) {
				return 30
			}
		}
		// Hold a pure detonation for its payload when a DOT setter will move first.
		if (p.detonatesBurn || p.detonatesShock || p.detonatesAllDOT) && !p.appliesDOT && !p.isAOE && foe.debuffCnt == 0 && tc.aliveCnt[1] > 1 && tc.basePlan.count > 0 {
			n := tc.basePlan.steps[0]
			if n.side == a.Side && n.fighter != nil && n.fighter != a {
				var slots [8]int32
				for _, slot := range skillFWLiveFighterSlotsInto(n.fighter, slots[:0]) {
					sk := n.fighter.Skills[slot]
					if sk != nil && !sk.IsPassive && sk.CurrentCD == 0 && analyzeRTASkillProfile(sk).appliesDOT {
						return -32
					}
				}
			}
		}
		return 0
	}
	ally := &tc.units[0][pos]
	if !ally.alive || ally.fighter == nil || (ally.flags&rtaFlagHardCC != 0 && d.cleansedAllyMask&bit == 0) {
		return 0
	}
	if p.grantsAllyExtraTurn && c.grantsExtra && ally.flags&rtaFlagForbidsExtra == 0 && ally.fighter != a {
		if readyRTAFinisher(ally.fighter) && ally.flags&rtaFlagSkillLocked == 0 {
			// Alice: the earlier a slow carry can move, the more tempo we gain.
			return 22 + 26*max(0, 1-float64(ally.fighter.Proceeding))
		}
	}
	if p.reducesAllyCD > 0 && !p.isAOE && ally.flags&rtaFlagSkillLocked == 0 {
		var slots [8]int32
		for _, slot := range skillFWLiveFighterSlotsInto(ally.fighter, slots[:0]) {
			sk := ally.fighter.Skills[slot]
			if sk == nil || sk.IsPassive || sk.SkillPos <= 1 || sk.CurrentCD <= 0 || sk.CurrentCD > p.reducesAllyCD {
				continue
			}
			q := analyzeRTASkillProfile(sk)
			if (q.isRevive && tc.allyRevivableMask != 0) || (q.isHeal && tc.allyMinHPPct < 45 && ally.healRecvMul > 0) {
				return 58
			}
			if sk.BoxType == 1 || q.appliesHardCC {
				return 38
			}
		}
	}
	if p.isSelfOnlyCDCut && a.ID == 10000198 {
		if s := a.Skills[3]; s != nil && s.CurrentCD > 0 && s.CurrentCD <= 3 && self.flags&rtaFlagChainLocked == 0 {
			return 28
		}
	}
	return 0
}

func readyRTAFinisher(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	sk := f.Skills[3]
	return sk != nil && sk.BoxType == 1 && !sk.IsPassive && sk.CurrentCD == 0
}
