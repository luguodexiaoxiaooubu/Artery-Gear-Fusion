package config

// ============================================================================
// CmdID 4001 战姬升级：养成配表加载器
//
// 数据源严格限定 server/data/config（与 LoadAllConfigs 同一批落盘表）：
//   - AglevelData_Xls.json  : rare + level -> exp
//   - AgupconfData_Xls.json : 材料 rare -> exp / bigExp
//   - AgstarData_Xls.json   : 星级成长 id -> hpGrow / atkGrow / defGrow
//   - ArmorgirlData_Xls.json: rare / expType / element / star[] / base* 元数据
//   - SystemconfigData_Xls.json: 99900047 星级等级上限、99900049 同属性经验比率
//
// 【禁止回退 client_dump/configs】：缺表/缺行一律返回 error（fail-fast），
// 绝不静默用零值兜底。L2~L5 通道的数据缺口在各自函数处标注 TODO。
// ============================================================================

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
)

// AGLevelExpConfig 对应 AglevelData_Xls：按 rare + level 查升级所需经验。
type AGLevelExpConfig struct {
	ID    int32 `json:"id"`
	Rare  int32 `json:"rare"`
	Level int32 `json:"level"`
	Exp   int32 `json:"exp"`
}

// AGUpconfConfig 对应 AgupconfData_Xls：材料 rare -> 提供经验。
type AGUpconfConfig struct {
	ID     int32 `json:"id"`
	Exp    int32 `json:"exp"`
	BigExp int32 `json:"bigExp"`
	CostID int32 `json:"costId"`
}

// AGStarConfig 对应 AgstarData_Xls：升星成长值（配表为小数，计算后 floor）。
type AGStarConfig struct {
	ID      int32   `json:"id"`
	Name    string  `json:"name"`
	HPGrow  float64 `json:"hpGrow"`
	AtkGrow float64 `json:"atkGrow"`
	DefGrow float64 `json:"defGrow"`
}

// AGMetaConfig 是 ArmorgirlData_Xls 中本切片需要的静态字段。
// 既有 ArmorGirlConfig 未覆盖 rare/expType/star/baseCrit 等，故单独映射，
// 不改动 config.go 的既有结构（白名单约束）。
type AGMetaConfig struct {
	ID          int32   `json:"id"`
	Element     int32   `json:"element"`
	Career      int32   `json:"career"`
	ExpType     int32   `json:"expType"`
	Type        int32   `json:"type"` // CONST.AG_TYPE：NORMAL=1 / UP_EXP=6 / ENEMY=7
	Rare        int32   `json:"rare"`
	Star        []int32 `json:"star"`
	BaseHP      int32   `json:"baseHP"`
	BaseAtk     int32   `json:"baseAtk"`
	BaseDef     int32   `json:"baseDef"`
	Speed       int32   `json:"speed"`
	BaseCrit    int32   `json:"baseCrit"`
	BaseCritMul int32   `json:"baseCritMul"`
	BaseAcc     int32   `json:"baseAcc"`
	BaseRes     int32   `json:"baseRes"`
	Append      int32   `json:"append"`
	Counter     int32   `json:"counter"`
	Remould     int32   `json:"remould"`
	// Rewards 是 ArmorgirlData_Xls.rewards：战姬贩卖（4016）返还包 id，
	// 指向 ItemcostData_Xls 一行（样本 10000001 -> 66300204，note="战姬贩卖"）。
	Rewards int32 `json:"rewards"`
}

// ItemCostEntry 对应 ItemcostData_Xls 的 itemCost/moneyCost 元素。
type ItemCostEntry struct {
	ItemID  int32 `json:"itemid"`
	CostNum int32 `json:"costnum"`
}

// ItemCostEntries 兼容配表里的多态形态：数组、单对象、空对象 {}。
//
// ItemcostData_Xls 有 6010 行，历史导出里 itemCost/moneyCost 既可能是
// [{itemid,costnum}]，也可能是单个对象或 {}；强类型 []Entry 会整表加载失败。
type ItemCostEntries []ItemCostEntry

