package combat

import (
	"server/config"
	"server/skilltext"
)

// hero-batch05：05 组 4 位战姬战斗消费者（SP克拉丽丝见 skill_fire_extension_hero_batch05.go）。
//
// 白名单内独占文件；不改共享入口。本文件只提供被调函数，主控按 report hunk 串行接入。
// 概率门统一走 t52Roll（测试用 SetT52RollForTest 注入）；抵抗门复用
// t68FixedResistBlocks + debuffResisted（与 T351ApplyStateLocked 同口径）。
// 状态 identity 断言一律按 Buffstate itemshow 反查，不写死 Buffstate 行（行漂移只换行不换族）。

// ---------- 通用落点 ----------

// h05ApplyStateLocked 单状态落点：概率门 → 统一抵抗门（ignoreResist 跳过；type1/3/护盾永不抵抗）→ 配表规格施加。
func (e *CombatEngine) h05ApplyStateLocked(caster, target *CombatFighter, stateID, prob, duration int32, ignoreResist bool) bool {
	if e == nil || caster == nil || target == nil || target.IsDead {
		return false
	}
	if !e.rollT52PercentLocked(target, prob, "h05:state:"+itoa32(stateID), uint16(target.Position)) {
		return false
	}
	return e.applyStateWithResistGateLocked(caster, target, stateID, prob, duration, stateApplyOptions{
		Cause:         "h05:state:" + itoa32(stateID) + ":resist",
		Ordinal:       uint16(target.Position),
		IgnoreResist:  ignoreResist,
		LegacyHostile: true,
	})
}

// h05HasItemShow 目标是否持有某 itemshow 族的状态（任一 Buffstate 行）。
func h05HasItemShow(f *CombatFighter, itemShow int32) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.ItemShow == itemShow {
			return true
		}
	}
	return false
}

// h05HasInfluence 目标是否持有某 bsInfluence 族状态（按配表 Influence 判定，不写死状态行）。
func h05HasInfluence(f *CombatFighter, influence int32) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == influence {
			return true
		}
	}
	return false
}

// h05HasStun 目标是否处于眩晕（bsInfluence==5102；宕机 5101 不算，两者原文分列）。
func h05HasStun(f *CombatFighter) bool { return h05HasInfluence(f, BuffInfluenceStun) }

// h05SpecStateID 按 Desc2 itemshow 取本技能本级解析出的 Buffstate 行（复用通用映射，不手写行号）。
func h05SpecStateID(ovID, level, itemShow int32) (int32, bool) {
	for _, sp := range ActiveBuffSpecsForSkill(ovID, level) {
		if sp.ItemShowID == itemShow {
			return sp.StateID, true
		}
	}
	return 0, false
}

// ---------- 重装盘羊瓦蕾莉亚 10000099 ----------

const (
	h05ValeriaS2 int32 = 15009902
)

// 3 技能觉醒变体 15009904（配表 note「重装盘羊瓦蕾莉亚_3技能觉醒」，maxLevel=7）：
// 与 15009903 同伤害句，追加「并赋予自身〈持续恢复〉状态，持续 2 回合」（I18n:27190-27196）。
// 旧 H05ValeriaOwnsPayload 只有定义无调用（其声明的「Desc2 通用覆盖」由 h05AdjustDesc2Specs 表达），
// t19 起删除，避免「仅定义无调用方」的死接线。
const h05ValeriaS3Awaken int32 = 15009904

// H05ValeriaS2Prob 本级触发概率（HP<=50% 时 +25，直接相加，原文"触发概率提高25%"）。
func H05ValeriaS2Prob(holder *CombatFighter, level int32) (int32, bool) {
	p, ok := skilltext.H05ValeriaS2Prob(level)
	if !ok || holder == nil {
		return 0, ok
	}
	if holder.MaxHP > 0 && holder.HP*2 <= holder.MaxHP {
		p += 25
	}
	return p, true
}

// H05ValeriaOnAttackedLocked S2：受到攻击后按本级概率赋予自身防御力上升 1 回合。
// hook 点（主控）：engine_skill.go 受击后置通道（t12/t216/t296 同一时点，真实命中之后）。
func (e *CombatEngine) H05ValeriaOnAttackedLocked(holder *CombatFighter, level int32) bool {
	if e == nil || holder == nil || holder.IsDead {
		return false
	}
	p, ok := H05ValeriaS2Prob(holder, level)
	if !ok {
		return false
	}
	stateID, ok := h05SpecStateID(h05ValeriaS2, level, 50999002)
	if !ok {
		return false
	}
	// 己方防御上升属增益，跳过效果抵抗门，只保留概率门。
	return e.h05ApplyStateLocked(holder, holder, stateID, p, 1, true)
}

