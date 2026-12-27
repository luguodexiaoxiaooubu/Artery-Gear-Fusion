package combat

import "fmt"

// SkillAllEvent contains facts from an established business boundary. It never
// rerolls a hit or reconstructs damage. Causal must distinguish real segments.
type SkillAllHitFact struct {
	Actor, Target                                                         SkillFWActorRef
	Skill                                                                 SkillFWSkillKey
	BindingGen                                                            uint32
	HPBefore, HPAfter, Damage                                             int32
	Attack, DesignSingle, Landed, Critical, Deflected, Dodged, DirectKill bool
}

type SkillAllEvent struct {
	Selected                         *CombatFighter // original cast primary, may already be dead
	Skill                            SkillFWSkillKey
	BindingGen                       uint32
	Attack, DesignSingle, DirectKill bool
	DesignGroup                      bool
	HPBefore, HPAfter                int32
	Hits                             []SkillAllHitFact
	Name, Causal                     string
	Actor, Target                    *CombatFighter
	Damage                           int32
	Landed, Critical, Deflected      bool
	BasicAttack, Extra               bool
}

func (rt *SkillFWLiveRuntime) skillAllCastEvent(res *SkillFWLiveResult) SkillAllEvent {
	if res == nil {
		return SkillAllEvent{}
	}
	actor, _ := rt.FighterLocked(res.Request.Actor)
	primary, _ := rt.FighterLocked(res.Plan.Primary)
	event := SkillAllEvent{Actor: actor, Selected: primary, Skill: res.Request.Skill, BindingGen: res.Plan.Binding.BindingGen, Attack: res.Plan.Attack, DesignSingle: res.Plan.DesignSingle, DesignGroup: res.Plan.DesignGroup, Hits: append([]SkillAllHitFact{}, res.HitFacts...)}
	event.Extra = res.Request.CastInput != nil && res.Request.CastInput.Extra
	if held := rt.skillAllHeldSkill(actor, res.Request.Skill); held != nil {
		event.BasicAttack = held.SkillPos == 1
	}
	for _, h := range event.Hits {
		event.Landed = event.Landed || h.Landed
		event.Critical = event.Critical || h.Critical
		event.Deflected = event.Deflected || h.Deflected
		event.DirectKill = event.DirectKill || h.DirectKill
		event.Damage += h.Damage
	}
	return event
}

type skillAllEventKey struct {
	Cast, Settlement uint64
	Event, Causal    string
	Owner            SkillFWActorRef
	Effect           SkillFWEffectKey
}

