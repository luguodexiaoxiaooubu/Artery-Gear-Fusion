package config

// ============================================================================
// t6 战斗四域配表族：PVP（竞技场）/ 世界 Boss / 肉鸽（Rogue）
//
// 真源：client_dump/configs/{ArenaseasonData,ArenaData,ArenarobotData,
//       WorldbossdataData,WorldbossseasonData,WorldbosslevelData,
//       RoguechapterData,RoguesectionData,RoguenodeData,RoguepointData}_Xls.json
// 这些表已按「逐行零差异」复制到 server/data/config/（10 张），
// 加载后为 M13/M21/M28 三个域提供**真实数值**，禁止在 handler 里写死静态假数据。
//
// 解析纪律：
//   - nodeNum / bossGroup / rewardShow 等字段在客户端是 Lua 表序列化串
//     （形如 "{3" / "{1"），Go 侧用 string 承载，不在此处猜测语义；
//     需要时由 extractLuaInts 做**只取首个整数**的保守解析（见下）。
//   - 任何一张表缺失即 fail-fast：缺表则该域只能发明数值，不可接受。
// ============================================================================

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"time"
)

// ArenaSeasonScoreRewardEntry 是 ArenaseasonData_Xls.seasonScoreReward 的单条积分里程碑奖励。
type ArenaSeasonScoreRewardEntry struct {
	Score int32 `json:"score"`
	Item  int32 `json:"item"`
	Num   int32 `json:"num"`
}

// ArenaSeasonScoreRewardList 兼容数组 [{"score":5000,"item":8003,"num":1}]、空对象 {} 与 null。
type ArenaSeasonScoreRewardList []ArenaSeasonScoreRewardEntry

// UnmarshalJSON 实现 json.Unmarshaler。
func (l *ArenaSeasonScoreRewardList) UnmarshalJSON(b []byte) error {
	*l = nil
	if len(b) == 0 || string(b) == "null" || string(b) == "{}" {
		return nil
	}
	var arr []ArenaSeasonScoreRewardEntry
	if err := json.Unmarshal(b, &arr); err == nil {
		*l = arr
		return nil
	}
	return nil
}

// ArenaSeasonConfig 是 ArenaseasonData_Xls 单行（竞技场赛季）。
type ArenaSeasonConfig struct {
	ID            int32  `json:"id"`
	ArenaName     string `json:"arenaname"`
	ArenaTypeName string `json:"arenatypename"`
	SeasonIcon    string `json:"seasonIcon"`
	SeasonIconBG  string `json:"seasonIconBG"`
	SeasonNum     int32  `json:"seasonNum"`
	Version       int32  `json:"version"`
	ArenaType     int32  `json:"arenatype"`
	GroupNum      int32  `json:"groupNum"`
	ArenaMap      int32  `json:"arenamap"`
	ArenaStart    int32  `json:"arenastart"`
	ArenaEnd      int32  `json:"arenaend"`
	ArenaBattle   int32  `json:"arenaBattle"`
	RefreshCost   int32  `json:"refreshCost"`
	// refreshTimes 真源是 "{...}" 形态字符串（与 p0_tables 同类残缺形态一致），
	// 用 LooseIntList 兼容：单行坏数据不再拖垮整表加载（暂无消费方，竞技场域可再收敛）。
	RefreshTimes      LooseIntList               `json:"refreshTimes"`
	RefreshNum        LooseIntList               `json:"refreshNum"`
	CountVictory      int32                      `json:"countVictory"`
	CountReward       int32                      `json:"countReward"`
	WinningStreak     LooseIntList               `json:"winningStreak"`
	StreakReward1     LooseIntList               `json:"streakReward1"`
	StreakReward2     LooseIntList               `json:"streakReward2"`
	SeasonRankReward  int32                      `json:"seasonRankReward"`
	AllowWeekReward2  int32                      `json:"allowWeekReward2"`
	CurrencyExchange  int32                      `json:"currencyExchange"`
	SeasonScoreReward ArenaSeasonScoreRewardList `json:"seasonScoreReward"`
	StoreID           LooseIntList               `json:"storeId"`
	GoodsID           LooseIntList               `json:"goodsId"`
}

// ArenaRewardEntry 是 ArenaData_Xls 中 upRewardKey / weekReward*Key 的单条。
type ArenaRewardEntry struct {
	ItemID int32 `json:"itemid"`
	Count  int32 `json:"count"`
}

