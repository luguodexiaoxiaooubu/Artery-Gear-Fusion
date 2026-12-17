package handler

// ============================================================================
// M13 PVP（竞技场）服务端实现
//
// 协议清单（client_dump/protos/PVP.proto，字段号见 pb/combat_pvp_manual.go）：
//
//	13000 PvPMain                      主界面全量
//	13001 SetDefendArmorGirlFormation  设置防守编队
//	13002 PvPSettleAccounts            战斗结算
//	13003 PvPRefresh                   刷新对手
//	13004 PvPRank                      排行榜
//	13005 PvPAuto                      自动战斗开关
//	13007 PvPBattleHistory             对战历史与统计
//	13008 PvPChallengeTimesBuy         购买挑战次数
//	13009 PvPRankUp_S2C_Push           段位提升推送
//	13010 PvPGroup_S2C_Push            分组推送
//	13011 PvPSeasonOver_S2C_Push       赛季结算推送
//
// 13006 PvPStatistics 是 dead_enum（t1 矩阵豁免），不在此实现。
//
// ---- 数值与对手的真值来源（禁止编造）----
//   - 赛季 / 分组 / 赛季结束时间：ArenaseasonData_Xls（config.ArenaSeasonFor(now)）；
//   - 对手池：ArenarobotData_Xls 真实 NPC 行（config.ArenaRobotsNear），
//     敌方阵容经 ArenarobotData.battleId -> BattleData.enemyWave ->
//     EnemywaveData.enemyWaveInfo -> ArenamaderobotData 还原（见
//     config/combat_arena_robot_config.go 的真值链说明）；
//   - 其他玩家防守镜像：storage.PVPDefenderRows（只有真正设置过防守编队的玩家）；
//   - 挑战次数上限 / 刷新 cd / 购买上限：SystemconfigData_Xls 99900121/99900122/99900123；
//   - 胜负：**只**认服务端战斗账本 storage.LastWonBattle，绝不采信客户端上传的胜负
//     （客户端 PvPSettleAccounts 请求体里只有 no，没有 isWin，见 PVP.proto:108）。
// ============================================================================

import (
	"fmt"
	"log"
	"sort"
	"sync/atomic"
	"time"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

var pvpHistorySeq atomic.Uint64

func nextPVPBattleHistoryID(attackerUID, defenderUID int32, now int64) string {
	return fmt.Sprintf("%d_%d_%d_%d", attackerUID, defenderUID, now, pvpHistorySeq.Add(1))
}

const pvpRankingTopN = 100

// PVPHandler 覆盖 M13 竞技场协议。
type PVPHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
	chat  *ChatHandler
}

// NewPVPHandler 构造竞技场 handler。
func NewPVPHandler(store *storage.Store, cfg *config.ConfigManager) *PVPHandler {
	return &PVPHandler{store: store, cfg: cfg, chat: NewChatHandler()}
}

// ---- SystemconfigData 键（与客户端 JJCDataManager.lua:259-271 同源）----

const (
	sysCfgArenaBattleTimesMax int32 = 99900121 // data1 竞技场战斗次数上限（10）
	sysCfgArenaRefreshCD      int32 = 99900122 // data1 刷新对手 cd 秒（1800）
	sysCfgArenaBuyTimesMax    int32 = 99900123 // data1 备用上限
	sysCfgArenaBuyPack        int32 = 99900120 // data2 [价格=100, 每次购买次数=5, 每日购买次数上限=4]（UITipsCtrl.lua:80-88,125-127）
	sysCfgArenaGroupCount     int32 = 99900180 // data1 演习分组数（3）
)

const pvpMedalCurrencyID int32 = 1025 // 演习勋章（UIJJCBattleOverCtrl.lua:125,138 / Store 63000007）

// pvpEnemyRefreshCount 是一次刷新下发的可挑战对手数量。
//
// 客户端 UIJJCMainCtrl 的三列卡片布局固定 3 个位置（列表一屏 3 条），
// 缺失只会让卡片留空，不会崩；这里取 3 与布局一致。
const pvpEnemyRefreshCount = 3

// arenaSysInt 读取 Systemconfig 某行的 data1（缺失返回 0）。
func (h *PVPHandler) arenaSysInt(id int32) int32 {
	if h.cfg == nil {
		return 0
	}
	cfg, ok := h.cfg.GetSystemConfig(id)
	if !ok || cfg == nil {
		return 0
	}
	return cfg.Data1Int()
}

// pvpRefreshCD 返回刷新对手 cd 秒数（配表缺失时 1800）。
func (h *PVPHandler) pvpRefreshCD() int32 {
	if v := h.arenaSysInt(sysCfgArenaRefreshCD); v > 0 {
		return v
	}
	return 1800
}

// pvpBuyMax 返回每日演习挑战次数购买上限（取自 99900120.data2[2]=4，严格对齐 UITipsCtrl.lua:87,126）。
func (h *PVPHandler) pvpBuyMax() int32 {
	_, _, buyMax := h.pvpBuyPack()
	if buyMax > 0 {
		return buyMax
	}
	return 4
}

// pvpBuyPack 返回 SystemconfigData 99900120.data2 = [钻石价格(100), 每次购买增加次数(5), 每日购买上限(4)]。
// 真源：work/device_lua_all/UITipsCtrl.lua:80-88,125-127（sys[1]=价格, sys[2]=+次数, sys[3]=购买上限）。
func (h *PVPHandler) pvpBuyPack() (price, addTimes, buyMax int32) {
	if h.cfg == nil {
		return 100, 5, 4
	}
	cfg, ok := h.cfg.GetSystemConfig(sysCfgArenaBuyPack)
	if !ok || cfg == nil {
		return 100, 5, 4
	}
	ints := cfg.Data2Ints()
	if len(ints) >= 3 && ints[0] > 0 && ints[1] > 0 && ints[2] > 0 {
		return ints[0], ints[1], ints[2]
	}
	return 100, 5, 4
}

// pvpGroupCount 返回 SystemconfigData 99900180.data1（演习分组总数，默认 3）。
func (h *PVPHandler) pvpGroupCount() int32 {
	if v := h.arenaSysInt(sysCfgArenaGroupCount); v > 0 {
		return v
	}
	return 3
}

// pvpGroupForUID 为玩家确定性分配 1..groupCount 的演习分组号。
func pvpGroupForUID(uid, groupCount int32) int32 {
	if groupCount <= 1 {
		return 1
	}
	if uid < 0 {
		uid = -uid
	}
	return (uid % groupCount) + 1
}

// arenaSeasonOrReport 取当前生效赛季行，并标注降级路径。
func (h *PVPHandler) arenaSeasonOrReport(now int64) (*config.ArenaSeasonConfig, bool) {
	if h.cfg == nil {
		return nil, false
	}
	season, fallback, ok := h.cfg.ArenaSeasonFor(now)
	if !ok || season == nil {
		log.Printf("[PVP] ArenaseasonData_Xls 无可用赛季行（now=%d）", now)
		return nil, false
	}
	if fallback {
		log.Printf("[PVP] 当前时间 %d 未落在任何赛季区间，降级使用最新赛季 id=%d seasonNum=%d", now, season.ID, season.SeasonNum)
	}
	return season, true
}

// ensurePVPDefaultsWithRollover 对齐赛季字段、滚动周结截止时间、分组与每日重置，
// 并在发生实际赛季切换时幂等结算旧赛季奖励并返回 13011 PvPSeasonOver_S2C_Push 与 10011 增量。
func (h *PVPHandler) ensurePVPDefaultsWithRollover(uid int32, season *config.ArenaSeasonConfig, now int64) (*model.PVPState, *HandlerSync, []DomainPush, error) {
	// 事务外预取防守镜像与当前榜位：闭包内不得调用任何加锁读（见 rollEnemiesLocked 注释）。
	defenders := h.store.PVPDefenderRows(uid)
	prevSeasonRank := h.selfSeasonLeaderboardRank(uid)
	rollingEnd := int32(config.ArenaSeasonEndUnix(season, now))
	groupCount := h.pvpGroupCount()
	var (
		settledOldSeason bool
		prevSeasonID     int32
		prevSeasonNum    int32
		prevSeasonSeen   int32
		prevScore        int32
		prevSeasonScore  int32
		prevRanking      int32
		newScore         int32
	)
	st, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		pvp := storage.EnsurePVPLocked(p)
		syncPVPDailyResetLocked(pvp, time.Unix(now, 0))
		if season != nil {
			if pvp.Season != season.SeasonNum {
				if pvp.Season != 0 {
					settledOldSeason = true
					prevSeasonID = pvp.No
					prevSeasonNum = pvp.Season
					prevSeasonSeen = pvp.SeasonSeen
					prevScore = pvp.Score
					prevSeasonScore = pvp.SeasonScore
					prevRanking = prevSeasonRank
					if prevSeasonScore <= 0 {
						prevRanking = 0
					}
				}
				log.Printf("[PVP] uid=%d 赛季切换 %d -> %d（seasonId=%d）", uid, pvp.Season, season.SeasonNum, season.ID)
				pvp.Season = season.SeasonNum
				pvp.LastTime = rollingEnd
				pvp.No = season.ID // 客户端 m_No 是 ArenaseasonData 表 id（JJCDataManager.Init）
				// 新赛季：赛季分与连胜清零，段位分保留（客户端同样按赛季初重置赛季分）。
				pvp.SeasonScore = 0
				pvp.RepeatTimes = 0
				pvp.CurrentStreak = 0
				pvp.ChallengeTimes = 0
				pvp.ChallengeBuyTimes = 0
				pvp.OppRefreshLosses = nil
			}
			// 规范化历史脏数据或已过期的 LastTime / 被 13012 误写为 arenatype(1/2) 的 pvp.No。
			if pvp.No != season.ID {
				pvp.No = season.ID
			}
			if int64(pvp.LastTime) <= now {
				pvp.LastTime = rollingEnd
			}
			syncPVPRankClaimSeasonLocked(pvp, season)
		} else if int64(pvp.LastTime) <= now {
			pvp.LastTime = rollingEnd
		}
		if pvp.Group < 1 || pvp.Group > groupCount {
			pvp.Group = pvpGroupForUID(uid, groupCount)
		}
		if pvp.AttackSquadID <= 0 {
			pvp.AttackSquadID = defaultPVPAttackSquadID // 99900052.data3["pvp"] 首个演习编队号 61（UITeamInfoCtrl 仅展示 61..64）
		}
		if len(pvp.Enemies) == 0 {
			pvp.Enemies = h.rollEnemiesLocked(pvp.Score, pvpDailyExcludedOpponents(pvp), now, defenders)
			if len(pvp.Enemies) == 0 {
				pvp.Enemies = h.rollEnemiesLocked(pvp.Score, nil, now, defenders)
			}
			// 首次生成对手池后保留首轮免费刷新可用（UIJJCMainCtrl.lua:225-239）。
			pvp.RefreshTime = 0
			pvp.RefreshTimes = 0
		} else if pvp.RefreshTime != 0 && now >= int64(pvp.RefreshTime) && pvp.RefreshTimes > 0 {
			// CD 已到期：与客户端 UIJJCMainCtrl.lua:225-229 同步归零 RefreshTimes。
			pvp.RefreshTimes = 0
		}
		if len(pvp.NpcList) == 0 {
			pvp.NpcList = h.buildTrainingNPCListLocked()
		}
		if !settledOldSeason && pvp.SeasonSeen == 0 && season != nil {
			pvp.SeasonSeen = season.ID
		}
		newScore = pvp.Score
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	var (
		sync   *HandlerSync
		pushes []DomainPush
	)
	if settledOldSeason && h.cfg != nil && season != nil {
		var oldSeason *config.ArenaSeasonConfig
		if prevSeasonID > 0 {
			if sCfg, ok := h.cfg.ArenaSeasonByID(prevSeasonID); ok && sCfg != nil && sCfg.SeasonNum == prevSeasonNum {
				oldSeason = sCfg
			}
		}
		if oldSeason == nil && prevSeasonNum > 0 {
			if sCfg, ok := h.cfg.ArenaSeasonByNum(prevSeasonNum); ok {
				oldSeason = sCfg
			}
		}
		var settledRewards []*pb.Reward
		var alreadyClaimed bool
		if oldSeason != nil {
			settledRewards, alreadyClaimed = h.store.SettleArenaSeasonRewards(uid, h.cfg, oldSeason, prevScore, prevSeasonScore, prevRanking)
			if !alreadyClaimed && len(settledRewards) > 0 {
				sync = h.syncForGrantedRewards(uid, settledRewards)
			}
		}
		if prevSeasonSeen != season.ID {
			lastSeasonID := prevSeasonNum
			if oldSeason != nil {
				lastSeasonID = oldSeason.ID
			} else if _, ok := h.cfg.ArenaSeasonByID(prevSeasonID); ok {
				lastSeasonID = prevSeasonID
			}
			lastRankID := int32(35)
			if rk, ok := h.cfg.ArenaRankForScore(prevScore); ok && rk != nil {
				lastRankID = rk.ID
			}
			startRankID := int32(35)
			if rk, ok := h.cfg.ArenaRankForScore(newScore); ok && rk != nil {
				startRankID = rk.ID
			}
			pushes = append(pushes, DomainPush{
				CmdID: int32(pb.CmdEnum_CmdEnum_PvPSeasonOverPush),
				Body: h.BuildSeasonOverPush(
					3, // UIJJCRankUpCtrl.lua:49 data.type == 3 赛季结算 -> Close 后切 type == 4 赛季开始
					season.ID, startRankID, newScore,
					lastSeasonID, lastRankID, prevScore,
					prevSeasonScore, prevRanking, settledRewards,
				),
			})
			_, _ = h.store.WithCombat(uid, func(_ *model.CombatState, p *model.Player) error {
				storage.EnsurePVPLocked(p).SeasonSeen = season.ID
				return nil
			})
		}
	}
	if st == nil || st.PVP == nil {
		return &model.PVPState{}, sync, pushes, nil
	}
	return st.PVP, sync, pushes, nil
}

// syncForGrantedRewards 为 SettleArenaSeasonRewards 已入账的奖励构造 10011 增量同步载荷。
func (h *PVPHandler) syncForGrantedRewards(uid int32, rewards []*pb.Reward) *HandlerSync {
	if h.store == nil || len(rewards) == 0 {
		return nil
	}
	s := &HandlerSync{}
	seenCurr := make(map[int32]bool)
	seenItem := make(map[int32]bool)
	seenFrame := make(map[int32]bool)
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		defID := rw.GetDefId()
		switch {
		case defID == pb.CoinGold || defID == pb.CoinDiamond || defID == pb.CoinVDiamond || defID == pb.CoinStrength:
			if !seenCurr[defID] {
				seenCurr[defID] = true
				s.Currency = append(s.Currency, &pb.PlayerChangeReward{
					DefID: defID,
					Count: h.store.CurrencyBalance(uid, defID),
				})
			}
		case defID >= 3000 && defID < 4000:
			if !seenFrame[defID] {
				seenFrame[defID] = true
				s.HeadFrames = append(s.HeadFrames, defID)
			}
		default:
			if !seenItem[defID] {
				seenItem[defID] = true
				s.Items = append(s.Items, pb.PlayerChangeItem{
					ID:    defID,
					Count: h.store.PlayerItemCount(uid, defID),
				})
			}
		}
	}
	if s.Empty() {
		return nil
	}
	return s
}

