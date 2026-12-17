package combat

// SkillFW 6019 独立结算程序（t3）。
//
// 6019（回合末/行动者回合结算）在旧实现里由入口连续调用四个公开方法：
// TickActorCooldowns → TickActorBuffSettlement → TickActorBuffs →
// 支援能量/挂起/立场/浮游维护。本文件把它收敛为**一个 Settlement 请求**：
//
//   - 与 Cast 完全并列：Boundary=RoundAdvance、CastID 恒为零、Origin.CastID 为 nil；
//   - 不建立 CastCommit、不扣 CP/HP/支援能量费、不写 CD、不置行动标记（Runtime 强制）；
//   - Prepare 只读并按序产出有序操作；Execute 每条操作调用一处已证业务基元；
//   - 同一 Key 的重发先查结算账本，返回既有终态：不再结算、不再递减寿命、
//     不再改能量/立场、不再入队表现 wire、不重抽 RNG。
//
// DOT/HOT 数值仍由既有单目标结算基元写入（t46 宕机解除、t71 支援免伤、t80 无敌、
// t10 禁疗、护盾族排除、wire 参数、t225 damage trace 全部保持），没有另写第二套
// DOT 规则，也没有把旧整请求执行器搬进来当 fallback；DOT/HOT 的身份、费用边界、
// 幂等与“只发生一次”由本结算请求承担。

import "fmt"

// SkillFWLiveCooldownStep 是「行动者技能冷却递减」这一步的类型载荷。
type SkillFWLiveCooldownStep struct{}

// SkillFWLiveStatusStep 是「状态相位」这一步的类型载荷；Phase 即既有
// SkillFWLifecyclePhase（结算相 / 持有者时钟相）。
type SkillFWLiveStatusStep struct {
	Phase SkillFWLifecyclePhase
}

// SkillFWLiveSupportAction 是支援维护的有序步骤。
type SkillFWLiveSupportAction string

const (
	SkillFWLiveSupportEnergyUp SkillFWLiveSupportAction = "support-energy"
	SkillFWLiveSupportPending  SkillFWLiveSupportAction = "support-pending"
	SkillFWLiveSupportGuard    SkillFWLiveSupportAction = "support-guard"
	SkillFWLiveSupportFloating SkillFWLiveSupportAction = "support-floating-upkeep"
)

// SkillFWLiveSupportStep 是支援维护步骤的类型载荷。
type SkillFWLiveSupportStep struct {
	Action SkillFWLiveSupportAction
}

// SkillFWLiveSupportFacts 是一次结算里支援维护的事实。
type SkillFWLiveSupportFacts struct {
	Pt           int32
	EnergyGained bool
	GuardExpired bool
	FloatingLeft bool
}

// SkillFWLiveRoundEnd 是一次 6019 结算的终态事实。Result 保存身份/账本/操作序列，
// Wires/Expired/Support 保存本次实际发生的表现与维护事实（重放时为空，不重放副作用）。
type SkillFWLiveRoundEnd struct {
	Result  SkillFWLiveResult
	Wires   []buffEffectWire
	Expired []string
	Support SkillFWLiveSupportFacts
}

// RoundEndKeyLocked 为首次受理的 6019 构造稳定请求 Key。入口必须原样保留该 Key
// 与首次 Request，不能按推进后的回合重建身份（CORE 契约第 1 条）。
func (rt *SkillFWLiveRuntime) RoundEndKeyLocked(actor *CombatFighter) string {
	e := rt.Engine
	return fmt.Sprintf("roundend:b%d:w%d:r%d:t%d:%s%d", e.BattleID, e.Wave, e.Round, e.roundStartTurnID, actor.Side, actor.Position)
}

