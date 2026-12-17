package handler

import (
	"server/pb"
)

// ---- M13 PVP ----
// handlePvP 分派 M13 PVP 域（13000-13012），handled=false 表示该 cmd 不属于本域。
func (d *CombatDomain) handlePvP(uid int32, cmd pb.CmdEnum, body []byte) (reply DomainReply, handled bool) {
	switch cmd {
	case pb.CmdEnum_CmdEnum_PvPMain:
		rsp, sync, pushes := d.PVP.HandlePvPMainWithPushes(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync, Pushes: pushes}, true
	case pb.CmdEnum_CmdEnum_SetDefendArmorGirlFormation:
		rsp, sync := d.PVP.HandleSetDefendFormationWithSync(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_PvPSettleAccounts:
		rsp, sync, pushes := d.PVP.HandleSettleAccountsWithPushes(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync, Pushes: pushes}, true
	case pb.CmdEnum_CmdEnum_PvPRefresh:
		rsp, sync, pushes := d.PVP.HandleRefreshWithPushes(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync, Pushes: pushes}, true
	case pb.CmdEnum_CmdEnum_PvPRank:
		return DomainReply{Rsp: d.PVP.HandleRank(uid, body)}, true
	case pb.CmdEnum_CmdEnum_PvPAuto:
		return DomainReply{Rsp: d.PVP.HandleAuto(uid, body)}, true
	case pb.CmdEnum_CmdEnum_PvPBattleHistory:
		return DomainReply{Rsp: d.PVP.HandleBattleHistory(uid, body)}, true
	case pb.CmdEnum_CmdEnum_PvPChallengeTimesBuy:
		rsp, sync := d.PVP.HandleChallengeTimesBuyWithSync(uid, body)
		return DomainReply{Rsp: rsp, Sync: sync}, true
	case pb.CmdEnum_CmdEnum_SetAttackArmorGirlFormation:
		return DomainReply{Rsp: d.PVP.HandleSetAttackFormation(uid, body)}, true
	}
	return DomainReply{}, false
}

// BuildPVPLoginGroupPush 构造登录期 13010 PvPGroup_S2C_Push（正式演习分组）。
func (d *CombatDomain) BuildPVPLoginGroupPush() []byte {
	if d == nil || d.PVP == nil {
		return nil
	}
	return d.PVP.BuildLoginGroupPush()
}
