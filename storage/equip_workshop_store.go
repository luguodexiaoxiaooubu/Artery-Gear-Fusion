package storage

import (
	"sort"
	"strconv"
	"time"

	"server/model"
	"server/pb"
)

type WorkshopCost struct {
	ItemID int32
	Count  int32
}

type WorkshopFailure int32

const (
	WorkshopOK WorkshopFailure = iota
	WorkshopPlayerMissing
	WorkshopEquipMissing
	WorkshopPendingChoice
	WorkshopResourcesMissing
	WorkshopEnergyMissing
	WorkshopInvalid
	WorkshopStaleEquip
	WorkshopLocked
	WorkshopOnGirl
)

func cloneWorkshopEquip(e *model.PlayerEquip) *model.PlayerEquip {
	if e == nil {
		return nil
	}
	out := *e
	if e.MainAttrs != nil {
		main := *e.MainAttrs
		out.MainAttrs = &main
	}
	out.ExtraAttrs = append([]model.EquipSubAttr(nil), e.ExtraAttrs...)
	return &out
}

func (s *Store) EquipWorkshopSnapshot(uid, equipID int32) (*model.PlayerEquip, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, equip := range s.playerEquips[uid] {
		if equip != nil && equip.ID == equipID {
			return cloneWorkshopEquip(equip), true
		}
	}
	return nil, false
}

func (s *Store) EquipRemouldState(uid, equipID int32) (*model.PlayerEquip, *model.PlayerEquip, int32, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	player := s.players[uid]
	if player == nil {
		return nil, nil, 0, false
	}
	var current *model.PlayerEquip
	for _, equip := range s.playerEquips[uid] {
		if equip != nil && equip.ID == equipID {
			current = cloneWorkshopEquip(equip)
			break
		}
	}
	if current == nil {
		return nil, nil, player.EquipRemouldEnergy, false
	}
	var pending *model.PlayerEquip
	if player.PendingRemouldEquip != nil && player.PendingRemouldEquip.ID == equipID {
		pending = cloneWorkshopEquip(player.PendingRemouldEquip)
	}
	return current, pending, player.EquipRemouldEnergy, true
}

func (s *Store) EquipRemouldEnergy(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if p := s.players[uid]; p != nil {
		return p.EquipRemouldEnergy
	}
	return 0
}

// PendingRemouldSnapshot 返回玩家当前未决重塑装备的深拷贝快照；无未决重塑或目标装备已不存在时返回 nil。
func (s *Store) PendingRemouldSnapshot(uid int32) *model.PlayerEquip {
	s.mu.RLock()
	defer s.mu.RUnlock()
	player := s.players[uid]
	if player == nil || player.PendingRemouldEquip == nil {
		return nil
	}
	if !equipExistsLocked(s.playerEquips[uid], player.PendingRemouldEquip.ID) {
		return nil
	}
	return cloneWorkshopEquip(player.PendingRemouldEquip)
}

func isPendingRemouldEquipLocked(player *model.Player, equipID int32) bool {
	return player != nil && player.PendingRemouldEquip != nil && equipID > 0 && player.PendingRemouldEquip.ID == equipID
}

func syncPendingRemouldUpdateTimeLocked(player *model.Player, equipID int32, updateTime string) {
	if isPendingRemouldEquipLocked(player, equipID) {
		player.PendingRemouldEquip.UpdateTime = updateTime
	}
}

func (s *Store) equipBagSizeLocked(uid int32) int32 {
	if p := s.players[uid]; p != nil && p.EquipBagSize > 0 {
		return p.EquipBagSize
	}
	return 400
}

func (s *Store) EquipBagSize(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.equipBagSizeLocked(uid)
}

func workshopCurrency(id int32) bool {
	return id == pb.CoinGold || id == pb.CoinDiamond || id == pb.CoinVDiamond || id == pb.CoinStrength
}

