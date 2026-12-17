package combat

import (
	"fmt"
	"math"

	"server/config"
)

// SkillFullModifierRule defines per-skill hooks that are not representable as a
// plain buff/heal/gauge SkillAllEffect: pre-cast irresistible dispels, formula
// overrides, post-hit splashes, DOT detonation, counter/share/crit gates, and
// stateful incoming damage reduction / attacked reactions.
type SkillFullModifierRule struct {
	PreCast                   func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult)
	CannotBeCounter           func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill) bool
	IgnoreShare               bool
	CannotCrit                func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill) bool
	DefPierce                 func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill) float64
	CritDamageDelta           func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill) int32
	HitRateDelta              func(e *CombatEngine, actor, target *CombatFighter, castSk, ownerSk *CombatSkill) int32
	EvasionDelta              func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill) int32
	ForceAdvantageElement     func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill) bool
	PreAttackAllyDefPermille  func(e *CombatEngine, target, attacker *CombatFighter, castSk, passiveSk *CombatSkill, isGroup bool) int32
	HealReceivedDelta         func(e *CombatEngine, target *CombatFighter, passiveSk *CombatSkill) int32
	OverridePower             func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, segSumEff float64) (basePower float64, targetMul float64, ok bool)
	CastDamageAmp             func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, isGroup bool) float64
	HolderDamageAmp           func(e *CombatEngine, holder, target *CombatFighter, castSk *CombatSkill, passiveSk *CombatSkill, isGroup bool) float64
	AllyFlatBonusDamage       func(e *CombatEngine, actor, target, holder *CombatFighter, castSk, passiveSk *CombatSkill) int32
	IncomingDR                func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup bool, ignoreDR bool) int32
	WasCritIncomingDR         func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup, wasCrit, ignoreDR bool) int32
	AllyIncomingDR            func(e *CombatEngine, defender, attacker, holder *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32
	AllyLethalPrevent         func(e *CombatEngine, target, attacker, holder *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32) bool
	AllyPreAttackReaction     func(e *CombatEngine, defender, attacker, holder *CombatFighter, castSk, passiveSk *CombatSkill, isGroup bool, res *SkillExecutionResult)
	OnAttackedHit             func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dealtDmg int32, wasCrit bool, isGroup bool, landed bool, res *SkillExecutionResult)
	AllyOnAttackedHit         func(e *CombatEngine, defender, attacker, holder *CombatFighter, castSk, passiveSk *CombatSkill, dealtDmg int32, wasCrit bool, isGroup bool, landed bool, res *SkillExecutionResult)
	PostHit                   func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, wasCrit bool, res *SkillExecutionResult)
	PostCastPreSnapshot       func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult)
	HolderPostCastPreSnapshot func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult)
	PostCastAfterReset        func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult)
	PassiveDerived            func(e *CombatEngine, holder *CombatFighter, passiveSk *CombatSkill) []AttrModifier
}

var (
	registeredSkillFullModifiers = map[int32]SkillFullModifierRule{}
	registeredSkillFullParts     = map[int32]string{}
	builtInSkillFullModifierIDs  = map[int32]bool{
		15010814: true,
		15012402: true,
		15012411: true,
		15012412: true,
		15012413: true,
		15012414: true,
		15014703: true,
	}
	builtInSkillFullModifiers map[int32]SkillFullModifierRule
)

func skillFullPartitionContains(part string, ovID int32) bool {
	switch part {
	case "PART01":
		return ovID > 0 && ovID <= 15007603
	case "PART02":
		return ovID >= 15007604 && ovID <= 15014403
	case "PART03":
		return ovID >= 15014404 && ovID <= 15019584
	case "PART04":
		return ovID >= 15019585
	default:
		return false
	}
}

// RegisterSkillFullModifierPartition validates and installs a partition's custom
// skill modifier rules at init time. Overlapping IDs or cross-partition IDs panic.
func RegisterSkillFullModifierPartition(part string, rules map[int32]SkillFullModifierRule) {
	if part != "PART01" && part != "PART02" && part != "PART03" && part != "PART04" {
		panic(fmt.Sprintf("skills_full_modifiers: invalid partition %q", part))
	}
	for ovID, rule := range rules {
		if !skillFullPartitionContains(part, ovID) {
			panic(fmt.Sprintf("skills_full_modifiers: skill %d out of bounds for partition %s", ovID, part))
		}
		if builtInSkillFullModifierIDs[ovID] {
			panic(fmt.Sprintf("skills_full_modifiers: partition %s attempted to override built-in skill %d", part, ovID))
		}
		if prevPart, dup := registeredSkillFullParts[ovID]; dup {
			panic(fmt.Sprintf("skills_full_modifiers: duplicate skill %d in %s (already registered in %s)", ovID, part, prevPart))
		}
		registeredSkillFullModifiers[ovID] = rule
		registeredSkillFullParts[ovID] = part
	}
}

