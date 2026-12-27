package combat

import "math"

// SkillFW delta gate — ApplyDelta 唯一新状态写门（R-05）。
//
// 业务操作顺序即调用方传入的 delta / 行顺序，L4 不按种类重排。幂等：
// 同 key 同载荷返回已存结果，不重写、不重抽样、不追加事件；同 key 不同
// 载荷返回 idem_key_payload_mismatch 阻塞错误，原账保留。结构性失败
// （未知域/字段/操作、挂身空间混用、负量级、无身份 Remove、幂等冲突）
// 整批不应用：失败项落账为 partial_aborted 终态（不可重开），同批有效项
// 本次拦回（可 clean batch 重提，不落账）；业务性跳过（目标已死/不在场、
// 满血治疗、移除不存在）只记本项，他项照常落地（Q-06 部分应用合法）。
//
// 量级口径（本实现约定，非原版规则）：Damage/Heal/Shield 行 Value >= 0；
// Gauge 行以千分比推进行动条（Proceeding += Value/1000，钳制 [0,1]，Set
// 则直接设定）；Shield 行的 Buff 非空即走挂身合并，空即直接盾。

// skillFWDeltaAbortedOutcome 构造落账用失败结果。
func skillFWDeltaAbortedOutcome(d SkillFWStateDelta, terminal SkillFWInvocationTerminal) SkillFWDeltaOutcome {
	return SkillFWDeltaOutcome{
		Effect:   d.IdemKey.Effect,
		Target:   d.IdemKey.Target,
		Status:   SkillFWDeltaAborted,
		Terminal: terminal,
	}
}

// skillFWDeltaStructuralIssues 校验单条 delta 的结构合法性。只做契约与
// 口径检查，不读战存活、不做任何写入。
func skillFWDeltaStructuralIssues(d SkillFWStateDelta) []SkillFWIssue {
	var out []SkillFWIssue
	out = append(out, SkillFWValidateDeltaIdemKey(d.IdemKey)...)
	for _, l := range d.Lines {
		switch l.Field {
		case SkillFWFieldDamage, SkillFWFieldGauge, SkillFWFieldHeal, SkillFWFieldShield, SkillFWFieldCP,
			SkillFWFieldStatus, SkillFWFieldDispel, SkillFWFieldShorten, SkillFWFieldShieldStrip:
		default:
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "delta line with unknown field", true))
		}
		switch l.Op {
		case SkillFWDeltaAdd, SkillFWDeltaSet, SkillFWDeltaRemove:
		default:
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "delta line with unknown op", true))
		}
		// Reject the entire batch before either implementation narrows a magnitude.
		if (l.Field == SkillFWFieldDamage || l.Field == SkillFWFieldHeal || l.Field == SkillFWFieldShield) && l.Value > math.MaxInt32 {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "delta magnitude exceeds int32", true))
		}
		if l.Buff != nil && l.Op != SkillFWDeltaRemove && (l.Buff.Applied.Value > math.MaxInt32 || l.Buff.Applied.Value < math.MinInt32) {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "status value exceeds int32", true))
		}
		if l.Field == SkillFWFieldStatus && l.Buff == nil {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "status field without status instance", true))
		}
		if l.Field == SkillFWFieldDispel && l.DispelType != 1 && l.DispelType != 2 {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "dispel line with unknown dispel type", true))
		}
		if l.Field == SkillFWFieldShorten && l.Value <= 0 {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "shorten line requires positive turns", true))
		}
		if l.Buff != nil && l.Buff.Space != SkillFWSpaceBuffState {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "status line with non-buffstate space", true))
		}
		if l.EffectRef.Space != "" {
			out = append(out, SkillFWValidateEffectPresentationRef(l.EffectRef)...)
		}
		if l.Op == SkillFWDeltaRemove && l.Buff == nil && l.Field != SkillFWFieldDispel && l.Field != SkillFWFieldShieldStrip {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "remove line without status identity", true))
		}
		if l.Op != SkillFWDeltaRemove && l.Field != SkillFWFieldGauge && !(l.Field == SkillFWFieldCP && l.Op == SkillFWDeltaAdd) && l.Value < 0 {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "delta line with negative magnitude", true))
		}
		if l.Field == SkillFWFieldDispel && l.Value < 0 {
			out = append(out, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "dispel line with negative count", true))
		}
	}
	return out
}

