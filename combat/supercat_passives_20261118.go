package combat

import (
	"math"
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
)

// supercat_passives_20261118.go implements the remaining 56 verified SuperCatBall
// combat passives (plus unified helpers covering all 64 entries in
// SupercatballlistData_Xls 51300001..51300064).
//
// Truth source: client_dump/configs_lua/I18nData_Xls_3.lua + _4.lua and
// SupercatballlistData_Xls.json (51300046, 51300047, 51300053 implement their own
// independent passives per I18nData_Xls_3.lua:29412-29429 and I18nData_Xls_4.lua:210-216;
// official I18nData_Xls_3.lua lv6Desc_51300042 = 73% / 90% / 6判定).

const (
	scStateAtkUp       int32 = 50000001  // 攻击力上升 50% (50999001)
	scStateDefUp       int32 = 50000005  // 防御力上升 60% (50999002)
	scStateSpdUp       int32 = 50000013  // 速度上升 30% (50999009)
	scStateDefDown     int32 = 50000033  // 防御力下降 70% (50999202)
	scStateSpdDown     int32 = 50000049  // 速度下降 30% (50999209)
	scStateHoT         int32 = 50000104  // 持续恢复 (50999804)
	scStateDowntime    int32 = 50000221  // 宕机 (50999601, bsInfluence=5101)
	scStateBanHeal     int32 = 50000291  // 不可恢复 (50999606)
	scStateElectric    int32 = 50000331  // 电击 (50999802)
	scStateBurn        int32 = 50000351  // 烧伤 (50999803)
	scStateImmune      int32 = 50000371  // 免疫 (50999503)
	scStateDmgRed      int32 = 50000401  // 伤害减轻 (50999511, bsInfluence=20001)
	scStateShield      int32 = 50001320  // 防护罩 (50999701)
	scStateStealth     int32 = 50033250  // 隐匿 (50999505, bsInfluence=5005)
	scStatePierceMod   int32 = 50113311  // 贯穿模块 (50999509, bsInfluence=20001)
	scStateEmergency53 int32 = 250605310 // 应急装置 (50999502, bsInfluence=5002, bsType=0 不可解除)
)

// superCatRoller 复用战斗统一概率源（测试可通过 SetProbabilityRollForTest 拦截）。
func superCatRollPermille(permille int32) bool {
	if permille <= 0 {
		return false
	}
	if permille >= 1000 {
		return true
	}
	if isProbabilityRollerCustom() {
		pct := (permille + 5) / 10
		if pct <= 0 {
			pct = 1
		}
		return probabilityRoller(pct)
	}
	return skillFWCompatInt32n(1000) < permille
}

func superCatLvIdx(lv int32) int {
	if lv <= 1 {
		return 0
	}
	if lv >= 7 {
		return 6
	}
	return int(lv - 1)
}

func superCatCanonicalID(id int32) int32 {
	return id
}

// markUnitRevivedLocked marks that a fighter has returned to battle via revival/first-aid (51300053).
// Indomitable/guts 1-HP survival (5004) must NOT call this.
func markUnitRevivedLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	f.SuperCatRevived = true
}

func (e *CombatEngine) superCatRollPermyriadLocked(target *CombatFighter, bps int32, cause string, ordinal uint16) bool {
	if bps <= 0 {
		return false
	}
	if bps >= 10000 {
		return true
	}
	if isProbabilityRollerCustom() {
		pct := (bps + 50) / 100
		if pct <= 0 {
			pct = 1
		}
		return probabilityRoller(pct)
	}
	return e.SkillFWLiveLocked().rollBasisPointsLocked(target, bps, SkillFWRollAxisTrigger, cause, cause, ordinal)
}

// superCatRoundKey 保留给 oath_affix.go 使用的 e.Round+1 口径，避免改变誓约词条每回合计数语义。
func superCatRoundKey(e *CombatEngine) int32 {
	if e == nil {
		return 1
	}
	return e.Round + 1
}

// superCatCycleRoundKey 用于超级猫球「每 1 回合最多触发 N 次」判定，对齐全场整巡回合。
func superCatCycleRoundKey(e *CombatEngine) int32 {
	if e == nil {
		return 1
	}
	return e.currentCycleRoundLocked()
}

func (e *CombatEngine) superCatOncePerRoundOK(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	rk := superCatCycleRoundKey(e)
	if f.SuperCatLastTriggerRound == rk {
		return false
	}
	f.SuperCatLastTriggerRound = rk
	return true
}

func (e *CombatEngine) superCatCountTriggerOK(f *CombatFighter, maxPerRound int32) bool {
	if f == nil || maxPerRound <= 0 {
		return false
	}
	rk := superCatCycleRoundKey(e)
	if f.SuperCatRoundTriggerRound != rk {
		f.SuperCatRoundTriggerRound = rk
		f.SuperCatRoundTriggerCount = 0
	}
	if f.SuperCatRoundTriggerCount >= maxPerRound {
		return false
	}
	f.SuperCatRoundTriggerCount++
	return true
}

func superCatHasDebuff(f *CombatFighter) bool {
	return fighterHasActiveDebuff(f)
}

func superCatCountDebuffs(f *CombatFighter) int {
	return fighterActiveDebuffCount(f)
}

func superCatFighterHasInfluence(f *CombatFighter, inf int32) bool {
	if f == nil || len(f.Buffs) == 0 {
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
		if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.influence == inf {
			return true
		}
	}
	return false
}

func (e *CombatEngine) superCatApplyBuff(source, target *CombatFighter, stateID, dur int32, label string) bool {
	if e == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return false
	}
	spec.Label = label
	if source != nil {
		spec.SourceSide = source.Side
		spec.SourcePos = source.Position
	}
	return e.applyBuffLocked(target.Side, target.Position, spec)
}

func (e *CombatEngine) superCatApplyShield(source, target *CombatFighter, ratio float64, dur int32, label string) bool {
	if e == nil || source == nil || target == nil || target.IsDead || source.EffectiveMaxHP() <= 0 || ratio <= 0 {
		return false
	}
	val := int32(float64(source.EffectiveMaxHP()) * ratio)
	if val <= 0 {
		return false
	}
	spec := ShieldBuffSpec(scStateShield, dur, val, label)
	spec.SourceSide = source.Side
	spec.SourcePos = source.Position
	return e.applyBuffLocked(target.Side, target.Position, spec)
}

func (e *CombatEngine) superCatApplyDebuff(caster, target *CombatFighter, stateID, dur int32, label string) bool {
	if e == nil || caster == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	return e.applyStateWithResistGateLocked(caster, target, stateID, 100, dur, stateApplyOptions{
		Cause:              label + ":resist",
		Label:              label,
		LegacyHostile:      true,
		QueueResistFloat:   true,
		IncludeAtkSnapshot: true,
	})
}

func (e *CombatEngine) superCatLivingAllies(actor *CombatFighter) []*CombatFighter {
	return e.livingAlliesOrderedLocked(actor, false)
}

func (e *CombatEngine) superCatLowestHPRatioAlly(actor *CombatFighter, excludeSelf bool) *CombatFighter {
	var best *CombatFighter
	bestRatio := 2.0
	for _, ally := range e.superCatLivingAllies(actor) {
		if excludeSelf && ally == actor {
			continue
		}
		mhp := ally.EffectiveMaxHP()
		if mhp <= 0 {
			continue
		}
		r := float64(ally.HP) / float64(mhp)
		if best == nil || r < bestRatio {
			best = ally
			bestRatio = r
		}
	}
	return best
}

func (e *CombatEngine) superCatHighestAtkAlly(actor *CombatFighter, excludeSelf bool) *CombatFighter {
	var best *CombatFighter
	var bestAtk int32 = -1
	for _, ally := range e.superCatLivingAllies(actor) {
		if excludeSelf && ally == actor {
			continue
		}
		a := ally.EffectiveAtk()
		if best == nil || a > bestAtk {
			best = ally
			bestAtk = a
		}
	}
	return best
}

func (e *CombatEngine) superCatHealTargetLocked(caster, target *CombatFighter, rawHeal int32, res *SkillExecutionResult) int32 {
	return skillFullHealFighterLocked(e, caster, target, rawHeal, res)
}

func (e *CombatEngine) superCatPushFighterLocked(actor, target *CombatFighter, amount float32, isExtraAction bool) {
	if e == nil || target == nil || target.IsDead || amount == 0 {
		return
	}
	if target == actor && amount > 0 {
		permille := int64(math.Round(float64(amount) * 1000.0))
		if permille != 0 {
			addPostActionSelfGaugeLocked(e, actor, permille, isExtraAction)
		}
		return
	}
	e.addProceedingLocked(target, amount)
}

