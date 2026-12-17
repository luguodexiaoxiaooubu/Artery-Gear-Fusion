// M28 肉鸽（Rogue）编解码包装，内部委托 Rogue.pb.go。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// RogueChapter 对应 CHAPTER（chapterId/status required）。
type RogueChapter struct {
	ChapterID int32
	Status    int32
}

// RogueBless 对应 BLESS（id/type required）。
type RogueBless struct {
	ID   int32
	Type int32
}

// RogueAGBean 对应 AGBEAN（agId/hp required）。
type RogueAGBean struct {
	AgID int32
	HP   int32
}

// RogueEventParam 对应 EVENTPARAM（eventId required）。
type RogueEventParam struct {
	EventID        int32
	ParamList      []int32
	ParamBlessList []*RogueBless
}

func rogueBlessListToProto(list []*RogueBless) []*Bless {
	if len(list) == 0 {
		return nil
	}
	out := make([]*Bless, 0, len(list))
	for _, v := range list {
		if v == nil {
			continue
		}
		out = append(out, &Bless{Id: proto.Int32(v.ID), Type: proto.Int32(v.Type)})
	}
	return out
}

func rogueAGBeansToProto(list []*RogueAGBean) []*AGBean {
	if len(list) == 0 {
		return nil
	}
	out := make([]*AGBean, 0, len(list))
	for _, v := range list {
		if v == nil {
			continue
		}
		out = append(out, &AGBean{AgId: proto.Int32(v.AgID), Hp: proto.Int32(v.HP)})
	}
	return out
}

func rogueEventParamsToProto(list []*RogueEventParam) []*EventParam {
	if len(list) == 0 {
		return nil
	}
	out := make([]*EventParam, 0, len(list))
	for _, v := range list {
		if v == nil {
			continue
		}
		out = append(out, &EventParam{
			EventId:        proto.Int32(v.EventID),
			ParamList:      v.ParamList,
			ParamBlessList: rogueBlessListToProto(v.ParamBlessList),
		})
	}
	return out
}

// RogueBranchEvent 对应 BRANCHEVENT（branchId/branchIsValid required）。
type RogueBranchEvent struct {
	BranchID      int32
	GroupEventID  int32
	GroupParams   []*RogueEventParam
	FinishGroup   []int32
	BranchIsValid bool
}

// RogueNode 对应 NODE（id required，其余 optional）。
type RogueNode struct {
	ID                int32
	NodeEventID       int32
	GroupEventID      int32
	GroupParams       []*RogueEventParam
	FinishGroup       []int32
	BranchID          int32
	BranchEvents      []*RogueBranchEvent
	FinishBranch      []int32
	GroupEventIsValid bool
}

func rogueNodeToProto(v *RogueNode) *Node {
	if v == nil {
		return nil
	}
	out := &Node{
		Id:           proto.Int32(v.ID),
		GroupParams:  rogueEventParamsToProto(v.GroupParams),
		FinishGroup:  v.FinishGroup,
		FinishBranch: v.FinishBranch,
	}
	if v.NodeEventID > 0 {
		out.NodeEventId = proto.Int32(v.NodeEventID)
	}
	if v.GroupEventID > 0 {
		out.GroupEventId = proto.Int32(v.GroupEventID)
	}
	if v.BranchID > 0 {
		out.BranchId = proto.Int32(v.BranchID)
	}
	for _, be := range v.BranchEvents {
		if be == nil {
			continue
		}
		pbe := &BranchEvent{
			BranchId:      proto.Int32(be.BranchID),
			GroupParams:   rogueEventParamsToProto(be.GroupParams),
			FinishGroup:   be.FinishGroup,
			BranchIsValid: proto.Bool(be.BranchIsValid),
		}
		if be.GroupEventID > 0 {
			pbe.GroupEventId = proto.Int32(be.GroupEventID)
		}
		out.BranchEvents = append(out.BranchEvents, pbe)
	}
	if v.GroupEventIsValid {
		out.GroupEventIsValid = proto.Bool(true)
	}
	return out
}

// RogueSection 对应 SECTION（sectionId required）。
type RogueSection struct {
	SectionID int32
	CurNode   *RogueNode
	NodeList  []int32
}

