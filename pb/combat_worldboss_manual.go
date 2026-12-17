// M21 世界 Boss 编解码包装，内部委托 WorldBoss.pb.go。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// WBAGInfo 对应 WORLDBOSSAGINFO（tableId/level/star/tech/power/position required）。
type WBAGInfo struct {
	TableID   int32
	Level     int32
	Star      int32
	Tech      int32
	Power     int32
	FashionID int32
	Position  int32
}

func wbAGInfoToProto(v *WBAGInfo) *WorldBossAGInfo {
	if v == nil {
		return nil
	}
	out := &WorldBossAGInfo{
		TableId:  proto.Int32(v.TableID),
		Level:    proto.Int32(v.Level),
		Star:     proto.Int32(v.Star),
		Tech:     proto.Int32(v.Tech),
		Power:    proto.Int32(v.Power),
		Position: proto.Int32(v.Position),
	}
	if v.FashionID > 0 {
		out.FashionId = proto.Int32(v.FashionID)
	}
	return out
}

func wbAGInfosToProto(list []*WBAGInfo) []*WorldBossAGInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]*WorldBossAGInfo, 0, len(list))
	for _, t := range list {
		if pt := wbAGInfoToProto(t); pt != nil {
			out = append(out, pt)
		}
	}
	return out
}

// WBRankInfo 对应 RANKINFO（rank/score required，playerInfo=CHATINFO required）。
type WBRankInfo struct {
	Rank   int32
	UID    int32
	Score  int32
	Player []byte // CHATINFO 预编码字节，由 handler 层 ChatHandler.EncodeChatInfo 提供
}

func wbRankInfosToProto(list []*WBRankInfo) []*RankInfo {
	if len(list) == 0 {
		return nil
	}
	out := make([]*RankInfo, 0, len(list))
	for _, v := range list {
		if v == nil {
			continue
		}
		ri := &RankInfo{
			Rank:  proto.Int32(v.Rank),
			Score: proto.Int32(v.Score),
		}
		if v.UID > 0 {
			ri.Uid = proto.Int32(v.UID)
		}
		if len(v.Player) > 0 {
			ci := &ChatInfo{}
			if err := protoUnmarshalPartial.Unmarshal(v.Player, ci); err == nil {
				ri.PlayerInfo = ci
			}
		}
		out = append(out, ri)
	}
	return out
}

// WBBattleLog 对应 WORLDBOSSLOG（bossId/hurt/score/time required）。
type WBBattleLog struct {
	BossID int32
	Hurt   int32
	Score  int32
	Team   []*WBAGInfo
	Time   int32
}

// WBWeekMaxHit 对应 WEEKMAXHITINFO（全 optional）。
type WBWeekMaxHit struct {
	Score      int32
	Hurt       int32
	Addition   int32
	MaxHitTeam []*WBAGInfo
}

// WBMainInfo 对应 WORLDBOSSMAININFO（全 optional，但客户端无 nil 守卫故整块写）。
type WBMainInfo struct {
	BossID         int32
	SeasonID       int32
	OwnMaxScore    int32
	OwnWeekScore   int32
	OwnSeasonScore int32
	OwnRank        int32
	BattleCount    int32
	TopRankList    []*WBRankInfo
	LastTeam       []*ArmorGirlFormation
	Exp            int32
	MaxInfo        *WBWeekMaxHit
}

func wbMainInfoToProto(v *WBMainInfo) *WorldBossMainInfo {
	if v == nil {
		return nil
	}
	out := &WorldBossMainInfo{
		BossId:         proto.Int32(v.BossID),
		SeasonId:       proto.Int32(v.SeasonID),
		OwnMaxScore:    proto.Int32(v.OwnMaxScore),
		OwnWeekSocre:   proto.Int32(v.OwnWeekScore),
		OwnSeasonSocre: proto.Int32(v.OwnSeasonScore),
		OwnRank:        proto.Int32(v.OwnRank),
		BattleCount:    proto.Int32(v.BattleCount),
		TopRankList:    wbRankInfosToProto(v.TopRankList),
		LastTeam:       normalizeArmorGirlFormations(v.LastTeam),
		Exp:            proto.Int32(v.Exp),
	}
	if v.MaxInfo != nil {
		out.MaxInfo = &WeekMaxHitInfo{
			Score:      proto.Int32(v.MaxInfo.Score),
			Hurt:       proto.Int32(v.MaxInfo.Hurt),
			Addition:   proto.Int32(v.MaxInfo.Addition),
			MaxHitTeam: wbAGInfosToProto(v.MaxInfo.MaxHitTeam),
		}
	}
	return out
}

