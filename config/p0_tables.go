package config

// ============================================================================
// t24 P0 协议批用到的配表：商店 / 任务 / 邮件 / 图鉴 / 战姬星级成长 / 突破。
//
// 摄取现实（实测，勿再猜）：
//   1. 这些表此前**没有**被服务端加载（LoadAllConfigs 只加载了战姬、敌人、
//      战斗、关卡、装备、技能链、BUFF、章节等）；
//   2. 客户端转换出来的 JSON 里，**结构化字符串列被抽取脚本截断**：
//      GoodsData.costId = "{\" 系列残缺（真实样本 "{{1002"），
//      MailData.reward / ItemlistData.rewards 更是只剩 "{"。
//      ⇒ 任何「按配表解析奖励清单」的实现都会拿到空表，必须显式降级，
//      绝不能静默发 0 奖励。本文件用 LooseIntList 把能救回的数字救回来。
//   3. 服务端 data/config 下已存在 AgstarData_Xls.json，但从未加载。
// ============================================================================

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
)

// LooseIntList 解析「被截断的 int32 列表」。
//
// 支持三种真实形态：
//   - 标准数组：            [1002, 1003]
//   - 残缺字符串：          "{{1002" / "{19" / "[1002"
//   - 单标量：              1002
//
// 取值规则：把所有数字连续段按出现顺序取出。配表里这些列承载的是 id 列表，
// 文本里不含其它数字，因此该策略唯一且可复现。
type LooseIntList []int32

// UnmarshalJSON 实现 json.Unmarshaler。
func (l *LooseIntList) UnmarshalJSON(b []byte) error {
	*l = nil
	trimmed := bytes.TrimSpace(b)
	if len(trimmed) == 0 || bytes.Equal(trimmed, jsonNullLiteral) {
		return nil
	}
	if trimmed[0] == '{' {
		return nil
	}
	if arr, ok := parseFastInt32Array(trimmed); ok {
		*l = LooseIntList(arr)
		return nil
	}
	var arr []int32
	if err := json.Unmarshal(trimmed, &arr); err == nil {
		*l = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		*l = looseIntsIn(s)
		return nil
	}
	var n int32
	if err := json.Unmarshal(trimmed, &n); err == nil {
		*l = []int32{n}
		return nil
	}
	// 其它形态（对象等）一律视为空，不让单行坏数据拖垮整表加载。
	return nil
}

// String formats LooseIntList as a bracketed int list for diagnostic logs.
func (l LooseIntList) String() string {
	return fmt.Sprintf("%v", []int32(l))
}

// looseIntsIn 抽取字符串里的全部数字连续段。
func looseIntsIn(s string) []int32 {
	var out []int32
	i := 0
	for i < len(s) {
		if s[i] < '0' || s[i] > '9' {
			i++
			continue
		}
		j := i
		for j < len(s) && s[j] >= '0' && s[j] <= '9' {
			j++
		}
		if v, err := strconv.ParseInt(s[i:j], 10, 32); err == nil {
			out = append(out, int32(v))
		}
		i = j
	}
	return out
}

// ItemShowConfig 对应 ItemshowData_Xls（道具主表的最小子集）。
//
// Description 是 t7 引入的 BUFF 数值真源：BuffstateData.buffItemShow 指向本表主键，
// 结算用的属性增减（如「攻击力上升50%」）只写在 description 文本里，配表既没有
// 数值列，也没有「持续回合」列（BuffstateData 全 10 列已逐一核对）。
// 解析器见 server/config/buff_modifier.go（BuffModifiersFromDescription）。
// 该字段是纯增量：既有消费点（handler/equip_ext.go、handler/store.go）只读 Type/Name。
type ItemShowConfig struct {
	ID          int32  `json:"id"`
	Type        int32  `json:"type"`
	Quality     int32  `json:"quality"`
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Description string `json:"description"`
}

// ItemListConfig 对应 ItemlistData_Xls（道具使用规则）。
//
// UsageRules==1 时客户端 ItemDataManager 会为它点红点（可使用的道具）。
// Rewards 列实测全被截断成 "{"，故本结构不解析它，使用效果由服务端
// 需求表（server/game/item_effects.go）里显式声明，未声明的道具拒绝使用。
type ItemListConfig struct {
	ID         int32 `json:"id"`
	ItemType   int32 `json:"itemType"`
	Type       int32 `json:"type"`
	Stack      int32 `json:"stack"`
	UsageRules int32 `json:"usageRules"`
	// Rewards 是**奖励组 id**（不是道具 id）：客户端用它去另一张表展开成
	// 具体奖励清单。旧 JSON 抽取把整列截成 "{"，因此
	// server/data/config/ItemlistData_Xls.json 由 work/_gen_itemlist.py
	// 从客户端 Lua 表重新生成。
	Rewards LooseIntList `json:"rewards"`
	// Sellswitch/Sellreward 是道具出售的可售两列真源：仅 Sellswitch==1 且
	// Sellreward 形如 "1601|5"（票据 id|数量）时可售，解析见
	// storage/item_sell.go SellPriceFromItemList。
	Sellswitch int32  `json:"sellswitch"`
	Sellreward string `json:"sellreward"`
}

