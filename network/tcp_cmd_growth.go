package network

import (
	"encoding/binary"
	"log"
	"net"

	"server/handler"
	"server/pb"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载装备与战姬养成域：4001/4006-4016/4023/4026-4066。

func (s *TCPServer) handleEquipIntensify(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalEquipIntensifyReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlEquipIntensify: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	// 4006 会扣强化石，而强化石在 t19/t30 之后就是普通道具（items）。
	// EquipIntensifyRsp 没有 items 字段，故按"操作前后背包终值差"补一条 10011
	// （与 8002 领奖同构，见 tcp_push_common.go:283-318）。
	// 失败路径差分结果为空，pushHandlerSync 内部会直接跳过，不会误推。
	beforeItems := s.playerItems(state.uid)
	beforeAGs := s.armorGirlSignatures(state.uid)
	rsp := s.equipHandler.HandleEquipIntensify(state.uid, req)
	rspBytes, err := pb.MarshalEquipIntensifyRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlEquipIntensify_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	sync := s.itemSyncSince(state.uid, beforeItems)
	if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
		if sync == nil {
			sync = &handler.HandlerSync{}
		}
		sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
	}
	s.pushHandlerSync(conn, state, state.uid, sync)
}

func (s *TCPServer) handleArmorGirlUpLevel(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalArmorGirlUpLevelReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlUpLevel: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeItems := s.playerItems(state.uid)
	beforeAGs := s.armorGirlSignatures(state.uid)
	rsp := s.armorGirlHandler.HandleArmorGirlUpLevel(state.uid, req)
	rspBytes, err := pb.MarshalArmorGirlUpLevelRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlUpLevel_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		sync := s.itemSyncSince(state.uid, beforeItems)
		if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
			if sync == nil {
				sync = &handler.HandlerSync{}
			}
			sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
		}
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleArmorGirlUpStar(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalArmorGirlUpStarReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlUpStar: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeAGs := s.armorGirlSignatures(state.uid)
	rsp := s.armorGirlHandler.HandleArmorGirlUpStar(state.uid, req)
	rspBytes, err := pb.MarshalArmorGirlUpStarRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlUpStar_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
			s.pushGrowthSync10011(conn, state, state.uid, nil, changedAGs)
		}
	}
	// 货币与 PlayerStat 增量由 handleConn 统一快照机制自动补推 10011，避免重复推包；
	// 狗粮删除由回包 usedId 驱动客户端 LocalDelete（与 4036 同构）。
}

