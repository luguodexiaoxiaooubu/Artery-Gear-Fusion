package combat

import (
	"log"
	"math"

	"server/config"
)

// 总力作战（WorldBoss）Boss 狂暴校准与防永动熔断（标准平衡档，2026-12-04 用户确认）。
//
// 依据配表与同游狂暴被动锚点（EnemywaveData loseConditionS=5, loseParamS=[6]；
// Skilloverview 115000016 / 15016467..88 / 15016677..98；兄弟狂暴 115000015 / 115000021..36）：
//   - 时钟：在场任意角色回合结束（field-turn-end）每 5 回合叠加 1 层（反制无限推条永动）；
//   - 全 9 Boss 每层：攻击 +10%（100‰）、速度 +5%（50‰）；
//   - 海妖 / 燕子（115000016）每层额外：受行动条降低效果减少 5%（上限 100% / 1000‰）；
//   - 二段「技能强化」（满 10 层，仅凤凰 15016677..98 与燕子 15016467..88）：伤害 ×1.50 + 无视 30% 防御；
//   - 三段「极限狂暴」（满 15 层，全部 9 Boss）：伤害 ×2.50 + 无视 50% 防御（取代二段，不连乘），
//     第 16 层起攻击每层增量翻倍至 +20%（200‰）；
//   - 跨血条保留（P1->P2->P3 changeTarget 保留层数与场回合计数）；
//   - 换队清零（SwapWorldBossPlayerTeam 清空层数/计数/熔断态）；
//   - loseConditionS==5 单队满 120 场上回合防永动熔断：判定本队全灭触发接力或结算。

const (
	wbEnrageDerivedTag             = "wb:enrage"
	wbEnragePeriodFieldTurns int32 = 5
	wbEnrageStage2Stacks     int32 = 10
	wbEnrageStage3Stacks     int32 = 15
	wbEnrageFuseFieldTurns   int32 = 120

	wbEnrageAtkPermillePerStack       int32   = 100
	wbEnrageStage3AtkPermillePerStack int32   = 200
	wbEnrageSpdPermillePerStack       int32   = 50
	wbEnrageKnockReducePctPerStack    int32   = 5
	wbEnrageStage2DamageAmp           float64 = 1.50
	wbEnrageStage2DefPierceFrac       float64 = 0.30
	wbEnrageStage3DamageAmp           float64 = 2.50
	wbEnrageStage3DefPierceFrac       float64 = 0.50

	wbEnrageCommonPassiveID int32 = 115000016

	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-01:
	// Server Boss waves (160000001..160000006: Centaur P1-P3 & Madoka/Uncrowned P1-P3)
	// have LoseConditionS==0 with 11-phase changeTarget chains ending in terminal selfLoop
	// (40000001..40000210 / 50000001..50000210); share the approved 120-field-turn fuse.
	serverBossWaveIDMin  int32 = 160000001
	serverBossWaveIDMax  int32 = 160000006
	wbEnrageTierStepStks int32 = 4
)

func isServerBossWaveID(waveID int32) bool {
	return waveID >= serverBossWaveIDMin && waveID <= serverBossWaveIDMax
}

func isServerBossEnemyID(enemyID int32) bool {
	return (enemyID >= 40000001 && enemyID <= 40000011) ||
		(enemyID >= 40000100 && enemyID <= 40000110) ||
		(enemyID >= 40000200 && enemyID <= 40000210) ||
		(enemyID >= 50000001 && enemyID <= 50000011) ||
		(enemyID >= 50000100 && enemyID <= 50000110) ||
		(enemyID >= 50000200 && enemyID <= 50000210)
}

func (e *CombatEngine) currentEnemyWaveIDLocked() int32 {
	if e == nil || e.BattleID <= 0 {
		return 0
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return 0
	}
	bCfg, ok := cfgMgr.GetBattle(e.BattleID)
	if !ok || bCfg == nil || len(bCfg.EnemyWave) == 0 {
		return 0
	}
	idx := int(e.Wave) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(bCfg.EnemyWave) {
		idx = len(bCfg.EnemyWave) - 1
	}
	return bCfg.EnemyWave[idx]
}

// isServerBossFuseEligibleLocked returns true when the current battle is a Server Boss
// encounter (waves 160000001..160000006, enemies 40000001..50000210, or any LoseConditionS==0
// living enemy whose changeTarget chain terminates in a selfLoop changeTarget==id).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-01.
func (e *CombatEngine) isServerBossFuseEligibleLocked() bool {
	if e == nil || e.passivesDisabled || e.LoseConditionS != 0 {
		return false
	}
	if isServerBossWaveID(e.currentEnemyWaveIDLocked()) {
		return true
	}
	for _, pos := range combatPositions() {
		foe := e.Enemies[pos]
		if foe == nil || foe.IsDead {
			continue
		}
		if isServerBossEnemyID(foe.ID) || enemyChainHasTerminalSelfLoop(foe) {
			return true
		}
	}
	return false
}

