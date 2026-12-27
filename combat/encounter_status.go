package combat

// A snapshot owns all slices. Do not serialize a live event key (the session
// can contain credentials) or reuse a reference to an outgoing enemy.
type EncounterStatus struct {
	Buff                                      CombatBuff
	SourceID, SourceShowID, DetachedSourcePos int32
	Meta                                      *SkillFWLiveStatusMeta
}
type EncounterPlayer struct {
	ID, GUID       int32
	Shield, Backed int32
	Statuses       []EncounterStatus
	SupportShields []supportRogueShield
}

func (e *CombatEngine) captureEncounterPlayersLocked() map[int32]EncounterPlayer {
	out := make(map[int32]EncounterPlayer)
	// Match the four permanent slots exported by ExportSquadCarryover.
	for pos := int32(1); pos <= 4; pos++ {
		f := e.Players[pos]
		if f == nil || f.IsDead || f.HP <= 0 {
			continue
		}
		p := EncounterPlayer{ID: f.ID, GUID: f.GUID, Shield: f.Shield, Backed: f.ShieldBuffBacked, SupportShields: append([]supportRogueShield(nil), f.supportRogueShields...)}
		for _, b := range f.Buffs {
			if b == nil || b.StateID <= 0 {
				continue
			}
			v := EncounterStatus{Buff: *cloneEncounterBuff(b), SourceID: b.sourceID, SourceShowID: b.sourceShowID, DetachedSourcePos: b.detachedSourcePos}
			v.Buff.Application = BuffApplicationKey{}
			v.Buff.IsNew = false
			if rt := e.skillFWLive; rt != nil && rt.State != nil {
				if m, ok := rt.State.StatusMeta[b]; ok {
					m.CreatedCast = 0
					m.Provenance.InvocationID = 0
					m.Provenance.Origin = SkillFWOriginRef{Kind: m.Provenance.Origin.Kind}
					v.Meta = &m
				}
			}
			p.Statuses = append(p.Statuses, v)
		}
		out[pos] = p
	}
	return out
}

func (v EncounterStatus) copyBuff() *CombatBuff {
	b := cloneEncounterBuff(&v.Buff)
	b.sourceID, b.sourceShowID = v.SourceID, v.SourceShowID
	b.detachedSourcePos = v.DetachedSourcePos
	b.IsNew = false
	return b
}

// Advance only a fresh copy. Rebuilding a packet, exporting, or loading the
// same immutable checkpoint repeatedly never advances its stored lifetimes.
func (e *CombatEngine) resumeEncounterStatusesLocked(s *EncounterSnapshot) bool {
	if s == nil || len(s.Players) == 0 {
		return false
	}
	rt := e.SkillFWLiveLocked()
	restored := false
	for _, pos := range combatPositions() {
		f := e.Players[pos]
		p, ok := s.Players[pos]
		if !ok || f == nil || f.IsDead || f.HP <= 0 || p.ID != f.ID || p.GUID != f.GUID {
			continue
		}
		restored = true
		// Rejection has its own configuration switch and restoration path. The
		// support aura is bound to a matched, currently equipped support below.
		e.prepareEncounterBuffsLocked(f, p.Shield, p.Backed)
		f.supportRogueShields = append([]supportRogueShield(nil), p.SupportShields...)
		for _, v := range p.Statuses {
			if v.Buff.Label == "support-aura" || v.Buff.StateID == RejectionBuffStateID {
				continue
			}
			b := v.copyBuff()
			e.admitEncounterBuffLocked(f, b)
			if v.Meta != nil || b.SourceSide == SideEnemy {
				m := SkillFWLiveStatusMeta{Total: b.Duration}
				if v.Meta != nil {
					m = *v.Meta
				}
				if m.Source.Side == 2 || b.SourceSide == SideEnemy {
					m.Source = SkillFWActorRef{}
				} else if m.Source.Side == 1 {
					srcPos := int32(m.Source.Pos)
					src := e.Players[srcPos]
					original := s.Players[srcPos]
					if src != nil && original.GUID == src.GUID && original.ID == src.ID {
						m.Source = rt.ActorLocked(src)
					} else {
						m.Source = SkillFWActorRef{}
					}
				}
				rt.State.bindStatusMetaLocked(b, m)
			}
		}
	}
	if !restored {
		return false
	}
	e.advanceWaveStatusesLocked()
	rt.pruneStatusMetaLocked()
	e.continuingEncounter = true
	defer func() { e.continuingEncounter = false }()
	e.applyWaveAdvanceBattleStartPassivesLocked()
	return true
}
