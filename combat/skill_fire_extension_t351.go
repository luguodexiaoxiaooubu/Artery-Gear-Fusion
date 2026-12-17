package combat

// skill_fire_extension_t351：SP克拉丽丝「火力延伸」战斗实现（t351）。
//
// 原文依据：client_dump/configs_lua/I18nData_Xls_1.lua 行 1505-1510（302）、
// 1544-1549（305）、1557-1562（306）、1570-1575（307）、1583-1588（308）、
// 1596-1601（309）、1609-1614（310）。配表依据见 skilltext/fire_extension_t351.go
// 头注释（Skilloverview lvNDesc2 / BuffstateData / cpGain）。
//
// 42 格：基础 74.2%、每减益 +15%、速度下降/眩晕/宕机各持续 1 回合；
// 眩晕 302/305/306/307 系 60/60/70/70/85/85，308/309/310 系 75/75/85/85/100/100；
// 宕机全系 20/25/25/30/30/40。
//
// 精确倍率：主段伤害乘区 = 配置技能倍率 × 目标减益数放大；文案 74.2% 只作展示，
// 生产结算以 skilltext.FireExtension* 表 + t35DebuffCount（bsType==2 结构化口径）为准。
//
// 接线（共享入口由主控串行接入，本文件只提供被调函数，不改共享文件）：
//   hook A：engine_skill.go applyActiveSkillBuffsLocked 之后、stagePostStates 快照
//     之前调用 T351AfterAttackLocked（追加攻击 + 攻击段三态 + 310 条件重置）。
//   hook B：engine_skill.go 主伤害循环 removeDowntimeOnDamageLocked 之前加
//     !T351KeepsDowntime(actor, sk)（火力延伸本段不解除宕机；t64 追加段天然不解）。
//   hook C：active_buffs.go 读出 specs 后，若 T351OwnsDesc2Payload 为真则跳过通用
//     循环，改调 T351ApplyExtensionStatesLocked（攻击段只落慢速/眩晕/宕机三态；
//     攻击下降/不可强化归能量句，由 T351ConsumeEnergyLocked 在回合开始消费）。
// 回合开始能量句：timeline/t225 分发处对每个持有者调 T351ConsumeEnergyLocked。
// 开战 100 能量：t216 通用「关卡开始时基础能量」已覆盖（lifecycle_text_t216_lanes.go），
//   本文件不重复发放，只提供 T351AttachAccLocked（305+ 开战命中/状态命中 25%）。
// 追加段走既有 t60 Stageparam=4 → t60TakeStagesSettledLocked 同一 6018 fightlist，
// 不新开 goroutine，不公开 ExecuteExtraSkill；伤害经 singleHitDamageLocked + 入队，
// 落血经 t64ApplyAuxDamageLocked（该漏斗不调 removeDowntimeOnDamageLocked）。

import (
	"server/skilltext"
)

// 火力延伸 7 技能 ID。
const (
	t351SkillRank1    int32 = 15019305
	t351SkillRank2    int32 = 15019306
	t351SkillRank3    int32 = 15019307
	t351SkillRank4    int32 = 15019308
	t351SkillRank5    int32 = 15019309
	t351SkillRank6    int32 = 15019310
	t351BurstCore     int32 = 15019303
	t351BurstCoreRank int32 = 15019304 // 同名原版核心（RANK/觉醒分支，310 重置识别用）
	t351StateDown     int32 = 50000221
	t351StateStun     int32 = 50000201
	t351StateSlow     int32 = 50000049
	t351StateAtkDn    int32 = 50000017
	t351StateNoBuff   int32 = 50000271
)

// T351IsFireExtensionSkill 是否火力延伸 7 技能之一。
func T351IsFireExtensionSkill(ovID int32) bool { return skilltext.FireExtensionIsFamily(ovID) }

// T351HoldsFireExtension 返回持有者身上的火力延伸技能（被动 302/305/306 与
// 主动 307-310 两种持有方式都支持，不按 RANK 展示猜装配）。
func T351HoldsFireExtension(f *CombatFighter) (*CombatSkill, bool) {
	if f == nil {
		return nil, false
	}
	for _, sk := range f.Skills {
		if sk != nil && T351IsFireExtensionSkill(sk.OverviewID) && sk.SkillLevel >= 1 && sk.SkillLevel <= 6 {
			return sk, true
		}
	}
	return nil, false
}

// T351OwnsDesc2Payload hook C 门：该技能该等级的 Desc2 五项由完整句消费者接管。
func T351OwnsDesc2Payload(ovID, level int32) bool {
	return T351IsFireExtensionSkill(ovID) && level >= 1 && level <= 6
}

// T351KeepsDowntime hook B 谓词：火力延伸本段 + 压制攻势 S1 + 爆裂核心 303/304
// 本段伤害不解除宕机（原文三处"不会使攻击目标解除宕机状态"：302 系、15019301、15019303/304）。
func T351KeepsDowntime(actor *CombatFighter, sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	if sk.OverviewID == h05SPClariceS1 || sk.OverviewID == t351BurstCore || sk.OverviewID == t351BurstCoreRank {
		return true
	}
	return T351IsFireExtensionSkill(sk.OverviewID)
}