func normalizeWorkshopCosts(costs []WorkshopCost) ([]WorkshopCost, bool) {
	totals := make(map[int32]int64, len(costs))
	for _, cost := range costs {
		if cost.ItemID <= 0 || cost.Count <= 0 {
			return nil, false
		}
		totals[cost.ItemID] += int64(cost.Count)
		if totals[cost.ItemID] > int64(^uint32(0)>>1) {
			return nil, false
		}
	}
	ids := make([]int32, 0, len(totals))
	for id := range totals {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]WorkshopCost, 0, len(ids))
	for _, id := range ids {
		out = append(out, WorkshopCost{ItemID: id, Count: int32(totals[id])})
	}
	return out, true
}

func (s *Store) deductWorkshopCostsLocked(uid int32, costs []WorkshopCost) bool {
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return false
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return false
		}
	}
	for _, cost := range normalized {
		if !s.deductCurrencyLocked(uid, cost.ItemID, cost.Count) {
			return false
		}
		if !workshopCurrency(cost.ItemID) {
			if item := s.playerItems[uid][cost.ItemID]; item != nil {
				item.UpdateTime = nextWorkshopUpdateTime(item.UpdateTime)
			}
		}
	}
	return true
}

func nextWorkshopUpdateTime(previous string) string {
	now := time.Now().UnixMilli()
	if old, err := strconv.ParseInt(previous, 10, 64); err == nil && now <= old {
		now = old + 1
	}
	return strconv.FormatInt(now, 10)
}

func (s *Store) nextWorkshopEquipUpdateTime(previous string) string {
	next := nextWorkshopUpdateTime(previous)
	if v, err := strconv.ParseInt(next, 10, 64); err == nil {
		s.raiseEquipUpdateTimeWatermark(v)
	}
	return next
}

func (s *Store) CommitEquipRemould(uid, equipID int32, expectedUpdateTime string, pending *model.PlayerEquip, costs []WorkshopCost, energyDelta int32) (WorkshopFailure, *model.PlayerEquip, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, nil, 0
	}
	var current *model.PlayerEquip
	for _, equip := range s.playerEquips[uid] {
		if equip != nil && equip.ID == equipID {
			current = equip
			break
		}
	}
	if current == nil {
		return WorkshopEquipMissing, nil, player.EquipRemouldEnergy
	}
	if current.UpdateTime != expectedUpdateTime {
		return WorkshopStaleEquip, cloneWorkshopEquip(current), player.EquipRemouldEnergy
	}
	if player.PendingRemouldEquip != nil {
		return WorkshopPendingChoice, nil, player.EquipRemouldEnergy
	}
	newEnergy := int64(player.EquipRemouldEnergy) + int64(energyDelta)
	if pending == nil || pending.ID != equipID || pending.TableID != current.TableID || newEnergy < 0 || newEnergy > int64(^uint32(0)>>1) {
		return WorkshopInvalid, nil, player.EquipRemouldEnergy
	}
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return WorkshopInvalid, nil, player.EquipRemouldEnergy
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return WorkshopResourcesMissing, nil, player.EquipRemouldEnergy
		}
	}
	if !s.deductWorkshopCostsLocked(uid, normalized) {
		return WorkshopResourcesMissing, nil, player.EquipRemouldEnergy
	}
	player.EquipRemouldEnergy = int32(newEnergy)
	player.PendingRemouldEquip = cloneWorkshopEquip(pending)
	s.savePlayerLocked(uid)
	return WorkshopOK, cloneWorkshopEquip(player.PendingRemouldEquip), player.EquipRemouldEnergy
}