func (e *ItemCostEntries) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		*e = nil
		return nil
	}
	switch trimmed[0] {
	case '[':
		var arr []ItemCostEntry
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return err
		}
		*e = arr
		return nil
	case '{':
		var one ItemCostEntry
		if err := json.Unmarshal(trimmed, &one); err != nil {
			return err
		}
		if one.ItemID == 0 && one.CostNum == 0 {
			*e = nil
			return nil
		}
		*e = []ItemCostEntry{one}
		return nil
	default:
		return fmt.Errorf("unexpected itemCost/moneyCost shape: %s", string(trimmed))
	}
}

// ItemCostConfig 对应 ItemcostData_Xls 一行（4001 只用 moneyCost）。
type ItemCostConfig struct {
	ID        int32           `json:"id"`
	Note      string          `json:"note"`
	ItemCost  ItemCostEntries `json:"itemCost"`
	MoneyCost ItemCostEntries `json:"moneyCost"`
}

// SkillIntensifyReturnConfig 对应 SkillintensifyreturnData_Xls 一行（4027 技能重置）。
// returnItemId 是技能升级消耗的返还材料 id，costItemId 指向 ItemcostData_Xls 一行，
// 其 moneyCost[0] 就是按该返还材料数量计费的重置费用。
type SkillIntensifyReturnConfig struct {
	ID           int32 `json:"id"`
	ReturnItemID int32 `json:"returnItemId"`
	CostItemID   int32 `json:"costItemId"`
}

// ============================================================================
// 科技树配表（4033 星级奖励 / 4035 树与节点）
//
// 数据源：server/data/config 由 client_dump/lua/Game/Excel 三张 Lua 表结构化转换
// （TechtreestarrewardData_Xls 78 行、TechtreeData_Xls 22 行、TechtreenodeData_Xls 274 行）；
// reward 为 {{itemid,rewardnum}} 列表，unlockNode/childNode 为完整节点 id 数组。
// ============================================================================

// TechTreeRewardEntry 对应 TechtreestarrewardData_Xls.reward 元素（关键字是 rewardnum，不是 costnum）。
type TechTreeRewardEntry struct {
	ItemID    int32 `json:"itemid"`
	RewardNum int32 `json:"rewardnum"`
}

// TechTreeStarRewardConfig 是 TechtreestarrewardData_Xls 一行：
// starLevel 是科技树星级门槛（12/18/…/72）；unlockNode 是领奖后解锁的节点 id 列表（空表表示不解锁）。
type TechTreeStarRewardConfig struct {
	ID         int32                 `json:"id"`
	StarLevel  int32                 `json:"starLevel"`
	Reward     []TechTreeRewardEntry `json:"reward"`
	Desc       string                `json:"desc"`
	ItemShow   int32                 `json:"itemshow"`
	UnlockNode []int32               `json:"unlockNode"`
}

// TechTreeConfig 是 TechtreeData_Xls 一行（科技树本体：根节点与星级奖励档位）。
type TechTreeConfig struct {
	ID          int32   `json:"id"`
	AGTeam      int32   `json:"agTeam"`
	TeamName    string  `json:"TeamName"`
	RootNode    []int32 `json:"rootNode"`
	StarRewards []int32 `json:"starRewards"`
	Open        int32   `json:"open"`
}

// TechTreeNodeConfig 是 TechtreenodeData_Xls 一行（节点解锁链）。
type TechTreeNodeConfig struct {
	ID            int32   `json:"id"`
	AGID          int32   `json:"agId"`
	Number        string  `json:"number"`
	Desc          string  `json:"desc"`
	ChildNode     []int32 `json:"childNode"`
	UnlockStarNum int32   `json:"unlockStarNum"`
	Entry         int32   `json:"entry"`
	Team          int32   `json:"team"`
	UnLockAgID    []int32 `json:"UnLockAgId"`
	UnLockAgNum   int32   `json:"UnLockAgNum"`
}

// TechTreeReward 按 techTreeRewardId 返回星级奖励行。
func (g *AGGrowth) TechTreeReward(rewardID int32) (*TechTreeStarRewardConfig, bool) {
	if g == nil {
		return nil, false
	}
	row, ok := g.techRewards[rewardID]
	return row, ok
}

