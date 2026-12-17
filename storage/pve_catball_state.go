package storage

// ============================================================================
// t5 日常作战：猫球难题（Catballproblem*）状态与规则辅助层
// （由原 pve_catball.go 拆分：state / builder / actions）
// ============================================================================

import (
	"fmt"
	mathrand "math/rand"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// catballLevelCount 是每关的子关卡数。
//
// CatballproblemData 没有显式字段，但客户端
// UICatBallProblemCtrl.lua:169-183 / :311-334 恒遍历 levelAgIdInfoList[1..3]，
// 且 CatballproblemequipData 的站位 propId 恒 3 项（pos1..3），故真源是 3。
const catballLevelCount = 3

const (
	// 存档 PlayerCatBallLevelAG.State 位布局（兼容旧 1..3 胜利位 / 9..11 失败位）：
	//   bits 1..3  : 子关 1..3 本轮胜利
	//   bits 9..11 : 子关 1..3 本轮失败
	//   bit 16     : 本轮已扣除 ChallengeNum 与 EventQuestCost（防止第 2/3 子关重复扣次/扣体力）
	//   bit 17     : 该难题曾三子关全胜通关（永久解锁下一难度与开启扫荡，跨 ExtraBuy 与跨日重置保留）
	//   bit 18     : 本轮三子关结束的评价宝箱(reward1..4)已发放（防重发）
	catBallFlagRoundPaid      int32 = 1 << 16
	catBallFlagProblemCleared int32 = 1 << 17
	catBallFlagRoundRewarded  int32 = 1 << 18

	// 复用 cb.Levels 的保留负键持久化附加状态（不改 model.PlayerCatBall 结构体）：
	catBallActiveSquadKey      int32 = -1   // 当前进图子关(State)与选定阵容 [pos,strengthId,equipId,...](AGIDs)
	catBallLastFinishedKey     int32 = -2   // 当日最近完结的 problemID(State)，供 CurProblemID==0 展示终场结果与购买提示；次日/ExtraBuy/开新轮清除
	catBallSavedEquipKey       int32 = -3   // 320001 保存的装备选择 [strengthId,equipId,...](AGIDs)（跨日保留）
	catBallEnemyLineupBaseKey  int32 = -100 // 旧按难题分桶缓存（-100 - problemID*10 - subLevel），已废弃并在写入新组级缓存时清理
	catBallSublevelAGBaseKey   int32 = -200 // -200 - problemID*10 - subLevel -> 本子关出战 AG tableId
	catBallDailyEnemyAGBaseKey int32 = -300 // -300 - groupID*10 - subLevel -> State=dayKey, AGIDs=4 个敌方 AG TableID（同日全难度共享）
)

// CatBallProgress 取（并按需初始化）玩家猫球进度。
func (s *Store) CatBallProgress(uid int32) *model.PlayerCatBall {
	pve := s.GetPlayerPveState(uid)
	if pve == nil {
		return nil
	}
	return pve.CatBall
}

// catBallEnsureLocked 在持锁路径里取猫球进度（找不到时按配表建，跨日时自动执行日切与补偿邮件）。
func (s *Store) catBallEnsureLocked(uid int32, now int64) *model.PlayerCatBall {
	pve := s.playerPveStates[uid]
	if pve == nil {
		return nil
	}
	if pve.UID == 0 {
		pve.UID = uid
	}
	cfg := config.GetConfigManager()
	changed := false
	if pve.CatBall == nil {
		gid := cfg.CatballDefaultGroupID()
		if gid == 0 {
			return nil
		}
		pve.CatBall = newDefaultCatBall(cfg, gid, now)
		changed = true
	} else if pve.CatBall.RefreshTime <= 0 || pve.CatBall.RefreshTime <= now {
		s.resetCatBallDailyLocked(uid, cfg, pve.CatBall, now)
		changed = true
	}
	if pve.CatBall.Levels == nil {
		pve.CatBall.Levels = map[int32]*model.PlayerCatBallLevelAG{}
		changed = true
	}
	groupID := pve.CatBall.GroupID
	if groupID == 0 {
		groupID = cfg.CatballDefaultGroupID()
		pve.CatBall.GroupID = groupID
	}
	for _, pid := range cfg.CatballProblems(groupID) {
		if pid == nil {
			continue
		}
		if _, ok := pve.CatBall.Levels[pid.ID]; !ok {
			pve.CatBall.Levels[pid.ID] = &model.PlayerCatBallLevelAG{
				LevelID: pid.ID,
				State:   0,
				AGIDs:   []int32{},
			}
			changed = true
		}
	}
	if changed {
		s.savePlayerLocked(uid)
	}
	return pve.CatBall
}

// settleCatBallActiveSessionLocked 将玩家当前猫球活跃 BattleSession 标记为 BattleSessionSettled，
// 清除 MapCarryover 并同步内存索引 s.battleSessions，避免 320005 结算或跨日重置后残留未结算猫球会话
// 被后续 6001(sectionId=0) 误当作断线重连拉回猫球关卡。
// problemID > 0 时仅匹配对应猫球难题（或 SectionID==0）；problemID == 0 时匹配任意猫球会话。
// 调用方须持有 s.mu 写锁。
func (s *Store) settleCatBallActiveSessionLocked(uid int32, problemID int32) {
	if s == nil || uid <= 0 {
		return
	}
	pve := s.playerPveStates[uid]
	if pve == nil || pve.ActiveSession == nil {
		return
	}
	sess := pve.ActiveSession
	if sess.BattleType != BattleTypeCatBall {
		return
	}
	if problemID > 0 && sess.SectionID != 0 && sess.SectionID != problemID {
		return
	}
	sess.State = model.BattleSessionSettled
	sess.MapCarryover = nil
	if sess.SessionID != "" {
		if mem, ok := s.battleSessions[sess.SessionID]; ok && mem != nil && (mem.UID == uid || mem.UID == 0) {
			mem.State = model.BattleSessionSettled
			mem.MapCarryover = nil
		}
	}
}

func catBallEnemyLineupKey(problemID, subLevel int32) int32 {
	return catBallEnemyLineupBaseKey - problemID*10 - subLevel
}

func catBallEnemyGroupID(problem *config.CatballProblemConfig) int32 {
	if problem != nil && problem.Group > 0 {
		return problem.Group
	}
	return 1
}

func catBallDailyEnemyAGKey(groupID, subLevel int32) int32 {
	if groupID <= 0 {
		groupID = 1
	}
	return catBallDailyEnemyAGBaseKey - groupID*10 - subLevel
}

func catBallSublevelAGKey(problemID, subLevel int32) int32 {
	return catBallSublevelAGBaseKey - problemID*10 - subLevel
}

func catBallLastFinishedProblemID(cb *model.PlayerCatBall) int32 {
	if cb == nil || cb.Levels == nil {
		return 0
	}
	if rec := cb.Levels[catBallLastFinishedKey]; rec != nil && rec.State > 0 {
		return rec.State
	}
	return 0
}

func catBallSetLastFinishedLocked(cb *model.PlayerCatBall, problemID int32) {
	if cb == nil {
		return
	}
	if cb.Levels == nil {
		cb.Levels = map[int32]*model.PlayerCatBallLevelAG{}
	}
	if problemID <= 0 {
		delete(cb.Levels, catBallLastFinishedKey)
		return
	}
	cb.Levels[catBallLastFinishedKey] = &model.PlayerCatBallLevelAG{
		LevelID: catBallLastFinishedKey,
		State:   problemID,
		AGIDs:   []int32{},
	}
}

func catBallAnyRoundInProgress(cfgMgr *config.ConfigManager, cb *model.PlayerCatBall) bool {
	if cb == nil || cb.Levels == nil {
		return false
	}
	if cb.CurProblemID != 0 && catBallRoundInProgress(cb.Levels[cb.CurProblemID]) {
		return true
	}
	if cfgMgr != nil {
		gid := cb.GroupID
		if gid == 0 {
			gid = cfgMgr.CatballDefaultGroupID()
		}
		for _, p := range cfgMgr.CatballProblems(gid) {
			if p != nil && catBallRoundInProgress(cb.Levels[p.ID]) {
				return true
			}
		}
	}
	return false
}

func catBallChallengeLimit(group *config.CatballGroupConfig, cb *model.PlayerCatBall) int32 {
	if group == nil {
		return 1
	}
	bought := int32(0)
	if cb != nil {
		bought = cb.BoughtNum
	}
	if bought < 0 {
		bought = 0
	}
	return group.DefaultCount + bought
}

// catBallLevelState 从 PlayerCatBallLevelAG 里解出第 i 个子关的状态（1=胜 2=负 0=未打）。
func catBallLevelState(lv *model.PlayerCatBallLevelAG, level int32) (int32, bool) {
	if lv == nil || level < 1 || level > catballLevelCount {
		return 0, false
	}
	mask := int32(1) << uint(level)
	if lv.State&mask != 0 {
		return 1, true
	}
	if lv.State&(int32(1)<<uint(level+8)) != 0 {
		return 2, true
	}
	return 0, true
}

// catBallMarkLevel 记录第 level 个子关的结果（1=胜 2=负）。
func catBallMarkLevel(lv *model.PlayerCatBallLevelAG, level int32, result int32) {
	if lv == nil || level < 1 || level > catballLevelCount {
		return
	}
	if result == 1 {
		lv.State |= int32(1) << uint(level)
		lv.State &^= int32(1) << uint(level+8)
		return
	}
	lv.State |= int32(1) << uint(level+8)
	lv.State &^= int32(1) << uint(level)
}

// catBallLevelsCleared 判断本轮三个子关是否全部胜利。
func catBallLevelsCleared(lv *model.PlayerCatBallLevelAG) bool {
	if lv == nil {
		return false
	}
	for i := int32(1); i <= catballLevelCount; i++ {
		if st, _ := catBallLevelState(lv, i); st != 1 {
			return false
		}
	}
	return true
}

// catBallProblemIsCleared 判断该难题本轮或此前已三关全胜通关（用于解锁下一关）。
func catBallProblemIsCleared(lv *model.PlayerCatBallLevelAG) bool {
	if lv == nil {
		return false
	}
	return (lv.State&catBallFlagProblemCleared != 0) || catBallLevelsCleared(lv)
}

// catBallRoundFinished 判断本轮三个子关是否全部结束（1=胜或2=负）。
func catBallRoundFinished(lv *model.PlayerCatBallLevelAG) bool {
	if lv == nil {
		return false
	}
	for i := int32(1); i <= catballLevelCount; i++ {
		if st, _ := catBallLevelState(lv, i); st == 0 {
			return false
		}
	}
	return true
}

// catBallRoundInProgress 判断本轮是否已扣次开打且尚未打完 3 个子关。
func catBallRoundInProgress(lv *model.PlayerCatBallLevelAG) bool {
	if lv == nil {
		return false
	}
	return (lv.State&catBallFlagRoundPaid != 0) && !catBallRoundFinished(lv)
}

// catBallRoundWins 统计本轮三子关中的实际胜场数（0..3）。
func catBallRoundWins(lv *model.PlayerCatBallLevelAG) int32 {
	if lv == nil {
		return 0
	}
	var wins int32
	for i := int32(1); i <= catballLevelCount; i++ {
		if st, _ := catBallLevelState(lv, i); st == 1 {
			wins++
		}
	}
	return wins
}

// catBallResetRoundLocked 清空某难题的一轮状态（子关胜负、付费标记、发奖标记、子关出战记录与己用列表），
// 但保留 catBallFlagProblemCleared 解锁标记。
func catBallResetRoundLocked(cb *model.PlayerCatBall, problemID int32) {
	if cb == nil {
		return
	}
	if cb.Levels == nil {
		cb.Levels = map[int32]*model.PlayerCatBallLevelAG{}
	}
	if lv := cb.Levels[problemID]; lv != nil {
		lv.State &= catBallFlagProblemCleared
		lv.AGIDs = []int32{}
	}
	for i := int32(1); i <= catballLevelCount; i++ {
		delete(cb.Levels, catBallSublevelAGKey(problemID, i))
	}
	delete(cb.Levels, catBallActiveSquadKey)
	cb.UsedAGs = []int32{}
	cb.SelectedAGs = []int32{}
}

// cfgCatBallProblem 安全取关卡配表。
func cfgCatBallProblem(cfg *config.ConfigManager, id int32) *config.CatballProblemConfig {
	if id == 0 {
		return nil
	}
	p, ok := cfg.GetCatballProblem(id)
	if !ok {
		return nil
	}
	return p
}

// CatBallCurLevelID 返回当前关进行中的子关卡号（1..3）。
//
// 语义：第一个未打的子关（state == 0）；三关都打完时返回 catballLevelCount。
func CatBallCurLevelID(lv *model.PlayerCatBallLevelAG) int32 {
	for i := int32(1); i <= catballLevelCount; i++ {
		if st, _ := catBallLevelState(lv, i); st == 0 {
			return i
		}
	}
	return catballLevelCount
}

// ---------------------------------------------------------------------------
// EquipAGInfo 装配（敌方预览 + 玩家可选）与猫球战姬面板构建
// ---------------------------------------------------------------------------

// catBallEquipBonusAndSuitBuffs 从 CatballproblemequipData_Xls 解析预设装备的
// 属性加成与套装效果（propId[0..1] = EquipsuitData ID，propId[2..4] = 3 件主属性 PropEnum）。

// CatBallEquipAllowedForStrength 校验 equipID 是否允许用于指定猫球强度模板：
// equipID == 0 或在 tpl.EquipPreset 内且在 CatballproblemequipData_Xls 合法（propId 恰好 5 项）。
func CatBallEquipAllowedForStrength(tpl *config.CatballStrengthConfig, equipID int32) bool {
	if tpl == nil {
		return false
	}
	if equipID == 0 {
		return true
	}
	inPreset := false
	for _, eid := range tpl.EquipPreset {
		if eid == equipID {
			inPreset = true
			break
		}
	}
	if !inPreset {
		return false
	}
	eq, ok := config.GetConfigManager().GetCatballEquip(equipID)
	return ok && eq != nil && len(eq.PropID) == 5
}

func catBallEquipPresetList(tpl *config.CatballStrengthConfig) []int32 {
	if tpl == nil {
		return []int32{}
	}
	cfgMgr := config.GetConfigManager()
	out := make([]int32, 0, len(tpl.EquipPreset))
	for _, eid := range tpl.EquipPreset {
		if eid <= 0 {
			continue
		}
		if eq, ok := cfgMgr.GetCatballEquip(eid); ok && eq != nil && len(eq.PropID) == 5 {
			out = append(out, eid)
		}
	}
	return out
}

func catBallResolveEquipID(tpl *config.CatballStrengthConfig, override int32) int32 {
	if tpl == nil {
		return 0
	}
	cfgMgr := config.GetConfigManager()
	if override > 0 {
		if eq, ok := cfgMgr.GetCatballEquip(override); ok && eq != nil && len(eq.PropID) == 5 {
			return override
		}
	}
	if tpl.DefaultEquip > 0 {
		if eq, ok := cfgMgr.GetCatballEquip(tpl.DefaultEquip); ok && eq != nil && len(eq.PropID) == 5 {
			return tpl.DefaultEquip
		}
	}
	for _, eid := range tpl.EquipPreset {
		if eq, ok := cfgMgr.GetCatballEquip(eid); ok && eq != nil && len(eq.PropID) == 5 {
			return eid
		}
	}
	return 0
}

// catBallSavedEquipLocked 从 cb.Levels[-3] 读 320001 保存的装备选择（需持 s.mu 读/写锁）。
func catBallSavedEquipLocked(cb *model.PlayerCatBall, strengthID int32) int32 {
	if cb == nil || cb.Levels == nil || strengthID <= 0 {
		return 0
	}
	rec := cb.Levels[catBallSavedEquipKey]
	if rec == nil || len(rec.AGIDs) < 2 {
		return 0
	}
	for i := 0; i+1 < len(rec.AGIDs); i += 2 {
		if rec.AGIDs[i] == strengthID {
			return rec.AGIDs[i+1]
		}
	}
	return 0
}

func catBallSaveEquipChoiceLocked(cb *model.PlayerCatBall, strengthID, equipID int32) {
	if cb == nil || strengthID <= 0 || equipID <= 0 {
		return
	}
	if cb.Levels == nil {
		cb.Levels = map[int32]*model.PlayerCatBallLevelAG{}
	}
	rec := cb.Levels[catBallSavedEquipKey]
	if rec == nil {
		rec = &model.PlayerCatBallLevelAG{LevelID: catBallSavedEquipKey, AGIDs: []int32{}}
		cb.Levels[catBallSavedEquipKey] = rec
	}
	for i := 0; i+1 < len(rec.AGIDs); i += 2 {
		if rec.AGIDs[i] == strengthID {
			rec.AGIDs[i+1] = equipID
			return
		}
	}
	rec.AGIDs = append(rec.AGIDs, strengthID, equipID)
}

// CatBallBattleUnitSpec 供 TCP 6001/6013 构造猫球我方与敌方 CombatFighter 快照。

var (
	ErrCatBallNoGroup        = fmt.Errorf("catball group not configured")
	ErrCatBallNoProblem      = fmt.Errorf("catball problem not configured")
	ErrCatBallNotOpen        = fmt.Errorf("catball group closed")
	ErrCatBallMaintenance    = fmt.Errorf("catball in maintenance window")
	ErrCatBallAlreadyInLevel = fmt.Errorf("catball round already in progress")
	ErrCatBallNotCleared     = fmt.Errorf("catball problem not cleared yet")
	ErrCatBallNoActiveBattle = fmt.Errorf("catball no active battle to settle")
	ErrCatBallCostShort      = fmt.Errorf("catball entry cost not enough")
	ErrCatBallPowerShort     = fmt.Errorf("catball power not enough")
	ErrCatBallNoTimes        = fmt.Errorf("catball challenge times exhausted")
	ErrCatBallBuyLimit       = fmt.Errorf("catball extra buy limit reached")
	ErrCatBallNoSkipItem     = fmt.Errorf("catball skip coupon not enough")
	ErrCatBallNoWinReward    = fmt.Errorf("catball win reward not claimable")
)

func catBallIsProblemUnlockedLocked(cfgMgr *config.ConfigManager, cb *model.PlayerCatBall, groupID, problemID int32) bool {
	if problemID <= 0 {
		return false
	}
	probs := cfgMgr.CatballProblems(groupID)
	prevCleared := true
	for idx, pid := range probs {
		if pid == nil {
			continue
		}
		var lv *model.PlayerCatBallLevelAG
		if cb != nil && cb.Levels != nil {
			lv = cb.Levels[pid.ID]
		}
		cleared := catBallProblemIsCleared(lv)
		unlock := idx == 0 || prevCleared || cleared || (cb != nil && pid.ID == cb.CurProblemID)
		if pid.ID == problemID {
			return unlock
		}
		prevCleared = cleared
	}
	return false
}

func catBallEnsureEnemyLineupsLocked(cfgMgr *config.ConfigManager, cb *model.PlayerCatBall, problem *config.CatballProblemConfig, now int64) bool {
	if cb == nil || problem == nil {
		return false
	}
	if cb.Levels == nil {
		cb.Levels = map[int32]*model.PlayerCatBallLevelAG{}
	}
	groupID := catBallEnemyGroupID(problem)
	dayKey := catBallDailyKeyCST(now)
	changed := false

	// 清理旧版按 problemID 分桶的残留敌方缓存（-111..-133），避免老存档同日残留脏键。
	if cfgMgr != nil {
		for _, p := range cfgMgr.CatballProblems(groupID) {
			if p == nil {
				continue
			}
			for sub := int32(1); sub <= catballLevelCount; sub++ {
				legacyKey := catBallEnemyLineupKey(p.ID, sub)
				if _, exists := cb.Levels[legacyKey]; exists {
					delete(cb.Levels, legacyKey)
					changed = true
				}
			}
		}
	}
	for sub := int32(1); sub <= catballLevelCount; sub++ {
		legacyKey := catBallEnemyLineupKey(problem.ID, sub)
		if _, exists := cb.Levels[legacyKey]; exists {
			delete(cb.Levels, legacyKey)
			changed = true
		}
	}

	allReady := true
	for sub := int32(1); sub <= catballLevelCount; sub++ {
		rec := cb.Levels[catBallDailyEnemyAGKey(groupID, sub)]
		if rec == nil || rec.State != dayKey || len(rec.AGIDs) == 0 {
			allReady = false
			break
		}
	}
	if allReady {
		return changed
	}
	lineups := catBallGenerateDailyEnemyLineups(cfgMgr, problem, dayKey)
	for sub := int32(1); sub <= catballLevelCount; sub++ {
		picked := lineups[sub-1]
		agIDs := make([]int32, 0, len(picked))
		for _, tpl := range picked {
			if tpl != nil && tpl.AGid > 0 {
				agIDs = append(agIDs, tpl.AGid)
			}
		}
		if len(agIDs) == 0 {
			continue
		}
		key := catBallDailyEnemyAGKey(groupID, sub)
		cb.Levels[key] = &model.PlayerCatBallLevelAG{
			LevelID: key,
			State:   dayKey,
			AGIDs:   agIDs,
		}
		changed = true
	}
	return changed
}

// catBallChestForWins 按本轮胜场数（3/2/1/0）取对应评价宝箱配置（Reward1..4）。
func catBallChestForWins(problem *config.CatballProblemConfig, wins int32) []config.CatballItemCost {
	if problem == nil {
		return nil
	}
	switch wins {
	case 3:
		return problem.Reward1
	case 2:
		return problem.Reward2
	case 1:
		return problem.Reward3
	default:
		return problem.Reward4
	}
}

// catBallRollItemCosts 展开自动开箱道具（ItemlistData.usageRules == 2 且配置了 rewards 池）：
// 逐池调用 cfg.RollRewardPool（跳过 RewardID == 0 空行），非自动开箱条目原样保留。
func catBallRollItemCosts(cfg *config.ConfigManager, list []config.CatballItemCost, rnd *mathrand.Rand, depth int) []config.CatballItemCost {
	if len(list) == 0 {
		return nil
	}
	if rnd == nil {
		rnd = newDropRand()
	}
	out := make([]config.CatballItemCost, 0, len(list))
	for _, it := range list {
		if it.ItemID <= 0 || it.Count <= 0 {
			continue
		}
		if cfg != nil && depth < 4 {
			if itemCfg, ok := cfg.GetItemList(it.ItemID); ok && itemCfg != nil && itemCfg.UsageRules == 2 && len(itemCfg.Rewards) > 0 {
				bundle := cfg.ItemBoxGrantsWholePool(it.ItemID)
				for n := int32(0); n < it.Count; n++ {
					for _, poolID := range itemCfg.Rewards {
						if poolID <= 0 {
							continue
						}
						if bundle {
							for _, row := range cfg.RewardPoolRows(poolID) {
								if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
									continue
								}
								out = append(out, catBallRollItemCosts(cfg, []config.CatballItemCost{{ItemID: row.RewardID, Count: row.RewardValue}}, rnd, depth+1)...)
							}
							continue
						}
						row, ok := cfg.RollRewardPool(poolID, rnd)
						if !ok || row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
							continue
						}
						out = append(out, catBallRollItemCosts(cfg, []config.CatballItemCost{{ItemID: row.RewardID, Count: row.RewardValue}}, rnd, depth+1)...)
					}
				}
				continue
			}
		}
		out = append(out, it)
	}
	return out
}

