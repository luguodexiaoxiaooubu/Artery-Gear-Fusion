package handler

import (
	"log"
	"time"

	"server/config"
)

// 商店货架归属（B 方案）：用配表能证明的店–商品关联替换 t5 的
// 「GoodsData.refreshType ∋ StoreData.BigType」近似谓词，并按客户端
// 真实点击路径做 fail-closed 安全过滤。
//
// 一、归属证据（全库 164 张表穷举：配表里**没有** store→goods 外键列）
//
//  1. StoreData.CostID 是唯一可靠的店–品关联列：商品按某币种定价 ⇒ 该店收它。
//     17 家店的 CostID 含**非基础货币**（1001 资金 / 1002 锻素结晶 之外的专用币），
//     直接构成精确货源；6 家只能用基础货币（63000001 / 63000013/14/15 /
//     63001002 / 63004001），必须再按品类切分：家具三店按 itemId 段，其余三家
//     （常规/固定/随机商店）共用「材料 + 货币 + 许可 + 装备解析箱」品类池
//     ——它们的 UEType 都是 1/2/5，装备箱走 EquitTipinfo 分支是安全的，
//     随机商店的"随机"由 shelfFor 的轮转窗口实现。
//  2. 66000001 通行证商店有显式引用：EventpassData.passGoodsId（91260001
//     高级通行证1 / 91260002 高级通行证2）与 extraMoney（91260003），
//     EventpassgroupData(282900002).passbuyStore 亦指向它。
//  3. 67000001 回归活动店：客户端 BackActivityDataManager.lua:126-130 逐件比
//     refreshType[1]==6 判红点 ⇒ 只摆 refreshType ∋ 6 且用基础货币定价的商品
//     （91600001~91600004 / 91252001 一族），排除混在 rt=6 里的深研票据(1601)、
//     专武中间货币(1500) 商品。
//
// 二、为什么必须再按「客户端点击路径」过滤（本模块的原始 bug 就出在这里）
//
//	UIStoreCtrl.SetCellClick(:3017-3041) 只按 CONST.STOREUE_TYPE 二选一：
//	  UEType ∈ {1 NORMAL, 2 HAVELIVE2D, 5 TWOCOST} → SetNormalCellClick(:3155-3411)
//	      → openType = 2（人民币）/ 3 → UITipStoreCtrl:107 取 Itemshow(itemid)
//	      → :111 itemdata.type==11 ? EquitTipinfo : objTipTip
//	  UEType ∈ {3 CLOTHES, 4 MONTH} → SetGiftCellClick(:3413-3633)
//	      → openType = 42 服装面板 / 54 月卡 / 78 UIGIftPack / 79 UISelfChoose
//	        / else 11 礼包盒 → ShowBoxTip(:130)
//	  UEType = 6（63000021/22 舰队计划/通行证商店）在客户端**没有任何分支**：
//	  格子点了不响应（纯展示）。但 UINewPassportCtrl.InitData 对 getGoodList 取
//	  # —— 这两店必须下发非空货架，否则舰队计划界面崩溃黑屏（t2 根因，
//	  client_runtime 2026-11-07 14:04:46.874 实测），见 shelfSourceOf/shelfItemClickSafe。
//
//	⇒ NORMAL 店摆礼包族（42/54/55/59/69/73/77/78/79）会落进 ShowBoxTip 的
//	  「无 packContent」分支，:308 对 nil 取长度直接崩（原始弹窗空白/崩溃）。
//	  服务端 JSON 里 ItemshowData 没有 packContent 列（它只存在于客户端
//	  ItemshowData_Xls_1），所以服务端**无法**判断某件礼包盒点开是否安全
//	  ⇒ fail-closed：NORMAL 店一律不摆礼包族。
//
//	⇒ type==11 装备在 NORMAL 分支会进 EquitTipinfo(:3087-3410)，该函数无条件读
//	  EquiplistData[gooddata.itemId].suitId(:3215) 与 [itemdata.id].star(:3284)，
//	  不在装备表就 nil 崩 ⇒ 只摆 GetEquip 命中的装备（43xxxxxx 解析箱全部命中，
//	  suitId/star 齐全，故「需要解析的武装」走这条正确路径可以正常展示）。
//
// 三、货架数量：shelfMaxSize 从 t5 的 24 提到 48（见 store.go 注释）——63000001
// 的 229 件基础货币池里，招募券 91108916 排在第 35 位，24 格会把它挤出货架，
// 而客户端 UIDrawCard 直接用货架上的 goodid 买券（t15/t17）。

// 客户端 CONST.ITEM_TYPE 中与本模块相关的取值（CONST.lua:703-760）。
const (
	itemTypeRecruitPermit = 31 // 任用许可（招募券 / 炼金券 / 核心重塑券）
	itemTypeEquip         = 11 // EQUIP 装备 → EquitTipinfo
	itemTypeClothes       = 42 // CLOTHES 战装/服装 → OpenClothesPanel
	itemTypeMonthCard     = 54 // MONTHCARD 月卡 → ShowMonthTip（需 MonthcardData）
	itemTypeGiftBox       = 55 // GIFTBOX 礼包盒 → ShowBoxTip
	itemTypeDailyBox      = 59 // EVERYDAYBOX 每日箱 → ShowBoxTip
	itemTypeGroupBoxGift  = 69 // GROUPBOXGIFT 组合礼包 → 需 GoodsData.relateItem
	itemTypePushGift      = 73 // PUSHGIFT 推送礼包（GoodsData 无此类商品）
	itemTypeRandomGift    = 77 // PROBABILITYBOX 概率箱 → ShowBoxTip
	itemTypeSmallMoCard   = 78 // SMALLMOCARD 小月卡 → UIGIftPack
	itemTypeSelfChoose    = 79 // SELFCHPOOSEBOX 自选礼包 → UISelfChoose
	itemTypeSPFragment    = 83 // SP 战姬碎片货币（1501..1507，用于 63000018 SP 碎片商店）
)

