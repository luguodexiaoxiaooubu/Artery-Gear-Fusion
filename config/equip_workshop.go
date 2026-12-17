package config

const (
	// sysCfgEquipRemouldMinStar：洗炼（重塑）装备最低星级限制（99900266.data1 = 6）。
	sysCfgEquipRemouldMinStar int32 = 99900266
	// sysCfgEquipRemouldSwitch：洗炼（重塑）功能是否开启（99900268.data1 == 1）。
	sysCfgEquipRemouldSwitch int32 = 99900268
)

type EquipRemouldCostConfig struct {
	ID      int32 `json:"id"`
	Star    int32 `json:"star"`
	Quality int32 `json:"quality"`
	CostID  int32 `json:"costID"`
}

type EquipRemouldLockCostConfig struct {
	ID      int32 `json:"id"`
	Star    int32 `json:"star"`
	LockNum int32 `json:"lockNum"`
	CostID  int32 `json:"costID"`
}

type EquipRemouldMinValueConfig struct {
	ID       int32  `json:"id"`
	Prop     string `json:"prop"`
	MinValue int32  `json:"minValue"`
}

type EquipRemouldEnergyConfig struct {
	ID     int32 `json:"id"`
	ItemID int32 `json:"itemID"`
	Energy int32 `json:"energy"`
}

func (m *ConfigManager) EquipRemouldCost(star, quality int32) (*EquipRemouldCostConfig, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, row := range m.equipRemouldCosts {
		if row != nil && row.Star == star && row.Quality == quality {
			copy := *row
			return &copy, true
		}
	}
	return nil, false
}

func (m *ConfigManager) EquipRemouldLockCost(star, lockNum int32) (*EquipRemouldLockCostConfig, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, row := range m.equipRemouldLockCosts {
		if row != nil && row.Star == star && row.LockNum == lockNum {
			copy := *row
			return &copy, true
		}
	}
	return nil, false
}

func (m *ConfigManager) EquipRemouldMinValue(propEnum int32) (int32, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for prop, enum := range PropStringEnum {
		if enum != propEnum {
			continue
		}
		for _, row := range m.equipRemouldMinValues {
			if row != nil && row.Prop == prop {
				return row.MinValue, true
			}
		}
	}
	return 0, false
}

func (m *ConfigManager) EquipRemouldEnergy(itemID int32) (int32, bool) {
	if m == nil {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, row := range m.equipRemouldEnergies {
		if row != nil && row.ItemID == itemID {
			return row.Energy, true
		}
	}
	return 0, false
}

// IsEquipRemouldEnabled 返回装备重塑/洗练功能开关状态（SystemconfigData_Xls[99900268].data1 == 1）。
func (m *ConfigManager) IsEquipRemouldEnabled() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.systemConfigs[sysCfgEquipRemouldSwitch]
	if !ok || cfg == nil {
		return true
	}
	return cfg.Data1Int() == 1
}

// EquipRemouldMinStar 返回装备重塑/洗练最低星级门槛（SystemconfigData_Xls[99900266].data1，缺省回退 6）。
func (m *ConfigManager) EquipRemouldMinStar() int32 {
	if m == nil {
		return 6
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if cfg, ok := m.systemConfigs[sysCfgEquipRemouldMinStar]; ok && cfg != nil {
		if v := cfg.Data1Int(); v > 0 {
			return v
		}
	}
	return 6
}
