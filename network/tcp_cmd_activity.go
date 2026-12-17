package network

import (
	"encoding/binary"
	"log"
	"net"

	"server/config"
	"server/handler"
	"server/pb"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载活动域：12000-12027、8002、15000-15004、210001-210006、240002-240004、250002-250003、260001-260004、270001-270004、290002、310001-310008。

func (s *TCPServer) handleSign(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalSignReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal Sign: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp, sync := s.signHandler.HandleSign(state.uid, req)
	rspBytes, err := pb.MarshalSignRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal Sign_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleGetActivity(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalGetActivityReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal GetActivity: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp := s.activityHandler.HandleGetActivity(state.uid, req)
	rspBytes, err := pb.MarshalGetActivityRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal GetActivity_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) && s.m12 != nil {
		if ev, ok := config.GetConfigManager().GetActivityEvent(req.ID); ok && ev != nil && ev.MiniGameType == 4 {
			if alchBytes := s.m12.BuildAlchemyPush(state.uid, 1); len(alchBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_AlchemyPush), alchBytes)
				state.alchemyPushSentUID = state.uid
			}
		}
	}
}

func (s *TCPServer) handleGetActivityList(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalGetActivityListReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal GetActivityList: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp := s.activityHandler.HandleGetActivityList(state.uid, req)
	rspBytes, err := pb.MarshalGetActivityListRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal GetActivityList_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleGetActivityTaskReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalGetActivityTaskRewardReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal GetActivityTaskReward: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp, sync := s.activityHandler.HandleGetActivityTaskReward(state.uid, req)
	rspBytes, err := pb.MarshalGetActivityTaskRewardRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal GetActivityTaskReward_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}

	// ── t17 活动三件套 ──────────────────────────────────────────────────────────────
	// ── t26 公共接线4：8002 任务领奖（复用既有领奖处理器，TCP 真实入口）────────────
	// 与 HTTP 侧同一处理器：领奖校验 / 扣发奖 / 存档写入都在 handler 内完成，
	// 成功后 handler 直接给出客户端 TASKINFO 线格式裸字节，这里原样回包并补 10011。
}

func (s *TCPServer) handleGetTaskReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	trReq, err := pb.UnmarshalTaskRewardRequest(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal GetTaskReward: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	before := s.playerItems(state.uid)
	taskBody, code := s.taskHandler.HandleGetTaskReward(state.uid, trReq)
	if code != int32(pb.Err_Success) || len(taskBody) == 0 {
		log.Printf("[TCP] 8002 HandleGetTaskReward uid=%d code=%d", state.uid, code)
		writeTCPPacket(conn, state, pkt.MsgID, binary.AppendUvarint([]byte{0x08}, uint64(code)))
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, taskBody)
	if sync := s.itemSyncSince(state.uid, before); sync != nil {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleActivityStoreList(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	asReq, err := pb.UnmarshalActivityStoreList(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ActivityStoreList: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	asRsp := s.activityHandler.HandleActivityStoreList(state.uid, asReq)
	rspBytes, err := pb.MarshalActivityStoreListS2C(asRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ActivityStoreList_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleBuyActGoods(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	bagReq, err := pb.UnmarshalBuyActGoods(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal BuyActGoods: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	before := s.playerItems(state.uid)
	bagRsp := s.activityHandler.HandleBuyActGoods(state.uid, bagReq)
	rspBytes, err := pb.MarshalBuyActGoodsS2C(bagRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal BuyActGoods_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if bagRsp != nil && bagRsp.ErrorCode == int32(pb.ErrorEnum_ErrorEnum_Success) {
		if sync := s.itemSyncSince(state.uid, before); sync != nil {
			s.pushHandlerSync(conn, state, state.uid, sync)
		}
	}
}

func (s *TCPServer) handleBuyTicketBossTimes(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	btbReq, err := pb.UnmarshalBuyTicketBossTimes(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal BuyTicketBossTimes: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	before := s.playerItems(state.uid)
	btbRsp := s.activityHandler.HandleBuyTicketBossTimes(state.uid, btbReq)
	rspBytes, err := pb.MarshalBuyTicketBossTimesS2C(btbRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal BuyTicketBossTimes_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if btbRsp != nil && btbRsp.ErrorCode == int32(pb.ErrorEnum_ErrorEnum_Success) {
		if sync := s.itemSyncSince(state.uid, before); sync != nil {
			s.pushHandlerSync(conn, state, state.uid, sync)
		}
	}
}

func (s *TCPServer) handleRawSyncCall(conn net.Conn, pkt *TCPPacket, state *tcpConnState, syncFirst bool, fn func(uid int32, body []byte) ([]byte, *handler.HandlerSync)) {
	rsp, sync := fn(state.uid, pkt.BodyBytes)
	if syncFirst && sync != nil {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
	writeTCPPacket(conn, state, pkt.MsgID, rsp)
	if !syncFirst && sync != nil {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleNowEventPass(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleNowEventPass)
}

func (s *TCPServer) handleBuyPass(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleBuyPass)
}

func (s *TCPServer) handleReceiveLevelReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleReceiveLevelReward)
}

func (s *TCPServer) handleBuyLevel(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleBuyLevel)
}

func (s *TCPServer) handleBatchReceive(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleBatchReceive)
}

func (s *TCPServer) handleGetNowEventPass(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleGetNowEventPass)
}

func (s *TCPServer) handleNewReceiveLevelReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleNewReceiveLevelReward)
}

func (s *TCPServer) handleNewBatchReceive(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleNewBatchReceive)
}

func (s *TCPServer) handleBuyPassNew(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleBuyPassNew)
}

func (s *TCPServer) handleBuyLevelNew(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleBuyLevelNew)
}

