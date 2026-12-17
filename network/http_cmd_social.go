package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：好友 / 邮件 / 公会 / GVG / 公会Boss（9000-9017、11000-11006、17001-17042、18001、19004、20000-20007、230001-230030）
// 共 15 个 case 子句 / 76 个 CmdID。

import (
	"log"
	"server/pb"

	"google.golang.org/protobuf/proto"
)

// serveFriends 处理 CmdID 9001。
func (g *HTTPGateway) serveFriends(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandlePull(fuid)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveAddFriend 处理 CmdID 9002。
func (g *HTTPGateway) serveAddFriend(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandleApply(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveAgreeAddFriend 处理 CmdID 9004。
func (g *HTTPGateway) serveAgreeAddFriend(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandleAgree(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveDelFriend 处理 CmdID 9005。
func (g *HTTPGateway) serveDelFriend(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandleDel(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveAddBlackList 处理 CmdID 9006。
func (g *HTTPGateway) serveAddBlackList(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandleAddBlack(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveDelBlackList 处理 CmdID 9008。
func (g *HTTPGateway) serveDelBlackList(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandleDelBlack(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveRecommendFriend 处理 CmdID 9009。
func (g *HTTPGateway) serveRecommendFriend(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, _ := g.friendHandler.HandleRecommend(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack

	g.finish(call)
}

// serveSearchFriend 处理 CmdID 9010。
func (g *HTTPGateway) serveSearchFriend(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, _ := g.friendHandler.HandleSearch(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack

	g.finish(call)
}

// serveCancelAddFriend 处理 CmdID 9012。
func (g *HTTPGateway) serveCancelAddFriend(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, fpushes, _ := g.friendHandler.HandleCancelApply(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack
	call.appendFriendPushes(fpushes)

	g.finish(call)
}

// serveReportPlayer 处理 CmdID 9017。
func (g *HTTPGateway) serveReportPlayer(call *httpCall) {
	fuid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fack, _ := g.friendHandler.HandleReport(fuid, call.req.BodyBytes)
	call.mainMsgBody = fack

	g.finish(call)
}

// serveCmd9000 处理 CmdID 9000。
func (g *HTTPGateway) serveCmd9000(call *httpCall) {
	log.Printf("[HTTP] KickPlayer request rejected (fail-closed)")
	g.sendError(call.w, 9998)
	return
}

// serveMails 处理 CmdID 11000。
func (g *HTTPGateway) serveMails(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	mailsRsp, err := g.mailHandler.HandleMails(uid)
	if err != nil {
		log.Printf("[HTTP] HandleMails error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalMailsRsp(mailsRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal MailsRsp: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGroup62GuildCreate 处理 CmdID 17001, 17002, 17003, 17004, 17005, 17006, 17007, 17008, 17009, 17012, 17013, 17014, 17015, 17016, 17017, 17018, 17019, 17020, 17021, 17022, 17036, 17023, 17024, 17030, 17034, 17029, 17031, 17037, 17038, 17040, 17041, 17042, 20000, 20001, 20002, 20003, 20004, 20005, 20006, 20007, 17039, 230001, 230002, 230003, 230004, 230005, 230006, 230007, 230017, 230008, 230009, 230022, 230021, 230010, 230011, 230012, 230013, 230014, 230020, 230030, 18001, 19004。
func (g *HTTPGateway) serveGroup62GuildCreate(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// 17001/17012/17021/17022/17024/17029/20001/20004/20005/20007/230030 均可能扣费或发奖，
	// 统一在进入前捕获快照并在 trailingPushes 追加 10011 PlayerChangeInfo；
	// 所有公会域请求均捕获 GuildPlayer 快照，变更时合并下发 10011 PlayerChangeInfo.GuildPlayer，
	// 并保证客户端收到 230000(initial) -> main -> 10011 -> 17000 -> 17035 的严格顺序，
	// 同时向受影响的在线目标及同盟其他在线成员实时经 TCP 推送对应状态。
	cmd := pb.CmdEnum(call.req.MsgID)
	var needDelta bool
	switch cmd {
	case pb.Cmd_GuildCreate, pb.Cmd_GuildChange, pb.Cmd_GuildPassInviteMe, pb.Cmd_GetGuildInfo,
		pb.Cmd_GuildSign, pb.Cmd_GuildBuild, pb.Cmd_GuildSupport, pb.Cmd_GuildGetTaskReward,
		pb.Cmd_BuyChallengeCount, pb.Cmd_GuildBossTaskReward, pb.Cmd_GuildBossTaskAllRewards,
		pb.Cmd_GuildBossSettleAccounts, pb.Cmd_GuildGvgSettleAccounts:
		needDelta = true
	}
	beforeGuild := g.mGuildHandler.SnapshotGuildPlayer(uid)
	var before PlayerDelta
	if needDelta {
		before = g.snapshotPlayerDelta(uid)
		before.TrackGuild = true
		before.GuildPlayer = beforeGuild
	}
	guildRsp, guildPushes, peerUIDs, guildHandled, guildErr := g.mGuildHandler.HandleGuildWithPeers(uid, cmd, call.req.BodyBytes)
	if guildErr != nil {
		log.Printf("[HTTP] HandleGuild error: %v", guildErr)
		g.sendError(call.w, 9998)
		return
	}
	if !guildHandled {
		log.Printf("[HTTP] guild unhandled cmd %d", call.req.MsgID)
		g.sendError(call.w, 9998)
		return
	}
	preMain, postDelta := splitGuildCallerPushes(cmd, guildPushes)
	if len(preMain) > 0 {
		// UIGuildHome evaluates its GVG button state synchronously while the
		// 17031/17001/17009 response or trailing 17000 opens the panel. Seed 230000 first.
		if call.initialPushes == nil {
			call.initialPushes = &pb.PushMsg2Client{}
		}
		for _, gp := range preMain {
			call.initialPushes.PushBodys = append(call.initialPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(gp.Cmd)),
				BodyBytes: gp.Body,
			})
		}
	}
	// CRITICAL ORDERING: 10011 PlayerChangeInfo.guildPlayer MUST precede 17000 GuildPush
	// so UINoGuildCtrl.OnGuildPushCallBack -> UIGuildHomeCtrl.SetData() reads populated
	// m_guildPlayerData before opening UIGuildHome.
	if needDelta {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	} else if afterGuild := g.mGuildHandler.SnapshotGuildPlayer(uid); !beforeGuild.Equal(afterGuild) {
		if gpBytes := g.mGuildHandler.MarshalGuildPlayerChangeInfoFromSnapshot(afterGuild); len(gpBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
				BodyBytes: gpBytes,
			})
		}
	}
	for _, gp := range postDelta {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(gp.Cmd)),
			BodyBytes: gp.Body,
		})
	}
	pushGuildMutationToStorePeers(g.store, g.mGuildHandler, uid, cmd, guildRsp, beforeGuild.GuildID, peerUIDs)
	call.mainMsgBody = guildRsp

	g.finish(call)
}

// serveMailGetReward 处理 CmdID 11002。
func (g *HTTPGateway) serveMailGetReward(call *httpCall) {
	mailRewardReq, err := pb.UnmarshalMailGetRewardReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("MailGetReward", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	mailRewardRsp, err := g.mailHandler.HandleMailGetReward(uid, mailRewardReq)
	if err != nil {
		log.Printf("[HTTP] HandleMailGetReward error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalMailGetRewardRsp(mailRewardRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal MailGetReward_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveDeleteMail 处理 CmdID 11006。
func (g *HTTPGateway) serveDeleteMail(call *httpCall) {
	deleteReq, err := pb.UnmarshalDeleteMailReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("DeleteMail", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	deleteRsp, err := g.mailHandler.HandleDeleteMail(uid, deleteReq)
	if err != nil {
		log.Printf("[HTTP] HandleDeleteMail error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalDeleteMailRsp(deleteRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal DeleteMail_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}
