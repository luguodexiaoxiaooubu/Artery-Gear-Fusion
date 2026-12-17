package storage

// ============================================================================
// t5 日常作战：猫球难题（Catballproblem*）写操作入口层
// （由原 pve_catball.go 拆分：state / builder / actions）
// ============================================================================

import (
	"server/config"
	"server/model"
	"server/pb"
)

const catballMaxSquadSlots = 4

// catBallInMaintenanceLock 判断当前北京时间是否处于 CatballproblemgroupData.lockStartTime..lockEndTime 维护锁定窗内（默认 04:00-05:00 CST）。
func catBallInMaintenanceLock(group *config.CatballGroupConfig, now int64) bool {
	if group == nil {
		return false
	}
	startH, endH := group.LockStartTime, group.LockEndTime
	if startH == endH || startH < 0 || endH < 0 || startH >= 24 || endH > 24 {
		return false
	}
	hour := int32(config.UnixCST(now).Hour())
	if startH < endH {
		return hour >= startH && hour < endH
	}
	return hour >= startH || hour < endH
}

// catBallAddWinCount 累加胜场并按 CatballproblemgroupData.winSessionMax（默认 30）封顶。
func catBallAddWinCount(cb *model.PlayerCatBall, group *config.CatballGroupConfig, delta int32) {
	if cb == nil || delta <= 0 {
		return
	}
	if group != nil && group.WinSessionMax > 0 {
		if cb.WinCount >= group.WinSessionMax {
			return
		}
		if cb.WinCount+delta > group.WinSessionMax {
			cb.WinCount = group.WinSessionMax
			return
		}
	}
	cb.WinCount += delta
}

// CatBallGetCurProblem 处理 320003：预览目标难题的编队数据（不锁写 cb.CurProblemID）。
//
// 客户端 UICatBallProblemCtrl.lua:654-658 只在 errorCode==Success 时打开编队面板，
// 回包的 Problem 决定编队面板的全部参数（groupData.problemId/curLevelId/levelAGBeans…）。
// 仅在 320004 CatBallStart 真正开启第 1 场时才锁写 cb.CurProblemID，避免点进看一眼就锁死其他难度。
func (s *Store) CatBallGetCurProblem(uid int32, groupID, problemID int32) (*pb.Problem, error) {
	resolvedGroupID, resolvedProblemID, err := func() (int32, int32, error) {
		s.mu.Lock()
		defer s.mu.Unlock()

		now := catBallNowFn().Unix()
		cfgMgr := config.GetConfigManager()
		cb := s.catBallEnsureLocked(uid, now)
		if cb == nil {
			return 0, 0, ErrCatBallNoGroup
		}
		group, ok := cfgMgr.GetCatballGroup(cb.GroupID)
		if !ok || group == nil {
			return 0, 0, ErrCatBallNoGroup
		}
		if group.IsOpen == 0 {
			return 0, 0, ErrCatBallNotOpen
		}
		if catBallInMaintenanceLock(group, now) {
			return 0, 0, ErrCatBallMaintenance
		}
		if problemID == 0 {
			problemID = cb.CurProblemID
		}
		if problemID == 0 {
			problemID = group.Start
		}
		problem := cfgCatBallProblem(cfgMgr, problemID)
		if problem == nil {
			return 0, 0, ErrCatBallNoProblem
		}
		if !catBallIsProblemUnlockedLocked(cfgMgr, cb, cb.GroupID, problem.ID) {
			return 0, 0, ErrCatBallNoProblem
		}
		// 另一关正在进行中时不允许切入其他难题。
		if cb.CurProblemID != 0 && cb.CurProblemID != problem.ID && catBallRoundInProgress(cb.Levels[cb.CurProblemID]) {
			return 0, 0, ErrCatBallAlreadyInLevel
		}

		dirty := false
		// 若预览的是已完结且未开新轮的难题且今天还有余次，重置本轮子关状态使 CurLevelId=1 供预览。
		if lv := cb.Levels[problem.ID]; lv != nil && catBallRoundFinished(lv) && lv.State&catBallFlagRoundPaid == 0 {
			if cb.ChallengeNum < catBallChallengeLimit(group, cb) {
				catBallResetRoundLocked(cb, problem.ID)
				dirty = true
			}
		}
		if catBallEnsureEnemyLineupsLocked(cfgMgr, cb, problem, now) {
			dirty = true
		}
		if dirty {
			cb.UpdatedAt = now
			s.savePlayerLocked(uid)
		}
		return cb.GroupID, problem.ID, nil
	}()
	if err != nil {
		return nil, err
	}
	return s.BuildCatBallProblem(uid, resolvedGroupID, resolvedProblemID), nil
}

