package handler

// ============================================================================
// 12005 GetActivityTaskReward —— 活动任务领奖（真实发奖 + 增量同步）
//
// 客户端真源（铁律 4 完整精读）：
//   发送 work/effective_lua/CmdDefine_pb_40e610.lua:974-988
//     msg.timeEventId = LTActivityDataManager.GetCurPageID() or GetMainId()
//     msg.taskId      = 勾选/点击的 state==1 任务 id 列表
//   回包 work/effective_lua/DataManager.lua:3841-3853 OnGetActivityTaskRewardCallBack
//     errorCode == Success 且 msg.newTask ~= nil 时只调 SetNewActivityTask(msg.newTask)，
//     task 与 rewards 客户端都不读 —— **奖励必须靠 10011 增量真正下发**，
//     否则面板上货币/道具不刷新（这正是「活动奖励未正常下发」的观感来源之一）。
//   work/effective_lua/LTActivityDataManager.lua:576-590
//     SetNewActivityTask 逐条 NewMissionData 存进 m_NextTaskData，
//     loadNextTask 再把它们 table.insert 进当前活动任务列表的对应 taskType 分页。
//     实测 EventtaskData_Xls 全表 1043 行 nextTask **恒为 0**，故 newTask 为空是常态；
//     但只要有 nextTask 就必须填，否则客户端看不到后续链节点。
//
// 线格式 client_dump/protos/Activity.proto:186-196：
//   GetActivityTaskReward     { timeEventId = 1 required int32; taskId = 2 repeated int32 }
//   GetActivityTaskReward_S2C { errorCode = 1 required int32; task = 2 repeated TASKINFO;
//                               newTask = 3 repeated TASKINFO; rewards = 4 repeated REWARD }
// ============================================================================

import (
	"log"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

// HandleGetActivityTaskReward 处理 12005：领取活动任务奖励。
//
// 返回 (回包, 增量同步载荷)。增量载荷覆盖本次真实入包的所有货币/道具变化；
// 网络层在写完回包后立即推送 10011（TCP）或把增量夹进 trailingPushes（HTTP）。
//
// 失败口径：
//   - req 为 nil / timeEventId == 0 / taskId 为空 → Err_ParamError
//   - TimeeventData_Xls 无该 timeEventId，或其 taskGroup 为空 → ErrorEnum_NotUpToCondition
//     （与 12003 HandleGetActivity 失败分支同口径）
//   - 全部 taskId 都被拒（不存在 / 不属于该活动 / 状态不可领）→ ErrorEnum_NotUpToCondition，
//     但**仍然下发** task（供客户端把已过期的按钮刷成过期态）。
func (h *ActivityHandler) HandleGetActivityTaskReward(uid int32, req *pb.GetActivityTaskRewardReq) (*pb.GetActivityTaskRewardRsp, *HandlerSync) {
	if req == nil || req.TimeEventID == 0 || len(req.TaskID) == 0 {
		return &pb.GetActivityTaskRewardRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}
	event, ok := h.cfg.GetActivityEvent(req.TimeEventID)
	if !ok || event == nil || event.TaskGroup == 0 {
		return &pb.GetActivityTaskRewardRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition)}, nil
	}
	isOpen := h.cfg.ActivityOpenAt(req.TimeEventID, time.Now().Unix())
	if isOpen {
		// 先按计数器重算一遍再领：客户端点亮「领取」用的 state 是 12003 下发的快照，
		// 而计数器可能在两次下发之间前进（例如刚打完一场战斗又切回活动页）。
		// 这里不重算就会把「本该可领」判成不可领 —— 正是 8002 那次事故的同型错误。
		h.store.RecomputeActivityTasks(uid, event.TaskGroup)
	} else {
		// 活动已关闭（PVE-9 + GM 闭活契约）：禁止重算/推进未完成任务，
		// 仅放行关闭前已处于可领态（State==TaskStateCanGet）的任务；其余一律拒回 NotOpenTime(4026)。
		group, gok := h.cfg.GetEventTaskGroup(event.TaskGroup)
		if !gok || group == nil {
			return &pb.GetActivityTaskRewardRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}, nil
		}
		inGroup := make(map[int32]bool, len(group.ContainTask))
		for _, id := range group.ContainTask {
			inGroup[id] = true
		}
		hasPreCompleted := false
		for _, tid := range req.TaskID {
			if !inGroup[tid] {
				continue
			}
			if p, has := h.store.ActivityTaskProgress(uid, tid); has && p != nil && p.State == model.TaskStateCanGet {
				hasPreCompleted = true
				break
			}
		}
		if !hasPreCompleted {
			return &pb.GetActivityTaskRewardRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}, nil
		}
	}

	// 增量快照必须在**领奖之前**采集：之后的一切改动都会被 diff 捕获。
	before := takeSyncSnapshot(h.store, uid)
	res, found := h.store.ClaimActivityTasks(uid, event.TaskGroup, req.TaskID)
	if !found || res == nil {
		if !isOpen {
			return &pb.GetActivityTaskRewardRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}, nil
		}
		return &pb.GetActivityTaskRewardRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition)}, nil
	}

	var newTasks []*pb.ActivityTaskInfo
	if isOpen {
		newTasks = h.newTaskInfos(uid, event.TaskGroup, res.Claimed)
	}
	rsp := &pb.GetActivityTaskRewardRsp{
		Task:    activityTaskInfos(h.cfg, res.Tasks),
		NewTask: newTasks,
		Rewards: res.Rewards,
	}
	if len(res.Claimed) == 0 {
		if !isOpen {
			rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)
		} else {
			rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition)
		}
	} else {
		rsp.ErrorCode = int32(pb.Err_Success)
	}

	log.Printf("[ACT] uid=%d 12005 领奖 timeEventId=%d 请求=%v 成功=%v 拒绝=%v 奖励=%d 项",
		uid, req.TimeEventID, req.TaskID, res.Claimed, res.Rejected, len(res.Rewards))
	return rsp, before.diff(h.store, uid)
}

