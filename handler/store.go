package handler

// 商店协议族：3001 StoreList / 3002 BuyGoods / 3003 StoreRefresh。
//
// 客户端事实（铁律6 完整边界精读，见
// docs/agent_cache/module_notes/store_pipeline.md）：
//   - 开界面链路 UIStoreCtrl.Refresh(:2446) → UIStoreCtrl.SendStoreList()
//     (:7049-7057) 发 3001，回调 DataManager.OnMianStoreList_S2CCallBack
//     (DataManager.lua:1593-1601) 只做 StoreDataManager.SetSingleData(msg.store)。
//   - StoreDataManager.getGoodList(store)（StoreDataManager.lua:422-424）是
//     `return goodlists[store]`，**纯返回零过滤** ⇒ 客户端「服务端给什么就摆什么」，
//     货架成员完全是服务端职责。
//   - StoreDataManager.SetSingleData(:98-166) 对每条 goods 做
//     `goodsList[i].position = goodsList[i].position + 1` ⇒ 服务端 position 必须 0 基。
//   - 3002 回调 DataManager.OnBuyGoodsCallBack(:1623-1638) 会
//     `StoreDataManager.AddData(msg.storeId, msg.openGoodsList)`，而 AddData
//     (:170-218) 是**先清空再整表重建** ⇒ openGoodsList 必须是商店全量货架，
//     少发一条就少一件商品（旧实现完全不发，导致买完一次货架归空）。
//   - 三处发送点从不设置 currencyId ⇒ 服务端不得以缺 currencyId 拒单。

import (
	"log"
	"math"
	mathrand "math/rand"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/pb"
	"server/storage"
)

// 商店族错误码（与客户端错误表一致）。
const (
	errStoreGoodsUnavailable = int32(pb.ErrorEnum_ErrorEnum_ItemUnAvailable)       // 23001 商品不存在/不可购买
	errStoreNoCurrency       = int32(pb.ErrorEnum_ErrorEnum_InsufficientToConsume) // 1008 货币不足
	errStoreSys              = int32(pb.ErrorEnum_ErrorEnum_SysError)              // 1001 服务端异常
	errStoreBuyLimit         = int32(pb.ErrorEnum_ErrorEnum_BuyCountLimit)         // 17002 超出限购
)

// StoreDiagEnabled 控制 3001/3002 安全诊断日志开关（契约第六节：默认关闭，不记敏感头/Token，不改存档）。
var StoreDiagEnabled = false

// StoreDiagSink 测试或诊断收集器（为 nil 时使用 log.Printf）。
var StoreDiagSink func(tag string, fields map[string]interface{})

func recordStoreDiag(tag string, fields map[string]interface{}) {
	if !StoreDiagEnabled {
		return
	}
	if StoreDiagSink != nil {
		StoreDiagSink(tag, fields)
		return
	}
	log.Printf("[DIAG] %s: %+v", tag, fields)
}

// shelfMaxSize 是单家商店货架的商品数上限。
//
// ⚠️ 这是**服务端策略常量**，不是策划数值：配表里不存在逐店商品清单，
// 货架成员由 store_shelf_source.go 的货源规则（StoreData.CostID 币种绑定 /
// EventpassData 显式引用 / refreshType∋6 回归店）算出，再按客户端点击路径
// fail-closed 过滤。上限只用来避免把整张池一次塞进客户端格子列表。
//
// t5 时代是 24；B 方案把它提到 48，原因：常规商店 63000001 的基础货币池有
// 229 件，招募券 91108916 排在第 35 位，24 格会把它挤出货架，而客户端
// UIDrawCard 是直接拿货架上的 goodid 买券的（t15/t17 档案）。
const shelfMaxSize = 48

// shelfLimitForStore 返回某家商店的货架展示上限。
//
// 63000010 战装商店与 64003001/64003002/64003003 礼包商店在客户端均使用虚拟滚动网格
// （RecyclableGridLayoutGroup，UIStorePanel.lua:169 / UIStoreCtrl.lua:2642,2855,2943），
// 无 48 格硬上限；时间窗过滤/礼包去重后的全部有效商品须完整下发，其余商店继续保持
// shelfMaxSize=48。
func shelfLimitForStore(storeID int32, poolLen int) int {
	if giftCatalogueStore(storeID) && poolLen > 0 {
		return poolLen
	}
	if (storeID == 63000010 || storeID == 63000101) && poolLen > shelfMaxSize {
		return poolLen
	}
	return shelfMaxSize
}

// giftCatalogueStore 报告该店是否为「礼包采购」三页签之一。
//
// 这三家店（64003001 热销推荐 / 64003002 日常礼包 / 64003003 战装礼包）的货架顺序
// 必须稳定：礼包是收藏/限购型商品，轮转会让玩家误以为礼包周期性下架；同时它们的
// 池子可能超过 shelfMaxSize，必须由 shelfLimitForStore 放宽上限。
func giftCatalogueStore(storeID int32) bool {
	switch storeID {
	case 64003001, 64003002, 64003003:
		return true
	}
	return false
}

// StoreHandler 承载商店协议（3001 / 3002 / 3003）。
type StoreHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewStoreHandler 构造商店处理器。
func NewStoreHandler(s *storage.Store, cfg *config.ConfigManager) *StoreHandler {
	return &StoreHandler{store: s, cfg: cfg}
}

// shelfFor 生成某家商店的货架快照（含每条商品的已购次数）。
//
// 策略（确定性、可复现）：货架 = store_shelf_source.go 的货源规则算出的
// 候选池，按 sort,id 升序取窗口。t5 的「refreshType ∋ BigType」谓词已在 B
// 方案中废除（它把 180 件装备解析箱塞进月卡礼包店，点开就崩，见
// docs/agent_cache/module_notes/uitipstore_showboxtip.md）。
// 无货源/过滤后为空的商店 shelfFor 返回 nil —— 调用方不得把空货架下发客户端
// （pblua 对缺席 repeated 解出 nil，SetSingleData 的 #goodsList 会报错），而是：
// 3001/3003/3002 回 23001（三个客户端回调都有 errorCode 守卫），3005 缺席该店
// （页签只从服务端下发的 store[] 构建，无页签即无 3001 请求）。
// position = 货架下标（0 基，客户端会 +1）；buyNum = 存档累计购买次数。
func (h *StoreHandler) shelfFor(uid int32, storeCfg *config.StoreConfig, rotation int32) []*pb.Goods {
	return h.shelfForPool(uid, storeCfg, rotation, h.shelfPool(storeCfg))
}

