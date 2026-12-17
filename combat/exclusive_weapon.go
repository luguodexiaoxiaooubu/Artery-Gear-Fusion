package combat

import (
	"log"
	"sort"

	"server/config"
	"server/skilltext"
)

// 专属武装战斗效果（t62）：首批 5 件（1001/1002/1003/1012/1013）的逐阶机制。
//
// 真源：t41 需求审计（I18n EW_skillChange_* 文本 + ExclusiveweaponlevellinkData
// Lua Excel 等级链 + Skilloverview/Skillsum/Skillbranch/Buffstate/Itemshow 配表）。
// 装配输入（WeaponID/WeaponTier/技能版本替换/面板属性）由 game 在进图快照时
// 定格（server/game/weapon_skill.go），战斗内只读、本文件只消费。
//
// 【已接通 + 残余（fail-closed，不臆测）】
//   - 1003 lv10（15000312..15000314）福音命中+30%：I18n EW_skillChange_15000312
//     「自身处于福音状态时，命中率额外提高30%，任意角色回合结束时刷新该效果」。
//     现行引擎已在 buff_query.go:1362 消费 EffectiveAcc（状态命中）并在
//     skillfw_live_effects.go:391-392 实装攻击命中-回避掷骰（HitRateDelta）。
//     本文件通过 SkillAll（battle-start / turn-start / 任意角色 turn-end 刷新
//     BuffAttrAcc=+300 至 EffectiveAcc）与 SkillFullModifierRule.HitRateDelta（+300）
//     精确接入两路命中判定（条件为福音态 influence==1014）。
//   - 1003 lv20 S3 击杀「爆裂赋能炮」追加攻击：已由 b02_lane01.go:171 b02MeierKillChaseLocked
//     复用 15000302 数值载体接入；SkilloverviewData 仍无独立「爆裂赋能炮」行。
//   - 1003 lv30 追击且福音时最高攻友军攻击上升：已由 b02_lane01.go:199 b02Meier314ChaseBuffLocked
//     按福音态（influence==1014）接入。
//   - 1013 S2 68.9% 伤害 / 暴击伤害+30% / 速度 scaling：被动技能（isPassive=1）
//     在引擎内无伤害执行路径（ChooseSkillFor 跳过被动），数值侧分支行已就绪
//     （13001350/60/70），触发侧缺失。暴击钩子按版本技能精确装配（ latent ）。
//   - 1001/1012/1002/1013 的其余子项全部实现，见下。

const (
	// 武器 ID（ExclusiveweaponData_Xls）。
	weaponIDNio     int32 = 1001
	weaponIDHound   int32 = 1002
	weaponIDMel     int32 = 1003
	weaponIDKnight  int32 = 1012
	weaponIDPhantom int32 = 1013

	// 版本 S2/S3 overviewID（等级链 skillChange after 端）。
	weaponNioS2Min     int32 = 15000111
	weaponNioS2Max     int32 = 15000114
	weaponHoundS3Min   int32 = 15000211
	weaponHoundS3Max   int32 = 15000214
	weaponMelS3Max     int32 = 15000314
	weaponKnightS3Min  int32 = 15001211
	weaponKnightS3Max  int32 = 15001214
	weaponPhantomS2Min int32 = 15001311
	weaponPhantomS2Max int32 = 15001314

	// ItemShow 真源（ItemshowData_Xls，文本即数值依据）。
	// 50999509 贯穿模块：「所有攻击无视目标 20% 的防御」
	// 50999202 防御力下降 70% / 50999201 攻击力下降 50%
	// 50999607 挑衅 / 50999001 攻击力上升 50%
	itemShowPierceModule int32 = 50999509
	itemShowDefDown      int32 = 50999202
	itemShowAtkDown      int32 = 50999201
	itemShowTaunt        int32 = 50999607

	// 贯穿模块状态（BuffstateData）：40102144（bsType=1，图标 buff_piercing_unchanging）。
	pierceModuleStateID int32 = 40102144
	// 贯穿模块持续回合（专武 lv10+；I18n 触发文本「贯穿模块 3 回合」）。
	pierceModuleRounds int32 = 3
	// 贯穿模块防御无视比例：20%（Itemshow 文本真值）。
	pierceModuleIgnorePermille int32 = 200
	// 猎犬 S3 击杀追加全体：70% 防御贯穿、不可暴击。
	houndChaseDefKeepPermille int32 = 300
)

