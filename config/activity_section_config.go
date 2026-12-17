package config

import (
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
)

// ============================================================================
// 全活动关卡与子玩法配置表（Lane 1 统一收口）
//
// 覆盖表族：
//   - TimeeventsectionData_Xls.json            (27 行，活动体验兜底表；SectionData 优先)
//   - TimeeventunchainedsectionData_Xls.json   (3 行，NOContinuous type=1 关卡)
//   - TimeeventunchainedsectiongroupData_Xls.lua (3 行，NOContinuous 分组)
//   - TimeeventbossbattleData_Xls.lua          (55 行，活动 Boss type=4 关卡)
//   - TimeeventbossbattlegroupData_Xls.lua     (13 行，活动 Boss 分组)
//   - TimeeventspireData_Xls.lua               (10 行，活动爬塔 ContinuousV type=3 关卡)
//   - TimeeventspiregroupData_Xls.lua          (10 行，活动爬塔分组)
//   - TimeeventticketbossgroupData_Xls.lua     (27 行，门票 Boss type=8 分组)
//   - TimeeventfashionData_Xls.lua             (12 行，时装活动入口项)
//   - TimeeventfashionchapterData_Xls.lua      (3 行，时装活动章节配置)
// ============================================================================

// UnchainedSectionConfig 对应 TimeeventunchainedsectionData_Xls.json（NOContinuous 玩法）。
type UnchainedSectionConfig struct {
	ID                 int32        `json:"id"`
	SectionTitle       string       `json:"sectionTitle"`
	BelongChapter      int32        `json:"belongChapter"`
	WhetherAgain       int32        `json:"whetherAgain"`
	SectionCost        int32        `json:"sectionCost"`
	ItemDisplay        LooseIntList `json:"itemDisplay"`
	RewardID           LooseIntList `json:"rewardId"`
	FirstRewardDisplay LooseIntList `json:"firstRewardDisplay"`
	FirstRewardID      LooseIntList `json:"firstRewardId"`
	BattleID           int32        `json:"battleId"`
	UnlockCondition    LooseIntList `json:"unlockCondition"`
	UnlockParam1       LooseIntList `json:"unlockParam1"`
	UnlockParam2       LooseIntList `json:"unlockParam2"`
	Scene              int32        `json:"scene"`
	RecommendStrength  int32        `json:"recommendstrength"`
	EventCoin          int32        `json:"eventCoin"`
}

// UnchainedSectionGroupConfig 对应 TimeeventunchainedsectiongroupData_Xls.lua。
type UnchainedSectionGroupConfig struct {
	ID              int32   `json:"id"`
	Title           string  `json:"title"`
	SectionType     int32   `json:"sectionType"`
	BelongChapter   int32   `json:"belongChapter"`
	Levels          []int32 `json:"levels"`
	FinalSectionID  int32   `json:"finalSectionId"`
	SubID           int32   `json:"subId"`
	ActivityID      int32   `json:"activityId"`
	UnlockCondition []int32 `json:"unlockCondition"`
	UnlockParam1    []int32 `json:"unlockParam1"`
	UnlockParam2    []int32 `json:"unlockParam2"`
}

// ActivityBossConfig 对应 TimeeventbossbattleData_Xls.lua（Boss 玩法 type=4）。
// 注意本表的 sectionType=2 是 Boss 战内部难度/类型标记，不是「剧情关」也不是「试用关」。
type ActivityBossConfig struct {
	ID                 int32   `json:"id"`
	StageName          string  `json:"stageName"`
	SectionType        int32   `json:"sectionType"`
	WhetherAgain       int32   `json:"whetherAgain"`
	Chapter            int32   `json:"chapter"`
	BossName           string  `json:"bossName"`
	RecommendStrength  int32   `json:"recommendstrength"`
	Scene              int32   `json:"scene"`
	EnterCost          int32   `json:"enterCost"`
	SkipBattle         int32   `json:"SkipBattle"`
	SkipConsume        []int32 `json:"SkipConsume"`
	BattleID           int32   `json:"battleId"`
	UnlockCondition    []int32 `json:"unlockCondition"`
	UnlockParam1       []int32 `json:"unlockParam1"`
	UnlockParam2       []int32 `json:"unlockParam2"`
	FirstRewardDisplay []int32 `json:"firstRewardDisplay"`
	RewardID           []int32 `json:"rewardId"`
	ServerRewardID     []int32 `json:"serverRewardid"`
	SkipRewardID       []int32 `json:"SkipRewardid"`
	EventCoin          int32   `json:"eventCoin"`
}