// ---------- 黄珀骑士艾卡西亚 10000093 ----------

const (
	h05AkasiaS3 int32 = 15009303
	// 3 技能觉醒变体 15009304（note「黄珀骑士艾卡西亚_3技能觉醒」）：命中降低持续 2 回合（I18n:26768-26773）。
	h05AkasiaS3Awaken int32 = 15009304
)

// h05AkasiaHitDownState 命中率下降载体（Buffstate 50000065，itemshow 50999214，bsInfluence=114 Blind debuff）。
const h05AkasiaHitDownState int32 = 50000065

// H05AkasiaS3HitDownLocked S3/S3觉醒：按本级概率对敌方全体造成命中降低。
// 持续：15009303 = 1 回合；15009304（觉醒）原文为 2 回合（I18n:26768-26773）。
// 防御上升（Desc2 50999002，持续 1 回合）与无敌（Desc2 50999501，1 回合）走通用通道。
// hook 点（主控）：engine_skill.go 技能后置状态通道（t67PostSkillEffectsLocked 同一时点之后）。
func (e *CombatEngine) H05AkasiaS3HitDownLocked(actor *CombatFighter, targets []*CombatFighter, ovID, level int32) int {
	if e == nil || actor == nil {
		return 0
	}
	if ovID != h05AkasiaS3 && ovID != h05AkasiaS3Awaken {
		return 0
	}
	p, ok := skilltext.H05AkasiaS3HitDownProb(level)
	if !ok {
		return 0
	}
	dur := int32(1)
	if ovID == h05AkasiaS3Awaken {
		dur = 2
	}
	n := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if e.h05ApplyStateLocked(actor, t, h05AkasiaHitDownState, p, dur, false) {
			n++
		}
	}
	return n
}

// ---------- 克拉丽斯 10000120 ----------

const (
	h05ClariceS1 int32 = 15012001
	h05ClariceS2 int32 = 15012002
	h05ClariceS3 int32 = 15012003
	// 2 技能觉醒变体 15012004（note「克拉丽斯2技能觉醒」，免疫版言灵）：
	// Desc2 多一项 50999503〈免疫〉；持续 2 回合、推条 40..80% 与 15012002 逐级同值（I18n:28425-28430）。
	h05ClariceS2Awaken int32 = 15012004
)

// h05 15012002/15012003 状态载体。
const (
	h05ClariceBigAtkUpState int32 = 50120211 // 攻击力大幅上升（itemshow 50999101，本人行）
	h05ClariceCritDmgState  int32 = 50000086 // 暴击伤害上升（itemshow 50999004，通用代表行）
	h05ClariceLimitedState  int32 = 50120310 // 限次无敌（itemshow 50999506，本人行；描述"一定次数的伤害无效"）
)

// H05ClariceOwnsS2Payload S2 的增益对走本文件完整句（条件替换 + 觉醒版〈免疫〉），
// 主控在 hook C 跳过通用循环。15012004 的同句增益对与 15012002 相同并多一项〈免疫〉，
// 若两条路径都落子会重复挂载（同名刷新虽不叠加，但替换分支会与通用常规对同时存在）。
func H05ClariceOwnsS2Payload(ovID int32) bool {
	return ovID == h05ClariceS2 || ovID == h05ClariceS2Awaken
}

// H05ClariceOwnsS3Payload S3「缩短全体己方减益 1 回合后，为全体己方目标赋予 1 次〈限次无敌〉」
// 由本文件完整句独占（H05ClariceS3PostCastLocked，含 t93 缩短 + 全员授予）。
// 通用 Desc2 通道若同时落 50999506 族行，会给施法者多叠一层从未被消费的限次无敌实例
// （H05ClariceHasLimited/ConsumeLimited 只认本文件实例），故此处独占、通用通道跳过。
func H05ClariceOwnsS3Payload(ovID int32) bool { return ovID == h05ClariceS3 }

