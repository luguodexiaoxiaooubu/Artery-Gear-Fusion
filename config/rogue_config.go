package config

import (
	"fmt"
	"sort"
	"strings"
	"sync"
)

var (
	rogueSkillGroupMaxTiersMu sync.RWMutex
	rogueSkillGroupMaxTiers   = make(map[int32]int32)
)

// ============================================================================
// M28 远途试炼（Rogue）11 张原生 Lua 配表无损解析与外键校验
//
// 依据：AGENTS.md §1 / §3 / §8.5 —— 不改动 server/data/config/ 下任何 JSON，
// 直接从 client_dump/configs_lua/Rogue*Data_Xls.lua 无损加载 11 张原表，彻底
// 规避旧导出 JSON 中 nodeNum / nodePool / eventParm / rewardId 等数组列截断问题。
// ============================================================================

// RogueConfigEntry 对应 RogueconfigData_Xls 单行（全局常量表，18 项）。
type RogueConfigEntry struct {
	ID          int32
	SettingName string
	Value       []int32
}

// RogueGlobalConfig 汇总 RogueconfigData_Xls 的 18 项强类型常量。
type RogueGlobalConfig struct {
	OpenLevel            int32   // id=1  openLevel=45
	AGTeamMax            int32   // id=2  agTeamMax=12
	PointMax             int32   // id=3  pointMax=7000
	PointRefreshType     int32   // id=4  pointRefreshType=7
	MultiRewardCount     int32   // id=5  multiRewardCount=6
	MultiRewardTimes     int32   // id=6  multiRewardTimes=3
	MultiRewardRefresh   int32   // id=7  multiRewardRefresh=7
	RogueCD              int32   // id=8  rogueCd=300
	EventDecay           int32   // id=9  eventDecay=9
	DefaultUnlockChapter []int32 // id=10 defaultUnlockChapter={1001,1002,1003}
	RoguePointCurrency   int32   // id=11 roguePoint=1802
	RogueCurrency        int32   // id=12 rogueCurrency=1803
	EventRecoverPerc     int32   // id=13 rogueEventRecoverPerc=10
	EventRecoverConsume  int32   // id=14 rogueEventRecoverConsume=10
	EventReviveConsume   int32   // id=15 rogueEventReviveConsume=80
	ItemRecoverPerc      int32   // id=16 rogueItemRecoverPerc=50
	RecoverItemID        int32   // id=17 rogueRecoverItem=1804
	ReviveItemID         int32   // id=18 rogueReviveItem=1805
}

// RogueEventGroupConfig 对应 RogueeventgroupData_Xls（493 行）。
type RogueEventGroupConfig struct {
	ID          int32
	EventPool   int32
	EventWeight int32
	EventType   int32 // 1=事件组 2=单选分支 3=多选多分支
	EventParm1  []int32
	EventParm2  []int32
	EventParm3  []int32
	EventPoint  int32
	EventCoin   int32
}

// RogueEventConfig 对应 RogueeventData_Xls（563 行，18 种 eventType）。
type RogueEventConfig struct {
	ID         int32
	EventType  int32 // 1..18
	EventParm1 []int32
	EventParm2 []int32
	EventParm3 []int32
}

// RogueUniqueIncreaseConfig 对应 RogueuniqueincreaseData_Xls（32 行增幅核心/奇物）。
// 注意：RogueSupportAGConfig 与 RogueSkillGroupConfig 已定义于 mothership_support_tables_gen.go，这里直接复用。
type RogueUniqueIncreaseConfig struct {
	ID            int32
	Icon          string
	Star          int32
	FunctionGroup int32 // 1=战斗类, 2=功能类（权重/得币）
	CodexShow     int32
	EffectGroup   int32 // effectInfo.group
	EffectWeight  int32 // effectInfo.weight
	EffectGetCoin int32 // effectInfo.getCoin
}

// RogueCodexRewardConfig 对应 RoguecodexrewardData_Xls（17 行图鉴收集奖励）。
type RogueCodexRewardConfig struct {
	ID        int32
	CodexType int32 // 1=支援战姬, 2=祝福, 3=增幅核心
	StarCnt   int32
	RewardID  int32
}

