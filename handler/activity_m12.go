package handler

import (
	"errors"
	"log"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"time"

	"server/config"
	"server/pb"
	"server/storage"
)

// ActivityM12Handler 处理 M12 活动域的核心缺口协议与 S2C 推送构造。
//
// 对应 CmdEnum：
//   12006 GetRandomStore
//   12007 BuyRandomGoods
//   12008 RefreshRandomStore
//   12009 EventStoreList
//   12021 AlchemyExplore
//   12022 AlchemyExploreCancel
//   12023 AlchemyExploreFinish
//   12024 AlchemyTaskFinish
//   12025 GetPointRankReward
//
// S2C 推送构造器：
//   12001 NoticePush
//   12002 SignPush
//   12004 ActivityPush
//   12011 ActivityGroupPush
//   12012 SignRewardPush
//   12020 AlchemyPush
//   12026 EventScorePush

const (
	m12KindAlchemyTask    = "m12_alchemy_task"
	m12KindAlchemyEnd     = "m12_alchemy_end"
	m12KindAlchemyFinish  = "m12_alchemy_finish"
	m12KindAlchemyBalance = "m12_alchemy_balance"
	m12KindAlchemyInit    = "m12_alchemy_init"
	m12KindPointRankRewd  = "m12_point_rank"
)

type ActivityM12Handler struct {
	store                *storage.Store
	cfg                  *config.ConfigManager
	configDir            string
	groupOverrideForTest map[int32]*config.EventRandomPoolGroupConfig
}

// NewActivityM12Handler 构造 M12 处理器。
func NewActivityM12Handler(store *storage.Store, cfg *config.ConfigManager) *ActivityM12Handler {
	return &ActivityM12Handler{store: store, cfg: cfg}
}

// SetConfigDirForTest 设置配表目录（仅供测试）。
func (h *ActivityM12Handler) SetConfigDirForTest(dir string) {
	h.configDir = dir
}

// SetGroupOverrideForTest 设置随机商店组覆盖（仅供测试）。
func (h *ActivityM12Handler) SetGroupOverrideForTest(groupID int32, grp *config.EventRandomPoolGroupConfig) {
	if h.groupOverrideForTest == nil {
		h.groupOverrideForTest = make(map[int32]*config.EventRandomPoolGroupConfig)
	}
	h.groupOverrideForTest[groupID] = grp
}

func (h *ActivityM12Handler) getConfigDir() string {
	if h.configDir != "" {
		return h.configDir
	}
	candidates := []string{
		"data/config",
		filepath.Join("server", "data", "config"),
		filepath.Join("..", "data", "config"),
		filepath.Join("..", "..", "server", "data", "config"),
	}
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			return c
		}
	}
	return "data/config"
}

func (h *ActivityM12Handler) getGroupConfig(resolvedGroup int32) (*config.EventRandomPoolGroupConfig, bool) {
	if h.groupOverrideForTest != nil {
		if grp, ok := h.groupOverrideForTest[resolvedGroup]; ok {
			return grp, true
		}
	}
	if h.cfg == nil {
		return nil, false
	}
	return h.cfg.GetRandomPoolGroup(resolvedGroup)
}

func (h *ActivityM12Handler) getGroupAllPoolItems(grp *config.EventRandomPoolGroupConfig) []*config.EventRandomPoolConfig {
	if grp == nil || h.cfg == nil {
		return nil
	}
	var all []*config.EventRandomPoolConfig
	for _, t := range grp.NormalTurn {
		all = append(all, h.cfg.GetRandomPoolItems(t)...)
	}
	if grp.FinalTurn > 0 {
		all = append(all, h.cfg.GetRandomPoolItems(grp.FinalTurn)...)
	}
	return all
}

// ---- 12006 / 12007 / 12008 随机兑换商店 ----

