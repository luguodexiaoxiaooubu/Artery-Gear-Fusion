package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：活动 / 签到 / 通行证 / 拼图 / 任务 / 累计充值 / 炼金 / 猫球难题（12000-12028 段、8002-8015、15000-15004、210001-210006、240002-240004、250002-250003、260001-260004、270001-270004、290002、310001-310008、320000-320007）
// 共 50 个 case 子句 / 55 个 CmdID。

import (
	"encoding/binary"
	"log"
	"server/config"
	"server/handler"
	"server/pb"

	"google.golang.org/protobuf/proto"
)

// serveGetCatEquipAG 处理 CmdID 320000。
func (g *HTTPGateway) serveGetCatEquipAG(call *httpCall) {
	gceReq := &pb.GetCatEquipAG{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gceReq); err != nil {
			call.logBodyDecodeFail("GetCatEquipAG", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	resp, err := g.catBallHandler.HandleGetCatEquipAG(uid, gceReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetCatEquipAG error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		call.mainMsgBody, err = proto.Marshal(resp)
	} else {
		// GetCatEquipAG_S2C declares required agInfo, which failure replies intentionally omit
		// and client DataManager.OnGetCatEquipAGCallback never reads when errorCode != Success.
		call.mainMsgBody, err = (proto.MarshalOptions{AllowPartial: true}).Marshal(resp)
	}
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetCatEquipAG_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveSaveCatBallEquipAG 处理 CmdID 320001。
func (g *HTTPGateway) serveSaveCatBallEquipAG(call *httpCall) {
	gcsReq := &pb.SaveCatBallEquipAG{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gcsReq); err != nil {
			call.logBodyDecodeFail("SaveCatBallEquipAG", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	resp, err := g.catBallHandler.HandleSaveCatBallEquipAG(uid, gcsReq)
	if err != nil {
		log.Printf("[HTTP] HandleSaveCatBallEquipAG error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		call.mainMsgBody, err = proto.Marshal(resp)
	} else {
		// SaveCatBallEquipAG_S2C declares required agInfo, which failure replies intentionally omit
		// and client DataManager.OnSaveCatBallEquipAGCallback never reads when errorCode != Success.
		call.mainMsgBody, err = (proto.MarshalOptions{AllowPartial: true}).Marshal(resp)
	}
	if err != nil {
		log.Printf("[HTTP] Failed to marshal SaveCatBallEquipAG_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) && resp.GetAgInfo() != nil {
		// 客户端 UICatBallProblem_FormationCtrl.OnSaveCatBallEquipAGCallback（原版及现网 CDN v106067
		// :1038-1043）在 UpdateAgData + OnCloseSolution 后遗漏 RefreshLeftTeam()，导致左侧编队卡片的
		// 套装图标与三条主属性在保存后不实时刷新；全客户端唯一监听 320000 的 UI 回调是
		// UICatBallProblem_FormationCtrl.OnGetCatEquipAGCallback（:1030-1036：OnUpdateAgShow +
		// RefreshLeftTeam），且 DataManager.OnGetCatEquipAGCallback 调 RefreshCatBallEquipAG(msg, false)
		// 不会覆盖 320001 已写入的新 equipId。成功时尾推同源 320000，按「主包 320001 → 子包 320000」
		// 顺序驱动左侧编队实时刷新，且无需修改 CDN。
		refreshMsg := &pb.GetCatEquipAG_S2C{
			EquipId:   resp.EquipId,
			ErrorCode: resp.ErrorCode,
			AgInfo:    resp.AgInfo,
		}
		if refreshBytes, merr := proto.Marshal(refreshMsg); merr == nil {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.Cmd_GetCatEquipAG)),
				BodyBytes: refreshBytes,
			})
		} else {
			log.Printf("[HTTP] Failed to marshal trailing GetCatEquipAG_S2C uid=%d: %v", uid, merr)
		}
	}

	g.finish(call)
}

// serveExtraBuy 处理 CmdID 320002。
func (g *HTTPGateway) serveExtraBuy(call *httpCall) {
	gebReq := &pb.ExtraBuy{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gebReq); err != nil {
			call.logBodyDecodeFail("ExtraBuy", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// 额外次数消耗钻石（CatballproblemgroupData.itemCostId），成功后必须
	// 把货币变化同步给客户端，否则界面余额与实际存档脱节。
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.catBallHandler.HandleExtraBuy(uid, gebReq)
	if err != nil {
		log.Printf("[HTTP] HandleExtraBuy error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		g.appendPvePush(call.trailingPushes, uid)
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ExtraBuy_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetCurProblem 处理 CmdID 320003。
func (g *HTTPGateway) serveGetCurProblem(call *httpCall) {
	gcpReq := &pb.GetCurProblem{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gcpReq); err != nil {
			call.logBodyDecodeFail("GetCurProblem", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	resp, err := g.catBallHandler.HandleGetCurProblem(uid, gcpReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetCurProblem error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetCurProblem_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveCatBallChoiceSection 处理 CmdID 320004。
func (g *HTTPGateway) serveCatBallChoiceSection(call *httpCall) {
	// 客户端已注册 320004 -> OnCatBallChoiceSectionCallBack
	// （work/device_lua_all/DataManager.lua:688,7263-7283；
	// client_dump/lua/Data/DataManager.lua:687,7102-7122），直接按
	// ChoiceSection_S2C 解析主回包并触发 SetBattleServer + BuildAndLoad。
	// 不得再尾推 2002 ChoiceSection_S2C，否则客户端会双次触发 SetBattleServer + BuildAndLoad。
	gccReq := &pb.CatBallChoiceSection{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gccReq); err != nil {
			call.logBodyDecodeFail("CatBallChoiceSection", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	battleID, sectionID, err := g.store.CatBallStart(uid, gccReq.GetGroupId(), gccReq.GetProblemId(), gccReq.GetLevelId(), gccReq.GetAgList())
	if err != nil {
		log.Printf("[HTTP] CatBallStart error: %v", err)
		errResp := &pb.ChoiceSection_S2C{
			ErrorCode: proto.Int32(handler.CatBallErrorCode(err)),
		}
		errBytes, mErr := proto.Marshal(errResp)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal CatBall ChoiceSection error_S2C: %v", mErr)
			g.sendError(call.w, 9998)
			return
		}
		call.mainMsgBody = errBytes
		g.finish(call)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)
	// BattleType 固定 19（EnumBattle.Catball），6001 会把它写进
	// info.type，客户端 MapDataControl.MapType() 据此把结算改投 320005
	// （client_dump/lua/Common/Utility.lua:14745-14781）。
	// squadID 固定 0：猫球难题不绑定普通编队（对齐 6001 BattleSquad.Id=0）。
	catBallHost, catBallPort := config.PublicBattleEndpointForHost(call.rHost)
	g.store.CreateBattleSession(uid, sectionID, int32(0), battleTypeCatball, catBallHost, catBallPort)
	g.store.ClearMOHSessionForNonMOHEntry(uid, "320004_catball")
	choiceResp := &pb.ChoiceSection_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
		Host:      proto.String(catBallHost),
		Port:      proto.Int32(catBallPort),
		SectionId: proto.Int32(sectionID),
	}
	choiceBytes, mErr := proto.Marshal(choiceResp)
	if mErr != nil {
		log.Printf("[HTTP] Failed to marshal CatBall ChoiceSection_S2C: %v", mErr)
		g.sendError(call.w, 9998)
		return
	}
	log.Printf("[HTTP] 320004 catball enter: uid=%d problem=%d level=%d battleId=%d section=%d", uid, gccReq.GetProblemId(), gccReq.GetLevelId(), battleID, sectionID)
	// 设备生效版 work/device_lua_all/DataManager.lua:688,7263-7283
	// （client_dump/lua/Data/DataManager.lua:687,7102-7122）已注册 320004
	// OnCatBallChoiceSectionCallBack 并按 ChoiceSection_S2C 解析主回包；
	// 仅通过主回包携带 choiceBytes，不再尾推重复的 2002。
	call.mainMsgBody = choiceBytes

	g.finish(call)
}

// serveCatBallSettleAccounts 处理 CmdID 320005。
func (g *HTTPGateway) serveCatBallSettleAccounts(call *httpCall) {
	cbsReq := &pb.CatBallSettleAccounts{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, cbsReq); err != nil {
			call.logBodyDecodeFail("CatBallSettleAccounts", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.catBallHandler.HandleSettleAccounts(uid, cbsReq)
	if err != nil {
		log.Printf("[HTTP] HandleSettleAccounts(catball) error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		g.appendPvePush(call.trailingPushes, uid)
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal CatBallSettleAccounts_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetWinCountReward 处理 CmdID 320006。
func (g *HTTPGateway) serveGetWinCountReward(call *httpCall) {
	gwcReq := &pb.GetWinCountReward{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gwcReq); err != nil {
			call.logBodyDecodeFail("GetWinCountReward", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.catBallHandler.HandleGetWinCountReward(uid, gwcReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetWinCountReward error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		// 不得在此追加 2006 Pve_S2C_Push：
		// work/device_lua_all/UICatBallProblemCtrl.lua:627-652 在 GetWinCountRewardCallBack 中
		// 会对本地 catballgroup.winCount 减去 winSessionDemand；若同包尾推已扣减后的 2006 覆盖缓存，
		// 会导致满 15 算出 -15（isCanGet 光效不灭）或满 30 被二次扣成 0/15。
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetWinCountReward_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveCatBallSkipCouponSettle 处理 CmdID 320007。
func (g *HTTPGateway) serveCatBallSkipCouponSettle(call *httpCall) {
	gskReq := &pb.CatBallSkipCouponSettle{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, gskReq); err != nil {
			call.logBodyDecodeFail("CatBallSkipCouponSettle", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.catBallHandler.HandleSkipCouponSettle(uid, gskReq)
	if err != nil {
		log.Printf("[HTTP] HandleSkipCouponSettle error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		g.appendPvePush(call.trailingPushes, uid)
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal CatBallSkipCouponSettle_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveSign 处理 CmdID 12000。
func (g *HTTPGateway) serveSign(call *httpCall) {
	signReq, err := pb.UnmarshalSignReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("Sign", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	signRsp, _ := g.signHandler.HandleSign(uid, signReq)
	call.mainMsgBody, err = pb.MarshalSignRsp(signRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal Sign_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveGetActivity 处理 CmdID 12003。
func (g *HTTPGateway) serveGetActivity(call *httpCall) {
	actReq, err := pb.UnmarshalGetActivityReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("GetActivity", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	actRsp := g.activityHandler.HandleGetActivity(uid, actReq)
	call.mainMsgBody, err = pb.MarshalGetActivityRsp(actRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetActivity_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	// 莱莎炼金（miniGameType=4）不走 12003 ActivityGroup 字段而依赖 12020 AlchemyPush；
	// 进活动 12003 同步尾推一次，确保运行期热开活动 36 时玩家无需重登即可初始化 RyzaDataManager。
	if actRsp != nil && actRsp.ErrorCode == int32(pb.Err_Success) && g.m12Handler != nil {
		if ev, ok := config.GetConfigManager().GetActivityEvent(actReq.ID); ok && ev != nil && ev.MiniGameType == 4 {
			if alchBytes := g.m12Handler.BuildAlchemyPush(uid, 1); len(alchBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_AlchemyPush)),
					BodyBytes: alchBytes,
				})
			}
		}
	}

	g.finish(call)
}

// serveGetActivityList 处理 CmdID 12018。
func (g *HTTPGateway) serveGetActivityList(call *httpCall) {
	listReq, err := pb.UnmarshalGetActivityListReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("GetActivityList", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	listRsp := g.activityHandler.HandleGetActivityList(uid, listReq)
	call.mainMsgBody, err = pb.MarshalGetActivityListRsp(listRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetActivityList_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetActivityTaskReward 处理 CmdID 12005。
func (g *HTTPGateway) serveGetActivityTaskReward(call *httpCall) {
	atrReq, err := pb.UnmarshalGetActivityTaskRewardReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("GetActivityTaskReward", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	atrRsp, _ := g.activityHandler.HandleGetActivityTaskReward(uid, atrReq)
	call.mainMsgBody, err = pb.MarshalGetActivityTaskRewardRsp(atrRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetActivityTaskReward_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCheckActivityReplay 处理 CmdID 12028。
func (g *HTTPGateway) serveCheckActivityReplay(call *httpCall) {
	// 空消息：客户端 RequestCenter.SendMsg_CheckActivityReplay()（RequestCenter.lua:2674-2676）
	// 构造 Activity_pb.CheckActivityReplay() 后写入空 body 发来。
	// 回包 CheckActivityReplay_S2C{errorCode, can, redPointIds, completeIds}，
	// 客户端 UICopyMainCtrl.CheckActivityReplay(msg)（:152-164）只在
	// errorCode == Success(9) 时接手，且 can == true 才切到常驻活动页签并 Refresh。
	crReq, err := pb.UnmarshalCheckActivityReplayReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("CheckActivityReplay", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	crRsp := g.activityHandler.HandleCheckActivityReplay(uid, crReq)
	call.mainMsgBody, err = pb.MarshalCheckActivityReplayRsp(crRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal CheckActivityReplay_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGroup6GetNineTaskList 处理 CmdID 8007, 8008, 8009, 8011, 8014, 8015。
func (g *HTTPGateway) serveGroup6GetNineTaskList(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	h08Reply, h08Handled := g.m08Handler.Handle(uid, pb.CmdEnum(call.req.MsgID), call.req.BodyBytes)
	if !h08Handled {
		log.Printf("[HTTP] M08 unhandled cmd %d", call.req.MsgID)
		g.sendError(call.w, 9998)
		return
	}
	for _, ps := range h08Reply.Pushes {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(ps.CmdID),
			BodyBytes: ps.Body,
		})
	}
	call.mainMsgBody = h08Reply.Rsp
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveGetTaskReward 处理 CmdID 8002。
func (g *HTTPGateway) serveGetTaskReward(call *httpCall) {
	taskRewardReq, err := pb.UnmarshalTaskRewardRequest(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("GetTaskReward", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	// 【t13】handler 直接返回手写字节（客户端 TASKINFO 线格式），
	// 不再经过生成物 pb.GetTaskReward_S2C（其 Task 字段是旧版结构）。
	// 失败分支回传真实 ErrorCode（对齐 TCP handleGetTaskReward 与客户端 DataManager.OnGetTaskRewardCallBack L1317-1319），
	// 不再笼统覆盖为 9998。
	taskBody, code := g.taskHandler.HandleGetTaskReward(uid, taskRewardReq)
	if code != int32(pb.Err_Success) || len(taskBody) == 0 {
		log.Printf("[HTTP] HandleGetTaskReward failed code=%d", code)
		if code == 0 || code == int32(pb.Err_Success) {
			code = 9998
		}
		call.mainMsgBody = binary.AppendUvarint([]byte{0x08}, uint64(uint32(code)))
		g.finish(call)
		return
	}
	call.mainMsgBody = taskBody
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveRawSyncCall wraps HTTP RPCs whose handler takes (uid, rawBody) and returns (rawRsp, sync).
func (g *HTTPGateway) serveRawSyncCall(call *httpCall, withDelta bool, fn func(uid int32, body []byte) ([]byte, *handler.HandlerSync)) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	var before PlayerDelta
	if withDelta {
		g.armFunctionOpenSnapshot(call, uid)
		before = g.snapshotPlayerDelta(uid)
	}
	rsp, _ := fn(uid, call.req.BodyBytes)
	call.mainMsgBody = rsp
	if withDelta {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	g.finish(call)
}

// serveNowEventPass 处理 CmdID 15000。
func (g *HTTPGateway) serveNowEventPass(call *httpCall) {
	g.serveRawSyncCall(call, false, g.passHandler.HandleNowEventPass)
}

// serveBuyPass 处理 CmdID 15001。
func (g *HTTPGateway) serveBuyPass(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleBuyPass)
}

// serveReceiveLevelReward 处理 CmdID 15002。
func (g *HTTPGateway) serveReceiveLevelReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleReceiveLevelReward)
}

// serveBuyLevel 处理 CmdID 15003。
func (g *HTTPGateway) serveBuyLevel(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleBuyLevel)
}

// serveBatchReceive 处理 CmdID 15004。
func (g *HTTPGateway) serveBatchReceive(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleBatchReceive)
}

// serveGetNowEventPass 处理 CmdID 310001。
func (g *HTTPGateway) serveGetNowEventPass(call *httpCall) {
	g.serveRawSyncCall(call, false, g.passHandler.HandleGetNowEventPass)
}

// serveNewReceiveLevelReward 处理 CmdID 310002。
func (g *HTTPGateway) serveNewReceiveLevelReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleNewReceiveLevelReward)
}

// serveNewBatchReceive 处理 CmdID 310003。
func (g *HTTPGateway) serveNewBatchReceive(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleNewBatchReceive)
}

// serveBuyPassNew 处理 CmdID 310004。
func (g *HTTPGateway) serveBuyPassNew(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleBuyPassNew)
}

// serveBuyLevelNew 处理 CmdID 310005。
func (g *HTTPGateway) serveBuyLevelNew(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleBuyLevelNew)
}

// serveGetLevelListRewards 处理 CmdID 310006。
func (g *HTTPGateway) serveGetLevelListRewards(call *httpCall) {
	g.serveRawSyncCall(call, true, g.passHandler.HandleGetLevelListRewards)
}

// serveGetPassNewGroupConfig 处理 CmdID 310007。
func (g *HTTPGateway) serveGetPassNewGroupConfig(call *httpCall) {
	g.serveRawSyncCall(call, false, g.passHandler.HandleGetPassNewGroupConfig)
}

// serveGeTPassTaskReward 处理 CmdID 310008。
func (g *HTTPGateway) serveGeTPassTaskReward(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	t14Rsp, _ := g.passHandler.HandleGetBattlePassTaskReward(uid, call.req.BodyBytes)
	call.mainMsgBody = t14Rsp
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	// 310009 BattlePassTaskPush：与 TCP 侧一致，仅在至少一条任务领取成功时下发。
	if g.passHandler != nil && passTaskRewardSucceeded(t14Rsp) {
		if tb := g.passHandler.BuildBattlePassTaskPush(uid); len(tb) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_BattlePassTaskPush)),
				BodyBytes: tb,
			})
		}
	}

	g.finish(call)
}

// serveFinishJigsaw 处理 CmdID 210001。
func (g *HTTPGateway) serveFinishJigsaw(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleFinishJigsaw)
}

// serveFinishBigJigsaw 处理 CmdID 210004。
func (g *HTTPGateway) serveFinishBigJigsaw(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleFinishBigJigsaw)
}

// serveJigsawRedPoint 处理 CmdID 210003。
func (g *HTTPGateway) serveJigsawRedPoint(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleJigsawRedPoint)
}

// serveFinishLevelGameSection 处理 CmdID 210005。
func (g *HTTPGateway) serveFinishLevelGameSection(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleFinishLevelGameSection)
}

// serveReasoning 处理 CmdID 210006。
func (g *HTTPGateway) serveReasoning(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleReasoning)
}

// serveCumRechargeReward 处理 CmdID 240002。
func (g *HTTPGateway) serveCumRechargeReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleGetCumReward)
}

// serveCumConsumeReward 处理 CmdID 240004。
func (g *HTTPGateway) serveCumConsumeReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleGetCumConsumeReward)
}

// serveGetReturnReward 处理 CmdID 250002。
func (g *HTTPGateway) serveGetReturnReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleGetReturnReward)
}

// serveGetReturnSignReward 处理 CmdID 250003。
func (g *HTTPGateway) serveGetReturnSignReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleGetReturnSignReward)
}

// serveGlobalBossMain 处理 CmdID 260001。
func (g *HTTPGateway) serveGlobalBossMain(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleGlobalBossMain)
}

// serveGlobalBossRankList 处理 CmdID 260002。
func (g *HTTPGateway) serveGlobalBossRankList(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleGlobalBossRankList)
}

// serveGlobalBossSettleAccounts 处理 CmdID 260003。
func (g *HTTPGateway) serveGlobalBossSettleAccounts(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleGlobalBossSettleAccounts)
}

// serveGetGlobalBossStepReward 处理 CmdID 260004。
func (g *HTTPGateway) serveGetGlobalBossStepReward(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleGetGlobalBossStepReward)
}

// serveCharacterTaskMain 处理 CmdID 270001。
func (g *HTTPGateway) serveCharacterTaskMain(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleCharacterTaskMain)
}

// serveActivateCharacterGroup 处理 CmdID 270002。
func (g *HTTPGateway) serveActivateCharacterGroup(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleActivateCharacterGroup)
}

// serveGetCharacterTaskReward 处理 CmdID 270003。
func (g *HTTPGateway) serveGetCharacterTaskReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleGetCharacterTaskReward)
}

// serveGetCharacterGroupReward 处理 CmdID 270004。
func (g *HTTPGateway) serveGetCharacterGroupReward(call *httpCall) {
	g.serveRawSyncCall(call, false, g.activityExtHandler.HandleGetCharacterGroupReward)
}

// serveGetTreeNodeReward 处理 CmdID 290002。
func (g *HTTPGateway) serveGetTreeNodeReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.activityExtHandler.HandleGetTreeNodeReward)
}

