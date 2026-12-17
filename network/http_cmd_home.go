package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：家园 / 基建 / 房间 / 远征（14001-14021）
// 共 18 个 case 子句 / 18 个 CmdID。

import (
	"google.golang.org/protobuf/proto"

	"server/pb"
)

// appendHomeModuleRefreshPush 在家园读取/收取/升级成功路径附带 10112 ModuleRefreshPush，
// 实时同步主界面家园红点（金币/猫球满仓时间）与远征红点（在途完成时间）。
func (g *HTTPGateway) appendHomeModuleRefreshPush(call *httpCall, uid int32, includeExpeditions bool) {
	if g == nil || g.homeHandler == nil || call == nil || call.trailingPushes == nil {
		return
	}
	if raw := g.homeHandler.BuildHomeModuleRefreshPush(uid, includeExpeditions); len(raw) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.Cmd_ModuleRefreshPush)),
			BodyBytes: raw,
		})
	}
}

// serveGetHomeInfo 处理 CmdID 14007。
func (g *HTTPGateway) serveGetHomeInfo(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleGetHomeInfo(_uid)
		if homeOK(call.mainMsgBody) {
			g.appendHomeModuleRefreshPush(call, _uid, true)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveCatFactoryUpgrade 处理 CmdID 14001（t11 起扣升级费，需下发货币 delta）。
func (g *HTTPGateway) serveCatFactoryUpgrade(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleCatFactoryUpgrade(_uid)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveUpgradeCatFactoryFinish 处理 CmdID 14003。
func (g *HTTPGateway) serveUpgradeCatFactoryFinish(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleUpgradeCatFactoryFinish(_uid, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
			g.appendHomeModuleRefreshPush(call, _uid, false)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveFurnishUpgrade 处理 CmdID 14002。
func (g *HTTPGateway) serveFurnishUpgrade(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleRoomAck(_uid, pb.Cmd_FurnishUpgrade, call.req.BodyBytes)
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveUpgradeResourceShip 处理 CmdID 14005（t11 起扣升级费，需下发货币 delta）。
func (g *HTTPGateway) serveUpgradeResourceShip(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleUpgradeResourceShip(_uid)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveUpgradeResourceShipFinish 处理 CmdID 14006。
func (g *HTTPGateway) serveUpgradeResourceShipFinish(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleUpgradeResourceShipFinish(_uid, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
			g.appendHomeModuleRefreshPush(call, _uid, false)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveSetRoomArmorGirl 处理 CmdID 14008。
func (g *HTTPGateway) serveSetRoomArmorGirl(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleSetRoomArmorGirl(_uid, call.req.BodyBytes)
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveHomeEventTrigger 处理 CmdID 14017：母舰剧场互动事件 + 10011 图鉴增量。
func (g *HTTPGateway) serveHomeEventTrigger(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	body, newly := g.homeHandler.HandleHomeEventTrigger(uid, call.req.BodyBytes)
	call.mainMsgBody = body
	if len(newly) > 0 && g.handbookHandler != nil {
		if delta := g.handbookHandler.BuildHomeEventUnlockDelta(newly); delta != nil {
			if raw, err := pb.MarshalPlayerChangeInfo(delta); err == nil && len(raw) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
					BodyBytes: raw,
				})
			}
		}
	}
	g.finish(call)
}

// serveSetRoomFurnish 处理 CmdID 14009。
func (g *HTTPGateway) serveSetRoomFurnish(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleRoomAck(_uid, pb.Cmd_SetRoomFurnish, call.req.BodyBytes)
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveUnlockRoom 处理 CmdID 14010（t11 起扣解锁费，需下发货币 delta）。
func (g *HTTPGateway) serveUnlockRoom(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleRoomAck(_uid, pb.Cmd_UnlockRoom, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveUnlockRoomPoint 处理 CmdID 14011（t11 起扣解锁费，需下发货币 delta）。
func (g *HTTPGateway) serveUnlockRoomPoint(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleRoomAck(_uid, pb.Cmd_UnlockRoomPoint, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveReceiveHomeResource 处理 CmdID 14012（含资源舰货币与猫球工厂铸造经验猫球实例的 10011 增量推送）。
func (g *HTTPGateway) serveReceiveHomeResource(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleReceiveHomeResource(_uid, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
			g.appendHomeModuleRefreshPush(call, _uid, false)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveUpgradeHome 处理 CmdID 14013。
func (g *HTTPGateway) serveUpgradeHome(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleUpgradeHome(_uid, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveSetRoomFurnishSuit 处理 CmdID 14015。
func (g *HTTPGateway) serveSetRoomFurnishSuit(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleSetRoomFurnishSuit(_uid, call.req.BodyBytes)
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveStartExpeditionMission 处理 CmdID 14018。
func (g *HTTPGateway) serveStartExpeditionMission(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleStartExpeditionMission(_uid, call.req.BodyBytes)
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveFinishExpeditionMission 处理 CmdID 14019。
func (g *HTTPGateway) serveFinishExpeditionMission(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleFinishExpeditionMission(_uid, call.req.BodyBytes)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveInterruptExpeditionMission 处理 CmdID 14020。
func (g *HTTPGateway) serveInterruptExpeditionMission(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		call.mainMsgBody = g.homeHandler.HandleInterruptExpeditionMission(_uid, call.req.BodyBytes)
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}

// serveRestartExpeditionMission 处理 CmdID 14021。
func (g *HTTPGateway) serveRestartExpeditionMission(call *httpCall) {
	if _uid, ok := g.resolveUID(call.req); ok {
		beforeHome := g.snapshotPlayerDelta(_uid)
		call.mainMsgBody = g.homeHandler.HandleRestartExpeditionMission(_uid)
		if homeOK(call.mainMsgBody) {
			g.appendPlayerDelta(call.trailingPushes, _uid, beforeHome)
		}
	} else {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}

	g.finish(call)
}