func (h *ActivityM12Handler) resolveRandomStoreTarget(reqGroupID int32) (int32, *config.EventRandomPoolGroupConfig, []int32, bool) {
	resolvedGroup := reqGroupID
	if h.cfg != nil {
		resolvedGroup = h.cfg.ResolveRandomGroupID(reqGroupID)
	}
	grpCfg, ok := h.getGroupConfig(resolvedGroup)
	if !ok || grpCfg == nil {
		return resolvedGroup, nil, nil, false
	}
	if grpCfg.ID > 0 {
		resolvedGroup = grpCfg.ID
	}

	seen := map[int32]bool{resolvedGroup: true}
	var aliasIDs []int32
	addAlias := func(id int32) {
		if id > 0 && !seen[id] {
			seen[id] = true
			aliasIDs = append(aliasIDs, id)
		}
	}
	addAlias(reqGroupID)
	if h.cfg != nil {
		for _, actID := range h.cfg.AllEventIDs() {
			ev, has := h.cfg.GetActivityEvent(actID)
			if !has || ev == nil {
				continue
			}
			for _, rg := range ev.RandomGroup {
				if rg == resolvedGroup {
					addAlias(actID)
					break
				}
			}
		}
	}
	return resolvedGroup, grpCfg, aliasIDs, true
}

func buildAjaxRandPoolBeans(stocks []storage.RandomStoreItemStock) []pb.AjaxRandPoolBean {
	beans := make([]pb.AjaxRandPoolBean, len(stocks))
	for i, s := range stocks {
		beans[i] = pb.AjaxRandPoolBean{
			ID:            s.ID,
			RewardPool:    s.RewardPool,
			ItemType:      s.ItemType,
			DropItemID:    s.DropItemID,
			DropPoolValue: s.DropPoolValue,
		}
	}
	return beans
}

// HandleGetRandomStore 处理 12006 GetRandomStore。
func (h *ActivityM12Handler) HandleGetRandomStore(uid int32, body []byte) ([]byte, *HandlerSync) {
	groupID, err := pb.UnmarshalGetRandomGroupBean(body)
	if err != nil || groupID <= 0 {
		return pb.MarshalGetRandomGroupBeanS2C(int32(pb.Err_ParamError), nil), nil
	}
	if h.cfg != nil {
		now := time.Now().Unix()
		known, open := storage.ActivityRandomGroupAccessAt(h.cfg, groupID, now)
		if known && !open {
			log.Printf("[ActivityM12] 12006 GetRandomStore denied: uid=%d groupID=%d now=%d reason=NotOpenTime", uid, groupID, now)
			return pb.MarshalGetRandomGroupBeanS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil), nil
		}
	}

	resolvedGroup, grpCfg, aliasIDs, ok := h.resolveRandomStoreTarget(groupID)
	if !ok {
		return pb.MarshalGetRandomGroupBeanS2C(int32(pb.Err_ParamError), nil), nil
	}

	allPoolItems := h.getGroupAllPoolItems(grpCfg)
	turn, canReset, stocks := h.store.GetRandomStoreStateWithAliases(uid, resolvedGroup, grpCfg, allPoolItems, aliasIDs)

	group := &pb.AjaxRandomGroupBean{
		ID:              resolvedGroup,
		Turn:            turn,
		Refresh:         canReset,
		RandPoolBeanMap: buildAjaxRandPoolBeans(stocks),
	}
	return pb.MarshalGetRandomGroupBeanS2C(int32(pb.Err_Success), group), nil
}

// HandleBuyRandomGoods 处理 12007 BuyRandomGoods。
func (h *ActivityM12Handler) HandleBuyRandomGoods(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalBuyRandGoods(body)
	if err != nil || req == nil || req.GroupID <= 0 || req.Num <= 0 || req.ThisTurn <= 0 {
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	if h.cfg != nil {
		now := time.Now().Unix()
		known, open := storage.ActivityRandomGroupAccessAt(h.cfg, req.GroupID, now)
		if known && !open {
			log.Printf("[ActivityM12] 12007 BuyRandomGoods denied: uid=%d groupID=%d now=%d reason=NotOpenTime", uid, req.GroupID, now)
			return pb.MarshalGetRandPoolBeanS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil, nil), nil
		}
	}

	resolvedGroup, grpCfg, aliasIDs, ok := h.resolveRandomStoreTarget(req.GroupID)
	if !ok || h.cfg == nil {
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}

	costItemID, costNum, costOK := h.cfg.GetRandomStoreOneCost(grpCfg.OneCostAmount, h.getConfigDir())
	if !costOK {
		log.Printf("[ActivityM12] BuyRandomGoods uid=%d group=%d 成本配置缺失: %d", uid, req.GroupID, grpCfg.OneCostAmount)
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	totalCost64 := int64(costNum) * int64(req.Num)
	if costNum < 0 || totalCost64 < 0 || (costItemID != pb.CoinGold && totalCost64 > math.MaxInt32) {
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}

	allPoolItems := h.getGroupAllPoolItems(grpCfg)
	before := takeSyncSnapshot(h.store, uid)
	rnd := rand.New(rand.NewSource(time.Now().UnixNano()))
	turn, canReset, stocks, rewards, err := h.store.BuyRandomGoodsAtomicWithAliases(uid, resolvedGroup, grpCfg, allPoolItems, req.ThisTurn, req.Num, costItemID, costNum, rnd, aliasIDs)
	if err != nil {
		log.Printf("[ActivityM12] BuyRandomGoods uid=%d group=%d 错误: %v", uid, req.GroupID, err)
		if errors.Is(err, storage.ErrRandomStoreNoFunds) {
			return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_Insufficient), nil, nil), nil
		}
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}

	group := &pb.AjaxRandomGroupBean{
		ID:              resolvedGroup,
		Turn:            turn,
		Refresh:         canReset,
		RandPoolBeanMap: buildAjaxRandPoolBeans(stocks),
	}
	return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_Success), group, rewards), before.diff(h.store, uid)
}

