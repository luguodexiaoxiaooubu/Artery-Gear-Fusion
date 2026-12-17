package config

// ============================================================================
// CmdID 4013 战姬觉醒（科技）：AwakeData_Xls 加载器（t240）
//
// 数据源：server/data/config/AwakeData_Xls.json（由 tools/lua_excel_to_json.py
// 从 client_dump/lua/Game/Excel/AwakeData_Xls.lua 生成，1332 行 = 222 AG × 6 级）。
//
// 字段语义（客户端 UIAGInfo_TechTabCtrl.lua:423-520 逐项消费）：
//   - level     ：觉醒到本 num 所需战姬等级（客户端锁图标判据 :373/:427）；
//   - cost      ：ItemcostData_Xls id（材料清单由 itemCost 给出，:577-603）；
//   - main      ：主属性名，取值 atk/def/hp/spd/crit/cMul/acc/res/atkVary/
//                 defVary/hpVary/spdVary（数值属性）/ skill（技能觉醒）/ buff；
//   - mainNum   ：主属性数值；main=="skill" 时是 [觉醒前技能overviewId,
//                 觉醒后技能overviewId] 两项（15000103→15000104）；
//   - extra1/2  ：附加固定属性（全表恒为 hp / atk），extraNum1/2 为数值数组。
//
// 属性名 -> 枚举走本包既有的 PropStringEnum（equip.go:14-22，与客户端
// Utility.Const.AttrStringEnumDic 同源）；本文件只负责提供原始字符串。
// ============================================================================

import (
	"fmt"
	"path/filepath"
	"sort"
	"sync"
)

// AwakeConfig 对应 AwakeData_Xls 一行。
type AwakeConfig struct {
	ID        int32   `json:"id"`
	AgID      int32   `json:"agId"`
	Name      string  `json:"name"`
	Num       int32   `json:"num"`
	Level     int32   `json:"level"`
	Cost      int32   `json:"cost"`
	Composite []int32 `json:"composite"`
	Main      string  `json:"main"`
	MainNum   []int32 `json:"mainNum"`
	Extra1    string  `json:"extra1"`
	ExtraNum1 []int32 `json:"extraNum1"`
	Extra2    string  `json:"extra2"`
	ExtraNum2 []int32 `json:"extraNum2"`
}

// AwakeManager 是 4013 所需的只读配表快照。
type AwakeManager struct {
	byID map[int32]*AwakeConfig
	byAG map[int32]map[int32]*AwakeConfig // agId -> num -> 行
}

var (
	awakeMu     sync.RWMutex
	awakeDir    string
	awakeEpoch  uint64
	awakeLoaded bool
	awakeCfg    *AwakeManager
	awakeErr    error
)

// GetAwakeManager 返回觉醒配表只读快照；按 resolveAGConfigDir() 与全局重载代次缓存，
// 支持目录切换/热重载自动刷新；缺表时返回 error（fail-fast，不做零值兜底）。
func GetAwakeManager() (*AwakeManager, error) {
	dir, err := resolveAGConfigDir()
	if err != nil {
		return nil, err
	}
	dirKey := normalizeConfigDirKey(dir)
	epoch := currentGlobalConfigReloadEpoch()

	awakeMu.RLock()
	if awakeLoaded && awakeDir == dirKey && awakeEpoch == epoch {
		cfg, loadErr := awakeCfg, awakeErr
		awakeMu.RUnlock()
		return cfg, loadErr
	}
	awakeMu.RUnlock()

	awakeMu.Lock()
	defer awakeMu.Unlock()
	if awakeLoaded && awakeDir == dirKey && awakeEpoch == epoch {
		return awakeCfg, awakeErr
	}
	cfg, loadErr := loadAwakeManager(dir)
	awakeDir = dirKey
	awakeEpoch = epoch
	awakeCfg = cfg
	awakeErr = loadErr
	awakeLoaded = true
	return cfg, loadErr
}

func loadAwakeManager(dir string) (*AwakeManager, error) {
	rows := map[int32]*AwakeConfig{}
	if err := loadJSONMap(filepath.Join(dir, "AwakeData_Xls.json"), &rows); err != nil {
		return nil, fmt.Errorf("failed to load AwakeData: %w", err)
	}
	interner := newStringInterner()
	m := &AwakeManager{byID: rows, byAG: make(map[int32]map[int32]*AwakeConfig)}
	for _, row := range rows {
		if row == nil {
			continue
		}
		row.Name = interner.Intern(row.Name)
		row.Main = interner.Intern(row.Main)
		row.Extra1 = interner.Intern(row.Extra1)
		row.Extra2 = interner.Intern(row.Extra2)
		if row.AgID <= 0 || row.Num <= 0 {
			continue
		}
		bucket := m.byAG[row.AgID]
		if bucket == nil {
			bucket = make(map[int32]*AwakeConfig)
			m.byAG[row.AgID] = bucket
		}
		bucket[row.Num] = row
	}
	if len(m.byAG) == 0 {
		return nil, fmt.Errorf("AwakeData: no usable rows in %s", dir)
	}
	return m, nil
}

// Get 按 agId + num 取觉醒行。
func (m *AwakeManager) Get(agID, num int32) (*AwakeConfig, bool) {
	if m == nil {
		return nil, false
	}
	bucket := m.byAG[agID]
	if bucket == nil {
		return nil, false
	}
	row, ok := bucket[num]
	return row, ok
}

// ByID 按行主键取（诊断/日志用）。
func (m *AwakeManager) ByID(id int32) (*AwakeConfig, bool) {
	if m == nil {
		return nil, false
	}
	row, ok := m.byID[id]
	return row, ok
}

// MaxNum 返回该战姬配表里的觉醒级数（按 num 最大值）；缺行返回 0。
func (m *AwakeManager) MaxNum(agID int32) int32 {
	if m == nil {
		return 0
	}
	var max int32
	for num := range m.byAG[agID] {
		if num > max {
			max = num
		}
	}
	return max
}

// AGIDs 返回全部有觉醒行的 agId（升序，测试/校验用）。
func (m *AwakeManager) AGIDs() []int32 {
	if m == nil {
		return nil
	}
	out := make([]int32, 0, len(m.byAG))
	for id := range m.byAG {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}
