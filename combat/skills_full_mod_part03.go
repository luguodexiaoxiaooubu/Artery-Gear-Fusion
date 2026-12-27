package combat

import (
	"math"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART03", skillsFullModPart03Rules)
}

type part03BattleActorKey struct {
	ref SkillFWActorRef
}

type part03BattleWaveKey struct {
	ref  SkillFWActorRef
	wave int32
}

type part03CounterSpec struct {
	rate        float64
	basePower   float64
	usePower    bool
	mustCrit    bool
	applyAtkDn  bool
	knock15     bool
	healAllies  bool
	aoeCounter  bool
	originOvID  int32
	originLevel int32
}

type part03RuntimeState struct {
	mod155Stacks         map[part03BattleActorKey]int32
	mod156CounterPending map[part03BattleActorKey]part03CounterSpec
	mod107CounterPending map[part03BattleActorKey]part03CounterSpec
	mod107LastRound      map[part03BattleWaveKey]int32
	mod157Stacks         map[part03BattleActorKey]int32
	mod158Enhanced       map[part03BattleActorKey]bool
	mod158UsingEnhanced  map[part03BattleActorKey]bool
	mod158FirstHitUsed   map[part03BattleActorKey]bool
	mod158LastRound      map[part03BattleWaveKey]int32
	mod1612HealStacks    map[part03BattleActorKey]int32
	mod17203Consumed     map[part03BattleActorKey]bool
	mod18301CounterWas   map[part03BattleActorKey]bool
	mod18314LastRound    map[part03BattleWaveKey]int32
	mod19014DRReady      map[part03BattleActorKey]bool
	mod17401Snap         map[part03BattleActorKey]part03Mod17401Snap
	mod178Snap           map[part03BattleActorKey]part03Mod178Snap
	mod190HOTSnap        map[part03BattleActorKey]part03Mod190HOTSnap
}

type part03Mod17401Snap struct {
	hasSpdUp      bool
	preDefDownSeq map[part03BattleActorKey]uint64
}

type part03Mod178TargetSnap struct {
	preAtkSeq     uint64
	preAtkExisted bool
	preAtkOldDur  int32
	preHitSeq     uint64
	preHitExisted bool
	preHitOldDur  int32
	preTauntSeq   uint64
}

type part03Mod178Snap struct {
	preSelfShieldSeq uint64
	targets          map[part03BattleActorKey]part03Mod178TargetSnap
}

type part03Mod190HOTSnap struct {
	preSeq     uint64
	preExisted bool
	preOldDur  int32
}

func (e *CombatEngine) part03RuntimeStateLocked() *part03RuntimeState {
	if e == nil {
		return nil
	}
	if e.part03Runtime == nil {
		e.part03Runtime = &part03RuntimeState{
			mod155Stacks:         make(map[part03BattleActorKey]int32),
			mod156CounterPending: make(map[part03BattleActorKey]part03CounterSpec),
			mod107CounterPending: make(map[part03BattleActorKey]part03CounterSpec),
			mod107LastRound:      make(map[part03BattleWaveKey]int32),
			mod157Stacks:         make(map[part03BattleActorKey]int32),
			mod158Enhanced:       make(map[part03BattleActorKey]bool),
			mod158UsingEnhanced:  make(map[part03BattleActorKey]bool),
			mod158FirstHitUsed:   make(map[part03BattleActorKey]bool),
			mod158LastRound:      make(map[part03BattleWaveKey]int32),
			mod1612HealStacks:    make(map[part03BattleActorKey]int32),
			mod17203Consumed:     make(map[part03BattleActorKey]bool),
			mod18301CounterWas:   make(map[part03BattleActorKey]bool),
			mod18314LastRound:    make(map[part03BattleWaveKey]int32),
			mod19014DRReady:      make(map[part03BattleActorKey]bool),
			mod17401Snap:         make(map[part03BattleActorKey]part03Mod17401Snap),
			mod178Snap:           make(map[part03BattleActorKey]part03Mod178Snap),
			mod190HOTSnap:        make(map[part03BattleActorKey]part03Mod190HOTSnap),
		}
	}
	return e.part03Runtime
}

func (e *CombatEngine) resetPart03RuntimeLocked() {
	if e != nil {
		e.part03Runtime = nil
	}
}

func (e *CombatEngine) resetPart03WaveRuntimeLocked() {
	if e == nil || e.part03Runtime == nil {
		return
	}
	e.part03Runtime.mod107LastRound = make(map[part03BattleWaveKey]int32)
	e.part03Runtime.mod158LastRound = make(map[part03BattleWaveKey]int32)
	e.part03Runtime.mod18314LastRound = make(map[part03BattleWaveKey]int32)
}

func part03ActorKey(e *CombatEngine, f *CombatFighter) part03BattleActorKey {
	return part03BattleActorKey{ref: t35ActorRefForEngineLocked(e, f)}
}

func part03WaveKey(e *CombatEngine, f *CombatFighter) part03BattleWaveKey {
	var wave int32
	if e != nil {
		wave = e.Wave
	}
	return part03BattleWaveKey{ref: t35ActorRefForEngineLocked(e, f), wave: wave}
}

const part03MustCritTag = "sfullmod:part03:mustcrit"

func part03SetMustCrit(f *CombatFighter, enable bool) {
	if f == nil {
		return
	}
	key := SkillAllDerivedKey{Owner: f.skillFWActor, Tag: part03MustCritTag}
	if enable {
		supportRogueVariantSetLocked(f, key, []AttrModifier{{Enum: config.BuffAttrCrit, Value: 10000}})
	} else {
		supportRogueVariantDropLocked(f, key)
	}
}

func part03HasState(f *CombatFighter, stateID int32) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration >= 0 {
			return true
		}
	}
	return false
}

func part03CountDebuffs(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	cnt := 0
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if isControlBuffState(b.StateID) {
			cnt++
			continue
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && (st.Type == 2 || st.Type == 4) {
				cnt++
			}
		}
	}
	return cnt
}

func part03ScaleDR(dmg int32, dr float64) int32 {
	if dmg <= 0 || dr <= 0 {
		return dmg
	}
	if dr >= 1 {
		return 0
	}
	out := int32(math.Round(float64(dmg) * (1.0 - dr)))
	if out < 1 {
		out = 1
	}
	return out
}

func part03ReduceSkillCD(f *CombatFighter, slot, delta int32) {
	if f == nil || delta <= 0 {
		return
	}
	sk := f.Skills[slot]
	if sk == nil || sk.IsPassive || sk.CurrentCD <= 0 {
		return
	}
	sk.CurrentCD -= delta
	if sk.CurrentCD < 0 {
		sk.CurrentCD = 0
	}
}

func part03ResetSkillCD(f *CombatFighter, slot int32) {
	if f == nil {
		return
	}
	if sk := f.Skills[slot]; sk != nil && !sk.IsPassive {
		sk.CurrentCD = 0
	}
}

func part03LvIdx(sk *CombatSkill, maxLen int) int {
	if sk == nil || sk.SkillLevel <= 1 {
		return 0
	}
	idx := int(sk.SkillLevel - 1)
	if idx >= maxLen {
		idx = maxLen - 1
	}
	return idx
}

func part03LoseCurHPPercent(actor *CombatFighter, pct float64) {
	if actor == nil || actor.IsDead || pct <= 0 || actor.HP <= 1 {
		return
	}
	amt := int32(float64(actor.HP) * pct)
	if amt > 0 {
		skillFullSacrificeSelfHPLocked(actor, amt)
	}
}

