// t106 profile-family hand wire codecs (Msg_pb.lua descriptor-faithful).
//
// S1 (HTTP store+echo, no Delta): 10013/10014/10015/10020/10027/10120/10122/10123/10113/10114.
// S2 (HTTP consume/grant + 10011 Delta sandwich): 10026/10030/10033/10127/10119.
// B (minimal): 10029 (claim record + milestone grant + Delta, see deviation note in
// module_notes/profile_family_t106.md), 10110 (ack + last-read record), 10124 (fail-closed).
package pb

import (
	"fmt"

	"google.golang.org/protobuf/proto"
)

// ---- 10013 ChangePlayerName: req{uName 1 str} rsp{errorCode 1, uName 2 str} ----
func ParseChangePlayerNameReq(data []byte) (string, error) {
	f, err := ParseFields(data)
	if err != nil {
		return "", err
	}
	return f.String(1), nil
}
func MarshalChangePlayerNameRsp(code int32, name string) []byte {
	b := appendVarintField(nil, 1, code)
	return appendStringField(b, 2, name)
}

// ---- 10014 ChangePlayerBirthday: req{birthday 1, itemId 2 opt} rsp{errorCode 1, birthday 2, itemId 3} ----
func ParseChangeBirthdayReq(data []byte) (int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, 0, err
	}
	return f.Int32(1), f.Int32(2), nil
}
func MarshalChangeBirthdayRsp(code, birthday, itemID int32) []byte {
	b := appendVarintField(nil, 1, code)
	b = appendVarintField(b, 2, birthday)
	return appendVarintField(b, 3, itemID)
}

// ---- 10015 ChangePlayerContent: req{content 1 str} rsp{errorCode 1, content 2 str} ----
func ParseChangeContentReq(data []byte) (string, error) {
	f, err := ParseFields(data)
	if err != nil {
		return "", err
	}
	return f.String(1), nil
}
func MarshalChangeContentRsp(code int32, content string) []byte {
	b := appendVarintField(nil, 1, code)
	return appendStringField(b, 2, content)
}

// ---- 10020 ChangeShowPlayerInfo: req{showId 1 rep} rsp{errorCode 1, showId 2 rep} ----
func ParseChangeShowReq(data []byte) ([]int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	return f.Int32s(1), nil
}
func MarshalChangeShowRsp(code int32, showIDs []int32) []byte {
	b := appendVarintField(nil, 1, code)
	for _, v := range showIDs {
		b = appendVarintField(b, 2, v)
	}
	return b
}

// ---- 10027 ChangeIcon: req{icon 1 required, head 2 required} rsp{errorCode 1, icon 2, head 3} ----
func ParseChangeIconReq(data []byte) (int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, 0, err
	}
	if err := f.RequireField(1, "icon"); err != nil {
		return 0, 0, err
	}
	if err := f.RequireField(2, "head"); err != nil {
		return 0, 0, err
	}
	return f.Int32(1), f.Int32(2), nil
}
func MarshalChangeIconRsp(code, icon, head int32) []byte {
	b := appendVarintField(nil, 1, code)
	b = appendVarintField(b, 2, icon)
	return appendVarintField(b, 3, head)
}

// ---- 10120 ChangeCommander: req{commanderId 1 opt} rsp{errorCode 1, commanderId 2 opt} ----
func ParseChangeCommanderReq(data []byte) (int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, err
	}
	return f.Int32(1), nil
}
func MarshalChangeCommanderRsp(code, commanderID int32) []byte {
	b := appendVarintField(nil, 1, code)
	return appendVarintField(b, 2, commanderID)
}

// ---- 10122 ChangeNamecard: req{nameCard 1 opt, commanderBG 2 opt} rsp{errorCode 1, nameCard 2 opt, commanderBG 3 opt} ----
func ParseChangeNamecardReq(data []byte) (int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, 0, err
	}
	return f.Int32(1), f.Int32(2), nil
}
func MarshalChangeNamecardRsp(code, nameCard, commanderBG int32) []byte {
	b := appendVarintField(nil, 1, code)
	b = appendVarintField(b, 2, nameCard)
	return appendVarintField(b, 3, commanderBG)
}