// serveAlchemyExplore 处理 CmdID 12021。
func (g *HTTPGateway) serveAlchemyExplore(call *httpCall) {
	g.serveRawSyncCall(call, false, g.m12Handler.HandleAlchemyExplore)
}

// serveAlchemyExploreCancel 处理 CmdID 12022。
func (g *HTTPGateway) serveAlchemyExploreCancel(call *httpCall) {
	g.serveRawSyncCall(call, false, g.m12Handler.HandleAlchemyExploreCancel)
}

// serveAlchemyExploreFinish 处理 CmdID 12023。
func (g *HTTPGateway) serveAlchemyExploreFinish(call *httpCall) {
	g.serveRawSyncCall(call, true, g.m12Handler.HandleAlchemyExploreFinish)
}

// serveAlchemyTaskFinish 处理 CmdID 12024。
func (g *HTTPGateway) serveAlchemyTaskFinish(call *httpCall) {
	g.serveRawSyncCall(call, true, g.m12Handler.HandleAlchemyTaskFinish)
}

// serveGetPointRankReward 处理 CmdID 12025。
func (g *HTTPGateway) serveGetPointRankReward(call *httpCall) {
	g.serveRawSyncCall(call, true, g.m12Handler.HandleGetPointRankReward)
}

// 猫球（catball）难题战斗服地址现已统一收口至 config.PublicBattleEndpoint()。
