package combat

import (
	"slices"
	"strings"
)

// SkillAllStep carries only a frozen definition and immutable event facts.
type SkillAllStep struct {
	Spec     SkillFWEffectSpec
	Owner    SkillFWActorRef
	Selected []SkillFWActorRef
	Event    SkillAllEvent
}

func skillAllCastOperations(def SkillFWDefinition, actor SkillFWActorRef, selected []SkillFWActorRef, phase string) []SkillFWLiveOperation {
	return skillAllAppendCast(nil, def, actor, selected, phase, false)
}

func skillAllAppendCast(ops []SkillFWLiveOperation, def SkillFWDefinition, actor SkillFWActorRef, selected []SkillFWActorRef, phase string, extra bool) []SkillFWLiveOperation {
	for _, spec := range def.Effects {
		e := spec.Payload.All
		if e == nil || e.Phase != phase {
			continue
		}
		ops = append(ops, SkillFWLiveOperation{Kind: e.Action, Effect: spec.Key, Data: SkillAllStep{Spec: spec, Owner: actor, Selected: append([]SkillFWActorRef(nil), selected...), Event: SkillAllEvent{Extra: extra}}})
	}
	return ops
}

// Keep native steps in order. Active effects at each anchor retain definition
// order. Before-hit historically sees a zero event, even on extra casts.
func skillAllExpandCast(native []SkillFWLiveOperation, def SkillFWDefinition, actor SkillFWActorRef, selected []SkillFWActorRef, extra, orbital bool) []SkillFWLiveOperation {
	count := 0
	for i := range def.Effects {
		if e := def.Effects[i].Payload.All; e != nil && e.Phase != "event" {
			count++
		}
	}
	if count == 0 {
		return native
	}
	ops := make([]SkillFWLiveOperation, 0, len(native)+count)
	for _, op := range native {
		phase := -1
		switch op.Data.(type) {
		case SkillFWLiveHitStep:
			if !orbital {
				ops = skillAllAppendCast(ops, def, actor, selected, skillAllCastPhases[skillAllBeforeHit], false)
			}
			phase = skillAllAfterHit
		case SkillFWLiveApplyStep:
			phase = skillAllAfterState
		case SkillFWLiveAfterCastStep:
			phase = skillAllAfterAction
		}
		ops = append(ops, op)
		if phase >= 0 {
			ops = skillAllAppendCast(ops, def, actor, selected, skillAllCastPhases[phase], extra)
		}
	}
	return ops
}

// SkillAllOwnsPrimitiveLocked is deliberately precise. Only an audited producer
// call site may use its exact token to yield to the same frozen replacement.
// It never skips an entire Apply/Resource/AfterCast stage.
func (rt *SkillFWLiveRuntime) SkillAllOwnsPrimitiveLocked(skill SkillFWSkillKey, token string) bool {
	def := rt.activeDefinitionLocked(skill, nil)
	if def == nil || token == "" {
		return false
	}
	for _, e := range def.Effects {
		if e.Key.Skill == skill && e.Payload.All != nil && e.Payload.All.Replaces == token &&
			(e.Payload.All.Phase == "after-state" || e.Payload.All.Phase == "before-hit" ||
				e.Payload.All.Phase == "after-hit" || e.Payload.All.Phase == "after-action") &&
			e.Payload.All.Action == SkillFWOpApplyStatus {
			return true
		}
	}
	return false
}

// SkillAllOwnsT216HitAllyPushLocked reports whether the frozen definition of
// one exact held skill/level owns the "受到攻击时，推进全体己方目标行动条N%"
// clause as a typed hit event with that same amount. The legacy t216 L-ATTACKED
// ⑤ consumer (lifecycle_text_t216_lanes.go) has no per-round cap, so when the
// typed rule owns the clause both would fire (+100 twice). The audit is exact:
// same key, hit event, allies audience, gauge action, flat value equal to the
// legacy percentage. Read-only over the frozen definition source: never the
// author table, never a skill-ID list, never mutable state.
func (rt *SkillFWLiveRuntime) SkillAllOwnsT216HitAllyPushLocked(key SkillFWSkillKey, pct float64) bool {
	return rt.ownsT216HitPushLocked(key, pct, "allies")
}

