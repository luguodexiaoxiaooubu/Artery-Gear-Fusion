package combat

import (
	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART02", map[int32]SkillFullModifierRule{
		// D4-03: 航点 G5-5 刃魔 S3 15007783「最终黎明」命中率额外提高 50%。
		15007783: {
			HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
				if castSk != nil && ownerSk != nil && castSk == ownerSk {
					return 500
				}
				return 0
			},
		},
		// D4-08: 预留高难刃魔 15007784「破晓形态」被动：每次使用增加自身攻击力 5%，上限 50%。
		15007784: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(actor)
				if st.s15007784Stacks[ref] < 10 {
					st.s15007784Stacks[ref]++
					e.skillFullRefreshFighterDerivedLocked(actor)
				}
			},
			PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
				if e == nil || holder == nil || e.passivesDisabled {
					return nil
				}
				stacks := e.bossAuditStateLocked().s15007784Stacks[e.bossAuditActorRefLocked(holder)]
				if stacks <= 0 {
					return nil
				}
				return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: stacks * 50}}
			},
		},
		// D4-04: 航点 G10-5 突袭战隼被动 15007884「异化」：
		// 自身存在防御力大幅上升（50999102）时受到攻击，使自身获得〈追加回合〉。
		15007884: {
			OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
				if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead {
					return
				}
				if bossAuditFighterHasItemShow(defender, 50999102) {
					e.t39QueueExtraTurnPostLocked(defender)
				}
			},
		},
		// D4-05: 航点 G11-2 蛇怪 S1 15009681「生化毒刺」：
		// 攻击目标存在任意〈腐蚀〉(bsInfluence=10001) 时减少自身全部技能冷却 1 回合。
		// 仅当目标不携带 50000311（embedded after-action 规则不会触发）时由本钩子补齐，确保零双发。
		15009681: {
			PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
				if e == nil || actor == nil {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(actor)
				hadCustomCorrosion := false
				for _, t := range targets {
					if t != nil && t.Side != actor.Side && part04HasInfluence(t, 10001) && !t.HasBuff(50000311) {
						hadCustomCorrosion = true
						break
					}
				}
				if hadCustomCorrosion {
					st.s15009681PreCorrosion[ref] = true
				} else {
					delete(st.s15009681PreCorrosion, ref)
				}
			},
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				st := e.bossAuditStateLocked()
				ref := e.bossAuditActorRefLocked(actor)
				preCustom := st.s15009681PreCorrosion[ref]
				delete(st.s15009681PreCorrosion, ref)

				hasGeneric50000311 := false
				hasCustomCorrosion := false
				for _, t := range targets {
					if t == nil || t.Side == actor.Side {
						continue
					}
					if t.HasBuff(50000311) {
						hasGeneric50000311 = true
						break
					}
					if part04HasInfluence(t, 10001) {
						hasCustomCorrosion = true
					}
				}
				if hasGeneric50000311 {
					return
				}
				if hasCustomCorrosion || preCustom {
					part04AdjustAllCDsWithResultLocked(e, actor, -1, res)
				}
			},
		},
	})

	RegisterSkillFullModifierPartition("PART03", map[int32]SkillFullModifierRule{
		// D2-03: 紫章鱼·克拉肯 P1 被动 15017677：
		// 无战术型(Career=4)+30%防御；非暴击受击+50%；反击受击+50%。
		15017677: part04KrakenPassiveRule(4, true, false, false),
		// D2-03: 紫章鱼·克拉肯 P2 被动 15017678：
		// 无修复型(Career=5)+30%防御；非暴击受击+50%；自解控后易伤 50176837 +50%。
		15017678: part04KrakenPassiveRule(5, false, false, true),
	})

	RegisterSkillFullModifierPartition("PART04", map[int32]SkillFullModifierRule{
		// D3-06: 暗区 4 桎梏被动 15901106「超反击」：
		// 受到带有减益效果的角色攻击时，偏斜概率提升 70%（+700 permille）。
		15901106: {
			EvasionDelta: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill) int32 {
				if e != nil && e.passivesDisabled {
					return 0
				}
				if defender == nil || defender.IsDead || attacker == nil {
					return 0
				}
				if bossAuditCountDebuffs(attacker) > 0 {
					return 700
				}
				return 0
			},
		},
		// D3-01: 暗区 8 蔷薇姬二阶段被动 15902006：
		// (a) 受击后每存在 1 个己方目标推进自身行动条 6%；
		// (b) 受到攻击时若自身存在 >=2 个增益状态，使用「鞭挞」进行反击（反击时不偷取增益）。
		// (c) 自身回合结束时 >=2 减益 -> 清除 2 个减益 + 攻击力上升 1 回合（见 bossAuditOnActorTurnEndLocked）。
		15902006: {
			OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
				if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side {
					return
				}
				livingAllies := len(part04SortedLivingTeam(e, defender.Side))
				if livingAllies > 0 {
					e.addProceedingLocked(defender, float32(livingAllies)*0.06)
				}
				if e.t296AllowCounterLocked(attacker, castSk) && !t225HasControl(defender) && !attacker.IsDead && part01CountGainBuffs(defender) >= 2 {
					var whipSlot int32
					var whipSk *CombatSkill
					for _, slot := range skillFullSortedSkillSlots(defender) {
						sk := defender.Skills[slot]
						if sk != nil && !sk.IsPassive && (sk.OverviewID == 15902003 || sk.OverviewID == 15902001) {
							whipSlot, whipSk = slot, sk
							break
						}
					}
					if whipSk == nil {
						if s1 := defender.Skills[1]; s1 != nil && !s1.IsPassive {
							whipSlot, whipSk = 1, s1
						}
					}
					if whipSk == nil {
						if mgr := config.GetConfigManager(); mgr != nil {
							if rs := mgr.ResolveSkill(15902003, 1); rs != nil {
								whipSlot, whipSk = 1, skillFromResolved(rs)
							}
						}
					}
					if whipSk != nil {
						part04RunExtraSkill(e, defender, whipSlot, whipSk, attacker.Position, 3, true, true, "boss:15902006:whip")
					}
				}
			},
		},
		// D1-07: 竖琴师 Stg 9 被动 15980141「合奏」：
		// 在自身受到攻击后，若场上没有其他己方目标存活，则减少所有技能冷却时间 1 回合（每回合限 1 次）。
		15980141: {
			OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, res *SkillExecutionResult) {
				if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.Side == defender.Side {
					return
				}
				if bossAuditHasOtherLivingAllyLocked(e, defender) {
					return
				}
				st := e.bossAuditStateLocked()
				rk := part04RoundKey(e, defender)
				if st.s15980141Round[rk] {
					return
				}
				st.s15980141Round[rk] = true
				part04AdjustAllCDsWithResultLocked(e, defender, -1, res)
			},
		},
	})
}

