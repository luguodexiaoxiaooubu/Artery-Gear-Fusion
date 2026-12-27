package apprun

import (
	"context"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"server/config"
	"server/gm"
	"server/logging"
	"server/network"
	"server/pb"
	"server/skilltext"
	"server/storage"
)

const (
	defaultTCPAddr  = ":40007"
	defaultHTTPAddr = ":40080"
	defaultGMAddr   = "127.0.0.1:40090"

	tcpFallbackRetriesDesktop  = 2
	tcpFallbackDelayDesktop    = 350 * time.Millisecond
	httpFallbackRetriesDesktop = 3
	httpFallbackDelayDesktop   = 400 * time.Millisecond

	// On Android, give primary ports (:40007 / :40080) extra teardown retries during
	// in-process stop->start or watchdog recovery so ports stay pinned instead of drifting.
	tcpFallbackRetriesAndroid  = 5
	tcpFallbackDelayAndroid    = 300 * time.Millisecond
	httpFallbackRetriesAndroid = 5
	httpFallbackDelayAndroid   = 350 * time.Millisecond

	pprofStopTimeout        = 3 * time.Second
	gmStopTimeoutDesktop    = 5 * time.Second
	httpDrainTimeoutDesktop = 10 * time.Second
	// On Android, Service stop/onDestroy must persist SQLite before the OS watchdog kills the process.
	gmStopTimeoutAndroid    = 1500 * time.Millisecond
	httpDrainTimeoutAndroid = 2200 * time.Millisecond

	defaultAndroidGCPercent        = 35
	defaultAndroidMemLimitBytes    = int64(192 << 20)
	defaultAndroidIdleReclaimAfter = 45 * time.Second
	defaultAndroidIdleReclaimMinB  = uint64(16 << 20)
	defaultDesktopIdleReclaimAfter = 2 * time.Minute
	defaultDesktopIdleReclaimMinB  = uint64(64 << 20)
)

var (
	tcpFallbackPorts  = []int{40008, 40009, 40010, 40011, 40012, 40013, 40014, 40015, 40016}
	httpFallbackPorts = []int{40081, 40082, 40083, 40084, 40085}
)

// ServerRuntimeInfo reports the actual bound endpoints once RunServer finishes startup.
type ServerRuntimeInfo struct {
	TCPAddr      string
	TCPPort      int
	HTTPAddr     string
	HTTPPort     int
	GMAddr       string
	GMHandler    http.Handler
	Version      string
	RuntimeStats func() gm.RuntimeStatsSnapshot
}

// RunOptions controls RunServer lifecycle and integration hooks (desktop CLI, desktop GUI, Android JNI, tests).
type RunOptions struct {
	// Store overrides storage.GetStore() when non-nil (primarily for isolated tests).
	Store *storage.Store
	// ExtraLogOutput receives every stdlib log / slog line while the server is running.
	ExtraLogOutput io.Writer
	// DisableClientBridge forces the ADB client logcat bridge off regardless of env.
	DisableClientBridge bool
	// DisableGM skips starting the GM web server when true.
	DisableGM bool
	// GMInProcessOnly initializes the GM service in-process (exposing ServerRuntimeInfo.GMHandler)
	// without binding a TCP/HTTP port (:40090). Used by the unified desktop GUI so the standalone
	// web GM port remains dedicated to headless server deployments.
	GMInProcessOnly bool
	// FreezeStoreOnShutdown calls CancelPendingSnapshot() (permanent store freeze) before Save().
	// Standalone desktop main() sets true; reusable in-process runners (Android JNI, desktop GUI, restart tests)
	// leave it false so Store remains writable across Stop -> Start cycles in the same process.
	FreezeStoreOnShutdown bool
	// AllowPortFallback overrides AGF_PORT_FALLBACK when non-nil.
	AllowPortFallback *bool
	// OnReady is invoked once TCP, HTTP, and (if enabled) GM listeners are active.
	OnReady func(info ServerRuntimeInfo)
}

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	v := strings.TrimSpace(os.Getenv(key))
	return strings.EqualFold(v, "1") || strings.EqualFold(v, "true")
}

func resolveGMLoopbackNoAuth(goos string, allowLAN bool) bool {
	if goos != "android" || allowLAN {
		return false
	}
	if envBool("AGF_GM_REQUIRE_PASSWORD") {
		return false
	}
	return true
}

func resolveAllowPortFallback(opts RunOptions) bool {
	if opts.AllowPortFallback != nil {
		return *opts.AllowPortFallback
	}
	if raw := strings.TrimSpace(os.Getenv("AGF_PORT_FALLBACK")); raw != "" {
		return strings.EqualFold(raw, "1") || strings.EqualFold(raw, "true")
	}
	return goruntime.GOOS == "android"
}

func resolveAllowTCPPortFallback(opts RunOptions) bool {
	return ResolveAllowTCPPortFallbackForOS(opts, goruntime.GOOS)
}

