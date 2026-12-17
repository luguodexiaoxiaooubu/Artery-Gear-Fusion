package handler

// ============================================================================
// CmdID 12003 GetActivity —— 活动（时间活动）详情
//
// 契约依据：client_dump/protos/Activity.proto（GetActivity / GetActivity_S2C）
//           docs/agent_cache/module_notes/protocol-dossiers/phase3-first-handler-verification.md
//
// 客户端侧：
//   - 发送：RequestCenter.SendMsg_GetActivity(id)（client_dump/lua/Logic/RequestCenter.lua:917-922）
//           msg.id = id，无 needAck。调用点一律传 TimeeventData_Xls 的主键
//           （UILTChapterCtrl.lua:117 = LTActivityDataManager.GetMainId()，
//            UICopyMainCtrl.lua:449/1174、UILTBossCtrl.lua:87、
//            UILTActivityMainCtrl.lua:625、BannerCtrl.lua:225 传 promotion.params.timeEventId）
//           ⇒ **req.id 是 TimeeventData_Xls 的 id（活动主 id），不是 sub id。**
//   - 回包：DataManager.OnGetActivityCallBack（client_dump/lua/Data/DataManager.lua:3275-3299）
//           errorCode == Success 时依次：
//             TimeEventChapterDataManager.SetClientChapterInfo(msg.activity.chapter)
//             LTActivityDataManager.UpdateActivityData({msg.activity})
//             SetJigsawData(msg.activity.jigsawInfo) / SetNSGame(msg.activity.levelGame)
//             SetActivityOpen(msg.activity.id) / SetGameReasonSandBox(msg.activity.sandbox)
//           ⇒ activity 为 nil 会在第一行就解引用崩溃；id 必须回显请求的 id。
//
// 层级口径（由 TimeEventChapterDataManager.UpdateInfo 反推，客户端逐行已读全）：
//   TimeEventChapterDataManager.UpdateInfo（work/device_lua_all/TimeEventChapterDataManager.lua:77-176）
//     1. loveData = { TimeevntsubData_Xls 中 type==2 或 type==5 的 id }
//     2. 只有 infos[x].id ∈ loveData 才进入章节构建 ⇒ ActivityChapter.id = **sub id**
//     3. 遍历 infos[x].section[i]，用 section[i].id 作 chapterId 建条目
//        ⇒ ActivitySectionGroup.id = **TimeeventchapterData_Xls 的 chapter id**（如 4501）
//     4. m_chapterGroup[infos[x].id] = infos[x].lastSectionGroupId
//        ⇒ ActivityChapter.lastSectionGroupId 也是 chapter id
//        （lastGroup @ :298-305 先读它，缺失才回落 TimeevntsubData_Xls[subId].extraId[1]）
//     5. activitySection[j].id 是关卡 id（SectionData_Xls 主键）
//        （LTActivityDataManager.GetSectionState @ :186-190 与
//          UILTActivityBossCtrl.lua:186-189 GetCurSectionID 都按它匹配）
//     6. section[i].lastSectionId == 0 时回落到 TimeeventchapterData_Xls[id].finalSectionId
//   ⇒ 四层 id 语义各不相同，写错任一层都会让面板空转或崩。
//
// 活动任务（activityDailyTask / activityAchievement）：
//   - TimeeventData_Xls[eventID].taskGroup → EventtaskgroupData_Xls[groupId].containTask[]
//     → EventtaskData_Xls[taskID]
//   - 分组口径：EventtaskData.taskType == 0 → 每日任务；== 1 → 成就任务
//     （实测 62 组中 28 组两类混合、34 组只有 taskType=1；taskType 全表分布 {1:985, 0:58}）
//   - LTActivityDataManager.NewMissionList（client_dump/lua/Data/LTActivityDataManager.lua:513-524）
//     **daily 与 achievement 任一为 nil 就直接返回 {{},{}}**，两个 repeated 必须都下发
//     （空数组可以，nil 不行）；NewMissionData（:526-540）读
//     taskId/curSchedule/maxSchedule/state/time/type + openTime or 0，并用
//     EventtaskData_Xls 反查（取不到只 logError 不崩）。
//   - 上游数据缺口：部分 taskGroup 引用的 taskID 在 EventtaskData_Xls 里不存在
//     （实测 26 处，如 8071114..8071117），服务端按客户端同口径跳过而非报错。
//
// 章节进度来源：
//   活动章节 id（4501 等）**不在 ChapterData_Xls**（该表只有 30010001..30010034 主线章），
//   所以绝不能经 ensureChapterLocked 造章节（会污染「当前章」并撑破 2008 的 800B 预算，
//   见 storage/chapter_chest.go alignExistingChapterChestsLocked 注释）。
//   本 Handler 只**只读**地叠加 store.GetPlayerSection 里既有的关卡记录：
//     - state：无记录 → 首关 1(Unlock)、其余 0(Lock)，且前一关通关则本关 1；
//              有记录 → 存档里的 SectionState 原值（0/1/2，与客户端 state 语义一致）
//     - tasks：存档 Stars 里 Achieved 的 StarID 列表（客户端 starNum = #该列表）
//     - chests：章节宝箱按 ChapterChest 配表（活动章无归属时为空数组）
// ============================================================================

