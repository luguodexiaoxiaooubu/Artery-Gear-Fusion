package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// GetSystemConfig 按 id 取系统参数行。
func (m *ConfigManager) GetSystemConfig(id int32) (*SystemConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.systemConfigs[id]
	return cfg, ok
}

// HasShowEnemy 报告 id 是否存在于 ShowenemyData_Xls。
//
// loaded=false 表示该表未加载（可选校验源缺失）：调用方不得据此判断"不可显示"。
// loaded=true 且 exists=false 才是真正的"客户端会 nil 索引崩溃"。
func (m *ConfigManager) HasShowEnemy(id int32) (exists bool, loaded bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.showEnemyIDs == nil {
		return false, false
	}
	return m.showEnemyIDs[id], true
}

// GetShowEnemy 是 HasShowEnemy 的 bool 别名（测试与调用点惯用名）。
func (m *ConfigManager) GetShowEnemy(id int32) (int32, bool) {
	exists, loaded := m.HasShowEnemy(id)
	if !loaded || !exists {
		return 0, false
	}
	return id, true
}

// GetSection 按 id 取关卡配置：优先 SectionData_Xls（含 _1 分片，权威全量），
// 未命中时回退 TimeeventsectionData_Xls（覆盖仅存于活动体验表中的 16400101/16400105/16400122，
// 同时绝不覆盖 SectionData 中的正式行如 16401101）。
func (m *ConfigManager) GetSection(id int32) (*SectionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if cfg, ok := m.sections[id]; ok && cfg != nil {
		return cfg, true
	}
	if cfg, ok := m.timeEventSections[id]; ok && cfg != nil {
		return cfg, true
	}
	return nil, false
}

// GetTimeEventSection 直查 TimeeventsectionData_Xls（106052 现网 27 行，非截断）。
func (m *ConfigManager) GetTimeEventSection(id int32) (*SectionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.timeEventSections[id]
	return cfg, ok && cfg != nil
}

// TimeEventSectionCount 返回 TimeeventsectionData_Xls 已加载行数（普查/回归对账用）。
func (m *ConfigManager) TimeEventSectionCount() int {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.timeEventSections)
}

// GetSectionStar 取单条星级条件定义（SectionstarData_Xls）。
func (m *ConfigManager) GetSectionStar(id int32) (*SectionStarConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.sectionStars[id]
	return cfg, ok
}

// SectionStarIDs 返回该关卡的星条件 id 列表（SectionData_Xls.sectionStar 顺序）。
// ok=false 表示配表里没有这一关（或该列缺失），调用方不得自行编造 id。
func (m *ConfigManager) SectionStarIDs(sectionID int32) ([]int32, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sec, ok := m.sections[sectionID]
	if !ok || sec == nil || len(sec.SectionStar) == 0 {
		return nil, false
	}
	out := make([]int32, len(sec.SectionStar))
	copy(out, sec.SectionStar)
	return out, true
}

// SectionStarRewardIDs 返回该关卡的星奖励 id 列表（SectionData_Xls.starRewardId）。
// 奖励数量在 SectionstarData_Xls.rewardcount 里（按星条件逐条），本列只给「发什么」。
func (m *ConfigManager) SectionStarRewardIDs(sectionID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sec, ok := m.sections[sectionID]
	if !ok || sec == nil || len(sec.StarRewardID) == 0 {
		return nil
	}
	out := make([]int32, len(sec.StarRewardID))
	copy(out, sec.StarRewardID)
	return out
}

// ---------------------------------------------------------------------------
// 章节 / 日常副本分组（CmdID 2005 Pve_S2C + 2008 ChapterListPush）
// ---------------------------------------------------------------------------

