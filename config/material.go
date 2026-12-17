package config

import "fmt"

// 数据采集（material，battleType=3，觉醒材料本）配表真源（t166）：
//
//	MaterialData_Xls      43 行：每关组归属/场景/battleId/解锁链/奖励池
//	MaterialgroupData_Xls  3 组：leves 章节序 + start 首关 + unlockDay 星期
//
// 真源为 client_dump/lua/Game/Excel/ 的两张 Lua 表，由 tools 脚本无损导出为
// server/data/config/*.json（t166 验收 1）。本文件只做「配表 -> 内存索引」，
// 不做任何推断或补全；缺行/悬空一律交给调用方 fail-closed。
//
// 【为什么 10030..10039 允许存在而无组】
//
//	MaterialData 里 10030..10039 十行 counterfeitCopiesGroup=0（「爆破金雉」），
//	而 MaterialgroupData 只有 1/2/3 三组。这十行在客户端同样无组可挂
//	（PveDataManager 合并按组 id，无组成员资格即不展示），因此服务端按
//	「有行无组的孤立数据行」加载并允许存在，但绝不把它们塞进任何 leves。
//	反向约束仍然强制：leves 里出现的每一关都必须有数据行且组归属一致。

// MaterialCopyConfig 对应 MaterialData_Xls 单行。
type MaterialCopyConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// Group 对应真源列 counterfeitCopiesGroup（组 id；0 表示孤立数据行）。
	Group             int32  `json:"counterfeitCopiesGroup"`
	Code              string `json:"code"`
	Title             string `json:"title"`
	RecommendStrength int32  `json:"recommendstrength"`
	Boss              int32  `json:"boss"`
	// enemy 列在真源是对象/数组形态且不承载波次；波次真源是
	// battleId -> BattleConfig.EnemyWave。此处刻意不建模该列（未知字段被忽略）。
	Scene                 int32   `json:"scene"`
	BattleID              int32   `json:"battleId"`
	UnlockID              int32   `json:"unlockId"`
	RewardID              []int32 `json:"rewardId"`
	ServerRewardID        []int32 `json:"serverRewardid"`
	CounterfeitCopiesCost []int32 `json:"counterfeitCopiesCost"`
}

// MaterialGroupConfig 对应 MaterialgroupData_Xls 单行。
type MaterialGroupConfig struct {
	ID          int32   `json:"id"`
	Note        string  `json:"note"`
	Leves       []int32 `json:"leves"`
	Start       int32   `json:"start"`
	Section     int32   `json:"section"`
	UnlockDay   []int32 `json:"unlockDay"`
	RewardShowM int32   `json:"rewardShowM"`
	Bg          string  `json:"bg"`
}

// GetMaterialCopy 取单关配置（数据采集关卡 id 空间，如 10010）。
func (m *ConfigManager) GetMaterialCopy(id int32) (*MaterialCopyConfig, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.materiaCopies[id]
	return c, ok
}

// MaterialGroups 返回按 id 升序排列的全部组（2005 AwakeningMateria 装配用）。
//
// 返回的是配置指针的浅拷贝切片：调用方只读，不得修改 Leves 内容。
func (m *ConfigManager) MaterialGroups() []*MaterialGroupConfig {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.materialGroupsSorted)
	}
	return buildSortedNonNilValues(m.materiaGroups, func(v *MaterialGroupConfig) int32 { return v.ID })
}

// validateMaterialTables 校验两表互洽（缺表/悬空一律 fail-fast，绝不臆造）。
//
// 强约束：
//  1. 组表非空，且恰好 3 组（真源 1/2/3；数量变化说明配表被改，必须人工复核）；
//  2. 每组 leves 非空且 start == leves[0]（进度链起点与首关一致）；
//  3. leves 里每一关都必须在 MaterialData 有行，且该行 counterfeitCopiesGroup == 组 id。
//
// 刻意允许：MaterialData 中存在未被任何组引用的孤立数据行（counterfeitCopiesGroup=0，
// 如 10030..10039），它们不进任何进度链。
func (m *ConfigManager) validateMaterialTables() error {
	if len(m.materiaGroups) == 0 {
		return fmt.Errorf("MaterialgroupData empty")
	}
	if len(m.materiaGroups) != 3 {
		return fmt.Errorf("MaterialgroupData has %d groups, want 3 (真源 1/2/3)", len(m.materiaGroups))
	}
	for id, g := range m.materiaGroups {
		if g == nil || len(g.Leves) == 0 {
			return fmt.Errorf("material group %d has empty leves", id)
		}
		if g.Start != g.Leves[0] {
			return fmt.Errorf("material group %d start=%d != leves[0]=%d", id, g.Start, g.Leves[0])
		}
		seen := make(map[int32]struct{}, len(g.Leves))
		for i, sid := range g.Leves {
			if _, dup := seen[sid]; dup {
				return fmt.Errorf("material group %d leves[%d]=%d duplicated", id, i, sid)
			}
			seen[sid] = struct{}{}
			c, ok := m.materiaCopies[sid]
			if !ok || c == nil {
				return fmt.Errorf("material group %d leves[%d]=%d has no MaterialData row (dangling)", id, i, sid)
			}
			if c.Group != id {
				return fmt.Errorf("material stage %d counterfeitCopiesGroup=%d != leves owner %d", sid, c.Group, id)
			}
			if c.Scene <= 0 || c.BattleID <= 0 {
				return fmt.Errorf("material stage %d scene=%d battleId=%d invalid", sid, c.Scene, c.BattleID)
			}
		}
	}
	return nil
}