func (e *CombatEngine) superCatSyncReducedCDLocked(f *CombatFighter, reducedSkills []*CombatSkill, res *SkillExecutionResult) {
	if e == nil || f == nil || len(reducedSkills) == 0 {
		return
	}
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	if res == nil {
		res = e.currentCastResultLocked()
	}
	if res == nil {
		return
	}
	for _, sk := range reducedSkills {
		entry := buildCdlistEntry(f, sk, e.Players, e.Enemies)
		if entry == nil {
			continue
		}
		updated := false
		for _, existing := range res.CooldownUpdates {
			if existing != nil && existing.GetSide() == entry.GetSide() &&
				existing.GetPos() == entry.GetPos() && existing.GetSkillovid() == entry.GetSkillovid() {
				existing.Cd = proto.Int32(entry.GetCd())
				updated = true
				break
			}
		}
		if !updated {
			res.CooldownUpdates = append(res.CooldownUpdates, entry)
		}
	}
}

func (e *CombatEngine) superCatReduceAllSkillCDsLocked(f *CombatFighter, delta int32, res *SkillExecutionResult) {
	if f == nil || f.IsDead || delta <= 0 {
		return
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	var reduced []*CombatSkill
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil || sk.IsPassive || sk.CurrentCD <= 0 {
			continue
		}
		sk.CurrentCD -= delta
		if sk.CurrentCD < 0 {
			sk.CurrentCD = 0
		}
		reduced = append(reduced, sk)
	}
	e.superCatSyncReducedCDLocked(f, reduced, res)
}

func (e *CombatEngine) superCatReduceSlotCDLocked(f *CombatFighter, slot, delta int32, res *SkillExecutionResult) {
	if f == nil || f.IsDead || delta <= 0 {
		return
	}
	if sk := f.Skills[slot]; sk != nil && !sk.IsPassive && sk.CurrentCD > 0 {
		sk.CurrentCD -= delta
		if sk.CurrentCD < 0 {
			sk.CurrentCD = 0
		}
		e.superCatSyncReducedCDLocked(f, []*CombatSkill{sk}, res)
	}
}

// ---------------------------------------------------------------------------
// 1. Stat / Attribute Bonuses
// ---------------------------------------------------------------------------

var (
	sc51300008Append   = [7]int32{50, 58, 67, 75, 83, 92, 100}
	sc51300012AtkVary  = [7]int32{90, 105, 120, 135, 150, 165, 180}
	sc51300012SpdVary  = [7]int32{60, 70, 80, 90, 100, 110, 120}
	sc51300017HitRate  = [7]int32{125, 146, 167, 188, 208, 229, 250}
	sc51300017Acc      = [7]int32{250, 292, 333, 375, 417, 458, 500}
	sc51300026CritRes  = [7]int32{1000, 1160, 1330, 1500, 1660, 1830, 2000}
	sc51300026CritMit  = [7]int32{300, 350, 400, 450, 500, 550, 600}
	sc51300029Acc      = [7]int32{125, 146, 167, 188, 208, 229, 250}
	sc51300031AtkVary  = [7]int32{100, 116, 133, 150, 166, 183, 200}
	sc51300033Evasion  = [7]int32{140, 150, 160, 170, 180, 190, 200}
	sc51300041StepAtk  = [7]int32{20, 23, 26, 30, 33, 36, 40}
	sc51300058Counter  = [7]int32{1500, 1750, 2000, 2250, 2500, 2750, 3000}
	sc51300043GaugeRes = [7]float64{0.20, 0.216, 0.232, 0.248, 0.264, 0.28, 0.30}
)

func superCatAtkVaryPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	var add int32
	switch superCatCanonicalID(f.SuperCatBallID) {
	case 51300012:
		if st := f.SuperCatReduceStacks; st > 0 {
			if st > 3 {
				st = 3
			}
			add += sc51300012AtkVary[superCatLvIdx(f.SuperCatSkillLv)] * st
		}
	case 51300031:
		add += sc51300031AtkVary[superCatLvIdx(f.SuperCatSkillLv)]
		add += f.SuperCatTempAtkPermille
	case 51300041:
		if st := f.SuperCatReduceStacks; st > 0 {
			if st > 3 {
				st = 3
			}
			// 基础每次受击+5%，低血额外+2%~4%（80%一次、50%一次）
			idx := superCatLvIdx(f.SuperCatSkillLv)
			add += 50 * st
			if effMax := f.EffectiveMaxHP(); effMax > 0 && f.HP < effMax {
				hpRatio := float64(f.HP) / float64(effMax)
				if hpRatio < 0.80 {
					add += sc51300041StepAtk[idx]
				}
				if hpRatio < 0.50 {
					add += sc51300041StepAtk[idx]
				}
			}
		}
	}
	return add
}

func superCatDefVaryPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300035 {
		return 120
	}
	return 0
}

func superCatSpdVaryPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300012 && f.SuperCatReduceStacks > 0 {
		st := f.SuperCatReduceStacks
		if st > 3 {
			st = 3
		}
		return sc51300012SpdVary[superCatLvIdx(f.SuperCatSkillLv)] * st
	}
	return 0
}

func superCatCritPermyriad(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300013 {
		return 1200 // +12%
	}
	return 0
}