// buildTrainingNPCListLocked 从 ArenarobotData_Xls (type==2) 构造独立的训练模式 NPC 池。
func (h *PVPHandler) buildTrainingNPCListLocked() []*model.PVPEnemy {
	if h.cfg == nil {
		return nil
	}
	rows := h.cfg.ArenaRobotsByType(2)
	if len(rows) == 0 {
		return nil
	}
	out := make([]*model.PVPEnemy, 0, len(rows))
	for _, r := range rows {
		if r == nil {
			continue
		}
		out = append(out, &model.PVPEnemy{
			RobotID:     r.ID,
			Level:       r.ArenaLevel,
			Name:        r.Name,
			Score:       r.Score,
			Icon:        r.ArenaAvatar,
			Head:        r.ArenaAvatarFrame,
			BattleID:    r.BattleID,
			RefreshTime: r.RefreshTime,
		})
	}
	return out
}

// syncPVPDailyResetLocked 按 05:00 CST 日切重置每日挑战次数（恢复满 10 次）、每日购买次数与同对手当日挑战计数。
func syncPVPDailyResetLocked(pvp *model.PVPState, now time.Time) bool {
	if pvp == nil {
		return false
	}
	dayKey := pvpBusinessDayKey(now)
	if pvp.ChallengeResetDay == dayKey {
		return false
	}
	if pvp.ChallengeResetDay != 0 {
		pvp.ChallengeTimes = 0
		pvp.ChallengeBuyTimes = 0
		pvp.OppDailyAttacks = nil
	}
	pvp.ChallengeResetDay = dayKey
	return true
}

func pvpDailyExcludedOpponents(pvp *model.PVPState) map[int32]bool {
	if pvp == nil || len(pvp.OppDailyAttacks) == 0 {
		return nil
	}
	var ex map[int32]bool
	for _, r := range pvp.OppDailyAttacks {
		if r.Count >= 3 && r.OpponentID != 0 {
			if ex == nil {
				ex = make(map[int32]bool)
			}
			ex[r.OpponentID] = true
			ex[-r.OpponentID] = true
		}
	}
	return ex
}

// rollEnemiesLocked 生成一批竞技场对手。
//
// 来源优先级（都是真实数据，无编造）：
//  1. 本服其他玩家的防守镜像（storage.PVPDefenderRows）——分数最接近的若干位；
//  2. ArenarobotData_Xls 里分数最接近 playerScore 的 NPC（config.ArenaRobotsNear）。
//
// exclude 里的 robotID 会被跳过（刷新时避免重复给同一批）。
// defenders 必须由调用方在 WithCombat 事务**外**取好再传进来：PVPDefenderRows 会拿
// RLock，而 WithCombat 内已持写锁，同 goroutine 重入 RWMutex 会永久自锁
// （t89 实测：TestT6CombatDomainDispatch 卡在 combat_store.go:210 ← combat_pvp.go:210）。
func (h *PVPHandler) rollEnemiesLocked(playerScore int32, exclude map[int32]bool, now int64, defenders []storage.PVPDefenderRow) []*model.PVPEnemy {
	out := make([]*model.PVPEnemy, 0, pvpEnemyRefreshCount)

	// 1. 玩家镜像（defenders 由调用方预取，函数内禁止任何 h.store 加锁读）
	if len(defenders) > 0 {
		for _, d := range defenders {
			if len(out) >= pvpEnemyRefreshCount {
				break
			}
			enemy := pvpEnemyFromDefender(d)
			if enemy == nil {
				continue
			}
			if exclude != nil && exclude[enemy.RobotID] {
				continue
			}
			out = append(out, enemy)
		}
	}

	// 2. NPC 兜底
	if len(out) < pvpEnemyRefreshCount && h.cfg != nil {
		robots := h.cfg.ArenaRobotsNear(playerScore, pvpEnemyRefreshCount*4, exclude)
		for _, r := range robots {
			if len(out) >= pvpEnemyRefreshCount {
				break
			}
			if r == nil {
				continue
			}
			out = append(out, &model.PVPEnemy{
				RobotID:     r.ID,
				Level:       r.ArenaLevel,
				Name:        r.Name,
				Score:       r.Score,
				Icon:        r.ArenaAvatar,
				Head:        r.ArenaAvatarFrame,
				BattleID:    r.BattleID,
				RefreshTime: r.RefreshTime,
			})
		}
	}
	return out
}

// pvpEnemyFromDefender 把一条玩家防守镜像转成 PVPENEMY 存档行。
//
// RobotID 用 -(uid) 表示「玩家镜像」，与 ArenarobotData 的正数 id 区分开：
// 结算时靠符号判断该场是不是真人镜像（影响 isHuman 字段）。
func pvpEnemyFromDefender(d storage.PVPDefenderRow) *model.PVPEnemy {
	if len(d.Formation) == 0 {
		return nil
	}
	return &model.PVPEnemy{
		RobotID: -d.UID,
		Level:   d.Level,
		Name:    d.Name,
		Score:   d.Score,
		Icon:    d.Icon,
		Head:    d.HeadFrame,
	}
}

// pvpEnemyToPB 把一条存档对手编码成 ENEMYAG。
//
// 阵容（armorGirlSet）在本函数内按真值链展开：
//   - 玩家镜像：直接用防守编队（DefendSet）在 storage 侧已经对齐过的战姬 id，
//     这里补拍 tableId/level/star/awakeLevel/rank/combat；
//   - NPC：ArenarobotData.battleId -> BattleData.enemyWave -> EnemywaveData.enemyWaveInfo
//     -> ArenamaderobotData，取 armorGirlId/agLevel/agStar/agAwake/agRank。
func (h *PVPHandler) pvpEnemyToPB(uid int32, e *model.PVPEnemy) *pb.PvPEnemyAg {
	if e == nil {
		return nil
	}
	// 线号符号对齐客户端真机口径（JJCCardCellCtrl.lua:51-55 & MapPreLoadControl.lua:537-540）：
	//   - 机器人/训练 NPC：内部 RobotID > 0 -> 线号 uid = -RobotID (< 0)，客户端用 math.abs(uid) 取 Arenarobot 名称并预加载 BattleData[robotID]；
	//   - 真人玩家防守镜像：内部 RobotID = -defenderUID < 0 -> 线号 uid = +defenderUID (> 0)。
	wireUID := -e.RobotID
	defRate := int32(0)
	sociatyName := ""
	if e.RobotID < 0 && h.store != nil {
		defUID := -e.RobotID
		if defCS, ok := h.store.CombatSnapshot(defUID); ok && defCS != nil && defCS.PVP != nil {
			defRate, _, _ = pvpSafeDefendStats(defCS.PVP)
		}
		sociatyName = h.playerGuildName(defUID)
	}
	out := &pb.PvPEnemyAg{
		Level:       e.Level,
		Name:        e.Name,
		Score:       e.Score,
		SociatyName: sociatyName,
		Defend:      defRate,
		Icon:        e.Icon,
		Head:        e.Head,
		Repeats:     e.Repeats,
		// status：0=未打 1=打输了 2=打赢了（JJCCardCellCtrl.lua:79-91）。
		Status: pvpEnemyStatus(e),
		UID:    wireUID,
	}
	out.ArmorGirlSet = h.enemyFormation(uid, e)
	return out
}

// pvpEnemyStatus 返回客户端卡片状态位：0=未打 1=打输可再战 2=本轮已击败。
func pvpEnemyStatus(e *model.PVPEnemy) int32 {
	if e == nil {
		return 0
	}
	if e.Beaten {
		return 2
	}
	if e.Repeats > 0 {
		return 1
	}
	return 0
}

// playerGuildName 返回玩家当前所属联合名称（未入联合返回空串）。
func (h *PVPHandler) playerGuildName(uid int32) string {
	if h == nil || h.store == nil || uid <= 0 {
		return ""
	}
	var name string
	h.store.GuildRead(func(w *storage.GuildWorld) {
		if g := w.GuildOf(uid); g != nil {
			name = g.Name
		}
	})
	return name
}

// enemyFormation 展开一名对手的出战阵容（真值链，见函数注释）。
func (h *PVPHandler) enemyFormation(uid int32, e *model.PVPEnemy) []*pb.PvPEnemyAgFormation {
	out := make([]*pb.PvPEnemyAgFormation, 0, 4)

	// 玩家镜像：robotID 为负，取该玩家已存的防守编队；若 DefendSet 为空则按与
	// buildArenaPlayerDefenderSquadWithPB 同源的默认编队回退，确保 13000/13004/13007 预览与实战一致。
	if e.RobotID < 0 && h.cfg != nil && h.store != nil {
		defUID := -e.RobotID
		if st, ok := h.store.CombatSnapshot(defUID); ok && st != nil && st.PVP != nil {
			for _, slot := range st.PVP.DefendSet {
				if slot == nil || slot.ArmorGirlID == 0 {
					continue
				}
				out = append(out, &pb.PvPEnemyAgFormation{
					Position: slot.Position,
					// 玩家镜像：战姬归属 = 该防守方的 uid（RobotID 取负表示镜像）。
					Info: h.agInfoFromStoredID(defUID, slot.ArmorGirlID),
				})
			}
		}
		if len(out) == 0 && h.store.HasPlayer(defUID) {
			if fb := game.BuildSquadForPlayer(h.store.SnapshotSquadDataSource(), defUID, 0); fb != nil {
				for _, bag := range fb.GetArmorGirls() {
					if bag == nil || bag.GetBase() == nil || bag.GetBase().GetId() == 0 {
						continue
					}
					pos := bag.GetPosition()
					if pos <= 0 && bag.GetAg() != nil {
						pos = bag.GetAg().GetPos()
					}
					if pos < 1 || pos > 4 {
						continue
					}
					out = append(out, &pb.PvPEnemyAgFormation{
						Position: pos,
						Info:     h.agInfoFromStoredID(defUID, bag.GetBase().GetId()),
					})
				}
			}
		}
		if len(out) > 0 {
			return out
		}
	}

	// NPC：走 battleId 真值链
	if e.BattleID == 0 && h.cfg != nil {
		if robot, ok := h.cfg.ArenaRobotByID(e.RobotID); ok && robot != nil {
			e.BattleID = robot.BattleID
		}
	}
	if e.BattleID == 0 || h.cfg == nil {
		return out
	}
	battle, ok := h.cfg.GetBattle(e.BattleID)
	if !ok || battle == nil || len(battle.EnemyWave) == 0 {
		return out
	}
	pos := int32(0)
	for _, waveID := range battle.EnemyWave {
		wave, ok := h.cfg.GetEnemyWave(waveID)
		if !ok || wave == nil {
			continue
		}
		for _, enemyID := range wave.EnemyWaveInfo {
			pos++
			made, ok := h.cfg.ArenaMadeRobot(enemyID)
			if !ok || made == nil {
				continue
			}
			out = append(out, &pb.PvPEnemyAgFormation{
				Position: pos,
				Info: &pb.PvPEnemyAgInfo{
					TableID: made.ArmorGirlID,
					Level:   made.AgLevel,
					Star:    made.AgStar,
					// t41/N12：战力走与养成面板同源的装配（含等级/星级/觉醒成长），
					// 不再用裸 base 估算。
					Combat:     h.npcPanelCombat(made),
					AwakeLevel: made.AgAwake,
					Rank:       made.AgRank,
					ShowID:     h.agShowID(made.ArmorGirlID),
				},
			})
		}
	}
	return out
}

// pvpPanelCombat 用「与客户端养成面板同源」的完整装配算战力（t41/N12）。
//
// 【真源】客户端 UIJJCEnemyInfoCtrl.lua:166 玩家侧直接取 agData.combat；
// :178-224 有 rankBuff 时改用 CountServerAttr(rankAttrs)+GetEquipAttrValue(equips)
// +coreAttrs -> CountBasicAttr -> CountLastAttr -> Utility.CountFightValue(lastAttrs, level)
// 重算。服务端与它同源的唯一实现是 game.BuildArmorGirlInfo（game/ag_attr.go:153 ->
// buildArmorGirlAttrs :258，与 UIAGInfo_StrongTabCtrl.lua:862-897 逐字同构）。
//
// 除等级/星级成长外，这里额外覆盖：
//   - 觉醒/科技：AttrDeps 内部走 awakeAttrChannel（game/ag_awake_attr.go:28，
//     按 ag.TableID + ag.AwakeLevel 逐级累加）——调用方无需传 Tech；
//   - 装备/套装：WornEquipIDs + PlayerEquips -> buildInstanceEquipAttrs；
//   - 超级猫球主属性、专武面板加成。
//
// 【不编造】没有任何 PVP 专属系数：客户端为 PVP 提供的唯一公式就是「同源养成面板」，
// 见本文件 t41 段落注释。取不到面板（配表缺行）时返回 0，绝不退回裸 base 猜测。
func (h *PVPHandler) pvpPanelCombat(ag *model.ArmorGirl) int32 {
	if ag == nil || h.store == nil {
		return 0
	}
	return panelCombat(ag, buildPlayerArmorGirlAttrDeps(h.store, ag.PlayerUID, ag))
}

// panelCombat 是「面板 -> 战力」的唯一换算点：面板由 game.BuildArmorGirlInfo 装配，
// 战力由 game.CountFightValue 换算，二者都与客户端同源（UIAGInfo_StrongTabCtrl.lua:862-897
// / Utility.CountFightValue）。本函数**不做任何本地近似**。
func panelCombat(ag *model.ArmorGirl, deps game.AttrDeps) int32 {
	if ag == nil {
		return 0
	}
	info := game.BuildArmorGirlInfo(ag, deps)
	if info == nil || len(info.GetLastAttrs()) == 0 {
		return 0
	}
	level := ag.Level
	if level <= 0 {
		level = 1
	}
	return game.CountFightValue(info.GetLastAttrs(), level)
}

// agInfoFromStoredID 由防守编队里的 armorGirlId 还原一只对手战姬的面板字段。
//
// 【t41/N12 关键勘误】防守编队存的 armorGirlId 是**战姬实例 GUID**，不是 tableId。
// 证据链（work/device_lua_all）：
//   - UIJJCDefTeamInfoCtrl.lua:424-429 用 AGDataManager.GetAGData(team[i].armorGirlId)；
//   - AGDataManager.lua:400-401 GetAGData 读 m_agDataDic[_id]；
//   - AGDataManager.lua:218-222 该字典的键是 _armorGirl.id（即 ARMORGIRLINFO.id =
//     model.ArmorGirl.GUID，服务端 storage/store_armorgirl.go:241 单调分配）；
//   - AGDataManager.lua:430 同一份数据里 xls.id 才是 tableId（agDataXls.id）。
//
// 旧实现把 GUID 直接当 tableId 查 ArmorgirlData ⇒ 必然查不到（GUID 从 0 起，tableId
// 是 10000001+）⇒ TableID 保留 GUID、ShowID=0、Level/Star/Awake/Rank/Combat 全 0。
// 客户端 UIJJCEnemyInfoCtrl.InitEnemyCell（:349-360）随后用 ShowagData_Xls.GetExcelData(0)
// 取立绘，即 t28 记录的「敌方卡片一律空白」。
//
// ownerUID 是**这只战姬的所属玩家**：玩家镜像取 -e.RobotID，自己取调用者 uid，
// 排行榜取该行 r.UID。取不到存档行时**只**回落配表立绘，绝不编造等级/星级/战力。
func (h *PVPHandler) agInfoFromStoredID(ownerUID, armorGirlID int32) *pb.PvPEnemyAgInfo {
	info := &pb.PvPEnemyAgInfo{}
	// GetArmorGirl 自带 GUID/TableID 双守卫（storage/favor_store.go:513），
	// 历史口令（把 tableId 写进 DefendSet）因此仍能解析。
	if ag, ok := h.store.GetArmorGirl(ownerUID, armorGirlID); ok && ag != nil {
		info.TableID = ag.TableID
		info.Level = ag.Level
		info.Star = ag.Star
		info.AwakeLevel = ag.AwakeLevel
		info.Rank = ag.Rank
		info.Combat = h.pvpPanelCombat(ag)
		if h.cfg != nil {
			if c, ok2 := h.cfg.GetArmorGirl(ag.TableID); ok2 && c != nil {
				info.ShowID = c.ShowAG
			}
		}
		return info
	}
	// 存档里找不到（对手已删档/编队残留）：保留 id 让客户端至少能显示立绘占位，
	// 其余字段留 0 —— 与「查不到就不下发数值」的既有口径一致。
	info.TableID = armorGirlID
	if h.cfg != nil {
		if c, ok := h.cfg.GetArmorGirl(armorGirlID); ok && c != nil {
			info.ShowID = c.ShowAG
		}
	}
	return info
}

