package storage

// t24 P0 协议批存储层：道具背包 / 任务进度 / 邮件 / 图鉴。
//
// 设计约束（与既有 Store 保持一致）：
//   - 所有写操作持 s.mu.Lock 并调 saveLocked()；
//   - 读操作持 RLock，返回**值拷贝或防御性副本**，不把内部指针泄给调用方
//     （邮件/道具是会被上层遍历修改的结构，直接返回指针会撕裂读）；
//   - 上层 handler 若在持写锁期间需要多个集合，必须调用本文件的 *Locked 版本，
//     禁止在 Lock 内调 Store.GetXxx（会 RLock 自锁）。

import (
	"math"
	"sort"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// itemUpdateTimeWatermark returns the current atomic item updateTime watermark.
func (s *Store) itemUpdateTimeWatermark() int64 {
	return s.lastItemUpdateTime.Load()
}

// raiseItemUpdateTimeWatermark atomically raises the item updateTime watermark.
func (s *Store) raiseItemUpdateTimeWatermark(watermark int64) bool {
	return raiseAtomicWatermark(&s.lastItemUpdateTime, watermark)
}

// nextItemUpdateTimeLocked 返回严格递增的毫秒时间戳字符串。
//
// 客户端 ItemDataManager.SetItemFromPushData 的判定是
// "tonumber(new.updateTime) > tonumber(last.updateTime)" 才更新数量，
// 相等或更小会被静默丢弃 —— 所以同一件道具连续两次增量必须时间递增。
// 这里取 pb.NextSyncUpdateTimeMS() 与持久化水位 s.lastItemUpdateTime 的单调较大值，
// 既与货币增量共用时间线，又确保重启后绝不倒退。
func (s *Store) nextItemUpdateTimeLocked() string {
	var floor int64
	if ts := pb.NextSyncUpdateTimeMS(); ts != "" {
		if parsed, err := strconv.ParseInt(ts, 10, 64); err == nil && parsed > 0 {
			floor = parsed
		}
	}
	return strconv.FormatInt(nextAtomicWatermark(&s.lastItemUpdateTime, floor), 10)
}

// PlayerItemSnapshot 返回玩家背包的值拷贝（按 id 升序），ok=false 表示无该玩家。
func (s *Store) PlayerItemSnapshot(uid int32) ([]*model.PlayerItem, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, found := s.players[uid]; !found {
		return nil, false
	}
	bucket := s.playerItems[uid]
	out := make([]*model.PlayerItem, 0, len(bucket))
	for _, it := range bucket {
		if it == nil || it.Count <= 0 {
			continue
		}
		cp := *it
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, true
}

// PlayerItemCount 返回某件道具的数量（不存在为 0）。
func (s *Store) PlayerItemCount(uid, itemID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if bucket := s.playerItems[uid]; bucket != nil {
		if it := bucket[itemID]; it != nil {
			return it.Count
		}
	}
	return 0
}

// AddPlayerItem 增加道具数量并返回增量条目（供 10011 items 推送）。
// 返回的 UpdateTime 已保证严格递增。
func (s *Store) AddPlayerItem(uid, itemID, count int32) *model.PlayerItem {
	if count <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addItemLocked(uid, itemID, count)
}

// AddItemForTest 外部测试向背包添加道具。
func (s *Store) AddItemForTest(uid, itemID, count int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.addItemLocked(uid, itemID, count)
}

func (s *Store) addItemLocked(uid, itemID, count int32) *model.PlayerItem {
	if count <= 0 {
		return nil
	}
	if s.playerItems == nil {
		s.playerItems = make(map[int32]map[int32]*model.PlayerItem)
	}
	bucket := s.playerItems[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.PlayerItem)
		s.playerItems[uid] = bucket
	}
	it := bucket[itemID]
	if it == nil {
		it = &model.PlayerItem{ID: itemID, Count: 0}
		bucket[itemID] = it
	}
	it.Count += count
	it.UpdateTime = s.nextItemUpdateTimeLocked()
	s.savePlayerLocked(uid)
	cp := *it
	return &cp
}

// ConsumePlayerItem 扣除道具，数量不足时返回 (nil,false) 且不改动存档。
func (s *Store) ConsumePlayerItem(uid, itemID, count int32) (*model.PlayerItem, bool) {
	if count <= 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	bucket := s.playerItems[uid]
	if bucket == nil {
		return nil, false
	}
	it := bucket[itemID]
	if it == nil || it.Count < count {
		return nil, false
	}
	it.Count -= count
	it.UpdateTime = s.nextItemUpdateTimeLocked()
	if it.Count <= 0 {
		delete(bucket, itemID)
	}
	s.savePlayerLocked(uid)
	cp := *it
	return &cp, true
}

// GrantRewardsLocked 发放一组奖励（1001 金币 / 1002 钻石 / 1003 蓝钻 /
// 1009 体力 / 其余按道具入背包）。调用方必须已持写锁。
//
// 返回实际发生变化的货币增量与道具增量，供上层拼 10011 增量推送。
func (s *Store) GrantRewardsLocked(uid int32, rewards []*pb.Reward) ([]*pb.PlayerChangeReward, []*model.PlayerItem) {
	currency, items, mintedAG := s.applyLegacyRewardsLockedWithFlag(uid, rewards)
	if len(currency) > 0 || len(items) > 0 || mintedAG {
		s.savePlayerLocked(uid)
	}
	return currency, items
}

func (s *Store) applyLegacyRewardsLockedWithFlag(uid int32, rewards []*pb.Reward) ([]*pb.PlayerChangeReward, []*model.PlayerItem, bool) {
	var currency []*pb.PlayerChangeReward
	var items []*model.PlayerItem
	mintedAG := false
	player := s.players[uid]
	if player == nil {
		return nil, nil, false
	}
	cfgMgr := config.GetConfigManager()
	for _, rw := range rewards {
		if rw == nil || rw.GetCount() <= 0 {
			continue
		}
		defID := rw.GetDefId()
		count := rw.GetCount()
		switch defID {
		case pb.CoinGold:
			player.Gold += int64(count)
		case pb.CoinDiamond:
			player.Diamond += count
		case pb.CoinVDiamond:
			player.VDiamond += count
		case pb.CoinStrength:
			addPlayerPowerLocked(player, count, time.Now().Unix())
		case pb.CoinResearchTicket:
			player.ResearchTicket += count
		case pb.CoinSkipTicket:
			s.migrateLegacySkipTicketLocked(uid)
			player.SkipTicket += count
		case pb.CoinCommanderExp:
			s.addCommanderExpLocked(player, count)
			continue
		default:
			if cfgMgr != nil {
				if _, isAG := cfgMgr.GetArmorGirl(defID); isAG {
					existedBefore := s.countArmorGirlByTableLocked(uid, defID) > 0
					for n := int32(0); n < count; n++ {
						if info := s.mintArmorGirlLocked(uid, defID, 0, cfgMgr); info != nil {
							mintedAG = true
						}
					}
					if rw.IsNew == nil {
						rw.IsNew = proto.Bool(!existedBefore)
					}
					continue
				}
			}
			if it := s.addItemLockedNoSave(uid, defID, count); it != nil {
				items = append(items, it)
			}
			continue
		}
		currency = append(currency, &pb.PlayerChangeReward{
			DefID:      defID,
			Count:      count,
			UpdateTime: pb.NextSyncUpdateTimeMS(),
		})
	}
	return currency, items, mintedAG
}

// addItemLockedNoSave 同 addItemLocked 但不触发落盘（批量发奖时由调用方统一存一次）。
func (s *Store) addItemLockedNoSave(uid, itemID, count int32) *model.PlayerItem {
	if count <= 0 {
		return nil
	}
	if s.playerItems == nil {
		s.playerItems = make(map[int32]map[int32]*model.PlayerItem)
	}
	bucket := s.playerItems[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.PlayerItem)
		s.playerItems[uid] = bucket
	}
	it := bucket[itemID]
	if it == nil {
		it = &model.PlayerItem{ID: itemID, Count: 0}
		bucket[itemID] = it
	}
	it.Count += count
	it.UpdateTime = s.nextItemUpdateTimeLocked()
	// t29：活动任务 funType=3「收集勾玉/灰羽 N 个」只有一个权威数据源 ——
	// **玩家背包里该道具的持有量**（parameter[0] 就是活动货币 itemID，
	// 如 1043 勾玉 / 1045 灰羽，见 server/config/activity_config.go 注释）。
	// 因此把「活动货币类道具的入库量」累进计数器，由活动任务进度按
	// min(计数器, 末位目标) 重算，玩家花掉货币后任务进度不倒退（累计收集口径）。
	if isActivityTaskCurrency(itemID) {
		// t63：分币种键驱动 funType=3 求值，全局键仅作存量兼容。
		s.recordTaskEventLocked(uid, TaskCounterActivityCollect, count)
		s.recordTaskEventLocked(uid, taskCounterCurrencyCollectKey(itemID), count)
	}
	cp := *it
	return &cp
}

