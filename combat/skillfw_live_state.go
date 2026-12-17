package combat

// SkillFWLiveState adapts the existing state ports to the only authoritative
// fighter objects. No mutable unit/status copy is retained. ALL methods, including
// the unsuffixed interface methods, require Runtime.Engine.mu exclusively held.
type SkillFWLiveState struct {
	Runtime     *SkillFWLiveRuntime
	commits     map[uint64]skillFWCommitRecord
	castActors  map[uint64]SkillFWActorRef
	deltas      map[SkillFWDeltaIdemKey]skillFWIdemRecord
	StatusMeta  map[*CombatBuff]SkillFWLiveStatusMeta
	snapshotSeq uint64
	commandSeq  uint32
	events      []SkillFWEventRecord
}

var _ SkillFWCastState = (*SkillFWLiveState)(nil)
var _ SkillFWSettlementState = (*SkillFWLiveState)(nil)

func (s *SkillFWLiveState) SkillFWNoteCastActor(id uint64, actor SkillFWActorRef) {
	s.castActors[id] = actor
}
func (s *SkillFWLiveState) SkillFWSupportEnergy() int32 { return s.Runtime.Engine.supportPt }
func (s *SkillFWLiveState) SkillFWKillCounts() (int32, int32) {
	return s.Runtime.Engine.enemyKills, s.Runtime.Engine.bossKills
}
func (s *SkillFWLiveState) SkillFWEventCount() int { return len(s.events) }
func (s *SkillFWLiveState) SkillFWHead() (SkillFWSnapshotRef, uint32) {
	return SkillFWSnapshotRef{ID: s.snapshotSeq}, s.commandSeq
}
func (s *SkillFWLiveState) nextSnapshot() SkillFWSnapshotRef {
	s.snapshotSeq++
	return SkillFWSnapshotRef{ID: s.snapshotSeq}
}

// SkillFWUnitView is a disposable reader projection, never a mutable root. Every
// read reflects direct changes made to the actual fighter/skill/buff objects.
func (s *SkillFWLiveState) SkillFWUnitView(ref SkillFWActorRef) (SkillFWUnitState, bool) {
	f, ok := s.Runtime.FighterLocked(ref)
	if !ok {
		return SkillFWUnitState{}, false
	}
	e := s.Runtime.Engine
	u := SkillFWUnitState{Ref: ref, TableID: f.ID, IsBoss: f.IsBoss, IsDead: f.IsDead, HP: f.HP, MaxHP: f.EffectiveMaxHP(),
		Shield: f.Shield, ShieldBuffBacked: f.ShieldBuffBacked, CP: f.CP, BaseCP: f.BaseCP, Proceeding: f.Proceeding,
		CoreBroken: f.T114CoreBroken, ActedThisRound: e.actedThisRound[actorKey(f)], SkillCD: make(map[int32]int32, len(f.Skills))}
	for slot, sk := range f.Skills {
		u.SkillCD[slot] = sk.CurrentCD
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		meta, known := s.StatusMeta[b]
		total := b.Duration
		if known {
			total = meta.Total
		}
		source := meta.Source
		if !known && b.SourceSide != "" {
			if owner := e.fighterLocked(b.SourceSide, b.SourcePos); owner != nil {
				source = s.Runtime.ActorLocked(owner)
			}
		}
		u.Statuses = append(u.Statuses, &SkillFWStatusInstance{StateID: b.StateID, Space: SkillFWSpaceBuffState, Source: source,
			Applied: SkillFWAppliedPayload{Stacks: meta.Stacks, Value: int64(b.TickValue)}, Remaining: SkillFWLifetime{Total: total, Remaining: b.Duration},
			IsNew: b.IsNew, SkipFirstTick: b.SkipFirstTick, Uses: b.Uses, ApplyIdentity: b.Application.Seq, EffectRef: meta.EffectRef, Provenance: meta.Provenance})
	}
	return u, true
}

