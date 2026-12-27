package handler

import (
	"fmt"
	"log"
	"math/rand"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/combat"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

const (
	rtaTurnTimeoutS        int32 = 15
	rtaBattleLoadTimeoutS  int32 = 60
	rtaDisconnectGraceS    int64 = 15
	rtaEnterRoomTimeoutS   int64 = 12
	rtaMatchExpandDelayS   int64 = 10
	rtaMatchRelaxAllDelayS int64 = 20
	rtaRecentBanLimit            = 4
	rtaBattleLogLimit            = 50
	rtaDefaultInitPoint    int32 = 1000
	rtaDefaultPlacementAll int32 = 10

	// 以下 5 项为单人 AI 影子对手 RTA 的自研调度常量（非原版配表字段；双人真人互配优先不变）：
	rtaSoloBotFallbackDelayS int64 = 5       // 单人排队无真人互配超时转最强 AI 影子的等待秒数（自研常量）
	rtaBotBPDelayMinMs       int64 = 400     // Bot BP 阶段拟真延迟下界（毫秒，自研常量）
	rtaBotBPDelayMaxMs       int64 = 700     // Bot BP 阶段拟真延迟上界（毫秒，自研常量）
	rtaBotTurnDelayMs        int64 = 650     // Bot 战中 6016 后由 tick 主动出招延迟（毫秒，自研常量）
	rtaBotUIDBase            int32 = -100000 // Bot 负数虚拟 UID 基准（不入库/不进 uidToRoom/不进榜）
)

// RTAPushFunc 把一条已编码的 TCP 推送帧发给指定在线玩家的 RTA 连接。
type RTAPushFunc func(uid int32, cmdID int32, body []byte) bool

type rtaMatchTicket struct {
	uid       int32
	score     int32
	platform  string
	enterAt   int64
	enterAtMs int64
}

type liveRTASide struct {
	uid            int32
	platform       string
	wireSide       string
	isFirstPick    bool
	enteredRoom    bool
	preBans        []int32
	preBanDone     bool
	picks          []model.RTAPick
	ban2TargetGUID int32
	ban2Done       bool
	battleOrder    []int32
	trimDone       bool
	disconnectedAt int64

	// 单人 AI 影子对手专用字段（双人真人对局恒为零值，不触发任何 Bot 分支）。
	isBot      bool
	botProfile *rtaBotProfile
	botSrc     game.SquadDataSource
}

type liveRTABattleState struct {
	engine             *combat.CombatEngine
	internalSideA      string // sides[0] (Players) 引擎内部 side
	wireSideA          string // sides[0] 客户端侧 side (<plat>_<uidA>)
	wireSideB          string // sides[1] 客户端侧 side (<plat>_<uidB>)
	loaded             [2]bool
	roundReady         [2]bool
	roundReadyRound    int32
	roundEnded         [2]bool
	roundEndedRound    int32
	awaitingRoundEnd   bool
	skillCastThisAct   bool
	currentActSeq      int64
	loadDeadline       int64
	turnDeadline       int64
	roundEndDeadline   int64
	botActAtMs         int64 // Bot 回合主动出招到期时间（毫秒）；0 表示未排程
	roundStartSent     bool
	settled            bool
	reconnectRoundSync [2]bool
	botTurnCount       int32 // 本局 Bot 实际出招回合计数（供必败认输评估）
	botEmoteCount      int   // 本局 Bot 已发送表情数（上限 2，避免刷屏）
	botActInFlight     bool  // 当前正在锁外计算 Bot 战术决策，防止重复派发或并发误触超时
}

type liveRTARoom struct {
	roomID         int64
	seasonID       int32
	battleID       int32
	status         int32
	phaseDeadline  int64
	systemBans     []int32
	sides          [2]*liveRTASide // sides[0]=FirstPick, sides[1]=SecondPick
	battle         *liveRTABattleState
	botBPActAtMs   int64           // Bot 下一步 BP 动作触发时间戳（毫秒）；0 表示无待执行
	botBPHoverAtMs int64           // Bot 选人阶段 300018 悬停预览触发时间戳（毫秒）；0 表示未排程
	botBPHoverSent bool            // 当前选人步是否已发送 300018 悬停预览
	humanRecentBan []int32         // 建房时快照（只读），供 Bot BAN_1 参考，避免持 c.mu 读 store
	humanRoster    []model.RTAPick // 建房时快照（只读），按真实战力降序 Top-16，供 Bot BAN_1 参考
}

// rtaPendingPush 表示锁外要投递的一条定向推送。
type rtaPendingPush struct {
	uid   int32
	cmdID int32
	body  []byte
}

// RTACoordinator 管理真实双人 RTA 的跨连接匹配队列、同步 BP 房间与实时对战状态，
// 并在单人排队超过 rtaSoloBotFallbackDelayS（双人优先）后无缝创建最强 AI 影子房间。
type RTACoordinator struct {
	mu         sync.Mutex
	store      *storage.Store
	cfg        *config.ConfigManager
	pushFn     RTAPushFunc
	queue      []*rtaMatchTicket
	rooms      map[int64]*liveRTARoom
	uidToRoom  map[int32]int64
	lastRoomID int64

	soloBotFallbackDelay time.Duration // 默认 5s（支持环境变量 AGF_RTA_BOT_FALLBACK_SEC 覆写）
	botBPDelayMinMs      int64         // 默认 400ms（测试模式或关闭拟人节奏时生效）
	botBPDelayMaxMs      int64         // 默认 700ms
	botTurnDelayMs       int64         // 默认 650ms
	humanLikePacing      bool          // 生产默认 true：分阶段 BP 思考曲线 + 300018 悬停 + 局势感知出招延时 + 适度表情；ConfigureSoloBotForTest 自动关闭以保测试确定性
	botSurrenderEnabled  bool          // 生产默认 true：必败残局/超长僵局安全认输（300015 isSurrender=true）
	botFirstPickOverride int           // 0=50/50随机, 1=强制Bot先手, -1=强制人类先手（仅供单测）
	botTierOverride      int           // 0=分段+练度自适应, 1=强制GM, 2=强制Apex, 3=强制Mythic, 4=强制Rookie, 5=强制Veteran
	nextBotSeq           int32
	botRecentHistory     map[int32]*rtaBotRecentHistory // 单玩家跨局防重复历史（仅内存，零触库、零 2P 影响）

	stopOnce sync.Once
	stopCh   chan struct{}
}

func resolveRTABotFallbackDelay() time.Duration {
	sec := rtaSoloBotFallbackDelayS
	if raw := strings.TrimSpace(os.Getenv("AGF_RTA_BOT_FALLBACK_SEC")); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v >= 1 && v <= 60 {
			sec = v
		}
	}
	return time.Duration(sec) * time.Second
}

func newRTACoordinator(store *storage.Store, cfg *config.ConfigManager, pushFn RTAPushFunc) *RTACoordinator {
	c := &RTACoordinator{
		store:                store,
		cfg:                  cfg,
		pushFn:               pushFn,
		rooms:                make(map[int64]*liveRTARoom),
		uidToRoom:            make(map[int32]int64),
		botRecentHistory:     make(map[int32]*rtaBotRecentHistory),
		soloBotFallbackDelay: resolveRTABotFallbackDelay(),
		botBPDelayMinMs:      rtaBotBPDelayMinMs,
		botBPDelayMaxMs:      rtaBotBPDelayMaxMs,
		botTurnDelayMs:       rtaBotTurnDelayMs,
		humanLikePacing:      true,
		botSurrenderEnabled:  true,
		stopCh:               make(chan struct{}),
	}
	go c.loop()
	return c
}

