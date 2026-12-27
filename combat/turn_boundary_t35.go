package combat

// t35：生命周期剩余有证子句 —— 个体回合开始/结束原语。
//
// 时点定义（合同要求：不得用「整巡」或 NextRound 探针冒充个体回合）：
//   · 个体回合「开始」= selectActor 把该单位设为 CurrentActor 的那一刻（已有分发点
//     applyRoundStartStatusSkillsLocked / refreshCritConversionsLocked 同一处）。
//   · 个体回合「结束」= 该单位行动结算完成、时间线把控制权交给**另一个**单位的瞬间。
//     因此结束钩子只在「换人」时触发一次；同一单位的追加回合（extraTurnQueue）不触发结束。
//
// 本文件只实现原文与状态判据均已取齐的子句，其余（G4「破魔」、裂隙箭雨三通道）另行接线。

// t35StunStateID 眩晕：Itemshow 50999602 → BuffstateData 50000201
// （与 batch7_state_prob_dur_t214_test.go 的 t214StateStun 同值，配表实测）。
const t35StunStateID int32 = 50000201

// t35ProceedingStep 原文「推进…行动条10%」对应的时间线增量。
const t35ProceedingStep float32 = 0.10

// t35OverviewSelfTurnEndAllyPush 15002084：
// 「自身回合结束时，若有任意敌方目标存在眩晕状态，则为自身以外全体己方单位推进行动条10%」
// （ax_base, maxLevel 由配表给出；本条原文无等级分支，各级同值）。
const t35OverviewSelfTurnEndAllyPush int32 = 15002084

// onActorTurnEndLocked 个体回合结束分发（调用方持 e.mu）。
// 目前只有一条已证子句；新子句按 OverviewID 分派，不在此猜关键词。
func (e *CombatEngine) onActorTurnEndLocked(actor *CombatFighter) {
	e.onActorTurnEndWithExtraLocked(actor, false)
}