// ---------------------------------------------------------------------------
// 任务（CmdID 8002 GetTaskReward）
// ---------------------------------------------------------------------------

// TaskSnapshot 返回玩家任务进度的值拷贝（按 taskID 升序），ok=false 表示无该玩家。
func (s *Store) TaskSnapshot(uid int32) ([]*model.PlayerTaskProgress, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, found := s.players[uid]; !found {
		return nil, false
	}
	bucket := s.playerTasks[uid]
	out := make([]*model.PlayerTaskProgress, 0, len(bucket))
	for _, t := range bucket {
		if t == nil {
			continue
		}
		cp := *t
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out, true
}

// EnsureTask 惰性建立一条任务进度（Max 取自 TaskData.parameter 的首个数值）。
// 已存在则原样返回。调用方必须已持写锁。
func (s *Store) ensureTaskLocked(uid, taskID int32) *model.PlayerTaskProgress {
	if s.playerTasks == nil {
		s.playerTasks = make(map[int32]map[int32]*model.PlayerTaskProgress)
	}
	bucket := s.playerTasks[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.PlayerTaskProgress)
		s.playerTasks[uid] = bucket
	}
	if t := bucket[taskID]; t != nil {
		return t
	}
	// Max 播种口径（t14 统一）：与 handler.taskMaxSchedule（server/handler/task.go:95）
	// 完全同源 —— 一律取 TaskData.parameter 的**末位**目标值。
	//
	// 历史遗留是取 parameter[0]，但首位是 funType 专属的目标对象 id
	// （funType=6 是 sectionID、funType=15 是 stageID、type=3 补给是小时数），
	// 拿它当进度上限会让存档 Max 与下发 Max 不同源：handler 按末位下发
	// maxSchedule、存档里却是首位，一旦某条任务被推进就按错误上限判完成
	// （典型：type=3 parameter=[12,5] 首位 12 → 5 个就完成的任务要 12 个）。
	// 迁移影响：旧存档里已写入的 Max 不主动改写（避免玩家进度跳变），
	// 只对本次之后新建的进度槽生效。
	max := int32(1)
	if cfg, ok := s.cfgForTask(taskID); ok && cfg != nil {
		max = taskProgressMaxOf(cfg)
	}
	t := &model.PlayerTaskProgress{TaskID: taskID, Cur: 0, Max: max, State: model.TaskStateDoing}
	if cfg, ok := s.cfgForTask(taskID); ok && cfg != nil {
		if key := taskPeriodKeyForConfig(cfg, time.Now()); key != "" {
			t.Day = key
		}
	}
	bucket[taskID] = t
	return t
}