// HandleRefreshRandomStore 处理 12008 RefreshRandomStore。
func (h *ActivityM12Handler) HandleRefreshRandomStore(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalBuyRandGoods(body)
	if err != nil || req == nil || req.GroupID <= 0 {
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	if h.cfg != nil {
		now := time.Now().Unix()
		known, open := storage.ActivityRandomGroupAccessAt(h.cfg, req.GroupID, now)
		if known && !open {
			log.Printf("[ActivityM12] 12008 RefreshRandomStore denied: uid=%d groupID=%d now=%d reason=NotOpenTime", uid, req.GroupID, now)
			return pb.MarshalGetRandPoolBeanS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil, nil), nil
		}
	}

	resolvedGroup, grpCfg, aliasIDs, ok := h.resolveRandomStoreTarget(req.GroupID)
	if !ok {
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}

	allPoolItems := h.getGroupAllPoolItems(grpCfg)
	nextTurn, canReset, stocks, err := h.store.RefreshRandomStoreAtomicWithAliases(uid, resolvedGroup, grpCfg, allPoolItems, req.ThisTurn, aliasIDs)
	if err != nil {
		log.Printf("[ActivityM12] RefreshRandomStore uid=%d group=%d 错误: %v", uid, req.GroupID, err)
		return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_ParamError), nil, nil), nil
	}

	group := &pb.AjaxRandomGroupBean{
		ID:              resolvedGroup,
		Turn:            nextTurn,
		Refresh:         canReset,
		RandPoolBeanMap: buildAjaxRandPoolBeans(stocks),
	}
	return pb.MarshalGetRandPoolBeanS2C(int32(pb.Err_Success), group, nil), nil
}

// ---- 12009 EventStoreList ----

// HandleEventStoreList 处理 12009 EventStoreList。
//
// 契约：按 req.StoreID（缺失时回退 req.GroupID 对应活动的 StoreID）查 EventstoreData_Xls 与
// EventgoodsData_Xls 全量商品（覆盖 9000100..9850115），并填充玩家已购次数 PurchaseCount。
// 若 storeID 不在配表中，返回空货架（不编造商品）。
func (h *ActivityM12Handler) HandleEventStoreList(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalStoreList(body)
	if err != nil || req == nil {
		return pb.MarshalStoreListS2C(int32(pb.Err_ParamError), nil), nil
	}
	now := time.Now().Unix()
	if req.GroupID > 0 && h.cfg != nil {
		if event, ok := h.cfg.GetActivityEvent(req.GroupID); ok && event != nil && !h.cfg.ActivityOpenAt(req.GroupID, now) {
			return pb.MarshalStoreListS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil), nil
		}
	}
	storeID := req.StoreID
	if storeID <= 0 && req.GroupID > 0 && h.cfg != nil {
		if ev, ok := h.cfg.GetActivityEvent(req.GroupID); ok && ev != nil && ev.StoreID > 0 {
			storeID = ev.StoreID
		} else if ids := h.cfg.ActivityStoreIDs(req.GroupID); len(ids) > 0 {
			storeID = ids[0]
		}
	}
	if known, open := storage.ActivityStoreAccessAt(h.cfg, storeID, now); known && !open {
		return pb.MarshalStoreListS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil), nil
	}
	store := &pb.Store{
		ID:        storeID,
		GoodsList: []*pb.Goods{},
	}
	if h.cfg != nil && storeID > 0 {
		if storeCfg, ok := h.cfg.GetEventStore(storeID); ok && storeCfg != nil {
			store.StartTime = storeCfg.StartTime
			store.EndTime = storeCfg.EndTime
			scheduleEventID := req.GroupID
			if scheduleEventID <= 0 {
				for _, actID := range h.cfg.AllEventIDs() {
					for _, sid := range h.cfg.ActivityStoreIDs(actID) {
						if sid == storeID {
							scheduleEventID = actID
							break
						}
					}
					if scheduleEventID > 0 {
						break
					}
				}
			}
			if scheduleEventID > 0 {
				if schedule, okSched := h.cfg.OperationSchedule("activity", scheduleEventID); okSched {
					store.StartTime = int32(schedule.StartTime)
					store.EndTime = int32(schedule.EndTime)
				}
			}
			if store.EndTime == 0 {
				store.EndTime = 2147483647
			}
			for _, g := range h.cfg.EventStoreGoods(storeID) {
				if g == nil {
					continue
				}
				buyNum := int32(0)
				if h.store != nil && uid > 0 {
					buyNum = h.store.PurchaseCount(uid, storeID, g.ID)
				}
				store.GoodsList = append(store.GoodsList, &pb.Goods{
					ID:       g.ID,
					Position: int32(len(store.GoodsList)),
					BuyNum:   buyNum,
					PayMent:  0,
				})
			}
		}
	}
	return pb.MarshalStoreListS2C(int32(pb.Err_Success), store), nil
}

