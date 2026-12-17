// M13 PVP 编解码包装，内部委托 PVP.pb.go（protoc 生成）。
package pb

import (
	"google.golang.org/protobuf/proto"
)

// PvPEnemyAgInfo 对应 PVP.proto ENEMYAGINFO（全 required）。
type PvPEnemyAgInfo struct {
	TableID    int32
	Level      int32
	Star       int32
	Combat     int32
	AwakeLevel int32
	Rank       int32
	ShowID     int32
}

func pvpEnemyAgInfoToProto(v *PvPEnemyAgInfo) *EnemyAgInfo {
	if v == nil {
		return nil
	}
	return &EnemyAgInfo{
		TableId:    proto.Int32(v.TableID),
		Level:      proto.Int32(v.Level),
		Star:       proto.Int32(v.Star),
		Combat:     proto.Int32(v.Combat),
		AwakeLevel: proto.Int32(v.AwakeLevel),
		Rank:       proto.Int32(v.Rank),
		ShowId:     proto.Int32(v.ShowID),
	}
}

// PvPEnemyAgFormation 对应 ENEMYAGFORMATION（position + info，全 required）。
type PvPEnemyAgFormation struct {
	Position int32
	Info     *PvPEnemyAgInfo
}

func pvpEnemyAgFormationsToProto(list []*PvPEnemyAgFormation) []*EnemyAgFormation {
	if len(list) == 0 {
		return nil
	}
	out := make([]*EnemyAgFormation, 0, len(list))
	for _, f := range list {
		if f == nil {
			continue
		}
		out = append(out, &EnemyAgFormation{
			Position: proto.Int32(f.Position),
			Info:     pvpEnemyAgInfoToProto(f.Info),
		})
	}
	return out
}

// PvPEnemyAg 对应 ENEMYAG（PVP 对手，全 required）。
type PvPEnemyAg struct {
	Level        int32
	Name         string
	Score        int32
	SociatyName  string
	Defend       int32
	ArmorGirlSet []*PvPEnemyAgFormation
	Icon         int32
	Head         int32
	Repeats      int32
	Status       int32
	UID          int32
}

func pvpEnemyAgToProto(v *PvPEnemyAg) *EnemyAg {
	if v == nil {
		return nil
	}
	return &EnemyAg{
		Level:        proto.Int32(v.Level),
		Name:         proto.String(v.Name),
		Score:        proto.Int32(v.Score),
		SociatyName:  proto.String(v.SociatyName),
		Defend:       proto.Int32(v.Defend),
		ArmorGirlSet: pvpEnemyAgFormationsToProto(v.ArmorGirlSet),
		Icon:         proto.Int32(v.Icon),
		Head:         proto.Int32(v.Head),
		Repeats:      proto.Int32(v.Repeats),
		Status:       proto.Int32(v.Status),
		Uid:          proto.Int32(v.UID),
	}
}

func pvpEnemyAgListToProto(list []*PvPEnemyAg) []*EnemyAg {
	if len(list) == 0 {
		return nil
	}
	out := make([]*EnemyAg, 0, len(list))
	for _, e := range list {
		if pe := pvpEnemyAgToProto(e); pe != nil {
			out = append(out, pe)
		}
	}
	return out
}

// PvPNpc 对应 NPC（id + refreshTime + ag，全 required）。
type PvPNpc struct {
	ID          int32
	RefreshTime int32
	Ag          *PvPEnemyAg
}

// PvPOfflineHistory 对应 OFFLINEHISTORY（全 required）。
type PvPOfflineHistory struct {
	Name   string
	Score  int32
	Honour int32
	Status bool
}

// PvPRankMessage 对应 RANKMESSAGE（全 required）。
type PvPRankMessage struct {
	Level        int32
	Name         string
	Score        int32
	ArmorGirlSet []*PvPEnemyAgFormation
	Icon         int32
	Head         int32
	Rank         int32
	RewardPoolID []int32
}

