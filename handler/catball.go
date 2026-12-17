package handler

// ============================================================================
// t5 日常作战：猫球难题（320000~320007）协议处理
//
// CmdID 真源 client_dump/protos/CmdDefine.proto:470-477；
// 客户端发送端 client_dump/lua/Logic/RequestCenter.lua:2586-2653；
// 客户端回调 client_dump/lua/UI/Misc/UICatBallProblemCtrl.lua:604-607 与
// client_dump/lua/Logic/Map/MapUIControl.lua:45。
//
// 回调注册实况（严格照抄，不做假设）：
//   - 320003 GetCurProblem    → UICatBallProblemCtrl.lua:654-658，仅判 errorCode，
//     Success 即打开 UICatBallProblem_Formation 编队面板。
//   - 320002 ExtraBuy         → :618-625，重取 GetCatBallGroup() 刷网格。
//   - 320006 GetWinCountReward→ :627-652，本地把 winCount 减 demand。
//   - 320007 CatBallSkipCouponSettle → :660-665，Success 即刷新。
//   - 320005 CatBallSettleAccounts → MapUIControl.lua:249-263，仅判 errorCode，
//     Success 即断开 battle socket 并弹 UICatBallSettlement。
//   - 320004 CatBallChoiceSection → DataManager.lua:688,7263-7283 已注册
//     OnCatBallChoiceSectionCallBack（按 ChoiceSection_S2C 解析主回包并调
//     SetBattleServer + MapHelper.BuildAndLoad()），服务端仅回主包 320004，
//     不再尾推重复的 2002。
// ============================================================================

import (
	"log"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// CatBallHandler serves the cat-ball problem (日常作战 → 猫球难题) protocol family.
type CatBallHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewCatBallHandler creates a CatBallHandler.
func NewCatBallHandler(store *storage.Store, cfg *config.ConfigManager) *CatBallHandler {
	return &CatBallHandler{store: store, cfg: cfg}
}

// CatBallErrorCode 把 storage 哨兵错误翻成客户端可识别的 ErrorEnum。
//
// 供 handler 与 http_cmd_activity.go（320004）共用，绝不回 9998。
func CatBallErrorCode(err error) int32 {
	switch err {
	case nil:
		return int32(pb.Err_Success)
	case storage.ErrCatBallNoGroup, storage.ErrCatBallNoProblem, storage.ErrCatBallNoActiveBattle:
		return int32(pb.Err_ParamError)
	case storage.ErrCatBallNotOpen:
		return int32(pb.Err_CatBallNotOpen) // 31004
	case storage.ErrCatBallMaintenance:
		return int32(31006) // I18nData_Xls_3.lua:19150 Neterrormsg_msg_31006="猫球难题正在维护"（ErrorDefine.proto 未定义常量）
	case storage.ErrCatBallAlreadyInLevel:
		return int32(pb.ErrorEnum_ErrorEnum_CatBallAlreadyInLevel) // 31007
	case storage.ErrCatBallNotCleared:
		return int32(pb.Err_NotPassCurProblem) // 31008
	case storage.ErrCatBallPowerShort:
		return int32(pb.ErrorEnum_ErrorEnum_NoPower) // 5013
	case storage.ErrCatBallCostShort:
		return int32(pb.Err_CostNotEnough) // 320002
	case storage.ErrCatBallNoTimes:
		return int32(pb.Err_CatBallDefaultUsed) // 31001
	case storage.ErrCatBallBuyLimit:
		return int32(pb.Err_CatBallExtraBuyNumLimit) // 31003
	case storage.ErrCatBallNoSkipItem:
		return int32(pb.Err_SkipCouponNotEnough) // 31009
	case storage.ErrCatBallNoWinReward:
		return int32(pb.Err_WinCountNotEnough) // 31005
	}
	log.Printf("[CATBALL] unmapped error: %v", err)
	return int32(pb.Err_ParamError)
}

func catBallErr(err error) int32 {
	return CatBallErrorCode(err)
}

// catBallGetCurProblemResponse 装配 320003 GetCurProblem_S2C 回包。
//
// problem 为空（含 err==nil 的异常路径：BuildCatBallProblem 在读配表竞态下返回 nil）
// 必须 fail-closed 回参数错误。客户端
//   - DataManager.lua:7191-7201 无条件 SetCurProblem(msg.problem)；
//   - UICatBallProblemCtrl.lua:654-658 只判 errorCode，Success 就打开编队面板。
//
// 回 Success + 空 Problem 等于让客户端拿 nil 建面板（LuaException / 空候选池 / 打不了）。
func catBallGetCurProblemResponse(problem *pb.Problem, err error) *pb.GetCurProblem_S2C {
	if err != nil {
		return &pb.GetCurProblem_S2C{ErrorCode: proto.Int32(catBallErr(err))}
	}
	if problem == nil {
		return &pb.GetCurProblem_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError))}
	}
	return &pb.GetCurProblem_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		Problem:   problem,
	}
}

// HandleGetCurProblem (320003) 设定并返回当前关卡，回包驱动编队面板。
func (h *CatBallHandler) HandleGetCurProblem(uid int32, req *pb.GetCurProblem) (*pb.GetCurProblem_S2C, error) {
	problem, err := h.store.CatBallGetCurProblem(uid, req.GetGroupId(), req.GetProblemId())
	if err == nil && problem == nil {
		log.Printf("[CATBALL] 320003 empty problem uid=%d group=%d problem=%d",
			uid, req.GetGroupId(), req.GetProblemId())
	}
	return catBallGetCurProblemResponse(problem, err), nil
}

