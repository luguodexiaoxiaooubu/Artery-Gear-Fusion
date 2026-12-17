// M25 RTA 会话类协议（300001~300018）编解码包装，内部委托 RTA.pb.go。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// RTAPlayerLog 对应 PLAYERLOGINFO（server/name/guildName/head/icon/uid/rank/score 全 required）。
type RTAPlayerLog struct {
	Server       string
	Name         string
	GuildName    string
	Head         int32
	Icon         int32
	UID          int32
	Rank         int32
	Score        int32
	PlacementNum int32
}

func rtaPlayerLogToProto(v *RTAPlayerLog) *PlayerLogInfo {
	if v == nil {
		return nil
	}
	out := &PlayerLogInfo{
		Server:    proto.String(v.Server),
		Name:      proto.String(v.Name),
		GuildName: proto.String(v.GuildName),
		Head:      proto.Int32(v.Head),
		Icon:      proto.Int32(v.Icon),
		Uid:       proto.Int32(v.UID),
		Rank:      proto.Int32(v.Rank),
		Score:     proto.Int32(v.Score),
	}
	if v.PlacementNum > 0 {
		out.PlacementNum = proto.Int32(v.PlacementNum)
	}
	return out
}

func rtaPlayerLogsToProto(list []*RTAPlayerLog) []*PlayerLogInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]*PlayerLogInfo, 0, len(list))
	for _, p := range list {
		if pp := rtaPlayerLogToProto(p); pp != nil {
			out = append(out, pp)
		}
	}
	return out
}

// RTABattleLogEntry 对应 RTABATTLELOG（除 repeated 外全 required）。
type RTABattleLogEntry struct {
	Enemy        *RTAPlayerLog
	IsWin        int32
	IsFirstPick  bool
	MyTeam       []*RTAPickAG
	EnemyTeam    []*RTAPickAG
	MyBan        []int32
	EnemyBan     []int32
	BattleTime   int32
	Score        int32
	PlacementNum int32
}

// RTAHallOfFameEntry 对应 HALLOFFAME{seasonId=1, repeated PLAYERLOGINFO playerInfo=2}。
type RTAHallOfFameEntry struct {
	SeasonID int32
	Players  []*RTAPlayerLog
}

// ---- 请求解码 ----

// RTALoginReq 解码 300001 RTALogin（uid=1, server=2）。
func RTALoginReq(data []byte) (uid int32, server string, err error) {
	var m RTALogin
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, "", err
	}
	return m.GetUid(), m.GetServer(), nil
}

// RTAEnterRoomReq 解码 300003 RTAEnterRoom（roomId=1 int64）。
func RTAEnterRoomReq(data []byte) (int64, error) {
	var m RTAEnterRoom
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetRoomId(), nil
}

// RTAPreBanReq 解码 300007 RTAPreBan（roomId=1, banIds=2 repeated int32）。
func RTAPreBanReq(data []byte) (roomID int64, banIDs []int32, err error) {
	var m RTAPreBan
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetRoomId(), m.GetBanIds(), nil
}

// RTAPickReq 解码 300009 RTAPick（roomId=1, repeated PICKAGINFO agInfo=2）。
func RTAPickReq(data []byte) (roomID int64, picks []*RTAPickAG, err error) {
	var m RTAPick
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	for _, p := range m.GetAgInfo() {
		picks = append(picks, rtaPickAGFromProto(p))
	}
	return m.GetRoomId(), picks, nil
}

// RTABanReq 解码 300010 RTABan（roomId=1, agId=2）。
func RTABanReq(data []byte) (roomID int64, agID int32, err error) {
	var m RTABan
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, 0, err
	}
	return m.GetRoomId(), m.GetAgId(), nil
}

// RTAChangePositionReq 解码 300014 RTAChangePosition（roomId=1, repeated int32 agId=2）。
func RTAChangePositionReq(data []byte) (roomID int64, agIDs []int32, err error) {
	var m RTAChangePosition
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetRoomId(), m.GetAgId(), nil
}

// RTAExpressionReq 解码 300016 RTAExpression（name=1 string）。
func RTAExpressionReq(data []byte) (string, error) {
	var m RTAExpression
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return "", err
	}
	return m.GetName(), nil
}

