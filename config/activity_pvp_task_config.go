// t3 M08 PVP 活动任务表（ActivitytaskData_Xls）服务端化加载。
//
// 真源：server/data/config/ActivitytaskData_Xls.json（70 行，字段完整且已被导出管线
// 解析成真实数组，与 Ninetask 三表的截断字符串不同）。
// 字段实测样本（id=120011「竞技场每日」）：
//
//	{id:120011, groupId:120010, taskSort:1, funType:46, parameter:[1],
//	 rewards:[{itemid:1009,rewardnum:80}], fresh:1, cdShow:1, ...}
//
// 只声明业务需要的列：title/desc/name/groupTitle 供客户端红点与排序使用，
// parameter 走 LooseIntList（同时兼容数组与残缺字符串形态），
// rewards 已是 [{itemid,rewardnum}] 数组，直接复用 TaskRewardEntry。
package config

import (
	"fmt"
	"path/filepath"
	"sort"
)

// ActivityPvpTaskConfig 是 ActivitytaskData_Xls 单行（PVP 活动任务，8013/8014）。
type ActivityPvpTaskConfig struct {
	ID         int32             `json:"id"`
	GroupID    int32             `json:"groupId"`
	TaskSort   int32             `json:"taskSort"`
	FunType    int32             `json:"funType"`
	Parameter  LooseIntList      `json:"parameter"`
	Rewards    []TaskRewardEntry `json:"rewards"`
	Fresh      int32             `json:"fresh"`
	CdShow     int32             `json:"cdShow"`
	Name       string            `json:"name"`
	Title      string            `json:"title"`
	Desc       string            `json:"desc"`
	GroupTitle string            `json:"groupTitle"`
}

func (m *ConfigManager) loadActivityPvpTaskTableLocked(actualDir string) error {
	tasks := map[int32]*ActivityPvpTaskConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "ActivitytaskData_Xls.json"), &tasks); err != nil {
		return fmt.Errorf("failed to load ActivitytaskData: %w", err)
	}
	m.activityPvpTasks = tasks
	return nil
}

// GetActivityPvpTask 返回单条 PVP 活动任务行。
func (m *ConfigManager) GetActivityPvpTask(id int32) (*ActivityPvpTaskConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.activityPvpTasks[id]
	return c, ok
}

// ActivityPvpTaskIDs 返回全部 PVP 活动任务 id（升序，可复现）。
func (m *ConfigManager) ActivityPvpTaskIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.activityPvpTaskIDsSorted)
	}
	out := make([]int32, 0, len(m.activityPvpTasks))
	for id := range m.activityPvpTasks {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// ActivityPvpTaskIDsOfGroup 返回某分组下的任务 id（按 taskSort 再按 id 升序）。
func (m *ConfigManager) ActivityPvpTaskIDsOfGroup(groupID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.activityPvpTaskIDsByGroup[groupID])
	}
	type row struct {
		id   int32
		sort int32
	}
	var rows []row
	for id, c := range m.activityPvpTasks {
		if c == nil || c.GroupID != groupID {
			continue
		}
		rows = append(rows, row{id: id, sort: c.TaskSort})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].sort != rows[j].sort {
			return rows[i].sort < rows[j].sort
		}
		return rows[i].id < rows[j].id
	})
	out := make([]int32, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.id)
	}
	return out
}

// ActivityPvpGroups 返回全部分组 id（升序）。
func (m *ConfigManager) ActivityPvpGroups() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSliceOrNil(m.activityPvpGroupsSorted)
	}
	seen := make(map[int32]struct{}, 8)
	var out []int32
	for _, c := range m.activityPvpTasks {
		if c == nil || c.GroupID <= 0 {
			continue
		}
		if _, ok := seen[c.GroupID]; ok {
			continue
		}
		seen[c.GroupID] = struct{}{}
		out = append(out, c.GroupID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
