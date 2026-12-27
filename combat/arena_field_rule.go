package combat

import (
	"math"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"
)

// Arena & RTA field rules:
//   - Arena Air-Strike (BattleData[23999999].fieldRule=[1], CombatdiceData 1..14 "空袭反制")
//   - RTA Battle Frenzy (BattleData[23999997].fieldRule=[10101]/fieldRuleB=[10101], CombatdiceData 10101..10111;
//                        BattleData[23999992].fieldRule=[10200]/fieldRuleB=[10200], CombatdiceData 10200..10211)
//   - Arena Season Weather 1..6 (BattleData[23999995..23999989]):
//       * 20/35   (23999995) 力场干预: single-target +21.6%, reinforced MaxHP% airstrike (21..34: 3%..50%)
//       * 40/55   (23999994) 力场增强: vs debuffed target +20% dmg, post-attack +10% (+10% if all foes debuffed) gauge, reinforced airstrike (41..54)
//       * 60/75   (23999993) 力场修正: evasion -25%, Turn 1 start & every 3rd turn end self <回避率上升> 1t, deflected dmg +20%, single-target counter -21.6%, reinforced airstrike (61..74)
//       * 80/95   (23999991) 体能强击: +30% counter rate, counter dmg -35%, reinforced airstrike (81..94)
//       * 100/115 (23999990) 潜能激发: turn-end +1% gauge per 10 CP, pierced attack reduces attacker ATK by 30% for this hit, reinforced airstrike (101..114)
//       * 120/130 (23999989) 终点制裁: stages 120..129 / 130..139 (roundCount 6,6,6,6,6,6,5,5,5,3), deals 12%..39% MaxHP to attackers AND 12%..39% current HP to defenders.
//
// Official config & client evidence:
//   - client_dump/configs_lua/CombatdiceData_Xls.lua:5-146
//   - work/device_lua_all/I18nData_Xls_3.lua:11581-11816
//   - work/device_lua_all/CombatDataManager.lua:150-156 & CombatMainController.lua:864-900 (6016 Combatdicelist -> playerdice/enemydice)
//   - work/device_lua_all/UICombatCtrl.lua:640-655 (RefreshDiceInfo)

const (
	arenaBattleIDDefault    int32 = 23999999
	arenaAirStrikeRuleID    int32 = 1
	arenaAirStrikeMaxStage  int32 = 14
	arenaAirStrikeEffBase   int32 = 51503150 // 51503151..51503164 (BuffeffectData beInfluence=2, beAddEffect=7820054)
	arenaWeather60EvasionID int32 = 50049311 // BuffstateData_Xls.lua:1078 bsType=1, bsInfluence=15, buffItemShow=50999015 ("回避率上升50%")

	rtaBattleID10101 int32 = 23999997
	rtaBattleID10200 int32 = 23999992

	arenaWeatherBattleID20  int32 = 23999995
	arenaWeatherBattleID40  int32 = 23999994
	arenaWeatherBattleID60  int32 = 23999993
	arenaWeatherBattleID80  int32 = 23999991
	arenaWeatherBattleID100 int32 = 23999990
	arenaWeatherBattleID120 int32 = 23999989

	rtaFrenzyRule10101    int32 = 10101
	rtaFrenzyRule10200    int32 = 10200
	rtaFrenzyMaxStage     int32 = 11
	arenaWeatherRule20    int32 = 20
	arenaWeatherRule40    int32 = 40
	arenaWeatherRule60    int32 = 60
	arenaWeatherRule80    int32 = 80
	arenaWeatherRule100   int32 = 100
	arenaWeatherRule120   int32 = 120
	arenaWeather120Stages int32 = 10

	arenaWeatherHoldCD int32 = 999

	arenaDerivedTagFieldRule = "arena:field:rule"
)

type arenaFieldRuleKind uint8

const (
	arenaRuleKindNone arenaFieldRuleKind = iota
	arenaRuleKindAirStrike
	arenaRuleKindRTAFrenzy10101
	arenaRuleKindRTAFrenzy10200
	arenaRuleKindWeather20
	arenaRuleKindWeather40
	arenaRuleKindWeather60
	arenaRuleKindWeather80
	arenaRuleKindWeather100
	arenaRuleKindWeather120
)

type arenaFieldRuleExtState struct {
	kind            arenaFieldRuleKind
	baseRuleA       int32 // primary dice base (10101, 10200, 20, 40, 60, 80, 100, 120)
	baseRuleB       int32 // enemy dice base (10101, 10200, 35, 55, 75, 95, 115, 130)
	started         bool
	justFired       bool
	stage           int32 // 0 = Turn 1 intro banner (10200, Weather 20..100); 1..N = active stage
	cd              int32
	lastTurnID      uint64
	lastActor       *CombatFighter
	lastActorTurnID uint64
	turnEnds        map[actorPosKey]int32
	lastTurnEndID   map[actorPosKey]uint64
	weather60Inited bool
}

type arenaAirStrikeStageSpec struct {
	roundCount int32
	damage     int32
}

// Indexed by stage (1..14). Values match CombatdiceData_Xls[1..14] and I18nData_Xls_3.lua:11581-11593.
var arenaAirStrikeStages = [arenaAirStrikeMaxStage + 1]arenaAirStrikeStageSpec{
	{},
	{roundCount: 15, damage: 400},
	{roundCount: 12, damage: 600},
	{roundCount: 10, damage: 800},
	{roundCount: 8, damage: 1000},
	{roundCount: 7, damage: 1200},
	{roundCount: 6, damage: 1400},
	{roundCount: 5, damage: 1600},
	{roundCount: 5, damage: 1800},
	{roundCount: 4, damage: 2200},
	{roundCount: 4, damage: 2600},
	{roundCount: 3, damage: 3000},
	{roundCount: 3, damage: 3600},
	{roundCount: 2, damage: 4200},
	{roundCount: 2, damage: 4200},
}

