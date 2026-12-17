package storage

// 快照脏跟踪、增量落盘与防抖定时器生命周期（由 snapshot.go 拆分）

import (
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"
)

type debounceTrack struct {
	timerArmed         bool
	inFlight           int
	armedParentDir     string
	armedParentExisted bool
}

var (
	// activeDebounceMu is strictly a leaf mutex (never acquires any Store or SQLite lock).
	activeDebounceMu     sync.Mutex
	activeDebounceStores = make(map[*Store]*debounceTrack)
)

func dirExists(dir string) bool {
	if dir == "" {
		return false
	}
	fi, err := os.Stat(dir)
	return err == nil && fi.IsDir()
}

func trackDebounceTimerArmed(s *Store, path string, armed bool) {
	if s == nil {
		return
	}
	var parentDir string
	var parentExisted bool
	if armed && path != "" && testing.Testing() {
		parentDir = filepath.Dir(path)
		parentExisted = dirExists(parentDir)
	}
	activeDebounceMu.Lock()
	defer activeDebounceMu.Unlock()
	tr := activeDebounceStores[s]
	if armed {
		if tr == nil {
			tr = &debounceTrack{}
			activeDebounceStores[s] = tr
		}
		tr.timerArmed = true
		if parentDir != "" {
			tr.armedParentDir = parentDir
			tr.armedParentExisted = parentExisted
		}
		return
	}
	if tr != nil {
		tr.timerArmed = false
		tr.armedParentDir = ""
		tr.armedParentExisted = false
		if !tr.timerArmed && tr.inFlight == 0 {
			delete(activeDebounceStores, s)
		}
	}
}

func trackDebounceInFlight(s *Store, delta int) {
	if s == nil {
		return
	}
	activeDebounceMu.Lock()
	defer activeDebounceMu.Unlock()
	tr := activeDebounceStores[s]
	if delta > 0 {
		if tr == nil {
			tr = &debounceTrack{}
			activeDebounceStores[s] = tr
		}
		tr.inFlight += delta
		return
	}
	if tr != nil {
		tr.inFlight += delta
		if tr.inFlight < 0 {
			tr.inFlight = 0
		}
		if !tr.timerArmed && tr.inFlight == 0 {
			delete(activeDebounceStores, s)
		}
	}
}

// shouldSkipDeletedTestParent returns true only under `go test` when a debounced timer
// was armed against an existing directory (typically a test's t.TempDir()) that has
// already been removed before the timer fired. Skipping the flush prevents zombie 2s
// timers from resurrecting deleted %TEMP%\Test*<digits> directories via os.MkdirAll.
func shouldSkipDeletedTestParent(s *Store, path string) bool {
	if !testing.Testing() || s == nil || path == "" {
		return false
	}
	activeDebounceMu.Lock()
	tr := activeDebounceStores[s]
	var parentDir string
	var parentExisted bool
	if tr != nil {
		parentDir = tr.armedParentDir
		parentExisted = tr.armedParentExisted
	}
	activeDebounceMu.Unlock()
	if !parentExisted || parentDir == "" {
		return false
	}
	if cleanDBPath(filepath.Dir(path)) != cleanDBPath(parentDir) {
		return false
	}
	_, err := os.Stat(parentDir)
	return os.IsNotExist(err)
}

func snapshotActiveDebounceStores() []*Store {
	activeDebounceMu.Lock()
	defer activeDebounceMu.Unlock()
	if len(activeDebounceStores) == 0 {
		return nil
	}
	out := make([]*Store, 0, len(activeDebounceStores))
	for s := range activeDebounceStores {
		out = append(out, s)
	}
	return out
}

func snapshotInFlightDebounceStores() []*Store {
	activeDebounceMu.Lock()
	defer activeDebounceMu.Unlock()
	var out []*Store
	for s, tr := range activeDebounceStores {
		if tr != nil && tr.inFlight > 0 {
			out = append(out, s)
		}
	}
	return out
}

// waitInFlightDebounceFlushes blocks until every currently-running debounced flush
// goroutine finishes its flushMu critical section, without disarming future timers.
func waitInFlightDebounceFlushes() {
	for _, s := range snapshotInFlightDebounceStores() {
		s.flushMu.Lock()
		s.flushMu.Unlock()
	}
}

type dirtySnapshotState struct {
	uids      []int32
	global    bool
	allShards bool
}

