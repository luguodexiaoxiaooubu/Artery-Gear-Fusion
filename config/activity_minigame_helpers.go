package config

import "sort"

// GetLevelGameByEvent 按 TimeeventData_Xls 主键反查下楼小游戏配表（27→1, 927→2）。
func (afm *ActivityFullManager) GetLevelGameByEvent(eventID int32) (*LevelGameConfig, bool) {
	if afm == nil || eventID <= 0 {
		return nil, false
	}
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	for _, lg := range afm.levelGames {
		if lg != nil && lg.TimeEventID == eventID {
			return lg, true
		}
	}
	return nil, false
}

// ResolveLevelGame 兼容客户端传 TimeeventData.id（27/927）与历史单测传 LevelgameData.id（1/2）。
func (afm *ActivityFullManager) ResolveLevelGame(activityID int32) (*LevelGameConfig, bool) {
	if afm == nil || activityID <= 0 {
		return nil, false
	}
	if lg, ok := afm.GetLevelGameByEvent(activityID); ok && lg != nil {
		return lg, true
	}
	return afm.GetLevelGame(activityID)
}

// GetReasoningGroupByEvent 按 TimeeventData_Xls 主键反查推理沙盘组（33→1, 34→2, 933→3, 934→4）。
func (afm *ActivityFullManager) GetReasoningGroupByEvent(eventID int32) (*ReasoningSandboxGroupConfig, bool) {
	if afm == nil || eventID <= 0 {
		return nil, false
	}
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	for _, grp := range afm.reasoningGroups {
		if grp != nil && grp.EventID == eventID {
			return grp, true
		}
	}
	return nil, false
}

// GetReasoningClue 按线索 id 查 ReasoningcluedataData_Xls（含 OpenType 解锁条件）。
func (afm *ActivityFullManager) GetReasoningClue(id int32) (*ReasoningClueConfig, bool) {
	if afm == nil || id <= 0 {
		return nil, false
	}
	afm.mu.RLock()
	defer afm.mu.RUnlock()
	c, ok := afm.reasoningClues[id]
	return c, ok
}

// AlchemyTaskConfig 对应 client_dump/configs_lua/AlchemytaskData_Xls.lua（37 行）。
type AlchemyTaskConfig struct {
	ID            int32
	PreTasks      []int32
	TaskItems     []AlchemyReward // 提交消耗材料（itemId, count）
	TaskRewards   []AlchemyReward // 提交获得成品（itemId, count）
	DefaultUnlock int32
}

// AlchemyExploreGroupConfig 对应 client_dump/configs_lua/AlchemyexploregroupData_Xls.lua（5 个区域）。
type AlchemyExploreGroupConfig struct {
	ID                   int32
	IncludeExplore       []int32
	AreaUnlockConditions []int32 // ConditionData_Xls.id（1=Void, 118..121=RyzaTask{1,5/12/19/28}）
}

// AlchemyInitialItemConfig 对应 client_dump/configs_lua/AlchemyinitialData_Xls.lua。
type AlchemyInitialItemConfig struct {
	ID        int32
	ItemID    int32
	AlchemyID int32
	Count     int32
}

