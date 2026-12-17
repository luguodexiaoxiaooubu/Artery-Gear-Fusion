package combat

// B03 共享"同次实例补齐"原语：一次施放原文写明「N 个〈X〉状态，持续 D 回合」时，
// 本次施放必须真的产生 N 份**完整 D 回合**的新施加效果。
//
// ---- DOT 与普通状态的不同语义 ----
//
// 腐蚀、烧伤、电击每成功 application 一次就新增一条实例。即使目标已有旧条，
// 「本次 2 个」仍必须新增 2 份，不能刷新旧条来凑数。
//
// 普通非 DOT 状态继续保留既有「同次 N 份、优先复用同状态旧条」机制，避免改变
// 其它状态的跨次刷新语义。
//
// 本次 application 由刚落子后递增的 buffApplySeq 唯一标识。这里不按
// SessionID+Round+Action 猜组，因为同一 action window 内可能发生多次成功触发。
// 不额外掷命中/抵抗骰，克隆只复制本次已经成功的样本。Uses>0 的次数型状态保持原路径。

import "log"

// sameCastInstanceHardCap 单次施加允许的真实实例数硬上限（只防配表/解析异常；
// 本批原文实测最大 4：15005602/15005604 的「2 至 4 个」）。
const sameCastInstanceHardCap = 8

// SameCastInstanceRequest 一次"同次补齐"请求。
//
// StateID 与 Want 由调用方从原文解析（动态 N）；Samples 可留空，留空时按当前行动身份
// 在目标身上自动挑本次样本。
type SameCastInstanceRequest struct {
	StateID int32
	Want    int
	// Dur 是本次原文声明的持续回合 D（0 = 沿用样本条目的 Duration）。
	//
	// 为什么要单独传：样本条目的 Duration 可能被 t7-F1「同名合并取较长者」抬成**旧条更长**
	// 的那个值（旧条 5 回合 + 本次 2 回合 ⇒ 样本 5），此时克隆份必须用本次的 2，不能跟着变 5。
	Dur     int32
	Samples []*CombatBuff
	Reason  string
}

// sameCastApplication 判断两条实例是否属于**同一次施放**的应用组。
// DOT 不再用此宽泛分组判断 application；它只保留给普通状态的既有 N-instance 机制。
// 故意不含 Seq：Seq 是"同次第几份"的区分位，正是本原语要补齐的维度。
func sameCastApplication(a, b BuffApplicationKey) bool {
	return a.SessionID == b.SessionID &&
		a.Round == b.Round &&
		a.Action == b.Action &&
		a.TargetSide == b.TargetSide &&
		a.TargetPos == b.TargetPos &&
		a.BuffID == b.BuffID
}

// pickSameCastSampleLocked 取普通状态"本次施放"的那条真实样本。
// 先用调用方给的候选，再退回按当前行动身份在目标身上扫。
func (e *CombatEngine) pickSameCastSampleLocked(f *CombatFighter, req SameCastInstanceRequest) *CombatBuff {
	var best *CombatBuff
	consider := func(b *CombatBuff) {
		if b == nil || b.StateID != req.StateID || b.Uses > 0 {
			return
		}
		if best == nil || b.Application.Seq > best.Application.Seq {
			best = b
		}
	}
	for _, b := range req.Samples {
		consider(b)
	}
	if best != nil {
		return best
	}
	cur := BuffApplicationKey{
		SessionID:  e.SessionID,
		Round:      e.Round,
		Action:     e.currentActionIdentityLocked(),
		TargetSide: f.Side,
		TargetPos:  f.Position,
		BuffID:     req.StateID,
	}
	for _, b := range f.Buffs {
		if b == nil || b.StateID != req.StateID || b.Uses > 0 {
			continue
		}
		if sameCastApplication(b.Application, cur) {
			consider(b)
		}
	}
	return best
}

// pickDOTApplicationSampleLocked 只取刚成功的那一次 DOT application。
// 调用方给 Samples 时以样本的 Seq 精确回查；否则直接锁定 e.buffApplySeq，
// 不把同一 action/window 内的其它成功触发计入本次份数。
func (e *CombatEngine) pickDOTApplicationSampleLocked(f *CombatFighter, req SameCastInstanceRequest) *CombatBuff {
	seq := e.buffApplySeq
	for _, b := range req.Samples {
		if b != nil && b.StateID == req.StateID && b.Uses == 0 {
			seq = b.Application.Seq
			break
		}
	}
	if seq == 0 {
		return nil
	}
	for _, b := range req.Samples {
		if b != nil && b.StateID == req.StateID && b.Uses == 0 && b.Application.Seq == seq {
			return b
		}
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == req.StateID && b.Uses == 0 && b.Application.Seq == seq {
			return b
		}
	}
	return nil
}

// refreshSameCastInstance 把一条旧实例改写成"本次施放的一份"：时长/快照/应用组按本次样本。
//
// 时长口径：本次贡献的是原文声明值 dur（不是样本条目的 Duration —— 样本自己可能刚被
// t7-F1 的"取较长者"抬成旧条那个更长的值，用它回填会把补齐份一起抬长，t26 实测过）。
// 旧条剩余更长时仍按 t7-F1 保留（不缩短），短则抬到 dur。
func refreshSameCastInstance(old, fresh *CombatBuff, dur int32, seq uint64) {
	if dur <= 0 {
		dur = fresh.Duration
	}
	if old.Duration > 0 && dur > 0 {
		if dur > old.Duration {
			old.Duration = dur
		}
	} else {
		old.Duration = dur
	}
	old.IsNew = true
	old.Mods = append([]AttrModifier(nil), fresh.Mods...)
	old.EffectID = fresh.EffectID
	old.TickValue = fresh.TickValue
	old.SourceAtkSnapshot = fresh.SourceAtkSnapshot
	old.SourceSide = fresh.SourceSide
	old.SourcePos = fresh.SourcePos
	// 旧条目的首个 tick 早就发生过，刷新不得再吃 t189 的首 tick 保护。
	old.SkipFirstTick = false
	old.Application = fresh.Application
	old.Application.Seq = seq
}

