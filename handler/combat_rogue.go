package handler

// ============================================================================
// M28 远途试炼（Rogue）服务端主流程（350000..350004, 350007, 350012, 350009）
// ============================================================================

import (
	"log"
	mathrand "math/rand"
	"sort"
	"time"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

const defaultRogueSquadID int32 = game.RogueDefaultSquadID

// RogueHandler 覆盖 M28 肉鸽协议。
type RogueHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewRogueHandler 构造肉鸽 handler。
func NewRogueHandler(store *storage.Store, cfg *config.ConfigManager) *RogueHandler {
	return &RogueHandler{store: store, cfg: cfg}
}

func (h *RogueHandler) rogueSquadID() int32 { return defaultRogueSquadID }

func (h *RogueHandler) ensureRogue(uid int32) (*model.RogueState, error) {
	st, ok := h.store.CombatSnapshot(uid)
	if !ok || st == nil || st.Rogue == nil {
		return nil, nil
	}
	return st.Rogue, nil
}

func (h *RogueHandler) withRogue(uid int32, fn func(r *model.RogueState) error) (*model.RogueState, error) {
	st, err := h.store.WithCombat(uid, func(_ *model.CombatState, p *model.Player) error {
		return fn(storage.EnsureRogueLocked(p))
	})
	if err != nil || st == nil {
		return nil, err
	}
	return st.Rogue, nil
}

func (h *RogueHandler) withRogueAndPlayer(uid int32, fn func(r *model.RogueState, p *model.Player) error) (*model.RogueState, error) {
	st, err := h.store.WithCombat(uid, func(_ *model.CombatState, p *model.Player) error {
		return fn(storage.EnsureRogueLocked(p), p)
	})
	if err != nil || st == nil {
		return nil, err
	}
	return st.Rogue, nil
}

// syncPlayerAndUnlocksLocked 在 WithCombat 持写锁内同步周重置、章节解锁、支援战姬解锁及 1802 积分余额。
func (h *RogueHandler) syncPlayerAndUnlocksLocked(uid int32, r *model.RogueState) {
	now := time.Unix(nowRogueUnix(), 0)
	crossed := game.RogueEnsureWeeklyState(h.cfg, r, now)
	g := h.cfg.RogueGlobal()
	if crossed {
		h.store.RogueResetItemBalanceLocked(uid, g.RoguePointCurrency)
	}
	r.RoguePoints = h.store.RogueCurrencyBalanceLocked(uid, g.RoguePointCurrency)
	game.RogueSyncChapterUnlocks(h.cfg, r)
	game.RogueSyncSupportUnlocks(h.cfg, r)
}

func rogueRewardSyncFromResult(before *syncSnapshot, store *storage.Store, uid int32, res *storage.GrantResult) *HandlerSync {
	sync := before.diff(store, uid)
	if res != nil && len(res.Equips) > 0 {
		for _, eq := range res.Equips {
			if eq != nil {
				sync.Equips = append(sync.Equips, equipToPb(eq))
			}
		}
	}
	return sync
}

// ---- PB 视图组装 ----

func (h *RogueHandler) chapterList(st *model.RogueState) []*pb.RogueChapter {
	ids := h.cfg.RogueChapterIDs()
	out := make([]*pb.RogueChapter, 0, len(ids))
	for _, id := range ids {
		status := game.RogueChapterLocked
		if ch, ok := h.cfg.RogueChapter(id); ok && ch != nil && ch.UnlockAfterClear == 0 {
			status = game.RogueChapterUnlocked
		}
		if st != nil && st.ChapterStatus != nil {
			if v, ok := st.ChapterStatus[id]; ok {
				status = v
			}
		}
		out = append(out, &pb.RogueChapter{ChapterID: id, Status: status})
	}
	return out
}

func toPbEventParams(in []*model.RogueEventParamState) []*pb.RogueEventParam {
	if len(in) == 0 {
		return nil
	}
	out := make([]*pb.RogueEventParam, 0, len(in))
	for _, p := range in {
		if p == nil {
			continue
		}
		ep := &pb.RogueEventParam{
			EventID:   p.EventID,
			ParamList: append([]int32(nil), p.ParamList...),
		}
		for _, b := range p.ParamBlessList {
			if b != nil {
				ep.ParamBlessList = append(ep.ParamBlessList, &pb.RogueBless{ID: b.ID, Type: b.Type})
			}
		}
		out = append(out, ep)
	}
	return out
}

func (h *RogueHandler) nodeOf(nodeID int32, st *model.RogueState) *pb.RogueNode {
	if nodeID <= 0 {
		return nil
	}
	if st != nil && st.CurNode != nil && st.CurNode.ID == nodeID {
		cn := st.CurNode
		n := &pb.RogueNode{
			ID:                cn.ID,
			NodeEventID:       cn.NodeEventID,
			GroupEventID:      cn.GroupEventID,
			GroupParams:       toPbEventParams(cn.GroupParams),
			FinishGroup:       append([]int32(nil), cn.FinishGroup...),
			BranchID:          cn.BranchID,
			FinishBranch:      append([]int32(nil), cn.FinishBranch...),
			GroupEventIsValid: cn.GroupEventIsValid,
		}
		for _, br := range cn.BranchEvents {
			if br == nil {
				continue
			}
			n.BranchEvents = append(n.BranchEvents, &pb.RogueBranchEvent{
				BranchID:      br.BranchID,
				GroupEventID:  br.GroupEventID,
				GroupParams:   toPbEventParams(br.GroupParams),
				FinishGroup:   append([]int32(nil), br.FinishGroup...),
				BranchIsValid: br.BranchIsValid,
			})
		}
		return n
	}
	cfgNode, ok := h.cfg.RogueNode(nodeID)
	if !ok || cfgNode == nil {
		return &pb.RogueNode{ID: nodeID}
	}
	return &pb.RogueNode{
		ID:                nodeID,
		NodeEventID:       cfgNode.CertainEventID,
		GroupEventIsValid: true,
	}
}

func (h *RogueHandler) sectionOf(secID int32, st *model.RogueState) *pb.RogueSection {
	if secID <= 0 {
		// UIRogueMainCtrl.lua:659 对 curSection.sectionId 无 nil 守卫，空闲局下发 sectionId=0 占位
		return &pb.RogueSection{SectionID: 0}
	}
	sec := &pb.RogueSection{SectionID: secID}
	if st != nil {
		sec.NodeList = append([]int32(nil), st.SectionNodes[secID]...)
		if st.CurSectionID == secID && st.CurNodeID > 0 {
			sec.CurNode = h.nodeOf(st.CurNodeID, st)
		}
	}
	return sec
}

func (h *RogueHandler) winSectionList(st *model.RogueState) []*pb.RogueSection {
	if st == nil || len(st.WinSections) == 0 {
		return nil
	}
	ids := append([]int32(nil), st.WinSections...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]*pb.RogueSection, 0, len(ids))
	for _, id := range ids {
		sec := &pb.RogueSection{SectionID: id}
		// 客户端 UIRogueSectionCtrl.ShowGrid 只处理 nodeList 1/2/3 个节点：
		// 已通小节必须带完整候选节点，否则整列空白。
		sec.NodeList = append([]int32(nil), st.SectionNodes[id]...)
		// ShowSectionCell 用 curNode.id 在 nodeList 中定位最后节点画连线，缺失则连线断裂。
		if chosen := winSectionChosenNode(st, id); chosen > 0 {
			sec.CurNode = &pb.RogueNode{ID: chosen}
		}
		out = append(out, sec)
	}
	return out
}