// ActivityBossGroupConfig 对应 TimeeventbossbattlegroupData_Xls.lua。
type ActivityBossGroupConfig struct {
	ID              int32   `json:"id"`
	Title           string  `json:"title"`
	SectionType     int32   `json:"sectionType"`
	BelongChapter   int32   `json:"belongChapter"`
	Levels          []int32 `json:"levels"`
	FinalSectionID  int32   `json:"finalSectionId"`
	SubID           int32   `json:"subId"`
	ActivityID      int32   `json:"activityId"`
	UnlockCondition []int32 `json:"unlockCondition"`
	UnlockParam1    []int32 `json:"unlockParam1"`
	UnlockParam2    []int32 `json:"unlockParam2"`
}

// ActivitySpireRewardDisplay 表示 TimeeventspireData_Xls.rewardDisplay 内的固定道具预览/奖励项。
type ActivitySpireRewardDisplay struct {
	ItemID int32 `json:"itemId"`
	Num    int32 `json:"num"`
}

// ActivitySpireConfig 对应 TimeeventspireData_Xls.lua（ContinuousV 爬塔玩法 type=3）。
type ActivitySpireConfig struct {
	ID             int32                        `json:"id"`
	SectionTitle   string                       `json:"sectionTitle"`
	WhetherAgain   int32                        `json:"whetherAgain"`
	Group          int32                        `json:"group"`
	EnterCost      int32                        `json:"enterCost"`
	Scene          int32                        `json:"scene"`
	FirstRewardID  []int32                      `json:"firstRewardId"`
	RewardDisplay  []ActivitySpireRewardDisplay `json:"rewardDisplay"`
	ServerRewardID []int32                      `json:"serverRewardid"`
	UnlockID       int32                        `json:"unlockId"`
	BattleID       int32                        `json:"battleId"`
	Power          int32                        `json:"power"`
	StrengthenCost []int32                      `json:"strengthenCost"`
	EventCoin      int32                        `json:"eventCoin"`
}

// ActivitySpireGroupConfig 对应 TimeeventspiregroupData_Xls.lua。
type ActivitySpireGroupConfig struct {
	ID              int32   `json:"id"`
	Title           string  `json:"title"`
	SectionType     int32   `json:"sectionType"`
	BelongChapter   int32   `json:"belongChapter"`
	Levels          []int32 `json:"levels"`
	FinalSectionID  int32   `json:"finalSectionId"`
	SubID           int32   `json:"subId"`
	ActivityID      int32   `json:"activityId"`
	UnlockCondition []int32 `json:"unlockCondition"`
	UnlockParam1    []int32 `json:"unlockParam1"`
	UnlockParam2    []int32 `json:"unlockParam2"`
}

// TicketBossGroupConfig 对应 TimeeventticketbossgroupData_Xls.lua。
type TicketBossGroupConfig struct {
	ID      int32   `json:"id"`
	Levels  []int32 `json:"levels"`
	AudioID int32   `json:"audioID"`
}

// ActivityFashionConfig 对应 TimeeventfashionData_Xls.lua。
type ActivityFashionConfig struct {
	ID       int32  `json:"id"`
	SubsType int32  `json:"subsType"`
	NoteTips string `json:"noteTips"`
}

// ActivityFashionChapterConfig 对应 TimeeventfashionchapterData_Xls.lua。
type ActivityFashionChapterConfig struct {
	ID       int32   `json:"id"`
	EventID  int32   `json:"eventId"`
	Sections []int32 `json:"sections"`
}

// ActivitySectionMeta 是全活动关卡的统一只读元数据视图（供 2002/6001/6013/2003/12003/12011 共用）。
type ActivitySectionMeta struct {
	SectionID        int32
	SourceTable      string
	SectionType      int32
	IsTrial          bool
	TrialCustomIDs   []int32
	ChapterID        int32
	BattleID         int32
	SceneID          int32
	EnterCostID      int32
	EventCoin        int32
	Exp              int32
	GirlExp          int32
	Heart            int32
	SupportAvailable bool
}

