package combat

// t60：COUNTER(stageparam=3)/ADDITION(stageparam=4) 行动段队列。
// 文本事实：客户端按 stageparam 3/4 入队；1207 四件套反击 20%；1206 2/4/6
// 件援护 4%/8%/12%。时点/目标/伤害文本未明，集中采用最小推断：
//   - 反击：受击存活者对本次攻击者触发一次，伤害取反击者普攻同源单次伤害；
//   - 协战：另一名存活可行动队友对同一目标触发一次，伤害取该队友普攻同源单次伤害。
// 这两条为 text-derived，不冒充原版；不递归触发 COUNTER/ADDITION。

import (
	"fmt"
	"reflect"

	"server/config"
)

const (
	T60CounterRate1207 = 20 // 1207 四件套 20% [原文]
	T60CoopRate2       = 4  // 1206 2 件 4%
	T60CoopRate4       = 8  // 1206 4 件 8%
	T60CoopRate6       = 12 // 1206 6 件 12%
)

type t60Action struct {
	reviveSeq      uint64
	actorOwner     *CombatFighter // counter dedup must not cross a slot replacement
	ordinaryAssist bool           // Help 100701 only. Named assists and follow-ups have their own presentation.
	Stageparam     int32
	ActorSide      UnitSide
	ActorPos       int32
	TargetSide     UnitSide
	TargetPos      int32
	DamageValue    int32
	DmgType        int32 // 必须显式传入（1=普通, 2=闪避, 3=暴击）；禁止零值静默回落。
	FinalHp        int32
	FinalShield    int32
	// 真实行动段必须带被触发技能的 Skillsum/Skillbranch/Skillov，否则客户端
	// CombatDataManager.lua:256-257 取不到表，无法演出。
	SkillSumID    int32
	SkillBranchID int32
	SkillOvID     int32
	DeathList     []DeadUnit
	BatchKey      string // 非空时，t60TakeStagesSettledLocked 将连续同 BatchKey 段合并为单个 CombatStageDataBag
}

func (a t60Action) damageType() int32 {
	if a.DmgType <= 0 {
		panic(fmt.Sprintf("combat: t60Action missing explicit DmgType (stage=%d actor=%s:%d target=%s:%d skillOv=%d dmg=%d)",
			a.Stageparam, a.ActorSide, a.ActorPos, a.TargetSide, a.TargetPos, a.SkillOvID, a.DamageValue))
	}
	return a.DmgType
}

// newT60Action 是生产代码构造 t60Action 的唯一入口：强制要求显式非零 DmgType，防止新技能遗漏暴击类型。
func newT60Action(stageparam int32, actor, target *CombatFighter, sk *CombatSkill, out singleHitOutcome, batchKey string) t60Action {
	if out.DmgType <= 0 {
		ovID := int32(0)
		if sk != nil {
			ovID = sk.OverviewID
		}
		panic(fmt.Sprintf("combat: newT60Action missing explicit DmgType (stage=%d skillOv=%d dmg=%d)", stageparam, ovID, out.Dmg))
	}
	var sumID, branchID, ovID int32
	if sk != nil {
		sumID, branchID, ovID = sk.SumID, sk.BranchID, sk.OverviewID
	}
	return t60Action{
		reviveSeq:     actor.reviveSeq,
		actorOwner:    actor,
		Stageparam:    stageparam,
		ActorSide:     actor.Side,
		ActorPos:      actor.Position,
		TargetSide:    target.Side,
		TargetPos:     target.Position,
		DamageValue:   out.Dmg,
		DmgType:       out.DmgType,
		FinalHp:       target.HP,
		FinalShield:   target.Shield,
		SkillSumID:    sumID,
		SkillBranchID: branchID,
		SkillOvID:     ovID,
		BatchKey:      batchKey,
	}
}

type singleHitActionSpec struct {
	Stageparam       int32
	Actor            *CombatFighter
	Target           *CombatFighter
	Skill            *CombatSkill
	Atk              int32
	Rate             float64
	Kind             oathAttackKind
	HasForcedCrit    bool
	ForcedCrit       bool
	NoMinOneClamp    bool
	BatchKey         string
	NotifySpecialHit bool
}