// wbLoseParamSMaxTierLocked consumes EnemywaveData.loseParamS ([6] on all 10 World Boss
// LoseConditionS==5 waves) as the configured max-enrage tier/phase metadata without altering
// the approved 120-field-turn fuse threshold.
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-03.
func (e *CombatEngine) wbLoseParamSMaxTierLocked() int32 {
	if e == nil || e.LoseConditionS != 5 {
		return 0
	}
	if len(e.LoseParamS) > 0 && e.LoseParamS[0] > 0 {
		return e.LoseParamS[0]
	}
	return 0
}

// wbEnrageTierLocked computes the current World Boss enrage/phase tier within [0, maxTier]
// driven by EnemywaveData.loseParamS ([6]).
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-03.
func (e *CombatEngine) wbEnrageTierLocked() int32 {
	maxTier := e.wbLoseParamSMaxTierLocked()
	if maxTier <= 0 {
		return 0
	}
	tier := e.wbEnrageStacks / wbEnrageTierStepStks
	for _, pos := range combatPositions() {
		if foe := e.Enemies[pos]; foe != nil && !foe.IsDead && foe.Life > 1 {
			if lifeTier := foe.Life - 1; lifeTier > tier {
				tier = lifeTier
			}
		}
	}
	if tier > maxTier {
		tier = maxTier
	}
	if tier < 0 {
		tier = 0
	}
	return tier
}

// WorldBossLoseParamSTier returns the current and configured max tier from EnemywaveData.loseParamS
// (thread-safe read accessor for diagnostics and verification).
func (e *CombatEngine) WorldBossLoseParamSTier() (tier, maxTier int32) {
	if e == nil {
		return 0, 0
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.wbEnrageTierLocked(), e.wbLoseParamSMaxTierLocked()
}

func isWorldBossPhoenixEnragePassiveID(id int32) bool {
	switch id {
	case 15016677, 15016678, 15016687, 15016688, 15016697, 15016698:
		return true
	default:
		return false
	}
}

func isWorldBossSwallowSkillEnhancePassiveID(id int32) bool {
	switch id {
	case 15016467, 15016468, 15016477, 15016478, 15016487, 15016488:
		return true
	default:
		return false
	}
}

func wbEnrageProfileForFighterLocked(f *CombatFighter) (hasEnrage, hasKnockReduce, hasStage2 bool) {
	if f == nil || f.IsDead || f.Side != SideEnemy {
		return false, false, false
	}
	var swallowEnhance bool
	for _, sk := range f.Skills {
		if sk == nil {
			continue
		}
		if sk.OverviewID == wbEnrageCommonPassiveID {
			hasEnrage = true
			hasKnockReduce = true
		} else if isWorldBossPhoenixEnragePassiveID(sk.OverviewID) {
			hasEnrage = true
			hasStage2 = true
		} else if isWorldBossSwallowSkillEnhancePassiveID(sk.OverviewID) {
			swallowEnhance = true
		}
	}
	if !hasEnrage {
		return false, false, false
	}
	if swallowEnhance {
		hasStage2 = true
	}
	return true, hasKnockReduce, hasStage2
}

func (e *CombatEngine) wbEnrageHasActiveBossLocked() bool {
	if e == nil || e.passivesDisabled {
		return false
	}
	for _, pos := range combatPositions() {
		if ok, _, _ := wbEnrageProfileForFighterLocked(e.Enemies[pos]); ok {
			return true
		}
	}
	return false
}

func (e *CombatEngine) wbEnrageSyncBossLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	if e == nil || e.passivesDisabled || e.wbEnrageStacks <= 0 {
		wbDropDerivedTagLocked(f, wbEnrageDerivedTag)
		return
	}
	hasEnrage, hasKnockReduce, _ := wbEnrageProfileForFighterLocked(f)
	if !hasEnrage {
		wbDropDerivedTagLocked(f, wbEnrageDerivedTag)
		return
	}
	stacks := e.wbEnrageStacks
	atkPermille := stacks * wbEnrageAtkPermillePerStack
	if stacks > wbEnrageStage3Stacks {
		atkPermille = wbEnrageStage3Stacks*wbEnrageAtkPermillePerStack +
			(stacks-wbEnrageStage3Stacks)*wbEnrageStage3AtkPermillePerStack
	}
	spdPermille := stacks * wbEnrageSpdPermillePerStack
	mods := []AttrModifier{
		{Enum: config.BuffAttrAtkVary, Value: atkPermille},
		{Enum: config.BuffAttrSpdVary, Value: spdPermille},
	}
	if hasKnockReduce {
		knock := stacks * wbEnrageKnockReducePctPerStack
		if knock > 100 {
			knock = 100
		}
		mods = append(mods, AttrModifier{Enum: SkillAllAttrGaugeKnockReduce, Value: knock})
	}
	wbSetDerivedTagLocked(f, wbEnrageDerivedTag, mods)
}

