package logging

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultADBDevice                  = "emulator-5556"
	defaultDesktopLogMaxBytes         = int64(50 << 20)
	defaultAndroidLogMaxBytes         = int64(25 << 20)
	defaultDesktopCategoryLogMaxBytes = int64(20 << 20)
	defaultAndroidCategoryLogMaxBytes = int64(10 << 20)
	defaultDesktopLogMaxBackups       = 3
	defaultAndroidLogMaxBackups       = 2
	maxConfiguredLogBackups           = 50
	defaultServerLogBufBytes          = 16 << 10
	defaultServerLogFlushMS           = 250
)

var (
	clientLogFilter              = regexp.MustCompile(`(?i)(Lua|Unity|AndroidRuntime|CRASH|Exception|ThrowException|NetMsg|Socket|Battle|Fight|Section|Round|Skill|Buff|Reject)`)
	clientBridgeRetryInterval    = 5 * time.Second
	clientBridgeMaxRetryInterval = 60 * time.Second
	errClientLogWrite            = errors.New("write client log")
)

type rotatingRunLog struct {
	mu            sync.Mutex
	rotateMu      sync.RWMutex
	rotatedCount  atomic.Int64
	path          string
	maxBytes      int64
	maxBackups    int
	written       int64
	file          *os.File
	buf           *bufio.Writer
	flushInterval time.Duration
	stopFlush     chan struct{}
	flushDone     chan struct{}
	closed        bool
}

func newRotatingRunLog(path string, file *os.File, maxBytes int64) *rotatingRunLog {
	return newRotatingRunLogWithBackups(path, file, maxBytes, resolveLogMaxBackups(), resolveServerLogBufBytes(), resolveServerLogFlushInterval())
}

func newRotatingRunLogBuffered(path string, file *os.File, maxBytes int64, bufBytes int, flushInterval time.Duration) *rotatingRunLog {
	return newRotatingRunLogWithBackups(path, file, maxBytes, resolveLogMaxBackups(), bufBytes, flushInterval)
}

func newRotatingRunLogWithBackups(path string, file *os.File, maxBytes int64, maxBackups int, bufBytes int, flushInterval time.Duration) *rotatingRunLog {
	if maxBackups < 0 {
		maxBackups = 0
	}
	r := &rotatingRunLog{
		path:          path,
		maxBytes:      maxBytes,
		maxBackups:    maxBackups,
		file:          file,
		flushInterval: flushInterval,
	}
	if bufBytes > 0 && file != nil {
		r.buf = bufio.NewWriterSize(file, bufBytes)
		if flushInterval > 0 {
			r.stopFlush = make(chan struct{})
			r.flushDone = make(chan struct{})
			go r.flushLoop()
		}
	}
	return r
}

func resolveServerLogMaxBytes() int64 {
	if raw := strings.TrimSpace(os.Getenv("AGF_LOG_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if n <= 0 {
				return 0
			}
			return n
		}
	}
	if runtime.GOOS == "android" {
		return defaultAndroidLogMaxBytes
	}
	return defaultDesktopLogMaxBytes
}

func resolveCategoryLogMaxBytes() int64 {
	if raw := strings.TrimSpace(os.Getenv("AGF_CATEGORY_LOG_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if n <= 0 {
				return 0
			}
			return n
		}
	}
	if raw := strings.TrimSpace(os.Getenv("AGF_LOG_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil {
			if n <= 0 {
				return 0
			}
			return n
		}
	}
	if runtime.GOOS == "android" {
		return defaultAndroidCategoryLogMaxBytes
	}
	return defaultDesktopCategoryLogMaxBytes
}

func resolveLogMaxBackups() int {
	if raw := strings.TrimSpace(os.Getenv("AGF_LOG_MAX_BACKUPS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n <= 0 {
				return 0
			}
			if n > maxConfiguredLogBackups {
				return maxConfiguredLogBackups
			}
			return n
		}
	}
	if runtime.GOOS == "android" {
		return defaultAndroidLogMaxBackups
	}
	return defaultDesktopLogMaxBackups
}