// bossAuditEngineState holds per-battle state for Wave C1 Boss audit fixes
// and HOLD-BOSS calibrated rules on CombatEngine.
type bossAuditEngineState struct {
	s15980141Round         map[part04BattleRoundKey]bool
	s15981656CounterStack  map[SkillFWActorRef]int32
	s15016488TurnCount     map[SkillFWActorRef]int32
	s15016675HadShield     map[SkillFWActorRef]bool
	s15007784Stacks        map[SkillFWActorRef]int32
	s15009681PreCorrosion  map[SkillFWActorRef]bool
	s15016678RollSeq       map[SkillFWActorRef]uint16
	s15980441Stacks        map[SkillFWActorRef]int32
	s15981822CastDmg       map[SkillFWActorRef]int32
	s15101409PreEffLen     map[SkillFWActorRef]int
	s15901010HitStacks     map[SkillFWActorRef]int32
	s15901010FieldTurns    map[SkillFWActorRef]int32
	s15901010AtkStacks     map[SkillFWActorRef]int32
	s15901105Stacks        map[SkillFWActorRef]int32
	s15901603AtkStacks     map[SkillFWActorRef]int32
	s15900906CritStacks    map[SkillFWActorRef]int32
	s15900907CritDmgStacks map[SkillFWActorRef]int32
	s15902007AtkStacks     map[SkillFWActorRef]int32
	s15005084HealOnce      map[SkillFWActorRef]bool
	s15007683PreDebuffs    map[SkillFWActorRef]int32
	s15007484LastHitDmg    map[SkillFWActorRef]int32
	s15003485LastHitDmg    map[SkillFWActorRef]int32
	s15003486AtkCount      map[SkillFWActorRef]int32
	s15904203PreShield     map[SkillFWActorRef]bool
}