// CommitCast validates the entire bill before mutating any resource. It is the
// one cast-level payer; gains are not accepted and no unbound ledger-only cast
// can succeed. CD/mark ownership is the bound actor, not CurrentActor guessing.
func (s *SkillFWLiveState) CommitCast(c SkillFWCastCommit) (SkillFWCommitOutcome, []SkillFWIssue) {
	if previous, ok := s.commits[c.CastID]; ok {
		if skillFWCommitLinesEqual(previous.Commit.Lines, c.Lines) {
			return previous.Outcome, nil
		}
		return SkillFWCommitOutcome{CastID: c.CastID}, skillFWLiveIssue(SkillFWCodeIdemKeyMismatch, "cast commit payload changed")
	}
	fail := func(message string) (SkillFWCommitOutcome, []SkillFWIssue) {
		return SkillFWCommitOutcome{CastID: c.CastID}, skillFWLiveIssue(SkillFWCodeUnknownDomain, message)
	}
	ref, bound := s.castActors[c.CastID]
	if !bound {
		return fail("cast cost has no actor binding")
	}
	f, present := s.Runtime.FighterLocked(ref)
	if !present || f.IsDead {
		return fail("cast cost actor is absent or dead")
	}
	var cp, hp, energy int64
	for _, l := range c.Lines {
		if l.Amount < 0 {
			return fail("negative cast cost")
		}
		switch l.Kind {
		case SkillFWCommitCP:
			cp += int64(l.Amount)
		case SkillFWCommitHP:
			hp += int64(l.Amount)
		case SkillFWCommitSupportEnergy:
			energy += int64(l.Amount)
		case SkillFWCommitCD:
			slot, ok := skillFWParseCDSlot(l.Source)
			if !ok || f.Skills[slot] == nil {
				return fail("CD cost must name an existing actor skill slot")
			}
		case SkillFWCommitActionMark:
		default:
			return fail("unsupported cast cost; effects cannot be billed as cast costs")
		}
	}
	e := s.Runtime.Engine
	if cp > int64(f.CP) || hp > int64(f.HP) || energy > int64(e.supportPt) {
		return fail("insufficient cast resource")
	}
	for _, l := range c.Lines {
		switch l.Kind {
		case SkillFWCommitCP:
			f.CP -= l.Amount
		case SkillFWCommitHP:
			hpBefore := f.HP
			f.HP -= l.Amount
			damageTrace{
				Engine: e, Source: "hp_cost", Actor: f, Target: f,
				HpBefore: hpBefore, HpAfter: f.HP,
			}.emit()
			e.queuePreStageHPCostWireLocked(f, hpBefore-f.HP)
		case SkillFWCommitSupportEnergy:
			e.supportPt -= l.Amount
		case SkillFWCommitCD:
			slot, _ := skillFWParseCDSlot(l.Source)
			f.Skills[slot].CurrentCD = l.Amount
		case SkillFWCommitActionMark:
			e.actedThisRound[actorKey(f)] = true
		}
	}
	if f.HP == 0 {
		id := c.CastID
		s.ResolveFatal(SkillFWFatalInput{Origin: SkillFWOriginRef{Kind: SkillFWOriginCast, CastID: &id}, Target: ref})
	}
	s.commandSeq++
	s.nextSnapshot()
	out := SkillFWCommitOutcome{CastID: c.CastID, Applied: true, AppliedAt: "live-fighter"}
	c.Lines = append([]SkillFWCommitLine(nil), c.Lines...)
	s.commits[c.CastID] = skillFWCommitRecord{Commit: c, Outcome: out}
	return out, nil
}

func skillFWLiveCloneDelta(d SkillFWStateDelta) SkillFWStateDelta {
	d.Lines = append([]SkillFWDeltaLine(nil), d.Lines...)
	for i := range d.Lines {
		if d.Lines[i].Buff != nil {
			v := *d.Lines[i].Buff
			v.Mods = append([]AttrModifier(nil), v.Mods...)
			d.Lines[i].Buff = &v
		}
	}
	return d
}

