package handler

import (
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// RechargeHandler 覆盖 M10 充值域 t2 缺口协议：
//
//	10040 StartRecharge   下单（返回 outTradeNo 供客户端拉起支付）
//	10041 GoogleExchange  商店批量兑换下单
//	10117 GetRechargeItemPush 的载荷来源（BuildGetRechargeItemPush）
//
// 业务边界（必须如实登记，不得假装还原官方计费）：
//   - 本服没有支付通道，也没有服务端充值配表（server/config 无 recharge/RechargeXls 表），
//     因此服务端**不发货、不发货币、不判定支付成功**，只做「下单账本 + 订单号」。
//   - StartRecharge_S2C 的 itemAmount / consumeLevel / maxConsumeLimit /
//     cumulativeRecharge / sign / notifyUrl 全部依赖官方计费与配表，本服不发明数值，
//     一律不写字段（optional 缺省）。客户端 DataManager.lua:399 只读取 errorCode 与
//     outTradeNo 拉起支付流程，缺这些 optional 字段不会崩。
//   - 真正的到账链路需要官方支付回调（HTTP 侧），本 handler 不含伪造的「支付成功」语义。
type RechargeHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// rechargeOrderSeq 是进程内订单号自增段：Windows/QPC 时钟粒度为百纳秒级，单靠
// UnixNano() 在同一批循环里可能取到相同值，必须叠加自增段才能保证 outTradeNo 唯一
// （客户端用它作为支付流水号，重复会导致支付订单被覆盖）。
var rechargeOrderSeq atomic.Int64

// newOutTradeNo 生成唯一订单号：AGF + uid + 纳秒时间 + 进程内自增段。
func newOutTradeNo(uid int32) string {
	return fmt.Sprintf("AGF%d%d%03d", uid, time.Now().UnixNano(), rechargeOrderSeq.Add(1)%1000)
}

// NewRechargeHandler 构造充值域 handler。
func NewRechargeHandler(store *storage.Store, cfg *config.ConfigManager) *RechargeHandler {
	return &RechargeHandler{store: store, cfg: cfg}
}

// Handle 是 10040/10041/10116 的统一入口（网络层按 CmdID 分发到这里）。
func (h *RechargeHandler) Handle(uid int32, cmd pb.CmdEnum, body []byte) ([]byte, error) {
	switch int32(cmd) {
	case pb.CmdStartRecharge:
		return h.HandleStartRecharge(uid, body)
	case pb.CmdGoogleExchange:
		return h.HandleGoogleExchange(uid, body)
	case pb.CmdEndRecharge:
		return h.HandleEndRecharge(uid, body)
	}
	return nil, fmt.Errorf("RechargeHandler: 不支持的 CmdID %d", int32(cmd))
}

// rechargeStoreOwnsGoods checks whether storeCfg legitimately owns goods according to
// authoritative StoreData / GoodsData prefix & special-store bindings (HD-13(4)).
func (h *RechargeHandler) rechargeStoreOwnsGoods(storeCfg *config.StoreConfig, goods *config.GoodsConfig) bool {
	if storeCfg == nil || goods == nil || storeCfg.ID <= 0 || goods.ID <= 0 {
		return false
	}
	prefix := goodsPrefixOf(goods.ID)
	switch storeCfg.ID {
	case config.PaymentDiamondStoreID: // 63002002 RMB diamond tiers
		return prefix == config.PaymentDiamondGoodsBase/goodsPrefixDivisor
	case config.PaymentMonthCardStoreID: // 64003001 MonthCard & 91251 hot gift packs
		if prefix == 91251 {
			return true
		}
		if h != nil && h.cfg != nil {
			if mc, ok := h.cfg.GetMonthCardByGoodsID(goods.ID); ok && mc != nil {
				return true
			}
		}
		if mc, ok := config.GetMonthCardByGoodsID(goods.ID); ok && mc != nil {
			return true
		}
		return false
	case 66000001: // Pass store
		return prefix == 91260
	case 67000001: // Back-activity / regression store (91600xxx + refreshType∋6 daily packs)
		return prefix == regressionGoodsPrefix || containsInt(goods.RefreshType, 6)
	}
	if prefixes, ok := storeGoodsPrefix[storeCfg.ID]; ok {
		return containsInt(prefixes, prefix)
	}
	return false
}

// rechargeOwningStoreIDs returns every configured store ID that legitimately sells goods.
// Summing PurchaseCountForCycle across owning stores prevents cross-store limit bypass
// for goods appearing in more than one legitimate store (e.g. 91252001 in 64003002 & 67000001).
func (h *RechargeHandler) rechargeOwningStoreIDs(goods *config.GoodsConfig) []int32 {
	if h == nil || h.cfg == nil || goods == nil || goods.ID <= 0 {
		return nil
	}
	stores := h.cfg.AllStores()
	out := make([]int32, 0, 2)
	for _, sc := range stores {
		if sc != nil && h.rechargeStoreOwnsGoods(sc, goods) {
			out = append(out, sc.ID)
		}
	}
	return out
}

// checkRechargeOrderLimit 校验订单是否超过月卡上限、商店归属合法性或非月卡周期限购上限。
func (h *RechargeHandler) checkRechargeOrderLimit(uid int32, order *model.RechargeOrder) int32 {
	if order == nil {
		return 0
	}
	if mc, isMC := h.resolveMonthCardForOrder(order); isMC && mc != nil {
		if !h.store.MonthCardCanBuy(uid, mc.ID, mc.Time, mc.MaxNum) {
			return int32(pb.ErrorEnum_ErrorEnum_BuyCountLimit)
		}
		return 0
	}
	if order.GoodID > 0 && h.cfg != nil {
		if goods, gok := h.cfg.GetGoods(order.GoodID); gok && goods != nil && goods.Times > 0 {
			if order.StoreID <= 0 {
				log.Printf("[RECHARGE][SEC] uid=%d 限购商品缺少有效 storeId: goodId=%d storeId=%d -> 拒绝",
					uid, order.GoodID, order.StoreID)
				return int32(pb.ErrorEnum_ErrorEnum_FAIL)
			}
			storeCfg, sok := h.cfg.GetStore(order.StoreID)
			if !sok || storeCfg == nil || !h.rechargeStoreOwnsGoods(storeCfg, goods) {
				log.Printf("[RECHARGE][SEC] uid=%d 限购商品商店归属不匹配: goodId=%d storeId=%d -> 拒绝",
					uid, order.GoodID, order.StoreID)
				return int32(pb.ErrorEnum_ErrorEnum_FAIL)
			}
			cycle := storage.PurchaseCycleOf(goods.RefreshType)
			owningStores := h.rechargeOwningStoreIDs(goods)
			totalBought := int32(0)
			if len(owningStores) == 0 {
				totalBought = h.store.PurchaseCountForCycle(uid, order.StoreID, order.GoodID, cycle)
			} else {
				seenOrderStore := false
				for _, sid := range owningStores {
					totalBought += h.store.PurchaseCountForCycle(uid, sid, order.GoodID, cycle)
					if sid == order.StoreID {
						seenOrderStore = true
					}
				}
				if !seenOrderStore {
					totalBought += h.store.PurchaseCountForCycle(uid, order.StoreID, order.GoodID, cycle)
				}
			}
			if totalBought >= goods.Times {
				return int32(pb.ErrorEnum_ErrorEnum_BuyCountLimit)
			}
		}
	}
	return 0
}

// HandleStartRecharge 处理 10040 下单：校验必填字段（含月卡 maxNum 上限与非月卡周期限购）-> 落订单账本 -> 回 outTradeNo。
func (h *RechargeHandler) HandleStartRecharge(uid int32, body []byte) ([]byte, error) {
	req, err := pb.UnmarshalStartRechargeReq(body)
	if err != nil || req.ID == 0 {
		// 解码失败或必填商品 id 缺失：给明确失败码（ErrorEnum_FAIL），不返回空成功包。
		return pb.MarshalStartRechargeRsp(&pb.StartRechargeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)})
	}
	order := &model.RechargeOrder{
		Kind:       1,
		ID:         req.ID,
		StoreID:    req.StoreID,
		GoodID:     req.GoodID,
		Pos:        req.Pos,
		OutTradeNo: newOutTradeNo(uid),
	}
	if limitErr := h.checkRechargeOrderLimit(uid, order); limitErr != 0 {
		return pb.MarshalStartRechargeRsp(&pb.StartRechargeRsp{ErrorCode: limitErr})
	}
	now := time.Now().Unix()
	stored, ok := h.store.AppendRechargeOrder(uid, order, now)
	if !ok {
		return pb.MarshalStartRechargeRsp(&pb.StartRechargeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)})
	}
	return pb.MarshalStartRechargeRsp(&pb.StartRechargeRsp{
		ErrorCode:  int32(pb.ErrorEnum_ErrorEnum_Success),
		ID:         stored.ID,
		OutTradeNo: stored.OutTradeNo,
	})
}

