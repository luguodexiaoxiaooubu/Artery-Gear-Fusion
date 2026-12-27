package combat

import (
	"fmt"
	"log"

	"server/config"
)

type skillAllStatusClauseKey struct {
	Skill         SkillFWSkillKey
	Owner, Target SkillFWActorRef
	Group         string
	Chance        int32
}

var skillAllRollHookForTest func(chancePermille int32) (outcome, handled bool)

// SetSkillAllRollForTest lets tests deterministically override SkillAll permille
// probability rolls without affecting production RNG when unset.
func SetSkillAllRollForTest(fn func(chancePermille int32) (outcome, handled bool)) func() {
	prev := skillAllRollHookForTest
	skillAllRollHookForTest = fn
	return func() { skillAllRollHookForTest = prev }
}

func (rt *SkillFWLiveRuntime) skillAllExecute(op SkillFWLiveOperation, res *SkillFWLiveResult, native *SkillExecutionResult) []SkillFWIssue {
	step := op.Data.(SkillAllStep)
	e := *step.Spec.Payload.All
	owner, ok := rt.FighterLocked(step.Owner)
	if !ok {
		return nil
	}
	// Reuse the event dispatcher's strict exception for an existing tagged lifetime.
	// A dead producer may expire its grant; ordinary dead-owner effects stay blocked.
	if owner.IsDead && !rt.skillAllDeadOwnerTaggedExpiry(e, owner, step.Event, rt.skillAllTargets(e, owner, step.Selected, step.Event)) && !rt.skillAllDeadOwnerDeathTrigger(e, owner, step.Event) {
		return nil
	}
	invocation := rt.operationLocked(res).InvocationID
	if !rt.skillAllLimitAllows(step.Owner, step.Spec.Key, e) {
		return nil
	}
	// t33: a periodic effect consumes at most one window per real clock advance.
	// The counter lives per owner+effect+clock, so it never shares a count with
	// another effect or another clock.
	if !rt.skillAllPeriodDue(step.Owner, step.Spec.Key, e) {
		return nil
	}
	// Active steps can have an empty event. Use the bound skill for target selection only.
	selection := step.Event
	if e.Event == "" && e.Audience == "lowest-hp-other-ally" && isHileenGroupHeal(step.Spec.Key.Skill.ID) {
		selection.Skill, selection.Actor = step.Spec.Key.Skill, owner
	}
	targets := rt.skillAllTargets(e, owner, step.Selected, selection)
	var issues []SkillFWIssue
	if e.Audience == "random-allies" || e.Audience == "random-other-allies" || e.Audience == "random-enemies" {
		id, scope := res.CastID, SkillFWIdemScopeCast
		if res.SettlementID != 0 {
			id, scope = res.SettlementID, SkillFWIdemScopeSettlement
		}
		var ri []SkillFWIssue
		targets, ri = rt.RNG.SkillFWChooseTargets(SkillFWRollKey{BattleID: int64(rt.Engine.BattleID), CastOrSettlementID: id, Scope: scope, Effect: step.Spec.Key, InvocationID: invocation, Axis: SkillFWRollAxisTargetSelection}, targets, e.TargetCount, e.Source.Path)
		issues = append(issues, ri...)
	}
	// A frozen 1-of-N candidate list with ChoiceCount <= 0 picks one state per
	// invocation (shared across the audience) through the recorded uniform_index
	// draw. When ChoiceCount > 0, each living recipient rolls ChoiceCount distinct
	// states independently inside the target loop below.
	var chosenStates []int32
	if len(e.StateChoices) > 0 && e.Action == SkillFWOpApplyStatus && e.ChoiceCount <= 0 {
		pickID, pickScope := res.CastID, SkillFWIdemScopeCast
		if res.SettlementID != 0 {
			pickID, pickScope = res.SettlementID, SkillFWIdemScopeSettlement
		}
		carriers := make([]SkillFWActorRef, len(e.StateChoices))
		for i := range carriers {
			carriers[i].Pos = int8(i + 1)
		}
		picked, pi := rt.RNG.SkillFWChooseTargets(SkillFWRollKey{BattleID: int64(rt.Engine.BattleID), CastOrSettlementID: pickID, Scope: pickScope,
			Effect: step.Spec.Key, InvocationID: invocation, Axis: SkillFWRollAxisTargetSelection}, carriers, 1, e.Source.Path)
		issues = append(issues, pi...)
		if len(picked) == 0 {
			return issues
		}
		e.StateID = e.StateChoices[int(picked[0].Pos)-1]
	}
	success := false
	defer func() {
		if success {
			rt.skillAllLimitRecord(step.Owner, step.Spec.Key, e)
		}
	}()
	for i, ref := range targets {
		target, ok := rt.FighterLocked(ref)
		if !ok || target == nil {
			continue
		}
		event := step.Event
		if e.Event == "" {
			event = rt.skillAllCastEvent(res)
		}
		fact := SkillFWEffectResult{SourcePath: e.Source.Path, Effect: step.Spec.Key, Owner: SkillFWOwnNew, InvocationID: invocation, Actor: step.Owner, TriggerOwner: step.Owner, Targets: []SkillFWActorRef{ref}, Outcome: SkillFWOutcomeSkipped}
		effCond := e.Condition
		// 国魂御敌刘星瑶·白 15016802/03/04：原文「若目标处于冰冻状态」指满 5 层冰凝封禁触发的冰冻转化，
		// 运行期收紧为 has-frozen-5，避免 1 层 1109 即误触发不可恢复/眩晕/破防，且保持内嵌表黄金哈希不变。
		if (step.Spec.Key.Skill.ID == 15016802 || step.Spec.Key.Skill.ID == 15016803 || step.Spec.Key.Skill.ID == 15016804) &&
			e.Phase == "after-state" && e.Action == SkillFWOpApplyStatus &&
			effCond.Kind == "has-influence" && effCond.Value == 1109 {
			effCond.Kind = "has-frozen-5"
			effCond.Value = 0
		}
		fact.Condition.Passed = rt.skillAllConditionLocked(effCond, owner, target, event)
		// 15016463's two self-shield clauses are alternatives. The 20k
		// branch must not itself enable the enhanced 32k branch (I18n lv1).
		if step.Spec.Key.Skill.ID == 15016463 && step.Spec.Key.Slot == 3 && e.Action == SkillFWOpApplyStatus && e.StateID == 40101143 && ref == step.Owner {
			for i := len(res.Effects) - 1; i >= 0; i-- {
				prior := res.Effects[i]
				if prior.Actor == step.Owner && prior.Effect.Skill == step.Spec.Key.Skill && prior.Effect.Slot == 2 {
					fact.Condition.Passed = !prior.Condition.Passed
					break
				}
			}
		}
		// Existing active-state dispatch excludes only an actually deflected target
		// of this cast. Non-damaging state casts need no fabricated hit.
		if e.Event == "" && e.Action == SkillFWOpApplyStatus && e.Debuff && e.Replaces == "active-state:"+itoa32(e.StateID) {
			state, _ := config.GetConfigManager().GetBuffState(e.StateID)
			if state != nil && (state.Type == 2 || state.Type == 4 || isControlBuffState(e.StateID)) {
				for _, h := range res.HitFacts {
					if h.Actor == step.Owner && h.Target == ref && (h.Deflected || h.Dodged) {
						fact.Condition.Passed = false
						break
					}
				}
			}
		}
		if !fact.Condition.Passed {
			fact.Condition.Reason = "condition-false"
			res.Effects = append(res.Effects, fact)
			continue
		}
		id, scope := res.CastID, SkillFWIdemScopeCast
		if res.SettlementID != 0 {
			id, scope = res.SettlementID, SkillFWIdemScopeSettlement
		}
		clauseKey := skillAllStatusClauseKey{Skill: step.Spec.Key.Skill, Owner: step.Owner, Target: ref, Group: e.ChanceGroup, Chance: e.Chance}
		effectRollKey := SkillFWRollKey{BattleID: int64(rt.Engine.BattleID), CastOrSettlementID: id, Scope: scope,
			Effect: step.Spec.Key, InvocationID: invocation, Target: &ref, Axis: SkillFWRollAxisTrigger}
		var roll SkillFWRollRecord
		var rollIssues []SkillFWIssue
		var shared bool
		if e.ChanceGroup != "" {
			roll, shared = res.statusClauseRolls[clauseKey]
		}
		if !shared {
			roll, rollIssues = rt.RNG.SkillFWDraw(effectRollKey, e.Chance, e.Source.Path)
			if e.Chance > 0 && skillAllRollHookForTest != nil {
				if out, handled := skillAllRollHookForTest(e.Chance); handled {
					roll.Outcome = out
				}
			}
			if e.ChanceGroup != "" && len(rollIssues) == 0 {
				if res.statusClauseRolls == nil {
					res.statusClauseRolls = make(map[skillAllStatusClauseKey]SkillFWRollRecord)
				}
				res.statusClauseRolls[clauseKey] = roll
			}
		}
		issues = append(issues, rollIssues...)
		fact.RollRefs = append(fact.RollRefs, SkillFWRollRef{Key: skillFWRollKeyString(roll.Key), Value: int64(roll.Sample)})
		if !roll.Outcome || skillFWHasBlockingIssue(rollIssues) {
			fact.Condition.Reason = "chance-missed"
			res.Effects = append(res.Effects, fact)
			continue
		}
		value := int64(0)
		if e.Value.Denominator > 0 {
			value = rt.skillAllAmount(e.Value, owner, target, event)
			if e.Value.Basis == "applied-count" {
				var count int64
				if e.Value.AppliedState > 0 {
					for app := range rt.Engine.stageStateAppliances {
						if app.Seq > res.ApplicationStart && app.BuffID == e.Value.AppliedState && app.SourceSide == owner.Side && app.SourcePos == owner.Position {
							count++
						}
					}
				} else {
					for _, prior := range res.Effects {
						if prior.SourcePath == e.Value.ResultSource && prior.Actor == step.Owner {
							count += int64(prior.AppliedCount)
						}
					}
				}
				value = count*e.Value.Numerator/e.Value.Denominator + e.Value.Offset
			}
		}
		var lines []SkillFWDeltaLine
		field := SkillFWFieldCP
		before := int64(0)
		applied := int64(0)
		switch e.Action {
		case SkillFWOpExtraTurn:
			before := len(rt.Engine.extraTurnQueue)
			for n := 0; n < e.Count; n++ {
				rt.Engine.queueExtraTurnLocked(target)
			}
			applied = int64(len(rt.Engine.extraTurnQueue) - before)
			for n := int64(0); n < applied; n++ {
				if e.Phase == "event" && e.Event == "hit" && e.OwnerRole == "target" {
					rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: ExtraRoundEffectID()})
				} else {
					rt.Engine.stagePreEffects = append(rt.Engine.stagePreEffects, buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: ExtraRoundEffectID()})
				}
			}
		case SkillFWOpRemoveStatus:
			applied = int64(rt.skillAllRemoveStatus(owner, target, e, step.Event, res))
		case SkillFWOpTransferStatus:
			if res != nil && (res.Plan.Definition.Key.ID == rosePrincessS1P1 || res.Plan.Definition.Key.ID == rosePrincessS1P2) {
				// 暗区 8 蔷薇姬 15902001/15902003「将所有目标附带的 1/2 个增益状态转移给全体己方目标」
				// 由 rosePrincessTransferBuffsLocked 接管（支持 AOE 多目标与全队受领，且受 !damageOnlyCast 门控）；
				// 跳过内嵌单目标 primary 移动实现，避免错转与双转，同时保持内嵌规则表哈希不变。
				break
			}
			var ti []SkillFWIssue
			var transferred int
			transferred, ti = rt.skillAllTransferStatus(owner, target, e, step.Event, roll.Key)
			issues = append(issues, ti...)
			applied = int64(transferred)
		case SkillFWOpDeriveAttr:
			// The value comes from the frozen basis/coefficient; the enum is the real
			// engine AttrModifier axis. No BuffstateData row is fabricated and nothing
			// enters f.Buffs.
			if e.ApplyTag != "" && e.AttrEnum != 0 && value != 0 {
				target.SkillAllDerived = append(target.SkillAllDerived, SkillAllDerivedAttr{
					Key:  SkillAllDerivedKey{Owner: step.Owner, Tag: e.ApplyTag},
					Mods: []AttrModifier{{Enum: e.AttrEnum, Value: int32(value)}},
				})
				applied = 1
			}
		case SkillFWOpClearDerived:
			kept := target.SkillAllDerived[:0]
			cleared := int64(0)
			for _, d := range target.SkillAllDerived {
				if d.Key.Owner == step.Owner && d.Key.Tag == e.ApplyTag {
					cleared++
					continue
				}
				kept = append(kept, d)
			}
			target.SkillAllDerived = kept
			// HERO-P1-19: clearing a derived stack resets sibling DeriveAttr trigger limits
			// (e.g. Madoka 15401103/04/11..14 12-stack battle cap) so the next cycle can restack.
			if e.ApplyTag != "" && rt.allLimits != nil && res != nil {
				for _, effSpec := range res.Plan.Definition.Effects {
					if effSpec.Payload.All != nil && effSpec.Payload.All.Action == SkillFWOpDeriveAttr && effSpec.Payload.All.ApplyTag == e.ApplyTag {
						delete(rt.allLimits, skillAllLimitKey{step.Owner, effSpec.Key, effSpec.Payload.All.TriggerClock})
					}
				}
			}
			applied = cleared
		case SkillFWOpSummon:
			var si []SkillFWIssue
			applied, si = rt.skillAllSummon(target, e, native)
			issues = append(issues, si...)
		case SkillFWOpApplyStatus:
			resisted, ri := rt.skillAllResisted(owner, target, e, effectRollKey)
			issues = append(issues, ri...)
			if resisted {
				fact.Condition.Reason = "resisted"
				rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist})
				break
			}
			// Missing configuration is a refusal, never a fabricated empty buff.
			stateIDs := []int32{e.StateID}
			if len(e.StateChoices) > 0 && e.ChoiceCount > 0 {
				pickID, pickScope := res.CastID, SkillFWIdemScopeCast
				if res.SettlementID != 0 {
					pickID, pickScope = res.SettlementID, SkillFWIdemScopeSettlement
				}
				carriers := make([]SkillFWActorRef, len(e.StateChoices))
				for ci := range carriers {
					carriers[ci].Pos = int8(ci + 1)
				}
				targetRef := ref
				picked, pi := rt.RNG.SkillFWChooseTargets(SkillFWRollKey{
					BattleID:           int64(rt.Engine.BattleID),
					CastOrSettlementID: pickID,
					Scope:              pickScope,
					Effect:             step.Spec.Key,
					InvocationID:       invocation,
					Target:             &targetRef,
					Axis:               SkillFWRollAxisTargetSelection,
				}, carriers, e.ChoiceCount, e.Source.Path)
				issues = append(issues, pi...)
				if len(picked) == 0 {
					break
				}
				stateIDs = make([]int32, 0, len(picked))
				for _, p := range picked {
					stateIDs = append(stateIDs, e.StateChoices[int(p.Pos)-1])
				}
			} else if len(chosenStates) > 0 {
				stateIDs = chosenStates
			}
			for _, sid := range stateIDs {
				if state, ok := config.GetConfigManager().GetBuffState(sid); !ok || state == nil {
					issues = append(issues, skillFWLiveIssue(SkillFWCodeMissingRow, "SkillAll status row missing")...)
					lines = nil
					break
				}
				isLifecycleEvent := e.Event == "turn-start" || e.Event == "battle-start" || e.Event == "wave-start" || e.Event == "turn-end" ||
					step.Event.Name == "turn-start" || step.Event.Name == "battle-start" || step.Event.Name == "wave-start" || step.Event.Name == "turn-end" ||
					res.Request.Boundary == SkillFWBoundaryRoundAdvance
				isDebuff := e.Debuff || isDebuffBuffState(sid)
				skipFirst := !isLifecycleEvent && !isDebuff && step.Owner == ref && rt.Engine.CurrentActor == target
				status := &SkillFWStatusInstance{StateID: sid, Space: SkillFWSpaceBuffState, Source: step.Owner, Remaining: SkillFWLifetime{Total: e.Duration, Remaining: e.Duration}, Applied: SkillFWAppliedPayload{Value: value}, Uses: e.Uses, SkipFirstTick: skipFirst, SameCastMultiInstance: e.SameCastMultiInstance}
				lines = append(lines, SkillFWDeltaLine{Field: field, Op: SkillFWDeltaAdd, Buff: status})
			}
		case SkillFWOpDispel, SkillFWOpCleanse:
			if e.Action == SkillFWOpDispel && e.Debuff && !e.IgnoreResistance {
				resisted, ri := rt.skillAllResisted(owner, target, e, effectRollKey)
				issues = append(issues, ri...)
				if resisted {
					fact.Condition.Reason = "resisted"
					rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist})
					break
				}
			}
			typ := int32(1)
			if e.Action == SkillFWOpCleanse {
				typ = 2
			}
			applied = int64(len(rt.Engine.ExecuteDispelLocked(target, typ, e.Count)))
		case SkillFWOpDetonate:
			applied = int64(rt.skillAllExecuteDetonate(owner, target, e, value, native))
		case SkillFWOpAllyAssist:
			applied = int64(rt.skillAllExecuteAllyAssist(owner, target, step, e, native))
		case SkillFWOpExtendStatus, SkillFWOpShortenStatus:
			var adjIssues []SkillFWIssue
			var changed int
			changed, adjIssues = rt.skillAllAdjustStatusDuration(owner, target, e, int32(value), e.Action == SkillFWOpShortenStatus, roll.Key)
			issues = append(issues, adjIssues...)
			applied = int64(changed)
		case SkillFWOpCD:
			isExtend := e.CDMode != "reset" && int32(value) > 0
			if isExtend && target != owner && rt.Engine.fighterImmuneToCooldownExtendLocked(target) {
				hasMatchingSlot := false
				for _, slot := range skillFWLiveFighterSlots(target) {
					sk := target.Skills[slot]
					if sk == nil || sk.IsPassive {
						continue
					}
					if e.CDSkill != (SkillFWSkillKey{}) && sk != rt.skillAllHeldSkill(target, e.CDSkill) {
						continue
					}
					if e.CDSkill != (SkillFWSkillKey{}) || e.CDSlot == 0 || e.CDSlot == slot {
						hasMatchingSlot = true
						break
					}
				}
				if hasMatchingSlot {
					// #21：延 CD 免疫此前静默（只飘 -3），补日志便于核对门禁来源。
					log.Printf("[COMBAT] immune gate kind=cd-extend battleId=%d targetSide=%s targetPos=%d value=%d",
						rt.Engine.BattleID, target.Side, target.Position, int32(value))
					rt.Engine.queueImmunityFloatLocked(target)
				}
				break
			}
			for _, slot := range skillFWLiveFighterSlots(target) {
				sk := target.Skills[slot]
				if sk == nil || sk.IsPassive {
					continue
				}
				if e.CDSkill != (SkillFWSkillKey{}) && sk != rt.skillAllHeldSkill(target, e.CDSkill) {
					continue
				}
				if e.CDSkill != (SkillFWSkillKey{}) || e.CDSlot == 0 || e.CDSlot == slot {
					old := sk.CurrentCD
					// HERO-P2-10: 拉莉斯 EW S2（15016211..14）在 S2 自身施放期内击杀目标时，
					// Slot 7 尚未写入 S2 本次冷却（old==0），登记延迟减 1 回合 CD 待 Slot 7 写冷却后回退。
					if e.Event == "death" && e.CDSlot == 2 && e.CDMode != "reset" && value < 0 && old == 0 &&
						target == owner && rt.currentResult != nil &&
						rt.currentResult.Plan.Definition.Key.ID >= 15016211 && rt.currentResult.Plan.Definition.Key.ID <= 15016214 &&
						rt.Engine != nil {
						rt.Engine.heroAuditStateLocked().lalisS2PendingCD[rt.Engine.heroAuditActorRefLocked(target)] = true
						applied += value
						continue
					}
					if e.CDMode == "reset" {
						sk.CurrentCD = 0
					} else {
						sk.CurrentCD = max(0, old+int32(value))
					}
					applied += int64(sk.CurrentCD - old)
					if native != nil {
						if entry := buildCdlistEntry(target, sk, rt.Engine.Players, rt.Engine.Enemies); entry != nil {
							replaced := false
							for j, existing := range native.CooldownUpdates {
								if existing.GetPos() == entry.GetPos() && existing.GetSkillovid() == entry.GetSkillovid() {
									native.CooldownUpdates[j] = entry
									replaced = true
									break
								}
							}
							if !replaced {
								native.CooldownUpdates = append(native.CooldownUpdates, entry)
							}
						}
					}
				}
			}
		case SkillFWOpAppendCast:
			// Re-run the SAME frozen skill through the existing full native
			// extra-action cast path (t35RunExtraLocked -> executeExtraSkillStageLocked ->
			// executeSkillWithOverrideLocked(isExtraAction=true)). No new settlement,
			// no ExtraTurn, no bare damage delta and no count-only placeholder.
			// A child (extra-action) cast must never append again: the authoring
			// condition stays true inside it, so the recursion guard is mandatory.
			if res.Request.CastInput == nil || res.Request.CastInput.isExtraCast() {
				break
			}
			if step.Spec.Key.Skill != e.AppendSkill || res.Plan.Definition.Key != e.AppendSkill {
				issues = append(issues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "append skill is not the frozen same-skill identity")...)
				break
			}
			// Resolve the REAL held slot by the frozen skill identity, never by
			// treating an overview id as a slot (the named-reaction path does that
			// for a different skill; here it must be the same held skill again).
			slot := int32(0)
			for _, candidate := range skillFWLiveFighterSlots(owner) {
				held := owner.Skills[candidate]
				if held == nil {
					continue
				}
				if SkillFWLiveSkillKey(owner.usesEnemySkillDefinitions(), held.OverviewID, held.SkillLevel) == e.AppendSkill {
					slot = candidate
					break
				}
			}
			if slot == 0 {
				issues = append(issues, skillFWLiveIssue(SkillFWCodeMissingRow, "append skill has no held slot")...)
				break
			}
			// One stable key per parent cast + effect + invocation + target: at most
			// ONE append per parent cast (原文「追加攻击1次」). A second delivery of
			// the same causal event is deduped by the existing t35 settlement-scope
			// queue; a replay of the parent returns its cached Native before this
			// executor ever runs (skillfw_live.go runLocked / replayNativeLocked).
			appendKey := fmt.Sprintf("append-cast:%s:%s:%d:%d:%d", res.Request.Key, e.Source.Path, step.Spec.Key.Slot, invocation, target.Position)
			if rt.Engine.t35RunExtraLocked(t35ExtraReq{actor: owner.ID, actorRef: t35ActorRefForEngineLocked(rt.Engine, owner), actorRefRequired: true, slot: slot, targetPos: target.Position, key: appendKey, stageparam: e.AppendStage, skill: nil}) {
				applied = 1
			}
			fact.Reactions = append(fact.Reactions, SkillFWReactionRequest{Kind: "append-cast", Parent: step.Spec.Key, InvocationID: invocation, CausalKey: appendKey, Actor: step.Owner, Targets: []SkillFWActorRef{ref}, PayloadRef: e.Source.Path})
		case SkillFWOpReaction:
			rs := config.GetConfigManager().ResolveSkill(e.ReactionOverview, e.ReactionLevel)
			if rs == nil {
				issues = append(issues, skillFWLiveIssue(SkillFWCodeMissingRow, "SkillAll named reaction row missing")...)
				break
			}
			srcKey := e.Source.Path
			if combatSlimMeta && srcKey == "" {
				srcKey = fmt.Sprintf("slot:%d:%d:%d", step.Spec.Key.Skill.ID, step.Spec.Key.Skill.Level, step.Spec.Key.Slot)
			}
			key := fmt.Sprintf("skillall:%s:%d:%d:%d:%d", srcKey, step.Owner.Side, step.Owner.Pos, ref.Side, ref.Pos)
			if rt.Engine.t35RunExtraLocked(t35ExtraReq{actor: owner.ID, actorRef: t35ActorRefForEngineLocked(rt.Engine, owner), actorRefRequired: true, slot: e.ReactionOverview, targetPos: target.Position, key: key, stageparam: e.ReactionStage, skill: skillFromResolved(rs)}) {
				applied = 1
			}
			fact.Reactions = append(fact.Reactions, SkillFWReactionRequest{Kind: "named-skill", Parent: step.Spec.Key, InvocationID: invocation, CausalKey: key, Actor: step.Owner, Targets: []SkillFWActorRef{ref}, PayloadRef: e.Source.Path})
		default:
			skipDefaultLines := false
			switch e.Action {
			case SkillFWOpDamage:
				field = SkillFWFieldDamage
				before = int64(target.HP) + int64(target.Shield)
			case SkillFWOpHeal:
				field = SkillFWFieldHeal
				before = int64(target.HP)
				if target.IsBanHeal() {
					value = 0
				}
			case SkillFWOpShield:
				field = SkillFWFieldShield
				before = int64(target.Shield)
				if e.Duration > 0 {
					skipDefaultLines = true
					if value > 0 {
						skip := step.Owner == ref && rt.Engine.CurrentActor == target && res.Request.Boundary != SkillFWBoundaryRoundAdvance && e.Event == "" && step.Event.Name == ""
						lines = append(lines, timedShieldDelta(step.Owner, e.StateID, e.Duration, value, skip))
					}
				}
			case SkillFWOpGauge:
				if res != nil && (res.Plan.Definition.Key.ID == roseMinionBasicStd || res.Plan.Definition.Key.ID == roseMinionBasicCage) {
					// 蔷薇姬小怪 15106101/15106103「吸收目标 10% 行动条」由 rosePrincessGaugeAbsorbLocked 接管：
					// 仅将目标实际扣减量（经免疫/钳制/闪避偏斜后）回流给施法者，跳过内嵌固定 +10% 自推，避免双扣与免疫白嫖。
					skipDefaultLines = true
					break
				}
				if value < 0 && e.Debuff && !e.IgnoreResistance {
					resisted, ri := rt.skillAllResisted(owner, target, e, effectRollKey)
					issues = append(issues, ri...)
					if resisted {
						fact.Condition.Reason = "resisted"
						rt.Engine.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist})
						skipDefaultLines = true
						break
					}
				}
				field = SkillFWFieldGauge
				before = int64(target.Proceeding * 1000)
			case SkillFWOpResource:
				field = SkillFWFieldCP
				before = int64(target.CP)
				// 与常规 cpGain 守卫保持一致：无能量条单位（BaseCP <= 0）跳过正向充能写入。
				if value > 0 && target.BaseCP <= 0 {
					skipDefaultLines = true
					break
				}
				if target.BaseCP > 0 {
					value = min(value, max(0, int64(target.BaseCP-target.CP)))
				}
			}
			if !skipDefaultLines {
				lines = []SkillFWDeltaLine{{Field: field, Op: SkillFWDeltaAdd, Value: value}}
			}
		}
		if len(lines) > 0 {
			delta := rt.DeltaLocked(res, ref, uint16(i), lines)
			outcomes, di := rt.State.ApplyDelta([]SkillFWStateDelta{delta})
			issues = append(issues, di...)
			fact.Deltas = append(fact.Deltas, delta)
			final := int64(0)
			switch field {
			case SkillFWFieldDamage:
				final = int64(target.HP) + int64(target.Shield)
				if len(outcomes) > 0 && outcomes[0].AppliedLines > 0 {
					// The effect owner may differ from the outer cast actor. A
					// revival after this hit must not reduce the hit's credit.
					rt.Engine.ensureDamageTelLocked().RecordDamage(owner, target, min(before, value))
				}
				applied = before - final
			case SkillFWFieldHeal:
				final = int64(target.HP)
				applied = final - before
			case SkillFWFieldShield:
				final = int64(target.Shield)
				applied = final - before
			case SkillFWFieldGauge:
				final = int64(target.Proceeding * 1000)
				applied = final - before
			case SkillFWFieldCP:
				final = int64(target.CP)
				applied = final - before
			}
			if e.Action == SkillFWOpApplyStatus {
				applied = int64(outcomes[0].AppliedLines)
				if applied > 0 {
					rt.skillAllStampStatusTag(target, e, res)
				}
			} else {
				fact.Axes = append(fact.Axes, SkillFWAxisResult{Axis: field, Requested: value, Computed: value, Applied: applied, Final: final, Tag: SkillFWTxtExplicit})
			}
			if native != nil && (e.Action == SkillFWOpDamage || e.Action == SkillFWOpHeal) {
				hit := rt.Engine.healHit(target, int32(applied))
				if e.Action == SkillFWOpDamage {
					hit.DmgType = 1
					hit.IsDead = target.IsDead
				}
				native.TargetHits = append(native.TargetHits, hit)
			}
			// t45/t48：普通（非嵌套）after-action op 排在 AfterCast 归零之后自然落地，
			// 不需要任何 pending。只有同 actor 嵌套子帧（rt.castDepth>1）的真实写入
			// 会被父帧随后的收尾清零再抹一次，才记待补量交给父帧一次补回。
			if rt.castDepth > 1 && applied != 0 && e.Action == SkillFWOpGauge && e.Phase == "after-action" && e.Source.State == SkillFWEvVerified &&
				ref == res.Request.Actor && step.Owner == res.Request.Actor && (!res.Request.CastInput.isExtraCast() || rt.castDepth > 1) {
				pending := applied
				if rt.Engine.spLailaAdjustGaugePermilleLocked(pending) != pending {
					pending *= 2
				}
				res.PendingSelfGauge += pending
				res.PendingSelfGaugeActor = res.Request.Actor
			}
			// HERO-P0-07: after-state applied-count 自身推条（如死亡苏利尔 15010202/04 每挂 1 烧伤 +25%）
			// 发生在行动条归零（Proceeding=0）之前；非额外行动且本回合将执行归零时，登记待补量在归零后补回，
			// 避免被 Proceeding=0 抹除（额外回合不归零则直接保留当场生效量，不双推）。
			// Morris can select herself. The regular action reset would discard the
			// after-hit push, including when the gauge is already capped.
			id := step.Spec.Key.Skill.ID
			morrisSelf := (id == 15009802 || id == 15009804) && e.Phase == "after-hit" && e.Audience == "selected" && value > 0
			countPush := e.Phase == "after-state" && e.Value.Basis == "applied-count"
			if value != 0 && e.Action == SkillFWOpGauge && (countPush || morrisSelf) && e.Source.State == SkillFWEvVerified &&
				ref == res.Request.Actor && step.Owner == res.Request.Actor && !res.Request.CastInput.isExtraCast() && !res.SelfGaugeResetDone &&
				!rt.Engine.isCurrentExtraTurnActorLocked(target) {
				// Morris stores the raw grant. The normal gauge path applies Laila's aura once.
				pending := value
				if !morrisSelf && rt.Engine.spLailaAdjustGaugePermilleLocked(pending) != pending {
					pending *= 2
				}
				res.PendingSelfGauge += pending
				res.PendingSelfGaugeActor = res.Request.Actor
			}
		}
		if applied != 0 {
			fact.AppliedCount = 1
			if skillAllActions[e.Action].countUnits {
				fact.AppliedCount = int32(applied)
			}
			success = true
			fact.Outcome = SkillFWOutcomeApplied
		}
		res.Effects = append(res.Effects, fact)
	}
	return issues
}

