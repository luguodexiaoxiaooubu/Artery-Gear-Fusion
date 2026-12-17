package combat

import "strings"

// SkillAllStep carries only a frozen definition and immutable event facts.
type SkillAllStep struct {
	Spec     SkillFWEffectSpec
	Owner    SkillFWActorRef
	Selected []SkillFWActorRef
	Event    SkillAllEvent
}

func skillAllCastOperations(def SkillFWDefinition, actor SkillFWActorRef, selected []SkillFWActorRef, phase string) []SkillFWLiveOperation {
	var ops []SkillFWLiveOperation
	for _, spec := range def.Effects {
		e := spec.Payload.All
		if e == nil || e.Phase != phase {
			continue
		}
		ops = append(ops, SkillFWLiveOperation{Kind: e.Action, Effect: spec.Key, Data: SkillAllStep{Spec: spec, Owner: actor, Selected: append([]SkillFWActorRef(nil), selected...)}})
	}
	return ops
}

// SkillAllOwnsPrimitiveLocked is deliberately precise. Only an audited producer
// call site may use its exact token to yield to the same frozen replacement.
// It never skips an entire Apply/Resource/AfterCast stage.
func (rt *SkillFWLiveRuntime) SkillAllOwnsPrimitiveLocked(skill SkillFWSkillKey, token string) bool {
	if rt.currentResult == nil || token == "" {
		return false
	}
	if rt.currentResult.Plan.Definition.Key != skill {
		return false
	}
	for _, e := range rt.currentResult.Plan.Definition.Effects {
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
	matched := 0
	for _, spec := range def.Effects {
		e := spec.Payload.All
		if e == nil || e.Event != "hit" || e.Phase != "event" || e.Action != SkillFWOpGauge || e.Audience != audience {
			continue
		}
		if audience == "self" && e.OwnerRole != "target" && e.OwnerRole != "target-ally" {
			continue
		}
		if e.Value.Basis != "flat" || e.Value.Denominator <= 0 {
			continue
		}
		if e.Value.Numerator/e.Value.Denominator+e.Value.Offset != want {
			continue
		}
		matched++
	}
	return matched == 1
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
	frame := rt.currentResult
	if frame.Request.Actor != actor.skillFWActor || frame.Plan.Definition.Key != key {
		return false
	}
	token := "active-state:" + itoa32(T67StatusHitStateID)
	wantChance := skillAllPart04T67StatusChance[key.Level-1]
	wantCondition := SkillAllCondition{Subject: "self", Kind: "always"}
	wantSourceKey := "Skilloverview_lv" + itoa32(key.Level) + "Desc_" + itoa32(key.ID)
	matched := 0
	for _, spec := range frame.Plan.Definition.Effects {
		e := spec.Payload.All
		if e == nil || e.Replaces != token {
			continue
		}
		if e.Source.State != SkillFWEvVerified || (e.Source.Kind != SkillFWSrcI18nExact && e.Source.Kind != SkillFWSrcOriginalConfig) || (!combatSlimMeta && e.Source.Path == "") {
			return false
		}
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
		matched++
	}
	return matched == 1
}

// Only the exact frozen Alice sentence yields the old random-push marker.
func (rt *SkillFWLiveRuntime) skillAllOwnsAliceRandomPushLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if rt.currentResult == nil || actor == nil || sk == nil || sk.OverviewID != 15006301 || sk.SkillLevel < 1 || sk.SkillLevel > 6 {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	frame := rt.currentResult
	if frame.Request.Actor != actor.skillFWActor || frame.Plan.Definition.Key != key {
		return false
	}
	matched := 0
	for _, spec := range frame.Plan.Definition.Effects {
		e := spec.Payload.All
		if e == nil || e.Replaces != "alice-random-ally-push" {
			continue
		}
		condOK := e.Condition == (SkillAllCondition{Subject: "self", Kind: "normal-action"}) || e.Condition == (SkillAllCondition{Subject: "self", Kind: "always"})
		if e.Source.State != SkillFWEvVerified || (e.Source.Kind != SkillFWSrcI18nExact && e.Source.Kind != SkillFWSrcOriginalConfig) || (!combatSlimMeta && e.Source.Path == "") || e.Action != SkillFWOpGauge || e.Phase != "after-action" || e.Event != "" || e.Audience != "random-allies" || e.TargetCount != 1 || e.Candidate.Kind != "" || !condOK || e.Chance != 1000 || e.Value != (SkillAllValue{Basis: "flat", Numerator: 150, Denominator: 1}) {
			return false
		}
		matched++
	}
	return matched == 1
}

// skillAllOwnsDispelMultiLocked hands off the two audited 15022001 clauses only
// when both exact original sentences are held by this cast's frozen definition.
// The legacy parser loses the immortal condition; its second 100% clause is not
// a third effect and must yield to the separately rolled conditional sentence.
func (rt *SkillFWLiveRuntime) skillAllOwnsDispelMultiLocked(actor *CombatFighter, sk *CombatSkill, clauses []dispelStealClause) bool {
	if rt.currentResult == nil || rt.currentResult.Request.Actor != actor.skillFWActor {
		return false
	}
	key := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	if (key.ID == 15008105 || key.ID == 15016462 || key.ID == 15016472 || key.ID == 15016482) && key.Level == 1 && rt.currentResult.Plan.Definition.Key == key {
		matched := 0
		for _, spec := range rt.currentResult.Plan.Definition.Effects {
			e := spec.Payload.All
			if spec.Key.Skill == key && e != nil && e.Replaces == "active-dispel-multi" &&
				e.Source.State == SkillFWEvVerified && (e.Action == SkillFWOpCleanse || e.Action == SkillFWOpDispel) && e.Phase != "event" {
				matched++
			}
		}
		return matched == 2
	}
	if key.Space != SkillFWSpaceSkillOverview || key.ID != 15022001 || key.Level < 1 || key.Level > 6 || rt.currentResult.Plan.Definition.Key != key {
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
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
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
	frame := rt.currentResult
	if frame.Request.Actor != actor.skillFWActor {
		return false
	}
	castKey := SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), cast.OverviewID, cast.SkillLevel)
	if frame.Plan.Definition.Key != castKey {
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
	for _, spec := range frame.Plan.Definition.Effects {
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

// SkillAllOwnsEnemyKnockLocked yields only an exact verified unconditional replacement
// (or explicit cast-enemy-knock replacement) of the t113 clause: same skill, fixed
// negative amount, matching audience, and either Replaces == "cast-enemy-knock" or
// Condition.Kind == "always" (so conditional additive rules like 15002081 keep t113).
func (rt *SkillFWLiveRuntime) SkillAllOwnsEnemyKnockLocked(skill SkillFWSkillKey, amount int64, audience string) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill {
		return false
	}
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill == skill && e != nil && e.Source.State == SkillFWEvVerified && e.Action == SkillFWOpGauge && e.Phase != "event" && e.Audience == audience && e.Value.Basis == "flat" && e.Value.Denominator > 0 && e.Value.Numerator/e.Value.Denominator+e.Value.Offset == amount && amount < 0 && (e.Replaces == "cast-enemy-knock" || e.Condition.Kind == "" || e.Condition.Kind == "always") {
			return true
		}
	}
	return false
}

// SkillAllHasActorEventRuleLocked reports whether actor currently has an active
// SkillFWLive-installed verified event rule matching (eventName, action) as actor/any.
func (rt *SkillFWLiveRuntime) SkillAllHasActorEventRuleLocked(actor *CombatFighter, eventName string, action SkillFWOpKind) bool {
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
		if held == nil || held.OverviewID <= 0 || held.SkillLevel <= 0 {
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
		for _, spec := range def.Effects {
			e := spec.Payload.All
			if e != nil && e.Source.State == SkillFWEvVerified && e.Phase == "event" && e.Event == eventName && e.Action == action && (e.OwnerRole == "actor" || e.OwnerRole == "any") {
				return true
			}
		}
	}
	return false
}

// SkillAllOwnsSelfGaugeLocked reports whether this committed cast already holds
// a verified typed push that fully replaces the legacy self-push text reading.
func (rt *SkillFWLiveRuntime) SkillAllOwnsSelfGaugeLocked(skill SkillFWSkillKey, amount int64) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill || amount <= 0 {
		return false
	}
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill != skill || e == nil ||
			e.Source.State != SkillFWEvVerified ||
			e.Action != SkillFWOpGauge || e.Phase != "after-action" || e.Event != "" ||
			e.Value.Basis != "flat" || e.Value.Denominator <= 0 ||
			e.Value.Numerator/e.Value.Denominator+e.Value.Offset != amount {
			continue
		}
		selfPush := (e.Replaces == "cast-self-push" || e.Replaces == "cast-gauge" ||
			(e.Replaces == "" && (skill.Space == SkillFWSpaceEnemy || skill.ID == 15400203) &&
				(e.Condition.Kind == "" || e.Condition.Kind == "always") && e.Chance == 1000)) &&
			e.Audience == "self"
		randomAllyPush := e.Replaces == "cast-random-ally-push" && e.Audience == "random-allies" &&
			e.TargetCount == 1 && e.Chance == 1000 &&
			e.Condition == (SkillAllCondition{Subject: "self", Kind: "always"})
		if selfPush || randomAllyPush {
			return true
		}
	}
	return false
}

