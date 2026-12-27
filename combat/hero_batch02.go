package combat

// hero_batch02：group-02 五位战姬的真实缺口实现（RANK/觉醒/专武分支按原表归属接入，BaseCP 见各节）。
//
// 归属（skillInfo + RANK/觉醒/专武分支；独立 exSkill 键是远征技能名，不进战斗口径）：
//   10000013 密刺幻影：15001301/15001302/15001303；1013 专武与觉醒 304/311-314 由既有 soul 族按 ID 直接消费
//   10000004 妮欧：15000401/15000402/15000403；RANK S2 405-410 与 S3 觉醒 404 的增量规则见本文件 H2-16；回归强化 418/420 沿用既有 t226/t240
//   10000097 尤伊：15009701/15009702/15009703；专武 1097 的 711/712/713/714 与既有 S2 事件兼容；S3 觉醒 704 仅反属性门需扩展
//   10000104 佳佳：15010401/15010402/15010403；S3 觉醒 15010404 走通用驱散/减益通道（无新增业务，见新用例直接验证）
//   10000071 夏洛特：15007101/15007102/15007103；S2 觉醒 15007104 的增益延长见本文件 H2-18
//
// 纪律：业务新增主体放本文件；确缺的共享接线只按文件尾 HOOK_B02 的最小行接入。
// 数值全部取自 I18n 原文逐级解析（t12Match/t12MatchInt），未知 fail-closed。

import (
	"regexp"
	"strconv"

	"server/config"
	"server/skilltext"
)

