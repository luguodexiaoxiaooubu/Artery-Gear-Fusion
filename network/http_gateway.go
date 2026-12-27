package network

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"server/config"
	"server/handler"
	"server/logging"
	"server/pb"
	"server/storage"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// HTTPGateway handles client HTTP RPC requests
type HTTPGateway struct {
	addr    string
	cdnRoot string
	store   *storage.Store
	handlerSet
	server   *http.Server
	listener net.Listener
	wg       sync.WaitGroup
	// advertised version is derived per request from the same cdnRoot
	// (see currentHotVersion); hotVersion below is only the startup
	// snapshot used as fallback when the version file is unreadable.
	hotVersion  string
	hotMu       sync.Mutex
	hotLastGood string

	gmOperationDeliveries boundedDeliveryMap
	gmFleetPlanDeliveries boundedDeliveryMap
	gmRewardDeliveries    boundedDeliveryMap

	rateLimiter      ipRateLimiter
	loginRateLimiter loginRateLimiter
	loginGate        *LoginGate
	metrics          *RuntimeMetrics

	cdnFallbackDirs []string
	cdnArchiveDirs  []string

	cdnCacheMu          sync.RWMutex
	cdnRootCaches       map[string]*cdnRootCache
	cdnArchiveMu        sync.Mutex
	cdnArchiveKey       string
	cdnArchiveCheckedAt time.Time
	cdnArchive          *cdnArchiveIndex

	inflightMu      sync.RWMutex
	inflightClosed  bool
	inflightWG      sync.WaitGroup
	inflightWrapped bool

	updateFeed updateFeedState
	selfMail   selfMailState

	offlineMOHMu sync.RWMutex
	offlineMOH   *OfflineMOHManager
}

// OfflineMOHManager 返回当前 HTTPGateway 绑定的离线代理作战托管器。
func (g *HTTPGateway) OfflineMOHManager() *OfflineMOHManager {
	if g == nil {
		return nil
	}
	g.offlineMOHMu.RLock()
	defer g.offlineMOHMu.RUnlock()
	return g.offlineMOH
}

// SetOfflineMOHManager 绑定与 TCPServer 共享的离线代理作战托管器。
func (g *HTTPGateway) SetOfflineMOHManager(mgr *OfflineMOHManager) {
	if g == nil {
		return
	}
	g.offlineMOHMu.Lock()
	g.offlineMOH = mgr
	g.offlineMOHMu.Unlock()
}

func (g *HTTPGateway) shouldCancelOfflineMOHBeforeLock(req *HTTPRequestBody) bool {
	if req == nil {
		return false
	}
	switch pb.CmdEnum(req.MsgID) {
	case pb.Cmd_ChoiceSection, // 2002
		pb.CmdEnum_CmdEnum_QuitButtle,            // 2009
		pb.CmdEnum_CmdEnum_OfflineSettleAccounts: // 6029
		return true
	case pb.CmdEnum_CmdEnum_SetOption: // 10019：仅当停单 3008="0" 时中止后台 worker
		if optReq, err := pb.UnmarshalSetOptionReq(req.BodyBytes); err == nil && optReq != nil {
			for _, opt := range optReq.Options {
				if opt != nil && opt.GetKey() == 3008 && opt.GetValue() == "0" {
					return true
				}
			}
		}
		return false
	default:
		return false
	}
}

type inflightTrackedKey struct{}

var (
	appInterfaceReadTimeout  = 15 * time.Second
	httpInflightDrainTimeout = 2 * time.Second
)

type callResponseWriter struct {
	http.ResponseWriter
	errCode    int32
	statusCode int
	wrote      bool
	slowLogged bool
}

func (cw *callResponseWriter) Unwrap() http.ResponseWriter {
	return cw.ResponseWriter
}

func (cw *callResponseWriter) WriteHeader(statusCode int) {
	if !cw.wrote {
		cw.statusCode = statusCode
	}
	cw.wrote = true
	cw.ResponseWriter.WriteHeader(statusCode)
}

func (cw *callResponseWriter) Write(p []byte) (int, error) {
	if !cw.wrote {
		cw.statusCode = http.StatusOK
	}
	cw.wrote = true
	return cw.ResponseWriter.Write(p)
}

const defaultSlowHTTPRequestMS = 200

func slowHTTPRequestThreshold() time.Duration {
	return time.Duration(slowHTTPMSEnvCache.get()) * time.Millisecond
}

func logSlowHTTPRequestCheck(cmdID, uid int32, path string, dur time.Duration, errMsg string) bool {
	threshold := slowHTTPRequestThreshold()
	if threshold <= 0 || dur < threshold {
		return false
	}
	log.Printf("[SLOW][SLOW_HTTP] cmd_id=%d uid=%d path=%s duration_ms=%d err=%q",
		cmdID, uid, path, dur.Milliseconds(), errMsg)
	return true
}

func logSlowHTTPRequest(cmdID, uid int32, path string, dur time.Duration, errMsg string) {
	_ = logSlowHTTPRequestCheck(cmdID, uid, path, dur, errMsg)
}

func (g *HTTPGateway) metricsOrDefault() *RuntimeMetrics {
	if g != nil && g.metrics != nil {
		return g.metrics
	}
	return DefaultRuntimeMetrics()
}