// HandleExtraBuy (320002) 购买一次额外挑战次数。
func (h *CatBallHandler) HandleExtraBuy(uid int32, req *pb.ExtraBuy) (*pb.ExtraBuy_S2C, error) {
	group, err := h.store.CatBallExtraBuy(uid, req.GetGroupId())
	code := catBallErr(err)
	resp := &pb.ExtraBuy_S2C{ErrorCode: proto.Int32(code)}
	if err != nil {
		return resp, nil
	}
	if group != nil {
		resp.GroupId = proto.Int32(group.GetId())
		resp.NewGroupIndo = group
	}
	return resp, nil
}

// HandleGetWinCountReward (320006) 领取胜场阶段奖。
func (h *CatBallHandler) HandleGetWinCountReward(uid int32, _ *pb.GetWinCountReward) (*pb.GetWinCountReward_S2C, error) {
	rewards, winCount, err := h.store.CatBallClaimWinReward(uid)
	resp := &pb.GetWinCountReward_S2C{
		ErrorCode: proto.Int32(catBallErr(err)),
		Rewards:   rewards,
		WinCount:  proto.Int32(winCount),
	}
	return resp, nil
}

// HandleSkipCouponSettle (320007) 跳过券直接结算当前子关为胜利。
func (h *CatBallHandler) HandleSkipCouponSettle(uid int32, req *pb.CatBallSkipCouponSettle) (*pb.CatBallSkipCouponSettle_S2C, error) {
	rewards, winCount, group, err := h.store.CatBallSkip(uid, req.GetGroupId(), req.GetProblemId())
	resp := &pb.CatBallSkipCouponSettle_S2C{
		ErrorCode: proto.Int32(catBallErr(err)),
		Rewards:   rewards,
		WinCount:  proto.Int32(winCount),
	}
	if err == nil && group != nil {
		resp.NewGroupIndo = group
	}
	return resp, nil
}

// HandleSettleAccounts (320005) 猫球战斗结算（唯一入口，含中途退出）。
//
// 分流真源 client_dump/lua/Common/Utility.lua:14745-14781：MapType == Catball(19)
// 时客户端只发 320005，不发明细 2003；中途退出（2009 QuitSection）后
// DataManager.lua:2506 的 OnQuitSectionCallBack 也走同一路径 ⇒ isQuit 由服务端
// 从存档态与胜利台账判定，请求里的 isQuit 仅作提示。
func (h *CatBallHandler) HandleSettleAccounts(uid int32, req *pb.CatBallSettleAccounts) (*pb.CatBallSettleAccounts_S2C, error) {
	res, err := h.store.CatBallSettle(uid, req.GetIsQuit())
	code := catBallErr(err)
	resp := &pb.CatBallSettleAccounts_S2C{
		ErrorCode:  proto.Int32(code),
		IsQuit:     proto.Bool(req.GetIsQuit()),
		DemageInfo: []*pb.DemageInfo{},
	}
	if err != nil {
		return resp, nil
	}
	if res != nil {
		var records []model.BattleDamageRecord
		if res.SectionID != 0 {
			records = h.store.ConsumeBattleDamageRecords(uid, res.SectionID)
		}
		if len(records) == 0 {
			records = h.store.ConsumeBattleDamageRecords(uid, 0)
		}
		resp.DemageInfo = mapBattleDamageInfos(records, -1, true)
		resp.IsWin = proto.Bool(res.IsWin)
		resp.IsQuit = proto.Bool(res.IsQuit)
		resp.CoinCount = proto.Int32(res.CoinCount)
		resp.Reward = res.Rewards
		resp.ShowId = proto.Int32(res.ShowID)
		if res.NewGroup != nil {
			resp.NewGroupIndo = res.NewGroup
		}
	}
	return resp, nil
}

// HandleGetCatEquipAG (320000) 取指定猫球装备/流派的战姬详情。
//
// 真源：UICatBallProblem_FormationCtrl.lua:890-921 与 RequestCenter.lua:2615-2619
// （参数是 equipId + strengthId，回包 AgInfo 供编队预览刷新）。
func (h *CatBallHandler) HandleGetCatEquipAG(uid int32, req *pb.GetCatEquipAG) (*pb.GetCatEquipAG_S2C, error) {
	tpl, ok := h.cfg.GetCatballStrength(req.GetStrengthId())
	if !ok || tpl == nil {
		return &pb.GetCatEquipAG_S2C{
			EquipId:   proto.Int32(req.GetEquipId()),
			ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
		}, nil
	}
	if req.GetEquipId() != 0 && !storage.CatBallEquipAllowedForStrength(tpl, req.GetEquipId()) {
		return &pb.GetCatEquipAG_S2C{
			EquipId:   proto.Int32(req.GetEquipId()),
			ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
		}, nil
	}
	agInfo := h.store.CatBallStrengthArmorGirlInfoWithEquip(uid, tpl, req.GetEquipId())
	return &pb.GetCatEquipAG_S2C{
		EquipId:   proto.Int32(req.GetEquipId()),
		AgInfo:    agInfo,
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
	}, nil
}

// HandleSaveCatBallEquipAG (320001) 保存猫球编队的装备/流派选择。
func (h *CatBallHandler) HandleSaveCatBallEquipAG(uid int32, req *pb.SaveCatBallEquipAG) (*pb.SaveCatBallEquipAG_S2C, error) {
	agInfo, err := h.store.CatBallSaveEquipAG(uid, req.GetAgId(), req.GetEquipId(), req.GetStrengthId())
	resp := &pb.SaveCatBallEquipAG_S2C{
		EquipId:   proto.Int32(req.GetEquipId()),
		AgInfo:    agInfo,
		ErrorCode: proto.Int32(catBallErr(err)),
	}
	return resp, nil
}
