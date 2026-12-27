package network

import (
	"log"
	"net"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/game"
	"server/handler"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载社交/编队/充值/公会/域扩展组：5002/50015/1002-1008/10019/10032/10116/11000/6031/6035-6037/9100/10021/10034 及各域整包转发组（含 M25 RTA 会话 300001~300018）。

func (s *TCPServer) handleChatMessage(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	req := s.chatHandler.DecodeChatMessage(pkt.BodyBytes)
	if req.Type == 4 || req.Type == 5 {
		s.handleDirectedChatMessage(conn, pkt, state, req)
		return
	}
	// 回包成功分支客户端为空（DataManager.lua:2130-2139，只判
	// errorCode==9），先 ACK 再广播，正文经 5006 推送渲染。
	writeTCPPacket(conn, state, pkt.MsgID, s.chatHandler.EncodeChatMessageS2C(int32(pb.Err_Success)))
	if req.Type != 3 || req.Message == "" {
		log.Printf("[TCP] ChatMessage (5002) ACK-only: uid=%d type=%d len=%d", state.uid, req.Type, len(req.Message))
		return
	}
	ch := req.Channel
	if ch == 0 {
		ch = 1
	}
	ts := time.Now().Unix()
	s.store.AppendChatHistory(&model.ChatLogEntry{
		UID:          state.uid,
		Message:      req.Message,
		MessageType:  req.MessageType,
		WorldChannel: ch,
		Time:         ts,
	})
	if push, ok := s.buildPlayerChatPush(state.uid, req.Message, req.MessageType, ts); ok {
		s.broadcastChatPush(ch, push)
	}
	log.Printf("[TCP] ChatMessage (5002) world: uid=%d ch=%d len=%d", state.uid, ch, len(req.Message))
}

// handleDirectedChatMessage 分发私聊(4)/公会(5)的在线 5006。
// 这两类正文不属于世界历史，也没有已证实的离线 outbox 协议；失败必须先于
// 任何推送返回，不能把 HTTP trailing push 或 LocalServer 的规则搬到这里。
func (s *TCPServer) handleDirectedChatMessage(conn net.Conn, pkt *TCPPacket, state *tcpConnState, req handler.ChatMessageReq) {
	code := int32(pb.Err_Success)
	targets := make(map[int32]bool)
	if state.uid <= 0 {
		code = int32(pb.Err_ParamError)
	} else if _, ok := s.store.GetPlayer(state.uid); !ok {
		code = int32(pb.ErrorEnum_ErrorEnum_NoPlayer)
	}
	if code == int32(pb.Err_Success) {
		switch req.Type {
		case 4:
			// OpenPrivateChat 用空正文建立会话（UIChatCtrl.lua:942-964），
			// AddPrivateChatData 也只把非空 message 加入正文列表。
			if req.Message == "" {
				break
			}
			if req.UID <= 0 || req.UID == state.uid {
				code = int32(pb.Err_ParamError)
				break
			}
			if !s.store.HasPlayer(req.UID) {
				code = int32(pb.ErrorEnum_ErrorEnum_NoPlayer)
				break
			}
			for _, blocked := range s.store.GetBlacklist(req.UID) {
				if blocked != nil && blocked.UID == state.uid {
					code = int32(pb.ErrorEnum_ErrorEnum_OnBlackList)
					break
				}
			}
			if code == int32(pb.Err_Success) {
				// 发送者也必须收到回填：客户端按 mCurPrivateInfo 归桶。
				targets[state.uid] = true
				targets[req.UID] = true
			}
		case 5:
			if req.Message == "" {
				code = int32(pb.Err_ParamError)
				break
			}
			s.store.GuildRead(func(w *storage.GuildWorld) {
				g := w.GuildOf(state.uid)
				if g == nil || g.Members[state.uid] == nil {
					code = int32(pb.ErrorEnum_ErrorEnum_NotInGuild)
					return
				}
				for uid, member := range g.Members {
					if uid > 0 && member != nil && member.GuildID == g.ID {
						targets[uid] = true
					}
				}
			})
		default:
			code = int32(pb.Err_ParamError)
		}
	}
	var push []byte
	if code == int32(pb.Err_Success) && len(targets) > 0 {
		var ok bool
		push, ok = s.buildTypedPlayerChatPush(state.uid, req.Type, req.Message, req.MessageType, time.Now().Unix())
		if !ok {
			log.Printf("[TCP] ChatMessage (5002) sender profile missing: uid=%d type=%d", state.uid, req.Type)
			code = int32(pb.ErrorEnum_ErrorEnum_NoPlayer)
		}
	}
	writeTCPPacket(conn, state, pkt.MsgID, s.chatHandler.EncodeChatMessageS2C(code))
	if code != int32(pb.Err_Success) {
		log.Printf("[TCP] ChatMessage (5002) directed rejected: uid=%d type=%d target=%d code=%d", state.uid, req.Type, req.UID, code)
		return
	}
	if len(targets) == 0 || len(push) == 0 {
		return
	}
	delivered := s.pushChatToOnlineUIDs(targets, push)
	log.Printf("[TCP] ChatMessage (5002) directed: uid=%d type=%d target=%d online=%d", state.uid, req.Type, req.UID, delivered)
}

// buildTypedPlayerChatPush 保留世界 buildPlayerChatPush 的 required 填值口径，
// 只把推送频道改为请求对应的 4/5；不能调用硬编码 type=3 的世界构造函数。
func (s *TCPServer) buildTypedPlayerChatPush(senderUID, chatType int32, message string, messageType int32, ts int64) ([]byte, bool) {
	info, ok := s.encodeSenderChatInfo(senderUID)
	if !ok {
		return nil, false
	}
	return s.chatHandler.EncodeChatMessagePush(message, chatType, info, ts, messageType), true
}

// pushChatToOnlineUIDs 在注册表锁内只复制目标，锁外写 socket，避免慢连接
// 阻塞登录/注销。公会成员资格已在上一步按请求时状态核验。
func (s *TCPServer) pushChatToOnlineUIDs(targets map[int32]bool, body []byte) int {
	if s == nil || len(body) == 0 || len(targets) == 0 {
		return 0
	}
	s.chatMu.Lock()
	conns := make([]chatBroadcastTarget, 0, len(targets))
	for uid := range targets {
		if targets[uid] {
			if reg := s.chatConns[uid]; reg != nil && reg.conn != nil {
				conns = append(conns, chatBroadcastTarget{conn: reg.conn, state: reg.state})
			}
		}
	}
	s.chatMu.Unlock()
	return fanoutTCPTargets(conns, func(t chatBroadcastTarget) int {
		if _, err := writeTCPPacketWithTimeout(t.conn, t.state, int32(pb.CmdEnum_CmdEnum_ChatMessagePush), body, tcpBroadcastWriteTimeout); err == nil {
			return 1
		}
		return 0
	})
}

func (s *TCPServer) handleSyncData(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	// 客户端未注册该回包分派（全注册表 0 命中），未注册分派只 logError
	// 不崩（档案§2/铁律6）。服务端静默不回包，避免无谓 9998 toast。
	log.Printf("[TCP] SyncData (10032) silent: uid=%d (no reply by design)", state.uid)
}

func (s *TCPServer) handleRefresh(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqType, respBytes := s.chatHandler.DecodeRefresh(pkt.BodyBytes)
	writeTCPPacket(conn, state, pkt.MsgID, s.chatHandler.EncodeRefreshS2C(reqType, respBytes))
	log.Printf("[TCP] Refresh (50015) echoed: uid=%d type=%d bytes=%d", state.uid, reqType, len(respBytes))
}

func (s *TCPServer) handleRTASession(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	if state != nil && state.uid > 0 && conn != nil {
		s.registerRTAConn(state.uid, conn, state)
	}
	// 顺序与本文件合并 case 相反：先回包、再推 300005/300004。
	// 客户端 Logic/RTA/S1EnterMain.lua:27-30 收到 300005 立即转 S3EnterRoom，
	// 若推送先到，随后的 RTAMatch_S2C 会落在已切走的状态里被丢弃，匹配界面永不出现。
	rtaReply, rtaHandled := s.combat.RTA.HandleSession(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if !rtaHandled {
		log.Printf("[TCP] RTA unhandled cmd %d", pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	if len(rtaReply.Rsp) > 0 {
		writeTCPPacket(conn, state, pkt.MsgID, rtaReply.Rsp)
	}
	for _, ps := range rtaReply.Pushes {
		writeTCPPacket(conn, state, ps.CmdID, ps.Body)
	}
}

func (s *TCPServer) handleCombatDomainCmd(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	isTaskProgressCmd := pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_WorldBossSettleAccounts ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_WorldBossSweep ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_PvPSettleAccounts ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_PvPRefresh ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_PvPChallengeTimesBuy ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_ConfirmEvent ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_RogueBattleSettle ||
		pb.CmdEnum(pkt.MsgID) == pb.CmdEnum_CmdEnum_QuitChapterSettle
	var beforeTasks []*model.PlayerTaskProgress
	if isTaskProgressCmd && s.store != nil && s.taskHandler != nil && state != nil && state.uid > 0 {
		beforeTasks, _ = s.store.TaskSnapshot(state.uid)
	}
	combatReply, combatHandled := s.combat.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if !combatHandled {
		log.Printf("[TCP] combat unhandled cmd %d", pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	// 对齐 HTTP serveGroup39PvPMain 推包顺序：220010 WorldBossSeasonSettlePush 先于主回包，
	// 其余推送与 10011 Sync 紧随主回包之后下发。
	var postPushIdx []int
	for i, ps := range combatReply.Pushes {
		if ps.CmdID == int32(pb.CmdEnum_CmdEnum_WorldBossSeasonSettlePush) {
			writeTCPPacket(conn, state, ps.CmdID, ps.Body)
			continue
		}
		postPushIdx = append(postPushIdx, i)
	}
	writeTCPPacket(conn, state, pkt.MsgID, combatReply.Rsp)
	for _, idx := range postPushIdx {
		ps := combatReply.Pushes[idx]
		writeTCPPacket(conn, state, ps.CmdID, ps.Body)
	}
	if combatReply.Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, combatReply.Sync)
	}
	if isTaskProgressCmd && s.store != nil && s.taskHandler != nil && state != nil && state.uid > 0 {
		afterTasks, _ := s.store.TaskSnapshot(state.uid)
		newly := s.store.ConsumeNewlyFinishedTaskIDs(state.uid)
		if len(newly) > 0 || taskProgressListChanged(beforeTasks, afterTasks) {
			tlBytes, extra := s.taskHandler.BuildTaskListPushWithNewly(state.uid)
			newly = mergeUniqueTaskIDs(newly, extra)
			if len(tlBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_TaskListPush), tlBytes)
			}
			if push8006 := pb.MarshalFinishTaskPush(newly); len(push8006) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_FinishTaskPush), push8006)
			}
			log.Printf("[TCP] Pushed 8003/8006 TaskPush uid=%d msgId=%d newly=%v", state.uid, pkt.MsgID, newly)
		}
	}
}

