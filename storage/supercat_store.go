package storage

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

const superCatStarSchemaVersion int32 = 1

var (
	// ErrSuperCatNotFound 目标或素材超级猫球实例不存在。
	ErrSuperCatNotFound = errors.New("super cat ball not found")
	// ErrSuperCatLevelMax 已达到当前突破阶数的强化等级上限。
	ErrSuperCatLevelMax = errors.New("super cat ball already at level cap")
	// ErrSuperCatStarMax 已达到当前品质最高突破阶数。
	ErrSuperCatStarMax = errors.New("super cat ball already at max star")
	// ErrSuperCatLevelNotMax 强化等级未达当前突破阶数上限。
	ErrSuperCatLevelNotMax = errors.New("super cat ball level not at cap for star up")
	// ErrSuperCatLackOfMaterial 强化石、同名狗粮或突破材料不足。
	ErrSuperCatLackOfMaterial = errors.New("super cat ball lack of material")
	// ErrSuperCatNoGold 金币不足。
	ErrSuperCatNoGold = errors.New("super cat ball insufficient gold")
	// ErrSuperCatLocked 素材猫球处于锁定状态。
	ErrSuperCatLocked = errors.New("super cat ball is locked")
	// ErrSuperCatWorn 素材猫球已装备在战姬身上。
	ErrSuperCatWorn = errors.New("super cat ball is worn")
	// ErrSuperCatInvalidStone 非法强化石或企图吞噬猫球实例。
	ErrSuperCatInvalidStone = errors.New("invalid intensify stone")
	// ErrSuperCatInvalidInput 非法请求参数或缺失配置。
	ErrSuperCatInvalidInput = errors.New("invalid super cat ball operation input")
	// ErrSuperCatAGNotFound 目标战姬不存在。
	ErrSuperCatAGNotFound = errors.New("armor girl not found")
	// ErrSuperCatCareerMismatch 战姬职业与猫球职业限制不匹配。
	ErrSuperCatCareerMismatch = errors.New("armor girl career mismatch")
)

// SuperCatUpLevelResult 描述 4056 强化后的完整增量结果。
type SuperCatUpLevelResult struct {
	OldBall     *model.SuperCatBall
	NewBall     *model.SuperCatBall
	Currencies  []pb.PlayerChangeReward
	ItemUpdates []*model.PlayerItem
	UpdatedAG   *model.ArmorGirl
}

// SuperCatUpStarResult 描述 4057 突破后的完整增量结果。
type SuperCatUpStarResult struct {
	OldBall     *model.SuperCatBall
	NewBall     *model.SuperCatBall
	UsedIDs     []int32
	Currencies  []pb.PlayerChangeReward
	ItemUpdates []*model.PlayerItem
}

func superCatMaxBreach(cfgMgr *config.SuperCatManager, quality int32) int32 {
	if cfgMgr == nil {
		return 0
	}
	for s := int32(0); s <= 10; s++ {
		_, selfNum := cfgMgr.GetBreachConfig(quality, s)
		if selfNum == -1 {
			return s
		}
		if selfNum == 0 && s > 0 {
			return s - 1
		}
	}
	return 0
}

// migrateSuperCatBallsLocked 对 StarV==0 的老档超级猫球做一次幂等迁移：
// 旧服误把初始 Star 设为 catCfg.Star，这里减去 catCfg.Star 并钳制在 [0, maxBreach]
// 以保留老玩家曾升星的增量，同时置 StarV = 1 防止重复扣减。
// Caller must hold s.mu (write lock).
func (s *Store) migrateSuperCatBallsLocked(uid int32) bool {
	bucket := s.playerSuperCatBalls[uid]
	if len(bucket) == 0 {
		return false
	}
	cfgMgr := config.GetSuperCatManager()
	changed := false
	for _, scb := range bucket {
		if scb == nil || scb.StarV >= superCatStarSchemaVersion {
			continue
		}
		if catCfg, ok := cfgMgr.GetSuperCatBallConfig(scb.TableID); ok && catCfg != nil {
			maxBreach := superCatMaxBreach(cfgMgr, catCfg.Quality)
			newStar := scb.Star - catCfg.Star
			if newStar < 0 {
				newStar = 0
			}
			if newStar > maxBreach {
				newStar = maxBreach
			}
			scb.Star = newStar
		}
		scb.StarV = superCatStarSchemaVersion
		changed = true
	}
	if changed {
		s.savePlayerLocked(uid)
	}
	return changed
}

