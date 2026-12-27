package combat

// hero_batch01：组 01 五位战姬专属消费者（缺口补齐层）。
//
// 范围（ArmorgirlData skillInfo，rankAg=0，无 RANK/专武分支）：
//  10000034 赤罂骑士罗伊斯 15003401/15003402/15003403
//  10000053 辉煌孔雀帕芙妮丝 15005301/15005302/15005303
//  10000083 锋拳莉迪亚 15008301/15008302/15008303
//  10000036 黑影渡鸦克罗娅斯 15003601/15003602/15003603（觉醒 15003604 归 t278，不属本组）
//  10000080 正义伊贝丽丝 15008001/15008002/15008003
//
// 原文来源：JSON SkilloverviewData_Xls（lvNDesc/CP/CD）+ I18nData_Xls.lua 精确等级文案
// （15003401 七档；15003402 四档；15003403 七档；15005301 :23942-23947；15005302
// :23955-23960；15005303 :23968-23973；15008301/02/03 各六档；15003601/02/03 各六档；
// 15008001 七档；15008002 三档；15008003 八档）。
//
// 已有通用承载（本文件不重复实现）：伤害命中、MaxHP/Speed混合伤害（stat_scale t61）、
// 状态概率持续（ActiveBuffSpecsForSkill+t248/t265/t278/status_values）、驱散落子、S2追击
// （t227）、S2受击减CD（t296 S6）、by_damage回血（t31）、盾量atk基（t289）、自推击退基线
// （t103/t136）、S3开战满CD（t11）。本文件只补：罗伊斯S2耗血+精确盾量；帕芙妮丝S1按层
// 自推；克罗娅斯隐匿追加击退/S2追击；莉迪亚必暴/冷却减伤/受击普攻AOE；伊贝丽丝S1随机增益。
// 主控接线见各函数 HOOK 注释（共享文件改动由主控串行落子）。

import (
	"server/skilltext"
)

// ---------- 赤罂骑士罗伊斯 15003402 ----------

// HeroBatch01RoyceShieldPct 盾量%最大生命值：L1 10 / L2 11 / L3 13 / L4 15。
func HeroBatch01RoyceShieldPct(lv int32) int32 {
	switch lv {
	case 2:
		return 11
	case 3:
		return 13
	case 4:
		return 15
	default:
		return 10
	}
}

// HeroBatch01RoyceCostPct 消耗当前生命值比例：全等级 10%。
const HeroBatch01RoyceCostPct int32 = 10