func resolveServerLogBufBytes() int {
	if raw := strings.TrimSpace(os.Getenv("AGF_LOG_BUF_BYTES")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			if n <= 0 {
				return 0
			}
			return n
		}
	}
	// Under `go test`, tests may read server_traffic.log synchronously right after
	// writing without calling Flush/Close; default to unbuffered unless explicitly configured.
	if flag.Lookup("test.v") != nil {
		return 0
	}
	return defaultServerLogBufBytes
}

func resolveServerLogFlushInterval() time.Duration {
	if raw := strings.TrimSpace(os.Getenv("AGF_LOG_FLUSH_MS")); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil {
			if ms <= 0 {
				return 0
			}
			return time.Duration(ms) * time.Millisecond
		}
	}
	return defaultServerLogFlushMS * time.Millisecond
}

func containsASCIIFold(p []byte, lowerNeedle string) bool {
	n := len(lowerNeedle)
	if n == 0 {
		return true
	}
	if len(p) < n {
		return false
	}
	for i := 0; i <= len(p)-n; i++ {
		matched := true
		for j := 0; j < n; j++ {
			b := p[i+j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			if b != lowerNeedle[j] {
				matched = false
				break
			}
		}
		if matched {
			return true
		}
	}
	return false
}

func shouldImmediateFlushLog(p []byte) bool {
	return containsASCIIFold(p, "panic") ||
		containsASCIIFold(p, "fatal") ||
		containsASCIIFold(p, "error") ||
		bytes.Contains(p, []byte("[SLOW]")) ||
		bytes.Contains(p, []byte("[SLOW_"))
}

func (r *rotatingRunLog) flushLoop() {
	defer close(r.flushDone)
	ticker := time.NewTicker(r.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-r.stopFlush:
			return
		case <-ticker.C:
			_ = r.Flush()
		}
	}
}

func (r *rotatingRunLog) Flush() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.buf == nil || r.file == nil {
		return nil
	}
	if r.buf.Buffered() == 0 {
		return nil
	}
	return r.buf.Flush()
}

func (r *rotatingRunLog) Write(p []byte) (int, error) {
	if r == nil {
		return len(p), nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.file == nil {
		return 0, os.ErrClosed
	}
	if r.maxBytes > 0 && r.written > 0 && r.written+int64(len(p)) > r.maxBytes {
		if err := r.rotateLocked(); err != nil {
			fmt.Fprintf(os.Stderr, "[LOG] rotate %s failed: %v\n", r.path, err)
			return 0, err
		}
	}
	if r.file == nil {
		return 0, os.ErrClosed
	}
	if r.buf != nil {
		n, err := r.buf.Write(p)
		r.written += int64(n)
		if err != nil {
			return n, err
		}
		if shouldImmediateFlushLog(p) {
			if ferr := r.buf.Flush(); ferr != nil {
				return n, ferr
			}
		}
		return n, nil
	}
	n, err := r.file.Write(p)
	r.written += int64(n)
	return n, err
}

func archiveLogPath(path string, maxBackups int) error {
	if maxBackups <= 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if maxBackups >= 2 {
		_ = os.Remove(fmt.Sprintf("%s.prev.%d", path, maxBackups))
		for i := maxBackups - 1; i >= 2; i-- {
			src := fmt.Sprintf("%s.prev.%d", path, i)
			dst := fmt.Sprintf("%s.prev.%d", path, i+1)
			_ = os.Remove(dst)
			_ = os.Rename(src, dst)
		}
		dst2 := path + ".prev.2"
		_ = os.Remove(dst2)
		_ = os.Rename(path+".prev", dst2)
	}
	prevPath := path + ".prev"
	_ = os.Remove(prevPath)
	return os.Rename(path, prevPath)
}

func (r *rotatingRunLog) rotateLocked() error {
	r.rotateMu.Lock()
	defer r.rotateMu.Unlock()

	if r.buf != nil && r.file != nil && r.buf.Buffered() > 0 {
		_ = r.buf.Flush()
	}
	if r.file != nil {
		_ = r.file.Close()
		r.file = nil
	}
	_ = archiveLogPath(r.path, r.maxBackups)
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0666)
	if err != nil {
		// Best-effort recovery: restore previous file if rename succeeded so future writes are not permanently stuck.
		if fallback, openErr := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0666); openErr == nil {
			r.file = fallback
			if r.buf != nil {
				r.buf.Reset(fallback)
			}
			if st, statErr := fallback.Stat(); statErr == nil {
				r.written = st.Size()
			}
		}
		return err
	}
	r.file = f
	if r.buf != nil {
		r.buf.Reset(f)
	}
	r.written = 0
	r.rotatedCount.Add(1)
	return nil
}