// T351HasDowntime 目标是否处于宕机（50000221，或 bsInfluence==5101 的同族行）。
func T351HasDowntime(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if b.StateID == t351StateDown || isDowntimeBuffState(b.StateID) {
			return true
		}
	}
	return false
}

// T351ExtensionRate 追加/主段单目标伤害乘区 = 0.742 × (1 + 0.15 × 目标减益数)。
func T351ExtensionRate(target *CombatFighter) float64 {
	base := skilltext.FireExtensionBaseRatePct() / 100.0
	per := skilltext.FireExtensionPerDebuffPct() / 100.0
	return base * (1 + per*float64(t35DebuffCount(target)))
}

// t351FoesOf 取 actor 对立阵营存活池。
func t351FoesOf(e *CombatEngine, actor *CombatFighter) []*CombatFighter {
	var pool map[int32]*CombatFighter
	if actor.Side == SideEnemy {
		pool = e.Players
	} else {
		pool = e.Enemies
	}
	out := make([]*CombatFighter, 0, len(pool))
	for _, f := range pool {
		if f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	return out
}

// t351AnyFoeDowntime 是否存在处于宕机状态的敌方目标。
func t351AnyFoeDowntime(e *CombatEngine, actor *CombatFighter) bool {
	for _, f := range t351FoesOf(e, actor) {
		if T351HasDowntime(f) {
			return true
		}
	}
	return false
}

// T351ApplyStateLocked 单状态落点：概率门 → 统一抵抗门（无视抗性跳过；type1/3/护盾永不抵抗）→ 配表规格施加。
func (e *CombatEngine) T351ApplyStateLocked(caster, target *CombatFighter, stateID int32, prob int32, ignoreResist bool) bool {
	if e == nil || caster == nil || target == nil || target.IsDead {
		return false
	}
	if !e.rollT52PercentLocked(target, prob, "t351:"+itoa32(stateID)+":prob", uint16(target.Position)) {
		return false
	}
	return e.applyStateWithResistGateLocked(caster, target, stateID, prob, 1, stateApplyOptions{
		Cause:         "t351:" + itoa32(stateID) + ":resist",
		Ordinal:       uint16(target.Position),
		Label:         "t351:" + itoa32(stateID),
		IgnoreResist:  ignoreResist,
		LegacyHostile: true,
	})
}

// T351ApplyExtensionStatesLocked hook C 完整句消费者（攻击段）：
// 全体慢速必中；宕机目标按表概率追加眩晕；全体按表概率追加宕机；持续均为 1 回合。
// 攻击下降/不可强化归能量句，不在这里落点。
func (e *CombatEngine) T351ApplyExtensionStatesLocked(actor *CombatFighter, targets []*CombatFighter, ovID, level int32) int {
	stunP, ok1 := skilltext.FireExtensionStunProb(ovID, level)
	downP, ok2 := skilltext.FireExtensionDowntimeProb(ovID, level)
	if !ok1 || !ok2 {
		return 0
	}
	hadDown := make(map[*CombatFighter]bool, len(targets))
	for _, t := range targets {
		if t != nil && !t.IsDead {
			hadDown[t] = T351HasDowntime(t)
		}
	}
	applied := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if e.T351ApplyStateLocked(actor, t, t351StateSlow, 100, false) {
			applied++
		}
		if hadDown[t] {
			if e.T351ApplyStateLocked(actor, t, t351StateStun, stunP, false) {
				applied++
			}
		}
		if e.T351ApplyStateLocked(actor, t, t351StateDown, downP, false) {
			applied++
		}
	}
	return applied
}

// T351AfterAttackLocked hook A（兼容壳）：等价于 T351AfterActiveAttackLocked(..., isExtra=false)。
func (e *CombatEngine) T351AfterAttackLocked(actor *CombatFighter, sk *CombatSkill, mainTarget *CombatFighter, res *SkillExecutionResult) {
	e.T351AfterActiveAttackLocked(actor, sk, mainTarget, res, false)
}

// T351AfterActiveAttackLocked hook A：自身主动攻击后，若主目标处于宕机且持有火力延伸，
// 则以真 profile 走 t35 队列追加（executeSkillWithOverrideLocked 统一执行
// HP/护盾/暴击/死亡/状态；三态由通用 Desc2 通道随 profile 施加，不再手算 t60）。
// isExtra=true（追加/反击/援助域）直接返回：extra 不能递归触发主动 afterattack。
// 追加可获得能量（CP，手动补：额外行动域不充能）；310 三条件成立则重置爆裂核心并推条 35%。
// 返回本次是否已执行过 310 核心重置，避免主施放 15019310 再触发一次双推 +70%（HERO-P1-10）。
func (e *CombatEngine) T351AfterActiveAttackLocked(actor *CombatFighter, sk *CombatSkill, mainTarget *CombatFighter, res *SkillExecutionResult, isExtra bool) bool {
	if isExtra {
		return false
	}
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) {
		return false
	}
	hs, ok := T351HoldsFireExtension(actor)
	if !ok {
		return false
	}
	if mainTarget == nil || mainTarget.IsDead || !T351HasDowntime(mainTarget) {
		return false
	}
	profile, slot := T351ExtensionProfile(actor)
	if profile == nil || slot == 0 {
		return false
	}
	e.t35RunExtraLocked(t35ExtraReq{actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: mainTarget.Position,
		skill: profile, key: t35EventKey("t351extra", actor.ID, mainTarget.ID)})
	// 追加攻击时能够获得能量：按持有技能 cpGain 回能（302/305=10，其余=20，配表值）。
	if hs.CPGain > 0 && actor.BaseCP > 0 {
		actor.CP += hs.CPGain
		if actor.CP > actor.BaseCP {
			actor.CP = actor.BaseCP
		}
	}
	// 310：追加攻击后三条件成立则重置爆裂核心 CD 并推自身 35%（HERO-P1-10：单次施放至多一次）。
	if hs.OverviewID == t351SkillRank6 && e.t351TripleCondLocked(actor) {
		e.t351ResetBurstCoreLocked(actor, res)
		return true
	}
	return false
}