// HeroBatch01RoyceTurnStartLocked 自身回合开始：扣自身10%现血，为除自身外生命比例最低
// 己方上盾（盾=自身MaxHP×等级pct，持续2回合）。
// HOOK（主控）：turn_start_f8_impl.go case 15003402 改调本函数替代 f8sStartShieldLowestAllyLocked。
// 调用方须持 e.mu；目标变量 holder/sk；条件 sk.OverviewID==15003402 且 f8sSelfStart 成立。
func (e *CombatEngine) HeroBatch01RoyceTurnStartLocked(holder *CombatFighter, sk *CombatSkill) {
	if e == nil || holder == nil || holder.IsDead || sk == nil || sk.OverviewID != 15003402 {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	var lowest *CombatFighter
	for _, pos := range combatPositions() {
		f := team[pos]
		if f == nil || f.IsDead || f.MaxHP <= 0 || f == holder {
			continue
		}
		if lowest == nil || int64(f.HP)*int64(lowest.MaxHP) < int64(lowest.HP)*int64(f.MaxHP) {
			lowest = f
		}
	}
	if lowest == nil {
		return
	}
	if cost := holder.HP * HeroBatch01RoyceCostPct / 100; cost > 0 {
		hpBefore := holder.HP
		holder.HP -= cost
		if holder.HP < 0 {
			holder.HP = 0
		}
		damageTrace{
			Engine: e, Source: "hp_cost", Actor: holder, Target: holder, Skill: sk,
			HpBefore: hpBefore, HpAfter: holder.HP,
		}.emit()
		e.queueHPCostWireLocked(holder, hpBefore-holder.HP)
	}
	e.t311ShieldGrantLocked(holder, sk, float64(HeroBatch01RoyceShieldPct(sk.SkillLevel)), 2, lowest)
}

// ---------- 赤罂骑士罗伊斯觉醒 15003404（t33；科技3经 AwakeData 201 行可达）----------
//
// 原文（I18n 完整四档；服务端 JSON 觉醒行无 lvNDesc）：
// 开战「在战斗开始为己方生命比例最低的目标赋予〈防护罩〉状态。」（无盾量/持续原证）；
// 回合开始「消耗当前生命值的 10% 为除自身以外己方生命比例最低的目标赋予 N% 自身最大
// 生命值的〈防护罩〉状态（L1 10 / L2 11 / L3 13 / L4 15），并同时为其恢复 10% 自身
// 最大生命值的生命值，持续 2 回合。」与基座 15003402 的差值只有治疗句与按级盾量。
// maxLevel=4；L5+ 不接管（不伪造超等级行为）。

// HeroBatch01RoyceAwakeTurnStartLocked 15003404 自身回合开始：扣自身10%现血，为除
// 自身外生命比例最低己方恢复 10% 自身 MaxHP 并上盾（盾=自身MaxHP×等级pct，持续2回合）。
// HOOK（主控）：turn_start_f8_impl.go case 15003404 改调本函数。
// 调用方须持 e.mu；条件 sk.OverviewID==15003404 且 f8sSelfStart 成立。
func (e *CombatEngine) HeroBatch01RoyceAwakeTurnStartLocked(holder *CombatFighter, sk *CombatSkill) {
	if e == nil || holder == nil || holder.IsDead || sk == nil || sk.OverviewID != 15003404 {
		return
	}
	if sk.SkillLevel < 1 || sk.SkillLevel > 4 {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	var lowest *CombatFighter
	for _, pos := range combatPositions() {
		f := team[pos]
		if f == nil || f.IsDead || f.MaxHP <= 0 || f == holder {
			continue
		}
		if lowest == nil || int64(f.HP)*int64(lowest.MaxHP) < int64(lowest.HP)*int64(f.MaxHP) {
			lowest = f
		}
	}
	if lowest == nil {
		return
	}
	if cost := holder.HP * HeroBatch01RoyceCostPct / 100; cost > 0 {
		hpBefore := holder.HP
		holder.HP -= cost
		if holder.HP < 0 {
			holder.HP = 0
		}
		damageTrace{
			Engine: e, Source: "hp_cost", Actor: holder, Target: holder, Skill: sk,
			HpBefore: hpBefore, HpAfter: holder.HP,
		}.emit()
		e.queueHPCostWireLocked(holder, hpBefore-holder.HP)
	}
	// 治疗句：其=被上盾者；量=持有者 MaxHP×10%，按 EffectiveMaxHP 封顶。
	if heal := holder.MaxHP * 10 / 100; heal > 0 {
		if actual, _ := e.applyFighterHealLocked(holder, lowest, sk, heal, "b01_royce_heal"); actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(holder, lowest, int64(actual))
		}
	}
	e.t311ShieldGrantLocked(holder, sk, float64(HeroBatch01RoyceShieldPct(sk.SkillLevel)), 2, lowest)
}

// HeroBatch01RoyceAwakeBattleStartLocked 15003402 / 15003404 开战：为己方生命比例最低的目标
// （含自身，与回合开始句的「除自身以外」不同）赋予自身最大生命值 10%/11%/13%/15%（L1-L4）的
// 〈防护罩〉状态，持续 2 回合（幂等门内）。载体取 Desc2 护盾族（与 t311ShieldGrantLocked 同源）。
// HOOK（主控）：battle_start_t311.go t311BattleStartActorLocked 末尾调用本函数（幂等门内）。
func (e *CombatEngine) HeroBatch01RoyceAwakeBattleStartLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || e.passivesDisabled || e.retainedWaveAlly(f) {
		return
	}
	t311EachSkill(f, func(sk *CombatSkill) {
		if (sk.OverviewID != 15003402 && sk.OverviewID != 15003404) || !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if !e.t216BattleStartStampOnce(f, sk.OverviewID, 'w') {
			return
		}
		team := e.teamForSideLocked(f.Side)
		var lowest *CombatFighter
		var lowestMax int32
		for _, pos := range combatPositions() {
			c := team[pos]
			if c == nil || c.IsDead {
				continue
			}
			cMax := c.EffectiveMaxHP()
			if cMax <= 0 {
				cMax = c.MaxHP
			}
			if cMax <= 0 {
				continue
			}
			if lowest == nil || int64(c.HP)*int64(lowestMax) < int64(lowest.HP)*int64(cMax) {
				lowest = c
				lowestMax = cMax
			}
		}
		if lowest == nil {
			return
		}
		state := int32(0)
		for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
			if IsShieldBuffState(sp.StateID) {
				state = sp.StateID
				break
			}
		}
		if state == 0 {
			if sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, t311ItemShieldHP); ok && sp.StateID != 0 {
				state = sp.StateID
			}
		}
		if state == 0 {
			return
		}
		selfMax := f.EffectiveMaxHP()
		if selfMax <= 0 {
			selfMax = f.MaxHP
		}
		shieldAmt := selfMax * HeroBatch01RoyceShieldPct(sk.SkillLevel) / 100
		e.applyBuffLocked(lowest.Side, lowest.Position, ShieldBuffSpec(state, 2, shieldAmt, "b01:"+itoa32(sk.OverviewID)+"-battlestart"))
	})
}

