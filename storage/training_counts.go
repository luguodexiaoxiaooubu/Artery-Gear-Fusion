package storage

// TrainingLevels holds cumulative counts for common thresholds. The last
// bucket includes higher levels too. Unusual future thresholds remain exact.
type TrainingLevels struct {
	atLeast [16]int32
	higher  []int32
}

func (v *TrainingLevels) AtLeast(level int32) int32 {
	if level <= 0 {
		return 0
	}
	if level < int32(len(v.atLeast)) {
		return v.atLeast[level]
	}
	var n int32
	for _, l := range v.higher {
		if l >= level {
			n++
		}
	}
	return n
}

// TrainingEquipLevels takes one pass over all inventory, including worn gear.
func (s *Store) TrainingEquipLevels(uid int32) TrainingLevels {
	var counts TrainingLevels
	last := int32(len(counts.atLeast) - 1)
	s.mu.RLock()
	for _, eq := range s.playerEquips[uid] {
		if eq == nil || eq.Enhanced <= 0 {
			continue
		}
		l := eq.Enhanced
		if l > last {
			counts.higher = append(counts.higher, l)
			l = last
		}
		counts.atLeast[l]++
	}
	s.mu.RUnlock()
	for i := last - 1; i > 0; i-- {
		counts.atLeast[i] += counts.atLeast[i+1]
	}
	return counts
}

// TrainingUnit contains only fields used by training types 23, 25, 55 and 56.
type TrainingUnit struct{ TableID, Star, Rank int32 }

func (s *Store) TrainingRoster(uid int32) []TrainingUnit {
	s.mu.RLock()
	defer s.mu.RUnlock()
	units := make([]TrainingUnit, 0, len(s.playerArmorGirls[uid]))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil {
			units = append(units, TrainingUnit{ag.TableID, ag.Star, ag.Rank})
		}
	}
	return units
}

// TrainingDrawCount sums the same configured pools as GetGachaState. Missing
// states start with zero Times. Pity, availability and display data do not enter
// this count and must not be recomputed for every pool on every training check.
func (s *Store) TrainingDrawCount(uid int32, pools []int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var total int32
	for _, id := range pools {
		if st := s.playerGacha[uid][id]; st != nil {
			total += st.Times
		}
	}
	return total
}
