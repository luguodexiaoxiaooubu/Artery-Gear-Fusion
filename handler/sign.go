package handler

// ============================================================================
// CmdID 12000 Sign —— 签到领取
//
// 契约依据：client_dump/protos/Activity.proto（Sign / Sign_S2C）
//           docs/agent_cache/module_notes/protocol-dossiers/phase3-first-handler-verification.md
//
// 客户端侧：
//   - 发送：SignDataManager.SendMessageGetShopData(id, day)
//           （work/device_lua_all/SignDataManager.lua:1641-1649）
//           RequestCenter.SendMsg_Sign(id, day)
//           （client_dump/lua/Logic/RequestCenter.lua:1301-1307）—— 同构，全库无 UI 调用点。
//   - 回包：DataManager.Sign_S2CCallback（work/device_lua_all/DataManager.lua:3349-3362）
//           仅判 errorCode == Success 后 ActivityManager.SetIsSignBool(false)；
//           【不读 day / id】，签到列表的展示数据来自 12002 SignPush / 12012 SignRewardPush。
//   ⇒ 因此服务端必须自己持久化签到记录，否则重复签到无法拦住、面板无法复原。
//
// 配表口径（server/data/config/，t4 从 Lua 源重建）：
//   SigninData_Xls[1] = {note:"每日签到", Rewards:[1001,28], model:2, Type:1, TimeType:1}
//   SigninData_Xls[2] = {note:"7日签到",  Rewards:[1040,7], model:1, Type:1, TimeType:3}
//   SigninData_Xls[3] = {note:"7日签到",  Rewards:[1047,7], model:1, Type:1, TimeType:3}
//   Rewards = [首个 SigninrewardData 行 id, 该组档位总数]
//   ⇒ day(1..N) 对应的奖励行 id = Rewards[0] + day - 1（实测三组 id 均连续）
//   SigninrewardData_Xls[id] = {sign_id, Rewards:[itemid], RewardsCount:[num],
//                               CostType:1002(钻石), CostCount:10}
//   ⇒ 全表 42 行 CostType 均为 1002、CostCount 均为 10。
//
// 【t22 修订】本客户端**没有任何 12000 发送点**：SignDataManager.SendMessageGetShopData
// （work/device_lua_all/SignDataManager.lua:1641-1649）在 device_lua_all /
// effective_lua / client_dump 三份 Lua 全库零调用，签到格子点击
// （UISignMainCtrl.On30DayCellBtnClick, work/device_lua_all/UISignMainCtrl.lua:605-611）
// 只弹 Utility.RewardTip 物品说明。⇒ 12000 保留为兼容入口，但「每日签到」的实际
// 发放改由登录时 SyncDailySignGrant 结算（见该函数注释与 t22 证据文档）。
// ============================================================================

