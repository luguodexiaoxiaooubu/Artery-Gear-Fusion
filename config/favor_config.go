package config

import (
	"fmt"
	"log"
	"math/rand"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AgHeartConfig 对应 AgheartData_Xls 一行（战姬好感度等级配置）。
type AgHeartConfig struct {
	ID           int32 `json:"id"`
	AgID         int32 `json:"agId"`
	Level        int32 `json:"level"`
	RequireHeart int32 `json:"requireHeart"`
	Value        int32 `json:"value"`
}

// OathLevelConfig 对应 OathlevelData_Xls 一行（誓约等级配置）。
type OathLevelConfig struct {
	ID             int32 `json:"id"`
	AgID           int32 `json:"agId"`
	Level          int32 `json:"level"`
	RequireHeart   int32 `json:"requireHeart"`
	Value          int32 `json:"value"`
	OathItem       int32 `json:"oathItem"`
	OathPropBuffID int32 `json:"oathPropBuffId"`
	OathRippleNum  int32 `json:"oathRippleNum"`
}

// OathPropBuffConfig 对应 OathpropbuffData_Xls 一行（誓约属性加成）。
type OathPropBuffConfig struct {
	ID            int32  `json:"id"`
	OathBaseGroup int32  `json:"oathBaseGroup"`
	LevelTag      int32  `json:"levelTag"`
	OathProp1     string `json:"oathProp1"`
	Num1          int32  `json:"num1"`
	OathProp2     string `json:"oathProp2"`
	Num2          int32  `json:"num2"`
	Num3          int32  `json:"num3"`
}

// OathRipplePoolConfig 对应 OathripplepoolData_Xls 一行（誓约洗练池条目）。
type OathRipplePoolConfig struct {
	ID                 int32   `json:"id"`
	Group              int32   `json:"group"`
	Weight             int32   `json:"weight"`
	RippleLevelGroup   int32   `json:"rippleLevelGroup"`
	ExcludeRippleGroup IntList `json:"excludeRippleGroup"`
}

// OathRippleLevelConfig 对应 OathripplelevelData_Xls 一行（洗练词条档位）。
type OathRippleLevelConfig struct {
	ID          int32    `json:"id"`
	Group       int32    `json:"group"`
	LevelWeight int32    `json:"levelWeight"`
	Level       int32    `json:"level"`
	OathAdvance string   `json:"oathAdvance"`
	Num         IntList  `json:"Num"`
	ConfigNum   []string `json:"configNum"`
	// HOLD-CFG-09 (CFG-P2-08): 该洗练池档位的合法等级上下界（如 1..10 / 4..10 / 8..10）。
	MinLevel int32 `json:"minLevel"`
	MaxLevel int32 `json:"maxLevel"`
}

// LevelInBounds 判定词条等级 lv 是否落在该行声明的 [MinLevel, MaxLevel] 合法区间内。
func (c *OathRippleLevelConfig) LevelInBounds(lv int32) bool {
	if c == nil || lv <= 0 {
		return false
	}
	if c.MinLevel > 0 && lv < c.MinLevel {
		return false
	}
	if c.MaxLevel > 0 && lv > c.MaxLevel {
		return false
	}
	return true
}

// OathRippleCombatSpec 是一条誓约洗练词条解析后的只读战斗规格。
// 覆盖 6 条元素攻防（e1atk..e3def）与 21 族战斗被动（oathAdvance=="buff", Num=[240100101..240102110]）。
type OathRippleCombatSpec struct {
	TableID     int32
	Level       int32
	OathAdvance string  // "e1atk".."e3def" / "buff" / 面板属性名
	Num         int32   // Num[0]（元素攻防为千分比，buff 为 BuffstateData ID 如 240100510）
	BuffFamily  int32   // 当 OathAdvance=="buff" 时为 Num/100（如 2401005 表示酣战）
	Rate        float64 // 比例小数：例如 "25%" -> 0.25，"0.25%" -> 0.0025，"10" -> 10
	IsPercent   bool
}

// ParseConfigNumRate 解析 OathripplelevelData.configNum[0]（如 "2.5%" -> 0.025, true；"10" -> 10, false）。
func ParseConfigNumRate(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	isPct := strings.HasSuffix(s, "%")
	if isPct {
		s = strings.TrimSpace(strings.TrimSuffix(s, "%"))
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	if isPct {
		return v / 100.0, true
	}
	return v, false
}

// ResolveOathRippleCombatSpec 按 OathripplelevelData.id 解析战斗侧只读规格。
// 不存在的 id 返回 ok=false。
func (fm *FavorManager) ResolveOathRippleCombatSpec(tableID int32) (OathRippleCombatSpec, bool) {
	if fm == nil || tableID <= 0 {
		return OathRippleCombatSpec{}, false
	}
	cfg := fm.GetRippleLevel(tableID)
	if cfg == nil || len(cfg.Num) == 0 {
		return OathRippleCombatSpec{}, false
	}
	spec := OathRippleCombatSpec{
		TableID:     cfg.ID,
		Level:       cfg.Level,
		OathAdvance: cfg.OathAdvance,
		Num:         cfg.Num[0],
	}
	if cfg.OathAdvance == "buff" && spec.Num > 0 {
		spec.BuffFamily = spec.Num / 100
	}
	if len(cfg.ConfigNum) > 0 {
		spec.Rate, spec.IsPercent = ParseConfigNumRate(cfg.ConfigNum[0])
	}
	if spec.Rate == 0 && cfg.OathAdvance != "buff" {
		switch cfg.OathAdvance {
		case "e1atk", "e2atk", "e3atk", "e1def", "e2def", "e3def":
			spec.Rate = float64(spec.Num) / 1000.0
			spec.IsPercent = true
		}
	}
	return spec, true
}

// FavorManager 管理好感度与誓约配置
type FavorManager struct {
	mu                      sync.RWMutex
	agHearts                map[int32]*AgHeartConfig
	agHeartsByAgID          map[int32][]*AgHeartConfig
	oathLevels              map[int32]*OathLevelConfig
	oathLevelsByAgID        map[int32][]*OathLevelConfig
	oathPropBuffs           map[int32]*OathPropBuffConfig
	oathRipplePools         map[int32]*OathRipplePoolConfig
	oathRipplePoolsByGroup  map[int32][]*OathRipplePoolConfig
	oathRippleLevels        map[int32]*OathRippleLevelConfig
	oathRippleLevelsByGroup map[int32][]*OathRippleLevelConfig
	rnd                     *rand.Rand
}

const (
	favorOathFeatureSystemConfigID     int32 = 99900290
	favorOathUnlockItemSystemConfigID  int32 = 99900293
	favorRemouldLockItemSystemConfigID int32 = 99900294
)

var (
	favorMgrOnce sync.Once
	favorMgrInst *FavorManager
)

// GetFavorManager 返回 FavorManager 单例
func GetFavorManager() *FavorManager {
	favorMgrOnce.Do(func() {
		favorMgrInst = &FavorManager{
			agHearts:                make(map[int32]*AgHeartConfig),
			agHeartsByAgID:          make(map[int32][]*AgHeartConfig),
			oathLevels:              make(map[int32]*OathLevelConfig),
			oathLevelsByAgID:        make(map[int32][]*OathLevelConfig),
			oathPropBuffs:           make(map[int32]*OathPropBuffConfig),
			oathRipplePools:         make(map[int32]*OathRipplePoolConfig),
			oathRipplePoolsByGroup:  make(map[int32][]*OathRipplePoolConfig),
			oathRippleLevels:        make(map[int32]*OathRippleLevelConfig),
			oathRippleLevelsByGroup: make(map[int32][]*OathRippleLevelConfig),
			rnd:                     rand.New(rand.NewSource(time.Now().UnixNano())),
		}
	})
	return favorMgrInst
}

// FavorOathEnabled reports the original system switch controlling the oath UI
// and oath-range favor growth.
func (m *ConfigManager) FavorOathEnabled() bool {
	if m == nil {
		return false
	}
	row, ok := m.GetSystemConfig(favorOathFeatureSystemConfigID)
	return ok && row != nil && row.Data1Int() == 1
}

// FavorOathUnlockItemID returns the configured item consumed by CmdID 4063.
func (m *ConfigManager) FavorOathUnlockItemID() (int32, bool) {
	if m == nil {
		return 0, false
	}
	row, ok := m.GetSystemConfig(favorOathUnlockItemSystemConfigID)
	if !ok || row == nil {
		return 0, false
	}
	id := row.Data1Int()
	return id, id > 0
}

// FavorRemouldLockItemID returns the configured per-locked-slot cost consumed
// by CmdID 4064.
func (m *ConfigManager) FavorRemouldLockItemID() (int32, bool) {
	if m == nil {
		return 0, false
	}
	row, ok := m.GetSystemConfig(favorRemouldLockItemSystemConfigID)
	if !ok || row == nil {
		return 0, false
	}
	id := row.Data1Int()
	return id, id > 0
}

type stagedFavorTables struct {
	agHearts                map[int32]*AgHeartConfig
	agHeartsByAgID          map[int32][]*AgHeartConfig
	oathLevels              map[int32]*OathLevelConfig
	oathLevelsByAgID        map[int32][]*OathLevelConfig
	oathPropBuffs           map[int32]*OathPropBuffConfig
	oathRipplePools         map[int32]*OathRipplePoolConfig
	oathRipplePoolsByGroup  map[int32][]*OathRipplePoolConfig
	oathRippleLevels        map[int32]*OathRippleLevelConfig
	oathRippleLevelsByGroup map[int32][]*OathRippleLevelConfig
}

func loadFavorTablesStaged(dir string) (*stagedFavorTables, error) {
	st := &stagedFavorTables{
		agHearts:                make(map[int32]*AgHeartConfig),
		agHeartsByAgID:          make(map[int32][]*AgHeartConfig),
		oathLevels:              make(map[int32]*OathLevelConfig),
		oathLevelsByAgID:        make(map[int32][]*OathLevelConfig),
		oathPropBuffs:           make(map[int32]*OathPropBuffConfig),
		oathRipplePools:         make(map[int32]*OathRipplePoolConfig),
		oathRipplePoolsByGroup:  make(map[int32][]*OathRipplePoolConfig),
		oathRippleLevels:        make(map[int32]*OathRippleLevelConfig),
		oathRippleLevelsByGroup: make(map[int32][]*OathRippleLevelConfig),
	}

	// 1. AgheartData_Xls
	if err := loadJSONMap(filepath.Join(dir, "AgheartData_Xls.json"), &st.agHearts); err != nil {
		return nil, fmt.Errorf("failed to load AgheartData_Xls: %w", err)
	}
	for _, c := range st.agHearts {
		if c != nil {
			st.agHeartsByAgID[c.AgID] = append(st.agHeartsByAgID[c.AgID], c)
		}
	}
	for _, list := range st.agHeartsByAgID {
		sort.Slice(list, func(i, j int) bool { return list[i].Level < list[j].Level })
	}
	log.Printf("[CONFIG] AgheartData_Xls loaded: %d rows (%d AGs)", len(st.agHearts), len(st.agHeartsByAgID))

	// 2. OathlevelData_Xls（后期热更表；缺失时跳过）
	if err := loadOptionalJSONMap(filepath.Join(dir, "OathlevelData_Xls.json"), &st.oathLevels); err != nil {
		return nil, fmt.Errorf("failed to load OathlevelData_Xls: %w", err)
	}
	for _, c := range st.oathLevels {
		if c != nil {
			st.oathLevelsByAgID[c.AgID] = append(st.oathLevelsByAgID[c.AgID], c)
		}
	}
	for _, list := range st.oathLevelsByAgID {
		sort.Slice(list, func(i, j int) bool { return list[i].Level < list[j].Level })
	}
	log.Printf("[CONFIG] OathlevelData_Xls loaded: %d rows (%d AGs)", len(st.oathLevels), len(st.oathLevelsByAgID))

	// 3. OathpropbuffData_Xls
	if err := loadOptionalJSONMap(filepath.Join(dir, "OathpropbuffData_Xls.json"), &st.oathPropBuffs); err != nil {
		return nil, fmt.Errorf("failed to load OathpropbuffData_Xls: %w", err)
	}
	log.Printf("[CONFIG] OathpropbuffData_Xls loaded: %d rows", len(st.oathPropBuffs))

	// 4. OathripplepoolData_Xls
	if err := loadOptionalJSONMap(filepath.Join(dir, "OathripplepoolData_Xls.json"), &st.oathRipplePools); err != nil {
		return nil, fmt.Errorf("failed to load OathripplepoolData_Xls: %w", err)
	}
	for _, c := range st.oathRipplePools {
		if c != nil {
			st.oathRipplePoolsByGroup[c.Group] = append(st.oathRipplePoolsByGroup[c.Group], c)
		}
	}
	log.Printf("[CONFIG] OathripplepoolData_Xls loaded: %d rows (%d groups)", len(st.oathRipplePools), len(st.oathRipplePoolsByGroup))

	// 5. OathripplelevelData_Xls
	if err := loadOptionalJSONMap(filepath.Join(dir, "OathripplelevelData_Xls.json"), &st.oathRippleLevels); err != nil {
		return nil, fmt.Errorf("failed to load OathripplelevelData_Xls: %w", err)
	}
	for _, c := range st.oathRippleLevels {
		if c != nil {
			st.oathRippleLevelsByGroup[c.Group] = append(st.oathRippleLevelsByGroup[c.Group], c)
		}
	}
	for _, list := range st.oathRippleLevelsByGroup {
		sort.Slice(list, func(i, j int) bool { return list[i].Level < list[j].Level })
	}
	log.Printf("[CONFIG] OathripplelevelData_Xls loaded: %d rows (%d groups)", len(st.oathRippleLevels), len(st.oathRippleLevelsByGroup))

	return st, nil
}

func (fm *FavorManager) applyStaged(st *stagedFavorTables) {
	if st == nil {
		return
	}
	fm.mu.Lock()
	defer fm.mu.Unlock()
	fm.agHearts = st.agHearts
	fm.agHeartsByAgID = st.agHeartsByAgID
	fm.oathLevels = st.oathLevels
	fm.oathLevelsByAgID = st.oathLevelsByAgID
	fm.oathPropBuffs = st.oathPropBuffs
	fm.oathRipplePools = st.oathRipplePools
	fm.oathRipplePoolsByGroup = st.oathRipplePoolsByGroup
	fm.oathRippleLevels = st.oathRippleLevels
	fm.oathRippleLevelsByGroup = st.oathRippleLevelsByGroup
}

// GetAgHeartList 获取指定战姬的好感度等级配置列表
func (fm *FavorManager) GetAgHeartList(agID int32) []*AgHeartConfig {
	fm.mu.RLock()
	defer fm.mu.RUnlock()
	if list, ok := fm.agHeartsByAgID[agID]; ok && len(list) > 0 {
		return list
	}
	return fm.agHeartsByAgID[10000001]
}

// GetOathLevelList 获取指定战姬的誓约等级配置列表
func (fm *FavorManager) GetOathLevelList(agID int32) []*OathLevelConfig {
	fm.mu.RLock()
	defer fm.mu.RUnlock()
	if list, ok := fm.oathLevelsByAgID[agID]; ok && len(list) > 0 {
		return list
	}
	return fm.oathLevelsByAgID[10000001]
}

// HasOathLevels reports whether this ArmorGirl has an explicit Oathlevel table.
// Unlike GetOathLevelList it never falls back to the default ArmorGirl.
func (fm *FavorManager) HasOathLevels(agID int32) bool {
	if fm == nil {
		return false
	}
	fm.mu.RLock()
	defer fm.mu.RUnlock()
	return len(fm.oathLevelsByAgID[agID]) > 0
}

// CalcFavorLevel 计算普通好感度等级 (1..10) 与是否已达到上限
func (fm *FavorManager) CalcFavorLevel(agID int32, curHeart int32) (int32, bool) {
	list := fm.GetAgHeartList(agID)
	if len(list) == 0 {
		return 1, false
	}
	for i := len(list) - 1; i >= 0; i-- {
		if curHeart >= list[i].Value {
			isMax := (list[i].RequireHeart == 0)
			return list[i].Level, isMax
		}
	}
	return 1, false
}

// CalcOathLevel 计算誓约等级 (1..10) 与是否已达到上限
func (fm *FavorManager) CalcOathLevel(agID int32, curHeart int32) (int32, bool) {
	list := fm.GetOathLevelList(agID)
	if len(list) == 0 {
		return 0, false
	}
	for i := len(list) - 1; i >= 0; i-- {
		if curHeart >= list[i].Value {
			isMax := (list[i].RequireHeart == 0)
			return list[i].Level, isMax
		}
	}
	return 0, false
}

// GetAgHeartMax 获取好感度上限值
func (fm *FavorManager) GetAgHeartMax(agID int32) int32 {
	list := fm.GetAgHeartList(agID)
	if len(list) == 0 {
		return 54500
	}
	var maxVal int32
	for _, it := range list {
		if it.Value > maxVal {
			maxVal = it.Value
		}
	}
	return maxVal
}

// GetOathLevel 获取指定誓约等级的配置
func (fm *FavorManager) GetOathLevel(agID int32, level int32) *OathLevelConfig {
	list := fm.GetOathLevelList(agID)
	for _, it := range list {
		if it.Level == level {
			return it
		}
	}
	return nil
}

// GetFavorAttrs 计算当前好感度与誓约状态下提供的属性列表 (PropValue)。
//
// 属性有两个互不重复的来源（t84）：
//  1. 誓约等级 buff：OathlevelData.oathPropBuffId → OathpropbuffData.oathProp1/num1、
//     oathProp2/num2（固定值，例如 10010001 = atk 24 + hp 100）；
//  2. 誓约洗练词条：ArmorGirl.FavorRemouldAttrs 中 **index==0 那一组** 的每个 tableId →
//     OathripplelevelData.oathAdvance + Num（百分比，例如 20010101 = atkVary 25）。
//
// 两者属性名不同（固定值 atk/hp vs 百分比 atkVary/hpVary…），因此不会重复计算；
// 若同一属性在两条通道都出现，按"各自来源各计一次"求和（不合并、不覆盖）。
//
// rippleTableIDs 由调用方从存档词条里取（见 game.FavorRemouldActiveTableIDs）。
// 注意：本函数只负责"这一只战姬的誓约属性是什么"，是否并入面板 lastAttrs 由
// 装配方决定（t84 未并入，见 docs/analysis/favor_pledge_status_20261111/T84_REPORT.md）。
// 变参 rippleTableIDs：老调用点（network 的编队预览）不传即保持原行为，只算誓约等级 buff。
func (fm *FavorManager) GetFavorAttrs(agID int32, curHeart int32, favorTime int64, rippleTableIDs ...[]int32) []PropValue {
	if fm == nil || favorTime == 0 {
		return nil
	}
	fm.mu.RLock()
	oathList := fm.oathLevelsByAgID[agID]
	var oathLevel int32
	var buffID int32
	for i := len(oathList) - 1; i >= 0; i-- {
		if curHeart >= oathList[i].Value {
			oathLevel = oathList[i].Level
			buffID = oathList[i].OathPropBuffID
			break
		}
	}
	if oathLevel <= 0 || buffID == 0 {
		fm.mu.RUnlock()
		return nil
	}
	buffCfg, ok := fm.oathPropBuffs[buffID]
	if !ok || buffCfg == nil {
		fm.mu.RUnlock()
		return nil
	}

	rippleCap := 0
	for _, ids := range rippleTableIDs {
		rippleCap += len(ids)
	}
	res := make([]PropValue, 0, 2+rippleCap)
	if buffCfg.Num1 > 0 && buffCfg.OathProp1 != "" {
		if enum, ok := PropStringEnum[buffCfg.OathProp1]; ok {
			res = append(res, PropValue{
				PropEnum: enum,
				Value:    buffCfg.Num1,
			})
		}
	}
	if buffCfg.Num2 > 0 && buffCfg.OathProp2 != "" {
		if enum, ok := PropStringEnum[buffCfg.OathProp2]; ok {
			res = append(res, PropValue{
				PropEnum: enum,
				Value:    buffCfg.Num2,
			})
		}
	}
	for _, ids := range rippleTableIDs {
		for _, tid := range ids {
			if tid <= 0 {
				continue
			}
			cfg := fm.oathRippleLevels[tid]
			if cfg == nil || len(cfg.Num) == 0 {
				continue
			}
			if enum, ok := PropStringEnum[cfg.OathAdvance]; ok {
				res = append(res, PropValue{
					PropEnum: enum,
					Value:    cfg.Num[0],
				})
			}
		}
	}
	fm.mu.RUnlock()
	if len(res) == 0 {
		return nil
	}
	return res
}

// GetRippleLevel 按 OathripplelevelData.id 取词条档位配置。
func (fm *FavorManager) GetRippleLevel(id int32) *OathRippleLevelConfig {
	if id <= 0 {
		return nil
	}
	fm.mu.RLock()
	c, ok := fm.oathRippleLevels[id]
	fm.mu.RUnlock()
	if !ok {
		return nil
	}
	return c
}

// ValidateRippleLevelInBounds 校验词条档位行自身 Level 落在 [MinLevel, MaxLevel] 合法区间内。
func (fm *FavorManager) ValidateRippleLevelInBounds(tableID int32) bool {
	cfg := fm.GetRippleLevel(tableID)
	if cfg == nil {
		return false
	}
	return cfg.LevelInBounds(cfg.Level)
}

// RollRippleSlots 洗练槽位随机抽取
func (fm *FavorManager) RollRippleSlots(poolGroup int32, slotCount int32, lockedTableIDs []int32, isLocks []bool) ([]int32, []bool, error) {
	fm.mu.Lock()
	defer fm.mu.Unlock()

	pools := fm.oathRipplePoolsByGroup[poolGroup]
	if len(pools) == 0 {
		return nil, nil, fmt.Errorf("no ripple pools for group %d", poolGroup)
	}

	resTableIDs := make([]int32, slotCount)
	resLocks := make([]bool, slotCount)

	// 统计互斥池
	excludedGroups := make(map[int32]bool)
	for i := 0; i < int(slotCount); i++ {
		if i < len(isLocks) && isLocks[i] && i < len(lockedTableIDs) && lockedTableIDs[i] > 0 {
			resTableIDs[i] = lockedTableIDs[i]
			resLocks[i] = true

			// 将已锁定槽位的互斥组记录
			if lvCfg, ok := fm.oathRippleLevels[lockedTableIDs[i]]; ok && lvCfg != nil {
				for _, p := range pools {
					if p.RippleLevelGroup == lvCfg.Group {
						for _, ex := range p.ExcludeRippleGroup {
							excludedGroups[ex] = true
						}
						break
					}
				}
			}
		}
	}

	// 抽取未锁槽位
	for i := 0; i < int(slotCount); i++ {
		if resLocks[i] {
			continue
		}

		// 筛选有效池（不与现有已抽/锁定的池冲突）
		var candidates []*OathRipplePoolConfig
		var totalWeight int32
		for _, p := range pools {
			if !excludedGroups[p.RippleLevelGroup] {
				candidates = append(candidates, p)
				totalWeight += p.Weight
			}
		}
		if len(candidates) == 0 || totalWeight <= 0 {
			// 若全部冲突，回退到未排除池
			candidates = pools
			totalWeight = 0
			for _, p := range pools {
				totalWeight += p.Weight
			}
		}

		// 按权重抽取 Pool
		roll := fm.rnd.Int31n(totalWeight)
		var pickedPool *OathRipplePoolConfig
		var curWeight int32
		for _, p := range candidates {
			curWeight += p.Weight
			if roll < curWeight {
				pickedPool = p
				break
			}
		}
		if pickedPool == nil {
			pickedPool = candidates[0]
		}

		// 记录排除组
		for _, ex := range pickedPool.ExcludeRippleGroup {
			excludedGroups[ex] = true
		}

		// 从 pickedPool.RippleLevelGroup 中按 [minLevel, maxLevel] 与 levelWeight 抽取合法档位
		rawLevels := fm.oathRippleLevelsByGroup[pickedPool.RippleLevelGroup]
		if len(rawLevels) == 0 {
			// 兜底为 20010101 等级 1
			resTableIDs[i] = pickedPool.RippleLevelGroup*100 + 1
			resLocks[i] = false
			continue
		}
		levels := make([]*OathRippleLevelConfig, 0, len(rawLevels))
		for _, l := range rawLevels {
			if l != nil && l.LevelInBounds(l.Level) {
				levels = append(levels, l)
			}
		}
		if len(levels) == 0 {
			levels = rawLevels
		}

		var totalLevelWeight int32
		for _, l := range levels {
			if l.LevelWeight > 0 {
				totalLevelWeight += l.LevelWeight
			}
		}
		if totalLevelWeight <= 0 {
			resTableIDs[i] = levels[0].ID
			resLocks[i] = false
			continue
		}

		rollLv := fm.rnd.Int31n(totalLevelWeight)
		var pickedLevel *OathRippleLevelConfig
		var curLvWeight int32
		for _, l := range levels {
			if l.LevelWeight <= 0 {
				continue
			}
			curLvWeight += l.LevelWeight
			if rollLv < curLvWeight {
				pickedLevel = l
				break
			}
		}
		if pickedLevel == nil {
			pickedLevel = levels[0]
		}

		resTableIDs[i] = pickedLevel.ID
		resLocks[i] = false
	}

	return resTableIDs, resLocks, nil
}
