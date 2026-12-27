package network

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/handler"
	"server/logging"
	"server/model"
	"server/pb"
	"server/storage"
)

// TCPServer represents the game socket server (Chat / Battle / RTA)
type TCPServer struct {
	addr     string
	store    *storage.Store
	listener net.Listener
	wg       sync.WaitGroup
	quit     chan struct{}

	// connMu/conns/stopping/stopOnce 是 Stop 有界停止的所有权登记表（t53）：
	// acceptLoop 接受的每条 raw conn 在生成 worker 前必须登记；
	// Stop 先置 stopping 再快照关闭全部 conn（解除 Read 阻塞）后 Wait。
	connMu   sync.Mutex
	conns    map[net.Conn]struct{}
	stopping bool
	stopOnce sync.Once

	handlerSet

	// Short aliases retained for existing TCP handlers and package tests.
	m03    *handler.M03Domain
	m04    *handler.M04Domain
	m08    *handler.M08Domain
	m12    *handler.ActivityM12Handler
	mGuild *handler.GuildHandler
	combat *handler.CombatDomain
	pass   *handler.PassHandler
	actExt *handler.ActivityExtHandler

	// roleMu / liveGame 是 5001 判型的依据（t84，档案§1 规则②）：
	// token -> 当前存活的 game(1) 连接数。同 token 第二条连接即 chat(3)。
	// battle(2) 由 temp session / 活跃 BattleSession 判定，不占用计数。
	roleMu   sync.Mutex
	liveGame map[string]int

	// promotionMu owns the gateway-side lifetimes for the HTTP-10002 ->
	// TCP-push handoff. The Store flag is shared with HTTPGateway, while these
	// reference counts ensure one stale TCP connection cannot clear a marker
	// still needed by another live connection for the same uid.
	promotionMu       sync.Mutex
	promotionUIDConns map[int32]int
	promotionStateUID map[*tcpConnState]int32

	// chatMu / chatConns 是 5006 广播目标注册表（t98 S3，档案§6-S3
	// 「per-uid 聊天连接注册表」）：uid -> 该 uid 的 chat(3) 连接与
	// 当前世界频道。5001 判型为 chat 时登记，5005-chat 切频道时更新，
	// 连接关闭/同连接改判其它身份时注销。
	chatMu    sync.Mutex
	chatConns map[int32]*chatConnReg

	// NP-18: bounded asynchronous chat broadcast queue and worker pool so a single
	// stalled/slow connection never blocks the sender or other healthy chat clients.
	broadcastMu          sync.Mutex
	broadcastCh          chan chatBroadcastJob
	broadcastClosed      bool
	broadcastWG          sync.WaitGroup
	broadcastPending     sync.WaitGroup
	broadcastDropWarnSec atomic.Int64
	broadcastDropped     atomic.Uint64

	// rtaMu / rtaConns 记录每个在线 uid 当前的 RTA/RTA战斗 TCP 连接，用于跨连接异步推送。
	rtaMu    sync.Mutex
	rtaConns map[int32]*rtaConnReg

	// guildConnMu / guildConns 记录每个 uid 当前所有活跃非 RTA 连接（serverType 1..3），
	// 用于跨玩家实时推送 10011 PlayerChangeInfo.GuildPlayer。
	guildConnMu sync.Mutex
	guildConns  map[int32]map[net.Conn]*tcpConnState

	// GM 主动通知按已认证连接登记。每个会话只有一个有界 worker，
	// dispatch 与主动推送共用 tcpConnState.gmLive.opMu。
	gmLiveMu       sync.Mutex
	gmLiveSessions map[int32]map[*gmLiveSession]struct{}

	// sectionObsMu / sectionObs 是**只读观测设施**（P1 缺口 G1 的路径探针）：
	// 记录每个连接最近一次 EnterSection 的「内容来源」与后续事件游标，
	// 让守护测试能断言「序章到底走了旧硬编码路径还是配表路径」。
	//
	// 它**不参与任何业务判断**，也不改变任何协议输出：只是把已经算出来的
	// sectionContent.fromConfig / state.currentEventID 抄一份出来给测试看。
	// key = 远端地址字符串（客户端视角的 conn.LocalAddr()）。
	sectionObsMu sync.RWMutex
	sectionObs   map[string]SectionSourceObservation

	// combatEngineMu / combatEngines 提供活跃战斗引擎的测试观测/操作探针。
	combatEngineMu sync.RWMutex
	combatEngines  map[int32]*combat.CombatEngine

	// offlineMOH 管理 3011 离线代理作战的后台托管协程（可与 HTTPGateway 共享同一实例）。
	offlineMOHMu sync.RWMutex
	offlineMOH   *OfflineMOHManager

	// onlineMetaMu protects connMeta (per-connection metadata for GM online
	// player inspection and safe admin kick). Leaf lock: never acquire Store,
	// CombatEngine, RTA, or conn.Close() while holding onlineMetaMu.
	onlineMetaMu sync.RWMutex
	connMeta     map[net.Conn]*tcpConnMeta
	connSeq      atomic.Uint64

	// metrics collects lightweight per-CmdID latency and connection counters.
	metrics *RuntimeMetrics
}

// GMOnlinePlayer is a thread-safe point-in-time snapshot of an online player
// exposed to the GM dashboard and player management console.
type GMOnlinePlayer struct {
	UID             int32  `json:"uid"`
	RemoteAddr      string `json:"remoteAddr"`
	ConnectedAtUnix int64  `json:"connectedAtUnix"`
	LastActiveUnix  int64  `json:"lastActiveUnix"`
	OnlineSeconds   int64  `json:"onlineSeconds"`
	LastCmdID       int32  `json:"lastCmdId"`
	InBattle        bool   `json:"inBattle"`
	BattleKind      string `json:"battleKind"`
	BattleID        int32  `json:"battleId"`
	SessionID       string `json:"sessionId"`
}

type tcpConnMeta struct {
	conn         net.Conn
	state        *tcpConnState
	sessionID    string
	remoteAddr   string
	uid          int32
	token        string
	serverType   int32
	connectedAt  time.Time
	lastActiveAt time.Time
	lastCmdID    int32
	inBattle     bool
	battleType   int32
	battleID     int32
	playSession  string
	kickReason   string
}

// SectionSourceObservation 是一次 EnterSection 的**内容来源观测**（只读）。
//
// FromConfig == true  -> 内容由 buildSectionContent 从 MapData/MapeventData 配表算出；
// FromConfig == false -> 内容来自序章硬编码 prologueSectionContent。
//
// 背景：配表路径对序章算出的值**恰好等于**旧硬编码值（mapEnter=101 == 旧
// curXY=101；AllWawe=2 == 旧 2），所以纯「值断言」分不出「序章走了旧路径」与
// 「序章被灰度门控放行进了配表路径」。把「走了哪条路径」显式化，盲区才被堵住。
type SectionSourceObservation struct {
	// SectionID 是这次 EnterSection 实际生效的关卡 id。
	SectionID int32
	// FromConfig 是内容来源标记（见上）。
	FromConfig bool
	// CurrentEventID 是事件游标：序章必须恒为 0（走 curXY 坐标兜底）。
	CurrentEventID int32
	// CurXY / AllWawe 是这次下发的坐标与总波次（便于测试做值对照）。
	CurXY   int32
	AllWawe int32

	// FightCount 是本连接已处理过的 FightStart 次数（用于「连续两次 battleId 相同」）。
	FightCount int
	// LastFightBattleID 是最近一次 FightStart 下发的 battleId 字符串。
	LastFightBattleID string
	// LastFightFromEvent 表示最近一次 FightStart 的 battleId 是否来自事件游标。
	// 序章必须为 false（走 curXY 坐标兜底）。
	LastFightFromEvent bool
}

// NewTCPServer creates a new TCPServer
func NewTCPServer(addr string, store *storage.Store) *TCPServer {
	hs := newHandlerSet(store)
	s := &TCPServer{
		addr:              addr,
		store:             store,
		quit:              make(chan struct{}),
		handlerSet:        hs,
		m03:               hs.m03Handler,
		m04:               hs.m04Handler,
		m08:               hs.m08Handler,
		m12:               hs.m12Handler,
		mGuild:            hs.mGuildHandler,
		combat:            hs.mCombatHandler,
		pass:              hs.passHandler,
		actExt:            hs.activityExtHandler,
		conns:             make(map[net.Conn]struct{}),
		liveGame:          make(map[string]int),
		promotionUIDConns: make(map[int32]int),
		promotionStateUID: make(map[*tcpConnState]int32),
		chatConns:         make(map[int32]*chatConnReg),
		rtaConns:          make(map[int32]*rtaConnReg),
		guildConns:        make(map[int32]map[net.Conn]*tcpConnState),
		gmLiveSessions:    make(map[int32]map[*gmLiveSession]struct{}),
		sectionObs:        make(map[string]SectionSourceObservation),
		combatEngines:     make(map[int32]*combat.CombatEngine),
		offlineMOH:        NewOfflineMOHManager(store),
		connMeta:          make(map[net.Conn]*tcpConnMeta),
		metrics:           DefaultRuntimeMetrics(),
	}
	s.combat.RTA.EnableLiveTwoPlayer(s.pushToRTAUID)
	registerGuildPushServer(store, s)
	return s
}

// OfflineMOHManager 返回当前 TCPServer 绑定的离线代理作战托管器。
func (s *TCPServer) OfflineMOHManager() *OfflineMOHManager {
	if s == nil {
		return nil
	}
	s.offlineMOHMu.RLock()
	defer s.offlineMOHMu.RUnlock()
	return s.offlineMOH
}

// SetOfflineMOHManager 替换 TCPServer 的离线代理托管器（用于在 apprun 或单测中与 HTTPGateway 共享同一实例）。
func (s *TCPServer) SetOfflineMOHManager(mgr *OfflineMOHManager) {
	if s == nil {
		return
	}
	s.offlineMOHMu.Lock()
	old := s.offlineMOH
	s.offlineMOH = mgr
	s.offlineMOHMu.Unlock()
	if old != nil && old != mgr {
		old.StopAll()
	}
}

// registerCombatEngine 登记/注销某 uid 的活动战斗引擎。
func (s *TCPServer) registerCombatEngine(uid int32, eng *combat.CombatEngine) {
	if s == nil || uid <= 0 {
		return
	}
	s.combatEngineMu.Lock()
	defer s.combatEngineMu.Unlock()
	if s.combatEngines == nil {
		s.combatEngines = make(map[int32]*combat.CombatEngine)
	}
	if eng != nil {
		s.combatEngines[uid] = eng
	} else {
		delete(s.combatEngines, uid)
	}
}

// unregisterCombatEngine uses pointer ownership so an old connection closing
// cannot delete the engine installed by a newer connection for the same uid.
func (s *TCPServer) unregisterCombatEngine(uid int32, eng *combat.CombatEngine) {
	if s == nil || uid <= 0 || eng == nil {
		return
	}
	s.combatEngineMu.Lock()
	defer s.combatEngineMu.Unlock()
	if current, ok := s.combatEngines[uid]; ok && current == eng {
		delete(s.combatEngines, uid)
	}
}

// ActiveCombatEngineByUID 返回某 UID 当前活跃在 TCP 连接上的战斗引擎（测试探针）。
func (s *TCPServer) ActiveCombatEngineByUID(uid int32) *combat.CombatEngine {
	if s == nil || uid <= 0 {
		return nil
	}
	s.combatEngineMu.RLock()
	defer s.combatEngineMu.RUnlock()
	return s.combatEngines[uid]
}

// SectionObservationForRemote 返回某个客户端连接最近一次 EnterSection /
// FightStart 的**内容来源观测**。ok=false 表示该连接还没有观测记录。
//
// remoteAddr 必须是**服务端视角**的远端地址：服务端记的是 conn.RemoteAddr()
// （= 客户端的 ephemeral 端口），客户端侧用 conn.LocalAddr().String() 即可对上。
//
// 本函数是纯只读探针：不改变任何会话状态、不参与任何业务判断。
func (s *TCPServer) SectionObservationForRemote(remoteAddr string) (SectionSourceObservation, bool) {
	s.sectionObsMu.RLock()
	defer s.sectionObsMu.RUnlock()
	obs, ok := s.sectionObs[remoteAddr]
	return obs, ok
}

