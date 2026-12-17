// 好友族 9001/9002/9004/9005/9006/9008/9009/9010/9012 +
// 9013/9014/9015/9016 推送 + 9017，内部委托 Friend.pb.go（protoc 生成）编解码。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// 好友族 CmdID 别名（constants.go Cmd_* 风格，类型须为 CmdEnum）。
const (
	Cmd_Friends            CmdEnum = CmdEnum_CmdEnum_Friends            // 9001
	Cmd_AddFriend          CmdEnum = CmdEnum_CmdEnum_AddFriend          // 9002
	Cmd_AgreeAddFriend     CmdEnum = CmdEnum_CmdEnum_AgreeAddFriend     // 9004
	Cmd_DelFriend          CmdEnum = CmdEnum_CmdEnum_DelFriend          // 9005
	Cmd_AddBlackList       CmdEnum = CmdEnum_CmdEnum_AddBlackList       // 9006
	Cmd_DelBlackList       CmdEnum = CmdEnum_CmdEnum_DelBlackList       // 9008
	Cmd_RecommendFriend    CmdEnum = CmdEnum_CmdEnum_RecommendFriend    // 9009
	Cmd_SearchFriend       CmdEnum = CmdEnum_CmdEnum_SearchFriend       // 9010
	Cmd_CancelAddFriend    CmdEnum = CmdEnum_CmdEnum_CancelAddFriend    // 9012
	Cmd_FriendsPush        CmdEnum = CmdEnum_CmdEnum_FriendsPush        // 9013
	Cmd_ReqAddFriendsPush  CmdEnum = CmdEnum_CmdEnum_ReqAddFriendsPush  // 9014
	Cmd_SendAddFriendsPush CmdEnum = CmdEnum_CmdEnum_SendAddFriendsPush // 9015
	Cmd_FriendBlackPush    CmdEnum = CmdEnum_CmdEnum_FriendBlackPush    // 9016
	Cmd_ReportPlayer       CmdEnum = CmdEnum_CmdEnum_ReportPlayer       // 9017
)

// FriendInfoWire 是 FRIENDINFO 的线格式载体（storage.FriendEntry 的 pb 侧镜像，
// pb 不得 import storage——storage 已 import pb，见 chapter_chest.go）。
type FriendInfoWire struct {
	UID           int32
	Icon          int32
	Level         int32
	Name          string
	Content       string
	LastLoginTime int32
	Star1         int32
	Star2         int32
	Star3         int32
	Star4         int32
	Star5         int32
	Combat        int32
	Birthday      int32
	CreateTime    int32
	Head          int32
	GuildName     string
	NameCard      int32
	CommanderBG   int32
	PVPSeasonRank int32
	AddTime       int64
}

func friendInfoToProto(w *FriendInfoWire) *FriendInfo {
	if w == nil {
		return nil
	}
	chat := &ChatInfo{
		Id:            proto.Int32(w.UID),
		Icon:          proto.Int32(w.Icon),
		Level:         proto.Int32(w.Level),
		Name:          proto.String(w.Name),
		LastLoginTime: proto.Int32(w.LastLoginTime),
		Star1:         proto.Int32(w.Star1),
		Star2:         proto.Int32(w.Star2),
		Star3:         proto.Int32(w.Star3),
		Star4:         proto.Int32(w.Star4),
		Star5:         proto.Int32(w.Star5),
		Combat:        proto.Int32(w.Combat),
		Birthday:      proto.Int32(w.Birthday),
		CreateTime:    proto.Int32(w.CreateTime),
		Head:          proto.Int32(w.Head),
		NameCard:      proto.Int32(w.NameCard),
		CommanderBG:   proto.Int32(w.CommanderBG),
		PvpSeasonRank: proto.Int32(w.PVPSeasonRank),
	}
	if w.Content != "" {
		chat.Content = proto.String(w.Content)
	}
	if w.GuildName != "" {
		chat.GuildName = proto.String(w.GuildName)
	}
	return &FriendInfo{
		ChatInfo: chat,
		AddTime:  proto.Int32(int32(w.AddTime)),
	}
}

