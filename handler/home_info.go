package handler

import (
	"log"
	"math"
	"time"

	"google.golang.org/protobuf/proto"

	"server/model"
	"server/pb"
	"server/storage"
)

// ---- 状态播种 ----

// nowSeconds 返回当前 Unix 秒（int32，与 proto 的 int32 时间戳对齐）。
func nowSeconds() int32 { return int32(time.Now().Unix()) }

// ensureHomeSeeded 在首次访问时按配表播种家园状态（调用者须在 WithHomeState 的 fn 内）。
// 兼容不传 uid/player 的既有调用点（如 home_catfactory.go / home_resourceship.go），
// 通过 st.OwnerUID 与 h.store.PlayerLocked(uid) 解析玩家进度以正确评估开放条件。
func (h *HomeHandler) ensureHomeSeeded(st *storage.HomeState) {
	var uid int32
	var p *model.Player
	if st != nil && st.OwnerUID > 0 {
		uid = st.OwnerUID
		if h != nil && h.store != nil {
			p = h.store.PlayerLocked(uid)
		}
	}
	h.ensureHomeSeededForPlayer(uid, st, p)
}

// isCatFactoryOpenConditionMetLocked 依 CatfactorylevelData_Xls[1].openCondition
// 判定玩家是否满足猫球工厂（军备舰）解锁条件（默认 section=16110201，通关主线 2-1）。
// 调用方须持有 store 写锁（WithHomeState 闭包内）。
func (h *HomeHandler) isCatFactoryOpenConditionMetLocked(uid int32, st *storage.HomeState, p *model.Player) bool {
	if h == nil || h.cfg == nil {
		return false
	}
	c, ok := h.cfg.GetCatFactoryLevel(1)
	if !ok || c == nil {
		return true
	}
	cond := c.OpenCondition
	if cond.Section > 0 {
		if uid <= 0 || h.store == nil || !h.store.IsSectionClearedLocked(uid, cond.Section) {
			return false
		}
	}
	if cond.PlayerLevel > 0 {
		if p == nil || p.Level < cond.PlayerLevel {
			return false
		}
	}
	if cond.HomeShipLevel > 0 {
		if st == nil || st.MasterShip.Level < cond.HomeShipLevel {
			return false
		}
	}
	return true
}