// GoodsConfig 对应 GoodsData_Xls（商店货架单品）。
type GoodsConfig struct {
	ID          int32        `json:"id"`
	Sort        int32        `json:"sort"`
	ItemID      int32        `json:"itemId"`
	ExtraItemID int32        `json:"extraItemId"`
	IsDouble    int32        `json:"isDouble"`
	ExtraItem   int32        `json:"extraItem"`
	ItemAmount  int32        `json:"itemAmount"`
	CostID      LooseIntList `json:"costId"`
	// CostAmount 是单份价格（与 CostID 一一对应）。
	//
	// 客户端 GoodsData_Xls.lua 里是 costId={1002}, costAmount={100}，而
	// client_dump/configs 的 JSON 抽取脚本把 costAmount 整列丢了 —— 直接读
	// 旧 JSON 只能拿到货币种类、拿不到价格，3002 会变成 0 元购。因此
	// server/data/config/GoodsData_Xls.json 由 work/_gen_goods.py 从
	// 客户端 Lua 表重新生成（字段集与本结构体对齐）。
	CostAmount LooseIntList `json:"costAmount"`
	Times      int32        `json:"times"`
	PerMax     int32        `json:"perMax"`
	IsFree     int32        `json:"isFree"`
	// RefreshType 是刷新周期分组（1=每日 2=每周 3=永久 6/7/8=活动类）。
	RefreshType LooseIntList `json:"refreshType"`

	// 以下列原样存在于 server/data/config/GoodsData_Xls.json（t16 补齐结构体；
	// 之前缺 tag，JSON 里的值被静默丢弃）。消费者锚点（设备 Lua）：
	//   - goodsLimit      → StoreDataManager.lua:146/198/248/400/568/614 与
	//                       UI*StoreCtrl 调 Utility.ReturnLimit(id)：按
	//                       StorelimitData.type 判「等级/章节/竞技场分数」门槛，
	//                       true = 该货架对本玩家**不展示**；
	//   - sellStartTime   → store_shelf_source.go 的售卖窗起点（客户端只过滤起点）；
	//   - sellEndTime     → 售卖窗终点（服务端权威，客户端不读）；
	//   - discountPercent → 折扣（客户端 UI 展示 + 服务端结算价需同源）；
	//   - stagAmount/stagSwitch → 阶梯价/阶梯开关；
	//   - falseCost       → 划线原价；
	//   - giftType/giftTypeNum/gifticon/giftIconHide/giftSellStartTime → 礼包展示；
	//   - redPoint        → 红点提示。
	// 本任务只做「读得到」：消费点按证据逐项接，未接的在上方注释里写明原因。
	GoodsLimit      LooseIntList `json:"goodsLimit"`
	DiscountPercent int32        `json:"discountPercent"`
	SellStartTime   int64        `json:"sellStartTime"`
	SellEndTime     int64        `json:"sellEndTime"`
	StagAmount      LooseIntList `json:"stagAmount"`
	StagCostAmount  LooseIntList `json:"stagcostAmount"`
	// StagID / StagIDs（HOLD-CFG-08 / CFG-P2-06）：GoodsData_Xls.json 导出缺失 stagId/stagcostAmount，
	// 加载期直接从原始 GoodsData_Xls.lua 补齐（StagID 为首档货币 ID，StagIDs 为各阶梯完整货币列表）。
	StagID        int32        `json:"stagId"`
	StagIDs       LooseIntList `json:"-"`
	StagSwitch    int32        `json:"stagSwitch"`
	FalseCost     LooseIntList `json:"falseCost"`
	GiftType      int32        `json:"GiftType"`
	GiftTypeNum   int32        `json:"GiftTypeNum"`
	GiftSellStart int64        `json:"giftSellStartTime"`
	RedPoint      int32        `json:"redPoint"`
	Gifticon      string       `json:"gifticon"`
	GiftIconHide  int32        `json:"GiftIconHide"`
	// GoldNumberMin / RandomPoolLimit / RandomBonusLvl：
	// 直接由 BYOD 提取出的 GoodsData_Xls.json 读取；若旧版 JSON 缺少这三列，
	// 加载期由 enrichGoodsStagFromLua 从 GoodsData_Xls.lua 自动补齐。
	GoldNumberMin   int32        `json:"goldNumberMin"`
	RandomPoolLimit LooseIntList `json:"randomPoolLimit"`
	RandomBonusLvl  int32        `json:"randomBonusLvl"`
}

// spStoreStagCostTable 作为极简测试环境缺失 GoodsData_Xls.lua 时的运行时兜底表
// （真源来自 client_dump/configs_lua/GoodsData_Xls.lua:1246-1252；存在 Lua 时由 enrichGoodsStagFromLua 直接加载覆盖）。
var spStoreStagCostTable = map[int32][]int32{
	91700001: {90, 120, 150, 180},
	91700002: {90, 120, 150, 180},
	91700003: {90, 120, 150, 180},
	91700004: {90, 120, 150, 180},
	91700005: {90, 120, 150, 180},
	91700006: {90, 120, 150, 180},
	91700007: {90, 120, 150, 180},
}

