package combat

// 挑衅（taunt）语义实现（t250）。
//
// 配表事实：BuffstateData 中 bsInfluence==5107 共 80+ 行（50000211-50000220、
// 50999010/50999043、50012310-15、50183310…），全部 buffItemShow=50999607、
// bsIcon=debuff_taunt，且**没有任何属性 Mods**；ItemshowData 50999607 描述逐字为
// 「轮到自身进行行动时，强制使用基本技能攻击该状态的添加者」。
//
// t250 之前这些状态在 applyActiveSkillBuffsLocked 的无 Mods 门禁处被
// 「主动BUFF缺口」跳过（server/logs/server_traffic.log:213 实测），于是技能描述
// 与实战行为不符。本文件补上两件事：
//  1) 让 5107 通过语义型门禁（semanticOnlyStateAllowed）；
//  2) 提供「取施加者」查询，并在 executeSkillInternal 里强制改写为普攻+指定目标。

import "server/config"

// BuffInfluenceTaunt 挑衅的 bsInfluence 取值。
const BuffInfluenceTaunt int32 = 5107

// BuffInfluenceStealth 隐匿的 bsInfluence 取值（5005）。
const BuffInfluenceStealth int32 = 5005

// BuffInfluenceLimitedInvincible 限次无敌的 bsInfluence 取值（5051，buffItemShow=50999506）。
const BuffInfluenceLimitedInvincible int32 = 5051

// BuffInfluenceProtect 保护/援护的 bsInfluence 取值（5053，buffItemShow=50999507）。
const BuffInfluenceProtect int32 = 5053

// isSemanticOnlyInfluenceAllowed 逐项放行拥有真实 Influence 与当前已有消费点的无 Mods 语义状态（t38）。
// 严禁简单对所有无 Mods 状态 fail-open：未知语义类别必须返回 false，由上层记录为「主动BUFF缺口」日志。
func isSemanticOnlyInfluenceAllowed(inf int32) bool {
	switch inf {
	case BuffInfluenceTaunt, // 5107: 挑衅 (tauntSourceLocked 强制普攻目标)
		BuffInfluenceTauntAreaAll,      // 5010: 全体挑衅 (t17，同 tauntSourceLocked)
		BuffInfluenceTauntAreaGroup,    // 5061: 全体挑衅 (t17，同 tauntSourceLocked)
		BuffInfluenceGuard,             // 5060: 援护 (t17，guardShareDamageLocked 分担)
		BuffInfluenceProtect,           // 5053: 保护/援护 (IsGuardInfluence / t85ShareDamageLocked)
		buffStateInfluenceUnweakness,   // 5009: 无懈 (fighterIgnoresElementBeats 不受属性克制影响)
		BuffInfluenceGuaranteedDodge52, // 5052: 必定闪避 (IsGuaranteedDodgeInfluence / consumeGuaranteedDodgeLocked)
		BuffInfluenceGuaranteedDodge54, // 5054: 必定闪避 (IsGuaranteedDodgeInfluence / consumeGuaranteedDodgeLocked)
		// 注意：严禁把 5051 (BuffInfluenceLimitedInvincible 限次无敌, 如 40500001) 加入此处通配放行——
		// 限次无敌依赖显式 Uses 次数，ActiveBuffSpec 不携带次数，必须保持 fail-closed 由专属技能路径显式施加
		// (见 TestSkill15405104NoActiveBuffGapAndConditionalInvincible / TestSevenClosedActiveBuffGapsAndStrictFailClosedBoundaries)。
		BuffInfluenceElementReduceFire,    // 20: 热熔减伤 (t17，伤害结算乘区)
		BuffInfluenceElementReduceCrystal, // 21: 苍晶减伤 (t17)
		BuffInfluenceElementReduceThunder, // 22: 电磁减伤 (t17)
		BuffInfluenceActionBarFreeze,      // 5112: 行动条无法自然增加 (t17，AdvanceTimeline)
		BuffInfluenceBanNewBuff,           // 5114: 无法添加新的增益状态 (t17，施加门)
		// t9/K5：5116（50412210）与 5115 同族，门控本来就已经实现
		// （IsVoidExtraTurnInfluence → queueExtraTurnLocked），旧注释「配表里没有任何
		// 技能引用该状态」已被配表否证：15401202 + 15401211..15401214 共 5 技能 /
		// 30 个技能等级对以 100% 落子 50412210（t3 AXES：states=50412210、drop=1）。
		// 按 Influence 族放行即可，不改 SemanticOnlyActiveStates 的按 id 白名单。
		BuffInfluenceVoidExtraTurn,   // 5116: 无效追加回合效果（与 5115 同门控）
		BuffInfluenceStun,            // 5102: 眩晕 (IsFighterStunned 拦截行动)
		BuffInfluenceDowntime,        // 5101: 宕机 (IsFighterStunned 拦截行动)
		BuffInfluenceSkillLock,       // 5103: 技能干扰 (fighterHasSkillLock 仅限普攻)
		BuffInfluenceChain,           // 5109: 束缚 (fighterHasChainLock 拦截推拉条)
		BuffInfluenceImmunity,        // 5003: 免疫 (applyBuffLocked 拦截减益挂载)
		BuffInfluenceBanIncrease,     // 5105: 不可强化 (applyBuffLocked 拦截增益挂载)
		BuffInfluenceBanHeal,         // 5106: 禁疗 (IsFighterBanHeal 拦截治疗恢复)
		BuffInfluenceMark,            // 5104: 标记 (special_skills / 伤害结算增伤)
		BuffInfluenceImmortal,        // 5004: 不屈 (resolveFatalOutcomeLocked 1HP锁血)
		BuffInfluenceInvincible,      // 5001: 无敌 (伤害结算免疫)
		BuffInfluenceFirstAid,        // 5002: 急救 (resolveFatalOutcomeLocked 30%复活)
		BuffInfluenceStealth,         // 5005: 隐匿 (选招与承伤判定)
		BuffInfluenceEmpathy,         // 5108: 共感领域 (t35，反噬在 buff_query.go applyEmpathyReflectLocked)
		BuffInfluenceForbidExtraTurn, // 5115: 禁制结界 (FighterForbidsExtraTurn 拦截追加回合)
		BuffInfluenceHarpCurse:       // 5998: 竖琴师的诅咒 (skills_full_mod_part04 / boundary_f7f8_t35 触发消费)
		return true
	default:
		return false
	}
}