// TechTreeRewardCount 返回已加载的星级奖励行数（测试/审计用）。
func (g *AGGrowth) TechTreeRewardCount() int {
	if g == nil {
		return 0
	}
	return len(g.techRewards)
}

// TechTree 按 id 返回科技树行。
func (g *AGGrowth) TechTree(treeID int32) (*TechTreeConfig, bool) {
	if g == nil {
		return nil, false
	}
	row, ok := g.techTrees[treeID]
	return row, ok
}

// TechTreeCount 返回已加载的科技树行数（测试/审计用）。
func (g *AGGrowth) TechTreeCount() int {
	if g == nil {
		return 0
	}
	return len(g.techTrees)
}

// TechTrees 返回按 ID 升序排列的全部科技树配置（供 4035/4038/10002 稳定构建默认解锁文件）。
func (g *AGGrowth) TechTrees() []*TechTreeConfig {
	if g == nil || len(g.techTrees) == 0 {
		return nil
	}
	ids := make([]int32, 0, len(g.techTrees))
	for id := range g.techTrees {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]*TechTreeConfig, 0, len(ids))
	for _, id := range ids {
		if row := g.techTrees[id]; row != nil {
			out = append(out, row)
		}
	}
	return out
}

// TechTreeNode 按 id 返回科技树节点行。
func (g *AGGrowth) TechTreeNode(nodeID int32) (*TechTreeNodeConfig, bool) {
	if g == nil {
		return nil, false
	}
	row, ok := g.techNodes[nodeID]
	return row, ok
}

// TechTreeNodeCount 返回已加载的科技树节点行数（测试/审计用）。
func (g *AGGrowth) TechTreeNodeCount() int {
	if g == nil {
		return 0
	}
	return len(g.techNodes)
}

// TechTreeRewardState 复刻 HandbookDataManager.GetTechTreeRewardState 的门槛判定：
// curStarNum < starLevel -> 1（未达成）；已领 -> 3；否则 2（可领）。第二返回值为奖励行是否存在。
func (g *AGGrowth) TechTreeRewardState(rewardID, curStarNum int32, claimed func(int32) bool) (int32, bool) {
	row, ok := g.TechTreeReward(rewardID)
	if !ok || row == nil || row.StarLevel <= 0 {
		return 0, false
	}
	if curStarNum < row.StarLevel {
		return 1, true
	}
	if claimed != nil && claimed(rewardID) {
		return 3, true
	}
	return 2, true
}

// AGGrowth 是 4001 所需的只读配表快照。
type AGGrowth struct {
	levels               map[int32]map[int32]int32 // rare -> level -> exp
	upconf               map[int32]*AGUpconfConfig
	stars                map[int32]*AGStarConfig
	meta                 map[int32]*AGMetaConfig
	itemCosts            map[int32]*ItemCostConfig // AgupconfData.costId -> 金币消耗
	maxLevelByStar       []int32
	elementRatio         float64 // Systemconfig 99900049.data1 / 10000
	maxLevelExpShareRate float64 // Systemconfig 99900100.data1 / 100（满级战姬经验折算比例）
	// starUpCost 是「star → star+1」的计费行 id（Systemconfig 99900051.data4
	// 66003941..66003945），再由 ItemcostData.moneyCost 解析成金币（4036 升星）。
	starUpCost map[int32]int32
	// skillReset 以 returnItemId 为键（客户端的 m_SkillResetCost 同口径）。
	skillReset map[int32]*SkillIntensifyReturnConfig
	// 科技树三表（4033/4035）：rewardId -> 星级奖励、treeId -> 树、nodeId -> 节点。
	techRewards map[int32]*TechTreeStarRewardConfig
	techTrees   map[int32]*TechTreeConfig
	techNodes   map[int32]*TechTreeNodeConfig
}

var (
	agGrowthMu       sync.RWMutex
	agGrowthMgr      *ConfigManager
	agGrowthMgrEpoch uint64
	agGrowthDir      string
	agGrowthLoaded   bool
	agGrowthCfg      *AGGrowth
	agGrowthErr      error
)

func normalizeConfigDirKey(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return filepath.Clean(dir)
}

func currentGlobalConfigReloadEpoch() uint64 {
	if mgr := PeekLoadedConfigManager(); mgr != nil {
		return mgr.reloadEpoch.Load()
	}
	return 0
}

