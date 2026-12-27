package handler

import (
	"encoding/json"
	"log"
	mathrand "math/rand"
	"sync/atomic"
	"time"

	"server/config"
	"server/game"
	"server/pb"
	"server/storage"
)

const (
	// randomEquipStoreID 是随机装备商店（StoreData_Xls 63004001）。
	randomEquipStoreID int32 = 63004001
	// randomEquipShelfSize 每次刷新展示的装备槽位数（对齐 Systemconfig[99900230] 备注「0到8个」）。
	randomEquipShelfSize = 8
	// randomEquipGoldShowType 随机商店金词条展示方式 = 2（仅展示是否有金词条，避免读 GoodsData.goldNumberMin=0 出现「必出0金词条」）。
	randomEquipGoldShowType int32 = 2
	// sysCfgRandomStoreGoldSlots 随机商店最高品质且含金词条装备数量权重（data3=[[1,10]]）。
	sysCfgRandomStoreGoldSlots int32 = 99900230
	// sysCfgRandomStoreGoldMin 随机商店保底装备的最少金词条数（data1=1）。
	sysCfgRandomStoreGoldMin int32 = 99900231
	// defaultRandomBonusThreshold StoreData[63004001].bonusNum[0] 缺省回退值（原版配表 29）。
	defaultRandomBonusThreshold int32 = 29
)

var randomEquipRandSeq uint64

func newRandomEquipRand() *mathrand.Rand {
	seq := atomic.AddUint64(&randomEquipRandSeq, 1)
	return mathrand.New(mathrand.NewSource(time.Now().UnixNano() ^ int64(seq*0x9e3779b97f4a7c15)))
}

// randomStorePoolForLevel 按玩家目标歼灭最高通关层数与 StorelimitData(type=7) 过滤 91900xxx 货池，
// 并返回全量解锁池、最高 RandomBonusLvl 子池及最高 RandomBonusLvl 值。
func (h *StoreHandler) randomStorePoolForLevel(storeCfg *config.StoreConfig, clearLevel int32) (unlocked, topTier []*config.GoodsConfig, maxBonusLvl int32) {
	all := h.storeShelfPool(storeCfg)
	if len(all) == 0 {
		return nil, nil, 0
	}
	unlocked = make([]*config.GoodsConfig, 0, len(all))
	for _, g := range all {
		if g == nil {
			continue
		}
		if randomGoodsUnlockedAtLevel(g, clearLevel) {
			unlocked = append(unlocked, g)
		}
	}
	if len(unlocked) == 0 {
		// 极简测试环境缺失 StorelimitData 时保守回退全池，避免空货架。
		unlocked = append(unlocked, all...)
	}
	for _, g := range unlocked {
		if g.RandomBonusLvl > maxBonusLvl {
			maxBonusLvl = g.RandomBonusLvl
		}
	}
	topTier = make([]*config.GoodsConfig, 0, len(unlocked))
	for _, g := range unlocked {
		if g.RandomBonusLvl == maxBonusLvl {
			topTier = append(topTier, g)
		}
	}
	if len(topTier) == 0 {
		topTier = unlocked
	}
	return unlocked, topTier, maxBonusLvl
}

// randomGoodsUnlockedAtLevel 按 GoodsData.randomPoolLimit → StorelimitData(type=7, [lo, hi)) 判定解锁。
// 配表语义（6353801..6353808）：lo <= clearLevel 且 (hi == 0 || clearLevel < hi)。
func randomGoodsUnlockedAtLevel(g *config.GoodsConfig, clearLevel int32) bool {
	if g == nil {
		return false
	}
	if len(g.RandomPoolLimit) == 0 {
		return true
	}
	for _, limID := range g.RandomPoolLimit {
		lim, ok := config.GetStoreLimit(limID)
		if !ok || lim == nil || lim.Type != 7 || len(lim.LimitParamAint) < 2 {
			continue
		}
		lo := lim.LimitParamAint[0]
		hi := lim.LimitParamAint[1]
		if clearLevel < lo {
			return false
		}
		if hi > 0 && clearLevel >= hi {
			return false
		}
	}
	return true
}

