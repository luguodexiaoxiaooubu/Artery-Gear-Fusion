package storage

// 商店限购的「周期」维度（refreshType 6=每日 / 7=每周 / 8=每月）。
//
// 为什么必须由服务端自己记住：GoodsData_Xls.times 是限购总量，而
// refreshType 说明这个总量按什么周期重置。客户端 UIStoreCtrl.lua:5591-5653
// 的限购文案逐字取值：
//
//	times == -1            → store_nolimit1（不限购）
//	times - buyNum <= 0    → soldout
//	refreshType[1] ∈ 6/7/8 → "store_limit_"..refreshType[1] .. 剩余 .. "/" .. times
//	否则                   → store_limit_0
//
// I18nData_Xls_1.lua:23103-23107 给出文案：
// store_limit_0="限购" store_limit_6="每日限购" store_limit_7="每周限购"
// store_limit_8="每月限购" store_limit_9="赛季限购"。
//
// ⇒ 每日/每周/每月限购的商品，客户端显示的就是「今天/本周/本月还能买几次」，
// 服务端若只单调累加（旧行为），玩家第二天再买会被 BuyCountLimit 顶回去，
// 而客户端格子明明是「剩余 1 次」可点状态 —— 这正是「购买不生效」的一类。
//
// 周期键设计：用「该周期起点所在的本地日序号」作为周期键，每日=当天日序号、
// 每周=本周一、每月=本月 1 日（日序号定义与 handler.SupplyPackDayIndex 一致：
// 按本地时区的 y/m/d 折算 1970-01-01=0，避免用 unix/86400 在 UTC 切日）。
// 只存 int32 周期键即可判定是否需要清零，不需要存时间戳。

import (
	"time"

	"server/config"
)

// 限购周期常量（与客户端 CONST.GOODS_REFRESH_TYPE / refreshType 列一致）。
const (
	// PurchaseCycleNone 表示该商品不限周期重置（times 是终身总量）。
	PurchaseCycleNone int32 = 0
	// PurchaseCycleStoreRefreshDaily 对应 refreshType=1（随机装备商店 63004001 全部 180 件 91900xxx）：
	// 每日 05:00 CST 随商店自动重置（与 handler/store.go storeResetAnchorHour 一致），
	// 且在玩家手动触发 3003 StoreRefresh 时立刻清零。
	PurchaseCycleStoreRefreshDaily int32 = 1
	// PurchaseCycleDaily 每日重置（refreshType 6，客户端「每日限购」）。
	PurchaseCycleDaily int32 = 6
	// PurchaseCycleWeekly 每周重置（refreshType 7，客户端「每周限购」）。
	PurchaseCycleWeekly int32 = 7
	// PurchaseCycleMonthly 每月重置（refreshType 8，客户端「每月限购」）。
	PurchaseCycleMonthly int32 = 8
)

// StoreResetAnchorHour 是商店每日刷新重置整点（北京时间 05:00 CST），
// 与 handler/store.go 的 storeResetAnchorHour / NextDailyResetUnix 保持同一锚点。
const StoreResetAnchorHour = 5