// GetAGGrowth 返回 4001 养成配表只读快照；缺表或关键行缺失时返回 error。
// 按 (PeekLoadedConfigManager, reloadEpoch, resolvedDir) 缓存：
// 若全局 ConfigManager 已完成加载，复用其内存中的 SystemconfigData 与 ItemcostData；
// 当 ConfigManager 首次加载完成、热重载或配表目录切换时自动刷新，避免首调快照冻结。
func GetAGGrowth() (*AGGrowth, error) {
	dir, err := resolveAGConfigDir()
	if err != nil {
		return nil, err
	}
	dirKey := normalizeConfigDirKey(dir)
	mgr := PeekLoadedConfigManager()
	var mgrEpoch uint64
	if mgr != nil {
		mgrEpoch = mgr.reloadEpoch.Load()
	}

	agGrowthMu.RLock()
	if agGrowthLoaded && agGrowthMgr == mgr && agGrowthMgrEpoch == mgrEpoch && agGrowthDir == dirKey {
		cfg, loadErr := agGrowthCfg, agGrowthErr
		agGrowthMu.RUnlock()
		return cfg, loadErr
	}
	agGrowthMu.RUnlock()

	agGrowthMu.Lock()
	defer agGrowthMu.Unlock()
	if agGrowthLoaded && agGrowthMgr == mgr && agGrowthMgrEpoch == mgrEpoch && agGrowthDir == dirKey {
		return agGrowthCfg, agGrowthErr
	}
	cfg, loadErr := loadAGGrowthWithManager(dir, mgr)
	agGrowthMgr = mgr
	agGrowthMgrEpoch = mgrEpoch
	agGrowthDir = dirKey
	agGrowthCfg = cfg
	agGrowthErr = loadErr
	agGrowthLoaded = true
	return cfg, loadErr
}

// resolveAGConfigDir 复用 LoadAllConfigs 的目录探测顺序（不含 client_dump 回退）。
func resolveAGConfigDir() (string, error) {
	candidates := configDirCandidates("")
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			return c, nil
		}
	}
	return "", fmt.Errorf("ag growth config dir not found in candidates: %v", candidates)
}