// ConfigureSoloBotForTest 仅供测试调整单人 AI 影子触发/BP/出招延迟及先后手固定模式（自动切换为精确测试延时，关闭拟人长延时）。
func (h *RTAHandler) ConfigureSoloBotForTest(fallbackDelay time.Duration, bpDelayMinMs, bpDelayMaxMs, turnDelayMs int64, firstPickOverride int) {
	c := h.liveCoord()
	if c == nil {
		return
	}
	c.mu.Lock()
	if fallbackDelay > 0 {
		c.soloBotFallbackDelay = fallbackDelay
	}
	if bpDelayMinMs >= 0 {
		c.botBPDelayMinMs = bpDelayMinMs
	}
	if bpDelayMaxMs >= bpDelayMinMs {
		c.botBPDelayMaxMs = bpDelayMaxMs
	}
	if turnDelayMs >= 0 {
		c.botTurnDelayMs = turnDelayMs
	}
	c.botFirstPickOverride = firstPickOverride
	c.humanLikePacing = false
	c.mu.Unlock()
}

// ConfigureSoloBotPacingForTest 仅供测试开关拟人节奏（分阶段 BP 延时、300018 悬停与战中局势延时/表情）。
func (c *RTACoordinator) ConfigureSoloBotPacingForTest(humanLike bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.humanLikePacing = humanLike
	c.mu.Unlock()
}

// ConfigureSoloBotPacingForTest 代理至 RTACoordinator。
func (h *RTAHandler) ConfigureSoloBotPacingForTest(humanLike bool) {
	if c := h.liveCoord(); c != nil {
		c.ConfigureSoloBotPacingForTest(humanLike)
	}
}

// ConfigureSoloBotSurrenderForTest 仅供测试开关 Bot 必败/僵局自动认输。
func (c *RTACoordinator) ConfigureSoloBotSurrenderForTest(enabled bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.botSurrenderEnabled = enabled
	c.mu.Unlock()
}

// ConfigureSoloBotSurrenderForTest 代理至 RTACoordinator。
func (h *RTAHandler) ConfigureSoloBotSurrenderForTest(enabled bool) {
	if c := h.liveCoord(); c != nil {
		c.ConfigureSoloBotSurrenderForTest(enabled)
	}
}

// ConfigureSoloBotTierForTest 仅供测试固定单人 AI 影子对手难度档位（0=分段加权自动, 1=强制Grandmaster/Lv0, 2=强制Apex/Lv5, 3=强制Mythic/Lv10）。
func (c *RTACoordinator) ConfigureSoloBotTierForTest(tierOverride int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.botTierOverride = tierOverride
	c.mu.Unlock()
}

// ConfigureSoloBotTierForTest 仅供测试通过 RTAHandler 调整单人 AI 影子难度档位（代理至 RTACoordinator）。
func (h *RTAHandler) ConfigureSoloBotTierForTest(tierOverride int) {
	c := h.liveCoord()
	if c == nil {
		return
	}
	c.ConfigureSoloBotTierForTest(tierOverride)
}

// EnableLiveTwoPlayer 在 RTAHandler 上启用真实双人跨连接匹配与同步对战协调器。
func (h *RTAHandler) EnableLiveTwoPlayer(pushFn RTAPushFunc) {
	if h == nil {
		return
	}
	h.coordMu.Lock()
	defer h.coordMu.Unlock()
	if h.coord != nil {
		h.coord.mu.Lock()
		h.coord.pushFn = pushFn
		h.coord.mu.Unlock()
		return
	}
	h.coord = newRTACoordinator(h.store, h.cfg, pushFn)
}

// Stop 关闭后台房间超时守护协程。
func (h *RTAHandler) Stop() {
	if h == nil {
		return
	}
	h.coordMu.Lock()
	c := h.coord
	h.coordMu.Unlock()
	if c != nil {
		c.stopOnce.Do(func() {
			close(c.stopCh)
		})
	}
}

func (h *RTAHandler) liveCoord() *RTACoordinator {
	if h == nil {
		return nil
	}
	h.coordMu.Lock()
	defer h.coordMu.Unlock()
	return h.coord
}

// IsInLiveBattle 检查 uid 当前是否处在已进图（START/MAIN 战斗）的双人实时房间内。
func (h *RTAHandler) IsInLiveBattle(uid int32) bool {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	return room != nil && room.status >= rtaPhaseStart && room.status < rtaPhaseEnd
}

// OnConnDisconnected 在玩家 RTA TCP 连接断开时标记离线起始时间（用于 5s~15s 宽限/判负）。
func (h *RTAHandler) OnConnDisconnected(uid int32) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return
	}
	c.mu.Lock()
	// 从匹配队列移除已断线的请求
	for i := 0; i < len(c.queue); i++ {
		if c.queue[i].uid == uid {
			c.queue = append(c.queue[:i], c.queue[i+1:]...)
			break
		}
	}
	if rid, ok := c.uidToRoom[uid]; ok {
		if room := c.rooms[rid]; room != nil && room.status < rtaPhaseEnd {
			if side, _ := room.findSide(uid); side != nil && side.disconnectedAt == 0 {
				side.disconnectedAt = time.Now().Unix()
			}
		}
	}
	c.mu.Unlock()
}

// OnConnReconnected 清除玩家的离线标记。
func (h *RTAHandler) OnConnReconnected(uid int32) {
	c := h.liveCoord()
	if c == nil || uid <= 0 {
		return
	}
	c.mu.Lock()
	if rid, ok := c.uidToRoom[uid]; ok {
		if room := c.rooms[rid]; room != nil {
			if side, _ := room.findSide(uid); side != nil {
				side.disconnectedAt = 0
			}
		}
	}
	c.mu.Unlock()
}

func (c *RTACoordinator) loop() {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-c.stopCh:
			return
		case <-ticker.C:
			c.tick(time.Now())
		}
	}
}

func (c *RTACoordinator) nextBotBPDelayMsLocked() int64 {
	lo, hi := c.botBPDelayMinMs, c.botBPDelayMaxMs
	if lo < 0 {
		lo = rtaBotBPDelayMinMs
	}
	if hi < lo {
		hi = lo
	}
	if hi == lo {
		return lo
	}
	return lo + rand.Int63n(hi-lo+1)
}

func (c *RTACoordinator) botTurnDelayMsLocked() int64 {
	if c.botTurnDelayMs < 0 {
		return rtaBotTurnDelayMs
	}
	return c.botTurnDelayMs
}