// CatBallStart 处理 320004 CatBallChoiceSection：严格校验编队、按轮扣次扣体力、锁写 CurProblemID 并记录出战阵容。
//
// 关键规则：
//   - 1 轮猫球难题共 3 个子关；只在「本轮尚未付费开打」时校验上限 (DefaultCount + BoughtNum) 并扣 1 次 + 扣 EventQuestCost 体力；
//   - 仅在真正开启第 1 场时锁写 cb.CurProblemID = problem.ID；同轮第 2、3 子关延续本轮，不重复扣次扣体力；
//   - 强制非空编队（1..4 人）、模板难度匹配（tpl.Type == problem.Strength）、战姬属于当日玩家可选池、
//     非零装备属于 tpl.EquipPreset、目标子关未打过（state == 0）、不复用本轮已用战姬、不触发 banAg 互斥、不超 6/3/3 稀有度上限。
func (s *Store) CatBallStart(uid int32, groupID, problemID, levelID int32, agList []*pb.CatBallAGFormation) (int32, int32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := catBallNowFn().Unix()
	cfgMgr := config.GetConfigManager()
	cb := s.catBallEnsureLocked(uid, now)
	if cb == nil {
		return 0, 0, ErrCatBallNoGroup
	}
	group, ok := cfgMgr.GetCatballGroup(cb.GroupID)
	if !ok || group == nil {
		return 0, 0, ErrCatBallNoGroup
	}
	if group.IsOpen == 0 {
		return 0, 0, ErrCatBallNotOpen
	}
	if catBallInMaintenanceLock(group, now) {
		return 0, 0, ErrCatBallMaintenance
	}
	if problemID == 0 {
		problemID = cb.CurProblemID
	}
	if problemID == 0 {
		problemID = group.Start
	}
	problem := cfgCatBallProblem(cfgMgr, problemID)
	if problem == nil {
		return 0, 0, ErrCatBallNoProblem
	}
	if !catBallIsProblemUnlockedLocked(cfgMgr, cb, cb.GroupID, problem.ID) {
		return 0, 0, ErrCatBallNoProblem
	}
	if cb.CurProblemID != 0 && cb.CurProblemID != problem.ID && catBallRoundInProgress(cb.Levels[cb.CurProblemID]) {
		return 0, 0, ErrCatBallAlreadyInLevel
	}

	lv := cb.Levels[problem.ID]
	startingNewRound := lv == nil || lv.State&catBallFlagRoundPaid == 0

	// 1) 新轮先校验次数上限（不得先清空已有终场记录再报次数耗尽）；继续轮校验目标子关未打过。
	if startingNewRound {
		limit := catBallChallengeLimit(group, cb)
		if cb.ChallengeNum >= limit {
			return 0, 0, ErrCatBallNoTimes
		}
		if levelID == 0 {
			levelID = 1
		}
		if levelID < 1 || levelID > catballLevelCount {
			return 0, 0, ErrCatBallNoProblem
		}
	} else {
		if levelID == 0 {
			levelID = CatBallCurLevelID(lv)
		}
		if levelID < 1 || levelID > catballLevelCount {
			return 0, 0, ErrCatBallNoProblem
		}
		if st, ok := catBallLevelState(lv, levelID); !ok || st != 0 {
			return 0, 0, ErrCatBallNoProblem
		}
	}

	// 2) 当日玩家可选战姬池（与 BuildCatBallProblem / BuildCatBallGroupPB 同源）。
	candidates := s.catBallCandidatePoolLocked(uid, group, problem, now)
	allowedAGs := make(map[int32]bool, len(candidates))
	for _, c := range candidates {
		if c.tpl != nil && c.tpl.AGid > 0 {
			allowedAGs[c.tpl.AGid] = true
		}
	}

	// 3) 验证上阵阵容（先于扣次扣费，避免参数非法白扣资源）。
	limit1, limit2, limit3 := int32(6), int32(3), int32(3)
	if group.PartakeLimit1 > 0 {
		limit1 = group.PartakeLimit1
	}
	if group.PartakeLimit2 > 0 {
		limit2 = group.PartakeLimit2
	}
	if group.PartakeLimit3 > 0 {
		limit3 = group.PartakeLimit3
	}
	var cnt1, cnt2, cnt3 int32
	addRareCount := func(agID int32) {
		switch catBallRareBucket(cfgMgr, agID) {
		case 1:
			cnt1++
		case 2:
			cnt2++
		default:
			cnt3++
		}
	}
	usedSet := make(map[int32]bool)
	if !startingNewRound {
		for _, id := range cb.UsedAGs {
			if id <= 0 || usedSet[id] {
				continue
			}
			usedSet[id] = true
			addRareCount(id)
		}
	}

	selected := make([]int32, 0, len(agList))
	chosenTpls := make([]*config.CatballStrengthConfig, 0, len(agList))
	activeTriples := make([]int32, 0, len(agList)*3)
	seenInSquad := make(map[int32]bool, len(agList))
	seenPos := make(map[int32]bool, catballMaxSquadSlots)
	for _, f := range agList {
		if f == nil || f.GetStrengthId() == 0 {
			continue
		}
		if len(selected) >= catballMaxSquadSlots {
			return 0, 0, ErrCatBallNoProblem
		}
		tpl, ok := cfgMgr.GetCatballStrength(f.GetStrengthId())
		if !ok || tpl == nil || tpl.AGid == 0 {
			return 0, 0, ErrCatBallNoProblem
		}
		if tpl.Type != problem.Strength {
			return 0, 0, ErrCatBallNoProblem
		}
		if !allowedAGs[tpl.AGid] {
			return 0, 0, ErrCatBallNoProblem
		}
		if usedSet[tpl.AGid] || seenInSquad[tpl.AGid] {
			return 0, 0, ErrCatBallNoProblem
		}
		if catBallHasAGConflict(chosenTpls, tpl.AGid) {
			return 0, 0, ErrCatBallNoProblem
		}
		addRareCount(tpl.AGid)
		if cnt1 > limit1 || cnt2 > limit2 || cnt3 > limit3 {
			return 0, 0, ErrCatBallNoProblem
		}
		equipID := f.GetEquipId()
		if equipID != 0 {
			if !CatBallEquipAllowedForStrength(tpl, equipID) {
				return 0, 0, ErrCatBallNoProblem
			}
		} else {
			equipID = catBallResolveEquipID(tpl, catBallSavedEquipLocked(cb, tpl.ID))
			if equipID == 0 {
				return 0, 0, ErrCatBallNoProblem
			}
		}
		pos := f.GetPosition()
		if pos < 0 || pos > catballMaxSquadSlots {
			return 0, 0, ErrCatBallNoProblem
		}
		if pos == 0 {
			for slot := int32(1); slot <= catballMaxSquadSlots; slot++ {
				if !seenPos[slot] {
					pos = slot
					break
				}
			}
		}
		if pos <= 0 || seenPos[pos] {
			return 0, 0, ErrCatBallNoProblem
		}
		seenPos[pos] = true
		seenInSquad[tpl.AGid] = true
		chosenTpls = append(chosenTpls, tpl)
		selected = append(selected, tpl.AGid)
		activeTriples = append(activeTriples, pos, tpl.ID, equipID)
	}
	if len(selected) == 0 {
		return 0, 0, ErrCatBallNoProblem
	}

	// 4) 仅在开启新一轮时预校验并扣除 EventQuestCost 体力 + ChallengeNum。
	if startingNewRound {
		for _, cost := range problem.EventQuestCost {
			if cost.ItemID <= 0 || cost.Count <= 0 {
				continue
			}
			if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
				if cost.ItemID == 1009 {
					return 0, 0, ErrCatBallPowerShort
				}
				return 0, 0, ErrCatBallCostShort
			}
		}
		for _, cost := range problem.EventQuestCost {
			if cost.ItemID <= 0 || cost.Count <= 0 {
				continue
			}
			if !s.deductCurrencyLocked(uid, cost.ItemID, cost.Count) {
				if cost.ItemID == 1009 {
					return 0, 0, ErrCatBallPowerShort
				}
				return 0, 0, ErrCatBallCostShort
			}
		}
		catBallResetRoundLocked(cb, problem.ID)
		delete(cb.Levels, catBallLastFinishedKey)
		if cb.Levels[problem.ID] == nil {
			cb.Levels[problem.ID] = &model.PlayerCatBallLevelAG{LevelID: problem.ID, State: 0, AGIDs: []int32{}}
		}
		lv = cb.Levels[problem.ID]
		cb.ChallengeNum++
		lv.State |= catBallFlagRoundPaid
	}

	cb.CurProblemID = problem.ID
	catBallEnsureEnemyLineupsLocked(cfgMgr, cb, problem, now)
	cb.Levels[catBallActiveSquadKey] = &model.PlayerCatBallLevelAG{
		LevelID: catBallActiveSquadKey,
		State:   levelID,
		AGIDs:   activeTriples,
	}
	cb.SelectedAGs = selected
	cb.ShowAGID = selected[0]
	cb.UpdatedAt = now
	s.savePlayerLocked(uid)
	return problem.BattleID, problem.ID, nil
}

