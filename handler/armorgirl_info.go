package handler

import (
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// buildPlayerArmorGirlAttrDeps gathers the canonical AttrDeps for one player-owned ArmorGirl:
// worn equips, player equip bag, worn SuperCatBall, exclusive weapon bonus, and home room.
// Centralizing this prevents single call sites from dropping SuperCatBall / ExclusiveWeapon / HomeRoomID.
func buildPlayerArmorGirlAttrDeps(store *storage.Store, uid int32, ag *model.ArmorGirl) game.AttrDeps {
	if store == nil || uid <= 0 || ag == nil {
		return game.AttrDeps{}
	}
	wornWeapon, _ := store.GetArmorGirlWeapon(uid, ag.GUID)
	var inPVP int32
	if store.IsArmorGirlInPVPDefend(uid, ag.GUID) {
		inPVP = 1
	}
	return game.AttrDeps{
		WornEquipIDs:    store.WornEquipIDs(uid, ag.GUID),
		PlayerEquips:    store.SnapshotPlayerEquips(uid),
		SuperCatBall:    store.GetSuperCatBallByAgID(uid, ag.GUID),
		ExclusiveWeapon: game.WeaponPanelBonus(ag.TableID, wornWeapon),
		HomeRoomID:      store.ArmorGirlHomeRoomID(uid, ag.GUID),
		InPVP:           inPVP,
	}
}

// buildPlayerArmorGirlInfo builds the canonical pb.ArmorGirlInfo for an ArmorGirl snapshot
// using the full store dependency set (equips, supercat ball, exclusive weapon, home room).
func buildPlayerArmorGirlInfo(store *storage.Store, uid int32, ag *model.ArmorGirl) *pb.ArmorGirlInfo {
	if ag == nil {
		return nil
	}
	return game.BuildArmorGirlInfo(ag, buildPlayerArmorGirlAttrDeps(store, uid, ag))
}

// armorGirlBatchDeps snapshots player-level equip/weapon/catball/room tables once for
// batch loops (login, expedition, RTA, gacha) to avoid N+1 store reads and O(A*E)
// equip scans while keeping the exact same AttrDeps fields as buildPlayerArmorGirlInfo.
type armorGirlBatchDeps struct {
	equips        []*model.PlayerEquip
	equipByID     map[int32]*model.PlayerEquip
	wornIDsByAG   map[int32][]int32
	equipsIndexed bool
	weaponsByAG   map[int32]*model.ArmorGirlWeapon
	superCatByAG  map[int32]*model.SuperCatBall
	homeRoomByAG  map[int32]int32
	inPVPByAG     map[int32]bool
}

var emptyWornEquipIDs = []int32{}

func indexBatchEquips(equips []*model.PlayerEquip) (map[int32]*model.PlayerEquip, map[int32][]int32) {
	if len(equips) == 0 {
		return nil, nil
	}
	equipByID := make(map[int32]*model.PlayerEquip, len(equips))
	wornTotal := 0
	for _, e := range equips {
		if e == nil || e.ID == 0 {
			continue
		}
		equipByID[e.ID] = e
		if e.AgID != 0 {
			wornTotal++
		}
	}
	if wornTotal == 0 {
		return equipByID, nil
	}
	estAG := wornTotal/6 + 4
	wornIDsByAG := make(map[int32][]int32, estAG)
	// Pack per-AG worn equip lists (normally <=6 slots) into contiguous 6-slot chunks
	// with strict 3-index cap to avoid hundreds of tiny slice allocations on login.
	slab := make([]int32, 0, estAG*6)
	for _, e := range equips {
		if e == nil || e.ID == 0 || e.AgID == 0 {
			continue
		}
		s, ok := wornIDsByAG[e.AgID]
		if !ok {
			if cap(slab)-len(slab) < 6 {
				slab = make([]int32, 0, 64*6)
			}
			base := len(slab)
			slab = slab[:base+6]
			s = slab[base : base : base+6]
		}
		wornIDsByAG[e.AgID] = append(s, e.ID)
	}
	return equipByID, wornIDsByAG
}

// snapshotArmorGirlBatchDeps captures all auxiliary ArmorGirl panel dependencies for uid.
// If preloadedEquips is non-nil, it is reused verbatim (preserving TOCTOU snapshot parity).
// Callers must NOT hold store's write lock when calling this helper.
func snapshotArmorGirlBatchDeps(store *storage.Store, uid int32, preloadedEquips []*model.PlayerEquip) armorGirlBatchDeps {
	out := armorGirlBatchDeps{
		equips: preloadedEquips,
	}
	if store == nil || uid <= 0 {
		if len(out.equips) > 0 {
			out.equipByID, out.wornIDsByAG = indexBatchEquips(out.equips)
		}
		out.equipsIndexed = true
		return out
	}
	if out.equips == nil {
		out.equips = store.SnapshotPlayerEquips(uid)
	}
	if len(out.equips) > 0 {
		out.equipByID, out.wornIDsByAG = indexBatchEquips(out.equips)
	}
	out.equipsIndexed = true
	if weapons := store.GetPlayerArmorGirlWeapons(uid); len(weapons) > 0 {
		out.weaponsByAG = make(map[int32]*model.ArmorGirlWeapon, len(weapons))
		for _, w := range weapons {
			if w != nil {
				out.weaponsByAG[w.ID] = w
			}
		}
	}
	if balls := store.GetPlayerSuperCatBalls(uid); len(balls) > 0 {
		out.superCatByAG = make(map[int32]*model.SuperCatBall, len(balls))
		for _, scb := range balls {
			if scb != nil && scb.AgID > 0 {
				out.superCatByAG[scb.AgID] = scb
			}
		}
	}
	out.homeRoomByAG = store.ArmorGirlHomeRoomMap(uid)
	out.inPVPByAG = store.ArmorGirlInPVPMap(uid)
	return out
}

func (d *armorGirlBatchDeps) wornEquipIDs(agGUID int32) []int32 {
	if d == nil || agGUID == 0 {
		return emptyWornEquipIDs
	}
	if d.equipsIndexed {
		if ids := d.wornIDsByAG[agGUID]; len(ids) > 0 {
			return ids
		}
		return emptyWornEquipIDs
	}
	return storage.WornEquipIDsFrom(d.equips, agGUID)
}

func (d *armorGirlBatchDeps) buildInfo(ag *model.ArmorGirl) *pb.ArmorGirlInfo {
	if ag == nil {
		return nil
	}
	return d.buildInfoWithWorn(ag, d.wornEquipIDs(ag.GUID))
}

func (d *armorGirlBatchDeps) buildInfoWithWorn(ag *model.ArmorGirl, wornEquipIDs []int32) *pb.ArmorGirlInfo {
	if ag == nil {
		return nil
	}
	var scb *model.SuperCatBall
	if d.superCatByAG != nil {
		scb = d.superCatByAG[ag.GUID]
	}
	var weapon *model.ArmorGirlWeapon
	if d.weaponsByAG != nil {
		weapon = d.weaponsByAG[ag.GUID]
	}
	var homeRoomID int32
	if d.homeRoomByAG != nil {
		homeRoomID = d.homeRoomByAG[ag.GUID]
	}
	var inPVP int32
	if d.inPVPByAG != nil && d.inPVPByAG[ag.GUID] {
		inPVP = 1
	}
	return game.BuildArmorGirlInfo(ag, game.AttrDeps{
		WornEquipIDs:    wornEquipIDs,
		PlayerEquips:    d.equips,
		EquipByID:       d.equipByID,
		SuperCatBall:    scb,
		ExclusiveWeapon: game.WeaponPanelBonus(ag.TableID, weapon),
		HomeRoomID:      homeRoomID,
		InPVP:           inPVP,
	})
}