// scheduleBotBPLocked 按当前 BP 阶段排程 Bot 下一步决策时间；拟人模式下使用分阶段思考曲线，
// 并在选人阶段额外排程一次 300018 预选悬停预览（约 55% 思考进度时发出）。
func (c *RTACoordinator) scheduleBotBPLocked(room *liveRTARoom, nowMs int64) {
	if room == nil {
		return
	}
	room.botBPHoverAtMs = 0
	room.botBPHoverSent = false
	if !c.humanLikePacing {
		room.botBPActAtMs = nowMs + c.nextBotBPDelayMsLocked()
		return
	}
	var lo, hi int64
	switch {
	case room.status == rtaPhaseBan1:
		lo, hi = 1100, 2100
	case room.status >= rtaPhasePick1 && room.status < rtaPhasePick1+4:
		lo, hi = 1300, 2600
	case room.status >= rtaPhasePick1+4 && room.status < rtaPhaseBan2:
		lo, hi = 1800, 3600
	case room.status == rtaPhaseBan2:
		lo, hi = 2000, 3800
	default: // rtaPhaseTrim
		lo, hi = 1100, 2200
	}
	delay := lo
	if hi > lo {
		delay = lo + rand.Int63n(hi-lo+1)
	}
	room.botBPActAtMs = nowMs + delay
	if room.status >= rtaPhasePick1 && room.status < rtaPhaseBan2 && delay >= 900 {
		room.botBPHoverAtMs = nowMs + (delay*55)/100
	}
}

func (c *RTACoordinator) clearBotBPScheduleLocked(room *liveRTARoom) {
	if room == nil {
		return
	}
	room.botBPActAtMs = 0
	room.botBPHoverAtMs = 0
	room.botBPHoverSent = false
}

// nextBotTurnDelayMsLocked 按战场局势计算 Bot 本回合思考延时（始终远低于 15s 回合倒计时）。
func (c *RTACoordinator) nextBotTurnDelayMsLocked(b *liveRTABattleState) int64 {
	if !c.humanLikePacing || b == nil || b.engine == nil || b.engine.CurrentActor == nil {
		return c.botTurnDelayMsLocked()
	}
	actor := b.engine.CurrentActor
	readyChoices := 0
	s3Ready := false
	for slot := int32(1); slot <= 4; slot++ {
		sk := actor.Skills[slot]
		if sk == nil || sk.IsPassive || sk.CurrentCD > 0 {
			continue
		}
		readyChoices++
		if slot == 3 {
			s3Ready = true
		}
	}
	var lo, hi int64
	switch {
	case readyChoices <= 1:
		lo, hi = 650, 950
	case b.engine.Round <= 2 || s3Ready:
		lo, hi = 1150, 2050
	default:
		lo, hi = 850, 1500
	}
	return lo + rand.Int63n(hi-lo+1)
}

func (c *RTACoordinator) snapshotBotHistoryLocked(humanUID int32) rtaBotRecentHistory {
	if c == nil || humanUID <= 0 || c.botRecentHistory == nil {
		return rtaBotRecentHistory{}
	}
	h := c.botRecentHistory[humanUID]
	if h == nil {
		return rtaBotRecentHistory{}
	}
	return rtaBotRecentHistory{
		Lineups:            h.Lineups,
		Strategies:         append([]string(nil), h.Strategies...),
		Names:              append([]string(nil), h.Names...),
		HeroTableIDs:       append([]int32(nil), h.HeroTableIDs...),
		HumanObservedPicks: append([]int32(nil), h.HumanObservedPicks...),
	}
}

func (c *RTACoordinator) recordBotHistoryLocked(humanUID int32, strategy string, botName string, picks []model.RTAPick, humanPicks []model.RTAPick) {
	if c == nil || humanUID <= 0 {
		return
	}
	if c.botRecentHistory == nil {
		c.botRecentHistory = make(map[int32]*rtaBotRecentHistory)
	}
	h := c.botRecentHistory[humanUID]
	if h == nil {
		h = &rtaBotRecentHistory{}
		c.botRecentHistory[humanUID] = h
	}
	if strategy != "" {
		h.Strategies = append([]string{strategy}, h.Strategies...)
		if len(h.Strategies) > 3 {
			h.Strategies = h.Strategies[:3]
		}
	}
	if botName != "" {
		nextNames := make([]string, 0, 4)
		nextNames = append(nextNames, botName)
		for _, old := range h.Names {
			if old != "" && old != botName && len(nextNames) < 4 {
				nextNames = append(nextNames, old)
			}
		}
		h.Names = nextNames
	}
	if len(picks) > 0 {
		h.Lineups.remember(picks)
		next := make([]int32, 0, len(picks)+len(h.HeroTableIDs))
		seen := make(map[int32]bool, 12)
		for _, pk := range picks {
			if pk.TableID > 0 && !seen[pk.TableID] {
				seen[pk.TableID] = true
				next = append(next, pk.TableID)
			}
		}
		for _, old := range h.HeroTableIDs {
			if old > 0 && !seen[old] {
				seen[old] = true
				next = append(next, old)
			}
		}
		if len(next) > 8 {
			next = next[:8]
		}
		h.HeroTableIDs = next
	}
	if len(humanPicks) > 0 {
		nextH := make([]int32, 0, len(humanPicks)+len(h.HumanObservedPicks))
		seenH := make(map[int32]bool, 12)
		for _, pk := range humanPicks {
			if pk.TableID > 0 && !seenH[pk.TableID] {
				seenH[pk.TableID] = true
				nextH = append(nextH, pk.TableID)
			}
		}
		for _, old := range h.HumanObservedPicks {
			if old > 0 && !seenH[old] {
				seenH[old] = true
				nextH = append(nextH, old)
			}
		}
		if len(nextH) > 8 {
			nextH = nextH[:8]
		}
		h.HumanObservedPicks = nextH
	}
}

func (c *RTACoordinator) soloBotFallbackDelaySecLocked() int64 {
	if c.soloBotFallbackDelay <= 0 {
		return rtaSoloBotFallbackDelayS
	}
	secs := int64(c.soloBotFallbackDelay / time.Second)
	if secs <= 0 {
		return 1
	}
	return secs
}

func (r *liveRTARoom) hasBot() bool {
	if r == nil {
		return false
	}
	return (r.sides[0] != nil && r.sides[0].isBot) || (r.sides[1] != nil && r.sides[1].isBot)
}

func (r *liveRTARoom) botSideIndex() int {
	if r == nil {
		return -1
	}
	if r.sides[0] != nil && r.sides[0].isBot {
		return 0
	}
	if r.sides[1] != nil && r.sides[1].isBot {
		return 1
	}
	return -1
}

func (r *liveRTARoom) humanSide() *liveRTASide {
	if r == nil {
		return nil
	}
	if r.sides[0] != nil && !r.sides[0].isBot {
		return r.sides[0]
	}
	if r.sides[1] != nil && !r.sides[1].isBot {
		return r.sides[1]
	}
	return nil
}

func (r *liveRTARoom) findBotAndHuman() (bot, human *liveRTASide) {
	if r == nil {
		return nil, nil
	}
	for _, s := range r.sides {
		if s == nil {
			continue
		}
		if s.isBot {
			bot = s
		} else {
			human = s
		}
	}
	return bot, human
}

func (r *liveRTARoom) resetRoundReadyLocked(round int32) {
	if r == nil || r.battle == nil {
		return
	}
	r.battle.roundReady = [2]bool{
		r.sides[0] != nil && r.sides[0].isBot,
		r.sides[1] != nil && r.sides[1].isBot,
	}
	r.battle.roundReadyRound = round
}

