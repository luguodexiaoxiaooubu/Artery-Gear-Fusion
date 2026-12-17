package combat

import (
	"fmt"
	"sync"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART01", map[int32]SkillFullModifierRule{
		// 15004314（风魔忍 EW30）：自身攻击后触发追加攻击（如 S1 触发「万天」）时，必杀技 CD -1（每回合 1 次）。
		15004314: {
			HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
				e.b02L06FumaChaseCDLocked(actor, castSk, passiveSk, isExtraAction, res)
			},
		},
		// 15004802（匿刃幽灵 S2）：目标存在增益时伤害 +15%；无条件解除目标 1 个增益状态；成功解除敌方增益时延长自身全部增益 1 回合。
		15004802: {
			CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
				if part01CountGainBuffs(target) > 0 || t216HasBuffState(target) {
					return 1.15
				}
				return 1.0
			},
			PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
				p2bPart01PreCast4802(e, actor)
			},
			PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
				if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
					return
				}
				if part01TargetDeflectedInRes(res, target) {
					return
				}
				if res != nil {
					for _, hit := range res.TargetHits {
						if hit.Side == target.Side && hit.PosIndex == target.Position && hit.IsDodged() {
							return
						}
					}
				}
				e.ExecuteDispelLocked(target, 1, 1)
			},
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				p2bPart01PostCast4802(e, actor)
			},
		},
		// 15005302（帕芙妮丝 S2 金辉普照）：later_cond_t227 仅判锚目标烧伤，本规则在 PostHit 补齐其余 AOE 受击目标的 60% 烧伤判定。
		15005302: {
			HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
				p2bPart01Record5302Anchor(e, actor, castSk, isExtraAction, res)
			},
			PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
				p2bPart01PostHit5302(e, actor, target, sk, res)
			},
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				p2bPart01Clear5302Anchor(e, actor, sk)
			},
		},
		// 15006104（维尔贝娜觉醒 S2）：自身处于〈怪力〉状态时，对命中目标额外进行 1 次〈防御力下降〉判定。
		15006104: {
			PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
				p2bPart01PostHit6104(e, actor, target, sk, res)
			},
		},
		// 15006702（康纳 S2 反射涂层）：被动自身回避率提高 35/40/45/50%（350/400/450/500 permille）。
		15006702: {
			EvasionDelta: func(e *CombatEngine, _, _ *CombatFighter, _, passiveSk *CombatSkill) int32 {
				if e != nil && e.passivesDisabled {
					return 0
				}
				if passiveSk == nil || passiveSk.SkillLevel <= 0 {
					return 0
				}
				switch passiveSk.SkillLevel {
				case 1:
					return 350
				case 2:
					return 400
				case 3:
					return 450
				default:
					return 500
				}
			},
		},
		// 15006782（康纳敌方被动）：自身回避率提升 20%，若自身存在增益状态则提升至 50%（200 / 500 permille）。
		15006782: {
			EvasionDelta: func(e *CombatEngine, defender, _ *CombatFighter, _, passiveSk *CombatSkill) int32 {
				if e != nil && e.passivesDisabled {
					return 0
				}
				if defender == nil || defender.IsDead || passiveSk == nil || passiveSk.SkillLevel <= 0 {
					return 0
				}
				if part01CountGainBuffs(defender) > 0 {
					return 500
				}
				return 200
			},
		},
	})
}

type p2bPart01SavedBuffs struct {
	stateID int32
	entries []*CombatBuff
}

type p2bPart01EngineState struct {
	mu sync.Mutex

	// 15004802：施放前特效切片长度快照，用于在 PostCastPreSnapshot 判断本次是否实际驱散了敌方增益。
	pre4802StageEffLen   int
	pre4802PendingEffLen int
	pre4802Recorded      bool

	// 15005302：outer 基础攻击选出的锚目标（由 later_cond_t227.go:505 唯一处理）。
	prismAnchors map[*CombatFighter]*CombatFighter

	// 15006214：PreCast 状态快照与 PostHit 非闪避命中目标集。
	pre6214Active  bool
	pre6214States  [3]int32
	pre6214Targets map[string][]p2bPart01SavedBuffs
	hit6214Targets map[*CombatFighter]bool
}

func p2bPart01StateForEngine(e *CombatEngine) *p2bPart01EngineState {
	if e == nil {
		return nil
	}
	if st := e.p2bPart01State.Load(); st != nil {
		return st
	}
	st := &p2bPart01EngineState{
		prismAnchors:   map[*CombatFighter]*CombatFighter{},
		pre6214Targets: map[string][]p2bPart01SavedBuffs{},
		hit6214Targets: map[*CombatFighter]bool{},
	}
	if e.p2bPart01State.CompareAndSwap(nil, st) {
		return st
	}
	return e.p2bPart01State.Load()
}

func p2bPart01FighterKey(f *CombatFighter) string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("%s:%d", f.Side, f.Position)
}

func p2bPart01CloneBuff(b *CombatBuff) *CombatBuff {
	if b == nil {
		return nil
	}
	cp := *b
	if len(b.Mods) > 0 {
		cp.Mods = append([]AttrModifier(nil), b.Mods...)
	}
	return &cp
}

