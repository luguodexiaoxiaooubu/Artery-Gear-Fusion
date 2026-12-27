package combat

// SkillFW live 6017 施法流水线（t4）。真实施法只有一条控制流：
// ExecuteSkill / ExecuteExtraSkill / 锁内 named-override / forced+explicit casts
// 四个入口全部进入 SkillFWLiveRuntime.SkillFWRunCastLocked 的
// Prepare → 唯一 CastCommit（CP/HP/CD/行动标记）→ 有序 typed Operation → Project。
// 旧 2000 行整请求执行器已按业务阶段分解；每个阶段是独立 Operation，拥有明确 owner，
// 没有任何 Operation 转载旧整请求执行器，也没有 legacy fallback。

import (
	"fmt"
	"log"

	"server/config"
	"server/pb"
)

// 本文件拥有的 typed stage 常量与载荷。
const (
	SkillFWLiveStageOpen      = "open"
	SkillFWLiveStagePreDispel = "pre-dispel"
	SkillFWLiveStageSpecial   = "special"
	SkillFWLiveStageAfterCast = "after-cast"
)

// SkillFWLiveOpenStep 是「施放准备落地」：拒绝后不得触发的开门/抑制/目标定格。
type SkillFWLiveOpenStep struct{}

// SkillFWLivePreDispelStep 是「命中前驱散/解控与攻击前授予」。
type SkillFWLivePreDispelStep struct{}

// SkillFWLiveSpecialStep 是「特殊技型分流」（变身/召唤/追击/比例回血）。
type SkillFWLiveSpecialStep struct{}

// SkillFWLiveHitStep 是「数值与命中」阶段（段表、暴击、减免、护盾、掉落血）。
type SkillFWLiveHitStep struct{}

// SkillFWLiveResourceStep 是「伤害派生收益」阶段（by_damage 回血/伤害盾/友军治疗）。
type SkillFWLiveResourceStep struct{}

// SkillFWLiveApplyStep 是「状态与BUFF落点」阶段（段内 cast、lvNPassive、主动技 buff）。
type SkillFWLiveApplyStep struct{}

// SkillFWLiveCDResetStep 是「冷却域」阶段：具名/合成技能的 CD 重置与写回。
type SkillFWLiveCDResetStep struct{}

// SkillFWLiveObserverStep 是「施放域被动观察者/反应」阶段（暴击/击杀/偏斜族、推条、追加回合）。
type SkillFWLiveObserverStep struct{}

// SkillFWLiveAfterCastStep 是「收尾」阶段（充能、冷却下发、胜负、行动权重置）。
type SkillFWLiveAfterCastStep struct{}

// SkillFWLiveFloatingStep settles the player support strike before projection.
type SkillFWLiveFloatingStep struct{}

// skillFWLiveCastContext 是一次施放的执行上下文。它只持有本次请求的派生数据与
// 事实（绝不是权威战斗副本）：权威单位/技能/BUFF 始终是 *CombatFighter 本体。
type skillFWLiveCastContext struct {
	ordinaryAssistAttempted                           bool
	castMustCrit, castCannotCrit, castCounterElement  bool // compiled exact damage modifiers, frozen per cast
	lobeliaStoryOrbital                               bool // 15004283 切换到天基武器 11004284（必暴/100%贯防/跳过常规减益）
	e                                                 *CombatEngine
	skillIdx                                          int32
	targetPos                                         int32
	casts                                             []BuffCast
	isExtraAction                                     bool
	extraPaysEnergy                                   bool
	explicitCasts                                     bool
	override                                          *CombatSkill
	actor                                             *CombatFighter
	prevActor                                         *CombatFighter
	frame                                             combatCastFrame
	derived, started, nested, wasInStage, wasSuppress bool
	awakenGain                                        int32
	gain                                              []SkillFWCommitLine
	liveSkill, pierceSkill                            *CombatSkill
	res                                               *SkillExecutionResult
	refuse                                            *SkillExecutionResult
	abortState                                        bool
	t125SuppressActive                                bool
	cdOutOfSlot                                       bool
	allowZeroSumPassiveTest                           bool
	sk                                                *CombatSkill
	rates                                             []float64
	amount                                            int32
	boxType                                           int32
	targetOnly                                        int32
	t125RatePct                                       float64
	segSumEff                                         float64
	h05PrishiaStrong                                  bool
	tauntTarget                                       *CombatFighter
	supportSkill                                      bool
	healSkill                                         bool
	targets                                           []*CombatFighter
	castTargets                                       []*CombatFighter
	selectedAlly                                      *CombatFighter
	specialDone                                       bool
	morphWithAttack                                   bool
	h05CounterHolders                                 []*CombatFighter
	conditionalCounterAllowed                         *bool
	damageTargets                                     []*CombatFighter
	deflectedTargets                                  map[*CombatFighter]bool
	dodgedTargets                                     map[*CombatFighter]bool
	castCrit                                          *t50CastCrit
	castCritOccurred                                  bool
	directKills                                       int
	damageDealtTotal                                  int64
	absorbedByShield                                  bool
	postActionProceeding                              float32
	l03StunLanded                                     bool
}

// executeSkillWithOverrideLocked 是四个施法入口（6017 / 额外行动 / 锁内 named-override /
// forced+explicit casts）的唯一实现：入口只做准入（身份、段窗口、行动权发布、
// t113xx 计数 defer）并持有稳定请求身份，业务阶段全部由 live runtime 驱动。
func (e *CombatEngine) executeSkillWithOverrideLocked(agID int32, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool, skill *CombatSkill) *SkillExecutionResult {
	return e.executeSkillInputLocked(SkillFWLiveCastInput{
		ActorID: agID, SkillIndex: skillIdx, TargetPosition: targetPos,
		ForcedCasts: casts, Extra: isExtraAction, Explicit: explicitCasts, Override: skill,
	})
}

func (e *CombatEngine) executeSkillInputLocked(input SkillFWLiveCastInput) *SkillExecutionResult {
	rt := e.SkillFWLiveLocked()
	rt.compatRequestSeq++
	key := fmt.Sprintf("compat:b%d:r%d", e.BattleID, rt.compatRequestSeq)
	return e.skillFWCastRequestLocked(key, input)
}

func (e *CombatEngine) executeSkillWithOverrideForActorLocked(actor *CombatFighter, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool, skill *CombatSkill) *SkillExecutionResult {
	return e.executeSkillInputForActorLocked(actor, SkillFWLiveCastInput{
		SkillIndex: skillIdx, TargetPosition: targetPos,
		ForcedCasts: casts, Extra: isExtraAction, Explicit: explicitCasts, Override: skill,
	})
}

