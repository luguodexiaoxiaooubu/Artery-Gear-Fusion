package combat

import (
	"log"

	"server/config"
	"server/skilltext"
)

// t227：F-lossamp-condamp、F-hybrid-maxhp（见 stat_scale.go 段）与 F-passive42 的
// 生产消费（与 t188 解析层对接，不改 Lookup/why/红线）。
//
// 【主动余项：与 t87 同乘区位】t227ActiveAmpLocked 在 segF 处与 allyDmgAmp 相乘
// （basePower*targetMul*rate*crit*mitigation*allyDmgAmp*laterAmp），只增新乘区，
// 不动 115（贯穿缩 eDef 在减免之前）/126（无本树产物）/651（Lookup 拒因不动）。
// 条件增减永不折进 TotalRate：每次施放现算（HP/目标生命比），满血/无目标恒 1.0。
//
// 【被动具名追加：真实被动通道】施放完成钩子（!isExtraAction 域，与 t103/t113 同域）
// 观察触发事件 → 持有者校验 → 节流 → 合成技能经 t35 额外行动队列执行。合成技能：
// ResolveSkill(被动 ov, lv) 克隆 + Rates=[1.0]（子攻击段表无原文，单段诚实）+
// TotalRate=文案值/TextRateApplied（t188 同源）+ SkillPos=1（嘲讽不劫持具名追加）+
// T227Extra（通用 stage-buff 路径抑制，载体概率由文本覆写，见下）。
// 合成槽位 90 临时挂载、drain 同步完成后删除（t35RunExtraLocked 同 settlement 内同步
// 排空，无跨结算残留；额外行动不触发本钩子，无自循环）。
//
// 【状态授予：载体优先】不可强化/福音/烧伤的 stateID+持续取 ActiveBuffSpecsForSkill
// 载体（lvNDesc2），概率取文本覆写（载体概率是 JSON 缺数字的回落 100，文本 75/60
// 明确时文本为准；福音无概率条款用载体 100）；授予循环复用 probabilityRoller、
// t68 固定抵抗、debuffResisted、BuffSpecFromConfig/applyBuffLocked（与主动 loop 同口径）。
// 状态命中 +50% 无唯一载体（50999010→15 候选、50999060→0 候选），记 UNKNOWN；
// RANK3/RANK6 条件加成（击退 +25%、攻击力上升）无持有者军衔等级载体映射，记 UNKNOWN。
// 赋性偷取跳过护盾态（isShieldBuffState）：护盾是持有者汇总池，单 buff 分量无配表
// 依据，授予 0 量护盾态属伪造；非盾增益转移剩余 Duration 并重建 mods。
// 07304 无视伤害分摊：合成技能 T227IgnoreShare，在 guardShareDamageLocked 处旁路。

// t227BurnState 烧伤（金辉普照触发判定与授予共用，t214 锁定值）。
const t227BurnState int32 = 50000351

// t227SynSlot 合成追加技能的临时槽位（drain 内有效，见上）。
const t227SynSlot int32 = 90