func defaultRogueGlobalConfig() RogueGlobalConfig {
	return RogueGlobalConfig{
		OpenLevel:            45,
		AGTeamMax:            12,
		PointMax:             7000,
		PointRefreshType:     7,
		MultiRewardCount:     6,
		MultiRewardTimes:     3,
		MultiRewardRefresh:   7,
		RogueCD:              300,
		EventDecay:           9,
		DefaultUnlockChapter: []int32{1001, 1002, 1003},
		RoguePointCurrency:   1802,
		RogueCurrency:        1803,
		EventRecoverPerc:     10,
		EventRecoverConsume:  10,
		EventReviveConsume:   80,
		ItemRecoverPerc:      50,
		RecoverItemID:        1804,
		ReviveItemID:         1805,
	}
}

func rogueLuaPath(actualDir, fileName string) string {
	return resolveLuaXlsPath(actualDir, "", fileName)
}

func stripLuaBraces(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		return s[1 : len(s)-1]
	}
	return ""
}

// loadRogueLuaTablesLocked 从原始 Rogue*Data_Xls.lua 加载全部 11 张肉鸽表并校验自洽性。
//
// 若环境找不到 RogueconfigData_Xls.lua（仅含最小 JSON 夹具的合成单测目录），
// 返回 loaded=false，沿用 combat_config.go 加载的 JSON 兜底数据。
func (m *ConfigManager) loadRogueLuaTablesLocked(actualDir string) (loaded bool, err error) {
	cfgPath := rogueLuaPath(actualDir, "RogueconfigData_Xls.lua")
	if cfgPath == "" {
		return false, nil
	}

	requiredFiles := []string{
		"RogueconfigData_Xls.lua",
		"RoguechapterData_Xls.lua",
		"RoguesectionData_Xls.lua",
		"RoguenodeData_Xls.lua",
		"RogueeventgroupData_Xls.lua",
		"RogueeventData_Xls.lua",
		"RoguesupportagData_Xls.lua",
		"RogueskillgroupData_Xls.lua",
		"RogueuniqueincreaseData_Xls.lua",
		"RoguepointData_Xls.lua",
		"RoguecodexrewardData_Xls.lua",
	}
	paths := make(map[string]string, len(requiredFiles))
	for _, fn := range requiredFiles {
		p := rogueLuaPath(actualDir, fn)
		if p == "" {
			return false, fmt.Errorf("missing required rogue lua table %s", fn)
		}
		paths[fn] = p
	}

	// 1. RogueconfigData_Xls
	rawCfgs := make(map[int32]*RogueConfigEntry, 18)
	if err := scanLuaXlsRows(paths["RogueconfigData_Xls.lua"], func(id int32, kv map[string]string) {
		rawCfgs[id] = &RogueConfigEntry{
			ID:          id,
			SettingName: parseLuaString(kv["settingName"]),
			Value:       parseLuaIntSlice(kv["value"]),
		}
	}); err != nil {
		return false, fmt.Errorf("parse RogueconfigData_Xls.lua: %w", err)
	}
	g := defaultRogueGlobalConfig()
	firstVal := func(id int32, fallback int32) int32 {
		if e := rawCfgs[id]; e != nil && len(e.Value) > 0 {
			return e.Value[0]
		}
		return fallback
	}
	g.OpenLevel = firstVal(1, g.OpenLevel)
	g.AGTeamMax = firstVal(2, g.AGTeamMax)
	g.PointMax = firstVal(3, g.PointMax)
	g.PointRefreshType = firstVal(4, g.PointRefreshType)
	g.MultiRewardCount = firstVal(5, g.MultiRewardCount)
	g.MultiRewardTimes = firstVal(6, g.MultiRewardTimes)
	g.MultiRewardRefresh = firstVal(7, g.MultiRewardRefresh)
	g.RogueCD = firstVal(8, g.RogueCD)
	g.EventDecay = firstVal(9, g.EventDecay)
	if e := rawCfgs[10]; e != nil && len(e.Value) > 0 {
		g.DefaultUnlockChapter = append([]int32(nil), e.Value...)
	}
	g.RoguePointCurrency = firstVal(11, g.RoguePointCurrency)
	g.RogueCurrency = firstVal(12, g.RogueCurrency)
	g.EventRecoverPerc = firstVal(13, g.EventRecoverPerc)
	g.EventRecoverConsume = firstVal(14, g.EventRecoverConsume)
	g.EventReviveConsume = firstVal(15, g.EventReviveConsume)
	g.ItemRecoverPerc = firstVal(16, g.ItemRecoverPerc)
	g.RecoverItemID = firstVal(17, g.RecoverItemID)
	g.ReviveItemID = firstVal(18, g.ReviveItemID)

	// 2. RoguechapterData_Xls
	chapters := make(map[int32]*RogueChapterConfig, 8)
	if err := scanLuaXlsRows(paths["RoguechapterData_Xls.lua"], func(id int32, kv map[string]string) {
		rewardShow := parseLuaIntSlice(kv["rewardShow"])
		chapters[id] = &RogueChapterConfig{
			ID:               id,
			Type:             parseLuaInt32(kv["type"]),
			RewardShow:       LooseIntList(rewardShow),
			RewardShowIDs:    rewardShow,
			EnemyShow:        parseLuaIntSlice(kv["enemyShow"]),
			RewardShowDetail: parseLuaIntSlice(kv["rewardShowDetail"]),
			RcmdPower:        parseLuaInt32(kv["rcmdPower"]),
			ClearPoint:       parseLuaInt32(kv["clearPoint"]),
			UnlockAfterClear: parseLuaInt32(kv["unlockAfterClear"]),
		}
	}); err != nil {
		return false, fmt.Errorf("parse RoguechapterData_Xls.lua: %w", err)
	}

	// 3. RoguesectionData_Xls
	sections := make(map[int32]*RogueSectionConfig, 150)
	if err := scanLuaXlsRows(paths["RoguesectionData_Xls.lua"], func(id int32, kv map[string]string) {
		nodeNum := parseLuaIntSlice(kv["nodeNum"])
		var nMin, nMax int32
		if len(nodeNum) > 0 {
			nMin = nodeNum[0]
			nMax = nodeNum[0]
		}
		if len(nodeNum) > 1 {
			nMax = nodeNum[1]
		}
		sections[id] = &RogueSectionConfig{
			ID:          id,
			ChapterID:   parseLuaInt32(kv["chapterId"]),
			NodeNum:     LooseIntList(nodeNum),
			NodeNumMin:  nMin,
			NodeNumMax:  nMax,
			NodePool:    parseLuaIntSlice(kv["nodePool"]),
			NodePool2:   parseLuaIntSlice(kv["nodePool2"]),
			NodePool3:   parseLuaIntSlice(kv["nodePool3"]),
			SectionPct:  parseLuaInt32(kv["sectionPct"]),
			InitSection: parseLuaInt32(kv["initSection"]),
		}
	}); err != nil {
		return false, fmt.Errorf("parse RoguesectionData_Xls.lua: %w", err)
	}

	// 4. RoguenodeData_Xls
	nodes := make(map[int32]*RogueNodeConfig, 500)
	if err := scanLuaXlsRows(paths["RoguenodeData_Xls.lua"], func(id int32, kv map[string]string) {
		nodes[id] = &RogueNodeConfig{
			ID:             id,
			NodePool:       parseLuaInt32(kv["nodePool"]),
			NodeType:       parseLuaString(kv["nodeType"]),
			NodeIcon:       parseLuaString(kv["nodeIcon"]),
			NodeBg:         parseLuaString(kv["nodeBg"]),
			EventCount:     parseLuaInt32(kv["eventCount"]),
			CertainEventID: parseLuaInt32(kv["certainEventId"]),
		}
	}); err != nil {
		return false, fmt.Errorf("parse RoguenodeData_Xls.lua: %w", err)
	}

	// 5. RogueeventgroupData_Xls
	eventGroups := make(map[int32]*RogueEventGroupConfig, 512)
	eventGroupsByPool := make(map[int32][]*RogueEventGroupConfig, 512)
	if err := scanLuaXlsRows(paths["RogueeventgroupData_Xls.lua"], func(id int32, kv map[string]string) {
		eg := &RogueEventGroupConfig{
			ID:          id,
			EventPool:   parseLuaInt32(kv["eventPool"]),
			EventWeight: parseLuaInt32(kv["eventWeight"]),
			EventType:   parseLuaInt32(kv["eventType"]),
			EventParm1:  parseLuaIntSlice(kv["eventParm1"]),
			EventParm2:  parseLuaIntSlice(kv["eventParm2"]),
			EventParm3:  parseLuaIntSlice(kv["eventParm3"]),
			EventPoint:  parseLuaInt32(kv["eventPoint"]),
			EventCoin:   parseLuaInt32(kv["eventCoin"]),
		}
		eventGroups[id] = eg
		eventGroupsByPool[eg.EventPool] = append(eventGroupsByPool[eg.EventPool], eg)
	}); err != nil {
		return false, fmt.Errorf("parse RogueeventgroupData_Xls.lua: %w", err)
	}
	for pool := range eventGroupsByPool {
		list := eventGroupsByPool[pool]
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	}

	// 6. RogueeventData_Xls
	events := make(map[int32]*RogueEventConfig, 600)
	if err := scanLuaXlsRows(paths["RogueeventData_Xls.lua"], func(id int32, kv map[string]string) {
		events[id] = &RogueEventConfig{
			ID:         id,
			EventType:  parseLuaInt32(kv["eventType"]),
			EventParm1: parseLuaIntSlice(kv["eventParm1"]),
			EventParm2: parseLuaIntSlice(kv["eventParm2"]),
			EventParm3: parseLuaIntSlice(kv["eventParm3"]),
		}
	}); err != nil {
		return false, fmt.Errorf("parse RogueeventData_Xls.lua: %w", err)
	}

	// 7. RoguesupportagData_Xls
	supportAGs := make(map[int32]*RogueSupportAGConfig, 24)
	supportAGIDs := make([]int32, 0, 24)
	if err := scanLuaXlsRows(paths["RoguesupportagData_Xls.lua"], func(id int32, kv map[string]string) {
		cfg := &RogueSupportAGConfig{
			ID:               id,
			Group:            parseLuaInt32(kv["group"]),
			BaseAg:           parseLuaInt32(kv["baseAg"]),
			SupportAgID:      parseLuaInt32(kv["supportAgId"]),
			SkillGroup:       parseLuaInt32(kv["skillGroup"]),
			UpgradeCondition: parseLuaInt32(kv["upgradeCondition"]),
			SkillInfo:        parseLuaString(kv["skillInfo"]),
			LevelupInfo:      parseLuaString(kv["levelupInfo"]),
			UpgradeID:        parseLuaIntSlice(kv["upgradeId"]),
			UpgradeSkill:     parseLuaIntSlice(kv["upgradeSkill"]),
			Unlock:           parseLuaInt32(kv["unlock"]),
			CodexShow:        parseLuaInt32(kv["codexShow"]),
		}
		if inner := stripLuaBraces(kv["unlockContent"]); inner != "" {
			sub := parseLuaTableKV(inner)
			cfg.UnlockChapter = parseLuaInt32(sub["chapter"])
			cfg.UnlockClearTimes = parseLuaInt32(sub["cleartimes"])
			cfg.UnlockSupportNum = parseLuaInt32(sub["supportnum"])
		}
		supportAGs[id] = cfg
		supportAGIDs = append(supportAGIDs, id)
	}); err != nil {
		return false, fmt.Errorf("parse RoguesupportagData_Xls.lua: %w", err)
	}
	sort.Slice(supportAGIDs, func(i, j int) bool { return supportAGIDs[i] < supportAGIDs[j] })

	// 8. RogueskillgroupData_Xls
	skillGroups := make(map[int32]*RogueSkillGroupConfig, 72)
	skillGroupIDs := make([]int32, 0, 72)
	parsedMaxTiers := make(map[int32]int32, 72)
	if err := scanLuaXlsRows(paths["RogueskillgroupData_Xls.lua"], func(id int32, kv map[string]string) {
		changeAvail := parseLuaInt32(kv["changeAvailable"])
		star := parseLuaInt32(kv["star"])
		skillGroups[id] = &RogueSkillGroupConfig{
			ID:              id,
			Group:           parseLuaInt32(kv["group"]),
			Icon:            parseLuaString(kv["icon"]),
			ChangeAvailable: changeAvail,
			Star:            star,
			EventLink:       parseLuaInt32(kv["eventLink"]),
			GetCost:         parseLuaInt32(kv["getCost"]),
			UpdateCost:      parseLuaInt32(kv["updateCost"]),
			ChangeCost:      parseLuaInt32(kv["changeCost"]),
			CodexShow:       parseLuaInt32(kv["codexShow"]),
		}
		// 严格按配表实际存在的 info1..info3 列确定 MaxTier：
		// 40301..40304 虽为 3★ 但仅配置 info0..info2（无 info3），MaxTier=2；
		// 其余 3★ 有 info3 -> MaxTier=3，2★ -> MaxTier=2，1★ -> MaxTier=1。
		var maxTier int32
		if parseLuaString(kv["info3"]) != "" {
			maxTier = 3
		} else if parseLuaString(kv["info2"]) != "" {
			maxTier = 2
		} else if parseLuaString(kv["info1"]) != "" {
			maxTier = 1
		}
		if maxTier <= 0 {
			if changeAvail == 1 {
				if star >= 3 {
					maxTier = 3
				} else {
					maxTier = 2
				}
			} else {
				maxTier = 1
			}
		}
		parsedMaxTiers[id] = maxTier
		skillGroupIDs = append(skillGroupIDs, id)
	}); err != nil {
		return false, fmt.Errorf("parse RogueskillgroupData_Xls.lua: %w", err)
	}
	sort.Slice(skillGroupIDs, func(i, j int) bool { return skillGroupIDs[i] < skillGroupIDs[j] })
	rogueSkillGroupMaxTiersMu.Lock()
	rogueSkillGroupMaxTiers = parsedMaxTiers
	rogueSkillGroupMaxTiersMu.Unlock()

	// 9. RogueuniqueincreaseData_Xls
	uniqueIncreases := make(map[int32]*RogueUniqueIncreaseConfig, 40)
	uniqueIncreaseIDs := make([]int32, 0, 40)
	if err := scanLuaXlsRows(paths["RogueuniqueincreaseData_Xls.lua"], func(id int32, kv map[string]string) {
		cfg := &RogueUniqueIncreaseConfig{
			ID:            id,
			Icon:          parseLuaString(kv["icon"]),
			Star:          parseLuaInt32(kv["star"]),
			FunctionGroup: parseLuaInt32(kv["functionGroup"]),
			CodexShow:     parseLuaInt32(kv["codexShow"]),
		}
		if inner := stripLuaBraces(kv["effectInfo"]); inner != "" {
			sub := parseLuaTableKV(inner)
			cfg.EffectGroup = parseLuaInt32(sub["group"])
			cfg.EffectWeight = parseLuaInt32(sub["weight"])
			cfg.EffectGetCoin = parseLuaInt32(sub["getCoin"])
		}
		uniqueIncreases[id] = cfg
		uniqueIncreaseIDs = append(uniqueIncreaseIDs, id)
	}); err != nil {
		return false, fmt.Errorf("parse RogueuniqueincreaseData_Xls.lua: %w", err)
	}
	sort.Slice(uniqueIncreaseIDs, func(i, j int) bool { return uniqueIncreaseIDs[i] < uniqueIncreaseIDs[j] })

	// 10. RoguepointData_Xls
	points := make(map[int32]*RoguePointConfig, 16)
	if err := scanLuaXlsRows(paths["RoguepointData_Xls.lua"], func(id int32, kv map[string]string) {
		points[id] = &RoguePointConfig{
			ID:       id,
			Point:    parseLuaInt32(kv["point"]),
			RewardID: parseLuaInt32(kv["rewardId"]),
		}
	}); err != nil {
		return false, fmt.Errorf("parse RoguepointData_Xls.lua: %w", err)
	}

	// 11. RoguecodexrewardData_Xls
	codexRewards := make(map[int32]*RogueCodexRewardConfig, 24)
	codexRewardIDs := make([]int32, 0, 24)
	if err := scanLuaXlsRows(paths["RoguecodexrewardData_Xls.lua"], func(id int32, kv map[string]string) {
		codexRewards[id] = &RogueCodexRewardConfig{
			ID:        id,
			CodexType: parseLuaInt32(kv["codexType"]),
			StarCnt:   parseLuaInt32(kv["starCnt"]),
			RewardID:  parseLuaInt32(kv["rewardId"]),
		}
		codexRewardIDs = append(codexRewardIDs, id)
	}); err != nil {
		return false, fmt.Errorf("parse RoguecodexrewardData_Xls.lua: %w", err)
	}
	sort.Slice(codexRewardIDs, func(i, j int) bool { return codexRewardIDs[i] < codexRewardIDs[j] })

	// 写入 ConfigManager 并构建派生索引
	m.rogueConfigEntries = rawCfgs
	m.rogueGlobal = g
	m.rogueChapters = chapters
	m.rogueSections = sections
	m.rogueNodes = nodes
	m.roguePoints = points
	m.rogueEventGroups = eventGroups
	m.rogueEventGroupsByPool = eventGroupsByPool
	m.rogueEvents = events
	m.rogueSupportAGs = supportAGs
	m.rogueSupportAGIDs = supportAGIDs
	m.rogueSkillGroups = skillGroups
	m.rogueSkillGroupIDs = skillGroupIDs
	m.rogueUniqueIncreases = uniqueIncreases
	m.rogueUniqueIncreaseIDs = uniqueIncreaseIDs
	m.rogueCodexRewards = codexRewards
	m.rogueCodexRewardIDs = codexRewardIDs

	if err := m.validateRogueTablesLocked(); err != nil {
		return false, err
	}
	return true, nil
}

