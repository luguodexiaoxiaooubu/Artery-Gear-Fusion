package config

// ============================================================================
// t5 日常作战：热熔裂缝 / 属性塔（三色塔）—— Spire 三表
//
// 真源纪律：server/data/config/{SpireData,SpiregroupData,SpirelimitData}_Xls.json
// 由 tools/lua_excel_to_json.py 从 client_dump/lua/Game/Excel/*.lua **按 Lua 重建**，
// 禁止拷贝损坏的 client_dump/configs JSON、禁止硬编码替代。
//
// 表形态与客户端消费点：
//
//  1. SpiregroupData_Xls（7 行）—— 塔/属性塔的「组」定义，是 2005 climbingTowers
//     与 colorTowerGroup 的骨架来源。
//     - id=2  热熔裂缝：leves 为 102 层（1001..1102），time=3 是每日刷新时刻。
//       client_dump/lua/UI/UITower/UITowerCtrl.lua:409-451 InitData 以
//       SpiregroupData_Xls.GetExcelData(2).leves 作为层序列。
//     - id=1001/1002/1003  属性塔红/绿/蓝：spireType=2（CONST.TOWER_TYPE.THREECOLOR），
//       difficulty=1，open=1，unlockDay 是周开放日（1=周一），sectionOpen 是
//       功能开放条件 id。PveDataManager.lua:1057-1073 ThreeColorTowerGroupXls()
//       正是遍历本表取 spireType==2 的行，再按 difficulty 1/2 分普通/困难两组。
//     - id=1101/1102/1006 属性塔困难组：difficulty=2 且 **open=0**，客户端
//       PveDataManager.lua:1076-1088 CheckThreeColorTowerDifficultOpen() 因此
//       恒 false —— 困难组是「配表未开放」，服务端不得擅自开启。
//
//  2. SpireData_Xls（327 行）—— 每一层的战斗与奖励真源。
//     - scene/battleId：客户端进图直接取这两个字段（不走 MapData_Xls），
//       因此 6001 EnterSection 必须能识别塔层 id 并给出它们。
//     - serverRewardid：**RewardpoolData_Xls 的 rewardPool 分组 id**（实测
//       62002194 → 金币 1001×250；401005 → 1001×10000；676 → 空奖行）。
//       塔层通关奖励必须走 RollRewardPool 真实加权抽取。
//     - rewardId / firstRewardDisplay：客户端展示用（itemId 是**字符串**，
//       与 Catball 系的 itemid 数字键不同，故单独用 RewardAmount 承载）。
//     - spireSectionType：0=普通层 / 1=Boss 层（UIThreeColorTowerDetailsCtrl
//       .lua:269-329 据此换 cell 样式，不影响服务端计算）。
//     - unlockId：下一层 id；末层为 0。
//
//  3. SpirelimitData_Xls（3 行）—— 塔层限制展示（showType/limitType/limitConfig），
//     纯展示用，服务端只需可查。
// ============================================================================

import (
	"bytes"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
)

// LooseStringList 解析「Lua 空 table 被导出成 JSON 空对象」的字符串列表列。
//
// 真源现实（实测，勿再猜）：client_dump/lua/Game/Excel/SpiregroupData_Xls.lua 的
// id=2 行（热熔裂缝 60 层）写的是 idle={}。Lua 的空 table 无法区分「空数组」与
// 「空对象」，tools/lua_excel_to_json.py 因此把它导出成 {}。若本列直接声明成
// []string，encoding/json 会报
//
//	json: cannot unmarshal object into Go struct field .2.idle of type []string
//
// 而该错误会经 LoadSpireTables → LoadAllConfigs 一路上浮到 config.go 里的
// log.Fatalf，服务器连启动都做不到（t17 实机已复现，t27/t31/t34 全被闸住）。
//
// 取舍：空对象 {} 是转换器对 Lua 空 table 的**天然输出**，不是配表错误，必须
// 容错为空列表——否则每次重建配表都会再把服务器打挂一次。但「真畸形」（非空
// 对象、数字、布尔等）仍然返回 error，绝不把真正的配表事故一起吞掉。
type LooseStringList []string

// UnmarshalJSON 实现 json.Unmarshaler。
func (l *LooseStringList) UnmarshalJSON(b []byte) error {
	*l = nil
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	// 空对象 {} —— Lua 空 table 的导出形态，视为空列表（本类型存在的唯一理由）。
	if trimmed[0] == '{' {
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &obj); err != nil {
			return fmt.Errorf("期望字符串数组，实际是无法解析的对象 %s", string(trimmed))
		}
		if len(obj) != 0 {
			return fmt.Errorf("期望字符串数组，实际是非空对象 %s", string(trimmed))
		}
		return nil
	}
	var arr []string
	if err := json.Unmarshal(trimmed, &arr); err != nil {
		return fmt.Errorf("期望字符串数组，实际是 %s", string(trimmed))
	}
	*l = arr
	return nil
}