func (s *TCPServer) handleGetLevelListRewards(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleGetLevelListRewards)
}

func (s *TCPServer) handleGetPassNewGroupConfig(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.pass.HandleGetPassNewGroupConfig)
}

func (s *TCPServer) handleGeTPassTaskReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14Rsp, t14Sync := s.pass.HandleGetBattlePassTaskReward(state.uid, pkt.BodyBytes)
	writeTCPPacket(conn, state, pkt.MsgID, t14Rsp)
	if t14Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, t14Sync)
	}
	// 310009 BattlePassTaskPush：领奖成功后任务状态（ACQUIRED / 日周窗口切换）必须即时下发。
	//
	// 客户端 NewPassportDataManager 的任务列表只由 310009 刷新
	// （client_dump/lua/Data/DataManager.lua:663 注册、:6961-6967 按 taskId 打补丁），
	// 只回 310008 的话面板会停在「可领取」，直到下次登录重拉 310000 才变。
	// HTTP 侧同构逻辑见 network/http_cmd_activity.go:614-620。
	//
	// 【只在真成功时发】passTaskRewardSucceeded 要求 errorCode==Success：
	// HandleGetBattlePassTaskReward 只在**至少一条任务真的领取成功**时返回 Success，
	// 参数错误/不满足条件一律返回错误码。拒绝路径绝不下发「已领取」补丁，
	// 否则客户端面板会与存档事实不一致（t14 rev7 明确要求）。
	if !passTaskRewardSucceeded(t14Rsp) {
		return
	}
	push := s.pass.BuildBattlePassTaskPush(state.uid)
	if len(push) == 0 {
		log.Printf("[TCP] skip 310009 BattlePassTaskPush: empty payload (uid=%d)", state.uid)
		return
	}
	writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_BattlePassTaskPush), push)
	log.Printf("[TCP] Pushed 310009 BattlePassTaskPush uid=%d bytes=%d", state.uid, len(push))
}

// passTaskRewardSucceeded 判定 310008 回包是否「真的发放了奖励」。
//
// GetBattlePassTaskRewardS2C: field1 errorCode / field2 taskInfo / field3 rewards。
// HandleGetBattlePassTaskReward 的返回约定：参数错误 → Err_ParamError；
// 一条都没领到 → NotUpToCondition；只有确实领到（taskInfos 非空）才 Success。
// 因此 errorCode==Success 就是「本次真的有领取」的充分判据。
func passTaskRewardSucceeded(rsp []byte) bool {
	if len(rsp) == 0 {
		return false
	}
	f, err := pb.ParseFields(rsp)
	if err != nil || f == nil {
		return false
	}
	return f.Int32(1) == int32(pb.Err_Success)
}

func (s *TCPServer) handleFinishJigsaw(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleFinishJigsaw)
}

func (s *TCPServer) handleFinishBigJigsaw(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleFinishBigJigsaw)
}

func (s *TCPServer) handleJigsawRedPoint(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleJigsawRedPoint)
}

func (s *TCPServer) handleFinishLevelGameSection(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleFinishLevelGameSection)
}

func (s *TCPServer) handleReasoning(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleReasoning)
}

func (s *TCPServer) handleCumRechargeReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetCumReward)
}

func (s *TCPServer) handleCumConsumeReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetCumConsumeReward)
}

func (s *TCPServer) handleGetReturnReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetReturnReward)
}

func (s *TCPServer) handleGetReturnSignReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetReturnSignReward)
}

func (s *TCPServer) handleGlobalBossMain(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGlobalBossMain)
}

func (s *TCPServer) handleGlobalBossRankList(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGlobalBossRankList)
}

func (s *TCPServer) handleGlobalBossSettleAccounts(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGlobalBossSettleAccounts)
}

func (s *TCPServer) handleGetGlobalBossStepReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetGlobalBossStepReward)
}

func (s *TCPServer) handleCharacterTaskMain(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleCharacterTaskMain)
}

func (s *TCPServer) handleActivateCharacterGroup(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleActivateCharacterGroup)
}

func (s *TCPServer) handleGetCharacterTaskReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetCharacterTaskReward)
}

func (s *TCPServer) handleGetCharacterGroupReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetCharacterGroupReward)
}

func (s *TCPServer) handleGetTreeNodeReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.actExt.HandleGetTreeNodeReward)
}

func (s *TCPServer) handleGetRandomStore(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleGetRandomStore)
}

func (s *TCPServer) handleBuyRandomGoods(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleBuyRandomGoods)
}

func (s *TCPServer) handleRefreshRandomStore(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleRefreshRandomStore)
}

func (s *TCPServer) handleEventStoreList(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleEventStoreList)
}

func (s *TCPServer) handleAlchemyExplore(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleAlchemyExplore)
}

func (s *TCPServer) handleAlchemyExploreCancel(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleAlchemyExploreCancel)
}

func (s *TCPServer) handleAlchemyExploreFinish(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleAlchemyExploreFinish)
}

func (s *TCPServer) handleAlchemyTaskFinish(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleAlchemyTaskFinish)
}

func (s *TCPServer) handleGetPointRankReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	s.handleRawSyncCall(conn, pkt, state, false, s.m12.HandleGetPointRankReward)
}