func taskProgressListChanged(before, after []*model.PlayerTaskProgress) bool {
	if len(before) != len(after) {
		return true
	}
	for i := range before {
		b, a := before[i], after[i]
		if b == nil || a == nil {
			if b != a {
				return true
			}
			continue
		}
		if b.TaskID != a.TaskID || b.Cur != a.Cur || b.Max != a.Max || b.State != a.State || b.Day != a.Day {
			return true
		}
	}
	return false
}

func (s *TCPServer) handleGuildCmd(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	cmd := pb.CmdEnum(pkt.MsgID)
	var needDelta bool
	switch cmd {
	case pb.Cmd_GuildCreate, pb.Cmd_GuildChange, pb.Cmd_GuildPassInviteMe, pb.Cmd_GetGuildInfo,
		pb.Cmd_GuildSign, pb.Cmd_GuildBuild, pb.Cmd_GuildSupport, pb.Cmd_GuildGetTaskReward,
		pb.Cmd_BuyChallengeCount, pb.Cmd_GuildBossTaskReward, pb.Cmd_GuildBossTaskAllRewards,
		pb.Cmd_GuildBossSettleAccounts, pb.Cmd_GuildGvgSettleAccounts:
		needDelta = true
	}
	beforeGuild := s.mGuild.SnapshotGuildPlayer(state.uid)
	beforeGuildBuffs := s.store.GuildBuffMapSnapshot(state.uid)
	var beforeItems map[int32]pb.PlayerChangeItem
	var beforeCurr CurrencyState
	var hasBeforeCurr bool
	var beforeAGs map[int32]storage.ArmorGirlSignature
	var beforeEquipIDs map[int32]bool
	var beforeLevel, beforeCurExp int32
	if needDelta {
		beforeItems = s.playerItems(state.uid)
		beforeCurr, hasBeforeCurr = snapshotFullCurrency(s.store, state.uid)
		beforeAGs = s.armorGirlSignatures(state.uid)
		beforeEquipIDs = s.store.PlayerEquipIDSet(state.uid)
		beforeLevel, beforeCurExp, _, _ = s.store.PlayerLevelExpSnapshot(state.uid)
	}
	guildRsp, guildPushes, peerUIDs, guildHandled, guildErr := s.mGuild.HandleGuildWithPeers(state.uid, cmd, pkt.BodyBytes)
	if guildErr != nil {
		log.Printf("[TCP] HandleGuild error: %v", guildErr)
		s.sendTCPError(conn, state, 9998)
		return
	}
	if !guildHandled {
		log.Printf("[TCP] guild unhandled cmd %d", pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	// Mirror HTTP ordering strictly: 230000 -> main -> 10011 -> 17000 -> 17035.
	preMain, postDelta := splitGuildCallerPushes(cmd, guildPushes)
	for _, gp := range preMain {
		writeTCPPacket(conn, state, int32(gp.Cmd), gp.Body)
	}
	writeTCPPacket(conn, state, pkt.MsgID, guildRsp)
	pc := &pb.PlayerChangeInfo{}
	if needDelta {
		if itemSync := s.itemSyncSince(state.uid, beforeItems); itemSync != nil {
			pc.Items = append(pc.Items, itemSync.Items...)
		}
		if hasBeforeCurr {
			if afterCurr, ok := snapshotFullCurrency(s.store, state.uid); ok {
				if currs := CurrencyDelta(beforeCurr, afterCurr); len(currs) > 0 {
					pc.Currency = append(pc.Currency, currs...)
					for _, r := range currs {
						if r.DefID == pb.CoinStrength {
							pc.Power = game.BuildPowerInfo(r.Count, s.powerTimeOf(state.uid))
							break
						}
					}
				}
			}
		}
		if newEquipIDs := diffAddedIDSet(beforeEquipIDs, s.store.PlayerEquipIDSet(state.uid), nil); len(newEquipIDs) > 0 {
			pc.Equips = append(pc.Equips, s.store.PlayerEquipsByIDs(state.uid, newEquipIDs)...)
		}
		if changedAGs := s.changedArmorGirlsSince(state.uid, beforeAGs, nil); len(changedAGs) > 0 {
			pc.ArmorGirls = append(pc.ArmorGirls, changedAGs...)
		}
		if afterLevel, afterCurExp, afterMaxExp, ok := s.store.PlayerLevelExpSnapshot(state.uid); ok &&
			(afterLevel != beforeLevel || afterCurExp != beforeCurExp) {
			pc.LevelInfo = &pb.LevelExp{
				Level:  proto.Int32(afterLevel),
				CurExp: proto.Int32(afterCurExp),
				MaxExp: proto.Int32(afterMaxExp),
			}
			if pc.Power == nil {
				if pwCur, pt, ok2 := s.store.PowerSnapshot(state.uid); ok2 {
					pc.Power = game.BuildPowerInfo(pwCur, pt)
				}
			}
		}
	}
	afterGuildBuffs := s.store.GuildBuffMapSnapshot(state.uid)
	if len(afterGuildBuffs) > 0 || len(beforeGuildBuffs) > 0 {
		gbIDs := make([]int32, 0, len(afterGuildBuffs)+len(beforeGuildBuffs))
		seenGB := make(map[int32]bool, len(afterGuildBuffs)+len(beforeGuildBuffs))
		for id := range afterGuildBuffs {
			seenGB[id] = true
			gbIDs = append(gbIDs, id)
		}
		for id := range beforeGuildBuffs {
			if !seenGB[id] {
				gbIDs = append(gbIDs, id)
			}
		}
		sort.Slice(gbIDs, func(i, j int) bool { return gbIDs[i] < gbIDs[j] })
		for _, id := range gbIDs {
			if afterGuildBuffs[id] != beforeGuildBuffs[id] {
				pc.GuildBuff = append(pc.GuildBuff, &pb.GuildBuff{
					BuffId:  proto.Int32(id),
					BuffNum: proto.Int32(afterGuildBuffs[id]),
				})
			}
		}
	}
	var pcBytes []byte
	if pb.HasPlayerChangeDelta(pc) {
		if payload, merr := pb.MarshalPlayerChangeInfo(pc); merr == nil {
			pcBytes = payload
		} else {
			log.Printf("[TCP] skip 10011 guild delta uid=%d: %v", state.uid, merr)
		}
	}
	if afterGuild := s.mGuild.SnapshotGuildPlayer(state.uid); !beforeGuild.Equal(afterGuild) {
		if guildDelta := s.mGuild.MarshalGuildPlayerChangeInfoFromSnapshot(afterGuild); len(guildDelta) > 0 {
			pcBytes = append(pcBytes, guildDelta...)
		}
	}
	if len(pcBytes) > 0 {
		writeTCPPacket(conn, state, pb.CmdPlayerChangeInfo, pcBytes)
		state.notePushedCurrency(pc.Currency)
	}
	for _, gp := range postDelta {
		writeTCPPacket(conn, state, int32(gp.Cmd), gp.Body)
	}
	pushGuildMutationToStorePeers(s.store, s.mGuild, state.uid, cmd, guildRsp, beforeGuild.GuildID, peerUIDs)
}

func (s *TCPServer) handleSetOption(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	optReq, err := pb.UnmarshalSetOptionReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal SetOptionReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	for _, opt := range optReq.Options {
		if opt != nil && opt.GetKey() == 3008 && opt.GetValue() == "0" {
			if mgr := s.OfflineMOHManager(); mgr != nil {
				mgr.CancelAndWait(state.uid)
			}
			break
		}
	}
	optRsp, err := s.playerHandler.HandleSetOptionForClient(state.uid, optReq, handler.SetOptionClientContext{
		Transport:     storage.MOHStopTransportTCP,
		PlaySessionID: state.playSessionID,
		SectionID:     state.sectionID,
	})
	if err != nil {
		log.Printf("[TCP] HandleSetOption error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rspBytes, err := pb.MarshalSetOptionRsp(optRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal SetOptionRsp: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleSetSupportAuto(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	saReq, err := pb.UnmarshalSetSupportAutoReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal SetSupportAutoReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	saRsp, err := s.playerHandler.HandleSetSupportAuto(state.uid, saReq)
	if err != nil {
		log.Printf("[TCP] HandleSetSupportAuto error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rspBytes, err := pb.MarshalSetSupportAutoRsp(saRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal SetSupportAutoRsp: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleFormationDefault(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	formReq, err := pb.UnmarshalFormationDefaultReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal FormationDefaultReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	formRsp, err := s.playerHandler.HandleFormationDefault(state.uid, formReq)
	if err != nil {
		log.Printf("[TCP] HandleFormationDefault error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rspBytes, err := pb.MarshalFormationDefaultRsp(formRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal FormationDefaultRsp: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleFormationName(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	fnReq, err := pb.UnmarshalFormationNameReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal FormationNameReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	fnRspBytes, err := s.playerHandler.HandleFormationName(state.uid, fnReq)
	if err != nil {
		log.Printf("[TCP] HandleFormationName error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, fnRspBytes)
}

func (s *TCPServer) handleFormationReplace(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	frReq, err := pb.UnmarshalFormationReplaceReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal FormationReplaceReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	frRspBytes, err := s.playerHandler.HandleFormationReplace(state.uid, frReq)
	if err != nil {
		log.Printf("[TCP] HandleFormationReplace error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, frRspBytes)
}

func (s *TCPServer) handleGetAgAutoSkill(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	gaReq, err := pb.UnmarshalGetAgAutoSkillReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal GetAgAutoSkillReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	gaRspBytes, err := s.playerHandler.HandleGetAgAutoSkill(state.uid, gaReq)
	if err != nil {
		log.Printf("[TCP] HandleGetAgAutoSkill error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, gaRspBytes)
}

func (s *TCPServer) handleSetAgAutoSkillIndexName(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	snReq, err := pb.UnmarshalSetAgAutoSkillIndexNameReq(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal SetAgAutoSkillIndexNameReq: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	snRspBytes, err := s.playerHandler.HandleSetAgAutoSkillIndexName(state.uid, snReq)
	if err != nil {
		log.Printf("[TCP] HandleSetAgAutoSkillIndexName error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, snRspBytes)
}

func (s *TCPServer) handleSetAgAutoSkill(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	asReq, err := combat.ParseSetAgAutoSkillC2S(pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] Failed to unmarshal SetAgAutoSkillC2S: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	asRspBytes, err := s.playerHandler.HandleSetAgAutoSkill(state.uid, asReq)
	if err != nil {
		log.Printf("[TCP] HandleSetAgAutoSkill error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, asRspBytes)
}

func (s *TCPServer) handleStartRecharge(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	rechargeRsp, err := s.rechargeHandler.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleStartRecharge error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rechargeRsp)
}

func (s *TCPServer) handleGoogleExchange(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	googleRsp, err := s.rechargeHandler.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleGoogleExchange error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, googleRsp)

	// 10116 EndRecharge：客户端「确认发货」。发送点是 **chat socket**
	// （Logic/RequestCenter.lua:1473-1477 -> SocketReqCenter.WriteChatBuffer），
	// 不是 HTTP，也不是 battle socket；本 switch 按 MsgID 统一分发，chat 连接
	// 完成 SocketLogin 后 state.uid 已就绪，直接走同一个 handler。
	// PayManager.OnPerSecondEvent 每秒重发一次，幂等由 storage 的原子结算保证。
}

func (s *TCPServer) handleEndRecharge(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	endRsp, pushes, err := s.rechargeHandler.HandleEndRechargeWithPushes(state.uid, pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleEndRecharge error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	for _, ps := range pushes {
		writeTCPPacket(conn, state, ps.CmdID, ps.Body)
	}
	writeTCPPacket(conn, state, pkt.MsgID, endRsp)
}

func (s *TCPServer) handleApplyRecommendTeam(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	artRsp, err := s.spireHandler.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleApplyRecommendTeam error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, artRsp)
}

func (s *TCPServer) handleSpireRanking(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	srRsp, err := s.spireHandler.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleSpireRanking error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, srRsp)
}

func (s *TCPServer) handleSpireFastRanking(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	sfrRsp, err := s.spireHandler.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if err != nil {
		log.Printf("[TCP] HandleSpireFastRanking error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, sfrRsp)
}

func (s *TCPServer) handleM03Cmd(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	m03Reply, m03Handled := s.m03.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if !m03Handled {
		log.Printf("[TCP] M03 unhandled cmd %d", pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	for _, ps := range m03Reply.Pushes {
		writeTCPPacket(conn, state, ps.CmdID, ps.Body)
	}
	if m03Reply.Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, m03Reply.Sync)
	}
	writeTCPPacket(conn, state, pkt.MsgID, m03Reply.Rsp)
}

func (s *TCPServer) handleM04Cmd(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	m04Reply, m04Handled := s.m04.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if !m04Handled {
		log.Printf("[TCP] M04 unhandled cmd %d", pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	for _, ps := range m04Reply.Pushes {
		writeTCPPacket(conn, state, ps.CmdID, ps.Body)
	}
	if m04Reply.Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, m04Reply.Sync)
	}
	writeTCPPacket(conn, state, pkt.MsgID, m04Reply.Rsp)
}

func (s *TCPServer) handleM08Cmd(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	m08Reply, m08Handled := s.m08.Handle(state.uid, pb.CmdEnum(pkt.MsgID), pkt.BodyBytes)
	if !m08Handled {
		log.Printf("[TCP] M08 unhandled cmd %d", pkt.MsgID)
		s.sendTCPError(conn, state, 9998)
		return
	}
	for _, ps := range m08Reply.Pushes {
		writeTCPPacket(conn, state, ps.CmdID, ps.Body)
	}
	if m08Reply.Sync != nil {
		s.pushHandlerSync(conn, state, state.uid, m08Reply.Sync)
	}
	writeTCPPacket(conn, state, pkt.MsgID, m08Reply.Rsp)
}

func (s *TCPServer) handleMails(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	mailsRsp, err := s.mailHandler.HandleMails(state.uid)
	if err != nil {
		log.Printf("[TCP] HandleMails error: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	rspBytes, err := pb.MarshalMailsRsp(mailsRsp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal MailsRsp: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
}

func (s *TCPServer) handleRecordGuideStep(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	guideIDs := parseRecordGuideStep(pkt.BodyBytes)
	if state.uid > 0 && len(guideIDs) > 0 {
		s.store.AddPlayerGuides(state.uid, guideIDs)
	}
	writeTCPPacket(conn, state, pkt.MsgID, []byte{0x08, 0x09})
	log.Printf("[TCP] RecordGuideStep (10034) 直发: uid=%d guides=%v", state.uid, guideIDs)
}

func (s *TCPServer) handleChangeGuide(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	guideIDs := parseChangeGuide(pkt.BodyBytes)
	if state.uid > 0 && len(guideIDs) > 0 {
		s.store.AddPlayerGuides(state.uid, guideIDs)
	}
	respBytes := []byte{0x08, 0x09} // ChangeGuide_S2C: errorCode=9
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
	log.Printf("[TCP] ChangeGuide (10021) handled: uid=%d guides=%v", state.uid, guideIDs)
}

func (s *TCPServer) handleSyncLogPacket(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	packets := parseSyncPacket(pkt.BodyBytes)
	for _, pp := range packets {
		if pp.command == 10034 && state.uid > 0 {
			guideIDs := parseRecordGuideStep(pp.body)
			if len(guideIDs) > 0 {
				s.store.AddPlayerGuides(state.uid, guideIDs)
			}
		} else if pp.command == 10035 {
			// t84：10035 走 SaveBuffer 重发时以内层 command=10035 到达——
			// ACK 不入库（与直发 10035 同口径）。
			log.Printf("[TCP] SyncLogPacket inner PlotSkip ACK-only (uid=%d)", state.uid)
		}
	}
	respBytes := buildSyncPacketS2C(packets)
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
	log.Printf("[TCP] SyncLogPacket (9100) ACKed: %d inner packet(s)", len(packets))
}
