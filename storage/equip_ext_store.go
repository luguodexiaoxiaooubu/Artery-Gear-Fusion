package storage

// ============================================================================
// 装备扩展族原子提交层（CmdID 4011 锁定 / 4010 出售 / 4009 重铸）
//
// 设计基调与 CommitIntensify（storage/equip_store.go:397）完全一致：
//   【单写锁内先全校验 -> 再统一扣减 -> 最后一次性落盘】。
// 任一前置条件不满足即零改动返回失败原因，绝不允许出现
// 「删了装备却没发奖」「扣了材料却没写回词条」的半成品状态。
//
// 为什么必须收敛到 storage：
//   这三条协议的资源变更都跨了多个域（playerEquips / player 货币 /
//   playerItems / 装备词条），若在 handler 里分别调用 RemoveEquip +
//   GrantRewards，两步之间会有可见的中间态，且各自的 saveLocked 会
//   写出两份互不自洽的快照。
//
// 本文件不依赖 pb 的业务枚举，只把失败原因用导出的枚举回传给 handler，
// 由 handler 翻成 ErrorDefine 错误码（与 DebitFailure 同一分层约定）。
// ============================================================================

import (
	"server/model"
	"server/pb"
)

// EquipLockChange 是一次锁定/解锁的目标（Lock=true 表示锁定）。
type EquipLockChange struct {
	EquipID int32
	Lock    bool
}

// CommitEquipLock 原子地把若干件装备置为锁定/解锁态（CmdID 4011）。
//
// 返回值：
//   - 成功时返回更新后的装备【值拷贝】切片（顺序与入参一致），供 handler
//     直接转 pb.Equip 回包（客户端 SetItemFromPushData(msg.equip) 落库）；
//   - ok=false 表示玩家不存在或任一装备已不在背包：此时【零改动】。
//
// 写回严格走 replaceEquipLocked（只替换不追加）：锁定操作绝不复活一件
// 已被并发删除的装备（审计 N5 同一约束）。
func (s *Store) CommitEquipLock(uid int32, changes []EquipLockChange) ([]*model.PlayerEquip, bool) {
	if len(changes) == 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, false
	}
	equips := s.playerEquips[uid]
	// 阶段A：全部目标必须仍在背包里。
	for _, c := range changes {
		if !equipExistsLocked(equips, c.EquipID) {
			return nil, false
		}
	}
	// 阶段B：就地替换为「改过 IsLock 的副本」，不原地改共享指针
	// （与 WornEquipIDs 注释里「写入必须替换 PlayerEquip 指针」同源）。
	out := make([]*model.PlayerEquip, 0, len(changes))
	for _, c := range changes {
		for i, cur := range equips {
			if cur == nil || cur.ID != c.EquipID {
				continue
			}
			cp := *cur
			cp.IsLock = c.Lock
			cp.UpdateTime = s.NextEquipUpdateTime()
			syncPendingRemouldUpdateTimeLocked(s.players[uid], cp.ID, cp.UpdateTime)
			equips[i] = &cp
			val := cp
			out = append(out, &val)
			break
		}
	}
	s.playerEquips[uid] = equips
	s.savePlayerLocked(uid)
	return out, true
}

// EquipMarkChange 是一次星标的目标（Mark 只允许 0/1，见 4042 合同）。
type EquipMarkChange struct {
	EquipID int32
	Mark    int32
}

// CommitEquipMark 原子地把若干件装备置为星标/取消星标（CmdID 4042）。
//
// 与 CommitEquipLock 同纪律：全部目标必须仍在背包才动手，任一缺失即零改动；
// 写回走替换副本 + NextEquipUpdateTime + saveLocked，供回包与 10011 落库。
func (s *Store) CommitEquipMark(uid int32, changes []EquipMarkChange) ([]*model.PlayerEquip, bool) {
	if len(changes) == 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, false
	}
	equips := s.playerEquips[uid]
	for _, c := range changes {
		if !equipExistsLocked(equips, c.EquipID) {
			return nil, false
		}
	}
	out := make([]*model.PlayerEquip, 0, len(changes))
	for _, c := range changes {
		for i, cur := range equips {
			if cur == nil || cur.ID != c.EquipID {
				continue
			}
			cp := *cur
			cp.Mark = c.Mark
			cp.UpdateTime = s.NextEquipUpdateTime()
			syncPendingRemouldUpdateTimeLocked(s.players[uid], cp.ID, cp.UpdateTime)
			equips[i] = &cp
			val := cp
			out = append(out, &val)
			break
		}
	}
	s.playerEquips[uid] = equips
	s.savePlayerLocked(uid)
	return out, true
}

