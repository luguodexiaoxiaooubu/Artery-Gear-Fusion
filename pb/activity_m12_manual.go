package pb

import (
	"google.golang.org/protobuf/proto"
)

// M12 活动域（随机兑换商店、活动商店列表、莱莎炼金、积分排行、活动推送）编解码，
// 内部委托 Activity.pb.go（12004 ActivityInfo 原型缺失，保留轻量 wire 编码）。

// ---- 12006 / 12007 / 12008 随机兑换商店 ----

type AjaxRandPoolBean struct {
	ID            int32
	RewardPool    int32
	ItemType      int32
	DropItemID    int32
	DropPoolValue int32
}

type AjaxRandomGroupBean struct {
	ID              int32
	Turn            int32
	Refresh         bool
	RandPoolBeanMap []AjaxRandPoolBean
}

func randomGroupBeanToProto(g *AjaxRandomGroupBean) *RandomGroupBean {
	if g == nil {
		return nil
	}
	list := make([]*RandPoolBean, 0, len(g.RandPoolBeanMap))
	for _, b := range g.RandPoolBeanMap {
		list = append(list, &RandPoolBean{
			Id:            proto.Int32(b.ID),
			RewardPool:    proto.Int32(b.RewardPool),
			ItemType:      proto.Int32(b.ItemType),
			DropItemId:    proto.Int32(b.DropItemID),
			DropPoolValue: proto.Int32(b.DropPoolValue),
		})
	}
	return &RandomGroupBean{
		Id:              proto.Int32(g.ID),
		Turn:            proto.Int32(g.Turn),
		Refresh:         proto.Bool(g.Refresh),
		RandPoolBeanMap: list,
	}
}

// UnmarshalGetRandomGroupBean 解析 12006 请求：GetRandomGroupBean{groupId=1}
func UnmarshalGetRandomGroupBean(data []byte) (int32, error) {
	var m GetRandomGroupBean
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetGroupId(), nil
}

// MarshalGetRandomGroupBeanS2C 编码 12006 响应：GetRandomGroupBean_S2C{errorCode=1, randGroup=2}
func MarshalGetRandomGroupBeanS2C(errorCode int32, group *AjaxRandomGroupBean) []byte {
	return marshalProtoOrLog("MarshalGetRandomGroupBeanS2C", &GetRandomGroupBean_S2C{
		ErrorCode: proto.Int32(errorCode),
		RandGroup: randomGroupBeanToProto(group),
	})
}

type BuyRandGoodsReq struct {
	ThisTurn int32
	Num      int32
	GroupID  int32
}

// UnmarshalBuyRandGoods 解析 12007 / 12008 请求：BuyRandGoods{thisTurn=1, num=2, groupId=3}
func UnmarshalBuyRandGoods(data []byte) (*BuyRandGoodsReq, error) {
	var m BuyRandGoods
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &BuyRandGoodsReq{
		ThisTurn: m.GetThisTurn(),
		Num:      m.GetNum(),
		GroupID:  m.GetGroupId(),
	}, nil
}

// MarshalGetRandPoolBeanS2C 编码 12007 / 12008 响应：GetRandPoolBean_S2C{errorCode=1, randGroup=2, rewards=3}
func MarshalGetRandPoolBeanS2C(errorCode int32, group *AjaxRandomGroupBean, rewards []*Reward) []byte {
	return marshalProtoOrLog("MarshalGetRandPoolBeanS2C", &GetRandPoolBean_S2C{
		ErrorCode: proto.Int32(errorCode),
		RandGroup: randomGroupBeanToProto(group),
		Rewards:   rewardsToREWARDs(rewards),
	})
}

// ---- 12009 EventStoreList ----

type EventStoreListReq struct {
	StoreID int32
	GroupID int32
}

// UnmarshalStoreList 解析 12009 请求：StoreList{storeId=1, groupId=2}
func UnmarshalStoreList(data []byte) (*EventStoreListReq, error) {
	var m StoreList
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &EventStoreListReq{
		StoreID: m.GetStoreId(),
		GroupID: m.GetGroupId(),
	}, nil
}