// taskProgressMaxOf 返回一条任务的进度上限（parameter 末位，兜底 1）。
//
// 这是「存档播种」与「handler 下发」的**唯一**口径函数：handler 侧的
// taskMaxSchedule（server/handler/task.go:95）语义必须与此完全一致，
// 否则客户端进度条会出现 maxSchedule 与存档 Max 打架。
// 之所以放在 storage 而不是 config：config 只承载配表原始字段，
// 进度上限是「存档语义」，两处若各自实现极易漂移（t14 之前就是这样）。
func taskProgressMaxOf(cfg *config.TaskConfig) int32 {
	if cfg == nil {
		return 1
	}
	if cfg.FunType == 30 {
		if n := int32(len(cfg.Parameter)); n > 0 {
			return n
		}
		return 1
	}
	if len(cfg.Parameter) == 0 {
		return 1
	}
	if v := cfg.Parameter[len(cfg.Parameter)-1]; v > 0 {
		return v
	}
	return 1
}

// AdvanceTaskProgressLocked 按 funType 推进任务进度（调用方持写锁）。
//
// 【t29 语义变更，务必读懂】
//
// 旧实现是「按 funType 把该 funType 名下**所有**任务槽的 Cur 同步 +delta」。
// 它有两个致命问题，正是 t29 「任务奖励一条都发不出去」的直接成因之一：
//
//  1. 它假设任务槽已经在存档里（依赖 ensureTaskLocked 现建），于是任何一次
//     推进都会把该 funType 的全部 519 行里同 funType 的任务全部物化，
//     客户端 8003 会收到成百上千条没被安排显示的任务；
//  2. 更关键的是：**它从来没有被任何生产代码调用过**（全仓只有
//     AdvanceTaskProgressForTest 这一处测试入口）。也就是说任务进度这条链
//     在生产里根本不存在，玩家做什么都不会让任务前进。
//
// 现在它退化成「funType 形状的事件适配器」：把 funType 翻译成对应的
// 计数器键（见 taskCounterKeysForFunType），走与生产完全相同的
// recordTaskEventLocked + recomputeTaskProgressLocked 路径。这样：
//   - 生产提交点既可以直接发计数器事件（RecordTaskEvents），
//     也可以按 funType 发（本函数），两条路殊途同归；
//   - 测试入口 AdvanceTaskProgressForTest 因此**真的在跑生产代码**，
//     不再是一条平行的、与线上行为不一致的旁路。
//
// 返回本次刚好从 Doing 变为 CanGet 的任务进度（值拷贝）。
func (s *Store) AdvanceTaskProgressLocked(uid, funType, delta int32) []*model.PlayerTaskProgress {
	if delta <= 0 {
		return nil
	}
	if _, found := s.players[uid]; !found {
		return nil
	}
	keys := taskCounterKeysForFunType(funType)
	if len(keys) == 0 {
		// 没有权威计数器来源的 funType（例如 funType=30 需要跨任务聚合）：
		// 宁可什么都不做，也不编造进度。
		return nil
	}
	// 惰性物化：把该 funType 的全部链头任务登记进存档后才有东西可重算。
	//
	// 【为什么必须惰性】
	//   TaskData 有 519 行、99 个链头。若登录时把 99 条全物化，8003 会一次性
	//   下发上百条任务；更糟的是被其他 funType 事件顺带物化出来的链中节点
	//   会让同一条任务在面板上重复出现（客户端 GetMissionByType 只隐藏
	//   state==ACQUIRED 且 nextTask>0 的条目，不会合并重复）。
	//   所以口径是：**哪个 funType 真的发生了事件，才物化哪个 funType 的链头**。
	//   8003 的 RecomputeAllTaskProgress 走的也是同一批物化结果，两者不冲突。
	for _, head := range s.cfgTaskHeadsForFunType(funType) {
		s.ensureTaskLocked(uid, head)
	}
	for _, key := range keys {
		s.recordTaskEventLocked(uid, key, delta)
	}
	newly := s.recomputeTaskProgressLocked(uid)
	s.savePlayerLocked(uid)
	return newly
}

// cfgTaskHeadsForFunType 返回某 funType 名下「未被其他行 nextTask 引用」的任务 id。
//
// 与本包另两个同类函数的区别：
//   - ConfigManager.TaskChainHeadsByType(typ) 按**页签 type** 过滤，不是 funType；
//   - ConfigManager.TasksByFunType(funType) 返回该 funType 的**全部**行（含链中节点），
//     直接拿去物化会让同一条链上的多个节点同时出现在面板。
//
// 本函数按 funType 取链头，正是 AdvanceTaskProgressLocked 需要的粒度。
func (s *Store) cfgTaskHeadsForFunType(funType int32) []int32 {
	// t44 O-2：算法唯一定义在 task_heads.go（TaskChainHeadsForFunType），这里只委托。
	// 原实现的 keys 参数从头到尾没被读过，一并删掉 —— 免得下一个人以为
	// 「计数器键会影响链头挑选」。
	return TaskChainHeadsForFunType(funType)
}

// EnsureTask 建一条任务进度并返回其拷贝（用于 8001 首屏把链头任务登记进存档）。
//
// Max 口径与 ensureTaskLocked 完全一致（TaskData.parameter **末位**目标值，
// 见 taskProgressMaxOf；t14 从「首位」统一过来），只是包一层写锁 + saveLocked，
// 供 handler 在登录推送前把「当前链节点」物化。
func (s *Store) EnsureTask(uid, taskID int32) (*model.PlayerTaskProgress, bool) {
	if taskID <= 0 {
		return nil, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return nil, false
	}
	bucket := s.playerTasks[uid]
	existed := false
	if bucket != nil {
		_, existed = bucket[taskID]
	}
	t := s.ensureTaskLocked(uid, taskID)
	if t == nil {
		return nil, false
	}
	if !existed {
		s.savePlayerLocked(uid)
	}
	cp := *t
	return &cp, true
}

// ---------------------------------------------------------------------------
// funType=27 每日定时补给任务的「时间窗 + 跨日重置」（t25 修复A）
// ---------------------------------------------------------------------------

