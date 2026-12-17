package network

import (
	"log"
	"net"

	"server/pb"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载抽卡域：7001/7002/7003/7005/7007/7008/7009/7011。

func (s *TCPServer) handleALLPoolInfo(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rsp, _ := s.gachaHandler.HandleAllPoolInfo(state.uid)
	if b, err := pb.MarshalAllPoolInfoRsp(rsp); err == nil {
		writeTCPPacket(conn, state, pkt.MsgID, b)
	} else {
		log.Printf("[TCP] ALLPoolInfo marshal 失败: %v", err)
		s.sendTCPError(conn, state, 9998)
	}
}

func (s *TCPServer) handleDrawCard(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalDrawCardReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] DrawCard 解析失败: %v", err)
		req = &pb.DrawCardReq{}
	}
	rsp, sync, _ := s.gachaHandler.HandleDrawCard(state.uid, req)
	if b, err := pb.MarshalDrawCardRsp(rsp); err == nil {
		writeTCPPacket(conn, state, pkt.MsgID, b)
	} else {
		log.Printf("[TCP] DrawCard marshal 失败: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	// 10011 夹层 + 7006 同保底组概率同步推（与 HTTP 双通一致）。
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		if sync != nil && (len(sync.AGInfos) > 0 || len(sync.ConsumedItems) > 0 || len(sync.Equips) > 0 || len(sync.Currencies) > 0) {
			pc := &pb.PlayerChangeInfo{Currency: sync.Currencies, Items: sync.ConsumedItems, ArmorGirls: sync.AGInfos, Equips: sync.Equips}
			if pcBytes, err := pb.MarshalPlayerChangeInfo(pc); err == nil && len(pcBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo), pcBytes)
				state.notePushedCurrency(pc.Currency)
			}
		}
		if ptBytes, err := s.gachaHandler.BuildPoolTypePush(state.uid); err == nil && len(ptBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PoolTypePush), ptBytes)
		}
	}
}

func (s *TCPServer) handleCardGetReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalCardGetRewardReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] CardGetReward 解析失败: %v", err)
		req = &pb.CardGetRewardReq{}
	}
	beforeItems := s.playerItems(state.uid)
	rsp, stepSync, _ := s.gachaHandler.HandleCardGetRewardWithSync(state.uid, req)
	if b, err := pb.MarshalCardGetRewardRsp(rsp); err == nil {
		writeTCPPacket(conn, state, pkt.MsgID, b)
		if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
			s.pushHandlerSync(conn, state, state.uid, s.itemSyncSince(state.uid, beforeItems))
			if stepSync != nil && (len(stepSync.AGInfos) > 0 || len(stepSync.Equips) > 0 || len(stepSync.Currencies) > 0) {
				pc := &pb.PlayerChangeInfo{Currency: stepSync.Currencies, ArmorGirls: stepSync.AGInfos, Equips: stepSync.Equips}
				if pcBytes, perr := pb.MarshalPlayerChangeInfo(pc); perr == nil && len(pcBytes) > 0 {
					writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo), pcBytes)
					state.notePushedCurrency(pc.Currency)
				}
			}
		}
	} else {
		log.Printf("[TCP] CardGetReward marshal 失败: %v", err)
		s.sendTCPError(conn, state, 9998)
	}
}

func (s *TCPServer) handleGetHistoryRecord(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalHistoryRecordReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HistoryRecord 解析失败: %v", err)
		req = &pb.HistoryRecordReq{}
	}
	rsp, _ := s.gachaHandler.HandleHistoryRecord(state.uid, req)
	if b, err := pb.MarshalHistoryRecordRsp(rsp); err == nil {
		writeTCPPacket(conn, state, pkt.MsgID, b)
	} else {
		log.Printf("[TCP] HistoryRecord marshal 失败: %v", err)
		s.sendTCPError(conn, state, 9998)
	}
}

func (s *TCPServer) handleDrawCardNew(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	poolID, err := pb.UnmarshalDrawCardNewReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] DrawCardNew 解析失败: %v", err)
	}
	rspBytes, sync, _ := s.gachaHandler.HandleDrawCardNew(state.uid, poolID)
	if rspBytes != nil {
		writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
		if homeOK(rspBytes) {
			if sync != nil && (len(sync.ConsumedItems) > 0 || len(sync.Currencies) > 0 || len(sync.AGInfos) > 0) {
				pc := &pb.PlayerChangeInfo{Currency: sync.Currencies, Items: sync.ConsumedItems, ArmorGirls: sync.AGInfos}
				if pcBytes, err := pb.MarshalPlayerChangeInfo(pc); err == nil && len(pcBytes) > 0 {
					writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo), pcBytes)
				}
			}
			if ptBytes, err := s.gachaHandler.BuildPoolTypePush(state.uid); err == nil && len(ptBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PoolTypePush), ptBytes)
			}
		}
	} else {
		log.Printf("[TCP] DrawCardNew marshal 失败")
		s.sendTCPError(conn, state, 9998)
	}
}

func (s *TCPServer) handleSelectResult(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalSelectResultReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] SelectResult 解析失败: %v", err)
		req = &pb.SelectResultReq{}
	}
	rspBytes, sync, _ := s.gachaHandler.HandleSelectResult(state.uid, req.ID, req.Times)
	if rspBytes != nil {
		writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
		// 10011 夹层（新 AG 显式推；货币快照由分发自动层覆盖）。
		if sync != nil && len(sync.AGInfos) > 0 {
			pc := &pb.PlayerChangeInfo{ArmorGirls: sync.AGInfos}
			if pcBytes, err := pb.MarshalPlayerChangeInfo(pc); err == nil && len(pcBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo), pcBytes)
				state.notePushedCurrency(pc.Currency)
			}
		}
	} else {
		log.Printf("[TCP] SelectResult marshal 失败")
		s.sendTCPError(conn, state, 9998)
	}
}

func (s *TCPServer) handleBuyCard(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalBuyCardReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] BuyCard 解析失败: %v", err)
		req = &pb.BuyCardReq{}
	}
	beforeItems := s.playerItems(state.uid)
	if b, err := s.gachaHandler.HandleBuyCard(state.uid, req); err == nil {
		writeTCPPacket(conn, state, pkt.MsgID, b)
		if homeOK(b) {
			s.pushHandlerSync(conn, state, state.uid, s.itemSyncSince(state.uid, beforeItems))
		}
	} else {
		log.Printf("[TCP] BuyCard marshal 失败: %v", err)
		s.sendTCPError(conn, state, 9998)
	}
}

func (s *TCPServer) handleCardCurrencyTransformClear(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalTransformClearReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] TransformClear 解析失败: %v", err)
		req = &pb.TransformClearReq{}
	}
	beforeItems := s.playerItems(state.uid)
	if b, err := s.gachaHandler.HandleTransformClear(state.uid, req); err == nil {
		writeTCPPacket(conn, state, pkt.MsgID, b)
		if homeOK(b) {
			s.pushHandlerSync(conn, state, state.uid, s.itemSyncSince(state.uid, beforeItems))
		}
	} else {
		log.Printf("[TCP] TransformClear marshal 失败: %v", err)
		s.sendTCPError(conn, state, 9998)
	}
}