// 专武等阶触发概率加成（t41 I18n 真源，tier 0..3 对应武器 lv1/10/20/30）。
// 1001 S2 防御下降：lv1 +5pp，lv10 +10pp，lv20 +15pp，lv30 +25pp
// （基线 60% → 封顶 85%，加在版本技能自身等级 ladder 基线之上）。
var weaponNioDefDownBonus = [4]int32{5, 10, 15, 25}

// 1012 S3 全体攻击下降：lv1 +5pp，lv10 +15pp，lv20 +25pp（ExclusiveweaponlevellinkData 1012020
// skillChange=[15001212,15001213] + EW_skillChange_15001213「提高 15% → 25%」+
// Skilloverview_lv1Desc_15001213 75% vs 本体 50%），lv30 +25pp。
var weaponKnightAtkDownBonus = [4]int32{5, 15, 25, 25}

// 猎犬 S3 击杀追加全体伤害倍率：tier0/1 53%，tier2/3 84.8%（I18n 真源）。
var weaponHoundChaseRate = [4]float64{0.53, 0.53, 0.848, 0.848}

// 密刺幻影敌方死亡行动条推进：tier0 20%，tier1+ 25%（I18n「20%→25%」真源）。
var weaponPhantomDeathPush = [4]float32{0.20, 0.25, 0.25, 0.25}

const (
	ew1003GospelAccPermille = 300
	ew1003GospelAccTag      = "ew1003-gospel-acc"
)

func init() {
	SkillAllRegisterPartition("exclusive_weapon_1003_lv10", func(key SkillFWSkillKey, _ CombatSkill) (SkillAllRule, bool) {
		if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 6 {
			return SkillAllRule{}, false
		}
		if key.ID < 15000312 || key.ID > weaponMelS3Max {
			return SkillAllRule{}, false
		}
		src := skillsFullExactSource(key.ID, key.Level, "自身处于福音状态时，命中率额外提高30%，任意角色回合结束时刷新该效果")
		makeRefreshPair := func(ownerRole, event string) []SkillAllEffect {
			return []SkillAllEffect{
				{
					Source:    src,
					Phase:     "event",
					OwnerRole: ownerRole,
					Event:     event,
					Audience:  "self",
					Condition: SkillAllCondition{Subject: "self", Kind: "always"},
					Chance:    1000,
					Action:    SkillFWOpClearDerived,
					ApplyTag:  ew1003GospelAccTag,
				},
				{
					Source:    src,
					Phase:     "event",
					OwnerRole: ownerRole,
					Event:     event,
					Audience:  "self",
					Condition: SkillAllCondition{Subject: "self", Kind: "has-influence", Value: buffStateInfluenceGospel},
					Chance:    1000,
					Action:    SkillFWOpDeriveAttr,
					Value:     SkillAllValue{Basis: "flat", Numerator: ew1003GospelAccPermille, Denominator: 1},
					AttrEnum:  config.BuffAttrAcc,
					ApplyTag:  ew1003GospelAccTag,
				},
			}
		}
		effects := make([]SkillAllEffect, 0, 6)
		effects = append(effects, makeRefreshPair("actor", "battle-start")...)
		effects = append(effects, makeRefreshPair("any", "turn-start")...)
		effects = append(effects, makeRefreshPair("any", "turn-end")...)
		return SkillAllRule{Effects: effects}, true
	})

	hitRule := SkillFullModifierRule{
		HitRateDelta: func(e *CombatEngine, actor, _ *CombatFighter, _, _ *CombatSkill) int32 {
			if e != nil && !e.passivesDisabled && b02GospelHeld(e, actor) {
				return ew1003GospelAccPermille
			}
			return 0
		},
	}
	RegisterSkillFullModifierPartition("PART01", map[int32]SkillFullModifierRule{
		15000312: hitRule,
		15000313: hitRule,
		15000314: hitRule,
	})
}