// t227ActiveAmpLocked 主动余项乘区（F-lossamp + F-condamp），恒 >= 1。
func (e *CombatEngine) t227ActiveAmpLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter) float64 {
	amp := 1.0
	if actor == nil || sk == nil || actor.IsDead || actor.MaxHP <= 0 {
		return 1.0
	}
	if extra, ok := h2NioGainAmpLocked(actor, sk); ok && extra > 1.0 {
		amp *= extra
	}
	// F-lossamp：15007403 自身每损失 1% 生命 +per（文本逐级恒 0.5%，整数百分比下取整，
	// 与 t35LifestealAmpFactor 同口径）。
	if per, ok := skilltext.LaterLossAmpFor(sk.OverviewID, sk.SkillLevel); ok && per > 0 {
		if actor.HP < actor.MaxHP {
			lostPct := int64(actor.MaxHP-actor.HP) * 100 / int64(actor.MaxHP)
			if lostPct > 0 {
				extra := per * float64(lostPct)
				// t21：原文「最多提高 N%」的封顶（15007511-14 专武行）。没有该句的技能不受影响。
				if capV, okc := skilltext.LaterLossAmpCapFor(sk.OverviewID, sk.SkillLevel); okc && capV > 0 && extra > capV {
					extra = capV
				}
				amp *= 1.0 + extra
			}
		}
	}
	// F-condamp：15014304 目标最大生命高于自身按比例增伤，上限 cap、满额比 full。
	// 两锚点文本给定（比<=1 → +0；比=full → +cap），中间线性插值并钳住上限。
	if capV, full, ok := skilltext.LaterCondAmpFor(sk.OverviewID, sk.SkillLevel); ok && capV > 0 && full > 1 {
		if target != nil && !target.IsDead && target.MaxHP > 0 {
			ratio := float64(target.MaxHP) / float64(actor.MaxHP)
			if ratio > 1 {
				extra := (ratio - 1) / (full - 1) * capV
				if extra > capV {
					extra = capV
				}
				amp *= 1.0 + extra
			}
		}
	}
	return amp
}

// t227ThrottleAllow 每 N 回合节流（0 = 无节流）。命中即登记本回合（e.Round）。
func t227ThrottleAllow(holder *CombatFighter, ov, rounds, now int32) bool {
	if rounds <= 0 {
		return true
	}
	if holder.T227Marks == nil {
		holder.T227Marks = make(map[int32]int32)
	}
	if last, ok := holder.T227Marks[ov]; ok && now-last < rounds {
		return false
	}
	holder.T227Marks[ov] = now
	return true
}

// t227ExtraRate 被动具名追加的伤害倍率（t188 同源锚，不重复解析）。
func t227ExtraRate(ov, lv int32) (float64, bool) {
	return skilltext.LaterSentencePctFor(ov, lv)
}

// t227HolderLocked 取某侧持有指定被动的可行动持有者（存活）。
func (e *CombatEngine) t227HoldersLocked(ov int32, side UnitSide) []*CombatFighter {
	out := make([]*CombatFighter, 0, 2)
	e.eachFighterLocked(func(f *CombatFighter) {
		if f == nil || f.IsDead || f.Side != side || e.fighterHasPassiveLockLocked(f) {
			return
		}
		if sk := t12SkillByOverview(f, ov); sk != nil {
			out = append(out, f)
		}
	})
	return out
}

// t227OtherSide 翻转阵营（玩家侧由 UID 派生，无全局常量）。
func (e *CombatEngine) t227OtherSide(s UnitSide) UnitSide {
	if s == SideEnemy {
		if e != nil && e.playerSide != "" {
			return e.playerSide
		}
		if e != nil {
			return SidePlayerFor(e.UID)
		}
		return ""
	}
	return SideEnemy
}

// t227FoeHasBuffLocked 持有者之敌是否存在增益状态（Type==1、非不可解除）。
func (e *CombatEngine) t227FoeHasBuffLocked(holder *CombatFighter) bool {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, f := range e.t47LivingFoesLocked(holder) {
		for _, b := range f.Buffs {
			if b == nil || isUnchangingBuffState(b.StateID) || !isDisplayableBuffState(b.StateID) {
				continue
			}
			st, ok := mgr.GetBuffState(b.StateID)
			if !ok || st == nil {
				continue
			}
			if st.Type == 1 {
				return true
			}
		}
	}
	return false
}

// t227HighestAtkFoeLocked 取持有者之敌中攻击力最高的存活者（平手取站位最小，
// 与 highestAtkAllyLocked 同口径）。
func (e *CombatEngine) t227HighestAtkFoeLocked(holder *CombatFighter) *CombatFighter {
	var best *CombatFighter
	bestAtk := int32(-1)
	for _, f := range e.t47LivingFoesLocked(holder) {
		atk := f.EffectiveAtk()
		if best == nil || atk > bestAtk || (atk == bestAtk && f.Position < best.Position) {
			best, bestAtk = f, atk
		}
	}
	return best
}

