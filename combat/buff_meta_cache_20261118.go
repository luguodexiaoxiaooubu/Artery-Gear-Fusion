package combat

import (
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"server/config"
)

type buffStateMeta struct {
	cfg               *config.BuffStateConfig
	influence         int32
	typ               int32
	itemShow          int32
	isReflection      bool
	isOverheat        bool
	isUnchanging      bool
	isDamageReduction bool
	isShield          bool
	isDisplayable     bool
}

type buffMetaSnapshot struct {
	mgr         *config.ConfigManager
	epoch       [4]uintptr
	byID        map[int32]buffStateMeta
	byItemShow  map[int32][]int32
	overheatIDs map[int32]bool
}

var (
	primaryBuffMetaSnap atomic.Pointer[buffMetaSnapshot]
	otherBuffMetaSnaps  sync.Map // *config.ConfigManager -> *buffMetaSnapshot
	buffMetaBuildMu     sync.Mutex
)

func getBuffMetaSnapshot(mgr *config.ConfigManager) *buffMetaSnapshot {
	if mgr == nil || !mgr.IsLoaded() {
		return nil
	}
	epoch := mgr.BuffStateCacheEpoch()
	if snap := primaryBuffMetaSnap.Load(); snap != nil && snap.mgr == mgr && snap.epoch == epoch {
		return snap
	}
	if v, ok := otherBuffMetaSnaps.Load(mgr); ok {
		if snap := v.(*buffMetaSnapshot); snap != nil && snap.epoch == epoch {
			return snap
		}
	}
	buffMetaBuildMu.Lock()
	defer buffMetaBuildMu.Unlock()
	epoch = mgr.BuffStateCacheEpoch()
	if snap := primaryBuffMetaSnap.Load(); snap != nil && snap.mgr == mgr && snap.epoch == epoch {
		return snap
	}
	if v, ok := otherBuffMetaSnaps.Load(mgr); ok {
		if snap := v.(*buffMetaSnapshot); snap != nil && snap.epoch == epoch {
			return snap
		}
	}
	snap := buildBuffMetaSnapshot(mgr)
	snap.epoch = epoch
	if cur := primaryBuffMetaSnap.Load(); cur == nil || cur.mgr == mgr {
		primaryBuffMetaSnap.Store(snap)
	} else {
		otherBuffMetaSnaps.Store(mgr, snap)
	}
	return snap
}

func buildBuffMetaSnapshot(mgr *config.ConfigManager) *buffMetaSnapshot {
	ids := mgr.AllBuffStateIDs()
	snap := &buffMetaSnapshot{
		mgr:         mgr,
		byID:        make(map[int32]buffStateMeta, len(ids)),
		byItemShow:  make(map[int32][]int32, len(ids)/2+16),
		overheatIDs: make(map[int32]bool, 8),
	}
	for _, id := range ids {
		st, ok := mgr.GetBuffState(id)
		if !ok || st == nil {
			continue
		}
		isShield := st.Influence == BuffInfluenceShield
		isReflect := st.Influence == buffInfluenceReflect ||
			st.Influence == buffInfluenceDamageReflect ||
			(st.Influence == buffInfluenceMixed20001 && st.ItemShow == buffItemShowReflection && st.Icon == buffIconReflection)
		isOverheat := st.ItemShow == overheatItemShow
		if isOverheat {
			snap.overheatIDs[id] = true
		}
		isUnchanging := false
		if strings.HasSuffix(strings.ToLower(st.Icon), "_unchanging") {
			isUnchanging = true
		} else if isShield {
			isUnchanging = false
		} else if st.Type == 0 || st.Type == 3 {
			isUnchanging = true
		} else if st.Influence == 20 || st.Influence == 21 || st.Influence == 22 ||
			st.Influence == 5997 || st.Influence == buffStateInfluenceGospel {
			isUnchanging = true
		}
		isDisplayable := st.ItemShow > 0 && strings.TrimSpace(st.Icon) != ""
		if isDisplayable {
			if exists, loaded := mgr.HasItemShow(st.ItemShow); loaded && !exists {
				isDisplayable = false
			}
		}
		snap.byID[id] = buffStateMeta{
			cfg:               st,
			influence:         st.Influence,
			typ:               st.Type,
			itemShow:          st.ItemShow,
			isReflection:      isReflect,
			isOverheat:        isOverheat,
			isUnchanging:      isUnchanging,
			isDamageReduction: st.ItemShow == buffItemShowDamageReduction,
			isShield:          isShield,
			isDisplayable:     isDisplayable,
		}
		if st.ItemShow != 0 {
			snap.byItemShow[st.ItemShow] = append(snap.byItemShow[st.ItemShow], id)
		}
	}
	for itemShow, list := range snap.byItemShow {
		if len(list) > 1 {
			sort.Slice(list, func(i, j int) bool { return list[i] < list[j] })
			snap.byItemShow[itemShow] = list
		}
	}
	return snap
}

func cachedBuffStateMeta(mgr *config.ConfigManager, stateID int32) (buffStateMeta, bool) {
	if stateID == 0 || mgr == nil {
		return buffStateMeta{}, false
	}
	if snap := getBuffMetaSnapshot(mgr); snap != nil {
		m, ok := snap.byID[stateID]
		return m, ok
	}
	st, ok := mgr.GetBuffState(stateID)
	if !ok || st == nil {
		return buffStateMeta{}, false
	}
	isShield := st.Influence == BuffInfluenceShield
	isReflect := st.Influence == buffInfluenceReflect ||
		st.Influence == buffInfluenceDamageReflect ||
		(st.Influence == buffInfluenceMixed20001 && st.ItemShow == buffItemShowReflection && st.Icon == buffIconReflection)
	isUnchanging := false
	if strings.HasSuffix(strings.ToLower(st.Icon), "_unchanging") {
		isUnchanging = true
	} else if !isShield && (st.Type == 0 || st.Type == 3 ||
		st.Influence == 20 || st.Influence == 21 || st.Influence == 22 ||
		st.Influence == 5997 || st.Influence == buffStateInfluenceGospel) {
		isUnchanging = true
	}
	isDisplayable := st.ItemShow > 0 && strings.TrimSpace(st.Icon) != ""
	if isDisplayable {
		if exists, loaded := mgr.HasItemShow(st.ItemShow); loaded && !exists {
			isDisplayable = false
		}
	}
	return buffStateMeta{
		cfg:               st,
		influence:         st.Influence,
		typ:               st.Type,
		itemShow:          st.ItemShow,
		isReflection:      isReflect,
		isOverheat:        st.ItemShow == overheatItemShow,
		isUnchanging:      isUnchanging,
		isDamageReduction: st.ItemShow == buffItemShowDamageReduction,
		isShield:          isShield,
		isDisplayable:     isDisplayable,
	}, true
}

func cachedBuffStateConfig(mgr *config.ConfigManager, stateID int32) (*config.BuffStateConfig, bool) {
	if m, ok := cachedBuffStateMeta(mgr, stateID); ok && m.cfg != nil {
		return m.cfg, true
	}
	return nil, false
}

func cachedBuffStateIDsForItemShow(mgr *config.ConfigManager, itemShow int32) []int32 {
	if mgr == nil || itemShow == 0 {
		return nil
	}
	if snap := getBuffMetaSnapshot(mgr); snap != nil {
		return snap.byItemShow[itemShow]
	}
	return mgr.BuffStateIDsForItemShow(itemShow)
}
