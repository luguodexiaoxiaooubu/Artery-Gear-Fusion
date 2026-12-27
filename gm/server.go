package gm

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"net/url"
	goruntime "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"server/config"
	"server/logging"
	"server/storage"
)

const (
	defaultListenAddress          = "127.0.0.1:40090"
	defaultGMInflightDrainTimeout = 1500 * time.Millisecond
)

var gmListenFn = net.Listen

//go:embed web/*
var webFiles embed.FS

// WebFS returns the embedded GM web assets rooted at the web/ directory.
func WebFS() fs.FS {
	sub, err := fs.Sub(webFiles, "web")
	if err != nil {
		return webFiles
	}
	return sub
}

type Options struct {
	ListenAddr                   string
	AllowLAN                     bool
	LoopbackNoAuth               bool
	AllowPortFallback            *bool
	Token                        string
	CredentialPath               string
	BackupDir                    string
	AuditPath                    string
	IconDir                      string
	OnlineCount                  func() int
	ActiveBattleCount            func() int
	RuntimeStats                 func() RuntimeStatsSnapshot
	ServerEndpoints              func() RuntimeEndpoints
	OnlinePlayers                func() []OnlinePlayerSession
	KickPlayer                   func(uid int32, reason string) bool
	ListCategoryLogs             func() []CategoryLogEntry
	ReadCategoryLogTail          func(category string, maxLines int, keyword string) ([]string, error)
	ListUserLogs                 func() []UserLogEntry
	ReadUserLogTail              func(uid int32, maxLines int, keyword string) ([]string, error)
	ListBroadcastMailCampaigns   func() []BroadcastMailCampaignView
	RevokeBroadcastMailCampaign  func(campaignID string) error
	SendBroadcastMail            func(params BroadcastMailSendParams, beforeCommit func() (string, error)) (BroadcastMailSendOutcome, bool, error)
	NotifyRewards                func(context.Context, int32) DeliveryResult
	NotifyMail                   func(context.Context, int32)
	NotifyMailResult             func(context.Context, int32) DeliveryResult
	NotifyOperations             func(context.Context) DeliveryResult
	NotifyFleetPlan              func(context.Context) DeliveryResult
	GetLoginAllowlist            func() LoginAllowlistSnapshot
	UpdateLoginAllowlistSettings func(req LoginAllowlistSettingsRequest) (LoginAllowlistSnapshot, error)
	UpsertLoginAllowlistAccount  func(req LoginAllowlistAccountRequest) (LoginAllowlistSnapshot, error)
	DeleteLoginAllowlistAccount  func(account string, clearBindings bool) (LoginAllowlistSnapshot, error)
	ClearLoginAllowlistDevices   func(account, deviceID string) (LoginAllowlistSnapshot, error)
}

// DeliverySession describes one authenticated TCP session considered by a GM
// notification. Sent only means a complete frame reached the socket write path.
type DeliverySession struct {
	ServerType int32   `json:"serverType"`
	State      string  `json:"state"`
	FramesSent int     `json:"framesSent"`
	Protocols  []int32 `json:"protocols,omitempty"`
}

// DeliveryResult separates notification transport from authoritative storage.
// ClientApplied is deliberately not inferred from a successful socket write.
type DeliveryResult struct {
	State         string            `json:"state"`
	Scheduled     int               `json:"scheduled"`
	Sent          int               `json:"sent"`
	Pending       int               `json:"pending"`
	Failed        int               `json:"failed"`
	Skipped       int               `json:"skipped"`
	FramesSent    int               `json:"framesSent"`
	Protocols     []int32           `json:"protocols,omitempty"`
	ClientApplied string            `json:"clientApplied"`
	Sessions      []DeliverySession `json:"sessions,omitempty"`
}

type Server struct {
	store   *storage.Store
	cfg     *config.ConfigManager
	options Options
	ops     *operationsState

	auth                  *sessionStore
	loginLimiter          *loginRateLimiter
	passwords             *passwordStore
	icons                 *iconRegistry
	mux                   *http.ServeMux
	handler               http.Handler
	http                  *http.Server
	listener              net.Listener
	enforceLoopbackRemote atomic.Bool
	inflightMu            sync.RWMutex
	stopping              bool
	inflightWG            sync.WaitGroup
	mu                    sync.Mutex
	operationMu           sync.Mutex
}

