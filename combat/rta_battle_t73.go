package combat

// t82：RTA 显式战斗引擎构造（绕过 InitWave 的 PVE 副作用）。
//
// 背景（t75 复核首要阻塞）：NewCombatEngineFromSquad 内部调用 InitWave(battleID)，
// 会按 PVE 配表重建 Enemies，并写入 EnemywaveData 的 LoseCondition/LoseParam、
// Boss 标记与波次信息；RTA 对手是房间 battleList 的真实阵容，不能经过这条路径。
//
// 本构造函数直接初始化双方阵营：
//   - 我方 = self 快照（Side 默认 SidePlayerFor(uid)），进 e.Players；
//   - 对手 = opp 快照（影子机器人对手），进 e.Enemies，Side=SideEnemy；
//   - 不读 PVE 配表、不建波次敌人、不设置 LoseCondition/StoryEventID；
//   - 双方被动都经 AttachPassiveSkills 挂载（该函数遍历 Players 与 Enemies）。
//
// 说明：EnemyAct 只在这条路径的「影子机器人对手」上使用；真人对手出招通道本服未实现，
// 不得据此宣称双真人对战。

import (
	"fmt"
	"time"

	"server/pb"
)

// NewRTACombatEngine 用房间锁定的双方真实阵容构造 RTA 战斗引擎（无 PVE 副作用）。
// 任一方快照为空时返回 nil，调用方不得结算。
func NewRTACombatEngine(sessionID string, battleID int32, uid int32, self, opp *SquadInput) *CombatEngine {
	return newRTACombatEngineWithType(sessionID, battleID, 0, uid, self, opp)
}

// NewRTACombatEngineWithType 构造显式指定 BattleType 的双阵容战斗引擎（供 Arena=6 / GVG=15 等在
// AttachPassiveSkills 与 OnBattleStartPassivesLocked 阶段即获知真实玩法类型）。
func NewRTACombatEngineWithType(sessionID string, battleID, battleType, uid int32, self, opp *SquadInput) *CombatEngine {
	return newRTACombatEngineWithType(sessionID, battleID, battleType, uid, self, opp)
}

// NewRTALiveCombatEngine 构造双人实时 RTA 战斗引擎（BattleType=18，禁用支援与 PVE 波次）。
func NewRTALiveCombatEngine(sessionID string, battleID int32, uid int32, self, opp *SquadInput) *CombatEngine {
	e := newRTACombatEngineWithType(sessionID, battleID, 18, uid, self, opp)
	if e != nil {
		e.ConfigureSupport(nil, 0, 0, 0, false)
	}
	return e
}

func newRTACombatEngineWithType(sessionID string, battleID, battleType, uid int32, self, opp *SquadInput) *CombatEngine {
	if self == nil || len(self.Units) == 0 || opp == nil || len(opp.Units) == 0 {
		return nil
	}
	e := &CombatEngine{
		SessionID:      sessionID,
		BattleID:       battleID,
		BattleType:     battleType,
		UID:            uid,
		playerSide:     SidePlayerFor(uid),
		Wave:           1,
		TotalWave:      1,
		Round:          1,
		CycleRound:     1,
		State:          StateInit,
		Players:        make(map[int32]*CombatFighter, len(self.Units)),
		Enemies:        make(map[int32]*CombatFighter, len(opp.Units)),
		actedThisRound: make(map[string]bool),
		CreatedAt:      time.Now(),
		UpdatedAt:      time.Now(),
		DamageTel:      NewDamageTelemetry(),
	}
	selfSide := self.Side
	if selfSide == "" {
		selfSide = e.playerSide
	} else {
		e.playerSide = selfSide
	}
	placeRTASquadUnits(self.Units, selfSide, e.Players)
	placeRTASquadUnits(opp.Units, SideEnemy, e.Enemies)
	// 被动：一次调用把 Players 与 Enemies 双方都挂齐（t52 唯一权威通道 lvNPassive）。
	e.AttachPassiveSkills()
	e.mu.Lock()
	e.arenaFieldRuleOnInitLocked(battleID)
	e.initTeamProceedingLocked(selfSide)
	e.initTeamProceedingLocked(SideEnemy)
	e.SkillFWInstallLiveBattleLocked()
	e.OnBattleStartPassivesLocked()
	e.mu.Unlock()
	e.RefreshSkillListPb()
	e.logSkillLoadout()
	return e
}

// placeRTASquadUnits 将编队单位按显式站位（1..4）填入阵营表；
// 未指定站位（Position <= 0）、越界或发生冲突时，优先尝试按原切片索引 int32(i+1) 落位，
// 若仍被占用则回退到首个空闲槽位（1..4，再依次递增），既保证稀疏站位（如 1/3/4）与
// 6001 BattleSquad 严格一致，又对所有旧调用方（Position==0）保持逐位向后兼容。
func placeRTASquadUnits(units []*SquadUnitInput, side UnitSide, dst map[int32]*CombatFighter) {
	if len(units) == 0 || dst == nil {
		return
	}
	placed := make([]bool, len(units))
	for i, u := range units {
		if u == nil {
			continue
		}
		if u.Position >= 1 && u.Position <= 4 && dst[u.Position] == nil {
			dst[u.Position] = buildSquadFighter(u, u.Position, side)
			placed[i] = true
		}
	}
	for i, u := range units {
		if u == nil || placed[i] {
			continue
		}
		pos := int32(i + 1)
		if dst[pos] != nil {
			pos = 1
			for dst[pos] != nil {
				pos++
			}
		}
		dst[pos] = buildSquadFighter(u, pos, side)
	}
}

// PlayerSideString 返回引擎内部我方阵营标识。
func (e *CombatEngine) PlayerSideString() string {
	if e == nil {
		return ""
	}
	return string(e.playerSide)
}

// RTAAutoActLocked 在 SkillFWLive 写锁下为任意一方当前行动者自动选招出牌（15s 超时兜底）。
func (e *CombatEngine) RTAAutoActLocked(rt *SkillFWLiveRuntime, key string) *SkillExecutionResult {
	if e == nil || rt == nil {
		return nil
	}
	actor := e.CurrentActor
	if actor == nil || actor.IsDead {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	sk := ChooseSkillFor(actor)
	if sk == nil {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	targetPos := e.enemyAITargetPosLocked(actor, sk)
	actorRef, ok := rt.LiveActorRefLocked(actor)
	if !ok {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	if key == "" {
		key = fmt.Sprintf("rta-auto:%s:r%d", rt.ActionCastKeyForActorLocked(actorRef), e.Round)
	}
	return e.SkillFWExecuteCastForActorLocked(key, actor.ID, actorRef, sk.SkillPos, targetPos, nil, false, false, nil)
}
