package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

const (
	// WorldBoss SystemconfigData_Xls IDs（见 client_dump/lua/Game/Excel/SystemconfigData_Xls.lua）
	SysCfgWorldBossDailyCount  int32 = 99900191 // 每日挑战次数上限（5）
	SysCfgWorldBossReportWeeks int32 = 99900192 // 战报展示周数（3）
	SysCfgWorldBossMaxTeams    int32 = 99900193 // 最大编队数（3）
	SysCfgWorldBossTeamSize    int32 = 99900194 // 单队最大战姬数（4）
	SysCfgWorldBossSweepCostID int32 = 99900229 // 扫荡消耗 ItemcostData ID（69000002）

	// FunctionopenData_Xls[39] 总力挑战开放等级（45 级）
	WorldBossFunctionOpenID int32 = 39
	defaultWorldBossLevel   int32 = 45

	wbWeekSeconds    int64 = 7 * 86400
	wbWeekAnchorUnix int64 = 334800 // 1970-01-05 05:00:00 UTC+8（北京时间周一 05:00）
)

type wbFunctionOpenRow struct {
	ID             int32 `json:"id"`
	ConditionType  int32 `json:"conditionType"`
	ConditionParam int32 `json:"conditionParam"`
}

type wbExtraTables struct {
	itemCosts map[int32]*ItemCostConfig
	openLevel int32
}

// ============================================================================
// t6 世界 Boss（M21）奖励与队伍上限配表
//
// 【为什么单独成文件并从 Lua 原表重转】
// client_dump/configs 里原有的 JSON 转换把 Lua 数组列（battlePoint={0,1000}、
// actualRewardId={450000}）截断成了 "{0" 这样的单值串，无法还原分段区间与
// 奖励 id。因此本文件读取的 WorldbossrankrewardData_Xls.json /
// WorldbossseasonrewardData_Xls.json 是从 client_dump/lua/Game/Excel/*.lua
// 原表重新转换出来的（保留 battlePointStart/battlePointEnd/actualRewardId/
// actualRewardNum），数值与客户端 GetPtRewardByPt / GetSeasonRewardList 同源。
//
// 客户端消费点：
//   - WorldBossDataManager.GetBattleRewardList()（Data/WorldBossDataManager.lua:308）
//     按 seasonId 过滤 WorldbossrankrewardData_Xls，按 battlePoint[1] 降序；
//   - GetPtRewardByPt(pt)（:336）用 battlePoint[1] <= pt <= battlePoint[2] 定位奖励档；
//   - GetSeasonRewardList()（:320）按 seasonId 过滤 WorldbossseasonrewardData_Xls，
//     用 seasonRank[1..2] 定位名次区间。
// ============================================================================

// WorldBossRankRewardConfig 是 WorldbossrankrewardData_Xls 单行（战斗积分分段奖励）。
type WorldBossRankRewardConfig struct {
	ID               int32   `json:"id"`
	SeasonID         int32   `json:"seasonId"`
	BattlePointStart int32   `json:"battlePointStart"`
	BattlePointEnd   int32   `json:"battlePointEnd"`
	ActualRewardID   []int32 `json:"actualRewardId"`
	ActualRewardNum  []int32 `json:"actualRewardNum"`
}

// WorldBossTeamOpenConfig 是 WorldbossteamopenData_Xls 单行（世界 Boss 出战队伍上限）。
type WorldBossTeamOpenConfig struct {
	ID          int32 `json:"id"`
	ConditionID int32 `json:"conditionId"`
	TeamCount   int32 `json:"teamCount"`
}

// WorldBossSeasonRewardConfig 是 WorldbossseasonrewardData_Xls 单行（赛季名次奖励）。
type WorldBossSeasonRewardConfig struct {
	ID              int32 `json:"id"`
	SeasonID        int32 `json:"seasonId"`
	SeasonRankStart int32 `json:"seasonRankStart"`
	SeasonRankEnd   int32 `json:"seasonRankEnd"`
	SeasonReward    int32 `json:"seasonReward"`
	EndingWord      int32 `json:"endingWord"`
}