// recordSectionObservation 抄一份只读观测事实（内容来源 + 事件游标）。
//
// 这是缺口 G1 的观测点：它只**记录**已经算出来的事实，不影响任何行为。
func (s *TCPServer) recordSectionObservation(remoteAddr string, mutate func(*SectionSourceObservation)) {
	if s == nil || remoteAddr == "" || mutate == nil {
		return
	}
	s.sectionObsMu.Lock()
	defer s.sectionObsMu.Unlock()
	if s.sectionObs == nil {
		s.sectionObs = make(map[string]SectionSourceObservation)
	}
	obs := s.sectionObs[remoteAddr]
	mutate(&obs)
	s.sectionObs[remoteAddr] = obs
}

// clearSectionObservation removes the observation row owned by one connection.
func (s *TCPServer) clearSectionObservation(remoteAddr string) {
	if s == nil || remoteAddr == "" {
		return
	}
	s.sectionObsMu.Lock()
	delete(s.sectionObs, remoteAddr)
	s.sectionObsMu.Unlock()
}

// Start starts listening on TCP socket
func (s *TCPServer) Start() error {
	_, err := s.startInternal(false, 0, 0, nil)
	return err
}

// StartWithFallback starts listening on the configured TCP address, retrying transient
// port-release races and optionally falling back to fallbackPorts if primary bind fails.
func (s *TCPServer) StartWithFallback(
	allowFallback bool,
	primaryRetries int,
	retryDelay time.Duration,
	fallbackPorts []int,
) (actualPort int, fellBack bool, err error) {
	res, err := s.startInternal(allowFallback, primaryRetries, retryDelay, fallbackPorts)
	return res.actualPort, res.fellBack, err
}

func (s *TCPServer) startInternal(
	allowFallback bool,
	primaryRetries int,
	retryDelay time.Duration,
	fallbackPorts []int,
) (listenBindResult, error) {
	res, err := listenTCPWithRetryAndFallback(s.addr, allowFallback, primaryRetries, retryDelay, fallbackPorts)
	if err != nil {
		return res, fmt.Errorf("failed to listen on %s: %w", s.addr, err)
	}
	l := res.listener
	s.connMu.Lock()
	if s.stopping || s.listener != nil {
		s.connMu.Unlock()
		_ = l.Close()
		return listenBindResult{}, fmt.Errorf("TCP server is stopped or already started")
	}
	s.listener = l
	s.addr = l.Addr().String()

	s.wg.Add(2)
	s.connMu.Unlock()
	if res.fellBack {
		log.Printf("[TCP] WARN primary %d busy (%v); fell back to port %d", res.configuredPort, res.primaryErr, res.actualPort)
	}
	go s.acceptLoop()
	go s.monitorGMOperations()
	return res, nil
}

// Stop 停止服务器：t53 语义：先停止接纳并关闭所有所属连接
// （解除 ReadTCPPacket 阻塞），再等待协程退出。重复/并发 Stop 安全返回。
func (s *TCPServer) Stop() error {
	s.stopOnce.Do(func() {
		s.connMu.Lock()
		s.stopping = true
		close(s.quit)
		if s.listener != nil {
			s.listener.Close()
		}
		for c := range s.conns {
			c.Close()
		}
		s.connMu.Unlock()
		s.closeGMLiveSessions()
		unregisterGuildPushServer(s.store, s)
		if s.combat != nil && s.combat.RTA != nil {
			s.combat.RTA.Stop()
		}
	})
	s.wg.Wait()
	if mgr := s.OfflineMOHManager(); mgr != nil {
		mgr.StopAll()
	}
	s.stopChatBroadcasts()
	return nil
}

func (s *TCPServer) metricsOrDefault() *RuntimeMetrics {
	if s != nil && s.metrics != nil {
		return s.metrics
	}
	return DefaultRuntimeMetrics()
}

// ActiveConnCount returns the number of currently tracked TCP connections on this server.
func (s *TCPServer) ActiveConnCount() int {
	if s == nil {
		return 0
	}
	s.connMu.Lock()
	n := len(s.conns)
	s.connMu.Unlock()
	return n
}

// admitConn 在生成 worker 前原子完成停止门闩检查+并发上限检查+登记+wg.Add。
// 返回 false 表示 Stop 已开始或达到最大并发连接上限，调用方必须直接关闭 conn 且不生成 worker。
// 保证：所有 wg.Add 均发生在 stopping 置位之前（持锁判断），
// 不可能在 Wait 开始后新增未计入的 worker（Add 与 Wait 不互斥引起 panic）。
func (s *TCPServer) admitConn(c net.Conn) bool {
	s.connMu.Lock()
	defer s.connMu.Unlock()
	if s.stopping {
		return false
	}
	if s.conns == nil {
		s.conns = make(map[net.Conn]struct{})
	}
	if maxConns := resolveMaxTCPConns(); maxConns > 0 && len(s.conns) >= maxConns {
		s.metricsOrDefault().RecordTCPRejected()
		log.Printf("[TCP] WARN max connections reached (active=%d max=%d), rejecting %s",
			len(s.conns), maxConns, remoteAddrString(c))
		return false
	}
	s.conns[c] = struct{}{}
	s.wg.Add(1)
	s.metricsOrDefault().IncTCPConn()
	return true
}

// untrackConn 注销已退出的连接。conn.Close 幂等，可与 Stop 快照关闭重叠。
func (s *TCPServer) untrackConn(c net.Conn) {
	s.connMu.Lock()
	_, existed := s.conns[c]
	delete(s.conns, c)
	s.connMu.Unlock()
	if existed {
		s.metricsOrDefault().DecTCPConn()
	}
}

// Addr returns the listener address
func (s *TCPServer) Addr() net.Addr {
	if s.listener != nil {
		return s.listener.Addr()
	}
	return nil
}

func (s *TCPServer) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			select {
			case <-s.quit:
				return
			default:
				log.Printf("[TCP] Accept error: %v", err)
				return
			}
		}

		conn = newTCPWriteConn(conn, tcpConnWriteTimeout)
		if !s.admitConn(conn) {
			// 停止门闩已立：该 conn 已被 Stop 接管取消，直接关闭不生成 worker。
			conn.Close()
			continue
		}
		go s.serveConn(conn)
	}
}

func (s *TCPServer) serveConn(conn net.Conn) {
	state := &tcpConnState{}
	live := s.startGMLiveSession(conn, state)
	defer s.wg.Done()
	defer s.untrackConn(conn)
	defer func() {
		_ = conn.Close()
		live.close()
	}()
	defer func() {
		if panicValue := recover(); panicValue != nil {
			log.Printf("[PANIC][TCP] connection worker panicked remote=%s err=%v\n%s",
				remoteAddrString(conn), panicValue, debug.Stack())
		}
	}()
	s.handleConn(conn, state)
}

// registerGameConn 登记一条存活的 game(1) 连接（5001 判型规则③）。
func (s *TCPServer) registerGameConn(token string) {
	if s == nil || token == "" {
		return
	}
	s.roleMu.Lock()
	defer s.roleMu.Unlock()
	if s.liveGame == nil {
		s.liveGame = make(map[string]int)
	}
	s.liveGame[token]++
}

// unregisterGameConn 注销一条 game(1) 连接（连接关闭 / 同连接重登时）。
// 非 game 连接与空 token 直接跳过，保证计数只反映当前 game 连接数。
func (s *TCPServer) unregisterGameConn(token string, serverType int32) {
	if s == nil || token == "" || serverType != 1 {
		return
	}
	s.roleMu.Lock()
	defer s.roleMu.Unlock()
	if remaining := s.liveGame[token] - 1; remaining > 0 {
		s.liveGame[token] = remaining
	} else {
		delete(s.liveGame, token)
	}
}

// hasLiveGameConn 同 token 是否已有存活 game 连接（5001 判型规则②）。
func (s *TCPServer) hasLiveGameConn(token string) bool {
	if s == nil || token == "" {
		return false
	}
	s.roleMu.Lock()
	defer s.roleMu.Unlock()
	return s.liveGame[token] > 0
}

// bindPromotionIdentity associates a state pointer with its accepted uid.
// Re-login on the same uid keeps the existing handoff; switching uid transfers
// ownership and clears the old Store marker only when its last connection is
// gone.
func (s *TCPServer) bindPromotionIdentity(state *tcpConnState, uid int32) {
	if s == nil || state == nil || uid <= 0 {
		return
	}
	s.promotionMu.Lock()
	oldUID := s.promotionStateUID[state]
	if oldUID == uid {
		s.promotionMu.Unlock()
		return
	}
	if s.promotionUIDConns == nil {
		s.promotionUIDConns = make(map[int32]int)
	}
	if s.promotionStateUID == nil {
		s.promotionStateUID = make(map[*tcpConnState]int32)
	}
	clearUID := int32(0)
	if oldUID > 0 {
		if remaining := s.promotionUIDConns[oldUID] - 1; remaining > 0 {
			s.promotionUIDConns[oldUID] = remaining
		} else {
			delete(s.promotionUIDConns, oldUID)
			clearUID = oldUID
		}
	}
	s.promotionStateUID[state] = uid
	s.promotionUIDConns[uid]++
	s.promotionMu.Unlock()

	if clearUID > 0 && s.store != nil {
		s.store.ForgetLoginInfoServed(clearUID)
	}
}

// releasePromotionIdentity disconnects one state from its uid and clears the
// HTTP handoff when the gateway no longer has any TCP identity for that uid.
func (s *TCPServer) releasePromotionIdentity(state *tcpConnState) {
	if s == nil || state == nil {
		return
	}
	s.promotionMu.Lock()
	uid := s.promotionStateUID[state]
	delete(s.promotionStateUID, state)
	if uid <= 0 {
		s.promotionMu.Unlock()
		return
	}
	if remaining := s.promotionUIDConns[uid] - 1; remaining > 0 {
		s.promotionUIDConns[uid] = remaining
		s.promotionMu.Unlock()
		return
	}
	delete(s.promotionUIDConns, uid)
	s.promotionMu.Unlock()

	if s.store != nil {
		s.store.ForgetLoginInfoServed(uid)
	}
}

func remoteAddrString(conn net.Conn) string {
	if conn == nil || conn.RemoteAddr() == nil {
		return ""
	}
	return conn.RemoteAddr().String()
}

// detachConnSession unregisters all per-login session registrations owned by
// (conn, state) without closing the underlying connection. Shared by
// prepareSocketLogin (same-connection relogin) and cleanupConnSession (disconnect).
func (s *TCPServer) detachConnSession(conn net.Conn, state *tcpConnState) {
	if s == nil || state == nil {
		return
	}
	s.unregisterGameConn(state.token, state.serverType)
	s.unregisterChatConn(state.uid, conn)
	s.unregisterGuildConn(state.uid, conn)
	s.unregisterRTAConn(state.uid, conn)
	s.unregisterCombatEngine(state.uid, state.combatEngine)
	s.gmPresenceRemove(state)
	s.clearSectionObservation(remoteAddrString(conn))
	clearWorldBossRelayTeams(state)
	clearNonTurnSupportState(state)
}

// cleanupConnSession is the single disconnect cleanup path for handleConn.
// It cancels per-session timers, unregisters connection metadata and all
// per-session registries, releases the HTTP->TCP handoff, and logs disconnect.
func (s *TCPServer) cleanupConnSession(conn net.Conn, state *tcpConnState, sessionID, remoteAddr string, connectedAt time.Time, disconnectReason string) {
	if state != nil {
		state.cancelSession()
	}
	if s == nil {
		return
	}
	metaCopy, _ := s.unregisterConnMeta(conn)
	finalReason := disconnectReason
	if metaCopy.kickReason != "" {
		finalReason = "kick:" + metaCopy.kickReason
	}
	durMS := time.Since(connectedAt).Milliseconds()
	uid := int32(0)
	serverType := int32(0)
	if state != nil {
		uid = state.uid
		serverType = state.serverType
	}
	if finalReason == "eof" || finalReason == "server_shutdown" || strings.HasPrefix(finalReason, "kick:") {
		log.Printf("[TCP][SESSION] disconnect uid=%d server_type=%d session=%s remote=%s duration_ms=%d reason=%q",
			uid, serverType, sessionID, remoteAddr, durMS, finalReason)
	} else {
		log.Printf("[WARN][TCP][SESSION] disconnect uid=%d server_type=%d session=%s remote=%s duration_ms=%d reason=%q",
			uid, serverType, sessionID, remoteAddr, durMS, finalReason)
	}
	s.detachConnSession(conn, state)
	s.releasePromotionIdentity(state)
	// 战斗 TCP（serverType != 3 聊天、!= 4/5 RTA）断开时，若玩家已开启 3011 离线继续且
	// 当前存在未封存代理作战会话，则把后续轮次交接给服务端后台托管继续推进。
	if uid > 0 && serverType != 3 && serverType != 4 && serverType != 5 {
		if mgr := s.OfflineMOHManager(); mgr != nil {
			mgr.MaybeStartOnDisconnect(uid, finalReason)
		}
	}
}

