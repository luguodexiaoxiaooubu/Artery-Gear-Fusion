package combat

import (
	"runtime"
	"sync"
	"weak"

	"server/config"
)

// User-authorized parameter calibrations (2026-11-28):
//   - 15002482: 1.0x positive DEF gap bonus damage with 50% DEF pierce.
//   - 115000007 / 15900304: +20% (+200‰) EffectiveMaxHP aura on other living allies.
//   - 15109403: 2-turn Shield (50001320) = 20% living Boss ally EffectiveMaxHP.
//   - 15110503: 15% caster EffectiveMaxHP heal + 2-turn Shield (50001320) to all living allies.
//   - 15102402 / 15102502 / 15102602: grant all living allies AtkUp (50000001, 2 turns).
//   - 115000002: battle-start 2-turn Shield (50001320) = 20% self EffectiveMaxHP.
//   - 15600203: turn-end self AtkUp (50000001, 2 turns).
//   - 15901004 / 15901005: +5% per stack (max 99 stacks) per exact I18n trigger/clear timing.

const (
	calibDefGapBonusRatio     float64 = 1.00 // User-authorized calibration (2026-11-28)
	calibDefGapPierceFrac     float64 = 0.50 // User-authorized calibration (2026-11-28)
	calibAllyMaxHPBonusPerm   int32   = 200  // +20% EffectiveMaxHP (User-authorized calibration 2026-11-28)
	calibBossShieldPct        float64 = 0.20 // 20% Boss EffectiveMaxHP (User-authorized calibration 2026-11-28)
	calibBossShieldDur        int32   = 2    // 2 turns per I18n 15109403
	calibDeskHealPct          float64 = 0.15 // 15% caster EffectiveMaxHP (User-authorized calibration 2026-11-28)
	calibDeskShieldPct        float64 = 0.15 // 15% caster EffectiveMaxHP (User-authorized calibration 2026-11-28)
	calibDeskShieldDur        int32   = 2    // 2 turns per I18n 15110503
	calibMoraleAtkUpState     int32   = 50000001
	calibMoraleAtkUpDur       int32   = 2    // 2 turns (User-authorized calibration 2026-11-28)
	calibBattleShieldPct      float64 = 0.20 // 20% self EffectiveMaxHP (User-authorized calibration 2026-11-28)
	calibBattleShieldDur      int32   = 2    // 2 turns per I18n 115000002
	calibRedClawAtkUpDur      int32   = 2    // 2 turns (User-authorized calibration 2026-11-28)
	calibPuppetMaxStacks      int32   = 99
	calibPuppetPermillePerStk int32   = 50  // +5% per stack in permille (User-authorized calibration 2026-11-28)
	calibPuppetCritBPPerStk   int32   = 500 // +5% crit per stack in basis points (User-authorized calibration 2026-11-28)

	calibAllyMaxHPLabelPrefix = "calib:ally_maxhp:"
)

func init() {
	RegisterSkillFullModifierPartition("PART01", calibPart01Rules)
	RegisterSkillFullModifierPartition("PART04", calibPart04Rules)
}

type calibAllyMaxHPSyncKey struct {
	wave  int32
	ally  part04BattleActorKey
	label string
}

type calibRuntimeState struct {
	battleID         int32
	allyMaxHPSynced  map[calibAllyMaxHPSyncKey]bool
	s1004Stacks      map[part04BattleActorKey]int32
	s1004AppliedTurn map[part04BattleActorKey]uint64
	s1004ClearedTurn map[part04BattleActorKey]uint64
	s1005Stacks      map[part04BattleActorKey]int32
	s1005LastTurn    map[part04BattleActorKey]uint64
}

var (
	// #28（B6-T4 §3.2）：包级可变 map 不在 init 期分配（combat_no_pkg_make_map 门禁），
	// 改持锁懒初始化，语义与原实现完全等价（同一把锁保护，见 calibStateLocked）。
	calibRuntimeMu  sync.Mutex
	calibRuntimeMap map[weak.Pointer[CombatEngine]]*calibRuntimeState
)

func newCalibRuntimeState(battleID int32) *calibRuntimeState {
	return &calibRuntimeState{
		battleID:         battleID,
		allyMaxHPSynced:  make(map[calibAllyMaxHPSyncKey]bool),
		s1004Stacks:      make(map[part04BattleActorKey]int32),
		s1004AppliedTurn: make(map[part04BattleActorKey]uint64),
		s1004ClearedTurn: make(map[part04BattleActorKey]uint64),
		s1005Stacks:      make(map[part04BattleActorKey]int32),
		s1005LastTurn:    make(map[part04BattleActorKey]uint64),
	}
}