func (m *ConfigManager) loadWorldBossRewardTablesLockedWithOptions(actualDir string, skipItemCosts bool) error {
	rankRewards := map[int32]*WorldBossRankRewardConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "WorldbossrankrewardData_Xls.json"), &rankRewards); err != nil {
		return fmt.Errorf("failed to load WorldbossrankrewardData: %w", err)
	}
	seasonRewards := map[int32]*WorldBossSeasonRewardConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "WorldbossseasonrewardData_Xls.json"), &seasonRewards); err != nil {
		return fmt.Errorf("failed to load WorldbossseasonrewardData: %w", err)
	}
	teamOpen := map[int32]*WorldBossTeamOpenConfig{}
	if err := loadJSONMap(filepath.Join(actualDir, "WorldbossteamopenData_Xls.json"), &teamOpen); err != nil {
		return fmt.Errorf("failed to load WorldbossteamopenData: %w", err)
	}
	if len(rankRewards) == 0 || len(seasonRewards) == 0 {
		return fmt.Errorf("world boss reward tables are empty (rank=%d season=%d)", len(rankRewards), len(seasonRewards))
	}

	// 派生索引：seasonId -> 行 id 列表（战斗积分档按起始分升序，赛季档按起始名次升序）
	rankBySeason := make(map[int32][]int32, 16)
	for id, r := range rankRewards {
		rankBySeason[r.SeasonID] = append(rankBySeason[r.SeasonID], id)
	}
	for _, ids := range rankBySeason {
		sort.Slice(ids, func(i, j int) bool {
			a, b := rankRewards[ids[i]], rankRewards[ids[j]]
			if a.BattlePointStart != b.BattlePointStart {
				return a.BattlePointStart < b.BattlePointStart
			}
			return a.ID < b.ID
		})
	}
	seasonBySeason := make(map[int32][]int32, 16)
	for id, r := range seasonRewards {
		seasonBySeason[r.SeasonID] = append(seasonBySeason[r.SeasonID], id)
	}
	for _, ids := range seasonBySeason {
		sort.Slice(ids, func(i, j int) bool {
			a, b := seasonRewards[ids[i]], seasonRewards[ids[j]]
			if a.SeasonRankStart != b.SeasonRankStart {
				return a.SeasonRankStart < b.SeasonRankStart
			}
			return a.ID < b.ID
		})
	}

	// 调用约定：本函数只由 LoadCombatConfigs 调用，而后者在 LoadAllConfigs 里已经持有
	// m.mu 写锁（config.go:809 Lock / 810 defer Unlock）。sync.RWMutex 不可重入，这里
	// 再 Lock 会让整个进程在启动时 deadlock（go build 产出的 exe 短启动探针实测：
	// "fatal error: all goroutines are asleep - deadlock!" @ LoadWorldBossRewardTables:103）。
	// 因此这里只写字段，不再重复加锁；如需独立调用请在外层自行加锁。
	m.wbRankRewards = rankRewards
	m.wbSeasonRewards = seasonRewards
	m.wbTeamOpen = teamOpen
	m.wbRankRewardIDsBySeason = rankBySeason
	m.wbSeasonRewardIDsBySeason = seasonBySeason

	itemCosts := m.itemCosts
	if itemCosts == nil && !skipItemCosts {
		loaded := map[int32]*ItemCostConfig{}
		if err := loadShardedJSONMap(actualDir, "ItemcostData", &loaded, true,
			"ItemcostData_Xls", "ItemcostData_Xls_1", "ItemcostData_Xls_2"); err != nil {
			if !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("failed to load WorldBoss ItemcostData: %w", err)
			}
		} else {
			itemCosts = loaded
		}
	}
	openLv := defaultWorldBossLevel
	fnRows := map[int32]*wbFunctionOpenRow{}
	if err := loadJSONMap(filepath.Join(actualDir, "FunctionopenData_Xls.json"), &fnRows); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("failed to load WorldBoss FunctionopenData: %w", err)
		}
	} else if row, ok := fnRows[WorldBossFunctionOpenID]; ok && row != nil && row.ConditionType == 1 && row.ConditionParam > 0 {
		openLv = row.ConditionParam
	}
	m.wbExtra = &wbExtraTables{
		itemCosts: itemCosts,
		openLevel: openLv,
	}
	return nil
}