import (
	"encoding/json"
	"strconv"
	"time"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// SignHandler 处理 12000 签到。
type SignHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewSignHandler 创建 SignHandler。
func NewSignHandler(store *storage.Store, cfg *config.ConfigManager) *SignHandler {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	return &SignHandler{store: store, cfg: cfg}
}

// Store returns the backing storage for login/TCP push deduplication.
func (h *SignHandler) Store() *storage.Store {
	if h == nil {
		return nil
	}
	return h.store
}

// CurrentSignClaimDay returns the current 05:00-reset service day key (YYYY-MM-DD).
func CurrentSignClaimDay() string {
	return signClaimDay()
}

// signRewardForDay 把 (签到组 id, 档位序号) 解析成配表行。
//
// day 从 1 开始；Rewards[0] 是该组第一个奖励行 id，Rewards[1] 是总档位数。
// day 越界或配表缺行返回 nil —— 调用方必须报错，不可静默发奖。
func (h *SignHandler) signRewardForDay(signCfg *config.SigninConfig, day int32) *config.SigninRewardConfig {
	if signCfg == nil || len(signCfg.Rewards) < 2 {
		return nil
	}
	firstID := signCfg.Rewards[0]
	total := signCfg.Rewards[1]
	if day < 1 || day > total {
		return nil
	}
	rewardID := firstID + day - 1
	row, ok := h.cfg.GetSigninReward(rewardID)
	if !ok || row == nil {
		return nil
	}
	// 交叉校验：配表 sign_id 必须回指该签到组，否则说明 id 映射错位。
	if row.SignID != signCfg.ID {
		return nil
	}
	return row
}

// signRewards 把奖励行的 Rewards/RewardsCount 配对成 pb.Reward 列表。
//
// 两个数组按索引一一配对；长度不等时取较短者（配表 trim 后可能少一个 0）。
func signRewards(row *config.SigninRewardConfig) []*pb.Reward {
	if row == nil {
		return nil
	}
	n := len(row.Rewards)
	if len(row.RewardsCount) < n {
		n = len(row.RewardsCount)
	}
	out := make([]*pb.Reward, 0, n)
	for i := 0; i < n; i++ {
		itemID := row.Rewards[i]
		count := row.RewardsCount[i]
		if itemID == 0 || count <= 0 {
			continue
		}
		out = append(out, &pb.Reward{
			DefId: proto32(itemID),
			Count: proto32(count),
			Type:  proto32(2),
		})
	}
	return out
}

// HandleSign (MsgID: 12000) —— 领取某签到组某一天的奖励。
//
// 阶段A（任一失败零改动）：
//  1. req.id 必须是 SigninData_Xls 的合法主键（1/2/3）
//  2. req.day 必须落在该组档位区间内，且能解析到 SigninrewardData 行
//  3. 该 (id, day) 未被领取过（AlreadySign=15012）
//  4. 消耗 CostType/CostCount 充足（InsufficientToConsume=1008）
//
// 阶段B：store.CommitSign 在同一写锁内「查重 -> 扣费 -> 落记录」。
// 成功后再发奖励（发奖走 GrantRewards，与扣费分开但同一请求内完成）。
func (h *SignHandler) HandleSign(uid int32, req *pb.SignReq) (*pb.SignRsp, *HandlerSync) {
	if req == nil || req.ID == 0 || req.Day == 0 {
		return &pb.SignRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}
	signCfg, ok := h.cfg.GetSigninConfig(req.ID)
	if !ok || signCfg == nil {
		return &pb.SignRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}
	row := h.signRewardForDay(signCfg, req.Day)
	if row == nil {
		return &pb.SignRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}
	// 已领取？对 28 日每日签到，若上一轮已领满且已跨至新服务日，允许第 1 档原子重置开启新周期。
	resetGroup := false
	if _, signed := h.store.SignRecord(uid, req.ID, req.Day); signed {
		if isAutoDailySignGroup(signCfg) && req.Day == 1 {
			ids := h.cfg.SigninRewardIDsForSign(req.ID)
			claimed, signedToday := h.claimedBySign(uid)
			if !signedToday[req.ID] && nextAutoSignDay(claimed[req.ID], int32(len(ids))) == 0 {
				resetGroup = true
			}
		}
		if !resetGroup {
			return &pb.SignRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_AlreadySign)}, nil
		}
	}
	rewards := signRewards(row)
	if len(rewards) == 0 {
		// 配表行没有任何有效奖励 —— 发不出去就别扣费。
		return &pb.SignRsp{ErrorCode: int32(pb.Err_EquipTableNull)}, nil
	}

	// 阶段B：一次落盘完成「查重 -> 扣费 -> 记账 -> 发奖」。
	//
	// 【t29 事务化】奖励随 SignDebit 一起进 CommitSign，由同一把写锁、
	// 同一次 saveLocked 处理。旧实现是先 CommitSign（含 saveLocked）再
	// 单独 GrantRewards（又一次 saveLocked），两次落盘之间若崩溃，玩家会
	// 出现「钻石扣了、奖励没到」。把发奖并进提交，状态只可能全有或全无。
	before := takeSyncSnapshot(h.store, uid)
	result, _ := h.store.CommitSign(uid, storage.SignDebit{
		CostItemID: row.CostType,
		CostCount:  row.CostCount,
		SignID:     req.ID,
		Day:        req.Day,
		Rewards:    rewards,
		ClaimDay:   signClaimDay(),
		ResetGroup: resetGroup,
	})
	switch result {
	case storage.SignCommitOK:
		// 奖励已随提交在同一事务内发放（见 storage.CommitSign）。
	case storage.SignCommitAlready:
		return &pb.SignRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_AlreadySign)}, nil
	case storage.SignCommitNoCost:
		return &pb.SignRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_InsufficientToConsume)}, nil
	default:
		return &pb.SignRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}

	rsp := &pb.SignRsp{
		ErrorCode: int32(pb.Err_Success),
		Day:       req.Day,
		ID:        req.ID,
		DaySet:    true,
		IDSet:     true,
	}
	return rsp, before.diff(h.store, uid)
}

