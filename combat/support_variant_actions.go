package combat

import (
	"sort"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/pb"
)

const supportRogueEquipDefTag = "support_rogue_equip:15700284"

// applySupportRogueEquipBonusesLocked applies permanent battle-wide rogue support
// equipment bonuses (22000204 / 15700284: +30% defense entry for all living player units)
// idempotently at support install and battle/wave start.
// User-authorized calibration on 2026-11-28: +300‰ BuffAttrDefVary installed via SkillAllDerived.
func (e *CombatEngine) applySupportRogueEquipBonusesLocked() {
	if e == nil {
		return
	}
	key := SkillAllDerivedKey{Owner: SkillFWActorRef{}, Tag: supportRogueEquipDefTag}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || len(f.SkillAllDerived) == 0 {
				continue
			}
			kept := make([]SkillAllDerivedAttr, 0, len(f.SkillAllDerived))
			for _, d := range f.SkillAllDerived {
				if d.Key != key {
					kept = append(kept, d)
				}
			}
			f.SkillAllDerived = kept
		}
	}
	if e.passivesDisabled || !e.supportEnabled {
		return
	}
	equipDefPct := int32(0)
	for _, u := range e.supportUnits {
		if u == nil {
			continue
		}
		if spec, ok := supportRogueSpecForOverview(u.OverviewID); ok && spec.EquipDefPct > equipDefPct {
			equipDefPct = spec.EquipDefPct
		} else if u.SupportID == 22000204 && equipDefPct < 30 {
			equipDefPct = 30
		}
	}
	if equipDefPct <= 0 {
		return
	}
	mods := []AttrModifier{{Enum: config.BuffAttrDefVary, Value: equipDefPct * 10}}
	for _, p := range e.supportRogueLivingAlliesLocked() {
		owned := append([]AttrModifier(nil), mods...)
		p.SkillAllDerived = append(p.SkillAllDerived, SkillAllDerivedAttr{Key: key, Mods: owned})
	}
}

func (e *CombatEngine) supportRogueLivingAlliesLocked() []*CombatFighter {
	out := make([]*CombatFighter, 0)
	for _, f := range e.teamForSideLocked(e.playerSide) {
		if f != nil && !f.IsDead && f.HP > 0 && f.Side == e.playerSide {
			out = append(out, f)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Position < out[j].Position })
	return out
}

// Actions follow the actual support attack, in its own stage. Existing main
// target hits and effect queues are retained; support never impersonates a fighter.
func (e *CombatEngine) applySupportRogueStrikeActionsLocked(u *SupportUnit, spec supportRogueVariantSpec, stage *pb.CombatStageDataBag) {
	previousInStage, previousPost := e.inStage, e.stagePostEffects
	e.inStage, e.stagePostEffects = true, nil
	defer func() {
		attachBuffEffects(stage, fStagePostBE, e.stagePostEffects)
		postbs, postKeys := e.buffStateBagsWithAppliancesLocked(true, e.stageStateAppliances)
		e.stageStateAppliances = postKeys
		attachBuffStates(stage, fStagePostBS, postbs)
		e.inStage, e.stagePostEffects = previousInStage, previousPost
	}()
	allies := e.supportRogueLivingAlliesLocked()
	if spec.StrikeAdvancePct > 0 && len(allies) > 0 {
		best := allies[0]
		for _, f := range allies[1:] {
			if f.EffectiveAtk() > best.EffectiveAtk() {
				best = f
			}
		}
		e.addProceedingLocked(best, float32(spec.StrikeAdvancePct)/100)
	}
	if spec.StrikeHealDefPct > 0 {
		for _, f := range allies {
			amount := int32(int64(f.EffectiveDef()) * int64(spec.StrikeHealDefPct) / 100)
			if amount <= 0 {
				continue
			}
			actual, _ := e.applyFighterHealLocked(nil, f, nil, amount, "support_variant_heal")
			if actual <= 0 {
				continue
			}
			stage.Targetlist = append(stage.Targetlist, &pb.TargetUnitDataBag{
				DmgType: proto.Int32(5), FinalValue: proto.Int32(actual), PosIndex: proto.Int32(f.Position), FinalHp: proto.Int32(f.HP),
				NumSide: proto.String(string(f.Side)), FinalShield: proto.Int32(f.Shield), MainTarget: proto.Bool(false),
				// #25（B6-T1 §3.3-3）：支援变体治疗条目的 OrigenIndex 归一为 PosIndex（见 support_ops.go 同款注释）。
				OrigenIndex: proto.Int32(f.Position),
			})
		}
	}
	if spec.OverviewID == 15700283 && spec.StrikeShieldDefPct == 100 && len(allies) > 0 {
		best := allies[0]
		for _, f := range allies[1:] {
			if int64(f.HP)*int64(best.EffectiveMaxHP()) < int64(best.HP)*int64(f.EffectiveMaxHP()) {
				best = f
			}
		}
		e.grantSupportRogueShieldLocked(best, best.EffectiveDef())
	}
	if spec.StrikeTaunt && len(allies) > 0 {
		best := allies[0]
		for _, f := range allies[1:] {
			if int64(f.HP)*int64(best.EffectiveMaxHP()) > int64(best.HP)*int64(f.EffectiveMaxHP()) {
				best = f
			}
		}
		if bs := BuffSpecFromConfig(50999058, 1); bs != nil {
			bs.Label = "support:raven:taunt"
			e.applyBuffLocked(best.Side, best.Position, bs)
		}
	}
	e.applySupportRogueEquipBonusesLocked()
}
