package handler

import (
	"fmt"
	"log"
	"math/rand"
	"sort"
	"strconv"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

const (
	rtaBarrierTimeoutS           int64 = 5
	rtaSettlePVEGuardWindow            = 60 * time.Second
	rtaSettleGuardPruneThreshold       = 256
)

type rtaSettleGuardEntry struct {
	coord     *RTACoordinator
	settledAt time.Time
}

// rtaSettleGuardRegistry encapsulates per-UID RTA live/post-settle PVE 2003 guard state.
// Lock ordering invariant: never call rtaCoordHasLiveBattle (which takes c.mu) while holding r.mu.
type rtaSettleGuardRegistry struct {
	mu             sync.Mutex
	entries        map[int32]rtaSettleGuardEntry
	pruneThreshold int
}

var rtaDefaultSettleGuards = &rtaSettleGuardRegistry{
	entries:        make(map[int32]rtaSettleGuardEntry),
	pruneThreshold: rtaSettleGuardPruneThreshold,
}

func (r *rtaSettleGuardRegistry) pruneExpiredLocked(now time.Time) {
	if r == nil || len(r.entries) == 0 || now.IsZero() {
		return
	}
	limit := r.pruneThreshold
	if limit <= 0 {
		limit = rtaSettleGuardPruneThreshold
	}
	if len(r.entries) < limit {
		return
	}
	for uid, entry := range r.entries {
		if entry.coord == nil && !entry.settledAt.IsZero() && now.Sub(entry.settledAt) > rtaSettlePVEGuardWindow {
			delete(r.entries, uid)
		}
	}
}

func (r *rtaSettleGuardRegistry) markLive(uid int32, c *RTACoordinator) {
	if r == nil || uid <= 0 || c == nil {
		return
	}
	r.mu.Lock()
	if r.entries == nil {
		r.entries = make(map[int32]rtaSettleGuardEntry)
	}
	r.pruneExpiredLocked(time.Now())
	r.entries[uid] = rtaSettleGuardEntry{coord: c}
	r.mu.Unlock()
}

func (r *rtaSettleGuardRegistry) markSettled(uid int32, at time.Time) {
	if r == nil || uid <= 0 {
		return
	}
	now := at
	if now.IsZero() {
		now = time.Now()
	}
	r.mu.Lock()
	if r.entries == nil {
		r.entries = make(map[int32]rtaSettleGuardEntry)
	}
	r.pruneExpiredLocked(now)
	r.entries[uid] = rtaSettleGuardEntry{coord: nil, settledAt: at}
	r.mu.Unlock()
}

func (r *rtaSettleGuardRegistry) clear(uid int32) {
	if r == nil || uid <= 0 {
		return
	}
	r.mu.Lock()
	cur, ok := r.entries[uid]
	r.mu.Unlock()
	if !ok {
		return
	}
	if cur.coord != nil && rtaCoordHasLiveBattle(cur.coord, uid) {
		return
	}
	r.mu.Lock()
	if latest, exists := r.entries[uid]; exists && latest.coord == cur.coord && latest.settledAt.Equal(cur.settledAt) {
		delete(r.entries, uid)
	}
	r.mu.Unlock()
}

func (r *rtaSettleGuardRegistry) reason(uid int32, now time.Time) (bool, string) {
	if r == nil || uid <= 0 {
		return false, ""
	}
	r.mu.Lock()
	r.pruneExpiredLocked(now)
	cur, ok := r.entries[uid]
	r.mu.Unlock()
	if !ok {
		return false, ""
	}
	if cur.coord != nil {
		if rtaCoordHasLiveBattle(cur.coord, uid) {
			return true, "active_live_rta"
		}
		// 房间已不存在或已终局：自动清理过期 coord 引用，避免永久锁死后续 PVE 空体 2003。
		r.mu.Lock()
		if latest, exists := r.entries[uid]; exists && latest.coord == cur.coord && latest.settledAt.Equal(cur.settledAt) {
			latest.coord = nil
			if latest.settledAt.IsZero() {
				delete(r.entries, uid)
			} else {
				r.entries[uid] = latest
			}
			cur = latest
		} else if exists {
			cur = latest
		} else {
			cur = rtaSettleGuardEntry{}
		}
		r.mu.Unlock()
	}
	if !cur.settledAt.IsZero() {
		if now.Sub(cur.settledAt) <= rtaSettlePVEGuardWindow {
			return true, "recent_rta_settle"
		}
		r.mu.Lock()
		if latest, exists := r.entries[uid]; exists && latest.coord == nil && latest.settledAt.Equal(cur.settledAt) {
			delete(r.entries, uid)
		}
		r.mu.Unlock()
	}
	return false, ""
}

func (r *rtaSettleGuardRegistry) reset() {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.entries = make(map[int32]rtaSettleGuardEntry)
	r.mu.Unlock()
}

// ResetRTASettleGuardsForTest clears the global RTA settle guard registry for test isolation.
func ResetRTASettleGuardsForTest() {
	rtaDefaultSettleGuards.reset()
}

// rtaCoordHasLiveBattle 只读校验指定协调器上该玩家是否仍在 [rtaPhaseStart, rtaPhaseEnd) 活跃战局中。
// 严禁在持有 rtaSettleGuardRegistry.mu 时调用，以保证锁序单调（仅 c.mu -> r.mu）。
func rtaCoordHasLiveBattle(c *RTACoordinator, uid int32) bool {
	if c == nil || uid <= 0 {
		return false
	}
	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	active := room != nil && room.status >= rtaPhaseStart && room.status < rtaPhaseEnd
	c.mu.Unlock()
	return active
}

func rtaMarkLiveBattleUID(uid int32, c *RTACoordinator) {
	rtaDefaultSettleGuards.markLive(uid, c)
}

func rtaMarkSettledUID(uid int32, at time.Time) {
	rtaDefaultSettleGuards.markSettled(uid, at)
}

func rtaClearSettleGuardUID(uid int32) {
	rtaDefaultSettleGuards.clear(uid)
}

func rtaSettleGuardReason(uid int32, now time.Time) (bool, string) {
	return rtaDefaultSettleGuards.reason(uid, now)
}

func setReconnectRoundSync(b *liveRTABattleState, idx int, v bool) {
	if b == nil || idx < 0 || idx > 1 {
		return
	}
	b.reconnectRoundSync[idx] = v
}

func consumeReconnectRoundSync(b *liveRTABattleState, idx int) bool {
	if b == nil || idx < 0 || idx > 1 {
		return false
	}
	if !b.reconnectRoundSync[idx] {
		return false
	}
	b.reconnectRoundSync[idx] = false
	return true
}

func clearReconnectRoundSync(b *liveRTABattleState) {
	if b == nil {
		return
	}
	b.reconnectRoundSync = [2]bool{}
}

type rtaStoreSyncJob struct {
	uidA   int32
	uidB   int32
	roomID int64
	status int32
}

// tick 驱动匹配放宽与单人超时转 Bot、BP 拟真动作与 30s 超时替选、断线判负、6013 加载超时、6015/6019 同步屏障、Bot ~650ms 主动出招与 15s 回合超时代打。
//
// 锁序约定（Wave 5B）：始终先持有 c.mu，再在需要战斗引擎写锁时进入 b.engine.SkillFWWithLive（即 c.mu -> e.mu），
// 绝不反向获取；真实存储写库（syncRoomStateToStore / settleLiveRoom / 建房前机库快照）一律在释放 c.mu 后执行。
func (c *RTACoordinator) tick(now time.Time) {
	nowSec := now.Unix()
	nowMs := now.UnixMilli()
	var pushes []rtaPendingPush
	var storeSyncs []rtaStoreSyncJob
	var soloFallbackTickets []*rtaMatchTicket
	type settleJob struct {
		room      *liveRTARoom
		winnerUID int32
		surrender bool
	}
	type botTurnJob struct {
		room        *liveRTARoom
		b           *liveRTABattleState
		actSeq      int64
		round       int32
		nextTurnCnt int32
		surrenderOK bool
		botUnitSide combat.UnitSide
		opts        combat.RTABotAIOptions
	}
	var settlements []settleJob
	var botTurnJobs []botTurnJob

	rtaOpen := true
	if c.cfg != nil {
		rtaOpen = c.cfg.ResolveRTAAt(nowSec).Open
	}

	c.mu.Lock()
	// 0a. 双人优先：若队列中已有 >=2 名真人且达到分段放宽窗口，优先互配成双人房。
	for rtaOpen && len(c.queue) >= 2 {
		head := c.queue[0]
		oppIdx := c.findQueueMatchLocked(head.uid, head.score, nowSec)
		if oppIdx < 0 {
			break
		}
		opp := c.queue[oppIdx]
		// 先移除索引较大者（oppIdx > 0），再移除 0 号
		c.queue = append(c.queue[:oppIdx], c.queue[oppIdx+1:]...)
		c.queue = c.queue[1:]
		h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}
		c.pairTwoHumansFromQueueLocked(h, head, opp, nowSec, &pushes, &storeSyncs)
	}
	// 0b. 单人排队超时转最强 AI 影子：仅当队列中仅剩 1 名孤立真人且等待 >= soloBotFallbackDelay（默认 5s）时触发。
	if rtaOpen && len(c.queue) == 1 {
		t := c.queue[0]
		if t != nil && t.uid > 0 {
			enterMs := t.enterAtMs
			if enterMs <= 0 {
				enterMs = t.enterAt * 1000
			}
			fallbackMs := c.soloBotFallbackDelay.Milliseconds()
			if fallbackMs <= 0 {
				fallbackMs = rtaSoloBotFallbackDelayS * 1000
			}
			if nowMs-enterMs >= fallbackMs {
				c.queue = c.queue[:0]
				soloFallbackTickets = append(soloFallbackTickets, t)
			}
		}
	}

	for _, room := range c.rooms {
		if room == nil || room.status >= rtaPhaseEnd {
			continue
		}
		// 1. 断线宽限判负：一方断线超过 rtaDisconnectGraceS 且另一方在线（Bot 恒在线）
		if room.sides[0] != nil && room.sides[1] != nil {
			d0 := !room.sides[0].isBot && room.sides[0].disconnectedAt > 0 && nowSec-room.sides[0].disconnectedAt >= rtaDisconnectGraceS
			d1 := !room.sides[1].isBot && room.sides[1].disconnectedAt > 0 && nowSec-room.sides[1].disconnectedAt >= rtaDisconnectGraceS
			if d0 && !d1 {
				settlements = append(settlements, settleJob{room: room, winnerUID: room.sides[1].uid, surrender: true})
				continue
			}
			if d1 && !d0 {
				settlements = append(settlements, settleJob{room: room, winnerUID: room.sides[0].uid, surrender: true})
				continue
			}
			if d0 && d1 && nowSec-room.sides[0].disconnectedAt >= rtaCancelMatchTTLSec() {
				// 双方全部离线超长兜底销毁房间
				room.status = rtaPhaseEnd
				clearReconnectRoundSync(room.battle)
				if !room.sides[0].isBot && room.sides[0].uid > 0 {
					delete(c.uidToRoom, room.sides[0].uid)
					rtaMarkSettledUID(room.sides[0].uid, now)
				}
				if !room.sides[1].isBot && room.sides[1].uid > 0 {
					delete(c.uidToRoom, room.sides[1].uid)
					rtaMarkSettledUID(room.sides[1].uid, now)
				}
				delete(c.rooms, room.roomID)
				continue
			}
		}

		// 2a-hover. Bot 选人阶段 300018 预选悬停预览（拟人模式下 ~55% 思考进度时发一次）
		if room.status >= rtaPhasePick1 && room.status < rtaPhaseBan2 && room.hasBot() &&
			room.botBPHoverAtMs > 0 && !room.botBPHoverSent && nowMs >= room.botBPHoverAtMs && nowMs < room.botBPActAtMs {
			c.emitBotBPHoverLocked(room, &pushes)
		}

		// 2a. Bot BP 阶段拟真延迟驱动，始终先于 BP 超时检查，确保 Bot 侧永不触发超时。
		if room.status < rtaPhaseStart && room.hasBot() && room.botBPActAtMs > 0 && nowMs >= room.botBPActAtMs {
			c.driveBotBPLocked(room, now, &pushes, &storeSyncs)
			continue
		}

		// 2b. 战前 BP 阶段超时自动替选（人类超时兜底；Bot 侧若尚未行动则先走 Bot AI 决断）
		if room.status < rtaPhaseStart && room.phaseDeadline > 0 && nowSec >= room.phaseDeadline {
			if room.hasBot() {
				c.driveBotBPLocked(room, now, &pushes, &storeSyncs)
				if room.status >= rtaPhaseStart || room.phaseDeadline > nowSec {
					continue
				}
			}
			c.handleBPTimeoutLocked(room, now, &pushes, &storeSyncs)
			continue
		}

		// 3. 战中同步超时与 Bot 主动出招
		b := room.battle
		if b == nil || b.settled || b.engine == nil {
			continue
		}
		humanLoaded := (room.sides[0] != nil && !room.sides[0].isBot && b.loaded[0]) ||
			(room.sides[1] != nil && !room.sides[1].isBot && b.loaded[1])
		// 3a. 6013 加载超时（60s）：至少一方真人已进战，到期后强制开启第 1 回合同步窗口
		if (!b.loaded[0] || !b.loaded[1]) && b.loadDeadline > 0 && nowSec >= b.loadDeadline && humanLoaded {
			b.loaded[0] = true
			b.loaded[1] = true
		}
		humanRoundReady := (room.sides[0] != nil && !room.sides[0].isBot && b.roundReady[0]) ||
			(room.sides[1] != nil && !room.sides[1].isBot && b.roundReady[1])
		// 3b. 6015 同步屏障超时（5s）：先到真人已发 6015 且超过 5s，强制推 6016
		if b.loaded[0] && b.loaded[1] && !b.roundStartSent && humanRoundReady &&
			b.roundReadyRound == b.engine.Round && room.phaseDeadline > 0 && nowSec >= room.phaseDeadline {
			c.dispatchRoundStartLocked(room, now, &pushes)
			continue
		}
		// 3b-bot. Bot 回合主动出招：仅在 c.mu 内标记在途并摘取只读快照，实际战术决策与真引擎影子推演在释放 c.mu 后执行，
		// 避免高档 AI 计算阻塞全服其他房间的匹配、BP 与出招请求。
		if b.roundStartSent && !b.skillCastThisAct && !b.awaitingRoundEnd && !b.botActInFlight && b.botActAtMs > 0 && nowMs >= b.botActAtMs {
			human := room.humanSide()
			if human == nil || human.disconnectedAt == 0 {
				botSide, humanSide := room.findBotAndHuman()
				tactLevel := combat.RTATacticalLevelGrandmaster
				apexMode := false
				style := combat.RTAStyleBalanced
				if botSide != nil && botSide.botProfile != nil {
					tactLevel = botSide.botProfile.Tier.tacticalLevel()
					apexMode = botSide.botProfile.Tier.isApexOrHigher()
					style = rtaBotCombatStyle(botSide.botProfile)
				}
				botUnitSide := combat.UnitSide(b.internalSideA)
				if room.botSideIndex() == 1 {
					botUnitSide = combat.SideEnemy
				}
				b.botActInFlight = true
				botTurnJobs = append(botTurnJobs, botTurnJob{
					room:        room,
					b:           b,
					actSeq:      b.currentActSeq,
					round:       b.engine.Round,
					nextTurnCnt: b.botTurnCount + 1,
					surrenderOK: c.botSurrenderEnabled && b.loaded[0] && b.loaded[1] && humanSide != nil && humanSide.uid > 0,
					botUnitSide: botUnitSide,
					opts: combat.RTABotAIOptions{
						ApexMode:         apexMode,
						TacticalLevel:    tactLevel,
						UseTacticalLevel: true,
						FairBeliefMode:   true,
						EnableShadowSim:  apexMode,
						Style:            style,
					},
				})
				continue
			}
		}
		// 3c. 15s 回合超时自动出招
		if b.roundStartSent && !b.skillCastThisAct && !b.awaitingRoundEnd && !b.botActInFlight && b.turnDeadline > 0 && nowSec >= b.turnDeadline {
			c.autoActTurnTimeoutLocked(room, nowSec, &pushes)
			continue
		}
		humanRoundEnded := (room.sides[0] != nil && !room.sides[0].isBot && b.roundEnded[0]) ||
			(room.sides[1] != nil && !room.sides[1].isBot && b.roundEnded[1])
		// 3d. 6019 动画完成屏障超时（5s）：真人已上报 6019 且另一方超过 5s 未报，强制收尾
		if b.awaitingRoundEnd && b.roundEndDeadline > 0 && nowSec >= b.roundEndDeadline && humanRoundEnded {
			if winSide, over := c.finalizeRoundEndLocked(room, b.engine.Round, &pushes); over {
				winnerUID := room.sides[winSide].uid
				settlements = append(settlements, settleJob{room: room, winnerUID: winnerUID, surrender: false})
			}
		}
	}
	c.mu.Unlock()

	// 锁外执行 Bot 战术决策（仅持各自引擎读锁 e.mu.RLock），完成后再短时回持 c.mu 提交技能落库与 6018 组包。
	if len(botTurnJobs) > 0 {
		decisions := make([]combat.RTABotTurnDecision, len(botTurnJobs))
		for i, job := range botTurnJobs {
			decisions[i] = job.b.engine.DecideRTABotTurn(
				job.botUnitSide,
				job.round,
				job.nextTurnCnt,
				job.surrenderOK,
				job.opts,
			)
		}
		c.mu.Lock()
		for i, job := range botTurnJobs {
			job.b.botActInFlight = false
			if job.room.status >= rtaPhaseEnd || job.room.battle != job.b || job.b.settled ||
				job.b.skillCastThisAct || job.b.awaitingRoundEnd || job.b.currentActSeq != job.actSeq {
				continue
			}
			if c.commitBotTurnDecisionLocked(job.room, job.opts, decisions[i], nowSec, &pushes) {
				if human := job.room.humanSide(); human != nil && human.uid > 0 {
					settlements = append(settlements, settleJob{room: job.room, winnerUID: human.uid, surrender: true})
				}
			}
		}
		c.mu.Unlock()
	}

	if len(storeSyncs) > 0 {
		h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}
		for _, job := range storeSyncs {
			h.syncRoomStateToStore(job.uidA, job.uidB, job.roomID, job.status)
		}
	}
	for _, ticket := range soloFallbackTickets {
		c.spawnSoloBotRoom(ticket, now)
	}
	c.emit(pushes)
	for _, job := range settlements {
		h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}
		h.settleLiveRoom(job.room, job.winnerUID, job.surrender)
	}
}