// SkillFWDeltaCount returns the number of deltas recorded in the live state ledger.
func (s *SkillFWLiveState) SkillFWDeltaCount() int {
	if s == nil {
		return 0
	}
	return len(s.deltas)
}

// SkillFWHasDelta reports whether the given idempotency key is recorded in the ledger.
func (s *SkillFWLiveState) SkillFWHasDelta(key SkillFWDeltaIdemKey) bool {
	if s == nil {
		return false
	}
	_, ok := s.deltas[key]
	return ok
}

// SkillFWDeltaOutcomeFor returns the recorded outcome for an idempotency key.
func (s *SkillFWLiveState) SkillFWDeltaOutcomeFor(key SkillFWDeltaIdemKey) (SkillFWDeltaOutcome, bool) {
	if s == nil {
		return SkillFWDeltaOutcome{}, false
	}
	rec, ok := s.deltas[key]
	if !ok {
		return SkillFWDeltaOutcome{}, false
	}
	return rec.Outcome, true
}

// SkillFWDeltas returns cloned copies of all recorded deltas ordered by CommandSeq.
func (s *SkillFWLiveState) SkillFWDeltas() []SkillFWStateDelta {
	if s == nil || len(s.deltas) == 0 {
		return nil
	}
	recs := make([]skillFWIdemRecord, 0, len(s.deltas))
	for _, rec := range s.deltas {
		recs = append(recs, rec)
	}
	// Stable deterministic order by CommandSeq then BattleID/CastOrSettlementID/InvocationID/BatchSeq.
	for i := 1; i < len(recs); i++ {
		j := i
		for j > 0 && skillFWLessIdemRecord(recs[j], recs[j-1]) {
			recs[j], recs[j-1] = recs[j-1], recs[j]
			j--
		}
	}
	out := make([]SkillFWStateDelta, len(recs))
	for i, rec := range recs {
		out[i] = skillFWLiveCloneDelta(rec.Delta)
	}
	return out
}

func skillFWLessIdemRecord(a, b skillFWIdemRecord) bool {
	if a.Outcome.CommandSeq != b.Outcome.CommandSeq {
		return a.Outcome.CommandSeq < b.Outcome.CommandSeq
	}
	ka, kb := a.Delta.IdemKey, b.Delta.IdemKey
	if ka.CastOrSettlementID != kb.CastOrSettlementID {
		return ka.CastOrSettlementID < kb.CastOrSettlementID
	}
	if ka.InvocationID != kb.InvocationID {
		return ka.InvocationID < kb.InvocationID
	}
	if ka.BatchSeq != kb.BatchSeq {
		return ka.BatchSeq < kb.BatchSeq
	}
	if ka.Target.Side != kb.Target.Side {
		return ka.Target.Side < kb.Target.Side
	}
	return ka.Target.Pos < kb.Target.Pos
}