// h05AdjustDesc2Specs 组 05 的 Desc2 概率/持续原文校正（只动列出的技能，其余原样返回）。
//
// 15009303 艾卡西亚 S3（I18nData_Xls.lua:26755-26760 六级同句）：
//
//	「对敌方全体目标造成…伤害，有 35/40/50% 的概率对目标造成〈命中降低〉状态，持续 1 回合。
//	 为所有我方目标赋予〈防御力上升〉状态，持续 1 回合，自身获得〈无敌〉状态，持续 1 回合。」
//
// 35/40/50% 只属于〈命中降低〉；两条增益句没有概率词。通用解析按百分比顺序把同句概率
// 复制给两条增益（实测 35/40/50），会使防御力上升与无敌按概率漏挂——原文口径为无条件。
// 命中降低不在 Desc2 内（该技能 Desc2 只有 50999002,50999501），由
// H05AkasiaS3HitDownLocked 按 skilltext 表单独落点，不受本校正影响。
//
// 15009904 瓦蕾莉亚 3 技能觉醒（I18n:27190-27196）：
//
//	「…有 75/…/100% 的概率对目标造成〈标记〉状态，持续 2 回合；并赋予自身〈持续恢复〉状态，持续 2 回合。」
//
// 75/85/100% 只属于〈标记〉；〈持续恢复〉句没有概率词。通用解析会把同句概率复制给它
// （实测 75/85/100），使自身持续恢复按概率漏挂——原文口径为无条件。
//
// 只做概率/持续校正，不改 itemshow→state 的解析结果，也不接管落点。
func h05AdjustDesc2Specs(ovID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 {
		return specs
	}
	var forceProb []int32
	switch ovID {
	case h05AkasiaS3, h05AkasiaS3Awaken:
		if level < 1 || level > 6 {
			return specs
		}
		forceProb = []int32{50999002, 50999501} // 防御力上升 / 无敌（原文无概率词）
	case h05ValeriaS3Awaken:
		if level < 1 || level > 7 {
			return specs
		}
		forceProb = []int32{50999804} // 〈持续恢复〉（原文无概率词）
	default:
		return specs
	}
	out := make([]ActiveBuffSpec, len(specs))
	copy(out, specs)
	for i := range out {
		for _, want := range forceProb {
			if out[i].ItemShowID == want {
				out[i].Probability = 100
			}
		}
	}
	return out
}

// H05ClariceS1PushLocked S1：推进自身及除自身外我方攻击力最高目标行动条 N%。
// hook 点（主控）：engine_skill.go 技能结算后置（伤害落定之后）。
func (e *CombatEngine) H05ClariceS1PushLocked(actor *CombatFighter, level int32) bool {
	if e == nil || actor == nil || actor.IsDead {
		return false
	}
	pct, ok := skilltext.H05ClariceS1PushPct(level)
	if !ok {
		return false
	}
	amt := float32(pct / 100.0)
	e.addProceedingLocked(actor, amt)
	if best := h05TopAtkAlly(e, actor); best != nil {
		e.addProceedingLocked(best, amt)
	}
	return true
}

// h05TopAtkAlly 除自身外攻击力最高的存活己方目标（无他人时 nil，只推自身）。
func h05TopAtkAlly(e *CombatEngine, actor *CombatFighter) *CombatFighter {
	team := e.teamForSideLocked(actor.Side)
	var best *CombatFighter
	for _, pos := range combatPositions() {
		f := team[pos]
		if f == nil || f.IsDead || f == actor {
			continue
		}
		if best == nil || f.EffectiveAtk() > best.EffectiveAtk() {
			best = f
		}
	}
	return best
}

// H05ClariceS2PostCastLocked S2/S2觉醒完整句：目标暴击率满 100%（EffectiveCrit>=10000 万分比）
// 则攻击力上升→大幅、暴击率上升→暴击伤害上升；否则常规对；持续均为 2 回合；并推进目标 N%。
// 15012004（觉醒）同句多一项〈免疫〉（Desc2 50999503，持续 2 回合），条件替换对同样生效。
// hook 点（主控）：hook C（ActiveBuffSpecsForSkill 读出 specs 之后，T351 hook C 同一位置）。
func (e *CombatEngine) H05ClariceS2PostCastLocked(actor, target *CombatFighter, ovID, level int32) bool {
	if e == nil || actor == nil || target == nil || target.IsDead {
		return false
	}
	if !H05ClariceOwnsS2Payload(ovID) || level < 1 || level > 6 {
		return false
	}
	h05ApplyPair := func(itemShow, fallback int32) {
		// 己方增益与觉醒〈免疫〉均为无条件赋予，跳过效果抵抗门。
		if id, ok := h05SpecStateID(ovID, level, itemShow); ok {
			e.h05ApplyStateLocked(actor, target, id, 100, 2, true)
			return
		}
		if fallback != 0 {
			e.h05ApplyStateLocked(actor, target, fallback, 100, 2, true)
		}
	}
	if target.EffectiveCrit() >= 10000 {
		h05ApplyPair(50999101, h05ClariceBigAtkUpState)
		h05ApplyPair(50999004, h05ClariceCritDmgState)
	} else {
		h05ApplyPair(50999001, 0)
		h05ApplyPair(50999003, 0)
	}
	if ovID == h05ClariceS2Awaken {
		h05ApplyPair(50999503, 0) // 〈免疫〉：觉醒版同句第三项，原文无条件、持续 2 回合
	}
	if pct, ok := skilltext.H05ClariceS2PushPct(level); ok {
		e.addProceedingLocked(target, float32(pct/100.0))
	}
	return true
}