func (h *StoreHandler) rollRandomStoreGoldSlotCount(rnd *mathrand.Rand) int {
	if h.cfg != nil {
		if sc, ok := h.cfg.GetSystemConfig(sysCfgRandomStoreGoldSlots); ok && sc != nil && len(sc.Data3) > 0 {
			var pairs [][]int32
			if err := json.Unmarshal(sc.Data3, &pairs); err == nil && len(pairs) > 0 {
				var total int32
				for _, pair := range pairs {
					if len(pair) >= 2 && pair[1] > 0 {
						total += pair[1]
					}
				}
				if total > 0 {
					draw := rnd.Int31n(total)
					for _, pair := range pairs {
						if len(pair) < 2 || pair[1] <= 0 {
							continue
						}
						draw -= pair[1]
						if draw < 0 {
							n := int(pair[0])
							if n < 0 {
								return 0
							}
							if n > randomEquipShelfSize {
								return randomEquipShelfSize
							}
							return n
						}
					}
				}
			}
		}
	}
	return 1
}

func (h *StoreHandler) randomStoreGoldMin() int32 {
	if h.cfg != nil {
		if sc, ok := h.cfg.GetSystemConfig(sysCfgRandomStoreGoldMin); ok && sc != nil {
			if v := sc.Data1Int(); v > 0 {
				if v > int32(game.MaxSubAttrHardCap) {
					return int32(game.MaxSubAttrHardCap)
				}
				return v
			}
		}
	}
	return 1
}

func pickUniqueRandomGoods(pool []*config.GoodsConfig, need int, used, prevIDs map[int32]bool, rnd *mathrand.Rand) []*config.GoodsConfig {
	if need <= 0 || len(pool) == 0 {
		return nil
	}
	picked := make([]*config.GoodsConfig, 0, need)

	takeFrom := func(cands []*config.GoodsConfig) {
		if len(cands) == 0 || len(picked) >= need {
			return
		}
		rnd.Shuffle(len(cands), func(i, j int) { cands[i], cands[j] = cands[j], cands[i] })
		for _, g := range cands {
			if len(picked) >= need {
				break
			}
			if used[g.ID] {
				continue
			}
			used[g.ID] = true
			picked = append(picked, g)
		}
	}

	// 1. 优先避开上一批货架商品，保证相邻两次刷新换新体验。
	if len(prevIDs) > 0 {
		fresh := make([]*config.GoodsConfig, 0, len(pool))
		for _, g := range pool {
			if g != nil && !used[g.ID] && !prevIDs[g.ID] {
				fresh = append(fresh, g)
			}
		}
		takeFrom(fresh)
	}
	// 2. 不足时从池内其余未占用项补齐。
	if len(picked) < need {
		rest := make([]*config.GoodsConfig, 0, len(pool))
		for _, g := range pool {
			if g != nil && !used[g.ID] {
				rest = append(rest, g)
			}
		}
		takeFrom(rest)
	}
	// 3. 极端情况（自定义缩减池 < 8）允许重复兜底，保证 8 格完整。
	for len(picked) < need {
		picked = append(picked, pool[rnd.Intn(len(pool))])
	}
	return picked
}

