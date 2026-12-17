package combat

// Compacted static PART03 complex/conditional/passive rules (100% lossless AST compaction).

func skillsFullPart03ComplexRule(key SkillFWSkillKey, _ CombatSkill) []SkillAllEffect {
	if effs, ok := lookupSkillEffects(skillsFullPart03ComplexTable, key); ok {
		return effs
	}
	if effs, ok := skillsFullPart03Wave2ComplexTable[key]; ok {
		out := skillsFullMaterializeEffects(key.ID, key.Level, effs)
		switch key.ID {
		case 15016213, 15016214:
			// 15016213/15016214 lvNPassive already carries undispellable 复归禁止 50162610 (dur=2 via passive.go:256);
			// strip the redundant after-action 50162211 from part03Wave2Complex to prevent double 复归禁止 buffs.
			filtered := make([]SkillAllEffect, 0, len(out))
			for _, eff := range out {
				if eff.Phase == "after-action" && eff.Action == SkillFWOpApplyStatus && eff.StateID == 50162211 {
					continue
				}
				filtered = append(filtered, eff)
			}
			return filtered
		case 15019203, 15019204:
			// skills_full_mod_part03 PostCastPreSnapshot grants the exact Lv1..8 20..24% MaxHP shield (40101143);
			// strip the 0-value 40101143 placeholder so only a single real-shield apply trace is emitted.
			filtered := make([]SkillAllEffect, 0, len(out))
			for _, eff := range out {
				if eff.Phase == "after-state" && eff.Action == SkillFWOpApplyStatus && eff.StateID == 40101143 {
					continue
				}
				filtered = append(filtered, eff)
			}
			return filtered
		}
		return out
	}
	return nil
}

var skillsFullPart03ComplexTable = newSkillCompactTable(embeddedCombatRules().Part03Complex)

// WAVE2_PART03_TABLE_START
var skillsFullPart03Wave2ComplexTable = buildSkillLevelRangeMap(embeddedCombatRules().Part03Wave2Complex)