// HeroBatch01ChloeAwakeSpeedMult 15003604「自身每 1 点速度，使伤害提高 0.1125%」：
// 系数走 skilltext.StatScaleFor 原文解析（与 t184 同千分点刻度 EffectiveSpd()/1000，
// L1-L6 原文皆 0.1125%）；只乘 basePower，与 TotalRate/skillMul 正交。
// 基座 15003603 同句未接（记缺口，本函数仅认 15003604）。
// maxLevel=6；L7/L8 配表行为空，不接管。
func HeroBatch01ChloeAwakeSpeedMult(actor *CombatFighter, sk *CombatSkill) (float64, bool) {
	if actor == nil || sk == nil || sk.OverviewID != 15003604 {
		return 1, false
	}
	if sk.SkillLevel < 1 || sk.SkillLevel > 6 {
		return 1, false
	}
	scale := skilltext.StatScaleFor(sk.OverviewID, sk.SkillLevel)
	if !scale.Applied || scale.SpeedPct <= 0 {
		return 1, false
	}
	spd := float64(actor.EffectiveSpd()) / 1000.0
	if spd < 0 {
		spd = 0
	}
	return 1.0 + spd*scale.SpeedPct, true
}

// ---------- 辉煌孔雀帕芙妮丝 15005301 ----------

const (
	heroBatch01PavnishBurnPassiveID      int32   = 15005314
	heroBatch01PavnishBurnAtkMaxStacks   int32   = 16
	heroBatch01PavnishBurnAtkPctPerStack float64 = 0.05
)

// heroBatch01PavnishBurnTurnEndLocked 处理 15005314 专武被动的自身回合结束累计。
// 判据只看持有者当前存活敌方的烧伤状态；同目标多层仍只算一个目标。
func (e *CombatEngine) heroBatch01PavnishBurnTurnEndLocked(actor *CombatFighter) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead ||
		e.fighterHasPassiveLockLocked(actor) ||
		!hasSkillOverview(actor, heroBatch01PavnishBurnPassiveID) {
		return
	}
	anyBurn, allBurn := part01EnemyBurnStatus(e, actor)
	if !anyBurn {
		return
	}
	add := int32(1)
	if allBurn {
		add++
	}
	next := actor.PavnishBurnAtkStacks + add
	if next > heroBatch01PavnishBurnAtkMaxStacks {
		next = heroBatch01PavnishBurnAtkMaxStacks
	}
	actor.PavnishBurnAtkStacks = next
}

// heroBatch01PavnishBurnAtkScale 是 15005314 累计层数进入有效攻击力时的乘数。
func heroBatch01PavnishBurnAtkScale(f *CombatFighter) float64 {
	if f == nil || f.PavnishBurnAtkStacks <= 0 ||
		!hasSkillOverview(f, heroBatch01PavnishBurnPassiveID) {
		return 1.0
	}
	stacks := f.PavnishBurnAtkStacks
	if stacks > heroBatch01PavnishBurnAtkMaxStacks {
		stacks = heroBatch01PavnishBurnAtkMaxStacks
	}
	return 1.0 + heroBatch01PavnishBurnAtkPctPerStack*float64(stacks)
}

// HeroBatch01PavnishBurnProb 烧伤概率：L1-3 65 / L4-6 75。持续恒2回合（通用spec承载）。
func HeroBatch01PavnishBurnProb(lv int32) int32 {
	if lv >= 4 {
		return 75
	}
	return 65
}