// t351TripleCondLocked 310 条件：存在宕机目标、敌方全体均有减益、有目标减益数≥3。
func (e *CombatEngine) t351TripleCondLocked(actor *CombatFighter) bool {
	foes := t351FoesOf(e, actor)
	if len(foes) == 0 {
		return false
	}
	anyDown := false
	anyThree := false
	for _, f := range foes {
		n := t35DebuffCount(f)
		if n < 1 {
			return false
		}
		if n >= 3 {
			anyThree = true
		}
		if T351HasDowntime(f) {
			anyDown = true
		}
	}
	return anyDown && anyThree
}

// t351ResetBurstCoreLocked 重置爆裂核心（15019303 及同名 15019304 原版核心）冷却并推自身行动条 35%。
func (e *CombatEngine) t351ResetBurstCoreLocked(actor *CombatFighter, res *SkillExecutionResult) {
	for _, slot := range t114SortedSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil || (sk.OverviewID != t351BurstCore && sk.OverviewID != t351BurstCoreRank) {
			continue
		}
		sk.CurrentCD = 0
		actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
		if res != nil {
			if entry := buildCdlistEntry(actor, sk, e.Players, e.Enemies); entry != nil {
				res.CooldownUpdates = append(res.CooldownUpdates, entry)
			}
		}
	}
	e.addProceedingLocked(actor, 0.35)
}

// T351OnAllyPostAttackLocked 309/310：除自身外友方攻击后，若有宕机敌方则推自身 15%。
func (e *CombatEngine) T351OnAllyPostAttackLocked(holder, attacker *CombatFighter) {
	if e == nil || holder == nil || attacker == nil || holder.IsDead || holder == attacker || e.passivesDisabled || e.fighterHasPassiveLockLocked(holder) {
		return
	}
	if holder.Side != attacker.Side {
		return
	}
	hs, ok := T351HoldsFireExtension(holder)
	if !ok || !skilltext.FireExtensionHasAllyPush(hs.OverviewID) {
		return
	}
	if !t351AnyFoeDowntime(e, holder) {
		return
	}
	e.addProceedingLocked(holder, 0.15)
}

// T351ConsumeEnergyLocked 回合开始能量句（任意角色回合开始时对持有者调用）：
// 自身能量≥100 则清零，并赋予全体敌方攻击力下降 + 不可强化各 1 回合
// （306+ 无视抗性；302/305 走抵抗门）。
func (e *CombatEngine) T351ConsumeEnergyLocked(holder *CombatFighter) bool {
	if e == nil || holder == nil || holder.IsDead || e.passivesDisabled || e.fighterHasPassiveLockLocked(holder) {
		return false
	}
	hs, ok := T351HoldsFireExtension(holder)
	if !ok || holder.CP < 100 {
		return false
	}
	holder.CP = 0
	ignoreResist := skilltext.FireExtensionIgnoresResist(hs.OverviewID)
	for _, f := range t351FoesOf(e, holder) {
		e.T351ApplyStateLocked(holder, f, t351StateAtkDn, 100, ignoreResist)
		e.T351ApplyStateLocked(holder, f, t351StateNoBuff, 100, ignoreResist)
	}
	return true
}

// 305+ 的状态命中与物理命中率均提升 25%（I18nData_Xls_1.lua:1544-1614）：
//   - 状态命中直接进入 EffectiveAcc（buff_query.go:662），不生成可驱散状态；
//   - 物理命中率由 T351IntrinsicHitRateBonus / sp_group_b_fix.go HitRateDelta 接入攻击命中-回避检定。
func T351IntrinsicAccBonus(holder *CombatFighter) int32 {
	hs, ok := T351HoldsFireExtension(holder)
	if ok && skilltext.FireExtensionHasAccBuff(hs.OverviewID) {
		return 250
	}
	return 0
}

// T351IntrinsicHitRateBonus 返回 305+ 火力延伸提供的常驻物理命中率加成（千分比：250 = +25%）。
func T351IntrinsicHitRateBonus(holder *CombatFighter) int32 {
	return T351IntrinsicAccBonus(holder)
}