// PvPHistoryAg 对应 HISTORYAG（全 required）。
type PvPHistoryAg struct {
	Status           bool
	Score            int32
	Ag               *PvPEnemyAg
	Revenge          bool
	Appraise         int32
	Formation        []*PvPEnemyAgFormation
	IsRevengeHistory bool
	BattleHistoryID  string
}

// PvPWeekStatistics 对应 WEEKSTATISTICS（全 required）。
type PvPWeekStatistics struct {
	Score  int32
	Attack int32
	Defend int32
}

// PvPBestStatistics 对应 BESTSTATISTICS（全 required）。
type PvPBestStatistics struct {
	Score  int32
	Attack int32
	Defend int32
	Wins   int32
}

// ---- 请求解码 ----

// PvPMainReq 解码 PvPMain（no=1 required）。
func PvPMainReq(data []byte) (no int32, err error) {
	var m PvPMain
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, err
	}
	return m.GetNo(), nil
}

// PvPRefreshReq 解码 PvPRefresh（type=1, no=2，两者 required）。
func PvPRefreshReq(data []byte) (typ, no int32, err error) {
	var m PvPRefresh
	if err := proto.Unmarshal(data, &m); err != nil {
		return 0, 0, err
	}
	return m.GetType(), m.GetNo(), nil
}

// SetDefendFormationReq 解码 SetDefendArmorGirlFormation（no=1 + repeated armorGirlSet=2）。
func SetDefendFormationReq(data []byte) (no int32, set []*ArmorGirlFormation, err error) {
	var m SetDefendArmorGirlFormation
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, nil, err
	}
	return m.GetNo(), m.GetArmorGirlSet(), nil
}

// SetAttackFormationReq 解码 SetAttackArmorGirlFormation（no=1, squadId=2 required）。
func SetAttackFormationReq(data []byte) (no, squadID int32, err error) {
	var m SetAttackArmorGirlFormation
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, 0, err
	}
	if m.SquadId == nil {
		return 0, 0, (&Fields{}).RequireField(2, "squadId")
	}
	return m.GetNo(), m.GetSquadId(), nil
}

// PvPAutoReq 解码 PvPAuto（no=1, auto=2 required）。
func PvPAutoReq(data []byte) (no int32, auto bool, err error) {
	var m PvPAuto
	if err := protoUnmarshalPartial.Unmarshal(data, &m); err != nil {
		return 0, false, err
	}
	if m.Auto == nil {
		return 0, false, (&Fields{}).RequireField(2, "auto")
	}
	return m.GetNo(), m.GetAuto(), nil
}

// ---- 响应编码 ----

// PvPMainS2C 是 PvPMain_S2C 的服务端表示。
type PvPMainS2C struct {
	ErrorCode         int32
	Season            int32
	Group             int32
	LastTime          int32
	Score             int32
	Ranking           int32
	Wins              int32
	Attack            int32
	Defend            int32
	List              []*PvPEnemyAg
	RefreshTime       int32
	RefreshTimes      int32
	NpcList           []*PvPNpc
	ArmorGirlSet      []*ArmorGirlFormation
	ChallengeTimes    int32
	AttackSquadID     int32
	No                int32
	Auto              bool
	History           []*PvPOfflineHistory
	ChallengeBuyTimes int32
	RepeatTimes       int32
	SeasonScore       int32
}