// IsBuiltInSkillFullModifier reports whether ovID is owned by builtInSkillFullModifiers.
func IsBuiltInSkillFullModifier(ovID int32) bool {
	return builtInSkillFullModifierIDs[ovID]
}

// HasSkillFullModifier reports whether ovID has either a built-in or partition rule.
func HasSkillFullModifier(ovID int32) bool {
	if builtInSkillFullModifierIDs[ovID] {
		return true
	}
	_, ok := registeredSkillFullModifiers[ovID]
	return ok
}

// skillFullOwnsDefPierce reports whether ovID registers an explicit DefPierce hook
// in skills_full_modifiers; when true, generic t115/t126 base pierce automatically
// yields so the skill never double-pierces defense.
func skillFullOwnsDefPierce(ovID int32) bool {
	if r, ok := builtInSkillFullModifiers[ovID]; ok && r.DefPierce != nil {
		return true
	}
	if r, ok := registeredSkillFullModifiers[ovID]; ok && r.DefPierce != nil {
		return true
	}
	return false
}

// SkillFullModifierRegisteredIDs returns a copy of all overview IDs handled by skills_full_modifiers.
func SkillFullModifierRegisteredIDs() map[int32]bool {
	out := make(map[int32]bool, len(builtInSkillFullModifierIDs)+len(registeredSkillFullModifiers))
	for id := range builtInSkillFullModifierIDs {
		out[id] = true
	}
	for id := range registeredSkillFullModifiers {
		out[id] = true
	}
	return out
}

func lookupSkillFullModifierRule(ovID int32) (SkillFullModifierRule, bool) {
	if r, ok := builtInSkillFullModifiers[ovID]; ok {
		return r, true
	}
	r, ok := registeredSkillFullModifiers[ovID]
	return r, ok
}

func skillFullSortedSkillSlots(f *CombatFighter) []int32 {
	return sortedSkillSlots(f)
}

func skillFullSortedFightersLocked(pool map[int32]*CombatFighter) []*CombatFighter {
	if len(pool) == 0 {
		return nil
	}
	type posFighter struct {
		pos int32
		f   *CombatFighter
	}
	var stackBuf [12]posFighter
	var entries []posFighter
	if len(pool) <= len(stackBuf) {
		entries = stackBuf[:0]
	} else {
		entries = make([]posFighter, 0, len(pool))
	}
	for pos, f := range pool {
		if f != nil && !f.IsDead {
			entries = append(entries, posFighter{pos: pos, f: f})
		}
	}
	for i := 1; i < len(entries); i++ {
		cur := entries[i]
		j := i
		for j > 0 && entries[j-1].pos > cur.pos {
			entries[j] = entries[j-1]
			j--
		}
		entries[j] = cur
	}
	out := make([]*CombatFighter, len(entries))
	for i, e := range entries {
		out[i] = e.f
	}
	return out
}

func skillFullFighterHoldsSkillLocked(f *CombatFighter, ids ...int32) *CombatSkill {
	if f == nil || len(f.Skills) == 0 || len(ids) == 0 {
		return nil
	}
	var slotBuf [16]int32
	for _, slot := range combatSortedSkillSlotsInto(f, slotBuf[:0]) {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		for _, id := range ids {
			if sk.OverviewID == id {
				return sk
			}
		}
	}
	return nil
}

// skillFullSacrificeSelfHPLocked deducts non-lethal HP cost from actor (clamped to >=1).
func skillFullSacrificeSelfHPLocked(actor *CombatFighter, amount int32) int32 {
	if actor == nil || actor.IsDead || amount <= 0 || actor.HP <= 1 {
		return 0
	}
	maxLoss := actor.HP - 1
	loss := amount
	if loss > maxLoss {
		loss = maxLoss
	}
	actor.HP -= loss
	return loss
}