// prepareSocketLogin detaches the previous identity before the login packet is
// resolved. The fresh tcpConnState keeps only the gateway worker pointer, so a
// rejected account switch cannot make the later connection-close defer
// unregister a token or engine that belongs to the new identity.
func (s *TCPServer) prepareSocketLogin(conn net.Conn, state *tcpConnState) {
	if s == nil || state == nil {
		return
	}
	state.rotateSessionDone()
	s.detachConnSession(conn, state)
	s.resetConnMetaIdentity(conn)
	state.resetForRelogin()
}

// chatConnReg 是一个 uid 的聊天连接登记项（t98 S3 广播目标）。
type chatConnReg struct {
	conn          net.Conn
	state         *tcpConnState
	worldChannel  int32
	gmMailPending bool
}

type chatBroadcastTarget struct {
	conn  net.Conn
	state *tcpConnState
}

// registerChatConn 登记/替换某 uid 的 chat(3) 连接。同 uid 旧连接被
// 直接覆盖（断线重连的新连接接管广播目标）。
func (s *TCPServer) registerChatConn(uid int32, conn net.Conn, worldChannel int32) {
	s.registerChatConnWithState(uid, conn, nil, worldChannel)
}

func (s *TCPServer) registerChatConnWithState(uid int32, conn net.Conn, state *tcpConnState, worldChannel int32) {
	if s == nil || uid == 0 || conn == nil {
		return
	}
	if state == nil {
		state = &tcpConnState{}
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if s.chatConns == nil {
		s.chatConns = make(map[int32]*chatConnReg)
	}
	s.chatConns[uid] = &chatConnReg{conn: conn, state: state, worldChannel: worldChannel}
}

// unregisterChatConn 注销某 uid 的聊天登记；conn 不匹配（uid 已换到
// 新连接）时不动，避免新连接被旧连接的关闭事件误删。
func (s *TCPServer) unregisterChatConn(uid int32, conn net.Conn) {
	if s == nil || uid == 0 || conn == nil {
		return
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if reg, ok := s.chatConns[uid]; ok && reg.conn == conn {
		delete(s.chatConns, uid)
	}
}

type rtaConnReg struct {
	conn  net.Conn
	state *tcpConnState
}

func (s *TCPServer) registerRTAConn(uid int32, conn net.Conn, state *tcpConnState) {
	if s == nil || uid <= 0 || conn == nil {
		return
	}
	s.rtaMu.Lock()
	if s.rtaConns == nil {
		s.rtaConns = make(map[int32]*rtaConnReg)
	}
	s.rtaConns[uid] = &rtaConnReg{conn: conn, state: state}
	s.rtaMu.Unlock()
	if s.combat != nil && s.combat.RTA != nil {
		s.combat.RTA.OnConnReconnected(uid)
	}
}

func (s *TCPServer) unregisterRTAConn(uid int32, conn net.Conn) {
	if s == nil || uid <= 0 || conn == nil {
		return
	}
	removed := false
	s.rtaMu.Lock()
	if reg, ok := s.rtaConns[uid]; ok && reg.conn == conn {
		delete(s.rtaConns, uid)
		removed = true
	}
	s.rtaMu.Unlock()
	if removed && s.combat != nil && s.combat.RTA != nil {
		s.combat.RTA.OnConnDisconnected(uid)
	}
}

func (s *TCPServer) pushToRTAUID(uid int32, cmdID int32, body []byte) bool {
	if s == nil || uid <= 0 || len(body) == 0 {
		return false
	}
	s.rtaMu.Lock()
	reg := s.rtaConns[uid]
	s.rtaMu.Unlock()
	if reg == nil || reg.conn == nil {
		return false
	}
	if _, err := writeTCPPacket(reg.conn, reg.state, cmdID, body); err != nil {
		return false
	}
	return true
}

func (s *TCPServer) registerGuildConn(uid int32, conn net.Conn, state *tcpConnState) {
	if s == nil || uid <= 0 || conn == nil {
		return
	}
	if state == nil {
		state = &tcpConnState{}
	}
	if state.serverType == 5 {
		return
	}
	s.guildConnMu.Lock()
	if s.guildConns == nil {
		s.guildConns = make(map[int32]map[net.Conn]*tcpConnState)
	}
	bucket := s.guildConns[uid]
	if bucket == nil {
		bucket = make(map[net.Conn]*tcpConnState)
		s.guildConns[uid] = bucket
	}
	bucket[conn] = state
	s.guildConnMu.Unlock()
}

func (s *TCPServer) unregisterGuildConn(uid int32, conn net.Conn) {
	if s == nil || uid <= 0 || conn == nil {
		return
	}
	s.guildConnMu.Lock()
	if bucket := s.guildConns[uid]; bucket != nil {
		delete(bucket, conn)
		if len(bucket) == 0 {
			delete(s.guildConns, uid)
		}
	}
	s.guildConnMu.Unlock()
}

const (
	chatBroadcastQueueCap   = 1024
	chatBroadcastWorkerCnt  = 8
	tcpPushFanoutMaxWorkers = 16
)

type chatBroadcastJob struct {
	target chatBroadcastTarget
	msgID  int32
	body   []byte
}

func fanoutTCPTargets(targets []chatBroadcastTarget, fn func(t chatBroadcastTarget) int) int {
	n := len(targets)
	if n == 0 {
		return 0
	}
	if n == 1 {
		return fn(targets[0])
	}
	workers := n
	if workers > tcpPushFanoutMaxWorkers {
		workers = tcpPushFanoutMaxWorkers
	}
	var next atomic.Int64
	var delivered atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= n {
					return
				}
				if d := fn(targets[idx]); d > 0 {
					delivered.Add(int64(d))
				}
			}
		}()
	}
	wg.Wait()
	return int(delivered.Load())
}

func (s *TCPServer) chatBroadcastWorker(ch <-chan chatBroadcastJob) {
	defer s.broadcastWG.Done()
	for job := range ch {
		func() {
			defer s.broadcastPending.Done()
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[PANIC][TCP] chat broadcast worker recovered: %v\n%s", rec, debug.Stack())
				}
			}()
			_, _ = writeTCPPacketWithTimeout(job.target.conn, job.target.state, job.msgID, job.body, tcpBroadcastWriteTimeout)
		}()
	}
}

func (s *TCPServer) enqueueChatBroadcast(job chatBroadcastJob) bool {
	if s == nil || job.target.conn == nil || len(job.body) == 0 {
		return false
	}
	s.broadcastMu.Lock()
	if s.broadcastClosed {
		s.broadcastMu.Unlock()
		return false
	}
	if s.broadcastCh == nil {
		s.broadcastCh = make(chan chatBroadcastJob, chatBroadcastQueueCap)
		for i := 0; i < chatBroadcastWorkerCnt; i++ {
			s.broadcastWG.Add(1)
			go s.chatBroadcastWorker(s.broadcastCh)
		}
	}
	ch := s.broadcastCh
	s.broadcastPending.Add(1)
	select {
	case ch <- job:
		s.broadcastMu.Unlock()
		return true
	default:
		s.broadcastPending.Done()
		s.broadcastMu.Unlock()
		dropped := s.broadcastDropped.Add(1)
		nowSec := time.Now().Unix()
		lastSec := s.broadcastDropWarnSec.Load()
		if nowSec-lastSec >= 5 && s.broadcastDropWarnSec.CompareAndSwap(lastSec, nowSec) {
			log.Printf("[TCP] WARN chat broadcast queue full (cap=%d, dropped=%d); dropping chat push", cap(ch), dropped)
		}
		return false
	}
}

func (s *TCPServer) stopChatBroadcasts() {
	if s == nil {
		return
	}
	s.broadcastMu.Lock()
	if !s.broadcastClosed {
		s.broadcastClosed = true
		if s.broadcastCh != nil {
			close(s.broadcastCh)
		}
	}
	s.broadcastMu.Unlock()
	s.broadcastWG.Wait()
}

// flushChatBroadcastsForTest blocks until all previously enqueued asynchronous
// chat broadcast jobs have finished writing to their target connections.
func (s *TCPServer) flushChatBroadcastsForTest() {
	if s == nil {
		return
	}
	s.broadcastPending.Wait()
}

func (s *TCPServer) pushGuildPlayerChangeToUID(uid int32, body []byte) int {
	if s == nil || uid <= 0 || len(body) == 0 {
		return 0
	}
	seen := s.collectGuildPushConns(uid)
	if len(seen) == 0 {
		return 0
	}
	targets := make([]chatBroadcastTarget, 0, len(seen))
	for conn, state := range seen {
		targets = append(targets, chatBroadcastTarget{conn: conn, state: state})
	}
	return fanoutTCPTargets(targets, func(t chatBroadcastTarget) int {
		if _, err := writeTCPPacketWithTimeout(t.conn, t.state, pb.CmdPlayerChangeInfo, body, tcpBroadcastWriteTimeout); err == nil {
			return 1
		}
		return 0
	})
}

// updateChatChannel 5005-chat 切频道成功后同步登记的频道。
func (s *TCPServer) updateChatChannel(uid int32, conn net.Conn, worldChannel int32) {
	if s == nil || uid == 0 {
		return
	}
	s.chatMu.Lock()
	defer s.chatMu.Unlock()
	if reg, ok := s.chatConns[uid]; ok && reg.conn == conn {
		reg.worldChannel = worldChannel
	}
}

// broadcastChatPush 把一条已编码的 5006 推送给同频道的全部 chat 连接
// （含发送者——客户端自己发的消息也经推送渲染，AddChatData 同桶）。
func (s *TCPServer) broadcastChatPush(worldChannel int32, body []byte) {
	if s == nil || len(body) == 0 {
		return
	}
	s.chatMu.Lock()
	targets := make([]chatBroadcastTarget, 0, len(s.chatConns))
	for _, reg := range s.chatConns {
		if reg != nil && reg.conn != nil && reg.worldChannel == worldChannel {
			targets = append(targets, chatBroadcastTarget{conn: reg.conn, state: reg.state})
		}
	}
	s.chatMu.Unlock()
	if len(targets) == 0 {
		return
	}
	payload := append([]byte(nil), body...)
	for _, t := range targets {
		s.enqueueChatBroadcast(chatBroadcastJob{
			target: t,
			msgID:  int32(pb.CmdEnum_CmdEnum_ChatMessagePush),
			body:   payload,
		})
	}
}

// chatWelcomeMessage 登录欢迎文案。档案（chat-dossier §4/S4）只钉了
// 机制=SystemMessage_S2C_Push，未给出原始服务端文案真源（无对应配表/
// i18n 键可考），先用中性占位，真源考证后替换（OPEN 登记 module_notes）。
const chatWelcomeMessage = "欢迎回到指挥官休息室"

// pushChatBootstrap 聊天登录（5001 判型 chat）成功后的历史回放与欢迎：
// 先 5007 合批回放当前频道最近历史，再 5003 系统欢迎。二者都排在 5001
// 回包之后（TCP 有序；客户端 SetLogin 在握手回调内同步完成，档案§1）。
func (s *TCPServer) pushChatBootstrap(conn net.Conn, uid int32) {
	s.pushChatBootstrapWithState(conn, nil, uid)
}