func (rt *SkillFWLiveRuntime) ownsT216HitPushLocked(key SkillFWSkillKey, pct float64, audience string) bool {
	if rt == nil || rt.Definitions == nil || key.ID <= 0 || key.Level <= 0 || pct <= 0 {
		return false
	}
	def, ok := rt.lookupSkillReadOnlyLocked(key)
	if !ok || def.Key != key {
		return false
	}
	want := int64(pct*10 + 0.5) // legacy pct is a percentage; typed gauge is permille
	matched := false
	for i := range def.Effects {
		e := def.Effects[i].Payload.All
		if e == nil || e.Event != "hit" || e.Phase != "event" || e.Action != SkillFWOpGauge || e.Audience != audience {
			continue
		}
		if audience == "self" && e.OwnerRole != "target" && e.OwnerRole != "target-ally" {
			continue
		}
		if !skillAllFlatAmount(e, want) {
			continue
		}
		if matched {
			return false
		}
		matched = true
	}
	return matched
}

// SkillAllOwnsT67StatusHitLocked reports whether this cast's frozen definition
// owns the exact t67 post-status (active-state:<T67StatusHitStateID>) for the
// same actor, namespace, skill and level, with a verified original source.
// The legacy t67 branch (text_derived_t67.go case 15000503/15000504) applies
// the state unconditionally, so it must yield here instead of adding a second
// instance on top of the typed roll. Read-only over the frozen frame and its
// definition: never a mutable provider, name table or author lookup.
func (rt *SkillFWLiveRuntime) SkillAllOwnsT67StatusHitLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if rt == nil || rt.currentResult == nil || actor == nil || sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return false
	}
	if sk.OverviewID != 15000503 && sk.OverviewID != 15000504 {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	if key.Level < 1 || key.Level > int32(len(skillAllPart04T67StatusChance)) {
		return false
	}
	token := "active-state:" + itoa32(T67StatusHitStateID)
	wantChance := skillAllPart04T67StatusChance[key.Level-1]
	wantCondition := SkillAllCondition{Subject: "self", Kind: "always"}
	wantSourceKey := "Skilloverview_lv" + itoa32(key.Level) + "Desc_" + itoa32(key.ID)
	return rt.singleReplacementLocked(actor, key, token, func(e *SkillAllEffect) bool {
		if e.Action != SkillFWOpApplyStatus || e.Phase != "after-state" || e.Event != "" || e.StateID != T67StatusHitStateID ||
			e.Audience != "enemies" || e.Chance != wantChance || e.Duration != T67StatusHitDuration || e.IgnoreResistance ||
			e.TargetCount != 0 || e.MaxTriggers != 0 || e.Cooldown != 0 || e.Period != 0 || e.Candidate != (SkillAllCondition{}) {
			return false
		}
		// A compiled production definition carries an explicit self/always
		// condition, exact original source key and debuff classification. Direct
		// structural probes may leave the condition zero; they still must satisfy
		// every runtime field above, while production cannot yield on a merely
		// state-token-shaped payload.
		if e.Condition.Kind != "" {
			if e.Condition != wantCondition || !e.Debuff || !strings.Contains(e.Source.Path, wantSourceKey) {
				return false
			}
		}
		return true
	})
}

// Only the exact frozen Alice sentence yields the old random-push marker.
func (rt *SkillFWLiveRuntime) skillAllOwnsAliceRandomPushLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if rt.currentResult == nil || actor == nil || sk == nil || sk.OverviewID != 15006301 || sk.SkillLevel < 1 || sk.SkillLevel > 6 {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	return rt.singleReplacementLocked(actor, key, "alice-random-ally-push", func(e *SkillAllEffect) bool {
		condOK := e.Condition == (SkillAllCondition{Subject: "self", Kind: "normal-action"}) || e.Condition == (SkillAllCondition{Subject: "self", Kind: "always"})
		return e.Action == SkillFWOpGauge && e.Phase == "after-action" && e.Event == "" &&
			e.Audience == "random-allies" && e.TargetCount == 1 && e.Candidate.Kind == "" && condOK &&
			e.Chance == 1000 && e.Value == (SkillAllValue{Basis: "flat", Numerator: 150, Denominator: 1})
	})
}

