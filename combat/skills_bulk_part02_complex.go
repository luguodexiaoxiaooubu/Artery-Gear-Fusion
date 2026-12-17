package combat

func init() {
	for _, overview := range []int32{15011211, 15011213, 15011214} {
		for level := int32(1); level <= 6; level++ {
			perKnock, ok := skillsBulkPart01T216KnifeTypedPerKnockPush(overview, level)
			if !ok {
				panic("missing per-knock self push for " + itoa32(overview) + " L" + itoa32(level))
			}
			key := SkillFWLiveSkillKey(false, overview, level)
			skillsFullPart02ComplexTable[key] = appendSkillEffectsCOW(skillsFullPart02ComplexTable[key], SkillAllEffect{
				Source:    skillsFullExactTemplate("每成功击退一个目标行动条，推进自身行动条" + itoa32(int32(perKnock/10)) + "%"),
				Phase:     "after-action",
				Audience:  "self",
				Condition: SkillAllCondition{Subject: "self", Kind: "normal-action"},
				Chance:    1000,
				Action:    SkillFWOpGauge,
				Value:     SkillAllValue{Basis: "knockback-landed-count", Numerator: perKnock, Denominator: 1},
			})
		}
	}
	// 15012703 / 15012704：〈吸引火力〉(50999510) 已由 activeSpecAdjustRules 丢弃并由
	// skills_full_mod_part02 part02GrantHighestMaxHPAllyTaunt 独占；移除原表冗余 Chance=0 占位项（含 15012704 重复项）。
	for _, ov := range []int32{15012703, 15012704} {
		for lv := int32(1); lv <= 2; lv++ {
			key := SkillFWLiveSkillKey(false, ov, lv)
			effs := skillsFullPart02ComplexTable[key]
			if len(effs) == 0 {
				continue
			}
			kept := make([]SkillAllEffect, 0, len(effs))
			for _, ef := range effs {
				if ef.Action == SkillFWOpApplyStatus && ef.Chance == 0 && ef.StateID == 40300002 {
					continue
				}
				kept = append(kept, ef)
			}
			skillsFullPart02ComplexTable[key] = kept
		}
	}
}

func skillsFullPart02ComplexRule(key SkillFWSkillKey, _ CombatSkill) ([]SkillAllEffect, bool) {
	effs, ok := skillsFullPart02ComplexTable[key]
	if !ok || len(effs) == 0 {
		return nil, false
	}
	return skillsFullMaterializeEffects(key.ID, key.Level, effs), true
}

var skillsFullPart02ComplexTable = buildSkillLevelRangeMap(embeddedCombatRules().Part02Complex)