// SkillAllOwnsAllyGaugeLocked reports whether this committed cast already holds
// a verified active ally-push typed rule for the matching audience ("allies" or "other-allies").
func (rt *SkillFWLiveRuntime) SkillAllOwnsAllyGaugeLocked(skill SkillFWSkillKey, amount int64, audience string) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill || amount <= 0 {
		return false
	}
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill == skill && e != nil &&
			(e.Replaces == "cast-ally-push" || e.Replaces == "cast-gauge") &&
			e.Source.State == SkillFWEvVerified &&
			e.Action == SkillFWOpGauge && e.Phase != "event" &&
			e.Audience == audience &&
			e.Value.Basis == "flat" && e.Value.Denominator > 0 &&
			e.Value.Numerator/e.Value.Denominator+e.Value.Offset == amount {
			return true
		}
	}
	return false
}

// SkillAllOwnsEnemyCDExtendLocked reports whether this committed cast already holds
// a verified cooldown-extension rule replacing t113 EnemyCDExtendFor.
func (rt *SkillFWLiveRuntime) SkillAllOwnsEnemyCDExtendLocked(skill SkillFWSkillKey, delta int32, audience string) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill || delta <= 0 {
		return false
	}
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill == skill && e != nil &&
			e.Replaces == "cast-enemy-cd-extend" &&
			e.Source.State == SkillFWEvVerified &&
			e.Action == SkillFWOpCD && e.Phase != "event" &&
			e.Audience == audience &&
			e.Value.Basis == "flat" && e.Value.Denominator > 0 &&
			e.Value.Numerator/e.Value.Denominator+e.Value.Offset == int64(delta) {
			return true
		}
	}
	return false
}