// Reinforced Arena Weather airstrike stages (1..14) for 21..34, 41..54, 61..74, 81..94, 101..114.
// Source: CombatdiceData_Xls.lua:20-101 & I18nData_Xls_3.lua:11632-11645,11664-11677,11696-11709,11726-11739,11768-11781.
type arenaWeatherStrikeStageSpec struct {
	roundCount int32
	maxHPPct   int32
}

var arenaWeatherStrikeStages = [arenaAirStrikeMaxStage + 1]arenaWeatherStrikeStageSpec{
	{},
	{roundCount: 14, maxHPPct: 3},
	{roundCount: 12, maxHPPct: 3},
	{roundCount: 10, maxHPPct: 6},
	{roundCount: 8, maxHPPct: 6},
	{roundCount: 7, maxHPPct: 9},
	{roundCount: 6, maxHPPct: 12},
	{roundCount: 5, maxHPPct: 15},
	{roundCount: 5, maxHPPct: 20},
	{roundCount: 4, maxHPPct: 25},
	{roundCount: 4, maxHPPct: 30},
	{roundCount: 3, maxHPPct: 35},
	{roundCount: 3, maxHPPct: 40},
	{roundCount: 2, maxHPPct: 45},
	{roundCount: 2, maxHPPct: 50},
}

// Arena Weather 120/130 "终点制裁" stages (1..10 -> dice 120..129 / 130..139).
// Source: CombatdiceData_Xls.lua:104-123 & I18nData_Xls_3.lua:11807-11816.
var arenaWeather120StageSpecs = [arenaWeather120Stages + 1]arenaWeatherStrikeStageSpec{
	{},
	{roundCount: 6, maxHPPct: 12},
	{roundCount: 6, maxHPPct: 15},
	{roundCount: 6, maxHPPct: 18},
	{roundCount: 6, maxHPPct: 21},
	{roundCount: 6, maxHPPct: 24},
	{roundCount: 6, maxHPPct: 27},
	{roundCount: 5, maxHPPct: 30},
	{roundCount: 5, maxHPPct: 33},
	{roundCount: 5, maxHPPct: 36},
	{roundCount: 3, maxHPPct: 39},
}

// RTA Battle Frenzy stages (1..11 -> dice 10101..10111 / 10201..10211).
// Source: CombatdiceData_Xls.lua:124-146 & I18nData_Xls_3.lua:11605-11615,11755-11765.
type rtaFrenzyStageSpec struct {
	roundCount  int32
	dmgPct      int32 // 技能伤害提高 N%
	hitPct      int32 // 命中率提高 N%
	accPct      int32 // 状态命中提高 N%
	healDownPct int32 // 受治疗量降低 N%
}

var rtaFrenzyStageSpecs = [rtaFrenzyMaxStage + 1]rtaFrenzyStageSpec{
	{},
	{roundCount: 12, dmgPct: 0, hitPct: 0, accPct: 0, healDownPct: 0},
	{roundCount: 12, dmgPct: 10, hitPct: 10, accPct: 10, healDownPct: 5},
	{roundCount: 12, dmgPct: 20, hitPct: 20, accPct: 20, healDownPct: 10},
	{roundCount: 12, dmgPct: 30, hitPct: 30, accPct: 30, healDownPct: 15},
	{roundCount: 12, dmgPct: 40, hitPct: 40, accPct: 40, healDownPct: 20},
	{roundCount: 12, dmgPct: 50, hitPct: 50, accPct: 50, healDownPct: 30},
	{roundCount: 12, dmgPct: 60, hitPct: 60, accPct: 60, healDownPct: 40},
	{roundCount: 12, dmgPct: 80, hitPct: 70, accPct: 70, healDownPct: 50},
	{roundCount: 12, dmgPct: 100, hitPct: 80, accPct: 80, healDownPct: 60},
	{roundCount: 12, dmgPct: 120, hitPct: 90, accPct: 90, healDownPct: 80},
	{roundCount: 1, dmgPct: 200, hitPct: 100, accPct: 100, healDownPct: 100},
}

func isRTAFrenzyRuleKind(k arenaFieldRuleKind) bool {
	return k == arenaRuleKindRTAFrenzy10101 || k == arenaRuleKindRTAFrenzy10200
}

func isArenaReinforcedWeatherKind(k arenaFieldRuleKind) bool {
	switch k {
	case arenaRuleKindWeather20, arenaRuleKindWeather40, arenaRuleKindWeather60,
		arenaRuleKindWeather80, arenaRuleKindWeather100:
		return true
	default:
		return false
	}
}