// BuildPvPMainS2C 编码 PvPMain_S2C（22 个 required + 4 个 repeated）。
func BuildPvPMainS2C(v *PvPMainS2C) []byte {
	if v == nil {
		return nil
	}
	msg := &PvPMain_S2C{
		ErrorCode:         proto.Int32(v.ErrorCode),
		Season:            proto.Int32(v.Season),
		Group:             proto.Int32(v.Group),
		LastTime:          proto.Int32(v.LastTime),
		Score:             proto.Int32(v.Score),
		Ranking:           proto.Int32(v.Ranking),
		Wins:              proto.Int32(v.Wins),
		Attack:            proto.Int32(v.Attack),
		Defend:            proto.Int32(v.Defend),
		List:              pvpEnemyAgListToProto(v.List),
		RefreshTime:       proto.Int32(v.RefreshTime),
		RefreshTimes:      proto.Int32(v.RefreshTimes),
		ArmorGirlSet:      normalizeArmorGirlFormations(v.ArmorGirlSet),
		ChallengeTimes:    proto.Int32(v.ChallengeTimes),
		AttackSquadId:     proto.Int32(v.AttackSquadID),
		No:                proto.Int32(v.No),
		Auto:              proto.Bool(v.Auto),
		ChallengeBuyTimes: proto.Int32(v.ChallengeBuyTimes),
		RepeatTimes:       proto.Int32(v.RepeatTimes),
		SeasonScore:       proto.Int32(v.SeasonScore),
	}
	for _, n := range v.NpcList {
		if n == nil {
			continue
		}
		msg.NpcList = append(msg.NpcList, &Npc{
			Id:          proto.Int32(n.ID),
			RefreshTime: proto.Int32(n.RefreshTime),
			Ag:          pvpEnemyAgToProto(n.Ag),
		})
	}
	for _, h := range v.History {
		if h == nil {
			continue
		}
		msg.History = append(msg.History, &PvpOfflineHistory{
			Name:   proto.String(h.Name),
			Score:  proto.Int32(h.Score),
			Honour: proto.Int32(h.Honour),
			Status: proto.Bool(h.Status),
		})
	}
	return marshalProtoPartialOrLog("BuildPvPMainS2C", msg)
}

// BuildPvPRefreshS2C 编码 PvPRefresh_S2C（errorCode required，其余 optional）。
func BuildPvPRefreshS2C(errCode int32, list []*PvPEnemyAg, refreshTime, refreshTimes, wins int32) []byte {
	msg := &PvPRefresh_S2C{
		ErrorCode: proto.Int32(errCode),
		List:      pvpEnemyAgListToProto(list),
	}
	if errCode == int32(Err_Success) {
		msg.RefreshTime = proto.Int32(refreshTime)
		msg.RefreshTimes = proto.Int32(refreshTimes)
		msg.Wins = proto.Int32(wins)
	}
	return marshalProtoPartialOrLog("BuildPvPRefreshS2C", msg)
}

// BuildSetDefendFormationS2C 编码 SetDefendArmorGirlFormation_S2C。
func BuildSetDefendFormationS2C(errCode int32, set []*ArmorGirlFormation) []byte {
	return marshalProtoOrLog("BuildSetDefendFormationS2C", &SetDefendArmorGirlFormation_S2C{
		ErrorCode:    proto.Int32(errCode),
		ArmorGirlSet: normalizeArmorGirlFormations(set),
	})
}

// BuildSetAttackFormationS2C 编码 SetAttackArmorGirlFormation_S2C。
func BuildSetAttackFormationS2C(errCode, squadID int32) []byte {
	return marshalProtoOrLog("BuildSetAttackFormationS2C", &SetAttackArmorGirlFormation_S2C{
		ErrorCode: proto.Int32(errCode),
		SquadId:   proto.Int32(squadID),
	})
}

// BuildPvPSettleS2C 编码 PvPSettleAccounts_S2C。
func BuildPvPSettleS2C(errCode int32, score, honour int32, demage []*DemageInfo, isWin, isHuman bool, diamond int32) []byte {
	msg := &PvPSettleAccounts_S2C{
		ErrorCode: proto.Int32(errCode),
	}
	if errCode == int32(Err_Success) {
		msg.Score = proto.Int32(score)
		msg.Honour = proto.Int32(honour)
		msg.DemageInfo = demage
		msg.IsWin = proto.Bool(isWin)
		msg.IsHuman = proto.Bool(isHuman)
		msg.Diamond = proto.Int32(diamond)
	}
	return marshalProtoPartialOrLog("BuildPvPSettleS2C", msg)
}