func (c *RTACoordinator) pairTwoHumansFromQueueLocked(h *RTAHandler, firstTicket, secondTicket *rtaMatchTicket, nowSec int64, pushes *[]rtaPendingPush, storeSyncs *[]rtaStoreSyncJob) {
	if firstTicket == nil || secondTicket == nil {
		return
	}
	seasonID := int32(0)
	var systemBans []int32
	if c.cfg != nil {
		res := c.cfg.ResolveRTAAt(nowSec)
		seasonID = res.SeasonID
		systemBans = append([]int32(nil), res.BanList...)
	}
	battleID := int32(23999997)
	if c.cfg != nil && seasonID > 0 {
		if sc, ok := c.cfg.RTASeason(seasonID); ok && sc != nil && sc.BattleFrenzy > 0 {
			battleID = sc.BattleFrenzy
		}
	}
	roomID := time.Now().UnixMilli()
	if roomID <= c.lastRoomID {
		roomID = c.lastRoomID + 1
	}
	c.lastRoomID = roomID

	s0 := &liveRTASide{
		uid:         firstTicket.uid,
		platform:    firstTicket.platform,
		wireSide:    rtaWireSideFor(firstTicket.platform, firstTicket.uid),
		isFirstPick: true,
	}
	s1 := &liveRTASide{
		uid:         secondTicket.uid,
		platform:    secondTicket.platform,
		wireSide:    rtaWireSideFor(secondTicket.platform, secondTicket.uid),
		isFirstPick: false,
	}
	room := &liveRTARoom{
		roomID:        roomID,
		seasonID:      seasonID,
		battleID:      battleID,
		status:        rtaPhaseEnter,
		phaseDeadline: nowSec + rtaEnterRoomTimeoutS,
		systemBans:    systemBans,
		sides:         [2]*liveRTASide{s0, s1},
	}
	c.rooms[roomID] = room
	c.uidToRoom[s0.uid] = roomID
	c.uidToRoom[s1.uid] = roomID
	*pushes = append(*pushes,
		rtaPendingPush{uid: s0.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push), body: c.buildMatchPushLocked(room, s0.uid, h)},
		rtaPendingPush{uid: s1.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push), body: c.buildMatchPushLocked(room, s1.uid, h)},
	)
	*storeSyncs = append(*storeSyncs, rtaStoreSyncJob{uidA: s0.uid, uidB: s1.uid, roomID: roomID, status: rtaPhaseEnter})
	log.Printf("[RTA] tick 放宽双人匹配成功 room=%d first=%d second=%d battleId=%d", roomID, s0.uid, s1.uid, battleID)
}

// buildHumanPowerAndRoster 在锁外只读分析人类玩家机库实际练度（按真实战力降序 Top-16 快照 + Top-6 战力/一速/深研/誓约/连败），
// 绝不修改任何玩家存档，不持 c.mu。
func (h *RTAHandler) buildHumanPowerAndRoster(uid int32, rtaSnap *model.RTAState) (rtaHumanPowerSummary, []model.RTAPick) {
	var summary rtaHumanPowerSummary
	if rtaSnap != nil {
		summary.PlacementNum = rtaSnap.PlacementNum
		summary.PlacementAll = rtaSettingInt("placementNum", rtaDefaultPlacementAll)
		for _, rec := range rtaSnap.BattleLogs {
			if rec.IsWin == 2 {
				summary.RecentLossStreak++
			} else {
				break
			}
		}
	}
	if h == nil || h.store == nil || uid <= 0 {
		return summary, nil
	}
	ags := h.store.SnapshotPlayerArmorGirls(uid)
	if len(ags) == 0 {
		return summary, h.rtaShadowPool(uid)
	}
	deps := snapshotArmorGirlBatchDeps(h.store, uid, nil)
	type agPowerItem struct {
		ag         *model.ArmorGirl
		combat     int32
		speed      int32
		researchLv int32
		hasOath    bool
		hasEW      int32
	}
	items := make([]agPowerItem, 0, len(ags))
	for _, ag := range ags {
		if ag == nil || ag.TableID <= 0 {
			continue
		}
		info := deps.buildInfo(ag)
		var combatVal, spdVal int32
		if info != nil {
			combatVal = info.GetCombat()
			for _, a := range info.GetLastAttrs() {
				if a != nil && a.GetPropEnum() == 4 {
					spdVal = a.GetValue()
					break
				}
			}
		}
		if combatVal <= 0 {
			combatVal = ag.Combat
		}
		var resSum, resCnt int32
		for _, eqID := range deps.wornEquipIDs(ag.GUID) {
			if eq := deps.equipByID[eqID]; eq != nil {
				resSum += eq.AwakeLevel
				resCnt++
			}
		}
		var avgRes int32
		if resCnt > 0 {
			avgRes = resSum / resCnt
		}
		hasOath := ag.FavorTime > 0 || len(ag.FavorRemouldAttrs) > 0
		var hasEW int32
		if w := deps.weaponsByAG[ag.GUID]; w != nil && w.WeaponID > 0 {
			hasEW = 1
		}
		items = append(items, agPowerItem{
			ag:         ag,
			combat:     combatVal,
			speed:      spdVal,
			researchLv: avgRes,
			hasOath:    hasOath,
			hasEW:      hasEW,
		})
	}
	if len(items) == 0 {
		return summary, h.rtaShadowPool(uid)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].combat != items[j].combat {
			return items[i].combat > items[j].combat
		}
		if items[i].ag.Star != items[j].ag.Star {
			return items[i].ag.Star > items[j].ag.Star
		}
		if items[i].ag.Level != items[j].ag.Level {
			return items[i].ag.Level > items[j].ag.Level
		}
		return items[i].ag.GUID < items[j].ag.GUID
	})

	topN := 6
	if len(items) < topN {
		topN = len(items)
	}
	var sumCombat, sumRes int64
	for i := 0; i < topN; i++ {
		sumCombat += int64(items[i].combat)
		sumRes += int64(items[i].researchLv)
		if items[i].speed > summary.Top6MaxSpeed {
			summary.Top6MaxSpeed = items[i].speed
		}
		if items[i].hasOath {
			summary.Top6OathCount++
		}
	}
	summary.HasData = true
	summary.Top6AvgCombat = int32(sumCombat / int64(topN))
	summary.Top6AvgResearchLv = int32(sumRes / int64(topN))

	rosterLimit := 16
	if len(items) < rosterLimit {
		rosterLimit = len(items)
	}
	roster := make([]model.RTAPick, 0, rosterLimit)
	for i := 0; i < rosterLimit; i++ {
		it := items[i]
		roster = append(roster, model.RTAPick{
			ID:         it.ag.GUID,
			TableID:    it.ag.TableID,
			Level:      it.ag.Level,
			Star:       it.ag.Star,
			Tech:       it.ag.AwakeLevel,
			ExclWeapon: it.hasEW,
			Rank:       it.ag.Rank,
			FashionID:  it.ag.FashionID,
		})
	}
	return summary, roster
}

