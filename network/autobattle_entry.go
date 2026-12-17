package network

import "server/storage"

// t9（2026-11-09）战姬试用「主动/手动」不可切换：6001 显式进图时的自动战斗开关复位规则。
//
// 【现场】2026-11-09 12:51:56 uid=100004 进战姬试用（section=1, battleId=23000001,
// battleType=7）。整场战斗客户端只发了 5001/6001/6004/6013/6015/6019，从未发 6017
// RoundSkill、也从未发 6022 Cmd_AutoBattle；服务端在 12:52:02 RoundStart round=1 后
// 立刻代为出手（server_traffic.log:229 "[TCP] Player auto acted: ..."）。
//
// 【为什么服务端会代打】state.autoBattle 的唯一写入点是 6022 与本函数（tcp_cmd_battle.go:985 /
// tcp_cmd_section.go 原内联恢复块）。没有 6022 ⇒ 自动态来自 6001 的「按持久偏好恢复」。
// 该 uid 存档里 "autobattle_pref": 2（=开，见 model.Player.AutobattlePref / storage.autobattlePrefCode），
// 于是 6001 把 state.autoBattle 恢复成 true，并下发 Info.auto=true（tcp_cmd_section.go:485）。
//
// 【为什么这是 bug，而不是「玩家自己开了自动」】真机客户端对战姬试用**不提供**自动战斗开关：
// work/device_lua_all/UIAutoCombatCtrl.lua:144-165 在 MapDataControl.MapType() == EnumBattle.trail()
// （Utility.lua:31 trail=7）时直接 SetActive(AutoBtn,false) 并 return。也就是说该玩法的原版口径是
// **只能手动**：玩家点不到 UIAutoCombatCtrl.OnAutoBtnClick（UIAutoCombatCtrl.lua:1708-1746），
// 没有入口调用 Utility.SetAuto（Utility.lua:11255-11265）去发 6022 关闭自动。
// 一旦 6001 把 auto=true 带进来，客户端 MapDataControl.Init（MapDataControl.lua:141-169）会把
// m_Audo 置 true（来自 MapDataManager.lua:415 mMapAllData.auto = msg.auto），
// 于是 CombatMainController 走自动分支（CombatMainController.lua:2186-2194 AutoExecuteSkill），
// 而服务端又在 6015 之后立即代打（tcp_cmd_battle.go:332-344），客户端连 STANDBY 窗口都不存在，
// 实机表现就是「战斗自己打、切不回手动」。
//
// 【修复口径】只在战姬试用（battleType=7）不恢复持久偏好，强制本次进图手动；
// 存档偏好本身不改写（trial 之外的玩法仍按玩家的自动偏好恢复）。
// 6022 的处理保持逐字节不变：trial 客户端根本发不出该包，改动它只会扩大风险面。
func restoreAutoBattleForEntry(store *storage.Store, state *tcpConnState) {
	if state.battleType == battleTypeTrail {
		state.autoBattle = false
		return
	}
	if state.battleType == battleTypeRogue {
		if store != nil {
			if cs, ok := store.CombatSnapshot(state.uid); ok && cs != nil && cs.Rogue != nil {
				state.autoBattle = cs.Rogue.Auto
				return
			}
		}
		state.autoBattle = false
		return
	}
	if pref, found := store.GetAutobattlePref(state.uid); found {
		state.autoBattle = pref
		return
	}
	// 老存档缺键 / 无玩家记录：默认关闭（与 t61 原逻辑一致）。
	state.autoBattle = false
}
