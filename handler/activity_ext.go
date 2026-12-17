package handler

// 活动扩展域请求处理：M20 拼图/关卡小游戏/推理解谜（210001/210003/210005/210006）、
// M23 回归累充累消与回归签到（240002/240004/250002/250003）、
// M24 全服Boss/角色专属任务/奖励树（260001-260004/270001-270004/290002）。
//
// 【兼容实现声明】除角色专属任务（t11 已补齐 Charactertaskmain/Charactertask
// 两表，见 config/charhire_config.go）外，这些系统在服务端没有专属配表
// （server/data/config 下不存在 Jigsaw/LevelGame/Sandbox/CumRecharge/
// CumConsume/ReturnEvent/GlobalBoss/RewardTree 的 *Data_Xls.json），
// 因此本文件按团队约定做最小可运行兼容实现：
//   1) 服务端只把玩家动作结果写成权威持久化事实（storage.ActivityExtClaims），
//      进度/领取状态跨重登可复原，重复请求幂等；
//   2) 奖励列表在缺少对应配表时为空，绝不用静态假数值冒充发奖；响应体里的
//      状态位（gearInfo.status / taskInfo.state / rewardGet / jigsawInfo...）
//      才是客户端可观察的真实结果，因此不是空成功包；
//   3) 需要配表才能成立的判定（推理解谜结局 endId、Boss 血量与榜单、
//      任务列表内容）不做编造：endId 保持 0、榜单/Boss 列表为空、
//      任务列表按玩家已拥有事实下发；
//   4) 一旦对应配表补齐，只需替换本文件内 build*/判定处，不改协议编解码。

import (
	"slices"
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// ActivityExtHandler 处理活动扩展域（M20/M23/M24）。
type ActivityExtHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewActivityExtHandler 构造活动扩展域处理器。
func NewActivityExtHandler(store *storage.Store, cfg *config.ConfigManager) *ActivityExtHandler {
	return &ActivityExtHandler{store: store, cfg: cfg}
}

// 持久化命名空间（storage.ActivityExtClaims.Kinds 的 key）。
const (
	axKindJigsaw        = "jigsaw"
	axKindJigsawRedAck  = "jigsaw_red_ack"
	axKindLevelGame     = "levelgame"
	axKindLevelScore    = "levelgame_score"
	axKindReasoning     = "reasoning"
	axKindReasoningEnd  = "reasoning_end"
	axKindCumRecharge   = "cum_recharge"
	axKindCumConsume    = "cum_consume"
	axKindReturnReward  = "return_reward"
	axKindReturnSign    = "return_sign"
	axKindCharTask      = "char_task"
	axKindCharGroup     = "char_group"
	axKindCharGroupRewd = "char_group_reward"
	axKindTreeNode      = "tree_node"
	axKindBossSettle    = "boss_settle"
)

func axSortedIDs(m map[int32]int32) []int32 {
	ids := make([]int32, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// ---- M20 拼图 ----

// jigsawActivityMeta 返回沙海寻宝拼图所属的限时活动与地图碎片道具/货币 ID。
// 配表真源：TimeeventData_Xls[30]（王牌骑士，miniGameType=1, pointId=1052 地图碎片）。
func (h *ActivityExtHandler) jigsawActivityMeta() (eventID int32, pointID int32) {
	eventID = 30
	pointID = 1052
	if h.cfg != nil {
		if ev, ok := h.cfg.GetActivityEvent(eventID); ok && ev != nil && ev.PointID > 0 {
			pointID = ev.PointID
		}
	}
	return eventID, pointID
}

// jigsawPointBalance 读取玩家当前持有的地图碎片（1052）数量（兼容货币与背包双路径）。
func (h *ActivityExtHandler) jigsawPointBalance(uid, pointID int32) int32 {
	if h.store == nil || uid <= 0 || pointID <= 0 {
		return 0
	}
	bal := h.store.CurrencyBalance(uid, pointID)
	if cnt := h.store.PlayerItemCount(uid, pointID); cnt > bal {
		bal = cnt
	}
	return bal
}

// jigsawRequiredUnlockPt 计算完成指定拼图所需的最低地图碎片点数（所有子碎片 UnlockPt 的最大值）。
func jigsawRequiredUnlockPt(afm *config.ActivityFullManager, puzzle *config.JigsawPuzzleConfig) int32 {
	if afm == nil || puzzle == nil {
		return 0
	}
	var reqPt int32
	for _, pieceID := range puzzle.Pieces {
		if piece, ok := afm.GetJigsawPiece(pieceID); ok && piece != nil && piece.UnlockPt > reqPt {
			reqPt = piece.UnlockPt
		}
	}
	return reqPt
}

// jigsawPrereqPuzzleIDs 返回大奖拼图（100004）所需的前置拼图列表（Help_content_101102 desc8 / UIJigsawMainCtrl.lua:120-135）。
func jigsawPrereqPuzzleIDs(id int32) []int32 {
	if id == 100004 {
		return []int32{100001, 100002, 100003}
	}
	return nil
}

// finishJigsawCore 处理 210001 / 210004：
//   - 若 id 命中 JigsawpuzzleData_Xls（100001..100004）：
//     1) 校验所属限时活动（TimeeventData[30] 王牌骑士）处于开放时间窗（ActivityOpenAt），否则拒回 ErrorEnum_NotOpenTime；
//     2) 重复完成幂等返回 Success + 零奖励；
//     3) 校验玩家地图碎片点数（1052）>= 拼图所有碎片的最大 UnlockPt（JigsawpuzzlepieceData_Xls），
//     大奖（100004）额外要求前三张拼图（100001..100003）已完成，不达标拒回 ErrorEnum_NotUpToCondition；
//     4) 首次完成按 dropId 查 RewardpoolData 并 14 域发奖；
//   - 非配表合成正整数 id 保持兼容标记（不编造奖励）。
func (h *ActivityExtHandler) finishJigsawCore(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalFinishJigsawS2C(int32(pb.Err_ParamError), 0, nil, nil), nil
	}
	id := f.Int32(1)
	if id <= 0 {
		return pb.MarshalFinishJigsawS2C(int32(pb.Err_ParamError), id, nil, nil), nil
	}

	afm := config.GetActivityFullManager()
	puzzle, isRealPuzzle := afm.GetJigsawPuzzle(id)
	if isRealPuzzle && puzzle != nil {
		actID, pointID := h.jigsawActivityMeta()
		if h.cfg != nil && actID > 0 && !h.cfg.ActivityOpenAt(actID, int64(h.store.ActExtNowUnix())) {
			return pb.MarshalFinishJigsawS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), id, nil, nil), nil
		}
		done := h.store.ActExtAll(uid, axKindJigsaw)
		if done[id] != 0 {
			return pb.MarshalFinishJigsawS2C(int32(pb.Err_Success), id, h.buildJigsawInfo(uid), nil), nil
		}
		reqPt := jigsawRequiredUnlockPt(afm, puzzle)
		havePt := h.jigsawPointBalance(uid, pointID)
		if reqPt > 0 && havePt < reqPt {
			return pb.MarshalFinishJigsawS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), id, h.buildJigsawInfo(uid), nil), nil
		}
		for _, prereq := range jigsawPrereqPuzzleIDs(id) {
			if done[prereq] == 0 {
				return pb.MarshalFinishJigsawS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), id, h.buildJigsawInfo(uid), nil), nil
			}
		}
	}

	first := h.store.ActExtMark(uid, axKindJigsaw, id, 1)
	var rewards []*pb.Reward
	var sync *HandlerSync
	if first && h.cfg != nil && isRealPuzzle && puzzle != nil && puzzle.DropID > 0 {
		for _, rr := range h.cfg.RewardPoolRows(puzzle.DropID) {
			if rr == nil || rr.RewardID <= 0 || rr.RewardValue <= 0 {
				continue
			}
			rewards = append(rewards, &pb.Reward{
				DefId: agInt32(rr.RewardID),
				Count: agInt32(rr.RewardValue),
				Type:  agInt32(2),
			})
		}
		if len(rewards) > 0 {
			sync, _ = grantRoutedRewardsSync(h.store, h.cfg, uid, rewards)
		}
	}
	return pb.MarshalFinishJigsawS2C(int32(pb.Err_Success), id, h.buildJigsawInfo(uid), rewards), sync
}