// spawnSoloBotRoom 在 c.mu 锁外完成人类机库快照与 Bot 档案构建，再短锁建房并向人类推送 300005。
func (c *RTACoordinator) spawnSoloBotRoom(ticket *rtaMatchTicket, now time.Time) {
	if ticket == nil || ticket.uid <= 0 {
		return
	}
	nowSec := now.Unix()
	h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}

	// 锁外只读读取人类机库练度与近期禁选（绝不持 c.mu 读 store）
	var seasonID int32
	var humanRecentBan []int32
	rtaSnap, _ := h.rtaSnapshot(ticket.uid)
	if rtaSnap != nil {
		seasonID = rtaSnap.SeasonID
		if len(rtaSnap.RecentBan) > 0 {
			humanRecentBan = append([]int32(nil), rtaSnap.RecentBan...)
		}
	}
	if seasonID == 0 && c.cfg != nil {
		if active, ok := c.cfg.ActiveRTASeason(nowSec); ok {
			seasonID = active.ID
		}
	}
	battleID := int32(23999997)
	if c.cfg != nil && seasonID > 0 {
		if sc, ok := c.cfg.RTASeason(seasonID); ok && sc != nil && sc.BattleFrenzy > 0 {
			battleID = sc.BattleFrenzy
		}
	}
	humanPower, humanRoster := h.buildHumanPowerAndRoster(ticket.uid, rtaSnap)

	var roomID int64
	var matchPush []byte
	var botUID int32
	var botFirst bool

	c.mu.Lock()
	if rid, exists := c.uidToRoom[ticket.uid]; exists {
		if existing := c.rooms[rid]; existing != nil && existing.status < rtaPhaseEnd {
			c.mu.Unlock()
			return
		}
		delete(c.uidToRoom, ticket.uid)
	}
	roomID = now.UnixMilli()
	if roomID <= c.lastRoomID {
		roomID = c.lastRoomID + 1
	}
	c.lastRoomID = roomID

	c.nextBotSeq++
	botUID = rtaBotUIDBase - c.nextBotSeq // 严格负数虚拟 UID（如 -100001），不进 uidToRoom、不落库
	switch c.botFirstPickOverride {
	case 1:
		botFirst = true
	case -1:
		botFirst = false
	default:
		botFirst = rand.Intn(2) == 1
	}
	botPlat := ticket.platform
	if botPlat == "" {
		botPlat = "bilibili"
	}
	recentHist := c.snapshotBotHistoryLocked(ticket.uid)
	profile := newRTABotProfileAdaptive(botUID, botPlat, ticket.score, c.cfg, roomID^int64(ticket.uid), uint8(c.botTierOverride), humanPower, recentHist)

	humanSide := &liveRTASide{
		uid:         ticket.uid,
		platform:    ticket.platform,
		wireSide:    rtaWireSideFor(ticket.platform, ticket.uid),
		isFirstPick: !botFirst,
	}
	botSide := &liveRTASide{
		uid:         botUID,
		platform:    profile.Platform,
		wireSide:    rtaWireSideFor(profile.Platform, botUID),
		isFirstPick: botFirst,
		enteredRoom: true, // Bot 侧自动就绪，人类发来 300003 立即推进 BAN_1
		isBot:       true,
		botProfile:  profile,
	}
	var sides [2]*liveRTASide
	if botFirst {
		sides = [2]*liveRTASide{botSide, humanSide}
	} else {
		sides = [2]*liveRTASide{humanSide, botSide}
	}
	var systemBans []int32
	if c.cfg != nil {
		res := c.cfg.ResolveRTAAt(nowSec)
		if !res.Open {
			c.mu.Unlock()
			return
		}
		if res.SeasonID > 0 {
			seasonID = res.SeasonID
		}
		if res.Season != nil && res.Season.BattleFrenzy > 0 {
			battleID = res.Season.BattleFrenzy
		}
		systemBans = append([]int32(nil), res.BanList...)
	}
	room := &liveRTARoom{
		roomID:         roomID,
		seasonID:       seasonID,
		battleID:       battleID,
		status:         rtaPhaseEnter,
		phaseDeadline:  nowSec + rtaEnterRoomTimeoutS,
		systemBans:     systemBans,
		sides:          sides,
		humanRecentBan: humanRecentBan,
		humanRoster:    humanRoster,
	}
	c.rooms[roomID] = room
	c.uidToRoom[ticket.uid] = roomID // 只登记人类 UID，绝不将负数 botUID 写入 uidToRoom
	matchPush = c.buildMatchPushLocked(room, ticket.uid, h)
	c.mu.Unlock()

	h.syncRoomStateToStore(ticket.uid, 0, roomID, rtaPhaseEnter)
	c.emit([]rtaPendingPush{{
		uid:   ticket.uid,
		cmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push),
		body:  matchPush,
	}})
	log.Printf("[RTA] 单人排队超时转 AI 影子 room=%d human=%d(score=%d avgCombat=%d maxSpd=%d resLv=%d lossStreak=%d) bot=%d(%s tier=%d strat=%s capSpd=%d) botFirst=%v battleId=%d",
		roomID, ticket.uid, ticket.score, humanPower.Top6AvgCombat, humanPower.Top6MaxSpeed, humanPower.Top6AvgResearchLv, humanPower.RecentLossStreak,
		botUID, profile.Name, profile.Tier, profile.Strategy, profile.AdaptiveMaxSpeed, botFirst, battleID)
}

// emitBotBPHoverLocked 在 Bot 选人思考过半时推送一条 300018 Preliminary_S2C_Push 预选悬停给人类玩家。
func (c *RTACoordinator) emitBotBPHoverLocked(room *liveRTARoom, pushes *[]rtaPendingPush) {
	if room == nil || !room.hasBot() || room.botBPHoverSent {
		return
	}
	room.botBPHoverSent = true
	room.botBPHoverAtMs = 0
	if expectedPickSideIndex(room.status) != room.botSideIndex() {
		return
	}
	bot, human := room.findBotAndHuman()
	if bot == nil || human == nil || human.uid <= 0 || bot.botProfile == nil {
		return
	}
	h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}
	ctx := c.buildBotBPContextLocked(room, bot, human)
	pick, ok := rtaBotDecidePick(bot.botProfile, ctx)
	if !ok || pick.TableID <= 0 || rtaPickHas(bot.picks, pick.ID) || h.isTableBannedInRoomLocked(room, pick.TableID) {
		return
	}
	position := int32(len(bot.picks)) + 1
	if position > rtaPicksPerSide {
		position = rtaPicksPerSide
	}
	pickPB := &pb.RTAPickAG{
		ID: pick.ID, TableID: pick.TableID, Level: pick.Level, Star: pick.Star,
		Tech: pick.Tech, ExclWeapon: pick.ExclWeapon, Rank: pick.Rank,
		IsBan: pick.IsBan, FashionID: pick.FashionID,
	}
	*pushes = append(*pushes, rtaPendingPush{
		uid:   human.uid,
		cmdID: int32(pb.CmdEnum_CmdEnum_Preliminary),
		body:  pb.BuildRTAPreliminaryPush(position, pickPB),
	})
}

func (c *RTACoordinator) buildBotBPContextLocked(room *liveRTARoom, bot, human *liveRTASide) rtaBotBPContext {
	preBanNum := 1
	if c.cfg != nil && room.seasonID > 0 {
		if sc, ok := c.cfg.RTASeason(room.seasonID); ok && sc != nil && sc.PreBanNum > 0 {
			preBanNum = int(sc.PreBanNum)
		}
	}
	var humanPreBans []int32
	var humanPicks []model.RTAPick
	var humanObservedPicks []int32
	if human != nil {
		humanPreBans = append([]int32(nil), human.preBans...)
		humanPicks = append([]model.RTAPick(nil), human.picks...)
		if human.uid > 0 {
			humanObservedPicks = c.snapshotBotHistoryLocked(human.uid).HumanObservedPicks
		}
	}
	return rtaBotBPContext{
		Cfg:                c.cfg,
		SystemBans:         append([]int32(nil), room.systemBans...),
		BotPreBans:         append([]int32(nil), bot.preBans...),
		HumanPreBans:       humanPreBans,
		BotPicks:           append([]model.RTAPick(nil), bot.picks...),
		HumanPicks:         humanPicks,
		HumanRecentBan:     append([]int32(nil), room.humanRecentBan...),
		HumanObservedPicks: humanObservedPicks,
		HumanRoster:        nil, // 公平信息边界：线上房间绝不向 PreBan 透视人类未公开机库
		PreBanNum:          preBanNum,
		BotIsFirstPick:     bot.isFirstPick,
	}
}

// driveBotBPLocked 在持有 c.mu 时执行 Bot 当前阶段的 BP 动作并广播 300004 给人类。
func (c *RTACoordinator) driveBotBPLocked(room *liveRTARoom, now time.Time, pushes *[]rtaPendingPush, storeSyncs *[]rtaStoreSyncJob) {
	if room == nil || !room.hasBot() || room.status >= rtaPhaseStart {
		return
	}
	bot, human := room.findBotAndHuman()
	if bot == nil || human == nil {
		return
	}
	nowSec := now.Unix()
	nowMs := now.UnixMilli()
	c.clearBotBPScheduleLocked(room)
	h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}
	ctx := c.buildBotBPContextLocked(room, bot, human)

	switch {
	case room.status == rtaPhaseBan1:
		if !bot.preBanDone {
			bot.preBans = rtaBotDecidePreBan(bot.botProfile, ctx)
			bot.preBanDone = true
		}
		if human.preBanDone && bot.preBanDone {
			room.status = rtaPhasePick1
			room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownPick", rtaPhaseTimeoutS))
			if expectedPickSideIndex(room.status) == room.botSideIndex() {
				c.scheduleBotBPLocked(room, nowMs)
			}
			c.queueRoomPushAllLocked(room, h, pushes)
		}

	case room.status >= rtaPhasePick1 && room.status < rtaPhaseBan2:
		if expectedPickSideIndex(room.status) != room.botSideIndex() {
			return
		}
		pick, ok := rtaBotDecidePick(bot.botProfile, ctx)
		if !ok || pick.TableID <= 0 || rtaPickHas(bot.picks, pick.ID) || h.isTableBannedInRoomLocked(room, pick.TableID) {
			log.Printf("[RTA-BOT] room=%d BP pick 返回无效/冲突候选(ok=%v tableId=%d)，跳过推进异常", room.roomID, ok, pick.TableID)
			return
		}
		bot.picks = append(bot.picks, pick)
		prevIdx := expectedPickSideIndex(room.status)
		total := len(room.sides[0].picks) + len(room.sides[1].picks)
		if total >= rtaPicksPerSide*2 {
			room.status = rtaPhaseBan2
			room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownBan", rtaPhaseTimeoutS))
			c.scheduleBotBPLocked(room, nowMs)
		} else {
			room.status = rtaPhasePick1 + int32(total)
			if expectedPickSideIndex(room.status) != prevIdx {
				room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownPick", rtaPhaseTimeoutS))
			} else if room.phaseDeadline < nowSec+5 {
				room.phaseDeadline = nowSec + 5
			}
			if expectedPickSideIndex(room.status) == room.botSideIndex() {
				c.scheduleBotBPLocked(room, nowMs)
			}
		}
		c.queueRoomPushAllLocked(room, h, pushes)

	case room.status == rtaPhaseBan2:
		if !bot.ban2Done && len(human.picks) > 0 {
			targetGUID := rtaBotDecideBan2(bot.botProfile, ctx)
			if !rtaPickHas(human.picks, targetGUID) {
				targetGUID = human.picks[0].ID
			}
			bot.ban2TargetGUID = targetGUID
			bot.ban2Done = true
		}
		if human.ban2Done && bot.ban2Done {
			markPickBanned(human.picks, bot.ban2TargetGUID)
			markPickBanned(bot.picks, human.ban2TargetGUID)
			room.status = rtaPhaseTrim
			room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownSet", rtaPhaseTimeoutS))
			c.scheduleBotBPLocked(room, nowMs)
			c.queueRoomPushAllLocked(room, h, pushes)
		}

	case room.status == rtaPhaseTrim:
		if !bot.trimDone {
			order := rtaBotDecideTrim(bot.botProfile, ctx)
			if len(order) == 0 {
				order = autoBattleOrderForPicks(bot.picks)
			}
			bot.battleOrder = order
			bot.botSrc = rtaBotBuildSquadSource(bot.botProfile, bot.picks)
			bot.trimDone = true
		}
		if human.trimDone && bot.trimDone {
			if bot.botProfile != nil {
				c.recordBotHistoryLocked(human.uid, bot.botProfile.Strategy, bot.botProfile.Name, bot.picks, human.picks)
			}
			room.status = rtaPhaseStart
			room.phaseDeadline = nowSec + int64(rtaSettingInt("battleLoadingTime", rtaBattleLoadTimeoutS))
			c.queueRoomPushAllLocked(room, h, pushes)
			room.status = rtaPhaseMain
			c.queueRoomPushAllLocked(room, h, pushes)
			*storeSyncs = append(*storeSyncs, rtaStoreSyncJob{uidA: human.uid, uidB: 0, roomID: room.roomID, status: rtaPhaseMain})
		}
	}
}

