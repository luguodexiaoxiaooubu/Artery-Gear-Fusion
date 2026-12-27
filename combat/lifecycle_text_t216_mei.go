package combat

import (
	"log"
	"regexp"
	"strconv"

	"server/config"
)

// t216 F-15015612-R2：辉锑骑士 15015612/15015613/15015614 施放侧与反击侧消费。
//
// 原文（I18n Skilloverview_lvNDesc_1501561x，L1-L6 逐级已核，见
// scratch/complete_skill_repair_v2/lifecycle_text_v1/texts/t216_texts.txt）：
//
//	施放：为自身赋予〈状态命中上升〉1 回合 → 全体敌方 84.8%（lv2-5 93.3% / lv6 110.2%）
//	      攻击力伤害 → 40%（lv3-4 50% / lv5-6 60%）概率「忽视偏斜」造成〈眩晕〉1 回合；
//	      若自身受到过贯穿攻击，额外造成 12.7% 自身最大生命值的伤害，并使〈眩晕〉概率 +40pp。
//	      使用技能后将重新判断是否受到过贯穿攻击。
//	15015613 追加：自身进行反击时，为全体己方目标恢复 15% 自身最大生命值的血量。
//	15015614 差异：奖励段改为「若使用本技能攻击时额外造成 12.7% 自身最大生命值的伤害」
//	      = 无条件；〈眩晕〉+40pp 仍以「自身受到过贯穿攻击」为条件；同 613 有反击回血。
//
// 机制归属（不逐级复制）：
//   - 基础伤害 / 状态命中上升 / 基础眩晕走通用施放管线（Desc2 + lvNDesc 解析）；
//   - 「忽视偏斜」= 本技能眩晕的偏斜豁免（t216MeiDeflectExempt）＋概率提升（t216MeiStunProbOverride）；
//   - 奖励段 = 独立伤害实例（不乘 84.8% 基础倍率），落地复用主链的减免/护盾/致死/上报原语；
//   - 施放后清闩：T114PiercedRound = 0（闩由受击侧 lifecycle_text_t114_hit.go:53 置位）；
//   - 反击回血挂在真实反击点 t60QueueCounterLocked 之后（t216MeiCounterHealLocked）。
//
// 禁止：沿旧注释的「目标被穿刺/伤害+50%」或「施放重置 CD」口径（原文无此二句），
// 禁止只置 flag 不消费，禁止把偏斜豁免全局放开（谓词同时限定技能族与眩晕载体）。

// t216MeiIDs 施放句宿主：15015611=专武1级，15015612=专武10级，15015613/15015614=同族不同专武等级。
var t216MeiIDs = map[int32]struct{}{
	15015611: {},
	15015612: {},
	15015613: {},
	15015614: {},
}

// t216MeiStunItemShow 眩晕载体 itemshow（→ 50000201 系 state，bsInfluence 5102 debuff_stun）。
const t216MeiStunItemShow int32 = 50999602

var (
	// 条件奖励段：「若自身受到过贯穿攻击，额外造成 12.7% 自身最大生命值的伤害」
	reT216MeiBonusCond = regexp.MustCompile("若自身受到过贯穿攻击[，,]\\s*额外造成\\s*([\\d.]+)\\s*%\\s*自身最大生命值的伤害")
	// 无条件奖励段：「若使用本技能攻击时额外造成 12.7% 自身最大生命值的伤害」
	reT216MeiBonusAlways = regexp.MustCompile("若使用本技能攻击时额外造成\\s*([\\d.]+)\\s*%\\s*自身最大生命值的伤害")
	// 基础眩晕概率：「有 40% 的概率忽视偏斜情况对目标造成〈眩晕〉状态」
	reT216MeiStunBase = regexp.MustCompile("有\\s*([\\d.]+)\\s*%\\s*的概率忽视偏斜")
	// 提升量：「使〈眩晕〉状态发生概率提升 40%」
	reT216MeiStunUp = regexp.MustCompile("〈眩晕〉状态发生概率提升\\s*([\\d.]+)\\s*%")
	// 反击回血：「自身进行反击时，为全体己方目标恢复 15% 自身最大生命值的血量」
	reT216MeiCounterHeal = regexp.MustCompile("自身进行反击时[，,]\\s*为全体己方目标恢复\\s*([\\d.]+)\\s*%\\s*自身最大生命值的血量")
)

// t216ParsePct 从原文抓一个百分比数值（浮点，不截断 12.7 这类小数）。
func t216ParsePct(skillID, level int32, re *regexp.Regexp) (float64, bool) {
	m, ok := t12Match(skillID, level, re)
	if !ok || len(m) < 2 {
		return 0, false
	}
	f, err := strconv.ParseFloat(m[1], 64)
	if err != nil || f <= 0 || f > 1000 {
		return 0, false
	}
	return f, true
}

