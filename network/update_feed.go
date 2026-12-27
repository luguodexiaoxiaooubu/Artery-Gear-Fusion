package network

import (
	"context"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/updatepkg"
)

const (
	defaultUpdateMaxConcurrent = 4
	defaultUpdatePerConnKBPS   = 512 // 512 KB/s per download (~4 Mbps)
	defaultUpdateTotalKBPS     = 768 // 768 KB/s aggregate (~6 Mbps) to protect live game traffic
	updateRetryAfterSeconds    = "5"
)

// byteTokenBucket is a simple context-aware rate limiter (bytes per second).
type byteTokenBucket struct {
	mu       sync.Mutex
	rateBps  float64
	burst    float64
	tokens   float64
	lastTime time.Time
}

func newByteTokenBucket(bytesPerSec int64) *byteTokenBucket {
	if bytesPerSec <= 0 {
		return nil
	}
	burst := float64(bytesPerSec) / 2
	if burst < 32*1024 {
		burst = 32 * 1024
	}
	return &byteTokenBucket{
		rateBps:  float64(bytesPerSec),
		burst:    burst,
		tokens:   burst,
		lastTime: time.Now(),
	}
}

func (b *byteTokenBucket) updateRate(bytesPerSec int64) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if bytesPerSec <= 0 {
		b.rateBps = 0
		return
	}
	r := float64(bytesPerSec)
	if b.rateBps == r {
		return
	}
	b.rateBps = r
	b.burst = r / 2
	if b.burst < 32*1024 {
		b.burst = 32 * 1024
	}
	if b.tokens > b.burst {
		b.tokens = b.burst
	}
}

func (b *byteTokenBucket) wait(ctx context.Context, n int) error {
	if b == nil || n <= 0 {
		return nil
	}
	need := float64(n)
	for {
		b.mu.Lock()
		if b.rateBps <= 0 {
			b.mu.Unlock()
			return nil
		}
		now := time.Now()
		if !b.lastTime.IsZero() && now.After(b.lastTime) {
			elapsed := now.Sub(b.lastTime).Seconds()
			b.tokens += elapsed * b.rateBps
			if b.tokens > b.burst {
				b.tokens = b.burst
			}
		}
		b.lastTime = now
		if b.tokens >= need {
			b.tokens -= need
			b.mu.Unlock()
			return nil
		}
		// Allow draining partial burst on large single writes to avoid deadlock when need > burst.
		if need > b.burst && b.tokens >= b.burst {
			b.tokens -= b.burst
			need -= b.burst
			b.mu.Unlock()
			continue
		}
		deficit := need - b.tokens
		if need > b.burst {
			deficit = b.burst - b.tokens
		}
		waitDur := time.Duration(deficit / b.rateBps * float64(time.Second))
		if waitDur < 5*time.Millisecond {
			waitDur = 5 * time.Millisecond
		}
		b.mu.Unlock()

		t := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			t.Stop()
			return ctx.Err()
		case <-t.C:
		}
	}
}

type throttledResponseWriter struct {
	http.ResponseWriter
	ctx      context.Context
	perConn  *byteTokenBucket
	shared   *byteTokenBucket
	chunkCap int
}

func (tw *throttledResponseWriter) Unwrap() http.ResponseWriter {
	return tw.ResponseWriter
}

func (tw *throttledResponseWriter) Write(p []byte) (int, error) {
	if tw.perConn == nil && tw.shared == nil {
		return tw.ResponseWriter.Write(p)
	}
	chunk := tw.chunkCap
	if chunk <= 0 {
		chunk = 32 * 1024
	}
	total := 0
	for len(p) > 0 {
		n := len(p)
		if n > chunk {
			n = chunk
		}
		if err := tw.shared.wait(tw.ctx, n); err != nil {
			return total, err
		}
		if err := tw.perConn.wait(tw.ctx, n); err != nil {
			return total, err
		}
		w, err := tw.ResponseWriter.Write(p[:n])
		total += w
		if err != nil {
			return total, err
		}
		p = p[n:]
	}
	return total, nil
}

type updateFeedState struct {
	mu           sync.Mutex
	activeBlobs  int
	sharedBucket *byteTokenBucket
}