// CatBallExtraBuy 处理 320002：买一次额外挑战次数（组配置 limitBuy 上限），并重置当前轮选关状态。
// 进行中轮次拒绝（ErrCatBallAlreadyInLevel → 31007）；仅当可用次数已用尽时允许购买。
func (s *Store) CatBallExtraBuy(uid int32, groupID int32) (*pb.CatBallProblemGroup, error) {
	if err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		now := catBallNowFn().Unix()
		cfgMgr := config.GetConfigManager()
		cb := s.catBallEnsureLocked(uid, now)
		if cb == nil {
			return ErrCatBallNoGroup
		}
		group, ok := cfgMgr.GetCatballGroup(cb.GroupID)
		if !ok || group == nil {
			return ErrCatBallNoGroup
		}
		if group.IsOpen == 0 {
			return ErrCatBallNotOpen
		}
		if catBallInMaintenanceLock(group, now) {
			return ErrCatBallMaintenance
		}
		if catBallAnyRoundInProgress(cfgMgr, cb) {
			return ErrCatBallAlreadyInLevel
		}
		if cb.BoughtNum >= group.LimitBuy {
			return ErrCatBallBuyLimit
		}
		if cb.ChallengeNum < catBallChallengeLimit(group, cb) {
			return ErrCatBallNoProblem
		}
		// 先全量校验余额，再原子扣款。
		for _, cost := range group.ItemCostID {
			if cost.ItemID <= 0 || cost.Count <= 0 {
				continue
			}
			if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
				return ErrCatBallCostShort
			}
		}
		for _, cost := range group.ItemCostID {
			if cost.ItemID <= 0 || cost.Count <= 0 {
				continue
			}
			if !s.deductCurrencyLocked(uid, cost.ItemID, cost.Count) {
				return ErrCatBallCostShort
			}
		}
		cb.BoughtNum++
		// 买次开启新一轮：清除上次完结记录、释放选关锁并重置各关本轮子关状态（保留通关解锁标记）。
		delete(cb.Levels, catBallLastFinishedKey)
		cb.CurProblemID = 0
		for _, pid := range cfgMgr.CatballProblems(cb.GroupID) {
			if pid != nil {
				catBallResetRoundLocked(cb, pid.ID)
			}
		}
		s.settleCatBallActiveSessionLocked(uid, 0)
		cb.UpdatedAt = now
		s.savePlayerLocked(uid)
		return nil
	}(); err != nil {
		return nil, err
	}
	return s.BuildCatBallGroupPB(uid), nil
}