func (s *TCPServer) handleArmorGirlEquipLock(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalEquipLockReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlEquipLock: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp := s.equipExtHandler.HandleEquipLock(state.uid, req)
	rspBytes, err := pb.MarshalEquipLockRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlEquipLock_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleArmorGirlEquipSale(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalEquipSaleReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlEquipSale: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp, sync := s.equipExtHandler.HandleEquipSale(state.uid, req)
	rspBytes, err := pb.MarshalEquipSaleRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlEquipSale_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleItemResolve(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	infos, err := pb.UnmarshalItemResolveReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ItemResolve: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp, sync := s.itemSellHandler.HandleItemResolve(state.uid, infos)
	rspBytes, err := pb.MarshalItemResolveRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ItemResolve_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleArmorGirlEquipRecast(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := pb.UnmarshalEquipRecastReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlEquipRecast: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp, sync := s.equipExtHandler.HandleEquipRecast(state.uid, req)
	rspBytes, err := pb.MarshalEquipRecastRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlEquipRecast_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleArmorGirlEquipMake(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req, err := handler.UnmarshalArmorGirlEquipMakeReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlEquipMake: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rsp, sync := s.equipExtHandler.HandleArmorGirlEquipMake(state.uid, req)
	rspBytes, err := handler.MarshalArmorGirlEquipMakeRsp(rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlEquipMake_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if rsp != nil && rsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleEquipCompose(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	composeReq, err := pb.UnmarshalEquipComposeReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal EquipCompose: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	composeRsp, composeSync := s.equipExtHandler.HandleEquipComposeWithSync(state.uid, composeReq)
	if composeRsp != nil && composeRsp.ErrorCode != int32(pb.Err_Success) {
		log.Printf("[TCP] EquipCompose(4023) rejected uid=%d master=%d slave=%d type=%d inherit=%v errCode=%d",
			state.uid, composeReq.Master, composeReq.Slave, composeReq.Type, composeReq.Inherit, composeRsp.ErrorCode)
	}
	composeBytes, err := pb.MarshalEquipComposeRsp(composeRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EquipCompose_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, composeBytes)
	if composeRsp != nil && composeRsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, composeSync)
	}
}

func (s *TCPServer) handleAddEquipPreinstall(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	addPreReq, err := pb.UnmarshalAddEquipPreinstallReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal AddEquipPreinstall: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	addPreRsp := s.equipExtHandler.HandleAddEquipPreinstall(state.uid, addPreReq)
	addPreBytes, err := pb.MarshalAddEquipPreinstallRsp(addPreRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal AddEquipPreinstall_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, addPreBytes)
}

func (s *TCPServer) handleRemoveEquipPreinstall(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rmPreReq, err := pb.UnmarshalRemoveEquipPreinstallReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal RemoveEquipPreinstall: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rmPreRsp := s.equipExtHandler.HandleRemoveEquipPreinstall(state.uid, rmPreReq)
	rmPreBytes, err := pb.MarshalRemoveEquipPreinstallRsp(rmPreRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal RemoveEquipPreinstall_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rmPreBytes)

	// ---- t5 首批协议：签到 / 活动（12000 / 12003）---------------------------
	// ---- t42 装备成长：洗练、注能与背包扩容 -------------------------------
}

func (s *TCPServer) handleEquipRemould(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	workshopReq, err := pb.UnmarshalEquipRemouldReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal EquipRemould: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	workshopRsp, sync := s.equipExtHandler.HandleEquipRemould(state.uid, workshopReq)
	workshopBytes, err := pb.MarshalEquipRemouldRsp(workshopRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EquipRemould_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, workshopBytes)
	if workshopRsp != nil && workshopRsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleEquipRemouldChoice(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	workshopReq, err := pb.UnmarshalEquipRemouldChoiceReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal EquipRemouldChoice: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeAGs := s.armorGirlSignatures(state.uid)
	workshopRsp, sync := s.equipExtHandler.HandleEquipRemouldChoice(state.uid, workshopReq)
	workshopBytes, err := pb.MarshalEquipRemouldChoiceRsp(workshopRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EquipRemouldChoice_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, workshopBytes)
	if workshopRsp != nil && workshopRsp.ErrorCode == int32(pb.Err_Success) {
		var existingAGs []*pb.ArmorGirlInfo
		if sync != nil {
			existingAGs = sync.ArmorGirls
		}
		if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, existingAGs); len(changedAGs) > 0 {
			if sync == nil {
				sync = &handler.HandlerSync{}
			}
			sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
		}
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleEquipRemouldFullEnergy(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	workshopReq, err := pb.UnmarshalEquipRemouldFullEnergyReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal EquipRemouldFullEnergy: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeAGs := s.armorGirlSignatures(state.uid)
	workshopRsp, sync := s.equipExtHandler.HandleEquipRemouldFullEnergy(state.uid, workshopReq)
	workshopBytes, err := pb.MarshalEquipRemouldFullEnergyRsp(workshopRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EquipRemouldFullEnergy_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, workshopBytes)
	if workshopRsp != nil && workshopRsp.ErrorCode == int32(pb.Err_Success) {
		var existingAGs []*pb.ArmorGirlInfo
		if sync != nil {
			existingAGs = sync.ArmorGirls
		}
		if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, existingAGs); len(changedAGs) > 0 {
			if sync == nil {
				sync = &handler.HandlerSync{}
			}
			sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
		}
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleEquipBackpackExpansion(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	workshopReq, err := pb.UnmarshalEquipBackpackExpansionReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal EquipBackpackExpansion: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	workshopRsp, sync := s.equipExtHandler.HandleEquipBackpackExpansion(state.uid, workshopReq)
	workshopBytes, err := pb.MarshalEquipBackpackExpansionRsp(workshopRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EquipBackpackExpansion_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, workshopBytes)
	if workshopRsp != nil && workshopRsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, sync)
	}
}

func (s *TCPServer) handleHangarExpansion(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	hangarReq, err := pb.UnmarshalHangarExpansionReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal HangarExpansion: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	hangarRsp := s.armorGirlHandler.HandleHangarExpansion(state.uid, hangarReq)
	hangarBytes, err := pb.MarshalHangarExpansionRsp(hangarRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal HangarExpansion_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, hangarBytes)
}

func (s *TCPServer) handleArmorGirlSale(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	saleReq, err := pb.UnmarshalArmorGirlSaleReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlSale: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	saleRsp, saleSync := s.armorGirlHandler.HandleArmorGirlSale(state.uid, saleReq)
	saleBytes, err := pb.MarshalArmorGirlSaleRsp(saleRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlSale_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, saleBytes)
	if saleRsp != nil && saleRsp.ErrorCode == int32(pb.Err_Success) {
		// pushHandlerSync 经 buildPlayerChangeFromSync 已包含 SuperCatBalls，不再二次推 10011。
		s.pushHandlerSync(conn, state, state.uid, saleSync)
	}
}

func (s *TCPServer) handleArmorGirlChangeFashion(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	fashionReq, err := pb.UnmarshalArmorGirlChangeFashionReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlChangeFashion: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	fashionRsp := s.armorGirlHandler.HandleArmorGirlChangeFashion(state.uid, fashionReq)
	fashionBytes, err := pb.MarshalArmorGirlChangeFashionRsp(fashionRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlChangeFashion_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, fashionBytes)
	if fashionRsp != nil && fashionRsp.ErrorCode == int32(pb.Err_Success) {
		if push4025, ok := s.m04.BuildFashionChangePush(state.uid, []int32{fashionReq.ArmorGirlID}); ok {
			writeTCPPacket(conn, state, push4025.CmdID, push4025.Body)
		}
		if fashionRsp.ArmorGirl != nil {
			if pcBytes, perr := pb.MarshalPlayerChangeInfo(&pb.PlayerChangeInfo{
				ArmorGirls: []*pb.ArmorGirlInfo{fashionRsp.ArmorGirl},
			}); perr == nil && len(pcBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), pcBytes)
			}
		}
	}
}

func (s *TCPServer) handleArmorGirlWeaponLevelUp(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	wuFields, err := pb.ParseFields(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to parse ArmorGirlWeaponLevelUp: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	wuRsp, wuSync := s.armorGirlWeaponHandler.HandleArmorGirlWeaponLevelUpSync(state.uid, &handler.ArmorGirlWeaponLevelUpReq{ID: wuFields.Int32(1)})
	if wuRsp == nil {
		log.Printf("[TCP] wuRsp is nil uid=%d msgId=%d", state.uid, pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	wuBytes, err := marshalArmorGirlWeaponLevelUpRsp(wuRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlWeaponLevelUp_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	if wuRsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, wuSync)
	}
	writeTCPPacket(conn, state, pkt.MsgID, wuBytes)
}

func (s *TCPServer) handleArmorGirlWeaponLevelUnlockUp(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	buFields, err := pb.ParseFields(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to parse ArmorGirlWeaponLevelUnlockUp: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	buRsp, buSync := s.armorGirlWeaponHandler.HandleArmorGirlWeaponLevelUnlockUpSync(state.uid, &handler.ArmorGirlWeaponLevelUnlockUpReq{ID: buFields.Int32(1)})
	if buRsp == nil {
		log.Printf("[TCP] buRsp is nil uid=%d msgId=%d", state.uid, pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	if buRsp.ErrorCode == int32(pb.Err_Success) {
		s.pushHandlerSync(conn, state, state.uid, buSync)
	}
	writeTCPPacket(conn, state, pkt.MsgID, marshalArmorGirlWeaponLevelUnlockUpRsp(buRsp))
}

func (s *TCPServer) handleMarkEquip(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	markReq, err := pb.UnmarshalMarkEquipReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal MarkEquip: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	markRsp := s.equipExtHandler.HandleEquipMark(state.uid, markReq)
	markBytes, err := pb.MarshalMarkEquipRsp(markRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal MarkEquip_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, markBytes)
}

func (s *TCPServer) handleEquipCasting(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	castFields, err := pb.ParseFields(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to parse EquipCasting: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeAGs := s.armorGirlSignatures(state.uid)
	castReq := &handler.EquipCastingReq{EquipID: castFields.Int32(1)}
	castRsp, castSync := s.equipExtHandler.HandleEquipCasting(state.uid, castReq)
	if castRsp != nil && castRsp.ErrorCode == int32(pb.Err_Success) {
		var existingAGs []*pb.ArmorGirlInfo
		if castSync != nil {
			existingAGs = castSync.ArmorGirls
		}
		if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, existingAGs); len(changedAGs) > 0 {
			if castSync == nil {
				castSync = &handler.HandlerSync{}
			}
			castSync.ArmorGirls = append(castSync.ArmorGirls, changedAGs...)
		}
		s.pushHandlerSync(conn, state, state.uid, castSync)
	}
	if castRsp == nil {
		log.Printf("[TCP] castRsp is nil uid=%d msgId=%d", state.uid, pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, binary.AppendUvarint([]byte{0x08}, uint64(castRsp.ErrorCode)))
}

func (s *TCPServer) pushGrowthSync10011(conn net.Conn, state *tcpConnState, uid int32, sync *handler.HandlerSync, agInfos []*pb.ArmorGirlInfo) {
	if conn == nil {
		return
	}
	pc := buildPlayerChangeFromSync(s.store, uid, sync, agInfos)
	if pc == nil {
		return
	}
	payload, err := pb.MarshalPlayerChangeInfo(pc)
	if err != nil || len(payload) == 0 {
		log.Printf("[TCP] skip 10011 growth sync uid=%d: %v", uid, err)
		return
	}
	writeTCPPacket(conn, state, pb.CmdPlayerChangeInfo, payload)
	state.notePushedCurrency(pc.Currency)
	log.Printf("[TCP] Pushed 10011 (growth sync) uid=%d currency=%d items=%d armorGirls=%d",
		uid, len(pc.Currency), len(pc.Items), len(pc.ArmorGirls))
}

func (s *TCPServer) handleArmorGirlSkillIntensifyReturn(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14Req, err := pb.UnmarshalArmorGirlSkillIntensifyReturnReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlSkillIntensifyReturn: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeAGs := s.armorGirlSignatures(state.uid)
	t14Rsp, t14Sync := s.armorGirlHandler.HandleArmorGirlSkillResetWithSync(state.uid, t14Req)
	rspBytes, err := pb.MarshalArmorGirlSkillIntensifyReturnRsp(t14Rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlSkillIntensifyReturn_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	var existingAGs []*pb.ArmorGirlInfo
	if t14Sync != nil {
		existingAGs = t14Sync.ArmorGirls
	}
	changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, existingAGs)
	s.pushGrowthSync10011(conn, state, state.uid, t14Sync, changedAGs)
}

func (s *TCPServer) handleArmorGirlRankReturn(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14Req, err := pb.UnmarshalArmorGirlRankReturnReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlRankReturn: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	t14Rsp, t14Sync, changedAGs := s.armorGirlHandler.HandleArmorGirlRankReturnWithSync(state.uid, t14Req)
	rspBytes, err := pb.MarshalArmorGirlRankReturnRsp(t14Rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlRankReturn_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	s.pushGrowthSync10011(conn, state, state.uid, t14Sync, changedAGs)
}

func (s *TCPServer) handleArmorGirlReturn(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14Req, err := pb.UnmarshalArmorGirlReturnReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal ArmorGirlReturn: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	t14Rsp, t14Sync, changedAGs := s.armorGirlHandler.HandleArmorGirlReturnWithSync(state.uid, t14Req)
	rspBytes, err := pb.MarshalArmorGirlReturnRsp(t14Rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal ArmorGirlReturn_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	s.pushGrowthSync10011(conn, state, state.uid, t14Sync, changedAGs)
}

func (s *TCPServer) handleTechTreeGetReward(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14Req, err := pb.UnmarshalTechTreeGetRewardReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal TechTreeGetReward: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	t14Rsp, t14Sync := handler.HandleTechTreeGetRewardWithSync(state.uid, t14Req)
	rspBytes, err := pb.MarshalTechTreeGetRewardRsp(t14Rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal TechTreeGetReward_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if t14Rsp != nil && t14Rsp.ErrorCode == int32(pb.ErrorEnum_ErrorEnum_Success) {
		if push4038, perr := handler.BuildTechTreeInfoPush(state.uid); perr == nil && len(push4038) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_TechTreeInfoPush), push4038)
		}
	}
	if t14Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, t14Sync)
	}
}

func (s *TCPServer) handleGetTechTree(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14NoReq := handler.HandleGetTechTree(state.uid)
	rspBytes, err := pb.MarshalGetTechTreeRsp(t14NoReq)
	if err != nil {
		log.Printf("[TCP] Failed to marshal GetTechTree_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleEquipAwake(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	t14Req, err := pb.UnmarshalEquipAwakeReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal EquipAwake: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeAGs := s.armorGirlSignatures(state.uid)
	t14Rsp, t14Sync := s.equipExtHandler.HandleEquipAwake(state.uid, t14Req)
	rspBytes, err := pb.MarshalEquipAwakeRsp(t14Rsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EquipAwake_s2c: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	var existingAGs []*pb.ArmorGirlInfo
	if t14Sync != nil {
		existingAGs = t14Sync.ArmorGirls
	}
	if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, existingAGs); len(changedAGs) > 0 {
		if t14Sync == nil {
			t14Sync = &handler.HandlerSync{}
		}
		t14Sync.ArmorGirls = append(t14Sync.ArmorGirls, changedAGs...)
	}
	if t14Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, t14Sync)
	}
}

func (s *TCPServer) handleSuperCatBallMark(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleMark(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleMark error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}

func (s *TCPServer) handleAddArmorGirlHeart(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqMsg, err := handler.DecodeAddArmorGirlHeartReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal AddArmorGirlHeartReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeItems := s.playerItems(state.uid)
	beforeAGs := s.armorGirlSignatures(state.uid)
	rspBytes, pushBytes, err := s.favorHandler.HandleAddArmorGirlHeart(state.uid, reqMsg)
	if err != nil {
		log.Printf("[TCP] HandleAddArmorGirlHeart error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if len(pushBytes) > 0 {
		writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush), pushBytes)
	}
	sync := s.itemSyncSince(state.uid, beforeItems)
	if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
		if sync == nil {
			sync = &handler.HandlerSync{}
		}
		sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
	}
	s.pushHandlerSync(conn, state, state.uid, sync)
}

func (s *TCPServer) handleUnlcokFavor(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqMsg, err := handler.DecodeUnlockFavorReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal UnlockFavorReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeItems := s.playerItems(state.uid)
	beforeAGs := s.armorGirlSignatures(state.uid)
	rspBytes, err := s.favorHandler.HandleUnlockFavor(state.uid, reqMsg)
	if err != nil {
		log.Printf("[TCP] HandleUnlockFavor error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	sync := s.itemSyncSince(state.uid, beforeItems)
	if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
		if sync == nil {
			sync = &handler.HandlerSync{}
		}
		sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
	}
	s.pushHandlerSync(conn, state, state.uid, sync)
}

func (s *TCPServer) handleFavorRemould(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqMsg, err := handler.DecodeFavorRemouldReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal FavorRemouldReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	beforeItems := s.playerItems(state.uid)
	beforeAGs := s.armorGirlSignatures(state.uid)
	rspBytes, err := s.favorHandler.HandleFavorRemould(state.uid, reqMsg)
	if err != nil {
		log.Printf("[TCP] HandleFavorRemould error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	sync := s.itemSyncSince(state.uid, beforeItems)
	if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
		if sync == nil {
			sync = &handler.HandlerSync{}
		}
		sync.ArmorGirls = append(sync.ArmorGirls, changedAGs...)
	}
	s.pushHandlerSync(conn, state, state.uid, sync)
}

func (s *TCPServer) handleFavorRemouldSelect(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqMsg, err := handler.DecodeFavorRemouldSelectReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal FavorRemouldSelectReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rspBytes, err := s.favorHandler.HandleFavorRemouldSelect(state.uid, reqMsg)
	if err != nil {
		log.Printf("[TCP] HandleFavorRemouldSelect error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	// 4065_S2C 已自带完整 armorGirl（DataManager.lua:4356 AGDataManager.UpdateData(msg.armorGirl)）
	// 且无道具/货币消耗，保持单帧 ACK 不补冗余 10011。
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleLockFavorRemould(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqMsg, err := handler.DecodeLockFavorRemouldReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal LockFavorRemouldReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rspBytes, err := s.favorHandler.HandleLockFavorRemould(state.uid, reqMsg)
	if err != nil {
		log.Printf("[TCP] HandleLockFavorRemould error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleArmorGirlWearAndTearCatBall(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleWearAndTear(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleWearAndTear error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}

func (s *TCPServer) handleSuperCatBallUpLevel(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleUpLevel(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleUpLevel error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}

func (s *TCPServer) handleSuperCatBallUpStar(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleUpStar(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleUpStar error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}

func (s *TCPServer) handleSuperCatBallDecompose(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleDecompose(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleDecompose error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}

func (s *TCPServer) handleSuperCatBallLock(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleLock(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleLock error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}

func (s *TCPServer) handleSuperCatBallHangarExpansion(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rspBytes, delta, err := s.superCatHandler.HandleHangarExpansion(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleHangarExpansion error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			writeTCPPacket(conn, state, int32(pb.CmdPlayerChangeInfo), deltaBytes)
			state.notePushedCurrency(delta.Currency)
		}
	}
}