func (e *CombatEngine) executeSkillInputForActorLocked(actor *CombatFighter, input SkillFWLiveCastInput) *SkillExecutionResult {
	if e == nil || actor == nil {
		return &SkillExecutionResult{ErrorCode: 1001, TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
	}
	rt := e.SkillFWLiveLocked()
	rt.BeginBattleLocked()
	ref, ok := rt.LiveActorRefLocked(actor)
	if !ok {
		return &SkillExecutionResult{ErrorCode: 1001, TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
	}
	input.ActorID, input.ActorRef, input.ActorRefBound = actor.ID, ref, true
	return e.executeSkillInputLocked(input)
}

// SkillFWExecuteCastLocked 是入口自带稳定 Key 的施法入口：调用方必须原样保存该 Key
// 与首次 Request（CORE 契约第 1 条）。t5 的生产入口与幂等用例都走这里。
func (e *CombatEngine) SkillFWExecuteCastLocked(key string, agID int32, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool, skill *CombatSkill) *SkillExecutionResult {
	return e.skillFWCastRequestCoreLocked(key, SkillFWLiveCastInput{
		ActorID: agID, SkillIndex: skillIdx, TargetPosition: targetPos,
		ForcedCasts: casts, Extra: isExtraAction, Explicit: explicitCasts, Override: skill,
	}, true)
}

func (e *CombatEngine) SkillFWExecuteCastForActorLocked(key string, actorID int32, actorRef SkillFWActorRef, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool, skill *CombatSkill) *SkillExecutionResult {
	return e.skillFWCastRequestLocked(key, SkillFWLiveCastInput{
		ActorID: actorID, ActorRef: actorRef, ActorRefBound: true, SkillIndex: skillIdx, TargetPosition: targetPos,
		ForcedCasts: casts, Extra: isExtraAction, Explicit: explicitCasts, Override: skill,
	})
}

func (e *CombatEngine) skillFWCastRequestLocked(key string, input SkillFWLiveCastInput) *SkillExecutionResult {
	return e.skillFWCastRequestCoreLocked(key, input, false)
}

func (e *CombatEngine) skillFWCastRequestCoreLocked(key string, input SkillFWLiveCastInput, allowZeroSumPassiveTest bool) *SkillExecutionResult {
	e.enterTextDescScopeLocked()
	defer e.exitTextDescScopeLocked()
	rt := e.SkillFWLiveLocked()
	agID, actorRef, explicitActor := input.ActorID, input.ActorRef, input.ActorRefBound
	skillIdx, targetPos, override := input.SkillIndex, input.TargetPosition, input.Override
	isExtraAction := input.Extra
	input.ForcedCasts = append([]BuffCast(nil), input.ForcedCasts...)
	input.Override = skillFWCloneLiveSkill(override)
	if native, hit := rt.replayNativeLocked(key, input); hit {
		if native == nil {
			return &SkillExecutionResult{ErrorCode: 1001}
		}
		return native
	}
	// A nested rejection must not overwrite the still-running parent below.
	if admission := rt.admissionIssue(skillFWRequestID{liveCastRequest, key}); len(admission) != 0 {
		if rt.trace != nil {
			rt.traceOpen(SkillFWTraceEntry{Kind: "cast", Actor: actorRef}).close("aborted", admission)
		}
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	rt.BeginBattleLocked()
	var actor *CombatFighter
	if explicitActor {
		resolved, ok := rt.FighterLocked(actorRef)
		if ok && !resolved.IsDead && resolved.ID == agID {
			actor = resolved
		}
	} else {
		actor = e.fighterByID(agID)
	}
	if actor == nil {
		rejected := &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		rt.casts[key] = SkillFWLiveResult{Request: SkillFWLiveRequest{Key: key, Boundary: SkillFWBoundaryCastRequest, Actor: actorRef, CastInput: &input}, Native: rejected, Terminal: SkillFWTerminalAborted, Issues: skillFWLiveIssue(SkillFWCodeMissingRow, "cast actor is absent, dead, foreign or stale")}
		if rt.trace != nil {
			rt.traceOpen(SkillFWTraceEntry{Kind: "cast", Actor: actorRef}).close("aborted", rt.casts[key].Issues)
		}
		return rejected
	}
	if !explicitActor {
		actorRef, _ = rt.LiveActorRefLocked(actor)
	}
	rt.installChangedBindingsLocked()
	res := &SkillExecutionResult{ActorPos: actor.Position, ActorSide: actor.Side, SkillIdx: skillIdx, TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
	ctx := &skillFWLiveCastContext{
		e: e, skillIdx: skillIdx, targetPos: targetPos, casts: input.ForcedCasts,
		isExtraAction: isExtraAction, extraPaysEnergy: input.ExtraPaysEnergy, explicitCasts: input.Explicit,
		override: override, actor: actor, prevActor: e.CurrentActor, res: res,
		allowZeroSumPassiveTest: allowZeroSumPassiveTest,
	}
	req := rt.RequestLocked(key, SkillFWBoundaryCastRequest, actor)
	req.CastInput = &input
	live := func() SkillFWLiveResult {
		defer func() {
			if ctx.started {
				rt.castDepth--
				e.popCastFrameLocked(ctx)
				e.logTurnEndLocked(ctx.actor, ctx.sk, ctx.targetPos, ctx.isExtraAction, ctx.nested, ctx.res)
				if isExtraAction || ctx.nested {
					e.CurrentActor = ctx.prevActor
				}
			}
		}()
		return rt.SkillFWRunCastLocked(req, func(rt *SkillFWLiveRuntime, req SkillFWLiveRequest) (SkillFWLivePlan, []SkillFWIssue) {
			return e.skillFWCastPrepareLocked(ctx, rt)
		}, func(rt *SkillFWLiveRuntime, op SkillFWLiveOperation, out *SkillFWLiveResult) []SkillFWIssue {
			if _, ok := op.Data.(SkillAllStep); ok {
				// 192「仅造成伤害」opt-in：抑制 192 自身 dynamic provider 产生的 typed
				// 非伤害 op（状态/CD/推条…），避免按 ID 回读的状态仍被施加；真实 HitStep
				// 与目标受击 observer 由下面原生分派照常执行，不受影响。
				if e.damageOnlyCast && op.Kind != SkillFWOpDamage {
					return nil
				}
				issues := rt.skillAllExecute(op, out, ctx.res)
				e.refreshStagePostStatesLocked()
				return issues
			}
			return e.skillFWCastStepLocked(ctx, op)
		}, func(rt *SkillFWLiveRuntime, out *SkillFWLiveResult) []SkillFWIssue {
			// These action-end observers belonged to the old wrapper's defers. They now
			// run exactly once, only after a committed operation has opened the stage.
			if ctx.started {
				if ctx.pierceSkill != nil {
					e.t11303ApplyPierceModule(actor, ctx.pierceSkill)
				}
				e.t11302OnAnyActionEnd()
				t11302ClearAfterOwnAttackSkill(actor, skillIdx)
			}
			// t45 + Phase1C P1-14：必须先落地本帧 after-action 自身推条余量，再构包 6018 快照，
			// 避免 6018 回包里的行动条滞后一帧。
			if rt.castDepth <= 1 {
				e.skillAllFlushSelfGaugePending(out, actor)
			}
			out.Native = ctx.res
			if !ctx.nested {
				e.LastSkillRes = ctx.res
				out.Push = e.buildRoundSkillPushLocked()
				ctx.res.roundPushCastKey = key
			}
			return nil
		})
	}()
	// t45：同 actor 的嵌套子施放（追加施放/受击反击等）若在子帧投影就落地，
	// 会被父帧随后的 actor.Proceeding=0 再抹一次。父帧尚未清零时把子帧余量转交
	// 父帧 pending，由父帧收尾一次补回；父帧已清零或换 actor 时子帧值本就存活，
	// 只清除子帧余量、绝不二次补加。
	if ctx.nested {
		child := rt.casts[key]
		if child.PendingSelfGauge != 0 {
			if parent := rt.currentResult; parent != nil && parent.Request.Actor == child.PendingSelfGaugeActor && !parent.SelfGaugeResetDone && !e.isCurrentExtraTurnActorLocked(actor) {
				parent.PendingSelfGauge += child.PendingSelfGauge
				parent.PendingSelfGaugeActor = child.PendingSelfGaugeActor
			}
			child.PendingSelfGauge, child.PendingSelfGaugeActor = 0, SkillFWActorRef{}
			rt.casts[key] = child
		}
	}
	if live.Native == nil {
		if ctx.refuse != nil {
			live.Native = ctx.refuse
		} else {
			ctx.res.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_SysError)
			live.Native = ctx.res
		}
		rt.casts[key] = live
	}
	if ctx.started {
		rt.installChangedBindingsLocked()
	}
	if ctx.started && !ctx.nested && !isExtraAction && e.BattleType == 18 && !e.shadowSim {
		e.observeRTACastLocked(actor, ctx.sk, ctx.targetPos, live.Native)
	}
	return live.Native
}

// skillFWCastPrepareLocked 只读地完成准入后的全部派生：技能/形态选择、门控、
// cast 级费用行、目标池；它按序产出 typed 操作，绝不执行任何业务写点。
func (e *CombatEngine) skillFWCastPrepareLocked(ctx *skillFWLiveCastContext, rt *SkillFWLiveRuntime) (SkillFWLivePlan, []SkillFWIssue) {
	actor, res := ctx.actor, ctx.res
	skillIdx, targetPos := ctx.skillIdx, ctx.targetPos
	skill, isExtraAction := ctx.override, ctx.isExtraAction
	sayaPrelude := isExtraAction && skill != nil && isSayaPrelude(skill.OverviewID)
	paidExtra := isExtraAction && (sayaPrelude || ctx.extraPaysEnergy)
	var plan SkillFWLivePlan

	sk, tauntTarget, selIssues := e.prepareCastSelectSkillAndTauntLocked(ctx, actor, skillIdx, skill, sayaPrelude)
	if len(selIssues) > 0 {
		return plan, selIssues
	}
	// Resolve the selected (including taunt replacement) skill through the
	// installed immutable definition, final binding and economy before any gate.
	ctx.sk = sk
	slot, owned := skillFWLiveOwnedSlot(actor, sk)
	ctx.derived = !owned
	if owned {
		ctx.skillIdx = slot
		ctx.liveSkill = actor.Skills[slot]
	}
	effective := rt.RequestLocked("prepare", SkillFWBoundaryCastRequest, actor)
	effective.Skill = SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
	program, definition, economy, issues := rt.resolveProgramLocked(ctx, effective)
	if skillFWHasBlockingIssue(issues) {
		return plan, issues
	}
	sk = skillFWCloneLiveSkill(&program.Skill)
	if owned {
		sk.CurrentCD = ctx.liveSkill.CurrentCD
	}
	applyMissingDisplayIDsLocked(actor, sk)
	ctx.gain = append([]SkillFWCommitLine(nil), economy.Gain...)

	if gateIssues := e.prepareCastCheckGatesAndUpfrontCostLocked(ctx, actor, sk, isExtraAction, paidExtra, &plan); len(gateIssues) > 0 {
		return plan, gateIssues
	}

	rates, amount, boxType, targetOnly, t125RatePct, segSumEff, h05PrishiaStrong := e.prepareCastSelectBranchLocked(ctx, actor, sk, res)

	pool := TargetPoolForBoxType(boxType, actor.Side, e.Players, e.Enemies)
	supportSkill := boxType != 1
	healSkill := supportSkill && sk != nil && sk.Heals
	targets, selectedAlly, targetPos, morphWithAttack, targetIssues := e.prepareCastResolveTargetsLocked(ctx, actor, sk, tauntTarget, pool, amount, boxType, targetOnly, targetPos, supportSkill, healSkill, rates, segSumEff, h05PrishiaStrong)
	if len(targetIssues) > 0 {
		return plan, targetIssues
	}
	castTargets := targets

	if paidExtra {
		plan.Cost = append(plan.Cost, SkillFWCommitLine{Kind: SkillFWCommitCP, Amount: sk.Cost, Source: "cost:overview"})
	}
	if !isExtraAction && !sk.IsPassive {
		plan.Cost = append(plan.Cost, economy.Cost...)
		if sk.Cooldown > 0 {
			if owned {
				plan.Cost = append(plan.Cost, SkillFWCommitLine{Kind: SkillFWCommitCD, Amount: sk.Cooldown, Source: "cd:" + skillFWLiveSlotString(slot)})
			} else {
				ctx.cdOutOfSlot = true
			}
		}
		if !e.isCurrentExtraTurnActorLocked(actor) {
			plan.Cost = append(plan.Cost, SkillFWCommitLine{Kind: SkillFWCommitActionMark})
		}
	}

	ctx.sk = sk
	ctx.rates, ctx.amount, ctx.boxType, ctx.targetOnly = rates, amount, boxType, targetOnly
	ctx.morphWithAttack = morphWithAttack
	ctx.t125RatePct, ctx.segSumEff, ctx.h05PrishiaStrong = t125RatePct, segSumEff, h05PrishiaStrong
	ctx.tauntTarget, ctx.supportSkill, ctx.healSkill = tauntTarget, supportSkill, healSkill
	ctx.targets, ctx.castTargets, ctx.selectedAlly = targets, castTargets, selectedAlly

	refs := make([]SkillFWActorRef, 0, len(targets))
	for _, tgt := range targets {
		if tgt != nil {
			refs = append(refs, rt.ActorLocked(tgt))
		}
	}
	var castPrimary SkillFWActorRef
	for _, ref := range refs {
		target, valid := rt.FighterLocked(ref)
		if !valid || target.IsDead {
			continue
		}
		if castPrimary == (SkillFWActorRef{}) {
			castPrimary = ref
		}
		if target.Position == targetPos {
			castPrimary = ref
			break
		}
	}
	if ctx.extraPaysEnergy && castPrimary == (SkillFWActorRef{}) {
		return plan, skillFWLiveIssue(SkillFWCodeMissingRow, "paid extra action has no living target")
	}

	ops := prepareCastBuildOperations(ctx, definition, actor, refs, sk, isExtraAction)
	frozenRules := SkillFWCloneRuleVersion(definition.RuleVersion)
	frozenRules.FrozenAt = rt.Loadout.Rules.FrozenAt
	return SkillFWLivePlan{
		Primary:      castPrimary,
		Attack:       !supportSkill && !healSkill,
		DesignSingle: amount == 1,
		DesignGroup:  amount > 1 || amount == -1,
		Cost:         plan.Cost,
		Operations:   ops,
		Context:      ctx,
		Rules:        frozenRules,
		Definition:   definition,
		Binding:      SkillFWCloneFinalBinding(program.Binding),
	}, nil
}

func (e *CombatEngine) prepareCastSelectSkillAndTauntLocked(ctx *skillFWLiveCastContext, actor *CombatFighter, skillIdx int32, skill *CombatSkill, sayaPrelude bool) (*CombatSkill, *CombatFighter, []SkillFWIssue) {
	var sk *CombatSkill
	if skill != nil {
		sk = skill
	} else {
		var ok bool
		sk, ok = actor.Skills[skillIdx]
		if !ok {
			for _, s := range actor.Skills {
				if s != nil && s.OverviewID == skillIdx {
					sk = s
					ok = true
					break
				}
			}
		}
		if !ok && skillIdx > 10000000 {
			if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
				if rs := cfgMgr.ResolveSkill(skillIdx, 1); rs != nil {
					sk = skillFromResolved(rs)
					ok = true
				}
			}
		}
		if !ok {
			sk = ChooseSkillFor(actor)
		}
	}
	if sk == nil {
		log.Printf("[COMBAT] 无技能可施放 battleId=%d agID=%d idx=%d", e.BattleID, actor.ID, skillIdx)
		ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		return nil, nil, skillFWLiveIssue(SkillFWCodeMissingRow, "actor has no castable skill")
	}
	if !ctx.allowZeroSumPassiveTest && sk.IsPassive && (sk.SumID <= 0 || sk.BranchID <= 0) {
		log.Printf("[COMBAT] 被动技能无合法展示行禁止主动/额外施放 battleId=%d agID=%d idx=%d ov=%d sum=%d branch=%d",
			e.BattleID, actor.ID, skillIdx, sk.OverviewID, sk.SumID, sk.BranchID)
		ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		return nil, nil, skillFWLiveIssue(SkillFWCodeMissingRow, "passive skill has no castable sum/branch")
	}
	// t250：5107 挑衅 —— 非反击域强制普攻并转向挑衅源。
	var tauntTarget *CombatFighter
	if !e.executingCounter && !sayaPrelude {
		if taunter := e.tauntSourceLocked(actor); taunter != nil && taunter.Side != actor.Side {
			if sk == nil || sk.IsPassive || sk.SkillPos != 1 {
				if basic := chooseBasicAttack(actor); basic != nil {
					sk = basic
				}
			}
			tauntTarget = taunter
		}
	}
	return sk, tauntTarget, nil
}

func (e *CombatEngine) prepareCastCheckGatesAndUpfrontCostLocked(ctx *skillFWLiveCastContext, actor *CombatFighter, sk *CombatSkill, isExtraAction, paidExtra bool, plan *SkillFWLivePlan) []SkillFWIssue {
	// t68/t35：5103 技能干扰及 Rogue 106001 仅普攻限制执行门控。
	// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-06b: 被动反击反应（isExtraAction 且
	// e.executingCounter 或 stageParam==3，如克拉丽斯 S3 15012003「接替战斗」）
	// 不受主动技〈技能干扰〉(5103) 沉默拦截。
	stHA := e.heroAuditState.Load()
	isCounterReaction := isExtraAction && (e.executingCounter || (stHA != nil && stHA.extraActionStageParam == 3))
	if actor != nil && e.rogue104001IsStandbyLocked(actor) {
		ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "cast refused: rogue 104001 standby")
	}
	if sk != nil && !sk.IsPassive && ((sk.SkillPos > 1 && !isCounterReaction && fighterHasSkillLock(actor)) || (actor != nil && actor.RogueBasicOnly && isNonBasicSkill(sk))) {
		ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "cast refused: skill lock or basic-only")
	}
	// t40：主动技能冷却门控。
	if sk != nil && !sk.IsPassive && !isExtraAction && sk.SkillPos > 1 && sk.CurrentCD > 0 {
		log.Printf("[COMBAT] 技能冷却中拒绝 battleId=%d side=%s pos=%d ov=%d cd=%d",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID, sk.CurrentCD)
		ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "cast refused: cooldown not ready")
	}
	// BUG-SP-01：被动触发前置门控（如 SP 苏利尔 S2 15022002/04/11..14 需触发过被动救人方可使用 1 次）。
	if sk != nil && !sk.IsPassive && !isExtraAction && !CanCastSpecialGate(actor, sk) {
		log.Printf("[COMBAT] 技能前置触发条件未满足拒绝 battleId=%d side=%s pos=%d ov=%d",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID)
		ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "cast refused: special passive-trigger precondition not met")
	}
	// t35：配表 cost 真实消耗门控。
	if ctx.extraPaysEnergy && (sk.IsPassive || sk.Cost <= 0) {
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "paid extra action requires an active skill with a configured energy cost")
	}
	if !sk.IsPassive && (!isExtraAction || paidExtra) && sk.Cost > 0 && (!normalCastSuppressesOverviewCost(sk) || paidExtra) {
		if actor.CP < sk.Cost {
			log.Printf("[COMBAT] 技能能量不足 battleId=%d side=%s pos=%d ov=%d cost=%d cp=%d",
				e.BattleID, actor.Side, actor.Position, sk.OverviewID, sk.Cost, actor.CP)
			ctx.refuse = &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError), TargetHits: []TargetHit{}, DeadUnits: []DeadUnit{}}
			return skillFWLiveIssue(SkillFWCodeUnknownDomain, "cast refused: insufficient CP")
		}
	}
	// B03-G05（t21）：HP 费用与能量费同一时点，作为 CastCommit 的唯一 HP 行。
	if !isExtraAction && sk != nil && !sk.IsPassive && actor.HP > 1 {
		if pct, ok := b03W05HPCostPct(sk.OverviewID, sk.SkillLevel); ok {
			cost := max(int32(float64(actor.HP)*pct/100.0), 1)
			if actor.HP-cost < 1 {
				cost = actor.HP - 1
			}
			plan.Cost = append(plan.Cost, SkillFWCommitLine{Kind: SkillFWCommitHP, Amount: cost, Source: "b03w05:hp"})
			log.Printf("[B03] 消耗生命值 ov=%d lv=%d 消耗=%d 剩余=%d/%d", sk.OverviewID, sk.SkillLevel, cost, actor.HP-cost, actor.MaxHP)
		}
	}
	return nil
}