// HandleFinishJigsaw 处理 210001 FinishJigsaw{id=1}。
func (h *ActivityExtHandler) HandleFinishJigsaw(uid int32, body []byte) ([]byte, *HandlerSync) {
	return h.finishJigsawCore(uid, body)
}

// HandleFinishBigJigsaw 处理 210004 FinishBigJigsaw{id=1}。
func (h *ActivityExtHandler) HandleFinishBigJigsaw(uid int32, body []byte) ([]byte, *HandlerSync) {
	return h.finishJigsawCore(uid, body)
}

// jigsawCanonicalSlots 锁定王牌骑士拼图 4 组与客户端 UIJigsawMainCtrl.lua:39,61,90,120 索引的权威映射：
//
//	index=1 -> 100001（map 01，碎片 unlockPt 15..105）
//	index=2 -> 100003（map 02，碎片 unlockPt 130..280）
//	index=3 -> 100002（map 03，碎片 unlockPt 310..490）
//	index=-1 -> 100004（大奖，全部 21 片）
var jigsawCanonicalSlots = []struct {
	id    int32
	index int32
}{
	{id: 100001, index: 1},
	{id: 100003, index: 2},
	{id: 100002, index: 3},
	{id: 100004, index: -1},
}

func jigsawUnlockedPieceCount(afm *config.ActivityFullManager, point int32) int32 {
	if afm == nil {
		return 0
	}
	var unlocked int32
	for _, pid := range []int32{100001, 100003, 100002} {
		pz, ok := afm.GetJigsawPuzzle(pid)
		if !ok || pz == nil {
			continue
		}
		for _, pieceID := range pz.Pieces {
			pc, pok := afm.GetJigsawPiece(pieceID)
			if pok && pc != nil && pc.UnlockPt <= point {
				unlocked++
			}
		}
	}
	return unlocked
}

// BuildJigsawInfoProto 构造 JIGSAWINFO 原生 protobuf 结构，供 12003/12018 与 210001/210004 共用。
//
// 口径依据：
//   - LTActivityDataManager.lua:1259-1262：按 tempdata.index 建表，iscomplete = (tempdata.status == 1)；
//   - UIJigsawMainCtrl.lua:39,61,90,120,157：固定读取 jigsawmap[1/2/3/-1]，缺失 index=1 必 nil 崩；
//   - UIJigsawMainCtrl.lua:181-186 + JigsawPuzzle_tips4（“下个新碎片还需”）：needPointForNextPiece 为
//     距下一未解锁碎片的差值（unlockPt - point），全部解锁时回 -1 隐藏提示。
func (h *ActivityExtHandler) BuildJigsawInfoProto(uid int32) *pb.JigsawInfo {
	done := h.store.ActExtAll(uid, axKindJigsaw)
	jigsaws := make([]*pb.Jigsaw, 0, len(jigsawCanonicalSlots))
	for _, slot := range jigsawCanonicalSlots {
		status := int32(0)
		if done[slot.id] != 0 {
			status = 1
		}
		jigsaws = append(jigsaws, &pb.Jigsaw{
			Id:     proto.Int32(slot.id),
			Index:  proto.Int32(slot.index),
			Status: proto.Int32(status),
		})
	}
	_, pointID := h.jigsawActivityMeta()
	point := h.jigsawPointBalance(uid, pointID)
	needNext := int32(-1)
	afm := config.GetActivityFullManager()
	for _, pid := range []int32{100001, 100003, 100002} {
		pz, ok := afm.GetJigsawPuzzle(pid)
		if !ok || pz == nil {
			continue
		}
		for _, pieceID := range pz.Pieces {
			pc, pok := afm.GetJigsawPiece(pieceID)
			if !pok || pc == nil || pc.UnlockPt <= point {
				continue
			}
			delta := pc.UnlockPt - point
			if needNext < 0 || delta < needNext {
				needNext = delta
			}
		}
	}
	unlocked := jigsawUnlockedPieceCount(afm, point)
	acked := h.store.ActExtValue(uid, axKindJigsawRedAck, 1)
	redPoint := unlocked > acked
	return &pb.JigsawInfo{
		Point:                 proto.Int32(point),
		NeedPointForNextPiece: proto.Int32(needNext),
		Jigsaws:               jigsaws,
		RedPoint:              proto.Bool(redPoint),
	}
}

// buildJigsawInfo 由 BuildJigsawInfoProto 编码为 JIGSAWINFO 字节。
func (h *ActivityExtHandler) buildJigsawInfo(uid int32) []byte {
	info := h.BuildJigsawInfoProto(uid)
	pieces := make([]pb.AjaxJigsaw, 0, len(info.GetJigsaws()))
	for _, j := range info.GetJigsaws() {
		pieces = append(pieces, pb.AjaxJigsaw{
			ID:     j.GetId(),
			Index:  j.GetIndex(),
			Status: j.GetStatus(),
		})
	}
	return pb.MarshalJigsawInfo(info.GetPoint(), info.GetNeedPointForNextPiece(), pieces, info.GetRedPoint())
}

// HandleJigsawRedPoint 处理 210003 JigsawRedPoint{}（离开拼图面板时确认当前已解锁碎片红点）。
func (h *ActivityExtHandler) HandleJigsawRedPoint(uid int32, body []byte) ([]byte, *HandlerSync) {
	if h.store != nil && uid > 0 {
		_, pointID := h.jigsawActivityMeta()
		point := h.jigsawPointBalance(uid, pointID)
		unlocked := jigsawUnlockedPieceCount(config.GetActivityFullManager(), point)
		if unlocked > h.store.ActExtValue(uid, axKindJigsawRedAck, 1) {
			h.store.ActExtSet(uid, axKindJigsawRedAck, 1, unlocked)
		}
	}
	return pb.MarshalJigsawRedPointS2C(int32(pb.Err_Success)), nil
}

// levelGameStoreKey 隔离活动 27（id=1，沿用 sectionID=1..6 兼容旧存档）与常驻活动 927（id=2 -> 201..206）的通关位。
func levelGameStoreKey(levelGameID, sectionID int32) int32 {
	if levelGameID <= 1 {
		return sectionID
	}
	return levelGameID*100 + sectionID
}

// HandleFinishLevelGameSection 处理 210005 FinishLevelGameSection{sectionId=1,score=2,activityId=3,complete=4}。
// 配表权威校验：score>=0、LevelgameData_Xls 活动存在且处于开放窗（兼容客户端传 TimeEventID=27/927
// 与历史测试传 LevelgameData.ID=1/2）、sectionID 归属 levelGame.Levels 且存在于 LevelgamesectionData_Xls；
// WinScore>0 时由服务端权威计算 completed = score >= sec.WinScore。
func (h *ActivityExtHandler) HandleFinishLevelGameSection(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalFinishLevelGameSectionS2C(int32(pb.Err_ParamError), nil), nil
	}
	sectionID := f.Int32(1)
	score := f.Int32(2)
	if sectionID <= 0 || score < 0 {
		return pb.MarshalFinishLevelGameSectionS2C(int32(pb.Err_ParamError), nil), nil
	}
	activityID := f.Int32(3)
	if activityID <= 0 {
		activityID = 1
	}
	afm := config.GetActivityFullManager()
	levelGame, ok := afm.ResolveLevelGame(activityID)
	if !ok || levelGame == nil {
		return pb.MarshalFinishLevelGameSectionS2C(int32(pb.Err_ParamError), nil), nil
	}
	if h.cfg != nil && !h.cfg.ActivityOpenAt(levelGame.TimeEventID, int64(h.store.ActExtNowUnix())) {
		return pb.MarshalFinishLevelGameSectionS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), nil), nil
	}
	if !slices.Contains(levelGame.Levels, sectionID) {
		return pb.MarshalFinishLevelGameSectionS2C(int32(pb.Err_ParamError), nil), nil
	}
	sec, ok := afm.GetLevelGameSection(sectionID)
	if !ok || sec == nil {
		return pb.MarshalFinishLevelGameSectionS2C(int32(pb.Err_ParamError), nil), nil
	}
	var completed bool
	if sec.WinScore > 0 {
		completed = score >= sec.WinScore
	} else {
		completed = f.Bool(4)
	}
	if completed {
		h.store.ActExtMark(uid, axKindLevelGame, levelGameStoreKey(levelGame.ID, sectionID), 1)
	}
	h.store.ActExtMax(uid, axKindLevelScore, levelGame.ID, score)
	return pb.MarshalFinishLevelGameSectionS2C(int32(pb.Err_Success), h.buildLevelGameInfo(uid, levelGame)), nil
}