// ensureSuperCatBallsMigrated 在只读路径上按需升级锁并幂等迁移老档 StarV==0 猫球。
func (s *Store) ensureSuperCatBallsMigrated(uid int32) {
	s.mu.RLock()
	need := false
	for _, scb := range s.playerSuperCatBalls[uid] {
		if scb != nil && scb.StarV < superCatStarSchemaVersion {
			need = true
			break
		}
	}
	s.mu.RUnlock()
	if !need {
		return
	}
	s.mu.Lock()
	s.migrateSuperCatBallsLocked(uid)
	s.mu.Unlock()
}

// superCatBallUpdateTimeWatermark returns the current atomic SuperCatBall updateTime watermark.
func (s *Store) superCatBallUpdateTimeWatermark() int64 {
	return s.lastSuperCatBallUpdateTime.Load()
}

// raiseSuperCatBallUpdateTimeWatermark atomically raises the SuperCatBall updateTime watermark.
func (s *Store) raiseSuperCatBallUpdateTimeWatermark(watermark int64) bool {
	return raiseAtomicWatermark(&s.lastSuperCatBallUpdateTime, watermark)
}

// nextSuperCatBallUpdateTimeLocked returns a strictly increasing timestamp string for super cat ball updates.
// Caller must hold s.mu (write lock).
func (s *Store) nextSuperCatBallUpdateTimeLocked() string {
	if s.lastSuperCatBallUpdateTime.Load() == 0 {
		var maxExisting int64
		for _, m := range s.playerSuperCatBalls {
			for _, scb := range m {
				if scb == nil {
					continue
				}
				if n := parseUpdateTimeInt64(scb.UpdateTime); n > maxExisting {
					maxExisting = n
				}
			}
		}
		raiseAtomicWatermark(&s.lastSuperCatBallUpdateTime, maxExisting)
	}
	return strconv.FormatInt(nextAtomicWatermark(&s.lastSuperCatBallUpdateTime, 0), 10)
}

// GetPlayerSuperCatBalls returns all super cat balls of a player sorted by ID.
func (s *Store) GetPlayerSuperCatBalls(uid int32) []*model.SuperCatBall {
	s.ensureSuperCatBallsMigrated(uid)
	s.mu.RLock()
	defer s.mu.RUnlock()

	bucket := s.playerSuperCatBalls[uid]
	if len(bucket) == 0 {
		return []*model.SuperCatBall{}
	}

	res := make([]*model.SuperCatBall, 0, len(bucket))
	for _, scb := range bucket {
		if scb == nil {
			continue
		}
		cpy := *scb
		res = append(res, &cpy)
	}
	sort.Slice(res, func(i, j int) bool {
		return res[i].ID < res[j].ID
	})
	return res
}

// GetPlayerSuperCatBall gets a specific super cat ball of a player.
func (s *Store) GetPlayerSuperCatBall(uid, id int32) (*model.SuperCatBall, bool) {
	s.ensureSuperCatBallsMigrated(uid)
	s.mu.RLock()
	defer s.mu.RUnlock()

	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		return nil, false
	}
	scb, ok := bucket[id]
	if !ok || scb == nil {
		return nil, false
	}
	cpy := *scb
	return &cpy, true
}

// GetSuperCatBallByAgID returns a copy of the super cat ball currently equipped on agGUID, if any.
func (s *Store) GetSuperCatBallByAgID(uid, agGUID int32) *model.SuperCatBall {
	if agGUID <= 0 {
		return nil
	}
	s.ensureSuperCatBallsMigrated(uid)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.superCatBallByAgIDNoLock(uid, agGUID)
}

// superCatBallByAgIDNoLock finds the worn super cat ball without locking. Caller must hold s.mu (read or write).
func (s *Store) superCatBallByAgIDNoLock(uid, agGUID int32) *model.SuperCatBall {
	if agGUID <= 0 {
		return nil
	}
	bucket := s.playerSuperCatBalls[uid]
	if len(bucket) == 0 {
		return nil
	}
	for _, scb := range bucket {
		if scb != nil && scb.AgID == agGUID {
			cpy := *scb
			return &cpy
		}
	}
	return nil
}