// skillFullHealFighterLocked heals target with ban-heal (5106) and heal-down guards, returning actual healed HP.
// applyFighterHealLocked 统一单目标治疗落血原语：校验存活与禁疗（5106 / IsBanHeal）、
// 应用受疗修正（applyHealReceivedModifiersLocked）、按 EffectiveMaxHP 封顶（回退 MaxHP）、
// 写出 damageTrace 并返回实际恢复量与禁疗标记。
func (e *CombatEngine) applyFighterHealLocked(actor, target *CombatFighter, sk *CombatSkill, rawHeal int32, source string) (actual int32, banned bool) {
	if e == nil || target == nil || target.IsDead || rawHeal <= 0 {
		return 0, false
	}
	if target.IsBanHeal() {
		return 0, true
	}
	if _, b := e.buffStateInfluenceLocked(target, IsBanHealInfluence); b {
		return 0, true
	}
	heal := e.applyHealReceivedModifiersLocked(target, rawHeal)
	if heal <= 0 {
		return 0, false
	}
	maxHP := target.EffectiveMaxHP()
	if maxHP <= 0 {
		maxHP = target.MaxHP
	}
	before := target.HP
	target.HP += heal
	if maxHP > 0 && target.HP > maxHP {
		target.HP = maxHP
	}
	actual = target.HP - before
	if actual > 0 {
		if source == "" {
			source = "heal"
		}
		damageTrace{
			Engine: e, Source: source, Actor: actor, Target: target, Skill: sk, DmgType: 5,
			Heal: true, HpBefore: before, HpAfter: target.HP,
		}.emit()
	}
	return actual, false
}

func skillFullHealFighterLocked(e *CombatEngine, actor, target *CombatFighter, rawHeal int32, res *SkillExecutionResult) int32 {
	if e == nil || target == nil || target.IsDead || rawHeal <= 0 {
		return 0
	}
	healed, banned := e.applyFighterHealLocked(actor, target, nil, rawHeal, "heal")
	if banned {
		if res != nil {
			res.TargetHits = append(res.TargetHits, e.healHit(target, 0))
		}
		return 0
	}
	if res != nil && healed > 0 {
		res.TargetHits = append(res.TargetHits, e.healHit(target, healed))
	}
	return healed
}

func skillFullAppendDeadUnitLocked(res *SkillExecutionResult, target *CombatFighter) {
	if res == nil || target == nil || !target.IsDead {
		return
	}
	for _, d := range res.DeadUnits {
		if d.Side == target.Side && d.Pos == target.Position {
			return
		}
	}
	res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: target.Side, Pos: target.Position})
}

// skillFullDealBonusDamageLocked applies non-crit fixed/splash/detonation bonus damage (invincibility + shield + HP + kill).
func skillFullDealBonusDamageLocked(e *CombatEngine, actor, target *CombatFighter, rawDmg int32, res *SkillExecutionResult) int32 {
	return skillFullDealBonusDamageWithTypeLocked(e, actor, target, rawDmg, DmgTypeOrdinary, res)
}

// skillFullDealBonusDamageOutcomeLocked applies a singleHitOutcome (preserving crit DmgType) via the bonus damage channel.
func skillFullDealBonusDamageOutcomeLocked(e *CombatEngine, actor, target *CombatFighter, out singleHitOutcome, res *SkillExecutionResult) int32 {
	return skillFullDealBonusDamageWithTypeLocked(e, actor, target, out.Dmg, out.DmgType, res)
}

func skillFullDealBonusDamageWithTypeLocked(e *CombatEngine, actor, target *CombatFighter, rawDmg, dmgType int32, res *SkillExecutionResult) int32 {
	if e == nil || target == nil || target.IsDead || rawDmg <= 0 {
		return 0
	}
	if dmgType <= 0 {
		panic(fmt.Sprintf("combat: skillFullDealBonusDamageWithTypeLocked missing explicit DmgType (rawDmg=%d target=%s:%d)", rawDmg, target.Side, target.Position))
	}
	if _, inv := e.buffStateInfluenceLocked(target, IsInvincibleInfluence); inv || e.supportDamageImmuneLocked(target) || e.consumeLimitedInvincibleLocked(target) {
		return 0
	}
	totalDealt := rawDmg
	dmg := rawDmg
	if capped, applied := e.t54CapIncomingHitLocked(target, dmg); applied {
		dmg = capped
		totalDealt = capped
	}
	beforeHP := target.HP
	lifeBefore := target.Life
	shieldAbsorb, dmg := e.absorbShieldLocked(target, dmg, "bonus")
	if dmg > 0 {
		wasAlive := !target.IsDead
		target.HP -= dmg
		if target.HP <= 0 {
			target.HP = 0
			target.IsDead = true
			counted := e.registerKillLocked(target, wasAlive)
			stillDead := e.finishDeathLocked(target, wasAlive, counted)
			if stillDead && res != nil {
				skillFullAppendDeadUnitLocked(res, target)
			}
		}
	}
	wireHP := target.HP
	wireShield := target.Shield
	hpLoss := beforeHP - target.HP
	if !target.IsDead && target.Life != lifeBefore {
		// B16: changeTarget 转阶段：旧血条归零，新形态满血由 Patchlist 承接，不泄露新血条 HP 到 TargetHit.FinalHp。
		wireHP = 0
		wireShield = 0
		hpLoss = beforeHP
	}
	if hpLoss > 0 {
		e.ensureDamageTelLocked().RecordDamage(actor, target, int64(hpLoss))
	}
	damageTrace{
		Engine: e, Source: "bonus", Actor: actor, Target: target, DmgType: dmgType,
		ShieldAbsorb: shieldAbsorb, HpBefore: beforeHP, HpAfter: wireHP,
	}.emit()
	if res != nil {
		res.TargetHits = append(res.TargetHits, TargetHit{
			PosIndex:    target.Position,
			DmgType:     dmgType,
			DamageValue: totalDealt,
			FinalHp:     wireHP,
			FinalShield: wireShield,
			SegCount:    1,
			SegValues:   []int32{totalDealt},
			MainTarget:  false,
			Side:        target.Side,
			IsDead:      target.IsDead,
		})
	}
	return totalDealt
}