func loadAGGrowthWithManager(dir string, mgr *ConfigManager) (*AGGrowth, error) {
	var sharedSys map[int32]*SystemConfig
	var sharedItemCosts map[int32]*ItemCostConfig
	if mgr != nil {
		mgr.mu.RLock()
		if mgr.isLoaded {
			if len(mgr.systemConfigs) > 0 {
				sharedSys = mgr.systemConfigs
			}
			if len(mgr.itemCosts) > 0 {
				sharedItemCosts = mgr.itemCosts
			}
		}
		mgr.mu.RUnlock()
	}

	levelRows := map[int32]*AGLevelExpConfig{}
	if err := loadJSONMap(filepath.Join(dir, "AglevelData_Xls.json"), &levelRows); err != nil {
		return nil, fmt.Errorf("failed to load AglevelData: %w", err)
	}
	upconf := map[int32]*AGUpconfConfig{}
	if err := loadJSONMap(filepath.Join(dir, "AgupconfData_Xls.json"), &upconf); err != nil {
		return nil, fmt.Errorf("failed to load AgupconfData: %w", err)
	}
	stars := map[int32]*AGStarConfig{}
	if err := loadJSONMap(filepath.Join(dir, "AgstarData_Xls.json"), &stars); err != nil {
		return nil, fmt.Errorf("failed to load AgstarData: %w", err)
	}
	// ArmorGirlConfig 未包含 expType/star/append/counter/remould/rewards，仍需按 AGMetaConfig 加载。
	meta := map[int32]*AGMetaConfig{}
	if err := loadJSONMap(filepath.Join(dir, "ArmorgirlData_Xls.json"), &meta); err != nil {
		return nil, fmt.Errorf("failed to load ArmorgirlData (growth meta): %w", err)
	}
	sys := sharedSys
	if len(sys) == 0 {
		sys = map[int32]*SystemConfig{}
		if err := loadJSONMap(filepath.Join(dir, "SystemconfigData_Xls.json"), &sys); err != nil {
			return nil, fmt.Errorf("failed to load SystemconfigData (growth): %w", err)
		}
	}
	// ItemcostData 是分片表：主表 6010 行 + _1 5872 行 + _2 4957 行。
	// 只加载主表时，分片里的消耗行查不到 -> 升级/升星/技能等消耗被当成 0
	// （AgupconfData.costId 指向的主键若落在分片里，扣费会静默变成免费）。
	itemCosts := sharedItemCosts
	if len(itemCosts) == 0 {
		itemCosts = map[int32]*ItemCostConfig{}
		if err := loadShardedJSONMap(dir, "ItemcostData", &itemCosts, true,
			"ItemcostData_Xls", "ItemcostData_Xls_1", "ItemcostData_Xls_2"); err != nil {
			return nil, fmt.Errorf("failed to load ItemcostData: %w", err)
		}
	}

	// SkillintensifyreturnData_Xls：4027 技能重置的返还材料 -> 计费行映射（17 行）。
	resetRows := map[int32]*SkillIntensifyReturnConfig{}
	if err := loadJSONMap(filepath.Join(dir, "SkillintensifyreturnData_Xls.json"), &resetRows); err != nil {
		return nil, fmt.Errorf("failed to load SkillintensifyreturnData: %w", err)
	}
	skillReset := make(map[int32]*SkillIntensifyReturnConfig, len(resetRows))
	for _, row := range resetRows {
		if row == nil || row.ReturnItemID <= 0 || row.CostItemID <= 0 {
			continue
		}
		skillReset[row.ReturnItemID] = row
	}
	if len(skillReset) == 0 {
		return nil, fmt.Errorf("SkillintensifyreturnData_Xls is empty")
	}

	// 科技树三表（4033 星级奖励 / 4035 树与节点）：缺表或空表 fail-fast，
	// 避免 4033 用零值门槛放行。数据由 client_dump/lua/Game/Excel 三张 Lua 表结构化转换。
	techRewards := map[int32]*TechTreeStarRewardConfig{}
	if err := loadJSONMap(filepath.Join(dir, "TechtreestarrewardData_Xls.json"), &techRewards); err != nil {
		return nil, fmt.Errorf("failed to load TechtreestarrewardData: %w", err)
	}
	techTrees := map[int32]*TechTreeConfig{}
	if err := loadJSONMap(filepath.Join(dir, "TechtreeData_Xls.json"), &techTrees); err != nil {
		return nil, fmt.Errorf("failed to load TechtreeData: %w", err)
	}
	techNodes := map[int32]*TechTreeNodeConfig{}
	if err := loadJSONMap(filepath.Join(dir, "TechtreenodeData_Xls.json"), &techNodes); err != nil {
		return nil, fmt.Errorf("failed to load TechtreenodeData: %w", err)
	}
	if len(techRewards) == 0 {
		return nil, fmt.Errorf("TechtreestarrewardData_Xls is empty")
	}
	if len(techTrees) == 0 {
		return nil, fmt.Errorf("TechtreeData_Xls is empty")
	}
	if len(techNodes) == 0 {
		return nil, fmt.Errorf("TechtreenodeData_Xls is empty")
	}
	for id, row := range techRewards {
		if row == nil || row.StarLevel <= 0 {
			return nil, fmt.Errorf("TechtreestarrewardData_Xls id=%d missing starLevel", id)
		}
	}
	g := &AGGrowth{
		levels:      make(map[int32]map[int32]int32, len(levelRows)),
		upconf:      upconf,
		stars:       stars,
		meta:        meta,
		itemCosts:   itemCosts,
		skillReset:  skillReset,
		techRewards: techRewards,
		techTrees:   techTrees,
		techNodes:   techNodes,
	}
	for _, row := range levelRows {
		if row == nil || row.Rare <= 0 || row.Level <= 0 {
			continue
		}
		if g.levels[row.Rare] == nil {
			g.levels[row.Rare] = map[int32]int32{}
		}
		g.levels[row.Rare][row.Level] = row.Exp
	}
	if len(g.levels) == 0 {
		return nil, fmt.Errorf("AglevelData_Xls is empty")
	}
	if len(g.upconf) == 0 {
		return nil, fmt.Errorf("AgupconfData_Xls is empty")
	}
	if len(g.stars) == 0 {
		return nil, fmt.Errorf("AgstarData_Xls is empty")
	}
	if len(g.meta) == 0 {
		return nil, fmt.Errorf("ArmorgirlData_Xls is empty")
	}
	// 每个 rare 的 costId 必须能解析出金币单价（itemid=1001），否则 4001 会免费升级。
	for rare, conf := range g.upconf {
		if conf == nil || conf.CostID <= 0 {
			return nil, fmt.Errorf("AgupconfData_Xls rare=%d missing costId", rare)
		}
		cost, ok := g.itemCosts[conf.CostID]
		if !ok || cost == nil {
			return nil, fmt.Errorf("ItemcostData_Xls missing id=%d (rare=%d)", conf.CostID, rare)
		}
		if _, ok := goldCostOf(cost); !ok {
			return nil, fmt.Errorf("ItemcostData_Xls id=%d: moneyCost has no itemid=1001", conf.CostID)
		}
	}

	maxLvRow, ok := sys[99900047]
	if !ok || maxLvRow == nil {
		return nil, fmt.Errorf("SystemconfigData_Xls missing 99900047 (max level by star)")
	}
	maxLvs := maxLvRow.Data4Strings()
	if len(maxLvs) == 0 {
		return nil, fmt.Errorf("SystemconfigData_Xls 99900047.data4 is empty")
	}
	for i, s := range maxLvs {
		var v int32
		if _, err := fmt.Sscanf(s, "%d", &v); err != nil || v <= 0 {
			return nil, fmt.Errorf("SystemconfigData_Xls 99900047.data4[%d] invalid: %q", i, s)
		}
		g.maxLevelByStar = append(g.maxLevelByStar, v)
	}

	ratioRow, ok := sys[99900049]
	if !ok || ratioRow == nil {
		return nil, fmt.Errorf("SystemconfigData_Xls missing 99900049 (same element exp ratio)")
	}
	g.elementRatio = float64(ratioRow.Data1Int()) / 10000

	if shareRow, ok := sys[99900100]; ok && shareRow != nil && shareRow.Data1Int() > 0 {
		g.maxLevelExpShareRate = float64(shareRow.Data1Int()) / 100
	}

	// 4036 升星金币：Systemconfig 99900051（note「升星消耗」，data2=星级、data4=计费行 id）。
	// 缺行同样 fail-fast —— 否则升星静默免费（与 4001 goldCost 同口径）。
	starUpRow, ok := sys[99900051]
	if !ok || starUpRow == nil {
		return nil, fmt.Errorf("SystemconfigData_Xls missing 99900051 (star up cost)")
	}
	starLevels := starUpRow.Data2Ints()
	starCostIDs := starUpRow.Data4Strings()
	if len(starCostIDs) == 0 || len(starLevels) != len(starCostIDs) {
		return nil, fmt.Errorf("SystemconfigData_Xls 99900051 shape mismatch: data2=%d data4=%d",
			len(starLevels), len(starCostIDs))
	}
	g.starUpCost = make(map[int32]int32, len(starCostIDs))
	for i, s := range starCostIDs {
		var id int32
		if _, err := fmt.Sscanf(s, "%d", &id); err != nil || id <= 0 {
			return nil, fmt.Errorf("SystemconfigData_Xls 99900051.data4[%d] invalid: %q", i, s)
		}
		star := starLevels[i]
		if star <= 0 {
			return nil, fmt.Errorf("SystemconfigData_Xls 99900051.data2[%d] invalid: %d", i, star)
		}
		if _, ok := g.itemCosts[id]; !ok {
			return nil, fmt.Errorf("ItemcostData_Xls missing id=%d (star up %d)", id, star)
		}
		g.starUpCost[star] = id
	}

	return g, nil
}