// TaskStateExpired 是客户端 CONST.MISSION_STATE.EXPIRED（work/effective_lua/mt.lua:881-887
// 「0：未完成 1：完成 2：已经领取 3：过期 4：锁定」）。
//
// 客户端语义（work/effective_lua/MissionDataManager.lua:48-104 CheckMission）：
// funType==27 且 state ~= ACQUIRED 时按 parameter 的小时窗把 NOT_FINISHED 抬成
// FINISHED、窗口过后打 EXPIRED。服务端必须发同一个 3，UI 才会显示「已过期」
// 而不是把一条永远领不到的任务一直挂在「可领取」。
const TaskStateExpired int32 = 3

// taskRefreshHour 是每日刷新的整点（客户端 SERVER_CONFIG.REFRESH_TIME = 5，
// 见 work/effective_lua/mt.lua:1012-1014「每天早上5点刷新」）。
const taskRefreshHour = 5

// taskWindowCfg 是一条 funType=27 任务的时间窗。
//
// 客户端口径（work/effective_lua/MissionDataManager.lua:55-102）：
//   - end > start：[start, end) 可领；hour < start 未到点；hour >= end 过期；
//   - end <= start：跨午夜，hour >= start || hour < end 可领，其余过期。
//   - Lua 的 parameter 是 1 基（xls.parameter[1] 起始小时、[2] 结束小时），
//     对应 Go 的 Parameter[0]/Parameter[1]。
//
// 110001 的 [5,5] 因此落跨午夜分支且恒真 ⇒ 全天可领。
type taskWindowCfg struct {
	startHour int32
	endHour   int32
}

// taskWindowOf 解析 funType=27 的时间窗；非 funType=27 或 parameter 不足两个时 ok=false。
func taskWindowOf(cfg *config.TaskConfig) (taskWindowCfg, bool) {
	if cfg == nil || cfg.FunType != 27 || len(cfg.Parameter) < 2 {
		return taskWindowCfg{}, false
	}
	start := cfg.Parameter[0]
	end := cfg.Parameter[1]
	if start < 0 {
		start = 0
	}
	if start > 23 {
		start = 23
	}
	if end < 0 {
		end = 0
	}
	if end > 23 {
		end = 23
	}
	return taskWindowCfg{startHour: start, endHour: end}, true
}

// inWindow 判断给定小时是否落在时间窗内（与客户端 CheckMission 的分支一一对应）。
func (w taskWindowCfg) inWindow(hour int32) bool {
	if w.endHour > w.startHour {
		return hour >= w.startHour && hour < w.endHour
	}
	// 跨午夜（含 start == end 的全天语义）。
	return hour >= w.startHour || hour < w.endHour
}

// taskServiceDay 返回「当前服务日」的日期串（YYYY-MM-DD）。
//
// 客户端每天 5 点刷新（SERVER_CONFIG.REFRESH_TIME = 5）⇒ 凌晨 5 点前仍算前一天。
// 用同一口径归档，否则 0:00-5:00 之间上线的玩家会被判成新的一天而多领一次。
func taskServiceDay(now time.Time) string {
	now = now.In(config.CSTLocation())
	if now.Hour() < taskRefreshHour {
		now = now.Add(-24 * time.Hour)
	}
	return now.Format("2006-01-02")
}

// dailyWindowTasks 返回全部 funType=27 任务配表行（按 id 升序，便于日志与测试对齐）。
func (s *Store) dailyWindowTasks() []*config.TaskConfig {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	ids := mgr.TasksByFunType(27)
	out := make([]*config.TaskConfig, 0, len(ids))
	for _, id := range ids {
		if cfg, ok := mgr.GetTask(id); ok && cfg != nil {
			out = append(out, cfg)
		}
	}
	return out
}

// RefreshDailyTaskWindows 惰性刷新 funType=27 任务的当日状态（t25 修复A）。
//
// 【为什么是惰性而不是 ticker】
// 全仓没有任何定时器（grep 'time.NewTicker|time.Tick(' 零命中），冷启动重启后
// 全部进度从存档恢复。后台 ticker 会让「重启瞬间到下一次 tick」这段窗口里玩家
// 看到昨天的已领取态；惰性刷新挂在 8003（登录首屏）与 8002（领奖）两个必经
// 入口，语义严格更强且无并发重置抖动。
//
// 重置规则：
//   - Day 非今日（按 5 点刷新的服务日）⇒ 新的一天：Cur 归 0、Day 写今日、
//     State 按当前小时窗重判（窗口内 CanGet+Cur=Max，窗口外 Doing）；
//   - Day 是今日且在窗口内但 State 不是 CanGet ⇒ 抬成 CanGet（首次进入窗口）；
//   - 窗口外且 State==CanGet ⇒ 打 Expired（对齐客户端 CheckMission）；
//   - State==Claimed 的当日记录一律不动（当天只能领一次）。
//
// 返回是否有改动；有改动时内部已 saveLocked。
func (s *Store) RefreshDailyTaskWindows(uid int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return false
	}
	return s.refreshDailyTaskWindowsLocked(uid, time.Now())
}