// ensureHomeSeededForPlayer 在首次访问时按配表播种家园状态（调用者须在 WithHomeState 的 fn 内）。
//
// 播种真源全部来自客户端的 13 张 Lua 重建表，不发明任何数值：
//   - 猫球工厂：1 级、exp 0、maxLevel=CatfactorylevelData_Xls 最大等级、unlock 按 CatfactorylevelData[1].openCondition（section=16110201 2-1）判定，通关后 14007 自动解锁且不回退已解锁老档；
//   - 资源舰：1 级、gold/diamond 0、maxLevel=ResourceshiplevelData_Xls 最大等级、unlock=true；
//   - 家园舰：按 HomeshiplevelData_Xls[1].defaultOpen 播种（当前表 defaultOpen=1 ⇒ level=1, unlock=true）；
//   - 初始房间与套装：仅播种 HomeshiplevelData_Xls[1].upgraderoomidlist（房间 1 大厅）及其默认套装（70000802），
//     其余房间（2/4/5/3）随母舰升级 14013 / 14010 解锁；已初始化老档保留既有房间与套装，绝不删除；
//   - 远征舰：1 级、exp 0、区域=ExpeditionareaData_Xls 全表（mission 空）。
func (h *HomeHandler) ensureHomeSeededForPlayer(uid int32, st *storage.HomeState, p *model.Player) {
	now := nowSeconds()
	// 老存档自愈：剥离早期全表播种遗留的非入住设施（HomeroomData.type != 1，如 6 号电梯）
	// 及其归属套装（70000811），避免入住详情/选人界面显示未定义键 "home_name_6"。
	storage.PruneNonRoomFacilitiesLocked(st, h.cfg)
	// 老存档补丁：Initialized 已为 true 但 RoomState.Suit 仍是 0（播种逻辑当初
	// 漏填默认套装）。这里按配表把 0 补成 defaultfurnituresuitid 首项，
	// 不动玩家已通过 14015 选过的非零套装。必须在 Initialized 早退之前执行。
	h.repairRoomSuits(st)
	if st.Initialized {
		// 老档/残缺档兼容：若 CatFactory / ResourceShip 尚未按表播种（Level<=0 或 MaxLevel<=0），
		// 幂等补齐默认等级，不覆盖已有进度或已解锁老档状态。
		if st.CatFactory.Level <= 0 || st.CatFactory.MaxLevel <= 0 {
			if st.CatFactory.Level <= 0 {
				st.CatFactory.Level = 1
				if c, ok := h.cfg.GetCatFactoryLevel(1); ok && c.Level > 0 {
					st.CatFactory.Level = c.Level
				}
			}
			if st.CatFactory.MaxLevel <= 0 {
				st.CatFactory.MaxLevel = h.cfg.CatFactoryMaxLevel()
			}
			if !st.CatFactory.Unlock && h.isCatFactoryOpenConditionMetLocked(uid, st, p) {
				st.CatFactory.Unlock = true
			}
		}
		// 通关 2-1（16110201）后自动解锁猫球工厂；解锁瞬间重置 LastReceiveTime 避免计入锁定期间离线产出。
		if uid > 0 && !st.CatFactory.Unlock && h.isCatFactoryOpenConditionMetLocked(uid, st, p) {
			st.CatFactory.Unlock = true
			if st.CatFactory.Exp == 0 {
				st.CatFactory.LastReceiveTime = now
			}
		}
		if st.ResourceShip.Level <= 0 || st.ResourceShip.MaxLevel <= 0 {
			if st.ResourceShip.Level <= 0 {
				st.ResourceShip.Level = 1
				if c, ok := h.cfg.GetResourceShipLevel(1); ok && c.Level > 0 {
					st.ResourceShip.Level = c.Level
				}
			}
			if st.ResourceShip.MaxLevel <= 0 {
				st.ResourceShip.MaxLevel = h.cfg.ResourceShipMaxLevel()
			}
			st.ResourceShip.Unlock = true
		}
		// 幂等修复老存档 LastReceiveTime=0：客户端 ShowCollectionTime(Now - 0) 会显示 99:59:59+，
		// 且 GetCatFactoryExp / GetResourceShipGoldAndDiamond 会基于 0 计算错位差值。
		// 仅修 <=0，绝不改动已有正数时间戳。
		if st.CatFactory.LastReceiveTime <= 0 {
			st.CatFactory.LastReceiveTime = now
		}
		if st.ResourceShip.LastReceiveTime <= 0 {
			st.ResourceShip.LastReceiveTime = now
		}
		// 老档自愈：HomeshiplevelData_Xls[1].defaultOpen == 1 时，补齐 MasterShip.Unlock=true
		// （不改动已有高于 1 级的等级、不伪造房间等级或额外奖励）。
		storage.RepairMasterShipUnlockLocked(st, h.cfg)
		storage.RecalcHomeComfortLocked(st, h.cfg)
		return
	}
	// 家园舰 + 初始房间（先建 MasterShip，便于后续任何依赖 HomeShipLevel 的条件读取正确等级）
	//
	// t8 修正：套装是花钱买到的固定资产，播种只允许「补齐」，不允许「重置」原已有条目。
	carriedSuit := append([]int32(nil), st.MasterShip.FurnishSuit...)
	carriedOwned := append([]int32(nil), st.MasterShip.OwnedFurnishings...)
	carriedRooms := append([]*storage.RoomState(nil), st.MasterShip.Rooms...)
	seedLevel := int32(1)
	seedUnlock := false
	var lv1RoomIDs []int32
	if c, ok := h.cfg.GetHomeShipLevel(1); ok && c != nil {
		if c.Level > 0 {
			seedLevel = c.Level
		}
		seedUnlock = c.DefaultOpen == 1
		lv1RoomIDs = append(lv1RoomIDs, c.Upgraderoomidlist...)
	}
	if len(lv1RoomIDs) == 0 {
		lv1RoomIDs = []int32{1}
	}
	st.MasterShip = storage.MasterShipState{
		Level:            seedLevel,
		Unlock:           seedUnlock,
		FurnishSuit:      carriedSuit,
		OwnedFurnishings: carriedOwned,
		Rooms:            carriedRooms,
	}
	for _, roomID := range lv1RoomIDs {
		if st.FindRoom(roomID) != nil {
			continue
		}
		rc, ok := h.cfg.GetHomeRoom(roomID)
		if !ok || rc == nil {
			continue
		}
		// Suit 必须播种：客户端 HomeFurnitureControl.InitRoom:417 对 data.cursuit 无 nil 守卫。
		room := &storage.RoomState{
			ID:                rc.ID,
			MaxArmorGirlCount: rc.RoomPeople,
		}
		if len(rc.DefaultFurnitureSuitID) > 0 {
			room.Suit = rc.DefaultFurnitureSuitID[0]
		}
		st.MasterShip.Rooms = append(st.MasterShip.Rooms, room)
	}
	st.SortRoomsByID()
	// 仅登记当前已开放房间的默认套装（Lv.1 仅大厅 70000802），绝不预送未开放房间或商店套装 70000810。
	seen := make(map[int32]bool, 4+len(carriedSuit))
	for _, sid := range carriedSuit {
		if sid > 0 {
			seen[sid] = true
		}
	}
	for _, room := range st.MasterShip.Rooms {
		if room == nil || room.Suit <= 0 || seen[room.Suit] {
			continue
		}
		seen[room.Suit] = true
		st.MasterShip.FurnishSuit = append(st.MasterShip.FurnishSuit, room.Suit)
	}
	// 猫球工厂：依 CatfactorylevelData[1].openCondition（section=16110201，通关 2-1）判定解锁。
	catUnlock := h.isCatFactoryOpenConditionMetLocked(uid, st, p)
	st.CatFactory = storage.CatFactoryState{
		Level:           1,
		LastReceiveTime: now,
		MaxLevel:        h.cfg.CatFactoryMaxLevel(),
		Unlock:          catUnlock,
	}
	if c, ok := h.cfg.GetCatFactoryLevel(1); ok && c.Level > 0 {
		st.CatFactory.Level = c.Level
	}
	// 资源舰
	st.ResourceShip = storage.ResourceShipState{
		Level:           1,
		LastReceiveTime: now,
		MaxLevel:        h.cfg.ResourceShipMaxLevel(),
		Unlock:          true,
	}
	if c, ok := h.cfg.GetResourceShipLevel(1); ok && c.Level > 0 {
		st.ResourceShip.Level = c.Level
	}
	// 远征舰：幂等补全，不覆盖未初始化/迁移存档上既有的 Area / Mission / Exp。
	if st.ExpeditionShip.Level <= 0 {
		st.ExpeditionShip.Level = 1
	}
	if len(st.ExpeditionShip.Area) == 0 {
		for _, ac := range h.cfg.ExpeditionAreas() {
			if ac == nil {
				continue
			}
			st.ExpeditionShip.Area = append(st.ExpeditionShip.Area, &storage.ExpeditionAreaState{
				AreaID: ac.ID,
			})
		}
	}
	st.Initialized = true
	storage.RecalcHomeComfortLocked(st, h.cfg)
}

