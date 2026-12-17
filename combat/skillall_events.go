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
	if rt.Definitions == nil || len(rt.programs) == 0 {
		return nil
	}
	bit := skillAllEventBit(event.Name)
	rt.ensureEventMasksLocked()
	if rt.eventMaskAll&bit == 0 {
		return nil
	}
	var issues []SkillFWIssue
	var fighterBuf [12]*CombatFighter
	var slotBuf [8]int32
	for _, owner := range rt.fightersIntoLocked(fighterBuf[:0]) {
		// t54：死者整体跳过是既有语义（死 owner 不得再 grant/buff/damage）。唯一例外是
		// 冻结的 tagged 寿命清理：它作用在**活着的事件行为人**身上，生产者已死也必须可达，
		// 否则 15200495「在下次攻击后解除」在生产者阵亡后永久残留。例外条件见
		// skillAllDeadOwnerTaggedExpiry，逐效果判定，不放宽其它动作/事件。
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
				if e == nil || e.Phase != "event" || e.Event != event.Name {
					continue
				}
				matches := e.OwnerRole == "any" || e.OwnerRole == "actor" && owner == event.Actor || e.OwnerRole == "target" && owner == event.Target
				if e.OwnerRole == "actor-enemy" && event.Actor != nil {
					matches = (owner.Side == SideEnemy) != (event.Actor.Side == SideEnemy)
				}
				if e.OwnerRole == "target-enemy" && event.Target != nil {
					matches = (owner.Side == SideEnemy) != (event.Target.Side == SideEnemy)
				}
				if e.OwnerRole == "actor-ally" && event.Actor != nil {
					matches = (owner.Side == SideEnemy) == (event.Actor.Side == SideEnemy)
				}
				if e.OwnerRole == "target-ally" && event.Target != nil {
					matches = (owner.Side == SideEnemy) == (event.Target.Side == SideEnemy)
				}
				if e.OwnerRole == "actor-other-ally" && event.Actor != nil {
					matches = owner != event.Actor && (owner.Side == SideEnemy) == (event.Actor.Side == SideEnemy)
				}
				if e.OwnerRole == "target-other-ally" && event.Target != nil {
					matches = owner != event.Target && (owner.Side == SideEnemy) == (event.Target.Side == SideEnemy)
				}
				if e.OwnerRole == "actor" && (event.Name == "battle-start" || event.Name == "wave-start") {
					matches = true
				}
				if !matches {
					continue
				}
				// HERO-P1-13: 玄鸟梅莺 100 CP 强化 S3 声明「本次攻击不会获得能量」，拦截同施放自身 S2 回能。
				if e.Action == SkillFWOpResource && owner == event.Actor && rt.Engine != nil {
					if stHA := rt.Engine.heroAuditState.Load(); stHA != nil && stHA.meiyingNoCPGainActive {
						continue
					}
				}
				if event.Name == "battle-start" || event.Name == "wave-start" {
					scopeWave := int32(0)
					if event.Name == "wave-start" {
						scopeWave = rt.Engine.Wave
					}
					skey := skillAllStartKey{Owner: owner.skillFWActor, Key: spec.Key, Wave: scopeWave}
					if rt.allStartEmitted[skey] {
						continue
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
							continue
						}
					}
					// HERO-P2-07a: 晓美焰开局〈绝对秩序〉(50412210) 若已由 t311/phase2b 挂载则去重不双挂。
					if e.Action == SkillFWOpApplyStatus && e.StateID == 50412210 && owner.HasBuff(50412210) {
						continue
					}
				}
				targets := rt.skillAllTargets(*e, owner, nil, event)
				if deadOwner && !rt.skillAllDeadOwnerTaggedExpiry(*e, owner, event, targets) && !rt.skillAllDeadOwnerDeathTrigger(*e, owner, event) {
					continue
				}
				idem := skillAllEventKey{res.CastID, res.SettlementID, event.Name, event.Causal, owner.skillFWActor, spec.Key}
				if rt.allEvents[idem] {
					continue
				}
				if rt.allEvents == nil {
					rt.allEvents = make(map[skillAllEventKey]bool)
				}
				rt.allEvents[idem] = true
				if !rt.skillAllLimitAllows(owner.skillFWActor, spec.Key, *e) {
					continue
				}
				op := SkillFWLiveOperation{Kind: e.Action, Effect: spec.Key, Targets: targets, Data: SkillAllStep{Spec: spec, Owner: owner.skillFWActor, Event: event}}
				rt.invocationSeq++
				invocation := rt.invocationSeq
				res.Operations = append(res.Operations, SkillFWOp{Seq: uint16(len(res.Operations) + 1), Kind: op.Kind, Effect: spec.Key, InvocationID: invocation, Targets: targets})
				issues = append(issues, rt.skillAllExecute(op, res, native)...)
				rt.eventSeq++
				res.Events = append(res.Events, SkillFWEventRecord{Seq: rt.eventSeq, CastID: res.CastID, Actor: owner.skillFWActor, TriggerOwner: owner.skillFWActor, Source: spec.Key, CausalKey: fmt.Sprintf("%s:%s", event.Name, event.Causal), ExecutorID: "live:SkillAll"})
			}
		}
	}
	return issues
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

func (rt *SkillFWLiveRuntime) hasPendingStartEventLocked(name string, scopeWave int32) bool {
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
		if owner == nil || owner.IsDead {
			continue
		}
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
				skey := skillAllStartKey{Owner: owner.skillFWActor, Key: spec.Key, Wave: scopeWave}
				if !rt.allStartEmitted[skey] {
					return true
				}
			}
		}
	}
	return false
}

func (rt *SkillFWLiveRuntime) hasInstalledEventLocked(name string) bool {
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
		if owner == nil {
			continue
		}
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
				if e := spec.Payload.All; e != nil && e.Phase == "event" && e.Event == name {
					return true
				}
			}
		}
	}
	return false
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
