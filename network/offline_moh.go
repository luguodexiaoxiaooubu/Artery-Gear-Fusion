package network

import (
	"context"
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/combat"
	"server/config"
	"server/game"
	"server/handler"
	"server/pb"
	"server/storage"
)

const (
	defaultOfflineMOHMaxConcurrent  = 64
	defaultOfflineMOHMaxTurnsPerBat = 300

	// 服务端逐回合实时代打默认节奏（贴近客户端 2x 速自动作战体感，随实际战况动态决定时长，
	// 不再使用脱离战斗内容的固定 30s 节流；可通过 AGF_OFFLINE_MOH_SPEED 倍率调整）。
	defaultOfflineMOHBattleEnterMS    = 1500
	defaultOfflineMOHWaveTransitionMS = 1500
	defaultOfflineMOHNormalTurnMS     = 1500
	defaultOfflineMOHUltOrSupTurnMS   = 2500
	defaultOfflineMOHRoundSettleMS    = 1500
)

// OfflineMOHPace 描述服务端实时代打各阶段的真实步进耗时。
type OfflineMOHPace struct {
	BattleEnter    time.Duration
	WaveTransition time.Duration
	NormalTurn     time.Duration
	UltOrSupTurn   time.Duration
	RoundSettle    time.Duration
}

func defaultOfflineMOHPace() OfflineMOHPace {
	speed := 1.0
	if raw := strings.TrimSpace(os.Getenv("AGF_OFFLINE_MOH_SPEED")); raw != "" {
		if v, err := strconv.ParseFloat(raw, 64); err == nil && v > 0 {
			if v < 0.25 {
				v = 0.25
			} else if v > 10.0 {
				v = 10.0
			}
			speed = v
		}
	}
	scale := func(ms int) time.Duration {
		return time.Duration(float64(ms)/speed) * time.Millisecond
	}
	return OfflineMOHPace{
		BattleEnter:    scale(defaultOfflineMOHBattleEnterMS),
		WaveTransition: scale(defaultOfflineMOHWaveTransitionMS),
		NormalTurn:     scale(defaultOfflineMOHNormalTurnMS),
		UltOrSupTurn:   scale(defaultOfflineMOHUltOrSupTurnMS),
		RoundSettle:    scale(defaultOfflineMOHRoundSettleMS),
	}
}

// OfflineMOHRoundRunner 是单轮离线代理战斗的执行器签名（生产默认走真实 CombatEngine，单测可注入）。
type OfflineMOHRoundRunner func(ctx context.Context, spec *storage.OfflineMOHJobSpec) (isWin bool, supportIDs []int32, ok bool)

type offlineMOHWorker struct {
	instanceID string
	cancel     context.CancelFunc
	done       chan struct{}
}

// OfflineMOHManager 管理断线后仍在服务端后台继续推进的「离线代理作战（3011）」托管协程。
//
// 并发与一致性保证：
//   - 每个 UID 至多运行一个后台 worker；
//   - 所有前台入口（6001 重连 / 2002 新进图 / 2009 取消重连 / 6029 拉战报 / 10019 人工停单）
//     在操作 MOH 状态前均先调用 CancelAndWait(uid)，保证函数返回时后台零并发结算；
//   - 战斗推演阶段受全局并发信号量限流，轮间等待阶段不占计算槽位且随时可被 ctx 中断；
//   - 结算直接复用 Store.SettleOnHookRound，与在线代理保持完全一致的体力/掉落/经验/自动分解与停单闸。
type OfflineMOHManager struct {
	store      *storage.Store
	rootCtx    context.Context
	rootCancel context.CancelFunc

	mu      sync.Mutex
	stopped bool
	workers map[int32]*offlineMOHWorker
	wg      sync.WaitGroup
	sem     chan struct{}

	roundIntervalFn func(spec *storage.OfflineMOHJobSpec) time.Duration
	roundRunner     OfflineMOHRoundRunner
	paceOverride    *OfflineMOHPace
}

// NewOfflineMOHManager 创建离线代理作战托管器。
func NewOfflineMOHManager(store *storage.Store) *OfflineMOHManager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &OfflineMOHManager{
		store:      store,
		rootCtx:    ctx,
		rootCancel: cancel,
		workers:    make(map[int32]*offlineMOHWorker),
		sem:        make(chan struct{}, defaultOfflineMOHMaxConcurrent),
	}
	m.roundRunner = m.runOfflineMOHSectionRound
	return m
}