func NewServer(store *storage.Store, cfg *config.ConfigManager, opts Options) (*Server, error) {
	if opts.CredentialPath == "" && strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("GM token is required")
	}
	if opts.BackupDir == "" {
		opts.BackupDir = "data/gm/backups"
	}
	if opts.AuditPath == "" {
		opts.AuditPath = "data/gm/audit.jsonl"
	}
	if opts.OnlineCount == nil {
		opts.OnlineCount = func() int { return 0 }
	}
	if opts.ActiveBattleCount == nil {
		opts.ActiveBattleCount = func() int { return 0 }
	}

	var passwords *passwordStore
	if opts.CredentialPath != "" {
		var err error
		passwords, err = newPasswordStore(opts.CredentialPath)
		if err != nil {
			return nil, fmt.Errorf("initialize GM password store: %w", err)
		}
	}

	auth := newSessionStore()
	if passwords == nil {
		auth.tokenDigest = tokenDigest(opts.Token)
	}

	s := &Server{
		store:        store,
		cfg:          cfg,
		options:      opts,
		ops:          newOperationsState(),
		auth:         auth,
		loginLimiter: newLoginRateLimiter(),
		passwords:    passwords,
		icons:        loadIconRegistry(opts.IconDir),
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/session", s.handleSession)
	mux.HandleFunc("/api/setup", s.handleSetup)
	mux.HandleFunc("/", s.handleStatic)
	mux.HandleFunc("/styles.css", s.handleStatic)
	mux.HandleFunc("/app.js", s.handleStatic)
	mux.HandleFunc("/fonts/Saira-var.woff2", s.handleStatic)
	s.registerIcons(mux)
	s.registerPlayers(mux)
	s.registerOnlinePlayers(mux)
	s.registerMailCampaigns(mux)
	s.registerLogsAndAudit(mux)
	s.registerSaveTransfer(mux)
	s.registerEquip(mux)
	s.registerOperations(mux)
	s.registerRuntimeMetrics(mux)
	s.registerAllowlist(mux)
	s.mux = mux
	s.handler = s.protect(mux)
	return s, nil
}

func (s *Server) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener != nil {
		return errors.New("GM server already started")
	}

	addr := strings.TrimSpace(s.options.ListenAddr)
	if addr == "" {
		addr = defaultListenAddress
	}
	allowAltPorts := true
	allowEphemeral := goruntime.GOOS == "android"
	if s.options.AllowPortFallback != nil {
		allowAltPorts = *s.options.AllowPortFallback
		allowEphemeral = *s.options.AllowPortFallback
	}
	listener, fellBack, firstErr, err := listenGMWithPolicy(addr, s.options.AllowLAN, allowAltPorts, allowEphemeral)
	if err != nil {
		return fmt.Errorf("GM listen %s: %w", addr, err)
	}
	if fellBack {
		log.Printf("[GM] listen %s fallback (%v) -> active %s", addr, firstErr, listener.Addr().String())
	}

	server := &http.Server{
		Handler:           s.handler,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	s.enforceLoopbackRemote.Store(!s.options.AllowLAN && isWildcardListenAddr(listener.Addr()))
	s.inflightMu.Lock()
	s.stopping = false
	s.inflightMu.Unlock()
	s.listener = listener
	s.http = server
	if s.options.AllowLAN && server.TLSConfig == nil && !isGMCookieSecureEnabled() {
		log.Printf("[GM][SECURITY][WARN] GM server listening on %s with AllowLAN enabled over plaintext HTTP; "+
			"credentials and session cookies are unprotected on the LAN (terminate TLS via reverse proxy and set AGF_GM_COOKIE_SECURE=1)",
			listener.Addr().String())
	}

	go func() {
		err := server.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("[GM] HTTP server error: %v", err)
		}
	}()
	return nil
}

// ListenAddr returns the actual bound address of the GM server, or empty if not started.
func (s *Server) ListenAddr() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.listener == nil {
		return ""
	}
	return s.listener.Addr().String()
}

type gmListenAttempt struct {
	network    string
	address    string
	isFallback bool
}