// skillFullDetonateDOTLocked computes remaining DOT tick totals on target, removes matched DOTs, and deals bonus damage.
func skillFullDetonateDOTLocked(e *CombatEngine, actor, target *CombatFighter, matchState func(stateID int32) bool, maxCount int, dmgFactor float64, res *SkillExecutionResult) int32 {
	if e == nil || target == nil || target.IsDead || len(target.Buffs) == 0 || dmgFactor <= 0 {
		return 0
	}
	var totalRaw float64
	removed := 0
	e.removeFighterBuffsLocked(target, "detonate_dot", func(b *CombatBuff) bool {
		if (maxCount <= 0 || removed < maxCount) && b.Duration > 0 && isDOTBuffState(b.StateID) && (matchState == nil || matchState(b.StateID)) {
			if perTick, ok := automaticStatusDOTDamage(target, b); ok && perTick > 0 {
				totalRaw += float64(perTick) * float64(b.Duration) * dmgFactor
				removed++
				return true
			}
		}
		return false
	})
	if removed == 0 || totalRaw <= 0 {
		return 0
	}
	rawDmg := int32(math.Round(totalRaw))
	if rawDmg < 1 {
		rawDmg = 1
	}
	return skillFullDealBonusDamageLocked(e, actor, target, rawDmg, res)
}

func skillFullIrresistibleDispelBuffsLocked(e *CombatEngine, target *CombatFighter, count int) int {
	if e == nil || target == nil {
		return 0
	}
	return len(e.ExecuteDispelLocked(target, 1, count))
}

func skillFullMitigatedRawDamage(raw float64, def int32, pierceFrac float64) int32 {
	if raw <= 0 {
		return 0
	}
	if pierceFrac < 0 {
		pierceFrac = 0
	} else if pierceFrac > 1 {
		pierceFrac = 1
	}
	effDef := float64(def) * (1.0 - pierceFrac)
	if effDef < 0 {
		effDef = 0
	}
	mitigation := 1.0 - effDef/(effDef+500.0)
	dmg := int32(raw * mitigation)
	if dmg < 1 {
		dmg = 1
	}
	return dmg
}

func (e *CombatEngine) skillFullResetCastTransientLocked() {
	if e != nil && e.skillFull150124HitConsumed != nil {
		clear(e.skillFull150124HitConsumed)
	}
}

func (e *CombatEngine) skillFullRunPreCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	if sk.OverviewID == 15901416 {
		e.phase3bS03Apply15901416Locked(actor)
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.PreCast != nil {
		rule.PreCast(e, actor, sk, targets, res)
	}
	e.skillsBatch05RunHolderPreCastLocked(actor, sk, targets, res)
}

func (e *CombatEngine) skillFullCannotBeCounterLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if e == nil || actor == nil || sk == nil {
		return false
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.CannotBeCounter != nil {
		return rule.CannotBeCounter(e, actor, sk)
	}
	return false
}

func skillFullIgnoreShare(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	rule, ok := lookupSkillFullModifierRule(sk.OverviewID)
	return ok && rule.IgnoreShare
}

func (e *CombatEngine) skillFullCannotCritLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if e == nil || actor == nil || sk == nil {
		return false
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.CannotCrit != nil {
		return rule.CannotCrit(e, actor, sk)
	}
	return false
}

func (e *CombatEngine) skillFullDefPierceLocked(actor, target *CombatFighter, sk *CombatSkill, eDef int32) int32 {
	if e == nil || actor == nil || target == nil || sk == nil || eDef <= 0 {
		return eDef
	}
	var pierce float64
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.DefPierce != nil {
		pierce += rule.DefPierce(e, actor, target, sk)
	}
	pierce += phase3bS03HolderDefPierceLocked(e, actor)
	if pierce <= 0 {
		return eDef
	}
	if pierce > 1 {
		pierce = 1
	}
	next := int32(float64(eDef) * (1.0 - pierce))
	if next < 0 {
		next = 0
	}
	return next
}