func resolveArenaFieldRuleSpec(battleID int32) (kind arenaFieldRuleKind, baseA, baseB int32) {
	classify := func(a, b int32) (arenaFieldRuleKind, int32, int32) {
		switch a {
		case arenaAirStrikeRuleID:
			return arenaRuleKindAirStrike, arenaAirStrikeRuleID, 0
		case rtaFrenzyRule10101:
			if b <= 0 {
				b = rtaFrenzyRule10101
			}
			return arenaRuleKindRTAFrenzy10101, rtaFrenzyRule10101, b
		case rtaFrenzyRule10200:
			if b <= 0 {
				b = rtaFrenzyRule10200
			}
			return arenaRuleKindRTAFrenzy10200, rtaFrenzyRule10200, b
		case arenaWeatherRule20:
			if b <= 0 {
				b = 35
			}
			return arenaRuleKindWeather20, 20, b
		case arenaWeatherRule40:
			if b <= 0 {
				b = 55
			}
			return arenaRuleKindWeather40, 40, b
		case arenaWeatherRule60:
			if b <= 0 {
				b = 75
			}
			return arenaRuleKindWeather60, 60, b
		case arenaWeatherRule80:
			if b <= 0 {
				b = 95
			}
			return arenaRuleKindWeather80, 80, b
		case arenaWeatherRule100:
			if b <= 0 {
				b = 115
			}
			return arenaRuleKindWeather100, 100, b
		case arenaWeatherRule120:
			if b <= 0 {
				b = 130
			}
			return arenaRuleKindWeather120, 120, b
		}
		return arenaRuleKindNone, 0, 0
	}

	if battleID > 0 {
		if mgr := config.GetConfigManager(); mgr != nil {
			if bCfg, ok := mgr.GetBattle(battleID); ok && bCfg != nil && len(bCfg.FieldRule) > 0 {
				var bFirst int32
				if len(bCfg.FieldRuleB) > 0 {
					bFirst = bCfg.FieldRuleB[0]
				}
				for _, id := range bCfg.FieldRule {
					if k, a, b := classify(id, bFirst); k != arenaRuleKindNone {
						return k, a, b
					}
				}
			}
		}
	}

	// Authoritative battleID fallbacks for bare unit tests without ConfigManager loaded.
	switch battleID {
	case arenaBattleIDDefault:
		return arenaRuleKindAirStrike, arenaAirStrikeRuleID, 0
	case rtaBattleID10101:
		return arenaRuleKindRTAFrenzy10101, rtaFrenzyRule10101, rtaFrenzyRule10101
	case rtaBattleID10200:
		return arenaRuleKindRTAFrenzy10200, rtaFrenzyRule10200, rtaFrenzyRule10200
	case arenaWeatherBattleID20:
		return arenaRuleKindWeather20, 20, 35
	case arenaWeatherBattleID40:
		return arenaRuleKindWeather40, 40, 55
	case arenaWeatherBattleID60:
		return arenaRuleKindWeather60, 60, 75
	case arenaWeatherBattleID80:
		return arenaRuleKindWeather80, 80, 95
	case arenaWeatherBattleID100:
		return arenaRuleKindWeather100, 100, 115
	case arenaWeatherBattleID120:
		return arenaRuleKindWeather120, 120, 130
	}
	return arenaRuleKindNone, 0, 0
}

func isArenaAirStrikeBattle(battleID int32) bool {
	k, _, _ := resolveArenaFieldRuleSpec(battleID)
	return k == arenaRuleKindAirStrike
}

func combatDiceRoundCount(diceID, fallback int32) int32 {
	if diceID > 0 {
		if mgr := config.GetConfigManager(); mgr != nil {
			if cfg, ok := mgr.GetCombatDice(diceID); ok && cfg != nil && cfg.RoundCount > 0 {
				return cfg.RoundCount
			}
		}
	}
	return fallback
}

func arenaDiceRoundCountForStage(stage int32) int32 {
	if stage < 1 {
		stage = 1
	}
	if stage > arenaAirStrikeMaxStage {
		stage = arenaAirStrikeMaxStage
	}
	return combatDiceRoundCount(stage, arenaAirStrikeStages[stage].roundCount)
}

func arenaDiceDamageForStage(stage int32) int32 {
	if stage < 1 {
		stage = 1
	}
	if stage > arenaAirStrikeMaxStage {
		stage = arenaAirStrikeMaxStage
	}
	return arenaAirStrikeStages[stage].damage
}

func arenaWeatherStrikeRoundCountForStage(baseA, stage int32) int32 {
	if stage < 1 {
		stage = 1
	}
	if stage > arenaAirStrikeMaxStage {
		stage = arenaAirStrikeMaxStage
	}
	return combatDiceRoundCount(baseA+stage, arenaWeatherStrikeStages[stage].roundCount)
}

func arenaWeather120RoundCountForStage(stage int32) int32 {
	if stage < 1 {
		stage = 1
	}
	if stage > arenaWeather120Stages {
		stage = arenaWeather120Stages
	}
	return combatDiceRoundCount(arenaWeatherRule120+stage-1, arenaWeather120StageSpecs[stage].roundCount)
}

func rtaFrenzyRoundCountForStage(kind arenaFieldRuleKind, stage int32) int32 {
	if stage < 1 {
		stage = 1
	}
	if stage > rtaFrenzyMaxStage {
		stage = rtaFrenzyMaxStage
	}
	base := rtaFrenzyRule10101
	if kind == arenaRuleKindRTAFrenzy10200 {
		base = rtaFrenzyRule10200 + 1 // 10201..10211
	}
	return combatDiceRoundCount(base+stage-1, rtaFrenzyStageSpecs[stage].roundCount)
}

func (e *CombatEngine) arenaFieldRuleOnInitLocked(battleID int32) {
	if e == nil {
		return
	}
	e.arenaDiceInited = true
	e.arenaDiceActive = false
	e.arenaDiceStage = 0
	e.arenaDiceCD = 0
	e.arenaDiceStarted = false
	e.arenaDiceJustFired = false
	e.arenaDiceLastTurnID = 0
	e.fieldRuleExt = nil
	if e.passivesDisabled {
		return
	}

	kind, baseA, baseB := resolveArenaFieldRuleSpec(battleID)
	if kind == arenaRuleKindNone {
		return
	}
	// SuppressesArenaFieldRule (RTA Live BattleType=18) suppresses Arena airstrike & Arena season weather,
	// while ALLOWING RTA Battle Frenzy (10101 / 10200) to operate on RTA Live battles.
	if !isRTAFrenzyRuleKind(kind) && e.modePolicy().SuppressesArenaFieldRule {
		return
	}

	if kind == arenaRuleKindAirStrike {
		e.arenaDiceActive = true
		e.arenaDiceStage = 1
		e.arenaDiceCD = arenaDiceRoundCountForStage(1)
		return
	}

	ext := &arenaFieldRuleExtState{
		kind:          kind,
		baseRuleA:     baseA,
		baseRuleB:     baseB,
		turnEnds:      make(map[actorPosKey]int32, 8),
		lastTurnEndID: make(map[actorPosKey]uint64, 8),
	}
	switch {
	case kind == arenaRuleKindRTAFrenzy10101:
		ext.stage = 1
		ext.cd = rtaFrenzyRoundCountForStage(kind, 1)
	case kind == arenaRuleKindRTAFrenzy10200:
		ext.stage = 0
		ext.cd = 0
	case isArenaReinforcedWeatherKind(kind):
		ext.stage = 0
		ext.cd = 0
	case kind == arenaRuleKindWeather120:
		ext.stage = 1
		ext.cd = arenaWeather120RoundCountForStage(1)
	}
	e.fieldRuleExt = ext
	e.arenaFieldRuleSyncAllLocked()
}

