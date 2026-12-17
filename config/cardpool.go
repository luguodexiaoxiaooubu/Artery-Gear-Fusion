package config

import (
	"fmt"
	"log"
	"path/filepath"
	"sort"
)

// t80-S1：CardpoolData_Xls（抽卡池真源）。
//
// 真源：client_dump/lua/Game/Excel/CardpoolData_Xls.lua（212833B，187 池），
// 由 work/_gen_cardpool.py 重建为 server/data/config/CardpoolData_Xls.json。
// 严禁改用 client_dump/configs 下的旧 JSON（t45 审计：抽取脚本截断行/列）。
// t31 档案勘误：概率没有独立掉落表——r/sr/urProbability（万分比）就长在
// 本表每一行里，服务端按表直译掷骰。
//
// 概率语义（配表直译，客户端零逻辑）：
//   r/sr/urProbability 第一套万分比（全表合计恒 10000，加载期逐池校验）；
//   r/sr/urProbability2 第二套万分比（合计亦恒 10000；触发条件配表未明——
//     weightChange/upStartTime/upLastTime 语义不明，服务端恒用第一套，
//     登记 OPEN 待实机校准，见 docs/AGFREVIVAL/t80-gacha-open.md）；
//   UPcharacter/UPcharacterWeight 同命中档位内的加权（[-1] 表示无 UP）；
//   specialCharacterProtect=110 保底计数（仅计数口径按表直译，见 storage）；
//   extract（180 池 -1，7 池 10/50）语义不明，只存不算，OPEN 待实机。

// CardpoolConfig = CardpoolData_Xls 一行（只收服务端抽卡环用到的列；
// 展示类列 note/showPool/detailText 等不进服务端）。
type CardpoolConfig struct {
	ID   int32  `json:"id"`
	Note string `json:"note"`
	// 单抽券：ticket[0]=券道具 id（-1=无券直钻），num[0]=张数。
	Ticket IntList `json:"ticket"`
	Num    IntList `json:"num"`
	// 十连券：ticket0[0]=券道具 id，num0[0]=张数（多为 10，个别池为 1，按表直译）。
	Ticket0 IntList `json:"ticket0"`
	Num0    IntList `json:"num0"`
	// items[0]=[券id,单抽价]（价为 0 表示该池无券价）；items[1]=[1002,钻石单抽价]。
	Items IntListList `json:"items"`
	// goods[0]/goods[1] 引用单抽和十连的原商城备用成本。
	Goods IntList `json:"goods"`
	// 第一套万分比（恒用）。
	RProb  int32 `json:"rProbability"`
	SrProb int32 `json:"srProbability"`
	UrProb int32 `json:"urProbability"`
	// 第二套万分比（触发条件不明，加载校验和，运行时不用）。
	RProb2  int32 `json:"rProbability2"`
	SrProb2 int32 `json:"srProbability2"`
	UrProb2 int32 `json:"urProbability2"`
	// UP 组：UPcharacter[i] 的权重为 UPcharacterWeight[i]（[-1] 表示无 UP）。
	UPCharacter       IntList `json:"UPcharacter"`
	UPCharacterWeight IntList `json:"UPcharacterWeight"`
	WeightChange      int32   `json:"weightChange"`
	UpStartTime       string  `json:"upStartTime"`
	UpLastTime        string  `json:"upLastTime"`
	// 保底/兑换域（只存；extract 语义 OPEN）。
	Extract                 int32 `json:"extract"`
	SpecialCharacter        int32 `json:"specialCharacter"`
	SpecialCharacterProtect int32 `json:"specialCharacterProtect"`
	SpecialGachaCount       int32 `json:"specialGachaCount"`
	SpecialCurrency         int32 `json:"specialCurrency"`
	// 免费域（free 全表 0，firstFreeTen 2 池=1，dailyTenFree 11 池=1，tenFreeDate 免费十连活动窗）。
	DailyTenFree      int32   `json:"dailyTenFree"`
	Free              int32   `json:"free"`
	FirstFreeTen      int32   `json:"firstFreeTen"`
	TenFreeDate       IntList `json:"tenFreeDate"`
	JoinNormalGacha   int32   `json:"joinNormalGacha"`
	DetailText        IntList `json:"detailText"`
	FirstSpecialWords string  `json:"firstSpecialWords"`
	PoolType          int32   `json:"poolType"`
	InheritType       int32   `json:"InheritType"`
	// HOLD-CFG-09 (CFG-P2-08): 卡池联动/转化/关联商店元数据 7 列。
	AgUp             IntList `json:"agUp"`
	Ticket0Transform IntList `json:"ticket0Transform"`
	MailID           int32   `json:"mailId"`
	CorrelateEvent   int32   `json:"correlateEvent"`
	EventSpecialItem int32   `json:"eventSpecialItem"`
	StoreID          int32   `json:"storeId"`
	SpecialStoreID   int32   `json:"specialStoreId"`
}

