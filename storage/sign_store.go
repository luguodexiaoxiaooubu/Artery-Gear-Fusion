package storage

// ============================================================================
// 签到存档域（CmdID 12000 Sign 专用）
//
// 客户端口径（已精读，逐行确证）：
//   - 发送：SignDataManager.SendMessageGetShopData(id, day)
//     （work/device_lua_all/SignDataManager.lua:1641-1649）→
//     RequestCenter.WriteBuffer(CmdDefine_pb.Sign, msg, true)；
//     RequestCenter.SendMsg_Sign(id, day)（client_dump/lua/Logic/RequestCenter.lua:1301-1307）
//     同构。全库无 UI 调用点，day 语义只能由协议 + 配表推出。
//   - 回包：DataManager.Sign_S2CCallback（work/device_lua_all/DataManager.lua:3349-3362）
//     只在 errorCode == Success 时 ActivityManager.SetIsSignBool(false)，
//     **不读 day/id**；展示数据来自 12002 SignPush（SignDataManager.SetData
//     按 message[i].id 覆盖）与 12012 SignRewardPush。
//   - 配表：ActivityManager.UpdateConfig（work/device_lua_all/ActivityManager.lua:421-501）
//     用 SigninData_Xls[id].model 分 SEVEN(1) / THIRTY(2) 两页签；
//     SigninrewardData_Xls 的 sign_id 把奖励行归到对应 SigninData.id。
//
// 设计约束：
//   1. 必须持久化。12000 成功后客户端只关掉签到弹窗，重登时「已签到哪几档」
//      完全依赖服务端，若只放内存则每次重启都能重复领奖；
//   2. 键用 uid -> (signID*100+day)，与其它域一致的嵌套 map 形态，
//      可直接复用 sqlite.go 的 putIntMap/getIntMap 泛型 helper；
//   3. 全部读写走 Store.mu，且只在成功路径调用 saveLocked()。
// ============================================================================

import (
	"sort"
	"strconv"

	"server/config"
	"server/model"
	"server/pb"
)

// signRecordKey 把 (signID, day) 压成单 int32 键。
//
// signID 目前是 1..3（SigninData_Xls 全表 3 行），day 最大 28
// （SigninrewardData_Xls 里 sign_id=1 的 28 档），*100 不会撞键。
func signRecordKey(signID, day int32) int32 {
	return signID*100 + day
}

// currencyBalanceLocked / deductCurrencyLocked 已统一收口至 currency.go。