// ---- 12025 GetPointRankReward ----

// HandleGetPointRankReward 处理 12025 GetPointRankReward。
//
// 依据 TimeeventpointrankData_Xls（id -> pointNum / rewardGroup / belongGroup）与 RewardpoolData_Xls：
//   - 配表命中时校验活动积分余额（若活动配了 pointId）、防重（ActExtMark）、14 域发奖并返回 rewards + HandlerSync；
//   - 兼容未入表占位 ID（不编造奖励）。
func (h *ActivityM12Handler) HandleGetPointRankReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalGetPointRankReward(body)
	if err != nil || req == nil || req.ID <= 0 {
		return pb.MarshalGetPointRankRewardS2C(int32(pb.Err_ParamError), nil), nil
	}
	afm := config.GetActivityFullManager()
	if row, ok := afm.GetEventPointRank(req.ID); ok && row != nil && h.cfg != nil {
		// 校验所属活动开放窗与 BelongGroup 归属，防止跨活动借用积分或未开放时白嫖。
		if req.GroupID <= 0 {
			return pb.MarshalGetPointRankRewardS2C(int32(pb.Err_ParamError), nil), nil
		}
		now := time.Now().Unix()
		if !h.cfg.ActivityOpenAt(req.GroupID, now) {
			return pb.MarshalGetPointRankRewardS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil), nil
		}
		ev, hasEv := h.cfg.GetActivityEvent(req.GroupID)
		if !hasEv || ev == nil || !activityHasPointRankGroup(ev, row.BelongGroup) {
			return pb.MarshalGetPointRankRewardS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), nil), nil
		}
		// 积分门槛校验必须先于核销，防止零门槛白嫖：客户端 UILTScoreRewardCtrl.lua:50 与
		// LTActivityDataManager.lua:1418 均按 TimeeventData.eventPoints 读取积分币（仅缺省时回退 PointID）。
		if row.PointNum > 0 {
			pointCurrency := ev.EventPoints
			if pointCurrency <= 0 {
				pointCurrency = ev.PointID
			}
			if pointCurrency <= 0 || h.store.CurrencyBalance(uid, pointCurrency) < row.PointNum {
				return pb.MarshalGetPointRankRewardS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), nil), nil
			}
		}
		// 原子去重标记，防止并发重复领奖。
		if !h.store.ActExtMark(uid, m12KindPointRankRewd, req.ID, 1) {
			return pb.MarshalGetPointRankRewardS2C(int32(pb.Err_Success), nil), nil
		}
		poolRows := h.cfg.RewardPoolRows(row.RewardGroup)
		rewards := make([]*pb.Reward, 0, len(poolRows))
		for _, rr := range poolRows {
			if rr == nil || rr.RewardID <= 0 || rr.RewardValue <= 0 {
				continue
			}
			rid := rr.RewardID
			rcnt := rr.RewardValue
			rtyp := int32(2)
			rewards = append(rewards, &pb.Reward{DefId: &rid, Count: &rcnt, Type: &rtyp})
		}
		sync, _ := grantRoutedRewardsSync(h.store, h.cfg, uid, rewards)
		return pb.MarshalGetPointRankRewardS2C(int32(pb.Err_Success), rewards), sync
	}
	h.store.ActExtMark(uid, m12KindPointRankRewd, req.ID, 1)
	return pb.MarshalGetPointRankRewardS2C(int32(pb.Err_Success), nil), nil
}