// ResolveAllowTCPPortFallbackForOS resolves whether TCP listen port fallback is permitted for goos.
func ResolveAllowTCPPortFallbackForOS(opts RunOptions, goos string) bool {
	if opts.AllowPortFallback != nil {
		return *opts.AllowPortFallback
	}
	if raw := strings.TrimSpace(os.Getenv("AGF_TCP_PORT_FALLBACK")); raw != "" {
		return strings.EqualFold(raw, "1") || strings.EqualFold(raw, "true")
	}
	if raw := strings.TrimSpace(os.Getenv("AGF_PORT_FALLBACK")); strings.EqualFold(raw, "1") || strings.EqualFold(raw, "true") {
		return true
	}
	if goos == "android" {
		return true
	}
	return resolveAllowPortFallback(opts)
}

// ParseGoMemLimitBytes parses a GOMEMLIMIT-style byte size string (or "off" -> -1).
func ParseGoMemLimitBytes(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	if strings.EqualFold(s, "off") {
		return -1, true
	}
	s = strings.ToLower(s)
	multipliers := []struct {
		suffix string
		mult   int64
	}{
		{"gib", 1 << 30},
		{"mib", 1 << 20},
		{"kib", 1 << 10},
		{"gb", 1000 * 1000 * 1000},
		{"mb", 1000 * 1000},
		{"kb", 1000},
		{"g", 1 << 30},
		{"m", 1 << 20},
		{"k", 1 << 10},
		{"b", 1},
	}
	for _, m := range multipliers {
		if strings.HasSuffix(s, m.suffix) {
			numStr := strings.TrimSpace(strings.TrimSuffix(s, m.suffix))
			n, err := strconv.ParseInt(numStr, 10, 64)
			if err != nil || n <= 0 {
				return 0, false
			}
			return n * m.mult, true
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

func applyRuntimeMemoryTuning() {
	if goruntime.GOOS != "android" {
		return
	}
	gcPercent := defaultAndroidGCPercent
	if rawGOGC := strings.TrimSpace(os.Getenv("GOGC")); rawGOGC != "" {
		if strings.EqualFold(rawGOGC, "off") {
			gcPercent = -1
		} else if parsed, err := strconv.Atoi(rawGOGC); err == nil && parsed > 0 {
			gcPercent = parsed
		}
	}
	debug.SetGCPercent(gcPercent)

	memLimit := defaultAndroidMemLimitBytes
	if parsed, ok := ParseGoMemLimitBytes(os.Getenv("GOMEMLIMIT")); ok {
		memLimit = parsed
	}
	if memLimit > 0 {
		debug.SetMemoryLimit(memLimit)
	}
}

func applyWorkDirIfConfigured() {
	workDir := strings.TrimSpace(os.Getenv("AGF_WORKDIR"))
	if workDir == "" && goruntime.GOOS == "android" {
		if envData := strings.TrimSpace(os.Getenv("AGF_DATA_DIR")); envData != "" {
			workDir = filepath.Dir(envData)
		}
	}
	if workDir != "" {
		if err := os.Chdir(workDir); err != nil {
			log.Printf("[INIT] chdir(%s) failed: %v", workDir, err)
		}
	}
}

func isRegularFilePath(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func isDirPath(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func detectGMIconDir(gmDataDir string) string {
	zipPath := filepath.Join(gmDataDir, "icons.zip")
	if isRegularFilePath(zipPath) {
		return zipPath
	}
	iconsDir := filepath.Join(gmDataDir, "icons")
	if isDirPath(iconsDir) {
		return iconsDir
	}
	return ""
}

func isExistingGMDataDir(gmDataDir string) bool {
	if isRegularFilePath(filepath.Join(gmDataDir, "operations.json")) ||
		isRegularFilePath(filepath.Join(gmDataDir, "password.json")) ||
		isRegularFilePath(filepath.Join(gmDataDir, "icons.zip")) ||
		isDirPath(filepath.Join(gmDataDir, "icons")) {
		return true
	}
	return isDirPath(filepath.Join(filepath.Dir(gmDataDir), "config"))
}

// ResolveGMDataDirsWith locates the GM persistence directory and optional icon archive/dir.
func ResolveGMDataDirsWith(envData, exePath, cwd string) (gmDataDir, gmIconDir string) {
	if envData = strings.TrimSpace(envData); envData != "" {
		gmDataDir = filepath.Join(envData, "gm")
		if iconDir := detectGMIconDir(gmDataDir); iconDir != "" {
			return gmDataDir, iconDir
		}
		return gmDataDir, filepath.Join(gmDataDir, "icons")
	}

	candidates := make([]string, 0, 8)
	seen := make(map[string]struct{}, 8)
	addCandidate := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		} else {
			p = filepath.Clean(p)
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		candidates = append(candidates, p)
	}

	if exePath = strings.TrimSpace(exePath); exePath != "" {
		exeDir := filepath.Dir(exePath)
		if filepath.Base(exeDir) == "build" {
			addCandidate(filepath.Join(filepath.Dir(exeDir), "data", "gm"))
		}
		addCandidate(filepath.Join(exeDir, "data", "gm"))
	}

	cwd = strings.TrimSpace(cwd)
	cwdBase := func(elems ...string) string {
		if cwd != "" {
			parts := make([]string, 0, len(elems)+1)
			parts = append(parts, cwd)
			parts = append(parts, elems...)
			return filepath.Join(parts...)
		}
		return filepath.Join(elems...)
	}
	addCandidate(cwdBase("data", "gm"))
	addCandidate(cwdBase("..", "data", "gm"))
	addCandidate(cwdBase("..", "..", "data", "gm"))
	addCandidate(cwdBase("server", "data", "gm"))
	addCandidate(cwdBase("..", "..", "server", "data", "gm"))

	for _, cand := range candidates {
		if isExistingGMDataDir(cand) {
			return cand, detectGMIconDir(cand)
		}
	}

	if cwd != "" {
		return filepath.Join(cwd, "data", "gm"), ""
	}
	return filepath.Join("data", "gm"), ""
}

func resolveGMDataDirs() (gmDataDir, gmIconDir string) {
	exePath, err := os.Executable()
	if err != nil {
		log.Printf("[GM] failed to locate executable; probing working directory candidates: %v", err)
		exePath = ""
	}
	cwd, err := os.Getwd()
	if err != nil {
		cwd = ""
	}
	return ResolveGMDataDirsWith(os.Getenv("AGF_DATA_DIR"), exePath, cwd)
}

// runStartupMigrations runs idempotent save-data normalizations once config tables are available.
// Order matters: equip main-attr normalizers must run before RefreshAllCombat.
// One-time historical migrations are gated by monotonic store.SchemaVersion(); startup invariants
// (deferred post-Load config repairs and AGF_STRICT_LEGAL_EQUIP clamping + combat refresh) always run.
func runStartupMigrations(store *storage.Store, cfg *config.ConfigManager) {
	if store == nil {
		return
	}
	// ST-03：Load() 早于配表初始化时延后的配表修复，仅扫描延迟队列（不受 schema_version 跳过）。
	store.RunDeferredPostLoadConfigRepairs(cfg)

	needsLegacyMigration := store.SchemaVersion() < storage.CurrentStorageSchemaVersion
	if needsLegacyMigration {
		// batch4 P2-3：存量支援战姬 show_id 归一化（0/悬空 → SupportagData.showAG）。
		if fixed := store.NormalizeSupportGirlShowIDs(cfg); fixed > 0 {
			log.Printf("[STORE] 支援战姬 ShowID 归一化：修正 %d 行", fixed)
		}
		// t5：存档载入早于配表初始化，对存量装备补一次主属性归一（只补空不覆盖已有数值）。
		store.EnsureEquipMainAttrsNormalized()
		// t107：存量装备主属性「成长」纠正（按增强等级重算，且只在重算值更大时写入）。
		store.EnsureEquipMainAttrGrowthNormalized()
	}
	// 开启严格合法装备模式（AGF_STRICT_LEGAL_EQUIP=1）时，自动将存量超模/非法装备校准回 6★ 合法上限。
	// 该不变量不受 schema_version 跳过；若修正了装备，必须同步刷新受影响战姬战力。
	strictLegalFixed := 0
	if config.StrictLegalEquipEnabled() {
		if fixedEquips, fixedPlayers := store.EnsureEquipsStrictLegal(cfg); fixedEquips > 0 {
			strictLegalFixed = fixedEquips
			log.Printf("[STORE] 严格合法装备启动校准完成：修正 %d 名玩家的 %d 件装备", fixedPlayers, fixedEquips)
		}
	}
	if needsLegacyMigration {
		// t242：存量觉醒技能自愈（按 AwakeData 回放，幂等，正常档零改动）。
		store.EnsureAwakeSkillsNormalized()
		// 存量指挥官经验上限归一化：对齐原始配表 PlayerlevelData_Xls（幂等，正常档零改动）。
		store.EnsurePlayerLevelExpNormalized()
		// t107：存量战姬战力重算；必须在主属性纠正之后跑，否则固化错误装配。
		store.RefreshAllCombat()
		if cfg == nil {
			cfg = config.PeekLoadedConfigManager()
		}
		if cfg != nil && cfg.IsLoaded() {
			store.MarkSchemaVersionCurrent()
		}
	} else if strictLegalFixed > 0 {
		// 即使一次性历史迁移已跳过，严格合法装备校准修正了装备后仍须刷新受影响战姬战力。
		store.RefreshAllCombat()
	}
}

func resolveIdleReclaimParams() (time.Duration, uint64) {
	idleAfter := defaultDesktopIdleReclaimAfter
	minHeapIdle := defaultDesktopIdleReclaimMinB
	if goruntime.GOOS == "android" {
		idleAfter = defaultAndroidIdleReclaimAfter
		minHeapIdle = defaultAndroidIdleReclaimMinB
	}
	if raw := strings.TrimSpace(os.Getenv("AGF_IDLE_RECLAIM_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			idleAfter = time.Duration(sec) * time.Second
		}
	}
	return idleAfter, minHeapIdle
}

func convertNetworkOnlinePlayers(src []network.GMOnlinePlayer) []gm.OnlinePlayerSession {
	out := make([]gm.OnlinePlayerSession, 0, len(src))
	for _, p := range src {
		out = append(out, gm.OnlinePlayerSession{
			UID:             p.UID,
			RemoteAddr:      p.RemoteAddr,
			ConnectedAtUnix: p.ConnectedAtUnix,
			LastActiveUnix:  p.LastActiveUnix,
			OnlineSeconds:   p.OnlineSeconds,
			LastCmdID:       p.LastCmdID,
			InBattle:        p.InBattle,
			BattleKind:      p.BattleKind,
			BattleID:        p.BattleID,
			SessionID:       p.SessionID,
		})
	}
	return out
}

func convertNetworkCmdStats(src []network.CmdMetricSnapshot) []gm.RuntimeCmdStat {
	out := make([]gm.RuntimeCmdStat, 0, len(src))
	for _, c := range src {
		out = append(out, gm.RuntimeCmdStat{
			Transport: c.Transport,
			CmdID:     c.CmdID,
			Count:     c.Count,
			Errors:    c.Errors,
			SlowCount: c.SlowCount,
			TotalMS:   c.TotalMS,
			AvgMS:     c.AvgMS,
			MaxMS:     c.MaxMS,
			P95MS:     c.P95MS,
		})
	}
	return out
}

// BuildGMRuntimeStats captures a runtime telemetry snapshot for GM/desktop status panels.
func BuildGMRuntimeStats(store *storage.Store, tcpServer *network.TCPServer) gm.RuntimeStatsSnapshot {
	netSnap := network.MetricsSnapshot()
	activeConns := netSnap.TCPActiveConns
	var onlineCount, activeBattles int
	if tcpServer != nil {
		activeConns = int64(tcpServer.ActiveConnCount())
		onlineCount = tcpServer.GMOnlineCount()
		activeBattles = tcpServer.GMActiveBattleCount()
	}
	var playerCount int
	if store != nil {
		playerCount = store.PlayerCount()
	}
	return gm.RuntimeStatsSnapshot{
		CapturedAt:     time.Now().UTC().Format(time.RFC3339),
		VersionSummary: logging.VersionSummary(),
		GoVersion:      goruntime.Version(),
		GOOS:           goruntime.GOOS,
		GOARCH:         goruntime.GOARCH,
		NumCPU:         goruntime.NumCPU(),
		NumGoroutine:   goruntime.NumGoroutine(),
		PlayerCount:    playerCount,
		OnlineCount:    onlineCount,
		ActiveBattles:  activeBattles,
		Memory:         gm.CollectDefaultMemoryStats(),
		Network: gm.RuntimeNetworkStats{
			HTTPTotal:        netSnap.HTTPTotal,
			HTTPErrors:       netSnap.HTTPErrors,
			HTTPSlow:         netSnap.HTTPSlow,
			HTTPRateLimited:  netSnap.HTTPRateLimited,
			TCPTotal:         netSnap.TCPTotal,
			TCPErrors:        netSnap.TCPErrors,
			TCPSlow:          netSnap.TCPSlow,
			TCPActiveConns:   activeConns,
			TCPRejectedConns: netSnap.TCPRejectedConns,
			TCPIdleTimeouts:  netSnap.TCPIdleTimeouts,
			SlowHTTPThreshMS: netSnap.SlowHTTPThreshMS,
			SlowTCPThreshMS:  netSnap.SlowTCPThreshMS,
			TopByLatency:     convertNetworkCmdStats(netSnap.TopByLatency),
			TopByCount:       convertNetworkCmdStats(netSnap.TopByCount),
		},
		Extra: map[string]any{
			"storage": storage.GetPersistenceStats(),
			"config":  config.GetLoadStats(),
		},
	}
}

func allowEmptySkillTextOnStartup() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("AGF_ALLOW_EMPTY_SKILLTEXT")))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func validateStartupSkillText(rateTbl *skilltext.RateTable, descTbl *skilltext.DescTable) error {
	rateUsable, rateEntries := 0, 0
	if rateTbl != nil {
		rateUsable, rateEntries = rateTbl.Usable(), rateTbl.Entries()
	}
	descUsable, descEntries := 0, 0
	if descTbl != nil {
		descUsable, descEntries = descTbl.Usable(), descTbl.Entries()
	}
	if rateUsable > 0 && descUsable > 0 {
		return nil
	}
	if allowEmptySkillTextOnStartup() {
		log.Printf("[PREWARM][WARN] skilltext 为空（rates=%d/%d, descs=%d/%d），因 AGF_ALLOW_EMPTY_SKILLTEXT 已开启而继续启动；文案倍率与文案驱动被动将失效",
			rateUsable, rateEntries, descUsable, descEntries)
		return nil
	}
	return fmt.Errorf("[PREWARM][FATAL] 技能文案表未加载（skilltext rates=%d/%d, descs=%d/%d）：缺少 I18nData_Xls*.lua，将导致全员文案倍率与文案驱动被动失效；请先使用 tools/extract_apk_data.py 提取配表至 data/config/（或 data/config/lua/），或通过 AGF_I18N_LUA 指定路径（仅离线调试可设 AGF_ALLOW_EMPTY_SKILLTEXT=1）",
		rateUsable, rateEntries, descUsable, descEntries)
}

// prewarmStartupTables eagerly initializes lazy read-only tables (I18n skill rate/desc
// indices and AG growth tables) before network listeners open so the first battle or
// growth request incurs zero disk-scan latency, and refuses silent degraded startup
// when I18n skilltext tables are missing.
func prewarmStartupTables() error {
	start := time.Now()
	rateTbl := skilltext.DefaultTable()
	descTbl := skilltext.DefaultDescTable()
	growthCfg, growthErr := config.GetAGGrowth()
	elapsedMS := time.Since(start).Milliseconds()
	if growthErr != nil {
		log.Printf("[PREWARM] skilltext(rates=%d/%d, descs=%d/%d) agGrowth=err(%v) elapsed=%dms",
			rateTbl.Usable(), rateTbl.Entries(), descTbl.Usable(), descTbl.Entries(), growthErr, elapsedMS)
	} else {
		log.Printf("[PREWARM] skilltext(rates=%d/%d, descs=%d/%d) agGrowth=%v elapsed=%dms",
			rateTbl.Usable(), rateTbl.Entries(), descTbl.Usable(), descTbl.Entries(), growthCfg != nil, elapsedMS)
	}
	return validateStartupSkillText(rateTbl, descTbl)
}

// RunServer initializes logging, storage, configs, TCP/HTTP/GM listeners, blocks until ctx is
// cancelled, and then drains every listener and flushes SQLite cleanly without calling os.Exit.
// Safe to call multiple times sequentially in the same process (e.g., Android JNI / desktop GUI restart).
func RunServer(ctx context.Context, opts RunOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, runCancel := context.WithCancel(ctx)
	defer runCancel()

	applyWorkDirIfConfigured()
	config.InitServerTimezone()
	applyRuntimeMemoryTuning()

	// Both log files live under the resolved logs directory, independently of cwd.
	logs, err := logging.Setup()
	if err != nil {
		return fmt.Errorf("Failed to initialize logs: %w", err)
	}
	if opts.ExtraLogOutput != nil {
		logs.AddOutput(opts.ExtraLogOutput)
	}
	defer func() {
		logs.Close()
		log.SetOutput(os.Stderr)
	}()
	if !opts.DisableClientBridge {
		logs.StartClientBridge()
	}

	versionStr := logging.VersionSummary()
	log.Println("==================================================")
	log.Printf(" AGFNEO Game Server Starting... (%s)", versionStr)
	log.Println("==================================================")

	idleAfter, minHeapIdle := resolveIdleReclaimParams()
	logging.StartIdleMemoryReclaimer(runCtx, idleAfter, minHeapIdle)

	pb.ReloadCurrencyCatalog()
	config.PreloadGeneratedTables()
	storage.ReloadProfileTables()
	gm.ReloadGMCatalogTranslations()

	store := opts.Store
	if store == nil {
		store = storage.GetStore()
	}
	cfgMgr := config.GetConfigManager()
	if err := prewarmStartupTables(); err != nil {
		log.Println(err)
		return err
	}
	runStartupMigrations(store, cfgMgr)

	gmDataDir, gmIconDir := resolveGMDataDirs()
	if err := cfgMgr.LoadOperationOverrides(filepath.Join(gmDataDir, "operations.json")); err != nil {
		return fmt.Errorf("[GM] failed to load operational settings: %w", err)
	}
	if goruntime.GOOS == "android" {
		debug.FreeOSMemory()
	}

	allowHTTPPortFallback := resolveAllowPortFallback(opts)
	allowTCPPortFallback := resolveAllowTCPPortFallback(opts)
	tcpAddr := envOrDefault("AGF_TCP_ADDR", defaultTCPAddr)
	httpAddr := envOrDefault("AGF_HTTP_ADDR", defaultHTTPAddr)

	config.SetBoundTCPPort(0)
	config.SetBoundHTTPPort(0, 0)
	defer func() {
		config.SetBoundTCPPort(0)
		config.SetBoundHTTPPort(0, 0)
	}()

	tcpRetries, tcpDelay := tcpFallbackRetriesDesktop, tcpFallbackDelayDesktop
	httpRetries, httpDelay := httpFallbackRetriesDesktop, httpFallbackDelayDesktop
	if goruntime.GOOS == "android" {
		tcpRetries, tcpDelay = tcpFallbackRetriesAndroid, tcpFallbackDelayAndroid
		httpRetries, httpDelay = httpFallbackRetriesAndroid, httpFallbackDelayAndroid
	}

	// 1. Start TCP Socket Server (default :40007)
	offlineMOH := network.NewOfflineMOHManager(store)
	tcpServer := network.NewTCPServer(tcpAddr, store)
	tcpServer.SetOfflineMOHManager(offlineMOH)
	tcpPort, tcpFellBack, err := tcpServer.StartWithFallback(
		allowTCPPortFallback,
		tcpRetries,
		tcpDelay,
		tcpFallbackPorts,
	)
	if err != nil {
		return fmt.Errorf("[PORT_ERROR][TCP] Failed to start TCP server: %w", err)
	}
	if tcpPort > 0 {
		config.SetBoundTCPPort(int32(tcpPort))
	}
	boundTCPAddr := tcpAddr
	if a := tcpServer.Addr(); a != nil {
		boundTCPAddr = a.String()
	}
	if tcpFellBack {
		if boundTCPAddr == "" {
			boundTCPAddr = fmt.Sprintf(":%d", tcpPort)
		}
		log.Printf("[TCP] Socket Server listening on %s (fallback from %s)", boundTCPAddr, tcpAddr)
	} else {
		log.Printf("[TCP] Socket Server listening on %s", boundTCPAddr)
	}

	// 2. Start HTTP Gateway (default :40080)
	httpGateway := network.NewHTTPGateway(httpAddr, store)
	httpGateway.SetOfflineMOHManager(offlineMOH)
	httpGateway.SetSelfMailOptions(network.SelfMailOptions{
		IconDir:    gmIconDir,
		AuditPath:  filepath.Join(gmDataDir, "self_mail_audit.jsonl"),
		NotifyMail: tcpServer.GMNotifyMail,
	})
	httpCfgPort, httpActualPort, httpFellBack, err := httpGateway.StartWithFallback(
		allowHTTPPortFallback,
		httpRetries,
		httpDelay,
		httpFallbackPorts,
	)
	if err != nil {
		_ = tcpServer.Stop()
		return fmt.Errorf("[PORT_ERROR][HTTP] Failed to start HTTP gateway: %w", err)
	}
	if httpActualPort > 0 {
		config.SetBoundHTTPPort(int32(httpCfgPort), int32(httpActualPort))
	}
	boundHTTPAddr := httpAddr
	if a := httpGateway.Addr(); a != nil {
		boundHTTPAddr = a.String()
	}
	if httpFellBack {
		if boundHTTPAddr == "" {
			boundHTTPAddr = fmt.Sprintf(":%d", httpActualPort)
		}
		log.Printf("[HTTP] Gateway listening on %s (/AppInterface?Z=1) (fallback from %s)", boundHTTPAddr, httpAddr)
	} else {
		log.Printf("[HTTP] Gateway listening on %s (/AppInterface?Z=1)", boundHTTPAddr)
	}

	var pprofServer *network.PprofServer
	if pprofAddr := strings.TrimSpace(os.Getenv("AGF_PPROF_ADDR")); pprofAddr != "" {
		ps, pprofErr := network.StartLoopbackPprof(pprofAddr)
		if pprofErr != nil {
			log.Printf("[PPROF] disabled: %v", pprofErr)
		} else if ps != nil {
			pprofServer = ps
			log.Printf("[PPROF] listening on http://%s/debug/pprof/", ps.Addr().String())
		}
	}

	runtimeStatsFn := func() gm.RuntimeStatsSnapshot {
		return BuildGMRuntimeStats(store, tcpServer)
	}

	var gmServer *gm.Server
	var gmHandler http.Handler
	gmActual := ""
	if !opts.DisableGM {
		gmBackupDir := envOrDefault("GM_BACKUP_DIR", filepath.Join(gmDataDir, "backups"))
		gmAuditPath := envOrDefault("GM_AUDIT_PATH", filepath.Join(gmDataDir, "audit.jsonl"))
		gmAddr := envOrDefault("AGF_GM_ADDR", defaultGMAddr)
		gmAllowLAN := envBool("AGF_GM_ALLOW_LAN")
		gmLoopbackNoAuth := resolveGMLoopbackNoAuth(goruntime.GOOS, gmAllowLAN)
		allowGMPortFallback := resolveAllowPortFallback(opts)

		var gmErr error
		gmServer, gmErr = gm.NewServer(store, cfgMgr, gm.Options{
			ListenAddr:        gmAddr,
			AllowLAN:          gmAllowLAN,
			LoopbackNoAuth:    gmLoopbackNoAuth,
			AllowPortFallback: &allowGMPortFallback,
			CredentialPath:    filepath.Join(gmDataDir, "password.json"),
			BackupDir:         gmBackupDir,
			AuditPath:         gmAuditPath,
			IconDir:           gmIconDir,
			OnlineCount:       tcpServer.GMOnlineCount,
			ActiveBattleCount: tcpServer.GMActiveBattleCount,
			RuntimeStats:      runtimeStatsFn,
			ServerEndpoints: func() gm.RuntimeEndpoints {
				gmEp := ""
				if opts.GMInProcessOnly {
					gmEp = "内置桌面端（未开网页端口）"
				}
				return gm.RuntimeEndpoints{
					TCPAddr:  boundTCPAddr,
					HTTPAddr: boundHTTPAddr,
					GMAddr:   gmEp,
					AllowLAN: gmAllowLAN,
				}
			},
			OnlinePlayers: func() []gm.OnlinePlayerSession {
				return convertNetworkOnlinePlayers(tcpServer.GMOnlinePlayers())
			},
			KickPlayer:       tcpServer.GMKickPlayer,
			NotifyRewards:    tcpServer.GMNotifyRewards,
			NotifyMailResult: tcpServer.GMNotifyMail,
			NotifyOperations: tcpServer.GMNotifyOperations,
			NotifyFleetPlan:  tcpServer.GMNotifyFleetPlan,
			GetLoginAllowlist: func() gm.LoginAllowlistSnapshot {
				return convertNetworkAllowlistSnapshot(network.DefaultLoginGate().GetAllowlistSnapshot())
			},
			UpdateLoginAllowlistSettings: func(req gm.LoginAllowlistSettingsRequest) (gm.LoginAllowlistSnapshot, error) {
				snap, err := network.DefaultLoginGate().UpdateAllowlistSettings(
					req.Enabled,
					req.AllowOpenRegister,
					req.RequireDeviceID,
					req.DefaultMaxDevices,
				)
				return convertNetworkAllowlistSnapshot(snap), err
			},
			UpsertLoginAllowlistAccount: func(req gm.LoginAllowlistAccountRequest) (gm.LoginAllowlistSnapshot, error) {
				snap, err := network.DefaultLoginGate().UpsertAllowlistAccount(req.Account, network.LoginAllowAccount{
					Note:           req.Note,
					Disabled:       req.Disabled,
					MaxDevices:     req.MaxDevices,
					AllowedDevices: req.AllowedDevices,
				})
				return convertNetworkAllowlistSnapshot(snap), err
			},
			DeleteLoginAllowlistAccount: func(account string, clearBindings bool) (gm.LoginAllowlistSnapshot, error) {
				snap, err := network.DefaultLoginGate().DeleteAllowlistAccount(account, clearBindings)
				return convertNetworkAllowlistSnapshot(snap), err
			},
			ClearLoginAllowlistDevices: func(account, deviceID string) (gm.LoginAllowlistSnapshot, error) {
				snap, err := network.DefaultLoginGate().ClearAccountDeviceBindings(account, deviceID)
				return convertNetworkAllowlistSnapshot(snap), err
			},
		})
		if gmErr != nil {
			log.Printf("[GM] initialization failed: %v", gmErr)
			gmServer = nil
		} else if opts.GMInProcessOnly {
			logs.AddOutput(gmServer.RuntimeLogWriter())
			gmHandler = gmServer.LocalDesktopHandler()
			log.Println("[GM] Desktop integrated GM ready (in-process mode; web port disabled)")
		} else if startErr := gmServer.Start(); startErr != nil {
			log.Printf("[GM] %v", startErr)
			_ = gmServer.Stop(context.Background())
			gmServer = nil
		} else {
			logs.AddOutput(gmServer.RuntimeLogWriter())
			gmHandler = gmServer.LocalDesktopHandler()
			gmActual = gmServer.ListenAddr()
			if gmActual == "" {
				gmActual = gmAddr
			}
			log.Printf("[GM] Web console listening on http://%s", gmActual)
			if gmLoopbackNoAuth {
				log.Println("[GM] Android loopback-only passwordless mode enabled (LAN GM still requires password)")
			}
		}
	}

	log.Println("Game Server initialized successfully. Waiting for connections...")
	// 恢复上次停机前磁盘上残留的离线代理作战会话（配表与双网关已就绪）。
	offlineMOH.ResumePersistedSessions()
	if opts.OnReady != nil {
		opts.OnReady(ServerRuntimeInfo{
			TCPAddr:      boundTCPAddr,
			TCPPort:      tcpPort,
			HTTPAddr:     boundHTTPAddr,
			HTTPPort:     httpActualPort,
			GMAddr:       gmActual,
			GMHandler:    gmHandler,
			Version:      versionStr,
			RuntimeStats: runtimeStatsFn,
		})
	}

	// Block until caller cancels ctx (SIGINT/SIGTERM on desktop CLI, Stop on desktop GUI, nativeStop on Android).
	<-runCtx.Done()

	log.Println("Shutting down servers...")
	// Stop accepting requests before taking the final store snapshot.
	if pprofServer != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), pprofStopTimeout)
		if err := pprofServer.Stop(stopCtx); err != nil {
			log.Printf("[PPROF] graceful shutdown failed: %v", err)
		}
		cancel()
	}
	gmStopTimeout := gmStopTimeoutDesktop
	httpDrainTimeout := httpDrainTimeoutDesktop
	if goruntime.GOOS == "android" {
		gmStopTimeout = gmStopTimeoutAndroid
		httpDrainTimeout = httpDrainTimeoutAndroid
	}
	if gmServer != nil {
		stopCtx, cancel := context.WithTimeout(context.Background(), gmStopTimeout)
		if err := gmServer.Stop(stopCtx); err != nil {
			log.Printf("[GM] graceful shutdown failed: %v", err)
		}
		cancel()
	}
	tcpStopErr := tcpServer.Stop()
	if tcpStopErr != nil {
		log.Printf("[TCP] graceful shutdown failed: %v", tcpStopErr)
	}
	offlineMOH.StopAll()
	httpStopErr := httpGateway.StopWithTimeout(httpDrainTimeout)
	if httpStopErr != nil {
		log.Printf("[HTTP] graceful shutdown failed; saving the current store snapshot: %v", httpStopErr)
	}

	if opts.FreezeStoreOnShutdown {
		store.CancelPendingSnapshot()
	} else {
		store.StopPendingSnapshot()
	}
	store.WaitPendingSnapshot()
	saveErr := store.Save()
	if saveErr != nil {
		log.Printf("[STORE] final save failed: %v", saveErr)
	} else {
		log.Println("[STORE] snapshot saved.")
	}
	if !opts.FreezeStoreOnShutdown {
		store.StopPendingSnapshot()
		store.WaitPendingSnapshot()
	}
	if tcpStopErr == nil && httpStopErr == nil && saveErr == nil {
		log.Println("Server exited cleanly.")
	}
	return nil
}

