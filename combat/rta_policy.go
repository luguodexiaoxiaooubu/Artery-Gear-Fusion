package combat

// Value parameters are local to one search. No global experiment switches,
// no persisted match data, and no changes to battle probabilities.
type rtaPolicy struct {
	combo, plan, shadow, reply float64
	fixedWork                  bool // offline paired measurement uses a fixed node limit
}

func rtaDefaultPolicy(level uint8) rtaPolicy {
	return rtaPolicy{combo: 1, plan: 1, shadow: 0.55, reply: 0.52}
}