// enrichGoodsStagFromLua 直接从原始 GoodsData_Xls.lua 补齐被 JSON 导出管线丢弃的
// stagcostAmount 与 stagId（不修改 server/data/config/GoodsData_Xls.json）。
// 仅在缺失 Lua 文件的极简环境中保留既有 spStoreStagCostTable 兜底。
func enrichGoodsStagFromLua(dir string, goods map[int32]*GoodsConfig) (int, string) {
	if len(goods) == 0 {
		return 0, ""
	}
	luaPath := resolveLuaXlsPath(dir, "AGF_GOODS_LUA", "GoodsData_Xls.lua")
	if luaPath == "" {
		return 0, ""
	}
	filled := 0
	if err := scanLuaXlsRows(luaPath, func(id int32, kv map[string]string) {
		g, ok := goods[id]
		if !ok || g == nil {
			return
		}
		rowFilled := false
		if rawCost, has := kv["stagcostAmount"]; has {
			if costs := looseIntsIn(rawCost); len(costs) > 0 {
				g.StagCostAmount = LooseIntList(costs)
				rowFilled = true
			}
		}
		if rawStagID, has := kv["stagId"]; has {
			if ids := looseIntsIn(rawStagID); len(ids) > 0 {
				g.StagIDs = LooseIntList(ids)
				g.StagID = ids[0]
				rowFilled = true
			}
		}
		if g.GoldNumberMin == 0 {
			if rawMin, has := kv["goldNumberMin"]; has {
				if vals := looseIntsIn(rawMin); len(vals) > 0 && vals[0] > 0 {
					g.GoldNumberMin = vals[0]
					rowFilled = true
				}
			}
		}
		if len(g.RandomPoolLimit) == 0 {
			if rawPool, has := kv["randomPoolLimit"]; has {
				if pools := looseIntsIn(rawPool); len(pools) > 0 {
					g.RandomPoolLimit = LooseIntList(pools)
					rowFilled = true
				}
			}
		}
		if g.RandomBonusLvl == 0 {
			if rawLvl, has := kv["randomBonusLvl"]; has {
				if vals := looseIntsIn(rawLvl); len(vals) > 0 && vals[0] > 0 {
					g.RandomBonusLvl = vals[0]
					rowFilled = true
				}
			}
		}
		if rowFilled {
			filled++
		}
	}); err != nil {
		log.Printf("[CONFIG] GoodsData_Xls.lua 补齐 stagId/stagcostAmount 失败（%s）: %v", luaPath, err)
		return 0, luaPath
	}
	return filled, luaPath
}

// GoodsStagCurrencyID 返回阶梯商品第 tier 档对应的消耗货币 ID（优先 Lua StagIDs/StagID，回退 CostID[0]）。
func GoodsStagCurrencyID(goods *GoodsConfig, tier int) int32 {
	if goods == nil {
		return 0
	}
	if tier >= 0 && tier < len(goods.StagIDs) && goods.StagIDs[tier] > 0 {
		return goods.StagIDs[tier]
	}
	if goods.StagID > 0 {
		return goods.StagID
	}
	if len(goods.CostID) > 0 {
		return goods.CostID[0]
	}
	return 0
}

// GoodsTotalCost 计算商品购买总价（支持 stagSwitch==2 分段阶梯价与普通定额单价）。
//
// 依据：UIStoreCtrl.lua:3047-3150 / UITipStoreCtrl.lua:2905-3008 SetSPcost。
// 阶梯购买按 alreadyBought, alreadyBought+1, ..., alreadyBought+num-1 逐件匹配档位累加。
func GoodsTotalCost(goods *GoodsConfig, alreadyBought, num int32) (int32, bool) {
	if goods == nil || num <= 0 || len(goods.CostAmount) == 0 {
		return 0, false
	}
	if goods.StagSwitch != 0 && len(goods.StagAmount) > 0 {
		costs := []int32(goods.StagCostAmount)
		if len(costs) == 0 {
			costs = spStoreStagCostTable[goods.ID]
		}
		if len(costs) == len(goods.StagAmount) {
			var total int64
			for step := int32(0); step < num; step++ {
				buyIdx := int64(alreadyBought) + int64(step)
				if buyIdx < 0 {
					buyIdx = 0
				}
				tier := len(goods.StagAmount) - 1
				var cum int64
				for i, limit := range goods.StagAmount {
					if i == len(goods.StagAmount)-1 || limit < 0 {
						tier = i
						break
					}
					if buyIdx < cum+int64(limit) {
						tier = i
						break
					}
					cum += int64(limit)
				}
				total += int64(costs[tier])
				if total > 0x7fffffff || total < 0 {
					return 0, false
				}
			}
			return int32(total), true
		}
	}
	total64 := int64(goods.CostAmount[0]) * int64(num)
	if total64 > 0x7fffffff || total64 < 0 {
		return 0, false
	}
	return int32(total64), true
}

// StoreLimitConfig 对应 StorelimitData_Xls（货架门槛：等级/章节进度/竞技场分数）。
//
// 语义真源：设备 Lua Utility.lua:6021-6109 Utility.ReturnLimit
//
//	type=1 → PlayerDataManager.GetPlayerLv() >= limitParam 即解锁；
//	type=2 → limitParam 是 gate 关卡 id：该关卡仍锁 ⇒ 未解锁；
//	type=3 → JJCDataManager.GetScore() >= limitParam 即解锁；
//	type=4 → 无门槛（客户端显式留空）。
//
// 客户端只在 UI 侧隐藏；服务端权威口径需要同一判据（见 game.GoodsLimitUnlocked）。
type StoreLimitConfig struct {
	ID             int32        `json:"id"`
	Name           string       `json:"name"`
	Type           int32        `json:"type"`
	LimitParam     LooseIntList `json:"limitParam"`
	LimitParamAint LooseIntList `json:"limitParamAint"`
}