func (e *CombatEngine) ensureArenaFieldRuleInitLocked() {
	if e == nil || e.arenaDiceInited {
		return
	}
	e.arenaFieldRuleOnInitLocked(e.BattleID)
}

func (e *CombatEngine) activeExtFieldRuleLocked() *arenaFieldRuleExtState {
	if e == nil || e.passivesDisabled {
		return nil
	}
	e.ensureArenaFieldRuleInitLocked()
	ext := e.fieldRuleExt
	if ext == nil || ext.kind == arenaRuleKindNone {
		return nil
	}
	if !isRTAFrenzyRuleKind(ext.kind) && e.modePolicy().SuppressesArenaFieldRule {
		return nil
	}
	return ext
}

// arenaFieldRuleSyncAllLocked synchronizes battle-wide field rule stat modifiers
// onto both Players and Enemies via SkillAllDerived (deterministic 1..4 iteration).
func (e *CombatEngine) arenaFieldRuleSyncAllLocked() {
	if e == nil {
		return
	}
	var mods []AttrModifier
	ext := e.fieldRuleExt
	if ext != nil && !e.passivesDisabled && (isRTAFrenzyRuleKind(ext.kind) || !e.modePolicy().SuppressesArenaFieldRule) {
		switch {
		case isRTAFrenzyRuleKind(ext.kind):
			st := ext.stage
			if st >= 1 {
				if st > rtaFrenzyMaxStage {
					st = rtaFrenzyMaxStage
				}
				spec := rtaFrenzyStageSpecs[st]
				if spec.hitPct > 0 {
					mods = append(mods, AttrModifier{Enum: config.BuffAttrHitRate, Value: spec.hitPct * 10})
				}
				if spec.accPct > 0 {
					mods = append(mods, AttrModifier{Enum: config.BuffAttrAcc, Value: spec.accPct * 10})
				}
				if spec.healDownPct > 0 {
					mods = append(mods, AttrModifier{Enum: config.BuffAttrHealReceived, Value: -spec.healDownPct * 10})
				}
			}
		case ext.kind == arenaRuleKindWeather80:
			// 体能强击: 双方角色获得 30% 反击概率 (万分比 3000, 同 worldboss_field_rule.go:250)
			mods = append(mods, AttrModifier{Enum: config.BuffAttrCounter, Value: 3000})
		}
	}
	for _, pos := range combatPositions() {
		if f := e.Players[pos]; f != nil {
			wbSetDerivedTagLocked(f, arenaDerivedTagFieldRule, mods)
		}
		if f := e.Enemies[pos]; f != nil {
			wbSetDerivedTagLocked(f, arenaDerivedTagFieldRule, mods)
		}
	}
}

// arenaFieldRuleOnTurnStartLocked advances the active Arena/RTA field rule once per
// turn start (inside selectActorWithExtraLocked's boundary settlement block).
func (e *CombatEngine) arenaFieldRuleOnTurnStartLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	e.ensureArenaFieldRuleInitLocked()

	// Legacy Arena Air-Strike (BattleData[23999999].fieldRule=[1])
	if e.arenaDiceActive {
		if e.modePolicy().SuppressesArenaFieldRule {
			return
		}
		if e.roundStartTurnID > 0 {
			if e.arenaDiceLastTurnID == e.roundStartTurnID {
				return
			}
			e.arenaDiceLastTurnID = e.roundStartTurnID
		}
		if !e.arenaDiceStarted {
			e.arenaDiceStarted = true
			if e.arenaDiceStage < 1 {
				e.arenaDiceStage = 1
			}
			if e.arenaDiceCD <= 0 {
				e.arenaDiceCD = arenaDiceRoundCountForStage(e.arenaDiceStage)
			}
			e.arenaDiceJustFired = false
			return
		}
		if e.arenaDiceJustFired {
			e.arenaDiceJustFired = false
			if e.arenaDiceStage < arenaAirStrikeMaxStage {
				e.arenaDiceStage++
			}
			nextCD := arenaDiceRoundCountForStage(e.arenaDiceStage) - 1
			if nextCD < 1 {
				nextCD = 1
			}
			e.arenaDiceCD = nextCD
			return
		}
		e.arenaDiceCD--
		if e.arenaDiceCD <= 0 {
			e.arenaDiceCD = 0
			e.arenaDiceJustFired = true
			e.applyArenaAirStrikeDamageLocked()
		}
		return
	}

	// Extended Arena Season Weather & RTA Battle Frenzy
	ext := e.activeExtFieldRuleLocked()
	if ext == nil {
		return
	}
	if e.roundStartTurnID > 0 {
		if ext.lastTurnID == e.roundStartTurnID {
			return
		}
		ext.lastTurnID = e.roundStartTurnID
	}

	// Fallback turn-end settlement for Weather 60 / Weather 100 when the previous actor's
	// turn ended without executing a normal cast (e.g. stunned/skipped/special-only).
	if prev := ext.lastActor; prev != nil && !(e.currentTurnIsExtra && prev == e.CurrentActor) {
		e.settleExtFieldRuleTurnEndLocked(ext, prev, ext.lastActorTurnID, nil)
	}
	ext.lastActor = e.CurrentActor
	ext.lastActorTurnID = e.roundStartTurnID

	switch {
	case ext.kind == arenaRuleKindRTAFrenzy10101:
		e.advanceRTAFrenzy10101Locked(ext)
	case ext.kind == arenaRuleKindRTAFrenzy10200:
		e.advanceRTAFrenzy10200Locked(ext)
	case isArenaReinforcedWeatherKind(ext.kind):
		e.advanceArenaReinforcedWeatherLocked(ext)
	case ext.kind == arenaRuleKindWeather120:
		e.advanceArenaWeather120Locked(ext)
	}
	e.arenaFieldRuleSyncAllLocked()
}