// EquipSaleFailure 是 CommitEquipSale 的锁内复核结果。
type EquipSaleFailure int

const (
	// SaleOK 全部装备已删除且奖励已发放。
	SaleOK EquipSaleFailure = iota
	// SaleMissingEquip 目标玩家或某件装备已不存在。
	SaleMissingEquip
	// SaleWornEquip 某件装备正被战姬穿戴（客户端 UI 也禁选，见
	// UIBackpackCtrl.lua:1765 的 cell.disabled 判定）。
	SaleWornEquip
	// SaleLockedEquip 某件装备已锁定（同上，客户端禁选）。
	SaleLockedEquip
	// SalePendingRemould 某件装备正处于未决重塑（PendingRemouldEquip）状态。
	SalePendingRemould
)

// CommitEquipSale 原子地「删除一批装备 + 发放回收奖励」（CmdID 4010）。
//
// 复核顺序：玩家存在 -> 每件存在 -> 未穿戴 -> 未锁定 -> 删除 -> 发奖 -> 落盘。
// 失败时零改动（既不删装备也不发奖）。
//
// 返回的 currency/items 已经由 GrantRewardsLocked 算出，供上层拼 10011
// 增量推送（HTTP 侧 appendPlayerDelta 会自动再算一遍货币，二者幂等）。
func (s *Store) CommitEquipSale(uid int32, removeIDs []int32, rewards []*pb.Reward) (
	EquipSaleFailure, []*pb.PlayerChangeReward, []*model.PlayerItem) {

	s.mu.Lock()
	defer s.mu.Unlock()
	failure, currency, items := s.commitEquipSaleLocked(uid, removeIDs, rewards)
	if failure != SaleOK {
		return failure, nil, nil
	}
	s.savePlayerLocked(uid)
	return SaleOK, currency, items
}

// commitEquipSaleLocked 是 CommitEquipSale 的锁内主体（t211 抽出）。
//
// 抽出的原因：代理作战「自动分解装备」（3004/3013）必须在结算那一把锁内
// 立刻拆掉本轮刚掉的装备，并把返还算进同一条 history[].reward。
// Caller must hold s.mu；不落盘。
func (s *Store) commitEquipSaleLocked(uid int32, removeIDs []int32, rewards []*pb.Reward) (
	EquipSaleFailure, []*pb.PlayerChangeReward, []*model.PlayerItem) {

	if len(removeIDs) == 0 {
		return SaleMissingEquip, nil, nil
	}
	player := s.players[uid]
	if player == nil {
		return SaleMissingEquip, nil, nil
	}
	equips := s.playerEquips[uid]
	for _, id := range removeIDs {
		var hit *model.PlayerEquip
		for _, e := range equips {
			if e != nil && e.ID == id {
				hit = e
				break
			}
		}
		if hit == nil {
			return SaleMissingEquip, nil, nil
		}
		if isPendingRemouldEquipLocked(player, hit.ID) {
			return SalePendingRemould, nil, nil
		}
		if hit.AgID != 0 {
			return SaleWornEquip, nil, nil
		}
		if hit.IsLock {
			return SaleLockedEquip, nil, nil
		}
	}
	// t29：分解件数按「本次真正移除的件数」计。
	// t35 复审 L-1：funType=89「分解 N 件含金色词条的 6 星装备」不能直接复用
	// 这个计数（它对任意品质装备都 +1），必须在**删除前**按语义再筛一遍。
	goldSixStar := countGoldSixStarEquipsLocked(equips, removeIDs)
	s.playerEquips[uid] = removeEquipsLocked(equips, removeIDs)
	currency, items := s.GrantRewardsLocked(uid, rewards)
	s.recordTaskEventLocked(uid, TaskCounterEquipDisassemble, int32(len(removeIDs)))
	if goldSixStar > 0 {
		s.recordTaskEventLocked(uid, TaskCounterEquipDisassembleGold, goldSixStar)
	}
	s.recomputeTaskProgressLocked(uid)
	return SaleOK, currency, items
}

