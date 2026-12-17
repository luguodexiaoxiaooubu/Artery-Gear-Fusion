package combat

import (
	"sync"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART01", wave2NpBPart01Rules)
	RegisterSkillFullModifierPartition("PART04", wave2NpBPart04Rules)
}

var wave2NpBPart01Rules = map[int32]SkillFullModifierRule{
	// B26: Activity/Story Boss Asura 「化身修罗」 (15004698 Simple / 15004699 Normal):
	// I18n: 「修罗模式：生命值低于50%时，进入『修罗模式』，技能效果获得提升。」
	// Skillsum 11904607/11904608 (skillType=2, branch=13904607/13904608); evolSkill 15004692/94/96 -> 15004693/95/97.
	15004698: wave2NpBAsuraMorphRule(),
	15004699: wave2NpBAsuraMorphRule(),
}

// wave2NpBRecordBoundaryPatchLocked dedup-appends f into pendingBoundaryPatches so the next
// 6016 RoundStart_S2C_Push delivers an updated CombatUnitDataBag via Patchlist (DelayDisplayPatch).
func wave2NpBRecordBoundaryPatchLocked(e *CombatEngine, f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	for _, p := range e.pendingBoundaryPatches {
		if p.Side == f.Side && p.Pos == f.Position {
			return
		}
	}
	e.pendingBoundaryPatches = append(e.pendingBoundaryPatches, DeadUnit{Side: f.Side, Pos: f.Position})
}

// wave2NpBBuildMorphCastLocked constructs a non-passive, zero-CD, Passives=nil clone of a boss
// morph passive (matching phase3bS04NightWitchMorphCastLocked / t249Heal15902005Locked) so
// t35RunExtraLocked emits a real skillType=2 stage in 6018 Fightlist without re-attaching stripped
// 5004 Immortal passives.
func wave2NpBBuildMorphCastLocked(boss *CombatFighter, passiveSk *CombatSkill) (*CombatSkill, int32) {
	if boss == nil || passiveSk == nil {
		return nil, 0
	}
	slot := int32(0)
	for _, s := range skillFullSortedSkillSlots(boss) {
		if cur := boss.Skills[s]; cur != nil && cur.OverviewID == passiveSk.OverviewID {
			slot = s
			break
		}
	}
	if slot == 0 {
		slot = passiveSk.SkillPos
	}
	if slot == 0 {
		slot = 4
	}
	base := passiveSk
	if base.SumID <= 0 || base.SkillType == 0 || base.BranchID <= 0 {
		lv := base.SkillLevel
		if lv <= 0 {
			lv = 1
		}
		if mgr := config.GetConfigManager(); mgr != nil {
			if rs := mgr.ResolveSkill(base.OverviewID, lv); rs != nil {
				if resolved := skillFromResolved(rs); resolved != nil {
					base = resolved
				}
			}
		}
	}
	morphCast := *base
	morphCast.IsPassive = false
	morphCast.Cooldown = 0
	morphCast.CurrentCD = 0
	morphCast.Passives = nil
	return &morphCast, slot
}

// wave2NpBExecuteMorphLocked executes a boss morph either via a 6018 stageparam=4 extra stage
// (when e.inStage) or directly + 6016 boundary Patchlist/heal wire (when !e.inStage, e.g. DOT/aux boundary).
func (e *CombatEngine) wave2NpBExecuteMorphLocked(boss *CombatFighter, passiveSk *CombatSkill, keyPrefix string, healed int32) {
	if e == nil || boss == nil || boss.IsDead || passiveSk == nil {
		return
	}
	morphCast, morphSlot := wave2NpBBuildMorphCastLocked(boss, passiveSk)
	if e.inStage && morphCast != nil && morphSlot > 0 {
		ran := e.t35RunExtraLocked(t35ExtraReq{
			actor:            boss.ID,
			actorRef:         t35ActorRefForEngineLocked(e, boss),
			actorRefRequired: true,
			slot:             morphSlot,
			targetPos:        boss.Position,
			stageparam:       4,
			key:              t35EventKey(keyPrefix, boss.ID, passiveSk.OverviewID) + "|wave=" + itoa32(e.Wave),
			skill:            morphCast,
		})
		if ran {
			return
		}
	}
	useSk := passiveSk
	if morphCast != nil {
		useSk = morphCast
	}
	e.morphLocked(boss, useSk, nil)
	if !e.inStage {
		if healed > 0 && IsValidBuffEffectID(genericHealBuffEffectID) {
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(boss.Side),
				Pos:      boss.Position,
				EffectID: genericHealBuffEffectID,
				Param1:   float32(healed),
				Param2:   float32(boss.HP),
				Param3:   float32(boss.Shield),
			})
		}
		wave2NpBRecordBoundaryPatchLocked(e, boss)
	}
}

