package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// t101 家园族（14001-14021）配表真源。
//
// 全部由 work/_gen_home.py 从 client_dump/lua/Config/*.lua 解析重建，
// 行数与声明逐一硬对账（decl == parsed），严禁使用 client_dump/configs/*.json
// 旧 JSON（t45 教训：旧 JSON 是别的版本导出的，字段可能整体错位）。
//
// 表与职责（客户端引用点见右侧）：
//
//	CatfactorylevelData_Xls   猫球工厂等级表（5 行）：generateExpLimit 离线累计上限、
//	                          perTimesExp 每次产出经验、perTimes 产出周期秒、
//	                          upgradeCost 升级消耗道具、upgradeSecond 升级耗时秒、
//	                          openCondition.section 开放条件章节
//	ResourceshiplevelData_Xls 资源舰等级表（5 行）：generateStatement 产出条目
//	                          （引用 GeneratorData_Xls.id）、upgradeCost、upgradeSecond
//	GeneratorData_Xls         资源舰产出条目（10 行）：limit 上限、interval 周期秒、
//	                          count 每周期产量、itemId 产出道具
//	HomeshiplevelData_Xls     家园舰（MASTERSHIP）等级表（5 行）：roomopennum 房间数、
//	                          comfortLimitNum 舒适度上限、upgraderoomidlist 本级开放房间
//	HomeroomData_Xls          房间表（6 行）：roompeople 可放战姬数、pointId 点位表
//	HomeroompointData_Xls     房间点位表（23 行）：maxRole 点位上战姬容量
//	HomecomfortableData_Xls   舒适度表（5 行）：head/tail/value
//	FurnituresuitsData_Xls    家具套装表（17 行）：comfortable 套装舒适度、roomid 所属房间
//	HomeeventData_Xls         家园事件表（15 行）：eventCommlv 解锁所需舒适度等级
//	ExpeditionareaData_Xls    远征区域表（4 行）：mission 该区域任务列表
//	ExpeditionmissionData_Xls 远征任务表（24 行）：rolenumlimit 人数上下限、timeCost 耗时秒、
//	                          expeditionExp 远征舰经验、agExp 战姬经验、reward/bonusReward 奖励组
//	ExpeditionlevelData_Xls   远征舰等级表（20 行）：exp 升级所需经验、mission 可接任务、
//	                          openareaids 开放区域
//	ExpeditionslotData_Xls    远征队伍槽位表（4 行）：openCondition 开放条件

// HomeCondition 是配表里通用的 openCondition 结构（字段随表而异，全留空即零值）。
//
// 真源里同一字段名有两种形态：CatfactorylevelData/HomeshiplevelData 用对象
// {"section":16110201} / {"playerLevel":1}，其它表用数组 [..]；因此这里自定义
// UnmarshalJSON 同时接受对象与数组，数组形态只保留长度（不猜语义）。
type HomeCondition struct {
	Section       int32 `json:"section"`
	PlayerLevel   int32 `json:"playerLevel"`
	Chapter       int32 `json:"chapter"`
	HomeShipLevel int32 `json:"HomeShipLevel"`
	// List 非 nil 表示真源是数组形态，元素原样保留。
	List []int32 `json:"-"`
}

// UnmarshalJSON 同时接受对象与数组两种 openCondition 真源形态。
func (c *HomeCondition) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil
	}
	if trimmed[0] == '[' {
		var list []int32
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return err
		}
		c.List = list
		return nil
	}
	type plain HomeCondition
	var p plain
	if err := json.Unmarshal(trimmed, &p); err != nil {
		return err
	}
	*c = HomeCondition(p)
	return nil
}