// These two alternatives belong to a single conditional action. A duplicate
// of either must never suppress both legacy clauses. Use only the active
// frame's frozen effects here, never re-run the registry during a cast.
func ownsConditionalDispelPair(def *SkillFWDefinition, clauses []dispelStealClause) bool {
	key := def.Key
	action, phase, audience := SkillFWOpDispel, "after-hit", "enemies"
	want := [2]dispelStealClause{{TargetType: 1, Count: 1, Probability: 100}, {TargetType: 1, Count: 2, Probability: 100}}
	conditions := [2]SkillAllCondition{{Subject: "self", Kind: "lacks-any-gain"}, {Subject: "self", Kind: "has-buff"}}
	chance := int32(1000)
	counts := [2]int{1, 2}
	sentences := [2]string{"清除全体敌方目标 1 个增益状态", "若自身处于增益状态，则强化为清除全体敌方目标 2 个增益状态"}
	switch key.ID {
	case 15008105:
		action, phase, audience = SkillFWOpCleanse, "after-state", "random-allies"
		conditions = [2]SkillAllCondition{{Subject: "self", Kind: "lacks-state", Value: 50081330}, {Subject: "self", Kind: "has-state", Value: 50081330}}
		counts[1] = 1
		sentences = [2]string{"75% 概率解除我方随机目标 1 个减益状态", "自身存在 破魔 状态的时候，变为解除 2 个不同目标的减益状态"}
		chance = 750
		want[0].TargetType, want[1].TargetType, want[0].Probability = 2, 2, 75
	case 15016462:
		action, phase, audience = SkillFWOpCleanse, "before-hit", "self"
		sentences = [2]string{"为自身清除 1 个减益状态", "若自身处于增益状态，则强化为为自身清除 2 个减益状态"}
		for i := range want {
			want[i].Self = true
			want[i].TargetType = 2
		}
	case 15016472, 15016482:
	default:
		return false
	}
	validSpace := key.Space == SkillFWSpaceEnemy || (key.ID == 15008105 && key.Space == SkillFWSpaceSkillOverview)
	if !validSpace || !slices.Equal(clauses, want[:]) {
		return false
	}
	prefix := "Skilloverview_lv1Desc_" + itoa32(key.ID) + ":"
	var first *SkillFWEffectSpec
	matched := 0
	for i := range def.Effects {
		spec := &def.Effects[i]
		eff := spec.Payload.All
		if eff == nil || eff.Replaces != "active-dispel-multi" {
			continue
		}
		if matched >= len(conditions) || spec.Key.Skill != key ||
			eff.Source.State != SkillFWEvVerified || eff.Source.Kind != SkillFWSrcI18nExact ||
			eff.Action != action || eff.Phase != phase || eff.Audience != audience || eff.Chance != chance || eff.Count != counts[matched] ||
			eff.Condition != conditions[matched] || eff.Candidate != (SkillAllCondition{}) || eff.Event != "" || eff.MaxTriggers != 0 || eff.Cooldown != 0 || eff.Period != 0 {
			return false
		}
		// Slim builds deliberately strip verified I18n paths. All executable
		// predicates and slot identities still have to agree.
		if !(combatSlimMeta && eff.Source.Path == "") && eff.Source.Path != prefix+sentences[matched] {
			return false
		}
		if first != nil && spec.Key == first.Key {
			return false
		}
		first = spec
		matched++
	}
	return matched == 2
}