// ---- 请求解码 ----

// WorldBossChoiceSectionReq 解码 WorldBossChoiceSection。
func WorldBossChoiceSectionReq(data []byte) (bossID int32, set []*ArmorGirlFormation, isRetry int32, err error) {
	var m WorldBossChoiceSection
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, 0, err
	}
	if m.BossId == nil {
		return 0, nil, 0, (&Fields{}).RequireField(1, "bossId")
	}
	return m.GetBossId(), m.GetArmorGirlSet(), m.GetIsRetry(), nil
}

// HistoryRankListReq 解码 HistoryRankList（type=1, index=2 required）。
func HistoryRankListReq(data []byte) (typ, index int32, err error) {
	var m HistoryRankList
	if err := proto.Unmarshal(data, &m); err != nil {
		return 0, 0, err
	}
	return m.GetType(), m.GetIndex(), nil
}

// GetRankTeamInfoReq 解码 GetRankTeamInfo（uid=1, index=2 required）。
func GetRankTeamInfoReq(data []byte) (uid, index int32, err error) {
	var m GetRankTeamInfo
	if err := proto.Unmarshal(data, &m); err != nil {
		return 0, 0, err
	}
	return m.GetUid(), m.GetIndex(), nil
}

// WorldBossSweepReq 解码 WorldBossSweep（sweepCount=1 required）。
func WorldBossSweepReq(data []byte) (count int32, err error) {
	var m WorldBossSweep
	if err := proto.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetSweepCount(), nil
}

// WorldBossSettleReq 解码 WorldBossSettleAccounts（isQuit=1 optional）。
func WorldBossSettleReq(data []byte) (isQuit bool, err error) {
	var m WorldBossSettleAccounts
	if err := proto.Unmarshal(data, &m); err != nil {
		return false, err
	}
	return m.GetIsQuit(), nil
}

// ---- 响应编码 ----

// BuildWorldBossMainS2C 编码 WorldBossMain_S2C（errorCode required + mainInfo）。
func BuildWorldBossMainS2C(errCode int32, info *WBMainInfo) []byte {
	msg := &WorldBossMain_S2C{ErrorCode: proto.Int32(errCode)}
	if errCode == int32(Err_Success) {
		msg.MainInfo = wbMainInfoToProto(info)
	}
	return marshalProtoPartialOrLog("BuildWorldBossMainS2C", msg)
}

// BuildWorldBossRankListS2C 编码 WorldBossRankList_S2C。
func BuildWorldBossRankListS2C(errCode int32, maxHit, week, season []*WBRankInfo, ownMax, ownWeek, ownSeason, ownMaxRank, ownWeekRank, ownSeasonRank int32) []byte {
	return marshalProtoPartialOrLog("BuildWorldBossRankListS2C", &WorldBossRankList_S2C{
		ErrorCode:      proto.Int32(errCode),
		MaxHitList:     wbRankInfosToProto(maxHit),
		WeekList:       wbRankInfosToProto(week),
		SeasonList:     wbRankInfosToProto(season),
		OwnMaxScore:    proto.Int32(ownMax),
		OwnWeekSocre:   proto.Int32(ownWeek),
		OwnSeasonSocre: proto.Int32(ownSeason),
		OwnMaxRank:     proto.Int32(ownMaxRank),
		OwnWeekRank:    proto.Int32(ownWeekRank),
		OwnSeasonRank:  proto.Int32(ownSeasonRank),
	})
}

// BuildHistoryRankListS2C 编码 HistoryRankList_S2C（type/index 回显 required）。
func BuildHistoryRankListS2C(errCode int32, list []*WBRankInfo, ownScore, ownRank, typ, index int32) []byte {
	return marshalProtoPartialOrLog("BuildHistoryRankListS2C", &HistoryRankList_S2C{
		ErrorCode: proto.Int32(errCode),
		RankList:  wbRankInfosToProto(list),
		OwnScore:  proto.Int32(ownScore),
		OwnRank:   proto.Int32(ownRank),
		Type:      proto.Int32(typ),
		Index:     proto.Int32(index),
	})
}