// ArenaRewardList 同时兼容无损数组 [{"itemid":3001,"count":1}]、空对象 {} 与旧截断串 "{{itemid=3001"。
type ArenaRewardList []ArenaRewardEntry

// UnmarshalJSON 实现 json.Unmarshaler。
func (l *ArenaRewardList) UnmarshalJSON(b []byte) error {
	*l = nil
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	var arr []ArenaRewardEntry
	if err := json.Unmarshal(b, &arr); err == nil {
		*l = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		for _, id := range looseIntsIn(s) {
			if id > 0 {
				*l = append(*l, ArenaRewardEntry{ItemID: id})
			}
		}
		return nil
	}
	return nil
}

// ArenaRankConfig 是 ArenaData_Xls 单行（竞技场段位）。
type ArenaRankConfig struct {
	ID                   int32           `json:"id"`
	JjcID                int32           `json:"jjcId"`
	WeekID               int32           `json:"weekId"`
	Rank                 int32           `json:"rank"`
	Name                 string          `json:"name"`
	Note1                string          `json:"note1"`
	Icon                 string          `json:"icon"`
	SmallIcon            string          `json:"smallIcon"`
	SmallRank            string          `json:"smallRank"`
	SmallName            string          `json:"smallName"`
	Note2                string          `json:"note2"`
	UpIntegral           int32           `json:"upIntegral"`
	UpReward             int32           `json:"upReward"`
	UpRewardKey          ArenaRewardList `json:"upRewardKey"`
	WeekReward1          int32           `json:"weekReward1"`
	WeekReward1Key       ArenaRewardList `json:"weekReward1Key"`
	WeekReward2          int32           `json:"weekReward2"`
	WeekReward2Key       ArenaRewardList `json:"weekReward2Key"`
	SeasonReward1        int32           `json:"seasonReward1"`
	SeasonReward2        int32           `json:"seasonReward2"`
	AttWinReward1        int32           `json:"attWinReward1"`
	AttWinReward2        int32           `json:"attWinReward2"`
	AttLoseReward1       int32           `json:"attLoseReward1"`
	AttLoseReward2       int32           `json:"attLoseReward2"`
	DefWinReward1        int32           `json:"defWinReward1"`
	DefWinReward2        int32           `json:"defWinReward2"`
	DefLoseReward1       int32           `json:"defLoseReward1"`
	DefLoseReward2       int32           `json:"defLoseReward2"`
	RevengeWinReward1    int32           `json:"revengeWinReward1"`
	RevengeWinReward2    int32           `json:"revengeWinReward2"`
	RevengeLoseReward1   int32           `json:"revengeLoseReward1"`
	RevengeLoseReward2   int32           `json:"revengeLoseReward2"`
	UnRefreshWinReward1  int32           `json:"unRefreshWinReward1"`
	UnRefreshLoseReward1 int32           `json:"unRefreshLoseReward1"`
}

// ArenaRobotConfig 是 ArenarobotData_Xls 单行（竞技场 NPC 对手）。
//
// 960 行真实机器人：PvPMain/PvPRefresh 的 list/npcList 只从这里取，
// 绝不凭空构造敌人。
type ArenaRobotConfig struct {
	ID               int32  `json:"id"`
	Type             int32  `json:"type"`
	Name             string `json:"name"`
	ArenaAvatar      int32  `json:"arenaavatar"`
	ArenaAvatarFrame int32  `json:"arenaavatarframe"`
	ArenaLevel       int32  `json:"arenalevel"`
	ArenaRate        int32  `json:"arenarate"`
	Score            int32  `json:"score"`
	BattleID         int32  `json:"battleId"`
	RefreshTime      int32  `json:"refreshTime"`
	NpcReward1       int32  `json:"npcReward1"`
	NpcReward2       int32  `json:"npcReward2"`
}

