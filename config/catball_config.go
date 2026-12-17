package config

// ============================================================================
// t5 日常作战：猫球难题 —— Catball 两表
//
// 真源纪律：server/data/config/{CatballproblemData,CatballproblemgroupData}_Xls.json
// 由 tools/lua_excel_to_json.py 从 client_dump/lua/Game/Excel/*.lua **按 Lua 重建**。
//
// 表形态与客户端消费点：
//
//  1. CatballproblemgroupData_Xls（1 行，id=1）—— 猫球难题玩法组。
//     - isopen=1 是该玩法总开关；leves=[1,2,3] 是三关序列。
//     - defaultCount=1 / limitBuy=1 是每日免费次数与可购买次数；
//       challengeNum 已用次数由服务端存档累加，客户端
//       UICatBallProblemCtrl.lua:240-305 ShowFightPanel 用
//       free+buy>used 判定还能否直接开打。
//     - itemCostId[0]={1002,50} 是购买一次挑战的钻石消耗。
//     - skipItmeId=1612 是扫荡券道具 id（UICatBallProblemCtrl.lua:535-565
//       OnSaodangClick 要求该道具数量 > 0 才发 320007）。
//     - winSessionDemand=15 / winSessionMax=30 是胜场奖励门槛与胜场上限；
//       winSessionReward[0]={60000711,1} 是达标奖励（320006 真源）。
//     - partakeLimit1/2/3=6/3/3 是编队上阵人数上限（UICatBallProblem_FormationCtrl
//       .lua:53-102 按关卡序号取）。
//
//  2. CatballproblemData_Xls（3 行，id=1/2/3）—— 三关的战斗与奖励真源。
//     - scene=8001 / battleId=23999996 是客户端进图真源（三关共用）。
//     - nextLevel 是下一关 id；**第 3 关为 -1 表示链尾**（客户端
//       UICatBallProblemCtrl 以此判定全部通关）。
//     - eventQuestCost[0]={1009,20/30/40} 是每关体力消耗。
//     - winReward / failReward 是胜负奖励（1607 猫球币 20/25/30 与 10/15/20）。
//     - reward1..4 是四档评价奖励（按 levelAgIdInfoList[i].state 1..4 发放）。
//     - strength=1/2/3 是该关的难度序号。
//
// 键名注意：本族所有奖励子结构的键是**全小写 itemid/costnum**，
// 与 SpireData 的 itemId/num（驼峰 + 字符串 id）不同，不能共用结构体。
// ============================================================================

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
)

// CatballItemCost 是 Catball 系奖励/消耗子结构（键名 itemid/costnum）。
type CatballItemCost struct {
	ItemID int32 `json:"itemid"`
	Count  int32 `json:"costnum"`
}

// CatballProblemConfig 对应 CatballproblemData_Xls 的一行（猫球难题的一关）。
type CatballProblemConfig struct {
	ID    int32 `json:"id"`
	Group int32 `json:"group"`
	// RecommendStrength 是推荐战力（展示用）。
	RecommendStrength int32 `json:"recommendstrength"`
	// EventQuestCost 是进关体力消耗（1009 体力）。
	EventQuestCost []CatballItemCost `json:"eventQuestCost"`
	// WinReward / FailReward 是胜负奖励。
	WinReward  []CatballItemCost `json:"winReward"`
	FailReward []CatballItemCost `json:"failReward"`
	// Reward1..4 是四档评价奖励（按 levelAgIdInfoList[i].state 1..4）。
	Reward1 []CatballItemCost `json:"reward1"`
	Reward2 []CatballItemCost `json:"reward2"`
	Reward3 []CatballItemCost `json:"reward3"`
	Reward4 []CatballItemCost `json:"reward4"`
	// Scene / BattleID 是客户端进图真源（不走 MapData_Xls）。
	Scene    int32 `json:"scene"`
	BattleID int32 `json:"battleId"`
	// NextLevel 是下一关 id；**-1 表示链尾（全部通关）**。
	NextLevel int32 `json:"nextLevel"`
	// Strength 是该关难度序号（1..3）。
	Strength int32 `json:"strength"`
	// 以下为客户端展示资源名。
	TitleImage  string `json:"titleImage"`
	CellIcon    string `json:"cellIcon"`
	LevelTitle1 string `json:"levelTitle1"`
	LevelDesc1  string `json:"levelDesc1"`
}