// SkillForOverview 按 overviewID + 技能等级解析出可执行技能（nil=不可解析）。
// game 装配层用它做版本替换（避免 game 复制 skillFromResolved 构造逻辑）。
func SkillForOverview(ovID, level int32) *CombatSkill {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	return skillFromResolved(mgr.ResolveSkill(ovID, level))
}

// inWeaponVersionRange 判断 overviewID 是否落在某专武版本的技能区间内。
func inWeaponVersionRange(ov, min, max int32) bool {
	return ov >= min && ov <= max
}

// exclusiveWeaponTier 钳位等阶（防御性：越界按无加成处理）。
func exclusiveWeaponTier(tier int32) int {
	if tier < 0 || tier > 3 {
		return 0
	}
	return int(tier)
}

// exclusiveWeaponSpecAdjust 调整主动技能 Desc2 落子规格（概率/持续/单体路由）。
// 返回 (probability, duration, singleTarget)。无专武或无关条目时原样返回。
func exclusiveWeaponSpecAdjust(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) (int32, int32, bool) {
	prob, dur := sp.Probability, sp.Duration
	if actor == nil || sk == nil {
		return prob, dur, false
	}
	tier := exclusiveWeaponTier(actor.WeaponTier)
	// t62/r8：真机 I18n（Skilloverview_lvNDesc_15000111..14 / 15001211..14）在 ActiveBuffSpecsForSkill
	// 解析阶段已直接包含专武升阶后的概率（妮欧 65/70/75/85%，希尔维娅 55/65/75/75%），不可再叠加 +5..+25pp；
	// 仅在未命中 I18n exact text 时（如未开 I18n 或单测传入 SkillLevel=0 基准概率）按 JSON 基值补正。
	hasExactI18n := false
	if sk.SkillLevel > 0 && skilltext.TextDescEnabled() {
		_, hasExactI18n = skilltext.DescFor(sk.OverviewID, sk.SkillLevel)
	}
	switch actor.WeaponID {
	case weaponIDNio:
		// 1001 S2 防御下降触发概率 +5/+10/+15/+25pp（版本技能区间精确装配）。
		if !hasExactI18n && sp.ItemShowID == itemShowDefDown && inWeaponVersionRange(sk.OverviewID, weaponNioS2Min, weaponNioS2Max) {
			prob += weaponNioDefDownBonus[tier]
			if prob > 100 {
				prob = 100
			}
		}
	case weaponIDKnight:
		// 1012 S3 全体攻击下降 +5/+15/+25pp。
		if !hasExactI18n && sp.ItemShowID == itemShowAtkDown && inWeaponVersionRange(sk.OverviewID, weaponKnightS3Min, weaponKnightS3Max) {
			prob += weaponKnightAtkDownBonus[tier]
			if prob > 100 {
				prob = 100
			}
		}
		// 1012 挑衅恒为单体（lv30=所选主目标，低阶=单体的确定性实现见下）。
		// 路由收敛：只收敛版本 S3 的挑衅条目，原生 S3 的全体挂载保持旧行为。
		if sp.ItemShowID == itemShowTaunt && inWeaponVersionRange(sk.OverviewID, weaponKnightS3Min, weaponKnightS3Max) {
			return prob, dur, true
		}
	case weaponIDHound:
		// 1002 lv10+：贯穿模块持续 3 回合（版本 S3 的模块条目）。
		if sp.ItemShowID == itemShowPierceModule && tier >= 1 &&
			inWeaponVersionRange(sk.OverviewID, weaponHoundS3Min, weaponHoundS3Max) {
			dur = pierceModuleRounds
		}
	}
	return prob, dur, false
}