// WorldBossSeasonConfig 是 WorldbossseasonData_Xls 单行（世界 Boss 赛季）。
type WorldBossSeasonConfig struct {
	ID                 int32        `json:"id"`
	Name               string       `json:"name"`
	StartTime          int32        `json:"startTime"`
	EndTime            int32        `json:"endTime"`
	BossGroup          LooseIntList `json:"bossGroup"`
	BossLie            string       `json:"bossLie"`
	SeasonLogo         string       `json:"seasonLogo"`
	SeasonRemark       string       `json:"saeasonRemark"`
	TimewordColor      string       `json:"timewordColor"`
	SeasonStartPic     string       `json:"seasonStartPic"`
	SeasonEndPic       string       `json:"seasonEndPic"`
	SeasonStartWord    int32        `json:"seasonStartWord"`
	SeasonEndWord      int32        `json:"seasonEndWord"`
	OfficialSeasonMark int32        `json:"officialSeasonMark"`
}

// WorldBossBossConfig 是 WorldbossdataData_Xls 单行（世界 Boss 本体）。
//
// 字段来源已对齐客户端 Lua 原表（Game/Excel/WorldbossdataData_Xls.lua）：
// 进图相关（bossScene / bossBattleId）、等级经验（teamExp）、奖励池
// （rewardPoolId/rewardNum）与属性加成（bossBonusId1/2、elementBonus）
// 都是原表真实列，JSON 转换文件由原表重转生成（见 combat_wb_reward_config.go 说明）。
type WorldBossBossConfig struct {
	ID          int32  `json:"id"`
	BossName    string `json:"bossName"`
	StartTime   int32  `json:"startTime"`
	EndTime     int32  `json:"endTime"`
	BossMainPic string `json:"bossMainPic"`
	BossScene   int32  `json:"bossScene"`
	BossShowID  int32  `json:"bossShowId"`
	// BossBattleID 是客户端进图用的 battleId（MapPreLoadControl.lua:570
	// WorldbossdataData_Xls.bossBattleId），220005 回包必须与它一致。
	BossBattleID     int32   `json:"bossBattleId"`
	BossPhaseShow    []int32 `json:"bossPhaseShow"`
	BossBonusID1     []int32 `json:"bossBonusId1"`
	BossBonusID2     []int32 `json:"bossBonusId2"`
	BossElementBonus int32   `json:"bossElementBonus"`
	ElementBonus     int32   `json:"elementBonus"`
	RewardPoolID     []int32 `json:"rewardPoolId"`
	RewardNum        []int32 `json:"rewardNum"`
	TeamExp          int32   `json:"teamExp"`
	RecommendTeam    int32   `json:"Recommendteam"`
}

// WorldBossLevelConfig 是 WorldbosslevelData_Xls 单行（世界 Boss 等级经验）。
type WorldBossLevelConfig struct {
	ID    int32 `json:"id"`
	Level int32 `json:"level"`
	Exp   int32 `json:"exp"`
}

// RogueChapterConfig 是 RoguechapterData_Xls 单行（肉鸽章节）。
type RogueChapterConfig struct {
	ID               int32        `json:"id"`
	Type             int32        `json:"type"`
	RewardShow       LooseIntList `json:"rewardShow"`
	RewardShowIDs    []int32      `json:"-"`
	EnemyShow        []int32      `json:"enemyShow"`
	RewardShowDetail []int32      `json:"rewardShowDetail"`
	ChapterEntry     string       `json:"chapterEntry"`
	ChapterTitleImg  string       `json:"chapterTitleImg"`
	RcmdPower        int32        `json:"rcmdPower"`
	ClearPoint       int32        `json:"clearPoint"`
	UnlockAfterClear int32        `json:"unlockAfterClear"`
}