// CatballGroupConfig 对应 CatballproblemgroupData_Xls 的一行（猫球难题玩法组）。
type CatballGroupConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// IsOpen 是该玩法总开关（1=开放）。
	IsOpen int32 `json:"isopen"`
	// InstanceVersion 是实例版本号。
	InstanceVersion int32 `json:"instanceVersion"`
	// LockStartTime / LockEndTime 是实例版本锁定区间（小时）。
	LockStartTime int32 `json:"lockStartTime"`
	LockEndTime   int32 `json:"lockEndTime"`
	// DefaultCount 是每日免费挑战次数；LimitBuy 是每日可购买次数。
	DefaultCount int32 `json:"defaultCount"`
	LimitBuy     int32 `json:"limitBuy"`
	// ItemCostID 是购买一次挑战的消耗（1002 钻石）。
	ItemCostID []CatballItemCost `json:"itemCostId"`
	// Leves 是三关 id 序列（顺序即关卡序）。
	Leves LooseIntList `json:"leves"`
	// Start 是首关 id。
	Start int32 `json:"start"`
	// Title 是玩法标题本地化 key。
	Title string `json:"title"`
	// JumpUI / JumpParam 是体力不足时的跳转目标（展示用）。
	JumpUI    LooseIntList `json:"jumpUI"`
	JumpParam LooseIntList `json:"jumpParam"`
	// PartakeLimit1/2/3 是各关编队上阵人数上限（按关卡序号取）。
	PartakeLimit1 int32 `json:"partakeLimit1"`
	PartakeLimit2 int32 `json:"partakeLimit2"`
	PartakeLimit3 int32 `json:"partakeLimit3"`
	// WinSessionDemand / WinSessionMax 是胜场奖励门槛与胜场上限。
	WinSessionDemand int32 `json:"winSessionDemand"`
	WinSessionMax    int32 `json:"winSessionMax"`
	// WinSessionReward 是胜场达标奖励（320006 发奖真源）。
	WinSessionReward []CatballItemCost `json:"winSessionReward"`
	// CompensateMail 是补偿邮件 id（展示用）。
	CompensateMail int32 `json:"compensateMail"`
	// SkipItmeID 是扫荡券道具 id（1612；注意真源键名拼写为 skipItmeId）。
	SkipItmeID int32 `json:"skipItmeId"`
}