// agShowID 返回战姬的立绘 id（ArmorgirlData.showAG）。
func (h *PVPHandler) agShowID(tableID int32) int32 {
	if h.cfg == nil {
		return 0
	}
	if ag, ok := h.cfg.GetArmorGirl(tableID); ok && ag != nil {
		return ag.ShowAG
	}
	return 0
}

// npcPanelCombat 由 ArenamaderobotData 的「等级/星级/觉醒/军衔」构造一只**无装备**
// 的战姬并走同一套面板装配（t41/N12）。
//
// 【为什么不再用裸 base】旧实现只把 ArmorgirlData 的 baseHP/baseAtk/baseDef/speed
// 塞进 CountFightValue，等级只作为 CountFightValue 的等级系数参与，**星级成长、
// 觉醒/科技加成全部丢失**。而势力面板（game.BuildArmorGirlInfo）与客户端
// UIAGInfo_StrongTabCtrl.lua:862-897 的口径是：
//
//	base = meta.BaseAtk + starCfg.AtkGrow*(level-1) → 再叠 tech（觉醒）→ 再叠 bonus
//
// 竞技场 NPC 的真实构成就是 ArenamaderobotData 的四列（agLevel/agStar/agAwake/agRank），
// 因此用它们构造 model.ArmorGirl 后调用同一装配，是唯一不引入第二套公式的做法。
// 无装备/无猫球/无专武是数据事实（NPC 不拥有这些），不是缺省猜测。
func (h *PVPHandler) npcPanelCombat(made *config.ArenaMadeRobotConfig) int32 {
	if made == nil || h.cfg == nil {
		return 0
	}
	if _, ok := h.cfg.GetArmorGirl(made.ArmorGirlID); !ok {
		return 0
	}
	ag := armorGirlFromMadeRobot(made, 0, nil)
	// deps 全空：NPC 没有装备/猫球/专武（ArenamaderobotData 无对应列）。
	return panelCombat(ag, game.AttrDeps{})
}

// ---- 13000 PvPMain ----

// HandlePvPMain 处理 13000：主界面全量（兼容旧直接调用方，忽略 13011 赛季切换推送）。
func (h *PVPHandler) HandlePvPMain(uid int32, body []byte) []byte {
	rsp, _, _ := h.HandlePvPMainWithPushes(uid, body)
	return rsp
}

