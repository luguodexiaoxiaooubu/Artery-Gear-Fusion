package pb

import "fmt"

// Wire helpers added for systems_combat_20261118 (s1_shop_fashion).
// Matches client_dump/protos/Activity.proto:471-488 and PlayerAndMall.proto:380-392.

// RechargeXlsStringWire matches proto RechargeXls (Activity.proto:471-477):
//
//	required int32 id = 1;
//	required int32 falseCost = 3;
//	required string itemdes = 5;
//	required string goodsId = 6;
//	required string goodsName = 7;
type RechargeXlsStringWire struct {
	ID        int32
	FalseCost int32
	ItemDes   string
	GoodsID   string
	GoodsName string
}

// MarshalBeginPackRspWithRecharge encodes BeginPack_s2c (Cmd 3010) using string RechargeXls.goodsId.
func MarshalBeginPackRspWithRecharge(errorCode int32, gifts []*PushGiftWire, stores []*Store, items []*RechargeXlsStringWire) ([]byte, error) {
	b := NewWireBuf(64 + 128*len(stores) + 32*len(items))
	b.Varint(1, int64(errorCode))
	for _, g := range gifts {
		raw, err := marshalPushGift(g)
		if err != nil {
			return nil, fmt.Errorf("marshal pushGift: %w", err)
		}
		if len(raw) == 0 {
			continue
		}
		b.Msg(2, raw)
	}
	for _, s := range stores {
		if s == nil {
			continue
		}
		raw, err := TryMarshalStore(s)
		if err != nil {
			return nil, fmt.Errorf("marshal store %d: %w", s.ID, err)
		}
		if len(raw) == 0 {
			continue
		}
		b.Msg(3, raw)
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		inner := NewWireBuf(48)
		inner.Varint(1, int64(it.ID))
		inner.Varint(3, int64(it.FalseCost))
		inner.String(5, it.ItemDes)
		inner.String(6, it.GoodsID)
		inner.String(7, it.GoodsName)
		b.Msg(4, inner.Bytes())
	}
	return b.Bytes(), nil
}

// EndRechargeFullS2C encodes PlayerAndMall.proto:380-392 EndRecharge_S2C with all fields (1..11).
type EndRechargeFullS2C struct {
	ErrorCode  int32
	StoreID    int32
	Goods      *Goods
	Num        int32
	ItemID     int32
	OutTradeNo string
	Status     int32
	Rewards    []*Reward
	InfoRaw    []byte
	PayAmount  int32
	PayNum     int32
}

// MarshalEndRechargeS2CFull encodes 10116 EndRecharge_S2C with optional storeId, goods, num, itemId, payamount, paynum.
func MarshalEndRechargeS2CFull(rsp *EndRechargeFullS2C) ([]byte, error) {
	if rsp == nil {
		rsp = &EndRechargeFullS2C{}
	}
	b := make([]byte, 0, 64)
	b = appendVarintField(b, 1, rsp.ErrorCode)
	if rsp.StoreID > 0 {
		b = appendVarintField(b, 2, rsp.StoreID)
	}
	if rsp.Goods != nil {
		raw, err := marshalGoods(rsp.Goods)
		if err != nil {
			return nil, fmt.Errorf("marshal goods: %w", err)
		}
		b = appendMessageField(b, 3, raw)
	}
	if rsp.Num > 0 {
		b = appendVarintField(b, 4, rsp.Num)
	}
	if rsp.ItemID > 0 {
		b = appendVarintField(b, 5, rsp.ItemID)
	}
	if rsp.OutTradeNo != "" {
		b = appendStringField(b, 6, rsp.OutTradeNo)
	}
	b = appendVarintField(b, 7, rsp.Status)
	for _, rw := range rsp.Rewards {
		if rw == nil {
			continue
		}
		b = appendMessageField(b, 8, MarshalReward(&RewardWire{
			DefID: rw.GetDefId(),
			Count: rw.GetCount(),
		}))
	}
	if rsp.InfoRaw != nil {
		b = appendMessageField(b, 9, rsp.InfoRaw)
	}
	if rsp.PayAmount > 0 {
		b = appendVarintField(b, 10, rsp.PayAmount)
	}
	if rsp.PayNum > 0 {
		b = appendVarintField(b, 11, rsp.PayNum)
	}
	return b, nil
}