func pvpRankMessagesToProto(list []*PvPRankMessage) []*RankMessage {
	if len(list) == 0 {
		return nil
	}
	out := make([]*RankMessage, 0, len(list))
	for _, m := range list {
		if m == nil {
			continue
		}
		out = append(out, &RankMessage{
			Level:        proto.Int32(m.Level),
			Name:         proto.String(m.Name),
			Score:        proto.Int32(m.Score),
			ArmorGirlSet: pvpEnemyAgFormationsToProto(m.ArmorGirlSet),
			Icon:         proto.Int32(m.Icon),
			Head:         proto.Int32(m.Head),
			Rank:         proto.Int32(m.Rank),
			RewardPoolId: m.RewardPoolID,
		})
	}
	return out
}

// BuildPvPRankS2C 编码 PvPRank_S2C（rank=4 / selfLevelRank=5 required）。
func BuildPvPRankS2C(errCode int32, seasonRank, levelRank []*PvPRankMessage, rank, selfLevelRank int32, selfRankReward, selfSeasonRankReward []int32) []byte {
	return marshalProtoPartialOrLog("BuildPvPRankS2C", &PvPRank_S2C{
		ErrorCode:            proto.Int32(errCode),
		SeasonRank:           pvpRankMessagesToProto(seasonRank),
		LevelRank:            pvpRankMessagesToProto(levelRank),
		Rank:                 proto.Int32(rank),
		SelfLevelRank:        proto.Int32(selfLevelRank),
		SelfRankReward:       selfRankReward,
		SelfSeasonRankReward: selfSeasonRankReward,
	})
}

// BuildPvPAutoS2C 编码 PvPAuto_S2C（errorCode + auto 均 required）。
func BuildPvPAutoS2C(errCode int32, auto bool) []byte {
	return marshalProtoOrLog("BuildPvPAutoS2C", &PvPAuto_S2C{
		ErrorCode: proto.Int32(errCode),
		Auto:      proto.Bool(auto),
	})
}

// BuildPvPBattleHistoryS2C 编码 PvPBattleHistory_S2C（required 字段密集）。
func BuildPvPBattleHistoryS2C(errCode int32, ag []*PvPHistoryAg, attackPercentage, attackWin, attackFail, wins, defendPercentage, defendWin, defendFail int32, weeks []*PvPWeekStatistics, best *PvPBestStatistics) []byte {
	msg := &PvPBattleHistory_S2C{
		ErrorCode:        proto.Int32(errCode),
		AttackPercentage: proto.Int32(attackPercentage),
		AttackWin:        proto.Int32(attackWin),
		AttackFail:       proto.Int32(attackFail),
		Wins:             proto.Int32(wins),
		DefendPercentage: proto.Int32(defendPercentage),
		DefendWin:        proto.Int32(defendWin),
		DefendFail:       proto.Int32(defendFail),
	}
	for _, a := range ag {
		if a == nil {
			continue
		}
		msg.Ag = append(msg.Ag, &HistoryAg{
			Status:           proto.Bool(a.Status),
			Score:            proto.Int32(a.Score),
			Ag:               pvpEnemyAgToProto(a.Ag),
			Revenge:          proto.Bool(a.Revenge),
			Appraise:         proto.Int32(a.Appraise),
			Formation:        pvpEnemyAgFormationsToProto(a.Formation),
			IsRevengeHistory: proto.Bool(a.IsRevengeHistory),
			BattleHistoryId:  proto.String(a.BattleHistoryID),
		})
	}
	for _, w := range weeks {
		if w == nil {
			continue
		}
		msg.Weeks = append(msg.Weeks, &WeekStatistics{
			Score:  proto.Int32(w.Score),
			Attack: proto.Int32(w.Attack),
			Defend: proto.Int32(w.Defend),
		})
	}
	if best != nil {
		msg.Best = &BestStatistics{
			Score:  proto.Int32(best.Score),
			Attack: proto.Int32(best.Attack),
			Defend: proto.Int32(best.Defend),
			Wins:   proto.Int32(best.Wins),
		}
	} else {
		msg.Best = &BestStatistics{}
	}
	return marshalProtoPartialOrLog("BuildPvPBattleHistoryS2C", msg)
}

