package combat

// t226 族 2：15100311/312/313「掩护应用」四句 + 15000418/420「海妖莺歌」回归后强化。
//
// 原文（I18n Skilloverview_lv1Desc_15100311 / _15100312 / _15100313，逐级只有 L1）：
//
//	自身受到暴击攻击时，反射自身受到伤害的 30/45/70%。为友军分担 20% 伤害，
//	且自身每受到 4 次单体攻击，为除自身外的友军赋予〈攻击力上升〉和〈防御力上升〉状态，持续 2 回合。
//	自身回合外，有敌方目标死亡时，清空自身技能的冷却时间并推进自身行动条 50%。
//
// 配表事实（tools/query_config.py 实测，见 VERIFY 记录）：
//   - 15100311/312/313：isPassive=1, skillPos=2, maxLevel=1, level1={}（无 Desc1 itemshow）；
//     lv1Passive=[150100302,150100305,150100306,150100309,150100310]，五个 state 的
//     buffItemShow 全为 0、bsType=0、无属性列 ⇒ **纯逻辑标记位**，四句数值只能取原文。
//   - 「攻击力上升/防御力上升」的授予载体在技能绑定点没有给出（Desc1/Desc2 皆空），
//     因此按 Itemshow 语义取通用载体：50999052(buffItemShow=50999001 攻击力上升)、
//     50999053(buffItemShow=50999002 防御力上升)，两者 bsType=1。**这是工程约定**：
//     原版具体 state id 未在配置层暴露，运行时用 GetBuffState 校验 itemshow 一致，不一致则
//     不自造（返回 0，等于不授予并留日志）。
//
// 15000418/420（傀儡之王妮欧_2技能_RANK4/RANK6 变体，isPassive=0 但语义是被动强化）：
//
//	15000418：「因〈海妖莺歌〉的被动效果 回归战场 时，在自身下回合开始时，
//	          分别有 20% 的概率为自身赋予〈攻击力上升〉和〈暴击伤害上升〉状态，持续 2 回合。」
//	15000420：「…赋予…的概率提升，由 20% 的概率提升至 50% 的概率。」
//
// 配表载体（实测）：15000418 lv1Passive=[50004440]；15000420 lv1Passive=[50004510,50004480]；
// 15000409 lv1..5 passive 依次含 50004440/50004441/50004442 + 50004480（回归主技能变体）。
// Desc2 授予状态：15000418 → 40102124(show 50999001 攻击力上升, dur 2) / 40102125(show 50999004 暴伤, dur 2)。
// 回归本体（HP 比例/推条/能量/CD）不在本族：由既有 t114LethalReturnLocked 落地，
// 本族只是在同一次回归上挂「下回合开始」的授予标记，不新造事件、不默认复活。

import (
	"regexp"

	"server/config"
)

var (
	// t226Family15100Skills 15100311/312/313 三档（maxLevel 均为 1，数值只在原文里）。
	t226Family15100Skills = []int32{15100311, 15100312, 15100313}
	// t226ReturnGrantSkills 15000418（基础 20%）与其 RANK6 升级 15000420（提升至 50%）。
	t226ReturnGrantSkills = []int32{15000418, 15000420}
)

const (
	// t226AtkUpItemShowItemshow「攻击力上升」；t226DefUpItemShow「防御力上升」。
	t226AtkUpItemShow int32 = 50999001
	t226DefUpItemShow int32 = 50999002
	// t226GenericAtkUpState / t226GenericDefUpState 上述 Itemshow 的通用载体（运行时校验）。
	t226GenericAtkUpState int32 = 50999052
	t226GenericDefUpState int32 = 50999053
)

