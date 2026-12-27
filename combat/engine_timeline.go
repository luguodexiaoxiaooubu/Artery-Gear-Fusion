package combat

import (
	"log"
)

// proceedingPerStep is the single timeline increment applied to every unit alike.
//
// It used to be 0.15 for players and 0.10 for enemies; with real config speeds
// (Nio 102000 vs puppet 79000) that made players gain 0.153/step against the
// enemies' 0.079/step, so enemies almost never won the roll and the round could
// stall with both sides waiting (observed live: RoundStart round=5 with no
// follow-up). One constant plus the per-round 'already acted' bookkeeping below
// guarantees every living unit gets its turn.
const proceedingPerStep = 0.10

func (e *CombatEngine) hasPendingActors() bool {
	hasActed := len(e.actedThisRound) > 0
	for _, p := range e.Players {
		if p != nil && !p.IsDead && (!hasActed || !e.actedThisRound[e.actorKeyLocked(p)]) && !e.wave2NpBHasFrozenGauge(p) {
			return true
		}
	}
	for _, em := range e.Enemies {
		if em != nil && !em.IsDead && (!hasActed || !e.actedThisRound[e.actorKeyLocked(em)]) && !e.wave2NpBHasFrozenGauge(em) {
			return true
		}
	}
	return false
}

// AdvanceTimeline returns the next unit to act this round.
//
// Guarantees (the round=5 live deadlock came from violating all three):
//  1. one shared progression rate for both sides
//  2. highest progression wins, regardless of side (no 'player first' pass)
//  3. a unit never acts twice in the same round; when everybody has acted the
//     bookkeeping resets so the next round starts clean
//  4. no unit is left pinned at 1.0 without acting, so the queue cannot jam
func (e *CombatEngine) AdvanceTimeline() *CombatFighter {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.SkillFWLiveLocked().AdvanceTimelineLocked()
}