// SkillAllOwnsActiveDispelLocked reports whether this committed cast already holds
// a verified active-phase dispel/cleanse rule replacing generic t199/ParseDispelSpecFromDesc.
func (rt *SkillFWLiveRuntime) SkillAllOwnsActiveDispelLocked(skill SkillFWSkillKey, targetType int32) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill {
		return false
	}
	wantToken := "active-dispel"
	wantAction := SkillFWOpDispel
	if targetType == 2 {
		wantToken = "active-cleanse"
		wantAction = SkillFWOpCleanse
	}
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill != skill || e == nil || e.Source.State != SkillFWEvVerified || e.Phase == "event" {
			continue
		}
		if (e.Replaces == wantToken || e.Replaces == "active-dispel-multi") && (e.Action == SkillFWOpRemoveStatus || e.Action == wantAction) {
			return true
		}
		if e.Replaces == "" && e.Action == wantAction {
			return true
		}
		if targetType == 1 && e.Replaces == "active-shorten" && e.Action == SkillFWOpShortenStatus {
			return true
		}
		if targetType == 1 && skill.ID == 15014102 && e.Replaces == "active-cleanse" && e.Action == SkillFWOpCleanse {
			return true
		}
	}
	return false
}

// SkillAllOwnsActiveHealLocked reports whether this committed cast already holds
// a verified active-phase heal rule replacing legacy t31 damageHealRulesFromText.
func (rt *SkillFWLiveRuntime) SkillAllOwnsActiveHealLocked(skill SkillFWSkillKey) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill {
		return false
	}
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill == skill && e != nil &&
			e.Source.State == SkillFWEvVerified &&
			e.Phase != "event" &&
			e.Action == SkillFWOpHeal {
			return true
		}
	}
	return false
}

