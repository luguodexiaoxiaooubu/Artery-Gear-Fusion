// M03 商店族扩展状态（3010/3013/3014 + 3006/3009/3011/3012 的数据源）。
//
// 只持久化「服务端必须自己记住」的事实，其余一律读配表：
//   - Slots        : 3013 SetGoods 写入的槽位→奖励池绑定（pos -> rewardPoolId）
//   - ManyPackDays : 3012 多日礼包已领天数（dailypackID -> day）
//   - MonthCards   : 3006 月卡记录（monthcardID -> day/nextGetTime/firstBuy/lastClaimDay/needsOpen）
//   - PushPacks    : 3009/3011 推送礼包（itemID -> resetVersion/cleared）
package storage

import (
	"fmt"
	mathrand "math/rand"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// SlotOverride 是 3013 SetGoods 写入的一个货架槽位绑定。
//
// 协议只携带 pos 与 rewardId，没有 storeId ⇒ 绑定按「全局槽位号」作用于该
// 账号的全部商店（客户端无发送点，按最小可运行兼容实现标注）。
type SlotOverride struct {
	Pos          int32 `json:"pos"`
	RewardPoolID int32 `json:"reward_pool_id"`
	Time         int32 `json:"time"`
}

// MonthCardRecord 是 3006 月卡状态。
type MonthCardRecord struct {
	MonthCardID  int32  `json:"month_card_id"`
	Day          int32  `json:"day"`
	NextGetTime  int32  `json:"next_get_time"`
	FirstBuy     bool   `json:"first_buy,omitempty"`
	NeedsOpen    bool   `json:"needs_open,omitempty"`
	LastClaimDay string `json:"last_claim_day,omitempty"`
	ActivatedAt  int64  `json:"activated_at,omitempty"`
	ExpireTime   int64  `json:"expire_time,omitempty"`
}

// PushPackRecord 是 3009/3011 推送礼包状态。
type PushPackRecord struct {
	ItemID       int32 `json:"item_id"`
	ResetVersion int32 `json:"reset_version"`
	Cleared      bool  `json:"cleared,omitempty"`
}

// SupplyPackRecord 是「每日定点补给」礼包（12017 / DailypackData_Xls）的持有与领取状态。
//
// 与 MonthCards/PushPacks 不同，这一组状态在生产里是**非空**的：
// 客户端对每日补给零发送（UISignMainCtrl type==5 面板没有领取按钮，
// work/device_lua_all/UISignMainCtrl.lua:362-367 只写文案），奖励按
// ItemshowData_Xls「每日首次登陆时自动获取」的语义由服务端在登录时结算，
// 所以「买到第几天、发到第几天」必须由服务端自己记住。
//
// 天序号 DayIndex 统一用 handler.SupplyPackDayIndex 的本地时区日序号，
// 与 unix 秒无关，避免跨时区/夏令时把「今天」算成两天。
type SupplyPackRecord struct {
	ItemID       int32 `json:"item_id"`
	StartDay     int32 `json:"start_day"`
	Days         int32 `json:"days"`
	ClaimDays    int32 `json:"claim_days"`
	LastGrantDay int32 `json:"last_grant_day,omitempty"`
	// NoticeDay 是「最后一次把 needOpen=true 告诉客户端」的日序号。
	// 只有它 != LastGrantDay 才下发 needOpen，避免同一天多次登录连弹首次开启窗。
	NoticeDay int32 `json:"notice_day,omitempty"`
}

// RandomStoreSlot 描述随机装备商店 63004001 货架上的单个持久化半公开盲盒槽位。
type RandomStoreSlot struct {
	Position       int32 `json:"position"`
	GoodsID        int32 `json:"goods_id"`
	SuitID         int32 `json:"suit_id"`
	QualityLevel   int32 `json:"quality_level"`
	EntryNum       int32 `json:"entry_num"`
	GoldenEntryNum int32 `json:"golden_entry_num"`
	Star           int32 `json:"star"`
	Bought         bool  `json:"bought,omitempty"`
}

// RandomStoreShelfState 持久化保存单账号随机商店 63004001 的当前 8 格货架与保底进度。
type RandomStoreShelfState struct {
	DayKey        int32              `json:"day_key"`
	BonusProgress int32              `json:"bonus_progress"` // 累计刷新次数 0..bonusMax(29)
	BonusRate     int32              `json:"bonus_rate"`     // 特别采购进度百分比 0..100
	IsSpecial     bool               `json:"is_special,omitempty"`
	Slots         []*RandomStoreSlot `json:"slots,omitempty"`
}

func cloneRandomStoreShelf(src *RandomStoreShelfState) *RandomStoreShelfState {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.Slots) > 0 {
		cp.Slots = make([]*RandomStoreSlot, len(src.Slots))
		for i, sl := range src.Slots {
			if sl != nil {
				sc := *sl
				cp.Slots[i] = &sc
			}
		}
	}
	return &cp
}