func (r *liveRTARoom) resetRoundEndedLocked(round int32) {
	if r == nil || r.battle == nil {
		return
	}
	r.battle.roundEnded = [2]bool{
		r.sides[0] != nil && r.sides[0].isBot,
		r.sides[1] != nil && r.sides[1].isBot,
	}
	r.battle.roundEndedRound = round
}

func (c *RTACoordinator) emit(pushes []rtaPendingPush) {
	if c.pushFn == nil || len(pushes) == 0 {
		return
	}
	for _, p := range pushes {
		if p.uid > 0 && len(p.body) > 0 {
			c.pushFn(p.uid, p.cmdID, p.body)
		}
	}
}

func (r *liveRTARoom) findSide(uid int32) (mine, other *liveRTASide) {
	if r == nil {
		return nil, nil
	}
	if r.sides[0] != nil && r.sides[0].uid == uid {
		return r.sides[0], r.sides[1]
	}
	if r.sides[1] != nil && r.sides[1].uid == uid {
		return r.sides[1], r.sides[0]
	}
	return nil, nil
}

// expectedPickSideIndex 返回 PICK_1(2)..PICK_10(11) 的行动方索引：0=先手, 1=后手。
// 严格对齐 UIRTABanPickCtrl.lua:628-667 / 1633-1645（1-2-2-2-2-1 蛇形选人）。
func expectedPickSideIndex(status int32) int {
	switch status {
	case 2, 5, 6, 9, 10: // PICK_1, PICK_4, PICK_5, PICK_8, PICK_9
		return 0
	case 3, 4, 7, 8, 11: // PICK_2, PICK_3, PICK_6, PICK_7, PICK_10
		return 1
	default:
		return -1
	}
}

func rtaWireSideFor(platform string, uid int32) string {
	plat := strings.TrimSpace(platform)
	if plat == "" {
		plat = "bilibili"
	}
	return fmt.Sprintf("%s_%d", plat, uid)
}

func rtaSettingInt(name string, fallback int32) int32 {
	if vals := config.GetRealtimeArenaSetting(name); len(vals) > 0 && vals[0] > 0 {
		return vals[0]
	}
	return fallback
}

func (h *RTAHandler) ensureInitializedRTA(uid int32) {
	if h == nil || h.store == nil || uid <= 0 {
		return
	}
	now := time.Now().Unix()
	h.settleRTASeasonTransitionIfNeeded(uid, now)
	_, _ = h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if rta.SeasonID == 0 && h.cfg != nil {
			if active, ok := h.cfg.ActiveRTASeason(now); ok {
				rta.SeasonID = active.ID
			}
		}
		if rta.PlacementAll <= 0 {
			rta.PlacementAll = rtaSettingInt("placementNum", rtaDefaultPlacementAll)
		}
		if rta.Score == 0 && rta.WinNum == 0 && rta.LoseNum == 0 && rta.DrawNum == 0 {
			rta.Score = rtaSettingInt("initPoint", rtaDefaultInitPoint)
		}
		return nil
	})
}

func (h *RTAHandler) rtaRankOfUID(uid int32) int32 {
	if h == nil || h.store == nil || uid <= 0 {
		return 0
	}
	rows := h.buildSortedLeaderboard()
	for i, row := range rows {
		if row.UID == uid {
			return int32(i + 1)
		}
	}
	return 0
}

type rtaBoardEntry struct {
	uid          int32
	score        int32
	winNum       int32
	placementNum int32
	row          *pb.RTAPlayerLog
}

func (h *RTAHandler) buildSortedLeaderboard() []*pb.RTAPlayerLog {
	if h == nil || h.store == nil {
		return nil
	}
	uids := h.store.AllPlayerUIDs()
	entries := make([]rtaBoardEntry, 0, len(uids))
	for _, uid := range uids {
		var pName string
		var pHeadFrame, pIcon int32
		if !h.store.WithPlayerRLocked(uid, func(p *model.Player) {
			pName = p.Name
			pHeadFrame = p.HeadFrame
			pIcon = p.Icon
		}) {
			continue
		}
		rta, _ := h.rtaSnapshot(uid)
		if rta == nil || (rta.WinNum == 0 && rta.LoseNum == 0 && rta.DrawNum == 0 && rta.Score == 0) {
			continue
		}
		host, _ := rtaBattleEndpoint(uid)
		score := rta.Score
		if score == 0 {
			score = rtaSettingInt("initPoint", rtaDefaultInitPoint)
		}
		entries = append(entries, rtaBoardEntry{
			uid:          uid,
			score:        score,
			winNum:       rta.WinNum,
			placementNum: rta.PlacementNum,
			row: &pb.RTAPlayerLog{
				Server:       host,
				Name:         pName,
				Head:         pHeadFrame,
				Icon:         pIcon,
				UID:          uid,
				Score:        score,
				PlacementNum: rta.PlacementNum,
			},
		})
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].score != entries[j].score {
			return entries[i].score > entries[j].score
		}
		if entries[i].winNum != entries[j].winNum {
			return entries[i].winNum > entries[j].winNum
		}
		return entries[i].uid < entries[j].uid
	})
	limit := int(rtaSettingInt("rankingLimit", 100))
	if limit > 0 && len(entries) > limit {
		entries = entries[:limit]
	}
	out := make([]*pb.RTAPlayerLog, 0, len(entries))
	for i := range entries {
		entries[i].row.Rank = int32(i + 1)
		out = append(out, entries[i].row)
	}
	return out
}

func (h *RTAHandler) buildRTAPlayerCard(uid int32, platform string) *pb.RTAPlayerData {
	if uid <= 0 {
		return nil
	}
	card := h.rtaPlayerCard(uid)
	if card == nil {
		return nil
	}
	if platform != "" {
		card.Server = platform
	}
	if card.Score == 0 {
		card.Score = rtaSettingInt("initPoint", rtaDefaultInitPoint)
	}
	if card.PlacementAll == 0 {
		card.PlacementAll = rtaSettingInt("placementNum", rtaDefaultPlacementAll)
	}
	if r := h.rtaRankOfUID(uid); r > 0 {
		card.Rank = r
	}
	if rta, _ := h.rtaSnapshot(uid); rta != nil && len(rta.RecentBan) > 0 {
		card.RecentBan = append([]int32(nil), rta.RecentBan...)
	}
	return card
}

func (h *RTAHandler) buildRTASidePlayerCard(side *liveRTASide) *pb.RTAPlayerData {
	if side == nil {
		return nil
	}
	if side.isBot {
		if side.botProfile != nil {
			return side.botProfile.PlayerCard()
		}
		return nil
	}
	return h.buildRTAPlayerCard(side.uid, side.platform)
}

func (h *RTAHandler) rtaFormationsForSide(side *liveRTASide) []*pb.RTAAgFormation {
	if side == nil || len(side.battleOrder) == 0 {
		return nil
	}
	if !side.isBot {
		return h.rtaFormations(side.uid, side.battleOrder)
	}
	if side.botSrc == nil {
		side.botSrc = rtaBotBuildSquadSource(side.botProfile, side.picks)
	}
	if side.botSrc == nil {
		return nil
	}
	_, squadPb, err := game.BuildRTASquadSnapshotAndPb(side.botSrc, side.uid, side.picks, side.battleOrder)
	if err != nil || squadPb == nil {
		return nil
	}
	out := make([]*pb.RTAAgFormation, 0, len(squadPb.GetArmorGirls()))
	for _, bag := range squadPb.GetArmorGirls() {
		if bag == nil || bag.GetBase() == nil {
			continue
		}
		out = append(out, &pb.RTAAgFormation{
			Position: bag.GetPosition(),
			AgInfo:   bag.GetBase(),
		})
	}
	return out
}

