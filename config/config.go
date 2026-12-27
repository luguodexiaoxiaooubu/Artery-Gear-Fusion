package config

import (
	"encoding/json"
	"fmt"
	"log"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

type ArmorGirlConfig struct {
	ID        int32   `json:"id"`
	Note      string  `json:"note"`
	Element   int32   `json:"element"`
	Career    int32   `json:"career"`
	Type      int32   `json:"type"`
	Open      int32   `json:"open"`
	OpenOrder int32   `json:"openOrder"`
	BaseHP    int32   `json:"baseHP"`
	BaseAtk   int32   `json:"baseAtk"`
	BaseDef   int32   `json:"baseDef"`
	Speed     int32   `json:"speed"`
	ShowAG    int32   `json:"showAG"`
	SkillInfo []int32 `json:"skillInfo"`
	// Rare 稀有度档（1-5；t80 抽卡档位映射 r->3/sr->4/ur->5，见 cardpool.go）。
	Rare        int32 `json:"rare"`
	BaseCrit    int32 `json:"baseCrit"`
	BaseCritMul int32 `json:"baseCritMul"`
	// BaseCP = 充能上限（客户端 CombatActorBase.lua:111 的 self.maxcp）。
	// t52：战斗里 6014.cp / 6016.maincp / 6018.actorcp 的真值来源；
	// 250 行配表中 228 行为 0（表示该战姬没有充能条），22 行非零（100/150/200）。
	BaseCP int32 `json:"baseCP"`
	// CP = 战斗开局初始充能（SP 角色 004=0 / 009=20 / 185=50 / 193=100）。
	CP int32 `json:"cp"`
	// BaseSC = 特殊资源开局初始/上限（例如 10000191 蕾拉 baseSC=4）。
	BaseSC int32 `json:"baseSC"`
	// Resist = ArmorgirlData_Xls.resist 列（如 10010042 "abcdefghj1"）。
	Resist string `json:"resist"`
	// SpAG = 是否 SP 战姬（1=SP，7 位：004/009/185/191/193/197/215）。
	SpAG int32 `json:"spAG"`
	// AGFragment = 对应 SP 战姬专属碎片道具 ID（1501..1507 / 0）。
	AGFragment int32 `json:"AGfragment"`
	// RankAg / SameAG：同角色不可同时上阵互斥列表（ArmorgirlData_Xls.sameAg）
	SameAG IntList `json:"sameAg"`
	// t14 誓约与洗练字段
	OathOpen             int32 `json:"oathOpen"`
	OathDefaultSkillpool int32 `json:"oathDefaultSkillpool"`
	OathCostItem1        int32 `json:"oathCostItem1"`
	OathSkillpool1       int32 `json:"oathSkillpool1"`
	OathCostItem2        int32 `json:"oathCostItem2"`
	OathSkillpool2       int32 `json:"oathSkillpool2"`
	OathCostItem3        int32 `json:"oathCostItem3"`
	OathSkillpool3       int32 `json:"oathSkillpool3"`
}

// ResistMask parses ArmorGirlConfig.Resist into EnemyResistMask (e.g. 10010042 "abcdefghj1").
func (c *ArmorGirlConfig) ResistMask() EnemyResistMask {
	if c == nil {
		return 0
	}
	return ParseEnemyResist(c.Resist)
}

type CustomMadeAGConfig struct {
	ID          int32   `json:"id"`
	ArmorGirlID int32   `json:"armorGirlId"`
	AGLevel     int32   `json:"agLevel"`
	AGStar      int32   `json:"agStar"`
	AGAwake     int32   `json:"agAwake"`
	AGRank      int32   `json:"agRank"`
	SkillLevel  []int32 `json:"skillLevel"`
	EquipList   []int32 `json:"equipList"`
	Artifacts   int32   `json:"artifacts"`
	Combat      int32   `json:"combat"`
	FashionWear int32   `json:"fashionWear"`
}

// CustomMadeBattleConfig（t3 试用关卡真源 CustommadebattleData_Xls）：
// 图鉴「模拟战斗」8 行，客户端 trail(type=7) 进图按 sectionId(1..8) 直查本表。
type CustomMadeBattleConfig struct {
	ID                int32   `json:"id"`
	BattleName        string  `json:"battleName"`
	BattleDescription string  `json:"battleDescription"`
	EnemyDisplay      []int32 `json:"enemyDisplay"`
	Scene             int32   `json:"scene"`
	BattleID          int32   `json:"battleId"`
	ExConfigure       []int32 `json:"exConfigure"`
	SupportConfig     []int32 `json:"supportConfig"`
}

type EnemyConfig struct {
	ID        int32  `json:"id"`
	Note      string `json:"note"`
	Element   int32  `json:"element"` // P2-1：EnemyData_Xls 已有属性列，仅解析备用
	Level     int32  `json:"level"`
	BaseHP    int32  `json:"baseHP"`
	BaseAtk   int32  `json:"baseAtk"`
	BaseDef   int32  `json:"baseDef"`
	Speed     int32  `json:"speed"`
	ShowEnemy int32  `json:"ShowEnemy"`
	IsElite   int32  `json:"isElite"`
	// 敌人技能表（Skilloverview ID 列表）
	AdmissionSkill []int32 `json:"admissionSkill"`
	BaseCrit       int32   `json:"baseCrit"`
	BaseCritMul    int32   `json:"baseCritMul"`
	// BaseAcc/BaseRes = EnemyData_Xls.baseAcc/baseRes，即 AG_ATTR 7/8
	// （mt.lua:621-622 「ACC=7 效果命中」「RES=8 效果抵抗」，是**状态命中/状态抗性**，
	// 不是攻击命中率）。t46 前这两列从未被解析，敌人身上的状态命中修正全部丢失。
	// 实测：EnemyData 7500 行里 506 行非零（其余 6994 行本就是 0，属配表事实）。
	BaseAcc int32 `json:"baseAcc"`
	BaseRes int32 `json:"baseRes"`
	// Counter = EnemyData_Xls.counter 列（敌方反击率，万分比，与
	// CombatFighter.Counter 同口径；玩家侧同字段来自 game/squad.go 面板 attr）。
	//
	// t15 取证（tools/query_config.py，全 5 分片）：--distinct counter 只有单值 0，
	// 31696 行 enemy 全表 counter 恒 0；因此本列**当前不改变任何战斗数值**，
	// 补解析只为消除「字段被静默丢弃」（此前 EnemyConfig 无该字段，json 反序列化直接丢）。
	// 一旦配表出现非零行，engine.go 会把它原样带进 CombatFighter.Counter，
	// 由 text_derived_t60.go 的 COUNTER 队列按万分比掷骰，无需再改代码。
	Counter int32 `json:"counter"`
	// ChangeTarget = EnemyData_Xls.changeTarget 列（生命归零后的下一形态 EnemyID；0=不转阶段，自指=P3 无限循环）。
	ChangeTarget int32 `json:"changeTarget"`
	// Resist = EnemyData_Xls.resist 列（敌方先天免疫配置串，由 'a'..'p' 与 '1'/'2' 组成；
	// 客户端 UI 展示映射见 SystemconfigData_Xls[99900033].data3 与 I18nData buffresist_Word_*/Desc_*）。
	Resist string `json:"resist"`
	// HOLD-CFG-05 (CFG-P2-03): EnemyData 战斗/元数据列精确映射。
	BaseSC     int32 `json:"baseSC"`
	SPReward   int32 `json:"spReward"`
	Career     int32 `json:"career"`
	AgForce    int32 `json:"agForce"`
	AgTeam     int32 `json:"agTeam"`
	Quality    int32 `json:"quality"`
	EnemyPower int32 `json:"enemypower"`
}

// ResistMask 解析 EnemyConfig.Resist 为结构化免疫掩码。
func (c *EnemyConfig) ResistMask() EnemyResistMask {
	if c == nil {
		return 0
	}
	return ParseEnemyResist(c.Resist)
}

type EnemyWaveConfig struct {
	ID             int32   `json:"id"`
	Note           string  `json:"-"` // 策划备注（全仓 0 引用，保留字段签名兼容，加载期跳过以省堆内存）
	EnemyWaveInfo  []int32 `json:"enemyWaveInfo"`
	EnemyFormation int32   `json:"enemyFormation"`
	LoseCondition  int32   `json:"loseCondition"`
	LoseParam      []int32 `json:"loseParam"`
	LoseConditionS int32   `json:"loseConditionS"`
	LoseParamS     []int32 `json:"loseParamS"`
	// BossMark 是客户端 MapRoleControl 认 Boss 的唯一真源：EnemywaveData_Xls.bossMark。
	// 1 基站位；-1/0 表示本波没有 Boss；>0 时只有该 pos 的单位是 Boss。
	BossMark int32 `json:"bossMark"`
}

type BattleConfig struct {
	ID         int32   `json:"id"`
	Note       string  `json:"-"` // 策划备注（全仓 0 引用，保留字段签名兼容，加载期跳过以省堆内存）
	EnemyWave  []int32 `json:"enemyWave"`
	FieldRule  []int32 `json:"fieldRule"`
	FieldRuleB []int32 `json:"fieldRuleB"`
}

// EquipConfig 对应 EquiplistData_Xls 的真实字段
// （此前是 ID/Atk/Def/Hp/Speed 空壳，与实际配表对不上）
type EquipConfig struct {
	ID            int32   `json:"id"`
	Name          string  `json:"name"`
	Type          int32   `json:"type"` // 槽位 1..6
	SuitID        []int32 `json:"suitId"`
	UnknownShowID int32   `json:"unknownShowId"`
	SuitShowID    []int32 `json:"suitShowId"`
	Quality       int32   `json:"quality"`
	Star          int32   `json:"star"`
	ExtraNum      []int32 `json:"extraNum"`
	Score         int32   `json:"score"`
	// Price 是装备基础售价（EquiplistData_Xls 全表 1027 行均带该列）。
	// CmdID 4010 的回收金币 = Price * 品质系数 / 100，
	// 系数取自 SystemconfigData_Xls[99900109].data2（见 UIBackpackCtrl.RefreshRewardText）。
	Price int32 `json:"price"`
}

// IsPlaceholderEquipShow 判定 Itemshow 行是否为“需要解析的武装 / equip_unknown_type”占位行。
func IsPlaceholderEquipShow(show *ItemShowConfig) bool {
	if show == nil {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(show.Name), "需要解析") {
		return true
	}
	return strings.Contains(strings.ToLower(show.Icon), "equip_unknown_type")
}

// ResolveEquipSuitShow 按客户端 EquipData:Init（EquipData.lua:435-443）的 suitId->suitShowId 口径，
// 解析 (tableID, suitID) 对应的真实展示行，并拒绝“需要解析”/equip_unknown_type 占位行（绝不回退 tableID 占位）。
// 当 ItemshowData_Xls 未加载时（极简合成单测），仅校验 suitId 归属与非空 suitShowId 映射。
func (m *ConfigManager) ResolveEquipSuitShow(tableID, suitID int32) (showID int32, show *ItemShowConfig, ok bool) {
	if m == nil || tableID <= 0 || suitID <= 0 {
		return 0, nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	def, exists := m.equips[tableID]
	if !exists || def == nil {
		return 0, nil, false
	}
	if len(m.equipSuits) > 0 {
		if _, suitOK := m.equipSuits[suitID]; !suitOK {
			return 0, nil, false
		}
	}

	matchedIdx := -1
	for idx, candidate := range def.SuitID {
		if candidate == suitID {
			matchedIdx = idx
			break
		}
	}
	if matchedIdx < 0 {
		return 0, nil, false
	}
	if matchedIdx < len(def.SuitShowID) {
		showID = def.SuitShowID[matchedIdx]
	}

	itemShowLoaded := len(m.itemShow) > 0 || m.itemShowIDs != nil
	if !itemShowLoaded {
		if len(def.SuitShowID) > 0 && showID <= 0 {
			return 0, nil, false
		}
		return showID, nil, true
	}

	if showID <= 0 {
		return 0, nil, false
	}
	if len(m.itemShow) > 0 {
		row, rowOK := m.itemShow[showID]
		if !rowOK || row == nil || IsPlaceholderEquipShow(row) {
			return 0, nil, false
		}
		return showID, row, true
	}
	if !m.itemShowIDs[showID] {
		return 0, nil, false
	}
	return showID, nil, true
}

// EquipLevelConfig 对应 EquiplevelData_Xls：按 (star, level) 索引的强化等级表。
//
// 客户端口径（UIEquipIntensifyCtrl.InitValue:339~349）：
//
//	exp[level]      —— 升到该级所需经验
//	provide[level]  —— 该级的装备作为材料时提供的经验
//	cost            —— 金币系数，客户端会 /1000 再用（此处保持原始值）
//	stoneCost       —— 强化石金币系数，客户端会 /1000 再用
type EquipLevelConfig struct {
	ID        int32 `json:"id"`
	Star      int32 `json:"star"`
	Level     int32 `json:"level"`
	Exp       int32 `json:"exp"`
	Provide   int32 `json:"provide"`
	Cost      int32 `json:"cost"`
	StoneCost int32 `json:"stoneCost"`
	Type      int32 `json:"type"`
	Recast    int32 `json:"recast"`
}

// IntensifyStoneConfig 对应 IntensifystoneData_Xls：强化石（按物品 id 查，非实例 id）。
type IntensifyStoneConfig struct {
	ID      int32  `json:"id"`
	Provide int32  `json:"provide"`
	Cost    int32  `json:"cost"`
	Type    int32  `json:"type"`
	Name    string `json:"name"`
}

// SystemConfig 对应 SystemconfigData_Xls 的通用系统参数行。
//
// 客户端只用 data1（数值）与 data2/data4（数组）；此处保留全部 dataN，避免误读。
type SystemConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// dataN 在配表中是**多态**字段：同一列在不同行可能是数值、数组或对象
	// （实测 SystemconfigData_Xls 99900003.data6 为 object，强类型会导致
	// Unmarshal 失败 -> 配置加载 fail-fast -> 整个服务端与测试包不可用）。
	// 因此原样接收，再由访问器按需宽松解析。
	Data1 json.RawMessage `json:"data1"`
	Data2 json.RawMessage `json:"data2"`
	Data3 json.RawMessage `json:"data3"`
	Data4 json.RawMessage `json:"data4"`
	Data5 json.RawMessage `json:"data5"`
	Data6 json.RawMessage `json:"data6"`
}

// Data1Int 宽松取 data1 的整数值；无法解析时返回 0。
func (c *SystemConfig) Data1Int() int32 {
	if v, ok := rawToInt(c.Data1); ok {
		return v
	}
	return 0
}

// Data2Ints 宽松取 data2 的整数数组；支持数组 / 单值 / 字符串数字，其它形态返回 nil。
func (c *SystemConfig) Data2Ints() []int32 {
	return rawToInts(c.Data2)
}

// Data4Strings 宽松取 data4 的字符串数组；数字元素会转成十进制字符串。
func (c *SystemConfig) Data4Strings() []string {
	if len(c.Data4) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(c.Data4, &arr); err == nil {
		out := make([]string, 0, len(arr))
		for _, e := range arr {
			out = append(out, rawToString(e))
		}
		return out
	}
	var s string
	if err := json.Unmarshal(c.Data4, &s); err == nil {
		return []string{s}
	}
	return nil
}

func rawToInt(raw json.RawMessage) (int32, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return int32(f), true
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if n, err2 := strconv.Atoi(s); err2 == nil {
			return int32(n), true
		}
	}
	return 0, false
}

