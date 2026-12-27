package combat

import (
	"log"
	"reflect"
	"strconv"
	"strings"
)

type skillAllPartition struct {
	name   string
	lookup SkillAllRuleProvider
}

var skillAllPartitions []skillAllPartition

func init() {
	SkillAllRegisterPartition("batch_a_wave2_p2", skillAllBatchAWave2P2Lookup)
	SkillAllRegisterPartition("batch_a_phase3b", skillAllBatchAPhase3BLookup)
	SkillAllRegisterPartition("batch_b", skillAllBatchBLookup)
}

func SkillAllRegisterPartition(name string, lookup SkillAllRuleProvider) {
	for _, p := range skillAllPartitions {
		if p.name == name {
			panic("duplicate SkillAll partition: " + name)
		}
	}
	skillAllPartitions = append(skillAllPartitions, skillAllPartition{name, lookup})
}

var (
	skillAllDefaultPartitionNames []string
	skillAllDefaultPartitionPtrs  []uintptr
)

// snapshotDefaultSkillAllPartitions records the production init-registered
// SkillAll partition set so compile caching can safely bypass whenever tests
// override or register temporary closure-backed partitions.
func snapshotDefaultSkillAllPartitions() {
	skillAllDefaultPartitionNames = make([]string, len(skillAllPartitions))
	skillAllDefaultPartitionPtrs = make([]uintptr, len(skillAllPartitions))
	for i, p := range skillAllPartitions {
		skillAllDefaultPartitionNames[i] = p.name
		if p.lookup != nil {
			skillAllDefaultPartitionPtrs[i] = reflect.ValueOf(p.lookup).Pointer()
		}
	}
}

// skillAllUsingDefaultPartitions reports whether skillAllPartitions matches the
// unmodified init-registered production partition slice.
func skillAllUsingDefaultPartitions() bool {
	if len(skillAllDefaultPartitionNames) == 0 || len(skillAllPartitions) != len(skillAllDefaultPartitionNames) {
		return false
	}
	for i, p := range skillAllPartitions {
		if p.name != skillAllDefaultPartitionNames[i] {
			return false
		}
		var ptr uintptr
		if p.lookup != nil {
			ptr = reflect.ValueOf(p.lookup).Pointer()
		}
		if ptr != skillAllDefaultPartitionPtrs[i] {
			return false
		}
	}
	return true
}

func skillAllLookup(key SkillFWSkillKey, sk *CombatSkill) (SkillAllRule, bool) {
	var skCopy CombatSkill
	if sk != nil {
		skCopy = *skillFWCloneLiveSkill(sk)
	}
	var result SkillAllRule
	found := false
	ownerIsFull := false
	for _, p := range skillAllPartitions {
		if found && !ownerIsFull && strings.HasPrefix(p.name, "full_skills_20261118_") {
			continue
		}
		rule, ok := p.lookup(key, skCopy)
		if !ok {
			continue
		}
		if found {
			log.Printf("[COMBAT] WARN: duplicate SkillAll owner for %+v in partition %q (keeping first owner)", key, p.name)
			continue
		}
		result, found = rule, true
		ownerIsFull = strings.HasPrefix(p.name, "full_skills_20261118_")
	}
	return result, found
}

func writeIdentityString(b *strings.Builder, s string) {
	b.WriteString(strconv.Itoa(len(s)))
	b.WriteByte(':')
	b.WriteString(s)
	b.WriteByte(';')
}

func writeIdentityInt64(b *strings.Builder, v int64) {
	b.WriteString(strconv.FormatInt(v, 10))
	b.WriteByte(';')
}

func writeIdentityBool(b *strings.Builder, v bool) {
	if v {
		b.WriteByte('1')
	} else {
		b.WriteByte('0')
	}
	b.WriteByte(';')
}

func writeIdentitySkillKey(b *strings.Builder, k SkillFWSkillKey) {
	writeIdentityString(b, string(k.Space))
	writeIdentityInt64(b, int64(k.ID))
	writeIdentityInt64(b, int64(k.Level))
}