func (s *Store) CommitEquipFullEnergy(uid, equipID int32, expectedUpdateTime string, pending *model.PlayerEquip, costs []WorkshopCost) (WorkshopFailure, *model.PlayerEquip, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, nil, 0
	}
	if player.EquipRemouldEnergy < 100 {
		return WorkshopEnergyMissing, nil, player.EquipRemouldEnergy
	}
	var current *model.PlayerEquip
	for _, equip := range s.playerEquips[uid] {
		if equip != nil && equip.ID == equipID {
			current = equip
			break
		}
	}
	if current == nil {
		return WorkshopEquipMissing, nil, player.EquipRemouldEnergy
	}
	if current.UpdateTime != expectedUpdateTime {
		return WorkshopStaleEquip, cloneWorkshopEquip(current), player.EquipRemouldEnergy
	}
	if player.PendingRemouldEquip != nil {
		return WorkshopPendingChoice, nil, player.EquipRemouldEnergy
	}
	if pending == nil || pending.ID != equipID || pending.TableID != current.TableID {
		return WorkshopInvalid, nil, player.EquipRemouldEnergy
	}
	updated := cloneWorkshopEquip(pending)
	updated.IsLock = current.IsLock
	updated.AgID = current.AgID
	updated.Mark = current.Mark
	updated.UpdateTime = s.nextWorkshopEquipUpdateTime(current.UpdateTime)
	nextEquips, replaced := replaceEquipLocked(append([]*model.PlayerEquip(nil), s.playerEquips[uid]...), updated)
	if !replaced {
		return WorkshopEquipMissing, nil, player.EquipRemouldEnergy
	}
	if len(costs) > 0 {
		normalized, ok := normalizeWorkshopCosts(costs)
		if !ok {
			return WorkshopInvalid, nil, player.EquipRemouldEnergy
		}
		for _, cost := range normalized {
			if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
				return WorkshopResourcesMissing, nil, player.EquipRemouldEnergy
			}
		}
		if !s.deductWorkshopCostsLocked(uid, normalized) {
			return WorkshopResourcesMissing, nil, player.EquipRemouldEnergy
		}
	}
	player.EquipRemouldEnergy -= 100
	s.playerEquips[uid] = nextEquips
	player.PendingRemouldEquip = nil
	if updated.AgID != 0 {
		s.bumpArmorGirlUpdateTimeLocked(uid, updated.AgID)
		s.refreshArmorGirlCombatLocked(uid, updated.AgID)
	}
	s.savePlayerLocked(uid)
	return WorkshopOK, cloneWorkshopEquip(updated), player.EquipRemouldEnergy
}

func (s *Store) CommitEquipRemouldChoice(uid, equipID int32, apply bool) (WorkshopFailure, *model.PlayerEquip) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, nil
	}
	pending := player.PendingRemouldEquip
	if pending == nil || pending.ID != equipID {
		return WorkshopPendingChoice, nil
	}
	var index = -1
	for i, equip := range s.playerEquips[uid] {
		if equip != nil && equip.ID == equipID {
			index = i
			break
		}
	}
	if index < 0 {
		return WorkshopEquipMissing, nil
	}
	current := s.playerEquips[uid][index]
	if apply && current.UpdateTime != pending.UpdateTime {
		return WorkshopStaleEquip, nil
	}
	var result *model.PlayerEquip
	if apply {
		result = cloneWorkshopEquip(pending)
		result.IsLock = current.IsLock
		result.AgID = current.AgID
		result.Mark = current.Mark
		result.UpdateTime = s.nextWorkshopEquipUpdateTime(current.UpdateTime)
	} else {
		// 保留旧属性时也必须递增 UpdateTime 并写回：
		// 客户端 UIEquipRemouldResultNormalCtrl 浅拷贝覆盖了本地缓存 extraAttrs，
		// 4049 回包后 SetItemFromPushData 仅在 updateTime 严格大于旧值时才覆盖还原。
		result = cloneWorkshopEquip(current)
		result.UpdateTime = s.nextWorkshopEquipUpdateTime(current.UpdateTime)
	}
	s.playerEquips[uid][index] = result
	player.PendingRemouldEquip = nil
	// 改造生效换掉了主/副词条 ⇒ 穿戴中的战姬战力同源刷新。
	if apply && result.AgID != 0 {
		s.bumpArmorGirlUpdateTimeLocked(uid, result.AgID)
		s.refreshArmorGirlCombatLocked(uid, result.AgID)
	}
	s.savePlayerLocked(uid)
	return WorkshopOK, cloneWorkshopEquip(result)
}

