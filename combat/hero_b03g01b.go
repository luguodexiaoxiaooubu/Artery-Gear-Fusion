package combat

// hero_b03g01b：B03-G01 卡布拉能量乘区 / 梅瑞 / 芙克希 / 行光缺口 + B03 总线分发。
//
// 纪律：数值取自 I18n 精确级原文逐级解析，判不出来 fail-closed，不代填。

import (
	"regexp"
)

// ---------- 卡布拉 S3：自身能量>0 强化 + 每点能量增伤 ----------
//
// 原文（15001503 lv1）：「自身能量高于 0 时，强化该技能，强化后造成 121.9% 攻击力的伤害，
// 自身每 1 点能量，使伤害提高 2%，最多提升 100%。」
// 能量 = CP（t299/t226 同口径，t47AddEnergyLocked 增量）。
// 实现：laterAmp 乘区 = 强化基础比值 × (1 + min(CP×每点比, 上限))；能量≤0 时乘区 1。
// 强化基础比值 = 强化后倍率 / 原文基础倍率：TotalRate 已是基础倍率（106%），
// 文中「强化后造成 121.9%」是替换值 ⇒ 乘区含 121.9/106 的替换比。
// 为避免与 TotalRate 双算：乘区 = (121.9/106) × (1+min(CP×2%,100%))。
// HOOK：engine_skill.go laterAmp 链（见 b03TargetAmpLocked）。

var (
	reB03KabulaPowBase = regexp.MustCompile(`强化该技能，强化后造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力的伤害`)
	reB03KabulaPowStep = regexp.MustCompile(`自身每\s*([0-9]+)\s*点能量，使伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*，最多提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
)

func b03KabulaS3PowAmp(sk *CombatSkill, actor *CombatFighter) float64 {
	if sk == nil || actor == nil || !b03KabulaS3[sk.OverviewID] {
		return 1.0
	}
	if actor.CP <= 0 {
		return 1.0 // 自身能量高于 0 才强化。
	}
	plain := b03Plain(sk.OverviewID, sk.SkillLevel)
	mb := reB03KabulaPowBase.FindStringSubmatch(plain)
	ms := reB03KabulaPowStep.FindStringSubmatch(plain)
	if mb == nil || ms == nil {
		return 1.0
	}
	powed, ok1 := b03ParseFloat(mb[1])
	perPtN, ok2 := b03ParseFloat(ms[1])
	upPct, ok3 := b03ParseFloat(ms[2])
	capPct, ok4 := b03ParseFloat(ms[3])
	if !ok1 || !ok2 || !ok3 || !ok4 || perPtN <= 0 {
		return 1.0
	}
	base := sk.TotalRate
	if base <= 0 {
		base = 1.0
	}
	swapRatio := powed / 100.0 / base
	gain := upPct / 100.0 * float64(actor.CP) / perPtN
	if gain > capPct/100.0 {
		gain = capPct / 100.0
	}
	return swapRatio * (1.0 + gain)
}

// ---------- 梅瑞 S1：回合外使用推条 + 使用时减渊牢法则 CD ----------
//
// 原文（15003301 lv1）：「…并在使用「惘之触腕」时减少「渊牢法则」冷却时间 1 回合。
// 自身回合外使用「惘之触腕」时，推进自身行动条 10%。」
// 惘之触腕 = S1 自身（自指，15003301）；渊牢法则 = S3（15003303/觉醒 15003304，
// 同为 CD 5 的全体伤害技能；S1 自身 CD 0、S2 被动无 CD，只有 S3 可被减——推断-强）。
// HOOK：b03OnPostCastLocked（!isExtraAction 域；回合外判定用 CurrentActor != actor）。

var (
	reB03MeiPush  = regexp.MustCompile(`自身回合外使用\s*「惘之触腕」\s*时[，,]?推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reB03MeiCDCut = regexp.MustCompile(`使用\s*「惘之触腕」\s*时减少\s*「渊牢法则」\s*冷却时间\s*([0-9]+)\s*回合`)
	reB03MeiHPLow = regexp.MustCompile(`自身生命比例低于\s*([0-9]+)\s*%`)
)

var b03MeiS3Family = map[int32]bool{15003303: true, 15003304: true}

func (e *CombatEngine) b03MeiS1AfterCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	if !b03MeiS1[sk.OverviewID] {
		return
	}
	plain := b03Plain(sk.OverviewID, sk.SkillLevel)
	// 减渊牢法则 CD：仅当自身生命比例低于原文阈值（50%）时触发强化效果。
	if hm := reB03MeiHPLow.FindStringSubmatch(plain); hm != nil {
		if hpPct, okHP := b03ParseInt(hm[1]); okHP && actor.MaxHP > 0 && int64(actor.HP)*100 < int64(actor.MaxHP)*int64(hpPct) {
			if m := reB03MeiCDCut.FindStringSubmatch(plain); m != nil {
				if n, ok := b03ParseInt(m[1]); ok && n > 0 {
					for _, slot := range skillFWLiveFighterSlots(actor) {
						s := actor.Skills[slot]
						if s != nil && b03MeiS3Family[s.OverviewID] && s.CurrentCD > 0 {
							s.CurrentCD -= n
							if s.CurrentCD < 0 {
								s.CurrentCD = 0
							}
							if entry := buildCdlistEntry(actor, s, e.Players, e.Enemies); entry != nil && res != nil {
								res.CooldownUpdates = append(res.CooldownUpdates, entry)
							}
						}
					}
				}
			}
		}
	}
	// 自身回合外使用：推进自身行动条（postAction 域外直接注入；非常规推条门）。
	if e.CurrentActor != actor {
		if m := reB03MeiPush.FindStringSubmatch(plain); m != nil {
			if p, ok := b03ParseFloat(m[1]); ok && p > 0 && p <= 100 {
				e.addProceedingLocked(actor, float32(p)/100.0)
			}
		}
	}
}

