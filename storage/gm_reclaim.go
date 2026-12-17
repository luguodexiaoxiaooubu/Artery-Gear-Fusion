package storage

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/model"
	"server/pb"
)

const (
	gmReclaimItemKindsLimit  = 128
	gmReclaimEquipsLimit     = 1000
	gmReclaimArmorGirlsLimit = 500
)

// GMReclaimItemRequest describes one currency or bag item to deduct or clear.
type GMReclaimItemRequest struct {
	ID       int32 `json:"id"`
	Count    int64 `json:"count"`
	ClearAll bool  `json:"clearAll,omitempty"`
}

// GMReclaimRequest is the atomic storage request for GM asset reclamation.
type GMReclaimRequest struct {
	UID            int32                  `json:"uid"`
	Items          []GMReclaimItemRequest `json:"items,omitempty"`
	EquipIDs       []int32                `json:"equipIds,omitempty"`
	ArmorGirlGUIDs []int32                `json:"armorGirlGuids,omitempty"`
	ForceLocked    bool                   `json:"forceLocked,omitempty"`
	ForceBusy      bool                   `json:"forceBusy,omitempty"`
	Reason         string                 `json:"reason"`
	RequestID      string                 `json:"requestId"`
}

type GMReclaimedItem struct {
	ID      int32 `json:"id"`
	Before  int64 `json:"before"`
	Removed int64 `json:"removed"`
	After   int64 `json:"after"`
}

type GMReclaimedEquip struct {
	ID       int32 `json:"id"`
	TableID  int32 `json:"tableId"`
	SuitID   int32 `json:"suitId"`
	Enhanced int32 `json:"enhanced"`
	WasAgID  int32 `json:"wasAgId,omitempty"`
}

type GMReclaimedArmorGirl struct {
	GUID    int32 `json:"guid"`
	TableID int32 `json:"tableId"`
	Level   int32 `json:"level"`
	Star    int32 `json:"star"`
}

// GMReclaimResult summarizes all assets removed by one atomic GM reclaim request.
type GMReclaimResult struct {
	Items         []GMReclaimedItem      `json:"items"`
	Equips        []GMReclaimedEquip     `json:"equips"`
	ArmorGirls    []GMReclaimedArmorGirl `json:"armorGirls"`
	LiveSyncReady bool                   `json:"liveSyncReady"`
}

func cloneGMReclaimResult(r GMReclaimResult) GMReclaimResult {
	r.Items = cloneSlice(r.Items)
	r.Equips = cloneSlice(r.Equips)
	r.ArmorGirls = cloneSlice(r.ArmorGirls)
	return r
}

