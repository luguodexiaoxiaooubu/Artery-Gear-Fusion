package network

import (
	"log"
	"net"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/handler"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载登录域：9999 HeartBeat、5001 SocketLogin。

func (s *TCPServer) handleHeartBeat(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	now := time.Now().Unix()
	// TimeZone 单位是**小时**，不是秒：客户端 TimeCenter.SetServerTime 内部会
	// mServerTimeZone = serverTimeZone * 3600（work/effective_lua/TimeCenter.lua:120），
	// 而它比较的 clientTimeZone（getTimeZone()）是秒。传 28800 会让 offset 偏移
	// 约 1200 天，导致 ServerDate().hour 错位、每日窗口任务的按钮态与服务端判定背离。
	// 详见 server/handler/login.go 里 serverTimeZoneHours 的说明。
	resp := &pb.HeartBeat_S2C{
		Time:     proto.Int32(int32(now)),
		TimeZone: proto.Int32(handler.ServerTimeZoneHours),
		Type:     proto.Int32(1), // Chat server main heartbeat
		Func:     []int32{},
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal HeartBeat_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_HeartBeat), respBytes)
}

func (s *TCPServer) handleSocketLogin(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	// 同连接重登：先注销旧身份的 game/chat/combatEngine/sectionObs 计数并完整复位旧状态，
	// 防止直接调用 handleSocketLogin 时继承上一会话的 uid/accountID/chatConns/combatEngine。
	s.prepareSocketLogin(conn, state)

	loginReq := &pb.SocketLogin{}
	if err := proto.Unmarshal(pkt.BodyBytes, loginReq); err != nil {
		log.Printf("[TCP] Failed to unmarshal SocketLogin: %v", err)
		s.releasePromotionIdentity(state)
		s.sendTCPError(conn, state, 9998)
		return
	}

	token := loginReq.GetToken()
	state.token = token

	// 判型（对齐 EventDispatcher.lua:18 与 DataManager.lua:1030-1032/2281-2285）：
	// ① temp session / 活跃 BattleSession → battle(2，客户端自动发 6001）；
	//    battle 连接绝不回 3，否则卡加载 20%（TwentyCallBack 风险）。
	// ② 非战斗连接 → chat(3，客户端仅建立单条 SocketType.chat 长连）。
	isBattle := false
	if sess, ok := s.store.GetTempSession(token); ok && sess != nil {
		isBattle = true
		state.accountID = sess.AccountID
		// 未创角账号用 temp session 的占位 uid（900000001+），
		// 与 PlayerLogin_S2C 下发给客户端的值保持一致，否则
		// 客户端 GetNewID() 算出的 side 与服务端下发的不一致。
		// 老快照的 session 没有 temp_uid（TempUID==0），保持 0 让下面兜底。
		state.uid = sess.TempUID
	}
	// 正式玩家优先覆盖占位 uid（创角后同一账号重连）
	if state.accountID != "" {
		if p, ok := s.store.GetPlayerByAccount(state.accountID); ok {
			state.uid = p.UID
		}
	}
	if state.uid == 0 {
		if uid, ok := s.store.GetPlayerByToken(token); ok {
			state.uid = uid
		}
	}
	// t4：TCP 也要认客户端的平台身份。platformUid 即 HTTP 信封 Account
	//（ChannelID_SDKUid 全量形式，如 4_10009），裸 ID 按 platformId 归一；
	// 仅在显式开启 AGF_ALLOW_ACCOUNT_FALLBACK=1 时允许按 platformUid 兜底
	//（兼容依据：work/device_lua_all/DataManager.lua:975 注释掉 SetToken(msg.token)，
	// 新建角色首次会话在未重启重登前仍携带 tempToken + Account/PlatformUid）。
	if state.uid == 0 && allowAccountFallback() {
		if acct := storage.CanonicalAccountID(loginReq.GetPlatformUid(), loginReq.GetPlatformId()); acct != "" {
			if p, ok := s.store.GetPlayerByAccount(acct); ok {
				state.uid = p.UID
				state.accountID = acct
			}
		}
	}
	// t4：未知身份 fail-closed，禁止回退到固定 uid(100001)（串号根因）。
	// 客户端 OnSocketConnect 非 Success 走 ErrorMessageHandler 纯展示。
	if state.uid == 0 {
		state.token = ""
		state.accountID = ""
		s.releasePromotionIdentity(state)
		log.Printf("[TCP] SocketLogin unknown identity token=%q platformUid=%q -> reject (no fallback uid)", token, loginReq.GetPlatformUid())
		resp := &pb.SocketLogin_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_TokenError)), // 1000
		}
		respBytes, err := proto.Marshal(resp)
		if err != nil {
			log.Printf("[TCP] Failed to marshal SocketLogin error: %v", err)
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, 5001, respBytes)
		return
	}
	// SEC-01: cross-channel real-time enforcement of Store bans and LoginGate disabled/removed accounts
	// so previously issued tokens cannot bypass allowlist revocation on TCP 5001.
	acctID := state.accountID
	channelID := loginReq.GetPlatformId()
	if s.store != nil {
		if storedAcct, storedCh, ok := s.store.AccountIdentityByUID(state.uid); ok {
			acctID = storedAcct
			if storedCh != "" {
				channelID = storedCh
			}
		}
	}
	if acctID == "" {
		acctID = storage.CanonicalAccountID(loginReq.GetPlatformUid(), channelID)
	}
	if acctID != "" {
		state.accountID = acctID
	}
	var rejectErrCode int32
	var rejectReason string
	if s.store != nil && acctID != "" && s.store.IsAccountBanned(acctID, time.Now().Unix()) {
		rejectErrCode = int32(pb.Err_BlackList)
		rejectReason = "account_banned"
	} else if blocked, reason := DefaultLoginGate().CheckAccountAccessWithChannel(acctID, channelID); blocked {
		rejectReason = reason
		if reason == "account_disabled" {
			rejectErrCode = int32(pb.Err_BlackList)
		} else {
			rejectErrCode = int32(pb.ErrorEnum_ErrorEnum_NoWhitelist)
		}
	}
	if rejectErrCode != 0 {
		rejectedUID := state.uid
		remote := ""
		if conn != nil && conn.RemoteAddr() != nil {
			remote = conn.RemoteAddr().String()
		}
		state.uid = 0
		state.token = ""
		state.accountID = ""
		s.releasePromotionIdentity(state)
		log.Printf("[TCP][AUTH] SocketLogin rejected: uid=%d account=%q remote=%s reason=%s err=%d",
			rejectedUID, acctID, clientIPFromRemoteAddr(remote), rejectReason, rejectErrCode)
		resp := &pb.SocketLogin_S2C{
			ErrorCode: proto.Int32(rejectErrCode),
		}
		respBytes, err := proto.Marshal(resp)
		if err != nil {
			log.Printf("[TCP] Failed to marshal SocketLogin reject error: %v", err)
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, 5001, respBytes)
		return
	}
	if config.ClientPublicHost(state.uid) == "" && conn != nil {
		if tcpAddr, ok := conn.LocalAddr().(*net.TCPAddr); ok && tcpAddr.IP != nil && !tcpAddr.IP.IsUnspecified() && !tcpAddr.IP.IsLoopback() {
			config.RecordClientPublicHost(state.uid, net.JoinHostPort(tcpAddr.IP.String(), config.PublicHTTPPort()))
		}
	}
	// L1（t26 复审）：战斗遥测是"这一次进图"的服务端事实，换号/重登必须清空，
	// 否则上一号残留的编队/阵亡数会被当成本号的星级判定依据（假满星）。
	s.store.ClearBattleTelemetry(state.uid)
	// 判型：
	// 1) 未创角 TempSession 已在上方置 isBattle=true，绝不改判 chat；
	// 2) HTTP 10002 PlayerLoginGetInfo 刚下发后的首条非 TempSession TCP 5001 是客户端
	//    OnPlayerInfoCallBack 立即发起的 SocketType.chat 握手（DataManager.lua:1030-1032），
	//    即使存在未结算 BattleSession 或离线代理作战也必须先判 chat(3) 以完成 ChatDataManager.SetLogin；
	//    消费一次性标记后，后续确认重连战局或 2002 进图的 5001 仍判 battle(2)。
	// 3) 仅当 ActiveSession 存在且未结算（State != BattleSessionSettled）时判 battle(2)；
	//    已结算会话仅保留作 2003 幂等/MOH 编队继承残影，绝不能把后续聊天连接误判为 battle(2)。
	chatHandshake := !isBattle && s.store.ConsumeChatLoginPending(state.uid)
	if !isBattle && !chatHandshake {
		if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil &&
			bSess.State != model.BattleSessionSettled {
			isBattle = true
		}
	}
	serverType := int32(3) // chat (3) —— 原版客户端仅建 1 条非战斗长连（SocketType.chat），见 EventDispatcher.lua:18 / DataManager.lua:1030-1032
	if isBattle {
		serverType = 2 // battle (2)
	}
	state.serverType = serverType
	// t98 S3：chat 连接登记进广播注册表（同连接改判 battle 时注销）。
	if serverType == 3 {
		s.registerChatConnWithState(state.uid, conn, state, 1)
	} else {
		s.unregisterChatConn(state.uid, conn)
	}
	// 所有活跃非 RTA 连接均可接收跨玩家 10011 GuildPlayer 实时同步。
	s.registerGuildConn(state.uid, conn, state)

	resp := &pb.SocketLogin_S2C{
		ErrorCode:                 proto.Int32(int32(pb.Err_Success)), // 9 (Success=9, NOT 0!)
		ServerType:                proto.Int32(serverType),
		WorldChannelNum:           proto.Int32(1),
		MaxWorldChannelNum:        proto.Int32(10),
		CurrentChannelPlayerCount: proto.Int32(1),
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal SocketLogin_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, 5001, respBytes)
	// handover residuals（R1.2/R1.4）：登录成功后补推 4055 猫球背包全量
	// 快照。真实客户端正常流程是 HTTP 10002 尾推先到、此包是纯 TCP 会话
	//（独立单测 / 无 HTTP 前置的异常重连）的兜底；双投递对客户端幂等。
	// 每连接至多一次（superCatPushSent），不加 isGetInfoServed 门控：
	// 缺口场景即 10002 未服务，门控会把缺口留空。三种判型都推。
	pushAllSuperCatBallOnce(conn, state, s.superCatHandler)
	// t80：登录成功后推送 7004 全量卡池（客户端 CardPoolDataManager的
	// 池状态权威源；GetAllCardPoolData 在此之前全是客户端默认值）。
	// 门控 isGetInfoServed（与 19002 同式）：裸 TCP 测试只走 5001、不调
	// HTTP 10002，额外包会打乱其精确读包序列；真实客户端总是先 10002
	// 后 TCP 登录，门控不影响实机。失败只记日志（池快照可由 7001 补拉）。
	if s.store.LoginInfoServed(state.uid) {
		if pushBytes, err := s.gachaHandler.BuildPoolInfoPush(state.uid); err == nil {
			writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PoolInfoPush), pushBytes)
		} else {
			log.Printf("[TCP] PoolInfoPush (7004) 构造失败 uid=%d: %v", state.uid, err)
		}
		if s.combat != nil {
			if pvpGroupBytes := s.combat.BuildPVPLoginGroupPush(); len(pvpGroupBytes) > 0 {
				writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PvPGroupPush), pvpGroupBytes)
			}
		}
	}
	// t98 S2/S3：chat 握手成功 = 真实触发链。5007 回放 + 5003 欢迎都
	// 跟在 5001 回包之后（不受 isGetInfoServed 门控：那是 7004 的
	// 测试纯净度门控，聊天回放是判型为 chat 的定义性行为）。
	if serverType == 3 {
		s.pushChatBootstrapWithState(conn, state, state.uid)
	}
}