// Ticket0TransformSpec 解析卡池结束时未消耗十连券（ticket0）的自动转化产物与数量（如 [1020, 10]）。
func (c *CardpoolConfig) Ticket0TransformSpec() (itemID, count int32, ok bool) {
	if c == nil || len(c.Ticket0Transform) < 2 {
		return 0, 0, false
	}
	if c.Ticket0Transform[0] <= 0 || c.Ticket0Transform[1] <= 0 {
		return 0, 0, false
	}
	return c.Ticket0Transform[0], c.Ticket0Transform[1], true
}

// HasCorrelateEvent 报告该卡池是否绑定了关联活动（correlateEvent > 0）。
func (c *CardpoolConfig) HasCorrelateEvent() bool {
	return c != nil && c.CorrelateEvent > 0
}

// EffectiveStoreIDs 返回卡池关联的常规兑换店 ID 与特殊商店 ID（<=0 表示未配置）。
func (c *CardpoolConfig) EffectiveStoreIDs() (storeID, specialStoreID int32) {
	if c == nil {
		return 0, 0
	}
	if c.StoreID > 0 {
		storeID = c.StoreID
	}
	if c.SpecialStoreID > 0 {
		specialStoreID = c.SpecialStoreID
	}
	return storeID, specialStoreID
}

// LoadCardpoolTable 加载 CardpoolData_Xls（在 LoadAllConfigs 第 12 段调用）。
// 缺表/空表即 fail-fast：7002/7007 抽奖引擎没有池表无从掷骰。
// 逐池校验两套万分比合计 ==10000（t80 生成器已全表验证 187 池全过，
// 这里是加载期第二道门，防止手改 JSON 破坏分布）。
func (m *ConfigManager) LoadCardpoolTable(dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.loadCardpoolTableLocked(dir); err != nil {
		return err
	}
	if m.sortedStaticCachesReady {
		m.cardpoolIDsSorted = sortedMapKeys(m.cardpools)
		m.rareArmorGirlIDsByRare = m.buildRareArmorGirlIndexLocked()
	}
	return nil
}

func (m *ConfigManager) loadCardpoolTableLocked(dir string) error {
	var pools map[int32]*CardpoolConfig
	if err := loadJSONMap(filepath.Join(dir, "CardpoolData_Xls.json"), &pools); err != nil {
		return fmt.Errorf("failed to load CardpoolData: %w", err)
	}
	if len(pools) == 0 {
		return fmt.Errorf("CardpoolData is empty: gacha engine has no pools")
	}
	for id, c := range pools {
		sum1 := c.RProb + c.SrProb + c.UrProb
		sum2 := c.RProb2 + c.SrProb2 + c.UrProb2
		if sum1 != 10000 || sum2 != 10000 {
			return fmt.Errorf("cardpool %d probability sums invalid: set1=%d set2=%d (want 10000/10000)", id, sum1, sum2)
		}
		if len(c.UPCharacter) != len(c.UPCharacterWeight) {
			return fmt.Errorf("cardpool %d UP lengths mismatch: chars=%d weights=%d", id, len(c.UPCharacter), len(c.UPCharacterWeight))
		}
	}
	m.cardpools = pools
	log.Printf("[CONFIG] CardpoolData_Xls loaded: %d pools", len(m.cardpools))
	return nil
}

// GetCardpool 取池配置（不存在返回 false，调用方回 7002 errorCode）。
func (m *ConfigManager) GetCardpool(id int32) (*CardpoolConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.cardpools[id]
	return cfg, ok
}

// CardpoolIDs 返回全部池 id（升序，供 7001/7004 全量推送）。
func (m *ConfigManager) CardpoolIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.cardpoolIDsSorted)
	}
	return sortedMapKeys(m.cardpools)
}

// RareArmorGirlIDs 返回指定 rare 档的战姬配表 id（升序；抽卡非 UP 命中时
// 在本档内均匀抽取。rare1/2 无池可抽是配表事实：没有任何池的档位指向它们）。
func (m *ConfigManager) RareArmorGirlIDs(rare int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSliceOrNil(m.rareArmorGirlIDsByRare[rare])
	}
	limited := m.nonNormalLimitedArmorGirlSetLocked()
	var ids []int32
	for id, ag := range m.armorGirls {
		if isPublicGachaArmorGirl(ag) && !limited[id] && ag.Rare == rare {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