// EquipResearchConfig 对应 EquipresearchData_Xls（装备研究开关消耗，6 行）。
//
// 之前该表零引用：既没有结构体也没有加载。字段语义按列名直读，
// 消费点（装备研究界面/研究请求）尚未在服务端实现，本任务只保证读得到。
type EquipResearchConfig struct {
	ID                     int32        `json:"id"`
	ConditionSwitchConsume LooseIntList `json:"ConditionSwitchConsume"`
	ExtraPropSwitchConsume LooseIntList `json:"ExtraPropSwitchConsume"`
}

// StoreConfig 对应 StoreData_Xls（商店）。
type StoreConfig struct {
	ID           int32        `json:"id"`
	Bname        string       `json:"Bname"`
	Name         string       `json:"name"`
	FunctionCase int32        `json:"functionCase"`
	IsCash       int32        `json:"isCash"`
	Type         int32        `json:"type"`
	BigType      int32        `json:"BigType"`
	SmallType    int32        `json:"SmallType"`
	UEType       int32        `json:"UEType"`
	CostID       LooseIntList `json:"costId"`
	// 以下是 3003 StoreRefresh 的配表数值（t51 从客户端 Lua 重新生成
	// server/data/config/StoreData_Xls.json 后才存在的列）：
	// 实测 34 家店只有 63004001「随机商店」是 RefreshCost=1002/RefreshLimit=520，
	// 其余 33 家 RefreshCost=0 ⇒ 零消耗刷新，已在 PROGRESS.md 登记偏差。
	RefreshCost  int32        `json:"refreshCost"`
	RefreshLimit int32        `json:"refreshLimit"`
	RefreshTimes LooseIntList `json:"refreshTimes"`
	RefreshNum   LooseIntList `json:"refreshNum"`
	IsBonus      int32        `json:"isBonus"`
	BonusNum     LooseIntList `json:"bonusNum"`
}

// TaskConfig 对应 TaskData_Xls（519 行，t11 已从客户端 Lua 重建出完整列）。
//
// 历史偏差已修复：旧 client_dump JSON 抽取把 rewards/title/desc 整列丢了，
// t11 用 work/_gen_supply_daily.py 从 client_dump/lua/Game/Excel/TaskData_Xls.lua
// 重新生成 server/data/config/TaskData_Xls.json（decl==parsed 硬对账），
// 因此本结构体现在能读到真实奖励列 —— 8002 的 rewards 不再恒空。
//
// 字段语义：
//   - Type 是任务页签（1 训练 / 2 主线 / 3 例行 / 4 作战 / 10 活动 / 11、12 其它），
//     客户端 MissionDataManager.GetMissionByType 按它过滤；
//   - FunType 是进度事件类型，AdvanceTaskProgressLocked 按它推进；
//   - Parameter 末位是 MaxSchedule（519 行末位无一为 0，见 t13 实测）；
//   - NextTask > 0 表示链式任务：领取后客户端自动隐藏当前节点并展示下一节点；
//   - Rewards 是真实奖励清单（itemid/rewardnum），1013..1017 是声望条目。
type TaskConfig struct {
	ID        int32        `json:"id"`
	Type      int32        `json:"type"`
	TaskSort  int32        `json:"taskSort"`
	FunType   int32        `json:"funType"`
	Parameter LooseIntList `json:"parameter"`
	// FromNineTask 标记本行来自 NinetaskData_Xls（九宫格任务）而非 TaskData_Xls。
	//
	// 为什么必须有这个标记：同一个 funType 在两套表里**语义可以不同**。
	// 实测 funType=8 + parameter[0]==8：
	//	TaskData 111104 [8,2]  desc「完成两次资源副本」→ resource_copy；
	//	Ninetask 100019 [8,10] desc「进行10次捕获猫球」→ 猫球玩法，不是资源副本。
	// 若不加区分，九宫格「捕获猫球」会被资源副本点亮 —— 那是伪造进度。
	FromNineTask bool `json:"-"`
	// Title/Desc 仅用于服务端日志与邮件文案；客户端从同表读。
	Title string `json:"title"`
	Desc  string `json:"desc"`
	// Rewards 是领取奖励的真源（8002 / 8003 共用）。
	Rewards  []TaskRewardEntry `json:"rewards"`
	Time     int32             `json:"time"`
	NextTask int32             `json:"nextTask"`
	Fresh    int32             `json:"fresh"`
	// JumpType / Page 是跳转提示（客户端读同表，服务端只做透传）。
	JumpType int32 `json:"jumpType"`
	Page     int32 `json:"page"`
}

// TaskRewardEntry 是 TaskData_Xls.rewards 的单条（键名 rewardnum，不是 costnum）。
type TaskRewardEntry struct {
	ItemID    int32 `json:"itemid"`
	RewardNum int32 `json:"rewardnum"`
}

// MailRewardList 同时兼容无损数组 [{"itemid":1002,"rewardnum":360}]、空对象 {} 与旧截断串 "{{itemid=1002"。
type MailRewardList []TaskRewardEntry

