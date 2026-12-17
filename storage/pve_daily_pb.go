package storage

// ============================================================================
// t5 日常作战：2005 Pve_S2C 的三段真实计算
//   - climbingTowers    热熔裂缝（SpiregroupData[2] 的 102 层 + 存档进度）
//   - colorTowerGroup   属性塔 / 猫球争霸（SpiregroupData spireType=2 的普通组）
//   - catBallGroup      猫球难题（见 pve_catball.go BuildCatBallGroupPB）
//
// 客户端硬约束（铁律 4 精读结论）：
//   - client_dump/lua/Data/PveDataManager.lua:726-739 GetTowerDisplayData
//     = 已通关层数 + 1 ⇒ Spires 必须按配表顺序、从前往后**连续** clear，
//     一旦出现「中间缺一层」客户端会把进度定格在缺层处。
//   - client_dump/lua/UI/UITower/UITowerCtrl.lua:281-324
//     Towertime()==0 会显示「策划为了测试临时改的不刷新」⇒ Time 必须是未来时间点。
//   - client_dump/lua/Data/PveDataManager.lua:1236-1244 GetServerDefualtTowerIndex
//     取第一个 status==1 的下标作为默认选中层 ⇒ 三色塔 status 语义必须是
//     0=锁定 / 1=当前可挑战 / 2=已通关，且同一组内至多一个 1。
//   - client_dump/lua/Data/PveDataManager.lua:998-1019 ThreeColorTowerChapter
//     找不到组会 logError 并返回 nil，随后 GetThreeColorTowerProgressByGroupId
//     对 nil 取 # ⇒ 崩。因此配表里每个 spireType=2 且 difficulty=1 的组
//     都必须下发。
// ============================================================================

import (
	"log"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/model"
	"server/pb"
)

// 三色塔层状态（真源 client_dump/lua/Data/PveDataManager.lua:1236-1244 与
// client_dump/lua/UI/Misc/UIThreeColorTowerDetailsCtrl.lua:269-375）。
const (
	threeColorStatusLocked    int32 = 0
	threeColorStatusAvailable int32 = 1
	threeColorStatusCleared   int32 = 2
)

// BuildClimbingTowers 组装 2005 的 climbingTowers（热熔裂缝）。
//
// Clear / GetReward 直接来自存档的 ClearFloors / RewardedFloors；
// Display 恒 1（服务端不下发 unDisplayInfo 时，客户端
// ChapterSectionConfigDataManager.CheckIsDisplay 恒 true）。
// Time 来自存档的下一次刷新时间点（见 ensureT5PveLocked，永不为 0）。
func (s *Store) BuildClimbingTowers(uid int32) *pb.ClimbingTowers {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	if s.ensureT5PveLocked(pve, time.Now().Unix()) {
		s.savePlayerLocked(uid)
	}
	cfg := config.GetConfigManager()
	leves := cfg.SpireGroupLeves(config.SpireGroupHeatCrack)
	if len(leves) == 0 {
		log.Printf("[PVE] 2005 climbingTowers: SpiregroupData[%d].leves 为空，退回空列表", config.SpireGroupHeatCrack)
		return &pb.ClimbingTowers{Spires: []*pb.Spire{}, Time: proto.Int32(0)}
	}
	cleared := map[int32]bool{}
	rewarded := map[int32]bool{}
	timeVal := int32(0)
	if pve.Spire != nil {
		cleared = int32Set(pve.Spire.ClearFloors)
		rewarded = int32Set(pve.Spire.RewardedFloors)
		timeVal = int32(pve.Spire.Time)
	}
	spires := make([]*pb.Spire, 0, len(leves))
	for _, id := range leves {
		spires = append(spires, &pb.Spire{
			Id:        proto.Int32(id),
			Clear:     proto.Bool(cleared[id]),
			Display:   proto.Int32(1),
			GetReward: proto.Bool(rewarded[id]),
		})
	}
	return &pb.ClimbingTowers{Spires: spires, Time: proto.Int32(timeVal)}
}