// signClaimDay 返回签到记录的服务日（YYYY-MM-DD）。
//
// 口径与任务系统一致（storage.taskServiceDay 的 5 点切日）：客户端
// mt.lua:1013 SERVER_CONFIG.REFRESH_TIME = 5，凌晨 5 点前算前一天。
// 单独实现而不复用 storage 的内部函数，是因为 handler 层不该依赖 storage
// 的未导出符号；两处都只是对同一常量做同样减法，守护用例锁口径。
func signClaimDay() string {
	now := config.NowCST()
	if now.Hour() < 5 {
		now = now.Add(-24 * time.Hour)
	}
	return now.Format("2006-01-02")
}

// ---------------------------------------------------------------------------
// 12002 SignPush / 12012 SignRewardPush
//
// 【为什么必须有这两包】12000 Sign 的回包客户端只判 errorCode
// （work/device_lua_all/DataManager.lua:3355-3365），签到面板的**全部**展示
// 数据都来自主动推送：
//   12002 Sign_S2C_Push → DataManager.lua:3335-3341 → SignDataManager.SetData
//         → SignData = msg（message[i].id / message[i].can / message[i].get）
//   12012 Sign_Reward_Push → DataManager.lua:3343-3354 → SetSignData +
//         ActivityManager.SetIsFirst(true) + SetIsSignBool(true)（签到红点）
// 两者客户端都**从不主动请求**（RequestCenter 无发送点），只能服务端推。
//
// 【字段口径（SIGEMESSAGE 的 proto 定义在 client_dump/protos 里缺失，
// 只有 Sign_S2C_Push 的 repeated 引用；字段取自客户端唯一消费点）】
//   id   = SigninData_Xls 主键（SetData 用 message[i].id 合并、GetData(type) 用
//          message[i].id == type 命中；UISignCtrl.lua:363 用 GetCanData(1) 取
//          「7日签到组」的 can 列表）
//   get  = 已领取档位的**奖励行 id**（与 can 同一 id 空间：UISignCtrl.lua:364-372
//          用 GetSignReward(type) 的字典按 id 反查）
//   can  = 今日可领档位的**奖励行 id**；若今天该组已签过则为空
//   type = SigninData_Xls.Type，sort = SigninData_Xls.sort
//   startTime/endTime = 0（SigninData_Xls 无时间字段，TimeType 只描述周期形态，
//          没有可下发的时间戳；不下发比编造安全）
//   refreshTime（12002 包级 field 2）= 0，同样无配表依据
//
// 【今日上限】config 里 model=1 是 7 日签到、model=2 是 28 日每日签到，
// 两者都是「每天一档」；因此 can 只给**下一个未领档位**，且同一工作日
// （5 点切日，见 signClaimDay）已签到过就整组不给 can —— 不用「全部未领
// 档位都塞进 can」的写法，否则客户端可以第一天把 28 档全部点亮。
// ---------------------------------------------------------------------------

// signRecordClaimDay 把签到记录的 Time（毫秒时间戳字符串）还原成工作日。
//
// Time 由 storage.CommitSign 写入 config.NowCST().UnixMilli()（20261202 B6A #28：
// 与 signClaimDay 共用同一真实墙钟与 05:00 CST 日界；旧实现误用
// pb.NextSyncUpdateTimeMS() 的严格递增合成计数器，高吞吐下会超前漂移跨日界），
// 不是日期字符串；这里按 signClaimDay() 同一套 5 点切日复原，
// 保证「今天是否已签」与写记录时用的日界完全一致。
func signRecordClaimDay(rec *model.PlayerSignRecord) string {
	if rec == nil {
		return ""
	}
	ms, err := strconv.ParseInt(rec.Time, 10, 64)
	if err != nil || ms <= 0 {
		return ""
	}
	t := config.UnixCST(ms / 1000)
	if t.Hour() < 5 {
		t = t.Add(-24 * time.Hour)
	}
	return t.Format("2006-01-02")
}

// signGroupState 汇总某一签到组的已领/可领档位。
type signGroupState struct {
	Get     []int32
	Can     []int32
	CanDay  int32
	CanRewa []*pb.Reward
}