func writeIdentitySourceRef(b *strings.Builder, s SkillFWSourceRef) {
	writeIdentityString(b, string(s.Kind))
	writeIdentityString(b, s.Path)
	writeIdentityString(b, s.Hash)
	writeIdentityString(b, s.Version)
	writeIdentityString(b, s.ExtractionTime)
	writeIdentityString(b, s.ModifiedStatus)
	writeIdentityString(b, s.ConflictAdjudication)
	writeIdentityString(b, s.AdoptedInterpretation)
	writeIdentityString(b, string(s.State))
}

func writeIdentityCondition(b *strings.Builder, c SkillAllCondition) {
	if c.And != nil {
		b.WriteByte('1')
		b.WriteByte(';')
		writeIdentityCondition(b, *c.And)
	} else {
		b.WriteByte('0')
		b.WriteByte(';')
	}
	writeIdentitySkillKey(b, c.Skill)
	writeIdentityString(b, c.Subject)
	writeIdentityString(b, c.Kind)
	writeIdentityInt64(b, int64(c.Value))
}

func writeIdentityValue(b *strings.Builder, v SkillAllValue) {
	writeIdentityString(b, v.ResultSource)
	writeIdentityInt64(b, int64(v.AppliedState))
	writeIdentityString(b, v.Basis)
	writeIdentityInt64(b, v.Numerator)
	writeIdentityInt64(b, v.Denominator)
	writeIdentityInt64(b, v.Offset)
	writeIdentityInt64(b, v.MaxCap)
	writeIdentityInt64(b, int64(v.StateFilter))
}