func (e *CombatEngine) skillFullCritDamageDeltaLocked(actor, target *CombatFighter, sk *CombatSkill) int32 {
	if e == nil || actor == nil || sk == nil {
		return 0
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.CritDamageDelta != nil {
		return rule.CritDamageDelta(e, actor, target, sk)
	}
	return 0
}

func (e *CombatEngine) skillFullOverridePowerLocked(actor, target *CombatFighter, sk *CombatSkill, segSumEff float64) (float64, float64, bool) {
	if e == nil || actor == nil || target == nil || sk == nil {
		return 0, 0, false
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.OverridePower != nil {
		return rule.OverridePower(e, actor, target, sk, segSumEff)
	}
	return 0, 0, false
}

func (e *CombatEngine) skillFullDamageAmpLocked(actor, target *CombatFighter, sk *CombatSkill, isGroup bool) float64 {
	if e == nil || actor == nil {
		return 1.0
	}
	amp := 1.0
	if sk != nil {
		if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.CastDamageAmp != nil {
			if m := rule.CastDamageAmp(e, actor, target, sk, isGroup); m > 0 {
				amp *= m
			}
		}
		if m := e.holdBossExtraDamageAmpLocked(actor, target, sk); m > 0 {
			amp *= m
		}
	}
	if !e.passivesDisabled {
		for _, holder := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
			for _, slot := range skillFullSortedSkillSlots(holder) {
				passiveSk := holder.Skills[slot]
				if passiveSk == nil {
					continue
				}
				if rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID); ok && rule.HolderDamageAmp != nil {
					if m := rule.HolderDamageAmp(e, holder, target, sk, passiveSk, isGroup); m > 0 {
						amp *= m
					}
				}
			}
		}
	}
	return amp
}

func (e *CombatEngine) skillFullIncomingDRLocked(defender, attacker *CombatFighter, castSk *CombatSkill, dmg int32, isGroup bool, ignoreDR bool) int32 {
	return e.skillFullIncomingDRWithCritLocked(defender, attacker, castSk, dmg, isGroup, false, ignoreDR)
}

func (e *CombatEngine) skillFullIncomingDRWithCritLocked(defender, attacker *CombatFighter, castSk *CombatSkill, dmg int32, isGroup bool, wasCrit bool, ignoreDR bool) int32 {
	if e == nil || defender == nil || e.passivesDisabled || dmg <= 0 {
		return dmg
	}
	for _, slot := range skillFullSortedSkillSlots(defender) {
		passiveSk := defender.Skills[slot]
		if passiveSk == nil {
			continue
		}
		if rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID); ok {
			if rule.IncomingDR != nil {
				dmg = rule.IncomingDR(e, defender, attacker, castSk, passiveSk, dmg, isGroup, ignoreDR)
			}
			if rule.WasCritIncomingDR != nil {
				dmg = rule.WasCritIncomingDR(e, defender, attacker, castSk, passiveSk, dmg, isGroup, wasCrit, ignoreDR)
			}
		}
	}
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(defender.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		for _, slot := range skillFullSortedSkillSlots(ally) {
			passiveSk := ally.Skills[slot]
			if passiveSk == nil {
				continue
			}
			if rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID); ok && rule.AllyIncomingDR != nil {
				dmg = rule.AllyIncomingDR(e, defender, attacker, ally, castSk, passiveSk, dmg, isGroup, ignoreDR)
			}
		}
	}
	if dmg < 0 {
		dmg = 0
	}
	return dmg
}

func (e *CombatEngine) skillFullHealReceivedDeltaLocked(target *CombatFighter) int32 {
	if target == nil || (e != nil && e.passivesDisabled) {
		return 0
	}
	var delta int32
	for _, slot := range skillFullSortedSkillSlots(target) {
		sk := target.Skills[slot]
		if sk == nil {
			continue
		}
		if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.HealReceivedDelta != nil {
			delta += rule.HealReceivedDelta(e, target, sk)
		}
	}
	return delta
}

func (e *CombatEngine) skillFullHitRateDeltaLocked(actor, target *CombatFighter, castSk *CombatSkill) int32 {
	if actor == nil {
		return 0
	}
	var delta int32
	if castSk != nil {
		if rule, ok := lookupSkillFullModifierRule(castSk.OverviewID); ok && rule.HitRateDelta != nil {
			delta += rule.HitRateDelta(e, actor, target, castSk, castSk)
		}
	}
	if e != nil && e.passivesDisabled {
		return delta
	}
	for _, slot := range skillFullSortedSkillSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil || sk == castSk {
			continue
		}
		if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.HitRateDelta != nil {
			delta += rule.HitRateDelta(e, actor, target, castSk, sk)
		}
	}
	return delta
}

