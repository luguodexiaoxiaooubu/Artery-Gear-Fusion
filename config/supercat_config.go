package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
)

// SuperCatBallConfig 对应 SupercatballlistData_Xls 一行。
type SuperCatBallConfig struct {
	ID        int32   `json:"id"`
	Star      int32   `json:"star"`
	Quality   int32   `json:"quality"`
	Limit     int32   `json:"limit"`
	Decompose int32   `json:"decompose"`
	PropID    IntList `json:"propid"`
	SkillName string  `json:"skillname"`
	SkillIcon string  `json:"skillicon"`
	Unique    int32   `json:"unique"`
	Lv1Desc   string  `json:"lv1desc"`
	Lv2Desc   string  `json:"lv2desc"`
	Lv3Desc   string  `json:"lv3desc"`
	Lv4Desc   string  `json:"lv4desc"`
	Lv5Desc   string  `json:"lv5desc"`
	Lv6Desc   string  `json:"lv6desc"`
	Lv7Desc   string  `json:"lv7desc"`
}

// SuperCatBallLevelConfig 对应 SupercatballlevelData_Xls 一行。
type SuperCatBallLevelConfig struct {
	ID         int32 `json:"id"`
	Quality    int32 `json:"quality"`
	Level      int32 `json:"level"`
	Exp        int32 `json:"exp"`
	StoneCost  int32 `json:"stoneCost"`
	SkillLevel int32 `json:"skillLevel"`
}

// SuperCatBallStarConfig 对应 SupercatballstarData_Xls 一行。
type SuperCatBallStarConfig struct {
	ID               int32 `json:"id"`
	Quality          int32 `json:"quality"`
	BreachNum        int32 `json:"breachNum"`
	BreachMaterial   int32 `json:"breachMaterial"`
	BreachSelfNum    int32 `json:"breachSelfNum"`
	LevelCap         int32 `json:"levelCap"`
	DecomposeSelfNum int32 `json:"decomposeSelfNum"`
}

// SuperCatBallMainPropConfig 对应 SupercatballmainpropData_Xls 一行。
type SuperCatBallMainPropConfig struct {
	ID      int32     `json:"id"`
	Prop    string    `json:"prop"`
	PropVal int32     `json:"propVal"`
	Values  [31]int32 `json:"-"` // 0=propVal, 1..30=propValPlus1..30
}

func (c *SuperCatBallMainPropConfig) UnmarshalJSON(data []byte) error {
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if v, ok := raw["id"].(float64); ok {
		c.ID = int32(v)
	}
	if v, ok := raw["prop"].(string); ok {
		c.Prop = v
	}
	if v, ok := raw["propVal"].(float64); ok {
		c.PropVal = int32(v)
		c.Values[0] = c.PropVal
	}
	for i := 1; i <= 30; i++ {
		key := fmt.Sprintf("propValPlus%d", i)
		if v, ok := raw[key].(float64); ok {
			c.Values[i] = int32(v)
		} else {
			c.Values[i] = c.Values[i-1]
		}
	}
	return nil
}

// SuperCatManager 管理超级猫球配置。
type SuperCatManager struct {
	mu           sync.RWMutex
	catBalls     map[int32]*SuperCatBallConfig
	catLevels    map[int32]*SuperCatBallLevelConfig
	catStars     map[int32]*SuperCatBallStarConfig
	catMainProps map[int32]*SuperCatBallMainPropConfig
}

var (
	superCatManagerOnce sync.Once
	globalSuperCatMgr   *SuperCatManager
)

func GetSuperCatManager() *SuperCatManager {
	superCatManagerOnce.Do(func() {
		globalSuperCatMgr = &SuperCatManager{
			catBalls:     make(map[int32]*SuperCatBallConfig),
			catLevels:    make(map[int32]*SuperCatBallLevelConfig),
			catStars:     make(map[int32]*SuperCatBallStarConfig),
			catMainProps: make(map[int32]*SuperCatBallMainPropConfig),
		}
	})
	return globalSuperCatMgr
}

// CalcSuperCatSkillLevel 计算强化等级对应的技能等级 (1..7)。
// 规约：skillLevel = (enhanced / 5) + 1，上限 7。
func CalcSuperCatSkillLevel(enhanced int32) int32 {
	if enhanced < 0 {
		return 1
	}
	lv := (enhanced / 5) + 1
	if lv > 7 {
		lv = 7
	}
	return lv
}

type stagedSuperCatTables struct {
	catBalls     map[int32]*SuperCatBallConfig
	catLevels    map[int32]*SuperCatBallLevelConfig
	catStars     map[int32]*SuperCatBallStarConfig
	catMainProps map[int32]*SuperCatBallMainPropConfig
}