// buildRandomStoreSlots 生成一批 8 格持久化半公开盲盒槽位（无锁，仅读 h.cfg）。
func (h *StoreHandler) buildRandomStoreSlots(storeCfg *config.StoreConfig, clearLevel int32, isSpecial bool, prevGoodsIDs map[int32]bool) []*storage.RandomStoreSlot {
	unlocked, topTier, _ := h.randomStorePoolForLevel(storeCfg, clearLevel)
	if len(unlocked) == 0 {
		return nil
	}
	rnd := newRandomEquipRand()

	type slotPick struct {
		goods          *config.GoodsConfig
		guaranteedGold bool
	}
	picks := make([]slotPick, 0, randomEquipShelfSize)
	used := make(map[int32]bool, randomEquipShelfSize)

	// 1. 按 Systemconfig[99900230]/[99900231] 生成最高星级、最高品质且含金词条的保底槽位。
	goldSlotCount := h.rollRandomStoreGoldSlotCount(rnd)
	if goldSlotCount > 0 {
		goldPool := topTier
		// 若最高星级池中含 SpecialgoodsData[1] 6★ 特殊装备，优先从中抽取保底金词条槽位，
		// 兼顾 SpecialgoodsData[3] 金词条数量权重与原版 99900230 保底。
		if h.cfg != nil {
			specialTop := make([]*config.GoodsConfig, 0, len(topTier))
			for _, g := range topTier {
				if g != nil && h.cfg.IsSpecialGoodsEquipID(g.ItemID) {
					specialTop = append(specialTop, g)
				}
			}
			if len(specialTop) >= goldSlotCount {
				goldPool = specialTop
			}
		}
		for _, g := range pickUniqueRandomGoods(goldPool, goldSlotCount, used, prevGoodsIDs, rnd) {
			picks = append(picks, slotPick{goods: g, guaranteedGold: true})
		}
	}

	// 2. 其余槽位：特别采购全取最高解锁星级（topTier），普通刷新从全部已解锁池（unlocked）抽取。
	fillPool := unlocked
	if isSpecial {
		fillPool = topTier
	}
	remain := randomEquipShelfSize - len(picks)
	for _, g := range pickUniqueRandomGoods(fillPool, remain, used, prevGoodsIDs, rnd) {
		picks = append(picks, slotPick{goods: g, guaranteedGold: false})
	}

	// 打乱展示顺序，避免保底金词条永远固定在 0 号位。
	rnd.Shuffle(len(picks), func(i, j int) { picks[i], picks[j] = picks[j], picks[i] })

	goldMin := h.randomStoreGoldMin()
	slots := make([]*storage.RandomStoreSlot, 0, len(picks))
	for pos, p := range picks {
		if p.goods == nil {
			continue
		}
		def, ok := h.cfg.GetEquip(p.goods.ItemID)
		if !ok || def == nil {
			continue
		}
		suitID := h.pickValidEquipSuitID(def, rnd)
		var entryNum int
		var goldenEntryNum int32
		if p.guaranteedGold {
			_, hi := game.InitialSubAttrCountRange(p.goods.ItemID)
			if hi <= 0 {
				hi = game.MaxSubAttrHardCap
			}
			entryNum = hi
			goldenEntryNum = goldMin
			if h.cfg.IsSpecialGoodsEquipID(p.goods.ItemID) {
				if sgGold, _, okRoll := h.cfg.RollSpecialGoodsGoldCount(rnd); okRoll && sgGold > goldenEntryNum {
					goldenEntryNum = sgGold
				}
			}
			if goldenEntryNum > int32(entryNum) {
				goldenEntryNum = int32(entryNum)
			}
		} else {
			entryNum = game.RollInitialSubAttrCountWithRand(p.goods.ItemID, rnd)
			goldenEntryNum = 0
		}
		slots = append(slots, &storage.RandomStoreSlot{
			Position:       int32(pos),
			GoodsID:        p.goods.ID,
			SuitID:         suitID,
			QualityLevel:   game.EquipQualityForSubAttrCount(entryNum),
			EntryNum:       int32(entryNum),
			GoldenEntryNum: goldenEntryNum,
			Star:           def.Star,
			Bought:         false,
		})
	}
	return slots
}

func (h *StoreHandler) pickValidEquipSuitID(def *config.EquipConfig, rnd *mathrand.Rand) int32 {
	if def == nil || len(def.SuitID) == 0 {
		return 0
	}
	valid := make([]int32, 0, len(def.SuitID))
	for _, sid := range def.SuitID {
		if sid > 0 {
			if _, ok := h.cfg.GetEquipSuit(sid); ok {
				valid = append(valid, sid)
			}
		}
	}
	if len(valid) == 0 {
		return def.SuitID[0]
	}
	if len(valid) == 1 {
		return valid[0]
	}
	return valid[rnd.Intn(len(valid))]
}

func clampRandomSectionPoolLevel(clearLevel int32) int32 {
	if clearLevel < 1 {
		return 1
	}
	if clearLevel > 9 {
		return 9
	}
	return clearLevel
}

func (h *StoreHandler) randomSlotToPb(slot *storage.RandomStoreSlot) *pb.Goods {
	if slot == nil {
		return nil
	}
	var sortOrder int32
	if gCfg, ok := h.cfg.GetGoods(slot.GoodsID); ok && gCfg != nil {
		sortOrder = gCfg.Sort
	}
	buyNum := int32(0)
	if slot.Bought {
		buyNum = 1
	}
	return &pb.Goods{
		ID:             slot.GoodsID,
		Position:       slot.Position,
		BuyNum:         buyNum,
		DisCount:       100,
		PayMent:        0,
		Sort:           sortOrder,
		EntryNum:       slot.EntryNum,
		GoldenEntryNum: slot.GoldenEntryNum,
		QualityLevel:   slot.QualityLevel,
		SuitID:         slot.SuitID,
		Star:           slot.Star,
	}
}