// WorldBossRankRewardForPoint 按赛季 + 积分定位战斗奖励档（battlePoint 闭区间）。
//
// 优先取第一个 start <= pt <= end 的档；若积分超出该赛季最高档的 battlePointEnd，
// 封顶命中最高档（避免超高分溢出丢失全部 Type=0 积分档宝箱）；低于最低档或该赛季无档位返回 false。
func (m *ConfigManager) WorldBossRankRewardForPoint(seasonID, point int32) (*WorldBossRankRewardConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var top *WorldBossRankRewardConfig
	for _, id := range m.wbRankRewardIDsBySeason[seasonID] {
		c := m.wbRankRewards[id]
		if c == nil {
			continue
		}
		if c.BattlePointStart <= point && point <= c.BattlePointEnd {
			return c, true
		}
		if top == nil || c.BattlePointEnd > top.BattlePointEnd {
			top = c
		}
	}
	if top != nil && point > top.BattlePointEnd {
		return top, true
	}
	return nil, false
}

// WorldBossSeasonRewardForRank 按赛季 + 名次返回赛季名次奖励档。
func (m *ConfigManager) WorldBossSeasonRewardForRank(seasonID, rank int32) (*WorldBossSeasonRewardConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, id := range m.wbSeasonRewardIDsBySeason[seasonID] {
		c := m.wbSeasonRewards[id]
		if c == nil {
			continue
		}
		if c.SeasonRankStart <= rank && rank <= c.SeasonRankEnd {
			return c, true
		}
	}
	return nil, false
}

// WorldBossRewardPairs 把一档战斗积分奖励展开成 (道具 id, 数量) 对。
//
// 两列长度不一致时按较短的截断（配表里 actualRewardId/actualRewardNum 同长，
// 截断只为防御手改表导致的越界），不确定的一律不发，绝不猜数量。
func (c *WorldBossRankRewardConfig) RewardPairs() [][2]int32 {
	if c == nil {
		return nil
	}
	n := len(c.ActualRewardID)
	if len(c.ActualRewardNum) < n {
		n = len(c.ActualRewardNum)
	}
	out := make([][2]int32, 0, n)
	for i := 0; i < n; i++ {
		if c.ActualRewardID[i] <= 0 || c.ActualRewardNum[i] <= 0 {
			continue
		}
		out = append(out, [2]int32{c.ActualRewardID[i], c.ActualRewardNum[i]})
	}
	return out
}

// WorldBossDailyBattleCount 返回每日总力挑战次数上限（Systemconfig 99900191.data1，默认 5）。
func (m *ConfigManager) WorldBossDailyBattleCount() int32 {
	if v := m.sysConfigInt(SysCfgWorldBossDailyCount); v > 0 {
		return v
	}
	return 5
}

// WorldBossMaxTeams 返回最大编队数量（Systemconfig 99900193.data1，默认 3）。
func (m *ConfigManager) WorldBossMaxTeams() int32 {
	if v := m.sysConfigInt(SysCfgWorldBossMaxTeams); v > 0 {
		return v
	}
	if m != nil {
		m.mu.RLock()
		var best int32
		for _, row := range m.wbTeamOpen {
			if row != nil && row.TeamCount > best {
				best = row.TeamCount
			}
		}
		m.mu.RUnlock()
		if best > 0 {
			return best
		}
	}
	return 3
}