func (e *CombatEngine) recordKnutCounterStacksLocked(attacker *CombatFighter) {
	for _, holder := range e.t47LivingFoesLocked(attacker) {
		if t12SkillByOverview(holder, 15015514) == nil {
			continue
		}
		stacks := e.part03RuntimeStateLocked().mod155Stacks
		key := part03ActorKey(e, holder)
		stacks[key] = min(stacks[key]+1, 5)
	}
}

func (e *CombatEngine) takeKnutCounterStacksLocked(holder *CombatFighter) int32 {
	if e.part03Runtime == nil {
		return 0
	}
	stacks := e.part03RuntimeStateLocked().mod155Stacks
	key := part03ActorKey(e, holder)
	count := stacks[key]
	delete(stacks, key)
	return count
}

func part03BetaSelfRule(firstHitDR bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			enh := state.mod158Enhanced[key]
			delete(state.mod158Enhanced, key)
			state.mod158UsingEnhanced[key] = enh
			part03LoseCurHPPercent(actor, 0.20)
		},
		OverridePower: func(e *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, segSumEff float64) (float64, float64, bool) {
			if e == nil || actor == nil || sk == nil {
				return 0, 0, false
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			if !state.mod158UsingEnhanced[key] {
				return 0, 0, false
			}
			enhRates := []float64{1.378, 1.447, 1.516, 1.585, 1.723, 1.929}
			r := enhRates[part03LvIdx(sk, len(enhRates))]
			mul := 1.0
			if segSumEff > 0 {
				mul = 1.0 / segSumEff
			}
			return float64(actor.EffectiveAtk()) * r, mul, true
		},
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if actor == nil {
				return 1.0
			}
			maxHP := actor.EffectiveMaxHP()
			if maxHP <= 0 || int64(actor.HP)*10 >= int64(maxHP)*7 {
				return 1.0
			}
			hpPct := float64(actor.HP) / float64(maxHP) * 100.0
			excessLostPct := 70.0 - hpPct
			if excessLostPct <= 0 {
				return 1.0
			}
			amp := excessLostPct * 0.005
			if amp > 0.15 {
				amp = 0.15
			}
			return 1.0 + amp
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, dealtDmg int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			enh := state.mod158UsingEnhanced[key]
			maxHP := actor.EffectiveMaxHP()
			lost := maxHP - actor.HP
			if lost < 0 {
				lost = 0
			}
			if !target.IsDead {
				ratio, capVal := 0.30, int32(4000)
				if enh {
					ratio, capVal = 0.40, 5000
				}
				bonus := int32(float64(lost) * ratio)
				if bonus > capVal {
					bonus = capVal
				}
				if bonus > 0 {
					skillFullDealBonusDamageLocked(e, actor, target, bonus, res)
				}
			}
			// 15015801 owns both the direct damage heal and the enhanced lost-HP
			// grant. The generic text rule must not pay the same 40% again.
			healAmt := int64(dealtDmg) * 40 / 100
			if enh {
				healAmt += int64(lost) * 20 / 100
			}
			if healAmt > 0 && !actor.IsDead {
				if res != nil {
					res.textDamageHealDone = true
				}
				skillFullHealFighterLocked(e, actor, actor, boundedHP(healAmt), res)
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			delete(state.mod158UsingEnhanced, part03ActorKey(e, actor))
		},
	}
}

func part03BetaPassiveRule(firstHitDR bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		HealReceivedDelta: func(_ *CombatEngine, target *CombatFighter, _ *CombatSkill) int32 {
			if target == nil {
				return 0
			}
			maxHP := target.EffectiveMaxHP()
			var lostPct int64
			if maxHP > 0 && target.HP < maxHP {
				lostPct = int64(maxHP-target.HP) * 100 / int64(maxHP)
			}
			return 400 + int32(lostPct*8)
		},
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk *CombatSkill, passiveSk *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			// Live attack hits (castSk != nil) already apply 15015802/15015804 DR via t299ReductionPctLocked
			// (max-of-DRs rule); skip here to avoid double-counting.
			if castSk != nil || ignoreDR || e == nil || defender == nil || passiveSk == nil || dmg <= 0 {
				return dmg
			}
			state := e.part03RuntimeStateLocked()
			baseDR := []float64{0.04, 0.04, 0.05, 0.05, 0.06, 0.06}[part03LvIdx(passiveSk, 6)]
			maxHP := defender.EffectiveMaxHP()
			steps := 0
			if maxHP > 0 && defender.HP < maxHP {
				lostPct := int(float64(maxHP-defender.HP) / float64(maxHP) * 100.0)
				steps = lostPct / 20
				if steps > 4 {
					steps = 4
				}
			}
			dr := baseDR * float64(1+steps)
			if firstHitDR && !state.mod158FirstHitUsed[part03ActorKey(e, defender)] && 0.40 > dr {
				dr = 0.40
			}
			return part03ScaleDR(dmg, dr)
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || defender.IsDead || passiveSk == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, defender)
			if firstHitDR {
				state.mod158FirstHitUsed[key] = true
			}
			push := []float32{0.05, 0.06, 0.06, 0.08, 0.08, 0.10}[part03LvIdx(passiveSk, 6)]
			maxHP := defender.EffectiveMaxHP()
			low50 := maxHP > 0 && defender.HP*1000 < maxHP*500
			if low50 {
				push *= 2
			}
			e.addProceedingLocked(defender, push)
			if low50 {
				waveKey := part03WaveKey(e, defender)
				lastR, ok := state.mod158LastRound[waveKey]
				if !ok || e.Round-lastR >= 3 {
					state.mod158LastRound[waveKey] = e.Round
					state.mod158Enhanced[key] = true
					e.addProceedingLocked(defender, 0.20)
				}
			}
		},
	}
}

func part03IceBanAmpRule(amp float64) SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && part03HasState(target, 50168000) {
				return 1.0 + amp
			}
			return 1.0
		},
	}
}

func part03PhoenixDebuffAmpRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if actor == nil {
				return 1.0
			}
			return 1.0 + 0.10*float64(part03CountDebuffs(actor))
		},
	}
}

func part03SuiJinResAccRule(resList []int32, acc int32, cdAllTeam bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, passiveSk *CombatSkill) []AttrModifier {
			var mods []AttrModifier
			if len(resList) > 0 && passiveSk != nil {
				mods = append(mods, AttrModifier{Enum: config.BuffAttrRes, Value: resList[part03LvIdx(passiveSk, len(resList))]})
			}
			if acc > 0 {
				mods = append(mods, AttrModifier{Enum: config.BuffAttrAcc, Value: acc})
			}
			return mods
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || isExtraAction {
				return
			}
			for _, slot := range t114SortedSlots(actor) {
				part03ReduceSkillCD(actor, slot, 1)
			}
			if cdAllTeam {
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
					if ally == nil || ally.IsDead || ally == actor {
						continue
					}
					for _, slot := range t114SortedSlots(ally) {
						part03ReduceSkillCD(ally, slot, 1)
					}
				}
			}
		},
	}
}

func part03BlackFoxS1Rule(extraPct int) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part03SetMustCrit(actor, true)
		},
		PostCastAfterReset: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part03SetMustCrit(actor, false)
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || isExtraAction || !part01HasInfluence(actor, 1004) {
				return
			}
			if extraPct < 100 && !e.rollActiveBuffProbabilityLocked(actor, int32(extraPct), "part03:191:s1extra", 0) {
				return
			}
			s2 := actor.Skills[2]
			if s2 == nil || s2.IsPassive {
				return
			}
			tgt := part01FirstLivingTarget(e, actor, targets)
			if tgt == nil {
				return
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            actor.ID,
				actorRef:         t35ActorRefForEngineLocked(e, actor),
				actorRefRequired: true,
				slot:             2,
				targetPos:        tgt.Position,
				key:              t35EventKey("part03:191:s1extra", actor.ID, tgt.ID),
				stageparam:       4,
				skill:            s2,
			})
		},
	}
}