// signGroupState 计算某一签到组相对该玩家当前存档的状态。
//
// 返回 ok=false 表示配表缺行/奖励 id 列表为空 —— 调用方必须跳过该组，
// 不能拼半条 message。
func (h *SignHandler) signGroupState(uid int32, signCfg *config.SigninConfig, claimedDays map[int32]bool, signedToday bool) (*signGroupState, bool) {
	if signCfg == nil {
		return nil, false
	}
	ids := h.cfg.SigninRewardIDsForSign(signCfg.ID)
	if len(ids) == 0 {
		return nil, false
	}
	st := &signGroupState{}
	nextDay := int32(0)
	for i, rewardID := range ids {
		day := int32(i + 1)
		if claimedDays[day] {
			st.Get = append(st.Get, rewardID)
			continue
		}
		if nextDay == 0 {
			nextDay = day
		}
	}
	if nextDay == 0 && !signedToday && isAutoDailySignGroup(signCfg) {
		// 28 日每日签到领满一轮后跨至新服务日：展示新周期首档可领，旧轮次已领清空。
		st.Get = nil
		st.Can = append(st.Can, ids[0])
		st.CanDay = 1
		if row, ok := h.cfg.GetSigninReward(ids[0]); ok && row != nil {
			st.CanRewa = signRewards(row)
		}
		return st, true
	}
	if nextDay > 0 && !signedToday {
		st.Can = append(st.Can, ids[nextDay-1])
		st.CanDay = nextDay
		if row, ok := h.cfg.GetSigninReward(ids[nextDay-1]); ok && row != nil {
			st.CanRewa = signRewards(row)
		}
	}
	return st, true
}

// claimedBySign 把签到记录快照按签到组归并成「已领 day 集合 + 今日是否已签」。
func (h *SignHandler) claimedBySign(uid int32) (map[int32]map[int32]bool, map[int32]bool) {
	claimed := make(map[int32]map[int32]bool)
	signedToday := make(map[int32]bool)
	records, _ := h.store.SignRecordSnapshot(uid)
	today := signClaimDay()
	for _, rec := range records {
		if rec == nil {
			continue
		}
		if claimed[rec.SignID] == nil {
			claimed[rec.SignID] = make(map[int32]bool)
		}
		claimed[rec.SignID][rec.Day] = true
		if signRecordClaimDay(rec) == today {
			signedToday[rec.SignID] = true
		}
	}
	return claimed, signedToday
}

// BuildSignPush 构造 12002 SignPush 载荷；无任何可下发签到组时返回 nil。
func (h *SignHandler) BuildSignPush(uid int32) []byte {
	if h == nil || h.store == nil || h.cfg == nil {
		return nil
	}
	claimed, signedToday := h.claimedBySign(uid)
	msgs := make([]pb.AjaxSignMessage, 0, 4)
	for _, signID := range h.cfg.SigninConfigIDs() {
		signCfg, ok := h.cfg.GetSigninConfig(signID)
		if !ok || signCfg == nil {
			continue
		}
		st, ok := h.signGroupState(uid, signCfg, claimed[signID], signedToday[signID])
		if !ok {
			continue
		}
		msgs = append(msgs, pb.AjaxSignMessage{
			ID:   signCfg.ID,
			Get:  st.Get,
			Can:  st.Can,
			Sort: signCfg.Sort,
			Type: signCfg.Type,
		})
	}
	if len(msgs) == 0 {
		return nil
	}
	return pb.MarshalSignPush(msgs, 0)
}

// SignGrantedDay 描述本次登录「每日签到」自动发放的一档奖励。
//
// 只用于 12012 的载荷来源与日志归因；状态真相仍在存档（storage.CommitSign）。
type SignGrantedDay struct {
	SignID  int32
	Day     int32
	SignDay string
	Rewards []*pb.Reward
}

// isAutoDailySignGroup 判定某签到组是否属于「每日登录自动签到」形态。
//
// 口径来自 SigninData_Xls 实测（server/data/config/SigninData_Xls.json）：
//
//	id=1 每日签到   Rewards=[1001,28] model=2 Type=1 TimeType=1 getModel=0
//	id=2 7日签到    Rewards=[1040,7]  model=1 Type=1 TimeType=3 getModel=6001
//	id=3 7日签到    Rewards=[1047,7]  model=1 Type=1 TimeType=3 getModel=6002
//
// model=1 的两组带 getModel=6001/6002（月卡商品 id），是「买卡开档」的 7 日卡，
// 其开启条件依赖月卡购买链路（3006 MonthCardPush 至今未建模），不属于每日签到，
// 因此这里只按 model==2（28 档每日签到）判定，绝不把三组一律自动发。
func isAutoDailySignGroup(signCfg *config.SigninConfig) bool {
	return signCfg != nil && signCfg.Model == 2 && signCfg.Type == 1
}