// activityTaskInfos 把存档进度转成下发的 TASKINFO 列表（字段全集，含 Max 兜底）。
//
// 与 12003 buildTasks 的区别：这里只回已物化的槽（不动存档），且 Max 以存档为准 ——
// 领奖回包是「事实回执」，不该再按配表改写客户端的进度条分母。
func activityTaskInfos(cfg *config.ConfigManager, tasks []*model.PlayerTaskProgress) []*pb.ActivityTaskInfo {
	out := make([]*pb.ActivityTaskInfo, 0, len(tasks))
	for _, t := range tasks {
		if t == nil {
			continue
		}
		info := &pb.ActivityTaskInfo{
			TaskID:      t.TaskID,
			CurSchedule: t.Cur,
			MaxSchedule: t.Max,
			State:       t.State,
			Time:        int32(0),
			Type:        t.Type,
		}
		if taskCfg, ok := cfg.GetEventTask(t.TaskID); ok && taskCfg != nil {
			// Msg.proto 的 TASKINFO.time 是 int32，配表 Time 也是 int32（小时数），
			// 而存档里的 PlayerTaskProgress.Time 是毫秒时间戳字符串（分页排序用）。
			info.Time = taskCfg.Time
			info.Type = taskCfg.TaskType
			if info.MaxSchedule <= 0 {
				info.MaxSchedule = maxScheduleOf(taskCfg)
			}
		}
		out = append(out, info)
	}
	return out
}

// newTaskInfos 挑出本次领奖后应当追加到列表里的后续链节点（newTask）。
//
// 实测 EventtaskData_Xls 全表 1043 行 nextTask **恒为 0**，因此常态返回 nil；
// 实现仍按「领到的任务 → 配表 nextTask → 若尚未物化则建槽并下发」的真实链路走，
// 一旦策划配了链式活动任务就能直接用（客户端 SetNewActivityTask 会接住）。
func (h *ActivityHandler) newTaskInfos(uid int32, groupID int32, claimed []int32) []*pb.ActivityTaskInfo {
	if len(claimed) == 0 {
		return nil
	}
	// 先让该活动组按计数器重算一次，链节点才会被物化出来；
	// 重算放在循环外，避免逐条重复落盘。
	h.store.RecomputeActivityTasks(uid, groupID)
	out := make([]*pb.ActivityTaskInfo, 0, len(claimed))
	for _, taskID := range claimed {
		taskCfg, ok := h.cfg.GetEventTask(taskID)
		if !ok || taskCfg == nil || taskCfg.NextTask == 0 {
			continue
		}
		next, has := h.cfg.GetEventTask(taskCfg.NextTask)
		if !has || next == nil {
			continue
		}
		p, exists := h.store.ActivityTaskProgress(uid, next.ID)
		if !exists || p == nil {
			continue
		}
		out = append(out, &pb.ActivityTaskInfo{
			TaskID:      p.TaskID,
			CurSchedule: p.Cur,
			MaxSchedule: p.Max,
			State:       p.State,
			Time:        next.Time,
			Type:        next.TaskType,
		})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
