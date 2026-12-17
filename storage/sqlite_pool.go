package storage

import (
	"database/sql"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// sqlite_pool.go — Per-dbPath SQLite connection pool, per-path file locking,
// external-modification fingerprinting, and row-delta hash cache.
//
// Lock ordering invariant (strictly enforced to make deadlocks impossible):
//   1. dbPathLock (by canonical key; if locking two keys, strictly ascending key order)
//   2. sqlitePoolMu / dbRowCacheMu (leaf mutexes, never acquire dbPathLock inside them)

const (
	defaultSQLitePoolIdleTimeout   = 2 * time.Minute
	defaultSQLitePoolSweepInterval = 30 * time.Second
	defaultSQLitePoolMaxOpen       = 256
)

type dbPathLock struct {
	mu   sync.Mutex
	refs int
}

type pooledSQLite struct {
	db       *sql.DB
	connID   uint64
	lastUsed time.Time
}

type docRowKey struct {
	domain string
	dkey   string
}

// rowValSig combines two independent 64-bit FNV-1a-style hashes with exact byte length
// to provide collision-free row change detection with zero heap allocations.
type rowValSig struct {
	h1   uint64
	h2   uint64
	size int
}

// dbFileFingerprint captures both main .db and -wal sidecar size/mtime so external
// modifications (Chtimes, file replace, or external SQLite WAL writes) always trigger
// safety-valve cache invalidation.
type dbFileFingerprint struct {
	valid      bool
	dbSize     int64
	dbModNano  int64
	walExists  bool
	walSize    int64
	walModNano int64
}

type dbRowCacheEntry struct {
	metaHashes      map[string]rowValSig
	docHashes       map[docRowKey]rowValSig
	fingerprint     dbFileFingerprint
	dataVersion     int64
	connID          uint64
	hasHeaderVer    bool
	changeCounter   uint32
	versionValidFor uint32
}

var (
	pathLocksMu sync.Mutex
	pathLocks   = make(map[string]*dbPathLock)

	sqlitePoolMu          sync.Mutex
	sqlitePools           = make(map[string]*pooledSQLite)
	sqliteConnSeq         atomic.Uint64
	sqliteReaperOnce      sync.Once
	sqlitePoolIdleTimeout = defaultSQLitePoolIdleTimeout
	sqlitePoolMaxOpen     = defaultSQLitePoolMaxOpen

	dbRowCacheMu sync.Mutex
	dbRowCaches  = make(map[string]*dbRowCacheEntry)
)

func cleanDBPath(dbPath string) string {
	if dbPath == "" {
		return ""
	}
	if abs, err := filepath.Abs(dbPath); err == nil {
		dbPath = abs
	} else {
		dbPath = filepath.Clean(dbPath)
	}
	if runtime.GOOS == "windows" {
		dbPath = strings.ToLower(dbPath)
	}
	return dbPath
}

func lockDBPath(dbPath string) func() {
	return lockDBPathKey(cleanDBPath(dbPath))
}

func lockDBPathKey(key string) func() {
	pathLocksMu.Lock()
	entry := pathLocks[key]
	if entry == nil {
		entry = &dbPathLock{}
		pathLocks[key] = entry
	}
	entry.refs++
	pathLocksMu.Unlock()

	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		pathLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 && pathLocks[key] == entry {
			delete(pathLocks, key)
		}
		pathLocksMu.Unlock()
	}
}

func tryLockDBPathKey(key string) (func(), bool) {
	pathLocksMu.Lock()
	entry := pathLocks[key]
	if entry == nil {
		entry = &dbPathLock{}
		pathLocks[key] = entry
	}
	entry.refs++
	pathLocksMu.Unlock()

	if !entry.mu.TryLock() {
		pathLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 && pathLocks[key] == entry {
			delete(pathLocks, key)
		}
		pathLocksMu.Unlock()
		return nil, false
	}
	return func() {
		entry.mu.Unlock()
		pathLocksMu.Lock()
		entry.refs--
		if entry.refs == 0 && pathLocks[key] == entry {
			delete(pathLocks, key)
		}
		pathLocksMu.Unlock()
	}, true
}

