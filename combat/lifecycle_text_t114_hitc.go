package combat

import (
	"regexp"
	"strconv"
	"strings"
)

func parseT12DecimalMilli(s string) int32 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = s[1:]
	}
	parts := strings.SplitN(s, ".", 2)
	whole, _ := strconv.Atoi(parts[0])
	milli := int32(whole * 1000)
	if len(parts) == 2 {
		frac := parts[1]
		if len(frac) > 3 {
			frac = frac[:3]
		}
		for len(frac) < 3 {
			frac += "0"
		}
		f, _ := strconv.Atoi(frac)
		milli += int32(f)
	}
	if neg {
		milli = -milli
	}
	return milli
}

var (
	reT114OverDR    = regexp.MustCompile("\u8fc7\u8f7d\u5145\u80fd(\\+\\+|\\+)?\u3009?\u63d0\u4f9b\\s*(\\d+)\\s*%\u51cf\u4f24")
	reT114AtkUpPct  = regexp.MustCompile("\u81ea\u8eab\u653b\u51fb\u529b\u63d0\u9ad8\\s*(\\d+)\\s*%?")
	reT114CritDR    = regexp.MustCompile("\u53d7\u5230\u66b4\u51fb[{\u653b\u51fb}].{0,16}?\u53d7\u5230\u4f24\u5bb3\u964d\u4f4e\\s*(\\d+)\\s*%?")
	reT114GutsInt   = regexp.MustCompile("\u6b64\u6548\u679c\u6bcf\\s*(\\d+)\\s*\u56de\u5408\u53ef\u89e6\u53d1\\s*(\\d+)\\s*\u6b21")
	reT114LostRate  = regexp.MustCompile("\u6bcf\u635f\u5931\\s*(\\d+)\\s*%\u751f\u547d.{0,8}?\u4f24\u5bb3\u63d0\u9ad8\\s*([\\d.]+)\\s*%?")
	reT114NamedRate = regexp.MustCompile(`「威压统治」\s*：\s*对单体敌方目标造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力的伤害`)
)

var t114NoCritIDs = []int32{15014302}

var t114GutsID int32 = 15007404

const t114ImmortalStateID int32 = 50999002

func (e *CombatEngine) t114GutsReturnLocked(f *CombatFighter) bool {
	if e == nil || f == nil || f.HP > 0 || !f.IsDead {
		return false
	}
	sk := t12SkillByOverview(f, t114GutsID)
	if sk == nil {
		sk = t12SkillByOverview(f, 15007402)
	}
	if sk == nil {
		return false
	}
	interval := int32(9)
	if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114GutsInt); ok {
		if v := parseT12Int(m[1], 0); v > 0 {
			interval = v
		}
	}
	if !t114StampOK(f, t114StampGuts, interval, e.Round) {
		return false
	}
	f.HP = 1
	f.IsDead = false
	spec := BuffSpecFromConfig(t114ImmortalStateID, 1)
	if spec != nil {
		spec.Label = "t114:guts:" + strconv.Itoa(int(sk.OverviewID))
		spec.SourceSide = f.Side
		spec.SourcePos = f.Position
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
	t114StampSet(f, t114StampGuts, e.Round)
	return true
}

var t114CastCritCDID int32 = 15016104

var reT114CritDmgUp = regexp.MustCompile("\u66b4\u51fb\u4f24\u5bb3\u589e\u52a0\\s*([\\d.]+)\\s*%?")

func t114CastCritDmgBonusLocked(actor *CombatFighter, sk *CombatSkill) float64 {
	// B03-G02(lane02) L02-06：15005801/15005804 同句「本次攻击暴击伤害增加 N%」，逐级解析（15016104 不变）。
	if actor == nil || sk == nil || (sk.OverviewID != t114CastCritCDID && sk.OverviewID != 15016101 && !b03L02CastCritDmgIDs[sk.OverviewID]) {
		return 0
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114CritDmgUp)
	if !ok {
		return 0
	}
	if v := parseT12DecimalMilli(m[1]); v > 0 && v <= 100000 {
		return float64(v) / 100000.0
	}
	return 0
}