func activityHasPointRankGroup(ev *config.ActivityEventConfig, belongGroup int32) bool {
	if ev == nil || belongGroup <= 0 {
		return false
	}
	for _, pr := range ev.PointRank {
		if pr == belongGroup {
			return true
		}
	}
	return false
}

// ---- 12021 / 12022 / 12023 / 12024 莱莎炼金 ----

// HandleAlchemyExplore 处理 12021 AlchemyExplore。
// endTime 由配表 showTime 计算（非写死）；重复开始覆盖旧探险（ActExtSet 语义）。
func (h *ActivityM12Handler) HandleAlchemyExplore(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalAlchemyExplore(body)
	if err != nil || req == nil || req.AlchemyID <= 0 || req.TaskID <= 0 {
		return pb.MarshalAlchemyExploreS2C(int32(pb.Err_ParamError), 0, 0), nil
	}
	now := time.Now().Unix()
	if !h.cfg.AlchemyExploreOpenAt(req.AlchemyID, now) {
		log.Printf("[ActivityM12] 12021 AlchemyExplore denied: uid=%d alchemyID=%d taskID=%d now=%d reason=NotOpenTime",
			uid, req.AlchemyID, req.TaskID, now)
		return pb.MarshalAlchemyExploreS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), 0, 0), nil
	}
	row, ok := h.cfg.GetAlchemyExplore(req.TaskID)
	if !ok || row.DurationSeconds <= 0 {
		return pb.MarshalAlchemyExploreS2C(int32(pb.Err_ParamError), 0, 0), nil
	}
	// areaId 可选；给出时必须与任务所属区域一致（每 4 个任务一组，组 id=1..5）。
	if req.AreaID > 0 && (req.TaskID-1)/4+1 != req.AreaID {
		return pb.MarshalAlchemyExploreS2C(int32(pb.Err_ParamError), 0, 0), nil
	}
	endTime := uint32(time.Now().Unix() + int64(row.DurationSeconds))
	h.store.ActExtSet(uid, m12KindAlchemyTask, req.AlchemyID, req.TaskID)
	h.store.ActExtSet(uid, m12KindAlchemyEnd, req.AlchemyID, int32(endTime))
	return pb.MarshalAlchemyExploreS2C(int32(pb.Err_Success), req.TaskID, endTime), nil
}

// HandleAlchemyExploreCancel 处理 12022 AlchemyExploreCancel；幂等清空。
func (h *ActivityM12Handler) HandleAlchemyExploreCancel(uid int32, body []byte) ([]byte, *HandlerSync) {
	alchemyID, err := pb.UnmarshalAlchemyExploreCancel(body)
	if err != nil || alchemyID <= 0 {
		return pb.MarshalAlchemyExploreCancelS2C(int32(pb.Err_ParamError)), nil
	}
	h.store.ActExtSet(uid, m12KindAlchemyTask, alchemyID, 0)
	h.store.ActExtSet(uid, m12KindAlchemyEnd, alchemyID, 0)
	return pb.MarshalAlchemyExploreCancelS2C(int32(pb.Err_Success)), nil
}

