package combat

import (
	"fmt"
	"sync"

	"server/config"
)

// isChengQingyanS2 returns true for Cheng Qingyan's S2 (15021802) and all
// exclusive-weapon variants (15021811..15021814), which share the single-ally
// non-self selection, active CD reset, and self extra-turn contract.
func isChengQingyanS2(ovID int32) bool {
	switch ovID {
	case 15021802, 15021811, 15021812, 15021813, 15021814:
		return true
	default:
		return false
	}
}

const (
	smokoBrandStateID     int32 = 50161310 // 赤火烙印 (bsInfluence=1019, unchanging)
	smokoBrandPlusStateID int32 = 50161320 // 赤火烙印+ (bsInfluence=1019, unchanging)
)

type phase2aSmokoState struct {
	mu          sync.Mutex
	targetBrand map[string]int // key: fighter pair -> pre-hit brand level (0=none, 1=brand, 2=brand+)
}

func (e *CombatEngine) phase2aSmokoStateLocked() *phase2aSmokoState {
	if e == nil {
		return nil
	}
	if st := e.phase2aSmokoState.Load(); st != nil {
		return st
	}
	st := &phase2aSmokoState{targetBrand: map[string]int{}}
	if e.phase2aSmokoState.CompareAndSwap(nil, st) {
		return st
	}
	return e.phase2aSmokoState.Load()
}

func phase2aPairKey(a, b *CombatFighter) string {
	if a == nil || b == nil {
		return ""
	}
	return fmt.Sprintf("%s:%d->%s:%d", a.Side, a.Position, b.Side, b.Position)
}

func smokoBrandLevel(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	hasPlus := false
	hasBase := false
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if b.StateID == smokoBrandPlusStateID {
			hasPlus = true
		} else if b.StateID == smokoBrandStateID {
			hasBase = true
		}
	}
	if hasPlus {
		return 2
	}
	if hasBase {
		return 1
	}
	return 0
}

func (e *CombatEngine) smokoClearBrandsOnFighterLocked(f *CombatFighter) bool {
	if e == nil || f == nil || len(f.Buffs) == 0 {
		return false
	}
	return e.removeFighterBuffsLocked(f, "smoko_clear_brands", func(b *CombatBuff) bool {
		return b.StateID == smokoBrandStateID || b.StateID == smokoBrandPlusStateID
	}) > 0
}

func (e *CombatEngine) smokoApplyExactBrandLocked(actor, target *CombatFighter, level int) {
	if e == nil || actor == nil || target == nil || target.IsDead {
		return
	}
	e.smokoClearBrandsOnFighterLocked(target)
	stateID := smokoBrandStateID
	if level >= 2 {
		stateID = smokoBrandPlusStateID
	}
	spec := BuffSpecFromConfig(stateID, 0)
	if spec == nil {
		spec = &BuffSpec{StateID: stateID, Duration: 0}
	}
	spec.Duration = 0
	spec.Label = fmt.Sprintf("phase2a:smoko:brand:%d", stateID)
	spec.SourceSide = actor.Side
	spec.SourcePos = actor.Position
	e.applyBuffLocked(target.Side, target.Position, spec)
}

func smokoExtendFiniteDebuffsLocked(target *CombatFighter, delta int32) {
	if target == nil || target.IsDead || delta <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		isDebuff := false
		if mgr != nil {
			if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil && cfg.Type == 2 {
				isDebuff = true
			}
		}
		if isDebuff {
			b.Duration += delta
		}
	}
}