// skillAllPayloadIdentity produces a deterministic, injective identity string
// covering all 46 fields of SkillAllEffect without reflection/encoding/json.
func skillAllPayloadIdentity(e *SkillAllEffect) string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.Grow(256)
	writeIdentitySkillKey(&b, e.CDSkill)
	writeIdentityString(&b, e.CDMode)
	writeIdentityInt64(&b, int64(e.TargetCount))
	writeIdentityCondition(&b, e.Candidate)
	writeIdentityString(&b, e.StateSource)
	if e.SummonSpecs == nil {
		writeIdentityInt64(&b, -1)
	} else {
		writeIdentityInt64(&b, int64(len(e.SummonSpecs)))
		for _, sp := range e.SummonSpecs {
			writeIdentityInt64(&b, int64(sp.SummonID))
			writeIdentityInt64(&b, int64(sp.PosIndex))
			writeIdentityInt64(&b, int64(sp.Replace))
		}
	}
	writeIdentitySourceRef(&b, e.SummonSource)
	writeIdentityString(&b, e.SummonCooldown)
	writeIdentityString(&b, e.TriggerClock)
	writeIdentityInt64(&b, int64(e.MaxTriggers))
	writeIdentityInt64(&b, int64(e.Cooldown))
	writeIdentitySourceRef(&b, e.Source)
	writeIdentityString(&b, e.Phase)
	writeIdentityString(&b, e.OwnerRole)
	writeIdentityString(&b, e.Event)
	writeIdentityString(&b, e.Audience)
	writeIdentityCondition(&b, e.Condition)
	writeIdentityInt64(&b, int64(e.Chance))
	writeIdentityString(&b, e.ChanceGroup)
	writeIdentityString(&b, string(e.Action))
	writeIdentityValue(&b, e.Value)
	writeIdentityInt64(&b, int64(e.StateID))
	writeIdentityInt64(&b, int64(e.Duration))
	writeIdentityInt64(&b, int64(e.Uses))
	writeIdentityBool(&b, e.SkipFirstTick)
	writeIdentityBool(&b, e.Debuff)
	writeIdentityBool(&b, e.IgnoreResistance)
	writeIdentityBool(&b, e.SameCastMultiInstance)
	writeIdentityInt64(&b, int64(e.Count))
	writeIdentitySkillKey(&b, e.AppendSkill)
	writeIdentityInt64(&b, int64(e.AppendStage))
	writeIdentityInt64(&b, int64(e.CDSlot))
	writeIdentityInt64(&b, int64(e.ReactionOverview))
	writeIdentityInt64(&b, int64(e.ReactionLevel))
	writeIdentityInt64(&b, int64(e.ReactionStage))
	writeIdentityString(&b, e.Replaces)
	writeIdentityString(&b, e.TransferFrom)
	writeIdentityString(&b, e.TransferKind)
	writeIdentityString(&b, e.StatusFilter)
	writeIdentityString(&b, e.ApplyTag)
	if e.StateChoices == nil {
		writeIdentityInt64(&b, -1)
	} else {
		writeIdentityInt64(&b, int64(len(e.StateChoices)))
		for _, sc := range e.StateChoices {
			writeIdentityInt64(&b, int64(sc))
		}
	}
	writeIdentityInt64(&b, int64(e.ChoiceCount))
	writeIdentityInt64(&b, int64(e.AttrEnum))
	writeIdentityInt64(&b, int64(e.Period))
	writeIdentityString(&b, e.DetonateKind)
	writeIdentityString(&b, e.AssistMode)
	return b.String()
}
func skillAllCompileRule(in SkillFWCompileSkillInput, rule SkillAllRule) SkillFWCompileSkillInput {
	if len(rule.Effects) == 0 || skillAllDependencies(len(rule.Effects), func(i int) *SkillAllEffect { return &rule.Effects[i] }) != "" {
		in.UnknownDomain = true
		return in
	}
	for _, authored := range rule.Effects {
		e := authored
		e.Condition = skillAllCloneCondition(authored.Condition)
		e.Candidate = skillAllCloneCondition(authored.Candidate)
		src := e.Source
		// Detailed per-target predicates are evaluated by the typed operation. The
		// compiler's unconditional gate only admits that explicit executor contract.
		rule, known := skillAllActions[e.Action]
		kind := rule.kind
		if !known {
			kind = SkillFWEffectStatus
			in.UnknownDomain = true
		}
		if skillAllValidate(e, in.Key) != "" {
			in.UnknownDomain = true
		}
		in.Sources = append(in.Sources, src)
		in.Effects = append(in.Effects, SkillFWCompileEffectInput{
			Kind: kind, Targets: SkillFWTargetSelector{Kind: SkillFWSelectorSelf, Count: 1},
			EmptyPoolPolicy: string(SkillFWEmptyPoolSkip), Condition: SkillFWCondUnconditional,
			Timing: SkillFWTimingOnCast, Chance: SkillFWChancePolicy{Permille: e.Chance},
			Payload: SkillFWPayload{All: &e}, Tags: skillFWLiveExplicitTags(), Evidence: SkillFWEvVerified,
			FieldSources: []SkillFWFieldProvenance{{Field: "SkillAll", Source: src, Tag: SkillFWTxtExplicit, Evidence: SkillFWEvVerified}},
		})
	}
	return in
}

// ownerKey is the frozen definition key supplied by the compiler. A direct
// authoring-shape probe may omit it; only the checked structural rules apply
// then, and the same-skill identity is enforced when the rule is compiled.
func skillAllValidate(e SkillAllEffect, ownerKey ...SkillFWSkillKey) string {
	if skillAllConditionCycle(&e.Condition) || skillAllConditionCycle(&e.Candidate) {
		return "condition cycle"
	}
	return skillAllValidateAcyclic(e, ownerKey...)
}

