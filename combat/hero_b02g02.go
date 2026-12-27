package combat

// hero_b02g02：B02-G02（组02）五位战姬的真实缺口实现。
//
// 归属（skillInfo + 觉醒/RANK/专武变体；独立 exSkill 键是远征技能名，不进战斗口径）：
//   10000009 六道之刃修罗：15000901/15000902/15000903；觉醒 15000904（S1 科技3）；
//     RANK 15000905（S2-RANK1）/15000906（S2-RANK2）；rankAg=0（无 RANK 机体行）；无专武。
//   10000011 战斧猫布鲁：15001101/15001102（被动）/15001103；觉醒 15001104（S3 觉醒）；
//     rankAg=0；无专武。
//   10000012 粉鸢骑士希尔维娅：15001201/15001202/15001203；觉醒 15001204（S2 觉醒）；
//     rankAg=0；专武 1012：S3 15001203对应15001211。
//   10000014 猫头鹰温妮：15001401/15001402/15001403；觉醒 15001404（S3 觉醒）；
//     rankAg=0；无专武。
//   10000017 观察者奥妮安：15001701/15001702（被动）/15001703；觉醒 15001704（S2 被动觉醒）；
//     rankAg=0；无专武。
//
// 已有通用消费直接覆盖（本文件不重复实现，测试族锁定）：
//   伤害倍率走 RateTable + 文案混合公式；debuff与增益概率持续走 ActiveBuffSpecsForSkill；
//   防御生命速度转伤害走 textStatScaleBasePowerWith。
// 本文件只补通用链没有的三个真实缺口：H1 修罗能量池（含 RANK2 己方攻击增幅）；H2 布鲁被动；H3 奥妮安被动。
// 纪律：接线点见各函数头 HOOK 注释，由总控合并期接入。数值取自 I18n 精确级原文，失败 fail-closed。

import (
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

// ---------- H1 修罗能量 ----------

const (
	b02ShuraS2      int32 = 15000902
	b02ShuraS2Rank1 int32 = 15000905
	b02ShuraS2Rank2 int32 = 15000906
	b02ShuraS3      int32 = 15000903
)

func b02ShuraIsS2(ovID int32) bool {
	return ovID == b02ShuraS2 || ovID == b02ShuraS2Rank1 || ovID == b02ShuraS2Rank2
}

func b02FighterHasOV(f *CombatFighter, ovID int32) bool {
	if f == nil {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID == ovID {
			return true
		}
	}
	return false
}

func b02ShuraIsS2Holder(f *CombatFighter) bool {
	return b02FighterHasOV(f, b02ShuraS2) || b02FighterHasOV(f, b02ShuraS2Rank1) || b02FighterHasOV(f, b02ShuraS2Rank2)
}

func b02ShuraHolder(e *CombatEngine, side UnitSide) *CombatFighter {
	if e == nil {
		return nil
	}
	for _, pool := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range pool {
			if f == nil || f.IsDead || f.Side != side {
				continue
			}
			if b02ShuraIsS2Holder(f) {
				return f
			}
		}
	}
	return nil
}

func b02ShuraDesc(ovID, level int32) string {
	if level <= 0 {
		return ""
	}
	if text, ok := skilltext.DescFor(ovID, level); ok {
		return text
	}
	return ""
}