// HandleGoogleExchange 处理 10041 批量兑换下单：校验 PaymentData_Xls.goodsId 并绑定真实档位后生成订单号。
func (h *RechargeHandler) HandleGoogleExchange(uid int32, body []byte) ([]byte, error) {
	req, err := pb.UnmarshalGoogleExchangeReq(body)
	if err != nil || len(req.ProductIDs) == 0 {
		return pb.MarshalGoogleExchangeRsp(&pb.GoogleExchangeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)})
	}
	pending := make([]*model.RechargeOrder, 0, len(req.ProductIDs))
	batchGoodsCount := make(map[[2]int32]int32, len(req.ProductIDs))
	for _, productID := range req.ProductIDs {
		binding, ok := h.cfg.ResolvePaymentProduct(productID)
		if !ok || binding == nil || binding.Payment == nil || binding.GoodsID <= 0 || binding.StoreID <= 0 {
			log.Printf("[RECHARGE] uid=%d 10041 未知或未绑定商品 productId=%q，拒绝下单", uid, productID)
			return pb.MarshalGoogleExchangeRsp(&pb.GoogleExchangeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)})
		}
		order := &model.RechargeOrder{
			Kind:       2,
			ID:         binding.Payment.ID,
			StoreID:    binding.StoreID,
			GoodID:     binding.GoodsID,
			OutTradeNo: newOutTradeNo(uid),
		}
		if limitErr := h.checkRechargeOrderLimit(uid, order); limitErr != 0 {
			return pb.MarshalGoogleExchangeRsp(&pb.GoogleExchangeRsp{ErrorCode: limitErr})
		}
		if h.cfg != nil {
			if goods, gok := h.cfg.GetGoods(order.GoodID); gok && goods != nil && goods.Times > 0 {
				key := [2]int32{order.StoreID, order.GoodID}
				batchGoodsCount[key]++
				bought := h.store.PurchaseCountForCycle(uid, order.StoreID, order.GoodID, storage.PurchaseCycleOf(goods.RefreshType))
				if int64(bought)+int64(batchGoodsCount[key]) > int64(goods.Times) {
					return pb.MarshalGoogleExchangeRsp(&pb.GoogleExchangeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_BuyCountLimit)})
				}
			}
		}
		pending = append(pending, order)
	}
	now := time.Now().Unix()
	rsp := &pb.GoogleExchangeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success)}
	for i, order := range pending {
		stored, ok := h.store.AppendRechargeOrder(uid, order, now)
		if !ok {
			return pb.MarshalGoogleExchangeRsp(&pb.GoogleExchangeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)})
		}
		rsp.ProductIDs = append(rsp.ProductIDs, req.ProductIDs[i])
		rsp.OutTradeNos = append(rsp.OutTradeNos, stored.OutTradeNo)
	}
	return pb.MarshalGoogleExchangeRsp(rsp)
}