// exclusiveWeaponSingleTarget 为单体路由挑选唯一目标：优先本段所选主目标
// （e.curTargetPos，AoE 下即客户端点击的敌人），回退首个存活目标。
func (e *CombatEngine) exclusiveWeaponSingleTargetLocked(liveTargets []*CombatFighter) []*CombatFighter {
	if len(liveTargets) == 0 {
		return nil
	}
	if e != nil && e.curTargetPos > 0 {
		for _, t := range liveTargets {
			if t != nil && t.Position == e.curTargetPos {
				return []*CombatFighter{t}
			}
		}
	}
	return liveTargets[:1]
}

// exclusiveWeaponPiercedDef 应用贯穿模块（攻击者持有 40102144 时无视 20% 防御）。
// 状态只能由 1002 版本 S3 产出（唯一生产点），此处按持有判定即精确装配。
func exclusiveWeaponPiercedDef(actor, target *CombatFighter, eDef int32) int32 {
	// 贯穿模块两处来源**共用同一乘区**（不另造通道）：
	//   - 专武 1002 lv10+：40102144，无视 20%（pierceModuleIgnorePermille）；
	//   - t103 / 15011303 族：50113311，无视值由技能原文给（15011303=20%，11311/11312/11313=30%）。
	// 两者同 itemshow 50999509 语义；同时持有时取**较大者一次生效**，不叠乘（无原文支持叠加）。
	permille := int32(0)
	if actor != nil && target != nil && actor.HasBuff(pierceModuleStateID) {
		permille = pierceModuleIgnorePermille
	}
	if pct := t11303PiercePctFor(actor); pct > 0 {
		if p := int32(pct * 10); p > permille {
			permille = p
		}
	}
	if permille > 0 {
		eDef = eDef * (1000 - permille) / 1000
	}
	return eDef
}

// exclusiveWeaponRandomSingleTargetLocked 为 1012 专武 lv1..lv20（15001211..13）
// 原文「随机单体敌方」挑衅选取随机 1 名存活目标（引擎确定性 RNG）。
func (e *CombatEngine) exclusiveWeaponRandomSingleTargetLocked(liveTargets []*CombatFighter) []*CombatFighter {
	if len(liveTargets) == 0 {
		return nil
	}
	if len(liveTargets) == 1 || e == nil {
		return liveTargets[:1]
	}
	if picked := e.heroAuditPickOneRandomLocked(liveTargets, "ew:1012:random-taunt", 0); picked != nil {
		return []*CombatFighter{picked}
	}
	return liveTargets[:1]
}

// exclusiveWeaponCritMul 应用密刺幻影 lv20+ 暴击伤害 +30%（15001313/15001314）。
func exclusiveWeaponCritMul(actor *CombatFighter, sk *CombatSkill, critMul float64) float64 {
	if actor == nil || sk == nil {
		return critMul
	}
	if bonus := dkSoulCritBonus(sk.OverviewID); bonus > 0 {
		return critMul + bonus
	}
	if actor.WeaponID == weaponIDPhantom &&
		exclusiveWeaponTier(actor.WeaponTier) >= 2 &&
		inWeaponVersionRange(sk.OverviewID, weaponPhantomS2Min, weaponPhantomS2Max) {
		critMul += 0.30
	}
	return critMul
}

