// M25 RTA（实时竞技场）编解码包装，内部委托 RTA.pb.go / PlayerAndMall.pb.go。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// RTAPlayerData 对应 RTAPLAYER（server/name/guildName/head/icon/uid/rank/score 全 required）。
type RTAPlayerData struct {
	Server       string
	Name         string
	GuildName    string
	Head         int32
	Icon         int32
	UID          int32
	Rank         int32
	Score        int32
	RecentBan    []int32
	PlacementNum int32
	PlacementAll int32
}

func rtaPlayerToProto(v *RTAPlayerData) *RTAPlayer {
	if v == nil {
		return nil
	}
	out := &RTAPlayer{
		Server:    proto.String(v.Server),
		Name:      proto.String(v.Name),
		GuildName: proto.String(v.GuildName),
		Head:      proto.Int32(v.Head),
		Icon:      proto.Int32(v.Icon),
		Uid:       proto.Int32(v.UID),
		Rank:      proto.Int32(v.Rank),
		Score:     proto.Int32(v.Score),
		RecentBan: v.RecentBan,
	}
	if v.PlacementNum > 0 {
		out.PlacementNum = proto.Int32(v.PlacementNum)
	}
	if v.PlacementAll > 0 {
		out.PlacementAll = proto.Int32(v.PlacementAll)
	}
	return out
}

// RTAPickAG 对应 PICKAGINFO（id/tableId/level/star/tech/exclWeapon/rank 全 required）。
type RTAPickAG struct {
	ID         int32
	TableID    int32
	Level      int32
	Star       int32
	Tech       int32
	ExclWeapon int32
	Rank       int32
	IsBan      bool
	FashionID  int32
}

func rtaPickAGToProto(v *RTAPickAG) *PickAGInfo {
	if v == nil {
		return nil
	}
	out := &PickAGInfo{
		Id:         proto.Int32(v.ID),
		TableId:    proto.Int32(v.TableID),
		Level:      proto.Int32(v.Level),
		Star:       proto.Int32(v.Star),
		Tech:       proto.Int32(v.Tech),
		ExclWeapon: proto.Int32(v.ExclWeapon),
		Rank:       proto.Int32(v.Rank),
	}
	if v.IsBan {
		out.IsBan = proto.Bool(true)
	}
	if v.FashionID > 0 {
		out.FashionId = proto.Int32(v.FashionID)
	}
	return out
}

func rtaPickAGsToProto(list []*RTAPickAG) []*PickAGInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]*PickAGInfo, 0, len(list))
	for _, p := range list {
		if pp := rtaPickAGToProto(p); pp != nil {
			out = append(out, pp)
		}
	}
	return out
}

func rtaPickAGFromProto(p *PickAGInfo) *RTAPickAG {
	if p == nil {
		return nil
	}
	return &RTAPickAG{
		ID:         p.GetId(),
		TableID:    p.GetTableId(),
		Level:      p.GetLevel(),
		Star:       p.GetStar(),
		Tech:       p.GetTech(),
		ExclWeapon: p.GetExclWeapon(),
		Rank:       p.GetRank(),
		IsBan:      p.GetIsBan(),
		FashionID:  p.GetFashionId(),
	}
}

// RTAAgFormation 对应 AGFORMATION（position=1 required + ARMORGIRLINFO agInfo=2 required）。
type RTAAgFormation struct {
	Position int32
	AgInfo   *ArmorGirlInfo
}

// RTARoomPlayer 对应 ROOMPLAYERINFO。
type RTARoomPlayer struct {
	Player      *RTAPlayerData
	BanList     []int32
	PickList    []*RTAPickAG
	BattleList  []*RTAAgFormation
	IsFirstPick bool
	IsDone      bool
}

// ---- 请求解码 ----

// SaveIntDatasReq 解码 300019 SaveIntDatas（repeated int32 datas = 1）。
func SaveIntDatasReq(data []byte) ([]int32, error) {
	var m SaveIntDatas
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m.GetDatas(), nil
}

// ---- 响应编码 ----