// BuildLevelGameInfoProto 构造 LEVELGAMEINFO 原生 protobuf 结构，供 12003/12018 与 210005 共用。
//
// 口径依据：UIGameNSShaftCtrl.lua:58-83,103-116 要求 lvgame 包含全部配置楼层（1..6）的
// complete 状态，才能渲染全部资料徽章并定位首个未通楼层（空列表会让 currentid=0 触发 nil 崩）。
func (h *ActivityExtHandler) BuildLevelGameInfoProto(uid int32, levelGame *config.LevelGameConfig) *pb.LevelGameInfo {
	if levelGame == nil {
		return nil
	}
	done := h.store.ActExtAll(uid, axKindLevelGame)
	best := h.store.ActExtValue(uid, axKindLevelScore, levelGame.ID)
	levelIDs := make([]int32, len(levelGame.Levels))
	copy(levelIDs, levelGame.Levels)
	sort.Slice(levelIDs, func(i, j int) bool { return levelIDs[i] < levelIDs[j] })
	unlock := make([]*pb.Level, 0, len(levelIDs))
	for _, secID := range levelIDs {
		complete := done[levelGameStoreKey(levelGame.ID, secID)] != 0
		unlock = append(unlock, &pb.Level{
			Id:       proto.Int32(secID),
			Complete: proto.Bool(complete),
		})
	}
	return &pb.LevelGameInfo{
		Unlock:   unlock,
		MaxScore: proto.Int32(best),
	}
}

func (h *ActivityExtHandler) buildLevelGameInfo(uid int32, levelGame *config.LevelGameConfig) []byte {
	info := h.BuildLevelGameInfoProto(uid, levelGame)
	if info == nil {
		return nil
	}
	levels := make([]pb.AjaxLevel, 0, len(info.GetUnlock()))
	for _, l := range info.GetUnlock() {
		levels = append(levels, pb.AjaxLevel{ID: l.GetId(), Complete: l.GetComplete()})
	}
	return pb.MarshalLevelGameInfo(levels, info.GetMaxScore())
}

// evalReasoningCondition 依 ConditionData_Xls 评估推理底座/线索的解锁条件（Void/Section/Currency）。
func (h *ActivityExtHandler) evalReasoningCondition(uid, condID int32, handbookIDs map[int32]int32) bool {
	if condID <= 0 {
		return true
	}
	cond, ok := config.GetConditionConfig(condID)
	if !ok || cond == nil {
		return false
	}
	switch cond.Condition {
	case "Void":
		return true
	case "Section":
		if len(cond.Params) == 0 || cond.Params[0] <= 0 {
			return false
		}
		secID := cond.Params[0]
		if rec, found := h.store.GetPlayerSection(uid, secID); found && rec != nil && rec.State == model.SectionStatePass {
			return true
		}
		// 剧情关（sectionType==2）兼容按剧集图鉴解锁判定，与 ConditionDataManager.lua:41-46 一致。
		if h.cfg != nil {
			if secCfg, hasSec := h.cfg.GetSection(secID); hasSec && secCfg != nil && secCfg.SectionType == 2 && len(secCfg.Drama) > 0 && len(secCfg.Drama[0]) >= 2 {
				if handbookIDs[secCfg.Drama[0][1]] != 0 {
					return true
				}
			}
		}
		return false
	case "Currency":
		if len(cond.Params) < 2 || cond.Params[0] <= 0 {
			return false
		}
		curID, need := cond.Params[0], cond.Params[1]
		bal := h.store.CurrencyBalance(uid, curID)
		if cnt := h.store.PlayerItemCount(uid, curID); cnt > bal {
			bal = cnt
		}
		return bal >= need
	default:
		return false
	}
}

// BuildSandboxProto 构造 SANDBOX 原生 protobuf 结构，供 12003/12018 与 210006 共用。
//
// 口径依据：UIGameReasoningCtrl.lua:128-150,736-750 客户端完全以服务端下发的
// sandbox.bases 与 sandbox.clues 判定底座与线索是否解锁（本地 Condition 校验已注释）。
func (h *ActivityExtHandler) BuildSandboxProto(uid, sandboxID int32) *pb.Sandbox {
	if sandboxID <= 0 {
		return nil
	}
	afm := config.GetActivityFullManager()
	allSaved := h.store.ActExtAll(uid, axKindReasoning)
	var endingIDs []int32
	for _, k := range axSortedIDs(h.store.ActExtAll(uid, axKindReasoningEnd)) {
		if k/10000 == sandboxID {
			endingIDs = append(endingIDs, k%10000)
		}
	}

	grp, ok := afm.GetReasoningGroup(sandboxID)
	if !ok || grp == nil {
		// 非配表合成 sandboxID 保留最小兼容（只回填存档已有记录）。
		var bases []*pb.SandboxBase
		var clues []*pb.Clue
		seenClue := make(map[int32]bool)
		for _, k := range axSortedIDs(allSaved) {
			if k/1000 != sandboxID {
				continue
			}
			bid := k % 1000
			cid := allSaved[k]
			bases = append(bases, &pb.SandboxBase{Id: proto.Int32(bid), Clue: &pb.Clue{Id: proto.Int32(cid)}})
			if cid > 0 && !seenClue[cid] {
				seenClue[cid] = true
				clues = append(clues, &pb.Clue{Id: proto.Int32(cid)})
			}
		}
		return &pb.Sandbox{
			Id:        proto.Int32(sandboxID),
			Bases:     bases,
			EndingIds: endingIDs,
			Clues:     clues,
		}
	}

	handbookIDs := h.store.HandbookIDSet(uid)
	bases := make([]*pb.SandboxBase, 0, len(grp.BaseIDs))
	savedClueSet := make(map[int32]bool)
	for _, bid := range grp.BaseIDs {
		savedClue := allSaved[sandboxID*1000+bid]
		if savedClue > 0 {
			savedClueSet[savedClue] = true
		}
		openType := int32(1)
		if bCfg, hasBase := afm.GetReasoningBase(bid); hasBase && bCfg != nil {
			openType = bCfg.OpenType
		}
		if h.evalReasoningCondition(uid, openType, handbookIDs) || savedClue > 0 {
			bases = append(bases, &pb.SandboxBase{
				Id:   proto.Int32(bid),
				Clue: &pb.Clue{Id: proto.Int32(savedClue)},
			})
		}
	}

	clues := make([]*pb.Clue, 0, len(grp.ClueIDs))
	seenClue := make(map[int32]bool, len(grp.ClueIDs))
	for _, cid := range grp.ClueIDs {
		openType := int32(0)
		if cCfg, hasClue := afm.GetReasoningClue(cid); hasClue && cCfg != nil {
			openType = cCfg.OpenType
		}
		if h.evalReasoningCondition(uid, openType, handbookIDs) || savedClueSet[cid] {
			seenClue[cid] = true
			clues = append(clues, &pb.Clue{Id: proto.Int32(cid)})
		}
	}
	for cid := range savedClueSet {
		if cid > 0 && !seenClue[cid] {
			clues = append(clues, &pb.Clue{Id: proto.Int32(cid)})
		}
	}
	sort.Slice(clues, func(i, j int) bool { return clues[i].GetId() < clues[j].GetId() })

	return &pb.Sandbox{
		Id:        proto.Int32(sandboxID),
		Bases:     bases,
		EndingIds: endingIDs,
		Clues:     clues,
	}
}