func rawToInts(raw json.RawMessage) []int32 {
	if len(raw) == 0 {
		return nil
	}
	var arr []json.RawMessage
	if err := json.Unmarshal(raw, &arr); err == nil {
		out := make([]int32, 0, len(arr))
		for _, e := range arr {
			if v, ok := rawToInt(e); ok {
				out = append(out, v)
			}
		}
		return out
	}
	if v, ok := rawToInt(raw); ok {
		return []int32{v}
	}
	return nil
}

func rawToString(raw json.RawMessage) string {
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var f float64
	if err := json.Unmarshal(raw, &f); err == nil {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return ""
}

type SectionConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// 定位/剧情列的形态在同一张表的不同分片里不一致：
	//   exConfigure（337 行）/ target（88 行）：主表全是数组，但 SectionData_Xls_1
	//     把这些行导出成了空对象 `{}`（不是脏数据，是策划表该列本就可空）；
	//   drama：[[类型,id],...] 或 null；dramaEnd：绝大多数行是 null，主表 3 行是数组。
	// 用 IntList / IntListList 宽容解析，否则 SectionData 整表加载失败。
	ExConfigure IntList     `json:"exConfigure"`
	Target      IntList     `json:"target"`
	Drama       IntListList `json:"drama"`
	DramaEnd    IntListList `json:"dramaEnd"`
	// Chapter 是**章节->关卡映射的唯一可靠来源**（SectionData_Xls 1806 行全量，
	// 与客户端 SectionData_Xls 的 id 集合完全一致）。
	// ChapterData_Xls.sections 列在导出表里被截断成字符串（如 "{16100101"），
	// 不能用作映射依据。
	Chapter int32 `json:"chapter"`
	// SectionType/Hide/BranchType 用于挑出「可显示的关卡」（hide=1 是剧情/隐藏关，
	// 客户端章节列表不展示，但存档里可能已有进度，需保留）。
	SectionType int32 `json:"sectionType"`
	Hide        int32 `json:"hide"`
	BranchType  int32 `json:"branchType"`
	// PlotLock 是「前置剧情关」：>0 时客户端要求该剧情关 state==2 才允许
	// 点击本关（UISectionCtrl.RenderPanel plotlock 闸门）。第三章 3-2 的
	// plotlock=16900202「3-故事2」，是 t245 顺序修复的依赖判据。
	PlotLock int32 `json:"plotlock"`
	// SectionRoad is the original same-chapter predecessor list. It is the
	// primary machine gate for story nodes when non-empty.
	SectionRoad IntList `json:"sectionRoad"`
	// SectionPosX/SectionPosY 是章节地图节点坐标（SectionData_Xls
	// sectionPosX/sectionPosY），第三章解锁顺序按 x 升序推导（t245）：
	// 第三章 id 不按游玩顺序递增（169002xx 剧情关 > 161002xx 战斗关），
	// 只按 id 排序会把 3-故事2 排到 3-2 之后，导致 3-2 先解锁而前置剧情
	// 关永远点不到。
	// 坐标是浮点数（SectionData_Xls 存在 sectionPosY=110.6 这类行），用
	// float64 承接；tag 仍按 JSON 原列名。
	SectionPosX float64 `json:"sectionPosX"`
	SectionPosY float64 `json:"sectionPosY"`
	// SkipBattle 允许跳过战斗动画直接结算（SectionData_Xls.skipBattle；
	// 722 个关卡为 1）。这类关卡允许未打满战斗链就上报胜利，2003 的
	// premature-win 守卫必须放过它们。
	SkipBattle int32 `json:"SkipBattle"`
	// SectionStar 是本关的 3 个星条件 id（SectionData_Xls.sectionStar），
	// 指向 SectionstarData_Xls；StarRewardID 是星奖励 id 列表
	// （SectionData_Xls.starRewardId，当前全表只有 1002 = 锻素结晶，
	// 数量取 SectionstarData_Xls.rewardcount）。
	//
	// 【为什么必须读配表】旧实现把星条件写死成 [100101,100102,100103]，
	// 这三个 id 在 SectionstarData_Xls 里**根本不存在**（查表返回 null），
	// 于是 2003 结算恒判「三星达成」，实机表现为无论打成什么样都是满星。
	SectionStar  IntList `json:"sectionStar"`
	StarRewardID IntList `json:"starRewardId"`
	// ---- t2 主线掉落真源列（SectionData_Xls）：奖励展示与掉落池归属 ----
	//
	// rewardDisplay 是客户端「可能掉落」预览的直接物品 id 列表
	// （UISectionCtrl.RefreshRewardGrid 原样展示，无权重、不参与服务端抽取）；
	// firstRewardDisplay 是首通固定发放的直接物品 id 列表（扁平表，无数量列，
	// 恒按 1 个发放）；SkipRewardid / resident*Id 是掉落池 id（RewardpoolData_Xls
	// 的 rewardPool 分组），其中 residentFirst* 只在首通抽取，Skip* 归扫荡
	// 协议（2013）使用，2003 不抽；exp/girlExp/heart 是通关基础数值。
	RewardDisplay      IntList `json:"rewardDisplay"`
	FirstRewardDisplay IntList `json:"firstRewardDisplay"`
	SkipRewardID       IntList `json:"SkipRewardid"`
	ResidentFirst      IntList `json:"residentFirstRewairdId"`
	ResidentReward     IntList `json:"residentRewairdId"`
	ResidentSkip       IntList `json:"residentSkip"`
	ResidentSkipReward IntList `json:"residentSkipReward"`
	Exp                int32   `json:"exp"`
	GirlExp            int32   `json:"girlExp"`
	Heart              int32   `json:"heart"`
	FrontLevel         int32   `json:"FrontLevel"`
	NextLevel          int32   `json:"NextLevel"`
	MapCost            int32   `json:"mapCost"`
	Recommend          int32   `json:"recommend"`
	ShowAGID           int32   `json:"showAGid"`
	SupportAG          int32   `json:"SupportAG"`
	ExHelper           IntList `json:"exHelper"`
	EventCoin          int32   `json:"eventCoin"`
	RecommendTeam      int32   `json:"Recommendteam"`
	SkipConsume        IntList `json:"SkipConsume"`
	// HOLD-CFG-09 (CFG-P2-08): 困难章节/新章节前置关卡门控列。
	ChapterBreakLock int32 `json:"Chapterbreaklock"`
	NewSectionCheck  int32 `json:"newsectioncheck"`
}