// H05ClariceS3PostCastLocked S3：全体己方减益持续-1（复用 t93），再赋予全体 1 次限次无敌。
// hook 点（主控）：engine_skill.go 技能结算后置（伤害落定之后）。
func (e *CombatEngine) H05ClariceS3PostCastLocked(actor *CombatFighter, level int32) int {
	if e == nil || actor == nil || actor.IsDead {
		return 0
	}
	if level < 1 || level > 6 {
		return 0
	}
	e.t93ShortenAlliedDebuffsLocked(actor, 1)
	n := 0
	for _, pos := range combatPositions() {
		f := e.teamForSideLocked(actor.Side)[pos]
		if f == nil || f.IsDead {
			continue
		}
		spec := BuffSpecFromConfig(h05ClariceLimitedState, 0)
		if spec == nil {
			return n
		}
		spec.Label = "h05:12003:limited"
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		if e.applyBuffLocked(f.Side, f.Position, spec) {
			n++
		}
	}
	return n
}

// isLimitedInvincibleStateID reports whether stateID belongs to the limited-hit
// invincibility family (h05ClariceLimitedState or Buffstate.Influence == 5051).
func isLimitedInvincibleStateID(stateID int32) bool {
	if stateID == h05ClariceLimitedState {
		return true
	}
	st, ok := config.GetConfigManager().GetBuffState(stateID)
	return ok && st != nil && st.Influence == 5051
}

// H05ClariceHasLimited 己方目标是否处于限次无敌（50120310 / 50138310 等 bsInfluence=5051 实例）。
func H05ClariceHasLimited(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && isLimitedInvincibleStateID(b.StateID) {
			return true
		}
	}
	return false
}

// consumeLimitedInvincibleLocked consumes 1 hit of limited-hit invincibility
// across all bsInfluence=5051 states (decrementing Uses when >1, or removing).
func (e *CombatEngine) consumeLimitedInvincibleLocked(target *CombatFighter) bool {
	if e == nil || target == nil {
		return false
	}
	for _, b := range target.Buffs {
		if b != nil && isLimitedInvincibleStateID(b.StateID) {
			if b.Uses > 1 {
				b.Uses--
				return true
			}
			targetBuff := b
			e.logBuffEventLocked("consume", target, b, "limited_invincible")
			e.removeFighterBuffsLocked(target, "limited_invincible_depleted", func(cur *CombatBuff) bool {
				return cur == targetBuff
			})
			return true
		}
	}
	return false
}

// H05ClariceConsumeLimitedLocked 消费一次限次无敌（伤害无效并移除或扣减次数）。
// hook 点（主控）：engine_skill.go 主伤害循环无敌分支（5001 无敌同一位置，之前）。
func (e *CombatEngine) H05ClariceConsumeLimitedLocked(target *CombatFighter) bool {
	return e.consumeLimitedInvincibleLocked(target)
}