const (
	goodsPrefixDivisor        int32 = 1000
	regressionGoodsPrefix     int32 = 91600
	furnitureCanonicalStoreID int32 = 63000013
)

// isHomeFurnitureStore 报告 storeID 是否为母舰补给（StoreData.type==2, BigType==8）家具三店之一。
//
// 原版客户端 HomeDataManager.SetStoreId()（HomeDataManager.lua:1390-1421）通过
// pairs(StoreData_Xls.xls) 取首个 type==2 商店并直接对 StoreDataManager.getGoodList(m_storeid)
// 取 #；真机 APK libtolua.so（LuaJIT 2.1.0-beta3，确定性 lj_str_indep_hash）下
// 63000014（槽 6）与 63000015（槽 16）均先于 63000013（槽 60）被遍历到，
// 且 UIStoreCtrl.lua:1269 严格只展示 type==1 商店，三家 type==2 商店仅由 UIHomeStore 消费。
func isHomeFurnitureStore(storeID int32) bool {
	return storeID == 63000013 || storeID == 63000014 || storeID == 63000015
}

// purchaseLedgerStoreID 返回购买限购计数归账使用的规范商店 ID。
// 母舰家具三店（63000013/63000014/63000015）共享同一套 91116 家具套装货架，
// 统一归账至 63000013，防止跨别名重复购买并兼容既有 63000013 存档记录；
// 3002 回包仍原样回显客户端请求的 storeId，满足 BuyFurntureSucessCallBack 的 storeid == m_storeid 校验。
func purchaseLedgerStoreID(storeID int32) int32 {
	if isHomeFurnitureStore(storeID) {
		return furnitureCanonicalStoreID
	}
	return storeID
}

// storeGoodsPrefix 把每家按配表开店的商店唯一绑定到 GoodsData_Xls 的 5 位号段（id/1000）。
//
// 原版客户端配表 GoodsData_Xls 按号段与商店一一对应；唯一例外是 63000021/63000022
// 共用 91801xxx 通行证号段，二者通过 StoreData.CostID（1703 vs 1702）天然互斥拆分。
// 64003002（月卡礼包商店-限购礼包/日常礼包，UEType=4）按用户明确批准同时绑定
// 91252xxx（原版日常/周常/等级礼包）与 91254xxx（2026-11-30 新增的日常/周常资源循环包）。
// 64003003（月卡礼包商店-常驻礼包，UEType=4，costId={1002,1073}）由 ItemshowData(1073).jumpParam=[64003003]
// 显式指向，绑定 91253xxx（91253001..91253004 战装采购补充箱）。
// 其余 63000011（隐藏店）、63002002、63003001 在原表均无独立商品集合，保持 shelfSourceNone。
// 家具三店（63000013/63000014/63000015，均为 type=2 / BigType=8 / costId={1001,1002}）共享 91116
// 家具套装货架，满足原版客户端 HomeDataManager.SetStoreId() 对 pairs(StoreData_Xls.xls) 首个 type=2 的依赖。
var storeGoodsPrefix = map[int32][]int32{
	63000001: {91108},        // 常规商店（{1001,1002}）
	63001002: {91107},        // 固定商城-金币购买（{1002} 买 1001）
	63004001: {91900},        // 随机商店（{1001} 买 43xxxxxx 装备解析箱）
	63000004: {91109},        // 碎片商店-三星狗牌（{1071}）
	63000005: {91110},        // 碎片商店-四星狗牌（{1022}）
	63000006: {91111},        // 碎片商店-五星狗牌（{1024}）
	63000007: {91114},        // 竞技场-常驻兑换（{1025,1077}）
	63000008: {91115},        // 竞技场-赛季兑换（{1025,1079}，UEType=5）
	63000009: {91122},        // 竞技场-专武兑换（{1025,1500,1002}）
	63000025: {91123},        // 竞技场-RTA 兑换（{1807}）
	63000010: {91119},        // 服装商店（{1002,1073}）
	63000013: {91116},        // 家具商店-套装（{1001,1002}，对应 FurnituresuitsData_Xls）
	63000014: {91116},        // 家具商店-寝具（与 63000013 共享 91116 家具套装货架；LuaJIT 2.1-beta3 pairs 首命中）
	63000015: {91116},        // 家具商店-地板/墙壁（与 63000013 共享 91116 家具套装货架）
	63000018: {91700},        // SP 商店（{1505,1506,1507}）
	63000020: {91702},        // 深研补给（{1601}）
	63000021: {91801},        // 舰队计划/通行证商店 1（{1703}）
	63000022: {91801},        // 舰队计划/通行证商店 2（{1702}）
	63000023: {91703},        // 猫球商店（{1607,1002}）
	63000024: {91704},        // 远途试炼商店（{1806}）
	63000101: {91411},        // 动员令商店（{1997}）
	64003002: {91252, 91254}, // 月卡礼包商店-日常礼包（30 个原版 91252 + 6 个新增 91254）
	64003003: {91253},        // 月卡礼包商店-常驻礼包/战装礼包（{1002,1073}，91253001..91253004）
	65000001: {91120},        // 异化航点商店（{1072}，含 91120013 置顶）
	68000001: {91400},        // 同盟商店-道具（{1074,1078}）
	68000002: {91401},        // 同盟商店-增益（{1074}，13001..13003）
	68000003: {91402},        // 同盟商店-公会战（{1080}）
	69000001: {91500},        // 活动商店（{1076}）
}