// refreshDailyTaskWindowsLocked 是持锁版本（调用方持写锁，内部不重复加锁）。
func (s *Store) refreshDailyTaskWindowsLocked(uid int32, now time.Time) bool {
	if _, found := s.players[uid]; !found {
		return false
	}
	now = now.In(config.CSTLocation())
	day := taskServiceDay(now)
	hour := int32(now.Hour())
	changed := false
	for _, cfg := range s.dailyWindowTasks() {
		win, ok := taskWindowOf(cfg)
		if !ok {
			continue
		}
		t := s.ensureTaskLocked(uid, cfg.ID)
		if t == nil {
			continue
		}
		if t.Day != day {
			t.Day = day
			t.Max = taskProgressMaxOf(cfg)
			if win.inWindow(hour) {
				t.State = model.TaskStateCanGet
				t.Cur = t.Max
			} else {
				t.State = model.TaskStateDoing
				t.Cur = 0
			}
			t.Time = pb.NextSyncUpdateTimeMS()
			changed = true
			continue
		}
		if t.State == model.TaskStateClaimed {
			continue
		}
		if win.inWindow(hour) {
			if t.State != model.TaskStateCanGet {
				t.State = model.TaskStateCanGet
				t.Cur = t.Max
				t.Time = pb.NextSyncUpdateTimeMS()
				changed = true
			}
		} else if t.State == model.TaskStateCanGet {
			t.State = TaskStateExpired
			t.Time = pb.NextSyncUpdateTimeMS()
			changed = true
		}
	}
	if s.refreshPeriodicTasksLocked(uid, now) {
		changed = true
	}
	if changed {
		s.savePlayerLocked(uid)
	}
	return changed
}

// RefreshDailyTaskWindowsForTest 用注入的时间跑一次刷新（守护用例需要构造
// 「窗口内」「跨午夜」「跨日」等边界，不能依赖真实时钟）。
func (s *Store) RefreshDailyTaskWindowsForTest(uid int32, at time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refreshDailyTaskWindowsLocked(uid, at)
}

// ---------------------------------------------------------------------------
// 邮件（CmdID 11002 MailGetReward / 11006 DeleteMail / 11004 MailPush）
// ---------------------------------------------------------------------------

const (
	mailMaxAgeSeconds int64 = 30 * 86400
	mailMaxMailboxCap       = 100
)

func mailExpiredForCleanupAt(mail *model.PlayerMail, now int64) bool {
	if mail == nil {
		return true
	}
	if mail.Time > 0 && now < int64(mail.Time) {
		return false
	}
	anchor := int64(mail.Start)
	if anchor <= 0 {
		anchor = int64(mail.Time)
	}
	return anchor > 0 && now-anchor >= mailMaxAgeSeconds
}

func mailSortTimestamp(mail *model.PlayerMail) int64 {
	if mail == nil {
		return 0
	}
	if mail.Start > 0 {
		return int64(mail.Start)
	}
	if mail.Receive > 0 {
		return int64(mail.Receive)
	}
	return int64(mail.Time)
}

func clonePbRewards(rewards []*pb.Reward) []*pb.Reward {
	if len(rewards) == 0 {
		return nil
	}
	out := make([]*pb.Reward, 0, len(rewards))
	for _, rw := range rewards {
		if rw == nil {
			continue
		}
		if cloned, ok := proto.Clone(rw).(*pb.Reward); ok && cloned != nil {
			out = append(out, cloned)
		}
	}
	return out
}

func (s *Store) pruneExpiredMailsLocked(uid int32, now int64) bool {
	list := s.playerMails[uid]
	if len(list) == 0 {
		return false
	}
	kept := make([]*model.PlayerMail, 0, len(list))
	changed := false
	for _, m := range list {
		if mailExpiredForCleanupAt(m, now) {
			changed = true
			continue
		}
		kept = append(kept, m)
	}
	if changed {
		s.playerMails[uid] = kept
	}
	return changed
}

// enforceMailboxGovernanceLocked 清理超过 30 天的过期邮件，并在总数超过 100 封时
// 淘汰最旧的已领取邮件（保留未领取邮件）。调用方持 s.mu 写锁。
func (s *Store) enforceMailboxGovernanceLocked(uid int32, now int64) bool {
	changed := s.pruneExpiredMailsLocked(uid, now)
	list := s.playerMails[uid]
	for len(list) > mailMaxMailboxCap {
		evictIdx := -1
		for i, m := range list {
			if m == nil {
				evictIdx = i
				break
			}
			if m.Status == 0 {
				continue
			}
			if evictIdx < 0 {
				evictIdx = i
				continue
			}
			cur := list[evictIdx]
			tsI := mailSortTimestamp(m)
			tsCur := mailSortTimestamp(cur)
			if tsI < tsCur || (tsI == tsCur && m.ID < cur.ID) {
				evictIdx = i
			}
		}
		if evictIdx < 0 {
			break
		}
		list = append(list[:evictIdx], list[evictIdx+1:]...)
		changed = true
	}
	if changed {
		s.playerMails[uid] = list
	}
	return changed
}