func (g *HTTPGateway) withHTTPRateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r != nil && r.URL != nil {
			p := r.URL.Path
			// Never throttle static CDN asset mirror downloads (hot-update pulls thousands of files),
			// content-addressed desktop update blobs, or immutable self-mail item icons.
			if !strings.HasPrefix(p, "/files/") && !strings.HasPrefix(p, "/cache/") && !strings.HasPrefix(p, "/__agf_update/blobs/") && !strings.HasPrefix(p, "/mail/icons/") {
				if !g.rateLimiter.Allow(r.RemoteAddr, time.Now()) {
					g.metricsOrDefault().RecordHTTPRateLimited()
					log.Printf("[WARN][HTTP] rate_limited ip=%s path=%s", clientIPFromRemoteAddr(r.RemoteAddr), p)
					w.Header().Set("Retry-After", "1")
					http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}

func allowAccountFallback() bool {
	if IsOnlineStrictMode() {
		return false
	}
	return isAccountFallbackEnvEnabled()
}

func debugHTTPHexEnabled() bool {
	return os.Getenv("AGF_DEBUG_HTTP_HEX") == "1"
}

func readHTTPBody(r io.Reader, contentLength, maxBytes int64) ([]byte, error) {
	if contentLength > 0 && contentLength <= maxBytes {
		buf := make([]byte, int(contentLength)+1)
		n, err := io.ReadFull(r, buf)
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return buf[:n], nil
		}
		if err == io.EOF {
			return buf[:0], nil
		}
		if err != nil {
			return nil, err
		}
		// Body exceeded declared ContentLength: read remainder up to MaxBytesReader cap.
		rest, rerr := io.ReadAll(r)
		if rerr != nil {
			return nil, rerr
		}
		out := make([]byte, 0, n+len(rest))
		out = append(out, buf[:n]...)
		out = append(out, rest...)
		return out, nil
	}
	return io.ReadAll(r)
}

func (g *HTTPGateway) lockUID(call *httpCall, uid int32) func() {
	if g == nil || g.store == nil || uid <= 0 {
		return func() {}
	}
	if call != nil {
		if call.uid == 0 {
			call.uid = uid
		}
		bucket := int(uint32(uid) & 255)
		if call.lockedBucket == bucket {
			return func() {}
		}
		call.lockedBucket = bucket
		unlock := g.store.LockUID(uid)
		return func() {
			unlock()
			call.lockedBucket = -1
		}
	}
	return g.store.LockUID(uid)
}

// NewHTTPGateway creates an HTTPGateway
func NewHTTPGateway(addr string, store *storage.Store) *HTTPGateway {
	hs := newHandlerSet(store)

	cdnCandidates := []string{}
	if envCDN := strings.TrimSpace(os.Getenv("AGF_CDN_DIR")); envCDN != "" {
		cdnCandidates = append(cdnCandidates, envCDN)
	}
	if exeDir := config.ExecutableDir(); exeDir != "" {
		cdnCandidates = append(cdnCandidates,
			filepath.Join(exeDir, "cdn", "go.OtakuGames.ArteryGear.bilibili"),
			filepath.Join(exeDir, "..", "cdn", "go.OtakuGames.ArteryGear.bilibili"),
		)
	}
	cdnCandidates = append(cdnCandidates,
		"cdn/go.OtakuGames.ArteryGear.bilibili",
		"../cdn/go.OtakuGames.ArteryGear.bilibili",
		"../../cdn/go.OtakuGames.ArteryGear.bilibili",
	)
	cdnRoot := "cdn/go.OtakuGames.ArteryGear.bilibili"
	for _, c := range cdnCandidates {
		abs, err := filepath.Abs(c)
		if err == nil {
			if fi, err := os.Stat(abs); err == nil && fi.IsDir() {
				cdnRoot = abs
				break
			}
		}
	}

	fallbackDirs := splitEnvPathList(os.Getenv("AGF_CDN_FALLBACK_DIRS"))
	archiveDirs := splitEnvPathList(os.Getenv("AGF_CDN_ARCHIVE_DIRS"))
	if strings.EqualFold(filepath.Base(cdnRoot), "go.OtakuGames.ArteryGear.bilibili") {
		archiveDirs = append(archiveDirs, filepath.Dir(cdnRoot))
	}
	if exeDir := config.ExecutableDir(); exeDir != "" {
		archiveDirs = append(archiveDirs, filepath.Join(exeDir, "cdn"), exeDir)
	}
	archiveDirs = append(archiveDirs, "cdn", ".")

	gw := &HTTPGateway{
		addr:            addr,
		cdnRoot:         cdnRoot,
		cdnFallbackDirs: fallbackDirs,
		cdnArchiveDirs:  archiveDirs,
		store:           store,
		handlerSet:      hs,
		loginGate:       DefaultLoginGate(),
		metrics:         DefaultRuntimeMetrics(),
	}
	gw.hotVersion = gw.readOverlayHotVersion()

	mux := http.NewServeMux()
	mux.HandleFunc("/AppInterface", gw.handleAppInterface)
	mux.HandleFunc("/api/get", gw.handleApiGet)
	mux.HandleFunc("/path/get", gw.handlePathGet)
	mux.HandleFunc("/hotfix/get", gw.handleHotfixGet)
	mux.HandleFunc("/log", gw.handleLog)
	mux.HandleFunc("/hot", gw.handleHot)

	// Route all files under cdn/go.OtakuGames.ArteryGear.bilibili with custom stream handler supporting both GET and POST
	mux.HandleFunc("/files/", gw.handleStaticCDN)
	mux.HandleFunc("/cache/", gw.handleStaticCDN)
	mux.HandleFunc("/__agf_cdn_parts", gw.handleCDNPartsList)
	mux.HandleFunc("/__agf_cdn_part/", gw.handleCDNPartDownload)
	mux.HandleFunc("/__agf_update/", gw.handleDesktopUpdate)
	mux.HandleFunc("/mail", gw.handleSelfMail)
	mux.HandleFunc("/mail/", gw.handleSelfMail)

	// Fallback to handleAppInterface, known routes, or static file lookup under cdnRoot
	mux.HandleFunc("/", gw.handleFallback)

	gw.server = &http.Server{
		Addr:    addr,
		Handler: withHTTPPanicRecoveryWithMetrics(gw.withHTTPRateLimit(mux), gw.metricsOrDefault),
		// Timeouts: header/idle bounded against slowloris stalls; write left
		// generous (0) because CDN bundles are multi-GB over emulation NAT.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	return gw
}

// Start starts listening and serving HTTP (auto-detecting plain HTTP and TLS on the same port).
func (g *HTTPGateway) Start() error {
	_, err := g.startInternal(false, 0, 0, nil)
	return err
}

// StartWithFallback starts the HTTP gateway, retrying transient socket teardown
// and optionally falling back to fallbackPorts when primary bind remains busy.
func (g *HTTPGateway) StartWithFallback(
	allowFallback bool,
	primaryRetries int,
	retryDelay time.Duration,
	fallbackPorts []int,
) (configuredPort, actualPort int, fellBack bool, err error) {
	res, err := g.startInternal(allowFallback, primaryRetries, retryDelay, fallbackPorts)
	return res.configuredPort, res.actualPort, res.fellBack, err
}

func (g *HTTPGateway) logSecurityPosture() {
	mode := "LOCAL_COMPAT"
	if IsOnlineStrictMode() {
		mode = "ONLINE_STRICT"
	}
	allowlist := "disabled"
	if g != nil && g.loginGate != nil {
		allowlist = g.loginGate.PostureSummary()
	}
	mockRecharge := handler.IsMockRechargeAllowed()
	mockSDK := IsMockSDKAllowed()
	acctFallback := allowAccountFallback()
	loginRPM := resolveLoginRateLimitRPM()
	signSecret := httpSignSecret() != ""
	seedTestPlayer := isSeedTestPlayerEnvEnabled()
	log.Printf("[SEC] mode=%s allowlist=%s mock_recharge=%v mock_sdk=%v account_fallback=%v login_rpm=%d sign_secret=%v seed_test_player=%v",
		mode, allowlist, mockRecharge, mockSDK, acctFallback, loginRPM, signSecret, seedTestPlayer)
	if !IsOnlineStrictMode() && (allowlist == "disabled" || allowlist == "open_register" || mockRecharge || mockSDK || acctFallback) {
		log.Printf("[SEC][WARN] LOCAL_COMPAT mode active with relaxed protections (allowlist=%s mock_recharge=%v mock_sdk=%v account_fallback=%v); set AGF_ONLINE_STRICT=1 before public online deployment",
			allowlist, mockRecharge, mockSDK, acctFallback)
	}
}

func (g *HTTPGateway) accountIDForCall(uid int32, req *HTTPRequestBody) (accountID, channelID string) {
	if g != nil && g.store != nil && uid > 0 {
		if acct, ch, ok := g.store.AccountIdentityByUID(uid); ok {
			return acct, ch
		}
	}
	if req != nil {
		return storage.CanonicalAccountID(req.Account, req.Platform), req.Platform
	}
	return "", ""
}

func (g *HTTPGateway) checkAccountAccessGate(call *httpCall, action string, uid int32) bool {
	accountID, channelID := g.accountIDForCall(uid, call.req)
	if g.store != nil && accountID != "" && g.store.IsAccountBanned(accountID, time.Now().Unix()) {
		log.Printf("[HTTP][AUTH] %s rejected: uid=%d account=%q ip=%s reason=account_banned err=%d",
			action, uid, accountID, extractClientIP(call.rRemoteAddr), int32(pb.Err_BlackList))
		g.sendError(call.w, int32(pb.Err_BlackList))
		return false
	}
	if g.loginGate == nil {
		return true
	}
	blocked, reason := g.loginGate.CheckAccountAccessWithChannel(accountID, channelID)
	if !blocked {
		return true
	}
	errCode := int32(pb.ErrorEnum_ErrorEnum_NoWhitelist)
	if reason == "account_disabled" {
		errCode = int32(pb.Err_BlackList)
	}
	log.Printf("[HTTP][AUTH] %s rejected: uid=%d account=%q ip=%s reason=%s err=%d",
		action, uid, accountID, extractClientIP(call.rRemoteAddr), reason, errCode)
	g.sendError(call.w, errCode)
	return false
}

func (g *HTTPGateway) startInternal(
	allowFallback bool,
	primaryRetries int,
	retryDelay time.Duration,
	fallbackPorts []int,
) (listenBindResult, error) {
	if err := ValidateOnlineStrictConfig(); err != nil {
		return listenBindResult{}, err
	}
	g.logSecurityPosture()
	res, err := listenTCPWithRetryAndFallback(g.addr, allowFallback, primaryRetries, retryDelay, fallbackPorts)
	if err != nil {
		return res, fmt.Errorf("failed to listen HTTP on %s: %w", g.addr, err)
	}
	rawLn := res.listener
	g.addr = rawLn.Addr().String()
	g.inflightMu.Lock()
	g.inflightClosed = false
	g.inflightMu.Unlock()
	if g.server != nil {
		g.server.Addr = g.addr
		if g.server.Handler != nil && !g.inflightWrapped {
			g.server.Handler = g.withInflightTracking(g.server.Handler)
			g.inflightWrapped = true
		}
	}
	if res.fellBack {
		log.Printf("[HTTP] WARN primary %d busy (%v); fell back to port %d", res.configuredPort, res.primaryErr, res.actualPort)
	}

	tlsCfg, tlsErr := newEphemeralSelfSignedTLSConfig()
	if tlsErr != nil {
		log.Printf("[HTTP] TLS auto-cert init failed (plain HTTP only): %v", tlsErr)
	}
	l := newDualHTTPListener(rawLn, tlsCfg)
	g.listener = l

	g.wg.Add(1)
	go func() {
		defer g.wg.Done()
		if err := g.server.Serve(l); err != nil && err != http.ErrServerClosed {
			log.Printf("[HTTP] Server error: %v", err)
		}
	}()

	return res, nil
}

// Stop drains HTTP requests for up to ten seconds and then closes connections.
func (g *HTTPGateway) Stop() error {
	return g.StopWithTimeout(10 * time.Second)
}

// StopWithTimeout drains HTTP requests up to timeout before force-closing active sockets.
func (g *HTTPGateway) StopWithTimeout(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return g.shutdown(ctx)
}

func (g *HTTPGateway) beginInflight() bool {
	if g == nil {
		return true
	}
	g.inflightMu.RLock()
	if g.inflightClosed {
		g.inflightMu.RUnlock()
		return false
	}
	g.inflightWG.Add(1)
	g.inflightMu.RUnlock()
	return true
}

func (g *HTTPGateway) endInflight() {
	if g == nil {
		return
	}
	g.inflightWG.Done()
}

func (g *HTTPGateway) withInflightTracking(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !g.beginInflight() {
			http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
			return
		}
		defer g.endInflight()
		if r != nil {
			r = r.WithContext(context.WithValue(r.Context(), inflightTrackedKey{}, true))
		}
		next.ServeHTTP(w, r)
	})
}

// WaitInflight waits up to timeout for in-flight HTTP handlers to complete.
func (g *HTTPGateway) WaitInflight(timeout time.Duration) bool {
	if g == nil {
		return true
	}
	done := make(chan struct{})
	go func() {
		g.inflightWG.Wait()
		close(done)
	}()
	if timeout <= 0 {
		select {
		case <-done:
			return true
		default:
			return false
		}
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (g *HTTPGateway) shutdown(ctx context.Context) error {
	var err error
	timedOut := false
	if g.server != nil {
		if err = g.server.Shutdown(ctx); err != nil {
			timedOut = true
			err = errors.Join(err, g.server.Close())
		}
	}
	g.wg.Wait()
	g.inflightMu.Lock()
	g.inflightClosed = true
	g.inflightMu.Unlock()
	drainTimeout := httpInflightDrainTimeout
	if timedOut {
		if !g.WaitInflight(drainTimeout) {
			log.Printf("[HTTP] WARN timed out waiting %s for in-flight HTTP requests to drain after forced Close", drainTimeout)
		}
	} else {
		g.WaitInflight(drainTimeout)
	}
	g.closeCDNArchives()
	return err
}

// Addr returns the listener address
func (g *HTTPGateway) Addr() net.Addr {
	if g.listener != nil {
		return g.listener.Addr()
	}
	return nil
}

func recordCallEndpoint(uid int32, call *httpCall) {
	if uid <= 0 || call == nil {
		return
	}
	config.RecordClientPublicHost(uid, call.rHost)
	if call.useLocalHTTPProxy {
		config.RecordClientHTTPProxyHost(uid, localTLSProxyHost)
	} else {
		config.RecordClientHTTPProxyHost(uid, "")
	}
}

func withHTTPPanicRecovery(next http.Handler) http.Handler {
	return withHTTPPanicRecoveryWithMetrics(next, DefaultRuntimeMetrics)
}

func withHTTPPanicRecoveryWithMetrics(next http.Handler, metricsFn func() *RuntimeMetrics) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		logging.RecordRequestActivity()

		if r != nil && r.URL != nil && (r.URL.Path == "/files/ag_game/version" || r.URL.Path == "/api/health") {
			w.Header().Set("X-AGF-Version", logging.VersionSummary())
		}

		cw := &callResponseWriter{ResponseWriter: w}
		var reqErr string
		defer func() {
			if rec := recover(); rec != nil {
				reqErr = fmt.Sprintf("panic=%v", rec)
				path, method, remote := "", "", ""
				if r != nil {
					method = r.Method
					remote = clientIPFromRemoteAddr(r.RemoteAddr)
					if r.URL != nil {
						path = r.URL.Path
					}
				}
				log.Printf("[PANIC][HTTP] recovered path=%s method=%s remote=%s err=%v\n%s",
					path, method, remote, rec, debug.Stack())
				if !cw.wrote {
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
			}
			if !cw.slowLogged {
				if reqErr == "" && cw.statusCode >= http.StatusBadRequest {
					reqErr = fmt.Sprintf("status=%d", cw.statusCode)
				}
				path := ""
				if r != nil && r.URL != nil {
					path = r.URL.Path
				}
				dur := time.Since(start)
				isSlow := logSlowHTTPRequestCheck(0, 0, path, dur, reqErr)
				if metricsFn != nil {
					metricsFn().RecordHTTP(0, dur, reqErr != "", isSlow)
				}
			}
		}()
		next.ServeHTTP(cw, r)
	})
}