// isCatBallUniqueInstanceReward 判定一条奖励是否应保持逐条实例（装备 / 战姬 / 超级猫球），不合并数量。
func isCatBallUniqueInstanceReward(cfg *config.ConfigManager, rw *pb.Reward) bool {
	if rw == nil {
		return false
	}
	if rw.GetExtral() != 0 {
		return true
	}
	defID := rw.GetDefId()
	if defID <= 0 {
		return false
	}
	if cfg != nil {
		if _, ok := cfg.GetEquip(defID); ok {
			return true
		}
		if _, ok := cfg.GetArmorGirl(defID); ok {
			return true
		}
	}
	if scm := config.GetSuperCatManager(); scm != nil {
		if _, ok := scm.GetSuperCatBallConfig(defID); ok {
			return true
		}
	}
	return false
}

// mergeCatBallRewards 合并同 DefId 的货币与普通道具数量，装备/战姬/超级猫球实例保持逐条。
func mergeCatBallRewards(cfg *config.ConfigManager, rewards []*pb.Reward) []*pb.Reward {
	if len(rewards) == 0 {
		return []*pb.Reward{}
	}
	out := make([]*pb.Reward, 0, len(rewards))
	idxByDef := make(map[int32]int, len(rewards))
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		cp := proto.Clone(rw).(*pb.Reward)
		if isCatBallUniqueInstanceReward(cfg, cp) {
			out = append(out, cp)
			continue
		}
		defID := cp.GetDefId()
		if idx, exists := idxByDef[defID]; exists {
			out[idx].Count = proto.Int32(out[idx].GetCount() + cp.GetCount())
			continue
		}
		idxByDef[defID] = len(out)
		out = append(out, cp)
	}
	return out
}

