// 家园族 14001/14002/14003/14005/14006/14007/14008/14009/14010/
// 14011/14012/14013/14015/14018/14019/14020/14021 包装，内部委托 Home.pb.go（protoc 生成）。
package pb

import (
	"log"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// 家园族 CmdID 别名（与 constants.go 的 Cmd_* 风格一致，类型须为 CmdEnum）。
const (
	Cmd_CatFactoryUpgrade          CmdEnum = CmdEnum_CmdEnum_CatFactoryUpgrade          // 14001
	Cmd_FurnishUpgrade             CmdEnum = CmdEnum_CmdEnum_FurnishUpgrade             // 14002
	Cmd_UpgradeCatFactoryFinish    CmdEnum = CmdEnum_CmdEnum_UpgradeCatFactoryFinish    // 14003
	Cmd_UpgradeResourceShip        CmdEnum = CmdEnum_CmdEnum_UpgradeResourceShip        // 14005
	Cmd_UpgradeResourceShipFinish  CmdEnum = CmdEnum_CmdEnum_UpgradeResourceShipFinish  // 14006
	Cmd_GetHomeInfo                CmdEnum = CmdEnum_CmdEnum_GetHomeInfo                // 14007
	Cmd_SetRoomArmorGirl           CmdEnum = CmdEnum_CmdEnum_SetRoomArmorGirl           // 14008
	Cmd_SetRoomFurnish             CmdEnum = CmdEnum_CmdEnum_SetRoomFurnish             // 14009
	Cmd_UnlockRoom                 CmdEnum = CmdEnum_CmdEnum_UnlockRoom                 // 14010
	Cmd_UnlockRoomPoint            CmdEnum = CmdEnum_CmdEnum_UnlockRoomPoint            // 14011
	Cmd_ReceiveHomeResource        CmdEnum = CmdEnum_CmdEnum_ReceiveHomeResource        // 14012
	Cmd_UpgradeHome                CmdEnum = CmdEnum_CmdEnum_UpgradeHome                // 14013
	Cmd_SetRoomFurnishSuit         CmdEnum = CmdEnum_CmdEnum_SetRoomFurnishSuit         // 14015
	Cmd_StartExpeditionMission     CmdEnum = CmdEnum_CmdEnum_StartExpeditionMission     // 14018
	Cmd_FinishExpeditionMission    CmdEnum = CmdEnum_CmdEnum_FinishExpeditionMission    // 14019
	Cmd_InterruptExpeditionMission CmdEnum = CmdEnum_CmdEnum_InterruptExpeditionMission // 14020
	Cmd_RestartExpeditionMission   CmdEnum = CmdEnum_CmdEnum_RestartExpeditionMission   // 14021
)

// CatFactoryInfoWire 是 CATFACTORYINFO 的线格式载体。
type CatFactoryInfoWire struct {
	Level            int32
	LastReceiveTime  int32
	State            int32
	UpgradeStartTime int32
	UpgradeEndTime   int32
	Exp              int32
	MaxLevel         int32
	Unlock           bool
}

// ResourceShipInfoWire 是 RESOURCESHIPINFO 的线格式载体。
type ResourceShipInfoWire struct {
	Level            int32
	LastReceiveTime  int32
	State            int32
	UpgradeStartTime int32
	UpgradeEndTime   int32
	Gold             int32
	Diamond          int32
	MaxLevel         int32
	Unlock           bool
}

// RoomInfoWire 是 ROOMINFO 的线格式载体。
type RoomInfoWire struct {
	ID                int32
	ArmorGirl         []int32
	MaxArmorGirlCount int32
	Suit              int32
}

// MasterShipWire 是 MASTERSHIP 的线格式载体。
type MasterShipWire struct {
	Rooms            []*RoomInfoWire
	Level            int32
	Unlock           bool
	Conformable      int32
	FurnishSuit      []int32
	TriggeredEventID []int32
}

// ExpeditionTeamWire 是 EXPEDITIONTEAM 的线格式载体。
type ExpeditionTeamWire struct {
	Slot        int32
	ArmorGirlID []int32
	LeaderID    int32
}

// ExpeditionMissionWire 是 EXPEDITIONMISSION 的线格式载体。
type ExpeditionMissionWire struct {
	MissionID    int32
	CompleteTime int32
	Team         *ExpeditionTeamWire
	Bonus        bool
	SlotID       int32
}

// ExpeditionAreaWire 是 EXPEDITIONAREA 的线格式载体。
type ExpeditionAreaWire struct {
	AreaID          int32
	Mission         []*ExpeditionMissionWire
	FinishedMission []int32
}

// ExpeditionShipInfoWire 是 EXPEDITIONSHIPINFO 的线格式载体。
type ExpeditionShipInfoWire struct {
	Level int32
	Exp   int32
	Area  []*ExpeditionAreaWire
}

// HomeInfoWire 是 HOMEINFO 的线格式载体（14007 的 required 载荷）。
type HomeInfoWire struct {
	CatFactoryInfo     *CatFactoryInfoWire
	ResourceShipInfo   *ResourceShipInfoWire
	MasterShip         *MasterShipWire
	ExpeditionShipInfo *ExpeditionShipInfoWire
}

// RewardWire 是 REWARD 的线格式载体（Msg.proto:301-310）。
type RewardWire struct {
	DefID      int32
	Count      int32
	IsNew      bool
	Extral     int32
	Type       int32
	Sold       bool
	Quality    int32
	UpdateTime string
}

// ArmorGirlInfoWire 是 ARMORGIRLINFO 在远征回包里的最小镜像。
type ArmorGirlInfoWire struct {
	Raw []byte
}

func catFactoryToProto(w *CatFactoryInfoWire) *CatFactoryInfo {
	if w == nil {
		w = &CatFactoryInfoWire{}
	}
	return &CatFactoryInfo{
		Level:            proto.Int32(w.Level),
		LastReceiveTime:  proto.Int32(w.LastReceiveTime),
		State:            proto.Int32(w.State),
		UpgradeStartTime: proto.Int32(w.UpgradeStartTime),
		UpgradeEndTime:   proto.Int32(w.UpgradeEndTime),
		Exp:              proto.Int32(w.Exp),
		MaxLevel:         proto.Int32(w.MaxLevel),
		Unlock:           proto.Bool(w.Unlock),
	}
}

func resourceShipToProto(w *ResourceShipInfoWire) *ResourceShipInfo {
	if w == nil {
		w = &ResourceShipInfoWire{}
	}
	return &ResourceShipInfo{
		Level:            proto.Int32(w.Level),
		LastReceiveTime:  proto.Int32(w.LastReceiveTime),
		State:            proto.Int32(w.State),
		UpgradeStartTime: proto.Int32(w.UpgradeStartTime),
		UpgradeEndTime:   proto.Int32(w.UpgradeEndTime),
		Gold:             proto.Int32(w.Gold),
		Diamond:          proto.Int32(w.Diamond),
		MaxLevel:         proto.Int32(w.MaxLevel),
		Unlock:           proto.Bool(w.Unlock),
	}
}

func roomInfoToProto(w *RoomInfoWire) *RoomInfo {
	if w == nil {
		w = &RoomInfoWire{}
	}
	return &RoomInfo{
		Id:                proto.Int32(w.ID),
		ArmorGirl:         w.ArmorGirl,
		MaxArmorGirlCount: proto.Int32(w.MaxArmorGirlCount),
		Suit:              proto.Int32(w.Suit),
	}
}

func masterShipToProto(w *MasterShipWire) *MasterShip {
	if w == nil {
		w = &MasterShipWire{}
	}
	out := &MasterShip{
		Level:            proto.Int32(w.Level),
		Unlock:           proto.Bool(w.Unlock),
		Conformable:      proto.Int32(w.Conformable),
		FurnishSuit:      w.FurnishSuit,
		TriggeredEventId: w.TriggeredEventID,
	}
	for _, rm := range w.Rooms {
		out.Room = append(out.Room, roomInfoToProto(rm))
	}
	return out
}

func expeditionTeamToProto(w *ExpeditionTeamWire) *ExpeditionTeam {
	if w == nil {
		w = &ExpeditionTeamWire{}
	}
	return &ExpeditionTeam{
		Slot:        proto.Int32(w.Slot),
		ArmorGirlId: w.ArmorGirlID,
		LeaderId:    proto.Int32(w.LeaderID),
	}
}

func expeditionMissionToProto(w *ExpeditionMissionWire) *ExpeditionMission {
	if w == nil {
		w = &ExpeditionMissionWire{}
	}
	return &ExpeditionMission{
		MissionId:    proto.Int32(w.MissionID),
		CompleteTime: proto.Int32(w.CompleteTime),
		Team:         expeditionTeamToProto(w.Team),
		Bonus:        proto.Bool(w.Bonus),
		SlotId:       proto.Int32(w.SlotID),
	}
}

func expeditionAreaToProto(w *ExpeditionAreaWire) *ExpeditionArea {
	if w == nil {
		w = &ExpeditionAreaWire{}
	}
	out := &ExpeditionArea{
		AreaId:          proto.Int32(w.AreaID),
		FinishedMission: w.FinishedMission,
	}
	for _, m := range w.Mission {
		out.Mission = append(out.Mission, expeditionMissionToProto(m))
	}
	return out
}

func expeditionShipInfoToProto(w *ExpeditionShipInfoWire) *ExpeditionShipInfo {
	if w == nil {
		w = &ExpeditionShipInfoWire{}
	}
	out := &ExpeditionShipInfo{
		Level: proto.Int32(w.Level),
		Exp:   proto.Int32(w.Exp),
	}
	for _, a := range w.Area {
		out.Area = append(out.Area, expeditionAreaToProto(a))
	}
	return out
}

func homeInfoToProto(w *HomeInfoWire) *HomeInfo {
	if w == nil {
		w = &HomeInfoWire{}
	}
	return &HomeInfo{
		CatFactoryInfo:     catFactoryToProto(w.CatFactoryInfo),
		ResourceShipInfo:   resourceShipToProto(w.ResourceShipInfo),
		MasterShip:         masterShipToProto(w.MasterShip),
		ExpeditionShipInfo: expeditionShipInfoToProto(w.ExpeditionShipInfo),
	}
}

func rewardWiresToREWARDs(list []*RewardWire) []*REWARD {
	if len(list) == 0 {
		return nil
	}
	out := make([]*REWARD, 0, len(list))
	for _, r := range list {
		out = append(out, rewardWireToREWARD(r))
	}
	return out
}

func rawArmorGirlsToProto(list []*ArmorGirlInfoWire) []*ArmorGirlInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]*ArmorGirlInfo, 0, len(list))
	for _, ag := range list {
		var info ArmorGirlInfo
		if ag != nil && len(ag.Raw) > 0 {
			if err := protoUnmarshalPartial.Unmarshal(ag.Raw, &info); err != nil {
				log.Printf("[PB] rawArmorGirlsToProto failed: %v", err)
				continue
			}
		}
		out = append(out, &info)
	}
	return out
}

