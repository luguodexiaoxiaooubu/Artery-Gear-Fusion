package config

// ============================================================================
// GVG 单人/小服模拟敌方公会（Batch 6B Wave2）
//
// 服务端当前 data/config 未随包分发 GuildgvgfleetData_Xls /
// GuildgvgshiptypeData_Xls / GuildconfigData_Xls，但这三张表的真实值在
// 客户端配表中是稳定常量。这里集中保存唯一一份服务端常量，避免把
// 「1080×5 / 1500-800-200 / 4001=23999998」散落到 handler/network 各处。
//
// 出处（逐项核对）：
//   - 23999998 / 10000 / 3 / 1：client_dump/configs_lua/GuildconfigData_Xls.lua
//     4001.data1 / 4002.data1 / 4003.data1 / 4022.data1；
//   - 4007/4008/4009：同表 data3 = {{itemid=1080,rewardnum=5/3/0}}；
//   - 4010/4011/4012：同表 data1 = 120/60/0（胜/平/负据点扣血，官方 help_gvg_4_i18n 实证 800->680=-120）；
//   - 4025/4026：同表 data1 = 60/120（平/胜单场基础得分，官方 help_gvg_3_i18n 实证 3 次出击 620 分）；
//   - 1500/800/200 与 breakPoint 1000/500/100：GuildgvgshiptypeData_Xls 1/2/3；
//   - 位置->舰型：GuildgvgfleetData_Xls 1=fleetType1，2..4=fleetType2，5..30=fleetType3。
//
// 奖励物品 1080 是真实奖章道具（ItemshowData.type=82），不是编造 id。
// ============================================================================

const (
	// GuildGvgBattleSectionID 是 GuildconfigData 4001.data1，与
	// GuildgvgseasonData.gvgSeasonBattle / 客户端 MapPreLoadControl 硬编码一致。
	GuildGvgBattleSectionID int32 = 23999998
	// GuildGvgAttackMaxNum 是 GuildconfigData 4003.data1（每人每轮进攻次数）。
	GuildGvgAttackMaxNum int32 = 3

	// GuildGvgShipDamageWin/Draw/Lose 是 GuildconfigData 4010/4011/4012.data1
	// （2-0 胜 -120、1-1 平 -60、0-2 负 -0，匹配官方 help_gvg_4_i18n 800->680）。
	GuildGvgShipDamageWin  int32 = 120
	GuildGvgShipDamageDraw int32 = 60
	GuildGvgShipDamageLose int32 = 0

	// GuildGvgAttackWinScore/DrawScore/LoseScore 是 GuildconfigData 4026/4025.data1
	// （单场基础积分：2-0 胜 120、1-1 平 60、0-2 负 0；击毁据点额外加 BreakPoint）。
	GuildGvgAttackWinScore  int32 = 120
	GuildGvgAttackDrawScore int32 = 60
	GuildGvgAttackLoseScore int32 = 0

	// GuildGvgShadowGuildIDOffset 是模拟公会 id 相对本公会的偏移。
	GuildGvgShadowGuildIDOffset int32 = 100000
	// GuildGvgShadowUIDBase 是模拟守军/舰队 uid 基址。
	GuildGvgShadowUIDBase int32 = 900000000
	// GuildGvgShadowFleetPosMax 是单人默认据点数量（1 旗舰 + 4 护卫）。
	GuildGvgShadowFleetPosMax int32 = 5
	// GuildGvgShadowUnitGUIDBase 是模拟守军战斗实例 GUID 基址，避免与
	// 玩家存档 AG GUID 冲突（玩家 GUID 从 1 单调分配）。
	GuildGvgShadowUnitGUIDBase int32 = 700000000

	// GuildGvgRewardItemID 是 GVG 奖章道具 id（4007/4008/4009.data3.itemid）。
	GuildGvgRewardItemID int32 = 1080
)

// GvgFleetShip 是某个据点位置对应的舰型/血量/击破分。
type GvgFleetShip struct {
	Position   int32
	FleetType  int32
	ShipHP     int32
	BreakPoint int32
}

// GuildGvgFleetShip 返回据点位置的舰队属性（GuildgvgfleetData + GuildgvgshiptypeData）。
func GuildGvgFleetShip(position int32) (GvgFleetShip, bool) {
	switch {
	case position == 1:
		return GvgFleetShip{Position: position, FleetType: 1, ShipHP: 1500, BreakPoint: 1000}, true
	case position >= 2 && position <= 4:
		return GvgFleetShip{Position: position, FleetType: 2, ShipHP: 800, BreakPoint: 500}, true
	case position >= 5 && position <= 30:
		return GvgFleetShip{Position: position, FleetType: 3, ShipHP: 200, BreakPoint: 100}, true
	}
	return GvgFleetShip{}, false
}

// GuildGvgFleetMaxHP 返回据点满血；非法位置返回 0。
func GuildGvgFleetMaxHP(position int32) int32 {
	if ship, ok := GuildGvgFleetShip(position); ok {
		return ship.ShipHP
	}
	return 0
}

// GuildGvgFleetBreakPoint 返回击毁据点时的额外击破积分；非法位置返回 0。
func GuildGvgFleetBreakPoint(position int32) int32 {
	if ship, ok := GuildGvgFleetShip(position); ok {
		return ship.BreakPoint
	}
	return 0
}

// GuildGvgShipDamage 返回胜/平/负对应的战略 shipHP 扣减值（4010/4011/4012）。
func GuildGvgShipDamage(win, draw bool) int32 {
	switch {
	case win:
		return GuildGvgShipDamageWin
	case draw:
		return GuildGvgShipDamageDraw
	default:
		return GuildGvgShipDamageLose
	}
}

// GuildGvgBattleScore 返回单场进攻基础积分（4026/4025）；shipDestroyed 为真时加 BreakPoint。
func GuildGvgBattleScore(win, draw bool, position int32, shipDestroyed bool) int32 {
	var score int32
	switch {
	case win:
		score = GuildGvgAttackWinScore
	case draw:
		score = GuildGvgAttackDrawScore
	default:
		score = GuildGvgAttackLoseScore
	}
	if shipDestroyed {
		score += GuildGvgFleetBreakPoint(position)
	}
	return score
}

// GuildGvgBattleRewardCount 返回胜/平/负的奖章数量（4007/4008/4009）。
func GuildGvgBattleRewardCount(win, draw bool) int32 {
	switch {
	case win:
		return 5
	case draw:
		return 3
	default:
		return 0
	}
}
