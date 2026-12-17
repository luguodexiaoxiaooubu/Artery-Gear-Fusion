package config

import (
	"path/filepath"
	"sort"
	"time"
)

// BattlePassNewGroupConfig 对应 BattlepassnewgroupData_Xls.json。
type BattlePassNewGroupConfig struct {
	ID                 int32             `json:"id"`
	ContainPass        LooseIntList      `json:"containPass"`
	LevelCost          int32             `json:"levelCost"`
	PassTask           int32             `json:"passTask"`
	PassbuyStore       int32             `json:"passbuyStore"`
	PassStore          LooseIntList      `json:"passStore"`
	BpShopTopPanel     IntListList       `json:"bpShopTopPanel"`
	BpShopTopBg        string            `json:"bpShopTopBg"`
	AdBg               string            `json:"adBg"`
	ExpID              int32             `json:"expId"`
	PassBg             string            `json:"passBg"`
	PassRewardBg       string            `json:"passRewardBg"`
	OpenTime           int64             `json:"openTime"`
	EndTime            int64             `json:"endTime"`
	PassBanner         string            `json:"passBanner"`
	AchieveLevels      int32             `json:"achieveLevels"`
	SuperReward1       int32             `json:"superReward1"`
	SuperRewardAmount1 int32             `json:"superRewardAmount1"`
	SuperReward2       int32             `json:"superReward2"`
	SuperRewardAmount2 int32             `json:"superRewardAmount2"`
	SuperReward3       int32             `json:"superReward3"`
	SuperRewardAmount3 int32             `json:"superRewardAmount3"`
	SuperRewardi18n    string            `json:"superRewardi18n"`
	BasicGoodsID       int32             `json:"basicGoodsId"`
	AdvanceGoodsID     int32             `json:"advanceGoodsId"`
	ExtraGoodsID       int32             `json:"extraGoodsId"`
	OfflineCycle       *OfflinePassCycle `json:"-"`
}

// BattlePassNewConfig 对应 BattlepassnewData_Xls.json。
type BattlePassNewConfig struct {
	ID           int32  `json:"id"`
	PassTitle    string `json:"passTitle"`
	PassType     int32  `json:"passType"`
	PassIcon     string `json:"passIcon"`
	PurchaseCost int32  `json:"purchaseCost"`
	CashCost     int32  `json:"cashCost"`
	PassID       int32  `json:"passId"`
	PassGoodsID  int32  `json:"passGoodsId"`
	ExtraMoney   int32  `json:"extraMoney"`
}

// BattlePassNewLevelConfig 对应 BattlepassnewlevelData_Xls.json。
type BattlePassNewLevelConfig struct {
	ID         int32             `json:"id"`
	LevelNum   int32             `json:"levelNum"`
	PassLevel  string            `json:"passLevel"`
	BelongPass int32             `json:"belongPass"`
	RequireExp int32             `json:"requireExp"`
	WetherBest int32             `json:"wetherBest"`
	Reward     []EventTaskReward `json:"reward"`
}

// BattlePassNewTaskConfig 对应 BattlepassnewtaskData_Xls.json。
type BattlePassNewTaskConfig struct {
	ID            int32             `json:"id"`
	IDGroup       int32             `json:"idGroup"`
	Type          int32             `json:"type"` // 701=每日, 702=每周
	TaskSort      int32             `json:"taskSort"`
	FunType       int32             `json:"funType"`
	Parameter     LooseIntList      `json:"parameter"`
	Title         string            `json:"title"`
	Rewards       []EventTaskReward `json:"rewards"`
	PublisherIcon string            `json:"publisher_icon"`
	PublisherName string            `json:"publisher_name"`
}

// loadBattlePassNewConfigs 加载新版通行证 4 张表并建立反查索引。
func (m *ConfigManager) loadBattlePassNewConfigs(actualDir string) error {
	tabs := []error{
		loadHomeTable(filepath.Join(actualDir, "BattlepassnewgroupData_Xls.json"), &m.battlePassNewGroups, "BattlepassnewgroupData_Xls", 1),
		loadHomeTable(filepath.Join(actualDir, "BattlepassnewData_Xls.json"), &m.battlePassNewPasses, "BattlepassnewData_Xls", 3),
		loadHomeTable(filepath.Join(actualDir, "BattlepassnewlevelData_Xls.json"), &m.battlePassNewLevels, "BattlepassnewlevelData_Xls", 40),
		loadHomeTable(filepath.Join(actualDir, "BattlepassnewtaskData_Xls.json"), &m.battlePassNewTasks, "BattlepassnewtaskData_Xls", 1),
	}
	for _, err := range tabs {
		if err != nil {
			return err
		}
	}

	// 索引：passID -> 等级行切片（按 LevelNum 升序）
	m.battlePassNewLevelsByPass = make(map[int32][]*BattlePassNewLevelConfig, len(m.battlePassNewPasses))
	for _, lv := range m.battlePassNewLevels {
		if lv == nil {
			continue
		}
		m.battlePassNewLevelsByPass[lv.BelongPass] = append(m.battlePassNewLevelsByPass[lv.BelongPass], lv)
	}
	for pid := range m.battlePassNewLevelsByPass {
		rows := m.battlePassNewLevelsByPass[pid]
		sort.Slice(rows, func(i, j int) bool { return rows[i].LevelNum < rows[j].LevelNum })
	}

	// 索引：groupID -> 任务列表（按 TaskSort 升序）
	m.battlePassNewTasksByGroup = make(map[int32][]*BattlePassNewTaskConfig)
	for _, t := range m.battlePassNewTasks {
		if t == nil {
			continue
		}
		m.battlePassNewTasksByGroup[t.IDGroup] = append(m.battlePassNewTasksByGroup[t.IDGroup], t)
	}
	for gid := range m.battlePassNewTasksByGroup {
		rows := m.battlePassNewTasksByGroup[gid]
		sort.Slice(rows, func(i, j int) bool { return rows[i].TaskSort < rows[j].TaskSort })
	}

	return nil
}

