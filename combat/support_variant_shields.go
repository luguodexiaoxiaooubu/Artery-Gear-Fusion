package combat

// This ledger uses the engine's existing max-backed-shield + direct-shield
// layering convention. The original multi-source stacking formula is unknown.
// A support is not a fighter: the exact zero-owner/overview key is its source.
type supportRogueShield struct {
	Key           SkillAllDerivedKey
	Remaining     int32
	Turns         int32
	SkipFirstTick bool
}

func supportRogueShieldOwned(s supportRogueShield) bool {
	return s.Key == supportRogueVariantKey(15700283)
}

func (f *CombatFighter) supportRogueShieldCount() int {
	n := 0
	for _, s := range f.supportRogueShields {
		if supportRogueShieldOwned(s) && s.Turns > 0 && s.Remaining > 0 {
			n++
		}
	}
	return n
}

func (f *CombatFighter) supportRogueShieldBest() int32 {
	var best int32
	for _, s := range f.supportRogueShields {
		if supportRogueShieldOwned(s) && s.Turns > 0 && s.Remaining > best {
			best = s.Remaining
		}
	}
	return best
}

// Damage already changed Shield. Only cap ownership records here; never deduct
// damage again. Fresh storage preserves any previously retained ledger snapshot.
func (e *CombatEngine) clipSupportRogueShieldsLocked(f *CombatFighter) {
	if f == nil || len(f.supportRogueShields) == 0 {
		return
	}
	kept := make([]supportRogueShield, 0, len(f.supportRogueShields))
	for _, s := range f.supportRogueShields {
		if supportRogueShieldOwned(s) {
			if s.Remaining > f.Shield {
				s.Remaining = f.Shield
			}
			if s.Remaining <= 0 || s.Turns <= 0 {
				continue
			}
		}
		kept = append(kept, s)
	}
	f.supportRogueShields = kept
}

func (e *CombatEngine) grantSupportRogueShieldLocked(f *CombatFighter, amount int32) {
	if f == nil || f.IsDead || f.HP <= 0 || amount <= 0 {
		return
	}
	e.clipSupportRogueShieldsLocked(f)
	key := supportRogueVariantKey(15700283)
	kept := make([]supportRogueShield, 0, len(f.supportRogueShields)+1)
	for _, s := range f.supportRogueShields {
		if s.Key != key {
			kept = append(kept, s)
		} else if s.Remaining > amount {
			// Match the current max-backed convention on same-source refresh.
			amount = s.Remaining
		}
	}
	// Raven 312 (15700283) fires during the acting player's turn; if the acting player is
	// the lowest-HP% ally, skip their immediate 6019 Slot 3 tick so the 1-turn shield
	// actually protects them until their next turn end.
	skipFirst := e != nil && ((e.CurrentActor == f) || (e.LastSkillRes != nil && e.LastSkillRes.ActorSide == f.Side && e.LastSkillRes.ActorPos == f.Position))
	kept = append(kept, supportRogueShield{Key: key, Remaining: amount, Turns: 1, SkipFirstTick: skipFirst})
	f.supportRogueShields = kept
	// Preserve the direct-shield layer instead of charging it at expiration.
	shieldBefore := f.Shield
	nonBuff := f.Shield - f.ShieldBuffBacked
	if nonBuff < 0 {
		nonBuff = 0
	}
	if amount > f.ShieldBuffBacked {
		f.ShieldBuffBacked = amount
	}
	f.Shield = nonBuff + f.ShieldBuffBacked
	if f.Shield != shieldBefore {
		e.logShieldEventLocked("grant", f, shieldBefore, f.Shield, 0, "support_rogue_shield")
	}
	e.queueBuffEffectLocked(buffEffectWire{Side: string(f.Side), Pos: f.Position, EffectID: PseudoBuffEffectShield, Param1: float32(f.Shield)})
}

func (e *CombatEngine) tickSupportRogueShieldsLocked(f *CombatFighter) {
	if f == nil || len(f.supportRogueShields) == 0 {
		return
	}
	expired := false
	kept := make([]supportRogueShield, 0, len(f.supportRogueShields))
	for _, s := range f.supportRogueShields {
		if supportRogueShieldOwned(s) {
			if s.SkipFirstTick {
				s.SkipFirstTick = false
				kept = append(kept, s)
				continue
			}
			s.Turns--
			if s.Turns <= 0 || s.Remaining <= 0 {
				expired = true
				continue
			}
		}
		kept = append(kept, s)
	}
	f.supportRogueShields = kept
	if expired {
		// syncShieldAfterBuffLossLocked emits PseudoBuffEffectShield (-1) whenever
		// the converged shield changes, including explicit 0 on expiry.
		e.syncShieldAfterBuffLossLocked(f)
	}
}
