package handler

// t73：RTA 真实对局执行与结算。
//
// 依据 docs/analysis/client_simulator_20261109/DESIGN_T71_RTA_BATTLE_RUNNER.md：
//   - 300014 只锁定 battleList/BattleOrder，不产胜负；
//   - 进入 RTA 战场（6001 sectionId==0）时，按锁定阵容用真实战斗引擎推进一局，
//     胜负只认「一方全灭」；超回合未分胜负则不结算（保持 unknown，不编造平局）；
//   - 结算先原子落库（胜负计数/重开状态/时间），再按落库后的存档构造 300015，
//     保证推送字段与存档一致；重复进入已结算房间直接返回 nil（幂等）；
//   - demageInfo 来自引擎真实伤害遥测，拿不到就留空，绝不编造战报。

import (
	"fmt"
	"log"
	"sort"
	"time"

	"server/combat"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// rtaBattleID 是 RTA 引擎使用的 battleID。
//
// RTA 战场没有 PVE 波次配表（Enemies 随后被 DeploySquadAsEnemies 整体替换），
// 这里用引擎的合法战斗 id（23010201，测试与 PVP 域同款）保证 InitWave 可执行。
const rtaBattleID int32 = 23010201

// RunRTABattle 在 RTA 房间锁定（START/MAIN）后按真实双方阵容执行一局并结算。
//
// 返回需要下发的 300015 推送；不满足条件（未锁定/无对手/已结算/阵容不可构造/
// 超回合未分胜负）时返回 nil，绝不伪造胜负。
func (h *RTAHandler) RunRTABattle(uid int32) []DomainPush {
	rta, err := h.rtaSnapshot(uid)
	if err != nil || rta == nil {
		return nil
	}
	if !rta.InRoom || rta.RoomID == 0 {
		return nil
	}
	if rta.RoomStatus < rtaPhaseStart || rta.RoomStatus >= rtaPhaseEnd {
		return nil
	}
	if len(rta.SelfPicks) == 0 || len(rta.Opponent.Picks) == 0 {
		return nil
	}
	// t82 历史影子人机回退路径：本函数仅结算影子机器人对手（BotActive && Opponent.UID==本人）；
	// 双真人实时对战走 rta_battle_live.go 的 RTACoordinator，此处绝不接管真人对局。
	if !rta.BotActive || rta.Opponent.UID != uid {
		log.Printf("[RTA] 缺少影子对手标记 uid=%d bot=%v opp=%d，不结算", uid, rta.BotActive, rta.Opponent.UID)
		return nil
	}
	// t82：同房间已结算过（重复 6001/断线重连）→ 不再执行也不再推送。
	if rta.LastBattleRoomID == rta.RoomID {
		return nil
	}
	roomID := rta.RoomID
	oldScore := rta.Score
	selfSnap, err := game.BuildRTASquadInput(h.store, uid, rta.SelfPicks, rta.BattleOrder)
	if err != nil {
		log.Printf("[RTA] 对局阵容构造失败 uid=%d side=self err=%v", uid, err)
		return nil
	}
	oppSnap, err := game.BuildRTASquadInput(h.store, uid, rta.Opponent.Picks, rtaOpponentOrder(rta))
	if err != nil {
		log.Printf("[RTA] 对局阵容构造失败 uid=%d side=opp err=%v", uid, err)
		return nil
	}
	sessionID := fmt.Sprintf("rta-%d-%d", uid, roomID)
	// t82：显式 RTA 引擎构造——双方真实阵容直注 Players/Enemies，绕过 InitWave
	// 的 PVE 波次/剧情/LoseCondition；对手被动在构造内与玩家侧一起挂载。
	e := combat.NewRTACombatEngine(sessionID, rtaBattleID, uid, selfSnap, oppSnap)
	if e == nil {
		return nil
	}
	win, rounds, over := runRTAAutoBattle(e)
	if !over {
		log.Printf("[RTA] 对局超回合未分胜负 uid=%d room=%d rounds=%d，保持未结算", uid, roomID, rounds)
		return nil
	}
	demage := rtaDemageInfo(e)
	settled := false
	var body []byte
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		r := storage.EnsureRTALocked(p)
		// t82：roomId 为 key 的幂等账本——同房间并发/重连只结算一次。
		if r.RoomID != roomID || r.RoomStatus >= rtaPhaseEnd || r.LastBattleRoomID == roomID {
			return nil
		}
		r.LastBattleRoomID = roomID
		r.LastBattleTime = int32(time.Now().Unix())
		r.RoomStatus = rtaPhaseEnd
		r.InRoom = false
		winInt := int32(0)
		if win {
			winInt = 1
			r.WinNum++
			r.RepeatedWinNum++
		} else {
			r.LoseNum++
			r.RepeatedWinNum = 0
		}
		r.LastBattleWin = winInt
		// 积分变化：RTA 配表没有胜/负积分字段，逐场 delta 无权威依据，保持存档原值。
		body = pb.BuildRTASettlePush(r.Score, winInt, r.PlacementNum, r.PlacementAll,
			r.RepeatedWinNum, r.WinNum, r.LoseNum, demage, r.Rank, oldScore, r.DrawNum, false, r.LastBattleTime)
		settled = true
		return nil
	}); err != nil {
		log.Printf("[RTA] 对局结算落库失败 uid=%d room=%d err=%v", uid, roomID, err)
		return nil
	}
	if !settled {
		return nil
	}
	log.Printf("[RTA] 对局结算 uid=%d room=%d win=%v rounds=%d score=%d", uid, roomID, win, rounds, oldScore)
	return []DomainPush{{CmdID: int32(pb.CmdEnum_CmdEnum_RTASettlePush), Body: body}}
}