func part03BlackFoxS2Rule(_ bool) SkillFullModifierRule {
	// HERO-P1-09a/b:
	// - 暴击减伤已并入 t299ReductionPctLocked 共享 max-DR 池（不再额外连乘）；
	// - 融合攻击后加攻改挂 HolderPostCastPreSnapshot，使 S1/S2/S3 任意攻击均在融合态下赋予 1 回合攻击力上升。
	return SkillFullModifierRule{
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part03SetMustCrit(actor, true)
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) {
				return
			}
			if castSk == nil || castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 {
				return
			}
			if !part01HasInfluence(actor, 1004) {
				return
			}
			part01ApplySelfBuff(e, actor, 40102124, 1, "part03:191:s2atk")
		},
		PostCastAfterReset: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part03SetMustCrit(actor, false)
		},
	}
}

func part03BlackFoxS3Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part03SetMustCrit(actor, true)
		},
		PostCastPreSnapshot: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if actor == nil {
				return
			}
			for _, b := range actor.Buffs {
				if b != nil && b.StateID == 50191310 && b.Duration < 3 {
					b.Duration = 3
				}
			}
		},
		PostCastAfterReset: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part03SetMustCrit(actor, false)
		},
	}
}

func part03GrantAllyShield(e *CombatEngine, actor, target *CombatFighter, dur int32, ratio float64, label string) {
	if e == nil || actor == nil || target == nil || target.IsDead {
		return
	}
	amt := int32(float64(actor.EffectiveMaxHP()) * ratio)
	if amt < 1 {
		amt = 1
	}
	e.applyBuffLocked(target.Side, target.Position, ShieldBuffSpec(40101143, dur, amt, label))
}

func part03RemoveBuffByStateAndSource(e *CombatEngine, f *CombatFighter, stateID int32) {
	e.removeFighterBuffsLocked(f, "part03_remove_state", func(b *CombatBuff) bool {
		return b.StateID == stateID
	})
}