func (s *Store) CommitEquipBagExpansion(uid, times, step, maximum int32, costs []WorkshopCost) (WorkshopFailure, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, 0
	}
	if times <= 0 || step <= 0 || maximum <= 0 {
		return WorkshopInvalid, player.EquipBagSize
	}
	current := player.EquipBagSize
	if current <= 0 {
		current = 400
	}
	next64 := int64(current) + int64(times)*int64(step)
	if current >= maximum || next64 > int64(maximum) {
		return WorkshopInvalid, current
	}
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return WorkshopInvalid, current
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return WorkshopResourcesMissing, current
		}
	}
	if !s.deductWorkshopCostsLocked(uid, normalized) {
		return WorkshopResourcesMissing, current
	}
	player.EquipBagSize = int32(next64)
	s.savePlayerLocked(uid)
	return WorkshopOK, player.EquipBagSize
}

// CommitEquipCasting 4046 装备熔铸/淬炼局部单锁提交：
// 1. 同锁复核玩家存在、装备归属及实例存在、未处于待决重塑态；
// 2. 允许已穿戴及已锁定装备就地熔铸并完整保持 AgID / IsLock / Mark；
// 3. 复核期望的更新版本（expectedUpdateTime，若提供）；
// 4. 全量费用复核（currency/items 充足），任一不足在写入前返回 WorkshopResourcesMissing，零改动；
// 5. 一次性扣除全量费用，更新装备副词条与 UpdateTime 并写回、穿戴中刷新战姬战力；
// 6. 沿既有 saveLocked() 落盘，返回 (WorkshopOK, updatedEquip)。
func (s *Store) CommitEquipCasting(uid, equipID int32, expectedUpdateTime string, updatedEquip *model.PlayerEquip, costs []WorkshopCost) (WorkshopFailure, *model.PlayerEquip) {
	return s.commitEquipUpdate(uid, equipID, expectedUpdateTime, updatedEquip, costs, true)
}

// CommitEquipAwake 是 4051 装备觉醒升级的提交入口：允许穿戴中及已锁定装备就地觉醒；
// 同锁复核归属/版本/全量费用，扣费后写回觉醒字段、保留 IsLock、刷新穿戴战姬战力并落盘。
func (s *Store) CommitEquipAwake(uid, equipID int32, expectedUpdateTime string, updatedEquip *model.PlayerEquip, costs []WorkshopCost) (WorkshopFailure, *model.PlayerEquip) {
	return s.commitEquipUpdate(uid, equipID, expectedUpdateTime, updatedEquip, costs, true)
}

// CommitEquipResearchChange 是 4052/4053 科研舰装备条件/觉醒词条变更的原子提交入口：
// 允许穿戴中及已锁定装备就地变更；扣费、保留 IsLock 并刷新穿戴战姬战力后一次落盘。
func (s *Store) CommitEquipResearchChange(uid, equipID int32, expectedUpdateTime string, updatedEquip *model.PlayerEquip, costs []WorkshopCost) (WorkshopFailure, *model.PlayerEquip) {
	return s.commitEquipUpdate(uid, equipID, expectedUpdateTime, updatedEquip, costs, true)
}