// HandlePvPMainWithPushes 处理 13000：主界面全量，并返回跨赛季 13011 推送与 10011 增量。
//
// 客户端 JJCDataManager.Init（Data/JJCDataManager.lua:115-165）对 PvPMain_S2C 的
// 每个 required 字段都无 nil 守卫，因此这里必须全部写满（见 pb 层 BuildPvPMainS2C）。
func (h *PVPHandler) HandlePvPMainWithPushes(uid int32, body []byte) ([]byte, *HandlerSync, []DomainPush) {
	no, err := pb.PvPMainReq(body)
	if err != nil {
		log.Printf("[PVP] 13000 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPMainS2C(&pb.PvPMainS2C{ErrorCode: int32(pb.Err_ParamError)}), nil, nil
	}
	now := pvpNowTime().Unix()
	season, _ := h.arenaSeasonOrReport(now)
	st, sync, pushes, err := h.ensurePVPDefaultsWithRollover(uid, season, now)
	if err != nil {
		log.Printf("[PVP] 13000 uid=%d 存档不可用 err=%v", uid, err)
		return pb.BuildPvPMainS2C(&pb.PvPMainS2C{ErrorCode: int32(pb.Err_ParamError)}), nil, nil
	}
	if no != 0 && st.No != 0 && no != st.No && (season == nil || no != season.ArenaType) {
		log.Printf("[PVP] 13000 uid=%d 请求 no=%d 与当前赛季 id=%d/type=%d 不一致，按当前赛季回包",
			uid, no, st.No, func() int32 {
				if season != nil {
					return season.ArenaType
				}
				return 0
			}())
	}
	// 收集未读离线防守战报，并在落盘标记 OfflineRead=true，避免每次进入演习主界面重复弹窗。
	var unreadOffline []*model.PVPHistory
	for _, hist := range st.History {
		if hist != nil && hist.HasDirection && !hist.IsAttack && !hist.OfflineRead {
			unreadOffline = append(unreadOffline, hist)
		}
	}
	if len(unreadOffline) > 0 {
		_, _ = h.store.WithCombat(uid, func(_ *model.CombatState, p *model.Player) error {
			pvp := storage.EnsurePVPLocked(p)
			for _, hist := range pvp.History {
				if hist != nil && hist.HasDirection && !hist.IsAttack && !hist.OfflineRead {
					hist.OfflineRead = true
				}
			}
			return nil
		})
	}
	return pb.BuildPvPMainS2C(h.buildMainS2C(uid, st, unreadOffline)), sync, pushes
}

// selfWeeklyLeaderboardRank 返回玩家在周段位榜（PVPRankRows）中的 1 基名次，未上榜返回 0。
func (h *PVPHandler) selfWeeklyLeaderboardRank(uid int32) int32 {
	if h.store == nil || uid <= 0 {
		return 0
	}
	rows := h.store.PVPRankRows(0)
	for i, r := range rows {
		if r.UID == uid {
			return int32(i + 1)
		}
	}
	return 0
}

// selfSeasonLeaderboardRank 返回玩家在赛季积分榜（PVPSeasonRankRows）中的 1 基名次，未上榜返回 0。
func (h *PVPHandler) selfSeasonLeaderboardRank(uid int32) int32 {
	if h.store == nil || uid <= 0 {
		return 0
	}
	rows := h.store.PVPSeasonRankRows(0)
	for i, r := range rows {
		if r.UID == uid {
			return int32(i + 1)
		}
	}
	return 0
}

// buildMainS2C 组装 PvPMain_S2C。
func (h *PVPHandler) buildMainS2C(uid int32, st *model.PVPState, unreadOffline []*model.PVPHistory) *pb.PvPMainS2C {
	attackPct, _, _ := pvpSafeAttackStats(st)
	defendPct, _, _ := pvpSafeDefendStats(st)
	leaderboardRank := h.selfWeeklyLeaderboardRank(uid)
	group := st.Group
	groupCount := h.pvpGroupCount()
	if group < 1 || group > groupCount {
		group = pvpGroupForUID(uid, groupCount)
	}
	attackSquadID := st.AttackSquadID
	if attackSquadID <= 0 {
		attackSquadID = defaultPVPAttackSquadID
	}
	out := &pb.PvPMainS2C{
		ErrorCode:         int32(pb.Err_Success),
		Season:            st.Season,
		Group:             group,
		LastTime:          st.LastTime,
		Score:             st.Score,
		Ranking:           leaderboardRank,
		Wins:              st.CurrentStreak,
		Attack:            attackPct,
		Defend:            defendPct,
		RefreshTime:       st.RefreshTime,
		RefreshTimes:      st.RefreshTimes,
		ChallengeTimes:    st.ChallengeTimes,
		AttackSquadID:     attackSquadID,
		No:                st.No,
		Auto:              st.Auto,
		ChallengeBuyTimes: st.ChallengeBuyTimes,
		RepeatTimes:       st.RepeatTimes,
		SeasonScore:       st.SeasonScore,
	}
	for _, e := range st.Enemies {
		if ag := h.pvpEnemyToPB(uid, e); ag != nil {
			out.List = append(out.List, ag)
		}
	}
	// 训练模式 NPC 池独立于实战 Enemies（来自 ArenarobotData type==2），并携带每只 NPC 的冷却截止时间戳。
	npcSrc := st.NpcList
	if len(npcSrc) == 0 {
		npcSrc = h.buildTrainingNPCListLocked()
	}
	for _, e := range npcSrc {
		if e == nil || e.RobotID <= 0 {
			continue
		}
		out.NpcList = append(out.NpcList, &pb.PvPNpc{
			ID:          e.RobotID,
			RefreshTime: int32(pvpNpcCoolUntil(st, e.RobotID)),
			Ag:          h.pvpEnemyToPB(uid, e),
		})
	}
	for _, slot := range st.DefendSet {
		if slot == nil {
			continue
		}
		out.ArmorGirlSet = append(out.ArmorGirlSet, &pb.ArmorGirlFormation{
			Position:    agInt32(slot.Position),
			ArmorGirlId: agInt32(slot.ArmorGirlID),
			IsMain:      agBool(slot.IsMain),
			// 归一：UIJJCDefTeamInfoCtrl :227 取该值直传 TeamGetAgAutoSkillC2S，
			// 0 会让 UIAutoSettingCtrl.RefreshSkill 匹配不到档位而崩（见 normalizeAutoSkillIndex）。
			AutoSkillIndex: agInt32(normalizeAutoSkillIndex(slot.AutoSkillIndex)),
		})
	}
	// 仅下发未读的离线防守战报（UIJJCMainCtrl.lua:60-63 收到非空即弹 UIJJCOfflineBattle）。
	for _, hist := range unreadOffline {
		if hist == nil {
			continue
		}
		out.History = append(out.History, &pb.PvPOfflineHistory{
			Name:   hist.OpponentName,
			Score:  hist.Score,
			Honour: hist.Honour,
			Status: hist.Status,
		})
	}
	return out
}

// defaultPVPAttackSquadID 演习进攻编队默认队号（SystemconfigData_Xls 99900052.data3["pvp"] = [61..64]）。
const defaultPVPAttackSquadID int32 = 61

// ---- 13001 SetDefendArmorGirlFormation ----

// HandleSetDefendFormation 处理 13001：保存防守编队（兼容旧调用方，忽略 10011 增量）。
func (h *PVPHandler) HandleSetDefendFormation(uid int32, body []byte) []byte {
	rsp, _ := h.HandleSetDefendFormationWithSync(uid, body)
	return rsp
}

// HandleSetDefendFormationWithSync 处理 13001：保存防守编队并返回 inPVP 状态翻转战姬的 10011 增量。
func (h *PVPHandler) HandleSetDefendFormationWithSync(uid int32, body []byte) ([]byte, *HandlerSync) {
	_, set, err := pb.SetDefendFormationReq(body)
	if err != nil {
		log.Printf("[PVP] 13001 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
	}
	if len(set) == 0 {
		log.Printf("[PVP] 13001 uid=%d 空编队被拒（客户端 UIJJCDefTeamInfoCtrl 至少要 1 名战姬）", uid)
		return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
	}
	slots := make([]*model.PVPFormationSlot, 0, len(set))
	seenPos := make(map[int32]bool, 4)
	seenGUID := make(map[int32]bool, 4)
	for _, f := range set {
		if f == nil || f.GetArmorGirlId() == 0 {
			continue
		}
		if f.GetArmorGirlId() < 0 {
			log.Printf("[PVP] 13001 uid=%d 非法 armorGirlId=%d，拒绝", uid, f.GetArmorGirlId())
			return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
		}
		pos := f.GetPosition()
		if pos < 1 || pos > 4 {
			log.Printf("[PVP] 13001 uid=%d 非法站位 pos=%d（仅允许 1..4），拒绝", uid, pos)
			return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
		}
		if seenPos[pos] {
			log.Printf("[PVP] 13001 uid=%d 重复站位 pos=%d，拒绝", uid, pos)
			return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
		}
		if seenGUID[f.GetArmorGirlId()] {
			log.Printf("[PVP] 13001 uid=%d 重复战姬 GUID=%d，拒绝", uid, f.GetArmorGirlId())
			return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
		}
		seenPos[pos] = true
		seenGUID[f.GetArmorGirlId()] = true
		slots = append(slots, &model.PVPFormationSlot{
			Position:       pos,
			ArmorGirlID:    f.GetArmorGirlId(),
			IsMain:         f.GetIsMain(),
			AutoSkillIndex: f.GetAutoSkillIndex(),
		})
	}
	if len(slots) == 0 || len(slots) > 4 {
		return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
	}
	// armorGirlId 是战姬实例 GUID，必须属于本 UID、允许上阵（99900134），且不得违反 ArmorgirlData.SameAG 同角色互斥（UIJJCDefTeamInfoCtrl.lua:454-463）。
	tableIDs := make([]int32, 0, len(slots))
	for _, s := range slots {
		agInfo, ok := h.store.ArmorGirlInfoByGUID(uid, s.ArmorGirlID)
		if !ok || agInfo == nil {
			log.Printf("[PVP] 13001 uid=%d armorGirlId=%d 不属于本 UID 或不存在，拒绝", uid, s.ArmorGirlID)
			return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
		}
		tid := agInfo.GetTableId()
		if h.cfg != nil && h.cfg.IsArmorGirlForbidBattle(tid) {
			log.Printf("[PVP] 13001 uid=%d 禁上阵战姬 tableId=%d（99900134），拒绝", uid, tid)
			return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
		}
		for _, prevTID := range tableIDs {
			if prevTID == tid || (h.cfg != nil && h.cfg.AreArmorGirlsSameAGConflict(prevTID, tid)) {
				log.Printf("[PVP] 13001 uid=%d 同名/sameAg 战姬冲突 (%d vs %d)，拒绝", uid, prevTID, tid)
				return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
			}
		}
		tableIDs = append(tableIDs, tid)
	}
	savedSlots, changedGUIDs, err := h.store.SetPVPDefendFormation(uid, slots)
	if err != nil {
		log.Printf("[PVP] 13001 uid=%d 落盘失败 err=%v", uid, err)
		return pb.BuildSetDefendFormationS2C(int32(pb.Err_ParamError), nil), nil
	}
	var sync *HandlerSync
	if len(changedGUIDs) > 0 {
		changedAGs := make([]*pb.ArmorGirlInfo, 0, len(changedGUIDs))
		for _, gid := range changedGUIDs {
			if ag, ok := h.store.FindPlayerArmorGirl(uid, gid); ok && ag != nil {
				if info := buildPlayerArmorGirlInfo(h.store, uid, ag); info != nil {
					changedAGs = append(changedAGs, info)
				}
			}
		}
		if len(changedAGs) > 0 {
			sync = &HandlerSync{ArmorGirls: changedAGs}
		}
	}
	log.Printf("[PVP] 13001 uid=%d 保存防守编队 %d 只（inPVP 变更 %d 只）", uid, len(savedSlots), len(changedGUIDs))
	// 回包原样回放服务端已存的编队（含已继承的 AutoSkillIndex）
	echo := make([]*pb.ArmorGirlFormation, 0, len(savedSlots))
	for _, s := range savedSlots {
		echo = append(echo, &pb.ArmorGirlFormation{
			Position:    agInt32(s.Position),
			ArmorGirlId: agInt32(s.ArmorGirlID),
			IsMain:      agBool(s.IsMain),
			// 归一：回包会被客户端写入本地编队并在下次打开时回传（同上）。
			AutoSkillIndex: agInt32(normalizeAutoSkillIndex(s.AutoSkillIndex)),
		})
	}
	return pb.BuildSetDefendFormationS2C(int32(pb.Err_Success), echo), sync
}

// ---- 13002 PvPSettleAccounts ----

// HandleSettleAccounts 处理 13002：竞技场战斗结算。
//
// 【服务端权威判胜】
// 客户端 RequestCenter.SendMsg_PvPSettleAccounts 打的包体**只有 no**
// （PVP.proto:108-110），战斗胜负走 UI 参数不进 protobuf。因此胜负的唯一
// 可信来源是服务端自己的账本，与 2003 SettleAccounts 完全同构：
//
//  1. 取本局进图会话 storage.GetActiveBattleSessionByUID(uid)；
//  2. 竞技场进图时 sectionId 是**对手 uid**（UIJJCEnemyInfoCtrl.lua:476-505
//     把 m_Data.uid 当 sectionId 传给 SendMsg_ChoiceSection）；
//  3. 用 storage.LastWonBattle(uid, 对手uid) 判断该对手是否被清场记账过。
//
// 没有会话 / 没有记账 = 本局未胜：如实按失败结算，绝不给胜利。
// HandleSettleAccounts 处理 13002：竞技场战斗结算（兼容旧调用方，忽略 13009 推送）。
func (h *PVPHandler) HandleSettleAccounts(uid int32, body []byte) ([]byte, *HandlerSync) {
	rsp, sync, _ := h.HandleSettleAccountsWithPushes(uid, body)
	return rsp, sync
}

// HandleSettleAccountsWithPushes 处理 13002：竞技场战斗结算并返回升段 13009 推送。
func (h *PVPHandler) HandleSettleAccountsWithPushes(uid int32, body []byte) ([]byte, *HandlerSync, []DomainPush) {
	if _, err := pb.PvPMainReq(body); err != nil { // PvPSettleAccounts 的包体与 PvPMain 同形（no=1）
		log.Printf("[PVP] 13002 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPSettleS2C(int32(pb.Err_ParamError), 0, 0, nil, false, false, 0), nil, nil
	}
	nowTime := pvpNowTime()
	now := nowTime.Unix()

	sessSectionID, _, hasSess, alreadySettled := h.store.ClaimActiveBattleSessionForSettle(uid)
	if alreadySettled || !hasSess || sessSectionID == 0 {
		log.Printf("[PVP] 13002 uid=%d 拒绝结算（hasSess=%v section=%d alreadySettled=%v）", uid, hasSess, sessSectionID, alreadySettled)
		return pb.BuildPvPSettleS2C(int32(pb.Err_ParamError), 0, 0, nil, false, false, 0), nil, nil
	}

	opponentUID := sessSectionID

	isWin := false
	battleID := int32(0)
	if opponentUID != 0 {
		if last, ok := h.store.ConsumeLastWonBattle(uid, opponentUID); ok {
			isWin = true
			battleID = last
			log.Printf("[PVP] 13002 uid=%d 服务端账本显示对手 %d 已被清场并核销（battle=%d）-> WIN", uid, opponentUID, last)
		}
	}

	// 伤害遥测 -> DEMAGEINFO（复用 2003 的同一真源）
	demage := h.pvpDamageInfo(uid, opponentUID)
	season, _ := h.arenaSeasonOrReport(now)
	var arenaRanks []*config.ArenaRankConfig
	if h.cfg != nil {
		arenaRanks = h.cfg.ArenaRanks()
	}

	// 事务外解析目标类型（训练 NPC vs 真实玩家镜像 vs 实战机器人），禁止在 WithCombat 闭包内再加 Store 锁。
	absTarget := opponentUID
	if absTarget < 0 {
		absTarget = -absTarget
	}
	var defenderPlayer *model.Player
	if opponentUID > 0 && opponentUID != uid {
		if dp, ok := h.store.SnapshotPlayer(opponentUID); ok && dp != nil {
			defenderPlayer = dp
		}
	}
	var trainingNPC *config.ArenaRobotConfig
	if absTarget > 0 && h.cfg != nil {
		if r, ok := h.cfg.ArenaRobotByID(absTarget); ok && r != nil && r.Type == 2 {
			if opponentUID < 0 || defenderPlayer == nil {
				trainingNPC = r
			}
		}
	}
	var attackerName string
	var attackerLevel, attackerIcon, attackerHead int32
	if ap, ok := h.store.GetPlayer(uid); ok && ap != nil {
		attackerName = ap.Name
		attackerLevel = ap.Level
		attackerIcon = ap.Icon
		attackerHead = ap.HeadFrame
	}
	// 事务外预先采样双方战姬阵容快照，供 13007 HistoryAg.Formation 展示（禁止在 WithCombat 闭包内再加 Store 锁）。
	var oppHistoryFormation []*model.PVPHistoryFormationSlot
	var attackerHistoryFormation []*model.PVPHistoryFormationSlot
	if trainingNPC == nil && opponentUID != 0 {
		if defenderPlayer != nil {
			oppHistoryFormation = h.historyFormationFromPB(h.enemyFormation(uid, &model.PVPEnemy{RobotID: -defenderPlayer.UID}))
		} else if absTarget > 0 {
			oppHistoryFormation = h.historyFormationFromPB(h.enemyFormation(uid, &model.PVPEnemy{RobotID: absTarget}))
		}
		if defenderPlayer != nil {
			attackerHistoryFormation = h.historyFormationFromAttackSquad(uid, 0)
		}
	}

	var (
		newScore         int32
		newSeasonScore   int32
		attackerOldScore int32
		scoreDelta       int32
		honour           int32
		repeat           int32
		isHuman          bool
		isRevenge        bool
		defProtected     bool
		realDefenderUID  int32
		startRankID      int32 = 35
		endRankID        int32 = 35
		rawRankRewards   []*pb.Reward
	)
	var err error
	_, err = h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		pvp := storage.EnsurePVPLocked(p)
		syncPVPDailyResetLocked(pvp, nowTime)
		syncPVPRankClaimSeasonLocked(pvp, season)
		if season != nil {
			if pvp.No == 0 {
				pvp.No = season.ID
			}
			if pvp.Season == 0 {
				pvp.Season = season.SeasonNum
			}
			if int64(pvp.LastTime) <= now {
				pvp.LastTime = int32(config.ArenaSeasonEndUnix(season, now))
			}
		}
		if pvp.AttackSquadID <= 0 {
			pvp.AttackSquadID = defaultPVPAttackSquadID
		}
		pvp.ChallengeTimes++ // 已用次数（客户端显示 上限 - challengeTimes，见 UIJJCMainCtrl:186-193）

		// 训练模式 NPC（Help_content_101301 desc20-22）：
		// 消耗挑战次数、写入单 NPC 冷却、发放训练军章（npcReward1/npcReward2），
		// 绝不改动实战段位积分、赛季分、胜场、进攻场次或连胜。
		if trainingNPC != nil {
			cdSec := int64(trainingNPC.RefreshTime)
			if cdSec <= 0 {
				cdSec = 36000
			}
			pvp.NpcCooldowns = pvpSetNpcCooldown(pvp.NpcCooldowns, trainingNPC.ID, now+cdSec)
			if isWin {
				honour = trainingNPC.NpcReward1
			} else {
				honour = trainingNPC.NpcReward2
			}
			pvp.ActiveBattleTargetID = 0
			pvp.ActiveBattleIsRevenge = false
			pvp.ActiveBattleHistoryID = ""
			pvp.ActiveBattleAuto = false
			newScore = pvp.Score
			scoreDelta = 0
			repeat = pvp.RepeatTimes
			isHuman = false
			return nil
		}

		// 客户端 UIJJCBattleOverCtrl.lua:122-152 用 isHuman==true 表示「实战模式」（展示积分变更并回到实战页签），
		// isHuman==false 表示「训练模式 NPC」（隐藏积分并切回训练页签）；因此实战机器人(type=1)与真人镜像均须为 true。
		isHuman = true
		// 判定是否命中本轮 Enemies 卡片，以及是否为真实玩家镜像（仅真实玩家更新对方防守统计与战报）。
		var matchedEnemy *model.PVPEnemy
		for _, e := range pvp.Enemies {
			if e == nil {
				continue
			}
			if opponentUID != 0 && (e.RobotID == -opponentUID || e.RobotID == opponentUID) {
				matchedEnemy = e
				if e.RobotID < 0 {
					realDefenderUID = -e.RobotID
				}
				break
			}
		}
		if realDefenderUID == 0 && defenderPlayer != nil {
			realDefenderUID = defenderPlayer.UID
		}

		// 判定是否属于复仇战（desc15-16）：命中一条未复仇的防守失败记录，
		// 且当前不是实战卡片列表里尚未击败的普通对手，或 2002 ChoiceSection 显式标记了该目标复仇。
		explicitRevenge := pvp.ActiveBattleIsRevenge &&
			(pvp.ActiveBattleTargetID == 0 || pvp.ActiveBattleTargetID == opponentUID || pvp.ActiveBattleTargetID == -opponentUID)
		var revengeHist *model.PVPHistory
		if opponentUID != 0 && (matchedEnemy == nil || matchedEnemy.Beaten || explicitRevenge) {
			if pvp.ActiveBattleHistoryID != "" {
				for _, hist := range pvp.History {
					if hist == nil || !hist.HasDirection || hist.IsAttack || hist.Status || hist.Revenge {
						continue
					}
					if hist.BattleHistoryID == pvp.ActiveBattleHistoryID &&
						(hist.OpponentUID == opponentUID || hist.OpponentUID == -opponentUID) {
						revengeHist = hist
						break
					}
				}
			}
			if revengeHist == nil {
				for _, hist := range pvp.History {
					if hist == nil || !hist.HasDirection || hist.IsAttack || hist.Status || hist.Revenge {
						continue
					}
					if hist.OpponentUID == opponentUID || hist.OpponentUID == -opponentUID {
						revengeHist = hist
						break
					}
				}
			}
		}
		isRevenge = revengeHist != nil
		if revengeHist != nil {
			revengeHist.Revenge = true
		}
		pvp.ActiveBattleTargetID = 0
		pvp.ActiveBattleIsRevenge = false
		pvp.ActiveBattleHistoryID = ""
		pvp.ActiveBattleAuto = false

		// 规范化对手 key（用于当日 3 次上限与同刷新 2 败保护统计）。
		oppKey := opponentUID
		if matchedEnemy != nil {
			oppKey = -matchedEnemy.RobotID
		} else if realDefenderUID > 0 {
			oppKey = realDefenderUID
		}
		if oppKey != 0 {
			pvp.OppDailyAttacks = pvpIncOppRecord(pvp.OppDailyAttacks, oppKey)
		}

		var rkCfg *config.ArenaRankConfig
		if h.cfg != nil {
			if rk, ok := h.cfg.ArenaRankForScore(pvp.Score); ok && rk != nil {
				rkCfg = rk
				startRankID = rk.ID
			}
		}
		rule := config.ArenaMatchRuleForScore(pvp.Score)

		// GP-2：无论是胜是负，实战进攻总场次都必须 +1。
		pvp.Attack++

		delta := int32(0)
		coinDelta := int32(0)
		if isWin {
			pvp.Wins++
			pvp.CurrentStreak++
			pvp.RepeatTimes++
			if pvp.CurrentStreak > pvp.BestStreak {
				pvp.BestStreak = pvp.CurrentStreak
			}
			if pvp.CurrentStreak > pvp.Best.Wins {
				pvp.Best.Wins = pvp.CurrentStreak
			}
			if matchedEnemy != nil {
				matchedEnemy.Beaten = true
			}
			if isRevenge {
				if rkCfg != nil && rkCfg.RevengeWinReward1 != 0 {
					delta = rkCfg.RevengeWinReward1
				} else if rkCfg != nil && rkCfg.AttWinReward1 != 0 {
					delta = rkCfg.AttWinReward1 * 2
				} else if rule.AttWinScore != 0 {
					delta = rule.AttWinScore * 2
				} else {
					delta = 20
				}
				if rkCfg != nil && rkCfg.RevengeWinReward2 != 0 {
					coinDelta = rkCfg.RevengeWinReward2
				} else if rkCfg != nil && rkCfg.AttWinReward2 != 0 {
					coinDelta = rkCfg.AttWinReward2 * 2
				} else {
					coinDelta = rule.AttWinCoin * 2
				}
			} else {
				if rkCfg != nil && rkCfg.AttWinReward1 != 0 {
					delta = rkCfg.AttWinReward1
				} else {
					delta = rule.AttWinScore
				}
				if delta == 0 {
					delta = 10
				}
				if rkCfg != nil && rkCfg.AttWinReward2 != 0 {
					coinDelta = rkCfg.AttWinReward2
				} else {
					coinDelta = rule.AttWinCoin
				}
			}
			// GP-4（desc7-10）：连胜加成（>4:+1, >8:+2, >12:+3 积分与军章）。
			sBonus, cBonus := pvpStreakBonus(season, pvp.CurrentStreak)
			delta += sBonus
			coinDelta += cBonus
			pvp.Week.Score += delta
		} else {
			pvp.CurrentStreak = 0
			pvp.RepeatTimes = 0
			prevLosses := int32(0)
			if oppKey != 0 {
				prevLosses = pvpGetOppRecord(pvp.OppRefreshLosses, oppKey)
				pvp.OppRefreshLosses = pvpIncOppRecord(pvp.OppRefreshLosses, oppKey)
			}
			if matchedEnemy != nil {
				matchedEnemy.Repeats++
			}
			if isRevenge {
				if rkCfg != nil {
					delta = rkCfg.RevengeLoseReward1
					coinDelta = rkCfg.RevengeLoseReward2
				} else {
					delta = rule.AttLoseScore
					coinDelta = rule.AttLoseCoin
				}
			} else {
				if rkCfg != nil {
					delta = rkCfg.AttLoseReward1
					coinDelta = rkCfg.AttLoseReward2
				} else {
					delta = rule.AttLoseScore
					coinDelta = rule.AttLoseCoin
				}
			}
			// GP-4（desc18）：两次刷新间对同一对手已败 2 次后，再败不再扣分且守方不加分。
			if prevLosses >= 2 {
				delta = 0
				defProtected = true
			}
		}

		prevScore := pvp.Score
		attackerOldScore = prevScore
		pvp.Score += delta
		if pvp.Score < 0 {
			pvp.Score = 0
		}
		scoreDelta = pvp.Score - prevScore
		pvp.SeasonScore += scoreDelta
		if pvp.SeasonScore < 0 {
			pvp.SeasonScore = 0
		}
		if pvp.Score > pvp.Best.Score {
			pvp.Best.Score = pvp.Score
		}
		// Week/Best 的 Attack/Defend 为胜率百分比 0..100（UIJJCBattleListCtrl.lua:89-90,101-102 展示 "%"）。
		atkPct, _, _ := pvpSafeAttackStats(pvp)
		defPct, _, _ := pvpSafeDefendStats(pvp)
		pvp.Week.Attack = atkPct
		pvp.Week.Defend = defPct
		if atkPct > pvp.Best.Attack {
			pvp.Best.Attack = atkPct
		}
		if defPct > pvp.Best.Defend {
			pvp.Best.Defend = defPct
		}
		if h.cfg != nil {
			if rk, ok := h.cfg.ArenaRankForScore(pvp.Score); ok && rk != nil {
				pvp.Ranking = rk.Rank
				endRankID = rk.ID
			}
		}
		// W4-1b（方案甲）：仅胜利时结算本赛季首次达标的升段奖励（ArenaData id 1..34，
		// 排除起始段 35 及 RewardpoolData 中的 (0,0) 占位行），按赛季号幂等。
		if isWin && h.cfg != nil && len(arenaRanks) > 0 {
			claimedSet := make(map[int32]bool, len(pvp.ClaimedRankIDs))
			for _, id := range pvp.ClaimedRankIDs {
				claimedSet[id] = true
			}
			for _, rc := range arenaRanks {
				if rc == nil || rc.ID < 1 || rc.ID > 34 || rc.UpIntegral <= 0 || rc.UpIntegral > pvp.Score {
					continue
				}
				if claimedSet[rc.ID] {
					continue
				}
				rws := pvpArenaRankRewardEntries(h.cfg, rc)
				claimedSet[rc.ID] = true
				pvp.ClaimedRankIDs = append(pvp.ClaimedRankIDs, rc.ID)
				rawRankRewards = append(rawRankRewards, rws...)
			}
			if len(pvp.ClaimedRankIDs) > 1 {
				sort.Slice(pvp.ClaimedRankIDs, func(i, j int) bool { return pvp.ClaimedRankIDs[i] < pvp.ClaimedRankIDs[j] })
			}
		}
		oppName, oppLevel, oppIcon, oppHead, oppScore := pvpEnemyMetaForHistory(pvp, matchedEnemy, defenderPlayer, opponentUID)
		pvp.History = append([]*model.PVPHistory{{
			OpponentName:      oppName,
			OpponentUID:       oppKey,
			IsAttack:          true,
			HasDirection:      true,
			OpponentLevel:     oppLevel,
			OpponentIcon:      oppIcon,
			OpponentHead:      oppHead,
			OpponentScore:     oppScore,
			Score:             scoreDelta,
			Honour:            coinDelta,
			Status:            isWin,
			IsRevengeHistory:  isRevenge,
			BattleHistoryID:   nextPVPBattleHistoryID(uid, oppKey, now),
			Time:              int32(now),
			OfflineRead:       true, // 主动进攻记录不弹「离线战报」
			OpponentFormation: oppHistoryFormation,
		}}, pvp.History...)
		if len(pvp.History) > pvpHistoryLimit {
			pvp.History = pvp.History[:pvpHistoryLimit]
		}
		newScore = pvp.Score
		newSeasonScore = pvp.SeasonScore
		honour = coinDelta
		repeat = pvp.RepeatTimes
		return nil
	})
	if err != nil {
		log.Printf("[PVP] 13002 uid=%d 落盘失败 err=%v", uid, err)
		return pb.BuildPvPSettleS2C(int32(pb.Err_ParamError), 0, 0, nil, false, false, 0), nil, nil
	}

	// GP-4（desc12-16）：进攻真人玩家镜像时，更新守方防守积分、胜负统计与防守战报（供守方发起复仇）。
	if trainingNPC == nil && realDefenderUID > 0 && realDefenderUID != uid && defenderPlayer != nil {
		// 跨赛季保护：若离线守方仍停留在旧赛季，先幂等结算其旧赛季奖励并切至当前赛季，
		// 避免新赛季防守战报与积分变更污染旧赛季结算。
		if season != nil && (defenderPlayer.Combat == nil || defenderPlayer.Combat.PVP == nil || defenderPlayer.Combat.PVP.Season != season.SeasonNum) {
			_, _, _, _ = h.ensurePVPDefaultsWithRollover(realDefenderUID, season, now)
		}
		defWin := !isWin
		_, _ = h.store.WithCombat(realDefenderUID, func(dc *model.CombatState, dp *model.Player) error {
			defPVP := storage.EnsurePVPLocked(dp)
			syncPVPDailyResetLocked(defPVP, nowTime)
			defPVP.Defend++
			var defRK *config.ArenaRankConfig
			if h.cfg != nil {
				if rk, ok := h.cfg.ArenaRankForScore(defPVP.Score); ok && rk != nil {
					defRK = rk
				}
			}
			defDelta := int32(0)
			if defWin {
				defPVP.DefendWin++
				if !defProtected {
					if defRK != nil {
						defDelta = defRK.DefWinReward1
					} else {
						defDelta = 10
					}
				}
			} else {
				defPVP.DefendFail++
				if defRK != nil {
					defDelta = defRK.DefLoseReward1
				}
			}
			prevDef := defPVP.Score
			defPVP.Score += defDelta
			if defPVP.Score < 0 {
				defPVP.Score = 0
			}
			appliedDefDelta := defPVP.Score - prevDef
			defPVP.SeasonScore += appliedDefDelta
			if defPVP.SeasonScore < 0 {
				defPVP.SeasonScore = 0
			}
			if defPVP.Score > defPVP.Best.Score {
				defPVP.Best.Score = defPVP.Score
			}
			defPct, _, _ := pvpSafeDefendStats(defPVP)
			if defPVP.Week != nil {
				defPVP.Week.Defend = defPct
			}
			if defPVP.Best != nil && defPct > defPVP.Best.Defend {
				defPVP.Best.Defend = defPct
			}
			if h.cfg != nil {
				if rk, ok := h.cfg.ArenaRankForScore(defPVP.Score); ok && rk != nil {
					defPVP.Ranking = rk.Rank
				}
			}
			defPVP.History = append([]*model.PVPHistory{{
				OpponentName:      attackerName,
				OpponentUID:       uid,
				IsAttack:          false,
				HasDirection:      true,
				OpponentLevel:     attackerLevel,
				OpponentIcon:      attackerIcon,
				OpponentHead:      attackerHead,
				OpponentScore:     attackerOldScore,
				Score:             appliedDefDelta,
				Status:            defWin,
				IsRevengeHistory:  isRevenge,
				BattleHistoryID:   nextPVPBattleHistoryID(uid, realDefenderUID, now),
				Time:              int32(now),
				OfflineRead:       false, // 未读离线防守战报：守方下次 13000 弹一次后标记已读
				OpponentFormation: attackerHistoryFormation,
			}}, defPVP.History...)
			if len(defPVP.History) > pvpHistoryLimit {
				defPVP.History = defPVP.History[:pvpHistoryLimit]
			}
			return nil
		})
	}
	h.store.RecomputeTaskProgress(uid)
	// W4-3：在统一任务进度入口登记演习事件（推进公会周常 1003 funType=46；
	// 主任务 funType=46 仍优先取 facts.pvpExercise，不重复计数）。
	h.store.RecordTaskEvents(uid, []storage.TaskEvent{{Key: storage.TaskCounterExercise, Delta: 1}})
	if trainingNPC == nil && season != nil && newSeasonScore > 0 && len(season.SeasonScoreReward) > 0 {
		h.store.ClaimArenaSeasonScoreRewards(uid, h.cfg, season, newSeasonScore)
	}
	rankRewards := mergePVPRewards(rawRankRewards)
	var grantAll []*pb.Reward
	if honour > 0 && opponentUID != 0 {
		// 演习勋章 (1025)：客户端 UIJJCBattleOverCtrl.lua:125,138 与演习商店 63000007 货币真源。
		grantAll = append(grantAll, &pb.Reward{DefId: agInt32(pvpMedalCurrencyID), Count: agInt32(honour)})
	}
	if len(rankRewards) > 0 {
		grantAll = append(grantAll, rankRewards...)
	}
	var sync *HandlerSync
	if len(grantAll) > 0 {
		// 单次 grantRoutedRewardsSync 统一入账 1025 + 升段奖励，避免二次覆盖 10011 增量。
		sync, _ = grantRoutedRewardsSync(h.store, h.cfg, uid, grantAll)
		if sync.Empty() {
			sync = nil
		}
	}
	var pushes []DomainPush
	// 演习结算回包 PvPSettleAccounts_S2C（PVP.proto:112-120）仅含本场积分差值与勋章，
	// 客户端 DataManager.OnPvPSettleAccountsCallBack（DataManager.lua:3754-3764）不更新 JJCDataManager，
	// 且 UIJJCBattleOverCtrl.ClosePanel -> PanelManager.MapToUIJJCMain 直接重开 UIJJCMain 而不重发 13000。
	// 因此在 13002 攻守双方均落盘后附推最新 13000 PvPMain_S2C（HTTP trailingPushes / TCP 紧随主包），
	// 让客户端 OnPvPMainCallBack -> JJCDataManager.Init(msg) 实时同步积分、排名、连胜、胜率、剩余次数、
	// 5胜进度、对手卡片击败/再战状态与训练 NPC 冷却；history 置空以保留未读离线防守战报给显式 13000 弹出。
	if cs, ok := h.store.CombatSnapshot(uid); ok && cs != nil && cs.PVP != nil {
		pushes = append(pushes, DomainPush{
			CmdID: int32(pb.CmdEnum_CmdEnum_PvPMain),
			Body:  pb.BuildPvPMainS2C(h.buildMainS2C(uid, cs.PVP, nil)),
		})
	}
	if len(rankRewards) > 0 {
		pushes = append(pushes, DomainPush{
			CmdID: int32(pb.CmdEnum_CmdEnum_PvPRankUpPush),
			Body:  h.BuildRankUpPush(2, startRankID, endRankID, rankRewards),
		})
	}
	log.Printf("[PVP] 13002 uid=%d 结算完成 isWin=%v opponent=%d battle=%d score=%d delta=%d coin=%d repeat=%d rankUpRewards=%d",
		uid, isWin, opponentUID, battleID, newScore, scoreDelta, honour, repeat, len(rankRewards))
	return pb.BuildPvPSettleS2C(int32(pb.Err_Success), scoreDelta, honour, demage, isWin, isHuman, 0), sync, pushes
}

// syncPVPRankClaimSeasonLocked 对齐升段领奖账本赛季号；跨赛季时清空已领段位集合。
func syncPVPRankClaimSeasonLocked(pvp *model.PVPState, season *config.ArenaSeasonConfig) bool {
	if pvp == nil || season == nil || season.SeasonNum <= 0 {
		return false
	}
	if pvp.RankClaimSeason == season.SeasonNum {
		return false
	}
	pvp.RankClaimSeason = season.SeasonNum
	pvp.ClaimedRankIDs = nil
	return true
}

// pvpArenaRankRewardEntries 从 RewardpoolData_Xls 解析单档升段实发奖励，
// 严格排除起始段 id=35（upIntegral=0, upReward=676）与奖池 (0,0) 占位行。
func pvpArenaRankRewardEntries(cfg *config.ConfigManager, rankCfg *config.ArenaRankConfig) []*pb.Reward {
	if cfg == nil || rankCfg == nil {
		return nil
	}
	if rankCfg.ID < 1 || rankCfg.ID > 34 || rankCfg.UpIntegral <= 0 || rankCfg.UpReward <= 0 {
		return nil
	}
	rows := cfg.RewardPoolRows(rankCfg.UpReward)
	if len(rows) == 0 {
		return nil
	}
	out := make([]*pb.Reward, 0, len(rows))
	for _, row := range rows {
		if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			continue
		}
		out = append(out, &pb.Reward{
			DefId: agInt32(row.RewardID),
			Count: agInt32(row.RewardValue),
		})
	}
	return out
}