// t216MeiBonus 奖励段系数：pct=原文百分比，always=无条件（15015614 口径）。
// 两级原文都解析不到就返回 false，由调用方 log 一次并不落地，不猜值。
func t216MeiBonus(skillID, level int32) (pct float64, always bool, ok bool) {
	if pct, ok = t216ParsePct(skillID, level, reT216MeiBonusAlways); ok {
		return pct, true, true
	}
	if pct, ok = t216ParsePct(skillID, level, reT216MeiBonusCond); ok {
		return pct, false, true
	}
	return 0, false, false
}

// t216MeiLatched 该持有者当前是否处于「受到过贯穿攻击」状态。
// 闩由受击侧置为「命中那一轮的轮次号」，0 表示未受到过（或已用过技能被清）。
func t216MeiLatched(actor *CombatFighter) bool {
	return actor != nil && actor.T114PiercedRound != 0
}

// t216MeiDeflectExempt 「忽视偏斜情况」只对本技能的眩晕适用。
// 谓词同时限定技能族与眩晕载体：其它技能、其它状态一律维持 t36/t41 的偏斜剔除。
func t216MeiDeflectExempt(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	_, ok := t216MeiIDs[sk.OverviewID]
	return ok
}

// t216MeiStunProbOverride 通用施放管线为本技能眩晕解出的概率替换值。
// 基础值取原文「有 N% 的概率」，闩置位时加「提升 M%」（封顶 100）。
// 只替换概率，不改抵抗门/载体配对/持续回合（那些继续走通用实现）。
func t216MeiStunProbOverride(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) (int32, bool) {
	if actor == nil || sk == nil || sp.ItemShowID != t216MeiStunItemShow {
		return 0, false
	}
	if _, ok := t216MeiIDs[sk.OverviewID]; !ok {
		return 0, false
	}
	base, ok := t216ParsePct(sk.OverviewID, sk.SkillLevel, reT216MeiStunBase)
	if !ok {
		return 0, false
	}
	if !t216MeiLatched(actor) {
		return int32(base), true
	}
	up, ok := t216ParsePct(sk.OverviewID, sk.SkillLevel, reT216MeiStunUp)
	if !ok {
		return int32(base), true
	}
	prob := base + up
	if prob > 100 {
		prob = 100
	}
	return int32(prob), true
}

// t216MeiTargets 本次施放的命中目标（按 res.TargetHits 顺序，去重、存活）。
func t216MeiTargets(e *CombatEngine, actor *CombatFighter, res *SkillExecutionResult) []*CombatFighter {
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	out := make([]*CombatFighter, 0, len(res.TargetHits))
	seen := map[int32]bool{}
	for _, h := range res.TargetHits {
		if h.DmgType == 5 || seen[h.PosIndex] {
			continue
		}
		t := foes[h.PosIndex]
		if t == nil || t.IsDead {
			continue
		}
		seen[h.PosIndex] = true
		out = append(out, t)
	}
	return out
}

func t216MeiDeflected(res *SkillExecutionResult, t *CombatFighter) bool {
	if res == nil || t == nil {
		return false
	}
	for _, d := range res.DeflectedUnits {
		if d.Side == t.Side && d.Pos == t.Position {
			return true
		}
	}
	return false
}

// t216MeiConsumeLocked 施放后消费：奖励段（独立实例）+ 施放后清闩。
// 眩晕由通用管线在本函数之前按 t216MeiStunProbOverride 的概率挂载，此处不再重复施加。
func (e *CombatEngine) t216MeiConsumeLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil {
		return
	}
	if _, ok := t216MeiIDs[sk.OverviewID]; !ok {
		return
	}
	latched := t216MeiLatched(actor)
	// 原文「使用技能后将重新判断是否受到过贯穿攻击」：先按旧闩结算，再清闩。
	defer func() { actor.T114PiercedRound = 0 }()
	if actor.IsDead {
		return
	}
	pct, always, ok := t216MeiBonus(sk.OverviewID, sk.SkillLevel)
	if !ok {
		log.Printf("[Combat] t216 15015612族奖励段原文未解析 skill=%d lv=%d", sk.OverviewID, sk.SkillLevel)
		return
	}
	if !always && !latched {
		return
	}
	if actor.MaxHP <= 0 {
		return
	}
	raw := int32(float64(actor.MaxHP) * pct / 100.0)
	if raw < 1 {
		raw = 1
	}
	for _, t := range t216MeiTargets(e, actor, res) {
		e.t216MeiBonusHitLocked(actor, sk, t, raw, t216MeiDeflected(res, t), res)
	}
}

