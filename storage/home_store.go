package storage

// 家园族（t101）：14001-14021 的服务端权威状态。
//
// 真源：client_dump/protos/Home.proto 的四个状态块（CATFACTORYINFO /
// RESOURCESHIPINFO / ROOMINFO / MASTERSHIP / EXPEDITIONSHIPINFO）。
// 客户端 client_dump/lua/Data/HomeDataManager.lua 全程无 nil 守卫
// （InitData:231-289、UpdateCatFactoryInfo:1775-1790、UpdateResourceShipInfo:1793-1810），
// 故这些结构在服务端以值类型保存在 map 里，读写永远返回非 nil。
//
// 持久化：老快照无 home_states 键 → 空 map，首次访问 14007 时惰性播种（向后兼容）。

import (
	"errors"
	mathrand "math/rand"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// ErrHomePlayerNotFound 表示家园写入的目标 uid 不存在。
var ErrHomePlayerNotFound = errors.New("home: player not found")

// CatFactoryState 是 CATFACTORYINFO 的服务端真值（8 字段全量）。
type CatFactoryState struct {
	Level            int32 `json:"level"`
	LastReceiveTime  int32 `json:"last_receive_time"`
	State            int32 `json:"state"`
	UpgradeStartTime int32 `json:"upgrade_start_time"`
	UpgradeEndTime   int32 `json:"upgrade_end_time"`
	Exp              int32 `json:"exp"`
	MaxLevel         int32 `json:"max_level"`
	Unlock           bool  `json:"unlock"`
}

// ResourceShipState 是 RESOURCESHIPINFO 的服务端真值（9 字段全量）。
type ResourceShipState struct {
	Level            int32 `json:"level"`
	LastReceiveTime  int32 `json:"last_receive_time"`
	State            int32 `json:"state"`
	UpgradeStartTime int32 `json:"upgrade_start_time"`
	UpgradeEndTime   int32 `json:"upgrade_end_time"`
	Gold             int32 `json:"gold"`
	Diamond          int32 `json:"diamond"`
	MaxLevel         int32 `json:"max_level"`
	Unlock           bool  `json:"unlock"`
}

// RoomState 是 ROOMINFO 的服务端真值。
type RoomState struct {
	ID                int32   `json:"id"`
	ArmorGirl         []int32 `json:"armor_girl"`
	MaxArmorGirlCount int32   `json:"max_armor_girl_count"`
	Suit              int32   `json:"suit"`
}

// MasterShipState 是 MASTERSHIP 的服务端真值（含全部房间）。
type MasterShipState struct {
	Level            int32        `json:"level"`
	Unlock           bool         `json:"unlock"`
	Conformable      int32        `json:"conformable"`
	FurnishSuit      []int32      `json:"furnish_suit"`
	OwnedFurnishings []int32      `json:"owned_furnishings,omitempty"`
	TriggeredEventID []int32      `json:"triggered_event_id"`
	Rooms            []*RoomState `json:"rooms"`
}

// ExpeditionTeamState 是 EXPEDITIONTEAM 的服务端真值。
type ExpeditionTeamState struct {
	Slot        int32   `json:"slot"`
	ArmorGirlID []int32 `json:"armor_girl_id"`
	LeaderID    int32   `json:"leader_id"`
}

// ExpeditionMissionState 是一条进行中/已完成的远征。
type ExpeditionMissionState struct {
	MissionID    int32                `json:"mission_id"`
	CompleteTime int32                `json:"complete_time"`
	Team         *ExpeditionTeamState `json:"team"`
	Bonus        bool                 `json:"bonus"`
	SlotID       int32                `json:"slot_id"`
	AreaID       int32                `json:"area_id"`
	// Settled 标记「已到点但客户端尚未领取」，供 14021 重启全部时收集。
	Settled bool `json:"settled"`
}

// ExpeditionAreaState 是 EXPEDITIONAREA 的服务端真值。
type ExpeditionAreaState struct {
	AreaID          int32                     `json:"area_id"`
	Mission         []*ExpeditionMissionState `json:"mission"`
	FinishedMission []int32                   `json:"finished_mission"`
}

// ExpeditionShipState 是 EXPEDITIONSHIPINFO 的服务端真值。
type ExpeditionShipState struct {
	Level int32                  `json:"level"`
	Exp   int32                  `json:"exp"`
	Area  []*ExpeditionAreaState `json:"area"`
}

// HomeState 是单个玩家的家园全量状态（对应 HOMEINFO 四子块）。
type HomeState struct {
	CatFactory     CatFactoryState     `json:"cat_factory"`
	ResourceShip   ResourceShipState   `json:"resource_ship"`
	MasterShip     MasterShipState     `json:"master_ship"`
	ExpeditionShip ExpeditionShipState `json:"expedition_ship"`
	// FirstResourceReceived 记录 14012 首次收取（回包 firstTime 字段）。
	FirstResourceReceived bool `json:"first_resource_received"`
	// Initialized 标记已按配表播种，避免重复播种覆盖玩家进度。
	Initialized bool `json:"initialized"`
	// OwnerUID 非持久化字段，由 homeStateOf / WithHomeState / HomeStateFor 填充，
	// 供 ensureHomeSeeded 等未显式透传 uid 的调用点结合玩家进度判定开放条件。
	OwnerUID int32 `json:"-"`
}

// PlayerLocked 返回写锁内 uid 对应的 Player 指针（供 WithHomeState 闭包内读取，调用者须持 s.mu）。
func (s *Store) PlayerLocked(uid int32) *model.Player {
	if s == nil || uid <= 0 {
		return nil
	}
	return s.players[uid]
}

// homeStateOf 返回 uid 的家园状态指针（惰性建空壳；调用者须持锁）。
func (s *Store) homeStateOf(uid int32) *HomeState {
	if s.homeStates == nil {
		s.homeStates = make(map[int32]*HomeState)
	}
	st := s.homeStates[uid]
	if st == nil {
		st = &HomeState{OwnerUID: uid}
		s.homeStates[uid] = st
	} else if st.OwnerUID == 0 && uid > 0 {
		st.OwnerUID = uid
	}
	return st
}

// HomeStateFor 返回家园状态的深拷贝（读侧防竞态，仿 ChatHistoryFor）。
//
// 第二个返回值 ok=false 表示该玩家不存在。
func (s *Store) HomeStateFor(uid int32) (*HomeState, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, found := s.players[uid]; !found {
		return nil, false
	}
	st := s.homeStates[uid]
	if st == nil {
		return &HomeState{OwnerUID: uid}, true
	}
	cp := cloneHomeState(st)
	if cp.OwnerUID == 0 {
		cp.OwnerUID = uid
	}
	return cp, true
}

// WithHomeState 在写锁内对家园状态就地变更并落盘（防抖）。
//
// fn 的返回值会原样返回给调用方（用于带回「变更后的房间」等）。fn 为 nil 时
// 仅返回当前深拷贝。这是本族唯一的变更入口：http_gateway 与 handler 都走它，
// 避免各自持锁导致竞态。
func (s *Store) WithHomeState(uid int32, fn func(*HomeState, *model.Player) error) (*HomeState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return nil, ErrHomePlayerNotFound
	}
	st := s.homeStateOf(uid)
	if fn != nil {
		if err := fn(st, player); err != nil {
			return nil, err
		}
		s.savePlayerLocked(uid)
	}
	return cloneHomeState(st), nil
}