// ---- 10123 ChangeSkinBG: req{skinBackGroundDIY 1 opt} rsp{errorCode 1, skinBackGroundDIY 2 opt} ----
func ParseChangeSkinBGReq(data []byte) (int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, err
	}
	return f.Int32(1), nil
}
func MarshalChangeSkinBGRsp(code, skinBG int32) []byte {
	b := appendVarintField(nil, 1, code)
	return appendVarintField(b, 2, skinBG)
}

// ---- 10113 ChangeDIYGroup: req{diyGroup 1 msg} rsp{errorCode 1, diyGroup 2 msg} ----
// 委托 ArmorGirlAndEquip.pb.go（ChangeDIYGroup / ChangeDIYGroup_S2C）。
func ParseChangeDIYGroupReq(data []byte) (*DIYGroup, error) {
	var m ChangeDIYGroup
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	if m.DiyGroup == nil || proto.Size(m.DiyGroup) == 0 {
		return nil, fmt.Errorf("pb: missing required field %d (%s)", 1, "diyGroup")
	}
	if err := proto.CheckInitialized(m.DiyGroup); err != nil {
		return nil, err
	}
	return m.DiyGroup, nil
}
func MarshalChangeDIYGroupRsp(code int32, g *DIYGroup) []byte {
	msg := &ChangeDIYGroup_S2C{ErrorCode: proto.Int32(code)}
	if g != nil && proto.CheckInitialized(g) == nil {
		msg.DiyGroup = g
	}
	return marshalProtoOrLog("MarshalChangeDIYGroupRsp", msg)
}

// ---- 10114 ChangeShowDIYGroup: req{id 1 opt} rsp{errorCode 1, diyGroup 2 msg} ----
func ParseChangeShowDIYGroupReq(data []byte) (int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, err
	}
	return f.Int32(1), nil
}

// ---- 10119 UseOptionalItem: req{id 1 opt, rewardIds 2 rep, num 3 opt} rsp{errorCode 1, rewards 2 rep REWARD} ----
func ParseUseOptionalItemReq(data []byte) (int32, []int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, nil, 0, err
	}
	return f.Int32(1), f.Int32s(2), f.Int32Or(3, 1), nil
}
func MarshalRewardsRsp(code int32, rewards []*Reward) []byte {
	b := appendVarintField(nil, 1, code)
	for _, r := range rewards {
		if r == nil {
			continue
		}
		if raw, err := proto.Marshal(r); err == nil {
			b = appendMessageField(b, 2, raw)
		}
	}
	return b
}

// ---- 10127 ItemExchange: req{modelId 1 opt, count 2 opt} rsp{errorCode 1, rewards 3 rep} ----
// field2 跳号（档案 §31/§65）：rewards 在 field3；10119 的 rewards=field2 不受影响。
func ParseItemExchangeReq(data []byte) (int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, 0, err
	}
	return f.Int32(1), f.Int32Or(2, 1), nil
}
func MarshalItemExchangeRsp(code int32, rewards []*Reward) []byte {
	b := appendVarintField(nil, 1, code)
	for _, r := range rewards {
		if r == nil {
			continue
		}
		if raw, err := proto.Marshal(r); err == nil {
			b = appendMessageField(b, 3, raw)
		}
	}
	return b
}

// ---- 10126 SetPlayerAge: req{consumeLevel 1} rsp{errorCode 1, consumeLevel 2 opt, ----
// maxConsumeLimit 3 opt, cumulativeRecharge 4 opt}（日服年龄；后两字段服务端无真源，置零省略） ----
func ParseSetPlayerAgeReq(data []byte) (int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, err
	}
	return f.Int32(1), nil
}
func MarshalSetPlayerAgeRsp(code, consumeLevel int32) []byte {
	b := appendVarintField(nil, 1, code)
	return appendVarintField(b, 2, consumeLevel)
}