func isOnlineStrictEnv() bool {
	raw := strings.TrimSpace(os.Getenv("AGF_ONLINE_STRICT"))
	if raw == "" {
		return false
	}
	v, err := strconv.ParseBool(raw)
	return err == nil && v
}

// IsMockRechargeAllowed reports whether 10116 mock recharge fulfillment is permitted (HD-08).
//
// Policy:
//   - AGF_ALLOW_MOCK_RECHARGE=0/false -> strictly denied.
//   - AGF_ALLOW_MOCK_RECHARGE=1/true  -> explicitly allowed.
//   - Unset/empty: denied (fail-closed) when AGF_ONLINE_STRICT=1, allowed otherwise (local/single-player compat).
//   - Any unrecognized non-empty value -> denied (fail-closed).
func IsMockRechargeAllowed() bool {
	raw := strings.TrimSpace(os.Getenv("AGF_ALLOW_MOCK_RECHARGE"))
	if raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return false
		}
		return v
	}
	return !isOnlineStrictEnv()
}

// HandleEndRecharge 处理 10116 EndRecharge：客户端支付流程结束后的「确认发货」。
func (h *RechargeHandler) HandleEndRecharge(uid int32, body []byte) ([]byte, error) {
	rsp, _, err := h.HandleEndRechargeWithPushes(uid, body)
	return rsp, err
}

