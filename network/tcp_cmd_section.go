package network

import (
	"errors"
	"fmt"
	"log"
	"net"
	"strconv"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/game"
	"server/handler"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载进图/地图域：6001/6002/6003/6004/6008/6010/6011/6012/10035。

func (s *TCPServer) handleEnterSection(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	// t84：chat 连接上的 5005 = ChangeWorldChannel（与 6001 别名语义冲突，
	// 档案§2）。只有 game/battle 连接走 EnterSection，game 路径零变化。
	if pkt.MsgID == int32(pb.Cmd_EnterSectionAlias) && state.serverType == 3 {
		worldNum, oldNum := s.chatHandler.DecodeChangeWorldChannel(pkt.BodyBytes)
		if worldNum == 0 {
			worldNum = 1
		}
		// t98 S3：切频道后广播目标跟随（客户端 SwitchWorldChannel 同步）。
		s.updateChatChannel(state.uid, conn, worldNum)
		writeTCPPacket(conn, state, pkt.MsgID, s.chatHandler.EncodeChangeWorldChannelS2C(int32(pb.Err_Success), worldNum, 1))
		log.Printf("[TCP] ChangeWorldChannel (5005-chat): uid=%d %d->%d", state.uid, oldNum, worldNum)
		return
	}
	// t93：6001入口先清旧授权——上一次成功6001的门闩不得被本次失败6001（5017/提前return）继承；成功尾会重新置位。
	// 地图非战斗事件应答游标同样属于一次进图上下文，新局、重连、跨关和拒绝都从此处开始复位。
	clearMapEventAckCursor(state)
	state.enteredSection = false
	enterReq := &pb.EnterSection{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, enterReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal EnterSection: %v", err)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
				Flag:      proto.Int32(0),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
	}

	// 双人实时竞技场专用连接（serverType == 5，经 300001 RTALogin 建立）：
	// 必须最先独立路由到 RTA 实时战场入口，严禁查询 MOH / PVE ActiveSession 或回落到
	// 普通关卡 / 序章（16000000）；否则任一未结算 PVE/猫球会话都会抢占 6001 返回错误关卡与
	// 编队，而后续 6004/6013 走 RTA 4v4 导致客户端缺少 Spine 预加载而卡死。
	if state.serverType == 5 {
		if s.combat != nil && s.combat.RTA != nil {
			if rspBytes, ok := s.combat.RTA.LiveHandleEnterSection(state.uid, enterReq.GetFlag()); ok {
				s.registerRTAConn(state.uid, conn, state)
				state.enterRejected = false
				state.sectionQuit = false
				state.battleEnded = false
				state.enteredSection = true
				state.sectionID = 0
				state.battleType = 18
				writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
				return
			}
			for _, push := range s.combat.RTA.RunRTABattle(state.uid) {
				writeTCPPacket(conn, state, push.CmdID, push.Body)
			}
			s.combat.RTA.AbandonStaleRoom(state.uid)
		}
		resp := &pb.EnterSection_S2C{
			ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
			Flag:      proto.Int32(enterReq.GetFlag()),
		}
		if b, e := proto.Marshal(resp); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		state.enterRejected = true
		return
	}

	// 19002 PromotionInfoPush（兜底路径）：必须在任何分支之前无条件推送，
	// 且每连接只推一次。5017 路径（已绑定账号 section=0）客户端 ErrorToMain ->
	// MapToUIMain 立刻回主界面，而主界面正是 m_SignMainDataList 的崩溃点。
	//
	// 主路径已改为「10002 已服务 + 任意消息之后」补推（见 handleConn），
	// 因为 Section=0 的客户端走 S1EnterMain 直接进主城、根本不发 EnterSection。
	// 这里保留作为兜底；promotionPushSent 保证全局每连接只发一次。
	pushPromotionInfoPush(conn, state)

	// 离线代理作战接管门闩：任何非 RTA 的 6001 进图/重连入口都先同步中止该 UID 的后台
	// 离线代理 worker，确保后续状态读取与前台接管严格互斥、零并发结算。
	if mgr := s.OfflineMOHManager(); mgr != nil && state.uid > 0 {
		mgr.CancelAndWait(state.uid)
	}

	sectionID := int32(16000000)
	battleID := "prologue-battle-16000000"
	bType := int32(0) // Prologue default
	power := int32(0)
	enterType1 := int32(0)
	enterType2 := int32(0)
	enterType3 := int32(0)
	enterUsePowerItem := false

	// 判定顺序（施工单 §2b）：① 活跃 BattleSession 重连 → ② section == 0 → ③ 默认序章。
	fromSession := false
	requestedSection := enterReq.GetSectionId()
	samePlayMOHReconnect := false
	samePlayNonMOHReconnect := false
	samePlaySessionID := ""
	reconnectPlaySessionID := ""
	var prevSessionState model.BattleSessionState
	var restoredCarryover *model.MapCarryoverState
	var finalMOHReport *model.MOHFinalReport
	finalMOHReconnect := false
	// 离线代理重连优先判定：
	//   1. 登录重连（sectionId==0）且离线期间已自动封单 -> 回 5024 OfflineResult，
	//      客户端 DataManager.lua:2391-2392 走 ErrorToMain(true) 自动拉 6029 弹完整战报；
	//   2. 离线托管仍在进行中（sectionId==0 登录重连或同关重连）-> 原子交还前台（OfflineActive=false，
	//      ActiveSession 复位 InBattle），后续走标准同局 MOH 恢复并携带最新 offline.num 与 history。
	if s.store != nil && state.uid > 0 {
		if requestedSection == 0 && s.store.HasPendingCompletedOfflineMOHReport(state.uid) {
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_OfflineResult)), // 5024
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			log.Printf("[MOH][OFFLINE] EnterSection(section=0) uid=%d -> 5024 OfflineResult (completed offline)", state.uid)
			return
		}
		if resumedSess, ok := s.store.PrepareOfflineMOHForegroundResume(state.uid, requestedSection); ok && resumedSess != nil {
			if requestedSection == 0 {
				requestedSection = resumedSess.SectionID
			}
		}
	}
	if requestedSection != 0 && s.store != nil {
		// 原设备客户端重连也发送原关卡（SocketReqCenter.lua:234-239），所以
		// 非零 SectionId 不能单独证明“新开一局”。只有 UID、章节、InBattle
		// ActiveSession 与未停 MOH.PlaySessionID 在同一锁快照中精确一致时，
		// 才恢复当前局，拒绝仅同关、空绑定、已结算或其他实例的继承。
		if bSess, ok := s.store.GetMOHSamePlayReconnectSession(state.uid, requestedSection); ok && bSess != nil {
			sectionID = bSess.SectionID
			battleID = bSess.SessionID
			bType = bSess.BattleType
			enterType1, enterType2, enterType3 = bSess.Type1, bSess.Type2, bSess.Type3
			enterUsePowerItem = bSess.UsePowerItem || s.store.MOHUsePowerItemForSection(state.uid, sectionID)
			power = 8
			fromSession = true
			samePlayMOHReconnect = true
			samePlaySessionID = bSess.SessionID
			reconnectPlaySessionID = bSess.SessionID
			prevSessionState = bSess.State
			restoredCarryover = bSess.MapCarryover
			log.Printf("[TCP] EnterSection: uid=%d section=%d exact MOH same-play resume session=%s",
				state.uid, sectionID, bSess.SessionID)
		} else if final, ok := s.store.GetMOHFinalReportReconnect(state.uid, requestedSection); ok && final != nil {
			if state.playSessionID != "" && state.playSessionID != final.PlaySessionID {
				log.Printf("[TCP] EnterSection: uid=%d reject MOH final report for different connection play_session=%s report_play_session=%s",
					state.uid, state.playSessionID, final.PlaySessionID)
			} else {
				sectionID = final.SectionID
				bType = final.BattleType
				finalMOHReport = final
				finalMOHReconnect = true
				log.Printf("[TCP] EnterSection: uid=%d section=%d exact MOH final-report resume instance=%s play_session=%s stop=%s",
					state.uid, sectionID, final.InstanceID, final.PlaySessionID, final.Stopped)
			}
		}
	}
	if !fromSession && !finalMOHReconnect {
		if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil {
			// ① 重连优先 —— 但只在「客户端没带 section」或「请求正是会话那一关」时。
			//
			// t2：pve.ActiveSession 从不清理（只有 SettleBattle 把 State 改成
			// Settled，GetActiveBattleSessionByUID 并不看 State），旧代码无条件
			// 采信它，导致「上一次会话的 section 覆盖本次显式请求」——玩家从
			// 资源本/活动关再进别的关卡时会被拽回上一关，表现为「点了前往作战
			// 却进了别的图」。现在请求值优先，并把不一致显式记日志。
			if requestedSection != 0 && requestedSection != bSess.SectionID {
				log.Printf("[TCP] EnterSection: uid=%d 活跃会话 section=%d 与请求 section=%d 不一致，以请求为准",
					state.uid, bSess.SectionID, requestedSection)
			} else if bSess.State != model.BattleSessionSettled {
				// t93：已结算实例不得被6001复活——显式同关进图视为新游玩入口（6013经助手铸新），sectionId=0真重连落在后面的5017分支。
				prevSessionState = bSess.State
				restoredCarryover = bSess.MapCarryover
				sectionID = bSess.SectionID
				battleID = bSess.SessionID
				bType = bSess.BattleType
				enterType1, enterType2, enterType3 = bSess.Type1, bSess.Type2, bSess.Type3
				enterUsePowerItem = bSess.UsePowerItem
				power = 8
				fromSession = true
				reconnectPlaySessionID = bSess.SessionID
				s.store.UpdateBattleSessionState(bSess.SessionID, model.BattleSessionInBattle)
				// 非 MOH 断线/5001 重登走新连接（!state.enteredSection && state.sectionID==0）重连同一未结算
				// InBattle 实例且已有持久化清场/续战状态时，保留 SaveEventIds 与持久化 MapCarryover，
				// 不按「新开一局」抹除残血/阵亡/已清事件；同连接已进图再发显式 6001 仍视为重开。
				// 若玩家存在 MOHSession（已手动停机或 PlaySessionID 不匹配而被 GetMOHSamePlayReconnectSession 拒），
				// 绝不回退为非 MOH 续战。
				hasMOHSession := false
				if pveSt := s.store.GetPlayerPveState(state.uid); pveSt != nil && pveSt.MOHSession != nil {
					hasMOHSession = true
				}
				if !hasMOHSession && requestedSection != 0 && sectionID != prologueSectionID &&
					!state.enteredSection && state.sectionID == 0 &&
					prevSessionState == model.BattleSessionInBattle &&
					(restoredCarryover != nil || len(s.store.SectionClearedEvents(state.uid, sectionID)) > 0) {
					samePlayNonMOHReconnect = true
					log.Printf("[TCP] EnterSection: uid=%d section=%d non-MOH same-play reconnect session=%s carryover=%v",
						state.uid, sectionID, bSess.SessionID, restoredCarryover != nil)
				}
			} else if requestedSection == bSess.SectionID && bSess.BattleType > 0 {
				// t234：同关、但会话已结算（State==Settled）时不复用它的进图参数，
				// 但**必须沿用它的玩法类型**。
				//
				// 现场（2026-11-04 23:41:23）：代理作战每轮结算后，客户端立刻用同一关
				// 再发一次 6001（这次没有 2002 choiceSection）。旧代码在 Settled 分支
				// 什么都不做 ⇒ bType 保持 0 ⇒ 被下面「非序章至少 main(1)」的兜底写成
				// 主线 ⇒ 回包 info.type=1 ⇒ 客户端 DataManager.lua:2577 判定为主线，
				// 调 ChapterSectionDataManager.SetOldsectionstate(10201)；讨伐关 id
				// 在 SectionData_Xls 里不存在，ChapterSectionDataManager.lua:692
				// 取 .chapter 直接 LuaException ⇒ 进图流程中断、界面卡加载。
				bType = bSess.BattleType
				enterType1, enterType2, enterType3 = bSess.Type1, bSess.Type2, bSess.Type3
				enterUsePowerItem = s.store.MOHUsePowerItemForSection(state.uid, bSess.SectionID)
				log.Printf("[TCP] EnterSection: uid=%d section=%d 会话已结算，沿用玩法类型 type=%d",
					state.uid, bSess.SectionID, bType)
				// 只认「显式请求同一关」：sectionId==0 的真重连不进这段，
				// 否则旧会话的玩法类型会被带进序章布局（section 仍是 16000000）。
			}
		}
	}
	if !fromSession && requestedSection == 0 {
		// 注：实时竞技场连接（serverType == 5）已在入口处独占处理并返回，严禁非 RTA 连接误入 live RTA。
		// RTA 出场：sectionId==0 也可能是 RTA 战场（MapHelper.lua:73 把 sectionId 置 0
		// 后进 RTA 图）。t73：房间已锁定（START/MAIN）时先按真实双方阵容推进一局
		// 并结算，把 300015 推给客户端；未锁定/无对手时 RunRTABattle 返回 nil，
		// 行为与旧实现逐字节一致。随后再回收房间态，否则玩家会被 300006 的
		// inRoom=true 反复拽回房间。
		if s.combat != nil && s.combat.RTA != nil {
			for _, push := range s.combat.RTA.RunRTABattle(state.uid) {
				writeTCPPacket(conn, state, push.CmdID, push.Body)
			}
			s.combat.RTA.AbandonStaleRoom(state.uid)
		}
		// ② 客户端明确表示「不在任何关卡」-> 回 NoReConnect(5017)，
		// 客户端走 ErrorToMain -> 主界面。回包只带 errorCode/flag：
		// 客户端只判 errorCode（DataManager.lua:2147~2155），
		// 不带 Info / HasMap / Offline 以免误导为可进图。
		resp := &pb.EnterSection_S2C{
			ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
			Flag:      proto.Int32(enterReq.GetFlag()),
		}
		if b, e := proto.Marshal(resp); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		// t22：失败 6001 必须立失败门闩（t88 语义），否则 sectionID 仍指向上一关，
		// 后续 6013 会被第三态「同图合法新战斗」放行（t93 断言：失败进图后不得开战）。
		state.enterRejected = true
		return
	} // ③ 否则走现有序章逻辑（sectionID 默认 16000000）

	// ③ 显式进图：客户端请求的关卡就是本次要打的关卡。
	//
	// 这行是「非序章关卡能否进图」的唯一开关：缺了它，sectionID 会一直是
	// 上面的默认值 16000000，任何非序章进图都会退化成序章（battleId 变成
	// 23000101、6001 回包 sectionId 变成 16000000），后续 6014/6021 全跟着错。
	//
	// 只在**没有**活跃会话（fromSession=false）时采用请求值：重连场景
	// （branch ①）以服务端会话为权威，绝不让客户端请求覆盖它。
	// 序章（16000000）请求同样走这里，赋值后与原流程逐字节一致。
	if !fromSession && enterReq.GetSectionId() != 0 {
		sectionID = enterReq.GetSectionId()
	}

	// Hard chapters 1-17 and normal mainline chapters 1-17 are server-authoritative
	// at the real 6001 entry. The client can skip 2002 and carry an explicit
	// sectionId, so these gates must run after sectionID is resolved and before
	// map construction/session actions.
	if s.store != nil {
		if err := s.store.HardChapterSectionEntryError(state.uid, sectionID); errors.Is(err, storage.ErrHardChapterSectionLocked) {
			log.Printf("[TCP] EnterSection: uid=%d section=%d hard chapter locked, reject %d", state.uid, sectionID, pb.Err_Locked)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_Locked)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, marshalErr := proto.Marshal(resp); marshalErr == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		if !samePlayMOHReconnect {
			if err := s.store.NormalMainStorySectionEntryError(state.uid, sectionID); errors.Is(err, storage.ErrNormalMainStorySectionLocked) {
				log.Printf("[TCP] EnterSection: uid=%d section=%d ordinary mainline section locked, reject %d", state.uid, sectionID, pb.Err_Locked)
				resp := &pb.EnterSection_S2C{
					ErrorCode: proto.Int32(int32(pb.Err_Locked)),
					Flag:      proto.Int32(enterReq.GetFlag()),
				}
				if b, marshalErr := proto.Marshal(resp); marshalErr == nil {
					writeTCPPacket(conn, state, pkt.MsgID, b)
				}
				state.enterRejected = true
				return
			}
			if err := s.store.NormalMainStoryPlotLockEntryError(state.uid, sectionID); errors.Is(err, storage.ErrNormalMainStoryPlotLocked) {
				log.Printf("[TCP] EnterSection: uid=%d section=%d ordinary plotlock prerequisite not passed, reject %d", state.uid, sectionID, pb.Err_Locked)
				resp := &pb.EnterSection_S2C{
					ErrorCode: proto.Int32(int32(pb.Err_Locked)),
					Flag:      proto.Int32(enterReq.GetFlag()),
				}
				if b, marshalErr := proto.Marshal(resp); marshalErr == nil {
					writeTCPPacket(conn, state, pkt.MsgID, b)
				}
				state.enterRejected = true
				return
			}
			if err := s.store.NormalMainStoryBranchEntryError(state.uid, sectionID); errors.Is(err, storage.ErrNormalMainStoryBranchLocked) {
				log.Printf("[TCP] EnterSection: uid=%d section=%d ordinary branch prerequisite not passed, reject %d", state.uid, sectionID, pb.Err_Locked)
				resp := &pb.EnterSection_S2C{
					ErrorCode: proto.Int32(int32(pb.Err_Locked)),
					Flag:      proto.Int32(enterReq.GetFlag()),
				}
				if b, marshalErr := proto.Marshal(resp); marshalErr == nil {
					writeTCPPacket(conn, state, pkt.MsgID, b)
				}
				state.enterRejected = true
				return
			}
		}
	}

	if finalMOHReconnect {
		s.clearPersistentMapCarryover(state)
		resp, buildErr := s.buildMOHFinalReportEnterSection(state.uid, finalMOHReport, enterReq.GetFlag(), state)
		if buildErr != nil {
			log.Printf("[TCP] EnterSection: uid=%d section=%d MOH final recovery failed: %v",
				state.uid, sectionID, buildErr)
			reject := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if body, marshalErr := proto.Marshal(reject); marshalErr == nil {
				writeTCPPacket(conn, state, pkt.MsgID, body)
			}
			state.enterRejected = true
			return
		}
		body, marshalErr := proto.Marshal(resp)
		if marshalErr != nil {
			log.Printf("[TCP] Failed to marshal MOH final EnterSection_S2C: %v", marshalErr)
			state.enterRejected = true
			s.sendTCPError(conn, state, 9998)
			return
		}
		writeTCPPacket(conn, state, pkt.MsgID, body)
		log.Printf("[TCP] EnterSection: uid=%d section=%d MOH final needSettle=true history=%d battleCursor=empty",
			state.uid, sectionID, len(resp.GetHistory()))
		return
	}

	// ---- P1：非序章关卡按 MapData/MapeventData 生成地图内容 ----
	// 灰度门控：sectionId == 16000000 必须逐字节保持旧逻辑（见 prologueSectionContent）。
	content := prologueSectionContent()
	if sectionID != prologueSectionID {
		reject5017 := func(reason string) {
			log.Printf("[TCP] EnterSection: uid=%d section=%d %s, reject 5017", state.uid, sectionID, reason)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
		}

		// 20261130：10110 等被 MaterialData 与 CounterfeitcopiesData 同时占号的
		// 关卡，在没有任何可信玩法类型（会话/2002）时无法可靠分流：进图内容、
		// battleId、体力、掉落、记账全不同。按正式协议 fail-closed 回 5017，
		// 绝不再按表序猜到讨伐。
		if bType == 0 && sectionOwnedByBothMaterialAndCounterfeit(sectionID) {
			reject5017("section owned by both MaterialData and CounterfeitcopiesData without play type")
			return
		}

		// C-P0-1 + C-P2-1：特殊玩法按 bType 互斥分发，避免序列 if 落入通用兜底或伪境扫描。
		switch bType {
		case battleTypeWeeklyBoss:
			c, ok := weeklyBossSectionContent(sectionID, bType)
			if !ok {
				reject5017("weeklyboss 关卡不在 WeeklybossData 或 battleId 非法")
				return
			}
			content = c
		case battleTypeRogue:
			c, ok := rogueSectionContentForPlayer(s.store, state.uid, sectionID, bType)
			if !ok {
				reject5017("rogue 战斗事件未就绪或非当前节点")
				return
			}
			content = c
		case battleTypeWorldBoss:
			c, ok := worldBossSectionContent(sectionID, bType)
			if !ok {
				reject5017("worldboss 配置缺失或 bossBattleId 非法")
				return
			}
			content = c
		case battleTypeTrail:
			// t3 战姬试用（trail=7）内容：CustommadebattleData 真源（sectionId 1..8），
			// 优先于 DarkareaData（两者 sectionId 都是 1..8，撞车点）。行缺失 → 5017 fail-closed。
			c, ok := buildTrialSectionContent(sectionID)
			if !ok {
				reject5017("trail section not in CustommadebattleData")
				return
			}
			content = c
		case battleTypeCatball:
			// C-P0-1：猫球难题（1..3）与压制暗区（1..8）撞号，必须直查 CatballproblemData。
			c, ok := catballSectionContent(sectionID)
			if !ok {
				reject5017("catball section not in CatballproblemData")
				return
			}
			content = c
		case battleTypeArena:
			// P0-1 / P2-6：演习（bType=6）走专属内容块并对齐 handler.PVPNowTime()，绝不撞暗区 1..8 或回退序章。
			c, ok := arenaSectionContentAt(sectionID, config.GetConfigManager(), handler.PVPNowTime().Unix())
			if !ok {
				reject5017("arena target sectionId invalid")
				return
			}
			content = c
		case battleTypeGuildBoss, battleTypeGuildBossSimulate:
			// Batch 6B Wave1 + GP-9：公会 Boss 正式讨伐(12) / 模拟作战(13) 241..244 ->
			// GuildBossSection.BossGroupID（30000035..38）。表缺失一律 5017，不回退序章。
			c, ok := guildBossSectionContent(sectionID)
			if !ok {
				reject5017("guildboss section/battle 非法")
				return
			}
			content = c
		case battleTypeGuildGvg:
			// Batch 6B Wave2：GVG 23999998 -> battleId 同值，敌方队伍 6013 注入。
			c, ok := guildGvgSectionContent(sectionID)
			if !ok {
				reject5017("guildgvg section/battle 非法")
				return
			}
			content = c
		case battleTypeTimeMain:
			// TimeMain(9) 全子玩法（ContinuousH / Fashion / NOContinuous / ContinuousV / Boss / TicketBoss）
			// 优先按活动玩法口径解析，避免如 ContinuousV 10110 与 CounterfeitcopiesData 10110 撞号。
			c, ok := buildTimeMainSectionContent(sectionID, enterType2)
			if !ok {
				reject5017("TimeMain invalid/missing battle content")
				return
			}
			content = c
		case battleTypeMaterial:
			// 数据采集（EnumBattle.material=3）必须直查 MaterialData_Xls。
			// 10110（热熔第 11 阶段）与 CounterfeitcopiesData_Xls[10110]（人马讨伐 10）
			// 同号；落入 default 会先命中讨伐行并下发 battleId=23910110，客户端按
			// type=3 预加载红爪却在 6014 收到人马，BattleBorn 取不到 Spine 卡死。
			c, ok := buildMaterialSectionContent(sectionID)
			if !ok {
				reject5017("material section not in MaterialData or battleId invalid")
				return
			}
			content = c
		default:
			// t88：伪境配置命中三态先行判别（仅通用/伪境分支）。
			cc, cst := counterfeitSectionContent(sectionID)
			if cst == counterfeitBad {
				reject5017("counterfeit content bad")
				return
			}
			if bType == battleTypeCounterfeit {
				if cst != counterfeitOK {
					reject5017(fmt.Sprintf("counterfeit bType=4 without valid config (state=%d)", cst))
					return
				}
				content = cc
			} else if cst == counterfeitOK {
				content = cc
			} else if bType != battleTypeTrail && bType != battleTypeWeeklyBoss && bType != battleTypeWorldBoss && bType != battleTypeCatball && bType != battleTypeRogue && bType != battleTypeArena && bType != battleTypeGuildBossSimulate {
				// t93/t100/t16/C-P0-1：特殊玩法（试用/周BOSS/世界BOSS/猫球/肉鸽）禁止落入通用兜底。
				if c, ok := buildSectionContentForType(sectionID, bType); ok {
					content = c
				} else {
					log.Printf("[TCP] EnterSection: section %d 没有 MapData 行，回退序章布局", sectionID)
				}
			} else {
				log.Printf("[TCP] EnterSection: section %d 没有 MapData 行，回退序章布局", sectionID)
			}
		}
	}

	// 缓存玩法类型供 6013 -> 6014 push.type 使用。
	// 序章恒为 0（EnumBattle.prologue），非序章用会话里客户端 ChoiceSection
	// 传上来的 type（主线=1）；若会话缺失（重连兜底）则按 section 是否序章推断。
	//
	// t21：这一步必须早于下面的编队定格 —— 义肢排异（weary）的开关是按
	// **玩法类型**查的（CombatsectionconfigData_Xls.rejectionAvailable，
	// 客户端 MapDataManager.lua:277 用的就是 msg.type），排异初值要在快照里
	// 一次写对，否则 6014 首帧就会显示错误的倒计时/已发生排异。
	state.battleType = bType
	if sectionID != prologueSectionID && state.battleType == 0 {
		// 兜底：非序章关卡至少是 main(1)。type=0 会让设备版客户端
		// MapRoleControl.lua:327 跳过整段 BattleBorn 出生逻辑（敌人不显示）。
		//
		// t234：但「讨伐（CounterfeitcopiesData）」这种非主线玩法绝不能兜成
		// main(1)——客户端 DataManager.lua:2577 按 type 分支，type=1 会把
		// 10201 这类讨伐关 id 交给主线章节状态机
		// ChapterSectionDataManager.SetOldsectionstate，而 SectionData_Xls
		// 里没有它 ⇒ ChapterSectionDataManager.lua:692 崩、卡加载。
		// 这里按关卡配表反推玩法类型（与上面内容构造同一份真源）。
		//
		// 20261130：先按「材料/讨伐唯一归属」补 3/4。旧实现只认讨伐，导致
		// 10010..10046 这类只在 MaterialData 里的关被兜成 main(1)，客户端按
		// 主线章节机读、体力与掉落也走错表。双表同号（10110）在更早处已
		// fail-closed，不会走到这里。
		if owner, ok := uniqueMaterialCounterfeitBattleType(sectionID); ok {
			state.battleType = owner
			log.Printf("[TCP] EnterSection: uid=%d section=%d 无会话类型，按材料/讨伐唯一归属推断 type=%d",
				state.uid, sectionID, state.battleType)
		} else if _, mok := config.GetConfigManager().GetMaze(sectionID); mok {
			state.battleType = battleTypeMaze
			log.Printf("[TCP] EnterSection: uid=%d section=%d 无会话类型，按 MazeData 推断 type=%d",
				state.uid, sectionID, state.battleType)
		} else {
			state.battleType = battleTypeMain
		}
	}
	if samePlayMOHReconnect {
		// 新 battle socket 的 autoBattle 默认 false，不能把当前局恢复成“强制手动”。
		// 只在连接尚未绑定该游玩实例时读取持久偏好；同一物理连接再次 6001
		// 处理同一实例时保留本连接当前的 6022 真值。
		if state.playSessionID != samePlaySessionID {
			restoreAutoBattleForEntry(s.store, state)
		}
		state.playSessionID = samePlaySessionID
	}
	rejectionEnabled := config.GetConfigManager().RejectionAvailableForBattleType(state.battleType)

	// ---- P1 E 项：非序章用玩家自己的编队（side 必须走 SidePlayerFor）----
	// t14：这里同时「定格会话级编队快照」。整条战斗链（6014 战斗推送、
	// 6021 结算回包）都复用这同一份快照，保证玩家看到的是自己编队里的人，
	// 且战斗内不再回读存档（TOCTOU：战斗中升级/换装不影响已进图数值）。
	//
	// t2 实机故障 2「编队不是玩家自己那队」的两个根因都在这段：
	//   a) 旧代码**无条件**先 buildPrologueSquadForBattle(23000101) 再让存档
	//      快照覆盖它。那条路径会打印「[TCP] 编队战姬 序章妮欧(pos1) 等级=60」，
	//      实机日志里与非序章存档编队日志交替出现，看上去像「进图用了序章队」。
	//      现在改成按关卡二选一，非序章绝不构建试用队（日志也就不会再出现）。
	//   b) 旧代码只按 player.default_formation 选队，完全忽略客户端 2002
	//      ChoiceSection 带上来的 squadId（玩家在编队面板里选中的那一队）。
	//      现在把会话里的 SquadID 透传给 BuildSquadSnapshotWithSquad。
	//
	// 快照缺失（存档里一个战姬都没有 / 编队全脏）时**不**再静默回退试用队：
	// 那会让玩家以为自己用的是自己的队，实际是序章 Lv60 妮欧，结算与星级判定
	// 全部张冠李戴。改为按 NoReConnect(5017) 回包，客户端
	// DataManager.lua:2147 走 MapDataManager.ErrorToMain(false) 回主界面。
	var squad *pb.BattleSquad
	preferredSquadID := int32(0)
	state.squadSnap = nil
	state.squadPb = nil
	state.trialCustomIDs = nil
	clearGvgRelaySession(state)
	if sectionID == prologueSectionID {
		// t11：6001 编队必须是两场战斗试用队的并集。客户端 MapPreLoadControl.Pre()
		// 只按这份 armorGirls 预加载 Spine，而「首战清场 -> 传送 xy=102」走的是
		// Transmit_S2C -> MapHelper.ReBuild（不重跑预加载、不重发 6001）；只发首战
		// 那一队会让第二战（莫丽丝/幽灵/希里乌斯）在 BattleBorn 取不到 spine，
		// 客户端抛 SkeletonAnimation=nil 的 LuaException 后整场战斗卡死。
		// 详见 buildPrologueSectionSquad 注释。
		squad = buildPrologueSectionSquad(state.uid)
	} else if state.battleType == battleTypeTrail {
		// t3 战姬试用（trail=7）：编队 = 试用队（CustommadeagData 驱动，Lv60），绝不用玩家存档编队。
		// customAG 主键来自会话 SquadID（客户端 2002 的 m_agData.customAG）；查不到行 → 5017 fail-closed。
		squadID := int32(0)
		if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil && bSess.SectionID == sectionID {
			squadID = bSess.SquadID
		}
		s2, err := buildTrialSquadForBattle(state.uid, sectionID, squadID)
		if err != nil {
			log.Printf("[TCP] EnterSection: uid=%d section=%d trial squad build failed: %v, reject 5017", state.uid, sectionID, err)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		squad = s2
		state.squadPb = s2
		// 记录试用队 customIDs 供 6004 选引擎。
		state.trialCustomIDs = []int32{squadID}
		if row, ok := config.GetConfigManager().GetCustomMadeBattle(sectionID); ok && row != nil {
			state.trialCustomIDs = append(state.trialCustomIDs, row.ExConfigure...)
		}
		state.squadSnap = combat.BuildTrialSquadInput(state.uid, state.trialCustomIDs, rejectionEnabled)
	} else if trialIDs, isTrialSec := config.GetConfigManager().SectionTrialCustomIDs(sectionID); isTrialSec {
		// 活动/主线体验关（sectionType==3）：必须按 exConfigure（CustommadeagData）装入固定试用编队，
		// 且客户端 UIBattleSettlementCtrl.lua:3077 用 DataSquad.armorGirls[i].base.id 查 CustommadeagData。
		if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil && bSess.SectionID == sectionID {
			if bSess.IsTrial && len(bSess.TrialCustomIDs) > 0 {
				trialIDs = bSess.TrialCustomIDs
			}
		}
		snap, s2 := buildSectionTrialSquad(state.uid, sectionID, trialIDs, rejectionEnabled)
		if s2 == nil || len(s2.GetArmorGirls()) == 0 {
			log.Printf("[TCP] EnterSection: uid=%d section=%d trial section squad empty (exConfigure=%v), reject 5017",
				state.uid, sectionID, trialIDs)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		squad = s2
		state.squadSnap = snap
		state.squadPb = s2
		state.trialCustomIDs = append([]int32(nil), trialIDs...)
	} else if state.battleType == battleTypeCatball {
		// 猫球难题（battleType=19）：按 320004 上传并落盘的选定猫球阵容+猫球装备+超级猫球构造我方战姬；
		// 仅当未传选定阵容（极简测试直入 6001）时才回退玩家普通编队。
		pSpecs, _, _ := s.store.BuildCatBallBattleSpecs(state.uid, sectionID)
		var snap *combat.SquadInput
		var s2 *pb.BattleSquad
		if len(pSpecs) > 0 {
			snap, s2 = buildCatballSquadFromSpecs(state.uid, combat.SidePlayerFor(state.uid), pSpecs, rejectionEnabled)
		} else {
			if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil && bSess.SectionID == sectionID {
				preferredSquadID = bSess.SquadID
			}
			snap, s2 = game.BuildSquadSnapshotWithSquad(s.store, state.uid, sectionID, preferredSquadID, rejectionEnabled)
		}
		if s2 == nil || len(s2.GetArmorGirls()) == 0 {
			log.Printf("[TCP] EnterSection: uid=%d section=%d catball squad empty, reject 5017", state.uid, sectionID)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		squad = s2
		state.squadSnap = snap
		state.squadPb = s2
	} else if state.battleType == battleTypeWorldBoss {
		snap, enterSquad, activeSquad := worldBossInitialSquad(s.store, state.uid, sectionID, rejectionEnabled, state)
		if enterSquad == nil || len(enterSquad.GetArmorGirls()) == 0 {
			log.Printf("[TCP] EnterSection: uid=%d section=%d worldboss 存档无有效出战阵容，拒绝进图 5017", state.uid, sectionID)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		squad = enterSquad
		state.squadSnap = snap
		state.squadPb = activeSquad
	} else if state.battleType == battleTypeGuildGvg {
		// Batch 6B Wave2 + 两队接力：出战编队严格来自 230020 的 PendingAttacks[uid]
		// （position 1..8 -> 玩家存档 AG GUID），按原版 3+3 拆成一队/二队快照，
		// 6001 返回 preloadSquad（二队在 pos=10..12 预加载，不占用 1..6 上场槽），
		// 绝不回退默认编队/序章试用队。
		slots, fleetPos, ok := s.store.GvgPendingAttackSlots(state.uid)
		if !ok {
			log.Printf("[TCP] EnterSection: uid=%d section=%d GVG 无有效 PendingAttack，拒绝进图 5017", state.uid, sectionID)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		team1Snap, team2Snap, preloadSquad, team1Squad, team2Squad := game.BuildGvgTeamSnapshotsFromSlots(
			s.store, state.uid, sectionID, slots, rejectionEnabled,
		)
		if team1Snap == nil || len(team1Snap.Units) == 0 || preloadSquad == nil || len(preloadSquad.GetArmorGirls()) == 0 {
			log.Printf("[TCP] EnterSection: uid=%d section=%d GVG 提交编队无可用战姬（fleet=%d slots=%d），拒绝 5017",
				state.uid, sectionID, fleetPos, len(slots))
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		setGvgRelaySession(state, &gvgRelaySession{
			team1PlayerSnap: team1Snap,
			team2PlayerSnap: team2Snap,
			team1Squad:      team1Squad,
			team2Squad:      team2Squad,
			rejectionOn:     rejectionEnabled,
			wave:            1,
		})
		squad = preloadSquad
		state.squadSnap = team1Snap
		state.squadPb = team1Squad
	} else {
		// 只有「会话就是本关」时才采信会话编队号，避免跨关沿用上一关的选队；Rogue 玩法固定用 71 号队。
		if bSess, ok := s.store.GetActiveBattleSessionByUID(state.uid); ok && bSess != nil && bSess.SectionID == sectionID {
			preferredSquadID = bSess.SquadID
		}
		if state.battleType == battleTypeRogue {
			preferredSquadID = game.RogueDefaultSquadID
		} else if state.battleType == battleTypeArena && preferredSquadID <= 0 && s.store != nil {
			if cs, ok := s.store.CombatSnapshot(state.uid); ok && cs != nil && cs.PVP != nil && cs.PVP.AttackSquadID > 0 {
				preferredSquadID = cs.PVP.AttackSquadID
			}
		}
		snap, s2 := game.BuildSquadSnapshotWithSquad(s.store, state.uid, sectionID, preferredSquadID, rejectionEnabled)
		if state.battleType == battleTypeRogue {
			snap, s2 = filterAndApplyRogueSquadHP(s.store, state.uid, snap, s2)
		}
		if s2 == nil || len(s2.GetArmorGirls()) == 0 {
			log.Printf("[TCP] EnterSection: uid=%d section=%d 存档无可用编队（squad=%d），拒绝进图并回 5017（不再用序章试用队伪装）",
				state.uid, sectionID, preferredSquadID)
			resp := &pb.EnterSection_S2C{
				ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
				Flag:      proto.Int32(enterReq.GetFlag()),
			}
			if b, e := proto.Marshal(resp); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			state.enterRejected = true
			return
		}
		squad = s2
		state.squadSnap = snap
		state.squadPb = s2
		// 演习真人镜像（bType=6 且 sectionID>0 为本服真实玩家）：
		// MapPreLoadControl.lua:539 算出 battleId = -sectionId < 0 会跳过 BattleData 机器人预加载，
		// 只能依赖 6001 EnterSection_S2C.Info.Squad.ArmorGirls 预加载守方 Spine 与技能。
		// 对齐 RTA（rta_battle_live.go:986-1029）：把守方（SideEnemy）前置于攻方之前送入 6001 预加载编队，
		// 同时保持 state.squadSnap / state.squadPb 与星级遥测仅含攻方我军，不污染 6013/6021/自动技能配置。
		if state.battleType == battleTypeArena && sectionID > 0 && sectionID != state.uid && s.store != nil && s.store.HasPlayer(sectionID) {
			if _, defPb := buildArenaPlayerDefenderSquadWithPB(s.store, sectionID, rejectionEnabled); defPb != nil && len(defPb.GetArmorGirls()) > 0 {
				if cloned, ok := proto.Clone(s2).(*pb.BattleSquad); ok && cloned != nil {
					// P2-4：对齐 GVG 预加载基址（game/squad.go:634），为守方分配 10+idx 的非碰撞 pos，
					// 保持 Side="enemy" 且 Showbufflist.Pos 与 Ag.Pos 同步：
					//   - MapPreLoadControl.lua:708-788 要求 pos > 0 才预加载 Spine/技能/猫球；
					//   - MapDataManager.lua:556-616 按 side 过滤己方 cb.squad，且读取 showbufflist.bufflist；
					//   - MapUIDataManager.lua:472-565 按 pos 写 m_agDataListSkill[pos] 且不按 side 过滤，
					//     pos=10+idx 可避免守方 1..4 覆盖攻方空槽位。
					const arenaDefenderPreloadPosBase int32 = 10
					combined := make([]*pb.BattleArmorGirl, 0, len(defPb.GetArmorGirls())+len(s2.GetArmorGirls()))
					for idx, defBag := range defPb.GetArmorGirls() {
						bagClone, okClone := proto.Clone(defBag).(*pb.BattleArmorGirl)
						if !okClone || bagClone == nil {
							continue
						}
						preloadPos := arenaDefenderPreloadPosBase + int32(idx)
						bagClone.Position = proto.Int32(preloadPos)
						if bagClone.Ag != nil {
							bagClone.Ag.Pos = proto.Int32(preloadPos)
							if bagClone.Ag.Showbufflist != nil {
								bagClone.Ag.Showbufflist.Pos = proto.Int32(preloadPos)
							}
						}
						combined = append(combined, bagClone)
					}
					combined = append(combined, s2.GetArmorGirls()...)
					cloned.ArmorGirls = combined
					squad = cloned
				}
			}
		}
	}

	// t76 T1：填入账号支援偏好。6001 Info.Squad（BattleSquad）的
	// supportType=3/supportEnergy=4 客户端 ChangeEnterSectionMsgFunction
	// 透传（DataManager.lua:2416），自动战斗据此自发 6028。
	// 6021 非序章复用 state.squadPb 同一份快照，自动一致；序章 6021
	// 走 squadForBattleEnd 重建（默认关闭），与 t70/t71 序章无支援一致。
	if squad != nil {
		cfgMgr := config.GetConfigManager()
		csCfg, hasCS := cfgMgr.GetCombatSectionConfig(state.battleType)
		supportDisabled := cfgMgr.IsTrialSection(sectionID) ||
			state.battleType == battleTypeTrail ||
			state.battleType == battleTypeCatball ||
			(hasCS && csCfg != nil && csCfg.SupportAvailable == 0)
		if supportDisabled {
			squad.SupportType = proto.Int32(0)
			squad.SupportEnergy = proto.Int32(0)
		} else {
			prefType, prefEnergy := s.store.GetSupportPrefs(state.uid)
			squad.SupportType = proto.Int32(prefType)
			squad.SupportEnergy = proto.Int32(prefEnergy)
		}
		if state.squadPb != nil && state.squadPb != squad {
			state.squadPb.SupportType = proto.Int32(squad.GetSupportType())
			state.squadPb.SupportEnergy = proto.Int32(squad.GetSupportEnergy())
		}
	}

	// ---- 星级判定遥测（t18）：定格「本场实际出战的战姬 tableId」----
	//
	// 2003 结算要判 SectionstarData_Xls 的 type=3/4（带 N 名<职业/核心>战姬
	// 过关），判定输入必须是**实际进图的那队人**。这里与 6014/6021 下发编队
	// 同源（state.squadPb），所以不会出现「结算界面显示 A 队、星级却按 B 队判」。
	//
	// 序章（16000000）不写：它的战斗是试用队，与存档编队无关。
	// t3 战姬试用（trail=7）同样不写：试用队（CustommadeagData）与存档编队无关，
	// 写进星级遥测会污染「实际出战战姬」判定输入。
	if sectionID != prologueSectionID && state.battleType != battleTypeTrail && state.battleType != battleTypeGuildBossSimulate && state.squadPb != nil {
		tables := make([]int32, 0, len(state.squadPb.GetArmorGirls()))
		for _, bag := range state.squadPb.GetArmorGirls() {
			if bag == nil || bag.GetBase() == nil {
				continue
			}
			tables = append(tables, bag.GetBase().GetTableId())
		}
		if len(tables) > 0 {
			s.store.RecordBattleSquadTables(state.uid, sectionID, tables)
		}
	}

	// ---- P1 F 项：不要把会话字符串当 battleId ----
	// 显式进图（请求带 sectionId）时 battleId 由「当前事件」决定；
	// 重连（sectionId==0，此时 sectionID 出自活跃会话）沿用会话 id，
	// 与既有守护测试 TestActiveSessionOverridesZeroSection 的语义一致。
	if sectionID != prologueSectionID && enterReq.GetSectionId() != 0 && content.battleID != "" {
		battleID = content.battleID
	}
	state.sectionID = sectionID
	// F1（t7 复审 / t10）：把「已下发场次」的作用域从**连接**收窄到**每次进图**。
	//
	// 客户端 TCP 是长连接：同一连接重刷同一关（1-2 为例）时，上一轮遗留的
	// foughtBattles 会让 nextBattleAfterClear 的硬护栏把第一波之后的候选全部
	// 拦下 -> 提前收口 6021（battleId = 首波）-> 2003 被 pve.go 的
	// premature-win 守卫拒绝（LastWonBattle != FinalBattleForSection），
	// 玩家卡在地图上只能重启客户端。
	//
	// 只在「客户端显式进图」(sectionId != 0) 时清零；重连（sectionId == 0，
	// 走上面的 ① 活跃会话分支）必须保留原集合，否则断线重连打断的多波次链
	// 会重新在 23010202 <-> 23010203 之间对跳。
	// 序章（16000000）不碰：该路径 currentEventID 恒 0、根本不读 foughtBattles，
	// 且要求与旧逻辑逐字节一致（见 prologueSectionContent 的灰度门控）。
	isSamePlayReconnect := requestedSection == 0 || samePlayMOHReconnect || samePlayNonMOHReconnect
	if sectionID != prologueSectionID && !isSamePlayReconnect {
		state.clearMapCarryover()
		if s.store != nil {
			s.store.ClearBattleSessionMapCarryover(state.uid, reconnectPlaySessionID)
		}
		state.foughtBattles = nil
		state.fightingBattleID = 0
		// 新的一次显式进图 = 新的一场战斗会话，战斗瞬态随之复位（t32/t61）。
		// 与 foughtBattles 同作用域：重连分支不清，避免断线重连丢失玩家的自动状态。
		// t61：瞬态复位后按持久偏好恢复自动开关；缺键/无记录默认关闭。
		// t9（2026-11-09）：战姬试用强制手动，不恢复持久偏好 —— 原版客户端在该玩法里
		// 按设计隐藏自动战斗按钮（UIAutoCombatCtrl.lua:144-165），恢复自动后玩家没有
		// 任何入口切回手动（uid=100004 12:51:56 现场即此链路，详见 autobattle_entry.go）。
		restoreAutoBattleForEntry(s.store, state)
		state.actionSkillSettled = false
		// t15：显式进图 = 新的一次游玩，本图「已清事件」随之作废（关卡允许重刷）。
		state.settledBattles = nil
		state.battleEventIDs = nil
		clearMapEventAckCursor(state)
		state.replayBattleID = 0
		state.replaySettlement = false
		if s.store != nil {
			s.store.ClearSectionClearedEvents(state.uid, sectionID)
			// t3（t2 R3）：显式进图 = 一条新的战斗链，链累计遥测归零。
			// 与 ClearSectionClearedEvents 同作用域：不重置的话同一关反复刷会把
			// EnemyKills/Deaths 无限累加，2003 会把 funType=10/41 的任务计数放大。
			s.store.ResetBattleChainTelemetry(state.uid, sectionID)
		}
	} else if isSamePlayReconnect {
		if reconnectPlaySessionID != "" {
			state.playSessionID = reconnectPlaySessionID
		}
		if state.mapCarryover == nil && restoredCarryover != nil {
			state.mapCarryover = modelCarryoverToCombat(restoredCarryover)
		}
	}
	if state.battleType == battleTypeArena && s.store != nil {
		// 演习（bType=6）：2002 ChoiceSection.power（1=自动 / 0=手动，UIJJCEnemyInfoCtrl.lua:482-504）
		// 持久化在 PVP.ActiveBattleAuto；局内 SystemconfigData[99900205]==0 锁死自动按钮，
		// 必须在 restoreAutoBattleForEntry 之后写入 state.autoBattle，确保 6001 Info.Auto 精确透传。
		if cs, ok := s.store.CombatSnapshot(state.uid); ok && cs != nil && cs.PVP != nil {
			state.autoBattle = cs.PVP.ActiveBattleAuto
		} else {
			state.autoBattle = false
		}
	}
	if state.mapCarryover != nil {
		if !isMapCarryoverEligible(config.GetConfigManager(), state) ||
			state.mapCarryover.SectionID != sectionID ||
			state.mapCarryover.BattleType != state.battleType ||
			(reconnectPlaySessionID != "" && state.mapCarryover.PlaySessionID != reconnectPlaySessionID) {
			state.clearMapCarryover()
		}
	}

	// 零 SectionId 重连与同局显式重连（MOH / 非 MOH 断线重连）共用存档里的真实已清事件，
	// 并将连接游标推进到当前 MapConfig 中下一场未清 COMBAT，
	// 保证后续 6004 解析的是下一场而不是客户端已恢复跳过的旧场。
	saveEventIDs := []int32{}
	if sectionID != prologueSectionID && s.store != nil {
		if isSamePlayReconnect {
			if ids := s.store.SectionClearedEvents(state.uid, sectionID); len(ids) > 0 {
				saveEventIDs = ids
			}
		}
		if isSamePlayReconnect && len(saveEventIDs) > 0 {
			if nextEventID := nextUnclearedCombatPointInMap(
				config.GetConfigManager(), sectionID, saveEventIDs,
			); nextEventID != 0 {
				content.currentEventID = nextEventID
				if nextBattleID, ok := config.GetConfigManager().BattleIDForMapEventResolved(nextEventID); ok {
					content.battleID = strconv.Itoa(int(nextBattleID))
					battleID = content.battleID
				}
			}
		}
	}
	state.currentEventID = content.currentEventID
	// t52：缓存进图内容块的 battleID，供 6004 FightStart 在「无事件游标」
	// （塔/暗区/猫球 currentEventID==0）时直接使用。序章 content 来自
	// prologueSectionContent（fromConfig=false、battleID=""），缓存恒为空。
	state.contentBattleID = content.battleID
	state.contentFromConfig = content.fromConfig
	if sectionID == prologueSectionID {
		state.curXY = 101
		state.prologueMapEvents = 0
		state.prologueFirstBattleCleared = false
		state.prologueSceneSwitched = false
	} else {
		state.prologueMapEvents = 0
		state.prologueFirstBattleCleared = false
		state.prologueSceneSwitched = false
		if content.curXY > 0 {
			state.curXY = content.curXY
		}
	}

	// Wawe（本图已完成的战斗场次数，0 基）：
	//   非序章 = 当前 COMBAT 事件在 evtGroup 战斗链上的 0 基序号
	//            （1-1 首战 20010101 -> 0，第二战 20010102 -> 1）；
	//   序章   = 0（序章战斗内 UI 不显示场次，CombatMainController 的
	//            ShowWaveAndBattleNumber 在 prologue 下直接隐藏，且客户端
	//            OnBattleEnd 会本地自增，服务端只需给初始值）。
	enterWawe := int32(0)
	if sectionID != prologueSectionID {
		if idx, ok := config.GetConfigManager().CombatEventIndexInMap(sectionID, content.currentEventID); ok {
			enterWawe = idx
		}
	}

	// P1 缺口 G1 观测点（只读，不影响任何行为）：记录这次进图的内容来源。
	// 序章必须 fromConfig == false（走旧硬编码路径），非序章必须 == true。
	obsAddr := conn.RemoteAddr().String()
	s.recordSectionObservation(obsAddr, func(obs *SectionSourceObservation) {
		obs.SectionID = sectionID
		obs.FromConfig = content.fromConfig
		obs.CurrentEventID = state.currentEventID
		obs.CurXY = content.curXY
		obs.AllWawe = content.allWawe
	})

	// t15：重连必须下发**真实**的「本次进图已清事件」。
	// 现场（2026-11-09 13:34:55）：14000000 系列连战收口后客户端回图，因
	// SaveEventIds 恒空仍把 21020103 当未打，自动寻路再次 6004/6013 → 5017。
	// 显式进图只有在 exact 同局 MOH 重连时恢复；新的一次游玩仍保持空数组。

	// 3008='1' 先于 6001 到达时回填 section 与出战编队，确保代理作战准确绑定本关
	if sectionID != 0 && sectionID != prologueSectionID && s.store != nil &&
		state.battleType != battleTypeArena && state.battleType != battleTypeGuildBossSimulate {
		s.store.PatchMOHSection(state.uid, sectionID, state.battleType)
		if squad != nil && squad.GetId() != 0 {
			s.store.PatchMOHSquadForSection(state.uid, sectionID, squad.GetId())
		}
	}

	if state.battleType == battleTypeTimeMain {
		enterType1, enterType2, enterType3 = resolveTimeMainEnterTypes(sectionID, enterType1, enterType2, enterType3)
	}
	if !enterUsePowerItem && s.store != nil && sectionID != 0 && sectionID != prologueSectionID {
		enterUsePowerItem = s.store.MOHUsePowerItemForSection(state.uid, sectionID)
	}

	enterSquad := squad
	enterEnergy := buildSectionSupportEnergyForSquad(s.store, state.uid, state.battleType, preferredSquadID, sectionID)
	if state.mapCarryover != nil && isSamePlayReconnect {
		enterSquad = combat.ApplyCarryoverToBattleSquad(squad, state.mapCarryover)
		state.mapCarryover.ApplyMapEnergy(enterEnergy)
	}

	// Relay preloads can contain two teams. Use the active team for both plan lookups.
	autoSquad := state.squadPb
	if autoSquad == nil {
		autoSquad = squad
	}
	resp := &pb.EnterSection_S2C{
		ErrorCode:    proto.Int32(int32(pb.Err_Success)), // 9
		Flag:         proto.Int32(enterReq.GetFlag()),
		HasMap:       proto.Bool(true),
		NeedSettle:   proto.Bool(false),
		UsePowerItem: proto.Bool(enterUsePowerItem),
		// OfflineOption.num = **本场是第几场**（1 基），无会话为 0（t227）。
		//
		// 客户端语义（三处消费，全部按「第几场」理解）：
		//  - UIMapCtrl.lua:124 套 I18n「moh_start_tip」=「第%d场开始」（I18nData_Xls_1.lua:12507）
		//    —— 发「已完成场数」会在每场开头显示「第0场开始」/「第1场开始」这种差一场的文案；
		//  - MultipleOnHookControl.lua:118 / :132 用 count >= ONHOOK_COUNT 判停
		//    —— 1 基时第 30 场收口正好停住，0 基要等第 31 场（多打一轮）；
		//  - MapHelper.lua:190 SetCurrentOnHookCount + UIMultipleOnHookCtrl.lua:80 显示「N/共 M 次」，
		//    以及 MapHelper.lua:167-171 的断线重连补打判定（本地 < 服务端 ⇒ RestartSection）。
		Offline: &pb.OfflineOption{
			Num: proto.Int32(s.store.MOHSessionRoundNoForSection(state.uid, sectionID)),
		},
		// History = 本次挂机会话已完成的轮次战报（t212）。
		//
		// 客户端 DataManager.lua:2382 用它 SetMiddleReport，悬浮窗「战报」
		// 按钮的 UIMultipleOnHookReportCtrl 就是读这份列表；恒发空数组会让
		// 面板一直显示「暂未有战报」。长度 = Offline.num - 1（num 是「本场是第几场」）。
		History: s.store.MOHSessionHistoryPbForSection(state.uid, sectionID),
		Info: &pb.BattleSectionInfo{
			SectionId:    proto.Int32(sectionID),
			CurXy:        proto.Int32(content.curXY),
			Points:       content.points,
			Power:        proto.Int32(power),
			Squad:        enterSquad,
			EventRewards: []*pb.BattleEventReward{},
			Store: &pb.BattleStore{
				Id:        proto.Int32(0),
				GoodsList: []*pb.BattleGoods{},
			},
			Xys:          content.xys,
			AgExp:        proto.Int32(0),
			Rewards:      []*pb.Reward{},
			HistoryXys:   []int32{},
			SaveEventIds: saveEventIDs,
			Hinders:      []int32{},
			// Wawe = 本图**已完成的战斗场次数**（0 基），不是"当前第几场"。
			// 客户端口径：MapDataManager.lua:266 mMapAllData.wawe = msg.wawe；
			// MapDataControl.GetCurFightCnt() 直接返回它；战斗内
			// CombatMainController.lua:351 显示 GetCurFightCnt()+1，
			// 所以首场必须发 0 才显示 "1/N"（旧硬编码 1 导致实机 BATTLE 2/2）。
			// 计算方式：当前事件在该图 COMBAT 事件序列中的 0 基序号；
			// 序章（currentEventID==0）保持旧值 0（首战）与 1（第二战）由下方
			// prologueWawe 决定，见紧随其后的赋值。
			Wawe:    proto.Int32(enterWawe),
			AllWawe: proto.Int32(content.allWawe), // 序章=2（旧硬编码）；非序章=各 COMBAT 事件 enemyWave 之和（客户端 GetFightAllWaveCnt 口径）
			// t21：必须下发**定稿后**的玩法类型（非序章已兜底成 battleTypeMain=1）。
			// 客户端用 Info.type 查 CombatsectionconfigData_Xls
			// （MapDataManager.lua:277 的 msg.type）决定 rejectionAvailable，
			// 发 0 会让主线被当成序章：排异 UI 全隐藏、开关也永远读到 0。
			Type:        proto.Int32(state.battleType),
			Auto:        proto.Bool(state.autoBattle),
			Config:      buildStoreAutoConfig(s.store, autoSquad, state.uid, autoSkillPreferForBattle(s.store, state.uid, state.battleType, autoSquad.GetId())),
			ReviveTimes: proto.Int32(0),
			Energy:      enterEnergy,
			BattleId:    proto.String(battleID),
			InBattle:    proto.Bool(false),
			BonusTimes:  proto.Int32(0),
		},
	}
	// 6026 复活回包要复用这份 info（见 tcpConnState.lastSectionInfo 注释）。
	if enterType1 != 0 {
		resp.Type1 = proto.Int32(enterType1)
	}
	if enterType2 != 0 {
		resp.Type2 = proto.Int32(enterType2)
	}
	if enterType3 != 0 {
		resp.Type3 = proto.Int32(enterType3)
	}
	state.lastSectionInfo = resp.Info

	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal EnterSection_S2C: %v", err)
		state.enterRejected = true
		s.sendTCPError(conn, state, 9998)
		return
	}
	// t88：仅完整验证通过并即将下发成功响应时解除失败门闩；此前任何
	// 5017/提前 return 路径均保留闩，失败 6001 不得重新放行旧缓存。
	state.enterRejected = false
	state.enteredSection = true
	state.sectionQuit = false
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

func (s *TCPServer) handleUnLockPlot(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	plotReq := &pb.UnLockPlot{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, plotReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal UnLockPlot: %v", err)
			if b, e := proto.Marshal(&pb.UnLockPlot_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError))}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	if state.token != "" {
		s.store.UnlockPlot(state.token, plotReq.GetId())
	}
	resp := &pb.UnLockPlot_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal UnLockPlot_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

func (s *TCPServer) handleUnLockDictionary(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	dictReq := &pb.UnLockDictionary{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, dictReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal UnLockDictionary: %v", err)
			if b, e := proto.Marshal(&pb.UnLockDictionary_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError))}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	if state.token != "" {
		s.store.UnlockDict(state.token, dictReq.GetId())
	}
	resp := &pb.UnLockDictionary_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal UnLockDictionary_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

func (s *TCPServer) handlePlotSkip(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	reqID, skipType, skipID := parsePlotSkip(pkt.BodyBytes)
	// t84：ACK 不入库。跳过≠看过（与 6011/6010 解锁口径分离；缺口见 PROGRESS）。
	log.Printf("[TCP] PlotSkip ACK-only type=%d id=%d (reqID=%d, not stored)", skipType, skipID, reqID)
	writeTCPPacket(conn, state, pkt.MsgID, encodePlotSkipS2C(reqID, int32(pb.Err_Success)))
}

func (s *TCPServer) handleMove(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	moveReq := &pb.Move{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, moveReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal Move: %v", err)
			if b, e := proto.Marshal(&pb.Move_S2C{ErrorCode: proto.Int32(int32(pb.Err_ParamError)), Flag: proto.Int32(0)}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	state.curXY = moveReq.GetXy()
	log.Printf("[TCP] Move to xy=%d flag=%d", moveReq.GetXy(), moveReq.GetFlag())
	resp := &pb.Move_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Flag:      proto.Int32(moveReq.GetFlag()),
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal Move_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

// nextUnclearedCombatPointInMap 从正规 MapData/MapeventData 顺序寻找下一场
// 尚未清理的代表战斗事件。已清事件沿用客户端 CreateNextEvent 的前进口径，
// 只推进服务端连接游标，不生成或改写地图坐标。
func nextUnclearedCombatPointInMap(cfg *config.ConfigManager, sectionID int32, clearedIDs []int32) int32 {
	if cfg == nil || sectionID == 0 || len(clearedIDs) == 0 {
		return 0
	}
	cleared := make(map[int32]bool, len(clearedIDs))
	for _, eventID := range clearedIDs {
		if eventID != 0 {
			cleared[eventID] = true
		}
	}
	current := cfg.FirstCombatPointInMap(sectionID)
	seen := make(map[int32]bool, len(clearedIDs)+1)
	for current != 0 && !seen[current] {
		if !cleared[current] {
			return current
		}
		seen[current] = true
		current = cfg.NextCombatEventInMap(sectionID, current)
	}
	return 0
}

func (s *TCPServer) handleMapEvent(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	mapEvtReq := &pb.MapEvent{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, mapEvtReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal MapEvent: %v", err)
			if b, e := proto.Marshal(&pb.MapEvent_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
				Flag:      proto.Int32(0),
				EventType: proto.Int32(0),
			}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	log.Printf("[TCP] MapEvent flag=%d (curXY=%d)", mapEvtReq.GetFlag(), state.curXY)

	// Prologue scene transition (Section 16000000).
	// MapData 16000000 has EMPTY nodeGroup.doors, so the player can never WALK from
	// node1 (scene 8136; point 201 = battle 23000101) to node2 (scene 8137; point 102
	// = battle 23000201). The client's CHANGESCENE handler (event 20000011,
	// eventParam1={102}) only sends MapEvent and continues the chain; the actual scene
	// switch is MapStateControl.Transmit (LocalMove + MapHelper.ReBuild), which is
	// driven EXCLUSIVELY by the server's Transmit_S2C. So the server must push it here.
	// Wave 1B: tighten gate so transition only occurs after battle 23000101 is cleared.
	if (state.sectionID == 0 || state.sectionID == prologueSectionID) && state.prologueFirstBattleCleared && state.curXY == 201 && !state.prologueSceneSwitched {
		state.prologueMapEvents++
		if state.prologueMapEvents >= 2 {
			state.prologueSceneSwitched = true
			state.curXY = 102
			transPush := &pb.Transmit_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_Success)),
				Flag:      proto.Int32(mapEvtReq.GetFlag()),
				Xy:        proto.Int32(102),
			}
			if tb, mErr := proto.Marshal(transPush); mErr == nil {
				writeTCPPacket(conn, state, int32(pb.Cmd_Transmit), tb)
				log.Printf("[TCP] Prologue scene transition: pushed Transmit_S2C xy=102 (scene 8136 -> 8137)")
			}
		}
	}

	// t24：出口事件回包必须带 eventType=EXIT(2)。
	//
	// 客户端 DataManager.OnMapEventCallBack（work/device_lua_all/DataManager.lua:2724-2740）
	// 只在 msg.eventType == CONST.MAP_EVENT.EXIT 时调用 MapEventControl.TriggerExitEvent()
	// → MapHelper.SetMapEnd(true)（client_dump/lua/Logic/Map/MapEventControl.lua:142-160）；
	// CONST.lua:544 定义 EXIT = 2。旧代码恒发 eventType=0，玩家走到 mapExit
	// （16110201 的 801）触发出口事件后拿不到 EXIT，永远无法离开地图。
	// t3（t2 诊断 R1）：判定口径从"坐标命中 mapExit"扩展为"事件链"，坐标只作兼容。
	//
	// 【现场】16100101（1-1）的 mapExit=[701]，但客户端的出口事件不是走到 701 触发的：
	// MapEventControl.CreateNextEventWithCoord（work/effective_lua/MapEventControl.lua:279-303）
	// 把最后一场战斗事件（20010102）的 jumpId（20010103，MapeventData.type=2 出口）
	// 挂到**当前坐标** 601，LocalInvokeEvent 的 EXIT 分支（:174-175）就地发 6003。
	// 服务端旧判定只认 701，于是恒回 eventType=0（2026-11-11 12:55:54 现场：
	// traffic 有 "MapEvent flag=1 (curXY=601)"，紧邻的 "MapEvent at map exit …
	// eventType=EXIT" 一条都没有），客户端 OnMapEventCallBack
	// （DataManager.lua:2724-2739）不调 TriggerExitEvent → 不 SetMapEnd → 不发
	// 2003 → 关卡永不收口，只能手动撤退。
	eventType := s.mapEventExitType(state)
	if eventType == 2 { // CONST.MAP_EVENT.EXIT
		state.sectionQuit = true
		state.enteredSection = false
		s.clearPersistentMapCarryover(state)
	}
	resp := &pb.MapEvent_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Flag:      proto.Int32(mapEvtReq.GetFlag()),
		EventType: proto.Int32(eventType),
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal MapEvent_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

func (s *TCPServer) handleFightStart(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	fsReq := &pb.FightStart{}
	// t88：失败门闩——本连接进图曾被 5017 拒绝且尚未合法恢复时，6004
	// 直接复用 EnterSection 错误码拒绝，不写战斗状态、不推进游标。
	if state.enterRejected {
		log.Printf("[TCP] FightStart rejected: enterRejected set, no valid entry context")
		// FightStart_S2C.battleId 是 proto2 required 字段，空串会使 Marshal
		// 直接失败而发不出包（实测）；拒包用 "0" 占位——Atoi 得 0 即“无战斗”，
		// 与三级解析的任何真实 battleId 都不相等。客户端只判 errorCode
		//（DataManager.lua:2147~2155）走 ErrorToMain，不读该值，故与“空”等价且可送达。
		resp := &pb.FightStart_S2C{
			ErrorCode: proto.Int32(int32(pb.ErrorEnum_ErrorEnum_NoReConnect)),
			Flag:      proto.Int32(fsReq.GetFlag()),
			BattleId:  proto.String("0"),
		}
		if b, e := proto.Marshal(resp); e == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		return
	}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, fsReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal FightStart: %v", err)
			if b, e := proto.Marshal(&pb.FightStart_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
				Flag:      proto.Int32(0),
				BattleId:  proto.String("0"),
			}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	if state.serverType == 5 && s.combat != nil && s.combat.RTA != nil {
		if rspBytes, ok := s.combat.RTA.LiveHandleFightStart(state.uid, fsReq.GetFlag()); ok {
			s.registerRTAConn(state.uid, conn, state)
			writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
			return
		}
	}
	// t52：battleId 解析三级（fightStartBattleID）——
	//   ① 当前事件游标（主线/多波次地图；命中时 fromEvent=true）；
	//   ② 6001 内容块缓存（塔/暗区/猫球等无事件游标的单场战斗，fromEvent=false）；
	//   ③ 旧坐标映射兜底（只剩序章能到这里，行为零变化）。
	if cfg := config.GetConfigManager(); cfg != nil && isMapEncounterState(cfg, state) && state.curXY > 0 {
		if evAtXY, _, okAtXY := combatEventAtMapPoint(cfg, state.sectionID, state.curXY); okAtXY && evAtXY != 0 {
			if ptCur, okCur := mapPointForResolvedEvent(cfg, state.sectionID, state.currentEventID); !okCur || ptCur != state.curXY {
				state.currentEventID = evAtXY
			}
		}
	}
	battleIDStr, fromEvent := fightStartBattleID(state)
	log.Printf("[TCP] FightStart flag=%d battleId=%s (curXY=%d event=%d fromEvent=%v)",
		fsReq.GetFlag(), battleIDStr, state.curXY, state.currentEventID, fromEvent)

	// 记住本场 battleId：6013 BattleStart 随后就到，而下面的游标推进会改掉
	// currentEventID，此时再去读游标就会开成「下一场」。
	if v, convErr := strconv.Atoi(battleIDStr); convErr == nil {
		state.fightingBattleID = int32(v)
		// 记入本会话「已下发场次」，供 6019 清场时的回跳护栏使用。
		state.markFought(state.fightingBattleID)
		// t15：记住本场对应的地图事件（fromEvent 时游标即将推进，必须先取）。
		if fromEvent {
			state.noteBattleEvent(state.fightingBattleID, state.currentEventID)
		}
		// 新的真实战斗开始后，上一段 PLOT/NPC 的连接游标不再代表当前本地前沿。
		clearMapEventAckCursor(state)
		// t15：门闩已消耗（本连接开过战）却再次收到**已结算**同一场的 6004 =
		// 客户端回图后把已清事件又当成未打（SaveEventIds 缺同步的老现象）。
		// 这里只标记、不拒绝：回包仍成功，6013 才有一次合法重放机会。
		if !state.enteredSection && state.isSettled(state.fightingBattleID) {
			state.replayBattleID = state.fightingBattleID
			log.Printf("[TCP] FightStart replay of settled battle %d (section=%d event=%d): gate may open once, no rewards",
				state.fightingBattleID, state.sectionID, state.currentEventID)
		}
	}

	// 开打后推进事件游标：按 evtGroup 顺序取下一场 COMBAT 事件。
	// 没有下一场则保持当前事件（不要回落到坐标兜底，避免同一场战斗被算两次）。
	if fromEvent && state.replayBattleID != state.fightingBattleID {
		prev := state.currentEventID
		if next := config.GetConfigManager().NextCombatEventInMap(state.sectionID, prev); next != 0 {
			state.currentEventID = next
		}
	}

	// P1 缺口 G1 观测点（只读，不影响任何行为）：记录本次 FightStart 的
	// battleId 来源与**推进后**的事件游标。
	// 序章必须 fromEvent == false（battleId 走 curXY 坐标兜底），
	// 且事件游标必须恒为 0（NextCombatEventInMap 对序章不可达）。
	obsAddr := conn.RemoteAddr().String()
	s.recordSectionObservation(obsAddr, func(obs *SectionSourceObservation) {
		obs.CurrentEventID = state.currentEventID
		obs.FightCount++
		obs.LastFightBattleID = battleIDStr
		obs.LastFightFromEvent = fromEvent
	})

	resp := &pb.FightStart_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Flag:      proto.Int32(fsReq.GetFlag()),
		BattleId:  proto.String(battleIDStr),
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal FightStart_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

func (s *TCPServer) handleTransmit(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	transReq := &pb.Transmit{}
	if len(pkt.BodyBytes) > 0 {
		if err := proto.Unmarshal(pkt.BodyBytes, transReq); err != nil {
			log.Printf("[TCP] Failed to unmarshal Transmit: %v", err)
			if b, e := proto.Marshal(&pb.Transmit_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_ParamError)),
				Flag:      proto.Int32(0),
				Xy:        proto.Int32(0),
			}); e == nil {
				writeTCPPacket(conn, state, pkt.MsgID, b)
			}
			return
		}
	}
	state.curXY = transReq.GetXy()
	log.Printf("[TCP] Transmit to xy=%d flag=%d", transReq.GetXy(), transReq.GetFlag())
	resp := &pb.Transmit_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Flag:      proto.Int32(transReq.GetFlag()),
		Xy:        proto.Int32(transReq.GetXy()),
	}
	respBytes, err := proto.Marshal(resp)
	if err != nil {
		log.Printf("[TCP] Failed to marshal Transmit_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, respBytes)
}

func (s *TCPServer) handleQuitSection(conn net.Conn, pkt *TCPPacket, state *tcpConnState) {
	// 客户端链路（铁律 4 完整边界精读：UICombatSystemMenuCtrl.OnExitBtnClick
	// 221-328，其中 sureFunc 259-296）：
	//   UICombatSystemMenuCtrl.lua:279  pcall(SocketReqCenter.SendMsg_QuitSection())
	//     -> 空 body（QuitSection { }）
	//   DataManager.lua:2492-2512 OnQuitSectionCallBack(_msg)
	//     -> Utility.SendMsg_SettleAccounts() -> 2003 结算（普通/主线图）
	//
	// 【必须回包】客户端发完 6008 后**立即**关 UI、回跳 UISection/UIMain，
	// 不等待回包；但结算包 2003 只在 OnQuitSectionCallBack 里发。
	// 服务端不回 S2C => 客户端永不结算 => 玩家卡在地图里只能重登
	// （实机 01:04:39 / 01:04:41 两次 "Unknown msgId 6008"，01:05:21 被迫重登）。
	//
	// 【不清会话】紧随其后的 2003 结算要用 BattleSession（服务端权威口径，
	// 见 mainline_wave_switch_test.go 的 TestSettleAccountsAuthoritativeWhenEmptyBody）；
	// sectionID / 会话在 2003、断线或下一次 EnterSection 时自然更替。
	// 退出按钮的两条「不发 6008」路径（trail 玩法提前 return、
	// 已结算时弹「不能中断战斗」）都在客户端侧，服务端无需区分。
	if _, err := pb.UnmarshalQuitSectionReq(pkt.BodyBytes); err != nil {
		log.Printf("[TCP] Failed to unmarshal QuitSection req: %v", err)
		if state.serverType == 5 {
			// RTA 连接绝不回 6008_S2C（DataManager.OnQuitSectionCallBack 不检错误码，会强发 2003）。
			return
		}
		if b, mErr := pb.MarshalQuitSectionRsp(&pb.QuitSectionRsp{
			ErrorCode: int32(pb.Err_ParamError),
		}); mErr == nil {
			writeTCPPacket(conn, state, pkt.MsgID, b)
		}
		return
	}
	// RTA 6008 口径：仅在 RTA 连接（serverType==5）上路由到 LiveHandleQuitSection 且绝不回 6008_S2C，
	// 严禁 PVE/大厅连接上的 6008 误投降正在进行的 live RTA 房间。
	if state.serverType == 5 {
		handledByRTA := false
		if s.combat != nil && s.combat.RTA != nil {
			_, handledByRTA = s.combat.RTA.LiveHandleQuitSection(state.uid)
		}
		state.currentEventID = 0
		state.fightingBattleID = 0
		state.sectionQuit = true
		state.enteredSection = false
		state.clearMapCarryover()
		clearWorldBossRelayTeams(state)
		clearNonTurnSupportState(state)
		log.Printf("[TCP] RTA QuitSection (6008) handled without 6008_S2C: uid=%d handled=%v serverType=%d",
			state.uid, handledByRTA, state.serverType)
		return
	}
	// t209：把连接态的真实 section 补进挂机会话。3008="1"（开始挂机）常在
	// 进图之前发出，那一刻 pve.ActiveSession 还是 nil，会话的 SectionID 只能是 0；
	// 6008 带着真实 section 回来，补上它，否则 offlineReport.sectionId=0
	// 让结束面板查不到章节文案。只补零值，不覆盖已有 section。
	s.store.PatchMOHSection(state.uid, state.sectionID, 0)
	// 进度残留清理（t10 补充）：退出地图意味着本轮探索作废，事件游标与
	// 「已下发场次」不得跨轮次残留，否则同一连接再次进图时会被
	// nextBattleAfterClear 的硬护栏提前收口（与上面 F1 的进图重置互为保险）。
	//
	// 【红线】sectionID / BattleSession 保持不清：紧随其后的 2003 结算要用它
	// 做服务端权威判定（TestSettleAccountsAuthoritativeWhenEmptyBody /
	// TestQuitSectionRepliesAndSettleReachable 锁定）。已核查 handler 包内
	// 无任何代码读取 currentEventID，清零不会影响结算口径。
	//
	// 【无会话容错】本分支不访问 store：RTA 类 UI（UIRTABanPickCtrl.lua:129/:142、
	// UIRTAPreBanCtrl.lua:75）在从未发过 6001 的情况下直接发 6008，
	// 也只会静默回 errorCode=9，不 panic、不误报。
	state.currentEventID = 0
	state.fightingBattleID = 0
	state.sectionQuit = true
	state.enteredSection = false
	clearMapEventAckCursor(state)
	// t52：6008 离图后内容块缓存同步失效，否则之后误发的 6004 会拿到
	// 上一关的 contentBattleID 而不是旧逻辑的坐标兜底（主线/序章零变化红线）。
	state.contentBattleID = ""
	state.contentFromConfig = false
	state.foughtBattles = nil
	if state.battleType == battleTypeArena && state.combatEngine != nil && state.sectionID != 0 && s.store != nil {
		if dmg := state.combatEngine.CollectDamageRecords(); len(dmg) > 0 {
			s.store.RecordBattleDamageRecords(state.uid, state.sectionID, dmg)
		}
	}
	s.unregisterCombatEngine(state.uid, state.combatEngine)
	state.combatEngine = nil
	state.battleEnded = false
	state.roundEndSettled = false
	state.roundEndSettledRound = 0
	state.actionSkillSettled = false
	s.clearPersistentMapCarryover(state)
	clearWorldBossRelayTeams(state)
	clearNonTurnSupportState(state)
	rspBytes, err := pb.MarshalQuitSectionRsp(&pb.QuitSectionRsp{
		ErrorCode: int32(pb.Err_Success), // 9
	})
	if err != nil {
		log.Printf("[TCP] Failed to marshal QuitSection_S2C: %v", err)
		s.sendTCPError(conn, state, 9998)
		return
	}
	writeTCPPacket(conn, state, pkt.MsgID, rspBytes)
	log.Printf("[TCP] QuitSection (6008) handled: uid=%d section=%d xy=%d", state.uid, state.sectionID, state.curXY)
}