// RTAPreliminaryReq 解码 300018 Preliminary（required PICKAGINFO agInfo=1）。
func RTAPreliminaryReq(data []byte) (*RTAPickAG, error) {
	var m Preliminary
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return rtaPickAGFromProto(m.AgInfo), nil
}

// ---- 响应编码 ----

// BuildRTAErrorS2C 编码只有 required errorCode 一条的回包。
func BuildRTAErrorS2C(errCode int32) []byte {
	return marshalProtoOrLog("BuildRTAErrorS2C", &RTACancelMatch_S2C{ErrorCode: proto.Int32(errCode)})
}

// BuildRTALoginS2C 编码 300001 回包（errorCode=1, inRoom=2）。
func BuildRTALoginS2C(errCode int32, inRoom bool) []byte {
	msg := &RTALogin_S2C{ErrorCode: proto.Int32(errCode)}
	if errCode == int32(Err_Success) {
		msg.InRoom = proto.Bool(inRoom)
	}
	return marshalProtoOrLog("BuildRTALoginS2C", msg)
}

// BuildRTAReconnectS2C 编码 300017 回包（status=1, time=2）。
func BuildRTAReconnectS2C(status, remain int32) []byte {
	return marshalProtoOrLog("BuildRTAReconnectS2C", &Reconnect_S2C{
		Status: proto.Int32(status),
		Time:   proto.Int32(remain),
	})
}

// BuildRTAExpressionS2C 编码 300016 回包（name=1, side=2）。
func BuildRTAExpressionS2C(name, side string) []byte {
	return marshalProtoOrLog("BuildRTAExpressionS2C", &RTAExpression_S2C{
		Name: proto.String(name),
		Side: proto.String(side),
	})
}

// BuildRTAPreliminaryPush 编码 300018 的推送形状（position=1, agInfo=2）。
func BuildRTAPreliminaryPush(position int32, pick *RTAPickAG) []byte {
	return marshalProtoPartialOrLog("BuildRTAPreliminaryPush", &Preliminary_S2C_Push{
		Position: proto.Int32(position),
		AgInfo:   rtaPickAGToProto(pick),
	})
}

// BuildGetBattleLogS2C 编码 300011 回包（errorCode=1, repeated battleLog=2）。
func BuildGetBattleLogS2C(errCode int32, logs []*RTABattleLogEntry) []byte {
	msg := &GetBattleLog_S2C{ErrorCode: proto.Int32(errCode)}
	for _, l := range logs {
		if l == nil {
			continue
		}
		msg.BattleLog = append(msg.BattleLog, &RTABattleLog{
			EnemyInfo:    rtaPlayerLogToProto(l.Enemy),
			IsWin:        proto.Int32(l.IsWin),
			IsFirstPick:  proto.Bool(l.IsFirstPick),
			MyTeam:       rtaPickAGsToProto(l.MyTeam),
			EnemyTeam:    rtaPickAGsToProto(l.EnemyTeam),
			MyBan:        l.MyBan,
			EnemyBan:     l.EnemyBan,
			BattleTime:   proto.Int32(l.BattleTime),
			Score:        proto.Int32(l.Score),
			PlacementNum: proto.Int32(l.PlacementNum),
		})
	}
	return marshalProtoPartialOrLog("BuildGetBattleLogS2C", msg)
}

// BuildGetRTARankListS2C 编码 300012 回包（errorCode=1, repeated PLAYERLOGINFO rankList=2）。
func BuildGetRTARankListS2C(errCode int32, list []*RTAPlayerLog) []byte {
	return marshalProtoOrLog("BuildGetRTARankListS2C", &GetRTARankList_S2C{
		ErrorCode: proto.Int32(errCode),
		RankList:  rtaPlayerLogsToProto(list),
	})
}

// BuildGetHallOfFameS2C 编码 300013 回包（errorCode=1, repeated HALLOFFAME hof=2）。
func BuildGetHallOfFameS2C(errCode int32, seasons []*RTAHallOfFameEntry) []byte {
	msg := &GetHallOfFame_S2C{ErrorCode: proto.Int32(errCode)}
	for _, s := range seasons {
		if s == nil {
			continue
		}
		msg.Hof = append(msg.Hof, &HallOfFame{
			SeasonId:   proto.Int32(s.SeasonID),
			PlayerInfo: rtaPlayerLogsToProto(s.Players),
		})
	}
	return marshalProtoOrLog("BuildGetHallOfFameS2C", msg)
}