// wave2NpBSummonFromSkillSumLocked resolves verified SkillsumData.stParam SummonSpecs and summons
// minions onto caster's team (skipping caster.Position so synthetic 1-enemy fixtures never overwrite boss).
func (e *CombatEngine) wave2NpBSummonFromSkillSumLocked(caster *CombatFighter, sumID, sourceOvID int32, res *SkillExecutionResult) {
	if e == nil || caster == nil || caster.IsDead || sumID <= 0 {
		return
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return
	}
	sum, ok := cfgMgr.GetSkillSum(sumID)
	if !ok || sum == nil {
		return
	}
	rawSpecs := sum.SummonSpecs()
	if len(rawSpecs) == 0 {
		return
	}
	specs := make([]config.SummonSpec, 0, len(rawSpecs))
	for _, sp := range rawSpecs {
		if sp.PosIndex == caster.Position {
			continue
		}
		specs = append(specs, sp)
	}
	if len(specs) == 0 {
		return
	}
	e.summonLocked(caster, &CombatSkill{
		OverviewID:  sourceOvID,
		SumID:       sumID,
		SkillType:   SkillTypeSummon,
		SummonSpecs: specs,
	}, res)
}

func wave2NpBAsuraMorphRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
				return
			}
			if castSk != nil && castSk.IsPassive {
				return
			}
			maxHP := defender.EffectiveMaxHP()
			if maxHP <= 0 || int64(defender.HP)*2 >= int64(maxHP) {
				return
			}
			st := wave2NpBStateForEngine(e)
			ref := e.SkillFWLiveLocked().ActorLocked(defender)
			st.mu.Lock()
			if st.onceMorph[ref] {
				st.mu.Unlock()
				return
			}
			st.onceMorph[ref] = true
			st.mu.Unlock()

			e.wave2NpBExecuteMorphLocked(defender, passiveSk, "wave2npb:asura:morph", 0)
		},
	}
}

type wave2NpBEngineState struct {
	mu               sync.Mutex
	ownTurns15704103 map[SkillFWActorRef]int32
	last15704103Turn map[SkillFWActorRef]uint64
	onceMorph        map[SkillFWActorRef]bool
}

func wave2NpBStateForEngine(e *CombatEngine) *wave2NpBEngineState {
	if e == nil {
		return nil
	}
	if st := e.wave2NpBState.Load(); st != nil {
		return st
	}
	st := &wave2NpBEngineState{
		ownTurns15704103: make(map[SkillFWActorRef]int32),
		last15704103Turn: make(map[SkillFWActorRef]uint64),
		onceMorph:        make(map[SkillFWActorRef]bool),
	}
	if e.wave2NpBState.CompareAndSwap(nil, st) {
		return st
	}
	return e.wave2NpBState.Load()
}

var wave2NpBPart04Rules = map[int32]SkillFullModifierRule{
	15704103: {
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || e.passivesDisabled || holder == nil || holder.IsDead {
				return nil
			}
			st := wave2NpBStateForEngine(e)
			ref := t35ActorRefForEngineLocked(e, holder)
			st.mu.Lock()
			turns := st.ownTurns15704103[ref]
			st.mu.Unlock()
			if turns < 15 {
				return nil
			}
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: 10000}}
		},
	},
	15900406: wave2NpBCageMorphRule(),
	15900413: wave2NpBCageMorphRule(),
	15910406: wave2NpB90FCageMorphRule(),
	15901804: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
				return
			}
			if castSk == nil || castSk.IsPassive {
				return
			}
			e.wave2NpBTrigger15901804MorphLocked(defender, attacker, passiveSk, res)
		},
	},
}