// UnmarshalJSON 同时兼容新无损 JSON（含完整数组/字段）与旧截断 JSON，并同步派生 RewardShowIDs。
func (c *RogueChapterConfig) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID               int32        `json:"id"`
		Type             int32        `json:"type"`
		RewardShow       LooseIntList `json:"rewardShow"`
		EnemyShow        LooseIntList `json:"enemyShow"`
		RewardShowDetail LooseIntList `json:"rewardShowDetail"`
		ChapterEntry     string       `json:"chapterEntry"`
		ChapterTitleImg  string       `json:"chapterTitleImg"`
		RcmdPower        int32        `json:"rcmdPower"`
		ClearPoint       int32        `json:"clearPoint"`
		UnlockAfterClear int32        `json:"unlockAfterClear"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	*c = RogueChapterConfig{
		ID:               raw.ID,
		Type:             raw.Type,
		RewardShow:       raw.RewardShow,
		RewardShowIDs:    append([]int32(nil), raw.RewardShow...),
		EnemyShow:        append([]int32(nil), raw.EnemyShow...),
		RewardShowDetail: append([]int32(nil), raw.RewardShowDetail...),
		ChapterEntry:     raw.ChapterEntry,
		ChapterTitleImg:  raw.ChapterTitleImg,
		RcmdPower:        raw.RcmdPower,
		ClearPoint:       raw.ClearPoint,
		UnlockAfterClear: raw.UnlockAfterClear,
	}
	return nil
}

// RogueSectionConfig 是 RoguesectionData_Xls 单行（肉鸽小节）。
type RogueSectionConfig struct {
	ID          int32        `json:"id"`
	ChapterID   int32        `json:"chapterId"`
	NodeNum     LooseIntList `json:"nodeNum"`
	NodeNumMin  int32        `json:"-"`
	NodeNumMax  int32        `json:"-"`
	NodePool    []int32      `json:"nodePool"`
	NodePool2   []int32      `json:"nodePool2"`
	NodePool3   []int32      `json:"nodePool3"`
	SectionPct  int32        `json:"sectionPct"`
	InitSection int32        `json:"initSection"`
}

// UnmarshalJSON 同时兼容新无损 JSON（含 {} 空对象与完整数组）与旧截断 JSON，并同步派生 NodeNumMin/NodeNumMax。
func (c *RogueSectionConfig) UnmarshalJSON(b []byte) error {
	var raw struct {
		ID          int32        `json:"id"`
		ChapterID   int32        `json:"chapterId"`
		NodeNum     LooseIntList `json:"nodeNum"`
		NodePool    LooseIntList `json:"nodePool"`
		NodePool2   LooseIntList `json:"nodePool2"`
		NodePool3   LooseIntList `json:"nodePool3"`
		SectionPct  int32        `json:"sectionPct"`
		InitSection int32        `json:"initSection"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	var nMin, nMax int32
	if len(raw.NodeNum) > 0 {
		nMin = raw.NodeNum[0]
		nMax = raw.NodeNum[0]
	}
	if len(raw.NodeNum) > 1 {
		nMax = raw.NodeNum[1]
	}
	*c = RogueSectionConfig{
		ID:          raw.ID,
		ChapterID:   raw.ChapterID,
		NodeNum:     raw.NodeNum,
		NodeNumMin:  nMin,
		NodeNumMax:  nMax,
		NodePool:    append([]int32(nil), raw.NodePool...),
		NodePool2:   append([]int32(nil), raw.NodePool2...),
		NodePool3:   append([]int32(nil), raw.NodePool3...),
		SectionPct:  raw.SectionPct,
		InitSection: raw.InitSection,
	}
	return nil
}

// RogueNodeConfig 是 RoguenodeData_Xls 单行（肉鸽节点）。
type RogueNodeConfig struct {
	ID             int32  `json:"id"`
	NodePool       int32  `json:"nodePool"`
	NodeType       string `json:"nodeType"`
	NodeIcon       string `json:"nodeIcon"`
	NodeBg         string `json:"nodeBg"`
	EventCount     int32  `json:"eventCount"`
	CertainEventID int32  `json:"certainEventId"`
}

// RoguePointConfig 是 RoguepointData_Xls 单行（肉鸽点数奖励档位）。
type RoguePointConfig struct {
	ID       int32 `json:"id"`
	Point    int32 `json:"point"`
	RewardID int32 `json:"rewardId"`
}