// SectionStarConfig 对应 SectionstarData_Xls：关卡星级条件（40 行）。
//
// type 语义（全表实测枚举，只有这 4 种）：
//
//	1 -> 击败全部敌人        （parameter1 = -1 占位，parameter2 = 0）
//	2 -> 过关时未损失任意战姬 （parameter1 = 0, parameter2 = 0）
//	3 -> 带 N 名<职业>战姬过关（parameter1 = 职业 1..5：强袭/均衡/防卫/战术/修复，
//	                            parameter2 = 人数 N）
//	4 -> 带 N 名<核心>战姬过关（parameter1 = 核心 0..3：光能/热熔/苍晶/电磁，
//	                            parameter2 = 人数 N）
//
// starreward/rewardcount 是达成该星条件时发的奖励（当前全表 = 1002 锻素结晶 × 30）。
// 注意 92000018 / 93000018 的文案写「带1名光能」而 parameter2 = 2（策划文案笔误），
// 判定一律以 parameter2 为准。
type SectionStarConfig struct {
	ID              int32  `json:"id"`
	Type            int32  `json:"type"`
	Parameter1      int32  `json:"parameter1"`
	Parameter2      int32  `json:"parameter2"`
	StarDescription string `json:"starDescription"`
	StarReward      int32  `json:"starreward"`
	RewardCount     int32  `json:"rewardcount"`
}

// CombatSectionConfig 对应 CombatsectionconfigData_Xls：按**玩法类型**配置的
// 战斗规则（22 行，id = 0..20 与 999）。
//
// 这张表的键不是 sectionID，而是 EnterSection_S2C.info.type / tcpConnState.battleType
// （序章=0、主线=1 …）。客户端就是这么取的：
//
//	client_dump/lua/Data/MapDataManager.lua:277
//	  local sectionconfigData_Xls = CombatsectionconfigData_Xls.GetExcelData(msg.type)
//	client_dump/lua/Data/MapDataManager.lua:259  mMapAllData.sectionconfigData.rejectionAvailable = false（默认）
//
// 所以服务端也必须按 battleType 查，不能按关卡查 —— SectionData_Xls / MapData_Xls
// 里都没有指向本表的列（实测：SectionData 只有 sectionMAPIcon/mapCost 等，
// MapData 只有 block/evtGroup/mapGroup/...）。
//
// rejectionAvailable=1 才允许「义肢排异」（weary）在战斗中推进。实测非 1 的
// 玩法 id = {0, 6, 15, 18, 20}：0 是序章（试用队+剧情，永远不排异）。
type CombatSectionConfig struct {
	ID                    int32 `json:"id"`
	RejectionAvailable    int32 `json:"rejectionAvailable"`
	SupportAvailable      int32 `json:"supportAvailable"`
	SupportInitialEnergy  int32 `json:"supportInitialEnergy"`
	SupportGainEnergy     int32 `json:"supportGainEnergy"`
	MaximumEnergy         int32 `json:"maximumEnergy"`
	AutoAvailable         int32 `json:"autoAvailable"`
	BattleRoundLimit      int32 `json:"battleRoundLimit"`
	BattleRoundLimitApear int32 `json:"battleRoundLimitApear"`
	ChallengeAgain        int32 `json:"challengeAgain"`
}