func b03ParseInt(s string) (int32, bool) {
	n := int32(0)
	neg := false
	for _, c := range s {
		if c == '-' {
			neg = true
			continue
		}
		if c < '0' || c > '9' {
			return 0, false
		}
		n = n*10 + int32(c-'0')
	}
	if neg {
		n = -n
	}
	if n <= 0 {
		return 0, false
	}
	return n, true
}

// ---------- 梅瑞 S2：泡影 + 隐匿 ----------
//
// 原文（15003302 lv1 被动）：「战斗开始及自身回合结束时，为自身添加专属状态〈泡影〉。
// 任意敌方目标回合结束时，若自身生命比例低于 50%，则为自身清除 2 个减益状态后
// 为自身赋予〈隐匿〉状态，持续 2 回合，该效果每 1 回合可触发 1 次。
// 专属状态泡影：持续期间不会死亡，受到攻击后若自身生命值为 1，则解除泡影状态，
// 恢复自身 20% 生命值并使用普通攻击对敌人进行追加攻击。」
// 状态：泡影 = 50033210（influence 20001 混族内按 id 精确定位）；
// 隐匿 = 50033250（influence 5005，t261 通族：不可选中 + AOE-50%）。
// HOOK：战斗开始（t216 末尾）/ 自身回合结束 / 敌方回合结束（turn_boundary 域）/
// 致死判定（resolveFatalOutcomeLocked 入口）。

const (
	b03MeiBubbleState int32 = 50033210
	b03MeiHideState   int32 = 50033250
	// b03StampMeiHide：梅瑞 S2 隐匿「每 1 回合可触发 1 次」的 T114Stamps 键（t114 既有键 1-7，取 101 避碰）。
	b03StampMeiHide int32 = 101
)

// b03MeiHasS2 持有者判定（S2 为被动槽技能）。
func b03MeiHasS2(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, sk := range f.Skills {
		if sk != nil && b03MeiS2[sk.OverviewID] {
			return sk
		}
	}
	return nil
}

func b03MeiHasBubble(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	if f.B03MeiBubble {
		return true
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == b03MeiBubbleState && b.Duration != 0 {
			return true
		}
	}
	return false
}

// b03MeiGrantBubbleLocked 挂泡影（战斗开始 / 自身回合结束）。
// 泡影按原文是专属常驻式状态：挂 buff 态 + 置 B03MeiBubble 效应位（致死门消费）。
func (e *CombatEngine) b03MeiGrantBubbleLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	if b03MeiHasS2(f) == nil {
		return
	}
	if spec := BuffSpecFromConfig(b03MeiBubbleState, 0); spec != nil {
		spec.Label = "b03:meibubble"
		spec.SourceSide = f.Side
		spec.SourcePos = f.Position
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
	f.B03MeiBubble = true
}