// queueSingleHitActionLocked 统一单段伤害计算、下限钳制、DmgType 透传、技能 ID 填充、入队与 t114OnSpecialHitLocked 通知。
func (e *CombatEngine) queueSingleHitActionLocked(spec singleHitActionSpec) (singleHitOutcome, bool) {
	if e == nil || spec.Actor == nil || spec.Target == nil {
		return singleHitOutcome{}, false
	}
	atk := spec.Atk
	if atk == 0 {
		atk = spec.Actor.EffectiveAtk()
	}
	var out singleHitOutcome
	if spec.HasForcedCrit {
		out = e.singleHitDamageWithCritAndKindLocked(spec.Actor, spec.Target, atk, spec.Rate, spec.ForcedCrit, spec.Skill, spec.Kind)
	} else {
		out = e.singleHitDamageWithKindLocked(spec.Actor, spec.Target, atk, spec.Rate, spec.Skill, spec.Kind)
	}
	if spec.NoMinOneClamp {
		if out.Dmg <= 0 {
			return out, false
		}
	} else if out.Dmg < 1 {
		out.Dmg = 1
	}
	e.enqueueT60ActionLocked(spec.Stageparam, spec.Actor, spec.Target, spec.Skill, out, spec.BatchKey, spec.NotifySpecialHit)
	return out, true
}

// enqueueT60ActionLocked 将已计算好的 singleHitOutcome 经由 newT60Action 统一入队。
func (e *CombatEngine) enqueueT60ActionLocked(stageparam int32, actor, target *CombatFighter, sk *CombatSkill, out singleHitOutcome, batchKey string, notifySpecialHit bool) {
	if e == nil || actor == nil || target == nil {
		return
	}
	e.t60Actions = append(e.t60Actions, newT60Action(stageparam, actor, target, sk, out, batchKey))
	if e.observations != nil {
		v := BattleEvent{Kind: "reaction", Actor: actor.Position, ActorSide: actor.Side, Target: target.Position, TargetSide: target.Side, Index: stageparam, Counter: stageparam == 3, Value: out.Dmg}
		if sk != nil {
			v.Skill = sk.OverviewID
			v.Slot = sk.SkillPos
		}
		e.observeLocked(v)
	}
	if notifySpecialHit {
		e.t114OnSpecialHitLocked(target, stageparam)
	}
}

var (
	t60Roll           = t52Roll // test injection point (percent 0..100)
	t60RollPermyriad  func(int32) bool
	defaultT60RollPtr = reflect.ValueOf(t52Roll).Pointer()
)

// SetT60RollForTest 供跨包集成测试注入确定性骰子（整数百分数 0..100）。
func SetT60RollForTest(fn func(int32) bool) func() {
	old := t60Roll
	t60Roll = fn
	return func() { t60Roll = old }
}

// SetT60RollPermyriadForTest 供单测注入万分比（0..10000）精度的反击/援助掷骰。
func SetT60RollPermyriadForTest(fn func(int32) bool) func() {
	old := t60RollPermyriad
	t60RollPermyriad = fn
	return func() { t60RollPermyriad = old }
}

// t60RollBasisPointsLocked 以万分比（10000 = 100%）掷骰，保留誓约回击/援护奇数级 0.5% 精度。
// 测试钩子（t60RollPermyriad / t60Roll / t52RollCustom）优先于 10000 端点短路；
// 生产回退走当前战斗单场确定性 RNG（SkillFWDrawBasisPoints），确保同种子双跑完全一致。
func (e *CombatEngine) t60RollBasisPointsLocked(target *CombatFighter, permyriad int32, cause string, ordinal uint16) bool {
	if permyriad <= 0 {
		return false
	}
	if t60RollPermyriad != nil {
		return t60RollPermyriad(permyriad)
	}
	if isCustomWrapperOverT52(t60Roll) || isT52RollCustom() {
		return t60Roll(permyriad / 100)
	}
	if permyriad >= 10000 {
		return true
	}
	if e != nil {
		return e.SkillFWLiveLocked().rollBasisPointsLocked(target, permyriad, SkillFWRollAxisTrigger, cause, cause, ordinal)
	}
	return skillFWCompatInt32n(10000) < permyriad
}