// ---- 编码 ----

// MarshalReward 编码 REWARD（required defId/count 恒写，其余非零才写）。
func MarshalReward(w *RewardWire) []byte {
	return marshalProtoOrLog("MarshalReward", rewardWireToREWARD(w))
}

// appendBoolField 写 bool 字段（0/1）。
func appendBoolField(b []byte, num protowire.Number, v bool) []byte {
	if v {
		return appendVarintField(b, num, 1)
	}
	return appendVarintField(b, num, 0)
}

// ---- 14001 ----

// MarshalUpgradeCatFactoryRsp 编码 14001 回包。
func MarshalUpgradeCatFactoryRsp(code int32, cat *CatFactoryInfoWire) []byte {
	return marshalProtoOrLog("MarshalUpgradeCatFactoryRsp", &UpgradeCatFactory_S2C{
		ErrorCode:  proto.Int32(code),
		CatFactory: catFactoryToProto(cat),
	})
}

// ---- 14002 ----

// FurnishUpgradeReq == FurnishUpgrade{ [roomId:1] [furnishId:2] }。
type FurnishUpgradeReq struct {
	RoomID    int32
	FurnishID int32
}

// ParseFurnishUpgradeReq 解码 14002 请求。
func ParseFurnishUpgradeReq(data []byte) (*FurnishUpgradeReq, error) {
	var m FurnishUpgrade
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &FurnishUpgradeReq{RoomID: m.GetRoomId(), FurnishID: m.GetFurnishId()}, nil
}