func (c *RTACoordinator) handleBPTimeoutLocked(room *liveRTARoom, now time.Time, pushes *[]rtaPendingPush, storeSyncs *[]rtaStoreSyncJob) {
	nowSec := now.Unix()
	nowMs := now.UnixMilli()
	h := &RTAHandler{store: c.store, cfg: c.cfg, coord: c}
	switch {
	case room.status == rtaPhaseEnter:
		room.sides[0].enteredRoom = true
		room.sides[1].enteredRoom = true
		room.status = rtaPhaseBan1
		room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownPreBan", rtaPhaseTimeoutS))
		if room.hasBot() {
			c.scheduleBotBPLocked(room, nowMs)
		}
		c.queueRoomPushAllLocked(room, h, pushes)
	case room.status == rtaPhaseBan1:
		preBanNum := int32(1)
		if c.cfg != nil && room.seasonID > 0 {
			if sc, ok := c.cfg.RTASeason(room.seasonID); ok && sc != nil && sc.PreBanNum > 0 {
				preBanNum = sc.PreBanNum
			}
		}
		for _, s := range room.sides {
			if s != nil && !s.preBanDone && !s.isBot {
				s.preBans = h.autoPreBansForPlayer(s.uid, room.systemBans, int(preBanNum))
				s.preBanDone = true
			}
		}
		room.status = rtaPhasePick1
		room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownPick", rtaPhaseTimeoutS))
		if room.hasBot() && expectedPickSideIndex(room.status) == room.botSideIndex() {
			c.scheduleBotBPLocked(room, nowMs)
		}
		c.queueRoomPushAllLocked(room, h, pushes)
	case room.status >= rtaPhasePick1 && room.status < rtaPhaseBan2:
		idx := expectedPickSideIndex(room.status)
		if idx < 0 || room.sides[idx] == nil || room.sides[idx].isBot {
			return
		}
		s := room.sides[idx]
		if pick, ok := h.autoNextPickForSideLocked(room, s); ok {
			s.picks = append(s.picks, pick)
		}
		total := len(room.sides[0].picks) + len(room.sides[1].picks)
		if total >= rtaPicksPerSide*2 {
			room.status = rtaPhaseBan2
			room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownBan", rtaPhaseTimeoutS))
			if room.hasBot() {
				c.scheduleBotBPLocked(room, nowMs)
			}
		} else {
			room.status = rtaPhasePick1 + int32(total)
			room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownPick", rtaPhaseTimeoutS))
			if room.hasBot() && expectedPickSideIndex(room.status) == room.botSideIndex() {
				c.scheduleBotBPLocked(room, nowMs)
			}
		}
		c.queueRoomPushAllLocked(room, h, pushes)
	case room.status == rtaPhaseBan2:
		for i, s := range room.sides {
			other := room.sides[1-i]
			if s != nil && !s.isBot && other != nil && !s.ban2Done && len(other.picks) > 0 {
				s.ban2TargetGUID = other.picks[0].ID
				s.ban2Done = true
			}
		}
		markPickBanned(room.sides[1].picks, room.sides[0].ban2TargetGUID)
		markPickBanned(room.sides[0].picks, room.sides[1].ban2TargetGUID)
		room.status = rtaPhaseTrim
		room.phaseDeadline = nowSec + int64(rtaSettingInt("countdownSet", rtaPhaseTimeoutS))
		if room.hasBot() {
			c.scheduleBotBPLocked(room, nowMs)
		}
		c.queueRoomPushAllLocked(room, h, pushes)
	case room.status == rtaPhaseTrim:
		for _, s := range room.sides {
			if s != nil && !s.trimDone && !s.isBot {
				s.battleOrder = autoBattleOrderForPicks(s.picks)
				s.trimDone = true
			}
		}
		if bot, human := room.findBotAndHuman(); bot != nil {
			if bot.botSrc == nil {
				bot.botSrc = rtaBotBuildSquadSource(bot.botProfile, bot.picks)
			}
			if human != nil && bot.botProfile != nil {
				c.recordBotHistoryLocked(human.uid, bot.botProfile.Strategy, bot.botProfile.Name, bot.picks, human.picks)
			}
		}
		c.clearBotBPScheduleLocked(room)
		room.status = rtaPhaseStart
		room.phaseDeadline = nowSec + int64(rtaSettingInt("battleLoadingTime", rtaBattleLoadTimeoutS))
		c.queueRoomPushAllLocked(room, h, pushes)
		room.status = rtaPhaseMain
		c.queueRoomPushAllLocked(room, h, pushes)
		var uidA, uidB int32
		if room.sides[0] != nil && !room.sides[0].isBot {
			uidA = room.sides[0].uid
		}
		if room.sides[1] != nil && !room.sides[1].isBot {
			uidB = room.sides[1].uid
		}
		if uidA > 0 || uidB > 0 {
			*storeSyncs = append(*storeSyncs, rtaStoreSyncJob{uidA: uidA, uidB: uidB, roomID: room.roomID, status: rtaPhaseMain})
		}
	}
}

func (c *RTACoordinator) queueRoomPushAllLocked(room *liveRTARoom, h *RTAHandler, pushes *[]rtaPendingPush) {
	body := c.buildRoomPushLocked(room, h)
	if len(body) == 0 {
		return
	}
	for _, s := range room.sides {
		if s != nil && !s.isBot && s.uid > 0 {
			*pushes = append(*pushes, rtaPendingPush{
				uid:   s.uid,
				cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush),
				body:  body,
			})
		}
	}
}

func (h *RTAHandler) autoPreBansForPlayer(uid int32, systemBans []int32, count int) []int32 {
	if uid <= 0 {
		return nil
	}
	out := make([]int32, 0, count)
	if rta, _ := h.rtaSnapshot(uid); rta != nil {
		for _, id := range rta.RecentBan {
			if len(out) >= count {
				return out
			}
			if id > 0 && !rtaIntsHas(systemBans, id) && !rtaIntsHas(out, id) {
				out = append(out, id)
			}
		}
	}
	for _, p := range h.rtaShadowPool(uid) {
		if len(out) >= count {
			return out
		}
		if p.TableID > 0 && !rtaIntsHas(systemBans, p.TableID) && !rtaIntsHas(out, p.TableID) {
			out = append(out, p.TableID)
		}
	}
	return out
}

func (h *RTAHandler) autoNextPickForSideLocked(room *liveRTARoom, s *liveRTASide) (model.RTAPick, bool) {
	if s == nil || s.isBot || s.uid <= 0 {
		return model.RTAPick{}, false
	}
	ags := h.store.SnapshotPlayerArmorGirls(s.uid)
	sort.SliceStable(ags, func(i, j int) bool {
		if ags[i].Star != ags[j].Star {
			return ags[i].Star > ags[j].Star
		}
		return ags[i].GUID < ags[j].GUID
	})
	for _, ag := range ags {
		if ag == nil || rtaPickHas(s.picks, ag.GUID) {
			continue
		}
		if h.isTableBannedInRoomLocked(room, ag.TableID) {
			continue
		}
		return h.rtaPickFromModel(s.uid, ag), true
	}
	return model.RTAPick{}, false
}

func autoBattleOrderForPicks(picks []model.RTAPick) []int32 {
	out := make([]int32, 0, 4)
	for _, p := range picks {
		if p.IsBan {
			continue
		}
		out = append(out, p.ID)
		if len(out) >= 4 {
			break
		}
	}
	return out
}

// ---- 6001 / 6004 / 6013 / 6015 / 6017 / 6019 / 6008 双人战斗协同 ----

func (h *RTAHandler) squadSourceForSide(side *liveRTASide) game.SquadDataSource {
	if side == nil {
		return nil
	}
	if side.isBot {
		if side.botSrc == nil {
			side.botSrc = rtaBotBuildSquadSource(side.botProfile, side.picks)
		}
		return side.botSrc
	}
	return h.store.SnapshotSquadDataSource()
}

func (h *RTAHandler) sideNameAndLevel(side *liveRTASide, fallbackName string) (string, int32) {
	if side == nil {
		return fallbackName, 60
	}
	if side.isBot {
		if side.botProfile != nil {
			name := side.botProfile.Name
			if name == "" {
				name = fallbackName
			}
			lv := side.botProfile.Level
			if lv <= 0 {
				lv = 60
			}
			return name, lv
		}
		return fallbackName, 60
	}
	if side.uid > 0 {
		var name string
		var lv int32
		if h.store.WithPlayerRLocked(side.uid, func(p *model.Player) {
			name = p.Name
			lv = p.Level
		}) {
			if lv <= 0 {
				lv = 60
			}
			return name, lv
		}
	}
	return fallbackName, 60
}

func isBotCurrentActorLocked(room *liveRTARoom) bool {
	if room == nil || room.battle == nil || room.battle.engine == nil || !room.hasBot() {
		return false
	}
	actor := room.battle.engine.CurrentActor
	if actor == nil || actor.IsDead {
		return false
	}
	botIdx := room.botSideIndex()
	if botIdx == 0 {
		return string(actor.Side) == room.battle.internalSideA
	}
	if botIdx == 1 {
		return string(actor.Side) == string(combat.SideEnemy)
	}
	return false
}

// LiveHandleEnterSection 处理 6001 EnterSection(sectionId=0) 进入已匹配并锁阵的 RTA 战场。
func (h *RTAHandler) LiveHandleEnterSection(uid int32, flag int32) ([]byte, bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, false
	}
	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || room.status < rtaPhaseStart || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return nil, false
	}
	mine, other := room.findSide(uid)
	if mine == nil {
		c.mu.Unlock()
		return nil, false
	}
	mine.disconnectedAt = 0
	rtaMarkLiveBattleUID(uid, c)
	picks := append([]model.RTAPick(nil), mine.picks...)
	order := append([]int32(nil), mine.battleOrder...)
	wireSide := mine.wireSide

	var oppUID int32
	var oppPicks []model.RTAPick
	var oppOrder []int32
	var oppWireSide string
	var oppSrc game.SquadDataSource
	if other != nil && (other.uid > 0 || other.isBot) {
		oppUID = other.uid
		oppPicks = append([]model.RTAPick(nil), other.picks...)
		oppOrder = append([]int32(nil), other.battleOrder...)
		oppWireSide = other.wireSide
		oppSrc = h.squadSourceForSide(other)
	}
	battleID := room.battleID
	inBattle := room.battle != nil && room.battle.engine != nil
	c.mu.Unlock()

	if len(order) == 0 {
		order = autoBattleOrderForPicks(picks)
	}
	_, squadPb, err := game.BuildRTASquadSnapshotAndPb(h.store.SnapshotSquadDataSource(), uid, picks, order)
	if err != nil || squadPb == nil {
		log.Printf("[RTA] 6001 EnterSection 编队构造失败 uid=%d err=%v", uid, err)
		return nil, false
	}
	squadPb.SupportType = proto.Int32(0)
	squadPb.SupportEnergy = proto.Int32(0)
	rewriteSquadSide(squadPb, wireSide)

	// MapPreLoadControl.Pre 按 6001.info.squad.armorGirls 预加载所有 Spine/技能/音效，
	// MapDataManager.InitCombatTeamInfo 按 ag.side 过滤己方上场单位；
	// 必须一并下发对手 4 名战姬（带对手 wireSide），否则 BattleBorn 生成右方敌人时 Spine 未预加载崩溃。
	var oppSquadPb *pb.BattleSquad
	if oppSrc != nil && oppUID != 0 && len(oppPicks) > 0 {
		if len(oppOrder) == 0 {
			oppOrder = autoBattleOrderForPicks(oppPicks)
		}
		var oppErr error
		_, oppSquadPb, oppErr = game.BuildRTASquadSnapshotAndPb(oppSrc, oppUID, oppPicks, oppOrder)
		if oppErr != nil || oppSquadPb == nil {
			log.Printf("[RTA] 6001 EnterSection 对手编队构造失败 uid=%d oppUID=%d err=%v", uid, oppUID, oppErr)
			oppSquadPb = nil
		} else {
			rewriteSquadSide(oppSquadPb, oppWireSide)
		}
	}

	// 若断线重连时已在对局中，用引擎最新 HP/CP/CD 覆写 BattleSquad.Ag，避免 UI 加载血条与 6014 不同步
	c.mu.Lock()
	roomNow := c.rooms[c.uidToRoom[uid]]
	if roomNow != nil && roomNow.battle != nil && roomNow.battle.engine != nil {
		b := roomNow.battle
		syncSquadWithLiveEngine(b.engine, squadPb, uid == roomNow.sides[0].uid)
		if oppSquadPb != nil {
			syncSquadWithLiveEngine(b.engine, oppSquadPb, oppUID == roomNow.sides[0].uid)
		}
		if b.roundStartSent {
			idx := 0
			if roomNow.sides[1] != nil && roomNow.sides[1].uid == uid {
				idx = 1
			}
			setReconnectRoundSync(b, idx, true) // 保留 b.roundStartSent，仅标记重连侧需在 6015 时补推当前 6016
		}
	}
	c.mu.Unlock()

	if oppSquadPb != nil && len(oppSquadPb.GetArmorGirls()) > 0 {
		// 对手在前、己方在后，确保客户端不带 side 过滤的全局表（如 MapUIDataManager.InitAGDataListSkill）保留己方映射
		combined := make([]*pb.BattleArmorGirl, 0, len(oppSquadPb.GetArmorGirls())+len(squadPb.GetArmorGirls()))
		combined = append(combined, oppSquadPb.GetArmorGirls()...)
		combined = append(combined, squadPb.GetArmorGirls()...)
		squadPb.ArmorGirls = combined
	}

	rsp := &pb.EnterSection_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		Flag:      proto.Int32(flag),
		HasMap:    proto.Bool(false),
		Info: &pb.BattleSectionInfo{
			SectionId: proto.Int32(0),
			CurXy:     proto.Int32(0),
			Power:     proto.Int32(0),
			Squad:     squadPb,
			AgExp:     proto.Int32(0),
			Wawe:      proto.Int32(0),
			AllWawe:   proto.Int32(1),
			Type:      proto.Int32(18), // EnumBattle.Rta = 18
			Auto:      proto.Bool(false),
			Config:    &pb.AutoConfig{BossFilter: proto.Int32(0), BossOnly: proto.Int32(0)},
			BattleId:  proto.String(strconv.Itoa(int(battleID))),
			InBattle:  proto.Bool(inBattle),
		},
	}
	out, mErr := proto.Marshal(rsp)
	if mErr != nil {
		return nil, false
	}
	return out, true
}