// repairRoomSuits 把历史上漏播种的 RoomState.Suit（0）补齐为配表默认套装。
//
// 为什么需要：播种逻辑早期只写 ID/MaxArmorGirlCount，导致 14007 下发
// RoomInfo.suit=0；客户端 HomeFurnitureControl.InitRoom:417-420 用
// FurnituresuitsData_Xls.GetExcelData(0) 得到 nil 后直接 #suitdata.pointdefaultId
// ⇒ 「attempt to index local 'suitdata' (a nil value)」，点母舰卡 90%（00:09:37 实测）。
// 幂等：只补 0，玩家经 14015 选过的非零套装原样保留。
func (h *HomeHandler) repairRoomSuits(st *storage.HomeState) {
	if h == nil || h.cfg == nil || st == nil {
		return
	}
	for _, room := range st.MasterShip.Rooms {
		if room == nil || room.Suit != 0 {
			continue
		}
		rc, ok := h.cfg.GetHomeRoom(room.ID)
		if !ok || rc == nil || len(rc.DefaultFurnitureSuitID) == 0 {
			continue
		}
		if _, ok := h.cfg.GetFurnitureSuit(rc.DefaultFurnitureSuitID[0]); !ok {
			continue
		}
		room.Suit = rc.DefaultFurnitureSuitID[0]
		log.Printf("[HOME] uid-room %d 补播种默认套装 suit=%d", room.ID, room.Suit)
	}
	// t11：老存档修复已拥有套装（seed 时 furnishSuit 为 null 的存档）：
	// 把各房间当前（已修复非零）套装并入拥有列表，14015 归属校验才能通过。
	have := make(map[int32]bool, len(st.MasterShip.FurnishSuit)+8)
	for _, id := range st.MasterShip.FurnishSuit {
		have[id] = true
	}
	for _, room := range st.MasterShip.Rooms {
		if room == nil || room.Suit <= 0 || have[room.Suit] {
			continue
		}
		if rc, ok := h.cfg.GetHomeRoom(room.ID); ok && rc != nil && rc.Type != 1 {
			continue
		}
		have[room.Suit] = true
		st.MasterShip.FurnishSuit = append(st.MasterShip.FurnishSuit, room.Suit)
	}
}