// H05ClariceCounterLocked S3「接替战斗」：敌方攻击技能后，若己方有目标处于限次无敌，
// 则反击（单体 137.8/151.5×4/179.1% + 自推 20/20/25/25/35/35%），1 回合内仅触发 1 次。
// hook 点（主控）：敌方攻击技能结算后（t35 反击同域；isExtraAction 域内不触发）。
func (e *CombatEngine) H05ClariceCounterLocked(holder, attacker *CombatFighter, level int32) bool {
	if e == nil || holder == nil || holder.IsDead || attacker == nil || attacker.IsDead {
		return false
	}
	// HERO-P1-17 + [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-06b:
	// 眩晕/宕机(5102/5101)或被动封禁时不得反击且不得提前烧掉本回合反击额度；
	// 仅〈技能干扰〉(5103) 时该被动反击（stageparam=3, counter=true）允许在 skillfw_live_cast.go 放行。
	if e.passivesDisabled || e.fighterHasPassiveLockLocked(holder) || t225HasControl(holder) {
		return false
	}
	if level < 1 || level > 6 {
		return false
	}
	cycleRound := e.currentCycleRoundLocked()
	onceKey := actorKey(holder) + "|" + itoa32(h05ClariceS3) + "|h05-12003-counter"
	if e.t296Once != nil {
		if r, ok := e.t296Once[onceKey]; ok && r == cycleRound {
			return false
		}
	}
	// 调用者保存攻击前的限次无敌条件；结算时末次无敌可能已被本次攻击消耗。
	rate, ok := skilltext.H05ClariceS3CounterRate(level)
	if !ok {
		return false
	}
	slot, sk := h05SkillSlot(holder, h05ClariceS3)
	if sk == nil {
		return false
	}
	sumID, branchID, rates, segSum := h05ClariceCounterBranch(sk, level)
	profile := &CombatSkill{
		OverviewID: h05ClariceS3, SkillLevel: level, SkillPos: sk.SkillPos,
		IsPassive: false, TargetAmount: 1, BoxType: 1,
		Rates: rates, SegSumRaw: segSum, TotalRate: rate / 100.0, TextRateApplied: true, TextRatePct: rate,
		SumID: sumID, BranchID: branchID,
	}
	if !e.t35RunExtraLocked(t35ExtraReq{actor: holder.ID, actorRef: t35ActorRefForEngineLocked(e, holder), actorRefRequired: true, slot: slot, targetPos: attacker.Position,
		skill: profile, key: t35EventKey("h05-12003-counter", holder.ID, attacker.ID), stageparam: 3, counter: true}) {
		return false
	}
	if e.t296Once == nil {
		e.t296Once = map[string]int32{}
	}
	e.t296Once[onceKey] = cycleRound
	if pct, ok := skilltext.H05ClariceS3CounterPushPct(level); ok {
		e.addProceedingLocked(holder, float32(pct/100.0))
	}
	return true
}

// h05ClariceCounterBranch 从 15012003 对应等级分支中选取反击攻击分支（BoxType==1：
// 11012050/51/52 + 13012050/51/52，11段 Σ=1.0），避免误发 Buff 分支 11012030/13012030。
func h05ClariceCounterBranch(sk *CombatSkill, level int32) (sumID, branchID int32, rates []float64, segSum float64) {
	if sk != nil && sk.SkillLevel == level {
		for _, br := range sk.SumBranches {
			if br.BoxType == 1 && br.SumID > 0 && br.BranchID > 0 && len(br.Rates) > 0 {
				return br.SumID, br.BranchID, br.Rates, br.SegSumRaw
			}
		}
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if rs := mgr.ResolveSkill(h05ClariceS3, level); rs != nil {
			for _, br := range rs.SumBranches {
				if br.BoxType == 1 && br.SumID > 0 && br.BranchID > 0 && len(br.Rates) > 0 {
					return br.SumID, br.BranchID, br.Rates, br.SegSumRaw
				}
			}
		}
	}
	if sk != nil {
		return sk.SumID, sk.BranchID, sk.Rates, sk.SegSumRaw
	}
	return 0, 0, nil, 0
}

// h05SkillSlot 持有者身上某 overview 技能的槽位与实例。
func h05SkillSlot(f *CombatFighter, ovID int32) (int32, *CombatSkill) {
	for _, slot := range t114SortedSlots(f) {
		if sk := f.Skills[slot]; sk != nil && sk.OverviewID == ovID {
			return slot, sk
		}
	}
	return 0, nil
}

// ---------- 夜烬骑士普莉西亚 10000219 ----------

const (
	h05PrishiaS2 int32 = 15021902
	h05PrishiaS3 int32 = 15021903
	// S1 觉醒变体 15021904（note「夜烬骑士辉锑骑士1技能觉醒」）：
	// 「若自身能量小于 60，本技能强化为群体攻击，并为自身增加 5 点能量，若敌方目标数量大于 2 名，
	//   额外为自身增加 5 点能量」（I18n:32212-32217）。
	h05PrishiaS1Awaken int32 = 15021904
	// RANK3/RANK5 的 S2 变体（配表 note「夜烬骑士辉锑骑士2技能-RANK3/-RANK5」，同句同 Desc2）。
	h05PrishiaS2Rank3 int32 = 15021905
	h05PrishiaS2Rank5 int32 = 15021906
	// S3 专武变体 15021911/12/13/14（同句，仅 cpGain 20/20/20/40 不同）。
	h05PrishiaS3Weapon1  int32 = 15021911
	h05PrishiaS3Weapon10 int32 = 15021912
	h05PrishiaS3Weapon20 int32 = 15021913
	h05PrishiaS3Weapon30 int32 = 15021914
)

// h05 15021902/15021903 载体。
const (
	h05PrishiaShieldState int32 = 50001320 // 防护罩（bsInfluence=5099 族）
	h05PrishiaCritDmgDown int32 = 50219312 // 暴击伤害下降（itemshow 50999204，本人行）
)