var (
	reH2PhantomMain = regexp.MustCompile(`对主目标造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
	reH2PhantomOut  = regexp.MustCompile(`对主目标外[^。]*?造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
)

// ---------- H2-1 密刺幻影 S1 主/附分流 ----------
//
// 原文 L1-L6：主目标 M%，主目标外 O%，每点速度 +S%。
// M/O：106/63.6 → 111.3/66.8 → 116.6/70.0 → 121.9/73.1 → 132.5/79.5 → 143.1/85.9。
// 速度项走既有 t184（AGF_SPEED_BONUS 门控），与本分流正交。
// h2PhantomS1Split parses L1-L6 main/out rates. ok=false: keep current.
func h2PhantomS1Split(ovID, level int32) (float64, float64, bool) {
	if ovID != 15001301 || level <= 0 {
		return 0, 0, false
	}
	mm, okM := t12Match(ovID, level, reH2PhantomMain)
	om, okO := t12Match(ovID, level, reH2PhantomOut)
	if !okM || !okO || len(mm) < 2 || len(om) < 2 {
		return 0, 0, false
	}
	mv, err1 := strconv.ParseFloat(mm[1], 64)
	ov, err2 := strconv.ParseFloat(om[1], 64)
	if err1 != nil || err2 != nil || mv <= 0 || ov <= 0 || mv > 1000 || ov > 1000 {
		return 0, 0, false
	}
	return mv / 100.0, ov / 100.0, true
}

// h2ApplyPhantomS1SplitLocked drops main/out rates onto this cast instance.
func h2ApplyPhantomS1SplitLocked(holder *CombatFighter, sk *CombatSkill) {
	if holder == nil || sk == nil || sk.OverviewID != 15001301 {
		return
	}
	main, out, ok := h2PhantomS1Split(sk.OverviewID, sk.SkillLevel)
	if !ok || main <= 0 || out <= 0 {
		t97LogOnce("h2-phantom-s1-norate:"+itoa32(sk.OverviewID), "[Combat] split parse miss")
		return
	}
	sk.RateSplit = true
	sk.RateMain = main
	sk.RateOut = out
}

// h2MatchIntExact parses a positive integer from the exact-level text without
// the shared parseT12Int >99 clamp (that clamp serves percent semantics;
// energy thresholds reach 100, e.g. 15000403/15009702). Range stays sane.
func h2MatchIntExact(ovID, level int32, re *regexp.Regexp) (int32, bool) {
	m, ok := t12Match(ovID, level, re)
	if !ok || len(m) < 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil || v <= 0 || v > 1000 {
		return 0, false
	}
	return int32(v), true
}

// ---------- H2-3 妮欧 S3 能量强化 ----------
//
// 原文（15000403 L1/L6）：基础 127.2%/213.6%；能量达到 100 时释放并消耗 100，
// 强化为 E%：164.3 → 172.5 → 180.7 → 180.7 → 197.2 → 213.6。
var (
	reH2NioEmpThreshold = regexp.MustCompile(`能量达到\s*([0-9]+)\s*时`)
	reH2NioEmpRate      = regexp.MustCompile(`强化为对全体敌方目标造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
)

// h2NioS3EmpowerRate parses threshold and empowered rate.
func h2NioS3EmpowerRate(ovID, level int32) (int32, float64, bool) {
	if (ovID != 15000403 && ovID != 15000404) || level <= 0 {
		return 0, 0, false
	}
	th, okT := h2MatchIntExact(ovID, level, reH2NioEmpThreshold)
	rm, okR := t12Match(ovID, level, reH2NioEmpRate)
	if !okT || !okR || len(rm) < 2 {
		return 0, 0, false
	}
	rv, err := strconv.ParseFloat(rm[1], 64)
	if err != nil || th <= 0 || rv <= 0 || rv > 1000 {
		return 0, 0, false
	}
	return th, rv / 100.0, true
}

// h2NioS3EmpowerLocked consumes threshold energy and returns empowered rate.
func (e *CombatEngine) h2NioS3EmpowerLocked(actor *CombatFighter, sk *CombatSkill) (float64, bool) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || (sk.OverviewID != 15000403 && sk.OverviewID != 15000404) {
		return 0, false
	}
	th, rate, ok := h2NioS3EmpowerRate(sk.OverviewID, sk.SkillLevel)
	if !ok || th <= 0 || rate <= 0 {
		return 0, false
	}
	if actor.CP < th {
		return 0, false
	}
	actor.CP -= th
	if actor.CP < 0 {
		actor.CP = 0
	}
	return rate, true
}

// ---------- H2-16 妮欧 RANK S2 增量规则 ----------
//
// RANK 写法是同一技能位的逐级替换（405=RANK1 … 410=RANK6），不是并存技能。
// 致命回归是这些变体的共同被动子句；每增益 +20% 只出现在 406-410；攻击后能量满 100
// 重置星沉月落只出现在 409/410。418/420 是回归强化载体，沿用既有 t226/t240。
var h2NioGainAmpFamily = []int32{15000406, 15000407, 15000408, 15000409, 15000410}

var (
	reH2NioGainAmp   = regexp.MustCompile(`自身每有\s*1\s*个增益状态[，,]?\s*伤害提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reH2NioEdenReset = regexp.MustCompile(`自身攻击后[，,]?\s*若能量达到\s*([0-9]+)`)
)

var h2NioEdenResetFamily = []int32{15000409, 15000410}

// h2NioGainAmpLocked returns this cast's self-gain-count multiplier.
func h2NioGainAmpLocked(actor *CombatFighter, sk *CombatSkill) (float64, bool) {
	if actor == nil || actor.IsDead || sk == nil {
		return 1, false
	}
	family := false
	for _, ov := range h2NioGainAmpFamily {
		if sk.OverviewID == ov {
			family = true
			break
		}
	}
	if !family || sk.SkillLevel <= 0 {
		return 1, false
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reH2NioGainAmp)
	if !ok || len(m) < 2 {
		return 1, false
	}
	per := parseT12Float(m[1])
	// 原文没有上限条款；此处只做数值卫生上限，不把上限写进业务语义。
	if per <= 0 || per > 1000 {
		return 1, false
	}
	n := t299BuffCount(actor)
	if n <= 0 {
		return 1, true
	}
	return 1.0 + float64(n)*per/100.0, true
}

// h2NioEdenResetLocked resets Eden (15000403/15000404) cooldown when the holder of
// 15000409/15000410 finishes a normal active attack cast with CP >= threshold.
func (e *CombatEngine) h2NioEdenResetLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || res == nil || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) {
		return
	}
	if sk.IsPassive || sk.BoxType != 1 || sk.Heals {
		return
	}
	var passive *CombatSkill
	for _, ov := range h2NioEdenResetFamily {
		if held := t12SkillByOverview(actor, ov); held != nil && held.SkillLevel > 0 {
			passive = held
			break
		}
	}
	if passive == nil {
		return
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if ov, ok := mgr.GetSkillOverview(passive.OverviewID); ok && ov != nil && !ov.TextLevelLegal(passive.SkillLevel) {
			t97LogOnce("h2-nio-eden-illegal-lv:"+itoa32(passive.OverviewID)+":"+itoa32(passive.SkillLevel),
				"[Combat] h2NioEdenResetLocked illegal skill level")
			return
		}
	}
	th, ok := h2MatchIntExact(passive.OverviewID, passive.SkillLevel, reH2NioEdenReset)
	if !ok || th <= 0 {
		return
	}
	if actor.CP < th {
		return
	}
	resetAny := false
	for _, eid := range []int32{15000403, 15000404} {
		eden := t12SkillByOverview(actor, eid)
		if eden == nil || eden.CurrentCD <= 0 {
			continue
		}
		eden.CurrentCD = 0
		resetAny = true
		if len(res.CooldownUpdates) > 0 {
			kept := res.CooldownUpdates[:0]
			for _, cd := range res.CooldownUpdates {
				if cd != nil && cd.GetSide() == string(actor.Side) && cd.GetPos() == actor.Position && cd.GetSkillovid() == eden.OverviewID {
					continue
				}
				kept = append(kept, cd)
			}
			res.CooldownUpdates = kept
		}
		e.t47PushCDUpdateLocked(actor, eden, res)
	}
	if resetAny {
		actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	}
}