// SignRecordSnapshot 返回该玩家的全部签到记录（值拷贝，按 signID/day 升序）。
//
// 第二个返回值表示该玩家是否有任何签到记录；12002 SignPush 与 12012
// SignRewardPush 在无记录时应下发「全部未签」的初始态而非省略字段。
func (s *Store) SignRecordSnapshot(uid int32) ([]*model.PlayerSignRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.playerSigns[uid]
	if len(bucket) == 0 {
		return nil, false
	}
	keys := make([]int32, 0, len(bucket))
	for k := range bucket {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	out := make([]*model.PlayerSignRecord, 0, len(keys))
	for _, k := range keys {
		rec := bucket[k]
		if rec == nil {
			continue
		}
		cp := *rec
		out = append(out, &cp)
	}
	return out, true
}

// SignRecord 查某档签到是否已领（返回值拷贝）。
func (s *Store) SignRecord(uid, signID, day int32) (*model.PlayerSignRecord, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.playerSigns[uid]
	if bucket == nil {
		return nil, false
	}
	rec, ok := bucket[signRecordKey(signID, day)]
	if !ok || rec == nil {
		return nil, false
	}
	cp := *rec
	return &cp, true
}

// SignDebit 是一次「扣消耗 + 记签到」的原子提交参数。
//
// CostItemID/CostCount 来自 SigninrewardData_Xls 的 CostType/CostCount
// （配表实测 42 行全为 1002 钻石 x10，但保持通用以免配表日后变更）。
type SignDebit struct {
	CostItemID int32
	CostCount  int32
	SignID     int32
	Day        int32
	// Rewards 是该档要发的奖励（由 handler 从 SigninrewardData 解析后传入）。
	//
	// 【为什么奖励要进提交参数】t29 修的是「扣了钻石但奖励没发」这个半途状态：
	// 旧实现 CommitSign 自己 saveLocked 一次，handler 再调 GrantRewards 发奖
	// 又 saveLocked 一次，两次落盘之间存在崩溃/写盘失败的窗口 —— 扣费已生效
	// 而奖励只在内存里，重启后玩家既丢了钻石又没拿到奖励。
	// 现在发奖在同一把写锁、同一次 saveLocked 里完成，状态只可能「都没发生」
	// 或「全都发生」。
	Rewards []*pb.Reward
	// ClaimDay 非空时把该签到组的「工作日」写进存档（12002 SignPush 展示用）。
	ClaimDay string
	// ClaimTimeMS 非 0 时显式指定落库毫秒时间戳（用于测试跨日界场景，避免改写全局时钟）；
	// 0 表示默认取 config.NowCST().UnixMilli()。
	ClaimTimeMS int64
	// ResetGroup 为 true 时，在同一把写锁与同一次落盘事务内先清空该玩家
	// 该 SignID 下的全部历史档位记录，再写入新周期的 Day 并发奖。
	// 仅用于 28 日每日签到领满一轮后跨日刷新下一周期，不触碰其它 SignID。
	ResetGroup bool
}

// SignCommitResult 是 CommitSign 的结果。
type SignCommitResult int

const (
	// SignCommitOK 成功：消耗已扣、记录已写、已请求落盘。
	SignCommitOK SignCommitResult = iota
	// SignCommitAlready 该档已签到（对应错误码 ErrorEnum_AlreadySign=15012）。
	SignCommitAlready
	// SignCommitNoCost 消耗不足（对应错误码 ErrorEnum_InsufficientToConsume=1008）。
	SignCommitNoCost
)

// CommitSign 原子地「校验重复 → 扣消耗 → 写记录 → 一次 flush」。
//
// 语义对齐 CommitIntensify（storage/equip_store.go:397）：任一前置条件不满足
// 就零改动返回失败原因，不会出现「扣了消耗但没记签到」的半途状态。
func (s *Store) CommitSign(uid int32, d SignDebit) (SignCommitResult, *model.PlayerSignRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()

	bucket := s.playerSigns[uid]
	if bucket != nil && !d.ResetGroup {
		if _, dup := bucket[signRecordKey(d.SignID, d.Day)]; dup {
			return SignCommitAlready, nil
		}
	}
	// 先复核后扣减：deductCurrencyLocked 本身也是「不足即零改动」，
	// 但显式复核让「免费档（CostCount<=0）」与「余额不足」两条分支清晰可测。
	if d.CostCount > 0 && d.CostItemID != 0 {
		if s.currencyBalanceLocked(uid, d.CostItemID) < d.CostCount {
			return SignCommitNoCost, nil
		}
		if !s.deductCurrencyLocked(uid, d.CostItemID, d.CostCount) {
			return SignCommitNoCost, nil
		}
	}
	if bucket == nil {
		bucket = make(map[int32]*model.PlayerSignRecord)
		s.playerSigns[uid] = bucket
	}
	if d.ResetGroup {
		for k, existing := range bucket {
			if existing != nil && existing.SignID == d.SignID {
				delete(bucket, k)
			}
		}
	}
	// Time 必须是**真实墙钟毫秒**，与 handler 的 signClaimDay/signRecordClaimDay
	// 共用 config.NowCST() 的 05:00 CST 日界。（20261202 B6A #28 BLOCKER-2）
	//
	// 旧实现写 pb.NextSyncUpdateTimeMS()：那是进程级「保证严格递增」的 wire 合成
	// 计数器（lastSyncUpdateMS+1），不是时钟。长期/高吞吐运行会越漂越超前
	// （tester 全量 ./tests 跑到 03:25 CST 时已漂到 05:07:31，跨过 05:00 日界），
	// 导致签到记录被算成「明天」，同日幂等失效并可能重复发奖；生产高吞吐同样中招。
	// PlayerSignRecord.Time 只用于签到时间展示与 signRecordClaimDay 的日界还原，
	// 不进 10011 updateTime 严格递增链，毫秒字符串格式与存量存档完全兼容。
	claimMS := d.ClaimTimeMS
	if claimMS <= 0 {
		claimMS = config.NowCST().UnixMilli()
	}
	rec := &model.PlayerSignRecord{
		SignID: d.SignID,
		Day:    d.Day,
		Time:   strconv.FormatInt(claimMS, 10),
	}
	bucket[signRecordKey(d.SignID, d.Day)] = rec
	// 发奖与记账同一次落盘（见 SignDebit.Rewards 注释）。guardOneRewardLocked
	// 内部不会 saveLocked，因此这里仍然是「一次写盘、全成功或全不变」。
	for _, r := range d.Rewards {
		if r == nil {
			continue
		}
		s.grantOneRewardLocked(uid, r.GetDefId(), r.GetCount())
	}
	s.savePlayerLocked(uid)
	cp := *rec
	return SignCommitOK, &cp
}