func (h *ActivityExtHandler) buildSandbox(uid, sandboxID int32) []byte {
	sb := h.BuildSandboxProto(uid, sandboxID)
	if sb == nil {
		return nil
	}
	bases := make([]pb.AjaxSandboxBase, 0, len(sb.GetBases()))
	for _, b := range sb.GetBases() {
		bases = append(bases, pb.AjaxSandboxBase{ID: b.GetId(), ClueID: b.GetClue().GetId()})
	}
	clues := make([]pb.AjaxClue, 0, len(sb.GetClues()))
	for _, c := range sb.GetClues() {
		clues = append(clues, pb.AjaxClue{ID: c.GetId()})
	}
	return pb.MarshalSandbox(sb.GetId(), bases, sb.GetEndingIds(), clues)
}

// HandleReasoning 处理 210006 Reasoning{id=1(sandboxGroupId),type=2,bases=3}。
//
// 依据 ReasoningsandboxgroupData_Xls 与 ReasoningdataData_Xls：
//   - 保存玩家提交的底座/线索对（sandboxID*1000+baseID）；
//   - 当 type==1（点击推理）且 sandboxID 命中配表时，按 baseId 顺序与 ReasoningdataData.clueList
//     （-1 为通配）匹配结局 id（未命中特定组合则落入 defaultEnding），并持久化已解锁 endingIds；
//   - type!=1（仅保存）或未入表 id 时，endId 为 0（绝不编造结局）；
//   - 回包 sandbox 与 12003 共用 BuildSandboxProto，始终包含完整已解锁底座与线索集。
func (h *ActivityExtHandler) HandleReasoning(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalReasoningS2C(int32(pb.Err_ParamError), 0, nil), nil
	}
	sandboxID := f.Int32(1)
	if sandboxID <= 0 {
		return pb.MarshalReasoningS2C(int32(pb.Err_ParamError), 0, nil), nil
	}
	if h.cfg != nil {
		if group, ok := config.GetActivityFullManager().GetReasoningGroup(sandboxID); ok && group != nil &&
			!h.cfg.ActivityOpenAt(group.EventID, int64(h.store.ActExtNowUnix())) {
			return pb.MarshalReasoningS2C(int32(pb.ErrorEnum_ErrorEnum_NotOpenTime), 0, nil), nil
		}
	}
	reqType := f.Int32(2)

	baseClueMap := make(map[int32]int32, 8)
	for _, raw := range f.Msgs(3) {
		bf, err := pb.ParseFields(raw)
		if err != nil {
			continue
		}
		baseID := bf.Int32(1)
		clueID := int32(0)
		if clue := bf.Bytes(2); clue != nil {
			if cf, err := pb.ParseFields(clue); err == nil {
				clueID = cf.Int32(1)
			}
		}
		if baseID <= 0 {
			continue
		}
		baseClueMap[baseID] = clueID
		if clueID > 0 {
			h.store.ActExtSet(uid, axKindReasoning, sandboxID*1000+baseID, clueID)
		}
	}

	afm := config.GetActivityFullManager()
	endID := int32(0)
	if grp, ok := afm.GetReasoningGroup(sandboxID); ok && grp != nil {
		// 合并存档中既有底座线索（支持分步保存后再推理）
		allSaved := h.store.ActExtAll(uid, axKindReasoning)
		for _, bid := range grp.BaseIDs {
			if _, has := baseClueMap[bid]; !has {
				if savedClue := allSaved[sandboxID*1000+bid]; savedClue > 0 {
					baseClueMap[bid] = savedClue
				}
			}
		}
		if reqType == 1 && len(baseClueMap) > 0 {
			endID = evaluateReasoningEnding(grp, afm.GetReasoningResultsBySandbox(sandboxID), baseClueMap)
			if endID > 0 {
				h.store.ActExtMark(uid, axKindReasoningEnd, sandboxID*10000+endID, 1)
			}
		}
	}

	return pb.MarshalReasoningS2C(int32(pb.Err_Success), endID, h.buildSandbox(uid, sandboxID)), nil
}

// evaluateReasoningEnding 按 ReasoningdataData_Xls.clueList（-1 为通配）匹配推理结局。
// 优先精确匹配（非通配位最多、id 最小），无精确组合命中时回落 defaultEnding。
func evaluateReasoningEnding(grp *config.ReasoningSandboxGroupConfig, results []*config.ReasoningDataConfig, baseClues map[int32]int32) int32 {
	if grp == nil {
		return 0
	}
	sort.Slice(results, func(i, j int) bool { return results[i].ID < results[j].ID })
	bestID := int32(0)
	bestSpecific := -1
	for _, r := range results {
		if r == nil || len(r.ClueList) == 0 || len(r.ClueList) != len(grp.BaseIDs) {
			continue
		}
		matched := true
		specific := 0
		for idx, want := range r.ClueList {
			if want == -1 {
				continue
			}
			specific++
			got := baseClues[grp.BaseIDs[idx]]
			if got != want {
				matched = false
				break
			}
		}
		if matched && specific > bestSpecific {
			bestSpecific = specific
			bestID = r.ID
		}
	}
	if bestID > 0 {
		return bestID
	}
	return grp.DefaultEnding
}

// ---- M23 累充 / 累消 / 回归 ----

// HandleGetCumReward 处理 240002 GetCumReward{gearId=1 repeated,promotionId=2}。
func (h *ActivityExtHandler) HandleGetCumReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	return h.cumClaim(uid, body, axKindCumRecharge, pb.MarshalGetCumRewardS2C)
}

// HandleGetCumConsumeReward 处理 240004 GetCumConsumeReward（与累充同构）。
func (h *ActivityExtHandler) HandleGetCumConsumeReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	return h.cumClaim(uid, body, axKindCumConsume, pb.MarshalGetCumConsumeRewardS2C)
}

func cumGearClaimKey(promotionID, gearID int32) int32 {
	return promotionID*1000 + gearID
}

// cumClaim 是累充/累消共用的档位领取：
//   - 前置校验 promotionID 存在、Open != 0、模板匹配且处于开放时间窗内；
//   - 逐档校验累计进度 progress >= gearCfg.Cost（不达标返回 ErrorEnum_NotUpToCondition，绝不标记）；
//   - 领奖标记按 promotionID*1000 + gid 分桶隔离，避免跨期档位 ID 碰撞；
//   - gearId 为空只查询当前档位状态；重复领取幂等，不重复发奖。
func (h *ActivityExtHandler) cumClaim(uid int32, body []byte, kind string, build func(int32, int32, []*pb.Reward, []pb.AjaxCumGear) []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return build(int32(pb.Err_ParamError), 0, nil, nil), nil
	}
	promotionID := f.Int32(2)
	if promotionID <= 0 || h.cfg == nil {
		return build(int32(pb.Err_ParamError), promotionID, nil, nil), nil
	}

	wantTemplate := int32(17)
	notOpenCode := int32(pb.ErrorEnum_ErrorEnum_CumRechargeNotOpen)
	if kind == axKindCumConsume {
		wantTemplate = 19
		notOpenCode = int32(pb.ErrorEnum_ErrorEnum_CumConsumeNotOpen)
	}

	promo, ok := h.cfg.GetPromotion(promotionID)
	if !ok || promo == nil || promo.Open == 0 {
		return build(notOpenCode, promotionID, nil, nil), nil
	}
	if promo.Template != wantTemplate {
		return build(int32(pb.Err_ParamError), promotionID, nil, nil), nil
	}
	nowUnix := storage.ActExtNow().Unix()
	if (promo.StartTime > 0 && nowUnix < int64(promo.StartTime)) || (promo.EndTime > 0 && nowUnix > int64(promo.EndTime)) {
		return build(notOpenCode, promotionID, nil, nil), nil
	}

	afm := config.GetActivityFullManager()
	promoGears := afm.GetCumGears(promotionID)
	if len(promoGears) == 0 {
		return build(int32(pb.Err_ParamError), promotionID, nil, nil), nil
	}

	progress := h.store.GetCumProgress(int64(uid), kind, promotionID)
	gearIDs := f.Int32s(1)
	if len(gearIDs) > 0 {
		// 先全量前置校验存在性与进度门槛，避免部分档位未达标时半提交。
		var validGears []config.PromotionCumGearConfig
		for _, gid := range gearIDs {
			if gid <= 0 {
				return build(int32(pb.Err_ParamError), promotionID, nil, nil), nil
			}
			gearCfg, gok := afm.GetCumGear(promotionID, gid)
			if !gok {
				return build(int32(pb.Err_ParamError), promotionID, nil, nil), nil
			}
			if progress < int64(gearCfg.Cost) {
				return build(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), promotionID, nil, nil), nil
			}
			validGears = append(validGears, gearCfg)
		}
		var rewards []*pb.Reward
		for _, gearCfg := range validGears {
			if first := h.store.ActExtMark(uid, kind, cumGearClaimKey(promotionID, gearCfg.GearID), 1); first {
				for _, rw := range gearCfg.Rewards {
					if rw.ItemID <= 0 || rw.Count <= 0 {
						continue
					}
					rewards = append(rewards, &pb.Reward{
						DefId: agInt32(rw.ItemID),
						Count: agInt32(rw.Count),
						Type:  agInt32(2),
					})
				}
			}
		}
		var sync *HandlerSync
		if len(rewards) > 0 {
			sync, _ = grantRoutedRewardsSync(h.store, h.cfg, uid, rewards)
		}
		return build(int32(pb.Err_Success), promotionID, rewards, h.buildCumGears(uid, kind, promotionID)), sync
	}

	return build(int32(pb.Err_Success), promotionID, nil, h.buildCumGears(uid, kind, promotionID)), nil
}