func (e *CombatEngine) bossAuditStateLocked() *bossAuditEngineState {
	if e == nil {
		return nil
	}
	if st := e.bossAuditState.Load(); st != nil {
		return st
	}
	st := &bossAuditEngineState{
		s15980141Round:         make(map[part04BattleRoundKey]bool),
		s15981656CounterStack:  make(map[SkillFWActorRef]int32),
		s15016488TurnCount:     make(map[SkillFWActorRef]int32),
		s15016675HadShield:     make(map[SkillFWActorRef]bool),
		s15007784Stacks:        make(map[SkillFWActorRef]int32),
		s15009681PreCorrosion:  make(map[SkillFWActorRef]bool),
		s15016678RollSeq:       make(map[SkillFWActorRef]uint16),
		s15980441Stacks:        make(map[SkillFWActorRef]int32),
		s15981822CastDmg:       make(map[SkillFWActorRef]int32),
		s15101409PreEffLen:     make(map[SkillFWActorRef]int),
		s15901010HitStacks:     make(map[SkillFWActorRef]int32),
		s15901010FieldTurns:    make(map[SkillFWActorRef]int32),
		s15901010AtkStacks:     make(map[SkillFWActorRef]int32),
		s15901105Stacks:        make(map[SkillFWActorRef]int32),
		s15901603AtkStacks:     make(map[SkillFWActorRef]int32),
		s15900906CritStacks:    make(map[SkillFWActorRef]int32),
		s15900907CritDmgStacks: make(map[SkillFWActorRef]int32),
		s15902007AtkStacks:     make(map[SkillFWActorRef]int32),
		s15005084HealOnce:      make(map[SkillFWActorRef]bool),
		s15007683PreDebuffs:    make(map[SkillFWActorRef]int32),
		s15007484LastHitDmg:    make(map[SkillFWActorRef]int32),
		s15003485LastHitDmg:    make(map[SkillFWActorRef]int32),
		s15003486AtkCount:      make(map[SkillFWActorRef]int32),
		s15904203PreShield:     make(map[SkillFWActorRef]bool),
	}
	e.bossAuditState.Store(st)
	return st
}

func (e *CombatEngine) bossAuditActorRefLocked(f *CombatFighter) SkillFWActorRef {
	if f == nil {
		return SkillFWActorRef{}
	}
	return part04Key(e, f).ref
}

func bossAuditHasOtherLivingAllyLocked(e *CombatEngine, self *CombatFighter) bool {
	if e == nil || self == nil {
		return false
	}
	for _, ally := range part04SortedLivingTeam(e, self.Side) {
		if ally != nil && ally != self && !ally.IsDead {
			return true
		}
	}
	return false
}

// bossAuditCountDebuffs counts active debuff & control buffs (bsType 2/4 or control, excluding marks).
func bossAuditCountDebuffs(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	var cnt int32
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if isDebuffBuffState(b.StateID) {
			cnt++
		}
	}
	return cnt
}

// bossAuditFighterHasItemShow reports whether f has an active buff whose BuffstateData.ItemShow == itemShowID.
func bossAuditFighterHasItemShow(f *CombatFighter, itemShowID int32) bool {
	if f == nil || itemShowID <= 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.ItemShow == itemShowID {
			return true
		}
	}
	return false
}

// bossAuditHasKrakenControl reports whether f carries any Stun (5102), Downtime (5101), or SkillLock (5103).
func bossAuditHasKrakenControl(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if b.StateID == t225StStun || b.StateID == 50999602 || b.StateID == 50000221 || b.StateID == 50000231 {
			return true
		}
		if mgr == nil {
			continue
		}
		if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil {
			if cfg.Influence == BuffInfluenceStun || cfg.Influence == BuffInfluenceDowntime || cfg.Influence == BuffInfluenceSkillLock {
				return true
			}
		}
	}
	return false
}

// bossAuditRemoveKrakenControlLocked removes all Stun (5102), Downtime (5101), and SkillLock (5103) buffs.
func (e *CombatEngine) bossAuditRemoveKrakenControlLocked(f *CombatFighter) int {
	if e == nil || f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	return e.removeFighterBuffsLocked(f, "boss_kraken_cleanse_control", func(b *CombatBuff) bool {
		if b.Duration <= 0 {
			return false
		}
		if b.StateID == t225StStun || b.StateID == 50999602 || b.StateID == 50000221 || b.StateID == 50000231 {
			return true
		}
		if mgr != nil {
			if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil {
				if cfg.Influence == BuffInfluenceStun || cfg.Influence == BuffInfluenceDowntime || cfg.Influence == BuffInfluenceSkillLock {
					return true
				}
			}
		}
		return false
	})
}

