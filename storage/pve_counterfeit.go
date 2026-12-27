package storage

import (
	"server/model"
)

// recordCounterfeitClearLocked 在目标歼灭战斗胜利后记账。
// 关卡 ID 空间为 10101..10614，各组前缀映射：
//
//	101: group 1 (代班梅尔-属性1石头)
//	102: group 2 (代班红爪-属性2剪刀)
//	103: group 3 (属性3布)
//	105: group 4 (属性3布)
//	106: group 5 (双子讨伐-绿色属性)
//
// 非目标歼灭关卡直接返回 false，零副作用（与 recordSpireClearLocked 同构）。
func (s *Store) recordCounterfeitClearLocked(pve *model.PlayerPveState, sectionID int32, now int64) bool {
	if pve == nil || sectionID == 0 {
		return false
	}
	prefix := sectionID / 100
	stage := sectionID % 100
	if stage < 1 || stage > 15 {
		return false
	}
	var groupID int32
	switch prefix {
	case 101:
		groupID = 1
	case 102:
		groupID = 2
	case 103:
		groupID = 3
	case 105:
		groupID = 4
	case 106:
		groupID = 5
	default:
		return false
	}

	if pve.Counterfeits == nil {
		pve.Counterfeits = make(map[int32]*model.PlayerCounterfeit)
	}
	entry, ok := pve.Counterfeits[sectionID]
	if !ok || entry == nil {
		entry = &model.PlayerCounterfeit{
			GroupID:      groupID,
			DungeonID:    sectionID,
			DisplayState: 1,
			ResetTime:    now,
		}
		pve.Counterfeits[sectionID] = entry
	}
	entry.ClearedToday = true
	entry.DailyPassCount++
	entry.DisplayState = 1
	entry.ResetTime = now

	// 自动解锁该组下一阶段（同一前缀内）
	nextID := sectionID + 1
	if nextID/100 == prefix {
		if nextEntry := pve.Counterfeits[nextID]; nextEntry == nil {
			pve.Counterfeits[nextID] = &model.PlayerCounterfeit{
				GroupID:      groupID,
				DungeonID:    nextID,
				DisplayState: 1, // Unlocked
				ResetTime:    now,
			}
		}
	}
	return true
}

// IsCounterfeitStageCleared 检查玩家是否通关过指定阶段（funType 29 判据）。
// 只要任一目标歼灭副本的阶段 (dungeonID % 100) >= stage 且已通关，即视为达标。
func (s *Store) IsCounterfeitStageCleared(uid, stage int32) bool {
	if stage <= 0 {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.Counterfeits == nil {
		return false
	}
	for id, cf := range pve.Counterfeits {
		if cf == nil {
			continue
		}
		if (cf.ClearedToday || cf.DailyPassCount > 0) && (id%100 >= stage) {
			return true
		}
	}
	return false
}

// IsCounterfeitCleared 检查指定目标歼灭关卡是否通关。
func (s *Store) IsCounterfeitCleared(uid, dungeonID int32) bool {
	if dungeonID <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.Counterfeits == nil {
		return false
	}
	cf := pve.Counterfeits[dungeonID]
	return cf != nil && (cf.ClearedToday || cf.DailyPassCount > 0)
}

// MaxCounterfeitClearedLevel 返回玩家目标歼灭最高通关层数（max(dungeonID % 100)，未通关返回 0）。
// 与客户端 PveDataManager.CursadChapterLevel（PveDataManager.lua:533-550）及
// StorelimitData_Xls（6353801..6353808, type=7）口径一致。
func (s *Store) MaxCounterfeitClearedLevel(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.Counterfeits == nil {
		return 0
	}
	var maxLv int32
	for id, cf := range pve.Counterfeits {
		if cf == nil || (!cf.ClearedToday && cf.DailyPassCount <= 0) {
			continue
		}
		if lv := id % 100; lv > maxLv {
			maxLv = lv
		}
	}
	return maxLv
}

// RecordCounterfeitClearForTest 为单测写入一条目标歼灭通关记录并落盘。
func (s *Store) RecordCounterfeitClearForTest(uid, sectionID int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return false
	}
	pve := s.playerPveStates[uid]
	if pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	if !s.recordCounterfeitClearLocked(pve, sectionID, 1) {
		return false
	}
	s.savePlayerLocked(uid)
	return true
}