// ---- 10029 ExperienceGetReward: req{id 1 opt, score 2 opt} rsp{errorCode 1, id 2 opt, score 3 opt} ----
func ParseExperienceGetRewardReq(data []byte) (int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, 0, err
	}
	return f.Int32(1), f.Int32(2), nil
}
func MarshalExperienceGetRewardRsp(code, id, score int32) []byte {
	b := appendVarintField(nil, 1, code)
	b = appendVarintField(b, 2, id)
	return appendVarintField(b, 3, score)
}

// ---- 10030 ExperienceTaskGetReward: req{taskIds 1 rep} rsp{errorCode 1, taskIds 2 rep, rewards 3 rep} ----
func ParseExperienceTaskReq(data []byte) ([]int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	return f.Int32s(1), nil
}
func MarshalExperienceTaskRsp(code int32, taskIDs []int32, rewards []*Reward) []byte {
	b := appendVarintField(nil, 1, code)
	for _, v := range taskIDs {
		b = appendVarintField(b, 2, v)
	}
	// field3 rewards：客户端 UIExperienceCtrl.RefreshExperienceTask 直接把 _msg.rewards
	// 交给 UIGetRewards 面板播放获得动画（defId/count 为必读字段），不下发则领奖后无物品弹出。
	for _, r := range rewards {
		if r == nil {
			continue
		}
		if raw, err := proto.Marshal(r); err == nil {
			b = appendMessageField(b, 3, raw)
		}
	}
	return b
}

// ---- 10026 getPower: req{type 1} rsp{errorCode 1, typeId 2} ----
func ParseGetPowerReq(data []byte) (int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, err
	}
	return f.Int32(1), nil
}
func MarshalGetPowerRsp(code, typeID int32) []byte {
	b := appendVarintField(nil, 1, code)
	return appendVarintField(b, 2, typeID)
}

// ---- 10033 ItemUp: req{id 1 opt, num 2 opt} rsp{errorCode 1} ----
func ParseItemUpReq(data []byte) (int32, int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return 0, 0, err
	}
	return f.Int32(1), f.Int32Or(2, 1), nil
}

// ---- 10110 RedPoint: req{ids 1 rep packed} rsp{errorCode 1} ----
func ParseRedPointReq(data []byte) ([]int32, error) {
	f, err := ParseFields(data)
	if err != nil {
		return nil, err
	}
	return f.Int32s(1), nil
}

// ---- 10124 GetCdkReward: req{code 1 str} rsp{errorCode 1, rewards 2 rep} ----
func ParseGetCdkRewardReq(data []byte) (string, error) {
	f, err := ParseFields(data)
	if err != nil {
		return "", err
	}
	return f.String(1), nil
}

// ---- 10125 FunctionOpenPush (Msg_pb wire: repeated functionOpen 1 = {id 1, openTime 2}) ----
// NOTE: the generated Go FunctionOpenPush (PlayerAndMall.pb.go:4345, OpenList varint)
// is wire-incompatible with the client descriptor (Msg_pb.lua:6839-6844: field 1 is
// repeated embedded message; DataManager.lua:5381-5390 reads fo.id/fo.openTime).
// Hand-marshal here; never use the generated type for 10125.
// MarshalErrorOnly encodes Rsps that carry nothing but errorCode
// (ItemUp_S2C, RedPoint_S2C: both declare only field 1).
func MarshalErrorOnly(code int32) []byte {
	return appendVarintField(nil, 1, code)
}
func MarshalFunctionOpenPushManual(openIDs []int32) []byte {
	b := make([]byte, 0, len(openIDs)*8)
	for _, id := range openIDs {
		inner := appendVarintField(nil, 1, id)
		inner = appendVarintField(inner, 2, 0)
		b = appendMessageField(b, 1, inner)
	}
	return b
}