// prepareCastSelectBranchLocked 只覆写本次施放 locals 与 res 展示 ID，绝不动 sk 槽位指针（t219 R1）。
func (e *CombatEngine) prepareCastSelectBranchLocked(ctx *skillFWLiveCastContext, actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) (rates []float64, amount, boxType, targetOnly int32, t125RatePct, segSumEff float64, h05PrishiaStrong bool) {
	rates = []float64{1.0}
	amount = 1
	boxType = 1
	if sk == nil {
		return
	}
	if len(sk.Rates) > 0 {
		rates = sk.Rates
	}
	amount = sk.TargetAmount
	boxType = sk.BoxType
	targetOnly = sk.TargetOnly
	res.SkillOvID = sk.OverviewID
	res.SkillSumID = sk.SumID
	res.SkillBranchID = sk.BranchID
	res.SkillLevel = sk.SkillLevel
	segSumEff = sk.SegSumRaw
	if sk.OverviewID == h05PrishiaS1Awaken {
		h05PrishiaStrong = H05PrishiaS1AwakenStrong(actor)
	}
	branchSelected := false
	if form, formOK := formSelectForCast(actor, sk); formOK {
		rates, amount, targetOnly = form.Rates, form.Amount, form.TargetOnly
		res.SkillSumID, res.SkillBranchID = form.SumID, form.BranchID
		segSumEff = sumFloatSlice(rates)
		branchSelected = true
	}
	if alt, altOK := batch8FormSelectForCast(sk); altOK {
		rates, amount, targetOnly = alt.Rates, alt.Amount, alt.TargetOnly
		res.SkillSumID, res.SkillBranchID = alt.SumID, alt.BranchID
		segSumEff = sumFloatSlice(rates)
		branchSelected = true
	}
	if l05, l05OK := b03L05FormChoiceForSkill(sk.OverviewID, sk.SkillLevel); l05OK {
		rates, amount, targetOnly = l05.Rates, l05.Amount, l05.TargetOnly
		res.SkillSumID, res.SkillBranchID = l05.SumID, l05.BranchID
		segSumEff = sumFloatSlice(rates)
		branchSelected = true
	}
	if b5, b5OK := e.selectBatch5MultiSumBranchLocked(actor, sk); b5OK {
		amount, boxType, targetOnly = b5.TargetAmount, b5.BoxType, b5.TargetOnly
		res.SkillSumID, res.SkillBranchID = b5.SumID, b5.BranchID
		// 严格保持切换演出分支前后伤害总值不变：沿用默认分支 Σ=1.0 段表计算总伤
		// （消除 14 段非二进小数如 15011301 13011318 的 1-ULP 截断与低伤逐段保底 1 膨胀；
		// 6018 协议不发 SegValues，客户端按 skillbranchid 查 SkillbranchData_Xls.SkillsSeg 自行拆段）。
		if defBr, defOK := selectDefaultMultiSumBranch(sk.SumBranches); defOK {
			rates = defBr.Rates
			segSumEff = defBr.SegSumRaw
		} else {
			rates = b5.Rates
			segSumEff = b5.SegSumRaw
		}
		branchSelected = true
	}
	if !branchSelected {
		if d1Rates, d1OK := batch8AwakeNumericRatesForCast(sk); d1OK {
			rates = d1Rates
			segSumEff = sumFloatSlice(rates)
			branchSelected = true
		}
	}
	if gate, gateOK := h05PrishiaS1AwakenTargetGate(actor, sk, h05PrishiaStrong); gateOK {
		rates, amount, targetOnly = gate.Rates, gate.Amount, gate.TargetOnly
		res.SkillSumID, res.SkillBranchID = gate.SumID, gate.BranchID
		segSumEff = gate.SegSum
		branchSelected = true
	}
	if gate, gateOK := meiyingS3BranchGate(actor, sk); gateOK {
		rates, amount, targetOnly = gate.Rates, gate.Amount, gate.TargetOnly
		res.SkillSumID, res.SkillBranchID = gate.SumID, gate.BranchID
		segSumEff = gate.SegSum
		branchSelected = true
	}
	if jessie, jOK := heroBatch06JessieS3BranchForCast(actor, sk); jOK {
		rates = jessie.Rates
		res.SkillSumID, res.SkillBranchID = jessie.SumID, jessie.BranchID
		segSumEff = sumFloatSlice(rates)
		branchSelected = true
	}
	if !branchSelected && len(sk.SumBranches) > 1 && (sk.OverviewID == 15012701 || sk.OverviewID == 15017901) {
		wantAOE := false
		if sk.OverviewID == 15012701 {
			if s3 := t12SkillByOverview(actor, 15012703); s3 != nil && s3.CurrentCD > 0 {
				wantAOE = true
			} else if s3a := t12SkillByOverview(actor, 15012704); s3a != nil && s3a.CurrentCD > 0 {
				wantAOE = true
			}
		} else if sk.OverviewID == 15017901 {
			wantAOE = e.t290InkResonateLocked(actor, sk)
		}
		for _, br := range sk.SumBranches {
			if (wantAOE && br.TargetAmount == -1) || (!wantAOE && br.TargetAmount == 1) {
				rates, amount, boxType, targetOnly = br.Rates, br.TargetAmount, br.BoxType, br.TargetOnly
				res.SkillSumID, res.SkillBranchID = br.SumID, br.BranchID
				segSumEff = br.SegSumRaw
				branchSelected = true
				break
			}
		}
	}
	if br, orbital, ok := e.lobeliaStoryS3BranchLocked(actor, sk); ok {
		rates, amount, boxType, targetOnly = br.Rates, br.TargetAmount, br.BoxType, br.TargetOnly
		res.SkillSumID, res.SkillBranchID = br.SumID, br.BranchID
		segSumEff = br.SegSumRaw
		if orbital {
			ctx.lobeliaStoryOrbital = true
			ctx.castMustCrit = true
		}
		branchSelected = true
	}
	if !branchSelected && len(sk.SumBranches) > 1 && sk.SegSumRaw > 1.01 {
		if chosen, ok := selectDefaultMultiSumBranch(sk.SumBranches); ok {
			rates, amount, boxType, targetOnly = chosen.Rates, chosen.TargetAmount, chosen.BoxType, chosen.TargetOnly
			res.SkillSumID, res.SkillBranchID = chosen.SumID, chosen.BranchID
			segSumEff = chosen.SegSumRaw
		}
	}
	backfillResultDisplayIDsLocked(actor, res)
	if pct, aoe, noAssist := e.t125CastOverrideLocked(actor, sk); pct > 0 || aoe || noAssist {
		t125RatePct = pct
		if aoe {
			amount = -1
			targetOnly = 0
		}
		if noAssist {
			ctx.t125SuppressActive = true
		}
	}
	res.IsSPSkill = sk.SkillPos == UltimateSkillPos
	res.IsCharge = sk.IsCharge
	if sk.SkillPos > 0 {
		res.SkillIdx = sk.SkillPos
	}
	return
}