// HandleEndRechargeWithPushes 处理 10116 并返回需要伴随下发的推送（如激活月卡后的 3006 MonthCardPush）。
func (h *RechargeHandler) HandleEndRechargeWithPushes(uid int32, body []byte) ([]byte, []DomainPush, error) {
	req, err := pb.UnmarshalEndRechargeReq(body)
	if !IsMockRechargeAllowed() {
		outTradeNo := ""
		if err == nil && req != nil {
			outTradeNo = req.OutTradeNo
		}
		log.Printf("[RECHARGE][SEC] uid=%d 10116 模拟充值已禁用 (AGF_ALLOW_MOCK_RECHARGE=%q AGF_ONLINE_STRICT=%q) outTradeNo=%q -> 拒绝发货",
			uid, os.Getenv("AGF_ALLOW_MOCK_RECHARGE"), os.Getenv("AGF_ONLINE_STRICT"), outTradeNo)
		rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
		return rsp, nil, merr
	}
	if err != nil || req.OutTradeNo == "" {
		log.Printf("[RECHARGE] uid=%d 10116 请求非法: err=%v outTradeNo=%q", uid, err, req.OutTradeNo)
		rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
		return rsp, nil, merr
	}
	order, ok := h.store.RechargeOrderByTradeNo(uid, req.OutTradeNo)
	if !ok || order == nil {
		log.Printf("[RECHARGE] uid=%d 10116 未知订单号: %q", uid, req.OutTradeNo)
		rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
		return rsp, nil, merr
	}

	mc, isMC := h.resolveMonthCardForOrder(order)
	var buyRw, dailyRw, nonMCRewards []*pb.Reward
	if order.Status != 2 {
		// HD-13(4)：结算前校验订单配置绑定与限购上限，未知商品、空奖励或超限多单严禁静默当成功发货。
		if isMC && mc != nil {
			buyRw, dailyRw = h.monthCardRewardSlices(mc)
			if mc.ID <= 0 || mc.Time <= 0 || (len(buyRw) == 0 && len(dailyRw) == 0) {
				log.Printf("[RECHARGE][SEC] uid=%d 10116 月卡配置非法或空奖励 outTradeNo=%q mcId=%d time=%d -> 拒绝发货",
					uid, req.OutTradeNo, mc.ID, mc.Time)
				rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
				return rsp, nil, merr
			}
			if limitErr := h.checkRechargeOrderLimit(uid, order); limitErr != 0 {
				log.Printf("[RECHARGE][SEC] uid=%d 10116 月卡结算前触发上限 outTradeNo=%q mcId=%d code=%d -> 拒绝发货",
					uid, req.OutTradeNo, mc.ID, limitErr)
				rsp, merr := pb.MarshalEndRechargeS2C(limitErr, "", 0, nil, emptyPlayerChangeInfo())
				return rsp, nil, merr
			}
		} else {
			if order.GoodID <= 0 || h.cfg == nil {
				log.Printf("[RECHARGE][SEC] uid=%d 10116 缺少商品配置绑定 outTradeNo=%q goodId=%d -> 拒绝发货",
					uid, req.OutTradeNo, order.GoodID)
				rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
				return rsp, nil, merr
			}
			goods, gok := h.cfg.GetGoods(order.GoodID)
			if !gok || goods == nil {
				log.Printf("[RECHARGE][SEC] uid=%d 10116 未知商品 goodId=%d outTradeNo=%q -> 拒绝发货",
					uid, order.GoodID, req.OutTradeNo)
				rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
				return rsp, nil, merr
			}
			if limitErr := h.checkRechargeOrderLimit(uid, order); limitErr != 0 {
				log.Printf("[RECHARGE][SEC] uid=%d 10116 结算前触发限购上限 outTradeNo=%q store=%d goodId=%d code=%d -> 拒绝发货",
					uid, req.OutTradeNo, order.StoreID, order.GoodID, limitErr)
				rsp, merr := pb.MarshalEndRechargeS2C(limitErr, "", 0, nil, emptyPlayerChangeInfo())
				return rsp, nil, merr
			}
			nonMCRewards = h.orderRewardsForPlayer(uid, order)
			if len(nonMCRewards) == 0 {
				log.Printf("[RECHARGE][SEC] uid=%d 10116 商品无有效奖励配置 outTradeNo=%q goodId=%d -> 拒绝发货",
					uid, req.OutTradeNo, order.GoodID)
				rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
				return rsp, nil, merr
			}
		}
	}

	before := h.snapshotRechargeState(uid)
	var settled *model.RechargeOrder
	var grantRes *storage.GrantResult
	var res storage.RechargeSettleResult
	var pushes []DomainPush

	if isMC && mc != nil {
		var mcRec *storage.MonthCardRecord
		settled, mcRec, grantRes, res = h.store.SettleMonthCardRechargeOrder(
			uid, req.OutTradeNo, h.cfg,
			mc.ID, mc.Time, mc.MaxNum, signClaimDay(), time.Now(),
			buyRw, dailyRw,
		)
		if res == storage.RechargeSettleOK && mcRec != nil {
			var rwWires []*pb.RewardWire
			for _, rw := range mc.DailyReward {
				if rw.ItemID > 0 && rw.RewardNum > 0 {
					rwWires = append(rwWires, &pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum})
				}
			}
			if pushBody, perr := pb.MarshalMonthCardPush(mcRec.MonthCardID, mcRec.Day, mcRec.NextGetTime, mcRec.NeedsOpen, true, mcRec.FirstBuy, rwWires); perr == nil && len(pushBody) > 0 {
				pushes = append(pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_MonthCardPush), Body: pushBody})
			}
		}
	} else {
		settled, grantRes, res = h.store.SettleRechargeOrderRouted(uid, req.OutTradeNo, h.cfg, nonMCRewards, time.Now().Unix())
	}

	settledOrder := order
	if settled != nil {
		settledOrder = settled
	}

	switch res {
	case storage.RechargeSettleOK:
		// First-time atomic transition 0 -> 2 succeeded; continue to purchase count & cum recharge.
	case storage.RechargeSettleReplay:
		log.Printf("[RECHARGE] uid=%d 10116 幂等回放: %q seq=%d", uid, req.OutTradeNo, settledOrder.Seq)
		goodsPb, itemID, payAmount, payNum, num := h.buildEndRechargeMeta(uid, settledOrder, mc, isMC, false)
		rsp, merr := pb.MarshalEndRechargeS2CFull(&pb.EndRechargeFullS2C{
			ErrorCode:  int32(pb.ErrorEnum_ErrorEnum_Success),
			StoreID:    settledOrder.StoreID,
			Goods:      goodsPb,
			Num:        num,
			ItemID:     itemID,
			OutTradeNo: req.OutTradeNo,
			Status:     2,
			InfoRaw:    emptyPlayerChangeInfo(),
			PayAmount:  payAmount,
			PayNum:     payNum,
		})
		return rsp, nil, merr
	default:
		rsp, merr := pb.MarshalEndRechargeS2C(int32(pb.ErrorEnum_ErrorEnum_FAIL), "", 0, nil, emptyPlayerChangeInfo())
		return rsp, nil, merr
	}

	// Only executed once per order after atomic RechargeSettleOK: record purchase count and
	// cumulative recharge before emitting EndRecharge_S2C so replays never double-count.
	goodsPb, itemID, payAmount, payNum, num := h.buildEndRechargeMeta(uid, settledOrder, mc, isMC, true)
	cumAmount := int64(payAmount)
	if cumAmount <= 0 && isMC && mc != nil && mc.PaymentID > 0 {
		if payCfg, pok := h.paymentCfg(mc.PaymentID); pok && payCfg != nil {
			cumAmount = int64(payCfg.FalseCost)
		}
	}
	if cumAmount > 0 {
		h.store.RecordCumRecharge(int64(uid), cumAmount, storage.ActExtNow())
	}

	infoBytes := h.buildRechargeChangeInfo(uid, before, grantRes)
	var outRewards []*pb.Reward
	if grantRes != nil {
		outRewards = grantRes.Rewards
	}

	log.Printf("[RECHARGE] uid=%d 10116 结算完成: %q kind=%d goodId=%d rewards=%d cumAmount=%d",
		uid, req.OutTradeNo, settledOrder.Kind, settledOrder.GoodID, len(outRewards), cumAmount)
	rsp, merr := pb.MarshalEndRechargeS2CFull(&pb.EndRechargeFullS2C{
		ErrorCode:  int32(pb.ErrorEnum_ErrorEnum_Success),
		StoreID:    settledOrder.StoreID,
		Goods:      goodsPb,
		Num:        num,
		ItemID:     itemID,
		OutTradeNo: req.OutTradeNo,
		Status:     2,
		Rewards:    outRewards,
		InfoRaw:    infoBytes,
		PayAmount:  payAmount,
		PayNum:     payNum,
	})
	return rsp, pushes, merr
}