// CatFactoryLevelConfig 对应 CatfactorylevelData_Xls（5 行，id 即等级）。
type CatFactoryLevelConfig struct {
	ID               int32         `json:"id"`
	Level            int32         `json:"level"`
	GenerateExpLimit int32         `json:"generateExpLimit"`
	PerTimesExp      int32         `json:"perTimesExp"`
	PerTimes         int32         `json:"perTimes"`
	OpenCondition    HomeCondition `json:"openCondition"`
	UpgradeCost      int32         `json:"upgradeCost"`
	UpgradeSecond    int32         `json:"upgradeSecond"`
	// t11：快速完成费用 costID（客户端 UIHomeFactoryMessageBoxCtrl 按
	// ItemcostData.moneyCost[1] 计钻/分钟；server JSON 自带该键，旧 struct 漏映射）。
	FastUpgradeCost int32   `json:"fastUpgradeCost"`
	ExpList         []int32 `json:"expList"`
	ArmorGirlList   []int32 `json:"armorGirlList"`
	ExchangePlan    string  `json:"exchangePlan"`
	Desc            string  `json:"desc"`
}

// ResourceShipLevelConfig 对应 ResourceshiplevelData_Xls（5 行）。
type ResourceShipLevelConfig struct {
	ID                int32   `json:"id"`
	Level             int32   `json:"level"`
	GenerateStatement []int32 `json:"generateStatement"`
	UpgradeCost       int32   `json:"upgradeCost"`
	UpgradeSecond     int32   `json:"upgradeSecond"`
	FastUpgradeCost   int32   `json:"fastUpgradeCost"`
}

// GeneratorConfig 对应 GeneratorData_Xls（10 行）。
//
// itemId 是产出道具（1001 金币 / 1002 钻石…），与 pb.Coin* 常量一致；
// limit 是该条目的存量上限，interval 秒产 count 个。
type GeneratorConfig struct {
	ID       int32  `json:"id"`
	Note     string `json:"note"`
	Limit    int32  `json:"limit"`
	Interval int32  `json:"interval"`
	Count    int32  `json:"count"`
	ItemID   int32  `json:"itemId"`
}

// HomeShipLevelConfig 对应 HomeshiplevelData_Xls（5 行）= 家园舰 / MASTERSHIP。
type HomeShipLevelConfig struct {
	ID                int32         `json:"id"`
	Level             int32         `json:"level"`
	DefaultOpen       int32         `json:"defaultOpen"`
	OpenCondition     HomeCondition `json:"openCondition"`
	UpgradeCost       int32         `json:"upgradeCost"`
	Upgraderoomidlist []int32       `json:"upgraderoomidlist"`
	Roomopennum       int32         `json:"roomopennum"`
	ComfortLimitNum   int32         `json:"comfortLimitNum"`
}

// HomeRoomConfig 对应 HomeroomData_Xls（6 行）。
type HomeRoomConfig struct {
	ID                     int32   `json:"id"`
	Name                   string  `json:"name"`
	DefaultFurnitureSuitID []int32 `json:"defaultfurnituresuitid"`
	Type                   int32   `json:"type"`
	RoomPeople             int32   `json:"roompeople"`
	RoomNpc                int32   `json:"roomnpc"`
	Unlock                 []int32 `json:"unlock"`
	UnlockNum              []int32 `json:"unlocknum"`
	UnlockCost             int32   `json:"unlockCost"`
	PointID                []int32 `json:"pointId"`
	PointDefaultID         []int32 `json:"pointdefaultId"`
}

// HomeRoomPointConfig 对应 HomeroompointData_Xls（23 行）。
type HomeRoomPointConfig struct {
	ID          int32   `json:"id"`
	Name        string  `json:"name"`
	Type        int32   `json:"type"`
	DefaultOpen int32   `json:"defaultOpen"`
	Unlocking   []int32 `json:"unlocking"`
	UnlockNum   []int32 `json:"unlocknum"`
	UnlockCost  int32   `json:"unlockCost"`
	MaxRole     int32   `json:"maxRole"`
}

// HomeComfortableConfig 对应 HomecomfortableData_Xls（5 行）。
type HomeComfortableConfig struct {
	ID    int32 `json:"id"`
	Head  int32 `json:"head"`
	Tail  int32 `json:"tail"`
	Value int32 `json:"value"`
}