func (e *CombatEngine) advanceRTAFrenzy10101Locked(ext *arenaFieldRuleExtState) {
	if !ext.started {
		ext.started = true
		if ext.stage < 1 {
			ext.stage = 1
		}
		if ext.cd <= 0 {
			ext.cd = rtaFrenzyRoundCountForStage(ext.kind, ext.stage)
		}
		ext.justFired = false
		return
	}
	if ext.stage >= rtaFrenzyMaxStage {
		ext.stage = rtaFrenzyMaxStage
		ext.cd = 0
		ext.justFired = false
		return
	}
	if ext.justFired {
		ext.justFired = false
		nextCD := rtaFrenzyRoundCountForStage(ext.kind, ext.stage) - 1
		if nextCD < 1 {
			nextCD = 1
		}
		ext.cd = nextCD
		return
	}
	ext.cd--
	if ext.cd <= 0 {
		ext.cd = 0
		if ext.stage < rtaFrenzyMaxStage {
			ext.stage++
		}
		ext.justFired = ext.stage < rtaFrenzyMaxStage
	}
}

func (e *CombatEngine) advanceRTAFrenzy10200Locked(ext *arenaFieldRuleExtState) {
	if !ext.started {
		// Turn 1: display 10200 intro banner (roundCount=1, cd=0) while +21.2% single-target is active.
		ext.started = true
		ext.stage = 0
		ext.cd = 0
		ext.justFired = true
		return
	}
	if ext.stage == 0 {
		// Turn 2: enter Stage I (10201, roundCount=12 -> cd=11 so Stage II triggers on Turn 13).
		ext.stage = 1
		ext.justFired = false
		nextCD := rtaFrenzyRoundCountForStage(ext.kind, 1) - 1
		if nextCD < 1 {
			nextCD = 1
		}
		ext.cd = nextCD
		return
	}
	e.advanceRTAFrenzy10101Locked(ext)
}

func (e *CombatEngine) advanceArenaReinforcedWeatherLocked(ext *arenaFieldRuleExtState) {
	if !ext.started {
		// Turn 1: intro banner (diceid=20/40/60/80/100, cd=0; enemy 35/55/75/95/115, cd=0).
		ext.started = true
		ext.stage = 0
		ext.cd = 0
		ext.justFired = true
		if ext.kind == arenaRuleKindWeather60 && !ext.weather60Inited {
			ext.weather60Inited = true
			e.grantWeather60BattleStartEvasionLocked()
		}
		return
	}
	if ext.stage == 0 {
		// Turn 2: enter Stage 1 (diceid=baseA+1, roundCount=14 -> cd=14 so Stage 1 fires on Turn 16).
		ext.stage = 1
		ext.cd = arenaWeatherStrikeRoundCountForStage(ext.baseRuleA, 1)
		ext.justFired = false
		return
	}
	if ext.justFired {
		ext.justFired = false
		if ext.stage < arenaAirStrikeMaxStage {
			ext.stage++
		}
		nextCD := arenaWeatherStrikeRoundCountForStage(ext.baseRuleA, ext.stage) - 1
		if nextCD < 1 {
			nextCD = 1
		}
		ext.cd = nextCD
		return
	}
	ext.cd--
	if ext.cd <= 0 {
		ext.cd = 0
		ext.justFired = true
		e.applyArenaWeatherMaxHPStrikeLocked(ext.stage)
	}
}

func (e *CombatEngine) advanceArenaWeather120Locked(ext *arenaFieldRuleExtState) {
	if !ext.started {
		ext.started = true
		ext.stage = 1
		ext.cd = arenaWeather120RoundCountForStage(1)
		ext.justFired = false
		return
	}
	if ext.justFired {
		ext.justFired = false
		if ext.stage < arenaWeather120Stages {
			ext.stage++
		}
		nextCD := arenaWeather120RoundCountForStage(ext.stage) - 1
		if nextCD < 1 {
			nextCD = 1
		}
		ext.cd = nextCD
		return
	}
	ext.cd--
	if ext.cd <= 0 {
		ext.cd = 0
		ext.justFired = true
		e.applyArenaWeather120StrikeLocked(ext.stage)
	}
}

func (e *CombatEngine) grantWeather60BattleStartEvasionLocked() {
	grant := func(m map[int32]*CombatFighter) {
		for _, pos := range combatPositions() {
			f := m[pos]
			if f == nil || f.IsDead {
				continue
			}
			spec := BuffSpecFromConfig(arenaWeather60EvasionID, 1)
			spec.Label = "arena:weather60:start_evasion"
			e.applyBuffLocked(f.Side, f.Position, spec)
		}
	}
	grant(e.Players)
	grant(e.Enemies)
}