// BuildPvPChallengeTimesBuyS2C 编码 PvPChallengeTimesBuy_S2C。
func BuildPvPChallengeTimesBuyS2C(errCode, challengeTimes, challengeBuyTimes int32) []byte {
	msg := &PvPChallengeTimesBuy_S2C{
		ErrorCode: proto.Int32(errCode),
	}
	if errCode == int32(Err_Success) {
		msg.ChallengeTimes = proto.Int32(challengeTimes)
		msg.ChallengeBuyTimes = proto.Int32(challengeBuyTimes)
	}
	return marshalProtoOrLog("BuildPvPChallengeTimesBuyS2C", msg)
}

// BuildPvPRankUpPush 编码 PvPRankUp_S2C_Push（全 required）。
func BuildPvPRankUpPush(typ, startRank, endRank int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("BuildPvPRankUpPush", &PvPRankUp_S2C_Push{
		Type:      proto.Int32(typ),
		StartRank: proto.Int32(startRank),
		EndRank:   proto.Int32(endRank),
		Rewards:   rewardsToREWARDs(rewards),
	})
}

// BuildPvPSeasonOverPush 编码 PvPSeasonOver_S2C_Push（9 个 required）。
func BuildPvPSeasonOverPush(typ, startSeason, startRank, startIntegral, lastSeason, lastRank, lastIntegral, lastSeasonScore, lastSeasonRank int32, rewards []*Reward) []byte {
	return marshalProtoOrLog("BuildPvPSeasonOverPush", &PvPSeasonOver_S2C_Push{
		Type:            proto.Int32(typ),
		StartSeason:     proto.Int32(startSeason),
		StartRank:       proto.Int32(startRank),
		StartIntegral:   proto.Int32(startIntegral),
		LastSeason:      proto.Int32(lastSeason),
		LastRank:        proto.Int32(lastRank),
		LastIntegral:    proto.Int32(lastIntegral),
		LastSeasonScore: proto.Int32(lastSeasonScore),
		LastSeasonRank:  proto.Int32(lastSeasonRank),
		Rewards:         rewardsToREWARDs(rewards),
	})
}

// PvPGroupEntry 对应 PVPGROUP（全 required）。
type PvPGroupEntry struct {
	ID      int32
	EndTime int32
	Season  int32
	No      int32
}

// BuildPvPGroupPush 编码 PvPGroup_S2C_Push（repeated group=1 required）。
func BuildPvPGroupPush(groups []*PvPGroupEntry) []byte {
	msg := &PvPGroup_S2C_Push{}
	for _, g := range groups {
		if g == nil {
			continue
		}
		msg.Group = append(msg.Group, &PvPGroup{
			Id:      proto.Int32(g.ID),
			EndTime: proto.Int32(g.EndTime),
			Season:  proto.Int32(g.Season),
			No:      proto.Int32(g.No),
		})
	}
	return marshalProtoOrLog("BuildPvPGroupPush", msg)
}

// normalizeArmorGirlFormations 归一化 repeated ARMORGIRLFORMATION（与 Msg.proto 一致）。
func normalizeArmorGirlFormations(list []*ArmorGirlFormation) []*ArmorGirlFormation {
	if len(list) == 0 {
		return nil
	}
	out := make([]*ArmorGirlFormation, 0, len(list))
	for _, f := range list {
		if f == nil {
			continue
		}
		out = append(out, &ArmorGirlFormation{
			Position:       proto.Int32(f.GetPosition()),
			ArmorGirlId:    proto.Int32(f.GetArmorGirlId()),
			IsMain:         proto.Bool(f.GetIsMain()),
			AutoSkillIndex: proto.Int32(f.GetAutoSkillIndex()),
			IsDied:         f.IsDied,
		})
	}
	return out
}