// catBallGrantItemCostsLocked 展开自动开箱道具（usageRules==2），通过 grantSingleRewardLocked 权威发放，
// 并返回合并后的真实奖励列表（同 ID 货币/普通道具合并，装备/超级猫球逐条保留）。
// 调用方须持有 s.mu 写锁。
func (s *Store) catBallGrantItemCostsLocked(uid int32, cfg *config.ConfigManager, list []config.CatballItemCost, rnd *mathrand.Rand) []*pb.Reward {
	if len(list) == 0 {
		return []*pb.Reward{}
	}
	if rnd == nil {
		rnd = newDropRand()
	}
	expanded := catBallRollItemCosts(cfg, list, rnd, 0)
	if len(expanded) == 0 {
		return []*pb.Reward{}
	}
	out := &GrantResult{}
	hasPlayer := s.players[uid] != nil
	for _, it := range expanded {
		if it.ItemID <= 0 || it.Count <= 0 {
			continue
		}
		if hasPlayer {
			s.grantSingleRewardLocked(uid, it.ItemID, it.Count, cfg, rnd, out)
		} else {
			out.Rewards = append(out.Rewards, buildTypedReward(cfg, it.ItemID, it.Count))
		}
	}
	return mergeCatBallRewards(cfg, out.Rewards)
}