var skillsFullModPart03Rules = map[int32]SkillFullModifierRule{
	15019002: ghostHunterFollowupRule(),
	15014404: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			team := e.teamForSideLocked(actor.Side)
			if pos4 := team[4]; pos4 != nil && !pos4.IsDead && pos4 != actor {
				e.ExecuteDispelLocked(pos4, 2, 2)
			}
			for _, rec := range []*CombatFighter{actor, team[4]} {
				if rec == nil || rec.IsDead {
					continue
				}
				if spec := BuffSpecFromConfig(40102134, 2); spec != nil {
					spec.SourceSide = actor.Side
					spec.SourcePos = actor.Position
					spec.Label = "part03:15014404:def"
					e.applyBuffLocked(rec.Side, rec.Position, spec)
				}
				part03GrantAllyShield(e, actor, rec, 2, 0.15, "part03:15014404:shield")
			}
			part03RemoveBuffByStateAndSource(e, actor, 50093842)
			var others []*CombatFighter
			for _, ally := range skillFullSortedFightersLocked(team) {
				if ally != nil && !ally.IsDead && ally != actor {
					others = append(others, ally)
				}
			}
			if len(others) > 0 {
				picked := others[e.rollUniformIndexLocked(actor, int32(len(others)), SkillFWRollAxisTargetSelection, "part03:15014404:ctr", "part03:15014404", 0)]
				if spec := BuffSpecFromConfig(50093842, 1); spec != nil {
					spec.SourceSide = actor.Side
					spec.SourcePos = actor.Position
					spec.Label = "part03:15014404:ctr"
					e.applyBuffLocked(picked.Side, picked.Position, spec)
				}
			}
		},
	},
	15014603: {
		HitRateDelta: func(_ *CombatEngine, _, target *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk == ownerSk && target != nil && target.Element == 3 {
				return 200
			}
			return 0
		},
		CritDamageDelta: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill) int32 {
			if target != nil && target.Element == 3 {
				return 300
			}
			return 0
		},
		PostCastPreSnapshot: part02MarkDirectKillCoreBroken,
	},
	15014693: {
		PostCastPreSnapshot: part02MarkDirectKillCoreBroken,
	},
	15014701: {
		CannotCrit: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		OverridePower: func(_ *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, _ float64) (float64, float64, bool) {
			if actor == nil || sk == nil {
				return 0, 0, false
			}
			idx := part03LvIdx(sk, 6)
			atkP := []float64{0.90, 0.945, 1.035, 1.125, 1.215, 1.35}[idx]
			cpMul := []float64{40, 42, 46, 50, 54, 60}[idx]
			return float64(actor.EffectiveAtk())*atkP + float64(actor.CP)*cpMul, 1.0, true
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil {
				return
			}
			addCP := (target.EffectiveMaxHP() / 1000) * 2
			if addCP > 100 {
				addCP = 100
			}
			if addCP > 0 {
				e.t35AddCPLocked(actor, addCP)
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || actor.CP < 200 {
				return
			}
			var maxHP int32
			for _, t := range targets {
				if t != nil && t.EffectiveMaxHP() > maxHP {
					maxHP = t.EffectiveMaxHP()
				}
			}
			pushPct := maxHP / 2000
			if pushPct > 50 {
				pushPct = 50
			}
			if pushPct > 0 {
				e.addProceedingLocked(actor, float32(pushPct)/100.0)
			}
		},
	},
	15014702: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			has30, has50 := false, false
			for _, foe := range e.t47LivingFoesLocked(actor) {
				m := foe.EffectiveMaxHP()
				if m > 0 {
					if foe.HP*1000 < m*300 {
						has30 = true
					}
					if foe.HP*1000 < m*500 {
						has50 = true
					}
				}
			}
			if !has30 {
				e.addProceedingLocked(actor, 0.30)
			}
			if !has50 {
				e.ExecuteDispelLocked(actor, 2, 2)
				part03ResetSkillCD(actor, 3)
			}
		},
	},
	15014704: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			has30, has50 := false, false
			for _, foe := range e.t47LivingFoesLocked(actor) {
				m := foe.EffectiveMaxHP()
				if m > 0 {
					if foe.HP*1000 < m*300 {
						has30 = true
					}
					if foe.HP*1000 < m*500 {
						has50 = true
					}
				}
			}
			if !has30 {
				e.addProceedingLocked(actor, 0.30)
			}
			if !has50 {
				e.ExecuteDispelLocked(actor, 2, 2)
				part03ResetSkillCD(actor, 3)
			}
		},
	},
	15015602: {
		AllyIncomingDR: func(_ *CombatEngine, defender, _, holder *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if ignoreDR || holder == nil || defender == nil || holder == defender || !isGroup || passiveSk == nil || dmg <= 0 {
				return dmg
			}
			idx := part03LvIdx(passiveSk, 6)
			isPierce := castSk != nil && t115SkillPierceSpec(castSk).BasePct > 0
			dr := []float64{0.10, 0.11, 0.12, 0.13, 0.14, 0.15}[idx]
			if isPierce {
				dr = []float64{0.35, 0.36, 0.37, 0.38, 0.39, 0.40}[idx]
			}
			return part03ScaleDR(dmg, dr)
		},
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, castSk, passiveSk *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if ignoreDR || defender == nil || passiveSk == nil || dmg <= 0 {
				return dmg
			}
			idx := part03LvIdx(passiveSk, 6)
			isPierce := castSk != nil && t115SkillPierceSpec(castSk).BasePct > 0
			dr := 0.0
			if isGroup {
				g := []float64{0.10, 0.11, 0.12, 0.13, 0.14, 0.15}[idx]
				if g > dr {
					dr = g
				}
			}
			if !isGroup && isPierce {
				sp := []float64{0.20, 0.21, 0.22, 0.23, 0.24, 0.25}[idx]
				if sp > dr {
					dr = sp
				}
			}
			if isGroup && isPierce {
				ap := []float64{0.35, 0.36, 0.37, 0.38, 0.39, 0.40}[idx]
				if ap > dr {
					dr = ap
				}
			}
			return part03ScaleDR(dmg, dr)
		},
		OverridePower: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ float64) (float64, float64, bool) {
			if e == nil || actor == nil {
				return 0, 0, false
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			if sp, ok := state.mod156CounterPending[key]; ok && sp.usePower {
				return 0.53*float64(actor.EffectiveAtk()) + 0.053*float64(actor.EffectiveMaxHP()), 1.0, true
			}
			return 0, 0, false
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			sp, ok := state.mod156CounterPending[key]
			if !ok {
				return
			}
			if sp.applyAtkDn {
				for _, t := range targets {
					if t != nil && !t.IsDead && t.Side != actor.Side {
						if bs := BuffSpecFromConfig(40901302, 2); bs != nil {
							bs.SourceSide = actor.Side
							bs.SourcePos = actor.Position
							bs.Label = "part03:15015602:atkdn"
							e.applyBuffLocked(t.Side, t.Position, bs)
						}
					}
				}
			}
			if sp.healAllies {
				healAmt := int32(float64(actor.EffectiveMaxHP()) * 0.15)
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
					if ally != nil && !ally.IsDead {
						skillFullHealFighterLocked(e, actor, ally, healAmt, res)
					}
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			delete(state.mod156CounterPending, part03ActorKey(e, actor))
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _, isGroup, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || attacker == nil || defender.IsDead || attacker.IsDead || passiveSk == nil || e.executingCounter || t225HasControl(defender) {
				return
			}
			if castSk == nil || t115SkillPierceSpec(castSk).BasePct <= 0 {
				return
			}
			healAllies := false
			for _, sk := range defender.Skills {
				if sk != nil && (sk.OverviewID == 15015613 || sk.OverviewID == 15015614) {
					healAllies = true
					break
				}
			}
			key := part03ActorKey(e, defender)
			e.part03RuntimeStateLocked().mod156CounterPending[key] = part03CounterSpec{
				usePower:    true,
				applyAtkDn:  isGroup,
				healAllies:  healAllies,
				aoeCounter:  true,
				originOvID:  passiveSk.OverviewID,
				originLevel: passiveSk.SkillLevel,
			}
			sumID, branchID, _, _ := resolveDisplaySkillSpec(defender, passiveSk.OverviewID, passiveSk.SkillLevel)
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            defender.ID,
				actorRef:         t35ActorRefForEngineLocked(e, defender),
				actorRefRequired: true,
				slot:             2,
				targetPos:        attacker.Position,
				key:              t35EventKey("part03:15015602:beta", defender.ID, attacker.ID),
				stageparam:       3,
				counter:          true,
				skill: &CombatSkill{
					OverviewID:   passiveSk.OverviewID,
					SkillLevel:   passiveSk.SkillLevel,
					SkillPos:     2,
					SumID:        sumID,
					BranchID:     branchID,
					IsPassive:    false,
					TargetAmount: -1,
					BoxType:      1,
					Rates:        []float64{1},
					TotalRate:    1,
				},
			})
		},
	},
	15015701: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead {
				return
			}
			stacks := e.part03RuntimeStateLocked().mod157Stacks[part03ActorKey(e, actor)]
			bonus := int32(500) + stacks*500
			skillFullDealBonusDamageLocked(e, actor, target, bonus, res)
		},
	},
	15015704: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				if bs := BuffSpecFromConfig(40102134, 1); bs != nil {
					bs.SourceSide = actor.Side
					bs.SourcePos = actor.Position
					bs.Label = "part03mod:15015704:defup"
					e.applyBuffLocked(ally.Side, ally.Position, bs)
				}
			}
			enemyTaunt := false
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side && part01HasInfluence(t, 5107) {
					enemyTaunt = true
					break
				}
			}
			if !enemyTaunt {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					if part01HasInfluence(foe, 5107) {
						enemyTaunt = true
						break
					}
				}
			}
			if enemyTaunt {
				amt := int32(float64(actor.EffectiveMaxHP()) * 0.15)
				if amt > 0 {
					e.applyBuffLocked(actor.Side, actor.Position, ShieldBuffSpec(40101143, 2, amt, "part03mod:15015704:shield"))
				}
			}
		},
	},
	15015702: {
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || holder == nil {
				return nil
			}
			st := e.part03RuntimeStateLocked().mod157Stacks[part03ActorKey(e, holder)]
			if st <= 0 {
				return nil
			}
			return []AttrModifier{
				{Enum: config.BuffAttrDefVary, Value: 100 * st},
				{Enum: config.BuffAttrRes, Value: 200 * st},
			}
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, passiveSk *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || defender.IsDead || passiveSk == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, defender)
			if state.mod157Stacks[key] >= 3 {
				return
			}
			prob := []int{10, 15, 20, 25, 35, 50}[part03LvIdx(passiveSk, 6)]
			if e.rollActiveBuffProbabilityLocked(defender, int32(prob), "part03:mod157:stack", 0) {
				state.mod157Stacks[key]++
				e.skillFullRefreshAllPassiveDerivedLocked()
			}
		},
	},
	15015801: part03BetaSelfRule(false),
	15015802: part03BetaPassiveRule(false),
	15015804: part03BetaPassiveRule(true),
	15015803: {
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part03LoseCurHPPercent(actor, 0.40)
		},
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if actor == nil {
				return 1.0
			}
			maxHP := actor.EffectiveMaxHP()
			if maxHP <= 0 || actor.HP*1000 >= maxHP*500 {
				return 1.0
			}
			hpPct := float64(actor.HP) / float64(maxHP) * 100.0
			excessLostPct := 50.0 - hpPct
			if excessLostPct <= 0 {
				return 1.0
			}
			amp := excessLostPct * 0.015
			if amp > 0.45 {
				amp = 0.45
			}
			return 1.0 + amp
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead {
				return
			}
			maxHP := actor.EffectiveMaxHP()
			lost := maxHP - actor.HP
			if lost < 0 {
				lost = 0
			}
			bonus := int32(float64(lost) * 0.60)
			if bonus > 6000 {
				bonus = 6000
			}
			if bonus > 0 {
				skillFullDealBonusDamageLocked(e, actor, target, bonus, res)
			}
		},
	},
	15016202: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill) int32 { return 500 },
	},
	15016211: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill) int32 { return 500 },
	},
	15016212: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill) int32 { return 500 },
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _, _ bool) int32 {
			// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-05: 70% MaxHP cap cumulatively across all segments of the same cast.
			return e.heroAuditLalisCapIncomingDmgLocked(defender, dmg)
		},
	},
	15016213: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill) int32 { return 500 },
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _, _ bool) int32 {
			// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-05: 70% MaxHP cap cumulatively across all segments of the same cast.
			return e.heroAuditLalisCapIncomingDmgLocked(defender, dmg)
		},
	},
	15016214: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill) int32 { return 500 },
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _, _ bool) int32 {
			// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-05: 70% MaxHP cap cumulatively across all segments of the same cast.
			return e.heroAuditLalisCapIncomingDmgLocked(defender, dmg)
		},
	},
	15016473: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side && t.EffectiveMaxHP() > 0 && t.HP*1000 < t.EffectiveMaxHP()*400 {
					part01ApplySelfBuff(e, actor, 40402106, 1, "part03:15016473:atklarge")
					return
				}
			}
		},
	},
	15016477: {
		PassiveDerived: phase3bS01NoCareerDefPassive(5),
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || defender.IsDead {
				return
			}
			push := float32(0.05)
			if part01CountGainBuffs(defender) > 0 {
				push = 0.10
			}
			e.addProceedingLocked(defender, push)
		},
	},
	15016487: {
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, passiveSk *CombatSkill) []AttrModifier {
			var mods []AttrModifier
			if holder != nil && part01CountGainBuffs(holder) > 0 {
				mods = append(mods,
					AttrModifier{Enum: config.BuffAttrSpdVary, Value: 300},
					AttrModifier{Enum: config.BuffAttrAcc, Value: 500},
				)
			}
			if defMods := phase3bS01NoCareerDefPassive(5)(e, holder, passiveSk); len(defMods) > 0 {
				mods = append(mods, defMods...)
			}
			return mods
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil || defender.IsDead {
				return
			}
			push := float32(0.05)
			if part01CountGainBuffs(defender) > 0 {
				push = 0.10
			}
			e.addProceedingLocked(defender, push)
		},
	},
	15016602: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || !part01HasInfluence(actor, 10003) {
				return
			}
			// HERO-P2-11: S3 减 2 回合 CD 后必须同步 SkillListPb 与 CooldownUpdates（cdlist）。
			var oldCD int32
			if s3 := actor.Skills[3]; s3 != nil {
				oldCD = s3.CurrentCD
			}
			part03ReduceSkillCD(actor, 3, 2)
			if s3 := actor.Skills[3]; s3 != nil && !s3.IsPassive && s3.CurrentCD != oldCD {
				actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
				e.t47PushCDUpdateLocked(actor, s3, res)
			}
			skillFullHealFighterLocked(e, actor, actor, int32(float64(actor.EffectiveMaxHP())*0.12), res)
		},
	},
	15016603: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			anyBurn := false
			for _, t := range targets {
				if t != nil && t.Side != actor.Side && part01HasInfluence(t, 10003) {
					anyBurn = true
					break
				}
			}
			if !anyBurn {
				return
			}
			raw := 0.424 * float64(actor.EffectiveAtk())
			for _, foe := range e.t47LivingFoesLocked(actor) {
				dmg := skillFullMitigatedRawDamage(raw, foe.EffectiveDef(), 0.70)
				if dmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, foe, dmg, res)
				}
			}
		},
	},
	15016604: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			anyBurn := false
			for _, t := range targets {
				if t != nil && t.Side != actor.Side && part01HasInfluence(t, 10003) {
					anyBurn = true
					break
				}
			}
			if !anyBurn {
				return
			}
			raw := 0.424 * float64(actor.EffectiveAtk())
			for _, foe := range e.t47LivingFoesLocked(actor) {
				dmg := skillFullMitigatedRawDamage(raw, foe.EffectiveDef(), 0.70)
				if dmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, foe, dmg, res)
				}
			}
		},
	},
	15016666: {
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return 500 },
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				e.ExecuteDispelLocked(actor, 2, -1)
			}
		},
	},
	15016667: {
		PassiveDerived: func(_ *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if holder == nil {
				return nil
			}
			var types int32
			if part01HasInfluence(holder, 10003) {
				types++
			}
			if part01HasInfluence(holder, 10002) {
				types++
			}
			if types == 0 {
				return nil
			}
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: -400 * types}}
		},
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && part01CountGainBuffs(attacker) == 0 {
				return part03ScaleDR(dmg, 0.20)
			}
			return dmg
		},
	},
	15016668: {
		PassiveDerived: func(_ *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if holder == nil {
				return nil
			}
			var types int32
			if part01HasInfluence(holder, 10003) {
				types++
			}
			if part01HasInfluence(holder, 10002) {
				types++
			}
			if types == 0 {
				return nil
			}
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: -300 * types}}
		},
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && part01CountGainBuffs(attacker) == 0 {
				return part03ScaleDR(dmg, 0.20)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if landed && e != nil && defender != nil && !defender.IsDead {
				e.addProceedingLocked(defender, 0.10)
			}
		},
	},
	15016669: {
		PassiveDerived: func(_ *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if holder == nil {
				return nil
			}
			var types int32
			if part01HasInfluence(holder, 10003) {
				types++
			}
			if part01HasInfluence(holder, 10002) {
				types++
			}
			if types == 0 {
				return nil
			}
			return []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: -300 * types}}
		},
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && part01CountGainBuffs(attacker) == 0 {
				return part03ScaleDR(dmg, 0.40)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if landed && e != nil && defender != nil && !defender.IsDead {
				e.addProceedingLocked(defender, 0.15)
			}
		},
	},
	15016674: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if p2bPart01TargetDeflectedInRes(res, target) {
				return
			}
			// D2-09: 原文「赋予攻击力低于自身基础值的目标速度下降状态，持续 2 回合」，走抵抗/免疫检定。
			if target.EffectiveAtk() < actor.Atk {
				part04ApplyDebuffWithResist(e, actor, target, 50000049, 2, 100, false, "part03:15016674:slow")
			}
		},
	},
	15016675: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			// D2-10: 伤害前执行自身拆盾、解除敌方 2 增益与抗性/免疫受控的 -30% 击退，并记录本帧护盾快照供伤害增幅使用。
			e.bossAudit15016675PreCastLocked(actor, targets)
		},
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if actor != nil && (part01HasShield(actor) || e.bossAudit15016675HadShieldLocked(actor)) {
				return 1.30
			}
			return 1.0
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			e.bossAudit15016675ClearLocked(actor)
		},
	},
	15016677: {
		PassiveDerived: phase3bS01NoCareerDefPassive(5),
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && (attacker.Element == 2 || attacker.Element == 3) {
				return part03ScaleDR(dmg, 0.25)
			}
			return dmg
		},
	},
	15016678: {
		PassiveDerived: phase3bS01NoCareerDefPassive(1),
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && (attacker.Element == 2 || attacker.Element == 3) {
				return part03ScaleDR(dmg, 0.25)
			}
			return dmg
		},
	},
	15016685: {
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if actor == nil {
				return 1.0
			}
			amp := 0.50 - 0.10*float64(part03CountDebuffs(actor))
			if amp < 0 {
				return 1.0
			}
			return 1.0 + amp
		},
	},
	15016686: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if p2bPart01TargetDeflectedInRes(res, target) {
				return
			}
			// D2-09: 原文「赋予速度低于自身的目标速度下降状态，持续 2 回合。判断条件不受自身被动提供属性增幅影响。」
			if target.EffectiveSpd() < bossAuditNonPassiveSpd(actor) {
				part04ApplyDebuffWithResist(e, actor, target, 50000049, 2, 100, false, "part03:15016686:slow")
			}
		},
	},
	15016687: {
		PassiveDerived: phase3bS01NoCareerDefPassive(1),
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && (attacker.Element == 1 || attacker.Element == 2) {
				return part03ScaleDR(dmg, 0.25)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if landed && e != nil && defender != nil && !defender.IsDead && part03CountDebuffs(defender) >= 4 {
				e.ExecuteDispelLocked(defender, 2, 2)
			}
		},
	},
	15016688: {
		PassiveDerived: phase3bS01NoCareerDefPassive(4),
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && (attacker.Element == 1 || attacker.Element == 2) {
				return part03ScaleDR(dmg, 0.25)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if landed && e != nil && defender != nil && !defender.IsDead && part03CountDebuffs(defender) == 0 {
				e.addProceedingLocked(defender, 0.20)
			}
		},
	},
	15016695: {
		PostCastAfterReset: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if actor == nil {
				return
			}
			n := int32(part01CountGainBuffs(actor))
			if n > 3 {
				n = 3
			}
			if n > 0 {
				part03ReduceSkillCD(actor, 3, n)
			}
		},
	},
	15016697: {
		PassiveDerived: phase3bS01NoCareerDefPassive(2),
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && (attacker.Element == 3 || attacker.Element == 1) {
				return part03ScaleDR(dmg, 0.25)
			}
			return dmg
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || res == nil {
				return
			}
			for _, h := range res.TargetHits {
				if h.IsDodged() || h.DmgType == 5 || h.DamageValue <= 0 {
					continue
				}
				deflected := false
				for _, d := range res.DeflectedUnits {
					if d.Side == h.Side && d.Pos == h.PosIndex {
						deflected = true
						break
					}
				}
				if deflected {
					continue
				}
				target := e.fighterLocked(h.Side, h.PosIndex)
				if target == nil || target.IsDead || target.Side == actor.Side {
					continue
				}
				maxHP := target.EffectiveMaxHP()
				if maxHP > 0 && int64(h.DamageValue)*100 > int64(maxHP)*35 {
					phase3bS01ApplyDebuffLocked(e, actor, target, phase3bStateStun, 50999602, 1, false, "p3b:15016697:stun")
				}
			}
		},
	},
	15016698: {
		PassiveDerived: phase3bS01NoCareerDefPassive(3),
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if !ignoreDR && attacker != nil && (attacker.Element == 3 || attacker.Element == 1) {
				return part03ScaleDR(dmg, 0.25)
			}
			return dmg
		},
	},
	15016801: part03IceBanAmpRule(0.15),
	15016802: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && part03HasState(target, 50168000) {
				return 1.20
			}
			return 1.0
		},
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			// Live attack hits (castSk != nil) already apply 15016802 DR via t299ReductionPctLocked
			// (max-of-DRs rule); skip here to avoid double-counting.
			if castSk != nil || ignoreDR || e == nil || defender == nil {
				return dmg
			}
			foes := e.t47LivingFoesLocked(defender)
			if len(foes) == 0 {
				return dmg
			}
			anyBan, allBan := false, true
			for _, f := range foes {
				if part03HasState(f, 50168000) {
					anyBan = true
				} else {
					allBan = false
				}
			}
			if allBan {
				return part03ScaleDR(dmg, 0.30)
			}
			if anyBan {
				return part03ScaleDR(dmg, 0.10)
			}
			return dmg
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || castSk == nil || castSk.IsPassive {
				return
			}
			isAtk := false
			for _, t := range targets {
				if t != nil && t.Side != actor.Side {
					isAtk = true
					break
				}
			}
			if !isAtk && castSk.BoxType == 3 {
				return
			}
			if !isAtk && len(targets) == 0 {
				return
			}
			for _, t := range e.t47LivingFoesLocked(actor) {
				if t != nil && !t.IsDead {
					if bs := BuffSpecFromConfig(50168000, 2); bs != nil {
						bs.SourceSide = actor.Side
						bs.SourcePos = actor.Position
						bs.Label = "part03:15016802:ice"
						e.applyBuffLocked(t.Side, t.Position, bs)
					}
				}
			}
		},
	},
	15016803: part03IceBanAmpRule(0.30),
	15016804: part03IceBanAmpRule(0.30),
	15016901: part03PhoenixDebuffAmpRule(),
	15016903: part03PhoenixDebuffAmpRule(),
	15016904: part03PhoenixDebuffAmpRule(),
	15017203: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			c := actor.CP >= 100
			state.mod17203Consumed[key] = c
			if c {
				actor.CP -= 100
				// HERO-P1-13: 100 CP 强化 S3 声明「本次攻击不会获得能量」，阻断 S2 暴击/施放回能。
				e.heroAuditStateLocked().meiyingNoCPGainActive = true
			}
		},
		DefPierce: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) float64 {
			if e != nil && actor != nil && e.part03RuntimeStateLocked().mod17203Consumed[part03ActorKey(e, actor)] {
				return 0.50
			}
			return 0
		},
		PostHit: func(e *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, _ int32, wasCrit bool, _ *SkillExecutionResult) {
			if !wasCrit || e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			if e.part03RuntimeStateLocked().mod17203Consumed[part03ActorKey(e, actor)] {
				return
			}
			cp := []int32{5, 5, 7, 7, 10, 10}[part03LvIdx(sk, 6)]
			e.t35AddCPLocked(actor, cp)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.part03RuntimeStateLocked().mod17203Consumed, part03ActorKey(e, actor))
			}
		},
	},
	15017404: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.EffectiveMaxHP() > 0 && target.HP*1000 < target.EffectiveMaxHP()*500 {
				return 1.20
			}
			return 1.0
		},
	},
	15017801: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || isExtraAction {
				return
			}
			tgt := part01FirstLivingTarget(e, actor, targets)
			if tgt == nil {
				return
			}
			var cands []*CombatFighter
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally != actor && part02CanAssistLocked(ally) {
					cands = append(cands, ally)
				}
			}
			if len(cands) == 0 {
				return
			}
			var picked *CombatFighter
			if part01CountGainBuffs(actor) > 0 {
				var bestAtk int32
				for _, c := range cands {
					if a := c.EffectiveAtk(); picked == nil || a > bestAtk {
						picked = c
						bestAtk = a
					}
				}
			} else {
				picked = cands[e.rollUniformIndexLocked(tgt, int32(len(cands)), SkillFWRollAxisTargetSelection, "part03:15017801:assist", "part03:15017801", 0)]
			}
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            picked.ID,
				actorRef:         t35ActorRefForEngineLocked(e, picked),
				actorRefRequired: true,
				slot:             1,
				targetPos:        tgt.Position,
				key:              t35EventKey("part03:15017801:assist", picked.ID, tgt.ID),
				stageparam:       4,
				skill:            picked.Skills[1],
			})
		},
	},
	15018301: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				e.part03RuntimeStateLocked().mod18301CounterWas[part03ActorKey(e, actor)] = e.executingCounter
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || sk == nil {
				return
			}
			key := part03ActorKey(e, actor)
			if !e.part03RuntimeStateLocked().mod18301CounterWas[key] || part03HasState(target, 40901302) {
				return
			}
			idx := part03LvIdx(sk, 6)
			base := []int{50, 50, 60, 60, 75, 75}[idx]
			want := []int{75, 75, 85, 85, 100, 100}[idx]
			if want <= base {
				return
			}
			needPct := int(math.Round(float64(want-base) / float64(100-base) * 100.0))
			if e.rollActiveBuffProbabilityLocked(target, int32(needPct), "part03:15018301:ctratk", 0) {
				if bs := BuffSpecFromConfig(40901302, 1); bs != nil {
					bs.SourceSide = actor.Side
					bs.SourcePos = actor.Position
					bs.Label = "part03:15018301:ctratk"
					e.applyBuffLocked(target.Side, target.Position, bs)
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.part03RuntimeStateLocked().mod18301CounterWas, part03ActorKey(e, actor))
			}
		},
	},
	15018501: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			e.spPavlisCheckChaseLocked(actor)
		},
	},
	15018502: part03SuiJinResAccRule([]int32{100, 120, 140, 140, 170, 200}, 0, false),
	15018506: part03SuiJinResAccRule([]int32{100, 120, 140, 140, 170, 200}, 0, false),
	15018509: part03SuiJinResAccRule([]int32{300, 320, 340, 340, 370, 400}, 200, false),
	15018510: part03SuiJinResAccRule([]int32{300, 320, 340, 340, 370, 400}, 200, true),
	15018519: part03SuiJinResAccRule([]int32{200}, 200, false),
	15018520: part03SuiJinResAccRule([]int32{200}, 200, true),
	15018503: {
		// HERO-P1-07: S3 驱散敌方 2 增益移至 Slot 6（伤害与 100% 吸血团疗之后、技能干扰之前）。
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				var sid int32
				switch ally.Element {
				case 1:
					sid = 50185322
				case 2:
					sid = 50185320
				case 3:
					sid = 50185321
				}
				if sid > 0 {
					if bs := BuffSpecFromConfig(sid, 3); bs != nil {
						bs.SourceSide = actor.Side
						bs.SourcePos = actor.Position
						bs.Label = "part03:15018503:domain"
						e.applyBuffLocked(ally.Side, ally.Position, bs)
					}
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			e.spPavlisCheckChaseLocked(actor)
		},
	},
	15018504: func() SkillFullModifierRule {
		base := finishP34SkillFullRule15018504()
		origAfter := base.PostCastAfterReset
		base.PostCastAfterReset = func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction bool, res *SkillExecutionResult) {
			if origAfter != nil {
				origAfter(e, actor, sk, targets, directKills, isExtraAction, res)
			}
			e.spPavlisCheckChaseLocked(actor)
		}
		return base
	}(),
	15018505: {
		// HERO-P1-07: S3 驱散敌方 2 增益移至 Slot 6（伤害与 100% 吸血团疗之后、技能干扰之前）。
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				var sid int32
				switch ally.Element {
				case 1:
					sid = 50185322
				case 2:
					sid = 50185320
				case 3:
					sid = 50185321
				}
				if sid > 0 {
					if bs := BuffSpecFromConfig(sid, 3); bs != nil {
						bs.SourceSide = actor.Side
						bs.SourcePos = actor.Position
						bs.Label = "part03:15018505:domain"
						e.applyBuffLocked(ally.Side, ally.Position, bs)
					}
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			e.spPavlisCheckChaseLocked(actor)
		},
	},
	15018507: {
		// HERO-P1-07: S3 驱散敌方 2 增益移至 Slot 6（伤害与 100% 吸血团疗之后、技能干扰之前）。
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				for _, sid := range []int32{50185320, 50185321, 50185322} {
					if bs := BuffSpecFromConfig(sid, 3); bs != nil {
						bs.SourceSide = actor.Side
						bs.SourcePos = actor.Position
						bs.Label = "part03:15018507:domain"
						e.applyBuffLocked(ally.Side, ally.Position, bs)
					}
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			e.spPavlisCheckChaseLocked(actor)
		},
	},
	15018508: {
		CannotBeCounter: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		// HERO-P1-07: S3 驱散敌方 2 增益移至 Slot 6（伤害与 100% 吸血团疗之后、技能干扰之前）。
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				for _, sid := range []int32{50185320, 50185321, 50185322} {
					if bs := BuffSpecFromConfig(sid, 3); bs != nil {
						bs.SourceSide = actor.Side
						bs.SourcePos = actor.Position
						bs.Label = "part03:15018508:domain"
						e.applyBuffLocked(ally.Side, ally.Position, bs)
					}
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			e.spPavlisCheckChaseLocked(actor)
		},
	},
	15019011: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && sk != nil {
				atkID := part03ResolveItemShowStateID(sk.OverviewID, sk.SkillLevel, 50999001, 40102124)
				part01ApplySelfBuff(e, actor, atkID, 3, "part03:15019011:atkup")
			}
		},
	},
	15019014: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && sk != nil {
				// 与 skills_bulk_part03_full_verified.go:231 的 before-hit 状态 ID 50000001 保持同 ID 幂等刷新，不双挂。
				part01ApplySelfBuff(e, actor, 50000001, 3, "part03:15019014:atkup")
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			// 15019014 配表 SkilloverviewData.cpGain=40 已由标准 CP 通道结算，此处不再重复叠加 +40。
			e.part03RuntimeStateLocked().mod19014DRReady[part03ActorKey(e, actor)] = true
		},
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, dmg int32, _, ignoreDR bool) int32 {
			if ignoreDR || e == nil || defender == nil {
				return dmg
			}
			if e.part03RuntimeStateLocked().mod19014DRReady[part03ActorKey(e, defender)] &&
				(part03HasState(defender, 50127330) || part03HasState(defender, 40300002)) {
				return part03ScaleDR(dmg, 0.30)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || defender == nil {
				return
			}
			key := part03ActorKey(e, defender)
			delete(e.part03RuntimeStateLocked().mod19014DRReady, key)
			part03RemoveBuffByStateAndSource(e, defender, 50127330)
			part03RemoveBuffByStateAndSource(e, defender, 40300002)
		},
	},
	15019101: part03BlackFoxS1Rule(50),
	15019104: part03BlackFoxS1Rule(100),
	15019102: part03BlackFoxS2Rule(true),
	15019105: part03BlackFoxS2Rule(true),
	15019107: part03BlackFoxS2Rule(true),
	15019108: part03BlackFoxS2Rule(true),
	15019109: part03BlackFoxS2Rule(false),
	15019103: part03BlackFoxS3Rule(),
	15019106: part03BlackFoxS3Rule(),
	15019110: part03BlackFoxS3Rule(),
	15019203: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			maxHP := actor.EffectiveMaxHP()
			if maxHP > 0 && actor.HP*1000 >= maxHP*500 {
				ratio := []float64{0.20, 0.20, 0.21, 0.21, 0.22, 0.22, 0.24, 0.24}[part03LvIdx(sk, 8)]
				part03GrantAllyShield(e, actor, actor, 1, ratio, "part03:15019203:shield")
			} else if maxHP > 0 && !part03HasState(actor, 40500001) {
				if bs := BuffSpecFromConfig(40500001, 1); bs != nil {
					bs.Uses = 1
					bs.SourceSide = actor.Side
					bs.SourcePos = actor.Position
					bs.Label = "part03:15019203:inv"
					e.applyBuffLocked(actor.Side, actor.Position, bs)
				}
			}
		},
	},
	15019204: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			idx := part03LvIdx(sk, 8)
			if part03HasState(actor, 50192210) {
				allyRatio := []float64{0.10, 0.10, 0.105, 0.105, 0.11, 0.11, 0.12, 0.12}[idx]
				for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
					if ally != nil && !ally.IsDead && ally != actor {
						part03GrantAllyShield(e, actor, ally, 2, allyRatio, "part03:15019204:allyshield")
					}
				}
			}
			maxHP := actor.EffectiveMaxHP()
			if maxHP > 0 && actor.HP*1000 >= maxHP*500 {
				selfRatio := []float64{0.20, 0.20, 0.21, 0.21, 0.22, 0.22, 0.24, 0.24}[idx]
				part03GrantAllyShield(e, actor, actor, 1, selfRatio, "part03:15019204:shield")
			} else if maxHP > 0 && !part03HasState(actor, 40500001) {
				if bs := BuffSpecFromConfig(40500001, 1); bs != nil {
					bs.Uses = 1
					bs.SourceSide = actor.Side
					bs.SourcePos = actor.Position
					bs.Label = "part03:15019204:inv"
					e.applyBuffLocked(actor.Side, actor.Position, bs)
				}
			}
		},
	},
	15015604: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && target != nil && !target.IsDead && IsFighterStunned(target) {
				e.addProceedingLocked(actor, 0.10)
			}
		},
	},
	15017002: part03GlicinRule(),
	15017004: part03GlicinRule(),
	15018314: {
		AllyOnAttackedHit: func(e *CombatEngine, defender, _, holder *CombatFighter, _, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || holder == nil || holder.IsDead || defender == nil || holder == defender {
				return
			}
			lowUnder50 := false
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
				if ally == nil || ally.IsDead {
					continue
				}
				if mhp := ally.EffectiveMaxHP(); mhp > 0 && ally.HP*1000 < mhp*500 {
					lowUnder50 = true
					break
				}
			}
			if !lowUnder50 {
				return
			}
			// HERO-P1-03b: 15018314 3 回合冷却按完整大回合 currentCycleRoundLocked 计，非单单位 e.Round。
			cur := e.currentCycleRoundLocked()
			stHA := e.heroAuditStateLocked()
			ref := e.heroAuditActorRefLocked(holder)
			if lastR, ok := stHA.midgard18314LastCyc[ref]; ok && cur-lastR < 3 {
				return
			}
			stHA.midgard18314LastCyc[ref] = cur
			e.addProceedingLocked(holder, 0.30)
			part01ApplySelfBuff(e, holder, 50183352, 1, "part03:15018314:acc")
		},
	},
	15018516: func() SkillFullModifierRule {
		rule := part03SuiJinResAccRule([]int32{100}, 0, false)
		rule.IncomingDR = func(e *CombatEngine, defender, attacker *CombatFighter, _, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || e == nil || defender == nil || attacker == nil || dmg <= 0 {
				return dmg
			}
			if part03HasT299SpeedSkill(defender) {
				return dmg
			}
			return part03ScaleDR(dmg, part03SpeedDR(attacker.EffectiveSpd()))
		}
		rule.AllyIncomingDR = func(e *CombatEngine, defender, attacker, holder *CombatFighter, _, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if ignoreDR || !isGroup || e == nil || defender == nil || attacker == nil || holder == nil || holder == defender || dmg <= 0 {
				return dmg
			}
			if part03HasT299SpeedSkillInTeam(e, defender.Side) {
				return dmg
			}
			return part03ScaleDR(dmg, part03SpeedDR(attacker.EffectiveSpd()))
		}
		return rule
	}(),
}