func parseLuaSpireRewards(s string) []ActivitySpireRewardDisplay {
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, "{") || !strings.HasSuffix(s, "}") {
		return nil
	}
	inner := strings.TrimSpace(s[1 : len(s)-1])
	if inner == "" {
		return nil
	}
	var out []ActivitySpireRewardDisplay
	depth := 0
	start := -1
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '{':
			if depth == 0 {
				start = i + 1
			}
			depth++
		case '}':
			if depth > 0 {
				depth--
				if depth == 0 && start >= 0 {
					kv := parseLuaTableKV(inner[start:i])
					itemID := parseLuaInt32(parseLuaString(kv["itemId"]))
					if itemID == 0 {
						itemID = parseLuaInt32(kv["itemId"])
					}
					num := parseLuaInt32(kv["num"])
					if itemID > 0 && num > 0 {
						out = append(out, ActivitySpireRewardDisplay{
							ItemID: itemID,
							Num:    num,
						})
					}
					start = -1
				}
			}
		}
	}
	return out
}

func (m *ConfigManager) loadTimeEventSectionTableLocked(actualDir string) error {
	rows := make(map[int32]*SectionConfig)
	if err := loadJSONMap(filepath.Join(actualDir, "TimeeventsectionData_Xls.json"), &rows); err != nil {
		return fmt.Errorf("failed to load TimeeventsectionData: %w", err)
	}
	m.timeEventSections = rows
	log.Printf("[CONFIG] TimeeventsectionData_Xls loaded: %d rows (fallback-only behind SectionData)", len(rows))
	return nil
}

