package combat

import "server/config"

const (
	skillsBatch05Shura          int32 = 15004688
	skillsBatch05Shooting       int32 = 15105298
	skillsBatch05DragonBlade    int32 = 15019103
	skillsBatch05FactorII       int32 = 15019116
	skillsBatch05FlavorBase     int32 = 15019703
	skillsBatch05TasteRankII    int32 = 15019716
	skillsBatch05TasteRankIII   int32 = 15019717
	skillsBatch05CorrosionState int32 = 50000311
	skillsBatch05AtkDownShow    int32 = 50999201
	skillsBatch05CorrosionShow  int32 = 50999801
	skillsBatch05BanHealShow    int32 = 50999606
)

var skillsBatch05FlavorSkills = map[int32]bool{
	15019703: true,
	15019706: true,
	15019707: true,
	15019709: true,
}

func init() {
	RegisterSkillFullModifierPartition("PART01", map[int32]SkillFullModifierRule{
		skillsBatch05Shura: {
			PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				e.ExecuteDispelLocked(actor, 2, 0)
			},
		},
	})
	RegisterSkillFullModifierPartition("PART04", map[int32]SkillFullModifierRule{
		skillsBatch05Shooting: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				e.skillsBatch05ShootingPostCastLocked(actor, targets)
			},
		},
		skillsBatch05TasteRankIII: {
			HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead || castSk == nil || !skillsBatch05FlavorSkills[castSk.OverviewID] {
					return
				}
				e.t39QueueExtraTurnLocked(actor)
			},
		},
	})
}

// skillsBatch05FlavorPreCleanse reports whether the active cast should cleanse
// 2 debuffs from all living allies in PreCast (before healing).
//   - 15019706/07/09 inherently state "为全体己方目标清除 2 个减益状态后..." in I18nData_Xls_4.
//   - 15019703 cleanses in PreCast only when the showcase rank passive 15019716 is held.
func skillsBatch05FlavorPreCleanse(actor *CombatFighter, sk *CombatSkill) bool {
	if actor == nil || sk == nil || !skillsBatch05FlavorSkills[sk.OverviewID] {
		return false
	}
	if sk.OverviewID != skillsBatch05FlavorBase {
		return true
	}
	return skillFullFighterHoldsSkillLocked(actor, skillsBatch05TasteRankII) != nil
}

// skillsBatch05RunHolderPreCastLocked applies rank effects whose original
// ordering must precede hit, recovery, or gain application.
func (e *CombatEngine) skillsBatch05RunHolderPreCastLocked(actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive {
		return
	}
	// 觉醒主动前置自身增益（100% 无条件、持续 2 回合，原文写明「其后/之后对敌方造成伤害」，必须在伤害前生效）：
	//   - 黑蝎 15002104（Awake S3）：先赋予自身〈攻击力上升〉2 回合（40102124）；
	//   - 奈莫菲拉 15006504（Awake S3）/ 粉鸢希尔维娅 15001204（Awake S2）：先赋予自身〈防御力上升〉2 回合（40102134）。
	switch sk.OverviewID {
	case 15002104:
		if spec := BuffSpecFromConfig(40102124, 2); spec != nil {
			spec.Label = "precast:15002104:atkup"
			spec.SourceSide, spec.SourcePos = actor.Side, actor.Position
			spec.SkipFirstTick = e.CurrentActor == actor
			e.applyBuffLocked(actor.Side, actor.Position, spec)
		}
		return
	case 15006504, 15001204:
		if spec := BuffSpecFromConfig(40102134, 2); spec != nil {
			spec.Label = "precast:" + itoa32(sk.OverviewID) + ":defup"
			spec.SourceSide, spec.SourcePos = actor.Side, actor.Position
			spec.SkipFirstTick = e.CurrentActor == actor
			e.applyBuffLocked(actor.Side, actor.Position, spec)
		}
		return
	}
	// HERO-P1-11: 15019703/06/07/09 为主动 S3 技能，前置清 2 减益与全队治疗不受 e.passivesDisabled 拦截。
	if !skillsBatch05FlavorSkills[sk.OverviewID] {
		return
	}
	allies := skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side))
	if skillsBatch05FlavorPreCleanse(actor, sk) {
		for _, ally := range allies {
			if ally != nil && !ally.IsDead {
				e.ExecuteDispelLocked(ally, 2, 2)
			}
		}
	}
	// config.DescribesHeal does not match 「恢复 X% 自身攻击力的血量」 on 15019703/06/07/09,
	// so sk.Heals stays false and HitStep skips damageTargets. Execute the exact t97 actor-ATK
	// heal here after the pre-cleanse check so ban-heal (5106) is honored in both cases.
	if !sk.Heals {
		for _, ally := range allies {
			if ally == nil || ally.IsDead {
				continue
			}
			amt, ok := HealAmountForSkill(actor, ally, sk)
			if !ok || amt <= 0 {
				continue
			}
			skillFullHealFighterLocked(e, actor, ally, amt, res)
		}
	}
}