// ChapterConfig 对应 ChapterData_Xls：章节主表（34 行 = 主线 30010001~30010017
// + 困难 30020001~30020017）。
//
// 客户端 ChapterSectionDataManager.UpdateInfo（ChapterSectionDataManager.lua:200）
// 对每个 chapterId 无条件调 ChapterData_Xls.GetExcelData(chapterId).sections /
// .allStar ⇒ 下发的 chapterId 必须在客户端 ChapterData 里存在，否则直接 nil 索引
// 崩溃。所以 2008 只允许发本表的 id（见 validateChapters）。
type ChapterConfig struct {
	ID          int32           `json:"id"`
	Note        string          `json:"note"`
	Display     int32           `json:"display"`
	DisplayTime int32           `json:"displaytime"`
	Type        int32           `json:"type"`
	Normal      int32           `json:"normal"`
	Hard        int32           `json:"hard"`
	Sections    json.RawMessage `json:"sections"` // 导出表已截断，仅留原文排障
}

// EventQuestGroupConfig 对应 EventquestgroupData_Xls：日常/资源副本分组（4~7）。
//
// 客户端 UICopyMainCtrl 对这些分组 id 是**硬编码无守卫**访问的：
//
//	UICopyMainCtrl.lua:860/892/923/950  PveDataManager.EventChapter(4..7).remainingTime
//
// 返回 nil 即为 "attempt to index a nil value"。Group 6 的 defaultCount=0 也合法。
type EventQuestGroupConfig struct {
	ID           int32  `json:"id"`
	Title        string `json:"title"`
	Type         int32  `json:"type"`
	DefaultCount int32  `json:"defaultCount"`
	LimitBuy     int32  `json:"limitBuy"`
	ItemCostID   int32  `json:"itemCostId"`
	// Leves 是分组首页 id。导出 JSON 里该列被截断成 "{11000100"，只能恢复
	// 第一个 id —— 因此它**不是**关卡列表真源（真源是 EventquestData 的全部
	// 行，见 GetEventQuestIDs）。这里保留它只为加载期做交叉校验：分组首页必须
	// 出现在该组的 EventquestData 行里，否则客户端的 chapterlevels 与 2005 下发
	// 的 section 集合会对不上（curChapter 判定错位）。
	Leves LooseIntList `json:"leves"`
	// HOLD-CFG-09 (CFG-P2-08): 资源本每周开放星期列表（1=周一..7=周日）。
	UnlockDay IntList `json:"unlockDay"`
}

// IsOpenOnWeekday 判定该日常/资源副本组在指定星期（1=周一..7=周日）是否处于配表开放日。
func (c *EventQuestGroupConfig) IsOpenOnWeekday(weekday int32) bool {
	if c == nil || len(c.UnlockDay) == 0 {
		return true
	}
	for _, d := range c.UnlockDay {
		if d == weekday {
			return true
		}
	}
	return false
}

// EventQuestConfig 对应 EventquestData_Xls：分组 -> 关卡（EventQuest.id 是
// EventquestData_Xls 的 id，如 11000100，**不是** SectionData 的 id）。
//
// 客户端 PveDataManager.GetHandleDisplayData（PveDataManager.lua:674）会遍历
// eventGroup.chapters[i].section，所以 section 列表决定资源副本面板的关卡数。
type EventQuestConfig struct {
	ID                int32  `json:"id"`
	Note              string `json:"note"`
	RecommendStrength int32  `json:"recommendstrength"`
	EventQuestGroup   int32  `json:"eventQuestGroup"`
	UnlockType        int32  `json:"unlockType"`
	UnlockParam       int32  `json:"unlockParam"`

	// ---- t2：资源本进图/结算的权威字段（此前整行缺失，列表还被截断）----
	//
	// 资源本（EventQuest.id 如 11000100）的 sectionId **不在** SectionData_Xls /
	// MapData_Xls 里，客户端的真源就是这张表：
	//   MapPreLoadControl.lua:540-542 / MapDataControl.lua:661-663
	//     mapType == EnumBattle.eventQuest(8) ->
	//       _scene   = EventquestData_Xls[sectionId].scene
	//       battleId = EventquestData_Xls[sectionId].battleId
	// 所以 6001 必须回 type=8 + battleId=EventquestData.battleId；
	// 6004/6013 与 2003 判胜也都以同一字段为唯一真源。
	BattleID int32   `json:"battleId"` // 239302xx：BattleData_Xls 里的实战战斗 id
	Scene    int32   `json:"scene"`    // 8001/8110：客户端 MapsceneData_Xls 场景 id
	Enemy    []int32 `json:"enemy"`    // 关卡预览小怪；波次以 BattleData.enemyWave 为准
	UnlockID int32   `json:"unlockId"` // 解锁链下一关（客户端 UI 逻辑已注释停用，保留真值备查）

	// 奖励与消耗（掉落由 storage 侧掉落模块消费，本结构只承载真值）。
	ServerRewardID       []int32 `json:"serverRewardid"`
	NoTimeServerRewardID []int32 `json:"noTimeserverRewardid"`
	RewardID             []int32 `json:"rewardId"`
	NoTimeRewardID       []int32 `json:"noTimerewardId"`
	EventQuestCost       []int32 `json:"eventQuestCost"`
	NoTimeEventQuestCost []int32 `json:"noTimeeventQuestCost"`

	// 面板展示字段（客户端读自己的表，这里保留便于服务端日志/断言）。
	Code  string `json:"code"`
	Title string `json:"title"`
}

type ConfigManager struct {
	mu          sync.RWMutex
	reloadEpoch atomic.Uint64
	configData

	// CG-05: per-instance skill classification caches (lock order: m.mu -> m.skillClassMu).
	// Kept outside configData so swapConfigFieldsLocked never copies sync.RWMutex by value.
	skillClassMu    sync.RWMutex
	skillClassBuilt bool
	playerFamilySet map[int32]struct{}
	enemySkillSet   map[int32]struct{}
	enemyOnlySet    map[int32]struct{}

	operationMu                  sync.RWMutex
	operationPath                string
	operationLoaded              bool
	operationSchedules           map[operationOverrideKey]OperationSchedule
	operationModes               map[operationOverrideKey]string
	operationRevision            uint64
	operationFleetPlanOverride   *FleetPlanOverride
	operationFleetSupplyOverride *FleetSupplyOverride
	operationFleetPlanRevision   uint64
	operationRTAOverride         *RTAOperationOverride
	operationRTARevision         uint64
}