func (e *CombatEngine) prepareCastResolveTargetsLocked(ctx *skillFWLiveCastContext, actor *CombatFighter, sk *CombatSkill, tauntTarget *CombatFighter, pool map[int32]*CombatFighter, amount, boxType, targetOnly, targetPos int32, supportSkill, healSkill bool, rates []float64, segSumEff float64, h05PrishiaStrong bool) (targets []*CombatFighter, selectedAlly *CombatFighter, finalTargetPos int32, morphWithAttack bool, issues []SkillFWIssue) {
	finalTargetPos = targetPos
	if sk != nil && isChengQingyanS2(sk.OverviewID) {
		selected, ok := pool[targetPos]
		if sk.TargetAmount != 1 || !ok || selected == nil || selected.IsDead || selected == actor {
			ctx.abortState = true
			return nil, nil, finalTargetPos, false, skillFWLiveIssue(SkillFWCodeUnknownDomain, "15021802/11-14 single-ally selection refused")
		}
		selectedAlly = selected
		targets = []*CombatFighter{selected}
	} else if IsSelfOnlySkill(sk) && actor != nil {
		targets = []*CombatFighter{actor}
		finalTargetPos, ctx.targetPos = actor.Position, actor.Position
	} else {
		if !supportSkill && boxType == 1 && actor != nil {
			pool = e.b03L04DesignationPool(pool, amount)
			if !t261IsGroupAttack(sk, amount) {
				pool = t261MaskHiddenPositions(pool)
			}
		}
		selectAmount := amount
		if l04VicS1IsTwoTargetCast(e, sk) && !supportSkill && !healSkill {
			// P2-D1：15007001 非反击分支先按 targetPos 锚定主目标，再由同源 l04VicS1Targets 补第二目标。
			selectAmount = 1
		}
		targets = SelectSkillTargets(pool, selectAmount, targetOnly, targetPos)
		if n15cAliceSkill(sk) {
			if fixed, pos := n15cAliceResolveCastTargets(pool, actor, amount, targetOnly, targetPos); len(fixed) > 0 {
				targets = fixed
				finalTargetPos, ctx.targetPos = pos, pos
				selectedAlly = fixed[0]
			} else {
				targets = nil
				selectedAlly = nil
			}
		} else if ExcludesSelfAllySkill(sk) && !l03ExcludesSelfFromMarklist(sk.OverviewID, sk.SkillLevel) && actor != nil {
			if fixed, pos := resolveNonSelfAllyTargets(pool, actor, amount, targetOnly, targetPos); len(fixed) > 0 {
				targets = fixed
				finalTargetPos, ctx.targetPos = pos, pos
				selectedAlly = fixed[0]
			} else {
				targets = nil
				selectedAlly = nil
			}
		}
	}
	if tauntTarget != nil && !tauntTarget.IsDead {
		targets = []*CombatFighter{tauntTarget}
	}
	if sk != nil && sk.OverviewID == roseMinionHealPuppeteer && tauntTarget == nil {
		if puppeteer := e.rosePrincess15106104TargetsLocked(actor); len(puppeteer) > 0 {
			targets = puppeteer
			finalTargetPos, ctx.targetPos = puppeteer[0].Position, puppeteer[0].Position
		}
	} else if healSkill && sk != nil && tauntTarget == nil {
		scopeLv := max(sk.SkillLevel, 1)
		if scope, ok := t16HealScopeFor(sk.OverviewID, scopeLv); ok {
			switch scope {
			case t16HealScopeAllAllies:
				if list := t16AllLivingAllies(e, actor); len(list) > 0 {
					targets = list
				}
			case t16HealScopeSelf:
				targets = []*CombatFighter{actor}
			}
		}
	}
	// b01/t33：15008301（防卫/强化态）、15008303/15008304 按原文打敌方全体。
	if sk != nil && !e.passivesDisabled && ((sk.OverviewID == 15008301 && HeroBatch01LydiaBasicAOE(actor)) || sk.OverviewID == 15008303 || sk.OverviewID == 15008304) {
		targets = nil
		enemyPool := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
		for _, pos := range combatPositions() {
			if f := enemyPool[pos]; f != nil && !f.IsDead {
				targets = append(targets, f)
			}
		}
	}
	if l04VicS1IsTwoTargetCast(e, sk) && !supportSkill && !healSkill {
		targets = l04VicS1Targets(pool, targets)
	}
	if sk != nil && !supportSkill && !healSkill {
		targets = phase3bS03ExpandTargetsLocked(sk, pool, targets)
	}
	if sk != nil && sk.OverviewID == h05PrishiaS1Awaken && !e.passivesDisabled && h05PrishiaStrong {
		ctx.awakenGain = 5
		alive := 0
		for _, f := range TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies) {
			if f != nil && !f.IsDead {
				alive++
			}
		}
		if alive > 2 {
			ctx.awakenGain += 5
		}
	}
	morphWithAttack = sk != nil && !isT42ReviveSkill(sk.OverviewID) && isMorphAttackCompositeSkill(sk, boxType, rates, segSumEff)
	if !e.executingCounter && tauntTarget == nil && (sk.SkillType == 1 || morphWithAttack) && !supportSkill && !healSkill && boxType == 1 && amount == 1 && len(targets) == 1 {
		if firePool, constrained := e.attractFireTargetPoolLocked(actor, TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)); constrained {
			targets = SelectSkillTargets(firePool, 1, targetOnly, finalTargetPos)
			if len(targets) == 1 {
				finalTargetPos, ctx.targetPos = targets[0].Position, targets[0].Position
			}
		}
	}
	return targets, selectedAlly, finalTargetPos, morphWithAttack, nil
}

func prepareCastBuildOperations(ctx *skillFWLiveCastContext, definition SkillFWDefinition, actor *CombatFighter, refs []SkillFWActorRef, sk *CombatSkill, isExtraAction bool) []SkillFWLiveOperation {
	ops := make([]SkillFWLiveOperation, 0, 10)
	ops = append(ops,
		SkillFWLiveOperation{Kind: SkillFWOpBeforeCast, Effect: SkillFWEffectKey{Slot: 1}, Data: SkillFWLiveOpenStep{}},
		SkillFWLiveOperation{Kind: SkillFWOpBeforeCast, Effect: SkillFWEffectKey{Slot: 2}, Targets: refs, Data: SkillFWLivePreDispelStep{}},
	)
	if sk != nil && IsSpecialSkillType(sk.SkillType) {
		ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpSummon, Effect: SkillFWEffectKey{Slot: 3}, Data: SkillFWLiveSpecialStep{}})
	}
	ops = append(ops,
		SkillFWLiveOperation{Kind: SkillFWOpDamage, Effect: SkillFWEffectKey{Slot: 4}, Targets: refs, Data: SkillFWLiveHitStep{}},
		SkillFWLiveOperation{Kind: SkillFWOpHeal, Effect: SkillFWEffectKey{Slot: 5}, Targets: refs, Data: SkillFWLiveResourceStep{}},
		SkillFWLiveOperation{Kind: SkillFWOpApplyStatus, Effect: SkillFWEffectKey{Slot: 6}, Targets: refs, Data: SkillFWLiveApplyStep{}},
		SkillFWLiveOperation{Kind: SkillFWOpCD, Effect: SkillFWEffectKey{Slot: 7}, Targets: refs, Data: SkillFWLiveCDResetStep{}},
		SkillFWLiveOperation{Kind: SkillFWOpReaction, Effect: SkillFWEffectKey{Slot: 8}, Targets: refs, Data: SkillFWLiveObserverStep{}},
		SkillFWLiveOperation{Kind: SkillFWOpAfterCast, Effect: SkillFWEffectKey{Slot: 9}, Data: SkillFWLiveAfterCastStep{}},
	)
	if !isExtraAction && actor.Side != SideEnemy {
		ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpSupport, Effect: SkillFWEffectKey{Skill: definition.Key, Slot: 10}, Data: SkillFWLiveFloatingStep{}})
	}
	primary := SkillFWOpApplyStatus
	for _, effect := range definition.Effects {
		switch effect.Kind {
		case SkillFWEffectDamage:
			primary = SkillFWOpDamage
			for _, mod := range effect.Payload.Mods {
				if mod.Value == 1 {
					ctx.castMustCrit = ctx.castMustCrit || mod.Kind == "cast-must-crit"
					ctx.castCannotCrit = ctx.castCannotCrit || mod.Kind == "cast-cannot-crit"
					ctx.castCounterElement = ctx.castCounterElement || mod.Kind == "cast-counter-element"
				}
			}
		case SkillFWEffectHeal:
			primary = SkillFWOpHeal
		case SkillFWEffectMorph:
			for i := range ops {
				if _, ok := ops[i].Data.(SkillFWLiveSpecialStep); ok {
					ops[i].Kind = SkillFWOpMorph
				}
			}
		}
	}
	for i := range ops {
		if _, ok := ops[i].Data.(SkillFWLiveHitStep); ok {
			ops[i].Kind = primary
		}
		ops[i].Effect.Skill = definition.Key
	}
	return skillAllExpandCast(ops, definition, actor.skillFWActor, refs, isExtraAction, ctx.lobeliaStoryOrbital)
}