// winSectionChosenNode 返回已通小节实际选中的节点 id：
// 优先取持久化的 WinSectionNodes；老存档缺该字段时从 FinishedNodes ∩ SectionNodes[sectionID]
// 无损推导（该节只会选一个节点，命中的即是已选节点）。
func winSectionChosenNode(st *model.RogueState, sectionID int32) int32 {
	if st == nil || sectionID <= 0 {
		return 0
	}
	if chosen := st.WinSectionNodes[sectionID]; chosen > 0 {
		return chosen
	}
	for _, id := range st.SectionNodes[sectionID] {
		if containsInt32(st.FinishedNodes, id) {
			return id
		}
	}
	return 0
}

func rogueAGBeans(list []*model.RogueAGHP) []*pb.RogueAGBean {
	if len(list) == 0 {
		return nil
	}
	out := make([]*pb.RogueAGBean, 0, len(list))
	for _, a := range list {
		if a != nil {
			out = append(out, &pb.RogueAGBean{AgID: a.AgID, HP: a.HP})
		}
	}
	return out
}

func rogueBlessList(st *model.RogueState) []*pb.RogueBless {
	if st == nil || len(st.BlessList) == 0 {
		return nil
	}
	out := make([]*pb.RogueBless, 0, len(st.BlessList))
	for _, id := range st.BlessList {
		t := int32(0)
		if st.BlessTypes != nil {
			t = st.BlessTypes[id]
		}
		out = append(out, &pb.RogueBless{ID: id, Type: t})
	}
	return out
}

func (h *RogueHandler) chapterInfo(uid int32, st *model.RogueState) *pb.GetChapterInfoS2C {
	v := &pb.GetChapterInfoS2C{ErrorCode: int32(pb.Err_Success)}
	v.Chapters = h.chapterList(st)
	v.CurSection = &pb.RogueSection{SectionID: 0}
	if st == nil {
		v.RefreshTime = game.RogueNextWeeklyResetUnix(time.Unix(nowRogueUnix(), 0))
		defaultMulti := h.cfg.RogueGlobal().MultiRewardCount
		if defaultMulti <= 0 {
			defaultMulti = 6
		}
		v.MultiRewardTimes = defaultMulti
		return v
	}
	v.CurChapterID = st.CurChapterID
	v.CurSection = h.sectionOf(st.CurSectionID, st)
	v.RoguePoints = append([]int32(nil), st.ClaimedPoint...)
	v.RogueHandBooks = append([]int32(nil), st.ClaimedHandBook...)
	v.Ags = rogueAGBeans(st.Ags)
	v.Auto = st.Auto
	v.SupportAgs = append([]int32(nil), st.SupportAgs...)
	v.Buffs = append([]int32(nil), st.Buffs...)
	v.Cores = append([]int32(nil), st.Cores...)
	v.IsSetSupportAG = st.IsSetSupportAG
	v.WinSections = h.winSectionList(st)
	v.RefreshTime = st.RefreshTime
	if v.RefreshTime == 0 {
		v.RefreshTime = game.RogueNextWeeklyResetUnix(time.Unix(nowRogueUnix(), 0))
	}
	v.MultiRewardTimes = st.MultiRewardTimes
	v.CD = st.CD
	return v
}

// ---- 350000 GetChapterInfo ----

// finalizeRunLocked 在 WithCombat 持写锁内统一执行探索清算：清理局内运行态、清零 1803 肉鸽币、
// 清除 71 号队支援位，并在通关（cleared=true）时推进周常任务 103024（funType=102）。
func (h *RogueHandler) finalizeRunLocked(uid int32, r *model.RogueState, cleared bool, now time.Time) (settledChapter int32, runBless []*pb.RogueBless, runCores []int32, runPoints int32) {
	settledChapter, runBless, runCores, runPoints = game.RogueFinalizeRunClearOrQuit(h.cfg, r, cleared, now)
	g := h.cfg.RogueGlobal()
	h.store.RogueResetItemBalanceLocked(uid, g.RogueCurrency)
	h.store.RogueSetSquadAssistLocked(uid, h.rogueSquadID(), 0)
	if cleared && settledChapter > 0 {
		h.store.RecordTaskEventsLocked(uid, []storage.TaskEvent{{Key: storage.TaskCounterRogueClear, Delta: 1}})
	}
	return settledChapter, runBless, runCores, runPoints
}

func (h *RogueHandler) rogueBattleEnemyCount(battleID int32) int32 {
	if h.cfg == nil || battleID <= 0 {
		return 0
	}
	b, ok := h.cfg.GetBattle(battleID)
	if !ok || b == nil {
		return 0
	}
	var total int32
	for _, waveID := range b.EnemyWave {
		w, wok := h.cfg.GetEnemyWave(waveID)
		if !wok || w == nil {
			continue
		}
		for _, eid := range w.EnemyWaveInfo {
			if eid > 0 {
				total++
			}
		}
	}
	return total
}

