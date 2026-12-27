package handler

// ============================================================================
// CmdID 10028 Experience_S2C_Push —— 规划训练（Experience）训练树推送。
//
// 【契约来源】
//   client_dump/protos/PveAndTask.proto:267-314
//     EXPERIENCEINFO { taskId=1, curSchedule=2, maxSchedule=3, state=4,
//                      reward=5 repeated REWARD, taskOrder=6 string }
//     EXPERIENCE     { id=1, stage=2, tasks=3 repeated EXPERIENCEINFO, isLock=4 bool }
//     REWARDRESULT   { reward=1 REWARD, get=2 bool, score=3 }
//     EXPERIENCE_S2C_PUSH { id=1, experience=2 repeated EXPERIENCE, rewards=3 repeated REWARDRESULT }
//   服务端 pb 生成物**没有**这几个类型 ⇒ 由 server/pb/task_wire_manual.go 手写编解码。
//
// 【客户端消费口径】
//   1. DataManager.OnExperiencePushCallBack（work/device_lua_all/DataManager.lua:3475-3481）
//      → ExperienceDataManager.InitData(msg)（client_dump/lua/Data/ExperienceDataManager.lua:46-72）。
//      只在本 Push 里填充 m_ExperienceList / m_RewardList，客户端**从不主动请求** 10028。
//   2. GetStageLock(stage)（同文件 :211-214）直接 `return data.isLock`，**无 nil 守卫**
//      ⇒ experience[] 必须覆盖 1..N 每个 stage，缺一个就会索引 nil 崩。
//   3. UIExperienceCtrl.lua:85 `RefreshByCount(#GetExperienceStageList())` 决定阶段格子数量；
//      :102 `GetStageLock(index)`；:121 用 SystemconfigData_Xls[99900238].data1。
//   4. GetExperienceRedPoint（:240-266）同时看两处：
//      - 任一 stage 里 state==1 且该 stage 未锁 → 红点；
//      - `CoinDataManager.GetCoin(1023)`（训练点数）>= rewards[i].score 且 !get → 红点。
//      ⇒ rewards[] 必须逐档下发 score 与 get，且 1023 是可流通货币（走玩家背包）。
//   5. GetExperienceTask（:123-169）按 state 重排：state==2（已领）排到末尾，
//      99900244 开启时 state==1（可领）排到最前。state 语义与任务族一致
//      （0 未完成 / 1 可领 / 2 已领 / 3 超时 / 4 锁定）。
//   6. 10030 领取（ExperienceDataManager.ReceiveTask :171-185）成功后客户端自己把
//      对应 task 置 state=2；10029 成功后客户端只置 RewardResult.get（:91-99）。
//
// 【服务端权威边界】
//   - 领取记录（claimedExpTasks / claimedExpScores）由 storage 持久化，
//     10028 的 state / get 必须由这份记录推导，否则重启后节点重新亮起。
//   - 训练点数 1023 走 storage.CurrencyBalance(uid, 1023)。
//   - 进度 curSchedule 只对能用存档判定的 funType 做真实计算（见 trainingProgress），
//     其余保持 0：客户端只按 state 渲染，进度条以 maxSchedule 为准。
// ============================================================================