func superCatCritResPermyriad(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300026 {
		return sc51300026CritRes[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatCritMitPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300026 {
		return sc51300026CritMit[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatAccPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	switch superCatCanonicalID(f.SuperCatBallID) {
	case 51300017:
		return sc51300017Acc[superCatLvIdx(f.SuperCatSkillLv)]
	case 51300029:
		return sc51300029Acc[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatHitRatePermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300017 {
		return sc51300017HitRate[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatEvasionPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300033 {
		return sc51300033Evasion[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatAppendPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300008 {
		return sc51300008Append[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatCounterPermyriad(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	if superCatCanonicalID(f.SuperCatBallID) == 51300058 {
		return sc51300058Counter[superCatLvIdx(f.SuperCatSkillLv)]
	}
	return 0
}

func superCatIgnoresElementCounter(actor, target *CombatFighter) bool {
	if actor != nil && superCatCanonicalID(actor.SuperCatBallID) == 51300064 {
		return true
	}
	if target != nil && superCatCanonicalID(target.SuperCatBallID) == 51300064 {
		return true
	}
	return false
}

func fighterAttackHitRateBuffPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	// Phase1A P1-1：统一通过 BuffAttrHitRate 读取所有「命中率」Buff（含 50999014/114/214/314 与梅尔 50003220 等，
	// floor=-10000 保留命中率下降负值），仅对描述未解析出 BuffAttrHitRate 的 bsInfluence=14/114 状态回退标准 ±500/±750。
	add := effectiveFlatAttrFighter(0, f, config.BuffAttrHitRate, -10000)
	if len(f.Buffs) == 0 {
		return add
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return add
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok || (meta.influence != 14 && meta.influence != 114) {
			continue
		}
		hasExplicit := false
		for _, m := range b.Mods {
			if m.Enum == config.BuffAttrHitRate && m.Value != 0 {
				hasExplicit = true
				break
			}
		}
		if hasExplicit {
			continue
		}
		switch meta.influence {
		case 14:
			if meta.itemShow == 50999114 || meta.itemShow == 50999164 {
				add += 750
			} else {
				add += 500
			}
		case 114:
			if meta.itemShow == 50999314 || meta.itemShow == 50999364 {
				add -= 750
			} else {
				add -= 500
			}
		}
	}
	return add
}

// fighterCounterRateBuffPermyriad 读取〈反击率上升〉等反击率状态加成（万分比，10000=100%）。
func fighterCounterRateBuffPermyriad(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	add := effectiveFlatAttrFighter(0, f, config.BuffAttrCounter, -10000)
	if len(f.Buffs) == 0 {
		return add
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return add
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok {
			continue
		}
		hasExplicit := false
		for _, m := range b.Mods {
			if m.Enum == config.BuffAttrCounter && m.Value != 0 {
				hasExplicit = true
				break
			}
		}
		if hasExplicit {
			continue
		}
		switch meta.influence {
		case 13:
			if b.Duration > 0 {
				add += 10000 // Itemshow 50999013/50999063「反击率上升100%」
			}
		case 1013:
			// 常驻被动反击率状态（Duration==0 允许）：迅雷 50425210 (+15%) / 50425430 (+25%)
			switch b.StateID {
			case 50425210:
				add += 1500
			case 50425430:
				add += 2500
			}
		}
	}
	return add
}

func activeBuffSkillInjectedMods(sk *CombatSkill, sp ActiveBuffSpec) []AttrModifier {
	if sk == nil || sk.OverviewID != 15011902 {
		return nil
	}
	lv := sk.SkillLevel
	if lv < 1 {
		lv = 1
	}
	if lv > 5 {
		lv = 5
	}
	// 15011902 (黄衣魔法少女2技能):
	// 使全体敌方目标受治疗量下降 15/15/20/20/30%，使全体己方目标受治疗量上升 10/15/15/20/20%。
	switch sp.ItemShowID {
	case 50999206:
		dn := []int32{-150, -150, -200, -200, -300}[lv-1]
		return []AttrModifier{{Enum: config.BuffAttrHealReceived, Value: dn}}
	case 50999006:
		up := []int32{100, 150, 150, 200, 200}[lv-1]
		return []AttrModifier{{Enum: config.BuffAttrHealReceived, Value: up}}
	}
	return nil
}

// superCatGaugeResistMultiplier 51300043：自身受到行动条减少量降低 20%~30%。
func superCatGaugeResistMultiplier(f *CombatFighter) float64 {
	if f == nil || superCatCanonicalID(f.SuperCatBallID) != 51300043 {
		return 1.0
	}
	return 1.0 - sc51300043GaugeRes[superCatLvIdx(f.SuperCatSkillLv)]
}

// ---------------------------------------------------------------------------
// 2. Battle Start / Turn Start / Turn End
// ---------------------------------------------------------------------------

var (
	sc51300010Prob      = [7]int32{500, 583, 667, 750, 833, 917, 1000}
	sc51300021Heal      = [7]float64{0.04, 0.046, 0.053, 0.06, 0.066, 0.073, 0.08}
	sc51300022Prob      = [7]int32{240, 280, 320, 360, 400, 440, 480}
	sc51300039Shield    = [7]float64{0.08, 0.093, 0.106, 0.12, 0.133, 0.146, 0.16}
	sc51300039DefProb   = [7]int32{150, 170, 200, 220, 250, 270, 300}
	sc51300045Heal      = [7]float64{0.05, 0.058, 0.066, 0.074, 0.082, 0.09, 0.10}
	sc51300053AtkProb   = [7]int32{500, 580, 660, 740, 820, 900, 1000}
	sc51300056StartProb = [7]int32{500, 580, 660, 740, 820, 900, 1000}
	sc51300056TurnProb  = [7]int32{300, 350, 400, 450, 500, 550, 600}
	sc51300057StartProb = [7]int32{500, 580, 660, 740, 820, 900, 1000}
	sc51300057TurnProb  = [7]int32{300, 350, 400, 450, 500, 550, 600}
	sc51300064TurnProb  = [7]int32{350, 400, 460, 510, 570, 620, 700}
)

func (e *CombatEngine) superCatResetFighterState(f *CombatFighter) {
	if f == nil {
		return
	}
	f.SuperCatAccApplied = false
	f.SuperCatReduceStacks = 0
	f.SuperCatCD = 0
	f.SuperCatLastTriggerRound = 0
	f.SuperCatRoundTriggerCount = 0
	f.SuperCatRoundTriggerRound = 0
	f.SuperCatNextAtkAmp = 0
	f.SuperCatTempAtkPermille = 0
	f.SuperCatTempAtkExpiresLeft = 0
	f.SuperCatBurnDetonateMark = false
	f.SuperCatBurnDetonateProb = 0
	if e == nil || e.Wave <= 1 {
		f.SuperCatRevived = false
	}
}

func (e *CombatEngine) superCatBattleStartUnitLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || f.SuperCatBallID == 0 {
		return
	}
	idx := superCatLvIdx(f.SuperCatSkillLv)
	switch superCatCanonicalID(f.SuperCatBallID) {
	case 51300025:
		// 51300025: 战斗开始时，为全体己方目标提升 8% 防御力（同队唯一生效）
		team := e.teamForSideLocked(f.Side)
		already := false
		for _, pos := range combatPositions() {
			if ally := team[pos]; ally != nil {
				for _, b := range ally.Buffs {
					if b != nil && b.Label == "supercat:51300025:def" {
						already = true
						break
					}
				}
			}
		}
		if !already {
			for _, ally := range e.superCatLivingAllies(f) {
				spec := &BuffSpec{
					StateID:  0,
					Duration: 0, // 永久被动光环（无图标纯属性，不与 50000005 冲突且不可驱散）
					Mods:     []AttrModifier{{Enum: config.BuffAttrDefVary, Value: 80}},
					Label:    "supercat:51300025:def",
				}
				e.applyBuffLocked(ally.Side, ally.Position, spec)
			}
		}
	case 51300053:
		e.superCatApplyBuff(f, f, scStateEmergency53, 3, "supercat:51300053:emergency")
	case 51300056:
		if e.superCatRollPermilleLocked(f, sc51300056StartProb[idx], "supercat:51300056:immune", 0) {
			e.superCatApplyBuff(f, f, scStateImmune, 1, "supercat:51300056:immune")
		}
	case 51300057:
		if e.superCatRollPermilleLocked(f, sc51300057StartProb[idx], "supercat:51300057:stealth", 0) {
			e.superCatApplyBuff(f, f, scStateStealth, 1, "supercat:51300057:stealth")
		}
	}
}

func (e *CombatEngine) superCatOnTurnStartLocked(actor *CombatFighter) {
	if e == nil {
		return
	}
	// 51300053 猫球·梅瑞狄斯：回归战场后，在任意目标回合开始时有 50%~100% 概率赋予自身<攻击力上升>1回合
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			u := m[pos]
			if u == nil || u.IsDead || superCatCanonicalID(u.SuperCatBallID) != 51300053 || !u.SuperCatRevived {
				continue
			}
			prob := sc51300053AtkProb[superCatLvIdx(u.SuperCatSkillLv)]
			if e.superCatRollPermilleLocked(u, prob, "supercat:51300053:atkup", 0) {
				e.superCatApplyBuff(u, u, scStateAtkUp, 1, "supercat:51300053:atkup")
			}
		}
	}
	if actor == nil || actor.IsDead || actor.SuperCatBallID == 0 {
		return
	}
	idx := superCatLvIdx(actor.SuperCatSkillLv)
	switch superCatCanonicalID(actor.SuperCatBallID) {
	case 51300010:
		if e.superCatRollPermilleLocked(actor, sc51300010Prob[idx], "supercat:51300010:cleanse", 0) {
			var best *CombatFighter
			bestCnt := 0
			for _, ally := range e.superCatLivingAllies(actor) {
				if cnt := superCatCountDebuffs(ally); cnt > bestCnt {
					bestCnt = cnt
					best = ally
				}
			}
			if best != nil && bestCnt > 0 {
				e.removeFighterBuffsByTypeLocked(best, 2, 1)
			}
		}
	case 51300021:
		mhp := actor.EffectiveMaxHP()
		if mhp > 0 {
			lostPct := 0.0
			if actor.HP < mhp {
				lostPct = float64(mhp-actor.HP) / float64(mhp) * 100.0
			}
			bonus := lostPct * 0.005
			if bonus > 0.50 {
				bonus = 0.50
			}
			rawHeal := int32(float64(mhp) * sc51300021Heal[idx] * (1.0 + bonus))
			if rawHeal > 0 {
				e.superCatHealTargetLocked(actor, actor, rawHeal, nil)
			}
		}
	case 51300056:
		if !superCatHasDebuff(actor) {
			p := sc51300056TurnProb[idx]
			if e.superCatRollPermilleLocked(actor, p, "supercat:51300056:pierce", 0) {
				e.superCatApplyBuff(actor, actor, scStatePierceMod, 1, "supercat:51300056:pierce")
			}
			if e.superCatRollPermilleLocked(actor, p, "supercat:51300056:atkup", 1) {
				e.superCatApplyBuff(actor, actor, scStateAtkUp, 1, "supercat:51300056:atkup")
			}
		}
	case 51300064:
		if e.superCatRollPermilleLocked(actor, sc51300064TurnProb[idx], "supercat:51300064:atkup", 0) {
			e.superCatApplyBuff(actor, actor, scStateAtkUp, 1, "supercat:51300064:atkup")
		}
	}
}

func (e *CombatEngine) superCatOnTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	// 51300031 临时攻击力过期递减
	if actor.SuperCatTempAtkExpiresLeft > 0 {
		actor.SuperCatTempAtkExpiresLeft--
		if actor.SuperCatTempAtkExpiresLeft <= 0 {
			actor.SuperCatTempAtkPermille = 0
		}
	}
	// 51300042 回合结束引爆〈烧伤〉并扩散
	allFighters := []*CombatFighter{}
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			if u := m[pos]; u != nil && !u.IsDead {
				allFighters = append(allFighters, u)
			}
		}
	}
	for _, u := range allFighters {
		if u.SuperCatBurnDetonateMark {
			u.SuperCatBurnDetonateMark = false
			prob := u.SuperCatBurnDetonateProb
			cSide, cPos := u.SuperCatBurnDetonateCaster, u.SuperCatBurnDetonatePos
			u.SuperCatBurnDetonateProb = 0
			caster := e.teamForSideLocked(cSide)[cPos]
			// This detonation runs between skills, so there is no 6018
			// TargetHit to carry its HP change. Publish it once in 6016.
			beforeHP, beforeShield, life := u.HP, u.Shield, u.Life
			dealt := skillFullDetonateDOTLocked(e, caster, u, func(stateID int32) bool {
				mgr := config.GetConfigManager()
				if mgr == nil {
					return stateID == scStateBurn
				}
				if meta, ok := cachedBuffStateMeta(mgr, stateID); ok {
					return meta.influence == 10003
				}
				return stateID == scStateBurn
			}, -1, 1.0, nil)
			if dealt > 0 {
				hp, shield, loss := postFatalHit(u, beforeHP, life)
				if loss > 0 {
					e.queueBuffEffectLocked(buffEffectWire{
						Side: string(u.Side), Pos: u.Position, EffectID: automaticDOTEffectClean,
						Param1: float32(loss), Param2: float32(hp), Param3: float32(shield),
					})
				} else if shield != beforeShield {
					e.queueBuffEffectLocked(buffEffectWire{
						Side: string(u.Side), Pos: u.Position, EffectID: PseudoBuffEffectShield, Param1: float32(shield),
					})
				}
				e.recordBoundaryDeathLocked(u)
			}
			if caster != nil && !caster.IsDead && e.superCatRollPermilleLocked(u, prob, "supercat:51300042:spread:prob", 0) {
				team := e.teamForSideLocked(u.Side)
				var others []*CombatFighter
				for _, pos := range combatPositions() {
					if other := team[pos]; other != nil && !other.IsDead && other != u {
						others = append(others, other)
					}
				}
				if len(others) > 0 {
					picked := others[e.rollUniformIndexLocked(u, int32(len(others)), SkillFWRollAxisTargetSelection, "supercat:51300042:spread:pick", "supercat:51300042:spread", 0)]
					e.superCatApplyDebuff(caster, picked, scStateBurn, 1, "supercat:51300042:spread")
				}
			}
		}
	}

	// 自身回合结束效果（51300039, 51300045, 51300057）
	if t35IsAlive(actor) && actor.SuperCatBallID != 0 {
		idx := superCatLvIdx(actor.SuperCatSkillLv)
		switch superCatCanonicalID(actor.SuperCatBallID) {
		case 51300039:
			if lowest := e.superCatLowestHPRatioAlly(actor, true); lowest != nil {
				e.superCatApplyShield(actor, lowest, sc51300039Shield[idx], 1, "supercat:51300039:shield")
			}
			if e.superCatRollPermilleLocked(actor, sc51300039DefProb[idx], "supercat:51300039:defup", 0) {
				e.superCatApplyBuff(actor, actor, scStateDefUp, 1, "supercat:51300039:defup")
			}
		case 51300045:
			if lowest := e.superCatLowestHPRatioAlly(actor, false); lowest != nil && lowest.EffectiveMaxHP() > 0 {
				rawHeal := int32(float64(lowest.EffectiveMaxHP()) * sc51300045Heal[idx])
				e.superCatHealTargetLocked(actor, lowest, rawHeal, nil)
			}
			allies := e.superCatLivingAllies(actor)
			if len(allies) > 0 {
				picked := allies[e.rollUniformIndexLocked(actor, int32(len(allies)), SkillFWRollAxisTargetSelection, "supercat:51300045:pick", "supercat:51300045", 0)]
				pool := []int32{scStateShield, scStateDefUp, scStateImmune, scStateHoT}
				chosen := pool[e.rollUniformIndexLocked(picked, int32(len(pool)), SkillFWRollAxisTrigger, "supercat:51300045:randbuff", "supercat:51300045", 1)]
				if chosen == scStateShield {
					e.superCatApplyShield(actor, picked, 0.10, 1, "supercat:51300045:shield")
				} else {
					e.superCatApplyBuff(actor, picked, chosen, 1, "supercat:51300045:randbuff")
				}
			}
		case 51300057:
			p := sc51300057TurnProb[idx]
			if e.superCatRollPermilleLocked(actor, p, "supercat:51300057:spdup", 0) {
				e.superCatApplyBuff(actor, actor, scStateSpdUp, 1, "supercat:51300057:spdup")
			}
			if e.superCatRollPermilleLocked(actor, p, "supercat:51300057:stealth", 1) {
				e.superCatApplyBuff(actor, actor, scStateStealth, 1, "supercat:51300057:stealth")
			}
		}
	}

	// 51300022: 敌方目标回合结束时，有 24%~48% 概率推进自身行动条 12%，每 1 回合可触发 1 次
	foeTeam := e.Enemies
	if actor.Side == SideEnemy {
		foeTeam = e.Players
	}
	for _, pos := range combatPositions() {
		u := foeTeam[pos]
		if u == nil || u.IsDead || superCatCanonicalID(u.SuperCatBallID) != 51300022 {
			continue
		}
		if e.superCatOncePerRoundOK(u) && e.superCatRollPermilleLocked(u, sc51300022Prob[superCatLvIdx(u.SuperCatSkillLv)], "supercat:51300022:push", 0) {
			e.addProceedingLocked(u, 0.12)
		}
	}
}

// ---------------------------------------------------------------------------
// 3. Damage Calculation Hooks (Offense & Defense)
// ---------------------------------------------------------------------------

var (
	sc51300009Amp      = [7]float64{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}
	sc51300011Amp      = [7]float64{0.18, 0.21, 0.24, 0.27, 0.30, 0.33, 0.36}
	sc51300013NextAmp  = [7]float64{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}
	sc51300020BaseDR   = [7]float64{0.15, 0.175, 0.20, 0.225, 0.25, 0.275, 0.30}
	sc51300020StepDR   = [7]float64{0.015, 0.0175, 0.02, 0.0225, 0.025, 0.0275, 0.03}
	sc51300020MinDR    = [7]float64{0.075, 0.0875, 0.10, 0.1125, 0.125, 0.1375, 0.15}
	sc51300025Share    = [7]float64{0.08, 0.093, 0.106, 0.12, 0.133, 0.146, 0.16}
	sc51300027Single   = [7]float64{0.08, 0.09, 0.10, 0.12, 0.13, 0.14, 0.16}
	sc51300027Pierce   = [7]float64{0.15, 0.17, 0.20, 0.22, 0.25, 0.27, 0.30}
	sc51300028BonusAtk = [7]float64{0.30, 0.35, 0.40, 0.45, 0.50, 0.55, 0.60}
	sc51300032Amp      = [7]float64{0.06, 0.07, 0.08, 0.09, 0.10, 0.11, 0.12}
	sc51300034CritDR   = [7]float64{0.08, 0.093, 0.106, 0.12, 0.133, 0.146, 0.16}
	sc51300034NextAmp  = [7]float64{0.20, 0.23, 0.26, 0.30, 0.33, 0.36, 0.40}
	sc51300036Share    = [7]float64{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}
	sc51300036PierceDR = [7]float64{0.10, 0.116, 0.133, 0.15, 0.166, 0.183, 0.20}
	sc51300046DmgAmp   = [7]float64{0.04, 0.046, 0.053, 0.059, 0.066, 0.072, 0.08}
	sc51300049HpBonus  = [7]float64{0.05, 0.058, 0.066, 0.074, 0.082, 0.09, 0.10}
	sc51300050Share    = [7]float64{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}
	sc51300058AtkMul   = [7]float64{0.03, 0.035, 0.04, 0.045, 0.05, 0.055, 0.06}
)

func superCatPreAttackDefPierce(actor, target *CombatFighter, isGroup bool) float64 {
	if actor == nil || target == nil || isGroup {
		return 0
	}
	if superCatCanonicalID(actor.SuperCatBallID) == 51300027 && (target.Shield > 0 || superCatFighterHasInfluence(target, 5099)) {
		return sc51300027Pierce[superCatLvIdx(actor.SuperCatSkillLv)]
	}
	return 0
}

func (e *CombatEngine) superCatApplyOffenseBonus(actor, target *CombatFighter, sk *CombatSkill, dmg int32, isGroup bool) int32 {
	if actor == nil || target == nil || dmg <= 0 {
		return dmg
	}
	idx := superCatLvIdx(actor.SuperCatSkillLv)
	cid := superCatCanonicalID(actor.SuperCatBallID)

	// 51300001 / 51300002 保留原逻辑（兼容现有单测）
	if cid == 51300001 {
		if effMax := target.EffectiveMaxHP(); effMax > 0 {
			bonusRate := config.GetSuperCatManager().Get51300001Rate(actor.SuperCatSkillLv)
			dmg = addHitBonus(dmg, boundedCombatInt32(float64(effMax)*bonusRate))
		}
	}
	if cid == 51300002 {
		if effMax := target.EffectiveMaxHP(); effMax > 0 && float64(target.HP)/float64(effMax) > 0.5 {
			bonusRate := config.GetSuperCatManager().Get51300002Rate(actor.SuperCatSkillLv)
			dmg = boundedCombatInt32(float64(dmg) * (1.0 + bonusRate))
		}
	}

	// 新增进攻增伤词条
	switch cid {
	case 51300008:
		if e != nil && e.CurrentActor != actor {
			dmg = boundedCombatInt32(math.Round(float64(dmg) * 1.20))
		}
	case 51300009:
		if superCatHasDebuff(target) {
			dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + sc51300009Amp[idx])))
		}
	case 51300011:
		if superCatHasDebuff(target) {
			dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + sc51300011Amp[idx])))
		}
	case 51300027:
		if !isGroup {
			dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + sc51300027Single[idx])))
		}
	case 51300032:
		dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + sc51300032Amp[idx])))
	case 51300046:
		if st := actor.SuperCatReduceStacks; st > 0 {
			if st > 3 {
				st = 3
			}
			dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + sc51300046DmgAmp[idx]*float64(st))))
		}
	case 51300049:
		if mhp := actor.EffectiveMaxHP(); mhp > 0 {
			dmg = addHitBonus(dmg, boundedCombatInt32(float64(mhp)*sc51300049HpBonus[idx]))
			if actor.HP < mhp {
				lostPct := float64(int64(mhp)-int64(actor.HP)) / float64(mhp) * 100.0
				amp := lostPct * 0.004
				if amp > 0.20 {
					amp = 0.20
				}
				dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + amp)))
			}
		}
	case 51300058:
		if st := actor.SuperCatReduceStacks; st > 0 {
			if st > 3 {
				st = 3
			}
			dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + sc51300058AtkMul[idx]*float64(st))))
		}
	}
	// 51300013 / 51300034 蓄力"下1次自身攻击伤害提升"
	if actor.SuperCatNextAtkAmp > 0 {
		dmg = boundedCombatInt32(math.Round(float64(dmg) * (1.0 + actor.SuperCatNextAtkAmp)))
	}
	_ = sk
	return dmg
}

