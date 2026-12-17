// Cmd 7001-7005/7007-7009/7011（抽卡族）包装，内部委托 Card.pb.go。
package pb

import (
	"errors"
	"fmt"

	"google.golang.org/protobuf/proto"
)

// RewardMsg 是一条抽卡结果展示（REWARD）。
type RewardMsg struct {
	DefID int32
	Count int32
	IsNew bool
}

// CardCurrencyMsg 对应 HISTORY.currency（Msg.proto CURRENCY{id=1, num=2, updateTime=3}）。
type CardCurrencyMsg struct {
	ID         int32
	Num        int32
	UpdateTime string
}

func cardCurrencyToProto(c CardCurrencyMsg) *Currency {
	ut := c.UpdateTime
	if ut == "" {
		ut = "0"
	}
	return &Currency{
		Id:         proto.Int32(c.ID),
		Num:        proto.Int32(c.Num),
		UpdateTime: proto.String(ut),
	}
}

// CardHistoryMsg 是一次抽卡历史（HISTORY{currency=1, reward=2, time=3}）。
type CardHistoryMsg struct {
	Currency []CardCurrencyMsg
	Rewards  []RewardMsg
	Time     int64
}

// CardProbabilityMsg 对应 Card.proto PROBABILITY{id=1, score=2, type=3}。
type CardProbabilityMsg struct {
	ID    int32
	Score int32
	Type  int32
}

// CardPoolMsg 是 CardPool 的下发形态（optional 字段恒发送，避免客户端 nil 覆盖已有值）。
type CardPoolMsg struct {
	ID                   int32
	Score                int32
	RuleScore            int32
	Status               int32
	Times                int32
	Extract              int32
	Probability          []CardProbabilityMsg
	History              []CardHistoryMsg
	Free                 int32
	FreeTen              int32
	EndTime              int32
	FirstTen             bool
	SpecialCharacter     int32
	FreeForLife          int32
	Star5                int32
	GachaAmount          int32
	Gachanum1            int32
	Gachanum2            int32
	Ssrnum               int32
	StepNum              int32
	StepPool             int32
	ScoreChangeRewardIds []int32
	FreeStartTime        int32
	FreeEndTime          int32
	StartTime            int32
	Result               []CardPoolResultEntry
}

func rewardMsgToProto(r RewardMsg) *REWARD {
	out := &REWARD{
		DefId: proto.Int32(r.DefID),
		Count: proto.Int32(r.Count),
	}
	if r.IsNew {
		out.IsNew = proto.Int32(1)
	}
	return out
}

func rewardMsgsToProto(list []RewardMsg) []*REWARD {
	if len(list) == 0 {
		return nil
	}
	out := make([]*REWARD, 0, len(list))
	for _, r := range list {
		out = append(out, rewardMsgToProto(r))
	}
	return out
}

func cardHistoryToProto(h CardHistoryMsg) *History {
	out := &History{
		Reward: rewardMsgsToProto(h.Rewards),
		Time:   proto.Int32(int32(h.Time)),
	}
	for _, c := range h.Currency {
		out.Currency = append(out.Currency, cardCurrencyToProto(c))
	}
	return out
}

// MarshalCardHistoryMsg 编码 HISTORY{currency=1, reward=2, time=3}。
func MarshalCardHistoryMsg(h CardHistoryMsg) []byte {
	return marshalProtoOrLog("MarshalCardHistoryMsg", cardHistoryToProto(h))
}

// CardPoolResultEntry 对应 Card_pb.Result{times1, agId2[], selected3, five4}。
type CardPoolResultEntry struct {
	Times    int32
	AgIDs    []int32
	Selected bool
	Five     int32
}

func cardPoolResultToProto(e CardPoolResultEntry) *Result {
	return &Result{
		Times:    proto.Int32(e.Times),
		AgId:     e.AgIDs,
		Selected: proto.Bool(e.Selected),
		Five:     proto.Int32(e.Five),
	}
}