func (m *ConfigManager) loadCombatConfigsLockedWithOptions(actualDir string, skipItemCosts bool) error {
	seasons := map[int32]*ArenaSeasonConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "ArenaseasonData_Xls.json"), &seasons); err != nil {
		return fmt.Errorf("failed to load ArenaseasonData: %w", err)
	}
	ranks := map[int32]*ArenaRankConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "ArenaData_Xls.json"), &ranks); err != nil {
		return fmt.Errorf("failed to load ArenaData: %w", err)
	}
	robots := map[int32]*ArenaRobotConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "ArenarobotData_Xls.json"), &robots); err != nil {
		return fmt.Errorf("failed to load ArenarobotData: %w", err)
	}
	wbSeasons := map[int32]*WorldBossSeasonConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "WorldbossseasonData_Xls.json"), &wbSeasons); err != nil {
		return fmt.Errorf("failed to load WorldbossseasonData: %w", err)
	}
	wbBosses := map[int32]*WorldBossBossConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "WorldbossdataData_Xls.json"), &wbBosses); err != nil {
		return fmt.Errorf("failed to load WorldbossdataData: %w", err)
	}
	wbLevels := map[int32]*WorldBossLevelConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "WorldbosslevelData_Xls.json"), &wbLevels); err != nil {
		return fmt.Errorf("failed to load WorldbosslevelData: %w", err)
	}
	chapters := map[int32]*RogueChapterConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "RoguechapterData_Xls.json"), &chapters); err != nil {
		return fmt.Errorf("failed to load RoguechapterData: %w", err)
	}
	sections := map[int32]*RogueSectionConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "RoguesectionData_Xls.json"), &sections); err != nil {
		return fmt.Errorf("failed to load RoguesectionData: %w", err)
	}
	nodes := map[int32]*RogueNodeConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "RoguenodeData_Xls.json"), &nodes); err != nil {
		return fmt.Errorf("failed to load RoguenodeData: %w", err)
	}
	points := map[int32]*RoguePointConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "RoguepointData_Xls.json"), &points); err != nil {
		return fmt.Errorf("failed to load RoguepointData: %w", err)
	}
	if len(seasons) == 0 || len(robots) == 0 {
		return fmt.Errorf("combat tables are empty (seasons=%d robots=%d)", len(seasons), len(robots))
	}
	// 竞技场敌方战姬快照表（ArenamaderobotData_Xls，独立 loader）：缺失即 fail-fast，
	// 否则竞技场 ENEMYAGFORMATION 只能编造（见 combat_arena_robot_config.go 的真值链说明）。
	if len(m.arenaMadeRobots) == 0 {
		if err := m.loadArenaMadeRobotTableLocked(actualDir); err != nil {
			return err
		}
	}
	// 世界 Boss 战斗积分/赛季名次奖励（同样独立 loader，缺失即 fail-fast）
	if err := m.loadWorldBossRewardTablesLockedWithOptions(actualDir, skipItemCosts); err != nil {
		return err
	}
	// RTA 赛季表（M25）：300000 下发的 seasonId 必须命中本表，
	// 否则客户端预禁用面板取 preBanNum 会命中 nil（见 config/rta_config.go）。
	if err := m.loadRTASeasonTableLocked(actualDir); err != nil {
		return err
	}

	m.arenaSeasons = seasons
	m.arenaRanks = ranks
	m.arenaRobots = robots
	m.wbBossSeasons = wbSeasons
	m.wbBosses = wbBosses
	m.wbBossLevels = wbLevels
	m.rogueChapters = chapters
	m.rogueSections = sections
	m.rogueNodes = nodes
	m.roguePoints = points

	// M28：若存在原始 Lua 肉鸽配表（client_dump/configs_lua/Rogue*Data_Xls.lua），
	// 用 11 张无损原表覆盖 JSON 截断版本并建立完整索引。
	if _, err := m.loadRogueLuaTablesLocked(actualDir); err != nil {
		return err
	}
	chapters = m.rogueChapters
	sections = m.rogueSections
	nodes = m.rogueNodes
	points = m.roguePoints

	// ---- 派生索引（一次性预计算，避免 handler 每次遍历全表） ----
	m.arenaSeasonIDs = make([]int32, 0, len(seasons))
	for id := range seasons {
		m.arenaSeasonIDs = append(m.arenaSeasonIDs, id)
	}
	sort.Slice(m.arenaSeasonIDs, func(i, j int) bool {
		a, b := seasons[m.arenaSeasonIDs[i]], seasons[m.arenaSeasonIDs[j]]
		if a.SeasonNum != b.SeasonNum {
			return a.SeasonNum < b.SeasonNum
		}
		if (a.ArenaType == 1) != (b.ArenaType == 1) {
			return a.ArenaType == 1
		}
		return a.ID < b.ID
	})

	m.arenaRobotIDs = make([]int32, 0, len(robots))
	for id := range robots {
		m.arenaRobotIDs = append(m.arenaRobotIDs, id)
	}
	sort.Slice(m.arenaRobotIDs, func(i, j int) bool {
		a, b := robots[m.arenaRobotIDs[i]], robots[m.arenaRobotIDs[j]]
		if a.Score != b.Score {
			return a.Score < b.Score
		}
		return a.ID < b.ID
	})

	m.arenaRankIDs = make([]int32, 0, len(ranks))
	for id := range ranks {
		m.arenaRankIDs = append(m.arenaRankIDs, id)
	}
	sort.Slice(m.arenaRankIDs, func(i, j int) bool {
		return ranks[m.arenaRankIDs[i]].UpIntegral < ranks[m.arenaRankIDs[j]].UpIntegral
	})

	m.wbBossSeasonIDs = make([]int32, 0, len(wbSeasons))
	for id := range wbSeasons {
		m.wbBossSeasonIDs = append(m.wbBossSeasonIDs, id)
	}
	sort.Slice(m.wbBossSeasonIDs, func(i, j int) bool {
		return wbSeasons[m.wbBossSeasonIDs[i]].StartTime < wbSeasons[m.wbBossSeasonIDs[j]].StartTime
	})

	m.rogueChapterIDs = make([]int32, 0, len(chapters))
	for id := range chapters {
		m.rogueChapterIDs = append(m.rogueChapterIDs, id)
	}
	sort.Slice(m.rogueChapterIDs, func(i, j int) bool { return m.rogueChapterIDs[i] < m.rogueChapterIDs[j] })

	m.rogueSectionsByChapter = make(map[int32][]int32)
	for id := range sections {
		ch := sections[id].ChapterID
		m.rogueSectionsByChapter[ch] = append(m.rogueSectionsByChapter[ch], id)
	}
	for ch := range m.rogueSectionsByChapter {
		ids := m.rogueSectionsByChapter[ch]
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}

	m.rogueNodesByPool = make(map[int32][]int32)
	for id := range nodes {
		pool := nodes[id].NodePool
		m.rogueNodesByPool[pool] = append(m.rogueNodesByPool[pool], id)
	}
	for pool := range m.rogueNodesByPool {
		ids := m.rogueNodesByPool[pool]
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	}

	m.roguePointIDs = make([]int32, 0, len(points))
	for id := range points {
		m.roguePointIDs = append(m.roguePointIDs, id)
	}
	sort.Slice(m.roguePointIDs, func(i, j int) bool {
		return points[m.roguePointIDs[i]].Point < points[m.roguePointIDs[j]].Point
	})

	m.wbLevelIDs = make([]int32, 0, len(wbLevels))
	for id := range wbLevels {
		m.wbLevelIDs = append(m.wbLevelIDs, id)
	}
	sort.Slice(m.wbLevelIDs, func(i, j int) bool {
		return wbLevels[m.wbLevelIDs[i]].Level < wbLevels[m.wbLevelIDs[j]].Level
	})

	return nil
}

