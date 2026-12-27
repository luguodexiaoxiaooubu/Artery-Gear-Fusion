package gm

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"os"
	"server/logging"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	sessionCookieName   = "agf_gm_session"
	maxJSONBodyBytes    = 4 << 10
	sessionTTL          = 30 * time.Minute
	defaultMaxSessions  = 256
	loginRateWindow     = time.Minute
	loginMaxFailures    = 10
	loginLimiterMaxKeys = 1024
)

var (
	errJSONBodyTooLarge = errors.New("request body too large")
	errInvalidJSON      = errors.New("invalid JSON")
)

type sessionStore struct {
	mu          sync.Mutex
	ttl         time.Duration
	maxSessions int
	now         func() time.Time
	tokenDigest [sha256.Size]byte
	sessions    map[[sha256.Size]byte]time.Time
}

func newSessionStore() *sessionStore {
	return &sessionStore{
		ttl:         sessionTTL,
		maxSessions: defaultMaxSessions,
		now:         time.Now,
		sessions:    make(map[[sha256.Size]byte]time.Time),
	}
}

func (s *sessionStore) nowTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

type loginRateBucket struct {
	windowStart time.Time
	failures    int
}

type loginRateLimiter struct {
	mu       sync.Mutex
	window   time.Duration
	maxFails int
	maxKeys  int
	buckets  map[string]*loginRateBucket
}

func newLoginRateLimiter() *loginRateLimiter {
	return &loginRateLimiter{
		window:   loginRateWindow,
		maxFails: loginMaxFailures,
		maxKeys:  loginLimiterMaxKeys,
		buckets:  make(map[string]*loginRateBucket),
	}
}

func (l *loginRateLimiter) check(ip string, now time.Time) (bool, time.Duration) {
	if l == nil {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[ip]
	if b == nil {
		return true, 0
	}
	if !now.Before(b.windowStart.Add(l.window)) {
		delete(l.buckets, ip)
		return true, 0
	}
	if b.failures >= l.maxFails {
		rem := b.windowStart.Add(l.window).Sub(now)
		if rem < time.Second {
			rem = time.Second
		}
		return false, rem
	}
	return true, 0
}

func (l *loginRateLimiter) recordFailure(ip string, now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.buckets[ip]
	if b != nil && !now.Before(b.windowStart.Add(l.window)) {
		delete(l.buckets, ip)
		b = nil
	}
	if b == nil {
		maxKeys := l.maxKeys
		if maxKeys <= 0 {
			maxKeys = loginLimiterMaxKeys
		}
		if len(l.buckets) >= maxKeys {
			for k, entry := range l.buckets {
				if !now.Before(entry.windowStart.Add(l.window)) {
					delete(l.buckets, k)
				}
			}
		}
		for len(l.buckets) >= maxKeys {
			var oldestKey string
			var oldestTime time.Time
			first := true
			for k, entry := range l.buckets {
				if first || entry.windowStart.Before(oldestTime) {
					oldestKey = k
					oldestTime = entry.windowStart
					first = false
				}
			}
			if first {
				break
			}
			delete(l.buckets, oldestKey)
		}
		b = &loginRateBucket{windowStart: now}
		l.buckets[ip] = b
	}
	b.failures++
}

func (l *loginRateLimiter) reset(ip string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	delete(l.buckets, ip)
	l.mu.Unlock()
}

func remoteIP(remoteAddr string) string {
	host := strings.TrimSpace(remoteAddr)
	if host == "" {
		return "unknown"
	}
	if parsedHost, _, err := net.SplitHostPort(host); err == nil {
		host = parsedHost
	} else {
		host = strings.Trim(host, "[]")
	}
	if zoneHost, _, hasZone := strings.Cut(host, "%"); hasZone {
		host = zoneHost
	}
	if ip := net.ParseIP(host); ip != nil {
		return ip.String()
	}
	if host == "" {
		return "unknown"
	}
	return host
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(data, '\n'))
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(v); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errJSONBodyTooLarge
		}
		return fmt.Errorf("%w: %v", errInvalidJSON, err)
	}

	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			return errJSONBodyTooLarge
		}
		return errInvalidJSON
	}
	return nil
}

