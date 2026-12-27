package combat

import (
	"fmt"
	"strings"

	"server/config"
	"server/skilltext"
)

const (
	// spStampPavlisEnemySkillCP records the last round Pavlis S2 enemy-skill energy recovery fired (3-round interval).
	spStampPavlisEnemySkillCP int32 = 15018502
	// spStampBeidouLethalIndom records the last round Beidou S3 RANK6 lethal indomitable survival fired (7-round interval).
	spStampBeidouLethalIndom int32 = 15019110
)

func spIsNioReturnS2(ovID int32) bool {
	return ovID == 15000408 || ovID == 15000409 || ovID == 15000410
}

func spIsPavlisS2(ovID int32) bool {
	return ovID == 15018502 || ovID == 15018506 || ovID == 15018509 || ovID == 15018510 ||
		ovID == 15018516 || ovID == 15018519 || ovID == 15018520
}

func spIsPavlisS3(ovID int32) bool {
	return ovID == 15018503 || ovID == 15018505 || ovID == 15018507 || ovID == 15018508
}

func spIsBeidouS2(ovID int32) bool {
	return ovID == 15019102 || ovID == 15019105 || ovID == 15019107 || ovID == 15019108 || ovID == 15019109
}

// spGroupAAdjustActiveBuffSpecs filters passive-only or rule-owned Desc2 items and aligns active clause durations.
func spGroupAAdjustActiveBuffSpecs(overviewID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 {
		return specs
	}
	switch {
	case overviewID == 15000407:
		return spApplyActiveClauseNumerics(overviewID, level, specs, map[int32]bool{50999001: true})
	case spIsNioReturnS2(overviewID):
		return spFilterSpecsByItemShow(specs, map[int32]bool{50999004: true})
	case spIsPavlisS2(overviewID):
		return spApplyActiveClauseNumerics(overviewID, level, specs, map[int32]bool{50999002: true, 50999804: true})
	case spIsPavlisS3(overviewID):
		return spFilterSpecsByItemShow(specs, map[int32]bool{50185320: true, 50185321: true, 50185322: true})
	case spIsBeidouS2(overviewID):
		return spFilterSpecsByItemShow(specs, map[int32]bool{50999001: true})
	case overviewID == 15019110:
		return spFilterSpecsByItemShow(specs, map[int32]bool{50999504: true})
	default:
		return specs
	}
}

func spFilterSpecsByItemShow(specs []ActiveBuffSpec, drop map[int32]bool) []ActiveBuffSpec {
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		if drop[sp.ItemShowID] {
			continue
		}
		out = append(out, sp)
	}
	return out
}

func spApplyActiveClauseNumerics(overviewID, level int32, specs []ActiveBuffSpec, targetItems map[int32]bool) []ActiveBuffSpec {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return specs
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return specs
	}
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		return specs
	}
	active, _, _ := strings.Cut(strings.ReplaceAll(desc, "\\n", "\n"), "\n")
	plain := skilltext.StripMarkup(active)
	names := make([]string, len(specs))
	var uniq []string
	seen := map[string]bool{}
	for i, sp := range specs {
		if !targetItems[sp.ItemShowID] {
			continue
		}
		if show, ok := mgr.GetItemShow(sp.ItemShowID); ok && show != nil {
			n := strings.TrimSpace(show.Name)
			names[i] = n
			if n != "" && !seen[n] {
				seen[n] = true
				uniq = append(uniq, n)
			}
		}
	}
	durMap := StatusNumericsDurationMap(active, uniq)
	for i := range specs {
		t := names[i]
		if t == "" {
			continue
		}
		if p, okp := StatusNumericsClauseProbability(plain, t); okp {
			specs[i].Probability = p
		}
		if d, okd := durMap[t]; okd {
			specs[i].Duration = d
		}
	}
	return specs
}

func spPavlisS2Slot(f *CombatFighter) (int32, *CombatSkill) {
	if f == nil {
		return 0, nil
	}
	for _, slot := range t114SortedSlots(f) {
		sk := f.Skills[slot]
		if sk != nil && sk.SkillLevel > 0 && spIsPavlisS2(sk.OverviewID) {
			return slot, sk
		}
	}
	return 0, nil
}