// ---------- H2-6 尤伊 S1 自推 + 隐匿强化 ----------
//
// 原文（15009701 L1/L6）：自推 N%（5/5/5/10/10/10），暴击翻倍；
// 隐匿时强化：贯穿目标 30% 防御 + 无视伤害分担。
var (
	reH2YuiPush   = regexp.MustCompile(`推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reH2YuiPushDb = regexp.MustCompile(`暴击时[^。]*翻倍`)
)

// h2YuiS1PushPct self push fraction; crit doubles when text says so.
func h2YuiS1PushPct(ovID, level int32, crit bool) (float32, bool) {
	if ovID != 15009701 || level <= 0 {
		return 0, false
	}
	m, ok := t12Match(ovID, level, reH2YuiPush)
	if !ok || len(m) < 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 || v > 100 {
		return 0, false
	}
	if crit {
		if _, dbl := t12Match(ovID, level, reH2YuiPushDb); dbl {
			v *= 2
		}
	}
	return float32(v) / 100.0, true
}

// h2HasStealth reports live stealth (influence 5005, Duration>0).
func h2HasStealth(e *CombatEngine, f *CombatFighter) bool {
	if e == nil || f == nil || f.IsDead || len(f.Buffs) == 0 {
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
		if !ok || !isStealthBuffStateConfig(st) {
			continue
		}
		return true
	}
	return false
}

// h2YuiS1PierceGated suppresses the generic pierce when not stealthed.
func h2YuiS1PierceGated(e *CombatEngine, sk *CombatSkill, actor *CombatFighter) bool {
	if sk == nil || sk.OverviewID != 15009701 {
		return false
	}
	return !h2HasStealth(e, actor)
}

// h2YuiS1IgnoreShare ignores damage sharing while stealthed.
func h2YuiS1IgnoreShare(e *CombatEngine, sk *CombatSkill, actor *CombatFighter) bool {
	if sk == nil || sk.OverviewID != 15009701 {
		return false
	}
	return h2HasStealth(e, actor)
}

// ---------- H2-7 尤伊 S2 事件系统 ----------
//
// 原文（15009702 L1/L6）：开战 +40/43/47/51/55/60（仅一次）；敌方非攻击 +40；
// 任意人非攻击且能量为 100 → 消耗全部 → 追加回合 + 清除全部减益（先获得后判定）。
// 专武：711+ 开战隐匿 1 回合；712+ 追加回合附攻击力上升 1 回合；
// 713+ 敌方阵亡 +40（每回合一次）；714+ 敌方非攻击时全技能 CD-1（每回合一次）。
var h2YuiS2Family = []int32{15009702, 15009711, 15009712, 15009713, 15009714}

func h2YuiS2SkillOf(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, ov := range h2YuiS2Family {
		if sk := t12SkillByOverview(f, ov); sk != nil {
			return sk
		}
	}
	return nil
}

func h2YuiS2EWStealth(ovID int32) bool {
	switch ovID {
	case 15009711, 15009712, 15009713, 15009714:
		return true
	}
	return false
}

func h2YuiS2HasAtkUp(ovID int32) bool {
	switch ovID {
	case 15009712, 15009713, 15009714:
		return true
	}
	return false
}

func h2YuiS2HasDeathEnergy(ovID int32) bool {
	return ovID == 15009713 || ovID == 15009714
}

func h2YuiS2HasCDReduce(ovID int32) bool {
	return ovID == 15009714
}

var (
	reH2YuiBattleEnergy = regexp.MustCompile(`战斗开始时，获得\s*([0-9]+)\s*能量值`)
	reH2YuiEnemyEnergy  = regexp.MustCompile(`任意敌人使用非攻击技能时，自身获得\s*([0-9]+)\s*能量值`)
	reH2YuiFullEnergy   = regexp.MustCompile(`若自身能量为\s*([0-9]+)`)
	reH2YuiDeathEnergy  = regexp.MustCompile(`敌方战姬阵亡时，获得\s*([0-9]+)\s*能量值`)
	reH2YuiStealthDur   = regexp.MustCompile(`赋予自身〈隐匿〉状态，持续\s*([0-9]+)\s*回合`)
)

const (
	h2StampYuiDeathEnergy int32 = 721101
	h2StampYuiCDReduce    int32 = 721102
)

// h2StealthSpecFor finds a stealth carrier spec (S3 first, influence 5005).
func h2StealthSpecFor(f *CombatFighter) (ActiveBuffSpec, bool) {
	if f == nil {
		return ActiveBuffSpec{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return ActiveBuffSpec{}, false
	}
	pick := func(ov, lv int32) (ActiveBuffSpec, bool) {
		for _, sp := range ActiveBuffSpecsForSkill(ov, lv) {
			st, ok := mgr.GetBuffState(sp.StateID)
			if !ok || !isStealthBuffStateConfig(st) {
				continue
			}
			return sp, true
		}
		return ActiveBuffSpec{}, false
	}
	if sk := t12SkillByOverview(f, 15009703); sk != nil {
		if sp, ok := pick(sk.OverviewID, sk.SkillLevel); ok {
			return sp, true
		}
	}
	for _, sk := range f.Skills {
		if sk == nil {
			continue
		}
		if sp, ok := pick(sk.OverviewID, sk.SkillLevel); ok {
			return sp, true
		}
	}
	return ActiveBuffSpec{}, false
}

// h2GrantSelfStealthLocked grants stealth for dur rounds. Caller holds e.mu.
func (e *CombatEngine) h2GrantSelfStealthLocked(f *CombatFighter, dur int32) {
	if e == nil || f == nil || f.IsDead || dur <= 0 || dur > 10 {
		return
	}
	sp, ok := h2StealthSpecFor(f)
	if !ok {
		t97LogOnce("h2-yui-stealth-nospec:"+itoa32(f.ID), "[Combat] stealth carrier miss")
		return
	}
	bs := BuffSpecFromConfig(sp.StateID, dur)
	if bs == nil {
		return
	}
	bs.Label = "h2:yui-s2:stealth"
	bs.SourceSide, bs.SourcePos = f.Side, f.Position
	e.applyBuffLocked(f.Side, f.Position, bs)
}

// h2YuiS2BattleStartLocked battle-start event (once per battle per holder).
func (e *CombatEngine) h2YuiS2BattleStartLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	hs := h2YuiS2SkillOf(f)
	if hs == nil {
		return
	}
	n, ok := t12MatchInt(hs.OverviewID, hs.SkillLevel, reH2YuiBattleEnergy)
	if !ok || n <= 0 {
		return
	}
	if !e.t216BattleStartStampOnce(f, hs.OverviewID, 'h') {
		return
	}
	e.t47AddEnergyLocked(f, n)
	if !h2YuiS2EWStealth(hs.OverviewID) {
		return
	}
	dur, ok := t12MatchInt(hs.OverviewID, hs.SkillLevel, reH2YuiStealthDur)
	if !ok || dur <= 0 {
		return
	}
	e.h2GrantSelfStealthLocked(f, dur)
}

// h2IsNonAttackCast: non-passive with BoxType!=1 (t273/t280 rule).
func h2IsNonAttackCast(sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive {
		return false
	}
	return sk.BoxType != 1
}

// h2YuiS2OnAnyCastLocked S2 event on any non-attack cast. Caller holds e.mu.
// 原文（15009702/11..14）：「任意敌人使用非攻击技能时，自身获得 40 能量值。任意人释放非攻击技能时，
// 若自身能量为 100，则消耗全部能量，使自身获得〈追加回合〉，并为自身清除全部减益状态。」
// 必须限定仅非攻击技能触发，杜绝 S1/S3 攻击技误触发满能清零与追加回合。
func (e *CombatEngine) h2YuiS2OnAnyCastLocked(caster *CombatFighter, sk *CombatSkill) {
	if e == nil || caster == nil || sk == nil || !h2IsNonAttackCast(sk) {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			h := team[pos]
			if h == nil || h.IsDead {
				continue
			}
			hs := h2YuiS2SkillOf(h)
			if hs == nil {
				continue
			}
			if caster.Side != h.Side {
				if n, ok := t12MatchInt(hs.OverviewID, hs.SkillLevel, reH2YuiEnemyEnergy); ok && n > 0 {
					e.t47AddEnergyLocked(h, n)
				}
				if h2YuiS2HasCDReduce(hs.OverviewID) && t114StampOK(h, h2StampYuiCDReduce, 1, e.Round) {
					t12ReduceAllCooldownsLocked(h, 1)
					for _, changed := range h.Skills {
						if changed != nil && !changed.IsPassive {
							if entry := buildCdlistEntry(h, changed, e.Players, e.Enemies); entry != nil {
								e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
							}
						}
					}
					t114StampSet(h, h2StampYuiCDReduce, e.Round)
				}
			}
			full, ok := h2MatchIntExact(hs.OverviewID, hs.SkillLevel, reH2YuiFullEnergy)
			if !ok || full <= 0 || h.CP < full {
				continue
			}
			h.CP = 0
			e.t39QueueExtraTurnLocked(h)
			e.ExecuteDispelLocked(h, 2, 0)
			if h2YuiS2HasAtkUp(hs.OverviewID) {
				for _, sp := range t47NamedSpecs(hs.OverviewID, hs.SkillLevel, "攻击力上升") {
					dur := t47DurationFor(hs.OverviewID, hs.SkillLevel, sp.Duration)
					bs := BuffSpecFromConfig(sp.StateID, dur)
					if bs == nil {
						continue
					}
					bs.Label = "h2:yui-s2:atkup"
					bs.SourceSide, bs.SourcePos = h.Side, h.Position
					e.applyBuffLocked(h.Side, h.Position, bs)
				}
			}
		}
	}
}

// h2YuiS2OnDeathLocked enemy-down event (713/714, +energy, once per round).
func (e *CombatEngine) h2YuiS2OnDeathLocked(dying *CombatFighter) {
	if e == nil || dying == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			h := team[pos]
			if h == nil || h.IsDead {
				continue
			}
			hs := h2YuiS2SkillOf(h)
			if hs == nil || !h2YuiS2HasDeathEnergy(hs.OverviewID) {
				continue
			}
			if dying.Side == h.Side {
				continue
			}
			if !t114StampOK(h, h2StampYuiDeathEnergy, 1, e.Round) {
				continue
			}
			if n, ok := t12MatchInt(hs.OverviewID, hs.SkillLevel, reH2YuiDeathEnergy); ok && n > 0 {
				e.t47AddEnergyLocked(h, n)
				t114StampSet(h, h2StampYuiDeathEnergy, e.Round)
			}
		}
	}
}

// ---------- H2-8 尤伊 S3 反属性 ----------
//
// 原文（15009703/15009704 首句逐字相同）：本次攻击以克制目标的属性判定。1→2→3→1（ElementBeats）。
var h2CounterElement = map[int32]int32{1: 3, 2: 1, 3: 2}

// h2YuiS3CounterElement returns the attack element countering the target.
func h2YuiS3CounterElement(sk *CombatSkill, target *CombatFighter) (int32, bool) {
	if sk == nil || (sk.OverviewID != 15009703 && sk.OverviewID != 15009704) || target == nil || target.IsDead {
		return 0, false
	}
	el, ok := h2CounterElement[target.Element]
	if !ok {
		return 0, false
	}
	return el, true
}

// ---------- H2-9 佳佳 S1 条件标记 ----------
//
// 原文（15010401 L1/L8）：35/50% 造成标记 1 回合；目标生命低于 50% 时提升至 60/75%。
// 全级：35/35/40/40/45/45/50/50 → 60/60/65/65/70/70/75/75。
var (
	reH2JiajiaMarkBase = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的概率造成〈标记〉`)
	reH2JiajiaMarkUp   = regexp.MustCompile(`提升至\s*([0-9]+)\s*%`)
	reH2JiajiaMarkHP   = regexp.MustCompile(`低于最大生命值的\s*([0-9]+)\s*%`)
)