// MarshalStoreListS2C 编码 12009 响应：StoreList_S2C{errorCode=1, store=2}
func MarshalStoreListS2C(errorCode int32, store *Store) []byte {
	return marshalProtoOrLog("MarshalStoreListS2C", &StoreList_S2C{
		ErrorCode: proto.Int32(errorCode),
		Store:     storeToProto(store),
	})
}

// ---- 12025 GetPointRankReward ----

type GetPointRankRewardReq struct {
	ID      int32
	GroupID int32
}

// UnmarshalGetPointRankReward 解析 12025 请求：GetPointRankReward{id=1, groupId=2}
func UnmarshalGetPointRankReward(data []byte) (*GetPointRankRewardReq, error) {
	var m GetPointRankReward
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &GetPointRankRewardReq{
		ID:      m.GetId(),
		GroupID: m.GetGroupId(),
	}, nil
}

// MarshalGetPointRankRewardS2C 编码 12025 响应：GetPointRankReward_S2C{errorCode=1, rewards=2}
func MarshalGetPointRankRewardS2C(errorCode int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("MarshalGetPointRankRewardS2C", &GetPointRankReward_S2C{
		ErrorCode: proto.Int32(errorCode),
		Rewards:   rewardsToREWARDs(rewards),
	})
}

// ---- 12021 / 12022 / 12023 / 12024 莱莎炼金 ----

type AjaxAlchemyItem struct {
	ID      int32
	Count   int32
	Quality int32
}

func alchemyItemToProto(it AjaxAlchemyItem) *AlchemyItem {
	out := &AlchemyItem{
		Id:    proto.Int32(it.ID),
		Count: proto.Int32(it.Count),
	}
	if it.Quality > 0 {
		out.Quality = proto.Int32(it.Quality)
	}
	return out
}

func alchemyItemsToProto(items []AjaxAlchemyItem) []*AlchemyItem {
	out := make([]*AlchemyItem, 0, len(items))
	for _, it := range items {
		out = append(out, alchemyItemToProto(it))
	}
	return out
}

type AjaxAlchemyExploreArea struct {
	ID    int32
	State int32
}

func alchemyAreasToProto(areas []AjaxAlchemyExploreArea) []*AlchemyExploreArea {
	out := make([]*AlchemyExploreArea, 0, len(areas))
	for _, a := range areas {
		out = append(out, &AlchemyExploreArea{
			Id:    proto.Int32(a.ID),
			State: proto.Int32(a.State),
		})
	}
	return out
}

type AlchemyExploreReq struct {
	AlchemyID int32
	AreaID    int32
	TaskID    int32
}

// UnmarshalAlchemyExplore 解析 12021 请求：AlchemyExplore{alchemyId=1, areaId=2, taskId=3}
func UnmarshalAlchemyExplore(data []byte) (*AlchemyExploreReq, error) {
	var m AlchemyExplore
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &AlchemyExploreReq{
		AlchemyID: m.GetAlchemyId(),
		AreaID:    m.GetAreaId(),
		TaskID:    m.GetTaskId(),
	}, nil
}

// MarshalAlchemyExploreS2C 编码 12021 响应：AlchemyExplore_S2C{errorCode=1, task=2}
func MarshalAlchemyExploreS2C(errorCode int32, taskID int32, endTime uint32) []byte {
	out := &AlchemyExplore_S2C{ErrorCode: proto.Int32(errorCode)}
	if taskID > 0 {
		out.Task = &AlchemyExploreTask{
			Id:      proto.Int32(taskID),
			EndTime: proto.Uint32(endTime),
		}
	}
	return marshalProtoOrLog("MarshalAlchemyExploreS2C", out)
}

// UnmarshalAlchemyExploreCancel 解析 12022 请求：AlchemyExploreCancel{alchemyId=1}
func UnmarshalAlchemyExploreCancel(data []byte) (int32, error) {
	var m AlchemyExploreCancel
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetAlchemyId(), nil
}

// MarshalAlchemyExploreCancelS2C 编码 12022 响应：AlchemyExploreCancel_S2C{errorCode=1}
func MarshalAlchemyExploreCancelS2C(errorCode int32) []byte {
	return marshalProtoOrLog("MarshalAlchemyExploreCancelS2C", &AlchemyExploreCancel_S2C{ErrorCode: proto.Int32(errorCode)})
}

