package handler

// ============================================================================
// M21 世界 Boss 服务端实现
//
// 协议清单（client_dump/protos/WorldBoss.proto）：
//
//	220001 WorldBossMain             主界面
//	220002 WorldBossRankList         三张榜（最强一击 / 周榜 / 赛季榜）
//	220003 HistoryRankList           历史榜分页
//	220004 GetRankTeamInfo           查看他人出战阵容
//	220005 WorldBossChoiceSection    进图（回包是 PveAndTask_pb.ChoiceSection_S2C！）
//	220006 BattleLog                 挑战记录
//	220007 linkView                  顶部播报
//	220008 WorldBossSettleAccounts   结算
//	220009 WorldBossSweep            扫荡
//	220010 WorldBossSeasonSettle_S2C_Push 赛季结算推送
//
// ---- 真值来源（禁止编造）----
//   - 赛季 / Boss：WorldbossseasonData_Xls + WorldbossdataData_Xls（config.WorldBossSeasonFor
//     / WorldBossBossForSeason），进图 battleId 取 bossBattleId（客户端
//     MapPreLoadControl.lua:570 同源）；
//   - 战斗积分奖励：WorldbossrankrewardData_Xls 的 battlePoint 区间 ->
//     actualRewardId/actualRewardNum（config.WorldBossRankRewardForPoint，
//     与客户端 GetPtRewardByPt 同判定）；
//   - 赛季名次奖励：WorldbossseasonrewardData_Xls 的 seasonRank 区间；
//   - 伤害：storage.ConsumeBattleDamageRecords（6021 收口写入的真实遥测）；
//   - 胜负：只认服务端账本 storage.LastWonBattle（同 2003/13002 范式）；
//   - 排行榜：storage.WorldBossRankRows 对本服真实存档只读聚合。
// ============================================================================

import (
	"log"
	mathrand "math/rand"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// WorldBossHandler 覆盖 M21 世界 Boss 协议。
type WorldBossHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
	chat  *ChatHandler
}

// NewWorldBossHandler 构造世界 Boss handler。
func NewWorldBossHandler(store *storage.Store, cfg *config.ConfigManager) *WorldBossHandler {
	return &WorldBossHandler{store: store, cfg: cfg, chat: NewChatHandler()}
}

// wbBattleType 是世界 Boss 的玩法类型（客户端 EnumBattle.WorldBoss = 14，
// Common/Utility.lua:15-70）。BattleSession.BattleType 用它，6014 push 与
// 义肢排异判定都依赖它，不能与竞技场(6)/肉鸽(20) 混用。
const wbBattleType int32 = 14

// wbLogLimit 是保留的挑战记录条数上限（客户端 BattleLog 页签一屏 10 条）。
const wbLogLimit = 10

// wbWeekSeconds 是一周的秒数（周榜按此滑动，客户端不判周界，纯服务端口径）。
const wbWeekSeconds int32 = 7 * 24 * 3600

// CONST.WB_RANK_TYPE（work/device_lua_all/mt.lua:3211-3219）。
const (
	wbRankTypeCurrentScore int32 = 1 // 最强一击
	wbRankTypeWeekScore    int32 = 2 // 周总分
	wbRankTypeSeasonScore  int32 = 3 // 赛季排行

	// TimeeventpicturenewsData_Xls newsType=2/4 对单个 Boss 最小仅配 5 条（boss 5..12），
	// UIWB_NoticeCtrl.lua:151 用 #firstList 直接作 1 基下标访问 NewsBattleData。
	wbLinkViewMaxEntries = 5
	wbHistoryMaxPeriods  = 12
)

func (h *WorldBossHandler) wbHistoryMaxKeep() int {
	maxKeep := wbHistoryMaxPeriods
	if h.cfg != nil {
		if sc, ok := h.cfg.GetSystemConfig(99900235); ok && sc != nil {
			for _, v := range sc.Data2 {
				if int(v) > maxKeep {
					maxKeep = int(v)
				}
			}
		}
	}
	return maxKeep
}

// worldBossSeasonOrReport 取当前生效赛季 + Boss 行，并标注开放/覆盖状态。
func (h *WorldBossHandler) worldBossSeasonOrReport(now int64) (*config.WorldBossSeasonConfig, *config.WorldBossBossConfig, bool) {
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		return res.Season, res.Boss, false
	}
	return res.Season, res.Boss, true
}

func (h *WorldBossHandler) worldBossResolutionOrReport(now int64) (config.WorldBossResolution, bool) {
	if h.cfg == nil {
		return config.WorldBossResolution{Source: "closed"}, false
	}
	res := h.cfg.ResolveWorldBossAt(now)
	if !res.Open || res.Season == nil || res.Boss == nil {
		log.Printf("[WB] 世界 Boss 当前未开放 source=%s now=%d", res.Source, now)
		return res, false
	}
	return res, true
}

func (h *WorldBossHandler) wbDailyBattleCap() int32 {
	if h.cfg == nil {
		return 5
	}
	return h.cfg.WorldBossDailyBattleCount()
}

// wbTeamOpenCount 返回出战队伍数上限（Systemconfig 99900193 / WorldbossteamopenData）。
func (h *WorldBossHandler) wbTeamOpenCount() int32 {
	if h.cfg == nil {
		return 3
	}
	return h.cfg.WorldBossMaxTeams()
}

func (h *WorldBossHandler) wbTeamSize() int32 {
	if h.cfg == nil {
		return 4
	}
	return h.cfg.WorldBossTeamSize()
}

func (h *WorldBossHandler) wbOpenLevel() int32 {
	if h.cfg == nil {
		return 45
	}
	return h.cfg.WorldBossOpenLevel()
}

var wbRNGSeq uint64

func nextWorldBossRNGSeed(uid int32) int64 {
	seq := atomic.AddUint64(&wbRNGSeq, 1)
	mix := uint64(time.Now().UnixNano()) ^ (uint64(uint32(uid)) * 0x9e3779b97f4a7c15) ^ (seq * 0x517cc1b727220a95)
	return int64(mix)
}

// ensureWBDefaults 对齐赛季字段、换周清零、05:00 CST 日切幂等重置、跨赛季结算与惰性建状态（写档）。
func (h *WorldBossHandler) ensureWBDefaults(uid int32, season *config.WorldBossSeasonConfig, boss *config.WorldBossBossConfig, now int64) (*model.WorldBossState, error) {
	wb, _, _, err := h.ensureWBDefaultsAndSettle(uid, season, boss, now)
	return wb, err
}

