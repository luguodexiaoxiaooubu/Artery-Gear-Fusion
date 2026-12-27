package combat

import (
	"server/pb"
	"sort"
)

// Both fight-list validation and the final display check use Lua's stage order.
func roundPlaybackOrder(roundBag *pb.CombatRoundDataBag) []int {
	if len(roundBag.GetFightlist()) == 0 {
		return nil
	}
	n := len(roundBag.Fightlist)
	order := make([]int, 0, n)
	for i := 1; i < n; i++ {
		if st := roundBag.Fightlist[i]; st != nil && st.GetStageparam() == 6 {
			order = append(order, i)
		}
	}
	order = append(order, 0)
	rest := make([]int, 0, n-1)
	for i := 1; i < n; i++ {
		if st := roundBag.Fightlist[i]; st != nil && st.GetStageparam() != 6 {
			rest = append(rest, i)
		}
	}
	sort.SliceStable(rest, func(a, b int) bool {
		ra := stagePlaybackRank(roundBag.Fightlist[rest[a]].GetStageparam())
		rb := stagePlaybackRank(roundBag.Fightlist[rest[b]].GetStageparam())
		if ra != rb {
			return ra < rb
		}
		return rest[a] < rest[b]
	})
	order = append(order, rest...)
	return order
}

type roundVitalSnapshot struct {
	battle, wave, round int32
	session             string
	actor               *CombatFighter
	units               []roundVital
}
type roundVital struct {
	fighter    *CombatFighter
	hp, shield int32
}

func (e *CombatEngine) captureRoundVitalsLocked() {
	s := roundVitalSnapshot{battle: e.BattleID, wave: e.Wave, round: e.Round, session: e.SessionID, actor: e.CurrentActor, units: make([]roundVital, 0, 8)}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			if f := team[pos]; f != nil && !f.IsDead {
				s.units = append(s.units, roundVital{f, f.HP, f.Shield})
			}
		}
	}
	e.roundVitals = s
}

// Fill only gaps left after animation playback. Never rewrite a hit, a
// displayed damage/heal number, or a replacement unit's authoritative patch.
func (e *CombatEngine) reconcileRoundVitalsLocked(bag *pb.CombatRoundDataBag) {
	start := &e.roundVitals
	if bag == nil || len(start.units) == 0 || start.actor != e.CurrentActor || start.session != e.SessionID || start.battle != e.BattleID || start.wave != e.Wave || start.round != e.Round {
		return
	}
	shown := make(map[pushUnitKey]roundVital, len(start.units))
	for _, v := range start.units {
		f := v.fighter
		shown[pushUnitKey{string(f.Side), f.Position}] = v
	}
	apply := func(effects []*pb.BuffEffectDatabag) {
		for _, ef := range effects {
			k := pushUnitKey{ef.GetSide(), ef.GetPos()}
			v, ok := shown[k]
			if !ok {
				continue
			}
			if ef.GetBuffeffectid() == PseudoBuffEffectShield {
				v.shield = int32(ef.GetParameter1())
			} else if hp, _ := buffEffectHPMutationKind(ef.GetBuffeffectid()); hp {
				v.hp, v.shield = int32(ef.GetParameter2()), int32(ef.GetParameter3())
			} else {
				continue
			}
			shown[k] = v
		}
	}
	for _, i := range roundPlaybackOrder(bag) {
		st := bag.Fightlist[i]
		apply(st.GetPrebe())
		for _, hit := range st.GetTargetlist() {
			k := pushUnitKey{hit.GetNumSide(), hit.GetPosIndex()}
			if v, ok := shown[k]; ok {
				v.hp, v.shield = hit.GetFinalHp(), hit.GetFinalShield()
				shown[k] = v
			}
		}
		for _, u := range st.GetAlivelist() {
			delete(shown, pushUnitKey{u.GetSide(), u.GetPos()})
		}
		apply(st.GetPostbe())
		for _, u := range st.GetDeathlist() {
			delete(shown, pushUnitKey{u.GetSide(), u.GetPos()})
		}
	}
	apply(bag.GetRoundendbe())
	for _, u := range bag.GetDeathlist() {
		delete(shown, pushUnitKey{u.GetSide(), u.GetPos()})
	}
	for _, u := range bag.GetPatchlist() {
		delete(shown, pushUnitKey{u.GetSide(), u.GetPos()})
	}
	// Stable roster order also keeps replay bytes deterministic.
	for _, s := range start.units {
		f := s.fighter
		k := pushUnitKey{string(f.Side), f.Position}
		v, ok := shown[k]
		if !ok || f.IsDead || f.HP <= 0 || e.fighterBySidePosLocked(f.Side, f.Position) != f || v.hp == f.HP && v.shield == f.Shield {
			continue
		}
		w := buffEffectWire{Side: k.side, Pos: k.pos, EffectID: PseudoBuffEffectShield, Param1: float32(f.Shield)}
		if v.hp != f.HP {
			w.EffectID = genericSilentHPSyncBuffEffectID
			w.Param1, w.Param2, w.Param3 = 0, float32(f.HP), float32(f.Shield)
		}
		bag.Roundendbe = append(bag.Roundendbe, w.message())
	}
}