// HandleGetReturnReward 处理 250002 ReturnReward{id=1}。
// ReturneventData_Xls / ReturneventreturnrewardData_Xls 仅含展示与剧情字段，无奖励物品列，
// 服务端按配表与回归资格锚点校验后如实记录已领取状态，重复领取返回 24002，不编造奖励。
func (h *ActivityExtHandler) HandleGetReturnReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalReturnRewardS2C(int32(pb.Err_ParamError), nil, false), nil
	}
	id := f.Int32(1)
	if id <= 0 || h.cfg == nil {
		return pb.MarshalReturnRewardS2C(int32(pb.Err_ParamError), nil, false), nil
	}
	ev, ok := config.GetActivityFullManager().GetReturnEvent(id)
	if !ok || ev == nil {
		return pb.MarshalReturnRewardS2C(int32(pb.Err_ParamError), nil, false), nil
	}
	st, eligible := h.store.EnsureReturnEventAnchor(int64(uid), id, storage.ActExtNow())
	if !eligible || !st.Eligible {
		return pb.MarshalReturnRewardS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), nil, false), nil
	}
	if !h.store.ActExtMark(uid, axKindReturnReward, id, 1) {
		return pb.MarshalReturnRewardS2C(int32(pb.ErrorEnum_ErrorEnum_ReturnRewardReceived), nil, true), nil
	}
	return pb.MarshalReturnRewardS2C(int32(pb.Err_Success), nil, true), nil
}

// HandleGetReturnSignReward 处理 250003 ReturnSignReward{id=1,signId=2}。
// 前置校验 eventID>0、回归活动存在且玩家具备有效回归锚点、signID 归属该 eventID 且 dayIndex <= elapsedReturnDays；
// 命中 ReturneventsigninData_Xls 时首次签到按配表 rewards/rewardsNum 14 域真实发奖并返回 rewards + HandlerSync。
func (h *ActivityExtHandler) HandleGetReturnSignReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalReturnSignRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	eventID := f.Int32(1)
	signID := f.Int32(2)
	if eventID <= 0 || signID <= 0 || h.cfg == nil {
		return pb.MarshalReturnSignRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}

	afm := config.GetActivityFullManager()
	sc, ok := afm.GetReturnSignIn(signID)
	if !ok || sc == nil {
		return pb.MarshalReturnSignRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	ev, okEv := afm.GetReturnEvent(eventID)
	if !okEv || ev == nil || !returnSignBelongsToEvent(ev, sc) {
		return pb.MarshalReturnSignRewardS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), nil, nil), nil
	}

	dayIndex := returnSignDayIndex(afm, sc.GroupID, signID)
	st, eligible := h.store.EnsureReturnEventAnchor(int64(uid), eventID, storage.ActExtNow())
	if !eligible || !st.Eligible || dayIndex <= 0 || dayIndex > st.ElapsedDays {
		return pb.MarshalReturnSignRewardS2C(int32(pb.ErrorEnum_ErrorEnum_NotUpToCondition), nil, nil), nil
	}

	first := h.store.ActExtMark(uid, axKindReturnSign, eventID*100000+signID, 1)
	var rewards []*pb.Reward
	var sync *HandlerSync
	if first {
		n := len(sc.Rewards)
		if len(sc.RewardsNum) < n {
			n = len(sc.RewardsNum)
		}
		for i := 0; i < n; i++ {
			if sc.Rewards[i] <= 0 || sc.RewardsNum[i] <= 0 {
				continue
			}
			rewards = append(rewards, &pb.Reward{
				DefId: agInt32(sc.Rewards[i]),
				Count: agInt32(sc.RewardsNum[i]),
				Type:  agInt32(2),
			})
		}
		if len(rewards) > 0 {
			sync, _ = grantRoutedRewardsSync(h.store, h.cfg, uid, rewards)
		}
	}
	got := h.store.ActExtAll(uid, axKindReturnSign)
	ids := axSortedIDs(got)
	signs := make([]pb.AjaxReturnSign, 0, len(ids))
	signs = append(signs, pb.AjaxReturnSign{SignID: signID, GroupID: sc.GroupID, Status: 2})
	for _, key := range ids {
		sid := key % 100000
		if sid == signID && key/100000 == eventID {
			continue
		}
		gid := key / 100000
		if scRow, okRow := afm.GetReturnSignIn(sid); okRow && scRow != nil {
			gid = scRow.GroupID
		}
		signs = append(signs, pb.AjaxReturnSign{SignID: sid, GroupID: gid, Status: 2})
	}
	return pb.MarshalReturnSignRewardS2C(int32(pb.Err_Success), rewards, signs), sync
}

func returnSignBelongsToEvent(ev *config.ReturnEventConfig, sc *config.ReturnSignInConfig) bool {
	if ev == nil || sc == nil {
		return false
	}
	if sc.GroupID == ev.ID {
		return true
	}
	// ReturneventData_Xls id=1 对应 ReturneventreturnrewardData_Xls / ReturneventsigninData_Xls groupId=11。
	return ev.ID == 1 && sc.GroupID == 11
}

func returnSignDayIndex(afm *config.ActivityFullManager, groupID, signID int32) int32 {
	if afm == nil || signID <= 0 {
		return 0
	}
	day := int32(0)
	for _, row := range afm.AllReturnSignIns() {
		if row == nil || row.GroupID != groupID {
			continue
		}
		day++
		if row.ID == signID {
			return day
		}
	}
	return 0
}

// ---- M24 全服Boss ----