// h2JiajiaS1MarkProb returns this level mark probability by main-target HP ratio.
func h2JiajiaS1MarkProb(ovID, level int32, hpRatio float64) (int32, bool) {
	if ovID != 15010401 || level <= 0 {
		return 0, false
	}
	base, okB := t12MatchInt(ovID, level, reH2JiajiaMarkBase)
	up, okU := t12MatchInt(ovID, level, reH2JiajiaMarkUp)
	th, okT := t12MatchInt(ovID, level, reH2JiajiaMarkHP)
	if !okB || !okU || !okT {
		return 0, false
	}
	if hpRatio*100 < float64(th) {
		return up, true
	}
	return base, true
}

// h2JiajiaS1MarkProbOverride overrides prob by first-living-target HP.
func h2JiajiaS1MarkProbOverride(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) (int32, bool) {
	if actor == nil || sk == nil || sk.OverviewID != 15010401 {
		return 0, false
	}
	var main *CombatFighter
	for _, t := range targets {
		if t != nil && !t.IsDead {
			main = t
			break
		}
	}
	if main == nil || main.MaxHP <= 0 {
		return 0, false
	}
	return h2JiajiaS1MarkProb(sk.OverviewID, sk.SkillLevel, float64(main.HP)/float64(main.MaxHP))
}