// cloneHomeState 深拷贝家园状态（切片与房间列表都重新分配）。
func cloneHomeState(st *HomeState) *HomeState {
	if st == nil {
		return &HomeState{}
	}
	cp := *st
	cp.MasterShip.FurnishSuit = append([]int32(nil), st.MasterShip.FurnishSuit...)
	cp.MasterShip.OwnedFurnishings = append([]int32(nil), st.MasterShip.OwnedFurnishings...)
	cp.MasterShip.TriggeredEventID = append([]int32(nil), st.MasterShip.TriggeredEventID...)
	cp.MasterShip.Rooms = make([]*RoomState, 0, len(st.MasterShip.Rooms))
	for _, rm := range st.MasterShip.Rooms {
		if rm == nil {
			continue
		}
		rc := *rm
		rc.ArmorGirl = append([]int32(nil), rm.ArmorGirl...)
		cp.MasterShip.Rooms = append(cp.MasterShip.Rooms, &rc)
	}
	cp.ExpeditionShip.Area = make([]*ExpeditionAreaState, 0, len(st.ExpeditionShip.Area))
	for _, ar := range st.ExpeditionShip.Area {
		if ar == nil {
			continue
		}
		ac := *ar
		ac.FinishedMission = append([]int32(nil), ar.FinishedMission...)
		ac.Mission = make([]*ExpeditionMissionState, 0, len(ar.Mission))
		for _, m := range ar.Mission {
			if m == nil {
				continue
			}
			mc := *m
			if m.Team != nil {
				tc := *m.Team
				tc.ArmorGirlID = append([]int32(nil), m.Team.ArmorGirlID...)
				mc.Team = &tc
			}
			ac.Mission = append(ac.Mission, &mc)
		}
		cp.ExpeditionShip.Area = append(cp.ExpeditionShip.Area, &ac)
	}
	return &cp
}

