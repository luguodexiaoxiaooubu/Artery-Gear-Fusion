package combat

import (
	"encoding/json"
	"log"

	"google.golang.org/protobuf/proto"
	"server/pb"
)

type encounterStamp struct {
	Actor       string
	Skill, Wave int32
}
type encounterRecord struct {
	Version int
	State   *EncounterSnapshot
	Once    []encounterStamp
}

// The model owns a value string. It does not retain mutable engine pointers,
// and legacy saves without this extension still use the base fields.
func (s *SquadCarryoverSnapshot) EncodeEncounter() string {
	if s == nil || s.Encounter == nil {
		return ""
	}
	record := encounterRecord{Version: 1, State: s.Encounter}
	for _, k := range s.T216LevelDone {
		if k.scope == 'b' {
			record.Once = append(record.Once, encounterStamp{k.actor, k.skillID, k.wave})
		}
	}
	data, err := json.Marshal(record)
	if err != nil {
		log.Printf("[COMBAT] encode encounter failed: %v", err)
		return ""
	}
	return string(data)
}
func (s *SquadCarryoverSnapshot) DecodeEncounter(raw string) {
	if s == nil {
		return
	}
	s.Encounter = nil
	s.T216LevelDone = nil
	if raw == "" {
		return
	}
	var r encounterRecord
	if json.Unmarshal([]byte(raw), &r) != nil || r.Version != 1 || r.State == nil || r.State.BattleID <= 0 {
		log.Print("[COMBAT] invalid encounter extension; using legacy fields")
		return
	}
	// Never mix a damaged extension with a partially restored squad.
	if len(r.State.Active) > 2 {
		return
	}
	seen := map[int32]bool{}
	for _, a := range r.State.Active {
		if !s.SupportEnabled || seen[a.Kind] || a.ID <= 0 || a.OverviewID <= 0 {
			return
		}
		seen[a.Kind] = true
		switch a.Kind {
		case 2:
			if a.Pos != SupportPosFloating || a.StrikeIn < 1 || a.StrikeIn > supportStrikeInterval {
				return
			}
		case 3:
			if a.Pos != SupportPosAssist || a.Immunity < 0 || a.Immunity > 2 || a.Invincible < 0 || a.Invincible > 2 || a.Invincible+a.Immunity <= 0 {
				return
			}
		default:
			return
		}
	}
	alive := 0
	for pos := int32(1); pos <= 4; pos++ {
		u := s.Units[pos]
		if u == nil || u.IsDead || u.HP <= 0 {
			continue
		}
		alive++
		p, ok := r.State.Players[pos]
		if !ok || u.GUID != p.GUID || u.TableID != p.ID || p.Shield < 0 || p.Backed < 0 || p.Backed > p.Shield {
			return
		}
	}
	if alive == 0 || len(r.State.Players) != alive {
		return
	}
	s.Encounter = r.State
	for _, k := range r.Once {
		s.T216LevelDone = append(s.T216LevelDone, t216StartStampKey{actor: k.Actor, skillID: k.Skill, scope: 'b', wave: k.Wave})
	}
}

// Project the frozen map state before the next encounter advances the clock.
// Devices use guard flags, while used lists only deployed floating supports.
func (s *SquadCarryoverSnapshot) ApplyMapEnergy(entries []*pb.SupportGirlEnergy) {
	if s == nil || !s.SupportEnabled || len(entries) == 0 || entries[0] == nil {
		return
	}
	dst := entries[0]
	pt := max(int32(0), s.SupportPt)
	if s.SupportMax > 0 {
		pt = min(pt, s.SupportMax)
	}
	dst.Energy = proto.Int32(pt)
	dst.Used = nil
	if s.Encounter == nil {
		return
	}
	for _, v := range s.Encounter.Active {
		if v.Kind != 2 || v.Pos != SupportPosFloating || v.ID <= 0 {
			continue
		}
		for _, u := range dst.Girl {
			if u.GetId() == v.ID {
				dst.Used = []int32{v.ID}
				return
			}
		}
	}
}