// configData holds all reloadable configuration tables and derived indexes.
// Keeping them in one embedded struct lets swapConfigFieldsLocked publish
// an entire staged load with a single value assignment, eliminating field drift.
type configData struct {
	armorGirls map[int32]*ArmorGirlConfig
	// 专属武装两表（t62）：ExclusiveweaponData_Xls / ExclusiveweaponlevellinkData_Xls。
	exclusiveWeapons      map[int32]*ExclusiveWeaponConfig
	exclusiveWeaponLevels map[int32]*ExclusiveWeaponLevelRow
	customMadeAG          map[int32]*CustomMadeAGConfig
	customMadeBattle      map[int32]*CustomMadeBattleConfig
	enemies               map[int32]*EnemyConfig
	enemyWaves            map[int32]*EnemyWaveConfig
	battles               map[int32]*BattleConfig
	combatDices           map[int32]*CombatDiceConfig
	equips                map[int32]*EquipConfig
	equipMakes            map[int32]*EquipMakeConfig
	equipRemouldCosts     map[int32]*EquipRemouldCostConfig
	equipRemouldLockCosts map[int32]*EquipRemouldLockCostConfig
	equipRemouldMinValues map[int32]*EquipRemouldMinValueConfig
	equipRemouldEnergies  map[int32]*EquipRemouldEnergyConfig
	equipSuits            map[int32]*EquipSuitConfig
	// t209 恢复：目标歼灭 / 材料副本两族配表（读取方见 counterfeit.go / material.go）。
	//   counterfeitCopies <- CounterfeitcopiesData_Xls.json     （81 行，2005 组装 + 2013 跳过扫荡）
	//   counterfeitGroups <- CounterfeitcopiesgroupData_Xls.json（5 组，leves 章节序 + start 首关）
	//   materiaCopies     <- MaterialData_Xls.json              （43 行，10010.. 数据采集关卡）
	//   materiaGroups     <- MaterialgroupData_Xls.json         （3 组，恒为 1/2/3）
	counterfeitCopies map[int32]*CounterfeitCopyConfig
	counterfeitGroups map[int32]*CounterfeitGroupConfig
	materiaCopies     map[int32]*MaterialCopyConfig
	materiaGroups     map[int32]*MaterialGroupConfig
	sections          map[int32]*SectionConfig
	// 星级条件表 SectionstarData_Xls：starConditionId -> 条件定义（2003 星级判定真源）
	sectionStars map[int32]*SectionStarConfig
	// t2 掉落池：RewardpoolData_Xls（行 + 按 rewardPool 分组索引，见 rewardpool.go）。
	rewardPools      map[int32]*RewardPoolConfig
	rewardPoolGroups map[int32][]*RewardPoolConfig
	// 战斗玩法规则表 CombatsectionconfigData_Xls：battleType -> 规则（22 行）。
	// 关键列 rejectionAvailable：该玩法是否允许义肢排异（weary）推进。
	combatSections map[int32]*CombatSectionConfig
	// ---- t24 P0 协议批配表（p0_tables.go）----
	// itemShow/itemList：10022 使用效果与 3002 奖励分拣的分类依据。
	// goods/stores：3002 定价与 3005 商店列表。
	// tasks：8002 任务进度与领取。
	// mails：11002/11006/11004 邮件正文与附件。
	// handbookEntries：10017/10121 图鉴解锁。
	// agStars/agRanks：4036 升星成长、4013/4015 觉醒与突破消耗。
	itemShow         map[int32]*ItemShowConfig
	itemList         map[int32]*ItemListConfig
	goods            map[int32]*GoodsConfig
	goodsSorted      []*GoodsConfig
	goodsSortedReady bool
	stores           map[int32]*StoreConfig
	tasks            map[int32]*TaskConfig
	mails            map[int32]*MailConfig
	handbookEntries  map[int32]*HandbookEntryConfig
	// t9 图鉴事件解锁组（UnlockData_Xls 中 contentType 含 11 的行，
	// work/_gen_handbook_unlock.py 导出）：登录包 field 23 / 10017 的 HANDBOOKGROUP
	// 事件组来源，见 config/handbook_unlock.go。
	handbookUnlockGroups map[int32]*HandbookUnlockGroupConfig
	// 支援战姬图鉴组（UnlockData_Xls 中 contentType 含 5 的行）：
	// 支援面板“已拥有”读 m_HandbookData[5]，见 config/support_handbook.go。
	supportHandbookGroups    map[int32]*SupportHandbookGroupConfig
	supportHandbookBySupport map[int32]int32
	agStars                  map[int32]*AgStarConfig
	agRanks                  map[int32]*AgRankConfig
	agRanksByAG              map[int32][]*AgRankConfig

	// t63：SupportagData 家族四表（支援战姬）。母表决定 6028 skillovid，其余三表按 supportType 分型。
	supportAGs        map[int32]*SupportAgConfig
	supportFirepowers map[int32]*SupportFirepowerConfig
	supportFloats     map[int32]*SupportFloatingConfig
	supportAssists    map[int32]*SupportAssistConfig
	// t14：ShowagData_Xls 主键集合（6014 energy[].girl[].showId 必须命中）。
	showAGIDs map[int32]bool
	// #25（Batch 6A / B6-T1 B-5②）：ShowagData_Xls「援护格挡换位演出」动画完备集合。
	// true = 该行 goAni/defAni/backAni/blockAni/awayAni/idleAwayAni/awayBackAni 七列齐全
	//（挡刀者 GoBackBlock(true/false)+OnHit(isblocking) 与被掩护者 BeBlockAction(true/false)
	// 所需动画全部存在）；false/缺行 = 缺 awayAni 等（如强化猫球 10080001-10080012、
	// 猫球兄贵 10060003 及其余傀儡/召唤行）——这类单位参与 OrigenIndex 换位会让客户端
	// SetAnimation(0, nil, false) 取到 nil 动画名，打包白名单据此排除，防演出异常。
	showAGSwapAni map[int32]bool
	// t80：CardpoolData_Xls（187 池，抽卡唯一真源）。
	cardpools       map[int32]*CardpoolConfig
	cardpoolRosters map[int32]*CardpoolRosterOverride
	// t73：AlchemyexploreData_Xls（莱莎炼金 12021-12024 的时长/奖励真源）。
	alchemyExplores map[int32]*AlchemyExploreConfig
	// t79：TimeeventrewardtreenodesData_Xls（290002 积分树节点）。
	rewardTreeNodes map[int32]*RewardTreeNodeConfig
	// t91：SystemconfigData 99900052 合法编队队号集合。
	formationSlots *formationSlots

	// t69 章节星数宝箱：宝箱本体 + 章节归属（两张表同源重建，见 chapter_chest.go）
	chapterChests     map[int32]*ChapterChestConfig
	chapterChestLinks map[int32][]int32
	// 战斗 BUFF 三张表（t20 属性修正层 / BUFF 内核的数据源），实现见 config/buff.go。
	//   buffStates  <- BuffstateData_Xls.json （6537 行：buff 状态、图标、浮字、施加/持续特效）
	//   buffEffects <- BuffeffectData_Xls.json （5307 行：beInfluence 决定客户端怎么演
	//                  （掉血/回血/推进值/战力），parameter1~3 由服务端算好随包下发）
	//   buffSevers  <- BuffseverData_Xls.json  （188 行：属性修正 prop/propVal，
	//                  prop 是 AG_ATTR 的名字形式，propVal 是固定值或千分比）
	buffStates  map[int32]*BuffStateConfig
	buffEffects map[int32]*BuffEffectConfig
	buffSevers  map[int32]*BuffSeverConfig
	// 2005 Pve_S2C / 2008 ChapterListPush 的数据源
	chapters map[int32]*ChapterConfig
	// chapterId -> 该章关卡 id（升序），由 SectionData_Xls.chapter 反向索引
	chapterSections  map[int32][]int32
	eventQuestGroups map[int32]*EventQuestGroupConfig
	eventQuests      map[int32]*EventQuestConfig
	// eventQuestGroupId -> 该组关卡 id（升序）
	eventQuestSections map[int32][]int32
	// CmdID 4006 副词条随机池（EquipextrapropData_Xls），加载期 fail-fast 校验
	equipExtraProps map[int32]*EquipExtraPropConfig
	// CmdID 4006 强化等级表（EquiplevelData_Xls），按 star->level->row 索引
	equipLevels map[int32]map[int32]*EquipLevelConfig
	// CmdID 4006 强化石（IntensifystoneData_Xls），按物品 id 索引
	intensifyStones map[int32]*IntensifyStoneConfig
	// CmdID 4006 系统参数（SystemconfigData_Xls），按 id 索引
	systemConfigs map[int32]*SystemConfig

	// ShowenemyData_Xls 的主键集合（只取 id）。
	// 用途：CombatUnitDataBag.showid 必须是本表的主键，否则客户端
	// GetExcelData(showid) 返回 nil，MapRoleControl 敌方分支直接索引 _xls 崩。
	// nil 表示配表未加载（可选校验源，不阻断启动）。
	showEnemyIDs map[int32]bool

	// ItemshowData_Xls 的主键集合（只取 id，不做全字段反序列化）。
	// 用途：判断一件装备/道具的 tableId 客户端能不能显示。
	// nil 表示配表未加载（可选校验源，不阻断启动）。
	itemShowIDs map[int32]bool

	// t5 装备主属性真源（从 client_dump/lua/Game/Excel/ItemshowData_Xls.lua 重建，
	// 见 config/equip_show_attr.go 与 work/_gen_itemshow_equip_attr.py）：
	//   equipShowAttrs    <- ItemshowEquipAttr_Xls.json（单件真值 description_ex1/2/3）
	//   equipMainAttrPool <- ItemshowEquipAttrFallback_Xls.json（(槽位,星级) 兜底，键 slot*100+star）
	// 两张表都是可选表：缺失只告警，主属性回退到旧的 EquipmakeData 口径。
	equipShowAttrs    map[int32]*EquipShowAttrConfig
	equipMainAttrPool map[int32]*EquipMainAttrPoolConfig

	// CmdID 6001 EnterSection 的地图内容数据源（P1 非序章进图）：
	//   mapData   <- MapData_Xls     （mapEnter / evtGroup / mapExit ...）
	//   mapEvents <- MapeventData_Xls（type / jumpId / eventParam1 ...）
	mapData   map[int32]*MapDataConfig
	mapEvents map[int32]*MapEventConfig

	// 技能链：Skilloverview -> Skillsum -> Skillbranch
	skills        map[int32]*SkillOverviewConfig
	skillSums     map[int32]*SkillSumConfig
	skillBranches map[int32]*SkillBranchConfig
	// skillShows <- SkillshowData_Xls（技能演出表：aniName/camAnimation/skillVideo）。
	// t30：仅用于「大招视频」诊断（SkillHasVideo），不参与战斗数值计算。
	skillShows map[int32]*SkillShowConfig

	// ---- t101 家园族（14001-14021）13 张表，Lua 重建，见 config/home_config.go ----
	catFactoryLevels   map[int32]*CatFactoryLevelConfig
	resourceShipLevels map[int32]*ResourceShipLevelConfig
	generators         map[int32]*GeneratorConfig
	homeShipLevels     map[int32]*HomeShipLevelConfig
	homeRooms          map[int32]*HomeRoomConfig
	homeRoomPoints     map[int32]*HomeRoomPointConfig
	homeComfortables   map[int32]*HomeComfortableConfig
	furnitureSuits     map[int32]*FurnitureSuitConfig
	homeEvents         map[int32]*HomeEventConfig
	expeditionAreas    map[int32]*ExpeditionAreaConfig
	expeditionMissions map[int32]*ExpeditionMissionConfig
	expeditionLevels   map[int32]*ExpeditionLevelConfig
	expeditionSlots    map[int32]*ExpeditionSlotConfig

	// ---- t5 首批协议（12003/12000/4010）活动/签到/分解族 8 张表，见 config/activity_config.go ----
	//   activityEvents    <- TimeeventData_Xls（119 行，活动主表）
	//   activitySubs      <- TimeevntsubData_Xls（139 行，type∈{2,5} 即章节组）
	//   activityChapters  <- TimeeventchapterData_Xls（222 行，章节 sections 序列）
	//   eventTasks        <- EventtaskData_Xls（1043 行，活动任务）
	//   eventTaskGroups   <- EventtaskgroupData_Xls（62 行，任务组）
	//   signinConfigs     <- SigninData_Xls（3 行，签到组，model 1/2）
	//   signinRewards     <- SigninrewardData_Xls（42 行，签到档位与消耗）
	//   disassembleCfg    <- ExtrapropdisassembleData_Xls（60 行，4010 回收材料）
	activityEvents   map[int32]*ActivityEventConfig
	activitySubs     map[int32]*ActivitySubConfig
	activityChapters map[int32]*ActivityChapterConfig
	eventTasks       map[int32]*EventTaskConfig
	eventTaskGroups  map[int32]*EventTaskGroupConfig
	signinConfigs    map[int32]*SigninConfig
	signinRewards    map[int32]*SigninRewardConfig
	disassembleCfg   map[int32]*DisassembleConfig
	// signinRewardIDsBySign: 签到组 id -> 该组奖励 id 升序（= 档位 1..N 的顺序真源）
	signinRewardIDsBySign map[int32][]int32
	// t17 活动商店三表（12019/12010/12027）
	eventStores  map[int32]*EventStoreConfig
	eventGoods   map[int32]*EventGoodsConfig
	ticketBosses map[int32]*TicketBossConfig

	// 全活动关卡与子玩法配置表（activity_section_config.go）
	timeEventSections       map[int32]*SectionConfig
	unchainedSections       map[int32]*UnchainedSectionConfig
	unchainedSectionGroups  map[int32]*UnchainedSectionGroupConfig
	activityBosses          map[int32]*ActivityBossConfig
	activityBossGroups      map[int32]*ActivityBossGroupConfig
	activitySpires          map[int32]*ActivitySpireConfig
	activitySpireGroups     map[int32]*ActivitySpireGroupConfig
	ticketBossGroups        map[int32]*TicketBossGroupConfig
	activityFashions        map[int32]*ActivityFashionConfig
	activityFashionChapters map[int32]*ActivityFashionChapterConfig
	// t20 九宫格 Ninetask 三表族（服务端化数据就绪，业务 handler 未实现）
	ninetasks        map[int32]*NinetaskConfig
	ninetaskGroups   map[int32]*NinetaskGroupConfig
	ninetaskLibrarys map[int32]*NinetaskLibraryConfig
	// t3 M08 PVP 活动任务表（ActivitytaskData_Xls，70 行）：8013/8014 的权威数据源。
	activityPvpTasks map[int32]*ActivityPvpTaskConfig
	// t11 特别接待室雇佣两表（CharactertaskmainData 4 行 / CharactertaskData 64 行）：
	// 270001 下发全量组+任务的真源，见 config/charhire_config.go。
	charHireGroups         map[int32]*CharHireGroupConfig
	charHireTasks          map[int32]*CharHireTaskConfig
	charHireTaskIDsByGroup map[int32][]int32
	// t10 公会建设表（GuildbuildData_Xls，2 行）：17022 建设真实扣费与贡献真源。
	guildBuilds map[int32]*GuildBuildConfig
	// t76 公会签到展示奖励（GuildCreate_S2C field4/field5 的真源）：
	//   guildSignTiers          ← GuildsigninData_Xls（6 梯级，签到达成度）；
	//   guildEverydaySignReward ← GuildconfigData_Xls id=2003 的 data3（每日签到）。
	// 两者都是**展示用**数据：建会不发奖，只填回包让客户端画签到进度条图标。
	guildSignTiers          []GuildSignTier
	guildEverydaySignReward []TaskRewardEntry
	// t6 公会等级曲线与建会规则（GuildlevelData_Xls / GuildconfigData / ItemcostData）：
	//   guildLevels            ← GuildlevelData_Xls（20 行，id=等级，exp=升级经验，member=人数上限）；
	//   guildCreateCost        ← GuildconfigData 2001.data1 → ItemcostData（1001×100000）；
	//   guildJoinLevelWhitelist← GuildconfigData 2007.data2（{0,10,20,30,40,50,60}，Lua 原文）；
	//   guildKickCdSeconds     ← GuildconfigData 2009.data1（86400）。
	guildLevels             []GuildLevelRow
	guildCreateCost         []GuildCostEntry
	guildJoinLevelWhitelist []int32
	guildKickCdSeconds      int64
	// 指挥官等级经验表（PlayerlevelData_Xls，100 行，id=等级，exp=升级经验/-1 封顶，limitUp=升级回体）
	playerLevels    []PlayerLevelRow
	playerLevelByID map[int32]PlayerLevelRow
	// disassembleByKey: (suitType, star, quality, goldAttrNum) -> 回收表行
	disassembleByKey map[DisassembleKey]*DisassembleConfig

	// ---- t13 四系统（补给/任务/日常作战/规划训练）+ 通行证族 9 张表，见 config/t13_config.go ----
	//   experienceConfigs  <- ExperienceData_Xls（1 行，训练主表）
	//   experienceTasks    <- ExperiencetaskData_Xls（74 行，训练任务链）
	//   darkAreas          <- DarkareaData_Xls（8 行，压制暗区关卡）
	//   darkAreaGroups     <- DarkareagroupData_Xls（1 行）
	//   prestiges          <- PrestigeData_Xls（60 行，5 类声望 × 12 级）
	//   prestigeBuffs      <- PrestigebuffData_Xls（58 行，等级增益文案）
	//   eventPassGroups    <- EventpassgroupData_Xls（1 行，通行证活动组）
	//   eventPasses        <- EventpassData_Xls（3 行，免费/高级通行证）
	//   eventPassLevels    <- EventpasslevelData_Xls（60 行，等级奖励）
	experienceConfigs map[int32]*ExperienceConfig
	experienceTasks   map[int32]*ExperienceTaskConfig
	darkAreas         map[int32]*DarkAreaConfig
	darkAreaGroups    map[int32]*DarkAreaGroupConfig
	prestiges         map[int32]*PrestigeConfig
	prestigeBuffs     map[int32]*PrestigeBuffConfig
	eventPassGroups   map[int32]*EventPassGroupConfig
	eventPasses       map[int32]*EventPassConfig
	eventPassLevels   map[int32]*EventPassLevelConfig
	// prestigeByItemID: 声望 itemID(1013..1017) -> 该类型 12 级行（lv 升序）
	prestigeByItemID map[int32][]*PrestigeConfig
	// experienceChainHeads: 训练任务链头（beforeTask==0）升序
	experienceChainHeads []int32
	// eventPassIDsByGroup: 通行证组 -> 该组 pass 明细 id（containPass 顺序）
	eventPassIDsByGroup map[int32][]int32

	// ---- t12 异化航点（周 BOSS / weeklyBoss），见 config/weeklyboss_config.go ----
	//   weeklyBossLevels     <- WeeklybossData_Xls（100 行，每关战斗/奖励/解锁真源）
	//   weeklyBossGroups     <- WeeklybossgroupData_Xls（15 行，航点大组）
	//   weeklyBossRecommends <- WeeklybossrecommendData_Xls（3 行，推荐战姬+增益）
	weeklyBossLevels     map[int32]*WeeklyBossLevelConfig
	weeklyBossGroups     map[int32]*WeeklyBossGroupConfig
	weeklyBossRecommends map[int32]*WeeklyBossRecommendConfig
	// weeklyBossGroupIDs: 全部航点组号升序（「本周是哪一组」的取模基准）
	weeklyBossGroupIDs []int32
	// weeklyBossLevelsByGroup: 组号 -> 该组关卡 id（group.leves 顺序）
	weeklyBossLevelsByGroup map[int32][]int32
	// weeklyBossFactorIDs: 异化因子 id 全集升序（ItemshowData name=="异化因子"）
	weeklyBossFactorIDs []int32

	// ---- t5 日常作战：热熔裂缝 / 属性塔（三色塔）/ 猫球难题，见 config/spire_config.go
	//  与 config/catball_config.go ----
	//   spires            <- SpireData_Xls（327 行，每层战斗与奖励真源）
	//   spireGroups       <- SpiregroupData_Xls（7 行，热熔裂缝 2 / 属性塔 1001-1003 普通、1101/1102/1006 困难）
	//   spireLimits       <- SpirelimitData_Xls（3 行，塔层限制展示）
	//   catballProblems   <- CatballproblemData_Xls（3 行，猫球三关）
	//   catballGroups     <- CatballproblemgroupData_Xls（1 行，猫球玩法组）
	spires          map[int32]*SpireDataConfig
	spireGroups     map[int32]*SpireGroupConfig
	spireLimits     map[int32]*SpireLimitConfig
	catballProblems map[int32]*CatballProblemConfig
	catballGroups   map[int32]*CatballGroupConfig
	// threeColorNormalGroups / threeColorHardGroups: 属性塔组 id 升序
	//（镜像 PveDataManager.lua:1057-1073 ThreeColorTowerGroupXls 的 difficulty 分表）
	threeColorNormalGroups []int32
	threeColorHardGroups   []int32
	// catballProblemsByGroup: 猫球玩法组 -> 三关序列（leves 顺序）
	catballProblemsByGroup map[int32][]*CatballProblemConfig
	// catballGroupIDs: 猫球玩法组 id 升序
	catballGroupIDs []int32
	// catballStrengths   <- CatballproblemstrengthData_Xls（450 行，猫球编队预设）
	// catballEquips      <- CatballproblemequipData_Xls（864 行，猫球专用装备）
	// catballAGs         <- CatballproblemagData_Xls（150 行，猫球战姬池）
	catballStrengths map[int32]*CatballStrengthConfig
	catballEquips    map[int32]*CatballEquipConfig
	catballAGs       map[int32]*CatballAGConfig
	// catballStrengthsByType: 难度 type(1/2/3) -> 预设行（id 升序）
	catballStrengthsByType map[int32][]*CatballStrengthConfig

	// promotionConfigs  <- PromotionconfigData_Xls（579 行，活动/礼包总表）
	// dailypacks        <- DailypackData_Xls（3 行，每日礼包奖励表）
	// supplyPackPromotions: 补给礼包行（uiParams.isSupplyPack == "True"）按 sort 升序
	// 三者共同支撑签到页「每日补给」卡片的 12017 DailyPackPush，见
	// supply_pack_config.go 与 handler/daily_pack.go。
	promotionConfigs     map[int32]*PromotionConfig
	dailypacks           map[int32]*DailypackConfig
	supplyPackPromotions []*PromotionConfig

	// ---- t6 战斗四域族：PVP（M13）/ 世界 Boss（M21）/ 肉鸽（M28），见 config/combat_config.go ----
	//   arenaSeasons  <- ArenaseasonData_Xls（73 行赛季）；arenaRanks <- ArenaData_Xls（35 行段位）
	//   arenaRobots   <- ArenarobotData_Xls（960 行真实 NPC 对手）
	//   wbBossSeasons <- WorldbossseasonData_Xls（26）；wbBosses <- WorldbossdataData_Xls（196）
	//   wbBossLevels  <- WorldbosslevelData_Xls（20）
	//   rogueChapters <- RoguechapterData_Xls（6）；rogueSections <- RoguesectionData_Xls（144）
	//   rogueNodes    <- RoguenodeData_Xls（467）；roguePoints <- RoguepointData_Xls（8）
	arenaSeasons map[int32]*ArenaSeasonConfig
	arenaRanks   map[int32]*ArenaRankConfig
	arenaRobots  map[int32]*ArenaRobotConfig
	// arenaMadeRobots <- ArenamaderobotData_Xls（2794 行竞技场敌方战姬快照）
	arenaMadeRobots map[int32]*ArenaMadeRobotConfig
	wbBossSeasons   map[int32]*WorldBossSeasonConfig
	wbBosses        map[int32]*WorldBossBossConfig
	wbBossLevels    map[int32]*WorldBossLevelConfig
	// 世界 Boss 奖励（见 combat_wb_reward_config.go：表列是 Lua 数组，已按原表重转）
	wbRankRewards          map[int32]*WorldBossRankRewardConfig
	wbSeasonRewards        map[int32]*WorldBossSeasonRewardConfig
	wbTeamOpen             map[int32]*WorldBossTeamOpenConfig
	rogueChapters          map[int32]*RogueChapterConfig
	rogueSections          map[int32]*RogueSectionConfig
	rogueNodes             map[int32]*RogueNodeConfig
	roguePoints            map[int32]*RoguePointConfig
	rogueConfigEntries     map[int32]*RogueConfigEntry
	rogueGlobal            RogueGlobalConfig
	rogueEventGroups       map[int32]*RogueEventGroupConfig
	rogueEventGroupsByPool map[int32][]*RogueEventGroupConfig
	rogueEvents            map[int32]*RogueEventConfig
	rogueSupportAGs        map[int32]*RogueSupportAGConfig
	rogueSupportAGIDs      []int32
	rogueSkillGroups       map[int32]*RogueSkillGroupConfig
	rogueSkillGroupIDs     []int32
	rogueUniqueIncreases   map[int32]*RogueUniqueIncreaseConfig
	rogueUniqueIncreaseIDs []int32
	rogueCodexRewards      map[int32]*RogueCodexRewardConfig
	rogueCodexRewardIDs    []int32
	// ---- M25 RTA 赛季族（见 config/rta_config.go）----
	//   rtaSeasons <- RealtimearenaseasonData_Xls（32 行；客户端 UIRTAPreBan 读 preBanNum、
	//   MapPreLoadControl 读 seasonBg/battleFrenzy，缺表则 RTA 界面与进图全部拿不到真值）
	rtaSeasons map[int32]*RTASeasonConfig
	// rtaLatestSeasonID 是表中最大赛季 id：停机后本服以「最后一个赛季」作为当前赛季，
	// 保证 300000 下发的 seasonId 一定命中配表（下发 0 会让客户端 GetExcelData(0) 取 nil 崩）。
	rtaLatestSeasonID int32
	// 以下为派生索引（一次预计算，避免 handler 每次全表遍历）
	arenaSeasonIDs            []int32 // 按 SeasonNum 升序
	arenaRankIDs              []int32 // 按 UpIntegral 升序
	arenaRobotIDs             []int32 // 按 Score 升序
	wbBossSeasonIDs           []int32 // 按 StartTime 升序
	wbLevelIDs                []int32 // 按 Level 升序
	rogueChapterIDs           []int32
	roguePointIDs             []int32 // 按 Point 升序
	rogueSectionsByChapter    map[int32][]int32
	rogueNodesByPool          map[int32][]int32
	wbRankRewardIDsBySeason   map[int32][]int32
	wbSeasonRewardIDsBySeason map[int32][]int32

	// 新版通行证族（Battlepassnew* 4 张表，见 config/battlepass_new.go）
	battlePassNewGroups            map[int32]*BattlePassNewGroupConfig
	battlePassNewPasses            map[int32]*BattlePassNewConfig
	battlePassNewLevels            map[int32]*BattlePassNewLevelConfig
	battlePassNewTasks             map[int32]*BattlePassNewTaskConfig
	battlePassNewLevelsByPass      map[int32][]*BattlePassNewLevelConfig
	battlePassNewTasksByGroup      map[int32][]*BattlePassNewTaskConfig
	fleetSupplyCurrencyCache       map[int32]bool
	bpNewRewardCurrencyByGroup     map[int32]int32
	bpNewTopPanelCurrenciesByGroup map[int32][]int32
	defaultBattlePassNewGroupID    int32
	fleetPlanCachesBuilt           bool

	// t2 服务端还原首批：抽卡里程阶梯与随机商店配表
	stepGachaMiles        map[int32]*StepGachaMileConfig
	stepGachaMilesByGroup map[int32][]*StepGachaMileConfig
	randomPoolGroups      map[int32]*EventRandomPoolGroupConfig
	randomPoolItems       map[int32]*EventRandomPoolConfig
	randomPoolItemsByPool map[int32][]*EventRandomPoolConfig

	// Round 11：区域探索（Maze）与月卡/充值（Monthcard/Payment）真源 Lua 配表
	mazeGroups map[int32]*MazeGroupConfig
	mazes      map[int32]*MazeConfig
	monthCards map[int32]*MonthCardDataEntry
	payments   map[int32]*PaymentDataEntry

	// WorldBoss extra metadata (FunctionopenData[39] open level + shared ItemcostData pointer).
	wbExtra *wbExtraTables

	// Optional tables absorbed into ConfigManager lifecycle so reloads stay consistent.
	extraPropUpCosts map[int32]*ExtraPropUpCostConfig
	equipResearchLvs map[equipResearchKey]*EquipResearchLvConfig
	equipFusionMap   map[equipFusionKey]*EquipFusionConfig
	storeLimits      map[int32]*StoreLimitConfig
	specialGoods     map[int32]*SpecialGoodsConfig

	// sharedItemCosts holds the merged ItemcostData_Xls (_0/_1/_2) table loaded once per ConfigManager.
	itemCosts map[int32]*ItemCostConfig

	sortedStaticCaches

	loadStats LoadStats
	isLoaded  bool
}