func cardPoolMsgToProto(p *CardPoolMsg) (*CardPool, error) {
	if p == nil {
		return nil, errors.New("nil CardPoolMsg")
	}
	out := &CardPool{
		Id:                   proto.Int32(p.ID),
		Score:                proto.Int32(p.Score),
		RuleScore:            proto.Int32(p.RuleScore),
		Status:               proto.Int32(p.Status),
		Times:                proto.Int32(p.Times),
		Extract:              proto.Int32(p.Extract),
		Free:                 proto.Int32(p.Free),
		FreeTen:              proto.Int32(p.FreeTen),
		EndTime:              proto.Int32(p.EndTime),
		FirstTen:             proto.Bool(p.FirstTen),
		SpecialCharacter:     proto.Int32(p.SpecialCharacter),
		FreeForLife:          proto.Int32(p.FreeForLife),
		Star5:                proto.Int32(p.Star5),
		Gachaamount:          proto.Int32(p.GachaAmount),
		Gachanum1:            proto.Int32(p.Gachanum1),
		Gachanum2:            proto.Int32(p.Gachanum2),
		Ssrnum:               proto.Int32(p.Ssrnum),
		StepNum:              proto.Int32(p.StepNum),
		ScoreChangeRewardIds: p.ScoreChangeRewardIds,
		StepPool:             proto.Int32(p.StepPool),
		FreeStartTime:        proto.Int32(p.FreeStartTime),
		FreeEndTime:          proto.Int32(p.FreeEndTime),
		StartTime:            proto.Int32(p.StartTime),
	}
	for _, pr := range p.Probability {
		out.Probability = append(out.Probability, &Probability{
			Id:    proto.Int32(pr.ID),
			Score: proto.Int32(pr.Score),
			Type:  proto.Int32(pr.Type),
		})
	}
	for _, h := range p.History {
		out.History = append(out.History, cardHistoryToProto(h))
	}
	for _, e := range p.Result {
		out.Result = append(out.Result, cardPoolResultToProto(e))
	}
	return out, nil
}

// DrawCardReq == DrawCard (CmdID 7002 Req)：id=池，type=1 单抽/2 十连。
type DrawCardReq struct {
	ID   int32
	Type int32
}

// DrawCardRsp == DrawCard_S2C (CmdID 7002 Rsp)。
type DrawCardRsp struct {
	ErrorCode int32
	Rewards   []RewardMsg
	Pool      *CardPoolMsg
	Star3     int32
	Star4     int32
	Star5     int32
	FirstTen  bool
}

// MarshalDrawCardRsp 编码 7002 回包。
func MarshalDrawCardRsp(r *DrawCardRsp) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil DrawCardRsp")
	}
	msg := &DrawCard_S2C{
		ErrorCode: proto.Int32(r.ErrorCode),
		Rewards:   rewardMsgsToProto(r.Rewards),
		Star3:     proto.Int32(r.Star3),
		Star4:     proto.Int32(r.Star4),
		Star5:     proto.Int32(r.Star5),
	}
	if r.Pool != nil {
		cp, err := cardPoolMsgToProto(r.Pool)
		if err != nil {
			return nil, err
		}
		msg.Pool = cp
	}
	if r.FirstTen {
		msg.FirstTen = proto.Bool(true)
	}
	return proto.Marshal(msg)
}

// UnmarshalDrawCardReq 解码 7002 请求。
func UnmarshalDrawCardReq(data []byte) (*DrawCardReq, error) {
	var m DrawCard
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if len(m.ProtoReflect().GetUnknown()) > 0 {
		return nil, fmt.Errorf("DrawCardReq: unknown field")
	}
	return &DrawCardReq{ID: m.GetId(), Type: m.GetType()}, nil
}

// AllPoolInfoRsp == ALLPoolInfo_S2C (CmdID 7001 Rsp)。
type AllPoolInfoRsp struct {
	ErrorCode int32
	Pools     []*CardPoolMsg
}