// b02ScanIntAfter 锚点后第一个整数（剥标签；上限 cap，超限无数 fail-closed）。
func b02ScanIntAfter(desc, anchor string, cap int32) (int32, bool) {
	plain := stripSkillTextTags(desc)
	idx := strings.Index(plain, anchor)
	if idx < 0 {
		return 0, false
	}
	rest := plain[idx+len(anchor):]
	start := -1
	for i := 0; i < len(rest); i++ {
		if rest[i] >= 48 && rest[i] <= 57 {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, false
	}
	end := start
	for end < len(rest) && rest[end] >= 48 && rest[end] <= 57 {
		end++
	}
	v, err := strconv.Atoi(rest[start:end])
	if err != nil || v <= 0 || int32(v) > cap {
		return 0, false
	}
	return int32(v), true
}

// b02ScanFloatAfter 锚点后第一个小数（含整数形态）。
func b02ScanFloatAfter(desc, anchor string) (float64, bool) {
	plain := stripSkillTextTags(desc)
	idx := strings.Index(plain, anchor)
	if idx < 0 {
		return 0, false
	}
	rest := plain[idx+len(anchor):]
	start := -1
	for i := 0; i < len(rest); i++ {
		if (rest[i] >= 48 && rest[i] <= 57) || rest[i] == 46 {
			start = i
			break
		}
	}
	if start < 0 {
		return 0, false
	}
	end := start
	dots := 0
	for end < len(rest) && ((rest[end] >= 48 && rest[end] <= 57) || rest[end] == 46) {
		if rest[end] == 46 {
			dots++
			if dots > 1 {
				break
			}
		}
		end++
	}
	v, err := strconv.ParseFloat(rest[start:end], 64)
	if err != nil || v <= 0 || v > 1000 {
		return 0, false
	}
	return v, true
}

// b02ShuraCastGain 施放能量数（精确级原文；非法 fail-closed）。
// 原文 S2 L1..L6 = 10/12/14/14/17/20；RANK1/RANK2 L1..L6 = 20/22/24/24/27/30。
func b02ShuraCastGain(ovID, level int32) (int32, bool) {
	if !b02ShuraIsS2(ovID) || level <= 0 {
		return 0, false
	}
	return b02ScanIntAfter(b02ShuraDesc(ovID, level), "释放增加全体我方目标", 1000)
}

func b02ShuraAddCP(f *CombatFighter, delta int32) {
	if f == nil || delta <= 0 || f.BaseCP <= 0 {
		return
	}
	f.CP += delta
	if f.CP > f.BaseCP {
		f.CP = f.BaseCP
	}
}

// b02ShuraBattleStartLocked 关卡开始持有者获得 20 基础能量。
// HOOK（总控接入）：战斗构建期/换波重建后，对修罗持有者调用一次。
func b02ShuraBattleStartLocked(f *CombatFighter) {
	if f == nil || f.IsDead || !b02ShuraIsS2Holder(f) {
		return
	}
	if f.CP < 20 {
		f.CP = 20
	}
	if f.BaseCP > 0 && f.CP > f.BaseCP {
		f.CP = f.BaseCP
	}
}

// b02ShuraAllyTurnStartLocked 任意己方单位回合开始 +10（修罗存活时）。
// HOOK（总控接入）：个体回合开始事件，turnF 为本回合行动者。
func b02ShuraAllyTurnStartLocked(e *CombatEngine, turnF *CombatFighter) {
	if e == nil || e.passivesDisabled || turnF == nil || turnF.IsDead {
		return
	}
	holder := b02ShuraHolder(e, turnF.Side)
	if holder == nil || e.fighterHasPassiveLockLocked(holder) {
		return
	}
	b02ShuraAddCP(turnF, 10)
}

// b02LivingAllies 同阵营存活单位（含自己）。
func b02LivingAllies(e *CombatEngine, actor *CombatFighter) []*CombatFighter {
	return e.livingAlliesOrderedLocked(actor, false)
}

// b02ShuraApplyS2Locked S2 施放：全体己方能量 +gain；双 buff 走真实通用消费。
// HOOK（总控接入）：S2 施放结算点（按原文释放时点）。
func b02ShuraApplyS2Locked(e *CombatEngine, actor *CombatFighter, ovID, level int32) int {
	if e == nil || actor == nil || actor.IsDead || !b02ShuraIsS2(ovID) {
		return 0
	}
	if level <= 0 {
		level = 1
	}
	gain, ok := b02ShuraCastGain(ovID, level)
	if !ok {
		return 0
	}
	allies := b02LivingAllies(e, actor)
	for _, f := range allies {
		b02ShuraAddCP(f, gain)
	}
	skills := BuildAGSkillsFromIDs([]int32{ovID}, []int32{level})
	var sk *CombatSkill
	for _, s := range skills {
		sk = s
		break
	}
	if sk == nil {
		return len(allies)
	}
	e.applyActiveSkillBuffsLocked(actor, sk, allies)
	return len(allies)
}

// b02ShuraDRPct 受击减伤档（自身能量）：>=80 → 20，>=50 → 15，>=20 → 10，否则 0。
// HOOK（总控接入）：受击减伤链（t299/max 归一区，取最大口径由总控裁决）。
func b02ShuraDRPct(energy int32) int32 {
	switch {
	case energy >= 80:
		return 20
	case energy >= 50:
		return 15
	case energy >= 20:
		return 10
	default:
		return 0
	}
}

// b02ShuraS3Base S3 基础倍率（精确级原文；非法 fail-closed）。
// 原文 L1..L6：106/111.3/116.6/121.9/132.5/148.4。
func b02ShuraS3Base(level int32) (float64, bool) {
	v, ok := b02ScanFloatAfter(b02ShuraDesc(b02ShuraS3, level), "对全体敌方目标造成")
	if !ok {
		return 0, false
	}
	return v / 100.0, true
}

// b02ShuraS3Multiplier S3 最终倍率（纯函数，逐项独立相乘）。
// 原文：基础 ×（1 + 自身能量×0.2%）× 除自身外每 20 点己方能量 +3%（每人封顶 100 点）
// × 对能量为 0 的敌人 +15%。敌方恒无能量池，恒取 1.15（推断-强）。
func b02ShuraS3Multiplier(base float64, selfEnergy int32, allyEnergies []int32, targetZeroEnergy bool) float64 {
	mult := base
	if selfEnergy > 0 {
		mult *= 1.0 + float64(selfEnergy)*0.002
	}
	steps := int32(0)
	for _, ae := range allyEnergies {
		if ae <= 0 {
			continue
		}
		capped := ae
		if capped > 100 {
			capped = 100
		}
		steps += capped / 20
	}
	if steps > 0 {
		mult *= 1.0 + float64(steps)*0.03
	}
	if targetZeroEnergy {
		mult *= 1.15
	}
	return mult
}

// b02ShuraS3NoCounter S3 本次攻击不会被反击（HOOK：反击 gate，总控接入）。
func b02ShuraS3NoCounter(ovID int32) bool { return ovID == b02ShuraS3 }

// b02ShuraS3ConsumeLocked S3 攻击后消耗自身全部能量（HOOK：S3 结算末尾）。
func b02ShuraS3ConsumeLocked(actor *CombatFighter) {
	if actor == nil {
		return
	}
	actor.CP = 0
}

// ---------- H2 布鲁被动 ----------

const b02BruluS2 int32 = 15001102

// b02BruluAssistBonus 援助攻击率加成（L1..L6 = 5/6/7/8/9/10）。
// HOOK（总控接入）：援助概率求值处，与 Append 面板值相加。
func b02BruluAssistBonus(level int32) (int32, bool) {
	if level < 1 || level > 6 {
		return 0, false
	}
	return 4 + level, true
}

// b02BruluS1BoostPP 援助攻击中 S1 防御下降概率 +25pp（全级恒定，百分点相加）。
// HOOK（总控接入）：援助施放的 S1 specs 概率项 +25（封顶 100 由通用门处理）。
func b02BruluS1BoostPP() int32 { return 25 }

// ---------- H3 奥妮安被动 ----------

// b02OnianS2Prob 每次攻击后自挂速度上升概率（L1..L6 = 80/82/85/90/95/100）。
func b02OnianS2Prob(level int32) (int32, bool) {
	switch level {
	case 1:
		return 80, true
	case 2:
		return 82, true
	case 3:
		return 85, true
	case 4:
		return 90, true
	case 5:
		return 95, true
	case 6:
		return 100, true
	default:
		return 0, false
	}
}

// b02OnianS2Dur 速度上升持续 1 回合（全级恒定）。
// HOOK（总控接入）：攻击结算后触发点。
func b02OnianS2Dur() int32 { return 1 }

// ---------- H4 温妮 S1 收件人 ----------

const b02WinnieS1 int32 = 15001401

// b02WinnieS1LowestAlly 生命比例最低的存活友方（nil = 无候选）。
func b02WinnieS1LowestAlly(e *CombatEngine, actor *CombatFighter) *CombatFighter {
	allies := b02LivingAllies(e, actor)
	var best *CombatFighter
	var bestNum, bestDen int64
	for _, f := range allies {
		if f == nil || f.IsDead || f.MaxHP <= 0 || f.HP < 0 {
			continue
		}
		if best == nil || int64(f.HP)*bestDen < bestNum*int64(f.MaxHP) {
			best = f
			bestNum = int64(f.HP)
			bestDen = int64(f.MaxHP)
		}
	}
	return best
}

// b02WinnieS1Recipients S1 防御上升只挂生命比例最低的存活友方（原文逐字）。
// 通用口径会把 BoxType==1 的自增益挂施法者本人，此处纠正收件人；概率/持续仍走通用。
// HOOK（总控接入）：applyActiveSkillBuffsLocked 增益分支收件人判定处。
func b02WinnieS1Recipients(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if sk == nil || sk.OverviewID != b02WinnieS1 || sp.IsDebuff {
		return nil, false
	}
	lowest := b02WinnieS1LowestAlly(e, actor)
	if lowest == nil {
		return nil, false
	}
	return []*CombatFighter{lowest}, true
}

// ---------- H5 希尔维娅 S3 挑衅单体 ----------

const b02SilviaS3 int32 = 15001203

// b02TauntInfluence 挑衅 bsInfluence（BuffstateData 全表：5107 族 86 行）。
const b02TauntInfluence int32 = 5107

// b02SilviaS3TauntSingle S3 挑衅只挂主目标（攻击下降仍为全体；专武 15001211 t62 同口径）。
// HOOK（总控接入）：applyActiveSkillBuffsLocked 减益分支收件人判定处。
func b02SilviaS3TauntSingle(e *CombatEngine, sk *CombatSkill, sp ActiveBuffSpec) bool {
	if e == nil || sk == nil || sk.OverviewID != b02SilviaS3 || !sp.IsDebuff {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	st, ok := mgr.GetBuffState(sp.StateID)
	if !ok || st == nil {
		return false
	}
	return st.Influence == b02TauntInfluence
}

// b02ShuraRank2AllyAmpPct RANK2（15000906）：己方攻击者每 20 点能量自身伤害 +5%，封顶 25%；
// 攻击者能量大于 0 且目标能量为 0 时额外 +15%（与封顶独立相加，百分点口径）。
// HOOK（总控接入）：己方攻击伤害乘区（laterAmp 同位，叠加口径由总控裁决）。
func b02ShuraRank2AllyAmpPct(attackerEnergy int32, targetZeroEnergy bool) int32 {
	if attackerEnergy <= 0 {
		return 0
	}
	amp := (attackerEnergy / 20) * 5
	if amp > 25 {
		amp = 25
	}
	if targetZeroEnergy {
		amp += 15
	}
	return amp
}

// ---------- B02 lane02 真实入口接线（t14）：本节函数由真实生产入口直接调用 ----------
// 防双落子总则：S2 增益仍走通用 applyActiveSkillBuffsLocked（本文件只加能量）；
// S3/RANK2/DR/免反击/消耗/被动触发各守精确 ov/ID/形态门，他技能零影响。

// b02ShuraStampSkill 战斗开始幂等键（t216BattleStartStampOnce  scope b：整场一次）。
const b02ShuraStampSkill int32 = 15000902

// b02ShuraStampSalt 战斗开始幂等键盐（与 t216 B1-B4/t275/t311 的同技能键独立，tb275StackStampSalt 同口径）。
const b02ShuraStampSalt int32 = 910000000

// b02ShuraBattleStartBusLocked 关卡开始：存活修罗持有者能量置 20（整场一次，换波不重置）。
func (e *CombatEngine) b02ShuraBattleStartBusLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead || f.ID != 10000009 || !b02ShuraIsS2Holder(f) {
				continue
			}
			if e.t216BattleStartStampOnce(f, b02ShuraStampSkill+b02ShuraStampSalt, 98) {
				b02ShuraBattleStartLocked(f)
			}
		}
	}
}

