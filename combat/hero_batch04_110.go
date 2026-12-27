package combat

// hero_batch04_110：隐者萝妮赛菈（10000110）本轮补齐的两条原文子句。
//
// 原文（client_dump/configs_lua/I18nData_Xls.lua）：
//   15011001 L1-L6：
//     「对单体敌方目标造成 106/111.3/116.6/116.6/127.2/143.1% 攻击力的伤害，"
//     「为我方生命值比例最低的目标赋予 20/20/20/30/30/30% 造成伤害量的〈防护罩〉状态，"
//     「持续 2 回合。」lvNDesc2=50999701。
//   15011002 L1-L6：
//     「对全体敌方目标造成 100.7/105.7/105.7/115.8/115.8/130.9% 攻击力的伤害，"
//     「为全体己方目标恢复造成伤害量 15% 的生命值。"
//     「有 75/75/85/85/100/100% 的概率对全体目标造成〈速度下降〉状态，持续 2 回合。」
//     lvNDesc2=50999209。
//   15011003 L1-L6：
//     「对单体敌方目标造成 174.9/183.6/192.4/192.4/209.9/227.4% 攻击力的伤害，"
//     「将目标附带的 2 个增益状态转移至全体己方目标。」（无 lvNDesc2。）
//   15011004（觉醒分支，AwakeData 657 mainNum）：同 15011003 伤害阶梯，另
//     「目标没有增益状态时，为全体己方目标赋予〈攻击力上升〉状态，持续 2 回合。」
//     lvNDesc2=50999001。
//
// 既有覆盖（本文件不重复实现，只在测试里锁定回归）：
//   · 全部基础伤害：通用配表倍率通道。
//   · 15011002「为全体己方目标恢复造成伤害量 15%」：t31 by_damage 通用文本门
//     （damageHealAllAllies，与 15009501 同门）。
//   · 15011002「速度下降」：通用 Desc2 落子（50999209 家族多数派减益→敌方，
//     概率/持续逐级原文绑定；探针断言见测试）。
//   · 15003103/15003104〈电击引爆〉（51999004）：ItemshowData type-19 效果名，
//     无 BuffstateData 载体行，通用管线 stateID=0 跳过（零回归）；
//     「根据电击状态的数目和持续时间造成伤害」无数值 ⇒ 原证未知（见报告）。
//
// 本文件新增（需主控接统一入口，hunk 见各函数头）：
//   H-110A 实伤护盾：15011001 按本次实伤比例给最低血友方上盾（现引擎无此承载点）。
//   H-110B 转移：15011003/15011004 从目标取 2 增益转全体己方（+11004 无增益兜底）。
//   H-110C 通用落子让位：15011001 的护盾 spec 与 15011004 的攻击上升 spec
//     在通用 applyActiveSkillBuffsLocked 里会被错挂施法者（BoxType==1→caster），
//     且盾量恒 0；改由本文件接管，通用侧跳过。
//
// 纪律：比例/时长只从原文正则解析；转移资格与通用 stealBuffsLocked/驱散同一条口径
// （见 heroB04StealEligible），护盾按实例实际剩余盾量（TickValue）随实例转授，
// 源目标移除后 syncShieldAfterBuffLossLocked 收敛剩余盾量（t20）。

import (
	"log"
	"regexp"

	"server/config"
	"server/skilltext"
)

const (
	heroB04RonnieS1      int32 = 15011001
	heroB04RonnieS3      int32 = 15011003
	heroB04RonnieS3Awake int32 = 15011004
	heroB04ShieldItem    int32 = 50999701
	heroB04AtkUpItem     int32 = 50999001
)