func (h *RTAHandler) liveHandleRTALogin(uid int32, platform string) DomainReply {
	h.ensureInitializedRTA(uid)
	c := h.liveCoord()
	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	var inRoom bool
	var roomPush []byte
	if room != nil && room.status < rtaPhaseEnd {
		inRoom = true
		if side, _ := room.findSide(uid); side != nil {
			side.disconnectedAt = 0
			if platform != "" {
				side.platform = platform
				side.wireSide = rtaWireSideFor(platform, uid)
			}
		}
		roomPush = c.buildRoomPushLocked(room, h)
	}
	c.mu.Unlock()
	reply := DomainReply{Rsp: pb.BuildRTALoginS2C(int32(pb.Err_Success), inRoom)}
	if inRoom && len(roomPush) > 0 {
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: roomPush})
	}
	return reply
}

func (h *RTAHandler) liveHandleRTAMain(uid int32) DomainReply {
	now := time.Now().Unix()
	res := h.resolveRTAState(now)
	h.ensureInitializedRTA(uid)
	rta, _ := h.rtaSnapshot(uid)
	c := h.liveCoord()
	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	inRoom := room != nil && room.status < rtaPhaseEnd
	c.mu.Unlock()
	banList := h.rtaEffectiveBanList(rta, res)
	if rta == nil {
		return DomainReply{Rsp: pb.BuildRTAMainS2CWithWindow(int32(pb.Err_Success), 0, 0, 0, banList, 0,
			rtaSettingInt("initPoint", rtaDefaultInitPoint), 0, rtaSettingInt("placementNum", rtaDefaultPlacementAll), 0, inRoom, 0,
			int32(res.EffectiveStart), int32(res.EffectiveEnd), h.cfg != nil)}
	}
	rank := rta.Rank
	if r := h.rtaRankOfUID(uid); r > 0 {
		rank = r
	}
	return DomainReply{Rsp: pb.BuildRTAMainS2CWithWindow(int32(pb.Err_Success),
		rta.RepeatedWinNum, rta.WinNum, rta.LoseNum, banList,
		rank, rta.Score, rta.PlacementNum, rta.PlacementAll, rta.DrawNum,
		inRoom, rta.LastBattleTime,
		int32(res.EffectiveStart), int32(res.EffectiveEnd), h.cfg != nil)}
}

func (h *RTAHandler) liveHandleRTAMatch(uid int32) DomainReply {
	now := time.Now().Unix()
	res := h.resolveRTAState(now)
	h.ensureInitializedRTA(uid)
	if !h.store.HasPlayer(uid) {
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_ParamError), 0)}
	}
	if !res.Open {
		errCode := rtaMatchClosedErrCode(res)
		log.Printf("[RTA] 300002 uid=%d 匹配拒回：当前非开放窗 (source=%s err=%d)", uid, res.Source, errCode)
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(errCode, 0)}
	}
	if h.rtaAvailablePickCount(uid, res.BanList) < rtaPicksPerSide {
		log.Printf("[RTA] 300002 uid=%d 机库可用战姬不足（排除全局禁用 %d 名），无法加入匹配", uid, len(res.BanList))
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_ParamError), 0)}
	}
	rtaSnap, _ := h.rtaSnapshot(uid)
	myScore := rtaSettingInt("initPoint", rtaDefaultInitPoint)
	myPlat := "bilibili"
	seasonID := res.SeasonID
	if rtaSnap != nil {
		if rtaSnap.Score > 0 {
			myScore = rtaSnap.Score
		}
		if rtaSnap.Platform != "" {
			myPlat = rtaSnap.Platform
		}
		if seasonID == 0 {
			seasonID = rtaSnap.SeasonID
		}
	}
	if seasonID == 0 && h.cfg != nil {
		if active, ok := h.cfg.ActiveRTASeason(now); ok {
			seasonID = active.ID
		}
	}
	c := h.liveCoord()
	var matchedPushes []rtaPendingPush
	var replyPush []byte

	c.mu.Lock()
	if rid, exists := c.uidToRoom[uid]; exists {
		if room := c.rooms[rid]; room != nil && room.status < rtaPhaseEnd {
			// 已在房间中，补推一次匹配结果避免卡 UI
			replyPush = c.buildMatchPushLocked(room, uid, h)
			c.mu.Unlock()
			return DomainReply{
				Rsp:    pb.BuildRTAMatchS2C(int32(pb.Err_Success), now),
				Pushes: []DomainPush{{CmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push), Body: replyPush}},
			}
		}
		delete(c.uidToRoom, uid)
	}
	for i := range c.queue {
		if c.queue[i].uid == uid {
			c.queue[i].enterAt = now
			c.queue[i].enterAtMs = time.Now().UnixMilli()
			c.queue[i].score = myScore
			c.queue[i].platform = myPlat
			c.mu.Unlock()
			return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_Success), now)}
		}
	}

	// 尝试与当前队列中最早等待的玩家配对
	oppIdx := c.findQueueMatchLocked(uid, myScore, now)
	if oppIdx < 0 {
		c.queue = append(c.queue, &rtaMatchTicket{
			uid:       uid,
			score:     myScore,
			platform:  myPlat,
			enterAt:   now,
			enterAtMs: time.Now().UnixMilli(),
		})
		c.mu.Unlock()
		log.Printf("[RTA] 300002 uid=%d 进入双人匹配队列 (score=%d)", uid, myScore)
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_Success), now)}
	}

	opp := c.queue[oppIdx]
	c.queue = append(c.queue[:oppIdx], c.queue[oppIdx+1:]...)

	roomID := time.Now().UnixMilli()
	if roomID <= c.lastRoomID {
		roomID = c.lastRoomID + 1
	}
	c.lastRoomID = roomID

	battleID := int32(23999997)
	if h.cfg != nil && seasonID > 0 {
		if sc, ok := h.cfg.RTASeason(seasonID); ok && sc != nil && sc.BattleFrenzy > 0 {
			battleID = sc.BattleFrenzy
		}
	}
	// 先手给先入队列的一方（或双方同入时确定有序）
	firstSide := &liveRTASide{
		uid:         opp.uid,
		platform:    opp.platform,
		wireSide:    rtaWireSideFor(opp.platform, opp.uid),
		isFirstPick: true,
	}
	secondSide := &liveRTASide{
		uid:         uid,
		platform:    myPlat,
		wireSide:    rtaWireSideFor(myPlat, uid),
		isFirstPick: false,
	}
	room := &liveRTARoom{
		roomID:        roomID,
		seasonID:      seasonID,
		battleID:      battleID,
		status:        rtaPhaseEnter,
		phaseDeadline: now + rtaEnterRoomTimeoutS,
		systemBans:    append([]int32(nil), res.BanList...),
		sides:         [2]*liveRTASide{firstSide, secondSide},
	}
	c.rooms[roomID] = room
	c.uidToRoom[opp.uid] = roomID
	c.uidToRoom[uid] = roomID

	replyPush = c.buildMatchPushLocked(room, uid, h)
	oppPush := c.buildMatchPushLocked(room, opp.uid, h)
	matchedPushes = append(matchedPushes, rtaPendingPush{
		uid:   opp.uid,
		cmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push),
		body:  oppPush,
	})
	c.mu.Unlock()

	h.syncRoomStateToStore(opp.uid, uid, roomID, rtaPhaseEnter)
	c.emit(matchedPushes)
	log.Printf("[RTA] 300002 双人匹配成功 room=%d first=%d second=%d battleId=%d",
		roomID, firstSide.uid, secondSide.uid, battleID)
	return DomainReply{
		Rsp:    pb.BuildRTAMatchS2C(int32(pb.Err_Success), now),
		Pushes: []DomainPush{{CmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push), Body: replyPush}},
	}
}