// buildChapterSectionIndex 由 SectionData_Xls.chapter 反向建立
// chapterId -> [sectionId...]（升序）与 eventQuestGroupId -> [eventQuestId...]。
//
// ChapterData_Xls.sections 列在导出表里被截断（"{16100101"），不能用来做映射；
// SectionData_Xls.chapter 才是权威来源（1806 行全量与客户端一致）。
// Caller must already hold m.mu (LoadAllConfigs acquires the write lock).
func (m *ConfigManager) buildChapterSectionIndex() {
	m.chapterSections = make(map[int32][]int32)
	for id, sec := range m.sections {
		if sec == nil || sec.Chapter == 0 {
			continue
		}
		m.chapterSections[sec.Chapter] = append(m.chapterSections[sec.Chapter], id)
	}
	for _, list := range m.chapterSections {
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	}

	m.eventQuestSections = make(map[int32][]int32)
	for id, q := range m.eventQuests {
		if q == nil || q.EventQuestGroup == 0 {
			continue
		}
		m.eventQuestSections[q.EventQuestGroup] = append(m.eventQuestSections[q.EventQuestGroup], id)
	}
	for _, list := range m.eventQuestSections {
		sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
	}
}

// GetChapter 按 id 取章节主表行。
func (m *ConfigManager) GetChapter(id int32) (*ChapterConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.chapters[id]
	return cfg, ok
}

// ChapterIDs 返回全部章节 id（升序）。2008 只允许下发这些 id。
func (m *ConfigManager) ChapterIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.chapterIDsSorted)
	}
	return buildSortedNonNilKeys(m.chapters)
}

// GetChapterSectionIDs 返回某章节的关卡 id（升序，可能包含隐藏关）。
func (m *ConfigManager) GetChapterSectionIDs(chapterID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.chapterSections[chapterID]
	out := make([]int32, len(list))
	copy(out, list)
	return out
}

// GetEventQuestGroup 按分组 id 取日常/资源副本分组。
func (m *ConfigManager) GetEventQuestGroup(id int32) (*EventQuestGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.eventQuestGroups[id]
	return cfg, ok
}

// EventQuestGroupIDs 返回全部日常/资源分组 id（升序）。
func (m *ConfigManager) EventQuestGroupIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.eventQuestGroupIDsSorted)
	}
	return buildSortedNonNilKeys(m.eventQuestGroups)
}

// GetEventQuestIDs 返回某分组下的全部关卡 id（升序）。
func (m *ConfigManager) GetEventQuestIDs(groupID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.eventQuestSections[groupID]
	out := make([]int32, len(list))
	copy(out, list)
	return out
}

// GetEventQuest 按 EventQuest.id（资源本 sectionId，如 11000100）取行。
//
// t2：这是资源本进图的唯一真源 —— sectionId 不在 SectionData / MapData 里，
// 6001 的 type=8 内容、6004 的 battleId、2003 的权威判胜全部由这一行给出。
func (m *ConfigManager) GetEventQuest(id int32) (*EventQuestConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	q, ok := m.eventQuests[id]
	return q, ok
}

// GetMapData 按 sectionId 取地图内容行。
func (m *ConfigManager) GetMapData(id int32) (*MapDataConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.mapData[id]
	return cfg, ok
}

// GetMapEvent 按事件 id 取地图事件行。
func (m *ConfigManager) GetMapEvent(id int32) (*MapEventConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.mapEvents[id]
	return cfg, ok
}

func isMainlineChapterID(chapterID int32) (isMain bool, isHard bool) {
	if chapterID >= 30010001 && chapterID <= 30010017 {
		return true, false
	}
	if chapterID >= 30020001 && chapterID <= 30020017 {
		return true, true
	}
	return false, false
}

func (m *ConfigManager) poolMatchesDisplaySetLocked(poolID int32, disp map[int32]bool, requireType2 bool) bool {
	rows := m.rewardPoolGroups[poolID]
	if len(rows) == 0 {
		return false
	}
	hasValid := false
	for _, r := range rows {
		if r == nil {
			continue
		}
		if requireType2 && r.Type != 2 {
			return false
		}
		if r.RewardID > 0 && r.RewardValue > 0 {
			hasValid = true
			if !disp[r.RewardID] {
				return false
			}
		}
	}
	return hasValid
}