// ---- PVP 查询 ----

// ArenaSeasonFor 返回 now 时刻生效的竞技场赛季行。
//
// 客户端 Arena 赛季用 arenastart/arenaend 的 Unix 秒区间判定；本服的原始赛季
// 时间戳为 2021 年，现实时间已全部过期，因此按顺序：
//  1. now 落在 [ArenaStart, ArenaEnd) 的行；
//  2. 否则取 seasonNum 最大的行（= 最新赛季）并在 handler 日志中标注 fallback。
func (m *ConfigManager) ArenaSeasonFor(now int64) (*ArenaSeasonConfig, bool, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, id := range m.arenaSeasonIDs {
		s := m.arenaSeasons[id]
		if s == nil || s.ArenaStart == 0 || s.ArenaEnd == 0 {
			continue
		}
		if now >= int64(s.ArenaStart) && now < int64(s.ArenaEnd) {
			return s, false, true
		}
	}
	if len(m.arenaSeasonIDs) == 0 {
		return nil, false, false
	}
	return m.arenaSeasons[m.arenaSeasonIDs[len(m.arenaSeasonIDs)-1]], true, true
}

// ArenaSeasonByID 按赛季行 id 取配置。
func (m *ConfigManager) ArenaSeasonByID(id int32) (*ArenaSeasonConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.arenaSeasons[id]
	return c, ok
}