func (m *ConfigManager) validateRogueTablesLocked() error {
	if len(m.rogueConfigEntries) == 0 ||
		len(m.rogueChapters) == 0 ||
		len(m.rogueSections) == 0 ||
		len(m.rogueNodes) == 0 ||
		len(m.rogueEventGroups) == 0 ||
		len(m.rogueEvents) == 0 ||
		len(m.rogueSupportAGs) == 0 ||
		len(m.rogueSkillGroups) == 0 ||
		len(m.rogueUniqueIncreases) == 0 ||
		len(m.roguePoints) == 0 ||
		len(m.rogueCodexRewards) == 0 {
		return fmt.Errorf("rogue lua tables incomplete")
	}

	g := m.rogueGlobal
	if g.OpenLevel <= 0 || g.AGTeamMax <= 0 || g.PointMax <= 0 || g.RogueCD <= 0 || len(g.DefaultUnlockChapter) == 0 {
		return fmt.Errorf("rogue global constants invalid: %+v", g)
	}
	for _, chID := range g.DefaultUnlockChapter {
		if m.rogueChapters[chID] == nil {
			return fmt.Errorf("rogue defaultUnlockChapter %d missing from RoguechapterData", chID)
		}
	}
	for _, ch := range m.rogueChapters {
		if ch.UnlockAfterClear != 0 && m.rogueChapters[ch.UnlockAfterClear] == nil {
			return fmt.Errorf("rogue chapter %d unlockAfterClear=%d missing", ch.ID, ch.UnlockAfterClear)
		}
	}

	nodesByPool := make(map[int32]int, 64)
	for _, n := range m.rogueNodes {
		nodesByPool[n.NodePool]++
	}
	for _, sec := range m.rogueSections {
		if m.rogueChapters[sec.ChapterID] == nil {
			return fmt.Errorf("rogue section %d chapterId=%d missing", sec.ID, sec.ChapterID)
		}
		for _, pool := range [][]int32{sec.NodePool, sec.NodePool2, sec.NodePool3} {
			for _, pid := range pool {
				if nodesByPool[pid] == 0 {
					return fmt.Errorf("rogue section %d nodePool=%d has no nodes", sec.ID, pid)
				}
			}
		}
	}

	for _, n := range m.rogueNodes {
		if n.CertainEventID != 0 {
			if m.rogueEventGroups[n.CertainEventID] == nil {
				return fmt.Errorf("rogue node %d certainEventId=%d missing", n.ID, n.CertainEventID)
			}
			continue
		}
		if len(m.rogueEventGroupsByPool[n.ID]) == 0 {
			return fmt.Errorf("rogue node %d has no matching eventPool in RogueeventgroupData", n.ID)
		}
	}

	for _, eg := range m.rogueEventGroups {
		for _, evID := range eg.EventParm1 {
			if m.rogueEvents[evID] == nil {
				return fmt.Errorf("rogue eventgroup %d parm1 event=%d missing", eg.ID, evID)
			}
		}
		for _, evID := range eg.EventParm2 {
			if m.rogueEvents[evID] == nil {
				return fmt.Errorf("rogue eventgroup %d parm2 event=%d missing", eg.ID, evID)
			}
		}
		for _, evID := range eg.EventParm3 {
			if m.rogueEvents[evID] == nil {
				return fmt.Errorf("rogue eventgroup %d parm3 event=%d missing", eg.ID, evID)
			}
		}
	}

	for _, sup := range m.rogueSupportAGs {
		for _, uid := range sup.UpgradeID {
			if m.rogueSupportAGs[uid] == nil {
				return fmt.Errorf("rogue supportag %d upgradeId=%d missing", sup.ID, uid)
			}
		}
		if sup.UnlockChapter != 0 && m.rogueChapters[sup.UnlockChapter] == nil {
			return fmt.Errorf("rogue supportag %d unlock chapter=%d missing", sup.ID, sup.UnlockChapter)
		}
	}
	return nil
}