// GetBattlePassNewGroup 获取指定组配置。
func (m *ConfigManager) GetBattlePassNewGroup(id int32) (*BattlePassNewGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.battlePassNewGroups[id]
	if !ok || g == nil {
		return nil, false
	}
	cp := *g
	if g.ContainPass != nil {
		cp.ContainPass = append(LooseIntList(nil), g.ContainPass...)
	}
	if g.PassStore != nil {
		cp.PassStore = append(LooseIntList(nil), g.PassStore...)
	}
	if g.BpShopTopPanel != nil {
		cp.BpShopTopPanel = make(IntListList, len(g.BpShopTopPanel))
		for i, row := range g.BpShopTopPanel {
			if row != nil {
				cp.BpShopTopPanel[i] = append([]int32(nil), row...)
			}
		}
	}
	if g.OfflineCycle != nil {
		cyc := *g.OfflineCycle
		cp.OfflineCycle = &cyc
	}
	return &cp, true
}

// BattlePassNewGroupIDs 返回所有新版通行证组 ID（升序）。
func (m *ConfigManager) BattlePassNewGroupIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.battlePassNewGroupIDsSorted)
	}
	return sortedMapKeys(m.battlePassNewGroups)
}

// GetBattlePassNew 获取指定档位通行证配置。
func (m *ConfigManager) GetBattlePassNew(id int32) (*BattlePassNewConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	p, ok := m.battlePassNewPasses[id]
	if !ok || p == nil {
		return nil, false
	}
	cp := *p
	return &cp, true
}

// BattlePassNewIDsForGroup 返回某组包含的通行证 ID。
func (m *ConfigManager) BattlePassNewIDsForGroup(groupID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.battlePassNewGroups[groupID]
	if !ok || g == nil {
		return nil
	}
	out := make([]int32, len(g.ContainPass))
	copy(out, g.ContainPass)
	return out
}

// BattlePassNewLevelsForPass 返回某通行证的所有等级行（按 LevelNum 升序）。
func (m *ConfigManager) BattlePassNewLevelsForPass(passID int32) []*BattlePassNewLevelConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rows := m.battlePassNewLevelsByPass[passID]
	if len(rows) == 0 {
		return nil
	}
	out := make([]*BattlePassNewLevelConfig, len(rows))
	for i, r := range rows {
		cp := *r
		out[i] = &cp
	}
	return out
}

// GetBattlePassNewTask 获取单条任务配置。
func (m *ConfigManager) GetBattlePassNewTask(id int32) (*BattlePassNewTaskConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	t, ok := m.battlePassNewTasks[id]
	if !ok || t == nil {
		return nil, false
	}
	cp := *t
	return &cp, true
}

// BattlePassNewTasksForGroup 返回某组关联的任务列表。
func (m *ConfigManager) BattlePassNewTasksForGroup(taskGroupID int32) []*BattlePassNewTaskConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rows := m.battlePassNewTasksByGroup[taskGroupID]
	if len(rows) == 0 {
		out := make([]*BattlePassNewTaskConfig, 0, len(m.battlePassNewTasks))
		for _, t := range m.battlePassNewTasks {
			if t != nil {
				cp := *t
				out = append(out, &cp)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].TaskSort < out[j].TaskSort })
		return out
	}
	out := make([]*BattlePassNewTaskConfig, len(rows))
	for i, r := range rows {
		cp := *r
		out[i] = &cp
	}
	return out
}

// ApplyOfflineBattlePassNewCycles 对新版通行证已过期的组套用离线复刻周期。
func (m *ConfigManager) ApplyOfflineBattlePassNewCycles(configDir string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applyOfflineBattlePassNewCyclesLocked(configDir)
}

// applyOfflineBattlePassNewCyclesLocked 是加载器持写锁时使用的内部入口。
// 调用方必须已经持有 m.mu，本函数不会再获取 RWMutex。
func (m *ConfigManager) applyOfflineBattlePassNewCyclesLocked(configDir string) error {
	if m == nil || len(m.battlePassNewGroups) == 0 {
		return nil
	}
	path := OfflinePassCyclePath(configDir)
	now := time.Now()
	ids := make([]int32, 0, len(m.battlePassNewGroups))
	for gid := range m.battlePassNewGroups {
		ids = append(ids, gid)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, gid := range ids {
		g := m.battlePassNewGroups[gid]
		if g == nil {
			continue
		}
		if g.OpenTime <= 0 || g.EndTime <= g.OpenTime {
			continue
		}
		if now.Unix() <= g.EndTime {
			continue
		}
		cyc, _, err := LoadOrCreateOfflinePassCycleForKey(path, OfflinePassCycleKeyNew(g.ID), g.ID, g.OpenTime, g.EndTime, now)
		if err != nil {
			return err
		}
		start, end := cyc.Window()
		g.OfflineCycle = &cyc
		g.OpenTime = start
		g.EndTime = end
	}
	return nil
}