// UnmarshalJSON 实现 json.Unmarshaler。
func (m *MailRewardList) UnmarshalJSON(b []byte) error {
	*m = nil
	if len(b) == 0 || string(b) == "null" {
		return nil
	}
	var arr []TaskRewardEntry
	if err := json.Unmarshal(b, &arr); err == nil {
		*m = arr
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err == nil {
		for _, id := range looseIntsIn(s) {
			if id > 0 {
				*m = append(*m, TaskRewardEntry{ItemID: id})
			}
		}
		return nil
	}
	// 空 Lua 表 {} 导出为 JSON 对象时视为空切片。
	return nil
}

// MailConfig 对应 MailData_Xls。
type MailConfig struct {
	ID        int32          `json:"id"`
	Note      string         `json:"note"`
	Reward    MailRewardList `json:"reward"`
	RewardNum int32          `json:"rewardnum"`
	Title     string         `json:"title"`
	Content   string         `json:"content"`
	From      string         `json:"from"`
	TimeLimit int32          `json:"timeLimit"`
}

// UnmarshalJSON 兼容新无损 JSON（无顶层 rewardnum）与旧截断 JSON（带顶层 rewardnum）。
func (c *MailConfig) UnmarshalJSON(b []byte) error {
	type rawMail MailConfig
	var r rawMail
	if err := json.Unmarshal(b, &r); err != nil {
		return err
	}
	if r.RewardNum == 0 && len(r.Reward) > 0 && r.Reward[0].RewardNum > 0 {
		r.RewardNum = r.Reward[0].RewardNum
	}
	*c = MailConfig(r)
	return nil
}

// HandbookEntryConfig 对应 HandbookentryData_Xls。
type HandbookEntryConfig struct {
	ID          int32        `json:"id"`
	Type        int32        `json:"type"`
	LayoutType  int32        `json:"layoutType"`
	FileType    int32        `json:"fileType"`
	Title       string       `json:"title"`
	Number      string       `json:"number"`
	Desc        string       `json:"desc"`
	RelateEntry LooseIntList `json:"relateEntry"`
	// HOLD-CFG-09 (CFG-P2-08): 词条解锁条件类型与目标参数。
	//   unlock=0: 默认解锁（params=0）
	//   unlock=1: 通关指定关卡（params=SectionID）
	//   unlock=3: 拥有指定战姬（params=ArmorGirlID）
	Unlock int32 `json:"unlock"`
	Params int32 `json:"params"`
}

// IsUnlocked 按 HandbookentryData.unlock / params 判定词条是否满足解锁条件。
func (c *HandbookEntryConfig) IsUnlocked(passedSections map[int32]bool, ownedAGs map[int32]bool) bool {
	if c == nil {
		return false
	}
	switch c.Unlock {
	case 0:
		return true
	case 1:
		return c.Params <= 0 || (passedSections != nil && passedSections[c.Params])
	case 3:
		return c.Params <= 0 || (ownedAGs != nil && ownedAGs[c.Params])
	default:
		return c.Params <= 0
	}
}

// AgStarConfig 对应 AgstarData_Xls（战姬星级成长）。
type AgStarConfig struct {
	ID      int32   `json:"id"`
	Name    string  `json:"name"`
	HPGrow  float64 `json:"hpGrow"`
	AtkGrow float64 `json:"atkGrow"`
	DefGrow float64 `json:"defGrow"`
}

// AgRankConfig 对应 AgrankData_Xls（突破/觉醒节点）。
//
// 语义（客户端 agent 已核）：num 是该节点需要的同名材料数量，level 是开放
// 等级门槛，cost 是消耗材料 id，main/mainNum 是主属性加成。
type AgRankConfig struct {
	ID      int32  `json:"id"`
	AgID    int32  `json:"agId"`
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	Desc    string `json:"desc"`
	Num     int32  `json:"num"`
	Level   int32  `json:"level"`
	Cost    int32  `json:"cost"`
	Main    string `json:"main"`
	MainNum int32  `json:"mainNum"`
	// Extra1 t99：军衔节点的附加通道类型。实测只有 "buff"（357 行）与 "skill"（60 行）：
	// buff 行的 ExtraNum1 是 BuffseverData id（客户端 AGDataManager.lua:1602
	// `rankData[i].extra1 == CONST.AG_ATTRSTR.BUFF` → extraNum1[1]），
	// skill 行是技能 id（150004xx），与 Buffsever 无关、本字段不参与战斗光环。
	Extra1    string       `json:"extra1"`
	ExtraNum1 LooseIntList `json:"extraNum1"`
}

// GetItemShow 返回道具显示行。
func (m *ConfigManager) GetItemShow(id int32) (*ItemShowConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.itemShow[id]
	return c, ok
}

// GetItemList 返回道具使用规则行。
func (m *ConfigManager) GetItemList(id int32) (*ItemListConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.itemList[id]
	return c, ok
}

// GetGoods 返回商店货架单品。
func (m *ConfigManager) GetGoods(id int32) (*GoodsConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.goods[id]
	return c, ok
}

// GetStore 返回商店行。
func (m *ConfigManager) GetStore(id int32) (*StoreConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.stores[id]
	return c, ok
}

// ============================================================================
// t16：货架门槛表 StorelimitData_Xls（79 行，GoodsData.goodsLimit 指向它）
//
// 惰性单例（与 config.GetAGGrowth / GetSuperCatManager 同款）：可选表，缺失只让
// 「货架门槛」降级为不限制，不阻断启动；也不往 ConfigManager 上加字段。
// ============================================================================
var (
	storeLimitsOnce           sync.Once
	storeLimits               map[int32]*StoreLimitConfig
	storeLimitsSortedFallback []*StoreLimitConfig
	storeLimitsErr            error
)

// StoreLimitTable 返回货架门槛表（优先复用 ConfigManager 已载入快照，未加载时惰性回落）。
func StoreLimitTable() (map[int32]*StoreLimitConfig, error) {
	if mgr := PeekLoadedConfigManager(); mgr != nil {
		mgr.mu.RLock()
		tbl := mgr.storeLimits
		mgr.mu.RUnlock()
		if len(tbl) > 0 {
			return tbl, nil
		}
	}
	storeLimitsOnce.Do(func() {
		dir, err := resolveAGConfigDir()
		if err != nil {
			storeLimitsErr = err
			return
		}
		storeLimits = make(map[int32]*StoreLimitConfig)
		if loadErr := loadJSONMap(filepath.Join(dir, "StorelimitData_Xls.json"), &storeLimits); loadErr != nil {
			storeLimitsErr = loadErr
			log.Printf("[CONFIG] StorelimitData 未加载（%v）：货架门槛降级为不限制", loadErr)
			return
		}
		storeLimitsSortedFallback = buildSortedNonNilValues(storeLimits, func(v *StoreLimitConfig) int32 { return v.ID })
	})
	return storeLimits, storeLimitsErr
}

// GetStoreLimit 返回货架门槛行（GoodsData.goodsLimit → StorelimitData.id）。
func GetStoreLimit(id int32) (*StoreLimitConfig, bool) {
	tbl, err := StoreLimitTable()
	if err != nil || len(tbl) == 0 {
		return nil, false
	}
	c, ok := tbl[id]
	return c, ok
}

// StoreLimit 是 GetStoreLimit 的别名（调用方直白读法）。
func StoreLimit(id int32) (*StoreLimitConfig, bool) { return GetStoreLimit(id) }

// AllStoreLimits 返回全部门槛行，按 ID 升序（诊断/对账用）。
func AllStoreLimits() []*StoreLimitConfig {
	if mgr := PeekLoadedConfigManager(); mgr != nil {
		mgr.mu.RLock()
		if len(mgr.storeLimits) > 0 {
			if mgr.sortedStaticCachesReady {
				out := cloneSlice(mgr.storeLimitsSorted)
				mgr.mu.RUnlock()
				if len(out) == 0 {
					return nil
				}
				return out
			}
			out := buildSortedNonNilValues(mgr.storeLimits, func(v *StoreLimitConfig) int32 { return v.ID })
			mgr.mu.RUnlock()
			if len(out) == 0 {
				return nil
			}
			return out
		}
		mgr.mu.RUnlock()
	}
	tbl, err := StoreLimitTable()
	if err != nil || len(tbl) == 0 {
		return nil
	}
	if len(storeLimitsSortedFallback) > 0 {
		return cloneSlice(storeLimitsSortedFallback)
	}
	return buildSortedNonNilValues(tbl, func(v *StoreLimitConfig) int32 { return v.ID })
}

// ShardRowCounts 返回分片合并后三张表（Battle/EnemyWave/Section）的行数。
//
// 只读诊断入口：t16 用它把「分片是否真的并入」变成可断言的数字，避免再出现
// 「注释说合并了、实际只读主表」的情况。
func (m *ConfigManager) ShardRowCounts() (battles, enemyWaves, sections int) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.battles), len(m.enemyWaves), len(m.sections)
}