func (h *StoreHandler) shelfForPool(uid int32, storeCfg *config.StoreConfig, rotation int32, pool []*config.GoodsConfig) []*pb.Goods {
	if len(pool) == 0 {
		return nil
	}
	// 轮转起点 = 已用刷新次数（dbTimes）对货架池取模。
	//
	// 这是「付费刷新必须真实重排货架」的落地方式（t57-F2）：同一次 dbTimes
	// 永远得到同一份货架（确定性，可跨进程复现），dbTimes 变化则起点移动，
	// 客户端可见商品集合/顺序变化。客户端 StoreDataManager.getGoodList 是
	// 纯 return（零过滤），所以货架内容完全由这里决定。
	// 常驻不限购的任用许可永远排在最前（不参与轮转）：客户端的招募界面
	// 直接拿货架上的 goodid 买券，券被轮转挤掉时购买按钮会静默失效。
	// 客户按 (storeId, goodId) 硬编码引用的商品必须先占位（shelfPinnedGoods），
	// 否则会被下面的 48 格窗口挤出，客户端 getGoodList 找不到就 nil 崩溃。
	limit := shelfLimitForStore(storeCfg.ID, len(pool))
	// 礼包采购三页签禁用轮转：货架顺序稳定（数据驱动的 3002 归属校验也以当前池为准）。
	if giftCatalogueStore(storeCfg.ID) {
		rotation = 0
	}
	pinned, rest := h.shelfPinned(storeCfg.ID, pool)
	staples, rest := h.shelfStaples(storeCfg.ID, rest)
	order := make([]*config.GoodsConfig, 0, limit)
	for _, g := range pinned {
		if len(order) >= limit {
			break
		}
		order = append(order, g)
	}
	for _, g := range staples {
		if len(order) >= limit {
			break
		}
		order = append(order, g)
	}
	if len(rest) > 0 {
		start := 0
		if rotation > 0 {
			step := int64(1)
			// 可手动刷新随机商店（如 63004001，180 件取 48 件）：
			// 旧实现每次刷新只平移 1 格（48 件中 47 件原封不动），改为整批步进切换
			// （pool >= 2*limit+1 时步长取 limit+1=49，与 180 互素，相邻两次刷新 0 重叠且遍历全部 180 起点；
			// 同日同 dbTimes 仍严格确定性一致）。
			if storeCfg.RefreshCost > 0 && len(rest) > limit {
				if len(rest) >= 2*limit+1 {
					step = int64(limit + 1)
				} else {
					step = int64(limit)
				}
			}
			start = int((int64(rotation) * step) % int64(len(rest)))
		}
		for i := 0; i < len(rest) && len(order) < limit; i++ {
			order = append(order, rest[(start+i)%len(rest)])
		}
	}
	out := make([]*pb.Goods, 0, len(order))
	for i, g := range order {
		out = append(out, h.goodsPb(uid, storeCfg.ID, g, int32(i)))
	}
	// 3013 SetGoods 的槽位覆盖（存档驱动）：把玩家指定位置的商品替换为
	// 奖励池里确有 GoodsData 定价依据的那件商品。见 store_ext.go
	// applySlotOverrides 的证据说明。
	return h.applySlotOverrides(uid, storeCfg, out)
}

// shelfPool 返回该店的货架候选池（顺序 = AllGoods 的 sort,id 升序）。
//
// 货源与安全过滤全部在 store_shelf_source.go：StoreData.CostID 币种绑定、
// EventpassData.passGoodsId 显式引用、回归店 refreshType∋6，再按 UEType 对应的
// 客户端点击分支做 fail-closed 过滤（礼包族不进 NORMAL 店、装备必须在
// EquiplistData 里，等等）。空池 ⇒ 该店不下发：3001/3003/3002 回 23001，
// 3005 整表缺席（缺席是客户端安全的，理由见 shelfFor 注释）。
func (h *StoreHandler) shelfSupported(storeCfg *config.StoreConfig) bool {
	return len(h.shelfPool(storeCfg)) > 0
}
func (h *StoreHandler) shelfPool(storeCfg *config.StoreConfig) []*config.GoodsConfig {
	return h.storeShelfPool(storeCfg)
}

// goodsPaymentID 返回商品应下发的 pb.Goods.PayMent：
// 仅当 MonthcardData_Xls 显式绑定了 paymentId 且属于当前商店时才返回 PaymentID；
// 其余按 GoodsData_Xls.costId 游戏内货币购买的商品必须严格为 0，
// 避免货币 ID（如 1001/1002/1025）与 PaymentData_Xls ID 碰撞导致客户端误判为人民币直购。
func (h *StoreHandler) goodsPaymentID(storeID int32, g *config.GoodsConfig) int32 {
	if g == nil {
		return 0
	}
	mc, ok := h.monthCardByGoodsID(g.ID)
	if !ok || mc == nil || mc.PaymentID <= 0 {
		return 0
	}
	if mc.StoreID > 0 && storeID > 0 && mc.StoreID != storeID {
		return 0
	}
	return mc.PaymentID
}

// equipGoodsGoldMinSpec 解析动员令等带 goldNumberMin 的装备商品的副词条条数与保底金词条数。
func (h *StoreHandler) equipGoodsGoldMinSpec(g *config.GoodsConfig) (entryNum, goldMin, star, suitID int32, ok bool) {
	if g == nil || g.GoldNumberMin <= 0 || h.cfg == nil {
		return 0, 0, 0, 0, false
	}
	def, found := h.cfg.GetEquip(g.ItemID)
	if !found || def == nil {
		return 0, 0, 0, 0, false
	}
	entryNum = int32(game.MaxSubAttrHardCap)
	if len(def.ExtraNum) > 0 && def.ExtraNum[0] > 0 {
		entryNum = def.ExtraNum[0]
	}
	if entryNum > int32(game.MaxSubAttrHardCap) {
		entryNum = int32(game.MaxSubAttrHardCap)
	}
	goldMin = g.GoldNumberMin
	if goldMin > entryNum {
		entryNum = goldMin
	}
	if len(def.SuitID) == 1 {
		suitID = def.SuitID[0]
	}
	return entryNum, goldMin, def.Star, suitID, true
}

