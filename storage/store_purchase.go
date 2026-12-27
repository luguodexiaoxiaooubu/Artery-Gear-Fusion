package storage

import (
	"log"
	"math"
	"os"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// t51 商店流：购买次数与刷新次数的持久化。
//
// 为什么必须存在服务端：客户端的 GOODS.buyNum 只用于显示（
// UIStoreCtrl.Refresh 里 data.selloutShow==1 and buyNum >= times 才画售罄），
// 真正的限购判定必须由服务端持有累计次数，否则重登即清零、限购形同不存在。
//
// 存储形态：uid -> storeID -> goodsID -> 次数（与道具/任务的按 uid 分桶风格一致，
// 快照字段见 snapshot.go 的 player_purchases / store_refreshes）。

// purchaseBucketLocked 取（必要时创建）某玩家的购买计数桶。调用方必须持写锁。
func (s *Store) purchaseBucketLocked(uid int32) map[int32]map[int32]int32 {
	if s.playerPurchases == nil {
		s.playerPurchases = make(map[int32]map[int32]map[int32]int32)
	}
	byStore := s.playerPurchases[uid]
	if byStore == nil {
		byStore = make(map[int32]map[int32]int32)
		s.playerPurchases[uid] = byStore
	}
	return byStore
}

// PurchaseCount 返回某玩家在某商店某商品上的累计购买次数。
func (s *Store) PurchaseCount(uid, storeID, goodsID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if byStore := s.playerPurchases[uid]; byStore != nil {
		if byGoods := byStore[storeID]; byGoods != nil {
			return byGoods[goodsID]
		}
	}
	return 0
}

// evalPurchaseCycleLocked 根据周期键判定是否跨周期重置，返回当前周期内有效已购次数、当前周期键及是否发生跨周期重置。
// 调用方须持有 s.mu 读锁或写锁。
func (s *Store) evalPurchaseCycleLocked(uid, storeID, goodsID, cycle int32) (currentBuy, cycleKey int32, cycleReset bool) {
	if s.playerPurchases != nil {
		if byStore := s.playerPurchases[uid]; byStore != nil {
			if byGoods := byStore[storeID]; byGoods != nil {
				currentBuy = byGoods[goodsID]
			}
		}
	}
	cycleKey = PurchaseCycleKeyNow(cycle)
	if cycleKey != 0 {
		if recorded := s.purchaseCycleLocked(uid, storeID, goodsID); recorded != 0 && recorded != cycleKey {
			currentBuy = 0
			cycleReset = true
		}
	}
	return currentBuy, cycleKey, cycleReset
}

// TryAddPurchaseCount 原子地检查并累加（t22）：在单个 s.mu 写锁临界区内
// 完成 purchased+num<=timesLimit 判定、累加与 saveLocked，返回累加后的值与
// 是否成功。timesLimit<=0 视为不限购（与 HandleBuyGoods 的旧 Times>0 口径一致）。
//
// 为什么必须合并：旧 PurchaseCount（读锁）+ AddPurchaseCount（写锁）配对把
// 「检查」与「累次」拆成两次加锁，并发抢 times=1 商品时 N 个请求可同时通过
// 检查，随后全部扣款发货，累计次数被超发。调用方须把发货放在成功之后；
// 返回 !ok 时调用方不得发货，若已扣款必须原额退款（见 HandleBuyGoods）。
func (s *Store) TryAddPurchaseCount(uid, storeID, goodsID, num, timesLimit int32) (int32, bool) {
	return s.TryAddPurchaseCountWithCycle(uid, storeID, goodsID, num, timesLimit, PurchaseCycleNone)
}

// TryAddPurchaseCountWithCycle 是 TryAddPurchaseCount 的带周期版本（S-P1-3）：
// 与 BuyStoreGoodsAtomicWithStagedCost 共用周期重置判定（refreshType ∈ {6,7,8} 跨周期归零）。
func (s *Store) TryAddPurchaseCountWithCycle(uid, storeID, goodsID, num, timesLimit, cycle int32) (int32, bool) {
	if num <= 0 {
		return 0, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	currentBuy, cycleKey, cycleReset := s.evalPurchaseCycleLocked(uid, storeID, goodsID, cycle)
	nextBought := int64(currentBuy) + int64(num)
	if nextBought > math.MaxInt32 || (timesLimit > 0 && nextBought > int64(timesLimit)) {
		return currentBuy, false
	}
	byStore := s.purchaseBucketLocked(uid)
	byGoods := byStore[storeID]
	if byGoods == nil {
		byGoods = make(map[int32]int32)
		byStore[storeID] = byGoods
	}
	if cycleReset {
		delete(byGoods, goodsID)
	}
	byGoods[goodsID] = int32(nextBought)
	if cycleKey != 0 {
		s.setPurchaseCycleLocked(uid, storeID, goodsID, cycleKey)
	}
	v := byGoods[goodsID]
	s.savePlayerLocked(uid)
	return v, true
}

// SetPurchaseCycleForTest 仅供测试写入历史周期键以模拟跨日/跨周/跨月切换。
func (s *Store) SetPurchaseCycleForTest(uid, storeID, goodsID, key int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setPurchaseCycleLocked(uid, storeID, goodsID, key)
	// 若单测把 63004001 商品周期键回拨到历史日，同步把该商品槽位标为未购，保持与跨 05:00 重置一致。
	if storeID == 63004001 && key != 0 && key != StoreResetDayKeyNow() {
		if st := s.mallExtStates[uid]; st != nil && st.RandomStoreShelf != nil {
			for _, sl := range st.RandomStoreShelf.Slots {
				if sl != nil && sl.GoodsID == goodsID {
					sl.Bought = false
				}
			}
		}
	}
	s.savePlayerLocked(uid)
}

// AddPurchaseCount 累加购买次数并落盘，返回累加后的值。
func (s *Store) AddPurchaseCount(uid, storeID, goodsID, delta int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	byStore := s.purchaseBucketLocked(uid)
	byGoods := byStore[storeID]
	if byGoods == nil {
		byGoods = make(map[int32]int32)
		byStore[storeID] = byGoods
	}
	if delta > 0 {
		byGoods[goodsID] += delta
	}
	v := byGoods[goodsID]
	s.savePlayerLocked(uid)
	return v
}

// StoreRefreshResult 描述 3003 手动刷新商店原子事务的结果码。
type StoreRefreshResult int32

const (
	StoreRefreshOK StoreRefreshResult = iota
	StoreRefreshNoPlayer
	StoreRefreshLimit
	StoreRefreshNoCurrency
	StoreRefreshBadConfig
)

func (s *Store) storeRefreshCycleLocked(uid, storeID int32) int32 {
	st := s.mallExtStates[uid]
	if st == nil || st.StoreRefreshCycles == nil {
		return 0
	}
	return st.StoreRefreshCycles[storeID]
}

func (s *Store) setStoreRefreshCycleLocked(uid, storeID, dayKey int32) {
	if dayKey == 0 {
		return
	}
	st := s.mallExtStateLocked(uid)
	st.StoreRefreshCycles[storeID] = dayKey
}

func (s *Store) evalStoreRefreshCountLocked(uid, storeID int32, dailyReset bool) (count, dayKey int32, rolled bool) {
	if byStore := s.storeRefreshes[uid]; byStore != nil {
		count = byStore[storeID]
	}
	if !dailyReset {
		return count, 0, false
	}
	dayKey = StoreResetDayKeyNow()
	if recorded := s.storeRefreshCycleLocked(uid, storeID); recorded != 0 && recorded != dayKey {
		return 0, dayKey, true
	}
	return count, dayKey, false
}

// StoreRefreshCount 返回某玩家在某商店的原始累计刷新次数（兼容既有测试调用）。
func (s *Store) StoreRefreshCount(uid, storeID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if byStore := s.storeRefreshes[uid]; byStore != nil {
		return byStore[storeID]
	}
	return 0
}

// StoreRefreshCountForStore 返回某玩家在某商店当前周期内的有效已用刷新次数。
// 当 dailyReset=true（如 63004001 随机商店）且跨过 05:00 CST 重置锚点时，自动归零。
func (s *Store) StoreRefreshCountForStore(uid, storeID int32, dailyReset bool) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cnt, _, _ := s.evalStoreRefreshCountLocked(uid, storeID, dailyReset)
	return cnt
}

// StoreRefreshCycle 返回某玩家在某商店的刷新周期日键（0 表示未记录）。
func (s *Store) StoreRefreshCycle(uid, storeID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.storeRefreshCycleLocked(uid, storeID)
}

// SetStoreRefreshCycleForTest 仅供测试写入历史 05:00 商店刷新周期日键，以模拟跨日重置。
func (s *Store) SetStoreRefreshCycleForTest(uid, storeID, dayKey int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.setStoreRefreshCycleLocked(uid, storeID, dayKey)
	if storeID == 63004001 {
		if st := s.mallExtStates[uid]; st != nil && st.RandomStoreShelf != nil {
			st.RandomStoreShelf.DayKey = dayKey
		}
	}
	s.savePlayerLocked(uid)
}

// AddStoreRefreshCount 刷新次数 +1 并落盘，返回新值（同时记录当日 05:00 周期键）。
func (s *Store) AddStoreRefreshCount(uid, storeID int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.storeRefreshes == nil {
		s.storeRefreshes = make(map[int32]map[int32]int32)
	}
	byStore := s.storeRefreshes[uid]
	if byStore == nil {
		byStore = make(map[int32]int32)
		s.storeRefreshes[uid] = byStore
	}
	byStore[storeID]++
	s.setStoreRefreshCycleLocked(uid, storeID, StoreResetDayKeyNow())
	v := byStore[storeID]
	s.savePlayerLocked(uid)
	return v
}

// RefreshStoreAtomic 在单一 s.mu 写锁临界区内原子执行一次 3003 手动商店刷新：
//  1. 校验玩家存在并按 dailyReset 执行 05:00 CST 跨日 dbTimes 归零判定；
//  2. 校验 refreshLimit 上限（已达上限拒绝且零副作用）；
//  3. 按当前有效已用次数通过 priceFn 计算本次单价；若 price > 0 则校验并扣除货币；
//  4. 递增该商店的已用刷新次数并更新 05:00 周期日键；
//  5. 若 resetPurchases=true（仅限 63004001 等可付费刷新随机商店），清空该商店的
//     playerPurchases[uid][storeID] 与 PurchaseCycles[storeID]，使刷新后商品 buyNum 归零重新可购；
//  6. 调度持久化；若扣费 > 0，锁外登记累计消耗活动。
func (s *Store) RefreshStoreAtomic(
	uid, storeID, refreshLimit int32,
	dailyReset, resetPurchases bool,
	currencyID int32,
	priceFn func(used int32) int32,
) (newCount, charged int32, res StoreRefreshResult) {
	if priceFn == nil {
		return 0, 0, StoreRefreshBadConfig
	}
	var spent int32
	s.mu.Lock()
	if s.players[uid] == nil {
		s.mu.Unlock()
		return 0, 0, StoreRefreshNoPlayer
	}
	used, dayKey, _ := s.evalStoreRefreshCountLocked(uid, storeID, dailyReset)
	if refreshLimit > 0 && used >= refreshLimit {
		s.mu.Unlock()
		return used, 0, StoreRefreshLimit
	}
	price := priceFn(used)
	if price < 0 {
		s.mu.Unlock()
		return used, 0, StoreRefreshBadConfig
	}
	nowUnix := time.Now().Unix()
	if price > 0 {
		if currencyID <= 0 {
			s.mu.Unlock()
			return used, 0, StoreRefreshBadConfig
		}
		if !s.hasCurrencyAtLocked(uid, currencyID, int64(price), nowUnix) {
			s.mu.Unlock()
			return used, 0, StoreRefreshNoCurrency
		}
		s.deductCurrencyAtLocked(uid, currencyID, int64(price), nowUnix)
		s.recordCurrencySpendTaskLocked(uid, currencyID, price)
		s.recomputeTaskProgressLocked(uid)
		spent = price
	}
	if s.storeRefreshes == nil {
		s.storeRefreshes = make(map[int32]map[int32]int32)
	}
	byStore := s.storeRefreshes[uid]
	if byStore == nil {
		byStore = make(map[int32]int32)
		s.storeRefreshes[uid] = byStore
	}
	byStore[storeID] = used + 1
	if dailyReset && dayKey != 0 {
		s.setStoreRefreshCycleLocked(uid, storeID, dayKey)
	}
	if resetPurchases {
		if pByStore := s.playerPurchases[uid]; pByStore != nil {
			delete(pByStore, storeID)
		}
		if st := s.mallExtStates[uid]; st != nil && st.PurchaseCycles != nil {
			delete(st.PurchaseCycles, storeID)
		}
	}
	newCount = byStore[storeID]
	s.savePlayerLocked(uid)
	s.mu.Unlock()

	if spent > 0 {
		s.RecordCumConsume(int64(uid), currencyID, int64(spent), ActExtNow())
	}
	return newCount, spent, StoreRefreshOK
}

// StorePurchaseResult 描述商店购买原子事务的结果码。
type StorePurchaseResult int32

const (
	// StorePurchaseOK 购买成功：扣款、限购计数、发奖已在单写锁临界区内原子提交。
	StorePurchaseOK StorePurchaseResult = iota
	// StorePurchaseNoPlayer 玩家不存在：零副作用。
	StorePurchaseNoPlayer
	// StorePurchaseLimit 超过限购上限：零副作用。
	StorePurchaseLimit
	// StorePurchaseNoCurrency 货币或代币道具不足：零副作用。
	StorePurchaseNoCurrency
	// StorePurchaseInvalidParam 参数非法（如 num <= 0 或 cost < 0）：零副作用。
	StorePurchaseInvalidParam
	// StorePurchaseStorageErr 持久化写入失败：单账号分片 SQLite 写入失败，拒绝且零副作用。
	StorePurchaseStorageErr
)

// BuyStoreGoodsAtomic 原子执行一次商店购买（3002 核心事务原语）。
//
// 为什么必须收敛到 storage 单一临界区：
// Handler 层不得拼接「扣款 → 计次/占位 → (抢位失败退款) → 发货」多个非原子步骤；
// 任何中间失败或进程崩溃都会导致钱货不一致。
//
// 本方法在单个 s.mu 写锁临界区内顺序完成：
// 1. 玩家存在性校验；
// 2. 限购校验（timesLimit > 0 时已购 + 本次购买不得超过 timesLimit）；
// 3. 余额充足性校验（支持 1001/1002/1003/1009/1601 一等货币及背包代币道具）；
// 4. 全部前置通过后，在深度隔离副本（Staging State）上完成扣费、累加限购次数与发货；
// 5. 组装该账号分片快照并执行单账号 SQLite 事务落盘；
// 6. 物理落盘成功后无可失败发布活状态；落盘失败返回 StorePurchaseStorageErr，活内存 100% 零修改。
//
// 保持既有异步定时器：不修改/重置已有的全局防抖定时器，不递增 flushGen，确保购买前已有同账号其他域
// 及其他账号待异步保存状态仍能正常在后台落盘。
func (s *Store) BuyStoreGoodsAtomic(
	uid, storeID, goodsID, num, timesLimit int32,
	currencyID, cost int32,
	rewards []*pb.Reward,
) (int32, StorePurchaseResult, []*pb.PlayerChangeReward, []*model.PlayerItem) {
	return s.BuyStoreGoodsAtomicWithCycle(uid, storeID, goodsID, num, timesLimit,
		PurchaseCycleNone, currencyID, cost, rewards)
}

// BuyStoreGoodsAtomicWithCycle 是 BuyStoreGoodsAtomic 的带周期版本（t8）。
//
// cycle 来自 GoodsData.refreshType[0]（6/7/8 = 每日/每周/每月限购）。当周期键
// 与存档里记下的键不同时，说明已跨入新周期，本商品的历史累计次数必须先归零
// 再判限购，否则玩家第二天就会撞上「客户端显示剩余可买、服务端回 BuyCountLimit」
// 的死格（客户端文案见 UIStoreCtrl.lua:5591-5653 与 I18nData store_limit_6/7/8）。
//
// 周期判定必须在 staging 副本上、与扣费/发货同处一个临界区完成：若放到 handler
// 层先清零再调用，两个并发请求会在「清零」和「判定」之间重复买到超限。
func (s *Store) BuyStoreGoodsAtomicWithCycle(
	uid, storeID, goodsID, num, timesLimit, cycle int32,
	currencyID, cost int32,
	rewards []*pb.Reward,
) (int32, StorePurchaseResult, []*pb.PlayerChangeReward, []*model.PlayerItem) {
	newBuyNum, _, res, curRewards, itemRewards := s.BuyStoreGoodsAtomicWithStagedCost(
		uid, storeID, goodsID, num, timesLimit, cycle, currencyID,
		func(int32) (int32, bool) { return cost, true },
		rewards,
	)
	return newBuyNum, res, curRewards, itemRewards
}

// BuyStoreGoodsAtomicWithStagedCost 是 BuyStoreGoodsAtomicWithCycle 的泛化版：
// 允许在单个 s.mu 写锁临界区读取「周期重置后的 currentBuy」后再计算阶梯总价（如 SP 商店 stagSwitch=2），
// 并支持 ArmorgirlData（type=9）在隔离副本内直接铸造真实 ArmorGirl 实例、写库、回填 rewards[i].IsNew。
func (s *Store) BuyStoreGoodsAtomicWithStagedCost(
	uid, storeID, goodsID, num, timesLimit, cycle int32,
	currencyID int32,
	costFn func(alreadyBought int32) (int32, bool),
	rewards []*pb.Reward,
) (int32, int32, StorePurchaseResult, []*pb.PlayerChangeReward, []*model.PlayerItem) {
	// 参数合法性基础校验
	if num <= 0 || costFn == nil {
		return 0, 0, StorePurchaseInvalidParam, nil, nil
	}

	// 奖励合法性前置强校验：商业化购买必须发货，空奖励或含有非正数奖励均属非法请求，在锁前直接拒绝
	if len(rewards) == 0 {
		return 0, 0, StorePurchaseInvalidParam, nil, nil
	}
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			return 0, 0, StorePurchaseInvalidParam, nil, nil
		}
	}

	var (
		outBuyNum   int32
		outCost     int32
		outResult   StorePurchaseResult = StorePurchaseStorageErr
		curRewards  []*pb.PlayerChangeReward
		itemRewards []*model.PlayerItem
	)

	committed, storageErr := s.runAtomicPlayerShardTx(uid, "[STORE] BuyStoreGoodsAtomic", func(p *model.Player) *atomicShardStagePlan {
		if p == nil {
			outBuyNum, outCost, outResult = 0, 0, StorePurchaseNoPlayer
			return nil
		}

		// 1-2. 获取有效购买计数并执行周期重置判定（与 TryAddPurchaseCountWithCycle 共用）
		currentBuy, cycleKey, cycleReset := s.evalPurchaseCycleLocked(uid, storeID, goodsID, cycle)
		if int64(num) > int64(math.MaxInt32) || int64(currentBuy)+int64(num) > int64(math.MaxInt32) {
			outBuyNum, outCost, outResult = currentBuy, 0, StorePurchaseInvalidParam
			return nil
		}
		if timesLimit > 0 && int64(currentBuy)+int64(num) > int64(timesLimit) {
			outBuyNum, outCost, outResult = currentBuy, 0, StorePurchaseLimit
			return nil
		}

		// 2.5 解析最终扣费（阶梯价在持锁并确认 currentBuy 后计算，保证并发严格串行）
		cost, costOK := costFn(currentBuy)
		if !costOK || cost < 0 {
			outBuyNum, outCost, outResult = currentBuy, 0, StorePurchaseInvalidParam
			return nil
		}

		nowUnix := time.Now().Unix()

		// 3. 余额充足性预检（统一货币/道具口径）
		if cost > 0 && !s.hasCurrencyAtLocked(uid, currencyID, int64(cost), nowUnix) {
			outBuyNum, outCost, outResult = currentBuy, cost, StorePurchaseNoCurrency
			return nil
		}

		// ─── 全部校验通过后，构造深度隔离副本执行业务计算 ───
		ws := s.clonePurchaseWriteSetRLocked(uid, p, nowUnix, storeID, goodsID, cycleKey, false)

		// 判定是否包含战姬实例（type=9）：仅在需要铸造战姬时隔离拷贝 playerArmorGirls[uid]
		hasAGReward := false
		if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
			for _, rw := range rewards {
				if rw != nil && rw.GetDefId() > 0 {
					if _, isAG := cfgMgr.GetArmorGirl(rw.GetDefId()); isAG {
						hasAGReward = true
						break
					}
				}
			}
		}
		if hasAGReward {
			stagedAGs := make([]*model.ArmorGirl, 0, len(s.playerArmorGirls[uid])+int(num))
			for _, ag := range s.playerArmorGirls[uid] {
				if ag != nil {
					stagedAGs = append(stagedAGs, cloneArmorGirlDeep(ag))
				}
			}
			ws.store.playerArmorGirls = map[int32][]*model.ArmorGirl{uid: stagedAGs}
			if eqs := s.playerEquips[uid]; len(eqs) > 0 {
				ws.store.playerEquips = map[int32][]*model.PlayerEquip{uid: eqs}
			}
		}

		// 4. 在隔离副本上执行扣费
		if cost > 0 {
			ws.store.deductCurrencyAtLocked(uid, currencyID, int64(cost), nowUnix)
			ws.store.recordCurrencySpendTaskLocked(uid, currencyID, cost)
			ws.store.recomputeTaskProgressLocked(uid)
		}

		// 5. 在隔离副本上初始化购买计数桶并累加
		byStore := ws.purchases[storeID]
		if byStore == nil {
			byStore = make(map[int32]int32)
			ws.purchases[storeID] = byStore
		}
		if cycleReset {
			// 跨周期：旧计数属于上个周期，落盘值必须是「本周期已购」而不是累计。
			delete(byStore, goodsID)
		}
		byStore[goodsID] += num
		newBuyNum := byStore[goodsID]

		// 6. 在隔离副本上执行发货（使用 rewards 副本，避免持久化失败时污染调用方入参）
		stagedRewards := make([]*pb.Reward, len(rewards))
		for i, rw := range rewards {
			if rw != nil {
				stagedRewards[i] = proto.Clone(rw).(*pb.Reward)
			}
		}
		stagedCurRewards, stagedItemRewards := ws.store.GrantRewardsLocked(uid, stagedRewards)

		outBuyNum, outCost = currentBuy, cost
		return &atomicShardStagePlan{
			patch: func(shard *storeSnapshot) {
				ws.applyToSnapshot(uid, shard)
				if hasAGReward {
					shard.PlayerArmorGirls = map[int32][]*model.ArmorGirl{uid: ws.store.playerArmorGirls[uid]}
					shard.NextAGUID = s.loadNextAGUID()
					shard.LastArmorGirlUpdateTime = ws.store.armorGirlUpdateTimeWatermark()
				}
			},
			commitLocked: func() {
				ws.publishLocked(s, uid, p)
				if hasAGReward {
					if s.playerArmorGirls == nil {
						s.playerArmorGirls = make(map[int32][]*model.ArmorGirl)
					}
					s.playerArmorGirls[uid] = ws.store.playerArmorGirls[uid]
					for _, ag := range s.playerArmorGirls[uid] {
						if ag != nil {
							s.raiseArmorGirlUpdateTimeWatermark(parseUpdateTimeInt64(ag.UpdateTime))
						}
					}
					for i, sr := range stagedRewards {
						if sr != nil && rewards[i] != nil && sr.IsNew != nil {
							rewards[i].IsNew = proto.Bool(sr.GetIsNew())
						}
					}
					var hbAdded bool
					for _, ag := range s.playerArmorGirls[uid] {
						if ag != nil && len(s.unlockAGHandbookLocked(uid, ag.TableID, false)) > 0 {
							hbAdded = true
						}
					}
					// AG GUIDs are allocated atomically via s.allocAGUID(); mark global dirty
					// so next_aguid and last_armor_girl_update_time persist to agf_save.db.
					s.markGlobalDirtyLocked()
					if hbAdded {
						s.markPlayerDirtyLocked(uid)
					}
					s.saveDirtyLocked()
				}
				// 注意：此处严禁递增 s.flushGen++，保留已排队的防抖定时器与代次。
				outBuyNum = newBuyNum
				outCost = cost
				outResult = StorePurchaseOK
				curRewards = stagedCurRewards
				itemRewards = stagedItemRewards
			},
		}
	})
	if !committed {
		if storageErr {
			return outBuyNum, outCost, StorePurchaseStorageErr, nil, nil
		}
		return outBuyNum, outCost, outResult, nil, nil
	}
	if outCost > 0 {
		s.RecordCumConsume(int64(uid), currencyID, int64(outCost), ActExtNow())
	}
	return outBuyNum, outCost, outResult, curRewards, itemRewards
}