// BuildColorTowerGroup 组装 2005 的 colorTowerGroup（属性塔 / 猫球争霸）。
//
// 只下发 SpiregroupData 里 spireType=2 且 difficulty=1 的普通组
// （1001/1002/1003）。困难组 1101/1102/1006 的 open=0，
// 客户端 CheckThreeColorTowerDifficultOpen 因此返回 false，不下发困难组。
func (s *Store) BuildColorTowerGroup(uid int32) *pb.ColorTowerGroup {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	if s.ensureT5PveLocked(pve, time.Now().Unix()) {
		s.savePlayerLocked(uid)
	}
	cfg := config.GetConfigManager()
	normal, _ := cfg.ThreeColorTowerGroups()
	out := &pb.ColorTowerGroup{ThreeColorTowerGroup: []*pb.ThreeColorTowerGroup{}}
	for _, gid := range normal {
		leves := cfg.SpireGroupLeves(gid)
		if len(leves) == 0 {
			log.Printf("[PVE] 2005 colorTower: SpiregroupData[%d].leves 为空，跳过", gid)
			continue
		}
		group := &pb.ThreeColorTowerGroup{
			Id:              proto.Int32(gid),
			ThreeColorTower: []*pb.ThreeColorTower{},
			Times:           proto.Int32(0),
			RefreshTime:     proto.Int32(0),
		}
		clearedSet := map[int32]bool{}
		if pve.ThreeColorTowers != nil {
			if saved, ok2 := pve.ThreeColorTowers[gid]; ok2 && saved != nil {
				clearedSet = int32Set(saved.ClearFloors)
				group.Times = proto.Int32(saved.Times)
				group.RefreshTime = proto.Int32(int32(saved.RefreshTime))
			}
		}
		// 按配表 leves 顺序遍历，第一个「未通关」层即当前可挑战层，
		// 与客户端 GetServerDefualtTowerIndex（找第一个 status==1）语义一致。
		availableMarked := false
		for _, floorID := range leves {
			if _, ok3 := cfg.GetSpireData(floorID); !ok3 {
				log.Printf("[PVE] 2005 colorTower: SpireData 缺层 %d（组 %d），跳过以免客户端 GetExcelData 取 nil", floorID, gid)
				continue
			}
			status := threeColorStatusLocked
			if clearedSet[floorID] {
				status = threeColorStatusCleared
			} else if !availableMarked {
				status = threeColorStatusAvailable
				availableMarked = true
			}
			group.ThreeColorTower = append(group.ThreeColorTower, &pb.ThreeColorTower{
				Id:     proto.Int32(floorID),
				Status: proto.Int32(status),
			})
		}
		out.ThreeColorTowerGroup = append(out.ThreeColorTowerGroup, group)
	}
	return out
}

// recordSpireClearLocked 在塔层战斗胜利后记账。
//
// 调用点：SettleBattle（2003，enumBattle.spire=5 走这里）。
//   - 热熔裂缝（SpireData.group == SpiregroupData[2]，spireType=1）：
//     登记到 Spire.ClearFloors，推进 CurrentFloor/MaxFloor/MopUpFloor；
//   - 属性塔（spireType=2）：登记到对应 PlayerThreeColorTower.ClearFloors，
//     并扣一次当日次数（floorLimit=3，客户端
//     GetThreeColorRemainTimesByGroupId 直接读 times）。
//
// 非塔关卡（sectionID 不在 SpireData）直接返回 false，零副作用。
func (s *Store) recordSpireClearLocked(pve *model.PlayerPveState, sectionID int32, now int64) bool {
	if pve == nil || sectionID == 0 {
		return false
	}
	cfg := config.GetConfigManager()
	spireCfg, ok := cfg.GetSpireData(sectionID)
	if !ok || spireCfg == nil {
		return false
	}
	grp, ok := cfg.GetSpireGroup(spireCfg.Group)
	if !ok || grp == nil {
		return false
	}
	switch grp.SpireType {
	case config.SpireTypeClimbing:
		if pve.Spire == nil {
			pve.Spire = &model.PlayerSpire{
				ClearFloors:    []int32{},
				RewardedFloors: []int32{},
				DailyResetTime: now,
				Time:           nextMonthlyResetUnix(now),
			}
		}
		pve.Spire.ClearFloors = appendUniqueInt32(pve.Spire.ClearFloors, sectionID)
		pve.Spire.CurrentFloor = maxInt32(pve.Spire.CurrentFloor, spinnerNextFloor(cfg, sectionID, spireCfg))
		pve.Spire.MaxFloor = maxInt32(pve.Spire.MaxFloor, pve.Spire.CurrentFloor)
		pve.Spire.MopUpFloor = maxInt32(pve.Spire.MopUpFloor, pve.Spire.CurrentFloor)
		pve.Spire.UpdatedAt = now
		return true
	case config.SpireTypeThreeColor:
		if pve.ThreeColorTowers == nil {
			pve.ThreeColorTowers = map[int32]*model.PlayerThreeColorTower{}
		}
		tw, ok2 := pve.ThreeColorTowers[grp.ID]
		if !ok2 || tw == nil {
			tw = &model.PlayerThreeColorTower{
				GroupID:     grp.ID,
				ClearFloors: []int32{},
				Times:       threeColorMaxTimes(cfg, grp.ID),
				RefreshTime: nextDailyResetUnix(now),
			}
			pve.ThreeColorTowers[grp.ID] = tw
		}
		tw.ClearFloors = appendUniqueInt32(tw.ClearFloors, sectionID)
		if tw.Times > 0 {
			tw.Times--
		}
		tw.UpdatedAt = now
		return true
	}
	return false
}

// spinnerNextFloor 返回某层的下一层 id（SpireData.unlockId），
// 缺失或指向自身时返回该层 id 本身（进度不倒退）。
func spinnerNextFloor(cfg *config.ConfigManager, floorID int32, spireCfg *config.SpireDataConfig) int32 {
	if spireCfg != nil && spireCfg.UnlockID > 0 && spireCfg.UnlockID != floorID {
		if _, ok := cfg.GetSpireData(spireCfg.UnlockID); ok {
			return spireCfg.UnlockID
		}
	}
	return floorID
}