// nextAutoSignDay 返回「已领最大档 + 1」；一轮领满（或档位为空）时返回 0。
//
// 与 UI30DayCell:RefreshCell 的今日判定同口径：客户端用
// `DayID ~= signdata.get[#signdata.get] + 1` 决定哪一格是「今天」，
// 也就是已领档位必须连续、下一档 = 最大已领 + 1。这里不做「补齐空档」，
// 因为存档里本实现只会顺序写记录；若历史档位有洞（例如人为改档），
// 取最大值 + 1 也不会重复发已经领过的档。
func nextAutoSignDay(claimed map[int32]bool, total int32) int32 {
	if total <= 0 {
		return 0
	}
	day := int32(1)
	for d := range claimed {
		if d >= day {
			day = d + 1
		}
	}
	if day > total {
		return 0
	}
	return day
}

// SyncDailySignGrant 在登录时把「每日签到」当天该领的一档直接发放。
//
// 【为什么必须由服务端自动发】
// 客户端**没有**领取入口：12000 的唯一发送函数
// SignDataManager.SendMessageGetShopData(id, day)
// （work/device_lua_all/SignDataManager.lua:1641-1649）在 device_lua_all /
// effective_lua / client_dump 三份 Lua 全库**零调用点**；签到格子的点击回调
// UISignMainCtrl.On30DayCellBtnClick（work/device_lua_all/UISignMainCtrl.lua:605-611）
// 只弹 Utility.RewardTip 物品说明，不发包。⇒ 玩家点不出 12000，
// 服务端再不主动结算，奖励就永远发不出去（2026-11-06 11:38:52 存档实测：
// 该次登录前后 100004 分片除 token 外零变更，无任何签到记录）。
//
// 【档位推进与满轮刷新】按「已领最大档 + 1」顺序推进（与 UI30DayCell:56-73 的
// DayID ~= signdata.get[#signdata.get] + 1 判定一致）。28 日每日签到（model=2,
// Type=1）在领满最后一档的当天保持全满展示（signedToday==true 不提前重置）；
// 跨至下一个 05:00 CST 服务日（!signedToday 且 nextAutoSignDay==0）时，在同一
// 事务内清空本组旧周期记录并自动开启下一周期第 1 档。7 日卡（model=1）与推广
// 7 日签到（SyncPromotionSignGrant）仍为一次性活动，领满即停不重置。
//
// 【一天一档】同组今天已有记录（5 点切日，signClaimDay）就跳过，重复登录不重复发。
//
// 【不扣费】SigninrewardData_Xls 的 CostType=1002/CostCount=10 在客户端
// UISignCtrl/UISignMainCtrl/SignDataManager 里零引用（无任何消耗展示或校验），
// 自动签到不扣钻石：CommitSign 的 CostItemID/CostCount 传 0 即跳过扣减。
func (h *SignHandler) SyncDailySignGrant(uid int32) []SignGrantedDay {
	if h == nil || h.store == nil || h.cfg == nil || uid == 0 {
		return nil
	}
	h.SyncMonthCardDailyGrant(uid)
	today := signClaimDay()
	claimed, signedToday := h.claimedBySign(uid)
	var granted []SignGrantedDay
	for _, signID := range h.cfg.SigninConfigIDs() {
		signCfg, ok := h.cfg.GetSigninConfig(signID)
		if !ok || !isAutoDailySignGroup(signCfg) {
			continue
		}
		if signedToday[signCfg.ID] {
			continue
		}
		ids := h.cfg.SigninRewardIDsForSign(signCfg.ID)
		if len(ids) == 0 {
			continue
		}
		resetGroup := false
		day := nextAutoSignDay(claimed[signCfg.ID], int32(len(ids)))
		if day == 0 {
			day = 1
			resetGroup = true
		}
		row, ok := h.cfg.GetSigninReward(ids[day-1])
		if !ok || row == nil {
			continue
		}
		rewards := signRewards(row)
		if len(rewards) == 0 {
			continue
		}
		res, rec := h.store.CommitSign(uid, storage.SignDebit{
			SignID:     signCfg.ID,
			Day:        day,
			Rewards:    rewards,
			ClaimDay:   today,
			ResetGroup: resetGroup,
		})
		if res != storage.SignCommitOK || rec == nil {
			continue
		}
		granted = append(granted, SignGrantedDay{
			SignID:  signCfg.ID,
			Day:     day,
			SignDay: today,
			Rewards: rewards,
		})
	}
	return granted
}