var (
	globalConfigMgrAtomic atomic.Pointer[ConfigManager]
	globalConfigErr       error
	configOnce            sync.Once
	configFatalEntry      = func(format string, args ...any) {
		log.Fatalf(format, args...)
	}
)

// loadDefaultConfigOrFatal initializes the singleton ConfigManager from default candidates
// and routes unrecoverable startup failures through a single fatal entry point.
func loadDefaultConfigOrFatal(mgr *ConfigManager) error {
	const defaultDir = "data/config"
	if err := mgr.LoadAllConfigs(defaultDir); err != nil {
		globalConfigErr = fmt.Errorf("defaultDir=%q candidates=%v: %w", defaultDir, configDirCandidates(defaultDir), err)
		configFatalEntry("[CONFIG][FATAL] fatal startup error loading game configs (%v)", globalConfigErr)
		return globalConfigErr
	}
	return nil
}

// GetConfigManager returns singleton instance
func GetConfigManager() *ConfigManager {
	configOnce.Do(func() {
		mgr := newStagedConfigManager()
		// Auto load default directory. Fail fast: a server running on empty
		// configs would silently serve fallback stats to every battle.
		_ = loadDefaultConfigOrFatal(mgr)
		globalConfigMgrAtomic.Store(mgr)
	})
	return globalConfigMgrAtomic.Load()
}