// t60UsableBasicSkill 返回单位可用于常规反击/协战/追加的普攻/主动技能：
// 优先取 1 号槽；若 1 号槽被被动（如 15003086）占槽或缺少 SumID/BranchID，则按槽位升序
// 顺延首个合法主动技能，避免把 level1={} 被动当作 6018 动作 ID 入队。
func t60UsableBasicSkill(f *CombatFighter) *CombatSkill {
	return t60ReactionSkill(f, false)
}

func t60ReactionSkill(f *CombatFighter, basicOnly bool) *CombatSkill {
	if f == nil || len(f.Skills) == 0 {
		return nil
	}
	resolveUsable := func(sk *CombatSkill) *CombatSkill {
		if sk == nil || sk.IsPassive {
			return nil
		}
		if sk.SumID > 0 && sk.BranchID > 0 {
			return sk
		}
		if sk.OverviewID > 0 {
			lv := sk.SkillLevel
			if lv <= 0 {
				lv = 1
			}
			if mgr := config.GetConfigManager(); mgr != nil {
				if rs := mgr.ResolveSkill(sk.OverviewID, lv); rs != nil && !rs.IsPassive && rs.SumID > 0 && rs.BranchID > 0 {
					cloned := *sk
					cloned.SumID = rs.SumID
					cloned.BranchID = rs.BranchID
					return &cloned
				}
			}
		}
		return nil
	}
	if s1 := f.Skills[1]; s1 != nil && (!basicOnly || s1.SkillPos == 0 || s1.SkillPos == 1) {
		if u := resolveUsable(s1); u != nil {
			return u
		}
	}
	slots := t114SortedSlots(f)
	for _, slot := range slots {
		if sk := f.Skills[slot]; sk != nil && sk.SkillPos == 1 {
			if u := resolveUsable(sk); u != nil {
				return u
			}
		}
	}
	if basicOnly {
		return nil
	}
	for _, slot := range slots {
		if u := resolveUsable(f.Skills[slot]); u != nil {
			return u
		}
	}
	return nil
}

func t60BasicSkillIDs(f *CombatFighter) (int32, int32, int32) {
	if sk := t60UsableBasicSkill(f); sk != nil {
		return sk.SumID, sk.BranchID, sk.OverviewID
	}
	return 0, 0, 0
}

// l04QueueDuelReactionLocked 把一次「决斗狂热」追击/援护/反击交给 t60 唯一结算与投影。
// action 的身份必须取触发者当前持有的具名槽，基础版、专武变体和周回版因此共用同一条链，
// 不会拿普通版低级 ID 替代周回 held 行。
func (e *CombatEngine) l04QueueDuelReactionLocked(actor, target *CombatFighter, stageparam int32, out singleHitOutcome) bool {
	if e == nil || actor == nil || target == nil || out.Dmg <= 0 || actor.IsDead || target.IsDead {
		return false
	}
	carrier := l04DuelCarrierSlot(actor)
	if carrier == nil || carrier.SumID <= 0 || carrier.BranchID <= 0 || carrier.OverviewID <= 0 {
		return false
	}
	e.enqueueT60ActionLocked(stageparam, actor, target, carrier, out, "", false)
	return true
}

func (e *CombatEngine) t60QueueCounterLocked(victim, attacker *CombatFighter) {
	e.t60QueueCounterForHitLocked(victim, attacker, false)
}