func (u *updateFeedState) tryAcquireSlot(maxConcurrent int) bool {
	if maxConcurrent <= 0 {
		return true
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.activeBlobs >= maxConcurrent {
		return false
	}
	u.activeBlobs++
	return true
}

func (u *updateFeedState) releaseSlot(maxConcurrent int) {
	if maxConcurrent <= 0 {
		return
	}
	u.mu.Lock()
	if u.activeBlobs > 0 {
		u.activeBlobs--
	}
	u.mu.Unlock()
}

func (u *updateFeedState) getSharedBucket(totalBps int64) *byteTokenBucket {
	if totalBps <= 0 {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.sharedBucket == nil {
		u.sharedBucket = newByteTokenBucket(totalBps)
	} else {
		u.sharedBucket.updateRate(totalBps)
	}
	return u.sharedBucket
}

func readEnvIntWithDefault(key string, def int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return def
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return def
	}
	return v
}

// handleDesktopUpdate serves read-only signed incremental updates under /__agf_update/.
// Disabled (404) unless AGF_UPDATE_DIR is configured and exists on disk.
func (g *HTTPGateway) handleDesktopUpdate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}

	updateDir := strings.TrimSpace(os.Getenv("AGF_UPDATE_DIR"))
	if updateDir == "" {
		http.NotFound(w, r)
		return
	}
	absDir, err := filepath.Abs(updateDir)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if fi, err := os.Stat(absDir); err != nil || !fi.IsDir() {
		http.NotFound(w, r)
		return
	}

	sub := strings.TrimPrefix(r.URL.Path, "/__agf_update/")
	if sub == "latest.json" || sub == "v2/latest.json" {
		manifestPath := filepath.Join(absDir, filepath.FromSlash(sub))
		f, err := os.Open(manifestPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()
		fi, err := f.Stat()
		if err != nil || fi.IsDir() {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		http.ServeContent(w, r, "latest.json", fi.ModTime(), f)
		return
	}

	if strings.HasPrefix(sub, "blobs/") {
		blobName := strings.TrimPrefix(sub, "blobs/")
		shaHex, _, ok := updatepkg.ValidateBlobName(blobName)
		if !ok {
			http.Error(w, "Invalid blob identifier", http.StatusBadRequest)
			return
		}

		// Prefer sharded blobs/<aa>/<sha>[.gz], fallback to flat blobs/<sha>[.gz].
		candSharded := filepath.Join(absDir, "blobs", shaHex[:2], blobName)
		candFlat := filepath.Join(absDir, "blobs", blobName)
		targetPath := candSharded
		fi, statErr := os.Stat(targetPath)
		if statErr != nil || fi.IsDir() {
			targetPath = candFlat
			fi, statErr = os.Stat(targetPath)
			if statErr != nil || fi.IsDir() {
				http.NotFound(w, r)
				return
			}
		}

		maxConcurrent := readEnvIntWithDefault("AGF_UPDATE_MAX_CONCURRENT", defaultUpdateMaxConcurrent)
		if !g.updateFeed.tryAcquireSlot(maxConcurrent) {
			w.Header().Set("Retry-After", updateRetryAfterSeconds)
			http.Error(w, "Update server busy, please retry shortly", http.StatusServiceUnavailable)
			return
		}
		defer g.updateFeed.releaseSlot(maxConcurrent)

		f, err := os.Open(targetPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		defer f.Close()

		perConnKBPS := readEnvIntWithDefault("AGF_UPDATE_RATE_KBPS", defaultUpdatePerConnKBPS)
		totalKBPS := readEnvIntWithDefault("AGF_UPDATE_TOTAL_KBPS", defaultUpdateTotalKBPS)
		var perBucket *byteTokenBucket
		if perConnKBPS > 0 {
			perBucket = newByteTokenBucket(int64(perConnKBPS) * 1024)
		}
		sharedBucket := g.updateFeed.getSharedBucket(int64(totalKBPS) * 1024)

		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		w.Header().Set("X-Content-Type-Options", "nosniff")

		var dst http.ResponseWriter = w
		if perBucket != nil || sharedBucket != nil {
			dst = &throttledResponseWriter{
				ResponseWriter: w,
				ctx:            r.Context(),
				perConn:        perBucket,
				shared:         sharedBucket,
				chunkCap:       32 * 1024,
			}
		}
		if fi.Size() >= 1<<20 {
			log.Printf("[UPDATE] serving blob=%s size=%d remote=%s", blobName, fi.Size(), clientIPFromRemoteAddr(r.RemoteAddr))
		}
		http.ServeContent(dst, r, blobName, fi.ModTime(), f)
		return
	}

	http.NotFound(w, r)
}