func (e *CombatEngine) wave2NpBTrigger15901804MorphLocked(defender, attacker *CombatFighter, passiveSk *CombatSkill, res *SkillExecutionResult) bool {
	if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
		return false
	}
	maxHP := defender.EffectiveMaxHP()
	if maxHP <= 0 || int64(defender.HP)*2 >= int64(maxHP) {
		return false
	}
	st := wave2NpBStateForEngine(e)
	ref := e.SkillFWLiveLocked().ActorLocked(defender)
	st.mu.Lock()
	if st.onceMorph[ref] {
		st.mu.Unlock()
		return false
	}
	st.onceMorph[ref] = true
	st.mu.Unlock()

	e.ExecuteDispelLocked(defender, 2, 0)
	rawHeal := maxHP * 30 / 100
	if rawHeal < 1 {
		rawHeal = 1
	}
	healed := skillFullHealFighterLocked(e, defender, defender, rawHeal, res)
	e.removeFighterBuffsLocked(defender, "wave2_np_b_morph_strip", func(b *CombatBuff) bool {
		return b.StateID == 150901806
	})
	if len(passiveSk.Passives) > 0 {
		keptPassives := make([]int32, 0, len(passiveSk.Passives))
		for _, pid := range passiveSk.Passives {
			if pid == 150901806 {
				continue
			}
			keptPassives = append(keptPassives, pid)
		}
		passiveSk.Passives = keptPassives
	}
	// B17: emit real 15901804/11901804 (skillType=2) morph stage in 6018 (or boundary patch on !inStage).
	e.wave2NpBExecuteMorphLocked(defender, passiveSk, "wave2npb:15901804:morph", healed)
	e.removeFighterBuffsLocked(defender, "wave2_np_b_morph_strip", func(b *CombatBuff) bool {
		return b.StateID == 150901806
	})
	// B20: I18n 「召唤新的部下」 via verified Skillsum 11901810 (「双子黑atk2首次变身后召唤技能」, 20163113 pos 1/2).
	e.wave2NpBSummonFromSkillSumLocked(defender, 11901810, passiveSk.OverviewID, res)

	// B20: I18n 「使用『野蛮生长』(15901806)进行追加攻击」 (NOT 15901805 「代价偿还」).
	// Note: 「该次攻击伤害降低」 has no numeric percentage in Skillbranch 13901806/13901810 or I18n; do not fabricate one.
	if e.inStage {
		var growSlot int32
		var growSk *CombatSkill
		for _, slot := range skillFullSortedSkillSlots(defender) {
			if s := defender.Skills[slot]; s != nil && s.OverviewID == 15901806 {
				growSlot = slot
				growSk = s
				break
			}
		}
		if growSk != nil {
			var tgt *CombatFighter
			if attacker != nil && !attacker.IsDead && attacker.HP > 0 && attacker.Side != defender.Side {
				tgt = attacker
			} else if foes := e.t47LivingFoesLocked(defender); len(foes) > 0 {
				tgt = foes[0]
			}
			if tgt != nil {
				// Zero-CD clone so 15901806's initCD=3 never blocks the morph follow-up cast or alters real CD.
				growCast := *growSk
				growCast.Cooldown = 0
				growCast.CurrentCD = 0
				e.t35RunExtraLocked(t35ExtraReq{
					actor:            defender.ID,
					actorRef:         t35ActorRefForEngineLocked(e, defender),
					actorRefRequired: true,
					slot:             growSlot,
					targetPos:        tgt.Position,
					key:              "wave2npb:15901804:grow|" + itoa32(defender.ID) + "|" + itoa32(tgt.ID) + "|" + itoa32(e.Round),
					stageparam:       4,
					skill:            &growCast,
				})
			}
		}
	}
	return true
}