// ---- 14003 ----

// UpgradeCatFactoryFinishReq == UpgradeCatFactoryFinish{ ?type:1 }。
type UpgradeCatFactoryFinishReq struct {
	Type int32
}

// ParseUpgradeCatFactoryFinishReq 解码 14003 请求。
func ParseUpgradeCatFactoryFinishReq(data []byte) (*UpgradeCatFactoryFinishReq, error) {
	var m UpgradeCatFactoryFinish
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &UpgradeCatFactoryFinishReq{Type: m.GetType()}, nil
}

// MarshalUpgradeCatFactoryFinishRsp 编码 14003 回包。
func MarshalUpgradeCatFactoryFinishRsp(code int32, cat *CatFactoryInfoWire, rewards []*RewardWire, catFactoryExp uint32) []byte {
	return marshalProtoOrLog("MarshalUpgradeCatFactoryFinishRsp", &UpgradeCatFactoryFinish_S2C{
		ErrorCode:     proto.Int32(code),
		CatFactory:    catFactoryToProto(cat),
		Rewards:       rewardWiresToREWARDs(rewards),
		CatFactoryExp: proto.Uint32(catFactoryExp),
	})
}

// ---- 14005 / 14006 ----

// MarshalUpgradeResourceShipRsp 编码 14005 回包。
func MarshalUpgradeResourceShipRsp(code int32, ship *ResourceShipInfoWire) []byte {
	return marshalProtoOrLog("MarshalUpgradeResourceShipRsp", &UpgradeResourceShip_S2C{
		ErrorCode:        proto.Int32(code),
		ResourceShipInfo: resourceShipToProto(ship),
	})
}