// giftHotExcludedGoods 是 91251 号段中与 91252 日常页签跨页重复的商品行。
// 排除后 64003001 的 91251 礼包恰好 167 个，与 P2 定价清单一一对应。
var giftHotExcludedGoods = map[int32]bool{
	91251011: true, // itemId 93001002，与免费 91252013 重复（本行 1001:300）
	91251013: true, // itemId 93001001，与免费 91252012 重复（本行 1001:300）
	91251155: true, // itemId 93000078，与同价 91252033 重复
}

// storeShelfNowUnix 返回当前 Unix 秒，供 63000010 战装商店售卖时间窗过滤使用（单测可注入）。
var storeShelfNowUnix = func() int64 {
	return time.Now().Unix()
}

// SetStoreShelfNowUnixForTest 供单测注入商店货架时钟，返回恢复函数。
func SetStoreShelfNowUnixForTest(fn func() int64) func() {
	prev := storeShelfNowUnix
	if fn == nil {
		storeShelfNowUnix = func() int64 { return time.Now().Unix() }
	} else {
		storeShelfNowUnix = fn
	}
	return func() {
		storeShelfNowUnix = prev
	}
}

func goodsPrefixOf(goodsID int32) int32 {
	if goodsID <= 0 {
		return 0
	}
	return goodsID / goodsPrefixDivisor
}

// shelfSourceKind 说明一家店的货源是怎么定出来的。
type shelfSourceKind int

const (
	shelfSourceNone          shelfSourceKind = iota // 配表无法证明货源 ⇒ 不开店（3005 整体缺席）
	shelfSourceCurrency                             // 号段 + StoreData.CostID 币种绑定
	shelfSourceEventPass                            // EventpassData.passGoodsId / extraMoney
	shelfSourceRegression                           // 回归活动店 67000001（91600xxx）
	shelfSourceMonthCard                            // MonthcardData_Xls 显式关联 storeId/goodsId + 91251 官方礼包
	shelfSourceGiftCatalogue                        // 礼包目录店：91252/91254 号段 + Itemshow.type==55
)

// shelfSourceOf 给出某家店的货源判定方式。
func shelfSourceOf(storeCfg *config.StoreConfig) shelfSourceKind {
	switch storeCfg.ID {
	case 66000001:
		return shelfSourceEventPass
	case 67000001:
		return shelfSourceRegression
	case 64003001:
		return shelfSourceMonthCard
	case 64003002:
		return shelfSourceGiftCatalogue
	case 63002002, 63003001, // 人民币 / 体力直购
		63000011: // 隐藏服装店（isShow=0；91121xxx 头像为 1001 币且不交 {1002,1073}）
		return shelfSourceNone
	}
	if storeCfg.ID == 63000021 || storeCfg.ID == 63000022 {
		// 舰队计划（通行证）商店（t2 根因修复，2026-11-07）：UEType=6 格子在客户端
		// SetCellClick 确无点击分支（纯展示，点了不响应），但 UINewPassportCtrl.InitData
		// 对 StoreDataManager.getGoodList(store) 直接取 # —— 3005 整表缺席该店时
		// getGoodList 返回 nil，舰队计划界面随即崩溃黑屏（14:04:46.874 LuaException:
		// attempt to get length of local 'tempgoodlist'，中央黑屏 + 奖励格停留占位）。
		// 原版语义即「舰队计划开启时 3005 必须下发有效非空的这两家店」。
		// 货源 = 91801xxx 中各自专属币种（63000021=1703、63000022=1702）定价的配表商品。
		// 售卖窗为 2023 年停服前原始配置：客户端展示过滤只查 sellStartTime<=now
		//（起点已过即显示，不查 endTime），原样下发即可正常渲染，无需改窗。
		if len(storeCfg.CostID) == 0 {
			return shelfSourceNone
		}
		return shelfSourceCurrency
	}
	if _, ok := storeGoodsPrefix[storeCfg.ID]; !ok {
		return shelfSourceNone
	}
	if !storeUEClickKnown(storeCfg.UEType) {
		return shelfSourceNone
	}
	return shelfSourceCurrency
}

// storeUEClickKnown 报告客户端 SetCellClick 是否处理该 UEType。
func storeUEClickKnown(ue int32) bool {
	switch ue {
	case 1, 2, 3, 4, 5: // NORMAL / HAVELIVE2D / CLOTHES / MONTH / TWOCOST
		return true
	}
	return false
}