// SortRoomsByID 把房间按 id 升序（客户端 InitRoomsInfo 按到达顺序建 HomeShip，
// 顺序稳定才不会让 UI 列表抖动）。
func (st *HomeState) SortRoomsByID() {
	sort.Slice(st.MasterShip.Rooms, func(i, j int) bool {
		a, b := st.MasterShip.Rooms[i], st.MasterShip.Rooms[j]
		if a == nil {
			return false
		}
		if b == nil {
			return true
		}
		return a.ID < b.ID
	})
}

// DeductHomeCostLocked 按 ItemcostData 行扣家园族费用（调用方须持有 s.mu 写锁，
// 典型为 WithHomeState 闭包内；直接读写 live player 与 s.playerItems，不经过
// 带自持锁的 ConsumePlayerItem/PlayerItemCount，避免重入自锁死）。
//
// 费用语义（与客户端 CoinDataManager 对齐）：
//   - moneyCost itemid=1001 → player.Gold；itemid=1002 → Diamond 不足时续扣 VDiamond
//     （客户端 GetCoin 把总钻石合并显示，见 CoinDataManager.lua:183-185）；
//   - 其余 moneyCost（如 1070 白银圆币）与全部 itemCost → 背包物品。
//
// 两阶段：先全检任一不足返回 false 且零改动；再全额扣除并 saveLocked。
// cost 为 nil 或配表缺失一律 fail-closed 返回 false。
func (s *Store) DeductHomeCostLocked(uid int32, player *model.Player, cost *config.ItemCostConfig) bool {
	if player == nil || cost == nil {
		return false
	}
	haveItem := func(itemID, need int32) bool {
		if need <= 0 {
			return true
		}
		bucket := s.playerItems[uid]
		if bucket == nil {
			return false
		}
		it := bucket[itemID]
		return it != nil && it.Count >= need
	}
	// 阶段一：全检。
	for _, m := range cost.MoneyCost {
		if m.CostNum <= 0 {
			continue
		}
		switch m.ItemID {
		case 1001:
			if player.Gold < int64(m.CostNum) {
				return false
			}
		case 1002:
			if player.Diamond+player.VDiamond < m.CostNum {
				return false
			}
		default:
			if !haveItem(m.ItemID, m.CostNum) {
				return false
			}
		}
	}
	for _, it := range cost.ItemCost {
		if it.CostNum <= 0 {
			continue
		}
		if !haveItem(it.ItemID, it.CostNum) {
			return false
		}
	}
	// 阶段二：扣除。
	for _, m := range cost.MoneyCost {
		if m.CostNum <= 0 {
			continue
		}
		switch m.ItemID {
		case 1001:
			player.Gold -= int64(m.CostNum)
		case 1002:
			left := m.CostNum
			if player.Diamond >= left {
				player.Diamond -= left
			} else {
				left -= player.Diamond
				player.Diamond = 0
				player.VDiamond -= left
			}
		default:
			if bucket := s.playerItems[uid]; bucket != nil {
				if it := bucket[m.ItemID]; it != nil {
					it.Count -= m.CostNum
					it.UpdateTime = s.nextItemUpdateTimeLocked()
					if it.Count <= 0 {
						delete(bucket, m.ItemID)
					}
				}
			}
		}
	}
	for _, it := range cost.ItemCost {
		if it.CostNum <= 0 {
			continue
		}
		if bucket := s.playerItems[uid]; bucket != nil {
			if b := bucket[it.ItemID]; b != nil {
				b.Count -= it.CostNum
				b.UpdateTime = s.nextItemUpdateTimeLocked()
				if b.Count <= 0 {
					delete(bucket, it.ItemID)
				}
			}
		}
	}
	s.savePlayerLocked(uid)
	return true
}