func (s *TCPServer) pushChatBootstrapWithState(conn net.Conn, state *tcpConnState, uid int32) {
	entries := s.store.ChatHistoryFor(1)
	pushes := make([][]byte, 0, len(entries))
	for _, e := range entries {
		if p, ok := s.buildPlayerChatPush(e.UID, e.Message, e.MessageType, e.Time); ok {
			pushes = append(pushes, p)
		}
	}
	if len(pushes) > 0 {
		writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_ChatMessagePushGroup), s.chatHandler.EncodeChatMessagePushGroup(pushes))
	}
	writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_SystemMessagePush), s.chatHandler.EncodeSystemMessagePush(chatWelcomeMessage, time.Now().Unix()))
}

func (s *TCPServer) encodeSenderChatInfo(senderUID int32) ([]byte, bool) {
	var data handler.ChatInfoData
	if !s.store.WithPlayerRLocked(senderUID, func(p *model.Player) {
		data = handler.ChatInfoData{
			ID:            p.UID,
			Icon:          p.Icon,
			Level:         p.Level,
			Name:          p.Name,
			Content:       p.Content,
			LastLoginTime: int32(p.UpdatedAt),
			Combat:        p.Power,
			Birthday:      p.Birthday,
			CreateTime:    int32(p.CreatedAt),
			Head:          p.HeadFrame,
			NameCard:      p.NameCard,
			CommanderBG:   p.CommanderBG,
			PVPSeasonRank: p.PVPSeasonRank,
		}
	}) {
		return nil, false
	}
	if s.mGuild != nil {
		data.GuildName = s.mGuild.GuildNameOf(senderUID)
	}
	return s.chatHandler.EncodeChatInfo(data), true
}

// buildPlayerChatPush 用发送者的 live Player 构造一条 5006 世界频道推送。
// 玩家档案不存在（理论上不发生，玩家随存档持久）则返回 false 跳过该条。
func (s *TCPServer) buildPlayerChatPush(senderUID int32, message string, messageType int32, ts int64) ([]byte, bool) {
	info, ok := s.encodeSenderChatInfo(senderUID)
	if !ok {
		return nil, false
	}
	return s.chatHandler.EncodeChatMessagePush(message, 3, info, ts, messageType), true
}

func (s *TCPServer) handleConn(conn net.Conn, state *tcpConnState) {
	if state == nil {
		state = &tcpConnState{}
	}
	state.sessionDoneChan()
	connMeta := s.registerConnMeta(conn, state)
	sessionID := ""
	remoteAddr := remoteAddrString(conn)
	connectedAt := time.Now()
	if connMeta != nil {
		sessionID = connMeta.sessionID
		remoteAddr = connMeta.remoteAddr
		connectedAt = connMeta.connectedAt
	}
	log.Printf("[TCP][SESSION] connect session=%s remote=%s", sessionID, remoteAddr)
	disconnectReason := "eof"

	// 断线唯一收口 defer：取消本会话延时协程、注销全部会话注册表、释放登录衔接标记并打印断线日志。
	defer func() {
		s.cleanupConnSession(conn, state, sessionID, remoteAddr, connectedAt, disconnectReason)
	}()
	reader := acquireTCPReader(conn)
	defer releaseTCPReader(reader)

	for {
		select {
		case <-s.quit:
			disconnectReason = "server_shutdown"
			return
		default:
		}

		// Idle guard: a silent conn (dead emulator, dropped NAT mapping) must
		// not hold its goroutine forever. Configurable via AGF_TCP_READ_IDLE_SEC (default 300s).
		authenticated := s.isConnAuthenticated(state)
		readTimeout := resolveTCPReadIdleTimeout(authenticated)
		maxPacketBytes := int32(10 * 1024 * 1024)
		if !authenticated {
			maxPacketBytes = 256 * 1024
		}
		_ = conn.SetReadDeadline(time.Now().Add(readTimeout))
		// Read packet through 16 KiB buffered reader to avoid 2 syscalls per small packet.
		pkt, err := ReadTCPPacketWithLimit(reader, maxPacketBytes)
		if err != nil {
			if err != io.EOF {
				select {
				case <-s.quit:
					disconnectReason = "server_shutdown"
				default:
					if kickReason := s.connKickReason(conn); kickReason != "" {
						disconnectReason = "kick:" + kickReason
					} else {
						var netErr net.Error
						if errors.As(err, &netErr) && netErr.Timeout() {
							disconnectReason = "idle_timeout"
							s.metricsOrDefault().RecordTCPIdleTimeout()
							log.Printf("[WARN][TCP] Idle read timeout after %s (uid=%d auth=%v session=%s remote=%s)",
								readTimeout, state.uid, authenticated, sessionID, remoteAddr)
						} else {
							disconnectReason = err.Error()
							log.Printf("[ERROR][TCP] Read error uid=%d session=%s remote=%s err=%v",
								state.uid, sessionID, remoteAddr, err)
						}
					}
				}
			}
			return
		}

		func() {
			defer func() {
				if rec := recover(); rec != nil {
					log.Printf("[PANIC][TCP] recovered uid=%d msgId=%d session=%s remote=%s err=%v\n%s",
						state.uid, pkt.MsgID, sessionID, remoteAddr, rec, debug.Stack())
					s.sendTCPError(conn, state, 9998)
				}
			}()

			// The packet read above is deliberately outside this lock. An idle
			// client waiting for a half frame must not delay an active GM push.
			if state.gmLive != nil {
				state.gmLive.opMu.Lock()
				defer state.gmLive.opMu.Unlock()
			}

			// Serialize same-UID TCP business dispatch with HTTP gateway via shared Store.LockUID.
			// Lock order: gmLive.opMu -> Store.LockUID -> Store.saveMu -> Store.mu -> RTA/Combat.
			lockBusinessUID := state.uid > 0 && s.store != nil &&
				pkt.MsgID != int32(pb.Cmd_HeartBeat) &&
				pkt.MsgID != 5001 &&
				pkt.MsgID != int32(pb.CmdEnum_CmdEnum_RTALogin)
			if lockBusinessUID {
				defer s.store.LockUID(state.uid)()
			}

			// 10011 货币增量（Slice 1）：处理前后对比货币快照，有变化才推。
			// 只在「同一 uid + 10002 已下发」时做，避免登录握手阶段误推。
			uidBefore := state.uid
			canSync := state.serverType != 5 && s.isLoginInfoServedForState(state, uidBefore)
			var before CurrencyState
			var beforeFuncs []int32
			var beforeHB map[int32]int32
			var beforeStat map[int32]int32
			if canSync {
				before, canSync = s.snapshotCurrency(uidBefore)
				if canSync {
					beforeFuncs = handler.SnapshotFunctionOpenIDs(s.store, uidBefore)
					if s.store != nil {
						beforeHB = s.store.HandbookIDSet(uidBefore)
						beforeStat = s.store.PlayerStatMap(uidBefore)
					}
				}
			}

			state.resetDispatchSyncState()
			reqStart := time.Now()
			reqErr := s.dispatchWithErr(conn, pkt, state)
			dur := time.Since(reqStart)
			if pkt.MsgID != int32(pb.Cmd_HeartBeat) {
				logging.RecordRequestActivity()
			}
			s.updateConnMetaFromState(conn, state, pkt.MsgID, time.Now())
			isSlow := logSlowTCPPacket(pkt.MsgID, state.uid, dur, reqErr)
			s.metricsOrDefault().RecordTCP(pkt.MsgID, dur, reqErr != "", isSlow)
			if shouldLogRequest(pkt.MsgID, reqErr) {
				level := slog.LevelInfo
				if reqErr != "" {
					level = slog.LevelWarn
				}
				slog.Log(context.Background(), level, "[TCP] request",
					slog.Int("uid", int(state.uid)),
					slog.Int("cmd_id", int(pkt.MsgID)),
					slog.String("remote", clientIPFromRemoteAddr(remoteAddr)),
					slog.Int64("duration_ms", dur.Milliseconds()),
					slog.String("err", reqErr),
				)
			}
			if state.serverType == 5 {
				return
			}
			s.syncGMLiveSession(state)
			s.gmPresenceTouch(state)
			s.pushGMOperations(conn, state)
			s.pushGMRewards(conn, state)
			s.pushPendingGMMail(conn, state)

			if canSync && state.uid == uidBefore {
				if after, ok := s.snapshotCurrency(uidBefore); ok {
					if rewards := state.filterUnpushedCurrency(CurrencyDelta(before, after)); len(rewards) > 0 {
						pushPlayerChangeCurrency(conn, state, uidBefore, rewards, s.powerTimeOf(uidBefore))
					}
				}
				if s.store != nil {
					hbDelta := handler.DiffHandbookGroups(beforeHB, s.store.HandbookIDSet(uidBefore))
					statBytes := marshalPlayerStatDeltaBytes(beforeStat, s.store.PlayerStatMap(uidBefore))
					if len(hbDelta) > 0 || len(statBytes) > 0 {
						var pcBytes []byte
						if len(hbDelta) > 0 {
							var merr error
							pcBytes, merr = pb.MarshalPlayerChangeInfo(&pb.PlayerChangeInfo{Handbook: hbDelta})
							if merr != nil {
								log.Printf("[TCP] 10011 Handbook 增量编码失败 uid=%d: %v", uidBefore, merr)
								pcBytes = nil
							}
						}
						if len(statBytes) > 0 {
							pcBytes = append(pcBytes, statBytes...)
						}
						if len(pcBytes) > 0 {
							writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), pcBytes)
							log.Printf("[TCP] Pushed 10011 Handbook/Stat delta uid=%d msgId=%d hb=%d", uidBefore, pkt.MsgID, len(hbDelta))
						}
					}
				}
				if fpBytes, added := handler.DiffFunctionOpenPush(beforeFuncs, s.store, uidBefore); len(fpBytes) > 0 && len(added) > 0 {
					writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_FunctionPush), fpBytes)
					log.Printf("[TCP] Pushed 10023 FunctionPush uid=%d msgId=%d added=%v", uidBefore, pkt.MsgID, added)
				}
				// Heartbeats and handshakes cannot drain progress from a concurrent operation.
				if lockBusinessUID && s.taskHandler != nil {
					if tlBytes, newly := pendingTaskPush(s.taskHandler, uidBefore); len(tlBytes) > 0 || len(newly) > 0 {
						if len(tlBytes) > 0 {
							writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_TaskListPush), tlBytes)
						}
						if push8006 := pb.MarshalFinishTaskPush(newly); len(push8006) > 0 {
							writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_FinishTaskPush), push8006)
						}
						log.Printf("[TCP] TaskPush uid=%d msgId=%d newly=%v", uidBefore, pkt.MsgID, newly)
					}
				}
			}

			// W4-3：公会周常任务进度变更尾推（覆盖 TCP 13002 / MOH SettleOnHookRound / 17022）。
			// 无 pending 时 ConsumeChangedGuildTasks 经 atomic 快路径直接返回 nil（零锁、零分配）。
			if state.uid > 0 && state.uid == uidBefore && s.store != nil && s.mGuild != nil {
				if changed := s.store.ConsumeChangedGuildTasks(uidBefore); len(changed) > 0 {
					if push17028 := s.mGuild.BuildGuildTaskPush(changed); len(push17028) > 0 {
						writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_GuildTaskPush), push17028)
					}
					if push17035 := s.mGuild.BuildGuildRedPointPush(uidBefore); len(push17035) > 0 {
						writeTCPPacket(conn, state, int32(pb.Cmd_GuildRedPointPush), push17035)
					}
				}
			}

			s.runLoginTailPushes(conn, state, pkt.MsgID)
		}()
	}
}

// isLoginInfoServedForState checks whether HTTP 10002 has been served for uid,
// caching positive observations on tcpConnState (cleared on 5001 relogin) so
// hot-path packets avoid repeated store lookups.
func (s *TCPServer) isLoginInfoServedForState(state *tcpConnState, uid int32) bool {
	if uid <= 0 || s == nil || s.store == nil {
		return false
	}
	if state != nil && state.loginInfoServedUID == uid {
		return true
	}
	if !s.store.LoginInfoServed(uid) {
		return false
	}
	if state != nil && state.uid == uid {
		state.loginInfoServedUID = uid
	}
	return true
}