// HeroBatch01PavnishS1PushFor 目标每层烧伤自推10%，上限30%（纯函数，钳制即原文封顶）。
func HeroBatch01PavnishS1PushFor(stacks int32) float32 {
	if stacks <= 0 {
		return 0
	}
	if p := float32(stacks) * 0.10; p <= 0.30 {
		return p
	}
	return 0.30
}

// HeroBatch01PavnishS1PushLocked 施放结算后按目标烧伤层数自推（t227BurnState计数）。
// HOOK（主控）：engine_skill.go t113ApplyCastGaugeCooldown 调用点后，条件
// sk.OverviewID==15005301，目标变量 castTargets 主目标/holder；调用方须持 e.mu。
func (e *CombatEngine) HeroBatch01PavnishS1PushLocked(holder, target *CombatFighter) float32 {
	var stacks int32
	for _, b := range target.Buffs {
		if b != nil && b.Duration > 0 && b.StateID == t227BurnState {
			stacks++
		}
	}
	return HeroBatch01PavnishS1PushFor(stacks)
}

// ---------- 锋拳莉迪亚 ----------

// HeroBatch01LydiaAtkDownProb 15008301攻击下降概率：L1-2 20 / L3-4 25 / L5-6 35，持续2回合。
func HeroBatch01LydiaAtkDownProb(lv int32) int32 {
	switch lv {
	case 3, 4:
		return 25
	case 5, 6:
		return 35
	default:
		return 20
	}
}

// HeroBatch01LydiaReductionPct 15008302冷却减伤：L1..L6 = 10/12/14/16/18/20。
func HeroBatch01LydiaReductionPct(lv int32) int32 {
	switch lv {
	case 2:
		return 12
	case 3:
		return 14
	case 4:
		return 16
	case 5:
		return 18
	case 6:
		return 20
	default:
		return 10
	}
}

// HeroBatch01LydiaMustCrit 持有15008302时自身全部技能必定暴击。
// HOOK（主控）：engine_skill.go:713 暴击条件加或分支（保持 !CritForbidden 门）：
func HeroBatch01LydiaMustCrit(holder *CombatFighter) bool {
	if holder == nil {
		return false
	}
	for _, sk := range holder.Skills {
		if sk != nil && sk.OverviewID == 15008302 {
			return true
		}
	}
	return false
}

// HeroBatch01LydiaCoolingReduction S3(15008303)冷却中时减伤百分点，0=不减。
// HOOK（主控）：伤害减免求值处，victim 身上成立时减免 HeroBatch01LydiaCoolingReduction(victim)%。
func HeroBatch01LydiaCoolingReduction(holder *CombatFighter) int32 {
	passive := t12SkillByOverview(holder, 15008302)
	ultimate := t12SkillByOverview(holder, 15008303)
	if ultimate == nil {
		ultimate = t12SkillByOverview(holder, 15008304)
	}
	if passive == nil || ultimate == nil || ultimate.CurrentCD <= 0 {
		return 0
	}
	return HeroBatch01LydiaReductionPct(passive.SkillLevel)
}

// 标记属于战斗单位，由所属战斗锁保护，持续到该单位自己的回合结束。
func HeroBatch01LydiaNoteAttacked(victim *CombatFighter) {
	if HeroBatch01LydiaMustCrit(victim) {
		victim.LydiaBasicAOE = true
	}
}
func HeroBatch01LydiaClearFighter(f *CombatFighter) { f.LydiaBasicAOE = false }
func HeroBatch01LydiaBasicAOE(holder *CombatFighter) bool {
	return HeroBatch01LydiaMustCrit(holder) && holder.LydiaBasicAOE
}

// ---------- 黑影渡鸦克罗娅斯 ----------

// HeroBatch01ChloeHideItem 隐匿 Desc2 载体。
const HeroBatch01ChloeHideItem int32 = 50999505

// HeroBatch01ChloeHiddenState 取隐匿 state（Desc2 50999505 绑定，t278 同源）。
func HeroBatch01ChloeHiddenState(lv int32) (int32, bool) {
	if lv <= 0 {
		lv = 1
	}
	for _, sp := range ActiveBuffSpecsForSkill(15003603, lv) {
		if sp.ItemShowID == HeroBatch01ChloeHideItem && sp.StateID != 0 {
			return sp.StateID, true
		}
	}
	return 0, false
}