func (h *WorldBossHandler) ensureWBDefaultsAndSettle(uid int32, season *config.WorldBossSeasonConfig, boss *config.WorldBossBossConfig, now int64) (*model.WorldBossState, *HandlerSync, []DomainPush, error) {
	var (
		prevSeasonScore int32
		prevSeasonRank  int32
	)
	if snap, ok := h.store.CombatSnapshot(uid); ok && snap != nil && snap.WorldBoss != nil {
		cur := snap.WorldBoss
		if season != nil && cur.SeasonID != 0 && cur.SeasonID != season.ID && cur.SeasonSettledID != cur.SeasonID {
			prevSeasonScore = cur.OwnSeasonScore
			if r, _, found := h.store.WorldBossArchivedSeasonRank(uid, cur.SeasonID); found && r > 0 {
				prevSeasonRank = r
			} else {
				prevSeasonRank, _ = h.wbRankOfSeasonScore(uid, cur.SeasonID)
			}
		}
	}

	dailyCap := h.wbDailyBattleCap()
	_, weekStartLong, _ := config.WorldBossWeekWindow(now)
	weekStart := int32(weekStartLong)
	maxHistoryKeep := h.wbHistoryMaxKeep()

	var settledSeason int32
	st, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		wb := storage.EnsureWorldBossLocked(p)

		if season != nil && wb.SeasonID != season.ID {
			hadPrevSeason := wb.SeasonID != 0
			if hadPrevSeason {
				h.store.ArchiveWorldBossPeriodLocked(wb.SeasonID, wb.BossID, wb.WeekStart, now, maxHistoryKeep)
				log.Printf("[WB] uid=%d 赛季切换 %d -> %d（重开新赛季榜，prevScore=%d prevRank=%d）",
					uid, wb.SeasonID, season.ID, wb.OwnSeasonScore, prevSeasonRank)
				if wb.SeasonSettledID != wb.SeasonID {
					settledSeason = wb.SeasonID
					prevSeasonScore = wb.OwnSeasonScore
					wb.SeasonSettledID = wb.SeasonID
				}
			}
			wb.SeasonID = season.ID
			wb.OwnSeasonScore = 0
			wb.OwnWeekScore = 0
			wb.OwnMaxScore = 0
			wb.MaxHitHurt = 0
			wb.MaxHitAddition = 0
			wb.MaxHitTeam = nil
			wb.Logs = nil
			wb.ActiveTeams = nil
			wb.WeekStart = weekStart
			wb.SweepCount = 0
			if boss != nil {
				wb.BossID = boss.ID
			}
			if hadPrevSeason {
				storage.ResetWorldBossWeeklyBattleCountLocked(wb, weekStart, dailyCap, now)
			} else {
				storage.ApplyWorldBossDailyResetLocked(wb, dailyCap, now)
			}
		} else if (wb.WeekStart != 0 && wb.WeekStart != weekStart) || (boss != nil && wb.BossID != 0 && wb.BossID != boss.ID) {
			weekRolled := wb.WeekStart != 0 && wb.WeekStart != weekStart
			// #4/#6: 跨周或同赛季轮换 Boss 前先幂等归档旧周期全服排行，再清周分与本周最强一击（保留赛季累计分/等级经验/上次阵容/Logs）。
			h.store.ArchiveWorldBossPeriodLocked(wb.SeasonID, wb.BossID, wb.WeekStart, now, maxHistoryKeep)
			wb.OwnWeekScore = 0
			wb.OwnMaxScore = 0
			wb.MaxHitHurt = 0
			wb.MaxHitAddition = 0
			wb.MaxHitTeam = nil
			wb.WeekStart = weekStart
			if boss != nil {
				wb.BossID = boss.ID
			}
			if weekRolled {
				// Help_content_100804 desc5：每周结算将未消耗次数清零，再按新周已跨过天数补每日 +1（上限 5）。
				storage.ResetWorldBossWeeklyBattleCountLocked(wb, weekStart, dailyCap, now)
			} else {
				storage.ApplyWorldBossDailyResetLocked(wb, dailyCap, now)
			}
		} else {
			if boss != nil && wb.BossID != boss.ID {
				wb.BossID = boss.ID
			}
			if wb.WeekStart == 0 {
				wb.WeekStart = weekStart
			}
			storage.ApplyWorldBossDailyResetLocked(wb, dailyCap, now)
		}
		return nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	wb := &model.WorldBossState{}
	if st != nil && st.WorldBoss != nil {
		wb = st.WorldBoss
	}
	if settledSeason == 0 || season == nil {
		return wb, nil, nil, nil
	}

	var settleRewards []*pb.Reward
	if h.cfg != nil && prevSeasonScore > 0 && prevSeasonRank > 0 {
		if row, ok := h.cfg.WorldBossSeasonRewardForRank(settledSeason, prevSeasonRank); ok && row != nil && row.SeasonReward > 0 {
			rnd := mathrand.New(mathrand.NewSource(nextWorldBossRNGSeed(uid)))
			for _, g := range game.ExpandWorldBossRewardPool(h.cfg, row.SeasonReward, 1, game.WorldBossRewardTypeJoin, rnd) {
				settleRewards = append(settleRewards, &pb.Reward{
					DefId: agInt32(g.DefID),
					Count: agInt32(g.Count),
					Type:  agInt32(g.Type),
				})
			}
		}
	}
	var sync *HandlerSync
	if len(settleRewards) > 0 {
		sync, _ = grantRoutedRewardsSync(h.store, h.cfg, uid, settleRewards)
		if sync.Empty() {
			sync = nil
		}
	}
	pushBody := pb.BuildWorldBossSeasonSettlePush(season.ID, settledSeason, prevSeasonRank, prevSeasonScore, settleRewards)
	pushes := []DomainPush{{
		CmdID: int32(pb.CmdEnum_CmdEnum_WorldBossSeasonSettlePush),
		Body:  pushBody,
	}}
	return wb, sync, pushes, nil
}

func (h *WorldBossHandler) wbRankOfSeasonScore(uid, seasonID int32) (rank, total int32) {
	rows := h.sortedSeasonRows(seasonID)
	for i, r := range rows {
		if r.UID == uid {
			return int32(i + 1), int32(len(rows))
		}
	}
	return 0, int32(len(rows))
}

func (h *WorldBossHandler) sortedMaxHitRows(seasonID int32) []storage.WorldBossRankRow {
	raw := h.store.WorldBossRankRows(seasonID)
	out := make([]storage.WorldBossRankRow, 0, len(raw))
	for _, r := range raw {
		if r.OwnMaxScore > 0 {
			out = append(out, r)
		}
	}
	sortWBByScore(out, func(r storage.WorldBossRankRow) int32 { return r.OwnMaxScore })
	return out
}

func (h *WorldBossHandler) sortedWeekRows(seasonID int32) []storage.WorldBossRankRow {
	raw := h.store.WorldBossRankRows(seasonID)
	out := make([]storage.WorldBossRankRow, 0, len(raw))
	for _, r := range raw {
		if r.OwnWeekScore > 0 {
			out = append(out, r)
		}
	}
	sortWBByScore(out, func(r storage.WorldBossRankRow) int32 { return r.OwnWeekScore })
	return out
}

func (h *WorldBossHandler) sortedSeasonRows(seasonID int32) []storage.WorldBossRankRow {
	raw := h.store.WorldBossRankRows(seasonID)
	out := make([]storage.WorldBossRankRow, 0, len(raw))
	for _, r := range raw {
		if r.OwnSeasonScore > 0 {
			out = append(out, r)
		}
	}
	sortWBByScore(out, func(r storage.WorldBossRankRow) int32 { return r.OwnSeasonScore })
	return out
}

// wbRankOf 返回该玩家在指定赛季最强一击榜上的名次（1 起；未上榜 0）。
func (h *WorldBossHandler) wbRankOf(uid, seasonID int32) (rank, total int32) {
	rows := h.sortedMaxHitRows(seasonID)
	for i, r := range rows {
		if r.UID == uid {
			return int32(i + 1), int32(len(rows))
		}
	}
	return 0, int32(len(rows))
}

// wbRankOfWeekScore 返回该玩家在指定赛季周榜上的名次（1 起；未上榜 0）。
func (h *WorldBossHandler) wbRankOfWeekScore(uid, seasonID int32) (rank, total int32) {
	rows := h.sortedWeekRows(seasonID)
	for i, r := range rows {
		if r.UID == uid {
			return int32(i + 1), int32(len(rows))
		}
	}
	return 0, int32(len(rows))
}

func (h *WorldBossHandler) playerHeadFrame(uid, fallback int32) int32 {
	if h.store != nil && uid > 0 {
		var headFrame int32
		h.store.WithPlayerRLocked(uid, func(pl *model.Player) {
			headFrame = pl.HeadFrame
		})
		if headFrame > 0 {
			return headFrame
		}
	}
	if fallback > 0 {
		return fallback
	}
	return 2000
}

// wbRankInfo 把一条排行行编码成 RANKINFO（playerInfo 是真 ChatInfo）。
func (h *WorldBossHandler) wbRankInfo(rank int32, r storage.WorldBossRankRow) *pb.WBRankInfo {
	return h.wbRankInfoWithScore(rank, r, r.OwnMaxScore)
}

func (h *WorldBossHandler) wbRankInfoWithScore(rank int32, r storage.WorldBossRankRow, score int32) *pb.WBRankInfo {
	return &pb.WBRankInfo{
		Rank:   rank,
		UID:    r.UID,
		Score:  score,
		Player: h.encodeChatInfo(r.PlayerCardSnapshot),
	}
}

// encodeChatInfo 复用 ChatHandler 的 ChatInfo 编码（字段口径唯一真源：chat.go）。
func (h *WorldBossHandler) encodeChatInfo(c storage.PlayerCardSnapshot) []byte {
	return h.chat.EncodeChatInfo(ChatInfoData{
		ID:            c.UID,
		Icon:          c.Icon,
		Level:         c.Level,
		Name:          c.Name,
		LastLoginTime: 0,
		Combat:        c.Combat,
		Birthday:      c.Birthday,
		CreateTime:    c.CreateTime,
		Head:          h.playerHeadFrame(c.UID, 2000),
		NameCard:      c.NameCard,
		CommanderBG:   c.CommanderBG,
		PVPSeasonRank: c.PVPSeasonRank,
	})
}

func (h *WorldBossHandler) encodeHistoryChatInfo(c model.WorldBossPlayerCard) []byte {
	headFallback := c.HeadFrame
	if headFallback <= 0 {
		headFallback = 2000
	}
	return h.chat.EncodeChatInfo(ChatInfoData{
		ID:            c.UID,
		Icon:          c.Icon,
		Level:         c.Level,
		Name:          c.Name,
		LastLoginTime: 0,
		Combat:        c.Combat,
		Birthday:      c.Birthday,
		CreateTime:    c.CreateTime,
		Head:          h.playerHeadFrame(c.UID, headFallback),
		NameCard:      c.NameCard,
		CommanderBG:   c.CommanderBG,
		PVPSeasonRank: c.PVPSeasonRank,
	})
}