// goodsPb 把一件商品配置 + 存档购买次数组装成客户端 GOODS。
func (h *StoreHandler) goodsPb(uid, storeID int32, g *config.GoodsConfig, position int32) *pb.Goods {
	payment := h.goodsPaymentID(storeID, g)
	// t8：BuyNum 必须与「下单判定」同口径（当前周期内已购次数）。
	// 客户端 UIStoreCtrl.lua:3507-3515 / :3173-3181 用 times - buyNum <= 0
	// 直接把格子判成不可点，若这里下发的是终身累计值，每日/每周/每月限购
	// 商品在周期切换后会一直显示 soldout、点了也没反应（购买不生效）。
	// t11：体力商品取消每日购买次数限制，配合客户端热更实现真正无限体力购买；
	// 协议层如实下发真实购买次数 realBuyNum，不再做 buyNum=19 伪装。
	realBuyNum := h.store.PurchaseCountForCycle(uid, purchaseLedgerStoreID(storeID), g.ID, storage.PurchaseCycleOf(g.RefreshType))
	out := &pb.Goods{
		ID:           g.ID,
		Position:     position,
		BuyNum:       realBuyNum,
		Sort:         g.Sort,
		PayMent:      payment,
		DisCount:     100, // 客户端单价公式：floor(costAmount * 0.01 * disCount)。当前路径按配表原价实扣，回传 100 保持显示与实扣一致且不显示 -100% 虚假折扣
		Star:         0,
		QualityLevel: 0,
	}
	// 动员令等带 goldNumberMin 的装备商品（如 63000101 的 91411040..91411057）：
	// 下发完整 QualityLevel/EntryNum/GoldenEntryNum/Star/SuitID，使客户端卡片与弹窗正确渲染
	// 5(金)背景与「必出 2 金词条」预览（UIStoreCtrl.lua:5009-5025 / UITipStoreCtrl.lua:3235-3595）。
	if entryNum, goldMin, star, suitID, hasGoldMin := h.equipGoodsGoldMinSpec(g); hasGoldMin {
		out.EntryNum = entryNum
		out.GoldenEntryNum = goldMin
		out.QualityLevel = game.EquipQualityForSubAttrCount(int(entryNum))
		out.Star = star
		out.SuitID = suitID
	}
	return out
}

// storePb 组装 STORE 快照（3001/3003 回包与 3002 的 openGoodsList 同源）。
//
// t5：无配表货架的商店回 nil —— 3005 的 MarshalStoreAllListRsp 跳过 nil 条目
// （server/pb/store_alllist_manual.go），于是这些店自然缺席全局视图；而
// 3001/3003/3002 在调用 storePb 之前已由 shelfSupported 门控回 23001，
// 从不到达此处。nil 绝不能上 3001/3003 的 wire：pblua 对缺席 repeated 解
// 出 nil，SetSingleData 的 #singleData.goodsList 会报错。
func (h *StoreHandler) storePb(uid int32, storeCfg *config.StoreConfig) *pb.Store {
	if storeCfg != nil && storeCfg.ID == randomEquipStoreID {
		return h.storeRandomEquipPb(uid, storeCfg)
	}
	pool := h.shelfPool(storeCfg)
	if len(pool) == 0 {
		return nil
	}
	used := h.store.StoreRefreshCountForStore(uid, storeCfg.ID, storeCfg.RefreshCost > 0)
	goodsList := h.shelfForPool(uid, storeCfg, used, pool)
	goldShowType := int32(0)
	if storeCfg.ID != 63004001 {
		for _, g := range goodsList {
			if g != nil && g.GoldenEntryNum > 0 {
				goldShowType = 3 // 展示具体金词条数量（读取客户端 GoodsData.goldNumberMin）
				break
			}
		}
	}
	return &pb.Store{
		ID:           storeCfg.ID,
		RefreshTimes: storeRefreshPrice(storeCfg, used),
		UnixTs:       storeResetUnix(storeCfg),
		DbTimes:      used,
		GoodsList:    goodsList,
		RedPoint:     false,
		GoldShowType: goldShowType,
	}
}

// storeRefreshPrice 算出「这一次刷新」的单价（0 = 免费窗口内）。
//
// 逐字照客户端 JJCDataManager.lua:234-248 的 GetRefreshTimesCost：
//
//	for i = 1, #refreshTimes do if used >= refreshTimes[i] then index = i end end
//	price = refreshNum[index]
//
// 配表 StoreData_Xls 里 refreshTimes 是**次数阈值**、refreshNum 是对应价格。
// 实测 34 家店只有 63004001「随机商店」配了 refreshCost=1002 / refreshLimit=520 /
// refreshTimes=[0,21] / refreshNum=[0,9] ⇒ 前 21 次刷新价格为 0（免费），
// 第 22 次起每次 9 钻，直到 refreshLimit=520 次上限。其余 33 家 refreshCost=0
// （免费店，客户端把刷新按钮隐藏），价格恒 0。
func storeRefreshPrice(cfg *config.StoreConfig, used int32) int32 {
	if cfg == nil || cfg.RefreshCost == 0 {
		return 0
	}
	if len(cfg.RefreshTimes) == 0 || len(cfg.RefreshNum) == 0 {
		return 0
	}
	index := 0
	for i, threshold := range cfg.RefreshTimes {
		if used >= threshold && i < len(cfg.RefreshNum) {
			index = i
		}
	}
	return cfg.RefreshNum[index]
}

