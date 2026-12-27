package handler

import (
	"math/rand"
	"server/model"
	"slices"
)

// Bounded by value so coordinator snapshots never alias a live draft.
type rtaLineup [4]int32
type rtaLineupHistory [4]rtaLineup

func (h *rtaLineupHistory) remember(picks []model.RTAPick) {
	var team rtaLineup
	n := 0
	for _, pk := range picks {
		if pk.IsBan || pk.TableID <= 0 || slices.Contains(team[:], pk.TableID) {
			continue
		}
		if n >= len(team) {
			return
		}
		team[n] = pk.TableID
		n++
	}
	if n != len(team) {
		return
	}
	slices.Sort(team[:])
	copy(h[1:], h[:len(h)-1])
	h[0] = team
}

func rtaPickDiversePlan(rng *rand.Rand, tier rtaBotTier, h rtaBotRecentHistory) string {
	pool := rtaStrategyPool(tier)
	if len(h.Strategies) == 0 && h.Lineups[0][0] == 0 {
		return pickRTABotStrategyWithAntiRepeat(rng, pool, nil)
	}
	var candidates []string
	for _, id := range pool {
		if slices.Contains(h.Strategies, id) {
			continue
		}
		theme := rtaDraftTheme(id)
		if len(h.Strategies) > 0 && theme == rtaDraftTheme(h.Strategies[0]) {
			continue
		}
		if bp, ok := lookupRTABotBlueprint(id); ok && len(bp.Core) >= 2 {
			first, second := bp.Core[0].TableID, bp.Core[1].TableID
			if slices.Contains(h.Lineups[0][:], first) || slices.Contains(h.Lineups[0][:], second) {
				continue
			}
			if slices.Contains(h.Lineups[1][:], first) && slices.Contains(h.Lineups[1][:], second) {
				continue
			}
		}
		candidates = append(candidates, id)
	}
	if len(candidates) == 0 {
		return pickRTABotStrategyWithAntiRepeat(rng, pool, h.Strategies)
	}
	return candidates[rng.Intn(len(candidates))]
}

// Penalize whole repeated cores. Never reject the only legal counterpick.
func (p *rtaBotProfile) lineupPenalty(picks []model.RTAPick, id int32) int32 {
	if p == nil || p.recentLineups[0][0] == 0 {
		return 0
	}
	penalty := int32(0)
	for i, team := range p.recentLineups {
		if !slices.Contains(team[:], id) {
			continue
		}
		n := 0
		for _, pk := range picks {
			if !pk.IsBan && slices.Contains(team[:], pk.TableID) {
				n++
			}
		}
		base := [4]int32{12, 28, 78, 148}
		penalty = max(penalty, base[min(n, 3)]*int32(4-i)/4)
	}
	return penalty
}
