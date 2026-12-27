package combat

import "server/config"

// 技能 → BUFF 状态装配（t52 / 批次B-P2，t6 修正）
//
// 真源：SkilloverviewData_Xls.lvNPassive = []BuffstateData id。
//   - 该列是配表中**唯一**的「技能 → BUFF 状态」结构化映射；
//     全部唯一 id 均命中 BuffstateData_Xls（全表实测 1454 个），
//     主动技能的段内 buff 没有任何配表列（SkillsumData / SkillbranchData /
//     SkillshowData 逐表核查：SkillshowData.additionEffect 是 700xxxx 段的
//     CombateffectData 表现特效，不是 BUFF 状态）。
//   - 等级语义与 Level()/CD() 一致：取 <= 当前技能等级的最近一档。
//
// 【t6 纠正的语义错误】t52 把**所有**技能槽的 lvNPassive 一律在战斗构建期挂成
// 永久 buff（Duration=0），包括 isPassive=0 的主动技能。配表实测 1364 行技能中
// 1101 行是主动（isPassive=0），其中 241 行带 lvNPassive 载荷 —— 这些载荷的语义是
// 「技能释放时施加」（配表把它们挂在技能上，与被动同列但技能类型不同），
// 构建期常驻既不合法也看不到效果。t6 起拆成两条路径：
//   1. 构建期：只挂 isPassive=1 技能的载荷（attachPassivesForLocked），
//      持续回合 = 0（永久），换波重挂，语义不变；
//   2. 释放期：主动技能的载荷由 applySkillPassivesLocked 在段窗口内施加，
//      持续回合 = 该技能 lvNCD（技能可再用的回合间隔，配表中唯一可作时长
//      依据的真实字段；CD=0 的 13 行按 1 回合兜底）。
//
// 挂载时机：战斗构建期（NewCombatEngineFromSquad 之后），
// 以及每次换波 LoadBattle/AdvanceWave 清空 buff 之后重新挂载
// （ClearBuffs 会把 buff 全部摘掉，被动必须跟着回来）。
//
// 序章零变化：NewPrologueCombatEngine 不调用 AttachPassiveSkills（试用队
// CustommadeagData 没有 ArmorgirlData 的 skillInfo/passive 载荷），
// 因此序章的 showbufflist 仍是空列表，与 t48 之前逐字节一致。
//
// 数值（t12 纠正本段旧结论）：BuffstateData 自身确实只有 bsInfluence（语义行为枚举，
// t20 已论证不可按 id join）与 bsAddEffect/bsSustainEffect（表现特效），**没有属性数值列**；
// 但这不等于「被动没有数值载荷」——数值走的是另一条早已接通的链：
//   BuffstateData.buffItemShow → ItemshowData 描述文本
//   → config.BuffModifiersForState（config/buff_modifier.go:336，含 buffVerb 词表与刻度校准）
//   → BuffSpec.Mods（combat/buff.go:250，**BuffSpecFromConfig 已填**）
//   → 引擎修正层（EffectiveAtk/Def/Spd/Crit…，见 buff_query.go）。
// 因此本文件下面「Mods 为空」只应理解为：**该状态的描述文本里没有可解析的属性项**
// （纯行为标记，如「无法行动」「吸收伤害」），而不是「全部被动无属性效果」。
// 守护用例：combat/buff_modifier_internal_test.go 的 TestBuffSpecFromConfigCarriesMods
// （t7 前该函数只设 EffectID/SustainEffectID，Mods 恒空）。
// t5 A6 明确：Mods 空不得直接判被动无效；本段旧文曾是这种误判的源头，故改写。
//
// 装配本身保证：
//   1. buff 实例进入 Buffs，参与 HasBuff/TickBuffs/修正层接口；
//   2. 施加/持续特效按配表下发（EffectID/SustainEffectID）；
//   3. showbufflist 随 6014/6016/6018 下发，客户端画得出图标；
//   4. 段内施加的走 postbs（CombatStageDataBag 字段 11），客户端
//      CombatMainController.lua:1566-1568 在段播放时 DisplayBuffStateList，
//      图标按 bsIcon 载图、buffduration>0 显示剩余回合数。
// 旧文「数值缺口已登记在 PROGRESS.md（t52 偏差）」随上面的链路纠正一并作废：
// t12 起本文件的数值结论以上述 BuffSpecFromConfig→Mods 链为准。