// ---- 线格式转换 ----

func catWire(s *storage.CatFactoryState) *pb.CatFactoryInfoWire {
	if s == nil {
		return &pb.CatFactoryInfoWire{}
	}
	return &pb.CatFactoryInfoWire{
		Level: s.Level, LastReceiveTime: s.LastReceiveTime, State: s.State,
		UpgradeStartTime: s.UpgradeStartTime, UpgradeEndTime: s.UpgradeEndTime,
		Exp: s.Exp, MaxLevel: s.MaxLevel, Unlock: s.Unlock,
	}
}

func shipWire(s *storage.ResourceShipState) *pb.ResourceShipInfoWire {
	if s == nil {
		return &pb.ResourceShipInfoWire{}
	}
	return &pb.ResourceShipInfoWire{
		Level: s.Level, LastReceiveTime: s.LastReceiveTime, State: s.State,
		UpgradeStartTime: s.UpgradeStartTime, UpgradeEndTime: s.UpgradeEndTime,
		Gold: s.Gold, Diamond: s.Diamond, MaxLevel: s.MaxLevel, Unlock: s.Unlock,
	}
}

func roomWire(r *storage.RoomState) *pb.RoomInfoWire {
	if r == nil {
		return &pb.RoomInfoWire{}
	}
	return &pb.RoomInfoWire{
		ID: r.ID, ArmorGirl: append([]int32(nil), r.ArmorGirl...),
		MaxArmorGirlCount: r.MaxArmorGirlCount, Suit: r.Suit,
	}
}

func masterWire(m *storage.MasterShipState) *pb.MasterShipWire {
	if m == nil {
		return &pb.MasterShipWire{}
	}
	out := &pb.MasterShipWire{
		Level: m.Level, Unlock: m.Unlock, Conformable: m.Conformable,
		FurnishSuit:      append([]int32(nil), m.FurnishSuit...),
		TriggeredEventID: append([]int32(nil), m.TriggeredEventID...),
		Rooms:            make([]*pb.RoomInfoWire, 0, len(m.Rooms)),
	}
	for _, r := range m.Rooms {
		out.Rooms = append(out.Rooms, roomWire(r))
	}
	return out
}

func missionWire(m *storage.ExpeditionMissionState) *pb.ExpeditionMissionWire {
	if m == nil {
		return nil
	}
	w := &pb.ExpeditionMissionWire{
		MissionID: m.MissionID, CompleteTime: m.CompleteTime,
		Bonus: m.Bonus, SlotID: m.SlotID,
	}
	if m.Team != nil {
		w.Team = &pb.ExpeditionTeamWire{
			Slot: m.Team.Slot, ArmorGirlID: append([]int32(nil), m.Team.ArmorGirlID...),
			LeaderID: m.Team.LeaderID,
		}
	}
	return w
}

func expeditionShipWire(s *storage.ExpeditionShipState) *pb.ExpeditionShipInfoWire {
	if s == nil {
		return &pb.ExpeditionShipInfoWire{}
	}
	out := &pb.ExpeditionShipInfoWire{
		Level: s.Level, Exp: s.Exp,
		Area: make([]*pb.ExpeditionAreaWire, 0, len(s.Area)),
	}
	for _, a := range s.Area {
		if a == nil {
			continue
		}
		aw := &pb.ExpeditionAreaWire{
			AreaID:          a.AreaID,
			FinishedMission: append([]int32(nil), a.FinishedMission...),
			Mission:         make([]*pb.ExpeditionMissionWire, 0, len(a.Mission)),
		}
		for _, m := range a.Mission {
			if mw := missionWire(m); mw != nil {
				aw.Mission = append(aw.Mission, mw)
			}
		}
		out.Area = append(out.Area, aw)
	}
	return out
}