func (e *CombatEngine) superCatMaxIncomingDR(target *CombatFighter, sk *CombatSkill, wasCrit, isGroup, ignoreDR bool, curMaxDR float64) float64 {
	if ignoreDR || target == nil {
		return curMaxDR
	}
	cid := superCatCanonicalID(target.SuperCatBallID)
	idx := superCatLvIdx(target.SuperCatSkillLv)
	switch cid {
	case 51300004:
		if effMax := target.EffectiveMaxHP(); effMax > 0 && float64(target.HP)/float64(effMax) < 0.6 {
			r := config.GetSuperCatManager().Get51300004Reduction(target.SuperCatSkillLv)
			if r > curMaxDR {
				curMaxDR = r
			}
		}
	case 51300006:
		base, maxCap := config.GetSuperCatManager().Get51300006Reduce(target.SuperCatSkillLv)
		if target.SuperCatReduceStacks < 3 {
			target.SuperCatReduceStacks++
		}
		r := float64(target.SuperCatReduceStacks) * base
		if r > maxCap {
			r = maxCap
		}
		if r > curMaxDR {
			curMaxDR = r
		}
	case 51300020:
		base := sc51300020BaseDR[idx]
		step := sc51300020StepDR[idx]
		minFloor := sc51300020MinDR[idx]
		r := base - float64(target.SuperCatReduceStacks)*step
		if r < minFloor {
			r = minFloor
		}
		target.SuperCatReduceStacks++
		if r > curMaxDR {
			curMaxDR = r
		}
	case 51300034:
		if wasCrit {
			r := sc51300034CritDR[idx]
			if r > curMaxDR {
				curMaxDR = r
			}
		}
	}
	// 51300036: 己方目标受到单体贯穿攻击时，提供受到伤害降低 10%~20%（存在多个取最大）
	if !isGroup && (target.T114PiercedPending || (sk != nil && t115SkillPierceSpec(sk).BasePct > 0)) && e != nil {
		for _, ally := range e.superCatLivingAllies(target) {
			if superCatCanonicalID(ally.SuperCatBallID) == 51300036 {
				r := sc51300036PierceDR[superCatLvIdx(ally.SuperCatSkillLv)]
				if r > curMaxDR {
					curMaxDR = r
				}
			}
		}
	}
	return curMaxDR
}