func (m *ConfigManager) loadCatballTablesLocked(dir string) error {
	problems := map[int32]*CatballProblemConfig{}
	if err := loadJSONMap(filepath.Join(dir, "CatballproblemData_Xls.json"), &problems); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("[CONFIG] CatballproblemData_Xls 未找到：跳过猫球难题表（基础 APK 模式）")
			return nil
		}
		return fmt.Errorf("failed to load CatballproblemData: %w", err)
	}
	if len(problems) == 0 {
		return fmt.Errorf("CatballproblemData is empty: 320003/320005 have no ground truth")
	}
	groups := map[int32]*CatballGroupConfig{}
	if err := loadJSONMap(filepath.Join(dir, "CatballproblemgroupData_Xls.json"), &groups); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("[CONFIG] CatballproblemgroupData_Xls 未找到：跳过猫球难题组表（基础 APK 模式）")
			return nil
		}
		return fmt.Errorf("failed to load CatballproblemgroupData: %w", err)
	}
	if len(groups) == 0 {
		return fmt.Errorf("CatballproblemgroupData is empty: 2005 catBallGroup has no ground truth")
	}

	// 按组建关卡索引（保持 leves 的配表顺序）。
	problemsByGroup := make(map[int32][]*CatballProblemConfig)
	for _, g := range groups {
		if g == nil {
			continue
		}
		for _, id := range g.Leves {
			if p, ok := problems[id]; ok && p != nil {
				problemsByGroup[g.ID] = append(problemsByGroup[g.ID], p)
			}
		}
	}
	// 组内若 leves 缺失则回退到按 group 字段收集并升序（保底不空）。
	for gid, list := range problemsByGroup {
		if len(list) > 0 {
			continue
		}
		var fallback []*CatballProblemConfig
		for _, p := range problems {
			if p != nil && p.Group == gid {
				fallback = append(fallback, p)
			}
		}
		sort.Slice(fallback, func(i, j int) bool { return fallback[i].ID < fallback[j].ID })
		problemsByGroup[gid] = fallback
	}

	// 组 id 升序（2005 下发顺序稳定）。
	groupIDs := make([]int32, 0, len(groups))
	for id := range groups {
		groupIDs = append(groupIDs, id)
	}
	sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })

	m.catballProblems = problems
	m.catballGroups = groups
	m.catballProblemsByGroup = problemsByGroup
	m.catballGroupIDs = groupIDs
	return nil
}

// GetCatballProblem 返回猫球难题关卡配表行。
func (m *ConfigManager) GetCatballProblem(id int32) (*CatballProblemConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.catballProblems[id]
	return cfg, ok
}

// GetCatballGroup 返回猫球难题玩法组配表行。
func (m *ConfigManager) GetCatballGroup(id int32) (*CatballGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.catballGroups[id]
	return cfg, ok
}

// CatballProblems 返回某组的三关序列（配表 leves 顺序）。
func (m *ConfigManager) CatballProblems(groupID int32) []*CatballProblemConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	src := m.catballProblemsByGroup[groupID]
	return append([]*CatballProblemConfig(nil), src...)
}

// CatballDefaultGroupID 返回默认（首个）猫球难题玩法组 id；无表返回 0。
func (m *ConfigManager) CatballDefaultGroupID() int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.catballGroupIDs) == 0 {
		return 0
	}
	return m.catballGroupIDs[0]
}

// ============================================================================
// t5 日常作战：猫球难题 —— 猫球 AG 三表（编队与敌方阵容真源）
//
// 真源纪律：server/data/config/{CatballproblemagData,CatballproblemequipData,
// CatballproblemstrengthData}_Xls.json，由 tools/lua_excel_to_json.py 从
// client_dump/lua/Game/Excel/*.lua **按 Lua 重建**。
//
// 客户端消费点（决定服务端 320003 必须给出什么）：
//   - client_dump/lua/UI/Misc/UICatBallProblem_FormationCtrl.lua:53-102 InitData
//     从 PveDataManager.GetCatBallGroup() 取 levelAGBeans（敌方四格）与
//     playerSelectAgBaens（我方已选），两边的元素都是 EquipAGInfo：
//     {equipId, strengthId, agInfo, levelId, ...}。
//   - 同文件 :476-512 BuildData 要求 agInfo ~= nil 且 agInfo.id ~= 0，
//     否则 logError("cat ball problem formation aginf id is 0") 并跳过该格。
//   - 同文件 :942-948 OnRefreshRoleInEnemyTeam 要求 td.equipId ~= 0 才渲染。
// ⇒ 服务端必须按 strength 表把 (AGid, strength, equipPreset/defaultEquip)
//   展开成完整 ArmorGirlInfo + 装备实例，不能用空壳。
//
// 三表关系：
//   CatballproblemstrengthData_Xls（450 行，type 1/2/3 各 150）
//     id -> {type, AGid, strength, agLevel, agStar, equipPreset[], defaultEquip,
//            agAwake, agRank, skillLevel[], exclusive, catBall[], catBallWeight[],
//            catBallLevel}
//     type 同时是 CatballproblemData.strength（关卡难度序号），
//     type=1 战力 999 / type=2 9999 / type=3 99999，觉醒 0/3/6，
//     装备预设 id 前缀 1/2/3（对应 equip 表的同名 id）。
//   CatballproblemequipData_Xls（864 行）id -> {note, propId[], suit[]}：猫球专用装备。
//   CatballproblemagData_Xls（150 行）id -> {note, rare, agId, weight, banAg[]}：
//     可选战姬池（agId 指向 ArmorgirlData_Xls），banAg 是互斥战姬。
//     注意 banAg 空时真源是 {} 空对象，故必须用 LooseIntList。
// ============================================================================