// ApplyDelta preserves input order and the existing delta contract. Structural
// errors stop the batch before any writes; payload equality is checked against
// immutable ledger data, including repeated keys within the incoming batch.
func (s *SkillFWLiveState) ApplyDelta(ds []SkillFWStateDelta) ([]SkillFWDeltaOutcome, []SkillFWIssue) {
	outs := make([]SkillFWDeltaOutcome, len(ds))
	var issues []SkillFWIssue
	seen := make(map[SkillFWDeltaIdemKey]SkillFWStateDelta, len(ds))
	for _, d := range ds {
		issues = append(issues, skillFWDeltaStructuralIssues(d)...)
		if d.IdemKey.BattleID != int64(s.Runtime.Engine.BattleID) {
			issues = append(issues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "delta belongs to a different battle")...)
		}
		if previous, ok := s.deltas[d.IdemKey]; ok {
			if _, mismatch := SkillFWCheckIdemReplay(previous.Delta, d); mismatch != nil {
				issues = append(issues, *mismatch)
			}
		}
		if previous, ok := seen[d.IdemKey]; ok {
			if _, mismatch := SkillFWCheckIdemReplay(previous, d); mismatch != nil {
				issues = append(issues, *mismatch)
			}
		}
		seen[d.IdemKey] = d
	}
	if skillFWHasBlockingIssue(issues) {
		for i, d := range ds {
			outs[i] = skillFWDeltaAbortedOutcome(d, SkillFWTerminalPartialAbort)
		}
		return outs, issues
	}
	for i, d := range ds {
		if previous, ok := s.deltas[d.IdemKey]; ok {
			outs[i] = previous.Outcome
			outs[i].Status = SkillFWDeltaReplayed
			continue
		}
		out := SkillFWDeltaOutcome{Effect: d.IdemKey.Effect, Target: d.IdemKey.Target, Status: SkillFWDeltaRefused, Terminal: SkillFWTerminalCompleted}
		f, ok := s.Runtime.FighterLocked(d.IdemKey.Target)
		if ok {
			out.PreRef = s.nextSnapshot()
			deadAtStart := f.IsDead
			for _, l := range d.Lines {
				if f.IsDead && !(l.Op == SkillFWDeltaRemove && l.Buff != nil) {
					if deadAtStart {
						out.Status = SkillFWDeltaSkippedDead
					} else {
						out.Status = SkillFWDeltaAborted
						out.Terminal = SkillFWTerminalPartialAbort
					}
					continue
				}
				if s.applyLineLocked(f, d, l) {
					out.AppliedLines++
					out.AppliedSubset = append(out.AppliedSubset, l)
				}
			}
			if out.AppliedLines > 0 && out.Terminal == SkillFWTerminalCompleted {
				out.Status = SkillFWDeltaApplied
			}
			s.commandSeq++
			out.CommandSeq = s.commandSeq
			out.PostRef = s.nextSnapshot()
		}
		saved := skillFWLiveCloneDelta(d)
		// Keep outcome lines independent of producer-owned pointers as well.
		out.AppliedSubset = skillFWLiveCloneDelta(SkillFWStateDelta{Lines: out.AppliedSubset}).Lines
		s.deltas[d.IdemKey] = skillFWIdemRecord{Delta: saved, Outcome: out}
		outs[i] = out
	}
	return outs, issues
}