func (h *RechargeHandler) buildEndRechargeMeta(uid int32, order *model.RechargeOrder, mc *config.MonthCardDataEntry, isMC, countPurchase bool) (goodsPb *pb.Goods, itemID, payAmount, payNum, num int32) {
	if order == nil {
		return nil, 0, 0, 0, 0
	}
	if order.GoodID > 0 {
		if h.cfg != nil {
			if goods, gok := h.cfg.GetGoods(order.GoodID); gok && goods != nil {
				itemID = goods.ItemID
				newBuy := int32(0)
				if order.StoreID > 0 {
					cycle := storage.PurchaseCycleOf(goods.RefreshType)
					newBuy = h.store.PurchaseCountForCycle(uid, order.StoreID, order.GoodID, cycle)
					if countPurchase && goods.Times > 0 {
						if added, ok := h.store.TryAddPurchaseCountWithCycle(uid, order.StoreID, order.GoodID, 1, goods.Times, cycle); !ok {
							log.Printf("[RECHARGE] uid=%d 10116 已发货但限购已满: store=%d goods=%d times=%d",
								uid, order.StoreID, order.GoodID, goods.Times)
						} else {
							newBuy = added
						}
					}
				}
				paymentID := int32(0)
				if isMC && mc != nil && mc.PaymentID > 0 {
					paymentID = mc.PaymentID
				} else if order.ID > 0 {
					if h.hasPayment(order.ID) {
						paymentID = order.ID
					}
				}
				goodsPb = &pb.Goods{
					ID:       goods.ID,
					Position: order.Pos,
					BuyNum:   newBuy,
					Sort:     goods.Sort,
					PayMent:  paymentID,
					DisCount: 100,
				}
			}
		}
		if goodsPb == nil {
			goodsPb = &pb.Goods{
				ID:       order.GoodID,
				Position: order.Pos,
				PayMent:  order.ID,
				DisCount: 100,
			}
		}
	}
	if itemID == 0 && isMC && mc != nil {
		itemID = mc.ID
	}
	if order.ID > 0 {
		if payCfg, pok := h.paymentCfg(order.ID); pok && payCfg != nil {
			payAmount = payCfg.FalseCost
			payNum = 1
		}
	}
	if order.Kind == 1 {
		num = 1
	}
	return goodsPb, itemID, payAmount, payNum, num
}