// CatballStrengthConfig 对应 CatballproblemstrengthData_Xls 的一行。
type CatballStrengthConfig struct {
	ID    int32 `json:"id"`
	Type  int32 `json:"type"`
	AGid  int32 `json:"AGid"`
	Level int32 `json:"agLevel"`
	Star  int32 `json:"agStar"`
	// Strength 是该预设的展示战力。
	Strength int32 `json:"strength"`
	// EquipPreset 是这套预设携带的装备 id 列表（指向猫球装备表）。
	EquipPreset LooseIntList `json:"equipPreset"`
	// DefaultEquip 是默认选中装备 id。
	DefaultEquip int32        `json:"defaultEquip"`
	Awake        int32        `json:"agAwake"`
	Rank         int32        `json:"agRank"`
	SkillLevel   LooseIntList `json:"skillLevel"`
	Exclusive    int32        `json:"exclusive"`
	// CatBall / CatBallWeight / CatBallLevel 是猫球本体（-1 表示不带）。
	CatBall       LooseIntList `json:"catBall"`
	CatBallWeight LooseIntList `json:"catBallWeight"`
	CatBallLevel  int32        `json:"catBallLevel"`
}

// CatballEquipConfig 对应 CatballproblemequipData_Xls 的一行（猫球专用装备）。
type CatballEquipConfig struct {
	ID     int32        `json:"id"`
	Note   string       `json:"note"`
	PropID LooseIntList `json:"propId"`
	Suit   LooseIntList `json:"suit"`
}

// CatballAGConfig 对应 CatballproblemagData_Xls 的一行（可选战姬池）。
type CatballAGConfig struct {
	ID     int32  `json:"id"`
	Note   string `json:"note"`
	Rare   int32  `json:"rare"`
	AGid   int32  `json:"agId"`
	Weight int32  `json:"weight"`
	// BanAG 是互斥战姬配表 id（空时真源为 {} 空对象，必须容忍）。
	BanAG LooseIntList `json:"banAg"`
}

func (m *ConfigManager) loadCatballAGTablesLocked(dir string) error {
	strengths := map[int32]*CatballStrengthConfig{}
	if err := loadJSONMap(filepath.Join(dir, "CatballproblemstrengthData_Xls.json"), &strengths); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("[CONFIG] CatballproblemstrengthData_Xls 未找到：跳过猫球战姬池（基础 APK 模式）")
			return nil
		}
		return fmt.Errorf("failed to load CatballproblemstrengthData: %w", err)
	}
	if len(strengths) == 0 {
		return fmt.Errorf("CatballproblemstrengthData is empty: 320003 has no formation ground truth")
	}
	equips := map[int32]*CatballEquipConfig{}
	if err := loadJSONMap(filepath.Join(dir, "CatballproblemequipData_Xls.json"), &equips); err != nil {
		return fmt.Errorf("failed to load CatballproblemequipData: %w", err)
	}
	if len(equips) == 0 {
		return fmt.Errorf("CatballproblemequipData is empty: 320003 has no equip ground truth")
	}
	ags := map[int32]*CatballAGConfig{}
	if err := loadJSONMap(filepath.Join(dir, "CatballproblemagData_Xls.json"), &ags); err != nil {
		return fmt.Errorf("failed to load CatballproblemagData: %w", err)
	}
	if len(ags) == 0 {
		return fmt.Errorf("CatballproblemagData is empty: 320003 has no AG pool")
	}

	// 按 type（= CatballproblemData.strength）分组的预设列表，组内升序。
	byType := make(map[int32][]*CatballStrengthConfig)
	for id := range strengths {
		c := strengths[id]
		if c == nil {
			continue
		}
		byType[c.Type] = append(byType[c.Type], c)
	}
	for t := range byType {
		list := byType[t]
		sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	}

	m.catballStrengths = strengths
	m.catballEquips = equips
	m.catballAGs = ags
	m.catballStrengthsByType = byType
	return nil
}