// ItemAmount 是一笔「道具/货币 id -> 数量」的消耗。
type ItemAmount struct {
	ItemID int32
	Count  int32
}

// RecastDebit 是一次装备重铸要落库的全部变更（CmdID 4009）。
type RecastDebit struct {
	Equip *model.PlayerEquip // 重铸后（词条已重掷）的装备
	Costs []ItemAmount       // 消耗清单（货币与道具混排，itemCost + moneyCost）
}

// EquipRecastFailure 是 CommitEquipRecast 的锁内复核结果。
type EquipRecastFailure int

const (
	// RecastOK 消耗已扣、装备已写回、已落盘。
	RecastOK EquipRecastFailure = iota
	// RecastMissingEquip 目标玩家或目标装备已不存在。
	RecastMissingEquip
	// RecastLockedEquip 目标装备已锁定（不可逆改写词条，必须拦）。
	RecastLockedEquip
	// RecastNoCost 消耗不足。
	RecastNoCost
	// RecastPendingRemould 目标装备正处于未决重塑（PendingRemouldEquip）状态。
	RecastPendingRemould
)

// CommitEquipRecast 原子地「扣重铸消耗 + 写回重掷后的词条」（CmdID 4009）。
//
// 消耗来自 EquiplevelData_Xls[(star, 满级)].recast -> ItemcostData_Xls 的
// itemCost（道具）+ moneyCost（金币），由 handler 查表后传入。
//
// 失败时零改动；写回严格走 replaceEquipLocked（不复活已删除的装备）。
func (s *Store) CommitEquipRecast(uid int32, d RecastDebit) (EquipRecastFailure, *model.PlayerEquip) {
	if d.Equip == nil {
		return RecastMissingEquip, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return RecastMissingEquip, nil
	}
	equips := s.playerEquips[uid]
	var cur *model.PlayerEquip
	for _, e := range equips {
		if e != nil && e.ID == d.Equip.ID {
			cur = e
			break
		}
	}
	if cur == nil {
		return RecastMissingEquip, nil
	}
	if isPendingRemouldEquipLocked(s.players[uid], cur.ID) {
		return RecastPendingRemould, nil
	}
	// 阶段A：逐笔复核余额，任一不足即零改动。
	for _, c := range d.Costs {
		if c.Count <= 0 {
			continue
		}
		if s.currencyBalanceLocked(uid, c.ItemID) < c.Count {
			return RecastNoCost, nil
		}
	}
	// 阶段B：统一扣减（deductCurrencyLocked 已保证单笔不足零改动）。
	for _, c := range d.Costs {
		if c.Count <= 0 {
			continue
		}
		s.deductCurrencyLocked(uid, c.ItemID, c.Count)
	}
	recastEquip := cloneWorkshopEquip(d.Equip)
	recastEquip.IsLock = cur.IsLock
	recastEquip.AgID = cur.AgID
	recastEquip.Mark = cur.Mark
	next, ok := replaceEquipLocked(equips, recastEquip)
	if !ok {
		// 复核与写回之间装备被并发删除：本次视为失败。
		// 注意此前若已扣消耗，属于极端并发下的资源损失；为消除该窗口，
		// 上面阶段A 与阶段B 都在同一把写锁内，实际不可能发生。
		return RecastMissingEquip, nil
	}
	s.playerEquips[uid] = next
	// 重铸换掉了词条 ⇒ 穿戴中的战姬战力同源刷新。
	s.refreshArmorGirlCombatLocked(uid, recastEquip.AgID)
	s.savePlayerLocked(uid)
	return RecastOK, cloneWorkshopEquip(recastEquip)
}