func loadSuperCatTablesStaged(dir string) (*stagedSuperCatTables, error) {
	st := &stagedSuperCatTables{
		catBalls:     make(map[int32]*SuperCatBallConfig),
		catLevels:    make(map[int32]*SuperCatBallLevelConfig),
		catStars:     make(map[int32]*SuperCatBallStarConfig),
		catMainProps: make(map[int32]*SuperCatBallMainPropConfig),
	}

	// 1. SupercatballlistData_Xls.json（后期热更表；缺失时基础 APK 模式跳过）
	listPath := filepath.Join(dir, "SupercatballlistData_Xls.json")
	if err := streamJSONValues(listPath, func(_ string, item *SuperCatBallConfig) error {
		st.catBalls[item.ID] = item
		return nil
	}); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("[CONFIG] Supercatball*Data_Xls 未找到：跳过超级猫球表（基础 APK 模式）")
			return st, nil
		}
		return nil, fmt.Errorf("failed to load %s: %w", listPath, err)
	}
	log.Printf("[Config] Loaded %d SuperCatBall entries from %s", len(st.catBalls), listPath)

	// 2. SupercatballlevelData_Xls.json
	levelPath := filepath.Join(dir, "SupercatballlevelData_Xls.json")
	if err := streamJSONValues(levelPath, func(_ string, item *SuperCatBallLevelConfig) error {
		st.catLevels[item.ID] = item
		return nil
	}); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to load %s: %w", levelPath, err)
	}
	log.Printf("[Config] Loaded %d SuperCatBallLevel entries from %s", len(st.catLevels), levelPath)

	// 3. SupercatballstarData_Xls.json
	starPath := filepath.Join(dir, "SupercatballstarData_Xls.json")
	if err := streamJSONValues(starPath, func(_ string, item *SuperCatBallStarConfig) error {
		st.catStars[item.ID] = item
		return nil
	}); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to load %s: %w", starPath, err)
	}
	log.Printf("[Config] Loaded %d SuperCatBallStar entries from %s", len(st.catStars), starPath)

	// 4. SupercatballmainpropData_Xls.json
	propPath := filepath.Join(dir, "SupercatballmainpropData_Xls.json")
	if err := streamJSONValues(propPath, func(_ string, item *SuperCatBallMainPropConfig) error {
		st.catMainProps[item.ID] = item
		return nil
	}); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("failed to load %s: %w", propPath, err)
	}
	log.Printf("[Config] Loaded %d SuperCatBallMainProp entries from %s", len(st.catMainProps), propPath)

	return st, nil
}

func (m *SuperCatManager) applyStaged(st *stagedSuperCatTables) {
	if st == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.catBalls = st.catBalls
	m.catLevels = st.catLevels
	m.catStars = st.catStars
	m.catMainProps = st.catMainProps
}

// GetSuperCatBallConfig 查询超级猫球基础配置。
func (m *SuperCatManager) GetSuperCatBallConfig(id int32) (*SuperCatBallConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.catBalls[id]
	return cfg, ok
}

// GetLevelCap 查询星级上限。
func (m *SuperCatManager) GetLevelCap(quality, star int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	key := quality*10 + star
	if cfg, ok := m.catStars[key]; ok && cfg.LevelCap > 0 {
		return cfg.LevelCap
	}
	return 30
}

// GetBreachConfig 查询突破材料与所需自用猫球数。
func (m *SuperCatManager) GetBreachConfig(quality, star int32) (breachMaterial, breachSelfNum int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	key := quality*10 + star
	if cfg, ok := m.catStars[key]; ok {
		return cfg.BreachMaterial, cfg.BreachSelfNum
	}
	return 0, 0
}

// GetExpConfig 查询每级所需经验与金币。
func (m *SuperCatManager) GetExpConfig(quality, level int32) (reqExp, stoneCost int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	key := quality*1000 + level
	if cfg, ok := m.catLevels[key]; ok {
		return cfg.Exp, cfg.StoneCost
	}
	return 0, 0
}

// GetMainProps 查询主属性（HP/ATK）加成。
func (m *SuperCatManager) GetMainProps(tableID, enhanced int32) (hp, atk int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.catBalls[tableID]
	if !ok {
		return 0, 0
	}
	if enhanced < 0 {
		enhanced = 0
	} else if enhanced > 30 {
		enhanced = 30
	}
	for _, pid := range cfg.PropID {
		mp, exists := m.catMainProps[pid]
		if !exists {
			continue
		}
		val := mp.Values[enhanced]
		switch mp.Prop {
		case "hp":
			hp += val
		case "atk":
			atk += val
		}
	}
	return hp, atk
}