func toWBAGInfos(team []*model.WorldBossAG) []*pb.WBAGInfo {
	if len(team) == 0 {
		return nil
	}
	out := make([]*pb.WBAGInfo, 0, len(team))
	for _, ag := range team {
		if ag == nil {
			continue
		}
		out = append(out, &pb.WBAGInfo{
			TableID:   ag.TableID,
			Level:     ag.Level,
			Star:      ag.Star,
			Tech:      ag.Tech,
			Power:     ag.Power,
			FashionID: ag.FashionID,
			Position:  ag.Position,
		})
	}
	return out
}

// maxHitOf 直接由持久化字段构造本周最强一击（不受 wbLogLimit=10 截断影响）；
// 仅当老存档 OwnMaxScore>0 且 MaxHitHurt==0 时从本周同分 Logs 兜底回查 Hurt。
func (h *WorldBossHandler) maxHitOf(wb *model.WorldBossState) *pb.WBWeekMaxHit {
	if wb == nil || wb.OwnMaxScore <= 0 {
		return nil
	}
	hurt := wb.MaxHitHurt
	if hurt == 0 {
		for _, lg := range wb.Logs {
			if lg == nil {
				continue
			}
			if wb.WeekStart != 0 && lg.Time < wb.WeekStart {
				continue
			}
			if lg.Score == wb.OwnMaxScore && lg.Hurt > 0 {
				hurt = lg.Hurt
				break
			}
		}
	}
	return &pb.WBWeekMaxHit{
		Score:      wb.OwnMaxScore,
		Hurt:       hurt,
		Addition:   wb.MaxHitAddition,
		MaxHitTeam: toWBAGInfos(wb.MaxHitTeam),
	}
}

// buildMainInfo 组装 WorldBossMainInfo（客户端 SetMainData 无 nil 守卫，必须整块给）。
//
// 客户端 UIWB_MainCtrl.lua:123-159 右栏与 SelfInfo 统一展示周分排行：
// OwnRank 与 TopRankList（前 3 名）取 sortedWeekRows，Score = OwnWeekScore。
// LastTeam 必须下发真实战姬 GUID（UIWB_FormationCtrl.lua:109 用 AGDataManager.GetAGData(armorGirlId)）。
func (h *WorldBossHandler) buildMainInfo(uid int32, wb *model.WorldBossState) *pb.WBMainInfo {
	info := &pb.WBMainInfo{
		BossID:         wb.BossID,
		SeasonID:       wb.SeasonID,
		OwnMaxScore:    wb.OwnMaxScore,
		OwnWeekScore:   wb.OwnWeekScore,
		OwnSeasonScore: wb.OwnSeasonScore,
		BattleCount:    wb.BattleCount,
		Exp:            wb.Exp,
		MaxInfo:        h.maxHitOf(wb),
	}
	rank, _ := h.wbRankOfWeekScore(uid, wb.SeasonID)
	info.OwnRank = rank
	rows := h.sortedWeekRows(wb.SeasonID)
	for i, r := range rows {
		if i >= 3 {
			break
		}
		info.TopRankList = append(info.TopRankList, h.wbRankInfoWithScore(int32(i+1), r, r.OwnWeekScore))
	}
	// lastTeam 是上次出战阵容（ARMORGIRLFORMATION 列表，armorGirlId 为真实战姬 GUID）。
	var guidByTable map[int32]int32
	for _, ag := range wb.LastTeam {
		if ag == nil {
			continue
		}
		guid := ag.GUID
		if guid == 0 && h.store != nil {
			if guidByTable == nil {
				girls := h.store.SnapshotPlayerArmorGirls(uid)
				guidByTable = make(map[int32]int32, len(girls))
				for _, g := range girls {
					if g != nil && g.GUID > 0 && guidByTable[g.TableID] == 0 {
						guidByTable[g.TableID] = g.GUID
					}
				}
			}
			guid = guidByTable[ag.TableID]
		}
		if guid <= 0 {
			continue
		}
		info.LastTeam = append(info.LastTeam, &pb.ArmorGirlFormation{
			Position:    agInt32(ag.Position),
			ArmorGirlId: agInt32(guid),
		})
	}
	return info
}

// ---- 220001 WorldBossMain ----

// HandleMain 处理 220001：主界面。
func (h *WorldBossHandler) HandleMain(uid int32, body []byte) []byte {
	rsp, _, _ := h.HandleMainWithPushes(uid, body)
	return rsp
}

// HandleMainWithPushes 处理 220001 并返回跨赛季 220010 推送及发奖 10011 同步增量。
func (h *WorldBossHandler) HandleMainWithPushes(uid int32, body []byte) ([]byte, *HandlerSync, []DomainPush) {
	now := time.Now().Unix()
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		code := int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive)
		if h.cfg == nil {
			code = int32(pb.Err_ParamError)
		}
		return pb.BuildWorldBossMainS2C(code, nil), nil, nil
	}
	wb, sync, pushes, err := h.ensureWBDefaultsAndSettle(uid, res.Season, res.Boss, now)
	if err != nil {
		log.Printf("[WB] 220001 uid=%d 存档不可用 err=%v", uid, err)
		return pb.BuildWorldBossMainS2C(int32(pb.Err_ParamError), nil), nil, nil
	}
	return pb.BuildWorldBossMainS2C(int32(pb.Err_Success), h.buildMainInfo(uid, wb)), sync, pushes
}

// ---- 220002 WorldBossRankList ----

// HandleRankList 处理 220002：三张榜。
//
// 三张榜口径（客户端 SetRankData 分别展示）：
//   - maxHitList：最强一击榜（OwnMaxScore）
//   - weekList  ：周榜（OwnWeekScore）
//   - seasonList：赛季榜（OwnSeasonScore）
func (h *WorldBossHandler) HandleRankList(uid int32, body []byte) []byte {
	now := time.Now().Unix()
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		return pb.BuildWorldBossRankListS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive), nil, nil, nil, 0, 0, 0, 0, 0, 0)
	}
	wb, err := h.ensureWBDefaults(uid, res.Season, res.Boss, now)
	if err != nil {
		log.Printf("[WB] 220002 uid=%d 存档不可用 err=%v", uid, err)
		return pb.BuildWorldBossRankListS2C(int32(pb.Err_ParamError), nil, nil, nil, 0, 0, 0, 0, 0, 0)
	}

	byMax := h.sortedMaxHitRows(wb.SeasonID)
	byWeek := h.sortedWeekRows(wb.SeasonID)
	bySeason := h.sortedSeasonRows(wb.SeasonID)

	maxHit := make([]*pb.WBRankInfo, 0, len(byMax))
	week := make([]*pb.WBRankInfo, 0, len(byWeek))
	seasonList := make([]*pb.WBRankInfo, 0, len(bySeason))
	var ownMaxRank, ownWeekRank, ownSeasonRank int32

	for i, r := range byMax {
		rank := int32(i + 1)
		maxHit = append(maxHit, h.wbRankInfo(rank, r))
		if r.UID == uid {
			ownMaxRank = rank
		}
	}
	for i, r := range byWeek {
		rank := int32(i + 1)
		week = append(week, &pb.WBRankInfo{Rank: rank, UID: r.UID, Score: r.OwnWeekScore, Player: h.encodeChatInfo(r.PlayerCardSnapshot)})
		if r.UID == uid {
			ownWeekRank = rank
		}
	}
	for i, r := range bySeason {
		rank := int32(i + 1)
		seasonList = append(seasonList, &pb.WBRankInfo{Rank: rank, UID: r.UID, Score: r.OwnSeasonScore, Player: h.encodeChatInfo(r.PlayerCardSnapshot)})
		if r.UID == uid {
			ownSeasonRank = rank
		}
	}
	return pb.BuildWorldBossRankListS2C(int32(pb.Err_Success), maxHit, week, seasonList,
		wb.OwnMaxScore, wb.OwnWeekScore, wb.OwnSeasonScore, ownMaxRank, ownWeekRank, ownSeasonRank)
}