const BuffInfluenceHarpCurse int32 = 5998

// BuffInfluenceReviveBan 复归禁止的 bsInfluence 取值（5007，消费点：revive_patch_t42.go / buff_tick.go / battle_start_t311.go）。
const BuffInfluenceReviveBan int32 = 5007

// semanticOnlyStateAllowed 判断「无属性 Mods」的状态是否允许落子（t38）。
//
// 允许的条件：命中 SemanticOnlyActiveStates 白名单，或该状态属于
// 上述通过实测核验、具有真实服务端行为消费点的语义类别。
// 其余无 Mods 状态继续按缺口跳过并打日志——
// 既防范空状态，又保证有机制支撑的状态正常挂载。
func semanticOnlyStateAllowed(stateID int32) bool {
	if SemanticOnlyActiveStates[stateID] {
		return true
	}
	if isSemanticOnlyInfluenceAllowed(stateID) {
		return true
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	if ids := cachedBuffStateIDsForItemShow(mgr, stateID); len(ids) > 0 {
		for _, id := range ids {
			if st, ok := cachedBuffStateConfig(mgr, id); ok && isSemanticOnlyInfluenceAllowed(st.Influence) {
				return true
			}
		}
	}
	st, ok := cachedBuffStateConfig(mgr, stateID)
	if ok && st != nil {
		// t16(H8/H9)：式神融合族（bsInfluence=1004，Itemshow type=18「专属/形态」类）。
		// 该类状态无属性 Mods，且原文明确「该状态不会被视为增益状态」(I18n Itemshow_description_50191310)，
		// 旧白名单按 influence 逐项放行时漏了 1004 ⇒ 15019103 的 Desc2 第三项 50191310 落子被跳过
		// （t68 REPORT §B3/D3 实测：spec 已落地、行为层不可达）。
		// 只放行**有真实展示载体**（buffItemShow!=0）的 1004 行：全表 1004 共 24 行、多为 buffItemShow=0，
		// 不能整类 fail-open。
		if st.Influence == buffInfluenceFusionForm && st.ItemShow != 0 {
			return true
		}
		// t29：受伤减轻族（buffItemShow==50999511，如 40502124）无属性 Mods，但有真实
		// 服务端消费点（engine_skill.go 命中减伤 ×0.8、DOT/HOT 逐跳减伤），过去被这里的
		// 「无 Mods 跳过」拦掉 ⇒ spec 已落地、状态从未挂上、消费者永远不触发。
		// 只按展示载体放行这一族（20001 是反射+减伤混合大类，不能整类 fail-open）。
		if st.ItemShow == buffItemShowDamageReduction || st.ItemShow == BuffItemShowDefPierce || st.ItemShow == supportItemBurnReset || st.ItemShow == supportItemElecInfect {
			return true
		}
		// 复归禁止（bsInfluence=5007，仅放行具备真实展示载体 50999805/50999855 的 5 行，不放行无展示占位行）：
		// 消费点已在 revive_patch_t42.go / buff_tick.go / skills_full_mod_part03.go / battle_start_t311.go 闭环。
		if st.Influence == BuffInfluenceReviveBan && (st.ItemShow == 50999805 || st.ItemShow == 50999855) {
			return true
		}
		// 隐匿跨族兼容（CFG-P1-04）：超猫球 58 的 7 行隐匿（250605810..250605816）配表为
		// bsInfluence=1013 + buffItemShow=50999505 (bsIcon=buff_hidden)，仅按 isStealthBuffStateConfig 放行，
		// 严禁把 1013 其余反击/被动占位行一并 fail-open。
		if isStealthBuffStateConfig(st) {
			return true
		}
		// 武装过热（t79：50166320/21/22，buffItemShow=50999612，消费点 skills.go:882 fighterHasOverheat）：
		// 严禁按 bsInfluence==5113 整桶放行（同桶 50999034 为 buffItemShow=50999606 禁疗占位行）。
		if overheatExplicitStates[stateID] || st.ItemShow == overheatItemShow {
			return true
		}
		// t67/B1：防卫蜘蛛菲蒂 15001603「防卫模式」展示态 50016330（bsType=0, bsInfluence=20001, buffItemShow=50016310）。
		// 无数值 Mods，由 t67OpenDefenseLocked 独占挂载永久态（Duration=0）并由 t67 减伤/耗能与 part01Complex(15001607/08) 消费。
		// 仅精确放行 50016330，严禁整桶放行 bsInfluence==20001。
		if stateID == T67GuardDisplayStateID {
			return true
		}
	}
	return ok && st != nil && isSemanticOnlyInfluenceAllowed(st.Influence)
}

// buffInfluenceFusionForm 式神融合族的 bsInfluence 取值（1004）。
// 依据：BuffstateData 50191310 = 式神融合（I18n buffstate_text_50191310 / Itemshow_name_50191310），
// bsInfluence=1004、buffItemShow=50191310、Itemshow type=18（device_lua ItemshowData_Xls_1.lua:52）。
const buffInfluenceFusionForm int32 = 1004

// isForcedAttackState 判断状态是否属于「强制使用基本技能攻击该状态的添加者」族（t17）：
//   - 5107 挑衅（80+ 行）；
//   - 5010（1 行）/ 5061（7 行）全体挑衅，文案「使全体敌方目标只能攻击自己」；
//   - influence 0 / 5108 空间里同样挂 buffItemShow=50999607 的两行（50999011/50999012），
//     文案与 5107 逐字相同 —— 因此按展示载体命中，不按 stateID 硬编码；0 空间另外
//     50 行是「怪力」类属性载体或无展示载体，不会命中。
func isForcedAttackState(st *config.BuffStateConfig) bool {
	if st == nil {
		return false
	}
	// 50999510 attracts attacks to its holder. It does not control the holder
	// or require a source fighter, unlike source-based 50999607 taunt.
	if st.ItemShow == attractFireItemShow {
		return false
	}
	if IsTauntFamilyInfluence(st.Influence) {
		return true
	}
	if st.Influence != 0 && st.Influence != 5108 {
		return false
	}
	return st.ItemShow == BuffItemShowForcedAttack
}

// tauntSourceLocked 返回目标身上挑衅状态的最新施加者（必须存活）。
//
// 多个施加者叠加时取遍历顺序中的最后一个——Buff 列表按施加顺序 append，
// 同名状态刷新会改写来源坐标，所以「最后一个」= 最近一次施加者。
// 来源坐标缺失（老存档/外部通用入口）时跳过，让调用方回退到正常选招。
// 调用方必须已持有 e.mu。
func (e *CombatEngine) tauntSourceLocked(f *CombatFighter) *CombatFighter {
	if e == nil || f == nil || len(f.Buffs) == 0 {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	var taunter *CombatFighter
	for _, b := range f.Buffs {
		// Expired finite statuses are removed by tickFighterBuffsLocked.
		// Duration<=0 denotes a permanent status; it still controls a turn.
		if b == nil {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || !isForcedAttackState(st) {
			continue
		}
		if b.SourceSide == "" || b.SourcePos == 0 {
			continue
		}
		src := e.fighterLocked(b.SourceSide, b.SourcePos)
		if src == nil || src.IsDead {
			continue
		}
		taunter = src
	}
	return taunter
}