// grantFurnishingLocked 在写锁内幂等登记家具套装或家具单品；集齐套装全部单品后自动解锁对应套装。
func (s *Store) grantFurnishingLocked(uid, id int32, cfg *config.ConfigManager) bool {
	if id <= 0 || s.players[uid] == nil {
		return false
	}
	st := s.homeStateOf(uid)
	changed := false
	appendUnique := func(dst *[]int32, v int32) bool {
		for _, cur := range *dst {
			if cur == v {
				return false
			}
		}
		*dst = append(*dst, v)
		return true
	}
	if cfg != nil {
		if _, ok := cfg.GetFurnitureSuit(id); ok {
			if appendUnique(&st.MasterShip.FurnishSuit, id) {
				RecalcHomeComfortLocked(st, cfg)
				return true
			}
			return false
		}
	}
	if !config.IsFurnishingID(id) {
		return false
	}
	if appendUnique(&st.MasterShip.OwnedFurnishings, id) {
		changed = true
	}
	owned := make(map[int32]bool, len(st.MasterShip.OwnedFurnishings))
	for _, x := range st.MasterShip.OwnedFurnishings {
		owned[x] = true
	}
	suitIDs := make([]int32, 0, len(config.FurnitureSuitPieces))
	for suitID := range config.FurnitureSuitPieces {
		suitIDs = append(suitIDs, suitID)
	}
	sort.Slice(suitIDs, func(i, j int) bool { return suitIDs[i] < suitIDs[j] })
	for _, suitID := range suitIDs {
		if cfg != nil {
			if _, ok := cfg.GetFurnitureSuit(suitID); !ok {
				continue
			}
		}
		pieces := config.FurnitureSuitPieces[suitID]
		if len(pieces) == 0 {
			continue
		}
		complete := true
		for _, p := range pieces {
			if !owned[p] {
				complete = false
				break
			}
		}
		if complete && appendUnique(&st.MasterShip.FurnishSuit, suitID) {
			changed = true
		}
	}
	if changed {
		RecalcHomeComfortLocked(st, cfg)
	}
	return changed
}

// HasFurnitureSuit 报告玩家是否已拥有指定家具套装。
func (s *Store) HasFurnitureSuit(uid, suitID int32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.homeStates[uid]
	if st == nil {
		return false
	}
	for _, id := range st.MasterShip.FurnishSuit {
		if id == suitID {
			return true
		}
	}
	return false
}

// HasOwnedFurnishing 报告玩家是否已拥有指定家具单品。
func (s *Store) HasOwnedFurnishing(uid, furnishingID int32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.homeStates[uid]
	if st == nil {
		return false
	}
	for _, id := range st.MasterShip.OwnedFurnishings {
		if id == furnishingID {
			return true
		}
	}
	return false
}

// RoomGirlsOwnedLocked 校验一批房间角色是否全归该玩家所有（14008 用；
// 调用方已持写锁——WithHomeState 闭包内，直读 map，绝不调自持锁方法）。
//
// 房间角色列表同时承载两类 id（RoomInfo 只有 repeated int32 armorGirl，没有类型字段）：
//   - 普通 AG 实例 GUID（allocAGUID 从 1 递增）；
//   - 已拥有支援战姬的 SupportagData.id（21000001..23000003，见
//     UIHomeAGSelectCtrl.lua:613-634 与 AGDataManager.ChangeSupportAGInHome）。
//
// 旧实现只收普通 AG GUID，支援 id 必然不在集合 → 14008 整包 Err_ParamError。
// 这里按「AG GUID ∪ 已拥有支援 id」判定；未拥有的支援 id 仍拒绝。
func (s *Store) RoomGirlsOwnedLocked(uid int32, ids []int32) bool {
	if len(ids) == 0 {
		return true
	}
	owned := s.ownedRoomRoleIDsLocked(uid)
	for _, id := range ids {
		if !owned[id] {
			return false
		}
	}
	return true
}