func rewriteSquadSide(sq *pb.BattleSquad, side string) {
	if sq == nil || side == "" {
		return
	}
	for _, bag := range sq.GetArmorGirls() {
		if bag == nil || bag.Ag == nil {
			continue
		}
		bag.Ag.Side = proto.String(side)
		for _, sk := range bag.Ag.GetSkilllist() {
			if sk != nil {
				sk.Side = proto.String(side)
			}
		}
		if bag.Ag.Showbufflist != nil {
			bag.Ag.Showbufflist.Side = proto.String(side)
		}
	}
}

func syncSquadWithLiveEngine(e *combat.CombatEngine, sq *pb.BattleSquad, isFirstSide bool) {
	if e == nil || sq == nil {
		return
	}
	for _, bag := range sq.GetArmorGirls() {
		if bag == nil || bag.Ag == nil {
			continue
		}
		snap, isDead, ok := e.LiveUnitSyncSnapshot(isFirstSide, bag.GetPosition())
		if !ok || snap == nil {
			continue
		}
		targetSide := bag.Ag.GetSide()
		bag.Ag.Hp = proto.Int32(snap.GetHp())
		bag.Ag.Maxhp = proto.Int32(snap.GetMaxhp())
		bag.Ag.Cp = proto.Int32(snap.GetCp())
		bag.Ag.Shield = proto.Int32(snap.GetShield())
		bag.Ag.Showid = proto.Int32(snap.GetShowid())
		bag.Ag.Weary = proto.Int32(snap.GetWeary())
		bag.Ag.Life = proto.Int32(snap.GetLife())
		if len(snap.GetSkilllist()) > 0 {
			for _, sk := range snap.GetSkilllist() {
				if sk != nil && targetSide != "" {
					sk.Side = proto.String(targetSide)
				}
			}
			bag.Ag.Skilllist = snap.GetSkilllist()
		}
		if snap.Showbufflist != nil {
			if targetSide != "" {
				snap.Showbufflist.Side = proto.String(targetSide)
			}
			bag.Ag.Showbufflist = snap.Showbufflist
		}
		bag.IsDied = proto.Bool(isDead)
	}
}

// LiveHandleFightStart 处理 6004 FightStart。
func (h *RTAHandler) LiveHandleFightStart(uid int32, flag int32) ([]byte, bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, false
	}
	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	if room == nil || room.status < rtaPhaseStart || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return nil, false
	}
	battleID := strconv.Itoa(int(room.battleID))
	c.mu.Unlock()
	rsp := &pb.FightStart_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		Flag:      proto.Int32(flag),
		BattleId:  proto.String(battleID),
	}
	b, err := proto.Marshal(rsp)
	if err != nil {
		log.Printf("[RTA] 6004 FightStart_S2C marshal failed uid=%d: %v", uid, err)
		return nil, false
	}
	return b, true
}

// LiveHandleBattleStart 处理 6013 BattleStart：创建共享 CombatEngine 并向己方推差异化 6014。
func (h *RTAHandler) LiveHandleBattleStart(uid int32) (rsp []byte, pushBytes []byte, ok bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, nil, false
	}
	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	if room == nil || room.status < rtaPhaseStart || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return nil, nil, false
	}
	s0, s1 := room.sides[0], room.sides[1]
	if s0 == nil || s1 == nil {
		c.mu.Unlock()
		return nil, nil, false
	}
	battleID := room.battleID
	rtaMarkLiveBattleUID(uid, c)
	needCreate := room.battle == nil || room.battle.engine == nil
	var s0Picks, s1Picks []model.RTAPick
	var s0Order, s1Order []int32
	var s0Src, s1Src game.SquadDataSource
	if needCreate {
		s0Picks = append([]model.RTAPick(nil), s0.picks...)
		s1Picks = append([]model.RTAPick(nil), s1.picks...)
		s0Order = append([]int32(nil), s0.battleOrder...)
		s1Order = append([]int32(nil), s1.battleOrder...)
		if len(s0Order) == 0 {
			s0Order = autoBattleOrderForPicks(s0Picks)
		}
		if len(s1Order) == 0 {
			s1Order = autoBattleOrderForPicks(s1Picks)
		}
		s0Src = h.squadSourceForSide(s0)
		s1Src = h.squadSourceForSide(s1)
	}
	c.mu.Unlock()

	var createdEngine *combat.CombatEngine
	if needCreate {
		snapA, errA := game.BuildRTASquadInput(s0Src, s0.uid, s0Picks, s0Order)
		snapB, errB := game.BuildRTASquadInput(s1Src, s1.uid, s1Picks, s1Order)
		if errA != nil || errB != nil || snapA == nil || snapB == nil {
			log.Printf("[RTA] 6013 创建引擎失败 room=%d errA=%v errB=%v", room.roomID, errA, errB)
			return nil, nil, false
		}
		sessionID := fmt.Sprintf("rta-2p-%d", room.roomID)
		createdEngine = combat.NewRTALiveCombatEngine(sessionID, battleID, s0.uid, snapA, snapB)
		if createdEngine == nil {
			return nil, nil, false
		}
		if s1.uid > 0 {
			createdEngine.PeerUID = s1.uid
		}
	}

	nowSec := time.Now().Unix()
	c.mu.Lock()
	room = c.rooms[c.uidToRoom[uid]]
	if room == nil || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return nil, nil, false
	}
	if room.battle == nil {
		if createdEngine == nil {
			c.mu.Unlock()
			return nil, nil, false
		}
		room.battle = &liveRTABattleState{
			engine:        createdEngine,
			internalSideA: createdEngine.PlayerSideString(),
			wireSideA:     s0.wireSide,
			wireSideB:     s1.wireSide,
			loaded:        [2]bool{s0.isBot, s1.isBot},
			loadDeadline:  nowSec + int64(rtaSettingInt("battleLoadingTime", rtaBattleLoadTimeoutS)),
		}
		log.Printf("[RTA] battle_bind room=%d sid=%s battleId=%d uidA=%d(bot=%v,wire=%s) uidB=%d(bot=%v,wire=%s)",
			room.roomID, createdEngine.SessionID, battleID, s0.uid, s0.isBot, s0.wireSide, s1.uid, s1.isBot, s1.wireSide)
	}
	b := room.battle
	if uid == s0.uid {
		b.loaded[0] = true
	} else if uid == s1.uid {
		b.loaded[1] = true
	}
	push := h.buildProjectedBattleStartPushLocked(room, uid)
	var pushErr error
	pushBytes, pushErr = proto.Marshal(push)
	c.mu.Unlock()
	if pushErr != nil {
		log.Printf("[RTA] 6014 BattleStartPush marshal failed uid=%d: %v", uid, pushErr)
		return nil, nil, false
	}

	rspObj := &pb.BattleStart_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
	}
	var rspErr error
	rsp, rspErr = proto.Marshal(rspObj)
	if rspErr != nil {
		log.Printf("[RTA] 6013 BattleStart_S2C marshal failed uid=%d: %v", uid, rspErr)
		return nil, nil, false
	}
	return rsp, pushBytes, true
}

// LiveHandleRoundStart 处理 6015 RoundStart：双方均就绪后统一推进时间轴并广播 6016。
func (h *RTAHandler) LiveHandleRoundStart(uid int32, round int32) ([]byte, bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, false
	}
	now := time.Now()
	nowSec := now.Unix()
	var pushes []rtaPendingPush

	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	if room == nil || room.battle == nil || room.battle.settled || room.battle.engine == nil {
		c.mu.Unlock()
		return nil, false
	}
	b := room.battle
	idx := 0
	if room.sides[1] != nil && room.sides[1].uid == uid {
		idx = 1
	}
	if room.sides[idx] != nil {
		room.sides[idx].disconnectedAt = 0
	}
	consumeReconnectRoundSync(b, idx)
	if b.roundStartSent {
		// 重连/重复 6015：仅补给当前请求的玩家重推当前轮 6016（不再推进时间轴，不重置 roundReady/skillCastThisAct）
		push := c.buildProjectedRoundStartPush(room, b)
		if raw, err := proto.Marshal(push); err == nil {
			pushes = append(pushes, rtaPendingPush{uid: uid, cmdID: int32(pb.Cmd_RoundStartPush), body: raw})
		}
		// 若重连回来正值 Bot 未出招回合，刷新出招延迟确保客户端解完 RTABlocker 后收到 6018
		if room.hasBot() && !b.skillCastThisAct && !b.awaitingRoundEnd && isBotCurrentActorLocked(room) {
			b.botActAtMs = now.UnixMilli() + c.nextBotTurnDelayMsLocked(b)
		}
	} else {
		if b.roundReadyRound != b.engine.Round {
			room.resetRoundReadyLocked(b.engine.Round)
		}
		b.roundReady[idx] = true
		if b.roundReady[0] && b.roundReady[1] && b.loaded[0] && b.loaded[1] {
			c.dispatchRoundStartLocked(room, now, &pushes)
		} else {
			// 等待另一方加载完或发 6015，最长等 rtaBarrierTimeoutS
			room.phaseDeadline = nowSec + rtaBarrierTimeoutS
		}
	}
	c.mu.Unlock()

	c.emit(pushes)
	rspBytes, err := proto.Marshal(&pb.RoundStart_S2C{ErrorCode: proto.Int32(int32(pb.Err_Success))})
	if err != nil {
		log.Printf("[RTA] 6015 RoundStart_S2C marshal failed uid=%d: %v", uid, err)
		return nil, false
	}
	return rspBytes, true
}

func (c *RTACoordinator) dispatchRoundStartLocked(room *liveRTARoom, now time.Time, pushes *[]rtaPendingPush) {
	b := room.battle
	if b == nil || b.engine == nil || b.roundStartSent {
		return
	}
	nowSec := now.Unix()
	nowMs := now.UnixMilli()
	b.engine.AdvanceTimeline()
	b.engine.RefreshSkillListPb()
	b.roundStartSent = true
	b.skillCastThisAct = false
	b.awaitingRoundEnd = false
	room.resetRoundEndedLocked(b.engine.Round)
	b.currentActSeq++
	b.botActAtMs = 0

	push := c.buildProjectedRoundStartPush(room, b)
	if push.GetCombatActionDataBag().GetSkipround() != 0 || push.GetCombatActionDataBag().GetHasresult() {
		// 被控跳过或开局已决胜负：客户端跳过 6017 直接发 6019
		b.awaitingRoundEnd = true
		b.turnDeadline = 0
	} else {
		b.turnDeadline = nowSec + int64(rtaTurnTimeoutS)
		if isBotCurrentActorLocked(room) {
			b.botActAtMs = nowMs + c.nextBotTurnDelayMsLocked(b)
		}
	}
	if raw, err := proto.Marshal(push); err == nil {
		for _, s := range room.sides {
			if s != nil && !s.isBot && s.uid > 0 {
				*pushes = append(*pushes, rtaPendingPush{
					uid:   s.uid,
					cmdID: int32(pb.Cmd_RoundStartPush),
					body:  raw,
				})
			}
		}
	}
	rtaConsumeBuffWire(b.engine)
}