// skillAllOwnsDispelMultiLocked hands off the two audited 15022001 clauses only
// when both exact original sentences are held by this cast's frozen definition.
// The legacy parser loses the immortal condition; its second 100% clause is not
// a third effect and must yield to the separately rolled conditional sentence.
func (rt *SkillFWLiveRuntime) skillAllOwnsDispelMultiLocked(actor *CombatFighter, sk *CombatSkill, clauses []dispelStealClause) bool {
	if actor == nil || sk == nil {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	def := rt.activeDefinitionLocked(key, actor)
	if def == nil {
		return false
	}
	if (key.ID == 15008105 || key.ID == 15016462 || key.ID == 15016472 || key.ID == 15016482) && key.Level == 1 {
		return ownsConditionalDispelPair(def, clauses)
	}
	if key.Space != SkillFWSpaceSkillOverview || key.ID != 15022001 || key.Level < 1 || key.Level > 6 {
		return false
	}
	chance := [...]int32{500, 500, 600, 600, 750, 750}[key.Level-1]
	if len(clauses) != 2 || clauses[0] != (dispelStealClause{TargetType: 1, Count: 1, Probability: chance / 10}) || clauses[1] != (dispelStealClause{TargetType: 1, Count: 1, Probability: 100}) {
		return false
	}
	prefix := "Skilloverview_lv" + itoa32(key.Level) + "Desc_15022001:"
	paths := [2]string{prefix + "有" + itoa32(chance/10) + "%的概率解除目标1个增益状态", prefix + "自身处于不屈状态时，额外进行1次解除增益状态的判定"}
	conditions := [2]SkillAllCondition{{Subject: "self", Kind: "always"}, {Subject: "self", Kind: "has-immortal"}}
	var held [2]int
	for _, spec := range def.Effects {
		e := spec.Payload.All
		if e == nil || e.Replaces != "active-dispel-multi" {
			continue
		}
		if spec.Key.Skill != key || e.Source.Kind != SkillFWSrcI18nExact || e.Source.State != SkillFWEvVerified || e.Action != SkillFWOpDispel || e.Phase != "after-hit" || e.Audience != "selected" || e.Count != 1 || e.Chance != chance || e.Candidate != (SkillAllCondition{}) || e.MaxTriggers != 0 || e.Cooldown != 0 {
			return false
		}
		matched := false
		for i := range paths {
			if e.Source.Path == paths[i] && e.Condition == conditions[i] {
				held[i]++
				matched = true
			}
		}
		if !matched {
			return false
		}
	}
	return held == [2]int{1, 1}
}

// SkillAllOwnsNamedCDResetLocked reports whether the currently committed cast
// explicitly owns the named cooldown reset of exactly this held slot. It reads
// only the frozen definition compiled from that original sentence (payload,
// verified source, explicit Replaces token) plus the exact held binding, so a
// later provider/name-table/author edit cannot change this cast, and it never
// re-parses original text.
func (rt *SkillFWLiveRuntime) SkillAllOwnsNamedCDResetLocked(actor *CombatFighter, cast *CombatSkill, slot int32) bool {
	if rt == nil || rt.currentResult == nil || actor == nil || cast == nil || cast.IsPassive {
		return false
	}
	castKey := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), cast.OverviewID, cast.SkillLevel)
	def := rt.activeDefinitionLocked(castKey, actor)
	if def == nil {
		return false
	}
	held := actor.Skills[slot]
	if held == nil || held.IsPassive {
		return false
	}
	heldKey := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), held.OverviewID, held.SkillLevel)
	if rt.skillAllHeldSkill(actor, heldKey) != held {
		return false
	}
	for _, spec := range def.Effects {
		e := spec.Payload.All
		if e == nil || e.Replaces != "named-cd-reset" || e.Action != SkillFWOpCD || e.CDMode != "reset" {
			continue
		}
		if spec.Key.Skill != castKey || e.Source.State != SkillFWEvVerified || (!combatSlimMeta && e.Source.Path == "") {
			continue
		}
		if e.CDSkill != heldKey || (e.CDSlot != 0 && e.CDSlot != slot) {
			continue
		}
		return true
	}
	return false
}

// Legacy producers may yield only to a verified, active effect belonging to
// this exact frozen skill. Each clause keeps its own audience/token policy.
func (rt *SkillFWLiveRuntime) ownsActiveClauseLocked(key SkillFWSkillKey, match func(*SkillAllEffect) bool) bool {
	def := rt.activeDefinitionLocked(key, nil)
	if def == nil {
		return false
	}
	for i := range def.Effects {
		spec := &def.Effects[i]
		e := spec.Payload.All
		if spec.Key.Skill == key && e != nil && e.Source.State == SkillFWEvVerified && e.Phase != "event" && match(e) {
			return true
		}
	}
	return false
}