func (e *CombatEngine) superCatMaxShareCandidateLocked(target *CombatFighter) (*CombatFighter, float64) {
	if e == nil || target == nil {
		return nil, 0
	}
	var bestHolder *CombatFighter
	bestRate := 0.0
	for _, holder := range e.t103AlliesLocked(target) {
		if holder == nil || holder == target || holder.IsDead {
			continue
		}
		cid := superCatCanonicalID(holder.SuperCatBallID)
		idx := superCatLvIdx(holder.SuperCatSkillLv)
		r := 0.0
		switch cid {
		case 51300025:
			r = sc51300025Share[idx]
		case 51300036:
			r = sc51300036Share[idx]
		case 51300050:
			r = sc51300050Share[idx]
		}
		if r > bestRate {
			bestRate = r
			bestHolder = holder
		}
	}
	return bestHolder, bestRate
}

// superCatAllyShareLocked 51300025/51300036/51300050：存在多个分担伤害效果时取最大生效。
func (e *CombatEngine) superCatAllyShareLocked(target *CombatFighter, dmg int32) int32 {
	if e == nil || target == nil || dmg <= 0 {
		return dmg
	}
	bestHolder, bestRate := e.superCatMaxShareCandidateLocked(target)
	if bestHolder == nil || bestRate <= 0 {
		return dmg
	}
	share := int32(float64(dmg) * bestRate)
	if share <= 0 {
		return dmg
	}
	if share > dmg {
		share = dmg
	}
	e.t85ApplyProtectorDamageLocked(bestHolder, share)
	dmg -= share
	if dmg < 0 {
		dmg = 0
	}
	return dmg
}

// ---------------------------------------------------------------------------
// 4. OnAttackedHit / AfterHitTarget / AfterCast / Death Hooks
// ---------------------------------------------------------------------------