// skillFWCastStepLocked 是唯一的 Operation 分派：一步一个 owner，没有整段转载。
func (e *CombatEngine) skillFWCastStepLocked(ctx *skillFWLiveCastContext, op SkillFWLiveOperation) []SkillFWIssue {
	switch op.Data.(type) {
	case SkillFWLiveFloatingStep:
		e.SkillFWLiveLocked().PrepareFloatingSupportStrikeLocked()
		e.refreshSkillListPbLocked()
		return nil
	case SkillFWLiveOpenStep:
		return e.skillFWCastOpenLocked(ctx)
	case SkillFWLivePreDispelStep:
		return e.skillFWCastPreDispelLocked(ctx)
	case SkillFWLiveSpecialStep:
		return e.skillFWCastSpecialLocked(ctx)
	case SkillFWLiveHitStep:
		return e.skillFWCastHitLocked(ctx)
	case SkillFWLiveResourceStep:
		return e.skillFWCastResourceLocked(ctx)
	case SkillFWLiveApplyStep:
		return e.skillFWCastApplyLocked(ctx)
	case SkillFWLiveCDResetStep:
		return e.skillFWCastCDResetLocked(ctx)
	case SkillFWLiveObserverStep:
		return e.skillFWCastReactionLocked(ctx)
	case SkillFWLiveAfterCastStep:
		issues := e.skillFWCastAfterCastLocked(ctx)
		if !ctx.isExtraAction {
			e.SkillsBulkPart02TeammateActiveCastGaugeLocked(ctx.actor, ctx.sk)
		}
		rt := e.SkillFWLiveLocked()
		event := rt.skillAllCastEvent(rt.currentResult)
		event.Name, event.Causal = "after-cast", "cast"
		issues = append(issues, rt.SkillAllEmitLocked(event, ctx.res)...)
		if stHA := e.heroAuditState.Load(); stHA != nil {
			stHA.gospelChaseCastActive = false
			stHA.meiyingNoCPGainActive = false
			stHA.meiyingCastActorHadBuff = false
		}
		return issues
	}
	return skillFWLiveIssue(SkillFWCodeUnknownDomain, "unsupported live cast operation")
}

// pushCastFrameLocked 保存外层施法帧状态并初始化本帧隔离区，避免嵌套施法/受击追击污染外层。
func (e *CombatEngine) pushCastFrameLocked(ctx *skillFWLiveCastContext) {
	f := combatCastFrame{
		betaGrants:           e.h05BetaGrants,
		hit150124Consumed:    e.skillFull150124HitConsumed,
		lastHitCrit:          e.t296LastHitCrit,
		b3L03AllyPushPending: e.b3L03AllyPushPending,
		t216PostPushActor:    e.t216PostPushActor,
		t216PostPushAmount:   e.t216PostPushAmount,
		inStage:              e.inStage,
		t125SuppressAssist:   e.t125SuppressAssist,
		executingCounter:     e.executingCounter,
		executingAssist:      e.executingAssist,
		damageOnlyCast:       e.damageOnlyCast,
		curTargetPos:         e.curTargetPos,
	}
	if stHA := e.heroAuditState.Load(); stHA != nil {
		f.gospelChaseCastActive = stHA.gospelChaseCastActive
		f.meiyingNoCPGainActive = stHA.meiyingNoCPGainActive
		stHA.gospelChaseCastActive = false
		stHA.meiyingNoCPGainActive = false
	}
	e.heroAuditPushCastSeqLocked(ctx.targets)
	if ctx.nested {
		f.hasStageSnapshot = true
		f.stagePreEffects = e.stagePreEffects
		f.stagePreStates = e.stagePreStates
		f.stagePostEffects = e.stagePostEffects
		f.stagePostStates = e.stagePostStates
		f.stageSpawned = e.stageSpawned
		if e.stageStateAppliances != nil {
			f.stageStateAppliances = make(map[BuffApplicationKey]struct{}, len(e.stageStateAppliances))
			for k := range e.stageStateAppliances {
				f.stageStateAppliances[k] = struct{}{}
			}
		}
		e.stagePreEffects = nil
		e.stageSpawned = nil
	}
	// 隔离 PART02/03/04 全部单次施法期快照表（含顶层施法与嵌套施法）：
	// 嵌套施法保存并换回外层引用；顶层施法入栈清零、弹栈清空，避免异常/特殊技提前退出时残留污染下一次施法。
	f.hasPartSnapBackup = true
	if st := e.part02Runtime; st != nil {
		if ctx.nested {
			f.p2HadBuffBeforeCast = st.hadBuffBeforeCast
			f.p2ShieldBeforeDamage = st.shieldBeforeDamage
			f.p2Mod111PreSeq = st.mod111PreSeq
		}
		st.hadBuffBeforeCast = make(map[SkillFWActorRef]bool)
		st.shieldBeforeDamage = make(map[SkillFWActorRef]int32)
		st.mod111PreSeq = make(map[SkillFWActorRef]uint64)
	}
	if st := e.part03Runtime; st != nil {
		if ctx.nested {
			f.p3Mod158UsingEnhanced = st.mod158UsingEnhanced
			f.p3Mod17203Consumed = st.mod17203Consumed
			f.p3Mod18301CounterWas = st.mod18301CounterWas
			f.p3Mod17401Snap = st.mod17401Snap
			f.p3Mod178Snap = st.mod178Snap
			f.p3Mod190HOTSnap = st.mod190HOTSnap
		}
		st.mod158UsingEnhanced = make(map[part03BattleActorKey]bool)
		st.mod17203Consumed = make(map[part03BattleActorKey]bool)
		st.mod18301CounterWas = make(map[part03BattleActorKey]bool)
		st.mod17401Snap = make(map[part03BattleActorKey]part03Mod17401Snap)
		st.mod178Snap = make(map[part03BattleActorKey]part03Mod178Snap)
		st.mod190HOTSnap = make(map[part03BattleActorKey]part03Mod190HOTSnap)
	}
	if st := e.part04Runtime; st != nil {
		if ctx.nested {
			f.p4S3WasReadyOnPreCast = st.s3WasReadyOnPreCast
			f.p4S04PreCastBuffSeq = st.s04PreCastBuffSeq
		}
		st.s3WasReadyOnPreCast = make(map[part04BattleActorKey]bool)
		st.s04PreCastBuffSeq = make(map[part04BattleActorKey]uint64)
	}
	ctx.frame = f
	ctx.wasInStage = f.inStage
	ctx.wasSuppress = f.t125SuppressAssist
	e.h05BetaGrants = nil
	e.skillFull150124HitConsumed = nil
	e.t296LastHitCrit = false
	e.b3L03AllyPushPending = false
	e.t216PostPushActor = nil
	e.t216PostPushAmount = 0
	e.t125SuppressAssist = false
}

// popCastFrameLocked 清理本帧未收尾的临时 β 盾并无条件恢复外层施法帧状态。
func (e *CombatEngine) popCastFrameLocked(ctx *skillFWLiveCastContext) {
	if ctx == nil {
		return
	}
	if len(e.h05BetaGrants) > 0 {
		e.h05BetaSettleLocked(false, nil)
	}
	f := ctx.frame
	e.h05BetaGrants = f.betaGrants
	e.skillFull150124HitConsumed = f.hit150124Consumed
	e.t296LastHitCrit = f.lastHitCrit
	e.b3L03AllyPushPending = f.b3L03AllyPushPending
	e.t216PostPushActor = f.t216PostPushActor
	e.t216PostPushAmount = f.t216PostPushAmount
	e.inStage = f.inStage
	e.t125SuppressAssist = f.t125SuppressAssist
	e.executingCounter = f.executingCounter
	e.executingAssist = f.executingAssist
	e.damageOnlyCast = f.damageOnlyCast
	if stHA := e.heroAuditState.Load(); stHA != nil {
		stHA.gospelChaseCastActive = f.gospelChaseCastActive
		stHA.meiyingNoCPGainActive = f.meiyingNoCPGainActive
	}
	e.heroAuditPopCastSeqLocked()
	if f.hasPartSnapBackup {
		if st := e.part02Runtime; st != nil {
			if f.p2HadBuffBeforeCast != nil {
				st.hadBuffBeforeCast = f.p2HadBuffBeforeCast
			} else {
				st.hadBuffBeforeCast = make(map[SkillFWActorRef]bool)
			}
			if f.p2ShieldBeforeDamage != nil {
				st.shieldBeforeDamage = f.p2ShieldBeforeDamage
			} else {
				st.shieldBeforeDamage = make(map[SkillFWActorRef]int32)
			}
			if f.p2Mod111PreSeq != nil {
				st.mod111PreSeq = f.p2Mod111PreSeq
			} else {
				st.mod111PreSeq = make(map[SkillFWActorRef]uint64)
			}
		}
		if st := e.part03Runtime; st != nil {
			if f.p3Mod158UsingEnhanced != nil {
				st.mod158UsingEnhanced = f.p3Mod158UsingEnhanced
			} else {
				st.mod158UsingEnhanced = make(map[part03BattleActorKey]bool)
			}
			if f.p3Mod17203Consumed != nil {
				st.mod17203Consumed = f.p3Mod17203Consumed
			} else {
				st.mod17203Consumed = make(map[part03BattleActorKey]bool)
			}
			if f.p3Mod18301CounterWas != nil {
				st.mod18301CounterWas = f.p3Mod18301CounterWas
			} else {
				st.mod18301CounterWas = make(map[part03BattleActorKey]bool)
			}
			if f.p3Mod17401Snap != nil {
				st.mod17401Snap = f.p3Mod17401Snap
			} else {
				st.mod17401Snap = make(map[part03BattleActorKey]part03Mod17401Snap)
			}
			if f.p3Mod178Snap != nil {
				st.mod178Snap = f.p3Mod178Snap
			} else {
				st.mod178Snap = make(map[part03BattleActorKey]part03Mod178Snap)
			}
			if f.p3Mod190HOTSnap != nil {
				st.mod190HOTSnap = f.p3Mod190HOTSnap
			} else {
				st.mod190HOTSnap = make(map[part03BattleActorKey]part03Mod190HOTSnap)
			}
		}
		if st := e.part04Runtime; st != nil {
			if f.p4S3WasReadyOnPreCast != nil {
				st.s3WasReadyOnPreCast = f.p4S3WasReadyOnPreCast
			} else {
				st.s3WasReadyOnPreCast = make(map[part04BattleActorKey]bool)
			}
			if f.p4S04PreCastBuffSeq != nil {
				st.s04PreCastBuffSeq = f.p4S04PreCastBuffSeq
			} else {
				st.s04PreCastBuffSeq = make(map[part04BattleActorKey]uint64)
			}
		}
	}
	if f.hasStageSnapshot {
		if ctx.res != nil {
			ctx.res.nestedPreEffects = append([]buffEffectWire(nil), e.stagePreEffects...)
			ctx.res.nestedPreStates = append([]*pb.UnitBuffStateDataBag(nil), e.stagePreStates...)
			ctx.res.nestedPostEffects = append([]buffEffectWire(nil), e.stagePostEffects...)
			ctx.res.nestedPostStates = append([]*pb.UnitBuffStateDataBag(nil), e.stagePostStates...)
			ctx.res.nestedSpawned = append([]string(nil), e.stageSpawned...)
			if e.stageStateAppliances != nil {
				ctx.res.nestedStateAppliances = make(map[BuffApplicationKey]struct{}, len(e.stageStateAppliances))
				for k := range e.stageStateAppliances {
					ctx.res.nestedStateAppliances[k] = struct{}{}
				}
			}
		}
		e.stagePreEffects = f.stagePreEffects
		e.stagePreStates = f.stagePreStates
		e.stagePostEffects = f.stagePostEffects
		e.stagePostStates = f.stagePostStates
		e.stageStateAppliances = f.stageStateAppliances
		e.stageSpawned = f.stageSpawned
		e.curTargetPos = f.curTargetPos
	}
}