// ---------- H2-10 佳佳 S2 隐匿驱散 ----------
//
// 原文（15010402）：解除全体敌方目标的隐匿状态。通用驱散无隐匿定向消费点
// （t248 无隐匿处理），此处按影响 5005 定向移除存续态；己方增益路径不动。
// h2JiajiaS2Recipients expands 15010402 party-buff recipients to all living
// allies. 原文 (I18n 15010402 L1/L2)：「为全体我方目标赋予〈速度上升〉和
// 〈状态命中上升〉状态，持续 2 回合」。BoxType==1（敌方池，主效果是解除敌方隐匿）
// 时通用规则只挂施法者；此处按原文展开（debuff 分支不受影响，仍走敌方目标）。
func h2JiajiaS2Recipients(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != 15010402 || sp.IsDebuff {
		return nil, false
	}
	list := t16AllLivingAllies(e, actor)
	if len(list) == 0 {
		return nil, false
	}
	return list, true
}

func (e *CombatEngine) h2JiajiaS2StripLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.OverviewID != 15010402 {
		return
	}
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	for _, pos := range combatPositions() {
		t := foes[pos]
		if t == nil || t.IsDead || len(t.Buffs) == 0 {
			continue
		}
		e.removeFighterBuffsLocked(t, "h2_jiajia_strip_stealth", func(b *CombatBuff) bool {
			if b.Duration <= 0 {
				return false
			}
			st, ok := mgr.GetBuffState(b.StateID)
			return ok && isStealthBuffStateConfig(st)
		})
	}
}