// unbindSuperCatBallOfAGLocked 解除指定战姬佩戴的超级猫球绑定并推进猫球 UpdateTime，
// 供 4016 退役与 4029 重置共用，不留孤儿绑定。Caller must hold s.mu (write lock).
func (s *Store) unbindSuperCatBallOfAGLocked(ballByID map[int32]*model.SuperCatBall, ag *model.ArmorGirl) {
	if ag == nil {
		return
	}
	if len(ballByID) > 0 {
		if ag.SuperCatBallId != 0 {
			if scb := ballByID[ag.SuperCatBallId]; scb != nil {
				scb.AgID = 0
				scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
			}
		}
		for _, scb := range ballByID {
			if scb != nil && scb.AgID == ag.GUID {
				scb.AgID = 0
				scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
			}
		}
	}
	ag.SuperCatBallId = 0
}

// CreateSuperCatBall creates a new super cat ball instance for a player.
func (s *Store) CreateSuperCatBall(uid, tableID int32) (*model.SuperCatBall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfgMgr := config.GetSuperCatManager()
	catCfg, ok := cfgMgr.GetSuperCatBallConfig(tableID)
	if !ok || catCfg == nil {
		return nil, fmt.Errorf("super cat ball config not found for tableId %d", tableID)
	}

	if s.playerSuperCatBalls == nil {
		s.playerSuperCatBalls = make(map[int32]map[int32]*model.SuperCatBall)
	}
	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.SuperCatBall)
		s.playerSuperCatBalls[uid] = bucket
	}

	id := s.allocSuperCatBallID()
	_ = catCfg

	scb := &model.SuperCatBall{
		ID:         id,
		TableID:    tableID,
		AgID:       0,
		Enhanced:   0,
		Exp:        0,
		Time:       int32(time.Now().Unix()),
		Lock:       false,
		Star:       0,
		StarV:      superCatStarSchemaVersion,
		UpdateTime: s.nextSuperCatBallUpdateTimeLocked(),
		Mark:       0,
	}
	bucket[id] = scb
	s.savePlayerLocked(uid)

	cpy := *scb
	return &cpy, nil
}

// WearSuperCatBall equips or un-equips a super cat ball on an armor girl.
// If catBallID == 0, un-equips the current super cat ball on agGUID.
// Returns the updated ArmorGirl and SuperCatBall, plus previous SuperCatBall if any.
func (s *Store) WearSuperCatBall(uid, agGUID, catBallID int32) (updatedAG *model.ArmorGirl, updatedSCB *model.SuperCatBall, prevSCB *model.SuperCatBall, err error) {
	updatedAG, _, updatedSCB, prevSCB, err = s.WearSuperCatBallFull(uid, agGUID, catBallID)
	return updatedAG, updatedSCB, prevSCB, err
}