// AttachPassiveSkills 按配表把施法者自身技能里的被动载荷挂成永久 buff。
// 幂等：同一 StateID 已存在则跳过（用 HasBuff 判定），因此换波重挂不会叠加。
// 返回本次真正新挂的数量（0 表示没有被动或无变化）。
func (e *CombatEngine) AttachPassiveSkills() int {
	if e == nil {
		return 0
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.attachPassiveSkillsLocked()
}

func (e *CombatEngine) attachPassiveSkillsLocked() int {
	if e.passivesDisabled {
		// 序章：试用队不装配被动（t52 序章零变化红线）。
		return 0
	}
	attached := 0
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f, ok := m[pos]
			if !ok || f == nil || f.IsDead {
				continue
			}
			attached += e.attachPassivesForLocked(f)
			// t103：赤鬼东云「内敛之鬼」是派生被动（不在 f.Buffs 里），换波清 buff 后
			// 必须在这里按当前技能表重算一次；没有该被动的单位会被显式清零。
			e.initCritPassivesLocked(f)
			// t103 / 15009302「最大生命值提高 N%」：装配后同步当前生命（同一比例），
			// 否则面板 MaxHP=10000 的单位会带着 HP=10000 对上 EffectiveMaxHP=12000 ⇒ 无故残血。
			t103SyncHPForMaxHP(f)
			// t114 G21b：15015511「自身反击率提升 N%」（Counter 万分比，常驻）。
			t114ApplyCounterPassiveLocked(f)
		}
	}
	e.calibSyncAllyMaxHPAurasLocked()
	e.calibApplyBattleStartShieldsLocked()
	return attached
}

// attachPassivesForLocked 把单个单位技能表里的**被动技能**载荷挂上（持锁调用）。
//
// t6：这里只处理 IsPassive=1 的技能。主动技能（IsPassive=0）的同一列载荷
// 语义是「释放时施加」，由 applySkillPassivesLocked 在段窗口内处理；
// 构建期挂载会把「打出技能才生效」变成「入场即永久生效」，既不对也画不出
// 图标（主动载荷 310 个 id 中 305 个 buffItemShow=0，被 isDisplayableBuffState 过滤）。
func (e *CombatEngine) attachPassivesForLocked(f *CombatFighter) int {
	if f == nil || len(f.Skills) == 0 {
		return 0
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sortInt32s(slots)

	attached := 0
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil || !sk.IsPassive || len(sk.Passives) == 0 {
			continue
		}
		for _, stateID := range sk.Passives {
			if stateID <= 0 || f.HasBuff(stateID) {
				continue
			}
			spec := BuffSpecFromConfig(stateID, 0) // Duration=0：永久（TickBuffs 不递减）
			if spec == nil {
				continue
			}
			spec.WithSourceAtkSnapshot(f.EffectiveAtk())
			spec.Label = "passive:" + itoa32(sk.OverviewID)
			if e.applyBuffLocked(f.Side, f.Position, spec) {
				attached++
			}
		}
	}
	// b06：主动技能里原文写「战斗开始时」的载荷（杰西 S2 专武族 15006811-14
	// 「获得被动效果：战斗开始时赋予自身〈保护〉状态，对全体己方战姬生效，持续 1 回合」）
	// 属入场即生效，与施放无关；IsPassive=0 进不了上面的分支，故在构建期单独挂载。
	attached += e.heroBatch06BattleStartPassivesLocked(f, slots)
	attached += e.hero150138BattleStartPassivesLocked(f, slots)
	return attached
}

// hero150138BattleStartPassivesLocked 战初为 15013802/15013804 持有者挂载〈七障尽破〉(50138230)。
func (e *CombatEngine) hero150138BattleStartPassivesLocked(f *CombatFighter, slots []int32) int {
	if e == nil || f == nil || f.IsDead {
		return 0
	}
	const stateID int32 = 50138230
	if f.HasBuff(stateID) {
		return 0
	}
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		if sk.OverviewID != 15013802 && sk.OverviewID != 15013804 {
			continue
		}
		spec := BuffSpecFromConfig(stateID, 0)
		if spec == nil {
			return 0
		}
		spec.WithSourceAtkSnapshot(f.EffectiveAtk())
		spec.Label = "passive:" + itoa32(sk.OverviewID)
		if e.applyBuffLocked(f.Side, f.Position, spec) {
			return 1
		}
		return 0
	}
	return 0
}

