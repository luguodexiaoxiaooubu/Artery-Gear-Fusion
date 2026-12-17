// 手工编解码：3002 BuyGoods / 10022 UseItem 及其嵌套 GOODS / STORE。
//
// 为什么手写：client_dump/protos 里 GOODS / STORE 只被引用、没有 message 声明，
// protoc 生成物里也不存在；BuyGoods / UseItem 同理未生成。字段号逐字取自
// PlayerAndMall.proto（BuyGoods:294 / BuyGoods_S2C:302 / UseItem:489 /
// UseItem_S2C:494）与 Msg.proto 的 GOODS/STORE 定义，禁止凭记忆改。
package pb

import (
	"fmt"

	"google.golang.org/protobuf/proto"
)

// CmdBuyGoods 是 3002 HTTP 命令。
const CmdBuyGoods int32 = 3002

// Goods 对应客户端 GOODS（Msg.proto，字段 1..15）。
//
//	message GOODS {
//	  required int32 id = 1;            required int32 position = 2;
//	  optional int32 buyNum = 3;        optional int32 disCount = 4;
//	  optional int32 time = 5;          optional int32 payMent = 6;
//	  optional int32 sort = 7;          optional bool giftIconHide = 8;
//	  optional int32 giftSellStartTime = 9; optional int32 giftType = 10;
//	  optional int32 entryNum = 11;     optional int32 goldenEntryNum = 12;
//	  optional int32 qualityLevel = 13; optional int32 suitId = 14;
//	  optional int32 star = 15;
//	}
type Goods struct {
	ID                int32
	Position          int32 // 客户端 0 基：StoreDataManager.AddData 内部会 +1
	BuyNum            int32
	DisCount          int32
	Time              int32
	PayMent           int32
	Sort              int32
	GiftIconHide      bool
	GiftSellStartTime int32
	GiftType          int32
	EntryNum          int32
	GoldenEntryNum    int32
	QualityLevel      int32
	SuitID            int32
	Star              int32
}

// Store 对应客户端 STORE（Msg.proto）。
type Store struct {
	ID            int32
	RefreshTimes  int32
	UnixTs        int32
	GoodsList     []*Goods
	RedPoint      bool
	StartTime     int32
	EndTime       int32
	BonusRate     int32
	IsBonus       bool
	SectionIDPool []int32
	// DbTimes 是字段 11：该店「已用刷新次数」。
	//
	// 客户端 UIStoreCtrl.lua:6103/6113 直接当已用次数读：
	//   local dbTimes = mStoreDatas[mCurrentStoreId].dbTimes
	//   RandomTimeFree = refreshTimes[2] - refreshTimes[1] - dbTimes - 1
	//   local nowTime = biglimit - dbTimes
	// 字段号取自客户端 pb 描述符 Msg_pb.lua:6014（.msg.Store.dbTimes = 11）。
	DbTimes int32
	// GoldShowType 是字段 12（.msg.Store.goldShowType，Msg_pb.lua:6024），
	// 客户端无消费点，为字段完整性保留、恒发 0。
	GoldShowType int32
}

func goodsToProto(g *Goods) *MsgGoods {
	if g == nil {
		return nil
	}
	out := &MsgGoods{
		Id:                proto.Int32(g.ID),
		Position:          proto.Int32(g.Position),
		BuyNum:            proto.Int32(g.BuyNum),
		DisCount:          proto.Int32(g.DisCount),
		Time:              proto.Int32(g.Time),
		PayMent:           proto.Int32(g.PayMent),
		Sort:              proto.Int32(g.Sort),
		GiftSellStartTime: proto.Int32(g.GiftSellStartTime),
		GiftType:          proto.Int32(g.GiftType),
		EntryNum:          proto.Int32(g.EntryNum),
		GoldenEntryNum:    proto.Int32(g.GoldenEntryNum),
		QualityLevel:      proto.Int32(g.QualityLevel),
		SuitId:            proto.Int32(g.SuitID),
		Star:              proto.Int32(g.Star),
	}
	if g.GiftIconHide {
		out.GiftIconHide = proto.Int32(1)
	}
	return out
}