func (s *SkillFWLiveState) applyLineLocked(f *CombatFighter, d SkillFWStateDelta, l SkillFWDeltaLine) bool {
	e := s.Runtime.Engine
	if l.Op == SkillFWDeltaRemove && l.Buff != nil {
		for i, b := range f.Buffs {
			if b == nil || b.StateID != l.Buff.StateID {
				continue
			}
			if l.Buff.ApplyIdentity > 0 && b.Application.Seq != l.Buff.ApplyIdentity {
				continue
			}
			f.Buffs = append(f.Buffs[:i], f.Buffs[i+1:]...)
			delete(s.StatusMeta, b)
			e.syncShieldAfterBuffLossLocked(f)
			return true
		}
		return false
	}
	if l.Buff != nil {
		status := l.Buff
		var spec *BuffSpec
		if isShieldBuffState(status.StateID) {
			shieldVal := status.ShieldTick
			if shieldVal == 0 && status.Applied.Value > 0 {
				shieldVal = int32(status.Applied.Value)
			}
			label := status.Label
			if label == "" {
				label = status.Provenance.Display
			}
			spec = ShieldBuffSpec(status.StateID, status.Remaining.Remaining, shieldVal, label)
		} else {
			spec = BuffSpecFromConfig(status.StateID, status.Remaining.Remaining)
			spec.TickValue = int32(status.Applied.Value)
			spec.Param1 = status.Param1
		}
		if status.Label != "" {
			spec.Label = status.Label
		} else if status.Provenance.Display != "" {
			spec.Label = status.Provenance.Display
		}
		if status.ReplaceMods {
			spec.Mods = append([]AttrModifier(nil), status.Mods...)
		} else if len(status.Mods) > 0 {
			spec.Mods = append(spec.Mods, status.Mods...)
		}
		spec.Uses = status.Uses
		spec.IsDebuff = status.IsDebuff || isDebuffBuffState(status.StateID)
		spec.SkipFirstTick = status.SkipFirstTick && status.Source == d.IdemKey.Target && !spec.IsDebuff
		if status.EffectRef.Space == SkillFWSpaceBuffEffect && status.EffectRef.ID != 0 {
			spec.EffectID = status.EffectRef.ID
		}
		if source, ok := s.Runtime.FighterLocked(status.Source); ok {
			spec.SourceSide = source.Side
			spec.SourcePos = source.Position
			// t50：与旧路 active_buffs.go:1134-1135 同一取得口径 —— 施加瞬间记下权威
			// 施放者的 EffectiveAtk，供 buff_tick 的原 attack-snapshot DoT 消费者使用
			// （buff_tick.go:739 的 DOTBasisAtk 与 :352-365 的烧伤/电击常量分支都要求
			// 该快照 >0，否则逐跳 0 伤害）。护盾族在旧路走 ShieldBuffSpec、不填该字段，
			// 这里同样跳过；偷取路径可显式传 SourceAtkSnapshot 沿用原快照。
			if !isShieldBuffState(status.StateID) {
				if status.SourceAtkSnapshot > 0 {
					spec.SourceAtkSnapshot = status.SourceAtkSnapshot
				} else {
					spec.WithSourceAtkSnapshot(source.EffectiveAtk())
				}
			}
		} else if !isShieldBuffState(status.StateID) && status.SourceAtkSnapshot > 0 {
			spec.SourceAtkSnapshot = status.SourceAtkSnapshot
		}
		meta := SkillFWLiveStatusMeta{
			Source: status.Source, Provenance: status.Provenance, EffectRef: status.EffectRef,
			Total: status.Remaining.Total, Stacks: status.Applied.Stacks, ItemShowID: status.ItemShowID,
		}
		if !status.SameCastMultiInstance || status.Uses > 0 || isDOTBuffState(status.StateID) {
			beforeSeq := e.buffApplySeq
			if !e.applyBuffInternal(f.Side, f.Position, spec, buffSkipExplicitOnly) {
				return false
			}
			if status.TopUpWant > 1 {
				e.ensureSameCastStateInstancesLocked(f, SameCastInstanceRequest{
					StateID: status.StateID,
					Want:    int(status.TopUpWant),
					Dur:     status.Remaining.Remaining,
					Reason:  "b03t14:同次N份",
				})
			}
			for _, b := range f.Buffs {
				if b == nil || b.StateID != status.StateID || b.Application.Seq <= beforeSeq {
					continue
				}
				s.StatusMeta[b] = meta
			}
			return true
		}
		cur := BuffApplicationKey{
			SessionID:  e.SessionID,
			Round:      e.Round,
			Action:     e.currentActionIdentityLocked(),
			TargetSide: f.Side,
			TargetPos:  f.Position,
			BuffID:     status.StateID,
		}
		have := 0
		for _, b := range f.Buffs {
			if b != nil && b.StateID == status.StateID && b.Uses == 0 && sameCastApplication(b.Application, cur) {
				have++
			}
		}
		if have == 0 {
			if !e.applyBuffInternal(f.Side, f.Position, spec, buffSkipExplicitOnly) {
				return false
			}
		} else {
			refreshed, cloned := e.ensureSameCastStateInstancesLocked(f, SameCastInstanceRequest{
				StateID: status.StateID,
				Want:    have + 1,
				Dur:     status.Remaining.Remaining,
				Reason:  "skillall:same-cast-multi",
			})
			if refreshed+cloned == 0 {
				return false
			}
		}
		var latest *CombatBuff
		for _, b := range f.Buffs {
			if b != nil && b.StateID == status.StateID && b.Uses == 0 && sameCastApplication(b.Application, cur) {
				if latest == nil || b.Application.Seq > latest.Application.Seq {
					latest = b
				}
			}
		}
		if latest != nil {
			s.StatusMeta[latest] = meta
		}
		return true
	}
	switch l.Field {
	case SkillFWFieldDispel:
		removed := e.ExecuteDispelLocked(f, l.DispelType, int(l.Value))
		for _, b := range removed {
			delete(s.StatusMeta, b)
		}
		return len(removed) > 0
	case SkillFWFieldShorten:
		changed := e.t52ShortenBuffsLocked(f, int(l.Value))
		if changed > 0 {
			s.Runtime.pruneStatusMetaLocked()
		}
		return changed > 0
	case SkillFWFieldShieldStrip:
		beforeLen := len(f.Buffs)
		beforeShield := f.Shield
		e.t67RemoveShieldsLocked(map[int32]*CombatFighter{f.Position: f})
		s.Runtime.pruneStatusMetaLocked()
		return len(f.Buffs) != beforeLen || f.Shield != beforeShield
	case SkillFWFieldDamage:
		rest := int32(l.Value)
		if !l.BypassShield {
			_, rest = e.absorbShieldLocked(f, rest, "skillfw_damage")
		}
		f.HP = max(0, f.HP-rest)
		if f.HP == 0 {
			id := d.IdemKey.CastOrSettlementID
			origin := SkillFWOriginRef{Kind: SkillFWOriginCast, CastID: &id}
			if d.IdemKey.Scope == SkillFWIdemScopeSettlement {
				origin = SkillFWOriginRef{Kind: SkillFWOriginSettlement, SettlementID: &id}
			}
			s.ResolveFatal(SkillFWFatalInput{Origin: origin, InvocationID: d.IdemKey.InvocationID, Source: d.IdemKey.Effect, Target: d.IdemKey.Target, ReportDeadUnit: true})
		}
	case SkillFWFieldHeal:
		if f.HP >= f.EffectiveMaxHP() || f.IsBanHeal() {
			return false
		}
		heal := e.applyHealReceivedModifiersLocked(f, int32(l.Value))
		if heal <= 0 {
			return false
		}
		f.HP = int32(min(int64(f.EffectiveMaxHP()), int64(f.HP)+int64(heal)))
	case SkillFWFieldShield:
		before := f.Shield
		if l.Op == SkillFWDeltaSet {
			f.Shield = int32(l.Value) + f.ShieldBuffBacked
		} else {
			f.Shield += int32(l.Value)
		}
		if f.Shield != before {
			e.logShieldEventLocked("grant", f, before, f.Shield, 0, "skillfw_shield")
		}
	case SkillFWFieldGauge:
		amount := float32(l.Value) / 1000
		if l.Op == SkillFWDeltaSet {
			amount -= f.Proceeding
			e.addProceedingBypassResistLocked(f, amount)
		} else {
			e.addProceedingLocked(f, amount)
		}
	case SkillFWFieldCP:
		oldCP := f.CP
		if l.Op == SkillFWDeltaSet {
			f.CP = max(0, int32(l.Value))
		} else {
			f.CP = max(0, f.CP+int32(l.Value))
		}
		if f.BaseCP > 0 && f.CP > f.BaseCP {
			f.CP = f.BaseCP
		}
		// Phase1C P1-15：非行动者 CP 变更通过 51999019（beInfluence=11023）同步客户端能量条（去重防双发）。
		if f.CP != oldCP && f.BaseCP > 0 && f != e.CurrentActor {
			e.queueNonActorCPSyncLocked(f)
		}
	}
	return true
}