// UpgradeResourceShipFinishReq == UpgradeResourceShipFinish{ ?type:1 }。
type UpgradeResourceShipFinishReq struct {
	Type int32
}

// ParseUpgradeResourceShipFinishReq 解码 14006 请求。
func ParseUpgradeResourceShipFinishReq(data []byte) (*UpgradeResourceShipFinishReq, error) {
	var m UpgradeResourceShipFinish
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &UpgradeResourceShipFinishReq{Type: m.GetType()}, nil
}

// MarshalUpgradeResourceShipFinishRsp 编码 14006 回包。
func MarshalUpgradeResourceShipFinishRsp(code int32, ship *ResourceShipInfoWire, rewards []*RewardWire, gold, diamond uint32) []byte {
	return marshalProtoOrLog("MarshalUpgradeResourceShipFinishRsp", &UpgradeResourceShipFinish_S2C{
		ErrorCode:           proto.Int32(code),
		ResourceShipInfo:    resourceShipToProto(ship),
		Rewards:             rewardWiresToREWARDs(rewards),
		ResourceShipGold:    proto.Uint32(gold),
		ResourceShipDiamond: proto.Uint32(diamond),
	})
}

// ---- 14007 ----

// MarshalGetHomeInfoRsp 编码 14007 回包。
func MarshalGetHomeInfoRsp(code int32, info *HomeInfoWire) []byte {
	return marshalProtoOrLog("MarshalGetHomeInfoRsp", &GetHomeInfo_S2C{
		ErrorCode: proto.Int32(code),
		HomeInfo:  homeInfoToProto(info),
	})
}