// t216MeiBonusHitLocked 12.7% 自身 MaxHP 独立伤害段。
//
// 与主伤害段同口径的护栏顺序：免伤/无敌门 → 减伤乘区 → 单次封顶 → 护盾吸收 → 扣血 →
// 致死/回归 → dmgtype 上报（偏斜目标按元素偏斜乘区 ×0.75，不二次掷骰）。
// 不并入主段 segValues：原文是「额外造成…自身最大生命值的伤害」的独立句。
func (e *CombatEngine) t216MeiBonusHitLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter, raw int32, wasDeflected bool, res *SkillExecutionResult) {
	if target == nil || target.IsDead {
		return
	}
	dmg := raw
	dmgType := DmgTypeOrdinary
	if wasDeflected {
		dmg = int32(float64(dmg) * elementDeflectMultiplier())
		if dmg < 1 {
			dmg = 1
		}
		dmgType = DmgTypeDodge
	}
	if e.damageNullifiedLocked(target) || e.supportDamageImmuneLocked(target) {
		dmg = 0
	} else {
		if effMax := target.EffectiveMaxHP(); target.SuperCatBallID == 51300004 && effMax > 0 && float64(target.HP)/float64(effMax) < 0.6 {
			reduction := config.GetSuperCatManager().Get51300004Reduction(target.SuperCatSkillLv)
			dmg = int32(float64(dmg) * (1.0 - reduction))
			if dmg < 1 {
				dmg = 1
			}
		}
		if dmg > 0 && e.targetHasDamageReductionBuff(target) {
			dmg = int32(float64(dmg) * 800.0 / 1000.0)
			if dmg < 1 {
				dmg = 1
			}
			// t29：次数型受伤减轻在同一处消费（减伤生效即扣 1 次，Uses==0 不受影响）。
			e.consumeDamageReductionChargeLocked(target)
		}
		if capped, applied := e.t54CapIncomingHitLocked(target, dmg); applied {
			dmg = capped
		}
	}
	hpBefore := target.HP
	shieldAbsorb, dmg := e.absorbShieldLocked(target, dmg, "mei_extra")
	target.HP = settleDamage(target.HP, dmg).After
	if target.HP == 0 {
		wasAlive := !target.IsDead
		target.IsDead = true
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
	damageTrace{
		Engine: e, Source: "t216mei", Actor: actor, Target: target, DmgType: dmgType,
		BaseAtk: int64(raw), SkillMul: 1.0, Def: target.EffectiveDef(), Mitigation: 1.0,
		Raw: dmg + shieldAbsorb, ShieldAbsorb: shieldAbsorb, HpBefore: hpBefore, HpAfter: target.HP,
	}.emit()
	res.TargetHits = append(res.TargetHits, TargetHit{
		PosIndex:    target.Position,
		DmgType:     dmgType,
		DamageValue: dmg,
		FinalHp:     target.HP,
		FinalShield: target.Shield,
		SegCount:    1,
		SegValues:   []int32{dmg},
		MainTarget:  false,
		Side:        target.Side,
		IsDead:      target.IsDead,
	})
	e.checkStoryTrigger(target)
}

// t216MeiCounterHealLocked 15015613/15015614「自身进行反击时，为全体己方目标恢复
// N% 自身最大生命值的血量」。ratio 逐级取原文；未写此句的 15015612 自然返回 0。
func (e *CombatEngine) t216MeiCounterHealLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return
	}
	// 宿主技能：本人技能栏里第一个属于本族的技能（等级即其当前等级）。
	var host *CombatSkill
	for _, slot := range t114SortedSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil {
			continue
		}
		if _, ok := t216MeiIDs[sk.OverviewID]; ok {
			host = sk
			break
		}
	}
	if host == nil {
		return
	}
	pct, ok := t216ParsePct(host.OverviewID, host.SkillLevel, reT216MeiCounterHeal)
	if !ok || actor.MaxHP <= 0 {
		return
	}
	heal := int32(float64(actor.MaxHP) * pct / 100.0)
	if heal < 1 {
		heal = 1
	}
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally.IsDead {
			continue
		}
		// 禁疗（5106）拦截与 EffectiveMaxHP 钳制统一经 applyFighterHealLocked 结算。
		if actual, _ := e.applyFighterHealLocked(actor, ally, nil, heal, "t216mei:counterheal"); actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(actor, ally, int64(actual))
		}
	}
}