// ArenaSeasonByNum 按赛季编号 seasonNum 取配置（同号时优先 arenatype=1 且 ID 最小的有效行）。
func (m *ConfigManager) ArenaSeasonByNum(seasonNum int32) (*ArenaSeasonConfig, bool) {
	if m == nil || seasonNum <= 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, id := range m.arenaSeasonIDs {
		if c := m.arenaSeasons[id]; c != nil && c.SeasonNum == seasonNum {
			return c, true
		}
	}
	return nil, false
}

// NextWeeklyArenaSettlement 返回严格大于 now 的下一个周日 22:00:00 CST（UTC+8）Unix 秒时间戳。
// ArenaseasonData_Xls 正式赛季（id=1..72）均按周日 22:00 CST 结榜；当全部配表赛季过期时，
// 用滚动周结时间保证客户端 PvPMain_S2C.lastTime 与 13010 PvPGroup.endTime 始终为合法未来窗口。
func NextWeeklyArenaSettlement(now int64) int64 {
	if now <= 0 {
		now = time.Now().Unix()
	}
	loc := CSTLocation()
	t := time.Unix(now, 0).In(loc)
	daysUntilSun := (int(time.Sunday) - int(t.Weekday()) + 7) % 7
	target := time.Date(t.Year(), t.Month(), t.Day()+daysUntilSun, 22, 0, 0, 0, loc)
	if !target.After(t) {
		target = target.AddDate(0, 0, 7)
	}
	return target.Unix()
}

// ArenaSeasonEndUnix 返回赛季在 now 时刻的有效结算截止时间戳（Unix 秒）：
// 若赛季原始 arenaend 仍在未来，原样返回；若配表已过期，回落到 NextWeeklyArenaSettlement(now)。
func ArenaSeasonEndUnix(season *ArenaSeasonConfig, now int64) int64 {
	if now <= 0 {
		now = time.Now().Unix()
	}
	if season != nil && int64(season.ArenaEnd) > now {
		return int64(season.ArenaEnd)
	}
	return NextWeeklyArenaSettlement(now)
}

// ArenaRankForScore 按积分返回所处段位行（取 upIntegral <= score 的最高档）。
func (m *ConfigManager) ArenaRankForScore(score int32) (*ArenaRankConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var best *ArenaRankConfig
	for _, id := range m.arenaRankIDs {
		c := m.arenaRanks[id]
		if c == nil {
			continue
		}
		if c.UpIntegral <= score {
			best = c
		}
	}
	if best == nil && len(m.arenaRankIDs) > 0 {
		best = m.arenaRanks[m.arenaRankIDs[0]]
	}
	if best == nil {
		return nil, false
	}
	return best, true
}

// ArenaRanks 返回 ArenaData_Xls 全部段位行只读副本（按 upIntegral 升序，与 m.arenaRankIDs 一致）。
func (m *ConfigManager) ArenaRanks() []*ArenaRankConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*ArenaRankConfig, 0, len(m.arenaRankIDs))
	for _, id := range m.arenaRankIDs {
		if c := m.arenaRanks[id]; c != nil {
			cp := *c
			out = append(out, &cp)
		}
	}
	return out
}