const (
	h05PrishiaBetaLabel = "h05:21902:beta"
)

// H05PrishiaOwnsS3Payload S3 的双减益走本文件能量门完整句，主控在 hook C 跳过通用循环。
// 专武变体 15021911..15021914 与 15021903 同句（I18n_1:2384-2423 逐字相同，仅 cpGain 不同），
// 一并独占，避免落到通用通道把"持续 2 回合"读成默认 1。
func H05PrishiaOwnsS3Payload(ovID int32) bool {
	switch ovID {
	case h05PrishiaS3, h05PrishiaS3Weapon1, h05PrishiaS3Weapon10, h05PrishiaS3Weapon20, h05PrishiaS3Weapon30:
		return true
	}
	return false
}

// H05PrishiaBattleStartLocked S2：关卡开始时获得 40 基础能量，RANK3 起每波额外获得 20。
// 能量在防御快照前结算，并与通用 t216 能量消费者共享去重标记。
func (e *CombatEngine) H05PrishiaBattleStartLocked(holder *CombatFighter) bool {
	if e == nil || holder == nil || holder.IsDead {
		return false
	}
	sk, ok := h05PrishiaS2Skill(holder)
	if !ok {
		return false
	}
	if e.t216BattleStartStampOnce(holder, sk.OverviewID, 'b') {
		holder.CP = 40
	}
	if e.t216BattleStartStampOnce(holder, sk.OverviewID, 'w') &&
		(holder.Rank >= 3 || sk.OverviewID == h05PrishiaS2Rank3 || sk.OverviewID == h05PrishiaS2Rank5) {
		holder.CP += 20
	}
	if holder.BaseCP > 0 && holder.CP > holder.BaseCP {
		holder.CP = holder.BaseCP
	}
	return true
}

// H05PrishiaS1AwakenStrong 15021904 原文「若自身能量小于 60，本技能强化为群体攻击」：
// 按**施放瞬间**能量判定（同一条件同时决定 +5/+5 能量句）。
func H05PrishiaS1AwakenStrong(actor *CombatFighter) bool {
	return actor != nil && !actor.IsDead && actor.CP < 60
}

// H05PrishiaS1AwakenEnergyLocked 强化分支的能量句：+5；敌方目标数量大于 2 名再 +5。
// 时点：与强化判定同一处（施放判定点）。原文只写「并为自身增加」，未写时点，按施放判定点记（推断）。
func (e *CombatEngine) H05PrishiaS1AwakenEnergyLocked(actor *CombatFighter) int32 {
	if e == nil || actor == nil || actor.IsDead {
		return 0
	}
	foes := 0
	pool := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
	for _, pos := range combatPositions() {
		if f := pool[pos]; f != nil && !f.IsDead {
			foes++
		}
	}
	gain := int32(5)
	if foes > 2 {
		gain += 5
	}
	actor.CP += gain
	if actor.BaseCP > 0 && actor.CP > actor.BaseCP {
		actor.CP = actor.BaseCP
	}
	return gain
}

// h05PrishiaWeaponAttackPassive S3 专武 10/20/30 级（15021912/13/14）附加被动：
// 「自身攻击时，为自身增加 5 点能量，若己方存活目标数量大于 2 名，额外为自身增加 5 点能量」
// （I18n:32264-32269；配表 lv1Passive=[50219410] 与 15021911 的区别一致）。
// 15021911（专武 1 级）无此句亦无 lv1Passive ⇒ 不含该被动。
func h05PrishiaWeaponAttackPassive(ovID int32) bool {
	switch ovID {
	case h05PrishiaS3Weapon10, h05PrishiaS3Weapon20, h05PrishiaS3Weapon30:
		return true
	}
	return false
}

// H05PrishiaWeaponAttackEnergyLocked 专武被动落点：自身每次攻击后 +5，己方存活 > 2 名再 +5。
// 「己方存活目标数量」按己方存活单位数（含自身）计——原文未排除自身（推断）。
func (e *CombatEngine) H05PrishiaWeaponAttackEnergyLocked(actor *CombatFighter) int32 {
	if e == nil || actor == nil || actor.IsDead {
		return 0
	}
	gain := int32(5)
	if n := len(t16AllLivingAllies(e, actor)); n > 2 {
		gain += 5
	}
	actor.CP += gain
	if actor.BaseCP > 0 && actor.CP > actor.BaseCP {
		actor.CP = actor.BaseCP
	}
	return gain
}