// SetPaceForTest 覆写逐回合实时代打步进节奏（仅用于单测快速/精确验证；传 nil 恢复默认节奏）。
func (m *OfflineMOHManager) SetPaceForTest(pace *OfflineMOHPace) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if pace == nil {
		m.paceOverride = nil
	} else {
		cp := *pace
		m.paceOverride = &cp
	}
}

func (m *OfflineMOHManager) currentPace() OfflineMOHPace {
	if m != nil {
		m.mu.Lock()
		ov := m.paceOverride
		m.mu.Unlock()
		if ov != nil {
			return *ov
		}
	}
	return defaultOfflineMOHPace()
}

// SetRoundIntervalFunc 覆写额外轮间等待计算函数（仅用于配合自定义测试 runner；默认 nil，由逐回合代打自然控速）。
func (m *OfflineMOHManager) SetRoundIntervalFunc(fn func(spec *storage.OfflineMOHJobSpec) time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.roundIntervalFn = fn
}

// SetRoundRunnerForTest 覆写单轮战斗执行器（仅用于定向单测控制胜负或慢速取消窗口）。
func (m *OfflineMOHManager) SetRoundRunnerForTest(fn OfflineMOHRoundRunner) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		m.roundRunner = m.runOfflineMOHSectionRound
	} else {
		m.roundRunner = fn
	}
}

// MaybeStartOnDisconnect 在战斗 TCP 连接断开时检查玩家是否开启了离线代理作战（3011），
// 满足条件则将未完成的代理会话平滑交接给后台 worker 继续推进。
func (m *OfflineMOHManager) MaybeStartOnDisconnect(uid int32, disconnectReason string) bool {
	if m == nil || m.store == nil || uid <= 0 {
		return false
	}
	if disconnectReason == "server_shutdown" {
		return false
	}
	if !handler.IsOfflineMOHEnabled() {
		return false
	}
	return m.startIfEligible(uid, "disconnect:"+disconnectReason)
}

// ResumePersistedSessions 在服务端重启且配表加载完成后，恢复磁盘上未封存且处于离线托管态的代理会话。
func (m *OfflineMOHManager) ResumePersistedSessions() int {
	if m == nil || m.store == nil || !handler.IsOfflineMOHEnabled() {
		return 0
	}
	uids := m.store.ListPersistedOfflineMOHUIDs()
	resumed := 0
	for _, uid := range uids {
		if m.startIfEligible(uid, "startup_resume") {
			resumed++
		}
	}
	if resumed > 0 {
		log.Printf("[MOH][OFFLINE] resumed %d persisted offline MOH session(s) on startup", resumed)
	}
	return resumed
}

func (m *OfflineMOHManager) startIfEligible(uid int32, trigger string) bool {
	for {
		spec, ok := m.store.CanContinueMOHOffline(uid)
		if !ok || spec == nil {
			return false
		}

		m.mu.Lock()
		if m.stopped {
			m.mu.Unlock()
			return false
		}
		if existing := m.workers[uid]; existing != nil {
			if existing.instanceID == spec.InstanceID {
				m.mu.Unlock()
				return true
			}
			existing.cancel()
			done := existing.done
			m.mu.Unlock()
			<-done
			continue
		}

		if !m.store.MarkMOHOfflineActive(uid, spec.InstanceID, true) {
			m.mu.Unlock()
			return false
		}

		ctx, cancel := context.WithCancel(m.rootCtx)
		w := &offlineMOHWorker{
			instanceID: spec.InstanceID,
			cancel:     cancel,
			done:       make(chan struct{}),
		}
		m.workers[uid] = w
		m.wg.Add(1)
		m.mu.Unlock()

		log.Printf("[MOH][OFFLINE] started worker uid=%d instance=%s section=%d bType=%d squad=%d rounds=%d/%d trigger=%s",
			uid, spec.InstanceID, spec.SectionID, spec.BattleType, spec.SquadID, spec.InitialRounds, spec.PlanCount, trigger)
		go m.runWorker(ctx, w, spec)
		return true
	}
}

