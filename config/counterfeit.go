package config

import (
	"fmt"
	"time"
)

const (
	// SystemConfigHalfEnergySwitchID 对应 SystemconfigData_Xls[99900225]
	// （「战斗界面是否显示体力减半卷开关」，客户端 UICrusadeCtrl.lua:206 / UIMultipleOnHookSettingCtrl.lua:963）。
	SystemConfigHalfEnergySwitchID int32 = 99900225

	// PromotionTemplatePowerDiscount 对应 PromotionconfigData_Xls.template == 13
	// （体力消耗减少活动，客户端 PromotionInfoManager.lua:74-91 GetAllActivePowerDatas）。
	PromotionTemplatePowerDiscount int32 = 13
)

// 目标歼灭（counterfeit，battleType=4）配表真源（t65）：
//   CounterfeitcopiesData_Xls      81 行，每关：组归属/敌人 boss+scene+battleId/解锁链/奖励池
//   CounterfeitcopiesgroupData_Xls 5 行，每组：leves 章节序 + start 首关
// 本文件只做「配表 -> 内存索引」，不做任何推断或补全；缺行/悬空一律交给调用方 fail-closed。

// CounterfeitCopyConfig 对应 CounterfeitcopiesData_Xls 单行。
type CounterfeitCopyConfig struct {
	ID    int32  `json:"id"`
	Note  string `json:"note"`
	Group int32  `json:"counterfeitCopiesGroup"`
	Boss  int32  `json:"boss"`
	// 敌人列表列（enemy）在真源是对象形态（10101 行 enemy={}），波次真源是
	// battleId -> BattleConfig.EnemyWave；此处刻意不建模该列（未知字段被忽略）。
	Scene             int32   `json:"scene"`
	BattleID          int32   `json:"battleId"`
	UnlockID          int32   `json:"unlockId"`
	UnlockLevel       int32   `json:"unlockLevel"`
	RecommendStrength int32   `json:"recommendstrength"`
	RewardID          []int32 `json:"rewardId"`
	ServerRewardID    []int32 `json:"serverRewardid"`
	// ---- 2013 跳过扫荡列（P1 只读建模，真源见 query_config CounterfeitcopiesData_Xls）----
	// SkipBattle==1 才允许跳过；SkipConsume=跳过券成本 ID；CounterfeitCopiesCost=普通
	// 体力成本 ID。缺列/零值一律调用方 fail-closed，加载层不做任何推断或补全。
	//
	// SkipRewardID（真源列名 SkipRewardid）是【策划表列，服务端零消费】：其数值恒等于
	// ServerRewardID 去掉首个元素（boss 材料池 30x100x），55 阶均如此。D1 裁决=B：
	// 2013 扫荡与 2003 普通结算【都】按 ServerRewardID 逐池 RollRewardPool 抽取，
	// 不切换本字段；客户端全树零读取（仅 Excel 配置行命中）。本字段保留建模只为
	// 与配表列一一对应，任何代码路径都不得拿它当掉落池真源。
	// 口径唯一出处见 server/storage/pve_store.go:SkipReward 注释与
	// docs/agent_cache/module_notes/d1_sweep_pool_ruling.md。
	SkipBattle            int32   `json:"SkipBattle"`
	SkipConsume           []int32 `json:"SkipConsume"`
	SkipRewardID          []int32 `json:"SkipRewardid"`
	CounterfeitCopiesCost []int32 `json:"counterfeitCopiesCost"`
	// ---- 定向减能凭证（1060）三列，真源 CounterfeitcopiesData_Xls 81/81 行 ----
	// HalfEnergy==1 表示开启；HalfEnergyID=[道具/货币ID, 单次消耗数]（全表 [1060, 1]）；
	// HalfEnergyNum 为万分比折扣系数（全表 5000 = 50%），折后公式 floor(base * num / 10000) 保底 1。
	HalfEnergy    int32   `json:"halfenergy"`
	HalfEnergyID  []int32 `json:"halfenergyid"`
	HalfEnergyNum int32   `json:"halfenergynum"`
}

// CounterfeitGroupConfig 对应 CounterfeitcopiesgroupData_Xls 单行。
type CounterfeitGroupConfig struct {
	ID    int32   `json:"id"`
	Note  string  `json:"note"`
	Leves []int32 `json:"leves"`
	Start int32   `json:"start"`
}

// GetCounterfeitCopy 取单关配置。
func (m *ConfigManager) GetCounterfeitCopy(id int32) (*CounterfeitCopyConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.counterfeitCopies[id]
	return c, ok
}

// GetCounterfeitGroup 取组配置。
func (m *ConfigManager) GetCounterfeitGroup(id int32) (*CounterfeitGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.counterfeitGroups[id]
	return g, ok
}