// HandleAlchemyExploreFinish 处理 12023 AlchemyExploreFinish。
// 未开始/未到期：Locked 且任务与 endTime 均不变；到期：按 exploreReward 发奖并清空。
func (h *ActivityM12Handler) HandleAlchemyExploreFinish(uid int32, body []byte) ([]byte, *HandlerSync) {
	alchemyID, err := pb.UnmarshalAlchemyExploreFinish(body)
	if err != nil || alchemyID <= 0 {
		return pb.MarshalAlchemyExploreFinishS2C(int32(pb.Err_ParamError), nil, 0), nil
	}
	taskID := h.store.ActExtValue(uid, m12KindAlchemyTask, alchemyID)
	endTime := h.store.ActExtValue(uid, m12KindAlchemyEnd, alchemyID)
	if taskID <= 0 || endTime <= 0 || time.Now().Unix() < int64(endTime) {
		return pb.MarshalAlchemyExploreFinishS2C(int32(pb.Err_Locked), nil, 0), nil
	}
	row, ok := h.cfg.GetAlchemyExplore(taskID)
	if !ok {
		return pb.MarshalAlchemyExploreFinishS2C(int32(pb.Err_ParamError), nil, 0), nil
	}
	items := alchemyItems(row.Rewards)
	h.grantAlchemyItems(uid, items)
	h.store.ActExtSet(uid, m12KindAlchemyTask, alchemyID, 0)
	h.store.ActExtSet(uid, m12KindAlchemyEnd, alchemyID, 0)
	return pb.MarshalAlchemyExploreFinishS2C(int32(pb.Err_Success), items, taskID), nil
}

// HandleAlchemyTaskFinish 处理 12024 AlchemyTaskFinish。
// 依据 AlchemytaskData_Xls（37 条任务）：
//   - 重复提交幂等返回 Success（不重复扣料/发奖，areas 为空避免重复弹窗）；
//   - 首次提交校验 preTask 与 taskItem 材料余额，扣减耗材并发放 taskReward；
//   - 仅下发本次新解锁的区域（state 由 0->1），balance 覆盖本次受影响道具（含扣到 0 的材料）。
func (h *ActivityM12Handler) HandleAlchemyTaskFinish(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalAlchemyTaskFinish(body)
	if err != nil || req == nil || req.TaskID <= 0 {
		return pb.MarshalAlchemyTaskFinishS2CFull(int32(pb.Err_ParamError), 0, nil, nil, nil, nil, nil), nil
	}
	taskCfg, ok := config.GetAlchemyTask(req.TaskID)
	if !ok || taskCfg == nil {
		return pb.MarshalAlchemyTaskFinishS2CFull(int32(pb.Err_ParamError), 0, nil, nil, nil, nil, nil), nil
	}
	alchemyID := req.AlchemyID
	if alchemyID <= 0 {
		alchemyID = 1
	}
	h.ensureAlchemyInitialItems(uid, alchemyID)

	claimed := h.store.ActExtAll(uid, m12KindAlchemyFinish)
	if claimed[req.TaskID] != 0 {
		finishTasks, unfinished, _ := h.alchemyState(claimed)
		return pb.MarshalAlchemyTaskFinishS2CFull(int32(pb.Err_Success), req.TaskID, nil, finishTasks, unfinished, nil, h.alchemyBalance(uid)), nil
	}
	for _, preID := range taskCfg.PreTasks {
		if claimed[preID] == 0 {
			return pb.MarshalAlchemyTaskFinishS2CFull(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), req.TaskID, nil, nil, nil, nil, nil), nil
		}
	}
	for _, cost := range taskCfg.TaskItems {
		if cost.ItemID <= 0 || cost.Count <= 0 {
			continue
		}
		if h.store.ActExtValue(uid, m12KindAlchemyBalance, cost.ItemID) < cost.Count {
			return pb.MarshalAlchemyTaskFinishS2CFull(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), req.TaskID, nil, nil, nil, nil, nil), nil
		}
	}

	_, _, beforeAreas := h.alchemyState(claimed)
	beforeState := make(map[int32]int32, len(beforeAreas))
	for _, a := range beforeAreas {
		beforeState[a.ID] = a.State
	}

	affectedIDs := make([]int32, 0, len(taskCfg.TaskItems)+len(taskCfg.TaskRewards))
	for _, cost := range taskCfg.TaskItems {
		if cost.ItemID <= 0 || cost.Count <= 0 {
			continue
		}
		cur := h.store.ActExtValue(uid, m12KindAlchemyBalance, cost.ItemID)
		next := cur - cost.Count
		if next < 0 {
			next = 0
		}
		h.store.ActExtSet(uid, m12KindAlchemyBalance, cost.ItemID, next)
		affectedIDs = append(affectedIDs, cost.ItemID)
	}
	items := alchemyItems(taskCfg.TaskRewards)
	h.grantAlchemyItems(uid, items)
	for _, it := range items {
		if it.ID > 0 {
			affectedIDs = append(affectedIDs, it.ID)
		}
	}
	h.store.ActExtMark(uid, m12KindAlchemyFinish, req.TaskID, 1)

	claimed = h.store.ActExtAll(uid, m12KindAlchemyFinish)
	finishTasks, unfinished, afterAreas := h.alchemyState(claimed)
	var newlyUnlocked []pb.AjaxAlchemyExploreArea
	for _, a := range afterAreas {
		if beforeState[a.ID] == 0 && a.State == 1 {
			newlyUnlocked = append(newlyUnlocked, a)
		}
	}
	return pb.MarshalAlchemyTaskFinishS2CFull(int32(pb.Err_Success), req.TaskID, items, finishTasks, unfinished, newlyUnlocked, h.alchemyBalanceWithIDs(uid, affectedIDs)), nil
}