func convertNetworkAllowlistDevices(src []network.BoundDeviceRecord) []gm.LoginAllowlistDevice {
	if len(src) == 0 {
		return nil
	}
	out := make([]gm.LoginAllowlistDevice, 0, len(src))
	for _, d := range src {
		out = append(out, gm.LoginAllowlistDevice{
			DeviceID:    d.DeviceID,
			DeviceModel: d.DeviceModel,
			BoundAt:     d.BoundAt,
			LastSeenAt:  d.LastSeenAt,
			LastIP:      d.LastIP,
		})
	}
	return out
}

func convertNetworkAllowlistSnapshot(src network.AllowlistSnapshot) gm.LoginAllowlistSnapshot {
	out := gm.LoginAllowlistSnapshot{
		Configured:        src.Configured,
		FilePath:          src.FilePath,
		BindingsPath:      src.BindingsPath,
		OnlineStrict:      src.OnlineStrict,
		Posture:           src.Posture,
		Error:             src.Error,
		Enabled:           src.Enabled,
		AllowOpenRegister: src.AllowOpenRegister,
		DefaultMaxDevices: src.DefaultMaxDevices,
		RequireDeviceID:   src.RequireDeviceID,
		Accounts:          make([]gm.LoginAllowlistAccountView, 0, len(src.Accounts)),
	}
	for _, a := range src.Accounts {
		item := gm.LoginAllowlistAccountView{
			Account:             a.Account,
			Note:                a.Note,
			Disabled:            a.Disabled,
			EffectiveMaxDevices: a.EffectiveMaxDevices,
			BoundDevices:        convertNetworkAllowlistDevices(a.BoundDevices),
		}
		if a.MaxDevices != nil {
			v := *a.MaxDevices
			item.MaxDevices = &v
		}
		if len(a.AllowedDevices) > 0 {
			item.AllowedDevices = append([]string(nil), a.AllowedDevices...)
		}
		out.Accounts = append(out.Accounts, item)
	}
	if len(src.UnlistedBindings) > 0 {
		out.UnlistedBindings = make(map[string][]gm.LoginAllowlistDevice, len(src.UnlistedBindings))
		for k, v := range src.UnlistedBindings {
			out.UnlistedBindings[k] = convertNetworkAllowlistDevices(v)
		}
	}
	return out
}