// BuildRTAServerInfoS2C 编码 300000 GetRTAServerInfo_S2C。
func BuildRTAServerInfoS2C(errCode int32, host string, port, seasonID, rank, score int32, isUnlock bool) []byte {
	return BuildRTAServerInfoS2CWithWindow(errCode, host, port, seasonID, rank, score, isUnlock, 0, 0, false)
}

// BuildRTAServerInfoS2CWithWindow 编码 300000 GetRTAServerInfo_S2C，并在 hasWindow=true 时写入
// 可选的 seasonStart(10)/seasonEnd(11)（0 表示该侧无边界；1 表示 GM 已关闭）。
func BuildRTAServerInfoS2CWithWindow(errCode int32, host string, port, seasonID, rank, score int32, isUnlock bool, seasonStart, seasonEnd int32, hasWindow bool) []byte {
	msg := &GetRTAServerInfo_S2C{
		ErrorCode: proto.Int32(errCode),
	}
	if errCode == int32(Err_Success) {
		msg.Host = proto.String(host)
		msg.Port = proto.Int32(port)
		msg.SeasonId = proto.Int32(seasonID)
		msg.Rank = proto.Int32(rank)
		msg.Score = proto.Int32(score)
		msg.IsUnlock = proto.Bool(isUnlock)
		if hasWindow {
			msg.SeasonStart = proto.Int32(seasonStart)
			msg.SeasonEnd = proto.Int32(seasonEnd)
		}
	}
	return marshalProtoOrLog("BuildRTAServerInfoS2C", msg)
}

// BuildSaveIntDatasS2C 编码 300019 回包（required errorCode = 1）。
func BuildSaveIntDatasS2C(errCode int32) []byte {
	return marshalProtoOrLog("BuildSaveIntDatasS2C", &SaveIntDatas_S2C{ErrorCode: proto.Int32(errCode)})
}

// BuildGetIntDatasS2C 编码 300020 回包（repeated int32 datas = 1, required errorCode = 2）。
func BuildGetIntDatasS2C(errCode int32, datas []int32) []byte {
	return marshalProtoOrLog("BuildGetIntDatasS2C", &GetIntDatas_S2C{
		Datas:     datas,
		ErrorCode: proto.Int32(errCode),
	})
}

// BuildRTAMainS2C 编码 RTAMain_S2C（errorCode required，其余 optional）。
func BuildRTAMainS2C(errCode int32, repeatedWinNum, winNum, loseNum int32, banList []int32, rank, score, placementNum, placementAll, drawNum int32, inRoom bool, lastBattleTime int32) []byte {
	return BuildRTAMainS2CWithWindow(errCode, repeatedWinNum, winNum, loseNum, banList, rank, score, placementNum, placementAll, drawNum, inRoom, lastBattleTime, 0, 0, false)
}

// BuildRTAMainS2CWithWindow 编码 300006 RTAMain_S2C，并在 hasWindow=true 时写入
// 可选的 seasonStart(13)/seasonEnd(14)，供战后返大厅刷新倒计时与赛季结束态。
func BuildRTAMainS2CWithWindow(errCode int32, repeatedWinNum, winNum, loseNum int32, banList []int32, rank, score, placementNum, placementAll, drawNum int32, inRoom bool, lastBattleTime int32, seasonStart, seasonEnd int32, hasWindow bool) []byte {
	msg := &RTAMain_S2C{
		ErrorCode: proto.Int32(errCode),
	}
	if errCode == int32(Err_Success) {
		msg.RepeatedWinNum = proto.Int32(repeatedWinNum)
		msg.WinNum = proto.Int32(winNum)
		msg.LoseNum = proto.Int32(loseNum)
		msg.BanList = banList
		msg.Rank = proto.Int32(rank)
		msg.Score = proto.Int32(score)
		msg.PlacementNum = proto.Int32(placementNum)
		msg.PlacementAll = proto.Int32(placementAll)
		msg.DrawNum = proto.Int32(drawNum)
		msg.InRoom = proto.Bool(inRoom)
		msg.LastBattleTime = proto.Int32(lastBattleTime)
		if hasWindow {
			msg.SeasonStart = proto.Int32(seasonStart)
			msg.SeasonEnd = proto.Int32(seasonEnd)
		}
	}
	return marshalProtoOrLog("BuildRTAMainS2C", msg)
}