// LevelExp 返回 rare 在指定等级的升级所需经验。
func (g *AGGrowth) LevelExp(rare, level int32) (int32, bool) {
	if g == nil {
		return 0, false
	}
	lv, ok := g.levels[rare]
	if !ok {
		return 0, false
	}
	exp, ok := lv[level]
	return exp, ok
}

// MaxLevel 返回星级对应的等级上限（1 基；越界返回 0）。
func (g *AGGrowth) MaxLevel(star int32) int32 {
	if g == nil || star <= 0 || int(star) > len(g.maxLevelByStar) {
		return 0
	}
	return g.maxLevelByStar[star-1]
}

// UpConf 返回材料 rare 对应的经验配置。
func (g *AGGrowth) UpConf(rare int32) (*AGUpconfConfig, bool) {
	if g == nil {
		return nil, false
	}
	cfg, ok := g.upconf[rare]
	return cfg, ok
}

// Star 返回星级成长行。
func (g *AGGrowth) Star(id int32) (*AGStarConfig, bool) {
	if g == nil {
		return nil, false
	}
	cfg, ok := g.stars[id]
	return cfg, ok
}

// Meta 返回战姬静态元数据。
func (g *AGGrowth) Meta(tableID int32) (*AGMetaConfig, bool) {
	if g == nil {
		return nil, false
	}
	m, ok := g.meta[tableID]
	return m, ok
}