// catBallMailAttachmentsFromCosts 将自动开箱宝箱展开为可直发邮件附件的 PlayerItem 列表（同 ID 叠堆合并）。
func catBallMailAttachmentsFromCosts(cfg *config.ConfigManager, list []config.CatballItemCost, rnd *mathrand.Rand) []*model.PlayerItem {
	expanded := catBallRollItemCosts(cfg, list, rnd, 0)
	if len(expanded) == 0 {
		return nil
	}
	out := make([]*model.PlayerItem, 0, len(expanded))
	idxByID := make(map[int32]int, len(expanded))
	for _, it := range expanded {
		if it.ItemID <= 0 || it.Count <= 0 {
			continue
		}
		if idx, exists := idxByID[it.ItemID]; exists {
			out[idx].Count += it.Count
			continue
		}
		idxByID[it.ItemID] = len(out)
		out = append(out, &model.PlayerItem{
			ID:    it.ItemID,
			Count: it.Count,
		})
	}
	return out
}

func catBallOwnedAGMapLocked(ags []*model.ArmorGirl) map[int32]*model.ArmorGirl {
	m := make(map[int32]*model.ArmorGirl, len(ags))
	for _, ag := range ags {
		if ag == nil || ag.TableID == 0 {
			continue
		}
		prev, ok := m[ag.TableID]
		if !ok || ag.CurPower > prev.CurPower || (ag.CurPower == prev.CurPower && ag.GUID < prev.GUID) {
			m[ag.TableID] = ag
		}
	}
	return m
}