func part03AnzuHealStackRule(step int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			if state.mod1612HealStacks[key] < 3 {
				state.mod1612HealStacks[key]++
			}
		},
		HealReceivedDelta: func(e *CombatEngine, target *CombatFighter, _ *CombatSkill) int32 {
			if e == nil || target == nil {
				return 0
			}
			return e.part03RuntimeStateLocked().mod1612HealStacks[part03ActorKey(e, target)] * step
		},
	}
}

func part03GlicinRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreAttackAllyDefPermille: func(_ *CombatEngine, target, _ *CombatFighter, _, passiveSk *CombatSkill, isGroup bool) int32 {
			if !isGroup || target == nil || passiveSk == nil {
				return 0
			}
			return []int32{250, 270, 270, 300, 300, 350}[part03LvIdx(passiveSk, 6)]
		},
	}
}

// part03SpeedDR 按攻击者千分点速度（1000 = 1.0 显示速度）返回 15018516 对应减伤比例（>160/200/240 → 12%/18%/24%）。
func part03SpeedDR(spd int32) float64 {
	switch {
	case spd > 240000:
		return 0.24
	case spd > 200000:
		return 0.18
	case spd > 160000:
		return 0.12
	default:
		return 0
	}
}

func part03HasT299SpeedSkill(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, sk := range f.Skills {
		if sk == nil {
			continue
		}
		switch sk.OverviewID {
		case 15018502, 15018506, 15018509, 15018510, 15018519, 15018520:
			return true
		}
	}
	return false
}