func (m *ConfigManager) loadActivityModeTablesLocked(actualDir string) error {
	unchained := make(map[int32]*UnchainedSectionConfig)
	if err := loadJSONMap(filepath.Join(actualDir, "TimeeventunchainedsectionData_Xls.json"), &unchained); err != nil {
		return fmt.Errorf("failed to load TimeeventunchainedsectionData: %w", err)
	}
	m.unchainedSections = unchained

	unchainedGroups := make(map[int32]*UnchainedSectionGroupConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_UNCHAINED_GROUP_LUA", "TimeeventunchainedsectiongroupData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventunchainedsectiongroupData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			unchainedGroups[id] = &UnchainedSectionGroupConfig{
				ID:              id,
				Title:           parseLuaString(kv["title"]),
				SectionType:     parseLuaInt32(kv["sectionType"]),
				BelongChapter:   parseLuaInt32(kv["belongChapter"]),
				Levels:          parseLuaIntSlice(kv["levels"]),
				FinalSectionID:  parseLuaInt32(kv["finalSectionId"]),
				SubID:           parseLuaInt32(kv["subId"]),
				ActivityID:      parseLuaInt32(kv["activityId"]),
				UnlockCondition: parseLuaIntSlice(kv["unlockCondition"]),
				UnlockParam1:    parseLuaIntSlice(kv["unlockParam1"]),
				UnlockParam2:    parseLuaIntSlice(kv["unlockParam2"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventunchainedsectiongroupData_Xls.lua (%s): %w", path, err)
		}
	}
	m.unchainedSectionGroups = unchainedGroups

	bosses := make(map[int32]*ActivityBossConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_EVENT_BOSS_LUA", "TimeeventbossbattleData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventbossbattleData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			bosses[id] = &ActivityBossConfig{
				ID:                 id,
				StageName:          parseLuaString(kv["stageName"]),
				SectionType:        parseLuaInt32(kv["sectionType"]),
				WhetherAgain:       parseLuaInt32(kv["whetherAgain"]),
				Chapter:            parseLuaInt32(kv["chapter"]),
				BossName:           parseLuaString(kv["bossName"]),
				RecommendStrength:  parseLuaInt32(kv["recommendstrength"]),
				Scene:              parseLuaInt32(kv["scene"]),
				EnterCost:          parseLuaInt32(kv["enterCost"]),
				SkipBattle:         parseLuaInt32(kv["SkipBattle"]),
				SkipConsume:        parseLuaIntSlice(kv["SkipConsume"]),
				BattleID:           parseLuaInt32(kv["battleId"]),
				UnlockCondition:    parseLuaIntSlice(kv["unlockCondition"]),
				UnlockParam1:       parseLuaIntSlice(kv["unlockParam1"]),
				UnlockParam2:       parseLuaIntSlice(kv["unlockParam2"]),
				FirstRewardDisplay: parseLuaIntSlice(kv["firstRewardDisplay"]),
				RewardID:           parseLuaIntSlice(kv["rewardId"]),
				ServerRewardID:     parseLuaIntSlice(kv["serverRewardid"]),
				SkipRewardID:       parseLuaIntSlice(kv["SkipRewardid"]),
				EventCoin:          parseLuaInt32(kv["eventCoin"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventbossbattleData_Xls.lua (%s): %w", path, err)
		}
	}
	m.activityBosses = bosses

	bossGroups := make(map[int32]*ActivityBossGroupConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_EVENT_BOSS_GROUP_LUA", "TimeeventbossbattlegroupData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventbossbattlegroupData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			bossGroups[id] = &ActivityBossGroupConfig{
				ID:              id,
				Title:           parseLuaString(kv["title"]),
				SectionType:     parseLuaInt32(kv["sectionType"]),
				BelongChapter:   parseLuaInt32(kv["belongChapter"]),
				Levels:          parseLuaIntSlice(kv["levels"]),
				FinalSectionID:  parseLuaInt32(kv["finalSectionId"]),
				SubID:           parseLuaInt32(kv["subId"]),
				ActivityID:      parseLuaInt32(kv["activityId"]),
				UnlockCondition: parseLuaIntSlice(kv["unlockCondition"]),
				UnlockParam1:    parseLuaIntSlice(kv["unlockParam1"]),
				UnlockParam2:    parseLuaIntSlice(kv["unlockParam2"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventbossbattlegroupData_Xls.lua (%s): %w", path, err)
		}
	}
	m.activityBossGroups = bossGroups

	spires := make(map[int32]*ActivitySpireConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_EVENT_SPIRE_LUA", "TimeeventspireData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventspireData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			spires[id] = &ActivitySpireConfig{
				ID:             id,
				SectionTitle:   parseLuaString(kv["sectionTitle"]),
				WhetherAgain:   parseLuaInt32(kv["whetherAgain"]),
				Group:          parseLuaInt32(kv["group"]),
				EnterCost:      parseLuaInt32(kv["enterCost"]),
				Scene:          parseLuaInt32(kv["scene"]),
				FirstRewardID:  parseLuaIntSlice(kv["firstRewardId"]),
				RewardDisplay:  parseLuaSpireRewards(kv["rewardDisplay"]),
				ServerRewardID: parseLuaIntSlice(kv["serverRewardid"]),
				UnlockID:       parseLuaInt32(kv["unlockId"]),
				BattleID:       parseLuaInt32(kv["battleId"]),
				Power:          parseLuaInt32(kv["power"]),
				StrengthenCost: parseLuaIntSlice(kv["strengthenCost"]),
				EventCoin:      parseLuaInt32(kv["eventCoin"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventspireData_Xls.lua (%s): %w", path, err)
		}
	}
	m.activitySpires = spires

	spireGroups := make(map[int32]*ActivitySpireGroupConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_EVENT_SPIRE_GROUP_LUA", "TimeeventspiregroupData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventspiregroupData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			spireGroups[id] = &ActivitySpireGroupConfig{
				ID:              id,
				Title:           parseLuaString(kv["title"]),
				SectionType:     parseLuaInt32(kv["sectionType"]),
				BelongChapter:   parseLuaInt32(kv["belongChapter"]),
				Levels:          parseLuaIntSlice(kv["levels"]),
				FinalSectionID:  parseLuaInt32(kv["finalSectionId"]),
				SubID:           parseLuaInt32(kv["subId"]),
				ActivityID:      parseLuaInt32(kv["activityId"]),
				UnlockCondition: parseLuaIntSlice(kv["unlockCondition"]),
				UnlockParam1:    parseLuaIntSlice(kv["unlockParam1"]),
				UnlockParam2:    parseLuaIntSlice(kv["unlockParam2"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventspiregroupData_Xls.lua (%s): %w", path, err)
		}
	}
	m.activitySpireGroups = spireGroups

	tbGroups := make(map[int32]*TicketBossGroupConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_TICKET_BOSS_GROUP_LUA", "TimeeventticketbossgroupData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventticketbossgroupData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			tbGroups[id] = &TicketBossGroupConfig{
				ID:      id,
				Levels:  parseLuaIntSlice(kv["levels"]),
				AudioID: parseLuaInt32(kv["audioID"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventticketbossgroupData_Xls.lua (%s): %w", path, err)
		}
	}
	m.ticketBossGroups = tbGroups

	fashions := make(map[int32]*ActivityFashionConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_EVENT_FASHION_LUA", "TimeeventfashionData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventfashionData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			fashions[id] = &ActivityFashionConfig{
				ID:       id,
				SubsType: parseLuaInt32(kv["subsType"]),
				NoteTips: parseLuaString(kv["noteTips"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventfashionData_Xls.lua (%s): %w", path, err)
		}
	}
	m.activityFashions = fashions

	fashionChapters := make(map[int32]*ActivityFashionChapterConfig)
	if path := resolveLuaXlsPath(actualDir, "AGF_EVENT_FASHION_CHAPTER_LUA", "TimeeventfashionchapterData_Xls.lua"); path == "" {
		log.Printf("[CONFIG] TimeeventfashionchapterData_Xls.lua not found in candidates")
	} else {
		if err := scanLuaXlsRows(path, func(keyID int32, kv map[string]string) {
			id := parseLuaInt32(kv["id"])
			if id == 0 {
				id = keyID
			}
			if id <= 0 {
				return
			}
			fashionChapters[id] = &ActivityFashionChapterConfig{
				ID:       id,
				EventID:  parseLuaInt32(kv["eventId"]),
				Sections: parseLuaIntSlice(kv["sections"]),
			}
		}); err != nil {
			return fmt.Errorf("failed to load TimeeventfashionchapterData_Xls.lua (%s): %w", path, err)
		}
	}
	m.activityFashionChapters = fashionChapters

	return nil
}

// GetUnchainedSection 按 id 取 TimeeventunchainedsectionData_Xls 行。
func (m *ConfigManager) GetUnchainedSection(id int32) (*UnchainedSectionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.unchainedSections[id]
	return cfg, ok && cfg != nil
}

// GetUnchainedSectionGroup 按 id 取 TimeeventunchainedsectiongroupData_Xls 行。
func (m *ConfigManager) GetUnchainedSectionGroup(id int32) (*UnchainedSectionGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.unchainedSectionGroups[id]
	return cfg, ok && cfg != nil
}

// AllUnchainedSectionGroupIDs 返回全部非连续活动分组 id（升序）。
func (m *ConfigManager) AllUnchainedSectionGroupIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.unchainedSectionGroupIDsSorted)
	}
	return sortedMapKeys(m.unchainedSectionGroups)
}

// GetActivityBoss 按 id 取 TimeeventbossbattleData_Xls 行。
func (m *ConfigManager) GetActivityBoss(id int32) (*ActivityBossConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activityBosses[id]
	return cfg, ok && cfg != nil
}

// GetActivityBossGroup 按 id 取 TimeeventbossbattlegroupData_Xls 行。
func (m *ConfigManager) GetActivityBossGroup(id int32) (*ActivityBossGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activityBossGroups[id]
	return cfg, ok && cfg != nil
}

// AllActivityBossGroupIDs 返回全部活动 Boss 分组 id（升序）。
func (m *ConfigManager) AllActivityBossGroupIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.activityBossGroupIDsSorted)
	}
	return sortedMapKeys(m.activityBossGroups)
}

// GetActivitySpire 按 id 取 TimeeventspireData_Xls 行。
func (m *ConfigManager) GetActivitySpire(id int32) (*ActivitySpireConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activitySpires[id]
	return cfg, ok && cfg != nil
}

// GetActivitySpireGroup 按 id 取 TimeeventspiregroupData_Xls 行。
func (m *ConfigManager) GetActivitySpireGroup(id int32) (*ActivitySpireGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activitySpireGroups[id]
	return cfg, ok && cfg != nil
}

// AllActivitySpireGroupIDs 返回全部活动爬塔分组 id（升序）。
func (m *ConfigManager) AllActivitySpireGroupIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.activitySpireGroupIDsSorted)
	}
	return sortedMapKeys(m.activitySpireGroups)
}

// GetTicketBossGroup 按 id 取 TimeeventticketbossgroupData_Xls 行。
func (m *ConfigManager) GetTicketBossGroup(id int32) (*TicketBossGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.ticketBossGroups[id]
	return cfg, ok && cfg != nil
}

// AllTicketBossGroupIDs 返回全部门票 Boss 分组 id（升序）。
func (m *ConfigManager) AllTicketBossGroupIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.ticketBossGroupIDsSorted)
	}
	return sortedMapKeys(m.ticketBossGroups)
}

// ResolveActivitySectionTypes 统一为 EnumBattle.TimeMain(9) 及全部活动子玩法反查
// (type1=主活动ID, type2=TimeevntsubData ID, type3=分组或章节ID)。
// 优先保留已传入的非零值；缺项按全活动事件链、非连续/Boss/爬塔/门票Boss分组表与章节表兜底。
func (m *ConfigManager) ResolveActivitySectionTypes(sectionID, type1, type2, type3 int32) (int32, int32, int32) {
	if m == nil || sectionID <= 0 || (type1 != 0 && type2 != 0 && type3 != 0) {
		return type1, type2, type3
	}
	for _, eventID := range m.AllEventIDs() {
		if type1 != 0 && eventID != type1 {
			continue
		}
		for _, subID := range m.AllActivitySubIDsForEvent(eventID) {
			if type2 != 0 && subID != type2 {
				continue
			}
			subType, ok := m.GetActivitySubType(subID)
			if !ok {
				continue
			}
			for _, groupID := range m.ActivityGroupIDsForSub(subID) {
				if type3 != 0 && groupID != type3 {
					continue
				}
				for _, lv := range m.ActivityGroupLevels(subType, groupID) {
					if lv == sectionID {
						if type1 == 0 {
							type1 = eventID
						}
						if type2 == 0 {
							type2 = subID
						}
						if type3 == 0 {
							type3 = groupID
						}
						return type1, type2, type3
					}
				}
			}
			if subType == 2 || subType == 5 || subType == 7 {
				for _, cid := range m.ActivityChapterIDsForSub(subID, eventID) {
					if type3 != 0 && cid != type3 {
						continue
					}
					if ch, cok := m.GetActivityChapter(cid); cok && ch != nil {
						for _, sec := range ch.Sections {
							if sec == sectionID {
								if type1 == 0 {
									type1 = eventID
								}
								if type2 == 0 {
									type2 = subID
								}
								if type3 == 0 {
									type3 = cid
								}
								return type1, type2, type3
							}
						}
					}
				}
			}
		}
	}
	fillFromEvent := func(subID int32) {
		if type1 != 0 || subID <= 0 {
			return
		}
		for _, eid := range m.AllEventIDs() {
			for _, sid := range m.AllActivitySubIDsForEvent(eid) {
				if sid == subID {
					type1 = eid
					return
				}
			}
		}
	}
	fillSubFromGroup := func(subType, groupID int32) {
		if type2 != 0 || groupID <= 0 {
			return
		}
		m.mu.RLock()
		for sid, sub := range m.activitySubs {
			if sub == nil || sub.Type != subType {
				continue
			}
			for _, eid := range sub.ExtraID {
				if eid == groupID {
					type2 = sid
					break
				}
			}
			if type2 != 0 {
				break
			}
		}
		m.mu.RUnlock()
		fillFromEvent(type2)
	}
	for _, gid := range m.AllUnchainedSectionGroupIDs() {
		g, ok := m.GetUnchainedSectionGroup(gid)
		if !ok || g == nil {
			continue
		}
		for _, lv := range g.Levels {
			if lv == sectionID {
				if type1 == 0 {
					type1 = g.ActivityID
				}
				if type2 == 0 {
					type2 = g.SubID
				}
				if type3 == 0 {
					type3 = g.ID
				}
				return type1, type2, type3
			}
		}
	}
	for _, gid := range m.AllActivityBossGroupIDs() {
		g, ok := m.GetActivityBossGroup(gid)
		if !ok || g == nil {
			continue
		}
		for _, lv := range g.Levels {
			if lv == sectionID {
				if type1 == 0 {
					type1 = g.ActivityID
				}
				if type2 == 0 {
					type2 = g.SubID
				}
				if type3 == 0 {
					type3 = g.ID
				}
				return type1, type2, type3
			}
		}
	}
	for _, gid := range m.AllActivitySpireGroupIDs() {
		g, ok := m.GetActivitySpireGroup(gid)
		if !ok || g == nil {
			continue
		}
		for _, lv := range g.Levels {
			if lv == sectionID {
				if type1 == 0 {
					type1 = g.ActivityID
				}
				if type2 == 0 {
					type2 = g.SubID
				}
				if type3 == 0 {
					type3 = g.ID
				}
				return type1, type2, type3
			}
		}
	}
	for _, gid := range m.AllTicketBossGroupIDs() {
		g, ok := m.GetTicketBossGroup(gid)
		if !ok || g == nil {
			continue
		}
		for _, lv := range g.Levels {
			if lv == sectionID {
				if type3 == 0 {
					type3 = g.ID
				}
				fillSubFromGroup(8, g.ID)
				return type1, type2, type3
			}
		}
	}
	chapterID := type3
	if chapterID == 0 {
		if cid, ok := m.ActivityChapterOfSection(sectionID); ok && cid > 0 {
			chapterID = cid
		} else if sec, ok := m.GetSection(sectionID); ok && sec != nil && sec.Chapter > 0 {
			chapterID = sec.Chapter
		}
	}
	ch, ok := m.GetActivityChapter(chapterID)
	if !ok || ch == nil {
		return type1, type2, chapterID
	}
	if type3 == 0 {
		type3 = ch.ID
	}
	if type2 == 0 && ch.ActivityID > 0 {
		type2 = ch.ActivityID
	}
	if type1 == 0 {
		if ch.BelongEvent > 0 {
			type1 = ch.BelongEvent
		} else if ch.ReplayBelongEvent > 0 {
			type1 = ch.ReplayBelongEvent
		} else {
			fillFromEvent(type2)
		}
	}
	return type1, type2, type3
}

// GetActivityFashion 按 id 取 TimeeventfashionData_Xls 行。
func (m *ConfigManager) GetActivityFashion(id int32) (*ActivityFashionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activityFashions[id]
	return cfg, ok && cfg != nil
}

// GetActivityFashionChapter 按 id 取 TimeeventfashionchapterData_Xls 行。
func (m *ConfigManager) GetActivityFashionChapter(id int32) (*ActivityFashionChapterConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.activityFashionChapters[id]
	return cfg, ok && cfg != nil
}

// ActivityGroupIDsForSub 返回子活动（TimeevntsubData）自身关联的分组/章节 id 序列（extraId 去重保序）。
// 注意：TimeevntsubData.chapterId / sectionId 在 type=4/8 中是「前置解锁条件关卡」（如完成 4502 的 16400123 解锁 Boss），
// 并非本子活动的分组 id；本子活动自身的分组/章节 id 列表真源是 extraId。
func (m *ConfigManager) ActivityGroupIDsForSub(subID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sub, ok := m.activitySubs[subID]
	if !ok || sub == nil {
		return nil
	}
	var out []int32
	seen := make(map[int32]bool)
	for _, id := range sub.ExtraID {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// ActivityGroupLevels 按活动子类型（TimeevntsubData.type）与分组 id 返回该组的关卡 id 序列（拷贝）。
func (m *ConfigManager) ActivityGroupLevels(subType, groupID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	switch subType {
	case 1:
		if g := m.unchainedSectionGroups[groupID]; g != nil {
			return append([]int32(nil), g.Levels...)
		}
	case 3:
		if g := m.activitySpireGroups[groupID]; g != nil {
			return append([]int32(nil), g.Levels...)
		}
	case 4:
		if g := m.activityBossGroups[groupID]; g != nil {
			return append([]int32(nil), g.Levels...)
		}
	case 8:
		if g := m.ticketBossGroups[groupID]; g != nil {
			return append([]int32(nil), g.Levels...)
		}
	case 2, 5, 7:
		if ch := m.activityChapters[groupID]; ch != nil {
			return append([]int32(nil), ch.Sections...)
		}
	}
	return nil
}

// GetSectionSupportAvailable 判定指定玩法与关卡是否开放「支援战姬」。
// 依据真机 UITeamInfoCtrl.lua:885 & CombatsectionconfigData_Xls：
//   - 序章（16000000）与 sectionType==3 体验关禁用支援；
//   - 其余按 CombatsectionconfigData[battleType].supportAvailable == 1 判定。
func (m *ConfigManager) GetSectionSupportAvailable(battleType, sectionID int32) bool {
	if sectionID == PrologueSectionID || m.IsTrialSection(sectionID) {
		return false
	}
	cfg, ok := m.GetCombatSectionConfig(battleType)
	if !ok || cfg == nil {
		return false
	}
	return cfg.SupportAvailable == 1
}

// ResolveActivitySectionMeta 按关卡 id（及可选子活动 subID=type2）统一解析活动关卡元数据。
// 当传入 activitySubID > 0 且命中 TimeevntsubData 时优先按对应子玩法表查找；
// 否则依次查 SectionData(+TimeeventsectionData兜底) / TicketBoss / Unchained / ActivityBoss / ActivitySpire。
func (m *ConfigManager) ResolveActivitySectionMeta(sectionID, activitySubID int32) (*ActivitySectionMeta, bool) {
	if sectionID <= 0 {
		return nil, false
	}

	buildFromSection := func(sec *SectionConfig, srcTable string) *ActivitySectionMeta {
		var trialIDs []int32
		isTrial := sec.SectionType == 3 && len(sec.ExConfigure) > 0
		if isTrial {
			for _, id := range sec.ExConfigure {
				if id > 0 {
					trialIDs = append(trialIDs, id)
				}
			}
			isTrial = len(trialIDs) > 0
		}
		return &ActivitySectionMeta{
			SectionID:        sec.ID,
			SourceTable:      srcTable,
			SectionType:      sec.SectionType,
			IsTrial:          isTrial,
			TrialCustomIDs:   trialIDs,
			ChapterID:        sec.Chapter,
			EnterCostID:      sec.MapCost,
			EventCoin:        sec.EventCoin,
			Exp:              sec.Exp,
			GirlExp:          sec.GirlExp,
			Heart:            sec.Heart,
			SupportAvailable: m.GetSectionSupportAvailable(9, sec.ID),
		}
	}

	buildFromTicketBoss := func(tb *TicketBossConfig) *ActivitySectionMeta {
		return &ActivitySectionMeta{
			SectionID:        tb.ID,
			SourceTable:      "TimeeventticketbossbattleData",
			ChapterID:        tb.ChaterID,
			BattleID:         tb.BattleID,
			SceneID:          tb.MapScene,
			EnterCostID:      tb.EnterCost,
			EventCoin:        tb.EventCoin,
			SupportAvailable: m.GetSectionSupportAvailable(9, tb.ID),
		}
	}

	buildFromUnchained := func(u *UnchainedSectionConfig) *ActivitySectionMeta {
		return &ActivitySectionMeta{
			SectionID:        u.ID,
			SourceTable:      "TimeeventunchainedsectionData",
			ChapterID:        u.BelongChapter,
			BattleID:         u.BattleID,
			SceneID:          u.Scene,
			EnterCostID:      u.SectionCost,
			EventCoin:        u.EventCoin,
			SupportAvailable: m.GetSectionSupportAvailable(9, u.ID),
		}
	}

	buildFromBoss := func(b *ActivityBossConfig) *ActivitySectionMeta {
		return &ActivitySectionMeta{
			SectionID:        b.ID,
			SourceTable:      "TimeeventbossbattleData",
			SectionType:      b.SectionType,
			ChapterID:        b.Chapter,
			BattleID:         b.BattleID,
			SceneID:          b.Scene,
			EnterCostID:      b.EnterCost,
			EventCoin:        b.EventCoin,
			SupportAvailable: m.GetSectionSupportAvailable(9, b.ID),
		}
	}

	buildFromSpire := func(sp *ActivitySpireConfig) *ActivitySectionMeta {
		return &ActivitySectionMeta{
			SectionID:        sp.ID,
			SourceTable:      "TimeeventspireData",
			ChapterID:        sp.Group,
			BattleID:         sp.BattleID,
			SceneID:          sp.Scene,
			EnterCostID:      sp.EnterCost,
			EventCoin:        sp.EventCoin,
			SupportAvailable: m.GetSectionSupportAvailable(9, sp.ID),
		}
	}

	if activitySubID > 0 {
		if subType, ok := m.GetActivitySubType(activitySubID); ok {
			switch subType {
			case 1:
				if u, ok := m.GetUnchainedSection(sectionID); ok {
					return buildFromUnchained(u), true
				}
			case 3:
				if sp, ok := m.GetActivitySpire(sectionID); ok {
					return buildFromSpire(sp), true
				}
			case 4:
				if b, ok := m.GetActivityBoss(sectionID); ok {
					return buildFromBoss(b), true
				}
			case 8:
				if tb, ok := m.GetTicketBoss(sectionID); ok {
					return buildFromTicketBoss(tb), true
				}
			case 2, 5, 7:
				m.mu.RLock()
				secMain := m.sections[sectionID]
				secFallback := m.timeEventSections[sectionID]
				m.mu.RUnlock()
				if secMain != nil {
					return buildFromSection(secMain, "SectionData"), true
				}
				if secFallback != nil {
					return buildFromSection(secFallback, "TimeeventsectionData"), true
				}
			}
		}
	}

	// 通用回退查找：SectionData -> TimeeventsectionData -> TicketBoss -> Unchained -> ActivityBoss -> ActivitySpire
	m.mu.RLock()
	secMain := m.sections[sectionID]
	secFallback := m.timeEventSections[sectionID]
	m.mu.RUnlock()
	if secMain != nil {
		return buildFromSection(secMain, "SectionData"), true
	}
	if secFallback != nil {
		return buildFromSection(secFallback, "TimeeventsectionData"), true
	}
	if tb, ok := m.GetTicketBoss(sectionID); ok {
		return buildFromTicketBoss(tb), true
	}
	if u, ok := m.GetUnchainedSection(sectionID); ok {
		return buildFromUnchained(u), true
	}
	if b, ok := m.GetActivityBoss(sectionID); ok {
		return buildFromBoss(b), true
	}
	if sp, ok := m.GetActivitySpire(sectionID); ok {
		return buildFromSpire(sp), true
	}
	return nil, false
}

func sortedMapKeys[V any](mp map[int32]V) []int32 {
	out := make([]int32, 0, len(mp))
	for id := range mp {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