// CancelAndWait 取消并同步等待 uid 的离线代理后台 worker 完全退出。
// 返回后可安全在前台读取/交接/封存该玩家的 MOH 状态，保证零并发竞态。
func (m *OfflineMOHManager) CancelAndWait(uid int32) {
	if m == nil || uid <= 0 {
		return
	}
	for {
		m.mu.Lock()
		w := m.workers[uid]
		if w == nil {
			m.mu.Unlock()
			return
		}
		w.cancel()
		done := w.done
		m.mu.Unlock()
		<-done
	}
}

// IsRunning 报告 uid 当前是否有活跃的离线代理后台 worker。
func (m *OfflineMOHManager) IsRunning(uid int32) bool {
	if m == nil || uid <= 0 {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.workers[uid] != nil
}

// StopAll 在服务端优雅停机时取消并等待全部后台离线代理 worker 退出。
// 不清盘 OfflineActive，确保下次重启后可通过 ResumePersistedSessions 继续执行。
func (m *OfflineMOHManager) StopAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.stopped = true
	m.mu.Unlock()
	m.rootCancel()
	m.wg.Wait()
}

func (m *OfflineMOHManager) getHooks() (func(*storage.OfflineMOHJobSpec) time.Duration, OfflineMOHRoundRunner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.roundIntervalFn, m.roundRunner
}

func (m *OfflineMOHManager) runWorker(ctx context.Context, w *offlineMOHWorker, initialSpec *storage.OfflineMOHJobSpec) {
	defer func() {
		m.mu.Lock()
		if cur := m.workers[initialSpec.UID]; cur == w {
			delete(m.workers, initialSpec.UID)
		}
		m.mu.Unlock()
		close(w.done)
		m.wg.Done()
	}()

	uid := initialSpec.UID
	instanceID := initialSpec.InstanceID

	for {
		if ctx.Err() != nil {
			log.Printf("[MOH][OFFLINE] worker canceled uid=%d instance=%s", uid, instanceID)
			return
		}

		spec, ok := m.store.CanContinueMOHOffline(uid)
		if !ok || spec == nil || spec.InstanceID != instanceID || !spec.OfflineActive {
			log.Printf("[MOH][OFFLINE] worker exit (session no longer offline-active) uid=%d instance=%s", uid, instanceID)
			return
		}

		intervalFn, runner := m.getHooks()
		interval := time.Duration(0)
		if intervalFn != nil {
			interval = intervalFn(spec)
		}
		roundStart := time.Now()

		// 1. 服务端实时代打：真实 runner 内部仅在每回合纯计算瞬间占用并发槽位，
		//    步进等待期间释放槽位并随时响应 ctx 取消；自定义测试 runner 同样安全受控。
		isWin, supportIDs, runOK := runner(ctx, spec)

		if ctx.Err() != nil {
			return
		}
		if !runOK {
			log.Printf("[MOH][OFFLINE] battle simulation aborted/unavailable uid=%d section=%d bType=%d -> stopping worker",
				uid, spec.SectionID, spec.BattleType)
			unlock := m.store.LockUID(uid)
			m.store.MarkMOHOfflineActive(uid, instanceID, false)
			unlock()
			return
		}

		// 2. 可选轮间补充等待（仅当显式注入了 roundIntervalFn 时生效）。
		if remaining := interval - time.Since(roundStart); remaining > 0 {
			if !sleepWithContext(ctx, remaining) {
				return
			}
		}

		if ctx.Err() != nil {
			return
		}

		// 3. 获取 per-UID 互斥锁（与 HTTPGateway.lockUID 同锁序），复用在线代理同一套真实结算与四道停单闸。
		unlock := m.store.LockUID(uid)
		if ctx.Err() != nil || !m.store.VerifyMOHOfflineInstanceActive(uid, instanceID) {
			unlock()
			log.Printf("[MOH][OFFLINE] worker skip settle (session state changed) uid=%d instance=%s", uid, instanceID)
			return
		}
		res, err := m.store.SettleOnHookRound(uid, spec.SectionID, isWin, supportIDs)
		if err != nil {
			m.store.MarkMOHOfflineActive(uid, instanceID, false)
			unlock()
			log.Printf("[MOH][OFFLINE] settle round error uid=%d section=%d: %v", uid, spec.SectionID, err)
			return
		}
		unlock()
		if res == nil {
			return
		}
		log.Printf("[MOH][OFFLINE] settled round uid=%d instance=%s section=%d win=%v rounds=%d recorded=%v stop=%q",
			uid, instanceID, spec.SectionID, isWin, res.Rounds, res.Recorded, res.Stopped)
		if res.Stopped != "" || !res.Recorded {
			return
		}
	}
}

func sleepWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	select {
	case <-ctx.Done():
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		return false
	case <-timer.C:
		return true
	}
}

func (m *OfflineMOHManager) withComputeSlot(ctx context.Context, fn func()) bool {
	if m == nil || m.sem == nil {
		if ctx.Err() != nil {
			return false
		}
		fn()
		return true
	}
	select {
	case m.sem <- struct{}{}:
	case <-ctx.Done():
		return false
	}
	defer func() { <-m.sem }()
	if ctx.Err() != nil {
		return false
	}
	fn()
	return true
}

// resolveOfflineMOHBattleIDs 解析可代理关卡在一轮完整挑战中须依次打完的战斗 ID 链。
func resolveOfflineMOHBattleIDs(sectionID, battleType, type2 int32) ([]int32, bool) {
	cfg := config.GetConfigManager()
	if cfg == nil || sectionID <= 0 || sectionID == prologueSectionID {
		return nil, false
	}

	validBattle := func(bid int32) bool {
		if bid <= 0 {
			return false
		}
		b, ok := cfg.GetBattle(bid)
		return ok && b != nil && len(b.EnemyWave) > 0
	}

	collectMapChain := func() []int32 {
		first := cfg.FirstCombatPointInMap(sectionID)
		if first == 0 {
			return nil
		}
		var ids []int32
		seenEvents := make(map[int32]bool, 8)
		for cur := first; cur != 0 && !seenEvents[cur]; cur = cfg.NextCombatEventInMap(sectionID, cur) {
			seenEvents[cur] = true
			if bid, ok := cfg.BattleIDForMapEventResolved(cur); ok && validBattle(bid) {
				ids = append(ids, bid)
			}
		}
		return ids
	}

	parseSingle := func(raw string) ([]int32, bool) {
		n, err := strconv.Atoi(strings.TrimSpace(raw))
		if err != nil || !validBattle(int32(n)) {
			return nil, false
		}
		return []int32{int32(n)}, true
	}

	switch battleType {
	case battleTypeMaterial:
		if c, ok := buildMaterialSectionContent(sectionID); ok {
			return parseSingle(c.battleID)
		}
		return nil, false
	case battleTypeCounterfeit:
		if c, st := counterfeitSectionContent(sectionID); st == counterfeitOK {
			return parseSingle(c.battleID)
		}
		return nil, false
	case battleTypeWeeklyBoss:
		if c, ok := weeklyBossSectionContent(sectionID, battleType); ok {
			return parseSingle(c.battleID)
		}
		return nil, false
	case battleTypeTimeMain:
		if ids := collectMapChain(); len(ids) > 0 {
			return ids, true
		}
		if c, ok := buildTimeMainSectionContent(sectionID, type2); ok {
			return parseSingle(c.battleID)
		}
		return nil, false
	default:
		if ids := collectMapChain(); len(ids) > 0 {
			return ids, true
		}
		if c, ok := buildSectionContentForType(sectionID, battleType); ok {
			return parseSingle(c.battleID)
		}
		return nil, false
	}
}