// FurnitureSuitConfig 对应 FurnituresuitsData_Xls（17 行）。
type FurnitureSuitConfig struct {
	ID          int32   `json:"id"`
	Name        string  `json:"name"`
	Type        int32   `json:"type"`
	RoomID      int32   `json:"roomid"`
	PointID     []int32 `json:"pointId"`
	Comfortable int32   `json:"comfortable"`
}

// HomeEventConfig 对应 HomeeventData_Xls（15 行）。
type HomeEventConfig struct {
	ID          int32     `json:"id"`
	Name        string    `json:"name"`
	EventWeight int32     `json:"evnetweight"`
	EventType   int32     `json:"eventtype"`
	EventRoom   int32     `json:"eventroom"`
	EventNum    int32     `json:"eventNum"`
	EventCommLv int32     `json:"eventCommlv"`
	EventChra   []IntList `json:"eventChra"`
}

// ExpeditionAreaConfig 对应 ExpeditionareaData_Xls（4 行）。
type ExpeditionAreaConfig struct {
	ID            int32   `json:"id"`
	Name          string  `json:"name"`
	Description   string  `json:"description"`
	OpenCondition []int32 `json:"openCondition"`
	Mission       []int32 `json:"mission"`
}

// ExpeditionMissionConfig 对应 ExpeditionmissionData_Xls（24 行）。
//
// rolenumlimit = [min, max]；timeCost 秒；expeditionExp 远征舰经验；agExp 每个
// 出战战姬获得的经验；reward / bonusReward 是奖励组 id（由 Group 表解析，
// 届时见 storage.GrantRewardsLocked 的调用侧）。
type ExpeditionMissionConfig struct {
	ID                 int32   `json:"id"`
	Name               string  `json:"name"`
	AreaID             int32   `json:"areaId"`
	Type               int32   `json:"type"`
	OpenCondition      []int32 `json:"openCondition"`
	RoleNumLimit       []int32 `json:"rolenumlimit"`
	TimeCost           int32   `json:"timeCost"`
	NecessaryCondition []int32 `json:"necessaryCondition"`
	BonusCondition     []int32 `json:"bonusCondition"`
	ExpeditionExp      int32   `json:"expeditionExp"`
	AgExp              int32   `json:"agExp"`
	Reward             int32   `json:"reward"`
	BonusReward        int32   `json:"bonusReward"`
}

// ExpeditionLevelConfig 对应 ExpeditionlevelData_Xls（20 行）。
type ExpeditionLevelConfig struct {
	ID          int32   `json:"id"`
	Level       int32   `json:"level"`
	Exp         int32   `json:"exp"`
	Mission     []int32 `json:"mission"`
	OpenAreaIDs []int32 `json:"openareaids"`
}

// ExpeditionSlotConfig 对应 ExpeditionslotData_Xls（4 行）。
type ExpeditionSlotConfig struct {
	ID            int32   `json:"id"`
	OpenCondition []int32 `json:"openCondition"`
}

// ---- getters（与既有 GetXxx 风格一致，读侧加读锁）----

// GetCatFactoryLevel 按等级取猫球工厂配置。
func (m *ConfigManager) GetCatFactoryLevel(level int32) (*CatFactoryLevelConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.catFactoryLevels[level]
	return c, ok
}

// CatFactoryMaxLevel 返回猫球工厂最高等级（无表返回 0）。
func (m *ConfigManager) CatFactoryMaxLevel() int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var mx int32
	for lv := range m.catFactoryLevels {
		if lv > mx {
			mx = lv
		}
	}
	return mx
}

// GetResourceShipLevel 按等级取资源舰配置。
func (m *ConfigManager) GetResourceShipLevel(level int32) (*ResourceShipLevelConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.resourceShipLevels[level]
	return c, ok
}

// ResourceShipMaxLevel 返回资源舰最高等级。
func (m *ConfigManager) ResourceShipMaxLevel() int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var mx int32
	for lv := range m.resourceShipLevels {
		if lv > mx {
			mx = lv
		}
	}
	return mx
}

// GetGenerator 按 id 取资源舰产出条目。
func (m *ConfigManager) GetGenerator(id int32) (*GeneratorConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.generators[id]
	return c, ok
}