func (c *RTACoordinator) findQueueMatchLocked(uid, myScore int32, now int64) int {
	// 优先同分段 [-100, +100]，超过 10s 扩 [-250, +250]，超过 20s 任意等待人类可配（方便测试双端秒配也兼容；若仅两台测试号在等且分数相同也会直接命中 ±100）。
	for _, limit := range []int32{100, 250, 1 << 29} {
		for i, t := range c.queue {
			if t == nil || t.uid == uid {
				continue
			}
			wait := now - t.enterAt
			if limit == 250 && wait < rtaMatchExpandDelayS {
				continue
			}
			if limit > 250 && wait < rtaMatchRelaxAllDelayS {
				continue
			}
			diff := myScore - t.score
			if diff < 0 {
				diff = -diff
			}
			if diff <= limit {
				return i
			}
		}
	}
	return -1
}

func (h *RTAHandler) syncRoomStateToStore(uidA, uidB int32, roomID int64, status int32) {
	for _, u := range []int32{uidA, uidB} {
		if u <= 0 {
			continue
		}
		_, _ = h.store.WithCombat(u, func(cs *model.CombatState, p *model.Player) error {
			rta := storage.EnsureRTALocked(p)
			rta.InRoom = status < rtaPhaseEnd
			if rta.InRoom {
				rta.RoomID = roomID
				rta.RoomStatus = status
			} else {
				rta.RoomID = 0
				rta.RoomStatus = rtaPhaseEnd
			}
			return nil
		})
	}
}

func (h *RTAHandler) liveHandleRTACancelMatch(uid int32) DomainReply {
	c := h.liveCoord()
	c.mu.Lock()
	for i := 0; i < len(c.queue); i++ {
		if c.queue[i].uid == uid {
			c.queue = append(c.queue[:i], c.queue[i+1:]...)
			break
		}
	}
	c.mu.Unlock()
	return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_Success))}
}

func (h *RTAHandler) liveHandleRTAEnterRoom(uid int32, body []byte) DomainReply {
	roomID, err := pb.RTAEnterRoomReq(body)
	if err != nil {
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	now := time.Now().Unix()
	c := h.liveCoord()
	var pushes []rtaPendingPush
	var replyPush []byte

	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || (roomID != 0 && room.roomID != roomID) || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine, other := room.findSide(uid)
	if mine == nil || other == nil {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine.enteredRoom = true
	mine.disconnectedAt = 0
	if room.status == rtaPhaseEnter && mine.enteredRoom && other.enteredRoom {
		room.status = rtaPhaseBan1
		room.phaseDeadline = now + int64(rtaSettingInt("countdownPreBan", rtaPhaseTimeoutS))
		if room.hasBot() {
			c.scheduleBotBPLocked(room, time.Now().UnixMilli())
		}
		p := c.buildRoomPushLocked(room, h)
		replyPush = p
		if !other.isBot {
			pushes = append(pushes, rtaPendingPush{uid: other.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), body: p})
		}
	} else {
		replyPush = c.buildRoomPushLocked(room, h)
	}
	c.mu.Unlock()

	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_Success))}
	if len(replyPush) > 0 {
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: replyPush})
	}
	c.emit(pushes)
	return reply
}

func (h *RTAHandler) liveHandleRTAPreBan(uid int32, body []byte) DomainReply {
	roomID, banIDs, err := pb.RTAPreBanReq(body)
	if err != nil {
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	now := time.Now().Unix()
	c := h.liveCoord()
	var pushes []rtaPendingPush
	var replyPush []byte

	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || room.roomID != roomID || room.status != rtaPhaseBan1 {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	preBanNum := int32(1)
	if h.cfg != nil && room.seasonID > 0 {
		if sc, ok := h.cfg.RTASeason(room.seasonID); ok && sc != nil && sc.PreBanNum > 0 {
			preBanNum = sc.PreBanNum
		}
	}
	if int32(len(banIDs)) != preBanNum {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	for _, id := range banIDs {
		if id <= 0 || h.isTableSystemBanned(room.systemBans, id) {
			c.mu.Unlock()
			return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
		}
		if h.cfg != nil {
			if _, ok := h.cfg.GetArmorGirl(id); !ok {
				c.mu.Unlock()
				return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
			}
		}
	}
	mine, other := room.findSide(uid)
	if mine == nil || other == nil || mine.preBanDone {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine.preBans = append([]int32(nil), banIDs...)
	mine.preBanDone = true

	if mine.preBanDone && other.preBanDone {
		room.status = rtaPhasePick1
		room.phaseDeadline = now + int64(rtaSettingInt("countdownPick", rtaPhaseTimeoutS))
		if room.hasBot() && expectedPickSideIndex(room.status) == room.botSideIndex() {
			c.scheduleBotBPLocked(room, time.Now().UnixMilli())
		} else {
			c.clearBotBPScheduleLocked(room)
		}
		p := c.buildRoomPushLocked(room, h)
		replyPush = p
		if !other.isBot {
			pushes = append(pushes, rtaPendingPush{uid: other.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), body: p})
		}
	} else if other.isBot && !other.preBanDone && room.botBPActAtMs == 0 {
		c.scheduleBotBPLocked(room, time.Now().UnixMilli())
	}
	c.mu.Unlock()

	h.recordRecentPreBans(uid, banIDs)
	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_Success))}
	if len(replyPush) > 0 {
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: replyPush})
	}
	c.emit(pushes)
	return reply
}

func (h *RTAHandler) recordRecentPreBans(uid int32, banTableIDs []int32) {
	if h == nil || h.store == nil || uid <= 0 || len(banTableIDs) == 0 {
		return
	}
	limit := int(rtaSettingInt("recentlyUsed", rtaRecentBanLimit))
	_, _ = h.store.WithCombat(uid, func(cs *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		next := make([]int32, 0, limit+len(banTableIDs))
		for _, id := range banTableIDs {
			if id > 0 && !rtaIntsHas(next, id) {
				next = append(next, id)
			}
		}
		for _, old := range rta.RecentBan {
			if old > 0 && !rtaIntsHas(next, old) {
				next = append(next, old)
			}
		}
		if limit > 0 && len(next) > limit {
			next = next[:limit]
		}
		rta.RecentBan = next
		return nil
	})
}