// ensureAlchemyInitialItems 按 AlchemyinitialData_Xls 幂等补发初始材料（每账号仅一次，绝不以余额为 0 判断）。
func (h *ActivityM12Handler) ensureAlchemyInitialItems(uid, alchemyID int32) {
	if h.store == nil || uid <= 0 || alchemyID <= 0 {
		return
	}
	if !h.store.ActExtMark(uid, m12KindAlchemyInit, alchemyID, 1) {
		return
	}
	initRows := config.AlchemyInitialItems(alchemyID)
	items := make([]pb.AjaxAlchemyItem, 0, len(initRows))
	for _, row := range initRows {
		items = append(items, pb.AjaxAlchemyItem{ID: row.ItemID, Count: row.Count})
	}
	h.grantAlchemyItems(uid, items)
}

// grantAlchemyItems 把 ALCHEMYITEM 写入莱莎炼金独立库存。
// 这些 id（10001..）与 ItemlistData 的普通背包 id 同名但语义不同，绝不能写 AddPlayerItem。
func (h *ActivityM12Handler) grantAlchemyItems(uid int32, items []pb.AjaxAlchemyItem) {
	for _, it := range items {
		if it.ID <= 0 || it.Count <= 0 {
			continue
		}
		cur := h.store.ActExtValue(uid, m12KindAlchemyBalance, it.ID)
		next := int64(cur) + int64(it.Count)
		if next > math.MaxInt32 {
			next = math.MaxInt32
		}
		h.store.ActExtSet(uid, m12KindAlchemyBalance, it.ID, int32(next))
	}
}

// alchemyBalance 返回仓库中全部 count>0 的炼金道具（供 12020 推送与幂等回放）。
func (h *ActivityM12Handler) alchemyBalance(uid int32) []pb.AjaxAlchemyItem {
	return h.alchemyBalanceWithIDs(uid, nil)
}

// alchemyBalanceWithIDs 返回全部正库存及本次受影响（含扣减至 0）的炼金道具，
// 供客户端 ReplaceItems 准确把消耗光的材料同步为 0。
func (h *ActivityM12Handler) alchemyBalanceWithIDs(uid int32, mustInclude []int32) []pb.AjaxAlchemyItem {
	all := h.store.ActExtAll(uid, m12KindAlchemyBalance)
	idSet := make(map[int32]bool, len(all)+len(mustInclude))
	for id, n := range all {
		if n > 0 {
			idSet[id] = true
		}
	}
	for _, id := range mustInclude {
		if id > 0 {
			idSet[id] = true
		}
	}
	ids := make([]int32, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]pb.AjaxAlchemyItem, 0, len(ids))
	for _, id := range ids {
		out = append(out, pb.AjaxAlchemyItem{ID: id, Count: all[id]})
	}
	return out
}

// alchemyState 按 AlchemytaskData_Xls（37 条任务）与 AlchemyexploregroupData_Xls（5 个区域）推导现态：
//   - 区域 1（areaUnlockCondition={1} Void）默认解锁 state=1；
//   - 区域 2..5 依 ConditionData（118..121 = RyzaTask{1, 5/12/19/28}）完成对应任务后解锁 state=1。
func (h *ActivityM12Handler) alchemyState(claimed map[int32]int32) ([]int32, []int32, []pb.AjaxAlchemyExploreArea) {
	ids := config.AlchemyTaskIDs()
	finish := make([]int32, 0, len(claimed))
	unfinished := make([]int32, 0, len(ids))
	for _, id := range ids {
		if claimed[id] != 0 {
			finish = append(finish, id)
		} else {
			unfinished = append(unfinished, id)
		}
	}
	groups := config.AlchemyExploreGroups()
	areas := make([]pb.AjaxAlchemyExploreArea, 0, len(groups))
	for _, grp := range groups {
		unlocked := true
		for _, condID := range grp.AreaUnlockConditions {
			cond, ok := config.GetConditionConfig(condID)
			if !ok || cond == nil {
				unlocked = false
				break
			}
			switch cond.Condition {
			case "Void":
				// 默认开放
			case "RyzaTask":
				if len(cond.Params) < 2 || claimed[cond.Params[1]] == 0 {
					unlocked = false
				}
			default:
				unlocked = false
			}
			if !unlocked {
				break
			}
		}
		state := int32(0)
		if unlocked {
			state = 1
		}
		areas = append(areas, pb.AjaxAlchemyExploreArea{ID: grp.ID, State: state})
	}
	return finish, unfinished, areas
}