// intersectsCurrency 报告两组币种是否有交集。
func intersectsCurrency(a, b []int32) bool {
	for _, x := range a {
		if containsInt(b, x) {
			return true
		}
	}
	return false
}

// goodsPricedInSPFragment 判定商品是否以 SP 战姬碎片货币（ItemshowData.type == 83，1501..1507）定价。
func (h *StoreHandler) goodsPricedInSPFragment(g *config.GoodsConfig) bool {
	if h == nil || h.cfg == nil || g == nil || len(g.CostID) == 0 {
		return false
	}
	for _, cid := range g.CostID {
		if show, ok := h.cfg.GetItemShow(cid); ok && show != nil && show.Type == itemTypeSPFragment {
			return true
		}
	}
	return false
}

// fashionGoodsInSellWindow 判定 63000010 战装商品当前是否已开售。
// 按用户明确授权（2026-11-23）：开放已过开售时间的历史限时战装（如 91119041/91119011/91119012），
// 同时仍拦截尚未到开售时间的未来占位项（如 2030 年的 91119015），并交由 dedupFashionGoodsByItemID
// 确保有常驻行的同皮肤优先取常驻行、绝不重复上架。
func fashionGoodsInSellWindow(g *config.GoodsConfig, nowUnix int64) bool {
	if g == nil {
		return false
	}
	if g.SellStartTime > 0 && nowUnix < g.SellStartTime {
		return false
	}
	return true
}

// fashionGoodsPriority 为同 itemId 去重排序：常驻(2) > 当前未过期(1) > 历史限时(0)。
func fashionGoodsPriority(g *config.GoodsConfig, nowUnix int64) int {
	if g.SellEndTime == 0 {
		return 2
	}
	if g.SellEndTime >= nowUnix {
		return 1
	}
	return 0
}

// dedupFashionGoodsByItemID 对 63000010 候选商品按 itemId 去重：
// 同皮肤仅保留一条记录，优先级：常驻（sellEndTime==0）> 当前未过期 > 历史限时（同为历史限时取最新 sellEndTime），
// 同优先级下保留 AllGoods 序（sort/id 较小者），并保持保留行在 AllGoods 中的原有相对顺序。
func dedupFashionGoodsByItemID(goods []*config.GoodsConfig, nowUnix int64) []*config.GoodsConfig {
	if len(goods) <= 1 {
		return goods
	}
	chosen := make(map[int32]*config.GoodsConfig, len(goods))
	for _, g := range goods {
		if g == nil || g.ItemID <= 0 {
			continue
		}
		prev, exists := chosen[g.ItemID]
		if !exists {
			chosen[g.ItemID] = g
			continue
		}
		prevPrio := fashionGoodsPriority(prev, nowUnix)
		curPrio := fashionGoodsPriority(g, nowUnix)
		if curPrio > prevPrio || (curPrio == prevPrio && curPrio == 0 && g.SellEndTime > prev.SellEndTime) {
			chosen[g.ItemID] = g
		}
	}
	out := make([]*config.GoodsConfig, 0, len(chosen))
	for _, g := range goods {
		if g != nil && chosen[g.ItemID] == g {
			out = append(out, g)
		}
	}
	return out
}

// storeShelfPool 重建某家店的货架候选池（顺序 = AllGoods 的 sort,id 升序）。
func (h *StoreHandler) storeShelfPool(storeCfg *config.StoreConfig) []*config.GoodsConfig {
	kind := shelfSourceOf(storeCfg)
	if kind == shelfSourceNone {
		log.Printf("[STORE] 空货架：store=%d UEType=%d 无配表可证的货源（%s）",
			storeCfg.ID, storeCfg.UEType, shelfSourceKindName(kind))
		return nil
	}
	var passGoods map[int32]bool
	if kind == shelfSourceEventPass {
		passGoods = h.eventPassGoodsSet()
	}
	var fleetSupplyCurrencyID int32
	if storeCfg.ID == config.FleetPlanStoreIDLimited {
		fleetSupplyCurrencyID = h.cfg.ResolveFleetSupplyAt(storeShelfNowUnix()).CurrencyID
	}
	isFashionStore := storeCfg.ID == 63000010
	isGiftHotStore := storeCfg.ID == 64003001
	var nowUnix int64
	if isFashionStore || isGiftHotStore {
		nowUnix = storeShelfNowUnix()
	}

	picked := make([]*config.GoodsConfig, 0, shelfMaxSize)
	for _, g := range h.cfg.AllGoods() {
		if g == nil {
			continue
		}
		if !h.shelfItemBelongs(storeCfg, kind, passGoods, fleetSupplyCurrencyID, g) {
			continue
		}
		if isFashionStore && !fashionGoodsInSellWindow(g, nowUnix) {
			continue
		}
		if !h.shelfItemClickSafeForStore(storeCfg, g) {
			continue
		}
		picked = append(picked, g)
	}
	if isFashionStore {
		picked = dedupFashionGoodsByItemID(picked, nowUnix)
	}
	if isGiftHotStore {
		// 64003001：91251 活动礼包按 itemId 去重（283 个候选行 → 167 个唯一礼包），
		// 保证客户端不出现同图标同名的重复卡，也让 3002 归属校验只认唯一行。
		picked = dedupGiftGoodsByItemID(picked, nowUnix)
	}
	if len(picked) == 0 {
		log.Printf("[STORE] 空货架：store=%d UEType=%d 货源命中 0 件（点击路径过滤后），本店不下发",
			storeCfg.ID, storeCfg.UEType)
	}
	return picked
}

