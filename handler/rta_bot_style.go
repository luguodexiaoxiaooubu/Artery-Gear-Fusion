package handler

import "server/combat"

func rtaBotCombatStyle(p *rtaBotProfile) combat.RTABotStyle {
	if p == nil || p.MatchSeed == 0 {
		return combat.RTAStyleBalanced
	}
	// Same roster and match seed on reconnect. Favor compatible styles,
	// without binding every instance of a blueprint to the same behavior.
	roll := rtaBotSeedJitter(p.MatchSeed, 117, 0, 7) + 7
	if roll < 6 {
		return combat.RTABotStyle(roll + 1)
	}
	switch rtaParentStrategy(p.Strategy) {
	case rtaBotStrategyApexSpdCleave, rtaBotStrategySpeedCleave, rtaBotStrategyApexAssistSnipe, rtaBotStrategyLowStarSuppress:
		return combat.RTAStyleAggressive
	case rtaBotStrategyApexJessieWall, rtaBotStrategyApexImmortalRevive, rtaBotStrategyImmortalCounter:
		return combat.RTAStyleCautious
	case rtaBotStrategyTempoControl, rtaBotStrategyApexStripLockdown, rtaBotStrategyDotDetonate:
		return combat.RTAStyleControl
	case rtaBotStrategyCounterBruiser, rtaBotStrategyApexReactiveCounter:
		return combat.RTAStyleCounter
	case rtaBotStrategyBerserkLowHP:
		return combat.RTAStyleGambit
	default:
		return combat.RTAStyleResource
	}
}