// ApplyDelta 实现 SkillFWStateWriter.ApplyDelta。
func (b *SkillFWBattleState) ApplyDelta(deltas []SkillFWStateDelta) ([]SkillFWDeltaOutcome, []SkillFWIssue) {
	b.mu.Lock()
	defer b.mu.Unlock()

	outcomes := make([]SkillFWDeltaOutcome, len(deltas))
	var issues []SkillFWIssue
	replayed := make([]bool, len(deltas))
	blocked := make([]bool, len(deltas))
	anyBlock := false
	for i, d := range deltas {
		key := skillFWBattleIdemString(d.IdemKey)
		if rec, dup := b.idem[key]; dup {
			replayedHit, mismatch := SkillFWCheckIdemReplay(rec.Delta, d)
			if replayedHit {
				cp := rec.Outcome
				cp.Status = SkillFWDeltaReplayed
				outcomes[i] = cp
				replayed[i] = true
				continue
			}
			if mismatch != nil {
				issues = append(issues, *mismatch)
			}
			outcomes[i] = skillFWDeltaAbortedOutcome(d, SkillFWTerminalPartialAbort)
			blocked[i] = true
			anyBlock = true
			continue
		}
		if structural := skillFWDeltaStructuralIssues(d); len(structural) != 0 {
			issues = append(issues, structural...)
			out := skillFWDeltaAbortedOutcome(d, SkillFWTerminalPartialAbort)
			outcomes[i] = out
			b.idem[key] = skillFWIdemRecord{Delta: d, Outcome: out}
			blocked[i] = true
			anyBlock = true
		}
	}
	if anyBlock {
		for i, d := range deltas {
			if replayed[i] || blocked[i] {
				continue
			}
			outcomes[i] = skillFWDeltaAbortedOutcome(d, SkillFWTerminalAborted)
			issues = append(issues, SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeInvocationAborted, d.IdemKey.Effect, "batch blocked by sibling structural failure, resubmittable in a clean batch", false))
		}
		return outcomes, issues
	}
	for i, d := range deltas {
		if replayed[i] {
			continue
		}
		out, iss := b.skillFWApplyDeltaLocked(d)
		outcomes[i] = out
		issues = append(issues, iss...)
		b.idem[skillFWBattleIdemString(d.IdemKey)] = skillFWIdemRecord{Delta: d, Outcome: out}
	}
	return outcomes, issues
}

// skillFWApplyDeltaLocked 执行单条 delta 的有序落地。调用方须已持锁，且
// 该 key 未落账、结构已预检通过。
func (b *SkillFWBattleState) skillFWApplyDeltaLocked(d SkillFWStateDelta) (SkillFWDeltaOutcome, []SkillFWIssue) {
	effect, target := d.IdemKey.Effect, d.IdemKey.Target
	u, ok := b.units[target]
	if !ok {
		return SkillFWDeltaOutcome{Effect: effect, Target: target, Status: SkillFWDeltaRefused, Terminal: SkillFWTerminalCompleted},
			[]SkillFWIssue{SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeMissingRow, effect, "delta target not in battle", false)}
	}
	pre := b.skillFWNextSnapLocked()
	if u.IsDead {
		out, iss := b.skillFWApplyDeadCleanupLocked(u, d, pre)
		return out, iss
	}
	var issues []SkillFWIssue
	var subset []SkillFWDeltaLine
	applied, refused := 0, 0
	cutByDeath := false
	for _, l := range d.Lines {
		if u.IsDead {
			if l.Op == SkillFWDeltaRemove && l.Buff != nil {
				if b.skillFWRemoveInstanceLocked(u, l.Buff) {
					applied++
					subset = append(subset, l)
				} else {
					refused++
				}
				continue
			}
			cutByDeath = true
			continue
		}
		done, isRefused, iss := b.skillFWApplyLineLocked(u, d, l)
		issues = append(issues, iss...)
		if done {
			applied++
			subset = append(subset, l)
		} else if isRefused {
			refused++
		}
	}
	b.commandSeq++
	post := b.skillFWNextSnapLocked()
	out := SkillFWDeltaOutcome{
		Effect:        effect,
		Target:        target,
		PreRef:        pre,
		PostRef:       post,
		AppliedLines:  applied,
		AppliedSubset: subset,
		Terminal:      SkillFWTerminalCompleted,
		CommandSeq:    b.commandSeq,
	}
	switch {
	case cutByDeath:
		// 批内致死截断：已写保留，后续行作废，终态不可重开。
		out.Status = SkillFWDeltaAborted
		out.Terminal = SkillFWTerminalPartialAbort
	case applied > 0:
		out.Status = SkillFWDeltaApplied
	default:
		out.Status = SkillFWDeltaRefused
	}
	return out, issues
}

