package combat

func (e *CombatEngine) retainedWaveAlly(f *CombatFighter) bool {
	return (e.Wave > 1 || e.continuingEncounter) && f != nil && e.Players[f.Position] == f
}