func (s *Store) commitEquipUpdate(uid, equipID int32, expectedUpdateTime string, updatedEquip *model.PlayerEquip, costs []WorkshopCost, allowWorn bool) (WorkshopFailure, *model.PlayerEquip) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, nil
	}
	var index = -1
	var current *model.PlayerEquip
	for i, equip := range s.playerEquips[uid] {
		if equip != nil && equip.ID == equipID {
			index = i
			current = equip
			break
		}
	}
	if index < 0 || current == nil {
		return WorkshopEquipMissing, nil
	}
	if isPendingRemouldEquipLocked(player, equipID) {
		return WorkshopPendingChoice, nil
	}
	if !allowWorn && current.AgID != 0 {
		return WorkshopInvalid, nil
	}
	if expectedUpdateTime != "" && current.UpdateTime != expectedUpdateTime {
		return WorkshopStaleEquip, nil
	}
	if updatedEquip == nil || updatedEquip.ID != equipID || updatedEquip.TableID != current.TableID {
		return WorkshopInvalid, nil
	}
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return WorkshopInvalid, nil
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return WorkshopResourcesMissing, nil
		}
	}
	if !s.deductWorkshopCostsLocked(uid, normalized) {
		return WorkshopResourcesMissing, nil
	}
	newEquip := cloneWorkshopEquip(updatedEquip)
	newEquip.IsLock = current.IsLock
	newEquip.AgID = current.AgID
	newEquip.Mark = current.Mark
	newEquip.UpdateTime = s.nextWorkshopEquipUpdateTime(current.UpdateTime)
	s.playerEquips[uid][index] = newEquip
	if newEquip.AgID != 0 {
		s.bumpArmorGirlUpdateTimeLocked(uid, newEquip.AgID)
		s.refreshArmorGirlCombatLocked(uid, newEquip.AgID)
	}
	s.savePlayerLocked(uid)
	return WorkshopOK, cloneWorkshopEquip(newEquip)
}

// CommitEquipCompose 是 4023 装备合成（副词条融合与可选经验转移）的原子提交入口：
// 同锁复核主/副装备存在性、未处于待决重塑态、副装备未锁定、副装备未穿戴、乐观版本与消耗品/金币充足，
// 允许主装备已锁定并完整保留 IsLock；扣除全量费用并删除副装备、写回主装备、刷新穿戴战姬战力后一次落盘。
func (s *Store) CommitEquipCompose(uid, masterID, slaveID int32, expectedUpdateTime string, updatedMaster *model.PlayerEquip, costs []WorkshopCost) (WorkshopFailure, *model.PlayerEquip) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, nil
	}
	if masterID <= 0 || slaveID <= 0 || masterID == slaveID {
		return WorkshopInvalid, nil
	}
	equips := s.playerEquips[uid]
	master := findEquipLocked(equips, masterID)
	slave := findEquipLocked(equips, slaveID)
	if master == nil || slave == nil {
		return WorkshopEquipMissing, nil
	}
	if isPendingRemouldEquipLocked(player, masterID) || isPendingRemouldEquipLocked(player, slaveID) {
		return WorkshopPendingChoice, nil
	}
	if slave.IsLock {
		return WorkshopLocked, nil
	}
	if slave.AgID != 0 {
		return WorkshopOnGirl, nil
	}
	if expectedUpdateTime != "" && master.UpdateTime != expectedUpdateTime {
		return WorkshopStaleEquip, nil
	}
	if updatedMaster == nil || updatedMaster.ID != masterID || updatedMaster.TableID != master.TableID {
		return WorkshopInvalid, nil
	}
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return WorkshopInvalid, nil
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return WorkshopResourcesMissing, nil
		}
	}
	nextEquips := removeEquipsLocked(equips, []int32{slaveID})
	newMaster := cloneWorkshopEquip(updatedMaster)
	newMaster.IsLock = master.IsLock
	newMaster.AgID = master.AgID
	newMaster.Mark = master.Mark
	newMaster.UpdateTime = s.nextWorkshopEquipUpdateTime(master.UpdateTime)
	var replaced bool
	nextEquips, replaced = replaceEquipLocked(nextEquips, newMaster)
	if !replaced {
		return WorkshopEquipMissing, nil
	}
	if !s.deductWorkshopCostsLocked(uid, normalized) {
		return WorkshopResourcesMissing, nil
	}
	s.playerEquips[uid] = nextEquips
	if newMaster.AgID != 0 {
		s.bumpArmorGirlUpdateTimeLocked(uid, newMaster.AgID)
		s.refreshArmorGirlCombatLocked(uid, newMaster.AgID)
	}
	s.savePlayerLocked(uid)
	return WorkshopOK, cloneWorkshopEquip(newMaster)
}