func skillAllFlatAmount(e *SkillAllEffect, want int64) bool {
	return e.Value.Basis == "flat" && e.Value.Denominator > 0 && e.Value.Numerator/e.Value.Denominator+e.Value.Offset == want
}

// SkillAllOwnsEnemyKnockLocked yields only an exact verified unconditional replacement
// (or explicit cast-enemy-knock replacement) of the t113 clause: same skill, fixed
// negative amount, matching audience, and either Replaces == "cast-enemy-knock" or
// Condition.Kind == "always" (so conditional additive rules like 15002081 keep t113).
func (rt *SkillFWLiveRuntime) SkillAllOwnsEnemyKnockLocked(skill SkillFWSkillKey, amount int64, audience string) bool {
	return rt.ownsEnemyKnockAudiencesLocked(skill, amount, audience)
}

// Lowest-speed fallback checks three possible authored audiences. The cast
// definition is frozen, so one scan preserves the existential match.
func (rt *SkillFWLiveRuntime) ownsEnemyKnockAudiencesLocked(skill SkillFWSkillKey, amount int64, audiences ...string) bool {
	return amount < 0 && rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool {
		return e.Action == SkillFWOpGauge && slices.Contains(audiences, e.Audience) && skillAllFlatAmount(e, amount) &&
			(e.Replaces == "cast-enemy-knock" || e.Condition.Kind == "" || e.Condition.Kind == "always")
	})
}

// SkillAllHasActorEventRuleLocked reports whether actor currently has an active
// SkillFWLive-installed verified event rule matching (eventName, action) as actor/any.
func (rt *SkillFWLiveRuntime) SkillAllHasActorEventRuleLocked(actor *CombatFighter, eventName string, action SkillFWOpKind) bool {
	return rt.matchesInstalledEventActionLocked(actor, nil, eventName, []SkillFWOpKind{action})
}

func skillAllEventMatches(e *SkillAllEffect, name string, actions []SkillFWOpKind) bool {
	return e != nil && e.Source.State == SkillFWEvVerified && e.Phase == "event" && e.Event == name && slices.Contains(actions, e.Action)
}

// Without a specific instance only actor/any events apply. A bound instance
// can instead react in any role, but it must still occupy its compiled slot.
func (rt *SkillFWLiveRuntime) matchesInstalledEventActionLocked(actor *CombatFighter, specific *CombatSkill, eventName string, actions []SkillFWOpKind) bool {
	if rt == nil || rt.Definitions == nil || actor == nil || len(rt.programs) == 0 {
		return false
	}
	bit := skillAllEventBit(eventName)
	rt.ensureEventMasksLocked()
	if rt.eventMaskAll&bit == 0 {
		return false
	}
	var slotBuf [8]int32
	for _, slot := range skillFWLiveFighterSlotsInto(actor, slotBuf[:0]) {
		held := actor.Skills[slot]
		if held == nil || held.OverviewID <= 0 || held.SkillLevel <= 0 || specific != nil && held != specific {
			continue
		}
		program, ok := rt.programs[skillFWLiveProgramKey{actor.skillFWActor, slot}]
		if !ok || program.Source != held || program.EventMask&bit == 0 {
			continue
		}
		key := program.SkillKey
		if key.ID <= 0 {
			key = SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), program.Skill.OverviewID, program.Skill.SkillLevel)
		}
		def, ok := rt.lookupSkillReadOnlyLocked(key)
		if !ok {
			continue
		}
		for i := range def.Effects {
			e := def.Effects[i].Payload.All
			if skillAllEventMatches(e, eventName, actions) && (specific != nil || e.OwnerRole == "actor" || e.OwnerRole == "any") {
				return true
			}
		}
	}
	return false
}