// storeResetUnix 返回 STORE.unixTs：下次刷新周期重置时刻，或 -1 表示隐藏倒计时。
//
// 官方语义（铁律4 完整边界，client_dump/lua/UI/Misc/UIStoreCtrl.lua:6009-6055
// SetFreshTime 逐字）：
//
//	if mStoreDatas[..].unixTs == -1 then  -- 隐藏 ImageFreshTimeObj/FontFreshTimeObj
//	    seconds = 8; servertime = nil; return
//	elseif StoreData_Xls.GetExcelData(..).refreshCost == 0 then
//	    seconds = freshTime - TimeCenter.Now()   -- 只显文字倒计时
//	else seconds = freshTime - TimeCenter.Now()  -- 全显
//	end
//	if seconds <= 0 then RequestCenter.SendMessageGetShopData(storeId) end  -- 每帧重发 3001
//
// ⇒ 填「现在」或任何已过去的时刻会触发客户端每帧重发 3001 的请求风暴
// （33 家 refreshCost=0 的免费店倒计时恒 00:00:00 的根因）；因此
//   - refreshCost == 0 的免费店：返回 -1，客户端直接隐藏倒计时区块，不再重发；
//   - 付费店：返回下次重置时刻（服务端口径 = now + 24h；配表无重置列，
//     已在 PROGRESS「### DD.」登记为偏差）。
func storeResetUnix(cfg *config.StoreConfig) int32 {
	if cfg == nil || cfg.RefreshCost == 0 {
		return -1
	}
	return nextStoreResetUnix(time.Now())
}

// storeResetAnchorHour 是商店刷新锚点整点（本地时区），取自客户端每日重置口径。
//
// 【为什么不能返回 now+24h】storeResetUnix 的返回值会被 **3001 与 3005 分别**
// **各算一次**，两次调用之间哪怕只差 1 秒，返回的 unixTs 也不同 —— 客户端把
// 3005 当作 allStore 的唯一数据源、把 3001 当作单店视图，同一家店在两个包里
// 出现两个不同的重置时刻，倒计时会在打开单店界面时跳变（t29 回归里
// TestStoreAllListMatchesStoreListView 报的正是 unixTs 1792987335/1792987334）。
//
// 改为「下一次锚点整点」后，同一天内任意两次调用都落在同一时间戳上，结果对
// 调用时刻不敏感、天然幂等；跨过锚点后整体前移一天，倒计时重新计时。24 小时
// 周期本身保留（配表无重置列，见 PROGRESS「### DD.」的偏差登记）。
const storeResetAnchorHour = 5

// nextStoreResetUnix 返回 now 之后最近的 storeResetAnchorHour 整点（北京时间 CST）。
func nextStoreResetUnix(now time.Time) int32 {
	loc := config.CSTLocation()
	now = now.In(loc)
	reset := time.Date(now.Year(), now.Month(), now.Day(), storeResetAnchorHour, 0, 0, 0, loc)
	if !reset.After(now) {
		reset = reset.Add(storeRefreshPeriodSeconds * time.Second)
	}
	return int32(reset.Unix())
}

// storeRefreshPeriodSeconds 是刷新周期长度（24 小时）。配表无该列，服务端口径。
const storeRefreshPeriodSeconds = 24 * 60 * 60