// MailSnapshot 返回玩家邮件的值拷贝（按 ID 升序）。ok=false 表示无该玩家。
func (s *Store) MailSnapshot(uid int32) ([]*model.PlayerMail, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, found := s.players[uid]; !found {
		return nil, false
	}
	list := s.playerMails[uid]
	out := make([]*model.PlayerMail, 0, len(list))
	now := time.Now().Unix()
	for _, m := range list {
		if !gmMailVisibleAt(m, now) || mailExpiredForCleanupAt(m, now) {
			continue
		}
		out = append(out, clonePlayerMail(m))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, true
}

// GrantMail 投递一封邮件（同 ID 已存在则忽略，天然幂等）。
func (s *Store) GrantMail(uid int32, mail *model.PlayerMail) bool {
	if mail == nil || mail.ID <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.players[uid] == nil {
		return false
	}
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	now := time.Now().Unix()
	cleaned := s.pruneExpiredMailsLocked(uid, now)
	for _, m := range s.playerMails[uid] {
		if m != nil && m.ID == mail.ID {
			if cleaned {
				s.savePlayerLocked(uid)
			}
			return false
		}
	}
	cp := clonePlayerMail(mail)
	if cp.Start == 0 {
		cp.Start = int32(now)
	}
	if cp.Time == 0 {
		cp.Time = int32(now + mailMaxAgeSeconds)
	}
	s.playerMails[uid] = append(s.playerMails[uid], cp)
	s.enforceMailboxGovernanceLocked(uid, now)
	s.savePlayerLocked(uid)
	return true
}

// ClaimMailsLocked 领取指定邮件（调用方持写锁）：只处理未领取(status==0)的，
// 返回实际领取的 mailID 列表与合并后的奖励。已领邮件保持 status=1。
func (s *Store) ClaimMailsLocked(uid int32, mailIDs []int32) ([]int32, []*pb.Reward) {
	claimed, rewards := s.claimMailsLockedNoSave(uid, mailIDs)
	if len(claimed) > 0 {
		s.savePlayerLocked(uid)
	}
	return claimed, rewards
}

// claimMailsLockedNoSave 是 ClaimMailsLocked 的无落盘内核。调用方必须已持写锁。
func (s *Store) claimMailsLockedNoSave(uid int32, mailIDs []int32) ([]int32, []*pb.Reward) {
	var claimed []int32
	var rewards []*pb.Reward
	list := s.playerMails[uid]
	now := time.Now().Unix()
	for _, id := range mailIDs {
		for _, m := range list {
			if m == nil || m.ID != id || m.Status != 0 || gmMailExpiredAt(m, now) || mailExpiredForCleanupAt(m, now) {
				continue
			}
			m.Status = 1
			m.Receive = int32(now)
			claimed = append(claimed, id)
			rewards = append(rewards, mailRewardsToPb(m.Rewards)...)
		}
	}
	return claimed, rewards
}

// ClaimMails 领取指定邮件（公开版，内部持写锁）。
// 返回实际领取的 mailID 与合并后的奖励；已领/不存在的 id 被忽略。
func (s *Store) ClaimMails(uid int32, mailIDs []int32) ([]int32, []*pb.Reward) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return nil, nil
	}
	return s.ClaimMailsLocked(uid, mailIDs)
}

// ClaimMailsAndGrantRewards 在同一写锁区间内完成邮件标记、14 域全路由附件入账（含声望）与落盘安排。
// 返回实际领取的 mailID 列表与深拷贝附件切片，供 11002 回包使用；重复或不存在邮件零写入。
func (s *Store) ClaimMailsAndGrantRewards(uid int32, mailIDs []int32) ([]int32, []*pb.Reward) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return nil, nil
	}
	now := time.Now().Unix()
	cleaned := s.pruneExpiredMailsLocked(uid, now)
	claimed, rawRewards := s.claimMailsLockedNoSave(uid, mailIDs)
	if len(claimed) == 0 {
		if cleaned {
			s.savePlayerLocked(uid)
		}
		return nil, nil
	}
	cfg := config.GetConfigManager()
	grantOut := &GrantResult{}
	for _, rw := range rawRewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		defID := rw.GetDefId()
		count := rw.GetCount()
		if s.IsPrestigeItem(defID) {
			s.addPrestigeLocked(uid, defID, count)
			grantOut.Rewards = append(grantOut.Rewards, buildTypedReward(cfg, defID, count))
			continue
		}
		if s.grantSingleRewardLocked(uid, defID, count, cfg, nil, grantOut) {
			continue
		}
		if cfg == nil || !cfg.IsLoaded() {
			s.addItemLockedNoSave(uid, defID, count)
			grantOut.Rewards = append(grantOut.Rewards, buildTypedReward(cfg, defID, count))
		}
	}
	s.enforceMailboxGovernanceLocked(uid, now)
	s.savePlayerLocked(uid)
	return append([]int32(nil), claimed...), clonePbRewards(grantOut.Rewards)
}

// DeleteMails 删除「已领取」的邮件（公开版，内部持写锁）。
func (s *Store) DeleteMails(uid int32) []int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return nil
	}
	return s.DeleteMailsLocked(uid)
}

// DeleteMailsLocked 删除「已领取」的邮件（调用方持写锁）。
//
// 规则：只删已领取的（status!=0），保留未领取的 —— 防止客户端用一个空请求
// 把未读邮件连同奖励一起抹掉。返回实际删除的 mailID 列表。
func (s *Store) DeleteMailsLocked(uid int32) []int32 {
	list := s.playerMails[uid]
	if len(list) == 0 {
		return nil
	}
	now := time.Now().Unix()
	var kept []*model.PlayerMail
	var deleted []int32
	expiredCleaned := false
	for _, m := range list {
		if m == nil {
			expiredCleaned = true
			continue
		}
		if m.Status != 0 {
			deleted = append(deleted, m.ID)
			continue
		}
		if mailExpiredForCleanupAt(m, now) {
			expiredCleaned = true
			continue
		}
		kept = append(kept, m)
	}
	if len(deleted) == 0 && !expiredCleaned {
		return nil
	}
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	s.playerMails[uid] = kept
	s.savePlayerLocked(uid)
	return deleted
}

// ---------------------------------------------------------------------------
// 图鉴（CmdID 10017 GetHandbook / 10121 UnlockHandbook / 10018 push）
// ---------------------------------------------------------------------------

// HandbookSnapshot 返回玩家已解锁图鉴条目（按 id 升序）。ok=false 表示无该玩家。
func (s *Store) HandbookSnapshot(uid int32) ([]*model.PlayerHandbookGroup, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if _, found := s.players[uid]; !found {
		return nil, false
	}
	bucket := s.playerHandbook[uid]
	out := make([]*model.PlayerHandbookGroup, 0, len(bucket))
	for _, g := range bucket {
		if g == nil {
			continue
		}
		cp := *g
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, true
}

// HandbookIDSet 只读返回玩家已持久化解锁的全部图鉴组 id -> 解锁时间映射。
func (s *Store) HandbookIDSet(uid int32) map[int32]int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.playerHandbook[uid]
	out := make(map[int32]int32, len(bucket))
	for id, h := range bucket {
		if h != nil && id > 0 {
			out[id] = h.Time
		}
	}
	return out
}

// UnlockHandbook 解锁图鉴条目，返回本次**新增**的条目（已解锁的不重复返回）。
func (s *Store) UnlockHandbook(uid int32, ids []int32) []*model.PlayerHandbookGroup {
	if len(ids) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.unlockHandbookLocked(uid, ids, true)
}