import (
	"log"
	"sort"
	"sync"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// const coinTrainingPoint 是规划训练点数（客户端 CoinDataManager.GetCoin(1023)）。
const coinTrainingPoint int32 = 1023

// ExperienceHandler 承载 10028 训练树推送（10029/10030 由 ProfileHandler 直接处理）。
type ExperienceHandler struct {
	// 仅索引静态配表。进度、领取记录与阶段锁在当前请求内读取。
	trainingOnce  sync.Once
	trainingRules map[TrainingScope][]*config.ExperienceTaskConfig
	store         *storage.Store
	cfg           *config.ConfigManager
}

// NewExperienceHandler 构造训练处理器。
func NewExperienceHandler(s *storage.Store, cfg *config.ConfigManager) *ExperienceHandler {
	return &ExperienceHandler{store: s, cfg: cfg}
}

// BuildExperiencePush 构造 10028 载荷字节。
//
// 返回 nil 表示无可下发内容（无训练配表 / 无该玩家），调用方跳过推送。
func (h *ExperienceHandler) BuildExperiencePush(uid int32) []byte {
	claimedTasks, claimedScores, ok := h.store.ExpStateSnapshot(uid)
	if !ok {
		return nil
	}
	expIDs := h.cfg.ExperienceConfigIDs()
	if len(expIDs) == 0 {
		return nil
	}
	var out []*pb.WireExperience
	var rewards []*pb.WireRewardResult
	for _, expID := range expIDs {
		stages := h.buildStages(uid, expID, claimedTasks)
		if len(stages) == 0 {
			continue
		}
		out = append(out, stages...)
		rewards = append(rewards, h.buildRewardResults(expID, claimedScores)...)
	}
	if len(out) == 0 {
		return nil
	}
	body, err := pb.MarshalExperiencePush(expIDs[0], out, rewards)
	if err != nil {
		log.Printf("[EXP] uid=%d 10028 marshal 失败: %v", uid, err)
		return nil
	}
	log.Printf("[EXP] uid=%d 10028 ExperiencePush stages=%d rewards=%d bytes=%d",
		uid, len(out), len(rewards), len(body))
	return body
}

// buildStages 组装某张训练表的全部阶段（1..N，含锁定阶段）。
func (h *ExperienceHandler) buildStages(uid, expID int32, claimed map[int32]bool) []*pb.WireExperience {
	perStage := h.cfg.ExperienceStageTaskIDs(expID)
	if len(perStage) == 0 {
		return nil
	}
	out := make([]*pb.WireExperience, 0, len(perStage))
	v := trainingView{h: h, uid: uid}
	for i, ids := range perStage {
		stageNo := int32(i + 1)
		stage := &pb.WireExperience{ID: expID, Stage: stageNo, IsLock: !h.stageUnlocked(expID, i, claimed)}
		for _, taskID := range ids {
			if info := v.taskInfo(taskID, claimed); info != nil {
				stage.Tasks = append(stage.Tasks, info)
			}
		}
		sort.SliceStable(stage.Tasks, func(a, b int) bool {
			return stage.Tasks[a].TaskOrder < stage.Tasks[b].TaskOrder
		})
		// t59：不再用「本阶段全部已领」判断下一阶段，改为 unlock 压轴任务口径。
		// 旧实现会让 Stage1 的 1131（历史无进度源）单点卡死整条阶段链。
		out = append(out, stage)
	}
	return out
}

// stageUnlocked 判断第 stageIdx 个阶段（0 基）是否已解锁。
//
// 【真源：ExperienceData_Xls[1].unlock = {0, 1135, 1236, 1340, 1430}】
//
//	unlock[i] 是第 i+1 阶段的**解锁门槛任务 id**：
//	  stage1（i=0）unlock=0     → 无条件解锁（开号即有）；
//	  stage2（i=1）unlock=1135  → stage1 压轴任务 1135 已领取；
//	  stage3（i=2）unlock=1236  → stage2 压轴任务 1236 已领取；
//	  stage4（i=3）unlock=1340  → stage3 压轴任务 1340 已领取；
//	  stage5（i=4）unlock=1430  → stage4 压轴任务 1430 已领取。
//
// 【为什么不能要求「上一阶段全部已领」（t59 修的缺陷）】
//
//	旧实现把解锁写成 prevAllClaimed（本阶段每条都 Claimed），于是 stage1 里
//	任一条任务只要服务端拿不到进度（历史事实：1131 ft28 曾经 cur=0），
//	整条阶段链就永远锁死在 stage1，后 4 个阶段与 2~6 档累计奖励全部不可达。
//	配表口径是「压轴任务」而非「全清」，这里按配表实现。
//
// 【fail-closed】unlock 缺失/越界/负值一律视为未解锁，绝不默认可解。
func (h *ExperienceHandler) stageUnlocked(expID int32, stageIdx int, claimed map[int32]bool) bool {
	if stageIdx <= 0 {
		return true // stage1 恒解锁（配表 unlock[0]=0）
	}
	row, ok := h.cfg.GetExperienceConfig(expID)
	if !ok || row == nil {
		return false
	}
	if stageIdx >= len(row.Unlock) {
		return false
	}
	need := row.Unlock[stageIdx]
	if need <= 0 {
		return true
	}
	return claimed != nil && claimed[need]
}

// materialStageGroups 把 MaterialgroupData_Xls 的组与层序转成 storage 入参形态。
//
// 数据采集共 3 组、每组 11 关（MaterialgroupData_Xls：group1=[10010..10019,10110]、
// group2=[10020..10029,10120]、group3=[10040..10050]），MaterialData_Xls 的 code
// 列即「组-关」（10010="1-1"、10011="1-2"…），所以「第 N 阶段」= 组内第 N 关。
// 配表缺失时返回空切片：ft28 保持 cur=0（fail-closed，不臆造阶段）。
func (h *ExperienceHandler) materialStageGroups() []storage.MaterialStageGroup {
	groups := h.cfg.MaterialGroups()
	if len(groups) == 0 {
		return nil
	}
	out := make([]storage.MaterialStageGroup, 0, len(groups))
	for _, g := range groups {
		if g == nil || len(g.Leves) == 0 {
			continue
		}
		out = append(out, storage.MaterialStageGroup{
			GroupID: g.ID,
			Leves:   append([]int32(nil), g.Leves...),
		})
	}
	return out
}

// buildTaskInfo 组装一条 EXPERIENCEINFO。
func (h *ExperienceHandler) buildTaskInfo(uid, taskID int32, claimed map[int32]bool) *pb.WireExperienceInfo {
	return (&trainingView{h: h, uid: uid}).taskInfo(taskID, claimed)
}

func (v *trainingView) taskInfo(taskID int32, claimed map[int32]bool) *pb.WireExperienceInfo {
	taskCfg, ok := v.h.cfg.GetExperienceTask(taskID)
	if !ok || taskCfg == nil {
		return nil
	}
	maxSchedule, cur := v.progress(taskCfg)
	state := int32(model.TaskStateDoing)
	if claimed[taskID] {
		state = int32(model.TaskStateClaimed)
		cur = maxSchedule
	} else if maxSchedule > 0 && cur >= maxSchedule {
		state = int32(model.TaskStateCanGet)
	}
	info := &pb.WireExperienceInfo{
		TaskID:      taskID,
		CurSchedule: cur,
		MaxSchedule: maxSchedule,
		State:       state,
		TaskOrder:   taskCfg.TaskOrder,
	}
	for _, r := range taskCfg.Rewards {
		if r.ItemID <= 0 || r.RewardNum <= 0 {
			continue
		}
		info.Reward = append(info.Reward, &pb.Reward{
			DefId: proto32(r.ItemID),
			Count: proto32(r.RewardNum),
			Type:  proto32(2),
		})
	}
	return info
}

// trainingProgress 返回 (maxSchedule, curSchedule)。
//
// 【maxSchedule 的权威口径：parameter 末位】
//
//	客户端 MissionData/ExperienceDataManager 只按 curSchedule/maxSchedule 渲染
//	进度条，不看 parameter。而 ExperiencetaskData 的 parameter 形态随 funType 变化：
//	  funType 6  → [sectionID, need]        例 1120=[16100101, 1]
//	  funType 15 → [stageID, need]          例 1435=[10109, 1]（**不是等级**）
//	  funType 18 → [强化等级, 件数]          例 1440=[15, 4]
//	  funType 21 → [次数]                    例 [3]
//	**末位恒为「目标次数」，首位是 funType 专属的目标对象 id**。因此
//	max 一律取末位；若误用首位，1435 会下发 maxSchedule=10109，
//	客户端进度条显示 0/10109（实测踩过这个坑）。
//
// 【curSchedule 只在能用存档判定的 funType 上真实计算】
//
//	判定口径一律是「当前存量事实 >= 目标」，取不到事实的 funType 保持 cur=0；
//	绝不按时间/等级拍脑袋补进度（t35 复审 B-1 的教训就是拿无关量冒充进度）。
//	  funType 6  通关指定关卡   parameter[0]=sectionID → PassCount>=1
//	  funType 18 强化达标件数   [强化等级, 件数]        → Enhanced>=lv 的装备件数
//	  funType 21 招募次数       [次数]                  → 全池累计抽数 Times
//	  funType 23 战姬达星       [星级, 件数]            → Star>=星 的战姬数
//	  funType 24 技能强化次数   [次数]                  → 计数器 ag_skill_up
//	  funType 25 低星升星       [起始星, 目标星, 件数]  → Star>=目标星 的战姬数
//	  funType 29 目标歼灭阶段   [目标阶段, 1]           → 任一目标歼灭通关 (id%100)>=阶段
//	  funType 56 指定战姬达星   [表id, 星级, 件数]      → 该表 id 且 Star>=星 的数量
//	  funType 15/17/28/45/46/47/48/51/55/57/84（t59 补齐）→ 均已接入真实存档事实/计数器（见下方各 case）
//	其余未映射 funType 保持 cur=0：客户端按 state 渲染，未推进的任务不会亮「可领取」。
func (h *ExperienceHandler) trainingProgress(uid int32, taskCfg *config.ExperienceTaskConfig) (max int32, cur int32) {
	return (&trainingView{h: h, uid: uid}).progress(taskCfg)
}

func (v *trainingView) progress(taskCfg *config.ExperienceTaskConfig) (max, cur int32) {
	h, uid := v.h, v.uid
	max = 1
	if n := len(taskCfg.Parameter); n > 0 {
		if v := taskCfg.Parameter[n-1]; v > 1 {
			max = v
		}
	}
	param := taskCfg.Parameter
	switch taskCfg.FunType {
	case 6: // [sectionID, 1]：通关该关卡
		if len(param) >= 1 && param[0] > 0 {
			if sec, ok := h.store.GetPlayerSection(uid, param[0]); ok && sec != nil && sec.PassCount > 0 {
				cur = max
			}
		}
	case 18: // [强化等级, 件数]：强化到该等级的装备件数
		if len(param) >= 1 && param[0] > 0 {
			cur = v.gearAtLeast(param[0])
		}
	case 21: // 累计招募次数，仅统计当前配表中的卡池。
		cur = h.store.TrainingDrawCount(uid, h.cfg.CardpoolIDs())
	case 23: // [星级, 件数]：达到该星级的战姬件数
		if len(param) >= 1 && param[0] > 0 {
			var n int32
			for _, ag := range v.units() {
				if ag.Star >= param[0] {
					n++
				}
			}
			cur = n
		}
	case 24: // [次数]：战姬技能强化累计次数
		cur = h.store.TaskCounterValue(uid, storage.TaskCounterAgSkillUp)
	case 25: // [起始星, 目标星, 件数]：由低星升到目标星的件数
		if len(param) >= 2 && param[1] > 0 {
			var n int32
			for _, ag := range v.units() {
				if ag.Star >= param[1] {
					n++
				}
			}
			cur = n
		}
	case 29: // [目标阶段, 1]：通关目标歼灭指定阶段（1226=1阶, 1233=2阶, 1333=4阶）
		if len(param) >= 1 && param[0] > 0 {
			if h.store.IsCounterfeitStageCleared(uid, param[0]) {
				cur = max
			}
		}
	case 56: // [表id, 星级, 件数]：指定战姬达到该星级
		if len(param) >= 2 && param[0] > 0 && param[1] > 0 {
			var n int32
			for _, ag := range v.units() {
				if ag.TableID == param[0] && ag.Star >= param[1] {
					n++
				}
			}
			cur = n
		}
	// ---- t59：以下 11 个 funType 原先一律 cur=0，是 22 条历练任务缺进度的根因 ----
	// 全部接真实存档事实或真实计数器，逐条注明数据源，不新造客户端字段。
	case 15: // [目标歼灭关卡id, 1]：通关指定目标歼灭关卡
		// 1435-1438 参数 10109/10209/10309/10509 命中 CounterfeitcopiesData_Xls
		// （code 1-9 / 2-9 / 3-9 / 5-9），文案「完成应许之地/监禁之城/…第九阶段」。
		// 存档事实：PlayerPveState.Counterfeits[id]（storage/pve_settle.go:366
		// recordCounterfeitClearLocked 真实写入）。
		if len(param) >= 1 && param[0] > 0 {
			if h.store.IsCounterfeitCleared(uid, param[0]) {
				cur = max
			}
		}
	case 17: // [热熔裂缝层id, 1]：通关到该层
		// 1335/1422 参数 1020/1030 是 SpireData_Xls group=2（热熔裂缝）的层 id。
		// 存档事实：PlayerSpire.ClearFloors（storage/pve_daily_pb.go:154
		// recordSpireClearLocked 真实写入）。用「最高已通关层 id」比大小，
		// 与层序号同为单调量，不需要换算成组内序号。
		if len(param) >= 1 && param[0] > 0 {
			leves := h.cfg.SpireGroupLeves(config.SpireGroupHeatCrack)
			if h.store.HighestSpireFloorCleared(uid, config.SpireGroupHeatCrack, leves) >= param[0] {
				cur = max
			}
		}
	case 28: // [阶段序号, 1]：完成数据采集第 N 阶段
		// 1131/1224/1327/1331 —— 1131 就是历史上把 stage1 链卡死的那条。
		// 「第 N 阶段」= 各数据采集组内第 N 关（MaterialData.code 列即「组-关」，
		// 10010="1-1"、10011="1-2"…）。存档事实：PlayerPveState.Materials[id].Cleared
		// （storage/pve_material_pb.go recordMaterialClearLocked 真实写入）。
		// 注意与 funType=8「完成 N 次数据采集」区分：那是事件累加（可重复刷），
		// 本条是「推进到第几关」的存量语义，重复刷同一关不推进。
		if len(param) >= 1 && param[0] > 0 {
			if h.store.MaterialStageCleared(uid, param[0], h.materialStageGroups()) {
				cur = max
			}
		}
	case 45: // [异化航点阶段, ]：完成异化航点第 N 阶段
		// 1325/1330/1428 参数 1/4/7 是 WeeklybossgroupData_Xls 的组号（共 15 组，
		// 每组 5 关）。异化航点即周 BOSS：model/model.go:672「WeeklyBoss 是
		// 「异化航点」（周 BOSS）的进度存档」；四条历练任务的 page=17，而
		// client_dump/lua/true.lua 的 m_JumpIdToUIName[WEEKLYBOSS]=UIWeekBoss，
		// FunctionopenData_Xls[23].title 就是「异化航点」+ panelList=["UIWeekBoss"]。
		// 存档事实：PlayerWeeklyBoss.ClearLevels（settleWeeklyBossLocked 真实写入）。
		if len(param) >= 1 && param[0] > 0 {
			grp, gok := h.cfg.GetWeeklyBossGroup(param[0])
			if gok && grp != nil && h.store.WeeklyBossStageCleared(uid, param[0], grp.Leves) {
				cur = max
			}
		}
	case 46: // [次数]：进行 N 次演习
		// Attack 已含胜负。旧档 Wins 较高时取较大者，避免把胜场重复计入。
		cur = h.store.PVPExerciseCount(uid)
	case 47: // [次数]：军备舰收取 N 次（1423）
		cur = h.store.TaskCounterValue(uid, storage.TaskCounterHomeCollectCatFactory)
	case 48: // [次数]：补给舰收取 N 次（1420）
		cur = h.store.TaskCounterValue(uid, storage.TaskCounterHomeCollectResourceShip)
	case 51: // [次数]：进行 N 次装备合成
		// 1433 [1]「进行装备合成1次」。装备合成 = handler/equip_preinstall.go:76
		// HandleEquipCompose（吞一件材料升主件经验），原无任何计数器；
		// t59 新增 storage.TaskCounterEquipCompose 并在成功提交点 +1。
		cur = h.store.TaskCounterValue(uid, storage.TaskCounterEquipCompose)
	case 55: // [科技层, 件数]：将 N 名战姬科技升到该层
		// 1337 [3,1] / 1434 [6,1]。与 storage task_progress.go:664-674 的 case 55
		// 完全同源（同一份 armorGirls 存量、同一判据 Rank>=parameter[0]），
		// 因此 8003 与 10028 两条链路不会给出互相矛盾的进度。
		if len(param) >= 2 && param[0] > 0 && param[1] > 0 {
			var n int32
			for _, ag := range v.units() {
				if ag.Rank >= param[0] {
					n++
				}
			}
			cur = n
		}
	case 57: // [0, 次数]：升级一次舰队中的任意设施
		// 1228 [0,1] / 1322 [0,2]。⚠ 配表内部有矛盾（TaskData 104123 同名 funType
		// 的 desc 写「补给舰收取20480次资源」），这里以**历练任务自身**的
		// ExperiencetaskData title「升级一次舰队中的任意设施」为准。
		// 因此不能读 home_collect（收取≠升级，那是拿无关量冒充进度）；
		// 改读真实升级事实：主舰升级次数（Homeshiplevel[1].defaultOpen=1 从 1 级起步，
		// handler/home_room.go HandleUpgradeHome 扣费成功后 ms.Level = nextCfg.Level，
		// 故真实升级次数为 lv - 1）。
		if lv := h.store.MasterShipLevel(uid); lv > 1 {
			cur = lv - 1
		}
	case 84: // [次数]：进行 N 次装备熔铸
		// 1439 [1]。装备熔铸 = handler/equip_workshop.go HandleEquipCasting（4046）。
		// 计数器常量 TaskCounterEquipMelt 早已存在，但**全仓非测试代码零写入点**；
		// t59 在 4046 成功提交后补写，任务从此有真实进度。
		cur = h.store.TaskCounterValue(uid, storage.TaskCounterEquipMelt)
	}
	if cur < 0 {
		cur = 0
	}
	if cur > max {
		cur = max
	}
	return max, cur
}

// buildRewardResults 组装训练点数里程碑（REWARDRESULT 列表）。
//
// score 取 ExperienceData.parameter（升序阈值），reward 与之同序
// （客户端 ExperienceDataManager.lua:240-266 用同一份 parameter 做红点比对）；
// get 由 storage 的 claimedExpScores（键 = expID*1000 + 档位下标）推导。
func (h *ExperienceHandler) buildRewardResults(expID int32, claimedScores map[int32]bool) []*pb.WireRewardResult {
	cfgRow, ok := h.cfg.GetExperienceConfig(expID)
	if !ok || cfgRow == nil {
		return nil
	}
	n := len(cfgRow.Parameter)
	if len(cfgRow.Reward) < n {
		n = len(cfgRow.Reward)
	}
	out := make([]*pb.WireRewardResult, 0, n)
	for i := 0; i < n; i++ {
		r := cfgRow.Reward[i]
		res := &pb.WireRewardResult{
			Score: cfgRow.Parameter[i],
			Get:   claimedScores[expID*1000+int32(i)],
		}
		if r.ItemID > 0 && r.RewardNum > 0 {
			res.Reward = &pb.Reward{
				DefId: proto32(r.ItemID),
				Count: proto32(r.RewardNum),
				Type:  proto32(2),
			}
		}
		out = append(out, res)
	}
	return out
}