// ResolveFatal reuses the established lethal prevention/revival/death-event
// business primitive. It is not a legacy request executor. Lifecycle owns any
// later replacement of that primitive; this port keeps the same fighter/counts.
func (s *SkillFWLiveState) ResolveFatal(in SkillFWFatalInput) SkillFWFatalOutcome {
	f, ok := s.Runtime.FighterLocked(in.Target)
	if !ok {
		return SkillFWFatalOutcome{}
	}
	if f.IsDead {
		return SkillFWFatalOutcome{StillDead: true}
	}
	if f.HP > 0 {
		return SkillFWFatalOutcome{WasAlive: true}
	}
	e := s.Runtime.Engine
	f.IsDead = true
	f.T114CoreBroken = f.T114CoreBroken || in.CoreBreak
	counted := e.registerKillLocked(f, true)
	e.finishDeathLocked(f, true, counted)
	if f.IsDead {
		s.Runtime.eventSeq++
		ev := SkillFWEventRecord{Seq: s.Runtime.eventSeq, Source: in.Source, PrimaryTarget: in.Target, CurrentTarget: in.Target, ExecutorID: "live-state:fatal"}
		if in.Origin.CastID != nil {
			ev.CastID = *in.Origin.CastID
		}
		s.events = append(s.events, ev)
	}
	return SkillFWFatalOutcome{WasAlive: true, StillDead: f.IsDead, Prevented: !f.IsDead && f.HP == 1, Revived: !f.IsDead && f.HP > 1,
		CountedKill: counted && f.IsDead, RolledBackKill: counted && !f.IsDead, EmitDeathEvent: f.IsDead && in.ReportDeadUnit}
}