// bossAuditOnActorTurnStartLocked runs Wave C1 Boss turn-start lifecycle resets:
//   - Kraken P2 (15017678 / 15904208 / 15904308): clear 50176837 vulnerability on own turn start.
//   - Blue Swallow P2 (15016488): reset per-own-turn saturation trigger counter.
func (e *CombatEngine) bossAuditOnActorTurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	if actor.HasBuff(50176837) {
		e.removeFighterBuffsLocked(actor, "boss_kraken_clear_vuln", func(b *CombatBuff) bool {
			return b.StateID == 50176837
		})
	}
	st := e.bossAuditStateLocked()
	delete(st.s15016488TurnCount, e.bossAuditActorRefLocked(actor))
	e.holdBossOnActorTurnStartLocked(actor)
}

// bossAuditOnActorTurnEndLocked runs Wave C1 Boss turn-end lifecycle triggers:
//   - D3-01: Rose Princess P2 (15902006) own turn end: if >=2 debuffs -> cleanse 2 debuffs + AtkUp 1t.
//   - D2-04: Yellow/Blue Kraken P2 (15904208 / 15904308) any turn end: cleanse Stun/Downtime/SkillLock
//     (by bsInfluence 5101/5102/5103, not only hardcoded StateIDs) + apply 50176837 (+50% dmg taken until next own turn start).
func (e *CombatEngine) bossAuditOnActorTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	e.holdBossOnActorTurnEndLocked(actor)
	if e.passivesDisabled {
		return
	}
	if !actor.IsDead && skillFullFighterHoldsSkillLocked(actor, 15902006) != nil {
		if bossAuditCountDebuffs(actor) >= 2 {
			e.ExecuteDispelLocked(actor, 2, 2)
			part04ApplyBuffDirect(e, actor, actor, 50000001, 1, "boss:15902006:atkup")
		}
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, holder := range skillFullSortedFightersLocked(team) {
			if holder == nil || holder.IsDead {
				continue
			}
			if skillFullFighterHoldsSkillLocked(holder, 15904208, 15904308) == nil {
				continue
			}
			if bossAuditHasKrakenControl(holder) {
				e.bossAuditRemoveKrakenControlLocked(holder)
				part04ApplyBuffDirect(e, holder, holder, 50176837, 2, "boss:kraken:vuln")
			}
		}
	}
}

// bossAuditHolderPreCastDispelLocked handles pre-damage holder passive dispels:
//   - D1-09: Iron Maiden Stg 10/11 (15980442 / 15980443) attacking while an Electric (Element=3)
//     enemy exists -> dispel ALL buffs on all living foes BEFORE damage.
func (e *CombatEngine) bossAuditHolderPreCastDispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || sk == nil || sk.IsPassive || sk.BoxType != 1 {
		return
	}
	if skillFullFighterHoldsSkillLocked(actor, 15980442, 15980443) == nil {
		return
	}
	hasElectric := false
	for _, t := range targets {
		if t != nil && t.Side != actor.Side && t.Element == 3 {
			hasElectric = true
			break
		}
	}
	if !hasElectric {
		for _, foe := range e.t47LivingFoesLocked(actor) {
			if foe.Element == 3 {
				hasElectric = true
				break
			}
		}
	}
	if hasElectric {
		for _, foe := range e.t47LivingFoesLocked(actor) {
			e.removeFighterBuffsByTypeLocked(foe, 1, -1)
		}
	}
}

// bossAuditSharePct returns the 30% ally damage share for Octopus passive 15981651..56 and 15980241..43 (D1-05).
func bossAuditSharePct(sharer, victim *CombatFighter) (float64, bool) {
	if sharer == nil || victim == nil || sharer == victim || sharer.Side != victim.Side || sharer.IsDead {
		return 0, false
	}
	for _, slot := range skillFullSortedSkillSlots(sharer) {
		sk := sharer.Skills[slot]
		if sk == nil {
			continue
		}
		if (sk.OverviewID >= 15981651 && sk.OverviewID <= 15981656) || (sk.OverviewID >= 15980241 && sk.OverviewID <= 15980243) {
			return 30.0, true
		}
	}
	return 0, false
}