func (e *CombatEngine) wave2NpBTriggerCageMorphLocked(defender *CombatFighter, passiveSk *CombatSkill, res *SkillExecutionResult) bool {
	if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
		return false
	}
	maxHP := defender.EffectiveMaxHP()
	if maxHP <= 0 || int64(defender.HP)*2 >= int64(maxHP) {
		return false
	}
	st := wave2NpBStateForEngine(e)
	ref := e.SkillFWLiveLocked().ActorLocked(defender)
	st.mu.Lock()
	if st.onceMorph[ref] {
		st.mu.Unlock()
		return false
	}
	st.onceMorph[ref] = true
	st.mu.Unlock()

	e.ExecuteDispelLocked(defender, 2, 0)
	rawHeal := maxHP * 10 / 100
	if rawHeal < 1 {
		rawHeal = 1
	}
	healed := skillFullHealFighterLocked(e, defender, defender, rawHeal, res)
	if defender.Proceeding > 0 {
		e.addProceedingBypassResistLocked(defender, -defender.Proceeding)
	}
	for _, foe := range e.t47LivingFoesLocked(defender) {
		out := e.singleHitDamageWithKindLocked(defender, foe, defender.EffectiveAtk(), 1.0, passiveSk, oathAttackFollowup)
		if out.Dmg < 1 {
			out.Dmg = 1
		}
		skillFullDealBonusDamageOutcomeLocked(e, defender, foe, out, res)
	}
	// B19: I18n 「并重新召唤自己的部下」 from verified Skillsum 11900404 (Normal) / 11900412 (Hard).
	summonSumID := int32(11900404)
	if passiveSk.OverviewID == 15900413 {
		summonSumID = 11900412
	}
	e.wave2NpBSummonFromSkillSumLocked(defender, summonSumID, passiveSk.OverviewID, res)
	// B17: emit real 15900406/11900406 or 15900413/11900411 (skillType=2) morph stage in 6018 (or boundary patch on !inStage).
	e.wave2NpBExecuteMorphLocked(defender, passiveSk, "wave2npb:cage:morph", healed)
	return true
}

func wave2NpBCageMorphRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			e.wave2NpBTriggerCageMorphLocked(defender, passiveSk, res)
		},
	}
}

func (e *CombatEngine) wave2NpBTrigger90FCageMorphLocked(defender *CombatFighter, passiveSk *CombatSkill, res *SkillExecutionResult) bool {
	if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || passiveSk == nil {
		return false
	}
	maxHP := defender.EffectiveMaxHP()
	if maxHP <= 0 || int64(defender.HP)*2 >= int64(maxHP) {
		return false
	}
	st := wave2NpBStateForEngine(e)
	ref := e.SkillFWLiveLocked().ActorLocked(defender)
	st.mu.Lock()
	if st.onceMorph[ref] {
		st.mu.Unlock()
		return false
	}
	st.onceMorph[ref] = true
	st.mu.Unlock()

	e.ExecuteDispelLocked(defender, 2, 0)
	e.removeFighterBuffsLocked(defender, "wave2_np_b_cage_strip", func(b *CombatBuff) bool {
		return b.StateID == 150910404
	})
	if len(passiveSk.Passives) > 0 {
		keptPassives := make([]int32, 0, len(passiveSk.Passives))
		for _, pid := range passiveSk.Passives {
			if pid == 150910404 {
				continue
			}
			keptPassives = append(keptPassives, pid)
		}
		passiveSk.Passives = keptPassives
	}
	// User-authorized calibration (2026-11-28): heal 30% EffectiveMaxHP on morph (matches 15901804).
	rawHeal := maxHP * 30 / 100
	if rawHeal < 1 {
		rawHeal = 1
	}
	healed := skillFullHealFighterLocked(e, defender, defender, rawHeal, res)
	// B17: emit real 15910406/11910406 (skillType=2) morph stage in 6018 (or boundary patch on !inStage).
	e.wave2NpBExecuteMorphLocked(defender, passiveSk, "wave2npb:tower90:morph", healed)
	return true
}

