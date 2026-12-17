package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
)

// EventRandomPoolGroupConfig 对应 EventrandompoolgroupData_Xls（随机商店/抽奖轮次组）。
type EventRandomPoolGroupConfig struct {
	ID            int32        `json:"id"`
	NormalTurn    LooseIntList `json:"normalTurn"`    // 常规轮次奖池 ID 列表 [1, 2, 3, 4, 5, 6]
	FinalTurn     int32        `json:"finalTurn"`     // 终极轮次奖池 ID (7)
	OneCostAmount int32        `json:"oneCostAmount"` // 单次抽奖消耗 ID (指向 ItemcostData_Xls)
}

// EventRandomPoolConfig 对应 EventrandompoolData_Xls（各轮次奖池条目及初始库存）。
type EventRandomPoolConfig struct {
	ID            int32 `json:"id"`
	RewardPool    int32 `json:"rewardPool"`    // 所属奖池 ID (例如 1)
	ItemType      int32 `json:"itemType"`      // 0: 重要奖励 (IMPORTANT), 1: 普通奖励 (NORMAL)
	DropItemID    int32 `json:"dropItemId"`    // 掉落道具 ID
	DropWeight    int32 `json:"dropWeight"`    // 掉落权重
	DropNum       int32 `json:"dropNum"`       // 每次中奖获得的道具数量
	DropPoolValue int32 `json:"dropPoolValue"` // 初始总库存数量
}

func (m *ConfigManager) loadRandomStoreConfigsLocked(actualDir string) error {
	groups := make(map[int32]*EventRandomPoolGroupConfig)
	items := make(map[int32]*EventRandomPoolConfig)
	byPool := make(map[int32][]*EventRandomPoolConfig)

	groupPath := filepath.Join(actualDir, "EventrandompoolgroupData_Xls.json")
	if err := loadJSONMap(groupPath, &groups); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("failed to load EventrandompoolgroupData_Xls: %w", err)
		}
		log.Printf("[CONFIG] load EventrandompoolgroupData_Xls optional skip: %v", err)
	}

	poolPath := filepath.Join(actualDir, "EventrandompoolData_Xls.json")
	if err := loadJSONMap(poolPath, &items); err != nil {
		if !os.IsNotExist(err) {
			return fmt.Errorf("failed to load EventrandompoolData_Xls: %w", err)
		}
		log.Printf("[CONFIG] load EventrandompoolData_Xls optional skip: %v", err)
	}

	for _, item := range items {
		if item == nil {
			continue
		}
		byPool[item.RewardPool] = append(byPool[item.RewardPool], item)
	}

	for _, list := range byPool {
		sort.Slice(list, func(i, j int) bool {
			return list[i].ID < list[j].ID
		})
	}

	m.randomPoolGroups = groups
	m.randomPoolItems = items
	m.randomPoolItemsByPool = byPool

	log.Printf("[CONFIG] Random store loaded: %d groups, %d pool items across %d pools",
		len(m.randomPoolGroups), len(m.randomPoolItems), len(m.randomPoolItemsByPool))
	return nil
}

// GetRandomPoolGroup 按 groupID 查询随机奖池组配置。
func (m *ConfigManager) GetRandomPoolGroup(groupID int32) (*EventRandomPoolGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.randomPoolGroups[groupID]
	return cfg, ok
}

// GetRandomPoolItems 按 rewardPool ID 获取奖池中的全部道具配置。
func (m *ConfigManager) GetRandomPoolItems(rewardPool int32) []*EventRandomPoolConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.randomPoolItemsByPool[rewardPool]
	out := make([]*EventRandomPoolConfig, len(list))
	copy(out, list)
	return out
}

// ResolveRandomGroupID 把活动 ID 或已有的随机组 ID 解析为有效的 randomGroup ID。
func (m *ConfigManager) ResolveRandomGroupID(actOrGroupID int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.randomPoolGroups[actOrGroupID]; ok {
		return actOrGroupID
	}
	if act, ok := m.activityEvents[actOrGroupID]; ok && len(act.RandomGroup) > 0 {
		rg := act.RandomGroup[0]
		if _, ok := m.randomPoolGroups[rg]; ok {
			return rg
		}
	}
	return actOrGroupID
}

// GetRandomStoreOneCost 获取抽 1 次的消耗代币 ID 与数量。
// 优先复用 ConfigManager.itemCosts 缓存；未加载时按 dir 懒加载一次并缓存，避免每次请求重读全表 JSON。
func (m *ConfigManager) GetRandomStoreOneCost(oneCostAmount int32, dir string) (costItemID, costNum int32, ok bool) {
	if oneCostAmount <= 0 {
		return 0, 0, false
	}
	var costs map[int32]*ItemCostConfig
	if m != nil {
		m.mu.RLock()
		costs = m.itemCosts
		m.mu.RUnlock()
	}
	if costs == nil {
		loaded := map[int32]*ItemCostConfig{}
		err := loadShardedJSONMap(dir, "ItemcostData", &loaded, true,
			"ItemcostData_Xls", "ItemcostData_Xls_1", "ItemcostData_Xls_2")
		if err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				log.Printf("[CONFIG] RandomStore ItemcostData 加载失败: dir=%s err=%v", dir, err)
			}
		} else if len(loaded) > 0 {
			costs = loaded
			if m != nil {
				m.mu.Lock()
				if m.itemCosts == nil {
					m.itemCosts = loaded
				} else {
					costs = m.itemCosts
				}
				m.mu.Unlock()
			}
		}
	}
	if c, has := costs[oneCostAmount]; has && c != nil && len(c.MoneyCost) > 0 {
		return c.MoneyCost[0].ItemID, c.MoneyCost[0].CostNum, true
	}
	return 0, 0, false
}