// bossAuditOnAnyCounterExecutedLocked increments 15981656 counter stacks (cap 10) whenever any counter executes (D1-05).
func (e *CombatEngine) bossAuditOnAnyCounterExecutedLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	st := e.bossAuditStateLocked()
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range skillFullSortedFightersLocked(team) {
			if f == nil || f.IsDead {
				continue
			}
			if skillFullFighterHoldsSkillLocked(f, 15981656) == nil {
				continue
			}
			ref := e.bossAuditActorRefLocked(f)
			if st.s15981656CounterStack[ref] < 10 {
				st.s15981656CounterStack[ref]++
				e.skillFullRefreshFighterDerivedLocked(f)
			}
		}
	}
}

func (e *CombatEngine) bossAudit15981656StacksLocked(f *CombatFighter) int32 {
	if e == nil || f == nil || e.passivesDisabled {
		return 0
	}
	return e.bossAuditStateLocked().s15981656CounterStack[e.bossAuditActorRefLocked(f)]
}

// bossAuditAfterAttackCompleteLocked runs after HitStep & ApplyStep complete:
//   - D1-05: clear 15981656 counter-accumulated HitRate/Acc stacks after the holder completes an attack.
//   - D1-09: deduplicate embedded "s15980441-def" derived DEF if visible undispellable 150980413 is present.
func (e *CombatEngine) bossAuditAfterAttackCompleteLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil {
		return
	}
	if actor != nil && sk != nil && !sk.IsPassive && sk.BoxType == 1 && skillFullFighterHoldsSkillLocked(actor, 15981656) != nil {
		st := e.bossAuditStateLocked()
		ref := e.bossAuditActorRefLocked(actor)
		if st.s15981656CounterStack[ref] > 0 {
			delete(st.s15981656CounterStack, ref)
			e.skillFullRefreshFighterDerivedLocked(actor)
		}
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range skillFullSortedFightersLocked(team) {
			if f == nil || len(f.SkillAllDerived) == 0 || !f.HasBuff(150980413) {
				continue
			}
			kept := f.SkillAllDerived[:0]
			for _, entry := range f.SkillAllDerived {
				if entry.Key.Tag == "s15980441-def" {
					continue
				}
				kept = append(kept, entry)
			}
			f.SkillAllDerived = kept
		}
	}
}

// bossAuditEnemyATBGainScaleLocked returns 0.0 when any living opposing unit holds
// Element Tower 50/60F Catball Commander passive 15100407 / 15100408 / 15100409 (D3-07).
func (e *CombatEngine) bossAuditEnemyATBGainScaleLocked(actor *CombatFighter) float32 {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead {
		return 1.0
	}
	for _, foe := range e.t47LivingFoesLocked(actor) {
		if skillFullFighterHoldsSkillLocked(foe, 15100407, 15100408, 15100409) != nil {
			return 0.0
		}
	}
	return 1.0
}

// bossAuditNonPassiveSpd computes a fighter's speed excluding passive / SkillAllDerived / enrage bonuses (D2-09: 15016686).
func bossAuditNonPassiveSpd(f *CombatFighter) int32 {
	if f == nil {
		return 1
	}
	var flatAdd, varyPerMille int32
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		for _, m := range b.Mods {
			switch m.Enum {
			case config.BuffAttrSpd:
				flatAdd += m.Value
			case config.BuffAttrSpdVary:
				varyPerMille += m.Value
			}
		}
	}
	val := float64(f.Speed+flatAdd) * (1.0 + float64(varyPerMille)/1000.0)
	if val < 1 {
		return 1
	}
	return int32(val)
}

// bossAudit15016675PreCastLocked executes 15016675 pre-damage shield strip, 2-buff dispel, and resist/immunity-gated 30% knockback (D2-10).
func (e *CombatEngine) bossAudit15016675PreCastLocked(actor *CombatFighter, targets []*CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	st := e.bossAuditStateLocked()
	ref := e.bossAuditActorRefLocked(actor)
	if !part01HasShield(actor) {
		delete(st.s15016675HadShield, ref)
		return
	}
	st.s15016675HadShield[ref] = true
	e.removeFighterBuffsLocked(actor, "part03_15016675_strip_shield", func(b *CombatBuff) bool {
		return isShieldBuffState(b.StateID)
	})
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		e.ExecuteDispelLocked(t, 1, 2)
		if part04HasInfluence(t, BuffInfluenceImmunity) {
			e.queueImmunityFloatLocked(t)
			continue
		}
		if e.stateResistBlockLocked(actor, t, resistGateSpec{LegacyHostile: true}, "part03:15016675:knockback", uint16(t.Position)) != resistNotBlocked {
			e.t302QueueResistLocked(t)
			continue
		}
		e.addProceedingLocked(t, -0.30)
	}
}