// UnmarshalAlchemyExploreFinish 解析 12023 请求：AlchemyExploreFinish{alchemyId=1}
func UnmarshalAlchemyExploreFinish(data []byte) (int32, error) {
	var m AlchemyExploreFinish
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetAlchemyId(), nil
}

// MarshalAlchemyExploreFinishS2C 编码 12023 响应：AlchemyExploreFinish_S2C{errorCode=1, rewardItem=2, taskId=3}
func MarshalAlchemyExploreFinishS2C(errorCode int32, items []AjaxAlchemyItem, taskID int32) []byte {
	out := &AlchemyExploreFinish_S2C{
		ErrorCode:  proto.Int32(errorCode),
		RewardItem: alchemyItemsToProto(items),
	}
	if taskID > 0 {
		out.TaskId = proto.Int32(taskID)
	}
	return marshalProtoOrLog("MarshalAlchemyExploreFinishS2C", out)
}

type AlchemyTaskFinishReq struct {
	TaskID    int32
	AlchemyID int32
}

// UnmarshalAlchemyTaskFinish 解析 12024 请求：AlchemyTaskFinish{taskId=1, alchemyId=2}
func UnmarshalAlchemyTaskFinish(data []byte) (*AlchemyTaskFinishReq, error) {
	var m AlchemyTaskFinish
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return nil, err
	}
	return &AlchemyTaskFinishReq{
		TaskID:    m.GetTaskId(),
		AlchemyID: m.GetAlchemyId(),
	}, nil
}

// MarshalAlchemyTaskFinishS2C 编码 12024 响应：AlchemyTaskFinish_S2C
func MarshalAlchemyTaskFinishS2C(errorCode, taskID int32, rewards []AjaxAlchemyItem, finishTasks []int32, areas []AjaxAlchemyExploreArea, balance ...[]AjaxAlchemyItem) []byte {
	var bal []AjaxAlchemyItem
	if len(balance) > 0 {
		bal = balance[0]
	}
	return MarshalAlchemyTaskFinishS2CFull(errorCode, taskID, rewards, finishTasks, nil, areas, bal)
}

// MarshalAlchemyTaskFinishS2CFull 编码 12024 全字段；unfinishedTask 是协议 field 5。
func MarshalAlchemyTaskFinishS2CFull(errorCode, taskID int32, rewards []AjaxAlchemyItem, finishTasks, unfinishedTasks []int32, areas []AjaxAlchemyExploreArea, balance []AjaxAlchemyItem) []byte {
	out := &AlchemyTaskFinish_S2C{
		ErrorCode:      proto.Int32(errorCode),
		RewardItem:     alchemyItemsToProto(rewards),
		FinishTask:     finishTasks,
		UnfinishedTask: unfinishedTasks,
		Areas:          alchemyAreasToProto(areas),
		Balance:        alchemyItemsToProto(balance),
	}
	if taskID > 0 {
		out.TaskId = proto.Int32(taskID)
	}
	return marshalProtoOrLog("MarshalAlchemyTaskFinishS2CFull", out)
}

// ---- M12 S2C 推送构建 ----

type AjaxNotice struct {
	Title       string
	Description string
	StartTime   int32
	EndTime     int32
	Bg          string
	Type        int32
	Model       int32
	Sidebar     string
	IsNew       bool
	Schedule    []int32
	Sort        int32
	ID          int32
}

// MarshalNoticePush 编码 12001 Notice_S2C_Push{notice=1 repeated}
func MarshalNoticePush(notices []AjaxNotice) []byte {
	list := make([]*Notice, 0, len(notices))
	for _, n := range notices {
		list = append(list, &Notice{
			Title:       proto.String(n.Title),
			Description: proto.String(n.Description),
			StartTime:   proto.Int32(n.StartTime),
			EndTime:     proto.Int32(n.EndTime),
			Bg:          proto.String(n.Bg),
			Type:        proto.Int32(n.Type),
			Model:       proto.Int32(n.Model),
			Sidebar:     proto.String(n.Sidebar),
			IsNew:       proto.Bool(n.IsNew),
			Schedule:    n.Schedule,
			Sort:        proto.Int32(n.Sort),
			Id:          proto.Int32(n.ID),
		})
	}
	return marshalProtoOrLog("MarshalNoticePush", &Notice_S2C_Push{Notice: list})
}