// MainlineFirstClearPoolID 返回主线/困难章节在 SectionData.residentFirstRewairdId 留空时，
// 对应的 RewardpoolData_Xls 固定首通奖励池 id（type==2）；若不适用或校验不匹配返回 0。
func (m *ConfigManager) MainlineFirstClearPoolID(sectionID int32) int32 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	sec := m.sections[sectionID]
	if sec == nil || len(sec.ResidentFirst) > 0 || len(sec.FirstRewardDisplay) == 0 {
		return 0
	}
	isMain, isHard := isMainlineChapterID(sec.Chapter)
	if !isMain {
		return 0
	}

	disp := make(map[int32]bool, len(sec.FirstRewardDisplay))
	for _, id := range sec.FirstRewardDisplay {
		if id > 0 {
			disp[id] = true
		}
	}

	var candidate int32
	switch {
	case sec.SectionType == 2 || sec.SectionType == 5:
		if len(sec.FirstRewardDisplay) == 1 && sec.FirstRewardDisplay[0] == 1002 {
			candidate = 10101
		}
	case sec.SectionType == 1 && sec.BranchType == 1:
		if len(sec.FirstRewardDisplay) == 1 && sec.FirstRewardDisplay[0] == 1001 {
			candidate = 10102
		}
	case sec.SectionType == 1 && sec.BranchType == 0:
		var combatIDs []int32
		for _, sid := range m.chapterSections[sec.Chapter] {
			if s := m.sections[sid]; s != nil && s.SectionType == 1 && s.BranchType == 0 {
				combatIDs = append(combatIDs, sid)
			}
		}
		sort.Slice(combatIDs, func(i, j int) bool { return combatIDs[i] < combatIDs[j] })
		idx := int32(-1)
		for i, sid := range combatIDs {
			if sid == sectionID {
				idx = int32(i)
				break
			}
		}
		if idx < 0 || idx >= 10 {
			return 0
		}
		if !isHard {
			if sec.Chapter <= 30010010 {
				candidate = 10103 + (sec.Chapter-30010001)*10 + idx
			} else if sec.Chapter == 30010012 {
				candidate = 120001 + idx
			} else {
				candidate = (sec.Chapter-30010000)*1000 + 1 + idx
			}
		} else {
			if sec.Chapter <= 30020010 {
				candidate = 10203 + (sec.Chapter-30020001)*10 + idx
			} else if sec.Chapter == 30020012 {
				candidate = 120011 + idx
			} else if sec.Chapter == 30020011 {
				candidate = 11021 + idx
			} else {
				candidate = (sec.Chapter-30020000)*1000 + 11 + idx
			}
		}
	}
	if candidate <= 0 {
		return 0
	}
	if !m.poolMatchesDisplaySetLocked(candidate, disp, true) {
		return 0
	}
	return candidate
}