func skillAllValidateAcyclic(e SkillAllEffect, ownerKey ...SkillFWSkillKey) string {
	if (!combatSlimMeta && e.Source.Path == "") || e.Source.State != SkillFWEvVerified {
		return "missing verified per-effect source"
	}
	if e.Chance < 0 || e.Chance > 1000 {
		return "chance outside permille domain"
	}
	if e.Phase != "event" && skillAllPhaseIndex(e.Phase) < 0 {
		return "unknown phase"
	}
	if e.Phase == "event" {
		switch e.OwnerRole {
		case "actor", "target", "actor-ally", "target-ally", "actor-enemy", "target-enemy", "actor-other-ally", "target-other-ally", "any":
		default:
			return "missing event owner relation"
		}
		switch e.Event {
		case "hit", "after-cast", "turn-end", "turn-start", "battle-start", "wave-start", "death":
		default:
			return "unknown event"
		}
	} else if e.Event != "" {
		return "event requires event phase"
	}
	switch e.Audience {
	case "primary", "self", "selected", "allies", "other-allies", "enemies", "other-enemies", "lowest-spd-enemy", "lowest-hp-ally", "lowest-hp-other-ally", "highest-atk-ally", "highest-atk-other-ally", "highest-hp-ally", "lowest-hp-enemy", "highest-atk-enemy", "debuffed-allies", "most-debuffed-ally", "event-actor", "event-target", "random-allies", "random-other-allies", "random-enemies":
	default:
		return "unknown audience"
	}
	if why := skillAllValidateChain(&e.Condition, ownerKey...); why != "" {
		return why
	}
	if e.Candidate != (SkillAllCondition{}) {
		if why := skillAllValidateChain(&e.Candidate, ownerKey...); why != "" {
			return why
		}
	}
	if e.ChanceGroup != "" && (e.Action != SkillFWOpApplyStatus || e.Event != "" || e.Phase != "after-state") {
		return "shared chance applies to active after-state status effects"
	}
	if e.TargetCount < 0 || (e.Audience == "random-allies" || e.Audience == "random-other-allies" || e.Audience == "random-enemies") && e.TargetCount <= 0 {
		return "missing exact random target count"
	}
	if e.MaxTriggers < 0 || e.Cooldown < 0 || e.Period < 0 {
		return "invalid trigger limit"
	}
	if e.Period > 0 && e.Cooldown > 0 {
		return "period and cooldown are separate clocks"
	}
	if e.MaxTriggers > 0 || e.Cooldown > 0 || e.Period > 0 {
		switch e.TriggerClock {
		case "action-turn", "owner-turn", "owner-turn-start", "owner-turn-end", "round", "wave", "battle", "global-turn-end", "field-turn-end", "opponent-turn-end":
		default:
			return "missing explicit trigger clock"
		}
	}
	if e.Period > 0 && e.Period > 1000 {
		return "period outside engine clock domain"
	}
	if e.ApplyTag != "" && e.Action != SkillFWOpApplyStatus && e.Action != SkillFWOpRemoveStatus && e.Action != SkillFWOpDeriveAttr && e.Action != SkillFWOpClearDerived {
		return "apply tag has no consuming action"
	}
	switch e.Action {
	case SkillFWOpExtraTurn:
		if e.Count <= 0 {
			return "missing extra turn count"
		}
	case SkillFWOpRemoveStatus:
		if e.Count == 0 || e.Count < -1 {
			return "missing exact status removal"
		}
		switch e.StateSource {
		case "any", "self", "event-actor":
			if e.StateID <= 0 {
				return "missing exact status removal"
			}
		case "tagged", "tagged-holder":
			// Exact-source removal: the tag alone is the identity, so StateID stays
			// optional. Nothing else about the instance is guessed.
			if e.ApplyTag == "" {
				return "missing exact status removal tag"
			}
		default:
			return "missing status source scope"
		}
	case SkillFWOpSummon:
		if len(e.SummonSpecs) == 0 || (!combatSlimMeta && e.SummonSource.Path == "") || e.SummonSource.State != SkillFWEvVerified {
			return "missing exact summon grant"
		}
		if e.SummonCooldown != "config" && e.SummonCooldown != "ready" {
			return "missing summon cooldown policy"
		}
		for _, sp := range e.SummonSpecs {
			if sp.SummonID <= 0 || sp.PosIndex <= 0 {
				return "invalid summon grant"
			}
		}
	case SkillFWOpCD:
		if e.CDMode != "" && e.CDMode != "adjust" && e.CDMode != "reset" {
			return "unknown CD mode"
		}
		if e.CDSkill != (SkillFWSkillKey{}) && (!skillAllReferenceKey(e.CDSkill) || (e.Audience == "self" && len(ownerKey) > 0 && e.CDSkill.Space != ownerKey[0].Space)) {
			return "invalid named CD skill"
		}
		if e.CDMode != "reset" && (e.Value.Denominator <= 0 || e.Value.Basis != "flat") {
			return "CD adjustment requires flat amount"
		}
	case SkillFWOpDamage, SkillFWOpHeal, SkillFWOpShield, SkillFWOpGauge, SkillFWOpResource:
		if e.Value.Basis == "applied-count" && e.Value.ResultSource == "" && e.Value.AppliedState <= 0 {
			return "missing exact result source"
		}
		if e.Value.Denominator <= 0 {
			return "missing numeric denominator"
		}
		switch e.Value.Basis {
		case "flat", "actor-atk", "actor-def", "actor-maxhp", "actor-hp", "actor-losthp", "actor-speed", "actor-current-cp", "target-maxhp", "target-hp", "target-losthp", "target-crit", "recipient-maxhp", "recipient-hp", "recipient-losthp", "event-damage", "applied-count", "self-buff-count", "self-debuff-count", "self-state-count", "target-buff-count", "target-debuff-count", "target-state-count", "ally-alive-count", "other-ally-alive-count", "enemy-alive-count", "knockback-landed-count":
		default:
			return "unknown value basis"
		}
		if e.Value.MaxCap < 0 {
			return "negative value max cap"
		}
	case SkillFWOpExtendStatus, SkillFWOpShortenStatus:
		switch e.StatusFilter {
		case "buff", "debuff", "any":
		case "state":
			if e.StateID <= 0 {
				return "missing exact status duration state"
			}
		default:
			return "missing status duration filter"
		}
		if e.Count < -1 {
			return "invalid status duration shift count"
		}
		if e.Value.Basis != "flat" || e.Value.Denominator <= 0 || e.Value.Numerator/e.Value.Denominator+e.Value.Offset <= 0 {
			return "status duration shift requires positive flat turns"
		}
	case SkillFWOpDetonate:
		switch e.DetonateKind {
		case "shock", "burn", "corrosion", "any":
		default:
			return "missing or unknown detonate kind"
		}
		if e.Count == 0 || e.Count < -1 {
			return "invalid detonate count"
		}
		if e.Value.Basis != "flat" || e.Value.Denominator <= 0 || e.Value.Numerator <= 0 {
			return "detonate factor requires positive permille flat value"
		}
	case SkillFWOpAllyAssist:
		switch e.AssistMode {
		case "random", "t125-random":
		default:
			return "missing or unknown ally assist mode"
		}
	case SkillFWOpApplyStatus:
		if e.ChoiceCount < 0 {
			return "invalid status choice count"
		}
		if len(e.StateChoices) > 0 {
			if e.StateID != 0 {
				return "status choice must not also name one state"
			}
			if len(e.StateChoices) < 2 || len(e.StateChoices) > 64 {
				return "status choice needs two to sixty-four candidates"
			}
			if int(e.ChoiceCount) > len(e.StateChoices) {
				return "status choice count exceeds candidates"
			}
			seen := make(map[int32]bool, len(e.StateChoices))
			for _, id := range e.StateChoices {
				if id <= 0 || seen[id] {
					return "invalid status choice candidate"
				}
				seen[id] = true
			}
			if e.Duration < 0 || e.Uses < 0 {
				return "invalid explicit status lifetime"
			}
			break
		}
		if e.StateID <= 0 || e.Duration < 0 || e.Uses < 0 {
			return "invalid explicit status lifetime"
		}
	case SkillFWOpDispel, SkillFWOpCleanse:
		if e.Count == 0 || e.Count < -1 {
			return "missing dispel count"
		}
	case SkillFWOpTransferStatus:
		switch e.TransferFrom {
		case "self", "primary", "event-actor", "event-target":
		default:
			return "missing exact transfer holder"
		}
		switch e.TransferKind {
		case "buff", "debuff", "any":
		case "state":
			if e.StateID <= 0 {
				return "missing exact transfer state"
			}
		default:
			return "missing exact transfer class"
		}
		if e.Count == 0 || e.Count < -1 {
			return "missing transfer count"
		}
	case SkillFWOpDeriveAttr, SkillFWOpClearDerived:
		if e.ApplyTag == "" {
			return "missing exact derived source tag"
		}
		if e.AttrEnum != 0 && e.Action == SkillFWOpClearDerived {
			return "clear does not name a derived attribute"
		}
		if e.Action == SkillFWOpDeriveAttr && (e.AttrEnum == 0 || e.Value.Denominator <= 0 || e.Value.Basis == "applied-count") {
			return "missing exact derived attribute"
		}
	case SkillFWOpAppendCast:
		if !skillAllReferenceKey(e.AppendSkill) {
			return "missing exact append skill identity"
		}
		if len(ownerKey) > 0 && e.AppendSkill != ownerKey[0] {
			return "append skill must be the frozen same-skill identity"
		}
		// This batch only proves the one-time same-skill append (原文「1次」).
		// A larger Count must not pass validation while the executor runs once.
		if e.Count != 1 {
			return "unsupported append count (only exactly 1 is proven)"
		}
		// Only the ADDITION bucket has the client-side evidence for this rule;
		// stages 2..3 would need their own exact path/semantics and stay refused.
		if e.AppendStage != 4 {
			return "unsupported append stage (only ADDITION=4 is proven)"
		}
	case SkillFWOpReaction:
		if e.ReactionOverview <= 0 || e.ReactionLevel <= 0 || e.ReactionStage < 2 || e.ReactionStage > 4 {
			return "missing named reaction identity"
		}
	default:
		return "unsupported typed action"
	}
	return ""
}