// wave2NpB90FCageMorphRule wires 15910406 (Tower 90F Boss Iron Cage 「癫狂」):
// when hit and HP < 50% (once per battle), cleanse all debuffs, remove the
// permanent Immortal passive state 150910404 (bsInfluence=5004), heal 30% EffectiveMaxHP
// (user-authorized calibration 2026-11-28, matching 15901804), and morph to
// Phase 2 skills (15910407 / 15910408 per Skillsum 11910406 stParam / evolSkill).
func wave2NpB90FCageMorphRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			e.wave2NpBTrigger90FCageMorphLocked(defender, passiveSk, res)
		},
	}
}

// wave2NpBCheckLethalProtectMorphLocked (B18) dispatches the boss morph transition when lethal
// DOT (buff_tick.go) or aux/counter/chase damage (text_derived_t64.go) clamped an unmorphed
// 15910406 / 15900406 / 15900413 / 15901804 boss to HP=1 via 5004 Immortal or
// wave2NpBLethalMorphProtectLocked, eliminating permanent 1-HP soft-locks.
func (e *CombatEngine) wave2NpBCheckLethalProtectMorphLocked(f, attacker *CombatFighter, res *SkillExecutionResult) bool {
	if e == nil || e.passivesDisabled || f == nil || f.IsDead {
		return false
	}
	if sk := skillFullFighterHoldsSkillLocked(f, 15910406); sk != nil {
		return e.wave2NpBTrigger90FCageMorphLocked(f, sk, res)
	}
	if sk := skillFullFighterHoldsSkillLocked(f, 15900406, 15900413); sk != nil {
		return e.wave2NpBTriggerCageMorphLocked(f, sk, res)
	}
	if sk := skillFullFighterHoldsSkillLocked(f, 15901804); sk != nil {
		return e.wave2NpBTrigger15901804MorphLocked(f, attacker, sk, res)
	}
	return false
}

// wave2NpBOnTurnEndLocked increments own-turn counter for 15704103 (deduped by roundStartTurnID),
// refreshes PassiveDerived so the +1000% ATK bonus activates at >=15 own turns, and dispatches
// calibrated turn-end hooks (115000007/15900304 dead-holder aura cleanup, 15600203, 15901005).
func (e *CombatEngine) wave2NpBOnTurnEndLocked(actor *CombatFighter) {
	if e == nil || e.passivesDisabled || actor == nil {
		return
	}
	e.calibOnActorTurnEndLocked(actor)
	if actor.IsDead || skillFullFighterHoldsSkillLocked(actor, 15704103) == nil {
		return
	}
	st := wave2NpBStateForEngine(e)
	ref := t35ActorRefForEngineLocked(e, actor)
	turnID := e.roundStartTurnID
	st.mu.Lock()
	if turnID > 0 && st.last15704103Turn[ref] == turnID {
		st.mu.Unlock()
		return
	}
	st.last15704103Turn[ref] = turnID
	st.ownTurns15704103[ref]++
	st.mu.Unlock()
	e.skillFullRefreshAllPassiveDerivedLocked()
}