func part03HasT299SpeedSkillInTeam(e *CombatEngine, side UnitSide) bool {
	if e == nil {
		return false
	}
	for _, f := range e.teamForSideLocked(side) {
		if f != nil && !f.IsDead && part03HasT299SpeedSkill(f) {
			return true
		}
	}
	return false
}

func part03SpiderCoverRule(knock15 bool) SkillFullModifierRule {
	atkRates := []float64{0.53, 0.556, 0.583, 0.636, 0.689}
	hpRates := []float64{0.042, 0.045, 0.047, 0.051, 0.055}
	return SkillFullModifierRule{
		OverridePower: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ float64) (float64, float64, bool) {
			if e == nil || actor == nil {
				return 0, 0, false
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			if sp, ok := state.mod107CounterPending[key]; ok && sp.usePower {
				return sp.basePower, 1.0, true
			}
			return 0, 0, false
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, actor)
			sp, ok := state.mod107CounterPending[key]
			if !ok {
				return
			}
			if e.stateResistBlockLocked(actor, target, resistGateSpec{StateID: 40901302, Duration: 2, Probability: 100, LegacyHostile: true}, "part03:150107:atkdn", 0) == resistNotBlocked {
				if bs := BuffSpecFromConfig(40901302, 2); bs != nil {
					bs.SourceSide = actor.Side
					bs.SourcePos = actor.Position
					bs.Label = "part03:150107:atkdn"
					e.applyBuffLocked(target.Side, target.Position, bs)
				}
				if sp.knock15 {
					e.addProceedingLocked(target, -0.15)
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				delete(e.part03RuntimeStateLocked().mod107CounterPending, part03ActorKey(e, actor))
			}
		},
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, holder *CombatFighter, _, passiveSk *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if !landed || e == nil || holder == nil || defender == nil || holder == defender || holder.IsDead || attacker == nil || attacker.IsDead || attacker.Side == holder.Side || passiveSk == nil || e.executingCounter || t225HasControl(holder) {
				return
			}
			if !part01HasInfluence(defender, 2) {
				return
			}
			state := e.part03RuntimeStateLocked()
			key := part03ActorKey(e, holder)
			waveKey := part03WaveKey(e, holder)
			if lastR, ok := state.mod107LastRound[waveKey]; ok && lastR == e.Round {
				return
			}
			state.mod107LastRound[waveKey] = e.Round
			idx := part03LvIdx(passiveSk, len(atkRates))
			pwr := atkRates[idx]*float64(holder.EffectiveAtk()) + hpRates[idx]*float64(holder.EffectiveMaxHP())
			state.mod107CounterPending[key] = part03CounterSpec{
				basePower:   pwr,
				usePower:    true,
				applyAtkDn:  true,
				knock15:     knock15,
				originOvID:  passiveSk.OverviewID,
				originLevel: passiveSk.SkillLevel,
			}
			sumID, branchID, _, _ := resolveDisplaySkillSpec(holder, passiveSk.OverviewID, passiveSk.SkillLevel)
			e.t35RunExtraLocked(t35ExtraReq{
				actor:            holder.ID,
				actorRef:         t35ActorRefForEngineLocked(e, holder),
				actorRefRequired: true,
				slot:             2,
				targetPos:        attacker.Position,
				key:              t35EventKey("part03:150107:cover", holder.ID, attacker.ID),
				stageparam:       3,
				counter:          true,
				skill: &CombatSkill{
					OverviewID:   passiveSk.OverviewID,
					SkillLevel:   passiveSk.SkillLevel,
					SkillPos:     2,
					SumID:        sumID,
					BranchID:     branchID,
					IsPassive:    false,
					TargetAmount: 1,
					BoxType:      1,
					Rates:        []float64{1},
					TotalRate:    1,
				},
			})
		},
	}
}