func (e *CombatEngine) skillFullEvasionDeltaLocked(defender, attacker *CombatFighter, castSk *CombatSkill) int32 {
	if defender == nil || (e != nil && e.passivesDisabled) {
		return 0
	}
	var delta int32
	for _, slot := range skillFullSortedSkillSlots(defender) {
		sk := defender.Skills[slot]
		if sk == nil {
			continue
		}
		if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.EvasionDelta != nil {
			delta += rule.EvasionDelta(e, defender, attacker, castSk, sk)
		}
	}
	return delta
}

func (e *CombatEngine) skillFullForceAdvantageElementLocked(actor, target *CombatFighter, sk *CombatSkill) bool {
	if actor == nil || target == nil || sk == nil {
		return false
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.ForceAdvantageElement != nil {
		return rule.ForceAdvantageElement(e, actor, target, sk)
	}
	return false
}

func (e *CombatEngine) skillFullPreAttackAllyDefPermilleLocked(target, attacker *CombatFighter, castSk *CombatSkill, isGroup bool) int32 {
	if e == nil || target == nil || e.passivesDisabled {
		return 0
	}
	var permille int32
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(target.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		for _, slot := range skillFullSortedSkillSlots(ally) {
			sk := ally.Skills[slot]
			if sk == nil {
				continue
			}
			if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.PreAttackAllyDefPermille != nil {
				permille += rule.PreAttackAllyDefPermille(e, target, attacker, castSk, sk, isGroup)
			}
		}
	}
	return permille
}

func (e *CombatEngine) skillFullAllyFlatBonusDamageLocked(actor, target *CombatFighter, castSk *CombatSkill) int32 {
	if e == nil || actor == nil || e.passivesDisabled {
		return 0
	}
	var bonus int32
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		for _, slot := range skillFullSortedSkillSlots(ally) {
			sk := ally.Skills[slot]
			if sk == nil {
				continue
			}
			if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.AllyFlatBonusDamage != nil {
				bonus += rule.AllyFlatBonusDamage(e, actor, target, ally, castSk, sk)
			}
		}
	}
	return bonus
}

func (e *CombatEngine) skillFullAllyLethalPreventLocked(target, attacker *CombatFighter, castSk *CombatSkill, dmg int32) bool {
	if e == nil || target == nil || e.passivesDisabled || dmg <= 0 {
		return false
	}
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(target.Side)) {
		if ally == nil || ally.IsDead || ally == target {
			continue
		}
		for _, slot := range skillFullSortedSkillSlots(ally) {
			sk := ally.Skills[slot]
			if sk == nil {
				continue
			}
			if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.AllyLethalPrevent != nil {
				if rule.AllyLethalPrevent(e, target, attacker, ally, castSk, sk, dmg) {
					return true
				}
			}
		}
	}
	return false
}

func (e *CombatEngine) skillFullAllyPreAttackReactionLocked(defender, attacker *CombatFighter, castSk *CombatSkill, isGroup bool, res *SkillExecutionResult) {
	if e == nil || defender == nil || e.passivesDisabled {
		return
	}
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(defender.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		for _, slot := range skillFullSortedSkillSlots(ally) {
			sk := ally.Skills[slot]
			if sk == nil {
				continue
			}
			if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.AllyPreAttackReaction != nil {
				rule.AllyPreAttackReaction(e, defender, attacker, ally, castSk, sk, isGroup, res)
			}
		}
	}
}

func (e *CombatEngine) skillFullOnAttackedHitLocked(defender, attacker *CombatFighter, castSk *CombatSkill, dealtDmg int32, wasCrit bool, isGroup bool, landed bool, res *SkillExecutionResult) {
	if e == nil || defender == nil || e.passivesDisabled {
		return
	}
	for _, slot := range skillFullSortedSkillSlots(defender) {
		passiveSk := defender.Skills[slot]
		if passiveSk == nil {
			continue
		}
		if rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID); ok && rule.OnAttackedHit != nil {
			rule.OnAttackedHit(e, defender, attacker, castSk, passiveSk, dealtDmg, wasCrit, isGroup, landed, res)
		}
	}
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(defender.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		for _, slot := range skillFullSortedSkillSlots(ally) {
			passiveSk := ally.Skills[slot]
			if passiveSk == nil {
				continue
			}
			if rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID); ok && rule.AllyOnAttackedHit != nil {
				rule.AllyOnAttackedHit(e, defender, attacker, ally, castSk, passiveSk, dealtDmg, wasCrit, isGroup, landed, res)
			}
		}
	}
}