// CatBallSettleResult 是 320005 的结算产物。
type CatBallSettleResult struct {
	IsWin     bool
	IsQuit    bool
	SectionID int32
	Rewards   []*pb.Reward
	CoinCount int32
	ShowID    int32
	NewGroup  *pb.CatBallProblemGroup
}

// CatBallSettle 处理 320005 CatBallSettleAccounts（猫球唯一结算入口）。
//
// 口径：
//   - 严检活跃战斗状态（cb.CurProblemID != 0 && lv.State&catBallFlagRoundPaid != 0 && catBallActiveSquadKey != nil），
//     否则返回 ErrCatBallNoActiveBattle，堵死未进战刷奖漏洞；
//   - 单场 WinReward/FailReward（1607 猫球币）权威入账并写入 res.CoinCount；第 1/2 子关 res.Rewards 为空切片；
//   - 第 3 子关整轮完结时：记 funType=98 任务计数 +1（无论胜负）、自动展开 Reward1..4 填入 res.Rewards、
//     清付费位、若 3 胜永久置 catBallFlagProblemCleared、记 catBallLastFinishedKey = problem.ID 并置 cb.CurProblemID = 0。
func (s *Store) CatBallSettle(uid int32, isQuit bool) (*CatBallSettleResult, error) {
	now := catBallNowFn().Unix()
	cfgMgr := config.GetConfigManager()

	res, err := func() (*CatBallSettleResult, error) {
		s.mu.Lock()
		defer s.mu.Unlock()

		cb := s.catBallEnsureLocked(uid, now)
		if cb == nil {
			return nil, ErrCatBallNoGroup
		}
		if cb.CurProblemID == 0 {
			return nil, ErrCatBallNoActiveBattle
		}
		problem := cfgCatBallProblem(cfgMgr, cb.CurProblemID)
		if problem == nil {
			return nil, ErrCatBallNoProblem
		}
		lv := cb.Levels[problem.ID]
		active := cb.Levels[catBallActiveSquadKey]
		if lv == nil || lv.State&catBallFlagRoundPaid == 0 || active == nil {
			return nil, ErrCatBallNoActiveBattle
		}

		// 同一写锁内原子核销 6021 胜利账本（防跨子关复用旧胜场，且无活跃战斗时不误消耗）。
		var wonID int32
		var won bool
		if !isQuit {
			if bySec, exists := s.lastWonBattle[uid]; exists {
				if bid, ok := bySec[problem.ID]; ok && bid == problem.BattleID {
					wonID = bid
					won = true
					delete(bySec, problem.ID)
					if len(bySec) == 0 {
						delete(s.lastWonBattle, uid)
					}
				}
			}
		}

		isWin := !isQuit && won && wonID == problem.BattleID
		levelID := int32(0)
		if active.State >= 1 && active.State <= catballLevelCount {
			if st, _ := catBallLevelState(lv, active.State); st == 0 {
				levelID = active.State
			}
		}
		if levelID < 1 {
			levelID = CatBallCurLevelID(lv)
		}
		if levelID < 1 {
			levelID = 1
		}

		// 1) 单场奖励（1607 猫球币）：权威入账并统计 CoinCount；不写入 res.Rewards（避免第 1/2 关提前弹终场宝箱）。
		var stageCosts []config.CatballItemCost
		if isWin {
			catBallMarkLevel(lv, levelID, 1)
			group, _ := cfgMgr.GetCatballGroup(cb.GroupID)
			catBallAddWinCount(cb, group, 1)
			stageCosts = problem.WinReward
		} else {
			catBallMarkLevel(lv, levelID, 2)
			stageCosts = problem.FailReward
		}
		stageGranted := s.catBallGrantItemCostsLocked(uid, cfgMgr, stageCosts, nil)
		coinCount := int32(0)
		for _, r := range stageGranted {
			if r != nil && r.GetDefId() == 1607 {
				coinCount += r.GetCount()
			}
		}

		// 2) 记录本子关出战战姬（同步进 usedAgIdList，并保留 showId 展示真源）。
		subAGs := append([]int32(nil), cb.SelectedAGs...)
		if len(subAGs) == 0 && len(active.AGIDs) >= 3 {
			for i := 0; i+2 < len(active.AGIDs); i += 3 {
				if tpl, ok := cfgMgr.GetCatballStrength(active.AGIDs[i+1]); ok && tpl != nil && tpl.AGid > 0 {
					subAGs = appendUniqueInt32(subAGs, tpl.AGid)
				}
			}
		}
		for _, id := range subAGs {
			cb.UsedAGs = appendUniqueInt32(cb.UsedAGs, id)
		}
		if len(subAGs) > 0 {
			subKey := catBallSublevelAGKey(problem.ID, levelID)
			cb.Levels[subKey] = &model.PlayerCatBallLevelAG{
				LevelID: subKey,
				State:   levelID,
				AGIDs:   subAGs,
			}
		}

		showID := s.catBallShowAGIDLocked(uid, cb, problem)
		delete(cb.Levels, catBallActiveSquadKey)
		cb.SelectedAGs = []int32{}
		s.settleCatBallActiveSessionLocked(uid, problem.ID)

		// 3) 第 3 子关整轮结束时：自动展开 Reward1..4 评价宝箱进 res.Rewards、按轮记 funType=98 +1、
		//    清付费位、3 胜置永久通关位、记最近完结难题并释放 CurProblemID=0。
		rewards := []*pb.Reward{}
		if catBallRoundFinished(lv) {
			lv.State &^= catBallFlagRoundPaid
			wins := catBallRoundWins(lv)
			if wins == catballLevelCount {
				lv.State |= catBallFlagProblemCleared
			}
			if lv.State&catBallFlagRoundRewarded == 0 {
				s.recordTaskEventLocked(uid, TaskCounterCatBallProblem, 1)
				chest := catBallChestForWins(problem, wins)
				rewards = s.catBallGrantItemCostsLocked(uid, cfgMgr, chest, nil)
				lv.State |= catBallFlagRoundRewarded
			}
			catBallSetLastFinishedLocked(cb, problem.ID)
			cb.CurProblemID = 0
		}

		cb.UpdatedAt = now
		s.savePlayerLocked(uid)

		return &CatBallSettleResult{
			IsWin:     isWin,
			IsQuit:    isQuit,
			SectionID: problem.ID,
			Rewards:   rewards,
			CoinCount: coinCount,
			ShowID:    showID,
		}, nil
	}()
	if err != nil {
		return nil, err
	}
	res.NewGroup = s.BuildCatBallGroupPB(uid)
	return res, nil
}