func tokenDigest(token string) [sha256.Size]byte {
	return sha256.Sum256([]byte(token))
}

func (s *Server) writeLoopbackNoAuthSession(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-AGF-Version", logging.VersionSummary())
	if !s.hasSession(r) {
		_ = s.createSessionCookie(w, r)
	}
	if s.passwords == nil {
		writeJSON(w, http.StatusOK, map[string]bool{
			"authenticated": true,
			"passwordless":  true,
		})
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Authenticated  bool   `json:"authenticated"`
		SetupRequired  bool   `json:"setupRequired"`
		Passwordless   bool   `json:"passwordless,omitempty"`
		BuildVersion   string `json:"buildVersion"`
		BuildCommit    string `json:"buildCommit"`
		VersionSummary string `json:"versionSummary"`
	}{
		Authenticated:  true,
		SetupRequired:  false,
		Passwordless:   true,
		BuildVersion:   logging.BuildVersion,
		BuildCommit:    logging.BuildCommit,
		VersionSummary: logging.VersionSummary(),
	})
}

func (s *Server) handleSession(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if s.isLoopbackNoAuthRequest(r) {
			s.writeLoopbackNoAuthSession(w, r)
			return
		}
		authenticated := s.hasSession(r)
		w.Header().Set("X-AGF-Version", logging.VersionSummary())
		if s.passwords == nil {
			writeJSON(w, http.StatusOK, map[string]bool{"authenticated": authenticated})
			return
		}
		writeJSON(w, http.StatusOK, struct {
			Authenticated  bool   `json:"authenticated"`
			SetupRequired  bool   `json:"setupRequired"`
			Passwordless   bool   `json:"passwordless,omitempty"`
			BuildVersion   string `json:"buildVersion"`
			BuildCommit    string `json:"buildCommit"`
			VersionSummary string `json:"versionSummary"`
		}{
			Authenticated:  authenticated,
			SetupRequired:  s.passwords.needsSetup(),
			BuildVersion:   logging.BuildVersion,
			BuildCommit:    logging.BuildCommit,
			VersionSummary: logging.VersionSummary(),
		})
	case http.MethodPost:
		if s.isLoopbackNoAuthRequest(r) {
			s.writeLoopbackNoAuthSession(w, r)
			return
		}
		s.login(w, r)
	case http.MethodDelete:
		s.logout(w, r)
	default:
		methodNotAllowed(w, "GET, POST, DELETE")
	}
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if s.passwords == nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if !s.passwords.needsSetup() {
		writeError(w, http.StatusConflict, "password already set")
		return
	}

	var request struct {
		Password        string `json:"password"`
		ConfirmPassword string `json:"confirmPassword"`
	}
	if err := readJSON(w, r, &request); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if request.Password != request.ConfirmPassword {
		writeError(w, http.StatusBadRequest, "password confirmation does not match")
		return
	}
	if err := s.passwords.setup(request.Password); err != nil {
		switch {
		case errors.Is(err, errInvalidPassword):
			writeError(w, http.StatusBadRequest, "invalid password")
		case errors.Is(err, errPasswordAlreadySet):
			writeError(w, http.StatusConflict, "password already set")
		default:
			writeError(w, http.StatusInternalServerError, "internal server error")
		}
		return
	}
	if !s.createSessionCookie(w, r) {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Authenticated bool `json:"authenticated"`
		SetupRequired bool `json:"setupRequired"`
	}{
		Authenticated: true,
		SetupRequired: false,
	})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	ip := remoteIP(r.RemoteAddr)
	if allowed, retryAfter := s.loginLimiter.check(ip, s.auth.nowTime()); !allowed {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		writeError(w, http.StatusTooManyRequests, "too many login attempts")
		return
	}

	var request struct {
		Token string `json:"token"`
	}
	if err := readJSON(w, r, &request); err != nil {
		writeReadJSONError(w, err)
		return
	}

	authenticated := false
	if s.passwords != nil {
		if s.passwords.needsSetup() {
			writeError(w, http.StatusConflict, "password setup required")
			return
		}
		var busy bool
		authenticated, busy = s.passwords.verify(request.Token)
		if busy {
			w.Header().Set("Retry-After", "1")
			writeError(w, http.StatusTooManyRequests, "authentication service busy")
			return
		}
	} else {
		candidate := tokenDigest(request.Token)
		authenticated = subtle.ConstantTimeCompare(candidate[:], s.auth.tokenDigest[:]) == 1
	}
	if !authenticated {
		s.loginLimiter.recordFailure(ip, s.auth.nowTime())
		writeError(w, http.StatusUnauthorized, "authentication failed")
		return
	}
	s.loginLimiter.reset(ip)

	if !s.createSessionCookie(w, r) {
		writeError(w, http.StatusInternalServerError, "internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": true})
}

func isTruthyEnvValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func isGMCookieSecureEnabled() bool {
	return isTruthyEnvValue(os.Getenv("AGF_GM_COOKIE_SECURE"))
}

func isForwardedHTTPS(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, raw := range r.Header.Values("X-Forwarded-Proto") {
		for _, part := range strings.Split(raw, ",") {
			proto := strings.TrimSpace(part)
			if proto == "" {
				continue
			}
			return strings.EqualFold(proto, "https")
		}
	}
	return false
}

func (s *Server) shouldUseSecureCookie(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	if isForwardedHTTPS(r) {
		return true
	}
	return isGMCookieSecureEnabled()
}

func (s *Server) createSessionCookie(w http.ResponseWriter, r *http.Request) bool {
	sessionID, expiresAt, err := s.auth.createSession()
	if err != nil {
		return false
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    sessionID,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(s.auth.ttl / time.Second),
		Expires:  expiresAt,
	})
	return true
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if cookie, err := r.Cookie(sessionCookieName); err == nil {
		s.auth.deleteSession(cookie.Value)
	}
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   s.shouldUseSecureCookie(r),
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
		Expires:  time.Unix(1, 0),
	})
	writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
}

func (s *Server) hasSession(r *http.Request) bool {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		return false
	}
	return s.auth.validateSession(cookie.Value)
}

func (s *sessionStore) createSession() (string, time.Time, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", time.Time{}, err
	}
	sessionID := base64.RawURLEncoding.EncodeToString(raw[:])
	now := s.nowTime()
	expiresAt := now.Add(s.ttl)

	s.mu.Lock()
	maxSessions := s.maxSessions
	if maxSessions <= 0 {
		maxSessions = defaultMaxSessions
	}
	for k, exp := range s.sessions {
		if !now.Before(exp) {
			delete(s.sessions, k)
		}
	}
	for len(s.sessions) >= maxSessions {
		var oldestKey [sha256.Size]byte
		var oldestExp time.Time
		first := true
		for k, exp := range s.sessions {
			if first || exp.Before(oldestExp) {
				oldestKey = k
				oldestExp = exp
				first = false
			}
		}
		if first {
			break
		}
		delete(s.sessions, oldestKey)
	}
	s.sessions[tokenDigest(sessionID)] = expiresAt
	s.mu.Unlock()
	return sessionID, expiresAt, nil
}

func (s *sessionStore) validateSession(sessionID string) bool {
	digest := tokenDigest(sessionID)
	now := s.nowTime()

	s.mu.Lock()
	defer s.mu.Unlock()
	expiresAt, ok := s.sessions[digest]
	if !ok {
		return false
	}
	if !now.Before(expiresAt) {
		delete(s.sessions, digest)
		return false
	}
	return true
}

func (s *sessionStore) deleteSession(sessionID string) {
	s.mu.Lock()
	delete(s.sessions, tokenDigest(sessionID))
	s.mu.Unlock()
}

func (s *sessionStore) deleteAll() {
	s.mu.Lock()
	clear(s.sessions)
	s.mu.Unlock()
}

func isAPIRequest(path string) bool {
	return path == "/api" || strings.HasPrefix(path, "/api/")
}