// MallExtState 是一个账号的商店族扩展状态（整体进快照 JSON）。
type MallExtState struct {
	Slots        map[int32]*SlotOverride     `json:"slots,omitempty"`
	ManyPackDays map[int32]int32             `json:"many_pack_days,omitempty"`
	MonthCards   map[int32]*MonthCardRecord  `json:"month_cards,omitempty"`
	PushPacks    map[int32]*PushPackRecord   `json:"push_packs,omitempty"`
	SupplyPacks  map[int32]*SupplyPackRecord `json:"supply_packs,omitempty"`
	// PurchaseCycles 记录「限购累计次数所属的周期键」：storeID -> goodsID -> 周期键。
	// refreshType ∈ {1,6,7,8}（随机商店 05:00 重置 / 每日 / 每周 / 每月限购）的商品写这里；
	// 周期键变化即表示进入新周期，累计次数必须先归零（见 store_purchase_cycle.go）。
	PurchaseCycles map[int32]map[int32]int32 `json:"purchase_cycles,omitempty"`
	// StoreRefreshCycles 记录可每日重置商店（如 63004001 随机商店）当前 storeRefreshes[uid][storeID]
	// 所属的 05:00 CST 重置日键（StoreResetDayKey）。跨过 05:00 后 dbTimes 自动归零。
	StoreRefreshCycles map[int32]int32 `json:"store_refresh_cycles,omitempty"`
	// RandomStoreShelf 持久化随机装备商店 63004001 的当前货架与特别采购进度。
	RandomStoreShelf *RandomStoreShelfState `json:"random_store_shelf,omitempty"`
}

// mallExtStateLocked 取（必要时创建）该账号的商店族扩展状态（调用方持锁）。
func (s *Store) mallExtStateLocked(uid int32) *MallExtState {
	if s.mallExtStates == nil {
		s.mallExtStates = make(map[int32]*MallExtState)
	}
	st := s.mallExtStates[uid]
	if st == nil {
		st = &MallExtState{}
		s.mallExtStates[uid] = st
	}
	if st.Slots == nil {
		st.Slots = map[int32]*SlotOverride{}
	}
	if st.ManyPackDays == nil {
		st.ManyPackDays = map[int32]int32{}
	}
	if st.MonthCards == nil {
		st.MonthCards = map[int32]*MonthCardRecord{}
	}
	if st.PushPacks == nil {
		st.PushPacks = map[int32]*PushPackRecord{}
	}
	if st.SupplyPacks == nil {
		st.SupplyPacks = map[int32]*SupplyPackRecord{}
	}
	if st.PurchaseCycles == nil {
		st.PurchaseCycles = map[int32]map[int32]int32{}
	}
	if st.StoreRefreshCycles == nil {
		st.StoreRefreshCycles = map[int32]int32{}
	}
	return st
}

// SetStoreSlot 写入一个货架槽位绑定（3013），返回落库后的全部绑定（按 pos 升序）。
func (s *Store) SetStoreSlot(uid, pos, rewardPoolID, now int32) []*SlotOverride {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil
	}
	st := s.mallExtStateLocked(uid)
	st.Slots[pos] = &SlotOverride{Pos: pos, RewardPoolID: rewardPoolID, Time: now}
	out := s.storeSlotsLocked(st)
	// 槽位覆盖是「玩家花刷新道具换来的」持久事实，必须排入落盘队列：
	// 本方法原先只改内存，进程重启后 SetGoods 的效果整体消失。
	s.savePlayerLocked(uid)
	return out
}

// StoreSlots 返回全部货架槽位绑定（按 pos 升序）。
func (s *Store) StoreSlots(uid int32) []*SlotOverride {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return nil
	}
	return s.storeSlotsLocked(st)
}

func (s *Store) storeSlotsLocked(st *MallExtState) []*SlotOverride {
	if len(st.Slots) == 0 {
		return nil
	}
	out := make([]*SlotOverride, 0, len(st.Slots))
	for _, o := range st.Slots {
		if o == nil {
			continue
		}
		cp := *o
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Pos < out[j].Pos })
	return out
}

// ManyPackDay 返回多日礼包已领天数（0 表示未开始）。
func (s *Store) ManyPackDay(uid, dailypackID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return 0
	}
	return st.ManyPackDays[dailypackID]
}

// MonthCardRecord 返回月卡记录（ok=false 表示未持有）。
func (s *Store) MonthCard(uid, cardID int32) (*MonthCardRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return nil, false
	}
	rec := st.MonthCards[cardID]
	if rec == nil {
		return nil, false
	}
	cp := *rec
	return &cp, true
}

// SetMonthCard 写入月卡记录（购买链路未实现；保留真实落点，禁止静态假数据）。
func (s *Store) SetMonthCard(uid int32, rec *MonthCardRecord) {
	if rec == nil || rec.MonthCardID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return
	}
	st := s.mallExtStateLocked(uid)
	cp := *rec
	st.MonthCards[rec.MonthCardID] = &cp
	s.savePlayerLocked(uid)
}

// SupplyPack 返回某每日补给礼包的持有/领取状态（ok=false 表示从未激活）。
func (s *Store) SupplyPack(uid, itemID int32) (*SupplyPackRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return nil, false
	}
	rec := st.SupplyPacks[itemID]
	if rec == nil {
		return nil, false
	}
	cp := *rec
	return &cp, true
}

// SetSupplyPack 写入每日补给礼包的持有/领取状态（handler 登录结算时调用）。
func (s *Store) SetSupplyPack(uid int32, rec *SupplyPackRecord) {
	if rec == nil || rec.ItemID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return
	}
	st := s.mallExtStateLocked(uid)
	cp := *rec
	st.SupplyPacks[rec.ItemID] = &cp
	s.savePlayerLocked(uid)
}

