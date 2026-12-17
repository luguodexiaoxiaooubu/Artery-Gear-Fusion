package storage

import (
	"fmt"
	"time"

	"server/game"
	"server/model"
)

// GetPlayerSupportGirls returns the support AG inventory of a player.
//
// 返回值是 SupportagData_Xls 主键语义（不是 GUID），showId 取自
// SupportagData_Xls.showAG，必须命中 ShowagData_Xls，客户端才能解析 showAgXls。
func (s *Store) GetPlayerSupportGirls(uid int32) []*model.SupportGirl {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playerSupportGirls[uid]
}

// GetPlayerFormations returns formations of a player
func (s *Store) GetPlayerFormations(uid int32) []*model.Formation {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playerFormations[uid]
}

func cloneFormationDeep(f *model.Formation) *model.Formation {
	if f == nil {
		return nil
	}
	cp := *f
	if f.Slots != nil {
		slots := make([]*model.FormationSlot, 0, len(f.Slots))
		for _, sl := range f.Slots {
			if sl == nil {
				continue
			}
			scp := *sl
			slots = append(slots, &scp)
		}
		cp.Slots = slots
	}
	if f.Assist != nil {
		assist := make([]int32, len(f.Assist))
		copy(assist, f.Assist)
		cp.Assist = assist
	}
	return &cp
}

// SnapshotPlayerFormations returns a deep-copied snapshot of a player's formations under s.mu.RLock().
func (s *Store) SnapshotPlayerFormations(uid int32) []*model.Formation {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.playerFormations[uid]
	if list == nil {
		return nil
	}
	out := make([]*model.Formation, 0, len(list))
	for _, f := range list {
		if f == nil {
			continue
		}
		out = append(out, cloneFormationDeep(f))
	}
	return out
}

// SnapshotSquadDataSource returns a game.SquadDataSource wrapper backed by s whose
// reads return deep-copied snapshots under s.mu.RLock() without ever acquiring LockUID.
func (s *Store) SnapshotSquadDataSource() game.SquadDataSource {
	if s == nil {
		return nil
	}
	return snapshotSquadDataSource{s: s}
}

type snapshotSquadDataSource struct {
	s *Store
}

func (d snapshotSquadDataSource) GetPlayer(uid int32) (*model.Player, bool) {
	return d.s.SnapshotPlayer(uid)
}

func (d snapshotSquadDataSource) GetPlayerArmorGirls(uid int32) []*model.ArmorGirl {
	return d.s.SnapshotPlayerArmorGirls(uid)
}

func (d snapshotSquadDataSource) GetPlayerFormations(uid int32) []*model.Formation {
	return d.s.SnapshotPlayerFormations(uid)
}

func (d snapshotSquadDataSource) GetPlayerEquips(uid int32) []*model.PlayerEquip {
	return d.s.SnapshotPlayerEquips(uid)
}

func (d snapshotSquadDataSource) WornEquipIDs(uid, agGUID int32) []int32 {
	return d.s.WornEquipIDs(uid, agGUID)
}

func (d snapshotSquadDataSource) GetPlayerSuperCatBall(uid, id int32) (*model.SuperCatBall, bool) {
	return d.s.GetPlayerSuperCatBall(uid, id)
}

func (d snapshotSquadDataSource) GetArmorGirlWeapon(uid, agGUID int32) (*model.ArmorGirlWeapon, bool) {
	return d.s.GetArmorGirlWeapon(uid, agGUID)
}

func (d snapshotSquadDataSource) GetSupportAuto(uid int32) (int32, int32) {
	return d.s.GetSupportAuto(uid)
}

// GetPlayerDIYGroups returns DIY groups of a player
func (s *Store) GetPlayerDIYGroups(uid int32) []*model.DIYGroup {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.playerDIYGroups[uid]
}

// AddPlayerFormation 追加一个编队（测试/后续编队编辑复用）。
func (s *Store) AddPlayerFormation(uid int32, f *model.Formation) {
	if f == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playerFormations[uid] = append(s.playerFormations[uid], f)
	s.savePlayerLocked(uid)
}

// SetDefaultFormation sets the player's active default formation squadId
func (s *Store) SetDefaultFormation(uid int32, squadID int32) error {
	if squadID <= 0 {
		return fmt.Errorf("invalid default formation squadID %d", squadID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p, ok := s.players[uid]
	if !ok || p == nil {
		return fmt.Errorf("player %d not found", uid)
	}
	p.DefaultFormation = squadID
	p.UpdatedAt = time.Now().Unix()
	s.savePlayerLocked(uid)
	return nil
}

// AddPlayerDIYGroup 追加一个主界面看板配置（测试/后续编辑复用）。
func (s *Store) AddPlayerDIYGroup(uid int32, g *model.DIYGroup) {
	if g == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.playerDIYGroups[uid] = append(s.playerDIYGroups[uid], g)
	s.savePlayerLocked(uid)
}