// exclusiveWeaponExtraDamageLocked 应用追加行动伤害修正（反击/援助/追击段内）：
//   - 1002 tier3（或持有 15000214）：自身援护/反击/追加攻击伤害 +20%；
//   - 1003 全等阶（或持有 15000311..14）：福音 S3 命中后整次下一次追加攻击对全部目标 +40%
//     （在首目标激活 gospelChaseCastActive 并在本施放结束清空，避免 AoE 第 2..4 目标漏增伤）。
func (e *CombatEngine) exclusiveWeaponExtraDamageLocked(actor *CombatFighter, isExtraAction, supportSkill bool, dmg int32) int32 {
	if !isExtraAction || supportSkill || actor == nil || dmg <= 0 {
		return dmg
	}
	isHound30 := (actor.WeaponID == weaponIDHound && exclusiveWeaponTier(actor.WeaponTier) == 3) ||
		heroAuditHasSkill(actor, weaponHoundS3Max) != nil
	if isHound30 {
		dmg = int32(float64(dmg) * 1.2)
		if dmg < 1 {
			dmg = 1
		}
		return dmg
	}
	isMelEW := actor.WeaponID == weaponIDMel || heroAuditHasSkill(actor, 15000311, 15000312, 15000313, 15000314) != nil
	if isMelEW {
		st := e.heroAuditStateLocked()
		if actor.GospelChaseBonus {
			actor.GospelChaseBonus = false
			st.gospelChaseCastActive = true
		}
		if st.gospelChaseCastActive {
			dmg = int32(float64(dmg) * 1.4)
			if dmg < 1 {
				dmg = 1
			}
		}
	}
	return dmg
}

// exclusiveWeaponExtraDamage 保留旧纯函数签名兼容单测直接调用。
func exclusiveWeaponExtraDamage(actor *CombatFighter, isExtraAction, supportSkill bool, dmg int32) int32 {
	if !isExtraAction || supportSkill || actor == nil || dmg <= 0 {
		return dmg
	}
	tier := exclusiveWeaponTier(actor.WeaponTier)
	switch actor.WeaponID {
	case weaponIDHound:
		if tier == 3 {
			dmg = int32(float64(dmg) * 1.2)
			if dmg < 1 {
				dmg = 1
			}
		}
	case weaponIDMel:
		if actor.GospelChaseBonus {
			actor.GospelChaseBonus = false
			dmg = int32(float64(dmg) * 1.4)
			if dmg < 1 {
				dmg = 1
			}
		}
	}
	return dmg
}