// skillFWApplyDeadCleanupLocked 处理目标已死入账的 delta：仅允许 Remove
// 清理行，其余一律记跳过（防双致命：绝不二次进致命裁决）。
func (b *SkillFWBattleState) skillFWApplyDeadCleanupLocked(u *SkillFWUnitState, d SkillFWStateDelta, pre SkillFWSnapshotRef) (SkillFWDeltaOutcome, []SkillFWIssue) {
	var issues []SkillFWIssue
	applied := 0
	hasNonRemove := false
	for _, l := range d.Lines {
		if l.Op == SkillFWDeltaRemove && l.Buff != nil {
			if b.skillFWRemoveInstanceLocked(u, l.Buff) {
				applied++
			}
			continue
		}
		hasNonRemove = true
	}
	post := b.skillFWNextSnapLocked()
	out := SkillFWDeltaOutcome{
		Effect: d.IdemKey.Effect, Target: d.IdemKey.Target,
		PreRef: pre, PostRef: post, AppliedLines: applied,
		Terminal: SkillFWTerminalCompleted,
	}
	if hasNonRemove {
		out.Status = SkillFWDeltaSkippedDead
	} else if applied > 0 {
		out.Status = SkillFWDeltaApplied
	} else {
		out.Status = SkillFWDeltaRefused
	}
	return out, issues
}

// skillFWApplyLineLocked 按行落地。返回 (是否计入 applied, 是否业务拒绝, issues)。
func (b *SkillFWBattleState) skillFWApplyLineLocked(u *SkillFWUnitState, d SkillFWStateDelta, l SkillFWDeltaLine) (bool, bool, []SkillFWIssue) {
	if l.Buff != nil && l.Op != SkillFWDeltaRemove {
		b.skillFWMergeStatusLocked(u, d.IdemKey.Target, l.Buff)
		return true, false, nil
	}
	if l.Op == SkillFWDeltaRemove {
		if b.skillFWRemoveInstanceLocked(u, l.Buff) {
			return true, false, nil
		}
		return false, true, []SkillFWIssue{
			SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeMissingRow, d.IdemKey.Effect, "remove status not present", false),
		}
	}
	switch l.Field {
	case SkillFWFieldDamage:
		b.skillFWDamageLocked(u, l.Value, l.BypassShield, d.IdemKey.Effect)
		return true, false, nil
	case SkillFWFieldHeal:
		if u.HP >= u.MaxHP {
			return false, true, []SkillFWIssue{
				SkillFWNewIssue(SkillFWClsExecutionRefuse, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "heal on full hp", false),
			}
		}
		u.HP = settleHealing[int32](u.HP, int32(l.Value), u.MaxHP).After
		return true, false, nil
	case SkillFWFieldShield:
		backed := u.ShieldBuffBacked
		if l.Op == SkillFWDeltaSet {
			backed = skillFWShieldBackedLocked(u)
		}
		u.Shield = shieldAfterDelta(u.Shield, backed, l.Op, int32(l.Value))
		b.skillFWSyncShieldLocked(u)
		return true, false, nil
	case SkillFWFieldGauge:
		step := float32(l.Value) / 1000
		if l.Op == SkillFWDeltaSet {
			u.Proceeding = step
		} else {
			u.Proceeding += step
		}
		if u.Proceeding < 0 {
			u.Proceeding = 0
		}
		if u.Proceeding > 1 {
			u.Proceeding = 1
		}
		return true, false, nil
	case SkillFWFieldCP:
		if l.Op == SkillFWDeltaSet {
			u.CP = int32(l.Value)
		} else {
			u.CP += int32(l.Value)
		}
		if u.CP < 0 {
			u.CP = 0
		}
		return true, false, nil
	case SkillFWFieldDispel, SkillFWFieldShorten, SkillFWFieldShieldStrip:
		// 离线简化状态核不挂载配表类型，按业务拒绝计入。
		return false, true, nil
	}
	return false, false, []SkillFWIssue{
		SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, d.IdemKey.Effect, "delta line with unknown field", true),
	}
}

// skillFWDamageLocked 执行扣盾扣血，HP 归零即进唯一致命裁决。
func (b *SkillFWBattleState) skillFWDamageLocked(u *SkillFWUnitState, value int64, bypassShield bool, source SkillFWEffectKey) {
	if value <= 0 {
		return
	}
	rest := int32(value)
	if !bypassShield && u.Shield > 0 {
		before := u.Shield
		split := splitShield(before, rest)
		u.Shield, rest = split.ShieldAfter, split.Remaining
		b.skillFWClipBackingLocked(u, before, split.Absorbed)
	}
	if rest <= 0 {
		return
	}
	u.HP = settleDamage(u.HP, rest).After
	if u.HP == 0 {
		b.skillFWKillLocked(u, false, true, source)
	}
}