// AdvanceTimelineLocked 是行动波次的唯一所有者（t3）。旧公开入口只做加锁 + 委派，
// 不再在旧生命周期跑完后同步另一份状态。调用方必须已独占 e.mu。
func (rt *SkillFWLiveRuntime) AdvanceTimelineLocked() *CombatFighter {
	rt.BeginBattleLocked()
	e := rt.Engine
	e.enterTextDescScopeLocked()
	defer e.exitTextDescScopeLocked()
	if e.actedThisRound == nil {
		e.actedThisRound = make(map[string]bool)
	}

	// Consume CurrentActor's bar if its regular turn ended without ExecuteSkill
	// (e.g., stunned/skipped/DOT death or timeline-only loops), so it can never jam
	// at >=1.0. Normal casts already set actor.Proceeding = 0 before post-action pushes
	// and mark currentActorGaugeConsumed = true, so >=1.0 gauge pushes are preserved!
	if prev := e.CurrentActor; prev != nil && !e.currentTurnIsExtra && !e.currentActorGaugeConsumed {
		prev.Proceeding = 0
		e.currentActorGaugeConsumed = true
	}

	if extra := e.popExtraTurnLocked(); extra != nil {
		return rt.selectActorWithExtraLocked(extra, true)
	}
	if opener := e.t311NextPendingReviveOpenerLocked(); opener != nil {
		return rt.selectActorLocked(opener)
	}

	// Everyone alive has acted -> new round.
	//
	// t19：这里同时是"整巡（full battlefield cycle）"边界，也是义肢排异
	// （weary）唯一的真实推进点。单位必须与客户端/HelpData 100302 的
	// 「连续作战回合数」一致：整巡 = 场上每一个存活单位各行动过一次，
	// 因此单次行动（6019）绝不能让 weary 变化，否则 4v4 下触发速度会放
	// 大 5~8 倍。推进在锁内就地完成（advanceWearyLocked 不加锁），禁止
	// 在此调用会再次 Lock 的 AdvanceWeary()。
	if !e.hasPendingActors() {
		clear(e.actedThisRound)
		if e.CycleRound <= 0 {
			e.CycleRound = 1
		}
		e.CycleRound++
		for _, ev := range e.advanceWearyLocked() {
			if ev.Triggered {
				log.Printf("[COMBAT] 排异生效(整巡) battleId=%d wave=%d round=%d side=%s pos=%d %s weary %d->%d buff=%d(挂载=%v)",
					e.BattleID, e.Wave, e.Round, ev.Side, ev.Pos, ev.Name, ev.Before, ev.After, RejectionBuffStateID, ev.Buffed)
				continue
			}
			log.Printf("[COMBAT] 排异推进(整巡) battleId=%d wave=%d round=%d side=%s pos=%d %s weary %d->%d",
				e.BattleID, e.Wave, e.Round, ev.Side, ev.Pos, ev.Name, ev.Before, ev.After)
		}
	}

	// Already-charged unit acts immediately (highest progression first).
	if u := e.highestCharged(); u != nil {
		return rt.selectActorLocked(u)
	}

	// Advance until someone charges up.
	// HelpData 100301: ALL living non-frozen units advance together by speed so fast
	// units can lap slow units and >=100% gauge pushes let an already-acted unit act again.
	// actedThisRound only tracks full-cycle completion (CycleRound / Weary) and never locks turns.
	type pendingStep struct {
		f   *CombatFighter
		inc float32
	}
	var pendBuf [16]pendingStep
	pend := pendBuf[:0]
	for _, p := range e.Players {
		if p != nil && !p.IsDead && !fighterHasActionBarFreeze(p) && !e.wave2NpBHasFrozenGauge(p) {
			pend = append(pend, pendingStep{f: p, inc: float32(p.EffectiveSpd()) / 100000.0 * proceedingPerStep})
		}
	}
	for _, em := range e.Enemies {
		if em != nil && !em.IsDead && !fighterHasActionBarFreeze(em) && !e.wave2NpBHasFrozenGauge(em) {
			pend = append(pend, pendingStep{f: em, inc: float32(em.EffectiveSpd()) / 100000.0 * proceedingPerStep})
		}
	}
	// Advance simultaneously step-by-step until at least one pending unit reaches >= 1.0.
	// Do not clamp at 1.0 here so higher overflow decides act order (HelpData 100301).
	if len(pend) > 0 {
		for step := 0; step < 1000; step++ {
			for i := range pend {
				if pend[i].inc == 0 {
					continue
				}
				pend[i].f.Proceeding += pend[i].inc
			}
			if u := e.highestCharged(); u != nil {
				return rt.selectActorLocked(u)
			}
		}
	}

	// Nothing charged within the budget: force the fastest pending unit so the
	// round can never stall (players wait for input, enemies are driven here).
	if u := e.fastestPending(); u != nil {
		u.Proceeding = 1.0
		return rt.selectActorLocked(u)
	}
	return nil
}

// pendingActors returns living units that have not acted yet this round.
// Callers must hold e.mu.
func (e *CombatEngine) pendingActors() []*CombatFighter {
	out := make([]*CombatFighter, 0, len(e.Players)+len(e.Enemies))
	hasActed := len(e.actedThisRound) > 0
	for _, p := range sortedFighters(e.Players) {
		if !p.IsDead && (!hasActed || !e.actedThisRound[e.actorKeyLocked(p)]) && !e.wave2NpBHasFrozenGauge(p) {
			out = append(out, p)
		}
	}
	for _, em := range sortedFighters(e.Enemies) {
		if !em.IsDead && (!hasActed || !e.actedThisRound[e.actorKeyLocked(em)]) && !e.wave2NpBHasFrozenGauge(em) {
			out = append(out, em)
		}
	}
	return out
}

// highestCharged returns the living, non-frozen unit with the top progression,
// or nil when none has reached 1.0. Callers must hold e.mu.
func (e *CombatEngine) highestCharged() *CombatFighter {
	var best *CombatFighter
	var bestProc float32 = 1.0
	var bestPos int32
	bestSideRank := 2
	consider := func(m map[int32]*CombatFighter, sideRank int) {
		for _, u := range m {
			if u == nil || u.IsDead || u.Proceeding < 1.0 || e.wave2NpBHasFrozenGauge(u) {
				continue
			}
			if best == nil || u.Proceeding > bestProc || (u.Proceeding == bestProc && (sideRank < bestSideRank || (sideRank == bestSideRank && u.Position < bestPos))) {
				best, bestProc, bestPos, bestSideRank = u, u.Proceeding, u.Position, sideRank
			}
		}
	}
	consider(e.Players, 0)
	consider(e.Enemies, 1)
	return best
}