// ---------- H2-12 佳佳 S3 觉醒驱散 ----------
//
// 原文（15010404）：有 60% 的概率解除目标 1 个增益状态。通用 t52/t67 只认
// 「强化/弱化」短语，「解除…增益」单句会被漏掉，此处按原文定向执行；减益分支走通用。
var reH2JiajiaS204Dispel = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的概率解除目标\s*([0-9]+|一|两|二|三|四|五)\s*个增益状态`)

// h2JiajiaS204DispelLocked removes enemy gains before the generic debuff branch.
func (e *CombatEngine) h2JiajiaS204DispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.OverviewID != 15010404 || sk.SkillLevel <= 0 {
		return
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reH2JiajiaS204Dispel)
	if !ok || len(m) < 3 {
		return
	}
	prob, err := strconv.Atoi(m[1])
	if err != nil || prob <= 0 {
		return
	}
	n := t199CountValue(m[2])
	if n <= 0 {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if !e.rollT52PercentLocked(t, int32(prob), "h2:jiajia:s204:dispel", uint16(t.Position)) {
			continue
		}
		e.ExecuteDispelLocked(t, 1, n)
	}
}

// ---------- H2-13 夏洛特 S2 受损推条 + 净化计数 ----------
//
// 原文（15007102 L1/L4）：目标每损失 1% 生命推进行动条 0.5%；清除目标 2 个减益。
// （配表屏蔽版写全部/2 回合/75% 上限，以 I18n 为准：2 个/3 回合/无上限。）
var reH2C102Push = regexp.MustCompile(`目标每损失\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*生命值，为其推进行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// h2CharlotteS2PushPct parses per-loss-x% HP pushes y% proceeding.
func h2CharlotteS2PushPct(ovID, level int32) (float64, float64, bool) {
	if (ovID != 15007102 && ovID != 15007104) || level <= 0 {
		return 0, 0, false
	}
	m, ok := t12Match(ovID, level, reH2C102Push)
	if !ok || len(m) < 3 {
		return 0, 0, false
	}
	pl, err1 := strconv.ParseFloat(m[1], 64)
	pu, err2 := strconv.ParseFloat(m[2], 64)
	if err1 != nil || err2 != nil || pl <= 0 || pu <= 0 {
		return 0, 0, false
	}
	return pl, pu, true
}

// h2CharlotteS2AfterCastLocked pushes the blessed target by lost HP.
func (e *CombatEngine) h2CharlotteS2AfterCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || sk == nil || (sk.OverviewID != 15007102 && sk.OverviewID != 15007104) {
		return
	}
	perLoss, push, ok := h2CharlotteS2PushPct(sk.OverviewID, sk.SkillLevel)
	if !ok || perLoss <= 0 || push <= 0 {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead || t.MaxHP <= 0 || t.HP >= t.MaxHP {
			continue
		}
		lostPct := float64(t.MaxHP-t.HP) * 100.0 / float64(t.MaxHP)
		e.addProceedingLocked(t, float32(lostPct/perLoss*push/100.0))
	}
}

var reH2C102Cleanse = regexp.MustCompile(`清除目标\s*([0-9]+|两|二|三|四|五)\s*个减益`)

