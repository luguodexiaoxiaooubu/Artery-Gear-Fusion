package logging

import (
	"bytes"
	"container/list"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	userLogsSubdirName             = "users"
	defaultDesktopUserLogMaxBytes  = int64(4 << 20)
	defaultAndroidUserLogMaxBytes  = int64(2 << 20)
	defaultUserLogMaxBackups       = 1
	maxConfiguredUserLogBackups    = 10
	defaultDesktopUserLogMaxOpen   = 64
	defaultAndroidUserLogMaxOpen   = 16
	minConfiguredUserLogMaxOpen    = 4
	maxConfiguredUserLogMaxOpen    = 1024
	defaultDesktopUserLogBufBytes  = 8 << 10
	defaultAndroidUserLogBufBytes  = 4 << 10
	defaultUserLogIdleTimeoutSec   = 300
	userLogMaintenanceSweepSeconds = 30
)

// ErrInvalidLogUID is returned when a caller requests per-user logs for a
// non-positive or malformed player UID.
var ErrInvalidLogUID = errors.New("invalid log uid")

// UserLogInfo describes one per-user log file stored under logs/users/<uid>.log.
type UserLogInfo struct {
	UID         int32     `json:"uid"`
	Filename    string    `json:"filename"`
	SizeBytes   int64     `json:"sizeBytes"`
	ModTime     time.Time `json:"modTime"`
	BackupCount int       `json:"backupCount"`
	Active      bool      `json:"active"`
}

func resolveUserLogsEnabled() bool {
	raw := strings.TrimSpace(os.Getenv("AGF_USER_LOG_ENABLED"))
	if raw == "" {
		return true
	}
	switch strings.ToLower(raw) {
	case "0", "false", "off", "no", "n":
		return false
	default:
		return true
	}
}

func resolveUserLogMaxBytes() int64 {
	if raw := strings.TrimSpace(os.Getenv("AGF_USER_LOG_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if n <= 0 {
				return 0
			}
			return n
		}
	}
	if runtime.GOOS == "android" {
		return defaultAndroidUserLogMaxBytes
	}
	return defaultDesktopUserLogMaxBytes
}

func resolveUserLogMaxBackups() int {
	if raw := strings.TrimSpace(os.Getenv("AGF_USER_LOG_MAX_BACKUPS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n <= 0 {
				return 0
			}
			if n > maxConfiguredUserLogBackups {
				return maxConfiguredUserLogBackups
			}
			return n
		}
	}
	return defaultUserLogMaxBackups
}

func resolveUserLogMaxOpen() int {
	if raw := strings.TrimSpace(os.Getenv("AGF_USER_LOG_MAX_OPEN")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n < minConfiguredUserLogMaxOpen {
				return minConfiguredUserLogMaxOpen
			}
			if n > maxConfiguredUserLogMaxOpen {
				return maxConfiguredUserLogMaxOpen
			}
			return n
		}
	}
	if runtime.GOOS == "android" {
		return defaultAndroidUserLogMaxOpen
	}
	return defaultDesktopUserLogMaxOpen
}

func resolveUserLogBufBytes() int {
	if raw := strings.TrimSpace(os.Getenv("AGF_USER_LOG_BUF_BYTES")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n <= 0 {
				return 0
			}
			return n
		}
	}
	// Match server log unbuffered test behavior unless explicitly configured.
	if resolveServerLogBufBytes() == 0 {
		return 0
	}
	if runtime.GOOS == "android" {
		return defaultAndroidUserLogBufBytes
	}
	return defaultDesktopUserLogBufBytes
}

func resolveUserLogIdleTimeout() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("AGF_USER_LOG_IDLE_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil {
			if sec <= 0 {
				return 0
			}
			return time.Duration(sec) * time.Second
		}
	}
	return defaultUserLogIdleTimeoutSec * time.Second
}

// UserLogsEnabled reports whether per-user log routing is currently enabled.
func UserLogsEnabled() bool {
	rt := currentActiveRuntime()
	if rt != nil {
		return rt.userRouter != nil
	}
	return resolveUserLogsEnabled()
}

// UserLogsDir returns the directory storing per-user log files (<logDir>/users).
func UserLogsDir() string {
	return filepath.Join(ActiveLogDir(), userLogsSubdirName)
}

type userLogEntry struct {
	uid      int32
	rl       *rotatingRunLog
	lastUsed time.Time
}