// sortWBByScore 按给定分值字段降序稳定排序（同分按 UID 升序）。
func sortWBByScore(rows []storage.WorldBossRankRow, score func(storage.WorldBossRankRow) int32) {
	// 冒泡式插入排序足够（榜单条数 = 本服人数，实际规模很小），避免再引 sort 依赖。
	for i := 1; i < len(rows); i++ {
		for j := i; j > 0; j-- {
			a, b := score(rows[j-1]), score(rows[j])
			if a > b || (a == b && rows[j-1].UID < rows[j].UID) {
				break
			}
			rows[j-1], rows[j] = rows[j], rows[j-1]
		}
	}
}

// ---- 220003 HistoryRankList ----

// HandleHistoryRankList 处理 220003：往期历史榜。
//
// 客户端 UIWB_HistoryRankDetailCtrl.lua:25-119 口径：
//   - index 为 1 基倒序往期期号（index < 1 拒绝 Err_ParamError）；
//   - type 路由：1=CURRENT_SCORE（往期周最强一击）、2=WEEK_SCORE（往期周榜）、3=SEASON_SCORE（往期赛季榜）。
//   - 无对应往期归档时如实返回空列表与 0 分 0 名次，绝不拿当期榜冒充往期。
func (h *WorldBossHandler) HandleHistoryRankList(uid int32, body []byte) []byte {
	typ, index, err := pb.HistoryRankListReq(body)
	if err != nil {
		log.Printf("[WB] 220003 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildHistoryRankListS2C(int32(pb.Err_ParamError), nil, 0, 0, 0, 0)
	}
	if index < 1 || (typ != wbRankTypeCurrentScore && typ != wbRankTypeWeekScore && typ != wbRankTypeSeasonScore) {
		return pb.BuildHistoryRankListS2C(int32(pb.Err_ParamError), nil, 0, 0, typ, index)
	}
	now := time.Now().Unix()
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		return pb.BuildHistoryRankListS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive), nil, 0, 0, typ, index)
	}
	wb, err := h.ensureWBDefaults(uid, res.Season, res.Boss, now)
	if err != nil {
		return pb.BuildHistoryRankListS2C(int32(pb.Err_ParamError), nil, 0, 0, typ, index)
	}

	var (
		period *model.WorldBossHistoryPeriod
		rows   []*model.WorldBossHistoryRankRow
	)
	switch typ {
	case wbRankTypeCurrentScore:
		period = h.store.WorldBossArchivedPeriodAt(index)
		if period != nil {
			rows = period.MaxHitRows
		}
	case wbRankTypeWeekScore:
		period = h.store.WorldBossArchivedPeriodAt(index)
		if period != nil {
			rows = period.WeekRows
		}
	case wbRankTypeSeasonScore:
		period = h.store.WorldBossArchivedSeasonAt(wb.SeasonID, index)
		if period != nil {
			rows = period.SeasonRows
		}
	}

	if len(rows) == 0 {
		return pb.BuildHistoryRankListS2C(int32(pb.Err_Success), nil, 0, 0, typ, index)
	}
	out := make([]*pb.WBRankInfo, 0, len(rows))
	var ownScore, ownRank int32
	for i, r := range rows {
		if r == nil {
			continue
		}
		rank := int32(i + 1)
		out = append(out, &pb.WBRankInfo{
			Rank:   rank,
			UID:    r.UID,
			Score:  r.Score,
			Player: h.encodeHistoryChatInfo(r.PlayerCardSnapshot),
		})
		if r.UID == uid {
			ownScore = r.Score
			ownRank = rank
		}
	}
	return pb.BuildHistoryRankListS2C(int32(pb.Err_Success), out, ownScore, ownRank, typ, index)
}

// ---- 220004 GetRankTeamInfo ----

// HandleGetRankTeamInfo 处理 220004：查看指定玩家的出战阵容。
//
// index == 0 查当期最强一击/最近出战阵容；index >= 1 查历史周倒序第 index 期的该 targetUID 归档阵容。
// 没有记录时如实返回空 repeated，不伪造阵容。
func (h *WorldBossHandler) HandleGetRankTeamInfo(uid int32, body []byte) []byte {
	targetUID, index, err := pb.GetRankTeamInfoReq(body)
	if err != nil {
		log.Printf("[WB] 220004 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_ParamError), nil)
	}
	if targetUID == 0 || index < 0 {
		return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_ParamError), nil)
	}
	if index >= 1 {
		period := h.store.WorldBossArchivedPeriodAt(index)
		if period != nil {
			for _, r := range period.MaxHitRows {
				if r != nil && r.UID == targetUID && len(r.Team) > 0 {
					return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_Success), toWBAGInfos(r.Team))
				}
			}
		}
		return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_Success), nil)
	}
	if st, ok := h.store.CombatSnapshot(targetUID); ok && st != nil && st.WorldBoss != nil {
		if len(st.WorldBoss.MaxHitTeam) > 0 {
			return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_Success), toWBAGInfos(st.WorldBoss.MaxHitTeam))
		}
	}
	team, ok := h.store.WorldBossTeamOf(targetUID)
	if !ok {
		log.Printf("[WB] 220004 uid=%d 请求玩家 %d 的阵容，但该玩家无世界 Boss 出战记录（index=%d）", uid, targetUID, index)
		return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_Success), nil)
	}
	return pb.BuildGetRankTeamInfoS2C(int32(pb.Err_Success), toWBAGInfos(team))
}

// ---- 220005 WorldBossChoiceSection ----

// HandleChoiceSection 处理 220005：进图。
//
// 【回包格式是唯一的陷阱】客户端 DataManager.OnWBChoiceSectionCallBack 用
// **PveAndTask_pb.ChoiceSection_S2C** 解析回包（DataManager.lua:5623 段），
// 不是 WorldBoss 自己的任何消息；因此这里必须编码 ChoiceSection_S2C
// （errorCode=1 / host=2 / port=3 / sectionId=4），否则客户端 ParseFromString 崩。
//
// sectionId 下发 **bossId**：客户端 MapPreLoadControl.lua:569-570 用
// worldboss.sectionId 去查 WorldbossdataData_Xls 拿 bossScene/bossBattleId。
//
// 战斗服 host/port 与 2002 同源（handler/pve.go HandleChoiceSection）。
func (h *WorldBossHandler) HandleChoiceSection(uid int32, body []byte) []byte {
	bossID, set, isRetry, err := pb.WorldBossChoiceSectionReq(body)
	if err != nil {
		log.Printf("[WB] 220005 解码失败 uid=%d err=%v", uid, err)
		return wbChoiceSectionS2C(int32(pb.Err_ParamError), "", 0, 0)
	}
	now := time.Now().Unix()
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		return wbChoiceSectionS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive), "", 0, 0)
	}
	season, boss := res.Season, res.Boss
	if bossID == 0 {
		bossID = boss.ID
	}
	if bossID != boss.ID {
		if b, okB := h.cfg.WorldBossBossByID(bossID); okB && b != nil {
			boss = b
		}
	}
	if boss.BossBattleID == 0 {
		log.Printf("[WB] 220005 uid=%d Boss %d 的 bossBattleId 为 0，配表缺失，拒绝进图", uid, boss.ID)
		return wbChoiceSectionS2C(int32(pb.Err_ParamError), "", 0, 0)
	}

	var plLevel int32
	if !h.store.WithPlayerRLocked(uid, func(pl *model.Player) {
		plLevel = pl.Level
	}) {
		return wbChoiceSectionS2C(int32(pb.Err_ParamError), "", 0, 0)
	} else if openLv := h.wbOpenLevel(); plLevel < openLv {
		log.Printf("[WB] 220005 uid=%d 等级不足 level=%d < openLevel=%d", uid, plLevel, openLv)
		return wbChoiceSectionS2C(int32(pb.ErrorEnum_ErrorEnum_LIMIT_INSUFFICIENT_LEVEL), "", 0, 0)
	}

	wb, err := h.ensureWBDefaults(uid, season, boss, now)
	if err != nil {
		return wbChoiceSectionS2C(int32(pb.Err_ParamError), "", 0, 0)
	}
	if wb.BattleCount <= 0 {
		log.Printf("[WB] 220005 uid=%d 今日总力次数不足 battleCount=%d", uid, wb.BattleCount)
		return wbChoiceSectionS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossCountLimit), "", 0, 0)
	}

	maxTeams := h.wbTeamOpenCount()
	teamSize := h.wbTeamSize()
	var (
		teams    [][]*model.WorldBossAG
		flatTeam []*model.WorldBossAG
		code     pb.ErrorEnum
	)
	if isRetry != 0 && len(set) == 0 {
		if len(wb.ActiveTeams) > 0 {
			teams = wb.ActiveTeams
			for _, t := range teams {
				flatTeam = append(flatTeam, t...)
			}
		} else if len(wb.LastTeam) > 0 {
			teams, flatTeam, code = h.wbSplitStoredTeam(wb.LastTeam, maxTeams, teamSize)
			if code != pb.Err_Success {
				return wbChoiceSectionS2C(int32(code), "", 0, 0)
			}
		}
	} else {
		teams, flatTeam, code = h.wbTeamsFromSubmit(uid, set, maxTeams, teamSize)
		if code != pb.Err_Success {
			log.Printf("[WB] 220005 uid=%d 阵容校验失败 code=%d isRetry=%d", uid, code, isRetry)
			return wbChoiceSectionS2C(int32(code), "", 0, 0)
		}
	}
	if len(flatTeam) == 0 || len(teams) == 0 {
		log.Printf("[WB] 220005 uid=%d 提交的队伍为空且无历史阵容（isRetry=%d），拒绝进图", uid, isRetry)
		return wbChoiceSectionS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossTeamEmpty), "", 0, 0)
	}

	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		w := storage.EnsureWorldBossLocked(p)
		w.BossID = bossID
		w.ActiveTeams = teams
		w.LastTeam = flatTeam
		return nil
	}); err != nil {
		log.Printf("[WB] 220005 uid=%d 保存出战阵容失败 err=%v", uid, err)
		return wbChoiceSectionS2C(int32(pb.Err_ParamError), "", 0, 0)
	}

	host, port := config.PublicBattleEndpointForUID(uid)
	h.store.ResetBattleChainTelemetry(uid, bossID)
	sess := h.store.CreateBattleSession(uid, bossID, 0, wbBattleType, host, port)
	_, weekStartLong, _ := config.WorldBossWeekWindow(now)
	h.store.SetBattleSessionTypes(uid, sess.SessionID, season.ID, int32(weekStartLong), 0)
	h.store.ClearMOHSessionForNonMOHEntry(uid, "220005_worldboss")
	log.Printf("[WB] 220005 uid=%d 世界 Boss 进图 bossId=%d battle=%d teams=%d totalAG=%d session=%s",
		uid, bossID, boss.BossBattleID, len(teams), len(flatTeam), sess.SessionID)
	return wbChoiceSectionS2C(int32(pb.Err_Success), host, port, bossID)
}

