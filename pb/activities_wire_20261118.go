package pb

// activities_wire_20261118.go — W2 活动域线格式辅助（内部委托 Activity.pb.go / GlobalBoss.pb.go）。

import (
	"google.golang.org/protobuf/proto"
)

// MarshalRewardTreeNodePushInts 按 Activity.proto 编码 RewardTreeNode_S2C_Push：
func MarshalRewardTreeNodePushInts(nodeIDs []int32, lastNodeID, promotionID int32) []byte {
	return marshalProtoOrLog("MarshalRewardTreeNodePushInts", &RewardTreeNode_S2C_Push{
		NodeList:    nodeIDs,
		LastNodeId:  proto.Int32(lastNodeID),
		PromotionId: proto.Int32(promotionID),
	})
}

// MarshalPointRankItem 编码 Activity.proto PointRank{id=1, isGet=2}。
func MarshalPointRankItem(id int32, isGet bool) []byte {
	return marshalProtoOrLog("MarshalPointRankItem", &PointRank{
		Id:    proto.Int32(id),
		IsGet: proto.Bool(isGet),
	})
}

// AjaxGlobalBossStepReward 对应 GlobalBoss.proto GlobalBossStepReward。
type AjaxGlobalBossStepReward struct {
	ID     int32
	Type   int32
	Param  []int32
	Reward int32
	State  int32
}

// AjaxGlobalBossInfoFull 对应 GlobalBoss.proto GlobalBossInfo（含 required float currentHP = 4 与 stepReward = 9）。
type AjaxGlobalBossInfoFull struct {
	BossID      int32
	State       int32
	PromotionID int32
	CurrentHP   float32
	CurrentMode int32
	BossCount   int32
	StartTime   int32
	EndTime     int32
	StepRewards []AjaxGlobalBossStepReward
	PlotIDs     []int32
}

// AjaxGlobalBossGroupFull 对应 GlobalBoss.proto GlobalBossGroupInfo。
type AjaxGlobalBossGroupFull struct {
	GroupID  int32
	Bosses   []AjaxGlobalBossInfoFull
	OwnRank  int32
	OwnScore int32
	Battle   AjaxBattleCount
}

// MarshalGlobalBossMainFullS2C 按 GlobalBoss.proto 编码 GlobalBossMain_S2C。
func MarshalGlobalBossMainFullS2C(errorCode, promotionID int32, groups []AjaxGlobalBossGroupFull) []byte {
	pbGroups := make([]*GlobalBossGroupInfo, 0, len(groups))
	for _, g := range groups {
		pbBosses := make([]*GlobalBossInfo, 0, len(g.Bosses))
		for _, boss := range g.Bosses {
			pbSteps := make([]*GlobalBossStepReward, 0, len(boss.StepRewards))
			for _, sr := range boss.StepRewards {
				pbSteps = append(pbSteps, &GlobalBossStepReward{
					Id:     proto.Int32(sr.ID),
					Type:   proto.Int32(sr.Type),
					Param:  sr.Param,
					Reward: proto.Int32(sr.Reward),
					State:  proto.Int32(sr.State),
				})
			}
			pbBosses = append(pbBosses, &GlobalBossInfo{
				BossId:        proto.Int32(boss.BossID),
				State:         proto.Int32(boss.State),
				PromotionId:   proto.Int32(boss.PromotionID),
				CurrentHP:     proto.Float32(boss.CurrentHP),
				CurrentModeId: proto.Int32(boss.CurrentMode),
				BossCount:     proto.Int32(boss.BossCount),
				StartTime:     proto.Int32(boss.StartTime),
				EndTime:       proto.Int32(boss.EndTime),
				StepReward:    pbSteps,
				PlotIds:       boss.PlotIDs,
			})
		}
		pbGroups = append(pbGroups, &GlobalBossGroupInfo{
			GroupId:   proto.Int32(g.GroupID),
			BossInfos: pbBosses,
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
	return marshalProtoOrLog("MarshalGlobalBossMainFullS2C", &GlobalBossMain_S2C{
		ErrorCode:   proto.Int32(errorCode),
		PromotionId: proto.Int32(promotionID),
		GroupInfo:   pbGroups,
	})
}