// runLoginTailPushes runs the one-shot post-10002 TCP login tail pushes
// (19002/2012/2008/12014/310000/12002+12012+19003/4017/4037). Once verified for
// the active uid on this session, subsequent packets short-circuit the entire
// block except for the lock-free 05:00 service-day rollover check.
func (s *TCPServer) runLoginTailPushes(conn net.Conn, state *tcpConnState, msgID int32) {
	if s == nil || state == nil || state.uid <= 0 {
		return
	}
	if !s.isLoginInfoServedForState(state, state.uid) {
		return
	}
	if state.loginTailCheckedUID == state.uid {
		recordLoginDayIfNeeded(state, s.pass)
		return
	}

	// 19002 下发时机（主路径）：处理完任意一条客户端消息之后补推。
	// 前置条件 getInfoServed：该 uid 的 HTTP 10002 响应必须已写出，保证 19002
	// 晚于客户端 SignDataManager.Init()，否则客户端 m_leftDataList 仍为 nil。
	// promotionPushSent 保证同一连接只推一次（EnterSection 兜底不会重复）。
	if !state.promotionPushSent && pushPromotionInfoPush(conn, state) {
		log.Printf("[TCP] Pushed 19002 PromotionInfoPush after msgId=%d (uid=%d getInfoServed)", msgID, state.uid)
	}

	// 2012 DisplayPush：与 2008 同批，但必须**先发**。客户端给关卡建格前先查
	// ChapterSectionConfigDataManager.CheckIsDisplay（ChapterSectionConfigDataManager.lua:108-156），
	// 可见性表未就位时 2008 触发的重建会把新解锁节点漏掉一次。
	if s.pveHandler != nil && !state.displayPushSent {
		if body, err := handler.BuildDisplayPush(state.uid, s.store); err == nil {
			pushDisplayPush(conn, state, body)
		}
	}

	// 2008 ChapterListPush：与 19002 同批（同样以「10002 已写出」为前提），
	// 每连接一次。章节树只在客户端进来后重建一次即可，进图/结算的增量由
	// 2003 回包携带的同结构补齐。
	if s.pveHandler != nil && !state.chapterPushSent {
		pushChapterListPush(conn, state, s.pveHandler.BuildChapterListInfo(state.uid))
	}

	// 12014 ActivityConfigsPush：与 19002/2008 同批兜底。
	// HTTP 侧 10002 尾随推送是主路径；TCP 侧兜底只覆盖 10002 尾推未送达的连接。
	if s.activityHandler != nil && !state.activityConfigPushSent {
		pushActivityConfigsPush(conn, state, s.activityHandler)
	}

	// 310000 BattlePassPush：新版舰队计划主页数据（同时携带 NewPassEnterEntity
	// 与 GetPassNewGroupConfigS2C，故意不发旧版 15000 NowEventPass 以隐藏旧入口）。
	// 必须晚于 12014，且幂等键是 uid（换号重发），并在此先记录 05:00 服务日登录事实。
	if s.pass != nil {
		if state.passHomePushUID != state.uid {
			pushPassHomePush(conn, state, s.pass)
		} else {
			recordLoginDayIfNeeded(state, s.pass)
		}
	}

	// 12002 SignPush / 12012 SignRewardPush / 19003 SignPromotionPush：
	// 签到状态与今日可签提醒，同样只覆盖 HTTP 10002 尾包未送达的连接；必须晚于 12014。
	if s.signHandler != nil && !state.signPushSent {
		pushSignState(conn, state, s.signHandler)
	}

	// 4017 ArmorGirlHeartPush：登录全量战姬/支援好感度兜底同步，让图鉴红心数值与实际存档对齐。
	if s.store != nil && state.heartPushSentUID != state.uid {
		pushArmorGirlHeartPush(conn, state, s.store)
	}

	// 4037 HandBookShowPush & 4048 EquipRemouldPush：登录 M04 域状态兜底同步（与 HTTP 10002 尾包同源，每 uid 同连接仅推一次）。
	if s.m04 != nil && s.store != nil && state.handBookShowPushSentUID != state.uid {
		pushHandBookShowPush(conn, state, s.m04, &state.handBookShowPushSentUID)
	}

	// 12020 AlchemyPush：活动 36（莱莎炼金）开放时登录兜底同步（与 HTTP 10002 尾包同源）。
	if s.m12 != nil && s.store != nil && state.alchemyPushSentUID != state.uid {
		state.alchemyPushSentUID = state.uid
		if config.GetConfigManager().ActivityOpenAt(36, time.Now().Unix()) {
			if alchBytes := s.m12.BuildAlchemyPush(state.uid, 1); len(alchBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_AlchemyPush), alchBytes)
				log.Printf("[TCP] Pushed 12020 AlchemyPush uid=%d bytes=%d", state.uid, len(alchBytes))
			}
		}
	}

	state.loginTailCheckedUID = state.uid
}

// pushHandBookShowPush 兜底推送 M04 登录尾包（4037 HandBookShowPush 与 4048 EquipRemouldPush，每 uid 在同连接最多一次）。
// HTTP 10002 尾包是主路径；TCP 侧兜底覆盖 10002 尾包未送达或重连场景，与 4017/12014/12002 同批。
func pushHandBookShowPush(conn net.Conn, state *tcpConnState, m04 *handler.M04Domain, sentUID *int32) bool {
	if conn == nil || state == nil || m04 == nil || sentUID == nil || state.uid <= 0 || *sentUID == state.uid {
		return false
	}
	pushes := m04.BuildM04LoginPushes(state.uid)
	*sentUID = state.uid
	sent := false
	for _, ps := range pushes {
		if len(ps.Body) == 0 {
			continue
		}
		switch ps.CmdID {
		case int32(pb.CmdEnum_CmdEnum_HandBookShowPush):
			writeTCPPacket(conn, state, ps.CmdID, ps.Body)
			log.Printf("[TCP] Pushed 4037 HandBookShowPush uid=%d bytes=%d", state.uid, len(ps.Body))
			sent = true
		case int32(pb.CmdEnum_CmdEnum_EquipRemouldPush):
			writeTCPPacket(conn, state, ps.CmdID, ps.Body)
			log.Printf("[TCP] Pushed 4048 EquipRemouldPush uid=%d bytes=%d", state.uid, len(ps.Body))
			sent = true
		}
	}
	return sent
}

func (s *TCPServer) isConnAuthenticated(state *tcpConnState) bool {
	if state == nil {
		return false
	}
	if state.uid > 0 && state.serverType > 0 {
		return true
	}
	if state.token != "" && s != nil && s.store != nil {
		if sess, ok := s.store.GetTempSession(state.token); ok && sess != nil {
			return true
		}
	}
	return false
}

func (s *TCPServer) dispatch(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	_ = s.dispatchWithErr(conn, pkt, state)
}