// ---- 14008 / 14009 / 14010 / 14011 ----

// SetRoomArmorGirlReq == SetRoomArmorGirl{ *armorGirl:1 [roomId:2] }。
type SetRoomArmorGirlReq struct {
	ArmorGirl []int32
	RoomID    int32
}

// ParseSetRoomArmorGirlReq 解码 14008 请求。
func ParseSetRoomArmorGirlReq(data []byte) (*SetRoomArmorGirlReq, error) {
	var m SetRoomArmorGirl
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &SetRoomArmorGirlReq{ArmorGirl: m.GetArmorGirl(), RoomID: m.GetRoomId()}, nil
}

// MarshalSetRoomArmorGirlRsp 编码 14008 回包 { [errorCode:1] *room:2 }。
func MarshalSetRoomArmorGirlRsp(code int32, rooms []*RoomInfoWire) []byte {
	msg := &SetRoomArmorGirl_S2C{ErrorCode: proto.Int32(code)}
	for _, rm := range rooms {
		msg.Room = append(msg.Room, roomInfoToProto(rm))
	}
	return marshalProtoOrLog("MarshalSetRoomArmorGirlRsp", msg)
}

// SetRoomFurnishReq == SetRoomFurnish{ *furniture:1 [roomId:2] }。
type SetRoomFurnishReq struct {
	Furniture []int32
	RoomID    int32
}

// ParseSetRoomFurnishReq 解码 14009 请求。
func ParseSetRoomFurnishReq(data []byte) (*SetRoomFurnishReq, error) {
	var m SetRoomFurnish
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &SetRoomFurnishReq{Furniture: m.GetFurniture(), RoomID: m.GetRoomId()}, nil
}

// UnlockRoomReq == UnlockRoom{ [roomId:1] }。
type UnlockRoomReq struct {
	RoomID int32
}

// ParseUnlockRoomReq 解码 14010 请求。
func ParseUnlockRoomReq(data []byte) (*UnlockRoomReq, error) {
	var m UnlockRoom
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &UnlockRoomReq{RoomID: m.GetRoomId()}, nil
}

// UnlockRoomPointReq == UnlockRoomPoint{ [roomId:1] [pointId:2] }。
type UnlockRoomPointReq struct {
	RoomID  int32
	PointID int32
}

// ParseUnlockRoomPointReq 解码 14011 请求。
func ParseUnlockRoomPointReq(data []byte) (*UnlockRoomPointReq, error) {
	var m UnlockRoomPoint
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &UnlockRoomPointReq{RoomID: m.GetRoomId(), PointID: m.GetPointId()}, nil
}

// MarshalRoomAckRsp 编码 14009/14010/14011 共用回包 { [errorCode:1] ?room:2 }。
func MarshalRoomAckRsp(code int32, room *RoomInfoWire) []byte {
	return marshalProtoOrLog("MarshalRoomAckRsp", &SetRoomFurnish_S2C{
		ErrorCode: proto.Int32(code),
		Room:      roomInfoToProto(room),
	})
}

// ---- 14012 ----

// ReceiveHomeResourceReq == ReceiveHomeResource{ [type:1] }。
type ReceiveHomeResourceReq struct {
	Type int32
}

// ParseReceiveHomeResourceReq 解码 14012 请求。
func ParseReceiveHomeResourceReq(data []byte) (*ReceiveHomeResourceReq, error) {
	var m ReceiveHomeResource
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &ReceiveHomeResourceReq{Type: m.GetType()}, nil
}