// giftGoodsPriority 为 64003001 的 91251 礼包去重排序：
// 常驻（sellEndTime==0）> 当前在售窗口 > 已过期活动行。
func giftGoodsPriority(g *config.GoodsConfig, nowUnix int64) int {
	if g.SellEndTime == 0 {
		return 2
	}
	if g.SellEndTime >= nowUnix {
		return 1
	}
	return 0
}

// giftGoodsUnitPrice 取商品第一档价格，用于同 itemId 去重时的低价优先比较。
func giftGoodsUnitPrice(g *config.GoodsConfig) int32 {
	if g == nil || len(g.CostAmount) == 0 {
		return 0
	}
	return g.CostAmount[0]
}

// dedupGiftGoodsByItemID 对 64003001 的 91251 礼包候选池按 itemId 去重。
//
// 优先级（与 2026-11-30 全量礼包调研报告 §1.6 一致）：
//  1. 常驻行（sellEndTime==0）；
//  2. 当前仍在售窗口（sellEndTime>=now）；
//  3. 同优先级下低价优先；
//  4. 同价时售卖结束时间更新者优先；
//  5. 最后按 goods id 升序，保证确定性。
//
// 保留行在原 AllGoods 顺序中的相对位置不变。
func dedupGiftGoodsByItemID(goods []*config.GoodsConfig, nowUnix int64) []*config.GoodsConfig {
	if len(goods) <= 1 {
		return goods
	}
	chosen := make(map[int32]*config.GoodsConfig, len(goods))
	for _, g := range goods {
		if g == nil || g.ItemID <= 0 {
			continue
		}
		prev, exists := chosen[g.ItemID]
		if !exists {
			chosen[g.ItemID] = g
			continue
		}
		prevPrio := giftGoodsPriority(prev, nowUnix)
		curPrio := giftGoodsPriority(g, nowUnix)
		better := false
		switch {
		case curPrio > prevPrio:
			better = true
		case curPrio < prevPrio:
			better = false
		case giftGoodsUnitPrice(g) < giftGoodsUnitPrice(prev):
			better = true
		case giftGoodsUnitPrice(g) > giftGoodsUnitPrice(prev):
			better = false
		case g.SellEndTime > prev.SellEndTime:
			better = true
		case g.SellEndTime < prev.SellEndTime:
			better = false
		case g.ID < prev.ID:
			better = true
		}
		if better {
			chosen[g.ItemID] = g
		}
	}
	out := make([]*config.GoodsConfig, 0, len(chosen))
	for _, g := range goods {
		if g != nil && chosen[g.ItemID] == g {
			out = append(out, g)
		}
	}
	return out
}

// shelfItemBelongs 判断一件商品是否属于该店的货源。
func (h *StoreHandler) shelfItemBelongs(storeCfg *config.StoreConfig, kind shelfSourceKind,
	passGoods map[int32]bool, fleetSupplyCurrencyID int32, g *config.GoodsConfig) bool {
	switch kind {
	case shelfSourceEventPass:
		return passGoods[g.ID]
	case shelfSourceMonthCard:
		if mc, ok := config.GetMonthCardByGoodsID(g.ID); ok && mc != nil && mc.StoreID == storeCfg.ID {
			return true
		}
		// 64003001 追加 91251 官方礼包（type=55）。79/59/74/缺 Itemshow 行一律
		// 在类型校验和 shelfItemClickSafe 的奖励链校验处 fail-closed。
		if storeCfg.ID != 64003001 || goodsPrefixOf(g.ID) != 91251 || giftHotExcludedGoods[g.ID] {
			return false
		}
		show, ok := h.cfg.GetItemShow(g.ItemID)
		return ok && show != nil && show.Type == itemTypeGiftBox
	case shelfSourceGiftCatalogue:
		if !containsInt(storeGoodsPrefix[storeCfg.ID], goodsPrefixOf(g.ID)) {
			return false
		}
		// 严格只放 type=55：硬排除 91252009/91252010（type=69，客户端
		// UIStoreCtrl.lua:3449 无条件读 relateItem[1] 必崩）与 91252032（type=77）。
		show, ok := h.cfg.GetItemShow(g.ItemID)
		return ok && show != nil && show.Type == itemTypeGiftBox
	case shelfSourceRegression:
		// 回归活动店（67000001）：由 UIBackActivityCtrl 消费，对应 GoodsData 91600xxx（60011001..60011004）。
		return goodsPrefixOf(g.ID) == regressionGoodsPrefix
	case shelfSourceCurrency:
		wantPrefixes, ok := storeGoodsPrefix[storeCfg.ID]
		if !ok || !containsInt(wantPrefixes, goodsPrefixOf(g.ID)) {
			return false
		}
		// 币种必须与本店 CostID 有交集，否则这件商品在本店无法定价或会触发错币种扣款：
		// 例：63000018（SP 碎片商店）客户端 UIStoreCtrl.SetCurrencyList 仅渲染 3 个顶栏货币格，
		// 故 StoreData[63000018].costId 只列了最新 3 种碎片 {1505,1506,1507}，而原版 7 位 SP 战姬
		// （91700001..91700007，对应 ArmorgirlData.spAG==1 与碎片 1501..1507，均具备完整阶梯价）
		// 各自按商品自身的 costId/stagId 扣对应 SP 碎片（Itemshow.type==83），不应被顶栏 3 格截断；
		// 63000021 限时补给按当前生效限时补给期（ResolveFleetSupplyAt：默认跟随当前舰队计划实际奖励货币，
		// 或由 GM 独立指定 1703..1710）动态过滤，不再写死 StoreData 初版静态 CostID=[1703]；
		// 63000022 常规补给继续使用 {1702}；
		// 63000001 靠 {1001,1002} 排除 1020/1609/1611 换票项；
		// 63000020 靠 {1601} 排除 91702001(cost=1002)；63000010 靠 {1002,1073} 排除 1001 项。
		if storeCfg.ID == 63000018 {
			if !h.goodsPricedInSPFragment(g) {
				return false
			}
		} else if storeCfg.ID == config.FleetPlanStoreIDLimited {
			if fleetSupplyCurrencyID > 0 {
				if !containsInt(g.CostID, fleetSupplyCurrencyID) {
					return false
				}
			} else if !intersectsCurrency(storeCfg.CostID, g.CostID) {
				return false
			}
		} else if !intersectsCurrency(storeCfg.CostID, g.CostID) {
			return false
		}
		if isHomeFurnitureStore(storeCfg.ID) {
			// 家具商店（63000013/63000014/63000015）：itemId 必须真实命中 FurnituresuitsData_Xls。
			suit, sok := h.cfg.GetFurnitureSuit(g.ItemID)
			return sok && suit != nil
		}
		return true
	}
	return false
}