var (
	alchemyExploreGroupsTable = []AlchemyExploreGroupConfig{
		{ID: 1, IncludeExplore: []int32{1, 2, 3, 4}, AreaUnlockConditions: []int32{1}},
		{ID: 2, IncludeExplore: []int32{5, 6, 7, 8}, AreaUnlockConditions: []int32{118}},
		{ID: 3, IncludeExplore: []int32{9, 10, 11, 12}, AreaUnlockConditions: []int32{119}},
		{ID: 4, IncludeExplore: []int32{13, 14, 15, 16}, AreaUnlockConditions: []int32{120}},
		{ID: 5, IncludeExplore: []int32{17, 18, 19, 20}, AreaUnlockConditions: []int32{121}},
	}

	alchemyInitialItemsTable = []AlchemyInitialItemConfig{
		{ID: 1, ItemID: 10001, AlchemyID: 1, Count: 1},
		{ID: 2, ItemID: 10007, AlchemyID: 1, Count: 1},
	}

	alchemyTasksTable = map[int32]AlchemyTaskConfig{
		1:  {ID: 1, PreTasks: nil, TaskItems: []AlchemyReward{{10001, 2}, {10013, 3}}, TaskRewards: []AlchemyReward{{10050, 1}}, DefaultUnlock: 70000010},
		2:  {ID: 2, PreTasks: []int32{1}, TaskItems: []AlchemyReward{{10034, 1}, {10019, 2}}, TaskRewards: []AlchemyReward{{10051, 1}}},
		3:  {ID: 3, PreTasks: []int32{2}, TaskItems: []AlchemyReward{{10010, 2}, {10001, 3}, {10013, 3}}, TaskRewards: []AlchemyReward{{10006, 2}}},
		4:  {ID: 4, PreTasks: []int32{3}, TaskItems: []AlchemyReward{{10006, 1}, {10007, 2}, {10047, 2}, {10011, 1}}, TaskRewards: []AlchemyReward{{10067, 1}}},
		5:  {ID: 5, PreTasks: []int32{4}, TaskItems: []AlchemyReward{{10067, 1}, {10019, 2}, {10047, 1}}, TaskRewards: []AlchemyReward{{10063, 1}}},
		6:  {ID: 6, PreTasks: []int32{5}, TaskItems: []AlchemyReward{{10021, 5}}, TaskRewards: []AlchemyReward{{10052, 1}}},
		7:  {ID: 7, PreTasks: []int32{6}, TaskItems: []AlchemyReward{{10035, 2}, {10015, 3}}, TaskRewards: []AlchemyReward{{10053, 1}}},
		8:  {ID: 8, PreTasks: []int32{7}, TaskItems: []AlchemyReward{{10001, 2}, {10013, 3}}, TaskRewards: []AlchemyReward{{10050, 1}}},
		9:  {ID: 9, PreTasks: []int32{8}, TaskItems: []AlchemyReward{{10002, 3}, {10024, 4}}, TaskRewards: []AlchemyReward{{10056, 1}}},
		10: {ID: 10, PreTasks: []int32{9}, TaskItems: []AlchemyReward{{10010, 1}, {10023, 3}, {10004, 1}}, TaskRewards: []AlchemyReward{{10022, 2}}},
		11: {ID: 11, PreTasks: []int32{10}, TaskItems: []AlchemyReward{{10022, 1}, {10035, 2}, {10047, 2}}, TaskRewards: []AlchemyReward{{10068, 1}}},
		12: {ID: 12, PreTasks: []int32{11}, TaskItems: []AlchemyReward{{10068, 1}, {10019, 2}, {10046, 2}}, TaskRewards: []AlchemyReward{{10064, 1}}},
		13: {ID: 13, PreTasks: []int32{12}, TaskItems: []AlchemyReward{{10035, 2}, {10015, 3}}, TaskRewards: []AlchemyReward{{10053, 1}}},
		14: {ID: 14, PreTasks: []int32{13}, TaskItems: []AlchemyReward{{10025, 2}, {10023, 1}}, TaskRewards: []AlchemyReward{{10055, 1}}},
		15: {ID: 15, PreTasks: []int32{14}, TaskItems: []AlchemyReward{{10001, 2}, {10013, 3}}, TaskRewards: []AlchemyReward{{10050, 1}}},
		16: {ID: 16, PreTasks: []int32{15}, TaskItems: []AlchemyReward{{10009, 2}, {10026, 2}}, TaskRewards: []AlchemyReward{{10062, 2}}},
		17: {ID: 17, PreTasks: []int32{16}, TaskItems: []AlchemyReward{{10011, 1}, {10026, 2}, {10005, 2}}, TaskRewards: []AlchemyReward{{10039, 2}}},
		18: {ID: 18, PreTasks: []int32{17}, TaskItems: []AlchemyReward{{10039, 1}, {10046, 2}}, TaskRewards: []AlchemyReward{{10069, 1}}},
		19: {ID: 19, PreTasks: []int32{18}, TaskItems: []AlchemyReward{{10069, 1}, {10018, 2}, {10045, 2}, {10047, 2}}, TaskRewards: []AlchemyReward{{10065, 1}}},
		20: {ID: 20, PreTasks: []int32{19}, TaskItems: []AlchemyReward{{10034, 1}, {10019, 2}}, TaskRewards: []AlchemyReward{{10051, 1}}},
		21: {ID: 21, PreTasks: []int32{20}, TaskItems: []AlchemyReward{{10024, 2}, {10023, 1}, {10046, 2}}, TaskRewards: []AlchemyReward{{10057, 1}}},
		22: {ID: 22, PreTasks: []int32{21}, TaskItems: []AlchemyReward{{10009, 1}, {10007, 2}, {10043, 2}}, TaskRewards: []AlchemyReward{{10054, 1}}},
		23: {ID: 23, PreTasks: []int32{22}, TaskItems: []AlchemyReward{{10027, 2}, {10046, 1}}, TaskRewards: []AlchemyReward{{10059, 1}}},
		24: {ID: 24, PreTasks: []int32{23}, TaskItems: []AlchemyReward{{10025, 5}, {10003, 1}, {10030, 1}, {10033, 1}}, TaskRewards: []AlchemyReward{{10060, 1}}},
		25: {ID: 25, PreTasks: []int32{24}, TaskItems: []AlchemyReward{{10038, 1}, {10043, 1}, {10021, 2}}, TaskRewards: []AlchemyReward{{10058, 1}}},
		26: {ID: 26, PreTasks: []int32{25}, TaskItems: []AlchemyReward{{10029, 1}, {10028, 2}, {10002, 2}, {10017, 2}}, TaskRewards: []AlchemyReward{{10012, 2}}},
		27: {ID: 27, PreTasks: []int32{26}, TaskItems: []AlchemyReward{{10012, 1}, {10046, 1}, {10047, 2}}, TaskRewards: []AlchemyReward{{10070, 1}}},
		28: {ID: 28, PreTasks: []int32{27}, TaskItems: []AlchemyReward{{10070, 1}, {10062, 1}, {10046, 1}}, TaskRewards: []AlchemyReward{{10066, 1}}},
		29: {ID: 29, PreTasks: []int32{28}, TaskItems: []AlchemyReward{{10025, 5}, {10003, 1}, {10030, 1}, {10033, 1}}, TaskRewards: []AlchemyReward{{10060, 1}}},
		30: {ID: 30, PreTasks: []int32{29}, TaskItems: []AlchemyReward{{10010, 1}, {10047, 8}, {10023, 2}}, TaskRewards: []AlchemyReward{{10061, 2}}},
		31: {ID: 31, PreTasks: []int32{30}, TaskItems: []AlchemyReward{{10061, 1}, {10045, 6}}, TaskRewards: []AlchemyReward{{10049, 1}}},
		32: {ID: 32, PreTasks: []int32{31}, TaskItems: []AlchemyReward{{10046, 1}, {10048, 6}, {10047, 2}, {10005, 2}}, TaskRewards: []AlchemyReward{{10071, 1}}},
		33: {ID: 33, PreTasks: []int32{32}, TaskItems: []AlchemyReward{{10067, 1}, {10068, 1}, {10069, 1}, {10070, 1}, {10071, 1}}, TaskRewards: []AlchemyReward{{10072, 1}}},
		34: {ID: 34, PreTasks: []int32{4}, TaskItems: []AlchemyReward{{10006, 1}, {10007, 2}, {10047, 2}, {10011, 1}}, TaskRewards: []AlchemyReward{{10067, 1}}},
		35: {ID: 35, PreTasks: []int32{34, 11}, TaskItems: []AlchemyReward{{10022, 1}, {10035, 2}, {10047, 2}}, TaskRewards: []AlchemyReward{{10068, 1}}},
		36: {ID: 36, PreTasks: []int32{35, 18}, TaskItems: []AlchemyReward{{10039, 1}, {10046, 2}}, TaskRewards: []AlchemyReward{{10069, 1}}},
		37: {ID: 37, PreTasks: []int32{27, 36}, TaskItems: []AlchemyReward{{10012, 1}, {10046, 1}, {10047, 2}}, TaskRewards: []AlchemyReward{{10070, 1}}},
	}
)

