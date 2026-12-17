package combat

import "sort"

// 15018504 evidence chain:
//   - client_dump/configs_lua/I18nData_Xls_4.lua:726-731, every legal level:
//     damage, action-bar knock, then two conditional heals.
//   - client_dump/configs_lua/SkilloverviewData_Xls.lua:1225:
//     15018504 L1-L6 bind to 11018540-11018545.
//   - client_dump/configs_lua/SkillsumData_Xls.lua:4129:
//     11018540 binds to branch 13018540.
//   - client_dump/configs_lua/SkillbranchData_Xls.lua:13018540:
//     branch contains 12018510 with two equal cast segments.
//
// The original text supplies the complete healing formula. The first recipient
// is the lowest HP-ratio living ally (including the caster), healed for 5% of
// the caster's maximum HP. The next lowest HP-ratio ally is healed for 3% of
// that recipient's maximum HP once per active gain on the first recipient.
// Both recipients are selected from one post-hit, pre-heal snapshot so the
// first heal cannot reorder the second recipient.
func finishP34SkillFullRule15018504() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || skillAllCountBuffs(actor, "buff") == 0 {
				return
			}
			allies := finishP34Skill15018504OrderedLivingAllies(e, actor)
			if len(allies) == 0 {
				return
			}

			first := allies[0]
			skillFullHealFighterLocked(
				e,
				actor,
				first,
				finishP34Skill15018504MaxHPPermille(actor, 50),
				res,
			)

			// HERO-P1-08: 「并为其后生命比例最低的己方目标恢复受治疗目标增益数目乘 3% 其最大生命值的血量」
			// 第一段治疗后重新取最低血比例友方（单人存活时同样生效），并读取第二段受治疗者自身增益数。
			afterFirst := finishP34Skill15018504OrderedLivingAllies(e, actor)
			if len(afterFirst) == 0 {
				return
			}
			second := afterFirst[0]
			gainCount := int64(skillAllCountBuffs(second, "buff"))
			if gainCount == 0 {
				return
			}
			skillFullHealFighterLocked(
				e,
				actor,
				second,
				finishP34Skill15018504MaxHPPermille(second, gainCount*30),
				res,
			)
		},
	}
}

func finishP34Skill15018504OrderedLivingAllies(e *CombatEngine, actor *CombatFighter) []*CombatFighter {
	allies := skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side))
	living := make([]*CombatFighter, 0, len(allies))
	for _, ally := range allies {
		if ally != nil && !ally.IsDead && ally.HP > 0 {
			living = append(living, ally)
		}
	}
	sort.SliceStable(living, func(i, j int) bool {
		left, right := living[i], living[j]
		leftMax := finishP34Skill15018504EffectiveMaxHP(left)
		rightMax := finishP34Skill15018504EffectiveMaxHP(right)
		leftRatio := int64(left.HP) * rightMax
		rightRatio := int64(right.HP) * leftMax
		if leftRatio != rightRatio {
			return leftRatio < rightRatio
		}
		return left.Position < right.Position
	})
	return living
}

func finishP34Skill15018504EffectiveMaxHP(f *CombatFighter) int64 {
	if f == nil {
		return 1
	}
	maxHP := int64(f.EffectiveMaxHP())
	if maxHP <= 0 {
		maxHP = int64(f.MaxHP)
	}
	if maxHP <= 0 {
		return 1
	}
	return maxHP
}

func finishP34Skill15018504MaxHPPermille(f *CombatFighter, permille int64) int32 {
	return int32(finishP34Skill15018504EffectiveMaxHP(f) * permille / 1000)
}