// MarshalReceiveHomeResourceRsp 编码 14012 回包。
func MarshalReceiveHomeResourceRsp(code int32, shipRewards, catRewards []*RewardWire,
	ship *ResourceShipInfoWire, cat *CatFactoryInfoWire,
	catFactoryExp, shipGold, shipDiamond uint32, firstTime bool) []byte {
	msg := &ReceiveHomeResource_S2C{
		ErrorCode:           proto.Int32(code),
		ResourceShipRewards: rewardWiresToREWARDs(shipRewards),
		CatFactoryRewards:   rewardWiresToREWARDs(catRewards),
		ResourceShipInfo:    resourceShipToProto(ship),
		CatFactory:          catFactoryToProto(cat),
		CatFactoryExp:       proto.Uint32(catFactoryExp),
		ResourceShipGold:    proto.Uint32(shipGold),
		ResourceShipDiamond: proto.Uint32(shipDiamond),
	}
	if firstTime {
		msg.FirstTime = proto.Bool(true)
	}
	return marshalProtoOrLog("MarshalReceiveHomeResourceRsp", msg)
}

// ---- 14013 ----

// UpgradeHomeReq == UpgradeHome{ *unlockRoom:1 }。
type UpgradeHomeReq struct {
	UnlockRoom []int32
}

// ParseUpgradeHomeReq 解码 14013 请求。
func ParseUpgradeHomeReq(data []byte) (*UpgradeHomeReq, error) {
	var m UpgradeHome
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &UpgradeHomeReq{UnlockRoom: m.GetUnlockRoom()}, nil
}

// MarshalUpgradeHomeRsp 编码 14013 回包 { ?errorCode:1 ?masterShip:2 }。
func MarshalUpgradeHomeRsp(code int32, ship *MasterShipWire) []byte {
	return marshalProtoOrLog("MarshalUpgradeHomeRsp", &UpgradeHome_S2C{
		ErrorCode:  proto.Int32(code),
		MasterShip: masterShipToProto(ship),
	})
}

// ---- 14015 ----

// SetRoomFurnishSuitReq == SetRoomFurnishSuit{ ?roomId:1 ?suitId:2 }。
type SetRoomFurnishSuitReq struct {
	RoomID int32
	SuitID int32
}

// ParseSetRoomFurnishSuitReq 解码 14015 请求。
func ParseSetRoomFurnishSuitReq(data []byte) (*SetRoomFurnishSuitReq, error) {
	var m SetRoomFurnishSuit
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &SetRoomFurnishSuitReq{RoomID: m.GetRoomId(), SuitID: m.GetSuitId()}, nil
}

// MarshalSetRoomFurnishSuitRsp 编码 14015 回包 { ?errorCode:1 ?roomInfo:2 }。
func MarshalSetRoomFurnishSuitRsp(code int32, room *RoomInfoWire) []byte {
	return marshalProtoOrLog("MarshalSetRoomFurnishSuitRsp", &SetRoomFurnishSuit_S2C{
		ErrorCode: proto.Int32(code),
		RoomInfo:  roomInfoToProto(room),
	})
}

// ---- 14018 ----

// StartExpeditionMissionReq == StartExpeditionMission。
type StartExpeditionMissionReq struct {
	SlotID      int32
	AreaID      int32
	MissionID   int32
	ArmorGirlID []int32
	LeaderID    int32
}

// ParseStartExpeditionMissionReq 解码 14018 请求。
func ParseStartExpeditionMissionReq(data []byte) (*StartExpeditionMissionReq, error) {
	var m StartExpeditionMission
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &StartExpeditionMissionReq{
		SlotID:      m.GetSlotId(),
		AreaID:      m.GetAreaId(),
		MissionID:   m.GetMissionId(),
		ArmorGirlID: m.GetArmorGirlId(),
		LeaderID:    m.GetLeaderId(),
	}, nil
}

// MarshalStartExpeditionMissionRsp 编码 14018 回包 { ?errorCode:1 ?mission:2 }。
func MarshalStartExpeditionMissionRsp(code int32, m *ExpeditionMissionWire) []byte {
	return marshalProtoOrLog("MarshalStartExpeditionMissionRsp", &StartExpeditionMission_S2C{
		ErrorCode: proto.Int32(code),
		Mission:   expeditionMissionToProto(m),
	})
}