func listenGM(addr string, allowLAN bool) (ln net.Listener, fellBack bool, firstErr error, err error) {
	return listenGMWithPolicy(addr, allowLAN, true, goruntime.GOOS == "android")
}

func listenGMWithPolicy(addr string, allowLAN, allowAltPorts, allowEphemeral bool) (ln net.Listener, fellBack bool, firstErr error, err error) {
	host, port, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		ln, err = gmListenFn("tcp", addr)
		return ln, false, nil, err
	}

	isWildcard := host == "" || host == "0.0.0.0" || host == "::"
	isLoopbackCfg := host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")

	var attempts []gmListenAttempt
	seen := make(map[string]struct{})
	addAttempt := func(network, address string, isFallback bool) {
		key := network + "|" + address
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		attempts = append(attempts, gmListenAttempt{
			network:    network,
			address:    address,
			isFallback: isFallback,
		})
	}

	candidatePorts := []string{port}
	if port != "0" && allowAltPorts {
		for _, p := range []string{"40091", "40092", "40190"} {
			if p != port {
				candidatePorts = append(candidatePorts, p)
			}
		}
		if allowEphemeral {
			candidatePorts = append(candidatePorts, "0")
		}
	}

	if isWildcard {
		if allowLAN {
			addAttempt("tcp", ":"+port, false)
			addAttempt("tcp4", "0.0.0.0:"+port, false)
		} else {
			addAttempt("tcp", addr, false)
			addAttempt("tcp4", addr, false)
		}
		addAttempt("tcp4", "127.0.0.1:"+port, true)
		addAttempt("tcp", "127.0.0.1:"+port, true)
		addAttempt("tcp6", "[::1]:"+port, true)
		for _, p := range candidatePorts[1:] {
			if allowLAN {
				addAttempt("tcp", ":"+p, true)
				addAttempt("tcp4", "0.0.0.0:"+p, true)
			}
			addAttempt("tcp4", "127.0.0.1:"+p, true)
			addAttempt("tcp6", "[::1]:"+p, true)
			addAttempt("tcp", ":"+p, true)
		}
	} else if isLoopbackCfg {
		if host == "::1" {
			addAttempt("tcp", addr, false)
			addAttempt("tcp6", addr, false)
			addAttempt("tcp4", "127.0.0.1:"+port, true)
			addAttempt("tcp", ":"+port, true)
		} else {
			addAttempt("tcp", addr, false)
			addAttempt("tcp4", addr, false)
			addAttempt("tcp6", "[::1]:"+port, true)
			addAttempt("tcp", ":"+port, true)
		}
		for _, p := range candidatePorts[1:] {
			addAttempt("tcp", "127.0.0.1:"+p, true)
			addAttempt("tcp6", "[::1]:"+p, true)
			addAttempt("tcp", ":"+p, true)
		}
	} else {
		addAttempt("tcp", addr, false)
		addAttempt("tcp4", addr, false)
	}

	var attemptErrs []string
	for _, att := range attempts {
		ln, err = gmListenFn(att.network, att.address)
		if err == nil {
			return ln, att.isFallback, firstErr, nil
		}
		if firstErr == nil {
			firstErr = err
		}
		attemptErrs = append(attemptErrs, fmt.Sprintf("%s/%s: %v", att.network, att.address, err))
	}
	return nil, false, firstErr, fmt.Errorf("%w [attempts: %s]", firstErr, strings.Join(attemptErrs, "; "))
}

func isWildcardListenAddr(addr net.Addr) bool {
	if addr == nil {
		return false
	}
	tcpAddr, ok := addr.(*net.TCPAddr)
	if !ok || tcpAddr.IP == nil {
		return false
	}
	return tcpAddr.IP.IsUnspecified()
}