func lockTwoDBPaths(pathA, pathB string) func() {
	keyA := cleanDBPath(pathA)
	keyB := cleanDBPath(pathB)
	if keyA == keyB {
		return lockDBPathKey(keyA)
	}
	if keyA < keyB {
		unlockA := lockDBPathKey(keyA)
		unlockB := lockDBPathKey(keyB)
		return func() {
			unlockB()
			unlockA()
		}
	}
	unlockB := lockDBPathKey(keyB)
	unlockA := lockDBPathKey(keyA)
	return func() {
		unlockA()
		unlockB()
	}
}

func hashRowVal(s string) rowValSig {
	const (
		offset1 uint64 = 14695981039346656037
		prime1  uint64 = 1099511628211
		offset2 uint64 = 14695981039346656037 ^ 0x9e3779b97f4a7c15
		prime2  uint64 = 0x100000001b3 ^ 0x202
	)
	h1 := offset1
	h2 := offset2 ^ uint64(len(s))
	for i := 0; i < len(s); i++ {
		b := uint64(s[i])
		h1 ^= b
		h1 *= prime1
		h2 = (h2 ^ (b + uint64(i)*0x9e37)) * prime2
	}
	return rowValSig{h1: h1, h2: h2, size: len(s)}
}

func statDBFingerprint(dbPath string) (dbFileFingerprint, bool) {
	st, err := os.Stat(dbPath)
	if err != nil {
		return dbFileFingerprint{}, false
	}
	fp := dbFileFingerprint{
		valid:     true,
		dbSize:    st.Size(),
		dbModNano: st.ModTime().UnixNano(),
	}
	if wst, werr := os.Stat(dbPath + "-wal"); werr == nil {
		fp.walExists = true
		fp.walSize = wst.Size()
		fp.walModNano = wst.ModTime().UnixNano()
	}
	return fp, true
}

func querySQLiteDataVersion(db *sql.DB) (int64, error) {
	var dv int64
	if err := db.QueryRow("PRAGMA data_version").Scan(&dv); err != nil {
		return 0, err
	}
	return dv, nil
}

// readSQLiteHeaderVersion reads the 4-byte SQLite file change counter (offset 24)
// and version-valid-for number (offset 92) from page 1 of a closed/checkpointed .db file.
// Any external SQLite write transaction increments this counter deterministically, even
// within the same OS filesystem mtime tick and identical file size.
func readSQLiteHeaderVersion(dbPath string) (changeCounter, versionValidFor uint32, ok bool) {
	f, err := os.Open(dbPath)
	if err != nil {
		return 0, 0, false
	}
	var hdr [96]byte
	n, err := f.ReadAt(hdr[:], 0)
	_ = f.Close()
	if err != nil || n < 96 {
		return 0, 0, false
	}
	return binary.BigEndian.Uint32(hdr[24:28]), binary.BigEndian.Uint32(hdr[92:96]), true
}

func startSQLitePoolReaper() {
	go func() {
		ticker := time.NewTicker(defaultSQLitePoolSweepInterval)
		defer ticker.Stop()
		for now := range ticker.C {
			sqlitePoolMu.Lock()
			timeout := sqlitePoolIdleTimeout
			sqlitePoolMu.Unlock()
			if timeout > 0 {
				evictIdleSQLitePools(now, timeout)
			}
		}
	}()
}

// acquirePooledSQLiteLocked returns an open pooled SQLite handle for dbPath.
// Caller MUST hold lockDBPath(dbPath).
func acquirePooledSQLiteLocked(dbPath string) (*sql.DB, uint64, bool, error) {
	key := cleanDBPath(dbPath)
	now := time.Now()

	sqlitePoolMu.Lock()
	if entry := sqlitePools[key]; entry != nil && entry.db != nil {
		entry.lastUsed = now
		db, id := entry.db, entry.connID
		sqlitePoolMu.Unlock()
		return db, id, false, nil
	}
	sqlitePoolMu.Unlock()

	db, err := openSQLite(dbPath)
	if err != nil {
		return nil, 0, false, err
	}
	id := sqliteConnSeq.Add(1)

	var evictKey string
	sqlitePoolMu.Lock()
	sqlitePools[key] = &pooledSQLite{
		db:       db,
		connID:   id,
		lastUsed: now,
	}
	if sqlitePoolMaxOpen > 0 && len(sqlitePools) > sqlitePoolMaxOpen {
		var oldestTime time.Time
		for k, e := range sqlitePools {
			if k == key || e == nil {
				continue
			}
			if evictKey == "" || e.lastUsed.Before(oldestTime) {
				evictKey = k
				oldestTime = e.lastUsed
			}
		}
	}
	sqlitePoolMu.Unlock()
	sqliteReaperOnce.Do(startSQLitePoolReaper)

	if evictKey != "" {
		tryCloseSQLitePoolKey(evictKey)
	}
	return db, id, true, nil
}