// t227BurningTargetLocked 在本次命中中找首个处于烧伤的目标（金辉普照触发锚）。
func (e *CombatEngine) t227BurningTargetLocked(holder *CombatFighter, res *SkillExecutionResult) *CombatFighter {
	if res == nil || len(res.TargetHits) == 0 {
		return nil
	}
	byPos := make(map[int32]*CombatFighter)
	for _, f := range e.t47LivingFoesLocked(holder) {
		byPos[f.Position] = f
	}
	for _, h := range res.TargetHits {
		if f, ok := byPos[h.PosIndex]; ok && f != nil && !f.IsDead && f.HasBuff(t227BurnState) {
			return f
		}
	}
	return nil
}

// t227SynSkill 构造具名追加合成技能（见文件头）。
func t227SynSkill(ov, lv int32, rate float64, allFoe bool, ignoreShare bool) *CombatSkill {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	syn := skillFromResolved(mgr.ResolveSkill(ov, lv))
	if syn == nil {
		return nil
	}
	// 15005302（金辉普照）在 SkillbranchData_Xls[13005320..25] 拥有明确 11 段配表 [0.08×5, 0.1×6]（和=1.0），
	// 保留其配表段表使服务端 SegValues 与客户端 SkillsSeg 一致；其余无段表合成技仍兜底单段 1.0。
	if ov == 15005302 && len(syn.Rates) > 0 && syn.SegSumRaw > 0.99 && syn.SegSumRaw < 1.01 {
		cloned := make([]float64, len(syn.Rates))
		copy(cloned, syn.Rates)
		syn.Rates = cloned
	} else {
		syn.Rates = []float64{1.0}
	}
	// b01：rate 是 LaterSentencePctFor 的百分数（如 15005302 L1=53，即 53%）。
	// 全仓口径（types.go:119；hero_batch05_heroes.go:308）：TextRatePct 存原文百分数，
	// TotalRate/Rate 存分数（TextRatePct/100），SkillDamageMultiplier 直接返回 TotalRate。
	// 修复前 TotalRate=rate 按 53 倍结算，随从追击秒杀一切（实测 2000 攻打出 105788）。
	syn.TotalRate = rate / 100.0
	syn.Rate = float32(rate / 100.0)
	syn.TextRateApplied = true
	syn.TextRatePct = rate
	syn.SkillPos = 1
	syn.IsPassive = false
	syn.BoxType = 1
	syn.CurrentCD = 0
	syn.T227Extra = true
	syn.T227IgnoreShare = ignoreShare
	if allFoe {
		syn.TargetAmount = -1
		syn.IsAOE = true
	} else {
		syn.TargetAmount = 1
		syn.IsAOE = false
	}
	return syn
}

// t227RunNamedExtraLocked 经 t35 额外行动队列执行合成技能（调用方持 e.mu）。
func (e *CombatEngine) t227RunNamedExtraLocked(holder *CombatFighter, syn *CombatSkill, targetPos int32, key string) {
	if e == nil || holder == nil || holder.IsDead || syn == nil {
		return
	}
	holder.Skills[t227SynSlot] = syn
	defer delete(holder.Skills, t227SynSlot)
	e.t35RunExtraLocked(t35ExtraReq{actor: holder.ID, actorRef: t35ActorRefForEngineLocked(e, holder), actorRefRequired: true, slot: t227SynSlot, targetPos: targetPos,
		key: t35EventKey(key, holder.ID, targetPos)})
}

// t227ProbMap 为载体中全部 debuff 统一覆写文本概率。
func t227ProbMap(specs []ActiveBuffSpec, prob int32) map[int32]int32 {
	out := make(map[int32]int32)
	for _, s := range specs {
		if s.IsDebuff && s.StateID != 0 {
			out[s.StateID] = prob
		}
	}
	return out
}