// validateRogueCrossTableRefsLocked 在 Wave B（所有战斗/奖池表就绪后）校验肉鸽跨表引用。
func (m *ConfigManager) validateRogueCrossTableRefsLocked() error {
	if len(m.rogueEvents) == 0 {
		return nil
	}
	if len(m.battles) > 0 {
		for _, ev := range m.rogueEvents {
			if ev.EventType >= 1 && ev.EventType <= 3 {
				if len(ev.EventParm1) == 0 {
					return fmt.Errorf("rogue battle event %d has empty eventParm1", ev.ID)
				}
				if m.battles[ev.EventParm1[0]] == nil {
					return fmt.Errorf("rogue battle event %d battleId=%d missing from BattleData", ev.ID, ev.EventParm1[0])
				}
			}
		}
	}
	if len(m.rewardPoolGroups) > 0 {
		for _, pt := range m.roguePoints {
			if len(m.rewardPoolGroups[pt.RewardID]) == 0 {
				return fmt.Errorf("rogue point %d rewardId=%d missing from RewardpoolData", pt.ID, pt.RewardID)
			}
		}
		for _, cr := range m.rogueCodexRewards {
			if len(m.rewardPoolGroups[cr.RewardID]) == 0 {
				return fmt.Errorf("rogue codex reward %d rewardId=%d missing from RewardpoolData", cr.ID, cr.RewardID)
			}
		}
		for _, ev := range m.rogueEvents {
			if ev.EventType == 15 {
				for _, poolID := range ev.EventParm1 {
					if len(m.rewardPoolGroups[poolID]) == 0 {
						return fmt.Errorf("rogue reward event %d pool=%d missing from RewardpoolData", ev.ID, poolID)
					}
				}
			}
		}
	}
	return nil
}

