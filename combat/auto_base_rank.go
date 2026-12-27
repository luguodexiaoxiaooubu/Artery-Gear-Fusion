package combat

// Cross products compare full HP ratios without truncating to whole percents.
func autoHPCross(a, b *CombatFighter) (int64, int64) {
	ah, am := int64(a.HP), int64(a.MaxHP)
	bh, bm := int64(b.HP), int64(b.MaxHP)
	if am <= 0 {
		ah, am = 1, 1
	}
	if bm <= 0 {
		bh, bm = 1, 1
	}
	return ah * bm, bh * am
}

// pool is already filtered and position-sorted. Keep the first on ties.
func autoBaseRank(actor *CombatFighter, pool []*CombatFighter, policy int32) *CombatFighter {
	var best *CombatFighter
	var preferred bool
	for _, u := range pool {
		if u == nil || u.IsDead {
			continue
		}
		switch policy {
		case 1:
			return u
		case 2, 3:
			advantage := policy == 2 && actor != nil && ElementBeats(actor.Element, u.Element) == 1
			if best != nil {
				if preferred && !advantage {
					continue
				}
				if preferred == advantage {
					left, right := autoHPCross(u, best)
					if left >= right {
						continue
					}
				}
			}
			best, preferred = u, advantage
		case 4:
			if fighterHasStateInfluence(u, BuffInfluenceMark) {
				return u
			}
			if best == nil {
				best = u
			}
		default:
			return nil
		}
	}
	return best
}