func (e *CombatEngine) calibStateLocked() *calibRuntimeState {
	if e == nil {
		return nil
	}
	wp := weak.Make(e)
	calibRuntimeMu.Lock()
	defer calibRuntimeMu.Unlock()
	if calibRuntimeMap == nil {
		// 首次使用才分配；仍在同一把锁内，语义与 init 期分配完全等价。
		calibRuntimeMap = make(map[weak.Pointer[CombatEngine]]*calibRuntimeState)
	}
	if st, ok := calibRuntimeMap[wp]; ok && st != nil {
		if st.battleID != e.BattleID {
			st = newCalibRuntimeState(e.BattleID)
			calibRuntimeMap[wp] = st
		}
		return st
	}
	st := newCalibRuntimeState(e.BattleID)
	calibRuntimeMap[wp] = st
	runtime.AddCleanup(e, func(k weak.Pointer[CombatEngine]) {
		calibRuntimeMu.Lock()
		delete(calibRuntimeMap, k)
		calibRuntimeMu.Unlock()
	}, wp)
	return st
}

var calibPart01Rules = map[int32]SkillFullModifierRule{
	// 15002482 (燃风鼓舞 — 航点 10-3 长吻鳄被动):
	// 对敌方目标造成伤害时，若自身有效防御力 > 目标有效防御力，以 100% 正差值为基础伤害、
	// 50% 穿透防御力结算一次追加伤害（每目标每次施放仅一次，不随动画段数翻倍）。
	15002482: {
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 || res == nil {
				return
			}
			actorDef := actor.EffectiveDef()
			initialHits := len(res.TargetHits)
			type hitTargetKey struct {
				side UnitSide
				pos  int32
			}
			seen := make(map[hitTargetKey]bool, initialHits)
			for i := 0; i < initialHits; i++ {
				h := res.TargetHits[i]
				if h.Side == actor.Side || h.DmgType == 5 || h.IsDodged() || h.DamageValue <= 0 {
					continue
				}
				k := hitTargetKey{side: h.Side, pos: h.PosIndex}
				if seen[k] {
					continue
				}
				seen[k] = true
				target := e.fighterLocked(h.Side, h.PosIndex)
				if target == nil || target.IsDead || target.Side == actor.Side {
					continue
				}
				gap := actorDef - target.EffectiveDef()
				if gap <= 0 {
					continue
				}
				raw := float64(gap) * calibDefGapBonusRatio
				dmg := skillFullMitigatedRawDamage(raw, target.EffectiveDef(), calibDefGapPierceFrac)
				if dmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, target, dmg, res)
				}
			}
		},
	},
}

var calibPart04Rules = map[int32]SkillFullModifierRule{
	115000007: calibAllyMaxHPAuraRule(),
	15900304:  calibAllyMaxHPAuraRule(),
	15109403: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			boss := calibPickLivingBossAllyLocked(e, actor)
			if boss == nil {
				return
			}
			mhp := boss.EffectiveMaxHP()
			if mhp <= 0 {
				return
			}
			shieldAmt := int32(float64(mhp) * calibBossShieldPct)
			if shieldAmt < 1 {
				shieldAmt = 1
			}
			e.applyBuffLocked(boss.Side, boss.Position, ShieldBuffSpec(buffStateShield, calibBossShieldDur, shieldAmt, "calib:15109403:shield"))
		},
	},
	15110503: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			mhp := actor.EffectiveMaxHP()
			if mhp <= 0 {
				return
			}
			healAmt := int32(float64(mhp) * calibDeskHealPct)
			if healAmt < 1 {
				healAmt = 1
			}
			shieldAmt := int32(float64(mhp) * calibDeskShieldPct)
			if shieldAmt < 1 {
				shieldAmt = 1
			}
			for _, ally := range t16AllLivingAllies(e, actor) {
				if ally == nil || ally.IsDead {
					continue
				}
				skillFullHealFighterLocked(e, actor, ally, healAmt, res)
				e.applyBuffLocked(ally.Side, ally.Position, ShieldBuffSpec(buffStateShield, calibDeskShieldDur, shieldAmt, "calib:15110503:shield"))
			}
		},
	},
	15102402: calibMoraleAtkUpRule(15102402),
	15102502: calibMoraleAtkUpRule(15102502),
	15102602: calibMoraleAtkUpRule(15102602),
	15901004: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, _ int32, _ bool, _ bool, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || castSk == nil || castSk.IsPassive {
				return
			}
			st := e.calibStateLocked()
			k := part04Key(e, defender)
			if st.s1004Stacks[k] < calibPuppetMaxStacks {
				st.s1004Stacks[k]++
			}
			st.s1004AppliedTurn[k] = e.roundStartTurnID
			e.skillFullRefreshFighterDerivedLocked(defender)
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil || holder.IsDead {
				return nil
			}
			st := e.calibStateLocked()
			k := part04Key(e, holder)
			if e.CurrentActor == holder && e.roundStartTurnID > 0 &&
				st.s1004ClearedTurn[k] != e.roundStartTurnID &&
				st.s1004AppliedTurn[k] != e.roundStartTurnID {
				st.s1004Stacks[k] = 0
				st.s1004ClearedTurn[k] = e.roundStartTurnID
			}
			stacks := st.s1004Stacks[k]
			if stacks <= 0 {
				return nil
			}
			return []AttrModifier{
				{Enum: config.BuffAttrSpdVary, Value: calibPuppetPermillePerStk * stacks},
				{Enum: config.BuffAttrDefVary, Value: calibPuppetPermillePerStk * stacks},
			}
		},
	},
	15901005: {
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil || holder.IsDead {
				return nil
			}
			st := e.calibStateLocked()
			stacks := st.s1005Stacks[part04Key(e, holder)]
			if stacks <= 0 {
				return nil
			}
			return []AttrModifier{
				{Enum: config.BuffAttrAtkVary, Value: calibPuppetPermillePerStk * stacks},
				{Enum: config.BuffAttrCrit, Value: calibPuppetCritBPPerStk * stacks},
			}
		},
	},
}

