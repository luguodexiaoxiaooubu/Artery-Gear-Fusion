package storage

import (
	"errors"

	"server/config"
	"server/model"
	"server/pb"
)

// 4059 分解的存储层失败原因（handler 一律回 errorCode=SysError，客户端只认成败）。
var (
	ErrDecomposeEmpty    = errors.New("decompose: empty id list")
	ErrDecomposeNotFound = errors.New("decompose: cat ball not found")
	ErrDecomposeDup      = errors.New("decompose: duplicated id")
	ErrDecomposeWorn     = errors.New("decompose: cat ball is worn")
	ErrDecomposeLocked   = errors.New("decompose: cat ball is locked")
)

// DecomposeSuperCatBallsFull 同 DecomposeSuperCatBallsWithMinted，保留既有 4 返回值签名兼容旧调用方。
func (s *Store) DecomposeSuperCatBallsFull(uid int32, ids []int32, rewards []*pb.Reward) ([]*model.SuperCatBall, []*pb.PlayerChangeReward, []*model.PlayerItem, error) {
	deleted, coins, granted, _, err := s.DecomposeSuperCatBallsWithMinted(uid, ids, rewards)
	return deleted, coins, granted, err
}

// DecomposeSuperCatBallsWithMinted 在单写锁内原子校验并删除待分解猫球，同时发放分解产物：
//   - 超级猫球 defID（已突破返还的同名本体）直接铸造为 Lv0/Star0 新实例入 playerSuperCatBalls，
//     并通过 minted 返回供 10011 delta.SuperCatBalls 推送（不误入 playerItems 背包）；
//   - 其余货币与普通道具走原有发奖路径，并返回所有合法币种的权威绝对余额终值切片 coins 与道具切片 granted。
func (s *Store) DecomposeSuperCatBallsWithMinted(uid int32, ids []int32, rewards []*pb.Reward) ([]*model.SuperCatBall, []*pb.PlayerChangeReward, []*model.PlayerItem, []*model.SuperCatBall, error) {
	if len(ids) == 0 {
		return nil, nil, nil, nil, ErrDecomposeEmpty
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	bucket := s.playerSuperCatBalls[uid]
	seen := make(map[int32]struct{}, len(ids))
	balls := make([]*model.SuperCatBall, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, nil, nil, nil, ErrDecomposeNotFound
		}
		if _, dup := seen[id]; dup {
			return nil, nil, nil, nil, ErrDecomposeDup
		}
		seen[id] = struct{}{}
		scb := bucket[id]
		if scb == nil {
			return nil, nil, nil, nil, ErrDecomposeNotFound
		}
		if scb.AgID != 0 {
			return nil, nil, nil, nil, ErrDecomposeWorn
		}
		if scb.Lock {
			return nil, nil, nil, nil, ErrDecomposeLocked
		}
		balls = append(balls, scb)
	}

	for _, scb := range balls {
		delete(bucket, scb.ID)
	}
	var granted []*model.PlayerItem
	var coins []*pb.PlayerChangeReward
	var minted []*model.SuperCatBall
	if len(rewards) > 0 {
		scm := config.GetSuperCatManager()
		nonSCB := make([]*pb.Reward, 0, len(rewards))
		for _, rw := range rewards {
			if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
				continue
			}
			defID := rw.GetDefId()
			if scm != nil {
				if _, isSCB := scm.GetSuperCatBallConfig(defID); isSCB {
					for i := int32(0); i < rw.GetCount(); i++ {
						if dupe := s.createSuperCatBallLocked(uid, defID); dupe != nil {
							minted = append(minted, dupe)
						}
					}
					continue
				}
			}
			nonSCB = append(nonSCB, rw)
		}
		if len(nonSCB) > 0 {
			// 同锁内发放：货币走货币分支，道具进背包；统一在下方单次 savePlayerLocked，
			// 不会出现“删了没发/发了没删”的半提交状态。
			_, granted, _ = s.applyLegacyRewardsLockedWithFlag(uid, nonSCB)
			// 10011 PlayerChangeInfo.Currency 必须携带操作后的权威绝对余额终值（而非
			// 增量 delta），且须覆盖 1607 等全部 AllowedCurrencyID
			// （客户端 Utility.GetItemCount 对 CurrencyData_Xls 币种走 CoinDataManager.GetCoin）。
			ts := pb.NextSyncUpdateTimeMS()
			seenCurr := make(map[int32]bool, len(nonSCB))
			for _, rw := range nonSCB {
				if rw == nil || rw.GetCount() <= 0 {
					continue
				}
				defID := rw.GetDefId()
				if defID <= 0 || seenCurr[defID] || !pb.AllowedCurrencyID(defID) {
					continue
				}
				seenCurr[defID] = true
				coins = append(coins, &pb.PlayerChangeReward{
					DefID:      defID,
					Count:      s.currencyBalanceLocked(uid, defID),
					UpdateTime: ts,
				})
			}
		}
	}
	s.savePlayerLocked(uid)

	deleted := make([]*model.SuperCatBall, 0, len(balls))
	for _, scb := range balls {
		cpy := *scb
		deleted = append(deleted, &cpy)
	}
	return deleted, coins, granted, minted, nil
}