// SkillIntensifyReturn 按 returnItemId 返回 4027 技能重置映射行
// （客户端 AGDataManager.lua:90-93 的 m_SkillResetCost 就是这张表的 returnItemId 索引）。
func (g *AGGrowth) SkillIntensifyReturn(returnItemID int32) (*SkillIntensifyReturnConfig, bool) {
	if g == nil {
		return nil, false
	}
	row, ok := g.skillReset[returnItemID]
	return row, ok
}

// SkillIntensifyReturnCount 返回已加载的 4027 映射行数（测试/审计用）。
func (g *AGGrowth) SkillIntensifyReturnCount() int {
	if g == nil {
		return 0
	}
	return len(g.skillReset)
}

// ItemCost 按 id 返回 ItemcostData_Xls 行（测试/审计用）。
func (g *AGGrowth) ItemCost(id int32) (*ItemCostConfig, bool) {
	if g == nil {
		return nil, false
	}
	cfg, ok := g.itemCosts[id]
	return cfg, ok
}

// GoldCostForRare 返回一只该 rare 材料升级所需金币（itemid=1001）。
func (g *AGGrowth) GoldCostForRare(rare int32) (int64, bool) {
	if g == nil {
		return 0, false
	}
	conf, ok := g.upconf[rare]
	if !ok || conf == nil || conf.CostID <= 0 {
		return 0, false
	}
	cost, ok := g.itemCosts[conf.CostID]
	if !ok || cost == nil {
		return 0, false
	}
	v, ok := goldCostOf(cost)
	return int64(v), ok
}

// StarUpGold 返回 star → star+1 的金币消耗（4036 进阶）。
//
// 数据链：SystemconfigData_Xls[99900051].data4 里该星级对应 ItemcostData_Xls 主键
// （66003941..66003945），该行 moneyCost[itemid=1001] 即金币数（3★→4★ = 2000，
// 与客户端 UIAGInfo_StrongTabCtrl.lua:338 RefreshCost 同源）。
func (g *AGGrowth) StarUpGold(star int32) (int64, bool) {
	if g == nil {
		return 0, false
	}
	id, ok := g.starUpCost[star]
	if !ok || id <= 0 {
		return 0, false
	}
	cost, ok := g.itemCosts[id]
	if !ok || cost == nil {
		return 0, false
	}
	v, ok := goldCostOf(cost)
	return int64(v), ok
}

func goldCostOf(c *ItemCostConfig) (int32, bool) {
	if c == nil {
		return 0, false
	}
	for _, m := range c.MoneyCost {
		if m.ItemID == 1001 {
			return m.CostNum, true
		}
	}
	return 0, false
}

// ElementRatio 返回同属性经验加成比率（99900049.data1 / 10000）。
func (g *AGGrowth) ElementRatio() float64 {
	if g == nil {
		return 0
	}
	return g.elementRatio
}

// MaxLevelExpShareRatio 返回满级战姬溢出经验折算比例（99900100.data1 / 100，默认 0）。
func (g *AGGrowth) MaxLevelExpShareRatio() float64 {
	if g == nil {
		return 0
	}
	return g.maxLevelExpShareRate
}