// WearSuperCatBallFull equips or un-equips a super cat ball and also returns otherAG if the ball was moved off another AG.
func (s *Store) WearSuperCatBallFull(uid, agGUID, catBallID int32) (updatedAG *model.ArmorGirl, otherAGOut *model.ArmorGirl, updatedSCB *model.SuperCatBall, prevSCB *model.SuperCatBall, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	ag, ok := s.findPlayerArmorGirlLocked(uid, agGUID)
	if !ok || ag == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: armor girl %d not found for uid %d", ErrSuperCatAGNotFound, agGUID, uid)
	}

	if s.playerSuperCatBalls == nil {
		s.playerSuperCatBalls = make(map[int32]map[int32]*model.SuperCatBall)
	}
	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.SuperCatBall)
		s.playerSuperCatBalls[uid] = bucket
	}

	// Case 1: Un-equip (catBallID == 0)
	if catBallID == 0 {
		if ag.SuperCatBallId != 0 {
			oldSCB := bucket[ag.SuperCatBallId]
			if oldSCB != nil {
				oldSCB.AgID = 0
				oldSCB.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
				cpyPrev := *oldSCB
				prevSCB = &cpyPrev
			}
			ag.SuperCatBallId = 0
			ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
			s.refreshCombatLocked(ag)
		}
		s.savePlayerLocked(uid)
		cpyAG := *ag
		return &cpyAG, nil, nil, prevSCB, nil
	}

	// Case 2: Equip (catBallID > 0)
	scb := bucket[catBallID]
	if scb == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: super cat ball %d not found for uid %d", ErrSuperCatNotFound, catBallID, uid)
	}

	// Career limit check
	scbCfg, okCat := config.GetSuperCatManager().GetSuperCatBallConfig(scb.TableID)
	agCfg, okAG := config.GetConfigManager().GetArmorGirl(ag.TableID)
	if !okCat || scbCfg == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: super cat ball config %d not found", ErrSuperCatInvalidInput, scb.TableID)
	}
	if okAG && agCfg != nil && scbCfg.Limit != 0 && scbCfg.Limit != agCfg.Career {
		return nil, nil, nil, nil, fmt.Errorf("%w: cat ball limit %d, ag career %d", ErrSuperCatCareerMismatch, scbCfg.Limit, agCfg.Career)
	}

	// If the cat ball was worn on another armor girl, un-equip from that one first
	var otherAG *model.ArmorGirl
	if scb.AgID != 0 && scb.AgID != agGUID {
		var okOther bool
		otherAG, okOther = s.findPlayerArmorGirlLocked(uid, scb.AgID)
		if !okOther {
			otherAG = nil
		}
	}

	// If this armor girl was wearing another cat ball, un-equip old one
	if ag.SuperCatBallId != 0 && ag.SuperCatBallId != catBallID {
		oldSCB := bucket[ag.SuperCatBallId]
		if oldSCB != nil {
			oldSCB.AgID = 0
			oldSCB.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
			cpyPrev := *oldSCB
			prevSCB = &cpyPrev
		}
	}

	// Wear new cat ball before refreshCombatLocked so combatOfLocked sees the new binding.
	scb.AgID = agGUID
	scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()

	ag.SuperCatBallId = catBallID
	ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
	if otherAG != nil {
		otherAG.SuperCatBallId = 0
		otherAG.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
		s.refreshCombatLocked(otherAG)
		cpyOther := *otherAG
		otherAGOut = &cpyOther
	}
	s.refreshCombatLocked(ag)

	s.savePlayerLocked(uid)

	cpyAG := *ag
	cpySCB := *scb
	return &cpyAG, otherAGOut, &cpySCB, prevSCB, nil
}

// UpLevelSuperCatBall raises the enhanced level of a super cat ball (test/internal helper).
func (s *Store) UpLevelSuperCatBall(uid, catBallID, addEnhanced int32) (*model.SuperCatBall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		return nil, fmt.Errorf("%w: player %d has no super cat balls", ErrSuperCatNotFound, uid)
	}
	scb := bucket[catBallID]
	if scb == nil {
		return nil, fmt.Errorf("%w: super cat ball %d not found for uid %d", ErrSuperCatNotFound, catBallID, uid)
	}

	cfgMgr := config.GetSuperCatManager()
	scbCfg, _ := cfgMgr.GetSuperCatBallConfig(scb.TableID)
	var quality int32 = 1
	if scbCfg != nil {
		quality = scbCfg.Quality
	}
	capLv := cfgMgr.GetLevelCap(quality, scb.Star)
	if scb.Enhanced >= capLv {
		return nil, fmt.Errorf("%w: super cat ball %d already at cap %d", ErrSuperCatLevelMax, catBallID, capLv)
	}

	newEnhanced := scb.Enhanced + addEnhanced
	if newEnhanced > capLv {
		newEnhanced = capLv
	}
	scb.Enhanced = newEnhanced
	scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
	if scb.AgID != 0 {
		if ag, ok := s.findPlayerArmorGirlLocked(uid, scb.AgID); ok && ag != nil {
			s.refreshCombatLocked(ag)
		}
	}

	s.savePlayerLocked(uid)
	cpy := *scb
	return &cpy, nil
}