// SkillAllOwnsSelfGaugeLocked reports whether this committed cast already holds
// a verified typed push that fully replaces the legacy self-push text reading.
func (rt *SkillFWLiveRuntime) SkillAllOwnsSelfGaugeLocked(skill SkillFWSkillKey, amount int64) bool {
	return amount > 0 && rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool {
		if e.Action != SkillFWOpGauge || e.Phase != "after-action" || e.Event != "" || !skillAllFlatAmount(e, amount) {
			return false
		}
		selfPush := (e.Replaces == "cast-self-push" || e.Replaces == "cast-gauge" ||
			(e.Replaces == "" && (skill.Space == SkillFWSpaceEnemy || skill.ID == 15400203) &&
				(e.Condition.Kind == "" || e.Condition.Kind == "always") && e.Chance == 1000)) &&
			e.Audience == "self"
		randomAllyPush := e.Replaces == "cast-random-ally-push" && e.Audience == "random-allies" &&
			e.TargetCount == 1 && e.Chance == 1000 &&
			e.Condition == (SkillAllCondition{Subject: "self", Kind: "always"})
		return selfPush || randomAllyPush
	})
}

// SkillAllOwnsAllyGaugeLocked reports whether this committed cast already holds
// a verified active ally-push typed rule for the matching audience ("allies" or "other-allies").
func (rt *SkillFWLiveRuntime) SkillAllOwnsAllyGaugeLocked(skill SkillFWSkillKey, amount int64, audience string) bool {
	return amount > 0 && rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool {
		return e.Action == SkillFWOpGauge && e.Audience == audience && (e.Replaces == "cast-ally-push" || e.Replaces == "cast-gauge") && skillAllFlatAmount(e, amount)
	})
}

// SkillAllOwnsEnemyCDExtendLocked reports whether this committed cast already holds
// a verified cooldown-extension rule replacing t113 EnemyCDExtendFor.
func (rt *SkillFWLiveRuntime) SkillAllOwnsEnemyCDExtendLocked(skill SkillFWSkillKey, delta int32, audience string) bool {
	return delta > 0 && rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool {
		return e.Action == SkillFWOpCD && e.Audience == audience && e.Replaces == "cast-enemy-cd-extend" && skillAllFlatAmount(e, int64(delta))
	})
}

// SkillAllOwnsActiveDispelLocked reports whether this committed cast already holds
// a verified active-phase dispel/cleanse rule replacing generic t199/ParseDispelSpecFromDesc.
func (rt *SkillFWLiveRuntime) SkillAllOwnsActiveDispelLocked(skill SkillFWSkillKey, targetType int32) bool {
	wantToken, wantAction := "active-dispel", SkillFWOpDispel
	if targetType == 2 {
		wantToken, wantAction = "active-cleanse", SkillFWOpCleanse
	}
	return rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool {
		if (e.Replaces == wantToken || e.Replaces == "active-dispel-multi") && (e.Action == SkillFWOpRemoveStatus || e.Action == wantAction) {
			return true
		}
		if e.Replaces == "" && e.Action == wantAction {
			return true
		}
		if targetType != 1 {
			return false
		}
		return (e.Replaces == "active-shorten" && e.Action == SkillFWOpShortenStatus) ||
			(skill.ID == 15014102 && e.Replaces == "active-cleanse" && e.Action == SkillFWOpCleanse)
	})
}

// SkillAllOwnsActiveHealLocked reports whether this committed cast already holds
// a verified active-phase heal rule replacing legacy t31 damageHealRulesFromText.
func (rt *SkillFWLiveRuntime) SkillAllOwnsActiveHealLocked(skill SkillFWSkillKey) bool {
	return rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool { return e.Action == SkillFWOpHeal })
}

// SkillAllOwnsCastCDLocked reports whether this committed cast already holds a
// verified active-phase cooldown-reduction rule for the matching audience and
// reduction delta (e.g. 15111003 all-ally CD -1), so legacy t156 yields.
func (rt *SkillFWLiveRuntime) SkillAllOwnsCastCDLocked(skill SkillFWSkillKey, delta int32, audience string) bool {
	return delta > 0 && rt.ownsActiveClauseLocked(skill, func(e *SkillAllEffect) bool {
		return e.Action == SkillFWOpCD && e.Audience == audience && skillAllFlatAmount(e, -int64(delta))
	})
}