// skillsBatch05DispelSpecForActor keeps the generic dispel path active while
// applying the exact rank upgrades and reserving conditional Shooting for its
// post-damage owner.
func skillsBatch05DispelSpecForActor(actor *CombatFighter, sk *CombatSkill) DispelSpec {
	if sk == nil {
		return t199DispelSpecForActor(actor, sk)
	}
	if sk.OverviewID == skillsBatch05Shooting || skillsBatch05FlavorSkills[sk.OverviewID] {
		return DispelSpec{}
	}
	if sk.OverviewID == skillsBatch05DragonBlade {
		count := 1
		if skillFullFighterHoldsSkillLocked(actor, skillsBatch05FactorII) != nil {
			count = 2
		}
		return DispelSpec{IsDispel: true, TargetType: 1, Count: count, Probability: 100}
	}
	// SP 黑狐北斗 Rank2/Rank6 变体（15019106/15019110）原文明确「清除目标 2 个增益状态」。
	if sk.OverviewID == 15019106 || sk.OverviewID == 15019110 {
		return DispelSpec{IsDispel: true, TargetType: 1, Count: 2, Probability: 100}
	}
	return t199DispelSpecForActor(actor, sk)
}

func skillsBatch05AdjustActiveSpecs(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if sk == nil {
		return specs
	}
	switch sk.OverviewID {
	case skillsBatch05Shooting:
		return nil
	case skillsBatch05Shura:
		for i := range specs {
			if specs[i].ItemShowID == skillsBatch05AtkDownShow {
				specs[i].Duration = 2
			}
		}
	case skillsBatch05DragonBlade:
		if skillFullFighterHoldsSkillLocked(actor, skillsBatch05FactorII) != nil {
			for i := range specs {
				if specs[i].ItemShowID == skillsBatch05BanHealShow {
					specs[i].Duration = 2
				}
			}
		}
	case 15019106, 15019110:
		for i := range specs {
			if specs[i].ItemShowID == skillsBatch05BanHealShow {
				specs[i].Duration = 2
			}
		}
	}
	return specs
}

func (e *CombatEngine) skillsBatch05ShootingPostCastLocked(actor *CombatFighter, targets []*CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	for _, target := range targets {
		if target == nil || target.IsDead {
			continue
		}
		if len(e.ExecuteDispelLocked(target, 1, 1)) == 0 {
			continue
		}
		e.applyStateWithResistGateLocked(actor, target, skillsBatch05CorrosionState, 0, 1, stateApplyOptions{
			ItemShowID:       skillsBatch05CorrosionShow,
			Cause:            "batch05:15105298:corrosion:resist",
			Ordinal:          uint16(target.Position),
			Label:            "batch05:15105298:corrosion",
			LegacyHostile:    true,
			QueueResistFloat: true,
		})
	}
}

func skillsBatch05BuffItemShow(stateID int32) int32 {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	st, ok := mgr.GetBuffState(stateID)
	if !ok || st == nil {
		return 0
	}
	return st.ItemShow
}
