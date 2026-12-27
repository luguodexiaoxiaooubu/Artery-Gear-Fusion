package combat

// support is included in backed. Reading a diagnostic must never repair state.
func shieldAuditAmounts(f *CombatFighter) (backed, direct, support int32) {
	if f == nil || f.Shield <= 0 {
		return
	}
	backed = min(f.Shield, max(0, f.ShieldBuffBacked))
	return backed, f.Shield - backed, min(backed, f.supportRogueShieldBest())
}