func (e *CombatEngine) t114OverchargeLocked(victim *CombatFighter) {
	holder := t114HolderSkill(victim, t114OverchargeIDs)
	if holder == nil {
		return
	}
	// 三分态：键缺失=未授标记（沿旧口径默认 ++）；键存在且<=0=已清除，不再推条/降档。
	tier := 3
	if victim.T114Stamps != nil {
		if v, ok := victim.T114Stamps[t114StampOver]; ok {
			tier = int(v)
			if tier <= 0 {
				return
			}
		}
	}
	if m, ok := t12Match(holder.OverviewID, holder.SkillLevel, reT114OverPush); ok {
		if pct, ok := t114GroupInt(m, 1); ok && pct > 0 && pct <= 100 {
			e.addProceedingLocked(victim, float32(pct)/100.0)
		}
	}
	if tier > 0 {
		tier--
	}
	if victim.T114Stamps == nil {
		victim.T114Stamps = map[int32]int32{}
	}
	victim.T114Stamps[t114StampOver] = int32(tier)
	// t114 G3：档位标记与档位同变（3=++ / 2=+ / 1=base / 0=清除），载体均为
	// BuffstateData 真实行（50077230/50077231/50077232，图标 *_unchanging 天然免驱散）。
	t114SyncOverMarkLocked(e, victim, tier)
}

const (
	t114OverMarkPP   int32 = 50077230
	t114OverMarkP    int32 = 50077231
	t114OverMarkBase int32 = 50077232
)

func t114SyncOverMarkLocked(e *CombatEngine, victim *CombatFighter, tier int) {
	if e == nil || victim == nil || victim.IsDead {
		return
	}
	e.removeFighterBuffsLocked(victim, "t114_overcharge_sync", func(b *CombatBuff) bool {
		return b.Label == "t114:overcharge" || b.StateID == t114OverMarkPP || b.StateID == t114OverMarkP || b.StateID == t114OverMarkBase
	})
	var state int32
	switch tier {
	case 3:
		state = t114OverMarkPP
	case 2:
		state = t114OverMarkP
	case 1:
		state = t114OverMarkBase
	default:
		return
	}
	if spec := BuffSpecFromConfig(state, 0); spec != nil {
		spec.Label = "t114:overcharge"
		spec.SourceSide = victim.Side
		spec.SourcePos = victim.Position
		e.applyBuffLocked(victim.Side, victim.Position, spec)
	}
}

const t114StampOver int32 = 8

func t114OverchargeDRMul(victim *CombatFighter) float64 {
	if victim == nil {
		return 1.0
	}
	holder := t114HolderSkill(victim, t114OverchargeIDs)
	if holder == nil {
		return 1.0
	}
	tier := 3
	if victim.T114Stamps != nil {
		if v, ok := victim.T114Stamps[t114StampOver]; ok {
			tier = int(v)
			if tier <= 0 {
				return 1.0
			}
		}
	}
	d := t114OverDRByTier(holder.OverviewID, holder.SkillLevel, tier)
	if d <= 0 {
		return 1.0
	}
	return 1.0 - float64(d)/100.0
}

func t114OverDRByTier(ovID, level int32, tier int) int32 {
	fallbacks := map[int]int32{3: 30, 2: 20, 1: 10}
	vals := []int32{}
	for _, text := range t12SkillTexts(ovID, level) {
		for _, m := range reT114OverDR.FindAllStringSubmatch(text, -1) {
			if len(m) < 3 {
				continue
			}
			if v, ok := t114GroupInt(m, 2); ok && v > 0 && v <= 100 {
				vals = append(vals, v)
			}
		}
	}
	if len(vals) >= 3 {
		idx := 3 - tier
		if idx >= 0 && idx < 3 {
			return vals[idx]
		}
	}
	if d, ok := fallbacks[tier]; ok {
		return d
	}
	return 0
}