func (r *rotatingRunLog) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	stopCh := r.stopFlush
	doneCh := r.flushDone
	var flushErr error
	if r.buf != nil && r.file != nil {
		flushErr = r.buf.Flush()
		r.buf = nil
	}
	var closeErr error
	if r.file != nil {
		closeErr = r.file.Close()
		r.file = nil
	}
	r.mu.Unlock()

	if stopCh != nil {
		close(stopCh)
	}
	if doneCh != nil {
		<-doneCh
	}
	return errors.Join(flushErr, closeErr)
}

var (
	activeRuntimeMu sync.RWMutex
	activeRuntime   *Runtime
)

func setActiveRuntime(r *Runtime) {
	activeRuntimeMu.Lock()
	activeRuntime = r
	activeRuntimeMu.Unlock()
}

func clearActiveRuntime(r *Runtime) {
	activeRuntimeMu.Lock()
	if activeRuntime == r {
		activeRuntime = nil
	}
	activeRuntimeMu.Unlock()
}

func currentActiveRuntime() *Runtime {
	activeRuntimeMu.RLock()
	rt := activeRuntime
	activeRuntimeMu.RUnlock()
	return rt
}

// Runtime owns the current run's logs, structured slog logger, and the optional ADB client bridge.
type Runtime struct {
	dir            string
	serverFile     io.WriteCloser
	serverLog      *rotatingRunLog
	battleFile     io.WriteCloser
	clientLog      *rotatingRunLog
	battleWriter   io.Writer
	categoryRouter *categoryRouterWriter
	categoryLogs   map[string]*rotatingRunLog
	userRouter     *userLogRouterWriter
	writer         *teeWriter
	logger         *slog.Logger
	lifecycle      sync.Mutex
	cancel         context.CancelFunc
	closed         bool
	wg             sync.WaitGroup
	closeOnce      sync.Once
}

// LogDir returns the directory holding this Runtime's log files.
func (r *Runtime) LogDir() string {
	if r == nil {
		return ""
	}
	return r.dir
}

