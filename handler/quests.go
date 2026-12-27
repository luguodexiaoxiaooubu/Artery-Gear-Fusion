package handler

// ============================================================================
// t49 —— 新手历练（规划训练 10028/10029/10030）的**领取校验层**。
//
// 【为什么需要这一层】
//   t49 的缺陷是「已领奖但缺 claim 反馈 / 累计条目」。核查后发现真正的服务端缺陷
//   比描述的更严重：10030 与 10029 在修复前**完全没有「是否达成」校验**，
//   任何玩家可以在任意时刻领取任意一条历练任务的奖励、以及任意一档累计奖励。
//
//   - 10030 原路径 handler/profile.go:194 → storage/profile_family.go:469
//     ClaimExpTask 只做两件事：任务 id 在 ExperiencetaskRewards 表里、且未领过。
//     它**不看进度**。于是 74 条任务里哪怕 state=0（未完成）也能直接领奖，
//     每条固定产出 2 点训练点数（1023），可被用来刷满累计条目。
//   - 10029 原路径 handler/profile.go:209 → storage/profile_family.go:506
//     ClaimExpScore 只校验「表存在」和「未领过」，**既不校验 1023 余额是否达标**，
//     也把请求里的 score 当成下限重新推导档位（最高可用档），于是：
//       * 0 点训练点数也能领最高档（150 分档）奖励；
//       * 客户端点第 1 档（score=20），服务端按「score>=20 的最高档」发放，
//         余额 150 时会发第 6 档，且回包 echo 的 score 变成 150 ——
//         客户端 UIExperienceCtrl.lua:458 `SetExperienceRewardGet(_msg.score)`
//         于是把**第 6 档**标记为已领，第 1 档仍是未领，累计条目与实物奖励错位。
//
// 【客户端契约（逐条实证，不改）】
//   - 10030 回包 PveAndTask.proto:297-301 ExperienceTaskGetReward_S2C
//       { errorCode=1 required, taskId=2 repeated int32, rewards=3 repeated REWARD }
//     DataManager.lua:3499-3510 OnExperienceTaskGetRewardCallBack：
//       仅当 errorCode==Success 才 `ExperienceDataManager.ReceiveTask(msg.taskId)`
//       把本地该任务置 state=2；否则 NetWorkManager.ErrorMessageHandler 弹错误。
//   - 10029 回包 PveAndTask.proto:288-292 ExperienceGetReward_S2C
//       { errorCode=1 required, id=2 optional, score=3 optional }
//     UIExperienceCtrl.lua:454-477 RefreshExperienceReward：
//       成功时 `SetExperienceRewardGet(_msg.score)`（ExperienceDataManager.lua:91-99
//       按 score **精确匹配**改 get 标记）并 `GetExperienceReward(_msg.score)` 取奖励播放。
//       ⇒ score 必须是**被领取的那一档的原值**，不能是重算出来的别的档。
//   - state 取值域 work/effective_lua/mt.lua:881-887
//       0 未完成 / 1 完成(可领) / 2 已领取 / 3 超时 / 4 锁定。
//     对应 model.TaskStateDoing / CanGet / Claimed / Expired。
//
// 【设计原则：与 10028 用同一份状态机】
//   本层不另写一套进度判定，而是直接复用 ExperienceHandler.buildTaskInfo ——
//   也就是说「10030 认为可领」与「10028 下发给客户端的 state==1」是**同一个函数**
//   算出来的。这样不存在「面板显示可领但领不到」或反过来的双源漂移。
// ============================================================================