// MarshalAllPoolInfoRsp 编码 7001 回包。
func MarshalAllPoolInfoRsp(r *AllPoolInfoRsp) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil AllPoolInfoRsp")
	}
	msg := &ALLPoolInfo_S2C{
		ErrorCode: proto.Int32(r.ErrorCode),
	}
	for _, p := range r.Pools {
		cp, err := cardPoolMsgToProto(p)
		if err != nil {
			return nil, err
		}
		msg.Pools = append(msg.Pools, cp)
	}
	return proto.Marshal(msg)
}

// PoolTypeEntry 对应 Card.proto PoolType。
type PoolTypeEntry struct {
	Type  int32
	Star5 int32
}

// MarshalPoolTypePush 编码 PoolTypePush_S2C。
func MarshalPoolTypePush(entries []PoolTypeEntry) ([]byte, error) {
	msg := &PoolTypePush_S2C{}
	for _, e := range entries {
		msg.Types = append(msg.Types, &PoolType{
			Type:  proto.Int32(e.Type),
			Star5: proto.Int32(e.Star5),
		})
	}
	return proto.Marshal(msg)
}

// MarshalPoolInfoPush 编码 7004 推送（PoolInfoPush_S2C{pools=1}）。
func MarshalPoolInfoPush(pools []*CardPoolMsg) ([]byte, error) {
	msg := &PoolInfoPush_S2C{}
	for _, p := range pools {
		cp, err := cardPoolMsgToProto(p)
		if err != nil {
			return nil, err
		}
		msg.Pools = append(msg.Pools, cp)
	}
	return proto.Marshal(msg)
}

// CardGetRewardReq == CardGetReward (CmdID 7003 Req)：id=池，num=兑换份数。
type CardGetRewardReq struct {
	ID  int32
	Num int32
}

// CardGetRewardRsp == CardGetReward_S2C (CmdID 7003 Rsp)。
type CardGetRewardRsp struct {
	ErrorCode int32
	ID        int32
	Num       int32
	Rewards   []RewardMsg
	Pool      *CardPoolMsg
}

// MarshalCardGetRewardRsp 编码 7003 回包。
func MarshalCardGetRewardRsp(r *CardGetRewardRsp) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil CardGetRewardRsp")
	}
	msg := &CardGetReward_S2C{
		ErrorCode: proto.Int32(r.ErrorCode),
		Id:        proto.Int32(r.ID),
		Num:       proto.Int32(r.Num),
		Reward:    rewardMsgsToProto(r.Rewards),
	}
	if r.Pool != nil {
		cp, err := cardPoolMsgToProto(r.Pool)
		if err != nil {
			return nil, err
		}
		msg.CardPool = cp
	}
	return proto.Marshal(msg)
}

// UnmarshalCardGetRewardReq 解码 7003 请求。
func UnmarshalCardGetRewardReq(data []byte) (*CardGetRewardReq, error) {
	var m CardGetReward
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if len(m.ProtoReflect().GetUnknown()) > 0 {
		return nil, fmt.Errorf("CardGetRewardReq: unknown field")
	}
	return &CardGetRewardReq{ID: m.GetId(), Num: m.GetNum()}, nil
}

// HistoryRecordReq == GetHistoryRecord (CmdID 7005 Req)。
type HistoryRecordReq struct {
	CardPoolID  int32
	LotteryTime int32
	Size        int32
}

// HistoryRecordRsp == GetHistoryRecord_S2C (CmdID 7005 Rsp)。
type HistoryRecordRsp struct {
	ErrorCode int32
	TotalSize int32
	Historys  []CardHistoryMsg
}

// MarshalHistoryRecordRsp 编码 7005 回包。
func MarshalHistoryRecordRsp(r *HistoryRecordRsp) ([]byte, error) {
	if r == nil {
		return nil, errors.New("nil HistoryRecordRsp")
	}
	msg := &GetHistoryRecord_S2C{
		ErrorCode: proto.Int32(r.ErrorCode),
		TotalSize: proto.Int32(r.TotalSize),
	}
	for _, h := range r.Historys {
		msg.Historys = append(msg.Historys, cardHistoryToProto(h))
	}
	return proto.Marshal(msg)
}

