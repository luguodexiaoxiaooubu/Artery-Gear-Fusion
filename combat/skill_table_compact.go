package combat

// skillCompactRuleSpec declares a contiguous level range (or sibling ID set)
// that shares one template []SkillAllEffect slice without duplicating Go source
// literals or concatenating per-level Path strings during package init.
type skillCompactRuleSpec struct {
	Space   SkillFWKeySpace
	ID      int32
	IDs     []int32 // optional: when non-empty, applies to every ID in IDs
	MinLv   int32   // 0 defaults to 1
	MaxLv   int32   // 0 defaults to MinLv
	Effects []SkillAllEffect
}

type skillCompactLevelRange struct {
	MinLv int32
	MaxLv int32
}

// skillCompactTable stores exact (Space, ID, Level) rules and Level: 0 wildcard
// templates bounded by [MinLv, MaxLv]. Lookup checks exact key first and falls
// back to (Space, ID, 0) when key.Level falls inside the registered range.
type skillCompactTable struct {
	exact  map[SkillFWSkillKey][]SkillAllEffect
	wild   map[SkillFWSkillKey][]SkillAllEffect
	bounds map[SkillFWSkillKey]skillCompactLevelRange
}

func newSkillCompactTable(specs []skillCompactRuleSpec) *skillCompactTable {
	tbl := &skillCompactTable{}
	tbl.registerSpecs(specs)
	return tbl
}

func (t *skillCompactTable) registerSpecs(specs []skillCompactRuleSpec) {
	// Count how many distinct specs target each (Space, ID) so single-range
	// multi-level skills use a single Level: 0 wildcard entry while multi-band
	// skills bind exact level keys pointing to shared template slices.
	type sid struct {
		space SkillFWKeySpace
		id    int32
	}
	counts := make(map[sid]int, len(specs))
	for _, s := range specs {
		if len(s.IDs) > 0 {
			for _, id := range s.IDs {
				counts[sid{s.Space, id}]++
			}
		} else {
			counts[sid{s.Space, s.ID}]++
		}
	}
	for _, s := range specs {
		minLv := s.MinLv
		if minLv <= 0 {
			minLv = 1
		}
		maxLv := s.MaxLv
		if maxLv < minLv {
			maxLv = minLv
		}
		addID := func(id int32) {
			if counts[sid{s.Space, id}] == 1 {
				wk := SkillFWSkillKey{Space: s.Space, ID: id, Level: 0}
				if t.wild == nil {
					t.wild = make(map[SkillFWSkillKey][]SkillAllEffect, len(specs))
					t.bounds = make(map[SkillFWSkillKey]skillCompactLevelRange, len(specs))
				}
				t.wild[wk] = s.Effects
				t.bounds[wk] = skillCompactLevelRange{MinLv: minLv, MaxLv: maxLv}
				return
			}
			if t.exact == nil {
				t.exact = make(map[SkillFWSkillKey][]SkillAllEffect)
			}
			for lv := minLv; lv <= maxLv; lv++ {
				k := SkillFWSkillKey{Space: s.Space, ID: id, Level: lv}
				if cur, exists := t.exact[k]; exists {
					t.exact[k] = appendSkillEffectsCOW(cur, s.Effects...)
				} else {
					t.exact[k] = s.Effects
				}
			}
		}
		if len(s.IDs) > 0 {
			for _, id := range s.IDs {
				addID(id)
			}
		} else {
			addID(s.ID)
		}
	}
}

