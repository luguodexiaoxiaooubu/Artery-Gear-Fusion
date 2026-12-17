package combat

// part04 全技能家族实装入口（t6）。
//
// 主责：docs/analysis/all_skill_framework_survey_20261114/inventory/partitions/part04/entries.csv
// （overview 721 / 兼容等级 2015 格 / 主责条目 2099，家族按 id//100 同区）。
// 冻结接口见 docs/design/skill_framework_20261114/ALL_SKILLS_INTERFACE.md：
// 仅提供 SkillAllPart04Rules 纯规则查询并做静态登记，不自建战斗状态，
// 不调用完整旧请求执行器。费用唯一 Commit、收益有序 operation、重放先于
// 副作用、首包冻结与 6018/6019 通道保持均由共享层保证，本区不另起炉灶。
func init() {
	SkillAllRegisterPartition("part04", SkillAllPart04Rules)
}

// SkillAllPart04Rules 是 part04 分区的唯一规则入口。
//
// 签名履行冻结契约：精确 (namespace, overview, level) 纯查询；输入是静态
// 技能拷贝，不读战内 HP/CP/BUFF，不初始化随机数，不产生副作用。
// 同一精确键重复调用返回同一规则（同样输入同样输出；见测试 TestSkillAllPart04Deterministic）。
//
// 拥有（返回 true）的只是经本任务逐项验证、可由 typed operation 承载的
// 主动状态及个别独立已核实效果；其余（基础伤害/治疗、护盾数值、费用/CD/追击/被动挂载/
// 纯表现/悬空缺行）返回 false 并在 ALL_SKILLS_PART04.md 逐项登记现有生产
// 消费者或缺证结论。返回 false 不等于已完成，不得据此宣称全区闭环。
func SkillAllPart04Rules(key SkillFWSkillKey, sk CombatSkill) (SkillAllRule, bool) {
	// 双空间：玩家授予走 skilloverview，敌方授予（Enemy.admissionSkill，
	// 本区 338 个 enemy 授予 + 4 个双授予）走 enemy。规则内容只描述技能本身，
	// 不自造授予：注册只在已有 BuildAGSkills/BuildEnemySkills 授予编译时发生。
	if key.Space != SkillFWSpaceSkillOverview && key.Space != SkillFWSpaceEnemy {
		return SkillAllRule{}, false
	}
	if key.ID == 15006782 && key.Level == 1 && sk.IsPassive {
		// 守护者「自身受击时，推进自身行动条5%」。受击含回避、零伤，
		// 但治疗等非攻击事件不得触发；原表仅存在 L1。
		return SkillAllRule{Effects: []SkillAllEffect{{
			Source: SkillFWSourceRef{
				Kind: SkillFWSrcI18nExact, Path: "i18n:SkilloverviewData_Xls.json:15006782 lv1 Skilloverview_lv1Desc_15006782:自身受击时，推进自身行动条5%",
				Hash: "unknown", Version: "client_dump/configs_lua/I18nData_Xls.lua", ModifiedStatus: "unknown",
				AdoptedInterpretation: "自身受击时，推进自身行动条5%", State: SkillFWEvVerified,
			},
			Phase: "event", Event: "hit", OwnerRole: "target", Audience: "self",
			Condition: SkillAllCondition{Subject: "self", Kind: "attack"},
			Chance:    1000, Action: SkillFWOpGauge, Value: SkillAllValue{Basis: "flat", Numerator: 50, Denominator: 1},
		}}}, true
	}
	rule, ok := skillAllPart04RuleFor(key.ID, key.Level, &sk)
	if ok && key.ID == 15009704 && len(rule.Effects) > 0 {
		// B-P0-08：15009704「百武轰箭」的〈攻击力下降〉(40901302) 原文仅在击杀目标时对全体敌方生效
		// （I18nData_Xls.lua:27018），已由 t114KillNamedLocked 独占；此处剔除无条件 selected 施加条，
		// 保留自挂〈隐匿〉(50000180)。
		filtered := make([]SkillAllEffect, 0, len(rule.Effects))
		for _, eff := range rule.Effects {
			if eff.Action == SkillFWOpApplyStatus && eff.StateID == 40901302 && eff.Audience == "selected" {
				continue
			}
			filtered = append(filtered, eff)
		}
		rule.Effects = filtered
		ok = len(rule.Effects) > 0
	}
	if gauge, gaugeOK := skillAllPart04GaugeBatchRuleFor(key.ID, key.Level); gaugeOK && !sk.IsPassive {
		duplicate := false
		for _, effect := range rule.Effects {
			if effect.Action == SkillFWOpGauge && effect.Audience == gauge.Audience &&
				effect.Value == gauge.Value && effect.Phase == gauge.Phase {
				duplicate = true
				break
			}
		}
		if !duplicate {
			rule.Effects = append(rule.Effects, gauge)
		}
		ok = true
	}
	if ((key.ID == 15003104 && key.Level >= 1 && key.Level <= 7) || (key.ID == 15003183 && key.Level == 1)) && (key.Space == SkillFWSpaceSkillOverview || key.Level == 1) && !sk.IsPassive {
		// 音速索尼娅 S3 觉醒 / 周 BOSS 版：保留 part04 自加速状态规则，并收编原 wave2 电击引爆子句。
		clause := "对目标造成〈电击引爆〉效果"
		if key.ID == 15003183 {
			clause = "对目标造成电击引爆效果"
		}
		rule.Effects = append(rule.Effects, SkillAllEffect{
			Source: SkillFWSourceRef{
				Kind:                  SkillFWSrcI18nExact,
				Path:                  "i18n:SkilloverviewData_Xls.json:" + itoa32(key.ID) + " lv" + itoa32(key.Level) + " Skilloverview_lv" + itoa32(key.Level) + "Desc_" + itoa32(key.ID) + ":" + clause,
				Hash:                  "unknown",
				Version:               "work/device_lua_all I18n exact key index 2026-11-14",
				ModifiedStatus:        "unknown",
				AdoptedInterpretation: clause,
				State:                 SkillFWEvVerified,
			},
			Phase:        "after-state",
			Audience:     "enemies",
			Condition:    SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:       1000,
			Action:       SkillFWOpDetonate,
			DetonateKind: "shock",
			Count:        -1,
			Value:        SkillAllValue{Basis: "flat", Numerator: 1000, Denominator: 1},
		})
		ok = true
	}
	if (key.ID == 15106902 || key.ID == 15106904) && key.Level == 1 && !sk.IsPassive {
		// 蓝侦察猫球 S2：part04 已收编〈速度下降〉（经 part04AdjustDesc2Specs 校准为 100% 持续 2 回合），
		// 补充未命中/偏斜门控并同键收编 15% 追加回合（避免与 batch_b 重复认领）。
		for i := range rule.Effects {
			if rule.Effects[i].Action == SkillFWOpApplyStatus && rule.Effects[i].Debuff {
				rule.Effects[i].Condition = SkillAllCondition{Subject: "target", Kind: "not-deflected-or-dodged"}
			}
		}
		clause := "有15%概率使自身获得追加回合"
		if key.ID == 15106904 {
			clause = "有15%概率为自身追加回合"
		}
		rule.Effects = append(rule.Effects, SkillAllEffect{
			Source: SkillFWSourceRef{
				Kind:                  SkillFWSrcI18nExact,
				Path:                  "i18n:SkilloverviewData_Xls.json:" + itoa32(key.ID) + " lv1 Skilloverview_lv1Desc_" + itoa32(key.ID) + ":" + clause,
				Hash:                  "unknown",
				Version:               "work/device_lua_all I18n exact key index 2026-11-14",
				ModifiedStatus:        "unknown",
				AdoptedInterpretation: clause,
				State:                 SkillFWEvVerified,
			},
			Phase:     "after-action",
			Audience:  "self",
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    150,
			Action:    SkillFWOpExtraTurn,
			Count:     1,
		})
		ok = true
	}
	if (key.ID == 15021703 || key.ID == 15021705 || key.ID == 15021706) && key.Level >= 1 && key.Level <= 6 && !sk.IsPassive {
		// 至暗骑士维多利亚（含 RANK3/5 变体 15021705/15021706）：原文的驱散先于伤害；保留同键既有状态规则。
		clause := "使用该技能前，解除全体敌方目标1个增益状态"
		idStr := itoa32(key.ID)
		dispel := SkillAllEffect{
			Source: SkillFWSourceRef{
				Kind: SkillFWSrcI18nExact,
				Path: "i18n:SkilloverviewData_Xls.json:" + idStr + " lv" + itoa32(key.Level) + " Skilloverview_lv" + itoa32(key.Level) + "Desc_" + idStr + ":" + clause,
				Hash: "unknown", Version: "work/device_lua_all I18n exact key index 2026-11-14 (survey03 SOURCE_MANIFEST)", ModifiedStatus: "unknown",
				AdoptedInterpretation: clause, State: SkillFWEvVerified,
			},
			Phase: "before-hit", Audience: "enemies",
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    1000, Action: SkillFWOpDispel, Count: 1,
		}
		rule.Effects = append([]SkillAllEffect{dispel}, rule.Effects...)
		return rule, true
	}
	return rule, ok
}
