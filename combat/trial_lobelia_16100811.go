package combat

import "server/config"

// 16100811（流星之泪）剧情体验战姬 10010042（天青之翼洛贝莉亚）专用规则。
//
// 作用域严格限定在剧情专行技能 15004281/15004282/15004283（正体 10000042 的
// 15004201..15004204 零改动）。依据：
//   - ArmorgirlData_Xls[10010042].baseSC = 9
//   - CombatconditionData_Xls[15004283] = "自身计数器为9点时"
//   - I18n Skilloverview_lv1Desc_15004283：无视命中状态施加〈速度下降〉〈攻击力下降〉
//     〈命中率下降〉2 回合，之后对全体敌方造成伤害；第九次行动后替换使用天基武器
//     （11004284 / 13004284），对全体敌方造成伤害，命中时必定暴击，贯穿目标全部防御。
//   - BuffstateData_Xls[50042803]：bsType=2, bsInfluence=20001, buffItemShow=0（隐藏计数标记，
//     不得作为减益挂给敌方）。
//   - FailedcontentData_Xls[23081101] Words="兄弟，这都打不过？？"，以及用户核对原视频结论
//     「都是一招秒」（配表无原版服务端技能伤害倍率列）。按最肉敌方 20160016（HP 27558、
//     DEF 1036、mitigation=0.3255）及 100004202 面板 ATK 3082、CritMul 2.205 标定：
//   - S1 15004281：30.0× ATK（非暴击 ~30,097，暴击 ~66,365）
//   - S2 15004282：32.0× ATK（非暴击 ~32,104，暴击 ~70,790）
//   - S3 15004283 常规 11004283：35.0× ATK（非暴击 ~35,114，暴击 ~77,426）
//   - S3 15004283 天基武器 11004284：15.0× ATK + 100% 贯防 + 必暴（~101,937）
const (
	lobeliaStoryAgID             int32 = 10010042
	lobeliaStoryS1ID             int32 = 15004281
	lobeliaStoryS2ID             int32 = 15004282
	lobeliaStoryS3ID             int32 = 15004283
	lobeliaStoryS3NormalSumID    int32 = 11004283
	lobeliaStoryS3OrbitalSumID   int32 = 11004284
	lobeliaStoryCounterStateID   int32 = 50042803
	lobeliaStoryOrbitalThreshold int32 = 9

	lobeliaStoryS1PowerMul      float64 = 30.0
	lobeliaStoryS2PowerMul      float64 = 32.0
	lobeliaStoryS3PowerMul      float64 = 35.0
	lobeliaStoryOrbitalPowerMul float64 = 15.0
)

func init() {
	RegisterSkillFullModifierPartition("PART01", map[int32]SkillFullModifierRule{
		lobeliaStoryS1ID: {
			OverridePower: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ float64) (float64, float64, bool) {
				if actor == nil || actor.ID != lobeliaStoryAgID {
					return 0, 0, false
				}
				return float64(actor.EffectiveAtk()), lobeliaStoryS1PowerMul, true
			},
		},
		lobeliaStoryS2ID: {
			OverridePower: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ float64) (float64, float64, bool) {
				if actor == nil || actor.ID != lobeliaStoryAgID {
					return 0, 0, false
				}
				return float64(actor.EffectiveAtk()), lobeliaStoryS2PowerMul, true
			},
		},
		lobeliaStoryS3ID: {
			DefPierce: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) float64 {
				if e.lobeliaStoryOrbitalActiveLocked(actor) {
					return 1.0
				}
				return 0
			},
			OverridePower: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ float64) (float64, float64, bool) {
				if actor == nil || actor.ID != lobeliaStoryAgID {
					return 0, 0, false
				}
				if e.lobeliaStoryOrbitalActiveLocked(actor) {
					return float64(actor.EffectiveAtk()), lobeliaStoryOrbitalPowerMul, true
				}
				return float64(actor.EffectiveAtk()), lobeliaStoryS3PowerMul, true
			},
		},
	})
}

func isLobeliaStoryCounterPassive(ovID, stateID int32) bool {
	return ovID == lobeliaStoryS3ID && stateID == lobeliaStoryCounterStateID
}

func fighterHasLobeliaStoryS3(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID == lobeliaStoryS3ID {
			return true
		}
	}
	return false
}

func (e *CombatEngine) lobeliaStoryActionCountLocked(actor *CombatFighter) int32 {
	if e == nil || actor == nil {
		return 0
	}
	st := e.heroAuditState.Load()
	if st == nil {
		return 0
	}
	return st.lobeliaStoryActions[actor.skillFWActor]
}

func (e *CombatEngine) lobeliaStoryOrbitalActiveLocked(actor *CombatFighter) bool {
	return e.lobeliaStoryActionCountLocked(actor) >= lobeliaStoryOrbitalThreshold
}

func (e *CombatEngine) recordLobeliaStoryActionLocked(actor *CombatFighter, isExtraAction bool) {
	if e == nil || actor == nil || isExtraAction || e.executingCounter {
		return
	}
	if !fighterHasLobeliaStoryS3(actor) {
		return
	}
	st := e.heroAuditStateLocked()
	if st == nil {
		return
	}
	st.lobeliaStoryActions[actor.skillFWActor]++
}

func (e *CombatEngine) lobeliaStoryS3BranchLocked(actor *CombatFighter, sk *CombatSkill) (branch config.ResolvedSkillBranch, orbital bool, ok bool) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != lobeliaStoryS3ID {
		return config.ResolvedSkillBranch{}, false, false
	}
	wantSum := lobeliaStoryS3NormalSumID
	if e.lobeliaStoryOrbitalActiveLocked(actor) {
		wantSum = lobeliaStoryS3OrbitalSumID
		orbital = true
	}
	for _, br := range sk.SumBranches {
		if br.SumID == wantSum && br.BranchID > 0 && len(br.Rates) > 0 {
			return br, orbital, true
		}
	}
	return config.ResolvedSkillBranch{}, orbital, false
}

// lobeliaStoryRewriteS3Effects 将 15004283 的三条减益由 embedded 表的 after-hit 改为 before-hit
// （对齐原文「无视命中状态对目标造成……状态，持续 2 回合，之后对全体敌方目标造成伤害」）。
func lobeliaStoryRewriteS3Effects(effs []SkillAllEffect) []SkillAllEffect {
	if len(effs) == 0 {
		return effs
	}
	out := make([]SkillAllEffect, len(effs))
	copy(out, effs)
	for i := range out {
		if out[i].Action == SkillFWOpApplyStatus && out[i].Phase == "after-hit" &&
			(out[i].StateID == 50000049 || out[i].StateID == 40901302 || out[i].StateID == 50000065) {
			out[i].Phase = "before-hit"
		}
	}
	return out
}
