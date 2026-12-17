package pb

// 活动扩展域（M20 解谜 / M23 回归累充累消 / M24 全服Boss+角色任务+奖励树）：
// M20、M23 回归、M24 全服Boss/奖励树/活动积分已委托 Activity.pb.go / GlobalBoss.pb.go；
// M23 累充累消与 M24 角色专属任务（原型未收于 server/proto/*.proto）保留轻量 wire 编码。

import (
	"log"

	"google.golang.org/protobuf/proto"
)

func axRewards(b *WireBuf, num int32, rewards []*Reward) {
	for _, r := range rewards {
		if r == nil {
			continue
		}
		raw, err := proto.Marshal(r)
		if err != nil {
			continue
		}
		b.Msg(num, raw)
	}
}

func axUnmarshalPartial[T any, PT interface {
	*T
	proto.Message
}](raw []byte) PT {
	if raw == nil {
		return nil
	}
	var m T
	if len(raw) > 0 {
		if err := protoUnmarshalPartial.Unmarshal(raw, PT(&m)); err != nil {
			log.Printf("[PB] axUnmarshalPartial %T failed: %v", PT(&m), err)
		}
	}
	return PT(&m)
}

func axUnmarshalSlicePartial[T any, PT interface {
	*T
	proto.Message
}](raws [][]byte) []PT {
	out := make([]PT, 0, len(raws))
	for _, raw := range raws {
		var m T
		if len(raw) > 0 {
			if err := protoUnmarshalPartial.Unmarshal(raw, PT(&m)); err != nil {
				log.Printf("[PB] axUnmarshalSlicePartial %T failed: %v", PT(&m), err)
				continue
			}
		}
		out = append(out, PT(&m))
	}
	return out
}

// ---- M20 拼图 / 关卡小游戏 / 推理解谜 ----

// AjaxJigsaw 对应 JIGSAW{id=1,index=2,status=3}。
type AjaxJigsaw struct {
	ID     int32
	Index  int32
	Status int32
}

// AjaxLevel 对应 LEVELGAMEINFO.unlock 元素 LEVEL{id=1,complete=2}。
type AjaxLevel struct {
	ID       int32
	Complete bool
}

// AjaxClue 对应 CLUE{id=1}。
type AjaxClue struct {
	ID int32
}

// AjaxSandboxBase 对应 SANDBOXBASE{id=1,clue=2}。
type AjaxSandboxBase struct {
	ID     int32
	ClueID int32
}

// MarshalJigsawInfo 编码 JIGSAWINFO{point=1,needPointForNextPiece=2,jigsaws=3,redPoint=4}。
func MarshalJigsawInfo(point, needPoint int32, jigsaws []AjaxJigsaw, redPoint bool) []byte {
	list := make([]*Jigsaw, 0, len(jigsaws))
	for _, j := range jigsaws {
		list = append(list, &Jigsaw{
			Id:     proto.Int32(j.ID),
			Index:  proto.Int32(j.Index),
			Status: proto.Int32(j.Status),
		})
	}
	return marshalProtoOrLog("MarshalJigsawInfo", &JigsawInfo{
		Point:                 proto.Int32(point),
		NeedPointForNextPiece: proto.Int32(needPoint),
		Jigsaws:               list,
		RedPoint:              proto.Bool(redPoint),
	})
}

// MarshalLevelGameInfo 编码 LEVELGAMEINFO{unlock=1,maxScore=2}。
func MarshalLevelGameInfo(levels []AjaxLevel, maxScore int32) []byte {
	list := make([]*Level, 0, len(levels))
	for _, l := range levels {
		list = append(list, &Level{
			Id:       proto.Int32(l.ID),
			Complete: proto.Bool(l.Complete),
		})
	}
	return marshalProtoOrLog("MarshalLevelGameInfo", &LevelGameInfo{
		Unlock:   list,
		MaxScore: proto.Int32(maxScore),
	})
}