// PeekLoadedConfigManager returns the loaded global ConfigManager singleton without
// triggering initialization, or nil if GetConfigManager has not finished loading yet.
func PeekLoadedConfigManager() *ConfigManager {
	mgr := globalConfigMgrAtomic.Load()
	if mgr == nil || !mgr.IsLoaded() {
		return nil
	}
	return mgr
}

// PeekConfigManager is an alias of PeekLoadedConfigManager for concurrency-safe reads
// of the global ConfigManager singleton without triggering lazy initialization.
func PeekConfigManager() *ConfigManager {
	return PeekLoadedConfigManager()
}

// IsLoaded 报告配表是否已完整加载。
func (m *ConfigManager) IsLoaded() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.isLoaded
}

// ---------------------------------------------------------------------------
// 地图内容（CmdID 6001 EnterSection）：MapData_Xls / MapeventData_Xls
// ---------------------------------------------------------------------------

// MapEvtPoint 对应 MapData_Xls.evtGroup 的一项：地图点 -> 地图事件 id。
type MapEvtPoint struct {
	Point int32 `json:"point"`
	Event int32 `json:"event"`
}

// MapDataConfig 对应 MapData_Xls（1582 行，全字段版）。
//
// MapEnter 是进图出生点；EvtGroup 是该图的全部可触发事件点。
// （两者不是同一套坐标：16100101 的 mapEnter=201，事件点是 401/601。）
type MapDataConfig struct {
	ID       int32         `json:"id"`
	MapEnter int32         `json:"mapEnter"`
	MapExit  []int32       `json:"mapExit"`
	EvtGroup []MapEvtPoint `json:"evtGroup"`
	MapGroup []int32       `json:"mapGroup"`
}

// MapEventConfig 对应 MapeventData_Xls（6600 行）。
//
//	Type == MapEventTypeCombat(3) -> EventParam1[0] 是 BattleData id
//	JumpID > 0                    -> 事件链的下一环（客户端 while 循环跟随）
type MapEventConfig struct {
	ID            int32   `json:"id"`
	Type          int32   `json:"type"`
	Trigger       int32   `json:"trigger"`
	Times         int32   `json:"times"`
	IsSave        int32   `json:"isSave"`
	JumpID        int32   `json:"jumpId"`
	EventParam1   IntList `json:"eventParam1"`
	EventParam2   IntList `json:"eventParam2"`
	IsAutoTrigger int32   `json:"isAutoTrigger"`
	// SkipStory 是原始配表列，只参与客户端代理作战的本地游标推进。
	SkipStory int32 `json:"skipStory"`
}