type AjaxSignMessage struct {
	ID        int32
	Get       []int32
	Can       []int32
	Sort      int32
	Type      int32
	StartTime int32
	EndTime   int32
}

// MarshalSignPush 编码 12002 Sign_S2C_Push{message=1 repeated, refreshTime=2}
func MarshalSignPush(messages []AjaxSignMessage, refreshTime int32) []byte {
	list := make([]*SigeMessage, 0, len(messages))
	for _, s := range messages {
		list = append(list, &SigeMessage{
			Id:        proto.Int32(s.ID),
			Get:       s.Get,
			Can:       s.Can,
			Sort:      proto.Int32(s.Sort),
			Type:      proto.Int32(s.Type),
			StartTime: proto.Int32(s.StartTime),
			EndTime:   proto.Int32(s.EndTime),
		})
	}
	out := &Sign_S2C_Push{Message: list}
	if refreshTime > 0 {
		out.RefreshTime = proto.Int32(refreshTime)
	}
	return marshalProtoOrLog("MarshalSignPush", out)
}

// MarshalActivityInfoPush 编码 12004 ActivityInfo{openTimeEventId=1 repeated}
func MarshalActivityInfoPush(eventIDs []int32) []byte {
	w := NewWireBuf(16 + len(eventIDs)*4)
	w.Ints(1, eventIDs)
	return w.Bytes()
}

// MarshalActivityGroupPush 编码 12011 ActivityGroup_S2C_Push{id=1, chapter=2 repeated}
func MarshalActivityGroupPush(id int32, chapters []*ActivityChapter) []byte {
	list := make([]*PBActivityChapter, 0, len(chapters))
	for _, ch := range chapters {
		if ch == nil {
			continue
		}
		pbCh, err := activityChapterToProto(ch)
		if err == nil && pbCh != nil {
			list = append(list, pbCh)
		}
	}
	return marshalProtoOrLog("MarshalActivityGroupPush", &ActivityGroup_S2C_Push{
		Id:      proto.Int32(id),
		Chapter: list,
	})
}

// MarshalSignRewardPush 编码 12012 Sign_Reward_Push{day=1, id=2, rewards=3 repeated}
func MarshalSignRewardPush(day, id int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("MarshalSignRewardPush", &Sign_Reward_Push{
		Day:     proto.Int32(day),
		Id:      proto.Int32(id),
		Rewards: rewardsToREWARDs(rewards),
	})
}

// MarshalAlchemyPush 编码 12020 AlchemyPush{alchemyInfo=1}（兼容旧签名，不带仓库列表）。
func MarshalAlchemyPush(alchemyID int32, finishTasks, unfinishedTasks []int32, areas []AjaxAlchemyExploreArea, curTaskID int32, curEndTime uint32) []byte {
	return MarshalAlchemyPushWithRepo(alchemyID, nil, finishTasks, unfinishedTasks, areas, curTaskID, curEndTime)
}

// MarshalAlchemyPushWithRepo 编码 12020 AlchemyPush{alchemyInfo=1}（完整包含 repository.items）。
func MarshalAlchemyPushWithRepo(alchemyID int32, repoItems []AjaxAlchemyItem, finishTasks, unfinishedTasks []int32, areas []AjaxAlchemyExploreArea, curTaskID int32, curEndTime uint32) []byte {
	m := &AlchemyExploreMap{
		Areas: alchemyAreasToProto(areas),
	}
	if curTaskID > 0 {
		m.Task = &AlchemyExploreTask{
			Id:      proto.Int32(curTaskID),
			EndTime: proto.Uint32(curEndTime),
		}
	}
	data := &AlchemyData{
		Id:             proto.Int32(alchemyID),
		Repository:     &AlchemyRepository{Items: alchemyItemsToProto(repoItems)},
		ExploreMap:     m,
		FinishTask:     finishTasks,
		UnfinishedTask: unfinishedTasks,
	}
	return marshalProtoPartialOrLog("MarshalAlchemyPush", &AlchemyPush{
		AlchemyInfo: data,
	})
}