// h05PrishiaS2Skill 取持有者身上的 S2 被动（15021902 与 RANK3/RANK5 变体同句同 Desc2）。
func h05PrishiaS2Skill(holder *CombatFighter) (*CombatSkill, bool) {
	if holder == nil {
		return nil, false
	}
	for _, ov := range []int32{h05PrishiaS2, h05PrishiaS2Rank3, h05PrishiaS2Rank5} {
		if _, sk := h05SkillSlot(holder, ov); sk != nil {
			return sk, true
		}
	}
	return nil, false
}

// h05PrishiaTier 单体 guard 档位（能量≥60/40/20 → 档2/1/0）。
func h05PrishiaTier(energy int32) int {
	switch {
	case energy >= 60:
		return 2
	case energy >= 40:
		return 1
	case energy >= 20:
		return 0
	}
	return -1
}

// H05PrishiaGuardSingleLocked S2：敌方非全体攻击前，按能量档消耗 10/20/30 为被攻击己方目标
// 赋予 2000×(档+1)系护罩（L1..L6 见 skilltext 表）。返回档位（-1=未触发）。
// hook 点（主控）：engine_skill.go 敌方攻击伤害结算前（目标确定之后、伤害之前）。
func (e *CombatEngine) H05PrishiaGuardSingleLocked(holder, victim *CombatFighter, level int32) int {
	if e == nil || holder == nil || holder.IsDead || victim == nil || victim.IsDead {
		return -1
	}
	tier := h05PrishiaTier(holder.CP)
	if tier < 0 {
		return -1
	}
	cost := int32(10 * (tier + 1))
	if holder.CP < cost {
		return -1
	}
	amount, ok := skilltext.H05PrishiaS2ShieldAmount(level, tier)
	if !ok {
		return -1
	}
	holder.CP -= cost
	// t31：授予同时登记到「本次攻击的 β 收尾清单」，保证同次攻击后一定清除（含被打光的情形）。
	e.h05BetaGrantLocked(holder, victim, tier, amount)
	return tier
}

// H05PrishiaGuardAoELocked S2：敌方全体攻击前，能量≥30/60/90 时按 10/20/30 为除自身外
// 每名己方目标赋予护罩（费用从普莉西亚能量按人扣除，不足则按站位顺序停授；推断见 report）。
// hook 点（主控）：同上 AoE 分支。
func (e *CombatEngine) H05PrishiaGuardAoELocked(holder *CombatFighter, level int32) int {
	if e == nil || holder == nil || holder.IsDead {
		return 0
	}
	var tier int
	var cost int32
	switch {
	case holder.CP >= 90:
		tier, cost = 2, 30
	case holder.CP >= 60:
		tier, cost = 1, 20
	case holder.CP >= 30:
		tier, cost = 0, 10
	default:
		return 0
	}
	amount, ok := skilltext.H05PrishiaS2ShieldAmount(level, tier)
	if !ok {
		return 0
	}
	n := 0
	for _, pos := range combatPositions() {
		f := e.teamForSideLocked(holder.Side)[pos]
		if f == nil || f.IsDead || f == holder {
			continue
		}
		if holder.CP < cost {
			break
		}
		holder.CP -= cost
		if e.h05BetaGrantLocked(holder, f, tier, amount) {
			n++
		}
	}
	return n
}

// h05HasOwnShield 目标身上是否存在**实际盾值**（原文句7「每名处于防护罩的队友」按盾量判定）。
//
// t31：不能只看护盾族状态存在——护盾被打光后记录会短暂留在 Buffs 里（TickValue=0），
// 只看状态存在会把 RANK5 的「每名处于防护罩的队友 +5%」算成幽灵计数（t28 §4 定位）。
// 未改口径：这里不裁定「队友」是否含自身，调用方仍按原样遍历。
func h05HasOwnShield(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	if f.Shield > 0 {
		return true
	}
	for _, b := range f.Buffs {
		if b != nil && b.TickValue > 0 && isShieldBuffState(b.StateID) {
			return true
		}
	}
	return false
}

// H05PrishiaRefreshDefLocked S2：按当前能量重算防御提升（每 1 点能量 +0.5% 防御，千分比 5/点）。
// hook 点（主控）：战斗开始及场上每次回合结束时（t225 回合结束同一分发）。
func (e *CombatEngine) H05PrishiaRefreshDefLocked(holder *CombatFighter) bool {
	e.t311DefEnergySnapshotLocked(holder)
	return holder.T311DefEnergy == holder.CP
}

