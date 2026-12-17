// Cmd 19002 PromotionInfoPush、PromotionInfo 与 19003 SignPromotionPush 包装，内部委托 Promotion.pb.go。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// PromotionInfoWire 是 PROMOTIONINFO 的纯线格式载体。
type PromotionInfoWire struct {
	ID          int32
	Open        int32
	StartTime   int32
	EndTime     int32
	Template    int32
	RewardParam string
	Params      string
	Sort        int32
	UiParams    string
	BannerImage string
	ShowTime    string
	Banner      string
	Coin        string
}

// PromotionInfoPushWire 是 PromotionInfoPush (19002) 的纯线格式载体。
type PromotionInfoPushWire struct {
	PromotionConfig []*PromotionInfoWire
	CdnUrl          []string
	CdnVersion      int32
}

func promotionInfoToProto(info *PromotionInfoWire) *PromotionInfo {
	if info == nil {
		info = &PromotionInfoWire{}
	}
	tmpl := PromotionType(info.Template)
	out := &PromotionInfo{
		Id:        proto.Int32(info.ID),
		Open:      proto.Int32(info.Open),
		StartTime: proto.Int32(info.StartTime),
		EndTime:   proto.Int32(info.EndTime),
		Template:  &tmpl,
		Sort:      proto.Int32(info.Sort),
	}
	if info.RewardParam != "" {
		out.RewardParam = proto.String(info.RewardParam)
	}
	if info.Params != "" {
		out.Params = proto.String(info.Params)
	}
	if info.UiParams != "" {
		out.UiParams = proto.String(info.UiParams)
	}
	if info.BannerImage != "" {
		out.BannerImage = proto.String(info.BannerImage)
	}
	if info.ShowTime != "" {
		out.ShowTime = proto.String(info.ShowTime)
	}
	if info.Banner != "" {
		out.Banner = proto.String(info.Banner)
	}
	if info.Coin != "" {
		out.Coin = proto.String(info.Coin)
	}
	return out
}

func promotionInfoFromProto(p *PromotionInfo) *PromotionInfoWire {
	if p == nil {
		return &PromotionInfoWire{}
	}
	return &PromotionInfoWire{
		ID:          p.GetId(),
		Open:        p.GetOpen(),
		StartTime:   p.GetStartTime(),
		EndTime:     p.GetEndTime(),
		Template:    int32(p.GetTemplate()),
		RewardParam: p.GetRewardParam(),
		Params:      p.GetParams(),
		Sort:        p.GetSort(),
		UiParams:    p.GetUiParams(),
		BannerImage: p.GetBannerImage(),
		ShowTime:    p.GetShowTime(),
		Banner:      p.GetBanner(),
		Coin:        p.GetCoin(),
	}
}

// MarshalPromotionInfo 编码单条 PROMOTIONINFO。
//
// 关键约束：Tag 1~5 与 Tag 8 为标量字段，即使为 0（如 template=0 表示 PromotionType_OTHER，
// startTime=0）也必须编码进 wire 载荷。
func MarshalPromotionInfo(info *PromotionInfoWire) []byte {
	return marshalProtoOrLog("MarshalPromotionInfo", promotionInfoToProto(info))
}

// MarshalPromotionInfoPush 编码 19002 PromotionInfoPush。
// 无论是否有活动配置，均恒写 cdnVersion（field 3 varint），杜绝 0 字节空载荷。
func MarshalPromotionInfoPush(push *PromotionInfoPushWire) []byte {
	var msg PromotionInfoPush
	if push != nil {
		for _, info := range push.PromotionConfig {
			if info != nil {
				msg.PromotionConfig = append(msg.PromotionConfig, promotionInfoToProto(info))
			}
		}
		msg.CdnUrl = push.CdnUrl
		msg.CdnVersion = proto.Int32(push.CdnVersion)
	} else {
		msg.CdnUrl = PromotionCdnUrls
		msg.CdnVersion = proto.Int32(PromotionCdnVersion)
	}
	return marshalProtoOrLog("MarshalPromotionInfoPush", &msg)
}

// UnmarshalPromotionInfoPush 解码 19002 PromotionInfoPush（测试与校验用）。
func UnmarshalPromotionInfoPush(data []byte) (*PromotionInfoPushWire, error) {
	var p PromotionInfoPush
	if err := proto.Unmarshal(data, &p); err != nil {
		return nil, err
	}
	out := &PromotionInfoPushWire{
		CdnUrl:     p.GetCdnUrl(),
		CdnVersion: p.GetCdnVersion(),
	}
	for _, info := range p.GetPromotionConfig() {
		out.PromotionConfig = append(out.PromotionConfig, promotionInfoFromProto(info))
	}
	return out, nil
}

// PromotionCdnVersion / PromotionCdnUrls 是 19002 PromotionInfoPush 必须携带的 CDN 元信息，
// 取值与 10002 登录包完全一致（server/handler/login.go:551-554 的 CdnUrl/CdnVersion）。
const PromotionCdnVersion int32 = 167965

// PromotionCdnUrls 与 10002 的 CdnUrl 列表同值（server/handler/login.go:551-553）。
var PromotionCdnUrls = []string{"http://10.0.2.2:40080"}

// SignPromotionDay 是七日（不连续签到）卡片的服务端状态：promotion id + 已签天数。
type SignPromotionDay struct {
	PromoID int32
	Day     int32
}

// MarshalSignPromotionPush 编码 19003 SignPromotionPush{signs=1, signInfos=2}。
func MarshalSignPromotionPush(days []SignPromotionDay) []byte {
	if len(days) == 0 {
		return nil
	}
	msg := SignPromotionPush{
		Signs:     make([]*SignPromotion, 0, len(days)),
		SignInfos: make([]*SignInfo, 0, len(days)),
	}
	for _, d := range days {
		msg.Signs = append(msg.Signs, &SignPromotion{
			Id:  proto.Int32(d.PromoID),
			Day: proto.Int32(d.Day),
		})
		msg.SignInfos = append(msg.SignInfos, &SignInfo{
			Id: proto.Int32(d.PromoID),
		})
	}
	return marshalProtoOrLog("MarshalSignPromotionPush", &msg)
}