// mergePVPRewards 按 DefId 合并多档升段奖励并按 DefId 升序输出（确定性）。
func mergePVPRewards(in []*pb.Reward) []*pb.Reward {
	return mergeRewardsByDefID(in, true)
}

// pvpHistoryLimit 是保留的对战历史条数上限。
const pvpHistoryLimit = 20

// pvpDamageInfo 把战斗伤害遥测换算成 DEMAGEINFO。
//
// 真源是 storage.ConsumeBattleDamageRecords（由 6021 收口写入），没有任何遥测时
// 返回 nil —— 客户端 demageInfo 是 repeated，缺省安全，绝不编造战报。
func (h *PVPHandler) pvpDamageInfo(uid, sectionID int32) []*pb.DemageInfo {
	var records []model.BattleDamageRecord
	if sectionID != 0 {
		records = h.store.ConsumeBattleDamageRecords(uid, sectionID)
	}
	if len(records) == 0 {
		records = h.store.ConsumeBattleDamageRecords(uid, 0)
	}
	if len(records) == 0 {
		return nil
	}
	return settleDemageInfo(records...)
}

// pvpEnemyName 从当前对手池里查名字（只用于历史展示）。
func pvpEnemyName(pvp *model.PVPState, opponentUID int32) string {
	if pvp == nil || opponentUID == 0 {
		return ""
	}
	for _, e := range pvp.Enemies {
		if e == nil {
			continue
		}
		if e.RobotID == opponentUID || e.RobotID == -opponentUID {
			return e.Name
		}
	}
	return ""
}

// ---- 13003 PvPRefresh ----

// HandleRefresh 处理 13003：刷新对手（兼容旧直接调用方，忽略 10011 同步载荷）。
func (h *PVPHandler) HandleRefresh(uid int32, body []byte) []byte {
	rsp, _ := h.HandleRefreshWithSync(uid, body)
	return rsp
}

// mergeHandlerSync 合并两段 10011 增量：相同 DefID/ItemID 以 override（最终余额）覆盖 base。
func mergeHandlerSync(base, override *HandlerSync) *HandlerSync {
	if base.Empty() && override.Empty() {
		return nil
	}
	if base.Empty() {
		return override
	}
	if override.Empty() {
		return base
	}
	out := &HandlerSync{
		Currency:      make([]*pb.PlayerChangeReward, 0, len(base.Currency)+len(override.Currency)),
		Items:         make([]pb.PlayerChangeItem, 0, len(base.Items)+len(override.Items)),
		Equips:        append(append([]*pb.Equip(nil), base.Equips...), override.Equips...),
		ArmorGirls:    append(append([]*pb.ArmorGirlInfo(nil), base.ArmorGirls...), override.ArmorGirls...),
		SuperCatBalls: append(append([]*model.SuperCatBall(nil), base.SuperCatBalls...), override.SuperCatBalls...),
		HeadFrames:    append(append([]int32(nil), base.HeadFrames...), override.HeadFrames...),
		HeadIcons:     append(append([]int32(nil), base.HeadIcons...), override.HeadIcons...),
	}
	currIdx := make(map[int32]int, len(base.Currency))
	for _, c := range base.Currency {
		if c == nil {
			continue
		}
		cp := *c
		currIdx[cp.DefID] = len(out.Currency)
		out.Currency = append(out.Currency, &cp)
	}
	for _, c := range override.Currency {
		if c == nil {
			continue
		}
		cp := *c
		if idx, ok := currIdx[cp.DefID]; ok {
			out.Currency[idx] = &cp
		} else {
			currIdx[cp.DefID] = len(out.Currency)
			out.Currency = append(out.Currency, &cp)
		}
	}
	itemIdx := make(map[int32]int, len(base.Items))
	for _, it := range base.Items {
		itemIdx[it.ID] = len(out.Items)
		out.Items = append(out.Items, it)
	}
	for _, it := range override.Items {
		if idx, ok := itemIdx[it.ID]; ok {
			out.Items[idx] = it
		} else {
			itemIdx[it.ID] = len(out.Items)
			out.Items = append(out.Items, it)
		}
	}
	return out
}