// CatBallClaimWinReward 处理 320006：胜场达到 winSessionDemand 时自动展开 winSessionReward(60000711) 并发放。
func (s *Store) CatBallClaimWinReward(uid int32) ([]*pb.Reward, int32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := catBallNowFn().Unix()
	cfgMgr := config.GetConfigManager()
	cb := s.catBallEnsureLocked(uid, now)
	if cb == nil {
		return nil, 0, ErrCatBallNoGroup
	}
	group, ok := cfgMgr.GetCatballGroup(cb.GroupID)
	if !ok || group == nil {
		return nil, 0, ErrCatBallNoGroup
	}
	if group.WinSessionDemand <= 0 || cb.WinCount < group.WinSessionDemand {
		return nil, cb.WinCount, ErrCatBallNoWinReward
	}
	rewards := s.catBallGrantItemCostsLocked(uid, cfgMgr, group.WinSessionReward, nil)
	cb.WinCount -= group.WinSessionDemand
	cb.RewardWinCount = cb.WinCount
	cb.WinRewardClaimed = true
	cb.UpdatedAt = now
	s.savePlayerLocked(uid)
	return rewards, cb.WinCount, nil
}

// CatBallSkip 处理 320007 CatBallSkipCouponSettle：
// 校验该难度已 3 胜通关（catBallProblemIsCleared，否则 ErrCatBallNotCleared → 31008）、无进行中轮次、
// 限次、扣券（1612）、扣体力、发 3×WinReward + 自动展开的 Reward1、记 funType=98 +1、WinCount+3（封顶 winSessionMax）、
// 记 catBallLastFinishedKey = problem.ID 并释放 cb.CurProblemID = 0。
func (s *Store) CatBallSkip(uid int32, groupID, problemID int32) ([]*pb.Reward, int32, *pb.CatBallProblemGroup, error) {
	now := catBallNowFn().Unix()
	cfgMgr := config.GetConfigManager()

	rewards, winCount, err := func() ([]*pb.Reward, int32, error) {
		s.mu.Lock()
		defer s.mu.Unlock()

		cb := s.catBallEnsureLocked(uid, now)
		if cb == nil {
			return nil, 0, ErrCatBallNoGroup
		}
		group, ok := cfgMgr.GetCatballGroup(cb.GroupID)
		if !ok || group == nil {
			return nil, 0, ErrCatBallNoGroup
		}
		if group.IsOpen == 0 {
			return nil, 0, ErrCatBallNotOpen
		}
		if catBallInMaintenanceLock(group, now) {
			return nil, 0, ErrCatBallMaintenance
		}
		if problemID == 0 {
			problemID = cb.CurProblemID
		}
		if problemID == 0 {
			problemID = group.Start
		}
		problem := cfgCatBallProblem(cfgMgr, problemID)
		if problem == nil {
			return nil, 0, ErrCatBallNoProblem
		}
		if !catBallIsProblemUnlockedLocked(cfgMgr, cb, cb.GroupID, problem.ID) {
			return nil, 0, ErrCatBallNoProblem
		}
		if catBallAnyRoundInProgress(cfgMgr, cb) {
			return nil, 0, ErrCatBallAlreadyInLevel
		}

		lv := cb.Levels[problem.ID]
		if !catBallProblemIsCleared(lv) {
			return nil, 0, ErrCatBallNotCleared
		}
		limit := catBallChallengeLimit(group, cb)
		if cb.ChallengeNum >= limit {
			return nil, 0, ErrCatBallNoTimes
		}

		skipItem := group.SkipItmeID
		if skipItem <= 0 || s.itemCountLocked(uid, skipItem) < 1 {
			return nil, 0, ErrCatBallNoSkipItem
		}

		// 全量预校验 EventQuestCost 体力余额（绝不先扣券再因缺体力报错）。
		for _, cost := range problem.EventQuestCost {
			if cost.ItemID <= 0 || cost.Count <= 0 {
				continue
			}
			if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
				if cost.ItemID == 1009 {
					return nil, 0, ErrCatBallPowerShort
				}
				return nil, 0, ErrCatBallCostShort
			}
		}

		// 原子扣券 + 扣体力 + 扣挑战次数。
		s.takeItemLocked(uid, skipItem, 1)
		for _, cost := range problem.EventQuestCost {
			if cost.ItemID <= 0 || cost.Count <= 0 {
				continue
			}
			if !s.deductCurrencyLocked(uid, cost.ItemID, cost.Count) {
				if cost.ItemID == 1009 {
					return nil, 0, ErrCatBallPowerShort
				}
				return nil, 0, ErrCatBallCostShort
			}
		}
		cb.ChallengeNum++

		catBallResetRoundLocked(cb, problem.ID)
		if cb.Levels[problem.ID] == nil {
			cb.Levels[problem.ID] = &model.PlayerCatBallLevelAG{LevelID: problem.ID, State: 0, AGIDs: []int32{}}
		}
		lv = cb.Levels[problem.ID]
		for i := int32(1); i <= catballLevelCount; i++ {
			catBallMarkLevel(lv, i, 1)
		}
		lv.State |= catBallFlagProblemCleared | catBallFlagRoundRewarded
		s.recordTaskEventLocked(uid, TaskCounterCatBallProblem, 1)
		catBallAddWinCount(cb, group, catballLevelCount)
		catBallSetLastFinishedLocked(cb, problem.ID)
		cb.CurProblemID = 0
		s.settleCatBallActiveSessionLocked(uid, 0)

		combined := make([]config.CatballItemCost, 0, len(problem.WinReward)*catballLevelCount+len(problem.Reward1))
		for i := 0; i < catballLevelCount; i++ {
			combined = append(combined, problem.WinReward...)
		}
		combined = append(combined, problem.Reward1...)
		rewards := s.catBallGrantItemCostsLocked(uid, cfgMgr, combined, nil)

		cb.UpdatedAt = now
		s.savePlayerLocked(uid)
		return rewards, cb.WinCount, nil
	}()
	if err != nil {
		return nil, 0, nil, err
	}
	groupPB := s.BuildCatBallGroupPB(uid)
	return rewards, winCount, groupPB, nil
}