// t227GrantDebuffsLocked 按载体 spec + 文本概率覆写授予 debuff（调用方持 e.mu）。
// specs 取 ActiveBuffSpecsForSkill 载体；probs[stateID] 有值时覆写 Probability。
func (e *CombatEngine) t227GrantDebuffsLocked(caster *CombatFighter, targets []*CombatFighter, specs []ActiveBuffSpec, probs map[int32]int32, label string) int {
	applied := 0
	for _, sp := range specs {
		if sp.StateID == 0 || !sp.IsDebuff {
			continue
		}
		if p, ok := probs[sp.StateID]; ok {
			sp.Probability = p
		}
		// 与主动 loop 同缺口径：无 Mods/非盾/非 DOT/非语义态不授予。
		if !sp.HasMods && !isShieldBuffState(sp.StateID) && !isAutomaticDOTState(sp.StateID) && !semanticOnlyStateAllowed(sp.StateID) {
			log.Printf("[Combat] t227 缺口 skill ov item=%d state=%d", sp.ItemShowID, sp.StateID)
			continue
		}
		if sp.Probability <= 0 {
			continue
		}
		spec := BuffSpecFromConfig(sp.StateID, sp.Duration)
		if spec == nil {
			continue
		}
		spec.WithSourceAtkSnapshot(caster.EffectiveAtk())
		spec.Label = label
		spec.SourceSide = caster.Side
		spec.SourcePos = caster.Position
		for _, rc := range targets {
			if rc == nil || rc.IsDead {
				continue
			}
			if sp.Probability < 100 && !e.rollActiveBuffProbabilityLocked(rc, sp.Probability, label+":"+itoa32(sp.StateID)+":prob", uint16(rc.Position)) {
				continue
			}
			switch e.stateResistBlockLocked(caster, rc, resistGateSpecFromActive(sp, true), label+":"+itoa32(sp.StateID)+":resist", uint16(rc.Position)) {
			case resistBlockedFixed:
				continue
			case resistBlockedEffectHit:
				e.queueBuffEffectLocked(buffEffectWire{
					Side:     string(rc.Side),
					Pos:      rc.Position,
					EffectID: PseudoBuffEffectResist,
				})
				continue
			}
			if e.applyBuffLocked(rc.Side, rc.Position, spec) {
				applied++
			}
		}
	}
	return applied
}

// t227GrantSelfBuffLocked 授予自身增益（福音；调用方持 e.mu）。
func (e *CombatEngine) t227GrantSelfBuffLocked(caster *CombatFighter, specs []ActiveBuffSpec, label string) int {
	if caster == nil || caster.IsDead {
		return 0
	}
	applied := 0
	for _, sp := range specs {
		if sp.StateID == 0 || sp.IsDebuff {
			continue
		}
		// B02-G01(t2)：福音（b02GospelStateID，influence 1014）是 302 追击载体的显式原文授予
		// （「赋予自身〈福音〉状态」），不是解析残留 ⇒ 在此单调用点放行；通用 skill loop 的
		// 缺口径（302 合成技自身 Desc2）保持跳过，不与本显式授予双挂。
		if !sp.HasMods && !isShieldBuffState(sp.StateID) && !isAutomaticDOTState(sp.StateID) && !semanticOnlyStateAllowed(sp.StateID) && sp.StateID != b02GospelStateID {
			log.Printf("[Combat] t227 缺口 skill ov item=%d state=%d", sp.ItemShowID, sp.StateID)
			continue
		}
		spec := BuffSpecFromConfig(sp.StateID, sp.Duration)
		if spec == nil {
			continue
		}
		spec.WithSourceAtkSnapshot(caster.EffectiveAtk())
		spec.Label = label
		spec.SourceSide = caster.Side
		spec.SourcePos = caster.Position
		if e.applyBuffLocked(caster.Side, caster.Position, spec) {
			applied++
		}
	}
	return applied
}