// 51300001: 攻击时增加目标最大生命值的 1.5% ~ 3.0% 的伤害。
var skill51300001Rates = [7]float64{0.015, 0.0175, 0.02, 0.0225, 0.025, 0.0275, 0.03}

func (m *SuperCatManager) Get51300001Rate(skillLevel int32) float64 {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300001Rates[skillLevel-1]
}

// 51300002: 攻击生命比例高于一半的目标时，攻击的伤害提升 6% ~ 12%。
var skill51300002Rates = [7]float64{0.06, 0.07, 0.08, 0.09, 0.10, 0.11, 0.12}

func (m *SuperCatManager) Get51300002Rate(skillLevel int32) float64 {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300002Rates[skillLevel-1]
}

// 51300003: 自身受到攻击时，有 35% ~ 50% 概率赋予自身 7% ~ 10% 自身最大生命值的〈防护罩〉状态，持续 2 回合。每 2 回合触发 1 次。
var skill51300003Chances = [7]float64{0.35, 0.375, 0.40, 0.425, 0.45, 0.475, 0.50}
var skill51300003Shields = [7]float64{0.07, 0.075, 0.08, 0.085, 0.09, 0.095, 0.10}

func (m *SuperCatManager) Get51300003Shield(skillLevel int32) (chance, shieldRatio float64) {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300003Chances[skillLevel-1], skill51300003Shields[skillLevel-1]
}

// 51300004: 自身生命比例低于 60% 时，受到攻击伤害降低 8% ~ 16%。
var skill51300004Reductions = [7]float64{0.08, 0.093, 0.108, 0.121, 0.135, 0.148, 0.16}

func (m *SuperCatManager) Get51300004Reduction(skillLevel int32) float64 {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300004Reductions[skillLevel-1]
}

// 51300007: 自身每损失 1% 生命值，提升防御力及状态抵抗，最多提高 25% ~ 50%。
var skill51300007Rates = [7]float64{0.0036, 0.0042, 0.0048, 0.0054, 0.0060, 0.0065, 0.0071}
var skill51300007MaxCaps = [7]float64{0.25, 0.292, 0.333, 0.375, 0.417, 0.458, 0.50}

func (m *SuperCatManager) Get51300007Bonus(skillLevel int32) (ratePerLostHP, maxCap float64) {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300007Rates[skillLevel-1], skill51300007MaxCaps[skillLevel-1]
}

// 51300005「瞄准靶心！」lv1..lv7：自身首回合结束前，状态命中增加 40% ~ 80%（阶梯 +6.6pp）。
// 数值真源 I18nData lv1..lv7 描述文本。引擎当前无状态命中掷骰消费点（exclusive_weapon.go:18
// 记录「全仓 0 处 EffectiveAcc 消费」），故落在属性层（BuffAttrAcc 千分比刻度 ×10，
// 与 BuffseverData 校准行 acc propVal=60 ⇔「状态命中率提高6%」一致），待命中掷骰接入即生效。
var skill51300005AccVary = [7]int32{400, 466, 532, 598, 664, 730, 800}

func (m *SuperCatManager) Get51300005AccVary(skillLevel int32) int32 {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300005AccVary[skillLevel-1]
}

// 51300006「绝不气馁！」lv1..lv7：受击伤害降低 4% ~ 8%，受击后降低量提升同值，
// 最多叠加至 3×base（12% ~ 24%）；自身回合开始时重置计数。
var skill51300006Reductions = [7]float64{0.04, 0.047, 0.053, 0.06, 0.067, 0.073, 0.08}

// Get51300006Reduce 返回 (每层降低比例 base, 叠加上限 maxCap=3×base)。
func (m *SuperCatManager) Get51300006Reduce(skillLevel int32) (base, maxCap float64) {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	b := skill51300006Reductions[skillLevel-1]
	return b, b * 3
}

// 51300014「铜墙铁壁！」lv1..lv7：战斗开始时为攻击力最高的 1 名友方赋予
// 12% ~ 24% 自身最大生命值的〈防护罩〉（2 回合）+〈免疫〉（1 回合）。
var skill51300014ShieldRatios = [7]float64{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}

func (m *SuperCatManager) Get51300014Shield(skillLevel int32) float64 {
	if skillLevel < 1 {
		skillLevel = 1
	} else if skillLevel > 7 {
		skillLevel = 7
	}
	return skill51300014ShieldRatios[skillLevel-1]
}