import (
	"log"
	"math"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// ActivityHandler 处理 12003 活动详情。
type ActivityHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewActivityHandler 创建 ActivityHandler。
func NewActivityHandler(store *storage.Store, cfg *config.ConfigManager) *ActivityHandler {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	return &ActivityHandler{store: store, cfg: cfg}
}

// BuildActivityGroupChapters 构造指定活动的 ActivityChapter 列表（供 12011 ActivityGroupPush 增量同步）。
func (h *ActivityHandler) BuildActivityGroupChapters(uid, eventID int32) []*pb.ActivityChapter {
	if h == nil || h.cfg == nil || h.store == nil || uid <= 0 || eventID <= 0 {
		return nil
	}
	event, ok := h.cfg.GetActivityEvent(eventID)
	if !ok || event == nil {
		return nil
	}
	return h.buildChapters(uid, event)
}

// BuildActivityGroupPush 构造 12011 ActivityGroup_S2C_Push（完整包含该活动下全部子玩法章节）。
func (h *ActivityHandler) BuildActivityGroupPush(uid, eventID int32) []byte {
	chapters := h.BuildActivityGroupChapters(uid, eventID)
	if chapters == nil {
		chapters = []*pb.ActivityChapter{}
	}
	return pb.MarshalActivityGroupPush(eventID, chapters)
}

// ResolveActivityEventID 根据结算入参或关卡 id 反查归属活动 eventID（覆盖全活动子玩法）。
func (h *ActivityHandler) ResolveActivityEventID(sectionID, type1, type2, type3 int32) int32 {
	if h == nil || h.cfg == nil {
		return 0
	}
	if type1 > 0 {
		if _, ok := h.cfg.GetActivityEvent(type1); ok {
			return type1
		}
	}
	now := time.Now().Unix()
	pickEvent := func(candidates []int32) int32 {
		for _, id := range candidates {
			if id > 0 && h.cfg.ActivityOpenAt(id, now) {
				return id
			}
		}
		for _, id := range candidates {
			if id > 0 {
				return id
			}
		}
		return 0
	}
	if type2 > 0 {
		var matches []int32
		for _, evID := range h.cfg.AllEventIDs() {
			for _, sid := range h.cfg.AllActivitySubIDsForEvent(evID) {
				if sid == type2 {
					matches = append(matches, evID)
					break
				}
			}
		}
		if id := pickEvent(matches); id > 0 {
			return id
		}
	}
	if type3 > 0 {
		if ch, ok := h.cfg.GetActivityChapter(type3); ok && ch != nil {
			if id := pickEvent([]int32{ch.BelongEvent, ch.ReplayBelongEvent}); id > 0 {
				return id
			}
		}
		var matches []int32
		for _, evID := range h.cfg.AllEventIDs() {
			for _, sid := range h.cfg.AllActivitySubIDsForEvent(evID) {
				if sub, ok := h.cfg.GetActivitySub(sid); ok && sub != nil {
					for _, gid := range sub.ExtraID {
						if gid == type3 {
							matches = append(matches, evID)
							break
						}
					}
				}
			}
		}
		if id := pickEvent(matches); id > 0 {
			return id
		}
	}
	if sectionID > 0 {
		if id := pickEvent(storage.ActivityIDsForSection(h.cfg, sectionID)); id > 0 {
			return id
		}
	}
	return 0
}

// HandleGetActivity (MsgID: 12003) —— 按活动主 id 组装 ActivityGroup。
//
// 失败口径：
//   - req.id 为 0（未携带）→ Err_ParamError
//   - TimeeventData_Xls 无该 id → ErrorEnum_NotUpToCondition（12000，活动不满足条件），
//     与客户端 OnGetActivityCallBack 失败分支一致（走 NetWorkManager.ErrorMessageHandler）
//
// 成功时**总是**下发非 nil 的 chapter / activityDailyTask / activityAchievement，
// 且 activity.id 回显请求 id（客户端 SetActivityOpen(msg.activity.id) 依赖它）。
func (h *ActivityHandler) HandleGetActivity(uid int32, req *pb.GetActivityReq) *pb.GetActivityRsp {
	if req == nil || req.ID == 0 {
		return &pb.GetActivityRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	event, ok := h.cfg.GetActivityEvent(req.ID)
	if !ok || event == nil {
		return &pb.GetActivityRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition)}
	}
	if !h.cfg.ActivityOpenAt(req.ID, time.Now().Unix()) {
		return &pb.GetActivityRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}
	}

	// 先按持久计数器把活动任务进度重算一遍，再组装回包。
	//
	// 为什么 12003 这个「读接口」必须写存档：活动任务的进度没有任何客户端侧
	// 抬升机制（work/effective_lua/MissionDataManager.lua:48 CheckMission 只对
	// funType==27 的时间窗做抬升，其余 funType 客户端一律原样透传），state 完全
	// 由服务端决定。若这里不物化进度槽，buildTasks 只能读到「缺失」，
	// 下发 state=0 / curSchedule=0 ⇒ 客户端活动面板的「领取」按钮永远不亮，
	// 表现为「活动奖励未正常下发」。重算是幂等的（按 min(计数器, 目标) 覆盖写），
	// 因此多次 12003 不会让进度漂移。
	if event.TaskGroup != 0 {
		h.store.RecomputeActivityTasks(uid, event.TaskGroup)
	}

	group := &pb.ActivityGroup{
		ID:                  event.ID,
		Chapter:             h.buildChapters(uid, event),
		ActivityDailyTask:   h.buildTasks(uid, event, 0),
		ActivityAchievement: h.buildTasks(uid, event, 1),
	}
	h.populateActivityGroupExtras(uid, event, group)
	return &pb.GetActivityRsp{ErrorCode: int32(pb.Err_Success), Activity: group}
}

