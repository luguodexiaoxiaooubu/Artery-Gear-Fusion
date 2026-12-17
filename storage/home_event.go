package storage

// 母舰剧情事件（14017 HomeEventTrigger）的服务端权威状态。
//
// 真源：HomeeventData_Xls（15 行，eventtype=2 剧场互动）→ eventNum =
// HandbookeventData_Xls.id；UnlockData_Xls[eventNum].unlockContentType11={eventNum}
// 是图鉴「母舰」页签的解锁组（14 个事件 60401001..60401020）。
//
// 持久化：MasterShip.TriggeredEventID（老字段，客户端 MASTERSHIP.triggeredEventId
// 原样下发；历史上恒空）。本文件只追加，不删除、不改已有 id。
//
// 口径：
//   - 事件必须存在于 HomeeventData_Xls；
//   - eventCommlv <= 玩家等级；
//   - eventroom 必须已在母舰房间列表；
//   - eventChra 的每个 [Homeroleani.id, 好感等级] 条件必须由「当前在该房间内」的
//     普通 AG（ArmorgirlData.showAG）或支援战姬（SupportagData.showAG）满足，
//     好感等级取 FavorManager.CalcFavorLevel。
//
// 客户端 106052 没有 SendMsg_HomeEventTrigger 调用点（全树仅 CmdDefine），因此
// 服务端另提供 BackfillEligibleHomeEvents：登录/10017 组装图鉴时对「当前条件已满足」
// 的老存档幂等补记，避免 14 个母舰剧情永远不可达；不满足条件绝不补记。

import (
	"errors"
	"sort"

	"server/config"
)

// ErrHomeEventUnknown 表示请求的母舰事件 id 不在 HomeeventData_Xls。
var ErrHomeEventUnknown = errors.New("home event not found")

// ErrHomeEventNotEligible 表示事件存在，但玩家等级/房间/角色好感条件未满足。
var ErrHomeEventNotEligible = errors.New("home event prerequisites not met")

// resolveHomeEvent 接受两种客户端口径并归一为 eventNum：
//   - 直接传 eventNum（60401001，图鉴组 id）；
//   - 传 HomeeventData 行 id（1..15，调试/GM 口径）。
func resolveHomeEvent(cfg *config.ConfigManager, id int32) (*config.HomeEventConfig, bool) {
	if cfg == nil || id <= 0 {
		return nil, false
	}
	if ev, ok := cfg.GetHomeEvent(id); ok && ev != nil && ev.EventNum > 0 {
		return ev, true
	}
	for _, ev := range cfg.HomeEvents() {
		if ev != nil && ev.EventNum == id {
			return ev, true
		}
	}
	return nil, false
}

func homeEventTriggered(st *HomeState, eventNum int32) bool {
	if st == nil || eventNum <= 0 {
		return false
	}
	for _, id := range st.MasterShip.TriggeredEventID {
		if id == eventNum {
			return true
		}
	}
	return false
}

// homeEventEligibleLocked 按 HomeeventData 真源判定事件前置条件。
// Caller must hold s.mu（读锁即可）。
func (s *Store) homeEventEligibleLocked(uid int32, ev *config.HomeEventConfig, cfg *config.ConfigManager) bool {
	if s == nil || cfg == nil || ev == nil || ev.EventNum <= 0 {
		return false
	}
	player := s.players[uid]
	if player == nil {
		return false
	}
	if ev.EventCommLv > 0 && player.Level < ev.EventCommLv {
		return false
	}
	st := s.homeStates[uid]
	if st == nil {
		return false
	}
	if st.FindRoom(ev.EventRoom) == nil {
		return false
	}
	// 没有角色条件的事件（当前表 0 行）不拦；有条件的逐项 fail-closed。
	if len(ev.EventChra) == 0 {
		return true
	}
	fm := config.GetFavorManager()
	for _, req := range ev.EventChra {
		if len(req) < 1 || req[0] <= 0 {
			return false
		}
		ani, ok := cfg.GetHomeRoleAni(req[0])
		if !ok || ani == nil || ani.ShowID <= 0 {
			return false
		}
		needLv := int32(0)
		if len(req) >= 2 {
			needLv = req[1]
		}
		matched := false
		for _, roleID := range st.FindRoom(ev.EventRoom).ArmorGirl {
			if roleID <= 0 {
				continue
			}
			// 普通 AG：room 存实例 GUID。
			for _, ag := range s.playerArmorGirls[uid] {
				if ag == nil || ag.GUID != roleID {
					continue
				}
				row, ok := cfg.GetArmorGirl(ag.TableID)
				if !ok || row == nil || row.ShowAG != ani.ShowID {
					continue
				}
				lv := int32(0)
				if fm != nil {
					lv, _ = fm.CalcFavorLevel(ag.TableID, ag.Favorability)
				}
				if lv >= needLv {
					matched = true
				}
				break
			}
			if matched {
				break
			}
			// 支援战姬：room 存 SupportagData.id。
			for _, sg := range s.playerSupportGirls[uid] {
				if sg == nil || sg.ID != roleID {
					continue
				}
				showID := sg.ShowID
				if showID <= 0 || !cfg.HasShowAG(showID) {
					if row, ok := cfg.GetSupportAG(sg.ID); ok && row != nil {
						showID = row.ShowAG
					}
				}
				if showID != ani.ShowID {
					continue
				}
				lv := int32(0)
				if fm != nil {
					lv, _ = fm.CalcFavorLevel(showID, sg.Favorability)
				}
				if lv >= needLv {
					matched = true
				}
				break
			}
			if matched {
				break
			}
		}
		if !matched {
			return false
		}
	}
	return true
}