func (e *CombatEngine) t60QueueCounterForHitLocked(victim, attacker *CombatFighter, incomingCrit bool) {
	if e == nil || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead {
		return
	}
	if t225HasControl(victim) {
		return
	}
	if e.BattleType == 18 && !e.shadowSim && victim.Position > 0 && victim.Position < 16 {
		e.ensureRTABeliefLocked().units[e.rtaBeliefSlotIdxLocked(victim.Side)][victim.Position].opportunities++
	}
	counterRate := victim.Counter + victim.T114CounterBonus + superCatCounterPermyriad(victim) + fighterCounterRateBuffPermyriad(victim) + oathCounterPermyriad(victim)
	if counterRate <= 0 {
		return
	}
	// t114 G21b + 誓约回击/增益反击/减益反击/背水一战：以万分比（1/10000）掷骰，保留奇数级 0.5% 精度。
	if !e.t60RollBasisPointsLocked(victim, counterRate, "t60:counter", 0) {
		return
	}
	e.observeRTACounterLocked(victim)
	// HERO-P0-02: SP 蕾拉 (15021502/05/08/10) 反击时用「裂隙箭雨」替代普攻反击，
	// 严格在反击率掷骰通过且未受控/未封被动后触发一次，杜绝必反与双反击。
	if _, slot := t35LifestealProfileSlot(victim); slot != 0 && !e.passivesDisabled && !e.fighterHasPassiveLockLocked(victim) {
		if e.applyLifestealCounterLocked(victim, attacker) {
			e.t114OnSpecialHitLocked(attacker, 3)
			e.t216MeiCounterHealLocked(victim)
			e.wbFieldRuleOnCounterHitLocked(victim, attacker)
			return
		}
	}
	// 猎犬蕾拉 S2（15000202）：反击时使用「自锐性航弹」(15000205) 替代普攻反击，
	// 与 SP 蕾拉 HERO-P0-02 同构，仅在真实反击率掷骰通过且未受控/未封被动后触发。
	if !e.passivesDisabled && !e.fighterHasPassiveLockLocked(victim) && e.b03LeilaCounterLocked(victim, attacker) {
		e.t114OnSpecialHitLocked(attacker, 3)
		e.t216MeiCounterHealLocked(victim)
		e.wbFieldRuleOnCounterHitLocked(victim, attacker)
		return
	}
	if sk := b26NamedCounterSkill(victim); sk != nil {
		// 同一暴击由原受暴击入口保证一次；普通命中成功骰后用真持有具名版。
		if !incomingCrit {
			before := len(e.t60Actions)
			e.b26QueueNamedCounterLocked(victim, attacker, sk, false)
			if len(e.t60Actions) == before {
				return
			}
		}
		e.t114OnSpecialHitLocked(attacker, 3)
		e.t216MeiCounterHealLocked(victim)
		e.wbFieldRuleOnCounterHitLocked(victim, attacker)
		return
	}
	// t16 H8：原文「反击时，使用「决斗狂热」进行攻击」——持有基础、专武或周回具名载体时
	// 反击按该 held 行原文结算，并替掉普攻倍率与暴击结果。
	var duelOut singleHitOutcome
	duelQueued := false
	hasDuelOut := false
	if t16IsDuelCarrier(victim) {
		// B03-G04（t25）：反击是「决斗狂热」三来源之一（专武 912/913 +10%、914 +20%）。
		if dd, ok := e.l04DuelStrikeLocked(victim, attacker, l04DuelSrcCounter); ok {
			duelOut = dd
			hasDuelOut = true
			duelQueued = e.l04QueueDuelReactionLocked(victim, attacker, 3, duelOut)
		}
	}
	if !duelQueued {
		basicSk := t60UsableBasicSkill(victim)
		if hasDuelOut {
			if duelOut.Dmg < 1 {
				duelOut.Dmg = 1
			}
			e.enqueueT60ActionLocked(3, victim, attacker, basicSk, duelOut, "", false)
		} else {
			e.queueSingleHitActionLocked(singleHitActionSpec{
				Stageparam: 3, Actor: victim, Target: attacker, Skill: basicSk,
				Rate: 1.0, Kind: oathAttackCounter,
			})
		}
	}
	// t114 G20：友方受到单体反击时持有者推条（15010911/12，每 3 回合 1 次）。
	e.t114OnSpecialHitLocked(attacker, 3)
	// t216：15015613/15015614「自身进行反击时，为全体己方目标恢复 15% 自身最大生命值的血量」。
	// 挂在真实反击成立之后（同一 t60Roll 已通过），不新增掷骰、不新增事件。
	e.t216MeiCounterHealLocked(victim)
	e.wbFieldRuleOnCounterHitLocked(victim, attacker)
}

// t16DuelAppendPerMille 原文「援护攻击概率提升 7%」在 AG 属性 9（append）上的增量：
// t155 实测本被动本人 +70 千分比（=7pp）；base 10000069=30‰、套装 1206=40/80/120‰。
const t16DuelAppendPerMille = int32(70)