// HandleStoreList 处理 3001：开界面拉货架。
func (h *StoreHandler) HandleStoreList(uid int32, req *pb.StoreListReq) (*pb.StoreListRsp, error) {
	storeCfg, ok := h.cfg.GetStore(req.GetStoreId())
	if !ok || storeCfg == nil {
		log.Printf("[STORE] uid=%d StoreList 失败：商店 %d 不存在", uid, req.GetStoreId())
		return &pb.StoreListRsp{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	snap := h.storePb(uid, storeCfg)
	if snap == nil {
		log.Printf("[STORE] uid=%d StoreList 失败：store=%d BigType=%d 无配表货架（t5，不下发空 goodsList）",
			uid, storeCfg.ID, storeCfg.BigType)
		return &pb.StoreListRsp{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	log.Printf("[STORE] uid=%d StoreList store=%d 货架 %d 件 刷新次数=%d",
		uid, storeCfg.ID, len(snap.GoodsList), snap.RefreshTimes)
	if StoreDiagEnabled {
		goodsListDiag := make([]map[string]interface{}, 0, len(snap.GoodsList))
		for _, g := range snap.GoodsList {
			if g != nil {
				goodsListDiag = append(goodsListDiag, map[string]interface{}{
					"id":       g.ID,
					"position": g.Position,
					"buyNum":   g.BuyNum,
					"disCount": g.DisCount,
				})
			}
		}
		recordStoreDiag("STORE_3001_RSP", map[string]interface{}{
			"uid":     uid,
			"storeId": storeCfg.ID,
			"goods":   goodsListDiag,
		})
	}
	return &pb.StoreListRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success), Store: snap}, nil
}

// HandleStoreRefresh 处理 3003：手动刷新货架。
//
// 消耗按配表 StoreData.RefreshCost（货币取 CostID[0]）；实测 34 家店只有
// 63004001「随机商店」配了 1002×520，其余 refreshCost=0 ⇒ 零消耗刷新。
// RefreshLimit>0 时作为刷新次数上限（同样只有那一家配了 520）。
func (h *StoreHandler) HandleStoreRefresh(uid int32, req *pb.StoreRefreshReq) (*pb.StoreRefreshRsp, error) {
	storeCfg, ok := h.cfg.GetStore(req.GetStoreId())
	if !ok || storeCfg == nil {
		log.Printf("[STORE] uid=%d StoreRefresh 失败：商店 %d 不存在", uid, req.GetStoreId())
		return &pb.StoreRefreshRsp{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	if !h.shelfSupported(storeCfg) {
		log.Printf("[STORE] uid=%d StoreRefresh 失败：store=%d BigType=%d 无配表货架（t5，不计刷新次数）",
			uid, storeCfg.ID, storeCfg.BigType)
		return &pb.StoreRefreshRsp{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	if storeCfg.ID == randomEquipStoreID {
		return h.handleRandomStoreRefresh(uid, storeCfg)
	}
	dailyReset := storeCfg.RefreshCost > 0
	resetPurchases := storeCfg.RefreshCost > 0
	currencyID := storeCfg.RefreshCost
	if currencyID <= 0 && len(storeCfg.CostID) > 0 {
		currencyID = storeCfg.CostID[0]
	}
	// 单价按「当前周期已用次数」查阈值档：免费窗口内 = 0。
	//
	// 客户端 UIStoreCtrl.lua:6607-6609（OnImageFreshTimeObjBtnClick）在
	// RandomTimeFrees > 0 时免确认直接发 3003、连货币都不检查 ⇒ 服务端
	// 若照旧扣 refreshCost 就是凭空吞钻。反之进入付费档后客户端会比对
	// CoinDataManager.GetCoin(refreshCost) >= _param.refreshTimes，价格必须
	// 与回包 RefreshTimes 完全同源（否则确认框显示的价格与实扣不一致）。
	// 对可刷新商店（63004001 随机装备商店，refreshCost > 0），RefreshStoreAtomic 在单锁内
	// 同步完成跨 05:00 归零、上限校验、扣费、dbTimes+1 与清空该店已购记录（使刷新后所有格 buyNum=0）。
	newCount, price, res := h.store.RefreshStoreAtomic(
		uid, storeCfg.ID, storeCfg.RefreshLimit,
		dailyReset, resetPurchases,
		currencyID,
		func(used int32) int32 { return storeRefreshPrice(storeCfg, used) },
	)
	switch res {
	case storage.StoreRefreshOK:
	case storage.StoreRefreshLimit:
		log.Printf("[STORE] uid=%d StoreRefresh 失败：store=%d 刷新次数已达上限 %d",
			uid, storeCfg.ID, storeCfg.RefreshLimit)
		return &pb.StoreRefreshRsp{ErrorCode: errStoreBuyLimit}, nil
	case storage.StoreRefreshNoCurrency:
		log.Printf("[STORE] uid=%d StoreRefresh 失败：货币不足 id=%d have=%d",
			uid, currencyID, h.store.CurrencyBalance(uid, currencyID))
		return &pb.StoreRefreshRsp{ErrorCode: errStoreNoCurrency}, nil
	default:
		log.Printf("[STORE] uid=%d StoreRefresh 失败：store=%d res=%v", uid, storeCfg.ID, res)
		return &pb.StoreRefreshRsp{ErrorCode: errStoreSys}, nil
	}
	snap := h.storePb(uid, storeCfg)
	log.Printf("[STORE] uid=%d StoreRefresh 成功 store=%d 次数=%d 本次单价=%d 重置已购=%v 货架 %d 件",
		uid, storeCfg.ID, newCount, price, resetPurchases, len(snap.GoodsList))
	return &pb.StoreRefreshRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success), Store: snap}, nil
}

// HandleBuyGoods 处理 3002。
//
// 校验顺序（任一失败即返回对应错误码，且不产生任何扣款/发货）：
//  1. 商店与商品都必须存在于配表；
//  2. num 必须 > 0；
//  3. 单次数量不得超过 perMax；
//  4. 累计购买次数不得超过 times（限购，服务端权威）；
//  5. 商品必须有定价（costId/costAmount 一一对应）；
//  6. 货币必须足额（单价 × 数量）。
//
// 成功后：扣货币 → 发货 → 累加购买次数 → 回包带 goods/num/rewards 与
// **商店全量货架 openGoodsList**（客户端 AddData 会整表重建，不发就空货架）。
func (h *StoreHandler) HandleBuyGoods(uid int32, req *pb.BuyGoods) (*pb.BuyGoodsS2C, error) {
	storeCfg, ok := h.cfg.GetStore(req.GetStoreId())
	if !ok || storeCfg == nil {
		log.Printf("[STORE] uid=%d 购买失败：商店 %d 不存在", uid, req.GetStoreId())
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	if !h.shelfSupported(storeCfg) {
		log.Printf("[STORE] uid=%d 购买失败：store=%d BigType=%d 无配表货架", uid, storeCfg.ID, storeCfg.BigType)
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	goods, ok := h.cfg.GetGoods(req.GetGoodID())
	if !ok || goods == nil {
		log.Printf("[STORE] uid=%d 购买失败：商品 %d 不存在（store=%d）", uid, req.GetGoodID(), req.GetStoreId())
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	// 货架归属校验（B 方案）：只接受确实属于本店货源、且点击路径安全的商品。
	// 客户端会把 goodsId 一起上报，但那只是客户端输入 —— 不校验的话，玩家可以
	// 拿任意 storeId 买任意 goodsId（别家店的低价品、绝版品、甚至本店根本
	// 没摆出来的商品），服务端权威性完全失守。
	if !h.shelfItemBelongsToStore(storeCfg, goods) {
		log.Printf("[STORE] uid=%d 购买失败：商品 %d 不属于商店 %d 的货架（storeId 伪造或商品已下架）",
			uid, goods.ID, storeCfg.ID)
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	if storeCfg.ID == randomEquipStoreID {
		return h.handleBuyRandomEquip(uid, storeCfg, goods, req)
	}
	num := req.GetNum()
	if num == 0 {
		num = 1
	}
	if num < 0 {
		return &pb.BuyGoodsS2C{ErrorCode: errStoreBuyLimit}, nil
	}
	if goods.PerMax > 0 && num > goods.PerMax {
		log.Printf("[STORE] uid=%d 购买失败：商品 %d 超出单次上限 num=%d perMax=%d", uid, goods.ID, num, goods.PerMax)
		return &pb.BuyGoodsS2C{ErrorCode: errStoreBuyLimit}, nil
	}
	// t22：累计限购的唯一判定点是扣款后的 TryAddPurchaseCount（单写锁临界区
	// 内判定+累加+落盘）。此处不再做 PurchaseCount 预检——预检与累次分属两次
	// 加锁，并发下必然出现超发；扣款成功而抢位失败时走退款分支（见下）。
	if len(goods.CostID) == 0 || len(goods.CostAmount) == 0 {
		log.Printf("[STORE] uid=%d 购买失败：商品 %d 无定价 costId=%v costAmount=%v",
			uid, goods.ID, []int32(goods.CostID), []int32(goods.CostAmount))
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	currencyID := goods.CostID[0]
	unitPrice := goods.CostAmount[0]

	// int64 宽类型防溢出总价核算，防止溢出变免费或负价
	totalCost64 := int64(unitPrice) * int64(num)
	if totalCost64 > math.MaxInt32 || totalCost64 < 0 {
		log.Printf("[STORE] uid=%d 购买失败：总价溢出 unitPrice=%d num=%d", uid, unitPrice, num)
		return &pb.BuyGoodsS2C{ErrorCode: errStoreBuyLimit}, nil
	}
	cost := int32(totalCost64)

	// 月卡商品分支（3002 直接货币购买）：激活/续费 MonthCardRecord + 立即发放 buyReward 与首日 dailyReward。
	if mc, isMC := h.resolveMonthCardForGoods(goods); isMC {
		if num != 1 {
			return &pb.BuyGoodsS2C{ErrorCode: errStoreBuyLimit}, nil
		}
		buyRw, dailyRw := h.monthCardRewardSlices(mc)
		newBuyNum, atomicRes, _, grantRes := h.store.BuyMonthCardGoodsAtomic(
			uid, storeCfg.ID, goods.ID, goods.Times,
			storage.PurchaseCycleOf(goods.RefreshType),
			currencyID, cost, h.cfg,
			mc.ID, mc.Time, mc.MaxNum, signClaimDay(), time.Now(),
			buyRw, dailyRw,
		)
		if atomicRes != storage.StorePurchaseOK {
			return &pb.BuyGoodsS2C{ErrorCode: buyErrCodeForAtomicRes(atomicRes)}, nil
		}
		payMentField := h.goodsPaymentID(storeCfg.ID, goods)
		var outRewards []*pb.Reward
		if grantRes != nil {
			outRewards = grantRes.Rewards
		}
		return &pb.BuyGoodsS2C{
			ErrorCode:    int32(pb.ErrorEnum_ErrorEnum_Success),
			StoreID:      storeCfg.ID,
			Num:          num,
			PayAmount:    cost,
			HasStore:     true,
			HasNum:       true,
			HasPayAmount: true,
			Goods: &pb.Goods{
				ID:           goods.ID,
				Position:     req.GetPosition(),
				BuyNum:       newBuyNum,
				Sort:         goods.Sort,
				PayMent:      payMentField,
				DisCount:     100,
				Star:         0,
				QualityLevel: 0,
			},
			HasGoods:  true,
			Rewards:   outRewards,
			OpenGoods: h.shelfFor(uid, storeCfg, h.store.StoreRefreshCountForStore(uid, storeCfg.ID, storeCfg.RefreshCost > 0)),
		}, nil
	}

	// 通行证 / 舰队计划档位商品分支（66000001：91260011..91260016 / 91260001..91260003）：
	// 原子扣钻 + 解锁对应档位 + 直升经验 + 特殊档额外奖励（不残留 playerItems），并下发同步回包。
	if bpSpec, isBP := h.resolveBattlePassForGoods(storeCfg.ID, goods, currencyID, cost); isBP {
		if num != 1 {
			return &pb.BuyGoodsS2C{ErrorCode: errStoreBuyLimit}, nil
		}
		newBuyNum, atomicRes, grantRes := h.store.BuyBattlePassGoodsAtomic(uid, h.cfg, bpSpec)
		if atomicRes != storage.StorePurchaseOK {
			return &pb.BuyGoodsS2C{ErrorCode: buyErrCodeForAtomicRes(atomicRes)}, nil
		}
		var outRewards []*pb.Reward
		if grantRes != nil && len(grantRes.Rewards) > 0 {
			outRewards = grantRes.Rewards
		} else {
			outRewards = []*pb.Reward{h.buildReward(bpSpec.TargetPassID, 1)}
		}
		return &pb.BuyGoodsS2C{
			ErrorCode:    int32(pb.ErrorEnum_ErrorEnum_Success),
			StoreID:      storeCfg.ID,
			Num:          num,
			PayAmount:    cost,
			HasStore:     true,
			HasNum:       true,
			HasPayAmount: true,
			Goods: &pb.Goods{
				ID:           goods.ID,
				Position:     req.GetPosition(),
				BuyNum:       newBuyNum,
				Sort:         goods.Sort,
				PayMent:      h.goodsPaymentID(storeCfg.ID, goods),
				DisCount:     100,
				Star:         0,
				QualityLevel: 0,
			},
			HasGoods:  true,
			Rewards:   outRewards,
			OpenGoods: h.shelfFor(uid, storeCfg, h.store.StoreRefreshCountForStore(uid, storeCfg.ID, storeCfg.RefreshCost > 0)),
		}, nil
	}

	// 奖励构造与数量防溢出核算（主商品 / Optiongift 展开 + 可选赠品）
	rewards := make([]*pb.Reward, 0, 4)
	if goods.ItemID > 0 && goods.ItemAmount > 0 {
		itemCount64 := int64(goods.ItemAmount) * int64(num)
		if itemCount64 > math.MaxInt32 || itemCount64 <= 0 {
			log.Printf("[STORE] uid=%d 购买失败：商品 %d 主奖励数量溢出 itemAmount=%d num=%d", uid, goods.ID, goods.ItemAmount, num)
			return &pb.BuyGoodsS2C{ErrorCode: errStoreSys}, nil
		}
		bundleMult := int32(itemCount64)
		if opt, isOpt := config.GetOptionGift(goods.ItemID); isOpt {
			choices, hasChoices := h.store.GetOptionGiftChoices(uid, goods.ID)
			if !hasChoices || len(choices) != len(opt.OptionReward) {
				log.Printf("[STORE] uid=%d 购买失败：自选礼包商品 %d (%d) 尚未通过 3013 保存合法选项", uid, goods.ID, goods.ItemID)
				return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
			}
			if opt.BuyRewardID > 0 && opt.BuyRewardCount > 0 {
				fixedCnt := int64(opt.BuyRewardCount) * int64(bundleMult)
				if fixedCnt > math.MaxInt32 || fixedCnt <= 0 {
					return &pb.BuyGoodsS2C{ErrorCode: errStoreSys}, nil
				}
				rewards = append(rewards, h.buildReward(opt.BuyRewardID, int32(fixedCnt)))
			}
			for slotIdx, pk := range choices {
				row, rok := h.cfg.RewardPoolRowByID(pk)
				if !rok || row == nil || row.PoolID != opt.OptionReward[slotIdx] || row.RewardID <= 0 || row.RewardValue <= 0 {
					return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
				}
				cnt := int64(row.RewardValue) * int64(bundleMult)
				if cnt > math.MaxInt32 || cnt <= 0 {
					return &pb.BuyGoodsS2C{ErrorCode: errStoreSys}, nil
				}
				rewards = append(rewards, h.buildReward(row.RewardID, int32(cnt)))
			}
		} else if expanded, isAutoUse, errCode := h.expandAutoUseGoodsRewards(goods.ItemID, bundleMult); isAutoUse {
			if errCode != 0 {
				log.Printf("[STORE] uid=%d 购买失败：AUTOUSE 礼盒 goods=%d item=%d 展开校验失败 errCode=%d",
					uid, goods.ID, goods.ItemID, errCode)
				return &pb.BuyGoodsS2C{ErrorCode: errCode}, nil
			}
			rewards = append(rewards, expanded...)
		} else {
			rewards = append(rewards, h.buildReward(goods.ItemID, bundleMult))
		}
	}
	if goods.ExtraItemID > 0 && goods.ExtraItem > 0 {
		extraCount64 := int64(goods.ExtraItem) * int64(num)
		if extraCount64 > math.MaxInt32 || extraCount64 <= 0 {
			log.Printf("[STORE] uid=%d 购买失败：商品 %d 赠品奖励数量溢出 extraItem=%d num=%d", uid, goods.ID, goods.ExtraItem, num)
			return &pb.BuyGoodsS2C{ErrorCode: errStoreSys}, nil
		}
		rewards = append(rewards, h.buildReward(goods.ExtraItemID, int32(extraCount64)))
	}

	// 严格业务校验：商业化购买必须发货，无发货奖励的商品拒绝购买，不产生任何扣费
	if len(rewards) == 0 {
		log.Printf("[STORE] uid=%d 购买失败：商品 %d 无有效发奖配置", uid, goods.ID)
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}

	// 单一原子购买调用：在单一锁临界区内完成扣费、限购累加、发货与防抖持久化调度
	// 彻底消除 Handler 分步扣币、占位、抢满退款与双重发奖
	// t8：限购计数要按商品自己的重置周期（refreshType 6/7/8 = 每日/每周/每月）
	// 归零，否则 91252009（每日限购）与 91252010（每周限购）第二天就会被
	// 「已买过」永久挡住，而客户端仍显示可买（UIStoreCtrl.lua:5591-5653）。
	// t10：取消体力购买限制次数（商品 91108005 或 itemId=1009）。
	// 允许重复购买，不再因每日购买次数达到上限而拒绝；存档内如实累加购买次数，绝不重置。
	// t80：恢复按原始配表 GoodsData.times 的限购（91108005: times=20 / perMax=20 /
	// refreshType=6 每日）。t10 曾对体力商品（91108005 / itemId=1009）取消限购，
	// 但配表明确给了 20 次/日上限，客户端 UI 也按该字段显示剩余可买；取消限购会
	// 让服务端越过客户端展示的上限继续售卖（状态不一致）。此处以配表为准。
	effectiveTimesLimit := goods.Times

	newBuyNum, actualCost, atomicRes, _, _ := h.store.BuyStoreGoodsAtomicWithStagedCost(
		uid, purchaseLedgerStoreID(storeCfg.ID), goods.ID, num, effectiveTimesLimit,
		storage.PurchaseCycleOf(goods.RefreshType),
		currencyID,
		func(alreadyBought int32) (int32, bool) {
			return config.GoodsTotalCost(goods, alreadyBought, num)
		},
		rewards,
	)
	if atomicRes == storage.StorePurchaseOK {
		cost = actualCost
	} else if goods.StagSwitch != 0 {
		cost = actualCost
	}

	// 映射原子操作拒绝结果
	if atomicRes != storage.StorePurchaseOK {
		var errCode int32
		switch atomicRes {
		case storage.StorePurchaseNoCurrency:
			errCode = errStoreNoCurrency
		case storage.StorePurchaseLimit:
			errCode = errStoreBuyLimit
		default:
			errCode = errStoreGoodsUnavailable
		}
		have := h.store.CurrencyBalance(uid, currencyID)
		log.Printf("[STORE] uid=%d 购买拒绝：res=%v store=%d goods=%d need=%d have=%d errCode=%d",
			uid, atomicRes, storeCfg.ID, goods.ID, cost, have, errCode)
		recordStoreDiag("STORE_3002", map[string]interface{}{
			"uid":        uid,
			"storeId":    storeCfg.ID,
			"goodId":     goods.ID,
			"position":   req.GetPosition(),
			"num":        num,
			"currencyId": currencyID,
			"costId":     goods.CostID,
			"costAmount": goods.CostAmount,
			"have":       have,
			"errCode":    errCode,
		})
		return &pb.BuyGoodsS2C{ErrorCode: errCode}, nil
	}

	log.Printf("[STORE] uid=%d 购买成功 store=%d goods=%d num=%d 累计=%d 花费 %d(id=%d) 发货=%d 条",
		uid, storeCfg.ID, goods.ID, num, newBuyNum, cost, currencyID, len(rewards))

	recordStoreDiag("STORE_3002", map[string]interface{}{
		"uid":        uid,
		"storeId":    storeCfg.ID,
		"goodId":     goods.ID,
		"position":   req.GetPosition(),
		"num":        num,
		"currencyId": currencyID,
		"costId":     goods.CostID,
		"costAmount": goods.CostAmount,
		"have":       h.store.CurrencyBalance(uid, currencyID),
		"errCode":    int32(pb.ErrorEnum_ErrorEnum_Success),
	})

	// 全量物品实装：除常规货币与背包道具外，家具套装/家具单品/战姬时装/头像/头像框/名片/背景/
	// 装备/猫球等非背包实体在原子成交后转入各自权威持久域，保证不残留 playerItems 脏条目。
	// 注：ArmorgirlData（type=9 战姬商品）已在 BuyStoreGoodsAtomicWithStagedCost 原子事务内直接铸造为
	// ArmorGirl 实例并回填 IsNew，此处过滤避免 SettleSpecialRewardsPostGrant 二次铸造重复发角色。
	postSettleRewards := make([]*pb.Reward, 0, len(rewards))
	agSkipped := make([]*pb.Reward, 0)
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 {
			continue
		}
		if h.cfg != nil {
			if _, isAG := h.cfg.GetArmorGirl(rw.GetDefId()); isAG {
				agSkipped = append(agSkipped, rw)
				continue
			}
		}
		postSettleRewards = append(postSettleRewards, rw)
	}
	var equipSpecs map[int32]storage.EquipMintSpec
	if entryNum, goldMin, _, suitID, hasGoldMin := h.equipGoodsGoldMinSpec(goods); hasGoldMin {
		equipSpecs = map[int32]storage.EquipMintSpec{
			goods.ItemID: {
				SuitID:            suitID,
				ExactSubAttrCount: int(entryNum),
				MinGoldCount:      int(goldMin),
				ForceRandom:       true,
			},
		}
	}
	settledPost := h.store.SettleSpecialRewardsPostGrantWithSpecs(uid, postSettleRewards, h.cfg, equipSpecs)
	if len(settledPost) > len(postSettleRewards) {
		merged := make([]*pb.Reward, 0, len(agSkipped)+len(settledPost))
		merged = append(merged, agSkipped...)
		merged = append(merged, settledPost...)
		rewards = merged
	}
	// 时装伴生头像（FashionData_Xls.showAvatar）：购买/解锁时装时同步解锁对应头像。
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 {
			continue
		}
		if fd, ok := config.GetFashionData(rw.GetDefId()); ok && fd != nil && fd.ShowAvatar > 0 {
			h.store.UnlockHeadIcon(uid, fd.ShowAvatar)
		}
	}

	boughtGoodsPb := h.goodsPb(uid, storeCfg.ID, goods, req.GetPosition())
	boughtGoodsPb.BuyNum = newBuyNum
	rsp := &pb.BuyGoodsS2C{
		ErrorCode:    int32(pb.ErrorEnum_ErrorEnum_Success),
		StoreID:      storeCfg.ID,
		Num:          num,
		PayAmount:    cost,
		HasStore:     true,
		HasNum:       true,
		HasPayAmount: true,
		Goods:        boughtGoodsPb,
		HasGoods:     true,
		Rewards:      rewards,
		OpenGoods:    h.shelfFor(uid, storeCfg, h.store.StoreRefreshCount(uid, storeCfg.ID)),
	}
	return rsp, nil
}

// expandAutoUseGoodsRewards 对 ItemlistData_Xls 中 usageRules==3（AUTOUSEANDNOTIP）且非自选箱（type!=3）
// 的礼盒商品（如 64003003 战装礼包 93000015..93000017 → Rewardpool 900015..900017 → 1073 战装采购券）
// 在 3002 原子扣款前展开为实际可交付奖励，保证：
//  1. 扣费、限购累次、真实奖励入账在单一 SQLite 事务内原子提交；
//  2. playerItems 中绝不残留未拆封的 AUTOUSE 礼盒；
//  3. 配表缺失、奖励池为空或存在不可交付目标时 fail-closed 拒单，不扣货币。
func (h *StoreHandler) expandAutoUseGoodsRewards(itemID, bundleMult int32) ([]*pb.Reward, bool, int32) {
	if h == nil || h.cfg == nil || itemID <= 0 || bundleMult <= 0 {
		return nil, false, 0
	}
	itemList, ok := h.cfg.GetItemList(itemID)
	if !ok || itemList == nil || itemList.UsageRules != 3 || itemList.Type == 3 {
		return nil, false, 0
	}
	if len(itemList.Rewards) == 0 {
		return nil, true, errStoreGoodsUnavailable
	}
	out := make([]*pb.Reward, 0, len(itemList.Rewards))
	if h.cfg.ItemBoxGrantsWholePool(itemID) {
		for _, poolID := range []int32(itemList.Rewards) {
			if poolID <= 0 {
				return nil, true, errStoreGoodsUnavailable
			}
			rows := h.cfg.RewardPoolRows(poolID)
			if len(rows) == 0 {
				return nil, true, errStoreGoodsUnavailable
			}
			poolHadValid := false
			for _, row := range rows {
				if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
					continue
				}
				if h.store != nil && !h.store.IsDeliverableRewardID(row.RewardID, h.cfg) {
					return nil, true, errStoreGoodsUnavailable
				}
				cnt := int64(row.RewardValue) * int64(bundleMult)
				if cnt > math.MaxInt32 || cnt <= 0 {
					return nil, true, errStoreSys
				}
				out = append(out, h.buildReward(row.RewardID, int32(cnt)))
				poolHadValid = true
			}
			if !poolHadValid {
				return nil, true, errStoreGoodsUnavailable
			}
		}
	} else {
		rnd := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
		for step := int32(0); step < bundleMult; step++ {
			for _, poolID := range []int32(itemList.Rewards) {
				if poolID <= 0 {
					return nil, true, errStoreGoodsUnavailable
				}
				row, rok := h.cfg.RollRewardPool(poolID, rnd)
				if !rok || row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
					return nil, true, errStoreGoodsUnavailable
				}
				if h.store != nil && !h.store.IsDeliverableRewardID(row.RewardID, h.cfg) {
					return nil, true, errStoreGoodsUnavailable
				}
				out = append(out, h.buildReward(row.RewardID, row.RewardValue))
			}
		}
	}
	if len(out) == 0 {
		return nil, true, errStoreGoodsUnavailable
	}
	return out, true, 0
}

// buildReward 仅组装协议 Reward 对象，不产生任何副作用与重复发奖（发奖在 storage 原子内统一完成）。
func (h *StoreHandler) buildReward(defID, count int32) *pb.Reward {
	if show, ok := h.cfg.GetItemShow(defID); ok && show != nil {
		return &pb.Reward{
			DefId:   proto.Int32(defID),
			Count:   proto.Int32(count),
			Type:    proto.Int32(show.Type),
			Quality: proto.Int32(show.Quality),
		}
	}
	return &pb.Reward{
		DefId: proto.Int32(defID),
		Count: proto.Int32(count),
		Type:  proto.Int32(2),
	}
}

// containsInt 判断 int32 列表是否包含 v。
func containsInt(list []int32, v int32) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// 避免 errStoreSys 未使用（保留给后续失败分支）。
func buyErrCodeForAtomicRes(res storage.StorePurchaseResult) int32 {
	switch res {
	case storage.StorePurchaseNoCurrency:
		return errStoreNoCurrency
	case storage.StorePurchaseLimit:
		return errStoreBuyLimit
	default:
		return errStoreGoodsUnavailable
	}
}