// markPlayerDirtyLocked 将指定玩家分片标脏（调用方持 s.mu 写锁）。
func (s *Store) markPlayerDirtyLocked(uid int32) {
	if uid <= 0 {
		s.globalDirty = true
		return
	}
	if s.dirtyUIDs == nil {
		s.dirtyUIDs = make(map[int32]struct{})
	}
	s.dirtyUIDs[uid] = struct{}{}
	if s.playerWriteEpoch == nil {
		s.playerWriteEpoch = make(map[int32]uint64)
	}
	s.playerWriteEpoch[uid]++
}

// markGlobalDirtyLocked 将全局索引/共享域标脏（调用方持 s.mu 写锁）。
func (s *Store) markGlobalDirtyLocked() {
	s.globalDirty = true
	s.invalidateUIDIndex()
}

func (s *Store) takeDirtyStateLocked() dirtySnapshotState {
	st := dirtySnapshotState{
		global:    s.globalDirty,
		allShards: s.allShardsDirty,
	}
	if len(s.dirtyUIDs) > 0 {
		st.uids = make([]int32, 0, len(s.dirtyUIDs))
		for uid := range s.dirtyUIDs {
			st.uids = append(st.uids, uid)
		}
		sort.Slice(st.uids, func(i, j int) bool { return st.uids[i] < st.uids[j] })
	}
	s.dirtyUIDs = make(map[int32]struct{})
	s.globalDirty = false
	s.allShardsDirty = false
	return st
}

func (s *Store) restoreDirtyStateLocked(st dirtySnapshotState) {
	if st.global {
		s.globalDirty = true
	}
	if st.allShards {
		s.allShardsDirty = true
	}
	if len(st.uids) > 0 {
		if s.dirtyUIDs == nil {
			s.dirtyUIDs = make(map[int32]struct{}, len(st.uids))
		}
		for _, uid := range st.uids {
			s.dirtyUIDs[uid] = struct{}{}
		}
	}
}