func calibMoraleAtkUpRule(ovID int32) SkillFullModifierRule {
	label := "calib:" + itoa32(ovID) + ":atkup"
	return SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range t16AllLivingAllies(e, actor) {
				if ally == nil || ally.IsDead {
					continue
				}
				part04ApplyBuffDirect(e, actor, ally, calibMoraleAtkUpState, calibMoraleAtkUpDur, label)
			}
		},
	}
}

func calibAllyMaxHPAuraRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || !defender.IsDead {
				return
			}
			e.calibRemoveHolderAllyMaxHPAuraLocked(defender)
		},
	}
}

func calibPickLivingBossAllyLocked(e *CombatEngine, actor *CombatFighter) *CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	var best *CombatFighter
	for _, f := range t16AllLivingAllies(e, actor) {
		if f == nil || f.IsDead || !f.IsBoss {
			continue
		}
		if best == nil || f.EffectiveMaxHP() > best.EffectiveMaxHP() {
			best = f
		}
	}
	return best
}

func calibAllyMaxHPLabel(ovID int32, holder *CombatFighter) string {
	return calibAllyMaxHPLabelPrefix + itoa32(ovID) + ":" + string(holder.Side) + ":" + itoa32(holder.Position)
}

func calibClampFighterHPToMax(f *CombatFighter) {
	if f == nil || f.IsDead {
		return
	}
	if maxHP := f.EffectiveMaxHP(); maxHP > 0 && f.HP > maxHP {
		f.HP = maxHP
	}
}

// calibRemoveHolderAllyMaxHPAuraLocked strips all ally MaxHP aura buffs sourced from holder
// and clamps each living ally's HP to its updated EffectiveMaxHP.
func (e *CombatEngine) calibRemoveHolderAllyMaxHPAuraLocked(holder *CombatFighter) {
	if e == nil || holder == nil {
		return
	}
	team := e.teamForSideLocked(holder.Side)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || len(ally.Buffs) == 0 {
			continue
		}
		if e.removeFighterBuffsLocked(ally, "calib_maxhp_aura_clear", func(b *CombatBuff) bool {
			return len(b.Label) >= len(calibAllyMaxHPLabelPrefix) &&
				b.Label[:len(calibAllyMaxHPLabelPrefix)] == calibAllyMaxHPLabelPrefix &&
				b.SourceSide == holder.Side && b.SourcePos == holder.Position
		}) > 0 {
			calibClampFighterHPToMax(ally)
		}
	}
}