// runRTAAutoBattle 用引擎现有 AI 推进整场对局：双方都走真实技能/伤害结算。
//
// 终止条件只认一侧全灭（IsAllEnemiesDead / IsAllPlayersDead）；
// 超过 roundCap 轮仍未分胜负时返回 over=false，调用方不得结算。
func runRTAAutoBattle(e *combat.CombatEngine) (win bool, rounds int32, over bool) {
	if e == nil {
		return false, 0, false
	}
	const roundCap int32 = 60
	for rounds < roundCap {
		if e.IsAllEnemiesDead() {
			return true, rounds, true
		}
		if e.IsAllPlayersDead() {
			return false, rounds, true
		}
		rounds++
		acted := false
		for i := 0; i < 12; i++ {
			actor := e.AdvanceTimeline()
			if actor == nil {
				break
			}
			if actor.Side == combat.SideEnemy {
				if e.EnemyAct() != nil {
					acted = true
				}
			} else {
				sk := combat.ChooseSkillFor(actor)
				if sk == nil {
					continue
				}
				if e.ExecuteSkill(actor.ID, sk.SkillPos, rtaTargetPos(e)) != nil {
					acted = true
				}
			}
			if e.IsAllEnemiesDead() || e.IsAllPlayersDead() {
				break
			}
		}
		e.TickRoundCooldowns()
		e.NextRound()
		if !acted {
			break
		}
	}
	if e.IsAllEnemiesDead() {
		return true, rounds, true
	}
	if e.IsAllPlayersDead() {
		return false, rounds, true
	}
	return false, rounds, false
}

// rtaTargetPos 选一个存活敌方单位作为单体技能锚点（全体技能由引擎按 TargetAmount 展开）。
func rtaTargetPos(e *combat.CombatEngine) int32 {
	for pos := int32(1); pos <= 9; pos++ {
		if f := e.Enemies[pos]; f != nil && !f.IsDead {
			return pos
		}
	}
	return 1
}

// rtaCollectDamageRecords 线程安全地导出引擎全员（含未出手/未受击单位及最终阵亡标记）伤害遥测。
func rtaCollectDamageRecords(e *combat.CombatEngine) []combat.FighterDamageRecord {
	if e == nil {
		return nil
	}
	return e.CollectDamageRecords()
}

// rtaProjectDemageInfo 把引擎伤害遥测按收包方视角投射为 300015 RTASettlePush.demageInfo：
//   - 引擎内 Players(sides[0]) 的 Type=1、Enemies(sides[1]) 的 Type=2；
//   - 客户端 UIBattleDataInfoCtrl.lua:63-73,159-173 固定将 type==1 渲染为「我方」、type!=1 渲染为「敌方」；
//   - flipSide=false 用于 sides[0]（先手/Players），保持 Type 不变；
//   - flipSide=true  用于 sides[1]（后手/Enemies），翻转 Type 1<->2 并按 (Type, Pos, ID) 稳定排序。
func rtaProjectDemageInfo(recs []combat.FighterDamageRecord, flipSide bool) []*pb.DemageInfo {
	if len(recs) == 0 {
		return nil
	}
	projected := make([]combat.FighterDamageRecord, len(recs))
	copy(projected, recs)
	if flipSide {
		for i := range projected {
			switch projected[i].Type {
			case 1:
				projected[i].Type = 2
			case 2:
				projected[i].Type = 1
			}
		}
	}
	sort.Slice(projected, func(i, j int) bool {
		if projected[i].Type != projected[j].Type {
			return projected[i].Type < projected[j].Type
		}
		if projected[i].Pos != projected[j].Pos {
			return projected[i].Pos < projected[j].Pos
		}
		return projected[i].ID < projected[j].ID
	})
	return settleDemageInfo(projected...)
}

// rtaDemageInfo 把引擎真实伤害遥测换算成 300015 的 demageInfo（Players=我方/Type=1 视角）；无遥测时返回 nil。
func rtaDemageInfo(e *combat.CombatEngine) []*pb.DemageInfo {
	return rtaProjectDemageInfo(rtaCollectDamageRecords(e), false)
}