func (e *CombatEngine) skillFullPostHitLocked(actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, wasCrit bool, res *SkillExecutionResult) {
	if e == nil || actor == nil || target == nil || sk == nil {
		return
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.PostHit != nil {
		rule.PostHit(e, actor, target, sk, dealtDmg, wasCrit, res)
	}
}

func (e *CombatEngine) skillFullRunPostCastPreSnapshotLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	if sk.OverviewID == 15901703 {
		e.phase3bS03Apply15901703PostCastLocked(actor)
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.PostCastPreSnapshot != nil {
		rule.PostCastPreSnapshot(e, actor, sk, targets, directKills, isExtraAction, res)
	}
	if e.passivesDisabled || actor.IsDead {
		return
	}
	for _, slot := range skillFullSortedSkillSlots(actor) {
		passiveSk := actor.Skills[slot]
		if passiveSk == nil {
			continue
		}
		if rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID); ok && rule.HolderPostCastPreSnapshot != nil {
			rule.HolderPostCastPreSnapshot(e, actor, sk, passiveSk, targets, directKills, isExtraAction, res)
		}
	}
}

func (e *CombatEngine) skillFullRunPostCastAfterResetLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	if rule, ok := lookupSkillFullModifierRule(sk.OverviewID); ok && rule.PostCastAfterReset != nil {
		rule.PostCastAfterReset(e, actor, sk, targets, directKills, isExtraAction, res)
	}
}

func (e *CombatEngine) skillFullRefreshFighterDerivedLocked(holder *CombatFighter) {
	if e == nil || holder == nil {
		return
	}
	const prefix = "sfullmod:"
	filtered := holder.SkillAllDerived[:0]
	for _, entry := range holder.SkillAllDerived {
		if len(entry.Key.Tag) >= len(prefix) && entry.Key.Tag[:len(prefix)] == prefix {
			continue
		}
		filtered = append(filtered, entry)
	}
	holder.SkillAllDerived = filtered
	if e.passivesDisabled || holder.IsDead {
		return
	}
	for _, slot := range skillFullSortedSkillSlots(holder) {
		passiveSk := holder.Skills[slot]
		if passiveSk == nil {
			continue
		}
		rule, ok := lookupSkillFullModifierRule(passiveSk.OverviewID)
		if !ok || rule.PassiveDerived == nil {
			continue
		}
		mods := rule.PassiveDerived(e, holder, passiveSk)
		if len(mods) == 0 {
			continue
		}
		holder.SkillAllDerived = append(holder.SkillAllDerived, SkillAllDerivedAttr{
			Key:  SkillAllDerivedKey{Owner: holder.skillFWActor, Tag: prefix + itoa32(passiveSk.OverviewID)},
			Mods: mods,
		})
	}
}

func (e *CombatEngine) skillFullRefreshAllPassiveDerivedLocked() {
	if e == nil {
		return
	}
	for _, f := range skillFullSortedFightersLocked(e.Players) {
		e.skillFullRefreshFighterDerivedLocked(f)
	}
	for _, f := range skillFullSortedFightersLocked(e.Enemies) {
		e.skillFullRefreshFighterDerivedLocked(f)
	}
	e.enemyCagePuppeteerRefreshAurasLocked()
}

func (e *CombatEngine) skillFullOnUnitDiedLocked(holder, dying *CombatFighter) {
	if e == nil || e.passivesDisabled || holder == nil || dying == nil || holder.IsDead || holder == dying {
		return
	}
	if holder.Side == dying.Side {
		if sk := skillFullFighterHoldsSkillLocked(holder, 15012402, 15012411, 15012412, 15012413, 15012414); sk != nil {
			e.t35AddCPLocked(holder, 20)
		}
	}
	e.phase3bS03OnUnitDiedLocked(holder, dying)
	e.skillFullRefreshFighterDerivedLocked(holder)
	e.enemyCagePuppeteerRefreshAurasLocked()
}

func skillFull15012414BonusAccRes(f *CombatFighter) int32 {
	if f == nil || skillFullFighterHoldsSkillLocked(f, 15012414) == nil {
		return 0
	}
	steps := f.EffectiveAtk() / 1600
	if steps <= 0 {
		return 0
	}
	if steps > 4 {
		steps = 4
	}
	return steps * 50
}