// PushPacks 返回全部推送礼包记录（按 itemID 升序）。
func (s *Store) PushPacks(uid int32) []*PushPackRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return nil
	}
	out := make([]*PushPackRecord, 0, len(st.PushPacks))
	for _, r := range st.PushPacks {
		if r == nil {
			continue
		}
		cp := *r
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ItemID < out[j].ItemID })
	return out
}

// ClearPushPacks 清理指定推送礼包（3011 clearPushPack 的服务端语义），
// 返回真正被清理掉的 id 列表（升序）。
func (s *Store) ClearPushPacks(uid int32, itemIDs []int32) []int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil
	}
	st := s.mallExtStateLocked(uid)
	cleared := make([]int32, 0, len(itemIDs))
	for _, id := range itemIDs {
		if id <= 0 {
			continue
		}
		if st.PushPacks[id] == nil {
			continue
		}
		delete(st.PushPacks, id)
		cleared = append(cleared, id)
	}
	if len(cleared) > 0 {
		s.savePlayerLocked(uid)
	}
	sort.Slice(cleared, func(i, j int) bool { return cleared[i] < cleared[j] })
	return cleared
}

// cloneMallExtState returns a deep copy of MallExtState (never nil).
func cloneMallExtState(st *MallExtState) *MallExtState {
	out := &MallExtState{
		Slots:              map[int32]*SlotOverride{},
		ManyPackDays:       map[int32]int32{},
		MonthCards:         map[int32]*MonthCardRecord{},
		PushPacks:          map[int32]*PushPackRecord{},
		SupplyPacks:        map[int32]*SupplyPackRecord{},
		PurchaseCycles:     map[int32]map[int32]int32{},
		StoreRefreshCycles: map[int32]int32{},
	}
	if st == nil {
		return out
	}
	for k, v := range st.Slots {
		if v != nil {
			cp := *v
			out.Slots[k] = &cp
		}
	}
	for k, v := range st.ManyPackDays {
		out.ManyPackDays[k] = v
	}
	for k, v := range st.MonthCards {
		if v != nil {
			cp := *v
			out.MonthCards[k] = &cp
		}
	}
	for k, v := range st.PushPacks {
		if v != nil {
			cp := *v
			out.PushPacks[k] = &cp
		}
	}
	for k, v := range st.SupplyPacks {
		if v != nil {
			cp := *v
			out.SupplyPacks[k] = &cp
		}
	}
	for sID, byGoods := range st.PurchaseCycles {
		cp := make(map[int32]int32, len(byGoods))
		for gID, key := range byGoods {
			cp[gID] = key
		}
		out.PurchaseCycles[sID] = cp
	}
	for sID, dayKey := range st.StoreRefreshCycles {
		out.StoreRefreshCycles[sID] = dayKey
	}
	out.RandomStoreShelf = cloneRandomStoreShelf(st.RandomStoreShelf)
	return out
}

// EnsureRandomStoreShelf 读取（或在首次/跨 05:00 重置日时初始化并持久化）随机商店 63004001 货架。
// buildFn 仅在需要生成新货架时被调用（此时仍持有 s.mu，buildFn 不得回调 Store 加锁方法）。
func (s *Store) EnsureRandomStoreShelf(uid int32, buildFn func(isSpecial bool, prevGoodsIDs map[int32]bool) []*RandomStoreSlot) *RandomStoreShelfState {
	if buildFn == nil {
		return nil
	}
	today := StoreResetDayKeyNow()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil
	}
	st := s.mallExtStateLocked(uid)
	cur := st.RandomStoreShelf
	if cur != nil && len(cur.Slots) > 0 && cur.DayKey == today {
		return cloneRandomStoreShelf(cur)
	}
	var prevProgress, prevRate int32
	if cur != nil {
		// 特别采购保底进度（0..100%）跨日保留；仅每日 05:00 重置当日货架与已购态。
		prevProgress = cur.BonusProgress
		prevRate = cur.BonusRate
	}
	slots := buildFn(false, nil)
	if len(slots) == 0 {
		return nil
	}
	st.RandomStoreShelf = &RandomStoreShelfState{
		DayKey:        today,
		BonusProgress: prevProgress,
		BonusRate:     prevRate,
		IsSpecial:     false,
		Slots:         slots,
	}
	// 跨日生成新货架时一并清掉 63004001 的旧购买计数桶。
	if pByStore := s.playerPurchases[uid]; pByStore != nil {
		delete(pByStore, 63004001)
	}
	if st.PurchaseCycles != nil {
		delete(st.PurchaseCycles, 63004001)
	}
	s.savePlayerLocked(uid)
	return cloneRandomStoreShelf(st.RandomStoreShelf)
}

// SetRandomStoreShelfDayKeyForTest 仅供单测修改 63004001 持久化货架的日键，以模拟跨 05:00 CST 重置。
func (s *Store) SetRandomStoreShelfDayKeyForTest(uid, dayKey int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if st := s.mallExtStates[uid]; st != nil && st.RandomStoreShelf != nil {
		st.RandomStoreShelf.DayKey = dayKey
		s.savePlayerLocked(uid)
	}
}