// b03MeiOnEnemyTurnEndLocked 任意敌方目标回合结束：HP<50% → 清 2 减益 + 隐匿 2 回合（每回合 1 次）。
func (e *CombatEngine) b03MeiOnEnemyTurnEndLocked(ended *CombatFighter) {
	if e == nil || ended == nil {
		return
	}
	for _, pool := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range pool {
			if f == nil || f.IsDead || f.Side == ended.Side {
				continue
			}
			sk := b03MeiHasS2(f)
			if sk == nil {
				continue
			}
			hm := reB03MeiHPLow.FindStringSubmatch(b03Plain(sk.OverviewID, sk.SkillLevel))
			if hm == nil {
				continue
			}
			hpPct, okHP := b03ParseInt(hm[1])
			if !okHP || f.MaxHP <= 0 || int64(f.HP)*100 >= int64(f.MaxHP)*int64(hpPct) {
				continue // 自身生命比例低于原文等级门槛（L1-L4: 50/55/60/70%）才触发。
			}
			if !t114StampOK(f, b03StampMeiHide, 1, int32(e.Round)) {
				continue // 每 1 回合可触发 1 次。
			}
			_ = e.removeFighterBuffsByTypeLocked(f, 2, 2)
			if spec := BuffSpecFromConfig(b03MeiHideState, 2); spec != nil {
				spec.Label = "b03:meihide"
				spec.SourceSide = f.Side
				spec.SourcePos = f.Position
				e.applyBuffLocked(f.Side, f.Position, spec)
			}
			t114StampSet(f, b03StampMeiHide, int32(e.Round))
		}
	}
}

// b03MeiLethalLocked 泡影致死拦截：持有泡影时不会死亡；若 HP==1 则解除泡影、
// 回 20% MaxHP 并用普通攻击追加。返回 true=已拦截（调用方跳过死亡）。
// HOOK：resolveFatalOutcomeLocked 入口（!IsDead 短路前）。
func (e *CombatEngine) b03MeiLethalLocked(f *CombatFighter) bool {
	if e == nil || f == nil || f.HP > 0 || !b03MeiHasBubble(f) {
		return false
	}
	if b03MeiHasS2(f) == nil {
		return false
	}
	// 持续期间不会死亡：HP 锁 1。
	f.HP = 1
	f.IsDead = false
	// 受到攻击后若自身生命值为 1（即本次被打到 1）：解除泡影 + 回 20% + 普攻追加。
	f.B03MeiBubble = false
	removedBubble := false
	e.removeFighterBuffsLocked(f, "b03_mei_bubble_consume", func(b *CombatBuff) bool {
		if !removedBubble && b.StateID == b03MeiBubbleState {
			removedBubble = true
			return true
		}
		return false
	})
	heal := f.MaxHP * 20 / 100
	if heal < 1 {
		heal = 1
	}
	if actual, _ := e.applyFighterHealLocked(f, f, nil, heal, "b03_mei_bubble_heal"); actual > 0 {
		e.ensureDamageTelLocked().RecordHeal(f, f, int64(actual))
	}
	if slot := b03MeiNormalSlot(f); slot > 0 {
		if target := e.t35FirstLivingEnemyLocked(f); target != nil {
			e.t35RunExtraLocked(t35ExtraReq{actor: f.ID, actorRef: t35ActorRefForEngineLocked(e, f), actorRefRequired: true, slot: slot, targetPos: target.Position,
				key: t35EventKey("b03-mei-bubble", f.ID, target.ID)})
		}
	}
	return true
}

func b03MeiNormalSlot(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	for slot, sk := range f.Skills {
		if sk != nil && sk.SkillPos == 1 && !sk.IsPassive {
			return slot
		}
	}
	return 0
}

// ---------- 梅瑞 S3：概率延长随机目标全部技能冷却 ----------
//
// 原文（15003303 lv1）：「…分别有 70% 的概率造成 3 次，延长随机 1 名目标全部技能冷却时间 1 回合。」
// 语义：3 次独立掷骰（每次 70%），每次命中延长随机 1 名敌方目标全部技能 CD +1。
// HOOK：b03OnPostCastLocked（!isExtraAction 域）。

var reB03MeiCDExt = regexp.MustCompile(`分别有\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*的概率造成\s*([0-9]+)\s*次，延长随机\s*([0-9]+)\s*名目标全部技能冷却时间\s*([0-9]+)\s*回合`)

func (e *CombatEngine) b03MeiS3CDExtLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	if !b03MeiS3[sk.OverviewID] {
		return
	}
	m := reB03MeiCDExt.FindStringSubmatch(b03Plain(sk.OverviewID, sk.SkillLevel))
	if m == nil {
		return
	}
	prob, ok1 := b03ParseFloat(m[1])
	times, ok2 := b03ParseInt(m[2])
	nTargets, ok3 := b03ParseInt(m[3])
	nCD, ok4 := b03ParseInt(m[4])
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return
	}
	for i := int32(0); i < times; i++ {
		if !e.rollT52PercentLocked(actor, int32(prob+0.5), "b03:mei:s3:cdext", uint16(i)) {
			continue
		}
		foes := e.t47LivingFoesLocked(actor)
		if len(foes) == 0 {
			return
		}
		// 随机 1 名：用确定性轮转（i 取模）避免未证随机源；多目标时按序轮转。
		foe := foes[int(i)%len(foes)]
		if e.fighterImmuneToCooldownExtendLocked(foe) {
			e.queueImmunityFloatLocked(foe)
			continue
		}
		for _, s := range foe.Skills {
			if s == nil || s.IsPassive || s.Cooldown <= 0 {
				continue
			}
			s.CurrentCD += nCD
			if entry := buildCdlistEntry(foe, s, e.Players, e.Enemies); entry != nil && res != nil {
				res.CooldownUpdates = append(res.CooldownUpdates, entry)
			}
		}
		_ = nTargets
	}
}