var (
	sc51300015SingleBps   = [7]int32{1200, 1400, 1600, 1800, 2000, 2200, 2400}
	sc51300015GroupBps    = [7]int32{2250, 2625, 3000, 3375, 3750, 4125, 4500}
	sc51300016Push        = [7]float32{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}
	sc51300016AtkProb     = [7]int32{500, 583, 667, 750, 833, 917, 1000}
	sc51300018Heal        = [7]float64{0.12, 0.14, 0.16, 0.18, 0.20, 0.22, 0.24}
	sc51300019Heal        = [7]float64{0.08, 0.093, 0.107, 0.12, 0.133, 0.147, 0.16}
	sc51300023Knock       = [7]float32{0.03, 0.035, 0.04, 0.045, 0.05, 0.055, 0.06}
	sc51300024TeamPush    = [7]float32{0.03, 0.035, 0.04, 0.045, 0.05, 0.055, 0.06}
	sc51300024SelfPush    = [7]float32{0.02, 0.023, 0.026, 0.03, 0.033, 0.036, 0.04}
	sc51300029DebuffProb  = [7]int32{360, 420, 480, 540, 600, 660, 720}
	sc51300030Heal        = [7]float64{0.08, 0.093, 0.106, 0.12, 0.133, 0.146, 0.16}
	sc51300032AtkProb     = [7]int32{500, 580, 660, 750, 830, 910, 1000}
	sc51300033CounterProb = [7]int32{200, 220, 240, 260, 280, 300, 320}
	sc51300035AssistProb  = [7]int32{250, 290, 330, 380, 420, 460, 500}
	sc51300037ChaseProb   = [7]int32{150, 170, 200, 220, 250, 270, 300}
	sc51300038PushPerTgt  = [7]float32{0.04, 0.046, 0.053, 0.06, 0.066, 0.073, 0.08}
	sc51300040AllyPush    = [7]float32{0.10, 0.11, 0.13, 0.14, 0.16, 0.18, 0.20}
	sc51300040SpdProb     = [7]int32{250, 290, 330, 370, 410, 450, 500}
	sc51300041Push        = [7]float32{0.04, 0.046, 0.053, 0.06, 0.066, 0.073, 0.08}
	sc51300042BurnProb    = [7]int32{400, 460, 530, 590, 660, 730, 800}
	sc51300042SpreadProb  = [7]int32{500, 580, 660, 740, 820, 900, 1000}
	sc51300043Push        = [7]float32{0.04, 0.043, 0.046, 0.049, 0.052, 0.055, 0.06}
	sc51300044SingleBurn  = [7]int32{500, 580, 660, 740, 820, 900, 1000}
	sc51300044GroupBurn   = [7]int32{250, 290, 330, 370, 410, 450, 500}
	sc51300046CDProb      = [7]int32{200, 230, 260, 300, 330, 360, 400}
	sc51300047Push        = [7]float32{0.04, 0.046, 0.053, 0.059, 0.066, 0.072, 0.08}
	sc51300047BuffProb    = [7]int32{500, 580, 670, 750, 840, 920, 1000}
	sc51300047CDProb      = [7]int32{120, 140, 160, 180, 200, 220, 240}
	sc51300048DefDnProb   = [7]int32{300, 350, 400, 450, 500, 550, 600}
	sc51300051Knock       = [7]float32{0.05, 0.058, 0.066, 0.074, 0.082, 0.09, 0.10}
	sc51300051AtkCD       = [7]int32{4, 4, 4, 3, 3, 3, 2}
	sc51300052CDProb      = [7]int32{250, 290, 330, 370, 410, 450, 500}
	sc51300054Heal        = [7]float64{0.05, 0.058, 0.066, 0.074, 0.082, 0.09, 0.10}
	sc51300054DefProb     = [7]int32{500, 580, 660, 740, 820, 900, 1000}
	sc51300055Push        = [7]float32{0.05, 0.058, 0.066, 0.074, 0.082, 0.09, 0.10}
	sc51300059Prob        = [7]int32{400, 460, 530, 590, 660, 720, 800}
	sc51300060DownProb    = [7]int32{150, 170, 200, 220, 250, 270, 300}
	sc51300060DefDnProb   = [7]int32{300, 350, 400, 450, 500, 550, 600}
	sc51300061Knock       = [7]float32{0.04, 0.046, 0.053, 0.059, 0.063, 0.07, 0.08}
	sc51300062BaseBurn    = [7]int32{300, 350, 400, 450, 500, 550, 600}
	sc51300062EnhBurn     = [7]int32{500, 580, 670, 750, 840, 920, 1000}
	sc51300062AtkProb     = [7]int32{400, 460, 530, 590, 660, 720, 800}
	sc51300063Prob        = [7]int32{500, 580, 670, 750, 840, 920, 1000}
	sc51300063Heal        = [7]float64{0.05, 0.058, 0.066, 0.074, 0.082, 0.09, 0.10}
)

func (e *CombatEngine) superCatQueueCounterLocked(defender, attacker *CombatFighter, castSk *CombatSkill, tag string) {
	if e == nil || !t35IsAlive(defender) || !t35IsAlive(attacker) {
		return
	}
	if defender.Side == attacker.Side || e.executingCounter || t225HasControl(defender) || fighterHasSkillLock(defender) {
		return
	}
	if e.skillFullCannotBeCounterLocked(attacker, castSk) {
		return
	}
	s1 := defender.Skills[1]
	if s1 == nil || s1.IsPassive {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{
		actor:            defender.ID,
		actorRef:         t35ActorRefForEngineLocked(e, defender),
		actorRefRequired: true,
		slot:             1,
		targetPos:        attacker.Position,
		key:              t35EventKey("supercat:"+tag, defender.ID, attacker.ID),
		stageparam:       3,
		counter:          true,
		skill:            s1,
	})
}

func (e *CombatEngine) superCatAfterHitTargetLocked(actor, target *CombatFighter, sk *CombatSkill, wasCrit, isGroup, isExtraAction bool) {
	if e == nil || actor == nil || target == nil || actor.IsDead {
		return
	}
	idx := superCatLvIdx(actor.SuperCatSkillLv)
	switch superCatCanonicalID(actor.SuperCatBallID) {
	case 51300013:
		if (sk == nil || sk.TargetAmount != -1) && wasCrit {
			actor.SuperCatNextAtkAmp = sc51300013NextAmp[idx]
			if rt := e.skillFWLive; rt != nil && rt.currentResult != nil {
				rt.superCatNextAtkArmedFrame = rt.currentResult
			}
		}
	case 51300023:
		if !isGroup && !target.IsDead {
			k := sc51300023Knock[idx]
			if wasCrit {
				k *= 2
			}
			e.addProceedingLocked(target, -k)
		}
	case 51300028:
		if sk != nil && (sk.SkillPos == 1 || sk == actor.Skills[1]) && !target.IsDead {
			// 30%..60% 自身攻击力，贯穿目标 70% 防御力
			eDef := target.EffectiveDef()
			piercedDef := int32(math.Round(float64(eDef) * 0.30))
			if piercedDef < 0 {
				piercedDef = 0
			}
			raw := float64(actor.EffectiveAtk()) * sc51300028BonusAtk[idx]
			mit := 1.0 - float64(piercedDef)/float64(piercedDef+500)
			if mit < 0 {
				mit = 0
			}
			bonus := int32(math.Round(raw * mit))
			if bonus > 0 {
				skillFullDealBonusDamageLocked(e, actor, target, bonus, e.LastSkillRes)
			}
		}
	case 51300029:
		if !isGroup && !target.IsDead && e.superCatRollPermilleLocked(target, sc51300029DebuffProb[idx], "supercat:51300029:debuff:prob", 0) {
			choices := []struct {
				stateID int32
				dur     int32
			}{
				{scStateDefDown, 2},
				{scStateSpdDown, 2},
				{scStateBanHeal, 2},
				{scStateElectric, 3},
			}
			c := choices[e.rollUniformIndexLocked(target, int32(len(choices)), SkillFWRollAxisTrigger, "supercat:51300029:debuff:pick", "supercat:51300029:debuff", 1)]
			e.superCatApplyDebuff(actor, target, c.stateID, c.dur, "supercat:51300029:debuff")
		}
	case 51300042:
		if !isGroup && !target.IsDead && e.superCatCountTriggerOK(actor, int32(idx+1)) {
			if superCatFighterHasInfluence(target, 10003) {
				target.SuperCatBurnDetonateMark = true
				target.SuperCatBurnDetonateProb = sc51300042SpreadProb[idx]
				target.SuperCatBurnDetonateCaster = actor.Side
				target.SuperCatBurnDetonatePos = actor.Position
			} else if e.superCatRollPermilleLocked(target, sc51300042BurnProb[idx], "supercat:51300042:burn", 0) {
				e.superCatApplyDebuff(actor, target, scStateBurn, 2, "supercat:51300042:burn")
			}
		}
	case 51300044:
		if !target.IsDead {
			prob := sc51300044SingleBurn[idx]
			if isGroup {
				prob = sc51300044GroupBurn[idx]
			}
			if e.superCatRollPermilleLocked(target, prob, "supercat:51300044:burn", 0) && e.superCatApplyDebuff(actor, target, scStateBurn, 1, "supercat:51300044:burn") {
				e.superCatPushFighterLocked(actor, actor, 0.05, isExtraAction)
			}
		}
	case 51300048:
		if !isGroup && !target.IsDead && e.superCatRollPermilleLocked(target, sc51300048DefDnProb[idx], "supercat:51300048:defdown", 0) {
			dur := int32(1)
			if mhp := target.EffectiveMaxHP(); mhp > 0 && float64(target.HP)/float64(mhp) < 0.70 {
				dur = 2
			}
			e.superCatApplyDebuff(actor, target, scStateDefDown, dur, "supercat:51300048:defdown")
		}
	case 51300060:
		if !target.IsDead {
			if e.superCatRollPermilleLocked(target, sc51300060DownProb[idx], "supercat:51300060:downtime", 0) {
				e.superCatApplyDebuff(actor, target, scStateDowntime, 1, "supercat:51300060:downtime")
			}
			if !superCatFighterHasInfluence(target, 5101) && e.superCatRollPermilleLocked(target, sc51300060DefDnProb[idx], "supercat:51300060:defdown", 1) {
				e.superCatApplyDebuff(actor, target, scStateDefDown, 1, "supercat:51300060:defdown")
			}
		}
	case 51300061:
		if !target.IsDead {
			k := sc51300061Knock[idx]
			e.addProceedingLocked(target, -k)
			if superCatHasDebuff(target) {
				e.addProceedingLocked(target, -k)
			}
		}
	case 51300062:
		if !isExtraAction && !target.IsDead {
			prob := sc51300062BaseBurn[idx]
			if superCatFighterHasInfluence(actor, 1) || superCatFighterHasInfluence(actor, 1001) {
				prob = sc51300062EnhBurn[idx]
			}
			if e.superCatRollPermilleLocked(target, prob, "supercat:51300062:burn", 0) && e.superCatApplyDebuff(actor, target, scStateBurn, 1, "supercat:51300062:burn") {
				if e.superCatRollPermilleLocked(actor, sc51300062AtkProb[idx], "supercat:51300062:atkup", 1) {
					e.superCatApplyBuff(actor, actor, scStateAtkUp, 1, "supercat:51300062:atkup")
				}
			}
		}
	}
}