// BuildRTAMatchS2C 编码 RTAMatch_S2C（errorCode required, enterQueueTime optional int64）。
func BuildRTAMatchS2C(errCode int32, enterQueueTime int64) []byte {
	msg := &RTAMatch_S2C{
		ErrorCode: proto.Int32(errCode),
	}
	if errCode == int32(Err_Success) {
		msg.EnterQueueTime = proto.Int64(enterQueueTime)
	}
	return marshalProtoOrLog("BuildRTAMatchS2C", msg)
}

// BuildRTAMatchPush 编码 300005 RTAMatch_S2C_Push（self/opponent/server/uid/roomId 全 required）。
func BuildRTAMatchPush(errCode int32, self, opponent *RTAPlayerData, server string, uid int32, roomID int64) []byte {
	return marshalProtoPartialOrLog("BuildRTAMatchPush", &RTAMatch_S2C_Push{
		ErrorCode: proto.Int32(errCode),
		Self:      rtaPlayerToProto(self),
		Opponent:  rtaPlayerToProto(opponent),
		Server:    proto.String(server),
		Uid:       proto.Int32(uid),
		RoomId:    proto.Int64(roomID),
	})
}

// BuildRTARoomPush 编码 300004 RTARoom_S2C_Push（required room=1，room 内 5 个 required 字段）。
func BuildRTARoomPush(roomID int64, status int32, banList []int32, players []*RTARoomPlayer, timeout int32) []byte {
	room := &RTABattleRoom{
		RoomId:  proto.Int64(roomID),
		Status:  proto.Int32(status),
		BanList: banList,
		Timeout: proto.Int32(timeout),
	}
	for _, p := range players {
		if p == nil {
			continue
		}
		rp := &RoomPlayerInfo{
			Player:      rtaPlayerToProto(p.Player),
			BanList:     p.BanList,
			PickList:    rtaPickAGsToProto(p.PickList),
			IsFirstPick: proto.Bool(p.IsFirstPick),
			IsDone:      proto.Bool(p.IsDone),
		}
		for _, f := range p.BattleList {
			if f == nil {
				continue
			}
			rp.BattleList = append(rp.BattleList, &AgFormation{
				Position: proto.Int32(f.Position),
				AgInfo:   f.AgInfo,
			})
		}
		room.RoomPlayerInfo = append(room.RoomPlayerInfo, rp)
	}
	return marshalProtoPartialOrLog("BuildRTARoomPush", &RTARoom_S2C_Push{Room: room})
}

// BuildRTASettlePush 编码 300015 RTASettlePush（全 optional）。
//
// 口径真源（work/device_lua_all/UIRTAoverCtrl.lua:39,49-54,123-125）：
//   - field 1 (score = scoreDelta)：本场净变动分（可为负 int32，按 protobuf varint 编码）；
//   - field 10 (allScore)：结算后总分，用于查段位及计算战前分（allScore - scoreDelta）。
func BuildRTASettlePush(scoreDelta, win, placementNum, placementAll int32, repeatedWinNum, winNum, loseNum int32, demage []*DemageInfo, rank, allScore, drawNum int32, isSurrender bool, lastBattleTime int32) []byte {
	return marshalProtoPartialOrLog("BuildRTASettlePush", &RTASettlePush{
		Score:          proto.Int32(scoreDelta),
		Win:            proto.Int32(win),
		PlacementNum:   proto.Int32(placementNum),
		PlacementAll:   proto.Int32(placementAll),
		RepeatedWinNum: proto.Int32(repeatedWinNum),
		WinNum:         proto.Int32(winNum),
		LoseNum:        proto.Int32(loseNum),
		DemageInfo:     demage,
		Rank:           proto.Int32(rank),
		AllScore:       proto.Int32(allScore),
		DrawNum:        proto.Int32(drawNum),
		IsSurrender:    proto.Bool(isSurrender),
		LastBattleTime: proto.Int32(lastBattleTime),
	})
}