func (h *RechargeHandler) paymentCfg(id int32) (*config.PaymentDataEntry, bool) {
	if h != nil && h.cfg != nil {
		if p, ok := h.cfg.GetPayment(id); ok && p != nil {
			return p, true
		}
	}
	return config.GetPaymentData(id)
}

func (h *RechargeHandler) hasPayment(id int32) bool {
	_, ok := h.paymentCfg(id)
	return ok
}

func (h *RechargeHandler) resolveMonthCardForOrder(order *model.RechargeOrder) (*config.MonthCardDataEntry, bool) {
	if order == nil {
		return nil, false
	}
	if order.GoodID > 0 {
		if h != nil && h.cfg != nil {
			if mc, ok := h.cfg.GetMonthCardByGoodsID(order.GoodID); ok && mc != nil {
				return mc, true
			}
		}
		if mc, ok := config.GetMonthCardByGoodsID(order.GoodID); ok && mc != nil {
			return mc, true
		}
		if h != nil && h.cfg != nil {
			if goods, ok := h.cfg.GetGoods(order.GoodID); ok && goods != nil {
				if mc, ok2 := h.cfg.GetMonthCard(goods.ItemID); ok2 && mc != nil {
					return mc, true
				}
				if mc, ok2 := config.GetMonthCardData(goods.ItemID); ok2 && mc != nil {
					return mc, true
				}
			}
		}
	}
	if order.ID > 0 {
		if h != nil && h.cfg != nil {
			if mc, ok := h.cfg.GetMonthCardByPaymentID(order.ID); ok && mc != nil {
				return mc, true
			}
		}
		if mc, ok := config.GetMonthCardByPaymentID(order.ID); ok && mc != nil {
			return mc, true
		}
	}
	return nil, false
}

func (h *RechargeHandler) buildRechargeTypedReward(defID, count int32) *pb.Reward {
	if h.cfg != nil {
		if show, ok := h.cfg.GetItemShow(defID); ok && show != nil {
			return &pb.Reward{
				DefId:   proto.Int32(defID),
				Count:   proto.Int32(count),
				Type:    proto.Int32(show.Type),
				Quality: proto.Int32(show.Quality),
			}
		}
	}
	return &pb.Reward{DefId: proto.Int32(defID), Count: proto.Int32(count)}
}

func (h *RechargeHandler) monthCardRewardSlices(mc *config.MonthCardDataEntry) (buyRw, dailyRw []*pb.Reward) {
	if mc == nil {
		return nil, nil
	}
	for _, rw := range mc.BuyReward {
		if rw.ItemID > 0 && rw.RewardNum > 0 {
			buyRw = append(buyRw, h.buildRechargeTypedReward(rw.ItemID, rw.RewardNum))
		}
	}
	for _, rw := range mc.DailyReward {
		if rw.ItemID > 0 && rw.RewardNum > 0 {
			dailyRw = append(dailyRw, h.buildRechargeTypedReward(rw.ItemID, rw.RewardNum))
		}
	}
	return buyRw, dailyRw
}