// StoreResetDayKey 返回时刻 t 所属的「05:00 CST 商店重置日」日序号（05:00 前归属前一日）。
func StoreResetDayKey(t time.Time) int32 {
	shifted := t.In(config.CSTLocation()).Add(-time.Duration(StoreResetAnchorHour) * time.Hour)
	y, m, d := shifted.Date()
	return int32(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// StoreResetDayKeyNow 返回当前北京时间所属的 05:00 商店重置日键。
func StoreResetDayKeyNow() int32 { return StoreResetDayKey(config.NowCST()) }

// PurchaseCycleOf 从 refreshType 列表里取出限购周期。
//
// 只看首元素：客户端 UIStoreCtrl.lua:5615 的文案判定就是 refreshType[1]，
// 服务端必须与客户端显示口径一致；另外 refreshType[1]==1 全表仅用于随机商店
// 63004001（91900001..91900180），按 05:00 CST 每日重置并在 3003 手动刷新时清零。
// 其它取值（0/2/3/5/9）一律视为不按本模块自动重置。
func PurchaseCycleOf(refreshType []int32) int32 {
	if len(refreshType) == 0 {
		return PurchaseCycleNone
	}
	switch refreshType[0] {
	case PurchaseCycleStoreRefreshDaily, PurchaseCycleDaily, PurchaseCycleWeekly, PurchaseCycleMonthly:
		return refreshType[0]
	}
	return PurchaseCycleNone
}

// localDayIndex 把时间点折算成北京时间（CST）的日序号（1970-01-01 = 0）。
func localDayIndex(t time.Time) int32 {
	t = t.In(config.CSTLocation())
	y, m, d := t.Date()
	return int32(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

// PurchaseCycleKey 返回 cycle 在时刻 t 所处周期的周期键。
//
//   - 每日：当天日序号；
//   - 每周：本周一（Go 的 Weekday 周日=0，故要把周日算成上一周的第 6 天）；
//   - 每月：本月 1 日；
//   - 其它：0（不参与周期重置）。
//
// 用「本地时区的日历字段」而不是固定秒数，避免夏令时切换周出现 167/169 小时
// 的周把两次重置并成一次。
func PurchaseCycleKey(cycle int32, t time.Time) int32 {
	loc := config.CSTLocation()
	t = t.In(loc)
	switch cycle {
	case PurchaseCycleStoreRefreshDaily:
		return StoreResetDayKey(t)
	case PurchaseCycleDaily:
		return localDayIndex(t)
	case PurchaseCycleWeekly:
		offset := (int(t.Weekday()) + 6) % 7 // 周一=0 … 周日=6
		monday := time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, -offset)
		return localDayIndex(monday)
	case PurchaseCycleMonthly:
		first := time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, loc)
		return localDayIndex(first)
	}
	return 0
}

// PurchaseCycleKeyNow 返回 cycle 在当前北京时间（CST）的周期键。
func PurchaseCycleKeyNow(cycle int32) int32 { return PurchaseCycleKey(cycle, config.NowCST()) }

// PurchaseCycle 返回某玩家在某商店某商品上的「当前周期键」。
func (s *Store) PurchaseCycle(uid, storeID, goodsID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.purchaseCycleLocked(uid, storeID, goodsID)
}

func (s *Store) purchaseCycleLocked(uid, storeID, goodsID int32) int32 {
	st := s.mallExtStates[uid]
	if st == nil {
		return 0
	}
	byStore := st.PurchaseCycles[storeID]
	if byStore == nil {
		return 0
	}
	return byStore[goodsID]
}

// PurchaseCountForCycle 返回「当前周期内」的累计购买次数（t8）。
//
// 为什么必须有这个读接口：客户端 UIStoreCtrl.lua:3507-3515（SetGiftCellClick）
// 与 :3173-3181（SetNormalCellClick）都是
//
//	if nowgoodData.times ~= -1 and (times - tempgooddata.buyNum) <= 0 then return end
//
// 即 buyNum 达到 times 时格子直接点不动（UIStoreCtrl.lua:5591-5653 还会把文案
// 换成 soldout）。若服务端只在「下单那一刻」才 rollPurchaseCycleLocked 归零，
// 而货架下发的 BuyNum 仍是上个周期的累计值，那么每日/每周/每月限购的商品在
// 周期切换后**客户端永远点不动** —— 服务端允许买、客户端不发包，用户看到的就是
// 「购买不生效」。因此下发 BuyNum 必须与下单判定使用同一口径。
func (s *Store) PurchaseCountForCycle(uid, storeID, goodsID, cycle int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	raw := int32(0)
	if byStore := s.playerPurchases[uid]; byStore != nil {
		if byGoods := byStore[storeID]; byGoods != nil {
			raw = byGoods[goodsID]
		}
	}
	if raw == 0 {
		return 0
	}
	key := PurchaseCycleKeyNow(cycle)
	if key == 0 {
		return raw
	}
	// 周期键不为 0（该商品按日/周/月重置）时，只有「计数所属周期 == 当前周期」
	// 才把累计值算作本周期已购；否则本周期尚未买过，显示 0。
	//
	// recorded == 0 的语义是「没有任何周期证据」（老存档 / 直接写计数），此时
	// 保守按本周期已购处理：显示真实累计值，避免把限购凭空放宽。必须与
	// BuyStoreGoodsAtomicWithCycle 的预检口径一致，否则会出现「货架说已售罄、
	// 服务端却愿意卖」的口径漂移。
	if recorded := s.purchaseCycleLocked(uid, storeID, goodsID); recorded != 0 && recorded != key {
		return 0
	}
	return raw
}

// SetPurchaseCycle 记录某商品计数所属的周期键（调用方持写锁）。
func (s *Store) setPurchaseCycleLocked(uid, storeID, goodsID, key int32) {
	if key == 0 {
		return
	}
	st := s.mallExtStateLocked(uid)
	if st.PurchaseCycles == nil {
		st.PurchaseCycles = map[int32]map[int32]int32{}
	}
	byStore := st.PurchaseCycles[storeID]
	if byStore == nil {
		byStore = make(map[int32]int32)
		st.PurchaseCycles[storeID] = byStore
	}
	byStore[goodsID] = key
}