func (t *skillCompactTable) appendRange(space SkillFWKeySpace, id, minLv, maxLv int32, extra ...SkillAllEffect) {
	if minLv <= 0 {
		minLv = 1
	}
	if maxLv < minLv {
		maxLv = minLv
	}
	wk := SkillFWSkillKey{Space: space, ID: id, Level: 0}
	if base, ok := t.wild[wk]; ok {
		b := t.bounds[wk]
		if b.MinLv == minLv && b.MaxLv == maxLv {
			t.wild[wk] = appendSkillEffectsCOW(base, extra...)
			return
		}
		// Demote wildcard to exact keys before appending a partial range.
		delete(t.wild, wk)
		delete(t.bounds, wk)
		if t.exact == nil {
			t.exact = make(map[SkillFWSkillKey][]SkillAllEffect)
		}
		for lv := b.MinLv; lv <= b.MaxLv; lv++ {
			t.exact[SkillFWSkillKey{Space: space, ID: id, Level: lv}] = base
		}
	}
	if t.exact == nil {
		t.exact = make(map[SkillFWSkillKey][]SkillAllEffect)
	}
	for lv := minLv; lv <= maxLv; lv++ {
		k := SkillFWSkillKey{Space: space, ID: id, Level: lv}
		t.exact[k] = appendSkillEffectsCOW(t.exact[k], extra...)
	}
}

func (t *skillCompactTable) registerIfAbsent(space SkillFWKeySpace, id, minLv, maxLv int32, effs []SkillAllEffect) {
	if minLv <= 0 {
		minLv = 1
	}
	if maxLv < minLv {
		maxLv = minLv
	}
	wk := SkillFWSkillKey{Space: space, ID: id, Level: 0}
	if _, hasWild := t.wild[wk]; !hasWild {
		anyExact := false
		for lv := minLv; lv <= maxLv; lv++ {
			if _, ok := t.exact[SkillFWSkillKey{Space: space, ID: id, Level: lv}]; ok {
				anyExact = true
				break
			}
		}
		if !anyExact {
			if t.wild == nil {
				t.wild = make(map[SkillFWSkillKey][]SkillAllEffect)
				t.bounds = make(map[SkillFWSkillKey]skillCompactLevelRange)
			}
			t.wild[wk] = effs
			t.bounds[wk] = skillCompactLevelRange{MinLv: minLv, MaxLv: maxLv}
			return
		}
	}
	if t.exact == nil {
		t.exact = make(map[SkillFWSkillKey][]SkillAllEffect)
	}
	for lv := minLv; lv <= maxLv; lv++ {
		k := SkillFWSkillKey{Space: space, ID: id, Level: lv}
		if _, exists := t.lookupRaw(k); exists {
			continue
		}
		t.exact[k] = effs
	}
}

func (t *skillCompactTable) lookupRaw(key SkillFWSkillKey) ([]SkillAllEffect, bool) {
	if t == nil || key.Level <= 0 {
		return nil, false
	}
	if effs, ok := t.exact[key]; ok && len(effs) > 0 {
		return effs, true
	}
	wk := SkillFWSkillKey{Space: key.Space, ID: key.ID, Level: 0}
	if effs, ok := t.wild[wk]; ok && len(effs) > 0 {
		b := t.bounds[wk]
		if key.Level >= b.MinLv && key.Level <= b.MaxLv {
			return effs, true
		}
	}
	return nil, false
}

// lookupSkillEffects resolves key from exact entries first and then from Level: 0
// bounded wildcards, lazily materializing template SourceRef paths and self-key
// condition bindings for key.
func lookupSkillEffects(t *skillCompactTable, key SkillFWSkillKey) ([]SkillAllEffect, bool) {
	raw, ok := t.lookupRaw(key)
	if !ok {
		return nil, false
	}
	return skillsFullMaterializeEffectsForKey(key, raw), true
}