// MarshalSandbox 编码 SANDBOX{id=1,bases=2,endingIds=3,clues=4}。
func MarshalSandbox(id int32, bases []AjaxSandboxBase, endingIDs []int32, clues []AjaxClue) []byte {
	pbBases := make([]*SandboxBase, 0, len(bases))
	for _, base := range bases {
		sb := &SandboxBase{Id: proto.Int32(base.ID)}
		if base.ClueID > 0 {
			sb.Clue = &Clue{Id: proto.Int32(base.ClueID)}
		}
		pbBases = append(pbBases, sb)
	}
	pbClues := make([]*Clue, 0, len(clues))
	for _, c := range clues {
		pbClues = append(pbClues, &Clue{Id: proto.Int32(c.ID)})
	}
	return marshalProtoOrLog("MarshalSandbox", &Sandbox{
		Id:        proto.Int32(id),
		Bases:     pbBases,
		EndingIds: endingIDs,
		Clues:     pbClues,
	})
}

// MarshalFinishJigsawS2C 编码 FinishJigsaw_S2C{errorCode=1,id=2,jigsawInfo=3,rewards=4}。
func MarshalFinishJigsawS2C(errorCode, id int32, jigsawInfo []byte, rewards []*Reward) []byte {
	return marshalProtoPartialOrLog("MarshalFinishJigsawS2C", &FinishJigsaw_S2C{
		ErrorCode:  proto.Int32(errorCode),
		Id:         proto.Int32(id),
		JigsawInfo: axUnmarshalPartial[JigsawInfo](jigsawInfo),
		Rewards:    rewardsToREWARDs(rewards),
	})
}

// MarshalJigsawRedPointS2C 编码 JigsawRedPoint_S2C{errorCode=1}。
func MarshalJigsawRedPointS2C(errorCode int32) []byte {
	return marshalProtoOrLog("MarshalJigsawRedPointS2C", &JigsawRedPoint_S2C{ErrorCode: proto.Int32(errorCode)})
}

// MarshalFinishLevelGameSectionS2C 编码 FinishLevelGameSection_S2C{errorCode=1,levelGameInfo=2}。
func MarshalFinishLevelGameSectionS2C(errorCode int32, levelGameInfo []byte) []byte {
	return marshalProtoPartialOrLog("MarshalFinishLevelGameSectionS2C", &FinishLevelGameSection_S2C{
		ErrorCode:     proto.Int32(errorCode),
		LevelGameInfo: axUnmarshalPartial[LevelGameInfo](levelGameInfo),
	})
}

// MarshalReasoningS2C 编码 Reasoning_S2C{errorCode=1,endId=2,sandbox=3}。
func MarshalReasoningS2C(errorCode, endID int32, sandbox []byte) []byte {
	return marshalProtoPartialOrLog("MarshalReasoningS2C", &Reasoning_S2C{
		ErrorCode: proto.Int32(errorCode),
		EndId:     proto.Int32(endID),
		Sandbox:   axUnmarshalPartial[Sandbox](sandbox),
	})
}

// ---- M23 累充 / 累消 / 回归 ----

// AjaxCumGear 对应 CUMRECHARGEINFO / CUMCONSUMEINFO 的 {gearId=1,status=2}。
type AjaxCumGear struct {
	GearID int32
	Status int32
}

// AjaxReturnSign 对应 RETURNSIGNINFO{signId=1,groupId=2,status=3}。
type AjaxReturnSign struct {
	SignID  int32
	GroupID int32
	Status  int32
}

func axCumGears(b *WireBuf, num int32, gears []AjaxCumGear) {
	for _, g := range gears {
		b.Msg(num, NewWireBuf(12).Varint(1, int64(g.GearID)).Varint(2, int64(g.Status)).Bytes())
	}
}

// MarshalGetCumRewardS2C 编码 GetCumReward_S2C{errorCode=1,promotionId=2,rewards=3,gearInfos=4}。
func MarshalGetCumRewardS2C(errorCode, promotionID int32, rewards []*Reward, gears []AjaxCumGear) []byte {
	b := NewWireBuf(64).Varint(1, int64(errorCode)).Varint(2, int64(promotionID))
	axRewards(b, 3, rewards)
	axCumGears(b, 4, gears)
	return b.Bytes()
}

// MarshalGetCumConsumeRewardS2C 与累充同构（GetCumConsumeReward_S2C）。
func MarshalGetCumConsumeRewardS2C(errorCode, promotionID int32, rewards []*Reward, gears []AjaxCumGear) []byte {
	return MarshalGetCumRewardS2C(errorCode, promotionID, rewards, gears)
}