// ownedRoomRoleIDsLocked 返回房间角色合法集合：普通 AG 实例 GUID + 已拥有支援 id。
// Caller must hold s.mu（读写均可；只读 map）。
func (s *Store) ownedRoomRoleIDsLocked(uid int32) map[int32]bool {
	owned := make(map[int32]bool, len(s.playerArmorGirls[uid])+len(s.playerSupportGirls[uid]))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.GUID > 0 {
			owned[ag.GUID] = true
		}
	}
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.ID > 0 {
			owned[sg.ID] = true
		}
	}
	return owned
}

// FindRoom 返回指定 id 的房间（没有则 nil）。
func (st *HomeState) FindRoom(roomID int32) *RoomState {
	if st == nil {
		return nil
	}
	for _, rm := range st.MasterShip.Rooms {
		if rm != nil && rm.ID == roomID {
			return rm
		}
	}
	return nil
}

// FindArea 返回指定 id 的远征区域（没有则 nil）。
func (st *HomeState) FindArea(areaID int32) *ExpeditionAreaState {
	if st == nil {
		return nil
	}
	for _, ar := range st.ExpeditionShip.Area {
		if ar != nil && ar.AreaID == areaID {
			return ar
		}
	}
	return nil
}

// FindMission 在全部区域里按 missionId 找远征（没有则 nil）。
func (st *HomeState) FindMission(missionID int32) (*ExpeditionAreaState, *ExpeditionMissionState) {
	if st == nil {
		return nil, nil
	}
	for _, ar := range st.ExpeditionShip.Area {
		if ar == nil {
			continue
		}
		for _, m := range ar.Mission {
			if m != nil && m.MissionID == missionID {
				return ar, m
			}
		}
	}
	return nil, nil
}

// ArmorGirlRoomID 返回战姬在该家园中所处的房间 ID（0 表示不在任何房间）。
func (st *HomeState) ArmorGirlRoomID(agID int32) int32 {
	if st == nil || agID <= 0 {
		return 0
	}
	for _, rm := range st.MasterShip.Rooms {
		if rm == nil {
			continue
		}
		for _, id := range rm.ArmorGirl {
			if id == agID {
				return rm.ID
			}
		}
	}
	return 0
}

// armorGirlHomeRoomIDLocked 返回指定战姬在玩家母舰中的房间 ID（0 表示不在房间中）。
// Caller must hold s.mu.
func (s *Store) armorGirlHomeRoomIDLocked(uid, agGUID int32) int32 {
	if s == nil || agGUID <= 0 {
		return 0
	}
	return s.homeStates[uid].ArmorGirlRoomID(agGUID)
}

// ArmorGirlHomeRoomID 返回指定战姬在玩家母舰中的房间 ID（0 表示不在房间中）。
// 跳过非可入住设施（HomeroomData.type != 1，如 6 号电梯），防止老存档残留脏数据污染登录态。
func (s *Store) ArmorGirlHomeRoomID(uid, agGUID int32) int32 {
	if s == nil || agGUID <= 0 {
		return 0
	}
	cfg := config.GetConfigManager()
	s.mu.RLock()
	defer s.mu.RUnlock()
	roomID := s.armorGirlHomeRoomIDLocked(uid, agGUID)
	if roomID > 0 && cfg != nil {
		if rc, ok := cfg.GetHomeRoom(roomID); ok && rc != nil && rc.Type != 1 {
			return 0
		}
	}
	return roomID
}