// t227CarrierSpecs 取被动 ov 的载体 specs（lvNDesc2 → itemshow → state）。
func t227CarrierSpecs(ov, lv int32) []ActiveBuffSpec {
	return ActiveBuffSpecsForSkill(ov, lv)
}

// t227StealLocked 偷取目标至多 N 个非盾增益（调用方持 e.mu）。
// 选择口径与驱散核心一致（Duration>0、非不可解除、bsType==1），护盾态跳过
// （ pooled 池无单 buff 分量载体，见文件头）。返回实际转移数。
func (e *CombatEngine) t227StealLocked(holder, victim *CombatFighter, count int32, label string) int {
	if holder == nil || victim == nil || holder.IsDead || victim.IsDead || count <= 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	type stolen struct {
		stateID int32
		dur     int32
	}
	var picks []stolen
	e.removeFighterBuffsLocked(victim, "t227_steal", func(b *CombatBuff) bool {
		if int32(len(picks)) >= count {
			return false
		}
		if b.Duration <= 0 || isUnchangingBuffState(b.StateID) || isShieldBuffState(b.StateID) || !isDisplayableBuffState(b.StateID) {
			return false
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || st.Type != 1 {
			return false
		}
		picks = append(picks, stolen{stateID: b.StateID, dur: b.Duration})
		return true
	})
	if len(picks) == 0 {
		return 0
	}
	moved := 0
	for _, p := range picks {
		spec := BuffSpecFromConfig(p.stateID, p.dur)
		if spec == nil {
			continue
		}
		spec.WithSourceAtkSnapshot(holder.EffectiveAtk())
		spec.Label = label
		spec.SourceSide = holder.Side
		spec.SourcePos = holder.Position
		if e.applyBuffLocked(holder.Side, holder.Position, spec) {
			moved++
		}
	}
	return moved
}

// t227PushAlliesLocked 推进全体存活己方（外层行动者份额除外，调用方累进 postAction）。
func (e *CombatEngine) t227PushAlliesLocked(holder, outer *CombatFighter, pct float64, postAction *float32) {
	for _, f := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
		if f == nil || f.IsDead {
			continue
		}
		if outer != nil && f == outer {
			if postAction != nil {
				*postAction += float32(pct)
			}
			continue
		}
		e.addProceedingLocked(f, float32(pct))
	}
}

// t227OnCastLocked F-passive42 施放完成观察（!isExtraAction 域调用，调用方持 e.mu）。
func (e *CombatEngine) t227OnCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult, postAction *float32) {
	if e == nil || e.passivesDisabled || actor == nil || sk == nil || res == nil || actor.IsDead {
		return
	}
	// 家族一：爆裂赋能炮 —— 己方（除自身外）群体攻击。
	if sk.BoxType == 1 && sk.TargetAmount == -1 {
		for _, h := range e.t227HoldersLocked(15000302, actor.Side) {
			if h == actor {
				continue
			}
			e.t227FireBlastLocked(h, actor, postAction)
		}
	}
	// 家族二：金辉普照 —— 自身基础攻击且目标烧伤。
	if sk.SkillPos == 1 && sk.BoxType == 1 && !e.fighterHasPassiveLockLocked(actor) {
		if ph := t12SkillByOverview(actor, 15005302); ph != nil {
			e.t227FirePrismLocked(actor, ph.SkillLevel, res, postAction)
		}
	}
	// 家族三/四：敌方非攻击技能（己方池 BoxType!=1）。
	if sk.BoxType != 1 {
		foeSide := e.t227OtherSide(actor.Side)
		for _, h := range e.t227HoldersLocked(15007302, foeSide) {
			e.t227FireEndowLocked(h, 15007302, false)
		}
		for _, h := range e.t227HoldersLocked(15007304, foeSide) {
			e.t227FireEndowLocked(h, 15007304, true)
		}
		// B03-G04（t23）：菖蒲专武四档 15007311/712/713/714 共用同一触发面（敌方非攻击技能）
		// 与同一「赋性」包（档位只加「赋予自身…状态」与节流回合），四档 id 来自正向
		// milestone 链（out/ew_chain_lane04.json），节流/伤害倍率仍由各档原文解析。
		for _, ov := range []int32{15007311, 15007312, 15007313, 15007314} {
			for _, h := range e.t227HoldersLocked(ov, foeSide) {
				e.t227FireEndowLocked(h, ov, true)
			}
		}
		for _, ov := range []int32{15020102, 15020105, 15020106} {
			for _, h := range e.t227HoldersLocked(ov, foeSide) {
				e.t227FireDelayedLocked(h, ov)
			}
		}
	}
}