// HandleGetActivityList (MsgID: 12018) —— 按请求 id 列表批量组装 ActivityGroup。
//
// 客户端：RequestCenter.SendMsg_GetActivityList(idList)（RequestCenter.lua:943-949）
//
//	-> DataManager.OnGetActivityListCallBack（DataManager.lua:3380-3390）
//	-> LTActivityDataManager.UpdateActivityData（LTActivityDataManager.lua:154-160）。
//
// 口径（t111 锁定，不得放宽）：
//   - req 为 nil 或 ActivityID 为空 -> Err_ParamError（与 12003 id=0 同口径），绝不回 9998；
//   - id==0 或 TimeeventData_Xls 无该 id -> 跳过（全未知时 Success + 空列表）；
//   - 重复 id 只回一次（保持首次出现顺序）；
//   - 与 12003 同一装配（buildChapters/buildTasks/小游戏/积分兑换），但只读：绝不调用
//     RecomputeActivityTasks，不写存档、不做 snapshotPlayerDelta（网关侧同样不调）。
func (h *ActivityHandler) HandleGetActivityList(uid int32, req *pb.GetActivityListReq) *pb.GetActivityListRsp {
	if req == nil || len(req.ActivityID) == 0 {
		return &pb.GetActivityListRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	seen := make(map[int32]bool, len(req.ActivityID))
	out := make([]*pb.ActivityGroup, 0, len(req.ActivityID))
	now := time.Now().Unix()
	for _, id := range req.ActivityID {
		if id == 0 || seen[id] {
			continue
		}
		seen[id] = true
		event, ok := h.cfg.GetActivityEvent(id)
		if !ok || event == nil {
			continue
		}
		if !h.cfg.ActivityOpenAt(id, now) {
			continue
		}
		grp := &pb.ActivityGroup{
			ID:                  event.ID,
			Chapter:             h.buildChapters(uid, event),
			ActivityDailyTask:   h.buildTasks(uid, event, 0),
			ActivityAchievement: h.buildTasks(uid, event, 1),
		}
		h.populateActivityGroupExtras(uid, event, grp)
		out = append(out, grp)
	}
	return &pb.GetActivityListRsp{ErrorCode: int32(pb.Err_Success), Activity: out}
}

// populateActivityGroupExtras 只读装配 ActivityGroup 的小游戏与积分兑换扩展字段（field 7/8/9/10），
// 确保 12003 与 12018 严格同口径且零写存档副作用。
func (h *ActivityHandler) populateActivityGroupExtras(uid int32, event *config.ActivityEventConfig, group *pb.ActivityGroup) {
	if h == nil || h.store == nil || event == nil || group == nil {
		return
	}
	afm := config.GetActivityFullManager()
	switch event.MiniGameType {
	case 1: // 拼图（王牌骑士 id=30）
		ext := NewActivityExtHandler(h.store, h.cfg)
		group.JigsawInfo = ext.BuildJigsawInfoProto(uid)
	case 2: // 下楼梯（鹰身女妖 id=27 / 常驻 927）
		if lg, ok := afm.GetLevelGameByEvent(event.ID); ok && lg != nil {
			ext := NewActivityExtHandler(h.store, h.cfg)
			group.LevelGame = ext.BuildLevelGameInfoProto(uid, lg)
		}
	case 3: // 推理沙盘（黑白骑士 id=33/34 / 常驻 933/934）
		if rg, ok := afm.GetReasoningGroupByEvent(event.ID); ok && rg != nil {
			ext := NewActivityExtHandler(h.store, h.cfg)
			group.Sandbox = ext.BuildSandboxProto(uid, rg.ID)
		}
	}
	if len(event.PointRank) > 0 {
		claimed := h.store.ActExtAll(uid, m12KindPointRankRewd)
		var pr []*pb.PointRank
		seenPR := make(map[int32]bool)
		for _, grpID := range event.PointRank {
			if grpID <= 0 {
				continue
			}
			for _, row := range afm.GetEventPointRanksByGroup(grpID) {
				if row == nil || row.ID <= 0 || seenPR[row.ID] {
					continue
				}
				seenPR[row.ID] = true
				pr = append(pr, &pb.PointRank{
					Id:    proto.Int32(row.ID),
					IsGet: proto.Bool(claimed[row.ID] != 0),
				})
			}
		}
		sort.Slice(pr, func(i, j int) bool { return pr[i].GetId() < pr[j].GetId() })
		group.PointRank = pr
	}
}

// buildChapters 组装 ActivityChapter 列表（覆盖全部含关卡的活动子玩法 type=1/2/3/4/5/7/8）。
func (h *ActivityHandler) buildChapters(uid int32, event *config.ActivityEventConfig) []*pb.ActivityChapter {
	subIDs := h.cfg.AllActivitySubIDsForEvent(event.ID)
	if len(subIDs) == 0 {
		return nil
	}
	out := make([]*pb.ActivityChapter, 0, len(subIDs))
	for _, subID := range subIDs {
		sub, ok := h.cfg.GetActivitySub(subID)
		if !ok || sub == nil {
			continue
		}
		switch sub.Type {
		case 1, 2, 3, 4, 5, 7, 8:
		default:
			continue
		}
		groups := h.buildSectionGroups(uid, event.ID, sub)
		if sub.Type == 7 && len(groups) == 0 {
			continue
		}
		out = append(out, &pb.ActivityChapter{
			ID:                 sub.ID,
			Section:            groups,
			LastSectionGroupID: lastSectionGroupID(sub, groups),
			Type:               sub.Type,
			// state：该 sub 下已有任一关 state != 0（已开启或已通关）即视为该章已开启。
			// 与客户端 UpdateInfo 的 open 口径一致：
			// client_dump/lua/Data/TimeEventChapterDataManager.lua:77-176 里
			// 「sections[secId].state ~= 0 -> open = true」。
			State: chapterState(groups),
		})
	}
	return out
}

// lastSectionGroupID 取该 sub 的「当前章节/分组 id」。
//
// 优先返回最后一个存在真实进度（有关卡 Pass、Boss 掉血或宝箱已领）的分组，
// 没有任何真实进度时回落配表 extraId[1]（或首组 id），避免默认跳到末章难度。
func lastSectionGroupID(sub *config.ActivitySubConfig, groups []*pb.ActivitySectionGroup) int32 {
	for i := len(groups) - 1; i >= 0; i-- {
		if groups[i] == nil {
			continue
		}
		if groupHasRealProgress(groups[i]) {
			return groups[i].ID
		}
	}
	if sub != nil && len(sub.ExtraID) > 0 && sub.ExtraID[0] > 0 {
		return sub.ExtraID[0]
	}
	if len(groups) > 0 && groups[0] != nil {
		return groups[0].ID
	}
	return 0
}

func groupHasRealProgress(g *pb.ActivitySectionGroup) bool {
	if g == nil {
		return false
	}
	for _, c := range g.Chests {
		if c != nil && c.State == 2 {
			return true
		}
	}
	for _, sec := range g.ActivitySection {
		if sec == nil {
			continue
		}
		if sec.State == int32(model.SectionStatePass) {
			return true
		}
		if sec.BossHPSet && sec.BossHP < 100 {
			return true
		}
	}
	return false
}

// groupOpened 判断某 section group 是否已开打（任一关 state != 0）。
func groupOpened(g *pb.ActivitySectionGroup) bool {
	for _, sec := range g.ActivitySection {
		if sec != nil && sec.State != 0 {
			return true
		}
	}
	return false
}

// chapterState 由各 section group 的开启状态推导 chapter.state。
func chapterState(groups []*pb.ActivitySectionGroup) int32 {
	for _, g := range groups {
		if g != nil && groupOpened(g) {
			return 1
		}
	}
	return 0
}

// buildSectionGroups 按 sub.Type 组装对应子玩法的 ActivitySectionGroup 列表。
func (h *ActivityHandler) buildSectionGroups(uid, eventID int32, sub *config.ActivitySubConfig) []*pb.ActivitySectionGroup {
	if sub == nil {
		return nil
	}
	switch sub.Type {
	case 1: // NOContinuous
		out := make([]*pb.ActivitySectionGroup, 0, len(sub.ExtraID))
		for _, gid := range sub.ExtraID {
			grp, ok := h.cfg.GetUnchainedSectionGroup(gid)
			if !ok || grp == nil {
				continue
			}
			sections := h.buildUnchainedSections(uid, grp.Levels)
			out = append(out, &pb.ActivitySectionGroup{
				ID:              gid,
				ActivitySection: sections,
				LastSectionID:   lastSectionIDForFinal(grp.FinalSectionID, sections),
			})
		}
		return out
	case 3: // ContinuousV (活动爬塔)
		out := make([]*pb.ActivitySectionGroup, 0, len(sub.ExtraID))
		for _, gid := range sub.ExtraID {
			grp, ok := h.cfg.GetActivitySpireGroup(gid)
			if !ok || grp == nil {
				continue
			}
			sections := h.buildSpireSections(uid, grp.Levels)
			out = append(out, &pb.ActivitySectionGroup{
				ID:              gid,
				ActivitySection: sections,
				LastSectionID:   lastSectionIDForFinal(grp.FinalSectionID, sections),
			})
		}
		return out
	case 4: // Boss
		out := make([]*pb.ActivitySectionGroup, 0, len(sub.ExtraID))
		for _, gid := range sub.ExtraID {
			grp, ok := h.cfg.GetActivityBossGroup(gid)
			if !ok || grp == nil {
				continue
			}
			sections := h.buildBossSections(uid, grp.Levels)
			out = append(out, &pb.ActivitySectionGroup{
				ID:              gid,
				ActivitySection: sections,
				LastSectionID:   lastSectionIDForFinal(grp.FinalSectionID, sections),
			})
		}
		return out
	case 8: // TicketBoss
		out := make([]*pb.ActivitySectionGroup, 0, len(sub.ExtraID))
		for _, gid := range sub.ExtraID {
			grp, ok := h.cfg.GetTicketBossGroup(gid)
			if !ok || grp == nil {
				continue
			}
			sections := h.buildTicketBossSections(uid, grp.Levels)
			out = append(out, &pb.ActivitySectionGroup{
				ID:              gid,
				ActivitySection: sections,
				LastSectionID:   lastSectionIDForFinal(0, sections),
			})
		}
		return out
	default: // 2 ContinuousH / 5 Fashion / 7 COVER_LEVEL
		chapterIDs := h.cfg.ActivityChapterIDsForSub(sub.ID, eventID)
		if len(chapterIDs) == 0 {
			return nil
		}
		out := make([]*pb.ActivitySectionGroup, 0, len(chapterIDs))
		for _, chID := range chapterIDs {
			chCfg, ok := h.cfg.GetActivityChapter(chID)
			if !ok || chCfg == nil {
				continue
			}
			sections := h.buildActivitySections(uid, chCfg)
			out = append(out, &pb.ActivitySectionGroup{
				ID:              chID,
				ActivitySection: sections,
				LastSectionID:   lastSectionID(chCfg, sections),
				Chests:          h.buildChests(uid, chID),
			})
		}
		return out
	}
}

// lastSectionID 取该章「当前关卡 id」。
func lastSectionID(chCfg *config.ActivityChapterConfig, sections []*pb.ActivitySection) int32 {
	var finalID int32
	if chCfg != nil {
		finalID = chCfg.FinalSectionID
	}
	return lastSectionIDForFinal(finalID, sections)
}

func lastSectionIDForFinal(finalSectionID int32, sections []*pb.ActivitySection) int32 {
	last := int32(0)
	for _, sec := range sections {
		if sec == nil {
			continue
		}
		if sec.State == int32(model.SectionStatePass) {
			last = sec.ID
		}
	}
	if last != 0 {
		return last
	}
	if len(sections) > 0 && sections[0] != nil {
		return sections[0].ID
	}
	return finalSectionID
}

// buildActivitySections 组装某章的关卡列表。
//
// 顺序严格按 TimeeventchapterData_Xls.sections（客户端按下标渲染章节节点）。
// state 的三态与客户端一致：0 = 未开启、1 = 已开启、2 = 已通关。
func (h *ActivityHandler) buildActivitySections(uid int32, chCfg *config.ActivityChapterConfig) []*pb.ActivitySection {
	secIDs := chCfg.Sections
	if len(secIDs) == 0 {
		return nil
	}
	indexByID := make(map[int32]int, len(secIDs))
	for i, id := range secIDs {
		if _, exists := indexByID[id]; !exists {
			indexByID[id] = i
		}
	}
	invertedPlotSource := make(map[int32][]int32)
	if h.cfg != nil {
		for i, id := range secIDs {
			secCfg, ok := h.cfg.GetSection(id)
			if !ok || secCfg == nil || secCfg.PlotLock <= 0 {
				continue
			}
			if targetIdx, inChapter := indexByID[secCfg.PlotLock]; inChapter && targetIdx > i {
				invertedPlotSource[secCfg.PlotLock] = append(invertedPlotSource[secCfg.PlotLock], id)
			}
		}
	}

	out := make([]*pb.ActivitySection, 0, len(secIDs))
	stateByID := make(map[int32]int32, len(secIDs))
	prevPassed := true // 首关默认已开启（与主线 1-1 同口径）
	for _, secID := range secIDs {
		sec := &pb.ActivitySection{ID: secID}
		if rec, found := h.store.GetPlayerSection(uid, secID); found && rec != nil {
			sec.State = int32(rec.State)
			sec.Tasks = achievedStarIDs(rec)
			// starNum 由客户端按 #tasks 计算，服务端不重复下发。
			passed := rec.State == model.SectionStatePass
			if passed && len(invertedPlotSource[secID]) > 0 {
				// 若本关是靠同章后置倒挂 plotlock 提前点亮的（如 9203 的 NY-08、4501 的 1-HES2）：
				// 1) 若进入本节点前顺序链已断开（!prevPassed，如 4501 中 1-2=Pass 但 1-3=Unlock），
				//    本节点不得把 prevPassed 重新翻回 true 而越级点亮 1-4；
				// 2) 若前序倒挂来源关尚未通关，同样不得提前点亮后一关。
				if !prevPassed {
					passed = false
				} else {
					for _, srcID := range invertedPlotSource[secID] {
						if stateByID[srcID] != int32(model.SectionStatePass) {
							passed = false
							break
						}
					}
				}
			}
			prevPassed = passed
		} else {
			if prevPassed {
				sec.State = int32(model.SectionStateUnlock)
			} else {
				sec.State = int32(model.SectionStateLock)
			}
			prevPassed = false
		}
		stateByID[secID] = sec.State
		out = append(out, sec)
	}
	propagateSameChapterActivityPlotLocks(h.cfg, chCfg.ID, out)
	return out
}

// propagateSameChapterActivityPlotLocks 在单章下发列表上执行同章 PlotLock 不动点传播。
//
// 凡本章内已处于 Unlock/Pass 的关卡，若其 PlotLock > 0 属于本章节且当前仍为 Lock，
// 则提升为 Unlock；带轮次上限防环，且绝不跨章提前解锁上一章节点。
func propagateSameChapterActivityPlotLocks(cfg *config.ConfigManager, chapterID int32, sections []*pb.ActivitySection) {
	if cfg == nil || len(sections) == 0 {
		return
	}
	propagateSameChapterActivityPlotLocksWithLookup(chapterID, sections, func(id int32) (int32, int32, bool) {
		secCfg, ok := cfg.GetSection(id)
		if !ok || secCfg == nil {
			return 0, 0, false
		}
		return secCfg.PlotLock, secCfg.Chapter, true
	})
}

func propagateSameChapterActivityPlotLocksWithLookup(
	chapterID int32,
	sections []*pb.ActivitySection,
	lookup func(id int32) (plotLock int32, chapter int32, ok bool),
) {
	if lookup == nil || len(sections) == 0 {
		return
	}
	byID := make(map[int32]*pb.ActivitySection, len(sections))
	for _, sec := range sections {
		if sec != nil && sec.ID > 0 {
			byID[sec.ID] = sec
		}
	}
	for iter := 0; iter < len(sections); iter++ {
		changed := false
		for _, sec := range sections {
			if sec == nil || sec.State == int32(model.SectionStateLock) {
				continue
			}
			plotLock, _, ok := lookup(sec.ID)
			if !ok || plotLock <= 0 {
				continue
			}
			target := byID[plotLock]
			if target == nil || target.State != int32(model.SectionStateLock) {
				continue
			}
			_, targetChapter, targetOK := lookup(plotLock)
			if !targetOK || (targetChapter != 0 && targetChapter != chapterID) {
				continue
			}
			target.State = int32(model.SectionStateUnlock)
			changed = true
		}
		if !changed {
			break
		}
	}
}

func (h *ActivityHandler) evaluateActivityUnlock(uid int32, conds, param1, param2 []int32, defaultUnlocked bool) bool {
	if len(conds) == 0 {
		return defaultUnlocked
	}
	flag := true
	for i, cond := range conds {
		var param []int32
		switch i {
		case 0:
			param = param1
		case 1:
			param = param2
		}
		switch cond {
		case 1:
			if len(param) > 0 && param[0] > 0 {
				p, ok := h.store.GetPlayer(uid)
				if !ok || p == nil || p.Level < param[0] {
					flag = false
				}
			}
		case 2:
			if len(param) >= 2 && param[1] > 0 {
				now := time.Now().Unix()
				if !(now > int64(param[0]) && now < int64(param[1])) {
					flag = false
				}
			}
		case 3:
			if len(param) > 0 && param[0] > 0 {
				rec, found := h.store.GetPlayerSection(uid, param[0])
				if !found || rec == nil || rec.State != model.SectionStatePass {
					flag = false
				}
			}
		case 4:
			if len(param) > 0 && param[0] > 0 {
				flag = false
			}
		}
	}
	return flag
}

func (h *ActivityHandler) buildUnchainedSections(uid int32, levels []int32) []*pb.ActivitySection {
	if len(levels) == 0 {
		return nil
	}
	out := make([]*pb.ActivitySection, 0, len(levels))
	prevPassed := true
	for _, secID := range levels {
		uCfg, hasCfg := h.cfg.GetUnchainedSection(secID)
		sec := &pb.ActivitySection{ID: secID}
		if rec, found := h.store.GetPlayerSection(uid, secID); found && rec != nil {
			sec.State = int32(rec.State)
			sec.Tasks = achievedStarIDs(rec)
			prevPassed = rec.State == model.SectionStatePass
		} else {
			unlocked := prevPassed
			if hasCfg && uCfg != nil && len(uCfg.UnlockCondition) > 0 {
				unlocked = h.evaluateActivityUnlock(uid, uCfg.UnlockCondition, uCfg.UnlockParam1, uCfg.UnlockParam2, prevPassed)
			}
			if unlocked {
				sec.State = int32(model.SectionStateUnlock)
			} else {
				sec.State = int32(model.SectionStateLock)
			}
			prevPassed = false
		}
		if sec.State == int32(model.SectionStateLock) && hasCfg && uCfg != nil && len(uCfg.UnlockCondition) > 0 {
			if h.evaluateActivityUnlock(uid, uCfg.UnlockCondition, uCfg.UnlockParam1, uCfg.UnlockParam2, false) {
				sec.State = int32(model.SectionStateUnlock)
			}
		}
		out = append(out, sec)
	}
	return out
}

func (h *ActivityHandler) buildBossSections(uid int32, levels []int32) []*pb.ActivitySection {
	if len(levels) == 0 {
		return nil
	}
	out := make([]*pb.ActivitySection, 0, len(levels))
	prevPassed := true
	for _, secID := range levels {
		bCfg, hasCfg := h.cfg.GetActivityBoss(secID)
		sec := &pb.ActivitySection{ID: secID, BossHP: 100, BossHPSet: true}
		if rec, found := h.store.GetPlayerSection(uid, secID); found && rec != nil {
			sec.State = int32(rec.State)
			sec.Tasks = achievedStarIDs(rec)
			if rec.HasBossHP {
				sec.BossHP = rec.BossHP
			} else if rec.State == model.SectionStatePass {
				sec.BossHP = 0
			}
			prevPassed = rec.State == model.SectionStatePass
		} else {
			unlocked := prevPassed
			if hasCfg && bCfg != nil && len(bCfg.UnlockCondition) > 0 {
				unlocked = h.evaluateActivityUnlock(uid, bCfg.UnlockCondition, bCfg.UnlockParam1, bCfg.UnlockParam2, prevPassed)
			}
			if unlocked {
				sec.State = int32(model.SectionStateUnlock)
			} else {
				sec.State = int32(model.SectionStateLock)
			}
			prevPassed = false
		}
		if sec.State == int32(model.SectionStateLock) && hasCfg && bCfg != nil && len(bCfg.UnlockCondition) > 0 {
			if h.evaluateActivityUnlock(uid, bCfg.UnlockCondition, bCfg.UnlockParam1, bCfg.UnlockParam2, false) {
				sec.State = int32(model.SectionStateUnlock)
			}
		}
		out = append(out, sec)
	}
	return out
}

// buildSpireSections 组装 ContinuousV（活动爬塔）关卡列表。
// 客户端 UILTActivityTowerCtrl 直接以组内 #activitySection 长度作已解锁最高层数，
// 因此只下发从第 1 层到当前最高已解锁层的连续前缀。
func (h *ActivityHandler) buildSpireSections(uid int32, levels []int32) []*pb.ActivitySection {
	if len(levels) == 0 {
		return nil
	}
	out := make([]*pb.ActivitySection, 0, len(levels))
	prevPassed := true
	for _, secID := range levels {
		if rec, found := h.store.GetPlayerSection(uid, secID); found && rec != nil {
			if rec.State == model.SectionStateLock && !prevPassed {
				break
			}
			st := int32(rec.State)
			if st == int32(model.SectionStateLock) && prevPassed {
				st = int32(model.SectionStateUnlock)
			}
			out = append(out, &pb.ActivitySection{
				ID:    secID,
				State: st,
				Tasks: achievedStarIDs(rec),
			})
			prevPassed = rec.State == model.SectionStatePass
			if !prevPassed {
				break
			}
			continue
		}
		if !prevPassed {
			break
		}
		out = append(out, &pb.ActivitySection{
			ID:    secID,
			State: int32(model.SectionStateUnlock),
		})
		break
	}
	return out
}

func (h *ActivityHandler) ticketBossSectionTimes(uid int32, tbCfg *config.TicketBossConfig, rec *model.PlayerSection) (remainTimes, buyTimes int32) {
	if tbCfg == nil {
		return -1, 0
	}
	buyTimes = h.store.PurchaseCount(uid, 0, tbCfg.ID)
	if tbCfg.IsLimited == 0 {
		return -1, buyTimes
	}
	var usedTimes int32
	if rec != nil {
		usedTimes = rec.UsedCount
		if usedTimes == 0 && rec.PassCount > 0 {
			usedTimes = rec.PassCount
		}
	}
	remain := tbCfg.MaxBattleNum + buyTimes - usedTimes
	if remain < 0 {
		remain = 0
	}
	return remain, buyTimes
}

func (h *ActivityHandler) buildTicketBossSections(uid int32, levels []int32) []*pb.ActivitySection {
	if len(levels) == 0 {
		return nil
	}
	out := make([]*pb.ActivitySection, 0, len(levels))
	prevPassed := true
	for _, secID := range levels {
		tbCfg, hasCfg := h.cfg.GetTicketBoss(secID)
		sec := &pb.ActivitySection{
			ID:          secID,
			Times:       -1,
			TimesSet:    true,
			BuyTimesSet: true,
		}
		var recPtr *model.PlayerSection
		if rec, found := h.store.GetPlayerSection(uid, secID); found && rec != nil {
			recPtr = rec
			sec.State = int32(rec.State)
			sec.Tasks = achievedStarIDs(rec)
			prevPassed = rec.State == model.SectionStatePass
		} else {
			unlocked := prevPassed
			if hasCfg && tbCfg != nil && len(tbCfg.UnlockCondition) > 0 {
				unlocked = h.evaluateActivityUnlock(uid, tbCfg.UnlockCondition, tbCfg.UnlockParam1, tbCfg.UnlockParam2, prevPassed)
			}
			if unlocked {
				sec.State = int32(model.SectionStateUnlock)
			} else {
				sec.State = int32(model.SectionStateLock)
			}
			prevPassed = false
		}
		if sec.State == int32(model.SectionStateLock) && hasCfg && tbCfg != nil && len(tbCfg.UnlockCondition) > 0 {
			if h.evaluateActivityUnlock(uid, tbCfg.UnlockCondition, tbCfg.UnlockParam1, tbCfg.UnlockParam2, false) {
				sec.State = int32(model.SectionStateUnlock)
			}
		}
		if hasCfg && tbCfg != nil {
			sec.Times, sec.BuyTimes = h.ticketBossSectionTimes(uid, tbCfg, recPtr)
		}
		out = append(out, sec)
	}
	return out
}

// achievedStarIDs 取存档里已达成的星条件 id（按存档顺序）。
//
// 客户端 GetCompleteSectionStarIds（client_dump/lua/Data/TimeEventChapterDataManager.lua:366-381）
// 直接把该列表当「已完成星星」，UILTChapterCtrl.lua:1749 用 starNum = #列表、
// :1830 用 starNum < 3 判三星，所以顺序与去重都要稳。
func achievedStarIDs(rec *model.PlayerSection) []int32 {
	if rec == nil || len(rec.Stars) == 0 {
		return nil
	}
	out := make([]int32, 0, len(rec.Stars))
	seen := make(map[int32]bool, len(rec.Stars))
	for _, st := range rec.Stars {
		if st == nil || !st.Achieved || st.StarID == 0 {
			continue
		}
		if seen[st.StarID] {
			continue
		}
		seen[st.StarID] = true
		out = append(out, st.StarID)
	}
	return out
}

// buildChests 组装章节宝箱（activitySectionGroup.chests）。
//
// TimeEventChapterDataManager.UpdateInfo 把 chests[z] 直接塞进
// mChapterInfos[id].chests[chestId]，客户端随后按 ChestInfo.state 渲染。
// 活动章（4501 等）不挂 ChapterData_Xls，ChapterChestIDsForChapter 通常为空
// ⇒ 下发空数组（nil 在客户端是 pairs 的 no-op，但显式空数组更明确）。
func (h *ActivityHandler) buildChests(uid int32, chapterID int32) []*pb.ActivityChestInfo {
	ids := h.cfg.ChapterChestIDsForChapter(chapterID)
	if len(ids) == 0 {
		return nil
	}
	progress, ok := h.store.GetPlayerChapter(uid, chapterID)
	out := make([]*pb.ActivityChestInfo, 0, len(ids))
	for _, chestID := range ids {
		def, has := h.cfg.GetChapterChest(chestID)
		if !has || def == nil {
			continue
		}
		state := int32(0)
		if ok && progress != nil {
			if cs, found := progress.Chests[chestID]; found && cs != nil && cs.IsClaimed {
				state = 2
			} else if progress.StarCount >= def.StarLevel {
				state = 1
			}
		}
		out = append(out, &pb.ActivityChestInfo{ChestID: chestID, State: state})
	}
	return out
}

// buildTasks 组装活动任务列表（taskType 0 = 每日、1 = 成就）。
//
// 进度取 store.TaskSnapshot 里同 id 的记录（缺失即 0/Doing，不写存档 ——
// 12003 是纯读接口）。MaxSchedule 取配表 parameter 末位（与客户端透传一致）。
func (h *ActivityHandler) buildTasks(uid int32, event *config.ActivityEventConfig, taskType int32) []*pb.ActivityTaskInfo {
	progress := h.taskProgressMap(uid)
	out := make([]*pb.ActivityTaskInfo, 0, 8)
	if event.TaskGroup == 0 {
		return out
	}
	group, ok := h.cfg.GetEventTaskGroup(event.TaskGroup)
	if !ok || group == nil {
		return out
	}
	for _, taskID := range group.ContainTask {
		taskCfg, has := h.cfg.GetEventTask(taskID)
		if !has || taskCfg == nil {
			// 上游数据缺口：配表 taskGroup 引用了不存在的 taskID，按客户端同口径跳过。
			continue
		}
		if taskCfg.TaskType != taskType {
			continue
		}
		info := &pb.ActivityTaskInfo{
			TaskID:      taskCfg.ID,
			MaxSchedule: maxScheduleOf(taskCfg),
			Type:        taskCfg.TaskType,
			Time:        taskCfg.Time,
			OpenTime:    0,
		}
		if p, found := progress[taskCfg.ID]; found && p != nil {
			info.CurSchedule = p.Cur
			info.State = p.State
			if p.Max > 0 {
				// 存档里的 Max 是任务系统自己的口径；活动任务以配表为准，
				// 但两者不一致时以「更大的」为准，绝不把玩家进度显示成超额。
				if p.Max > info.MaxSchedule {
					info.MaxSchedule = p.Max
				}
			}
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TaskID < out[j].TaskID })
	return out
}

// taskProgressMap 取玩家任务进度索引（无记录时返回空 map，不报错）。
func (h *ActivityHandler) taskProgressMap(uid int32) map[int32]*model.PlayerTaskProgress {
	list, _ := h.store.TaskSnapshot(uid)
	out := make(map[int32]*model.PlayerTaskProgress, len(list))
	for _, t := range list {
		if t == nil {
			continue
		}
		out[t.TaskID] = t
	}
	return out
}

// maxScheduleOf 取活动任务的达标次数：配表 parameter 的末位。
//
// 实测 EventtaskData_Xls 的 parameter 长度只有 2 或 3（无空参数），末位即目标值，
// 样本 8401 = [0,0,10] → 10、8407 = [1043,250] → 250。缺参数时回落 1。
func maxScheduleOf(taskCfg *config.EventTaskConfig) int32 {
	if taskCfg == nil || len(taskCfg.Parameter) == 0 {
		return 1
	}
	v := taskCfg.Parameter[len(taskCfg.Parameter)-1]
	if v <= 0 {
		return 1
	}
	return v
}

// ──────────────────────────────────────────────────────────────────────────────
// 12019 ActivityStoreList：活动商店货架列表
// ──────────────────────────────────────────────────────────────────────────────

// HandleActivityStoreList (MsgID: 12019) 返回活动商店货架列表。
//
// 空货架不崩：组列表为空或组内商品为空时返回空 Stores 数组。
func (h *ActivityHandler) HandleActivityStoreList(uid int32, req *pb.ActivityStoreList) *pb.ActivityStoreListS2C {
	groupIDs := req.GetGroupIds()
	stores := make([]*pb.Store, 0, len(groupIDs))
	seen := make(map[int32]bool, len(groupIDs))
	now := time.Now().Unix()

	for _, gid := range groupIDs {
		resolvedStores, event := h.resolveActivityStoreGroup(gid)
		if len(resolvedStores) == 0 {
			log.Printf("[ActivityStoreList] uid=%d 跳过不存在的活动商店分组 %d", uid, gid)
			continue
		}
		if event != nil && !h.cfg.ActivityOpenAt(event.ID, now) {
			continue
		}
		for _, storeCfg := range resolvedStores {
			if known, open := storage.ActivityStoreAccessAt(h.cfg, storeCfg.ID, now); known && !open {
				log.Printf("[ActivityStoreList] uid=%d 跳过已关闭活动商店 %d", uid, storeCfg.ID)
				continue
			}
			if seen[storeCfg.ID] {
				continue
			}
			seen[storeCfg.ID] = true
			startTime, endTime := storeCfg.StartTime, storeCfg.EndTime
			ownerEvent := event
			if ownerEvent == nil {
				ownerEvent, _ = h.cfg.ResolveEventForStore(storeCfg.ID)
			}
			if ownerEvent != nil {
				if schedule, ok := h.cfg.OperationSchedule("activity", ownerEvent.ID); ok {
					startTime, endTime = int32(schedule.StartTime), int32(schedule.EndTime)
				}
			}
			if endTime == 0 {
				endTime = 2147483647
			}
			// 构建 Store 结构（复用 pb.Store）
			goodsList := h.buildEventGoodsForStore(uid, storeCfg.ID)
			stores = append(stores, &pb.Store{
				ID:        storeCfg.ID,
				StartTime: startTime,
				EndTime:   endTime,
				GoodsList: goodsList,
			})
		}
	}

	return &pb.ActivityStoreListS2C{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Stores:    stores,
	}
}

func (h *ActivityHandler) resolveActivityStoreGroup(groupID int32) ([]*config.EventStoreConfig, *config.ActivityEventConfig) {
	if event, ok := h.cfg.GetActivityEvent(groupID); ok && event != nil {
		var stores []*config.EventStoreConfig
		for _, id := range h.cfg.ActivityStoreIDs(event.ID) {
			if store, ok := h.cfg.GetEventStore(id); ok && store != nil {
				stores = append(stores, store)
			}
		}
		return stores, event
	}
	if store, ok := h.cfg.GetEventStore(groupID); ok && store != nil {
		return []*config.EventStoreConfig{store}, nil
	}
	return nil, nil
}

// buildEventGoodsForStore 构建活动商店货架商品列表。
// 空货架不崩：无商品时返回空列表。
func (h *ActivityHandler) buildEventGoodsForStore(uid, storeID int32) []*pb.Goods {
	goodsCfg := h.cfg.EventStoreGoods(storeID)
	goods := make([]*pb.Goods, 0, len(goodsCfg))
	for _, g := range goodsCfg {
		if g == nil {
			continue
		}
		buyNum := int32(0)
		if h.store != nil && uid > 0 {
			buyNum = h.store.PurchaseCount(uid, storeID, g.ID)
		}
		goods = append(goods, &pb.Goods{
			ID:       g.ID,
			Position: int32(len(goods)), // 0 基
			BuyNum:   buyNum,
			Sort:     0,
			PayMent:  0,
		})
	}
	return goods
}

// ──────────────────────────────────────────────────────────────────────────────
// 12010 BuyActGoods：购买活动商品
// ──────────────────────────────────────────────────────────────────────────────

// HandleBuyActGoods (MsgID: 12010) 购买活动商品。
//
// fail-closed：未知商品/货币不足/超上限/前置页签未解锁返回非 0 错误码零扣费。
func (h *ActivityHandler) HandleBuyActGoods(uid int32, req *pb.BuyActGoods) *pb.BuyActGoodsS2C {
	// 1. 配表校验
	resolvedStores, event := h.resolveActivityStoreGroup(req.GetGroupId())
	var storeCfg *config.EventStoreConfig
	for _, candidate := range resolvedStores {
		if req.GetStoreId() == candidate.ID || (req.GetStoreId() == 0 && len(resolvedStores) == 1) {
			storeCfg = candidate
			break
		}
	}
	if storeCfg == nil {
		log.Printf("[BuyActGoods] uid=%d 购买失败：活动商店分组 %d 不存在", uid, req.GetGroupId())
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreGoodsUnavailable}
	}
	if event != nil && !h.cfg.ActivityOpenAt(event.ID, time.Now().Unix()) {
		return &pb.BuyActGoodsS2C{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}
	}
	if known, open := storage.ActivityStoreAccessAt(h.cfg, storeCfg.ID, time.Now().Unix()); known && !open {
		log.Printf("[BuyActGoods] uid=%d 购买失败：活动商店 %d 所属活动已关闭", uid, storeCfg.ID)
		return &pb.BuyActGoodsS2C{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}
	}

	// 1.5 前置页签买空解锁校验（UILTStoreCtrl.CheckStoreOpen unlockType==1/3）
	if !h.isActivityStoreTabUnlocked(uid, storeCfg, event) {
		log.Printf("[BuyActGoods] uid=%d 购买失败：活动商店 %d 前置页签有限商品尚未售罄 (unlockType=%d)",
			uid, storeCfg.ID, storeCfg.UnlockType)
		return &pb.BuyActGoodsS2C{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition)}
	}

	goodsCfg, ok := h.cfg.GetEventGoods(req.GetGoodID())
	if !ok || goodsCfg == nil {
		log.Printf("[BuyActGoods] uid=%d 购买失败：活动商品 %d 不存在", uid, req.GetGoodID())
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreGoodsUnavailable}
	}

	// 2. num 校验
	num := req.GetNum()
	if num == 0 {
		num = 1
	}
	if num < 0 {
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreBuyLimit}
	}

	// 3. 归属预检：校验 goodsID 是否属于当前 storeCfg.ID 合法货架（含多页签与混币商品）。
	// 异店/跨页签商品在任何扣减之前拒绝，零副作用。
	if !h.cfg.EventStoreHasGoods(storeCfg.ID, goodsCfg.ID) {
		log.Printf("[BuyActGoods] uid=%d 购买失败：商品 %d 不属于活动商店 %d", uid, goodsCfg.ID, storeCfg.ID)
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreGoodsUnavailable}
	}

	// 4. 定价校验（按商品自身 costId/costAmount，int64 宽类型防乘法溢出）
	if len(goodsCfg.CostID) != 1 || goodsCfg.CostID[0] <= 0 || len(goodsCfg.CostAmount) == 0 {
		log.Printf("[BuyActGoods] uid=%d 购买失败：商品 %d 无定价", uid, goodsCfg.ID)
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreGoodsUnavailable}
	}
	currencyID := goodsCfg.CostID[0]
	unitPrice := goodsCfg.CostAmount[0]
	cost64 := int64(unitPrice) * int64(num)
	if unitPrice < 0 || cost64 < 0 || cost64 > math.MaxInt32 {
		log.Printf("[BuyActGoods] uid=%d 购买失败：总价溢出 unitPrice=%d num=%d", uid, unitPrice, num)
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreBuyLimit}
	}
	cost := int32(cost64)

	// 5. 原子执行：货币/道具路由扣费 + 限购累加 + 单次 14 域发货 + 落盘（同一写锁，同生共死）。
	var rewardTotal int32
	if goodsCfg.ItemID > 0 && goodsCfg.ItemAmount > 0 {
		reward64 := int64(goodsCfg.ItemAmount) * int64(num)
		if reward64 <= 0 || reward64 > math.MaxInt32 {
			log.Printf("[BuyActGoods] uid=%d 购买失败：奖励数量溢出 itemAmount=%d num=%d", uid, goodsCfg.ItemAmount, num)
			return &pb.BuyActGoodsS2C{ErrorCode: errStoreBuyLimit}
		}
		rewardTotal = int32(reward64)
	}
	rewardID := goodsCfg.ItemID
	newBuyNum, rewards, res := h.store.BuyActivityGoodsWithRewardsAtomic(uid, storeCfg.ID, goodsCfg.ID, num, goodsCfg.Times, currencyID, unitPrice, rewardID, rewardTotal)
	switch res {
	case storage.BuyActivityGoodsNoCurrency:
		log.Printf("[BuyActGoods] uid=%d 购买失败：货币不足 need=%d(id=%d) have=%d",
			uid, cost, currencyID, h.store.CurrencyBalance(uid, currencyID))
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreNoCurrency}
	case storage.BuyActivityGoodsLimit:
		log.Printf("[BuyActGoods] uid=%d 购买失败：商品 %d 超出限购 num=%d times=%d",
			uid, goodsCfg.ID, num, goodsCfg.Times)
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreBuyLimit}
	case storage.BuyActivityGoodsOK:
	default:
		log.Printf("[BuyActGoods] uid=%d 购买失败：商品 %d 原子执行异常 res=%d", uid, goodsCfg.ID, res)
		return &pb.BuyActGoodsS2C{ErrorCode: errStoreGoodsUnavailable}
	}

	// 6. 回包奖励条目（由 BuyActivityGoodsWithRewardsAtomic 在锁内单次 14 域路由完成，不再二次补发）
	if rewards == nil {
		rewards = make([]*pb.Reward, 0, 1)
	}
	if len(rewards) == 0 && rewardID > 0 && rewardTotal > 0 {
		rw := &pb.Reward{DefId: proto.Int32(rewardID), Count: proto.Int32(rewardTotal), Type: proto.Int32(2)}
		if h.cfg != nil {
			if show, ok := h.cfg.GetItemShow(rewardID); ok && show != nil {
				if show.Type > 0 {
					rw.Type = proto.Int32(show.Type)
				}
				if show.Quality > 0 {
					rw.Quality = proto.Int32(show.Quality)
				}
			}
		}
		rewards = append(rewards, rw)
	}

	log.Printf("[BuyActGoods] uid=%d 购买成功 store=%d goods=%d num=%d 累计=%d 花费 %d(id=%d)",
		uid, storeCfg.ID, goodsCfg.ID, num, newBuyNum, cost, currencyID)

	// 8. 回包
	return &pb.BuyActGoodsS2C{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		StoreID:   storeCfg.ID,
		Num:       num,
		Goods: &pb.Goods{
			ID:       goodsCfg.ID,
			Position: req.GetPosition(),
			BuyNum:   newBuyNum,
			PayMent:  0,
		},
		HasStore: true,
		HasGoods: true,
		HasNum:   true,
		Rewards:  rewards,
	}
}