// The normal charge loop never advances a stopped bar (5112). If every
// eligible unit is stopped, keep the legacy deadlock escape: a nil actor
// would terminate an offline battle. The predictor uses the same order.
type fallbackPriority struct {
	stopped, acted bool
	speed          int32
}

func (p fallbackPriority) ahead(other fallbackPriority) bool {
	if p.stopped != other.stopped {
		return !p.stopped
	}
	if p.acted != other.acted {
		return !p.acted
	}
	return p.speed > other.speed
}

func (e *CombatEngine) fastestPending() *CombatFighter {
	var best *CombatFighter
	var rank fallbackPriority
	consider := func(m map[int32]*CombatFighter) {
		for _, u := range sortedFighters(m) {
			if u.IsDead || e.wave2NpBHasFrozenGauge(u) {
				continue
			}
			next := fallbackPriority{stopped: fighterHasActionBarFreeze(u), acted: e.actedThisRound[e.actorKeyLocked(u)], speed: u.EffectiveSpd()}
			if best == nil || next.ahead(rank) {
				best, rank = u, next
			}
		}
	}
	consider(e.Players)
	consider(e.Enemies)
	return best
}

func (e *CombatEngine) isCurrentExtraTurnActorLocked(actor *CombatFighter) bool {
	return e != nil && actor != nil && e.currentTurnIsExtra && e.CurrentActor == actor
}

// selectActor 旧入口只委派生命周期所有者；调用方必须已持 e.mu。
func (e *CombatEngine) selectActor(u *CombatFighter) *CombatFighter {
	return e.SkillFWLiveLocked().selectActorLocked(u)
}

// selectActorLocked 是回合边界与行动标记的唯一所有者（t3）：t35 个体回合结束/开始
// 子句、追加回合、行动标记与单位首次入场的世代签发都在此点发生。
// Callers must hold e.mu.
func (rt *SkillFWLiveRuntime) selectActorLocked(u *CombatFighter) *CombatFighter {
	return rt.selectActorWithExtraLocked(u, false)
}

