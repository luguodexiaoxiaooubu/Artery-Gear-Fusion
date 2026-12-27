package combat

// EncounterSnapshot belongs to a single map play. Only value data is copied;
// pending attacks, stages and engine pointers never cross an encounter.
type EncounterSnapshot struct {
	BattleID int32
	Players  map[int32]EncounterPlayer
	Active   []EncounterSupport
}

type EncounterSupport struct {
	ID, OverviewID, Pos, Kind int32
	StrikeIn                  int32
	Invincible, Immunity      int32
}

func strikeDelay(round, next int32) int32 {
	if next <= round {
		return 1
	}
	return next - round
}

func (e *CombatEngine) captureEncounterLocked() *EncounterSnapshot {
	out := &EncounterSnapshot{BattleID: e.BattleID, Players: e.captureEncounterPlayersLocked()}
	if !e.supportEnabled {
		return out
	}
	for _, u := range e.supportUnits {
		if u == nil || u.SupportID <= 0 {
			continue
		}
		v := EncounterSupport{ID: u.SupportID, OverviewID: u.OverviewID, Pos: u.Pos, Kind: u.SupportType}
		switch u.SupportType {
		case 2:
			if !u.Active || u.Pos != SupportPosFloating {
				continue
			}
			v.StrikeIn = strikeDelay(e.Round, e.supportNextStrikeRound)
		case 3:
			if e.supportAssistEnterRound <= 0 || u.Pos != SupportPosAssist || e.supportGuard.stateID != u.OverviewID {
				continue
			}
			v.Invincible = e.supportGuard.invincibleRounds
			v.Immunity = e.supportGuard.immunityRounds
			if v.Invincible <= 0 && v.Immunity <= 0 {
				continue
			}
		default:
			continue
		}
		out.Active = append(out.Active, v)
	}
	return out
}

// Restore presence, not an activation. Do not schedule an entry action,
// re-spend points, grant new guard turns or trigger a support attack.
func (e *CombatEngine) restoreEncounterSupportLocked(s *EncounterSnapshot) {
	if s == nil || !e.supportEnabled {
		return
	}
	for _, v := range s.Active {
		u := e.supportUnitByTypeLocked(v.Kind)
		if u == nil || u.SupportID != v.ID || u.Pos != v.Pos || u.OverviewID != v.OverviewID {
			continue
		}
		switch v.Kind {
		case 2:
			if u.Active || u.Pos != SupportPosFloating || v.StrikeIn < 1 || v.StrikeIn > supportStrikeInterval {
				continue
			}
			u.Active = true
			e.supportFloatingEnterRound = e.Round
			e.supportNextStrikeRound = e.Round + v.StrikeIn
			e.supportStrikeRound = 0
			e.applySupportAuraLocked(u)
			for _, p := range e.Players {
				if p == nil {
					continue
				}
				for _, b := range p.Buffs {
					if b != nil && b.Label == "support-aura" {
						b.IsNew = false
					}
				}
			}
		case 3:
			if u.Pos != SupportPosAssist || e.supportGuard.stateID != 0 || v.Invincible < 0 || v.Invincible > 2 || v.Immunity < 0 || v.Immunity > 2 || v.Invincible+v.Immunity == 0 {
				continue
			}
			e.supportAssistEnterRound = e.Round
			e.supportGuard = supportGuardState{stateID: u.OverviewID, invincibleRounds: v.Invincible, immunityRounds: v.Immunity}
		}
	}
}