// IsArmorGirlInActiveExpedition 返回战姬在该家园中是否处于进行中（未结算）的远征任务中。
func (st *HomeState) IsArmorGirlInActiveExpedition(agGUID int32) bool {
	if st == nil || agGUID <= 0 {
		return false
	}
	for _, ar := range st.ExpeditionShip.Area {
		if ar == nil {
			continue
		}
		for _, m := range ar.Mission {
			if m == nil || m.Settled || m.Team == nil {
				continue
			}
			for _, id := range m.Team.ArmorGirlID {
				if id == agGUID {
					return true
				}
			}
			if m.Team.LeaderID == agGUID {
				return true
			}
		}
	}
	return false
}

// isArmorGirlInActiveExpeditionLocked 返回指定战姬是否处于进行中的远征任务中。
// Caller must hold s.mu.
func (s *Store) isArmorGirlInActiveExpeditionLocked(uid, agGUID int32) bool {
	if s == nil || agGUID <= 0 {
		return false
	}
	return s.homeStates[uid].IsArmorGirlInActiveExpedition(agGUID)
}

// IsArmorGirlInActiveExpedition 返回指定战姬是否处于进行中的远征任务中。
func (s *Store) IsArmorGirlInActiveExpedition(uid, agGUID int32) bool {
	if s == nil || agGUID <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.isArmorGirlInActiveExpeditionLocked(uid, agGUID)
}

// ArmorGirlHomeRoomMap 返回玩家当前所有在母舰房间中的战姬映射（agGUID -> roomID）。
func (s *Store) ArmorGirlHomeRoomMap(uid int32) map[int32]int32 {
	if s == nil {
		return nil
	}
	cfg := config.GetConfigManager()
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.homeStates[uid]
	if st == nil {
		return nil
	}
	var out map[int32]int32
	for _, rm := range st.MasterShip.Rooms {
		if rm == nil || rm.ID <= 0 {
			continue
		}
		if cfg != nil {
			if rc, ok := cfg.GetHomeRoom(rm.ID); ok && rc != nil && rc.Type != 1 {
				continue
			}
		}
		for _, id := range rm.ArmorGirl {
			if id <= 0 {
				continue
			}
			if out == nil {
				out = make(map[int32]int32, 8)
			}
			out[id] = rm.ID
		}
	}
	return out
}

// PruneMissingRoomArmorGirlsLocked 从家园房间列表幂等移除指向已不存在战姬/已失去支援的
// 悬挂引用（修复老存档退役/消耗后母舰卡 90% 进度的问题）。返回被剔除的引用条数。
//
// 合法集合 = 普通 AG 实例 GUID ∪ 已拥有支援战姬的 SupportagData.id：
// 支援 id 若被当成悬挂 GUID 删除，14007/14015 每次刷新都会把刚放进去的支援
// 从房间清掉（Item #17 的第二道拦截）。
// Caller must hold s.mu (例如在 WithHomeState 闭包内调用)。
func (s *Store) PruneMissingRoomArmorGirlsLocked(uid int32, st *HomeState) int {
	if s == nil || st == nil || len(st.MasterShip.Rooms) == 0 {
		return 0
	}
	owned := s.ownedRoomRoleIDsLocked(uid)
	removedCount := 0
	for _, rm := range st.MasterShip.Rooms {
		if rm == nil || len(rm.ArmorGirl) == 0 {
			continue
		}
		kept := rm.ArmorGirl[:0]
		for _, id := range rm.ArmorGirl {
			if id > 0 && owned[id] {
				kept = append(kept, id)
			} else {
				removedCount++
			}
		}
		if len(kept) == 0 {
			rm.ArmorGirl = nil
		} else {
			rm.ArmorGirl = kept
		}
	}
	return removedCount
}

// clearHomeRoomRefsLocked 在战姬实例被删除后兜底从母舰房间列表中移除对应 GUID。
// Caller must hold s.mu.
func (s *Store) clearHomeRoomRefsLocked(uid int32, removed map[int32]bool) {
	if s == nil || len(removed) == 0 {
		return
	}
	st := s.homeStates[uid]
	if st == nil {
		return
	}
	for _, rm := range st.MasterShip.Rooms {
		if rm == nil || len(rm.ArmorGirl) == 0 {
			continue
		}
		kept := rm.ArmorGirl[:0]
		for _, id := range rm.ArmorGirl {
			if !removed[id] {
				kept = append(kept, id)
			}
		}
		if len(kept) == 0 {
			rm.ArmorGirl = nil
		} else {
			rm.ArmorGirl = kept
		}
	}
}

