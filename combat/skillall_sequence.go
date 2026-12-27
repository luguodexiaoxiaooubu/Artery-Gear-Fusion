package combat

// A clause name is local to one authoring sequence. Compilation uses only the
// original source path, so names never enter the runtime or rule fingerprint.
type skillAllClause struct {
	slot, resultFrom string
	effect           SkillAllEffect
}

// For static, checked-in rules. Invalid authoring must not silently replace
// an effect with a zero amount. Runtime inputs use skillAllCompileRule.
func skillAllMustSequence(steps ...skillAllClause) []SkillAllEffect {
	if len(steps) == 0 {
		panic("empty effect sequence")
	}
	paths := make(map[string]string, len(steps))
	out := make([]SkillAllEffect, 0, len(steps))
	for _, st := range steps {
		e := st.effect
		_, duplicate := paths[st.slot]
		// Slim definitions intentionally omit evidence text. They can use
		// independent clauses, but never an empty path as a dependency.
		if st.slot == "" || duplicate || (e.Source.Path == "" && (!combatSlimMeta || e.Source.State != SkillFWEvVerified)) {
			panic("invalid effect slot or source: " + st.slot)
		}
		if e.Value.ResultSource != "" {
			panic("use resultFrom for sequence references")
		}
		if st.resultFrom != "" {
			path, ok := paths[st.resultFrom]
			if !ok || path == "" || e.Value.Basis != "applied-count" || e.Value.AppliedState != 0 {
				panic("invalid sequence reference: " + st.resultFrom)
			}
			e.Value.ResultSource = path
		}
		paths[st.slot] = e.Source.Path
		out = append(out, e)
	}
	if why := skillAllDependencies(len(out), func(i int) *SkillAllEffect { return &out[i] }); why != "" {
		panic(why)
	}
	return out
}

// Conditions remain separate evaluations in authored order. In particular,
// a later dispel must not change the earlier no-gain branch.
func skillAllWhen(slot string, condition SkillAllCondition, e SkillAllEffect) skillAllClause {
	if condition.Kind == "" || e.Condition != (SkillAllCondition{}) {
		panic("missing or duplicate clause condition: " + slot)
	}
	e.Condition = condition
	return skillAllClause{slot: slot, effect: e}
}

// Count successful native applications of an exact state, independently
// of the number of selected targets, resisted hits or result path names.
func skillAllPerState(slot string, state int32, amount int64, e SkillAllEffect) skillAllClause {
	if state <= 0 || e.Value != (SkillAllValue{}) {
		panic("invalid applied state: " + slot)
	}
	e.Value = SkillAllValue{Basis: "applied-count", AppliedState: state, Numerator: amount, Denominator: 1}
	return skillAllClause{slot: slot, effect: e}
}
