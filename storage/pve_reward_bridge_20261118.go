package storage

// ============================================================================
// full_game_20261118: PVE 14-Domain Reward Bridge
//
// 此文件提供 PVE/副本/宝箱/扫荡/活动模式共用的 14 域奖励发放桥接，复用 package
// storage 内部的 grantSingleRewardLocked（item_reward_router.go），实现：
//   - 全 14 域分发（1004 经验、货币、装备、战姬、超级猫球、支援、时装、
//     头像/头像框/名片/背景、家具/套装、背包道具）
//   - 货币本次发放增量（delta，供 MOH 战报记账）与背包道具终值快照采集
//   - 统一落盘（saveLocked）
//
// 注意：PVEGrantBridgeResult.Currency / SettleGrantDetail.Currency 仅记录本次发放的
// 货币增量（delta），绝对不能直接拷贝进 10011 PlayerChangeInfo.Currency（客户端
// CoinDataManager.SetDataFromPushData 为绝对终值覆写 mCoinDict[defId].num = count）；
// 任何 10011 组装路径必须从 Store 读取操作后的权威余额终值。
//
// 不修改 item_reward_router.go（只读引用 package-internal 函数）。
// ============================================================================

import (
	mathrand "math/rand"

	"server/config"
	"server/model"
	"server/pb"
)

// PVEGrantBridgeResult 封装一次 PVE 发奖事务产生的全部发放明细与实例同步数据。
//
// 语义约定：
//   - Currency 仅记录本次发奖新入账的货币增量（delta > 0，供 MOH 战报等按单场收益记账）；
//     10011 PlayerChangeInfo.Currency 必须由网络层从 Store 读取操作后绝对余额终值，
//     严禁直接透传或覆写为 Currency[i].Count。
//   - Items 记录操作后背包道具的绝对余量终值（model.PlayerItem 快照）。
type PVEGrantBridgeResult struct {
	Rewards       []*pb.Reward
	Equips        []*model.PlayerEquip
	ArmorGirls    []*pb.ArmorGirlInfo
	Currency      []*pb.PlayerChangeReward
	Items         []*model.PlayerItem
	NewSupports   []*pb.SupportGirl
	SuperCatBalls []*model.SuperCatBall
	Fashions      []int32
	HeadIcons     []int32
	HeadFrames    []int32
	NameCards     []int32
	CommanderBGs  []int32
}

// GrantPVERewardsLocked 在持写锁内批量发放 PVE 奖励（掉落/宝箱/扫荡），
// 通过 14-domain 路由（grantSingleRewardLocked）准确分发到各持久域。
//
// Caller must hold s.mu (write).
func (s *Store) GrantPVERewardsLocked(uid int32, rewards []*pb.Reward) *PVEGrantBridgeResult {
	return s.GrantPVERewardsLockedWithRand(uid, rewards, nil)
}

// GrantPVERewardsLockedWithRand 在持写锁内按指定随机源（nil 时使用 newDropRand）
// 批量发放 PVE 奖励，并采集全部 14 域的增量快照及统一落盘。
//
// Caller must hold s.mu (write).
func (s *Store) GrantPVERewardsLockedWithRand(uid int32, rewards []*pb.Reward, rnd *mathrand.Rand) *PVEGrantBridgeResult {
	if len(rewards) == 0 {
		return &PVEGrantBridgeResult{}
	}
	player := s.players[uid]
	if player == nil {
		return &PVEGrantBridgeResult{}
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		cur, items := s.GrantRewardsLocked(uid, rewards)
		return &PVEGrantBridgeResult{
			Rewards:  rewards,
			Currency: cur,
			Items:    items,
		}
	}
	if rnd == nil {
		rnd = newDropRand()
	}

	beforeGold := player.Gold
	beforeDiamond := player.Diamond
	beforeVDiamond := player.VDiamond
	beforePower := player.Power
	beforeResearch := player.ResearchTicket
	beforeSkip := player.SkipTicket
	beforeExp := player.CurExp
	beforeLv := player.Level

	beforeItems := make(map[int32]int32)
	if bucket := s.playerItems[uid]; bucket != nil {
		for id, it := range bucket {
			if it != nil {
				beforeItems[id] = it.Count
			}
		}
	}

	out := &GrantResult{}
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, rnd, out)
	}

	bridge := &PVEGrantBridgeResult{
		Rewards:       out.Rewards,
		Equips:        out.Equips,
		ArmorGirls:    out.ArmorGirls,
		SuperCatBalls: out.SuperCatBalls,
		Fashions:      out.Fashions,
		HeadIcons:     out.HeadIcons,
		HeadFrames:    out.HeadFrames,
		NameCards:     out.NameCards,
		CommanderBGs:  out.CommanderBGs,
	}

	nowMS := pb.NextSyncUpdateTimeMS()
	addCurrDelta := func(defID int32, delta int64) {
		if delta > 0 {
			bridge.Currency = append(bridge.Currency, &pb.PlayerChangeReward{
				DefID:      defID,
				Count:      int32(delta),
				UpdateTime: nowMS,
			})
		}
	}
	addCurrDelta(pb.CoinGold, player.Gold-beforeGold)
	addCurrDelta(pb.CoinDiamond, int64(player.Diamond-beforeDiamond))
	addCurrDelta(pb.CoinVDiamond, int64(player.VDiamond-beforeVDiamond))
	addCurrDelta(pb.CoinStrength, int64(player.Power-beforePower))
	addCurrDelta(pb.CoinResearchTicket, int64(player.ResearchTicket-beforeResearch))
	addCurrDelta(pb.CoinSkipTicket, int64(player.SkipTicket-beforeSkip))

	if bucket := s.playerItems[uid]; bucket != nil {
		for id, it := range bucket {
			if it != nil && it.Count > beforeItems[id] {
				cp := *it
				bridge.Items = append(bridge.Items, &cp)
			}
		}
	}

	if len(out.Rewards) > 0 || len(bridge.Currency) > 0 || len(bridge.Items) > 0 ||
		len(out.Equips) > 0 || len(out.ArmorGirls) > 0 || len(out.SuperCatBalls) > 0 ||
		len(out.Fashions) > 0 || len(out.HeadIcons) > 0 || len(out.HeadFrames) > 0 ||
		len(out.NameCards) > 0 || len(out.CommanderBGs) > 0 ||
		player.Level != beforeLv || player.CurExp != beforeExp {
		s.savePlayerLocked(uid)
	}
	return bridge
}