func friendInfoSliceToProto(list []*FriendInfoWire) []*FriendInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]*FriendInfo, 0, len(list))
	for _, w := range list {
		if f := friendInfoToProto(w); f != nil {
			out = append(out, f)
		}
	}
	return out
}

// MarshalFriendInfo 编码一条 FRIENDINFO（chatInfo=1 内嵌 + addTime=2）。
func MarshalFriendInfo(w *FriendInfoWire) []byte {
	f := friendInfoToProto(w)
	if f == nil {
		return nil
	}
	return marshalProtoOrLog("MarshalFriendInfo", f)
}

// MarshalFriendErrorRsp 编码只有 {errorCode=1} 的回包
// （9001/9002/9004/9005/9006/9008/9012/9017 通用）。
func MarshalFriendErrorRsp(code int32) []byte {
	return marshalProtoOrLog("MarshalFriendErrorRsp", &Friends_S2C{ErrorCode: proto.Int32(code)})
}

// MarshalFriendListRsp 编码 {errorCode=1, friends=2} 回包（9009/9010）。
func MarshalFriendListRsp(code int32, list []*FriendInfoWire) []byte {
	return marshalProtoOrLog("MarshalFriendListRsp", &RecommendFriend_S2C{
		ErrorCode: proto.Int32(code),
		Friends:   friendInfoSliceToProto(list),
	})
}

// MarshalFriendPush 编码 {friends=1} 推送（9013/9014/9015/9016 通用）。
func MarshalFriendPush(list []*FriendInfoWire) []byte {
	return marshalProtoOrLog("MarshalFriendPush", &FriendsPush{
		Friends: friendInfoSliceToProto(list),
	})
}

// ParseUIDReq 解码 {uid=1} 请求（9002/9005/9006/9008/9012 通用）。
func ParseUIDReq(data []byte) (int32, error) {
	var m AddFriend
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetUid(), nil
}

// AgreeReq == AgreeAddFriend {uid=1, result=2(bool)}。
type AgreeReq struct {
	UID    int32
	Result bool
}

// ParseAgreeReq 解码 9004 请求。
func ParseAgreeReq(data []byte) (*AgreeReq, error) {
	var m AgreeAddFriend
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &AgreeReq{UID: m.GetUid(), Result: m.GetResult()}, nil
}

// SearchReq == SearchFriend {name=1, type=2}。
type SearchReq struct {
	Name string
	Type int32
}

// ParseSearchReq 解码 9010 请求。
func ParseSearchReq(data []byte) (*SearchReq, error) {
	var m SearchFriend
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &SearchReq{Name: m.GetName(), Type: m.GetType()}, nil
}

// ReportReq == ReportPlayer {uid=1, reportType=2, content=3}。
type ReportReq struct {
	UID        int32
	ReportType int32
	Content    string
}

// ParseReportReq 解码 9017 请求。
func ParseReportReq(data []byte) (*ReportReq, error) {
	var m ReportPlayer
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &ReportReq{UID: m.GetUid(), ReportType: m.GetReportType(), Content: m.GetContent()}, nil
}

// UnmarshalFriendListRsp 解码 {errorCode=1, friends=2}（守护测试用）。
func UnmarshalFriendListRsp(data []byte) (int32, [][]byte, error) {
	var m RecommendFriend_S2C
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	var rawList [][]byte
	for _, f := range m.GetFriends() {
		raw, err := protoMarshalPartial.Marshal(f)
		if err != nil {
			return 0, nil, err
		}
		rawList = append(rawList, raw)
	}
	return m.GetErrorCode(), rawList, nil
}

// UnmarshalFriendPush 解码 {friends=1}（守护测试用）。
func UnmarshalFriendPush(data []byte) ([][]byte, error) {
	var m FriendsPush
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	var rawList [][]byte
	for _, f := range m.GetFriends() {
		raw, err := protoMarshalPartial.Marshal(f)
		if err != nil {
			return nil, err
		}
		rawList = append(rawList, raw)
	}
	return rawList, nil
}