// WorldBossTeamSize 返回每队最多上阵战姬数（Systemconfig 99900194.data1，默认 4）。
func (m *ConfigManager) WorldBossTeamSize() int32 {
	if v := m.sysConfigInt(SysCfgWorldBossTeamSize); v > 0 {
		return v
	}
	return 4
}

// WorldBossSweepItemCostID 返回扫荡消耗 ItemcostData 主键 ID（Systemconfig 99900229.data1，默认 69000002）。
func (m *ConfigManager) WorldBossSweepItemCostID() int32 {
	if v := m.sysConfigInt(SysCfgWorldBossSweepCostID); v > 0 {
		return v
	}
	return 69000002
}

func (m *ConfigManager) lookupWBExtra() *wbExtraTables {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	extra := m.wbExtra
	m.mu.RUnlock()
	return extra
}

// WorldBossOpenLevel 返回总力挑战开放等级（FunctionopenData[39].conditionParam，默认 45）。
func (m *ConfigManager) WorldBossOpenLevel() int32 {
	if extra := m.lookupWBExtra(); extra != nil && extra.openLevel > 0 {
		return extra.openLevel
	}
	return defaultWorldBossLevel
}

// attachSharedItemCosts wires the Wave-A ItemcostData cache into wbExtraTables without re-reading disk.
func (m *ConfigManager) attachSharedItemCosts() {
	if m == nil || m.itemCosts == nil || m.wbExtra == nil {
		return
	}
	m.wbExtra.itemCosts = m.itemCosts
}

// GetItemCostByID 只读查询 ItemcostData_Xls（供总力扫荡等读取 itemCost/moneyCost）。
func (m *ConfigManager) GetItemCostByID(id int32) (*ItemCostConfig, bool) {
	if m == nil || id <= 0 {
		return nil, false
	}
	m.mu.RLock()
	ic := m.itemCosts
	m.mu.RUnlock()
	if ic != nil {
		c, ok := ic[id]
		return c, ok && c != nil
	}
	extra := m.lookupWBExtra()
	if extra == nil || extra.itemCosts == nil {
		return nil, false
	}
	c, ok := extra.itemCosts[id]
	return c, ok && c != nil
}

// WorldBossSweepCostEntries 返回单次总力扫荡的道具/体力消耗列表（源自 Systemconfig 99900229 -> ItemcostData[69000002]）。
func (m *ConfigManager) WorldBossSweepCostEntries() ([]ItemCostEntry, bool) {
	costID := m.WorldBossSweepItemCostID()
	row, ok := m.GetItemCostByID(costID)
	if !ok || row == nil {
		return nil, false
	}
	out := make([]ItemCostEntry, 0, len(row.ItemCost)+len(row.MoneyCost))
	for _, e := range row.ItemCost {
		if e.ItemID > 0 && e.CostNum > 0 {
			out = append(out, e)
		}
	}
	for _, e := range row.MoneyCost {
		if e.ItemID > 0 && e.CostNum > 0 {
			out = append(out, e)
		}
	}
	return out, len(out) > 0
}

func (m *ConfigManager) sysConfigInt(id int32) int32 {
	if m == nil {
		return 0
	}
	sc, ok := m.GetSystemConfig(id)
	if !ok || sc == nil {
		return 0
	}
	return sc.Data1Int()
}

// WorldBossSeasonIDs 返回全部世界 Boss 赛季 ID（升序）。
func (m *ConfigManager) WorldBossSeasonIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]int32, len(m.wbBossSeasonIDs))
	copy(out, m.wbBossSeasonIDs)
	return out
}

// WorldBossSeasons 返回全部世界 Boss 赛季行（按 ID 升序）。
func (m *ConfigManager) WorldBossSeasons() []*WorldBossSeasonConfig {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*WorldBossSeasonConfig, 0, len(m.wbBossSeasonIDs))
	for _, id := range m.wbBossSeasonIDs {
		if s := m.wbBossSeasons[id]; s != nil {
			out = append(out, s)
		}
	}
	return out
}