// SkillAllEmitLocked consumes only definitions already frozen in this battle.
// Call exclusively inside a committed operation. Event replay is recorded before
// effects, so a named nested reaction cannot recursively redeliver its parent.
func (rt *SkillFWLiveRuntime) SkillAllEmitLocked(event SkillAllEvent, native *SkillExecutionResult) []SkillFWIssue {
	if rt.Engine.passivesDisabled {
		return nil
	}
	res := rt.currentResult
	if res == nil {
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "SkillAll event outside committed operation")
	}
	var issues []SkillFWIssue
	rt.visitEventSubscribersLocked(event.Name, false, func(owner *CombatFighter, deadOwner bool, spec SkillFWEffectSpec) bool {
		e := spec.Payload.All
		if !event.matchesOwner(owner, e.OwnerRole) {
			return false
		}
		// HERO-P1-13: 玄鸟梅莺 100 CP 强化 S3 声明「本次攻击不会获得能量」，拦截同施放自身 S2 回能。
		// 同时：梅莺 S2「有增益状态的友军攻击时」对梅莺自身攻击须以攻击前是否已有增益为准
		// （避免非满能 S3 在攻击后自挂〈防御力上升〉后倒推触发 S2 多回 CP）。
		if e.Action == SkillFWOpResource && owner == event.Actor && rt.Engine != nil {
			if stHA := rt.Engine.heroAuditState.Load(); stHA != nil {
				if stHA.meiyingNoCPGainActive {
					return false
				}
				switch spec.Key.Skill.ID {
				case 15017202, 15017204, 15017211, 15017212, 15017213, 15017214:
					if event.Name == "after-cast" && !stHA.meiyingCastActorHadBuff {
						return false
					}
				}
			}
		}
		idem := skillAllEventKey{res.CastID, res.SettlementID, event.Name, event.Causal, owner.skillFWActor, spec.Key}
		if rt.deliveredLocked(res, idem) {
			rt.traceSuppressed(res, owner.skillFWActor, spec.Key, event, "duplicate")
			return false
		}
		// Refusal is not delivery. Do not spend either the start marker or
		// the per-request causal key before capacity is available.
		if len(rt.pendingRequests)+rt.reactionDepth >= skillFWMaxDispatchDepth || len(res.Operations) >= skillFWMaxOperationSeq {
			issues = append(issues, skillFWLiveIssue(SkillFWCodeInvocationAborted, "reaction depth or sequence exhausted")...)
			return true
		}
		if event.Name == "battle-start" || event.Name == "wave-start" {
			scopeWave := int32(0)
			if event.Name == "wave-start" {
				scopeWave = rt.Engine.Wave
			}
			skey := skillAllStartKey{Owner: owner.skillFWActor, Key: spec.Key, Wave: scopeWave}
			if rt.allStartEmitted[skey] {
				return false
			}
			if rt.allStartEmitted == nil {
				rt.allStartEmitted = make(map[skillAllStartKey]bool)
			}
			rt.allStartEmitted[skey] = true
			// 去重：t216 战初通用能量通道若已处理同 (owner, skillID, b/w+wave)，SkillAll 不再重复叠加开局/每波能量
			// （避免 15000907/15000909 在 NewCombatEngineFromSquad 与 AdvanceWave 中与 t216 双算）。
			if e.Action == SkillFWOpResource && e.Audience == "self" {
				if rt.Engine.t216BSDone[rt.Engine.t216BattleStartKey(owner, spec.Key.Skill.ID, 'b')] ||
					rt.Engine.t216BSDone[rt.Engine.t216BattleStartKey(owner, spec.Key.Skill.ID, 'w')] {
					return false
				}
			}
			// HERO-P2-07a: 晓美焰开局〈绝对秩序〉(50412210) 若已由 t311/phase2b 挂载则去重不双挂。
			if e.Action == SkillFWOpApplyStatus && e.StateID == 50412210 && owner.HasBuff(50412210) {
				return false
			}
		}
		targets := rt.skillAllTargets(*e, owner, nil, event)
		if deadOwner && !rt.skillAllDeadOwnerTaggedExpiry(*e, owner, event, targets) && !rt.skillAllDeadOwnerDeathTrigger(*e, owner, event) {
			return false
		}

		if !rt.claimDeliveryLocked(res, idem) {
			rt.traceSuppressed(res, owner.skillFWActor, spec.Key, event, "duplicate")
			return false
		}
		if !rt.skillAllLimitAllows(owner.skillFWActor, spec.Key, *e) {
			rt.traceSuppressed(res, owner.skillFWActor, spec.Key, event, "limited")
			return false
		}
		step := SkillAllStep{Spec: spec, Owner: owner.skillFWActor, Event: event}
		op := SkillFWLiveOperation{Kind: e.Action, Effect: spec.Key, Targets: targets, Data: step}
		issues = append(issues, rt.executeEventLocked(res, native, step, op)...)
		return false
	})
	return issues
}

func (rt *SkillFWLiveRuntime) executeEventLocked(res *SkillFWLiveResult, native *SkillExecutionResult, step SkillAllStep, op SkillFWLiveOperation) []SkillFWIssue {
	if e := rt.Engine; e != nil && e.observations != nil {
		e.observeLocked(BattleEvent{Kind: "passive", Reason: step.Event.Name, Actor: int32(step.Owner.Pos), Skill: step.Spec.Key.Skill.ID})
	}
	parent := rt.skillFWOperationCursor
	var traceOp skillFWTraceScope
	rt.reactionDepth++
	defer func() {
		if traceOp.book != nil {
			traceOp.close("interrupted", nil)
		}
		rt.reactionDepth--
		rt.skillFWOperationCursor = parent
	}()
	entry := rt.beginOpLocked(res, op)
	if rt.trace != nil {
		traceOp = rt.traceOperation(res, op, entry)
	}
	issues := rt.skillAllExecute(op, res, native)
	if rt.trace != nil {
		traceOp.finishOperation(rt, res, entry.InvocationID, issues)
		traceOp = skillFWTraceScope{}
	}
	rt.finishOpLocked(res, step.Owner, entry, step.Event.Name+":"+step.Event.Causal, "live:SkillAll", false)
	return issues
}