// HandleGetChapterInfo 处理 350000：查询章节总览，幂等执行周跨刷新/章节与支援战姬解锁/老存档71号队补丁。
func (h *RogueHandler) HandleGetChapterInfo(uid int32, _ []byte) ([]byte, *HandlerSync) {
	before := takeSyncSnapshot(h.store, uid)
	st, err := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)
		// 老存档兼容：在 WithCombat 持写锁内幂等对齐 71 号队支援位（局内写回 SupportID，局外清空残留 assist）。
		h.store.RogueReconcileSquadAssistLocked(uid, h.rogueSquadID(), r)
		return nil
	})
	if err != nil {
		return pb.BuildGetChapterInfoS2C(&pb.GetChapterInfoS2C{ErrorCode: int32(pb.Err_ParamError)}), &HandlerSync{}
	}
	sync := before.diff(h.store, uid)
	return pb.BuildGetChapterInfoS2C(h.chapterInfo(uid, st)), sync
}

// squad71AssistSnapshot 返回玩家 71 号队当前 Assist 切片副本，用于检测 350003/350012 前后支援位是否变更。
func (h *RogueHandler) squad71AssistSnapshot(uid int32) []int32 {
	if h == nil || h.store == nil {
		return nil
	}
	f, ok := h.store.GetFormation(uid, h.rogueSquadID())
	if !ok || f == nil || len(f.Assist) == 0 {
		return nil
	}
	return append([]int32(nil), f.Assist...)
}

// BuildSquad71SyncPush 构造 1002 FormationName_S2C 尾推，将权威 71 号队（含 Assist）实时同步到客户端
// FormationDataManager.SetSquadData（work/device_lua_all/DataManager.lua:1224-1234）。
// 若玩家尚未创建 71 号队则返回 ok=false（不为未接触肉鸽的新号下发冗余推包）。
func (h *RogueHandler) BuildSquad71SyncPush(uid int32) (DomainPush, bool) {
	if h == nil || h.store == nil {
		return DomainPush{}, false
	}
	f, ok := h.store.GetFormation(uid, h.rogueSquadID())
	if !ok || f == nil {
		return DomainPush{}, false
	}
	body, err := pb.MarshalFormationNameRsp(int32(pb.Err_Success), squadToPb(f))
	if err != nil || len(body) == 0 {
		return DomainPush{}, false
	}
	return DomainPush{
		CmdID: int32(pb.CmdEnum_CmdEnum_FormationName),
		Body:  body,
	}, true
}

// ---- 350004 SetSupportAG ----

// HandleSetSupportAG 处理 350004 的无 Sync 兼容入口（供既有测试直接调用）。
func (h *RogueHandler) HandleSetSupportAG(uid int32, body []byte) []byte {
	rsp, _ := h.HandleSetSupportAGWithSync(uid, body)
	return rsp
}

// HandleSetSupportAGWithSync 处理 350004：校验开放等级/CD/章节与支援战姬解锁，开启新探索、
// 同步 71 号队支援位，并在重置 1803 肉鸽币时产出 10011 增量同步。
func (h *RogueHandler) HandleSetSupportAGWithSync(uid int32, body []byte) ([]byte, *HandlerSync) {
	reqSquad, supportID, chapterID, err := pb.SetSupportAGReq(body)
	if err != nil || supportID <= 0 || chapterID <= 0 {
		return pb.BuildSetSupportAGS2C(int32(pb.Err_ParamError)), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	now := time.Unix(nowRogueUnix(), 0)
	var bizErr int32

	_, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, p *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)

		if p.Level < g.OpenLevel {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		if r.CD > int32(now.Unix()) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_InRogueCDTime)
			return errRogueRejected
		}
		ch, chOk := h.cfg.RogueChapter(chapterID)
		if !chOk || ch == nil || r.ChapterStatus[chapterID] <= game.RogueChapterLocked {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		sup, supOk := h.cfg.RogueSupportAG(supportID)
		if !supOk || sup == nil || sup.BaseAg != 1 || !containsInt32(r.SupportAgs, supportID) {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}

		rnd := game.RogueNewRand(0)
		runSecs := game.RogueBuildRunSections(h.cfg, chapterID, rnd)
		if len(runSecs) == 0 {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}

		// 清空上局残留（若有）并开启新局
		h.store.RogueResetItemBalanceLocked(uid, g.RogueCurrency)
		r.CurChapterID = chapterID
		r.RunSectionIDs = runSecs
		r.CurSectionID = runSecs[0]
		r.CurNodeID = 0
		r.CurNode = nil
		r.FinishedNodes = nil
		r.WinSections = nil
		r.WinSectionNodes = nil
		r.BlessList = nil
		r.BlessTypes = make(map[int32]int32)
		r.RunCores = nil
		r.RunPoints = 0
		r.SupportID = supportID
		r.IsSetSupportAG = true
		r.SupportAGPendingUpgrade = false
		r.SupportUpgradeIDs = nil
		r.UpgradedSupportGroups = nil
		r.PendingBattle = nil
		r.Ags = nil
		r.RecoverStore = nil
		r.SectionNodes = map[int32][]int32{
			runSecs[0]: game.RogueGenerateSectionNodes(h.cfg, runSecs[0], rnd),
		}
		h.store.RogueSetSquadAssistLocked(uid, h.rogueSquadID(), supportID)
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildSetSupportAGS2C(bizErr), &HandlerSync{}
	}
	log.Printf("[ROGUE] 350004 uid=%d reqSquad=%d 开启章节 %d 支援战姬 %d", uid, reqSquad, chapterID, supportID)
	return pb.BuildSetSupportAGS2C(int32(pb.Err_Success)), before.diff(h.store, uid)
}

// ---- 350001 GetSectionInfo ----

// HandleGetSectionInfo 处理 350001：读取当前探索进度（节表/已通关节/支援进阶通知）。
func (h *RogueHandler) HandleGetSectionInfo(uid int32, body []byte) []byte {
	chapterID, err := pb.GetSectionInfoReq(body)
	if err != nil || chapterID <= 0 {
		return pb.BuildGetSectionInfoS2C(int32(pb.Err_ParamError), nil, nil, false, nil)
	}
	st, err := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)
		if r.CurChapterID == 0 || r.CurChapterID != chapterID {
			return errRogueRejected
		}
		if r.CurSectionID == 0 && len(r.RunSectionIDs) > 0 {
			r.CurSectionID = r.RunSectionIDs[0]
		}
		if r.CurSectionID > 0 && len(r.SectionNodes[r.CurSectionID]) == 0 {
			if r.SectionNodes == nil {
				r.SectionNodes = make(map[int32][]int32)
			}
			r.SectionNodes[r.CurSectionID] = game.RogueGenerateSectionNodes(h.cfg, r.CurSectionID, game.RogueNewRand(0))
		}
		return nil
	})
	if err != nil || st == nil {
		return pb.BuildGetSectionInfoS2C(int32(pb.Err_ParamError), nil, nil, false, nil)
	}
	return pb.BuildGetSectionInfoS2C(int32(pb.Err_Success),
		h.sectionOf(st.CurSectionID, st), h.winSectionList(st),
		st.SupportAGPendingUpgrade, st.SupportUpgradeIDs)
}