var (
	reT226FamShare   = regexp.MustCompile("为友军分担\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*伤害")
	reT226FamReflect = regexp.MustCompile("受到暴击攻击时，反射自身受到伤害的\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reT226FamHits    = regexp.MustCompile("每受到\\s*([0-9]+)\\s*次单体攻击")
	reT226FamDur     = regexp.MustCompile("持续\\s*([0-9]+)\\s*回合")
	reT226FamPush    = regexp.MustCompile("推进自身行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reT226RetProb    = regexp.MustCompile("分别有\\s*([0-9]+)\\s*%\\s*的概率")
	reT226RetUpProb  = regexp.MustCompile("由\\s*([0-9]+)\\s*%\\s*的概率提升至\\s*([0-9]+)\\s*%")
)

// t226LevelLegal 合法等级门：超过配表 maxLevel 的等级一律不解析（原文取源会回落到别的等级，
// 那就是「近填」，与 t103 §46-53 同一道门）。
func t226LevelLegal(ovID, level int32) bool {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return true
	}
	o, ok := mgr.GetSkillOverview(ovID)
	if !ok || o == nil {
		return false
	}
	return level >= 1 && level <= o.MaxLevel
}

// t226FamilyJoined 拼接持有者身上 15100311 族的 exact-level 原文（未持有 ⇒ 空串）。
func t226FamilyJoined(f *CombatFighter) string {
	if f == nil {
		return ""
	}
	for _, ov := range t226Family15100Skills {
		sk := t12SkillByOverview(f, ov)
		if sk == nil {
			continue
		}
		if !t226LevelLegal(sk.OverviewID, sk.SkillLevel) {
			continue
		}
		if joined := t226Joined(sk.OverviewID, sk.SkillLevel); joined != "" {
			return joined
		}
	}
	return ""
}

// t226SharePct 「为友军分担 N% 伤害」的百分比（未持有 ⇒ false）。
func t226SharePct(f *CombatFighter) (float64, bool) {
	if m := reT226FamShare.FindStringSubmatch(t226FamilyJoined(f)); m != nil {
		if pct := parseT12Int(m[1], 0); pct > 0 && pct <= 100 {
			return float64(pct), true
		}
	}
	return 0, false
}

// t103OrT226SharePct 常驻友军分担的统一取数口：
// 先取 15009302「为友军分担 8/10/10/13/13/16% 伤害」，再取 15100311 族「分担 20% 伤害」。
// 一支队伍里两种持有者可以同时存在，各按自身原文份额、按 Position 升序依次分担
// （t103AllyShareDamageLocked 的既有顺序，不叠加规则沿用其注释）。
func t103OrT226SharePct(holder *CombatFighter) (float64, bool) {
	if pct, ok := t103AllySharePct(holder); ok {
		return pct, true
	}
	return t226SharePct(holder)
}

// t226CritReflectPct 「自身受到暴击攻击时，反射自身受到伤害的 N%」（未持有 ⇒ false）。
func t226CritReflectPct(f *CombatFighter) (float64, bool) {
	if m := reT226FamReflect.FindStringSubmatch(t226FamilyJoined(f)); m != nil {
		if pct := parseT12Int(m[1], 0); pct > 0 && pct <= 100 {
			return float64(pct), true
		}
	}
	return 0, false
}

// t226SingleHitThreshold 「自身每受到 N 次单体攻击」（未持有 ⇒ false）。
func t226SingleHitThreshold(f *CombatFighter) (int32, bool) {
	if m := reT226FamHits.FindStringSubmatch(t226FamilyJoined(f)); m != nil {
		if n := parseT12Int(m[1], 0); n > 0 {
			return n, true
		}
	}
	return 0, false
}

// t226FamilyDuration 「…持续 N 回合」里的 N（未写出 ⇒ 0）。
func t226FamilyDuration(f *CombatFighter) int32 {
	if m := reT226FamDur.FindStringSubmatch(t226FamilyJoined(f)); m != nil {
		if d := parseT12Int(m[1], 0); d > 0 {
			return d
		}
	}
	return 0
}

// t226OutOfTurnPushPct 「自身回合外，有敌方目标死亡时…推进自身行动条 N%」（未持有 ⇒ false）。
func t226OutOfTurnPushPct(f *CombatFighter) (float64, bool) {
	if m := reT226FamPush.FindStringSubmatch(t226FamilyJoined(f)); m != nil {
		if pct := parseT12Int(m[1], 0); pct > 0 && pct <= 100 {
			return float64(pct), true
		}
	}
	return 0, false
}

// t226GenericStateByItemShow 按 Itemshow 语义取通用状态载体，并校验 buffItemShow 一致；
// 配表漂移时返回 0（宁可暂不授予，也不凭空造状态）。
func t226GenericStateByItemShow(itemshow, stateID int32) int32 {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	st, ok := mgr.GetBuffState(stateID)
	if !ok || st == nil || st.ItemShow != itemshow || st.Type != 1 {
		return 0
	}
	return stateID
}

// t226GrantAllyAtkDefUpLocked 「为除自身外的友军赋予〈攻击力上升〉和〈防御力上升〉状态，持续 N 回合」。
func (e *CombatEngine) t226GrantAllyAtkDefUpLocked(holder *CombatFighter) {
	if e == nil || holder == nil {
		return
	}
	dur := t226FamilyDuration(holder)
	if dur <= 0 {
		return
	}
	atkState := t226GenericStateByItemShow(t226AtkUpItemShow, t226GenericAtkUpState)
	defState := t226GenericStateByItemShow(t226DefUpItemShow, t226GenericDefUpState)
	if atkState == 0 || defState == 0 {
		return
	}
	e.eachFighterLocked(func(a *CombatFighter) {
		if a == nil || a.IsDead || a.Side != holder.Side || a == holder {
			return
		}
		for _, st := range []int32{atkState, defState} {
			spec := BuffSpecFromConfig(st, dur)
			if spec == nil {
				continue
			}
			spec.Label = "t226:15100311:" + itoa32(holder.ID)
			spec.SourceSide = holder.Side
			spec.SourcePos = holder.Position
			e.applyBuffLocked(a.Side, a.Position, spec)
		}
	})
}

// t226LandReflectLocked 反射落地（t13 反伤与 15100311 受暴击反射共用同一段语义）：
// 攻击者免伤/无敌门 → 先扣盾（clipShieldBuffsLocked 同步记账）→ 扣血 → 可致死（kill_count 唯一实现）
// → 下发 dmgtype=6 的 TargetHit 与 -4 反射飘字 → 记伤与 trace。返回真实反射总额（护盾吸收 + 扣血）。
func (e *CombatEngine) t226LandReflectLocked(res *SkillExecutionResult, reflector, attacker *CombatFighter, amount int32) int32 {
	if e == nil || attacker == nil || amount <= 0 {
		return 0
	}
	// t71：反射是落在**攻击者**身上的真实伤害；攻击者处于设备型支援免伤立场时归零。
	if e.supportDamageImmuneLocked(attacker) {
		return 0
	}
	// t80：普通无敌（bsInfluence=5001「伤害无效」）同样挡住反射。
	if e.damageNullifiedLocked(attacker) {
		return 0
	}
	reflectTotal := amount
	remain := amount
	hpBeforeActor := attacker.HP
	// t24/B13 ②：反射对攻击者也走护盾吸收（dmgtype=6 非治疗），与客户端 OnHit 同口径。
	_, remain = e.absorbShieldLocked(attacker, remain, "reflect")
	attacker.HP = settleDamage(attacker.HP, remain).After
	actorDead := false
	if attacker.HP == 0 && !attacker.IsDead {
		attacker.IsDead = true
		// t224/t12：反射致死与主伤害同构，击杀登记收敛到唯一实现。
		counted := e.registerKillLocked(attacker, true)
		actorDead = e.finishDeathLocked(attacker, true, counted)
	}
	if hpBeforeActor-attacker.HP > 0 {
		e.removeDowntimeOnDamageLocked(attacker)
	}
	res.TargetHits = append(res.TargetHits, TargetHit{
		PosIndex:    attacker.Position,
		DmgType:     6,
		DamageValue: reflectTotal,
		FinalHp:     attacker.HP,
		FinalShield: attacker.Shield,
		SegCount:    1,
		SegValues:   []int32{reflectTotal},
		MainTarget:  false,
		Side:        attacker.Side,
		IsDead:      attacker.IsDead,
	})
	if reflector != nil {
		// -4 伪效果生产者：给反射者下发 combatUI_reflection 飘字。
		e.queueBuffEffectLocked(buffEffectWire{
			Side:     string(reflector.Side),
			Pos:      reflector.Position,
			EffectID: PseudoBuffEffectReflection,
		})
		e.ensureDamageTelLocked().RecordDamage(reflector, attacker, creditedHit(reflectTotal-remain, hpBeforeActor, remain))
	}
	damageTrace{
		Engine: e, Source: "reflect", Actor: reflector, Target: attacker, DmgType: 6,
		Raw: reflectTotal, HpBefore: hpBeforeActor, HpAfter: attacker.HP,
	}.emit()
	if actorDead {
		e.ensureDamageTelLocked().UpdateDead(attacker, true)
		dup := false
		for _, d := range res.DeadUnits {
			if d.Side == attacker.Side && d.Pos == attacker.Position {
				dup = true
				break
			}
		}
		if !dup {
			res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: attacker.Side, Pos: attacker.Position})
		}
	}
	return reflectTotal
}