func (h *RTAHandler) isTableBannedInRoomLocked(room *liveRTARoom, tableID int32) bool {
	if room == nil || tableID <= 0 {
		return true
	}
	checkConflict := func(banned int32) bool {
		if banned == tableID {
			return true
		}
		if h.cfg != nil && h.cfg.AreArmorGirlsSameAGConflict(banned, tableID) {
			return true
		}
		return false
	}
	for _, b := range room.systemBans {
		if checkConflict(b) {
			return true
		}
	}
	for _, s := range room.sides {
		if s == nil {
			continue
		}
		for _, b := range s.preBans {
			if checkConflict(b) {
				return true
			}
		}
		for _, pk := range s.picks {
			if checkConflict(pk.TableID) {
				return true
			}
		}
	}
	return false
}

func (h *RTAHandler) liveHandleRTAPick(uid int32, body []byte) DomainReply {
	roomID, picks, err := pb.RTAPickReq(body)
	if err != nil {
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	now := time.Now().Unix()
	c := h.liveCoord()
	var pushes []rtaPendingPush
	var replyPush []byte

	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || room.roomID != roomID || room.status < rtaPhasePick1 || room.status >= rtaPhaseBan2 {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine, other := room.findSide(uid)
	if mine == nil || other == nil {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	accepted := 0
	for _, pick := range picks {
		if pick == nil || pick.TableID == 0 {
			c.mu.Unlock()
			return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
		}
		turnSideIdx := expectedPickSideIndex(room.status)
		if turnSideIdx < 0 || room.sides[turnSideIdx] == nil || room.sides[turnSideIdx].uid != uid {
			c.mu.Unlock()
			return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
		}
		if len(mine.picks) >= rtaPicksPerSide {
			break
		}
		if rtaPickHas(mine.picks, pick.ID) || h.isTableBannedInRoomLocked(room, pick.TableID) {
			c.mu.Unlock()
			return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
		}
		mine.picks = append(mine.picks, model.RTAPick{
			ID: pick.ID, TableID: pick.TableID, Level: pick.Level, Star: pick.Star,
			Tech: pick.Tech, ExclWeapon: pick.ExclWeapon, Rank: pick.Rank, FashionID: pick.FashionID,
		})
		accepted++
		prevIdx := expectedPickSideIndex(room.status)
		total := len(room.sides[0].picks) + len(room.sides[1].picks)
		if total >= rtaPicksPerSide*2 {
			room.status = rtaPhaseBan2
			room.phaseDeadline = now + int64(rtaSettingInt("countdownBan", rtaPhaseTimeoutS))
		} else {
			room.status = rtaPhasePick1 + int32(total)
			// 仅当行动权易手时重设 30s 倒计时；连选两人的第二选继承剩余倒计时（若快到期给至少 5s 缓冲防丢包）。
			if expectedPickSideIndex(room.status) != prevIdx {
				room.phaseDeadline = now + int64(rtaSettingInt("countdownPick", rtaPhaseTimeoutS))
			} else if room.phaseDeadline < now+5 {
				room.phaseDeadline = now + 5
			}
		}
	}
	if accepted == 0 {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	if room.hasBot() {
		if room.status == rtaPhaseBan2 || expectedPickSideIndex(room.status) == room.botSideIndex() {
			c.scheduleBotBPLocked(room, time.Now().UnixMilli())
		} else {
			c.clearBotBPScheduleLocked(room)
		}
	}
	p := c.buildRoomPushLocked(room, h)
	replyPush = p
	if !other.isBot {
		pushes = append(pushes, rtaPendingPush{uid: other.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), body: p})
	}
	c.mu.Unlock()

	reply := DomainReply{
		Rsp:    pb.BuildRTAErrorS2C(int32(pb.Err_Success)),
		Pushes: []DomainPush{{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: replyPush}},
	}
	c.emit(pushes)
	return reply
}

func (h *RTAHandler) liveHandleRTAPreliminary(uid int32, body []byte) DomainReply {
	pick, err := pb.RTAPreliminaryReq(body)
	if err != nil || pick == nil || pick.TableID <= 0 {
		log.Printf("[RTA] 300018 拒绝非法预选 uid=%d err=%v", uid, err)
		return DomainReply{}
	}
	c := h.liveCoord()
	var oppPush *rtaPendingPush
	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room != nil && room.status >= rtaPhasePick1 && room.status < rtaPhaseBan2 {
		turnSideIdx := expectedPickSideIndex(room.status)
		if turnSideIdx >= 0 && room.sides[turnSideIdx] != nil && room.sides[turnSideIdx].uid == uid {
			if mine, other := room.findSide(uid); mine != nil && other != nil && !other.isBot {
				position := int32(len(mine.picks)) + 1
				if position > rtaPicksPerSide {
					position = rtaPicksPerSide
				}
				oppPush = &rtaPendingPush{
					uid:   other.uid,
					cmdID: int32(pb.CmdEnum_CmdEnum_Preliminary),
					body:  pb.BuildRTAPreliminaryPush(position, pick),
				}
			}
		}
	}
	c.mu.Unlock()
	if oppPush != nil {
		c.emit([]rtaPendingPush{*oppPush})
	}
	// 客户端只在收到对手的 300018 时刷新红方预览槽；自身不靠回包，返回空 DomainReply 避免向自身回推非法/空 agInfo。
	return DomainReply{}
}

func (h *RTAHandler) liveHandleRTABan(uid int32, body []byte) DomainReply {
	roomID, agID, err := pb.RTABanReq(body)
	if err != nil {
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	now := time.Now().Unix()
	c := h.liveCoord()
	var pushes []rtaPendingPush
	var replyPush []byte

	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || room.roomID != roomID || room.status != rtaPhaseBan2 {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine, other := room.findSide(uid)
	if mine == nil || other == nil || mine.ban2Done {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	if !rtaPickHas(other.picks, agID) {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine.ban2TargetGUID = agID
	mine.ban2Done = true

	if mine.ban2Done && other.ban2Done {
		markPickBanned(other.picks, mine.ban2TargetGUID)
		markPickBanned(mine.picks, other.ban2TargetGUID)
		room.status = rtaPhaseTrim
		room.phaseDeadline = now + int64(rtaSettingInt("countdownSet", rtaPhaseTimeoutS))
		if room.hasBot() {
			c.scheduleBotBPLocked(room, time.Now().UnixMilli())
		}
		p := c.buildRoomPushLocked(room, h)
		replyPush = p
		if !other.isBot {
			pushes = append(pushes, rtaPendingPush{uid: other.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), body: p})
		}
	} else if other.isBot && !other.ban2Done && room.botBPActAtMs == 0 {
		c.scheduleBotBPLocked(room, time.Now().UnixMilli())
	}
	c.mu.Unlock()

	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_Success))}
	if len(replyPush) > 0 {
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: replyPush})
	}
	c.emit(pushes)
	return reply
}

func (h *RTAHandler) liveHandleRTAChangePosition(uid int32, body []byte) DomainReply {
	roomID, agIDs, err := pb.RTAChangePositionReq(body)
	if err != nil {
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	now := time.Now().Unix()
	c := h.liveCoord()
	var pushes []rtaPendingPush
	var replyPushes []DomainPush

	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || room.roomID != roomID || room.status != rtaPhaseTrim {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	mine, other := room.findSide(uid)
	if mine == nil || other == nil || mine.trimDone {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	if len(agIDs) == 0 || len(agIDs) > rtaPicksPerSide {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	for _, id := range agIDs {
		pk := rtaFindPick(mine.picks, id)
		if pk == nil || pk.IsBan {
			c.mu.Unlock()
			return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
		}
	}
	mine.battleOrder = append([]int32(nil), agIDs...)
	mine.trimDone = true

	var otherSyncUID int32
	if mine.trimDone && other.trimDone {
		if other.isBot {
			if other.botSrc == nil {
				other.botSrc = rtaBotBuildSquadSource(other.botProfile, other.picks)
			}
			if other.botProfile != nil {
				c.recordBotHistoryLocked(mine.uid, other.botProfile.Strategy, other.botProfile.Name, other.picks, mine.picks)
			}
		}
		if !other.isBot {
			otherSyncUID = other.uid
		}
		c.clearBotBPScheduleLocked(room)
		room.status = rtaPhaseStart
		room.phaseDeadline = now + int64(rtaSettingInt("battleLoadingTime", rtaBattleLoadTimeoutS))
		startBody := c.buildRoomPushLocked(room, h)
		room.status = rtaPhaseMain
		mainBody := c.buildRoomPushLocked(room, h)
		replyPushes = append(replyPushes,
			DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: startBody},
			DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: mainBody},
		)
		if !other.isBot {
			pushes = append(pushes,
				rtaPendingPush{uid: other.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), body: startBody},
				rtaPendingPush{uid: other.uid, cmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), body: mainBody},
			)
		}
	} else if other.isBot && !other.trimDone && room.botBPActAtMs == 0 {
		c.scheduleBotBPLocked(room, time.Now().UnixMilli())
	}
	c.mu.Unlock()

	if len(replyPushes) > 0 {
		h.syncRoomStateToStore(uid, otherSyncUID, roomID, rtaPhaseMain)
	}
	reply := DomainReply{
		Rsp:    pb.BuildRTAErrorS2C(int32(pb.Err_Success)),
		Pushes: replyPushes,
	}
	c.emit(pushes)
	return reply
}

func (h *RTAHandler) liveHandleRTAExpression(uid int32, body []byte) DomainReply {
	name, err := pb.RTAExpressionReq(body)
	if err != nil {
		return DomainReply{Rsp: pb.BuildRTAExpressionS2C("", "")}
	}
	sideStr := rtaWireSideFor("", uid)
	if rta, _ := h.rtaSnapshot(uid); rta != nil && rta.Platform != "" {
		sideStr = rtaWireSideFor(rta.Platform, uid)
	}
	c := h.liveCoord()
	var pushes []rtaPendingPush
	c.mu.Lock()
	if rid, ok := c.uidToRoom[uid]; ok {
		if room := c.rooms[rid]; room != nil && room.status < rtaPhaseEnd {
			if mine, other := room.findSide(uid); mine != nil {
				sideStr = mine.wireSide
				if other != nil && !other.isBot {
					pushes = append(pushes, rtaPendingPush{
						uid:   other.uid,
						cmdID: int32(pb.CmdEnum_CmdEnum_RTAExpression),
						body:  pb.BuildRTAExpressionS2C(name, sideStr),
					})
				} else if other != nil && other.isBot && c.humanLikePacing &&
					room.battle != nil && room.battle.loaded[0] && room.battle.loaded[1] && !room.battle.settled &&
					room.battle.botEmoteCount < 2 {
					// 拟人模式下礼貌回应玩家表情（单局上限 2 条，使用合法配表表情名 rta_emoji_1001..1013）
					room.battle.botEmoteCount++
					replyEmoji := "rta_emoji_1001"
					if room.battle.botEmoteCount == 2 {
						replyEmoji = "rta_emoji_1004"
					}
					pushes = append(pushes, rtaPendingPush{
						uid:   mine.uid,
						cmdID: int32(pb.CmdEnum_CmdEnum_RTAExpression),
						body:  pb.BuildRTAExpressionS2C(replyEmoji, other.wireSide),
					})
				}
			}
		}
	}
	c.mu.Unlock()
	c.emit(pushes)
	return DomainReply{Rsp: pb.BuildRTAExpressionS2C(name, sideStr)}
}

func (h *RTAHandler) liveHandleRTAReconnect(uid int32) DomainReply {
	now := time.Now().Unix()
	c := h.liveCoord()
	c.mu.Lock()
	rid := c.uidToRoom[uid]
	room := c.rooms[rid]
	if room == nil || room.status >= rtaPhaseEnd {
		c.mu.Unlock()
		return DomainReply{Rsp: pb.BuildRTAReconnectS2C(0, 0)}
	}
	if side, _ := room.findSide(uid); side != nil {
		side.disconnectedAt = 0
	}
	push := c.buildRoomPushLocked(room, h)
	c.mu.Unlock()
	// 客户端 UIRTABanPickCtrl.lua:1208-1210 计算倒计时为 room.timeout - reconnect.time，
	// room.timeout 是阶段截止 Unix 时间戳，因此 time 必须传服务端当前 Unix 时间戳 now。
	reply := DomainReply{Rsp: pb.BuildRTAReconnectS2C(1, int32(now))}
	if len(push) > 0 {
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: push})
	}
	return reply
}