// unlockHandbookLocked 在持写锁期间幂等解锁图鉴组列表；save=true 时在有新增条目时触发存档落盘。
func (s *Store) unlockHandbookLocked(uid int32, ids []int32, save bool) []*model.PlayerHandbookGroup {
	if len(ids) == 0 || s.players[uid] == nil {
		return nil
	}
	if s.playerHandbook == nil {
		s.playerHandbook = make(map[int32]map[int32]*model.PlayerHandbookGroup)
	}
	bucket := s.playerHandbook[uid]
	if bucket == nil {
		bucket = make(map[int32]*model.PlayerHandbookGroup)
		s.playerHandbook[uid] = bucket
	}
	var added []*model.PlayerHandbookGroup
	now := int32(time.Now().Unix())
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, exists := bucket[id]; exists {
			continue
		}
		g := &model.PlayerHandbookGroup{ID: id, Time: now}
		bucket[id] = g
		cp := *g
		added = append(added, &cp)
	}
	if save && len(added) > 0 {
		s.savePlayerLocked(uid)
	}
	return added
}

// unlockAGHandbookLocked 在持写锁期间解锁指定战姬 TableID 对应的图鉴组（若映射存在）。
func (s *Store) unlockAGHandbookLocked(uid, tableID int32, save bool) []*model.PlayerHandbookGroup {
	gid, ok := config.HandbookAGGroupIDForTableID(tableID)
	if !ok {
		return nil
	}
	return s.unlockHandbookLocked(uid, []int32{gid}, save)
}

// unlockSupportHandbookLocked 在持写锁期间解锁指定支援战姬对应的图鉴组（若映射存在）。
func (s *Store) unlockSupportHandbookLocked(uid, supportID int32, save bool) []*model.PlayerHandbookGroup {
	gid, ok := config.HandbookSupportGroupIDForID(supportID)
	if !ok {
		return nil
	}
	return s.unlockHandbookLocked(uid, []int32{gid}, save)
}

// unlockOathPlotHandbookLocked 在持写锁期间解锁指定战姬誓约剧情对应的图鉴组（若映射存在）。
func (s *Store) unlockOathPlotHandbookLocked(uid, tableID int32, save bool) []*model.PlayerHandbookGroup {
	gid, ok := config.HandbookOathPlotGroupIDForAG(tableID)
	if !ok {
		return nil
	}
	return s.unlockHandbookLocked(uid, []int32{gid}, save)
}

// unlockFavorVoiceHandbookLocked 按好感度等级幂等解锁对应纯语音图鉴组（...06/...08/...10），仅与好感度挂钩，不与誓约绑定。
func (s *Store) unlockFavorVoiceHandbookLocked(uid, entityID, configAGID, favorability int32, save bool) []*model.PlayerHandbookGroup {
	if entityID <= 0 || favorability <= 0 {
		return nil
	}
	fm := config.GetFavorManager()
	if fm == nil {
		return nil
	}
	if configAGID <= 0 {
		configAGID = entityID
	}
	lv, _ := fm.CalcFavorLevel(configAGID, favorability)
	gids := config.HandbookFavorVoiceGroupsFor(entityID, lv)
	if len(gids) == 0 {
		return nil
	}
	return s.unlockHandbookLocked(uid, gids, save)
}

// cfgForTask 取任务配表行（配表缺失时 ok=false，调用方按默认值兜底）。
func (s *Store) cfgForTask(taskID int32) (*config.TaskConfig, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil, false
	}
	return mgr.GetTask(taskID)
}

// mailRewardsToPb 把邮件附件转成响应里的 REWARD 列表。
func mailRewardsToPb(items []*model.PlayerItem) []*pb.Reward {
	out := make([]*pb.Reward, 0, len(items))
	for _, it := range items {
		if it == nil || it.Count <= 0 {
			continue
		}
		out = append(out, &pb.Reward{
			DefId:   protoInt32(it.ID),
			Count:   protoInt32(it.Count),
			Type:    protoInt32(2),
			Quality: protoInt32(1),
		})
	}
	return out
}

// protoInt32 取址助手（pb.Reward 是 proto2 风格可选字段，需要指针）。
func protoInt32(v int32) *int32 { return &v }

// DeductCurrency 扣除一种货币，余额不足返回 false 且不改动存档。
//
// 只处理登录下发的四种货币（1001/1002/1003/1009）：其它 id 走道具背包，
// 由 ConsumePlayerItem 负责。货币面板与背包是两套数据结构，混用会让
// 客户端两个 UI 显示不一致。
func (s *Store) DeductCurrency(uid, defID, amount int32) bool {
	if amount <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.players[uid]
	if p == nil {
		return false
	}
	switch defID {
	case pb.CoinGold:
		if p.Gold < int64(amount) {
			return false
		}
		p.Gold -= int64(amount)
	case pb.CoinDiamond:
		if p.Diamond < amount {
			return false
		}
		p.Diamond -= amount
	case pb.CoinVDiamond:
		if p.VDiamond < amount {
			return false
		}
		p.VDiamond -= amount
	case pb.CoinStrength:
		if !deductPlayerPowerLocked(p, amount, time.Now().Unix()) {
			return false
		}
	default:
		return false
	}
	// t29：资源消耗类任务（funType=14「消耗N点能源」、金币/钻石消耗类）的
	// 统一埋点。这里是所有扣货币路径的收口（签到扣费、重铸扣费、商店购买等），
	// 放在扣减成功之后，绝不统计被拒绝的扣费。
	s.recordCurrencySpendTaskLocked(uid, defID, amount)
	s.recomputeTaskProgressLocked(uid)
	s.savePlayerLocked(uid)
	return true
}