func (h *WorldBossHandler) wbSplitStoredTeam(flat []*model.WorldBossAG, maxTeams, teamSize int32) ([][]*model.WorldBossAG, []*model.WorldBossAG, pb.ErrorEnum) {
	if len(flat) == 0 {
		return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamEmpty
	}
	if teamSize <= 0 {
		teamSize = 4
	}
	if maxTeams <= 0 {
		maxTeams = 3
	}
	buckets := make([][]*model.WorldBossAG, maxTeams)
	usedTables := make([]int32, 0, len(flat))
	var flatOut []*model.WorldBossAG
	for _, ag := range flat {
		if ag == nil || ag.TableID <= 0 {
			continue
		}
		pos := ag.Position
		if pos < 1 || pos > maxTeams*teamSize {
			return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamLimit
		}
		for _, prev := range usedTables {
			if prev == ag.TableID || (h.cfg != nil && h.cfg.AreArmorGirlsSameAGConflict(prev, ag.TableID)) {
				return nil, nil, pb.ErrorEnum_ErrorEnum_SquadArmorGirlIsUsed
			}
		}
		usedTables = append(usedTables, ag.TableID)
		teamIdx := (pos - 1) / teamSize
		cp := *ag
		buckets[teamIdx] = append(buckets[teamIdx], &cp)
		flatOut = append(flatOut, &cp)
	}
	var out [][]*model.WorldBossAG
	for _, b := range buckets {
		if len(b) > 0 {
			out = append(out, b)
		}
	}
	if len(out) == 0 {
		return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamEmpty
	}
	return out, flatOut, pb.Err_Success
}

// wbTeamsFromSubmit 解析并校验客户端多队阵容（最多 maxTeams 队 × teamSize 人，禁止跨队重复/同角色）。
func (h *WorldBossHandler) wbTeamsFromSubmit(uid int32, set []*pb.ArmorGirlFormation, maxTeams, teamSize int32) ([][]*model.WorldBossAG, []*model.WorldBossAG, pb.ErrorEnum) {
	if len(set) == 0 {
		return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamEmpty
	}
	if maxTeams <= 0 {
		maxTeams = 3
	}
	if teamSize <= 0 {
		teamSize = 4
	}
	girls := h.store.SnapshotPlayerArmorGirls(uid)
	byGUID := make(map[int32]*model.ArmorGirl, len(girls))
	byTable := make(map[int32]*model.ArmorGirl, len(girls))
	for _, g := range girls {
		if g == nil {
			continue
		}
		if g.GUID > 0 {
			byGUID[g.GUID] = g
		}
		if _, exists := byTable[g.TableID]; !exists {
			byTable[g.TableID] = g
		}
	}

	buckets := make([][]*model.WorldBossAG, maxTeams)
	seenPos := make(map[int32]bool, len(set))
	seenGUID := make(map[int32]bool, len(set))
	usedTables := make([]int32, 0, len(set))
	flatOut := make([]*model.WorldBossAG, 0, len(set))

	for _, f := range set {
		if f == nil || f.GetArmorGirlId() == 0 {
			continue
		}
		pos := f.GetPosition()
		if pos < 1 || pos > maxTeams*teamSize {
			return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamLimit
		}
		if seenPos[pos] {
			return nil, nil, pb.ErrorEnum_ErrorEnum_SquadArmorGirlIsUsed
		}
		seenPos[pos] = true

		id := f.GetArmorGirlId()
		g := byGUID[id]
		if g == nil {
			g = byTable[id]
		}
		if g == nil {
			log.Printf("[WB] 220005 uid=%d 队伍里的战姬 id=%d 不在存档中，拒绝/跳过", uid, id)
			continue
		}
		if g.GUID > 0 {
			if seenGUID[g.GUID] {
				return nil, nil, pb.ErrorEnum_ErrorEnum_SquadArmorGirlIsUsed
			}
			seenGUID[g.GUID] = true
		}
		for _, prevTable := range usedTables {
			if prevTable == g.TableID || (h.cfg != nil && h.cfg.AreArmorGirlsSameAGConflict(prevTable, g.TableID)) {
				return nil, nil, pb.ErrorEnum_ErrorEnum_SquadArmorGirlIsUsed
			}
		}
		usedTables = append(usedTables, g.TableID)

		ag := &model.WorldBossAG{
			GUID:      g.GUID,
			TableID:   g.TableID,
			Level:     g.Level,
			Star:      g.Star,
			Tech:      g.AwakeLevel,
			Power:     g.CurPower,
			FashionID: g.FashionID,
			Position:  pos,
		}
		if ag.Power == 0 {
			ag.Power = g.Combat
		}
		teamIdx := (pos - 1) / teamSize
		if len(buckets[teamIdx]) >= int(teamSize) {
			return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamLimit
		}
		buckets[teamIdx] = append(buckets[teamIdx], ag)
		flatOut = append(flatOut, ag)
	}

	teams := make([][]*model.WorldBossAG, 0, len(buckets))
	for _, b := range buckets {
		if len(b) > 0 {
			teams = append(teams, b)
		}
	}
	if len(teams) == 0 || len(flatOut) == 0 {
		return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamEmpty
	}
	if int32(len(teams)) > maxTeams {
		return nil, nil, pb.ErrorEnum_ErrorEnum_WorldBossTeamLimit
	}
	return teams, flatOut, pb.Err_Success
}

// ---- 220006 BattleLog ----

// HandleBattleLog 处理 220006：挑战记录。
func (h *WorldBossHandler) HandleBattleLog(uid int32, body []byte) []byte {
	st, ok := h.store.CombatSnapshot(uid)
	if !ok || st == nil || st.WorldBoss == nil {
		return pb.BuildBattleLogS2C(int32(pb.Err_Success), nil)
	}
	wb := st.WorldBoss
	logs := make([]*pb.WBBattleLog, 0, len(wb.Logs))
	for _, lg := range wb.Logs {
		if lg == nil {
			continue
		}
		msg := &pb.WBBattleLog{BossID: lg.BossID, Hurt: lg.Hurt, Score: lg.Score, Time: lg.Time}
		for _, ag := range lg.Team {
			if ag == nil {
				continue
			}
			msg.Team = append(msg.Team, &pb.WBAGInfo{
				TableID:   ag.TableID,
				Level:     ag.Level,
				Star:      ag.Star,
				Tech:      ag.Tech,
				Power:     ag.Power,
				FashionID: ag.FashionID,
				Position:  ag.Position,
			})
		}
		logs = append(logs, msg)
	}
	return pb.BuildBattleLogS2C(int32(pb.Err_Success), logs)
}