// MarshalCumRechargePush 编码 CumRecharge_S2C_Push{promotionId=1,gearInfos=2,curNum=3}。
func MarshalCumRechargePush(promotionID int32, gears []AjaxCumGear, curNum int32) []byte {
	b := NewWireBuf(48).Varint(1, int64(promotionID))
	axCumGears(b, 2, gears)
	b.Varint(3, int64(curNum))
	return b.Bytes()
}

// MarshalCumConsumePush 与累充推送同构（CumConsume_S2C_Push）。
func MarshalCumConsumePush(promotionID int32, gears []AjaxCumGear, curNum int32) []byte {
	return MarshalCumRechargePush(promotionID, gears, curNum)
}

// MarshalReturnRewardS2C 编码 ReturnReward_S2C{errorCode=1,rewards=2,rewardGet=3}。
func MarshalReturnRewardS2C(errorCode int32, rewards []*Reward, rewardGet bool) []byte {
	var rg int32
	if rewardGet {
		rg = 1
	}
	return marshalProtoOrLog("MarshalReturnRewardS2C", &ReturnReward_S2C{
		ErrorCode: proto.Int32(errorCode),
		Rewards:   rewardsToREWARDs(rewards),
		RewardGet: proto.Int32(rg),
	})
}

func axReturnSignsToProto(signs []AjaxReturnSign) []*ReturnSignInfo {
	out := make([]*ReturnSignInfo, 0, len(signs))
	for _, s := range signs {
		out = append(out, &ReturnSignInfo{
			SignId:  proto.Int32(s.SignID),
			GroupId: proto.Int32(s.GroupID),
			Status:  proto.Int32(s.Status),
		})
	}
	return out
}

// MarshalReturnSignRewardS2C 编码 ReturnSignReward_S2C{errorCode=1,rewards=2,signInfo=3}。
func MarshalReturnSignRewardS2C(errorCode int32, rewards []*Reward, signs []AjaxReturnSign) []byte {
	return marshalProtoOrLog("MarshalReturnSignRewardS2C", &ReturnSignReward_S2C{
		ErrorCode: proto.Int32(errorCode),
		Rewards:   rewardsToREWARDs(rewards),
		SignInfo:  axReturnSignsToProto(signs),
	})
}

// MarshalReturnEventMainPush 编码 ReturnEventMain_S2C_Push{id=1,rewardGet=2,signInfo=3,endTime=6,refreshTime=7,firstIn=8}。
func MarshalReturnEventMainPush(id int32, rewardGet bool, signs []AjaxReturnSign, endTime, refreshTime int64, firstIn bool) []byte {
	var rg, fi int32
	if rewardGet {
		rg = 1
	}
	if firstIn {
		fi = 1
	}
	return marshalProtoOrLog("MarshalReturnEventMainPush", &ReturnEventMain_S2C_Push{
		Id:          proto.Int32(id),
		RewardGet:   proto.Int32(rg),
		SignInfo:    axReturnSignsToProto(signs),
		EndTime:     proto.Int32(int32(endTime)),
		RefreshTime: proto.Int32(int32(refreshTime)),
		FirstIn:     proto.Int32(fi),
	})
}

// ---- M24 全服Boss / 角色专属任务 / 奖励树 ----

// AjaxBossInfo 对应 GLOBALBOSSINFO 的可下发子集。
type AjaxBossInfo struct {
	BossID      int32
	State       int32
	PromotionID int32
	CurrentMode int32
	BossCount   int32
	StartTime   int32
	EndTime     int32
	PlotIDs     []int32
}

// AjaxBattleCount 对应 BATTLECOUNT{count=1,time=2,updateTime=3,id=4}（required）。
type AjaxBattleCount struct {
	Count      int32
	Time       int32
	UpdateTime string
	ID         int32
}

// AjaxGroupInfo 对应 GLOBALBOSSGROUPINFO{groupId=1,bossInfos=2,ownRank=3,ownScore=4,battleCount=5}。
type AjaxGroupInfo struct {
	GroupID  int32
	Bosses   []AjaxBossInfo
	OwnRank  int32
	OwnScore int32
	Battle   AjaxBattleCount
}

