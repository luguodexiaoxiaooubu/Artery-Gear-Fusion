package storage

// ============================================================================
// t5 日常作战：热熔裂缝 / 属性塔（三色塔）/ 猫球难题 —— 存储层每日刷新与初始化
//
// 真源：
//   - client_dump/lua/Game/Excel/SpiregroupData_Xls.lua  [2]=热熔裂缝(102 层, time=3)、
//     [1001]/[1002]/[1003]=属性塔普通组(floorLimit=3, unlockDay)、[1101]/[1102]/[1006]=困难组(open=0)
//   - client_dump/lua/Game/Excel/CatballproblemgroupData_Xls.lua [1]
//     defaultCount=1 / limitBuy=1 / leves={1,2,3} / winSessionDemand=15 / winSessionMax=30
//
// 客户端硬约束：
//   - client_dump/lua/Data/PveDataManager.lua:726-739 GetTowerDisplayData = clearCount+1
//     ⇒ 2005 的 Spires 必须「按配表顺序、从头连续 clear」
//   - client_dump/lua/UI/UITower/UITowerCtrl.lua:281-324 Time==0 会显示
//     「策划为了测试临时改的不刷新」⇒ Time 必须是下一次刷新的真实时间点
//   - client_dump/lua/Data/PveDataManager.lua:204-208 catBallGroup 必须带 curProblemId
//     否则整块被丢弃、日常作战页入口直接隐藏
// ============================================================================

import (
	"time"

	"server/config"
	"server/model"
)

// dailyResetHour 是日常作战的刷新小时（与 handler.nextDailyRefreshUnix 的 05:00 同源）。
const dailyResetHour = 5

// nextDailyResetUnix 返回 now 之后的下一个北京时间 05:00 的 Unix 秒。
func nextDailyResetUnix(now int64) int64 {
	t := config.UnixCST(now)
	next := time.Date(t.Year(), t.Month(), t.Day(), dailyResetHour, 0, 0, 0, config.CSTLocation())
	if !next.After(t) {
		next = next.Add(24 * time.Hour)
	}
	return next.Unix()
}

// nextMonthlyResetUnix 返回 now 之后的下一个「每月 1 日 05:00 CST」的 Unix 秒。
// 热熔裂缝（SpiregroupData[2]）按 Help_content_100802 desc2/desc3 在每月 1 日自我修复重置。
func nextMonthlyResetUnix(now int64) int64 {
	loc := config.CSTLocation()
	t := config.UnixCST(now)
	first := time.Date(t.Year(), t.Month(), 1, dailyResetHour, 0, 0, 0, loc)
	if t.Before(first) {
		return first.Unix()
	}
	return time.Date(t.Year(), t.Month()+1, 1, dailyResetHour, 0, 0, 0, loc).Unix()
}

// spireMonthKey 返回以「每月 1 日 05:00 CST」为月界线的业务月份键（Year*100+Month）。
func spireMonthKey(ts int64) int32 {
	t := config.UnixCST(ts).Add(-time.Duration(dailyResetHour) * time.Hour)
	return int32(t.Year())*100 + int32(t.Month())
}

// EnsureT5PveAt 在指定时间戳下执行日常/月度 PVE 刷新（供测试确定性验证跨月/跨日重置）。
func (s *Store) EnsureT5PveAt(uid int32, now int64) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	if pve.UID == 0 {
		pve.UID = uid
	}
	changed := s.ensureT5PveWithCatBallLocked(pve, now, now)
	if changed {
		s.savePlayerLocked(uid)
	}
	return changed
}