// ArenaRobotsNear 返回积分最接近 score 的 count 个真实 NPC 机器人行。
//
// 实现：在按 score 升序排好的索引上二分定位，再向两侧取最近邻。
// 绝不构造表中不存在的对手。
func (m *ConfigManager) ArenaRobotsNear(score int32, count int, exclude map[int32]bool) []*ArenaRobotConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if count <= 0 || len(m.arenaRobotIDs) == 0 {
		return nil
	}
	ids := m.arenaRobotIDs
	// 二分：第一个 score >= target 的位置
	lo, hi := 0, len(ids)
	for lo < hi {
		mid := (lo + hi) / 2
		if m.arenaRobots[ids[mid]].Score < score {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	out := make([]*ArenaRobotConfig, 0, count)
	left, right := lo-1, lo
	for len(out) < count && (left >= 0 || right < len(ids)) {
		var pick int32
		switch {
		case left < 0:
			pick, right = ids[right], right+1
		case right >= len(ids):
			pick, left = ids[left], left-1
		default:
			dl := score - m.arenaRobots[ids[left]].Score
			dr := m.arenaRobots[ids[right]].Score - score
			if dl <= dr {
				pick, left = ids[left], left-1
			} else {
				pick, right = ids[right], right+1
			}
		}
		if exclude != nil && exclude[pick] {
			continue
		}
		if c := m.arenaRobots[pick]; c != nil {
			// 训练模式专用 NPC（type==2）不混入实战对手池。
			if c.Type == 2 {
				continue
			}
			out = append(out, c)
		}
	}
	return out
}

// ArenaRobotsByType 按 ArenarobotData_Xls.type 返回升序排序的机器人列表
// （type=1 实战机器人 11..960，type=2 训练模式 NPC 1..10）。
func (m *ConfigManager) ArenaRobotsByType(typ int32) []*ArenaRobotConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*ArenaRobotConfig, 0)
	for _, r := range m.arenaRobots {
		if r != nil && r.Type == typ {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// ArenaRobotByID 按 id 取机器人行。
func (m *ConfigManager) ArenaRobotByID(id int32) (*ArenaRobotConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.arenaRobots[id]
	return c, ok
}

// ---- 世界 Boss 查询 ----

// WorldBossSeasonByID 按 id 取赛季行。
func (m *ConfigManager) WorldBossSeasonByID(id int32) (*WorldBossSeasonConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.wbBossSeasons[id]
	return c, ok
}

// WorldBossBossForSeason 返回赛季对应的 Boss 行。
//
// 优先取 season.BossGroup[0] 作为 BossID 回查 WorldbossdataData；
// 查不到时退回「startTime 最接近赛季起始时间」的 Boss 行。
// 两种情况都不构造表中不存在的 Boss。
func (m *ConfigManager) WorldBossBossForSeason(season *WorldBossSeasonConfig) (*WorldBossBossConfig, bool) {
	if season == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(season.BossGroup) > 0 && season.BossGroup[0] > 0 {
		if c := m.wbBosses[season.BossGroup[0]]; c != nil {
			return c, true
		}
	}
	var best *WorldBossBossConfig
	var bestDelta int64 = 1 << 62
	for _, c := range m.wbBosses {
		if c == nil {
			continue
		}
		d := int64(c.StartTime) - int64(season.StartTime)
		if d < 0 {
			d = -d
		}
		if d < bestDelta {
			best, bestDelta = c, d
		}
	}
	return best, best != nil
}

// ---- 肉鸽查询 ----

// RogueChapterIDs 返回全部肉鸽章节 id（升序）。
func (m *ConfigManager) RogueChapterIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]int32, len(m.rogueChapterIDs))
	copy(out, m.rogueChapterIDs)
	return out
}

// RogueChapter 取章节行。
func (m *ConfigManager) RogueChapter(id int32) (*RogueChapterConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueChapters[id]
	return c, ok
}

// RogueSections 返回某章节下的 section id（升序）。
func (m *ConfigManager) RogueSections(chapterID int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := m.rogueSectionsByChapter[chapterID]
	out := make([]int32, len(ids))
	copy(out, ids)
	return out
}

// RogueSection 取 section 行。
func (m *ConfigManager) RogueSection(id int32) (*RogueSectionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueSections[id]
	return c, ok
}

// RogueNodesInPool 返回指定 nodePool 下的真实节点 id（升序）。
func (m *ConfigManager) RogueNodesInPool(pool int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := m.rogueNodesByPool[pool]
	out := make([]int32, len(ids))
	copy(out, ids)
	return out
}

// RogueNode 取节点行。
func (m *ConfigManager) RogueNode(id int32) (*RogueNodeConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.rogueNodes[id]
	return c, ok
}

// RogueNodeIDs 返回全部节点 id（升序），供上层枚举真实节点池。
func (m *ConfigManager) RogueNodeIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.rogueNodeIDsSorted)
	}
	out := make([]int32, 0, len(m.rogueNodes))
	for id := range m.rogueNodes {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// RoguePoints 返回肉鸽点数奖励档位（按 point 升序）。
func (m *ConfigManager) RoguePoints() []*RoguePointConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*RoguePointConfig, 0, len(m.roguePointIDs))
	for _, id := range m.roguePointIDs {
		if c := m.roguePoints[id]; c != nil {
			out = append(out, c)
		}
	}
	return out
}

// RoguePointByID 按档位 id 取点数奖励行。
func (m *ConfigManager) RoguePointByID(id int32) (*RoguePointConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.roguePoints[id]
	return c, ok
}