// runOfflineMOHSectionRound 使用真实 CombatEngine + 玩家自动战斗方案完整推演一轮代理作战。
func (m *OfflineMOHManager) runOfflineMOHSectionRound(ctx context.Context, spec *storage.OfflineMOHJobSpec) (bool, []int32, bool) {
	if m == nil || m.store == nil || spec == nil {
		return false, nil, false
	}
	battleIDs, ok := resolveOfflineMOHBattleIDs(spec.SectionID, spec.BattleType, spec.Type2)
	if !ok || len(battleIDs) == 0 {
		log.Printf("[MOH][OFFLINE] failed to resolve battle chain uid=%d section=%d bType=%d",
			spec.UID, spec.SectionID, spec.BattleType)
		return false, nil, false
	}

	cfg := config.GetConfigManager()
	rejectionOn := cfg.RejectionAvailableForBattleType(spec.BattleType)

	// 在 per-UID 锁下一次性拍出战斗快照与自动偏好，随后立刻放锁再跑纯内存 CombatEngine，
	// 既避免与并发 10002/HTTP 读写竞态，又不阻塞玩家前台请求。
	unlockSnap := m.store.LockUID(spec.UID)
	squadSnap, squadPb := game.BuildSquadSnapshotWithSquad(m.store, spec.UID, spec.SectionID, spec.SquadID, rejectionOn)
	squadID := spec.SquadID
	if squadPb != nil && squadPb.GetId() > 0 {
		squadID = squadPb.GetId()
	}
	supType, supEnergy := m.store.GetSupportPrefs(spec.UID)

	var (
		supportUnits []*combat.SupportUnit
		supInit      int32
		supGain      int32
		supMax       int32
		supOn        bool
	)
	if spec.SectionID != prologueSectionID && spec.BattleType != 0 && cfg.GetSectionSupportAvailable(spec.BattleType, spec.SectionID) {
		supportUnits, supInit, supGain, supMax, supOn = tcpBuildSupportUnitsForSquad(m.store, spec.UID, spec.BattleType, squadID, spec.SectionID)
	}
	unlockSnap()

	if squadSnap == nil || len(squadSnap.Units) == 0 {
		log.Printf("[MOH][OFFLINE] empty squad snapshot uid=%d section=%d squad=%d",
			spec.UID, spec.SectionID, spec.SquadID)
		return false, nil, false
	}

	pace := m.currentPace()

	var (
		carryover  *combat.SquadCarryoverSnapshot
		supportIDs []int32
	)
	for idx, bid := range battleIDs {
		if ctx.Err() != nil {
			return false, nil, false
		}
		// 进战/切图加载步进（不占计算槽位，随时可被重连/取消中断）。
		if !sleepWithContext(ctx, pace.BattleEnter) {
			return false, nil, false
		}

		seedSession := fmt.Sprintf("offline_moh_%s_%d_%d_%d", spec.InstanceID, spec.InitialRounds, idx, time.Now().UnixNano())
		var eng *combat.CombatEngine
		if !m.withComputeSlot(ctx, func() {
			if carryover != nil {
				eng = combat.NewCombatEngineFromSquadWithCarryover(seedSession, bid, spec.UID, squadSnap, carryover)
			} else {
				eng = combat.NewCombatEngineFromSquad(seedSession, bid, spec.UID, squadSnap)
			}
			if eng == nil {
				return
			}
			eng.SetBattleType(spec.BattleType)
			eng.SetRejectionEnabled(rejectionOn)
			if supOn {
				// Build one set of mutable support slots per encounter. Presence belongs to the snapshot.
				slots := make([]*combat.SupportUnit, 0, len(supportUnits))
				for _, u := range supportUnits {
					if u != nil {
						slot := *u
						slot.Active = false
						slots = append(slots, &slot)
					}
				}
				eng.ConfigureSupport(slots, supInit, supGain, supMax, true)
			} else {
				eng.ConfigureSupport(nil, 0, 0, 0, false)
			}
			if carryover != nil {
				eng.ApplyPostConfigCarryover(carryover)
			}
			if len(supportIDs) == 0 {
				supportIDs = eng.SupportIDs()
			}
		}) {
			return false, nil, false
		}
		if eng == nil {
			return false, nil, false
		}

		win, finished := m.runOfflineCombatEngine(ctx, eng, spec.UID, spec.BattleType, squadID, supType, supEnergy, pace)
		if ctx.Err() != nil {
			return false, nil, false
		}
		if !finished || !win {
			if !sleepWithContext(ctx, pace.RoundSettle) {
				return false, nil, false
			}
			return false, supportIDs, true
		}
		carryover = combat.ExportSquadCarryover(eng, spec.SectionID, spec.PlaySessionID)
	}

	if !sleepWithContext(ctx, pace.RoundSettle) {
		return false, nil, false
	}
	return true, supportIDs, true
}