// ---- 访问器 ----

func (m *ConfigManager) RogueGlobal() RogueGlobalConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	g := m.rogueGlobal
	if g.OpenLevel == 0 {
		return defaultRogueGlobalConfig()
	}
	g.DefaultUnlockChapter = append([]int32(nil), g.DefaultUnlockChapter...)
	return g
}

func (m *ConfigManager) RogueEventGroup(id int32) (*RogueEventGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueEventGroups[id]
	return c, ok
}

func (m *ConfigManager) RogueEventGroupsInPool(pool int32) []*RogueEventGroupConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.rogueEventGroupsByPool[pool]
	out := make([]*RogueEventGroupConfig, len(list))
	copy(out, list)
	return out
}

func (m *ConfigManager) RogueEvent(id int32) (*RogueEventConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueEvents[id]
	return c, ok
}

func (m *ConfigManager) RogueSupportAG(id int32) (*RogueSupportAGConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueSupportAGs[id]
	return c, ok
}

func (m *ConfigManager) RogueAllSupportAGs() []*RogueSupportAGConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.rogueSupportAGsSorted)
	}
	out := make([]*RogueSupportAGConfig, 0, len(m.rogueSupportAGIDs))
	for _, id := range m.rogueSupportAGIDs {
		if c := m.rogueSupportAGs[id]; c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (m *ConfigManager) RogueSkillGroup(id int32) (*RogueSkillGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueSkillGroups[id]
	return c, ok
}

// RogueSkillGroupMaxTier 返回指定祝福在 RogueskillgroupData_Xls 中由 info1..info3 决定的最大强化分支档位。
// 40301..40304 无 info3 返回 2；其余 3★ 返回 3，2★ 返回 2，1★ 返回 1。
func (m *ConfigManager) RogueSkillGroupMaxTier(id int32) int32 {
	sg, ok := m.RogueSkillGroup(id)
	if !ok || sg == nil {
		return 0
	}
	rogueSkillGroupMaxTiersMu.RLock()
	mt, has := rogueSkillGroupMaxTiers[id]
	rogueSkillGroupMaxTiersMu.RUnlock()
	if has && mt > 0 {
		return mt
	}
	if sg.ChangeAvailable == 1 {
		if sg.Star >= 3 {
			return 3
		}
		return 2
	}
	return 1
}

func (m *ConfigManager) RogueAllSkillGroups() []*RogueSkillGroupConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.rogueSkillGroupsSorted)
	}
	out := make([]*RogueSkillGroupConfig, 0, len(m.rogueSkillGroupIDs))
	for _, id := range m.rogueSkillGroupIDs {
		if c := m.rogueSkillGroups[id]; c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (m *ConfigManager) RogueUniqueIncrease(id int32) (*RogueUniqueIncreaseConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueUniqueIncreases[id]
	return c, ok
}

func (m *ConfigManager) RogueAllUniqueIncreases() []*RogueUniqueIncreaseConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.rogueUniqueIncreasesSorted)
	}
	out := make([]*RogueUniqueIncreaseConfig, 0, len(m.rogueUniqueIncreaseIDs))
	for _, id := range m.rogueUniqueIncreaseIDs {
		if c := m.rogueUniqueIncreases[id]; c != nil {
			out = append(out, c)
		}
	}
	return out
}

func (m *ConfigManager) RogueCodexReward(id int32) (*RogueCodexRewardConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueCodexRewards[id]
	return c, ok
}

func (m *ConfigManager) RogueAllCodexRewards() []*RogueCodexRewardConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.rogueCodexRewardsSorted)
	}
	out := make([]*RogueCodexRewardConfig, 0, len(m.rogueCodexRewardIDs))
	for _, id := range m.rogueCodexRewardIDs {
		if c := m.rogueCodexRewards[id]; c != nil {
			out = append(out, c)
		}
	}
	return out
}