// HeroBatch01ChloeKnockBase 基础击退 15%；隐匿追加 25%（合计 40%）。
const (
	HeroBatch01ChloeKnockBase float32 = 0.15
	HeroBatch01ChloeKnockHide float32 = 0.25
)

// HeroBatch01ChloeKnockLocked 15003601 击退落子（调用方须持 e.mu）。
// HOOK（主控）：t113ApplyCastGaugeCooldown 调用点后，条件 sk.OverviewID==15003601，
// hidden=施法者持有隐匿 state，目标变量 castTargets 全体。
func (e *CombatEngine) HeroBatch01ChloeKnockLocked(target *CombatFighter, hidden bool) {
	if target == nil || target.IsDead {
		return
	}
	k := HeroBatch01ChloeKnockBase
	if hidden {
		k += HeroBatch01ChloeKnockHide
	}
	e.addProceedingLocked(target, -k)
}

// HeroBatch01ChloeS2FollowupLocked 隐匿中 S2 追加金乌射流枪（S1同级，额外行动不占回合）。
// HOOK（主控）：15003602 伤害结算后，施法者隐匿成立时调用；调用方须持 e.mu。
func (e *CombatEngine) HeroBatch01ChloeS2FollowupLocked(holder *CombatFighter, targetPos int32) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	lv := int32(1)
	for _, sk := range holder.Skills {
		if sk != nil && sk.OverviewID == 15003602 && sk.SkillLevel > 0 {
			lv = sk.SkillLevel
		}
	}
	hide, ok := HeroBatch01ChloeHiddenState(lv)
	if !ok || !holder.HasBuff(hide) {
		return
	}
	var idx int32 = -1
	for _, i := range skillFWLiveFighterSlots(holder) {
		sk := holder.Skills[i]
		if sk != nil && sk.OverviewID == 15003601 {
			idx = i
			break
		}
	}
	if idx < 0 {
		return
	}
	foes := e.Enemies
	if holder.Side == SideEnemy {
		foes = e.Players
	}
	target := foes[targetPos]
	if target == nil || target.IsDead || target.HP <= 0 {
		target = e.t35FirstLivingEnemyLocked(holder)
	}
	if target == nil {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{actor: holder.ID, actorRef: t35ActorRefForEngineLocked(e, holder), actorRefRequired: true, slot: idx, targetPos: target.Position, key: t35EventKey("b01-chloe", holder.ID, target.Position)})
}

// ---------- 正义伊贝丽丝 15008001 ----------

// HeroBatch01IberisS1Prob 随机增益概率：L1-3 35 / L4 40 / L5-7 50，持续 2 回合。
func HeroBatch01IberisS1Prob(lv int32) int32 {
	switch lv {
	case 4:
		return 40
	case 5, 6, 7:
		return 50
	default:
		return 35
	}
}

// HeroBatch01IberisS1Buff 随机增益落子：配表唯一载荷 50080110（攻击上升）。
// 原文“随机增益”池构成配表无载荷，原证未知；此处用配表唯一列出的增益实现随机落点。
const HeroBatch01IberisS1Buff int32 = 50080110

// HeroBatch01IberisS1Locked 掷骰命中后随机 1 名存活己方（含自身）赋予增益 2 回合。
// HOOK（主控）：engine_skill.go 15008001 伤害结算后调用；调用方须持 e.mu。
// 概率门走 probabilityRoller（测试可注入）；单己方夹具下落点唯一确定。
func (e *CombatEngine) HeroBatch01IberisS1Locked(holder *CombatFighter, lv int32) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	if lv <= 0 {
		lv = 1
	}
	if !e.rollActiveBuffProbabilityLocked(holder, HeroBatch01IberisS1Prob(lv), "hero-batch01:15008001:prob", 0) {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	var allies []*CombatFighter
	for _, pos := range combatPositions() {
		if f := team[pos]; f != nil && !f.IsDead {
			allies = append(allies, f)
		}
	}
	if len(allies) == 0 {
		return
	}
	pick := allies[e.rollUniformIndexLocked(holder, int32(len(allies)), SkillFWRollAxisTargetSelection, "hero-batch01:15008001:pick", "hero-batch01:15008001", 0)]
	spec := BuffSpecFromConfig(HeroBatch01IberisS1Buff, 2)
	if spec == nil {
		return
	}
	spec.Label = "hero-batch01:15008001"
	e.applyBuffLocked(pick.Side, pick.Position, spec)
}