// BuildSignRewardPushes 构造 12012 Sign_Reward_Push 载荷列表。
//
// 语义（DataManager.lua:3343-3354：ParseFromString -> SetSignData ->
// ActivityManager.SetIsFirst(true) + SetIsSignBool(true)）＝「今天有签到奖励
// 到账」的红点/引导。客户端读 SignS2cData 的只有 GetSignData/GetAllSignData
// 两个 getter（SignDataManager.lua:1553-1580），无任何 UI 消费 rewards 字段，
// 所以这一包的实质作用就是红点 + 首次引导。
//
// 【口径（t22 修订）】改为**只报今天真实发放过的档位**（记录 claimDay == 今天），
// 而不再报「今天还能签」的档位：旧口径会在没有 12000 请求、服务端也没发奖的
// 情况下点亮红点，等于告诉客户端「你领到了」而包里只有配表数字，属于假发放。
func (h *SignHandler) BuildSignRewardPushes(uid int32) [][]byte {
	if h == nil || h.store == nil || h.cfg == nil {
		return nil
	}
	records, _ := h.store.SignRecordSnapshot(uid)
	today := signClaimDay()
	out := make([][]byte, 0, 4)
	for _, rec := range records {
		if rec == nil || signRecordClaimDay(rec) != today {
			continue
		}
		if _, ok := h.cfg.GetSigninConfig(rec.SignID); !ok {
			continue
		}
		ids := h.cfg.SigninRewardIDsForSign(rec.SignID)
		if rec.Day < 1 || int(rec.Day) > len(ids) {
			continue
		}
		row, ok := h.cfg.GetSigninReward(ids[rec.Day-1])
		if !ok || row == nil {
			continue
		}
		rewards := signRewards(row)
		if len(rewards) == 0 {
			continue
		}
		if payload := pb.MarshalSignRewardPush(rec.Day, rec.SignID, rewards); len(payload) > 0 {
			out = append(out, payload)
		}
	}
	return out
}

// BuildSignRewardPushesFor 只为本次登录真实新发放的档位构造 12012 载荷。
//
// 背景：BuildSignRewardPushes 按“今天真实发放过”重放，同一天重复登录仍会
// 返回同一条记录，调用方若直接下发，客户端每次登录都会执行
// DataManager.Sign_S2C -> SetIsSignBool(true) -> 下次进主界面 ActivityManager
// .StartOpen 弹签到窗口（_prefabNameUISign）。精确一次语义要求 12012 只在
// SyncDailySignGrant 本次返回非空时下发；重复登录（granted 为空）只推 12002。
// 12002 保持全量（get/can），面板状态不受影响；本函数 nil/空输入返回 nil。
// promotionTemplateSign 对应客户端 CONST.PROMOTION_TYPE.SIGN（=7，不连续/七日签到）。
//
// 客户端 SignDataManager.lua:88 按 template==SIGN 建七日卡（type==1），
// PromotionInfoManager.lua 用 `v.template == 7` 判七日横幅显隐。服务端侧与之一致。
const promotionTemplateSign = 7

// BuildSignPromotionPush 构建 19003 SignPromotionPush（七日/不连续签到全量状态）。
//
// 【为什么必须有】客户端从不主动请求 19003（DataManager.lua:478 只有回调注册）：
// OnSignPromotionPushCallBack → SetLeftSignDataList → RefreshSignDataList，缺包则
// m_ServerDataList 恒 nil、rewardList[].day 恒 nil，UI7DayCell.RefreshCell 的
// `index <= cellData.day` 比较抛错、中断七日网格刷新 ⇒ 右侧空白并停在 PLEASE WAIT
// （2026-11-06 19:56:09-19:56:11 现场：JumpUI 33 打开 UISignMain 后无任何 19003）。
//
// 【t8 修订 2026-11-09】旧实现 day 恒 0：服务端当时既没有七日签到的领取记录，
// 也没有任何结算，19003 只把「7 格全未领」画出来。用户反馈「七天签到无法签到」
// 正是这一状态 —— 客户端点击只弹物品说明（全库无 12000 发送点），服务端又不推进，
// day 永远是 0。现改为与每日签到同一套「登录自动结算」：SyncPromotionSignGrant
// 每个工作日发一档并落库，本函数按存档回填真实天数。
//
// 【为什么不能靠 12000 领取】12000 的唯一发送函数 SendMessageGetShopData
// （work/device_lua_all/SignDataManager.lua:1641-1649）在 device_lua_all /
// effective_lua / client_dump 三份 Lua 全库零调用点；七日格子点击
// UISignMainCtrl.On7DayCellBtnClick（work/device_lua_all/UISignMainCtrl.lua:576-582）
// 只调 Utility.RewardTip。⇒ 只能由服务端在登录时结算。
//
// 【保 t3 精确一次】signInfos 的 rewards 保持全空 ⇒ 客户端 hasReward=false ⇒
// 不调用 SetIsSignBool(true) ⇒ 不重弹每日签到窗。已领奖励另走 12012 通知。
//
// 无 template==7 活动在窗口内时返回 nil（调用方跳过：左侧本无七日项；空 body
// 会使客户端 ParseFromString(nil) 抛错）。
func (h *SignHandler) BuildSignPromotionPush(uid int32) []byte {
	if h == nil || h.cfg == nil {
		return nil
	}
	claimed, _ := h.claimedBySign(uid)
	var days []pb.SignPromotionDay
	for _, p := range h.cfg.OpenPromotions(time.Now()) {
		if p == nil || p.Open != 1 || p.Template != promotionTemplateSign {
			continue
		}
		days = append(days, pb.SignPromotionDay{PromoID: p.ID, Day: maxClaimedDay(claimed[p.ID])})
	}
	return pb.MarshalSignPromotionPush(days)
}