// ---- 220007 linkView ----

// HandleLinkView 处理 220007：顶部播报。
//
// 口径（客户端 WorldBossDataManager.SetLinkViewData 注释）：
// icon/head 是当期第一名头像与头像框，firstList 是本期所有「最强一击第一」
// 玩家 uid，name 是当期第一名名字，failName 是「被终结人」名字。
// 本服数据取真实排行第一；没有任何上榜玩家时全空（不编造播报）。
func (h *WorldBossHandler) HandleLinkView(uid int32, body []byte) []byte {
	now := time.Now().Unix()
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		return pb.BuildLinkViewS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive), 0, 0, nil, "", "")
	}
	rows := h.sortedMaxHitRows(res.Season.ID)
	if len(rows) == 0 {
		return pb.BuildLinkViewS2C(int32(pb.Err_Success), 0, 0, nil, "", "")
	}
	top := rows[0]
	_, weekStartLong, _ := config.WorldBossWeekWindow(now)
	weekStart := int32(weekStartLong)

	var firstList []int32
	var failName string
	if rec := h.store.WorldBossLinkViewSnapshot(); rec != nil &&
		rec.SeasonID == res.Season.ID &&
		rec.BossID == res.Boss.ID &&
		rec.WeekStart == weekStart &&
		len(rec.FirstList) > 0 &&
		rec.LastLeaderUID == top.UID {
		firstList = append([]int32(nil), rec.FirstList...)
		failName = rec.FailName
	} else {
		firstList = make([]int32, 0, 1)
		for _, r := range rows {
			if r.OwnMaxScore == top.OwnMaxScore {
				firstList = append(firstList, r.UID)
				if len(firstList) >= wbLinkViewMaxEntries {
					break
				}
			}
		}
	}
	return pb.BuildLinkViewS2C(int32(pb.Err_Success), top.Icon, h.playerHeadFrame(top.UID, 2000), firstList, top.Name, failName)
}

// ---- 220008 WorldBossSettleAccounts ----

// HandleSettleAccounts 处理 220008：结算。
//
// 服务端权威口径：
//  1. 校验 220005 会话并防重放（ClaimActiveBattleSessionForSettle）；isQuit==true 不扣次数不发奖；
//  2. 解耦 LastWonBattle：未击杀清场时只要正常收口且 hurt > 0 即按伤害+编队加成权威计分发奖；
//  3. addition 严格镜像 UIWB_FormationCtrl.RefreshBonus；score = floor(hurt*(100+addition)/100)；
//  4. OwnMaxScore 取历史单次最高 max(prev, score)，周分/赛季分累加；
//  5. BattleCount 从 5 倒减 1，奖励池（450000/450005）真实展开并走 14 域分发 + 10011 同步；
//  6. S2C exp 字段下发本次增量经验（对齐 UIWB_BattleSettlementCtrl 减算显示）。
func (h *WorldBossHandler) HandleSettleAccounts(uid int32, body []byte) ([]byte, *HandlerSync) {
	return h.handleSettleAccountsAt(uid, body, time.Now().Unix())
}

