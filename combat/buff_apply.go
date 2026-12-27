package combat

import (
	"log"

	"server/config"
)

// ---- 生命周期 ----

// ApplyShield 给指定单位挂一层护盾（t30 B3）。
//
// stateID 必须是 BuffstateData 里 bsInfluence==5099 的护盾类（配置层 205 行全部
// 是 buff_shield / buff_shield_unchanging，语义唯一）；shield 由调用方按
// 「施法者 EffectiveAtk × 技能倍率」算出，不硬编码。
//
// 幂等：同名 state 重挂时走 applyBuffLocked 的刷新分支，护盾量按新值覆盖
// （客户端同一 state 只画一个图标，服务端也只保留一层）。
type buffSkipPolicy uint8

const (
	// buffSkipDenied 外部公开入口（ApplyBuff / ApplyShield）：绝不授予首 tick 保护。
	buffSkipDenied buffSkipPolicy = iota
	// buffSkipActionStage 常规内部入口（applyBuffLocked）：仅在真实出招舞台（e.inStage 且非生命周期/支援步骤）
	// 施加给 CurrentActor 本人的正面 Buff 才授予首 tick 保护。
	buffSkipActionStage
	// buffSkipActionSelf 主动自增益/行动自增益内部入口（applyActionSelfBuffLocked）：
	// 允许在真实出招或单测直调 active_buffs / 行动后被动时，只要 CurrentActor==目标 且非生命周期/支援步骤
	// 且施加正面 Buff 给自己即授予首 tick 保护。
	buffSkipActionSelf
	// buffSkipExplicitOnly 上游已结合生命周期事件完成判定的入口（SkillFWLiveState / 保命白名单）：
	// 仅当 spec.SkipFirstTick==true 且满足行动中本人正面 Buff 硬门禁时授予。
	buffSkipExplicitOnly
)

func isDebuffBuffState(stateID int32) bool {
	if stateID <= 0 {
		return false
	}
	st, ok := config.GetConfigManager().GetBuffState(stateID)
	if !ok || st == nil {
		return false
	}
	return (st.Type == 2 || st.Type == 4 || isControlBuffState(stateID)) && st.Type != 3
}

func (e *CombatEngine) isInLifecycleSettlementLocked() bool {
	if e == nil || e.skillFWLive == nil || e.skillFWLive.currentResult == nil {
		return false
	}
	return e.skillFWLive.currentResult.Request.Boundary == SkillFWBoundaryRoundAdvance
}

func (e *CombatEngine) isInSupportOpLocked() bool {
	if e == nil || e.skillFWLive == nil || e.skillFWLive.currentResult == nil {
		return false
	}
	res := e.skillFWLive.currentResult
	ops := res.Operations
	// 仅在 SkillFWOpSupport 操作仍在执行中（尚未写入对应 EventRecord、未进入 project 阶段）时为 true；
	// 避免 Slot 10 结束后进入 project(rt, &res)（如 t11303ApplyPierceModule）时误判仍在支援步骤。
	return len(ops) > len(res.Events) && ops[len(ops)-1].Kind == SkillFWOpSupport
}

// shouldSkipFirstTickLocked 唯一真实源门禁：仅「自身行动中（CurrentActor==目标、非生命周期/支援步骤）
// 由内部技能施加给自己的正面 Buff」返回 true；所有 Debuff、生命周期事件及外部入口一律返回 false。
func (e *CombatEngine) shouldSkipFirstTickLocked(f *CombatFighter, spec *BuffSpec, policy buffSkipPolicy) bool {
	if e == nil || f == nil || spec == nil || policy == buffSkipDenied {
		return false
	}
	if spec.IsDebuff || isDebuffBuffState(spec.StateID) {
		return false
	}
	if e.CurrentActor != f {
		return false
	}
	if spec.SourceSide != "" && (spec.SourceSide != f.Side || spec.SourcePos != f.Position) {
		return false
	}
	if e.isInLifecycleSettlementLocked() || e.isInSupportOpLocked() {
		return false
	}
	switch policy {
	case buffSkipActionStage:
		return e.inStage
	case buffSkipActionSelf:
		return spec.SkipFirstTick || e.inStage
	case buffSkipExplicitOnly:
		return spec.SkipFirstTick
	default:
		return false
	}
}

