package combat

import (
	"regexp"
	"sort"
)

var (
	reT114HPGate    = regexp.MustCompile("\u751f\u547d\u6bd4\u4f8b\u4f4e\u4e8e\\s*(\\d+)\\s*%?")
	reT114RoundLim  = regexp.MustCompile("\u6bcf\\s*(\\d+)\\s*\u56de\u5408(?:\u6700\u591a)?\u53ef\u89e6\u53d1\\s*(\\d+)\\s*\u6b21")
	reT114AppendNCD = regexp.MustCompile("\u82b1\u68c9\u8884\u52a0\u6301.{0,80}?\u51cf\u5c11\u300c\u6211\u7684\u6218\u4e89\u300d\u7684\u51b7\u5374\u65f6\u95f4\\s*(\\d+)\\s*\u56de\u5408")
	reT114NamedCD   = regexp.MustCompile("\u51cf\u5c11\u300c(.{1,12}?)\u300d\u7684\u51b7\u5374\u65f6\u95f4\\s*(\\d+)\\s*\u56de\u5408")
	reT114HitProb   = regexp.MustCompile("\u53d7\u5230\u653b\u51fb\u65f6\u6709\\s*(\\d+)\\s*%\\s*\u7684\u6982\u7387")
	reT114OverPush  = regexp.MustCompile("\u53d7\u5230\u653b\u51fb\u65f6.{0,48}?\u63a8\u8fdb\u81ea\u8eab\\s*(\\d+)\\s*%\u884c\u52a8\u6761")
)

var t114WoZhanIDs = map[int32]bool{15013003: true, 15013004: true}

var t114HouFaIDs = map[int32]bool{15015603: true, 15015611: true, 15015612: true, 15015613: true, 15015614: true}

func t114SortedSlots(f *CombatFighter) []int32 {
	return sortedSkillSlots(f)
}

func t114OwnedFamily(f *CombatFighter, set map[int32]bool) []*CombatSkill {
	if f == nil {
		return nil
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	var out []*CombatSkill
	for _, slot := range slots {
		if sk := f.Skills[slot]; sk != nil && set[sk.OverviewID] {
			out = append(out, sk)
		}
	}
	return out
}

func t114ReduceOwnedFamilyCD(f *CombatFighter, set map[int32]bool, n int32) {
	if f == nil || n <= 0 {
		return
	}
	for _, sk := range t114OwnedFamily(f, set) {
		if sk.CurrentCD > 0 {
			sk.CurrentCD -= n
			if sk.CurrentCD < 0 {
				sk.CurrentCD = 0
			}
		}
	}
}

func (e *CombatEngine) t114HitNamedCDLocked(victim *CombatFighter) {
	holder := t114HolderSkill(victim, t114HitNCDIDs)
	if holder == nil {
		return
	}
	m, ok := t12Match(holder.OverviewID, holder.SkillLevel, reT114NamedCD)
	if !ok {
		return
	}
	n, ok := t114GroupInt(m, 2)
	if !ok || n <= 0 {
		return
	}
	t114ReduceOwnedFamilyCD(victim, t114WoZhanIDs, n)
	hpGate := int32(30)
	if g, ok := t114MatchInt(holder.OverviewID, holder.SkillLevel, reT114HPGate); ok {
		hpGate = g
	}
	if victim.MaxHP <= 0 || victim.HP*100/victim.MaxHP >= hpGate {
		return
	}
	interval := int32(3)
	if l, ok := t12Match(holder.OverviewID, holder.SkillLevel, reT114RoundLim); ok {
		if v, ok := t114GroupInt(l, 1); ok && v > 0 {
			interval = v
		}
	}
	if !t114StampOK(victim, t114StampHitCD, interval, e.Round) {
		return
	}
	t114StampSet(victim, t114StampHitCD, e.Round)
	e.t114HuaMianAppendLocked(victim, holder)
}

func (e *CombatEngine) t114HuaMianAppendLocked(victim *CombatFighter, holder *CombatSkill) {
	for _, sp := range t47NamedSpecs(holder.OverviewID, holder.SkillLevel, "\u6301\u7eed\u6062\u590d") {
		spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(holder.OverviewID, holder.SkillLevel, sp.Duration))
		if spec == nil {
			continue
		}
		spec.Label = "t114:hit:" + itoa32(holder.OverviewID)
		spec.SourceSide = victim.Side
		spec.SourcePos = victim.Position
		e.applyBuffLocked(victim.Side, victim.Position, spec)
	}
	for _, sp := range t47NamedSpecs(holder.OverviewID, holder.SkillLevel, "\u53d7\u6cbb\u7597\u91cf\u4e0a\u5347") {
		spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(holder.OverviewID, holder.SkillLevel, sp.Duration))
		if spec == nil {
			continue
		}
		spec.Label = "t114:hit:" + itoa32(holder.OverviewID)
		spec.SourceSide = victim.Side
		spec.SourcePos = victim.Position
		e.applyBuffLocked(victim.Side, victim.Position, spec)
	}
	if m, ok := t12Match(holder.OverviewID, holder.SkillLevel, reT114AppendNCD); ok {
		if n, ok := t114GroupInt(m, 1); ok && n > 0 {
			t114ReduceOwnedFamilyCD(victim, t114WoZhanIDs, n)
		}
	}
}

func (e *CombatEngine) t114PierceNamedCDLocked(victim, attacker *CombatFighter) {
	holder := t114HolderSkill(victim, t114PierceNCDIDs)
	if holder == nil {
		return
	}
	prob := int32(50)
	if m, ok := t12Match(holder.OverviewID, holder.SkillLevel, reT114HitProb); ok {
		if p, ok := t114GroupInt(m, 1); ok && p > 0 && p <= 100 {
			prob = p
		}
	}
	n := int32(1)
	if m, ok := t12Match(holder.OverviewID, holder.SkillLevel, reT114NamedCD); ok {
		if v, ok := t114GroupInt(m, 2); ok && v > 0 {
			n = v
		}
	}
	if e.rollT60PercentLocked(victim, prob, "t114:hitb:cd:"+itoa32(holder.OverviewID), uint16(victim.Position)) {
		t114ReduceOwnedFamilyCD(victim, t114HouFaIDs, n)
	}
	if e.t114AttackWasPiercingLocked(attacker, victim) {
		t114ReduceOwnedFamilyCD(victim, t114HouFaIDs, n)
	}
}

func (e *CombatEngine) t114AttackWasPiercingLocked(attacker, victim *CombatFighter) bool {
	if e == nil || attacker == nil || victim == nil {
		return false
	}
	full := victim.EffectiveDef()
	if exclusiveWeaponPiercedDef(attacker, victim, full) < full {
		return true
	}
	if t61PiercedDef(attacker, nil, full) < full {
		return true
	}
	if e.buffDefPierceLocked(attacker, full) < full {
		return true
	}
	return false
}