// applySpireMonthlyResetLocked 按「每月 1 日 05:00 CST」执行热熔裂缝自我修复重置与回退 10 层扫荡：
//   - 老存档若仍在同一业务月内但沿用了旧日切 Time，只升级 Time 到下月 1 日 05:00，不误清空本月进度（幂等安全）；
//   - 真正跨月时，按上期通关层数回退 10 层：rollback = max(0, prevCleared - 10)；
//   - ClearFloors 保留前 rollback 层，RewardedFloors 清空（使客户端 UITowerCtrl.Init 触发 2011 RaidSpire 发放扫荡奖励），
//     MopUpFloor 记为扫荡末层（无扫荡时为 0），CurrentFloor/MaxFloor 指向下一个待挑战层。
func applySpireMonthlyResetLocked(cfg *config.ConfigManager, sp *model.PlayerSpire, now int64) bool {
	if sp == nil {
		return false
	}
	curMonth := spireMonthKey(now)
	lastRef := sp.DailyResetTime
	if lastRef <= 0 {
		lastRef = sp.UpdatedAt
	}
	crossedMonth := false
	if lastRef > 0 {
		lastMonth := spireMonthKey(lastRef)
		if curMonth < lastMonth {
			return false
		}
		crossedMonth = curMonth > lastMonth
	} else if sp.Time > 0 && sp.Time <= now {
		crossedMonth = spireMonthKey(sp.Time-1) < curMonth
	}

	nextReset := nextMonthlyResetUnix(now)
	if !crossedMonth {
		changed := false
		if sp.Time <= now || sp.Time < nextReset {
			sp.Time = nextReset
			changed = true
		}
		if sp.DailyResetTime <= 0 {
			sp.DailyResetTime = now
			changed = true
		}
		return changed
	}

	var leves []int32
	if cfg != nil {
		leves = cfg.SpireGroupLeves(config.SpireGroupHeatCrack)
	}
	clearedSet := int32Set(sp.ClearFloors)
	prevCleared := 0
	for i, fid := range leves {
		if clearedSet[fid] {
			prevCleared = i + 1
		}
	}
	rollback := prevCleared - 10
	if rollback < 0 {
		rollback = 0
	}
	start := heatCrackStartFloor(cfg)
	if rollback == 0 || len(leves) == 0 {
		sp.ClearFloors = []int32{}
		sp.RewardedFloors = []int32{}
		sp.MopUpFloor = 0
		sp.CurrentFloor = start
		sp.MaxFloor = start
	} else {
		if rollback > len(leves) {
			rollback = len(leves)
		}
		sp.ClearFloors = append([]int32(nil), leves[:rollback]...)
		sp.RewardedFloors = []int32{}
		sp.MopUpFloor = leves[rollback-1]
		nextFloor := leves[rollback-1]
		if rollback < len(leves) {
			nextFloor = leves[rollback]
		}
		sp.CurrentFloor = nextFloor
		sp.MaxFloor = nextFloor
	}
	sp.IsDailyRaided = false
	sp.DailyResetTime = now
	sp.Time = nextReset
	sp.UpdatedAt = now
	return true
}

// ensureT5PveLocked 给旧存档补齐 t5 新增字段并执行每日刷新。
// 返回 true 表示状态被修改过（调用方负责 saveLocked）。
func (s *Store) ensureT5PveLocked(state *model.PlayerPveState, now int64) bool {
	return s.ensureT5PveWithCatBallLocked(state, now, catBallNowFn().Unix())
}