// homeInfoWire 组装 HOMEINFO 四子块（全非 nil，客户端无 nil 守卫）。
func homeInfoWire(st *storage.HomeState) *pb.HomeInfoWire {
	if st == nil {
		st = &storage.HomeState{}
	}
	return &pb.HomeInfoWire{
		CatFactoryInfo:     catWire(&st.CatFactory),
		ResourceShipInfo:   shipWire(&st.ResourceShip),
		MasterShip:         masterWire(&st.MasterShip),
		ExpeditionShipInfo: expeditionShipWire(&st.ExpeditionShip),
	}
}

// homeInfoWireAt 按 now 计算两舰实时累积视图并组装 HOMEINFO 四子块（只读不改库）。
//
// 客户端 HomeCatFactoryDataManager.GetCatFactoryExp / GetResourceShipGoldAndDiamond
// 以及 HomeDataManager.IsCatFactoryCanReceive / IsCatFactoryFull 与 UIHomeMainCtrl
// 均依赖 14007 下发的 exp / gold / diamond 已包含自 lastReceiveTime 至 now 的整周期产出，
// 同时保留原 lastReceiveTime，使客户端实时倒计时与储存时长零偏差。
func (h *HomeHandler) homeInfoWireAt(st *storage.HomeState, now int32) *pb.HomeInfoWire {
	if st == nil {
		st = &storage.HomeState{}
	}
	return &pb.HomeInfoWire{
		CatFactoryInfo:     h.catWireAt(&st.CatFactory, now),
		ResourceShipInfo:   h.shipWireAt(&st.ResourceShip, now),
		MasterShip:         masterWire(&st.MasterShip),
		ExpeditionShipInfo: expeditionShipWire(&st.ExpeditionShip),
	}
}

// homeFullTime 按当前存量与配表速率计算达到存储上限的 Unix 时间戳（秒）。
// 配表关闭（rate<=0/interval<=0/limit<=0）返回 math.MaxInt32（与客户端 RefReshDataManager INT_MAX 对齐）。
func homeFullTime(cur, limit, rate, interval, remSec, now int32) int32 {
	if limit <= 0 || rate <= 0 || interval <= 0 {
		return math.MaxInt32
	}
	if cur >= limit {
		return now
	}
	need := int64(limit - cur)
	cycles := (need + int64(rate) - 1) / int64(rate)
	remainSec := cycles*int64(interval) - int64(remSec)
	if remainSec < 0 {
		remainSec = 0
	}
	ts := int64(now) + remainSec
	if ts > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(ts)
}

