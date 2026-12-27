package storage

import (
	"errors"
	"fmt"
	"log"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/model"
	"server/pb"
)

// maxSkipTimesPerReq 是 2013 单次请求允许的最大扫荡次数。
//
// 客户端 UIMultipleOnHookSettingCtrl 的次数滑条上限即 30；超过视为非法请求
// （P1/P2 用例断言 times=0 与 times=31 都必须拒绝），故在此 fail-closed。
const maxSkipTimesPerReq = 30

// ErrCounterfeitLevelLow 表示指挥官等级未满足 CounterfeitcopiesData_Xls.unlockLevel 门槛
// （对齐客户端 UICrusadeCtrl.lua:168,181,485 及 UICrusadeLevelCell.lua:62,92,156）。
var ErrCounterfeitLevelLow = errors.New("counterfeit unlock level not met")

// 2013 SkipReward 业务错误哨兵，供 handler/pve.go 映射为原版 ErrorEnum（而非笼统 9998）。
var (
	ErrSkipInvalidParam     = errors.New("invalid skip request")
	ErrSkipNotSkippable     = errors.New("section not skippable")
	ErrSkipNotCleared       = errors.New("section not cleared for skip")
	ErrSkipNoPower          = errors.New("insufficient power for skip")
	ErrSkipInsufficientCost = errors.New("insufficient consume item for skip")
)