// skillFWCastOpenLocked 落地「拒绝后不得发生」的准备副作用：目标定格、t67 防卫开门、
// t125 援助抑制窗口。它只在 Commit 成功之后执行一次。
func (e *CombatEngine) skillFWCastOpenLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	sk, actor := ctx.sk, ctx.actor
	rt := e.SkillFWLiveLocked()
	ctx.started = true
	ctx.nested = rt.castDepth > 0
	rt.castDepth++
	e.pushCastFrameLocked(ctx)
	e.logTurnStartLocked(actor, sk, ctx.targetPos, ctx.isExtraAction, ctx.nested)
	// 21/31 的 PREPARE 与本次 MAIN 同包，但客户端会先在 STANDBY 消费 PREPARE。
	// 因此表现快照必须停在普通技能及本帧末尾浮空攻击之前；状态与扣费仍由各自
	// 既有 commit 路径权威执行。
	e.freezePendingSupportPrepareLocked()
	e.captureStagePreStatesLocked()
	e.stagePostEffects = nil
	e.stagePostStates = nil
	e.inStage = true
	if !ctx.isExtraAction {
		e.CurrentActor = actor
	}
	if sk0 := t11302SkillByIndex(actor, ctx.skillIdx); sk0 != nil {
		e.t11303ApplyBeforeAttackLocked(actor, sk0)
		ctx.pierceSkill = sk0
	}
	if ctx.awakenGain > 0 {
		actor.CP += ctx.awakenGain
		if actor.BaseCP > 0 && actor.CP > actor.BaseCP {
			actor.CP = actor.BaseCP
		}
	}
	if ctx.liveSkill != nil {
		sk.CurrentCD = ctx.liveSkill.CurrentCD
	}
	e.curTargetPos = ctx.targetPos
	if !e.passivesDisabled && rt.currentResult != nil && rt.currentResult.Plan.Attack && rt.currentResult.Plan.DesignSingle {
		e.recordKnutCounterStacksLocked(actor)
	}
	if sk != nil && sk.OverviewID == 15001603 {
		e.t67OpenDefenseLocked(actor)
	}
	// BUG-SP-01：SP 苏利尔 S2 提交成功后消耗 1 次被动解锁的使用次数（仅在 Commit 通过后的 Open 阶段执行）。
	if !ctx.isExtraAction && sk != nil && !sk.IsPassive && IsSPSurielPassiveGatedS2(sk.OverviewID) && actor.SPSurielS2Charges > 0 {
		actor.SPSurielS2Charges--
	}
	if ctx.t125SuppressActive {
		e.t125SuppressAssist = true
	}
	return nil
}

// skillFWCastPreDispelLocked 是命中前的驱散/解控与攻击前授予（β 盾/counterHolders）。
func (e *CombatEngine) skillFWCastPreDispelLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	actor, sk, targets := ctx.actor, ctx.sk, ctx.targets
	healSkill, supportSkill, amount := ctx.healSkill, ctx.supportSkill, ctx.amount
	// 组03 胡桃 15007403「使用该技能前，解除目标 2 个增益状态」：原文时点在伤害之前，
	// 必须在下面的伤害段与 t67/t199 的伤害后驱散派发之前执行（见 hero_batch03.go）。
	e.b03HutaoS3PreCastDispelLocked(actor, sk, targets)
	// b02-lane03 组03：15002503「自身处于状态命中上升状态时，清除全体敌方目标 1 个增益状态，
	// 其后对全体敌方目标造成…伤害」。原文用「其后」把清除排在伤害之前，因此与上面 b03 胡桃
	// 同一段前时点；清除走既有 ExecuteDispelLocked（11001 表现/记录不变），个数从原文解析。
	e.l03MilvisCleanseGainsLocked(actor, sk)
	// 组06 可琳姆专武 15012911..14「为主目标…清除 1 个减益状态后，为全体己方目标恢复…」：
	// 必须在 SkillFWLiveHitStep 治疗之前先清除禁疗等减益。
	e.heroBatch06CorimPreCleanseLocked(actor, sk, targets)
	// HERO-P0-16: 洛贝莉亚 EW S3（15004211..14）攻击前清除敌方 1 增益（50% / 100%）。
	e.heroAuditLobeliaPreDispelLocked(actor, sk, targets)
	// HERO-P1-18: 神乐 S2（15008102）治疗前清除全体己方 2 减益（先清禁疗再治疗）。
	e.heroAuditKaguraPreCleanseLocked(actor, sk)
	// 觉醒修罗变身后 S3（15004608）施放前清除自身全部减益（先自净再结算伤害）。
	e.heroBatch06ShuraS3PreCleanseLocked(actor, sk)
	// 暗区 8 蔷薇姬 15902002（伤害前自净 2 减益）与伴生小怪 15106104（治疗前清傀儡师全部减益）。
	e.rosePrincessPreCleanseLocked(actor, sk, targets)
	// Freeze only the reviewed cast-wide conditional clause. Hit reactions may
	// grant or remove gain states while traversing an area attack.
	if t67GainConditionalNoCounter(sk) {
		allowed := e.t296AllowCounterLocked(actor, sk)
		ctx.conditionalCounterAllowed = &allowed
	}
	var h05CounterHolders []*CombatFighter
	if !healSkill && !supportSkill {
		h05CounterHolders = e.h05BeforeAttackLocked(actor, sk, targets, amount)
	}
	ctx.h05CounterHolders = h05CounterHolders
	if !ctx.isExtraAction && sk != nil && !sk.IsPassive && (t124IsSkill221(sk.OverviewID) || t225ChunBai[sk.OverviewID]) {
		e.t245BodyCostLocked(actor, sk, ctx.res)
	}
	if stHA := e.heroAuditState.Load(); stHA != nil {
		stHA.meiyingCastActorHadBuff = false
	}
	if !ctx.isExtraAction && sk != nil && !sk.IsPassive && sk.BoxType == 1 && actor != nil {
		e.heroAuditStateLocked().meiyingCastActorHadBuff = skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-buff"}, actor, actor, SkillAllEvent{})
	}
	e.skillFullRunPreCastLocked(actor, sk, targets, ctx.res)
	e.bossAuditHolderPreCastDispelLocked(actor, sk, targets)
	e.rogueOnPreCastLocked(actor, ctx.isExtraAction)
	return nil
}