func storeToProto(s *Store) *MsgStore {
	if s == nil {
		return nil
	}
	out := &MsgStore{
		Id:            proto.Int32(s.ID),
		RefreshTimes:  proto.Int32(s.RefreshTimes),
		UnixTs:        proto.Int32(s.UnixTs),
		StartTime:     proto.Int32(s.StartTime),
		EndTime:       proto.Int32(s.EndTime),
		BonusRate:     proto.Int32(s.BonusRate),
		SectionIdPool: s.SectionIDPool,
		DbTimes:       proto.Int32(s.DbTimes),
	}
	for _, g := range s.GoodsList {
		if pg := goodsToProto(g); pg != nil {
			out.GoodsList = append(out.GoodsList, pg)
		}
	}
	if s.RedPoint {
		out.RedPoint = proto.Bool(true)
	}
	if s.IsBonus {
		out.IsBonus = proto.Int32(1)
	}
	if s.GoldShowType != 0 {
		out.GoldShowType = proto.Int32(s.GoldShowType)
	}
	return out
}

func marshalGoods(g *Goods) ([]byte, error) {
	if g == nil {
		return nil, nil
	}
	return proto.Marshal(goodsToProto(g))
}

// TryMarshalStore 编码 STORE 并返回编码错误。
func TryMarshalStore(s *Store) ([]byte, error) {
	return proto.Marshal(storeToProto(s))
}

// MarshalStore 编码 STORE（3005 StoreAllList 与后续复用）。
func MarshalStore(s *Store) []byte {
	return marshalProtoOrLog("MarshalStore", storeToProto(s))
}

// BuyGoods 是 3002 请求体。
//
//	message BuyGoods {
//	  required int32 storeId = 1; required int32 position = 2;
//	  required int32 num = 3;     required int32 goodId = 4;
//	  required int32 currencyId = 5;
//	}
//
// 注意：客户端三处发送点（RequestCenter.lua:1029/1278/1369）从不设 currencyId，
// 因此 CurrencyID 允许缺失，服务端按 GoodsData.costId 定价。
type BuyGoods struct {
	StoreID    int32
	Position   int32 // 0 基
	Num        int32
	GoodID     int32
	CurrencyID int32
}

// GetStoreId / GetPosition / GetNum / GetGoodID / GetCurrencyID 是手写结构的
// 取值器：handler 侧统一用 Get 形式，缺失字段回零值（与生成代码一致）。
func (m *BuyGoods) GetStoreId() int32 {
	if m == nil {
		return 0
	}
	return m.StoreID
}
func (m *BuyGoods) GetPosition() int32 {
	if m == nil {
		return 0
	}
	return m.Position
}
func (m *BuyGoods) GetNum() int32 {
	if m == nil {
		return 0
	}
	return m.Num
}
func (m *BuyGoods) GetGoodID() int32 {
	if m == nil {
		return 0
	}
	return m.GoodID
}
func (m *UseItem) GetID() int32 {
	if m == nil {
		return 0
	}
	return m.ID
}
func (m *UseItem) GetNum() int32 {
	if m == nil {
		return 0
	}
	return m.Num
}

// UnmarshalBuyGoods 解析 3002 请求体。
func UnmarshalBuyGoods(data []byte) (*BuyGoods, error) {
	f, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	return &BuyGoods{
		StoreID:    f.Int32(1),
		Position:   f.Int32(2),
		Num:        f.Int32(3),
		GoodID:     f.Int32(4),
		CurrencyID: f.Int32(5),
	}, nil
}