// shelfItemClickSafeForStore 在通用 UEType 点击安全过滤之上，处理独立界面消费的商店例外。
func (h *StoreHandler) shelfItemClickSafeForStore(storeCfg *config.StoreConfig, g *config.GoodsConfig) bool {
	if storeCfg != nil && storeCfg.ID == 67000001 {
		show, ok := h.cfg.GetItemShow(g.ItemID)
		if !ok || show == nil {
			return false
		}
		// 67000001 在 UIBackActivityCtrl.OnBuyBtn 中以 type=11 打开 UITipStoreCtrl.ShowBoxTip，
		// 通过 ItemlistData_Xls[itemId].rewards 展示 60011001..60011004（type=55 礼包盒），不走 UIStoreCtrl。
		return show.Type == itemTypeGiftBox || h.shelfItemClickSafe(storeCfg.UEType, g)
	}
	return h.shelfItemClickSafe(storeCfg.UEType, g)
}

// shelfItemClickSafe 判断该商品在**这家店的点击路径**上是否安全。
//
// 依据见文件头第二节：客户端分支按 UEType 二选一，两条分支能消费的
// ItemshowData.type 集合完全不同；服务端只能按集合做 fail-closed 过滤。
func (h *StoreHandler) shelfItemClickSafe(ue int32, g *config.GoodsConfig) bool {
	show, ok := h.cfg.GetItemShow(g.ItemID)
	if !ok || show == nil {
		// UITipStoreCtrl:107 取 Itemshow 后 :111 直接点 .type ⇒ 缺行必空指针。
		return false
	}
	switch ue {
	case 3, 4: // SetGiftCellClick：openType 42/54/78/79/else 11
		switch show.Type {
		case itemTypeClothes, itemTypeSmallMoCard, itemTypeSelfChoose:
			return true
		case itemTypeMonthCard:
			_, ok := config.GetMonthCardData(g.ItemID)
			return ok
		case itemTypeGiftBox:
			// UEType=4（月卡/常驻礼包店，如 64003003）仅放行在 ItemlistData + RewardpoolData
			// 验明内容完整且可交付的 type=55 礼包盒（如 93000015..93000017）；缺内容礼包保持 fail-closed。
			if ue == 4 {
				return h.giftBoxRewardChainComplete(g.ItemID)
			}
		}
		return false
	case 1, 2, 5: // SetNormalCellClick：openType 2 / 3
		switch show.Type {
		case itemTypeEquip:
			_, hasEquip := h.cfg.GetEquip(g.ItemID)
			return hasEquip
		case itemTypeClothes, itemTypeMonthCard, itemTypeGiftBox, itemTypeDailyBox,
			itemTypeGroupBoxGift, itemTypePushGift, itemTypeRandomGift,
			itemTypeSmallMoCard, itemTypeSelfChoose:
			return false
		}
		return true
	case 6: // 舰队计划商店（63000021/22）：格子纯展示、无点击分支（t2），
		// 不存在 Tip 面板崩溃面；InitData 渲染只需货架非空 + 每件有 Itemshow 行
		//（函数开头已 fail-closed，缺行返回 false）。全 type 安全。
		return true
	}
	return false
}

// shelfStaplePermits 是必须常驻货架的招募/炼金许可 itemId。
//
// 依据：CardpoolData_Xls 的 ticket 列取值 1018（常规招募）、1020（特殊招募）、
// 1610（核心重塑），以及炼金券 1061（GoodsData 91108916/91108917，type=31）。
// 这些券的购买入口在客户端招募/炼金界面，直接拿货架上的 goodid 下单。
var shelfStaplePermits = map[int32]bool{1018: true, 1020: true, 1061: true, 1610: true}