// handleSettleAccountsAt 支持指定时间戳（供测试确定性验证跨赛季/跨周在途战斗作废）。
func (h *WorldBossHandler) handleSettleAccountsAt(uid int32, body []byte, now int64) ([]byte, *HandlerSync) {
	isQuit, err := pb.WorldBossSettleReq(body)
	if err != nil {
		log.Printf("[WB] 220008 解码失败 uid=%d err=%v", uid, err)
		return pb.BuildWorldBossSettleS2C(int32(pb.Err_ParamError), false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		// Help_content_100804 desc3：赛季结束时在途战斗全部作废，销毁残留会话防止下赛季误结算。
		if actSess, hasAct := h.store.GetActiveBattleSessionByUID(uid); hasAct && actSess != nil &&
			actSess.BattleType == wbBattleType && actSess.State != model.BattleSessionSettled {
			staleBossID, _, _, _ := h.store.ClaimActiveBattleSessionForSettle(uid)
			if staleBossID != 0 {
				h.store.ResetBattleChainTelemetry(uid, staleBossID)
				h.store.ConsumeLastWonBattleIf(uid, staleBossID, func(int32) bool { return true })
			}
		}
		return pb.BuildWorldBossSettleS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive), false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}
	season, boss := res.Season, res.Boss

	// Help_content_100804 desc3：必须在 ensureWBDefaults 切换 SeasonID/WeekStart 之前检查在途 WB 会话是否属于过期赛季/旧周，
	// 若已跨赛季或跨周，无论 isQuit 真假均立即作废旧会话且不调用 ensureWBDefaults（保留旧 SeasonID/SeasonSettledID，
	// 待 220001 HandleMainWithPushes 正常推送 220010 赛季结算奖与 10011 增量，避免静默吞奖）。
	_, curWeekStartLong, _ := config.WorldBossWeekWindow(now)
	curWeekStart := int32(curWeekStartLong)
	var prevWB *model.WorldBossState
	if snap, okSnap := h.store.CombatSnapshot(uid); okSnap && snap != nil {
		prevWB = snap.WorldBoss
	}
	actSess, hasAct := h.store.GetActiveBattleSessionByUID(uid)
	hasActiveWBSess := hasAct && actSess != nil &&
		actSess.BattleType == wbBattleType &&
		actSess.State != model.BattleSessionSettled
	var sessSeason, sessWeek int32
	if hasActiveWBSess {
		sessSeason = actSess.Type1
		sessWeek = actSess.Type2
	}
	if sessSeason == 0 && prevWB != nil && prevWB.SeasonID != 0 {
		sessSeason = prevWB.SeasonID
	}
	if sessWeek == 0 && prevWB != nil && prevWB.WeekStart != 0 {
		sessWeek = prevWB.WeekStart
	}
	seasonExpired := (sessSeason != 0 && season != nil && sessSeason != season.ID) ||
		(prevWB != nil && prevWB.SeasonID != 0 && season != nil && prevWB.SeasonID != season.ID) ||
		(hasActiveWBSess && season != nil && season.StartTime > 0 && int64(season.StartTime) <= now && actSess.CreateTime > 0 && actSess.CreateTime < int64(season.StartTime))
	weekExpired := (hasActiveWBSess && sessWeek != 0 && curWeekStart != 0 && sessWeek != curWeekStart) ||
		(hasActiveWBSess && prevWB != nil && prevWB.WeekStart != 0 && curWeekStart != 0 && prevWB.WeekStart != curWeekStart) ||
		(hasActiveWBSess && curWeekStart > 0 && actSess.CreateTime > 0 && actSess.CreateTime < int64(curWeekStart))
	if seasonExpired || weekExpired {
		if hasActiveWBSess {
			staleBossID, _, _, _ := h.store.ClaimActiveBattleSessionForSettle(uid)
			if staleBossID != 0 {
				h.store.ResetBattleChainTelemetry(uid, staleBossID)
				h.store.ConsumeLastWonBattleIf(uid, staleBossID, func(int32) bool { return true })
			}
		}
		errCode := int32(pb.ErrorEnum_ErrorEnum_WorldBossWeekSettle)
		if seasonExpired {
			errCode = int32(pb.ErrorEnum_ErrorEnum_WorldBossSeasonSettle)
		}
		log.Printf("[WB] 220008 uid=%d 跨赛季/跨周在途战斗作废 isQuit=%v sessSeason=%d curSeason=%d sessWeek=%d curWeek=%d err=%d",
			uid, isQuit, sessSeason, season.ID, sessWeek, curWeekStart, errCode)
		return pb.BuildWorldBossSettleS2C(errCode, false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}

	wb, err := h.ensureWBDefaults(uid, season, boss, now)
	if err != nil {
		log.Printf("[WB] 220008 uid=%d 存档不可用 err=%v", uid, err)
		return pb.BuildWorldBossSettleS2C(int32(pb.Err_ParamError), false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}

	sessSectionID, _, hasSess, alreadySettled := h.store.ClaimActiveBattleSessionForSettle(uid)
	bossID := wb.BossID
	if hasSess && sessSectionID != 0 {
		bossID = sessSectionID
	}
	if bossID != boss.ID {
		if b, okB := h.cfg.WorldBossBossByID(bossID); okB && b != nil {
			boss = b
		}
	}

	// 中途退出：不结算、不扣次数、不发奖，只回当前主界面数据
	if isQuit {
		log.Printf("[WB] 220008 uid=%d 中途退出 bossId=%d，不结算不扣次", uid, bossID)
		return pb.BuildWorldBossSettleS2C(int32(pb.Err_Success), false, 0, 0, 0, nil, true, h.buildMainInfo(uid, wb), 0), nil
	}
	if alreadySettled {
		log.Printf("[WB] 220008 uid=%d 战斗会话已结算，拒绝重放", uid)
		return pb.BuildWorldBossSettleS2C(int32(pb.Err_ParamError), false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}
	if wb.BattleCount <= 0 {
		log.Printf("[WB] 220008 uid=%d 挑战次数不足 battleCount=%d", uid, wb.BattleCount)
		return pb.BuildWorldBossSettleS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossCountLimit), false, 0, 0, 0, nil, isQuit, h.buildMainInfo(uid, wb), 0), nil
	}

	// 核销可能存在的旧胜场标记（防止跨会话残留），但计分与发奖不再绑定必须击杀 Boss。
	won := false
	if _, lok := h.store.ConsumeLastWonBattleIf(uid, bossID, func(b int32) bool {
		return boss == nil || b == boss.BossBattleID
	}); lok {
		won = true
	}

	hurt := h.wbHurtOf(uid, bossID)
	h.store.ResetBattleChainTelemetry(uid, bossID)
	if !hasSess && hurt <= 0 && !won {
		log.Printf("[WB] 220008 uid=%d 无有效进图会话且零伤害零胜场，拒绝伪结算", uid)
		return pb.BuildWorldBossSettleS2C(int32(pb.Err_ParamError), false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}

	fielded := wb.LastTeam
	if len(wb.ActiveTeams) > 0 {
		fielded = nil
		for _, t := range wb.ActiveTeams {
			fielded = append(fielded, t...)
		}
	}
	tableIDs := make([]int32, 0, len(fielded))
	for _, ag := range fielded {
		if ag != nil && ag.TableID > 0 {
			tableIDs = append(tableIDs, ag.TableID)
		}
	}
	addition := game.ComputeWorldBossAddition(h.cfg, boss, tableIDs)
	score := game.ComputeWorldBossScore(int64(hurt), addition)
	if score == 0 && won && hurt == 0 {
		// 兼容无伤害遥测但确已击杀的纯 handler 单元测试场景
		score = 0
	}

	var (
		expDelta int32
		isNew    bool
		rewards  []*pb.Reward
	)
	rnd := mathrand.New(mathrand.NewSource(nextWorldBossRNGSeed(uid)))
	validHit := hurt > 0 || won
	if validHit {
		rewards = game.BuildWorldBossSettleRewards(h.cfg, season.ID, score, boss, rnd)
	}

	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		w := storage.EnsureWorldBossLocked(p)
		if w.BattleCount > 0 {
			w.BattleCount--
		}
		if validHit {
			prev := w.OwnMaxScore
			if score > w.OwnMaxScore {
				w.OwnMaxScore = score
				w.MaxHitHurt = hurt
				w.MaxHitAddition = addition
				w.MaxHitTeam = append([]*model.WorldBossAG(nil), fielded...)
				isNew = score > prev
			}
			if int64(w.OwnWeekScore)+int64(score) > int64(1<<31-1) {
				w.OwnWeekScore = 1<<31 - 1
			} else {
				w.OwnWeekScore += score
			}
			if int64(w.OwnSeasonScore)+int64(score) > int64(1<<31-1) {
				w.OwnSeasonScore = 1<<31 - 1
			} else {
				w.OwnSeasonScore += score
			}
			if boss != nil && boss.TeamExp > 0 {
				expDelta = boss.TeamExp
				w.Exp += expDelta
			}
			h.store.RecordWorldBossManualBattleLocked(uid)
		}
		w.Logs = append([]*model.WorldBossLog{{
			BossID: bossID,
			Hurt:   hurt,
			Score:  score,
			Team:   append([]*model.WorldBossAG(nil), fielded...),
			Time:   int32(now),
		}}, w.Logs...)
		if len(w.Logs) > wbLogLimit {
			w.Logs = w.Logs[:wbLogLimit]
		}
		return nil
	}); err != nil {
		log.Printf("[WB] 220008 uid=%d 落盘失败 err=%v", uid, err)
		return pb.BuildWorldBossSettleS2C(int32(pb.Err_ParamError), false, 0, 0, 0, nil, isQuit, nil, 0), nil
	}

	if validHit {
		if rows := h.sortedMaxHitRows(season.ID); len(rows) > 0 {
			_, weekStartLong, _ := config.WorldBossWeekWindow(now)
			h.store.UpdateWorldBossLinkView(season.ID, boss.ID, int32(weekStartLong), rows[0].UID, rows[0].Name, wbLinkViewMaxEntries)
		}
	}

	var sync *HandlerSync
	if len(rewards) > 0 {
		var res *storage.GrantResult
		sync, res = grantRoutedRewardsSync(h.store, h.cfg, uid, rewards)
		if res != nil {
			backfillWorldBossRewardsFromGrant(rewards, res.Rewards, nil)
		}
		if sync.Empty() {
			sync = nil
		}
	}
	st, _ := h.store.CombatSnapshot(uid)
	if st != nil && st.WorldBoss != nil {
		wb = st.WorldBoss
	}
	log.Printf("[WB] 220008 uid=%d 世界 Boss 结算 won=%v hurt=%d addition=%d score=%d expDelta=%d rewards=%d remainCount=%d",
		uid, won, hurt, addition, score, expDelta, len(rewards), wb.BattleCount)
	return pb.BuildWorldBossSettleS2C(int32(pb.Err_Success), isNew, score, hurt, addition, rewards, false, h.buildMainInfo(uid, wb), expDelta), sync
}

// wbHurtOf 取本场对 Boss 的累计伤害（我方对敌方造成的输出）。
//
// BattleDamageRecord.Type：1=我方 2=敌方。
// 真实战斗引擎遥测中，敌方记录的 Suffer 是 Boss 受到我方造成的伤害，Damage 是 Boss 打向我方的伤害；
// 我方记录的 Damage 是我方造成的伤害。因此优先取敌方 Suffer，其次取我方 Damage，绝不把 Boss 的输出算作玩家得分。
// 没有任何遥测时返回 0（客户端 hurt 是 required int32，0 合法）。
func (h *WorldBossHandler) wbHurtOf(uid, bossID int32) int32 {
	records := h.store.ConsumeBattleDamageRecords(uid, bossID)
	if len(records) == 0 {
		records = h.store.ConsumeBattleDamageRecords(uid, 0)
	}
	var enemySuffer int64
	var playerDamage int64
	for _, r := range records {
		if r.Type == 2 && r.Suffer > 0 {
			enemySuffer += r.Suffer
		} else if r.Type == 1 && r.Damage > 0 {
			playerDamage += r.Damage
		}
	}
	total := enemySuffer
	if total <= 0 {
		total = playerDamage
	}
	if total <= 0 {
		return 0
	}
	if total > int64(^uint32(0)>>1) {
		return int32(^uint32(0) >> 1)
	}
	return int32(total)
}

// ---- 220009 WorldBossSweep ----