// HandleGlobalBossMain 处理 260001 GlobalBossMain{promotionId=1}。
//
// 依据 TimeeventserverbossgroupData / battleData / modesData / stepeventsData 组装全服 Boss 结构；
// 不编造未来运营时间（若 PromotionconfigData 存在该 promotionId 则取配表 startTime/endTime，否则为 0）。
func (h *ActivityExtHandler) HandleGlobalBossMain(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalGlobalBossMainFullS2C(int32(pb.Err_ParamError), 0, nil), nil
	}
	promotionID := f.Int32(1)
	afm := config.GetActivityFullManager()
	sbGroups := afm.AllServerBossGroups()
	if len(sbGroups) == 0 {
		return pb.MarshalGlobalBossMainFullS2C(int32(pb.Err_Success), promotionID, nil), nil
	}

	var startTime, endTime int32
	if h.cfg != nil && promotionID > 0 {
		if promo, ok := h.cfg.GetPromotion(promotionID); ok && promo != nil {
			startTime = int32(promo.StartTime)
			endTime = int32(promo.EndTime)
		}
	}

	modes := afm.AllServerBossModes()
	defaultMode := int32(0)
	if len(modes) > 0 {
		defaultMode = modes[0].ID
	}

	battles := afm.AllServerBossBattles()
	stepEvts := afm.AllServerBossStepEvents()
	steps := make([]pb.AjaxGlobalBossStepReward, 0, len(stepEvts))
	for _, se := range stepEvts {
		steps = append(steps, pb.AjaxGlobalBossStepReward{
			ID:    se.ID,
			Type:  se.TriggerType,
			Param: se.TriggerParam,
			State: 0,
		})
	}

	groups := make([]pb.AjaxGlobalBossGroupFull, 0, len(sbGroups))
	for _, sg := range sbGroups {
		var bosses []pb.AjaxGlobalBossInfoFull
		for _, bt := range battles {
			if bt.ID/100 == sg.ID {
				bosses = append(bosses, pb.AjaxGlobalBossInfoFull{
					BossID:      bt.ID,
					State:       1,
					PromotionID: promotionID,
					CurrentHP:   100.0,
					CurrentMode: defaultMode,
					BossCount:   1,
					StartTime:   startTime,
					EndTime:     endTime,
					StepRewards: steps,
				})
			}
		}
		groups = append(groups, pb.AjaxGlobalBossGroupFull{
			GroupID:  sg.ID,
			Bosses:   bosses,
			OwnScore: h.store.ActExtValue(uid, axKindBossSettle, sg.ID),
			Battle: pb.AjaxBattleCount{
				Count: sg.DefaultChallengeNum,
			},
		})
	}
	return pb.MarshalGlobalBossMainFullS2C(int32(pb.Err_Success), promotionID, groups), nil
}

// HandleGlobalBossRankList 处理 260002 GlobalBossRankList{groupId=1}。
//
// 兼容：无跨账号榜单数据源，rankList 为空，ownScore/ownRank 取本账号事实。
func (h *ActivityExtHandler) HandleGlobalBossRankList(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalGlobalBossRankListS2C(int32(pb.Err_ParamError), nil, 0, 0, ""), nil
	}
	groupID := f.Int32(1)
	if groupID <= 0 {
		return pb.MarshalGlobalBossRankListS2C(int32(pb.Err_ParamError), nil, 0, 0, ""), nil
	}
	score := h.store.ActExtValue(uid, axKindBossSettle, groupID)
	return pb.MarshalGlobalBossRankListS2C(int32(pb.Err_Success), nil, score, 0, ""), nil
}

// HandleGlobalBossSettleAccounts 处理 260003 GlobalBossSettleAccounts{isQuit=1}。
func (h *ActivityExtHandler) HandleGlobalBossSettleAccounts(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalGlobalBossSettleAccountsS2C(int32(pb.Err_ParamError), 0, nil, nil, 0, false), nil
	}
	isQuit := f.Bool(1)
	if !isQuit {
		// 只有主动退出才结算并置位；非退出请求视为普通结算查询。
		return pb.MarshalGlobalBossSettleAccountsS2C(int32(pb.Err_Success), 0, nil, nil, 0, false), nil
	}
	h.store.ActExtMax(uid, axKindBossSettle, 1, 1)
	return pb.MarshalGlobalBossSettleAccountsS2C(int32(pb.Err_Success), 0, nil, nil, 0, true), nil
}

// HandleGetGlobalBossStepReward 处理 260004 GetGlobalBossStepReward{bossId=1,stepIds=2}。
//
// fail-closed：全服 Boss 阶段奖励在原版配表中无奖励源（TimeeventserverbossstepeventsData_Xls
// 仅有 triggerParam/triggeredPlot，无 reward 奖励物品/包定义，见 EVIDENCE_AND_REQUIREMENTS.md §4）；
// 且全服 Boss 玩法当前处于未开启状态。为维护服务端权威，防止虚假成功清空未领奖励，
// 任何请求均拒绝并返回 ParamError，严禁写入已领取状态。
func (h *ActivityExtHandler) HandleGetGlobalBossStepReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalGetGlobalBossStepRewardS2C(int32(pb.Err_ParamError), 0, nil, nil), nil
	}
	bossID := f.Int32(1)
	stepIDs := f.Int32s(2)
	return pb.MarshalGetGlobalBossStepRewardS2C(int32(pb.Err_ParamError), bossID, stepIDs, nil), nil
}

// ---- M24 角色专属任务 ----

// HandleCharacterTaskMain 处理 270001 CharacterTaskMain{}。
func (h *ActivityExtHandler) HandleCharacterTaskMain(uid int32, body []byte) ([]byte, *HandlerSync) {
	return pb.MarshalCharacterTaskMainS2C(int32(pb.Err_Success), h.buildCharGroups(uid), h.charHireCoolDown(uid)), nil
}

// charHireCoolDown 返回雇佣组切换冷却的绝对 unix 秒（不是剩余秒）。
// 激活时间存 axKindCharGroup；冷却时长取 SystemConfig 99900260.data1（小时），
// 对应客户端 UIHireCtrl.lua:399 的 GetHireCoolDownTime() - TimeCenter.Now()。
// 旧存档值 1 没有时间锚点，返回 0 而不是伪造冷却。
func (h *ActivityExtHandler) charHireCoolDown(uid int32) int32 {
	activated := h.store.ActExtAll(uid, axKindCharGroup)
	latest := int32(0)
	for _, ts := range activated {
		if ts > latest {
			latest = ts
		}
	}
	if latest <= 100000 || h.cfg == nil {
		return 0
	}
	sys, ok := h.cfg.GetSystemConfig(99900260)
	if !ok || sys == nil {
		return 0
	}
	hours := sys.Data1Int()
	if hours <= 0 {
		return 0
	}
	return latest + hours*3600
}

// buildCharGroups 下发雇佣全量组+任务（t11 特别接待室修复）。
//
// 旧实现只下发玩家已产生事实的条目：新用户事实为空时下发空组，客户端
// GetHireCurGroupId:1451 对空表取 [1] 直接 nil 崩溃（2026-11-05 23:13:28 现场），
// 特别接待室不可进入。新实现以 Charactertaskmain/Charactertask 配表（见
// config/charhire_config.go）为组+任务清单真源，进度经 storage.ObserveCharHire
// 按任务计数器/持有量如实观测；无数据源的 funType fail-closed 为 0。
//
// 状态位语义（对齐客户端 PveDataManager.InitHireTaskGroupData）：
// claimed（axKindCharTask 的值改为领取 unix 秒，旧值 1 按 legacy 处理）-> state=2；
// 已完成未领取 -> state=1；其余 state=0。组 Active=玩家激活事实，
// State：组奖励已领=2；激活=1；未激活=0（客户端无激活组时取首组展示，不崩）。
func (h *ActivityExtHandler) buildCharGroups(uid int32) []pb.AjaxCharGroup {
	if h.cfg == nil {
		return nil
	}
	gids := h.cfg.CharHireGroupIDs()
	if len(gids) == 0 {
		return nil
	}
	activated := h.store.ActExtAll(uid, axKindCharGroup)
	claimed := h.store.ActExtAll(uid, axKindCharTask)
	groupRewd := h.store.ActExtAll(uid, axKindCharGroupRewd)
	// 一次性观测全部任务进度（单次加锁，见 storage/charhire_observe.go）。
	items := make([]storage.CharHireObserveItem, 0, 64)
	taskCfgs := make(map[int32]*config.CharHireTaskConfig, 64)
	for _, gid := range gids {
		for _, tid := range h.cfg.CharHireTaskIDsByGroup(gid) {
			tc, ok := h.cfg.GetCharHireTask(tid)
			if !ok || tc == nil {
				continue
			}
			taskCfgs[tid] = tc
			params := make([]int32, len(tc.Parameter))
			copy(params, []int32(tc.Parameter))
			items = append(items, storage.CharHireObserveItem{TaskID: tid, FunType: tc.FunType, Parameter: params})
		}
	}
	observed := h.store.ObserveCharHire(uid, items)
	groups := make([]pb.AjaxCharGroup, 0, len(gids))
	for _, gid := range gids {
		tids := h.cfg.CharHireTaskIDsByGroup(gid)
		tasks := make([]pb.AjaxCharTask, 0, len(tids))
		allReceived := len(tids) > 0
		for _, tid := range tids {
			tc := taskCfgs[tid]
			if tc == nil {
				// 配表缺行：该任务既无法下发也无法领取，组不得因此被判"全领"。
				allReceived = false
				continue
			}
			task, received := charTaskWire(tid, tc, claimed, observed)
			if !received {
				allReceived = false
			}
			tasks = append(tasks, task)
		}
		active := false
		if _, ok := activated[gid]; ok {
			active = true
		}
		_, rewd := groupRewd[gid]
		// 组 State 语义（客户端 UIHireCtrl.Refresh:438-468 + OnGetAllRewardClick:549-554）：
		// 1 = 「组奖励可领取」黄钮、2 = 「组奖励已领取」、0 = 未完成。
		// 唯一判据是「该组全部任务均已领取」，与 active（是否激活）无关。
		// 旧实现把 active 也算成 1：刚激活、0 个任务完成就出现可领取黄钮
		// （2026-11-06 13:36:56 发 270002 后 13:36:58/13:37:00/13:37:01 连发
		// 三次 270004 的现场根因）。active 只经 Active 字段下发，客户端据此
		// 决定显示激活面板还是任务面板，不得复用为完成态。
		// 历史脏数据（旧版本无条件写入的 char_group_reward）在未全领时不得
		// 冒充 2：以「全领」为唯一门，避免该组被永久锁死在"已领取"。
		gstate := int32(0)
		if allReceived {
			if rewd {
				gstate = 2
			} else {
				gstate = 1
			}
		}
		groups = append(groups, pb.AjaxCharGroup{GroupID: gid, Tasks: tasks, Active: active, State: gstate})
	}
	return groups
}