// RewardAmount 对应 SpireData_Xls.rewardId / firstRewardDisplay 的元素。
//
// 注意 itemId 在 Lua 真源里是**字符串**（如 "1001"），num 是数字；
// 而 Catball 系的键名是全小写 itemid/costnum。两者不能共用结构体，
// 共用会导致其中一族的数量整体读成 0。
type RewardAmount struct {
	ItemID string `json:"itemId"`
	Num    int32  `json:"num"`
}

// SpireDataConfig 对应 SpireData_Xls 的一行（塔的一层）。
//
// 二态列（spireLimit / strengthenCost）实测：spireLimit 有 225 行是 [2,3] 数组、
// 102 行是 {} 空对象，strengthenCost 反之；直接声明成 []int32 会让空对象那 102 行
// Unmarshal 失败并拖垮整表，故统一用 LooseIntList（对象形态安全退化为空）。
type SpireDataConfig struct {
	ID    int32 `json:"id"`
	Group int32 `json:"group"`
	// Code 是层号文案（"1".."102"），客户端 UITowerCtrl 用它做层标题。
	Code string `json:"code"`
	// EnterCost 是 ItemcostData_Xls 的主键（客户端 Showchapter 用它取体力消耗，
	// 缺行会 nil 索引崩溃）。
	EnterCost LooseIntList `json:"enterCost"`
	// Power 是推荐战力（展示用）。
	Power int32 `json:"power"`
	// Bg / TitleBg / ResultImage / Icon 是客户端展示资源名。
	Bg          string `json:"bg"`
	TitleBg     string `json:"titlebg"`
	ResultImage string `json:"resultImage"`
	Icon        string `json:"icon"`
	// Enemys 是敌方单位 id 列表（战斗生成用）。
	Enemys LooseIntList `json:"enemys"`
	// RewardID / FirstRewardDisplay 是客户端预览奖励（展示用）。
	RewardID           []RewardAmount `json:"rewardId"`
	FirstRewardDisplay []RewardAmount `json:"firstRewardDisplay"`
	// ServerRewardid 是 RewardpoolData_Xls 的 rewardPool 分组 id（发奖真源）。
	ServerRewardid LooseIntList `json:"serverRewardid"`
	// UnlockID 是下一层 id（0 表示已是末层）。
	UnlockID int32 `json:"unlockId"`
	// Scene / BattleID 是客户端进图真源（不走 MapData_Xls）。
	Scene    int32 `json:"scene"`
	BattleID int32 `json:"battleId"`
	// BossDisplay 是 Boss 展示战姬 id（0 表示无）。
	BossDisplay int32 `json:"bossDisplay"`
	// StageRewardShow 标记该层是否在塔首页预览奖励（1=展示）。
	StageRewardShow int32 `json:"stageRewardShow"`
	// MopupLevel 是该层对应的扫荡参照层（0 表示不参与扫荡）。
	MopupLevel int32 `json:"mopupLevel"`
	// RecommendTeam 是推荐队伍 id。
	RecommendTeam int32 `json:"Recommendteam"`
	// SpireLimit / StrengthenCost 是二态列，用宽松类型承载。
	SpireLimit     LooseIntList `json:"spireLimit"`
	StrengthenCost LooseIntList `json:"strengthenCost"`
	// SpireSectionType：0=普通层，1=Boss 层（客户端据此换 cell 样式）。
	SpireSectionType int32 `json:"spireSectionType"`
}

// SpireGroupConfig 对应 SpiregroupData_Xls 的一行（塔/属性塔的组）。
type SpireGroupConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// Leves 是该组的层 id 序列（顺序即层序）。
	Leves LooseIntList `json:"leves"`
	// Start 是首层 id。
	Start int32 `json:"start"`
	// Time 是每日刷新时刻（小时）；0 会让客户端显示「策划为了测试临时改的不刷新」。
	Time int32 `json:"time"`
	// SpireType：1=热熔裂缝（爬塔），2=属性塔（三色塔）。见 CONST.TOWER_TYPE。
	SpireType int32 `json:"spireType"`
	// SpireElementType 是属性塔的元素（1红/2绿/3蓝）。
	SpireElementType int32 `json:"spireElementType"`
	// Difficulty：0=热熔裂缝，1=属性塔普通，2=属性塔困难。
	Difficulty int32 `json:"difficulty"`
	// Open 是该组是否开放（**困难组 1101/1102/1006 为 0**，不得擅自开启）。
	Open int32 `json:"open"`
	// FloorLimit 是该组每次可挑战的层数上限（0 表示不限）。
	FloorLimit int32 `json:"floorLimit"`
	// SectionOpen 是功能开放条件 id（对应 FunctionopenData_Xls 的 id）。
	SectionOpen int32 `json:"sectionOpen"`
	// UnlockDay 是周开放日（1=周一…7=周日），空表示不限。
	UnlockDay LooseIntList `json:"unlockDay"`
	// 以下为客户端展示资源名。
	Bg               int32  `json:"bg"`
	RoundPic1        string `json:"roundPic1"`
	RoundPic2        string `json:"roundPic2"`
	RoundPic3        string `json:"roundPic3"`
	EntranceIcon     string `json:"entranceIcon"`
	EntranceIconLock string `json:"entranceIconLock"`
	EntrancdI18n     string `json:"entrancdI18n"`
	Spine            string `json:"spine"`
	SpineScale       int32  `json:"spineScale"`
	// Idle 是待机动画名列表。真源 id=2 行是 Lua 空 table（导出成 {}），
	// 故用 LooseStringList 承载，空对象退化为空列表见该类型注释。
	Idle        LooseStringList `json:"idle"`
	Go          string          `json:"go"`
	GoTime      int32           `json:"goTime"`
	Arrive      string          `json:"arrive"`
	ArriveTime  int32           `json:"arriveTime"`
	SectionPosX int32           `json:"sectionPosX"`
	SectionPosY int32           `json:"sectionPosY"`
	AudioID     int32           `json:"audioId"`
	Section     int32           `json:"section"`
}