func (e *CombatEngine) superCatOnAttackedHitLocked(defender, attacker *CombatFighter, sk *CombatSkill, wasCrit, wasDeflected, isGroup bool, res *SkillExecutionResult) {
	if e == nil || defender == nil {
		return
	}
	if !defender.IsDead && defender.SuperCatBallID != 0 {
		idx := superCatLvIdx(defender.SuperCatSkillLv)
		switch superCatCanonicalID(defender.SuperCatBallID) {
		case 51300024:
			if isGroup {
				tp := sc51300024TeamPush[idx]
				for _, ally := range e.superCatLivingAllies(defender) {
					e.addProceedingLocked(ally, tp)
				}
				e.addProceedingLocked(defender, sc51300024SelfPush[idx])
			}
		case 51300030:
			if isGroup && e.superCatOncePerRoundOK(defender) && defender.EffectiveMaxHP() > 0 {
				raw := int32(float64(defender.EffectiveMaxHP()) * sc51300030Heal[idx])
				for _, ally := range e.superCatLivingAllies(defender) {
					e.superCatHealTargetLocked(defender, ally, raw, res)
				}
			}
		case 51300033:
			if wasDeflected && e.superCatRollPermilleLocked(defender, sc51300033CounterProb[idx], "supercat:51300033:counter", 0) {
				e.observeRTASuperCatLocked(defender, 51300033)
				e.superCatQueueCounterLocked(defender, attacker, sk, "51300033")
			}
		case 51300034:
			if wasCrit {
				defender.SuperCatNextAtkAmp = sc51300034NextAmp[idx]
			}
		case 51300041:
			e.addProceedingLocked(defender, sc51300041Push[idx])
			if defender.SuperCatReduceStacks < 3 {
				defender.SuperCatReduceStacks++
			}
		case 51300043:
			e.addProceedingLocked(defender, sc51300043Push[idx])
		case 51300047:
			e.addProceedingLocked(defender, sc51300047Push[idx])
			if wasCrit {
				if e.superCatRollPermilleLocked(defender, sc51300047BuffProb[idx], "supercat:51300047:randbuff", 0) {
					pool := []int32{scStateDefUp, scStateDmgRed, scStateHoT}
					chosen := pool[e.rollUniformIndexLocked(defender, int32(len(pool)), SkillFWRollAxisTrigger, "supercat:51300047:pick", "supercat:51300047:randbuff", 1)]
					e.superCatApplyBuff(defender, defender, chosen, 1, "supercat:51300047:randbuff")
				}
				if e.superCatOncePerRoundOK(defender) && e.superCatRollPermilleLocked(defender, sc51300047CDProb[idx], "supercat:51300047:cd", 2) {
					e.superCatReduceAllSkillCDsLocked(defender, 1, res)
				}
			}
		case 51300054:
			if defender.SuperCatCD <= 0 {
				lowest := e.superCatLowestHPRatioAlly(defender, false)
				if lowest != nil && lowest.EffectiveMaxHP() > 0 && float64(lowest.HP)/float64(lowest.EffectiveMaxHP()) < 0.80 {
					defender.SuperCatCD = 3
					healRatio := sc51300054Heal[idx]
					grantDef := e.superCatRollPermilleLocked(defender, sc51300054DefProb[idx], "supercat:51300054:defup", 0)
					for _, ally := range e.superCatLivingAllies(defender) {
						if mhp := ally.EffectiveMaxHP(); mhp > 0 {
							e.superCatHealTargetLocked(defender, ally, int32(float64(mhp)*healRatio), res)
						}
						if grantDef {
							e.superCatApplyBuff(defender, ally, scStateDefUp, 1, "supercat:51300054:defup")
						}
					}
				}
			}
		case 51300058:
			if wasCrit && defender.SuperCatReduceStacks < 3 {
				defender.SuperCatReduceStacks++
			}
		}
	}

	// 51300015: 除自身外的友方目标受到攻击时概率反击（群体攻击同一次施放仅判定 1 次，精确万分比 22.5%~45%）
	if !e.executingCounter && t35IsAlive(attacker) {
		castID := int32(0)
		if isGroup && e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
			castID = int32(e.skillFWLive.currentResult.CastID)
		}
		for _, ally := range e.superCatLivingAllies(defender) {
			if ally == defender || superCatCanonicalID(ally.SuperCatBallID) != 51300015 {
				continue
			}
			if isGroup && castID != 0 {
				if ally.SuperCatLastTriggerRound == castID {
					continue
				}
				ally.SuperCatLastTriggerRound = castID
			}
			idx := superCatLvIdx(ally.SuperCatSkillLv)
			probBps := sc51300015SingleBps[idx]
			if isGroup {
				probBps = sc51300015GroupBps[idx]
			}
			if e.superCatRollPermyriadLocked(ally, probBps, "supercat:51300015:counter", 0) {
				e.observeRTASuperCatLocked(ally, 51300015)
				e.superCatQueueCounterLocked(ally, attacker, sk, "51300015")
			}
		}
	}
}

func superCatIsAttackSkill(sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive {
		return false
	}
	return sk.BoxType == 1 || (!sk.Heals && sk.TargetAmount != 0 && sk.BoxType == 0 && sk.TotalRate > 0)
}