func (s *Store) ensureT5PveWithCatBallLocked(state *model.PlayerPveState, now, catNow int64) bool {
	if state == nil {
		return false
	}
	changed := false
	cfg := config.GetConfigManager()

	// --- 1. 热熔裂缝 ---
	if state.Spire == nil {
		start := heatCrackStartFloor(cfg)
		state.Spire = &model.PlayerSpire{
			CurrentFloor:   start,
			MaxFloor:       start,
			MopUpFloor:     0,
			ClearFloors:    []int32{},
			RewardedFloors: []int32{},
			DailyResetTime: now,
			Time:           nextMonthlyResetUnix(now),
			UpdatedAt:      now,
		}
		changed = true
	}
	sp := state.Spire
	if sp.ClearFloors == nil {
		sp.ClearFloors = []int32{}
		changed = true
	}
	if sp.RewardedFloors == nil {
		sp.RewardedFloors = []int32{}
		changed = true
	}
	if restoreHeatCrackNextFloor(cfg, sp) {
		changed = true
	}
	if applySpireMonthlyResetLocked(cfg, sp, now) {
		changed = true
	}

	// --- 2. 属性塔（三色塔）---
	normal, _ := cfg.ThreeColorTowerGroups()
	if len(normal) > 0 {
		if state.ThreeColorTowers == nil {
			state.ThreeColorTowers = map[int32]*model.PlayerThreeColorTower{}
			changed = true
		}
		for _, gid := range normal {
			tw, ok := state.ThreeColorTowers[gid]
			if !ok || tw == nil {
				tw = &model.PlayerThreeColorTower{
					GroupID:     gid,
					ClearFloors: []int32{},
					Times:       threeColorMaxTimes(cfg, gid),
					RefreshTime: nextDailyResetUnix(now),
					UpdatedAt:   now,
				}
				state.ThreeColorTowers[gid] = tw
				changed = true
				continue
			}
			if tw.ClearFloors == nil {
				tw.ClearFloors = []int32{}
				changed = true
			}
			if tw.RefreshTime <= 0 || tw.RefreshTime <= now {
				// Times 语义来自 SpiregroupData.floorLimit（三色塔每组 3 次）。
				tw.Times = threeColorMaxTimes(cfg, gid)
				tw.RefreshTime = nextDailyResetUnix(now)
				tw.UpdatedAt = now
				changed = true
			}
		}
	}

	// --- 3. 猫球难题 ---
	// 使用与 pve_catball_actions.go / pve_catball_builder.go 一致的猫球时间源 catNow，
	// 防止 GetPlayerPveState 的 time.Now() 与测试注入时钟产生跨日分裂。
	groupID := cfg.CatballDefaultGroupID()
	if groupID != 0 {
		if state.CatBall == nil {
			state.CatBall = newDefaultCatBall(cfg, groupID, catNow)
			changed = true
		} else if state.CatBall.RefreshTime <= 0 || state.CatBall.RefreshTime <= catNow {
			uid := state.UID
			if uid == 0 {
				for k, v := range s.playerPveStates {
					if v == state {
						uid = k
						state.UID = k
						break
					}
				}
			}
			s.resetCatBallDailyLocked(uid, cfg, state.CatBall, catNow)
			changed = true
		}
		if state.CatBall.Levels == nil {
			state.CatBall.Levels = map[int32]*model.PlayerCatBallLevelAG{}
			changed = true
		}
		// 补齐配表里所有关卡（CatballproblemgroupData.leves = {1,2,3}）。
		for _, pid := range cfg.CatballProblems(groupID) {
			if _, ok := state.CatBall.Levels[pid.ID]; !ok {
				state.CatBall.Levels[pid.ID] = &model.PlayerCatBallLevelAG{
					LevelID: pid.ID,
					State:   0,
					AGIDs:   []int32{},
				}
				changed = true
			}
		}
	}

	return changed
}

// An older sweep could overwrite the next floor with the floor it paid out.
// Recover the cursor from actual heat crack clears and their configured exits.
func restoreHeatCrackNextFloor(cfg *config.ConfigManager, spire *model.PlayerSpire) bool {
	if spire.CurrentFloor >= spire.MaxFloor {
		return false
	}
	next := spire.CurrentFloor
	for _, cleared := range spire.ClearFloors {
		floor, ok := cfg.GetSpireData(cleared)
		if !ok || floor == nil || floor.Group != config.SpireGroupHeatCrack {
			continue
		}
		next = maxInt32(next, spinnerNextFloor(cfg, cleared, floor))
	}
	if next == spire.CurrentFloor {
		return false
	}
	spire.CurrentFloor = next
	spire.MaxFloor = maxInt32(spire.MaxFloor, next)
	spire.MopUpFloor = maxInt32(spire.MopUpFloor, next)
	return true
}