// SkillFWTickLifecycle adapts existing per-fighter clock/settlement primitives.
// The live settlement program owns phase/scope selection and request idempotency.
// It must not also call the public TickBuffs/TickBuffSettlement for the same phase.
func (s *SkillFWLiveState) SkillFWTickLifecycle(phase SkillFWLifecyclePhase, scope []SkillFWActorRef) SkillFWLifecycleOutcome {
	out := SkillFWLifecycleOutcome{Phase: phase}
	e := s.Runtime.Engine
	for _, ref := range scope {
		f, ok := s.Runtime.FighterLocked(ref)
		if !ok {
			continue
		}
		switch phase {
		case SkillFWPhaseRoundEndSettle:
			out.Settled += len(e.tickFighterSettlementLocked(f))
		case SkillFWPhaseRoundEndTick, SkillFWPhaseOwnerTurnStart, SkillFWPhaseOwnerTurnEnd:
			before := len(f.Buffs)
			sourceBefore := f.supportRogueShieldCount()
			out.Ticked += sourceBefore
			for _, b := range f.Buffs {
				if b != nil && b.Duration > 0 && !b.SkipFirstTick && b.Uses == 0 {
					out.Ticked++
				}
			}
			e.tickFighterBuffsLocked(f)
			out.Expired += before - len(f.Buffs) + sourceBefore - f.supportRogueShieldCount()
			if phase == SkillFWPhaseRoundEndTick {
				for _, sk := range f.Skills {
					if sk.CurrentCD > 0 {
						sk.CurrentCD--
					}
				}
				delete(e.actedThisRound, actorKey(f))
			}
		case SkillFWPhaseWaveClear:
			kept := f.Buffs[:0]
			for _, b := range f.Buffs {
				if b != nil && b.Duration > 0 {
					out.Expired++
					delete(s.StatusMeta, b)
				} else {
					kept = append(kept, b)
				}
			}
			f.Buffs = kept
			if sourceCount := f.supportRogueShieldCount(); sourceCount > 0 {
				out.Expired += sourceCount
				f.supportRogueShields = nil
			}
			e.syncShieldAfterBuffLossLocked(f)
		default:
			out.Issues = append(out.Issues, skillFWLiveIssue(SkillFWCodeUnknownDomain, "unknown lifecycle phase")...)
			return out
		}
	}
	return out
}