// applySkillPassivesLocked 在技能段窗口内施加**主动技能**的 lvNPassive 载荷（持锁调用）。
//
// 语义依据（配表实测）：
//   - SkilloverviewData.lvNPassive 是配表里唯一的「技能 → BuffstateData」结构化列，
//     主动技能（isPassive=0）中 241 个带该列，被动技能中 243 个带该列；
//   - 配表中不存在 buff 持续回合列（全库 423 表列名普查，仅 CombateffectData.duration
//     是动画帧时长），故持续回合取该技能的 lvNCD —— CD 的语义就是「技能可再次使用的
//     回合间隔」，是唯一有回合语义的可读字段。241 个主动载荷技能中 lv1CD 非零 228 个
//     （0:13 / 1:2 / 2:15 / 3:37 / 4:48 / 5:67 / 6:57 / 7:2），CD=0 的按 1 回合兜底。
//
// 作用对象按 sk.BoxType 定（与 TargetPoolForBoxType / SelectSkillTargets 同源，禁止双写）：
//   - BoxType == 1（打敌方池）：施加到本次段命中的敌人；段内无存活目标时
//     回落到 TargetPoolForBoxType 给出的敌方池最前排存活单位（池随施法者阵营
//     取反：敌方施法者的「敌方池」是我方 players，禁止写死 e.Enemies）；
//   - 其它（2/3/4 = 己方池，支援/治疗/自身增益）：施加到段选中的己方单位，
//     段内无目标时回落到施法者自身。
//
// 幂等：同名 buff 不叠加，applyBuffLocked 的刷新分支只重置 Duration 并置 IsNew=true
// （客户端会重播施加特效），所以同一技能连放不会堆叠出多层图标。
func (e *CombatEngine) applySkillPassivesLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	if e == nil || actor == nil || sk == nil || sk.IsPassive || len(sk.Passives) == 0 {
		return 0
	}
	// 杰西 S2 专武（15006811..14）的 lvNPassive 50068240 仅属于「战斗开始时」被动（已由
	// heroBatch06BattleStartPassivesLocked 挂载 1 回合），主动施放时禁止按 sk.Cooldown 重挂。
	// 妮娜 S2 专武 EW1/10（15007711/12）原文不授予〈过载充能++〉（仅 EW20/30 15007713/14 施放后授予），
	// 禁止施放时从 lvNPassive 误挂 50077230。
	if heroBatch06BattleStartPassiveSkill(sk.OverviewID) || sk.OverviewID == 15007711 || sk.OverviewID == 15007712 {
		return 0
	}
	duration := sk.Cooldown
	if duration <= 0 {
		// CD=0 的技能没有回合语义可借，按「本回合内有效」兜底，绝不挂成永久。
		duration = 1
	}
	recipients := make([]*CombatFighter, 0, len(targets)+1)
	for _, t := range targets {
		if t != nil && !t.IsDead {
			recipients = append(recipients, t)
		}
	}
	if len(recipients) == 0 {
		// 回落也按 TargetPoolForBoxType 定池（t47 / T18-F1）：早期实现写死
		// ChooseTargets(e.Enemies, 1)，只在「我方施法者 + BoxType==1」时等价；
		// 若敌方施法者的技能 boxType==1（打敌方 = 打我方池），会被错误地施加到
		// 它自己的同伴身上。池由唯一实现统一给出，禁止在此二次判断阵营。
		if sk.BoxType == 1 {
			pool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
			recipients = ChooseTargets(pool, 1)
		} else {
			recipients = append(recipients, actor)
		}
	}
	// b06：杰西 S2 专武族 / 修罗 S2 专武族的载荷是**自身**被动载体（保护 / 单次受伤上限 /
	// 受击损失盾），原文全部写作「…自身…」。通用按 BoxType==1 会挂到本次命中的敌人，
	// 这里收敛到施法者自身（不改载荷与持续）。
	if heroBatch06PassiveSelfOnly(sk.OverviewID) {
		recipients = recipients[:0]
		recipients = append(recipients, actor)
	}
	if len(recipients) == 0 {
		return 0
	}
	applied := 0
	shuraPermanentMode := heroBatch06ShuraModeS3Overview(sk.OverviewID)
	mgr := config.GetConfigManager()
	for _, stateID := range sk.Passives {
		if stateID <= 0 || isLobeliaStoryCounterPassive(sk.OverviewID, stateID) || isKaguraRedundantPomoPassive(sk.OverviewID, stateID) {
			continue
		}
		dur := duration
		if shuraPermanentMode && stateID == t225StAshura {
			// 修罗模式无回合限制，仅在任意角色回合结束且自身 CP==0 时随退出移除；
			// Duration=0 在引擎内不倒计时，避免借用 lvNCD(5/6) 变成有限回合数。
			dur = 0
		}
		// 15008107（魔化神乐 S3）：I18n 原文「为全体我方目标赋予〈暴击抗性上升〉与 破魔 ，持续 3 回合」，
		// 不得借用 lv1CD=5 挂成 5 回合。
		if sk.OverviewID == 15008107 && stateID == 50081330 {
			dur = 3
		}
		// 15016213/15016214（愿之魔法少女拉莉斯 EW20/30）：原文「赋予自身不可解除的〈复归禁止〉状态，
		// 持续 2 回合。2回合内自身受到的单次技能伤害不会超过自身生命最大值的70%」。
		if (sk.OverviewID == 15016213 || sk.OverviewID == 15016214) && (stateID == 50162610 || stateID == 50162611) {
			dur = 2
		}
		// BoxType==1 攻击型主动技能的 lvNPassive 载荷中，只有 bsType==2（减益）应落到受击敌方目标；
		// 其余 bsType==0/1 均为施法者自身被动/模式/自增益载体（如 50193410/11、50162610/11、
		// 50221410、50138230/40、50004220..4510、50046340/41 等），收敛回施法者自身，绝不外溢给敌人。
		stateRecipients := recipients
		if sk.BoxType == 1 && !heroBatch06PassiveSelfOnly(sk.OverviewID) {
			isDebuffState := false
			if mgr != nil {
				if cfg, ok := cachedBuffStateConfig(mgr, stateID); ok && cfg != nil && cfg.Type == 2 {
					isDebuffState = true
				}
			}
			if !isDebuffState {
				stateRecipients = []*CombatFighter{actor}
			}
		}
		spec := BuffSpecFromConfig(stateID, dur)
		if spec == nil {
			continue
		}
		spec.WithSourceAtkSnapshot(actor.EffectiveAtk())
		spec.Label = "skill:" + itoa32(sk.OverviewID)
		for _, rc := range stateRecipients {
			// 若施法者已持有该状态的永久版本（Duration==0，如战初被动 50138230），
			// 主动施放不得将其降级覆盖为有限回合数。
			if rc == actor && dur > 0 && fighterHasPermanentBuffState(rc, stateID) {
				continue
			}
			if e.applyBuffLocked(rc.Side, rc.Position, spec) {
				applied++
			}
			// 同步挂上无回合数的修罗模式展示状态 50046320（bsIcon="buff_shyura_unchanging",
			// bsInfluence=20001），仅作客户端图标与浮字展示（Duration=0 不显示数字，不强加 Boss 攻速属性）。
			if shuraPermanentMode && stateID == t225StAshura {
				e.applyBuffLocked(rc.Side, rc.Position, &BuffSpec{
					StateID:    b06ShuraModeIconState,
					Duration:   0,
					Label:      "b06:shura:mode_icon",
					SourceSide: actor.Side,
					SourcePos:  actor.Position,
				})
			}
		}
	}
	return applied
}