// wave2NpBNarrowSpecsLocked gates 15901007 and 15901013 AtkUp vs AtkUpL specs by whether
// any living foe currently holds a gain buff.
func (e *CombatEngine) wave2NpBNarrowSpecsLocked(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if e == nil || actor == nil || sk == nil || len(specs) == 0 {
		return specs
	}
	if sk.OverviewID != 15901007 && sk.OverviewID != 15901013 {
		return specs
	}
	anyFoeHasBuff := false
	for _, foe := range e.t47LivingFoesLocked(actor) {
		if part01CountGainBuffs(foe) > 0 {
			anyFoeHasBuff = true
			break
		}
	}
	out := make([]ActiveBuffSpec, 0, len(specs))
	switch sk.OverviewID {
	case 15901007:
		for _, sp := range specs {
			if sp.ItemShowID == 50999001 {
				if !anyFoeHasBuff {
					sp.ItemShowID = 50999101
					sp.StateID = 40402106
				} else {
					sp.StateID = 40102124
				}
				sp.Duration = 2
				sp.Probability = 100
				sp.IsDebuff = false
				sp.HasMods = true
			}
			out = append(out, sp)
		}
	case 15901013:
		wantItem := int32(50999001)
		wantState := int32(40102124)
		if !anyFoeHasBuff {
			wantItem = 50999101
			wantState = 40402106
		}
		kept := false
		for _, sp := range specs {
			if sp.ItemShowID == 50999001 || sp.ItemShowID == 50999101 {
				if sp.ItemShowID == wantItem && !kept {
					sp.StateID = wantState
					sp.Duration = 2
					sp.Probability = 100
					sp.IsDebuff = false
					sp.HasMods = true
					out = append(out, sp)
					kept = true
				}
				continue
			}
			out = append(out, sp)
		}
	}
	return out
}

// wave2NpBIsAttackSummonSkill reports whether a skillType=6 summon skill must also run
// its normal attack damage, debuffs, and cooldown/gauge effects.
// #25（Batch 6A / B6-T1 A-2）：
//   - 15910405（塔 90 层铁笼 phase1 S2「嗜虐」）：「对全体敌方目标造成伤害，并击退行动条
//     25%。重新召唤自己的部下。」——此前被 specialDone 短路成纯召唤（0 伤害 0 击退）。
//   - 15902004（裙下笼舍-蔷薇姬 28860920 morph 后 S2「嗜虐」）：「清除自身全部减益状态，
//     对全体敌方目标造成伤害，并重新召唤自己的部下…为除自身外全部己方目标赋予防护罩，
//     持续 3 回合。」——此前同样短路成纯召唤（0 伤害）。
//     两者的召唤本体由各自 SkillAll after-state 规则补（skillall_batch_a_wave2_p2_20261125.go），
//     纯召唤技能（15901403/15901404、双子黑 11901810 等）不受本白名单影响，仍走
//     runSpecialSkillLocked 的既有短路。
func wave2NpBIsAttackSummonSkill(overviewID int32) bool {
	if overviewID == 15901807 || overviewID == 15910408 {
		return true
	}
	if overviewID == 15910405 || overviewID == 15902004 {
		return true
	}
	return (overviewID >= 15981631 && overviewID <= 15981642) ||
		(overviewID >= 15980231 && overviewID <= 15980235)
}

// wave2NpBPostAttackSummonLocked executes stParam summoning for 15980231..15980235 after
// their attack+dispel cast, using summonLocked so missing EnemyData rows are safely skipped.
func (e *CombatEngine) wave2NpBPostAttackSummonLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive || len(sk.SummonSpecs) == 0 {
		return
	}
	if sk.OverviewID < 15980231 || sk.OverviewID > 15980235 {
		return
	}
	e.summonLocked(actor, sk, nil)
}

// wave2NpBHasFrozenGauge reports whether f holds 115000006 (action gauge never moves).
func (e *CombatEngine) wave2NpBHasFrozenGauge(f *CombatFighter) bool {
	return e != nil && !e.passivesDisabled && f != nil && skillFullFighterHoldsSkillLocked(f, 115000006) != nil
}

// wave2NpBLethalMorphProtectLocked prevents lethal kill for unmorphed 15900406/15900413/15910406 holders
// so post-hit OnAttackedHit can execute their morph, cleanse, and Phase 2 transition.
func (e *CombatEngine) wave2NpBLethalMorphProtectLocked(f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || !f.IsDead || f.HP > 0 {
		return false
	}
	if skillFullFighterHoldsSkillLocked(f, 15900406, 15900413, 15910406) == nil {
		return false
	}
	st := wave2NpBStateForEngine(e)
	ref := e.SkillFWLiveLocked().ActorLocked(f)
	st.mu.Lock()
	morphed := st.onceMorph[ref]
	st.mu.Unlock()
	if morphed {
		return false
	}
	f.HP = 1
	f.IsDead = false
	return true
}
