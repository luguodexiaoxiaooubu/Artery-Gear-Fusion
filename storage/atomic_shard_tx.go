package storage

import (
	"log"
	"os"
	"runtime"
	"time"

	"server/model"
)

// stagedPurchaseWriteSet holds deep-copied per-UID domains shared by atomic single-shard
// purchase transactions (store_purchase.go and pass_store.go) so disk persistence failures
// never pollute live in-memory state.
type stagedPurchaseWriteSet struct {
	player       model.Player
	items        map[int32]*model.PlayerItem
	purchases    map[int32]map[int32]int32
	tasks        map[int32]*model.PlayerTaskProgress
	taskCounters taskCounterSet
	mallExt      *MallExtState
	store        *Store
}

// clonePurchaseWriteSetRLocked deep-copies the core per-UID purchase domains into an isolated
// staging Store (shutdown=true so no debounce timer is armed).
func (s *Store) clonePurchaseWriteSetRLocked(
	uid int32,
	p *model.Player,
	nowUnix int64,
	storeID, goodsID, cycleKey int32,
	clonePlayerUnlocks bool,
) *stagedPurchaseWriteSet {
	ws := &stagedPurchaseWriteSet{
		player:       *p,
		items:        make(map[int32]*model.PlayerItem),
		purchases:    make(map[int32]map[int32]int32),
		tasks:        make(map[int32]*model.PlayerTaskProgress),
		taskCounters: make(taskCounterSet),
	}
	if clonePlayerUnlocks {
		ws.player.OwnFashions = append([]int32(nil), p.OwnFashions...)
		ws.player.HeadIcons = append([]int32(nil), p.HeadIcons...)
		ws.player.HeadIconFrames = append([]int32(nil), p.HeadIconFrames...)
		ws.player.OwnNameCards = append([]int32(nil), p.OwnNameCards...)
		ws.player.OwnCommanderBGs = append([]int32(nil), p.OwnCommanderBGs...)
	}
	settlePlayerPowerLocked(&ws.player, nowUnix)

	if bucket := s.playerItems[uid]; bucket != nil {
		for k, it := range bucket {
			if it != nil {
				ws.items[k] = &model.PlayerItem{
					ID:         it.ID,
					Count:      it.Count,
					UpdateTime: it.UpdateTime,
				}
			}
		}
	}
	if byStore := s.playerPurchases[uid]; byStore != nil {
		for sID, goodsMap := range byStore {
			newGoodsMap := make(map[int32]int32, len(goodsMap))
			for gID, cnt := range goodsMap {
				newGoodsMap[gID] = cnt
			}
			ws.purchases[sID] = newGoodsMap
		}
	}
	if taskBucket := s.playerTasks[uid]; taskBucket != nil {
		for tID, tp := range taskBucket {
			if tp != nil {
				ws.tasks[tID] = &model.PlayerTaskProgress{
					TaskID: tp.TaskID,
					Cur:    tp.Cur,
					Max:    tp.Max,
					State:  tp.State,
					Type:   tp.Type,
					Time:   tp.Time,
					Day:    tp.Day,
				}
			}
		}
	}
	if cSet := s.taskCounters[uid]; cSet != nil {
		for k, v := range cSet {
			ws.taskCounters[k] = v
		}
	}

	ws.mallExt = cloneMallExtState(s.mallExtStates[uid])
	if cycleKey != 0 {
		breakdown := ws.mallExt.PurchaseCycles[storeID]
		if breakdown == nil {
			breakdown = map[int32]int32{}
			ws.mallExt.PurchaseCycles[storeID] = breakdown
		}
		breakdown[goodsID] = cycleKey
	}

	ws.store = &Store{
		players:         map[int32]*model.Player{uid: &ws.player},
		playerItems:     map[int32]map[int32]*model.PlayerItem{uid: ws.items},
		playerPurchases: map[int32]map[int32]map[int32]int32{uid: ws.purchases},
		playerTasks:     map[int32]map[int32]*model.PlayerTaskProgress{uid: ws.tasks},
		taskCounters:    map[int32]taskCounterSet{uid: ws.taskCounters},
		mallExtStates:   map[int32]*MallExtState{uid: ws.mallExt},
		agUIDSource:     s,
		shutdown:        true,
	}
	ws.store.lastEquipUpdateTime.Store(s.equipUpdateTimeWatermark())
	ws.store.lastItemUpdateTime.Store(s.itemUpdateTimeWatermark())
	ws.store.lastSuperCatBallUpdateTime.Store(s.superCatBallUpdateTimeWatermark())
	ws.store.lastArmorGirlUpdateTime.Store(s.armorGirlUpdateTimeWatermark())
	return ws
}

// applyToSnapshot writes the staged core purchase domains into shard for SQLite encoding.
func (ws *stagedPurchaseWriteSet) applyToSnapshot(uid int32, shard *storeSnapshot) {
	shard.Players = map[int32]*model.Player{uid: &ws.player}
	shard.PlayerItems = map[int32]map[int32]*model.PlayerItem{uid: ws.items}
	shard.PlayerPurchases = map[int32]map[int32]map[int32]int32{uid: ws.purchases}
	shard.PlayerTasks = map[int32]map[int32]*model.PlayerTaskProgress{uid: ws.tasks}
	if stagedSnapCounters := ws.store.snapshotTaskCounters(); stagedSnapCounters != nil {
		shard.TaskCounters = map[int32]map[string]int32{uid: stagedSnapCounters[uid]}
	}
	shard.MallExtStates = map[int32]*MallExtState{uid: ws.mallExt}
	shard.LastItemUpdateTime = ws.store.itemUpdateTimeWatermark()
}