// BuyGoods_S2C 是 3002 响应体。
//
//	message BuyGoods_S2C {
//	  required int32 errorCode = 1; optional int32 storeId = 2;
//	  optional GOODS goods = 3;     optional int32 num = 4;
//	  optional int32 extra1 = 5;    optional int32 extra2 = 6;
//	  repeated GOODS openGoodsList = 7; repeated REWARD rewards = 8;
//	  optional int32 payamount = 9;
//	}
type BuyGoodsS2C struct {
	ErrorCode    int32
	StoreID      int32
	Goods        *Goods
	Num          int32
	Extra1       int32
	Extra2       int32
	OpenGoods    []*Goods
	Rewards      []*Reward
	PayAmount    int32
	HasStore     bool // 是否下发 storeId（失败路径不必下发）
	HasGoods     bool
	HasNum       bool
	HasPayAmount bool
}

// MarshalBuyGoodsS2C 编码 3002 响应体。
func MarshalBuyGoodsS2C(m *BuyGoodsS2C) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("nil BuyGoodsS2C")
	}
	b := NewWireBuf(96)
	b.Varint(1, int64(m.ErrorCode))
	if m.HasStore || m.StoreID != 0 {
		b.Varint(2, int64(m.StoreID))
	}
	if m.HasGoods && m.Goods != nil {
		raw, err := marshalGoods(m.Goods)
		if err != nil {
			return nil, fmt.Errorf("marshal goods: %w", err)
		}
		b.Msg(3, raw)
	}
	if m.HasNum || m.Num != 0 {
		b.Varint(4, int64(m.Num))
	}
	if m.Extra1 != 0 {
		b.Varint(5, int64(m.Extra1))
	}
	if m.Extra2 != 0 {
		b.Varint(6, int64(m.Extra2))
	}
	for _, g := range m.OpenGoods {
		if g == nil {
			continue
		}
		raw, err := marshalGoods(g)
		if err != nil {
			return nil, fmt.Errorf("marshal openGoods: %w", err)
		}
		b.Msg(7, raw)
	}
	for _, r := range m.Rewards {
		if r == nil {
			continue
		}
		raw, err := proto.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("marshal rewards: %w", err)
		}
		b.Msg(8, raw)
	}
	if m.HasPayAmount || m.PayAmount != 0 {
		b.Varint(9, int64(m.PayAmount))
	}
	return b.Bytes(), nil
}

// UseItem 是 10022 请求体：message UseItem { required int32 id = 1; required int32 num = 2; }
type UseItem struct {
	ID  int32
	Num int32
}

// UnmarshalUseItem 解析 10022 请求体。
func UnmarshalUseItem(data []byte) (*UseItem, error) {
	f, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	return &UseItem{ID: f.Int32(1), Num: f.Int32(2)}, nil
}

// UseItem_S2C 是 10022 响应体：errorCode=1, rewards=2(repeated REWARD)。
type UseItemS2C struct {
	ErrorCode int32
	Rewards   []*Reward
}

// MarshalUseItemS2C 编码 10022 响应体。
func MarshalUseItemS2C(m *UseItemS2C) ([]byte, error) {
	if m == nil {
		return nil, fmt.Errorf("nil UseItemS2C")
	}
	b := NewWireBuf(64)
	b.Varint(1, int64(m.ErrorCode))
	for _, r := range m.Rewards {
		if r == nil {
			continue
		}
		raw, err := proto.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("marshal rewards: %w", err)
		}
		b.Msg(2, raw)
	}
	return b.Bytes(), nil
}

// UnmarshalTaskRewardRequest 解析 8002 请求体（repeated int32 taskId = 1）。
//
// GetTaskReward 是 protoc 生成物，直接用 proto.Unmarshal 即可；这里包一层
// 是为了让分发层三条协议写法一致，且允许空 body（客户端可能只发空包）。
func UnmarshalTaskRewardRequest(data []byte) (*GetTaskReward, error) {
	req := &GetTaskReward{}
	if len(data) == 0 {
		return req, nil
	}
	if err := proto.Unmarshal(data, req); err != nil {
		return nil, err
	}
	return req, nil
}