// applyExclusiveWeaponKillAoELocked：猎犬蕾拉版本 S3 击杀后的全体追加攻击
// （t41：击杀目标 → 追加全体敌方 53%/84.8% 自身攻击力伤害，贯穿 70% 防御，
// 不可暴击）。仅常规行动施放的版本 S3 击杀时触发（post-skill switch 内调用）。
func (e *CombatEngine) applyExclusiveWeaponKillAoELocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil {
		return
	}
	// HERO-P1-02: 以版本技能 ID (15000211..14) 或 WeaponID==1002 统一识别猎犬专武等阶，
	// 并接入属性克制、通用增伤与 EW+30 (+20% 追加攻击伤害)。
	inRange := inWeaponVersionRange(sk.OverviewID, weaponHoundS3Min, weaponHoundS3Max)
	if actor.WeaponID != weaponIDHound && !inRange {
		log.Printf("[WEAPON] 猎犬击杀追加：施法者 weaponID=%d 非 1002，跳过（版本技能与武器装配不一致）", actor.WeaponID)
		return
	}
	var tier int
	if inRange {
		tier = int(sk.OverviewID - weaponHoundS3Min)
		if tier < 0 {
			tier = 0
		}
		if tier >= len(weaponHoundChaseRate) {
			tier = len(weaponHoundChaseRate) - 1
		}
	} else {
		tier = exclusiveWeaponTier(actor.WeaponTier)
	}
	rate := weaponHoundChaseRate[tier]
	eAtk := actor.EffectiveAtk()
	// 存活敌方按站位升序（map 迭代随机，必须排序保证 TargetHits 确定性）。
	opponents := e.opposingTeamForSideLocked(actor.Side)
	foes := make([]*CombatFighter, 0, len(opponents))
	for _, t := range opponents {
		if t != nil && !t.IsDead {
			foes = append(foes, t)
		}
	}
	if len(foes) == 0 {
		return
	}
	sort.Slice(foes, func(i, j int) bool { return foes[i].Position < foes[j].Position })
	for _, target := range foes {
		// 70% 防御贯穿：减免按 30% 有效防御计算（与段循环同公式）。
		eDef := target.EffectiveDef() * houndChaseDefKeepPermille / 1000
		mitigation := 1.0 - float64(eDef)/(float64(eDef)+500.0)
		if mitigation < 0 {
			mitigation = 0
		}
		if _, marked := e.buffStateInfluenceLocked(target, IsMarkInfluence); marked {
			mitigation *= 1.15
		}
		if !superCatIgnoresElementCounter(actor, target) && elementRelationFor(actor, target) == 1 {
			mitigation *= elementAdvantageMultiplier()
		}
		amp := e.skillFullDamageAmpLocked(actor, target, sk, true) * heroAuditDuelOutgoingMul(actor, target) * heroAuditDuelNonAGVulnMul(target)
		if tier == 3 {
			// I18nData_Xls.lua:20261/20269: EW+30 自身进行援护/反击/追加攻击时伤害提高 20%。
			amp *= 1.20
		}
		// 不可暴击：dmgType 恒 1，无 rollCrit。
		dmg := int32(float64(eAtk) * rate * mitigation * amp)
		if dmg < 1 {
			dmg = 1
		}
		rawDmg := dmg
		shieldAbsorbW := int32(0)
		landedDamage := false
		// t71/t80：无敌（5001）、限次无敌（5051）与设备型支援免伤立场在此独立伤害环同判。
		if e.damageNullifiedLocked(target) || e.supportDamageImmuneLocked(target) {
			dmg = 0
		} else {
			// 防守端通用规则（与段循环同口径：51300004 减伤、护盾吸收）。
			if effMax := target.EffectiveMaxHP(); target.SuperCatBallID == 51300004 && effMax > 0 && float64(target.HP)/float64(effMax) < 0.6 {
				reduction := config.GetSuperCatManager().Get51300004Reduction(target.SuperCatSkillLv)
				dmg = int32(float64(dmg) * (1.0 - reduction))
				if dmg < 1 {
					dmg = 1
				}
			}
			// t98/t102/t104：受伤减轻（buff_dmgreduction / itemshow 50999511）：
			// 在无敌之后、猫球减伤之后、护盾吸收之前乘 0.8，最低 1。
			// 与 engine.go:1615 同口径。
			if dmg > 0 && e.targetHasDamageReductionBuff(target) {
				dmg = int32(float64(dmg) * 800.0 / 1000.0)
				if dmg < 1 {
					dmg = 1
				}
				// t29：次数型受伤减轻在同一处消费（减伤生效即扣 1 次，Uses==0 不受影响）。
				e.consumeDamageReductionChargeLocked(target)
			}
		}
		// t54：专武追加攻击也是「受到攻击」——15007482 的单次伤害上限同样在
		// 护盾吸收之前夹取（本路径是独立写的伤害环，不复用主伤害链，必须各接一次）。
		if capped, applied := e.t54CapIncomingHitLocked(target, dmg); applied {
			dmg = capped
		}
		if dmg > 0 {
			landedDamage = true
		}
		// t13/B4：护盾吸收统一经 absorbShieldLocked 扣减并裁剪护盾 buff 账本、输出 [SHIELD] 轨迹。
		shieldAbsorbW, dmg = e.absorbShieldLocked(target, dmg, "exclusive_weapon")
		hpBeforeW := target.HP
		target.HP -= dmg
		if target.HP <= 0 {
			target.HP = 0
			wasAlive := !target.IsDead
			target.IsDead = true
			// t224/t12：专武 AoE 死亡点，t12 起收敛到唯一实现（kill_count_t12.go）。
			counted := e.registerKillLocked(target, wasAlive)
			stillDead := e.finishDeathLocked(target, wasAlive, counted)
			if !stillDead {
				for i := len(res.DeadUnits) - 1; i >= 0; i-- {
					if res.DeadUnits[i].Side == target.Side && res.DeadUnits[i].Pos == target.Position {
						res.DeadUnits = append(res.DeadUnits[:i], res.DeadUnits[i+1:]...)
						break
					}
				}
			} else if target.IsDead {
				dup := false
				for _, d := range res.DeadUnits {
					if d.Side == target.Side && d.Pos == target.Position {
						dup = true
						break
					}
				}
				if !dup {
					res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: target.Side, Pos: target.Position})
				}
			}
		}
		// t225：专武追加伤害单独成行（不可暴击，组成 = atk × rate × 减免）。
		damageTrace{
			Engine: e, Source: "weapon", Actor: actor, Target: target, DmgType: 1,
			BaseAtk: int64(eAtk), SkillMul: rate, Def: target.EffectiveDef(), Mitigation: mitigation,
			Raw: rawDmg, ShieldAbsorb: shieldAbsorbW, HpBefore: hpBeforeW, HpAfter: target.HP,
		}.emit()
		if landedDamage {
			e.applyVeraTauntActionBarLocked(target, actor)
		}
		res.TargetHits = append(res.TargetHits, TargetHit{
			PosIndex:    target.Position,
			DmgType:     1,
			DamageValue: dmg,
			FinalHp:     target.HP,
			FinalShield: target.Shield,
			SegCount:    1,
			SegValues:   []int32{dmg},
			MainTarget:  target.Position == e.curTargetPos,
			Side:        target.Side,
			IsDead:      target.IsDead,
		})
		e.checkStoryTrigger(target)
	}
	// 追加击杀改变了 buff tableau：刷新段后快照（死亡单位不再出现在 bufflist）。
	e.refreshStagePostStatesLocked()
}