// cloneSameCastInstance 复制本次样本成一份新实例（独立 Seq、独立快照副本）。
// dur 是本次原文声明的时长（<=0 时退回样本时长）。
func cloneSameCastInstance(fresh *CombatBuff, dur int32, seq uint64) *CombatBuff {
	if dur <= 0 {
		dur = fresh.Duration
	}
	return &CombatBuff{
		StateID:           fresh.StateID,
		Duration:          dur,
		IsNew:             true,
		Mods:              append([]AttrModifier(nil), fresh.Mods...),
		Label:             fresh.Label,
		EffectID:          fresh.EffectID,
		TickValue:         fresh.TickValue,
		SourceAtkSnapshot: fresh.SourceAtkSnapshot,
		SourceSide:        fresh.SourceSide,
		SourcePos:         fresh.SourcePos,
		Application: BuffApplicationKey{
			SessionID:  fresh.Application.SessionID,
			Round:      fresh.Application.Round,
			Action:     fresh.Application.Action,
			CasterSide: fresh.Application.CasterSide,
			CasterPos:  fresh.Application.CasterPos,
			TargetSide: fresh.Application.TargetSide,
			TargetPos:  fresh.Application.TargetPos,
			BuffID:     fresh.Application.BuffID,
			SourceSide: fresh.Application.SourceSide,
			SourcePos:  fresh.Application.SourcePos,
			Seq:        seq,
		},
	}
}

// ensureSameCastStateInstancesLocked 本批**唯一**的同次实例补齐原语。
//
// 返回（本次刷新了几条旧实例, 本次克隆了几条新实例）。两者之和 = 本次补齐份数。
// 调用点：lane05 = b03T14TopUpStateInstancesLocked（active_buffs.go 减益落子成功之后）；
// lane02（冻结，待 01 在 unified 桥接）= b03L02TopUpElectricLocked 改用本原语。
func (e *CombatEngine) ensureSameCastStateInstancesLocked(f *CombatFighter, req SameCastInstanceRequest) (refreshed, cloned int) {
	if e == nil || f == nil || f.IsDead || req.StateID == 0 || req.Want <= 0 {
		return 0, 0
	}
	if isDOTBuffState(req.StateID) {
		fresh := e.pickDOTApplicationSampleLocked(f, req)
		if fresh == nil {
			return 0, 0
		}
		want := req.Want
		if want > sameCastInstanceHardCap {
			want = sameCastInstanceHardCap
		}
		for deficit := want - 1; deficit > 0; deficit-- {
			e.buffApplySeq++
			inst := cloneSameCastInstance(fresh, req.Dur, e.buffApplySeq)
			f.Buffs = append(f.Buffs, inst)
			e.logBuffEventLocked("clone", f, inst, req.Reason)
			cloned++
		}
		if cloned > 0 {
			log.Printf("[B03] DOT 独立实例 state=%d want=%d dur=%d 样本时长=%d 本次新增=%d class=%s reason=%s",
				fresh.StateID, want, req.Dur, fresh.Duration, cloned+1, fresh.Label, req.Reason)
		}
		return 0, cloned
	}
	fresh := e.pickSameCastSampleLocked(f, req)
	if fresh == nil {
		return 0, 0
	}
	want := req.Want
	if want > sameCastInstanceHardCap {
		want = sameCastInstanceHardCap
	}
	have := 0
	for _, b := range f.Buffs {
		if b != nil && b.StateID == fresh.StateID && b.Uses == 0 && sameCastApplication(b.Application, fresh.Application) {
			have++
		}
	}
	deficit := want - have
	if deficit <= 0 {
		return 0, 0
	}
	// ① 先刷新旧的同状态条目到本次时长/快照（不盲刷：只在缺口内刷新）。
	for _, b := range f.Buffs {
		if deficit <= 0 {
			break
		}
		if b == nil || b.StateID != fresh.StateID || b.Uses > 0 {
			continue
		}
		if sameCastApplication(b.Application, fresh.Application) {
			continue
		}
		e.buffApplySeq++
		refreshSameCastInstance(b, fresh, req.Dur, e.buffApplySeq)
		e.logBuffEventLocked("refresh", f, b, req.Reason)
		refreshed++
		deficit--
	}
	// ② 旧条目不够才克隆本次样本（独立 Seq）。
	for ; deficit > 0; deficit-- {
		e.buffApplySeq++
		inst := cloneSameCastInstance(fresh, req.Dur, e.buffApplySeq)
		f.Buffs = append(f.Buffs, inst)
		e.logBuffEventLocked("clone", f, inst, req.Reason)
		cloned++
	}
	if refreshed > 0 || cloned > 0 {
		log.Printf("[B03] 同次实例补齐 state=%d want=%d dur=%d 样本时长=%d 本次已有=%d 刷新=%d 克隆=%d 合计=%d class=%s reason=%s",
			fresh.StateID, want, req.Dur, fresh.Duration, have, refreshed, cloned, have+refreshed+cloned,
			fresh.Label, req.Reason)
	}
	return refreshed, cloned
}
