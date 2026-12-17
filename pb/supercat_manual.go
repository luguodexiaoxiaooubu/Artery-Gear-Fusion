package pb

// 委托生成结构体，来源 Cmd 4055-4058（PlayerAndMall.pb.go / ArmorGirlAndEquip.pb.go）。

import (
	"google.golang.org/protobuf/proto"
)

// CmdID 对应 CmdDefine.proto:
// SuperCatBallWire 是 SUPERCATBALL 的纯线格式载体。
// 存储模型到该结构的转换属于业务层，pb 包不感知 model。
type SuperCatBallWire struct {
	ID         int32
	TableID    int32
	AgID       int32
	Enhanced   int32
	Exp        int32
	Time       int32
	Lock       bool
	Star       int32
	UpdateTime string
	Mark       int32
}

func superCatBallToProto(scb *SuperCatBallWire) *SuperCatBall {
	if scb == nil {
		return nil
	}
	updateTime := scb.UpdateTime
	if updateTime == "" {
		updateTime = "0"
	}
	return &SuperCatBall{
		Id:         proto.Int32(scb.ID),
		TableId:    proto.Int32(scb.TableID),
		AgId:       proto.Int32(scb.AgID),
		Enhanced:   proto.Int32(scb.Enhanced),
		Exp:        proto.Int32(scb.Exp),
		Time:       proto.Int32(scb.Time),
		Lock:       proto.Bool(scb.Lock),
		Star:       proto.Int32(scb.Star),
		UpdateTime: proto.String(updateTime),
		Mark:       proto.Int32(scb.Mark),
	}
}

func superCatBallFromProto(m *SuperCatBall) *SuperCatBallWire {
	if m == nil {
		return nil
	}
	return &SuperCatBallWire{
		ID:         m.GetId(),
		TableID:    m.GetTableId(),
		AgID:       m.GetAgId(),
		Enhanced:   m.GetEnhanced(),
		Exp:        m.GetExp(),
		Time:       m.GetTime(),
		Lock:       m.GetLock(),
		Star:       m.GetStar(),
		UpdateTime: m.GetUpdateTime(),
		Mark:       m.GetMark(),
	}
}

// MarshalSuperCatBall 编码 Msg.proto:940-951 规范的 SuperCatBall。
func MarshalSuperCatBall(scb *SuperCatBallWire) []byte {
	if scb == nil {
		return nil
	}
	return marshalProtoOrLog("MarshalSuperCatBall", superCatBallToProto(scb))
}

// ============================================================================
// 4055 AllSuperCatBall_S2C_Push
// ============================================================================

func MarshalAllSuperCatBallPush(catBalls []*SuperCatBallWire, size int32) ([]byte, error) {
	list := make([]*SuperCatBall, 0, len(catBalls))
	for _, scb := range catBalls {
		if scb != nil {
			list = append(list, superCatBallToProto(scb))
		}
	}
	return proto.Marshal(&AllSuperCatBall_S2C_Push{
		SuperCatBalls: list,
		Size:          proto.Int32(size),
	})
}

func UnmarshalAllSuperCatBallPush(data []byte) ([]*SuperCatBallWire, int32, error) {
	var m AllSuperCatBall_S2C_Push
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, 0, err
	}
	var catBalls []*SuperCatBallWire
	for _, scb := range m.SuperCatBalls {
		catBalls = append(catBalls, superCatBallFromProto(scb))
	}
	return catBalls, m.GetSize(), nil
}

// ============================================================================
// 4058 ArmorGirlWearAndTearCatBall
// ============================================================================

func MarshalArmorGirlWearAndTearCatBallReq(agID, catBallID int32) ([]byte, error) {
	return proto.Marshal(&ArmorGirlWearAndTearCatBall{
		ArmorGirlId:    proto.Int32(agID),
		SuperCatBallId: proto.Int32(catBallID),
	})
}

func UnmarshalArmorGirlWearAndTearCatBallReq(data []byte) (int32, int32, error) {
	var m ArmorGirlWearAndTearCatBall
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, 0, err
	}
	return m.GetArmorGirlId(), m.GetSuperCatBallId(), nil
}

func MarshalArmorGirlWearAndTearCatBallRsp(errorCode int32) ([]byte, error) {
	return proto.Marshal(&ArmorGirlWearAndTearCatBall_S2C{ErrorCode: proto.Int32(errorCode)})
}

func UnmarshalArmorGirlWearAndTearCatBallRsp(data []byte) (int32, error) {
	var m ArmorGirlWearAndTearCatBall_S2C
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetErrorCode(), nil
}

// ============================================================================
// 4056 SuperCatBallUpLevel
// ============================================================================

func MarshalSuperCatBallUpLevelReq(id int32, usedID []int32) ([]byte, error) {
	return proto.Marshal(&SuperCatBallUpLevel{
		Id:     proto.Int32(id),
		UsedId: usedID,
	})
}

func UnmarshalSuperCatBallUpLevelReq(data []byte) (int32, []int32, error) {
	var m SuperCatBallUpLevel
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetId(), m.UsedId, nil
}

func MarshalSuperCatBallUpLevelRsp(errorCode int32, old *SuperCatBallWire) ([]byte, error) {
	return proto.Marshal(&SuperCatBallUpLevel_S2C{
		ErrorCode: proto.Int32(errorCode),
		Old:       superCatBallToProto(old),
	})
}

func UnmarshalSuperCatBallUpLevelRsp(data []byte) (int32, *SuperCatBallWire, error) {
	var m SuperCatBallUpLevel_S2C
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetErrorCode(), superCatBallFromProto(m.Old), nil
}

// ============================================================================
// 4057 SuperCatBallUpStar
// ============================================================================

func MarshalSuperCatBallUpStarReq(id int32, usedID []int32) ([]byte, error) {
	return proto.Marshal(&SuperCatBallUpStar{
		Id:     proto.Int32(id),
		UsedId: usedID,
	})
}

func UnmarshalSuperCatBallUpStarReq(data []byte) (int32, []int32, error) {
	var m SuperCatBallUpStar
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetId(), m.UsedId, nil
}

func MarshalSuperCatBallUpStarRsp(errorCode int32, usedID []int32) ([]byte, error) {
	return proto.Marshal(&SuperCatBallUpStar_S2C{
		ErrorCode: proto.Int32(errorCode),
		UsedId:    usedID,
	})
}

func UnmarshalSuperCatBallUpStarRsp(data []byte) (int32, []int32, error) {
	var m SuperCatBallUpStar_S2C
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetErrorCode(), m.UsedId, nil
}