// b02ShuraTurnStartLocked 个体回合开始：行动者 +10（修罗存活时；helper 内 fail-closed）。
func (e *CombatEngine) b02ShuraTurnStartLocked(turnF *CombatFighter) {
	b02ShuraAllyTurnStartLocked(e, turnF)
}

// b02ShuraS2CastEnergyLocked S2 施放单点：全体己方 +gain（增益落子仍走通用链，此处只加能量）。
func (e *CombatEngine) b02ShuraS2CastEnergyLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	if actor.ID != 10000009 || !b02ShuraIsS2(sk.OverviewID) {
		return
	}
	gain, ok := b02ShuraCastGain(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	for _, f := range b02LivingAllies(e, actor) {
		b02ShuraAddCP(f, gain)
	}
}

// b02ShuraHolderHasRank2 该阵营是否有存活修罗持有 RANK2（S2 槽为 15000906）。
func b02ShuraHolderHasRank2(e *CombatEngine, side UnitSide) bool {
	if e == nil {
		return false
	}
	for _, pool := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range pool {
			if f == nil || f.IsDead || f.Side != side || f.ID != 10000009 {
				continue
			}
			if b02FighterHasOV(f, b02ShuraS2Rank2) {
				return true
			}
		}
	}
	return false
}

// b02ShuraTargetMultiplierLocked S3/RANK2 逐目标伤害乘子（纯量；1.0 = 不生效）。
// S3：基础 ×（1+自身能量×0.2%）× 助战能量阶梯 × 零能量目标 1.15；RANK2：攻击者能量阶梯（+零能量目标 1.15）。
// 两者独立子句，连乘（推断：原文分句并列，引擎既有独立乘区口径；见 REPORT）。
func (e *CombatEngine) b02ShuraTargetMultiplierLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter, isAttack bool) float64 {
	if e == nil || actor == nil || sk == nil || target == nil || !isAttack {
		return 1.0
	}
	mult := 1.0
	if sk.OverviewID == b02ShuraS3 && actor.ID == 10000009 {
		if base, ok := b02ShuraS3Base(sk.SkillLevel); ok && base > 0 {
			assists := make([]int32, 0, 4)
			for _, f := range b02LivingAllies(e, actor) {
				if f == actor {
					continue
				}
				assists = append(assists, f.CP)
			}
			mult *= b02ShuraS3Multiplier(base, actor.CP, assists, target.CP <= 0) / base
		}
	}
	if !e.passivesDisabled && b02ShuraHolderHasRank2(e, actor.Side) {
		if holder := b02ShuraHolder(e, actor.Side); holder != nil && !e.fighterHasPassiveLockLocked(holder) {
			if amp := b02ShuraRank2AllyAmpPct(actor.CP, target.CP <= 0); amp > 0 {
				mult *= 1.0 + float64(amp)/100.0
			}
		}
	}
	return mult
}