func (rt *SkillFWLiveRuntime) selectActorWithExtraLocked(u *CombatFighter, isExtra bool) *CombatFighter {
	e := rt.Engine
	// A new selection invalidates the previous owner's periodic window even
	// when the newly selected actor is dead and will not settle statuses.
	rt.periodicOwner = nil
	rt.periodicStartSeq = 0
	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-06：统一追加回合与常规回合的个体回合结束边界，
	// 与 6019 RunActorRoundEndLocked 对齐：无论是否同单位追加回合（isExtra && prev == u），
	// 上一行动结束时均触发 onActorTurnEndLocked(prev)，避免 buff tick 与 SkillAll "turn-end" 割裂。
	if prev := e.CurrentActor; prev != nil {
		prevBoundary := e.inBoundarySettlement
		e.inBoundarySettlement = true
		e.onActorTurnEndWithExtraLocked(prev, isExtra)
		rt.runActorTurnEndFallbackLocked(prev)
		e.inBoundarySettlement = prevBoundary
	}
	e.currentTurnIsExtra = isExtra
	if !isExtra {
		e.actedThisRound[e.actorKeyLocked(u)] = true
		e.currentActorGaugeConsumed = false
		if u.Proceeding < 1.0 {
			u.Proceeding = 1.0
		}
	}
	e.CurrentActor = u
	e.State = StateTurnReady
	e.roundStartTurnID++
	rt.traceSelectTurn(u, isExtra)
	// t11 51300006「绝不气馁！」：自身回合开始时重新开始计算受到攻击次数。
	// 51300012/20/41/58 的 SuperCatReduceStacks 为整场战斗叠层/衰减计数，绝不可在回合初清零。
	if u != nil && superCatCanonicalID(u.SuperCatBallID) == 51300006 {
		u.SuperCatReduceStacks = 0
	}
	// t35：个体回合开始分发（F8「敌方回合开始时」子句的落点）。
	e.onActorTurnStartLocked(u)
	if rt.ownerTurns == nil {
		rt.ownerTurns = make(map[SkillFWActorRef]uint64)
	}
	rt.ownerTurns[rt.ActorLocked(u)]++
	rt.RunActorTurnStartLocked(u)
	e.applyRoundStartStatusSkillsLocked()
	// t103：赤鬼东云「内敛之鬼」——「该效果在任意目标回合开始时刷新」。
	// 语义是**任意单位**（含敌方）回合开始都重算一次，且是覆盖写（不叠加），
	// 因此临时暴击率/暴伤加成会在下一次任意回合开始时才折算进攻击力。
	e.refreshCritConversionsLocked()
	// t299：纱卡布拉 15001502/04「每 1 点能量提升自身 1% 攻击力，任意角色回合开始时刷新」。
	e.t299RefreshCPAtkLocked()
	// Step 2：CD -1 迁至自己回合开始；首次自己回合开始跳过自然 -1 以保留配表 initCD（跨波不重置）。
	if u != nil {
		if !u.hasStartedFirstTurn {
			u.hasStartedFirstTurn = true
		} else {
			rt.TickActorCooldownsLocked(u)
		}
		// Step 3.1：DOT/HOT 迁至自己回合开始（6016 preparebelist / deathlist / patchlist）。
		wasAlive := !u.IsDead
		prevBoundary := e.inBoundarySettlement
		e.inBoundarySettlement = true
		e.arenaFieldRuleOnTurnStartLocked()
		if !u.IsDead {
			rt.SettleActorStatusesLocked(u)
			rt.periodicOwner = u
			rt.periodicStartSeq = e.buffApplySeq
		}
		e.inBoundarySettlement = prevBoundary
		if wasAlive && u.IsDead {
			e.recordBoundaryDeathLocked(u)
			e.logTurnSkipLocked(u, "dead_dot")
		} else if !u.IsDead && IsFighterStunned(u) {
			e.logTurnSkipLocked(u, "stunned")
		}
	}
	return u
}

// NextRound increments round
func (e *CombatEngine) NextRound() {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.SkillFWLiveLocked().NextRoundLocked()
}

// currentCycleRoundLocked 返回整巡（全场存活单位各行动一次）推进的真实回合号；
// 未经过 AdvanceTimeline 初始化的零值引擎视为第 1 回合。
func (e *CombatEngine) currentCycleRoundLocked() int32 {
	if e != nil && e.CycleRound > 0 {
		return e.CycleRound
	}
	return 1
}

// A slot can be reused before the grant is consumed. Keep its original
// occupant even when the replacement has the same template ID.
type queuedExtraTurn struct {
	reviveSeq uint64
	key       string
	owner     *CombatFighter
}

func newQueuedExtraTurn(f *CombatFighter) queuedExtraTurn {
	return queuedExtraTurn{key: actorKey(f), owner: f, reviveSeq: f.reviveSeq}
}

func (q queuedExtraTurn) live(e *CombatEngine) bool {
	f := q.owner
	if f == nil || f.IsDead || f.reviveSeq != q.reviveSeq || actorKey(f) != q.key {
		return false
	}
	if f.Side == SideEnemy {
		return e.Enemies[f.Position] == f
	}
	return e.Players[f.Position] == f
}

func (e *CombatEngine) hasLiveExtraTurnLocked() bool {
	for _, q := range e.extraTurnQueue {
		if q.live(e) {
			return true
		}
	}
	return false
}

// queueExtraTurnLocked 追加回合唯一入口（调用方持 e.mu）。
// 5115 禁制结界（自身）与 5116 绝对秩序（对侧敌方）均拦截入队；到期/无结界照常入队；
// 死者不入队。消费通道 popExtraTurnLocked 不受影响（t151）。
func (e *CombatEngine) queueExtraTurnLocked(actor *CombatFighter) {
	if actor != nil && !actor.IsDead && !e.FighterForbidsExtraTurnLocked(actor) {
		e.extraTurnQueue = append(e.extraTurnQueue, newQueuedExtraTurn(actor))
		e.traceTurnQueued(actor)
	}
}