func (e *CombatEngine) t114WeakenKnockbackLocked(dst *CombatFighter, amount float32) float32 {
	if e == nil || dst == nil || amount >= 0 {
		return amount
	}
	sk := t12SkillByOverview(dst, t114WeakenKBID)
	if sk == nil {
		return amount
	}
	pct, ok := t114MatchInt(t114WeakenKBID, sk.SkillLevel, reT114WeakenKB)
	if !ok || pct <= 0 {
		return amount
	}
	if pct >= 100 {
		return 0
	}
	return amount * (1.0 - float32(pct)/100.0)
}

func t114ParseInt(s string) (int32, bool) {
	if s == "" {
		return 0, false
	}
	v := int32(0)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, false
		}
		v = v*10 + int32(c-'0')
		if v > 1000000 {
			return 0, false
		}
	}
	return v, true
}

func t114GroupInt(m []string, idx int) (int32, bool) {
	if idx < 0 || idx >= len(m) {
		return 0, false
	}
	return t114ParseInt(m[idx])
}

func t114MatchInt(ovID, level int32, re *regexp.Regexp) (int32, bool) {
	m, ok := t12Match(ovID, level, re)
	if !ok || len(m) < 2 {
		return 0, false
	}
	return t114ParseInt(m[1])
}

func t114ApplyNoCritPassiveLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	f.T114AtkUpPctMilli = 0
	sk := t12SkillByOverview(f, t114NoCritIDs[0])
	if sk == nil {
		return
	}
	if pct, ok := t114MatchInt(t114NoCritIDs[0], sk.SkillLevel, reT114AtkUpPct); ok && pct > 0 && pct <= 100 {
		f.T114AtkUpPctMilli = pct * 1000
	}
}

func (e *CombatEngine) t114OnCrittedWithPolicyLocked(victim, attacker *CombatFighter, allowCounter bool) {
	if e == nil || victim == nil || attacker == nil || victim.IsDead {
		return
	}
	if victim.Side == attacker.Side {
		return
	}
	e.t114GutsCDLocked(victim)
	if allowCounter {
		if sk := b26NamedCounterSkill(victim); sk != nil {
			e.b26QueueNamedCounterLocked(victim, attacker, sk, true)
		}
	}
}

func (e *CombatEngine) t114GutsCDLocked(victim *CombatFighter) {
	sk := t12SkillByOverview(victim, t114GutsID)
	if sk == nil {
		return
	}
	for _, slot := range skillFullSortedSkillSlots(victim) {
		s := victim.Skills[slot]
		if s == nil || s.IsPassive || s.CurrentCD <= 0 {
			continue
		}
		s.CurrentCD--
		if entry := buildCdlistEntry(victim, s, e.Players, e.Enemies); entry != nil {
			e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
		}
	}
}

// t114NamedCounterBaseRate 只接受一处具名伤害锚点；缺失或冲突时交还旧倍率。
func t114NamedCounterBaseRate(texts []string) (float64, bool) {
	var value float64
	matched := false
	for _, text := range texts {
		matches := reT114NamedRate.FindAllStringSubmatch(text, -1)
		if len(matches) == 0 {
			continue
		}
		if len(matches) != 1 {
			return 0, false
		}
		parsed, err := strconv.ParseFloat(matches[0][1], 64)
		if err != nil || parsed <= 0 {
			return 0, false
		}
		rate := parsed / 100.0
		if matched && rate != value {
			return 0, false
		}
		value, matched = rate, true
	}
	return value, matched
}