// t16AssistAppendPermille 该单位援护攻击率的千分比（含装备/套装）；任一「决斗狂热」
// 具名载体（含周回 15006906）再 +70‰。
func t16AssistAppendPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	base := int32(0)
	if f.AppendKnown {
		base = f.Append
	}
	// 原有「援护攻击概率提高 N%」状态加成（BuffAttrAppend，千分比）走**同一个** consumer，
	// 不只 base+70：解析器 config/buff_modifier.go:129-130 已把名词映射到该属性。
	p := effectiveFlatAttrFighter(base, f, config.BuffAttrAppend, 0)
	if t16IsDuelCarrier(f) {
		p += t16DuelAppendPerMille
	}
	p += superCatAppendPermille(f)
	return p
}

// MaxNormalAssistRateBasisPoints is the normal assist attack rate cap (20% = 2000 bp),
// matching HelpData 100701 desc10 ("单个角色的援护攻击率上限最高为20%") and
// SystemconfigData_Xls[99900107].data1 = 200 (permille).
const MaxNormalAssistRateBasisPoints int32 = 2000

// t16AssistRatePermyriad 把本人 append 换成万分比（10000 = 100%），保留誓约援护奇数级 0.5% 精度。
func t16AssistRatePermyriad(ally, actor *CombatFighter) int32 {
	if ally == nil {
		return 0
	}
	p := t16AssistAppendPermille(ally)
	if ally.AppendKnown || p > 0 {
		bp := p * 10
		if bp > MaxNormalAssistRateBasisPoints {
			bp = MaxNormalAssistRateBasisPoints
		}
		return bp
	}
	bp := t60SuitCoopRate(actor) * 100
	if bp > MaxNormalAssistRateBasisPoints {
		bp = MaxNormalAssistRateBasisPoints
	}
	return bp
}

// t16AssistRatePercent 把本人 append 换成 t60Roll 的百分数档位；未接线（append==0）时
// 回落既有套装 coop 载体（生产路径 append>0 不会走到这里，因此不会与属性双算）。
func t16AssistRatePercent(ally, actor *CombatFighter) int32 {
	return t16AssistRatePermyriad(ally, actor) / 100
}

// t60SuitCoopRate 旧载体：1206 协同作战套装档位（2/4/6 件 → 4/8/12%）。
func t60SuitCoopRate(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	rate := int32(0)
	for _, id := range f.SuitBuffs {
		switch id {
		case SuitBuffCoop1:
			if rate < T60CoopRate2 {
				rate = T60CoopRate2
			}
		case SuitBuffCoop2:
			if rate < T60CoopRate4 {
				rate = T60CoopRate4
			}
		case SuitBuffCoop3:
			if rate < T60CoopRate6 {
				rate = T60CoopRate6
			}
		}
	}
	return rate
}