// heatCrackStartFloor 返回热熔裂缝首层 id（SpiregroupData[2].start=1001）。
// 配表缺失时返回 0，调用方仍会正常下发空 ClearFloors（客户端按 clearCount+1 显示第 1 层）。
func heatCrackStartFloor(cfg *config.ConfigManager) int32 {
	g, ok := cfg.GetSpireGroup(config.SpireGroupHeatCrack)
	if !ok || g == nil {
		return 0
	}
	if g.Start != 0 {
		return g.Start
	}
	leves := cfg.SpireGroupLeves(config.SpireGroupHeatCrack)
	if len(leves) > 0 {
		return leves[0]
	}
	return 0
}

// threeColorMaxTimes 返回三色塔某组每日次数上限（SpiregroupData.floorLimit）。
func threeColorMaxTimes(cfg *config.ConfigManager, groupID int32) int32 {
	g, ok := cfg.GetSpireGroup(groupID)
	if !ok || g == nil || g.FloorLimit <= 0 {
		return 3
	}
	return g.FloorLimit
}

// newDefaultCatBall 按配表建猫球难题初始进度。
//
// 客户端真源：
//   - PveDataManager.lua:204-208 判 `if msg.catBallGroup.curProblemId then`：Lua 中 0 为真，
//     proto.Int32(0) 正常入库；
//   - UICatBallProblemCtrl.lua:88-140 在 curProblemId==0 时按 catBallProblemList[i].isUnlock 放开全部已解锁难度，
//     仅当 curProblemId~=0 时才锁死其他难度。因此初始与完结后 CurProblemID 必须为 0。
func newDefaultCatBall(cfg *config.ConfigManager, groupID int32, now int64) *model.PlayerCatBall {
	cb := &model.PlayerCatBall{
		GroupID:          groupID,
		CurProblemID:     0,
		Levels:           map[int32]*model.PlayerCatBallLevelAG{},
		SelectedAGs:      []int32{},
		UsedAGs:          []int32{},
		WinRewardClaimed: false,
		RewardWinCount:   0,
		RefreshTime:      nextDailyResetUnix(now),
		UpdatedAt:        now,
	}
	for _, pid := range cfg.CatballProblems(groupID) {
		cb.Levels[pid.ID] = &model.PlayerCatBallLevelAG{LevelID: pid.ID, State: 0, AGIDs: []int32{}}
	}
	return cb
}

