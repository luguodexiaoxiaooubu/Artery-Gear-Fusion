package combat

import "sync"

func init() {
	RegisterSkillFullModifierPartition("PART01", wave2NpAPart01Rules)
	RegisterSkillFullModifierPartition("PART02", wave2NpAPart02Rules)
	installHoldBossCalibRules()
}

type wave2NpAEngineState struct {
	mu       sync.Mutex
	once6692 map[SkillFWActorRef]bool
}

func wave2NpAStateForEngine(e *CombatEngine) *wave2NpAEngineState {
	if e == nil {
		return nil
	}
	if st := e.wave2NpAState.Load(); st != nil {
		return st
	}
	st := &wave2NpAEngineState{
		once6692: make(map[SkillFWActorRef]bool),
	}
	if e.wave2NpAState.CompareAndSwap(nil, st) {
		return st
	}
	return e.wave2NpAState.Load()
}

var wave2NpAPart01Rules = map[int32]SkillFullModifierRule{
	// 15007587: while holding Immortal (bsInfluence=5004), counterattack with AoE Skillsum 11007582 when attacked.
	15007587: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, passiveSk *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || passiveSk == nil {
				return
			}
			if e.executingCounter || t225HasControl(defender) {
				return
			}
			if _, ok := e.buffStateInfluenceLocked(defender, IsImmortalInfluence); !ok {
				return
			}
			slot := phase3bS01SkillSlot(defender, passiveSk)
			if slot == 0 {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            defender.ID,
				actorRef:         t35ActorRefForEngineLocked(e, defender),
				actorRefRequired: true,
				slot:             slot,
				targetPos:        attacker.Position,
				key:              t35EventKey("w2npa:15007587:counter", defender.ID, attacker.ID),
				stageparam:       3,
				counter:          true,
				skill:            passiveSk,
			})
		},
	},
}

var wave2NpAPart02Rules = map[int32]SkillFullModifierRule{
	// 15008384: 20% chance to counterattack attacker on hit + reduce 15008383 CD by 1 turn.
	15008384: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, res *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side {
				return
			}
			if e.executingCounter || t225HasControl(defender) || t35CounterQueuedFor(e, defender) {
				return
			}
			if !e.rollT35CounterPercentLocked(defender, 20, "w2npa:15008384:counter", uint16(defender.Position)) {
				return
			}
			if e.t35QueueTextCounterLocked(defender, attacker) {
				// [CALIBRATED-USER-AUTH-20261208] Mode 4 #25: G8-5 锋拳 15008384 反击时减少「终结快攻」(15008383) CD 1 回合。
				for _, slot := range skillFullSortedSkillSlots(defender) {
					if s3 := defender.Skills[slot]; s3 != nil && s3.OverviewID == 15008383 && s3.CurrentCD > 0 {
						s3.CurrentCD--
						defender.SkillListPb = BuildSkillListPb(defender, e.Players, e.Enemies)
						e.t47PushCDUpdateLocked(defender, s3, res)
						break
					}
				}
			}
		},
	},
}

// wave2NpAAdjustActiveBuffSpecs fixes swapped Desc2 durations for 15003683/15003685
// (Stun 1t, Stealth 2t, Shield 2t) and upgrades 15003685 Stealth to undispellable 40900411.
// Hookup: active_buffs.go ActiveBuffSpecsForSkill right after batch8ApplyStateGates.
func wave2NpAAdjustActiveBuffSpecs(overviewID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	_ = level
	if overviewID != 15003683 && overviewID != 15003685 {
		return specs
	}
	out := make([]ActiveBuffSpec, len(specs))
	copy(out, specs)
	for i := range out {
		switch out[i].ItemShowID {
		case 50999602:
			out[i].Duration = 1
		case 50999505:
			out[i].Duration = 2
			if overviewID == 15003685 {
				out[i].StateID = 40900411
			}
		case 50999701:
			out[i].Duration = 2
		}
	}
	return out
}