// Owner comparisons intentionally use combat camp rather than exact side IDs.
func (event SkillAllEvent) matchesOwner(owner *CombatFighter, role string) bool {
	var subject *CombatFighter
	switch role {
	case "any":
		return true
	case "actor":
		return owner == event.Actor || event.Name == "battle-start" || event.Name == "wave-start"
	case "target":
		return owner == event.Target
	case "actor-enemy", "actor-ally", "actor-other-ally":
		subject = event.Actor
	case "target-enemy", "target-ally", "target-other-ally":
		subject = event.Target
	default:
		return false
	}
	if subject == nil {
		return false
	}
	ally := (owner.Side == SideEnemy) == (subject.Side == SideEnemy)
	switch role {
	case "actor-enemy", "target-enemy":
		return !ally
	case "actor-other-ally", "target-other-ally":
		return ally && owner != subject
	default:
		return ally
	}
}

// skillAllDeadOwnerTaggedExpiry 是死者 owner 的唯一放行条件：只允许**既有已核验冻结**的
// RemoveStatus 寿命清理在明确受益者上执行，别的一律继续跳过。
//
// 依据（原句 15200495「受到攻击后，为队友赋予攻击力上升，在下次攻击后解除。」）：
// 授予发生在受击事件、解除发生在**受益者自己的下一次完整攻击结束之后**，所以清理动作的
// 行为人（event.Actor）与状态生产者可以不是同一个人；生产者先死不能让这条寿命永远残留。
//
// 边界：
//   - 只认 Action=RemoveStatus、StateSource=tagged/tagged-holder、非空 ApplyTag，且 Source
//     是冻结定义里的 I18nExact + verified（不查可变表/名称）。
//   - 受益者必须是本次真实事件的行为人（活着、不是死者本人），且解析出的 targets 恰好就是它；
//     这样 Audience=self 之类指向生产者的写法不会被这里悄悄改成别的目标。
//   - 死者不会因此重新 grant/buff/damage：其它 Action、其它事件名、无 tag 的清理都不放行。
//   - 同 state 的其它 source/tag 由 skillAllRemoveStatus 的 tag+source 过滤与「本 cast 不自耗」
//     判定自然排除，这里不额外放宽。
func (rt *SkillFWLiveRuntime) skillAllDeadOwnerTaggedExpiry(e SkillAllEffect, owner *CombatFighter, event SkillAllEvent, targets []SkillFWActorRef) bool {
	if owner == nil || owner.IsDead == false {
		return false
	}
	if e.Action != SkillFWOpRemoveStatus || e.ApplyTag == "" {
		return false
	}
	if e.StateSource != "tagged" && e.StateSource != "tagged-holder" {
		return false
	}
	if e.Source.Kind != SkillFWSrcI18nExact || e.Source.State != SkillFWEvVerified {
		return false
	}
	if event.Actor == nil || event.Actor.IsDead || event.Actor == owner {
		return false
	}
	actor := rt.ActorLocked(event.Actor)
	return len(targets) == 1 && targets[0] == actor
}

type skillAllStartKey struct {
	Owner SkillFWActorRef
	Key   SkillFWEffectKey
	Wave  int32
}

func (rt *SkillFWLiveRuntime) skillAllDeadOwnerDeathTrigger(e SkillAllEffect, owner *CombatFighter, event SkillAllEvent) bool {
	return owner != nil && owner.IsDead && event.Name == "death" && e.Event == "death" && e.OwnerRole == "target" && owner == event.Target
}

// Visit in camp, position, slot and frozen effect order. Resolve each slot at
// delivery time because earlier callbacks can change bindings. Owner death is
// sampled once per owner. Death reactions and tagged expiry are filtered later.
// Returning true stops traversal, allowing probes to avoid executing effects.
func (rt *SkillFWLiveRuntime) visitEventSubscribersLocked(name string, livingOnly bool, visit func(*CombatFighter, bool, SkillFWEffectSpec) bool) bool {
	if rt == nil || rt.Definitions == nil || len(rt.programs) == 0 {
		return false
	}
	bit := skillAllEventBit(name)
	rt.ensureEventMasksLocked()
	if rt.eventMaskAll&bit == 0 {
		return false
	}
	var fighterBuf [12]*CombatFighter
	var slotBuf [8]int32
	for _, owner := range rt.fightersIntoLocked(fighterBuf[:0]) {
		if owner == nil || (livingOnly && owner.IsDead) {
			continue
		}
		deadOwner := owner.IsDead
		for _, slot := range skillFWLiveFighterSlotsInto(owner, slotBuf[:0]) {
			program, ok := rt.programs[skillFWLiveProgramKey{owner.skillFWActor, slot}]
			if !ok || owner.Skills[slot] != program.Source || program.EventMask&bit == 0 {
				continue
			}
			key := program.SkillKey
			if key.ID <= 0 {
				key = SkillFWLiveSkillKey(owner.usesEnemySkillDefinitions(), program.Skill.OverviewID, program.Skill.SkillLevel)
			}
			def, ok := rt.lookupSkillReadOnlyLocked(key)
			if !ok {
				continue
			}
			for _, spec := range def.Effects {
				e := spec.Payload.All
				if e == nil || e.Phase != "event" || e.Event != name {
					continue
				}
				if visit(owner, deadOwner, spec) {
					return true
				}
			}
		}
	}
	return false
}