// HandleSweep 处理 220009：扫荡。
//
// 扫荡按「已有最高分重复领奖」处理：每次扫荡按当前 ownMaxScore 命中同一档
// 奖励，次数受 sweepCount 约束（每档每天至多重领一次由客户端 UI 提示，
// 服务端只挡「没有成绩就扫荡」这一条硬约束，避免刷空奖）。
func (h *WorldBossHandler) HandleSweep(uid int32, body []byte) ([]byte, *HandlerSync) {
	count, err := pb.WorldBossSweepReq(body)
	if err != nil || count <= 0 {
		log.Printf("[WB] 220009 解码失败或次数非法 uid=%d count=%d err=%v", uid, count, err)
		return pb.BuildWorldBossSweepS2C(int32(pb.Err_ParamError), nil, nil, 0), nil
	}
	now := time.Now().Unix()
	res, open := h.worldBossResolutionOrReport(now)
	if !open {
		return pb.BuildWorldBossSweepS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossNotActive), nil, nil, 0), nil
	}
	season, boss := res.Season, res.Boss
	var plLevel int32
	if !h.store.WithPlayerRLocked(uid, func(pl *model.Player) {
		plLevel = pl.Level
	}) {
		return pb.BuildWorldBossSweepS2C(int32(pb.Err_ParamError), nil, nil, 0), nil
	} else if openLv := h.wbOpenLevel(); plLevel < openLv {
		log.Printf("[WB] 220009 uid=%d 等级不足 level=%d < openLevel=%d", uid, plLevel, openLv)
		return pb.BuildWorldBossSweepS2C(int32(pb.ErrorEnum_ErrorEnum_LIMIT_INSUFFICIENT_LEVEL), nil, nil, 0), nil
	}
	// 跨赛季时不得调用 ensureWBDefaults（其会静默消费 SeasonSettledID 并丢弃 220010 赛季结算推送与奖励 10011 同步）；
	// 参照 220008 口径返回 WorldBossSeasonSettle，保留旧赛季状态待 220001 HandleMainWithPushes 正常结算并推送 220010。
	if snap, okSnap := h.store.CombatSnapshot(uid); okSnap && snap != nil && snap.WorldBoss != nil {
		prevWB := snap.WorldBoss
		if prevWB.SeasonID != 0 && season != nil && prevWB.SeasonID != season.ID {
			log.Printf("[WB] 220009 uid=%d 跨赛季拒绝直接扫荡（保留旧赛季待 220001 推送 220010） prevSeason=%d curSeason=%d",
				uid, prevWB.SeasonID, season.ID)
			return pb.BuildWorldBossSweepS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossSeasonSettle), nil, nil, 0), nil
		}
	}
	wb, err := h.ensureWBDefaults(uid, season, boss, now)
	if err != nil {
		return pb.BuildWorldBossSweepS2C(int32(pb.Err_ParamError), nil, nil, 0), nil
	}
	if wb.OwnMaxScore <= 0 {
		log.Printf("[WB] 220009 uid=%d 无任何世界 Boss 成绩，拒绝扫荡", uid)
		return pb.BuildWorldBossSweepS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossSweepNoScore), nil, h.buildMainInfo(uid, wb), 0), nil
	}
	if wb.BattleCount < count {
		log.Printf("[WB] 220009 uid=%d 今日挑战次数不足（剩余 %d，请求 %d）", uid, wb.BattleCount, count)
		return pb.BuildWorldBossSweepS2C(int32(pb.ErrorEnum_ErrorEnum_WorldBossCountLimit), nil, h.buildMainInfo(uid, wb), 0), nil
	}
	costs, hasCosts := h.cfg.WorldBossSweepCostEntries()
	if !hasCosts {
		log.Printf("[WB] 220009 uid=%d ItemcostData[69000002] 缺失，拒绝扫荡", uid)
		return pb.BuildWorldBossSweepS2C(int32(pb.Err_ParamError), nil, h.buildMainInfo(uid, wb), 0), nil
	}

	rnd := mathrand.New(mathrand.NewSource(nextWorldBossRNGSeed(uid)))
	groups := make([][]*pb.Reward, 0, count)
	allRewards := make([]*pb.Reward, 0, count*8)
	for i := int32(0); i < count; i++ {
		single := game.BuildWorldBossSettleRewards(h.cfg, season.ID, wb.OwnMaxScore, boss, rnd)
		groups = append(groups, single)
		allRewards = append(allRewards, single...)
	}

	teamExpPerSweep := int32(0)
	if boss != nil && boss.TeamExp > 0 {
		teamExpPerSweep = boss.TeamExp
	}
	_, weekStartLong, _ := config.WorldBossWeekWindow(now)
	weekStart := int32(weekStartLong)

	before := takeSyncSnapshot(h.store, uid)
	wbAfter, grantRes, errCode, commitErr := h.store.CommitWorldBossSweep(
		uid, count, h.wbDailyBattleCap(), now,
		season.ID, boss.ID, weekStart,
		wb.OwnMaxScore, teamExpPerSweep,
		costs, allRewards, h.cfg,
	)
	if commitErr != nil {
		log.Printf("[WB] 220009 uid=%d 扫荡事务失败 err=%v", uid, commitErr)
		return pb.BuildWorldBossSweepS2C(int32(pb.Err_ParamError), nil, nil, 0), nil
	}
	if errCode != pb.Err_Success {
		log.Printf("[WB] 220009 uid=%d 扫荡校验被拒 code=%d", uid, errCode)
		return pb.BuildWorldBossSweepS2C(int32(errCode), nil, h.buildMainInfo(uid, wb), 0), nil
	}

	sync := before.diff(h.store, uid)
	appendGrantResultToSync(h.store, uid, sync, grantRes)
	if grantRes != nil {
		used := make([]bool, len(grantRes.Rewards))
		for i := range groups {
			backfillWorldBossRewardsFromGrant(groups[i], grantRes.Rewards, used)
		}
	}
	// 若消耗道具余额恰好降至 0，PlayerItemSnapshot 会省略该条目导致 diff 沿用旧 updateTime；
	// 在此补刷递增 updateTime 保证客户端背包扣减至 0。
	for i := range sync.Items {
		if sync.Items[i].Count == 0 {
			sync.Items[i].UpdateTime = pb.NextSyncUpdateTimeMS()
		}
	}
	if sync.Empty() {
		sync = nil
	}
	expDelta := teamExpPerSweep * count
	log.Printf("[WB] 220009 uid=%d 扫荡 %d 次成功，发奖 %d 条，expDelta=%d remainCount=%d",
		uid, len(groups), len(allRewards), expDelta, wbAfter.BattleCount)
	return pb.BuildWorldBossSweepS2C(int32(pb.Err_Success), groups, h.buildMainInfo(uid, wbAfter), expDelta), sync
}

// backfillWorldBossRewardsFromGrant 将 GrantResult 中的实例级字段（Extral/IsNew/Quality/UpdateTime）
// 按发放顺序回填到 S2C 奖励条，同时保留原条目的 Type（0=积分档宝箱，1=参与奖励）。
func backfillWorldBossRewardsFromGrant(targets, granted []*pb.Reward, used []bool) {
	if len(targets) == 0 || len(granted) == 0 {
		return
	}
	if used == nil {
		used = make([]bool, len(granted))
	}
	for _, rw := range targets {
		if rw == nil || rw.GetDefId() <= 0 {
			continue
		}
		for idx, gr := range granted {
			if used[idx] || gr == nil || gr.GetDefId() != rw.GetDefId() {
				continue
			}
			used[idx] = true
			if gr.Extral != nil {
				rw.Extral = proto.Int32(gr.GetExtral())
			}
			if gr.IsNew != nil {
				rw.IsNew = proto.Bool(gr.GetIsNew())
			}
			if gr.Quality != nil {
				rw.Quality = proto.Int32(gr.GetQuality())
			}
			if gr.UpdateTime != nil {
				rw.UpdateTime = proto.String(gr.GetUpdateTime())
			}
			break
		}
	}
}

// ---- 220010 赛季结算推送 ----

// BuildSeasonSettlePush 构造 220010 赛季结算推送，按 RewardpoolData 展开赛季奖励池（绝不下发原始池 ID）。
func (h *WorldBossHandler) BuildSeasonSettlePush(startSeason int32, lastRank, lastScore int32) []byte {
	var rewards []*pb.Reward
	if h.cfg != nil && lastRank > 0 {
		if row, ok := h.cfg.WorldBossSeasonRewardForRank(startSeason, lastRank); ok && row != nil && row.SeasonReward > 0 {
			for _, g := range game.ExpandWorldBossRewardPool(h.cfg, row.SeasonReward, 1, game.WorldBossRewardTypeJoin, nil) {
				rewards = append(rewards, &pb.Reward{
					DefId: agInt32(g.DefID),
					Count: agInt32(g.Count),
					Type:  agInt32(g.Type),
				})
			}
			log.Printf("[WB] 赛季 %d 名次 %d 命中赛季奖励档 id=%d（endingWord=%d，展开 %d 条）",
				startSeason, lastRank, row.ID, row.EndingWord, len(rewards))
		}
	}
	return pb.BuildWorldBossSeasonSettlePush(startSeason, startSeason, lastRank, lastScore, rewards)
}

// wbChoiceSectionS2C 编码 220005 的回包体。
//
// 【关键】客户端 DataManager.OnWBChoiceSectionCallBack 用
// PveAndTask_pb.ChoiceSection_S2C 解析回包（不是 WorldBoss 的任何消息），
// 因此这里必须按该消息编码：errorCode=1 / host=2 / port=3 / sectionId=4。
// 与 handler/pve.go HandleChoiceSection 的回包同一消息，避免客户端解析崩溃。
func wbChoiceSectionS2C(errCode int32, host string, port, sectionID int32) []byte {
	resp := &pb.ChoiceSection_S2C{ErrorCode: proto.Int32(errCode)}
	if errCode == int32(pb.Err_Success) {
		resp.Host = proto.String(host)
		resp.Port = proto.Int32(port)
		resp.SectionId = proto.Int32(sectionID)
	}
	raw, err := proto.Marshal(resp)
	if err != nil {
		return nil
	}
	return raw
}