func (g *HTTPGateway) handleAppInterface(w http.ResponseWriter, r *http.Request) {
	if g != nil && (r == nil || r.Context().Value(inflightTrackedKey{}) == nil) {
		if !g.beginInflight() {
			http.Error(w, "Service Unavailable", http.StatusServiceUnavailable)
			return
		}
		defer g.endInflight()
	}
	start := time.Now()
	logging.RecordRequestActivity()
	outerCW, _ := w.(*callResponseWriter)
	cw := &callResponseWriter{ResponseWriter: w}
	w = cw
	remoteIP := ""
	if r != nil {
		remoteIP = clientIPFromRemoteAddr(r.RemoteAddr)
	}
	var reqUID int32
	var reqCmdID int32
	var reqErr string
	var call *httpCall
	defer func() {
		if rec := recover(); rec != nil {
			reqErr = fmt.Sprintf("panic=%v", rec)
			log.Printf("[PANIC][HTTP] recovered in AppInterface uid=%d cmd=%d remote=%s err=%v\n%s",
				reqUID, reqCmdID, remoteIP, rec, debug.Stack())
			if !cw.wrote {
				g.sendError(w, 9998)
			}
		}
		if call != nil && call.uid > 0 {
			reqUID = call.uid
		}
		if reqErr == "" && cw.errCode != 0 {
			reqErr = fmt.Sprintf("err_code=%d", cw.errCode)
		}
		dur := time.Since(start)
		if outerCW != nil {
			outerCW.slowLogged = true
		}
		path := "/AppInterface"
		if r != nil && r.URL != nil && r.URL.Path != "" {
			path = r.URL.Path
		}
		isSlow := logSlowHTTPRequestCheck(reqCmdID, reqUID, path, dur, reqErr)
		g.metricsOrDefault().RecordHTTP(reqCmdID, dur, reqErr != "", isSlow)
		if shouldLogRequest(reqCmdID, reqErr) {
			level := slog.LevelInfo
			if reqErr != "" {
				level = slog.LevelWarn
				if strings.HasPrefix(reqErr, "panic=") {
					level = slog.LevelError
				}
			}
			slog.Log(r.Context(), level, "[HTTP] request",
				slog.Int("uid", int(reqUID)),
				slog.Int("cmd_id", int(reqCmdID)),
				slog.String("remote", remoteIP),
				slog.Int64("duration_ms", dur.Milliseconds()),
				slog.String("err", reqErr),
			)
		}
		switch pb.CmdEnum(reqCmdID) {
		case pb.Cmd_PlayerLogin, pb.Cmd_PlayerRegist, pb.Cmd_PlayerLoginGetInfo:
			if reqErr != "" {
				log.Printf("[LOGIN][WARN][HTTP] cmd_id=%d uid=%d remote=%s duration_ms=%d err=%q",
					reqCmdID, reqUID, remoteIP, dur.Milliseconds(), reqErr)
			} else {
				log.Printf("[LOGIN][HTTP] cmd_id=%d uid=%d remote=%s duration_ms=%d",
					reqCmdID, reqUID, remoteIP, dur.Milliseconds())
			}
		}
	}()

	if r.Method != http.MethodPost {
		reqErr = "method_not_allowed"
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	// Cap request bodies and bound slow-body reads: legit game RPCs are KB-scale;
	// CDN /files/ & /cache/ remain unbounded for multi-GB downloads.
	const maxHTTPBodyBytes = 4 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maxHTTPBodyBytes)
	rc := http.NewResponseController(w)
	readDeadlineSet := false
	if timeout := appInterfaceReadTimeout; timeout > 0 {
		if derr := rc.SetReadDeadline(time.Now().Add(timeout)); derr == nil {
			readDeadlineSet = true
		} else if !errors.Is(derr, http.ErrNotSupported) {
			log.Printf("[HTTP] WARN SetReadDeadline failed remote=%s: %v", remoteIP, derr)
		}
	}
	bodyData, err := readHTTPBody(r.Body, r.ContentLength, maxHTTPBodyBytes)
	if err != nil {
		reqErr = err.Error()
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			http.Error(w, "Body too large", http.StatusRequestEntityTooLarge)
			return
		}
		var netErr net.Error
		if (errors.As(err, &netErr) && netErr.Timeout()) || errors.Is(err, os.ErrDeadlineExceeded) {
			log.Printf("[WARN][HTTP] AppInterface body read timeout remote=%s err=%v", remoteIP, err)
			w.Header().Set("Connection", "close")
			http.Error(w, "Request Timeout", http.StatusRequestTimeout)
			return
		}
		w.Header().Set("Connection", "close")
		http.Error(w, "Body too large", http.StatusRequestEntityTooLarge)
		return
	}
	if readDeadlineSet {
		_ = rc.SetReadDeadline(time.Time{})
	}
	defer r.Body.Close()

	if debugHTTPHexEnabled() {
		log.Printf("[HTTP] Received AppInterface POST body: len=%d bytes", len(bodyData))
		if len(bodyData) > 0 {
			dumpLen := len(bodyData)
			if dumpLen > 128 {
				dumpLen = 128
			}
			log.Printf("[HTTP] Body hex preview:\n%s", hex.Dump(bodyData[:dumpLen]))
		}
	}

	req, err := DecodeHTTPRequest(bodyData)
	if err != nil {
		reqErr = err.Error()
		log.Printf("[ERROR][HTTP] Failed to decode request remote=%s len=%d err=%v", remoteIP, len(bodyData), err)
		http.Error(w, "Invalid binary body", http.StatusBadRequest)
		return
	}
	reqCmdID = req.MsgID

	// 1. Verify sign
	if !verifyHTTPRequestSign(req.Sign, req.Timestamp, req.Platform, req.Account, req.MsgID, req.Token) {
		reqErr = "sign_mismatch"
		log.Printf("[AUTH][WARN][HTTP] Sign mismatch! msgId=%d account=%q remote=%s gotLen=%d", req.MsgID, req.Account, remoteIP, len(req.Sign))
		// Return TokenError (1000)
		g.sendError(w, int32(pb.Err_TokenError))
		return
	}

	// 2. Dispatch
	//
	// 切分说明：原先这里的局部变量 mainMsgID / mainMsgBody / getInfoServedUID /
	// trailingPushes 与闭包 logBodyDecodeFail / appendFriendPushes，已随 case 体
	// 一起搬进 httpCall（见 http_cmd_context.go）；下面 switch 中每个 case 只剩
	// 「label + 一次 serve 调用 + return」，被调用方法末尾的 g.finish(call) 等价于
	// 原先 switch 之后的收尾代码块（编码主回包 + trailing pushes、写响应）。
	call = &httpCall{
		w:                 w,
		rHost:             r.Host,
		rRemoteAddr:       r.RemoteAddr,
		useLocalHTTPProxy: isLocalProxyTLSRequest(r),
		req:               req,
		mainMsgID:         req.MsgID,
		lockedBucket:      -1,
		trailingPushes:    &pb.PushMsg2Client{},
	}
	switch pb.CmdEnum(req.MsgID) {
	case pb.Cmd_PlayerLogin, pb.Cmd_PlayerRegist, pb.Cmd_PlayerLoginGetInfo, pb.Cmd_RandomName, pb.Cmd_CheckName:
	default:
		if puid, ok := g.peekUID(req); ok && puid > 0 {
			reqUID = puid
			call.uid = puid
			if !g.checkAccountAccessGate(call, "AppInterface", puid) {
				return
			}
			recordCallEndpoint(puid, call)
			// 锁序铁律：CancelAndWait 必须在 lockUID 之前执行（避免与后台 worker 获取 LockUID 死锁）。
			if g.shouldCancelOfflineMOHBeforeLock(req) {
				if mgr := g.OfflineMOHManager(); mgr != nil {
					mgr.CancelAndWait(puid)
				}
			}
			defer g.lockUID(call, puid)()
			g.armFunctionOpenSnapshot(call, puid)
		}
	}

	switch pb.CmdEnum(req.MsgID) {
	case pb.Cmd_PlayerLogin: // 10000
		g.servePlayerLogin(call)
		return

	case pb.CmdEnum(10025): // CDKEYCheck
		g.serveCmd10025(call)
		return

	case pb.CmdEnum(10024): // CDKEYSet
		g.serveCmd10024(call)
		return

	case pb.Cmd_RandomName: // 10003
		g.serveRandomName(call)
		return

	case pb.Cmd_CheckName: // 10004
		g.serveCheckName(call)
		return

	case pb.Cmd_PlayerRegist: // 10001
		g.servePlayerRegist(call)
		return

	case pb.Cmd_PlayerLoginGetInfo: // 10002
		g.servePlayerLoginGetInfo(call)
		return

	case pb.Cmd_Pve: // 2005
		g.servePve(call)
		return

	case pb.Cmd_ChoiceSection: // 2002
		g.serveChoiceSection(call)
		return

	case pb.Cmd_SettleAccounts: // 2003
		g.serveSettleAccounts(call)
		return

	case pb.Cmd_SettleSpecialSection: // 2010 SettleSpecialSection（t92 跳过剧情结算）
		g.serveSettleSpecialSection(call)
		return

	case pb.Cmd_Friends: // 9001 pull (t99; Req empty; data via 9013-16)
		g.serveFriends(call)
		return

	case pb.Cmd_AddFriend: // 9002 apply {uid}
		g.serveAddFriend(call)
		return

	case pb.Cmd_AgreeAddFriend: // 9004 agree/refuse {uid, result}
		g.serveAgreeAddFriend(call)
		return

	case pb.Cmd_DelFriend: // 9005 delete {uid}
		g.serveDelFriend(call)
		return

	case pb.Cmd_AddBlackList: // 9006 blacklist-add {uid}
		g.serveAddBlackList(call)
		return

	case pb.Cmd_DelBlackList: // 9008 blacklist-remove {uid}
		g.serveDelBlackList(call)
		return

	case pb.Cmd_RecommendFriend: // 9009 recommend {index}
		g.serveRecommendFriend(call)
		return

	case pb.Cmd_SearchFriend: // 9010 search {name, type}
		g.serveSearchFriend(call)
		return

	case pb.Cmd_CancelAddFriend: // 9012 cancel {uid}
		g.serveCancelAddFriend(call)
		return

	case pb.Cmd_ReportPlayer: // 9017 report {uid, reportType, content}
		g.serveReportPlayer(call)
		return

	case pb.CmdEnum(9000): // KickPlayer: server-to-client only; client never sends -> fail closed
		g.serveCmd9000(call)
		return

	// ===== t101 家园族 14001-14021 =====
	// 14007 GetHomeInfo：全族 bootstrap。homeInfo 的四个子块（catFactoryInfo/
	// resourceShipInfo/masterShip/expeditionShipInfo）在客户端 InitData 里
	// 无 nil 守卫，因此服务端必须四块全满（见 pb.MarshalHomeInfo）。
	case pb.Cmd_GetHomeInfo: // 14007
		g.serveGetHomeInfo(call)
		return

	// 14001 CATFACTORYUPGRADE：双版本 pb 均无该 CmdID 描述符（地雷协议），
	// 客户端发送函数名错位（SendMsg_UpgradeCatFactory）。取「回包带回
	// catFactory 真值」形态：客户端回调只读 errorCode 后重拉 14007，
	// 即使回调走 nil 兜底也不会挂起。
	case pb.Cmd_CatFactoryUpgrade: // 14001
		g.serveCatFactoryUpgrade(call)
		return

	// 14003 UpgradeCatFactoryFinish：catFactory/catFactoryExp 均为 required，
	// 客户端虽只读 errorCode，proto 解码对 required 缺失会直接报错，故满构造。
	// 消耗经验/加速 -> 10011 Delta 必发。
	case pb.Cmd_UpgradeCatFactoryFinish: // 14003
		g.serveUpgradeCatFactoryFinish(call)
		return

	// 14002 FurnishUpgrade：ACK-only。客户端不等内容只等回包，必须回
	// Err_Success 防挂起；一致性靠 14007 重拉。
	case pb.Cmd_FurnishUpgrade: // 14002
		g.serveFurnishUpgrade(call)
		return

	// 14005 UpgradeResourceShip / 14006 UpgradeResourceShipFinish：最小面。
	// 14006 扣金币 -> 10011 Delta 必发。
	case pb.Cmd_UpgradeResourceShip: // 14005
		g.serveUpgradeResourceShip(call)
		return

	case pb.Cmd_UpgradeResourceShipFinish: // 14006
		g.serveUpgradeResourceShipFinish(call)
		return

	// 14008 SetRoomArmorGirl：roomInfo 真值回读（room:2 repeated）。
	case pb.Cmd_SetRoomArmorGirl: // 14008
		g.serveSetRoomArmorGirl(call)
		return

	// 14009 SetRoomFurnish / 14010 UnlockRoom / 14011 UnlockRoomPoint：ACK-only。
	case pb.Cmd_SetRoomFurnish: // 14009
		g.serveSetRoomFurnish(call)
		return

	case pb.Cmd_UnlockRoom: // 14010
		g.serveUnlockRoom(call)
		return

	case pb.Cmd_UnlockRoomPoint: // 14011
		g.serveUnlockRoomPoint(call)
		return

	// 14012 ReceiveHomeResource：Rsp required 1-8 全满 + firstTime opt(9)。
	// 收资源入包 -> 10011 Delta 必发。
	case pb.Cmd_ReceiveHomeResource: // 14012
		g.serveReceiveHomeResource(call)
		return

	// 14013 UpgradeHome：masterShip 真值。开新舱室可能消耗道具，故同样打 Delta。
	case pb.Cmd_UpgradeHome: // 14013
		g.serveUpgradeHome(call)
		return

	// 14015 SetRoomFurnishSuit：roomInfo 真值。
	case pb.Cmd_SetRoomFurnishSuit: // 14015
		g.serveSetRoomFurnishSuit(call)
		return

	// 14017 HomeEventTrigger：母舰剧场互动事件（106052 客户端无发送点，服务端仍保留
	// 权威入口；老存档回填由 buildHandbookGroupsFor 的 BackfillEligibleHomeEvents 完成）。
	// 成功时网关补一帧 10011 handbook 增量（组 id = eventNum）。
	case pb.CmdEnum_CmdEnum_HomeEventTrigger: // 14017
		g.serveHomeEventTrigger(call)
		return

	// 14018 StartExpeditionMission：mission 真值。
	case pb.Cmd_StartExpeditionMission: // 14018
		g.serveStartExpeditionMission(call)
		return

	// 14019 FinishExpeditionMission：Req missionId = 字段号 3。奖励入包 ->
	// 10011 Delta 必发。
	case pb.Cmd_FinishExpeditionMission: // 14019
		g.serveFinishExpeditionMission(call)
		return

	// 14020 InterruptExpeditionMission：Req missionId = 字段号 3。
	case pb.Cmd_InterruptExpeditionMission: // 14020
		g.serveInterruptExpeditionMission(call)
		return

	// 14021 RestartExpeditionMission：Req 空 body，语义 = 「重启全部已完成远征」。
	case pb.Cmd_RestartExpeditionMission: // 14021
		g.serveRestartExpeditionMission(call)
		return

	case pb.Cmd_GetChestReward: // 2007
		g.serveGetChestReward(call)
		return

	case pb.Cmd_RaidSpire: // 2011
		g.serveRaidSpire(call)
		return

	case pb.Cmd_SkipReward: // 2013
		g.serveSkipReward(call)
		return

	case pb.Cmd_GetMopUpReward: // 16001
		g.serveGetMopUpReward(call)
		return

	case pb.Cmd_GetCatEquipAG: // 320000 取猫球编队某流派战姬详情
		g.serveGetCatEquipAG(call)
		return

	case pb.Cmd_SaveCatBallEquipAG: // 320001 保存猫球编队装备/流派选择
		g.serveSaveCatBallEquipAG(call)
		return

	case pb.Cmd_ExtraBuy: // 320002 购买额外挑战次数
		g.serveExtraBuy(call)
		return

	case pb.Cmd_GetCurProblem: // 320003 设定并返回当前难题（回包驱动编队面板）
		g.serveGetCurProblem(call)
		return

	case pb.Cmd_CatBallChoiceSection: // 320004 猫球进战
		g.serveCatBallChoiceSection(call)
		return

	case pb.Cmd_CatBallSettleAccounts: // 320005 猫球结算（正常结束与中途退出同一入口）
		g.serveCatBallSettleAccounts(call)
		return

	case pb.Cmd_GetWinCountReward: // 320006 领取胜场阶段奖
		g.serveGetWinCountReward(call)
		return

	case pb.Cmd_CatBallSkipCouponSettle: // 320007 跳过券直接结算
		g.serveCatBallSkipCouponSettle(call)
		return

	case pb.CmdEnum_CmdEnum_QuitButtle: // 2009 — reconnect-cancel bail-out; client applies QuitBattle on receipt
		g.serveQuitButtle(call)
		return

	case pb.CmdEnum_CmdEnum_PlayerRefresh: // 10111 — main-screen stale-timer refresh ping
		g.servePlayerRefresh(call)
		return

	case pb.CmdEnum(pb.CmdArmorGirlUpLevel): // 4001 ArmorGirlUpLevel（真机走 HTTP）
		g.serveCmd4001(call)
		return

	case pb.CmdEnum(pb.CmdArmorGirlAwake): // 4013 ArmorGirlAwake
		g.serveCmd4013(call)
		return

	case pb.CmdEnum(pb.CmdArmorGirlRank): // 4015 ArmorGirlRank
		g.serveCmd4015(call)
		return

	case pb.CmdEnum(pb.CmdArmorGirlUpSkill): // 4004 ArmorGirlUpSkill 技能升级
		g.serveCmd4004(call)
		return

	case pb.CmdEnum(pb.CmdArmorGirlWearAndTearEquip): // 4005 装备穿脱
		g.serveCmd4005(call)
		return

	case pb.CmdEnum(pb.CmdEnum_CmdEnum_ArmorGirlUpStar): // 4002 ArmorGirlUpStar（旧单体，t25 复用 4036 规则）
		g.serveCmd4002(call)
		return

	case pb.CmdEnum(pb.CmdArmorGirlUpStarBatch): // 4036 ArmorGirlUpStarBatch
		g.serveCmd4036(call)
		return

	case pb.CmdEnum(pb.CmdEquipIntensify): // 4006 ArmorGirlEquipIntensify（真机走 HTTP）
		g.serveCmd4006(call)
		return

	// ---- t5 首批协议：装备扩展（4011 / 4010 / 4009）-------------------------
	//
	// 与 network/tcp_server.go 同源：同一手写 codec + 同一 handler。
	// 货币/道具增量由 snapshotPlayerDelta -> appendPlayerDelta 统一补推 10011，
	// 所以这里不需要再消费 handler 返回的 HandlerSync（TCP 侧才需要显式推）。
	case pb.CmdEnum_CmdEnum_ArmorGirlEquipLock: // 4011 装备锁定/解锁
		g.serveArmorGirlEquipLock(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlEquipSale: // 4010 装备出售
		g.serveArmorGirlEquipSale(call)
		return

	case pb.CmdEnum_CmdEnum_ItemResolve: // 4054 深研素材出售
		g.serveItemResolve(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlEquipRecast: // 4009 装备重铸
		g.serveArmorGirlEquipRecast(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlEquipMake: // 4014 装备制造
		g.serveArmorGirlEquipMake(call)
		return

	case pb.CmdEnum_CmdEnum_EquipCompose: // 4023 装备合成（主件升级、素材消耗）
		g.serveEquipCompose(call)
		return

	case pb.CmdEnum_CmdEnum_AddEquipPreinstall: // 4040 预设保存（新建/覆盖）
		g.serveAddEquipPreinstall(call)
		return

	case pb.CmdEnum_CmdEnum_RemoveEquipPreinstall: // 4041 预设删除
		g.serveRemoveEquipPreinstall(call)
		return

	// ---- t42 装备成长：洗练、注能与背包扩容 -------------------------------
	case pb.CmdEnum_CmdEnum_EquipRemould: // 4047 装备洗练掷骰
		g.serveEquipRemould(call)
		return

	case pb.CmdEnum_CmdEnum_EquipRemouldChoice: // 4049 洗练保留/应用
		g.serveEquipRemouldChoice(call)
		return

	case pb.CmdEnum_CmdEnum_EquipRemouldFullEnergy: // 4050 注满洗练能量
		g.serveEquipRemouldFullEnergy(call)
		return

	case pb.CmdEnum_CmdEnum_EquipBackpackExpansion: // 4008 装备背包扩容
		g.serveEquipBackpackExpansion(call)
		return

	// ---- t5 首批协议：签到 / 活动（12000 / 12003）---------------------------
	case pb.CmdEnum_CmdEnum_Sign: // 12000 签到领取
		g.serveSign(call)
		return

	case pb.CmdEnum_CmdEnum_GetActivity: // 12003 活动详情
		g.serveGetActivity(call)
		return

	case pb.CmdEnum_CmdEnum_GetActivityList:
		g.serveGetActivityList(call)
		return

	case pb.CmdEnum_CmdEnum_GetActivityTaskReward: // 12005 活动任务领奖
		g.serveGetActivityTaskReward(call)
		return

	case pb.CmdEnum_CmdEnum_CheckActivityReplay: // 12028 常驻活动（活动回放）页签状态
		g.serveCheckActivityReplay(call)
		return
		// 本协议只读配表开关，不触碰存档 ⇒ 无增量同步（不调 snapshotPlayerDelta/appendPlayerDelta）。

	case pb.CmdEnum_CmdEnum_SetOption: // 10019 SetOption（客户端选项设置）
		g.serveSetOption(call)
		return

	case pb.CmdEnum_CmdEnum_FormationReplace: // 1004 FormationReplace（编队替换/保存）
		g.serveFormationReplace(call)
		return

	case pb.CmdEnum_CmdEnum_FormationDefault: // 1005 FormationDefault（设置默认阵容）
		g.serveFormationDefault(call)
		return

	// t91/t2 编队·技能预设族：1002/1006/1007/1008 在 tcp_server.go 早已实现，
	// 但客户端 Lua（NetWorkManager.SendMessage:70-75）把所有业务包都走 HTTP
	// /AppInterface，真机点「队伍」按钮时的 1006 因网关无 case 落到 default，
	// 回 9998 通用错误，UIAutoSetting 面板因此不打开（2026-11-03 20:40:31 实证）。
	case pb.CmdEnum_CmdEnum_FormationName: // 1002 FormationName（编队改名）
		g.serveFormationName(call)
		return

	case pb.CmdEnum_CmdEnum_getAgAutoSkill: // 1006 getAgAutoSkill（技能预设查询）
		g.serveGetAgAutoSkill(call)
		return

	case pb.CmdEnum_CmdEnum_SetAgAutoSkill: // 1007 SetAgAutoSkill（保存技能方案）
		g.serveSetAgAutoSkill(call)
		return

	case pb.CmdEnum_CmdEnum_SetAgAutoSkillIndexName: // 1008 SetAgAutoSkillIndexName（预设改名）
		g.serveSetAgAutoSkillIndexName(call)
		return

	case pb.CmdEnum_CmdEnum_AddArmorGirlHeart: // 4032 AddArmorGirlHeart
		g.serveAddArmorGirlHeart(call)
		return

	case pb.CmdEnum_CmdEnum_UnlcokFavor: // 4063 UnlcokFavor
		g.serveUnlcokFavor(call)
		return

	case pb.CmdEnum_CmdEnum_FavorRemould: // 4064 FavorRemould
		g.serveFavorRemould(call)
		return

	case pb.CmdEnum_CmdEnum_FavorRemouldSelect: // 4065 FavorRemouldSelect
		g.serveFavorRemouldSelect(call)
		return

	case pb.CmdEnum_CmdEnum_LockFavorRemould: // 4066 LockFavorRemould
		g.serveLockFavorRemould(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlWearAndTearCatBall: // 4058
		g.serveArmorGirlWearAndTearCatBall(call)
		return

	case pb.CmdEnum_CmdEnum_SuperCatBallUpLevel: // 4056
		g.serveSuperCatBallUpLevel(call)
		return

	case pb.CmdEnum_CmdEnum_SuperCatBallUpStar: // 4057
		g.serveSuperCatBallUpStar(call)
		return

	// 6027 BuyEventQuest（资源本买次数，HTTP 通道）
	//
	// 客户端 RequestCenter.lua:510 SendMsg_BuyEventQuestTimes(组, 次数) 走 WriteBuffer，
	// 即 HTTP；调用点 UIExpDungeonsCtrl.lua:184(组4) / UICoinDungeonsCtrl.lua:192(组5) /
	// UIStrenthStoneDungeonsCtrl.lua:149(组6) / UIExclusiveWeaponsMateriaCtrl.lua:186(组7)。
	// 回包必须带 eventGroup(字段 2)：PveDataManager.lua:214 UpdateEventQuestTimes 只在
	// msg.eventGroup 非空时整组替换，否则玩家扣了钻石却看不到次数变化。
	case pb.CmdEnum_CmdEnum_BuyEventQuest: // 6027
		g.serveBuyEventQuest(call)
		return

	// 6034 TeamRecommend（通关队伍推荐，HTTP 通道）
	//
	// RequestCenter.lua:1064 SendMsg_TeamRecommend(sectionId, type=EnumBattle.eventQuest)；
	// 调用点 UIExpDungeonsCtrl.lua:146 / UICoinDungeonsCtrl.lua:145（点「通关队伍」按钮）。
	// 本服没有跨玩家推荐数据，回 Success + 空 teamInfos：
	// PveDataManager.lua:860 对空 repeated 做 for i=1,0（零次迭代），UIPassSectionTeam 安全空列表；
	// 若回错误码，DataManager 会走 ErrorMessageHandler 弹窗，玩家会以为按钮坏了。
	case pb.CmdEnum_CmdEnum_TeamRecommend: // 6034
		g.serveTeamRecommend(call)
		return

	// 10115 RechargeItem（充值配置，HTTP 通道）
	//
	// RequestCenter.lua:1449 SendMsg_GetRechargeConfigInfo；调用点 UIBackActivityCtrl.lua:51 与
	// UIStoreCtrl.lua:1620，条件是本地没有缓存的充值配置。本服无支付通道，
	// 旧代码落到 default 回 9998 触发 ErrorMessageHandler，并在服务端刷 Unhandled 日志。
	// 回 Success 空壳（只写 errorCode，不写 item/store）即可：
	// StoreDataManager.lua:678 对空 repeated 取 # 得 0，GetRechargeItemInfoById 返回 nil，
	// 支付相关 UI 走「道具不存在」分支而不弹通讯错误。
	case pb.CmdEnum_CmdEnum_RechargeItem: // 10115
		g.serveRechargeItem(call)
		return

	case pb.CmdEnum_CmdEnum_StartRecharge: // 10040 StartRecharge（t7）
		g.serveStartRecharge(call)
		return

	case pb.CmdEnum_CmdEnum_GoogleExchange: // 10041 GoogleExchange（t7）
		g.serveGoogleExchange(call)
		return

	case pb.CmdEnum_CmdEnum_ApplyRecommendTeam: // 6035 ApplyRecommendTeam（t7）
		g.serveApplyRecommendTeam(call)
		return

	case pb.CmdEnum_CmdEnum_SpireRanking: // 6036 SpireRanking（t7）
		g.serveSpireRanking(call)
		return

	case pb.CmdEnum_CmdEnum_SpireFastRanking: // 6037 SpireFastRanking（t7）
		g.serveSpireFastRanking(call)
		return

	case pb.CmdEnum_CmdEnum_BeginPack, pb.CmdEnum_CmdEnum_SetGoods, pb.CmdEnum_CmdEnum_GetGoods: // M03 t8
		g.serveGroup3BeginPack(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlCommentGet, pb.CmdEnum_CmdEnum_ArmorGirlCommentAdd, pb.CmdEnum_CmdEnum_ArmorGirlCommentZan, pb.CmdEnum_CmdEnum_ArmorGirlZanAdd, pb.CmdEnum_CmdEnum_ArmorGirlZanGet, pb.CmdEnum_CmdEnum_ChangeElementAndCareer, pb.CmdEnum_CmdEnum_ChangeAwakeAttr: // M04 t8
		g.serveGroup7ArmorGirlCommentGet(call)
		return

	case pb.CmdEnum_CmdEnum_GetNineTaskList, pb.CmdEnum_CmdEnum_GetNineTaskReward, pb.CmdEnum_CmdEnum_GetNineGroupReward, pb.CmdEnum_CmdEnum_HomeInteractiveNumUp, pb.CmdEnum_CmdEnum_GetActivityTaskListReward, pb.CmdEnum_CmdEnum_RTATask: // M08 t8
		g.serveGroup6GetNineTaskList(call)
		return

	case pb.CmdEnum_CmdEnum_Mails: // 11000 Mails（拉取邮件列表）
		g.serveMails(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlLockOrUnlock: // 4003 战姬锁定/解锁
		g.serveArmorGirlLockOrUnlock(call)
		return

	case pb.CmdEnum_CmdEnum_StoreAllList: // 3005 商店全列表（真实货架，与 3001/3003 同源）
		g.serveStoreAllList(call)
		return

	case pb.CmdEnum_CmdEnum_GetTaskReward: // 8002
		g.serveGetTaskReward(call)
		return

	case pb.CmdEnum_CmdEnum_StoreList: // 3001 开界面拉货架
		g.serveStoreList(call)
		return

	case pb.CmdEnum_CmdEnum_StoreRefresh: // 3003 手动刷新货架
		g.serveStoreRefresh(call)
		return

	case pb.CmdEnum_CmdEnum_BuyGoods: // 3002
		g.serveBuyGoods(call)
		return

	// ── t17 活动三件套 ──────────────────────────────────────────────────────────────
	case pb.CmdEnum_CmdEnum_ActivityStoreList: // 12019
		g.serveActivityStoreList(call)
		return

	case pb.CmdEnum_CmdEnum_BuyActGoods: // 12010
		g.serveBuyActGoods(call)
		return

	case pb.CmdEnum_CmdEnum_BuyTicketBossTimes: // 12027
		g.serveBuyTicketBossTimes(call)
		return

	case pb.CmdEnum_CmdEnum_PvPMain, pb.CmdEnum_CmdEnum_SetDefendArmorGirlFormation, pb.CmdEnum_CmdEnum_PvPSettleAccounts, pb.CmdEnum_CmdEnum_PvPRefresh, pb.CmdEnum_CmdEnum_PvPRank, pb.CmdEnum_CmdEnum_PvPAuto, pb.CmdEnum_CmdEnum_PvPBattleHistory, pb.CmdEnum_CmdEnum_PvPChallengeTimesBuy, pb.CmdEnum_CmdEnum_SetAttackArmorGirlFormation, pb.CmdEnum_CmdEnum_WorldBossMain, pb.CmdEnum_CmdEnum_WorldBossRankList, pb.CmdEnum_CmdEnum_HistoryRankList, pb.CmdEnum_CmdEnum_GetRankTeamInfo, pb.CmdEnum_CmdEnum_WorldBossChoiceSection, pb.CmdEnum_CmdEnum_BattleLog, pb.CmdEnum_CmdEnum_linkView, pb.CmdEnum_CmdEnum_WorldBossSettleAccounts, pb.CmdEnum_CmdEnum_WorldBossSweep, pb.CmdEnum_CmdEnum_GetRTAServerInfo, pb.CmdEnum_CmdEnum_SaveIntDatas, pb.CmdEnum_CmdEnum_GetIntDatas, pb.CmdEnum_CmdEnum_GetChapterInfo, pb.CmdEnum_CmdEnum_GetSectionInfo, pb.CmdEnum_CmdEnum_ConfirmNode, pb.CmdEnum_CmdEnum_ConfirmEvent, pb.CmdEnum_CmdEnum_SetSupportAG, pb.CmdEnum_CmdEnum_GetRoguePointReward, pb.CmdEnum_CmdEnum_GetRogueHandBookReward, pb.CmdEnum_CmdEnum_BlessEnhanced, pb.CmdEnum_CmdEnum_GetRogueHandBook, pb.CmdEnum_CmdEnum_RecoverRogueAG, pb.CmdEnum_CmdEnum_RogueBattleSettle, pb.CmdEnum_CmdEnum_GetExploreInfo, pb.CmdEnum_CmdEnum_RecoverRogueAGAll, pb.CmdEnum_CmdEnum_GetRecoverRogueStore, pb.CmdEnum_CmdEnum_RecoverAG, pb.CmdEnum_CmdEnum_RecoverAllAG, pb.CmdEnum_CmdEnum_QuitChapterSettle, pb.CmdEnum_CmdEnum_SetRogueAuto: // M13/M21/M25/M28 t11
		g.serveGroup39PvPMain(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlSkillIntensifyReturn: // 4027 技能重置（t14）
		g.serveArmorGirlSkillIntensifyReturn(call)
		return
	case pb.CmdEnum_CmdEnum_ArmorGirlRankReturn: // 4028 数据链重置（t14）
		g.serveArmorGirlRankReturn(call)
		return
	case pb.CmdEnum_CmdEnum_ArmorGirlReturn: // 4029 战姬重置（t14）
		g.serveArmorGirlReturn(call)
		return
	case pb.CmdEnum_CmdEnum_TechTreeGetReward: // 4033 科技树领奖（t14）
		g.serveTechTreeGetReward(call)
		return
	case pb.CmdEnum_CmdEnum_GetTechTree: // 4035 科技树查询（t14）
		g.serveGetTechTree(call)
		return
	case pb.CmdEnum_CmdEnum_EquipAwake: // 4051 装备觉醒（t14）
		g.serveEquipAwake(call)
		return
	case pb.CmdEnum_CmdEnum_SuperCatBallMark: // 4061 猫球星标（t14）
		g.serveSuperCatBallMark(call)
		return
	case pb.CmdEnum_CmdEnum_NowEventPass: // 15000 旧通行证主页（t14）
		g.serveNowEventPass(call)
		return
	case pb.CmdEnum_CmdEnum_BuyPass: // 15001 购买通行证（t14）
		g.serveBuyPass(call)
		return
	case pb.CmdEnum_CmdEnum_ReceiveLevelReward: // 15002 等级奖励领取（t14）
		g.serveReceiveLevelReward(call)
		return
	case pb.CmdEnum_CmdEnum_BuyLevel: // 15003 购买等级（t14）
		g.serveBuyLevel(call)
		return
	case pb.CmdEnum_CmdEnum_BatchReceive: // 15004 批量领取（t14）
		g.serveBatchReceive(call)
		return
	case pb.CmdEnum_CmdEnum_GetNowEventPass: // 310001 新通行证主页（t14）
		g.serveGetNowEventPass(call)
		return
	case pb.CmdEnum_CmdEnum_NewReceiveLevelReward: // 310002 新等级奖励（t14）
		g.serveNewReceiveLevelReward(call)
		return
	case pb.CmdEnum_CmdEnum_NewBatchReceive: // 310003 新批量领取（t14）
		g.serveNewBatchReceive(call)
		return
	case pb.CmdEnum_CmdEnum_BuyPassNew: // 310004 新购买通行证（t14）
		g.serveBuyPassNew(call)
		return
	case pb.CmdEnum_CmdEnum_BuyLevelNew: // 310005 新购买等级（t14）
		g.serveBuyLevelNew(call)
		return
	case pb.CmdEnum_CmdEnum_GetLevelListRewards: // 310006 等级列表奖励（t14）
		g.serveGetLevelListRewards(call)
		return
	case pb.CmdEnum_CmdEnum_GetPassNewGroupConfig: // 310007 通行证组配置（t14）
		g.serveGetPassNewGroupConfig(call)
		return
	case pb.CmdEnum_CmdEnum_GeTPassTaskReward: // 310008 通行证任务奖励（t14）
		g.serveGeTPassTaskReward(call)
		return
	case pb.CmdEnum_CmdEnum_FinishJigsaw: // 210001 拼图完成（t14）
		g.serveFinishJigsaw(call)
		return
	case pb.CmdEnum_CmdEnum_FinishBigJigsaw: // 210004 大拼图完成（t61补路由，复用serveFinishBigJigsaw）
		g.serveFinishBigJigsaw(call)
		return
	case pb.CmdEnum_CmdEnum_JigsawRedPoint: // 210003 拼图红点（t14）
		g.serveJigsawRedPoint(call)
		return
	case pb.CmdEnum_CmdEnum_FinishLevelGameSection: // 210005 关卡游戏结算（t14）
		g.serveFinishLevelGameSection(call)
		return
	case pb.CmdEnum_CmdEnum_Reasoning: // 210006 推理解谜（t14）
		g.serveReasoning(call)
		return
	case pb.CmdEnum_CmdEnum_CumRechargeReward: // 240002 累充领奖（t14）
		g.serveCumRechargeReward(call)
		return
	case pb.CmdEnum_CmdEnum_CumConsumeReward: // 240004 累消领奖（t14）
		g.serveCumConsumeReward(call)
		return
	case pb.CmdEnum_CmdEnum_GetReturnReward: // 250002 回归奖励（t14）
		g.serveGetReturnReward(call)
		return
	case pb.CmdEnum_CmdEnum_GetReturnSignReward: // 250003 回归签到奖励（t14）
		g.serveGetReturnSignReward(call)
		return
	case pb.CmdEnum_CmdEnum_GlobalBossMain: // 260001 全服Boss主页（t14）
		g.serveGlobalBossMain(call)
		return
	case pb.CmdEnum_CmdEnum_GlobalBossRankList: // 260002 全服Boss排行（t14）
		g.serveGlobalBossRankList(call)
		return
	case pb.CmdEnum_CmdEnum_GlobalBossSettleAccounts: // 260003 全服Boss结算（t14）
		g.serveGlobalBossSettleAccounts(call)
		return
	case pb.CmdEnum_CmdEnum_GetGlobalBossStepReward: // 260004 Boss阶段奖励（t14）
		g.serveGetGlobalBossStepReward(call)
		return
	case pb.CmdEnum_CmdEnum_CharacterTaskMain: // 270001 角色任务主页（t14）
		g.serveCharacterTaskMain(call)
		return
	case pb.CmdEnum_CmdEnum_ActivateCharacterGroup: // 270002 角色组激活（t14）
		g.serveActivateCharacterGroup(call)
		return
	case pb.CmdEnum_CmdEnum_GetCharacterTaskReward: // 270003 角色任务奖励（t14）
		g.serveGetCharacterTaskReward(call)
		return
	case pb.CmdEnum_CmdEnum_GetCharacterGroupReward: // 270004 角色组奖励（t14）
		g.serveGetCharacterGroupReward(call)
		return
	case pb.CmdEnum_CmdEnum_GetTreeNodeReward: // 290002 奖励树节点（t14）
		g.serveGetTreeNodeReward(call)
		return
	case pb.Cmd_GuildCreate, pb.Cmd_GuildQuit, pb.Cmd_GuildDisband, pb.Cmd_GuildBulletinChange, pb.Cmd_GuildTick, pb.Cmd_GuildPermissionChange, pb.Cmd_GuildRandomList, pb.Cmd_GuildSearch, pb.Cmd_GuildJoinApply, pb.Cmd_GuildChange, pb.Cmd_GuildGetJoinApplyList, pb.Cmd_GuildPassJoinApply, pb.Cmd_GuildRefuseJoinApply, pb.Cmd_GuildInviteMeList, pb.Cmd_GuildPassInviteMe, pb.Cmd_GuildRefuseInviteMe, pb.Cmd_GuildInvitePlayer, pb.Cmd_GuildSearchPlayerByNotJoin, pb.Cmd_GuildSign, pb.Cmd_GuildBuild, pb.Cmd_GuildBuildList, pb.Cmd_GuildSupportList, pb.Cmd_GuildSupport, pb.Cmd_GuildInitSupport, pb.Cmd_GuildTaskList, pb.Cmd_GuildGetTaskReward, pb.Cmd_GetGuildInfo, pb.Cmd_GuildMyApplyList, pb.Cmd_GuildRevokeMyApply, pb.Cmd_GuildInfoGetById, pb.Cmd_GuildGetUnLockIcon, pb.Cmd_GuildGetUnLockIconFrame, pb.Cmd_GuildBossMain, pb.Cmd_BuyChallengeCount, pb.Cmd_AbandonBoss, pb.Cmd_GuildBossTaskList, pb.Cmd_GuildBossTaskReward, pb.Cmd_GuildBossTaskAllRewards, pb.Cmd_NextGuildBossLog, pb.Cmd_GuildBossSettleAccounts, pb.Cmd_GuildGvgInfoGet, pb.Cmd_GuildGvgGetInfo, pb.Cmd_GuildGvgChangeFaction, pb.Cmd_GuildGvgChangePolicy, pb.Cmd_GuildGvgBattleshipConfig, pb.Cmd_GuildGvgGetBattleshipConfig, pb.Cmd_GuildGvgGetSeasonHonor, pb.Cmd_GuildGvgGetDefensiveSquad, pb.Cmd_GuildGvgGetAttackSquad, pb.Cmd_GuildGvgDefensiveSquad, pb.Cmd_GuildGvgMemberBattleStatus, pb.Cmd_GuildGvgMemberLastStatus, pb.Cmd_GuildGvgMemberSeasonStatus, pb.Cmd_GuildGvgRoundsBattleStatus, pb.Cmd_GuildGvgSeasonRank, pb.Cmd_GuildGvgGetConfigPlayerInfo, pb.Cmd_GuildGvgPosConfigList, pb.Cmd_GuildGvgGetBattleLog, pb.Cmd_GuildGvgChoiceSection, pb.Cmd_GuildGvgSettleAccounts, pb.Cmd_ClientConfig, pb.Cmd_PickCard: // M17/M18/M22 公会域 t10
		g.serveGroup62GuildCreate(call)
		return

	case pb.CmdEnum_CmdEnum_GetRandomStore: // 12006 随机兑换商店取池（t9）
		g.serveGetRandomStore(call)
		return

	case pb.CmdEnum_CmdEnum_BuyRandomGoods: // 12007 随机兑换商店购买（t9）
		g.serveBuyRandomGoods(call)
		return

	case pb.CmdEnum_CmdEnum_RefreshRandomStore: // 12008 随机兑换商店刷新（t9）
		g.serveRefreshRandomStore(call)
		return

	case pb.CmdEnum_CmdEnum_EventStoreList: // 12009 活动商店列表（t9）
		g.serveEventStoreList(call)
		return

	case pb.CmdEnum_CmdEnum_AlchemyExplore: // 12021 炼金探索派出（t9）
		g.serveAlchemyExplore(call)
		return

	case pb.CmdEnum_CmdEnum_AlchemyExploreCancel: // 12022 炼金探索取消（t9）
		g.serveAlchemyExploreCancel(call)
		return

	case pb.CmdEnum_CmdEnum_AlchemyExploreFinish: // 12023 炼金探索完成（t9）
		g.serveAlchemyExploreFinish(call)
		return

	case pb.CmdEnum_CmdEnum_AlchemyTaskFinish: // 12024 炼金任务完成（t9）
		g.serveAlchemyTaskFinish(call)
		return

	case pb.CmdEnum_CmdEnum_GetPointRankReward: // 12025 积分排行领奖（t9）
		g.serveGetPointRankReward(call)
		return

	case pb.CmdEnum_CmdEnum_UseItem: // 10022
		g.serveUseItem(call)
		return

	case pb.CmdEnum_CmdEnum_MailGetReward: // 11002
		g.serveMailGetReward(call)
		return

	case pb.CmdEnum_CmdEnum_DeleteMail: // 11006
		g.serveDeleteMail(call)
		return

	case pb.CmdEnum_CmdEnum_GetPlayerCache: // 10031
		g.serveGetPlayerCache(call)
		return

	case pb.CmdEnum_CmdEnum_OfflineSettleAccounts: // 6029
		g.serveOfflineSettleAccounts(call)
		return

	case pb.CmdEnum_CmdEnum_GetHandbook: // 10017
		g.serveGetHandbook(call)
		return

	case pb.CmdEnum_CmdEnum_UnlockHandbook: // 10121
		g.serveUnlockHandbook(call)
		return
		// 偏差登记（t30/F2 → t3 更正）：10121 成功后当前【不】追帧 10018 推送
		// （t46 行为，是否一并恢复待裁定）。这与 10018 本身可用与否无关：该推送已在
		// 登录尾包恢复（handler/push_gap.go:BuildGapLoginPushes）。客户端收 10018 会崩的
		// 真实原因是其自身缺类 PlayerAndMall_pb.GetHandbook_S2C_Push（本版 30 个
		// _pb.lua 全无此类；135 message ↔ 135 导出无遗漏），属客户端死代码，不是服务端
		// 协议错误，也不应用 pcall 掩盖。面板刷新亦可用下一次 10017 拉取。

	// t106 资料族（HTTP only；红线：严禁 TCP case，严禁为 D 族建 case）。
	// S1 存储回显无 Delta；S2 消耗/发奖成功夹带 10011 Delta；失败只回错误码。
	case pb.CmdEnum_CmdEnum_ChangePlayerName: // 10013
		g.serveChangePlayerName(call)
		return
	case pb.CmdEnum_CmdEnum_ChangePlayerBirthday: // 10014
		g.serveChangePlayerBirthday(call)
		return
	case pb.CmdEnum_CmdEnum_ChangePlayerContent: // 10015
		g.serveChangePlayerContent(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeShowId: // 10020 ChangeShowPlayerInfo
		g.serveChangeShowId(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeIcon: // 10027
		g.serveChangeIcon(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeCommander: // 10120
		g.serveChangeCommander(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeNameCard: // 10122
		g.serveChangeNameCard(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeSkinBackGround: // 10123 (ChangeSkinBackGroundDIY)
		g.serveChangeSkinBackGround(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeDIYGroup: // 10113
		g.serveChangeDIYGroup(call)
		return
	case pb.CmdEnum_CmdEnum_ChangeShowDIYGroup: // 10114
		g.serveChangeShowDIYGroup(call)
		return
	case pb.CmdEnum_CmdEnum_GetPower: // 10026 S2
		g.serveGetPower(call)
		return
	case pb.CmdEnum_CmdEnum_ItemUp: // 10033 S2
		g.serveItemUp(call)
		return
	case pb.CmdEnum_CmdEnum_ItemExchange: // 10127 S2
		g.serveItemExchange(call)
		return
	case pb.CmdEnum_CmdEnum_ItemOptionalUse: // 10119 S2
		g.serveItemOptionalUse(call)
		return
	case pb.CmdEnum_CmdEnum_ExperienceTaskGetReward: // 10030 S2
		g.serveExperienceTaskGetReward(call)
		return
	case pb.CmdEnum_CmdEnum_ExperienceGetReward: // 10029 B（成功夹带 Delta，见模块注记）
		g.serveExperienceGetReward(call)
		return
	case pb.CmdEnum_CmdEnum_RedPoint: // 10110 B（ack + 已读记录，无 Delta）
		g.serveRedPoint(call)
		return
	case pb.CmdEnum_CmdEnum_GetCdkReward: // 10124 B（fail-closed，无 Delta）
		g.serveGetCdkReward(call)
		return
	case pb.CmdEnum_CmdEnum_SetPlayerAge: // 10126（t111/F3：真实发送点 RequestCenter.SetAge；
		g.serveSetPlayerAge(call)
		return
	case pb.CmdEnum_CmdEnum_DrawCard: // 7002 S2（t29/BUG-T13-01：单抽 type=1 / 十连 type=2 真机走 HTTP；TCP 同源见 tcp_server.go:2183）
		g.serveDrawCard(call)
		return

	case pb.CmdEnum_CmdEnum_HangarExpansion: // 4007 战姬机库扩容（真机走 HTTP；TCP 同源 tcp_server.go:1984）
		g.serveHangarExpansion(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlSale: // 4016 战姬出售/分解（真机走 HTTP；TCP 同源 tcp_server.go:1998）
		g.serveArmorGirlSale(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlChangeFashion: // 4026 战姬换时装（真机走 HTTP；TCP 同源 tcp_server.go:2015）
		g.serveArmorGirlChangeFashion(call)
		return

	case pb.CmdEnum_CmdEnum_MarkEquip: // 4042 装备星标（真机走 HTTP；TCP 同源 tcp_server.go:2080）
		g.serveMarkEquip(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlWeaponLevelUp: // 4044 专武解锁/升级（真机走 HTTP；TCP 同源 tcp_server.go:2034）
		g.serveArmorGirlWeaponLevelUp(call)
		return

	case pb.CmdEnum_CmdEnum_ArmorGirlWeaponLevelUnlockUp: // 4045 专武段位突破（真机走 HTTP；TCP 同源 tcp_server.go:2057）
		g.serveArmorGirlWeaponLevelUnlockUp(call)
		return

	case pb.CmdEnum_CmdEnum_EquipCasting: // 4046 装备熔铸（真机走 HTTP；TCP 同源 tcp_server.go:2094）
		g.serveEquipCasting(call)
		return

	case pb.CmdEnum_CmdEnum_SuperCatBallDecompose: // 4059 超级猫球分解（真机走 HTTP；TCP 同源 tcp_server.go:2957）
		g.serveSuperCatBallDecompose(call)
		return

	case pb.CmdEnum_CmdEnum_SuperCatBallLock: // 4060 超级猫球锁定（真机走 HTTP；TCP 同源 tcp_server.go:2970）
		g.serveSuperCatBallLock(call)
		return

	case pb.CmdEnum_CmdEnum_SuperCatBallHangarExpansion: // 4062 猫球机库扩容（真机走 HTTP；TCP 同源 tcp_server.go:2983）
		g.serveSuperCatBallHangarExpansion(call)
		return

	case pb.CmdEnum_CmdEnum_SetSupportAuto: // 6031 助战自动设置（真机走 HTTP；TCP 同源 tcp_server.go:2654）
		g.serveSetSupportAuto(call)
		return

	case pb.Cmd_Refresh: // 50015 无状态回显（客户端 HTTP/socket 双发，见 t84 S1 最小面；TCP 同源 tcp_server.go:1748）
		g.serveRefresh(call)
		return

	case pb.CmdEnum_CmdEnum_ALLPoolInfo: // 7001 全量卡池快照（真机走 HTTP；TCP 同源 tcp_server.go:3810）
		g.serveALLPoolInfo(call)
		return

	case pb.CmdEnum_CmdEnum_CardGetReward: // 7003 积分兑换（真机走 HTTP；TCP 同源 tcp_server.go:3840）
		g.serveCardGetReward(call)
		return

	case pb.CmdEnum_CmdEnum_GetHistoryRecord: // 7005 抽卡历史分页（真机走 HTTP；TCP 同源 tcp_server.go:3853）
		g.serveGetHistoryRecord(call)
		return

	case pb.CmdEnum_CmdEnum_DrawCardNew: // 7007 特殊池真抽卡（真机走 HTTP；TCP 同源 tcp_server.go:3866）
		g.serveDrawCardNew(call)
		return

	case pb.CmdEnum_CmdEnum_SelectResult: // 7008 抽后选择确认（真机走 HTTP；TCP 同源 tcp_server.go:3885）
		g.serveSelectResult(call)
		return

	case pb.CmdEnum_CmdEnum_BuyCard: // 7009 JP 兑换角色（真机走 HTTP；TCP 同源 tcp_server.go:3905）
		g.serveBuyCard(call)
		return

	case pb.CmdEnum_CmdEnum_CardCurrencyTransformClear: // 7011 JP 币转换清除（真机走 HTTP；TCP 同源 tcp_server.go:3917）
		g.serveCardCurrencyTransformClear(call)
		return

	default:
		log.Printf("[WARN][HTTP] Unhandled msgId=%d uid=%d remote=%s", req.MsgID, reqUID, remoteIP)
		g.sendError(w, 9998)
		return
	}
}

// finish 写出本次请求的响应：initial pushes + 主回包 + trailing pushes，
// 并在 10002 成功后登记「该 uid 已服务」。
//
// 切分前这段代码是 handleAppInterface 中 switch 之后的收尾代码块：207 个 case
// 里 206 个都是设置 mainMsgBody / 追加 push 后跳出 switch 落到这里，只有
// KickPlayer(9000) 在 case 体内直接 return。切分后每个 serve 方法末尾以
// g.finish(call) 收束，与切分前「跳出 switch 后执行收尾」逐行等价。
func (g *HTTPGateway) finish(call *httpCall) {
	g.appendGMOperationsPush(call)
	fpDelivery := g.appendGMFleetPlanPush(call)
	g.appendGMRewardsPush(call)
	g.appendFunctionOpenPush(call)
	g.appendTrainingProgress(call)
	g.appendTaskProgressPush(call)
	g.appendGuildTaskProgressPush(call)

	// 3. Encode response: Initial Pushes + Primary Main Response + Trailing Pushes
	totalLen, initialLen, trailingLen, hasInitial, hasTrailing := httpResponseSizes(call.mainMsgBody, call.initialPushes, call.trailingPushes)
	bp, encBuf := acquireWriteBuf(totalLen)
	defer releaseWriteBuf(bp)
	respBytes, err := appendHTTPResponseWithInitial(encBuf, call.mainMsgID, call.mainMsgBody, call.initialPushes, call.trailingPushes, initialLen, trailingLen, hasInitial, hasTrailing)
	if err != nil {
		log.Printf("[ERROR][HTTP] Failed to encode response uid=%d msgId=%d err=%v", call.uid, call.mainMsgID, err)
		http.Error(call.w, "Failed to encode response", http.StatusInternalServerError)
		return
	}

	call.w.Header().Set("Content-Type", "application/octet-stream")
	call.w.WriteHeader(http.StatusOK)
	if _, werr := call.w.Write(respBytes); werr != nil {
		log.Printf("[ERROR][HTTP] Failed to write response uid=%d msgId=%d err=%v", call.uid, call.mainMsgID, werr)
		return
	}
	g.markGMOperationsDelivered(call)
	g.markGMFleetPlanDelivered(fpDelivery)
	g.markGMRewardsDelivered(call)

	// 10002 响应已成功写出：登记「该 uid 已服务」，此后 TCP 连接在处理完任意
	// 一条客户端消息时即可补推 19002（覆盖直接进主城、不发 EnterSection 的路径）。
	if call.getInfoServedUID != 0 {
		g.store.MarkLoginInfoServed(call.getInfoServedUID)
		g.store.ArmChatLoginPending(call.getInfoServedUID)
		log.Printf("[HTTP] PlayerLoginGetInfo served uid=%d -> 19002 PromotionInfoPush armed for TCP", call.getInfoServedUID)
	}
}

func (g *HTTPGateway) sendError(w http.ResponseWriter, errorCode int32) {
	if cw, ok := w.(*callResponseWriter); ok {
		cw.errCode = errorCode
	}
	errMsg := &pb.ErrorMsg_S2C{
		ErrorCode: proto.Int32(errorCode),
	}
	var errStack [16]byte
	errBytes, err := proto.MarshalOptions{}.MarshalAppend(errStack[:0], errMsg)
	if err != nil {
		log.Printf("[HTTP] marshal ErrorMsg_S2C(code=%d) failed: %v; using protowire fallback", errorCode, err)
		errBytes = protowire.AppendTag(errStack[:0], 1, protowire.VarintType)
		errBytes = protowire.AppendVarint(errBytes, uint64(errorCode))
	}
	totalLen, initialLen, trailingLen, hasInitial, hasTrailing := httpResponseSizes(errBytes, nil, nil)
	bp, encBuf := acquireWriteBuf(totalLen)
	defer releaseWriteBuf(bp)
	respBytes, _ := appendHTTPResponseWithInitial(encBuf, int32(pb.Cmd_Error), errBytes, nil, nil, initialLen, trailingLen, hasInitial, hasTrailing)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	w.Write(respBytes)
}

// resolveUID resolves the caller UID from token (primary) or account (secondary).
// P0-2: 未知 token 绝不回退到固定 uid(100001) —— 那会把新玩家请求记到老账号名下。
// 解析失败返回 (0, false)，由调用方显式回错误码并中止处理。
func (g *HTTPGateway) resolveUID(req *HTTPRequestBody) (int32, bool) {
	if uid, ok := g.peekUID(req); ok {
		return uid, true
	}
	log.Printf("[AUTH][WARN][HTTP] resolveUID failed: msgId=%d hasToken=%v account=%q -> reject (no fallback uid)", req.MsgID, req.Token != "", req.Account)
	return 0, false
}

func (g *HTTPGateway) peekUID(req *HTTPRequestBody) (int32, bool) {
	if g == nil || g.store == nil || req == nil {
		return 0, false
	}
	if req.Token != "" {
		if uid, ok := g.store.GetPlayerByToken(req.Token); ok && uid > 0 {
			gmPresenceForStore(g.store).touchHTTP(req.Token)
			return uid, true
		}
	}
	// 仅在显式开启 AGF_ALLOW_ACCOUNT_FALLBACK=1 时允许按信封 Account 兜底
	//（兼容依据：work/device_lua_all/DataManager.lua:975 注释掉 SetToken(msg.token)，
	// 创角后首轮会话仍带 tempToken + Account；及 tests/server/tests/regist_idempotent_test.go:114）。
	if allowAccountFallback() && req.Account != "" {
		if p, ok := g.store.GetPlayerByAccount(req.Account); ok && p != nil && p.UID > 0 {
			return p.UID, true
		}
		if canonical := storage.CanonicalAccountID(req.Account, req.Platform); canonical != "" && canonical != req.Account {
			if p, ok := g.store.GetPlayerByAccount(canonical); ok && p != nil && p.UID > 0 {
				return p.UID, true
			}
		}
	}
	return 0, false
}

func (g *HTTPGateway) armFunctionOpenSnapshot(call *httpCall, uid int32) {
	if g == nil || g.store == nil || call == nil || uid <= 0 || call.funcOpenUID != 0 {
		return
	}
	if p, ok := g.store.GetPlayer(uid); !ok || p == nil {
		return
	}
	call.funcOpenUID = uid
	call.trainingBefore = g.experienceHandler.WatchTraining(uid, trainingScopeForCommand(call.mainMsgID))
	call.beforeFuncIDs = handler.SnapshotFunctionOpenIDs(g.store, uid)
}

func (g *HTTPGateway) appendFunctionOpenPush(call *httpCall) {
	if g == nil || g.store == nil || call == nil || call.funcOpenUID <= 0 {
		return
	}
	if call.mainMsgID == int32(pb.Cmd_PlayerLoginGetInfo) ||
		call.mainMsgID == int32(pb.Cmd_PlayerLogin) ||
		call.mainMsgID == int32(pb.Cmd_PlayerRegist) {
		return
	}
	fpBytes, added := handler.DiffFunctionOpenPush(call.beforeFuncIDs, g.store, call.funcOpenUID)
	if len(fpBytes) == 0 || len(added) == 0 {
		return
	}
	if call.trailingPushes == nil {
		call.trailingPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
	}
	call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_FunctionPush)),
		BodyBytes: fpBytes,
	})
	log.Printf("[HTTP] Pushed 10023 FunctionPush uid=%d msgId=%d added=%v", call.funcOpenUID, call.mainMsgID, added)
}

func pendingTaskPush(h *handler.TaskHandler, uid int32) ([]byte, []int32) {
	partial, newly := h.PendingTaskProgress(uid)
	if len(newly) == 0 {
		return partial, nil
	}
	body, extra := h.BuildTaskListPushWithNewly(uid)
	return body, mergeUniqueTaskIDs(newly, extra)
}

func (g *HTTPGateway) appendTaskProgressPush(call *httpCall) {
	if g == nil || g.store == nil || g.taskHandler == nil || call == nil || call.funcOpenUID <= 0 {
		return
	}
	if call.mainMsgID == int32(pb.Cmd_PlayerLoginGetInfo) ||
		call.mainMsgID == int32(pb.Cmd_PlayerLogin) ||
		call.mainMsgID == int32(pb.Cmd_PlayerRegist) ||
		call.mainMsgID == int32(pb.CmdEnum_CmdEnum_GetTaskReward) {
		return
	}
	tlBytes, newly := pendingTaskPush(g.taskHandler, call.funcOpenUID)
	if len(tlBytes) == 0 && len(newly) == 0 {
		return
	}
	if call.trailingPushes == nil {
		call.trailingPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
	}
	if len(tlBytes) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_TaskListPush)),
			BodyBytes: tlBytes,
		})
	}
	if push8006 := pb.MarshalFinishTaskPush(newly); len(push8006) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_FinishTaskPush)),
			BodyBytes: push8006,
		})
	}
	log.Printf("[HTTP] TaskPush uid=%d msgId=%d newly=%v", call.funcOpenUID, call.mainMsgID, newly)
}

// appendGuildTaskProgressPush 在公会周常任务进度/状态变化时追加 17028 → 17035 尾推（W4-3）。
// 严格先推 17028 更新 m_guildTaskInfo，再推 17035 触发 UIMainCtrl.RefreshGuildRedPoint。
func (g *HTTPGateway) appendGuildTaskProgressPush(call *httpCall) {
	if g == nil || g.store == nil || g.mGuildHandler == nil || call == nil {
		return
	}
	uid := call.funcOpenUID
	if uid <= 0 {
		uid = call.uid
	}
	if uid <= 0 {
		return
	}
	changed := g.store.ConsumeChangedGuildTasks(uid)
	if len(changed) == 0 {
		return
	}
	push17028 := g.mGuildHandler.BuildGuildTaskPush(changed)
	if len(push17028) == 0 {
		return
	}
	if call.trailingPushes == nil {
		call.trailingPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
	}
	if len(call.trailingPushes.PushBodys) > 0 {
		dst := call.trailingPushes.PushBodys[:0]
		for _, pbItem := range call.trailingPushes.PushBodys {
			if pbItem != nil && pbItem.GetHeader() == int32(pb.Cmd_GuildRedPointPush) {
				continue
			}
			dst = append(dst, pbItem)
		}
		call.trailingPushes.PushBodys = dst
	}
	call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_GuildTaskPush)),
		BodyBytes: push17028,
	})
	if push17035 := g.mGuildHandler.BuildGuildRedPointPush(uid); len(push17035) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.Cmd_GuildRedPointPush)),
			BodyBytes: push17035,
		})
	}
}

func mergeUniqueTaskIDs(base, extra []int32) []int32 {
	if len(extra) == 0 {
		return base
	}
	seen := make(map[int32]struct{}, len(base)+len(extra))
	out := make([]int32, 0, len(base)+len(extra))
	for _, id := range base {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	for _, id := range extra {
		if _, ok := seen[id]; !ok {
			seen[id] = struct{}{}
			out = append(out, id)
		}
	}
	return out
}

// snapshotPlayerDelta 抓取当前快照；uid 无效或商店 store 为空时返回零值。