// isKaguraRedundantPomoPassive 识别玩家神乐觉醒/专武 S3 在 lvNPassive 中配置的冗余内部标记
// （50081330 觉醒敌方回合开始自推标记 / 50081340 专武敌方回合结束推友军标记）。
// 二者均为无图标、无展示、无数值的隐藏载体（buffItemShow=0, bsIcon="", bsInfluence=20001）；
// 玩家神乐 S3 已通过 lvNDesc2 挂出可见〈破魔〉50081310，引擎内所有破魔推条/吸血/S1回血逻辑
// 均以 50081310 为唯一判据，不消费 50081330/50081340。跳过挂载可消除隐形 Buff 垫刀与幽灵飘字。
// 保留 15008107（魔化神乐敌方 Boss S3，其 lv1Desc2 不含 50081310，15008105 按 50081330 判定）。
func isKaguraRedundantPomoPassive(ovID, stateID int32) bool {
	if stateID != 50081330 && stateID != 50081340 {
		return false
	}
	switch ovID {
	case 15008104, 15008111, 15008112, 15008113, 15008114:
		return true
	}
	return false
}

func fighterHasPermanentBuffState(f *CombatFighter, stateID int32) bool {
	if f == nil || stateID <= 0 {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration == 0 {
			return true
		}
	}
	return false
}

// ReattachPassivesAfterClear 在 buff 被清空（换波/换场）之后重挂被动。
// 与 AttachPassiveSkills 同语义，单独命名是为了让调用点读得懂时序。
func (e *CombatEngine) ReattachPassivesAfterClear() int {
	return e.AttachPassiveSkills()
}

// sortInt32s 小工具：稳定遍历技能槽位（避免 map 顺序导致 buff 顺序漂移，
// 客户端按 bufflist 顺序画图标，顺序稳定才能做字节级守护测试）。