// buildSkillLevelRangeMap populates a map[SkillFWSkillKey][]SkillAllEffect whose
// keys must remain directly enumerable by tests, while all levels within each
// spec share a single backing template slice (zero per-level copy, zero init
// string allocations).
func buildSkillLevelRangeMap(specs []skillCompactRuleSpec) map[SkillFWSkillKey][]SkillAllEffect {
	total := 0
	for _, s := range specs {
		minLv := s.MinLv
		if minLv <= 0 {
			minLv = 1
		}
		maxLv := s.MaxLv
		if maxLv < minLv {
			maxLv = minLv
		}
		nID := len(s.IDs)
		if nID == 0 {
			nID = 1
		}
		total += nID * int(maxLv-minLv+1)
	}
	dst := make(map[SkillFWSkillKey][]SkillAllEffect, total)
	registerSkillLevelRanges(dst, specs)
	return dst
}

func registerSkillLevelRanges(dst map[SkillFWSkillKey][]SkillAllEffect, specs []skillCompactRuleSpec) {
	for _, s := range specs {
		minLv := s.MinLv
		if minLv <= 0 {
			minLv = 1
		}
		maxLv := s.MaxLv
		if maxLv < minLv {
			maxLv = minLv
		}
		addID := func(id int32) {
			for lv := minLv; lv <= maxLv; lv++ {
				k := SkillFWSkillKey{Space: s.Space, ID: id, Level: lv}
				if cur, exists := dst[k]; exists {
					dst[k] = appendSkillEffectsCOW(cur, s.Effects...)
				} else {
					dst[k] = s.Effects
				}
			}
		}
		if len(s.IDs) > 0 {
			for _, id := range s.IDs {
				addID(id)
			}
		} else {
			addID(s.ID)
		}
	}
}

func appendSkillEffectsCOW(cur []SkillAllEffect, extra ...SkillAllEffect) []SkillAllEffect {
	out := make([]SkillAllEffect, len(cur)+len(extra))
	copy(out, cur)
	copy(out[len(cur):], extra)
	return out
}

func conditionNeedsSelfKey(c SkillAllCondition) bool {
	if (c.Kind == "cd-ready" || c.Kind == "cd-on-cooldown") && c.Skill == (SkillFWSkillKey{}) {
		return true
	}
	if c.And != nil {
		return conditionNeedsSelfKey(*c.And)
	}
	return false
}

func materializeConditionSelfKey(c SkillAllCondition, key SkillFWSkillKey) SkillAllCondition {
	if (c.Kind == "cd-ready" || c.Kind == "cd-on-cooldown") && c.Skill == (SkillFWSkillKey{}) {
		c.Skill = key
	}
	if c.And != nil {
		andCopy := materializeConditionSelfKey(*c.And, key)
		c.And = &andCopy
	}
	return c
}

// skillsFullMaterializeEffects returns a slice with exact per-level Source.Path
// materialized on every template effect.
func skillsFullMaterializeEffects(id, level int32, effs []SkillAllEffect) []SkillAllEffect {
	return skillsFullMaterializeEffectsForKey(SkillFWSkillKey{Space: SkillFWSpaceSkillOverview, ID: id, Level: level}, effs)
}

// skillsFullMaterializeEffectsForKey materializes template Source.Path (in
// default builds) and self-referential cd-ready/cd-on-cooldown Skill keys.
func skillsFullMaterializeEffectsForKey(key SkillFWSkillKey, effs []SkillAllEffect) []SkillAllEffect {
	if len(effs) == 0 {
		return nil
	}
	needs := false
	for i := range effs {
		if (!combatSlimMeta && effs[i].Source.Path == "" && effs[i].Source.Kind == SkillFWSrcI18nExact && effs[i].Source.State == SkillFWEvVerified) ||
			conditionNeedsSelfKey(effs[i].Condition) {
			needs = true
			break
		}
	}
	if !needs {
		return effs
	}
	out := make([]SkillAllEffect, len(effs))
	for i, eff := range effs {
		if !combatSlimMeta {
			eff.Source = skillsFullMaterializeSource(key.ID, key.Level, eff.Source)
		}
		if conditionNeedsSelfKey(eff.Condition) {
			eff.Condition = materializeConditionSelfKey(eff.Condition, key)
		}
		out[i] = eff
	}
	return out
}