// BuildHomeModuleRefreshInfo 组装 10112 ModuleRefreshPush 所需的家园与远征红点刷新时间。
//
// 口径来自客户端 RefReshDataManager.lua:71-131 & UIHomeMainCtrl.lua:289,335 & UIMainCtrl.lua:796-822：
//   - type=RESOURCE_SHIP(2): moduleId=1 金币满仓时间、2 钻石满仓时间（停产为 INT_MAX）、3 猫球满仓时间；
//   - type=EXPEDITION_SHIP(3): moduleId=missionId, refreshTime=completeTime（仅在途未结算远征）。
func (h *HomeHandler) BuildHomeModuleRefreshInfo(uid int32, includeExpeditions bool) []*pb.ModuleRefreshInfo {
	if h == nil || h.store == nil || h.cfg == nil {
		return nil
	}
	st, ok := h.store.HomeStateFor(uid)
	if !ok || st == nil || !st.Initialized {
		return nil
	}
	now := nowSeconds()
	goldFull := int32(math.MaxInt32)
	diamondFull := int32(math.MaxInt32)
	catFull := int32(math.MaxInt32)

	if st.ResourceShip.Unlock {
		if shipCfg, sok := h.cfg.GetResourceShipLevel(st.ResourceShip.Level); sok && shipCfg != nil {
			curGold, curDiamond, remSec, _ := h.accrueResourceShip(&st.ResourceShip, now)
			for _, genID := range shipCfg.GenerateStatement {
				gen, gok := h.cfg.GetGenerator(genID)
				if !gok || gen == nil || gen.Interval <= 0 || gen.Count <= 0 {
					continue
				}
				switch gen.ItemID {
				case pb.CoinGold:
					goldFull = homeFullTime(curGold, gen.Limit, gen.Count, gen.Interval, remSec, now)
				case pb.CoinDiamond:
					diamondFull = homeFullTime(curDiamond, gen.Limit, gen.Count, gen.Interval, remSec, now)
				}
			}
		}
	}
	if st.CatFactory.Unlock {
		if catCfg, cok := h.cfg.GetCatFactoryLevel(st.CatFactory.Level); cok && catCfg != nil {
			curExp, _, remSec, _ := h.accrueCatFactory(&st.CatFactory, now)
			catFull = homeFullTime(curExp, catCfg.GenerateExpLimit, catCfg.PerTimesExp, catCfg.PerTimes, remSec, now)
		}
	}

	resType := int32(pb.ModuleRefreshType_ModuleRefreshType_RESOURCE_SHIP)
	list := []*pb.ModuleRefreshInfo{
		{Type: proto.Int32(resType), ModuleId: proto.Int32(1), RefreshTime: proto.Int32(goldFull)},
		{Type: proto.Int32(resType), ModuleId: proto.Int32(2), RefreshTime: proto.Int32(diamondFull)},
		{Type: proto.Int32(resType), ModuleId: proto.Int32(3), RefreshTime: proto.Int32(catFull)},
	}
	if includeExpeditions {
		expType := int32(pb.ModuleRefreshType_ModuleRefreshType_EXPEDITION_SHIP)
		for _, area := range st.ExpeditionShip.Area {
			if area == nil {
				continue
			}
			for _, m := range area.Mission {
				if m == nil || m.Settled || m.MissionID <= 0 || m.CompleteTime <= 0 {
					continue
				}
				list = append(list, &pb.ModuleRefreshInfo{
					Type:        proto.Int32(expType),
					ModuleId:    proto.Int32(m.MissionID),
					RefreshTime: proto.Int32(m.CompleteTime),
				})
			}
		}
	}
	return list
}

// BuildHomeModuleRefreshPush 编码 10112 ModuleRefreshPush 载荷。
func (h *HomeHandler) BuildHomeModuleRefreshPush(uid int32, includeExpeditions bool) []byte {
	infos := h.BuildHomeModuleRefreshInfo(uid, includeExpeditions)
	if len(infos) == 0 {
		return nil
	}
	raw, err := proto.Marshal(&pb.ModuleRefreshPush{RefreshInfo: infos})
	if err != nil {
		return nil
	}
	return raw
}

// ---- 14007 全族 bootstrap ----

// HandleGetHomeInfo 14007 GetHomeInfo{} → GetHomeInfo_S2C{errorCode, homeInfo}。
//
// 这是家园族唯一的全量入口，也是所有 ACK-only 协议（14002/14009/14010/14011）
// 数据一致性依赖的「重拉」通道（验收 C）。
func (h *HomeHandler) HandleGetHomeInfo(uid int32) []byte {
	if h.store == nil {
		return pb.MarshalGetHomeInfoRsp(int32(pb.Err_Success), homeInfoWire(nil))
	}
	st, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeededForPlayer(uid, st, p)
		if pruned := h.store.PruneMissingRoomArmorGirlsLocked(uid, st); pruned > 0 {
			log.Printf("[HOME] 14007 uid=%d 自动清理失效房间战姬引用 %d 条（防卡 90%%）", uid, pruned)
		}
		return nil
	})
	if err != nil {
		log.Printf("[HOME] 14007 uid=%d 无存档: %v", uid, err)
		return pb.MarshalGetHomeInfoRsp(int32(pb.Err_TokenError), homeInfoWire(nil))
	}
	now := nowSeconds()
	return pb.MarshalGetHomeInfoRsp(int32(pb.Err_Success), h.homeInfoWireAt(st, now))
}

// proto32 返回 *int32（pb.Reward 的字段都是指针，proto2 required）。
func proto32(v int32) *int32 { return &v }