// skillFWCastSpecialLocked 是特殊技型（变身/召唤/boss追击/比例回血）的专属阶段。
// 它自己完成该分支的收尾（CD 由 Commit 承担），因此后续阶段以 specialDone 让位。
func (e *CombatEngine) skillFWCastSpecialLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	targetPos, casts, isExtraAction, explicitCasts := ctx.targetPos, ctx.casts, ctx.isExtraAction, ctx.explicitCasts
	prevActor := ctx.prevActor
	if sk == nil || !IsSpecialSkillType(sk.SkillType) {
		return nil
	}
	if isT42AttackReviveSkill(sk.OverviewID) || wave2NpBIsAttackSummonSkill(sk.OverviewID) {
		return nil
	}
	if e.runSpecialSkillLocked(actor, sk, targetPos, res) {
		// 变身+攻击复合技（如修罗 S3 15004603 / 觉醒 15004607）：morphLocked 已完成技能表切换，
		// 不得置 specialDone=true 短路后续阶段，也不在特殊分支抢写 CD/CP/行动权，
		// 交由 HitStep/ResourceStep/ApplyStep/ObserverStep/AfterCastStep 按 ctx.targets 权威索敌结算全段伤害与减益。
		if ctx.morphWithAttack {
			return nil
		}
		// t24/B13 ①：特殊技分支与正常路径同口径（见本函数尾部 stageCast 调用点）。
		// 段内 buff 落点 = 本技能实际施放对象，敌方池遵从 targetPos / 挑衅 / 隐匿规则，己方池回落施法者。
		specialTargets := specialStageCastTargetsWithPosLocked(e, sk, actor, targetPos)
		e.applyStageCastsLocked(casts, specialTargets, actor, explicitCasts)
		// t6：主动技能的 lvNPassive 载荷在段窗口内施加（特殊技分支的段内伤害
		// 由 runSpecialSkillLocked 产出，这里不重算目标，交给回落规则：
		// 打敌方池的技能挂到最前排存活敌人，己方池技能挂到施法者自身）。
		e.applySkillPassivesLocked(actor, sk, specialTargets)
		if !t42OwnsDesc2Payload(sk.OverviewID) {
			e.applyActiveSkillBuffsLocked(actor, sk, specialTargets)
		}
		// t19：额外行动（反击/援助/追击）绝不消费常规回合资源。
		// 本分支长期缺失 isExtraAction 守卫（t15 finding B）：额外行动会
		// 写常规 CD、把 Proceeding 归零、把状态机推到 StateTurnEnd，
		// 等于凭空让施法者完成一次常规回合并吃掉下一次出手权重。
		if !isExtraAction {
			cdSk := ctx.cooldownSkill()
			if !ctx.cdOutOfSlot && !ownsSkillSlot(actor, cdSk) {
				if morphedSk := actor.Skills[ctx.skillIdx]; morphedSk != nil {
					cdSk = morphedSk
				} else if sk != nil && sk.SkillPos > 0 {
					if morphedSk := actor.Skills[sk.SkillPos]; morphedSk != nil {
						cdSk = morphedSk
					}
				}
			}
			e.appendCastCooldownLocked(res, actor, cdSk)
			// t225：施放标记/叠层/全局施放计数（常规外额外行动已在上游排除）。
			e.t225OnCastLocked(actor, sk)
		}
		e.skillFullRunPostCastPreSnapshotLocked(actor, sk, specialTargets, 0, isExtraAction, res)
		e.superCatAfterCastLocked(actor, sk, specialTargets, 0, isExtraAction, e.executingCounter, res)
		e.TriggerSupportNextSkillPostLocked(actor, sk)
		e.refreshStagePostStatesLocked()
		// t10：cpGain（Skilloverview.cpGain，105/2945 行>0）在特殊技分支同样充能。
		// 客户端 RefreshCpBar(cp,maxcp) 纯展示（CombatActorBase.lua:171/190/210/467），
		// 无可用性门控——服务端只做真值累计，不拦截技能。
		// 收益来自 definitions 的 GainLines（CostLines 之外的规则侧，绝不进 CastCommit）。
		if !isExtraAction && actor.BaseCP > 0 {
			for _, gain := range ctx.gain {
				actor.CP += gain.Amount
				if actor.CP > actor.BaseCP {
					actor.CP = actor.BaseCP
				}
			}
		}
		if !isExtraAction && !e.passivesDisabled {
			e.sayaAfterCastLocked(actor)
		}
		// B03-G04：切换形态技能（15006602/605/607/608/611）「获得〈追加回合〉」
		//（觉醒/专武版另有「延长所有增益 1 回合」）。特殊技分支此前完全没有入队点。
		e.b03L04PostMorphLocked(actor, sk)
		res.AllEnemiesDead = e.checkVictoryLocked()
		if !ctx.nested {
			e.LastSkillRes = res
		}
		if !isExtraAction {
			if !e.isCurrentExtraTurnActorLocked(actor) {
				actor.Proceeding = 0.0
				e.currentActorGaugeConsumed = true
				e.stripPreResetSelfGaugeEffectsLocked(actor)
			}
			if frame := e.SkillFWLiveLocked().currentResult; frame != nil {
				frame.SelfGaugeResetDone = true
				if pending := e.skillAllTakeSelfGaugePending(frame, actor); pending != 0 {
					e.addProceedingLocked(actor, pending)
				}
			}
			e.State = StateTurnEnd
		} else {
			if rt := e.SkillFWLiveLocked(); rt != nil && rt.currentResult != nil {
				e.skillAllDropSelfGaugePending(rt.currentResult)
			}
			if prevActor != nil {
				e.CurrentActor = prevActor
			}
		}
		// A-08：补齐特殊技分支缺失的施放后置钩子，与常规 AfterCast 分支口径对齐。
		e.skillFullRunPostCastAfterResetLocked(actor, sk, specialTargets, 0, isExtraAction, res)
		e.heroAuditMadokaOnAnyCastLocked(actor, sk)
		e.heroAuditHomuraOnHolderCastLocked(actor, sk)
		if !isExtraAction && !e.passivesDisabled {
			e.h2YuiS2OnAnyCastLocked(actor, sk)
			e.enemyPassiveGaugeAfterNonAttackLocked(actor, sk)
			e.phase3bS02OnEnemyNonAttackCastLocked(actor, sk)
			e.b02L06PostCastHiddenLocked(actor, sk)
		}
		e.rogueOnPostCastWithResLocked(actor, sk, specialTargets, 0, isExtraAction, false, res)
		e.refreshStagePostStatesLocked()
		res.AllEnemiesDead = e.checkVictoryLocked()
		log.Printf("[COMBAT] 特殊技能 battleId=%d skillType=%d skillOv=%d side=%s pos=%d hits=%d extra=%v",
			e.BattleID, sk.SkillType, sk.OverviewID, actor.Side, actor.Position, len(res.TargetHits), isExtraAction)
		ctx.specialDone = true
	}
	return nil
}

// skillFWCastAfterCastLocked 是收尾阶段：充能（GainLines）、冷却下发、胜负、行动权回收。
func (e *CombatEngine) skillFWCastAfterCastLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	targets, targetPos, isExtraAction := ctx.targets, ctx.targetPos, ctx.isExtraAction
	directKills := ctx.directKills
	healSkill, supportSkill := ctx.healSkill, ctx.supportSkill
	postActionProceeding, h05CounterHolders := ctx.postActionProceeding, ctx.h05CounterHolders
	// t10：cpGain 充能（常规回合分支）。顺序在 stagePostStates 之后、与 CD 写入
	// 同一判定域（!isExtraAction），额外行动（反击/援助/追击）绝不充能。
	// 收益来自 definitions 的 GainLines（SkillFWLiveGainLines），与 CastCommit 分离。
	if !isExtraAction && sk != nil && actor.BaseCP > 0 {
		if stHA := e.heroAuditState.Load(); stHA == nil || !stHA.meiyingNoCPGainActive {
			for _, gain := range ctx.gain {
				actor.CP += gain.Amount
				if actor.CP > actor.BaseCP {
					actor.CP = actor.BaseCP
				}
			}
		}
	}
	// SP 小孔雀（10000185）15018502/03：排在本次施放 cpGain 写入并钳制至 BaseCP 之后，
	// 确保满能或放完 S3 刚好充到 100 CP 时先封顶 100，再追放 15018502 扣光 100 → 最终精确为 0。
	e.spPavlisAfterSkillLocked(actor, sk, isExtraAction)
	// t11/B2：冷却下发。必须在 switch 的特殊归零（:700-753）之后调用，
	// 这样 kill-reset 的 cd=0 条目优先，不会被本次施法的 cd 覆盖。
	if !isExtraAction {
		// B03-G06（lane06）：15008201「攻击产生暴击时额外获得 N 点能量值；攻击后若能量值充满，
		// 则消耗全部能量并追加使用「罪孽裁决」」。排在通用 cpGain 之后、本次施放 CD 写入之前；
		// 追加施放走 isExtraAction 域，自身不充能、不写冷却、不递归（见 hero_batch03_lane06.go）。
		e.b03L06KandallPostCastLocked(actor, sk, res)
		cdSk := ctx.cooldownSkill()
		if ctx.morphWithAttack {
			if morphedSk := actor.Skills[ctx.skillIdx]; morphedSk != nil {
				cdSk = morphedSk
			}
		}
		e.appendCastCooldownLocked(res, actor, cdSk)
		// HERO-P2-10: 拉莉斯 EW S2（15016211..14）本施放内击杀触发的 S2 减 1 回合 CD 在此处回退。
		e.heroAuditFlushLalisS2PendingCDLocked(actor, res)
		// B02-G06（lane06/t12）：15004311-314「使用「宵暗罗刹」击杀目标时，减少必杀技冷却时间 1 回合」
		//（+314「攻击后触发追加攻击」每回合 1 次）——必须排在上面的本次施放 CD 写入之后，
		// 否则 Cooldown+1 会把减 CD 覆盖掉。
		e.b02L06PostCastKillCDLocked(actor, ctx.cooldownSkill(), directKills, res)
		// t156：本次施法 CD 写入之后，按原文给同阵营全体减 N 回合（顺序：先写 CD 再减）。
		// 传入 res 让已减 CD 的友方逐槽进入既有 6018 cdlist（只发布、不重复减 CD）。
		e.t156EnemyCastCooldownLocked(actor, sk, res)
		// b02-lane03 组03：15002303/304「为除自身外 N 名己方目标减少全部技能冷却时间 M 回合」。
		// 与 t156 同域（本次施法 CD 已写入之后），但**目标来自玩家手选的 targetPos**
		//（t19 已证 selectIndex==targetPos，tcp_cmd_battle.go:417）：不放宽 t156 的敌方
		// 门禁、也不复用它的位置升序启发式。自身追加回合由上方 applyTextExtraTurnGrantLocked
		// 独立结算，两者互不依赖。
		e.l03CarolineAllyCDLocked(res, actor, sk, targetPos)
		// t225：施放标记/叠层/全局施放计数（常规外额外行动已在上游排除）。
		e.t225OnCastLocked(actor, sk)
	}

	e.runT42PostAttackReviveLocked(actor, sk, targetPos, res)
	e.skillFullRunPostCastPreSnapshotLocked(actor, sk, targets, directKills, isExtraAction, res)
	e.bossAuditAfterAttackCompleteLocked(actor, sk)
	e.wave2NpAPostAttackLocked(actor, sk, targets)
	e.wave2NpBPostAttackSummonLocked(actor, sk)
	e.superCatAfterCastLocked(actor, sk, targets, directKills, isExtraAction, e.executingCounter, res)
	e.oathAfterCastLocked(actor, sk, targets, healSkill, supportSkill, res)
	e.TriggerSupportNextSkillPostLocked(actor, sk)
	e.recordLobeliaStoryActionLocked(actor, isExtraAction)
	e.refreshStagePostStatesLocked()
	// Check battle victory condition
	res.AllEnemiesDead = e.checkVictoryLocked()
	if !ctx.nested {
		e.LastSkillRes = res
	}

	// Reset actor proceeding
	if !isExtraAction {
		if !e.isCurrentExtraTurnActorLocked(actor) {
			actor.Proceeding = 0.0
			e.currentActorGaugeConsumed = true
			e.stripPreResetSelfGaugeEffectsLocked(actor)
		}
		if frame := e.SkillFWLiveLocked().currentResult; frame != nil {
			frame.SelfGaugeResetDone = true
		}
		// t216：原文「攻击后，额外推进自身行动条 N%」等**行动结束后**的自身推条
		// 必须排在本处清零之后，否则被清零抹掉。取值来自 t216KnifeConsumeLocked 的暂存。
		postActionProceeding += e.t216TakePostPush(actor)
		// t45：typed after-action 自身推条（清零前已真实写入）在本帧的等待量，
		// 与 t216 同域排在清零之后、addProceedingLocked 之前一次补回。
		postActionProceeding += e.skillAllTakeSelfGaugePending(e.SkillFWLiveLocked().currentResult, actor)
		// B03-G03（lane03）：15006301「并推进随机 1 名我方目标行动条 15%」。
		// 为什么必须排在本处：原文该推条是**本次行动结算之后**的效果（与"攻击后"同域），
		// 若放在前面，施法者自己那一份会被本处 actor.Proceeding = 0 抹掉；
		// 而且收件人是别的友军，必须用 addProceedingLocked 单独落地，不能并进 postActionProceeding。
		e.b3L03FlushAliceRandomAllyPush(actor, sk)
		// b02 lane05：15003902「随机击退目标行动条 X% 或推进自身行动条 Y%」的权重与粒度
		// 都没有原版输入（t13 定向取证，见 skills_batch02_lane05.go 第七节）⇒ 本组不注册
		// 消费者，这里刻意**没有**任何 b02 侧注入，避免伪造概率或用猜测掷骰污染行动条。
		e.addProceedingLocked(actor, postActionProceeding)
		e.State = StateTurnEnd
		if !healSkill && !supportSkill {
			e.h05AfterAttackLocked(actor, sk, targets, h05CounterHolders, res, isExtraAction)
		}
	} else {
		if rt := e.SkillFWLiveLocked(); rt.currentResult != nil {
			// t45：额外行动不清零，typed 自身推条已即时生效；这里只丢弃等待量，
			// 绝不再补加，也不影响 t216/b3L03 的既有路径。
			e.skillAllDropSelfGaugePending(rt.currentResult)
		}
		// HERO-P2-04: 爱丽丝 S1（15006301 lv7）与克拉丽斯 S1（15012001）额外行动不屏蔽推进。
		e.b3L03FlushAliceRandomAllyPush(actor, sk)
		if !healSkill && !supportSkill && sk != nil && sk.OverviewID == h05ClariceS1 {
			e.H05ClariceS1PushLocked(actor, sk.SkillLevel)
		}
	}
	// t31：额外行动（反击/援助/追加）同样会在攻击前环节授出 β 盾（h05BeforeAttackLocked 无 isExtraAction 门），
	// 原文句3「本次攻击后…清除」不区分是否额外行动 ⇒ 必须同样收尾一次，否则该次授出的 β 盾会留到下一次攻击。
	// 只做 β 收尾：不碰 Proceeding/State/回合边界（额外行动不消费常规资源，见上文「非额外行动」分支）。
	if isExtraAction && !healSkill && !supportSkill && !e.passivesDisabled {
		e.h05BetaSettleLocked(true, res)
	}
	// t139：15004302「除自身外的己方角色攻击后，若敌方存在生命值比例小于 50% 的角色，
	// 则推进自身 30% 的行动条，该效果 3 回合只能触发一次」。放在上面「非额外行动 ⇒ 攻方
	// Proceeding 归零」之后：推进对象是**持有者**（≠ 攻方），不能被攻方的归零连带抹掉；
	// 额外行动（isExtraAction）不触发。
	e.t139AllyAttackAfterLocked(actor, isExtraAction)
	e.skillFullRunPostCastAfterResetLocked(actor, sk, targets, directKills, isExtraAction, res)
	e.phase2bMaltilianPostAttackPushLocked(actor, sk)
	if !isExtraAction {
		if !e.passivesDisabled {
			// B03-G06（lane06）：15008502 佩蕾被动「包括自身在内的我方目标释放攻击技能时，有 N%
			// 几率对减益状态最多的我方目标释放「火焰庇护」」。与同域被动一致（额外行动不触发）。
			e.b03L06PerleFlameGuardOnAllyCastLocked(actor, sk)
			e.h2YuiS2OnAnyCastLocked(actor, sk)
			e.enemyPassiveGaugeAfterNonAttackLocked(actor, sk)
			e.phase3bS02OnEnemyNonAttackCastLocked(actor, sk)
			e.phase3bS04OnAllyAttackCastLocked(actor, sk)
			e.sayaAfterCastLocked(actor)
			// B02-G06（lane06/t12）：15004812-814「战斗开始时及自身使用普通攻击外的技能后，
			// 赋予自身〈隐匿〉N 回合」（普攻槽不触发，见实现）。
			e.b02L06PostCastHiddenLocked(actor, sk)
			// B02-G06（lane06/t12）：15004313/314「若自身存在隐匿状态，则在攻击后赋予自身
			// 〈攻击力上升〉N 回合」。
			e.b02L06HiddenAtkUpLocked(actor, sk)
		}
		e.h2CharlotteS2AfterCastLocked(actor, sk, targets)
	}
	// HERO-P2-02: SP 妮欧伊甸重置不限定常规行动（反击/援助/追加暴击回能达标同样触发）。
	e.h2NioEdenResetLocked(actor, sk, res)
	// HERO-P1-19/20 (鹿目圆 S3 暴伤叠层) & HERO-P0-11 (晓美焰自身技能计数触发〈绝对秩序〉)。
	e.heroAuditMadokaOnAnyCastLocked(actor, sk)
	e.heroAuditHomuraOnHolderCastLocked(actor, sk)
	e.rogueOnPostCastWithResLocked(actor, sk, targets, int32(directKills), isExtraAction, ctx.castCritOccurred, res)

	// t272 / HERO-P0-05：15007602/11..14/82 仅检查本次实际攻击的目标是否处于电击 ⇒ 追加银月缭乱。
	if !isExtraAction {
		e.t272ExtraShockFollowUpLocked(actor, sk, targets)
	}
	e.refreshStagePostStatesLocked()
	res.AllEnemiesDead = e.checkVictoryLocked()

	return nil
}