// rtaConsumeBuffWire 在 6016/6018 完成全员构包并排队广播后，消费本轮累积的 pendingEffects 并复位 buffisnew，
// 与 PVE tcpConsumeBuffWire（server/network/tcp_battle_runtime.go:662-670）保持同口径；
// 绝不在 6014（双端独立拉取）或 6015 重连补推分支调用，避免双人 RTA 中先发一方吞掉另一方的增量表现。
func rtaConsumeBuffWire(e *combat.CombatEngine) {
	if e == nil {
		return
	}
	e.ConsumePendingBuffEffects()
	e.ClearBuffNewFlags()
}

func (c *RTACoordinator) buildProjectedRoundStartPush(room *liveRTARoom, b *liveRTABattleState) *pb.RoundStart_S2C_Push {
	push := b.engine.BuildRoundStartPush()
	if push != nil {
		deadline := int32(time.Now().Unix()) + rtaTurnTimeoutS
		if b.turnDeadline > 0 {
			deadline = int32(b.turnDeadline)
		}
		push.Timeout = proto.Int32(deadline)
		if push.CombatActionDataBag != nil {
			rewriteActionBagSides(push.CombatActionDataBag, b.internalSideA, b.wireSideA, b.wireSideB)
		}
	}
	return push
}

// LiveHandleRoundSkill 处理 6017 RoundSkill：校验行动归属后在共享引擎执行并广播 6018 给双方。
func (h *RTAHandler) LiveHandleRoundSkill(uid int32, agID, selectIdx, useIdx, round int32) (rsp []byte, selfPush []byte, ok bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, nil, false
	}
	var oppPushes []rtaPendingPush

	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	if room == nil || room.battle == nil || room.battle.settled || room.battle.engine == nil {
		c.mu.Unlock()
		return nil, nil, false
	}
	b := room.battle
	_, other := room.findSide(uid)
	if other == nil {
		c.mu.Unlock()
		return nil, nil, false
	}

	// 校验轮次与当前行动者归属
	if !b.roundStartSent || b.skillCastThisAct || b.awaitingRoundEnd || b.botActInFlight {
		empty := b.engine.BuildEmptyRoundSkillPush()
		if empty != nil && empty.CombatRoundDataBag != nil {
			rewriteRoundBagSides(empty.CombatRoundDataBag, b.internalSideA, b.wireSideA, b.wireSideB)
		}
		eb, ebErr := proto.Marshal(empty)
		c.mu.Unlock()
		if ebErr != nil {
			log.Printf("[RTA] 6018 empty RoundSkillPush marshal failed uid=%d: %v", uid, ebErr)
			eb = nil
		}
		rb, rbErr := proto.Marshal(&pb.RoundSkill_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError))})
		if rbErr != nil {
			log.Printf("[RTA] 6017 RoundSkill_S2C marshal failed uid=%d: %v", uid, rbErr)
			return nil, eb, false
		}
		return rb, eb, true
	}

	var res *combat.SkillExecutionResult
	expectedSide := b.internalSideA
	if room.sides[1] != nil && room.sides[1].uid == uid {
		expectedSide = string(combat.SideEnemy)
	}
	b.engine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
		actor := b.engine.CurrentActor
		actorRef, resolved := rt.LiveActorRefLocked(actor)
		if !resolved || actor == nil || actor.IsDead || string(actor.Side) != expectedSide || actor.ID != agID {
			res = &combat.SkillExecutionResult{ErrorCode: int32(pb.Err_ParamError)}
			return
		}
		castKey := fmt.Sprintf("rta:room%d:act%d:%s", room.roomID, b.currentActSeq, rt.ActionCastKeyForActorLocked(actorRef))
		res = b.engine.SkillFWExecuteCastWithFallbackLocked(rt, castKey, agID, actorRef, useIdx, selectIdx)
	})

	errCode := int32(pb.Err_Success)
	var skillPush *pb.RoundSkill_S2C_Push
	if res != nil && res.ErrorCode != 0 {
		errCode = res.ErrorCode
		skillPush = b.engine.BuildEmptyRoundSkillPush()
		if skillPush != nil && skillPush.CombatRoundDataBag != nil {
			rewriteRoundBagSides(skillPush.CombatRoundDataBag, b.internalSideA, b.wireSideA, b.wireSideB)
		}
		sb, sbErr := proto.Marshal(skillPush)
		c.mu.Unlock()
		if sbErr != nil {
			log.Printf("[RTA] 6018 reject RoundSkillPush marshal failed uid=%d errCode=%d: %v", uid, errCode, sbErr)
			sb = nil
		}
		rb, rbErr := proto.Marshal(&pb.RoundSkill_S2C{ErrorCode: proto.Int32(errCode)})
		if rbErr != nil {
			log.Printf("[RTA] 6017 reject RoundSkill_S2C marshal failed uid=%d errCode=%d: %v", uid, errCode, rbErr)
			return nil, sb, false
		}
		return rb, sb, true
	}

	b.skillCastThisAct = true
	b.awaitingRoundEnd = true
	b.turnDeadline = 0
	b.botActAtMs = 0
	room.resetRoundEndedLocked(b.engine.Round)
	b.roundEndDeadline = 0

	skillPush = b.engine.BuildRoundSkillPush()
	if skillPush != nil && skillPush.CombatRoundDataBag != nil {
		if b.engine.IsAllEnemiesDead() || b.engine.IsAllPlayersDead() {
			skillPush.CombatRoundDataBag.Hasresult = proto.Bool(true)
		}
		rewriteRoundBagSides(skillPush.CombatRoundDataBag, b.internalSideA, b.wireSideA, b.wireSideB)
	}
	var selfPushErr error
	selfPush, selfPushErr = proto.Marshal(skillPush)
	if selfPushErr != nil {
		log.Printf("[RTA] 6018 RoundSkillPush marshal failed uid=%d: %v", uid, selfPushErr)
		selfPush = nil
	}
	if len(selfPush) > 0 && !other.isBot && other.uid > 0 {
		oppPushes = append(oppPushes, rtaPendingPush{
			uid:   other.uid,
			cmdID: int32(pb.Cmd_RoundSkillPush),
			body:  selfPush,
		})
	}
	rtaConsumeBuffWire(b.engine)
	c.mu.Unlock()

	c.emit(oppPushes)
	rb, rbErr := proto.Marshal(&pb.RoundSkill_S2C{ErrorCode: proto.Int32(errCode)})
	if rbErr != nil {
		log.Printf("[RTA] 6017 RoundSkill_S2C marshal failed uid=%d errCode=%d: %v", uid, errCode, rbErr)
		return nil, selfPush, len(selfPush) > 0
	}
	return rb, selfPush, true
}

// commitBotTurnDecisionLocked 在持有 c.mu 时提交已在锁外计算完成的 Bot 战术决策（含认输、技能执行与 6018 广播）；
// 若命中必败/超长僵局认输条件则返回 true，交由外层 tick 在锁外推送 300015(win=1, isSurrender=true)。
func (c *RTACoordinator) commitBotTurnDecisionLocked(
	room *liveRTARoom,
	opts combat.RTABotAIOptions,
	dec combat.RTABotTurnDecision,
	nowSec int64,
	pushes *[]rtaPendingPush,
) bool {
	b := room.battle
	if b == nil || b.engine == nil || b.skillCastThisAct || b.awaitingRoundEnd {
		return false
	}
	botSide, humanSide := room.findBotAndHuman()
	b.botTurnCount++

	// 仅在双方加载完毕且已下发 6016（客户端已解除 RTABlocker）后的 Bot 自身回合评估认输，
	// 严格遵守客户端 CDN v106067 300015(win=1, isSurrender=true) 安全契约（不发 6018/6008_S2C）。
	if dec.ShouldSurrender && c.botSurrenderEnabled && b.loaded[0] && b.loaded[1] && humanSide != nil && humanSide.uid > 0 {
		b.skillCastThisAct = true
		b.awaitingRoundEnd = true
		b.turnDeadline = 0
		b.botActAtMs = 0
		log.Printf("[RTA-BOT] room=%d sid=%s round=%d botTurns=%d 触发必败/僵局安全认输 -> human=%d",
			room.roomID, b.engine.SessionID, b.engine.Round, b.botTurnCount, humanSide.uid)
		return true
	}

	tactLevel := opts.TacticalLevel
	apexMode := opts.ApexMode
	var humanAliveBefore int
	if c.humanLikePacing && b.botEmoteCount < 2 {
		humanUnitSide := combat.SideEnemy
		if room.botSideIndex() == 1 {
			humanUnitSide = combat.UnitSide(b.internalSideA)
		}
		humanAliveBefore = countSideAlive(b.engine, humanUnitSide)
	}

	var res *combat.SkillExecutionResult
	b.engine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
		key := fmt.Sprintf("rta-bot:room%d:act%d", room.roomID, b.currentActSeq)
		res = b.engine.ExecuteRTABotChosenActionLocked(rt, key, dec, opts)
	})
	b.skillCastThisAct = true
	b.awaitingRoundEnd = true
	b.turnDeadline = 0
	b.botActAtMs = 0
	room.resetRoundEndedLocked(b.engine.Round)
	b.roundEndDeadline = 0 // 单人 Bot 局等待人类客户端正常播完动画上行 6019

	var skillPush *pb.RoundSkill_S2C_Push
	var errCode int32
	if res != nil {
		errCode = res.ErrorCode
	}
	var actorID, skillOv int32
	if cur := b.engine.CurrentActor; cur != nil {
		actorID = cur.ID
	}
	if res != nil {
		skillOv = res.SkillOvID
	}
	var humanUID int32
	if humanSide != nil {
		humanUID = humanSide.uid
	}
	log.Printf("[RTA-BOT] room=%d uid=%d sid=%s round=%d actSeq=%d lvl=%d apex=%v actor=%d ov=%d err=%d",
		room.roomID, humanUID, b.engine.SessionID, b.engine.Round, b.currentActSeq, tactLevel, apexMode, actorID, skillOv, errCode)
	builtSkillPush := false
	if res != nil && res.ErrorCode != 0 {
		skillPush = b.engine.BuildEmptyRoundSkillPush()
	} else {
		skillPush = b.engine.BuildRoundSkillPush()
		builtSkillPush = true
	}
	hasResult := b.engine.IsAllEnemiesDead() || b.engine.IsAllPlayersDead()
	if skillPush != nil && skillPush.CombatRoundDataBag != nil {
		if hasResult {
			skillPush.CombatRoundDataBag.Hasresult = proto.Bool(true)
		}
		rewriteRoundBagSides(skillPush.CombatRoundDataBag, b.internalSideA, b.wireSideA, b.wireSideB)
	}
	if raw, err := proto.Marshal(skillPush); err == nil {
		for _, s := range room.sides {
			if s != nil && !s.isBot && s.uid > 0 {
				*pushes = append(*pushes, rtaPendingPush{
					uid:   s.uid,
					cmdID: int32(pb.Cmd_RoundSkillPush),
					body:  raw,
				})
			}
		}
	}
	if builtSkillPush {
		rtaConsumeBuffWire(b.engine)
	}
	// 拟人模式下适度发战中表情（开局问候或击杀回应，单局最多 2 条，决胜帧绝不发）
	if c.humanLikePacing && !hasResult && botSide != nil && humanSide != nil && humanSide.uid > 0 && b.botEmoteCount < 2 {
		var emoji string
		if b.botTurnCount == 1 && (room.roomID&3) == 0 {
			emoji = "rta_emoji_1001"
		} else if humanAliveBefore > 0 {
			humanUnitSide := combat.SideEnemy
			if room.botSideIndex() == 1 {
				humanUnitSide = combat.UnitSide(b.internalSideA)
			}
			if countSideAlive(b.engine, humanUnitSide) < humanAliveBefore && (b.currentActSeq&1) == 0 {
				emoji = "rta_emoji_1007"
			}
		}
		if emoji != "" {
			b.botEmoteCount++
			*pushes = append(*pushes, rtaPendingPush{
				uid:   humanSide.uid,
				cmdID: int32(pb.CmdEnum_CmdEnum_RTAExpression),
				body:  pb.BuildRTAExpressionS2C(emoji, botSide.wireSide),
			})
		}
	}
	return false
}

func countSideAlive(e *combat.CombatEngine, side combat.UnitSide) int {
	if e == nil {
		return 0
	}
	team := e.Players
	if side == combat.SideEnemy {
		team = e.Enemies
	}
	n := 0
	for _, f := range team {
		if f != nil && !f.IsDead {
			n++
		}
	}
	return n
}