func (e *CombatEngine) settleExtFieldRuleTurnEndLocked(ext *arenaFieldRuleExtState, actor *CombatFighter, turnID uint64, ctx *skillFWLiveCastContext) {
	if e == nil || ext == nil || actor == nil || actor.IsDead {
		return
	}
	if ext.kind != arenaRuleKindWeather60 && ext.kind != arenaRuleKindWeather100 {
		return
	}
	key := actorPosKey{side: actor.Side, pos: actor.Position}
	if turnID > 0 {
		if ext.lastTurnEndID[key] == turnID {
			return
		}
		ext.lastTurnEndID[key] = turnID
	}
	switch ext.kind {
	case arenaRuleKindWeather60:
		// 力场修正: 角色每 3 回合结束时，赋予自身〈回避率上升〉状态，持续 1 回合。
		ext.turnEnds[key]++
		if ext.turnEnds[key]%3 == 0 {
			spec := BuffSpecFromConfig(arenaWeather60EvasionID, 1)
			spec.Label = "arena:weather60:turn3_evasion"
			e.applyBuffLocked(actor.Side, actor.Position, spec)
		}
	case arenaRuleKindWeather100:
		// 潜能激发: 回合结束时，根据自身的能量为自身推进行动条，每 10 点能量推进行动条 1%。
		cp := actor.CP
		if ctx != nil && !ctx.isExtraAction && actor.BaseCP > 0 && len(ctx.gain) > 0 {
			for _, gain := range ctx.gain {
				cp += gain.Amount
				if cp > actor.BaseCP {
					cp = actor.BaseCP
				}
			}
		}
		if cp >= 10 {
			push := float32(cp/10) * 0.01
			if ctx != nil && !ctx.isExtraAction {
				ctx.postActionProceeding += push
			} else {
				e.addProceedingLocked(actor, push)
			}
		}
	}
}

// applyFieldStrikeHitLocked applies a single boundary field-rule strike hit to f,
// routing shields through absorbShieldLocked (A-05d) so broken shields cannot resurrect.
func (e *CombatEngine) applyFieldStrikeHitLocked(f *CombatFighter, dmg, effID int32, source string) {
	if e == nil || f == nil || f.IsDead || dmg <= 0 {
		return
	}
	if e.supportDamageImmuneLocked(f) || e.damageNullifiedLocked(f) {
		return
	}
	hpBefore := f.HP
	lifeBefore := f.Life
	_, rem := e.absorbShieldLocked(f, dmg, source)
	loss := settleDamage(f.HP, rem)
	hpLoss := loss.effective()
	f.HP = loss.After
	wireHP := f.HP
	if f.HP <= 0 {
		f.HP = 0
		wireHP = 0
		wasAlive := !f.IsDead
		f.IsDead = true
		counted := e.registerKillLocked(f, wasAlive)
		e.finishDeathLocked(f, wasAlive, counted)
		if f.IsDead {
			e.recordBoundaryDeathLocked(f)
		} else if f.Life == lifeBefore {
			wireHP = f.HP
		}
	}
	e.ensureDamageTelLocked().RecordDamage(nil, f, creditedHit(dmg-rem, hpBefore, rem))
	if hpLoss > 0 {
		if !f.IsDead {
			e.removeDowntimeOnDamageLocked(f)
		}
	}
	if f.IsDead {
		e.ensureDamageTelLocked().UpdateDead(f, true)
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     string(f.Side),
		Pos:      f.Position,
		EffectID: effID,
		Param1:   float32(dmg),
		Param2:   float32(wireHP),
		Param3:   float32(f.Shield),
	})
	damageTrace{
		Engine: e, Source: source, Target: f, BuffID: effID,
		Raw: dmg, HpBefore: hpBefore, HpAfter: f.HP,
	}.emit()
}

func (e *CombatEngine) applyArenaAirStrikeDamageLocked() {
	stage := e.arenaDiceStage
	if stage < 1 {
		stage = 1
	}
	if stage > arenaAirStrikeMaxStage {
		stage = arenaAirStrikeMaxStage
	}
	dmg := arenaDiceDamageForStage(stage)
	if dmg <= 0 {
		return
	}
	effID := arenaAirStrikeEffBase + stage
	for _, pos := range combatPositions() {
		e.applyFieldStrikeHitLocked(e.Players[pos], dmg, effID, "arena_airstrike")
	}
}

func (e *CombatEngine) applyArenaWeatherMaxHPStrikeLocked(stage int32) {
	if stage < 1 {
		stage = 1
	}
	if stage > arenaAirStrikeMaxStage {
		stage = arenaAirStrikeMaxStage
	}
	pct := arenaWeatherStrikeStages[stage].maxHPPct
	if pct <= 0 {
		return
	}
	effID := arenaAirStrikeEffBase + stage
	for _, pos := range combatPositions() {
		f := e.Players[pos]
		if f == nil || f.IsDead {
			continue
		}
		maxHP := f.EffectiveMaxHP()
		if maxHP <= 0 {
			continue
		}
		dmg := int32(math.Round(float64(maxHP) * float64(pct) / 100.0))
		if dmg < 1 {
			dmg = 1
		}
		e.applyFieldStrikeHitLocked(f, dmg, effID, "arena_weather_airstrike")
	}
}

func (e *CombatEngine) applyArenaWeather120StrikeLocked(stage int32) {
	if stage < 1 {
		stage = 1
	}
	if stage > arenaWeather120Stages {
		stage = arenaWeather120Stages
	}
	pct := arenaWeather120StageSpecs[stage].maxHPPct
	if pct <= 0 {
		return
	}
	effID := arenaAirStrikeEffBase + stage
	// 终点制裁: 对进攻方战姬造成其 N% 最大生命值的伤害
	for _, pos := range combatPositions() {
		f := e.Players[pos]
		if f == nil || f.IsDead {
			continue
		}
		maxHP := f.EffectiveMaxHP()
		if maxHP <= 0 {
			continue
		}
		dmg := int32(math.Round(float64(maxHP) * float64(pct) / 100.0))
		if dmg < 1 {
			dmg = 1
		}
		e.applyFieldStrikeHitLocked(f, dmg, effID, "arena_weather120_attacker")
	}
	// 终点制裁: 对防守方战姬造成其 N% 当前生命值的伤害
	for _, pos := range combatPositions() {
		f := e.Enemies[pos]
		if f == nil || f.IsDead || f.HP <= 0 {
			continue
		}
		dmg := int32(math.Round(float64(f.HP) * float64(pct) / 100.0))
		if dmg < 1 {
			dmg = 1
		}
		e.applyFieldStrikeHitLocked(f, dmg, effID, "arena_weather120_defender")
	}
}

