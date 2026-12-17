package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：玩家设置 / 背包道具 / 编队与技能预设 / 红点与经验（1002-1008、10017-10033、10110-10127 段、50015）
// 共 21 个 case 子句 / 21 个 CmdID。

import (
	"log"
	"server/combat"
	"server/config"
	"server/handler"
	"server/pb"
	"time"

	"google.golang.org/protobuf/proto"
)

// servePlayerRefresh 处理 CmdID 10111。
func (g *HTTPGateway) servePlayerRefresh(call *httpCall) {
	nowCST := config.NowCST()
	nowMidnight := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, config.CSTLocation()).Add(24 * time.Hour).Unix()
	refreshResp := &pb.PlayerRefresh_S2C{
		ErrorCode:   proto.Int32(int32(pb.Err_Success)),
		RefreshTime: proto.Int32(int32(nowMidnight)),
	}
	var err error
	call.mainMsgBody, err = proto.Marshal(refreshResp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal PlayerRefresh_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveSetOption 处理 CmdID 10019。
func (g *HTTPGateway) serveSetOption(call *httpCall) {
	optReq, err := pb.UnmarshalSetOptionReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("SetOptionReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	optRsp, err := g.playerHandler.HandleSetOptionForClient(uid, optReq, handler.SetOptionClientContext{
		Transport: "http",
	})
	if err != nil {
		log.Printf("[HTTP] HandleSetOption error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalSetOptionRsp(optRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal SetOptionRsp: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveFormationReplace 处理 CmdID 1004。
func (g *HTTPGateway) serveFormationReplace(call *httpCall) {
	frReq, err := pb.UnmarshalFormationReplaceReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("FormationReplaceReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody, err = g.playerHandler.HandleFormationReplace(uid, frReq)
	if err != nil {
		log.Printf("[HTTP] HandleFormationReplace error: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveFormationDefault 处理 CmdID 1005。
func (g *HTTPGateway) serveFormationDefault(call *httpCall) {
	formReq, err := pb.UnmarshalFormationDefaultReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("FormationDefaultReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	formRsp, err := g.playerHandler.HandleFormationDefault(uid, formReq)
	if err != nil {
		log.Printf("[HTTP] HandleFormationDefault error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalFormationDefaultRsp(formRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal FormationDefaultRsp: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveFormationName 处理 CmdID 1002。
func (g *HTTPGateway) serveFormationName(call *httpCall) {
	fnReq, err := pb.UnmarshalFormationNameReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("FormationNameReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody, err = g.playerHandler.HandleFormationName(uid, fnReq)
	if err != nil {
		log.Printf("[HTTP] HandleFormationName error: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetAgAutoSkill 处理 CmdID 1006。
func (g *HTTPGateway) serveGetAgAutoSkill(call *httpCall) {
	gaReq, err := pb.UnmarshalGetAgAutoSkillReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("GetAgAutoSkillReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody, err = g.playerHandler.HandleGetAgAutoSkill(uid, gaReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetAgAutoSkill error: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveSetAgAutoSkill 处理 CmdID 1007。
func (g *HTTPGateway) serveSetAgAutoSkill(call *httpCall) {
	asReq, err := combat.ParseSetAgAutoSkillC2S(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("SetAgAutoSkillC2S", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody, err = g.playerHandler.HandleSetAgAutoSkill(uid, asReq)
	if err != nil {
		log.Printf("[HTTP] HandleSetAgAutoSkill error: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveSetAgAutoSkillIndexName 处理 CmdID 1008。
func (g *HTTPGateway) serveSetAgAutoSkillIndexName(call *httpCall) {
	snReq, err := pb.UnmarshalSetAgAutoSkillIndexNameReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("SetAgAutoSkillIndexNameReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody, err = g.playerHandler.HandleSetAgAutoSkillIndexName(uid, snReq)
	if err != nil {
		log.Printf("[HTTP] HandleSetAgAutoSkillIndexName error: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveUseItem 处理 CmdID 10022。
func (g *HTTPGateway) serveUseItem(call *httpCall) {
	useReq, err := pb.UnmarshalUseItem(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("UseItem", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	useRsp, equips, err := g.itemHandler.HandleUseItem(uid, useReq)
	if err != nil {
		log.Printf("[HTTP] HandleUseItem error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalUseItemS2C(useRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal UseItem_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	// appendPlayerDelta 已自动捕获新增 equips 并在同一帧 10011 推送，避免 appendSyncEquips 重复推送。
	_ = equips
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveGetPlayerCache 处理 CmdID 10031。
func (g *HTTPGateway) serveGetPlayerCache(call *httpCall) {
	cacheReq, err := pb.UnmarshalGetPlayerCacheReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("GetPlayerCache", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	cacheRsp, err := g.cacheHandler.HandleGetPlayerCache(uid, cacheReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetPlayerCache error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalGetPlayerCacheRsp(cacheRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetPlayerCache_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetHandbook 处理 CmdID 10017。
func (g *HTTPGateway) serveGetHandbook(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	handbookRsp, err := g.handbookHandler.HandleGetHandbook(uid)
	if err != nil {
		log.Printf("[HTTP] HandleGetHandbook error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalGetHandbookRsp(handbookRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetHandbook_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveUnlockHandbook 处理 CmdID 10121。
func (g *HTTPGateway) serveUnlockHandbook(call *httpCall) {
	unlockReq, err := pb.UnmarshalUnlockHandbookReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("UnlockHandbook", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	unlockRsp, _, err := g.handbookHandler.HandleUnlockHandbook(uid, unlockReq)
	if err != nil {
		log.Printf("[HTTP] HandleUnlockHandbook error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = pb.MarshalUnlockHandbookRsp(unlockRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal UnlockHandbook_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetPower 处理 CmdID 10026。
func (g *HTTPGateway) serveGetPower(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleBuyPower(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveItemUp 处理 CmdID 10033。
func (g *HTTPGateway) serveItemUp(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleSynthItem(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveItemExchange 处理 CmdID 10127。
func (g *HTTPGateway) serveItemExchange(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleExchangeItem(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveItemOptionalUse 处理 CmdID 10119。
func (g *HTTPGateway) serveItemOptionalUse(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleUseOptionalItem(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveExperienceTaskGetReward 处理 CmdID 10030。
func (g *HTTPGateway) serveExperienceTaskGetReward(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, puid)
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleClaimExpTask(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveExperienceGetReward 处理 CmdID 10029。
func (g *HTTPGateway) serveExperienceGetReward(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, puid)
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleClaimExpScore(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveRedPoint 处理 CmdID 10110。
func (g *HTTPGateway) serveRedPoint(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleRedPoint(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveGetCdkReward 处理 CmdID 10124。
func (g *HTTPGateway) serveGetCdkReward(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleCDK(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveRefresh 处理 CmdID 50015。
func (g *HTTPGateway) serveRefresh(call *httpCall) {
	reqType, respBytes := g.chatHandler.DecodeRefresh(call.req.BodyBytes)
	call.mainMsgBody = g.chatHandler.EncodeRefreshS2C(reqType, respBytes)

	g.finish(call)
}