var (
	reB04DamageShield = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*造成伤害量的〈防护罩〉`)
)

// heroB04OwnsSpec 通用落子让位判定（H-110C 主控接线点，见函数下 hunk）。
func heroB04OwnsSpec(overviewID, itemShowID int32) bool {
	if overviewID == heroB04RonnieS1 && itemShowID == heroB04ShieldItem {
		return true
	}
	if overviewID == heroB04RonnieS3Awake && itemShowID == heroB04AtkUpItem {
		return true
	}
	return false
}

// heroB04DamageShieldRatio 15011001 实伤护盾比例（L1-L3 20%，L4-L6 30%）。
// ok=false ⇒ 调用方 fail-closed（不挂盾，不猜值）。
func heroB04DamageShieldRatio(overviewID, level int32) (float64, bool) {
	if overviewID != heroB04RonnieS1 || level <= 0 {
		return 0, false
	}
	raw, ok := skilltext.DescFor(overviewID, level)
	if !ok {
		return 0, false
	}
	m := reB04DamageShield.FindStringSubmatch(skilltext.StripMarkup(raw))
	if m == nil {
		return 0, false
	}
	pct := parseT12Float(m[1])
	if pct <= 0 || pct > 100 {
		return 0, false
	}
	return pct / 100.0, true
}

// heroB04LowestHpAlly 存活己方中生命比例最低者（并列取站位靠前）。nil=无存活友方。
func (e *CombatEngine) heroB04LowestHpAlly(actor *CombatFighter) *CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	team := e.teamForSideLocked(actor.Side)
	var best *CombatFighter
	for _, pos := range combatPositions() {
		f := team[pos]
		if f == nil || f.IsDead || f.MaxHP <= 0 {
			continue
		}
		if best == nil || int64(f.HP)*int64(best.MaxHP) < int64(best.HP)*int64(f.MaxHP) {
			best = f
		}
	}
	return best
}

// heroB04ApplyDamageShieldLocked 15011001 实伤护盾。
//
// H-110A（主控接线）：engine_skill.go 目标循环之后、t31 by_damage 回血块紧后插入：
//
//	e.heroB04ApplyDamageShieldLocked(actor, sk, damageDealtTotal, res)
//
// damageDealtTotal = 本次施放破盾后扣血合计（护盾吸收已剔除、含致死前溢出，与 t31 同基量，
// engine_skill.go:1098-1101）。载体 state/持续取 ActiveBuffSpecsForSkill 同级 spec
// （50999701→真实 state，持续 2）；取不到载体或比例 ⇒ fail-closed。
func (e *CombatEngine) heroB04ApplyDamageShieldLocked(actor *CombatFighter, sk *CombatSkill, damageDealtTotal int64, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || res == nil {
		return
	}
	if sk.OverviewID != heroB04RonnieS1 || damageDealtTotal <= 0 {
		return
	}
	ratio, ok := heroB04DamageShieldRatio(sk.OverviewID, sk.SkillLevel)
	if !ok {
		log.Printf("[heroB04] 15011001 lv=%d 实伤护盾比例未解析 ⇒ 不挂盾", sk.SkillLevel)
		return
	}
	var stateID, dur int32
	for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if isShieldBuffState(sp.StateID) {
			stateID, dur = sp.StateID, sp.Duration
			break
		}
	}
	if stateID == 0 {
		log.Printf("[heroB04] 15011001 lv=%d 护盾载体未解析 ⇒ 不挂盾", sk.SkillLevel)
		return
	}
	if dur <= 0 {
		dur = 2 // 原文「持续 2 回合」（六级一致），spec 未带出时的回落仍是原文值。
	}
	target := e.heroB04LowestHpAlly(actor)
	if target == nil {
		return
	}
	amount := boundedCombatInt32(float64(damageDealtTotal)*ratio + 0.5)
	if amount < 1 {
		return
	}
	e.applyBuffLocked(target.Side, target.Position,
		ShieldBuffSpec(stateID, dur, amount, "heroB04:15011001"))
}

// heroB04StealEligible 转移资格：与通用 stealBuffsLocked 同一条口径
// （skill_dispel_actions.go:235-247 的四道门），不再对护盾族另设排除。
//
// 原版依据（t18 已证实，RESIDUAL_RULES.md §3）：
//   - 15011003 原文「将目标附带的 2 个增益状态转移至全体己方目标」没有任何护盾排除；
//     BuffstateData 没有「不可转移/不可偷取」字段，护盾只能按 bsInfluence==5099 识别
//     （buff.go:474-490）；control_dispel.go:152-155 明确护盾属**可解除的增益**，
//     不在 isUnchangingBuffState 的不可解除集合里。
//   - 因此旧实现的 !isShieldBuffState 排除是实现限制，原证未知只剩「盾量口径」；
//     本次改为与通用偷取/驱散一致的资格：Duration>0、非不可解除、Type!=3、
//     且 Type==1 或护盾族。
//   - Duration<=0（永久）不转移：原文只写「状态」，没有剩余回合语义，沿用通用门，
//     不在这里另造规则。
func heroB04StealEligible(mgr *config.ConfigManager, b *CombatBuff) bool {
	if b == nil || mgr == nil || b.Duration <= 0 || isUnchangingBuffState(b.StateID) || !isDisplayableBuffState(b.StateID) {
		return false
	}
	st, ok := mgr.GetBuffState(b.StateID)
	if !ok || st == nil || st.Type == 3 {
		return false
	}
	return st.Type == 1 || isShieldBuffState(b.StateID)
}

// heroB04StealLocked 15011003/15011004 增益转移（+11004 无增益兜底）。
//
// H-110B（主控接线）：engine_skill.go 目标循环之后（t67PostSkillEffectsLocked 调用行之后、
// t31 by_damage 块之前或之后均可，单次执行）插入：
//
//	e.heroB04StealLocked(actor, sk, targets, res)
//
// 语义（逐字）：取目标**前 2 个可转移**状态（资格见 heroB04StealEligible：增益 Type==1
// 或护盾族，Duration>0，排除不可解除/标记），从目标移除后按原剩余持续与实例实际盾量
// 转授全体存活己方；普通增益与护盾**共用同一个 2 个上限**，每个收件者对每条只受领一次。
// 15011004 且目标无可转移状态 ⇒ 全体存活己方〈攻击力上升〉2 回合
// （载体：50999001→Type==1 最小 id，与 t317 同规则）。
//
// 盾量口径（t20）：收件者继承**实际剩余盾量**＝实例 TickValue（施加时写入、受击时由
// clipShieldBuffsLocked 压到真值，buff_tick.go:508-525），不是配置原始值，也不会回满；
// 源目标移除护盾实例后按仍存活的护盾重算 Scalar Shield（syncShieldAfterBuffLossLocked，
// buff_tick.go:470-506），避免幽灵护盾继续吸收。
func (e *CombatEngine) heroB04StealLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || res == nil {
		return
	}
	if sk.OverviewID != heroB04RonnieS3 && sk.OverviewID != heroB04RonnieS3Awake {
		return
	}
	var victim *CombatFighter
	for _, t := range targets {
		if t != nil {
			victim = t
			break
		}
	}
	if victim == nil {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	const stealLimit = 2 // 原文「将目标附带的 2 个增益状态转移」
	var got []*CombatBuff
	e.discardBuffsLocked(victim, func(b *CombatBuff) bool {
		if len(got) < stealLimit && heroB04StealEligible(mgr, b) {
			got = append(got, b)
			return true
		}
		return false
	})
	if len(got) == 0 {
		if sk.OverviewID == heroB04RonnieS3Awake {
			e.heroB04StealFallbackAtkUpLocked(actor)
		}
		return
	}
	// 护盾实例被转走 ⇒ 源目标的 Scalar Shield 必须按仍存活的护盾收敛。
	for _, b := range got {
		if isShieldBuffState(b.StateID) {
			e.syncShieldAfterBuffLossLocked(victim)
			break
		}
	}
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		al := team[pos]
		if al == nil || al.IsDead {
			continue
		}
		for _, b := range got {
			var spec *BuffSpec
			if isShieldBuffState(b.StateID) {
				// 实际剩余盾量随实例转移（TickValue），不读配置原始值、不回满。
				spec = ShieldBuffSpec(b.StateID, b.Duration, b.TickValue, "heroB04:15011003")
			} else {
				spec = BuffSpecFromConfig(b.StateID, b.Duration)
				if spec == nil {
					continue
				}
				// 与通用 stealBuffsLocked:269-276 同口径：实例属性/特效/数值随实例转授。
				spec.Mods = append([]AttrModifier(nil), b.Mods...)
				spec.EffectID = b.EffectID
				spec.TickValue = b.TickValue
				spec.Param1 = float32(b.TickValue)
				spec.SourceAtkSnapshot = b.SourceAtkSnapshot
				spec.Label = "heroB04:15011003"
			}
			spec.SourceSide, spec.SourcePos = actor.Side, actor.Position
			e.applyBuffLocked(al.Side, al.Position, spec)
		}
	}
}

// heroB04StealFallbackAtkUpLocked 15011004 兜底：全体存活己方攻击力上升 2 回合。
func (e *CombatEngine) heroB04StealFallbackAtkUpLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	var stateID int32
	for _, id := range mgr.BuffStateIDsForItemShow(heroB04AtkUpItem) {
		st, ok := mgr.GetBuffState(id)
		if !ok || st == nil || st.Type != 1 {
			continue
		}
		if stateID == 0 || id < stateID {
			stateID = id
		}
	}
	if stateID == 0 {
		log.Printf("[heroB04] 15011004 兜底攻击上升载体未解析 ⇒ 不施加")
		return
	}
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		al := team[pos]
		if al == nil || al.IsDead {
			continue
		}
		spec := BuffSpecFromConfig(stateID, 2)
		if spec == nil {
			continue
		}
		spec.SourceSide, spec.SourcePos = actor.Side, actor.Position
		spec.Label = "heroB04:15011004"
		e.applyBuffLocked(al.Side, al.Position, spec)
	}
}