// PruneNonRoomFacilitiesLocked 幂等剥离老存档中误播种的非入住设施（HomeroomData.type != 1，
// 如 6 号电梯间）及其归属设施套装（如 70000811）。
// 客户端 HomeFurnitureControl.InitRoomFurntureList:361-391/462/492 会本地自动加载电梯并初始化
// 寻路网格；若由服务端下发，UIHouseInfoCtrl/UIHomeAGSelectCtrl 会将其拼成未定义的 "home_name_6"。
// 剥离房间仅解除入住占用，不触碰玩家战姬本体。调用方须持 s.mu 写锁。
func PruneNonRoomFacilitiesLocked(st *HomeState, cfg *config.ConfigManager) bool {
	if st == nil || cfg == nil {
		return false
	}
	changed := false
	if len(st.MasterShip.Rooms) > 0 {
		kept := st.MasterShip.Rooms[:0]
		for _, rm := range st.MasterShip.Rooms {
			if rm == nil {
				changed = true
				continue
			}
			if rc, ok := cfg.GetHomeRoom(rm.ID); ok && rc != nil && rc.Type != 1 {
				changed = true
				continue
			}
			kept = append(kept, rm)
		}
		if len(kept) == 0 {
			st.MasterShip.Rooms = nil
		} else {
			st.MasterShip.Rooms = kept
		}
	}
	if len(st.MasterShip.FurnishSuit) > 0 {
		keptSuits := st.MasterShip.FurnishSuit[:0]
		for _, sid := range st.MasterShip.FurnishSuit {
			if suit, ok := cfg.GetFurnitureSuit(sid); ok && suit != nil && suit.RoomID > 0 {
				if rc, rok := cfg.GetHomeRoom(suit.RoomID); rok && rc != nil && rc.Type != 1 {
					changed = true
					continue
				}
			}
			keptSuits = append(keptSuits, sid)
		}
		if len(keptSuits) == 0 {
			st.MasterShip.FurnishSuit = nil
		} else {
			st.MasterShip.FurnishSuit = keptSuits
		}
	}
	return changed
}

// RepairMasterShipUnlockLocked 按 HomeshiplevelData_Xls[1].defaultOpen 幂等自愈老存档的
// MasterShip.Unlock 与基础等级（只补 Unlock=true / Level<=0→1，不改动已有高于 1 级的等级，
// 不伪造额外奖励或房间等级）。调用方须持 s.mu 写锁。
func RepairMasterShipUnlockLocked(st *HomeState, cfg *config.ConfigManager) bool {
	if st == nil || cfg == nil {
		return false
	}
	row1, ok := cfg.GetHomeShipLevel(1)
	if !ok || row1 == nil || row1.DefaultOpen != 1 {
		return false
	}
	changed := false
	if st.MasterShip.Level <= 0 {
		if row1.Level > 0 {
			st.MasterShip.Level = row1.Level
		} else {
			st.MasterShip.Level = 1
		}
		changed = true
	}
	if st.MasterShip.Level >= 1 && !st.MasterShip.Unlock {
		st.MasterShip.Unlock = true
		changed = true
	}
	return changed
}

