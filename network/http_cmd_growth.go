package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：战姬养成 / 装备强化与洗练 / 猫球 / 好感科技树（4001-4066 全段）
// 共 46 个 case 子句 / 52 个 CmdID。

import (
	"log"
	"server/game"
	"server/handler"
	"server/pb"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

// serveCmd4001 处理 CmdID 4001。
func (g *HTTPGateway) serveCmd4001(call *httpCall) {
	// 与 network/tcp_server.go 的 4001 分支同源：同一手写 codec + 同一 handler。
	agReq, err := pb.UnmarshalArmorGirlUpLevelReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlUpLevel", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	agRsp := g.armorGirlHandler.HandleArmorGirlUpLevel(uid, agReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlUpLevelRsp(agRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlUpLevel_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4013 处理 CmdID 4013。
func (g *HTTPGateway) serveCmd4013(call *httpCall) {
	awakeReq, err := pb.UnmarshalArmorGirlAwakeReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlAwake", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// t240：4013 现在会扣觉醒材料/金币，必须随 10011 增量下发（否则背包与面板不同步）。
	before := g.snapshotPlayerDelta(uid)
	awakeRsp := g.armorGirlHandler.HandleArmorGirlAwake(uid, awakeReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlAwakeRsp(awakeRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlAwake_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4015 处理 CmdID 4015。
func (g *HTTPGateway) serveCmd4015(call *httpCall) {
	rankReq, err := pb.UnmarshalArmorGirlRankReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlRank", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rankRsp := g.armorGirlHandler.HandleArmorGirlRank(uid, rankReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlRankRsp(rankRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlRank_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4004 处理 CmdID 4004。
func (g *HTTPGateway) serveCmd4004(call *httpCall) {
	skillReq, err := pb.UnmarshalArmorGirlUpSkillReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlUpSkill", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	skillRsp := g.armorGirlHandler.HandleArmorGirlUpSkill(uid, skillReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlUpSkillRsp(skillRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlUpSkill_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4005 处理 CmdID 4005。
func (g *HTTPGateway) serveCmd4005(call *httpCall) {
	wearReq, err := pb.UnmarshalArmorGirlWearAndTearEquipReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlWearAndTearEquip", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	wearRsp := g.armorGirlHandler.HandleArmorGirlWearAndTearEquip(uid, wearReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlWearAndTearEquipRsp(wearRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlWearAndTearEquip_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4036 处理 CmdID 4036。
func (g *HTTPGateway) serveCmd4036(call *httpCall) {
	starReq, err := pb.UnmarshalArmorGirlUpStarBatchReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlUpStarBatch", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	starRsp := g.armorGirlHandler.HandleArmorGirlUpStarBatch(uid, starReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlUpStarBatchRsp(starRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlUpStarBatch_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4002 处理 CmdID 4002（旧单体升星，与 4036 同规则单条包装）。
// 复用 ArmorGirlHandler.HandleArmorGirlUpStar（内部委托 Batch 权威逻辑），金币增量走统一 10011。
func (g *HTTPGateway) serveCmd4002(call *httpCall) {
	upReq, err := pb.UnmarshalArmorGirlUpStarReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlUpStar", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	upRsp := g.armorGirlHandler.HandleArmorGirlUpStar(uid, upReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlUpStarRsp(upRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlUpStar_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveCmd4006 处理 CmdID 4006。
func (g *HTTPGateway) serveCmd4006(call *httpCall) {
	// 与 network/tcp_server.go:626 同源：同一手写 codec + 同一 handler。
	eqReq, err := pb.UnmarshalEquipIntensifyReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlEquipIntensify", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// 4006 会扣金币 + 扣强化石（强化石是道具，走 items），而 EquipIntensifyRsp
	// 没有 items 字段 —— 不补 10011 的话客户端背包里的晶片数量不会减少，
	// 下次再点还会把已扣光的石头当成可用。失败路径 delta 为空，不会误推。
	before := g.snapshotPlayerDelta(uid)
	eqRsp := g.equipHandler.HandleEquipIntensify(uid, eqReq)
	call.mainMsgBody, err = pb.MarshalEquipIntensifyRsp(eqRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlEquipIntensify_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveArmorGirlEquipLock 处理 CmdID 4011。
func (g *HTTPGateway) serveArmorGirlEquipLock(call *httpCall) {
	lockReq, err := pb.UnmarshalEquipLockReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlEquipLock", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	lockRsp := g.equipExtHandler.HandleEquipLock(uid, lockReq)
	call.mainMsgBody, err = pb.MarshalEquipLockRsp(lockRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlEquipLock_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveArmorGirlEquipSale 处理 CmdID 4010。
func (g *HTTPGateway) serveArmorGirlEquipSale(call *httpCall) {
	saleReq, err := pb.UnmarshalEquipSaleReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlEquipSale", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	saleRsp, _ := g.equipExtHandler.HandleEquipSale(uid, saleReq)
	call.mainMsgBody, err = pb.MarshalEquipSaleRsp(saleRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlEquipSale_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveItemResolve 处理 CmdID 4054。
func (g *HTTPGateway) serveItemResolve(call *httpCall) {
	resolveInfos, err := pb.UnmarshalItemResolveReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ItemResolve", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	resolveRsp, _ := g.itemSellHandler.HandleItemResolve(uid, resolveInfos)
	call.mainMsgBody, err = pb.MarshalItemResolveRsp(resolveRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ItemResolve_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resolveRsp != nil && resolveRsp.ErrorCode == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}

	g.finish(call)
}

// serveArmorGirlEquipRecast 处理 CmdID 4009。
func (g *HTTPGateway) serveArmorGirlEquipRecast(call *httpCall) {
	recastReq, err := pb.UnmarshalEquipRecastReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlEquipRecast", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	recastRsp, _ := g.equipExtHandler.HandleEquipRecast(uid, recastReq)
	call.mainMsgBody, err = pb.MarshalEquipRecastRsp(recastRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlEquipRecast_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveArmorGirlEquipMake 处理 CmdID 4014。
func (g *HTTPGateway) serveArmorGirlEquipMake(call *httpCall) {
	makeReq, err := handler.UnmarshalArmorGirlEquipMakeReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlEquipMake", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	makeRsp, _ := g.equipExtHandler.HandleArmorGirlEquipMake(uid, makeReq)
	call.mainMsgBody, err = handler.MarshalArmorGirlEquipMakeRsp(makeRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlEquipMake_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveEquipCompose 处理 CmdID 4023。
func (g *HTTPGateway) serveEquipCompose(call *httpCall) {
	composeReq, err := pb.UnmarshalEquipComposeReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("EquipCompose", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	composeRsp, composeSync := g.equipExtHandler.HandleEquipComposeWithSync(uid, composeReq)
	if composeRsp != nil && composeRsp.ErrorCode != int32(pb.Err_Success) {
		log.Printf("[HTTP] EquipCompose(4023) rejected uid=%d master=%d slave=%d type=%d inherit=%v errCode=%d",
			uid, composeReq.Master, composeReq.Slave, composeReq.Type, composeReq.Inherit, composeRsp.ErrorCode)
	}
	call.mainMsgBody, err = pb.MarshalEquipComposeRsp(composeRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal EquipCompose_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)
	g.appendSyncEquips(call.trailingPushes, composeSync, "4023")

	g.finish(call)
}

// serveAddEquipPreinstall 处理 CmdID 4040。
func (g *HTTPGateway) serveAddEquipPreinstall(call *httpCall) {
	addPreReq, err := pb.UnmarshalAddEquipPreinstallReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("AddEquipPreinstall", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	addPreRsp := g.equipExtHandler.HandleAddEquipPreinstall(uid, addPreReq)
	call.mainMsgBody, err = pb.MarshalAddEquipPreinstallRsp(addPreRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal AddEquipPreinstall_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveRemoveEquipPreinstall 处理 CmdID 4041。
func (g *HTTPGateway) serveRemoveEquipPreinstall(call *httpCall) {
	rmPreReq, err := pb.UnmarshalRemoveEquipPreinstallReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("RemoveEquipPreinstall", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rmPreRsp := g.equipExtHandler.HandleRemoveEquipPreinstall(uid, rmPreReq)
	call.mainMsgBody, err = pb.MarshalRemoveEquipPreinstallRsp(rmPreRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal RemoveEquipPreinstall_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveEquipRemould 处理 CmdID 4047。
func (g *HTTPGateway) serveEquipRemould(call *httpCall) {
	remouldReq, err := pb.UnmarshalEquipRemouldReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("EquipRemould", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	remouldRsp, _ := g.equipExtHandler.HandleEquipRemould(uid, remouldReq)
	call.mainMsgBody, err = pb.MarshalEquipRemouldRsp(remouldRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal EquipRemould_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveEquipRemouldChoice 处理 CmdID 4049。
func (g *HTTPGateway) serveEquipRemouldChoice(call *httpCall) {
	choiceReq, err := pb.UnmarshalEquipRemouldChoiceReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("EquipRemouldChoice", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	choiceRsp, _ := g.equipExtHandler.HandleEquipRemouldChoice(uid, choiceReq)
	call.mainMsgBody, err = pb.MarshalEquipRemouldChoiceRsp(choiceRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal EquipRemouldChoice_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveEquipRemouldFullEnergy 处理 CmdID 4050。
func (g *HTTPGateway) serveEquipRemouldFullEnergy(call *httpCall) {
	fullEnergyReq, err := pb.UnmarshalEquipRemouldFullEnergyReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("EquipRemouldFullEnergy", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	fullEnergyRsp, _ := g.equipExtHandler.HandleEquipRemouldFullEnergy(uid, fullEnergyReq)
	call.mainMsgBody, err = pb.MarshalEquipRemouldFullEnergyRsp(fullEnergyRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal EquipRemouldFullEnergy_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveEquipBackpackExpansion 处理 CmdID 4008。
func (g *HTTPGateway) serveEquipBackpackExpansion(call *httpCall) {
	expandReq, err := pb.UnmarshalEquipBackpackExpansionReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("EquipBackpackExpansion", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	expandRsp, _ := g.equipExtHandler.HandleEquipBackpackExpansion(uid, expandReq)
	call.mainMsgBody, err = pb.MarshalEquipBackpackExpansionRsp(expandRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal EquipBackpackExpansion_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveAddArmorGirlHeart 处理 CmdID 4032。
func (g *HTTPGateway) serveAddArmorGirlHeart(call *httpCall) {
	reqMsg, err := handler.DecodeAddArmorGirlHeartReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("AddArmorGirlHeartReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rspBytes, pushBytes, err := g.favorHandler.HandleAddArmorGirlHeart(uid, reqMsg)
	if err != nil {
		log.Printf("[HTTP] HandleAddArmorGirlHeart error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	if len(pushBytes) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush)), // 4017
			BodyBytes: pushBytes,
		})
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveUnlcokFavor 处理 CmdID 4063。
func (g *HTTPGateway) serveUnlcokFavor(call *httpCall) {
	reqMsg, err := handler.DecodeUnlockFavorReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("UnlockFavorReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rspBytes, err := g.favorHandler.HandleUnlockFavor(uid, reqMsg)
	if err != nil {
		log.Printf("[HTTP] HandleUnlockFavor error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveFavorRemould 处理 CmdID 4064。
func (g *HTTPGateway) serveFavorRemould(call *httpCall) {
	reqMsg, err := handler.DecodeFavorRemouldReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("FavorRemouldReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rspBytes, err := g.favorHandler.HandleFavorRemould(uid, reqMsg)
	if err != nil {
		log.Printf("[HTTP] HandleFavorRemould error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveFavorRemouldSelect 处理 CmdID 4065。
func (g *HTTPGateway) serveFavorRemouldSelect(call *httpCall) {
	reqMsg, err := handler.DecodeFavorRemouldSelectReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("FavorRemouldSelectReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rspBytes, err := g.favorHandler.HandleFavorRemouldSelect(uid, reqMsg)
	if err != nil {
		log.Printf("[HTTP] HandleFavorRemouldSelect error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveLockFavorRemould 处理 CmdID 4066。
func (g *HTTPGateway) serveLockFavorRemould(call *httpCall) {
	reqMsg, err := handler.DecodeLockFavorRemouldReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("LockFavorRemouldReq", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	rspBytes, err := g.favorHandler.HandleLockFavorRemould(uid, reqMsg)
	if err != nil {
		log.Printf("[HTTP] HandleLockFavorRemould error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes

	g.finish(call)
}

// serveArmorGirlWearAndTearCatBall 处理 CmdID 4058。
func (g *HTTPGateway) serveSuperCatDeltaCall(call *httpCall, name string, fn func(uid int32, body []byte) ([]byte, *pb.PlayerChangeInfo, error)) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rspBytes, delta, err := fn(uid, call.req.BodyBytes)
	if err != nil {
		log.Printf("[HTTP] %s error: %v", name, err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	if delta != nil {
		if deltaBytes, merr := pb.MarshalPlayerChangeInfo(delta); merr == nil && len(deltaBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
				BodyBytes: deltaBytes,
			})
		}
	} else {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	g.finish(call)
}

func appendSyncSuperCatBalls(pushes *pb.PushMsg2Client, sync *handler.HandlerSync, tag string) {
	if pushes == nil || sync == nil || len(sync.SuperCatBalls) == 0 {
		return
	}
	payload, err := pb.MarshalPlayerChangeInfo(&pb.PlayerChangeInfo{
		SuperCatBalls: game.SuperCatBallsToWire(sync.SuperCatBalls),
	})
	if err != nil || len(payload) == 0 {
		log.Printf("[HTTP] skip 10011 superCatBalls push (%s): %v", tag, err)
		return
	}
	pushes.PushBodys = append(pushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo)),
		BodyBytes: payload,
	})
}

func (g *HTTPGateway) serveArmorGirlWearAndTearCatBall(call *httpCall) {
	g.serveSuperCatDeltaCall(call, "HandleWearAndTear", g.superCatHandler.HandleWearAndTear)
}

// serveSuperCatBallUpLevel 处理 CmdID 4056。
func (g *HTTPGateway) serveSuperCatBallUpLevel(call *httpCall) {
	g.serveSuperCatDeltaCall(call, "HandleUpLevel", g.superCatHandler.HandleUpLevel)
}

// serveSuperCatBallUpStar 处理 CmdID 4057。
func (g *HTTPGateway) serveSuperCatBallUpStar(call *httpCall) {
	g.serveSuperCatDeltaCall(call, "HandleUpStar", g.superCatHandler.HandleUpStar)
}

// serveGroup7ArmorGirlCommentGet 处理 CmdID 4018, 4019, 4020, 4021, 4022, 4052, 4053。
func (g *HTTPGateway) serveGroup7ArmorGirlCommentGet(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	h04Reply, h04Handled := g.m04Handler.Handle(uid, pb.CmdEnum(call.req.MsgID), call.req.BodyBytes)
	if !h04Handled {
		log.Printf("[HTTP] M04 unhandled cmd %d", call.req.MsgID)
		g.sendError(call.w, 9998)
		return
	}
	for _, ps := range h04Reply.Pushes {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(ps.CmdID),
			BodyBytes: ps.Body,
		})
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)
	g.appendSyncEquips(call.trailingPushes, h04Reply.Sync, "4052/4053")
	call.mainMsgBody = h04Reply.Rsp

	g.finish(call)
}

// serveArmorGirlLockOrUnlock 处理 CmdID 4003。
func (g *HTTPGateway) serveArmorGirlLockOrUnlock(call *httpCall) {
	lockReq, err := pb.UnmarshalArmorGirlLockOrUnlockReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlLockOrUnlock", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	lockRsp := g.armorGirlHandler.HandleArmorGirlLockOrUnlock(uid, lockReq)
	call.mainMsgBody, err = pb.MarshalArmorGirlLockOrUnlockRsp(lockRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlLockOrUnlock_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

func (g *HTTPGateway) serveResetWithPlayerDelta(call *httpCall, name string, build func(uid int32) ([]byte, error)) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	body, err := build(uid)
	if err != nil {
		if body == nil {
			call.logBodyDecodeFail(name, err)
		} else {
			log.Printf("[HTTP] Failed to marshal %s_s2c: %v", name, err)
		}
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = body
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	g.finish(call)
}

// serveArmorGirlSkillIntensifyReturn 处理 CmdID 4027。
func (g *HTTPGateway) serveArmorGirlSkillIntensifyReturn(call *httpCall) {
	t14Req, err := pb.UnmarshalArmorGirlSkillIntensifyReturnReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlSkillIntensifyReturn", err)
		g.sendError(call.w, 9998)
		return
	}
	g.serveResetWithPlayerDelta(call, "ArmorGirlSkillIntensifyReturn", func(uid int32) ([]byte, error) {
		t14Rsp := g.armorGirlHandler.HandleArmorGirlSkillReset(uid, t14Req)
		return pb.MarshalArmorGirlSkillIntensifyReturnRsp(t14Rsp)
	})
}

// serveArmorGirlRankReturn 处理 CmdID 4028。
func (g *HTTPGateway) serveArmorGirlRankReturn(call *httpCall) {
	t14Req, err := pb.UnmarshalArmorGirlRankReturnReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlRankReturn", err)
		g.sendError(call.w, 9998)
		return
	}
	g.serveResetWithPlayerDelta(call, "ArmorGirlRankReturn", func(uid int32) ([]byte, error) {
		t14Rsp := g.armorGirlHandler.HandleArmorGirlRankReturn(uid, t14Req)
		return pb.MarshalArmorGirlRankReturnRsp(t14Rsp)
	})
}

// serveArmorGirlReturn 处理 CmdID 4029。
func (g *HTTPGateway) serveArmorGirlReturn(call *httpCall) {
	t14Req, err := pb.UnmarshalArmorGirlReturnReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("ArmorGirlReturn", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	t14Rsp, t14Sync, _ := g.armorGirlHandler.HandleArmorGirlReturnWithSync(uid, t14Req)
	body, merr := pb.MarshalArmorGirlReturnRsp(t14Rsp)
	if merr != nil {
		log.Printf("[HTTP] Failed to marshal ArmorGirlReturn_s2c: %v", merr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = body
	if homeOK(call.mainMsgBody) {
		appendSyncSuperCatBalls(call.trailingPushes, t14Sync, "4029")
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	g.finish(call)
}

// serveTechTreeGetReward 处理 CmdID 4033。
func (g *HTTPGateway) serveTechTreeGetReward(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	t14Req, err := pb.UnmarshalTechTreeGetRewardReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("TechTreeGetReward", err)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(uid)
	t14plain := handler.HandleTechTreeGetReward(uid, t14Req)
	call.mainMsgBody, err = pb.MarshalTechTreeGetRewardRsp(t14plain)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal TechTreeGetReward_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if t14plain != nil && t14plain.ErrorCode == int32(pb.ErrorEnum_ErrorEnum_Success) {
		if push4038, perr := handler.BuildTechTreeInfoPush(uid); perr == nil && len(push4038) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_TechTreeInfoPush)),
				BodyBytes: push4038,
			})
		}
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveGetTechTree 处理 CmdID 4035。
func (g *HTTPGateway) serveGetTechTree(call *httpCall) {
	// 切分前本 case 直接复用 handleAppInterface 的 err（进入 switch 时必为 nil）；
	// 搬进方法后在此等价重建同一变量。
	var err error

	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody, err = pb.MarshalGetTechTreeRsp(handler.HandleGetTechTree(uid))
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetTechTree_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveEquipAwake 处理 CmdID 4051。
func (g *HTTPGateway) serveEquipAwake(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	t14Req, err := pb.UnmarshalEquipAwakeReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("EquipAwake", err)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(uid)
	t14Rsp, t14Sync := g.equipExtHandler.HandleEquipAwake(uid, t14Req)
	call.mainMsgBody, err = pb.MarshalEquipAwakeRsp(t14Rsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal EquipAwake_s2c: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)
	g.appendSyncEquips(call.trailingPushes, t14Sync, "4051")

	g.finish(call)
}

// serveSuperCatBallMark 处理 CmdID 4061。
func (g *HTTPGateway) serveSuperCatBallMark(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	rspBytes, delta, err := g.superCatHandler.HandleMark(uid, call.req.BodyBytes)
	if err != nil {
		log.Printf("[HTTP] HandleMark error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	if delta != nil {
		if deltaBytes, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(deltaBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
				BodyBytes: deltaBytes,
			})
		}
	}
	g.appendPlayerDelta(call.trailingPushes, uid, before)

	g.finish(call)
}

// serveHangarExpansion 处理 CmdID 4007。
func (g *HTTPGateway) serveHangarExpansion(call *httpCall) {
	// 4007/4016/4026 是 t10 审计查出的「客户端从 HTTP 发、服务端只接在 TCP」缺口：
	// 真机走这条分支，TCP 那份只有本地调试会命中，所以 HTTP 侧必须是完整的，
	// 包括 4016 的 Equips 补推与 4026 的 4025 时装列表推送。
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	hangarReq, herr := pb.UnmarshalHangarExpansionReq(call.req.BodyBytes)
	if herr != nil {
		log.Printf("[HTTP] HangarExpansion 解码失败: %v", herr)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(puid)
	hangarRsp := g.armorGirlHandler.HandleHangarExpansion(puid, hangarReq)
	if hangarRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	hangarBytes, hmerr := pb.MarshalHangarExpansionRsp(hangarRsp)
	if hmerr != nil {
		log.Printf("[HTTP] HangarExpansion marshal 失败: %v", hmerr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = hangarBytes
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveArmorGirlSale 处理 CmdID 4016。
func (g *HTTPGateway) serveArmorGirlSale(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	saleReq, serr := pb.UnmarshalArmorGirlSaleReq(call.req.BodyBytes)
	if serr != nil {
		log.Printf("[HTTP] ArmorGirlSale 解码失败: %v", serr)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(puid)
	saleRsp, saleSync := g.armorGirlHandler.HandleArmorGirlSale(puid, saleReq)
	if saleRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	saleBytes, smerr := pb.MarshalArmorGirlSaleRsp(saleRsp)
	if smerr != nil {
		log.Printf("[HTTP] ArmorGirlSale marshal 失败: %v", smerr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = saleBytes
	if homeOK(call.mainMsgBody) {
		// 分解战姬会返还专属装备（TCP 侧由 pushHandlerSync 一并推），delta 不覆盖 Equips。
		g.appendSyncEquips(call.trailingPushes, saleSync, "4016")
		appendSyncSuperCatBalls(call.trailingPushes, saleSync, "4016")
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveArmorGirlChangeFashion 处理 CmdID 4026。
func (g *HTTPGateway) serveArmorGirlChangeFashion(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	fashionReq, ferr := pb.UnmarshalArmorGirlChangeFashionReq(call.req.BodyBytes)
	if ferr != nil {
		log.Printf("[HTTP] ArmorGirlChangeFashion 解码失败: %v", ferr)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(puid)
	fashionRsp := g.armorGirlHandler.HandleArmorGirlChangeFashion(puid, fashionReq)
	if fashionRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	fashionBytes, fmerr := pb.MarshalArmorGirlChangeFashionRsp(fashionRsp)
	if fmerr != nil {
		log.Printf("[HTTP] ArmorGirlChangeFashion marshal 失败: %v", fmerr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = fashionBytes
	if homeOK(call.mainMsgBody) {
		// 4025 是「已解锁时装列表」整包刷新，不是 10011 能表达的差值，必须单独推。
		if push, pok := g.m04Handler.BuildFashionChangePush(puid, []int32{fashionReq.ArmorGirlID}); pok {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(push.CmdID),
				BodyBytes: push.Body,
			})
		}
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveMarkEquip 处理 CmdID 4042。
func (g *HTTPGateway) serveMarkEquip(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	markReq, mderr := pb.UnmarshalMarkEquipReq(call.req.BodyBytes)
	if mderr != nil {
		log.Printf("[HTTP] MarkEquip 解码失败: %v", mderr)
		g.sendError(call.w, 9998)
		return
	}
	markRsp := g.equipExtHandler.HandleEquipMark(puid, markReq)
	if markRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	markBytes, mkerr := pb.MarshalMarkEquipRsp(markRsp)
	if mkerr != nil {
		log.Printf("[HTTP] MarkEquip marshal 失败: %v", mkerr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = markBytes

	g.finish(call)
}

// marshalArmorGirlWeaponLevelUpRsp 编码 4044 ArmorGirlWeaponLevelUp_S2C（HTTP/TCP 共用）：
//   - field 1 = errorCode (varint)
//   - 成功时附带 field 2 = armorGirlWeapon (bytes) 与 field 3 = armorGirl (bytes, tag 0x1a)
//   - 失败时仅写 field 1，不写 field 2/3。
func marshalArmorGirlWeaponLevelUpRsp(rsp *handler.ArmorGirlWeaponLevelUpRsp) ([]byte, error) {
	if rsp == nil {
		return nil, nil
	}
	body := protowire.AppendTag(nil, 1, protowire.VarintType)
	body = protowire.AppendVarint(body, uint64(uint32(rsp.ErrorCode)))
	if rsp.ErrorCode != int32(pb.Err_Success) {
		return body, nil
	}
	if rsp.ArmorGirlWeapon != nil {
		raw := pb.MarshalArmorGirlWeapon(game.ArmorGirlWeaponToWire(rsp.ArmorGirlWeapon))
		body = protowire.AppendTag(body, 2, protowire.BytesType)
		body = protowire.AppendBytes(body, raw)
	}
	if rsp.ArmorGirlInfo != nil {
		agRaw, err := proto.Marshal(rsp.ArmorGirlInfo)
		if err != nil {
			return nil, err
		}
		body = protowire.AppendTag(body, 3, protowire.BytesType)
		body = protowire.AppendBytes(body, agRaw)
	}
	return body, nil
}

// serveArmorGirlWeaponLevelUp 处理 CmdID 4044。
func (g *HTTPGateway) serveArmorGirlWeaponLevelUp(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	wuFields, wferr := pb.ParseFields(call.req.BodyBytes)
	if wferr != nil {
		log.Printf("[HTTP] ArmorGirlWeaponLevelUp 解码失败: %v", wferr)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(puid)
	wuRsp, wuSync := g.armorGirlWeaponHandler.HandleArmorGirlWeaponLevelUpSync(puid, &handler.ArmorGirlWeaponLevelUpReq{ID: wuFields.Int32(1)})
	if wuRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	wuBody, err := marshalArmorGirlWeaponLevelUpRsp(wuRsp)
	if err != nil {
		log.Printf("[HTTP] ArmorGirlWeaponLevelUp 编码失败: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = wuBody
	if homeOK(call.mainMsgBody) {
		g.appendSyncEquips(call.trailingPushes, wuSync, "4044")
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveArmorGirlWeaponLevelUnlockUp 处理 CmdID 4045。
func (g *HTTPGateway) serveArmorGirlWeaponLevelUnlockUp(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	buFields, bferr := pb.ParseFields(call.req.BodyBytes)
	if bferr != nil {
		log.Printf("[HTTP] ArmorGirlWeaponLevelUnlockUp 解码失败: %v", bferr)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(puid)
	buRsp, buSync := g.armorGirlWeaponHandler.HandleArmorGirlWeaponLevelUnlockUpSync(puid, &handler.ArmorGirlWeaponLevelUnlockUpReq{ID: buFields.Int32(1)})
	if buRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = marshalArmorGirlWeaponLevelUnlockUpRsp(buRsp)
	if homeOK(call.mainMsgBody) {
		g.appendSyncEquips(call.trailingPushes, buSync, "4045")
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveEquipCasting 处理 CmdID 4046。
func (g *HTTPGateway) serveEquipCasting(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	castFields, cferr := pb.ParseFields(call.req.BodyBytes)
	if cferr != nil {
		log.Printf("[HTTP] EquipCasting 解码失败: %v", cferr)
		g.sendError(call.w, 9998)
		return
	}
	before := g.snapshotPlayerDelta(puid)
	castRsp, castSync := g.equipExtHandler.HandleEquipCasting(puid, &handler.EquipCastingReq{EquipID: castFields.Int32(1)})
	if castRsp == nil {
		g.sendError(call.w, 9998)
		return
	}
	castBody := protowire.AppendTag(nil, 1, protowire.VarintType)
	castBody = protowire.AppendVarint(castBody, uint64(uint32(castRsp.ErrorCode)))
	call.mainMsgBody = castBody
	if homeOK(call.mainMsgBody) {
		g.appendSyncEquips(call.trailingPushes, castSync, "4046")
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveSuperCatBallDecompose 处理 CmdID 4059。
func (g *HTTPGateway) serveSuperCatBallDecompose(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	rspBytes, delta, derr := g.superCatHandler.HandleDecompose(puid, call.req.BodyBytes)
	if derr != nil {
		log.Printf("[HTTP] HandleDecompose 失败: %v", derr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	// 这里的 delta 是 handler 自己算好的完整 10011（不是 snapshot 差值），
	// 再调 appendPlayerDelta 会把同一笔资源写两遍，所以只推 handler 的这一份。
	if delta != nil {
		if deltaBytes, derr2 := pb.MarshalPlayerChangeInfo(delta); derr2 == nil && len(deltaBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo)),
				BodyBytes: deltaBytes,
			})
		}
	}

	g.finish(call)
}

// serveSuperCatBallLock 处理 CmdID 4060。
func (g *HTTPGateway) serveSuperCatBallLock(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	rspBytes, delta, derr := g.superCatHandler.HandleLock(puid, call.req.BodyBytes)
	if derr != nil {
		log.Printf("[HTTP] HandleLock 失败: %v", derr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	if delta != nil {
		if deltaBytes, derr2 := pb.MarshalPlayerChangeInfo(delta); derr2 == nil && len(deltaBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo)),
				BodyBytes: deltaBytes,
			})
		}
	}

	g.finish(call)
}

// serveSuperCatBallHangarExpansion 处理 CmdID 4062。
func (g *HTTPGateway) serveSuperCatBallHangarExpansion(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	rspBytes, delta, derr := g.superCatHandler.HandleHangarExpansion(puid, call.req.BodyBytes)
	if derr != nil {
		log.Printf("[HTTP] HandleHangarExpansion 失败: %v", derr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes
	if delta != nil {
		if deltaBytes, derr2 := pb.MarshalPlayerChangeInfo(delta); derr2 == nil && len(deltaBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PlayerChangeInfo)),
				BodyBytes: deltaBytes,
			})
		}
	}

	g.finish(call)
}