// TriggerHomeEvents 校验并持久化一批母舰剧情事件，返回本次真正新增的 eventNum。
//
// 语义：整批先全检（未知事件 / 条件不满足一律整批拒绝、零副作用），再统一追加；
// 已触发过的 id 幂等跳过（成功，不重复计数）。
func (s *Store) TriggerHomeEvents(uid int32, eventIDs []int32, cfg *config.ConfigManager) ([]int32, error) {
	if s == nil || cfg == nil || len(eventIDs) == 0 {
		return nil, ErrHomeEventUnknown
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, ErrHomePlayerNotFound
	}
	// 先做配表校验（未知事件优先 ParamError），与家园状态是否存在无关。
	resolved := make([]*config.HomeEventConfig, 0, len(eventIDs))
	seen := make(map[int32]bool, len(eventIDs))
	for _, id := range eventIDs {
		ev, ok := resolveHomeEvent(cfg, id)
		if !ok {
			return nil, ErrHomeEventUnknown
		}
		if seen[ev.EventNum] {
			continue
		}
		seen[ev.EventNum] = true
		resolved = append(resolved, ev)
	}
	st := s.homeStates[uid]
	if st == nil {
		return nil, ErrHomeEventNotEligible
	}

	type hit struct {
		eventNum int32
	}
	hits := make([]hit, 0, len(resolved))
	for _, ev := range resolved {
		if homeEventTriggered(st, ev.EventNum) {
			continue
		}
		if !s.homeEventEligibleLocked(uid, ev, cfg) {
			return nil, ErrHomeEventNotEligible
		}
		hits = append(hits, hit{eventNum: ev.EventNum})
	}
	if len(hits) == 0 {
		return nil, nil
	}
	newly := make([]int32, 0, len(hits))
	for _, h := range hits {
		if homeEventTriggered(st, h.eventNum) {
			continue
		}
		st.MasterShip.TriggeredEventID = append(st.MasterShip.TriggeredEventID, h.eventNum)
		newly = append(newly, h.eventNum)
	}
	if len(newly) > 0 {
		s.savePlayerLocked(uid)
	}
	return newly, nil
}

// BackfillEligibleHomeEvents 对当前条件已满足但尚未触发的老存档幂等补记母舰剧情。
//
// 只在玩家已有 HomeState 时工作（不凭空建家园）；返回新增 eventNum（按 HomeeventData
// id 升序）。客户端 106052 不发送 14017，登录/10017 组装图鉴时靠本函数把「已经能
// 看到该互动」的老存档补齐，未满足条件绝不补。
func (s *Store) BackfillEligibleHomeEvents(uid int32, cfg *config.ConfigManager) []int32 {
	if s == nil || cfg == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil
	}
	st := s.homeStates[uid]
	if st == nil {
		return nil
	}
	events := cfg.HomeEvents()
	sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
	var newly []int32
	for _, ev := range events {
		if ev == nil || ev.EventNum <= 0 || homeEventTriggered(st, ev.EventNum) {
			continue
		}
		if !s.homeEventEligibleLocked(uid, ev, cfg) {
			continue
		}
		st.MasterShip.TriggeredEventID = append(st.MasterShip.TriggeredEventID, ev.EventNum)
		newly = append(newly, ev.EventNum)
	}
	if len(newly) > 0 {
		s.savePlayerLocked(uid)
	}
	return newly
}

// HomeTriggeredEventIDs 返回该玩家已触发的母舰事件 eventNum 快照（升序）。
func (s *Store) HomeTriggeredEventIDs(uid int32) []int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.homeStates[uid]
	if st == nil {
		return nil
	}
	out := append([]int32(nil), st.MasterShip.TriggeredEventID...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// IsHomeEventHandbookEligible 按 eventNum（不匹配 HomeeventData 短行号 id）判定
// 该 ID 是否属于母舰事件表，以及玩家是否已触发或当前满足房间/等级/好感前置条件。
func (s *Store) IsHomeEventHandbookEligible(uid, eventNum int32, cfg *config.ConfigManager) (known bool, eligible bool) {
	if cfg == nil || eventNum <= 0 {
		return false, false
	}
	var ev *config.HomeEventConfig
	for _, candidate := range cfg.HomeEvents() {
		if candidate != nil && candidate.EventNum == eventNum {
			ev = candidate
			break
		}
	}
	if ev == nil {
		return false, false
	}
	if s == nil {
		return true, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if homeEventTriggered(s.homeStates[uid], ev.EventNum) {
		return true, true
	}
	return true, s.homeEventEligibleLocked(uid, ev, cfg)
}