// WorldBossBossByID 按 ID 返回世界 Boss 配置行。
func (m *ConfigManager) WorldBossBossByID(bossID int32) (*WorldBossBossConfig, bool) {
	if m == nil || bossID <= 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	b, ok := m.wbBosses[bossID]
	return b, ok && b != nil
}

// WorldBossWeekWindow 返回 now 所处的世界 Boss 自然周窗口（周一 05:00 CST 起，长度 7 天）。
func WorldBossWeekWindow(now int64) (weekIndex, weekStart, weekEnd int64) {
	delta := now - wbWeekAnchorUnix
	weekIndex = delta / wbWeekSeconds
	if delta < 0 && delta%wbWeekSeconds != 0 {
		weekIndex--
	}
	weekStart = wbWeekAnchorUnix + weekIndex*wbWeekSeconds
	weekEnd = weekStart + wbWeekSeconds
	return weekIndex, weekStart, weekEnd
}

// WorldBossResolution 描述当前时刻世界 Boss 的最终权威开放裁决。
type WorldBossResolution struct {
	Open           bool
	Source         string // "gm" / "auto" / "closed"
	Season         *WorldBossSeasonConfig
	Boss           *WorldBossBossConfig
	BossIdx        int32
	EffectiveStart int64
	EffectiveEnd   int64
}