func (s *Store) deductSuperCatCostsLocked(uid int32, player *model.Player, extraGold int64, extraItems map[int32]int32, costCfg *config.ItemCostConfig) ([]pb.PlayerChangeReward, []*model.PlayerItem, error) {
	if player == nil {
		return nil, nil, ErrSuperCatInvalidInput
	}
	totalGold := extraGold
	var totalDiamond int32
	itemNeeds := make(map[int32]int32, len(extraItems)+2)
	for id, cnt := range extraItems {
		if cnt > 0 {
			itemNeeds[id] += cnt
		}
	}
	if costCfg != nil {
		for _, m := range costCfg.MoneyCost {
			if m.CostNum <= 0 {
				continue
			}
			switch m.ItemID {
			case pb.CoinGold:
				totalGold += int64(m.CostNum)
			case pb.CoinDiamond:
				totalDiamond += m.CostNum
			default:
				itemNeeds[m.ItemID] += m.CostNum
			}
		}
		for _, it := range costCfg.ItemCost {
			if it.CostNum <= 0 {
				continue
			}
			itemNeeds[it.ItemID] += it.CostNum
		}
	}

	if totalGold > 0 && player.Gold < totalGold {
		return nil, nil, fmt.Errorf("%w: have %d need %d", ErrSuperCatNoGold, player.Gold, totalGold)
	}
	if totalDiamond > 0 && player.Diamond+player.VDiamond < totalDiamond {
		return nil, nil, fmt.Errorf("%w: insufficient diamond", ErrSuperCatLackOfMaterial)
	}
	itemBucket := s.playerItems[uid]
	for itemID, need := range itemNeeds {
		if need <= 0 {
			continue
		}
		if itemBucket == nil || itemBucket[itemID] == nil || itemBucket[itemID].Count < need {
			have := int32(0)
			if itemBucket != nil && itemBucket[itemID] != nil {
				have = itemBucket[itemID].Count
			}
			return nil, nil, fmt.Errorf("%w: item %d have %d need %d", ErrSuperCatLackOfMaterial, itemID, have, need)
		}
	}

	var currencies []pb.PlayerChangeReward
	if totalGold > 0 {
		player.Gold -= totalGold
		s.recordTaskEventLocked(uid, TaskCounterGoldSpent, int32(totalGold))
		s.recomputeTaskProgressLocked(uid)
	}
	// 客户端 UISuperCatIntensifyCtrl / UISuperCatStarUpCtrl 依赖 #msg.currencyInfo ~= 0 才播放特效并刷新面板，
	// 因此即使极少数边界金币花费为 0 也下发当前金币终值。
	currencies = append(currencies, pb.PlayerChangeReward{
		DefID:      pb.CoinGold,
		Count:      int32(player.Gold),
		UpdateTime: pb.NextSyncUpdateTimeMS(),
	})

	if totalDiamond > 0 {
		left := totalDiamond
		diamBefore := player.Diamond
		vdiamBefore := player.VDiamond
		if player.Diamond >= left {
			player.Diamond -= left
		} else {
			left -= player.Diamond
			player.Diamond = 0
			player.VDiamond -= left
		}
		s.recordTaskEventLocked(uid, TaskCounterDiamondSpent, totalDiamond)
		s.recomputeTaskProgressLocked(uid)
		if player.Diamond != diamBefore {
			currencies = append(currencies, pb.PlayerChangeReward{
				DefID:      pb.CoinDiamond,
				Count:      player.Diamond,
				UpdateTime: pb.NextSyncUpdateTimeMS(),
			})
		}
		if player.VDiamond != vdiamBefore {
			currencies = append(currencies, pb.PlayerChangeReward{
				DefID:      pb.CoinVDiamond,
				Count:      player.VDiamond,
				UpdateTime: pb.NextSyncUpdateTimeMS(),
			})
		}
	}

	var itemUpdates []*model.PlayerItem
	if len(itemNeeds) > 0 {
		ids := make([]int32, 0, len(itemNeeds))
		for id := range itemNeeds {
			ids = append(ids, id)
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		itemUpdates = make([]*model.PlayerItem, 0, len(ids))
		for _, id := range ids {
			need := itemNeeds[id]
			if need <= 0 {
				continue
			}
			it := itemBucket[id]
			it.Count -= need
			ts := s.nextItemUpdateTimeLocked()
			it.UpdateTime = ts
			rem := it.Count
			if rem <= 0 {
				rem = 0
				delete(itemBucket, id)
			}
			itemUpdates = append(itemUpdates, &model.PlayerItem{
				ID:         id,
				Count:      rem,
				UpdateTime: ts,
			})
		}
	}

	return currencies, itemUpdates, nil
}

// UpLevelSuperCatBallWithStones 按原版 4056 规则消耗强化石（IntensifystoneData type=100）与金币，
// 累加 Exp 并跨级提升 Enhanced（最高不超过 GetLevelCap(quality, star)，满级截断溢出经验）。
// 若猫球已穿戴在战姬身上，同步刷新战姬战力并返回更新后的战姬供 10011 推送。
func (s *Store) UpLevelSuperCatBallWithStones(uid, catBallID int32, stoneIDs []int32) (*SuperCatUpLevelResult, error) {
	if len(stoneIDs) == 0 {
		return nil, fmt.Errorf("%w: empty usedId stone list", ErrSuperCatInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	player := s.players[uid]
	if player == nil {
		return nil, fmt.Errorf("%w: player %d not found", ErrSuperCatInvalidInput, uid)
	}
	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		return nil, fmt.Errorf("%w: player %d has no super cat balls", ErrSuperCatNotFound, uid)
	}
	scb := bucket[catBallID]
	if scb == nil {
		return nil, fmt.Errorf("%w: super cat ball %d not found for uid %d", ErrSuperCatNotFound, catBallID, uid)
	}

	scCfgMgr := config.GetSuperCatManager()
	scbCfg, ok := scCfgMgr.GetSuperCatBallConfig(scb.TableID)
	if !ok || scbCfg == nil {
		return nil, fmt.Errorf("%w: super cat ball config not found for tableId %d", ErrSuperCatInvalidInput, scb.TableID)
	}
	quality := scbCfg.Quality
	capLv := scCfgMgr.GetLevelCap(quality, scb.Star)
	if capLv <= 0 || scb.Enhanced >= capLv {
		return nil, fmt.Errorf("%w: super cat ball %d already at cap %d", ErrSuperCatLevelMax, catBallID, capLv)
	}

	_, stoneCost := scCfgMgr.GetExpConfig(quality, scb.Enhanced)
	if stoneCost <= 0 {
		_, stoneCost = scCfgMgr.GetExpConfig(quality, 0)
	}

	cfgMgr := config.GetConfigManager()
	stoneCounts := make(map[int32]int32, len(stoneIDs))
	var addExp int64
	var goldCost int64
	for _, sid := range stoneIDs {
		if sid <= 0 {
			return nil, fmt.Errorf("%w: invalid stone id %d", ErrSuperCatInvalidStone, sid)
		}
		stoneCfg, okStone := cfgMgr.GetIntensifyStone(sid)
		if !okStone || stoneCfg == nil || stoneCfg.Type != 100 || stoneCfg.Provide <= 0 {
			return nil, fmt.Errorf("%w: item %d is not a supercat intensify stone (type=100)", ErrSuperCatInvalidStone, sid)
		}
		stoneCounts[sid]++
		addExp += int64(stoneCfg.Provide)
		goldCost += int64(stoneCfg.Provide) * int64(stoneCost) / 1000
	}

	currencies, itemUpdates, err := s.deductSuperCatCostsLocked(uid, player, goldCost, stoneCounts, nil)
	if err != nil {
		return nil, err
	}

	oldCopy := *scb
	totalExp := int64(scb.Exp) + addExp
	curLv := scb.Enhanced
	for curLv < capLv {
		reqExp, _ := scCfgMgr.GetExpConfig(quality, curLv)
		if reqExp <= 0 || totalExp < int64(reqExp) {
			break
		}
		totalExp -= int64(reqExp)
		curLv++
	}
	if curLv >= capLv {
		curLv = capLv
		totalExp = 0
	}
	scb.Enhanced = curLv
	scb.Exp = int32(totalExp)
	scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()

	var updatedAG *model.ArmorGirl
	if scb.AgID != 0 {
		if ag, okAG := s.findPlayerArmorGirlLocked(uid, scb.AgID); okAG && ag != nil {
			ag.UpdateTime = s.nextArmorGirlUpdateTimeLocked()
			s.refreshCombatLocked(ag)
			agCopy := *ag
			updatedAG = &agCopy
		}
	}

	s.savePlayerLocked(uid)
	newCopy := *scb
	return &SuperCatUpLevelResult{
		OldBall:     &oldCopy,
		NewBall:     &newCopy,
		Currencies:  currencies,
		ItemUpdates: itemUpdates,
		UpdatedAG:   updatedAG,
	}, nil
}

// UpStarSuperCatBallFull 按原版 4057 规则完成超级猫球突破校验、材料/金币/同名狗粮扣减与任务埋点。
func (s *Store) UpStarSuperCatBallFull(uid, catBallID int32, consumedIDs []int32) (*SuperCatUpStarResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	player := s.players[uid]
	if player == nil {
		return nil, fmt.Errorf("%w: player %d not found", ErrSuperCatInvalidInput, uid)
	}
	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		return nil, fmt.Errorf("%w: player %d has no super cat balls", ErrSuperCatNotFound, uid)
	}
	scb := bucket[catBallID]
	if scb == nil {
		return nil, fmt.Errorf("%w: super cat ball %d not found for uid %d", ErrSuperCatNotFound, catBallID, uid)
	}

	scCfgMgr := config.GetSuperCatManager()
	scbCfg, ok := scCfgMgr.GetSuperCatBallConfig(scb.TableID)
	if !ok || scbCfg == nil {
		return nil, fmt.Errorf("%w: super cat ball config not found for tableId %d", ErrSuperCatInvalidInput, scb.TableID)
	}
	quality := scbCfg.Quality
	breachMatID, breachSelfNum := scCfgMgr.GetBreachConfig(quality, scb.Star)
	if breachSelfNum == -1 {
		return nil, fmt.Errorf("%w: super cat ball %d already at max star %d", ErrSuperCatStarMax, catBallID, scb.Star)
	}
	if breachSelfNum <= 0 {
		return nil, fmt.Errorf("%w: super cat ball star config missing quality=%d star=%d", ErrSuperCatInvalidInput, quality, scb.Star)
	}

	capLv := scCfgMgr.GetLevelCap(quality, scb.Star)
	if scb.Enhanced < capLv {
		return nil, fmt.Errorf("%w: enhanced %d < levelCap %d", ErrSuperCatLevelNotMax, scb.Enhanced, capLv)
	}
	if int32(len(consumedIDs)) != breachSelfNum {
		return nil, fmt.Errorf("%w: consumed fodder count %d != required %d", ErrSuperCatLackOfMaterial, len(consumedIDs), breachSelfNum)
	}

	seen := make(map[int32]bool, len(consumedIDs))
	for _, cid := range consumedIDs {
		if cid <= 0 || cid == catBallID || seen[cid] {
			return nil, fmt.Errorf("%w: invalid consumed cat ball id %d", ErrSuperCatInvalidInput, cid)
		}
		seen[cid] = true
		fodder := bucket[cid]
		if fodder == nil {
			return nil, fmt.Errorf("%w: consumed cat ball %d not found", ErrSuperCatNotFound, cid)
		}
		if fodder.Lock {
			return nil, fmt.Errorf("%w: consumed cat ball %d is locked", ErrSuperCatLocked, cid)
		}
		if fodder.AgID != 0 {
			return nil, fmt.Errorf("%w: consumed cat ball %d is worn", ErrSuperCatWorn, cid)
		}
		if fodder.TableID != scb.TableID || fodder.Star != 0 {
			return nil, fmt.Errorf("%w: consumed cat ball %d incompatible (table=%d star=%d, want table=%d star=0)", ErrSuperCatLackOfMaterial, cid, fodder.TableID, fodder.Star, scb.TableID)
		}
	}

	var costCfg *config.ItemCostConfig
	if breachMatID > 0 {
		growthCfg, gerr := config.GetAGGrowth()
		if gerr != nil || growthCfg == nil {
			return nil, fmt.Errorf("%w: ag growth config unavailable: %v", ErrSuperCatInvalidInput, gerr)
		}
		var okCost bool
		costCfg, okCost = growthCfg.ItemCost(breachMatID)
		if !okCost || costCfg == nil {
			return nil, fmt.Errorf("%w: breach itemcost %d missing", ErrSuperCatInvalidInput, breachMatID)
		}
	}

	currencies, itemUpdates, err := s.deductSuperCatCostsLocked(uid, player, 0, nil, costCfg)
	if err != nil {
		return nil, err
	}

	oldCopy := *scb
	for _, cid := range consumedIDs {
		delete(bucket, cid)
	}
	scb.Star++
	scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()

	s.recordTaskEventLocked(uid, TaskCounterSuperCatUpStar, 1)
	s.recomputeTaskProgressLocked(uid)
	s.savePlayerLocked(uid)

	newCopy := *scb
	usedCopy := append([]int32(nil), consumedIDs...)
	return &SuperCatUpStarResult{
		OldBall:     &oldCopy,
		NewBall:     &newCopy,
		UsedIDs:     usedCopy,
		Currencies:  currencies,
		ItemUpdates: itemUpdates,
	}, nil
}

// SavePlayerSuperCatBallForTest saves or overwrites a super cat ball for testing.
func (s *Store) SavePlayerSuperCatBallForTest(uid int32, scb *model.SuperCatBall) {
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.SuperCatBall)
		s.playerSuperCatBalls[uid] = bucket
	}
	s.raiseNextSuperCatBallID(scb.ID + 1)
	if scb.UpdateTime == "" {
		scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
	}
	cpy := *scb
	bucket[scb.ID] = &cpy
	s.savePlayerLocked(uid)
}