func init() {
	builtInSkillFullModifiers = map[int32]SkillFullModifierRule{
		15010814: {
			PassiveDerived: func(e *CombatEngine, holder *CombatFighter, passiveSk *CombatSkill) []AttrModifier {
				n := len(e.t42RevivableDeadAlliesLocked(holder))
				if n <= 0 {
					return nil
				}
				return []AttrModifier{{
					Enum:  config.BuffAttrSpdVary,
					Value: int32(n) * 100,
				}}
			},
		},
		15012402: skillFull150124Rule(false),
		15012411: skillFull150124Rule(false),
		15012412: skillFull150124Rule(true),
		15012413: skillFull150124Rule(true),
		15012414: skillFull150124Rule(true),
		15014703: {
			PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
				actorAtk := actor.EffectiveAtk()
				for _, t := range targets {
					if t != nil && !t.IsDead && actorAtk > t.EffectiveAtk() {
						skillFullIrresistibleDispelBuffsLocked(e, t, -1)
					}
				}
			},
			CannotCrit: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill) bool {
				return true
			},
			OverridePower: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, segSumEff float64) (float64, float64, bool) {
				rates := [6]float64{2.00, 2.10, 2.20, 2.30, 2.50, 2.80}
				idx := int(sk.SkillLevel) - 1
				if idx < 0 {
					idx = 0
				} else if idx >= len(rates) {
					idx = len(rates) - 1
				}
				extraHP := 0.0
				if hpDiff := float64(target.EffectiveMaxHP() - 25000); hpDiff > 0 {
					extraHP = math.Min(20000, hpDiff*0.80)
				}
				mul := 1.0
				if segSumEff > 0 {
					mul = 1.0 / segSumEff
				}
				return float64(actor.EffectiveAtk())*rates[idx] + extraHP, mul, true
			},
			PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, dealtDmg int32, wasCrit bool, res *SkillExecutionResult) {
				if target == nil {
					return
				}
				raw := math.Min(22500, float64(target.EffectiveMaxHP())*0.375)
				if raw <= 0 {
					return
				}
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(target.Side)) {
					if ally == nil || ally == target || ally.IsDead {
						continue
					}
					dmg := skillFullMitigatedRawDamage(raw, ally.EffectiveDef(), 0.70)
					skillFullDealBonusDamageLocked(e, actor, ally, dmg, res)
				}
			},
		},
	}
}

func skillFull150124Rule(upgradedThreshold bool) SkillFullModifierRule {
	healPcts := [6]float64{0.15, 0.20, 0.20, 0.25, 0.25, 0.30}
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup bool, ignoreDR bool) int32 {
			if e == nil || defender == nil || attacker == nil || dmg <= 0 {
				return dmg
			}
			if e.skillFull150124HitConsumed == nil {
				e.skillFull150124HitConsumed = make(map[*CombatFighter]bool)
			}
			consumed := e.skillFull150124HitConsumed[defender]
			if !consumed {
				if defender.CP < 10 {
					return dmg
				}
				defender.CP -= 10
				e.skillFull150124HitConsumed[defender] = true
			}
			if ignoreDR {
				return dmg
			}
			steps := attacker.EffectiveAtk() / 1600
			if steps <= 0 {
				return dmg
			}
			if steps > 5 {
				steps = 5
			}
			dr := float64(steps) * 0.05
			maxHP := defender.EffectiveMaxHP()
			if maxHP < 20000 {
				if upgradedThreshold {
					dr = math.Min(0.60, dr*2.4)
				} else {
					dr = math.Min(0.50, dr*2.0)
				}
			} else if upgradedThreshold && maxHP < 24000 {
				dr = math.Min(0.50, dr*2.0)
			}
			if dr <= 0 {
				return dmg
			}
			reduced := int32(math.Round(float64(dmg) * (1.0 - dr)))
			if dmg > 0 && reduced < 1 {
				reduced = 1
			}
			return reduced
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, dealtDmg int32, wasCrit bool, isGroup bool, landed bool, res *SkillExecutionResult) {
			if e == nil || defender == nil {
				return
			}
			consumed := e.skillFull150124HitConsumed != nil && e.skillFull150124HitConsumed[defender]
			if consumed {
				delete(e.skillFull150124HitConsumed, defender)
			}
			if !consumed || defender.IsDead || !landed {
				return
			}
			idx := int(passiveSk.SkillLevel) - 1
			if idx < 0 {
				idx = 0
			} else if idx >= len(healPcts) {
				idx = len(healPcts) - 1
			}
			rawHeal := int32(float64(defender.EffectiveAtk()) * healPcts[idx])
			if rawHeal > 0 {
				skillFullHealFighterLocked(e, defender, defender, rawHeal, res)
			}
			e.addProceedingLocked(defender, 0.10)
		},
	}
}