// orderRewardsForPlayer resolves GoodsData + optional Optiongift choices for a recharge order.
func (h *RechargeHandler) orderRewardsForPlayer(uid int32, order *model.RechargeOrder) []*pb.Reward {
	if order == nil || h.cfg == nil || order.GoodID <= 0 {
		return nil
	}
	goods, ok := h.cfg.GetGoods(order.GoodID)
	if !ok || goods == nil {
		log.Printf("[RECHARGE] 订单 goodId=%d 不在 GoodsData，按无奖励结算", order.GoodID)
		return nil
	}
	out := make([]*pb.Reward, 0, 4)
	if goods.ItemID > 0 && goods.ItemAmount > 0 {
		if opt, isOpt := config.GetOptionGift(goods.ItemID); isOpt && uid > 0 {
			if choices, hasChoices := h.store.GetOptionGiftChoices(uid, goods.ID); hasChoices && len(choices) == len(opt.OptionReward) {
				if opt.BuyRewardID > 0 && opt.BuyRewardCount > 0 {
					out = append(out, h.buildRechargeTypedReward(opt.BuyRewardID, opt.BuyRewardCount*goods.ItemAmount))
				}
				for slotIdx, pk := range choices {
					if row, rok := h.cfg.RewardPoolRowByID(pk); rok && row != nil && row.PoolID == opt.OptionReward[slotIdx] && row.RewardID > 0 && row.RewardValue > 0 {
						out = append(out, h.buildRechargeTypedReward(row.RewardID, row.RewardValue*goods.ItemAmount))
					}
				}
			} else {
				out = append(out, h.buildRechargeTypedReward(goods.ItemID, goods.ItemAmount))
			}
		} else {
			out = append(out, h.buildRechargeTypedReward(goods.ItemID, goods.ItemAmount))
		}
	}
	if goods.ExtraItemID > 0 && goods.ExtraItem > 0 {
		out = append(out, h.buildRechargeTypedReward(goods.ExtraItemID, goods.ExtraItem))
	}
	return out
}

type rechargeDeltaSnapshot struct {
	currencies map[int32]int32
	items      map[int32]int32
	level      int32
	curExp     int32
}

func rechargeTrackedCurrencyIDs() []int32 {
	base := []int32{
		pb.CoinGold, pb.CoinDiamond, pb.CoinVDiamond, pb.CoinStrength,
		pb.CoinTicket, pb.CoinTrainingExp, pb.CoinResearchTicket,
		pb.CoinWeeklyBossSample, pb.CoinSkipTicket,
		pb.CoinSpecialTicket, pb.CoinAgRecruitBook, pb.CoinPassExp,
	}
	out := make([]int32, 0, len(base)+len(pb.ExtraCurrencyIDs))
	out = append(out, base...)
	out = append(out, pb.ExtraCurrencyIDs...)
	return out
}

func (h *RechargeHandler) snapshotRechargeState(uid int32) rechargeDeltaSnapshot {
	snap := rechargeDeltaSnapshot{
		currencies: map[int32]int32{},
		items:      map[int32]int32{},
	}
	if h.store == nil || uid <= 0 {
		return snap
	}
	for _, cid := range rechargeTrackedCurrencyIDs() {
		snap.currencies[cid] = h.store.CurrencyBalance(uid, cid)
	}
	if items, ok := h.store.PlayerItemSnapshot(uid); ok {
		for _, it := range items {
			if it != nil {
				snap.items[it.ID] = it.Count
			}
		}
	}
	if lv, cur, _, ok := h.store.PlayerLevelExpSnapshot(uid); ok {
		snap.level, snap.curExp = lv, cur
	}
	return snap
}