func isLoopbackRemoteAddr(remoteAddr string) bool {
	host := strings.TrimSpace(remoteAddr)
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	} else {
		host = strings.Trim(host, "[]")
	}
	if zoneHost, _, hasZone := strings.Cut(host, "%"); hasZone {
		host = zoneHost
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (s *Server) Stop(ctx context.Context) error {
	s.mu.Lock()
	server := s.http
	s.http = nil
	s.listener = nil
	s.enforceLoopbackRemote.Store(false)
	s.mu.Unlock()

	s.auth.deleteAll()
	if s.ops != nil && s.ops.events != nil {
		s.ops.events.Close()
	}
	var shutdownErr error
	if server != nil {
		if err := server.Shutdown(ctx); err != nil {
			shutdownErr = errors.Join(err, server.Close())
		}
	}
	s.inflightMu.Lock()
	s.stopping = true
	s.inflightMu.Unlock()
	if !s.waitInflight(defaultGMInflightDrainTimeout) {
		shutdownErr = errors.Join(shutdownErr, errors.New("GM server timed out waiting for in-flight requests"))
	}
	if s.icons != nil {
		_ = s.icons.Close()
	}
	return shutdownErr
}

func (s *Server) waitInflight(timeout time.Duration) bool {
	if timeout <= 0 {
		timeout = defaultGMInflightDrainTimeout
	}
	done := make(chan struct{})
	go func() {
		s.inflightWG.Wait()
		close(done)
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}

func (s *Server) Handler() http.Handler {
	return s.handler
}

// LocalDesktopHandler serves GM API and icon endpoints directly in-process for the
// native desktop application without requiring password login or opening a TCP port.
// External/browser HTTP traffic continues to go through s.Handler() (s.protect).
func (s *Server) LocalDesktopHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.inflightMu.RLock()
		if s.stopping {
			s.inflightMu.RUnlock()
			writeError(w, http.StatusServiceUnavailable, "GM server is shutting down")
			return
		}
		s.inflightWG.Add(1)
		s.inflightMu.RUnlock()
		defer s.inflightWG.Done()

		if r.URL.Path == "/api/session" {
			w.Header().Set("X-AGF-Version", logging.VersionSummary())
			switch r.Method {
			case http.MethodGet, http.MethodPost:
				writeJSON(w, http.StatusOK, struct {
					Authenticated  bool   `json:"authenticated"`
					SetupRequired  bool   `json:"setupRequired"`
					BuildVersion   string `json:"buildVersion"`
					BuildCommit    string `json:"buildCommit"`
					VersionSummary string `json:"versionSummary"`
				}{
					Authenticated:  true,
					SetupRequired:  false,
					BuildVersion:   logging.BuildVersion,
					BuildCommit:    logging.BuildCommit,
					VersionSummary: logging.VersionSummary(),
				})
				return
			case http.MethodDelete:
				writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
				return
			}
		}
		s.mux.ServeHTTP(w, r)
	})
}

// isLoopbackNoAuthRequest reports whether r is eligible for passwordless local access.
// It is strictly restricted to servers that explicitly opt into LoopbackNoAuth with
// AllowLAN disabled, and where both Host and the TCP peer RemoteAddr are loopback.
func (s *Server) isLoopbackNoAuthRequest(r *http.Request) bool {
	if s == nil || !s.options.LoopbackNoAuth || s.options.AllowLAN || r == nil {
		return false
	}
	return isLoopbackHost(r.Host) && isLoopbackRemoteAddr(r.RemoteAddr)
}

func (s *Server) protect(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.inflightMu.RLock()
		if s.stopping {
			s.inflightMu.RUnlock()
			setSecurityHeaders(w)
			writeError(w, http.StatusServiceUnavailable, "GM server is shutting down")
			return
		}
		s.inflightWG.Add(1)
		s.inflightMu.RUnlock()
		defer s.inflightWG.Done()
		setSecurityHeaders(w)
		if s.enforceLoopbackRemote.Load() && !isLoopbackRemoteAddr(r.RemoteAddr) {
			writeError(w, http.StatusForbidden, "forbidden remote address")
			return
		}
		if !s.isAllowedHost(r.Host) {
			writeError(w, http.StatusForbidden, "forbidden host")
			return
		}
		if isStateChangingMethod(r.Method) && !sameOriginMutation(r) {
			writeError(w, http.StatusForbidden, "origin validation failed")
			return
		}
		loopbackNoAuth := s.isLoopbackNoAuthRequest(r)
		if isAPIRequest(r.URL.Path) && !isAuthenticationEndpoint(r.URL.Path) && !loopbackNoAuth && !s.hasSession(r) {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if loopbackNoAuth && isAPIRequest(r.URL.Path) && r.URL.Path != "/api/session" && !s.hasSession(r) {
			// Keep a live session cookie in Android WebView CookieManager even after
			// server restarts or 30m idle so native save export (GmSaveFiles.kt) works.
			_ = s.createSessionCookie(w, r)
		}
		next.ServeHTTP(w, r)
	})
}