// RunActorRoundEndLocked 是 6019 的唯一生命周期入口：冷却 → DOT/HOT 独立结算 →
// 状态寿命/到期 → 支援能量/挂起/立场/浮游维护，全部按序作为同一 Settlement 的操作执行。
func (rt *SkillFWLiveRuntime) RunActorRoundEndLocked(key string, actor *CombatFighter) SkillFWLiveRoundEnd {
	// The stored request is authoritative for a late duplicate after the engine
	// has advanced. Do not rebuild it from the next Round/Wave/TurnID.
	if previous, ok := rt.settlements[key]; ok {
		if previous.Request.Actor != actor.skillFWActor {
			return SkillFWLiveRoundEnd{Result: SkillFWLiveResult{Issues: skillFWLiveIssue(SkillFWCodeIdemKeyMismatch, "settlement key reused for a different actor")}}
		}
		previous.Replayed = true
		return SkillFWLiveRoundEnd{Result: previous, Support: SkillFWLiveSupportFacts{Pt: rt.Engine.supportPt}}
	}
	rt.BeginBattleLocked()
	e := rt.Engine
	ref := rt.ActorLocked(actor)
	req := rt.RequestLocked(key, SkillFWBoundaryRoundAdvance, actor)
	req.Targets = []SkillFWActorRef{ref}
	out := SkillFWLiveRoundEnd{}
	var turnEndSeqBefore, turnEndSeqAfter uint64
	prepare := func(rt *SkillFWLiveRuntime, req SkillFWLiveRequest) (SkillFWLivePlan, []SkillFWIssue) {
		var ops []SkillFWLiveOperation
		ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpTurnEnd, Effect: SkillFWEffectKey{Slot: 1}, Data: SkillFWLiveCooldownStep{}})
		// Slot 1 触发 "turn-end" 事件（该区间新施加/刷新的状态跳过同一次 6019 Slot 3 扣减，避免自相吞噬）；
		// CD -1 与 DOT/HOT 结算已迁至自己回合开始（selectActorLocked），此处仅保留行动者回合末的旧状态寿命递减（Slot 3）。
		if !actor.IsDead {
			ops = append(ops,
				SkillFWLiveOperation{Kind: SkillFWOpTurnEnd, Effect: SkillFWEffectKey{Slot: 3}, Targets: []SkillFWActorRef{ref}, Data: SkillFWLiveStatusStep{Phase: SkillFWPhaseOwnerTurnEnd}})
		}
		if e.supportEnabled {
			ops = append(ops,
				SkillFWLiveOperation{Kind: SkillFWOpSupport, Effect: SkillFWEffectKey{Slot: 4}, Data: SkillFWLiveSupportStep{Action: SkillFWLiveSupportEnergyUp}},
				SkillFWLiveOperation{Kind: SkillFWOpSupport, Effect: SkillFWEffectKey{Slot: 5}, Data: SkillFWLiveSupportStep{Action: SkillFWLiveSupportPending}})
			// 设备保护按受益方对侧的行动计次，己方行动不消耗保护次数。
			if actor.Side != e.playerSide {
				ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpSupport, Effect: SkillFWEffectKey{Slot: 6}, Data: SkillFWLiveSupportStep{Action: SkillFWLiveSupportGuard}})
			}
			ops = append(ops, SkillFWLiveOperation{Kind: SkillFWOpSupport, Effect: SkillFWEffectKey{Slot: 7}, Data: SkillFWLiveSupportStep{Action: SkillFWLiveSupportFloating}})
		}
		return SkillFWLivePlan{Operations: ops}, nil
	}
	execute := func(rt *SkillFWLiveRuntime, op SkillFWLiveOperation, res *SkillFWLiveResult) []SkillFWIssue {
		switch op.Kind {
		case SkillFWOpTurnEnd:
			switch step := op.Data.(type) {
			case SkillFWLiveCooldownStep:
				turnEndSeqBefore = e.buffApplySeq
				issues := rt.SkillAllEmitLocked(SkillAllEvent{Name: "turn-end", Causal: "turn-end", Actor: actor, Target: actor}, nil)
				e.wbEnrageOnFieldTurnEndLocked(actor)
				e.rogueOnEnemyTurnEndLocked(actor)
				turnEndSeqAfter = e.buffApplySeq
				return issues
			case SkillFWLiveStatusStep:
				switch step.Phase {
				case SkillFWPhaseRoundEndSettle:
					out.Wires = append(out.Wires, rt.SettleActorStatusesLocked(actor)...)
				case SkillFWPhaseOwnerTurnEnd:
					out.Expired = append(out.Expired, rt.tickActorBuffsExcludingSeqLocked(actor, turnEndSeqBefore, turnEndSeqAfter)...)
				default:
					return skillFWLiveIssue(SkillFWCodeUnknownDomain, "unknown live status step")
				}
				return nil
			}
			return skillFWLiveIssue(SkillFWCodeUnknownDomain, "unknown turn-end step payload")
		case SkillFWOpSupport:
			step, ok := op.Data.(SkillFWLiveSupportStep)
			if !ok {
				return skillFWLiveIssue(SkillFWCodeUnknownDomain, "unknown support step payload")
			}
			switch step.Action {
			case SkillFWLiveSupportEnergyUp:
				pt, gained := rt.AdvanceSupportEnergyLocked()
				out.Support.Pt, out.Support.EnergyGained = pt, gained
			case SkillFWLiveSupportPending:
				e.clearPendingSupportLocked()
			case SkillFWLiveSupportGuard:
				out.Support.GuardExpired = rt.TickSupportGuardLocked()
			case SkillFWLiveSupportFloating:
				out.Support.FloatingLeft = rt.CheckFloatingSupportUpkeepLocked()
			default:
				return skillFWLiveIssue(SkillFWCodeUnknownDomain, "unknown support step")
			}
			return nil
		}
		return skillFWLiveIssue(SkillFWCodeUnknownDomain, "unsupported lifecycle operation")
	}
	project := func(rt *SkillFWLiveRuntime, res *SkillFWLiveResult) []SkillFWIssue {
		// 6019 的 6020/6016 投影由入口按本结果事实构建；这里不执行任何业务操作。
		return nil
	}
	out.Result = rt.SkillFWRunSettlementLocked(req, prepare, execute, project)
	out.Support.Pt = e.supportPt
	return out
}

// SettleActorStatusesLocked 结算单个行动者的 DOT/HOT（旧 TickActorBuffSettlement 的
// 业务基元），保留自动状态 DOT 通道与表现 wire 入队。
func (rt *SkillFWLiveRuntime) SettleActorStatusesLocked(actor *CombatFighter) []buffEffectWire {
	e := rt.Engine
	out := e.tickFighterSettlementLocked(actor)
	out = append(out, e.tickAutomaticStatusDOTLocked(actor)...)
	for _, w := range out {
		e.queueBuffEffectLocked(w)
	}
	return out
}

// SettleBattleStatusesLocked 结算全场 DOT/HOT（旧 TickBuffSettlement 的业务基元）。
// 只走 tickFighterSettlementLocked 这一条：自动状态 DOT（烧伤/腐蚀/感电）按原口径
// 只在**目标自身行动回合**结算，不因全局回合末多跳一次；表现 wire 由本入口入队。
func (rt *SkillFWLiveRuntime) SettleBattleStatusesLocked() []buffEffectWire {
	e := rt.Engine
	var out []buffEffectWire
	settleSide := func(m map[int32]*CombatFighter) {
		for _, pos := range combatPositions() {
			if f, ok := m[pos]; ok {
				out = append(out, e.tickFighterSettlementLocked(f)...)
			}
		}
	}
	settleSide(e.Players)
	settleSide(e.Enemies)
	for _, w := range out {
		e.queueBuffEffectLocked(w)
	}
	return out
}