// ---------- 芙克希 S1：触发暴击额外增伤 ----------
//
// 原文（15005001 lv1）：「…若触发暴击，该技能额外增加 30% 伤害。」
// HOOK：engine_skill.go 暴击乘区（t114CastCritDmgBonusLocked 同点）。

var reB03FuxiCritUp = regexp.MustCompile(`若触发暴击，该技能额外增加\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*伤害`)

func b03FuxiCritBonus(sk *CombatSkill) float64 {
	if sk == nil || !b03FuxiS1[sk.OverviewID] {
		return 0
	}
	m := reB03FuxiCritUp.FindStringSubmatch(b03Plain(sk.OverviewID, sk.SkillLevel))
	if m == nil {
		return 0
	}
	v, ok := b03ParseFloat(m[1])
	if !ok || v > 1000 {
		return 0
	}
	return v / 100.0
}

// ---------- 行光 S3：相对速度差转伤害 ----------
//
// 原文（15005103 lv1）：「…自身比目标每多出 1 点速度，使伤害提高 0.6%。」
// 自身速度 ≤ 目标速度时无加成（「多出」为负不倒扣，fail-closed 取 1.0）。
// HOOK：engine_skill.go laterAmp 链（见 b03TargetAmpLocked）。
// stat_scale 通用只认「自身每 N 点速度」，相对口径整行拒（t68 M1），故此处补。

var reB03XingguangSpdDiff = regexp.MustCompile(`自身比目标每多出\s*([0-9]+)\s*点速度，使伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

func b03XingguangS3SpdAmp(sk *CombatSkill, actor, target *CombatFighter) float64 {
	if sk == nil || actor == nil || target == nil || !b03XingguangS3[sk.OverviewID] {
		return 1.0
	}
	m := reB03XingguangSpdDiff.FindStringSubmatch(b03Plain(sk.OverviewID, sk.SkillLevel))
	if m == nil {
		return 1.0
	}
	perN, ok1 := b03ParseInt(m[1])
	upPct, ok2 := b03ParseFloat(m[2])
	if !ok1 || !ok2 || perN <= 0 {
		return 1.0
	}
	diff := float64(actor.EffectiveSpd()-target.EffectiveSpd()) / t61SpdUnit
	if diff <= 0 {
		return 1.0
	}
	return 1.0 + upPct/100.0*diff/float64(perN)
}

// ---------- B03 laterAmp / crit 总线 ----------

// b03TargetAmpLocked B03 逐目标伤害余项乘区（与 t227/b02 同乘区位，恒 >= 1）。
// HOOK：engine_skill.go laterAmp 链 `laterAmp *= e.b02TargetAmpLocked(...)` 之后。
func (e *CombatEngine) b03TargetAmpLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || target == nil {
		return 1.0
	}
	amp := 1.0
	amp *= b03LeilaS2DefAmp(sk, target)
	if b03KabulaS3[sk.OverviewID] && actor != nil {
		amp *= b03KabulaS3PowAmp(sk, actor)
	}
	amp *= b03XingguangS3SpdAmp(sk, actor, target)
	return amp
}

// b03CastCritBonusLocked B03 施放暴击额外乘区（加算，返回 0 = 无加成）。
// HOOK：engine_skill.go 暴击乘区 `critMul = ...` 之后（t114 同点）。
func (e *CombatEngine) b03CastCritBonusLocked(actor *CombatFighter, sk *CombatSkill) float64 {
	if actor == nil || sk == nil {
		return 0
	}
	return b03FuxiCritBonus(sk)
}

// ---------- B03 施放收尾总线 ----------

// b03OnPostCastLocked B03 施放收尾分发（常规施放域，由调用方保证 !isExtraAction）。
// HOOK：engine_skill.go 施放收尾（t114OnPostCastLocked 同域之后）。
func (e *CombatEngine) b03OnPostCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	// 蕾拉 S1 追击（自身行动回合门内判定 CurrentActor）。
	e.b03LeilaS1ChaseLocked(actor, sk)
	// 蕾拉 S2 计数/触发。
	e.b03LeilaS2TickLocked(actor, sk)
	// 梅瑞 S1 推条/减 CD。
	e.b03MeiS1AfterCastLocked(actor, sk, res)
	// 梅瑞 S3 延长冷却。
	e.b03MeiS3CDExtLocked(actor, sk, res)
}