func axGroupsToProto(groups []AjaxGroupInfo) []*GlobalBossGroupInfo {
	out := make([]*GlobalBossGroupInfo, 0, len(groups))
	for _, g := range groups {
		bosses := make([]*GlobalBossInfo, 0, len(g.Bosses))
		for _, boss := range g.Bosses {
			bi := &GlobalBossInfo{
				BossId:      proto.Int32(boss.BossID),
				State:       proto.Int32(boss.State),
				PromotionId: proto.Int32(boss.PromotionID),
				BossCount:   proto.Int32(boss.BossCount),
				StartTime:   proto.Int32(boss.StartTime),
				EndTime:     proto.Int32(boss.EndTime),
				PlotIds:     boss.PlotIDs,
			}
			if boss.CurrentMode > 0 {
				bi.CurrentModeId = proto.Int32(boss.CurrentMode)
			}
			bosses = append(bosses, bi)
		}
		out = append(out, &GlobalBossGroupInfo{
			GroupId:   proto.Int32(g.GroupID),
			BossInfos: bosses,
			OwnRank:   proto.Int32(g.OwnRank),
			OwnScore:  proto.Int32(g.OwnScore),
			BattleCount: &BattleCount{
				Count:      proto.Int32(g.Battle.Count),
				Time:       proto.Int32(g.Battle.Time),
				UpdateTime: proto.String(g.Battle.UpdateTime),
				Id:         proto.Int32(g.Battle.ID),
			},
		})
	}
	return out
}

// MarshalGlobalBossRankListS2C 编码 GlobalBossRankList_S2C{errorCode=1,rankList=2,ownScore=3,ownRank=4,rankRewards=5}。
func MarshalGlobalBossRankListS2C(errorCode int32, rankList [][]byte, ownScore, ownRank int32, rankRewards string) []byte {
	return marshalProtoPartialOrLog("MarshalGlobalBossRankListS2C", &GlobalBossRankList_S2C{
		ErrorCode:   proto.Int32(errorCode),
		RankList:    axUnmarshalSlicePartial[GlobalBossRankInfo](rankList),
		OwnScore:    proto.Int32(ownScore),
		OwnRank:     proto.Int32(ownRank),
		RankRewards: proto.String(rankRewards),
	})
}

// MarshalGlobalBossSettleAccountsS2C 编码 GlobalBossSettleAccounts_S2C{errorCode,promotionId,groupInfo,reward,hurt,isQuit}。
func MarshalGlobalBossSettleAccountsS2C(errorCode, promotionID int32, groups []AjaxGroupInfo, rewards []*Reward, hurt int32, isQuit bool) []byte {
	return marshalProtoPartialOrLog("MarshalGlobalBossSettleAccountsS2C", &GlobalBossSettleAccounts_S2C{
		ErrorCode:   proto.Int32(errorCode),
		PromotionId: proto.Int32(promotionID),
		GroupInfo:   axGroupsToProto(groups),
		Reward:      rewardsToREWARDs(rewards),
		Hurt:        proto.Int32(hurt),
		IsQuit:      proto.Bool(isQuit),
	})
}

// MarshalGetGlobalBossStepRewardS2C 编码 GetGlobalBossStepReward_S2C{errorCode,bossId,stepIds,reward}。
func MarshalGetGlobalBossStepRewardS2C(errorCode, bossID int32, stepIDs []int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("MarshalGetGlobalBossStepRewardS2C", &GetGlobalBossStepReward_S2C{
		ErrorCode: proto.Int32(errorCode),
		BossId:    proto.Int32(bossID),
		StepIds:   stepIDs,
		Reward:    rewardsToREWARDs(rewards),
	})
}

// AjaxCharTask 对应 CHARACTERTASKINFO{taskId=1,curSchedule=2,maxSchedule=3,state=4,unlockTime=5,frozen=6}。
type AjaxCharTask struct {
	TaskID      int32
	CurSchedule int32
	MaxSchedule int32
	State       int32
	UnlockTime  int32
	Frozen      bool
}

// AjaxCharGroup 对应 CHARACTERTASKGROUP{groupId=1,taskList=2,active=3,state=4}。
type AjaxCharGroup struct {
	GroupID int32
	Tasks   []AjaxCharTask
	Active  bool
	State   int32
}