func (rt *SkillFWLiveRuntime) hasPendingStartEventLocked(name string, scopeWave int32) bool {
	return rt.visitEventSubscribersLocked(name, true, func(owner *CombatFighter, _ bool, spec SkillFWEffectSpec) bool {
		return !rt.allStartEmitted[skillAllStartKey{Owner: owner.skillFWActor, Key: spec.Key, Wave: scopeWave}]
	})
}

func (rt *SkillFWLiveRuntime) hasInstalledEventLocked(name string) bool {
	return rt.visitEventSubscribersLocked(name, false, func(*CombatFighter, bool, SkillFWEffectSpec) bool { return true })
}

func (rt *SkillFWLiveRuntime) skillAllEmitSettlementEventLocked(reqKey string, actor *CombatFighter, event SkillAllEvent) {
	if rt == nil || rt.Definitions == nil {
		return
	}
	if rt.currentResult != nil {
		issues := rt.SkillAllEmitLocked(event, rt.currentResult.Native)
		rt.currentResult.Issues = append(rt.currentResult.Issues, issues...)
		return
	}
	reqActor := actor
	if reqActor == nil {
		for _, f := range rt.FightersLocked() {
			if f != nil {
				reqActor = f
				break
			}
		}
	}
	if reqActor == nil {
		return
	}
	req := rt.RequestLocked(reqKey, SkillFWBoundaryRoundAdvance, reqActor)
	rt.SkillFWRunSettlementLocked(req, func(*SkillFWLiveRuntime, SkillFWLiveRequest) (SkillFWLivePlan, []SkillFWIssue) {
		return SkillFWLivePlan{Operations: []SkillFWLiveOperation{{Kind: SkillFWOpTurnStart}}}, nil
	}, func(rt *SkillFWLiveRuntime, _ SkillFWLiveOperation, _ *SkillFWLiveResult) []SkillFWIssue {
		return rt.SkillAllEmitLocked(event, nil)
	}, func(*SkillFWLiveRuntime, *SkillFWLiveResult) []SkillFWIssue { return nil })
}

func (e *CombatEngine) applyBattleStartSkillAllLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	e.skillFullRefreshAllPassiveDerivedLocked()
	if e.skillFWLive == nil || e.skillFWLive.Definitions == nil {
		return
	}
	rt := e.skillFWLive
	if rt.hasPendingStartEventLocked("battle-start", 0) {
		rt.settlementSeq++
		rt.skillAllEmitSettlementEventLocked(fmt.Sprintf("skillall:battle-start:%d", rt.settlementSeq), nil, SkillAllEvent{Name: "battle-start", Causal: "battle-start"})
	}
	if rt.hasPendingStartEventLocked("wave-start", e.Wave) {
		rt.settlementSeq++
		rt.skillAllEmitSettlementEventLocked(fmt.Sprintf("skillall:wave-start:w%d:%d", e.Wave, rt.settlementSeq), nil, SkillAllEvent{Name: "wave-start", Causal: fmt.Sprintf("wave-%d", e.Wave)})
	}
}

func (rt *SkillFWLiveRuntime) skillAllEmitDeathLocked(actor, dying *CombatFighter) {
	if rt == nil || rt.Definitions == nil || dying == nil || rt.Engine == nil || rt.Engine.passivesDisabled {
		return
	}
	if !rt.hasInstalledEventLocked("death") {
		return
	}
	rt.settlementSeq++
	rt.skillAllEmitSettlementEventLocked(
		fmt.Sprintf("skillall:death:%s:%d", actorKey(dying), rt.settlementSeq),
		dying,
		SkillAllEvent{Name: "death", Causal: fmt.Sprintf("death:%s", actorKey(dying)), Actor: actor, Target: dying},
	)
}