func (e *CombatEngine) t60QueueAdditionLocked(actor, target *CombatFighter) {
	if e == nil || actor == nil || target == nil || actor.IsDead || target.IsDead || actor.Side == target.Side {
		return
	}
	team := e.teamForSideLocked(actor.Side)
	// t16 H8（t155 已证）：援护概率归**实际援护者本人**——不是发起普攻者，也不是全队。
	// 选中域沿用既有顺序（不新增选人策略），选中谁就用谁自己的综合概率 P0 掷**同一次** roll：
	//   P0 = 该单位 AG 属性 9 append（千分比；ag_attr.go:531 meta.Append + 装备/套装
	//        equipFixedFor，套装 1206 的 40/80/120‰ 已经进来，**不再另加** SuitCoop 4/8/12）；
	//   持有任一「决斗狂热」具名载体者 P0 + 70‰（+7pp，见 t16DuelAppendPerMille）。
	// 不另掷 7%：旧写法 P+(1-P)*7% 会把概率放大，超出原文。
	// 属性未接线（Append==0）的旧夹具/旧档回落到既有 SuitBuffs 载体，避免同一加成双算。
	// t15：位置空间统一走 combatPositions()（1..9）。旧写法 1..4 会漏掉
	// 5/6 号敌人 —— 它们同样在 teamForSideLocked 返回的 map 里，能被打、能计胜负。
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally == actor || ally.IsDead || IsFighterStunned(ally) || fighterHasSkillLock(ally) {
			continue
		}
		basicSk := t60ReactionSkill(ally, true)
		if basicSk == nil {
			continue
		}
		// HOOK_B02（组02 t14）：布鲁援助率加成；常规援助率封顶 20%（99900107 = 200‰ = 2000bp）。
		rateBp := t16AssistRatePermyriad(ally, actor) + b02BruluAssistRateBonus(ally)*100
		if rateBp > MaxNormalAssistRateBasisPoints {
			rateBp = MaxNormalAssistRateBasisPoints
		}
		// B03-G04（t25）：1500691x「自身进入援助攻击概率提升至 100% 的状态」——原文是「提升至」，
		// 显式豁免常规 20% 上限，直接置 10000，命中后由下面的清除点消费。
		if ally.L04AssistRateUp {
			rateBp = 10000
		}
		if rateBp <= 0 || !e.t60RollBasisPointsLocked(ally, rateBp, "t60:assist", uint16(pos)) {
			continue // 该候选本人概率未命中：不产生援助，继续看下一个候选（不额外掷 7%）
		}
		prevAssist := e.executingAssist
		e.executingAssist = true
		dualFired := e.phase2bMamiTryAssistDualFireLocked(ally, target)
		e.executingAssist = prevAssist
		if dualFired {
			return
		}
		// t35：援助者若持有「裂隙箭雨」profile（SP蕾拉 15021502/05/08/10），按原文
		// 「自身将会使用「裂隙箭雨」进行援助攻击」以该队友本体真实结算一次（stageparam=4）。
		// 这里不再叠加一条 t60 基础攻击投影，避免同一次援助出现两段伤害演出；
		// 受击侧也不再触发援助（那只该有 COUNTER 一次），见 skillfw_live_reactions.go。
		e.executingAssist = true
		lifestealAssist := e.applyLifestealAdditionLocked(ally, target)
		e.executingAssist = prevAssist
		if lifestealAssist {
			e.t114OnSpecialHitLocked(target, 4)
			ally.L04AssistRateUp = false
			return
		}
		// 猎犬蕾拉 S2（15000202）：援护攻击时使用「自锐性航弹」(15000205) 替代普攻援护。
		if !e.passivesDisabled && !e.fighterHasPassiveLockLocked(ally) {
			e.executingAssist = true
			leilaAssist := e.b03LeilaAssistLocked(ally, target)
			e.executingAssist = prevAssist
			if leilaAssist {
				e.t114OnSpecialHitLocked(target, 4)
				ally.L04AssistRateUp = false
				return
			}
		}
		// t16 H8：原文「援护攻击时，使用「决斗狂热」进行攻击」——援助者持有基础、
		// 专武或周回具名载体时按自己的 held 行结算并保留真实暴击类型。
		var duelOut singleHitOutcome
		duelQueued := false
		hasDuelOut := false
		if t16IsDuelCarrier(ally) {
			// B03-G04（t25）：援护攻击是「决斗狂热」三来源之一（专武 912/913 +10%、914 +20%）。
			if dd, ok := e.l04DuelStrikeLocked(ally, target, l04DuelSrcAssist); ok {
				duelOut = dd
				hasDuelOut = true
				duelQueued = e.l04QueueDuelReactionLocked(ally, target, 4, duelOut)
			}
		}
		if !duelQueued {
			if hasDuelOut {
				if duelOut.Dmg < 1 {
					duelOut.Dmg = 1
				}
				e.enqueueT60ActionLocked(4, ally, target, basicSk, duelOut, "", false)
			} else {
				if _, queued := e.queueSingleHitActionLocked(singleHitActionSpec{
					Stageparam: 4, Actor: ally, Target: target, Skill: basicSk,
					Rate: 1.0, Kind: oathAttackAssist,
				}); queued {
					e.t60Actions[len(e.t60Actions)-1].ordinaryAssist = true
				}
			}
		}
		// t114 G20：友方受到单体追加/援助时持有者推条（15010911/12）。
		e.t114OnSpecialHitLocked(target, 4)
		// HOOK_B02（组02 t14）：援助中布鲁 S1 防御下降（概率+25pp；仅布鲁援助者，其余零影响）。
		e.b02BruluAssistS1DebuffLocked(ally, target)
		// B03-G04（t25）：原文「自身使用援助攻击后清除援助攻击概率提升状态」——真正打出这一击
		// 才清除（未选中/未命中分支在上面已 continue，不受影响）。
		ally.L04AssistRateUp = false
		return
	}
}