func alchemyItems(rewards []config.AlchemyReward) []pb.AjaxAlchemyItem {
	out := make([]pb.AjaxAlchemyItem, 0, len(rewards))
	for _, r := range rewards {
		out = append(out, pb.AjaxAlchemyItem{ID: r.ItemID, Count: r.Count})
	}
	return out
}

// ---- M12 S2C 推送构造器 ----

// BuildNoticePush 构造 12001 NoticePush。
func (h *ActivityM12Handler) BuildNoticePush(uid int32) []byte {
	return pb.MarshalNoticePush([]pb.AjaxNotice{})
}

// BuildSignPush 构造 12002 SignPush。
func (h *ActivityM12Handler) BuildSignPush(uid int32) []byte {
	return pb.MarshalSignPush([]pb.AjaxSignMessage{}, 0)
}

// BuildActivityPush 构造 12004 ActivityPush（只列当前通过统一活动开关的活动）。
func (h *ActivityM12Handler) BuildActivityPush(uid int32) []byte {
	_ = uid
	if h == nil || h.cfg == nil {
		return pb.MarshalActivityInfoPush([]int32{})
	}
	now := time.Now().Unix()
	eventIDs := make([]int32, 0)
	for _, eventID := range h.cfg.AllEventIDs() {
		if h.cfg.ActivityOpenAt(eventID, now) {
			eventIDs = append(eventIDs, eventID)
		}
	}
	return pb.MarshalActivityInfoPush(eventIDs)
}

// BuildActivityGroupPush 构造 12011 ActivityGroupPush（与 12003 共用全活动子玩法章节装配）。
func (h *ActivityM12Handler) BuildActivityGroupPush(uid, groupID int32) []byte {
	var chapters []*pb.ActivityChapter
	if h != nil && h.store != nil && h.cfg != nil && uid > 0 && groupID > 0 {
		chapters = NewActivityHandler(h.store, h.cfg).BuildActivityGroupChapters(uid, groupID)
	}
	if chapters == nil {
		chapters = []*pb.ActivityChapter{}
	}
	return pb.MarshalActivityGroupPush(groupID, chapters)
}

// BuildSignRewardPush 构造 12012 SignRewardPush。
func (h *ActivityM12Handler) BuildSignRewardPush(day, id int32, rewards []*pb.Reward) []byte {
	return pb.MarshalSignRewardPush(day, id, rewards)
}

// BuildAlchemyPush 构造 12020 AlchemyPush；含初始材料幂等补发、仓库库存、5 区域状态与当前探险任务。
func (h *ActivityM12Handler) BuildAlchemyPush(uid, alchemyID int32) []byte {
	if h == nil || h.store == nil || uid <= 0 || alchemyID <= 0 {
		return nil
	}
	h.ensureAlchemyInitialItems(uid, alchemyID)
	claimed := h.store.ActExtAll(uid, m12KindAlchemyFinish)
	finishTasks, unfinished, areas := h.alchemyState(claimed)
	curTask := h.store.ActExtValue(uid, m12KindAlchemyTask, alchemyID)
	curEndTime := uint32(0)
	if curTask > 0 {
		curEndTime = uint32(h.store.ActExtValue(uid, m12KindAlchemyEnd, alchemyID))
	}
	return pb.MarshalAlchemyPushWithRepo(alchemyID, h.alchemyBalance(uid), finishTasks, unfinished, areas, curTask, curEndTime)
}

// BuildEventScorePush 构造 12026 EventScorePush。
func (h *ActivityM12Handler) BuildEventScorePush(id, count int32) []byte {
	return pb.MarshalEventScorePush(id, count)
}