func (e *CombatEngine) ApplyShield(side UnitSide, pos int32, stateID int32, duration int32, shield int32) bool {
	if e == nil || shield <= 0 {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	spec := ShieldBuffSpec(stateID, duration, shield, "shield")
	spec.SkipFirstTick = false
	return e.applyBuffInternal(side, pos, spec, buffSkipDenied)
}

// ApplyBuff 给指定单位施加一个 buff。返回是否成功。
// 外部公开入口强制浅拷贝清零 SkipFirstTick=false，绝不篡改调用方原 spec，也绝不授予首 tick 保护。
func (e *CombatEngine) ApplyBuff(side UnitSide, pos int32, spec *BuffSpec) bool {
	if e == nil || spec == nil || spec.StateID == 0 {
		return false
	}
	cp := *spec
	cp.SkipFirstTick = false
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.applyBuffInternal(side, pos, &cp, buffSkipDenied)
}

// applyBuffLocked 常规内部状态施加入口：仅在出招舞台（e.inStage）内对自身施加正面 Buff 时保留首 tick 保护。
func (e *CombatEngine) applyBuffLocked(side UnitSide, pos int32, spec *BuffSpec) bool {
	return e.applyBuffInternal(side, pos, spec, buffSkipActionStage)
}

// applyActionSelfBuffLocked 主动自增益与行动后自增益专用内部入口（供 active_buffs 与手写行动后被动调用）。
func (e *CombatEngine) applyActionSelfBuffLocked(side UnitSide, pos int32, spec *BuffSpec) bool {
	return e.applyBuffInternal(side, pos, spec, buffSkipActionSelf)
}

func (e *CombatEngine) newBuffApplicationLocked(side UnitSide, pos int32, stateID int32, sourceSide UnitSide, sourcePos int32) BuffApplicationKey {
	seq := e.nextBuffSequenceLocked()
	application := e.buffCastKeyLocked(side, pos, stateID)
	application.SourceSide, application.SourcePos = sourceSide, sourcePos
	application.Seq = seq
	if e.CurrentActor != nil {
		application.CasterSide = e.CurrentActor.Side
		application.CasterPos = e.CurrentActor.Position
	}
	return application
}

// removeFighterBuffsLocked 按谓词统一移除角色身上的状态实例，写出 [BUFF] remove 轨迹，
// 并在移除任一护盾状态后自动调用 syncShieldAfterBuffLossLocked 收敛护盾账本，杜绝幽灵护盾。
// 采用写时复制（copy-on-remove），确保正在遍历旧 f.Buffs 切片的外层循环（如 DOT 致死换形态）不错位。
func (e *CombatEngine) removeFighterBuffsLocked(f *CombatFighter, reason string, shouldRemove func(*CombatBuff) bool) int {
	if f == nil || len(f.Buffs) == 0 || shouldRemove == nil {
		return 0
	}
	removed := 0
	removedShield := false
	var kept []*CombatBuff
	for i, b := range f.Buffs {
		if b != nil && shouldRemove(b) {
			if kept == nil {
				kept = make([]*CombatBuff, i, len(f.Buffs)-1)
				copy(kept, f.Buffs[:i])
			}
			removed++
			if isShieldBuffState(b.StateID) {
				removedShield = true
			}
			if e != nil {
				e.logBuffEventLocked("remove", f, b, reason)
				e.forgetBuffLocked(b)
			}
			continue
		}
		if kept != nil {
			kept = append(kept, b)
		}
	}
	if removed == 0 {
		return 0
	}
	f.Buffs = kept
	t85SyncFrozenStacks(f)
	if removedShield {
		if e != nil {
			e.syncShieldAfterBuffLossLocked(f)
		} else {
			best := int32(0)
			for _, b := range f.Buffs {
				if b != nil && isShieldBuffState(b.StateID) && b.TickValue > best {
					best = b.TickValue
				}
			}
			if sourceBest := f.supportRogueShieldBest(); sourceBest > best {
				best = sourceBest
			}
			f.replaceShieldBacking(best)
		}
	}
	return removed
}

// applyBuffInternal 是全引擎唯一的状态落子与门控收口函数：
// active_buffs / SkillAll / SkillFW 全部经 SkillFWLiveState.ApplyDelta 汇入此入口（buffSkipExplicitOnly），
// 内部段内/被动/保命入口经 applyBuffLocked / applyActionSelfBuffLocked / applyWhitelistedSurvivalBuffLocked 汇入，
// 外部公开入口 ApplyBuff / ApplyShield 经浅拷贝清零 SkipFirstTick=false + buffSkipDenied 汇入。
func (e *CombatEngine) applyBuffInternal(side UnitSide, pos int32, spec *BuffSpec, policy buffSkipPolicy) bool {
	if spec == nil {
		return false
	}
	// 允许内部无图标纯属性增益（如超猫 51300005、黑狐北斗 15007513 首回合加速）以
	// StateID==0 + 非空 Label + 非空 Mods 挂载；wire 层由 isDisplayableBuffState(0)==false
	// 自动过滤不下发客户端。外部公开入口 ApplyBuff 仍保持 spec.StateID==0 fail-closed。
	if spec.StateID == 0 && (spec.Label == "" || len(spec.Mods) == 0) {
		return false
	}
	f := e.fighterLocked(side, pos)
	if f == nil || f.IsDead {
		return false
	}
	application := e.newBuffApplicationLocked(side, pos, spec.StateID, spec.SourceSide, spec.SourcePos)
	skipFirst := e.shouldSkipFirstTickLocked(f, spec, policy)
	buff := &CombatBuff{
		StateID:           spec.StateID,
		Duration:          spec.Duration,
		IsNew:             true,
		Mods:              append([]AttrModifier(nil), spec.Mods...),
		Label:             spec.Label,
		EffectID:          spec.EffectID,
		TickValue:         spec.TickValue,
		SourceAtkSnapshot: spec.SourceAtkSnapshot,
		// t29：次数型状态（如受伤减轻/限次无敌「1 次」）的剩余次数由原文给出，落在这里。
		// 组03 只读该字段以区分「次数」与「回合」（神乐 S2 延长不给次数型加回合）。
		Uses:                spec.Uses,
		SourceSide:          spec.SourceSide,
		SourcePos:           spec.SourcePos,
		SkipFirstTick:       skipFirst,
		IndependentInstance: spec.IndependentInstance,
		Application:         application,
	}
	if spec.SourceSide != "" && spec.SourcePos > 0 {
		if src := e.fighterLocked(spec.SourceSide, spec.SourcePos); src != nil {
			buff.sourceID, buff.sourceShowID = src.ID, src.ShowID
		}
	}
	// t30 B3 / t13 B4：护盾 buff 的唯一生产者。
	// 护盾类 state（bsInfluence==5099，配表 205 行全 buff_shield 族）走伪效果
	// buffeffectid=-1，客户端 CombatActorBase.lua:1362-1371 直接把 parameter1
	// 赋给 self.shield —— 服务端必须同步改 CombatFighter.Shield，否则下一次
	// 6016 的 currentroundactor.shield 会把它覆盖回 0（客户端血条盾量消失）。
	//
	// 盾量的落地时机在「同名刷新/新增 append 之后」（见本函数尾部 noteShieldGainLocked）：
	// 提前在这里赋值会被后面的刷新分支再覆盖一次，且拿不到「取 max」的机会。
	// t10：免疫/不可强化施加门（BuffstateData.bsInfluence 语义类别）。
	// 客户端真源：immunity/immunity_unchanging 图标文案「不会被新产生的减益状态及
	// 效果影响」「无法添加新的增益状态」（BuffstateData 5003×54 行 / 5105×71 行）。
	// 拦截时走伪效果 PseudoBuffEffectImmunity(-3)：客户端 CombatActorBase.lua:1374-1375
	// 飘字 combatUI_immunity，不查 BuffeffectData。目标无对应门 buff 或新状态
	// 缺 BuffstateData 行时放行（fail-open 只针对查表缺行，与 t94 的 wire 纯度守卫无关）。
	if newDef, ok := config.GetConfigManager().GetBuffState(spec.StateID); ok && newDef != nil {
		if e.blocksBuffByImmunityLocked(f, newDef, spec.StateID) {
			e.queueImmunityFloatLocked(f)
			log.Printf("[COMBAT] %s buff gate side=%s pos=%d state=%d 被先天/具名免疫拦截",
				combatLogCtx(e), f.Side, f.Position, spec.StateID)
			e.logBuffEventLocked("block", f, buff, "reason=innate_immunity")
			return false
		}
		if _, gated := e.buffStateInfluenceLocked(f, func(inf int32) bool {
			if IsImmunityInfluence(inf) {
				return (newDef.Type == 2 || newDef.Type == 4 || isControlBuffState(spec.StateID)) && newDef.Type != 3 // 减益/控制状态被免疫阻隔，标记状态(3)不阻隔
			}
			if IsBanIncreaseInfluence(inf) {
				return newDef.Type == 1 || isShieldBuffState(spec.StateID) // 增益与护盾(Type=4, bsInfluence=5099)均受不可强化拦截
			}
			return false
		}); gated {
			e.queueBuffEffectLocked(buffEffectWire{
				Side: string(f.Side), Pos: f.Position, EffectID: PseudoBuffEffectImmunity,
			})
			log.Printf("[COMBAT] %s buff gate side=%s pos=%d state=%d 被免疫/不可强化拦截",
				combatLogCtx(e), f.Side, f.Position, spec.StateID)
			e.logBuffEventLocked("block", f, buff, "reason=immunity_or_ban_increase")
			return false
		}
	}
	// t250：设备型支援的「免疫立场」（SupportassistagData 15500301 描述「保护友军
	// 不会受到伤害和减益」）：立场回合内我方不接受任何新增减益。
	if newDef, ok := config.GetConfigManager().GetBuffState(spec.StateID); ok && newDef != nil && (newDef.Type == 2 || newDef.Type == 4 || isControlBuffState(spec.StateID)) && newDef.Type != 3 {
		if e.supportImmunityLocked(f) {
			e.queueBuffEffectLocked(buffEffectWire{
				Side: string(f.Side), Pos: f.Position, EffectID: PseudoBuffEffectImmunity,
			})
			log.Printf("[COMBAT] %s 设备支援免疫立场拦截减益 side=%s pos=%d state=%d",
				combatLogCtx(e), f.Side, f.Position, spec.StateID)
			e.logBuffEventLocked("block", f, buff, "reason=support_immunity")
			return false
		}
	}
	// 腐蚀、烧伤、电击 DOT 的每次成功施加都是独立实例，Duration 与
	// SourceAtkSnapshot 均由本次 application 独占保存，逐条参与 DOT tick。
	// 其它状态保持既有同名刷新语义：不叠加，刷新剩余回合并重新标记为 new
	//（客户端会重播施加特效）。
	// t7 T5-F1：同名合并取较长者——同一段内被动载荷（持续=lvNCD）先施加后，
	// 主动 Desc2 的同状态默认时长（无持续描述=1）不得覆盖缩短；通用规则不按 stateID 硬编码。
	// 永久语义（Duration<=0）分支保持原覆盖行为不变，只收敛双正数场景。
	// 生命周期域隔离：Duration>0（回合制）与 Duration<=0（永久/事件型）绝不互相合并覆写，
	// IndependentInstance 独立实例绝不与已有同 StateID 实例合并或被外部刷新覆盖。
	if t85IsFrozenState(spec.StateID) && !t85HasFrozenBuff(f) {
		f.FrozenStacks = 0
	}
	refreshSameState := !isDOTBuffState(spec.StateID) && !spec.IndependentInstance
	for _, old := range f.Buffs {
		if refreshSameState && old.refreshTarget(buff) {
			old.refreshPayload(buff)
			old.Application = application
			shieldBefore := f.Shield
			p1 := e.noteShieldGainLocked(f, spec, old)
			// t14：支援光环（support-aura）属于常驻属性场，已存在时幂等静默维持，不重复排入飘字特效避免视觉重复施加
			if spec.Label != "support-aura" {
				e.queueBuffEffectLocked(buffEffectWire{
					Side: string(f.Side), Pos: f.Position, EffectID: spec.EffectID,
					Param1: p1, Param2: spec.Param2, Param3: spec.Param3,
				})
				e.logBuffEventLocked("refresh", f, old, "")
				if f.Shield != shieldBefore || (isShieldBuffState(spec.StateID) && old.TickValue > 0) {
					e.logShieldEventLocked("grant", f, shieldBefore, f.Shield, spec.StateID, old.Label)
				}
			}
			e.t85AfterBuffAppliedLocked(f, spec)
			return true
		}
	}
	shieldBefore := f.Shield
	f.attachBuffInstance(buff)
	e.queueBuffEffectLocked(buffEffectWire{
		Side: string(f.Side), Pos: f.Position, EffectID: spec.EffectID,
		Param1: e.noteShieldGainLocked(f, spec, buff), Param2: spec.Param2, Param3: spec.Param3,
	})
	e.logBuffEventLocked("apply", f, buff, "")
	if f.Shield != shieldBefore || (isShieldBuffState(spec.StateID) && buff.TickValue > 0) {
		e.logShieldEventLocked("grant", f, shieldBefore, f.Shield, spec.StateID, buff.Label)
	}
	e.t85AfterBuffAppliedLocked(f, spec)
	return true
}

// Restore already-applied statuses without refresh, resistance rolls, on-gain
// events or a new shield grant. Split the remaining direct and backed amounts
// before aging the imported clocks so expiration cannot eat a direct shield.
func (e *CombatEngine) prepareEncounterBuffsLocked(f *CombatFighter, total, backed int32) {
	e.removeFighterBuffsLocked(f, "encounter_restore", func(b *CombatBuff) bool { return b.StateID != RejectionBuffStateID })
	total = max(0, total)
	backed = min(total, max(0, backed))
	f.Shield = total - backed
	f.ShieldBuffBacked = 0
	f.replaceShieldBacking(backed)
}

func (e *CombatEngine) admitEncounterBuffLocked(f *CombatFighter, b *CombatBuff) {
	b.Application = BuffApplicationKey{SessionID: e.SessionID, Seq: e.nextBuffSequenceLocked(), TargetSide: f.Side, TargetPos: f.Position, BuffID: b.StateID, SourceSide: b.SourceSide, SourcePos: b.SourcePos}
	f.Buffs = append(f.Buffs, b)
}

// Live statuses compete for the largest backing. Direct grants survive replacement.
func (f *CombatFighter) replaceShieldBacking(backed int32) {
	direct := max(0, f.Shield-f.ShieldBuffBacked)
	f.Shield = boundedHP(int64(direct) + int64(max(0, backed)))
	f.ShieldBuffBacked = f.Shield - direct
}

// noteShieldGainLocked 把一次护盾施加落到 CombatFighter.Shield，并返回应下发的
// parameter1（客户端 CombatActorBase.lua:1375 用它直接覆盖盾量条）。
//
// 语义（t13/B4）：
//   - 只有护盾族（bsInfluence==5099）走这里，其它 buff 原样返回 spec.Param1；
//   - 盾量 = max(当前剩余盾量, 本次授予量) —— 刷新不叠乘、不被弱盾顶掉；
//   - 记在 CombatBuff.TickValue 上，供到期/清除时重算（buff_tick.go）。
//
// 推断说明：同一单位同时存在两种不同护盾状态时，客户端只有一个 self.shield 标量，
// 原版是「相加」还是「取最大」无从取证，这里取 max（宁可少给，不可凭空翻倍）。
func (e *CombatEngine) noteShieldGainLocked(f *CombatFighter, spec *BuffSpec, buff *CombatBuff) float32 {
	if f == nil || spec == nil || buff == nil || !isShieldBuffState(spec.StateID) {
		if spec == nil {
			return 0
		}
		return spec.Param1
	}
	amount := buff.TickValue
	// 统一保留非 buff 背书护盾（nonBuff，如超猫球直接盾/支援变体盾），
	// 避免后续施加任意护盾 buff 时覆盖或污染 ShieldBuffBacked。
	f.replaceShieldBacking(max(f.ShieldBuffBacked, amount))
	// buff 上记录「授予时可见的盾量上限」，受击吸收时由 clipShieldBuffsLocked
	// 压到真实剩余值；到期重算（buff_tick.go）以它和 ShieldBuffBacked 为准。
	buff.TickValue = min(amount, f.ShieldBuffBacked)
	return float32(f.Shield)
}

// queueBuffEffectLocked 把一条 buff 特效排进正确的承载包：
// 段执行窗口内 → CombatStageDataBag.postbe(10)；窗口外（回合末 tick 等）→ pendingEffects
// → CombatRoundDataBag.roundendbe(8)。两处都不发同一个特效，避免客户端同帧双播。
//
// 【t94 纯度守卫（fail-closed）】只有 IsValidBuffEffectID 认可的 id 才允许上线：
// 非法 id（典型是 7xxxxxx CombateffectData）会被**丢弃**而不是原样下发 —— 客户端
// CombatActorBase.lua:1382 对查不到的 id 是静默 return，下发错值等于「表现丢了还查不出」，
// 宁可不下发（客户端没有表现但状态同步照常，玩家看到 buff 图标仍在）。
func (e *CombatEngine) queueBuffEffectLocked(w buffEffectWire) {
	if w.EffectID == 0 {
		return
	}
	if !IsValidBuffEffectID(w.EffectID) {
		return
	}
	if e.inStage && !e.isProloguePresentationSuppressedLocked() {
		e.stagePostEffects = append(e.stagePostEffects, w)
		return
	}
	e.pendingEffects = append(e.pendingEffects, w)
}

// QueueExtraRoundDisplay 排一条「追加回合」飘字（11026 族），走 CombatStageDataBag.prebe(8)。
// t42 裁定：追加回合的机制由批次B 行动序列自理；本方法只负责演出复刻，
// 由行动序列在真正追加行动前调用。
func (e *CombatEngine) QueueExtraRoundDisplay(side UnitSide, pos int32) {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stagePreEffects = append(e.stagePreEffects, buffEffectWire{
		Side: string(side), Pos: pos, EffectID: ExtraRoundEffectID(),
	})
}

// fighterLocked 取单位（调用方持锁）。
func (e *CombatEngine) fighterLocked(side UnitSide, pos int32) *CombatFighter {
	if e == nil {
		return nil
	}
	if side == e.playerSide {
		if f := e.Players[pos]; f != nil && (f.Side == side || e.playerSide != SideEnemy) {
			return f
		}
		if e.playerSide == SideEnemy {
			return e.Enemies[pos]
		}
		return nil
	}
	if side == SideEnemy {
		return e.Enemies[pos]
	}
	return nil
}

// These operations only manage ownership. Callers keep their own immunity,
// shield, event and reaction order. A transfer detaches without retiring.
func (f *CombatFighter) attachBuffInstance(b *CombatBuff) {
	f.Buffs = append(f.Buffs, b)
}

func (f *CombatFighter) detachBuffAt(i int) *CombatBuff {
	b := f.Buffs[i]
	// A caller may be traversing a pre-transfer snapshot of the holder.
	f.Buffs = append(f.Buffs[:i:i], f.Buffs[i+1:]...)
	t85SyncFrozenStacks(f)
	return b
}

// Do not create a runtime just to release a legacy status.
func (e *CombatEngine) existingBuffStateLocked() *SkillFWLiveState {
	if e == nil || e.skillFWLive == nil {
		return nil
	}
	return e.skillFWLive.State
}

func (e *CombatEngine) forgetBuffLocked(b *CombatBuff) {
	if s := e.existingBuffStateLocked(); s != nil {
		delete(s.StatusMeta, b)
	}
}

func (e *CombatEngine) discardBuffsLocked(f *CombatFighter, discard func(*CombatBuff) bool) {
	e.existingBuffStateLocked().discardBuffsIntoLocked(f, f.Buffs[:0], discard)
}

// Stable compaction. Use a fresh destination if an outer loop needs the
// original slice. Legacy callers without a live ledger pass a nil receiver.
// The predicate decides whether to keep nil slots and which instances expire.
func (s *SkillFWLiveState) discardBuffsIntoLocked(f *CombatFighter, kept []*CombatBuff, discard func(*CombatBuff) bool) {
	for _, b := range f.Buffs {
		if !discard(b) {
			kept = append(kept, b)
		} else if s != nil && b != nil {
			delete(s.StatusMeta, b)
		}
	}
	f.Buffs = kept
	t85SyncFrozenStacks(f)
}