// AllStores 返回全部商店行，按 ID 升序。
//
// t65 3005 StoreAllList 需要一次下发全量商店视图；map 迭代无序，排序后
// 同一存档每次 3005 的 store 顺序确定（客户端 SetAllData 按 store[i].id
// 建键顺序无关，但确定性顺序让 3001/3005 一致性守护测试可逐店对齐）。
func (m *ConfigManager) AllStores() []*StoreConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.storesSorted)
	}
	return buildSortedNonNilValues(m.stores, func(v *StoreConfig) int32 { return v.ID })
}

// GetTask 返回任务行。
func (m *ConfigManager) GetTask(id int32) (*TaskConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.tasks[id]
	return c, ok
}

// GetMail 返回邮件行。
func (m *ConfigManager) GetMail(id int32) (*MailConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.mails[id]
	return c, ok
}

// GetAgRank 返回突破/觉醒节点行。
func (m *ConfigManager) GetAgRank(id int32) (*AgRankConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.agRanks[id]
	return c, ok
}

// AgRankRows 返回某战姬（agId）的全部军衔节点，按 num 升序（= 数据链升级顺序）。
//
// 语义真源：客户端 AGDataManager.lua:901-914 GetRankAttrValue 按 v.agId == 表 id
// 过滤；UIAGRankUpgradeCtrl.lua:394 用 #m_LocalRankData 判上限 —— 两者都是
// 「按 agId 取整组节点」，而既有 GetAgRank 只能按主键取单行，故补此入口。
//
// 实现取线性扫描（AgrankData 实测 1284 行、单次调用约 20µs）：不建二级索引就
// 不会在配表重载后留下陈旧快照，重载即生效（t16 验收：重载幂等）。
func (m *ConfigManager) AgRankRows(agID int32) []*AgRankConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rows := m.agRanksByAG[agID]; len(rows) > 0 {
		out := make([]*AgRankConfig, len(rows))
		copy(out, rows)
		return out
	}
	if len(m.agRanks) == 0 || len(m.agRanksByAG) > 0 {
		return nil
	}
	var out []*AgRankConfig
	for _, row := range m.agRanks {
		if row != nil && row.AgID == agID {
			out = append(out, row)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Num != out[j].Num {
			return out[i].Num < out[j].Num
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// AgRankAllRows 返回全部军衔节点行（按 id 升序）。
//
// t99 引入：军衔光环要对「AgrankData 全表」做一致性校验（buff 行 357 / skill 行 60 /
// 被引用 Buffsever id 去重 56），而既有入口只有按主键 GetAgRank 与按 agId AgRankRows，
// 无法枚举全表。只读快照，不持有内部 map 引用。
func (m *ConfigManager) AgRankAllRows() []*AgRankConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		if len(m.agRankAllSorted) == 0 {
			return nil
		}
		return cloneSlice(m.agRankAllSorted)
	}
	if len(m.agRanks) == 0 {
		return nil
	}
	return buildSortedNonNilValues(m.agRanks, func(v *AgRankConfig) int32 { return v.ID })
}

// AgRankAllRows 是 (*ConfigManager).AgRankAllRows 的包级入口。
func AgRankAllRows() []*AgRankConfig {
	mgr := GetConfigManager()
	if mgr == nil {
		return nil
	}
	return mgr.AgRankAllRows()
}

// AgRankRowsByTable 是 AgRankRows 的包级入口（配置未初始化时返回 nil）。
func AgRankRowsByTable(agID int32) []*AgRankConfig {
	m := GetConfigManager()
	if m == nil {
		return nil
	}
	return m.AgRankRows(agID)
}

// GetHandbookEntry 返回图鉴词条配置行（HandbookentryData_Xls）。
func (m *ConfigManager) GetHandbookEntry(id int32) (*HandbookEntryConfig, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, ok := m.handbookEntries[id]
	return c, ok
}

// HandbookEntryIDs 返回全部图鉴条目 id（升序，便于稳定下发）。
func (m *ConfigManager) HandbookEntryIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.handbookEntryIDsSorted)
	}
	return sortedMapKeys(m.handbookEntries)
}