func (e *CombatEngine) onActorTurnEndWithExtraLocked(actor *CombatFighter, enteringExtra bool) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	actor.T311OpeningReviveCastOvID = 0
	e.enterTextDescScopeLocked()
	defer e.exitTextDescScopeLocked()
	HeroBatch01LydiaClearFighter(actor)
	// t239：15980442/443「直到自身行动后解除」——自身回合结束时清除其受击叠层。
	e.t239ClearHitGrantsLocked(actor)
	// t320：15904704「敌方每 4 次回合结束时赋予自身 2 状态 / 敌方回合结束时推进自身 10%」。
	// 与 t239 同为一个真实「个体回合结束」入口；只在这里派发，回合开始不重复挂。
	e.t320OnActorTurnEndLocked(actor)
	for _, slot := range skillFWLiveFighterSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil {
			continue
		}
		switch sk.OverviewID {
		case t35OverviewSelfTurnEndAllyPush:
			e.t35SelfTurnEndAllyPushLocked(actor)
		case heroBatch01PavnishBurnPassiveID:
			e.heroBatch01PavnishBurnTurnEndLocked(actor)
		}
	}
	// t35 第二批：F7 表驱动子句（boundary_f7f8_t35.go）。与上面手写条目并存，
	// 同一 ID 不会同时出现在两处（表内不含 15002084）。
	e.t35BoundaryDispatchLocked(actor, false)
	e.heroBatch06QingjinTurnEndLocked(actor)
	// t225：回合结束子句分发（通用回合计数/节流/授予；unknown 子句内部跳过）。
	e.t225RoundDispatchLocked(actor, false)
	e.krakenStunAfterOwnTurnLocked(actor)
	// t239（敌人被动净化族 15100213/15100729…）：原文「任意角色回合结束时，若自身存在
	// 减益数目 ≥ N，解除自身 2 个减益状态」。t305 合并检查发现该消费者此前**只有实现没有调用点**
	// （enemy_passive_dispel_t239.go:126 无任何 callsite）⇒ 生产环境整族不生效；
	// 这里接在既有回合末总线上（同一把 e.mu、同一事件，不新建第二套回合末事件）。
	e.t239OnActorTurnEndLocked(actor)
	e.phase3bS02OnActorTurnEndLocked(actor)
	// t311：L-BATTLE 剩余周期子句（护盾/回避/计数/复归禁止/能量快照），同一把 e.mu。
	e.t311TurnEndLocked(actor)
	e.phase3bS04OnTurnEndLocked(actor)
	e.superCatOnTurnEndLocked(actor)
	// t21 组06 + B9：修罗 15004603/04/07/08 原文「任意角色回合结束时若自身能量值为 0，则结束
	// 「修罗模式」」——「任意角色」⇒ 每个个体回合结束都扫描双方持有者；放在 t35 的
	// 「自身回合结束消耗 15 能量」之后求值，保证先扣能、再判 0（同一次回合结束内生效）。
	// 当即将进入追加回合（enteringExtra=true）时暂缓 sweep，与 6018 heroBatch06ShuraModeExitStagesForPushLocked
	// 对齐，待追加回合结束后由 6018 正式下发 15004609 解除变身段；普通回合末触发的 sweep 会写入 6016.Patchlist。
	if !enteringExtra {
		e.heroBatch06ShuraModeExitSweepLocked()
	}
	// b02-lane03 组03：15002514 内嵌「…及自身每 N 次回合结束时赋予自身〈状态命中上升〉」——
	// 只数持有者自己的回合结束（原文「自身每 N 次」），与「任意目标回合开始」是两个独立时点。
	e.l03MilvisPassiveOnTurnEndLocked(actor)
	// B03-G04（t25）：1500691x「每 N 次除自身外友方目标回合结束时 → 援助攻击概率提升至 100%」。
	// 接在同一条真实「个体回合结束」总线上（不新建事件；追击/援护/反击的演出帧不经过这里）。
	e.b03L04AllyTurnEndCountLocked(actor)
	// B03-G01（lane01/t2）：梅瑞 S2 自身回合结束重挂泡影；任意敌方目标回合结束判隐匿。
	e.b03MeiGrantBubbleLocked(actor)
	e.b03MeiOnEnemyTurnEndLocked(actor)
	e.wbEnrageOnFieldTurnEndLocked(actor)
	e.bossAuditOnActorTurnEndLocked(actor)
	e.heroAuditOnActorTurnEndLocked(actor)
}

// t35SelfTurnEndAllyPushLocked 15002084 的实施：条件「任意敌方存在眩晕」，
// 效果「自身以外全体己方推进行动条 10%」。目标排除自身、跳过死者；
// 推条走 addProceedingLocked，因此 5109 束缚免疫与 1.0 夹取语义与既有实现一致。
func (e *CombatEngine) t35SelfTurnEndAllyPushLocked(actor *CombatFighter) {
	if !e.t35AnyStunnedEnemyLocked(actor) {
		return
	}
	allies := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		ally := allies[pos]
		if ally == nil || ally == actor || ally.IsDead {
			continue
		}
		e.addProceedingLocked(ally, t35ProceedingStep)
	}
}

// t35AnyStunnedEnemyLocked 判定 actor 的对侧是否有存活单位带眩晕状态。
func (e *CombatEngine) t35AnyStunnedEnemyLocked(actor *CombatFighter) bool {
	if actor == nil {
		return false
	}
	// 阵营判定与 teamForSideLocked 同一口径：只有 SideEnemy 走敌方表，
	// 其余（玩家侧是 平台_uid 动态串，没有常量）都走玩家表。
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	for _, pos := range combatPositions() {
		f := foes[pos]
		if f == nil || f.IsDead {
			continue
		}
		for _, b := range f.Buffs {
			if b != nil && b.Duration > 0 && b.StateID == t35StunStateID {
				return true
			}
		}
	}
	return false
}

// driveTurnEndT35 供测试与外部驱动使用：自行加锁后调用结束分发，
// 避免测试为加锁而复制引擎内部状态机。生产路径由 selectActor 在持锁状态调用
// onActorTurnEndLocked（同一实现，不重复）。
func (e *CombatEngine) driveTurnEndT35(actor *CombatFighter) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.onActorTurnEndLocked(actor)
}