func axCharTaskPayload(t AjaxCharTask) []byte {
	w := NewWireBuf(32).Varint(1, int64(t.TaskID)).Varint(2, int64(t.CurSchedule)).Varint(3, int64(t.MaxSchedule)).Varint(4, int64(t.State))
	if t.UnlockTime > 0 {
		w.Varint(5, int64(t.UnlockTime))
	}
	w.Bool(6, t.Frozen)
	return w.Bytes()
}

// MarshalCharGroup 编码单条 CHARACTERTASKGROUP。
func MarshalCharGroup(g AjaxCharGroup) []byte {
	w := NewWireBuf(48).Varint(1, int64(g.GroupID))
	for _, t := range g.Tasks {
		w.Msg(2, axCharTaskPayload(t))
	}
	w.Bool(3, g.Active).Varint(4, int64(g.State))
	return w.Bytes()
}

func axCharGroups(b *WireBuf, num int32, groups []AjaxCharGroup) {
	for _, g := range groups {
		b.Msg(num, MarshalCharGroup(g))
	}
}

// MarshalCharacterTaskMainS2C 编码 CharacterTaskMain_S2C / ActivateCharacterGroup_S2C
// {errorCode=1,groupList=2,coolDownTime=3}。
func MarshalCharacterTaskMainS2C(errorCode int32, groups []AjaxCharGroup, coolDownTime int32) []byte {
	b := NewWireBuf(64).Varint(1, int64(errorCode))
	axCharGroups(b, 2, groups)
	b.Varint(3, int64(coolDownTime))
	return b.Bytes()
}

// MarshalActivateCharacterGroupS2C 与 CharacterTaskMain_S2C 同构。
func MarshalActivateCharacterGroupS2C(errorCode int32, groups []AjaxCharGroup, coolDownTime int32) []byte {
	return MarshalCharacterTaskMainS2C(errorCode, groups, coolDownTime)
}

// MarshalGetCharacterTaskRewardS2C 编码 {errorCode=1,taskInfo=2,rewards=3}。
func MarshalGetCharacterTaskRewardS2C(errorCode int32, task *AjaxCharTask, rewards []*Reward) []byte {
	b := NewWireBuf(64).Varint(1, int64(errorCode))
	if task != nil {
		b.Msg(2, axCharTaskPayload(*task))
	}
	axRewards(b, 3, rewards)
	return b.Bytes()
}

// MarshalGetCharacterGroupRewardS2C 编码 {errorCode=1,groupInfo=2,rewards=3}。
func MarshalGetCharacterGroupRewardS2C(errorCode int32, group *AjaxCharGroup, rewards []*Reward) []byte {
	b := NewWireBuf(64).Varint(1, int64(errorCode))
	if group != nil {
		b.Msg(2, MarshalCharGroup(*group))
	}
	axRewards(b, 3, rewards)
	return b.Bytes()
}

// MarshalCharacterTaskListPush 编码 CharacterTaskListPush{task=1}。
func MarshalCharacterTaskListPush(tasks []AjaxCharTask) []byte {
	b := NewWireBuf(16 + len(tasks)*16)
	for _, t := range tasks {
		b.Msg(1, axCharTaskPayload(t))
	}
	return b.Bytes()
}

// MarshalGetTreeNodeRewardS2CFull 编码 GetTreeNodeReward_S2C{errorCode=1,nodeId=2,promotionId=3,lastNodeId=4,rewards=5}。
func MarshalGetTreeNodeRewardS2CFull(errorCode, nodeID, promotionID, lastNodeID int32, rewards []*Reward) []byte {
	out := &GetTreeNodeReward_S2C{
		ErrorCode:  proto.Int32(errorCode),
		NodeId:     proto.Int32(nodeID),
		LastNodeId: proto.Int32(lastNodeID),
		Rewards:    rewardsToREWARDs(rewards),
	}
	if promotionID != 0 {
		out.PromotionId = proto.Int32(promotionID)
	}
	return marshalProtoOrLog("MarshalGetTreeNodeRewardS2CFull", out)
}

// MarshalEventScorePush 编码 EventScore_S2C_Push{id=1,count=2}（M12 活动积分推送）。
func MarshalEventScorePush(id, count int32) []byte {
	return marshalProtoOrLog("MarshalEventScorePush", &EventScore_S2C_Push{
		Id:    proto.Int32(id),
		Count: proto.Int32(count),
	})
}