// calibSyncAllyMaxHPAurasLocked idempotently reconciles 115000007 / 15900304 +20% EffectiveMaxHP
// auras across all living fighters and cleans up auras whose source holder has died.
func (e *CombatEngine) calibSyncAllyMaxHPAurasLocked() {
	if e == nil {
		return
	}
	// Step 1: prune stale auras whose source is dead, absent, or no longer holds the skill.
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || len(f.Buffs) == 0 {
				continue
			}
			if e.removeFighterBuffsLocked(f, "calib_maxhp_aura_prune", func(b *CombatBuff) bool {
				if len(b.Label) >= len(calibAllyMaxHPLabelPrefix) &&
					b.Label[:len(calibAllyMaxHPLabelPrefix)] == calibAllyMaxHPLabelPrefix {
					src := e.fighterLocked(b.SourceSide, b.SourcePos)
					if e.passivesDisabled || src == nil || src.IsDead || src == f ||
						skillFullFighterHoldsSkillLocked(src, 115000007, 15900304) == nil {
						return true
					}
				}
				return false
			}) > 0 {
				calibClampFighterHPToMax(f)
			}
		}
	}
	if e.passivesDisabled {
		return
	}
	// Step 2: apply missing auras and sync current HP once per (wave, ally, auraLabel).
	st := e.calibStateLocked()
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead {
				continue
			}
			var auraIDs []int32
			for _, slot := range skillFullSortedSkillSlots(holder) {
				sk := holder.Skills[slot]
				if sk == nil || !sk.IsPassive {
					continue
				}
				if sk.OverviewID == 115000007 || sk.OverviewID == 15900304 {
					dup := false
					for _, id := range auraIDs {
						if id == sk.OverviewID {
							dup = true
							break
						}
					}
					if !dup {
						auraIDs = append(auraIDs, sk.OverviewID)
					}
				}
			}
			if len(auraIDs) == 0 {
				continue
			}
			for _, ovID := range auraIDs {
				label := calibAllyMaxHPLabel(ovID, holder)
				for _, ally := range phase3OtherLivingAllies(e, holder) {
					if ally == nil || ally.IsDead {
						continue
					}
					hasAura := false
					for _, b := range ally.Buffs {
						if b != nil && b.Label == label {
							hasAura = true
							break
						}
					}
					if hasAura {
						continue
					}
					oldMax := ally.EffectiveMaxHP()
					spec := &BuffSpec{
						StateID:    0,
						Duration:   0,
						Label:      label,
						SourceSide: holder.Side,
						SourcePos:  holder.Position,
						Mods:       []AttrModifier{{Enum: config.BuffAttrHPVary, Value: calibAllyMaxHPBonusPerm}},
					}
					if !e.applyBuffLocked(ally.Side, ally.Position, spec) {
						continue
					}
					newMax := ally.EffectiveMaxHP()
					sKey := calibAllyMaxHPSyncKey{wave: e.Wave, ally: part04Key(e, ally), label: label}
					if !st.allyMaxHPSynced[sKey] {
						st.allyMaxHPSynced[sKey] = true
						if oldMax > 0 && newMax > oldMax && ally.HP > 0 {
							synced := int32(int64(ally.HP) * int64(newMax) / int64(oldMax))
							if synced < 1 {
								synced = 1
							}
							if synced > newMax {
								synced = newMax
							}
							ally.HP = synced
						}
					}
				}
			}
		}
	}
}

// calibApplyBattleStartShieldsLocked grants 115000002 holders a 2-turn Shield = 20% self EffectiveMaxHP on entry.
func (e *CombatEngine) calibApplyBattleStartShieldsLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead {
				continue
			}
			if e.retainedWaveAlly(f) || skillFullFighterHoldsSkillLocked(f, 115000002) == nil {
				continue
			}
			if !e.t216BattleStartStampOnce(f, 115000002, 'w') {
				continue
			}
			mhp := f.EffectiveMaxHP()
			if mhp <= 0 {
				continue
			}
			shieldAmt := int32(float64(mhp) * calibBattleShieldPct)
			if shieldAmt < 1 {
				shieldAmt = 1
			}
			e.applyBuffLocked(f.Side, f.Position, ShieldBuffSpec(buffStateShield, calibBattleShieldDur, shieldAmt, "calib:115000002:shield"))
		}
	}
}

// calibOnActorTurnEndLocked handles turn-end cleanup/triggers for 115000007/15900304, 15600203, and 15901005.
func (e *CombatEngine) calibOnActorTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	e.calibSyncAllyMaxHPAurasLocked()
	if e.passivesDisabled {
		return
	}
	st := e.calibStateLocked()
	turnID := e.roundStartTurnID
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead {
				continue
			}
			if skillFullFighterHoldsSkillLocked(holder, 15600203) != nil {
				part04ApplyBuffDirect(e, holder, holder, calibMoraleAtkUpState, calibRedClawAtkUpDur, "calib:15600203:atkup")
			}
			if skillFullFighterHoldsSkillLocked(holder, 15901005) != nil {
				k := part04Key(e, holder)
				if actor == holder {
					st.s1005Stacks[k] = 0
					st.s1005LastTurn[k] = turnID
					e.skillFullRefreshFighterDerivedLocked(holder)
				} else if actor.Side != holder.Side {
					if turnID == 0 || st.s1005LastTurn[k] != turnID {
						st.s1005LastTurn[k] = turnID
						if st.s1005Stacks[k] < calibPuppetMaxStacks {
							st.s1005Stacks[k]++
						}
						e.skillFullRefreshFighterDerivedLocked(holder)
					}
				}
			}
		}
	}
}