// GrantDropsIntoDetailLocked 将 rewards 按 14 域分发并追加进已有 SettleGrantDetail。
//
// Caller must hold s.mu (write).
func (s *Store) GrantDropsIntoDetailLocked(uid int32, detail *SettleGrantDetail, rewards []*pb.Reward, rnd *mathrand.Rand) {
	if detail == nil || len(rewards) == 0 {
		return
	}
	bridge := s.GrantPVERewardsLockedWithRand(uid, rewards, rnd)
	detail.Currency = append(detail.Currency, bridge.Currency...)
	detail.Items = append(detail.Items, bridge.Items...)
	detail.Equips = append(detail.Equips, bridge.Equips...)
	detail.ArmorGirls = append(detail.ArmorGirls, bridge.ArmorGirls...)
	detail.SuperCatBalls = append(detail.SuperCatBalls, bridge.SuperCatBalls...)
	detail.Fashions = append(detail.Fashions, bridge.Fashions...)
	detail.HeadIcons = append(detail.HeadIcons, bridge.HeadIcons...)
	detail.HeadFrames = append(detail.HeadFrames, bridge.HeadFrames...)
	detail.NameCards = append(detail.NameCards, bridge.NameCards...)
	detail.CommanderBGs = append(detail.CommanderBGs, bridge.CommanderBGs...)
}

// GrantPVERewardsForTest 为跨包测试提供 14 域发奖桥接的持锁入口。
func (s *Store) GrantPVERewardsForTest(uid int32, rewards []*pb.Reward) *PVEGrantBridgeResult {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.GrantPVERewardsLocked(uid, rewards)
}

// RewardPair 是一个简单的 (defID, count) 二元组。
type RewardPair struct {
	DefID int32
	Count int32
}

// MergeSettleGrantDetail 把 SettleGrantDetail 合并进 PVEGrantBridgeResult。
func MergeSettleGrantDetail(bridge *PVEGrantBridgeResult, detail *SettleGrantDetail) {
	if bridge == nil || detail == nil {
		return
	}
	bridge.Currency = append(bridge.Currency, detail.Currency...)
	bridge.Items = append(bridge.Items, detail.Items...)
	bridge.Equips = append(bridge.Equips, detail.Equips...)
	bridge.ArmorGirls = append(bridge.ArmorGirls, detail.ArmorGirls...)
	bridge.SuperCatBalls = append(bridge.SuperCatBalls, detail.SuperCatBalls...)
	bridge.Fashions = append(bridge.Fashions, detail.Fashions...)
	bridge.HeadIcons = append(bridge.HeadIcons, detail.HeadIcons...)
	bridge.HeadFrames = append(bridge.HeadFrames, detail.HeadFrames...)
	bridge.NameCards = append(bridge.NameCards, detail.NameCards...)
	bridge.CommanderBGs = append(bridge.CommanderBGs, detail.CommanderBGs...)
	bridge.NewSupports = append(bridge.NewSupports, detail.NewSupports...)
}