// SkillAllOwnsCastCDLocked reports whether this committed cast already holds a
// verified active-phase cooldown-reduction rule for the matching audience and
// reduction delta (e.g. 15111003 all-ally CD -1), so legacy t156 yields.
func (rt *SkillFWLiveRuntime) SkillAllOwnsCastCDLocked(skill SkillFWSkillKey, delta int32, audience string) bool {
	if rt == nil || rt.currentResult == nil || rt.currentResult.Plan.Definition.Key != skill || delta <= 0 {
		return false
	}
	want := -int64(delta)
	for _, spec := range rt.currentResult.Plan.Definition.Effects {
		e := spec.Payload.All
		if spec.Key.Skill == skill && e != nil &&
			e.Source.State == SkillFWEvVerified &&
			e.Phase != "event" && e.Action == SkillFWOpCD &&
			e.Audience == audience &&
			e.Value.Basis == "flat" && e.Value.Denominator > 0 &&
			e.Value.Numerator/e.Value.Denominator+e.Value.Offset == want {
			return true
		}
	}
	return false
}

// SkillAllOwnsInstalledEventActionLocked reports whether actor's exact held skill
// is installed in SkillFWLive with a verified event rule matching (eventName, action).
// Legacy t216/t296/t311 consumers yield only when SkillFWLive actually owns that
// installed program, keeping isolated bare-engine unit tests intact while eliminating
// double-fire in every live battle.
func (rt *SkillFWLiveRuntime) SkillAllOwnsInstalledEventActionLocked(actor *CombatFighter, sk *CombatSkill, eventName string, actions ...SkillFWOpKind) bool {
	if rt == nil || rt.Definitions == nil || actor == nil || sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 || len(rt.programs) == 0 || len(actions) == 0 {
		return false
	}
	bit := skillAllEventBit(eventName)
	rt.ensureEventMasksLocked()
	if rt.eventMaskAll&bit == 0 {
		return false
	}
	var slotBuf [8]int32
	for _, slot := range skillFWLiveFighterSlotsInto(actor, slotBuf[:0]) {
		if actor.Skills[slot] != sk {
			continue
		}
		program, ok := rt.programs[skillFWLiveProgramKey{actor.skillFWActor, slot}]
		if !ok || program.Source != sk || program.EventMask&bit == 0 {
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
		for _, spec := range def.Effects {
			e := spec.Payload.All
			if e == nil || e.Source.State != SkillFWEvVerified || e.Phase != "event" || e.Event != eventName {
				continue
			}
			for _, want := range actions {
				if e.Action == want {
					return true
				}
			}
		}
	}
	return false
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
		if e == nil || e.Source.State != SkillFWEvVerified || e.Phase != "event" || e.Event != eventName {
			continue
		}
		matched := false
		for _, want := range actions {
			if e.Action == want {
				matched = true
				break
			}
		}
		if !matched {
			continue
		}
		skey := skillAllStartKey{Owner: actor.skillFWActor, Key: spec.Key, Wave: scopeWave}
		if rt.allStartEmitted[skey] {
			return true
		}
	}
	return false
}
