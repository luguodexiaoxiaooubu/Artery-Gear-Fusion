package config

import (
	"log"
	"path/filepath"
	"sync"
)

const (
	// sysCfgEquipMaxIntensifyLevel：装备最大强化等级（99900053.data1 = 15）。
	sysCfgEquipMaxIntensifyLevel int32 = 99900053
	// sysCfgEquipComposeRepeatAttrForbid：装备合成重复词条禁止合成开关（99900196.data1 == 1 为禁止；0 为允许并重掷）。
	sysCfgEquipComposeRepeatAttrForbid int32 = 99900196
	// sysCfgEquipComposeSameSuitOnly：装备合成限同歼灭套装类型开关（99900197.data1 == 1 为仅限同 EquipSuit.Type；0 为允许不同套装）。
	sysCfgEquipComposeSameSuitOnly int32 = 99900197
	// sysCfgEquipResearchSwitch：科研舰装备研究功能开关（99900279.data1 == 1 为开启）。
	sysCfgEquipResearchSwitch int32 = 99900279
)

// EquipFusionConfig 对应 EquipfusionData_Xls：装备合成（副词条替换与经验转移）消耗表。
type EquipFusionConfig struct {
	ID          int32   `json:"id"`
	Star        int32   `json:"star"`
	Type        int32   `json:"type"`
	MainCostID  int32   `json:"mainCostID"`
	ExtraCostID int32   `json:"extraCostID"`
	ExpCostID   int32   `json:"expCostID"`
	ChangeStar  []int32 `json:"changeStar"`
}

// AllowsSlaveQuality 校验材料装备副词条品质是否在 changeStar 允许集合内。
func (c *EquipFusionConfig) AllowsSlaveQuality(q int32) bool {
	if c == nil || len(c.ChangeStar) == 0 {
		return false
	}
	for _, s := range c.ChangeStar {
		if s == q {
			return true
		}
	}
	return false
}

type equipFusionKey struct {
	star      int32
	equipType int32
}

var (
	equipFusionOnce sync.Once
	equipFusionMap  map[equipFusionKey]*EquipFusionConfig
	equipFusionErr  error
)

func initEquipFusion() {
	dir, err := resolveAGConfigDir()
	if err != nil {
		equipFusionErr = err
		return
	}
	raw := make(map[int32]*EquipFusionConfig)
	if loadErr := loadJSONMap(filepath.Join(dir, "EquipfusionData_Xls.json"), &raw); loadErr != nil {
		equipFusionErr = loadErr
		log.Printf("[CONFIG] EquipfusionData 未加载（%v）", loadErr)
		return
	}
	byKey := make(map[equipFusionKey]*EquipFusionConfig, len(raw))
	for _, row := range raw {
		if row == nil || row.Star <= 0 || row.Type <= 0 {
			continue
		}
		byKey[equipFusionKey{star: row.Star, equipType: row.Type}] = row
	}
	equipFusionMap = byKey
}

func cloneEquipFusionConfig(cfg *EquipFusionConfig) (*EquipFusionConfig, bool) {
	if cfg == nil {
		return nil, false
	}
	copyCfg := *cfg
	copyCfg.ChangeStar = append([]int32(nil), cfg.ChangeStar...)
	return &copyCfg, true
}

// GetEquipFusion 按（主装备星级, 主装备部位类型）取装备合成消耗及材料门槛配置。
// 优先读所属 ConfigManager 实例随 LoadAllConfigs 载入的 equipFusionMap，仅当 m == nil
// 或未通过 ConfigManager 加载时回落包级 Once 兜底，避免热重载仍读进程首调快照。
func (m *ConfigManager) GetEquipFusion(star, equipType int32) (*EquipFusionConfig, bool) {
	key := equipFusionKey{star: star, equipType: equipType}
	if m != nil {
		m.mu.RLock()
		table := m.equipFusionMap
		loaded := m.isLoaded
		m.mu.RUnlock()
		if table != nil {
			return cloneEquipFusionConfig(table[key])
		}
		if loaded {
			return nil, false
		}
	}
	equipFusionOnce.Do(initEquipFusion)
	if equipFusionErr != nil || len(equipFusionMap) == 0 {
		return nil, false
	}
	return cloneEquipFusionConfig(equipFusionMap[key])
}

// EquipMaxIntensifyLevel 返回装备最大强化等级（99900053.data1，配表缺失时回退 15）。
func (m *ConfigManager) EquipMaxIntensifyLevel() int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if cfg, ok := m.systemConfigs[sysCfgEquipMaxIntensifyLevel]; ok && cfg != nil {
		if v := cfg.Data1Int(); v > 0 {
			return v
		}
	}
	return 15
}

// IsEquipResearchEnabled 返回科研舰装备研究功能开关状态（SystemconfigData_Xls[99900279].data1 == 1）。
func (m *ConfigManager) IsEquipResearchEnabled() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.systemConfigs[sysCfgEquipResearchSwitch]
	if !ok || cfg == nil {
		return true
	}
	return cfg.Data1Int() == 1
}

// IsEquipComposeRepeatAttrForbidden 返回装备合成是否禁止副装备含与主装备主属性重复词条
// （SystemconfigData_Xls[99900196].data1 == 1 为禁止，0 为允许并按副装备星级池重掷；
// 对齐客户端 mt.lua:3645 EQUIPSYNTHESIS_REPEATATTR.CLOSE=1 与 EquipDataManager.lua:919）。
func (m *ConfigManager) IsEquipComposeRepeatAttrForbidden() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.systemConfigs[sysCfgEquipComposeRepeatAttrForbid]
	if !ok || cfg == nil {
		return false
	}
	return cfg.Data1Int() == 1
}

// IsEquipComposeSameSuitOnly 返回装备合成是否限定同歼灭套装类型（EquipSuit.Type 相同）
// （SystemconfigData_Xls[99900197].data1 == 1 为仅限同类型，0 为允许跨套装合成；
// 对齐客户端 mt.lua:3655 EQUIPSYNTHESIS_DIFSUIT.CLOSE=1 与 UIEquipBagCtrl.lua:403-419）。
func (m *ConfigManager) IsEquipComposeSameSuitOnly() bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.systemConfigs[sysCfgEquipComposeSameSuitOnly]
	if !ok || cfg == nil {
		return false
	}
	return cfg.Data1Int() == 1
}
