// M03 商店/礼包域（3004/3006/3009/3010/3011/3012/3013/3014）：
// 3006/3009/3011/3012/3013/3014 与 3010 部分字段委托 Activity.pb.go / Pass.pb.go / Msg.pb.go；
// 3004 StoreListPush 原型缺失于 MsgPush.proto，3010 RechargeXls.goodsId 保持 int32 线格式兼容。
package pb

import (
	"fmt"

	"google.golang.org/protobuf/proto"
)

// PushGiftWire = PUSHGIFT{id=1, refreshTime=2}。
type PushGiftWire struct {
	ID          int32
	RefreshTime int32
}

// ManyPackWire = MANYPACKBEAN{id=1, day=2, nextGetTime=3, repeated REWARD reward=4}。
type ManyPackWire struct {
	ID          int32
	Day         int32
	NextGetTime int32
	Rewards     []*RewardWire
}

// SetItemWire = SETITEM{pos=1, rewardId=2}。
type SetItemWire struct {
	Pos      int32
	RewardID int32
}

// GetItemWire = GETITEM{id=1, num=2, rewardId=3}。
type GetItemWire struct {
	ID       int32
	Num      int32
	RewardID int32
}

// GetRewardPoolWire = GETREWARDPOOL{rewardPoolId=1, repeated GETITEM item=2}。
type GetRewardPoolWire struct {
	RewardPoolID int32
	Items        []*GetItemWire
}

// SetGoodsReq = SetGoods{id=1, repeated SETITEM item=2}。
type SetGoodsReq struct {
	ID    int32
	Items []*SetItemWire
}

// GetGoodsReq = GetGoods{repeated int32 rewardPoolId=1}。
type GetGoodsReq struct {
	RewardPoolIDs []int32
}

// BeginPackReq = BeginPack{repeated int32 packIdList=1}。
type BeginPackReq struct {
	PackIDs []int32
}

func marshalPushGift(g *PushGiftWire) ([]byte, error) {
	if g == nil {
		return nil, nil
	}
	return proto.Marshal(&PushGift{
		Id:          proto.Int32(g.ID),
		RefreshTime: proto.Int32(g.RefreshTime),
	})
}

// MarshalPushPackPush 编码 3009 PushPackPush{repeated PUSHGIFT pushGiftList=1}。
func MarshalPushPackPush(gifts []*PushGiftWire) ([]byte, error) {
	var list []*PushGift
	for _, g := range gifts {
		if g == nil {
			continue
		}
		list = append(list, &PushGift{
			Id:          proto.Int32(g.ID),
			RefreshTime: proto.Int32(g.RefreshTime),
		})
	}
	return proto.Marshal(&PushPackPush{PushGiftList: list})
}

// MarshalClearPushPackPush 编码 3011 clearPushPack_S2C_Push{repeated int32 ids=1}。
func MarshalClearPushPackPush(ids []int32) ([]byte, error) {
	if len(ids) == 0 {
		return nil, fmt.Errorf("pb: clearPushPack 无 ids")
	}
	return proto.Marshal(&ClearPushPack_S2C_Push{Ids: ids})
}

// MarshalStoreListPush 编码 3004 StoreListPush{repeated STORE store=1}。
func MarshalStoreListPush(stores []*Store) ([]byte, error) {
	b := NewWireBuf(64 + 64*len(stores))
	n := 0
	for _, s := range stores {
		if s == nil {
			continue
		}
		raw, err := TryMarshalStore(s)
		if err != nil {
			return nil, fmt.Errorf("pb: StoreList marshal store %d: %w", s.ID, err)
		}
		if len(raw) == 0 {
			continue
		}
		b.Msg(1, raw)
		n++
	}
	if n == 0 {
		return nil, fmt.Errorf("pb: StoreList 推送无 store")
	}
	return b.Bytes(), nil
}