// charTaskWire 把单个雇佣任务的观测结果折成线包（t11 270001/270005 共用，
// 口径唯一：state 2=已领/1=可领/0=未完成；unlockTime=领取unix+countDown*3600
// 秒级绝对时间，对齐客户端与 TimeCenter.Now() 的比较；无数据源 fail-closed 为 0）。
// 返回的 received=true 当且仅当 state==2（供组 allReceived 判定）。
func charTaskWire(tid int32, tc *config.CharHireTaskConfig, claimed map[int32]int32,
	observed map[int32]storage.CharHireObserveResult) (pb.AjaxCharTask, bool) {
	res := observed[tid]
	cur := res.Observed
	if cur > res.MaxSchedule {
		cur = res.MaxSchedule
	}
	state := int32(0)
	unlockTime := int32(0)
	if claimUnix, ok := claimed[tid]; ok {
		state = 2
		cur = res.MaxSchedule
		if claimUnix > 100000 && tc.CountDown > 0 {
			unlockTime = claimUnix + tc.CountDown*3600
		}
	} else if cur >= res.MaxSchedule {
		state = 1
	}
	return pb.AjaxCharTask{
		TaskID: tid, CurSchedule: cur, MaxSchedule: res.MaxSchedule,
		State: state, UnlockTime: unlockTime,
	}, state == 2
}

// HandleActivateCharacterGroup 处理 270002 ActivateCharacterGroup{groupId=1}。
func (h *ActivityExtHandler) HandleActivateCharacterGroup(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalActivateCharacterGroupS2C(int32(pb.Err_ParamError), nil, 0), nil
	}
	groupID := f.Int32(1)
	if groupID <= 0 || h.cfg == nil {
		return pb.MarshalActivateCharacterGroupS2C(int32(pb.Err_ParamError), nil, 0), nil
	}
	if _, ok := h.cfg.GetCharHireGroup(groupID); !ok {
		return pb.MarshalActivateCharacterGroupS2C(int32(pb.Err_ParamError), nil, 0), nil
	}
	// 记录激活时刻（秒），供 270001/270002 的 coolDownTime 计算；旧值 1 视为无锚点。
	now := h.store.ActExtNowUnix()
	if now > 100000 && h.store.ActExtValue(uid, axKindCharGroup, groupID) <= 1 {
		h.store.ActExtSet(uid, axKindCharGroup, groupID, now)
	}
	return pb.MarshalActivateCharacterGroupS2C(int32(pb.Err_Success), h.buildCharGroups(uid), h.charHireCoolDown(uid)), nil
}

// HandleGetCharacterTaskReward 处理 270003 GetCharacterTaskReward{taskId=1}。
//
// t11 特别接待室修复：按配表校验任务存在；未完成返回 Locked（客户端弹锁定提示，
// 不再空领）；提交类（83 道具 / 86 货币）领取时如实扣除持有（旧实现只标记不扣，
// 可无限刷）；领取值改为 unix 秒，供 buildCharGroups 计算冷却 unlockTime
// （countDown 小时，客户端 unlockTime>now 显示 冷却中）。配表 rewards 全空，
// 故回包 rewards 为空（绝不用静态假数值冒充发奖）。
func (h *ActivityExtHandler) HandleGetCharacterTaskReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	taskID := f.Int32(1)
	if taskID <= 0 || h.cfg == nil {
		return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	tc, ok := h.cfg.GetCharHireTask(taskID)
	if !ok || tc == nil {
		return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	params := make([]int32, len(tc.Parameter))
	copy(params, []int32(tc.Parameter))
	obs := h.store.ObserveCharHire(uid, []storage.CharHireObserveItem{{TaskID: taskID, FunType: tc.FunType, Parameter: params}})
	res := obs[taskID]
	maxSched := res.MaxSchedule
	finishTask := func(state int32, unlockTime int32) []byte {
		task := &pb.AjaxCharTask{TaskID: taskID, CurSchedule: maxSched, MaxSchedule: maxSched, State: state, UnlockTime: unlockTime}
		return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_Success), task, nil)
	}
	if claimUnix := h.store.ActExtValue(uid, axKindCharTask, taskID); claimUnix != 0 {
		// 幂等：重复领取返回同一状态，不二次扣道具、不二次发奖。
		unlockTime := int32(0)
		if claimUnix > 100000 && tc.CountDown > 0 {
			unlockTime = claimUnix + tc.CountDown*3600
		}
		return finishTask(2, unlockTime), nil
	}
	if res.Observed < maxSched {
		return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_Locked), nil, nil), nil
	}
	// t8：提交类（83 道具 / 86 货币）会真实扣材，必须回资产增量（10011），
	// 否则客户端本地持有量停在旧值——SetMissionCell 的进度条与"可提交"判定
	// 读的就是本地 ItemDataManager/CoinDataManager（UIHireCtrl.lua:226-233）。
	// 快照只在全部校验通过之后、扣材之前采集，失败路径不产生任何 delta。
	var snap *syncSnapshot
	if tc.FunType == 83 || tc.FunType == 86 {
		snap = takeSyncSnapshot(h.store, uid)
	}
	// 提交类领取即扣除（两阶段 fail-closed：扣失败则不标记，客户端停留可领取）。
	if tc.FunType == 83 {
		if len(params) < 2 || params[0] <= 0 || params[1] <= 0 {
			return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
		}
		if _, ok := h.store.ConsumePlayerItem(uid, params[0], params[1]); !ok {
			return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_Insufficient), nil, nil), nil
		}
	} else if tc.FunType == 86 {
		if len(params) < 2 || params[1] <= 0 {
			return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
		}
		if !h.store.DeductCoinMerged(uid, params[0], params[1]) {
			return pb.MarshalGetCharacterTaskRewardS2C(int32(pb.Err_Insufficient), nil, nil), nil
		}
	}
	nowUnix := h.store.ActExtNowUnix()
	h.store.ActExtMark(uid, axKindCharTask, taskID, nowUnix)
	unlockTime := int32(0)
	if tc.CountDown > 0 {
		if nowUnix > 0 {
			unlockTime = nowUnix + tc.CountDown*3600
		}
	}
	body = finishTask(2, unlockTime)
	if snap != nil {
		return body, snap.diff(h.store, uid)
	}
	return body, nil
}