// UnmarshalHistoryRecordReq 解码 7005 请求。
func UnmarshalHistoryRecordReq(data []byte) (*HistoryRecordReq, error) {
	var m GetHistoryRecord
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if len(m.ProtoReflect().GetUnknown()) > 0 {
		return nil, fmt.Errorf("HistoryRecordReq: unknown field")
	}
	return &HistoryRecordReq{
		CardPoolID:  m.GetCardPoolId(),
		LotteryTime: m.GetLotteryTime(),
		Size:        m.GetSize(),
	}, nil
}

// TransformClearReq == BuyCard wire 形态（CmdID 7011 / 7009）。
type TransformClearReq struct {
	CardPoolID        int32
	ExchangeCharacter int32
}

// UnmarshalTransformClearReq 解码 7011 请求（容忍任意 body，不报错）。
func UnmarshalTransformClearReq(data []byte) (*TransformClearReq, error) {
	var m BuyCard
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &TransformClearReq{
		CardPoolID:        m.GetCardPoolId(),
		ExchangeCharacter: m.GetExchangeCharacter(),
	}, nil
}

// BuyCardReq 是 7009 BuyCard 请求（msg.BuyCard{cardPoolId1, exchangeCharacter2}）。
type BuyCardReq = TransformClearReq

// UnmarshalBuyCardReq 解码 7009 请求（容忍任意 body，见 TransformClearReq）。
func UnmarshalBuyCardReq(data []byte) (*BuyCardReq, error) {
	return UnmarshalTransformClearReq(data)
}

// SelectResultReq 是 7008 SelectResult 请求（msg.SelectResult{id, times}）。
type SelectResultReq struct {
	ID    int32
	Times int32
}

// UnmarshalSelectResultReq 解析 7008 请求。
func UnmarshalSelectResultReq(b []byte) (*SelectResultReq, error) {
	if len(b) == 0 {
		return &SelectResultReq{}, nil
	}
	var m SelectResult
	if err := protoUnmarshalPartial.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &SelectResultReq{ID: m.GetId(), Times: m.GetTimes()}, nil
}

// UnmarshalDrawCardNewReq 解析 7007 请求（{id} 单字段）。
func UnmarshalDrawCardNewReq(b []byte) (int32, error) {
	if len(b) == 0 {
		return 0, nil
	}
	var m DrawCardNew
	if err := protoUnmarshalPartial.Unmarshal(b, &m); err != nil {
		return 0, err
	}
	return m.GetId(), nil
}

// MarshalDrawCardNewRsp 编码 DrawCardNew_S2C{errorCode, pool}（7007）。
func MarshalDrawCardNewRsp(errorCode int32, pool *CardPoolMsg) ([]byte, error) {
	msg := &DrawCardNew_S2C{
		ErrorCode: proto.Int32(errorCode),
	}
	if pool != nil {
		if cp, err := cardPoolMsgToProto(pool); err == nil {
			msg.Pool = cp
		}
	}
	return proto.Marshal(msg)
}

// MarshalSelectResultRsp 编码 SelectResult_S2C{errorCode1, rewards2, pool3}（7008）。
func MarshalSelectResultRsp(errorCode int32, rewards []RewardMsg, pool *CardPoolMsg) ([]byte, error) {
	msg := &SelectResult_S2C{
		ErrorCode: proto.Int32(errorCode),
		Rewards:   rewardMsgsToProto(rewards),
	}
	if pool != nil {
		if cp, err := cardPoolMsgToProto(pool); err == nil {
			msg.Pool = cp
		}
	}
	return proto.Marshal(msg)
}

// MarshalBuyCardRsp 编码 BuyCard_S2C（7011 回包复用：errorCode + 空奖励）。
func MarshalBuyCardRsp(errorCode int32) ([]byte, error) {
	return proto.Marshal(&BuyCard_S2C{ErrorCode: proto.Int32(errorCode)})
}