// CheckCounterfeitUnlockLevel 检查玩家指挥官等级是否满足目标歼灭关卡 CounterfeitcopiesData_Xls.unlockLevel。
// 返回 (reqLv, curLv, ok)：
//   - 非目标歼灭关卡或 unlockLevel <= 0：返回 (0, curLv, true)；
//   - 目标歼灭关卡且 unlockLevel > 0：仅当玩家存在且 Level >= unlockLevel 返回 ok=true。
func (s *Store) CheckCounterfeitUnlockLevel(uid, sectionID int32) (reqLv, curLv int32, ok bool) {
	if s == nil {
		return 0, 0, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if p := s.players[uid]; p != nil {
		curLv = p.Level
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return 0, curLv, true
	}
	cf, exists := cfg.GetCounterfeitCopy(sectionID)
	if !exists || cf == nil || cf.UnlockLevel <= 0 {
		return 0, curLv, true
	}
	reqLv = cf.UnlockLevel
	if curLv < reqLv {
		return reqLv, curLv, false
	}
	return reqLv, curLv, true
}

// counterfeitEquipReward 把一次 mint 出来的装备实例转成 2013 回包条目。
//
// 契约（客户端 UIBattleSettlementCtrl / EquipData.Init）：
//   - defId 保持 EquiplistData_Xls 模板 id（不是实例 id），客户端据此查图标/品质；
//   - type=11 是「装备」专用展示分支（货币=1、道具=2）；
//   - extral 必须回填本次同批 mint 的实例 id，客户端用它在 10011 推送里对号入座；
//   - isNew=true、sold=false：新铸造实例既未上架也未分解。
func counterfeitEquipReward(tableID int32, e *model.PlayerEquip) *pb.Reward {
	rw := &pb.Reward{
		DefId:  proto.Int32(tableID),
		Count:  proto.Int32(1),
		IsNew:  proto.Bool(true),
		Type:   proto.Int32(11),
		Sold:   proto.Bool(false),
		Extral: proto.Int32(0),
	}
	if e != nil {
		rw.Extral = proto.Int32(e.ID)
		if e.Quality > 0 {
			rw.Quality = proto.Int32(e.Quality)
		}
		if e.UpdateTime != "" {
			rw.UpdateTime = proto.String(e.UpdateTime)
		}
	}
	return rw
}

type skipCostItem struct {
	ItemID int32
	Count  int32
}

type skipStagePlan struct {
	costs          []skipCostItem
	poolIDs        []int32
	useNormalPool  bool
	expPerRun      int32
	eventCoinID    int32
	eventCoinCount int32
	// 目标歼灭定向减能凭证（1060）元数据：allowVoucher=true 时前
	// min(times, owned/voucherCount) 轮将 1009 体力按 voucherRateBps 折减并扣券。
	allowVoucher   bool
	voucherID      int32
	voucherCount   int32
	voucherRateBps int32
}

func findClearedSectionLocked(pve *model.PlayerPveState, sectionID int32) *model.PlayerSection {
	if pve == nil {
		return nil
	}
	for _, ch := range pve.Chapters {
		if ch == nil || ch.Sections == nil {
			continue
		}
		if sec, ok := ch.Sections[sectionID]; ok && sec != nil {
			return sec
		}
	}
	if sec, ok := pve.ActivitySections[sectionID]; ok && sec != nil {
		return sec
	}
	return nil
}

func resolveSkipPlanLocked(pve *model.PlayerPveState, playerLevel int32, sectionID int32, battleType int32, type1 int32, isUseCoupon bool, cfg *config.ConfigManager, now time.Time) (*skipStagePlan, error) {
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil, fmt.Errorf("growth config unavailable: %v", err)
	}

	// 20261129 同号隔离：数据采集（EnumBattle.material=3）没有扫荡玩法，
	// 但 10110 与 CounterfeitcopiesData 的人马讨伐 10 同号。旧实现只按
	// sectionID 查表，误以 type=3 请求 2013 时会被当成讨伐扫荡并扣券发装备。
	// 这里按客户端上报的玩法类型显式拒绝，先于任何配表查询与扣款。
	if battleType == BattleTypeMaterial {
		return nil, fmt.Errorf("%w: section %d material(battleType=3) cannot be skipped", ErrSkipInvalidParam, sectionID)
	}

	if cf, ok := cfg.GetCounterfeitCopy(sectionID); ok && cf != nil {
		if cf.UnlockLevel > 0 && playerLevel < cf.UnlockLevel {
			return nil, fmt.Errorf("%w: section %d requires commander level %d (have %d)",
				ErrCounterfeitLevelLow, sectionID, cf.UnlockLevel, playerLevel)
		}
		if cf.SkipBattle != 1 {
			return nil, fmt.Errorf("%w: section %d not skippable: SkipBattle=%d", ErrSkipNotSkippable, sectionID, cf.SkipBattle)
		}
		if len(cf.SkipConsume) == 0 {
			return nil, fmt.Errorf("%w: section %d has empty SkipConsume", ErrSkipNotSkippable, sectionID)
		}
		if len(cf.ServerRewardID) == 0 {
			return nil, fmt.Errorf("section %d has empty ServerRewardid", sectionID)
		}
		// 资格：只读 2003/2004 域已结算的今日通关记录（本函数绝不写回）。
		if st := pve.Counterfeits[sectionID]; st == nil || (!st.ClearedToday && st.DailyPassCount <= 0) {
			return nil, fmt.Errorf("%w: section %d not cleared today", ErrSkipNotCleared, sectionID)
		}
		costRow, found := growth.ItemCost(cf.SkipConsume[0])
		if !found || costRow == nil {
			return nil, fmt.Errorf("ItemcostData %d missing", cf.SkipConsume[0])
		}
		if len(costRow.MoneyCost) < 2 {
			return nil, fmt.Errorf("ItemcostData %d moneyCost has %d entries, want 2 (energy+skipTicket)",
				cf.SkipConsume[0], len(costRow.MoneyCost))
		}
		// 原版客户端 UIMultipleOnHookSettingCtrl.lua:221-251,470-566,1043-1190 &
		// Utility.lua:7719-7742,10081-10142：讨伐扫荡同时消耗 SkipConsume[0] 的全部成本项
		// （[{1009 能源, N}, {1602..1606 跳过券, 1}]），而 SkipReward.isUseCoupon 对应
		// GetIsUseTicketType()==USE（是否使用 1060 定向减能凭证使 1009 体力减半）。
		costs := make([]skipCostItem, 0, len(costRow.MoneyCost)+len(costRow.ItemCost))
		for idx, c := range costRow.MoneyCost {
			if c.ItemID <= 0 || c.CostNum <= 0 {
				return nil, fmt.Errorf("ItemcostData %d moneyCost[%d] invalid: %+v",
					cf.SkipConsume[0], idx, c)
			}
			costs = append(costs, skipCostItem{ItemID: c.ItemID, Count: c.CostNum})
		}
		for idx, c := range costRow.ItemCost {
			if c.ItemID <= 0 || c.CostNum <= 0 {
				return nil, fmt.Errorf("ItemcostData %d itemCost[%d] invalid: %+v",
					cf.SkipConsume[0], idx, c)
			}
			costs = append(costs, skipCostItem{ItemID: c.ItemID, Count: c.CostNum})
		}
		plan := &skipStagePlan{
			costs:         costs,
			poolIDs:       cf.ServerRewardID,
			useNormalPool: true,
			expPerRun:     PlayerExpForSection(sectionID),
		}
		if isUseCoupon && cfg.IsHalfEnergyVoucherEnabledAt(now) {
			if vID, vCnt, rateBps, vok := cfg.CounterfeitHalfEnergySpec(sectionID); vok {
				plan.allowVoucher = true
				plan.voucherID = vID
				plan.voucherCount = vCnt
				plan.voucherRateBps = rateBps
			}
		}
		return plan, nil
	}

	ss, sok := config.GetSectionSkip(sectionID)
	if !sok || ss == nil || ss.SkipBattle != 1 {
		return nil, fmt.Errorf("%w: section %d is not skippable", ErrSkipNotSkippable, sectionID)
	}
	if len(ss.SkipConsume) == 0 {
		return nil, fmt.Errorf("%w: section %d has empty SkipConsume", ErrSkipNotSkippable, sectionID)
	}
	sec := findClearedSectionLocked(pve, sectionID)
	if sec == nil || (sec.State != model.SectionStatePass && sec.PassCount <= 0) {
		return nil, fmt.Errorf("%w: section %d not cleared", ErrSkipNotCleared, sectionID)
	}
	if len(ss.SectionStar) > 0 {
		achieved := 0
		for _, st := range sec.Stars {
			if st != nil && st.Achieved {
				achieved++
			}
		}
		if achieved < len(ss.SectionStar) {
			return nil, fmt.Errorf("%w: section %d stars %d < required %d for skip", ErrSkipNotCleared, sectionID, achieved, len(ss.SectionStar))
		}
	}

	// 客户端 Utility.lua:7743-7755 + UIMultipleOnHookSettingCtrl.lua:551-553：
	// SectionData SkipBattle=1 的 SkipConsume 为全量同时消耗（[体力cost, 跳过券cost]，
	// 如 [66201000(体力8), 66208999(活动跳过券1608×1)]），而非 isUseCoupon 互斥二选一。
	var costs []skipCostItem
	for _, cid := range ss.SkipConsume {
		if cid <= 0 {
			continue
		}
		if luaCost, ok := config.GetLuaItemCost(cid); ok && luaCost != nil {
			for _, c := range luaCost.MoneyCost {
				if c.ItemID > 0 && c.RewardNum > 0 {
					costs = append(costs, skipCostItem{ItemID: c.ItemID, Count: c.RewardNum})
				}
			}
			for _, c := range luaCost.ItemCost {
				if c.ItemID > 0 && c.RewardNum > 0 {
					costs = append(costs, skipCostItem{ItemID: c.ItemID, Count: c.RewardNum})
				}
			}
			continue
		}
		if costRow, ok := growth.ItemCost(cid); ok && costRow != nil {
			for _, c := range costRow.MoneyCost {
				if c.ItemID > 0 && c.CostNum > 0 {
					costs = append(costs, skipCostItem{ItemID: c.ItemID, Count: c.CostNum})
				}
			}
			for _, c := range costRow.ItemCost {
				if c.ItemID > 0 && c.CostNum > 0 {
					costs = append(costs, skipCostItem{ItemID: c.ItemID, Count: c.CostNum})
				}
			}
			continue
		}
		return nil, fmt.Errorf("ItemcostData %d missing for section %d", cid, sectionID)
	}
	if len(costs) == 0 {
		return nil, fmt.Errorf("section %d resolved empty skip costs", sectionID)
	}

	var activeEv *config.ActivityEventConfig
	if type1 > 0 {
		if ev, ok := cfg.GetActivityEvent(type1); ok && ev != nil {
			activeEv = ev
		}
	}

	var pools []int32
	if activeEv != nil && activeEv.IsResident == 0 {
		// Active event (isResident==0): prefer SkipRewardid (carries active event ticket/coin pools
		// on 328 dual-pool stages and 120 non-resident stages); fallback to ResidentSkipReward/ResidentReward
		// only when SkipRewardid is empty.
		switch {
		case len(ss.SkipRewardID) > 0:
			pools = ss.SkipRewardID
		case len(ss.ResidentSkipReward) > 0:
			pools = ss.ResidentSkipReward
		case len(ss.ResidentReward) > 0:
			pools = ss.ResidentReward
		default:
			return nil, fmt.Errorf("section %d has no skip reward pools", sectionID)
		}
	} else {
		switch {
		case len(ss.ResidentSkipReward) > 0:
			pools = ss.ResidentSkipReward
		case len(ss.SkipRewardID) > 0:
			pools = ss.SkipRewardID
		case len(ss.ResidentReward) > 0:
			pools = ss.ResidentReward
		default:
			return nil, fmt.Errorf("section %d has no skip reward pools", sectionID)
		}
	}
	var eventCoinID, eventCoinCount int32
	if activeEv != nil && activeEv.IsResident == 0 && activeEv.CoinID > 0 {
		if secCfg, ok := cfg.GetSection(sectionID); ok && secCfg != nil && secCfg.EventCoin > 0 {
			eventCoinID = activeEv.CoinID
			eventCoinCount = secCfg.EventCoin
		}
	}
	expPerRun := ss.Exp
	if expPerRun <= 0 {
		expPerRun = 100
	}
	return &skipStagePlan{
		costs:          costs,
		poolIDs:        pools,
		useNormalPool:  false,
		expPerRun:      expPerRun,
		eventCoinID:    eventCoinID,
		eventCoinCount: eventCoinCount,
	}, nil
}