// isActivityStoreTabUnlocked 校验阶段活动商店前置页签解锁条件（对齐 UILTStoreCtrl.CheckStoreOpen）。
// unlockType == 1 或 3 时，要求所属活动序列中前一个页签的所有有限购商品（times > 0）全部售罄。
func (h *ActivityHandler) isActivityStoreTabUnlocked(uid int32, storeCfg *config.EventStoreConfig, event *config.ActivityEventConfig) bool {
	if storeCfg == nil || (storeCfg.UnlockType != 1 && storeCfg.UnlockType != 3) {
		return true
	}
	if h == nil || h.cfg == nil || h.store == nil {
		return false
	}
	var orderedStores []int32
	if event != nil {
		orderedStores = h.cfg.ActivityStoreIDs(event.ID)
	}
	if len(orderedStores) == 0 {
		_, orderedStores = h.cfg.ResolveEventForStore(storeCfg.ID)
	}
	prevStoreID := int32(0)
	for i, sid := range orderedStores {
		if sid == storeCfg.ID && i > 0 {
			prevStoreID = orderedStores[i-1]
			break
		}
	}
	if prevStoreID <= 0 {
		return true
	}
	for _, prevGoods := range h.cfg.EventStoreGoods(prevStoreID) {
		if prevGoods == nil || prevGoods.Times <= 0 {
			continue
		}
		if h.store.PurchaseCount(uid, prevStoreID, prevGoods.ID) < prevGoods.Times {
			return false
		}
	}
	return true
}