// b02ShuraDRPctForT299Locked 返回 SP 修罗能量减伤百分比（10/15/20%）供 t299 取最大池统一合并。
// 持有 15000907/15000909 时走 t299 自身的 16/24/32% 档位，此处返回 0 避免重复。
func (e *CombatEngine) b02ShuraDRPctForT299Locked(target *CombatFighter) int32 {
	if e == nil || e.passivesDisabled || target == nil || target.IsDead || target.ID != 10000009 {
		return 0
	}
	if e.fighterHasPassiveLockLocked(target) {
		return 0
	}
	if b02FighterHasOV(target, 15000907) || b02FighterHasOV(target, 15000909) {
		return 0
	}
	return b02ShuraDRPct(target.CP)
}

// b02ShuraReduceIncomingLocked 受击减伤（兼容旧单测直接调用；实战已统一由 t299ReductionPctLocked 取最大结算）。
func b02ShuraReduceIncomingLocked(dmg int32, target *CombatFighter) int32 {
	if dmg <= 0 || target == nil || target.IsDead || target.ID != 10000009 {
		return dmg
	}
	if b02FighterHasOV(target, 15000907) || b02FighterHasOV(target, 15000909) {
		return dmg
	}
	if dr := b02ShuraDRPct(target.CP); dr > 0 {
		dmg = int32(int64(dmg) * int64(100-dr) / 100)
		if dmg < 0 {
			dmg = 0
		}
	}
	return dmg
}