// reopenPooledSQLiteLocked replaces any pooled connection for dbPath with a freshly opened one.
// Caller MUST hold lockDBPath(dbPath).
func reopenPooledSQLiteLocked(dbPath string) (*sql.DB, uint64, error) {
	key := cleanDBPath(dbPath)
	sqlitePoolMu.Lock()
	old := sqlitePools[key]
	delete(sqlitePools, key)
	sqlitePoolMu.Unlock()
	if old != nil && old.db != nil {
		_ = old.db.Close()
	}
	db, id, _, err := acquirePooledSQLiteLocked(dbPath)
	return db, id, err
}

// getExistingPooledSQLiteLocked returns the pooled handle if already open without opening a new one.
// Caller MUST hold lockDBPath(dbPath).
func getExistingPooledSQLiteLocked(dbPath string) (*sql.DB, uint64, bool) {
	key := cleanDBPath(dbPath)
	sqlitePoolMu.Lock()
	defer sqlitePoolMu.Unlock()
	entry := sqlitePools[key]
	if entry == nil || entry.db == nil {
		return nil, 0, false
	}
	entry.lastUsed = time.Now()
	return entry.db, entry.connID, true
}

func closeSQLitePoolEntryLocked(key string) {
	sqlitePoolMu.Lock()
	entry := sqlitePools[key]
	delete(sqlitePools, key)
	sqlitePoolMu.Unlock()
	if entry != nil && entry.db != nil {
		_ = entry.db.Close()
	}
	forgetRowCacheKey(key)
}

func closeSQLitePoolKey(key string) {
	if key == "" {
		return
	}
	unlock := lockDBPathKey(key)
	defer unlock()
	closeSQLitePoolEntryLocked(key)
}

func tryCloseSQLitePoolKey(key string) bool {
	if key == "" {
		return false
	}
	unlock, ok := tryLockDBPathKey(key)
	if !ok {
		return false
	}
	defer unlock()
	closeSQLitePoolEntryLocked(key)
	return true
}

func evictIdleSQLitePools(now time.Time, idleTimeout time.Duration) int {
	sqlitePoolMu.Lock()
	var candidates []string
	for k, e := range sqlitePools {
		if e != nil && now.Sub(e.lastUsed) >= idleTimeout {
			candidates = append(candidates, k)
		}
	}
	sqlitePoolMu.Unlock()

	closed := 0
	for _, k := range candidates {
		unlock, ok := tryLockDBPathKey(k)
		if !ok {
			continue
		}
		var db *sql.DB
		sqlitePoolMu.Lock()
		if e := sqlitePools[k]; e != nil && now.Sub(e.lastUsed) >= idleTimeout {
			db = e.db
			delete(sqlitePools, k)
		}
		sqlitePoolMu.Unlock()
		if db != nil {
			_ = db.Close()
			forgetRowCacheKey(k)
			closed++
		}
		unlock()
	}
	return closed
}

// CloseSQLitePool closes and removes the pooled SQLite connection (and row-delta cache)
// for dbPath, flushing WAL and releasing OS file handles (critical on Windows).
func CloseSQLitePool(dbPath string) {
	key := cleanDBPath(dbPath)
	if key == "" {
		return
	}
	closeSQLitePoolKey(key)
}

// closeSQLitePoolKeepRowCache closes the OS SQLite handle for dbPath (flushing WAL and
// removing -wal/-shm so Windows callers/tests can safely inspect, remove, or clean up
// the file), while preserving the in-memory row-delta hash cache bound to the exact
// post-close file fingerprint + SQLite header change counter.
func closeSQLitePoolKeepRowCache(dbPath string) {
	key := cleanDBPath(dbPath)
	if key == "" {
		return
	}
	unlock := lockDBPathKey(key)
	defer unlock()

	sqlitePoolMu.Lock()
	entry := sqlitePools[key]
	delete(sqlitePools, key)
	sqlitePoolMu.Unlock()
	if entry == nil {
		return
	}
	if entry.db != nil {
		_ = entry.db.Close()
	}

	rc := getRowCacheKey(key)
	if rc == nil {
		return
	}
	fp, fpOK := statDBFingerprint(dbPath)
	cc, vvf, hvOK := readSQLiteHeaderVersion(dbPath)
	if fpOK && !fp.walExists && hvOK {
		updated := *rc
		updated.connID = 0
		updated.dataVersion = 0
		updated.fingerprint = fp
		updated.hasHeaderVer = true
		updated.changeCounter = cc
		updated.versionValidFor = vvf
		setRowCacheKey(key, &updated)
	} else {
		forgetRowCacheKey(key)
	}
}