func (e *CombatEngine) superCatAfterCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, directKills int, isExtraAction, isCounter bool, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	isAttack := superCatIsAttackSkill(sk)
	isGroup := isAttack && (sk.TargetAmount == -1 || sk.TargetAmount > 1)
	isBasic := !sk.IsPassive && (sk.SkillPos == 1 || sk == actor.Skills[1])

	// 攻击完成消费一次 51300013/51300034 的"下次攻击增伤"（本轮刚因 51300013 暴击武装的除外）。
	armedThisCast := e.skillFWLive != nil && e.skillFWLive.currentResult != nil && e.skillFWLive.superCatNextAtkArmedFrame == e.skillFWLive.currentResult
	if armedThisCast {
		e.skillFWLive.superCatNextAtkArmedFrame = nil
	} else if isAttack && actor.SuperCatNextAtkAmp > 0 {
		actor.SuperCatNextAtkAmp = 0
	}

	if t35IsAlive(actor) && actor.SuperCatBallID != 0 {
		idx := superCatLvIdx(actor.SuperCatSkillLv)
		switch superCatCanonicalID(actor.SuperCatBallID) {
		case 51300012:
			if !isAttack && actor.SuperCatReduceStacks < 3 {
				actor.SuperCatReduceStacks++
			}
		case 51300018:
			if !isAttack {
				if lowest := e.superCatLowestHPRatioAlly(actor, false); lowest != nil && lowest.EffectiveMaxHP() > 0 {
					e.superCatHealTargetLocked(actor, lowest, int32(float64(lowest.EffectiveMaxHP())*sc51300018Heal[idx]), res)
				}
			}
		case 51300019:
			if isBasic {
				if lowest := e.superCatLowestHPRatioAlly(actor, false); lowest != nil && lowest.EffectiveMaxHP() > 0 {
					e.superCatHealTargetLocked(actor, lowest, int32(float64(lowest.EffectiveMaxHP())*sc51300019Heal[idx]), res)
				}
			}
		case 51300031:
			if isAttack && directKills > 0 && e.superCatOncePerRoundOK(actor) {
				e.superCatApplyBuff(actor, actor, scStateStealth, 1, "supercat:51300031:stealth")
				actor.SuperCatTempAtkPermille = sc51300031AtkVary[idx]
				if e.CurrentActor == actor {
					actor.SuperCatTempAtkExpiresLeft = 2
				} else {
					actor.SuperCatTempAtkExpiresLeft = 1
				}
			}
		case 51300032:
			if isAttack && directKills > 0 && e.superCatOncePerRoundOK(actor) {
				e.superCatReduceAllSkillCDsLocked(actor, 1, res)
				if e.superCatRollPermilleLocked(actor, sc51300032AtkProb[idx], "supercat:51300032:atkup", 0) {
					e.superCatApplyBuff(actor, actor, scStateAtkUp, 1, "supercat:51300032:atkup")
				}
			}
		case 51300035:
			if isAttack && isBasic && !isExtraAction && !isCounter && !e.executingCounter && e.superCatRollPermilleLocked(actor, sc51300035AssistProb[idx], "supercat:51300035:assist", 0) {
				var helper *CombatFighter
				var bestAtk int32 = -1
				for _, ally := range e.superCatLivingAllies(actor) {
					if ally == actor || t225HasControl(ally) || fighterHasSkillLock(ally) || ally.Skills[1] == nil || ally.Skills[1].IsPassive {
						continue
					}
					if a := ally.EffectiveAtk(); helper == nil || a > bestAtk {
						helper = ally
						bestAtk = a
					}
				}
				var foe *CombatFighter
				for _, t := range targets {
					if t35IsAlive(t) && t.Side != actor.Side {
						foe = t
						break
					}
				}
				if helper != nil && foe != nil {
					e.t35RunExtraLocked(t35ExtraReq{
						actor:            helper.ID,
						actorRef:         t35ActorRefForEngineLocked(e, helper),
						actorRefRequired: true,
						slot:             1,
						targetPos:        foe.Position,
						key:              t35EventKey("supercat:51300035:assist", helper.ID, foe.ID),
						stageparam:       4,
						skill:            helper.Skills[1],
					})
				}
			}
		case 51300037:
			if isAttack && !isGroup && !isExtraAction && !isCounter {
				var tgt *CombatFighter
				for _, t := range targets {
					if t35IsAlive(t) && t.Side != actor.Side {
						tgt = t
						break
					}
				}
				if tgt != nil && actor.Skills[1] != nil && !actor.Skills[1].IsPassive {
					p := sc51300037ChaseProb[idx]
					if e.superCatRollPermilleLocked(tgt, p, "supercat:51300037:a", 0) {
						e.t35RunExtraLocked(t35ExtraReq{
							actor:            actor.ID,
							actorRef:         t35ActorRefForEngineLocked(e, actor),
							actorRefRequired: true,
							slot:             1,
							targetPos:        tgt.Position,
							key:              t35EventKey("supercat:51300037:a", actor.ID, tgt.ID),
							stageparam:       4,
							skill:            actor.Skills[1],
						})
					}
					if t35IsAlive(actor) && t35IsAlive(tgt) {
						if mhp := tgt.EffectiveMaxHP(); mhp > 0 && float64(tgt.HP)/float64(mhp) < 0.50 && e.superCatRollPermilleLocked(tgt, p, "supercat:51300037:b", 1) {
							e.t35RunExtraLocked(t35ExtraReq{
								actor:            actor.ID,
								actorRef:         t35ActorRefForEngineLocked(e, actor),
								actorRefRequired: true,
								slot:             1,
								targetPos:        tgt.Position,
								key:              t35EventKey("supercat:51300037:b", actor.ID, tgt.ID),
								stageparam:       4,
								skill:            actor.Skills[1],
							})
						}
					}
				}
			}
		case 51300038:
			if isAttack && e.superCatOncePerRoundOK(actor) {
				cnt := 0
				for _, t := range targets {
					if t != nil && t.Side != actor.Side {
						cnt++
					}
				}
				if cnt > 0 {
					e.superCatPushFighterLocked(actor, actor, sc51300038PushPerTgt[idx]*float32(cnt), isExtraAction)
				}
			}
		case 51300040:
			if isAttack {
				if best := e.superCatHighestAtkAlly(actor, true); best != nil {
					e.addProceedingLocked(best, sc51300040AllyPush[idx])
				}
				if e.superCatRollPermilleLocked(actor, sc51300040SpdProb[idx], "supercat:51300040:spdup", 0) {
					e.superCatApplyBuff(actor, actor, scStateSpdUp, 1, "supercat:51300040:spdup")
				}
			}
		case 51300046:
			if isAttack && !isBasic && e.superCatOncePerRoundOK(actor) &&
				e.superCatRollPermilleLocked(actor, sc51300046CDProb[idx], "supercat:51300046:cd", 0) {
				e.superCatReduceSlotCDLocked(actor, 3, 1, res)
			}
			if !isBasic && !sk.IsPassive && !isExtraAction && !isCounter && !e.executingCounter &&
				actor.SuperCatReduceStacks < 3 {
				actor.SuperCatReduceStacks++
			}
		case 51300050:
			if isAttack && (isExtraAction || isCounter) && actor.SuperCatCD <= 0 {
				actor.SuperCatCD = 3
				for _, ally := range e.superCatLivingAllies(actor) {
					e.superCatApplyBuff(actor, ally, scStateDefUp, 1, "supercat:51300050:defup")
				}
			}
		case 51300051:
			if isAttack && isGroup {
				k := sc51300051Knock[idx]
				for _, foe := range e.t47LivingFoesLocked(actor) {
					e.addProceedingLocked(foe, -k)
				}
				if actor.SuperCatCD <= 0 {
					actor.SuperCatCD = sc51300051AtkCD[idx]
					if best := e.superCatHighestAtkAlly(actor, false); best != nil {
						e.superCatApplyBuff(actor, best, scStateAtkUp, 1, "supercat:51300051:atkup")
					}
				}
			}
		case 51300052:
			if isAttack && isGroup {
				e.superCatApplyBuff(actor, actor, scStateAtkUp, 1, "supercat:51300052:atkup")
			}
		case 51300055:
			if !isBasic {
				p := sc51300055Push[idx]
				if !superCatHasDebuff(actor) {
					if best := e.superCatHighestAtkAlly(actor, false); best != nil {
						e.superCatApplyBuff(actor, best, scStateAtkUp, 1, "supercat:51300055:atkup")
						e.superCatPushFighterLocked(actor, best, p, isExtraAction)
					}
				} else {
					for _, ally := range e.superCatLivingAllies(actor) {
						e.removeFighterBuffsByTypeLocked(ally, 2, 1)
					}
					e.superCatPushFighterLocked(actor, actor, p, isExtraAction)
				}
			}
		case 51300059:
			if !isBasic {
				if best := e.superCatHighestAtkAlly(actor, false); best != nil {
					p := sc51300059Prob[idx]
					if e.superCatRollPermilleLocked(best, p, "supercat:51300059:cleanse", 0) {
						e.removeFighterBuffsByTypeLocked(best, 2, 1)
					}
					if e.superCatRollPermilleLocked(best, p, "supercat:51300059:cd", 1) {
						e.superCatReduceSlotCDLocked(best, 3, 1, res)
					}
				}
			}
		case 51300063:
			if !isAttack && actor.SuperCatCD <= 0 {
				if e.superCatRollPermilleLocked(actor, sc51300063Prob[idx], "supercat:51300063:heal", 0) {
					actor.SuperCatCD = 2
					hr := sc51300063Heal[idx]
					for _, ally := range e.superCatLivingAllies(actor) {
						e.removeFighterBuffsByTypeLocked(ally, 2, 1)
						if mhp := ally.EffectiveMaxHP(); mhp > 0 {
							e.superCatHealTargetLocked(actor, ally, int32(float64(mhp)*hr), res)
						}
					}
				}
			}
		}
	}

	// 51300016: 敌方使用非攻击技能后
	if !isAttack {
		for _, foe := range e.t47LivingFoesLocked(actor) {
			if superCatCanonicalID(foe.SuperCatBallID) != 51300016 {
				continue
			}
			if !e.superCatOncePerRoundOK(foe) {
				continue
			}
			idx := superCatLvIdx(foe.SuperCatSkillLv)
			e.addProceedingLocked(foe, sc51300016Push[idx])
			if e.superCatRollPermilleLocked(foe, sc51300016AtkProb[idx], "supercat:51300016:atkup", 0) {
				e.superCatApplyBuff(foe, foe, scStateAtkUp, 1, "supercat:51300016:atkup")
			}
		}
	}
}

func (e *CombatEngine) superCatOnAnyUnitDiedLocked() {
	if e == nil {
		return
	}
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			u := m[pos]
			if u == nil || u.IsDead || superCatCanonicalID(u.SuperCatBallID) != 51300052 {
				continue
			}
			if e.superCatOncePerRoundOK(u) && e.superCatRollPermilleLocked(u, sc51300052CDProb[superCatLvIdx(u.SuperCatSkillLv)], "supercat:51300052:cd", 0) {
				e.superCatReduceSlotCDLocked(u, 3, 1, nil)
			}
		}
	}
}