func (c *RTACoordinator) buildMatchPushLocked(room *liveRTARoom, targetUID int32, h *RTAHandler) []byte {
	mine, opp := room.findSide(targetUID)
	if mine == nil || opp == nil {
		return nil
	}
	selfCard := h.buildRTASidePlayerCard(mine)
	oppCard := h.buildRTASidePlayerCard(opp)
	host, _ := rtaBattleEndpoint(targetUID)
	return pb.BuildRTAMatchPush(int32(pb.Err_Success), selfCard, oppCard, host, room.sides[0].uid, room.roomID)
}

func (c *RTACoordinator) buildRoomPushLocked(room *liveRTARoom, h *RTAHandler) []byte {
	if room == nil {
		return nil
	}
	players := make([]*pb.RTARoomPlayer, 0, 2)
	for _, s := range room.sides {
		if s == nil {
			continue
		}
		done := false
		switch {
		case room.status == rtaPhaseBan1:
			done = s.preBanDone
		case room.status >= rtaPhasePick1 && room.status < rtaPhaseBan2:
			done = expectedPickSideIndex(room.status) >= 0 && room.sides[expectedPickSideIndex(room.status)].uid != s.uid
		case room.status == rtaPhaseBan2:
			done = s.ban2Done
		case room.status >= rtaPhaseTrim:
			done = s.trimDone
		}
		var battleList []*pb.RTAAgFormation
		if len(s.battleOrder) > 0 {
			battleList = h.rtaFormationsForSide(s)
		}
		players = append(players, &pb.RTARoomPlayer{
			Player:      h.buildRTASidePlayerCard(s),
			BanList:     append([]int32(nil), s.preBans...),
			PickList:    rtaPicksPB(s.picks, nil),
			BattleList:  battleList,
			IsFirstPick: s.isFirstPick,
			IsDone:      done,
		})
	}
	return pb.BuildRTARoomPush(room.roomID, room.status, room.systemBans, players, int32(room.phaseDeadline))
}

func rtaFindPick(picks []model.RTAPick, id int32) *model.RTAPick {
	for i := range picks {
		if picks[i].ID == id {
			return &picks[i]
		}
	}
	return nil
}