func (e *CombatEngine) b26NamedCounterLegacyLocked(victim, attacker *CombatFighter, sk *CombatSkill, forcedCrit bool) {
	if sk == nil || victim.IsDead || attacker.IsDead {
		return
	}
	rate := SkillDamageMultiplier(sk)
	if rate <= 0 {
		rate = 1.0
	}
	// 具名反击是被动条目，不走主动技能的文本倍率接管。
	if v, ok := t114NamedCounterBaseRate(t12SkillTexts(sk.OverviewID, sk.SkillLevel)); ok {
		rate = v
	}
	if victim.MaxHP > 0 && victim.HP < victim.MaxHP {
		lostPct := float64(victim.MaxHP-victim.HP) * 100.0 / float64(victim.MaxHP)
		step := 0.003
		if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT114LostRate); ok {
			if v := parseT12DecimalMilli(m[2]); v > 0 {
				per, ok := t114GroupInt(m, 1)
				if !ok || per <= 0 {
					per = 1
				}
				step = float64(v) / 100000.0 / float64(per)
			}
		}
		rate = rate * (1.0 + lostPct*step)
	}
	e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam:    3,
		Actor:         victim,
		Target:        attacker,
		Skill:         sk,
		Rate:          rate,
		Kind:          oathAttackCounter,
		HasForcedCrit: forcedCrit,
		ForcedCrit:    forcedCrit,
	})
}

func b26NamedCounterSkill(victim *CombatFighter) *CombatSkill {
	for _, ov := range []int32{15015511, 15015512, 15015513, 15015514, 15015502} {
		if sk := t12SkillByOverview(victim, ov); sk != nil {
			return sk
		}
	}
	return nil
}

func (e *CombatEngine) b26QueueNamedCounterLocked(victim, attacker *CombatFighter, sk *CombatSkill, forcedCrit bool) {
	if sk.OverviewID == 15015502 || sk.OverviewID == 15015511 {
		e.b26NamedCounterLegacyLocked(victim, attacker, sk, forcedCrit)
	} else {
		e.b26NamedCounterWeaponLocked(victim, attacker, sk, forcedCrit)
	}
}

var b26WeaponLostCap = regexp.MustCompile(`每损失\s*(\d+)\s*%\s*生命值[，,]\s*伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*[，,]\s*最多提高\s*(\d+)\s*%`)

// b26NamedCounterWeaponLocked 使用真持有专武的精确级原文；任何参数缺失即不猜值。
func (e *CombatEngine) b26NamedCounterWeaponLocked(victim, attacker *CombatFighter, sk *CombatSkill, forcedCrit bool) {
	if e == nil || victim == nil || attacker == nil || sk == nil || victim.IsDead || attacker.IsDead {
		return
	}
	if sk.OverviewID != 15015512 && sk.OverviewID != 15015513 && sk.OverviewID != 15015514 {
		return
	}
	rate, ok := t114NamedCounterBaseRate(t12SkillTexts(sk.OverviewID, sk.SkillLevel))
	if !ok {
		return
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, b26WeaponLostCap)
	if !ok {
		return
	}
	per, err1 := strconv.ParseFloat(m[1], 64)
	step, err2 := strconv.ParseFloat(m[2], 64)
	capPct, err3 := strconv.ParseFloat(m[3], 64)
	if err1 != nil || err2 != nil || err3 != nil || per <= 0 || step <= 0 || capPct <= 0 || victim.MaxHP <= 0 {
		return
	}
	lostPct := float64(victim.MaxHP-victim.HP) * 100.0 / float64(victim.MaxHP)
	if lostPct < 0 {
		lostPct = 0
	}
	bonusPct := lostPct / per * step
	if bonusPct > capPct {
		bonusPct = capPct
	}
	if sk.OverviewID == 15015514 {
		rate += 0.085 * float64(e.takeKnutCounterStacksLocked(victim))
	}
	rate *= 1 + bonusPct/100.0
	e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam:    3,
		Actor:         victim,
		Target:        attacker,
		Skill:         sk,
		Rate:          rate,
		Kind:          oathAttackCounter,
		HasForcedCrit: forcedCrit,
		ForcedCrit:    forcedCrit,
	})
}

func (e *CombatEngine) t114OnCastCritLocked(sum *t50CastCrit) {
	if e == nil || sum == nil || sum.Actor == nil || sum.Skill == nil {
		return
	}
	if sum.Skill.OverviewID != t114CastCritCDID {
		return
	}
	if !sum.AnyCrit() {
		return
	}
	t12ReduceAllCooldownsLocked(sum.Actor, 1)
}
