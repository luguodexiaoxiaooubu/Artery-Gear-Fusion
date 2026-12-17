package config

import (
	"fmt"
	"path/filepath"
)

// t79：积分树节点表 TimeeventrewardtreenodesData_Xls（310 行）。
// itemShowId/itemAmount 是节点奖励，nodeCost 是积分消耗，lastNodes 是前置节点。
type RewardTreeNodeConfig struct {
	ID         int32   `json:"id"`
	TreeID     int32   `json:"treeId"`
	ItemShowID int32   `json:"itemShowId"`
	ItemAmount int32   `json:"itemAmount"`
	NodeCost   int32   `json:"nodeCost"`
	LastNodes  []int32 `json:"lastNodes"`
	NextNodes  []int32 `json:"nextNodes"`
}

func (m *ConfigManager) loadRewardTreeTablesLocked(actualDir string) error {
	rows := map[int32]*RewardTreeNodeConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "TimeeventrewardtreenodesData_Xls.json"), &rows); err != nil {
		return fmt.Errorf("failed to load TimeeventrewardtreenodesData: %w", err)
	}
	m.rewardTreeNodes = rows
	return nil
}

func (m *ConfigManager) GetRewardTreeNode(id int32) (*RewardTreeNodeConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	n, ok := m.rewardTreeNodes[id]
	return n, ok
}