// BuildGetRankTeamInfoS2C 编码 GetRankTeamInfo_S2C。
func BuildGetRankTeamInfoS2C(errCode int32, team []*WBAGInfo) []byte {
	return marshalProtoOrLog("BuildGetRankTeamInfoS2C", &GetRankTeamInfo_S2C{
		ErrorCode: proto.Int32(errCode),
		Team:      wbAGInfosToProto(team),
	})
}

// BuildBattleLogS2C 编码 BattleLog_S2C。
func BuildBattleLogS2C(errCode int32, logs []*WBBattleLog) []byte {
	msg := &BattleLog_S2C{ErrorCode: proto.Int32(errCode)}
	for _, l := range logs {
		if l == nil {
			continue
		}
		msg.WorldBossLogList = append(msg.WorldBossLogList, &WorldBossLog{
			BossId: proto.Int32(l.BossID),
			Hurt:   proto.Int32(l.Hurt),
			Score:  proto.Int32(l.Score),
			Team:   wbAGInfosToProto(l.Team),
			Time:   proto.Int32(l.Time),
		})
	}
	return marshalProtoOrLog("BuildBattleLogS2C", msg)
}

// BuildLinkViewS2C 编码 linkView_S2C（errorCode required，其余 optional）。
func BuildLinkViewS2C(errCode int32, icon, head int32, firstList []int32, name, failName string) []byte {
	msg := &LinkView_S2C{ErrorCode: proto.Int32(errCode)}
	if errCode == int32(Err_Success) {
		msg.Icon = proto.Int32(icon)
		msg.Head = proto.Int32(head)
		msg.FirstList = firstList
		msg.Name = proto.String(name)
		msg.FailName = proto.String(failName)
	}
	return marshalProtoOrLog("BuildLinkViewS2C", msg)
}

// BuildWorldBossSettleS2C 编码 WorldBossSettleAccounts_S2C。
func BuildWorldBossSettleS2C(errCode int32, isNew bool, score, hurt, addition int32, rewards []*Reward, isQuit bool, info *WBMainInfo, exp int32) []byte {
	msg := &WorldBossSettleAccounts_S2C{ErrorCode: proto.Int32(errCode)}
	if errCode == int32(Err_Success) {
		msg.IsNew = proto.Bool(isNew)
		msg.Score = proto.Int32(score)
		msg.Hurt = proto.Int32(hurt)
		msg.Addition = proto.Int32(addition)
		msg.Reward = rewardsToREWARDs(rewards)
		msg.IsQuit = proto.Bool(isQuit)
		msg.MainInfo = wbMainInfoToProto(info)
		msg.Exp = proto.Int32(exp)
	}
	return marshalProtoPartialOrLog("BuildWorldBossSettleS2C", msg)
}

// BuildWorldBossSweepS2C 编码 WorldBossSweep_S2C（rewardGroup 是 repeated SWEEPREWARDGROUP）。
func BuildWorldBossSweepS2C(errCode int32, rewardGroups [][]*Reward, info *WBMainInfo, exp int32) []byte {
	msg := &WorldBossSweep_S2C{ErrorCode: proto.Int32(errCode)}
	if errCode == int32(Err_Success) {
		for _, group := range rewardGroups {
			msg.RewardGroup = append(msg.RewardGroup, &SweepRewardGroup{
				Reward: rewardsToREWARDs(group),
			})
		}
		msg.MainInfo = wbMainInfoToProto(info)
		msg.Exp = proto.Int32(exp)
	}
	return marshalProtoPartialOrLog("BuildWorldBossSweepS2C", msg)
}

// BuildWorldBossSeasonSettlePush 编码 WorldBossSeasonSettle_S2C_Push（全 required）。
func BuildWorldBossSeasonSettlePush(startSeason, lastSeason, lastRank, lastSeasonScore int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("BuildWorldBossSeasonSettlePush", &WorldBossSeasonSettle_S2C_Push{
		StartSeason:     proto.Int32(startSeason),
		LastSeason:      proto.Int32(lastSeason),
		LastRank:        proto.Int32(lastRank),
		LastSeasonScore: proto.Int32(lastSeasonScore),
		Rewards:         rewardsToREWARDs(rewards),
	})
}