// DirtyStateForTest 返回当前未刷盘的脏玩家集合、全局脏标志与全量回退标志（测试专用）。
func (s *Store) DirtyStateForTest() (uids []int32, global bool, allShards bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if len(s.dirtyUIDs) > 0 {
		uids = make([]int32, 0, len(s.dirtyUIDs))
		for uid := range s.dirtyUIDs {
			uids = append(uids, uid)
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	}
	return uids, s.globalDirty, s.allShardsDirty
}

// flushDirtyToPath 是 2 秒防抖刷盘的增量落盘路径：
// 仅对 dirtyUIDs 在 RLock 下一次性编码不可变行并写入对应 <uid>.db（globalDirty 时写入全局库）；
// 若存在未细粒度标脏的 allShardsDirty，安全回落全量 saveAllEncodedSharded。
func (s *Store) flushDirtyToPath(path string) error {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.Lock()
	dirty := s.takeDirtyStateLocked()
	s.mu.Unlock()

	if !dirty.allShards && !dirty.global && len(dirty.uids) == 0 {
		return nil
	}
	if _, statErr := os.Stat(dbPathFor(path)); os.IsNotExist(statErr) {
		dirty.global = true
	}
	if dirty.allShards {
		s.mu.RLock()
		globalEnc, shardEncs, uids, err := s.buildAllEncodedRLocked()
		s.mu.RUnlock()
		if err != nil {
			s.mu.Lock()
			s.restoreDirtyStateLocked(dirty)
			s.mu.Unlock()
			return err
		}
		if err := saveAllEncodedSharded(path, globalEnc, shardEncs, uids); err != nil {
			s.mu.Lock()
			s.restoreDirtyStateLocked(dirty)
			s.mu.Unlock()
			return err
		}
		return nil
	}

	var globalEnc *encodedDBSnapshot
	shardEncs := make(map[int32]*encodedDBSnapshot, len(dirty.uids))
	var buildErr error

	s.mu.RLock()
	if dirty.global {
		globalEnc, buildErr = s.buildGlobalOnlyEncodedRLocked()
	}
	if buildErr == nil {
		for _, uid := range dirty.uids {
			var shardEnc *encodedDBSnapshot
			var hasData bool
			shardEnc, hasData, buildErr = s.buildPlayerShardEncodedRLocked(uid)
			if buildErr != nil {
				break
			}
			if hasData {
				shardEncs[uid] = shardEnc
			}
		}
	}
	s.mu.RUnlock()

	if buildErr != nil {
		s.mu.Lock()
		s.restoreDirtyStateLocked(dirty)
		s.mu.Unlock()
		return buildErr
	}

	if globalEnc != nil {
		if err := saveEncodedDB(dbPathFor(path), globalEnc); err != nil {
			s.mu.Lock()
			s.restoreDirtyStateLocked(dirty)
			s.mu.Unlock()
			return err
		}
	}
	if len(shardEncs) > 0 {
		shardDir := shardDirForSnapshot(path)
		if err := os.MkdirAll(shardDir, 0755); err != nil {
			s.mu.Lock()
			s.restoreDirtyStateLocked(dirty)
			s.mu.Unlock()
			return err
		}
		for idx, uid := range dirty.uids {
			shardEnc := shardEncs[uid]
			if shardEnc == nil {
				continue
			}
			shardPath := shardPathForUID(path, uid)
			if shardDigestUnchanged(shardPath, uid, shardEnc.sum) {
				recordShardCacheSkipMetrics(len(shardEnc.docs))
				continue
			}
			if err := saveEncodedDB(shardPath, shardEnc); err != nil {
				s.mu.Lock()
				s.restoreDirtyStateLocked(dirtySnapshotState{uids: dirty.uids[idx:]})
				s.mu.Unlock()
				return err
			}
			rememberShardDigest(shardPath, uid, shardEnc.sum)
		}
	}
	return nil
}

// saveDirtyLocked schedules a debounced async persist using already-marked dirty flags.
// Caller must hold s.mu write lock.
func (s *Store) saveDirtyLocked() {
	tokBefore := len(s.tokenToUID)
	s.reapCreatedPlayerTempSessionsLocked()
	if len(s.tokenToUID) != tokBefore {
		s.invalidateUIDIndex()
	}
	if s.shutdown {
		return
	}
	if s.saveTimer != nil {
		s.savePending = true
		return
	}
	// 关键：把目标路径在 arm（真正发生写入的）时刻定格下来。
	// flush 只能写这个路径，否则 2s 窗口内全局路径被换掉时就会写错文件。
	s.armSnapshotTimerLocked(snapshotFile())
}

// savePlayerLocked 标记单个玩家分片脏并触发防抖刷盘（调用方持 s.mu 写锁）。
func (s *Store) savePlayerLocked(uid int32) {
	s.markPlayerDirtyLocked(uid)
	s.saveDirtyLocked()
}

// saveGlobalLocked 标记全局库脏并触发防抖刷盘（调用方持 s.mu 写锁）。
func (s *Store) saveGlobalLocked() {
	s.markGlobalDirtyLocked()
	s.saveDirtyLocked()
}

// saveLocked schedules a debounced async persist (caller must hold write lock).
// 未传 uid 的历史/全局路径调用本方法时安全回落为全量脏（绝不漏存）。
func (s *Store) saveLocked() {
	s.allShardsDirty = true
	s.globalDirty = true
	s.saveDirtyLocked()
}

// armSnapshotTimerLocked arms a callback bound to the current flush generation.
// Caller must hold s.mu.
func (s *Store) armSnapshotTimerLocked(path string) {
	s.pendingSavePath = path
	gen := s.flushGen
	trackDebounceTimerArmed(s, path, true)
	s.saveTimer = time.AfterFunc(2*time.Second, func() {
		s.flushSnapshotGeneration(gen)
	})
}

// flushSnapshot is kept as a direct test hook; production timers bind their
// generation in armSnapshotTimerLocked so a callback stopped mid-flight is stale.
func (s *Store) flushSnapshot() {
	s.mu.Lock()
	gen := s.flushGen
	s.mu.Unlock()
	s.flushSnapshotGeneration(gen)
}

// flushSnapshotGeneration writes one snapshot; reschedules once if mutations arrived mid-window.
// The flush lock covers the entire persistence operation so Stop+Wait can safely
// drain a callback that has fired but has not yet finished writing.
func (s *Store) flushSnapshotGeneration(gen uint64) {
	trackDebounceInFlight(s, 1)
	defer trackDebounceInFlight(s, -1)

	s.flushMu.Lock()
	defer s.flushMu.Unlock()

	s.mu.Lock()
	if gen != s.flushGen {
		s.mu.Unlock()
		return
	}
	path := s.pendingSavePath
	s.pendingSavePath = ""
	s.mu.Unlock()
	if path == "" {
		// A soft-stop clears the armed path. Never fall back to a global path,
		// which could write into an unrelated test or production snapshot.
		return
	}
	if shouldSkipDeletedTestParent(s, path) {
		s.mu.Lock()
		if gen == s.flushGen {
			s.saveTimer = nil
			s.savePending = false
			s.pendingSavePath = ""
			trackDebounceTimerArmed(s, "", false)
		}
		s.mu.Unlock()
		return
	}
	if err := s.flushDirtyToPath(path); err != nil {
		log.Printf("[STORE] debounced flush to %s failed: %v", path, err)
		s.mu.Lock()
		defer s.mu.Unlock()
		if gen != s.flushGen {
			return
		}
		if s.shutdown {
			s.saveTimer = nil
			s.savePending = false
			s.pendingSavePath = ""
			trackDebounceTimerArmed(s, "", false)
			return
		}
		s.pendingSavePath = path
		trackDebounceTimerArmed(s, path, true)
		s.saveTimer = time.AfterFunc(2*time.Second, func() {
			s.flushSnapshotGeneration(gen)
		})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.flushGen {
		return
	}
	s.saveTimer = nil
	if s.savePending {
		s.savePending = false
		if !s.shutdown {
			// 粘住本次 flush 的路径，不重读全局 snapshotFile()。
			s.armSnapshotTimerLocked(path)
			return
		}
	}
	trackDebounceTimerArmed(s, "", false)
}

// HasPendingSnapshotForTest reports whether a debounce timer is armed (test only).
func (s *Store) HasPendingSnapshotForTest() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveTimer != nil
}

// StopPendingSnapshot disarms the current debounce window without freezing the
// store. Advancing the generation prevents an already-fired callback from
// re-arming after the caller begins cleanup; draining flushMu + saveMu ensures any
// in-flight flush/save finishes before CloseAllSQLitePools releases Windows handles.
func (s *Store) StopPendingSnapshot() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.flushGen++
	if s.saveTimer != nil {
		s.saveTimer.Stop()
		s.saveTimer = nil
	}
	s.savePending = false
	s.pendingSavePath = ""
	trackDebounceTimerArmed(s, "", false)
	s.mu.Unlock()
	s.flushMu.Lock()
	s.saveMu.Lock()
	s.saveMu.Unlock()
	s.flushMu.Unlock()
	CloseAllSQLitePools()
}

