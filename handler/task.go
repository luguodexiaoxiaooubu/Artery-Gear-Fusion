package handler

// ============================================================================
// CmdID 8001 TaskList / 8002 GetTaskReward / 8003 TaskListPush —— 任务族。
//
// 【契约来源】
//   client_dump/protos/PveAndTask.proto:171-196
//     TaskList_S2C        { errorCode=1, tasks=2 repeated TASKINFO, renown=3 repeated RENOWN }
//     TaskList_S2C_Push   { tasks=1 repeated TASKINFO, renown=2 repeated RENOWN }
//     GetTaskReward       { taskId=1 repeated int32 }
//     GetTaskReward_S2C   { errorCode=1, task=2 repeated TASKINFO, rewards=3 repeated REWARD, renown=4 repeated RENOWN }
//   client_dump/protos/Msg.proto:762-770 TASKINFO
//     { taskId=1, curSchedule=2, maxSchedule=3, state=4, time=5, type=6, openTime=7 }
//   客户端 RENOWN（PveAndTask.proto:4-9）{ renownId=1, num=2, level=3, id=4 }
//
// 【为什么整包要手写 marshal】
//   服务端生成物 pb.TaskInfo（PveAndTask.pb.go:1960）是**旧版不兼容**结构：
//   field5 是 repeated REWARD、field6 是 required string TaskOrder。客户端按
//   varint 解 5/6 号会得到垃圾（time 变成 TaskOrder 首字节、type 变成子消息长度），
//   任务页签的倒计时与页签过滤全部错位。详见 server/pb/task_wire_manual.go 头注释。
//
// 【客户端消费口径（决定下发改什么）】
//   1. DataManager.OnTaskListPush（client_dump/lua/Data/DataManager.lua:1069-1080）
//      → MissionDataManager.UpdateMissionData(msg.tasks)
//        + PrestigeDataManager.UpdateData(msg.renown)
//        + BackActivityDataManager.UpdateMissionData(msg.tasks)。
//      ⇒ tasks 与 renown **缺一不可**：renown 空会让 5 个页签的声望条全空。
//   2. MissionData:InitData（MissionData.lua:11-25）读
//      taskId/curSchedule/maxSchedule/time/state/type，再用 TaskData_Xls 查表
//      （查不到只 logError 不崩，但该条不会进 m_MissionTable）。
//   3. MissionDataManager.UpdateData（:31-46）对 curSchedule < maxSchedule 且
//      state == FINISHED(1) 的条目报「任务 X 状态错误」⇒ 未满进度绝不能发 state=1。
//   4. MissionDataManager.GetMissionByType（:193-215）按 data.xls.type 过滤，
//      且 state==ACQUIRED(2) 且 xls.nextTask>0 时跳过（链式任务已领自动隐藏）。
//      ⇒ 服务端必须把「链头」物化进存档，否则新号任务页签恒空。
//   5. 页签顺序取 SystemconfigData_Xls[99900116].data2（实测 [3,2,4,1]），
//      对应 CONST.MISSION_TYPE：Train=1 / Main=2 / Day=3 / CopyMain=4。
//      服务端按同一顺序下发，客户端仍会自行排序（Utility.SortTask）。
//
// 【Delta Sync】
//   8002 的货币/道具增量由 http_gateway 的 snapshotPlayerDelta +
//   appendPlayerDelta 自动夹层（见 server/network/http_gateway.go:1390-1403），
//   本文件不重复实现；声望进的是声望域（renown 字段随回包下发）。
// ============================================================================

