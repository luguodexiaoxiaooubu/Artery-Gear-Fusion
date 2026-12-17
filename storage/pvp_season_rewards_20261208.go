package storage

import (
	"log"
	"math"
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"
)

const (
	actExtKindPVPSeasonScoreClaimed = "pvp_season_score_claimed"
	actExtKindPVPSeasonRankClaimed  = "pvp_season_rank_claimed"
	actExtKindRTASeasonGradeClaimed = "rta_season_grade_claimed"
)

func resolveRewardPoolItems(cfg *config.ConfigManager, poolID int32) []*pb.Reward {
	if cfg == nil || poolID <= 0 {
		return nil
	}
	rows := cfg.RewardPoolRows(poolID)
	if len(rows) == 0 {
		return nil
	}
	out := make([]*pb.Reward, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			continue
		}
		out = append(out, &pb.Reward{
			DefId: proto.Int32(row.RewardID),
			Count: proto.Int32(row.RewardValue),
		})
	}
	return out
}

func mergeSeasonRewardsByDefID(in []*pb.Reward) []*pb.Reward {
	if len(in) == 0 {
		return nil
	}
	totals := make(map[int32]int64, len(in))
	for _, rw := range in {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		totals[rw.GetDefId()] += int64(rw.GetCount())
	}
	if len(totals) == 0 {
		return nil
	}
	ids := make([]int32, 0, len(totals))
	for id := range totals {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]*pb.Reward, 0, len(ids))
	for _, id := range ids {
		cnt := totals[id]
		if cnt <= 0 {
			continue
		}
		if cnt > math.MaxInt32 {
			cnt = math.MaxInt32
		}
		out = append(out, &pb.Reward{
			DefId: proto.Int32(id),
			Count: proto.Int32(int32(cnt)),
		})
	}
	return out
}

// ResolveArenaWeekRewards 严格按 ArenaData_Xls（weekReward1 / weekReward2）与
// ArenaseasonData_Xls.allowWeekReward2 从 RewardpoolData_Xls 解析周结奖励（零编造）。
func ResolveArenaWeekRewards(cfg *config.ConfigManager, rankCfg *config.ArenaRankConfig, seasonCfg *config.ArenaSeasonConfig) []*pb.Reward {
	if cfg == nil || rankCfg == nil {
		return nil
	}
	var out []*pb.Reward
	if rankCfg.WeekReward1 > 0 {
		out = append(out, resolveRewardPoolItems(cfg, rankCfg.WeekReward1)...)
	}
	if rankCfg.WeekReward2 > 0 && (seasonCfg == nil || seasonCfg.AllowWeekReward2 != 0) {
		out = append(out, resolveRewardPoolItems(cfg, rankCfg.WeekReward2)...)
	}
	return mergeSeasonRewardsByDefID(out)
}

// ResolveArenaSeasonScoreRewards 严格按 ArenaseasonData_Xls.seasonScoreReward 解析已达标的赛季积分奖励。
func ResolveArenaSeasonScoreRewards(seasonCfg *config.ArenaSeasonConfig, seasonScore int32) []*pb.Reward {
	if seasonCfg == nil || seasonScore <= 0 || len(seasonCfg.SeasonScoreReward) == 0 {
		return nil
	}
	var out []*pb.Reward
	for _, entry := range seasonCfg.SeasonScoreReward {
		if entry.Score <= 0 || entry.Item <= 0 || entry.Num <= 0 {
			continue
		}
		if seasonScore >= entry.Score {
			out = append(out, &pb.Reward{
				DefId: proto.Int32(entry.Item),
				Count: proto.Int32(entry.Num),
			})
		}
	}
	return mergeSeasonRewardsByDefID(out)
}

// ResolveArenaSeasonRankRewards 严格按 ArenaData_Xls（seasonReward1/2）与
// ArenaseasonData_Xls.seasonRankReward -> ArenaseasonrewardData -> RewardpoolData_Xls
// 解析竞技场赛季段位与名次结算奖励（占位池 676 的 0 项会被自动过滤，绝不编造奖励）。
func ResolveArenaSeasonRankRewards(cfg *config.ConfigManager, seasonCfg *config.ArenaSeasonConfig, finalScore, finalRank int32) []*pb.Reward {
	if cfg == nil || seasonCfg == nil {
		return nil
	}
	var out []*pb.Reward
	if finalScore > 0 {
		if rk, ok := cfg.ArenaRankForScore(finalScore); ok && rk != nil {
			out = append(out, resolveRewardPoolItems(cfg, rk.SeasonReward1)...)
			out = append(out, resolveRewardPoolItems(cfg, rk.SeasonReward2)...)
		}
	}
	if seasonCfg.SeasonRankReward > 0 && finalRank > 0 {
		for _, sr := range config.AllArenaSeasonRewards() {
			if sr.SeasonRewardGroup == seasonCfg.SeasonRankReward && sr.SeasonRank == finalRank {
				out = append(out, resolveRewardPoolItems(cfg, sr.SeasonReward)...)
				break
			}
		}
	}
	return mergeSeasonRewardsByDefID(out)
}

// ResolveRTASeasonGradeRewards 严格按 RealtimearenaseasonData_Xls.seasonRewardGrade1..8
// 解析指定段位（1..8）的 RTA 赛季结算奖励。
func ResolveRTASeasonGradeRewards(seasonCfg *config.RTASeasonConfig, grade int32) []*pb.Reward {
	if seasonCfg == nil || grade < 1 || grade > 8 {
		return nil
	}
	entries := seasonCfg.GradeRewards(grade)
	if len(entries) == 0 {
		return nil
	}
	out := make([]*pb.Reward, 0, len(entries))
	for _, e := range entries {
		if e.ItemID <= 0 || e.RewardNum <= 0 {
			continue
		}
		out = append(out, &pb.Reward{
			DefId: proto.Int32(e.ItemID),
			Count: proto.Int32(e.RewardNum),
		})
	}
	return mergeSeasonRewardsByDefID(out)
}