// opposingTeamForSideLocked 返回与给定阵营对立的站位表（PVP/镜像对称）。
func (e *CombatEngine) opposingTeamForSideLocked(side UnitSide) map[int32]*CombatFighter {
	if side == SideEnemy {
		return e.Players
	}
	return e.Enemies
}

// applyExclusiveWeaponDeathPushLocked：密刺幻影敌方死亡推进自身行动条
// （tier0 20%，tier1+ 25%）。在段循环死亡落袋点调用（存活→死亡跳变且
// 未被不屈/急救回滚）。按阵营对称推进存活的对立阵营 1013 装备者。
func (e *CombatEngine) applyExclusiveWeaponDeathPushLocked(dead *CombatFighter) {
	if e == nil || dead == nil {
		return
	}
	for _, f := range e.opposingTeamForSideLocked(dead.Side) {
		if f == nil || f.IsDead || f.WeaponID != weaponIDPhantom {
			continue
		}
		tier := exclusiveWeaponTier(f.WeaponTier)
		e.addProceedingLocked(f, weaponPhantomDeathPush[tier])
	}
}

// exclusiveWeaponHostileMatchesAGClause defines the unified PvE/PvP target policy for exclusive
// weapon clauses worded with 「敌方战姬」 (e.g. Lalis EW 15016211..14 「敌方战姬阵亡时减 S2 CD」
// and Lobelia EW+20 15004213/14 「敌方存在热熔属性战姬时自推 8%」).
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-07: In PvE stages, 「敌方战姬」 applies uniformly
// to ALL hostile combatants (both PvP ArmorGirls and PvE mech mobs/bosses), ensuring player EWs
// remain fully functional across PvE and PvP without inconsistent IsArmorGirl filtering.
func exclusiveWeaponHostileMatchesAGClause(target *CombatFighter) bool {
	return target != nil
}