func rogueSectionToProto(v *RogueSection) *Section {
	if v == nil {
		return nil
	}
	return &Section{
		SectionId: proto.Int32(v.SectionID),
		CurNode:   rogueNodeToProto(v.CurNode),
		NodeList:  v.NodeList,
	}
}

func rogueSectionsToProto(list []*RogueSection) []*Section {
	if len(list) == 0 {
		return nil
	}
	out := make([]*Section, 0, len(list))
	for _, v := range list {
		if ps := rogueSectionToProto(v); ps != nil {
			out = append(out, ps)
		}
	}
	return out
}

// RogueRewardGroup 对应 REWARDGROUP（isTimes required + rewards）。
type RogueRewardGroup struct {
	IsTimes bool
	Rewards []*Reward
}

// RogueBlessEnhancedBean 对应 BLESSENHANCEDBEAN（blessId/beforeType/afterType required）。
type RogueBlessEnhancedBean struct {
	BlessID    int32
	BeforeType int32
	AfterType  int32
}

func rogueBlessEnhancedToProto(v *RogueBlessEnhancedBean) *BlessEnhancedBean {
	if v == nil {
		return nil
	}
	return &BlessEnhancedBean{
		BlessId:    proto.Int32(v.BlessID),
		BeforeType: proto.Int32(v.BeforeType),
		AfterType:  proto.Int32(v.AfterType),
	}
}

// GetChapterInfoS2C 是 CHAPTERSETTLEINFO.chapterInfo（required）的类型载体，同时是 350000 回包内容。
type GetChapterInfoS2C struct {
	ErrorCode        int32
	Chapters         []*RogueChapter
	RefreshTime      int32
	MultiRewardTimes int32
	CurChapterID     int32
	CurSection       *RogueSection
	RoguePoints      []int32
	CD               int32
	Ags              []*RogueAGBean
	RogueHandBooks   []int32
	Auto             bool
	SupportAgs       []int32
	Buffs            []int32
	Cores            []int32
	IsSetSupportAG   bool
	WinSections      []*RogueSection
}

func chapterInfoToProto(errCode int32, v *GetChapterInfoS2C) *GetChapterInfo_S2C {
	out := &GetChapterInfo_S2C{
		ErrorCode:        proto.Int32(errCode),
		RefreshTime:      proto.Int32(v.RefreshTime),
		MultiRewardTimes: proto.Int32(v.MultiRewardTimes),
		CurChapterId:     proto.Int32(v.CurChapterID),
		CurSection:       rogueSectionToProto(v.CurSection),
		RoguePoints:      v.RoguePoints,
		Cd:               proto.Int32(v.CD),
		Ags:              rogueAGBeansToProto(v.Ags),
		RogueHandBooks:   v.RogueHandBooks,
		Auto:             proto.Bool(v.Auto),
		SupportAgs:       v.SupportAgs,
		Buffs:            v.Buffs,
		Cores:            v.Cores,
		IsSetSupportAG:   proto.Bool(v.IsSetSupportAG),
		WinSections:      rogueSectionsToProto(v.WinSections),
	}
	for _, c := range v.Chapters {
		if c == nil {
			continue
		}
		out.Chapters = append(out.Chapters, &Chapter{
			ChapterId: proto.Int32(c.ChapterID),
			Status:    proto.Int32(c.Status),
		})
	}
	return out
}

// BuildGetChapterInfoS2C 编码 350000 回包。
func BuildGetChapterInfoS2C(v *GetChapterInfoS2C) []byte {
	code := int32(Err_Success)
	if v != nil {
		code = v.ErrorCode
	}
	if v != nil && code == int32(Err_Success) {
		return marshalProtoOrLog("BuildGetChapterInfoS2C", chapterInfoToProto(code, v))
	}
	return marshalProtoOrLog("BuildGetChapterInfoS2C", &GetChapterInfo_S2C{ErrorCode: proto.Int32(code)})
}