// arenaFieldRuleEvasionDeltaLocked returns unfloored evasion delta (permille) for Arena Weather 60.
func (e *CombatEngine) arenaFieldRuleEvasionDeltaLocked(target *CombatFighter) int32 {
	if target == nil {
		return 0
	}
	ext := e.activeExtFieldRuleLocked()
	if ext != nil && ext.kind == arenaRuleKindWeather60 {
		// 力场修正: 双方角色基础闪避率降低 25% (-250 permille)
		return -250
	}
	return 0
}

// arenaFieldRuleDeflectDamageMulLocked returns the deflected-attack damage multiplier (Weather 60: +20%).
func (e *CombatEngine) arenaFieldRuleDeflectDamageMulLocked() float64 {
	ext := e.activeExtFieldRuleLocked()
	if ext != nil && ext.kind == arenaRuleKindWeather60 {
		// 力场修正: 攻击发生偏斜时，伤害提升 20%
		return 1.20
	}
	return 1.0
}

// arenaFieldRulePiercedAtkMulLocked returns the attacker ATK multiplier when an attack penetrates defense (Weather 100: -30%).
func (e *CombatEngine) arenaFieldRulePiercedAtkMulLocked() float64 {
	ext := e.activeExtFieldRuleLocked()
	if ext != nil && ext.kind == arenaRuleKindWeather100 {
		// 潜能激发: 角色受到贯穿攻击时，使攻击者的攻击力减少 30%，仅对本次攻击生效
		return 0.70
	}
	return 1.0
}

// arenaFieldRuleDamageAmpLocked returns the multiplicative damage modifier from active RTA Frenzy / Arena Weather
// for the main skill-cast damage loop (counter state taken from e.executingCounter).
func (e *CombatEngine) arenaFieldRuleDamageAmpLocked(actor, target *CombatFighter, sk *CombatSkill, amount int32, _ bool) float64 {
	return e.arenaFieldRuleDamageAmpWithCounterLocked(actor, target, sk, amount, e.executingCounter)
}

// arenaFieldRuleDamageAmpWithCounterLocked returns the multiplicative damage modifier from active
// RTA Frenzy / Arena Weather with an explicit counter flag so both main-cast counters (e.executingCounter)
// and t60/singleHit counters (kind == oathAttackCounter) share one authoritative rule path.
func (e *CombatEngine) arenaFieldRuleDamageAmpWithCounterLocked(actor, target *CombatFighter, sk *CombatSkill, amount int32, isCounter bool) float64 {
	ext := e.activeExtFieldRuleLocked()
	if ext == nil || actor == nil {
		return 1.0
	}
	isSingle := amount == 1 && (sk == nil || !sk.IsAOE)
	mul := 1.0
	switch ext.kind {
	case arenaRuleKindRTAFrenzy10101, arenaRuleKindRTAFrenzy10200:
		if ext.kind == arenaRuleKindRTAFrenzy10200 && isSingle {
			// 10200: 双方角色进行单体攻击时，攻击倍率提高 21.2%
			mul *= 1.212
		}
		if ext.stage >= 1 {
			st := ext.stage
			if st > rtaFrenzyMaxStage {
				st = rtaFrenzyMaxStage
			}
			if pct := rtaFrenzyStageSpecs[st].dmgPct; pct > 0 {
				mul *= 1.0 + float64(pct)/100.0
			}
		}
	case arenaRuleKindWeather20:
		if isSingle {
			// 力场干预: 双方角色进行单体攻击时，攻击倍率提高 21.6%
			mul *= 1.216
		}
	case arenaRuleKindWeather40:
		if target != nil && fighterHasActiveDebuff(target) {
			// 力场增强: 双方角色进行攻击时，若目标处于减益状态，则使本次攻击伤害提高 20%
			mul *= 1.20
		}
	case arenaRuleKindWeather60:
		if isCounter && isSingle {
			// 力场修正: 单体反击时，攻击倍率降低 21.6%
			mul *= 1.0 - 0.216
		}
	case arenaRuleKindWeather80:
		if isCounter {
			// 体能强击: 反击时，攻击伤害降低 35%
			mul *= 0.65
		}
	}
	return mul
}

// arenaFieldRulePostActionLocked runs post-cast field-rule hooks:
//   - Weather 40 (力场增强): after an offensive attack, +10% self gauge if any living foe has a debuff, +20% if ALL living foes have a debuff.
//   - Weather 60 (力场修正) & Weather 100 (潜能激发): normal turn-end settlement (idempotent per roundStartTurnID).
func (e *CombatEngine) arenaFieldRulePostActionLocked(ctx *skillFWLiveCastContext) {
	if ctx == nil || ctx.actor == nil || ctx.actor.IsDead {
		return
	}
	ext := e.activeExtFieldRuleLocked()
	if ext == nil {
		return
	}
	actor := ctx.actor

	if ext.kind == arenaRuleKindWeather40 && !ctx.healSkill && !ctx.supportSkill && len(ctx.damageTargets) > 0 {
		foes := e.Enemies
		if actor.Side == SideEnemy {
			foes = e.Players
		}
		livingFoes := 0
		debuffedFoes := 0
		for _, pos := range combatPositions() {
			foe := foes[pos]
			if foe == nil || foe.IsDead {
				continue
			}
			livingFoes++
			if fighterHasActiveDebuff(foe) {
				debuffedFoes++
			}
		}
		if debuffedFoes > 0 {
			push := float32(0.10)
			if livingFoes > 0 && debuffedFoes == livingFoes {
				push = 0.20
			}
			if ctx.isExtraAction {
				e.addProceedingLocked(actor, push)
			} else {
				ctx.postActionProceeding += push
			}
		}
	}

	if !ctx.isExtraAction && e.CurrentActor == actor {
		e.settleExtFieldRuleTurnEndLocked(ext, actor, e.roundStartTurnID, ctx)
	}
}