// RefreshRandomStoreShelfAtomic 在单一 s.mu 临界区内原子执行随机商店 63004001 的 3003 手动刷新：
// 校验上限与货币 → 扣费 → dbTimes+1 → 清空 63004001 已购计数 → 推进特别采购进度（满 100% 时
// 本次触发特别采购并归零）→ 生成并持久化全新 8 格货架。失败时零副作用。
func (s *Store) RefreshRandomStoreShelfAtomic(
	uid, storeID, refreshLimit, bonusThreshold int32,
	currencyID int32,
	priceFn func(used int32) int32,
	buildFn func(isSpecial bool, prevGoodsIDs map[int32]bool) []*RandomStoreSlot,
) (newCount, charged int32, shelf *RandomStoreShelfState, res StoreRefreshResult) {
	if priceFn == nil || buildFn == nil {
		return 0, 0, nil, StoreRefreshBadConfig
	}
	if bonusThreshold <= 0 {
		bonusThreshold = 29
	}
	var spent int32
	s.mu.Lock()
	if s.players[uid] == nil {
		s.mu.Unlock()
		return 0, 0, nil, StoreRefreshNoPlayer
	}
	used, dayKey, _ := s.evalStoreRefreshCountLocked(uid, storeID, true)
	if refreshLimit > 0 && used >= refreshLimit {
		s.mu.Unlock()
		return used, 0, nil, StoreRefreshLimit
	}
	price := priceFn(used)
	if price < 0 {
		s.mu.Unlock()
		return used, 0, nil, StoreRefreshBadConfig
	}
	nowUnix := time.Now().Unix()
	if price > 0 {
		if currencyID <= 0 {
			s.mu.Unlock()
			return used, 0, nil, StoreRefreshBadConfig
		}
		if !s.hasCurrencyAtLocked(uid, currencyID, int64(price), nowUnix) {
			s.mu.Unlock()
			return used, 0, nil, StoreRefreshNoCurrency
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
	if dayKey != 0 {
		s.setStoreRefreshCycleLocked(uid, storeID, dayKey)
	}
	if pByStore := s.playerPurchases[uid]; pByStore != nil {
		delete(pByStore, storeID)
	}
	st := s.mallExtStateLocked(uid)
	if st.PurchaseCycles != nil {
		delete(st.PurchaseCycles, storeID)
	}

	prevShelf := st.RandomStoreShelf
	prevIDs := make(map[int32]bool)
	var prevProgress, prevRate int32
	if prevShelf != nil {
		prevProgress = prevShelf.BonusProgress
		prevRate = prevShelf.BonusRate
		for _, sl := range prevShelf.Slots {
			if sl != nil && sl.GoodsID > 0 {
				prevIDs[sl.GoodsID] = true
			}
		}
	}
	triggerSpecial := prevRate >= 100
	var nextProgress, nextRate int32
	if triggerSpecial {
		nextProgress = 0
		nextRate = 0
	} else {
		nextProgress = prevProgress + 1
		if nextProgress >= bonusThreshold {
			nextProgress = bonusThreshold
			nextRate = 100
		} else {
			nextRate = (nextProgress * 100) / bonusThreshold
		}
	}
	newSlots := buildFn(triggerSpecial, prevIDs)
	st.RandomStoreShelf = &RandomStoreShelfState{
		DayKey:        dayKey,
		BonusProgress: nextProgress,
		BonusRate:     nextRate,
		IsSpecial:     triggerSpecial,
		Slots:         newSlots,
	}
	newCount = byStore[storeID]
	shelf = cloneRandomStoreShelf(st.RandomStoreShelf)
	s.savePlayerLocked(uid)
	s.mu.Unlock()

	if spent > 0 {
		s.RecordCumConsume(int64(uid), currencyID, int64(spent), ActExtNow())
	}
	return newCount, spent, shelf, StoreRefreshOK
}

// BuyRandomStoreSlotAtomic 在单一 s.mu 临界区内原子购买随机商店 63004001 指定槽位：
// 校验 (position, goodsID) 归属当前货架且未购买 → 校验并扣货币 → 标记槽位已购 →
// 严格按槽位预存的 SuitID / EntryNum / GoldenEntryNum 铸造装备实例 → 持久化。
func (s *Store) BuyRandomStoreSlotAtomic(
	uid, storeID, position, goodsID, num int32,
	currencyID, cost int32,
	equipTableID int32,
	cfg *config.ConfigManager,
) (boughtSlot *RandomStoreSlot, shelf *RandomStoreShelfState, rewards []*pb.Reward, res StorePurchaseResult) {
	if num != 1 || cost < 0 || goodsID <= 0 || equipTableID <= 0 || cfg == nil {
		return nil, nil, nil, StorePurchaseInvalidParam
	}
	today := StoreResetDayKeyNow()
	nowUnix := time.Now().Unix()

	s.mu.Lock()
	if s.players[uid] == nil {
		s.mu.Unlock()
		return nil, nil, nil, StorePurchaseNoPlayer
	}
	st := s.mallExtStateLocked(uid)
	cur := st.RandomStoreShelf
	if cur == nil || cur.DayKey != today || position < 0 || int(position) >= len(cur.Slots) {
		s.mu.Unlock()
		return nil, nil, nil, StorePurchaseInvalidParam
	}
	slot := cur.Slots[position]
	if slot == nil || slot.GoodsID != goodsID {
		s.mu.Unlock()
		return nil, nil, nil, StorePurchaseInvalidParam
	}
	if slot.Bought {
		s.mu.Unlock()
		return nil, nil, nil, StorePurchaseLimit
	}
	if cost > 0 && !s.hasCurrencyAtLocked(uid, currencyID, int64(cost), nowUnix) {
		s.mu.Unlock()
		return nil, nil, nil, StorePurchaseNoCurrency
	}

	spec := EquipMintSpec{
		SuitID:            slot.SuitID,
		ExactSubAttrCount: int(slot.EntryNum),
		MinGoldCount:      int(slot.GoldenEntryNum),
		ForceRandom:       true,
	}
	eq := s.mintDropEquipWithSpecLocked(uid, cfg, equipTableID, spec, nil)
	if eq == nil {
		s.mu.Unlock()
		return nil, nil, nil, StorePurchaseStorageErr
	}

	if cost > 0 {
		s.deductCurrencyAtLocked(uid, currencyID, int64(cost), nowUnix)
		s.recordCurrencySpendTaskLocked(uid, currencyID, cost)
		s.recomputeTaskProgressLocked(uid)
	}
	slot.Bought = true
	if s.playerPurchases == nil {
		s.playerPurchases = make(map[int32]map[int32]map[int32]int32)
	}
	if s.playerPurchases[uid] == nil {
		s.playerPurchases[uid] = make(map[int32]map[int32]int32)
	}
	if s.playerPurchases[uid][storeID] == nil {
		s.playerPurchases[uid][storeID] = make(map[int32]int32)
	}
	s.playerPurchases[uid][storeID][goodsID]++
	s.setPurchaseCycleLocked(uid, storeID, goodsID, today)

	sc := *slot
	boughtSlot = &sc
	shelf = cloneRandomStoreShelf(cur)
	rewards = []*pb.Reward{counterfeitEquipReward(equipTableID, eq)}
	s.savePlayerLocked(uid)
	s.mu.Unlock()

	if cost > 0 {
		s.RecordCumConsume(int64(uid), currencyID, int64(cost), ActExtNow())
	}
	return boughtSlot, shelf, rewards, StorePurchaseOK
}

// NextDailyResetUnix computes the next 05:00 CST (UTC+8) reset unix timestamp (matching 5 AM daily reset).
func NextDailyResetUnix(now time.Time) int32 {
	loc := config.CSTLocation()
	now = now.In(loc)
	reset := time.Date(now.Year(), now.Month(), now.Day(), 5, 0, 0, 0, loc)
	if !reset.After(now) {
		reset = reset.AddDate(0, 0, 1)
	}
	return int32(reset.Unix())
}

// MonthCards returns all persisted MonthCard records sorted by MonthCardID.
func (s *Store) MonthCards(uid int32) []*MonthCardRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil || len(st.MonthCards) == 0 {
		return nil
	}
	out := make([]*MonthCardRecord, 0, len(st.MonthCards))
	for _, rec := range st.MonthCards {
		if rec == nil || rec.MonthCardID <= 0 {
			continue
		}
		cp := *rec
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MonthCardID < out[j].MonthCardID })
	return out
}