// H05PrishiaApplyS3Locked S3 能量门完整句：能量≥20/40/60 三档，
// 档0/1 按档概率赋予攻击下降 2 回合；档2 追加暴击伤害下降 2 回合。
// energy 为施放时快照（调用方传入 holder.CP）。
// hook 点（主控）：hook C（ActiveBuffSpecsForSkill 读出之后）。
func (e *CombatEngine) H05PrishiaApplyS3Locked(actor *CombatFighter, targets []*CombatFighter, level, energy int32) int {
	if e == nil || actor == nil {
		return 0
	}
	var tier int
	switch {
	case energy >= 60:
		tier = 2
	case energy >= 40:
		tier = 1
	case energy >= 20:
		tier = 0
	default:
		return 0
	}
	if level < 1 || level > 6 {
		return 0
	}
	p, ok := skilltext.H05PrishiaS3TierProb(level, tier)
	if !ok {
		return 0
	}
	n := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if e.h05ApplyStateLocked(actor, t, 50000017, p, 2, false) {
			n++
		}
		if tier == 2 && e.h05ApplyStateLocked(actor, t, h05PrishiaCritDmgDown, p, 2, false) {
			n++
		}
	}
	return n
}

// 保存攻击前触发条件；护盾费用每次技能只结一次，反击在主行动结算后执行。
func (e *CombatEngine) h05BeforeAttackLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, amount int32) []*CombatFighter {
	// t31：每次攻击的 β 授盾记录归零（上一次若未收尾，只清不留、不返能）。
	e.h05BetaBeginAttackLocked()
	if e.passivesDisabled {
		return nil
	}
	holders := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
	var counters []*CombatFighter
	for _, holder := range holders {
		if passive, ok := h05PrishiaS2Skill(holder); ok {
			if amount == -1 || (sk.OverviewID == 15008301 && HeroBatch01LydiaBasicAOE(actor)) {
				e.H05PrishiaGuardAoELocked(holder, passive.SkillLevel)
			} else {
				for _, target := range targets {
					if target.Side == holder.Side {
						e.H05PrishiaGuardSingleLocked(holder, target, passive.SkillLevel)
					}
				}
			}
		}
		if e.t296AllowCounterLocked(actor, sk) && t12SkillByOverview(holder, h05ClariceS3) != nil {
			for _, ally := range t16AllLivingAllies(e, holder) {
				if H05ClariceHasLimited(ally) {
					counters = append(counters, holder)
					break
				}
			}
		}
	}
	return counters
}

func (e *CombatEngine) h05AfterAttackLocked(actor *CombatFighter, sk *CombatSkill, targets, counterHolders []*CombatFighter, res *SkillExecutionResult, isExtraAction bool) {
	if sk == nil {
		return
	}
	if sk.OverviewID == h05ClariceS1 {
		e.H05ClariceS1PushLocked(actor, sk.SkillLevel)
	}
	// 普莉西亚 S3 专武被动（15021912/13/14）「自身攻击时 +5 能量，己方存活>2 再 +5」（原文附加句）。
	if h05PrishiaWeaponAttackPassive(sk.OverviewID) {
		e.H05PrishiaWeaponAttackEnergyLocked(actor)
	}
	if !e.passivesDisabled {
		holders := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
		// t31：β 盾收尾改为按「本次攻击授出的记录」精确清除（见 hero_batch05_beta_lifecycle.go）：
		// 零值残留同样清除、只清本次授出的盾、不碰其它来源/此前的护盾；FinalShield 由收尾统一回填。
		e.h05BetaSettleLocked(true, res)
		// RANK5 变体（15021906，或持有 15021902/15021905 且 Rank >= 5）S2 末句：敌方攻击后推进自身行动条 5%，每名处于防护罩的队友再 +5%。
		for _, holder := range holders {
			s2, ok := h05PrishiaS2Skill(holder)
			if !ok || holder.IsDead {
				continue
			}
			if s2.OverviewID != h05PrishiaS2Rank5 && holder.Rank < 5 {
				continue
			}
			push := float32(0.05)
			for _, ally := range t16AllLivingAllies(e, holder) {
				if ally != nil && !ally.IsDead && h05HasOwnShield(ally) {
					push += 0.05
				}
			}
			e.addProceedingLocked(holder, push)
		}
		for _, holder := range counterHolders {
			if passive := t12SkillByOverview(holder, h05ClariceS3); passive != nil {
				e.H05ClariceCounterLocked(holder, actor, passive.SkillLevel)
			}
		}
		for _, ally := range t16AllLivingAllies(e, actor) {
			e.T351OnAllyPostAttackLocked(ally, actor)
		}
		didReset310 := false
		if len(targets) > 0 {
			didReset310 = e.T351AfterActiveAttackLocked(actor, sk, targets[0], res, isExtraAction)
		}
		if !isExtraAction && !didReset310 {
			e.T351OnActive310PostAttackLocked(actor, sk, res)
		}
	}
}