// encodeStagedPlayerShardRLocked 在调用方持 s.mu.RLock（或 Lock）时装配并编码单个玩家分片及可选全局库快照。
func (s *Store) encodeStagedPlayerShardRLocked(uid int32, needGlobal bool, overlay func(shard *storeSnapshot)) (*encodedDBSnapshot, *encodedDBSnapshot, error) {
	shard, _ := s.assemblePlayerShardSnapshotRLocked(uid)
	if overlay != nil {
		overlay(shard)
	}
	shardEnc, err := encodeSnapshotToDBRows(shard, false)
	if err != nil {
		return nil, nil, err
	}
	var globalEnc *encodedDBSnapshot
	if needGlobal {
		globalEnc, err = s.buildGlobalOnlyEncodedRLocked()
		if err != nil {
			return nil, nil, err
		}
	}
	return globalEnc, shardEnc, nil
}

// writeStagedShardToDisk 在不持 s.mu 的情况下将预编码的单分片（及首次建库时的全局库）写入磁盘。
func writeStagedShardToDisk(tag, snapshotPath string, uid int32, needGlobal bool, globalEnc, shardEnc *encodedDBSnapshot) error {
	shardDir := shardDirForSnapshot(snapshotPath)
	if err := os.MkdirAll(shardDir, 0755); err != nil {
		log.Printf("%s mkdir %s failed: %v", tag, shardDir, err)
		return err
	}
	if needGlobal && globalEnc != nil {
		globalDB := dbPathFor(snapshotPath)
		if _, err := os.Stat(globalDB); os.IsNotExist(err) {
			if err := saveEncodedDB(globalDB, globalEnc); err != nil {
				log.Printf("%s global db init %s failed: %v", tag, globalDB, err)
				return err
			}
		}
	}
	shardPath := shardPathForUID(snapshotPath, uid)
	if err := saveEncodedDB(shardPath, shardEnc); err != nil {
		log.Printf("%s commit to %s failed: %v", tag, shardPath, err)
		return err
	}
	return nil
}