// b02BruluPassiveLevel 布鲁被动等级（S2 槽有 15001102；无则 fail-closed）。
func b02BruluPassiveLevel(f *CombatFighter) (int32, bool) {
	if f == nil || f.ID != 10000011 {
		return 0, false
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID == b02BruluS2 && sk.SkillLevel >= 1 && sk.SkillLevel <= 6 {
			return sk.SkillLevel, true
		}
	}
	return 0, false
}

// b02BruluAssistRateBonus 援助率加成（被动等级梯；无被动返回 0）。
func b02BruluAssistRateBonus(ally *CombatFighter) int32 {
	lv, ok := b02BruluPassiveLevel(ally)
	if !ok {
		return 0
	}
	if bonus, ok := b02BruluAssistBonus(lv); ok {
		return bonus
	}
	return 0
}

// b02BruluAssistS1DebuffLocked 援助中布鲁 S1 防御下降（概率+25pp，封顶 100 为推断；抵抗门与通用一致）。
func (e *CombatEngine) b02BruluAssistS1DebuffLocked(helper, target *CombatFighter) {
	if e == nil || helper == nil || target == nil || helper.IsDead || target.IsDead {
		return
	}
	if helper.ID != 10000011 {
		return
	}
	s1 := helper.Skills[1]
	if s1 == nil || s1.OverviewID != 15001101 || s1.SkillLevel <= 0 {
		return
	}
	var deb *ActiveBuffSpec
	for _, sp := range ActiveBuffSpecsForSkill(s1.OverviewID, s1.SkillLevel) {
		if sp.IsDebuff {
			c := sp
			deb = &c
			break
		}
	}
	if deb == nil {
		return
	}
	prob := deb.Probability + b02BruluS1BoostPP()
	if prob > 100 {
		prob = 100
	}
	if prob < 100 && !e.rollActiveBuffProbabilityLocked(target, prob, "b02:brulu:assist:prob", uint16(target.Position)) {
		return
	}
	e.applyStateWithResistGateLocked(helper, target, deb.StateID, prob, deb.Duration, stateApplyOptions{
		ItemShowID:       deb.ItemShowID,
		Cause:            "b02:brulu:assist:resist",
		Ordinal:          uint16(target.Position),
		Label:            "b02:brulu:assist",
		LegacyHostile:    true,
		QueueResistFloat: true,
	})
}