// ---- 350002 ConfirmNode ----

// HandleConfirmNode 处理 350002：选定当前小节候选节点之一并生成真实事件/分支候选。
func (h *RogueHandler) HandleConfirmNode(uid int32, body []byte) []byte {
	nodeID, err := pb.ConfirmNodeReq(body)
	if err != nil || nodeID <= 0 {
		return pb.BuildConfirmNodeS2C(int32(pb.Err_ParamError), nil)
	}
	var bizErr int32
	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		if r.CurChapterID <= 0 || r.CurSectionID <= 0 {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		if r.CurNode != nil && r.CurNode.ID > 0 {
			// 重登/重发幂等返回同节点（若与已选相同）
			if r.CurNode.ID == nodeID {
				return nil
			}
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		if !containsInt32(r.SectionNodes[r.CurSectionID], nodeID) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		if _, ok := h.cfg.RogueNode(nodeID); !ok {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		r.CurNodeID = nodeID
		coinBal := h.store.RogueCurrencyBalanceLocked(uid, h.cfg.RogueGlobal().RogueCurrency)
		r.CurNode = game.RogueBuildCurNodeStateWithCoin(h.cfg, r, nodeID, coinBal, game.RogueNewRand(0))
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildConfirmNodeS2C(bizErr, nil)
	}
	return pb.BuildConfirmNodeS2C(int32(pb.Err_Success), h.sectionOf(st.CurSectionID, st))
}

// ---- 350003 ConfirmEvent ----

// HandleConfirmEvent 处理 350003：18 种事件类型统一仲裁、多分支选择、支援进阶与通关结算。
func (h *RogueHandler) HandleConfirmEvent(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.ConfirmEventReq(body)
	if err != nil {
		return pb.BuildConfirmEventFullS2C(&pb.ConfirmEventBody{ErrorCode: int32(pb.Err_ParamError)}), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	now := time.Unix(nowRogueUnix(), 0)
	rnd := game.RogueNewRand(0)

	var (
		bizErr       int32
		enhanced     *pb.RogueBlessEnhancedBean
		rewardGroups []*pb.RogueRewardGroup
		settleInfo   *pb.RogueSettleInfo
		grantRes     *storage.GrantResult
		showRecover  bool
	)

	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)

		// A. 支援战姬 3 祝福进阶三选一确认
		if req.SupportAgEvent {
			if !r.SupportAGPendingUpgrade || !containsInt32(r.SupportUpgradeIDs, req.Param) {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			r.SupportID = req.Param
			r.SupportAGPendingUpgrade = false
			r.SupportUpgradeIDs = nil
			h.store.RogueSetSquadAssistLocked(uid, h.rogueSquadID(), req.Param)
			if r.CurNode != nil && isCurNodeAllFinished(h.cfg, r.CurNode) {
				if completed := game.RogueAdvanceNodeOrSection(h.cfg, r, rnd); completed {
					chID, blesses, cores, pts := h.finalizeRunLocked(uid, r, true, now)
					settleInfo = &pb.RogueSettleInfo{
						ChapterInfo:   h.chapterInfo(uid, r),
						ChapterID:     chID,
						BlessList:     blesses,
						IncreaseCores: cores,
						Point:         pts,
					}
				}
			}
			return nil
		}

		if r.CurChapterID <= 0 || r.CurNode == nil || r.CurNode.ID <= 0 {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		eg, egOk := h.cfg.RogueEventGroup(r.CurNode.NodeEventID)
		if !egOk || eg == nil {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}

		// B. 单选分支先行锁定 branchId（UIRogueEventDetailsCtrl.lua:180-187）
		if eg.EventType != 1 && req.BranchID > 0 && req.BranchGroupID == 0 && !req.StopEvent {
			br := findRogueBranch(r.CurNode, req.BranchID)
			if br == nil || !br.BranchIsValid {
				bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
				return errRogueRejected
			}
			r.CurNode.BranchID = req.BranchID
			return nil
		}

		// 定位待执行事件
		var targetEvID int32
		var paramState *model.RogueEventParamState
		var branch *model.RogueBranchState
		if eg.EventType == 1 {
			if !r.CurNode.GroupEventIsValid {
				bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
				return errRogueRejected
			}
			targetEvID = req.GroupEventID
			if targetEvID <= 0 && len(r.CurNode.GroupParams) > 0 {
				targetEvID = r.CurNode.GroupParams[0].EventID
			}
			if containsInt32(r.CurNode.FinishGroup, targetEvID) {
				bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
				return errRogueRejected
			}
			paramState = findEventParam(r.CurNode.GroupParams, targetEvID)
		} else {
			brID := req.BranchID
			if brID <= 0 {
				brID = r.CurNode.BranchID
			}
			branch = findRogueBranch(r.CurNode, brID)
			if branch == nil || !branch.BranchIsValid {
				bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
				return errRogueRejected
			}
			r.CurNode.BranchID = brID
			targetEvID = req.BranchGroupID
			if targetEvID <= 0 && len(branch.GroupParams) > 0 {
				targetEvID = branch.GroupParams[0].EventID
			}
			if containsInt32(branch.FinishGroup, targetEvID) {
				bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
				return errRogueRejected
			}
			paramState = findEventParam(branch.GroupParams, targetEvID)
		}
		if paramState == nil {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		evCfg, evOk := h.cfg.RogueEvent(targetEvID)
		if !evOk || evCfg == nil {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}

		// 执行 18 种 eventType 权威业务
		finishThisEvent := true
		finishWholeMultiHub := false
		switch evCfg.EventType {
		case 1, 2, 3: // 战斗事件：不在这里结算，等 2002->6001->6021->350012
			finishThisEvent = false

		case 4: // GetBless
			if len(paramState.ParamList) > 0 && !containsInt32(paramState.ParamList, req.Param) {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			if req.Param > 0 {
				game.RogueGrantBlessToRun(h.cfg, r, req.Param)
			}

		case 5: // GetQiWu
			if len(paramState.ParamList) > 0 && !containsInt32(paramState.ParamList, req.Param) {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			if req.Param > 0 {
				bonusCoin := game.RogueGrantCoreToRun(h.cfg, r, req.Param)
				if bonusCoin > 0 {
					h.store.RogueAddItemLockedNoSave(uid, g.RogueCurrency, bonusCoin)
				}
			}

		case 6: // AbandonBless（严格校验候选，禁止空参或越星丢弃）
			if req.Param <= 0 || len(paramState.ParamBlessList) == 0 || !blessListContains(paramState.ParamBlessList, req.Param) {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			game.RogueRemoveBlessFromRun(r, req.Param)

		case 7: // AbandonQiWu（严格校验候选，无奇物禁止跳过）
			if req.Param <= 0 || len(paramState.ParamList) == 0 || !containsInt32(paramState.ParamList, req.Param) {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			game.RogueRemoveCoreFromRun(r, req.Param)

		case 8: // GetRogueConst（获得肉鸽币 1803）
			if len(evCfg.EventParm1) > 0 && evCfg.EventParm1[0] > 0 {
				h.store.RogueAddItemLockedNoSave(uid, g.RogueCurrency, evCfg.EventParm1[0])
			}

		case 9: // AbandonRogueConst（失去肉鸽币 1803，余额不足严格拒回 320001）
			if len(evCfg.EventParm1) > 0 && evCfg.EventParm1[0] > 0 {
				cost := evCfg.EventParm1[0]
				if !h.store.RogueDeductCurrencyLocked(uid, g.RogueCurrency, cost) {
					bizErr = int32(pb.ErrorEnum_ErrorEnum_RogueCoinNotEnough)
					return errRogueRejected
				}
			}

		case 10: // UpBless（严格校验候选）
			if req.Param <= 0 || len(paramState.ParamBlessList) == 0 || !blessListContains(paramState.ParamBlessList, req.Param) {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			enhanced = game.RogueUpgradeBlessByEvent(h.cfg, r, req.Param)

		case 11: // UpBlessStore（进入商店后通过 350007 升级，点返回传 stopEvent=true 结束）
			if !req.StopEvent {
				finishThisEvent = false
			}

		case 12: // LossHP
			if len(evCfg.EventParm1) > 0 && evCfg.EventParm1[0] > 0 {
				squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
				game.RogueApplyLossHP(r, squadAGs, evCfg.EventParm1[0])
			}

		case 13: // RecoverHP
			if len(evCfg.EventParm1) > 0 && evCfg.EventParm1[0] > 0 {
				squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
				game.RogueApplyRecoverHP(r, squadAGs, evCfg.EventParm1[0])
			}

		case 14: // SoldBless（空 paramList 打开售卖界面并返回当前可售 blessList；带 paramList 去重售卖并留在界面；传 stopEvent=true 结束）
			if !req.StopEvent {
				finishThisEvent = false
				if len(req.ParamList) > 0 {
					seen := make(map[int32]bool, len(req.ParamList))
					soldIDs := make([]int32, 0, len(req.ParamList))
					for _, bid := range req.ParamList {
						if bid <= 0 || seen[bid] {
							continue
						}
						seen[bid] = true
						if containsInt32(r.BlessList, bid) {
							soldIDs = append(soldIDs, bid)
						}
					}
					if len(soldIDs) == 0 {
						bizErr = int32(pb.Err_ParamError)
						return errRogueRejected
					}
					refund := game.RogueBlessRefundCoin(h.cfg, evCfg, soldIDs)
					for _, bid := range soldIDs {
						game.RogueRemoveBlessFromRun(r, bid)
					}
					if refund > 0 {
						h.store.RogueAddItemLockedNoSave(uid, g.RogueCurrency, refund)
					}
				}
			}

		case 15: // GetReward（消耗体力领奖，含多倍领奖与体力消耗任务记账）
			if !req.StopEvent {
				costCurrency := int32(pb.CoinStrength)
				costAmount := int32(90)
				if len(evCfg.EventParm2) >= 1 && evCfg.EventParm2[0] > 0 {
					costCurrency = evCfg.EventParm2[0]
				}
				if len(evCfg.EventParm2) >= 2 && evCfg.EventParm2[1] > 0 {
					costAmount = evCfg.EventParm2[1]
				}
				if !h.store.RogueDeductCurrencyLocked(uid, costCurrency, costAmount) {
					bizErr = int32(pb.ErrorEnum_ErrorEnum_NoPower)
					return errRogueRejected
				}
				h.store.RecordCurrencySpendTaskLocked(uid, costCurrency, costAmount)
				baseRewards := h.rollRogueRewardPools(evCfg.EventParm1, rnd)
				rewardGroups = append(rewardGroups, &pb.RogueRewardGroup{IsTimes: false, Rewards: baseRewards})
				allRewards := append([]*pb.Reward(nil), baseRewards...)
				if r.MultiRewardTimes > 0 {
					r.MultiRewardTimes--
					// RogueconfigData_Xls[6] multiRewardTimes=3 表示超额奖励总倍率（1 份基础 + (multiRewardTimes-1) 份额外超额）。
					extraRolls := g.MultiRewardTimes - 1
					if extraRolls < 1 {
						extraRolls = 1
					}
					var bonusRaw []*pb.Reward
					for rollIdx := int32(0); rollIdx < extraRolls; rollIdx++ {
						bonusRaw = append(bonusRaw, h.rollRogueRewardPools(evCfg.EventParm1, rnd)...)
					}
					bonusRewards := mergeRogueRewardsByDefID(bonusRaw)
					rewardGroups = append(rewardGroups, &pb.RogueRewardGroup{IsTimes: true, Rewards: bonusRewards})
					allRewards = append(allRewards, bonusRewards...)
				}
				grantRes = h.store.RogueGrantRewardsLocked(h.cfg, uid, allRewards)
			}

		case 16: // RecoverStore（激活局内恢复商店，不立即结束）
			if !req.StopEvent {
				finishThisEvent = false
				r.CurNode.InRecoverStore = true
				squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
				r.RecoverStore = game.RogueBuildRecoverTeamList(r, squadAGs)
				showRecover = true
			} else {
				r.CurNode.InRecoverStore = false
			}

		case 17: // Exit（通关结算）
			chID, blesses, cores, pts := h.finalizeRunLocked(uid, r, true, now)
			settleInfo = &pb.RogueSettleInfo{
				ChapterInfo:   h.chapterInfo(uid, r),
				ChapterID:     chID,
				BlessList:     blesses,
				IncreaseCores: cores,
				Point:         pts,
			}
			return nil

		case 18: // Nothing
			if eg.EventType == 3 {
				finishWholeMultiHub = true
			}
		}

		if !finishThisEvent {
			return nil
		}

		if eg.EventType == 1 {
			r.CurNode.FinishGroup = appendUniqueInt32(r.CurNode.FinishGroup, targetEvID)
			if isGroupParamsDone(r.CurNode.GroupParams, r.CurNode.FinishGroup) {
				h.grantNodeGroupPointsAndCoinsLocked(uid, r, eg, 0)
				if !r.SupportAGPendingUpgrade {
					if completed := game.RogueAdvanceNodeOrSection(h.cfg, r, rnd); completed {
						chID, blesses, cores, pts := h.finalizeRunLocked(uid, r, true, now)
						settleInfo = &pb.RogueSettleInfo{
							ChapterInfo:   h.chapterInfo(uid, r),
							ChapterID:     chID,
							BlessList:     blesses,
							IncreaseCores: cores,
							Point:         pts,
						}
					}
				}
			}
			return nil
		}

		// 分支事件（eventType 2 单选分支 / eventType 3 多选多分支商店枢纽）
		branch.FinishGroup = appendUniqueInt32(branch.FinishGroup, targetEvID)
		if isGroupParamsDone(branch.GroupParams, branch.FinishGroup) {
			r.CurNode.FinishBranch = appendUniqueInt32(r.CurNode.FinishBranch, branch.GroupParams[0].EventID)
			branch.BranchIsValid = false
			if eg.EventType == 2 || finishWholeMultiHub {
				h.grantNodeGroupPointsAndCoinsLocked(uid, r, eg, 0)
				if !r.SupportAGPendingUpgrade {
					if completed := game.RogueAdvanceNodeOrSection(h.cfg, r, rnd); completed {
						chID, blesses, cores, pts := h.finalizeRunLocked(uid, r, true, now)
						settleInfo = &pb.RogueSettleInfo{
							ChapterInfo:   h.chapterInfo(uid, r),
							ChapterID:     chID,
							BlessList:     blesses,
							IncreaseCores: cores,
							Point:         pts,
						}
					}
				}
			}
			// 注：eventType == 3 商店多分支枢纽留在节点期间绝不可将 r.CurNode.BranchID 重置为 0，
			// 否则客户端 DataManager.OnConfirmEventCallback -> RogueDataManager.OnConfirmEvent:119
			// 以 Lua 1-index 访问 branchEvents[0] 会触发 nil 索引崩溃。
		}
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildConfirmEventFullS2C(&pb.ConfirmEventBody{ErrorCode: bizErr}), &HandlerSync{}
	}

	sync := rogueRewardSyncFromResult(before, h.store, uid, grantRes)
	out := &pb.ConfirmEventBody{
		ErrorCode:      int32(pb.Err_Success),
		CurSection:     h.sectionOf(st.CurSectionID, st),
		WinSections:    h.winSectionList(st),
		BlessList:      rogueBlessList(st),
		Enhanced:       enhanced,
		SupportAgEvent: st.SupportAGPendingUpgrade,
		EnhancedIDList: append([]int32(nil), st.SupportUpgradeIDs...),
		SettleInfo:     settleInfo,
		RewardGroups:   rewardGroups,
	}
	if showRecover || len(st.RecoverStore) > 0 {
		out.RecoverStore = rogueAGBeans(st.RecoverStore)
	}
	return pb.BuildConfirmEventFullS2C(out), sync
}

func (h *RogueHandler) grantNodeGroupPointsAndCoinsLocked(uid int32, r *model.RogueState, eg *config.RogueEventGroupConfig, extraCoin int32) (addedCoin int32) {
	g := h.cfg.RogueGlobal()
	if eg != nil && eg.EventPoint > 0 {
		curPt := h.store.RogueCurrencyBalanceLocked(uid, g.RoguePointCurrency)
		addPt := eg.EventPoint
		if g.PointMax > 0 && curPt+addPt > g.PointMax {
			addPt = g.PointMax - curPt
		}
		if addPt > 0 {
			h.store.RogueAddItemLockedNoSave(uid, g.RoguePointCurrency, addPt)
		}
		r.RoguePoints = h.store.RogueCurrencyBalanceLocked(uid, g.RoguePointCurrency)
		r.RunPoints += eg.EventPoint
	}
	coin := extraCoin
	if eg != nil && eg.EventCoin > 0 {
		coin += eg.EventCoin
	}
	if coin > 0 {
		h.store.RogueAddItemLockedNoSave(uid, g.RogueCurrency, coin)
	}
	return coin
}

func mergeRogueRewardsByDefID(in []*pb.Reward) []*pb.Reward {
	return mergeRewardsByDefID(in, false)
}

func (h *RogueHandler) rollRogueRewardPools(poolIDs []int32, rnd *mathrand.Rand) []*pb.Reward {
	if rnd == nil {
		rnd = game.RogueNewRand(0)
	}
	var out []*pb.Reward
	for _, poolID := range poolIDs {
		if fixedRows, isFixed := h.cfg.FixedRewardPoolRows(poolID); isFixed {
			for _, row := range fixedRows {
				if row != nil && row.RewardID > 0 && row.RewardValue > 0 {
					out = append(out, &pb.Reward{
						DefId: agInt32(row.RewardID),
						Count: agInt32(row.RewardValue),
					})
				}
			}
			continue
		}
		if row, ok := h.cfg.RollRewardPool(poolID, rnd); ok && row != nil && row.RewardID > 0 && row.RewardValue > 0 {
			out = append(out, &pb.Reward{
				DefId: agInt32(row.RewardID),
				Count: agInt32(row.RewardValue),
			})
		}
	}
	return out
}

// ---- 350007 BlessEnhanced ----

func (h *RogueHandler) isInUpBlessStoreNode(r *model.RogueState) bool {
	if r == nil || r.CurChapterID <= 0 || r.CurNode == nil {
		return false
	}
	eg, ok := h.cfg.RogueEventGroup(r.CurNode.NodeEventID)
	if !ok || eg == nil {
		return false
	}
	if eg.EventType == 1 {
		for _, p := range r.CurNode.GroupParams {
			if p == nil || containsInt32(r.CurNode.FinishGroup, p.EventID) {
				continue
			}
			if ev, ok := h.cfg.RogueEvent(p.EventID); ok && ev != nil && ev.EventType == 11 {
				return true
			}
		}
		return false
	}
	if r.CurNode.BranchID > 0 {
		br := findRogueBranch(r.CurNode, r.CurNode.BranchID)
		if br == nil || !br.BranchIsValid {
			return false
		}
		for _, p := range br.GroupParams {
			if p == nil || containsInt32(br.FinishGroup, p.EventID) {
				continue
			}
			if ev, ok := h.cfg.RogueEvent(p.EventID); ok && ev != nil && ev.EventType == 11 {
				return true
			}
		}
		return false
	}
	for _, br := range r.CurNode.BranchEvents {
		if br == nil || !br.BranchIsValid {
			continue
		}
		for _, p := range br.GroupParams {
			if p == nil || containsInt32(br.FinishGroup, p.EventID) {
				continue
			}
			if ev, ok := h.cfg.RogueEvent(p.EventID); ok && ev != nil && ev.EventType == 11 {
				return true
			}
		}
	}
	return false
}

// HandleBlessEnhanced 处理 350007：祝福强化商店（须处于 eventType=11 UpBlessStore 节点）扣除 1803 肉鸽币并升级/重随祝福。
func (h *RogueHandler) HandleBlessEnhanced(uid int32, body []byte) ([]byte, *HandlerSync) {
	blessID, change, err := pb.BlessEnhancedReq(body)
	if err != nil || blessID <= 0 {
		return pb.BuildBlessEnhancedS2C(int32(pb.Err_ParamError), nil, nil), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	rnd := game.RogueNewRand(0)
	var (
		bizErr int32
		bean   *pb.RogueBlessEnhancedBean
	)
	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		if r.CurChapterID <= 0 {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		if !h.isInUpBlessStoreNode(r) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		cost, cand, ok := game.RogueShopUpgradeBless(h.cfg, r, blessID, change, rnd)
		if !ok || cand == nil {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		if cost > 0 && !h.store.RogueDeductCurrencyLocked(uid, g.RogueCurrency, cost) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_RogueCoinNotEnough)
			return errRogueRejected
		}
		if r.BlessTypes == nil {
			r.BlessTypes = make(map[int32]int32)
		}
		r.BlessTypes[blessID] = cand.AfterType
		bean = cand
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildBlessEnhancedS2C(bizErr, nil, rogueBlessList(st)), &HandlerSync{}
	}
	return pb.BuildBlessEnhancedS2C(int32(pb.Err_Success), bean, rogueBlessList(st)), before.diff(h.store, uid)
}

// ---- 350012 RogueBattleSettle ----

// HandleRogueBattleSettle 处理 350012：消费 6021 写入的真实战果与残血百分比，胜利加点/加币并推进节点或战后祝福，失败保留残血不推进。
func (h *RogueHandler) HandleRogueBattleSettle(uid int32, _ []byte) ([]byte, *HandlerSync) {
	sessSectionID, _, hasSess, alreadySettled := h.store.ClaimActiveBattleSessionForSettle(uid)
	if alreadySettled {
		log.Printf("[ROGUE] 350012 uid=%d 战斗会话已结算，拒绝重放", uid)
		return pb.BuildRogueBattleSettleS2C(int32(pb.Err_ParamError), nil, nil, nil, false, nil, 0), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	rnd := game.RogueNewRand(0)
	now := time.Unix(nowRogueUnix(), 0)

	var (
		isWin        bool
		rogueCoin    int32
		demage       []*pb.DemageInfo
		finalizedRun bool
	)

	sectionID := int32(0)
	if hasSess {
		sectionID = sessSectionID
	}
	wonLegacy := false
	var fallbackDmg []model.BattleDamageRecord
	if sectionID != 0 {
		if _, ok := h.store.ConsumeLastWonBattle(uid, sectionID); ok {
			wonLegacy = true
		}
		fallbackDmg = h.store.BattleDamageRecords(uid, sectionID)
	}

	st, err := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)

		var outcome *model.RogueBattleOutcome
		if r.PendingBattle != nil {
			outcome = r.PendingBattle
			r.PendingBattle = nil
		}

		// 既无活跃战斗会话、也无 6021 写入的待结算战果：严格拒绝，不返回空 Success。
		if !hasSess && outcome == nil {
			return errRogueRejected
		}

		if outcome != nil {
			isWin = outcome.IsWin
			if len(outcome.Ags) > 0 {
				mergeRogueAGHP(r, outcome.Ags)
			}
			if len(outcome.Damage) > 0 {
				demage = settleDemageInfo(outcome.Damage...)
			} else if len(fallbackDmg) > 0 {
				demage = settleDemageInfo(fallbackDmg...)
			}
		} else {
			isWin = wonLegacy
			if len(fallbackDmg) > 0 {
				demage = settleDemageInfo(fallbackDmg...)
			}
		}

		if !isWin {
			// 失败：保留残血与当前节点不推进（战姬阵亡置 0 已合并入 r.Ags）
			return nil
		}

		// 胜利：核对当前活动战斗事件并推进周常击杀任务 103025（funType=103）
		activeEvID, activeBattleID, hasBattleEv := game.RogueActiveBattleEventID(h.cfg, r)
		kills := h.store.BattleEnemyKillsLocked(uid, sectionID)
		if kills <= 0 {
			bid := activeBattleID
			if outcome != nil && outcome.BattleID > 0 {
				bid = outcome.BattleID
			}
			kills = h.rogueBattleEnemyCount(bid)
		}
		if kills > 0 {
			h.store.RecordTaskEventsLocked(uid, []storage.TaskEvent{{Key: storage.TaskCounterRogueEnemyKill, Delta: kills}})
		}

		if !hasBattleEv {
			// 若是外层旧测未经过 ConfirmNode 直接进入结算的兼容路径，推进当前节
			if r.CurSectionID > 0 {
				if game.RogueAdvanceNodeOrSection(h.cfg, r, rnd) {
					h.finalizeRunLocked(uid, r, true, now)
					finalizedRun = true
				}
			}
			return nil
		}

		evCfg, _ := h.cfg.RogueEvent(activeEvID)
		var coinFromEvent int32
		if evCfg != nil && len(evCfg.EventParm3) > 0 && evCfg.EventParm3[0] > 0 {
			coinFromEvent = evCfg.EventParm3[0]
		}
		eg, _ := h.cfg.RogueEventGroup(r.CurNode.NodeEventID)
		rogueCoin = h.grantNodeGroupPointsAndCoinsLocked(uid, r, eg, coinFromEvent)

		// 标记该战斗事件已完成；若同节点后续仍有战后事件（如 GetBless）则停留在当前节点
		if eg != nil && eg.EventType == 1 {
			r.CurNode.FinishGroup = appendUniqueInt32(r.CurNode.FinishGroup, activeEvID)
			if isGroupParamsDone(r.CurNode.GroupParams, r.CurNode.FinishGroup) && !r.SupportAGPendingUpgrade {
				if game.RogueAdvanceNodeOrSection(h.cfg, r, rnd) {
					h.finalizeRunLocked(uid, r, true, now)
					finalizedRun = true
				}
			}
		} else if eg != nil {
			br := findRogueBranch(r.CurNode, r.CurNode.BranchID)
			if br != nil {
				br.FinishGroup = appendUniqueInt32(br.FinishGroup, activeEvID)
				if isGroupParamsDone(br.GroupParams, br.FinishGroup) {
					r.CurNode.FinishBranch = appendUniqueInt32(r.CurNode.FinishBranch, br.GroupParams[0].EventID)
					br.BranchIsValid = false
					if eg.EventType == 2 && !r.SupportAGPendingUpgrade {
						if game.RogueAdvanceNodeOrSection(h.cfg, r, rnd) {
							h.finalizeRunLocked(uid, r, true, now)
							finalizedRun = true
						}
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return pb.BuildRogueBattleSettleS2C(int32(pb.Err_ParamError), nil, nil, nil, false, nil, 0), &HandlerSync{}
	}
	sync := before.diff(h.store, uid)
	if finalizedRun {
		coinID := h.cfg.RogueGlobal().RogueCurrency
		if coinID > 0 {
			ts := pb.NextSyncUpdateTimeMS()
			hasCurr := false
			for _, cr := range sync.Currency {
				if cr != nil && cr.DefID == coinID {
					cr.Count = 0
					cr.UpdateTime = ts
					hasCurr = true
				}
			}
			if !hasCurr && pb.AllowedCurrencyID(coinID) {
				sync.Currency = append(sync.Currency, &pb.PlayerChangeReward{
					DefID:      coinID,
					Count:      0,
					UpdateTime: ts,
				})
			}
			hasItem := false
			for i := range sync.Items {
				if sync.Items[i].ID == coinID {
					sync.Items[i].Count = 0
					sync.Items[i].UpdateTime = ts
					hasItem = true
				}
			}
			if !hasItem {
				sync.Items = append(sync.Items, pb.PlayerChangeItem{
					ID:         coinID,
					Count:      0,
					UpdateTime: ts,
				})
			}
		}
	}
	return pb.BuildRogueBattleSettleS2C(int32(pb.Err_Success), h.sectionOf(st.CurSectionID, st),
		h.winSectionList(st), rogueAGBeans(st.Ags), isWin, demage, rogueCoin), sync
}

func mergeRogueAGHP(r *model.RogueState, updates []*model.RogueAGHP) {
	if r == nil || len(updates) == 0 {
		return
	}
	idx := make(map[int32]*model.RogueAGHP, len(r.Ags))
	for _, a := range r.Ags {
		if a != nil {
			idx[a.AgID] = a
		}
	}
	for _, u := range updates {
		if u == nil || u.AgID <= 0 {
			continue
		}
		hp := u.HP
		if hp < 0 {
			hp = 0
		} else if hp > 100 {
			hp = 100
		}
		if cur := idx[u.AgID]; cur != nil {
			cur.HP = hp
		} else {
			entry := &model.RogueAGHP{AgID: u.AgID, HP: hp}
			r.Ags = append(r.Ags, entry)
			idx[u.AgID] = entry
		}
	}
}

func findRogueBranch(node *model.RogueNodeState, branchID int32) *model.RogueBranchState {
	if node == nil || branchID <= 0 {
		return nil
	}
	for _, br := range node.BranchEvents {
		if br != nil && br.BranchID == branchID {
			return br
		}
	}
	return nil
}

func findEventParam(list []*model.RogueEventParamState, evID int32) *model.RogueEventParamState {
	for _, p := range list {
		if p != nil && p.EventID == evID {
			return p
		}
	}
	return nil
}

func blessListContains(list []*model.RogueBlessBeanState, id int32) bool {
	for _, b := range list {
		if b != nil && b.ID == id {
			return true
		}
	}
	return false
}

func isGroupParamsDone(params []*model.RogueEventParamState, finished []int32) bool {
	if len(params) == 0 {
		return true
	}
	for _, p := range params {
		if p != nil && !containsInt32(finished, p.EventID) {
			return false
		}
	}
	return true
}

func isCurNodeAllFinished(cfg *config.ConfigManager, node *model.RogueNodeState) bool {
	if node == nil {
		return true
	}
	eg, ok := cfg.RogueEventGroup(node.NodeEventID)
	if !ok || eg == nil {
		return true
	}
	if eg.EventType == 1 {
		return isGroupParamsDone(node.GroupParams, node.FinishGroup)
	}
	br := findRogueBranch(node, node.BranchID)
	if br == nil {
		return false
	}
	return isGroupParamsDone(br.GroupParams, br.FinishGroup)
}

// BuildRedDotPush 构造 350009 红点推送。
func (h *RogueHandler) BuildRedDotPush(uid int32) []byte {
	st, err := h.ensureRogue(uid)
	if err != nil || st == nil {
		return nil
	}
	return pb.BuildRogueRedDotPush()
}

func nowRogueUnix() int64 { return time.Now().Unix() }