func (h *StoreHandler) randomShelfGoodsPb(shelf *storage.RandomStoreShelfState) []*pb.Goods {
	if shelf == nil || len(shelf.Slots) == 0 {
		return nil
	}
	out := make([]*pb.Goods, 0, len(shelf.Slots))
	for _, sl := range shelf.Slots {
		if g := h.randomSlotToPb(sl); g != nil {
			out = append(out, g)
		}
	}
	return out
}

func (h *StoreHandler) randomStoreShelfToPb(uid int32, storeCfg *config.StoreConfig, shelf *storage.RandomStoreShelfState, clearLevel int32) *pb.Store {
	if storeCfg == nil || shelf == nil || len(shelf.Slots) == 0 {
		return nil
	}
	used := h.store.StoreRefreshCountForStore(uid, storeCfg.ID, true)
	return &pb.Store{
		ID:            storeCfg.ID,
		RefreshTimes:  storeRefreshPrice(storeCfg, used),
		UnixTs:        storeResetUnix(storeCfg),
		DbTimes:       used,
		GoodsList:     h.randomShelfGoodsPb(shelf),
		RedPoint:      false,
		IsBonus:       storeCfg.IsBonus == 1,
		BonusRate:     shelf.BonusRate,
		SectionIDPool: []int32{clampRandomSectionPoolLevel(clearLevel)},
		GoldShowType:  randomEquipGoldShowType,
	}
}

// storeRandomEquipPb 为 3001 / 3005 / 登录推送生成 63004001 随机商店的持久化货架快照。
func (h *StoreHandler) storeRandomEquipPb(uid int32, storeCfg *config.StoreConfig) *pb.Store {
	clearLevel := h.store.MaxCounterfeitClearedLevel(uid)
	shelf := h.store.EnsureRandomStoreShelf(uid, func(isSpecial bool, prevGoodsIDs map[int32]bool) []*storage.RandomStoreSlot {
		return h.buildRandomStoreSlots(storeCfg, clearLevel, isSpecial, prevGoodsIDs)
	})
	return h.randomStoreShelfToPb(uid, storeCfg, shelf, clearLevel)
}

// handleRandomStoreRefresh 处理 63004001 的 3003 手动刷新（含 29 次特别采购触发）。
func (h *StoreHandler) handleRandomStoreRefresh(uid int32, storeCfg *config.StoreConfig) (*pb.StoreRefreshRsp, error) {
	clearLevel := h.store.MaxCounterfeitClearedLevel(uid)
	currencyID := storeCfg.RefreshCost
	if currencyID <= 0 && len(storeCfg.CostID) > 0 {
		currencyID = storeCfg.CostID[0]
	}
	bonusThreshold := defaultRandomBonusThreshold
	if len(storeCfg.BonusNum) > 0 && storeCfg.BonusNum[0] > 0 {
		bonusThreshold = storeCfg.BonusNum[0]
	}
	newCount, price, shelf, res := h.store.RefreshRandomStoreShelfAtomic(
		uid, storeCfg.ID, storeCfg.RefreshLimit, bonusThreshold,
		currencyID,
		func(used int32) int32 { return storeRefreshPrice(storeCfg, used) },
		func(isSpecial bool, prevGoodsIDs map[int32]bool) []*storage.RandomStoreSlot {
			return h.buildRandomStoreSlots(storeCfg, clearLevel, isSpecial, prevGoodsIDs)
		},
	)
	switch res {
	case storage.StoreRefreshOK:
	case storage.StoreRefreshLimit:
		log.Printf("[STORE] uid=%d RandomStoreRefresh 失败：store=%d 刷新次数已达上限 %d",
			uid, storeCfg.ID, storeCfg.RefreshLimit)
		return &pb.StoreRefreshRsp{ErrorCode: errStoreBuyLimit}, nil
	case storage.StoreRefreshNoCurrency:
		log.Printf("[STORE] uid=%d RandomStoreRefresh 失败：货币不足 id=%d have=%d",
			uid, currencyID, h.store.CurrencyBalance(uid, currencyID))
		return &pb.StoreRefreshRsp{ErrorCode: errStoreNoCurrency}, nil
	default:
		log.Printf("[STORE] uid=%d RandomStoreRefresh 失败：store=%d res=%v", uid, storeCfg.ID, res)
		return &pb.StoreRefreshRsp{ErrorCode: errStoreSys}, nil
	}
	snap := h.randomStoreShelfToPb(uid, storeCfg, shelf, clearLevel)
	log.Printf("[STORE] uid=%d RandomStoreRefresh 成功 store=%d 次数=%d 单价=%d clearLv=%d special=%v bonusRate=%d 货架=%d",
		uid, storeCfg.ID, newCount, price, clearLevel, shelf.IsSpecial, shelf.BonusRate, len(snap.GoodsList))
	return &pb.StoreRefreshRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success), Store: snap}, nil
}

