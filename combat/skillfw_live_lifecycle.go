package combat

// SkillFW live lifecycle owner (t3).
//
// 本文件是新框架对「回合波次 / 状态寿命 / 致命 / 支援维护」的唯一所有者实现。
// 旧公开入口（AdvanceTimeline / NextRound / AdvanceWave / TickActorBuffs /
// TickActorCooldowns / TickSupportGuard / CheckFloatingSupportUpkeep /
// AdvanceSupportEnergy 等）只做加锁 + 委派，不再各自持有一份生命周期编排，
// 也不在新框架推进后再同步一次旧状态。
//
// 权威状态仍只有战斗内那一份 CombatFighter/CombatSkill/CombatBuff（见
// skillfw_live_state.go）：本文件不复制战斗、不重建快照、不改写已提交事实。
// 所有方法都要求调用方已独占 e.mu；跨包入口用 CombatEngine.SkillFWWithLive。

import (
	"fmt"
	"log"
	"time"

	"server/config"
)

// BeginBattleLocked 按当前 e.BattleID 安装本场身份，返回是否发生了换局。
//
// 生命周期作用域（战斗级计数 / 绑定世代 / 请求账本）必须一场一份：
// 同一 CombatEngine 在会话内可以 LoadBattle 到另一场（engine.go），旧账本里
// 同 Key 的结果、旧 CastID/SettlementID、旧入场世代与旧随机源都不能跨场复用。
// 判据是 Runtime.RNG 记录的战斗号（t1 用 BattleID 播种）；一致即本场已安装。
// 入场世代只增不减（gens 不回收），换场时把当前单位重签一次，使上一场的
// ActorRef 在本场一律解析失败。
func (rt *SkillFWLiveRuntime) BeginBattleLocked() bool {
	e := rt.Engine
	if rt.RNG != nil && rt.RNG.SkillFWBattleID() == int64(e.BattleID) {
		return false
	}
	e.resetSkillFullModRuntimesLocked()
	rt.RNG = SkillFWNewBattleRNG(int64(e.BattleID), skillFWStringHash(e.SessionID))
	rt.castSeq, rt.settlementSeq, rt.invocationSeq = 0, 0, 0
	rt.eventSeq = 0
	rt.allEvents = nil
	rt.allStartEmitted = nil
	rt.allLimits = nil
	rt.allRoundClock = uint64(uint32(e.Round))
	rt.ownerTurns = nil
	rt.casts = make(map[string]SkillFWLiveResult)
	rt.supportActions = nil
	rt.supportSeq = 0
	rt.settlements = make(map[string]SkillFWLiveResult)
	rt.State.commits = make(map[uint64]skillFWCommitRecord)
	rt.State.castActors = make(map[uint64]SkillFWActorRef)
	rt.State.deltas = make(map[SkillFWDeltaIdemKey]skillFWIdemRecord)
	rt.State.StatusMeta = make(map[*CombatBuff]SkillFWLiveStatusMeta)
	rt.State.snapshotSeq, rt.State.commandSeq = 0, 0
	rt.State.events = nil
	rt.activeCompatSeq, rt.lastActiveInv, rt.activeOpSubSeq = 0, 0, 0
	for _, f := range rt.FightersLocked() {
		f.skillFWActor = SkillFWActorRef{}
		f.skillFWBindingGen = 0
	}
	rt.AdmitFormationLocked()
	return true
}