// GetAlchemyTask 按任务 ID 查 AlchemytaskData_Xls（1..37）。
func GetAlchemyTask(id int32) (*AlchemyTaskConfig, bool) {
	row, ok := alchemyTasksTable[id]
	if !ok {
		return nil, false
	}
	cp := row
	return &cp, true
}

// AlchemyTaskIDs 返回全部炼金任务 ID 升序列表（1..37）。
func AlchemyTaskIDs() []int32 {
	ids := make([]int32, 0, len(alchemyTasksTable))
	for id := range alchemyTasksTable {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// AlchemyExploreGroups 返回全部 5 个探险区域配置。
func AlchemyExploreGroups() []AlchemyExploreGroupConfig {
	out := make([]AlchemyExploreGroupConfig, len(alchemyExploreGroupsTable))
	copy(out, alchemyExploreGroupsTable)
	return out
}

// AlchemyInitialItems 返回指定炼金系统 ID 的初始材料列表。
func AlchemyInitialItems(alchemyID int32) []AlchemyInitialItemConfig {
	out := make([]AlchemyInitialItemConfig, 0, len(alchemyInitialItemsTable))
	for _, row := range alchemyInitialItemsTable {
		if row.AlchemyID == alchemyID {
			out = append(out, row)
		}
	}
	return out
}