// HandleRefreshWithSync 处理 13003：刷新对手并返回 10011 增量同步载荷。
func (h *PVPHandler) HandleRefreshWithSync(uid int32, body []byte) ([]byte, *HandlerSync) {
	rsp, sync, _ := h.HandleRefreshWithPushes(uid, body)
	return rsp, sync
}

// HandleRefreshWithPushes 处理 13003：刷新对手并完整透传跨赛季结算 10011/13011 与扣费 10011 增量。
//   - typ==1（付费刷新）：按 ArenaseasonData.refreshCost(1002)/refreshNum(20) 原子扣钻并返回合并后的 10011 Sync；
//   - typ!=1（冷却到期免费刷新）：校验 RefreshTime 冷却并清零 RefreshTimes（对齐 UIJJCMainCtrl.lua:225-229）；
//   - 若本次 13003 触发了跨赛季切换，即使刷新本身因 CD/余额不足被拒，仍透传已落盘的旧赛季 10011 与 13011 推送。
func (h *PVPHandler) HandleRefreshWithPushes(uid int32, body []byte) ([]byte, *HandlerSync, []DomainPush) {
	typ, _, err := pb.PvPRefreshReq(body)
	if err != nil {
		log.Printf("[PVP] 13003 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPRefreshS2C(int32(pb.Err_ParamError), nil, 0, 0, 0), nil, nil
	}
	nowTime := pvpNowTime()
	now := nowTime.Unix()
	cd := h.pvpRefreshCD()

	season, _ := h.arenaSeasonOrReport(now)
	_, rolloverSync, rolloverPushes, err := h.ensurePVPDefaultsWithRollover(uid, season, now)
	if err != nil {
		log.Printf("[PVP] 13003 uid=%d 存档不可用 err=%v", uid, err)
		return pb.BuildPvPRefreshS2C(int32(pb.Err_ParamError), nil, 0, 0, 0), nil, nil
	}

	costDefID := int32(pb.CoinDiamond)
	costNum := int32(20)
	if season != nil {
		if season.RefreshCost > 0 {
			costDefID = season.RefreshCost
		}
		var curRefreshTimes int32 = 1
		if cs, ok := h.store.CombatSnapshot(uid); ok && cs != nil && cs.PVP != nil && cs.PVP.RefreshTimes > 0 {
			curRefreshTimes = cs.PVP.RefreshTimes
		}
		if tiered := pvpRefreshCostForTimes(season, curRefreshTimes); tiered > 0 {
			costNum = tiered
		}
	}

	// defenders 与 PB 编码留在事务外：闭包内禁止任何 h.store 加锁读。
	defenders := h.store.PVPDefenderRows(uid)
	res := h.store.SpendAndRefreshPVP(uid, typ, costDefID, costNum, cd, now, func(pvp *model.PVPState) []*model.PVPEnemy {
		exclude := make(map[int32]bool, len(pvp.Enemies)+len(pvp.OppDailyAttacks)*2)
		for _, e := range pvp.Enemies {
			if e != nil {
				exclude[e.RobotID] = true
			}
		}
		// GP-4（desc19）：当日已挑战满 3 次的对手不再通过刷新匹配到。
		for k, v := range pvpDailyExcludedOpponents(pvp) {
			exclude[k] = v
		}
		enemies := h.rollEnemiesLocked(pvp.Score, exclude, now, defenders)
		if len(enemies) == 0 {
			enemies = h.rollEnemiesLocked(pvp.Score, pvpDailyExcludedOpponents(pvp), now, defenders)
		}
		if len(enemies) == 0 {
			enemies = h.rollEnemiesLocked(pvp.Score, nil, now, defenders)
		}
		return enemies
	})
	if res.Code != int32(pb.Err_Success) {
		switch res.Code {
		case int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes):
			log.Printf("[PVP] 13003 uid=%d 刷新冷却未到（%ds），拒绝", uid, cd)
		case int32(pb.Err_CostNotEnough):
			log.Printf("[PVP] 13003 uid=%d 付费刷新余额不足（need %d x %d），拒绝", uid, costDefID, costNum)
		}
		return pb.BuildPvPRefreshS2C(res.Code, nil, 0, 0, 0), rolloverSync, rolloverPushes
	}

	list := make([]*pb.PvPEnemyAg, 0, len(res.Rolled))
	for _, e := range res.Rolled {
		if ag := h.pvpEnemyToPB(uid, e); ag != nil {
			list = append(list, ag)
		}
	}
	var spendSync *HandlerSync
	if res.CostSpent > 0 {
		switch res.CostDefID {
		case pb.CoinDiamond, pb.CoinGold:
			spendSync = &HandlerSync{
				Currency: []*pb.PlayerChangeReward{{DefID: res.CostDefID, Count: res.CostAfter}},
			}
		default:
			spendSync = &HandlerSync{
				Items: []pb.PlayerChangeItem{{ID: res.CostDefID, Count: res.CostAfter}},
			}
		}
	}
	mergedSync := mergeHandlerSync(rolloverSync, spendSync)
	log.Printf("[PVP] 13003 uid=%d 刷新对手完成 typ=%d spent=%d(%d) 数量=%d", uid, typ, res.CostSpent, res.CostDefID, len(list))
	return pb.BuildPvPRefreshS2C(int32(pb.Err_Success), list, res.RefreshTime, res.RefreshTimes, res.Wins), mergedSync, rolloverPushes
}

// ---- 13004 PvPRank ----

// validRankRewardPoolRows 校验 rewardPoolID 在 RewardpoolData_Xls 中存在且至少有一条，返回条目数。
func (h *PVPHandler) validRankRewardPoolRows(poolID int32) int {
	if h.cfg == nil || poolID <= 0 {
		return 0
	}
	return len(h.cfg.RewardPoolRows(poolID))
}

// weeklyTierRewardPools 按 ArenaData_Xls(score) + ArenaseasonData.allowWeekReward2 组装周段位奖励池 id 列表。
// 客户端 UIJJCRankListCtrl.lua:108,196 只有 2 个展示槽（MyReward[1..2]/RewardList[1..2]），
// ArenaData 的 weekReward1(98101..98135) 与 weekReward2(98136..98170) 各含 1 条，合集展平总计 <= 2 项。
func (h *PVPHandler) weeklyTierRewardPools(score int32, season *config.ArenaSeasonConfig) []int32 {
	if h.cfg == nil {
		return nil
	}
	rk, ok := h.cfg.ArenaRankForScore(score)
	if !ok || rk == nil {
		return nil
	}
	out := make([]int32, 0, 2)
	totalItems := 0
	if n := h.validRankRewardPoolRows(rk.WeekReward1); n > 0 && totalItems+n <= 2 {
		out = append(out, rk.WeekReward1)
		totalItems += n
	}
	if season == nil || season.AllowWeekReward2 != 0 {
		if n := h.validRankRewardPoolRows(rk.WeekReward2); n > 0 && totalItems+n <= 2 {
			out = append(out, rk.WeekReward2)
			totalItems += n
		}
	}
	return out
}

// seasonRankRewardPools 按 ArenaseasonData.seasonRankReward -> ArenaseasonrewardData_Xls 组装赛季排名奖励池 id 列表。
// 跳过占位池 676（(0,0) 项），严禁把 ArenaseasonpointData.pointReward(100,99,98...) 塞入 rewardPoolId。
func (h *PVPHandler) seasonRankRewardPools(season *config.ArenaSeasonConfig, seasonRank int32) []int32 {
	if h.cfg == nil || season == nil || season.SeasonRankReward <= 0 || seasonRank <= 0 {
		return nil
	}
	for _, sr := range config.AllArenaSeasonRewards() {
		if sr.SeasonRewardGroup != season.SeasonRankReward || sr.SeasonRank != seasonRank {
			continue
		}
		if sr.SeasonReward <= 0 || sr.SeasonReward == 676 {
			return nil
		}
		rows := h.cfg.RewardPoolRows(sr.SeasonReward)
		if len(rows) == 0 || len(rows) > 2 {
			return nil
		}
		hasPositive := false
		for _, r := range rows {
			if r != nil && r.RewardID > 0 && r.RewardValue > 0 {
				hasPositive = true
				break
			}
		}
		if !hasPositive {
			return nil
		}
		return []int32{sr.SeasonReward}
	}
	return nil
}

// HandleRank 处理 13004：排行榜。
//
// 客户端双页签消费口径（UIJJCRankListCtrl.lua:68-69,121-134,243-286,339-365；JJCDataManager.lua:287-342）：
//   - Tab 1（m_Type=1，默认页签「段位排名」）：读 seasonRank[](field 2) + rank(field 4) + selfRankReward(field 6) + 周积分 Score；
//     奖池为 ArenaData_Xls 的 [weekReward1, weekReward2]（受 allowWeekReward2 控制），总展平 <= 2 项；
//   - Tab 2（m_Type=2，「赛季排名」）：读 levelRank[](field 3) + selfLevelRank(field 5) + selfSeasonRankReward(field 7) + 赛季积分 SeasonScore；
//     奖池为 ArenaseasonrewardData_Xls 的 [seasonReward]（跳过 676 占位池，绝不放 ArenaseasonpointData.pointReward）。
func (h *PVPHandler) HandleRank(uid int32, body []byte) []byte {
	if _, err := pb.PvPMainReq(body); err != nil {
		log.Printf("[PVP] 13004 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPRankS2C(int32(pb.Err_ParamError), nil, nil, 0, 0, nil, nil)
	}
	activeSeason, _ := h.arenaSeasonOrReport(pvpNowTime().Unix())

	// Tab 1（段位排名）：全服周积分 Score 降序榜 -> proto field 2 seasonRank（Top 100，本人名次按全榜计算与 13000 一致）。
	allWeeklyRows := h.store.PVPRankRows(0)
	topWeekly := allWeeklyRows
	if len(topWeekly) > pvpRankingTopN {
		topWeekly = topWeekly[:pvpRankingTopN]
	}
	seasonRank := make([]*pb.PvPRankMessage, 0, len(topWeekly))
	selfWeeklyRank := int32(0)
	for i, r := range allWeeklyRows {
		rank := int32(i + 1)
		if r.UID == uid {
			selfWeeklyRank = rank
		}
		if i >= pvpRankingTopN {
			continue
		}
		msg := &pb.PvPRankMessage{
			Level:        r.Level,
			Name:         r.Name,
			Score:        r.Score,
			Icon:         r.Icon,
			Head:         r.HeadFrame,
			Rank:         rank,
			RewardPoolID: h.weeklyTierRewardPools(r.Score, activeSeason),
		}
		for _, slot := range r.Formation {
			if slot == nil {
				continue
			}
			msg.ArmorGirlSet = append(msg.ArmorGirlSet, &pb.PvPEnemyAgFormation{
				Position: slot.Position,
				Info:     h.agInfoFromStoredID(r.UID, slot.ArmorGirlID),
			})
		}
		if len(msg.ArmorGirlSet) == 0 && r.UID > 0 {
			msg.ArmorGirlSet = h.enemyFormation(uid, &model.PVPEnemy{RobotID: -r.UID})
		}
		seasonRank = append(seasonRank, msg)
	}

	// Tab 2（赛季排名）：全服赛季积分 SeasonScore > 0 降序榜 -> proto field 3 levelRank（Top 100，本人名次按全榜计算）。
	allSeasonRows := h.store.PVPSeasonRankRows(0)
	topSeason := allSeasonRows
	if len(topSeason) > pvpRankingTopN {
		topSeason = topSeason[:pvpRankingTopN]
	}
	levelRank := make([]*pb.PvPRankMessage, 0, len(topSeason))
	selfSeasonRank := int32(0)
	for i, r := range allSeasonRows {
		rank := int32(i + 1)
		if r.UID == uid {
			selfSeasonRank = rank
		}
		if i >= pvpRankingTopN {
			continue
		}
		msg := &pb.PvPRankMessage{
			Level:        r.Level,
			Name:         r.Name,
			Score:        r.SeasonScore,
			Icon:         r.Icon,
			Head:         r.HeadFrame,
			Rank:         rank,
			RewardPoolID: h.seasonRankRewardPools(activeSeason, rank),
		}
		for _, slot := range r.Formation {
			if slot == nil {
				continue
			}
			msg.ArmorGirlSet = append(msg.ArmorGirlSet, &pb.PvPEnemyAgFormation{
				Position: slot.Position,
				Info:     h.agInfoFromStoredID(r.UID, slot.ArmorGirlID),
			})
		}
		if len(msg.ArmorGirlSet) == 0 && r.UID > 0 {
			msg.ArmorGirlSet = h.enemyFormation(uid, &model.PVPEnemy{RobotID: -r.UID})
		}
		levelRank = append(levelRank, msg)
	}

	selfScore := int32(0)
	if cs, ok := h.store.CombatSnapshot(uid); ok && cs != nil && cs.PVP != nil {
		selfScore = cs.PVP.Score
	}
	selfRankReward := h.weeklyTierRewardPools(selfScore, activeSeason)
	selfSeasonRankReward := h.seasonRankRewardPools(activeSeason, selfSeasonRank)
	return pb.BuildPvPRankS2C(int32(pb.Err_Success), seasonRank, levelRank, selfWeeklyRank, selfSeasonRank, selfRankReward, selfSeasonRankReward)
}

// ---- 13005 PvPAuto ----

// HandleAuto 处理 13005：自动战斗开关。
func (h *PVPHandler) HandleAuto(uid int32, body []byte) []byte {
	_, auto, err := pb.PvPAutoReq(body)
	if err != nil {
		log.Printf("[PVP] 13005 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPAutoS2C(int32(pb.Err_ParamError), false)
	}
	nowTime := pvpNowTime()
	season, _ := h.arenaSeasonOrReport(nowTime.Unix())
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		pvp := storage.EnsurePVPLocked(p)
		syncPVPDailyResetLocked(pvp, nowTime)
		if pvp.No == 0 && season != nil {
			pvp.No = season.ID
		}
		pvp.Auto = auto
		return nil
	}); err != nil {
		log.Printf("[PVP] 13005 uid=%d 落盘失败 err=%v", uid, err)
		return pb.BuildPvPAutoS2C(int32(pb.Err_ParamError), false)
	}
	return pb.BuildPvPAutoS2C(int32(pb.Err_Success), auto)
}

// ---- 13007 PvPBattleHistory ----

// historyFormationFromPB 将 pb.PvPEnemyAgFormation 快照为可持久化的 model.PVPHistoryFormationSlot。
func (h *PVPHandler) historyFormationFromPB(in []*pb.PvPEnemyAgFormation) []*model.PVPHistoryFormationSlot {
	if len(in) == 0 {
		return nil
	}
	out := make([]*model.PVPHistoryFormationSlot, 0, len(in))
	for _, f := range in {
		if f == nil || f.Info == nil || f.Info.TableID <= 0 {
			continue
		}
		out = append(out, &model.PVPHistoryFormationSlot{
			Position:   f.Position,
			TableID:    f.Info.TableID,
			Level:      f.Info.Level,
			Star:       f.Info.Star,
			Combat:     f.Info.Combat,
			AwakeLevel: f.Info.AwakeLevel,
			Rank:       f.Info.Rank,
			ShowID:     f.Info.ShowID,
		})
	}
	return out
}

