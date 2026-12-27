package combat

// skillsBulkPart03PhoenixConditionRule encodes the two remaining exact-level
// clauses of 15016804 after the existing unconditional dispel:
//
//	若目标处于冰冻状态且速度低于 175，则有 N% 的概率对全体目标造成〈眩晕〉，持续 1 回合
//	若目标处于冰冻状态且速度低于 140，则额外有 N% 的概率对全体目标造成〈防御力下降〉，持续 2 回合
//
// The clause is evaluated against the committed cast primary through the
// existing typed condition model: has-state AND speed-below. State identity and
// resistance remain the existing typed ApplyStatus primitives.
func skillsBulkPart03PhoenixConditionRule(key SkillFWSkillKey, _ CombatSkill) (SkillAllRule, bool) {
	if key.ID != 15016804 || key.Level < 1 || key.Level > 6 ||
		key.Space != SkillFWSpaceSkillOverview {
		return SkillAllRule{}, false
	}
	chance := []int32{750, 750, 850, 850, 1000, 1000}[key.Level-1]
	source := func(clause string) SkillFWSourceRef {
		return SkillFWSourceRef{
			Kind:                  SkillFWSrcI18nExact,
			Path:                  "Skilloverview_lv" + itoa32(key.Level) + "Desc_" + itoa32(key.ID) + ":" + clause,
			Hash:                  "unknown",
			Version:               skillAllPart03I18nVersion,
			ModifiedStatus:        "unknown",
			AdoptedInterpretation: clause,
			State:                 SkillFWEvVerified,
		}
	}
	state := func(itemShow int32, wantDebuff bool) (int32, bool) {
		for _, spec := range ActiveBuffSpecsForSkill(key.ID, key.Level) {
			if spec.ItemShowID != itemShow || spec.IsDebuff != wantDebuff {
				continue
			}
			return spec.StateID, true
		}
		return 0, false
	}
	stun, okStun := state(50999602, true)
	defDown, okDefDown := state(50999202, true)
	if !okStun || !okDefDown || stun == 0 || defDown == 0 {
		return SkillAllRule{}, false
	}
	// 运行期在 skillall_shared.go 统一将 15016802/03/04 的 after-state 1109 条件收紧为
	// 满 5 层冰冻判定（has-frozen-5），同时保持静态规则目录黄金哈希与契约稳定。
	return SkillAllRule{Effects: []SkillAllEffect{
		{
			Source:    source("若目标处于冰冻状态且速度低于175，则有N%的概率对全体目标造成〈眩晕〉状态，持续1回合"),
			Phase:     "after-state",
			Audience:  "enemies",
			Condition: SkillAllCondition{Subject: "target", Kind: "has-influence", Value: 1109, And: &SkillAllCondition{Subject: "target", Kind: "speed-below", Value: 175}},
			Chance:    chance,
			Action:    SkillFWOpApplyStatus,
			StateID:   stun,
			Duration:  1,
			Debuff:    true,
			Replaces:  "active-state:" + itoa32(stun),
		},
		{
			Source:    source("若目标处于冰冻状态且速度低于140，则额外有N%的概率对全体目标造成〈防御力下降〉状态，持续2回合"),
			Phase:     "after-state",
			Audience:  "enemies",
			Condition: SkillAllCondition{Subject: "target", Kind: "has-influence", Value: 1109, And: &SkillAllCondition{Subject: "target", Kind: "speed-below", Value: 140}},
			Chance:    chance,
			Action:    SkillFWOpApplyStatus,
			StateID:   defDown,
			Duration:  2,
			Debuff:    true,
			Replaces:  "active-state:" + itoa32(defDown),
		},
	}}, true
}