// GetCatballStrength 返回强度预设配表行。
func (m *ConfigManager) GetCatballStrength(id int32) (*CatballStrengthConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.catballStrengths[id]
	return cfg, ok
}

// GetCatballEquip 返回猫球专用装备配表行。
func (m *ConfigManager) GetCatballEquip(id int32) (*CatballEquipConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.catballEquips[id]
	return cfg, ok
}

// CatballAGs 返回 CatballproblemagData_Xls 全表切片（按 id 升序）。
func (m *ConfigManager) CatballAGs() []*CatballAGConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.catballAGsSorted)
	}
	return buildSortedNonNilValues(m.catballAGs, func(v *CatballAGConfig) int32 { return v.ID })
}

// CatballStrengthsByType 返回某难度（type 1/2/3）的预设列表（升序副本）。
func (m *ConfigManager) CatballStrengthsByType(t int32) []*CatballStrengthConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return append([]*CatballStrengthConfig(nil), m.catballStrengthsByType[t]...)
}

// ResolveCatballExclusiveWeapon 根据战姬表 id 与预设专武等级（CatballproblemstrengthData.exclusive），
// 返回客户端 EquipAGInfo 所需的 weaponId / levelId(ExclusiveweaponlevellinkData) / levelUnlockId(ExclusiveweaponlevelunlockData)。
// 该战姬无专武或 exclusiveLv <= 0 时返回 (0, 0, 0)。
func (m *ConfigManager) ResolveCatballExclusiveWeapon(agID, exclusiveLv int32) (weaponID, levelID, levelUnlockID int32) {
	if agID <= 0 || exclusiveLv <= 0 {
		return 0, 0, 0
	}
	m.mu.RLock()
	var ew *ExclusiveWeaponConfig
	for _, w := range m.exclusiveWeapons {
		if w != nil && w.AgID == agID {
			ew = w
			break
		}
	}
	if ew == nil {
		m.mu.RUnlock()
		return 0, 0, 0
	}
	weaponID = ew.ID
	cur := ew.LevelLink
	for steps := 0; cur > 0 && steps < 100; steps++ {
		row, ok := m.exclusiveWeaponLevels[cur]
		if !ok || row == nil {
			break
		}
		levelID = row.ID
		if row.Level >= exclusiveLv || row.NextLevelID <= 0 {
			break
		}
		cur = row.NextLevelID
	}
	unlockHead := ew.LevelUnlock
	m.mu.RUnlock()

	if levelID == 0 && ew.LevelLink > 0 {
		levelID = ew.LevelLink
	}
	curUnlock := unlockHead
	for steps := 0; curUnlock > 0 && steps < 20; steps++ {
		row, ok := m.GetExclusiveWeaponLevelUnlock(curUnlock)
		if !ok || row == nil {
			break
		}
		levelUnlockID = row.ID
		if row.LevelMax >= exclusiveLv || row.NextLevelMax <= 0 {
			break
		}
		curUnlock = row.NextLevelMax
	}
	return weaponID, levelID, levelUnlockID
}