// grantRoutedRewardsAndShowAvatarLocked grants rewards across all 14 domains (caller holds s.mu write lock)
// and unlocks any companion FashionData.ShowAvatar HeadIcon.
func (s *Store) grantRoutedRewardsAndShowAvatarLocked(uid int32, cfg *config.ConfigManager, rewards []*pb.Reward, out *GrantResult) {
	if len(rewards) == 0 {
		return
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if out == nil {
		out = &GrantResult{}
	}
	rnd := mathrand.New(mathrand.NewSource(time.Now().UnixNano()))
	p := s.players[uid]
	for _, rw := range rewards {
		if rw == nil {
			continue
		}
		defID := rw.GetDefId()
		cnt := rw.GetCount()
		if defID <= 0 || cnt <= 0 {
			continue
		}
		if s.IsPrestigeItem(defID) {
			s.addPrestigeLocked(uid, defID, cnt)
			out.Rewards = append(out.Rewards, &pb.Reward{DefId: proto.Int32(defID), Count: proto.Int32(cnt)})
			continue
		}
		// Ensure fashions from FashionDataTable unlock even if absent from legacy FashionOwnerMap.
		if fd, isFashion := config.GetFashionData(defID); isFashion && fd != nil && p != nil {
			prevLen := len(p.OwnFashions)
			p.OwnFashions = appendUniqueInt32(p.OwnFashions, defID)
			if len(p.OwnFashions) > prevLen {
				out.Fashions = append(out.Fashions, defID)
			}
			if fd.ShowAvatar > 0 {
				prevIcons := len(p.HeadIcons)
				p.HeadIcons = ensureOwnedID(p.HeadIcons, fd.ShowAvatar)
				if len(p.HeadIcons) > prevIcons {
					out.HeadIcons = append(out.HeadIcons, fd.ShowAvatar)
				}
			}
			out.Rewards = append(out.Rewards, buildTypedReward(cfg, defID, cnt))
			continue
		}
		s.grantSingleRewardLocked(uid, defID, cnt, cfg, rnd, out)
	}
}

// MonthCardCanBuy checks whether cardID can be purchased/extended under MonthcardData maxNum.
func (s *Store) MonthCardCanBuy(uid, cardID, daysPerBuy, maxNum int32) bool {
	if s == nil || uid <= 0 || cardID <= 0 || daysPerBuy <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return true
	}
	return monthCardCanBuyLocked(st.MonthCards[cardID], daysPerBuy, maxNum)
}