// MainlineRegularPoolIDs 返回主线/困难战斗关（residentRewairdId 留空）按 rewardDisplay
// 匹配到的 RewardpoolData_Xls 原版常规掉落池 id 列表。
func (m *ConfigManager) MainlineRegularPoolIDs(sectionID int32) []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	sec := m.sections[sectionID]
	if sec == nil || sec.SectionType != 1 || len(sec.ResidentReward) > 0 || len(sec.RewardDisplay) == 0 {
		return nil
	}
	isMain, isHard := isMainlineChapterID(sec.Chapter)
	if !isMain {
		return nil
	}

	disp := make(map[int32]bool, len(sec.RewardDisplay))
	for _, id := range sec.RewardDisplay {
		if id > 0 {
			disp[id] = true
		}
	}

	var out []int32
	if disp[60000021] && len(m.rewardPoolGroups[21000]) > 0 {
		out = append(out, 21000)
	}
	if disp[60000022] && len(m.rewardPoolGroups[21007]) > 0 {
		out = append(out, 21007)
	}
	if disp[10080029] {
		alforsPool := int32(21001)
		if isHard {
			alforsPool = 21011
		}
		if len(m.rewardPoolGroups[alforsPool]) > 0 {
			out = append(out, alforsPool)
		}
	}
	if disp[1075] && len(m.rewardPoolGroups[10307]) > 0 {
		out = append(out, 10307)
	}
	matStart, matEnd := int32(22112), int32(22131)
	if isHard {
		matStart, matEnd = 22132, 22151
	}
	for pid := matStart; pid <= matEnd; pid++ {
		if m.poolMatchesDisplaySetLocked(pid, disp, false) {
			out = append(out, pid)
		}
	}
	for pid := int32(11101); pid <= 12001; pid += 100 {
		if m.poolMatchesDisplaySetLocked(pid, disp, false) {
			out = append(out, pid)
		}
	}
	for pid := int32(21002); pid <= 21006; pid++ {
		if m.poolMatchesDisplaySetLocked(pid, disp, false) {
			out = append(out, pid)
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// MapeventData_Xls type=2 (mapevent_exit) eventParam2 权威解锁图
// ---------------------------------------------------------------------------

type rawMapEventExitRow struct {
	ID          int32           `json:"id"`
	Type        int32           `json:"type"`
	EventParam2 json.RawMessage `json:"eventParam2"`
}

var (
	mapEventExitUnlockMu    sync.RWMutex
	mapEventExitUnlockCache = make(map[string]map[int32][]int32)
)

func parseMapEventExitParam2(raw json.RawMessage) []int32 {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '[' {
		return nil
	}
	var elems []json.RawMessage
	if err := json.Unmarshal(trimmed, &elems); err != nil {
		return nil
	}
	seen := make(map[int32]bool, len(elems))
	var out []int32
	for _, elem := range elems {
		et := bytes.TrimSpace(elem)
		if len(et) == 0 {
			continue
		}
		var id int32
		if et[0] == '{' {
			var obj struct {
				ID int32 `json:"id"`
			}
			if err := json.Unmarshal(et, &obj); err == nil {
				id = obj.ID
			}
		} else {
			var n int32
			if err := json.Unmarshal(et, &n); err == nil {
				id = n
			}
		}
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

func loadMapEventExitUnlockTable(configDir string) map[int32][]int32 {
	resolved := configDir
	if resolved == "" {
		for _, cand := range configDirCandidates("data/config") {
			if fi, err := os.Stat(filepath.Join(cand, "MapeventData_Xls.json")); err == nil && !fi.IsDir() {
				resolved = cand
				break
			}
		}
	}
	if resolved == "" {
		return nil
	}
	key := filepath.Clean(resolved)
	mapEventExitUnlockMu.RLock()
	cached, ok := mapEventExitUnlockCache[key]
	mapEventExitUnlockMu.RUnlock()
	if ok {
		return cached
	}

	rawBytes, err := os.ReadFile(filepath.Join(key, "MapeventData_Xls.json"))
	if err != nil {
		return nil
	}
	var rows map[string]rawMapEventExitRow
	if err := json.Unmarshal(rawBytes, &rows); err != nil {
		return nil
	}
	parsed := make(map[int32][]int32, 512)
	for _, row := range rows {
		if row.Type != 2 || row.ID <= 0 {
			continue
		}
		if ids := parseMapEventExitParam2(row.EventParam2); len(ids) > 0 {
			parsed[row.ID] = ids
		}
	}

	mapEventExitUnlockMu.Lock()
	mapEventExitUnlockCache[key] = parsed
	mapEventExitUnlockMu.Unlock()
	return parsed
}

// ChapterDataSectionIndex returns the first index of sectionID in the
// authoritative un-truncated ChapterDataTable[chapterID].Sections slice, or -1.
func ChapterDataSectionIndex(chapterID, sectionID int32) int {
	entry := ChapterDataTable[chapterID]
	if entry == nil {
		return -1
	}
	for i, id := range entry.Sections {
		if id == sectionID {
			return i
		}
	}
	return -1
}

// MapEventExitUnlockIDs collects all section IDs unlocked by any reachable
// MapeventData_Xls type=2 (mapevent_exit) event in sectionID's MapData_Xls.
// hasExit is true when sectionID has a MapData row with at least one exit event
// (even if its eventParam2 list is intentionally empty, as in 9-10 = 16100810).
func (m *ConfigManager) MapEventExitUnlockIDs(sectionID int32) (targets []int32, hasExit bool) {
	if m == nil || sectionID <= 0 {
		return nil, false
	}
	m.mu.RLock()
	md := m.mapData[sectionID]
	if md == nil {
		m.mu.RUnlock()
		return nil, false
	}
	var exitEventIDs []int32
	visited := make(map[int32]bool, len(md.EvtGroup)*2)
	for _, pt := range md.EvtGroup {
		eid := pt.Event
		for eid > 0 && !visited[eid] {
			visited[eid] = true
			ev := m.mapEvents[eid]
			if ev == nil {
				break
			}
			if ev.Type == 2 {
				exitEventIDs = append(exitEventIDs, ev.ID)
			}
			eid = ev.JumpID
		}
	}
	configDir := m.loadStats.ConfigDir
	m.mu.RUnlock()

	if len(exitEventIDs) == 0 {
		return nil, false
	}
	table := loadMapEventExitUnlockTable(configDir)
	if table == nil {
		return nil, false
	}
	seen := make(map[int32]bool)
	for _, eid := range exitEventIDs {
		for _, targetID := range table[eid] {
			if targetID > 0 && !seen[targetID] {
				seen[targetID] = true
				targets = append(targets, targetID)
			}
		}
	}
	return targets, true
}

// NormalMainlineExitUnlocks returns the authoritative normal-mainline (30010001..30010017)
// same-chapter and cross-chapter section IDs unlocked on clearing battle/trial sectionID
// according to MapeventData_Xls type=2 eventParam2. Nonexistent/deleted IDs (such as
// 16900106/16910207) and unrendered chapter-1 branches (16100121..16100123) are filtered out.
func (m *ConfigManager) NormalMainlineExitUnlocks(sectionID int32) (sameChapter []int32, crossChapter []int32, hasExit bool) {
	if m == nil || sectionID <= 0 {
		return nil, nil, false
	}
	srcCfg, ok := m.GetSection(sectionID)
	if !ok || srcCfg == nil {
		return nil, nil, false
	}
	srcMain, srcHard := isMainlineChapterID(srcCfg.Chapter)
	if !srcMain || srcHard {
		return nil, nil, false
	}
	rawTargets, okExit := m.MapEventExitUnlockIDs(sectionID)
	if !okExit {
		return nil, nil, false
	}
	for _, targetID := range rawTargets {
		targetCfg, tok := m.GetSection(targetID)
		if !tok || targetCfg == nil {
			continue
		}
		tMain, tHard := isMainlineChapterID(targetCfg.Chapter)
		if !tMain || tHard {
			continue
		}
		if targetCfg.BranchType != 0 && targetCfg.SectionType != 2 && !MainlineChapterHasRenderedSection(targetCfg.Chapter, targetID) {
			continue
		}
		if targetCfg.Chapter == srcCfg.Chapter {
			sameChapter = append(sameChapter, targetID)
		} else {
			crossChapter = append(crossChapter, targetID)
		}
	}
	return sameChapter, crossChapter, true
}

// NormalMainlineSameChapterUnlockerBattles returns the same-chapter normal-mainline
// battle/trial section IDs whose MapeventData_Xls type=2 exit unlocks targetSectionID.
func (m *ConfigManager) NormalMainlineSameChapterUnlockerBattles(targetSectionID int32) []int32 {
	if m == nil || targetSectionID <= 0 {
		return nil
	}
	targetCfg, ok := m.GetSection(targetSectionID)
	if !ok || targetCfg == nil {
		return nil
	}
	isMain, isHard := isMainlineChapterID(targetCfg.Chapter)
	if !isMain || isHard {
		return nil
	}
	var unlockers []int32
	for _, candID := range m.GetChapterSectionIDs(targetCfg.Chapter) {
		candCfg, cok := m.GetSection(candID)
		if !cok || candCfg == nil || candCfg.SectionType == 2 {
			continue
		}
		sameTargets, _, hasExit := m.NormalMainlineExitUnlocks(candID)
		if !hasExit {
			continue
		}
		for _, tid := range sameTargets {
			if tid == targetSectionID {
				unlockers = append(unlockers, candID)
				break
			}
		}
	}
	return unlockers
}