// h2CharlotteS2CleanseCount clamps cleanse count to text (2, not all).
func h2CharlotteS2CleanseCount(ovID, level int32) (int, bool) {
	if (ovID != 15007102 && ovID != 15007104) || level <= 0 {
		return 0, false
	}
	m, ok := t12Match(ovID, level, reH2C102Cleanse)
	if !ok || len(m) < 2 {
		return 0, false
	}
	n := t199CountValue(m[1])
	if n <= 0 {
		return 0, false
	}
	return n, true
}

// ---------- H2-14 夏洛特 S3 二选一 ----------
//
// 原文（15007103）：赋予全体我方目标以下状态中的 1 种：不屈 1 回合；持续恢复 2 回合。
// 选择机制原文未写：分支 SkillsSeg 为空，无权重/选择标记；50/50 是沿用 t3 的工程占位，未证实原文随机或权重，不得当确证。
// 敌方回合结束 push（15/17/19/19/21/23/25）走既有 t35 boundary（PerCnt 已登记）。
func h2CharlotteS3NarrowSpecs(sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	return (*CombatEngine)(nil).h2CharlotteS3NarrowSpecsLocked(nil, sk, specs)
}

func (e *CombatEngine) h2CharlotteS3NarrowSpecsLocked(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if sk == nil || sk.OverviewID != 15007103 || len(specs) < 2 {
		return specs
	}
	if e.rollActiveBuffProbabilityLocked(actor, 50, "h2:charlotte:15007103:pick", 0) {
		return specs[:1]
	}
	return specs[1:2]
}

// ---------- H2-15 夏洛特 S1/S2 持续回合（I18n 为准） ----------
//
// 同一 stale-JSON 类：15007101 JSON lvNDesc 写命中下降「持续2回合」，I18n 七级
//
//	unanimously「持续1回合」；15007102 JSON 写护罩「持续2回合」，I18n「持续3回合」
//
// （S2 配表屏蔽版的 全部/75%上限 与 I18n 2个/无上限 的分歧，H12-H14 已按 I18n）。
// 通用持续解析优先 JSON，故此处按技能+状态精确覆盖，fail-closed 回通用值。
var (
	reH2C101HitDownDur = regexp.MustCompile(`命中率下降[^。]*?持续\s*([0-9]+)\s*回合`)
	reH2C102ShieldDur  = regexp.MustCompile(`防护罩[^。]*?持续\s*([0-9]+)\s*回合`)
)

// h2CharlotteDurOverride returns the I18n-text duration for the two stale-JSON
// specs. I18n-only source (skilltext.DescFor): the JSON candidate must not win.
func h2CharlotteDurOverride(sk *CombatSkill, sp ActiveBuffSpec) (int32, bool) {
	if sk == nil {
		return 0, false
	}
	var re *regexp.Regexp
	switch sk.OverviewID {
	case 15007101:
		if sp.StateID != 50000065 {
			return 0, false
		}
		re = reH2C101HitDownDur
	case 15007102, 15007104:
		if sp.StateID != 40101143 {
			return 0, false
		}
		re = reH2C102ShieldDur
	default:
		return 0, false
	}
	raw, ok := skilltext.DescFor(sk.OverviewID, sk.SkillLevel)
	if !ok || raw == "" {
		return 0, false
	}
	m := re.FindStringSubmatch(config.StripDescTags(raw))
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.Atoi(m[1])
	if err != nil || v <= 0 || v > 10 {
		return 0, false
	}
	return int32(v), true
}

// ---------- H2-18 夏洛特 S2 觉醒增益延长 ----------
//
// 原文（15007104 L1-L4）：祝福单体我方目标，延长全部增益效果 1 回合；原文无护盾排除条款。
// 口径取仓库既有增益定义（control_dispel.go:317/322：护盾 bsType==0 但在玩法语义上属于己方增益，
// targetType==1 匹配含 isShieldBuffState）：Type==1 或护盾族且 Duration>0 即延长。
// 原文“增益效果”是否含护盾无独立载体证据，本条为推断（t42 由“确证排除护盾”降级，取二选一 b 路）。
var reH2CharlotteS204Extend = regexp.MustCompile(`延长全部增益效果\s*([0-9]+)\s*回合`)

// h2CharlotteS204ExtendLocked extends Type-1 buffs on live recipients before dispel/shield/cleanse.
func (e *CombatEngine) h2CharlotteS204ExtendLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.OverviewID != 15007104 || sk.SkillLevel <= 0 {
		return
	}
	n, ok := h2MatchIntExact(sk.OverviewID, sk.SkillLevel, reH2CharlotteS204Extend)
	if !ok || n <= 0 || n > 10 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		for _, b := range t.Buffs {
			if b == nil || b.Duration <= 0 {
				continue
			}
			st, ok := mgr.GetBuffState(b.StateID)
			if !ok || st == nil || (st.Type != 1 && !isShieldBuffState(b.StateID)) {
				continue
			}
			b.Duration += n
		}
	}
}