// skillAllTakeSelfGaugePending consumes this cast frame's deferred after-action
// self gauge exactly once, after the action-end reset has zeroed Proceeding. It
// only serves the frame's own committing actor: a value recorded for another
// actor, another cast or a replay is never moved.
func (e *CombatEngine) skillAllTakeSelfGaugePending(res *SkillFWLiveResult, actor *CombatFighter) float32 {
	if res == nil || actor == nil || res.PendingSelfGauge == 0 || res.PendingSelfGaugeActor != actor.skillFWActor {
		return 0
	}
	amount := res.PendingSelfGauge
	res.PendingSelfGauge = 0
	res.PendingSelfGaugeActor = SkillFWActorRef{}
	return float32(amount) / 1000.0
}

// skillAllFlushSelfGaugePending lands the frame's deferred after-action self gauge
// once the cast tail has already reset Proceeding. Deferred values are never
// written early, so this is the only write for them; a replay has no frame.
func (e *CombatEngine) skillAllFlushSelfGaugePending(res *SkillFWLiveResult, actor *CombatFighter) {
	if amount := e.skillAllTakeSelfGaugePending(res, actor); amount != 0 {
		e.addProceedingLocked(actor, amount)
	}
}

// skillAllDropSelfGaugePending discards a frame's deferred self gauge without
// applying it. Extra actions never reset Proceeding, so their typed self gauge is
// already live and must not be added a second time.
func (e *CombatEngine) skillAllDropSelfGaugePending(res *SkillFWLiveResult) {
	if res == nil {
		return
	}
	res.PendingSelfGauge = 0
	res.PendingSelfGaugeActor = SkillFWActorRef{}
}