// WaitPendingSnapshot blocks until any in-flight flush has completed. Call
// StopPendingSnapshot first to prevent new debounce work from being scheduled.
func (s *Store) WaitPendingSnapshot() {
	if s == nil {
		return
	}
	s.flushMu.Lock()
	s.saveMu.Lock()
	s.saveMu.Unlock()
	s.flushMu.Unlock()
	CloseAllSQLitePools()
}

// CancelPendingSnapshot disarms any armed debounce timer, drains any in-flight
// flush/save, releases pooled SQLite handles, and freezes further scheduling.
// Call before a synchronous Save at shutdown so no async flush can race it.
func (s *Store) CancelPendingSnapshot() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.flushGen++
	if s.saveTimer != nil {
		s.saveTimer.Stop()
		s.saveTimer = nil
	}
	s.savePending = false
	s.pendingSavePath = ""
	s.shutdown = true
	trackDebounceTimerArmed(s, "", false)
	s.mu.Unlock()
	s.flushMu.Lock()
	s.saveMu.Lock()
	s.saveMu.Unlock()
	s.flushMu.Unlock()
	CloseAllSQLitePools()
}

// CancelPendingSnapshot disarms, drains, and freezes pending debounced snapshots on every
// active Store instance in this process, then closes all pooled SQLite handles.
// Intended for TestMain teardown and process shutdown before os.RemoveAll.
func CancelPendingSnapshot() {
	for _, s := range snapshotActiveDebounceStores() {
		s.CancelPendingSnapshot()
	}
	CloseAllSQLitePools()
}

// StopAllPendingSnapshots soft-stops and drains pending debounced snapshots on every
// active Store instance without setting shutdown, then closes all pooled SQLite handles.
func StopAllPendingSnapshots() {
	for _, s := range snapshotActiveDebounceStores() {
		s.StopPendingSnapshot()
	}
	CloseAllSQLitePools()
}