func (ctx *skillFWLiveCastContext) cooldownSkill() *CombatSkill {
	if ctx.liveSkill != nil {
		return ctx.liveSkill
	}
	return ctx.sk
}

// skillFWLiveOwnedSlot 判断该 CombatSkill 是否是行动者槽位表里的那一个对象。
// 具名/合成技能（config.ResolveSkill 现造）没有槽位可提交，CD 只能写回对象本身。
func skillFWLiveOwnedSlot(actor *CombatFighter, sk *CombatSkill) (int32, bool) {
	for _, slot := range skillFWLiveFighterSlots(actor) {
		if actor.Skills[slot] == sk {
			return slot, true
		}
	}
	return 0, false
}

func sumFloatSlice(vals []float64) float64 {
	sum := 0.0
	for _, v := range vals {
		sum += v
	}
	return sum
}

// selectBatch5MultiSumBranchLocked 为 Batch5 放行的多 Skillsum 条件/目标变体技能选择
// 对应的权威演出与段表分支（P2-D1 / P2-D2 / P2-D3），直接复用服务端既有条件判定函数。
func (e *CombatEngine) selectBatch5MultiSumBranchLocked(actor *CombatFighter, sk *CombatSkill) (config.ResolvedSkillBranch, bool) {
	if sk == nil || len(sk.SumBranches) <= 1 {
		return config.ResolvedSkillBranch{}, false
	}
	switch sk.OverviewID {
	case l04VicS1: // P2-D1：黑月骑士维多利亚 S1（非反击 11007020 ta=2 / 反击 11007010 ta=1，与 l04VicS1Targets 共源）
		wantTA := int32(1)
		if l04VicS1IsTwoTargetCast(e, sk) {
			wantTA = 2
		}
		for _, br := range sk.SumBranches {
			if br.TargetAmount == wantTA && br.SumID > 0 && br.BranchID > 0 && len(br.Rates) > 0 {
				return br, true
			}
		}
	case 15008301: // P2-D2：锋拳莉迪亚 S1（HeroBatch01LydiaBasicAOE 为真时切全体 11008320，否则单体 11008310）
		wantTA := int32(1)
		if actor != nil && (e == nil || !e.passivesDisabled) && HeroBatch01LydiaBasicAOE(actor) {
			wantTA = -1
		}
		for _, br := range sk.SumBranches {
			if br.TargetAmount == wantTA && br.SumID > 0 && br.BranchID > 0 && len(br.Rates) > 0 {
				return br, true
			}
		}
	case 15008303, 15008304: // P2-D2：锋拳莉迪亚 S3 / 觉醒 S3（直选全体 11008330 / 11008340，共用 5 段表）
		for _, br := range sk.SumBranches {
			if br.TargetAmount == -1 && br.SumID > 0 && br.BranchID > 0 && len(br.Rates) > 0 {
				return br, true
			}
		}
	case 15001503: // P2-D3：纱卡布拉 S3（复用 b03KabulaS3PowAmp 条件 actor.CP > 0）
		ordered := sortedValidSumBranches(sk.SumBranches)
		if len(ordered) >= 2 {
			if actor != nil && actor.CP > 0 {
				return ordered[len(ordered)-1], true
			}
			return ordered[0], true
		}
	case 15009701: // P2-D3：尤伊 S1（复用 h2HasStealth）
		ordered := sortedValidSumBranches(sk.SumBranches)
		if len(ordered) >= 2 {
			if h2HasStealth(e, actor) {
				return ordered[len(ordered)-1], true
			}
			return ordered[0], true
		}
	case 15011301: // P2-D3：玛奇 S1（复用 t11301SpecFor + actor.T11302Stacks）
		ordered := sortedValidSumBranches(sk.SumBranches)
		if len(ordered) >= 2 {
			if actor != nil {
				if spec, ok := t11301SpecFor(sk.OverviewID, sk.SkillLevel); ok {
					if actor.T11302Stacks >= spec.IgnoreResTh && len(ordered) >= 3 {
						return ordered[2], true
					}
					if actor.T11302Stacks >= spec.ProbTh {
						return ordered[1], true
					}
				}
			}
			return ordered[0], true
		}
	case 15015801: // P2-D3：娅格林 S1（复用 part03RuntimeStateLocked().mod158Enhanced / mod158UsingEnhanced）
		ordered := sortedValidSumBranches(sk.SumBranches)
		if len(ordered) >= 2 {
			enhanced := false
			if e != nil && actor != nil {
				st := e.part03RuntimeStateLocked()
				key := part03ActorKey(e, actor)
				enhanced = st.mod158Enhanced[key] || st.mod158UsingEnhanced[key]
			}
			if enhanced {
				return ordered[len(ordered)-1], true
			}
			return ordered[0], true
		}
	case 15402601: // P2-D3：安姬蒂特 S1（复用自身〈性能平衡〉50426200）
		ordered := sortedValidSumBranches(sk.SumBranches)
		if len(ordered) >= 2 {
			if actor != nil && actor.HasBuff(50426200) {
				return ordered[len(ordered)-1], true
			}
			return ordered[0], true
		}
	}
	return config.ResolvedSkillBranch{}, false
}

// sortedValidSumBranches 按 SumID 升序返回全部有效攻击段表分支（不含空段表）。
func sortedValidSumBranches(branches []config.ResolvedSkillBranch) []config.ResolvedSkillBranch {
	out := make([]config.ResolvedSkillBranch, 0, len(branches))
	for _, b := range branches {
		if b.SumID > 0 && b.BranchID > 0 && len(b.Rates) > 0 && b.SegSumRaw > 0 {
			out = append(out, b)
		}
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].SumID < out[j-1].SumID; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// selectDefaultMultiSumBranch 在多 Skillsum 互斥分支技能未命中显式形态/分支选择器时，
// 选出常规默认主分支（全表实证：常规分支恒为 SumID 最小且具有效 SkillsSeg 的分支），
// 防止多套 SkillsSeg 累加打出 2~3 倍伤害并使文本混伤公式门 fail-open。
func selectDefaultMultiSumBranch(branches []config.ResolvedSkillBranch) (config.ResolvedSkillBranch, bool) {
	var best config.ResolvedSkillBranch
	found := false
	for _, b := range branches {
		if len(b.Rates) == 0 || b.SegSumRaw <= 0 {
			continue
		}
		if !found || b.SumID < best.SumID {
			best = b
			found = true
		}
	}
	return best, found
}