// SetSuperCatBallLock 切换超级猫球锁定状态（CmdID 4060）。
// 客户端只发 id（切换语义），服务端权威取反；实例不存在即失败；
// updateTime 严格递增并落盘，供 10011 增量把新 lock 带回客户端刷新图标。
func (s *Store) SetSuperCatBallLock(uid, catBallID int32) (*model.SuperCatBall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		return nil, fmt.Errorf("player %d has no super cat balls", uid)
	}
	scb := bucket[catBallID]
	if scb == nil {
		return nil, fmt.Errorf("super cat ball %d not found for uid %d", catBallID, uid)
	}

	scb.Lock = !scb.Lock
	scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
	s.savePlayerLocked(uid)

	cpy := *scb
	return &cpy, nil
}

// ToggleSuperCatBallMark 切换超级猫球星标（CmdID 4061）：mark 在 0/1 间取反。
// 客户端只发 id（切换语义），服务端权威决定结果；updateTime 严格递增并落盘，
// 供 10011 增量把 mark 带回（UISuperCatDetailTipsCtrl 仅 mark==1 时显示星标）。
func (s *Store) ToggleSuperCatBallMark(uid, catBallID int32) (*model.SuperCatBall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.migrateSuperCatBallsLocked(uid)

	bucket := s.playerSuperCatBalls[uid]
	if bucket == nil {
		return nil, fmt.Errorf("player %d has no super cat balls", uid)
	}
	scb := bucket[catBallID]
	if scb == nil {
		return nil, fmt.Errorf("super cat ball %d not found for uid %d", catBallID, uid)
	}

	if scb.Mark == 0 {
		scb.Mark = 1
	} else {
		scb.Mark = 0
	}
	scb.UpdateTime = s.nextSuperCatBallUpdateTimeLocked()
	s.savePlayerLocked(uid)

	cpy := *scb
	return &cpy, nil
}

