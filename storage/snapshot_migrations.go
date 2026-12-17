package storage

// 存量存档一次性幂等迁移与水位归一化（由 snapshot.go 拆分）

import (
	"fmt"
	"log"
	"sort"
	"strconv"
	"time"

	"server/config"
	"server/model"
)

func parseUpdateTimeInt64(raw string) int64 {
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// normalizeIDWatermarksLocked raises every persistent allocator above both its
// saved counter and every ID observed in the merged global/shard snapshots.
// Caller must hold s.mu.
func (s *Store) normalizeIDWatermarksLocked(snaps ...*storeSnapshot) bool {
	nextUID := s.loadNextUID()
	nextAGUID := s.loadNextAGUID()
	nextTempUID := s.loadNextTempUID()
	nextSuperCatBallID := s.loadNextSuperCatBallID()
	nextGuildID := s.loadNextGuildID()

	raiseAfterID := func(have *int32, id int32) {
		if id > 0 && *have <= id {
			*have = id + 1
		}
	}
	raiseAllocator := func(have *int32, next int32) {
		if next > *have {
			*have = next
		}
	}

	var maxEquipUT, maxItemUT, maxSuperCatUT, maxAGUT int64
	raiseMax := func(dst *int64, v int64) {
		if v > *dst {
			*dst = v
		}
	}

	for _, snap := range snaps {
		if snap == nil {
			continue
		}
		for uid := range collectSnapshotUIDs(snap) {
			raiseAfterID(&nextUID, uid)
		}
		for _, list := range snap.PlayerArmorGirls {
			for _, ag := range list {
				if ag != nil {
					raiseAfterID(&nextAGUID, ag.GUID)
					raiseMax(&maxAGUT, parseUpdateTimeInt64(ag.UpdateTime))
				}
			}
		}
		for _, list := range snap.PlayerEquips {
			for _, e := range list {
				if e != nil {
					raiseMax(&maxEquipUT, parseUpdateTimeInt64(e.UpdateTime))
				}
			}
		}
		for _, bucket := range snap.PlayerItems {
			for _, it := range bucket {
				if it != nil {
					raiseMax(&maxItemUT, parseUpdateTimeInt64(it.UpdateTime))
				}
			}
		}
		for _, bucket := range snap.PlayerSuperCatBalls {
			for id, scb := range bucket {
				raiseAfterID(&nextSuperCatBallID, id)
				if scb != nil {
					raiseMax(&maxSuperCatUT, parseUpdateTimeInt64(scb.UpdateTime))
				}
			}
		}
		for guildID := range snap.Guilds {
			raiseAfterID(&nextGuildID, guildID)
		}
		raiseAllocator(&nextUID, snap.NextUID)
		raiseAllocator(&nextAGUID, snap.NextAGUID)
		raiseAllocator(&nextTempUID, snap.NextTempUID)
		raiseAllocator(&nextSuperCatBallID, snap.NextSuperCatBallID)
		raiseAllocator(&nextGuildID, snap.NextGuildID)
		raiseMax(&maxEquipUT, snap.LastEquipUpdateTime)
		raiseMax(&maxItemUT, snap.LastItemUpdateTime)
		raiseMax(&maxSuperCatUT, snap.LastSuperCatBallUpdateTime)
		raiseMax(&maxAGUT, snap.LastArmorGirlUpdateTime)
	}
	for _, list := range s.playerArmorGirls {
		for _, ag := range list {
			if ag != nil {
				raiseMax(&maxAGUT, parseUpdateTimeInt64(ag.UpdateTime))
			}
		}
	}
	for _, list := range s.playerEquips {
		for _, e := range list {
			if e != nil {
				raiseMax(&maxEquipUT, parseUpdateTimeInt64(e.UpdateTime))
			}
		}
	}
	for _, bucket := range s.playerItems {
		for _, it := range bucket {
			if it != nil {
				raiseMax(&maxItemUT, parseUpdateTimeInt64(it.UpdateTime))
			}
		}
	}
	for _, bucket := range s.playerSuperCatBalls {
		for _, scb := range bucket {
			if scb != nil {
				raiseMax(&maxSuperCatUT, parseUpdateTimeInt64(scb.UpdateTime))
			}
		}
	}
	for _, session := range s.tempSessions {
		if session != nil {
			raiseAfterID(&nextTempUID, session.TempUID)
		}
	}
	if nextTempUID < 900000001 {
		nextTempUID = 900000001
	}
	if nextSuperCatBallID < 1 {
		nextSuperCatBallID = 1
	}
	if nextGuildID < 1 {
		nextGuildID = 1
	}

	changed := nextUID != s.loadNextUID() ||
		nextAGUID != s.loadNextAGUID() ||
		nextTempUID != s.loadNextTempUID() ||
		nextSuperCatBallID != s.loadNextSuperCatBallID() ||
		nextGuildID != s.loadNextGuildID()
	s.storeNextUID(nextUID)
	s.storeNextAGUID(nextAGUID)
	s.storeNextTempUID(nextTempUID)
	s.storeNextSuperCatBallID(nextSuperCatBallID)
	s.storeNextGuildID(nextGuildID)

	equipChanged := s.raiseEquipUpdateTimeWatermark(maxEquipUT)
	itemChanged := s.raiseItemUpdateTimeWatermark(maxItemUT)
	superCatChanged := s.raiseSuperCatBallUpdateTimeWatermark(maxSuperCatUT)
	agChanged := s.raiseArmorGirlUpdateTimeWatermark(maxAGUT)
	if equipChanged || itemChanged || superCatChanged || agChanged {
		changed = true
	}
	return changed
}

// applyArmorGirlRankSeedResetLocked 执行 Task-Fix-01 的一次性存量迁移：
// 把历史遗留的种子值 rank==1 归 0，并在成功后持久化标记。
//
// 为什么需要：修复前 store/gacha/pve_settle_drops 三处创建点把新战姬写成 Rank=1，
// 存量存档里因此积压了大量「凭空点亮第 1 格数据链」的战姬。归零本身无损
// （修复前 4015 恒回 4004，不存在真实升链成果，见 armorgirl_rank.go 文件头）。
//
// 为什么必须只跑一次：修复后玩家能合法升到 rank 1，若无条件重跑，每次冷启动
// 都会把这份合法成果抹平。故用 s.rankSeedReset 持久化标记做一次性门控
// （AUDIT 5.2「按版本号一次性迁移」口径）。
//
// Callers must hold s.mu.
func (s *Store) applyArmorGirlRankSeedResetLocked() {
	if s.rankSeedReset {
		return
	}
	var fixed int
	for uid, list := range s.playerArmorGirls {
		uidFixed := false
		for _, ag := range list {
			if ArmorGirlRankSeedReset(ag) {
				fixed++
				uidFixed = true
			}
		}
		if uidFixed {
			s.markPlayerDirtyLocked(uid)
		}
	}
	s.rankSeedReset = true
	// 无论是否修正都置位并落盘：标记本身也要持久化，否则下次启动会重跑。
	s.saveGlobalLocked()
	if fixed > 0 {
		log.Printf("[STORE] 存量数据链 rank 一次性迁移完成：修正 %d 只战姬（种子值 1 -> 0），累计 %d",
			fixed, ArmorGirlRankNormalizeCount())
	}
}

// applyStarterLockNormalizedLocked 执行初始战姬（妮欧 10000001 / 布鲁 10000011）默认锁的
// 一次性存量清洗并持久化标记。已标记账号或已迁移全局库一律跳过，确保玩家主动上锁后
// 重启服务端不会再被清零。Callers must hold s.mu.
func (s *Store) applyStarterLockNormalizedLocked() {
	if s.starterLockNormalized {
		return
	}
	var fixed int
	for uid, list := range s.playerArmorGirls {
		p := s.players[uid]
		if p != nil && p.StarterLockNormalized {
			continue
		}
		uidChanged := false
		for _, ag := range list {
			if NormalizeArmorGirlLock(ag) {
				fixed++
				uidChanged = true
			}
		}
		if p != nil && !p.StarterLockNormalized {
			p.StarterLockNormalized = true
			uidChanged = true
		}
		if uidChanged {
			s.markPlayerDirtyLocked(uid)
		}
	}
	for uid, p := range s.players {
		if p != nil && !p.StarterLockNormalized {
			p.StarterLockNormalized = true
			s.markPlayerDirtyLocked(uid)
		}
	}
	s.starterLockNormalized = true
	s.saveGlobalLocked()
	if fixed > 0 {
		log.Printf("[STORE] 初始战姬锁定状态一次性迁移完成：修正 %d 只遗留种子战姬，累计 %d",
			fixed, ArmorGirlLockNormalizeCount())
	}
}

// migrateLegacyStonesLocked 把旧 stones 账本一次性并入 items 权威账本。
//
// t19/t30/t80 语义（stone_items_unify_t19_test.go）：
//   - 重叠 id：items 权威，stones 不得累加，只清 stones 条目；
//   - 仅存在于 stones 的 id：数量搬入 items（权威账本），再清 stones；
//   - 幂等：迁移是「文件 → 内存」的确定性映射，重复冷加载结果一致；
//   - 账号隔离：逐 uid 处理，不跨账号合并。
//
// SQLite 路径下玩家 stones/items 来自分片（shard.go:718/721），因此 Load 必须在
// 合并全部 shard 之后再调用一次本方法；applySnapshotLocked 内的调用只覆盖旧 JSON 路径。
// Callers must hold s.mu.
func (s *Store) migrateLegacyStonesLocked() {
	if s.playerStones == nil || len(s.playerStones) == 0 {
		return
	}
	if s.playerItems == nil {
		s.playerItems = make(map[int32]map[int32]*model.PlayerItem)
	}
	nowMS := fmt.Sprintf("%d", time.Now().UnixMilli())
	for uid, stones := range s.playerStones {
		if len(stones) == 0 {
			continue
		}
		bucket := s.playerItems[uid]
		if bucket == nil {
			bucket = make(map[int32]*model.PlayerItem)
			s.playerItems[uid] = bucket
		}
		uidChanged := false
		for id, n := range stones {
			if n <= 0 {
				delete(stones, id)
				uidChanged = true
				continue
			}
			if _, dup := bucket[id]; !dup {
				bucket[id] = &model.PlayerItem{ID: id, Count: n, UpdateTime: nowMS}
			}
			delete(stones, id)
			uidChanged = true
		}
		if uidChanged {
			s.markPlayerDirtyLocked(uid)
		}
	}
}

// RunDeferredPostLoadConfigRepairs executes config-dependent normalizations that were
// deferred during Store.Load() because ConfigManager was not loaded yet. Only UIDs
// queued during Load are scanned, only actually mutated UIDs are marked dirty and
// scheduled for incremental persistence, and the queue is cleared afterwards.
func (s *Store) RunDeferredPostLoadConfigRepairs(cfg *config.ConfigManager) int {
	if s == nil {
		return 0
	}
	if cfg == nil {
		cfg = config.PeekLoadedConfigManager()
	}
	if cfg == nil || !cfg.IsLoaded() {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.deferredConfigRepairUIDs) == 0 {
		return 0
	}
	uids := make([]int32, 0, len(s.deferredConfigRepairUIDs))
	for uid := range s.deferredConfigRepairUIDs {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	fixedUIDs := 0
	for _, uid := range uids {
		uidChanged := false
		for _, e := range s.playerEquips[uid] {
			if NormalizeEquipSuitID(e, cfg) {
				uidChanged = true
			}
			if NormalizeEquipMainAttrs(e, cfg) {
				uidChanged = true
			}
			if NormalizeEquipExtraQuality(e, cfg) {
				uidChanged = true
			}
			if normalizeEquipSubAttrLocksWithConfig(e, cfg) {
				uidChanged = true
			}
		}
		if p := s.players[uid]; p != nil {
			if normalizePlayerLevelExpWithConfigLocked(p, cfg) {
				uidChanged = true
			}
			if p.PendingRemouldEquip != nil && normalizeEquipSubAttrLocksWithConfig(p.PendingRemouldEquip, cfg) {
				uidChanged = true
			}
		}
		if _, hasPrestige := s.playerPrestiges[uid]; hasPrestige {
			// PowerLimitBonus is derived (json:"-"), so syncing memory does not dirty the shard.
			s.syncPlayerPowerBonusLocked(uid)
		}
		if uidChanged {
			fixedUIDs++
			s.markPlayerDirtyLocked(uid)
		}
	}
	s.deferredConfigRepairUIDs = make(map[int32]struct{})
	if fixedUIDs > 0 {
		s.saveDirtyLocked()
		log.Printf("[STORE] 延迟配表修复完成：修正 %d 个玩家分片", fixedUIDs)
	}
	return fixedUIDs
}