// t35PomoStateID 破魔：BuffstateData 50081310（唯一，buffItemShow=50081310、bsIcon=buff_pomo）。
// 判据 = 单位身上有该 state；bsAddEffect 7081400 只是 Prefab 视觉特效，不参与数值。
const t35PomoStateID int32 = 50081310

// t35PomoPushRate 目前只剩 15008107 的条件推条（10%）。
//
// 15008104（觉醒 S3）已移交 event_round_t225.go 的 t225Start08111 **无环境开关唯一执行**
// （与专武形态 15008111..15008114 同构），本表禁止再收录 15008104：
// 否则 AGF_T35_POMO_PUSH=1 时 t225 与本函数会各推一次，单次敌方回合开始变成 20%。
//
// 15008107 仍保留在开关路径：config lv1 与 I18n(:26318) 虽都写 10%，但其回合数/状态种类
// 与 15008103/15008104 同族冲突尚未裁决，维持“争议 ID 默认关”的既有纪律。
// 15008103 的该句只在 config 侧、I18n 两行都没有（争议 profile）⇒ 不激活。
func t35PomoPushRate(ovID int32) (float32, bool) {
	switch ovID {
	case 15008107:
		return 0.10, true
	}
	return 0, false
}

// onActorTurnStartLocked 个体回合开始分发（调用方持 e.mu）。
// 现有子句属 F8「敌方回合开始时」：当进入回合的是敌方单位，玩家侧持有破魔的对应技能持有者推进自身行动条。
//
// 阵营对称（合同要求）：原文是「自身存在破魔时，**敌方回合开始时**推进自身行动条」，
// 相对于**持有者自己**的敌方回合，因此判据是「进入回合的单位属于持有者的对侧」，
// 不是「进入回合的是哪一方」。敌方持有 15008104/15008107 时对玩家回合同样生效。
func (e *CombatEngine) onActorTurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	e.enterTextDescScopeLocked()
	defer e.exitTextDescScopeLocked()
	// t35 第二批：F8 表驱动子句。15008104 已由 t225 唯一执行；本函数末尾只保留
	// 15008107 这个尚未裁决的争议 ID，仍受 AGF_T35_POMO_PUSH 开关控制。
	// t226：15000418/420「回归战场后在自身下回合开始时」的授予（一次性标记，消费即清）。
	// t305：原文「**下回合**开始时」⇒ 只有进入新的 e.Round（严格大于置位轮次）才结算；
	// 同轮保留标记，交给 t240 的下回合强化一起判定，避免同轮提前消费。
	if actor.T226ReturnRound < e.Round {
		e.t226ReturnGrantLocked(actor)
	}
	// t240：15000418/420「回归战场后在自身下回合开始时」的强化授予（一次性标记，仅新回合结算）。
	e.t240ReturnBoostLocked(actor)
	// HOOK_B02（组02 t14）：修罗回合开始能量（行动者 +10，修罗存活时）。
	e.b02ShuraTurnStartLocked(actor)
	// b06 修罗 S3（15004603/04/07/08）真机 I18n：「修罗模式」下自身回合开始能量 >=80 耗 30 CP、全技能 CD-1 并随机赋予攻击力上升/贯穿模块 1 回合。
	e.heroBatch06ShuraModeTurnStartLocked(actor)
	// t409：15000408/409/410 同槽 RANK 形态「回归战场后在自身下回合开始时」的强化授予
	// （一次性标记，进入另一个自身回合开始实例才结算，不按全局 e.Round 猜；418/420 通道不动）。
	e.t409ReturnBoostLocked(actor)
	e.t35BoundaryDispatchLocked(actor, true)
	// t61：F8 剩余有证子句（25 组 30 ID，见 combat/turn_start_f8_impl.go）。
	// 同一时点入口、同一把 e.mu，不自建回合序号/事件计数（序号归 numeric 主线统一整合）。
	e.f8sTurnStartDispatchLocked(actor)
	// t225：回合开始子句分发（通用回合计数/节流/授予；unknown 子句内部跳过）。
	e.t225RoundDispatchLocked(actor, true)
	// t311：L-BATTLE 剩余回合开始子句（首回合无敌/抵抗、自启动清除）。
	// 必须在 pomo 早退之前：首回合门与清除不走 pomo 开关。
	e.t311TurnStartLocked(actor)
	e.phase3bS04OnTurnStartLocked(actor)
	e.bossAuditOnActorTurnStartLocked(actor)
	e.heroAuditOnActorTurnStartLocked(actor)
	e.t249Clear15902005ImmortalWhenAloneLocked()
	e.superCatOnTurnStartLocked(actor)
	e.oathRefreshTurnStartStatesLocked()
	// N15-A：15005884「己方开始行动时，清除自身 1 个减益状态」——相对阵营时钟，
	// 由行动者同侧的每个持有者各自解除自身 1 个减益（passive_ally_cleanse.go）。
	e.n15AllyCleanseOnActorTurnStartLocked(actor)
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			if holder := team[pos]; holder != nil && !holder.IsDead {
				e.T351ConsumeEnergyLocked(holder)
			}
		}
	}
	// t262（对 t252 F1）：被动「自身回合开始时，恢复自身全部生命值」的真实生产触发。
	// 必须在下方 t35PomoPushEnabled 早退之前，否则默认关的争议 ID 门会把治疗一起吞掉。
	e.t262ApplyPassiveTurnStartHealLocked(actor)
	// t182 G7：15007684「自身行动开始前，若对方全体目标中有目标处于〈免疫〉状态，
	// 则清除敌方全体 1 个增益状态」——同一时点、同一把 e.mu，条件不成立则完全无动作。
	e.t182StartDispelIfEnemyImmuneLocked(actor)
	// b02-lane03 组03：15002514 内嵌「被动能力：首次任意目标回合开始时…赋予自身〈状态命中上升〉」。
	// 全仓此前零消费者；它是 15002503「自身处于状态命中上升状态时清除全体敌方 1 个增益」的
	// 唯一条件供给源，缺它则该清除分支在生产里永不成立。
	e.l03MilvisPassiveOnTurnStartLocked(actor)
	// 默认关（与 AGF_FORM_SPLIT_2701 / AGF_SPEED_BONUS / AGF_T31_DE_HEAL 同类）：
	// 仅 15008107 这类权威版本未定的争议 ID 留在本路径，只有显式打开开关才生效。
	// 15008104 不在 t35PomoPushRate 内，故开关打开也不会与 t225 双推。
	if !t35PomoPushEnabled() {
		return
	}
	// 与 teamForSideLocked 同口径：只有 SideEnemy 走敌方表，其余走玩家表。
	holders := e.Enemies
	if actor.Side == SideEnemy {
		holders = e.Players
	}
	for _, pos := range combatPositions() {
		f := holders[pos]
		if f == nil || f.IsDead || !t35HasState(f, t35PomoStateID) {
			continue
		}
		for _, slot := range skillFWLiveFighterSlots(f) {
			sk := f.Skills[slot]
			if sk == nil {
				continue
			}
			if amount, ok := t35PomoPushRate(sk.OverviewID); ok {
				e.addProceedingLocked(f, amount)
			}
		}
	}
}

// t35PomoPushEnabled 15008107 条件推条子句的运行开关，默认关。
// 15008104 已有 I18n/JSON 双证 10%，改由 t225 默认执行，不受本开关影响；
// 本开关只服务 15008107（回合数/状态种类等与同族仍存在未裁决冲突）。
func t35PomoPushEnabled() bool {
	return envSwitchT35PomoPush.enabled()
}

// t35HasState 判定单位身上是否存在指定状态（Duration>0，与 IsFighterStunned 同口径）。
func t35HasState(f *CombatFighter, stateID int32) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.Duration > 0 && b.StateID == stateID {
			return true
		}
	}
	return false
}