// t226OnHitFamilyLocked 受击侧 15100311 族消费（单一施放内一次，真实 hit 上下文）：
//  1. 「自身每受到 N 次单体攻击」——只数单体（设计目标数 amount==1，与 F8 单体制约同口径），
//     达阈值即清零并给除自身外友军授予攻防上升；
//  2. 「自身受到暴击攻击时，反射自身受到伤害的 N%」——基数 = 本次真实 HP 损失（与 t31/t35 同口径），
//     非暴击 / 0 伤害 / 持有者已被这次打死 ⇒ 不反射。
//
// 不二次掷骰（暴击结论由命中链的 dmgType 给出），不用实际目标个数冒充单体。
func (e *CombatEngine) t226OnHitFamilyLocked(res *SkillExecutionResult, target, attacker *CombatFighter, amount int32, dmgType, hpLoss int32) {
	if e == nil || res == nil || target == nil || attacker == nil {
		return
	}
	if target.Side == attacker.Side {
		return
	}
	if amount == 1 {
		if need, ok := t226SingleHitThreshold(target); ok {
			target.T226SingleHits++
			if target.T226SingleHits >= need {
				target.T226SingleHits = 0
				e.t226GrantAllyAtkDefUpLocked(target)
			}
		}
	}
	if dmgType != DmgTypeCrit || hpLoss <= 0 || target.IsDead {
		return
	}
	pct, ok := t226CritReflectPct(target)
	if !ok {
		return
	}
	reflect := int32(float64(hpLoss) * pct / 100.0)
	if reflect <= 0 {
		return
	}
	e.t226LandReflectLocked(res, target, attacker, reflect)
}