// HandleGetCharacterGroupReward 处理 270004 GetCharacterGroupReward{groupId=1}。
func (h *ActivityExtHandler) HandleGetCharacterGroupReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil {
		return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	groupID := f.Int32(1)
	if groupID <= 0 || h.cfg == nil {
		return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	if _, ok := h.cfg.GetCharHireGroup(groupID); !ok {
		return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	// t5 修复：组奖励必须有「全组任务均已领取」前置。
	// 旧实现无条件置位：客户端 RefreshGetGroupRewardData（PveDataManager.lua:1420-1443）
	// 收到成功即把该组全部子任务本地涂成 state=2「已领取」，于是"完成度 0/16
	// 但所有条件已完成"（2026-11-06 13:37:01 现场，13:36:58/13:37:00/13:37:01
	// 三次 270004 全被接受）。未全领一律 Locked，且不写任何事实。
	tids := h.cfg.CharHireTaskIDsByGroup(groupID)
	if len(tids) == 0 {
		return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
	}
	claimed := h.store.ActExtAll(uid, axKindCharTask)
	allReceived := true
	for _, tid := range tids {
		if tc, ok := h.cfg.GetCharHireTask(tid); !ok || tc == nil {
			return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_ParamError), nil, nil), nil
		}
		if _, ok := claimed[tid]; !ok {
			allReceived = false
			break
		}
	}
	if !allReceived {
		return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_Locked), nil, nil), nil
	}
	// 幂等：已领过直接回同一状态（State=2 + 该组真实任务数据），不二次置位、不重复发奖。
	// 组奖励内容：CharactertaskmainData_Xls 无 rewards 字段（客户端原始表 1107 字节，
	// 仅 id/name/characterId/characterIcon/plotRole/unlockBg/sort）→ 回空 rewards，
	// 绝不静态编造角色或碎片奖励。
	h.store.ActExtMark(uid, axKindCharGroupRewd, groupID, 1)
	out := pb.AjaxCharGroup{GroupID: groupID, Active: true, State: 2}
	for _, g := range h.buildCharGroups(uid) {
		if g.GroupID == groupID {
			out = g
			break
		}
	}
	return pb.MarshalGetCharacterGroupRewardS2C(int32(pb.Err_Success), &out, nil), nil
}

// ---- M24 奖励树 ----

// HandleGetTreeNodeReward 处理 290002 GetTreeNodeReward{nodeId=1,promotionId=2}。
// 活动行必须存在、open!=0、template==51 且 params.rewardTree.originNode 指向有效树；
// 节点必须存在于 TimeeventrewardtreenodesData_Xls 且归属该树的 TreeID；
// 前置 lastNodes 校验、14 域路由发奖与已领标记在同一存储写锁内原子完成，发奖失败/空结果绝不标已领。
func (h *ActivityExtHandler) HandleGetTreeNodeReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	f, err := pb.ParseFields(body)
	if err != nil || f == nil {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.Err_ParamError), 0, 0, 0, nil), nil
	}
	nodeID, promotionID := f.Int32(1), f.Int32(2)
	if nodeID <= 0 || promotionID <= 0 || h.cfg == nil {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.Err_ParamError), nodeID, promotionID, 0, nil), nil
	}
	promo, ok := h.cfg.GetPromotion(promotionID)
	if !ok || promo == nil || promo.Open == 0 {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.ErrorEnum_ErrorEnum_RewardTreeNotActive), nodeID, promotionID, 0, nil), nil
	}
	treeID, ok := h.cfg.RewardTreeID(promotionID)
	if !ok || promo.Template != 51 {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.Err_ParamError), nodeID, promotionID, 0, nil), nil
	}
	node, ok := h.cfg.GetRewardTreeNode(nodeID)
	if !ok || node == nil || node.TreeID != treeID || node.ItemShowID <= 0 || node.ItemAmount <= 0 {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.Err_ParamError), nodeID, promotionID, 0, nil), nil
	}
	rewards := []*pb.Reward{{
		DefId: agInt32(node.ItemShowID),
		Count: agInt32(node.ItemAmount),
		Type:  agInt32(2),
	}}
	before := takeSyncSnapshot(h.store, uid)
	claimRes := h.store.ClaimTreeNodeReward(uid, axKindTreeNode, nodeID, node.LastNodes, h.cfg, rewards)
	last := rewardTreeLast(claimRes.ClaimedIDs)
	if claimRes.AlreadyClaimed {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.ErrorEnum_ErrorEnum_RewardTreeNodeReceived), nodeID, promotionID, last, nil), nil
	}
	if claimRes.MissingPrev {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.ErrorEnum_ErrorEnum_RewardTreeNodeNotAchieved), nodeID, promotionID, last, nil), nil
	}
	if claimRes.GrantResult == nil || len(claimRes.GrantResult.Rewards) == 0 {
		return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.Err_ParamError), nodeID, promotionID, last, nil), nil
	}
	sync := before.diff(h.store, uid)
	appendGrantResultToSync(h.store, uid, sync, claimRes.GrantResult)
	return pb.MarshalGetTreeNodeRewardS2CFull(int32(pb.Err_Success), nodeID, promotionID, last, rewards), sync
}

func rewardTreeLast(claimed map[int32]int32) int32 {
	last := int32(0)
	for _, id := range axSortedIDs(claimed) {
		if id > last {
			last = id
		}
	}
	return last
}

func (h *ActivityExtHandler) buildCumGears(uid int32, kind string, promotionID int32) []pb.AjaxCumGear {
	claimed := h.store.ActExtAll(uid, kind)
	afm := config.GetActivityFullManager()
	promoGears := afm.GetCumGears(promotionID)
	if len(promoGears) > 0 {
		progress := h.store.GetCumProgress(int64(uid), kind, promotionID)
		gears := make([]pb.AjaxCumGear, 0, len(promoGears))
		for _, g := range promoGears {
			status := int32(0)
			if claimed[cumGearClaimKey(promotionID, g.GearID)] != 0 {
				status = 2
			} else if progress >= int64(g.Cost) {
				status = 1
			}
			gears = append(gears, pb.AjaxCumGear{GearID: g.GearID, Status: status})
		}
		return gears
	}
	ids := axSortedIDs(claimed)
	gears := make([]pb.AjaxCumGear, 0, len(ids))
	for _, key := range ids {
		if promotionID > 0 {
			if key < 1000 || key/1000 != promotionID {
				continue
			}
			gears = append(gears, pb.AjaxCumGear{GearID: key % 1000, Status: 2})
			continue
		}
		gears = append(gears, pb.AjaxCumGear{GearID: key, Status: 2})
	}
	return gears
}

func (h *ActivityExtHandler) buildReturnSigns(uid int32) []pb.AjaxReturnSign {
	got := h.store.ActExtAll(uid, axKindReturnSign)
	ids := axSortedIDs(got)
	signs := make([]pb.AjaxReturnSign, 0, len(ids))
	afm := config.GetActivityFullManager()
	for _, key := range ids {
		sid := key % 100000
		gid := key / 100000
		if sc, ok := afm.GetReturnSignIn(sid); ok && sc != nil {
			gid = sc.GroupID
		}
		signs = append(signs, pb.AjaxReturnSign{SignID: sid, GroupID: gid, Status: 2})
	}
	return signs
}

// ---- M23 / M24 S2C 推送构造器 ----

// BuildRewardTreeNodePush 构造 280001 RewardTreeNodePush（repeated int32 nodeList=1）。
func (h *ActivityExtHandler) BuildRewardTreeNodePush(uid int32, promotionID int32) []byte {
	claimed := h.store.ActExtAll(uid, axKindTreeNode)
	nodeIDs := axSortedIDs(claimed)
	last := int32(0)
	if len(nodeIDs) > 0 {
		last = nodeIDs[len(nodeIDs)-1]
	}
	return pb.MarshalRewardTreeNodePushInts(nodeIDs, last, promotionID)
}