// RecalcHomeComfortLocked 按 HomeDataManager.RefreshComfortable 原版口径重算舒适度：
// 取已拥有套装 (MasterShip.FurnishSuit，按 suitId 去重) 的 FurnituresuitsData.comfortable
// 降序排列，累加前 HomeshiplevelData[level].comfortLimitNum 个值写入 MasterShip.Conformable。
func RecalcHomeComfortLocked(st *HomeState, cfg *config.ConfigManager) int32 {
	if st == nil {
		return 0
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil {
		return st.MasterShip.Conformable
	}
	lv := st.MasterShip.Level
	if lv <= 0 {
		lv = 1
	}
	limit := int32(1)
	if row, ok := cfg.GetHomeShipLevel(lv); ok && row != nil && row.ComfortLimitNum > 0 {
		limit = row.ComfortLimitNum
	}
	seen := make(map[int32]bool, len(st.MasterShip.FurnishSuit))
	scores := make([]int32, 0, len(st.MasterShip.FurnishSuit))
	for _, suitID := range st.MasterShip.FurnishSuit {
		if suitID <= 0 || seen[suitID] {
			continue
		}
		seen[suitID] = true
		if suit, ok := cfg.GetFurnitureSuit(suitID); ok && suit != nil && suit.Comfortable > 0 {
			scores = append(scores, suit.Comfortable)
		}
	}
	sort.Slice(scores, func(i, j int) bool { return scores[i] > scores[j] })
	if int(limit) < len(scores) {
		scores = scores[:limit]
	}
	var total int32
	for _, v := range scores {
		total += v
	}
	st.MasterShip.Conformable = total
	return total
}

func sectionCleared(sec *model.PlayerSection) bool {
	return sec != nil && (sec.State == model.SectionStatePass || sec.PassCount > 0 || sec.StarBits > 0)
}

// IsSectionClearedLocked 在已持有写锁下判定玩家是否已通关指定关卡 sectionID。
func (s *Store) IsSectionClearedLocked(uid, sectionID int32) bool {
	if s == nil || sectionID <= 0 {
		return false
	}
	pve := s.playerPveStates[uid]
	if pve == nil {
		return false
	}
	for _, ch := range pve.Chapters {
		if ch == nil {
			continue
		}
		if sectionCleared(ch.Sections[sectionID]) {
			return true
		}
	}
	if sectionCleared(pve.ActivitySections[sectionID]) {
		return true
	}
	return false
}

// ArmorGirlsByGUIDsLocked 在已持有写锁下校验并返回 distinct 且全部归属于 uid 的战姬切片。
func (s *Store) ArmorGirlsByGUIDsLocked(uid int32, guids []int32) ([]*model.ArmorGirl, bool) {
	if s == nil {
		return nil, false
	}
	seen := make(map[int32]bool, len(guids))
	out := make([]*model.ArmorGirl, 0, len(guids))
	for _, guid := range guids {
		if guid <= 0 || seen[guid] {
			return nil, false
		}
		seen[guid] = true
		ag, ok := s.findPlayerArmorGirlLocked(uid, guid)
		if !ok || ag == nil {
			return nil, false
		}
		out = append(out, ag)
	}
	return out, true
}

// GrantArmorGirlExpLocked 在已持有写锁下给一批战姬发放经验并按星级阈值升级。
func (s *Store) GrantArmorGirlExpLocked(uid int32, guids []int32, exp int32) bool {
	if s == nil || exp <= 0 || len(guids) == 0 {
		return false
	}
	granted := false
	for _, guid := range guids {
		ag, ok := s.findPlayerArmorGirlLocked(uid, guid)
		if !ok || ag == nil {
			continue
		}
		if s.applyBattleExpLocked(ag, exp) > 0 {
			granted = true
		}
	}
	return granted
}

// GrantRoutedRewardsLocked 在已持有 s.mu 写锁内走 14 域路由发奖（不二次加锁，不重复落盘）。
func (s *Store) GrantRoutedRewardsLocked(uid int32, cfg *config.ConfigManager, rewards []*pb.Reward) *GrantResult {
	out := &GrantResult{}
	if s == nil || len(rewards) == 0 || s.players[uid] == nil {
		return out
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	rnd := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	for _, rw := range rewards {
		if rw == nil {
			continue
		}
		defID := rw.GetDefId()
		cnt := rw.GetCount()
		if defID <= 0 || cnt <= 0 {
			continue
		}
		if s.IsPrestigeItem(defID) {
			s.addPrestigeLocked(uid, defID, cnt)
			out.Rewards = append(out.Rewards, &pb.Reward{DefId: proto.Int32(defID), Count: proto.Int32(cnt)})
			continue
		}
		s.grantSingleRewardLocked(uid, defID, cnt, cfg, rnd, out)
	}
	return out
}