// ---- 14019 / 14020 ----

// ExpeditionMissionIDReq == { ?missionId:3 }（14019/14020 共用，tag 3 不是 1）。
type ExpeditionMissionIDReq struct {
	MissionID int32
}

// ParseExpeditionMissionIDReq 解码 14019/14020 请求。
func ParseExpeditionMissionIDReq(data []byte) (*ExpeditionMissionIDReq, error) {
	var m FinishExpeditionMission
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &ExpeditionMissionIDReq{MissionID: m.GetMissionId()}, nil
}

// MarshalFinishExpeditionMissionRsp 编码 14019 回包。
func MarshalFinishExpeditionMissionRsp(code int32, reward, bonus []*RewardWire,
	missionID, exp int32, armorGirls []*ArmorGirlInfoWire, levelUp bool) []byte {
	return marshalProtoPartialOrLog("MarshalFinishExpeditionMissionRsp", &FinishExpeditionMission_S2C{
		ErrorCode:   proto.Int32(code),
		Reward:      rewardWiresToREWARDs(reward),
		BonusReward: rewardWiresToREWARDs(bonus),
		MissionId:   proto.Int32(missionID),
		Exp:         proto.Int32(exp),
		ArmorGirls:  rawArmorGirlsToProto(armorGirls),
		LevelUp:     proto.Bool(levelUp),
	})
}

// MarshalInterruptExpeditionMissionRsp 编码 14020 回包。
func MarshalInterruptExpeditionMissionRsp(code int32, missionID int32, armorGirls []*ArmorGirlInfoWire) []byte {
	return marshalProtoPartialOrLog("MarshalInterruptExpeditionMissionRsp", &InterruptExpeditionMission_S2C{
		ErrorCode:  proto.Int32(code),
		MissionId:  proto.Int32(missionID),
		ArmorGirls: rawArmorGirlsToProto(armorGirls),
	})
}

// ---- 14021 ----

// ExpeditionRestartInfoWire 是 EXPEDITIONRESTARTINFO（14021 finishInfos 元素）。
type ExpeditionRestartInfoWire struct {
	Reward      []*RewardWire
	BonusReward []*RewardWire
	MissionID   int32
	Exp         int32
	ArmorGirls  []*ArmorGirlInfoWire
	LevelUp     bool
	LeaderID    int32
}

func expeditionRestartInfoToProto(w *ExpeditionRestartInfoWire) *ExpeditionRestartInfo {
	if w == nil {
		w = &ExpeditionRestartInfoWire{}
	}
	return &ExpeditionRestartInfo{
		Reward:      rewardWiresToREWARDs(w.Reward),
		BonusReward: rewardWiresToREWARDs(w.BonusReward),
		MissionId:   proto.Int32(w.MissionID),
		Exp:         proto.Int32(w.Exp),
		ArmorGirls:  rawArmorGirlsToProto(w.ArmorGirls),
		LevelUp:     proto.Bool(w.LevelUp),
		LeaderId:    proto.Int32(w.LeaderID),
	}
}

// MarshalRestartExpeditionMissionRsp 编码 14021 回包。
func MarshalRestartExpeditionMissionRsp(code int32, finishInfos []*ExpeditionRestartInfoWire,
	missions []*ExpeditionMissionWire, beforeLevel, level int32, levelUp bool) []byte {
	msg := &RestartExpeditionMission_S2C{
		ErrorCode:   proto.Int32(code),
		BeforeLevel: proto.Int32(beforeLevel),
		Level:       proto.Int32(level),
		LevelUp:     proto.Bool(levelUp),
	}
	for _, fi := range finishInfos {
		msg.FinishInfos = append(msg.FinishInfos, expeditionRestartInfoToProto(fi))
	}
	for _, m := range missions {
		msg.Mission = append(msg.Mission, expeditionMissionToProto(m))
	}
	return marshalProtoPartialOrLog("MarshalRestartExpeditionMissionRsp", msg)
}