// MarshalMonthCardPush 编码 3006 MonthCardPush{id=1,day=2,nextGetTime=3,needOpen=4,firstBuy=5,reward=6}。
func MarshalMonthCardPush(cardID, day, nextGetTime int32, needOpen bool, needOpenSet bool, firstBuy bool, rewards []*RewardWire) ([]byte, error) {
	m := &MonthCardPush{
		Id:          proto.Int32(cardID),
		Day:         proto.Int32(day),
		NextGetTime: proto.Int32(nextGetTime),
		FirstBuy:    proto.Bool(firstBuy),
	}
	if needOpenSet {
		m.NeedOpen = proto.Bool(needOpen)
	}
	for _, r := range rewards {
		if r != nil {
			m.Reward = append(m.Reward, rewardWireToREWARD(r))
		}
	}
	return proto.Marshal(m)
}

// MarshalManyPackPush 编码 3012 ManyPack_S2C_Push{repeated MANYPACKBEAN pack=1}。
func MarshalManyPackPush(packs []*ManyPackWire) ([]byte, error) {
	var list []*ManyPackBean
	for _, p := range packs {
		if p == nil {
			continue
		}
		var rewards []*REWARD
		for _, r := range p.Rewards {
			if r != nil {
				rewards = append(rewards, rewardWireToREWARD(r))
			}
		}
		list = append(list, &ManyPackBean{
			Id:          proto.Int32(p.ID),
			Day:         proto.Int32(p.Day),
			NextGetTime: proto.Int32(p.NextGetTime),
			Reward:      rewards,
		})
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("pb: ManyPack 推送无 pack")
	}
	return proto.Marshal(&ManyPack_S2C_Push{Pack: list})
}

// UnmarshalSetGoodsReq 解析 3013 SetGoods。
func UnmarshalSetGoodsReq(data []byte) (*SetGoodsReq, error) {
	var m SetGoods
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	req := &SetGoodsReq{ID: m.GetId()}
	for _, it := range m.Item {
		req.Items = append(req.Items, &SetItemWire{
			Pos:      it.GetPos(),
			RewardID: it.GetRewardId(),
		})
	}
	return req, nil
}

// MarshalSetGoodsRsp 编码 3013 SetGoods_S2C{errorCode=1}。
func MarshalSetGoodsRsp(errorCode int32) []byte {
	return marshalProtoOrLog("MarshalSetGoodsRsp", &SetGoods_S2C{ErrorCode: proto.Int32(errorCode)})
}

// UnmarshalGetGoodsReq 解析 3014 GetGoods{repeated int32 rewardPoolId=1}。
func UnmarshalGetGoodsReq(data []byte) (*GetGoodsReq, error) {
	var m GetGoods
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &GetGoodsReq{RewardPoolIDs: m.RewardPoolId}, nil
}

// MarshalGetGoodsRsp 编码 3014 GetGoods_S2C{errorCode=1, repeated GETREWARDPOOL getRewardPool=2}。
func MarshalGetGoodsRsp(errorCode int32, pools []*GetRewardPoolWire) ([]byte, error) {
	var list []*GetRewardPool
	for _, p := range pools {
		if p == nil {
			continue
		}
		var items []*GetItem
		for _, it := range p.Items {
			if it == nil {
				continue
			}
			items = append(items, &GetItem{
				Id:       proto.Int32(it.ID),
				Num:      proto.Int32(it.Num),
				RewardId: proto.Int32(it.RewardID),
			})
		}
		list = append(list, &GetRewardPool{
			RewardPoolId: proto.Int32(p.RewardPoolID),
			Item:         items,
		})
	}
	return proto.Marshal(&GetGoods_S2C{
		ErrorCode:     proto.Int32(errorCode),
		GetRewardPool: list,
	})
}

// UnmarshalBeginPackReq 解析 3010 BeginPack{repeated int32 packIdList=1}。
func UnmarshalBeginPackReq(data []byte) (*BeginPackReq, error) {
	var m BeginPack
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &BeginPackReq{PackIDs: m.PackIdList}, nil
}