func (e *CombatEngine) arenaFieldRuleCombatDiceListLocked() []*pb.CombatDiceDataBag {
	if e == nil || e.passivesDisabled {
		return nil
	}
	if !e.arenaDiceInited {
		kind, baseA, baseB := resolveArenaFieldRuleSpec(e.BattleID)
		if kind == arenaRuleKindNone {
			return nil
		}
		if !isRTAFrenzyRuleKind(kind) && e.modePolicy().SuppressesArenaFieldRule {
			return nil
		}
		if kind == arenaRuleKindAirStrike {
			return []*pb.CombatDiceDataBag{
				{
					Side:   proto.String(string(e.playerSide)),
					Diceid: proto.Int32(1),
					Dicecd: proto.Int32(arenaDiceRoundCountForStage(1)),
				},
			}
		}
		switch {
		case kind == arenaRuleKindRTAFrenzy10101:
			cd := rtaFrenzyRoundCountForStage(kind, 1)
			return []*pb.CombatDiceDataBag{
				{Side: proto.String(string(e.playerSide)), Diceid: proto.Int32(baseA), Dicecd: proto.Int32(cd)},
				{Side: proto.String(string(SideEnemy)), Diceid: proto.Int32(baseB), Dicecd: proto.Int32(cd)},
			}
		case kind == arenaRuleKindRTAFrenzy10200, isArenaReinforcedWeatherKind(kind):
			return []*pb.CombatDiceDataBag{
				{Side: proto.String(string(e.playerSide)), Diceid: proto.Int32(baseA), Dicecd: proto.Int32(0)},
				{Side: proto.String(string(SideEnemy)), Diceid: proto.Int32(baseB), Dicecd: proto.Int32(0)},
			}
		case kind == arenaRuleKindWeather120:
			cd := arenaWeather120RoundCountForStage(1)
			return []*pb.CombatDiceDataBag{
				{Side: proto.String(string(e.playerSide)), Diceid: proto.Int32(baseA), Dicecd: proto.Int32(cd)},
				{Side: proto.String(string(SideEnemy)), Diceid: proto.Int32(baseB), Dicecd: proto.Int32(cd)},
			}
		}
		return nil
	}

	if e.arenaDiceActive {
		if e.modePolicy().SuppressesArenaFieldRule || e.arenaDiceStage < 1 {
			return nil
		}
		return []*pb.CombatDiceDataBag{
			{
				Side:   proto.String(string(e.playerSide)),
				Diceid: proto.Int32(e.arenaDiceStage),
				Dicecd: proto.Int32(e.arenaDiceCD),
			},
		}
	}

	ext := e.activeExtFieldRuleLocked()
	if ext == nil {
		return nil
	}
	var diceA, cdA, diceB, cdB int32
	switch {
	case ext.kind == arenaRuleKindRTAFrenzy10101:
		st := ext.stage
		if st < 1 {
			st = 1
		}
		if st > rtaFrenzyMaxStage {
			st = rtaFrenzyMaxStage
		}
		diceA = ext.baseRuleA + st - 1
		diceB = ext.baseRuleB + st - 1
		cdA, cdB = ext.cd, ext.cd
	case ext.kind == arenaRuleKindRTAFrenzy10200:
		if ext.stage <= 0 {
			diceA, diceB = ext.baseRuleA, ext.baseRuleB
			cdA, cdB = 0, 0
		} else {
			st := ext.stage
			if st > rtaFrenzyMaxStage {
				st = rtaFrenzyMaxStage
			}
			diceA = ext.baseRuleA + st // 10201..10211
			diceB = ext.baseRuleB + st
			cdA, cdB = ext.cd, ext.cd
		}
	case isArenaReinforcedWeatherKind(ext.kind):
		if ext.stage <= 0 {
			diceA, diceB = ext.baseRuleA, ext.baseRuleB
			cdA, cdB = 0, 0
		} else {
			st := ext.stage
			if st > arenaAirStrikeMaxStage {
				st = arenaAirStrikeMaxStage
			}
			diceA = ext.baseRuleA + st // 21..34, 41..54, 61..74, 81..94, 101..114
			cdA = ext.cd
			diceB = ext.baseRuleB + 1 // 36, 56, 76, 96, 116 passive hold
			cdB = arenaWeatherHoldCD
		}
	case ext.kind == arenaRuleKindWeather120:
		st := ext.stage
		if st < 1 {
			st = 1
		}
		if st > arenaWeather120Stages {
			st = arenaWeather120Stages
		}
		diceA = ext.baseRuleA + st - 1 // 120..129
		diceB = ext.baseRuleB + st - 1 // 130..139
		cdA, cdB = ext.cd, ext.cd
	default:
		return nil
	}
	return []*pb.CombatDiceDataBag{
		{
			Side:   proto.String(string(e.playerSide)),
			Diceid: proto.Int32(diceA),
			Dicecd: proto.Int32(cdA),
		},
		{
			Side:   proto.String(string(SideEnemy)),
			Diceid: proto.Int32(diceB),
			Dicecd: proto.Int32(cdB),
		},
	}
}

func (e *CombatEngine) combatDiceListLocked() []*pb.CombatDiceDataBag {
	wb := e.wbFieldRuleCombatDiceListLocked()
	arena := e.arenaFieldRuleCombatDiceListLocked()
	if len(wb) == 0 {
		return arena
	}
	if len(arena) == 0 {
		return wb
	}
	out := make([]*pb.CombatDiceDataBag, 0, len(wb)+len(arena))
	out = append(out, wb...)
	out = append(out, arena...)
	return out
}