// handleBuyRandomEquip 处理 63004001 的 3002 购买：严格校验持久化槽位并按槽位盲盒规格铸造装备。
func (h *StoreHandler) handleBuyRandomEquip(uid int32, storeCfg *config.StoreConfig, goods *config.GoodsConfig, req *pb.BuyGoods) (*pb.BuyGoodsS2C, error) {
	num := req.GetNum()
	if num == 0 {
		num = 1
	}
	if num != 1 {
		return &pb.BuyGoodsS2C{ErrorCode: errStoreBuyLimit}, nil
	}
	if len(goods.CostID) == 0 || len(goods.CostAmount) == 0 {
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	if _, isEquip := h.cfg.GetEquip(goods.ItemID); !isEquip {
		return &pb.BuyGoodsS2C{ErrorCode: errStoreGoodsUnavailable}, nil
	}
	// 确保当日持久化货架已初始化（防止客户端未发 3001 直接发 3002）。
	clearLevel := h.store.MaxCounterfeitClearedLevel(uid)
	_ = h.store.EnsureRandomStoreShelf(uid, func(isSpecial bool, prevGoodsIDs map[int32]bool) []*storage.RandomStoreSlot {
		return h.buildRandomStoreSlots(storeCfg, clearLevel, isSpecial, prevGoodsIDs)
	})

	currencyID := goods.CostID[0]
	cost := goods.CostAmount[0]
	boughtSlot, updatedShelf, rewards, atomicRes := h.store.BuyRandomStoreSlotAtomic(
		uid, storeCfg.ID, req.GetPosition(), goods.ID, num,
		currencyID, cost, goods.ItemID, h.cfg,
	)
	if atomicRes != storage.StorePurchaseOK {
		errCode := buyErrCodeForAtomicRes(atomicRes)
		have := h.store.CurrencyBalance(uid, currencyID)
		log.Printf("[STORE] uid=%d RandomEquip 购买拒绝：res=%v pos=%d goods=%d errCode=%d",
			uid, atomicRes, req.GetPosition(), goods.ID, errCode)
		recordStoreDiag("STORE_3002", map[string]interface{}{
			"uid":        uid,
			"storeId":    storeCfg.ID,
			"goodId":     goods.ID,
			"position":   req.GetPosition(),
			"num":        num,
			"currencyId": currencyID,
			"costId":     goods.CostID,
			"costAmount": goods.CostAmount,
			"have":       have,
			"errCode":    errCode,
		})
		return &pb.BuyGoodsS2C{ErrorCode: errCode}, nil
	}

	log.Printf("[STORE] uid=%d RandomEquip 购买成功 pos=%d goods=%d suit=%d quality=%d entry=%d goldMin=%d cost=%d(%d)",
		uid, boughtSlot.Position, boughtSlot.GoodsID, boughtSlot.SuitID, boughtSlot.QualityLevel,
		boughtSlot.EntryNum, boughtSlot.GoldenEntryNum, cost, currencyID)
	recordStoreDiag("STORE_3002", map[string]interface{}{
		"uid":        uid,
		"storeId":    storeCfg.ID,
		"goodId":     goods.ID,
		"position":   req.GetPosition(),
		"num":        num,
		"currencyId": currencyID,
		"costId":     goods.CostID,
		"costAmount": goods.CostAmount,
		"have":       h.store.CurrencyBalance(uid, currencyID),
		"errCode":    int32(pb.ErrorEnum_ErrorEnum_Success),
	})

	return &pb.BuyGoodsS2C{
		ErrorCode:    int32(pb.ErrorEnum_ErrorEnum_Success),
		StoreID:      storeCfg.ID,
		Num:          num,
		PayAmount:    cost,
		HasStore:     true,
		HasNum:       true,
		HasPayAmount: true,
		Goods:        h.randomSlotToPb(boughtSlot),
		HasGoods:     true,
		Rewards:      rewards,
		OpenGoods:    h.randomShelfGoodsPb(updatedShelf),
	}, nil
}