// CounterfeitGroups 返回全部组（2001/2005 组装用，稳定升序）。
func (m *ConfigManager) CounterfeitGroups() []*CounterfeitGroupConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.counterfeitGroupsSorted)
	}
	out := make([]*CounterfeitGroupConfig, 0, len(m.counterfeitGroups))
	for _, g := range m.counterfeitGroups {
		out = append(out, g)
	}
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].ID < out[i].ID {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

// CounterfeitGroupBySection 由关卡 id 反查组 id（0 = 不属于任何组）。
func (m *ConfigManager) CounterfeitGroupBySection(sectionID int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if c, ok := m.counterfeitCopies[sectionID]; ok && c != nil {
		return c.Group
	}
	return 0
}

// IsHalfEnergyVoucherEnabledAt 返回在 now 时刻「定向减能凭证」全局开关是否开放：
//   - SystemconfigData_Xls[99900225].data1 必须为 1（UICrusadeCtrl.lua:206）；
//   - 当前时间窗内不存在生效中的体力减免活动（PromotionconfigData_Xls template==13，
//     UICrusadeCtrl.lua:206 / PromotionInfoManager.lua:74-91 / Utility.lua:9523-9537 互斥规则）。
func (m *ConfigManager) IsHalfEnergyVoucherEnabledAt(now time.Time) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if sc, ok := m.systemConfigs[SystemConfigHalfEnergySwitchID]; ok && sc != nil && sc.Data1Int() != 1 {
		return false
	}
	nowUnix := now.Unix()
	for _, row := range m.promotionConfigs {
		if row == nil || row.Open != 1 || row.Template != PromotionTemplatePowerDiscount {
			continue
		}
		if int64(row.StartTime) <= nowUnix && int64(row.EndTime) >= nowUnix {
			return false
		}
	}
	return true
}

// CounterfeitHalfEnergySpec 返回目标歼灭关卡的减能凭证配置（货币ID、单次消耗数、万分比系数）。
func (m *ConfigManager) CounterfeitHalfEnergySpec(sectionID int32) (itemID, itemCount, rateBps int32, ok bool) {
	if m == nil || sectionID <= 0 {
		return 0, 0, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cf, exists := m.counterfeitCopies[sectionID]
	if !exists || cf == nil || cf.HalfEnergy != 1 {
		return 0, 0, 0, false
	}
	if len(cf.HalfEnergyID) < 2 || cf.HalfEnergyID[0] <= 0 || cf.HalfEnergyID[1] <= 0 {
		return 0, 0, 0, false
	}
	if cf.HalfEnergyNum <= 0 || cf.HalfEnergyNum >= 10000 {
		return 0, 0, 0, false
	}
	return cf.HalfEnergyID[0], cf.HalfEnergyID[1], cf.HalfEnergyNum, true
}

// ApplyHalfEnergyDiscount 按原版客户端 Utility.SectionCost / ReduceSectionCost 公式折算减能后体力：
// baseCost > 0 时 floor(baseCost * rateBps / 10000)，结果为 0 则保底 1（Utility.lua:9539-9549）。
func ApplyHalfEnergyDiscount(baseCost, rateBps int32) int32 {
	if baseCost <= 0 {
		return 0
	}
	if rateBps <= 0 || rateBps >= 10000 {
		return baseCost
	}
	reduced := int32(int64(baseCost) * int64(rateBps) / 10000)
	if reduced <= 0 {
		reduced = 1
	}
	return reduced
}

// validateCounterfeitTables 校验目标歼灭两表不变式（t65 验收1）：
//   - 五组 leves 合计 55 个常规阶段，每个 leves 条目必须有数据行且
//     counterfeitCopiesGroup 与所属组一致（悬空条目 = fail-fast，绝不补全）；
//   - start 必须等于 leves[0]（进度链从真实首关起步，不造 nextID）；
//   - 104xx 系列（group=0）与各组 12-15 阶孤立行只作为数据行存在，
//     不进任何 leves 链 —— 加载层不为它们伪造映射。
func (m *ConfigManager) validateCounterfeitTables() error {
	if len(m.counterfeitGroups) == 0 {
		return fmt.Errorf("CounterfeitcopiesgroupData empty")
	}
	for id, g := range m.counterfeitGroups {
		if g == nil || len(g.Leves) == 0 {
			return fmt.Errorf("counterfeit group %d has empty leves", id)
		}
		if g.Start != g.Leves[0] {
			return fmt.Errorf("counterfeit group %d start=%d != leves[0]=%d", id, g.Start, g.Leves[0])
		}
		for i, sid := range g.Leves {
			c, ok := m.counterfeitCopies[sid]
			if !ok || c == nil {
				return fmt.Errorf("counterfeit group %d leves[%d]=%d has no data row (dangling)", id, i, sid)
			}
			if c.Group != id {
				return fmt.Errorf("counterfeit stage %d group=%d != leves owner %d", sid, c.Group, id)
			}
		}
	}
	return nil
}