func (c *RTACoordinator) autoActTurnTimeoutLocked(room *liveRTARoom, nowSec int64, pushes *[]rtaPendingPush) {
	b := room.battle
	if b == nil || b.engine == nil || b.skillCastThisAct || b.awaitingRoundEnd {
		return
	}
	var res *combat.SkillExecutionResult
	b.engine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
		key := fmt.Sprintf("rta-timeout:room%d:act%d", room.roomID, b.currentActSeq)
		// 15s 超时托管升级为轻量级战术 AI（Veteran + 公平视野，异常自动回落 RTAAutoActLocked），
		// 避免超时托管把大招砸进无敌/闪避或在高阶狂暴空放 0 治疗技能。
		res = b.engine.RTABotActWithOptionsLocked(rt, key, combat.RTABotAIOptions{
			UseTacticalLevel: true,
			TacticalLevel:    combat.RTATacticalLevelVeteran,
			FairBeliefMode:   true,
		})
	})
	b.skillCastThisAct = true
	b.awaitingRoundEnd = true
	b.turnDeadline = 0
	b.botActAtMs = 0
	room.resetRoundEndedLocked(b.engine.Round)
	if room.hasBot() {
		b.roundEndDeadline = 0
	} else {
		b.roundEndDeadline = nowSec + rtaBarrierTimeoutS
	}

	var skillPush *pb.RoundSkill_S2C_Push
	var errCode int32
	if res != nil {
		errCode = res.ErrorCode
	}
	var actorID, skillOv int32
	if cur := b.engine.CurrentActor; cur != nil {
		actorID = cur.ID
	}
	if res != nil {
		skillOv = res.SkillOvID
	}
	var uidA, uidB int32
	if room.sides[0] != nil {
		uidA = room.sides[0].uid
	}
	if room.sides[1] != nil {
		uidB = room.sides[1].uid
	}
	log.Printf("[RTA] auto_timeout room=%d uidA=%d uidB=%d sid=%s round=%d actSeq=%d actor=%d ov=%d err=%d",
		room.roomID, uidA, uidB, b.engine.SessionID, b.engine.Round, b.currentActSeq, actorID, skillOv, errCode)
	builtSkillPush := false
	if res != nil && res.ErrorCode != 0 {
		skillPush = b.engine.BuildEmptyRoundSkillPush()
	} else {
		skillPush = b.engine.BuildRoundSkillPush()
		builtSkillPush = true
	}
	if skillPush != nil && skillPush.CombatRoundDataBag != nil {
		if b.engine.IsAllEnemiesDead() || b.engine.IsAllPlayersDead() {
			skillPush.CombatRoundDataBag.Hasresult = proto.Bool(true)
		}
		rewriteRoundBagSides(skillPush.CombatRoundDataBag, b.internalSideA, b.wireSideA, b.wireSideB)
	}
	if raw, err := proto.Marshal(skillPush); err == nil {
		for _, s := range room.sides {
			if s != nil && !s.isBot && s.uid > 0 {
				*pushes = append(*pushes, rtaPendingPush{
					uid:   s.uid,
					cmdID: int32(pb.Cmd_RoundSkillPush),
					body:  raw,
				})
			}
		}
	}
	if builtSkillPush {
		rtaConsumeBuffWire(b.engine)
	}
}

// LiveHandleRoundEnd 处理 6019 RoundEnd：立即回 ACK，并按双端同步屏障结算本行动后广播 6020 / 终局 300015。
func (h *RTAHandler) LiveHandleRoundEnd(uid int32, round int32) ([]byte, bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, false
	}
	nowSec := time.Now().Unix()
	var pushes []rtaPendingPush
	var settleWinner int32
	var shouldSettle bool
	var roomRef *liveRTARoom

	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	if room == nil || room.battle == nil || room.battle.engine == nil {
		c.mu.Unlock()
		return nil, false
	}
	b := room.battle
	if b.settled {
		c.mu.Unlock()
		ack, err := proto.Marshal(&pb.RoundEnd_S2C{ErrorCode: proto.Int32(int32(pb.Err_Success))})
		if err != nil {
			log.Printf("[RTA] 6019 settled RoundEnd_S2C marshal failed uid=%d: %v", uid, err)
			return nil, false
		}
		return ack, true
	}
	idx := 0
	if room.sides[1] != nil && room.sides[1].uid == uid {
		idx = 1
	}
	if round != b.engine.Round || !b.awaitingRoundEnd {
		// A retry for the just-completed nonterminal round may have missed
		// 6020. Never count it against the next barrier or advance either side
		// for a future or premature request.
		replay := round > 0 && round == b.engine.Round-1
		c.mu.Unlock()
		if replay {
			if raw, err := proto.Marshal(&pb.RoundEnd_S2C_Push{Round: proto.Int32(round), HasResult: proto.Bool(false)}); err == nil {
				c.emit([]rtaPendingPush{{uid: uid, cmdID: int32(pb.Cmd_RoundEndPush), body: raw}})
			} else {
				log.Printf("[RTA] 6020 retry marshal failed uid=%d: %v", uid, err)
			}
		}
		ack, err := proto.Marshal(&pb.RoundEnd_S2C{ErrorCode: proto.Int32(int32(pb.Err_Success))})
		return ack, err == nil
	}

	b.roundEnded[idx] = true
	if b.roundEnded[0] && b.roundEnded[1] {
		if winSide, over := c.finalizeRoundEndLocked(room, round, &pushes); over {
			shouldSettle = true
			roomRef = room
			settleWinner = room.sides[winSide].uid
		}
	} else if b.roundEndDeadline == 0 {
		b.roundEndDeadline = nowSec + rtaBarrierTimeoutS
	}
	c.mu.Unlock()

	c.emit(pushes)
	if shouldSettle && roomRef != nil {
		h.settleLiveRoom(roomRef, settleWinner, false)
	}
	ack, err := proto.Marshal(&pb.RoundEnd_S2C{ErrorCode: proto.Int32(int32(pb.Err_Success))})
	if err != nil {
		log.Printf("[RTA] 6019 RoundEnd_S2C marshal failed uid=%d: %v", uid, err)
		return nil, false
	}
	return ack, true
}

func (c *RTACoordinator) finalizeRoundEndLocked(room *liveRTARoom, clientRound int32, pushes *[]rtaPendingPush) (winSideIdx int, gameOver bool) {
	b := room.battle
	if b == nil || b.engine == nil || !b.awaitingRoundEnd {
		return 0, false
	}
	b.awaitingRoundEnd = false
	b.roundEndDeadline = 0
	b.roundStartSent = false
	b.botActAtMs = 0
	room.resetRoundReadyLocked(b.engine.Round)
	clearReconnectRoundSync(b)

	if actor := b.engine.CurrentActor; actor != nil {
		b.engine.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
			key := fmt.Sprintf("rta-end:room%d:act%d:%s", room.roomID, b.currentActSeq, rt.RoundEndKeyLocked(actor))
			rt.RunActorRoundEndLocked(key, actor)
		})
	}

	enemiesDead := b.engine.IsAllEnemiesDead()
	playersDead := b.engine.IsAllPlayersDead()
	if enemiesDead || playersDead {
		if reRaw, err := proto.Marshal(&pb.RoundEnd_S2C_Push{
			Round:     proto.Int32(clientRound),
			HasResult: proto.Bool(true),
		}); err != nil {
			log.Printf("[RTA] 6020 game-over RoundEndPush marshal failed room=%d: %v", room.roomID, err)
		} else {
			for _, s := range room.sides {
				if s != nil && !s.isBot && s.uid > 0 {
					*pushes = append(*pushes, rtaPendingPush{
						uid:   s.uid,
						cmdID: int32(pb.Cmd_RoundEndPush),
						body:  reRaw,
					})
				}
			}
		}
		if enemiesDead {
			return 0, true
		}
		return 1, true
	}

	b.engine.NextRound()
	room.resetRoundReadyLocked(b.engine.Round)
	if reRaw, err := proto.Marshal(&pb.RoundEnd_S2C_Push{
		Round:     proto.Int32(clientRound),
		HasResult: proto.Bool(false),
	}); err != nil {
		log.Printf("[RTA] 6020 next-round RoundEndPush marshal failed room=%d: %v", room.roomID, err)
	} else {
		for _, s := range room.sides {
			if s != nil && !s.isBot && s.uid > 0 {
				*pushes = append(*pushes, rtaPendingPush{
					uid:   s.uid,
					cmdID: int32(pb.Cmd_RoundEndPush),
					body:  reRaw,
				})
			}
		}
	}
	return 0, false
}

// LiveHandleQuitSection 处理 6008 QuitSection：在 BP 或 RTA 对局内主动认输。
//
// 协议口径（已证实：DataManager.OnQuitSectionCallBack:2952-2986）：
// 客户端在 BATTLE(2) 态收到任意 6008_S2C（包括非 9 错误码）均会强发空体 HTTP 2003 触发 PVE 结算并导致
// 无 EnumBattle.Rta 分支的黑屏；而 UICombatSystemMenuCtrl.OnExitBtnClick -> SendRTAMsg(6008) 不开
// UINetWaiting。因此 RTA 6008 仅结算并下推 300015 RTASettlePush，绝不返回 6008_S2C（rspBytes=nil）。
func (h *RTAHandler) LiveHandleQuitSection(uid int32) ([]byte, bool) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return nil, false
	}
	c.mu.Lock()
	room := c.rooms[c.uidToRoom[uid]]
	if room == nil || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return nil, false
	}
	_, other := room.findSide(uid)
	if other == nil {
		c.mu.Unlock()
		return nil, false
	}
	winnerUID := other.uid
	c.mu.Unlock()

	h.settleLiveRoom(room, winnerUID, true)
	return nil, true
}

func (h *RTAHandler) settleLiveRoom(room *liveRTARoom, winnerUID int32, surrender bool) {
	if room == nil {
		return
	}
	c := h.liveCoord()
	if c == nil {
		return
	}
	c.mu.Lock()
	if room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return
	}
	room.status = rtaPhaseEnd
	if room.battle != nil {
		room.battle.settled = true
		clearReconnectRoundSync(room.battle)
	}
	s0, s1 := room.sides[0], room.sides[1]
	var eng *combat.CombatEngine
	if room.battle != nil {
		eng = room.battle.engine
	}
	delete(c.rooms, room.roomID)
	settledAt := time.Now()
	if s0 != nil && !s0.isBot && s0.uid > 0 {
		delete(c.uidToRoom, s0.uid)
		rtaMarkSettledUID(s0.uid, settledAt)
	}
	if s1 != nil && !s1.isBot && s1.uid > 0 {
		delete(c.uidToRoom, s1.uid)
		rtaMarkSettledUID(s1.uid, settledAt)
	}
	c.mu.Unlock()

	if s0 == nil || s1 == nil {
		return
	}
	demageRecs := rtaCollectDamageRecords(eng)
	now := int32(time.Now().Unix())
	placeAll := rtaSettingInt("placementNum", rtaDefaultPlacementAll)
	initPt := rtaSettingInt("initPoint", rtaDefaultInitPoint)

	applySide := func(mine, opp *liveRTASide, won bool) (delta, newScore, newWin, newLose, newRepWin, newPlace, newDraw int32) {
		if mine == nil || mine.isBot || mine.uid <= 0 {
			return
		}
		oppCard := h.buildRTASidePlayerCard(opp)
		_, _ = h.store.WithCombat(mine.uid, func(cs *model.CombatState, p *model.Player) error {
			r := storage.EnsureRTALocked(p)
			if r.LastBattleRoomID == room.roomID {
				newScore, newWin, newLose, newRepWin, newPlace, newDraw = r.Score, r.WinNum, r.LoseNum, r.RepeatedWinNum, r.PlacementNum, r.DrawNum
				return nil
			}
			if r.Score == 0 && r.WinNum == 0 && r.LoseNum == 0 && r.DrawNum == 0 {
				r.Score = initPt
			}
			if r.PlacementAll <= 0 {
				r.PlacementAll = placeAll
			}
			gradeID := rtaGradeForScore(r.Score)
			var pointDelta int32
			for _, g := range config.AllRealtimeArenaGrades() {
				if g.ID == gradeID {
					if won {
						pointDelta = g.PointWin
					} else {
						pointDelta = g.PointLose
					}
					break
				}
			}
			if won {
				if pointDelta <= 0 {
					pointDelta = 30
				}
				r.WinNum++
				r.RepeatedWinNum++
				r.LastBattleWin = 1
			} else {
				if pointDelta == 0 {
					pointDelta = -15
				}
				r.LoseNum++
				r.RepeatedWinNum = 0
				r.LastBattleWin = 2
			}
			nextScore := r.Score + pointDelta
			if nextScore < 0 {
				nextScore = 0
			}
			delta = nextScore - r.Score
			r.Score = nextScore
			if r.PlacementNum <= r.PlacementAll {
				r.PlacementNum++
			}
			r.LastBattleRoomID = room.roomID
			r.LastBattleTime = now
			r.InRoom = false
			r.RoomID = 0
			r.RoomStatus = rtaPhaseEnd

			winCode := int32(2)
			if won {
				winCode = 1
			}
			// 战报 EnemyInfo.UID：UIRTABattleRankingCtrl.lua:84-141 与 UIRTAResultDetailCtrl.lua:73-184,300-307
			// 均未读取 enemyInfo.uid 且无对手卡片点击请求；仍对 Bot 写 0 而非负数以防未来外围消费者误把负值当真 UID。
			oppLogUID := opp.uid
			if opp.isBot || oppLogUID < 0 {
				oppLogUID = 0
			}
			oppSnap := model.RTABattlePlayerSnap{
				Server: opp.platform,
				UID:    oppLogUID,
			}
			if oppCard != nil {
				oppSnap.PlacementNum = oppCard.PlacementNum
				oppSnap.Score = oppCard.Score
				oppSnap.Rank = oppCard.Rank
				oppSnap.Name = oppCard.Name
				oppSnap.GuildName = oppCard.GuildName
				oppSnap.Head = oppCard.Head
				oppSnap.Icon = oppCard.Icon
			}
			logEntry := model.RTABattleLogRecord{
				RoomID:       room.roomID,
				EnemyInfo:    oppSnap,
				IsWin:        winCode,
				IsFirstPick:  mine.isFirstPick,
				MyTeam:       append([]model.RTAPick(nil), mine.picks...),
				EnemyTeam:    append([]model.RTAPick(nil), opp.picks...),
				MyBan:        append([]int32(nil), mine.preBans...),
				EnemyBan:     append([]int32(nil), opp.preBans...),
				BattleTime:   now,
				ScoreDelta:   delta,
				PlacementNum: r.PlacementNum,
			}
			r.BattleLogs = append([]model.RTABattleLogRecord{logEntry}, r.BattleLogs...)
			if len(r.BattleLogs) > rtaBattleLogLimit {
				r.BattleLogs = r.BattleLogs[:rtaBattleLogLimit]
			}
			newScore, newWin, newLose, newRepWin, newPlace, newDraw = r.Score, r.WinNum, r.LoseNum, r.RepeatedWinNum, r.PlacementNum, r.DrawNum
			return nil
		})
		return
	}

	w0 := s0.uid == winnerUID
	w1 := s1.uid == winnerUID
	d0, sc0, wn0, ln0, rw0, pl0, dr0 := applySide(s0, s1, w0)
	d1, sc1, wn1, ln1, rw1, pl1, dr1 := applySide(s1, s0, w1)

	var rank0, rank1 int32
	if !s0.isBot && s0.uid > 0 {
		rank0 = h.rtaRankOfUID(s0.uid)
	}
	if !s1.isBot && s1.uid > 0 {
		rank1 = h.rtaRankOfUID(s1.uid)
	}
	for _, pair := range []struct {
		side *liveRTASide
		rank int32
	}{{s0, rank0}, {s1, rank1}} {
		if pair.side != nil && !pair.side.isBot && pair.side.uid > 0 && pair.rank > 0 {
			_, _ = h.store.WithCombat(pair.side.uid, func(cs *model.CombatState, p *model.Player) error {
				storage.EnsureRTALocked(p).Rank = pair.rank
				return nil
			})
		}
	}

	wInt := func(won bool) int32 {
		if won {
			return 1
		}
		return 2
	}
	var settlePushes []rtaPendingPush
	if !s0.isBot && s0.uid > 0 {
		demage0 := rtaProjectDemageInfo(demageRecs, false)
		b0 := pb.BuildRTASettlePush(d0, wInt(w0), pl0, placeAll, rw0, wn0, ln0, demage0, rank0, sc0, dr0, surrender && w0, now)
		settlePushes = append(settlePushes, rtaPendingPush{uid: s0.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTASettlePush), body: b0})
	}
	if !s1.isBot && s1.uid > 0 {
		demage1 := rtaProjectDemageInfo(demageRecs, true)
		b1 := pb.BuildRTASettlePush(d1, wInt(w1), pl1, placeAll, rw1, wn1, ln1, demage1, rank1, sc1, dr1, surrender && w1, now)
		settlePushes = append(settlePushes, rtaPendingPush{uid: s1.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTASettlePush), body: b1})
	}
	c.emit(settlePushes)
	log.Printf("[RTA] 对战结算 room=%d bot=%v winner=%d surrender=%v s0=%d(sc=%d %+d) s1=%d(sc=%d %+d)",
		room.roomID, room.hasBot(), winnerUID, surrender, s0.uid, sc0, d0, s1.uid, sc1, d1)
}