func (e *CombatEngine) wbEnrageSyncAllEnemiesLocked() {
	if e == nil {
		return
	}
	for _, pos := range combatPositions() {
		if foe := e.Enemies[pos]; foe != nil {
			e.wbEnrageSyncBossLocked(foe)
		}
	}
}

func (e *CombatEngine) wbEnrageOnResetLocked() {
	if e == nil {
		return
	}
	e.wbEnrageFieldTurns = 0
	e.wbEnrageStacks = 0
	e.wbEnrageLastTurnID = 0
	e.wbEnrageFuseTriggered = false
	for _, pos := range combatPositions() {
		if foe := e.Enemies[pos]; foe != nil {
			wbDropDerivedTagLocked(foe, wbEnrageDerivedTag)
		}
	}
}

func (e *CombatEngine) wbEnrageOnTeamSwapLocked() {
	e.wbEnrageOnResetLocked()
}

func (e *CombatEngine) wbEnrageOnFieldTurnEndLocked(actor *CombatFighter) {
	if e == nil || e.passivesDisabled || actor == nil {
		return
	}
	if e.roundStartTurnID > 0 {
		if e.wbEnrageLastTurnID == e.roundStartTurnID {
			return
		}
		e.wbEnrageLastTurnID = e.roundStartTurnID
	}
	hasBoss := e.wbEnrageHasActiveBossLocked()
	hasServerBossFuse := e.isServerBossFuseEligibleLocked()
	if !hasBoss && e.LoseConditionS != 5 && !hasServerBossFuse {
		return
	}
	e.wbEnrageFieldTurns++
	if hasBoss {
		if newStacks := e.wbEnrageFieldTurns / wbEnragePeriodFieldTurns; newStacks != e.wbEnrageStacks {
			e.wbEnrageStacks = newStacks
		}
		e.wbEnrageSyncAllEnemiesLocked()
	}
	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-01 & HOLD-CFG-03:
	// Apply the user-approved 120-field-turn fuse to both World Boss (LoseConditionS==5)
	// and Server Boss terminal selfLoop waves (160000001..160000006 / 40000001..50000210),
	// and record EnemywaveData.loseParamS ([6]) phase/enrage tier metadata.
	fuseEligible := e.LoseConditionS == 5 || hasServerBossFuse
	if fuseEligible && e.wbEnrageFieldTurns >= wbEnrageFuseFieldTurns && !e.wbEnrageFuseTriggered {
		e.wbEnrageFuseTriggered = true
		killed := 0
		for _, pos := range combatPositions() {
			p := e.Players[pos]
			if p == nil || p.IsDead {
				continue
			}
			p.HP = 0
			p.Shield = 0
			p.ShieldBuffBacked = 0
			p.IsDead = true
			killed++
		}
		tier, maxTier := e.wbEnrageTierLocked(), e.wbLoseParamSMaxTierLocked()
		fuseKind := "WorldBoss"
		if hasServerBossFuse && e.LoseConditionS != 5 {
			fuseKind = "ServerBoss"
		}
		log.Printf("[COMBAT] %s 单队 %d 场上回合熔断触发 battleId=%d waveId=%d killed=%d stacks=%d loseParamSTier=%d/%d",
			fuseKind, wbEnrageFuseFieldTurns, e.BattleID, e.currentEnemyWaveIDLocked(), killed, e.wbEnrageStacks, tier, maxTier)
	}
}

func (e *CombatEngine) wbEnragePiercedDefLocked(actor *CombatFighter, eDef int32) int32 {
	if e == nil || e.passivesDisabled || eDef <= 0 || actor == nil || actor.IsDead || actor.Side != SideEnemy {
		return eDef
	}
	hasEnrage, _, hasStage2 := wbEnrageProfileForFighterLocked(actor)
	if !hasEnrage {
		return eDef
	}
	var pierceFrac float64
	switch {
	case e.wbEnrageStacks >= wbEnrageStage3Stacks:
		pierceFrac = wbEnrageStage3DefPierceFrac
	case hasStage2 && e.wbEnrageStacks >= wbEnrageStage2Stacks:
		pierceFrac = wbEnrageStage2DefPierceFrac
	default:
		return eDef
	}
	pierced := int32(math.Round(float64(eDef) * (1.0 - pierceFrac)))
	if pierced < 0 {
		return 0
	}
	return pierced
}

func (e *CombatEngine) wbEnrageDamageAmpLocked(actor *CombatFighter) float64 {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || actor.Side != SideEnemy {
		return 1.0
	}
	hasEnrage, _, hasStage2 := wbEnrageProfileForFighterLocked(actor)
	if !hasEnrage {
		return 1.0
	}
	if e.wbEnrageStacks >= wbEnrageStage3Stacks {
		return wbEnrageStage3DamageAmp
	}
	if hasStage2 && e.wbEnrageStacks >= wbEnrageStage2Stacks {
		return wbEnrageStage2DamageAmp
	}
	return 1.0
}