func isAuthenticationEndpoint(path string) bool {
	return path == "/api/session" || path == "/api/setup"
}

func (s *Server) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		methodNotAllowed(w, "GET, HEAD")
		return
	}

	name := ""
	switch r.URL.Path {
	case "/":
		name = "web/index.html"
	case "/styles.css":
		name = "web/styles.css"
	case "/app.js":
		name = "web/app.js"
	case "/fonts/Saira-var.woff2":
		name = "web/fonts/Saira-var.woff2"
	default:
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	data, err := fs.ReadFile(webFiles, name)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	switch name {
	case "web/styles.css":
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	case "web/app.js":
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	case "web/fonts/Saira-var.woff2":
		w.Header().Set("Content-Type", "font/woff2")
	default:
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
	}
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func setSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Cache-Control", "no-store, no-cache, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; base-uri 'none'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; img-src 'self' data:; object-src 'none'; script-src 'self'; style-src 'self'")
	w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Permissions-Policy", "camera=(), geolocation=(), microphone=()")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
}

func isStateChangingMethod(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	default:
		return true
	}
}

func sameOriginMutation(r *http.Request) bool {
	requestHeaders := r.Header.Values("X-GM-Request")
	if len(requestHeaders) != 1 || strings.TrimSpace(requestHeaders[0]) != "1" {
		return false
	}

	originHeaders := r.Header.Values("Origin")
	if len(originHeaders) != 1 {
		return false
	}
	origin, err := url.Parse(originHeaders[0])
	if err != nil || !origin.IsAbs() || origin.User != nil || origin.Host == "" ||
		origin.Path != "" || origin.RawQuery != "" || origin.Fragment != "" {
		return false
	}

	scheme := "http"
	if r.TLS != nil || isForwardedHTTPS(r) {
		scheme = "https"
	}
	if !strings.EqualFold(origin.Scheme, scheme) {
		return false
	}
	return canonicalHostPort(origin.Host) == canonicalHostPort(r.Host)
}

func (s *Server) isAllowedHost(hostPort string) bool {
	if isLoopbackHost(hostPort) {
		return true
	}
	if !s.options.AllowLAN {
		return false
	}
	ip := net.ParseIP(canonicalHost(hostPort))
	if ip == nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || isCGNATIPv4(ip)
}

func isCGNATIPv4(ip net.IP) bool {
	v4 := ip.To4()
	if v4 == nil {
		return false
	}
	return v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127
}

func isLoopbackHost(hostPort string) bool {
	host := canonicalHost(hostPort)
	return host == "127.0.0.1" || host == "::1" || strings.EqualFold(host, "localhost")
}

func canonicalHostPort(hostPort string) string {
	host := canonicalHost(hostPort)
	port := hostPort
	if parsedHost, parsedPort, err := net.SplitHostPort(hostPort); err == nil {
		host = strings.Trim(parsedHost, "[]")
		port = parsedPort
	} else if strings.HasPrefix(hostPort, "[") && strings.HasSuffix(hostPort, "]") {
		host = strings.Trim(hostPort, "[]")
		port = ""
	} else if strings.Count(hostPort, ":") > 1 {
		host = strings.Trim(hostPort, "[]")
		port = ""
	}
	return strings.ToLower(host) + "|" + port
}

func canonicalHost(hostPort string) string {
	host := hostPort
	if parsedHost, _, err := net.SplitHostPort(hostPort); err == nil {
		host = parsedHost
	} else if strings.HasPrefix(hostPort, "[") && strings.HasSuffix(hostPort, "]") {
		host = strings.Trim(hostPort, "[]")
	} else if strings.Count(hostPort, ":") == 1 {
		host, _, _ = strings.Cut(hostPort, ":")
	}
	return strings.Trim(host, "[]")
}