func (h *RTAHandler) buildProjectedBattleStartPushLocked(room *liveRTARoom, targetUID int32) *pb.BattleStart_S2C_Push {
	b := room.battle
	push := b.engine.BuildBattleStartPush()
	if push == nil {
		return nil
	}
	s0, s1 := room.sides[0], room.sides[1]
	targetSide := b.wireSideA
	if s1 != nil && targetUID == s1.uid {
		targetSide = b.wireSideB
	}
	push.Side = proto.String(targetSide)
	push.Type = proto.Int32(1) // MapRoleControl.BattleBorn 仅对 type 0..4 出生单位
	push.Energy = nil

	name0, lv0 := h.sideNameAndLevel(s0, "PlayerA")
	name1, lv1 := h.sideNameAndLevel(s1, "PlayerB")
	var hp0, hp1 int32
	for _, u := range push.GetCombatUnitDataBag() {
		if u == nil {
			continue
		}
		if u.GetSide() == b.internalSideA {
			hp0 += u.GetMaxhp()
		} else {
			hp1 += u.GetMaxhp()
		}
		rewriteUnitBagSide(u, b.internalSideA, b.wireSideA, b.wireSideB)
	}
	push.Info = []*pb.BattlePlayerInfo{
		{Name: proto.String(name0), Side: proto.String(b.wireSideA), MaxHp: proto.Int32(hp0), Level: proto.Int32(lv0)},
		{Name: proto.String(name1), Side: proto.String(b.wireSideB), MaxHp: proto.Int32(hp1), Level: proto.Int32(lv1)},
	}
	push.ChangeSide = []*pb.ChangeSide{
		{Side: proto.String(b.wireSideA), Wave: proto.Int32(1)},
		{Side: proto.String(b.wireSideB), Wave: proto.Int32(1)},
	}
	return push
}

// ---- Wire 视角阵营字符串重映射（引擎内部保持 playerSide/SideEnemy，出站投射成各自 <plat>_<uid>） ----

func mapRTASideStr(raw, internalA, wireA, wireB string) string {
	switch raw {
	case internalA:
		return wireA
	case string(combat.SideEnemy):
		return wireB
	default:
		return raw
	}
}

func rewriteSidePtr(ptr *string, internalA, wireA, wireB string) {
	if ptr == nil {
		return
	}
	*ptr = mapRTASideStr(*ptr, internalA, wireA, wireB)
}

func rewriteUnitBagSide(u *pb.CombatUnitDataBag, internalA, wireA, wireB string) {
	if u == nil {
		return
	}
	rewriteSidePtr(u.Side, internalA, wireA, wireB)
	for _, sk := range u.GetSkilllist() {
		if sk != nil {
			rewriteSidePtr(sk.Side, internalA, wireA, wireB)
		}
	}
	if u.Showbufflist != nil {
		rewriteSidePtr(u.Showbufflist.Side, internalA, wireA, wireB)
	}
}

func rewriteActionBagSides(bag *pb.CombatActionDataBag, internalA, wireA, wireB string) {
	if bag == nil {
		return
	}
	rewriteUnitBagSide(bag.Currentroundactor, internalA, wireA, wireB)
	for _, pr := range bag.GetRoleproceedlist() {
		if pr != nil {
			rewriteSidePtr(pr.Side, internalA, wireA, wireB)
		}
	}
	for _, be := range bag.GetPreparebelist() {
		if be != nil {
			rewriteSidePtr(be.Side, internalA, wireA, wireB)
		}
	}
	for _, bs := range bag.GetPreparebslist() {
		if bs != nil {
			rewriteSidePtr(bs.Side, internalA, wireA, wireB)
		}
	}
	for _, d := range bag.GetDeathlist() {
		if d != nil {
			rewriteSidePtr(d.Side, internalA, wireA, wireB)
		}
	}
	for _, u := range bag.GetPatchlist() {
		rewriteUnitBagSide(u, internalA, wireA, wireB)
	}
	for _, cd := range bag.GetCdlist() {
		if cd != nil {
			rewriteSidePtr(cd.Side, internalA, wireA, wireB)
		}
	}
	for _, u := range bag.GetSideacemetery() {
		rewriteUnitBagSide(u, internalA, wireA, wireB)
	}
	for _, u := range bag.GetSidebcemetery() {
		rewriteUnitBagSide(u, internalA, wireA, wireB)
	}
	for _, u := range bag.GetReinlist() {
		rewriteUnitBagSide(u, internalA, wireA, wireB)
	}
	// D-07 / Batch A Review #30: 重写 Combatdicelist 阵营字符串，确保双人实时 RTA 两端客户端
	// CombatDataManager.lua:150-156 能按 sideAID 匹配到 playerdice 并正确渲染危险度上升 HUD。
	for _, dice := range bag.GetCombatdicelist() {
		if dice != nil {
			rewriteSidePtr(dice.Side, internalA, wireA, wireB)
		}
	}
	// #28（B6-T4 §3.3）：原此处对 unknown-field 注入的子包（6/7/12/22）做 side 改写 ——
	// pb 已有 Preparebelist(6)/Preparebslist(7)/Combatdicelist(22) 类型化字段且组包侧
	// 全部走类型化 append，unknown 恒空，该 helper 属死代码，已连同 SetUnknown 通路删除。
}

func rewriteRoundBagSides(bag *pb.CombatRoundDataBag, internalA, wireA, wireB string) {
	if bag == nil {
		return
	}
	rewriteSidePtr(bag.Roundside, internalA, wireA, wireB)
	for _, st := range bag.GetFightlist() {
		if st == nil {
			continue
		}
		rewriteSidePtr(st.Actside, internalA, wireA, wireB)
		for _, tg := range st.GetTargetlist() {
			if tg != nil {
				rewriteSidePtr(tg.NumSide, internalA, wireA, wireB)
			}
		}
		for _, be := range st.GetPrebe() {
			if be != nil {
				rewriteSidePtr(be.Side, internalA, wireA, wireB)
			}
		}
		for _, bs := range st.GetPrebs() {
			if bs != nil {
				rewriteSidePtr(bs.Side, internalA, wireA, wireB)
			}
		}
		for _, be := range st.GetPostbe() {
			if be != nil {
				rewriteSidePtr(be.Side, internalA, wireA, wireB)
			}
		}
		for _, bs := range st.GetPostbs() {
			if bs != nil {
				rewriteSidePtr(bs.Side, internalA, wireA, wireB)
			}
		}
		for _, d := range st.GetDeathlist() {
			if d != nil {
				rewriteSidePtr(d.Side, internalA, wireA, wireB)
			}
		}
		for _, u := range st.GetAlivelist() {
			rewriteUnitBagSide(u, internalA, wireA, wireB)
		}
		// #28（B6-T4 §3.3）：原此处对 unknown-field 注入的 prebe/prebs/postbe/postbs(8..11)
		// 做 side 改写 —— 这四列已是 CombatStageDataBag 的类型化字段且组包侧全部走类型化
		// append（buff_wire.go），unknown 恒空，死代码已删除。
	}
	for _, cd := range bag.GetCdlist() {
		if cd != nil {
			rewriteSidePtr(cd.Side, internalA, wireA, wireB)
		}
	}
	for _, u := range bag.GetAlivelist() {
		rewriteUnitBagSide(u, internalA, wireA, wireB)
	}
	for _, be := range bag.GetRoundendbe() {
		if be != nil {
			rewriteSidePtr(be.Side, internalA, wireA, wireB)
		}
	}
	for _, bs := range bag.GetRoundendbs() {
		if bs != nil {
			rewriteSidePtr(bs.Side, internalA, wireA, wireB)
		}
	}
	for _, d := range bag.GetDeathlist() {
		if d != nil {
			rewriteSidePtr(d.Side, internalA, wireA, wireB)
		}
	}
	for _, u := range bag.GetPatchlist() {
		rewriteUnitBagSide(u, internalA, wireA, wireB)
	}
	// #28（B6-T4 §3.3）：原此处对 unknown-field 注入的 roundendbe/roundendbs/deathlist/
	// patchlist(8..11) 做 side 改写 —— 同为类型化字段且组包侧全部走类型化 append，
	// unknown 恒空，死代码已删除（SetUnknown 通路随之消失）。
}

// #28（B6-T4 §3.3）：rewriteUnknownSideFieldBags / rewriteFirstStringField 已删除。
// 依据：pb 的 CombatStageDataBag.Prebe(8)/Prebs(9)/Postbe(10)/Postbs(11)、
// CombatRoundDataBag.Roundendbe(8)/Roundendbs(9)/Deathlist(10)/Patchlist(11)、
// CombatActionDataBag.Preparebelist(6)/Preparebslist(7) 全部已是类型化字段
//（pb/ChatAndBattle.pb.go），组包侧 server/combat/buff_wire.go 一律类型化 append，
// 服务端自建包的 GetUnknown() 恒空 ⇒ SetUnknown 永不执行，纯死代码。
// 防御旧 pb 的兜底若将来需要，应改为 proto.Marshal 之后的 wire 字节层重写，
// 不得重新引入 proto.Message 层的 unknown 直写。