// historyFormationFromAttackSquad 采样进攻方当前出战编队，写入守方防守战报供 13007 展示。
func (h *PVPHandler) historyFormationFromAttackSquad(uid, squadID int32) []*model.PVPHistoryFormationSlot {
	if h.store == nil || uid <= 0 {
		return nil
	}
	if squadID <= 0 {
		if cs, ok := h.store.CombatSnapshot(uid); ok && cs != nil && cs.PVP != nil && cs.PVP.AttackSquadID > 0 {
			squadID = cs.PVP.AttackSquadID
		} else {
			squadID = 1
		}
	}
	f, ok := h.store.GetFormation(uid, squadID)
	if !ok || f == nil {
		return nil
	}
	out := make([]*model.PVPHistoryFormationSlot, 0, len(f.Slots))
	for _, slot := range f.Slots {
		if slot == nil || slot.ArmorGirlGUID <= 0 {
			continue
		}
		info := h.agInfoFromStoredID(uid, slot.ArmorGirlGUID)
		if info == nil || info.TableID <= 0 {
			continue
		}
		out = append(out, &model.PVPHistoryFormationSlot{
			Position:   slot.Position,
			TableID:    info.TableID,
			Level:      info.Level,
			Star:       info.Star,
			Combat:     info.Combat,
			AwakeLevel: info.AwakeLevel,
			Rank:       info.Rank,
			ShowID:     info.ShowID,
		})
	}
	return out
}

func historyFormationToPB(in []*model.PVPHistoryFormationSlot) []*pb.PvPEnemyAgFormation {
	if len(in) == 0 {
		return nil
	}
	out := make([]*pb.PvPEnemyAgFormation, 0, len(in))
	for _, s := range in {
		if s == nil || s.TableID <= 0 {
			continue
		}
		out = append(out, &pb.PvPEnemyAgFormation{
			Position: s.Position,
			Info: &pb.PvPEnemyAgInfo{
				TableID:    s.TableID,
				Level:      s.Level,
				Star:       s.Star,
				Combat:     s.Combat,
				AwakeLevel: s.AwakeLevel,
				Rank:       s.Rank,
				ShowID:     s.ShowID,
			},
		})
	}
	return out
}

func clampPVPPercent(v int32) int32 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// HandleBattleHistory 处理 13007：对战历史与统计。
func (h *PVPHandler) HandleBattleHistory(uid int32, body []byte) []byte {
	if _, err := pb.PvPMainReq(body); err != nil {
		log.Printf("[PVP] 13007 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPBattleHistoryS2C(int32(pb.Err_ParamError), nil, 0, 0, 0, 0, 0, 0, 0, nil, &pb.PvPBestStatistics{})
	}
	st, ok := h.store.CombatSnapshot(uid)
	if !ok || st == nil || st.PVP == nil {
		// 从未打过竞技场：如实下发空历史 + 全 0 统计（required 字段仍需写满）
		return pb.BuildPvPBattleHistoryS2C(int32(pb.Err_Success), nil, 0, 0, 0, 0, 0, 0, 0, nil, &pb.PvPBestStatistics{})
	}
	pvp := st.PVP
	ag := make([]*pb.PvPHistoryAg, 0, len(pvp.History))
	for _, hist := range pvp.History {
		if hist == nil {
			continue
		}
		isAtk := true
		if hist.HasDirection {
			isAtk = hist.IsAttack
		}
		resultStatus := int32(1) // 1=lose, 2=win（UIJJCBattleListCtrl.lua:80-91）
		if hist.Status {
			resultStatus = 2
		}
		formation := historyFormationToPB(hist.OpponentFormation)
		var oppAg *pb.PvPEnemyAg
		if hist.OpponentUID != 0 || hist.OpponentName != "" {
			oppDefRate := int32(0)
			oppSociaty := ""
			if hist.OpponentUID > 0 && h.store != nil {
				if oppCS, ok := h.store.CombatSnapshot(hist.OpponentUID); ok && oppCS != nil && oppCS.PVP != nil {
					oppDefRate, _, _ = pvpSafeDefendStats(oppCS.PVP)
				}
				oppSociaty = h.playerGuildName(hist.OpponentUID)
			}
			oppAg = &pb.PvPEnemyAg{
				Level:       hist.OpponentLevel,
				Name:        hist.OpponentName,
				Score:       hist.OpponentScore,
				SociatyName: oppSociaty,
				Defend:      oppDefRate,
				Icon:        hist.OpponentIcon,
				Head:        hist.OpponentHead,
				Status:      resultStatus,
				UID:         hist.OpponentUID,
			}
			if hist.OpponentUID != 0 {
				dummy := &model.PVPEnemy{RobotID: -hist.OpponentUID}
				oppAg.ArmorGirlSet = h.enemyFormation(uid, dummy)
			}
			if len(formation) == 0 && len(oppAg.ArmorGirlSet) > 0 {
				formation = oppAg.ArmorGirlSet
			}
			if len(oppAg.ArmorGirlSet) == 0 && len(formation) > 0 {
				oppAg.ArmorGirlSet = formation
			}
		}
		ag = append(ag, &pb.PvPHistoryAg{
			Status:           isAtk,
			Score:            hist.Score,
			Ag:               oppAg,
			Revenge:          hist.Revenge,
			Appraise:         hist.Appraise,
			Formation:        formation,
			IsRevengeHistory: hist.IsRevengeHistory,
			BattleHistoryID:  hist.BattleHistoryID,
		})
	}
	attackPercentage, attackWin, attackFail := pvpSafeAttackStats(pvp)
	defendPercentage, defendWin, defendFail := pvpSafeDefendStats(pvp)
	best := &pb.PvPBestStatistics{
		Score:  pvp.Score,
		Attack: attackPercentage,
		Defend: defendPercentage,
		Wins:   pvp.BestStreak,
	}
	if pvp.Best != nil {
		if pvp.Best.Score > best.Score {
			best.Score = pvp.Best.Score
		}
		if bAtk := clampPVPPercent(pvp.Best.Attack); bAtk > best.Attack {
			best.Attack = bAtk
		}
		if bDef := clampPVPPercent(pvp.Best.Defend); bDef > best.Defend {
			best.Defend = bDef
		}
		if pvp.Best.Wins > best.Wins {
			best.Wins = pvp.Best.Wins
		}
	}
	weeks := make([]*pb.PvPWeekStatistics, 0, 1)
	if pvp.Week != nil {
		// UIJJCBattleListCtrl.lua:101-102 直接拼接 weekdata.attack.."%" / weekdata.defend.."%"。
		weeks = append(weeks, &pb.PvPWeekStatistics{
			Score:  pvp.Week.Score,
			Attack: attackPercentage,
			Defend: defendPercentage,
		})
	}
	bestStreak := pvp.BestStreak
	if bestStreak < pvp.CurrentStreak {
		bestStreak = pvp.CurrentStreak
	}
	return pb.BuildPvPBattleHistoryS2C(
		int32(pb.Err_Success), ag,
		attackPercentage, attackWin, attackFail,
		bestStreak,
		defendPercentage, defendWin, defendFail,
		weeks, best,
	)
}

// ---- 13008 PvPChallengeTimesBuy ----

// HandleChallengeTimesBuy 处理 13008：购买挑战次数（兼容旧直接调用方，忽略 10011 同步载荷）。
func (h *PVPHandler) HandleChallengeTimesBuy(uid int32, body []byte) []byte {
	rsp, _ := h.HandleChallengeTimesBuyWithSync(uid, body)
	return rsp
}

// HandleChallengeTimesBuyWithSync 处理 13008：购买挑战次数并返回扣钻后的 10011 增量同步载荷。
//
// 费用、单次增量与每日购买上限来自 SystemconfigData 99900120.data2 = [100, 5, 4]
// （UITipsCtrl.lua:80-88,125-127），在 storage.BuyPVPChallengeTimes 单锁内原子完成。
func (h *PVPHandler) HandleChallengeTimesBuyWithSync(uid int32, body []byte) ([]byte, *HandlerSync) {
	if _, err := pb.PvPMainReq(body); err != nil {
		log.Printf("[PVP] 13008 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildPvPChallengeTimesBuyS2C(int32(pb.Err_ParamError), 0, 0), nil
	}
	now := pvpNowTime().Unix()
	season, _ := h.arenaSeasonOrReport(now)
	var seasonID int32
	if season != nil {
		seasonID = season.ID
	}
	price, times, buyMax := h.pvpBuyPack()
	if times <= 0 {
		times = 5
	}
	if buyMax <= 0 {
		buyMax = h.pvpBuyMax()
	}

	res := h.store.BuyPVPChallengeTimes(uid, seasonID, price, buyMax, times, now)
	switch res.Code {
	case int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes):
		log.Printf("[PVP] 13008 uid=%d 购买次数已达上限 %d，拒绝", uid, buyMax)
	case int32(pb.Err_CostNotEnough):
		log.Printf("[PVP] 13008 uid=%d 钻石不足（需要 %d），拒绝", uid, price)
	case int32(pb.Err_Success):
		log.Printf("[PVP] 13008 uid=%d 购买 %d 次（花费 %d 钻），challengeTimes=%d buyTimes=%d",
			uid, times, price, res.ChallengeTimes, res.ChallengeBuyTimes)
	}
	var sync *HandlerSync
	if res.Code == int32(pb.Err_Success) && res.DiamondSpent > 0 {
		sync = &HandlerSync{
			Currency: []*pb.PlayerChangeReward{{DefID: pb.CoinDiamond, Count: res.DiamondAfter}},
		}
	}
	return pb.BuildPvPChallengeTimesBuyS2C(res.Code, res.ChallengeTimes, res.ChallengeBuyTimes), sync
}

// pvpRefreshCostForTimes 按 ArenaseasonData.refreshTimes / refreshNum 计算付费刷新价格
// （与客户端 JJCDataManager.lua:234-249 GetRefreshTimesCost 同源）。
func pvpRefreshCostForTimes(season *config.ArenaSeasonConfig, refreshTimes int32) int32 {
	if season == nil || len(season.RefreshNum) == 0 {
		return 20
	}
	if refreshTimes <= 0 {
		refreshTimes = 1
	}
	idx := 0
	for i, th := range season.RefreshTimes {
		if refreshTimes >= th && i < len(season.RefreshNum) {
			idx = i
		}
	}
	if idx < len(season.RefreshNum) && season.RefreshNum[idx] > 0 {
		return season.RefreshNum[idx]
	}
	return 20
}

// ---- 13012 SetAttackArmorGirlFormation ----

// HandleSetAttackFormation 处理 13012：保存进攻编队（squadId）。
//
// 客户端 RequestCenter.lua:4415 JJCSetAttackArmorGirlFormation(squadId) 送出的 no 是
// JJCDataManager.GetJJCNo()（即 arenatype=1/2），绝不能覆盖服务端保存的 ArenaseasonData.id（pvp.No）。
func (h *PVPHandler) HandleSetAttackFormation(uid int32, body []byte) []byte {
	_, squadID, err := pb.SetAttackFormationReq(body)
	if err != nil {
		log.Printf("[PVP] 13012 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
	}
	// SystemconfigData_Xls 99900052.data3["pvp"] = [61..64]（客户端 UITeamInfoCtrl.GetJJTeamInfo 专用）；
	// 同时兼容旧档/既有测试的常规编队 [1..10]，仍严格拒绝三色塔(51..54)、肉鸽(71)及非法队号。
	validSquadGroup := (squadID >= 61 && squadID <= 64) || (squadID >= 1 && squadID <= 10)
	if h.cfg != nil && h.cfg.IsValidSquadID(squadID) {
		grp := h.cfg.SquadIDGroup(squadID)
		validSquadGroup = grp == "pvp" || grp == "main"
	}
	if !validSquadGroup {
		log.Printf("[PVP] 13012 uid=%d 非法编队号 squadId=%d（仅允许 pvp 61..64 或 main 1..10），拒绝", uid, squadID)
		return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
	}
	formation, ok := h.store.GetFormation(uid, squadID)
	if !ok || formation == nil {
		log.Printf("[PVP] 13012 uid=%d 编队 %d 不存在", uid, squadID)
		return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
	}
	// 编队内每个 armorGirlId 也必须是本 UID 真实实例 GUID、允许上阵，且至少包含 1 名战姬（UIJJCEnemyInfoCtrl.lua:478）。
	validSlots := 0
	for _, slot := range formation.Slots {
		if slot == nil || slot.ArmorGirlGUID == 0 {
			continue
		}
		agInfo, owned := h.store.ArmorGirlInfoByGUID(uid, slot.ArmorGirlGUID)
		if !owned || agInfo == nil {
			log.Printf("[PVP] 13012 uid=%d 编队 %d 含非本 UID GUID=%d，拒绝", uid, squadID, slot.ArmorGirlGUID)
			return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
		}
		if h.cfg != nil && h.cfg.IsArmorGirlForbidBattle(agInfo.GetTableId()) {
			log.Printf("[PVP] 13012 uid=%d 编队 %d 含禁上阵战姬 tableId=%d，拒绝", uid, squadID, agInfo.GetTableId())
			return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
		}
		validSlots++
	}
	if validSlots == 0 {
		log.Printf("[PVP] 13012 uid=%d 编队 %d 为空（0 名战姬），拒绝", uid, squadID)
		return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
	}
	season, _ := h.arenaSeasonOrReport(pvpNowTime().Unix())
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		pvp := storage.EnsurePVPLocked(p)
		pvp.AttackSquadID = squadID
		if pvp.No == 0 && season != nil {
			pvp.No = season.ID
		}
		return nil
	}); err != nil {
		log.Printf("[PVP] 13012 uid=%d 落盘失败 err=%v", uid, err)
		return pb.BuildSetAttackFormationS2C(int32(pb.Err_ParamError), 0)
	}
	log.Printf("[PVP] 13012 uid=%d 进攻编队设为 %d", uid, squadID)
	return pb.BuildSetAttackFormationS2C(int32(pb.Err_Success), squadID)
}

// ---- 13009/13010/13011 推送 ----

// BuildRankUpPush 构造 13009 段位提升推送。
func (h *PVPHandler) BuildRankUpPush(typ, startRank, endRank int32, rewards []*pb.Reward) []byte {
	return pb.BuildPvPRankUpPush(typ, startRank, endRank, rewards)
}

// BuildGroupPush 构造 13010 分组推送。
func (h *PVPHandler) BuildGroupPush(groups []*pb.PvPGroupEntry) []byte {
	return pb.BuildPvPGroupPush(groups)
}

// BuildLoginGroupPush 构造登录期 13010 PvPGroup_S2C_Push（正式演习 arenatype=1 单组）。
//
// 客户端字段语义（DataManager.lua:3831-3836 / JJCDataManager.lua:109-125 / UISelectJJCCtrl.lua:44-60）：
//   - id      = ArenaseasonData_Xls.id（例如 72）
//   - endTime = 距离赛季/周结截止的剩余秒数（NOT Unix 时间戳！Utility.formatTimeDay 直接除以 86400）
//   - season  = ArenaseasonData_Xls.seasonNum（例如 72）
//   - no      = ArenaseasonData_Xls.arenatype（1=正式演习，由客户端回传到 13000 PvPMain.no）
func (h *PVPHandler) BuildLoginGroupPush() []byte {
	now := pvpNowTime().Unix()
	season, ok := h.arenaSeasonOrReport(now)
	if !ok || season == nil {
		return nil
	}
	endUnix := config.ArenaSeasonEndUnix(season, now)
	remain := endUnix - now
	if remain < 0 {
		remain = 0
	}
	arenaType := season.ArenaType
	if arenaType <= 0 {
		arenaType = 1
	}
	return h.BuildGroupPush([]*pb.PvPGroupEntry{{
		ID:      season.ID,
		EndTime: int32(remain),
		Season:  season.SeasonNum,
		No:      arenaType,
	}})
}