// t227FireBlastLocked 爆裂赋能炮：节流 → 全伤 → 推全体（含外层份额归位）→ 福音。
func (e *CombatEngine) t227FireBlastLocked(holder, outer *CombatFighter, postAction *float32) {
	ph := t12SkillByOverview(holder, 15000302)
	if ph == nil {
		return
	}
	sp, ok := skilltext.LaterNamedExtraFor(15000302, ph.SkillLevel)
	if !ok {
		return
	}
	rate, ok := t227ExtraRate(15000302, ph.SkillLevel)
	if !ok {
		return
	}
	if len(e.t47LivingFoesLocked(holder)) == 0 {
		return
	}
	if !t227ThrottleAllow(holder, 15000302, sp.ThrottleRounds, e.Round) {
		return
	}
	syn := t227SynSkill(15000302, ph.SkillLevel, rate, true, false)
	if syn == nil {
		return
	}
	e.t227RunNamedExtraLocked(holder, syn, 0, "t227-blast")
	e.t227PushAlliesLocked(holder, outer, sp.PushAllies, postAction)
	e.t227GrantSelfBuffLocked(holder, t227CarrierSpecs(15000302, ph.SkillLevel), "t227:15000302")
	// B02-G01(t2)：314 被动——追击执行后福音在场则给最高攻友方挂攻击上升。
	e.b02Meier314ChaseBuffLocked(holder)
}

// t227FirePrismLocked 金辉普照：烧伤锚 → 全伤 → 自推（外层份额）→ 锚目标烧伤。
func (e *CombatEngine) t227FirePrismLocked(holder *CombatFighter, lv int32, res *SkillExecutionResult, postAction *float32) {
	sp, ok := skilltext.LaterNamedExtraFor(15005302, lv)
	if !ok {
		return
	}
	rate, ok := t227ExtraRate(15005302, lv)
	if !ok {
		return
	}
	anchor := e.t227BurningTargetLocked(holder, res)
	if anchor == nil {
		return
	}
	if len(e.t47LivingFoesLocked(holder)) == 0 {
		return
	}
	syn := t227SynSkill(15005302, lv, rate, true, false)
	if syn == nil {
		return
	}
	e.t227RunNamedExtraLocked(holder, syn, 0, "t227-prism")
	// 自推：持有者即外层行动者，份额进 postAction（结算末统一生效，不被归零吞掉）。
	if postAction != nil {
		*postAction += float32(sp.PushSelf)
	}
	specs := t227CarrierSpecs(15005302, lv)
	e.t227GrantDebuffsLocked(holder, e.t47LivingFoesLocked(holder),
		specs, t227ProbMap(specs, sp.BurnProb), "t227:15005302")
}