func (m *ConfigManager) loadP0TablesLockedWithCache(dir string, skipGoods, skipItemShow bool) error {
	var goods map[int32]*GoodsConfig
	if skipGoods && len(m.goods) > 0 {
		goods = m.goods
	} else {
		if err := loadJSONMap(filepath.Join(dir, "GoodsData_Xls.json"), &goods); err != nil {
			return fmt.Errorf("failed to load GoodsData: %w", err)
		}
	}
	if len(goods) == 0 {
		return fmt.Errorf("GoodsData_Xls is empty: 3002 BuyGoods has no pricing source")
	}
	if filled, src := enrichGoodsStagFromLua(dir, goods); filled > 0 {
		log.Printf("[CONFIG] GoodsData stagId/stagcostAmount/randomMeta 已从 Lua 补齐 %d 行（源 %s）", filled, src)
	}
	var stores map[int32]*StoreConfig
	if err := loadJSONMap(filepath.Join(dir, "StoreData_Xls.json"), &stores); err != nil {
		return fmt.Errorf("failed to load StoreData: %w", err)
	}
	// t16：StorelimitData / EquipresearchData 走各自的惰性单例（见本文件
	// StoreLimitTable 与 equip.go EquipResearchTable）：可选表，缺失只让
	// 「货架门槛」「研究开关消耗」降级，不阻断启动，也不往 ConfigManager 加字段。
	var tasks map[int32]*TaskConfig
	if err := loadJSONMap(filepath.Join(dir, "TaskData_Xls.json"), &tasks); err != nil {
		return fmt.Errorf("failed to load TaskData: %w", err)
	}
	var mails map[int32]*MailConfig
	if err := loadJSONMap(filepath.Join(dir, "MailData_Xls.json"), &mails); err != nil {
		return fmt.Errorf("failed to load MailData: %w", err)
	}
	var handbookEntries map[int32]*HandbookEntryConfig
	if err := loadJSONMap(filepath.Join(dir, "HandbookentryData_Xls.json"), &handbookEntries); err != nil {
		return fmt.Errorf("failed to load HandbookentryData: %w", err)
	}
	// t9 图鉴事件解锁组（UnlockData_Xls 的 unlockContentType11 部分）：可选表，
	// 缺失只告警不阻断（见 config/handbook_unlock.go 文件头）。
	if err := m.loadHandbookUnlockGroupsLocked(dir); err != nil {
		return err
	}
	// 支援战姬图鉴组（unlockContentType5）：与事件组同源生成，可选表。
	if err := m.loadSupportHandbookGroupsLocked(dir); err != nil {
		return err
	}
	var agStars map[int32]*AgStarConfig
	if err := loadJSONMap(filepath.Join(dir, "AgstarData_Xls.json"), &agStars); err != nil {
		return fmt.Errorf("failed to load AgstarData: %w", err)
	}
	var agRanks map[int32]*AgRankConfig
	if err := loadJSONMap(filepath.Join(dir, "AgrankData_Xls.json"), &agRanks); err != nil {
		return fmt.Errorf("failed to load AgrankData: %w", err)
	}
	var itemList map[int32]*ItemListConfig
	if err := loadJSONMap(filepath.Join(dir, "ItemlistData_Xls.json"), &itemList); err != nil {
		return fmt.Errorf("failed to load ItemlistData: %w", err)
	}
	// ItemshowData 分片加载：主表 + _1（_1 覆盖大量皮肤/装备/道具 id）。
	//
	// 与既有 loadItemShowIDsSharded 的降级口径保持一致：这张表在历史上是
	// 「可选校验源」，缺表只让奖励分类降级（Type/Quality 留 0），不能阻断
	// 启动 —— server/tests/itemshow_display_test.go 有明确契约。
	var itemShow map[int32]*ItemShowConfig
	if skipItemShow && len(m.itemShow) > 0 {
		itemShow = m.itemShow
	} else {
		itemShow = make(map[int32]*ItemShowConfig)
		if err := loadJSONMap(filepath.Join(dir, "ItemshowData_Xls.json"), &itemShow); err != nil {
			if !os.IsNotExist(err) {
				return fmt.Errorf("failed to load ItemshowData: %w", err)
			}
			log.Printf("[CONFIG] ItemshowData_Xls 缺失：奖励分类降级（Type/Quality=0）")
		}
		// 分片必须**合并**而非整表替换：loadJSONMap 会 *target = res 覆盖，
		// 早先这里误用 loadJSONMap，把主表 3780 行冲成只剩分片的几十行。
		if err := loadJSONMapMerge(filepath.Join(dir, "ItemshowData_Xls_1.json"), &itemShow); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("failed to load ItemshowData_1: %w", err)
		}
	}
	m.goods = goods
	m.goodsSorted = buildSortedGoodsSlice(goods)
	m.goodsSortedReady = true
	m.stores = stores
	m.tasks = tasks
	m.mails = mails
	m.handbookEntries = handbookEntries
	agRanksByAG := make(map[int32][]*AgRankConfig, 256)
	for _, row := range agRanks {
		if row != nil && row.AgID > 0 {
			agRanksByAG[row.AgID] = append(agRanksByAG[row.AgID], row)
		}
	}
	for _, rows := range agRanksByAG {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].Num != rows[j].Num {
				return rows[i].Num < rows[j].Num
			}
			return rows[i].ID < rows[j].ID
		})
	}
	m.agStars = agStars
	m.agRanks = agRanks
	m.agRanksByAG = agRanksByAG
	m.itemList = itemList
	m.itemShow = itemShow
	return nil
}