func (e *CombatEngine) bossAudit15016675HadShieldLocked(actor *CombatFighter) bool {
	if e == nil || actor == nil {
		return false
	}
	return e.bossAuditStateLocked().s15016675HadShield[e.bossAuditActorRefLocked(actor)]
}

func (e *CombatEngine) bossAudit15016675ClearLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	delete(e.bossAuditStateLocked().s15016675HadShield, e.bossAuditActorRefLocked(actor))
}

// bossAudit15910605TurnEndLocked implements Ghidorah 100F passive 15910605「明火」(D3-08):
//   - If holder already has both AtkUp (50999001) and DefUp (50999002), replace them with AtkUpBig (150910610) & DefUpBig (150910611) 2t.
//   - Otherwise grant ONLY AtkUp (150910608) & DefUp (150910609) 2t.
func (e *CombatEngine) bossAudit15910605TurnEndLocked(holder *CombatFighter) {
	if e == nil || holder == nil || holder.IsDead || e.passivesDisabled {
		return
	}
	hasAtkUp := bossAuditFighterHasItemShow(holder, 50999001)
	hasDefUp := bossAuditFighterHasItemShow(holder, 50999002)
	if hasAtkUp && hasDefUp {
		mgr := config.GetConfigManager()
		e.removeFighterBuffsLocked(holder, "boss_15910605_upgrade", func(b *CombatBuff) bool {
			if b.Duration <= 0 || mgr == nil {
				return false
			}
			st, ok := mgr.GetBuffState(b.StateID)
			return ok && st != nil && (st.ItemShow == 50999001 || st.ItemShow == 50999002)
		})
		part04ApplyBuffDirect(e, holder, holder, 150910610, 2, "boss:15910605:atklarge")
		part04ApplyBuffDirect(e, holder, holder, 150910611, 2, "boss:15910605:deflarge")
		return
	}
	part04ApplyBuffDirect(e, holder, holder, 150910608, 2, "boss:15910605:atkup")
	part04ApplyBuffDirect(e, holder, holder, 150910609, 2, "boss:15910605:defup")
}

// bossAuditTriggerSaturationLocked executes「饱和攻击」(15016475 / 15016485) extra attack for Swallow P2 (D2-07).
func (e *CombatEngine) bossAuditTriggerSaturationLocked(holder *CombatFighter, satSkillID int32, targetPos int32, oncePerOwnTurn bool, tag string) {
	if e == nil || e.passivesDisabled || holder == nil || holder.IsDead || e.t35Draining {
		return
	}
	if part01CountGainBuffs(holder) <= 0 {
		return
	}
	if oncePerOwnTurn {
		st := e.bossAuditStateLocked()
		ref := e.bossAuditActorRefLocked(holder)
		if st.s15016488TurnCount[ref] >= 1 {
			return
		}
		st.s15016488TurnCount[ref]++
	}
	var satSlot int32
	var satSk *CombatSkill
	for _, slot := range skillFullSortedSkillSlots(holder) {
		sk := holder.Skills[slot]
		if sk != nil && sk.OverviewID == satSkillID {
			satSlot, satSk = slot, sk
			break
		}
	}
	if satSk == nil {
		if mgr := config.GetConfigManager(); mgr != nil {
			if rs := mgr.ResolveSkill(satSkillID, 1); rs != nil {
				satSlot, satSk = 2, skillFromResolved(rs)
			}
		}
	}
	if satSk == nil {
		return
	}
	if targetPos <= 0 {
		if foes := e.t47LivingFoesLocked(holder); len(foes) > 0 {
			targetPos = foes[0].Position
		}
	}
	if targetPos <= 0 {
		return
	}
	part04RunExtraSkill(e, holder, satSlot, satSk, targetPos, 4, false, false, tag)
}

// bossAuditIsWhiteTwin reports whether f is White Twin 希尔娜 (D1-06).
func bossAuditIsWhiteTwin(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	if skillFullFighterHoldsSkillLocked(f, 15981861, 15981862, 15981863, 15981864, 15981870) != nil {
		return true
	}
	return f.ShowID == 20900018
}