// SpireLimitConfig 对应 SpirelimitData_Xls 的一行（塔层限制展示）。
type SpireLimitConfig struct {
	ID          int32  `json:"id"`
	ShowType    int32  `json:"showType"`
	LimitType   int32  `json:"limitType"`
	LimitConfig int32  `json:"limitConfig"`
	ShowIcon    string `json:"showIcon"`
	ShowI18n    string `json:"showI18n"`
	ExtraI18n   string `json:"extraI18n"`
}

// 塔组常量（与 SpiregroupData_Xls 的真源取值一致，不另立数值）。
const (
	// SpireGroupHeatCrack 是热熔裂缝组 id（SpiregroupData[2]）。
	SpireGroupHeatCrack int32 = 2
	// spireType 取值（客户端 Common/Utility.lua CONST.TOWER_TYPE）。
	SpireTypeClimbing   int32 = 1
	SpireTypeThreeColor int32 = 2
	// difficulty 取值。
	SpireDifficultyNormal int32 = 1
	SpireDifficultyHard   int32 = 2
)

// LoadSpireTables 加载塔三表并建索引（2005 climbingTowers / colorTowerGroup 真源）。
func (m *ConfigManager) LoadSpireTables(dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadSpireTablesLocked(dir)
}

func (m *ConfigManager) loadSpireTablesLocked(dir string) error {
	spires := map[int32]*SpireDataConfig{}
	if err := loadJSONMap(filepath.Join(dir, "SpireData_Xls.json"), &spires); err != nil {
		return fmt.Errorf("failed to load SpireData: %w", err)
	}
	if len(spires) == 0 {
		return fmt.Errorf("SpireData is empty: 2005 climbingTowers has no ground truth")
	}
	groups := map[int32]*SpireGroupConfig{}
	if err := loadJSONMap(filepath.Join(dir, "SpiregroupData_Xls.json"), &groups); err != nil {
		return fmt.Errorf("failed to load SpiregroupData: %w", err)
	}
	if len(groups) == 0 {
		return fmt.Errorf("SpiregroupData is empty: tower groups have no ground truth")
	}
	limits := map[int32]*SpireLimitConfig{}
	if err := loadJSONMap(filepath.Join(dir, "SpirelimitData_Xls.json"), &limits); err != nil {
		return fmt.Errorf("failed to load SpirelimitData: %w", err)
	}

	// 三色塔普通/困难分组：镜像 PveDataManager.lua:1057-1073 ThreeColorTowerGroupXls()
	// —— 遍历全表取 spireType==2，按 difficulty 分表并升序。
	var normal, hard []int32
	for id, g := range groups {
		if g == nil || g.SpireType != SpireTypeThreeColor {
			continue
		}
		switch g.Difficulty {
		case SpireDifficultyNormal:
			normal = append(normal, id)
		case SpireDifficultyHard:
			hard = append(hard, id)
		}
	}
	sort.Slice(normal, func(i, j int) bool { return normal[i] < normal[j] })
	sort.Slice(hard, func(i, j int) bool { return hard[i] < hard[j] })

	m.spires = spires
	m.spireGroups = groups
	m.spireLimits = limits
	m.threeColorNormalGroups = normal
	m.threeColorHardGroups = hard
	return nil
}

// GetSpireData 返回塔层配表行。
func (m *ConfigManager) GetSpireData(id int32) (*SpireDataConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.spires[id]
	return cfg, ok
}

// GetSpireGroup 返回塔组配表行。
func (m *ConfigManager) GetSpireGroup(id int32) (*SpireGroupConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.spireGroups[id]
	return cfg, ok
}

// ThreeColorTowerGroups 返回属性塔（三色塔）普通/困难组 id 列表（升序副本）。
func (m *ConfigManager) ThreeColorTowerGroups() (normal, hard []int32) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	normal = append([]int32(nil), m.threeColorNormalGroups...)
	hard = append([]int32(nil), m.threeColorHardGroups...)
	return normal, hard
}

// SpireGroupLeves 返回某组的层 id 序列（配表顺序）。
func (m *ConfigManager) SpireGroupLeves(groupID int32) []int32 {
	g, ok := m.GetSpireGroup(groupID)
	if !ok || g == nil {
		return nil
	}
	return append([]int32(nil), g.Leves...)
}