func (r *Runtime) isCategoryActive(category string) bool {
	if r == nil {
		return false
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if r.closed {
		return false
	}
	switch category {
	case CategoryServerTraffic:
		return r.serverLog != nil || r.serverFile != nil
	case CategoryClientRuntime:
		return r.clientLog != nil
	default:
		return r.categoryLogs[category] != nil
	}
}

func (r *Runtime) rotatingLogForCategory(category string) *rotatingRunLog {
	if r == nil {
		return nil
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if r.closed {
		return nil
	}
	switch category {
	case CategoryServerTraffic:
		return r.serverLog
	case CategoryClientRuntime:
		return r.clientLog
	default:
		return r.categoryLogs[category]
	}
}

type teeWriter struct {
	mu      sync.Mutex
	writers []io.Writer
}

func newTeeWriter(writers ...io.Writer) *teeWriter {
	tw := &teeWriter{}
	for _, w := range writers {
		if w != nil {
			tw.writers = append(tw.writers, w)
		}
	}
	return tw
}

func (t *teeWriter) Write(p []byte) (int, error) {
	if t == nil {
		return len(p), nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	var firstErr error
	for _, w := range t.writers {
		n, err := w.Write(p)
		if err != nil && firstErr == nil {
			firstErr = err
		} else if err == nil && n != len(p) && firstErr == nil {
			firstErr = io.ErrShortWrite
		}
	}
	if firstErr != nil {
		return 0, firstErr
	}
	return len(p), nil
}

func (t *teeWriter) Add(w io.Writer) {
	if t == nil || w == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, existing := range t.writers {
		if existing == w {
			return
		}
	}
	t.writers = append(t.writers, w)
}

func (t *teeWriter) Remove(w io.Writer) {
	if t == nil || w == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, existing := range t.writers {
		if existing == w {
			t.writers = append(t.writers[:i], t.writers[i+1:]...)
			return
		}
	}
}

func parseSlogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func newSlogHandler(w io.Writer) slog.Handler {
	opts := &slog.HandlerOptions{Level: parseSlogLevel(os.Getenv("AGF_LOG_LEVEL"))}
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AGF_LOG_FORMAT")), "json") {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

// AddOutput attaches an additional log sink (such as the GM SSE bridge) to both
// stdlib log and the Runtime's structured slog logger.
func (r *Runtime) AddOutput(w io.Writer) {
	if r == nil || w == nil || r.writer == nil {
		return
	}
	r.writer.Add(w)
}

// Flush flushes any buffered server and categorized log bytes to disk.
func (r *Runtime) Flush() error {
	if r == nil {
		return nil
	}
	var errs []error
	if r.serverFile != nil {
		if flusher, ok := r.serverFile.(interface{ Flush() error }); ok {
			if err := flusher.Flush(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if r.clientLog != nil {
		if err := r.clientLog.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	for _, spec := range orderedCategories {
		if !spec.Routed {
			continue
		}
		if rl := r.categoryLogs[spec.Name]; rl != nil {
			if err := rl.Flush(); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if r.userRouter != nil {
		if err := r.userRouter.Flush(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// Logger returns the structured slog.Logger wired to the runtime outputs.
func (r *Runtime) Logger() *slog.Logger {
	if r != nil && r.logger != nil {
		return r.logger
	}
	return slog.Default()
}

func logDir() string {
	if dir := os.Getenv("AGF_LOG_DIR"); dir != "" {
		return dir
	}
	if exe, err := os.Executable(); err == nil {
		exeDir := filepath.Dir(exe)
		if filepath.Base(exeDir) == "build" {
			return filepath.Join(filepath.Dir(exeDir), "logs")
		}
		if info, statErr := os.Stat(filepath.Join(exeDir, "data", "config")); statErr == nil && info.IsDir() {
			return filepath.Join(exeDir, "logs")
		}
	}
	if cwd, err := os.Getwd(); err == nil {
		for _, candidate := range []string{"logs", "../logs", "../../logs"} {
			path := filepath.Join(cwd, candidate)
			if info, err := os.Stat(path); err == nil && info.IsDir() {
				return path
			}
		}
		return filepath.Join(cwd, "logs")
	}
	return "logs"
}

// Setup preserves the previous run's logs in the default log directory and starts a fresh set.
func Setup() (*Runtime, error) {
	return SetupWithDir(logDir())
}

// SetupWithDir preserves the previous run's logs in dir and initializes the
// aggregate server log, client log, and all categorized rotating logs. If any
// file cannot be validated or opened, all newly created files are rolled back.
func SetupWithDir(dir string) (*Runtime, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		dir = logDir()
	}
	if err := os.MkdirAll(dir, 0777); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}

	// Pre-validate every target path before archiving or creating any file so a
	// blocking directory/symlink never disturbs existing logs from the previous run.
	for _, spec := range orderedCategories {
		targetPath := filepath.Join(dir, spec.Filename)
		if info, err := os.Lstat(targetPath); err == nil {
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("not a regular log file: %s", targetPath)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect log path %s: %w", targetPath, err)
		}
	}

	usersDir := filepath.Join(dir, userLogsSubdirName)
	userLogsOn := resolveUserLogsEnabled()
	if userLogsOn {
		if info, err := os.Lstat(usersDir); err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("user log path is not a directory: %s", usersDir)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect user log path %s: %w", usersDir, err)
		}
	}

	maxBackups := resolveLogMaxBackups()
	serverMaxBytes := resolveServerLogMaxBytes()
	categoryMaxBytes := resolveCategoryLogMaxBytes()
	bufBytes := resolveServerLogBufBytes()
	flushInterval := resolveServerLogFlushInterval()

	type openedFile struct {
		path string
		file *os.File
	}
	opened := make([]openedFile, 0, len(orderedCategories))
	rollback := func(baseErr error) error {
		errs := []error{baseErr}
		for i := len(opened) - 1; i >= 0; i-- {
			errs = append(errs, opened[i].file.Close(), os.Remove(opened[i].path))
		}
		return errors.Join(errs...)
	}

	serverPath := filepath.Join(dir, "server_traffic.log")
	clientPath := filepath.Join(dir, "client_runtime.log")
	battlePath := filepath.Join(dir, "combat_battles.log")

	serverFile, err := openRunLogWithBackups(serverPath, maxBackups)
	if err != nil {
		return nil, rollback(fmt.Errorf("open server log %s: %w", serverPath, err))
	}
	opened = append(opened, openedFile{path: serverPath, file: serverFile})

	clientFile, err := openRunLogWithBackups(clientPath, maxBackups)
	if err != nil {
		return nil, rollback(fmt.Errorf("open client log %s: %w", clientPath, err))
	}
	opened = append(opened, openedFile{path: clientPath, file: clientFile})

	catRawFiles := make(map[string]*os.File, len(orderedCategories))
	for _, spec := range orderedCategories {
		if !spec.Routed {
			continue
		}
		catPath := filepath.Join(dir, spec.Filename)
		f, openErr := openRunLogWithBackups(catPath, maxBackups)
		if openErr != nil {
			return nil, rollback(fmt.Errorf("open %s log %s: %w", spec.Name, catPath, openErr))
		}
		opened = append(opened, openedFile{path: catPath, file: f})
		catRawFiles[spec.Name] = f
	}

	serverLog := newRotatingRunLogWithBackups(serverPath, serverFile, serverMaxBytes, maxBackups, bufBytes, flushInterval)
	clientLog := newRotatingRunLogWithBackups(clientPath, clientFile, serverMaxBytes, maxBackups, 0, 0)
	categoryLogs := make(map[string]*rotatingRunLog, len(catRawFiles))
	sinks := make([]categorySink, 0, len(catRawFiles))
	for _, spec := range orderedCategories {
		if !spec.Routed {
			continue
		}
		catPath := filepath.Join(dir, spec.Filename)
		rl := newRotatingRunLogWithBackups(catPath, catRawFiles[spec.Name], categoryMaxBytes, maxBackups, bufBytes, flushInterval)
		categoryLogs[spec.Name] = rl
		sinks = append(sinks, categorySink{
			spec:  spec,
			file:  rl,
			match: spec.Match,
		})
	}

	router := &categoryRouterWriter{sinks: sinks}
	var userRouter *userLogRouterWriter
	writers := []io.Writer{os.Stderr, serverLog, router}
	if userLogsOn {
		if err := os.MkdirAll(usersDir, 0755); err != nil {
			return nil, rollback(fmt.Errorf("create user log directory %s: %w", usersDir, err))
		}
		userRouter = newUserLogRouterWriter(
			usersDir,
			resolveUserLogMaxBytes(),
			resolveUserLogMaxBackups(),
			resolveUserLogMaxOpen(),
			resolveUserLogBufBytes(),
			flushInterval,
			resolveUserLogIdleTimeout(),
		)
		writers = append(writers, userRouter)
	}
	tw := newTeeWriter(writers...)
	logger := slog.New(newSlogHandler(tw))
	slog.SetDefault(logger)
	log.SetOutput(tw)
	log.SetFlags(log.Ldate | log.Ltime)

	rt := &Runtime{
		dir:            dir,
		serverFile:     serverLog,
		serverLog:      serverLog,
		battleFile:     categoryLogs[CategoryCombatBattles],
		clientLog:      clientLog,
		battleWriter:   router,
		categoryRouter: router,
		categoryLogs:   categoryLogs,
		userRouter:     userRouter,
		writer:         tw,
		logger:         logger,
	}
	setActiveRuntime(rt)
	log.Printf("[LOG] server=%s client=%s battle=%s categories=%d user_logs=%v max_bytes=%d max_backups=%d",
		serverPath, clientPath, battlePath, len(sinks), userLogsOn, categoryMaxBytes, maxBackups)
	return rt, nil
}

func openRunLog(path string) (*os.File, error) {
	return openRunLogWithBackups(path, resolveLogMaxBackups())
}

func openRunLogWithBackups(path string, maxBackups int) (*os.File, error) {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("not a regular log file: %s", path)
		}
		if err := archiveLogPath(path, maxBackups); err != nil {
			return nil, fmt.Errorf("archive previous log: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
}

func clientBridgeDisabled() (bool, string) {
	raw := strings.TrimSpace(os.Getenv("AGF_ENABLE_ADB_BRIDGE"))
	switch strings.ToLower(raw) {
	case "0", "false", "off", "no":
		return true, raw
	default:
		return false, raw
	}
}

func shouldClearADBLogcat() (bool, string) {
	raw := strings.TrimSpace(os.Getenv("AGF_ADB_CLEAR_LOGCAT"))
	switch strings.ToLower(raw) {
	case "0", "false", "off", "no":
		return false, raw
	default:
		return true, raw
	}
}

// StartClientBridge starts one collector by default unless AGF_ENABLE_ADB_BRIDGE
// explicitly disables it (0/false/off/no). ADB/device failures are reported to
// the server log and do not stop the game.
func (r *Runtime) StartClientBridge() {
	if disabled, val := clientBridgeDisabled(); disabled {
		log.Printf("[CLIENT LOG] bridge disabled by AGF_ENABLE_ADB_BRIDGE=%s", val)
		return
	}
	r.lifecycle.Lock()
	defer r.lifecycle.Unlock()
	if r.closed || r.cancel != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	r.cancel = cancel
	r.wg.Add(1)
	go func() {
		defer r.wg.Done()
		r.runClientBridge(ctx)
	}()
}

func resolveADBPath() (string, error) {
	if path := strings.TrimSpace(os.Getenv("ADB_PATH")); path != "" {
		if strings.ContainsAny(path, `/\`) {
			if info, err := os.Stat(path); err == nil && !info.IsDir() {
				return path, nil
			} else if err != nil {
				return "", fmt.Errorf("ADB_PATH %q: %w", path, err)
			} else {
				return "", fmt.Errorf("ADB_PATH %q is a directory", path)
			}
		}
		resolved, err := exec.LookPath(path)
		if err != nil {
			return "", fmt.Errorf("ADB_PATH %q: %w", path, err)
		}
		return resolved, nil
	}
	if path, err := exec.LookPath("adb"); err == nil {
		return path, nil
	}
	return "", fmt.Errorf("adb executable not found in PATH: %w", os.ErrNotExist)
}

func pickDevice(ctx context.Context, adb string) (string, error) {
	if device := strings.TrimSpace(os.Getenv("ADB_DEVICE")); device != "" {
		return device, nil
	}
	commandCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	output, err := exec.CommandContext(commandCtx, adb, "devices").CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("adb devices: %w: %s", err, strings.TrimSpace(string(output)))
	}
	var devices []string
	for i, line := range strings.Split(string(output), "\n") {
		fields := strings.Fields(line)
		if i > 0 && len(fields) >= 2 && fields[1] == "device" {
			devices = append(devices, fields[0])
		}
	}
	if len(devices) == 1 {
		return devices[0], nil
	}
	if len(devices) > 1 {
		for _, d := range devices {
			if d == defaultADBDevice {
				return d, nil
			}
		}
	}
	return "", fmt.Errorf("online ADB device count is %d %v; set ADB_DEVICE to select one", len(devices), devices)
}

func waitRetry(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		d = time.Second
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func nextClientBridgeBackoff(current, maxCap time.Duration) time.Duration {
	if current <= 0 {
		current = 5 * time.Second
	}
	if maxCap < current {
		maxCap = current
	}
	next := current * 2
	if next > maxCap || next <= 0 {
		return maxCap
	}
	return next
}

func (r *Runtime) runClientBridge(ctx context.Context) {
	adb, err := resolveADBPath()
	if err != nil {
		log.Printf("[CLIENT LOG] bridge disabled: %v", err)
		return
	}

	baseRetry := clientBridgeRetryInterval
	if baseRetry <= 0 {
		baseRetry = 5 * time.Second
	}
	maxRetry := clientBridgeMaxRetryInterval
	if maxRetry < baseRetry {
		maxRetry = baseRetry
	}
	retryDelay := baseRetry

	var clearedDevice string
	var lastWaitMsg string
	for {
		if ctx.Err() != nil {
			return
		}
		device, err := pickDevice(ctx, adb)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
				log.Printf("[CLIENT LOG] bridge disabled: %v", err)
				return
			}
			msg := err.Error()
			if msg != lastWaitMsg {
				log.Printf("[CLIENT LOG] waiting for ADB device (next retry in %s, max %s): %s", retryDelay, maxRetry, msg)
				lastWaitMsg = msg
			}
			wait := retryDelay
			retryDelay = nextClientBridgeBackoff(retryDelay, maxRetry)
			if !waitRetry(ctx, wait) {
				return
			}
			continue
		}

		if clearedDevice != device {
			if clear, rawVal := shouldClearADBLogcat(); !clear {
				log.Printf("[CLIENT LOG] skip logcat -c on %s (AGF_ADB_CLEAR_LOGCAT=%s)", device, rawVal)
				clearedDevice = device
			} else {
				clearCtx, cancelClear := context.WithTimeout(ctx, 15*time.Second)
				output, clearErr := exec.CommandContext(clearCtx, adb, "-s", device, "logcat", "-c").CombinedOutput()
				cancelClear()
				if clearErr != nil {
					if ctx.Err() != nil {
						return
					}
					msg := fmt.Sprintf("cannot clear logcat on %s: %v: %s", device, clearErr, strings.TrimSpace(string(output)))
					if msg != lastWaitMsg {
						log.Printf("[CLIENT LOG] %s (next retry in %s, max %s)", msg, retryDelay, maxRetry)
						lastWaitMsg = msg
					}
					wait := retryDelay
					retryDelay = nextClientBridgeBackoff(retryDelay, maxRetry)
					if !waitRetry(ctx, wait) {
						return
					}
					continue
				}
				clearedDevice = device
			}
		}

		retryDelay = baseRetry
		lastWaitMsg = ""
		if _, err := fmt.Fprintf(r.clientLog, "\n--- LOG BRIDGE STARTED AT %s DEVICE %s ---\n", time.Now().Format(time.RFC3339), device); err != nil {
			log.Printf("[CLIENT LOG] write failed: %v", err)
			return
		}
		log.Printf("[CLIENT LOG] collecting %s into client_runtime.log", device)
		err = streamClientLog(ctx, r.clientLog, adb, "-s", device, "logcat", "-v", "time")
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errClientLogWrite) {
			log.Printf("[CLIENT LOG] write failed, stopping bridge: %v", err)
			return
		}
		log.Printf("[CLIENT LOG] logcat stopped on %s (%v); reconnecting in %s", device, err, baseRetry)
		if !waitRetry(ctx, baseRetry) {
			return
		}
	}
}

func streamClientLog(ctx context.Context, output io.Writer, executable string, args ...string) error {
	streamCtx, cancelStream := context.WithCancel(ctx)
	defer cancelStream()
	command := exec.CommandContext(streamCtx, executable, args...)
	command.WaitDelay = 3 * time.Second
	pipe, err := command.StdoutPipe()
	if err != nil {
		return fmt.Errorf("open log stream: %w", err)
	}
	command.Stderr = command.Stdout
	if err := command.Start(); err != nil {
		return fmt.Errorf("start log stream: %w", err)
	}
	readErr := copyClientLog(output, pipe)
	if readErr != nil {
		cancelStream()
	}
	return errors.Join(readErr, command.Wait())
}

func copyClientLog(output io.Writer, input io.Reader) error {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if clientLogFilter.MatchString(line) {
			if _, err := fmt.Fprintln(output, line); err != nil {
				return fmt.Errorf("%w: %w", errClientLogWrite, err)
			}
		}
	}
	return scanner.Err()
}

// Close stops ADB before closing all log files; safe to call more than once.
func (r *Runtime) Close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		clearActiveRuntime(r)
		r.lifecycle.Lock()
		r.closed = true
		if r.cancel != nil {
			r.cancel()
		}
		r.lifecycle.Unlock()
		r.wg.Wait()
		if r.writer != nil {
			r.writer.Remove(r.serverFile)
			r.writer.Remove(r.categoryRouter)
			r.writer.Remove(r.battleWriter)
			r.writer.Remove(r.userRouter)
		}
		if r.userRouter != nil {
			_ = r.userRouter.Close()
		}
		if r.clientLog != nil {
			_ = r.clientLog.Close()
		}
		if r.serverFile != nil {
			_ = r.serverFile.Close()
		}
		for _, spec := range orderedCategories {
			if !spec.Routed {
				continue
			}
			if rl := r.categoryLogs[spec.Name]; rl != nil {
				_ = rl.Close()
			}
		}
	})
}