// publishLocked commits the staged core purchase domains into s under s.mu.Lock().
func (ws *stagedPurchaseWriteSet) publishLocked(s *Store, uid int32, p *model.Player) {
	*p = ws.player
	if s.playerItems == nil {
		s.playerItems = make(map[int32]map[int32]*model.PlayerItem)
	}
	s.playerItems[uid] = ws.items
	if s.playerPurchases == nil {
		s.playerPurchases = make(map[int32]map[int32]map[int32]int32)
	}
	s.playerPurchases[uid] = ws.purchases
	if s.playerTasks == nil {
		s.playerTasks = make(map[int32]map[int32]*model.PlayerTaskProgress)
	}
	s.playerTasks[uid] = ws.tasks
	if s.taskCounters == nil {
		s.taskCounters = make(map[int32]taskCounterSet)
	}
	s.taskCounters[uid] = ws.taskCounters
	if s.mallExtStates == nil {
		s.mallExtStates = make(map[int32]*MallExtState)
	}
	s.mallExtStates[uid] = ws.mallExt
	s.raiseEquipUpdateTimeWatermark(ws.store.equipUpdateTimeWatermark())
	s.raiseItemUpdateTimeWatermark(ws.store.itemUpdateTimeWatermark())
	s.raiseSuperCatBallUpdateTimeWatermark(ws.store.superCatBallUpdateTimeWatermark())
	s.raiseArmorGirlUpdateTimeWatermark(ws.store.armorGirlUpdateTimeWatermark())
}

// atomicShardStagePlan describes one staged single-shard write prepared under s.mu.
type atomicShardStagePlan struct {
	patch        func(shard *storeSnapshot)
	staleCheck   func() bool // optional extra optimistic check under s.mu.Lock() before commit
	commitLocked func()
}

const atomicShardTxMaxAttempts = 8

// runAtomicPlayerShardTx executes an optimistic single-shard atomic transaction
// following canonical lock order LockUID(uid)[outer] -> saveMu -> s.mu:
//   - Every attempt holds s.mu.RLock() while staging & encoding, releases s.mu before
//     SQLite disk I/O (never blocking server-wide reads/writes during disk I/O),
//     then acquires s.mu.Lock() and verifies playerWriteEpoch (plus optional staleCheck) before commit.
//   - Retries up to atomicShardTxMaxAttempts times with brief scheduling yield/backoff
//     outside s.mu so short in-memory writers can complete without ever holding s.mu across I/O.
//
// stageFn is always invoked with s.mu.RLock() held.
// Returning plan == nil terminates immediately without committing (business rejection).
// Returns (committed, storageErr).
func (s *Store) runAtomicPlayerShardTx(
	uid int32,
	logPrefix string,
	stageFn func(p *model.Player) *atomicShardStagePlan,
) (committed bool, storageErr bool) {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	snapshotPath := snapshotFile()
	_, globalStatErr := os.Stat(dbPathFor(snapshotPath))
	needGlobal := os.IsNotExist(globalStatErr)
	wroteDisk := false

	reconcileShardOnAbort := func() {
		if !wroteDisk {
			return
		}
		s.mu.RLock()
		_, liveShardEnc, errEnc := s.encodeStagedPlayerShardRLocked(uid, false, nil)
		s.mu.RUnlock()
		var reconcileErr error
		if errEnc != nil {
			reconcileErr = errEnc
		} else if liveShardEnc != nil {
			reconcileErr = writeStagedShardToDisk(logPrefix, snapshotPath, uid, false, nil, liveShardEnc)
		}
		if reconcileErr != nil {
			log.Printf("%s reconcile shard after abort failed for uid=%d: %v (marking dirty for debounced flush)", logPrefix, uid, reconcileErr)
			s.mu.Lock()
			s.markPlayerDirtyLocked(uid)
			s.saveDirtyLocked()
			s.mu.Unlock()
		}
	}

	for attempt := 0; attempt < atomicShardTxMaxAttempts; attempt++ {
		if attempt > 0 {
			runtime.Gosched()
			if attempt >= 2 {
				time.Sleep(time.Millisecond)
			}
		}

		s.mu.RLock()
		p := s.players[uid]
		startEpoch := s.playerWriteEpoch[uid]
		plan := stageFn(p)
		if plan == nil {
			s.mu.RUnlock()
			reconcileShardOnAbort()
			return false, false
		}

		globalEnc, shardEnc, errSnap := s.encodeStagedPlayerShardRLocked(uid, needGlobal, plan.patch)
		s.mu.RUnlock()
		if errSnap != nil {
			reconcileShardOnAbort()
			return false, true
		}

		if hook := s.atomicShardTxDiskHook; hook != nil {
			hook(attempt, uid)
		}

		if err := writeStagedShardToDisk(logPrefix, snapshotPath, uid, needGlobal, globalEnc, shardEnc); err != nil {
			reconcileShardOnAbort()
			return false, true
		}
		needGlobal = false
		wroteDisk = true

		s.mu.Lock()
		stale := s.players[uid] != p || s.playerWriteEpoch[uid] != startEpoch
		if !stale && plan.staleCheck != nil {
			stale = plan.staleCheck()
		}
		if stale {
			s.mu.Unlock()
			continue
		}

		plan.commitLocked()
		if s.playerWriteEpoch == nil {
			s.playerWriteEpoch = make(map[int32]uint64)
		}
		s.playerWriteEpoch[uid]++
		s.mu.Unlock()
		return true, false
	}
	reconcileShardOnAbort()
	return false, true
}