// closeAndRemoveSQLiteBundle closes any pooled handle for dbPath and deletes its
// -wal, -shm, and main .db files under the per-path lock so nothing can reopen
// the file mid-deletion on Windows.
func closeAndRemoveSQLiteBundle(dbPath string) error {
	key := cleanDBPath(dbPath)
	unlock := lockDBPathKey(key)
	defer unlock()
	closeSQLitePoolEntryLocked(key)
	for _, candidate := range []string{dbPath + "-wal", dbPath + "-shm", dbPath} {
		if err := os.Remove(candidate); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func isPathUnderDir(key, dirKey string) bool {
	if key == "" || dirKey == "" {
		return false
	}
	if key == dirKey {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(dirKey, sep) {
		dirKey += sep
	}
	return strings.HasPrefix(key, dirKey)
}

// CloseSQLitePoolsUnder drains in-flight debounced flushes, closes and removes every
// pooled SQLite connection whose canonical path is equal to or under dir, and purges
// matching row-delta cache entries. Returns the number of closed pool handles.
func CloseSQLitePoolsUnder(dir string) int {
	dirKey := cleanDBPath(dir)
	if dirKey == "" {
		return 0
	}
	waitInFlightDebounceFlushes()

	sqlitePoolMu.Lock()
	var keys []string
	for k := range sqlitePools {
		if isPathUnderDir(k, dirKey) {
			keys = append(keys, k)
		}
	}
	sqlitePoolMu.Unlock()
	sort.Strings(keys)

	closed := 0
	for _, k := range keys {
		unlock := lockDBPathKey(k)
		sqlitePoolMu.Lock()
		entry := sqlitePools[k]
		delete(sqlitePools, k)
		sqlitePoolMu.Unlock()
		if entry != nil && entry.db != nil {
			_ = entry.db.Close()
			closed++
		}
		forgetRowCacheKey(k)
		unlock()
	}

	dbRowCacheMu.Lock()
	for k := range dbRowCaches {
		if isPathUnderDir(k, dirKey) {
			delete(dbRowCaches, k)
		}
	}
	dbRowCacheMu.Unlock()
	return closed
}

// CloseAllSQLitePools drains in-flight debounced flushes, closes every pooled SQLite
// connection, and clears all row-delta caches.
// Call before test path switching, TempDir cleanup, or graceful shutdown.
func CloseAllSQLitePools() {
	waitInFlightDebounceFlushes()

	sqlitePoolMu.Lock()
	keys := make([]string, 0, len(sqlitePools))
	for k := range sqlitePools {
		keys = append(keys, k)
	}
	sqlitePoolMu.Unlock()
	sort.Strings(keys)

	for _, k := range keys {
		closeSQLitePoolKey(k)
	}
	forgetAllRowCache()
}

func sqlitePoolCount() int {
	sqlitePoolMu.Lock()
	n := len(sqlitePools)
	sqlitePoolMu.Unlock()
	return n
}

func getRowCacheKey(key string) *dbRowCacheEntry {
	dbRowCacheMu.Lock()
	defer dbRowCacheMu.Unlock()
	return dbRowCaches[key]
}

func setRowCacheKey(key string, entry *dbRowCacheEntry) {
	dbRowCacheMu.Lock()
	defer dbRowCacheMu.Unlock()
	dbRowCaches[key] = entry
}

func forgetRowCacheKey(key string) {
	if key == "" {
		return
	}
	dbRowCacheMu.Lock()
	delete(dbRowCaches, key)
	dbRowCacheMu.Unlock()
}

func forgetAllRowCache() {
	dbRowCacheMu.Lock()
	dbRowCaches = make(map[string]*dbRowCacheEntry)
	dbRowCacheMu.Unlock()
}