func (e *CombatEngine) popExtraTurnLocked() *CombatFighter {
	for len(e.extraTurnQueue) > 0 {
		q := e.extraTurnQueue[0]
		e.extraTurnQueue[0] = queuedExtraTurn{}
		e.extraTurnQueue = e.extraTurnQueue[1:]
		live := q.live(e)
		e.traceTurnPopped(live)
		if live {
			return q.owner
		}
	}
	return nil
}

// proceedingEffectID 是 BuffeffectData_Xls 里 beInfluence==1 的真实行
// （51158241，无 beAddEffect/无飘字，纯行动条刷新），客户端
// CombatActorBase.lua:1403-1404 按 beInfluence==1 读 parameter1 → RefreshPreceedCell，
// 把 self.proceeding 设为 parameter1（绝对值，非增量）。
const proceedingEffectID int32 = 51158241

func (e *CombatEngine) addProceedingLocked(actor *CombatFighter, amount float32) {
	e.addProceedingWithOptionsLocked(actor, amount, false)
}

// addProceedingBypassResistLocked 用于内部预推回滚或绝对赋值（不触发 resist '1' 免疫或 -3 飘字）。
func (e *CombatEngine) addProceedingBypassResistLocked(actor *CombatFighter, amount float32) {
	e.addProceedingWithOptionsLocked(actor, amount, true)
}

func (e *CombatEngine) addProceedingWithOptionsLocked(actor *CombatFighter, amount float32, bypassResist bool) {
	if actor == nil || actor.IsDead || amount == 0 {
		return
	}
	if !bypassResist {
		amount = e.enemyCatball15107109AdjustActionBarLocked(actor, amount)
		if amount == 0 {
			return
		}
		amount = e.spLailaAdjustActionBarLocked(amount)
		if amount == 0 {
			return
		}
		if amount > 0 {
			amount *= e.phase2bZeroFourGaugeGainScaleLocked(actor)
			amount *= e.phase3bGaugePushScaleLocked(actor)
			amount *= e.hero150138GaugeGainScaleLocked(actor)
			amount *= e.bossAuditEnemyATBGainScaleLocked(actor)
			if amount == 0 {
				return
			}
		}
		// 行动条减少 100% 免疫（EnemyData.resist 含 '1' 或 15002702 Lv6 100%）：
		// 不修改 Proceeding、不下发 51158241，并推 PseudoBuffEffectImmunity (-3)。
		if amount < 0 {
			if e.fighterImmuneToGaugeReduceLocked(actor) {
				// #21：推条免疫此前静默（只飘 -3），补日志便于核对门禁来源。
				log.Printf("[COMBAT] immune gate kind=gauge-reduce battleId=%d side=%s pos=%d",
					e.BattleID, actor.Side, actor.Position)
				e.queueImmunityFloatLocked(actor)
				return
			}
			if mult := superCatGaugeResistMultiplier(actor); mult < 1.0 {
				amount = float32(float64(amount) * mult)
			}
			amount = e.t114WeakenKnockbackLocked(actor, amount)
			amount = e.phase3bS03AdjustKnockbackLocked(actor, amount)
			if amount == 0 {
				return
			}
			// t33/t38：来源作用域（owner+ApplyTag）的「受到的行动条减少效果降低 N%」。
			// 只作用于负向注入（正向推条不受影响），是派生账本的纯读取：重放不会重算、不会累加，
			// 同一 amount 恒得同一结果。与 t114 的专属减伤按乘法叠加，两者都只削不反向。
			amount = e.skillAllWeakenKnockbackLocked(actor, amount)
			if amount == 0 {
				return
			}
		}
	}
	// t72 束缚（bsInfluence=5109）：免疫一切行动条增减注入，直接丢弃。
	// 自然跑条走 AdvanceTimeline，不受影响。
	if fighterHasChainLock(actor) || e.wave2NpBHasFrozenGauge(actor) {
		return
	}
	before := actor.Proceeding
	actor.Proceeding += amount
	if actor.Proceeding < 0 {
		actor.Proceeding = 0
	}
	if actor.Proceeding == before {
		return
	}
	if amount < 0 && actor.Proceeding < before && e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
		if caster, ok := e.skillFWLive.FighterLocked(e.skillFWLive.currentResult.Request.Actor); ok && actor.Side != caster.Side {
			e.skillFWLive.currentResult.KnockbackLandedCount++
		}
	}
	// t35：行动条真实推拉必须随包下发 beInfluence=1 的 BuffEffectDatabag，
	// 否则客户端只在 6016 的 roleproceedlist 刷新（画面无平滑滑动）。
	// 段内 → postbe(10)；段外 → roundendbe(8)（queueBuffEffectLocked 统一分流）。
	// 顺序：按 addProceeding 的调用顺序追加，客户端按数组顺序播放。
	// #3 显示保护：内部保留 >=1.0 溢出真值用于先后排序，wire 下发截断到 [0, 1.0]。
	wireProceeding := actor.Proceeding
	if wireProceeding > 1.0 {
		wireProceeding = 1.0
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     string(actor.Side),
		Pos:      actor.Position,
		EffectID: proceedingEffectID,
		Param1:   wireProceeding,
	})
	e.logGaugeEventLocked(actor, amount, before, actor.Proceeding, wireProceeding)
}