// currencyBalanceInt32AtLocked 在已持 s.mu 读/写锁且给定统一时间戳 nowUnix 的前提下，
// 复用权威余额计算 currencyBalanceAtLocked 并执行与 currencyBalanceLocked 一致的 int32 饱和裁剪。
func (s *Store) currencyBalanceInt32AtLocked(uid, defID int32, nowUnix int64) int32 {
	bal := s.currencyBalanceAtLocked(uid, defID, nowUnix)
	if bal > math.MaxInt32 {
		return math.MaxInt32
	}
	if bal < math.MinInt32 {
		return math.MinInt32
	}
	return int32(bal)
}

// CurrencyBalance 返回某种货币的当前余额（道具类返回背包数量）。
func (s *Store) CurrencyBalance(uid, defID int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.currencyBalanceInt32AtLocked(uid, defID, time.Now().Unix())
}

// FullCurrencySnapshot 持有单次 RLock 与同一时间戳下的全量货币权威快照
// （12 个具名字段 + pb.ExtraCurrencyIDs 中所有非零余额）。
type FullCurrencySnapshot struct {
	Gold           int64
	Diamond        int32
	VDiamond       int32
	Power          int32
	Ticket         int32
	TrainExp       int32
	ResearchTicket int32
	Sample1072     int32
	SkipTicket1603 int32
	SpecialTicket  int32
	AgRecruitBook  int32
	PassExp        int32
	Extra          map[int32]int32
}

// CurrencySnapshotFull 在单次 s.mu.RLock() 与单次 time.Now().Unix() 下采集全部
// 12 个具名货币及 pb.ExtraCurrencyIDs（220 个扩展货币）的原子快照，与逐个调用
// CurrencySnapshot + CurrencyBalance 完全等价。
func (s *Store) CurrencySnapshotFull(uid int32) (FullCurrencySnapshot, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, found := s.players[uid]
	if !found || p == nil {
		return FullCurrencySnapshot{}, false
	}
	now := time.Now().Unix()
	projPower, _ := projectPlayerPowerWithBonus(p, s.prestigePowerLimitBonusLocked(uid), now)
	var extra map[int32]int32
	for _, cid := range pb.ExtraCurrencyIDs {
		if bal := s.currencyBalanceInt32AtLocked(uid, cid, now); bal > 0 {
			if extra == nil {
				extra = make(map[int32]int32)
			}
			extra[cid] = bal
		}
	}
	return FullCurrencySnapshot{
		Gold:           p.Gold,
		Diamond:        p.Diamond,
		VDiamond:       p.VDiamond,
		Power:          projPower,
		Ticket:         s.currencyBalanceInt32AtLocked(uid, pb.CoinTicket, now),
		TrainExp:       s.currencyBalanceInt32AtLocked(uid, pb.CoinTrainingExp, now),
		ResearchTicket: s.currencyBalanceInt32AtLocked(uid, pb.CoinResearchTicket, now),
		Sample1072:     s.currencyBalanceInt32AtLocked(uid, pb.CoinWeeklyBossSample, now),
		SkipTicket1603: s.currencyBalanceInt32AtLocked(uid, pb.CoinSkipTicket, now),
		SpecialTicket:  s.currencyBalanceInt32AtLocked(uid, pb.CoinSpecialTicket, now),
		AgRecruitBook:  s.currencyBalanceInt32AtLocked(uid, pb.CoinAgRecruitBook, now),
		PassExp:        s.currencyBalanceInt32AtLocked(uid, pb.CoinPassExp, now),
		Extra:          extra,
	}, true
}

// GrantRewards 是 GrantRewardsLocked 的持锁包装：一级入口，供 handler 直接调用。
func (s *Store) GrantRewards(uid int32, rewards []*pb.Reward) ([]*pb.PlayerChangeReward, []*model.PlayerItem) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.GrantRewardsLocked(uid, rewards)
}

// AdvanceTaskProgressForTest 是测试专用入口：按 funType 推进并落盘。
//
// 【t29 注释纠偏】旧注释声称「生产路径由网络层在战斗胜利/消耗道具/升级等
// 事件处调用同一实现」—— 事实上那条生产路径**从未写过**（全仓只有本函数
// 一个调用者），这句空头承诺直接掩盖了「任务进度链缺失」这个根因。
//
// 现在生产路径是真实存在的：业务提交点调用 RecordTaskEvents（战斗结算、
// 装备强化/熔铸/分解、战姬升级/升星/技能升级、抽卡、商店购买等），
// 而本函数与生产走**完全相同的实现**（AdvanceTaskProgressLocked 现在只是
// 把 funType 翻译成计数器键，见其注释），因此这里的测试结果对线上行为有效。
//
// 保留它是因为 8002 的守护测试需要「不真的打一场也能造出可领取状态」。
func (s *Store) AdvanceTaskProgressForTest(uid, funType, delta int32) []*model.PlayerTaskProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.AdvanceTaskProgressLocked(uid, funType, delta)
}

// ForceSetTaskProgressForTest 是测试专用入口：直接把一批任务的进度覆盖成给定值。
//
// 【为什么需要它】
//
//	AdvanceTaskProgressForTest 只能按 funType 推进，而 TaskData 有 44 种 funType，
//	其中大部分（如 funType=55 的 64 条）没有对应的服务端业务倒灌点；
//	想验证「领取那一条链头任务」就必须能把任意一条任务的 Cur 推到 Max。
//
// 只在测试里使用；生产代码不得调用（会绕过业务校验）。
func (s *Store) ForceSetTaskProgressForTest(uid int32, taskID int32, tasks []*model.PlayerTaskProgress) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.players[uid]; !ok {
		return false
	}
	bucket := s.playerTasks[uid]
	if bucket == nil {
		return false
	}
	for _, t := range tasks {
		if t == nil || t.TaskID != taskID {
			continue
		}
		cp := *t
		cp.Time = pb.NextSyncUpdateTimeMS()
		bucket[taskID] = &cp
		s.savePlayerLocked(uid)
		return true
	}
	return false
}
