package config

import (
	"path/filepath"
)

// GuildBuildCost 建设消耗。
type GuildBuildCost struct {
	ItemID  int32 `json:"itemid"`
	CostNum int32 `json:"costnum"`
}

// GuildBuildReward 建设奖励。
type GuildBuildReward struct {
	ItemID    int32 `json:"itemid"`
	RewardNum int32 `json:"rewardnum"`
}

// GuildBuildConfig 对应 GuildbuildData_Xls（2 行，id 即建设类型 1 与 2）。
// 真源：client_dump/lua/Game/Excel/GuildbuildData_Xls.lua。
type GuildBuildConfig struct {
	ID                 int32              `json:"id"`
	Num                int32              `json:"num"`
	Item               []GuildBuildCost   `json:"item"`
	Icon               string             `json:"icon"`
	PlayerReward       []GuildBuildReward `json:"playerReward"`
	PlayerContribution int32              `json:"playerContribution"`
	GuildContribution  int32              `json:"guildContribution"`
	GuildExp           int32              `json:"guildExp"`
}

func (m *ConfigManager) loadGuildBuildTableLocked(actualDir string) error {
	var builds map[int32]*GuildBuildConfig
	if err := loadHomeTable(filepath.Join(actualDir, "GuildbuildData_Xls.json"), &builds, "GuildbuildData_Xls", 2); err != nil {
		return err
	}
	m.guildBuilds = builds
	return nil
}

// GetGuildBuildConfig 按建设 ID (1 或 2) 获取公会建设配置。
func (m *ConfigManager) GetGuildBuildConfig(id int32) (*GuildBuildConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.guildBuilds[id]
	return cfg, ok
}
