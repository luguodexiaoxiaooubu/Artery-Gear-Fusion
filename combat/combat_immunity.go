package combat

import "server/config"

// namedSkillImmunityRule describes a skill/passive that grants 100% immunity
// against specific BuffstateData.bsInfluence categories (when passives are active).
type namedSkillImmunityRule struct {
	SkillID    int32
	Influences map[int32]bool
}

// namedSkillImmunityTable centralizes all fixed-ID skill/passive named status immunities
// verified against SkilloverviewData_Xls and I18nData_Xls (excluding 15016902, which parses
// its exact level text via passive_15016902_t103.go).
var namedSkillImmunityTable = map[int32]namedSkillImmunityRule{
	// 15405202 黑灵之心「医护中心·S」: 被动能力：自身不会陷入眩晕和技能干扰状态。
	15405202: {
		SkillID: 15405202,
		Influences: map[int32]bool{
			BuffInfluenceStun:      true, // 5102 眩晕
			BuffInfluenceSkillLock: true, // 5103 技能干扰
		},
	},
	// 15109802 仿天刃风格傀儡「武备」: 自身不受攻击力下降、防御力下降和速度下降影响。
	15109802: {
		SkillID: 15109802,
		Influences: map[int32]bool{
			101: true, // 攻击力下降
			102: true, // 防御力下降
			109: true, // 速度下降
		},
	},
	// 15102606 75层精英-双刀机娘「团体战」: 免疫命中率下降状态。
	15102606: {
		SkillID: 15102606,
		Influences: map[int32]bool{
			114: true, // 命中率下降
		},
	},
	// 15901408 伪造盛宴-编织者「生产程序」: 不受命中率下降状态影响。
	15901408: {
		SkillID: 15901408,
		Influences: map[int32]bool{
			114: true, // 命中率下降
		},
	},
	// 15980342 / 15980344 / 15980345 新讨伐人马「冲锋」: 免疫速度下降效果。
	15980342: {
		SkillID: 15980342,
		Influences: map[int32]bool{
			109: true, // 速度下降
		},
	},
	15980344: {
		SkillID: 15980344,
		Influences: map[int32]bool{
			109: true, // 速度下降
		},
	},
	15980345: {
		SkillID: 15980345,
		Influences: map[int32]bool{
			109: true, // 速度下降
		},
	},
	// 15013802 / 15013804 异旅苍响·缘 S2 / 觉醒 S2「凝魄」: 不再受到〈速度下降〉和〈速度大幅下降〉状态的影响。
	15013802: {
		SkillID: 15013802,
		Influences: map[int32]bool{
			109: true, // 速度下降 / 速度大幅下降
		},
	},
	15013804: {
		SkillID: 15013804,
		Influences: map[int32]bool{
			109: true, // 速度下降 / 速度大幅下降
		},
	},
}

func namedSkillImmunityBlocksForState(f *CombatFighter, influence, stateID int32) bool {
	if f == nil || influence == 0 {
		return false
	}
	for _, sk := range f.Skills {
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		// 15013802/15013804 免疫外部 109 减速，但不得屏蔽自身〈七障尽破〉(50138230)。
		if (sk.OverviewID == 15013802 || sk.OverviewID == 15013804) && stateID == 50138230 {
			continue
		}
		if rule, ok := namedSkillImmunityTable[sk.OverviewID]; ok && rule.Influences[influence] {
			return true
		}
	}
	return false
}

func namedSkillImmunityBlocksForIDs(f *CombatFighter, influence int32, skillIDs ...int32) bool {
	if f == nil || influence == 0 || len(skillIDs) == 0 {
		return false
	}
	for _, id := range skillIDs {
		rule, ok := namedSkillImmunityTable[id]
		if !ok || !rule.Influences[influence] {
			continue
		}
		for _, sk := range f.Skills {
			if sk != nil && sk.OverviewID == id && sk.SkillLevel > 0 {
				return true
			}
		}
	}
	return false
}

// fighterHasPassiveLockLocked reports whether f currently suffers from 5114
// (被动干扰 / 时序封锁), which suppresses passive-granted named immunities.
func (e *CombatEngine) fighterHasPassiveLockLocked(f *CombatFighter) bool {
	if e == nil || f == nil {
		return false
	}
	_, locked := e.buffStateInfluenceLocked(f, func(inf int32) bool {
		return inf == BuffInfluenceBanNewBuff
	})
	return locked
}

func (e *CombatEngine) queueImmunityFloatLocked(f *CombatFighter) {
	if e == nil || f == nil {
		return
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     string(f.Side),
		Pos:      f.Position,
		EffectID: PseudoBuffEffectImmunity,
	})
}

// blocksBuffByImmunityLocked is the unified buff-application immunity gate:
//   - Innate EnemyData.resist (f.InnateResist) is always active and is NOT disabled
//     by passivesDisabled or 5114.
//   - Passive/skill-granted named immunities (15016902 + namedSkillImmunityTable)
//     are suppressed when passivesDisabled or 5114 (被动干扰) is active.
func (e *CombatEngine) blocksBuffByImmunityLocked(f *CombatFighter, newDef *config.BuffStateConfig, stateID int32) bool {
	if f == nil || newDef == nil {
		return false
	}
	if f.InnateResist.BlocksBuffStateConfig(newDef) {
		return true
	}
	if e != nil && (e.passivesDisabled || e.fighterHasPassiveLockLocked(f)) {
		return false
	}
	if t103NamedImmuneBlocks(f, newDef.Influence, stateID) {
		return true
	}
	return namedSkillImmunityBlocksForState(f, newDef.Influence, stateID)
}

// fighterHasImmunityBuff reports whether f currently holds an active Immunity buff
// (bsInfluence = 5003, HelpData 100201 desc10: "不会被新产生的减益状态及效果影响").
func fighterHasImmunityBuff(f *CombatFighter) bool {
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if b.StateID == BuffInfluenceImmunity || b.StateID == SuitBuffImmuneState {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && IsImmunityInfluence(st.Influence) {
				return true
			}
		}
	}
	return false
}

// fighterImmuneToGaugeReduceLocked reports whether f is 100% immune to external
// action-gauge reduction (EnemyData.resist contains '1', active 5003 Immunity buff,
// or 15002702 Lv6 100% passive).
func (e *CombatEngine) fighterImmuneToGaugeReduceLocked(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	if f.InnateResist.ImmuneGaugeReduce() || fighterHasImmunityBuff(f) {
		return true
	}
	if e == nil || (!e.passivesDisabled && !e.fighterHasPassiveLockLocked(f)) {
		if sk := t12SkillByOverview(f, t114WeakenKBID); sk != nil {
			if pct, ok := t114MatchInt(t114WeakenKBID, sk.SkillLevel, reT114WeakenKB); ok && pct >= 100 {
				return true
			}
		}
	}
	return false
}

// fighterImmuneToCooldownExtend reports whether f is immune to external cooldown
// extension (EnemyData.resist contains '2' or active 5003 Immunity buff).
func fighterImmuneToCooldownExtend(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	return f.InnateResist.ImmuneCooldownExtend() || fighterHasImmunityBuff(f)
}

func (e *CombatEngine) fighterImmuneToCooldownExtendLocked(f *CombatFighter) bool {
	return fighterImmuneToCooldownExtend(f)
}