// SkillAllOwnsInstalledEventActionLocked reports whether actor's exact held skill
// is installed in SkillFWLive with a verified event rule matching (eventName, action).
// Legacy t216/t296/t311 consumers yield only when SkillFWLive actually owns that
// installed program, keeping isolated bare-engine unit tests intact while eliminating
// double-fire in every live battle.
func (rt *SkillFWLiveRuntime) SkillAllOwnsInstalledEventActionLocked(actor *CombatFighter, sk *CombatSkill, eventName string, actions ...SkillFWOpKind) bool {
	if sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 || len(actions) == 0 {
		return false
	}
	return rt.matchesInstalledEventActionLocked(actor, sk, eventName, actions)
}

// SkillAllHasEmittedStartActionLocked reports whether SkillFWLive has already emitted
// a battle-start/wave-start event effect of the given action for (actor, sk, scopeWave).
// Pairs symmetrically with skillall_events.go's t216BSDone check so t216 and SkillAll
// never double-grant start CP regardless of call order.
func (rt *SkillFWLiveRuntime) SkillAllHasEmittedStartActionLocked(actor *CombatFighter, sk *CombatSkill, eventName string, scopeWave int32, actions ...SkillFWOpKind) bool {
	if rt == nil || rt.Definitions == nil || actor == nil || sk == nil || len(rt.allStartEmitted) == 0 || len(actions) == 0 {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	def, ok := rt.lookupSkillReadOnlyLocked(key)
	if !ok {
		return false
	}
	for _, spec := range def.Effects {
		e := spec.Payload.All
		if !skillAllEventMatches(e, eventName, actions) {
			continue
		}
		skey := skillAllStartKey{Owner: actor.skillFWActor, Key: spec.Key, Wave: scopeWave}
		if rt.allStartEmitted[skey] {
			return true
		}
	}
	return false
}

// Read the frozen active frame only. Primitive/amount probes are key-only;
// dedicated actor routes additionally require the exact fighter generation.
func (rt *SkillFWLiveRuntime) activeDefinitionLocked(key SkillFWSkillKey, actor *CombatFighter) *SkillFWDefinition {
	if rt == nil || rt.currentResult == nil {
		return nil
	}
	frame := rt.currentResult
	if frame.Plan.Definition.Key != key || actor != nil && frame.Request.Actor != actor.skillFWActor {
		return nil
	}
	return &frame.Plan.Definition
}

// T67 and Alice require exactly one matching token with verified provenance.
// Do not apply this rule to multi-clause dispels or structural probes.
func (rt *SkillFWLiveRuntime) singleReplacementLocked(actor *CombatFighter, key SkillFWSkillKey, token string, match func(*SkillAllEffect) bool) bool {
	def := rt.activeDefinitionLocked(key, actor)
	if def == nil {
		return false
	}
	found := false
	for i := range def.Effects {
		e := def.Effects[i].Payload.All
		if e == nil || e.Replaces != token {
			continue
		}
		if found || e.Source.State != SkillFWEvVerified ||
			(e.Source.Kind != SkillFWSrcI18nExact && e.Source.Kind != SkillFWSrcOriginalConfig) ||
			(!combatSlimMeta && e.Source.Path == "") || !match(e) {
			return false
		}
		found = true
	}
	return found
}

// Only emitted resources suppress a legacy start grant. On the first wave a
// battle-start emission also satisfies a wave grant, never the reverse.
func (rt *SkillFWLiveRuntime) ownsStartResourceLocked(actor *CombatFighter, sk *CombatSkill, wave int32, perWave bool) bool {
	if perWave {
		if rt.SkillAllHasEmittedStartActionLocked(actor, sk, "wave-start", wave, SkillFWOpResource) {
			return true
		}
		if wave > 1 {
			return false
		}
	}
	return rt.SkillAllHasEmittedStartActionLocked(actor, sk, "battle-start", 0, SkillFWOpResource)
}