// BeginNewBattleForLoadLocked 是真实LoadBattle/创建边界的强制新局：即使配置BattleID
// 与上一场相同（同关重开），也必须以真正战局边界隔离新请求/提交/增量账本与绑定/
// 入场身份。NextRound/BeginWave的同场调用仍走BeginBattleLocked（等ID即本场，无副作用），
// 普通同场支援reset/回合/换波不误清本场结果。调用方必须已持e.mu。
func (rt *SkillFWLiveRuntime) BeginNewBattleForLoadLocked() bool {
	e := rt.Engine
	e.resetSkillFullModRuntimesLocked()
	rt.RNG = SkillFWNewBattleRNG(int64(e.BattleID), skillFWStringHash(e.SessionID))
	rt.castSeq, rt.settlementSeq, rt.invocationSeq = 0, 0, 0
	rt.eventSeq = 0
	rt.allEvents = nil
	rt.allStartEmitted = nil
	rt.allLimits = nil
	rt.allRoundClock = uint64(uint32(e.Round))
	rt.ownerTurns = nil
	rt.casts = make(map[string]SkillFWLiveResult)
	rt.supportActions = nil
	rt.supportSeq = 0
	rt.settlements = make(map[string]SkillFWLiveResult)
	rt.State.commits = make(map[uint64]skillFWCommitRecord)
	rt.State.castActors = make(map[uint64]SkillFWActorRef)
	rt.State.deltas = make(map[SkillFWDeltaIdemKey]skillFWIdemRecord)
	rt.State.StatusMeta = make(map[*CombatBuff]SkillFWLiveStatusMeta)
	rt.State.snapshotSeq, rt.State.commandSeq = 0, 0
	rt.State.events = nil
	rt.activeCompatSeq, rt.lastActiveInv, rt.activeOpSubSeq = 0, 0, 0
	for _, f := range rt.FightersLocked() {
		f.skillFWActor = SkillFWActorRef{}
		f.skillFWBindingGen = 0
	}
	rt.AdmitFormationLocked()
	return true
}

func (e *CombatEngine) resetSkillFullModRuntimesLocked() {
	e.resetPart02RuntimeLocked()
	e.resetPart03RuntimeLocked()
	e.resetPart04RuntimeLocked()
}

func (e *CombatEngine) resetSkillFullModWaveRuntimesLocked() {
	e.resetPart03WaveRuntimeLocked()
	e.resetPart04WaveRuntimeLocked()
}

// AdmitFormationLocked 把当前在场单位登记进本场运行时。首次入场签发 Gen；
// 换波/召唤产生的新 Fighter 在同位得到新 Gen（旧对象不回收，旧 Ref 解析失败）。
// 只登记登记表，不改任何战斗数值。
func (rt *SkillFWLiveRuntime) AdmitFormationLocked() {
	for _, f := range rt.FightersLocked() {
		rt.ActorLocked(f)
	}
}

// RunActorTurnStartLocked is the committed turn-start event frame. Its stable
// identity is the actual selected generation+TurnID, including queued extra turns.
func (rt *SkillFWLiveRuntime) RunActorTurnStartLocked(actor *CombatFighter) SkillFWLiveResult {
	if rt != nil && rt.Engine != nil {
		rt.Engine.skillFullRefreshAllPassiveDerivedLocked()
	}
	req := rt.RequestLocked(fmt.Sprintf("skillall:turn-start:%s:%d", actorKey(actor), rt.Engine.roundStartTurnID), SkillFWBoundaryRoundAdvance, actor)
	return rt.SkillFWRunSettlementLocked(req, func(*SkillFWLiveRuntime, SkillFWLiveRequest) (SkillFWLivePlan, []SkillFWIssue) {
		return SkillFWLivePlan{Operations: []SkillFWLiveOperation{{Kind: SkillFWOpTurnStart}}}, nil
	}, func(rt *SkillFWLiveRuntime, _ SkillFWLiveOperation, _ *SkillFWLiveResult) []SkillFWIssue {
		return rt.SkillAllEmitLocked(SkillAllEvent{Name: "turn-start", Causal: fmt.Sprint(req.TurnID), Actor: actor, Target: actor}, nil)
	}, func(*SkillFWLiveRuntime, *SkillFWLiveResult) []SkillFWIssue { return nil })
}

// NextRoundLocked 推进全局回合号并执行该时点唯一的回合钩子。
func (rt *SkillFWLiveRuntime) NextRoundLocked() {
	rt.BeginBattleLocked()
	e := rt.Engine
	e.Round++
	rt.allRoundClock++
	// t103 / 15007902：每经过 2 回合按原文概率生成"待发偏斜"，等下一次真正受击消费。
	e.t103RollPendingDeflectLocked()
}