// ClearMonthCardNeedsOpen clears NeedsOpen after an expired final-day 3006 notice has been emitted.
func (s *Store) ClearMonthCardNeedsOpen(uid, cardID int32) {
	if s == nil || uid <= 0 || cardID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.mallExtStates[uid]
	if st == nil {
		return
	}
	if rec := st.MonthCards[cardID]; rec != nil && rec.NeedsOpen {
		rec.NeedsOpen = false
		s.savePlayerLocked(uid)
	}
}

// monthCardCanBuyLocked checks MonthcardData maxNum semantics matching UIStoreCtrl.lua:6797:
// math.ceil((monthData.day + 1) / monthXls.time) < maxNum.
func monthCardCanBuyLocked(rec *MonthCardRecord, daysPerBuy, maxNum int32) bool {
	if maxNum <= 0 || daysPerBuy <= 0 || rec == nil || rec.Day <= 0 {
		return true
	}
	currentTimes := (rec.Day + 1 + daysPerBuy - 1) / daysPerBuy
	return currentTimes < maxNum
}

// activateOrExtendMonthCardLocked activates or extends a MonthCard and grants buyRewards + day-1 dailyRewards atomically.
// Caller must hold s.mu write lock.
func (s *Store) activateOrExtendMonthCardLocked(
	uid int32, cfg *config.ConfigManager,
	cardID, daysPerBuy, maxNum int32, claimDay string, now time.Time,
	buyRewards, dailyRewards []*pb.Reward,
) (*MonthCardRecord, *GrantResult, bool, string) {
	if cardID <= 0 || daysPerBuy <= 0 || s.players[uid] == nil {
		return nil, nil, false, "invalid"
	}
	st := s.mallExtStateLocked(uid)
	existing := st.MonthCards[cardID]
	if !monthCardCanBuyLocked(existing, daysPerBuy, maxNum) {
		return nil, nil, false, "limit"
	}
	out := &GrantResult{}
	s.grantRoutedRewardsAndShowAvatarLocked(uid, cfg, buyRewards, out)

	isNewActivation := existing == nil || existing.Day <= 0
	var rec *MonthCardRecord
	if isNewActivation {
		rec = &MonthCardRecord{
			MonthCardID: cardID,
			Day:         daysPerBuy,
			FirstBuy:    true,
			NeedsOpen:   true,
			ActivatedAt: now.Unix(),
		}
		// Day-1 dailyReward is delivered immediately on activation (day becomes time - 1, e.g. 29),
		// matching MonthCardDataMananger.lua:93 (day==29 && firstBuy) with 0 callers for 3007.
		if len(dailyRewards) > 0 {
			s.grantRoutedRewardsAndShowAvatarLocked(uid, cfg, dailyRewards, out)
			rec.Day--
			rec.LastClaimDay = claimDay
		}
	} else {
		cp := *existing
		rec = &cp
		rec.Day += daysPerBuy
		rec.FirstBuy = false
		rec.NeedsOpen = false
		if rec.LastClaimDay != claimDay && len(dailyRewards) > 0 && rec.Day > 0 {
			s.grantRoutedRewardsAndShowAvatarLocked(uid, cfg, dailyRewards, out)
			rec.Day--
			rec.LastClaimDay = claimDay
			rec.NeedsOpen = true
		}
	}
	rec.NextGetTime = NextDailyResetUnix(now)
	if rec.Day > 0 {
		rec.ExpireTime = int64(rec.NextGetTime) + int64(rec.Day)*86400
	} else {
		rec.ExpireTime = now.Unix()
	}
	st.MonthCards[cardID] = rec
	cp := *rec
	return &cp, out, true, ""
}