func normalizeGMReclaimItems(raw []GMReclaimItemRequest) ([]GMReclaimItemRequest, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	byID := make(map[int32]GMReclaimItemRequest, len(raw))
	for _, item := range raw {
		if item.ID <= 0 {
			return nil, fmt.Errorf("%w：回收物品 ID 必须大于 0", ErrGMInvalidItem)
		}
		if !item.ClearAll && item.Count <= 0 {
			return nil, fmt.Errorf("%w：物品 %d 的回收数量必须大于 0（或勾选全部清零）", ErrGMInvalidItem, item.ID)
		}
		prev, ok := byID[item.ID]
		if !ok {
			byID[item.ID] = item
			continue
		}
		if prev.ClearAll || item.ClearAll {
			prev.ClearAll = true
			prev.Count = 0
		} else {
			prev.Count += item.Count
		}
		byID[item.ID] = prev
	}
	if len(byID) > gmReclaimItemKindsLimit {
		return nil, fmt.Errorf("%w：单次回收物品种类不得超过 %d 种", ErrGMInvalidItem, gmReclaimItemKindsLimit)
	}
	out := make([]GMReclaimItemRequest, 0, len(byID))
	for _, it := range byID {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func normalizeGMReclaimIDs(raw []int32, label string, limit int) ([]int32, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[int32]struct{}, len(raw))
	out := make([]int32, 0, len(raw))
	for _, id := range raw {
		if id <= 0 {
			return nil, fmt.Errorf("%w：%s ID 必须大于 0", ErrGMInvalidItem, label)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) > limit {
		return nil, fmt.Errorf("%w：单次回收%s不得超过 %d 个", ErrGMInvalidItem, label, limit)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func gmReclaimFingerprint(uid int32, reqID, reason string, items []GMReclaimItemRequest, equips, girls []int32, forceLocked, forceBusy bool) string {
	var b strings.Builder
	for _, it := range items {
		fmt.Fprintf(&b, "I:%d:%d:%t;", it.ID, it.Count, it.ClearAll)
	}
	for _, id := range equips {
		fmt.Fprintf(&b, "E:%d;", id)
	}
	for _, id := range girls {
		fmt.Fprintf(&b, "G:%d;", id)
	}
	fmt.Fprintf(&b, "FL:%t;FB:%t", forceLocked, forceBusy)
	return gmFingerprint("reclaim", strconv.Itoa(int(uid)), reqID, reason, b.String())
}

// ReclaimGMPlayerAssets atomically validates and removes selected currencies, bag items,
// equipments, and/or ArmorGirls for a player inside one write lock + GM receipt boundary.
// All validation happens before any state mutation so errors leave the save untouched.
func (s *Store) ReclaimGMPlayerAssets(req GMReclaimRequest) (GMReclaimResult, bool, error) {
	var empty GMReclaimResult
	if s == nil {
		return empty, false, ErrGMInvalidMutation
	}
	if req.UID <= 0 {
		return empty, false, ErrGMPlayerNotFound
	}
	requestID := strings.TrimSpace(req.RequestID)
	reason := strings.TrimSpace(req.Reason)
	if requestID == "" || reason == "" {
		return empty, false, fmt.Errorf("%w：reason 和 requestId 不能为空", ErrGMInvalidMutation)
	}
	items, err := normalizeGMReclaimItems(req.Items)
	if err != nil {
		return empty, false, err
	}
	equipIDs, err := normalizeGMReclaimIDs(req.EquipIDs, "装备", gmReclaimEquipsLimit)
	if err != nil {
		return empty, false, err
	}
	girlGUIDs, err := normalizeGMReclaimIDs(req.ArmorGirlGUIDs, "战姬", gmReclaimArmorGirlsLimit)
	if err != nil {
		return empty, false, err
	}
	if len(items) == 0 && len(equipIDs) == 0 && len(girlGUIDs) == 0 {
		return empty, false, fmt.Errorf("%w：请至少选择一项要回收的物品、货币、装备或战姬", ErrGMInvalidItem)
	}

	fp := gmReclaimFingerprint(req.UID, requestID, reason, items, equipIDs, girlGUIDs, req.ForceLocked, req.ForceBusy)

	s.gmMu.Lock()
	defer s.gmMu.Unlock()
	key := "reclaim:" + requestID
	if receipt, ok, err := s.lookupGMReceiptLocked(key, fp); err != nil {
		return empty, false, err
	} else if ok {
		return receipt.Reclaim, true, nil
	}

	now := time.Now().Unix()
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.players[req.UID] == nil {
		return empty, false, ErrGMPlayerNotFound
	}

	// -------- Phase 1: Full pre-flight validation (zero mutation on any error) --------
	girlDropSet := make(map[int32]bool, len(girlGUIDs))
	girlTargets := make([]*model.ArmorGirl, 0, len(girlGUIDs))
	if len(girlGUIDs) > 0 {
		totalAGs := 0
		for _, ag := range s.playerArmorGirls[req.UID] {
			if ag != nil {
				totalAGs++
			}
		}
		for _, g := range girlGUIDs {
			ag, ok := s.findPlayerArmorGirlLocked(req.UID, g)
			if !ok || ag == nil {
				return empty, false, fmt.Errorf("%w：战姬 GUID %d 不存在", ErrGMInvalidMutation, g)
			}
			if ag.IsLock && !req.ForceLocked {
				return empty, false, fmt.Errorf("%w：战姬 GUID %d 已锁定，如需强制回收请勾选「包含已锁定目标」", ErrGMInvalidMutation, g)
			}
			if s.isArmorGirlInActiveExpeditionLocked(req.UID, g) {
				return empty, false, fmt.Errorf("%w：战姬 GUID %d 正在执行远征任务，请先在游戏内结算或撤回远征后再回收", ErrGMInvalidMutation, g)
			}
			if !req.ForceBusy {
				if len(WornEquipIDsFrom(s.playerEquips[req.UID], g)) > 0 {
					return empty, false, fmt.Errorf("%w：战姬 GUID %d 仍穿戴着装备，如需自动卸装并回收请勾选「强行卸装/退编」", ErrGMInvalidMutation, g)
				}
				if s.armorGirlHomeRoomIDLocked(req.UID, g) > 0 {
					return empty, false, fmt.Errorf("%w：战姬 GUID %d 正在母舰房间中，如需强制回收请勾选「强行卸装/退编」", ErrGMInvalidMutation, g)
				}
				if s.isArmorGirlInPVPDefendLocked(req.UID, g) {
					return empty, false, fmt.Errorf("%w：战姬 GUID %d 在演习防守阵容中，如需强制回收请勾选「强行卸装/退编」", ErrGMInvalidMutation, g)
				}
			}
			girlDropSet[g] = true
			girlTargets = append(girlTargets, ag)
		}
		if totalAGs-len(girlTargets) < 1 {
			return empty, false, fmt.Errorf("%w：至少需要为玩家保留 1 名战姬，防止账号异常", ErrGMInvalidMutation)
		}
	}

	equipByID := make(map[int32]*model.PlayerEquip, len(s.playerEquips[req.UID]))
	for _, eq := range s.playerEquips[req.UID] {
		if eq != nil && eq.ID > 0 {
			equipByID[eq.ID] = eq
		}
	}
	equipDropSet := make(map[int32]bool, len(equipIDs))
	equipTargets := make([]*model.PlayerEquip, 0, len(equipIDs))
	for _, eid := range equipIDs {
		eq := equipByID[eid]
		if eq == nil {
			return empty, false, fmt.Errorf("%w：装备 ID %d 不存在", ErrGMInvalidMutation, eid)
		}
		if eq.IsLock && !req.ForceLocked {
			return empty, false, fmt.Errorf("%w：装备 ID %d 已锁定，如需强制回收请勾选「包含已锁定目标」", ErrGMInvalidMutation, eid)
		}
		if eq.AgID > 0 && !req.ForceBusy {
			return empty, false, fmt.Errorf("%w：装备 ID %d 正由战姬 GUID %d 穿戴，如需强行卸下并回收请勾选「强行卸装/退编」", ErrGMInvalidMutation, eid, eq.AgID)
		}
		equipDropSet[eid] = true
		equipTargets = append(equipTargets, eq)
	}

	type plannedItem struct {
		id      int32
		before  int64
		removed int64
		after   int64
	}
	plannedItems := make([]plannedItem, 0, len(items))
	for _, it := range items {
		before := s.currencyBalanceAtLocked(req.UID, it.ID, now)
		if before <= 0 {
			continue
		}
		deduct := it.Count
		if it.ClearAll || deduct > before {
			deduct = before
		}
		if deduct <= 0 {
			continue
		}
		plannedItems = append(plannedItems, plannedItem{
			id:      it.ID,
			before:  before,
			removed: deduct,
			after:   before - deduct,
		})
	}

	if len(plannedItems) == 0 && len(equipTargets) == 0 && len(girlTargets) == 0 {
		return empty, false, fmt.Errorf("%w：未找到可回收的资产（选中项当前数量均为 0）", ErrGMInvalidMutation)
	}

	// -------- Phase 2: Commit validated mutations atomically --------
	result := GMReclaimResult{
		Items:      make([]GMReclaimedItem, 0, len(plannedItems)),
		Equips:     make([]GMReclaimedEquip, 0, len(equipTargets)),
		ArmorGirls: make([]GMReclaimedArmorGirl, 0, len(girlTargets)),
	}

	liveSyncDirty := false
	reclaimedBagItemIDs := make([]int32, 0, len(plannedItems))

	for _, pi := range plannedItems {
		if !s.deductCurrencyAtLocked(req.UID, pi.id, pi.removed, now) {
			// Should be unreachable after Phase 1 balance check; fail safely if ever triggered.
			return empty, false, fmt.Errorf("%w：扣减资产 %d 失败", ErrGMInvalidMutation, pi.id)
		}
		after := s.currencyBalanceAtLocked(req.UID, pi.id, now)
		result.Items = append(result.Items, GMReclaimedItem{
			ID:      pi.id,
			Before:  pi.before,
			Removed: pi.before - after,
			After:   after,
		})
		liveSyncDirty = true
		if !isFirstClassAccountCurrency(pi.id) {
			reclaimedBagItemIDs = append(reclaimedBagItemIDs, pi.id)
		}
	}

	// Remove ArmorGirls and scrub all cross-references (equips, catballs, weapons, formations, DIY, home, PVP).
	if len(girlTargets) > 0 {
		s.migrateSuperCatBallsLocked(req.UID)
		ballByID := s.playerSuperCatBalls[req.UID]
		kept := make([]*model.ArmorGirl, 0, len(s.playerArmorGirls[req.UID]))
		removedTables := make(map[int32]bool, len(girlTargets))
		for _, ag := range s.playerArmorGirls[req.UID] {
			if ag != nil && girlDropSet[ag.GUID] {
				removedTables[ag.TableID] = true
				s.unbindSuperCatBallOfAGLocked(ballByID, ag)
				if wBucket := s.playerArmorGirlWeapons[req.UID]; wBucket != nil {
					delete(wBucket, ag.GUID)
				}
				result.ArmorGirls = append(result.ArmorGirls, GMReclaimedArmorGirl{
					GUID:    ag.GUID,
					TableID: ag.TableID,
					Level:   ag.Level,
					Star:    ag.Star,
				})
				continue
			}
			kept = append(kept, ag)
		}
		s.playerArmorGirls[req.UID] = kept

		if equips := s.playerEquips[req.UID]; len(equips) > 0 {
			for i, pe := range equips {
				if pe != nil && girlDropSet[pe.AgID] {
					cp := *pe
					cp.AgID = 0
					cp.UpdateTime = s.nextItemUpdateTimeLocked()
					equips[i] = &cp
				}
			}
		}
		for _, f := range s.playerFormations[req.UID] {
			if f == nil {
				continue
			}
			for i, assist := range f.Assist {
				if girlDropSet[assist] {
					f.Assist[i] = 0
				}
			}
		}
		s.clearFormationRefsLocked(req.UID, girlDropSet, removedTables)
	}

	// Remove Equips and scrub worn references + equip preinstall slots.
	if len(equipTargets) > 0 {
		affectedAGs := make(map[int32]bool)
		for _, eq := range equipTargets {
			result.Equips = append(result.Equips, GMReclaimedEquip{
				ID:       eq.ID,
				TableID:  eq.TableID,
				SuitID:   eq.SuitID,
				Enhanced: eq.Enhanced,
				WasAgID:  eq.AgID,
			})
			if eq.AgID > 0 && !girlDropSet[eq.AgID] {
				affectedAGs[eq.AgID] = true
			}
		}
		s.playerEquips[req.UID] = removeEquipsLocked(s.playerEquips[req.UID], equipIDs)

		// Clean worn equip slot references and recalculate combat on affected surviving ArmorGirls.
		if len(affectedAGs) > 0 {
			for _, ag := range s.playerArmorGirls[req.UID] {
				if ag == nil || !affectedAGs[ag.GUID] {
					continue
				}
				for i, wornID := range ag.Equips {
					if equipDropSet[wornID] {
						ag.Equips[i] = 0
					}
				}
				ag.UpdateTime = s.nextItemUpdateTimeLocked()
				s.refreshCombatLocked(ag)
				liveSyncDirty = true
			}
		}
		// Clean references in equip preinstall presets.
		for _, preset := range s.playerEquipPreinstalls[req.UID] {
			if preset == nil {
				continue
			}
			for i, eqID := range preset.Equips {
				if equipDropSet[eqID] {
					preset.Equips[i] = 0
				}
			}
		}
	}

	s.savePlayerLocked(req.UID)

	var rev uint64
	if liveSyncDirty {
		rev = s.incrementGMRewardRevisionLocked(req.UID)
		if len(reclaimedBagItemIDs) > 0 {
			if s.gmRewardItemIDs == nil {
				s.gmRewardItemIDs = make(map[int32]map[int32]struct{})
			}
			tracked := s.gmRewardItemIDs[req.UID]
			if tracked == nil {
				tracked = make(map[int32]struct{})
			}
			for _, id := range reclaimedBagItemIDs {
				tracked[id] = struct{}{}
			}
			s.gmRewardItemIDs[req.UID] = tracked
		}
		result.LiveSyncReady = true
	}

	s.rememberGMReceiptLocked(key, gmReceipt{
		Kind:        "reclaim",
		Fingerprint: fp,
		Reclaim:     cloneGMReclaimResult(result),
		UID:         req.UID,
		Revision:    rev,
		CreatedAt:   time.Now(),
	})
	return cloneGMReclaimResult(result), false, nil
}

func isFirstClassAccountCurrency(defID int32) bool {
	switch defID {
	case pb.CoinGold, pb.CoinDiamond, pb.CoinVDiamond, pb.CoinStrength, pb.CoinResearchTicket, pb.CoinSkipTicket:
		return true
	default:
		return false
	}
}