// BuildSeasonOverPush 构造 13011 赛季结算推送。
//
// 参数顺序与 pb.BuildPvPSeasonOverPush 一致：
// (type, startSeason, startRank, startIntegral, lastSeason, lastRank,
//
//	lastIntegral, lastSeasonScore, lastSeasonRank, rewards)。
func (h *PVPHandler) BuildSeasonOverPush(typ, startSeason, startRank, startIntegral, lastSeason, lastRank, lastIntegral, lastSeasonScore, lastSeasonRank int32, rewards []*pb.Reward) []byte {
	return pb.BuildPvPSeasonOverPush(typ, startSeason, startRank, startIntegral, lastSeason, lastRank, lastIntegral, lastSeasonScore, lastSeasonRank, rewards)
}

// agBool 是本文件用到的 *bool 构造器（handler 包其余文件只用到 agInt32）。
func agBool(v bool) *bool { return &v }

// ---- 时钟与 2002 ChoiceSection (bType=6) 入口校验（Contract C）----

var (
	pvpNowFunc  = time.Now
	arenaCSTLoc = time.FixedZone("CST", 8*3600)
)

// SetPVPNowFuncForTest 允许单测注入竞技场时钟，返回恢复函数。
func SetPVPNowFuncForTest(fn func() time.Time) func() {
	prev := pvpNowFunc
	if fn != nil {
		pvpNowFunc = fn
	} else {
		pvpNowFunc = time.Now
	}
	return func() { pvpNowFunc = prev }
}

func pvpNowTime() time.Time {
	if pvpNowFunc != nil {
		return pvpNowFunc()
	}
	return time.Now()
}

// PVPNowTime 返回竞技场当前时钟（默认 time.Now，单测可通过 SetPVPNowFuncForTest 注入），
// 供 network 层解析活跃赛季 arenaBattle 与 handler 层共用同一时间源。
func PVPNowTime() time.Time {
	return pvpNowTime()
}

// pvpBusinessDayKey 返回按 05:00 CST 日切的业务日键（yyyymmdd）。
func pvpBusinessDayKey(now time.Time) int32 {
	t := now.In(arenaCSTLoc).Add(-5 * time.Hour)
	return int32(t.Year()*10000 + int(t.Month())*100 + t.Day())
}

// isArenaSettlementFreeze 判定当前是否处于周日演习结算冻结窗口。
// 覆盖周日 22:00 CST 起至周一 05:00 CST（兼顾 Arena_Settlement_tips "周日零点至周一五点"
// 与演习周日 22:00 结榜封盘口径）。
func isArenaSettlementFreeze(now time.Time) bool {
	cst := now.In(arenaCSTLoc)
	switch cst.Weekday() {
	case time.Sunday:
		return cst.Hour() >= 22
	case time.Monday:
		return cst.Hour() < 5
	default:
		return false
	}
}

func pvpMaxChallengeTimes(cfg *config.ConfigManager) int32 {
	if cfg != nil {
		if sc, ok := cfg.GetSystemConfig(sysCfgArenaBattleTimesMax); ok && sc != nil {
			if v := sc.Data1Int(); v > 0 {
				return v
			}
		}
	}
	return 10
}

func pvpDailyAttackCount(pvp *model.PVPState, targetID int32) int32 {
	if pvp == nil || targetID == 0 {
		return 0
	}
	for _, r := range pvp.OppDailyAttacks {
		if r.OpponentID == targetID || r.OpponentID == -targetID {
			return r.Count
		}
	}
	return 0
}

func pvpNpcCoolUntil(pvp *model.PVPState, robotID int32) int64 {
	if pvp == nil || robotID <= 0 {
		return 0
	}
	for _, c := range pvp.NpcCooldowns {
		if c.RobotID == robotID {
			return c.CoolUntil
		}
	}
	return 0
}

func pvpSetNpcCooldown(in []model.PVPNpcCooldown, robotID int32, until int64) []model.PVPNpcCooldown {
	out := make([]model.PVPNpcCooldown, 0, len(in)+1)
	updated := false
	for _, c := range in {
		if c.RobotID == robotID {
			out = append(out, model.PVPNpcCooldown{RobotID: robotID, CoolUntil: until})
			updated = true
		} else {
			out = append(out, c)
		}
	}
	if !updated {
		out = append(out, model.PVPNpcCooldown{RobotID: robotID, CoolUntil: until})
	}
	return out
}

func pvpGetOppRecord(in []model.PVPOppRecord, oppID int32) int32 {
	for _, r := range in {
		if r.OpponentID == oppID || r.OpponentID == -oppID {
			return r.Count
		}
	}
	return 0
}

func pvpIncOppRecord(in []model.PVPOppRecord, oppID int32) []model.PVPOppRecord {
	out := make([]model.PVPOppRecord, 0, len(in)+1)
	updated := false
	for _, r := range in {
		if r.OpponentID == oppID || r.OpponentID == -oppID {
			out = append(out, model.PVPOppRecord{OpponentID: r.OpponentID, Count: r.Count + 1})
			updated = true
		} else {
			out = append(out, r)
		}
	}
	if !updated {
		out = append(out, model.PVPOppRecord{OpponentID: oppID, Count: 1})
	}
	return out
}

// pvpStreakBonus 按 ArenaseasonData 的 winningStreak / streakReward1 / streakReward2
// 计算连胜额外段位积分与军章奖励（Help_content_101301 desc7-10：>4/+1, >8/+2, >12/+3）。
func pvpStreakBonus(season *config.ArenaSeasonConfig, streak int32) (scoreBonus, coinBonus int32) {
	if streak <= 0 {
		return 0, 0
	}
	if season != nil && len(season.WinningStreak) > 0 {
		for i, th := range season.WinningStreak {
			if streak > th {
				if i < len(season.StreakReward1) {
					scoreBonus = season.StreakReward1[i]
				}
				if i < len(season.StreakReward2) {
					coinBonus = season.StreakReward2[i]
				}
			}
		}
		return scoreBonus, coinBonus
	}
	switch {
	case streak > 12:
		return 3, 3
	case streak > 8:
		return 2, 2
	case streak > 4:
		return 1, 1
	default:
		return 0, 0
	}
}

// pvpSafeAttackStats 返回防御旧存档畸变（Attack < Wins）后的进攻胜率、胜场、负场。
func pvpSafeAttackStats(pvp *model.PVPState) (pct, wins, fails int32) {
	if pvp == nil {
		return 0, 0, 0
	}
	wins = pvp.Wins
	if wins < 0 {
		wins = 0
	}
	total := pvp.Attack
	if total < wins {
		total = wins
	}
	fails = total - wins
	if total > 0 {
		pct = wins * 100 / total
		if pct > 100 {
			pct = 100
		}
	}
	return pct, wins, fails
}

// pvpSafeDefendStats 返回防守胜率、胜场、负场。
func pvpSafeDefendStats(pvp *model.PVPState) (pct, wins, fails int32) {
	if pvp == nil {
		return 0, 0, 0
	}
	total := pvp.Defend
	if total < 0 {
		total = 0
	}
	wins = pvp.DefendWin
	if wins < 0 {
		wins = 0
	}
	if wins > total {
		wins = total
	}
	fails = total - wins
	if total > 0 {
		pct = wins * 100 / total
		if pct > 100 {
			pct = 100
		}
	}
	return pct, wins, fails
}

func pvpEnemyMetaForHistory(pvp *model.PVPState, matched *model.PVPEnemy, defPlayer *model.Player, opponentUID int32) (name string, level, icon, head, score int32) {
	if matched != nil {
		return matched.Name, matched.Level, matched.Icon, matched.Head, matched.Score
	}
	if defPlayer != nil {
		sc := int32(0)
		if defPlayer.Combat != nil && defPlayer.Combat.PVP != nil {
			sc = defPlayer.Combat.PVP.Score
		}
		return defPlayer.Name, defPlayer.Level, defPlayer.Icon, defPlayer.HeadFrame, sc
	}
	return pvpEnemyName(pvp, opponentUID), 0, 0, 0, 0
}

// validateArenaChoiceSection 供 handler/pve.go 的 HandleChoiceSection(bType=6) 调用（Contract C）：
//  1. 校验周日演习结算冻结窗口（ErrorEnum_PVPEnd = 5023）；
//  2. 校验剩余演习挑战次数（SystemconfigData[99900121]=10，按 05:00 CST 日切恢复；
//     不足返回 ErrorEnum_InsufficientTimes = 5022，与 UIJJCMainCtrl:269-274 / Help_content_101301 desc21 一致）；
//  3. 复仇入口（isRevenge==true）强校验 battleHistoryID 命中未复仇的防守战败战报；
//  4. 普通挑战（isRevenge==false）校验训练 NPC 冷却、实战同对手当日 3 次上限（desc19）、
//     已击败卡片禁止重复攻打，且当 pvp.Enemies 非空时真人对手（targetID > 0）必须位于对手池中。
//
// 返回 0 表示允许进入；非 0 为对应的 pb.ErrorEnum 错误码。
func validateArenaChoiceSection(store *storage.Store, uid, targetID int32, isRevenge bool, battleHistoryID string) int32 {
	if store == nil || uid <= 0 || targetID == 0 || targetID == uid {
		return int32(pb.Err_ParamError)
	}
	now := pvpNowTime()
	if isArenaSettlementFreeze(now) {
		return int32(pb.ErrorEnum_ErrorEnum_PVPEnd)
	}
	cfg := config.GetConfigManager()
	maxTimes := pvpMaxChallengeTimes(cfg)
	dayKey := pvpBusinessDayKey(now)

	var pvp *model.PVPState
	if cs, ok := store.CombatSnapshot(uid); ok && cs != nil {
		pvp = cs.PVP
	}

	usedTimes := int32(0)
	if pvp != nil && (pvp.ChallengeResetDay == 0 || pvp.ChallengeResetDay == dayKey) {
		usedTimes = pvp.ChallengeTimes
	}
	if usedTimes >= maxTimes {
		return int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)
	}

	absID := targetID
	if absID < 0 {
		absID = -absID
	}

	// 显式复仇入口（2002 ChoiceSection.revenge==true）：必须命中一条未复仇的防守战败战报且 battleHistoryId 匹配。
	if isRevenge {
		if pvp != nil && pvp.ChallengeResetDay == dayKey && pvpDailyAttackCount(pvp, targetID) >= 3 {
			return int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)
		}
		if pvp == nil || battleHistoryID == "" || battleHistoryID == "0" {
			return int32(pb.Err_ParamError)
		}
		sawAlreadyRevenged := false
		for _, rec := range pvp.History {
			if rec == nil || rec.BattleHistoryID != battleHistoryID {
				continue
			}
			if !rec.HasDirection || rec.IsAttack || rec.Status {
				return int32(pb.Err_ParamError)
			}
			if rec.OpponentUID == 0 || (rec.OpponentUID != targetID && rec.OpponentUID != -targetID) {
				return int32(pb.Err_ParamError)
			}
			if rec.Revenge {
				sawAlreadyRevenged = true
				continue
			}
			return 0
		}
		if sawAlreadyRevenged {
			return int32(pb.ErrorEnum_ErrorEnum_OperationNotAllow)
		}
		return int32(pb.Err_ParamError)
	}

	// 判断目标是否属于训练模式 NPC（ArenarobotData.Type == 2）。
	isTrainingNPC := false
	hasRealPlayer := store.HasPlayer(targetID)
	if cfg != nil {
		if r, ok := cfg.ArenaRobotByID(absID); ok && r != nil && r.Type == 2 {
			// targetID < 0 必为机器人/NPC；targetID > 0 且不是本服真实玩家时按兼容机器人 ID 识别。
			if targetID < 0 || !hasRealPlayer {
				isTrainingNPC = true
			}
		}
	}
	if isTrainingNPC {
		if pvp != nil && pvpNpcCoolUntil(pvp, absID) > now.Unix() {
			return int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)
		}
		return 0
	}

	// 实战对手当日 3 次挑战上限（Help_content_101301 desc19）。
	if pvp != nil && pvp.ChallengeResetDay == dayKey && pvpDailyAttackCount(pvp, targetID) >= 3 {
		return int32(pb.ErrorEnum_ErrorEnum_InsufficientTimes)
	}

	// 非复仇模式校验目标存在性：
	// UIJJCMainCtrl.lua:293 / JJCCardCellCtrl.lua:91-95 禁止重复挑战已击败（status==2 / Beaten）的实战卡片；
	// 当 pvp.Enemies 非空时，真人目标（targetID > 0）必须来自当前对手池（防止指定任意 UID 绕过匹配）。
	hasRolledEnemies := pvp != nil && len(pvp.Enemies) > 0
	if pvp != nil {
		for _, e := range pvp.Enemies {
			if e != nil && (e.RobotID == targetID || e.RobotID == -targetID) {
				if e.Beaten {
					return int32(pb.ErrorEnum_ErrorEnum_OperationNotAllow)
				}
				return 0
			}
		}
		for _, e := range pvp.NpcList {
			if e != nil && (e.RobotID == targetID || e.RobotID == -targetID) {
				if pvpNpcCoolUntil(pvp, absID) > now.Unix() {
					return int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)
				}
				return 0
			}
		}
	}
	if targetID > 0 {
		if hasRolledEnemies {
			return int32(pb.Err_ParamError)
		}
		if hasRealPlayer {
			return 0
		}
	}
	if cfg != nil {
		if r, ok := cfg.ArenaRobotByID(absID); ok && r != nil {
			return 0
		}
	}
	return int32(pb.Err_ParamError)
}

// setArenaChoiceRevenge records the explicit ChoiceSection.Revenge / BattleHistoryId
// flags for bType=6 so HandleSettleAccounts (13002) honors Revenge even when the target
// simultaneously appears as an unbeaten card in pvp.Enemies.
func setArenaChoiceRevenge(store *storage.Store, uid, targetID int32, isRevenge bool, historyID string) {
	if store == nil || uid <= 0 {
		return
	}
	_, _ = store.WithCombat(uid, func(_ *model.CombatState, p *model.Player) error {
		pvp := storage.EnsurePVPLocked(p)
		pvp.ActiveBattleTargetID = targetID
		pvp.ActiveBattleIsRevenge = isRevenge
		pvp.ActiveBattleHistoryID = historyID
		return nil
	})
}

// SetArenaChoiceAuto records ChoiceSection.power (1=Auto, 0=Manual) for bType=6
// so TCP 6001 EnterSection propagates EnterSection_S2C.Info.Auto accurately.
func SetArenaChoiceAuto(store *storage.Store, uid int32, auto bool) {
	if store == nil || uid <= 0 {
		return
	}
	_, _ = store.WithCombat(uid, func(_ *model.CombatState, p *model.Player) error {
		storage.EnsurePVPLocked(p).ActiveBattleAuto = auto
		return nil
	})
}
