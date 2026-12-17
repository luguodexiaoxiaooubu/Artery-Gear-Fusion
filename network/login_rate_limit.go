package network

import (
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultLoginRateLimitRPM    = 60
	defaultMaxLoginRateLimitIPs = 4096
	loginRateBucketIdleTTL      = 2 * time.Minute
)

type cachedLoginRPM struct {
	raw string
	val int
}

var loginRateRPMEnvCache atomic.Pointer[cachedLoginRPM]

// resolveLoginRateLimitRPM parses AGF_LOGIN_RATE_LIMIT_RPM.
//   - Unset or empty -> defaultLoginRateLimitRPM (60).
//   - Explicit 0 (or negative) -> 0 (disabled).
//   - Positive integer -> configured requests per minute.
//   - Invalid non-numeric string -> falls back to defaultLoginRateLimitRPM (fail-safe).
func resolveLoginRateLimitRPM() int {
	raw, ok := os.LookupEnv("AGF_LOGIN_RATE_LIMIT_RPM")
	if !ok {
		return defaultLoginRateLimitRPM
	}
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return defaultLoginRateLimitRPM
	}
	if cur := loginRateRPMEnvCache.Load(); cur != nil && cur.raw == trimmed {
		return cur.val
	}
	val := defaultLoginRateLimitRPM
	if parsed, err := strconv.Atoi(trimmed); err == nil {
		if parsed <= 0 {
			val = 0
		} else {
			val = parsed
		}
	}
	loginRateRPMEnvCache.Store(&cachedLoginRPM{raw: trimmed, val: val})
	return val
}

type loginRateBucket struct {
	tokens     float64
	lastRefill time.Time
	lastSeen   time.Time
}

// loginRateLimiter enforces a bounded per-IP token bucket for 10000/10001
// login/registration anti-enumeration protection (SEC-01).
type loginRateLimiter struct {
	mu      sync.Mutex
	buckets map[string]*loginRateBucket
	lastRPM int
	maxIPs  int
}

// Allow consumes one token for remoteAddr at now and reports whether the
// request is allowed along with the active RPM limit (0 when disabled).
func (l *loginRateLimiter) Allow(remoteAddr string, now time.Time) (bool, int) {
	if l == nil {
		return true, 0
	}
	rpm := resolveLoginRateLimitRPM()
	if rpm <= 0 {
		return true, 0
	}
	ip := clientIPFromRemoteAddr(remoteAddr)
	capacity := float64(rpm)
	refillPerSec := capacity / 60.0

	l.mu.Lock()
	defer l.mu.Unlock()

	if l.buckets == nil || l.lastRPM != rpm {
		l.buckets = make(map[string]*loginRateBucket, 64)
		l.lastRPM = rpm
	}

	b, ok := l.buckets[ip]
	if !ok {
		maxIPs := l.maxIPs
		if maxIPs <= 0 {
			maxIPs = defaultMaxLoginRateLimitIPs
		}
		if len(l.buckets) >= maxIPs {
			l.pruneLocked(now, maxIPs)
		}
		b = &loginRateBucket{
			tokens:     capacity,
			lastRefill: now,
			lastSeen:   now,
		}
		l.buckets[ip] = b
	} else {
		if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
			b.tokens += elapsed * refillPerSec
			if b.tokens > capacity {
				b.tokens = capacity
			}
			b.lastRefill = now
		}
		b.lastSeen = now
	}

	if b.tokens < 1.0 {
		return false, rpm
	}
	b.tokens -= 1.0
	return true, rpm
}

// Len returns the number of currently tracked IP buckets (for diagnostics/tests).
func (l *loginRateLimiter) Len() int {
	if l == nil {
		return 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.buckets)
}

func (l *loginRateLimiter) pruneLocked(now time.Time, maxIPs int) {
	// First sweep stale idle entries whose full window has elapsed.
	for ip, b := range l.buckets {
		if b == nil || now.Sub(b.lastSeen) >= loginRateBucketIdleTTL {
			delete(l.buckets, ip)
		}
	}
	if len(l.buckets) < maxIPs {
		return
	}
	evictCount := maxIPs / 4
	if evictCount < 1 {
		evictCount = 1
	}
	overflow := len(l.buckets) - maxIPs + 1
	if evictCount < overflow {
		evictCount = overflow
	}
	if evictCount >= len(l.buckets) {
		clear(l.buckets)
		return
	}
	type ipSeen struct {
		ip string
		at time.Time
	}
	ranked := make([]ipSeen, 0, len(l.buckets))
	for ip, b := range l.buckets {
		ranked = append(ranked, ipSeen{ip: ip, at: b.lastSeen})
	}
	sort.Slice(ranked, func(i, j int) bool {
		return ranked[i].at.Before(ranked[j].at)
	})
	for i := 0; i < evictCount; i++ {
		delete(l.buckets, ranked[i].ip)
	}
}