// BuyMonthCardGoodsAtomic purchases a MonthCard goods in 3002 atomically (limit + currency + MonthCard activation + 14-domain rewards).
func (s *Store) BuyMonthCardGoodsAtomic(
	uid, storeID, goodsID, timesLimit int32, cycle int32, currencyID, cost int32,
	cfg *config.ConfigManager, cardID, daysPerBuy, maxNum int32, claimDay string, now time.Time,
	buyRewards, dailyRewards []*pb.Reward,
) (int32, StorePurchaseResult, *MonthCardRecord, *GrantResult) {
	if storeID <= 0 || goodsID <= 0 || cost < 0 || cardID <= 0 || daysPerBuy <= 0 {
		return 0, StorePurchaseInvalidParam, nil, nil
	}
	s.saveMu.Lock()
	defer s.saveMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.players[uid]
	if p == nil {
		return 0, StorePurchaseNoPlayer, nil, nil
	}
	var currentBuy int32
	if s.playerPurchases != nil {
		if byStore := s.playerPurchases[uid]; byStore != nil {
			if byGoods := byStore[storeID]; byGoods != nil {
				currentBuy = byGoods[goodsID]
			}
		}
	}
	cycleKey := PurchaseCycleKeyNow(cycle)
	cycleReset := false
	if cycleKey != 0 {
		if recorded := s.purchaseCycleLocked(uid, storeID, goodsID); recorded != 0 && recorded != cycleKey {
			currentBuy = 0
			cycleReset = true
		}
	}
	if timesLimit > 0 && int64(currentBuy)+1 > int64(timesLimit) {
		return currentBuy, StorePurchaseLimit, nil, nil
	}
	st := s.mallExtStateLocked(uid)
	if !monthCardCanBuyLocked(st.MonthCards[cardID], daysPerBuy, maxNum) {
		return currentBuy, StorePurchaseLimit, nil, nil
	}
	if cost > 0 && !s.costBalanceLocked(uid, currencyID, cost) {
		return currentBuy, StorePurchaseNoCurrency, nil, nil
	}
	if cost > 0 {
		s.debitCostLocked(uid, currencyID, cost)
		switch currencyID {
		case pb.CoinGold:
			s.recordTaskEventLocked(uid, TaskCounterGoldSpent, cost)
		case pb.CoinDiamond:
			s.recordTaskEventLocked(uid, TaskCounterDiamondSpent, cost)
		case pb.CoinStrength:
			s.recordTaskEventLocked(uid, TaskCounterEnergySpent, cost)
		}
		s.recomputeTaskProgressLocked(uid)
	}
	if cycleKey != 0 {
		if st.PurchaseCycles == nil {
			st.PurchaseCycles = map[int32]map[int32]int32{}
		}
		if st.PurchaseCycles[storeID] == nil {
			st.PurchaseCycles[storeID] = map[int32]int32{}
		}
		st.PurchaseCycles[storeID][goodsID] = cycleKey
	}
	if s.playerPurchases == nil {
		s.playerPurchases = map[int32]map[int32]map[int32]int32{}
	}
	if s.playerPurchases[uid] == nil {
		s.playerPurchases[uid] = map[int32]map[int32]int32{}
	}
	if s.playerPurchases[uid][storeID] == nil {
		s.playerPurchases[uid][storeID] = map[int32]int32{}
	}
	if cycleReset {
		delete(s.playerPurchases[uid][storeID], goodsID)
	}
	s.playerPurchases[uid][storeID][goodsID]++
	newBuyNum := s.playerPurchases[uid][storeID][goodsID]

	rec, grantRes, ok, reason := s.activateOrExtendMonthCardLocked(uid, cfg, cardID, daysPerBuy, maxNum, claimDay, now, buyRewards, dailyRewards)
	if !ok {
		if reason == "limit" {
			return currentBuy, StorePurchaseLimit, nil, nil
		}
		return currentBuy, StorePurchaseInvalidParam, nil, nil
	}
	s.savePlayerLocked(uid)
	return newBuyNum, StorePurchaseOK, rec, grantRes
}