// ClaimArenaSeasonScoreRewards 按 (uid, seasonCfg.ID) 幂等发放达标的竞技场赛季积分里程碑奖励。
func (s *Store) ClaimArenaSeasonScoreRewards(uid int32, cfg *config.ConfigManager, seasonCfg *config.ArenaSeasonConfig, seasonScore int32) ([]*pb.Reward, bool) {
	if s == nil || uid <= 0 || seasonCfg == nil || seasonCfg.ID <= 0 {
		return nil, false
	}
	rewards := ResolveArenaSeasonScoreRewards(seasonCfg, seasonScore)
	if len(rewards) == 0 {
		return nil, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, false
	}
	bucket := s.actExtLocked(uid).bucketLocked(actExtKindPVPSeasonScoreClaimed)
	if bucket[seasonCfg.ID] != 0 {
		return nil, true
	}
	var gr GrantResult
	for _, rw := range rewards {
		if rw != nil && rw.GetDefId() > 0 && rw.GetCount() > 0 {
			s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, nil, &gr)
		}
	}
	bucket[seasonCfg.ID] = 1
	s.savePlayerLocked(uid)
	log.Printf("[PVP] 赛季积分里程碑发奖 uid=%d seasonId=%d seasonScore=%d rewards=%d",
		uid, seasonCfg.ID, seasonScore, len(gr.Rewards))
	return gr.Rewards, false
}

// SettleArenaSeasonRewards 在竞技场赛季切换时按 (uid, seasonCfg.ID) 幂等结算并补发
// 赛季积分奖励（若赛季中尚未领取）与赛季段位/名次奖励，全部走 14-domain 权威路由并落盘。
func (s *Store) SettleArenaSeasonRewards(uid int32, cfg *config.ConfigManager, seasonCfg *config.ArenaSeasonConfig, finalScore, finalSeasonScore, finalRank int32) ([]*pb.Reward, bool) {
	if s == nil || cfg == nil || uid <= 0 || seasonCfg == nil || seasonCfg.ID <= 0 {
		return nil, false
	}
	scoreRewards := ResolveArenaSeasonScoreRewards(seasonCfg, finalSeasonScore)
	rankRewards := ResolveArenaSeasonRankRewards(cfg, seasonCfg, finalScore, finalRank)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, false
	}
	rankBucket := s.actExtLocked(uid).bucketLocked(actExtKindPVPSeasonRankClaimed)
	scoreBucket := s.actExtLocked(uid).bucketLocked(actExtKindPVPSeasonScoreClaimed)
	if rankBucket[seasonCfg.ID] != 0 && (len(scoreRewards) == 0 || scoreBucket[seasonCfg.ID] != 0) {
		return nil, true
	}

	var toGrant []*pb.Reward
	if scoreBucket[seasonCfg.ID] == 0 && len(scoreRewards) > 0 {
		toGrant = append(toGrant, scoreRewards...)
		scoreBucket[seasonCfg.ID] = 1
	}
	if rankBucket[seasonCfg.ID] == 0 {
		if len(rankRewards) > 0 {
			toGrant = append(toGrant, rankRewards...)
		}
		rankBucket[seasonCfg.ID] = 1
	}
	merged := mergeSeasonRewardsByDefID(toGrant)
	var gr GrantResult
	for _, rw := range merged {
		if rw != nil && rw.GetDefId() > 0 && rw.GetCount() > 0 {
			s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, nil, &gr)
		}
	}
	s.savePlayerLocked(uid)
	if len(gr.Rewards) > 0 {
		log.Printf("[PVP] 赛季末结算发奖 uid=%d seasonId=%d score=%d seasonScore=%d rank=%d rewards=%d",
			uid, seasonCfg.ID, finalScore, finalSeasonScore, finalRank, len(gr.Rewards))
	}
	return gr.Rewards, false
}

// SettleRTASeasonGradeRewards 在 RTA 赛季切换或结算时按 (uid, seasonCfg.ID) 幂等发放
// RealtimearenaseasonData_Xls.seasonRewardGrade1..8 段位奖励。
// 对齐客户端 UIRTASeasonRankingCtrl.lua:265：未完成定级赛（placementAll>0 且 placementNum<placementAll）不发奖。
func (s *Store) SettleRTASeasonGradeRewards(uid int32, cfg *config.ConfigManager, seasonCfg *config.RTASeasonConfig, grade, placementNum, placementAll int32) ([]*pb.Reward, bool) {
	if s == nil || uid <= 0 || seasonCfg == nil || seasonCfg.ID <= 0 || grade < 1 || grade > 8 {
		return nil, false
	}
	if placementAll > 0 && placementNum < placementAll {
		return nil, false
	}
	rewards := ResolveRTASeasonGradeRewards(seasonCfg, grade)
	if len(rewards) == 0 {
		return nil, false
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, false
	}
	bucket := s.actExtLocked(uid).bucketLocked(actExtKindRTASeasonGradeClaimed)
	if bucket[seasonCfg.ID] != 0 {
		return nil, true
	}
	var gr GrantResult
	for _, rw := range rewards {
		if rw != nil && rw.GetDefId() > 0 && rw.GetCount() > 0 {
			s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, nil, &gr)
		}
	}
	bucket[seasonCfg.ID] = grade
	s.savePlayerLocked(uid)
	log.Printf("[RTA] 赛季段位结算发奖 uid=%d seasonId=%d grade=%d rewards=%d",
		uid, seasonCfg.ID, grade, len(gr.Rewards))
	return gr.Rewards, false
}