func (s *TCPServer) dispatchWithErr(conn net.Conn, pkt *TCPPacket, state *tcpConnState) string {
	switch pb.CmdEnum(pkt.MsgID) {
	case pb.Cmd_HeartBeat: // 9999
		s.handleHeartBeat(conn, pkt, state)
		return ""
	case pb.CmdEnum(5001): // SocketLogin
		s.prepareSocketLogin(conn, state)
		s.handleSocketLogin(conn, pkt, state)
		if state.uid > 0 && state.serverType > 0 {
			s.bindPromotionIdentity(state, state.uid)
			log.Printf("[LOGIN][TCP] socket_login ok uid=%d server_type=%d remote=%s",
				state.uid, state.serverType, remoteAddrString(conn))
			return ""
		}
		s.releasePromotionIdentity(state)
		log.Printf("[LOGIN][AUTH][WARN][TCP] socket_login rejected remote=%s", remoteAddrString(conn))
		return "socket_login_rejected"
	case pb.CmdEnum_CmdEnum_RTALogin: // 300001：真机 RTA 连接建链即直发 300001，不走 5001
		if !s.isConnAuthenticated(state) {
			loginUID, _, err := pb.RTALoginReq(pkt.BodyBytes)
			if err != nil || loginUID <= 0 || s.store == nil {
				writeTCPPacket(conn, state, pkt.MsgID, pb.BuildRTALoginS2C(int32(pb.Err_ParamError), false))
				log.Printf("[LOGIN][AUTH][WARN][TCP] rta_login rejected uid=%d remote=%s err=%v",
					loginUID, remoteAddrString(conn), err)
				return "rta_login_rejected"
			}
			p, ok := s.store.GetPlayer(loginUID)
			if !ok || p == nil {
				writeTCPPacket(conn, state, pkt.MsgID, pb.BuildRTALoginS2C(int32(pb.Err_ParamError), false))
				log.Printf("[LOGIN][AUTH][WARN][TCP] rta_login rejected unknown uid=%d remote=%s",
					loginUID, remoteAddrString(conn))
				return "rta_login_rejected"
			}
			state.uid = loginUID
			state.serverType = 5
		}
		log.Printf("[LOGIN][TCP] rta_login ok uid=%d remote=%s", state.uid, remoteAddrString(conn))
		s.registerRTAConn(state.uid, conn, state)
		s.handleRTASession(conn, pkt, state)
		return ""
	}

	if !s.isConnAuthenticated(state) {
		log.Printf("[AUTH][WARN][TCP] Unauthenticated packet rejected: msgId=%d remote=%s", pkt.MsgID, remoteAddrString(conn))
		s.sendTCPError(conn, state, int32(pb.Err_TokenError))
		return "unauthenticated"
	}

	if state.serverType == 5 && !isRTAScopedAllowedCmd(pkt.MsgID) {
		log.Printf("[AUTH][WARN][TCP] RTA-scoped connection rejected non-RTA cmd: uid=%d msgId=%d remote=%s",
			state.uid, pkt.MsgID, remoteAddrString(conn))
		s.sendTCPError(conn, state, int32(pb.Err_TokenError))
		return "rta_scope_rejected"
	}

	// Authenticated gameplay only. The connection loop already holds LockUID.
	if scope := trainingScopeForCommand(pkt.MsgID); scope != 0 && state.serverType != 5 && s.isLoginInfoServedForState(state, state.uid) {
		if before := s.experienceHandler.WatchTraining(state.uid, scope); before != nil {
			defer s.pushTrainingProgress(conn, state, state.uid, before)
		}
	}

	switch pb.CmdEnum(pkt.MsgID) {
	case pb.Cmd_EnterSection, pb.Cmd_EnterSectionAlias: // 6001, 5005
		s.handleEnterSection(conn, pkt, state)
	case pb.Cmd_UnLockPlot, pb.Cmd_UnLockPlotAlias: // 6011, 5021
		s.handleUnLockPlot(conn, pkt, state)
	case pb.Cmd_UnLockDictionary, pb.Cmd_UnLockDictionaryAlias: // 6010, 5021
		s.handleUnLockDictionary(conn, pkt, state)
	case pb.Cmd_PlotSkip: // 10035 PlayerPlotSkip (video/text skip during drama queue)
		s.handlePlotSkip(conn, pkt, state)
	case pb.Cmd_ChatMessage: // 5002 聊天发送（t98 S3：世界频道闭环）
		s.handleChatMessage(conn, pkt, state)
	case pb.Cmd_SyncData: // 10032 设置同步（t84 S1 最小面）
		s.handleSyncData(conn, pkt, state)
	case pb.Cmd_Refresh: // 50015 删私聊回显（t84 S1 最小面）
		s.handleRefresh(conn, pkt, state)
	case pb.CmdEnum(pb.CmdEquipIntensify): // 4006 ArmorGirlEquipIntensify（装备强化）
		s.handleEquipIntensify(conn, pkt, state)
	case pb.CmdEnum(pb.CmdEnum_CmdEnum_ArmorGirlUpStar): // 4002 ArmorGirlUpStar（旧单体，t25 复用 4036 规则）
		s.handleArmorGirlUpStar(conn, pkt, state)
	case pb.CmdEnum(pb.CmdArmorGirlUpLevel): // 4001 ArmorGirlUpLevel（战姬升级）
		s.handleArmorGirlUpLevel(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlEquipLock: // 4011 装备锁定/解锁
		s.handleArmorGirlEquipLock(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlEquipSale: // 4010 装备出售
		s.handleArmorGirlEquipSale(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ItemResolve: // 4054 深研素材出售
		s.handleItemResolve(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlEquipRecast: // 4009 装备重铸
		s.handleArmorGirlEquipRecast(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlEquipMake: // 4014 装备制造
		s.handleArmorGirlEquipMake(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipCompose: // 4023 装备合成
		s.handleEquipCompose(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AddEquipPreinstall: // 4040 预设保存
		s.handleAddEquipPreinstall(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_RemoveEquipPreinstall: // 4041 预设删除
		s.handleRemoveEquipPreinstall(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipRemould: // 4047 装备洗练掷骰
		s.handleEquipRemould(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipRemouldChoice: // 4049 洗练保留/应用
		s.handleEquipRemouldChoice(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipRemouldFullEnergy: // 4050 注满洗练能量
		s.handleEquipRemouldFullEnergy(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipBackpackExpansion: // 4008 装备背包扩容
		s.handleEquipBackpackExpansion(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_HangarExpansion: // 4007 战姬机库扩容（HangarExpansion.times）
		s.handleHangarExpansion(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlSale: // 4016 战姬出售/分解（ArmorGirlSale.saleArmorGirl = 实例 id）
		s.handleArmorGirlSale(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlChangeFashion: // 4026 战姬换时装（ArmorGirlChangeFashion.armorGirlId/fashionId）
		s.handleArmorGirlChangeFashion(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlWeaponLevelUp: // 4044 专武解锁/升级（ArmorGirlWeaponLevelUp.id only；回包errorCode+专武，货币经统一快照补推）
		s.handleArmorGirlWeaponLevelUp(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlWeaponLevelUnlockUp: // 4045 专武段位突破（ArmorGirlWeaponLevelUnlockUp.id only；回包errorCode+专武，varint全量编码）
		s.handleArmorGirlWeaponLevelUnlockUp(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_MarkEquip: // 4042 装备星标（MarkEquip.equipId/equipMark；回包自带完整Equip）
		s.handleMarkEquip(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipCasting: // 4046 装备熔铸（EquipCasting.equipId only）
		s.handleEquipCasting(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_Sign: // 12000 签到领取
		s.handleSign(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetActivity: // 12003 活动详情
		s.handleGetActivity(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetActivityList:
		s.handleGetActivityList(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetActivityTaskReward: // 12005 活动任务领奖
		s.handleGetActivityTaskReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetTaskReward: // 8002
		s.handleGetTaskReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ActivityStoreList: // 12019
		s.handleActivityStoreList(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyActGoods: // 12010
		s.handleBuyActGoods(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyTicketBossTimes: // 12027
		s.handleBuyTicketBossTimes(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_RTALogin, pb.CmdEnum_CmdEnum_RTAMain, pb.CmdEnum_CmdEnum_RTAMatch,
		pb.CmdEnum_CmdEnum_RTACancelMatch, pb.CmdEnum_CmdEnum_RTAEnterRoom, pb.CmdEnum_CmdEnum_RTAPreBan,
		pb.CmdEnum_CmdEnum_RTAPick, pb.CmdEnum_CmdEnum_RTABan, pb.CmdEnum_CmdEnum_RTAChangePosition,
		pb.CmdEnum_CmdEnum_Reconnect, pb.CmdEnum_CmdEnum_RTAExpression, pb.CmdEnum_CmdEnum_GetRTABattleLog,
		pb.CmdEnum_CmdEnum_GetRTARankList, pb.CmdEnum_CmdEnum_GetHallOfFame, pb.CmdEnum_CmdEnum_Preliminary: // M25 RTA 会话 300001~300018
		s.handleRTASession(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_PvPMain, pb.CmdEnum_CmdEnum_SetDefendArmorGirlFormation, pb.CmdEnum_CmdEnum_PvPSettleAccounts, pb.CmdEnum_CmdEnum_PvPRefresh, pb.CmdEnum_CmdEnum_PvPRank, pb.CmdEnum_CmdEnum_PvPAuto, pb.CmdEnum_CmdEnum_PvPBattleHistory, pb.CmdEnum_CmdEnum_PvPChallengeTimesBuy, pb.CmdEnum_CmdEnum_SetAttackArmorGirlFormation, pb.CmdEnum_CmdEnum_WorldBossMain, pb.CmdEnum_CmdEnum_WorldBossRankList, pb.CmdEnum_CmdEnum_HistoryRankList, pb.CmdEnum_CmdEnum_GetRankTeamInfo, pb.CmdEnum_CmdEnum_WorldBossChoiceSection, pb.CmdEnum_CmdEnum_BattleLog, pb.CmdEnum_CmdEnum_linkView, pb.CmdEnum_CmdEnum_WorldBossSettleAccounts, pb.CmdEnum_CmdEnum_WorldBossSweep, pb.CmdEnum_CmdEnum_GetRTAServerInfo, pb.CmdEnum_CmdEnum_SaveIntDatas, pb.CmdEnum_CmdEnum_GetIntDatas, pb.CmdEnum_CmdEnum_GetChapterInfo, pb.CmdEnum_CmdEnum_GetSectionInfo, pb.CmdEnum_CmdEnum_ConfirmNode, pb.CmdEnum_CmdEnum_ConfirmEvent, pb.CmdEnum_CmdEnum_SetSupportAG, pb.CmdEnum_CmdEnum_GetRoguePointReward, pb.CmdEnum_CmdEnum_GetRogueHandBookReward, pb.CmdEnum_CmdEnum_BlessEnhanced, pb.CmdEnum_CmdEnum_GetRogueHandBook, pb.CmdEnum_CmdEnum_RecoverRogueAG, pb.CmdEnum_CmdEnum_RogueBattleSettle, pb.CmdEnum_CmdEnum_GetExploreInfo, pb.CmdEnum_CmdEnum_RecoverRogueAGAll, pb.CmdEnum_CmdEnum_GetRecoverRogueStore, pb.CmdEnum_CmdEnum_RecoverAG, pb.CmdEnum_CmdEnum_RecoverAllAG, pb.CmdEnum_CmdEnum_QuitChapterSettle, pb.CmdEnum_CmdEnum_SetRogueAuto: // M13/M21/M25/M28 t11
		s.handleCombatDomainCmd(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlSkillIntensifyReturn: // 4027 技能重置（t14）
		s.handleArmorGirlSkillIntensifyReturn(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlRankReturn: // 4028 数据链重置（t14）
		s.handleArmorGirlRankReturn(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlReturn: // 4029 战姬重置（t14）
		s.handleArmorGirlReturn(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_TechTreeGetReward: // 4033 科技树领奖（t14）
		s.handleTechTreeGetReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetTechTree: // 4035 科技树查询（t14）
		s.handleGetTechTree(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EquipAwake: // 4051 装备觉醒（t14）
		s.handleEquipAwake(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SuperCatBallMark: // 4061 猫球星标（t14）
		s.handleSuperCatBallMark(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_NowEventPass: // 15000 旧通行证主页（t14）
		s.handleNowEventPass(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyPass: // 15001 购买通行证（t14）
		s.handleBuyPass(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ReceiveLevelReward: // 15002 等级奖励领取（t14）
		s.handleReceiveLevelReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyLevel: // 15003 购买等级（t14）
		s.handleBuyLevel(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BatchReceive: // 15004 批量领取（t14）
		s.handleBatchReceive(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetNowEventPass: // 310001 新通行证主页（t14）
		s.handleGetNowEventPass(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_NewReceiveLevelReward: // 310002 新等级奖励（t14）
		s.handleNewReceiveLevelReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_NewBatchReceive: // 310003 新批量领取（t14）
		s.handleNewBatchReceive(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyPassNew: // 310004 新购买通行证（t14）
		s.handleBuyPassNew(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyLevelNew: // 310005 新购买等级（t14）
		s.handleBuyLevelNew(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetLevelListRewards: // 310006 等级列表奖励（t14）
		s.handleGetLevelListRewards(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetPassNewGroupConfig: // 310007 通行证组配置（t14）
		s.handleGetPassNewGroupConfig(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GeTPassTaskReward: // 310008 通行证任务奖励（t14）
		s.handleGeTPassTaskReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FinishJigsaw: // 210001 拼图完成（t14）
		s.handleFinishJigsaw(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FinishBigJigsaw: // 210004 大拼图完成（NP-01）
		s.handleFinishBigJigsaw(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_JigsawRedPoint: // 210003 拼图红点（t14）
		s.handleJigsawRedPoint(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FinishLevelGameSection: // 210005 关卡游戏结算（t14）
		s.handleFinishLevelGameSection(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_Reasoning: // 210006 推理解谜（t14）
		s.handleReasoning(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_CumRechargeReward: // 240002 累充领奖（t14）
		s.handleCumRechargeReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_CumConsumeReward: // 240004 累消领奖（t14）
		s.handleCumConsumeReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetReturnReward: // 250002 回归奖励（t14）
		s.handleGetReturnReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetReturnSignReward: // 250003 回归签到奖励（t14）
		s.handleGetReturnSignReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GlobalBossMain: // 260001 全服Boss主页（t14）
		s.handleGlobalBossMain(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GlobalBossRankList: // 260002 全服Boss排行（t14）
		s.handleGlobalBossRankList(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GlobalBossSettleAccounts: // 260003 全服Boss结算（t14）
		s.handleGlobalBossSettleAccounts(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetGlobalBossStepReward: // 260004 Boss阶段奖励（t14）
		s.handleGetGlobalBossStepReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_CharacterTaskMain: // 270001 角色任务主页（t14）
		s.handleCharacterTaskMain(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ActivateCharacterGroup: // 270002 角色组激活（t14）
		s.handleActivateCharacterGroup(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetCharacterTaskReward: // 270003 角色任务奖励（t14）
		s.handleGetCharacterTaskReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetCharacterGroupReward: // 270004 角色组奖励（t14）
		s.handleGetCharacterGroupReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetTreeNodeReward: // 290002 奖励树节点（t14）
		s.handleGetTreeNodeReward(conn, pkt, state)
	case pb.Cmd_GuildCreate, pb.Cmd_GuildQuit, pb.Cmd_GuildDisband, pb.Cmd_GuildBulletinChange, pb.Cmd_GuildTick, pb.Cmd_GuildPermissionChange, pb.Cmd_GuildRandomList, pb.Cmd_GuildSearch, pb.Cmd_GuildJoinApply, pb.Cmd_GuildChange, pb.Cmd_GuildGetJoinApplyList, pb.Cmd_GuildPassJoinApply, pb.Cmd_GuildRefuseJoinApply, pb.Cmd_GuildInviteMeList, pb.Cmd_GuildPassInviteMe, pb.Cmd_GuildRefuseInviteMe, pb.Cmd_GuildInvitePlayer, pb.Cmd_GuildSearchPlayerByNotJoin, pb.Cmd_GuildSign, pb.Cmd_GuildBuild, pb.Cmd_GuildBuildList, pb.Cmd_GuildSupportList, pb.Cmd_GuildSupport, pb.Cmd_GuildInitSupport, pb.Cmd_GuildTaskList, pb.Cmd_GuildGetTaskReward, pb.Cmd_GetGuildInfo, pb.Cmd_GuildMyApplyList, pb.Cmd_GuildRevokeMyApply, pb.Cmd_GuildInfoGetById, pb.Cmd_GuildGetUnLockIcon, pb.Cmd_GuildGetUnLockIconFrame, pb.Cmd_GuildBossMain, pb.Cmd_BuyChallengeCount, pb.Cmd_AbandonBoss, pb.Cmd_GuildBossTaskList, pb.Cmd_GuildBossTaskReward, pb.Cmd_GuildBossTaskAllRewards, pb.Cmd_NextGuildBossLog, pb.Cmd_GuildBossSettleAccounts, pb.Cmd_GuildGvgInfoGet, pb.Cmd_GuildGvgGetInfo, pb.Cmd_GuildGvgChangeFaction, pb.Cmd_GuildGvgChangePolicy, pb.Cmd_GuildGvgBattleshipConfig, pb.Cmd_GuildGvgGetBattleshipConfig, pb.Cmd_GuildGvgGetSeasonHonor, pb.Cmd_GuildGvgGetDefensiveSquad, pb.Cmd_GuildGvgGetAttackSquad, pb.Cmd_GuildGvgDefensiveSquad, pb.Cmd_GuildGvgMemberBattleStatus, pb.Cmd_GuildGvgMemberLastStatus, pb.Cmd_GuildGvgMemberSeasonStatus, pb.Cmd_GuildGvgRoundsBattleStatus, pb.Cmd_GuildGvgSeasonRank, pb.Cmd_GuildGvgGetConfigPlayerInfo, pb.Cmd_GuildGvgPosConfigList, pb.Cmd_GuildGvgGetBattleLog, pb.Cmd_GuildGvgChoiceSection, pb.Cmd_GuildGvgSettleAccounts, pb.Cmd_ClientConfig, pb.Cmd_PickCard: // M17/M18/M22 公会域 t10
		s.handleGuildCmd(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetRandomStore: // 12006 随机兑换商店取池（t9）
		s.handleGetRandomStore(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyRandomGoods: // 12007 随机兑换商店购买（t9）
		s.handleBuyRandomGoods(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_RefreshRandomStore: // 12008 随机兑换商店刷新（t9）
		s.handleRefreshRandomStore(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EventStoreList: // 12009 活动商店列表（t9）
		s.handleEventStoreList(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AlchemyExplore: // 12021 炼金探索派出（t9）
		s.handleAlchemyExplore(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AlchemyExploreCancel: // 12022 炼金探索取消（t9）
		s.handleAlchemyExploreCancel(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AlchemyExploreFinish: // 12023 炼金探索完成（t9）
		s.handleAlchemyExploreFinish(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AlchemyTaskFinish: // 12024 炼金任务完成（t9）
		s.handleAlchemyTaskFinish(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetPointRankReward: // 12025 积分排行领奖（t9）
		s.handleGetPointRankReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SetOption: // 10019 SetOption
		s.handleSetOption(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SetSupportAuto: // 6031 SetSupportAuto（t76 T1）
		s.handleSetSupportAuto(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FormationDefault: // 1005 FormationDefault
		s.handleFormationDefault(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FormationName: // 1002 FormationName（t91）
		s.handleFormationName(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FormationReplace: // 1004 FormationReplace（t91）
		s.handleFormationReplace(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_getAgAutoSkill: // 1006 getAgAutoSkill（t91）
		s.handleGetAgAutoSkill(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SetAgAutoSkillIndexName: // 1008 SetAgAutoSkillIndexName（t91）
		s.handleSetAgAutoSkillIndexName(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SetAgAutoSkill: // 1007 SetAgAutoSkill（t2）
		s.handleSetAgAutoSkill(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_StartRecharge: // 10040 StartRecharge（t7）
		s.handleStartRecharge(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GoogleExchange: // 10041 GoogleExchange（t7）
		s.handleGoogleExchange(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EndRecharge: // 10116 EndRecharge（t85）
		s.handleEndRecharge(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ApplyRecommendTeam: // 6035 ApplyRecommendTeam（t7）
		s.handleApplyRecommendTeam(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SpireRanking: // 6036 SpireRanking（t7）
		s.handleSpireRanking(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SpireFastRanking: // 6037 SpireFastRanking（t7）
		s.handleSpireFastRanking(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BeginPack, pb.CmdEnum_CmdEnum_SetGoods, pb.CmdEnum_CmdEnum_GetGoods: // M03 t8
		s.handleM03Cmd(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlCommentGet, pb.CmdEnum_CmdEnum_ArmorGirlCommentAdd, pb.CmdEnum_CmdEnum_ArmorGirlCommentZan, pb.CmdEnum_CmdEnum_ArmorGirlZanAdd, pb.CmdEnum_CmdEnum_ArmorGirlZanGet, pb.CmdEnum_CmdEnum_ChangeElementAndCareer, pb.CmdEnum_CmdEnum_ChangeAwakeAttr: // M04 t8
		s.handleM04Cmd(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetNineTaskList, pb.CmdEnum_CmdEnum_GetNineTaskReward, pb.CmdEnum_CmdEnum_GetNineGroupReward, pb.CmdEnum_CmdEnum_HomeInteractiveNumUp, pb.CmdEnum_CmdEnum_GetActivityTaskListReward, pb.CmdEnum_CmdEnum_RTATask: // M08 t8
		s.handleM08Cmd(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_Mails: // 11000 Mails
		s.handleMails(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AddArmorGirlHeart: // 4032 AddArmorGirlHeart
		s.handleAddArmorGirlHeart(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_UnlcokFavor: // 4063 UnlcokFavor
		s.handleUnlcokFavor(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FavorRemould: // 4064 FavorRemould
		s.handleFavorRemould(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_FavorRemouldSelect: // 4065 FavorRemouldSelect
		s.handleFavorRemouldSelect(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_LockFavorRemould: // 4066 LockFavorRemould
		s.handleLockFavorRemould(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ArmorGirlWearAndTearCatBall: // 4058
		s.handleArmorGirlWearAndTearCatBall(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SuperCatBallUpLevel: // 4056
		s.handleSuperCatBallUpLevel(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SuperCatBallUpStar: // 4057
		s.handleSuperCatBallUpStar(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SuperCatBallDecompose: // 4059
		s.handleSuperCatBallDecompose(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SuperCatBallLock: // 4060
		s.handleSuperCatBallLock(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SuperCatBallHangarExpansion: // 4062
		s.handleSuperCatBallHangarExpansion(conn, pkt, state)
	case pb.Cmd_Move: // 6002
		s.handleMove(conn, pkt, state)
	case pb.Cmd_MapEvent: // 6003
		s.handleMapEvent(conn, pkt, state)
	case pb.Cmd_FightStart: // 6004
		s.handleFightStart(conn, pkt, state)
	case pb.Cmd_Transmit: // 6012
		s.handleTransmit(conn, pkt, state)
	case pb.Cmd_BattleStart: // 6013
		s.handleBattleStart(conn, pkt, state)
	case pb.Cmd_RoundStart: // 6015
		s.handleRoundStart(conn, pkt, state)
	case pb.Cmd_RoundSkill: // 6017
		s.handleRoundSkill(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_RoundSupportSkill: // 6028 支援技释放（C2S 仅 supportType）
		s.handleRoundSupportSkill(conn, pkt, state)
	case pb.Cmd_RoundEnd: // 6019
		s.handleRoundEnd(conn, pkt, state)
	case pb.Cmd_QuitSection: // 6008：战斗中从系统菜单「撤退」退出地图
		s.handleQuitSection(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_ALLPoolInfo: // 7001 全量卡池快照（空请求兼容）
		s.handleALLPoolInfo(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_DrawCard: // 7002 单抽(type=1)/十连(type=2)
		s.handleDrawCard(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_CardGetReward: // 7003 积分兑换（fail-closed，见 t80 OPEN）
		s.handleCardGetReward(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_GetHistoryRecord: // 7005 抽卡历史分页
		s.handleGetHistoryRecord(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_DrawCardNew: // 7007 特殊池单抽（真抽卡，t88 S4-S6）
		s.handleDrawCardNew(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SelectResult: // 7008 抽后选择确认（真确认，t88 S4-S6）
		s.handleSelectResult(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BuyCard: // 7009 JP 兑换角色（fail-closed，t88 S4-S6）
		s.handleBuyCard(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_CardCurrencyTransformClear: // 7011 JP 币转换清除（容忍）
		s.handleCardCurrencyTransformClear(conn, pkt, state)
	case 6022: // Cmd_AutoBattle
		s.handleAutoBattle(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SetAutoConfBoss: // 6032 SetAutoConfBoss（t9 目标偏好，实机 22:33:46/48/53 打进来全落 Unknown）
		s.handleSetAutoConfBoss(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_BattleBuyGoods: // 6007
		s.handleBattleBuyGoods(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_SwitchEvent: // 6009
		s.handleSwitchEvent(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_AutoTarget: // 6025
		s.handleAutoTarget(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_EdoTensei: // 6026
		s.handleEdoTensei(conn, pkt, state)
	case pb.CmdEnum_CmdEnum_RecordGuideStep: // 10034
		s.handleRecordGuideStep(conn, pkt, state)
	case 10021: // Cmd_ChangeGuide
		s.handleChangeGuide(conn, pkt, state)
	case 9100: // Cmd_SyncLogPacket
		s.handleSyncLogPacket(conn, pkt, state)
	default:
		log.Printf("[WARN][TCP] Unknown msgId=%d uid=%d remote=%s", pkt.MsgID, state.uid, remoteAddrString(conn))
		// Mirror the HTTP path: push an explicit ErrorMsg so the client
		// surfaces ErrorMessageHandler immediately instead of hanging on
		// WaitForServer retries + loading UI.
		s.sendTCPError(conn, state, 9998)
		return fmt.Sprintf("unknown_msg_id=%d", pkt.MsgID)
	}
	return ""
}

func marshalErrorMsgS2C(code int32) []byte {
	errBytes, err := proto.Marshal(&pb.ErrorMsg_S2C{ErrorCode: proto.Int32(code)})
	if err != nil {
		log.Printf("[NET] marshal ErrorMsg_S2C(code=%d) failed: %v; using protowire fallback", code, err)
		b := protowire.AppendTag(nil, 1, protowire.VarintType)
		b = protowire.AppendVarint(b, uint64(code))
		return b
	}
	return errBytes
}

func (s *TCPServer) sendTCPError(conn net.Conn, state *tcpConnState, code int32) {
	if conn == nil {
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_Error), marshalErrorMsgS2C(code))
}

func (s *TCPServer) registerConnMeta(conn net.Conn, state *tcpConnState) *tcpConnMeta {
	if s == nil || conn == nil {
		return nil
	}
	now := time.Now()
	seq := s.connSeq.Add(1)
	meta := &tcpConnMeta{
		conn:         conn,
		state:        state,
		sessionID:    fmt.Sprintf("tcp-%d", seq),
		remoteAddr:   remoteAddrString(conn),
		connectedAt:  now,
		lastActiveAt: now,
	}
	if state != nil {
		meta.uid = state.uid
		meta.token = state.token
		meta.serverType = state.serverType
	}
	s.onlineMetaMu.Lock()
	if s.connMeta == nil {
		s.connMeta = make(map[net.Conn]*tcpConnMeta)
	}
	s.connMeta[conn] = meta
	s.onlineMetaMu.Unlock()
	return meta
}

func (s *TCPServer) updateConnMetaFromState(conn net.Conn, state *tcpConnState, cmdID int32, now time.Time) {
	if s == nil || conn == nil {
		return
	}
	var uid, serverType, battleType, battleID int32
	var token, playSession string
	var inBattle bool
	if state != nil {
		uid = state.uid
		token = state.token
		serverType = state.serverType
		battleType = state.battleType
		playSession = state.playSessionID
		if state.fightingBattleID > 0 {
			battleID = state.fightingBattleID
		} else if state.lastStartedBattleID > 0 {
			battleID = state.lastStartedBattleID
		}
		// Sample engine safely before acquiring leaf lock onlineMetaMu.
		if state.combatEngine != nil && !state.battleEnded {
			inBattle = state.combatEngine.GMIsActive()
			if bt := state.combatEngine.GetBattleType(); bt != 0 {
				battleType = bt
			}
		}
	}

	s.onlineMetaMu.Lock()
	if meta := s.connMeta[conn]; meta != nil {
		meta.uid = uid
		meta.token = token
		meta.serverType = serverType
		meta.lastActiveAt = now
		if cmdID != int32(pb.Cmd_HeartBeat) || meta.lastCmdID == 0 {
			meta.lastCmdID = cmdID
		}
		meta.inBattle = inBattle
		meta.battleType = battleType
		meta.battleID = battleID
		meta.playSession = playSession
	}
	s.onlineMetaMu.Unlock()
}

func (s *TCPServer) resetConnMetaIdentity(conn net.Conn) {
	if s == nil || conn == nil {
		return
	}
	s.onlineMetaMu.Lock()
	if meta := s.connMeta[conn]; meta != nil {
		meta.uid = 0
		meta.token = ""
		meta.serverType = 0
		meta.inBattle = false
		meta.battleType = 0
		meta.battleID = 0
		meta.playSession = ""
	}
	s.onlineMetaMu.Unlock()
}

func (s *TCPServer) unregisterConnMeta(conn net.Conn) (tcpConnMeta, bool) {
	if s == nil || conn == nil {
		return tcpConnMeta{}, false
	}
	s.onlineMetaMu.Lock()
	meta, ok := s.connMeta[conn]
	var out tcpConnMeta
	if ok && meta != nil {
		out = *meta
		delete(s.connMeta, conn)
	}
	s.onlineMetaMu.Unlock()
	return out, ok
}

func (s *TCPServer) connKickReason(conn net.Conn) string {
	if s == nil || conn == nil {
		return ""
	}
	s.onlineMetaMu.RLock()
	var reason string
	if meta := s.connMeta[conn]; meta != nil {
		reason = meta.kickReason
	}
	s.onlineMetaMu.RUnlock()
	return reason
}

func battleKindLabel(battleType int32) string {
	switch battleType {
	case 0:
		return "PROLOGUE"
	case 1:
		return "PVE_MAIN"
	case 2:
		return "PVE_HARD"
	case storage.BattleTypeMaterial: // 3
		return "MATERIAL"
	case storage.BattleTypeCounterfeit: // 4
		return "COUNTERFEIT"
	case 5:
		return "SPIRE"
	case 6:
		return "PVP"
	case 7:
		return "TRIAL"
	case storage.BattleTypeEventQuest: // 8
		return "EVENT_QUEST"
	case 9:
		return "ACTIVITY"
	case storage.WeeklyBossBattleType: // 10
		return "WEEKLY_BOSS"
	case storage.BattleTypeDarkArea: // 11
		return "DARK_AREA"
	case 14:
		return "WORLD_BOSS"
	case storage.BattleTypeGuildGvg: // 15
		return "GUILD_GVG"
	case 18:
		return "RTA"
	case 19:
		return "CATBALL"
	case 20:
		return "ROGUE"
	default:
		if battleType > 0 {
			return fmt.Sprintf("BATTLE_%d", battleType)
		}
		return "PVE"
	}
}

// GMOnlinePlayers returns a thread-safe, UID-sorted snapshot of currently online
// players with session timing, last protocol CmdID, remote address, and live
// battle status. No server locks are held when returning to the caller.
func (s *TCPServer) GMOnlinePlayers() []GMOnlinePlayer {
	if s == nil {
		return []GMOnlinePlayer{}
	}

	s.onlineMetaMu.RLock()
	snaps := make([]tcpConnMeta, 0, len(s.connMeta))
	for _, meta := range s.connMeta {
		if meta != nil && meta.uid > 0 {
			snaps = append(snaps, *meta)
		}
	}
	s.onlineMetaMu.RUnlock()

	type aggPlayer struct {
		player         GMOnlinePlayer
		connectedAt    time.Time
		lastActiveAt   time.Time
		lastCmdAt      time.Time
		battleType     int32
		hasBattleType  bool
		hasBattleState bool
	}

	byUID := make(map[int32]*aggPlayer, len(snaps))
	for _, snap := range snaps {
		if s.store != nil && snap.serverType != 5 && snap.token != "" &&
			!s.store.GMHasCurrentPlayerToken(snap.uid, snap.token) {
			continue
		}
		agg, exists := byUID[snap.uid]
		if !exists {
			sessID := snap.sessionID
			if snap.inBattle && snap.playSession != "" {
				sessID = snap.playSession
			}
			agg = &aggPlayer{
				player: GMOnlinePlayer{
					UID:        snap.uid,
					RemoteAddr: snap.remoteAddr,
					LastCmdID:  snap.lastCmdID,
					InBattle:   snap.inBattle,
					BattleID:   snap.battleID,
					SessionID:  sessID,
				},
				connectedAt:    snap.connectedAt,
				lastActiveAt:   snap.lastActiveAt,
				battleType:     snap.battleType,
				hasBattleType:  snap.inBattle || snap.battleType != 0,
				hasBattleState: snap.inBattle,
			}
			if snap.lastCmdID != 0 {
				agg.lastCmdAt = snap.lastActiveAt
			}
			byUID[snap.uid] = agg
			continue
		}

		if !snap.connectedAt.IsZero() && (agg.connectedAt.IsZero() || snap.connectedAt.Before(agg.connectedAt)) {
			agg.connectedAt = snap.connectedAt
		}
		if snap.lastActiveAt.After(agg.lastActiveAt) {
			agg.lastActiveAt = snap.lastActiveAt
			if snap.remoteAddr != "" {
				agg.player.RemoteAddr = snap.remoteAddr
			}
		} else if agg.player.RemoteAddr == "" && snap.remoteAddr != "" {
			agg.player.RemoteAddr = snap.remoteAddr
		}
		if snap.lastCmdID != 0 && (agg.player.LastCmdID == 0 || !snap.lastActiveAt.Before(agg.lastCmdAt)) {
			agg.player.LastCmdID = snap.lastCmdID
			agg.lastCmdAt = snap.lastActiveAt
		}
		if snap.inBattle {
			agg.player.InBattle = true
			agg.hasBattleState = true
			agg.battleType = snap.battleType
			agg.hasBattleType = true
			if snap.battleID > 0 {
				agg.player.BattleID = snap.battleID
			}
			if snap.playSession != "" {
				agg.player.SessionID = snap.playSession
			}
		} else if !agg.hasBattleState && snap.battleID > 0 && agg.player.BattleID == 0 {
			agg.player.BattleID = snap.battleID
		}
		if agg.player.SessionID == "" && snap.sessionID != "" {
			agg.player.SessionID = snap.sessionID
		}
	}

	// Merge currently active HTTP-only presence leases so GMOnlinePlayers aligns
	// with GMOnlineCount even before/after a TCP socket opens.
	if s.store != nil {
		if tracker := gmPresenceForStore(s.store); tracker != nil {
			trackerNow := tracker.now()
			tracker.mu.Lock()
			httpLeases := make([]gmPresenceLease, 0, len(tracker.http))
			for uid, lease := range tracker.http {
				if !trackerNow.Before(lease.expiresAt) {
					delete(tracker.http, uid)
					continue
				}
				httpLeases = append(httpLeases, lease)
			}
			ttl := tracker.ttl
			tracker.mu.Unlock()

			for _, lease := range httpLeases {
				if _, exists := byUID[lease.uid]; exists {
					continue
				}
				if !s.store.GMHasCurrentPlayerToken(lease.uid, lease.token) {
					continue
				}
				seenAt := lease.expiresAt.Add(-ttl)
				byUID[lease.uid] = &aggPlayer{
					player: GMOnlinePlayer{
						UID:       lease.uid,
						SessionID: "http",
					},
					connectedAt:  seenAt,
					lastActiveAt: seenAt,
				}
			}
		}
	}

	if len(byUID) == 0 {
		return []GMOnlinePlayer{}
	}

	// Snapshot active combat engine pointers under combatEngineMu, then inspect
	// each engine outside all server locks.
	s.combatEngineMu.RLock()
	engines := make(map[int32]*combat.CombatEngine, len(byUID))
	for uid := range byUID {
		if eng := s.combatEngines[uid]; eng != nil {
			engines[uid] = eng
		}
	}
	s.combatEngineMu.RUnlock()

	now := time.Now()
	out := make([]GMOnlinePlayer, 0, len(byUID))
	for uid, agg := range byUID {
		p := agg.player
		if eng := engines[uid]; eng != nil && eng.GMIsActive() {
			p.InBattle = true
			agg.battleType = eng.GetBattleType()
			agg.hasBattleType = true
		}
		if s.combat != nil && s.combat.RTA != nil && s.combat.RTA.IsInLiveBattle(uid) {
			p.InBattle = true
			p.BattleKind = "RTA"
		}
		if p.InBattle {
			if p.BattleKind == "" {
				if agg.hasBattleType {
					p.BattleKind = battleKindLabel(agg.battleType)
				} else {
					p.BattleKind = "PVE"
				}
			}
		} else {
			p.BattleKind = ""
			p.BattleID = 0
		}

		if !agg.connectedAt.IsZero() {
			p.ConnectedAtUnix = agg.connectedAt.Unix()
		}
		if !agg.lastActiveAt.IsZero() {
			p.LastActiveUnix = agg.lastActiveAt.Unix()
		}
		if p.ConnectedAtUnix > 0 {
			onlineSec := now.Unix() - p.ConnectedAtUnix
			if onlineSec < 0 {
				onlineSec = 0
			}
			p.OnlineSeconds = onlineSec
		}
		out = append(out, p)
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].UID < out[j].UID
	})
	return out
}

// GMKickPlayer cleanly closes all active TCP connections belonging to uid and
// records a [GM-AUDIT] entry. Returns true if at least one active session was
// found and closed.
func (s *TCPServer) GMKickPlayer(uid int32, reason string) bool {
	if s == nil || uid <= 0 {
		return false
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "kicked_by_gm"
	}

	var conns []net.Conn
	var sessionIDs []string
	s.onlineMetaMu.Lock()
	for conn, meta := range s.connMeta {
		if meta != nil && meta.uid == uid {
			meta.kickReason = reason
			conns = append(conns, conn)
			sessionIDs = append(sessionIDs, meta.sessionID)
		}
	}
	s.onlineMetaMu.Unlock()

	if len(conns) == 0 {
		return false
	}

	if s.store != nil {
		if tracker := gmPresenceForStore(s.store); tracker != nil {
			tracker.mu.Lock()
			delete(tracker.http, uid)
			for state, lease := range tracker.tcp {
				if lease.uid == uid {
					delete(tracker.tcp, state)
				}
			}
			tracker.mu.Unlock()
		}
	}

	for _, conn := range conns {
		if conn != nil {
			_ = conn.Close()
		}
	}

	sort.Strings(sessionIDs)
	logging.LogAudit("action=kick_player uid=%d closed_conns=%d reason=%q sessions=%v",
		uid, len(conns), reason, sessionIDs)
	return true
}

// isRTAScopedAllowedCmd restricts RTALogin-only connections (serverType == 5, no session token)
// to heartbeat, RTA room/matchmaking commands, and RTA combat-round commands.
func isRTAScopedAllowedCmd(msgID int32) bool {
	switch pb.CmdEnum(msgID) {
	case pb.Cmd_HeartBeat,
		pb.CmdEnum_CmdEnum_RTALogin,
		pb.CmdEnum_CmdEnum_RTAMain,
		pb.CmdEnum_CmdEnum_RTAMatch,
		pb.CmdEnum_CmdEnum_RTACancelMatch,
		pb.CmdEnum_CmdEnum_RTAEnterRoom,
		pb.CmdEnum_CmdEnum_RTAPreBan,
		pb.CmdEnum_CmdEnum_RTAPick,
		pb.CmdEnum_CmdEnum_RTABan,
		pb.CmdEnum_CmdEnum_RTAChangePosition,
		pb.CmdEnum_CmdEnum_Reconnect,
		pb.CmdEnum_CmdEnum_RTAExpression,
		pb.CmdEnum_CmdEnum_GetRTABattleLog,
		pb.CmdEnum_CmdEnum_GetRTARankList,
		pb.CmdEnum_CmdEnum_GetHallOfFame,
		pb.CmdEnum_CmdEnum_Preliminary,
		pb.Cmd_EnterSection,
		pb.Cmd_FightStart,
		pb.Cmd_QuitSection,
		pb.Cmd_BattleStart,
		pb.Cmd_RoundStart,
		pb.Cmd_RoundSkill,
		pb.Cmd_RoundEnd,
		6022,
		pb.CmdEnum_CmdEnum_AutoTarget,
		pb.CmdEnum_CmdEnum_RoundSupportSkill:
		return true
	default:
		return false
	}
}

// shouldLogRequest 决定是否将一次协议请求写入流量日志。
// 正常的 9999 HeartBeat 在后台静默保活，不刷屏日志；若出现错误仍照常落盘便于排障。
func shouldLogRequest(cmdID int32, reqErr string) bool {
	if cmdID == int32(pb.Cmd_HeartBeat) && reqErr == "" {
		return false
	}
	return true
}