func p2bPart01TargetDeflectedInRes(res *SkillExecutionResult, target *CombatFighter) bool {
	return targetDeflectedInResult(res, target)
}

func p2bPart01SpecByItem(ovID, level, itemShowID int32) (ActiveBuffSpec, bool) {
	for _, sp := range ActiveBuffSpecsForSkill(ovID, level) {
		if sp.ItemShowID == itemShowID && sp.StateID > 0 {
			return sp, true
		}
	}
	return ActiveBuffSpec{}, false
}

// ---- 15004802：成功解除增益后延长自身全部增益 1 回合 ----

func p2bPart01PreCast4802(e *CombatEngine, actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pre4802StageEffLen = len(e.stagePostEffects)
	st.pre4802PendingEffLen = len(e.pendingEffects)
	st.pre4802Recorded = true
}

func p2bPart01PostCast4802(e *CombatEngine, actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	recorded := st.pre4802Recorded
	stageStart := st.pre4802StageEffLen
	pendingStart := st.pre4802PendingEffLen
	st.pre4802Recorded = false
	st.pre4802StageEffLen = 0
	st.pre4802PendingEffLen = 0
	st.mu.Unlock()

	if !recorded {
		return
	}
	dispelled := false
	checkSlice := func(slice []buffEffectWire, start int) bool {
		if start < 0 || start > len(slice) {
			return false
		}
		for _, w := range slice[start:] {
			if w.EffectID == BuffEffectDispelBuff && w.Side != string(actor.Side) {
				return true
			}
		}
		return false
	}
	if checkSlice(e.stagePostEffects, stageStart) || checkSlice(e.pendingEffects, pendingStart) {
		dispelled = true
	}
	if dispelled {
		part01ExtendGainBuffs(actor, 1)
	}
}

// ---- 15005302：补齐 AOE 非锚目标烧伤判定 ----

func p2bPart01Record5302Anchor(e *CombatEngine, actor *CombatFighter, castSk *CombatSkill, isExtraAction bool, res *SkillExecutionResult) {
	if e == nil || isExtraAction || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || res == nil {
		return
	}
	if castSk.SkillPos != 1 || castSk.BoxType != 1 {
		return
	}
	anchor := e.t227BurningTargetLocked(actor, res)
	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	defer st.mu.Unlock()
	if anchor != nil {
		st.prismAnchors[actor] = anchor
	} else {
		delete(st.prismAnchors, actor)
	}
}

func p2bPart01Clear5302Anchor(e *CombatEngine, actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || !sk.T227Extra {
		return
	}
	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	delete(st.prismAnchors, actor)
	st.mu.Unlock()
}

func p2bPart01PostHit5302(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	// 15005302 AOE burn is now applied directly to all living foes in later_cond_t227.go:505;
	// keep no-op here to avoid double-rolling burns on non-anchor targets.
	// （旧实现的逐目标烧伤判定保留在上游 later_cond_t227.go，此处不再重复结算；
	//  dead branch 已删除，保证 go vet 的 unreachable 检查通过。）
	_ = e
	_ = actor
	_ = target
	_ = sk
	_ = res
}

// ---- 15006104：〈怪力〉状态下额外 1 次〈防御力下降〉判定 ----

func p2bPart01HasRageState(actor *CombatFighter) bool {
	if actor == nil || actor.IsDead {
		return false
	}
	if b3L03HoldsRageState(actor) {
		return true
	}
	if t12SkillByOverview(actor, 15006102) == nil {
		for _, sid := range t182MonsterStateIDs(15006102, 1) {
			if t35HasState(actor, sid) {
				return true
			}
		}
	}
	return false
}

func p2bPart01PostHit6104(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || target == nil || actor.IsDead || target.IsDead || actor.Side == target.Side || sk == nil {
		return
	}
	if part01TargetDeflectedInRes(res, target) {
		return
	}
	if !p2bPart01HasRageState(actor) {
		return
	}
	sp, ok := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, itemShowDefDown)
	if !ok {
		return
	}
	prob := sp.Probability
	if prob <= 0 {
		prob = 50
	}
	dur := sp.Duration
	if dur <= 0 {
		dur = 2
	}
	if prob < 100 {
		if !e.rollActiveBuffProbabilityLocked(target, prob, "part01:15006104:extra-defdown", uint16(target.Position)) {
			return
		}
	}
	e.applyStateWithResistGateLocked(actor, target, sp.StateID, prob, dur, stateApplyOptions{
		ItemShowID:       sp.ItemShowID,
		Cause:            "part01:15006104:extra-defdown",
		Ordinal:          uint16(target.Position),
		Label:            "part01:15006104:extra-defdown",
		LegacyHostile:    true,
		QueueResistFloat: true,
	})
}

// ---- 15006214：伊莎贝尔 EW30 按 I18n 原文顺序与概率判定〈不可强化〉/〈防御力下降〉/〈防御力大幅下降〉 ----