import (
	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// trainingPointItem 训练点数（客户端 CoinDataManager.GetCoin(1023)）。
//
// 配表真源：ExperiencetaskData_Xls 全 74 行 rewards 都含 1023（72 行 ×2、2 行 ×3）；
// ExperienceData_Xls[1].parameter = {20,50,70,100,130,150} 是累计奖励的 6 档阈值。
const trainingPointItem int32 = 1023

// trainingClaimGate 返回 ids 中**当前不可领取**的任务 id（未达成 / 未解锁 / 已领 / 配表缺行）。
//
// 返回值语义：空 = 全部可领；非空 = 这批请求不可整批放行。
//
// 【为什么不逐条跳过而是整批拒绝】
//
//	10030 的 rewards 是**平铺列表**（proto 里没有「哪条奖励属于哪个 taskId」），
//	一旦部分放行，客户端拿到 rewards 却只把部分 taskId 置 state=2
//	（ReceiveTask 按 msg.taskId 逐条打标），奖励与任务将无法对应。
//	而 storage.ClaimExpTask 本身就是「任一条不合法则整批失败」的原子语义
//	（profile_family.go:479-487），本层保持同一语义。
func trainingClaimGate(st *storage.Store, cfg *config.ConfigManager, uid int32, ids []int32) []int32 {
	if st == nil || cfg == nil || len(ids) == 0 {
		return append([]int32(nil), ids...)
	}
	claimed, _, ok := st.ExpStateSnapshot(uid)
	if !ok {
		// 存档里没有该玩家：一律拒绝（不能凭空发奖）。
		return append([]int32(nil), ids...)
	}
	// 复用 10028 的同一套装配：buildTaskInfo 内部走 trainingProgress，
	// 因此「可领」判定与客户端在面板上看到的 state==1 完全同源。
	h := &ExperienceHandler{store: st, cfg: cfg}
	// Gate against the same stage locks as 10028, before granting the batch.
	// Opening a stage in this claim does not authorize its tasks in the same batch.
	available := make(map[int32]bool)
	for _, expID := range cfg.ExperienceConfigIDs() {
		for stage, tasks := range cfg.ExperienceStageTaskIDs(expID) {
			if h.stageUnlocked(expID, stage, claimed) {
				for _, tid := range tasks {
					available[tid] = true
				}
			}
		}
	}
	view := trainingView{h: h, uid: uid}
	var bad []int32
	for _, id := range ids {
		if id <= 0 {
			bad = append(bad, id)
			continue
		}
		if claimed != nil && claimed[id] {
			// Already claimed: let ClaimExpTask return Duplicate->Locked (pre-t49 repeat semantic).
			// The gate only judges completion for unclaimed tasks; claimed tasks are not "not up to condition".
			continue
		}
		info := view.taskInfo(id, claimed)
		if !available[id] || info == nil || info.State != int32(model.TaskStateCanGet) {
			bad = append(bad, id)
		}
	}
	return bad
}

// trainingMilestoneScore 校验 10029 请求的 score 是否为**某一档的真实阈值**，
// 并返回「按当前训练点数余额能否领取」的结论。
//
// 返回 (canonicalScore, code)：
//
//	code == pb.Err_Success 时 canonicalScore 即该档阈值，调用方原样回包；
//	code != Success 时调用方直接下发该错误码，不发放任何奖励。
//
// 【为什么必须在 handler 层校验，而不是改 storage】
//
//	storage.ClaimExpScore 把 score 当**下限**推导最高可用档（profile_family.go:511-516），
//	这个行为与客户端「点哪档领哪档」的语义不符。但 storage 层被多个任务共用，
//	直接改它会影响别人的验收口径。本层用「只放行精确阈值」把它夹住：
//	score 若恰好等于某档阈值，storage 的「最高可用档」推导必然落回同一档
//	（阈值严格升序且互异，见 ExperienceTable），结果与客户端预期一致。
func trainingMilestoneScore(st *storage.Store, cfg *config.ConfigManager, uid, expID, score int32) (int32, int32) {
	if cfg == nil || st == nil {
		return 0, int32(pb.Err_ParamError)
	}
	row, ok := cfg.GetExperienceConfig(expID)
	if !ok || row == nil || len(row.Parameter) == 0 {
		return 0, int32(pb.Err_ParamError)
	}
	// 1) score 必须精确等于某一档阈值。
	matched := false
	for _, th := range row.Parameter {
		if th == score && th > 0 {
			matched = true
			break
		}
	}
	if !matched {
		return 0, int32(pb.Err_ParamError)
	}
	// 2) 训练点数余额必须真的达到该档。
	//    客户端 UIExperienceCtrl.lua:401 `if curPT >= _score and not get` 是同一门槛，
	//    但客户端校验可被绕过，服务端必须独立判定。
	if st.CurrencyBalance(uid, trainingPointItem) < score {
		return score, int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition)
	}
	return score, int32(pb.Err_Success)
}
