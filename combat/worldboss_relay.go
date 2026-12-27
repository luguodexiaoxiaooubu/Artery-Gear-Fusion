package combat

import (
	"time"

	"google.golang.org/protobuf/proto"

	"server/pb"
)

// SwapWorldBossPlayerTeam 在世界 Boss 多队接力中替换我方上阵小队（如 Team 1 全灭 -> Team 2 上场），
// 严格保留 Boss 当前血量/护盾/异常状态/CD 与累计 damageTelemetry。
func (e *CombatEngine) SwapWorldBossPlayerTeam(nextSnap *SquadInput) bool {
	if e == nil || nextSnap == nil || len(nextSnap.Units) == 0 {
		return false
	}
	e.mu.Lock()
	side := nextSnap.Side
	if side == "" {
		side = e.playerSide
	}
	newPlayers := make(map[int32]*CombatFighter, len(nextSnap.Units))
	for i, u := range nextSnap.Units {
		if u == nil {
			continue
		}
		pos := int32(i + 1)
		newPlayers[pos] = buildSquadFighter(u, pos, side)
	}
	if len(newPlayers) == 0 {
		e.mu.Unlock()
		return false
	}

	e.Players = newPlayers
	e.initTeamProceedingLocked(side)
	e.Round = 1
	e.State = StateInit
	e.CurrentActor = nil
	e.LastSkillRes = nil
	e.actedThisRound = make(map[string]bool)
	e.extraTurnQueue = nil
	e.traceResetTurns()
	e.currentTurnIsExtra = false
	e.chaseKillCounts = nil
	// Batch5 #20（20261201）：换队复用 (playerSide, pos=1..4)，Team 1 期间经
	// 6018 commitDeaths 登记的我方死亡必须一并清空；否则 Team 2 新单位入驻同号
	// 位置后，ownDeaths/deathsAllReported 会把它的阵亡误判成「跨包已报」：
	// Boss 反击/追击段击杀 Team 2 时目标被剔出 Targetlist、Deathlist 被去重吞掉，
	// 唯一目标的整段舞台还会被 1385 的空目标分支直接丢弃（客户端僵尸失步）。
	// 只清我方 side：e.Enemies 跨队保留，Team 1 已击杀并上报死亡的敌方随从
	// 登记必须留存，后续跨包追击段仍要靠它拦截死目标。
	for k := range e.reportedDeadUnits {
		if k.side == string(side) {
			delete(e.reportedDeadUnits, k)
		}
	}
	e.ResetSupportStateLocked()
	e.UpdatedAt = time.Now()

	if !e.passivesDisabled {
		for _, pos := range combatPositions() {
			f, ok := e.Players[pos]
			if !ok || f == nil || f.IsDead {
				continue
			}
			e.attachPassivesForLocked(f)
			e.initCritPassivesLocked(f)
			t103SyncHPForMaxHP(f)
			t114ApplyCounterPassiveLocked(f)
		}
	}
	e.SkillFWInstallLiveBattleLocked()
	e.OnBattleStartPassivesLocked()
	e.wave2T1OnWorldBossTeamSwapLocked()
	e.wbFieldRuleOnTeamSwapLocked()
	e.wbEnrageOnTeamSwapLocked()
	e.mu.Unlock()

	e.RefreshSkillListPb()
	return true
}

// BuildWorldBossRelayPush 构造世界 Boss 切队接力 6014 推送：
// changeSide 仅推进我方 side 的队号波次（2/3），保持敌方 Boss 在场。
func (e *CombatEngine) BuildWorldBossRelayPush(playerWave int32) *pb.BattleStart_S2C_Push {
	if e == nil {
		return nil
	}
	push := e.BuildBattleStartPush()
	if push == nil {
		return nil
	}
	e.mu.RLock()
	side := string(e.playerSide)
	e.mu.RUnlock()
	if playerWave < 1 {
		playerWave = 1
	}
	push.ChangeSide = []*pb.ChangeSide{
		{Side: proto.String(side), Wave: proto.Int32(playerWave)},
	}
	return push
}

// InjectWorldBossInitialChangeSide 在首队 6014 中同时下发我方初始队号 1 与敌方波次，对齐客户端 MapDataControl.RefChangeSide。
func (e *CombatEngine) InjectWorldBossInitialChangeSide(push *pb.BattleStart_S2C_Push) {
	if e == nil || push == nil {
		return
	}
	e.mu.RLock()
	side := string(e.playerSide)
	e.mu.RUnlock()
	for _, c := range push.GetChangeSide() {
		if c != nil && c.GetSide() == side {
			return
		}
	}
	push.ChangeSide = append(push.ChangeSide, &pb.ChangeSide{
		Side: proto.String(side),
		Wave: proto.Int32(1),
	})
}