// TasksByFunType 返回某 funType 下的全部任务 id（升序）。
//
// 任务进度只能按 funType 推进：TaskData 行只有 {type, taskSort, funType,
// parameter}，parameter 是目标次数，没有更细的事件绑定字段。服务端在
// 「战斗胜利 / 消耗道具 / 升级」等事件上按 funType 广播 +1。
func (m *ConfigManager) TasksByFunType(funType int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSliceOrNil(m.taskIDsByFunType[funType])
	}
	var out []int32
	for id, t := range m.tasks {
		if t != nil && t.FunType == funType {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// AllTaskIDs 返回 TaskData 全表主键（升序）。
//
// 只给「反查谁被 nextTask 引用」这类需要全表视角的调用点使用；想按 funType
// 或页签过滤请用 TasksByFunType / TaskChainHeadsByType。
func (m *ConfigManager) AllTaskIDs() []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.taskIDsSorted)
	}
	return sortedMapKeys(m.tasks)
}

// TaskChainHeadsByType 返回某任务页签（TaskData.type）下所有「链头」任务 id，升序。
//
// 【为什么需要「链头」而不是全表】
//
//	TaskData_Xls.json 的 519 行里有 420 行是被别的行 nextTask 引用的链中节点，
//	真正能出现在任务面板上的只有 99 个链头（恰好等于 nextTask==0 的行数）。
//	客户端 MissionDataManager.GetMissionByType（client_dump/lua/Data/
//	MissionDataManager.lua:193-215）会跳过 state==ACQUIRED(2) 且 nextTask>0
//	的条目，但**不会**凭空造出没下发过的 nextTask 节点。所以服务端必须从
//	链头开始物化存档（storage.EnsureTaskChain），玩家领完一条后才会推进到
//	下一条。
//
//	若把 519 行全量下发，客户端会把每条链的后续节点也摆进面板（它们的
//	curSchedule=0 且 state=0），表现为同一个任务出现十几遍。
//
// typ <= 0 时返回全部 type 的链头（调用方只有在配表缺 99900116 时才可能用到）。
func (m *ConfigManager) TaskChainHeadsByType(typ int32) []int32 {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		if typ <= 0 {
			return cloneSliceOrNil(m.taskChainHeadsAll)
		}
		return cloneSliceOrNil(m.taskChainHeadsByType[typ])
	}
	referenced := make(map[int32]struct{}, len(m.tasks))
	for _, t := range m.tasks {
		if t != nil && t.NextTask > 0 {
			referenced[t.NextTask] = struct{}{}
		}
	}
	var out []int32
	for id, t := range m.tasks {
		if t == nil {
			continue
		}
		if typ > 0 && t.Type != typ {
			continue
		}
		if _, ok := referenced[id]; ok {
			continue
		}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func buildSortedGoodsSlice(goods map[int32]*GoodsConfig) []*GoodsConfig {
	out := make([]*GoodsConfig, 0, len(goods))
	for _, g := range goods {
		if g != nil {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Sort != out[j].Sort {
			return out[i].Sort < out[j].Sort
		}
		return out[i].ID < out[j].ID
	})
	return out
}

// AllGoods 返回全部商品，按 (Sort, ID) 升序。
//
// t51 3001 货架需要遍历全表：Go 的 map 迭代无序，若不排序，同一家店每次
// 下发的 Goods.position（0 基索引）都会漂移，客户端 StoreDataManager.AddData
// 会把位置对错的商品摆到错误的格子。排序后货架快照是确定性的。
func (m *ConfigManager) AllGoods() []*GoodsConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.goodsSortedReady {
		out := make([]*GoodsConfig, len(m.goodsSorted))
		copy(out, m.goodsSorted)
		return out
	}
	return buildSortedGoodsSlice(m.goods)
}