func (h *RechargeHandler) buildRechargeChangeInfo(uid int32, before rechargeDeltaSnapshot, grantRes *storage.GrantResult) []byte {
	after := h.snapshotRechargeState(uid)
	pc := &pb.PlayerChangeInfo{}

	nowMS := pb.NextSyncUpdateTimeMS()
	for _, cid := range rechargeTrackedCurrencyIDs() {
		if after.currencies[cid] != before.currencies[cid] {
			pc.Currency = append(pc.Currency, pb.PlayerChangeReward{
				DefID:      cid,
				Count:      after.currencies[cid],
				UpdateTime: nowMS,
			})
			if cid == pb.CoinStrength {
				if _, pt, ok := h.store.PowerSnapshot(uid); ok {
					pc.Power = game.BuildPowerInfo(after.currencies[cid], pt)
				}
			}
		}
	}
	if after.level != before.level || after.curExp != before.curExp {
		if lv, cur, max, ok := h.store.PlayerLevelExpSnapshot(uid); ok {
			pc.LevelInfo = &pb.LevelExp{
				Level:  proto.Int32(lv),
				CurExp: proto.Int32(cur),
				MaxExp: proto.Int32(max),
			}
			// DataManager.OnPayPlayerInfoChangeCallBack (DataManager.lua:4601) checks msg.powerInfo ~= nil alongside msg.levelInfo.
			if pc.Power == nil {
				if pw, pt, pok := h.store.PowerSnapshot(uid); pok {
					pc.Power = game.BuildPowerInfo(pw, pt)
				}
			}
		}
	}

	afterItems := map[int32]*model.PlayerItem{}
	if items, ok := h.store.PlayerItemSnapshot(uid); ok {
		for _, it := range items {
			if it != nil {
				afterItems[it.ID] = it
			}
		}
	}
	ids := make([]int32, 0, len(afterItems)+len(before.items))
	for id := range afterItems {
		ids = append(ids, id)
	}
	for id := range before.items {
		if _, ok := afterItems[id]; !ok {
			ids = append(ids, id)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		nowCnt := int32(0)
		ut := ""
		if it := afterItems[id]; it != nil {
			nowCnt = it.Count
			ut = it.UpdateTime
		}
		if nowCnt == before.items[id] {
			continue
		}
		if ut == "" {
			ut = pb.NextSyncUpdateTimeMS()
		}
		pc.Items = append(pc.Items, pb.PlayerChangeItem{
			ID:         id,
			Count:      nowCnt,
			UpdateTime: ut,
		})
	}

	if grantRes != nil {
		for _, eq := range grantRes.Equips {
			if ep := storage.EquipToPb(eq); ep != nil {
				pc.Equips = append(pc.Equips, ep)
			}
		}
		pc.ArmorGirls = append(pc.ArmorGirls, grantRes.ArmorGirls...)
		pc.SuperCatBalls = append(pc.SuperCatBalls, game.SuperCatBallsToWire(grantRes.SuperCatBalls)...)
		for _, fid := range grantRes.Fashions {
			if owner, ok := config.ResolveFashionOwner(fid); ok && owner > 0 {
				pc.ArmorGirlFashions = append(pc.ArmorGirlFashions, &pb.ArmorGirlFashion{
					ArmorGirlId: proto.Int32(owner),
					Fashions:    []*pb.Fashion{{Id: proto.Int32(fid)}},
				})
			}
		}
		pc.HeadIcons = append(pc.HeadIcons, grantRes.HeadIcons...)
		pc.HeadIconFrames = append(pc.HeadIconFrames, grantRes.HeadFrames...)
		pc.NameCards = append(pc.NameCards, grantRes.NameCards...)
		pc.CommanderBGs = append(pc.CommanderBGs, grantRes.CommanderBGs...)
	}

	infoBytes, err := pb.MarshalPlayerChangeInfo(pc)
	if err != nil {
		log.Printf("[RECHARGE] uid=%d 10116 info 编码失败: %v", uid, err)
		return emptyPlayerChangeInfo()
	}
	return infoBytes
}

// emptyPlayerChangeInfo 编码一个空的 PLAYERCHANGEINFO_S2C（EndRecharge_S2C.info 用）。
//
// 为什么必须发一个空包而不是省略字段：客户端成功分支直接把它交给
// DataManager.OnPayPlayerInfoChangeCallBack（DataManager.lua:4593），该函数
// 第一行就取 msg.powerInfo，msg 为 nil 会 LuaException。
func emptyPlayerChangeInfo() []byte {
	b, err := pb.MarshalPlayerChangeInfo(&pb.PlayerChangeInfo{})
	if err != nil {
		return nil
	}
	return b
}

// changeRewards 把存储层返回的货币增量转成 10011 载荷元素。
func changeRewards(in []*pb.PlayerChangeReward) []pb.PlayerChangeReward {
	if len(in) == 0 {
		return nil
	}
	out := make([]pb.PlayerChangeReward, 0, len(in))
	for _, r := range in {
		if r == nil {
			continue
		}
		out = append(out, pb.PlayerChangeReward{DefID: r.DefID, Count: r.Count, UpdateTime: r.UpdateTime})
	}
	return out
}

// BuildGetRechargeItemPush 生成 10117 GetRechargeItem_S2C_Push 载荷（最近一笔订单号）。
//
// 没有订单（玩家从未下单）时返回 nil —— 表示"无内容可推"，调用方不得把 nil 当空包发出。
func (h *RechargeHandler) BuildGetRechargeItemPush(uid int32) ([]byte, error) {
	order, ok := h.store.LatestRechargeOrder(uid)
	if !ok || order == nil || order.OutTradeNo == "" {
		return nil, nil
	}
	return pb.MarshalGetRechargeItemPush(order.OutTradeNo)
}