// skillFWClipBackingLocked 与 live（buff_tick.go absorbShieldLocked）对齐：
// 先消耗非背书直接盾，直接盾耗尽后再按挂身态顺序压低状态盾记账值。
func (b *SkillFWBattleState) skillFWClipBackingLocked(u *SkillFWUnitState, shieldBefore, absorb int32) {
	backedBefore := int64(0)
	for _, s := range u.Statuses {
		backedBefore += statusShieldAmount(s)
	}
	unbacked := max(int64(0), int64(shieldBefore)-backedBefore)
	need := max(int64(0), int64(absorb)-unbacked)
	for _, s := range u.Statuses {
		if need <= 0 {
			break
		}
		take := min(need, statusShieldAmount(s))
		if take == 0 {
			continue
		}
		s.Applied.Value -= take
		need -= take
	}
	b.skillFWSyncShieldLocked(u)
}

// skillFWMergeStatusLocked 同 StateID 合并或新建挂身态。时长取 max（任一
// 永久按新写入）；数值载荷整体替换；次数有新值则重置；来源更新；IsNew
// 置 true 并签发新 ApplyIdentity；SkipFirstTick 外部输入仅当来源即目标
// （内部自增益）时保留，否则清洗为 false。盾背书差值同步进盾账。
func (b *SkillFWBattleState) skillFWMergeStatusLocked(u *SkillFWUnitState, target SkillFWActorRef, incoming *SkillFWStatusInstance) {
	cp := *incoming
	cp.Mods = append([]AttrModifier(nil), incoming.Mods...)
	if cp.SkipFirstTick && (!SkillFWActorEqual(cp.Source, target) || cp.IsDebuff || isDebuffBuffState(cp.StateID)) {
		cp.SkipFirstTick = false
	}
	cp.IsNew = true
	b.buffApplySeq++
	cp.ApplyIdentity = b.buffApplySeq
	// Remove the replaced contribution before reserving room for the new
	// one. Expiry must only withdraw shield that was actually granted.
	idx := skillFWFindStatusLocked(u, cp.StateID)
	if idx >= 0 {
		u.Shield = boundedHP(int64(u.Shield) - statusShieldAmount(u.Statuses[idx]))
	}
	if requested := statusShieldAmount(&cp); requested > 0 {
		cp.Applied.Value = min(requested, int64(math.MaxInt32-u.Shield))
		u.Shield += int32(cp.Applied.Value)
	}
	if idx >= 0 {
		old := u.Statuses[idx]
		if old.Remaining.Total > 0 && cp.Remaining.Total > 0 {
			old.Remaining.Total = max(old.Remaining.Total, cp.Remaining.Total)
			old.Remaining.Remaining = max(old.Remaining.Remaining, cp.Remaining.Remaining)
		} else {
			old.Remaining = cp.Remaining
		}
		old.Applied = cp.Applied
		old.Source = cp.Source
		old.EffectRef = cp.EffectRef
		old.Provenance = cp.Provenance
		old.IsNew = true
		old.SkipFirstTick = cp.SkipFirstTick
		old.ApplyIdentity = cp.ApplyIdentity
		if cp.Uses > 0 {
			old.Uses = cp.Uses
		}
		b.skillFWSyncShieldLocked(u)
		return
	}
	u.Statuses = append(u.Statuses, &cp)
	b.skillFWSyncShieldLocked(u)
}

// skillFWRemoveStatusLocked 移除挂身态并回收其盾背书。不存在返回 false。
func (b *SkillFWBattleState) skillFWRemoveStatusLocked(u *SkillFWUnitState, stateID int32) bool {
	return b.skillFWRemoveInstanceLocked(u, &SkillFWStatusInstance{StateID: stateID})
}

func (b *SkillFWBattleState) skillFWRemoveInstanceLocked(u *SkillFWUnitState, want *SkillFWStatusInstance) bool {
	if want == nil {
		return false
	}
	idx := -1
	for i, status := range u.Statuses {
		if status != nil && want.matchesApplication(status.StateID, status.ApplyIdentity) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	rm := u.Statuses[idx]
	u.Statuses = append(append([]*SkillFWStatusInstance{}, u.Statuses[:idx]...), u.Statuses[idx+1:]...)
	u.Shield -= int32(statusShieldAmount(rm))
	b.skillFWSyncShieldLocked(u)
	return true
}