// BuildGetSectionInfoS2C 编码 350001（curSection=1, winSections=2, errorCode=3, supportAgEvent=4, enhancedIdList=10）。
func BuildGetSectionInfoS2C(errCode int32, cur *RogueSection, winSections []*RogueSection, supportAgEvent bool, enhancedIDList []int32) []byte {
	return marshalProtoOrLog("BuildGetSectionInfoS2C", &GetSectionInfo_S2C{
		CurSection:     rogueSectionToProto(cur),
		WinSections:    rogueSectionsToProto(winSections),
		ErrorCode:      proto.Int32(errCode),
		SupportAgEvent: proto.Bool(supportAgEvent),
		EnhancedIdList: enhancedIDList,
	})
}

// BuildConfirmNodeS2C 编码 350002（required curSection=1 + errorCode=2）。
func BuildConfirmNodeS2C(errCode int32, cur *RogueSection) []byte {
	return marshalProtoPartialOrLog("BuildConfirmNodeS2C", &ConfirmNode_S2C{
		CurSection: rogueSectionToProto(cur),
		ErrorCode:  proto.Int32(errCode),
	})
}

// ConfirmNodeReq 解码 350002 请求（required nodeId = 3）。
func ConfirmNodeReq(data []byte) (nodeID int32, err error) {
	var m ConfirmNode
	if err := proto.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetNodeId(), nil
}

// RogueConfirmEventReq 是 350003 的请求体（全 optional）。
type RogueConfirmEventReq struct {
	GroupEventID   int32
	BranchID       int32
	BranchGroupID  int32
	Param          int32
	StopEvent      bool
	SupportAgEvent bool
	RecoverParam   int32
	ParamList      []int32
}

// ConfirmEventReq 解码 350003 请求。
func ConfirmEventReq(data []byte) (*RogueConfirmEventReq, error) {
	var m ConfirmEvent
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &RogueConfirmEventReq{
		GroupEventID:   m.GetGroupEventId(),
		BranchID:       m.GetBranchId(),
		BranchGroupID:  m.GetBranchGroupId(),
		Param:          m.GetParam(),
		StopEvent:      m.GetStopEvent(),
		SupportAgEvent: m.GetSupportAgEvent(),
		RecoverParam:   m.GetRecoverParam(),
		ParamList:      m.GetParamList(),
	}, nil
}

// RogueSettleInfo 是 CHAPTERSETTLEINFO 的填值载体。
type RogueSettleInfo struct {
	ChapterInfo   *GetChapterInfoS2C
	ChapterID     int32
	BlessList     []*RogueBless
	IncreaseCores []int32
	Point         int32
}

// ConfirmEventBody 是 350003 回包的完整填值载体。
type ConfirmEventBody struct {
	CurSection     *RogueSection
	WinSections    []*RogueSection
	ErrorCode      int32
	Enhanced       *RogueBlessEnhancedBean
	BlessList      []*RogueBless
	SupportAgEvent bool
	EnhancedIDList []int32
	RecoverStore   []*RogueAGBean
	SettleInfo     *RogueSettleInfo
	RewardGroups   []*RogueRewardGroup
}

func rogueSettleInfoToProto(info *RogueSettleInfo) *ChapterSettleInfo {
	if info == nil || info.ChapterInfo == nil {
		return nil
	}
	return &ChapterSettleInfo{
		ChapterInfo:   chapterInfoToProto(info.ChapterInfo.ErrorCode, info.ChapterInfo),
		ChapterId:     proto.Int32(info.ChapterID),
		BlessList:     rogueBlessListToProto(info.BlessList),
		IncreaseCores: info.IncreaseCores,
		Point:         proto.Int32(info.Point),
	}
}