// userLogRouterWriter routes every log line containing one or more positive
// player UIDs to <logDir>/users/<uid>.log using a bounded LRU open-file pool.
// A single background goroutine performs periodic flush and idle handle eviction.
type userLogRouterWriter struct {
	mu            sync.Mutex
	dir           string
	maxBytes      int64
	maxBackups    int
	maxOpen       int
	bufBytes      int
	flushInterval time.Duration
	idleTimeout   time.Duration

	lru      *list.List
	byUID    map[int32]*list.Element
	closed   bool
	stopCh   chan struct{}
	doneCh   chan struct{}
	evicted  int64
	openedCt int64
}

func newUserLogRouterWriter(usersDir string, maxBytes int64, maxBackups, maxOpen, bufBytes int, flushInterval, idleTimeout time.Duration) *userLogRouterWriter {
	if maxOpen < minConfiguredUserLogMaxOpen {
		maxOpen = minConfiguredUserLogMaxOpen
	}
	if maxBackups < 0 {
		maxBackups = 0
	}
	u := &userLogRouterWriter{
		dir:           usersDir,
		maxBytes:      maxBytes,
		maxBackups:    maxBackups,
		maxOpen:       maxOpen,
		bufBytes:      bufBytes,
		flushInterval: flushInterval,
		idleTimeout:   idleTimeout,
		lru:           list.New(),
		byUID:         make(map[int32]*list.Element, min(maxOpen, 64)),
	}
	if (bufBytes > 0 && flushInterval > 0) || idleTimeout > 0 {
		u.stopCh = make(chan struct{})
		u.doneCh = make(chan struct{})
		go u.maintenanceLoop()
	}
	return u
}

func (u *userLogRouterWriter) maintenanceLoop() {
	defer close(u.doneCh)

	var flushTicker *time.Ticker
	var flushC <-chan time.Time
	if u.bufBytes > 0 && u.flushInterval > 0 {
		flushTicker = time.NewTicker(u.flushInterval)
		defer flushTicker.Stop()
		flushC = flushTicker.C
	}

	var sweepTicker *time.Ticker
	var sweepC <-chan time.Time
	if u.idleTimeout > 0 {
		sweepEvery := time.Duration(userLogMaintenanceSweepSeconds) * time.Second
		if u.idleTimeout/2 > 0 && u.idleTimeout/2 < sweepEvery {
			sweepEvery = u.idleTimeout / 2
		}
		if sweepEvery < 50*time.Millisecond {
			sweepEvery = 50 * time.Millisecond
		}
		sweepTicker = time.NewTicker(sweepEvery)
		defer sweepTicker.Stop()
		sweepC = sweepTicker.C
	}

	for {
		select {
		case <-u.stopCh:
			return
		case <-flushC:
			_ = u.Flush()
		case <-sweepC:
			u.evictIdle(time.Now())
		}
	}
}

func (u *userLogRouterWriter) Write(p []byte) (int, error) {
	if u == nil || len(p) == 0 {
		return len(p), nil
	}
	// Skip quiet heartbeat noise just like network_protocol.log so 5s pings do
	// not flood and rotate away real gameplay/combat traces in per-user files.
	if isQuietHeartbeatLine(p) {
		return len(p), nil
	}
	var uidBuf [8]int32
	uids := extractLogUIDsInto(p, uidBuf[:0])
	if len(uids) == 0 {
		return len(p), nil
	}

	now := time.Now()
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return len(p), nil
	}
	for _, uid := range uids {
		entry, err := u.getOrOpenLocked(uid, now)
		if err != nil || entry == nil || entry.rl == nil {
			continue
		}
		if _, werr := entry.rl.Write(p); werr != nil {
			// Best-effort: never fail the primary server log write path because of a single user log write error.
			continue
		}
	}
	return len(p), nil
}

func (u *userLogRouterWriter) getOrOpenLocked(uid int32, now time.Time) (*userLogEntry, error) {
	if elem, ok := u.byUID[uid]; ok {
		entry := elem.Value.(*userLogEntry)
		entry.lastUsed = now
		u.lru.MoveToFront(elem)
		return entry, nil
	}

	for len(u.byUID) >= u.maxOpen {
		u.evictOldestLocked()
	}

	if err := os.MkdirAll(u.dir, 0755); err != nil {
		return nil, err
	}
	targetPath := filepath.Join(u.dir, userLogFilename(uid))
	var existingSize int64
	if info, err := os.Lstat(targetPath); err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("not a regular user log file: %s", targetPath)
		}
		existingSize = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	// Open in append mode so server restarts or LRU handle re-opens preserve
	// the player's recent log history until single-file rotation cap is reached.
	f, err := os.OpenFile(targetPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0666)
	if err != nil {
		return nil, err
	}
	if st, statErr := f.Stat(); statErr == nil {
		existingSize = st.Size()
	}

	// Per-user rotatingRunLog uses flushInterval=0; the router runs one shared
	// maintenance ticker for all users instead of one goroutine per player.
	rl := newRotatingRunLogWithBackups(targetPath, f, u.maxBytes, u.maxBackups, u.bufBytes, 0)
	rl.written = existingSize

	entry := &userLogEntry{
		uid:      uid,
		rl:       rl,
		lastUsed: now,
	}
	elem := u.lru.PushFront(entry)
	u.byUID[uid] = elem
	u.openedCt++
	return entry, nil
}