// wave2NpALethal15006692Locked handles 15006692 once-per-fighter fatal survival at 1 HP,
// morph via evolSkill (6691->6694, 6692->6697, 6693->6695), and slot-3 CD reset.
// Hookup: buff_tick.go resolveFatalOutcomeLocked right after phase3bLethal15007585Locked.
func (e *CombatEngine) wave2NpALethal15006692Locked(f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || !f.IsDead || f.HP > 0 {
		return false
	}
	sk := skillFullFighterHoldsSkillLocked(f, 15006692)
	if sk == nil {
		return false
	}
	var ref SkillFWActorRef
	if rt := e.SkillFWLiveLocked(); rt != nil {
		ref = rt.ActorLocked(f)
	}
	st := wave2NpAStateForEngine(e)
	st.mu.Lock()
	used := st.once6692[ref]
	if !used {
		st.once6692[ref] = true
	}
	st.mu.Unlock()
	if used {
		return false
	}
	f.HP = 1
	f.IsDead = false
	// 15006695 has inheritCD=1: zero slot-3 CD before morph so deferred t35Draining also inherits CD=0.
	for _, slot := range skillFullSortedSkillSlots(f) {
		if msk := f.Skills[slot]; msk != nil && (msk.OverviewID == 15006693 || msk.OverviewID == 15006695) {
			msk.CurrentCD = 0
		}
	}
	// [CALIBRATED-USER-AUTH-20261208] HOLD-BOSS-02 (D4-06): G15-4 攻城蜘蛛 15006692 致死免死变身恢复 50% 最大生命值。
	var healed int32
	if maxHP := f.EffectiveMaxHP(); maxHP > 0 {
		if healAmt := int32(int64(maxHP) * 50 / 100); healAmt > 0 {
			healed, _ = e.applyFighterHealLocked(f, f, sk, healAmt, "holdboss:15006692:morph_heal")
		}
	}
	// B17: inside a skill stage, emit a real skillType=2 morph stage (15006692/11006692/13006692)
	// in 6018 Fightlist so Unity CombatActorBase:SetRoundSkillData triggers ChangeFormSkill().
	// Outside a stage (DOT/boundary), morph directly and emit a 6016 boundary Patchlist + heal wire.
	morphCast, morphSlot := wave2NpBBuildMorphCastLocked(f, sk)
	morphedViaStage := false
	if e.inStage && morphCast != nil && morphSlot > 0 {
		morphedViaStage = e.t35RunExtraLocked(t35ExtraReq{
			actor:            f.ID,
			actorRef:         t35ActorRefForEngineLocked(e, f),
			actorRefRequired: true,
			slot:             morphSlot,
			targetPos:        f.Position,
			stageparam:       4,
			key:              t35EventKey("w2npa:15006692:morph", f.ID, sk.OverviewID) + "|wave=" + itoa32(e.Wave),
			skill:            morphCast,
		})
	}
	if !morphedViaStage {
		useSk := sk
		if morphCast != nil {
			useSk = morphCast
		}
		e.morphLocked(f, useSk, nil)
		if !e.inStage {
			if healed > 0 && IsValidBuffEffectID(genericHealBuffEffectID) {
				e.queueBuffEffectLocked(buffEffectWire{
					Side:     string(f.Side),
					Pos:      f.Position,
					EffectID: genericHealBuffEffectID,
					Param1:   float32(healed),
					Param2:   float32(f.HP),
					Param3:   float32(f.Shield),
				})
			}
			wave2NpBRecordBoundaryPatchLocked(e, f)
		}
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		if msk := f.Skills[slot]; msk != nil && (msk.OverviewID == 15006695 || msk.OverviewID == 15006693) {
			msk.CurrentCD = 0
		}
	}
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	return true
}

// wave2NpAAITargetPosLocked implements enemy AI target priority for 15007683 (most-debuffed foe)
// and 15010293 (lowest absolute HP living foe, respecting t261MaskHiddenPositions).
// Hookup: ai.go enemyAITargetPosLocked.
func (e *CombatEngine) wave2NpAAITargetPosLocked(actor *CombatFighter, sk *CombatSkill) (int32, bool) {
	if e == nil || actor == nil || sk == nil || sk.BoxType != 1 {
		return 0, false
	}
	switch sk.OverviewID {
	case 15007683:
		if best := e.phase3bS03PickMostDebuffedFoeLocked(actor); best != nil {
			return best.Position, true
		}
	case 15010293:
		pool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
		visible := t261MaskHiddenPositions(pool)
		var best *CombatFighter
		for _, u := range aliveSortedByPosition(visible) {
			if best == nil || u.HP < best.HP || (u.HP == best.HP && u.Position < best.Position) {
				best = u
			}
		}
		if best != nil {
			return best.Position, true
		}
	}
	return 0, false
}