const (
	p2bItemBanIncrease int32 = 50999605
	p2bItemDefDownBig  int32 = 50999302
)

func p2bPart01HasDefDownState(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == 102 && st.Icon != "debuff_defdownL" {
			return true
		}
	}
	return false
}

func p2bPart01PreCast15006214(e *CombatEngine, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || sk == nil {
		return
	}
	banSp, _ := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, p2bItemBanIncrease)
	defSp, _ := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, itemShowDefDown)
	bigSp, _ := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, p2bItemDefDownBig)
	states := [3]int32{banSp.StateID, defSp.StateID, bigSp.StateID}

	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	defer st.mu.Unlock()
	st.pre6214Active = true
	st.pre6214States = states
	st.pre6214Targets = map[string][]p2bPart01SavedBuffs{}
	st.hit6214Targets = map[*CombatFighter]bool{}
	for _, t := range targets {
		if t == nil {
			continue
		}
		saved := make([]p2bPart01SavedBuffs, 0, len(states))
		for _, sid := range states {
			if sid == 0 {
				continue
			}
			var entries []*CombatBuff
			for _, b := range t.Buffs {
				if b != nil && b.StateID == sid {
					entries = append(entries, p2bPart01CloneBuff(b))
				}
			}
			saved = append(saved, p2bPart01SavedBuffs{stateID: sid, entries: entries})
		}
		st.pre6214Targets[p2bPart01FighterKey(t)] = saved
	}
}

func p2bPart01PostHit15006214(e *CombatEngine, actor, target *CombatFighter) {
	if e == nil || actor == nil || target == nil || target.Side == actor.Side {
		return
	}
	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	st.hit6214Targets[target] = true
	st.mu.Unlock()
}

func p2bPart01PostCast15006214(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	st := p2bPart01StateForEngine(e)
	st.mu.Lock()
	preActive := st.pre6214Active
	states := st.pre6214States
	savedMap := st.pre6214Targets
	hitMap := st.hit6214Targets
	st.pre6214Active = false
	st.pre6214States = [3]int32{}
	st.pre6214Targets = map[string][]p2bPart01SavedBuffs{}
	st.hit6214Targets = map[*CombatFighter]bool{}
	st.mu.Unlock()

	banSp, hasBan := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, p2bItemBanIncrease)
	defSp, hasDef := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, itemShowDefDown)
	bigSp, hasBig := p2bPart01SpecByItem(sk.OverviewID, sk.SkillLevel, p2bItemDefDownBig)

	isTrackedState := func(sid int32) bool {
		if sid == 0 {
			return false
		}
		for _, s := range states {
			if s == sid {
				return true
			}
		}
		return (hasBan && sid == banSp.StateID) || (hasDef && sid == defSp.StateID) || (hasBig && sid == bigSp.StateID)
	}

	var effTargets []*CombatFighter
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		if preActive && !hitMap[t] {
			continue
		}
		if part01TargetDeflectedInRes(res, t) {
			continue
		}
		effTargets = append(effTargets, t)
	}

	applyDebuff := func(t *CombatFighter, sp ActiveBuffSpec, prob, dur int32, cause string) {
		if sp.StateID == 0 || t == nil || t.IsDead {
			return
		}
		if prob < 100 {
			if prob <= 0 || !e.rollActiveBuffProbabilityLocked(t, prob, cause, uint16(t.Position)) {
				return
			}
		}
		e.applyStateWithResistGateLocked(actor, t, sp.StateID, prob, dur, stateApplyOptions{
			ItemShowID:       sp.ItemShowID,
			Cause:            cause,
			Ordinal:          uint16(t.Position),
			Label:            cause,
			LegacyHostile:    true,
			QueueResistFloat: true,
		})
	}

	for _, t := range effTargets {
		if preActive {
			e.removeFighterBuffsLocked(t, "p2b_15006214_restore_strip", func(b *CombatBuff) bool {
				return isTrackedState(b.StateID)
			})
			if savedList, ok := savedMap[p2bPart01FighterKey(t)]; ok {
				for _, sb := range savedList {
					for _, b := range sb.entries {
						cl := p2bPart01CloneBuff(b)
						t.Buffs = append(t.Buffs, cl)
						e.logBuffEventLocked("restore", t, cl, "p2b_15006214")
					}
				}
			}
		}
		// I18n Lv1..6：不可强化(100%, 2T) → 85% 防御力下降(2T) → 其后若处于防御力下降则 20% 防御力大幅下降(2T)。
		if hasBan {
			applyDebuff(t, banSp, 100, 2, "part01:15006214:ban-inc")
		}
		if hasDef {
			applyDebuff(t, defSp, 85, 2, "part01:15006214:def-down")
		}
		if hasBig && p2bPart01HasDefDownState(t) {
			applyDebuff(t, bigSp, 20, 2, "part01:15006214:def-down-big")
		}
	}
}

func part01TargetDeflectedInRes(res *SkillExecutionResult, target *CombatFighter) bool {
	return targetDeflectedInResult(res, target)
}