// ---------- HOOK_B02: wiring points (implemented here, wired by main control) ----------
//
// H1 phantom S1 split (engine_skill.go, splitActive site ~:544):
//   splitActive := sk != nil && sk.RateSplit && mulOverride <= 0
//   if !splitActive && mulOverride <= 0 && sk != nil {
//     h2ApplyPhantomS1SplitLocked(actor, sk)
//     splitActive = sk.RateSplit
//   }
// H2 nio S3 empower (engine_skill.go, skillMul site ~:516-519 after t125):
//   if er, ok := e.h2NioS3EmpowerLocked(actor, sk); ok { skillMul = er }
// H3 yui S1 push (engine_skill.go, self-push site ~:1480 after t103 block):
//   if p, ok := h2YuiS1PushPct(sk.OverviewID, sk.SkillLevel, castCritOccurred); ok {
//     postActionProceeding += p
//   }
// H4 yui S1 pierce gate (pierce_followup_t126.go, t126PiercedDefLocked pct site):
//   pct := t126SkillBasePiercePct(sk, eDef)
//   if h2YuiS1PierceGated(e, sk, actor) { pct = 0 }
// H5 yui S1 share ignore (engine_skill.go ~:976 guard share site):
//   if dmg > 0 && t227KeepShare(sk) && !h2YuiS1IgnoreShare(e, sk, actor) {
// H6 yui S3 counter element (engine_skill.go ~:616 elemRel site, after):
//   elemRel := elementRelationFor(actor, target)
//   if el, ok := h2YuiS3CounterElement(sk, target); ok {
//     elemRel = ElementBeatsFor(actor, target, el, target.Element)
//   }
// H7 yui S2 cast event (engine_skill.go, normal-cast end, near t311OnAttackCastLocked):
//   e.h2YuiS2OnAnyCastLocked(actor, sk)
// H8 yui S2 battle start (battle_start_t311.go, once per holder):
//   e.h2YuiS2BattleStartLocked(f)
// H9 yui S2 death event (trigger_death_t12.go, onUnitDiedLocked tail):
//   e.h2YuiS2OnDeathLocked(dying)
// H10 jiajia S1 prob (active_buffs.go ~:972 after t216 block):
//   if p, ok := h2JiajiaS1MarkProbOverride(actor, sk, targets); ok { prob = p }
// H11 jiajia S2 strip (active_buffs.go, applyActiveSkillBuffsLocked head):
//   e.h2JiajiaS2StripLocked(actor, sk)
// H11b jiajia S2 ally-buff recipients (active_buffs.go, non-debuff branch,
//   after the Akasia override):
//   if fixed, ok := h2JiajiaS2Recipients(e, actor, sk, sp); ok {
//     recipients = fixed
//   }
// H12 charlotte S2 push (engine_skill.go, normal-cast end, same domain as H7):
//   e.h2CharlotteS2AfterCastLocked(actor, sk, targets)
// H13 charlotte S2 cleanse clamp (active_buffs.go, dispelSpec branch first line):
//   } else if dispelSpec := t199DispelSpecForActor(actor, sk); dispelSpec.IsDispel {
//     if c, ok := h2CharlotteS2CleanseCount(sk.OverviewID, sk.SkillLevel); ok {
//       dispelSpec.Count = c
//     }
// H14 charlotte S3 narrow (active_buffs.go, before specs loop ~:952):
//   specs = h2CharlotteS3NarrowSpecs(sk, specs)
// H15 charlotte S1/S2 duration (active_buffs.go, after exclusiveWeaponSpecAdjust):
//   if d, ok := h2CharlotteDurOverride(sk, sp); ok {
//     dur = d
//   }
// H16 nio RANK lethal (lifecycle_text_t114_kill.go, fatal gate):
//   holder := t114HolderSkill(f, t114LethalReturnFamily)
// H17 nio RANK gain amp (later_cond_t227.go, in t227ActiveAmpLocked):
//   if extra, ok := h2NioGainAmpLocked(actor, sk); ok { amp *= extra }
// H18 nio post-attack eden reset (engine_skill.go, normal-cast tail):
//   e.h2NioEdenResetLocked(actor, sk, res)
// H19 charlotte awakening extension (active_buffs.go, before dispel branch):
//   e.h2CharlotteS204ExtendLocked(actor, sk, liveTargets)
// H20 jiajia awakening dispel (active_buffs.go, before dispel branch):
//   e.h2JiajiaS204DispelLocked(actor, sk, liveTargets)
// H21 charlotte awakening cleanse target (active_buffs.go, dispelSpec branch):
//   15007104 keeps I18n TargetType=2/Count=2 despite the mixed 增益/减益 JSON text