// BuildCatBallBattleSpecs 为 TCP 6001/6013 装配猫球难题（battleType=19）的己方与敌方快照数据。

// catBallShowAGIDLocked 解析 320005 回包的 showId —— 必须是**合法 ArmorgirlData 表 id**。
//
// 客户端硬约束：client_dump/lua/UI/Misc/UICatBallSettlementCtrl.lua:24-121 InitVew
// 直接 `ArmorgirlData_Xls.GetExcelData(m_ServerData.showId).showAG`，对 nil 无守卫。
func (s *Store) catBallShowAGIDLocked(uid int32, cb *model.PlayerCatBall, problem *config.CatballProblemConfig) int32 {
	cfgMgr := config.GetConfigManager()
	valid := func(id int32) bool {
		if id <= 0 {
			return false
		}
		ag, ok := cfgMgr.GetArmorGirl(id)
		return ok && ag != nil
	}

	if cb != nil {
		if valid(cb.ShowAGID) {
			return cb.ShowAGID
		}
		for _, id := range cb.SelectedAGs {
			if valid(id) {
				return id
			}
		}
	}

	var best *model.ArmorGirl
	for _, ag := range s.playerArmorGirls[uid] {
		if ag == nil || !valid(ag.TableID) {
			continue
		}
		if best == nil || ag.CurPower > best.CurPower || (ag.CurPower == best.CurPower && ag.GUID < best.GUID) {
			best = ag
		}
	}
	if best != nil {
		return best.TableID
	}

	if problem != nil {
		for _, tpl := range cfgMgr.CatballStrengthsByType(problem.Strength) {
			if tpl != nil && valid(tpl.AGid) {
				return tpl.AGid
			}
		}
	}
	return 0
}

// catBallSectionIDOf 取玩家当前猫球关卡 id（作为战斗 sectionID）。
func catBallSectionIDOf(s *Store, uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.CatBall == nil {
		return 0
	}
	return pve.CatBall.CurProblemID
}

// CatBallClaimWinReward 处理 320006：胜场达到 winSessionDemand 时领取阶段奖。