// t227FireEndowLocked 赋性：节流（整包一次触发）→ 净化 → 偷取 → 单伤（最高攻）→ 自推。
func (e *CombatEngine) t227FireEndowLocked(holder *CombatFighter, ov int32, ignoreShare bool) {
	ph := t12SkillByOverview(holder, ov)
	if ph == nil {
		return
	}
	sp, ok := skilltext.LaterNamedExtraFor(ov, ph.SkillLevel)
	if !ok {
		return
	}
	rate, ok := t227ExtraRate(ov, ph.SkillLevel)
	if !ok {
		return
	}
	victim := e.t227HighestAtkFoeLocked(holder)
	if victim == nil {
		return
	}
	// B03-G04（t23）：15007312/713/714 的「「赋性」：…赋予自身〈命中率上升〉[〈暴击率上升〉
	// [〈攻击力上升〉]]状态，持续 1 回合」——b03L04EndowSelfBuffsLocked 内部按原文检查
	// holder.T227Marks[ov] 节流，必须在 t227ThrottleAllow 写入本回合标记之前执行。
	e.b03L04EndowSelfBuffsLocked(holder, ov)
	// 节流管整包（赋性自增益/净化/偷取/追加同属一次触发，见文件头口径）。
	if !t227ThrottleAllow(holder, ov, sp.ThrottleRounds, e.Round) {
		return
	}
	e.ExecuteDispelLocked(holder, 2, int(sp.CleanseSelf))
	syn := t227SynSkill(ov, ph.SkillLevel, rate, false, ignoreShare)
	if syn == nil {
		return
	}
	// 偷取在伤害前（文本顺序），目标即本次单伤目标。
	e.t227StealLocked(holder, victim, sp.StealCount, "t227:"+itoa32(ov))
	e.t227RunNamedExtraLocked(holder, syn, victim.Position, "t227-endow")
	e.addProceedingLocked(holder, float32(sp.PushSelf))
}

// t227FireDelayedLocked 延时爆弹：节流（整包一次触发）→ 自推 → 驱散 → 全伤 → 不可强化 → 击退。
// 持有者恒与外层行动者异侧，自推直接生效（无需 postAction 归位）。
func (e *CombatEngine) t227FireDelayedLocked(holder *CombatFighter, ov int32) {
	ph := t12SkillByOverview(holder, ov)
	if ph == nil {
		return
	}
	sp, ok := skilltext.LaterNamedExtraFor(ov, ph.SkillLevel)
	if !ok {
		return
	}
	rate, ok := t227ExtraRate(ov, ph.SkillLevel)
	if !ok {
		return
	}
	if !e.t227FoeHasBuffLocked(holder) {
		return
	}
	foes := e.t47LivingFoesLocked(holder)
	if len(foes) == 0 {
		return
	}
	if !t227ThrottleAllow(holder, ov, sp.ThrottleRounds, e.Round) {
		return
	}
	syn := t227SynSkill(ov, ph.SkillLevel, rate, true, false)
	if syn == nil {
		return
	}
	// 自推与文本前置同属一次触发（见文件头节流口径）。
	e.addProceedingLocked(holder, float32(sp.PushSelf))
	for _, f := range foes {
		e.ExecuteDispelLocked(f, 1, int(sp.DispelCount))
	}
	e.t227RunNamedExtraLocked(holder, syn, 0, "t227-delayed")
	specs := t227CarrierSpecs(ov, ph.SkillLevel)
	live := e.t47LivingFoesLocked(holder)
	e.t227GrantDebuffsLocked(holder, live, specs,
		t227ProbMap(specs, sp.IrresistProb), "t227:"+itoa32(ov))
	knockProb := t124DelayedKnockProb(holder, ov, ph.SkillLevel, sp.KnockProb)
	for _, f := range e.t47LivingFoesLocked(holder) {
		if e.rollActiveBuffProbabilityLocked(f, knockProb, "t227:delayed:"+itoa32(ov)+":knock", uint16(f.Position)) {
			e.addProceedingLocked(f, -float32(sp.KnockPct))
		}
	}
}

// t227KeepShare 合成技能分担旁路判定（仅 15007304 置位）。
func t227KeepShare(sk *CombatSkill) bool {
	return sk == nil || (!sk.T227IgnoreShare && sk.OverviewID != b03FeidiS3 && !skillFullIgnoreShare(sk))
}