// GetHomeShipLevel 按等级取家园舰配置。
func (m *ConfigManager) GetHomeShipLevel(level int32) (*HomeShipLevelConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.homeShipLevels[level]
	return c, ok
}

// HomeShipMaxLevel 返回家园舰最高等级。
func (m *ConfigManager) HomeShipMaxLevel() int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var mx int32
	for lv := range m.homeShipLevels {
		if lv > mx {
			mx = lv
		}
	}
	return mx
}

// GetHomeRoom 按 roomId 取房间配置。
func (m *ConfigManager) GetHomeRoom(roomID int32) (*HomeRoomConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.homeRooms[roomID]
	return c, ok
}

// GetHomeRoomPoint 按 pointId 取房间点位配置。
func (m *ConfigManager) GetHomeRoomPoint(pointID int32) (*HomeRoomPointConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.homeRoomPoints[pointID]
	return c, ok
}

// GetHomeComfortableValue 返回给定舒适度对应的 HomecomfortableData.value（战姬好感/战斗加成档位 0..4）。
func (m *ConfigManager) GetHomeComfortableValue(comfort int32) int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, c := range m.homeComfortables {
		if c != nil && comfort >= c.Head && comfort <= c.Tail {
			return c.Value
		}
	}
	return 0
}

// GetFurnitureSuit 按 suitId 取家具套装配置。
func (m *ConfigManager) GetFurnitureSuit(suitID int32) (*FurnitureSuitConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.furnitureSuits[suitID]
	return c, ok
}

// GetHomeEvent 按 eventId 取家园事件配置。
func (m *ConfigManager) GetHomeEvent(eventID int32) (*HomeEventConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.homeEvents[eventID]
	return c, ok
}

// GetHomeRoleAni 按 HomeroleaniData_Xls 主键取家园角色演出行。
// eventChra 的第一列就是该主键；ShowID 是客户端 showAgXls 的主键（普通 AG 为
// ArmorgirlData.showAG，支援为 SupportagData.showAG），用于判断事件所需角色是否在房间。
func (m *ConfigManager) GetHomeRoleAni(id int32) (*HomeRoleAniConfig, bool) {
	c, ok := GetHomeRoleAniConfig(id)
	return c, ok && c != nil
}

// GetHomeRoleAniByShowID 按 showId 反查家园角色演出行（暂无调用，留给条件扩展）。
func (m *ConfigManager) GetHomeRoleAniByShowID(showID int32) (*HomeRoleAniConfig, bool) {
	c, ok := GetHomeRoleAniByShowID(showID)
	return c, ok && c != nil
}

// HomeEvents 返回全部家园事件（按 id 升序，供随机抽取时的稳定遍历）。
func (m *ConfigManager) HomeEvents() []*HomeEventConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.homeEventsSorted)
	}
	return buildSortedNonNilValues(m.homeEvents, func(v *HomeEventConfig) int32 { return v.ID })
}

// GetExpeditionArea 按 areaId 取远征区域配置。
func (m *ConfigManager) GetExpeditionArea(areaID int32) (*ExpeditionAreaConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.expeditionAreas[areaID]
	return c, ok
}

// ExpeditionAreas 返回全部远征区域（按 id 升序）。
func (m *ConfigManager) ExpeditionAreas() []*ExpeditionAreaConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.expeditionAreasSorted)
	}
	return buildSortedNonNilValues(m.expeditionAreas, func(v *ExpeditionAreaConfig) int32 { return v.ID })
}

// GetExpeditionMission 按 missionId 取远征任务配置。
func (m *ConfigManager) GetExpeditionMission(missionID int32) (*ExpeditionMissionConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.expeditionMissions[missionID]
	return c, ok
}

// GetExpeditionLevel 按远征舰等级取配置。
func (m *ConfigManager) GetExpeditionLevel(level int32) (*ExpeditionLevelConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.expeditionLevels[level]
	return c, ok
}

// GetExpeditionSlot 按 slotId 取远征队伍槽位配置。
func (m *ConfigManager) GetExpeditionSlot(slotID int32) (*ExpeditionSlotConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.expeditionSlots[slotID]
	return c, ok
}