func smokoS3Rule() SkillFullModifierRule {
	// I18n Skilloverview_lv1..3Desc_15016103:
	//   base: 95.4% / 104.9% / 124.0% (from Skillsum)
	//   brand (50161310): 190.8% / 209.9% / 248.0% + critDmg +30% + debuff +1T + upgrade to 50161320
	//   brand+ (50161320): 318.0% / 349.8% / 413.4% + critDmg +30% + debuff +1T
	brandRates := []float64{1.908, 2.099, 2.480}
	brandPlusRates := []float64{3.180, 3.498, 4.134}

	lvIdx := func(sk *CombatSkill) int {
		if sk == nil || sk.SkillLevel <= 1 {
			return 0
		}
		if sk.SkillLevel >= 3 {
			return 2
		}
		return int(sk.SkillLevel - 1)
	}

	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := e.phase2aSmokoStateLocked()
			st.mu.Lock()
			defer st.mu.Unlock()
			primarySet := make(map[*CombatFighter]bool, len(targets))
			for _, t := range targets {
				if t != nil {
					primarySet[t] = true
					st.targetBrand[phase2aPairKey(actor, t)] = smokoBrandLevel(t)
				}
			}
			// "使用「御龙车」攻击时，将清除其它目标的〈赤火烙印〉。"
			foeTeam := e.teamForSideLocked(t225FoeSide(e, actor))
			for _, pos := range combatPositions() {
				foe := foeTeam[pos]
				if foe != nil && !primarySet[foe] {
					e.smokoClearBrandsOnFighterLocked(foe)
				}
			}
		},
		OverridePower: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ float64) (float64, float64, bool) {
			if e == nil || actor == nil || target == nil || sk == nil {
				return 0, 0, false
			}
			st := e.phase2aSmokoStateLocked()
			st.mu.Lock()
			brand := st.targetBrand[phase2aPairKey(actor, target)]
			st.mu.Unlock()
			if brand <= 0 {
				return 0, 0, false
			}
			idx := lvIdx(sk)
			rate := brandRates[idx]
			if brand >= 2 {
				rate = brandPlusRates[idx]
			}
			return float64(actor.EffectiveAtk()) * rate, 1.0, true
		},
		CritDamageDelta: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill) int32 {
			if e == nil || actor == nil || target == nil {
				return 0
			}
			st := e.phase2aSmokoStateLocked()
			st.mu.Lock()
			brand := st.targetBrand[phase2aPairKey(actor, target)]
			st.mu.Unlock()
			if brand >= 1 {
				return 300 // +30% crit damage
			}
			return 0
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead {
				return
			}
			st := e.phase2aSmokoStateLocked()
			st.mu.Lock()
			brand := st.targetBrand[phase2aPairKey(actor, target)]
			st.mu.Unlock()
			if brand >= 1 {
				smokoExtendFiniteDebuffsLocked(target, 1)
				e.smokoApplyExactBrandLocked(actor, target, 2)
			} else {
				e.smokoApplyExactBrandLocked(actor, target, 1)
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			// Enforce single exact brand state after ApplyActiveSkillBuffsLocked
			// (lvNDesc2 lists both 50161310 and 50161320).
			if e == nil || actor == nil {
				return
			}
			st := e.phase2aSmokoStateLocked()
			st.mu.Lock()
			defer st.mu.Unlock()
			for _, t := range targets {
				if t == nil {
					continue
				}
				k := phase2aPairKey(actor, t)
				brand, ok := st.targetBrand[k]
				delete(st.targetBrand, k)
				if !ok || t.IsDead {
					continue
				}
				if brand >= 1 {
					e.smokoApplyExactBrandLocked(actor, t, 2)
				} else {
					e.smokoApplyExactBrandLocked(actor, t, 1)
				}
			}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			// "若有敌人处于〈赤火烙印〉时自身使用除「御龙车」外的技能，则延长「御龙车」的冷却时间 4 回合，并清除所有敌人的〈赤火烙印〉。"
			if e == nil || actor == nil || castSk == nil || passiveSk == nil || castSk.OverviewID == 15016103 || castSk.IsPassive {
				return
			}
			foeTeam := e.teamForSideLocked(t225FoeSide(e, actor))
			anyBranded := false
			for _, pos := range combatPositions() {
				if foe := foeTeam[pos]; foe != nil && !foe.IsDead && smokoBrandLevel(foe) > 0 {
					anyBranded = true
					break
				}
			}
			if !anyBranded {
				return
			}
			for _, pos := range combatPositions() {
				if foe := foeTeam[pos]; foe != nil {
					e.smokoClearBrandsOnFighterLocked(foe)
				}
			}
			passiveSk.CurrentCD += 4
			actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
			if res != nil {
				if entry := buildCdlistEntry(actor, passiveSk, e.Players, e.Enemies); entry != nil {
					res.CooldownUpdates = append(res.CooldownUpdates, entry)
				}
			}
		},
	}
}

func jinqingEW30Rule() SkillFullModifierRule {
	// I18n Skilloverview_lv1..7Desc_15014014:
	// "自身受到攻击时，也会获得被动能力的叠加提升，此时若「刃卷雷霆」处于冷却中，使自身受到伤害降低 20%。"
	atkByLv := []int32{50, 55, 55, 60, 60, 65, 75}
	critByLv := []int32{25, 30, 30, 35, 35, 40, 50}
	return SkillFullModifierRule{
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if defender == nil || dmg <= 0 || ignoreDR {
				return dmg
			}
			s3 := t12SkillByOverview(defender, 15014003)
			if s3 == nil {
				s3 = t12SkillByOverview(defender, 15014004)
			}
			if s3 != nil && s3.CurrentCD > 0 {
				return int32(int64(dmg) * 80 / 100)
			}
			return dmg
		},
		OnAttackedHit: func(_ *CombatEngine, defender, _ *CombatFighter, _, passiveSk *CombatSkill, _ int32, _ bool, _ bool, landed bool, _ *SkillExecutionResult) {
			if defender == nil || defender.IsDead || !landed || passiveSk == nil {
				return
			}
			stacks := 0
			for _, d := range defender.SkillAllDerived {
				if d.Key.Tag == "s1501401x-atk" {
					stacks++
				}
			}
			if stacks >= 8 {
				return
			}
			idx := int(passiveSk.SkillLevel) - 1
			if idx < 0 {
				idx = 0
			}
			if idx >= len(atkByLv) {
				idx = len(atkByLv) - 1
			}
			defender.SkillAllDerived = append(defender.SkillAllDerived,
				SkillAllDerivedAttr{
					Key:  SkillAllDerivedKey{Owner: defender.skillFWActor, Tag: "s1501401x-atk"},
					Mods: []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: atkByLv[idx]}},
				},
				SkillAllDerivedAttr{
					Key:  SkillAllDerivedKey{Owner: defender.skillFWActor, Tag: "s1501401x-critmul"},
					Mods: []AttrModifier{{Enum: config.BuffAttrCritMul, Value: critByLv[idx]}},
				},
			)
		},
	}
}

func init() {
	RegisterSkillFullModifierPartition("PART02", map[int32]SkillFullModifierRule{
		15014014: jinqingEW30Rule(),
	})
	RegisterSkillFullModifierPartition("PART03", map[int32]SkillFullModifierRule{
		15016103: smokoS3Rule(),
	})
}