import (
	"log"
	"sort"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// TaskHandler 承载任务族协议（8001 / 8002 / 8003）。
type TaskHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewTaskHandler 构造任务处理器。
func NewTaskHandler(s *storage.Store, cfg *config.ConfigManager) *TaskHandler {
	return &TaskHandler{store: s, cfg: cfg}
}

// taskTabOrder 是任务页签的服务端下发顺序（配表 99900116.data2）。
//
// 缺配表时退回客户端常量顺序（Train=1 / Main=2 / Day=3 / CopyMain=4），
// 保证「即使表被裁掉也不会整页不显示」。
const sysCfgTaskTabOrder int32 = 99900116

// taskTabTypeOrder 返回页签对应的 MISSION_TYPE 序列。
func (h *TaskHandler) taskTabTypeOrder() []int32 {
	if h.cfg != nil {
		if sc, ok := h.cfg.GetSystemConfig(sysCfgTaskTabOrder); ok && sc != nil {
			if list := sc.Data2Ints(); len(list) > 0 {
				return list
			}
		}
	}
	return []int32{3, 2, 4, 1}
}

// taskMaxSchedule 取任务目标次数（TaskData.parameter 末位）。
//
// 【为什么用末位而不是首位】
//   - 首位是 ensureTaskLocked（storage/p0_store.go:236）的兼容口径（历史遗留），
//     多数行为 1，仅用于「有没有进度槽」；
//   - 客户端 MissionData 的进度条是 curSchedule/maxSchedule，真源是
//     TaskData.parameter 的**目标值**（末位）：519 行末位无一为 0，且
//     type=3 的补给任务 parameter=[12,5] 表示「12 点后、5 个」。
//
// 两者不一致时以末位为准下发（客户端不看 parameter，只看这里）。
func taskMaxSchedule(taskCfg *config.TaskConfig) int32 {
	if taskCfg == nil {
		return 1
	}
	if taskCfg.FunType == 30 {
		if n := int32(len(taskCfg.Parameter)); n > 0 {
			return n
		}
		return 1
	}
	if n := len(taskCfg.Parameter); n > 0 {
		if v := taskCfg.Parameter[n-1]; v > 0 {
			return v
		}
	}
	return 1
}

// buildTaskInfo 把一条存档进度 + 配表行转成手写 TASKINFO。
//
// state 取存档，与客户端 CONST.MISSION_STATE（work/effective_lua/mt.lua:881-887
// 「0：未完成 1：完成 2：已经领取 3：过期 4：锁定」）同值域：
//
//	Doing(0)   → NOT_FINISHED
//	CanGet(1)  → FINISHED
//	Claimed(2) → ACQUIRED
//	Expired(3) → EXPIRED（仅 funType=27 每日补给任务会走到，见 storage.TaskStateExpired）
//
// 未满进度不会被抬成 1（存档只在 Cur>=Max 时才写 CanGet），因此
// MissionDataManager.UpdateData 的「状态错误」守卫（curSchedule < maxSchedule
// 且 state==FINISHED 报错）不会触发。EXPIRED(3) 也不在该守卫的取值域内。
func (h *TaskHandler) buildTaskInfo(t *model.PlayerTaskProgress) *pb.WireTaskInfo {
	if t == nil {
		return nil
	}
	info := &pb.WireTaskInfo{
		TaskID:      t.TaskID,
		CurSchedule: t.Cur,
		MaxSchedule: t.Max,
		State:       t.State,
		Type:        t.Type,
	}
	// Type 以存档为准，缺省时回落配表（老存档没有 Type 列）。
	if info.Type == 0 && h.cfg != nil {
		if taskCfg, ok := h.cfg.GetTask(t.TaskID); ok && taskCfg != nil {
			info.Type = taskCfg.Type
			if info.MaxSchedule <= 0 {
				info.MaxSchedule = taskMaxSchedule(taskCfg)
			}
		}
	}
	if info.MaxSchedule <= 0 {
		info.MaxSchedule = 1
	}
	return info
}

// buildTaskInfos 批量转换（保持入参顺序）。
func (h *TaskHandler) buildTaskInfos(tasks []*model.PlayerTaskProgress) []*pb.WireTaskInfo {
	out := make([]*pb.WireTaskInfo, 0, len(tasks))
	for _, t := range tasks {
		if info := h.buildTaskInfo(t); info != nil {
			out = append(out, info)
		}
	}
	return out
}

// taskHeadsForPush 返回每条任务链「当前应展示」的节点 id。
//
// 规则：一条链上，若某节点处于 CanGet(1)，则它就是当前节点（可领）；
// 否则取链上第一个尚未 Claimed 的节点。这样：
//   - 新号 → 链头；
//   - 领完链头 → 下一条（客户端 GetMissionByType 已把已领且 nextTask>0 的隐藏）；
//   - 链尾领完 → 该链不再展示。
func (h *TaskHandler) taskHeadsForPush() []int32 {
	if h.cfg == nil {
		return nil
	}
	tabs := h.taskTabTypeOrder()
	seen := make(map[int32]bool, len(tabs))
	out := make([]int32, 0, 32)
	for _, typ := range tabs {
		if seen[typ] {
			continue
		}
		seen[typ] = true
		for _, head := range h.cfg.TaskChainHeadsByType(typ) {
			out = append(out, head)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// BuildTaskListPush 构造 8003 TaskList_S2C_Push 首屏任务列表。
//
// 步骤：
//  1. 物化每条任务链的链头（新号才有实际写入）；
//  2. 取全量进度，为每个链挑出「当前节点」（见 taskHeadsForPush 的语义），
//     其余节点不下发（客户端会因 state==ACQUIRED && nextTask>0 隐藏，
//     但把它们全发一遍会让 UI 的排序与红点计算变慢且与新号语义不符）；
//  3. 附 5 条 RENOWN。
//
// 返回 nil 表示无该玩家（调用方跳过推送）。
// 步骤 0（t25）：先惰性刷新 funType=27 每日补给任务的时间窗/跨日状态。
// 放在入口而不是 buildTaskInfos 里，是为了让 8002 领奖也能吃到同一次刷新
// （玩家可能在窗口外点旧界面的「领取」，服务端必须按当前时间判过期）。
func (h *TaskHandler) BuildTaskListPush(uid int32) []byte {
	body, _ := h.BuildTaskListPushWithNewly(uid)
	return body
}

// BuildTaskListPushWithNewly 构造 8003 TaskList_S2C_Push 首屏任务列表，并返回本轮新达成
// TaskStateCanGet(1) 的任务 ID（供网络层推送 8006 FinishTask_S2C_Push）。
func (h *TaskHandler) BuildTaskListPushWithNewly(uid int32) ([]byte, []int32) {
	// 步骤 -1（t29/Wave 2C）：先执行跨天/跨周周期重置与 funType=27 时间窗刷新，再按持久计数器
	// 及 funType=30 聚合重算任务进度。
	h.store.RecomputeAllTaskProgressWithNewly(uid)
	heads := h.taskHeadsForPush()
	tasks := h.store.EnsureTaskChain(uid, heads)
	if tasks == nil {
		if snapshot, ok := h.store.TaskSnapshot(uid); ok {
			tasks = snapshot
		} else {
			return nil, nil
		}
	} else {
		// 若 EnsureTaskChain 刚物化出新节点（如 103007 funType=30），再补一次重算使进度即时收敛。
		h.store.RecomputeTaskProgress(uid)
		if snapshot, ok := h.store.TaskSnapshot(uid); ok {
			tasks = snapshot
		}
	}
	visible := h.visibleTaskProgress(uid, tasks)
	infos := h.buildTaskInfos(visible)
	renown, _ := h.store.RenownSnapshot(uid)
	body, err := pb.MarshalTaskListPush(infos, renown)
	if err != nil {
		log.Printf("[TASK] uid=%d 8003 marshal 失败: %v", uid, err)
		return nil, nil
	}
	finished, _ := h.store.ConsumeTaskChanges(uid, true)
	newlyIDs := h.filterVisibleTaskIDs(finished)
	log.Printf("[TASK] uid=%d 8003 TaskListPush tasks=%d renown=%d newly=%d bytes=%d",
		uid, len(infos), len(renown), len(newlyIDs), len(body))
	return body, newlyIDs
}

// PendingTaskProgress returns a mergeable 8003 for partial progress only.
// A completion needs the existing full refresh, including chain and renown data.
func (h *TaskHandler) PendingTaskProgress(uid int32) ([]byte, []int32) {
	newly, rows := h.store.ConsumeTaskChanges(uid, false)
	if len(newly) > 0 {
		return nil, newly
	}
	if len(rows) == 0 {
		return nil, nil
	}
	infos := h.buildTaskInfos(h.visibleTaskProgress(uid, rows))
	if len(infos) == 0 {
		return nil, nil
	}
	body, err := pb.MarshalTaskListPush(infos, nil)
	if err != nil {
		log.Printf("[TASK] uid=%d 8003 partial marshal: %v", uid, err)
		return nil, nil
	}
	return body, nil
}

func (h *TaskHandler) isTaskVisible(taskID int32) bool {
	if h.cfg == nil {
		return true
	}
	taskCfg, ok := h.cfg.GetTask(taskID)
	if !ok || taskCfg == nil {
		return true
	}
	return config.IsTaskVisibleForClient(taskCfg)
}

func (h *TaskHandler) filterVisibleTaskIDs(ids []int32) []int32 {
	if len(ids) == 0 || h.cfg == nil {
		return ids
	}
	out := make([]int32, 0, len(ids))
	for _, id := range ids {
		if h.isTaskVisible(id) {
			out = append(out, id)
		}
	}
	return out
}

// visibleTaskProgress 过滤出 8003 首屏应下发的任务节点（按 TaskID 升序）。
//
// 【只给 8003 用】8002 领奖必须走 visibleTaskProgressForClaim —— 两者口径
// 不同：首屏是「全量重建」（客户端拿到的是列表快照，缺了谁就等于谁不存在），
// 领奖是「增量合并」（客户端按 taskId 覆盖、从不删键），把已领节点吞掉会让
// 客户端那条永远停在可领取。见 visibleTaskProgressForClaim 的注释。
//
// 过滤规则与客户端 GetMissionByType 的隐藏逻辑互补：
//   - 已领且 nextTask==0 → 链尾已完成，保留（客户端显示为「已领取」，不再隐藏）；
//   - 已领且 nextTask>0 → 客户端会隐藏它并去找 nextTask 那一条 ⇒ 这里改发
//     nextTask 节点（若存档里还没有，就地补一条 Doing 进度）；
//   - 未领 → 保留。
func (h *TaskHandler) visibleTaskProgress(uid int32, tasks []*model.PlayerTaskProgress) []*model.PlayerTaskProgress {
	if h.cfg == nil {
		return tasks
	}
	out := make([]*model.PlayerTaskProgress, 0, len(tasks))
	for _, t := range tasks {
		if t == nil {
			continue
		}
		taskCfg, ok := h.cfg.GetTask(t.TaskID)
		if !ok || taskCfg == nil {
			// 配表缺行：仍下发（客户端自行 logError 忽略），不静默吞掉存档。
			out = append(out, t)
			continue
		}
		if !config.IsTaskVisibleForClient(taskCfg) {
			continue
		}
		if t.State != model.TaskStateClaimed || taskCfg.NextTask <= 0 {
			out = append(out, t)
			continue
		}
		// 已领且是链中节点：改发下一节点。
		next, exists := h.store.EnsureTask(uid, taskCfg.NextTask)
		if !exists || next == nil {
			continue
		}
		out = append(out, next)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}

// visibleTaskProgressForClaim 构造 8002 领取回包的任务集合：**已领节点自己
// 保留**，并把它的 nextTask 节点一并物化附上（按 TaskID 升序）。
//
// 【为什么不能复用 8003 的 visibleTaskProgress】
//
// 客户端的 8002 回调是**增量合并**，不是整表替换：
//   - DataManager.OnGetTaskRewardCallBack → MissionDataManager:UpdateData
//     （work/effective_lua/MissionDataManager.lua:31-46）逐条
//     `m_MissionTable[data.taskId] = missionData`，**从不删键**；
//   - 列表渲染 GetMissionByType（同文件 :193-215）只在缓存条目的
//     `state == ACQUIRED(2)` 且配表 `nextTask > 0` 时才隐藏该行，
//     否则照常显示按钮（state==1 显示「领取」）、红点也照常亮。
//
// 所以若 8002 也沿用 8003 的「把已领节点替换成下一节点」口径，客户端手里
// 那条永远停在 FINISHED(1)：行不消失、按钮仍写「领取」、红点常亮；再点一次
// 又被 ClaimTasks 的 `State == CanGet` 门禁静默跳过（storage/task_store.go），
// rewards 为空 ⇒ 客户端不弹奖励面板、只重读旧缓存 ⇒ 玩家看到的就是
// 「奖励领了、任务还在，点了也没反应」（t253 实机取证）。
//
// 因此 8002 必须把 state=Claimed 的结果原样回灌，让客户端自己隐藏该行并
// 掉红点；nextTask 节点仍要下发，否则链条下一环没有行可显示。
func (h *TaskHandler) visibleTaskProgressForClaim(uid int32, tasks []*model.PlayerTaskProgress) []*model.PlayerTaskProgress {
	if h.cfg == nil {
		return tasks
	}
	// 1) 先为已领链中节点物化 nextTask 槽，避免后续再等到下一次请求才建槽并触发 8006 滞后弹窗。
	materializedNext := false
	for _, t := range tasks {
		if t == nil || t.State != model.TaskStateClaimed {
			continue
		}
		taskCfg, ok := h.cfg.GetTask(t.TaskID)
		if !ok || taskCfg == nil || !config.IsTaskVisibleForClient(taskCfg) || taskCfg.NextTask <= 0 {
			continue
		}
		if next, exists := h.store.EnsureTask(uid, taskCfg.NextTask); exists && next != nil {
			materializedNext = true
		}
	}
	// 2) 若本次领取或新物化了 nextTask，立即重算全部已物化任务进度（含 funType=30 聚合与奖励新增战姬等），
	//    使已达成的 nextTask 直接以最新 Cur/Max/State 随 8002 的 task[] 下发。
	if materializedNext || len(tasks) > 0 {
		h.store.RecomputeAllTaskProgressWithNewly(uid)
		if fresh, ok := h.store.TaskSnapshot(uid); ok {
			tasks = fresh
		}
	}
	out := make([]*model.PlayerTaskProgress, 0, len(tasks)+4)
	seen := make(map[int32]struct{}, len(tasks)+4)
	appendTask := func(t *model.PlayerTaskProgress) {
		if t == nil || !h.isTaskVisible(t.TaskID) {
			return
		}
		if _, dup := seen[t.TaskID]; dup {
			return
		}
		seen[t.TaskID] = struct{}{}
		out = append(out, t)
	}
	// 3) 全量原样保留（含 state=Claimed 的那条及已重算的最新 nextTask）。
	for _, t := range tasks {
		appendTask(t)
	}
	// 4) 兜底确保已领链中节点的 nextTask 均在集合内。
	for _, t := range tasks {
		if t == nil || t.State != model.TaskStateClaimed {
			continue
		}
		taskCfg, ok := h.cfg.GetTask(t.TaskID)
		if !ok || taskCfg == nil || !config.IsTaskVisibleForClient(taskCfg) || taskCfg.NextTask <= 0 {
			continue
		}
		next, exists := h.store.EnsureTask(uid, taskCfg.NextTask)
		if !exists || next == nil {
			continue
		}
		appendTask(next)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}

// HandleGetTaskReward 处理 8002：领取任务奖励。
//
// 语义（客户端 DataManager.OnGetTaskRewardCallBack :1094-1114）：
//   - 成功后 UpdateMissionData(msg.task) + PrestigeDataManager.UpdateData(msg.renown)；
//   - rewards 客户端不读，但**必须真实发放并下发**（服务端权威口径）。
//
// 领取失败的 id 静默跳过（不回错误码）：客户端支持多选后一次性提交，
// 只要有一个不可领就整体失败会让玩家反复点。真正的「已领取」由 state 体现。
//
// 【为什么返回 []byte 而不是 *pb.GetTaskReward_S2C】
//
//	生成物 pb.GetTaskReward_S2C.Task 是 []*pb.TaskInfo（旧版不兼容线格式），
//	它的 field5/field6 会被编码成 REWARD 子消息与 string，客户端解出来的
//	time/type 是垃圾。故本题按客户端 Msg.proto 的 TASKINFO 手写整包
//	（pb.MarshalGetTaskRewardS2C），调用方直接拿裸字节写回连接。
func (h *TaskHandler) HandleGetTaskReward(uid int32, req *pb.GetTaskReward) ([]byte, int32) {
	ids := make([]int32, 0, len(req.GetTaskId()))
	for _, id := range req.GetTaskId() {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	// t25/Wave 2C：领奖前先执行跨天/跨周重置及 funType=27 当日时间窗刷新，
	// 再重算最新进度，确保跨天未刷新的旧 CanGet 任务不会在次日被误领。
	h.store.RefreshDailyTaskWindows(uid)
	h.store.RecomputeTaskProgress(uid)
	res, ok := h.store.ClaimTasks(uid, ids)
	if !ok {
		return nil, int32(pb.Err_ParamError)
	}
	if len(res.Claimed) > 0 {
		log.Printf("[TASK] uid=%d 8002 领取 %d 条: %v rewards=%d", uid, len(res.Claimed), res.Claimed, len(res.Rewards))
	}
	// t253：领奖回包走「已领节点保留 + nextTask 补齐并即时重算」口径，理由见
	// visibleTaskProgressForClaim 注释（客户端是按 taskId 增量合并的）。
	visible := h.visibleTaskProgressForClaim(uid, res.Tasks)
	// 8002 已在回包 task[] 中携带全部最新任务进度，消费掉本轮产生的 newlyFinishedTasks，
	// 防止网关（HTTP appendTaskProgressPush / TCP 收尾）在 8002 或下一条请求上夹带 8003/8006
	// 触发 UIMissionPush 阻塞任务页签点击。
	_, _ = h.store.ConsumeTaskChanges(uid, true)
	infos := h.buildTaskInfos(visible)
	renown, _ := h.store.RenownSnapshot(uid)
	if len(renown) == 0 {
		renown = res.Renown
	}
	body, err := pb.MarshalGetTaskRewardS2C(int32(pb.Err_Success), infos, res.Rewards, renown)
	if err != nil {
		log.Printf("[TASK] uid=%d 8002 marshal 失败: %v", uid, err)
		return nil, int32(pb.Err_ParamError)
	}
	if len(res.Claimed) == 0 {
		log.Printf("[TASK] uid=%d 8002 无可领任务（请求 %v），仍回全量列表", uid, ids)
	}
	return body, int32(pb.Err_Success)
}