// BuildConfirmEventFullS2C 编码 350003 完整回包（含 enhanced/blessList/settleInfo/rewardGroups）。
func BuildConfirmEventFullS2C(v *ConfirmEventBody) []byte {
	if v == nil {
		return marshalProtoOrLog("BuildConfirmEventFullS2C", &ConfirmEvent_S2C{ErrorCode: proto.Int32(int32(Err_ParamError))})
	}
	msg := &ConfirmEvent_S2C{
		CurSection:     rogueSectionToProto(v.CurSection),
		WinSections:    rogueSectionsToProto(v.WinSections),
		ErrorCode:      proto.Int32(v.ErrorCode),
		Enhanced:       rogueBlessEnhancedToProto(v.Enhanced),
		BlessList:      rogueBlessListToProto(v.BlessList),
		EnhancedIdList: v.EnhancedIDList,
		RecoverStore:   rogueAGBeansToProto(v.RecoverStore),
		SettleInfo:     rogueSettleInfoToProto(v.SettleInfo),
	}
	if v.SupportAgEvent {
		msg.SupportAgEvent = proto.Bool(true)
	}
	for _, g := range v.RewardGroups {
		if g == nil {
			continue
		}
		msg.RewardGroups = append(msg.RewardGroups, &RewardGroup{
			IsTimes: proto.Bool(g.IsTimes),
			Rewards: rewardsToREWARDs(g.Rewards),
		})
	}
	return marshalProtoPartialOrLog("BuildConfirmEventFullS2C", msg)
}

// ---- 其余请求解码 ----

// GetSectionInfoReq 解码 350001（required chapterId = 1）。
func GetSectionInfoReq(data []byte) (chapterID int32, err error) {
	var m GetSectionInfo
	if err := proto.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetChapterId(), nil
}

// SetSupportAGReq 解码 350004（squidId=1, supportId=2, chapterId=3 全 required）。
func SetSupportAGReq(data []byte) (squadID, supportID, chapterID int32, err error) {
	var m SetSupportAG
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, 0, 0, err
	}
	if m.SquidId == nil {
		return 0, 0, 0, (&Fields{}).RequireField(1, "squidId")
	}
	return m.GetSquidId(), m.GetSupportId(), m.GetChapterId(), nil
}

// GetRoguePointRewardReq 解码 350005（repeated int32 id = 1）。
func GetRoguePointRewardReq(data []byte) ([]int32, error) {
	var m GetRoguePointReward
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m.GetId(), nil
}

// GetRogueHandBookRewardReq 解码 350006（repeated int32 id = 1）。
func GetRogueHandBookRewardReq(data []byte) ([]int32, error) {
	var m GetRogueHandBookReward
	if err := proto.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return m.GetId(), nil
}

// BlessEnhancedReq 解码 350007（blessId=1, change=2 全 required）。
func BlessEnhancedReq(data []byte) (blessID int32, change bool, err error) {
	var m BlessEnhanced
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, false, err
	}
	if m.BlessId == nil {
		return 0, false, (&Fields{}).RequireField(1, "blessId")
	}
	return m.GetBlessId(), m.GetChange(), nil
}

// RecoverRogueAGReq 解码 350011（agId=1, operate=2, cost=3 全 required）。
func RecoverRogueAGReq(data []byte) (agID, operate, cost int32, err error) {
	var m RecoverRogueAG
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, 0, 0, err
	}
	if m.AgId == nil {
		return 0, 0, 0, (&Fields{}).RequireField(1, "agId")
	}
	return m.GetAgId(), m.GetOperate(), m.GetCost(), nil
}

// RecoverAGReq 解码 350016（agId=1, cost=2, operate=3 全 required）。
func RecoverAGReq(data []byte) (agID, cost, operate int32, err error) {
	var m RecoverAG
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, 0, 0, err
	}
	if m.AgId == nil {
		return 0, 0, 0, (&Fields{}).RequireField(1, "agId")
	}
	return m.GetAgId(), m.GetCost(), m.GetOperate(), nil
}

// SetRogueAutoReq 解码 350019（required auto = 1）。
func SetRogueAutoReq(data []byte) (auto bool, err error) {
	var m SetRogueAuto
	if err := proto.Unmarshal(data, &m); err != nil {
		return false, err
	}
	return m.GetAuto(), nil
}

// ---- 其余响应编码 ----

// BuildSetSupportAGS2C 编码 350004 回包（required errorCode = 1）。
func BuildSetSupportAGS2C(errCode int32) []byte {
	return marshalProtoOrLog("BuildSetSupportAGS2C", &SetSupportAG_S2C{ErrorCode: proto.Int32(errCode)})
}