// t226ReturnProb 「回归战场」后下回合授予的概率：15000418 原文 20%；
// 持 15000420（RANK6 升级）时按该技能原文「提升至 50%」。两者都按持有者的实际等级取文本，
// 不近填、不把 420 只当 L1 特例。
func t226ReturnProb(f *CombatFighter) (int32, bool) {
	if f == nil {
		return 0, false
	}
	base := int32(0)
	up := int32(0)
	for _, ov := range t226ReturnGrantSkills {
		sk := t12SkillByOverview(f, ov)
		if sk == nil {
			continue
		}
		if !t226LevelLegal(sk.OverviewID, sk.SkillLevel) {
			continue
		}
		joined := t226Joined(sk.OverviewID, sk.SkillLevel)
		if m := reT226RetProb.FindStringSubmatch(joined); m != nil && base == 0 {
			base = parseT12Int(m[1], 0)
		}
		if m := reT226RetUpProb.FindStringSubmatch(joined); m != nil && up == 0 {
			up = parseT12Int(m[2], 0)
		}
	}
	if up > 0 {
		return up, true
	}
	if base > 0 {
		return base, true
	}
	return 0, false
}

// t226ReturnProbOK 是否持有 15000418/420 且能从原文取到概率（回归置标记用）。
func t226ReturnProbOK(f *CombatFighter) bool {
	_, ok := t226ReturnProb(f)
	return ok
}

// t226ReturnSpecs 「〈攻击力上升〉和〈暴击伤害上升〉」的状态与持续：
// 状态取 15000418 的 Desc2（40102124/40102125），缺失时回落 15000420 的 Desc2；
// 持续取原文「持续 N 回合」（两档共享同一句，420 自身文本不再写持续）。
func t226ReturnSpecs(f *CombatFighter) ([]ActiveBuffSpec, int32) {
	if f == nil {
		return nil, 0
	}
	dur := int32(0)
	for _, ov := range t226ReturnGrantSkills {
		sk := t12SkillByOverview(f, ov)
		if sk == nil || !t226LevelLegal(sk.OverviewID, sk.SkillLevel) {
			continue
		}
		if d := t226FamilyDurationFromText(t226Joined(sk.OverviewID, sk.SkillLevel)); d > 0 && dur == 0 {
			dur = d
		}
	}
	for _, ov := range t226ReturnGrantSkills {
		sk := t12SkillByOverview(f, ov)
		if sk == nil {
			continue
		}
		if !t226LevelLegal(sk.OverviewID, sk.SkillLevel) {
			continue
		}
		specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
		if len(specs) == 0 {
			continue
		}
		if dur == 0 {
			dur = specs[0].Duration
		}
		return specs, dur
	}
	return nil, dur
}

// t226FamilyDurationFromText 「持续 N 回合」（给定原文，未写 ⇒ 0）。
func t226FamilyDurationFromText(joined string) int32 {
	if m := reT226FamDur.FindStringSubmatch(joined); m != nil {
		if d := parseT12Int(m[1], 0); d > 0 {
			return d
		}
	}
	return 0
}

// t226ReturnGrantLocked 自身回合开始时消费「回归战场」标记：
// 每个标记只结算一次；两个状态**分别**掷骰（原文「分别有 N% 的概率」），
// 走 t52Roll（可注入 fixed roller），不因一个成功就白送另一个。
func (e *CombatEngine) t226ReturnGrantLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || !f.T226ReturnPending {
		return
	}
	specs, dur := t226ReturnSpecs(f)
	prob, ok := t226ReturnProb(f)
	if !ok || len(specs) == 0 || dur <= 0 {
		return
	}
	// 标记一次性：无论本次掷骰通过与否，都在「下回合开始」消费掉。
	f.T226ReturnPending = false
	for idx, sp := range specs {
		if !e.rollT52PercentLocked(f, prob, "t226:return:"+itoa32(sp.StateID), uint16(idx)) {
			continue
		}
		spec := BuffSpecFromConfig(sp.StateID, dur)
		if spec == nil {
			continue
		}
		spec.Label = "t226:return:" + itoa32(sp.StateID)
		spec.SourceSide = f.Side
		spec.SourcePos = f.Position
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
}