// Named actions resolve held combat skills, never a state, presentation,
// or other non-skill key. The offline catalog checks the upper level bound.
func skillAllReferenceKey(k SkillFWSkillKey) bool {
	return (k.Space == SkillFWSpaceSkillOverview || k.Space == SkillFWSpaceEnemy) && k.ID > 0 && k.Level > 0
}

// Call only after checking both linked lists for cycles. A non-empty
// candidate with an empty head must not hide an invalid tail.
func skillAllValidateChain(head *SkillAllCondition, ownerKey ...SkillFWSkillKey) string {
	for c := head; c != nil; c = c.And {
		switch c.Subject {
		case "selected", "self", "target", "event-actor", "event-target":
		default:
			return "missing condition subject"
		}
		switch c.Kind {
		case "has-corrosion-stacks", "enemy-any-corrosion-stacks":
			if c.Value <= 0 {
				return "corrosion condition requires a positive stack count"
			}
		case "always", "not-self", "hp-below", "hp-at-most", "hp-above", "hp-at-least", "hp-equals-points", "cp-at-least", "cp-below", "has-state", "lacks-state", "landed", "critical", "deflected", "not-critical", "not-deflected-or-dodged", "damage-positive", "enemy-damage-positive", "normal-action", "extra-action", "basic-attack", "normal-group-attack", "non-basic-attack", "aoe-attack", "single-extra-or-reaction", "has-buff", "has-debuff", "has-any-gain", "lacks-any-gain", "lacks-debuff", "lacks-buff", "lacks-shield", "has-immortal", "has-shield", "has-influence", "has-state-influence", "has-frozen-5", "target-debuff-count-at-least", "self-buff-count-at-least", "self-debuff-count-at-least", "target-buff-count-at-least", "attack", "design-single", "direct-kill", "hp-positive", "hp-before-below", "speed-below", "applied-state", "cd-ready", "cd-on-cooldown", "ally-has-buff", "ally-has-debuff", "other-ally-has-debuff", "enemy-any-has-debuff", "enemy-any-debuff-count-at-least", "ally-has-state", "other-ally-has-state", "ally-has-influence", "ally-all-have-influence", "ally-all-lack-debuff", "enemy-any-has-state", "enemy-none-has-state", "enemy-all-have-state", "enemy-any-has-influence", "enemy-all-have-influence", "rank-at-least", "target-is-boss", "lacks-influence", "other-ally-alive-count-at-least", "other-ally-alive-count-below", "knockback-landed-at-least":
		default:
			return "unknown condition"
		}
		if c.Kind == "cd-ready" || c.Kind == "cd-on-cooldown" {
			if !skillAllReferenceKey(c.Skill) || (c.Subject == "self" && len(ownerKey) > 0 && c.Skill.Space != ownerKey[0].Space) {
				return "invalid named condition skill"
			}
		}

	}
	return ""
}