// ResolveWorldBossAt 裁决 now 时刻生效的世界 Boss 赛季、Boss 与状态来源。
//
// 优先级：
//  1. GM 启用/排期覆写命中当前时刻 -> Source="gm", Open=true；
//  2. GM 显式关闭或存在非自动控制排期 -> Source="closed", Open=false；
//  3. 默认方案 A：按自然周在 officialSeasonMark==1 的正式赛季与 BossGroup 间确定性轮换。
func (m *ConfigManager) ResolveWorldBossAt(now int64) WorldBossResolution {
	if m == nil {
		return WorldBossResolution{Source: "closed"}
	}
	seasons := m.WorldBossSeasons()
	if len(seasons) == 0 {
		return WorldBossResolution{Source: "closed"}
	}

	weekIdx, weekStart, weekEnd := WorldBossWeekWindow(now)

	// 1. 检查 GM 运营覆写
	m.operationMu.RLock()
	opLoaded := m.operationLoaded
	var gmWinner *WorldBossSeasonConfig
	var gmSched OperationSchedule
	var gmHasBounds bool
	anyClosed := false
	anyScheduled := false
	var lastControlled *WorldBossSeasonConfig
	if opLoaded {
		for _, s := range seasons {
			if s == nil {
				continue
			}
			key := operationOverrideKey{kind: operationKindWorldBoss, id: s.ID}
			sched := m.operationSchedules[key]
			mode := m.operationModes[key]
			if mode == operationModeClosed {
				anyClosed = true
				lastControlled = s
			}
			if sched.Enabled {
				anyScheduled = true
				lastControlled = s
			}
			if operationScheduleOpenAt(operationKindWorldBoss, sched, now) {
				hasBounds := sched.StartTime > 0 || sched.EndTime > 0
				replace := gmWinner == nil
				if !replace {
					if hasBounds != gmHasBounds {
						replace = hasBounds
					} else if sched.StartTime != gmSched.StartTime {
						replace = sched.StartTime > gmSched.StartTime
					} else {
						replace = s.ID > gmWinner.ID
					}
				}
				if replace {
					gmWinner = s
					gmSched = sched
					gmHasBounds = hasBounds
				}
			}
		}
	}
	m.operationMu.RUnlock()

	if gmWinner != nil {
		effStart := weekStart
		if gmSched.StartTime > 0 {
			effStart = gmSched.StartTime
		}
		effEnd := weekEnd
		if gmSched.EndTime > 0 {
			effEnd = gmSched.EndTime
		} else if effEnd <= effStart {
			effEnd = effStart + wbWeekSeconds
		}
		bossIdx := int32(0)
		var boss *WorldBossBossConfig
		if gmSched.BossID > 0 {
			for idx, bid := range gmWinner.BossGroup {
				if bid == gmSched.BossID {
					bossIdx = int32(idx)
					break
				}
			}
			if b, ok := m.WorldBossBossByID(gmSched.BossID); ok {
				boss = b
			}
		}
		if boss == nil && len(gmWinner.BossGroup) > 0 {
			elapsedWeeks := int64(0)
			if now > effStart {
				elapsedWeeks = (now - effStart) / wbWeekSeconds
			}
			bossIdx = int32(elapsedWeeks % int64(len(gmWinner.BossGroup)))
			if b, ok := m.WorldBossBossByID(gmWinner.BossGroup[bossIdx]); ok {
				boss = b
			}
		}
		if boss == nil {
			boss, _ = m.WorldBossBossForSeason(gmWinner)
		}
		return WorldBossResolution{
			Open:           true,
			Source:         "gm",
			Season:         gmWinner,
			Boss:           boss,
			BossIdx:        bossIdx,
			EffectiveStart: effStart,
			EffectiveEnd:   effEnd,
		}
	}

	if opLoaded && (anyClosed || anyScheduled) {
		var boss *WorldBossBossConfig
		if lastControlled != nil {
			boss, _ = m.WorldBossBossForSeason(lastControlled)
		}
		return WorldBossResolution{
			Open:   false,
			Source: "closed",
			Season: lastControlled,
			Boss:   boss,
		}
	}

	// 2. 方案 A：在 officialSeasonMark == 1 的正式赛季与 BossGroup 间确定性轮换
	official := make([]*WorldBossSeasonConfig, 0, len(seasons))
	for _, s := range seasons {
		if s != nil && s.OfficialSeasonMark == 1 && len(s.BossGroup) > 0 {
			official = append(official, s)
		}
	}
	if len(official) == 0 {
		for _, s := range seasons {
			if s != nil && len(s.BossGroup) > 0 {
				official = append(official, s)
			}
		}
	}
	if len(official) == 0 {
		fallback := seasons[len(seasons)-1]
		boss, _ := m.WorldBossBossForSeason(fallback)
		return WorldBossResolution{
			Open:           boss != nil,
			Source:         "auto",
			Season:         fallback,
			Boss:           boss,
			EffectiveStart: weekStart,
			EffectiveEnd:   weekEnd,
		}
	}

	var totalSlots int64
	for _, s := range official {
		totalSlots += int64(len(s.BossGroup))
	}
	slot := ((weekIdx % totalSlots) + totalSlots) % totalSlots
	var pickedSeason *WorldBossSeasonConfig
	var bossIdx int32
	for _, s := range official {
		n := int64(len(s.BossGroup))
		if slot < n {
			pickedSeason = s
			bossIdx = int32(slot)
			break
		}
		slot -= n
	}
	if pickedSeason == nil {
		pickedSeason = official[0]
		bossIdx = 0
	}
	effStart := weekStart - int64(bossIdx)*wbWeekSeconds
	effEnd := effStart + int64(len(pickedSeason.BossGroup))*wbWeekSeconds
	var boss *WorldBossBossConfig
	if int(bossIdx) < len(pickedSeason.BossGroup) {
		boss, _ = m.WorldBossBossByID(pickedSeason.BossGroup[bossIdx])
	}
	if boss == nil {
		boss, _ = m.WorldBossBossForSeason(pickedSeason)
	}
	return WorldBossResolution{
		Open:           boss != nil,
		Source:         "auto",
		Season:         pickedSeason,
		Boss:           boss,
		BossIdx:        bossIdx,
		EffectiveStart: effStart,
		EffectiveEnd:   effEnd,
	}
}

// WorldBossSeasonOpenAt 返回某赛季在 now 时刻是否处于开放状态（供 GM 目录/开关状态展示）。
func (m *ConfigManager) WorldBossSeasonOpenAt(seasonID int32, now int64) bool {
	res := m.ResolveWorldBossAt(now)
	return res.Open && res.Season != nil && res.Season.ID == seasonID
}
