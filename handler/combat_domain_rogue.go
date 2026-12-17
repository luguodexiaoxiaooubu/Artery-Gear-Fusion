package handler

import (
	"google.golang.org/protobuf/proto"

	"server/pb"
)

func int32SliceEqual(a, b []int32) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func rogueRspSucceeded(cmd pb.CmdEnum, rsp []byte) bool {
	if len(rsp) == 0 {
		return false
	}
	switch cmd {
	case pb.CmdEnum_CmdEnum_ConfirmEvent:
		var m pb.ConfirmEvent_S2C
		if err := proto.Unmarshal(rsp, &m); err != nil {
			return false
		}
		return m.GetErrorCode() == int32(pb.Err_Success)
	case pb.CmdEnum_CmdEnum_RogueBattleSettle:
		var m pb.RogueBattleSettle_S2C
		if err := proto.Unmarshal(rsp, &m); err != nil {
			return false
		}
		return m.GetErrorCode() == int32(pb.Err_Success)
	default:
		return pb.RogueErrorCode(rsp) == int32(pb.Err_Success)
	}
}

func (d *CombatDomain) appendSquad71SyncPush(uid int32, cmd pb.CmdEnum, rsp []byte, reply *DomainReply) {
	if !rogueRspSucceeded(cmd, rsp) {
		return
	}
	if push, ok := d.Rogue.BuildSquad71SyncPush(uid); ok {
		reply.Pushes = append(reply.Pushes, push)
	}
}

// ---- M28 肉鸽 ----
// handleRogue 分派 M28 肉鸽域（350000-350019），handled=false 表示该 cmd 不属于本域。
func (d *CombatDomain) handleRogue(uid int32, cmd pb.CmdEnum, body []byte) (reply DomainReply, handled bool) {
	switch cmd {
	case pb.CmdEnum_CmdEnum_GetChapterInfo:
		rsp, sync := d.Rogue.HandleGetChapterInfo(uid, body)
		out := DomainReply{Rsp: rsp, Sync: sync}
		d.appendSquad71SyncPush(uid, cmd, rsp, &out)
		return out, true
	case pb.CmdEnum_CmdEnum_GetSectionInfo:
		return DomainReply{Rsp: d.Rogue.HandleGetSectionInfo(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ConfirmNode:
		return DomainReply{Rsp: d.Rogue.HandleConfirmNode(uid, body)}, true
	case pb.CmdEnum_CmdEnum_ConfirmEvent:
		beforeAssist := d.Rogue.squad71AssistSnapshot(uid)
		rsp, sync := d.Rogue.HandleConfirmEvent(uid, body)
		out := DomainReply{Rsp: rsp, Sync: sync}
		// 仅在支援战姬进阶（afterAssist 非空且变化，客户端不调 UpdateSupportAG）时尾推 1002；
		// Exit/通关结算清空 assist 时由客户端 UIRogueOverCtrl.InitValue:82 读 assist[1] 展示并自行 Toggle 撤下，
		// 随后关闭结算发 350000 再幂等对齐，避免 1002 抢跑清空导致 nil 异常。
		afterAssist := d.Rogue.squad71AssistSnapshot(uid)
		if len(afterAssist) > 0 && !int32SliceEqual(beforeAssist, afterAssist) {
			d.appendSquad71SyncPush(uid, cmd, rsp, &out)
		}
		return out, true
	case pb.CmdEnum_CmdEnum_SetSupportAG:
		// 不尾推 1002：C# HttpClient.OnResultJob 先对整批回包跑完 CallBack，再跑 HttpCmdCallBack；
		// 若此处尾推 1002 提前写入 assist=[id]，随后 UIRogueSupportCtrl.OnSetSupportAGCallBack:211
		// 调用 Toggle 函数 FormationDataManager.UpdateSupportAG(71, id) 会反手撤空 assist，引发进战死循环。
		// 服务端仍于 HandleSetSupportAGWithSync 内权威落盘 71 号队 Assist（重登/350000 兜底对齐）。
		rsp, sync := d.Rogue.HandleSetSupportAGWithSync(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_GetRoguePointReward:
		rsp, sync := d.Rogue.HandleGetRoguePointReward(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_GetRogueHandBookReward:
		rsp, sync := d.Rogue.HandleGetRogueHandBookReward(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_BlessEnhanced:
		rsp, sync := d.Rogue.HandleBlessEnhanced(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_GetRogueHandBook:
		return DomainReply{Rsp: d.Rogue.HandleGetRogueHandBook(uid, body)}, true
	case pb.CmdEnum_CmdEnum_RecoverRogueAG:
		rsp, sync := d.Rogue.HandleRecoverRogueAG(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_RogueBattleSettle:
		beforeAssist := d.Rogue.squad71AssistSnapshot(uid)
		rsp, sync := d.Rogue.HandleRogueBattleSettle(uid, body)
		out := DomainReply{Rsp: rsp, Sync: sync}
		if !int32SliceEqual(beforeAssist, d.Rogue.squad71AssistSnapshot(uid)) {
			d.appendSquad71SyncPush(uid, cmd, rsp, &out)
		}
		return out, true
	case pb.CmdEnum_CmdEnum_GetExploreInfo:
		return DomainReply{Rsp: d.Rogue.HandleGetExploreInfo(uid, body)}, true
	case pb.CmdEnum_CmdEnum_RecoverRogueAGAll:
		rsp, sync := d.Rogue.HandleRecoverRogueAGAll(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_GetRecoverRogueStore:
		return DomainReply{Rsp: d.Rogue.HandleGetRecoverStore(uid, body)}, true
	case pb.CmdEnum_CmdEnum_RecoverAG:
		rsp, sync := d.Rogue.HandleRecoverAG(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_RecoverAllAG:
		rsp, sync := d.Rogue.HandleRecoverAllAG(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_QuitChapterSettle:
		// 不尾推 1002：客户端 Loop 2 回调打开 UIRogueOver，其 InitValue:62-82 需要读取 formation.assist[1]
		// 显示支援战姬并调用 UpdateSupportAG(71, assist[1]) 自行撤下；若 Loop 1 的 1002 抢先清空，
		// 会隐藏支援战姬头像并使 RoguesupportagData_Xls.GetExcelData(nil).supportAgId 抛 Lua nil 异常。
		// 服务端仍于 finalizeRunLocked 内权威清空落盘，关闭结算后 350000/10002 会幂等兜底。
		rsp, sync := d.Rogue.HandleQuitChapterSettle(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_SetRogueAuto:
		return DomainReply{Rsp: d.Rogue.HandleSetRogueAuto(uid, body)}, true
	}
	return DomainReply{}, false
}