// promotionSignParams 是 PromotionconfigData_Xls.params 中七日签到（template=7）
// 的有效子集。客户端 SignDataManager.lua:85-180 也按同样字段建卡：
// dayCount 决定格数，rewards["1".."N"].items 决定每格奖励。
type promotionSignParams struct {
	DayCount int32                          `json:"dayCount"`
	Rewards  map[string]promotionSignReward `json:"rewards"`
}

// promotionSignReward 是 params.rewards[day] 的一行（客户端只取 items[1]，
// 服务端按 items 全量发放）。
type promotionSignReward struct {
	Items []promotionSignRewardItem `json:"items"`
}

type promotionSignRewardItem struct {
	Count int32 `json:"count"`
	ID    int32 `json:"id"`
}

// promotionDayRewards 解析某一天的奖励；day 越界/缺行返回 nil（调用方必须跳过，
// 不许发一半）。
func (p promotionSignParams) promotionDayRewards(day int32) []*pb.Reward {
	if day < 1 {
		return nil
	}
	row, ok := p.Rewards[strconv.Itoa(int(day))]
	if !ok {
		return nil
	}
	out := make([]*pb.Reward, 0, len(row.Items))
	for _, it := range row.Items {
		if it.ID == 0 || it.Count <= 0 {
			continue
		}
		out = append(out, &pb.Reward{DefId: proto32(it.ID), Count: proto32(it.Count), Type: proto32(2)})
	}
	return out
}

// parsePromotionSignParams 解析并校验活动 params；缺 dayCount 时用 rewards 条目数
// 兜底（两份都为空则视为不是七日签到行）。
func parsePromotionSignParams(raw json.RawMessage) (promotionSignParams, bool) {
	var p promotionSignParams
	if len(raw) == 0 {
		return p, false
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return p, false
	}
	if p.DayCount <= 0 {
		p.DayCount = int32(len(p.Rewards))
	}
	if p.DayCount <= 0 || len(p.Rewards) == 0 {
		return p, false
	}
	return p, true
}

// maxClaimedDay 返回已领档位的最大值（无记录为 0）。
func maxClaimedDay(claimed map[int32]bool) int32 {
	var max int32
	for d := range claimed {
		if d > max {
			max = d
		}
	}
	return max
}

// SyncPromotionSignGrant 在登录时结算「七日签到」（promotion template=7）。
//
// 【规则（配表 + 客户端双证）】
//   - 活动行：PromotionconfigData_Xls id=7「开服签到」template=7 open=1，
//     时间窗 0..1939564800（≈2031 年，长期开放），params.dayCount=7，
//     rewards.1..7 为每档奖励。
//   - 客户端 SignDataManager.lua:85-180 按 params 建 7 张卡，day 来自 19003；
//     UI7DayCell.RefreshCell 用 `index <= cellData.day` 画已签遮罩。
//   - 客户端没有任何领取请求（见 BuildSignPromotionPush 注释），因此「一天一档」
//     只能由服务端在登录时推进：今天未签则发「已领最大档 + 1」，发奖与记账走
//     storage.CommitSign 同一事务（幂等、防重、落盘）。
//
// 【不伪造】奖励全部取自配表 params.rewards，day 上限为 params.dayCount；
// 同一工作日（5 点切日 signClaimDay）只发一档，领满即停，不重置、不补发。
func (h *SignHandler) SyncPromotionSignGrant(uid int32) []SignGrantedDay {
	if h == nil || h.store == nil || h.cfg == nil || uid == 0 {
		return nil
	}
	today := signClaimDay()
	claimed, signedToday := h.claimedBySign(uid)
	var granted []SignGrantedDay
	for _, p := range h.cfg.OpenPromotions(time.Now()) {
		if p == nil || p.Open != 1 || p.Template != promotionTemplateSign {
			continue
		}
		if signedToday[p.ID] {
			continue
		}
		params, ok := parsePromotionSignParams(p.Params)
		if !ok {
			continue
		}
		day := nextAutoSignDay(claimed[p.ID], params.DayCount)
		if day == 0 {
			continue
		}
		rewards := params.promotionDayRewards(day)
		if len(rewards) == 0 {
			continue
		}
		res, rec := h.store.CommitSign(uid, storage.SignDebit{
			SignID:   p.ID,
			Day:      day,
			Rewards:  rewards,
			ClaimDay: today,
		})
		if res != storage.SignCommitOK || rec == nil {
			continue
		}
		granted = append(granted, SignGrantedDay{
			SignID:  p.ID,
			Day:     day,
			SignDay: today,
			Rewards: rewards,
		})
	}
	return granted
}