// SettleMonthCardRechargeOrder settles a 10116 EndRecharge order that activates/extends a MonthCard idempotently.
func (s *Store) SettleMonthCardRechargeOrder(
	uid int32, outTradeNo string, cfg *config.ConfigManager,
	cardID, daysPerBuy, maxNum int32, claimDay string, now time.Time,
	buyRewards, dailyRewards []*pb.Reward,
) (*model.RechargeOrder, *MonthCardRecord, *GrantResult, RechargeSettleResult) {
	if outTradeNo == "" {
		return nil, nil, nil, RechargeSettleNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.players[uid]
	if p == nil {
		return nil, nil, nil, RechargeSettleNotFound
	}
	var order *model.RechargeOrder
	for _, o := range p.RechargeOrders {
		if o != nil && o.OutTradeNo == outTradeNo {
			order = o
			break
		}
	}
	if order == nil {
		return nil, nil, nil, RechargeSettleNotFound
	}
	if order.Status == 2 {
		cp := *order
		return &cp, nil, nil, RechargeSettleReplay
	}
	rec, grantRes, ok, _ := s.activateOrExtendMonthCardLocked(uid, cfg, cardID, daysPerBuy, maxNum, claimDay, now, buyRewards, dailyRewards)
	if !ok {
		// Payment order exists in ledger; do not leave client looping if already at maxNum: grant buyRewards fallback or mark status=2 cleanly.
		out := &GrantResult{}
		s.grantRoutedRewardsAndShowAvatarLocked(uid, cfg, buyRewards, out)
		grantRes = out
	}
	order.Status = 2
	order.ConfirmedAt = now.Unix()
	p.UpdatedAt = now.Unix()
	s.savePlayerLocked(uid)
	cp := *order
	return &cp, rec, grantRes, RechargeSettleOK
}

// SettleRechargeOrderRouted settles a 10116 EndRecharge order atomically using 14-domain routing + companion showAvatar unlock.
func (s *Store) SettleRechargeOrderRouted(uid int32, outTradeNo string, cfg *config.ConfigManager, rewards []*pb.Reward, now int64) (*model.RechargeOrder, *GrantResult, RechargeSettleResult) {
	if outTradeNo == "" {
		return nil, nil, RechargeSettleNotFound
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	p := s.players[uid]
	if p == nil {
		return nil, nil, RechargeSettleNotFound
	}
	var order *model.RechargeOrder
	for _, o := range p.RechargeOrders {
		if o != nil && o.OutTradeNo == outTradeNo {
			order = o
			break
		}
	}
	if order == nil {
		return nil, nil, RechargeSettleNotFound
	}
	if order.Status == 2 {
		cp := *order
		return &cp, nil, RechargeSettleReplay
	}
	out := &GrantResult{}
	s.grantRoutedRewardsAndShowAvatarLocked(uid, cfg, rewards, out)
	order.Status = 2
	order.ConfirmedAt = now
	p.UpdatedAt = now
	s.savePlayerLocked(uid)
	cp := *order
	return &cp, out, RechargeSettleOK
}

// ClaimDailyMonthCard delivers one daily MonthCard reward on login if rec.Day > 0 and rec.LastClaimDay != claimDay.
func (s *Store) ClaimDailyMonthCard(uid int32, cfg *config.ConfigManager, cardID int32, claimDay string, now time.Time, dailyRewards []*pb.Reward) (*MonthCardRecord, *GrantResult, bool) {
	if cardID <= 0 || claimDay == "" {
		return nil, nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return nil, nil, false
	}
	st := s.mallExtStateLocked(uid)
	rec := st.MonthCards[cardID]
	if rec == nil || rec.Day <= 0 || rec.LastClaimDay == claimDay {
		return nil, nil, false
	}
	out := &GrantResult{}
	s.grantRoutedRewardsAndShowAvatarLocked(uid, cfg, dailyRewards, out)
	rec.Day--
	rec.FirstBuy = false
	rec.NeedsOpen = true
	rec.LastClaimDay = claimDay
	rec.NextGetTime = NextDailyResetUnix(now)
	if rec.Day > 0 {
		rec.ExpireTime = int64(rec.NextGetTime) + int64(rec.Day)*86400
	} else {
		rec.ExpireTime = now.Unix()
	}
	s.savePlayerLocked(uid)
	cp := *rec
	return &cp, out, true
}

func monthCardServiceClaimDay(now time.Time) string {
	now = now.In(config.CSTLocation())
	if now.Hour() < 5 {
		now = now.Add(-24 * time.Hour)
	}
	return now.Format("2006-01-02")
}

// SettleDailyMonthCardRewards 按 5 点服务日幂等结算玩家有效月卡的每日补给邮件（走 14 域全路由：
// 投递含 MonthcardData_Xls.dailyReward 的系统邮件，玩家领取 11002 时经 ClaimMailsAndGrantRewards
// 路由入账）。仅对已持有有效月卡（Day > 0 且本日未领）的玩家生效，绝不无故白送。返回投递封数。
func (s *Store) SettleDailyMonthCardRewards(uid int32, now time.Time) int {
	if s == nil || uid <= 0 {
		return 0
	}
	if now.IsZero() {
		now = time.Now()
	}
	claimDay := monthCardServiceClaimDay(now)

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return 0
	}
	st := s.mallExtStates[uid]
	if st == nil || len(st.MonthCards) == 0 {
		return 0
	}

	cfg := config.GetConfigManager()
	var cardIDs []int32
	for id, rec := range st.MonthCards {
		if rec != nil && id > 0 && rec.Day > 0 && rec.LastClaimDay != claimDay {
			cardIDs = append(cardIDs, id)
		}
	}
	if len(cardIDs) == 0 {
		return 0
	}
	sort.Slice(cardIDs, func(i, j int) bool { return cardIDs[i] < cardIDs[j] })

	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	var maxMailID int32 = 100000
	for _, m := range s.playerMails[uid] {
		if m != nil && m.ID > maxMailID {
			maxMailID = m.ID
		}
	}

	delivered := 0
	nowUnix := now.Unix()
	for _, cardID := range cardIDs {
		rec := st.MonthCards[cardID]
		if rec == nil || rec.Day <= 0 || rec.LastClaimDay == claimDay {
			continue
		}
		var mc *config.MonthCardDataEntry
		var ok bool
		if cfg != nil {
			mc, ok = cfg.GetMonthCard(cardID)
		}
		if (!ok || mc == nil) && cardID > 0 {
			mc, ok = config.GetMonthCardData(cardID)
		}
		if !ok || mc == nil || len(mc.DailyReward) == 0 {
			continue
		}
		rewards := make([]*model.PlayerItem, 0, len(mc.DailyReward))
		for _, rw := range mc.DailyReward {
			if rw.ItemID <= 0 || rw.RewardNum <= 0 {
				continue
			}
			rewards = append(rewards, &model.PlayerItem{
				ID:    rw.ItemID,
				Count: rw.RewardNum,
			})
		}
		if len(rewards) == 0 {
			continue
		}

		maxMailID++
		rec.Day--
		rec.FirstBuy = false
		rec.NeedsOpen = true
		rec.LastClaimDay = claimDay
		rec.NextGetTime = NextDailyResetUnix(now)
		if rec.Day > 0 {
			rec.ExpireTime = int64(rec.NextGetTime) + int64(rec.Day)*86400
		} else {
			rec.ExpireTime = nowUnix
		}

		mail := &model.PlayerMail{
			ID:      maxMailID,
			Type:    0,
			MailID:  0,
			Start:   int32(nowUnix),
			Time:    int32(nowUnix + mailMaxAgeSeconds),
			Status:  0,
			Receive: 0,
			Rewards: rewards,
			Title:   "月卡每日补给",
			Content: fmt.Sprintf("月卡每日补给已送达，当前剩余 %d 天。", rec.Day),
			From:    "后勤部",
		}
		s.playerMails[uid] = append(s.playerMails[uid], mail)
		delivered++
	}
	if delivered > 0 {
		s.enforceMailboxGovernanceLocked(uid, nowUnix)
		s.savePlayerLocked(uid)
	}
	return delivered
}