func (m *OfflineMOHManager) runOfflineCombatEngine(
	ctx context.Context,
	eng *combat.CombatEngine,
	uid int32,
	battleType, squadID int32,
	supType int32,
	supEnergy int32,
	pace OfflineMOHPace,
) (win bool, finished bool) {
	if eng == nil {
		return false, false
	}
	for turn := 0; turn < defaultOfflineMOHMaxTurnsPerBat; turn++ {
		if ctx.Err() != nil {
			return false, false
		}

		var (
			stepDone     bool
			stepWin      bool
			waveAdvanced bool
			stepDelay    time.Duration
		)
		if !m.withComputeSlot(ctx, func() {
			if eng.IsAllEnemiesDead() {
				if eng.AdvanceWave() {
					waveAdvanced = true
					return
				}
				stepDone, stepWin = true, true
				return
			}
			if eng.IsAllPlayersDead() {
				stepDone, stepWin = true, false
				return
			}

			actor := eng.AdvanceTimeline()
			if actor == nil {
				if eng.IsAllEnemiesDead() {
					if eng.AdvanceWave() {
						waveAdvanced = true
						return
					}
					stepDone, stepWin = true, true
					return
				}
				stepDone, stepWin = true, false
				return
			}

			usedUltOrSup := false
			if !eng.IsAllEnemiesDead() && !eng.IsAllPlayersDead() && !actor.IsDead {
				if actor.Side == combat.SideEnemy {
					_ = eng.EnemyAct()
				} else if !eng.IsActorStunned(actor.ID) {
					if offlineTryAutoSupport(eng, supType, supEnergy) {
						usedUltOrSup = true
					} else {
						turn := executeAutoTurn(m.store, uid, battleType, squadID, eng, actor, "", 0)
						if turn.skill != nil && turn.skill.SkillPos == 3 && turn.result != nil && turn.result.ErrorCode == 0 {
							usedUltOrSup = true
						}
					}
				}
			}

			eng.SkillFWWithLive(func(rt *combat.SkillFWLiveRuntime) {
				key := rt.RoundEndKeyLocked(actor)
				_ = rt.RunActorRoundEndLocked(key, actor)
			})
			eng.NextRound()

			if usedUltOrSup {
				stepDelay = pace.UltOrSupTurn
			} else {
				stepDelay = pace.NormalTurn
			}

			if eng.IsAllEnemiesDead() {
				if eng.AdvanceWave() {
					waveAdvanced = true
					return
				}
				stepDone, stepWin = true, true
				return
			}
			if eng.IsAllPlayersDead() {
				stepDone, stepWin = true, false
				return
			}
		}) {
			return false, false
		}

		// 先按本回合实际动作（普攻/小技能/必杀/支援）实时步进，再处理换波或收口。
		if stepDelay > 0 && !sleepWithContext(ctx, stepDelay) {
			return false, false
		}
		if waveAdvanced {
			if !sleepWithContext(ctx, pace.WaveTransition) {
				return false, false
			}
			continue
		}
		if stepDone {
			return stepWin, true
		}
	}

	if eng.IsAllEnemiesDead() {
		return true, true
	}
	return false, true
}

// offlineTryAutoSupport 复用在线 tcpTryAutoSupport 的支援阈值与动作码规则。
// 返回 true 表示火力支援占用了本回合行动。
func offlineTryAutoSupport(eng *combat.CombatEngine, supType, supEnergy int32) bool {
	if eng == nil || supType <= 0 {
		return false
	}
	enabled, pt, maxPt, check := eng.SupportPolicy()
	if !enabled || eng.SupportReady() == combat.SupportReadyRecall {
		return false
	}
	threshold := check
	if supEnergy == 2 {
		threshold = maxPt
	}
	if check <= 0 || pt < threshold {
		return false
	}
	var action int32
	switch supType {
	case 1:
		action = combat.SupportActionFirepower
	case 2:
		action = combat.SupportActionFloating
	case 3:
		action = combat.SupportActionAssist
	default:
		return false
	}
	bag, errCode := eng.BuildSupportPush(action)
	if errCode != int32(pb.Err_Success) {
		return false
	}
	// bag != nil 表示火力支援即时发射并占用本回合行动；bag == nil 表示浮空/援护入场，主角色继续出手。
	return bag != nil
}