// ──────────────────────────────────────────────────────────────────────────────
// 12027 BuyTicketBossTimes：购买门票 BOSS 战次数
// ──────────────────────────────────────────────────────────────────────────────

// HandleBuyTicketBossTimes (MsgID: 12027) 购买门票 BOSS 战次数。
//
// fail-closed：未知关卡/超上限/货币不足返回非 0 错误码零扣费。
func (h *ActivityHandler) HandleBuyTicketBossTimes(uid int32, req *pb.BuyTicketBossTimes) *pb.BuyTicketBossTimesS2C {
	// 1. 配表校验
	ticketCfg, ok := h.cfg.GetTicketBoss(req.GetSectionId())
	if !ok || ticketCfg == nil {
		log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：门票 BOSS 战 %d 不存在", uid, req.GetSectionId())
		return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreGoodsUnavailable}
	}
	if known, open := storage.ActivitySectionAccessAt(
		h.cfg,
		req.GetSectionId(),
		req.GetType1(),
		time.Now().Unix(),
	); known && !open {
		log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：活动关卡 %d 已关闭", uid, req.GetSectionId())
		return &pb.BuyTicketBossTimesS2C{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_NotOpenTime)}
	}

	// 2. buyCount 校验
	buyCount := req.GetBuyCount()
	if buyCount == 0 {
		buyCount = 1
	}
	if buyCount < 0 {
		return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreBuyLimit}
	}

	// 3. maxBuyNum 校验（int64 防相加溢出）
	current := h.store.PurchaseCount(uid, 0, ticketCfg.ID) // storeID=0 表示门票战
	nextBuy64 := int64(current) + int64(buyCount)
	if nextBuy64 > math.MaxInt32 || (ticketCfg.MaxBuyNum > 0 && nextBuy64 > int64(ticketCfg.MaxBuyNum)) {
		log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：超出上限 current=%d buyCount=%d maxBuyNum=%d",
			uid, current, buyCount, ticketCfg.MaxBuyNum)
		return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreBuyLimit}
	}

	// 4. 定价校验（costNum 是阶梯价，取第一档；int64 防乘法溢出）
	if len(ticketCfg.CostNum) == 0 {
		log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：门票 %d 无定价", uid, ticketCfg.ID)
		return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreGoodsUnavailable}
	}
	currencyID := ticketCfg.CostItemID
	unitPrice := ticketCfg.CostNum[0]
	cost64 := int64(unitPrice) * int64(buyCount)
	if unitPrice < 0 || cost64 < 0 || cost64 > math.MaxInt32 {
		log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：总价溢出 unitPrice=%d buyCount=%d", uid, unitPrice, buyCount)
		return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreBuyLimit}
	}
	cost := int32(cost64)

	// 5. 扣款
	if cost > 0 {
		if !h.store.DeductCurrency(uid, currencyID, cost) {
			log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：货币不足 need=%d(id=%d) have=%d",
				uid, cost, currencyID, h.store.CurrencyBalance(uid, currencyID))
			return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreNoCurrency}
		}
	}

	// 6. 占位
	newBuyNum, cappedOK := h.store.TryAddPurchaseCount(uid, 0, ticketCfg.ID, buyCount, ticketCfg.MaxBuyNum)
	if !cappedOK {
		if cost > 0 {
			h.store.GrantRewards(uid, []*pb.Reward{{DefId: proto.Int32(currencyID), Count: proto.Int32(cost), Type: proto.Int32(2)}})
		}
		log.Printf("[BuyTicketBossTimes] uid=%d 购买失败：门票 %d 已达上限（已退 %d id=%d）",
			uid, ticketCfg.ID, cost, currencyID)
		return &pb.BuyTicketBossTimesS2C{ErrorCode: errStoreBuyLimit}
	}

	log.Printf("[BuyTicketBossTimes] uid=%d 购买成功 ticket=%d buyCount=%d 累计=%d 花费 %d(id=%d)",
		uid, ticketCfg.ID, buyCount, newBuyNum, cost, currencyID)

	rec, _ := h.store.GetPlayerSection(uid, ticketCfg.ID)
	remainTimes, _ := h.ticketBossSectionTimes(uid, ticketCfg, rec)

	// 7. 回包
	return &pb.BuyTicketBossTimesS2C{
		ErrorCode:   int32(pb.ErrorEnum_ErrorEnum_Success),
		Type1:       req.GetType1(),
		Type2:       req.GetType2(),
		Type3:       req.GetType3(),
		SectionId:   ticketCfg.ID,
		BattleTimes: remainTimes,
		BuyTimes:    newBuyNum,
		HasType1:    true,
		HasType2:    true,
		HasType3:    true,
		HasSection:  true,
		HasBattle:   true,
		HasBuy:      true,
	}
}