// BeginWaveLocked 换波的生命周期相：波次/回合/行动账复位并清临时状态。
// 返回 false 表示已是末波，不做任何写入。敌人重建与被动重挂由入口在同一次
// 换波内完成（InitWave / ReattachPassivesAfterClear / OnBattleStartPassivesLocked），
// 之后必须调用 AdmitFormationLocked 让新一波敌人拿到本场新世代。
func (rt *SkillFWLiveRuntime) BeginWaveLocked() bool {
	rt.BeginBattleLocked()
	e := rt.Engine
	battleID := e.BattleID
	if e.Wave >= config.GetConfigManager().EnemyWaveCountByBattle(battleID) {
		return false
	}
	prevRound := e.Round
	e.Wave++
	e.Round = 1
	e.CycleRound = 1
	rt.allRoundClock++
	e.State = StateInit
	e.CurrentActor = nil
	e.LastSkillRes = nil
	e.actedThisRound = make(map[string]bool)
	e.currentActorGaugeConsumed = false
	e.extraTurnQueue = nil
	e.currentTurnIsExtra = false
	e.StoryTriggered = false
	e.PendingStory = false
	e.UpdatedAt = time.Now()
	e.resetSkillFullModWaveRuntimesLocked()
	// 跨小波保留在场支援的节拍与入场基准，对齐复位后的 e.Round=1，避免浮空周期或设备 assistsup 错位。
	if e.supportFloatingEnterRound > 0 {
		rem := e.supportNextStrikeRound - prevRound
		if rem < 1 {
			rem = 1
		}
		e.supportFloatingEnterRound = 1
		e.supportNextStrikeRound = 1 + rem
	}
	e.supportStrikeRound = 0
	if e.supportAssistEnterRound > 0 {
		e.supportAssistEnterRound = 1
	}
	// Step 3.3 + [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-04：
	// PvE 换波保留存活角色身上的 Buff/Debuff 剩余回合（随 6014 showbufflist 带入下一波），
	// 仅将 IsNew 置 false 避免换波重播施加特效；同时将我方行动条 Proceeding 归零，
	// 使新一波与新入场敌军从同一起跑线重新跑条（hasStartedFirstTurn 绝不清零）。
	for _, pos := range combatPositions() {
		if p := e.Players[pos]; p != nil {
			p.Proceeding = 0
		}
	}
	for _, f := range rt.FightersLocked() {
		if f == nil {
			continue
		}
		for _, b := range f.Buffs {
			if b != nil {
				b.IsNew = false
			}
		}
	}
	rt.pruneStatusMetaLocked()
	return true
}

// ClearStatusesLocked 是状态清理唯一实现：保留 keepStateID 的实例（<=0 全清），
// 同时把移植元数据（来源/总寿命）与实际 buff 实例对齐，避免悬空指针。
func (rt *SkillFWLiveRuntime) ClearStatusesLocked(keepStateID int32) {
	rt.Engine.clearBuffsKeepLocked(keepStateID)
	rt.pruneStatusMetaLocked()
}

func (rt *SkillFWLiveRuntime) pruneStatusMetaLocked() {
	live := make(map[*CombatBuff]struct{})
	for _, f := range rt.FightersLocked() {
		for _, b := range f.Buffs {
			if b != nil {
				live[b] = struct{}{}
			}
		}
	}
	for b := range rt.State.StatusMeta {
		if _, ok := live[b]; !ok {
			delete(rt.State.StatusMeta, b)
		}
	}
}

// TickActorBuffsLocked 递减指定行动者自身的状态寿命。
func (rt *SkillFWLiveRuntime) TickActorBuffsLocked(actor *CombatFighter) []string {
	return rt.tickActorBuffsExcludingSeqLocked(actor, 0, 0)
}

func (rt *SkillFWLiveRuntime) tickActorBuffsExcludingSeqLocked(actor *CombatFighter, excludeSeqStart, excludeSeqEnd uint64) []string {
	if actor == nil {
		return nil
	}
	logs := rt.Engine.tickFighterBuffsExcludingSeqLocked(actor, excludeSeqStart, excludeSeqEnd)
	rt.pruneStatusMetaLocked()
	return logs
}

// TickBattleBuffsLocked 递减全场状态寿命（离线/兜底路径保留同一实现）。
func (rt *SkillFWLiveRuntime) TickBattleBuffsLocked() []string {
	var logs []string
	tickSide := func(m map[int32]*CombatFighter) {
		for _, pos := range combatPositions() {
			if f, ok := m[pos]; ok {
				logs = append(logs, rt.Engine.tickFighterBuffsLocked(f)...)
			}
		}
	}
	tickSide(rt.Engine.Players)
	tickSide(rt.Engine.Enemies)
	rt.pruneStatusMetaLocked()
	return logs
}