// isSignOrPromotionSignID 判断 12012 里的 id 属于「签到组」还是「七日签到活动」。
//
// 每日签到用 SigninData 主键（1..3），七日签到用 promotion id（本表为 7），
// 两者共用 Sign_Reward_Push.id 一个字段；客户端只把它当 SignS2cData 的 key
// （SignDataManager.SetSignData → GetSignData），不参与配表解析，故可共存。
func (h *SignHandler) isSignOrPromotionSignID(id int32) bool {
	if h == nil || h.cfg == nil || id == 0 {
		return false
	}
	if _, ok := h.cfg.GetSigninConfig(id); ok {
		return true
	}
	p, ok := h.cfg.GetPromotion(id)
	return ok && p != nil && p.Open == 1 && p.Template == promotionTemplateSign
}

func (h *SignHandler) BuildSignRewardPushesFor(granted []SignGrantedDay) [][]byte {
	if h == nil || h.store == nil || h.cfg == nil || len(granted) == 0 {
		return nil
	}
	out := make([][]byte, 0, len(granted))
	for _, g := range granted {
		if g.SignID == 0 || g.Day == 0 || len(g.Rewards) == 0 {
			continue
		}
		if !h.isSignOrPromotionSignID(g.SignID) {
			continue
		}
		if payload := pb.MarshalSignRewardPush(g.Day, g.SignID, g.Rewards); len(payload) > 0 {
			out = append(out, payload)
		}
	}
	return out
}

// SyncMonthCardDailyGrant delivers pending daily rewards for active MonthCards once per 5 AM reset day on login.
func (h *SignHandler) SyncMonthCardDailyGrant(uid int32) int {
	if h == nil || h.store == nil || uid <= 0 {
		return 0
	}
	cards := h.store.MonthCards(uid)
	if len(cards) == 0 {
		return 0
	}
	today := signClaimDay()
	now := time.Now()
	claimed := 0
	for _, rec := range cards {
		if rec == nil || rec.MonthCardID <= 0 || rec.Day <= 0 || rec.LastClaimDay == today {
			continue
		}
		var mc *config.MonthCardDataEntry
		var ok bool
		if h.cfg != nil {
			mc, ok = h.cfg.GetMonthCard(rec.MonthCardID)
		}
		if !ok || mc == nil {
			mc, ok = config.GetMonthCardData(rec.MonthCardID)
		}
		if !ok || mc == nil || len(mc.DailyReward) == 0 {
			continue
		}
		dailyRw := make([]*pb.Reward, 0, len(mc.DailyReward))
		for _, rw := range mc.DailyReward {
			if rw.ItemID <= 0 || rw.RewardNum <= 0 {
				continue
			}
			typ := int32(2)
			qual := int32(1)
			if h.cfg != nil {
				if show, hasShow := h.cfg.GetItemShow(rw.ItemID); hasShow && show != nil {
					if show.Type > 0 {
						typ = show.Type
					}
					if show.Quality > 0 {
						qual = show.Quality
					}
				}
			}
			dailyRw = append(dailyRw, &pb.Reward{
				DefId:   proto32(rw.ItemID),
				Count:   proto32(rw.RewardNum),
				Type:    proto32(typ),
				Quality: proto32(qual),
			})
		}
		if len(dailyRw) == 0 {
			continue
		}
		if _, _, ok := h.store.ClaimDailyMonthCard(uid, h.cfg, mc.ID, today, now, dailyRw); ok {
			claimed++
		}
	}
	return claimed
}