// shelfStaples 把候选池拆成「永久保底」与「可轮转」两部分。
//
// 永久保底 = 常驻不限购（Times < 0，perMax < 0）的任用许可（ItemshowData.type=31）。
// 依据：客户端招募界面（UIDrawCardCtrl）是直接拿 63000001 货架上的 goodid 买券的，
// 券不在货架上时 SendMsgBuyGoods 会在发包前本地拦截（t15/t17 档案，
// docs/agent_cache/module_notes/t15_recruit_store_bag_root_cause.md）；而常规商店的
// 合格池有 229 件、货架只展示 shelfMaxSize 格，纯轮转必然在某些刷新次数下把券挤出去，
// 玩家就会看到「招募界面点购买没反应」。
//
// 保底只对常驻券生效：限购券（times>=1，如 91110008）属于活动/兑换货，仍然轮转。
//
// 保底名单必须收窄到招募/炼金界面真正直接下单的那几张券：若把所有
// type=31 的常驻券（含 1901~1915 各池专属券）都算保底，件数就 ≥48，
// 会把 shelfMaxSize 全部占满、rest 轮转为空，免费/付费刷新都看不到货架变化。
// shelfPinned 把 shelfPinnedGoods 指名的商品从候选池里摘出来，保证它们永远进入货架。
//
// 被摘出的商品不再参与后续轮转（否则同一件商品可能出现两次），其余顺序不变。
// 指名商品若不在候选池（配表缺失/被 fail-closed 过滤掉）则静默跳过 —— 不合成假商品。
func (h *StoreHandler) shelfPinned(storeID int32, pool []*config.GoodsConfig) (pinned, rest []*config.GoodsConfig) {
	want := shelfPinnedGoods[storeID]
	if len(want) == 0 {
		return nil, pool
	}
	for _, g := range pool {
		if g == nil {
			continue
		}
		if want[g.ID] {
			pinned = append(pinned, g)
			continue
		}
		rest = append(rest, g)
	}
	return pinned, rest
}

func (h *StoreHandler) shelfStaples(storeID int32, pool []*config.GoodsConfig) (staples, rest []*config.GoodsConfig) {
	if storeID != 63000001 {
		return nil, pool
	}
	for _, g := range pool {
		if g == nil {
			continue
		}
		if !shelfStaplePermits[g.ItemID] {
			rest = append(rest, g)
			continue
		}
		show, ok := h.cfg.GetItemShow(g.ItemID)
		if ok && show != nil && show.Type == itemTypeRecruitPermit && g.Times < 0 && g.PerMax < 0 {
			staples = append(staples, g)
			continue
		}
		rest = append(rest, g)
	}
	return staples, rest
}

// shelfPinnedGoods 是「客户端按 (storeId, goodId) 硬编码查找、必须常驻货架」的商品。
//
// 与 shelfStaples 的区别：staples 是 spec 驱动的招募券保底（按 itemId 类别判定），
// 这里是被客户端配表**指名**的商品 —— 客户端不遍历货架点击，而是拿一个写死的
// goodId 去货架上找 buyNum，找不到就 nil 索引/算术崩溃，玩家看到的是「点了没反应」。
//
// 证据（铁律 4 完整边界 + 全配表扫描，见 docs/task_evidence/t8_root_cause_20261105.md）：
//
//  1. 63000001 / 91108005「体力兑换」
//     work/device_lua_all/UIResourceChangeCtrl.lua:212-253 Glod 逐字：
//     phyitem = PhysicalconversionData_Xls.GetExcelData(2)  →  storeId=63000001, GoodId=91108005
//     goodData = StoreDataManager.getGoodList(phyitem.storeId)
//     for i=1,#goodData do if goodData[i].id == phyitem.GoodId then bugtime = goodData[i].buyNum end end
//     settime = GoodsData_Xls.GetExcelData(phyitem.GoodId).times   -- 20（≠ -1）
//     remaintime = settime - bugtime   -- :230 bugtime 为 nil 时抛算术异常
//     PhysicalconversionData_Xls 只有 2 行，第 2 行是唯一同时含 storeId 与 GoodId 的行。
//     该商品 sort=11，常规商店候选池 229 件，位于 48 格窗口之外 ⇒ 曾被挤出。
//
//  2. 65000001 / 91120013「异化航点周 BOSS 钻石」
//     work/device_lua_all/UIWeekBossCtrl.lua:113-133：
//     GoddsIds = SystemconfigData_Xls.GetExcelData(99900174).data2  -- {91120013
//     AllGodds = StoreDataManager.getGoodList(65000001)
//     再按 id 匹配统计已购数。当前该店池 16 件 < 48，未溢出（防御性固定，防后续扩池回归）。
//
// 只固定「有配表指名」的商品，不做通配：把大批商品都固定会占满 shelfMaxSize，
// 使 rest 轮转为空、刷新看不到货架变化（与 shelfStaples 注释同一教训）。
var shelfPinnedGoods = map[int32]map[int32]bool{
	63000001: {91108005: true}, // 体力兑换（PhysicalconversionData_Xls id=2）
	65000001: {91120013: true}, // 异化航点周 BOSS 钻石（SystemconfigData_Xls 99900174.data2）
}