func (u *userLogRouterWriter) evictOldestLocked() {
	back := u.lru.Back()
	if back == nil {
		return
	}
	entry := back.Value.(*userLogEntry)
	u.lru.Remove(back)
	delete(u.byUID, entry.uid)
	if entry.rl != nil {
		_ = entry.rl.Close()
	}
	u.evicted++
}

func (u *userLogRouterWriter) evictIdle(now time.Time) int {
	if u == nil || u.idleTimeout <= 0 {
		return 0
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return 0
	}
	evicted := 0
	for {
		back := u.lru.Back()
		if back == nil {
			break
		}
		entry := back.Value.(*userLogEntry)
		if now.Sub(entry.lastUsed) < u.idleTimeout {
			break
		}
		u.lru.Remove(back)
		delete(u.byUID, entry.uid)
		if entry.rl != nil {
			_ = entry.rl.Close()
		}
		u.evicted++
		evicted++
	}
	return evicted
}

func (u *userLogRouterWriter) Flush() error {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	var errs []error
	for elem := u.lru.Front(); elem != nil; elem = elem.Next() {
		entry := elem.Value.(*userLogEntry)
		if entry.rl != nil {
			if err := entry.rl.Flush(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

func (u *userLogRouterWriter) lookupAndFlushUID(uid int32) *rotatingRunLog {
	if u == nil || uid <= 0 {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed {
		return nil
	}
	elem, ok := u.byUID[uid]
	if !ok {
		return nil
	}
	entry := elem.Value.(*userLogEntry)
	if entry.rl != nil {
		_ = entry.rl.Flush()
	}
	return entry.rl
}

func (u *userLogRouterWriter) activeUIDSnapshot() map[int32]bool {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.closed || len(u.byUID) == 0 {
		return nil
	}
	out := make(map[int32]bool, len(u.byUID))
	for uid := range u.byUID {
		out[uid] = true
	}
	return out
}

func (u *userLogRouterWriter) openHandleCount() int {
	if u == nil {
		return 0
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.byUID)
}

func (u *userLogRouterWriter) Close() error {
	if u == nil {
		return nil
	}
	u.mu.Lock()
	if u.closed {
		u.mu.Unlock()
		return nil
	}
	u.closed = true
	stopCh := u.stopCh
	doneCh := u.doneCh
	u.stopCh = nil
	u.doneCh = nil
	u.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}

	u.mu.Lock()
	defer u.mu.Unlock()
	var errs []error
	for elem := u.lru.Front(); elem != nil; elem = elem.Next() {
		entry := elem.Value.(*userLogEntry)
		if entry.rl != nil {
			if err := entry.rl.Close(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	u.lru.Init()
	clear(u.byUID)
	return errors.Join(errs...)
}

func userLogFilename(uid int32) string {
	return strconv.FormatInt(int64(uid), 10) + ".log"
}

// ListUserLogs returns metadata for every per-user log file under <logDir>/users/,
// sorted by most recent modification time descending (then UID ascending).
func ListUserLogs() []UserLogInfo {
	rt := currentActiveRuntime()
	dir := logDir()
	var activeUIDs map[int32]bool
	if rt != nil && rt.dir != "" {
		dir = rt.dir
		if rt.userRouter != nil {
			_ = rt.userRouter.Flush()
			activeUIDs = rt.userRouter.activeUIDSnapshot()
		}
	}

	usersDir := filepath.Join(dir, userLogsSubdirName)
	entries, err := os.ReadDir(usersDir)
	if err != nil || len(entries) == 0 {
		return []UserLogInfo{}
	}

	backupCounts := make(map[int32]int)
	baseUIDs := make(map[int32]string)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if uid, isBackup, ok := parseUserLogFilename(name); ok {
			if isBackup {
				backupCounts[uid]++
			} else {
				baseUIDs[uid] = name
			}
		}
	}

	out := make([]UserLogInfo, 0, len(baseUIDs))
	for uid, name := range baseUIDs {
		fullPath := filepath.Join(usersDir, name)
		info, lerr := os.Lstat(fullPath)
		if lerr != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, UserLogInfo{
			UID:         uid,
			Filename:    name,
			SizeBytes:   info.Size(),
			ModTime:     info.ModTime().UTC(),
			BackupCount: backupCounts[uid],
			Active:      activeUIDs[uid],
		})
	}

	sort.Slice(out, func(i, j int) bool {
		if !out[i].ModTime.Equal(out[j].ModTime) {
			return out[i].ModTime.After(out[j].ModTime)
		}
		return out[i].UID < out[j].UID
	})
	return out
}

func parseUserLogFilename(name string) (uid int32, isBackup bool, ok bool) {
	idx := strings.Index(name, ".log")
	if idx <= 0 {
		return 0, false, false
	}
	prefix := name[:idx]
	for i := 0; i < len(prefix); i++ {
		if prefix[i] < '0' || prefix[i] > '9' {
			return 0, false, false
		}
	}
	parsed, err := strconv.ParseInt(prefix, 10, 32)
	if err != nil || parsed <= 0 {
		return 0, false, false
	}
	// Reject leading zeros such as "001001.log".
	if strconv.FormatInt(parsed, 10) != prefix {
		return 0, false, false
	}
	suffix := name[idx+4:]
	if suffix == "" {
		return int32(parsed), false, true
	}
	if suffix == ".prev" {
		return int32(parsed), true, true
	}
	if strings.HasPrefix(suffix, ".prev.") && len(suffix) > 6 {
		num := suffix[6:]
		for i := 0; i < len(num); i++ {
			if num[i] < '0' || num[i] > '9' {
				return 0, false, false
			}
		}
		if n, nerr := strconv.Atoi(num); nerr == nil && n >= 2 {
			return int32(parsed), true, true
		}
	}
	return 0, false, false
}

// ReadUserLogTail reads up to maxLines trailing lines from logs/users/<uid>.log,
// optionally filtering case-insensitively by keyword.
func ReadUserLogTail(uid int32, maxLines int, keyword string) ([]string, error) {
	res, err := ReadUserLogTailWithResult(uid, maxLines, keyword)
	if err != nil {
		return nil, err
	}
	return res.Lines, nil
}

// ReadUserLogTailWithResult reads up to maxLines trailing lines from
// logs/users/<uid>.log and reports scan window metadata.
//
// Security: uid is strictly validated as a positive int32 and formatted with
// strconv.FormatInt, eliminating any path traversal possibility.
func ReadUserLogTailWithResult(uid int32, maxLines int, keyword string) (CategoryLogTailResult, error) {
	if uid <= 0 {
		return CategoryLogTailResult{}, fmt.Errorf("%w: %d", ErrInvalidLogUID, uid)
	}
	if maxLines <= 0 {
		maxLines = defaultTailMaxLines
	}
	if maxLines > hardTailMaxLines {
		maxLines = hardTailMaxLines
	}
	needle := strings.ToLower(strings.TrimSpace(keyword))

	rt := currentActiveRuntime()
	dir := logDir()
	var rl *rotatingRunLog
	if rt != nil && rt.dir != "" {
		dir = rt.dir
		if rt.userRouter != nil {
			rl = rt.userRouter.lookupAndFlushUID(uid)
		}
	}

	fullPath := filepath.Join(dir, userLogsSubdirName, userLogFilename(uid))
	if rl != nil {
		rl.rotateMu.RLock()
		defer rl.rotateMu.RUnlock()
	}

	maxScan := tailMaxScanFileBytes
	lines, truncated, scanned, fileSize, err := readTailLinesFromRegularFile(fullPath, maxLines, needle, maxScan)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return CategoryLogTailResult{Lines: []string{}}, nil
		}
		return CategoryLogTailResult{}, err
	}

	// If current file was scanned completely and we still need more lines,
	// seamlessly stitch older lines from <uid>.log.prev when present.
	if !truncated && len(lines) < maxLines {
		need := maxLines - len(lines)
		prevPath := fullPath + ".prev"
		if prevLines, prevTruncated, prevScanned, _, perr := readTailLinesFromRegularFile(prevPath, need, needle, maxScan); perr == nil {
			scanned += prevScanned
			if prevTruncated {
				truncated = true
			}
			if len(prevLines) > 0 {
				combined := make([]string, 0, len(prevLines)+len(lines))
				combined = append(combined, prevLines...)
				combined = append(combined, lines...)
				lines = combined
			}
		}
	}

	if lines == nil {
		lines = []string{}
	}
	return CategoryLogTailResult{
		Lines:         lines,
		Truncated:     truncated,
		ScannedBytes:  scanned,
		FileSizeBytes: fileSize,
	}, nil
}

// ============================================================================
// Zero-regex, allocation-free player UID extraction from log lines
// ============================================================================

var (
	// Unambiguous player UID keys (matched case-insensitively at token boundaries).
	alwaysPlayerUIDKeys = []string{
		"uid=",
		"uid:",
		`"uid":`,
		"uida=",
		"uidb=",
		"uid2=",
		"peer_uid=",
		"peeruid=",
		"target_uid=",
		"targetuid=",
		`"uida":`,
		`"uidb":`,
		`"uid2":`,
		`"peer_uid":`,
		`"target_uid":`,
	}

	// Context-scoped keys recognized only on RTA lines so generic logs carrying
	// "first=1" / "second=2" never generate spurious user log files.
	rtaOnlyPlayerUIDKeys = []string{
		"first=",
		"second=",
		"human=",
	}
)

func extractLogUIDs(p []byte) []int32 {
	return extractLogUIDsInto(p, make([]int32, 0, 4))
}

func extractLogUIDsInto(p []byte, dst []int32) []int32 {
	if len(p) < 5 {
		return dst
	}
	isRTALine := bytes.Contains(p, []byte("[RTA"))
	dst = scanUIDKeysInto(p, alwaysPlayerUIDKeys, dst)
	if isRTALine {
		dst = scanUIDKeysInto(p, rtaOnlyPlayerUIDKeys, dst)
	}
	return dst
}

func scanUIDKeysInto(p []byte, keys []string, dst []int32) []int32 {
	n := len(p)
	for i := 0; i < n; i++ {
		if i > 0 && !isUIDKeyLeftBoundary(p[i-1]) {
			continue
		}
		for _, key := range keys {
			kLen := len(key)
			if i+kLen >= n {
				continue
			}
			if !matchASCIIFoldAt(p, i, key) {
				continue
			}
			uid, endPos, ok := parsePositiveInt32Token(p, i+kLen)
			if ok {
				dst = appendUniqueUID(dst, uid)
				i = endPos - 1
				break
			}
		}
	}
	return dst
}

func isUIDKeyLeftBoundary(b byte) bool {
	switch b {
	case ' ', '\t', ',', ';', '[', '(', '{', '|', '/', '\n', '\r', '\'':
		return true
	default:
		return false
	}
}

func matchASCIIFoldAt(p []byte, offset int, lowerKey string) bool {
	for j := 0; j < len(lowerKey); j++ {
		b := p[offset+j]
		if b >= 'A' && b <= 'Z' {
			b += 'a' - 'A'
		}
		if b != lowerKey[j] {
			return false
		}
	}
	return true
}

func parsePositiveInt32Token(p []byte, start int) (int32, int, bool) {
	n := len(p)
	idx := start
	for idx < n && (p[idx] == ' ' || p[idx] == '\t') {
		idx++
	}
	if idx >= n {
		return 0, start, false
	}
	quoted := byte(0)
	if p[idx] == '"' || p[idx] == '\'' {
		quoted = p[idx]
		idx++
	}
	if idx >= n || p[idx] < '0' || p[idx] > '9' {
		return 0, start, false
	}
	var val int64
	digits := 0
	for idx < n && p[idx] >= '0' && p[idx] <= '9' {
		val = val*10 + int64(p[idx]-'0')
		digits++
		if val > math.MaxInt32 {
			return 0, start, false
		}
		idx++
	}
	if digits == 0 || val <= 0 {
		return 0, start, false
	}
	if quoted != 0 {
		if idx >= n || p[idx] != quoted {
			return 0, start, false
		}
		idx++
	} else if idx < n {
		next := p[idx]
		if (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') ||
			(next >= '0' && next <= '9') || next == '_' || next == '.' {
			return 0, start, false
		}
	}
	return int32(val), idx, true
}

func appendUniqueUID(dst []int32, uid int32) []int32 {
	for _, existing := range dst {
		if existing == uid {
			return dst
		}
	}
	return append(dst, uid)
}

var _ io.Writer = (*userLogRouterWriter)(nil)