// SkipReward 处理 2013 跳过战斗/扫荡（支持 Counterfeit 讨伐与 SectionData SkipBattle==1 活动关卡）。
//
// 【客户端合同】已逐函数精读 work/device_lua_all/UIMultipleOnHookSettingCtrl.lua:52-265,470-566,957-1192、
// Utility.lua:7719-7793,10021-10142、MultipleOnHookDataManager.lua:809-827,1335-1368、UIMultipleOnHookEndCtrl.lua:603-646：
//   - 2013 仅在勾选「跳过战斗」（m_isJumpBattle=="1"）时发送，讨伐关每轮同时消耗
//     CounterfeitcopiesData_Xls.SkipConsume[0] -> ItemcostData_Xls.moneyCost 的全部两项
//     （[{1009 能源, N}, {1602..1606 讨伐跳过券, 1}]）；
//   - SkipReward.isUseCoupon（PveAndTask.proto:571-580）语义为「是否使用 1060 定向减能凭证」
//     （UIMultipleOnHookSettingCtrl.lua:250 GetIsUseTicketType()==USE）：
//     开启时前 min(times, floor(owned1060/need)) 轮按 floor(N*halfenergynum/10000)（保底1）扣 1009 并扣 1060×1，
//     余轮回退全价 1009；每轮均扣跳过券×1；
//   - history[].cost 记录每轮真实消耗（1009 + [1060] + 1602..1606），客户端 GetCostTotalCount(1009)
//     统计能源消耗、SetTicketTotalCount 按 defId==1060 统计减能凭证总数；
//   - history[].reward 是结算面板展示真源；装备条目必须带 extral=实例 id。
//
// 【服务端权威】掉落只按 CounterfeitcopiesData.ServerRewardID 逐池 RollRewardPoolNormal
// （目标歼灭 B 方案正态，见 config/rewardpool_normal.go；用户最终裁定 t18）
// （SkipRewardid 列零消费，见 config/counterfeit.go 注释与 d1_sweep_pool_ruling）。
//
// 【事务边界】先全量验资、再一次性落副作用：任何拒绝路径（未通关/未知关/
// 次数越界/配置缺失/余额不足）都必须在扣款、mint、入包之前返回，保证零副作用。
// 星级与通关次数是 2003/2004 域的只读资格，2013 一律不写（star_guard 用例）。
//
// req 是 2013 请求体：sectionId/times/isUseCoupon 驱动结算，squadId 是客户端
// 上报的扫荡编队号——命中实体编队时以它为准（offlineReport.squadId 回显同一值，
// 客户端 SetReport 按该 squadId 查编队出战位，agExp 按同队解析天然对齐）；
// 未带/无效时退到玩家默认编队（pickFormationLocked）。type/type1/type2 原样
// 回显（t4 合同：客户端读它们展示本次挂机设置）。
//
// 返回 (history, offlineHistory, offlineReport, 本次新铸装备, error)。
func (s *Store) SkipReward(uid int32, req *pb.SkipReward) ([]*pb.OfflineBattleHistory, *pb.OfflineHistory, *pb.OfflineReport, []*model.PlayerEquip, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if req == nil {
		return nil, nil, nil, nil, fmt.Errorf("%w: nil skip request", ErrSkipInvalidParam)
	}
	sectionID := req.GetSectionId()
	times := req.GetTimes()
	isUseCoupon := req.GetIsUseCoupon()
	squadHint := req.GetSquadId()

	// ---- 1. 参数与配置闸门（全部在副作用之前）----
	if times <= 0 || times > maxSkipTimesPerReq {
		return nil, nil, nil, nil, fmt.Errorf("%w: skip times %d out of range [1,%d]", ErrSkipInvalidParam, times, maxSkipTimesPerReq)
	}
	pve := s.playerPveStates[uid]
	if pve == nil {
		return nil, nil, nil, nil, fmt.Errorf("pve state not found")
	}
	player := s.players[uid]
	if player == nil {
		return nil, nil, nil, nil, fmt.Errorf("player %d not found", uid)
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return nil, nil, nil, nil, fmt.Errorf("config manager not loaded")
	}
	nowTime := time.Now()
	nowUnix := nowTime.Unix()
	plan, err := resolveSkipPlanLocked(pve, player.Level, sectionID, req.GetType(), req.GetType1(), isUseCoupon, cfg, nowTime)
	if err != nil {
		return nil, nil, nil, nil, err
	}

	// ---- 2. 逐轮排布成本（含 1060 凭证部分覆盖自动回退全价）并全量验资（失败零副作用）----
	voucherRuns := int32(0)
	if plan.allowVoucher && plan.voucherID > 0 && plan.voucherCount > 0 {
		owned := s.currencyBalanceAtLocked(uid, plan.voucherID, nowUnix)
		if owned >= int64(plan.voucherCount) {
			vr := owned / int64(plan.voucherCount)
			if vr > int64(times) {
				vr = int64(times)
			}
			voucherRuns = int32(vr)
		}
	}
	perRoundCosts := make([][]skipCostItem, times)
	costByID := make(map[int32]int32, len(plan.costs)+1)
	costOrder := make([]int32, 0, len(plan.costs)+1)
	addTotalCost := func(itemID, amt int32) {
		if _, exists := costByID[itemID]; !exists {
			costOrder = append(costOrder, itemID)
		}
		costByID[itemID] += amt
	}
	for r := int32(0); r < times; r++ {
		useVoucher := r < voucherRuns
		rc := make([]skipCostItem, 0, len(plan.costs)+1)
		discountedPower := false
		for _, c := range plan.costs {
			amt := c.Count
			if useVoucher && c.ItemID == pb.CoinStrength && amt > 0 {
				amt = config.ApplyHalfEnergyDiscount(amt, plan.voucherRateBps)
				discountedPower = true
			}
			rc = append(rc, skipCostItem{ItemID: c.ItemID, Count: amt})
			addTotalCost(c.ItemID, amt)
		}
		if useVoucher && discountedPower {
			rc = append(rc, skipCostItem{ItemID: plan.voucherID, Count: plan.voucherCount})
			addTotalCost(plan.voucherID, plan.voucherCount)
		}
		perRoundCosts[r] = rc
	}
	for _, itemID := range costOrder {
		need := costByID[itemID]
		if have := s.currencyBalanceAtLocked(uid, itemID, nowUnix); have < int64(need) {
			if itemID == pb.CoinStrength {
				return nil, nil, nil, nil, fmt.Errorf("%w: insufficient %d: have %d need %d", ErrSkipNoPower, itemID, have, need)
			}
			return nil, nil, nil, nil, fmt.Errorf("%w: insufficient %d: have %d need %d", ErrSkipInsufficientCost, itemID, have, need)
		}
	}

	// ---- 3. 验资通过后才开始副作用（扣费 -> 抽奖 -> 入包，单锁单次落盘）----
	settlePlayerPowerLocked(player, nowUnix)
	for _, itemID := range costOrder {
		need := costByID[itemID]
		if need <= 0 {
			continue
		}
		if !s.deductCurrencyAtLocked(uid, itemID, int64(need), nowUnix) {
			if itemID == pb.CoinStrength {
				return nil, nil, nil, nil, fmt.Errorf("%w: deduct %d x%d failed", ErrSkipNoPower, itemID, need)
			}
			return nil, nil, nil, nil, fmt.Errorf("%w: deduct %d x%d failed", ErrSkipInsufficientCost, itemID, need)
		}
	}

	rnd := newDropRand()
	// renderable 门控与 2003 同口径：无 ItemshowData 行的 id 客户端无法渲染，
	// 发了只会让结算面板 Lua 索引 nil，宁可无掉落。
	renderable := func(id int32) bool {
		ok, loaded := cfg.HasItemShow(id)
		return loaded && ok
	}

	// t6：战报的 offlineReport.squadId 与 history[].agExp 必须按**同一**编队解析
	// （旧代码 squadId 写死 1 而 history[].agExp 恒为空）。客户端 SetReport
	// （MultipleOnHookDataManager.lua:427-452）用 offlineReport.squadId 查编队出战位
	// GUID，逐位去 history[].agExp 按 id 匹配，匹配不到即 agExp=nil 崩溃
	// （现场 18:48:50 三次 LuaException），整个 Set_OfflineReportMsg 中止，
	// 面板「完成战斗 0 次 / 能源 0 / 无战利品」。扫荡真实不发放战姬经验
	// （Num=0 诚实），但条目必须覆盖编队全部出战位，Now=当前经验。
	squadID := int32(1)
	if squadHint > 0 && s.findFormationLocked(uid, squadHint) != nil {
		squadID = squadHint
	} else if f := s.pickFormationLocked(uid); f != nil && f.SquadID > 0 {
		squadID = f.SquadID
	}
	skipRoundAgExp := make([]*pb.AgExp, 0, 4)
	for _, ag := range s.mohSquadGirlsLocked(uid, squadID) {
		if ag == nil {
			continue
		}
		skipRoundAgExp = append(skipRoundAgExp, &pb.AgExp{
			Id:  proto.Int32(ag.GUID),
			Num: proto.Int32(0),
			Now: proto.Int32(ag.CurExp),
		})
	}

	var equips []*model.PlayerEquip
	var grantList []*pb.Reward
	history := make([]*pb.OfflineBattleHistory, 0, times)
	appendSkipRow := func(row *config.RewardPoolConfig, rewards *[]*pb.Reward) {
		if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			return // 空奖行：本轮该项无掉落
		}
		if _, isEquip := cfg.GetEquip(row.RewardID); isEquip {
			if !renderable(row.RewardID) {
				return
			}
			e := s.mintDropEquipLocked(uid, cfg, row.RewardID, rnd)
			if e == nil {
				return
			}
			equips = append(equips, e)
			*rewards = append(*rewards, counterfeitEquipReward(row.RewardID, e))
			return
		}
		// 支援战姬只走 4034 解锁推送，不得当道具入包（与 2003 同口径）。
		if _, isSupport := cfg.GetSupportAG(row.RewardID); isSupport {
			return
		}
		if _, isAG := cfg.GetArmorGirl(row.RewardID); isAG {
			if !renderable(row.RewardID) {
				return
			}
			owned := s.countArmorGirlByTableLocked(uid, row.RewardID)
			for i := int32(0); i < row.RewardValue; i++ {
				*rewards = append(*rewards, &pb.Reward{
					DefId: proto.Int32(row.RewardID),
					Count: proto.Int32(1),
					IsNew: proto.Bool(owned == 0 && i == 0),
					Type:  proto.Int32(2),
				})
			}
			grantList = append(grantList, &pb.Reward{
				DefId: proto.Int32(row.RewardID),
				Count: proto.Int32(row.RewardValue),
				Type:  proto.Int32(2),
			})
			return
		}
		if !renderable(row.RewardID) {
			return
		}
		rw := &pb.Reward{
			DefId: proto.Int32(row.RewardID),
			Count: proto.Int32(row.RewardValue),
			Type:  proto.Int32(rewardTypeOf(row.RewardID)),
		}
		*rewards = append(*rewards, rw)
		grantList = append(grantList, rw)
	}
	for round := int32(0); round < times; round++ {
		rewards := make([]*pb.Reward, 0, len(plan.poolIDs))
		for _, poolID := range plan.poolIDs {
			if poolID <= 0 {
				continue
			}
			if !plan.useNormalPool {
				if fixedRows, fixed := cfg.FixedRewardPoolRows(poolID); fixed {
					for _, row := range fixedRows {
						appendSkipRow(row, &rewards)
					}
					continue
				}
			}
			var row *config.RewardPoolConfig
			var rok bool
			if plan.useNormalPool {
				row, rok = cfg.RollRewardPoolNormal(poolID, rnd)
			} else {
				row, rok = cfg.RollRewardPool(poolID, rnd)
			}
			if !rok {
				continue
			}
			appendSkipRow(row, &rewards)
		}
		if plan.eventCoinID > 0 && plan.eventCoinCount > 0 && renderable(plan.eventCoinID) {
			rw := &pb.Reward{
				DefId: proto.Int32(plan.eventCoinID),
				Count: proto.Int32(plan.eventCoinCount),
				Type:  proto.Int32(rewardTypeOf(plan.eventCoinID)),
			}
			rewards = append(rewards, rw)
			grantList = append(grantList, rw)
		}
		roundCostsPb := make([]*pb.Reward, 0, len(perRoundCosts[round]))
		for _, c := range perRoundCosts[round] {
			roundCostsPb = append(roundCostsPb, &pb.Reward{
				DefId: proto.Int32(c.ItemID),
				Count: proto.Int32(c.Count),
				Type:  proto.Int32(rewardTypeOf(c.ItemID)),
			})
		}
		history = append(history, &pb.OfflineBattleHistory{
			Num:             proto.Int32(round + 1),
			Cost:            roundCostsPb,
			Reward:          rewards,
			IsWin:           proto.Bool(true),
			AgExp:           skipRoundAgExp,
			Exp:             proto.Int32(plan.expPerRun),
			Support:         []int32{},
			Heart:           proto.Int32(0),
			PromotionReward: []*pb.Reward{},
		})
	}

	prestigeLists := make([][]*pb.Reward, 0, 1+len(history))
	prestigeLists = append(prestigeLists, grantList)
	for _, h := range history {
		if h != nil {
			prestigeLists = append(prestigeLists, h.Reward)
		}
	}
	s.applyPrestigeBattleGoldBonusLocked(uid, prestigeLists...)

	s.addCommanderExpLocked(player, plan.expPerRun*times)
	if len(grantList) > 0 {
		s.GrantPVERewardsLockedWithRand(uid, grantList, rnd)
	}

	// 汇总实际到账的金币，供 offlineReport 展示（不再写死 1000*times）。
	var goldTotal int32
	for _, rw := range grantList {
		if rw.GetDefId() == 1001 {
			goldTotal += rw.GetCount()
		}
	}

	// t209 修同源崩溃：6029 与 2013 共用同一个结束面板
	// （UIMultipleOnHookEndCtrl），面板在 offlineHistory.agExp 为空时会让
	// UIItemSlot.GetLvStr 拿 nil 做数值比较（AGDataManager.IsAGMaxLv:1256，
	// 现场 17:00:30.153 的 LuaException）。2013 不发放战姬经验，所以
	// 起点=现状（num==now，客户端隐藏箭头），但条目必须非空。
	skipAgExp, skipAgHeart := BuildMOHLevelExpPb(nil, s.mohSquadGirlsLocked(uid, squadID))
	playerLv := int32(1)
	if player != nil && player.Level > 0 {
		playerLv = player.Level
	}
	offHistory := &pb.OfflineHistory{
		Level:        proto.Int32(playerLv),
		Exp:          proto.Int32(plan.expPerRun * times),
		AgExp:        skipAgExp,
		AgHeart:      skipAgHeart,
		SupportHeart: []*pb.AgExp{},
		AgAllExp:     []*pb.AgExp{},
	}
	offReport := &pb.OfflineReport{
		SectionId: proto.Int32(sectionID),
		SquadId:   proto.Int32(squadID),
		Type:      proto.Int32(req.GetType()),
		Type1:     proto.Int32(req.GetType1()),
		Type2:     proto.Int32(req.GetType2()),
		ItemId:    proto.Int32(1001),
		ItemNum:   proto.Int32(goldTotal),
		ItemAdd:   proto.Int32(0),
		Time:      proto.Int32(int32(time.Now().Unix())),
	}

	s.savePlayerLocked(uid)
	log.Printf("[SKIP] uid=%d section=%d times=%d coupon=%v costs=%v equips=%d",
		uid, sectionID, times, isUseCoupon, plan.costs, len(equips))
	return history, offHistory, offReport, equips, nil
}