// BuildRogueRewardS2C 编码 350005 / 350006 共用回包（errorCode=1 + repeated REWARD reward=2）。
func BuildRogueRewardS2C(errCode int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("BuildRogueRewardS2C", &GetRoguePointReward_S2C{
		ErrorCode: proto.Int32(errCode),
		Reward:    rewardsToREWARDs(rewards),
	})
}

// BuildBlessEnhancedS2C 编码 350007 回包（errorCode=3 required）。
func BuildBlessEnhancedS2C(errCode int32, bean *RogueBlessEnhancedBean, blessList []*RogueBless) []byte {
	return marshalProtoOrLog("BuildBlessEnhancedS2C", &BlessEnhanced_S2C{
		EnhancedBean: rogueBlessEnhancedToProto(bean),
		BlessList:    rogueBlessListToProto(blessList),
		ErrorCode:    proto.Int32(errCode),
	})
}

// BuildGetRogueHandBookS2C 编码 350010 回包。
func BuildGetRogueHandBookS2C(errCode int32, supportAgs, buffs, cores []int32) []byte {
	return marshalProtoOrLog("BuildGetRogueHandBookS2C", &GetRogueHandBook_S2C{
		ErrorCode:  proto.Int32(errCode),
		SupportAgs: supportAgs,
		Buffs:      buffs,
		Cores:      cores,
	})
}

// BuildRecoverStoreS2C 编码 350011/350014/350015/350017 共用回包。
func BuildRecoverStoreS2C(errCode int32, store []*RogueAGBean) []byte {
	return marshalProtoOrLog("BuildRecoverStoreS2C", &RecoverRogueAG_S2C{
		ErrorCode:    proto.Int32(errCode),
		RecoverStore: rogueAGBeansToProto(store),
	})
}

// BuildRogueBattleSettleS2C 编码 350012（required errorCode = 6）。
func BuildRogueBattleSettleS2C(errCode int32, cur *RogueSection, winSections []*RogueSection, ags []*RogueAGBean, isWin bool, demage []*DemageInfo, rogueCoin int32) []byte {
	return marshalProtoPartialOrLog("BuildRogueBattleSettleS2C", &RogueBattleSettle_S2C{
		CurSection:  rogueSectionToProto(cur),
		WinSections: rogueSectionsToProto(winSections),
		ErrorCode:   proto.Int32(errCode),
		Ags:         rogueAGBeansToProto(ags),
		IsWin:       proto.Bool(isWin),
		DemageInfo:  demage,
		RogueCoin:   proto.Int32(rogueCoin),
	})
}

// BuildGetExploreInfoS2C 编码 350013（errorCode=1 + supportId=4 皆 required）。
func BuildGetExploreInfoS2C(errCode int32, blessList []*RogueBless, increaseCores []int32, supportID int32) []byte {
	return marshalProtoOrLog("BuildGetExploreInfoS2C", &GetExploreInfo_S2C{
		ErrorCode:     proto.Int32(errCode),
		BlessList:     rogueBlessListToProto(blessList),
		IncreaseCores: increaseCores,
		SupportId:     proto.Int32(supportID),
	})
}

// BuildQuitChapterSettleS2C 编码 350018（required errorCode=1 + settleInfo=2，两者都是 required）。
func BuildQuitChapterSettleS2C(errCode int32, info *RogueSettleInfo) []byte {
	return marshalProtoPartialOrLog("BuildQuitChapterSettleS2C", &QuitChapterSettle_S2C{
		ErrorCode:  proto.Int32(errCode),
		SettleInfo: rogueSettleInfoToProto(info),
	})
}

// BuildSetRogueAutoS2C 编码 350019（required errorCode=1 + auto=2）。
func BuildSetRogueAutoS2C(errCode int32, auto bool) []byte {
	return marshalProtoOrLog("BuildSetRogueAutoS2C", &SetRogueAuto_S2C{
		ErrorCode: proto.Int32(errCode),
		Auto:      proto.Bool(auto),
	})
}

// BuildRogueRedDotPush 编码 350009（消息无字段，空体即可）。
func BuildRogueRedDotPush() []byte { return nil }