// resetCatBallDailyLocked 执行猫球难题的每日重置：
//  1. 04:00 维护/跨日补发：若存在已付费但未打完 3 子关且未发轮次宝箱的进行中轮次，
//     按当前已得胜场数 wins 查 Reward1..4 展开真实奖励，经 CatballproblemgroupData.compensateMail（Mail 208）
//     幂等补发补偿邮件；
//  2. 永久保留各难题的 catBallFlagProblemCleared（通关解锁下一难度与扫荡前置位）、
//     累计胜场 WinCount（跨日累计宝箱进度，UICatBallProblemCtrl.lua:31-33,627-652）与
//     catBallSavedEquipKey（玩家保存的装备偏好）；
//  3. 仅清除本轮子关状态位、付费位、发奖位、每日敌方阵容缓存、catBallLastFinishedKey、
//     catBallActiveSquadKey、ChallengeNum=0、BoughtNum=0、CurProblemID=0、UsedAGs=[]、SelectedAGs=[]。
func (s *Store) resetCatBallDailyLocked(uid int32, cfg *config.ConfigManager, cb *model.PlayerCatBall, now int64) {
	if cb == nil {
		return
	}
	if cb.Levels == nil {
		cb.Levels = map[int32]*model.PlayerCatBallLevelAG{}
	}
	groupID := cb.GroupID
	if groupID == 0 && cfg != nil {
		groupID = cfg.CatballDefaultGroupID()
		cb.GroupID = groupID
	}

	// 1) 未完结已付费轮次补发 Mail 208 补偿邮件（幂等：发前先置 catBallFlagRoundRewarded 并清付费位）。
	if s != nil && cfg != nil && uid > 0 && s.players[uid] != nil {
		if group, ok := cfg.GetCatballGroup(groupID); ok && group != nil && group.CompensateMail > 0 {
			for _, prob := range cfg.CatballProblems(groupID) {
				if prob == nil {
					continue
				}
				lv := cb.Levels[prob.ID]
				if lv == nil || lv.State&catBallFlagRoundPaid == 0 || catBallRoundFinished(lv) || lv.State&catBallFlagRoundRewarded != 0 {
					continue
				}
				wins := catBallRoundWins(lv)
				chest := catBallChestForWins(prob, wins)
				attachments := catBallMailAttachmentsFromCosts(cfg, chest, nil)
				lv.State |= catBallFlagRoundRewarded
				lv.State &^= catBallFlagRoundPaid
				if len(attachments) > 0 {
					s.deliverCatBallCompensateMailLocked(uid, cfg, group.CompensateMail, attachments, now)
				}
			}
		}
	}

	// 2) 清本轮与当日临时状态，保留 catBallFlagProblemCleared 解锁位、WinCount 与装备偏好。
	cb.ChallengeNum = 0
	cb.BoughtNum = 0
	cb.CurProblemID = 0
	cb.UsedAGs = []int32{}
	cb.SelectedAGs = []int32{}
	cb.RefreshTime = nextDailyResetUnix(now)
	cb.UpdatedAt = now
	for k, lv := range cb.Levels {
		if k > 0 {
			if lv != nil {
				lv.State &= catBallFlagProblemCleared
				lv.AGIDs = []int32{}
			}
			continue
		}
		if k == catBallSavedEquipKey {
			continue
		}
		delete(cb.Levels, k)
	}
	s.settleCatBallActiveSessionLocked(uid, 0)
}

// deliverCatBallCompensateMailLocked 向指定玩家投递猫球难题跨日未完轮次补偿邮件（MailData 208）。
// 调用方须持有 s.mu 写锁。
func (s *Store) deliverCatBallCompensateMailLocked(uid int32, cfg *config.ConfigManager, mailTemplateID int32, attachments []*model.PlayerItem, now int64) {
	if s == nil || uid <= 0 || len(attachments) == 0 || s.players[uid] == nil {
		return
	}
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	var maxMailID int32 = 100000
	for _, m := range s.playerMails[uid] {
		if m != nil && m.ID > maxMailID {
			maxMailID = m.ID
		}
	}
	title := "猫球难题轮次奖励补发"
	content := "亲爱的指挥官：\n附件中为您在上一轮猫球难题中未领取的奖励，请及时领取。"
	from := "《机动战姬：聚变》运营团队"
	expire := now + mailMaxAgeSeconds
	if cfg != nil && mailTemplateID > 0 {
		if mc, ok := cfg.GetMail(mailTemplateID); ok && mc != nil {
			if mc.Title != "" {
				title = mc.Title
			}
			if mc.Content != "" {
				content = mc.Content
			}
			if mc.From != "" {
				from = mc.From
			}
			if mc.TimeLimit > 0 {
				expire = now + int64(mc.TimeLimit)*3600
			}
		}
	}
	mail := &model.PlayerMail{
		ID:      maxMailID + 1,
		Type:    0,
		MailID:  mailTemplateID,
		Start:   int32(now),
		Time:    int32(expire),
		Status:  0,
		Receive: 0,
		Rewards: attachments,
		Title:   title,
		Content: content,
		From:    from,
	}
	s.playerMails[uid] = append(s.playerMails[uid], mail)
	s.enforceMailboxGovernanceLocked(uid, now)
}