// ExpeditionSlots 返回全部远征队伍槽位配置（按 id 升序）。
func (m *ConfigManager) ExpeditionSlots() []*ExpeditionSlotConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.expeditionSlotsSorted)
	}
	return buildSortedNonNilValues(m.expeditionSlots, func(v *ExpeditionSlotConfig) int32 { return v.ID })
}

// loadHomeConfigs 加载家园族 13 张表（由 LoadAllConfigs 调用，调用者已持写锁）。
//
// 全部 fail-fast：家园族任一表缺失都会让 14007 的 required 四子块无真值可填，
// 只能靠发明数值糊过去（正是 t101 验收 G 明令禁止的）。行数为 0 也视为失败。
func (m *ConfigManager) loadHomeConfigs(actualDir string) error {
	// 逐个显式调用：Go 的泛型推断不穿透 "any" 容器，写表驱动会丢类型参数。
	tabs := []error{
		loadHomeTable(filepath.Join(actualDir, "CatfactorylevelData_Xls.json"), &m.catFactoryLevels, "CatfactorylevelData_Xls", 5),
		loadHomeTable(filepath.Join(actualDir, "ResourceshiplevelData_Xls.json"), &m.resourceShipLevels, "ResourceshiplevelData_Xls", 5),
		loadHomeTable(filepath.Join(actualDir, "GeneratorData_Xls.json"), &m.generators, "GeneratorData_Xls", 10),
		loadHomeTable(filepath.Join(actualDir, "HomeshiplevelData_Xls.json"), &m.homeShipLevels, "HomeshiplevelData_Xls", 5),
		loadHomeTable(filepath.Join(actualDir, "HomeroomData_Xls.json"), &m.homeRooms, "HomeroomData_Xls", 6),
		loadHomeTable(filepath.Join(actualDir, "HomeroompointData_Xls.json"), &m.homeRoomPoints, "HomeroompointData_Xls", 23),
		loadHomeTable(filepath.Join(actualDir, "HomecomfortableData_Xls.json"), &m.homeComfortables, "HomecomfortableData_Xls", 5),
		loadHomeTable(filepath.Join(actualDir, "FurnituresuitsData_Xls.json"), &m.furnitureSuits, "FurnituresuitsData_Xls", 17),
		loadHomeTable(filepath.Join(actualDir, "HomeeventData_Xls.json"), &m.homeEvents, "HomeeventData_Xls", 15),
		loadHomeTable(filepath.Join(actualDir, "ExpeditionareaData_Xls.json"), &m.expeditionAreas, "ExpeditionareaData_Xls", 4),
		loadHomeTable(filepath.Join(actualDir, "ExpeditionmissionData_Xls.json"), &m.expeditionMissions, "ExpeditionmissionData_Xls", 24),
		loadHomeTable(filepath.Join(actualDir, "ExpeditionlevelData_Xls.json"), &m.expeditionLevels, "ExpeditionlevelData_Xls", 20),
		loadHomeTable(filepath.Join(actualDir, "ExpeditionslotData_Xls.json"), &m.expeditionSlots, "ExpeditionslotData_Xls", 4),
	}
	for _, err := range tabs {
		if err != nil {
			return err
		}
	}
	return nil
}

// loadHomeTable 是 loadJSONMap 的家园/扩展族特化版：
// 缺失或行数少于后期热更基线时记录提示并降级，支持仅原版基础 APK 启动；
// 若文件存在但 JSON 损坏仍返回错误。
func loadHomeTable[T any](path string, target *map[int32]*T, name string, minRows int) error {
	if err := loadJSONMap(path, target); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			log.Printf("[CONFIG] %s 未找到：跳过（基础 APK 模式）", name)
			return nil
		}
		return fmt.Errorf("failed to load %s: %w", name, err)
	}
	if len(*target) < minRows {
		log.Printf("[CONFIG] %s 加载 %d 行（低于完整热更基线 %d，按当前配表版本继续）", name, len(*target), minRows)
	}
	return nil
}