// CatBallSaveEquipAG 处理 320001 SaveCatBallEquipAG：校验非零 equipID 属于 tpl.EquipPreset，
// 仅持久化到 cb.Levels[catBallSavedEquipKey]（严禁污染 cb.SelectedAGs），并回算后 ArmorGirlInfo。
func (s *Store) CatBallSaveEquipAG(uid int32, agID, equipID, strengthID int32) (*pb.ArmorGirlInfo, error) {
	now := catBallNowFn().Unix()
	cfgMgr := config.GetConfigManager()

	tpl, ok := cfgMgr.GetCatballStrength(strengthID)
	if !ok || tpl == nil {
		return nil, ErrCatBallNoProblem
	}
	if !CatBallEquipAllowedForStrength(tpl, equipID) {
		return nil, ErrCatBallNoProblem
	}

	if err := func() error {
		s.mu.Lock()
		defer s.mu.Unlock()

		cb := s.catBallEnsureLocked(uid, now)
		if cb == nil {
			return ErrCatBallNoGroup
		}
		if equipID != 0 {
			catBallSaveEquipChoiceLocked(cb, tpl.ID, equipID)
		}
		cb.UpdatedAt = now
		s.savePlayerLocked(uid)
		return nil
	}(); err != nil {
		return nil, err
	}

	agInfo := s.CatBallStrengthArmorGirlInfoWithEquip(uid, tpl, equipID)
	if agInfo == nil {
		return nil, ErrCatBallNoProblem
	}
	return agInfo, nil
}