// b02OnianBigSpdItem 大幅速度上升 itemshow（Desc2 派生）。
const b02OnianBigSpdItem int32 = 50999109

// b02OnianSpdItem 速度上升 itemshow（Desc2 派生）。
const b02OnianSpdItem int32 = 50999009

// b02OnianHasSpdUp 自身是否存在速度上升状态（itemshow 族判定，跨变体；0 持续不计）。
func b02OnianHasSpdUp(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil {
			continue
		}
		if st.ItemShow == b02OnianSpdItem {
			return true
		}
	}
	return false
}

// b02OnianBigSpdDur 大幅持续回合（通用解析器广播值；前句明示 1 回合一致）。
func b02OnianBigSpdDur(passiveOv, level int32) int32 {
	for _, sp := range ActiveBuffSpecsForSkill(passiveOv, level) {
		if sp.ItemShowID == b02OnianBigSpdItem && sp.Duration > 0 {
			return sp.Duration
		}
	}
	return 1
}

// b02OnianMountLocked 挂载速度族状态（前句/后句共用落子；失败静默）。
func (e *CombatEngine) b02OnianMountLocked(actor *CombatFighter, itemShow, dur int32, label string) {
	if e == nil || actor == nil || actor.IsDead || dur <= 0 {
		return
	}
	state, _, _ := representativeStateForItemShow(itemShow)
	if state == 0 {
		return
	}
	spec := BuffSpecFromConfig(state, dur)
	if spec == nil {
		return
	}
	spec.Label = label
	spec.SourceSide = actor.Side
	spec.SourcePos = actor.Position
	e.applyBuffLocked(actor.Side, actor.Position, spec)
}

// b02OnianPostAttackLocked 攻击结算后触发（每次攻击；前句常掷、后句以后句概率掷）。
// 原文两句并列：前句每次攻击掷概率挂速度上升；自身已存在速度上升时以后句概率挂大幅。
// 后句判定取本次攻击结算后（含本句新授，见 REPORT 时点说明）；层叠语义未知，共存挂载并保留 partial。
func (e *CombatEngine) b02OnianPostAttackLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive {
		return
	}
	if actor.ID != 10000017 {
		return
	}
	var pov int32
	var plevel int32
	for _, slot := range skillFWLiveFighterSlots(actor) {
		s := actor.Skills[slot]
		if s == nil {
			continue
		}
		if (s.OverviewID == 15001702 || s.OverviewID == 15001704) && s.SkillLevel >= 1 {
			pov = s.OverviewID
			plevel = s.SkillLevel
			break
		}
	}
	if pov == 0 || plevel <= 0 {
		return
	}
	prob, ok := b02OnianS2Prob(plevel)
	if !ok {
		return
	}
	if e.rollActiveBuffProbabilityLocked(actor, prob, "b02:onion:front", 0) {
		e.b02OnianMountLocked(actor, b02OnianSpdItem, b02OnianS2Dur(), "b02:onion:front")
	}
	if pov == 15001704 && b02OnianHasSpdUp(actor) && e.rollActiveBuffProbabilityLocked(actor, prob, "b02:onion:after", 1) {
		e.b02OnianMountLocked(actor, b02OnianBigSpdItem, b02OnianBigSpdDur(pov, plevel), "b02:onion:after")
	}
}