func wave2NpALowestHPRatioAllies(allies []*CombatFighter, n int) []*CombatFighter {
	if len(allies) == 0 || n <= 0 {
		return nil
	}
	picked := make([]*CombatFighter, 0, len(allies))
	for _, u := range allies {
		if u != nil && !u.IsDead {
			picked = append(picked, u)
		}
	}
	if len(picked) == 0 {
		return nil
	}
	effMax := func(u *CombatFighter) int64 {
		m := int64(u.EffectiveMaxHP())
		if m <= 0 {
			m = int64(u.MaxHP)
		}
		if m <= 0 {
			m = 1
		}
		return m
	}
	for i := 1; i < len(picked); i++ {
		cur := picked[i]
		curMax := effMax(cur)
		j := i
		for j > 0 {
			prev := picked[j-1]
			prevMax := effMax(prev)
			lhs := int64(cur.HP) * prevMax
			rhs := int64(prev.HP) * curMax
			if lhs < rhs || (lhs == rhs && cur.Position < prev.Position) {
				picked[j] = prev
				j--
			} else {
				break
			}
		}
		picked[j] = cur
	}
	if len(picked) > n {
		picked = picked[:n]
	}
	return picked
}

// wave2NpABuffRecipientsLocked overrides active_buffs.go recipient routing for
// 15001681, 15008583, 15101402, and 15402692.
// Hookup: active_buffs.go after phase3EnemyBuffRecipientsLocked.
func (e *CombatEngine) wave2NpABuffRecipientsLocked(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec, liveTargets []*CombatFighter) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil {
		return nil, false
	}
	_ = liveTargets
	switch sk.OverviewID {
	case 15001681:
		if sp.ItemShowID == 50999701 {
			return wave2NpALowestHPRatioAllies(t16AllLivingAllies(e, actor), 1), true
		}
	case 15008583:
		if sp.ItemShowID == 50999009 {
			return t16AllLivingAllies(e, actor), true
		}
	case 15101402:
		if sp.ItemShowID == 50999002 {
			return wave2NpALowestHPRatioAllies(t16AllLivingAllies(e, actor), 2), true
		}
	case 15402692:
		switch sp.ItemShowID {
		case 50426200:
			return []*CombatFighter{actor}, true
		case 50999701:
			return t16AllLivingAllies(e, actor), true
		}
	}
	return nil, false
}

// wave2NpACleanseTargetsLocked overrides dispelSpec.TargetType == 2 cleanse targets
// for skills whose text specifies all living allies (even on BoxType==1) or self-only (even on BoxType==2).
// Hookup: active_buffs.go in dispelSpec.TargetType == 2 branch.
func (e *CombatEngine) wave2NpACleanseTargetsLocked(actor *CombatFighter, sk *CombatSkill) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil {
		return nil, false
	}
	switch sk.OverviewID {
	case 15402692, 15600383,
		15981832, 15981833, 15981834, 15981835, 15981836, 15981837:
		return t16AllLivingAllies(e, actor), true
	case 15004782, 15004785:
		return []*CombatFighter{actor}, true
	}
	return nil, false
}

// wave2NpANarrowSpecsLocked filters 15102901 Desc2 specs: drops 50999001 and keeps
// 50999202 only when actor holds AtkUp (bsInfluence=1).
// Hookup: active_buffs.go after b03L06NarrowSpecs.
func (e *CombatEngine) wave2NpANarrowSpecsLocked(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != 15102901 {
		return specs
	}
	hasAtkUp := part01HasInfluence(actor, 1)
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		if sp.ItemShowID == 50999001 {
			continue
		}
		if sp.ItemShowID == 50999202 && !hasAtkUp {
			continue
		}
		out = append(out, sp)
	}
	return out
}

// wave2NpAPostAttackLocked runs post-attack hooks for held-out 15001782 (SpdUp/SpdUpL)
// and 15102595 (sole living survivor +100% gauge push after enemy attack).
// Hookup: skillfw_live_cast.go after skillFullRunPostCastPreSnapshotLocked.
func (e *CombatEngine) wave2NpAPostAttackLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || e.passivesDisabled || actor == nil || sk == nil || sk.IsPassive || sk.BoxType != 1 {
		return
	}
	_ = targets
	if !actor.IsDead && skillFullFighterHoldsSkillLocked(actor, 15001782) != nil {
		stateID := int32(50017822)
		label := "w2npa:15001782:spdup"
		if t35HasItemShow(actor, 50999009) {
			stateID = 50017823
			label = "w2npa:15001782:spdupl"
		}
		if spec := BuffSpecFromConfig(stateID, 1); spec != nil {
			spec.Label = label
			spec.SourceSide = actor.Side
			spec.SourcePos = actor.Position
			e.applyBuffLocked(actor.Side, actor.Position, spec)
		}
	}
	foes := e.t47LivingFoesLocked(actor)
	if len(foes) == 1 && !foes[0].IsDead && skillFullFighterHoldsSkillLocked(foes[0], 15102595) != nil {
		e.addProceedingLocked(foes[0], 1.0)
	}
}