// spPavlisAfterSkillLocked triggers SP Pavlis S2 enemy-skill CP recovery and 100-CP auto-chase.
func (e *CombatEngine) spPavlisAfterSkillLocked(actor *CombatFighter, sk *CombatSkill, isExtraAction bool) {
	if e == nil || actor == nil || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead {
				continue
			}
			_, s2 := spPavlisS2Slot(holder)
			if s2 == nil || e.fighterHasPassiveLockLocked(holder) {
				continue
			}
			if isExtraAction && actor == holder && sk != nil && spIsPavlisS2(sk.OverviewID) {
				continue
			}
			if actor.Side != holder.Side && t114StampOK(holder, spStampPavlisEnemySkillCP, 3, e.Round) {
				if gain := e.spPavlisEnemySkillCPGainLocked(holder); gain > 0 {
					delta := e.t47AddEnergyLocked(holder, gain)
					if delta > 0 {
						e.queueBuffEffectLocked(buffEffectWire{
							Side:     string(holder.Side),
							Pos:      holder.Position,
							EffectID: b17SayaCPEffectID,
							Param2:   float32(holder.CP),
						})
					}
					t114StampSet(holder, spStampPavlisEnemySkillCP, e.Round)
				}
			}
			e.spPavlisCheckChaseLocked(holder)
		}
	}
}

// spPavlisEnemySkillCPGainLocked computes 15 + sum_{teammate != holder} min(15, 5 * debuffCount(teammate))
// when any living ally (including holder) currently has at least one debuff.
func (e *CombatEngine) spPavlisEnemySkillCPGainLocked(holder *CombatFighter) int32 {
	if e == nil || holder == nil || holder.IsDead {
		return 0
	}
	team := e.teamForSideLocked(holder.Side)
	anyDebuffed := false
	extraTotal := int32(0)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally.IsDead {
			continue
		}
		cnt := t35DebuffCount(ally)
		if cnt <= 0 {
			continue
		}
		anyDebuffed = true
		if ally != holder {
			extra := cnt * 5
			if extra > 15 {
				extra = 15
			}
			extraTotal += extra
		}
	}
	if !anyDebuffed {
		return 0
	}
	return 15 + extraTotal
}

// spPavlisCheckChaseLocked queues an energy-spending extra cast of 「内秀外曜」 when CP reaches 100.
func (e *CombatEngine) spPavlisCheckChaseLocked(holder *CombatFighter) {
	if e == nil || holder == nil || holder.IsDead || e.passivesDisabled {
		return
	}
	slot, s2 := spPavlisS2Slot(holder)
	if s2 == nil || slot == 0 || e.fighterHasPassiveLockLocked(holder) {
		return
	}
	reqCP := s2.Cost
	if reqCP <= 0 {
		reqCP = 100
	}
	if holder.CP < reqCP || fighterHasSkillLock(holder) {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{
		actor:            holder.ID,
		actorRef:         t35ActorRefForEngineLocked(e, holder),
		actorRefRequired: true,
		slot:             slot,
		targetPos:        holder.Position,
		key:              fmt.Sprintf("sp:pavlis:s2chase:%s:%d:%d", actorKey(holder), e.Round, e.roundStartTurnID),
		stageparam:       4,
		spendEnergy:      true,
	})
}

// spBeidouLethalIndomLocked resolves SP Beidou S3 RANK6 (15019110) fatal-damage survival:
// restore 1 HP, grant 〈不屈〉 for 1 turn, reset 「都牟刈之刃」 CD, 7-round cooldown.
func (e *CombatEngine) spBeidouLethalIndomLocked(f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || f.HP > 0 || !f.IsDead || e.fighterHasPassiveLockLocked(f) {
		return false
	}
	sk := t12SkillByOverview(f, 15019110)
	if sk == nil || sk.SkillLevel <= 0 {
		return false
	}
	if _, ok := e.buffStateInfluenceLocked(f, IsImmortalInfluence); ok {
		return false
	}
	if !t114StampOK(f, spStampBeidouLethalIndom, 7, e.Round) {
		return false
	}
	f.HP = 1
	f.IsDead = false
	spec := BuffSpecFromConfig(t114ImmortalStateID, 1)
	if spec != nil {
		spec.Label = "sp:beidou:15019110:buqu"
		spec.SourceSide = f.Side
		spec.SourcePos = f.Position
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
	sk.CurrentCD = 0
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
		e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
	}
	t114StampSet(f, spStampBeidouLethalIndom, e.Round)
	return true
}