// giftBoxRewardChainComplete 校验 type=55 礼包盒在 ItemlistData + RewardpoolData 中
// 是否具备完整的奖励池与至少一条可交付奖励行（UITipStoreCtrl.ShowBoxTip 安全兜底 + 3002 自动展开前提）。
func (h *StoreHandler) giftBoxRewardChainComplete(itemID int32) bool {
	if h == nil || h.cfg == nil || itemID <= 0 {
		return false
	}
	itemList, ok := h.cfg.GetItemList(itemID)
	if !ok || itemList == nil || len(itemList.Rewards) == 0 {
		return false
	}
	for _, poolID := range []int32(itemList.Rewards) {
		if poolID <= 0 {
			return false
		}
		rows := h.cfg.RewardPoolRows(poolID)
		if len(rows) == 0 {
			return false
		}
		validRow := false
		for _, row := range rows {
			if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
				continue
			}
			if h.store != nil && !h.store.IsDeliverableRewardID(row.RewardID, h.cfg) {
				return false
			}
			validRow = true
		}
		if !validRow {
			return false
		}
	}
	return true
}

// shelfItemBelongsToStore 供 3002 校验「这件商品确实摆在请求的这家店」。
func (h *StoreHandler) shelfItemBelongsToStore(storeCfg *config.StoreConfig, goods *config.GoodsConfig) bool {
	kind := shelfSourceOf(storeCfg)
	if kind == shelfSourceNone {
		return false
	}
	var passGoods map[int32]bool
	if kind == shelfSourceEventPass {
		passGoods = h.eventPassGoodsSet()
	}
	var fleetSupplyCurrencyID int32
	if storeCfg.ID == config.FleetPlanStoreIDLimited {
		fleetSupplyCurrencyID = h.cfg.ResolveFleetSupplyAt(storeShelfNowUnix()).CurrencyID
	}
	if !h.shelfItemBelongs(storeCfg, kind, passGoods, fleetSupplyCurrencyID, goods) {
		return false
	}
	if !h.shelfItemClickSafeForStore(storeCfg, goods) {
		return false
	}
	switch storeCfg.ID {
	case 63000010:
		// 63000010 实施时间窗过滤与同皮 itemId 去重，3002 必须与 3005/3001 在售池完全同源。
		for _, active := range h.storeShelfPool(storeCfg) {
			if active != nil && active.ID == goods.ID {
				return true
			}
		}
		return false
	case 64003001, 64003002:
		// 礼包店同样必须命中当前货架池：64003001 去重后只认 167 个唯一行，
		// 玩家不能伪造 3002 购买 91251011/91251013/91251155 等未上架重复行；
		// 64003002 只认 91252/91254 中通过 type=55 与奖励链校验的 36 行。
		for _, active := range h.storeShelfPool(storeCfg) {
			if active != nil && active.ID == goods.ID {
				return true
			}
		}
		return false
	}
	return true
}

// eventPassGoodsSet 返回通行证商店（66000001）的显式商品 id 集合：
// 同时包含旧通行证 EventpassData_Xls（91260001..91260003）与
// 新版舰队计划 BattlepassnewgroupData_Xls / BattlepassnewData_Xls（91260011..91260016）。
// UINewPassportRewardCtrl.lua:115-124 依赖在 StoreDataManager.getGoodList(66000001) 中
// 精确匹配 basicGoodsId / advanceGoodsId / extraGoodsId，缺席会导致 tempgooddata 为 nil 崩溃卡死。
func (h *StoreHandler) eventPassGoodsSet() map[int32]bool {
	passes := h.cfg.AllEventPasses()
	newGroups := h.cfg.BattlePassNewGroupIDs()
	out := make(map[int32]bool, len(passes)*2+len(newGroups)*3)
	for _, p := range passes {
		if p == nil {
			continue
		}
		if p.PassGoodsID > 0 {
			out[p.PassGoodsID] = true
		}
		if p.ExtraMoney > 0 {
			out[p.ExtraMoney] = true
		}
	}
	for _, gid := range newGroups {
		g, ok := h.cfg.GetBattlePassNewGroup(gid)
		if ok && g != nil {
			if g.BasicGoodsID > 0 {
				out[g.BasicGoodsID] = true
			}
			if g.AdvanceGoodsID > 0 {
				out[g.AdvanceGoodsID] = true
			}
			if g.ExtraGoodsID > 0 {
				out[g.ExtraGoodsID] = true
			}
		}
		for _, pid := range h.cfg.BattlePassNewIDsForGroup(gid) {
			p, pok := h.cfg.GetBattlePassNew(pid)
			if !pok || p == nil {
				continue
			}
			if p.PassGoodsID > 0 {
				out[p.PassGoodsID] = true
			}
			if p.ExtraMoney > 0 {
				out[p.ExtraMoney] = true
			}
		}
	}
	return out
}

// shelfSourceKindName 仅用于日志。
func shelfSourceKindName(k shelfSourceKind) string {
	switch k {
	case shelfSourceCurrency:
		return "costId 币种绑定"
	case shelfSourceEventPass:
		return "EventpassData.passGoodsId 显式引用"
	case shelfSourceRegression:
		return "refreshType∋6 回归店"
	case shelfSourceMonthCard:
		return "MonthcardData_Xls 显式引用 + 91251 官方礼包"
	case shelfSourceGiftCatalogue:
		return "91252/91254 礼包目录（type=55）"
	}
	return "无"
}
