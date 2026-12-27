package combat

// cloneEncounterBuff returns an independent copy of b suitable for snapshots.
// It preserves nil, and clones the mutable Mods slice so callers cannot mutate
// the original buff through the copy.
func cloneEncounterBuff(b *CombatBuff) *CombatBuff {
	if b == nil {
		return nil
	}
	cp := *b
	if b.Mods != nil {
		cp.Mods = make([]AttrModifier, len(b.Mods))
		copy(cp.Mods, b.Mods)
	}
	return &cp
}