// TickActorCooldownsLocked 结算自身行动回合的技能冷却。
func (rt *SkillFWLiveRuntime) TickActorCooldownsLocked(actor *CombatFighter) {
	if actor == nil {
		return
	}
	TickCooldowns(actor)
}

// TickRoundCooldownsLocked 结算双方技能冷却（全局模式）。
func (rt *SkillFWLiveRuntime) TickRoundCooldownsLocked() {
	for _, f := range rt.Engine.Players {
		TickCooldowns(f)
	}
	for _, f := range rt.Engine.Enemies {
		TickCooldowns(f)
	}
}

// AdvanceSupportEnergyLocked 推进一个回合的支援自然回能（+supportGain，维持消耗由 CheckFloatingSupportUpkeepLocked 结算）。
func (rt *SkillFWLiveRuntime) AdvanceSupportEnergyLocked() (int32, bool) {
	e := rt.Engine
	if !e.supportEnabled {
		return 0, false
	}
	before := e.supportPt
	if e.supportGain > 0 {
		e.supportPt += e.supportGain
	}
	if e.supportPt > e.supportMax {
		e.supportPt = e.supportMax
	}
	if e.supportPt < 0 {
		e.supportPt = 0
	}
	return e.supportPt, e.supportPt != before
}

// TickSupportGuardLocked 回合末递减设备型支援的立场回合数；返回是否本次到期。
func (rt *SkillFWLiveRuntime) TickSupportGuardLocked() bool {
	e := rt.Engine
	if e.supportGuard.invincibleRounds > 0 {
		e.supportGuard.invincibleRounds--
	}
	if e.supportGuard.immunityRounds > 0 {
		e.supportGuard.immunityRounds--
	}
	if e.supportGuard.stateID != 0 && e.supportGuard.invincibleRounds <= 0 && e.supportGuard.immunityRounds <= 0 {
		log.Printf("[COMBAT] 设备支援立场到期 overview=%d", e.supportGuard.stateID)
		ov := e.supportGuard.stateID
		e.supportGuard = supportGuardState{}
		e.supportAssistEnterRound = 0 // 离场后 assistsup 必须回 0（pos9 已不在场）
		// t16(C 组)：到期必须补「离场」stage，否则客户端 RoundEnd 不触发（15500x03 永不播）。
		e.queueSupportExitStageLocked(ov)
		return true
	}
	return false
}

// CheckFloatingSupportUpkeepLocked 在回合末结算浮空支援「每回合消耗 holdingCost」。
// 若当前战术点不足以支付 holdingCost，则挂起 supportparam=24 自动离场；
// 否则扣除当回合维持消耗 holdingCost（第 4 回合支援攻击不再重复扣费）。
func (rt *SkillFWLiveRuntime) CheckFloatingSupportUpkeepLocked() bool {
	e := rt.Engine
	if !e.supportEnabled || e.pendingSupport != nil {
		return false
	}
	u := e.supportUnitByTypeLocked(2)
	if u == nil || !u.Active || u.HoldingCost <= 0 {
		return false
	}
	if e.supportPt >= u.HoldingCost {
		e.supportPt -= u.HoldingCost
		log.Printf("[COMBAT] 浮空支援每回合维持消耗 pos=%d 支援=%d -%d 剩余能量=%d/%d",
			u.Pos, u.SupportID, u.HoldingCost, e.supportPt, e.supportMax)
		return false
	}
	u.Active = false
	e.supportFloatingEnterRound = 0
	e.supportNextStrikeRound = 0
	e.clearSupportAuraLocked()
	// 本回合已经打过节拍攻击 ⇒ 出场行用「攻击并出场」（15700x04），否则纯「出场」（15700x03）。
	e.pendingSupport = &pendingSupportAction{unit: u, action: SupportActionAutoLeave,
		activeExit: e.supportStrikeRound == e.Round}
	log.Printf("[COMBAT] 浮空支援战术点不足自动离场 pos=%d 支援=%d 能量=%d 需=%d",
		u.Pos, u.SupportID, e.supportPt, u.HoldingCost)
	return true
}