// stripPreResetSelfGaugeEffectsLocked 移除当前行动者在行动条清零前写给自身的过时 51158241 条目，
// 避免回合内受击反击等在归零前产生的推进值泄漏到客户端 RoundEnd 滑条动画。
func (e *CombatEngine) stripPreResetSelfGaugeEffectsLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	side := string(actor.Side)
	pos := actor.Position
	filter := func(in []buffEffectWire) []buffEffectWire {
		if len(in) == 0 {
			return in
		}
		out := in[:0]
		for _, w := range in {
			if w.EffectID == proceedingEffectID && w.Side == side && w.Pos == pos {
				continue
			}
			out = append(out, w)
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	e.stagePostEffects = filter(e.stagePostEffects)
	e.pendingEffects = filter(e.pendingEffects)
}

// initTeamProceedingLocked 在战斗/波次/接力初始化时为指定阵营每名单位按 SkillFWBattleRNG
// 抽取严格落在 [0, 0.05) 的初始行动条（HelpData：开局敌我随机提升 0~5%）。调用方必须已持 e.mu。
func (e *CombatEngine) initTeamProceedingLocked(side UnitSide) {
	if e == nil {
		return
	}
	team := e.teamForSideLocked(side)
	if len(team) == 0 {
		return
	}
	rt := e.SkillFWLiveLocked()
	wave := e.Wave
	if wave <= 0 {
		wave = 1
	}
	for _, f := range sortedFighters(team) {
		if f == nil {
			continue
		}
		key := SkillFWRollKey{
			BattleID:     int64(e.BattleID),
			Scope:        SkillFWIdemScopeCast,
			InvocationID: uint64(wave),
			Axis:         SkillFWRollAxisInitialProceeding,
			Cause:        "init_proceeding:" + string(f.Side) + "#" + itoa32(f.Position),
			Ordinal:      uint16(f.Position),
		}
		idx, issues := rt.RNG.SkillFWDrawIndex(key, 500, "initial_proceeding")
		if skillFWHasBlockingIssue(issues) || idx < 0 {
			f.Proceeding = 0
			continue
		}
		f.Proceeding = float32(idx) / 10000.0
	}
}

// AddProceedingForTest 供跨包测试直接验证行动条推拉与 5109 束缚门禁。
func (e *CombatEngine) AddProceedingForTest(actor *CombatFighter, amount float32) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.addProceedingLocked(actor, amount)
}

// hero150138GaugeGainScaleLocked 15013802/15013804 自身行动条增加量提升（Lv1..6: +75%/75%/85%/85%/100%/100%）。
func (e *CombatEngine) hero150138GaugeGainScaleLocked(actor *CombatFighter) float32 {
	if e == nil || actor == nil || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) || !actor.HasBuff(50138230) {
		return 1.0
	}
	scales := [6]float32{1.75, 1.75, 1.85, 1.85, 2.00, 2.00}
	for _, slot := range skillFullSortedSkillSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil || (sk.OverviewID != 15013802 && sk.OverviewID != 15013804) {
			continue
		}
		if sk.SkillLevel >= 1 && sk.SkillLevel <= 6 {
			return scales[sk.SkillLevel-1]
		}
	}
	return 1.0
}