// superCatBagSizeDefault 是 4062 扩容前 4055 推送一直使用的超级猫球背包容量。
const superCatBagSizeDefault int32 = 100

// SuperCatBagSize 返回超级猫球背包容量；老存档没有该字段（0）时按 100 兼容。
func (s *Store) SuperCatBagSize(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	player, ok := s.players[uid]
	if !ok || player == nil || player.SuperCatBagSize <= 0 {
		return superCatBagSizeDefault
	}
	return player.SuperCatBagSize
}

// CommitSuperCatBagExpansion 是 4062 超级猫球背包扩容：times 为购买份数，
// 每份 +step、上限 maximum，消耗 costs（Systemconfig 99900282 -> Itemcost 66003946）
// 与容量写入在同一把锁内一次落盘；任何校验失败都不改字段。
func (s *Store) CommitSuperCatBagExpansion(uid, times, step, maximum int32, costs []WorkshopCost) (WorkshopFailure, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player, ok := s.players[uid]
	if !ok || player == nil {
		return WorkshopPlayerMissing, 0
	}
	if times <= 0 || step <= 0 || maximum <= 0 {
		return WorkshopInvalid, 0
	}
	current := player.SuperCatBagSize
	if current <= 0 {
		current = superCatBagSizeDefault
	}
	next := int64(current) + int64(times)*int64(step)
	if next > int64(maximum) {
		return WorkshopInvalid, current
	}
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return WorkshopInvalid, current
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return WorkshopResourcesMissing, current
		}
	}
	if !s.deductWorkshopCostsLocked(uid, normalized) {
		return WorkshopResourcesMissing, current
	}
	player.SuperCatBagSize = int32(next)
	s.savePlayerLocked(uid)
	return WorkshopOK, int32(next)
}
