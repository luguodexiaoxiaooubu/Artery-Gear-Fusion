package combat

import (
	"log"
	"math"

	"server/config"
)

func init() {
	RegisterSkillFullModifierPartition("PART04", skillsFullPart04Modifiers)
}

type part04BattleActorKey struct {
	ref SkillFWActorRef
}

type part04BattleRoundKey struct {
	ref   SkillFWActorRef
	wave  int32
	round int32
}

type part04BattleWaveKey struct {
	ref  SkillFWActorRef
	wave int32
}

type part04RuntimeState struct {
	firstHitTaken       map[part04BattleActorKey]bool
	turnStarted         map[part04BattleActorKey]bool
	attackedHits        map[part04BattleActorKey]int32
	castCounts          map[part04BattleActorKey]int32
	skillTotalCasts     map[part04BattleActorKey]int32
	deflectLastRound    map[part04BattleWaveKey]int32
	s2ThrottleRound     map[part04BattleWaveKey]int32
	s2ThrottleCount     map[part04BattleWaveKey]int32
	s3WasReadyOnPreCast map[part04BattleActorKey]bool
	critPulsed          map[part04BattleActorKey]int32
	critChainPenalty    map[part04BattleActorKey]int32
	counter100CP        map[part04BattleActorKey]bool
	immortalUsed        map[part04BattleActorKey]bool
	immortalPending     map[part04BattleActorKey]bool
	followupDmgAmp      map[part04BattleActorKey]bool
	onceBelow50Used     map[part04BattleActorKey]bool
	threshold70Used     map[part04BattleActorKey]bool
	threshold30Used     map[part04BattleActorKey]bool
	// s5002CritCast 记录 15905002 最近一次已减 CD 的施放 CastID：
	// 该技能是全体群攻（targetAmount=-1），PostHit 逐目标触发；同一施放哪怕
	// 暴击多个目标也只能减 1 回合 CD，故用 CastID 做施放级幂等门。
	s5002CritCast         map[part04BattleActorKey]uint64
	radarBurnUntilEnd     map[part04BattleActorKey]bool
	radarBurnTurnsLeft    map[part04BattleActorKey]int32
	puppetStacks          map[part04BattleActorKey]int32
	s2016CounterRound     map[part04BattleRoundKey]bool
	s5105CounterRound     map[part04BattleRoundKey]bool
	s8208PushRound        map[part04BattleRoundKey]bool
	allyLethalLastRound   map[part04BattleWaveKey]int32
	s04WindowHits         map[part04BattleActorKey]int32
	s04WindowCleanseUsed  map[part04BattleActorKey]bool
	s04ReporterAllyTurns  map[part04BattleActorKey]int32
	s04HawkAllyAttacks    map[part04BattleActorKey]int32
	s04PreCastBuffSeq     map[part04BattleActorKey]uint64
	s10604Hits            map[part04BattleActorKey]int32
	rimariTimeLockApplied map[part04BattleActorKey]bool
}

func (e *CombatEngine) part04RuntimeStateLocked() *part04RuntimeState {
	if e == nil {
		return nil
	}
	if e.part04Runtime == nil {
		e.part04Runtime = &part04RuntimeState{
			firstHitTaken:         make(map[part04BattleActorKey]bool),
			turnStarted:           make(map[part04BattleActorKey]bool),
			attackedHits:          make(map[part04BattleActorKey]int32),
			castCounts:            make(map[part04BattleActorKey]int32),
			skillTotalCasts:       make(map[part04BattleActorKey]int32),
			deflectLastRound:      make(map[part04BattleWaveKey]int32),
			s2ThrottleRound:       make(map[part04BattleWaveKey]int32),
			s2ThrottleCount:       make(map[part04BattleWaveKey]int32),
			s3WasReadyOnPreCast:   make(map[part04BattleActorKey]bool),
			critPulsed:            make(map[part04BattleActorKey]int32),
			critChainPenalty:      make(map[part04BattleActorKey]int32),
			counter100CP:          make(map[part04BattleActorKey]bool),
			immortalUsed:          make(map[part04BattleActorKey]bool),
			immortalPending:       make(map[part04BattleActorKey]bool),
			followupDmgAmp:        make(map[part04BattleActorKey]bool),
			onceBelow50Used:       make(map[part04BattleActorKey]bool),
			threshold70Used:       make(map[part04BattleActorKey]bool),
			threshold30Used:       make(map[part04BattleActorKey]bool),
			s5002CritCast:         make(map[part04BattleActorKey]uint64),
			radarBurnUntilEnd:     make(map[part04BattleActorKey]bool),
			radarBurnTurnsLeft:    make(map[part04BattleActorKey]int32),
			puppetStacks:          make(map[part04BattleActorKey]int32),
			s2016CounterRound:     make(map[part04BattleRoundKey]bool),
			s5105CounterRound:     make(map[part04BattleRoundKey]bool),
			s8208PushRound:        make(map[part04BattleRoundKey]bool),
			allyLethalLastRound:   make(map[part04BattleWaveKey]int32),
			s10604Hits:            make(map[part04BattleActorKey]int32),
			s04WindowHits:         make(map[part04BattleActorKey]int32),
			s04WindowCleanseUsed:  make(map[part04BattleActorKey]bool),
			s04ReporterAllyTurns:  make(map[part04BattleActorKey]int32),
			s04HawkAllyAttacks:    make(map[part04BattleActorKey]int32),
			s04PreCastBuffSeq:     make(map[part04BattleActorKey]uint64),
			rimariTimeLockApplied: make(map[part04BattleActorKey]bool),
		}
	}
	return e.part04Runtime
}

func (e *CombatEngine) resetPart04RuntimeLocked() {
	if e != nil {
		e.part04Runtime = nil
	}
}

// part04OnActorTurnEndLocked 清理在自身回合结束时到期的 part04 瞬态标记
// （如 15904104 雷达制导「到下次自身回合结束前」的反击烧伤窗口）。
func (e *CombatEngine) part04OnActorTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil || e.part04Runtime == nil {
		return
	}
	st := e.part04Runtime
	if len(st.radarBurnUntilEnd) == 0 && len(st.radarBurnTurnsLeft) == 0 {
		return
	}
	k := part04Key(e, actor)
	if !st.radarBurnUntilEnd[k] {
		delete(st.radarBurnTurnsLeft, k)
		return
	}
	left := st.radarBurnTurnsLeft[k]
	if left <= 1 {
		delete(st.radarBurnUntilEnd, k)
		delete(st.radarBurnTurnsLeft, k)
	} else {
		st.radarBurnTurnsLeft[k] = left - 1
	}
}

func (e *CombatEngine) resetPart04WaveRuntimeLocked() {
	if e == nil || e.part04Runtime == nil {
		return
	}
	e.part04Runtime.deflectLastRound = make(map[part04BattleWaveKey]int32)
	e.part04Runtime.s2ThrottleRound = make(map[part04BattleWaveKey]int32)
	e.part04Runtime.s2ThrottleCount = make(map[part04BattleWaveKey]int32)
	e.part04Runtime.allyLethalLastRound = make(map[part04BattleWaveKey]int32)
	e.part04Runtime.s2016CounterRound = make(map[part04BattleRoundKey]bool)
	e.part04Runtime.s5105CounterRound = make(map[part04BattleRoundKey]bool)
	e.part04Runtime.s8208PushRound = make(map[part04BattleRoundKey]bool)
}

func part04Key(e *CombatEngine, f *CombatFighter) part04BattleActorKey {
	return part04BattleActorKey{ref: t35ActorRefForEngineLocked(e, f)}
}

func part04RoundKey(e *CombatEngine, f *CombatFighter) part04BattleRoundKey {
	var wave, round int32
	if e != nil {
		wave = e.Wave
		round = e.Round
	}
	return part04BattleRoundKey{ref: t35ActorRefForEngineLocked(e, f), wave: wave, round: round}
}

func part04WaveKey(e *CombatEngine, f *CombatFighter) part04BattleWaveKey {
	var wave int32
	if e != nil {
		wave = e.Wave
	}
	return part04BattleWaveKey{ref: t35ActorRefForEngineLocked(e, f), wave: wave}
}

func part04SortedLivingTeam(e *CombatEngine, side UnitSide) []*CombatFighter {
	if e == nil {
		return nil
	}
	all := skillFullSortedFightersLocked(e.teamForSideLocked(side))
	out := make([]*CombatFighter, 0, len(all))
	for _, f := range all {
		if f != nil && !f.IsDead && f.HP > 0 {
			out = append(out, f)
		}
	}
	return out
}

func part04FirstLivingEnemy(e *CombatEngine, actor *CombatFighter, targets []*CombatFighter) *CombatFighter {
	if actor == nil {
		return nil
	}
	for _, t := range targets {
		if t != nil && !t.IsDead && t.HP > 0 && t.Side != actor.Side {
			return t
		}
	}
	for _, foe := range e.t47LivingFoesLocked(actor) {
		if foe != nil && !foe.IsDead && foe.HP > 0 {
			return foe
		}
	}
	return nil
}

func part04CountBuffsByType(f *CombatFighter, wantType int32) int32 {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	cnt := int32(0)
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == wantType {
			cnt++
		}
	}
	return cnt
}

func part04HasInfluence(f *CombatFighter, inf int32) bool {
	if f == nil {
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
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == inf {
			return true
		}
	}
	return false
}

func part04HasShield(f *CombatFighter) bool {
	return f != nil && (f.Shield > 0 || part04HasInfluence(f, 5099))
}

func part04AlliesHaveBuff(e *CombatEngine, side UnitSide) bool {
	for _, ally := range part04SortedLivingTeam(e, side) {
		if part04CountBuffsByType(ally, 1) > 0 {
			return true
		}
	}
	return false
}

func part04ApplyBuffDirect(e *CombatEngine, source, target *CombatFighter, stateID, dur int32, label string) bool {
	if e == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return false
	}
	if source != nil {
		spec.SourceSide = source.Side
		spec.SourcePos = source.Position
		spec.WithSourceAtkSnapshot(source.EffectiveAtk())
	}
	spec.Label = label
	return e.applyBuffLocked(target.Side, target.Position, spec)
}

func part04ApplyDebuffWithResist(e *CombatEngine, actor, target *CombatFighter, stateID, dur int32, probPct int32, ignoreResist bool, label string) bool {
	if e == nil || actor == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	if probPct < 100 && !e.rollActiveBuffProbabilityLocked(target, probPct, label+":prob", 0) {
		return false
	}
	return e.applyStateWithResistGateLocked(actor, target, stateID, probPct, dur, stateApplyOptions{
		Cause:              label,
		Label:              label,
		IgnoreResist:       ignoreResist,
		LegacyHostile:      true,
		IncludeAtkSnapshot: true,
	})
}

func part04AdjustAllCDsLocked(f *CombatFighter, delta int32) {
	if f == nil || delta == 0 {
		return
	}
	if delta > 0 && fighterImmuneToCooldownExtend(f) {
		return
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.IsPassive {
			continue
		}
		if delta > 0 && sk.Cooldown <= 0 {
			continue
		}
		if delta < 0 && sk.CurrentCD <= 0 {
			continue
		}
		sk.CurrentCD += delta
		if sk.CurrentCD < 0 {
			sk.CurrentCD = 0
		}
	}
}

func part04ExtendAllCDsLocked(e *CombatEngine, f *CombatFighter, delta int32) {
	if f == nil || delta <= 0 {
		return
	}
	if fighterImmuneToCooldownExtend(f) {
		if e != nil {
			// #21：延 CD 免疫此前静默（只飘 -3），补日志便于核对门禁来源。
			log.Printf("[COMBAT] immune gate kind=cd-extend battleId=%d side=%s pos=%d delta=%d",
				e.BattleID, f.Side, f.Position, delta)
			e.queueImmunityFloatLocked(f)
		}
		return
	}
	part04AdjustAllCDsLocked(f, delta)
}

func part04AdjustAllCDsWithResultLocked(e *CombatEngine, f *CombatFighter, delta int32, res *SkillExecutionResult) {
	if f == nil || delta == 0 {
		return
	}
	if delta > 0 && fighterImmuneToCooldownExtend(f) {
		if e != nil {
			// #21：延 CD 免疫此前静默（只飘 -3），补日志便于核对门禁来源。
			log.Printf("[COMBAT] immune gate kind=cd-extend battleId=%d side=%s pos=%d delta=%d",
				e.BattleID, f.Side, f.Position, delta)
			e.queueImmunityFloatLocked(f)
		}
		return
	}
	changed := false
	for _, slot := range skillFullSortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.IsPassive {
			continue
		}
		if delta > 0 && sk.Cooldown <= 0 {
			continue
		}
		if delta < 0 && sk.CurrentCD <= 0 {
			continue
		}
		sk.CurrentCD += delta
		if sk.CurrentCD < 0 {
			sk.CurrentCD = 0
		}
		changed = true
		if res != nil && e != nil {
			if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
				replaced := false
				for i, existing := range res.CooldownUpdates {
					if existing.GetSide() == entry.GetSide() && existing.GetPos() == entry.GetPos() && existing.GetSkillovid() == entry.GetSkillovid() {
						res.CooldownUpdates[i] = entry
						replaced = true
						break
					}
				}
				if !replaced {
					res.CooldownUpdates = append(res.CooldownUpdates, entry)
				}
			}
		}
	}
	if changed && e != nil {
		f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	}
}

func part04ResetSlotCDLocked(f *CombatFighter, slot int32, res *SkillExecutionResult) {
	if f == nil {
		return
	}
	sk := f.Skills[slot]
	if sk == nil || sk.IsPassive {
		return
	}
	sk.CurrentCD = 0
	if res != nil {
		res.CooldownUpdates = append(res.CooldownUpdates, critCooldownEntry(f, sk))
	}
}

func part04AdjustSlotCDLocked(f *CombatFighter, slot, delta int32, res *SkillExecutionResult) {
	if f == nil || delta == 0 {
		return
	}
	if delta > 0 && fighterImmuneToCooldownExtend(f) {
		return
	}
	sk := f.Skills[slot]
	if sk == nil || sk.IsPassive {
		return
	}
	sk.CurrentCD += delta
	if sk.CurrentCD < 0 {
		sk.CurrentCD = 0
	}
	if res != nil {
		res.CooldownUpdates = append(res.CooldownUpdates, critCooldownEntry(f, sk))
	}
}

func part04ExtendAllBuffsLocked(f *CombatFighter, delta int32) {
	if f == nil || delta <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
			b.Duration += delta
		}
	}
}

func part04CanAct(f *CombatFighter) bool {
	if f == nil || f.IsDead || f.HP <= 0 || t225HasControl(f) {
		return false
	}
	return f.Skills[1] != nil && !f.Skills[1].IsPassive
}

func part04PickAssistAlly(e *CombatEngine, actor *CombatFighter, mode string) *CombatFighter {
	var cands []*CombatFighter
	for _, ally := range part04SortedLivingTeam(e, actor.Side) {
		if ally == actor || !part04CanAct(ally) {
			continue
		}
		cands = append(cands, ally)
	}
	if len(cands) == 0 {
		return nil
	}
	switch mode {
	case "highest-atk":
		best := cands[0]
		bestAtk := best.EffectiveAtk()
		for _, c := range cands[1:] {
			if atk := c.EffectiveAtk(); atk > bestAtk {
				best = c
				bestAtk = atk
			}
		}
		return best
	case "most-buffs":
		best := cands[0]
		bestCnt := part04CountBuffsByType(best, 1)
		for _, c := range cands[1:] {
			if cnt := part04CountBuffsByType(c, 1); cnt > bestCnt {
				best = c
				bestCnt = cnt
			}
		}
		return best
	default:
		return cands[e.rollUniformIndexLocked(actor, int32(len(cands)), SkillFWRollAxisTargetSelection, "part04:assist:"+mode, "part04:assist", 0)]
	}
}

func part04RunAssistSlot1(e *CombatEngine, helper, target *CombatFighter, tag string) bool {
	if e == nil || helper == nil || target == nil || target.IsDead || target.Side == helper.Side || !part04CanAct(helper) {
		return false
	}
	return e.t35RunExtraLocked(t35ExtraReq{
		actor:            helper.ID,
		actorRef:         t35ActorRefForEngineLocked(e, helper),
		actorRefRequired: true,
		slot:             1,
		targetPos:        target.Position,
		key:              t35EventKey(tag, helper.ID, target.ID),
		stageparam:       4,
		skill:            helper.Skills[1],
	})
}

func part04RunExtraSkill(e *CombatEngine, actor *CombatFighter, slot int32, sk *CombatSkill, targetPos int32, stageparam int32, counter, dmgOnly bool, tag string) bool {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return false
	}
	if sk.BoxType == 1 && e.t35FirstLivingEnemyLocked(actor) == nil {
		return false
	}
	if slot <= 0 {
		slot = 1
	}
	// 优先从施法单位自身同 OverviewID 技能补齐合成技能缺失的 SumID/BranchID（绝不改动 actor.Skills 原指针）。
	if sk.SumID <= 0 || sk.BranchID <= 0 {
		sumID, branchID, skillPos, _ := resolveDisplaySkillSpec(actor, sk.OverviewID, sk.SkillLevel)
		if sumID > 0 || branchID > 0 || skillPos > 0 {
			cloned := *sk
			if cloned.SumID <= 0 && sumID > 0 {
				cloned.SumID = sumID
			}
			if cloned.BranchID <= 0 && branchID > 0 {
				cloned.BranchID = branchID
			}
			if cloned.SkillPos <= 0 && skillPos > 0 {
				cloned.SkillPos = skillPos
			}
			sk = &cloned
		}
	}
	return e.t35RunExtraLocked(t35ExtraReq{
		actor:            actor.ID,
		actorRef:         t35ActorRefForEngineLocked(e, actor),
		actorRefRequired: true,
		slot:             slot,
		targetPos:        targetPos,
		key:              tag + "|" + itoa32(actor.ID) + "|" + itoa32(targetPos) + "|" + itoa32(e.Round),
		stageparam:       stageparam,
		counter:          counter,
		damageOnly:       dmgOnly,
		skill:            sk,
	})
}

func part04SyntheticSkill(ovID, lv, boxType, ta int32, rate float64, _ bool) *CombatSkill {
	sumID, branchID, skillPos, _ := resolveDisplaySkillSpec(nil, ovID, lv)
	return &CombatSkill{
		OverviewID:   ovID,
		SkillLevel:   lv,
		SkillPos:     skillPos,
		SumID:        sumID,
		BranchID:     branchID,
		BoxType:      boxType,
		TargetAmount: ta,
		TotalRate:    rate,
		Rates:        []float64{1.0},
	}
}

func part04ScaleDR(dmg, pct int32) int32 {
	if dmg <= 0 || pct <= 0 {
		return dmg
	}
	if pct >= 100 {
		return 0
	}
	out := int32(int64(dmg) * int64(100-pct) / 100)
	if out < 1 {
		return 1
	}
	return out
}

func part04ScaleUp(dmg, pct int32) int32 {
	if dmg <= 0 || pct <= 0 {
		return dmg
	}
	return int32(int64(dmg) * int64(100+pct) / 100)
}

func part04CapDamageByPct(defender *CombatFighter, dmg, pct int32) int32 {
	if defender == nil || dmg <= 0 || pct <= 0 {
		return dmg
	}
	capAmt := int32(int64(defender.EffectiveMaxHP()) * int64(pct) / 100)
	if capAmt < 1 {
		capAmt = 1
	}
	if dmg > capAmt {
		return capAmt
	}
	return dmg
}

// part04DeflectCountFromRes 只消费真实偏斜事实 res.DeflectedUnits（按阵营+站位精确匹配）。
// 偏斜与必闪在线缆上同用 DmgType==2 (DmgTypeDodge)，内部由 TargetHit.IsDodged() 与 res.DeflectedUnits 区分；不得仅凭 DmgType==2 当作偏斜。
func part04DeflectCountFromRes(res *SkillExecutionResult, side UnitSide, pos int32) bool {
	if res == nil {
		return false
	}
	for _, du := range res.DeflectedUnits {
		if du.Side == side && du.Pos == pos {
			return true
		}
	}
	return false
}

func part04PulseCrit(e *CombatEngine, actor *CombatFighter, delta int32) {
	if e == nil || actor == nil || delta == 0 {
		return
	}
	state := e.part04RuntimeStateLocked()
	k := part04Key(e, actor)
	if prev := state.critPulsed[k]; prev != 0 {
		actor.Crit -= prev
	}
	actor.Crit += delta
	state.critPulsed[k] = delta
}

func part04RestoreCrit(e *CombatEngine, actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	state := e.part04RuntimeStateLocked()
	k := part04Key(e, actor)
	if prev := state.critPulsed[k]; prev != 0 {
		actor.Crit -= prev
		delete(state.critPulsed, k)
	}
}

var (
	part04RateByLv019701 = [...]float64{0.03, 0.03, 0.03, 0.05, 0.05, 0.05}
	part04RateByLv019802 = [...]int32{1, 1, 2, 2, 3, 3}
	part04StepByLv019802 = [...]int32{2, 3, 3, 3, 3, 4}
	part04CapByLv019802  = [...]int32{12, 18, 18, 18, 18, 24}
	part04ProbByLv021702 = [...]int32{50, 50, 75, 75, 100, 100}
	part04RateByLv040102 = [...]float64{0.795, 0.835, 0.875, 0.914, 0.994, 1.073}
	part04AmpByLv040301  = [...]float64{0.04, 0.04, 0.05, 0.05, 0.06, 0.06}
	part04AmpByLv040303  = [...]float64{0.07, 0.07, 0.085, 0.085, 0.105, 0.105}
	part04ProbByLv041102 = [...]int32{35, 40, 45, 50, 60, 70}
	part04RateByLv041202 = [...]float64{0.848, 0.933, 0.933, 0.933, 0.933, 1.102}
	part04CdByLv041202   = [...]int32{4, 4, 4, 3, 3, 3}
	part04ProbByLv041202 = [...]int32{40, 40, 50, 50, 60, 60}
	part04ProbByLv041212 = [...]int32{55, 55, 65, 65, 75, 75}
	part04BaseByLv041301 = [...]int32{5, 5, 7, 7, 10, 10}
	part04AtkByLv042101  = [...]float64{0.954, 1.008, 1.049, 1.097, 1.193, 1.288}
	part04DefByLv042101  = [...]float64{0.53, 0.557, 0.583, 0.61, 0.663, 0.716}
	part04ProbByLv042301 = [...]int32{50, 50, 55, 55, 65, 65, 75, 75}
	part04RateByLv042502 = [...]float64{1.06, 1.113, 1.166, 1.219, 1.325, 1.431}
	part04AtkByLv042603  = [...]float64{1.272, 1.336, 1.399, 1.463, 1.463, 1.526, 1.59, 1.717}
	part04HpByLv042603   = [...]float64{0.212, 0.223, 0.233, 0.244, 0.244, 0.254, 0.265, 0.286}
	part04ProbByLv042702 = [...]int32{30, 30, 40, 40, 50, 50}
	part04ProbByLv042704 = [...]int32{40, 40, 50, 50, 60, 60}
	part04P1ByLv043103   = [...]int32{65, 65, 75, 75, 85, 85}
	part04P2ByLv043103   = [...]int32{50, 50, 60, 60, 70, 70}
	part04P3ByLv043103   = [...]int32{40, 40, 50, 50, 60, 60}
	part04P1ByLv043111   = [...]int32{80, 80, 90, 90, 100, 100}
	part04P2ByLv043111   = [...]int32{65, 65, 75, 75, 85, 85}
	part04P3ByLv043111   = [...]int32{55, 55, 65, 65, 75, 75}
	part04RateByLv044101 = [...]float64{0.848, 0.890, 0.890, 0.975, 0.975, 1.102}
	part04AtkByLv044102  = [...]float64{0.636, 0.763, 0.890, 1.018, 1.145, 1.272}
	part04HpByLv044102   = [...]float64{0.191, 0.229, 0.267, 0.305, 0.343, 0.382}
	part04AddByLv044103  = [...]float64{0.424, 0.424, 0.530, 0.530, 0.636, 0.636}
	part04ProbByLv045101 = [...]int32{50, 50, 50, 70, 70, 70}
	part04DetByLv045103  = [...]float64{1.20, 1.20, 1.50, 1.50, 1.98, 1.98}
)

func part04LvIdx(sk *CombatSkill, n int) int {
	if sk == nil || sk.SkillLevel <= 1 {
		return 0
	}
	idx := int(sk.SkillLevel) - 1
	if idx >= n {
		return n - 1
	}
	return idx
}

func part04S019701Rule(pushAllies bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		CannotCrit: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			tgt := part04FirstLivingEnemy(e, actor, targets)
			if !isExtraAction && tgt != nil && part04AlliesHaveBuff(e, actor.Side) {
				if helper := part04PickAssistAlly(e, actor, "most-buffs"); helper != nil {
					part04RunAssistSlot1(e, helper, tgt, "part04:15019701:assist")
				}
				if pushAllies {
					push := part04RateByLv019701[part04LvIdx(sk, len(part04RateByLv019701))]
					for _, ally := range part04SortedLivingTeam(e, actor.Side) {
						e.addProceedingLocked(ally, float32(push))
					}
				}
			}
		},
	}
}

func part04S019702Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		CannotCrit: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			if s3 := actor.Skills[3]; s3 != nil && !s3.IsPassive && s3.CurrentCD == 0 {
				e.addProceedingLocked(actor, 0.25)
			}
		},
	}
}

func part04S019703Rule(stepAtk1000, maxCap int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		AllyFlatBonusDamage: func(_ *CombatEngine, actor, _, holder *CombatFighter, _, _ *CombatSkill) int32 {
			if actor == nil || holder == nil || actor == holder || holder.IsDead || !part03HasState(holder, 50197310) {
				return 0
			}
			steps := holder.EffectiveAtk() / 1000
			if steps <= 0 {
				return 0
			}
			bonus := steps * stepAtk1000
			if bonus > maxCap {
				bonus = maxCap
			}
			return bonus
		},
	}
}

func part04StripInfluencesLocked(e *CombatEngine, f *CombatFighter, infs ...int32) {
	if f == nil || len(f.Buffs) == 0 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	e.removeFighterBuffsLocked(f, "part04_strip_inf", func(b *CombatBuff) bool {
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil {
			for _, inf := range infs {
				if st.Influence == inf {
					return true
				}
			}
		}
		return false
	})
}

func part04S022002Rule(cdRounds int32, push10 bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				part04ResetSlotCDLocked(actor, 3, res)
			}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || castSk == nil || castSk.IsPassive {
				return
			}
			hasEnemy := false
			for _, t := range targets {
				if t != nil && t.Side != actor.Side {
					hasEnemy = true
					break
				}
			}
			if !hasEnemy {
				return
			}
			mhp := actor.EffectiveMaxHP()
			if mhp > 0 && int64(actor.HP)*1000 >= int64(mhp)*500 {
				part04ApplyBuffDirect(e, actor, actor, 50071310, 1, "part04:15022002:immortal")
			} else if mhp > 0 {
				if heal := int32(float64(mhp) * 0.12); heal > 0 {
					skillFullHealFighterLocked(e, actor, actor, heal, res)
				}
			}
		},
		AllyLethalPrevent: func(e *CombatEngine, target, _, holder *CombatFighter, _, _ *CombatSkill, dmg int32) bool {
			if e == nil || target == nil || holder == nil || holder == target || holder.IsDead || dmg <= 0 || dmg < target.HP {
				return false
			}
			state := e.part04RuntimeStateLocked()
			k := part04WaveKey(e, holder)
			if lastR, ok := state.allyLethalLastRound[k]; ok && e.Round-lastR < cdRounds {
				return false
			}
			state.allyLethalLastRound[k] = e.Round
			// BUG-SP-01 (I18nData_Xls_1.lua:2453-2562):
			// 「该技能仅在触发过自身「驱逐」的被动效果后可使用 1 次」——被动救人触发后解锁 1 次 S2 主动施放。
			holder.SPSurielS2Charges = 1
			part04StripInfluencesLocked(e, target, 5105, 5114)
			part04ApplyBuffDirect(e, holder, target, 50071310, 1, "part04:15022002:save")
			if push10 {
				e.addProceedingLocked(holder, 0.10)
			}
			return true
		},
	}
}

func part04S019803Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e == nil || actor == nil {
				return 1.0
			}
			cnt := e.part04RuntimeStateLocked().castCounts[part04Key(e, actor)]
			if cnt > 6 {
				cnt = 6
			}
			return 1.0 + 0.50*float64(cnt)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			if state.castCounts[k] < 6 {
				state.castCounts[k]++
			}
		},
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || defender == nil || defender.Rank < 4 || castSk == nil || castSk.IsPassive {
				return dmg
			}
			if pierce := skillAllResolvePiercePct(defender, castSk); pierce > 0 {
				def := defender.EffectiveDef()
				steps := def / 320
				pct := steps * 5
				if pct > 50 {
					pct = 50
				}
				return part04ScaleDR(dmg, pct)
			}
			return dmg
		},
		OnAttackedHit: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if defender == nil || defender.IsDead || defender.Rank < 2 {
				return
			}
			part04AdjustSlotCDLocked(defender, 2, -1, res)
		},
	}
}

func skillAllResolvePiercePct(defender *CombatFighter, sk *CombatSkill) float64 {
	if sk == nil {
		return 0
	}
	if p := t126SkillBasePiercePct(sk, 0); p > 0 {
		return p
	}
	_ = defender
	return 0
}

func part04S0215DefCapRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || defender == nil || castSk == nil || castSk.IsPassive {
				return dmg
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			pct := int32(60)
			if !state.firstHitTaken[k] {
				pct = 40
				state.firstHitTaken[k] = true
			}
			return part04CapDamageByPct(defender, dmg, pct)
		},
		OnAttackedHit: func(_ *CombatEngine, defender, _ *CombatFighter, _, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			spLailaRefreshCounterBonusEffectiveMaxHPLocked(defender, passiveSk)
		},
	}
}

func part04HitDeflectedOrEvadedLocked(e *CombatEngine, defender *CombatFighter, landed bool, res *SkillExecutionResult) bool {
	if e != nil && defender != nil && e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
		facts := e.skillFWLive.currentResult.HitFacts
		for i := len(facts) - 1; i >= 0; i-- {
			if facts[i].Target == defender.skillFWActor {
				return facts[i].Deflected || facts[i].Dodged
			}
		}
	}
	if !landed {
		return true
	}
	if res != nil && defender != nil {
		for _, d := range res.DeflectedUnits {
			if d.Side == defender.Side && d.Pos == defender.Position {
				return true
			}
		}
	}
	return false
}

func part04S021602Rule(rank6CritToo bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		ForceAdvantageElement: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) bool {
			return actor != nil && (part03HasState(actor, 50216310) || part04HasInfluence(actor, 5052))
		},
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, holder *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, landed bool, res *SkillExecutionResult) {
			if e == nil || holder == nil || holder.IsDead || defender == nil || attacker == nil || passiveSk == nil || !part04HitDeflectedOrEvadedLocked(e, defender, landed, res) {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04WaveKey(e, holder)
			last := state.deflectLastRound[k]
			if last == 0 || e.Round-last >= 3 {
				state.deflectLastRound[k] = e.Round
				dur := int32(1)
				if holder.Rank >= 6 || rank6CritToo {
					dur = 2
				}
				for _, ally := range part04SortedLivingTeam(e, holder.Side) {
					part04ApplyBuffDirect(e, holder, ally, 40102125, dur, "part04:15021602:cdmg")
					if holder.Rank >= 6 || rank6CritToo {
						part04ApplyBuffDirect(e, holder, ally, 50000009, dur, "part04:15021602:crit")
					}
				}
			}
			if !e.executingCounter && passiveSk.CurrentCD == 0 && attacker.Side != holder.Side && !attacker.IsDead && !t225HasControl(holder) {
				e.addProceedingLocked(holder, 0.20)
				if part04RunExtraSkill(e, holder, 2, passiveSk, attacker.Position, 3, true, false, "part04:15021602:counter") {
					cd := passiveSk.Cooldown
					if cd <= 0 {
						cd = 2
					}
					passiveSk.CurrentCD = cd
				}
			}
		},
	}
}

func part04S021613Rule(withSelfPierce bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		ForceAdvantageElement: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) bool {
			return true
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04GrantSiriusLightAllAlliesLocked(e, actor)
			if withSelfPierce {
				part04ApplyBuffDirect(e, actor, actor, 50216330, 2, "part04:15021614:pierce")
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || !target.IsDead || target.Side == actor.Side {
				return
			}
			raw := int32(float64(actor.EffectiveMaxHP()) * 0.30)
			if raw > 0 {
				skillFullHealFighterLocked(e, actor, actor, raw, res)
			}
		},
	}
}

func part04GrantSiriusLightAllAlliesLocked(e *CombatEngine, actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	for _, ally := range part04SortedLivingTeam(e, actor.Side) {
		part04ApplyBuffDirect(e, actor, ally, 50216310, 2, "part04:150216:sirius")
	}
}

func part04S021702Rule(pushPct float32, hitShield bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || !hitShield {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			state.attackedHits[k]++
			cnt := state.attackedHits[k]
			if cnt == 1 || (cnt-1)%4 == 0 {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					part04ApplyBuffDirect(e, defender, ally, 40502124, 2, "part04:15021713:dr")
				}
			}
			_ = attacker
			_ = passiveSk
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				e.addProceedingLocked(ally, pushPct)
			}
			idx := part04LvIdx(sk, len(part04ProbByLv021702))
			prob := part04ProbByLv021702[idx]
			if prob < 100 && !e.rollActiveBuffProbabilityLocked(actor, prob, "part04:15021702:prob", 0) {
				return
			}
			var others []*CombatFighter
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally != actor {
					others = append(others, ally)
				}
			}
			if len(others) == 0 {
				return
			}
			picked := others[e.rollUniformIndexLocked(actor, int32(len(others)), SkillFWRollAxisTargetSelection, "part04:15021702:pick", "part04:15021702", 0)]
			switch e.rollUniformIndexLocked(picked, 3, SkillFWRollAxisTrigger, "part04:15021702:kind", "part04:15021702", 1) {
			case 0:
				raw := int32(float64(picked.EffectiveMaxHP()) * 0.12)
				if raw > 0 {
					skillFullHealFighterLocked(e, actor, picked, raw, res)
				}
			case 1:
				part04ApplyBuffDirect(e, actor, picked, 40402154, 1, "part04:15021702:hot")
			default:
				shield := int32(float64(actor.EffectiveMaxHP()) * 0.15)
				if shield > 0 {
					e.applyBuffLocked(picked.Side, picked.Position, ShieldBuffSpec(40101143, 1, shield, "part04:15021702:shield"))
				}
			}
		},
	}
}

func part04Is217Rank3(actor *CombatFighter, sk *CombatSkill) bool {
	if sk != nil && (sk.OverviewID == 15021705 || sk.OverviewID == 15021706) {
		return true
	}
	return actor != nil && actor.Rank >= 3
}

func part04S021703Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if sk == nil || sk.OverviewID != 15021703 || actor.Rank < 3 {
				return
			}
			if part04DeflectCountFromRes(res, target.Side, target.Position) {
				return
			}
			part04ApplyDebuffWithResist(e, actor, target, 40403105, 1, 100, false, "part04:15021703:rank3:defdn")
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			rank3 := part04Is217Rank3(actor, sk)
			if rank3 && sk != nil && (sk.OverviewID == 15021705 || sk.OverviewID == 15021706) {
				for _, enemy := range targets {
					if enemy == nil || enemy.IsDead || enemy.Side == actor.Side {
						continue
					}
					if part04DeflectCountFromRes(res, enemy.Side, enemy.Position) || part03HasState(enemy, 50000033) {
						continue
					}
					part04ApplyDebuffWithResist(e, actor, enemy, 50000033, 1, 100, false, "part04:15021705:rank3:defdn")
				}
			}
			if isExtraAction {
				return
			}
			tgt := part04FirstLivingEnemy(e, actor, targets)
			if tgt == nil {
				return
			}
			want := 1
			if rank3 {
				want = 2
			}
			var cands []*CombatFighter
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally != actor && part04CanAct(ally) {
					cands = append(cands, ally)
				}
			}
			// Selection sort top `want` by EffectiveAtk descending.
			for i := 0; i < len(cands) && i < want; i++ {
				bestIdx := i
				bestAtk := cands[i].EffectiveAtk()
				for j := i + 1; j < len(cands); j++ {
					if a := cands[j].EffectiveAtk(); a > bestAtk {
						bestIdx = j
						bestAtk = a
					}
				}
				cands[i], cands[bestIdx] = cands[bestIdx], cands[i]
				if part04RunAssistSlot1(e, cands[i], tgt, "part04:15021703:add"+itoa32(int32(i+1))) {
					e.t82NoteExtraAttackLocked(cands[i])
				}
			}
		},
	}
}

func part04S022003Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			hasImmortal := false
			allies := part04SortedLivingTeam(e, actor.Side)
			for _, ally := range allies {
				if part04HasInfluence(ally, 5004) {
					hasImmortal = true
					break
				}
			}
			if !hasImmortal {
				return
			}
			cleanseCnt := 1
			if actor.Rank >= 3 {
				cleanseCnt = -1
			}
			for _, ally := range allies {
				e.removeFighterBuffsByTypeLocked(ally, 2, cleanseCnt)
				if actor.Rank >= 5 && part04HasInfluence(ally, 5003) {
					part04ExtendAllBuffsLocked(ally, 1)
				} else {
					part04ApplyBuffDirect(e, actor, ally, 50000371, 2, "part04:15022003:immune")
				}
			}
		},
	}
}

func part04S022103Rule(withPush, withCap bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !withCap || ignoreDR || dmg <= 0 || defender == nil || castSk == nil || castSk.IsPassive {
				return dmg
			}
			if !e.part04RuntimeStateLocked().turnStarted[part04Key(e, defender)] {
				return part04CapDamageByPct(defender, dmg, 70)
			}
			return dmg
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			allies := part04SortedLivingTeam(e, actor.Side)
			anyLow := false
			for _, ally := range allies {
				mhp := ally.EffectiveMaxHP()
				if mhp > 0 && int64(ally.HP)*2 < int64(mhp) {
					anyLow = true
					break
				}
			}
			if anyLow {
				for _, ally := range allies {
					part04ApplyBuffDirect(e, actor, ally, 40402154, 2, "part04:15022103:hot")
					if withPush {
						e.addProceedingLocked(ally, 0.20)
					}
				}
			}
		},
	}
}

func part04S022203Rule(cannotCounter bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		CannotBeCounter: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return cannotCounter },
		// 原文：「清除全体敌方目标 2 个增益状态后，有 85%/85%/90%/90%/100%/100% 概率对全体敌方目标
		// 造成〈时序封锁〉状态，持续 2 回合，对全体敌方目标造成伤害，其后…造成〈束缚〉状态」。
		// 在伤害前先驱散 2 增益再挂〈时序封锁〉(50222310)，确保击杀前已封锁亡语/保命被动。
		PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			probs := [6]int32{85, 85, 90, 90, 100, 100}
			idx := int(sk.SkillLevel) - 1
			if idx < 0 {
				idx = 0
			} else if idx >= len(probs) {
				idx = len(probs) - 1
			}
			prob := probs[idx]
			appliedAny := false
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if foe == nil || foe.IsDead {
					continue
				}
				e.ExecuteHostileDispelWithResistLocked(actor, foe, sk, 2, "part04:15022203:dispel")
				if part04ApplyDebuffWithResist(e, actor, foe, 50222310, 2, prob, false, "part04:15022203:timelock") {
					appliedAny = true
				}
			}
			e.part04RuntimeStateLocked().rimariTimeLockApplied[part04Key(e, actor)] = appliedAny
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			key := part04Key(e, actor)
			st := e.part04RuntimeStateLocked()
			hasTimeLock := st.rimariTimeLockApplied[key]
			delete(st.rimariTimeLockApplied, key)
			debuffPts := int32(0)
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if foe == nil || foe.IsDead {
					continue
				}
				if part04HasInfluence(foe, 5114) {
					hasTimeLock = true
				}
				d := part04CountBuffsByType(foe, 2)
				if d > 3 {
					d = 3
				}
				debuffPts += d
			}
			if hasTimeLock {
				push := 0.50 + 0.08*float64(debuffPts)
				e.addProceedingLocked(actor, float32(push))
			}
		},
	}
}

func part04S040103Rule(withSplash bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return 200 },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if !withSplash || e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			// HERO-P1-25b: 莱莎 EW+10..+30（15400112..14）偏斜时不得触发溅射追伤。
			if stHA := e.heroAuditState.Load(); stHA != nil && stHA.lastHitDeflected {
				return
			}
			raw := float64(actor.EffectiveAtk()) * 0.424
			dmg := skillFullMitigatedRawDamage(raw, target.EffectiveDef(), 0.70)
			if dmg > 0 {
				skillFullDealBonusDamageLocked(e, actor, target, dmg, res)
			}
		},
	}
}

func part04S0403SpendRule(perCP []float64, critBonus int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return critBonus },
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			spent := actor.CP
			if spent < 0 {
				spent = 0
			}
			state.castCounts[k] = spent
			actor.CP = 0
		},
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, _ bool) float64 {
			if e == nil || actor == nil || sk == nil {
				return 1.0
			}
			spent := e.part04RuntimeStateLocked().castCounts[part04Key(e, actor)]
			if spent <= 0 {
				return 1.0
			}
			coef := perCP[part04LvIdx(sk, len(perCP))]
			return 1.0 + float64(spent)*coef
		},
	}
}

func part04S0403SupportCPRule(perAllyCP, killCP int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || perAllyCP <= 0 {
				return
			}
			others := int32(0)
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally != actor {
					others++
				}
			}
			if others > 0 {
				e.t35AddCPLocked(actor, others*perAllyCP)
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && killCP > 0 && actor != nil && !actor.IsDead && target != nil && target.IsDead && target.Side != actor.Side {
				e.t35AddCPLocked(actor, killCP)
			}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, _ []*CombatFighter, directKills int, _ bool, _ *SkillExecutionResult) {
			if e == nil || killCP <= 0 || actor == nil || actor.IsDead || castSk == nil || passiveSk == nil {
				return
			}
			if castSk.OverviewID == passiveSk.OverviewID || castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 || directKills <= 0 {
				return
			}
			e.t35AddCPLocked(actor, killCP)
		},
	}
}

func part04ResHasHealFor(res *SkillExecutionResult, target *CombatFighter) bool {
	if res == nil || target == nil {
		return false
	}
	for _, h := range res.TargetHits {
		if h.DmgType == 5 && h.Side == target.Side && h.PosIndex == target.Position && h.DamageValue > 0 {
			return true
		}
	}
	return false
}

func part04HasCurrentCastInfluenceBuff(e *CombatEngine, target *CombatFighter, wantInf int32) bool {
	if e == nil || target == nil {
		return false
	}
	mgr := config.GetConfigManager()
	actID := e.currentActionIdentityLocked()
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 || b.Application.Action != actID {
			continue
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Influence == wantInf {
				return true
			}
		}
	}
	return false
}

func part04S042412Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, a *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if a == nil {
				return
			}
			part04ResetSlotCDLocked(a, 3, res)
			if e == nil || a.IsDead {
				return
			}
			if !part04ResHasHealFor(res, a) {
				raw := int32(float64(a.EffectiveAtk()) * 0.25)
				if raw > 0 {
					skillFullHealFighterLocked(e, a, a, raw, res)
				}
			}
			if !part04HasCurrentCastInfluenceBuff(e, a, 1) {
				part04ApplyBuffDirect(e, a, a, 40102124, 2, "part04:15402412:atk")
			}
		},
	}
}

func part04ShieldStateIDForSkill(ovID, lv int32) int32 {
	for _, sp := range ActiveBuffSpecsForSkill(ovID, lv) {
		if sp.ItemShowID == 50999701 && sp.StateID > 0 {
			return sp.StateID
		}
	}
	return 40101143
}

func part04S042604Rule() SkillFullModifierRule {
	base := part04S042603Rule()
	base.PostCastPreSnapshot = func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
		if e == nil || actor == nil || actor.IsDead || sk == nil {
			return
		}
		amt := int32(float64(actor.EffectiveMaxHP()) * 0.20)
		if amt <= 0 {
			return
		}
		stID := part04ShieldStateIDForSkill(sk.OverviewID, sk.SkillLevel)
		for _, ally := range part04SortedLivingTeam(e, actor.Side) {
			e.applyBuffLocked(ally.Side, ally.Position, ShieldBuffSpec(stID, 2, amt, "part04:15402604:shield"))
		}
	}
	return base
}

func part04RemoveBuffStateLocked(f *CombatFighter, stateID int32) {
	removeBuffStateLocked(f, stateID)
}

func part04RemoveBuffsByInfluenceLocked(e *CombatEngine, f *CombatFighter, inf int32) {
	if f == nil || len(f.Buffs) == 0 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	e.removeFighterBuffsLocked(f, "part04_remove_inf", func(b *CombatBuff) bool {
		if b.Duration <= 0 {
			return false
		}
		st, ok := mgr.GetBuffState(b.StateID)
		return ok && st != nil && st.Influence == inf
	})
}

func part04TriggerS040102Hit(e *CombatEngine, holder, attacker *CombatFighter, passiveSk *CombatSkill) {
	if e == nil || holder == nil || holder.IsDead || passiveSk == nil {
		return
	}
	// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-04: 面对多目标 AoE 攻击时，莱莎 S2 (15400102)
	// 受击 +20 CP 每次敌方技能施放最多触发 1 次（按 castSeq 跟踪，防 4 目标 AoE 一次涨 +80 CP）。
	if !e.heroAuditClaimCastTriggerLocked(holder, "ryza_15400102") {
		return
	}
	e.t35AddCPLocked(holder, 20)
	if holder.CP >= 100 {
		// HERO-P2-09: 在反击/追击排空（t35Draining）期间满 100 能量不得吞掉追击，挂起待排空后立刻补放。
		if e.t35Draining {
			pending := e.heroAuditStateLocked().ryzaPendingChase
			ref := e.heroAuditActorRefLocked(holder)
			if !pending[ref] {
				e.tracePendingChase(ref)
			}
			pending[ref] = true
			return
		}
		if foes := e.t47LivingFoesLocked(holder); len(foes) > 0 {
			rate := part04RateByLv040102[part04LvIdx(passiveSk, len(part04RateByLv040102))]
			syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, -1, rate, holder.Side == SideEnemy)
			tPos := foes[0].Position
			if attacker != nil && !attacker.IsDead && attacker.Side != holder.Side {
				tPos = attacker.Position
			}
			part04RunExtraSkill(e, holder, 2, syn, tPos, 4, false, false, "part04:15400102:alch")
		}
	}
}

func part04SelfDestructRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			wasAlive := !actor.IsDead
			actor.HP = 0
			actor.IsDead = true
			counted := e.registerKillLocked(actor, wasAlive)
			stillDead := e.finishDeathLocked(actor, wasAlive, counted)
			if stillDead && res != nil {
				res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: actor.Side, Pos: actor.Position})
				res.AllEnemiesDead = e.checkVictoryLocked()
			}
		},
	}
}

func part04S902404Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.20 },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || e.t35Draining || actor == nil || actor.IsDead || sk == nil || target == nil || target.IsDead || target.HP <= 0 || target.Side == actor.Side {
				return
			}
			mhp := target.EffectiveMaxHP()
			if mhp <= 0 || int64(target.HP)*2 >= int64(mhp) {
				return
			}
			if tgt := phase3bS04PickSlot1Enemy(e, actor, []*CombatFighter{target}); tgt != nil {
				part04RunExtraSkill(e, actor, 1, sk, tgt.Position, 4, false, false, "part04:"+itoa32(sk.OverviewID)+":blackflame")
			}
		},
	}
}

func part04Cap24MaxHPRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || defender == nil || castSk == nil || castSk.IsPassive {
				return dmg
			}
			return part04CapDamageByPct(defender, dmg, 24)
		},
	}
}

func part04OnHitSelfPush5Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead {
				e.addProceedingLocked(defender, 0.05)
			}
		},
	}
}

// D1-09: 15980442 / 15980443 攻击时若存在电磁目标的全体增益驱散已迁至伤害前 bossAuditHolderPreCastDispelLocked。
func part04S980442Rule(hitRateBonus int32) SkillFullModifierRule {
	return part04ElemAffinityPassiveRule(1, 2, 3, hitRateBonus, false)
}

func part04S981666Rule(accBonus int32) SkillFullModifierRule {
	r := part04ElemAffinityPassiveRule(3, 1, 2, accBonus, false)
	r.HolderPostCastPreSnapshot = func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
		if e == nil || isExtraAction || e.t35Draining || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive {
			return
		}
		// 原文：「使用『深渊震荡』攻击时，若目标为苍晶属性，则追加使用 1 次『深渊震荡』」
		if castSk.OverviewID < 15981611 || castSk.OverviewID > 15981617 {
			return
		}
		var crystalFoe *CombatFighter
		for _, t := range targets {
			if t != nil && t.Side != actor.Side && t.Element == 2 {
				crystalFoe = t
				break
			}
		}
		if crystalFoe == nil {
			return
		}
		tgt := crystalFoe
		if tgt.IsDead || tgt.HP <= 0 {
			tgt = part04FirstLivingEnemy(e, actor, targets)
		}
		if tgt != nil {
			part04RunExtraSkill(e, actor, 1, castSk, tgt.Position, 4, false, false, "part04:15981666:abyss")
		}
	}
	return r
}

func part04S041103Rule(hasDef, isEW bool, firstTurnDR int32) SkillFullModifierRule {
	// HERO-P0-09: 鹿目圆 EW 行动前 12%/30% 减伤已并入 t299ReductionPctLocked 共享 max-DR 池
	//（由 heroAuditMadokaDRPctLocked 驱动，首次行动在 heroAuditOnActorTurnStartLocked 正确置位）。
	_, _, _ = hasDef, isEW, firstTurnDR
	return SkillFullModifierRule{}
}

func part04S041202Rule(threshold int32, probs []int32, trueDmg int32) SkillFullModifierRule {
	// HERO-P0-11 & HERO-P2-07b:
	// - 自身技能施放计数触发〈绝对秩序〉移至 heroAuditHomuraOnHolderCastLocked（所有主动技能均计数）；
	// - 反击冷却按完整大回合 currentCycleRoundLocked 计，非单单位 e.Round；
	// - 全体 CD+1 补齐状态抵抗检定（抵抗时下发 PseudoBuffEffectResist）。
	_ = threshold
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || passiveSk == nil || e.executingCounter {
				return
			}
			foes := e.t47LivingFoesLocked(defender)
			if len(foes) == 0 {
				return
			}
			tPos := foes[0].Position
			if !attacker.IsDead && attacker.Side != defender.Side {
				tPos = attacker.Position
			}
			idx := part04LvIdx(passiveSk, len(part04CdByLv041202))
			cd := part04CdByLv041202[idx]
			curCyc := e.currentCycleRoundLocked()
			stHA := e.heroAuditStateLocked()
			ref := e.heroAuditActorRefLocked(defender)
			if last, ok := stHA.homuraCounterLastCyc[ref]; ok && curCyc-last < cd {
				return
			}
			stHA.homuraCounterLastCyc[ref] = curCyc
			rate := part04RateByLv041202[idx]
			syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, -1, rate, defender.Side == SideEnemy)
			part04RunExtraSkill(e, defender, 2, syn, tPos, 4, true, false, "part04:15401202:boom")
		},
		// BUG-WIRE-05: 晓美焰反击附带的全体延 CD、抵抗浮字与 1200 附加真伤必须在反击自身 extra stage 内结算，
		// 绝不可回写到外层父 MAIN res（否则外层先播扣完真伤的血量，随后反击 stage 播快照旧血量导致客户端回滚）。
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, extraRes *SkillExecutionResult) {
			if e == nil || actor == nil || sk == nil || !isExtraAction {
				return
			}
			idx := part04LvIdx(sk, len(probs))
			prob := probs[idx]
			for i, foe := range e.t47LivingFoesLocked(actor) {
				if e.rollActiveBuffProbabilityLocked(foe, prob, "part04:15401202:cd", uint16(i)) {
					if e.stateResistBlockLocked(actor, foe, resistGateSpec{LegacyHostile: true}, "part04:15401202:cd-res", uint16(i)) == resistNotBlocked {
						part04ExtendAllCDsLocked(e, foe, 1)
					} else {
						e.queueBuffEffectLocked(buffEffectWire{
							Side:     string(foe.Side),
							Pos:      foe.Position,
							EffectID: PseudoBuffEffectResist,
						})
					}
				}
				if trueDmg > 0 {
					skillFullDealBonusDamageLocked(e, actor, foe, trueDmg, extraRes)
				}
			}
		},
	}
}

func part04S041403Rule(elecAmp, diffCoef float64) SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element == 3 {
				return 1.0 + elecAmp
			}
			return 1.0
		},
		DefPierce: func(_ *CombatEngine, actor, target *CombatFighter, _ *CombatSkill) float64 {
			if actor == nil || target == nil {
				return 0
			}
			diff := actor.EffectiveAtk() - target.EffectiveAtk()
			if diff <= 0 {
				return 0
			}
			p := float64(diff) * diffCoef
			if p > 1.0 {
				p = 1.0
			}
			return p
		},
	}
}

func part04S042103Rule(allyMode string) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				part04ApplyBuffDirect(e, actor, actor, 40102124, 2, "part04:154021:pre-atk")
			}
		},
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e == nil || actor == nil {
				return 1.0
			}
			cnt := len(e.t47LivingFoesLocked(actor))
			return 1.0 + 0.10*float64(cnt)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || allyMode == "" {
				return
			}
			switch allyMode {
			case "highest":
				var best *CombatFighter
				var bestAtk int32
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally == actor {
						continue
					}
					if a := ally.EffectiveAtk(); best == nil || a > bestAtk {
						best = ally
						bestAtk = a
					}
				}
				if best != nil {
					part04ApplyBuffDirect(e, actor, best, 40102124, 2, "part04:15402111:atk")
				}
			case "all-other":
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally != actor {
						part04ApplyBuffDirect(e, actor, ally, 40102124, 2, "part04:15402113:atk")
					}
				}
			}
		},
	}
}

func part04S042203Rule(withPreSpd, coreBreak bool, extraAmp float64) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				part04ApplyBuffDirect(e, actor, actor, 40102124, 2, "part04:154022:pre-atk")
				if withPreSpd {
					part04ApplyBuffDirect(e, actor, actor, 40102114, 2, "part04:154022:pre-spd")
				}
			}
		},
		HolderDamageAmp: func(e *CombatEngine, _, _ *CombatFighter, _, _ *CombatSkill, _ bool) float64 {
			if extraAmp > 0 && e != nil && (e.t35Draining || e.executingCounter) {
				return 1.0 + extraAmp
			}
			return 1.0
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || !target.IsDead || target.Side == actor.Side {
				return
			}
			part04ExtendAllBuffsLocked(actor, 1)
			if coreBreak {
				target.T114CoreBroken = true
			}
		},
	}
}

func part04S042302Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || passiveSk == nil || e.executingCounter {
				return
			}
			if castSk == nil || castSk.BoxType != 1 || defender.CP < 100 {
				return
			}
			defender.CP -= 100
			if defender.CP < 0 {
				defender.CP = 0
			}
			e.part04RuntimeStateLocked().counter100CP[part04Key(e, defender)] = true
			part04RunExtraSkill(e, defender, 2, passiveSk, attacker.Position, 3, true, false, "part04:15402302:counter")
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.Side == actor.Side {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			if !state.counter100CP[k] {
				return
			}
			delete(state.counter100CP, k)
			e.removeFighterBuffsByTypeLocked(target, 1, 2)
			part04ApplyDebuffWithResist(e, actor, target, 50000065, 2, 100, false, "part04:15402302:hitdn")
		},
	}
}

func part04S042502Rule(hasDispel bool, extraAmp float64) SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(e *CombatEngine, _ *CombatFighter, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if extraAmp > 0 && e != nil && e.t35Draining {
				return 1.0 + extraAmp
			}
			return 1.0
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, dealtDmg int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || passiveSk == nil || e.executingCounter {
				return
			}
			mhp := defender.EffectiveMaxHP()
			if mhp > 0 && int64(dealtDmg)*100 > int64(mhp)*60 {
				rate := part04RateByLv042502[part04LvIdx(passiveSk, len(part04RateByLv042502))]
				syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, 1, rate, defender.Side == SideEnemy)
				part04RunExtraSkill(e, defender, 2, syn, attacker.Position, 3, true, false, "part04:15402502:counter")
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if hasDispel && e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				e.removeFighterBuffsByTypeLocked(target, 1, 1)
			}
		},
	}
}

func part04S042602Rule(cleanseCnt, maxPerWindow int32, withHoT, reduceS3 bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, holder *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || holder == nil || holder.IsDead || defender == nil || passiveSk == nil {
				return
			}
			hasDot := false
			for _, ally := range part04SortedLivingTeam(e, holder.Side) {
				if part04HasInfluence(ally, 10001) || part04HasInfluence(ally, 10002) || part04HasInfluence(ally, 10003) {
					hasDot = true
					break
				}
			}
			if !hasDot {
				return
			}
			cd := int32(3)
			if passiveSk.SkillLevel >= 2 {
				cd = 2
			}
			winMax := maxPerWindow
			if passiveSk.SkillLevel >= 2 {
				winMax = 1
			}
			state := e.part04RuntimeStateLocked()
			k := part04WaveKey(e, holder)
			last := state.s2ThrottleRound[k]
			if last == 0 || e.Round-last >= cd {
				state.s2ThrottleRound[k] = e.Round
				state.s2ThrottleCount[k] = 0
			}
			if state.s2ThrottleCount[k] >= winMax {
				return
			}
			state.s2ThrottleCount[k]++
			for _, ally := range part04SortedLivingTeam(e, holder.Side) {
				e.removeFighterBuffsByTypeLocked(ally, 2, int(cleanseCnt))
			}
			part04ApplyBuffDirect(e, holder, holder, 50426200, 2, "part04:15402602:bal")
			if withHoT {
				part04ApplyBuffDirect(e, holder, holder, 40402154, 2, "part04:15402613:hot")
			}
			if reduceS3 {
				part04AdjustSlotCDLocked(holder, 3, -1, res)
			}
			_ = attacker
		},
	}
}

func part04S042603Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		OverridePower: func(_ *CombatEngine, actor, _ *CombatFighter, sk *CombatSkill, _ float64) (float64, float64, bool) {
			if actor == nil || sk == nil {
				return 0, 1, false
			}
			idx := part04LvIdx(sk, len(part04AtkByLv042603))
			pwr := float64(actor.EffectiveAtk())*part04AtkByLv042603[idx] + float64(actor.EffectiveMaxHP())*part04HpByLv042603[idx]
			return pwr, 1.0, true
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if !e.modePolicy().IsPVP {
				part04ApplyDebuffWithResist(e, actor, target, 40403105, 2, 100, true, "part04:15402603:irres-defdn")
			}
		},
	}
}

func part04S043103Rule(p1, p2, p3 []int32, resetS2 bool) SkillFullModifierRule {
	pool1 := []int32{50000017, 50000291, 50000081, 50000033, 50000065, 50000271}
	pool2 := []int32{50000231, 50000211, 50000201, 50080320, 50000221}
	return SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || sk == nil {
				return
			}
			idx := part04LvIdx(sk, len(p1))
			if e.rollActiveBuffProbabilityLocked(target, p1[idx], "part04:15403103:r1:prob", 0) {
				st := pool1[e.rollUniformIndexLocked(target, int32(len(pool1)), SkillFWRollAxisTrigger, "part04:15403103:r1:state", "part04:15403103", 0)]
				part04ApplyDebuffWithResist(e, actor, target, st, 2, 100, false, "part04:15403103:r1")
			}
			if e.rollActiveBuffProbabilityLocked(target, p2[idx], "part04:15403103:r2:prob", 1) {
				st := pool1[e.rollUniformIndexLocked(target, int32(len(pool1)), SkillFWRollAxisTrigger, "part04:15403103:r2:state", "part04:15403103", 1)]
				part04ApplyDebuffWithResist(e, actor, target, st, 2, 100, false, "part04:15403103:r2")
			}
			if e.rollActiveBuffProbabilityLocked(target, p3[idx], "part04:15403103:r3:prob", 2) {
				st := pool2[e.rollUniformIndexLocked(target, int32(len(pool2)), SkillFWRollAxisTrigger, "part04:15403103:r3:state", "part04:15403103", 2)]
				part04ApplyDebuffWithResist(e, actor, target, st, 1, 100, false, "part04:15403103:r3")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if resetS2 && e != nil && actor != nil && !actor.IsDead {
				part04ResetSlotCDLocked(actor, 2, res)
			}
		},
	}
}

func part04CoralApplyMark(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, res *SkillExecutionResult, attempts int) {
	if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side {
		return
	}
	var markSk *CombatSkill
	cleanse := false
	for _, slot := range skillFullSortedSkillSlots(actor) {
		s := actor.Skills[slot]
		if s != nil && s.OverviewID >= 15404102 && s.OverviewID <= 15404114 && s.BoxType == 0 {
			markSk = s
			cleanse = s.OverviewID >= 15404112
			break
		}
	}
	if markSk == nil {
		return
	}
	for a := 0; a < attempts; a++ {
		if target.IsDead {
			return
		}
		var hasI, hasII, hasIII bool
		for _, b := range target.Buffs {
			if b == nil {
				continue
			}
			switch b.StateID {
			case 50441231:
				hasI = true
			case 50441232:
				hasII = true
			case 50441233:
				hasIII = true
			}
		}
		switch {
		case hasIII:
			// Already III -> detonate!
		case hasII:
			part04RemoveBuffStateLocked(target, 50441232)
			part04ApplyBuffDirect(e, actor, target, 50441233, 99, "part04:154041:m3")
			hasIII = true
		case hasI:
			part04RemoveBuffStateLocked(target, 50441231)
			part04ApplyBuffDirect(e, actor, target, 50441232, 99, "part04:154041:m2")
		default:
			part04ApplyBuffDirect(e, actor, target, 50441231, 99, "part04:154041:m1")
		}
		if hasIII {
			part04RemoveBuffStateLocked(target, 50441233)
			if cleanse {
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					e.removeFighterBuffsByTypeLocked(ally, 2, 1)
				}
			}
			idx := part04LvIdx(markSk, len(part04AtkByLv044102))
			tMax := target.EffectiveMaxHP()
			if tMax > 30000 {
				tMax = 30000
			}
			raw := float64(actor.EffectiveAtk())*part04AtkByLv044102[idx] + float64(tMax)*part04HpByLv044102[idx]
			dmg := skillFullMitigatedRawDamage(raw, target.EffectiveDef(), 0.70)
			if dmg > 0 {
				skillFullDealBonusDamageLocked(e, actor, target, dmg, res)
			}
		}
	}
	_ = sk
}

func part04CoralHitCount(actor *CombatFighter, sk *CombatSkill, isExtra bool) int {
	if !isExtra && sk != nil && (sk.OverviewID == 15404103 || sk.OverviewID == 15404104) {
		for _, slot := range skillFullSortedSkillSlots(actor) {
			if s := actor.Skills[slot]; s != nil && s.OverviewID == 15404114 {
				return 2
			}
		}
	}
	return 1
}

func part04S044103Rule(alwaysFirst bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		CannotCrit: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side || sk == nil {
				return
			}
			deflected := part04DeflectCountFromRes(res, target.Side, target.Position)
			if stHA := e.heroAuditState.Load(); stHA != nil && stHA.lastHitDeflected {
				deflected = true
			}
			isExtra := e.t35Draining
			idx := part04LvIdx(sk, len(part04AddByLv044103))
			coef := part04AddByLv044103[idx]
			if !isExtra && !target.IsDead {
				if alwaysFirst {
					dmg := skillFullMitigatedRawDamage(float64(actor.EffectiveAtk())*coef, target.EffectiveDef(), 0.70)
					if dmg > 0 {
						skillFullDealBonusDamageLocked(e, actor, target, dmg, res)
					}
				}
				if deflected && !target.IsDead {
					dmg := skillFullMitigatedRawDamage(float64(actor.EffectiveAtk())*coef, target.EffectiveDef(), 0.70)
					if dmg > 0 {
						skillFullDealBonusDamageLocked(e, actor, target, dmg, res)
					}
				}
			}
			if !deflected {
				part04CoralApplyMark(e, actor, target, sk, res, part04CoralHitCount(actor, sk, isExtra))
			}
			if deflected && !isExtra && !target.IsDead {
				syn := part04SyntheticSkill(sk.OverviewID, sk.SkillLevel, 1, 1, 1.272, actor.Side == SideEnemy)
				part04RunExtraSkill(e, actor, 3, syn, target.Position, 4, true, false, "part04:15404103:follow")
			}
		},
	}
}

func part04DetonateShockLocked(e *CombatEngine, actor, target *CombatFighter, factor float64, res *SkillExecutionResult) (int, int32) {
	if e == nil || actor == nil || target == nil || target.IsDead || factor <= 0 {
		return 0, 0
	}
	mgr := config.GetConfigManager()
	isShock := func(stateID int32) bool {
		if stateID == 50000331 || stateID == 50451110 {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(stateID); ok && st != nil && st.Influence == 10002 {
				return true
			}
		}
		return false
	}
	cnt := 0
	for _, b := range target.Buffs {
		if b != nil && b.Duration > 0 && isShock(b.StateID) {
			cnt++
		}
	}
	if cnt == 0 {
		return 0, 0
	}
	dealt := skillFullDetonateDOTLocked(e, actor, target, isShock, -1, factor, res)
	return cnt, dealt
}

func part04S045102Rule(_ int, _ bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return -500 },
	}
}

func part04S045103Rule(withOtherShield bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				e.removeFighterBuffsByTypeLocked(actor, 2, 2)
			}
		},
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return -500 },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side || sk == nil {
				return
			}
			hadShock := part04HasInfluence(target, 10002)
			if withOtherShield && hadShock {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					if foe != target {
						part04ApplyDebuffWithResist(e, actor, foe, 50451110, 2, 100, false, "part04:15405104:spread")
					}
				}
				if bs := BuffSpecFromConfig(40500001, 1); bs != nil {
					bs.Uses = 1
					bs.SourceSide = actor.Side
					bs.SourcePos = actor.Position
					bs.Label = "part04:15405104:hitinv"
					e.applyBuffLocked(actor.Side, actor.Position, bs)
				}
			}
			if !target.IsDead {
				factor := part04DetByLv045103[part04LvIdx(sk, len(part04DetByLv045103))]
				part04DetonateShockLocked(e, actor, target, factor, res)
			}
			if target.IsDead {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					part04ApplyDebuffWithResist(e, actor, foe, 50451110, 2, 100, false, "part04:15405103:kill")
				}
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					e.addProceedingLocked(ally, 0.25)
				}
			}
		},
	}
}

func part04S045211Rule(forceAdv, killCD bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		ForceAdvantageElement: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) bool {
			return forceAdv
		},
		// Conditional 40% + 20%*otherDebuffedAllies DEF pierce is already computed
		// authoritatively by t126PiercedDefForTargetLocked (skillfw_live_effects.go:368);
		// omitting DefPierce here prevents double-stacking pierce.
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if killCD && e != nil && actor != nil && !actor.IsDead && target != nil && target.IsDead && target.Side != actor.Side {
				part04AdjustSlotCDLocked(actor, 3, -1, res)
			}
		},
	}
}

var part04HealByLv045302 = [...]float64{0.10, 0.10, 0.15, 0.15, 0.15, 0.15}

func part04S045302Rule(withHot, unconditionalBuffs, extendSelf bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := e.part02RuntimeStateLocked()
			st.mod111PreSeq[t35ActorRefForEngineLocked(e, actor)] = e.buffApplySeq
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			st := e.part02RuntimeStateLocked()
			ref := t35ActorRefForEngineLocked(e, actor)
			preSeq := st.mod111PreSeq[ref]
			delete(st.mod111PreSeq, ref)
			// Strip any unconditional Desc2 self ATK/DEF/HOT buffs stamped by active_buffs.go before applying team effects.
			e.removeFighterBuffsLocked(actor, "part04:15405302:strip", func(b *CombatBuff) bool {
				return b.Application.Seq > preSeq && (b.StateID == 50000001 || b.StateID == 50000005 || b.StateID == 40102124 || b.StateID == 40102134 || b.StateID == 40402154)
			})
			healRatio := part04HealByLv045302[part04LvIdx(sk, len(part04HealByLv045302))]
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if withHot {
					part04ApplyBuffDirect(e, actor, ally, 40402154, 1, "part04:15405302:hot")
				}
				mhp := ally.EffectiveMaxHP()
				if mhp > 0 {
					if rawHeal := int32(math.Round(float64(mhp) * healRatio)); rawHeal > 0 {
						skillFullHealFighterLocked(e, actor, ally, rawHeal, res)
					}
				}
				if unconditionalBuffs {
					part04ApplyBuffDirect(e, actor, ally, 40102124, 1, "part04:15405314:atk")
					part04ApplyBuffDirect(e, actor, ally, 40102134, 1, "part04:15405314:def")
				} else if mhp > 0 {
					if int64(ally.HP)*2 >= int64(mhp) {
						part04ApplyBuffDirect(e, actor, ally, 40102124, 1, "part04:15405302:atk")
					}
					if int64(ally.HP)*2 <= int64(mhp) {
						part04ApplyBuffDirect(e, actor, ally, 40102134, 1, "part04:15405302:def")
					}
				}
			}
			if extendSelf {
				part04ExtendAllBuffsLocked(actor, 1)
			}
		},
	}
}

func part04S045303Rule(cannotCounter bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		CannotBeCounter: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return cannotCounter },
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			e.part04RuntimeStateLocked().castCounts[part04Key(e, actor)] = int32(len(e.t47LivingFoesLocked(actor)))
			_ = targets
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			cnt := e.part04RuntimeStateLocked().castCounts[part04Key(e, actor)]
			switch {
			case cnt == 4:
				e.removeFighterBuffsByTypeLocked(target, 1, 1)
				part04ApplyDebuffWithResist(e, actor, target, 40901302, 1, 100, false, "part04:15405303:c4")
			case cnt > 1:
				e.removeFighterBuffsByTypeLocked(target, 1, 1)
				part04ApplyDebuffWithResist(e, actor, target, 40901302, 2, 100, false, "part04:15405303:c23")
			case cnt == 1:
				e.removeFighterBuffsByTypeLocked(target, 1, -1)
				part04ApplyDebuffWithResist(e, actor, target, 50112520, 2, 100, false, "part04:15405303:c1")
			}
		},
	}
}

func part04EnemyAssistLostPushRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				if helper := part04PickAssistAlly(e, actor, "random"); helper != nil {
					part04RunAssistSlot1(e, helper, tgt, "part04:15100110:assist")
				}
			}
			if mhp := actor.EffectiveMaxHP(); mhp > 0 && actor.HP < mhp {
				lost := float64(mhp-actor.HP) / float64(mhp)
				e.addProceedingLocked(actor, float32(0.30*lost))
			}
		},
	}
}

func part04EnemyAssistRule(mode string) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				if helper := part04PickAssistAlly(e, actor, mode); helper != nil {
					part04RunAssistSlot1(e, helper, tgt, "part04:enemy:assist")
				}
			}
		},
	}
}

func part04CrackBossPassiveRule(aoeDR int32) SkillFullModifierRule {
	// 受击解除增益由 t239 按原文的单体、暴击和次数条件结算。
	return SkillFullModifierRule{
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup bool, ignoreDR bool) int32 {
			if ignoreDR || !isGroup || dmg <= 0 {
				return dmg
			}
			return part04ScaleDR(dmg, aoeDR)
		},
	}
}

func part04ImmortalStunRule(stripAllBuffs, maxCDs bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, _ bool) int32 {
			if e == nil || defender == nil || dmg <= 0 || castSk == nil || castSk.IsPassive {
				return dmg
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			if state.immortalUsed[k] {
				return dmg
			}
			if dmg >= defender.HP && defender.HP > 0 {
				state.immortalUsed[k] = true
				state.immortalPending[k] = true
				part04ApplyBuffDirect(e, defender, defender, 50000201, 1, "part04:immortal:stun")
				if defender.HP == 1 {
					return 0
				}
				return defender.HP - 1
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || defender == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			if !state.immortalPending[k] {
				return
			}
			delete(state.immortalPending, k)
			if stripAllBuffs {
				e.removeFighterBuffsByTypeLocked(defender, 1, -1)
			}
			e.removeFighterBuffsByTypeLocked(defender, 2, -1)
			if defender.EffectiveMaxHP() > defender.HP {
				skillFullHealFighterLocked(e, defender, defender, defender.EffectiveMaxHP()-defender.HP, res)
			}
			if maxCDs {
				for _, slot := range skillFullSortedSkillSlots(defender) {
					if s := defender.Skills[slot]; s != nil && !s.IsPassive && s.Cooldown > 0 {
						s.CurrentCD = s.Cooldown
					}
				}
			}
		},
	}
}

func part04ElemAffinityPassiveRule(weakTo, strong1, strong2, hitRateBonus int32, triggerFirePush bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		// D1-03: 原文「自身技能命中率额外提高 25%/50%」属物理攻击命中率（HitRateDelta），非状态命中 BuffAttrAcc。
		HitRateDelta: func(e *CombatEngine, _, _ *CombatFighter, castSk, _ *CombatSkill) int32 {
			if hitRateBonus <= 0 || (e != nil && e.passivesDisabled) || castSk == nil || castSk.IsPassive {
				return 0
			}
			return hitRateBonus
		},
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, _ bool) int32 {
			if dmg > 0 && attacker != nil && attacker.Element == weakTo {
				return part04ScaleUp(dmg, 15)
			}
			return dmg
		},
		HolderDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _, _ *CombatSkill, _ bool) float64 {
			if target != nil && (target.Element == strong1 || target.Element == strong2) {
				return 1.30
			}
			return 1.0
		},
		// D1-02: 15980151/15980152 竖琴师攻击后若存在热熔敌方目标，推进除自身外其余己方 100% 行动条（迁至持有者钩子）。
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if !triggerFirePush || e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			hasFireFoe := false
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if foe.Element == 1 {
					hasFireFoe = true
					break
				}
			}
			if hasFireFoe {
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally != actor {
						e.addProceedingLocked(ally, 1.0)
					}
				}
			}
		},
	}
}

func part04KrakenPassiveRule(noCareer int32, counterAmp, followupAmp bool, cleanseStun bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || holder == nil {
				return nil
			}
			mgr := config.GetConfigManager()
			if mgr == nil {
				return nil
			}
			for _, foe := range e.t47LivingFoesLocked(holder) {
				if ag, ok := mgr.GetArmorGirl(foe.ID); ok && ag != nil && ag.Career == noCareer {
					return nil
				}
			}
			return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: 300}}
		},
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, _ bool) int32 {
			if dmg <= 0 || defender == nil {
				return dmg
			}
			pct := int32(0)
			if cleanseStun && defender.HasBuff(50176837) {
				pct += 50
			}
			if castSk != nil && !castSk.IsPassive && e != nil {
				if e.executingCounter && counterAmp {
					pct += 50
				} else if e.t35Draining && !e.executingCounter && followupAmp {
					pct += 50
				}
			}
			if pct > 0 {
				dmg = part04ScaleUp(dmg, pct)
			}
			return dmg
		},
		// D2-03 & D2-04: 非暴击受击伤害 +50% 随主伤害在 WasCritIncomingDR 乘区结算，避免击穿血条转阶段时漏伤到 P2。
		WasCritIncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _, wasCrit, _ bool) int32 {
			if !wasCrit && dmg > 0 && defender != nil && castSk != nil && !castSk.IsPassive {
				return part04ScaleUp(dmg, 50)
			}
			return dmg
		},
	}
}

var skillsFullPart04Modifiers = map[int32]SkillFullModifierRule{
	// === PLAYER SKILLS ===
	// 15019701 pushAllies=false: skillall_part01_rules.go already owns the 3%/5% ally push for 15019701.
	15019701: part04S019701Rule(false),
	15019704: part04S019701Rule(true),
	15019702: part04S019702Rule(),
	15019705: part04S019702Rule(),
	15019708: part04S019702Rule(),
	15019710: part04S019702Rule(),
	15019703: part04S019703Rule(250, 1750),
	15019706: part04S019703Rule(250, 1750),
	15019707: part04S019703Rule(250, 1750),
	15019709: part04S019703Rule(400, 2800),

	15019802: {
		IncomingDR: func(e *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || e == nil || (!e.t35Draining && !e.executingCounter) {
				return dmg
			}
			return part04ScaleDR(dmg, 16)
		},
		AllyOnAttackedHit: func(e *CombatEngine, _, attacker, holder *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || holder == nil || holder.IsDead || attacker == nil || attacker.Side == holder.Side || passiveSk == nil {
				return
			}
			if (e.t35Draining || e.executingCounter) && passiveSk.CurrentCD == 0 && !t225HasControl(holder) {
				cd := passiveSk.Cooldown
				if cd <= 0 {
					cd = 4
				}
				passiveSk.CurrentCD = cd
				part04RunExtraSkill(e, holder, 2, passiveSk, holder.Position, 4, false, false, "part04:15019802:react")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			if actor.MaxHP < 25000 {
				steps := (25000 - actor.MaxHP + 999) / 1000
				stepPct := part04StepByLv019802[part04LvIdx(sk, len(part04StepByLv019802))]
				pct := steps * stepPct
				capPct := part04CapByLv019802[part04LvIdx(sk, len(part04CapByLv019802))]
				if pct > capPct {
					pct = capPct
				}
				if !isExtraAction {
					pct *= 2
				}
				e.addProceedingLocked(actor, float32(pct)/100.0)
			}
			cut := part04RateByLv019802[part04LvIdx(sk, len(part04RateByLv019802))]
			part04AdjustSlotCDLocked(actor, 3, -cut, res)
		},
	},
	15019803: part04S019803Rule(),
	15019805: part04S019803Rule(),
	15019806: part04S019803Rule(),

	15021502: part04S0215DefCapRule(),
	15021505: part04S0215DefCapRule(),
	15021508: part04S0215DefCapRule(),
	15021510: part04S0215DefCapRule(),

	15021602: part04S021602Rule(false),
	15021604: {
		ForceAdvantageElement: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) bool {
			return actor != nil && (part03HasState(actor, 50216310) || part04HasInfluence(actor, 5052))
		},
	},
	15021615: part04S021602Rule(false),
	15021616: part04S021602Rule(true),
	15021613: part04S021613Rule(false),
	15021614: part04S021613Rule(true),

	15021702: part04S021702Rule(0.10, false),
	15021711: part04S021702Rule(0.10, false),
	15021712: part04S021702Rule(0.10, false),
	15021713: part04S021702Rule(0.10, true),
	15021714: part04S021702Rule(0.20, true),
	15021703: part04S021703Rule(),
	15021705: part04S021703Rule(),
	15021706: part04S021703Rule(),

	15021814: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			ready := false
			for _, t := range targets {
				if t != nil && t != actor && t.Side == actor.Side {
					if s3 := t.Skills[3]; s3 != nil && !s3.IsPassive && s3.CurrentCD == 0 {
						ready = true
						break
					}
				}
			}
			e.part04RuntimeStateLocked().s3WasReadyOnPreCast[part04Key(e, actor)] = ready
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			if state.s3WasReadyOnPreCast[k] {
				delete(state.s3WasReadyOnPreCast, k)
				part04AdjustSlotCDLocked(actor, 2, -2, res)
			}
		},
	},

	15022002: part04S022002Rule(7, false),
	15022004: part04S022002Rule(7, false),
	15022011: part04S022002Rule(6, false),
	15022012: part04S022002Rule(6, false),
	15022013: part04S022002Rule(6, false),
	15022014: part04S022002Rule(6, true),
	15022003: part04S022003Rule(),
	15022005: part04S022003Rule(),
	15022006: part04S022003Rule(),

	15022103: part04S022103Rule(false, false),
	15022111: part04S022103Rule(true, false),
	15022112: part04S022103Rule(true, true),
	15022113: part04S022103Rule(true, true),
	15022114: part04S022103Rule(true, true),

	15022203: part04S022203Rule(false),
	15022204: part04S022203Rule(true),

	15400102: {
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return 200 },
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if actor != nil {
				actor.CP = 0
			}
		},
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, _ bool) int32 {
			if e == nil || defender == nil || dmg <= 0 || (castSk != nil && skillFullIgnoreShare(castSk)) {
				return dmg
			}
			team := e.teamForSideLocked(defender.Side)
			pos1 := team[1]
			if pos1 == nil || pos1 == defender || pos1.IsDead || pos1.HP <= 0 {
				return dmg
			}
			share := int32(float64(dmg) * 0.30)
			if share <= 0 {
				return dmg
			}
			// originPos=0：15400102 一号位分担不参与「援护格挡」换位演出（#25 白名单只认 5053/5060）。
			e.t85ApplyProtectorDamageWithEchoLocked(pos1, share, e.currentCastResultLocked(), DmgTypeOrdinary, 0)
			return dmg - share
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			part04TriggerS040102Hit(e, defender, attacker, passiveSk)
		},
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, holder *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if defender != holder {
				part04TriggerS040102Hit(e, holder, attacker, passiveSk)
			}
		},
	},
	15400103: part04S040103Rule(false),
	15400111: part04S040103Rule(false),
	15400112: part04S040103Rule(true),
	15400113: part04S040103Rule(true),
	15400114: part04S040103Rule(true),

	15400203: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			return 1.0 + 0.10*float64(part04CountBuffsByType(target, 1))
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			// HERO-P1-27: 科洛蒂娅 S3（15400203）偏斜时不得挂破甲或驱散，且驱散全增益须走状态抵抗门。
			if stHA := e.heroAuditState.Load(); stHA != nil && stHA.lastHitDeflected {
				return
			}
			if part04CountBuffsByType(target, 1) > 0 {
				part04ApplyDebuffWithResist(e, actor, target, 40403105, 2, 100, false, "part04:15400203:defdn")
				if e.stateResistBlockLocked(actor, target, resistGateSpec{LegacyHostile: true}, "part04:15400203:dispel-res", uint16(target.Position)) == resistNotBlocked {
					e.removeFighterBuffsByTypeLocked(target, 1, -1)
				} else {
					e.queueBuffEffectLocked(buffEffectWire{
						Side:     string(target.Side),
						Pos:      target.Position,
						EffectID: PseudoBuffEffectResist,
					})
				}
			}
		},
	},

	15400301: part04S0403SpendRule(part04AmpByLv040301[:], 200),
	15400303: part04S0403SpendRule(part04AmpByLv040303[:], 500),
	15400312: part04S0403SupportCPRule(1, 2),
	15400313: part04S0403SupportCPRule(2, 2),
	15400314: part04S0403SupportCPRule(2, 5),

	15401102: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04WaveKey(e, actor)
			if state.s2ThrottleRound[k] == e.Round {
				return
			}
			prob := part04ProbByLv041102[part04LvIdx(sk, len(part04ProbByLv041102))]
			if !e.rollActiveBuffProbabilityLocked(actor, prob, "part04:15401102:rain", 0) {
				return
			}
			tgt := part04FirstLivingEnemy(e, actor, targets)
			if tgt == nil {
				return
			}
			state.s2ThrottleRound[k] = e.Round
			syn := part04SyntheticSkill(sk.OverviewID, sk.SkillLevel, 1, -1, 0.636, actor.Side == SideEnemy)
			part04RunExtraSkill(e, actor, 2, syn, tgt.Position, 4, true, true, "part04:15401102:rain")
			part04AdjustSlotCDLocked(actor, 3, -1, res)
		},
	},
	15401103: part04S041103Rule(false, false, 0),
	15401104: part04S041103Rule(true, false, 0),
	15401111: part04S041103Rule(true, true, 12),
	15401112: part04S041103Rule(true, true, 12),
	15401113: part04S041103Rule(true, true, 30),
	15401114: part04S041103Rule(true, true, 30),

	15401202: part04S041202Rule(7, part04ProbByLv041202[:], 0),
	15401211: part04S041202Rule(6, part04ProbByLv041202[:], 0),
	15401212: part04S041202Rule(6, part04ProbByLv041212[:], 0),
	15401213: part04S041202Rule(6, part04ProbByLv041212[:], 1200),
	15401214: part04S041202Rule(5, part04ProbByLv041212[:], 1200),

	15401301: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || sk == nil {
				return
			}
			base := part04BaseByLv041301[part04LvIdx(sk, len(part04BaseByLv041301))]
			debuffs := part04CountBuffsByType(target, 2)
			total := float32(base+debuffs*3) / 100.0
			e.addProceedingLocked(target, -total)
		},
	},

	15401401: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			amp := 1.0
			if mhp := target.EffectiveMaxHP(); mhp > 0 && target.HP < mhp {
				lostPct := int64(mhp-target.HP) * 100 / int64(mhp)
				amp += float64(lostPct) * 0.0015
			}
			if target.Element == 3 {
				amp += 0.10
			}
			return amp
		},
		DefPierce: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill) float64 {
			if target != nil {
				if mhp := target.EffectiveMaxHP(); mhp > 0 && int64(target.HP)*4 < int64(mhp) {
					return 1.0
				}
			}
			return 0
		},
	},
	15401402: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			if mhp := target.EffectiveMaxHP(); mhp > 0 {
				currPct := int64(target.HP) * 100 / int64(mhp)
				return 1.0 + float64(currPct)*0.0015
			}
			return 1.0
		},
	},
	15401404: {
		CannotBeCounter: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			if mhp := target.EffectiveMaxHP(); mhp > 0 {
				currPct := int64(target.HP) * 100 / int64(mhp)
				return 1.0 + float64(currPct)*0.0015
			}
			return 1.0
		},
	},
	15401403: part04S041403Rule(0.15, 0.00015),
	15401411: part04S041403Rule(0.25, 0.00015),
	15401412: part04S041403Rule(0.25, 0.00020),
	15401413: part04S041403Rule(0.25, 0.00020),
	15401414: part04S041403Rule(0.25, 0.00025),

	15402101: {
		OverridePower: func(_ *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ float64) (float64, float64, bool) {
			if actor == nil || target == nil || sk == nil {
				return 0, 1, false
			}
			idx := part04LvIdx(sk, len(part04AtkByLv042101))
			pwr := float64(actor.EffectiveAtk())*part04AtkByLv042101[idx] + float64(target.EffectiveDef())*part04DefByLv042101[idx]
			return pwr, 1.0, true
		},
	},
	15402103: part04S042103Rule(""),
	15402111: part04S042103Rule("highest"),
	15402112: part04S042103Rule("highest"),
	15402113: part04S042103Rule("all-other"),
	15402114: part04S042103Rule("all-other"),
	15402104: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			others := int32(0)
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally != actor {
					others++
				}
			}
			if others > 0 {
				e.addProceedingLocked(target, -float32(others)*0.05)
			}
		},
	},

	15402202: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, castSk, passiveSk *CombatSkill, _ int32, _ bool, _ bool, landed bool, res *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || passiveSk == nil || !part04HitDeflectedOrEvadedLocked(e, defender, landed, res) {
				return
			}
			part04AdjustAllCDsLocked(defender, -1)
			_ = res
			if attacker != nil && !attacker.IsDead && castSk != nil && !p12CurrentCastIsExtraLocked(e) && !e.executingCounter {
				s1 := defender.Skills[1]
				if s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, defender, 1, s1, attacker.Position, 3, true, false, "part04:15402202:counter")
				}
			}
		},
	},
	15402203: part04S042203Rule(false, false, 0),
	15402204: part04S042203Rule(true, false, 0),
	15402211: part04S042203Rule(true, false, 0.10),
	15402212: part04S042203Rule(true, false, 0.10),
	15402213: part04S042203Rule(true, true, 0.10),
	15402214: part04S042203Rule(true, true, 0.30),

	15402301: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || sk == nil {
				return
			}
			prob := part04ProbByLv042301[part04LvIdx(sk, len(part04ProbByLv042301))]
			if e.rollActiveBuffProbabilityLocked(target, prob, "part04:15402301:prob", 0) {
				if len(e.removeFighterBuffsByTypeLocked(target, 1, 1)) > 0 {
					e.addProceedingLocked(target, -0.10)
				}
			}
		},
	},
	15402302: part04S042302Rule(),
	15402311: part04S042302Rule(),
	15402312: part04S042302Rule(),
	15402313: part04S042302Rule(),
	15402314: part04S042302Rule(),

	15402402: {PostCastAfterReset: func(_ *CombatEngine, a *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
		part04ResetSlotCDLocked(a, 3, res)
	}},
	15402404: {PostCastAfterReset: func(_ *CombatEngine, a *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
		part04ResetSlotCDLocked(a, 3, res)
	}},
	15402411: {PostCastAfterReset: func(_ *CombatEngine, a *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
		part04ResetSlotCDLocked(a, 3, res)
	}},
	15402412: part04S042412Rule(),
	15402413: part04S042412Rule(),
	15402414: part04S042412Rule(),
	15402492: {PostCastAfterReset: func(_ *CombatEngine, a *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
		part04ResetSlotCDLocked(a, 3, res)
	}},

	15402502: part04S042502Rule(false, 0),
	15402504: part04S042502Rule(true, 0),
	15402511: part04S042502Rule(true, 0.10),
	15402512: part04S042502Rule(true, 0.10),
	15402513: part04S042502Rule(true, 0.10),
	15402514: part04S042502Rule(true, 0.30),

	15402602: part04S042602Rule(1, 1, false, false),
	15402611: part04S042602Rule(1, 1, false, false),
	15402612: part04S042602Rule(2, 2, false, false),
	15402613: part04S042602Rule(2, 1, true, false),
	15402614: part04S042602Rule(2, 1, true, true),
	15402603: part04S042603Rule(),
	15402604: part04S042604Rule(),
	15402693: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 40901302, 2, 100, true, "part04:15402693:atkdn")
				part04ApplyDebuffWithResist(e, actor, target, 40403105, 2, 100, true, "part04:15402693:defdn")
			}
		},
	},

	15402702: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			tgt := part04FirstLivingEnemy(e, actor, targets)
			if tgt == nil {
				return
			}
			prob := part04ProbByLv042702[part04LvIdx(sk, len(part04ProbByLv042702))]
			if part04HasInfluence(tgt, 5109) {
				prob = 100
			}
			if e.rollActiveBuffProbabilityLocked(tgt, prob, "part04:15402702:gem", 0) {
				if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, actor, 1, s1, tgt.Position, 4, false, false, "part04:15402702:gem")
				}
			}
		},
	},
	15402792: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			tgt := part04FirstLivingEnemy(e, actor, targets)
			if tgt == nil {
				return
			}
			prob := int32(50)
			if part04HasInfluence(tgt, 5109) {
				prob = 100
			}
			if e.rollActiveBuffProbabilityLocked(tgt, prob, "part04:15402792:gem", 0) {
				if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, actor, 1, s1, tgt.Position, 4, false, false, "part04:15402792:gem")
				}
			}
		},
	},
	15402704: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || !e.t35Draining || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || sk == nil {
				return
			}
			baseP := float64(part04ProbByLv042704[part04LvIdx(sk, len(part04ProbByLv042704))]) / 100.0
			extraP := 0.40 / (1.0 - baseP)
			if extraP > 1.0 {
				extraP = 1.0
			}
			part04ApplyDebuffWithResist(e, actor, target, 40403105, 2, int32(extraP*100+0.5), false, "part04:15402704:extradef")
		},
	},

	15403103: part04S043103Rule(part04P1ByLv043103[:], part04P2ByLv043103[:], part04P3ByLv043103[:], false),
	15403104: part04S043103Rule(part04P1ByLv043103[:], part04P2ByLv043103[:], part04P3ByLv043103[:], false),
	15403111: part04S043103Rule(part04P1ByLv043111[:], part04P2ByLv043111[:], part04P3ByLv043111[:], false),
	15403112: part04S043103Rule(part04P1ByLv043111[:], part04P2ByLv043111[:], part04P3ByLv043111[:], false),
	15403113: part04S043103Rule(part04P1ByLv043111[:], part04P2ByLv043111[:], part04P3ByLv043111[:], true),
	15403114: part04S043103Rule(part04P1ByLv043111[:], part04P2ByLv043111[:], part04P3ByLv043111[:], true),

	15404101: {
		CannotCrit: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side || sk == nil {
				return
			}
			isExtra := e.t35Draining
			deflected := part04DeflectCountFromRes(res, target.Side, target.Position)
			if stHA := e.heroAuditState.Load(); stHA != nil && stHA.lastHitDeflected {
				deflected = true
			}
			if !deflected {
				part04CoralApplyMark(e, actor, target, sk, res, part04CoralHitCount(actor, sk, isExtra))
			}
			if !isExtra && !target.IsDead && deflected {
				rate := part04RateByLv044101[part04LvIdx(sk, len(part04RateByLv044101))]
				syn := part04SyntheticSkill(sk.OverviewID, sk.SkillLevel, 1, 1, rate, actor.Side == SideEnemy)
				part04RunExtraSkill(e, actor, 1, syn, target.Position, 4, true, false, "part04:15404101:follow")
			}
		},
	},
	15404103: part04S044103Rule(false),
	15404104: part04S044103Rule(true),

	15405101: {
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return -500 },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side || sk == nil {
				return
			}
			prob := part04ProbByLv045101[part04LvIdx(sk, len(part04ProbByLv045101))]
			if part04CountBuffsByType(actor, 1) > 0 {
				prob += 30
				if prob > 100 {
					prob = 100
				}
			}
			part04ApplyDebuffWithResist(e, actor, target, 50451110, 2, prob, false, "part04:15405101:shock")
		},
	},
	15405102: part04S045102Rule(0, false),
	15405111: part04S045102Rule(0, false),
	15405112: part04S045102Rule(0, true),
	15405113: part04S045102Rule(0, true),
	15405114: part04S045102Rule(0, true),
	15405103: part04S045103Rule(false),
	15405104: part04S045103Rule(true),

	15405211: part04S045211Rule(false, false),
	15405212: part04S045211Rule(true, false),
	15405213: part04S045211Rule(true, false),
	15405214: part04S045211Rule(true, true),
	15401611: part03AnzuHealStackRule(50),
	15401612: part03AnzuHealStackRule(50),
	15401613: part03AnzuHealStackRule(100),
	15401614: part03AnzuHealStackRule(100),

	15405301: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			var best *CombatFighter
			bestCnt := int32(0)
			allies := part04SortedLivingTeam(e, actor.Side)
			for _, ally := range allies {
				if cnt := part04CountBuffsByType(ally, 2); cnt > bestCnt {
					best = ally
					bestCnt = cnt
				}
			}
			if best != nil {
				e.removeFighterBuffsByTypeLocked(best, 2, 1)
				return
			}
			if len(allies) > 0 {
				e.addProceedingLocked(allies[e.rollUniformIndexLocked(actor, int32(len(allies)), SkillFWRollAxisTargetSelection, "part04:push-ally", "part04:push-ally", 0)], 0.10)
			}
		},
	},
	15405302: part04S045302Rule(false, false, false),
	15405311: part04S045302Rule(true, false, false),
	15405312: part04S045302Rule(true, false, true),
	15405313: part04S045302Rule(true, false, true),
	15405314: part04S045302Rule(true, true, true),
	15405303: part04S045303Rule(false),
	15405304: part04S045303Rule(true),

	15500021: {
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if actor != nil && actor.HP > 1 {
				skillFullSacrificeSelfHPLocked(actor, actor.HP/2)
			}
		},
	},

	// === ENEMY / BOSS / ROGUE SKILLS ===
	15100110: part04EnemyAssistLostPushRule(),
	15106806: part04EnemyAssistLostPushRule(),
	15106906: part04EnemyAssistLostPushRule(),
	15100112: part04EnemyAssistRule("random"),
	15106808: part04EnemyAssistRule("random"),
	15106908: part04EnemyAssistRule("random"),
	15100113: part04CrackBossPassiveRule(15),
	15100114: part04CrackBossPassiveRule(30),
	15106809: part04CrackBossPassiveRule(15),
	15106810: part04CrackBossPassiveRule(30),
	15106909: part04CrackBossPassiveRule(25),
	15106910: part04CrackBossPassiveRule(50),

	15100211: part04S100211Rule(),
	15107007: part04S100211Rule(),
	15107107: part04S100211Rule(),
	15107109: enemyCatball15107109IncomingDRRule(20),
	15107110: enemyCatball15107109IncomingDRRule(20),
	15107111: enemyCatball15107109IncomingDRRule(40),

	15100407: {IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
		if !ignoreDR && !isGroup {
			return part04ScaleDR(dmg, 20)
		}
		return dmg
	}},
	15100408: {IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
		if !ignoreDR && !isGroup {
			return part04ScaleDR(dmg, 30)
		}
		return dmg
	}},
	15100409: {IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
		if !ignoreDR && !isGroup {
			return part04ScaleDR(dmg, 50)
		}
		return dmg
	}},
	15101704: {
		PostHit: func(_ *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			mgr := config.GetConfigManager()
			if mgr == nil {
				return
			}
			for _, b := range target.Buffs {
				if b == nil || b.Duration <= 0 || isControlBuffState(b.StateID) {
					continue
				}
				if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 2 {
					b.Duration++
				}
			}
		},
	},

	15102606:  phase3bS02Skill15102606Rule(),
	15103410:  part04EnemyAssistRule("highest-atk"),
	15103412:  phase3bS02ImmortalStunRule(),
	15103507:  phase3bS02ImmortalStunRule(),
	115000013: part04ImmortalStunRule(true, false),
	15901510:  part04ImmortalStunRule(false, false),

	15103705: {
		DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.50 },
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part04PulseCrit(e, actor, 10000)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	15103706: {
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && attacker != nil && attacker.Element != 2 {
				return part04ScaleDR(dmg, 30)
			}
			return dmg
		},
		OnAttackedHit: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, wasCrit bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if !wasCrit && defender != nil && !defender.IsDead {
				part04AdjustAllCDsLocked(defender, -1)
			}
		},
	},
	15107316: {PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) []AttrModifier {
		return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: 200}}
	}},
	15107317: {PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) []AttrModifier {
		return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: 400}}
	}},
	15107318: {PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) []AttrModifier {
		return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: 600}}
	}},
	15108302: part04S108302Rule(),
	15108402: part04S108302Rule(),
	15108502: {DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.50 }},
	15109203: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, isGroup bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || !isGroup {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(defender) {
				part04ApplyDebuffWithResist(e, defender, foe, 50000049, 2, 100, false, "part04:15109203:spd")
				part04ExtendAllCDsLocked(e, foe, 1)
			}
		},
	},
	15110502: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || passiveSk == nil || e.executingCounter || !part04HasShield(defender) {
				return
			}
			syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, 1, 1.0, defender.Side == SideEnemy)
			part04RunExtraSkill(e, defender, 2, syn, attacker.Position, 3, true, false, "part04:15110502:counter")
		},
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, holder *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == holder || holder == nil || holder.IsDead || attacker == nil || attacker.IsDead || attacker.Side == holder.Side || passiveSk == nil || e.executingCounter || !part04HasShield(holder) {
				return
			}
			syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, 1, 1.0, holder.Side == SideEnemy)
			part04RunExtraSkill(e, holder, 2, syn, attacker.Position, 3, true, false, "part04:15110502:ally-counter")
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 50000211, 1, 100, false, "part04:15110502:taunt")
			}
		},
	},
	15111203: part04SelfDestructRule(),
	15111302: {
		OnAttackedHit: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dealtDmg int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if defender != nil && !defender.IsDead && defender.EffectiveMaxHP() > 0 && int64(dealtDmg)*100 > int64(defender.EffectiveMaxHP())*30 {
				part04AdjustAllCDsLocked(defender, -1)
			}
		},
	},
	15111303: part04SelfDestructRule(),
	15111501: {
		PostHit: func(_ *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if actor != nil && !actor.IsDead && target != nil && ElementBeats(actor.Element, target.Element) > 0 {
				part04AdjustAllCDsLocked(actor, -1)
			}
		},
	},
	15111602: {
		CannotBeCounter: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if actor != nil && actor.HP > 1 {
				skillFullSacrificeSelfHPLocked(actor, actor.HP/2)
			}
		},
	},
	15111607: {
		CannotBeCounter: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return true },
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if actor != nil && actor.HP > 1 {
				skillFullSacrificeSelfHPLocked(actor, actor.HP/2)
			}
		},
	},
	15111703: {
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || e == nil || defender == nil {
				return dmg
			}
			for _, foe := range e.t47LivingFoesLocked(defender) {
				if part04HasInfluence(foe, 5109) {
					return part04ScaleDR(dmg, 20)
				}
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(defender) {
				if part04HasInfluence(foe, 5109) {
					e.addProceedingLocked(defender, 0.10)
					return
				}
			}
		},
	},
	15111803: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dealtDmg int32, _ bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || dealtDmg <= 0 {
				return
			}
			if raw := dealtDmg * 20 / 100; raw > 0 {
				skillFullDealBonusDamageLocked(e, defender, attacker, raw, res)
			}
		},
	},
	15200191: part04EnemyAssistRule("random"),
	15200491: part04EnemyAssistRule("random"),
	15600305: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			state.attackedHits[k]++
			if state.attackedHits[k]%4 == 0 {
				e.t39QueueExtraTurnPostLocked(defender)
			}
		},
	},
	15708202: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			if e.rollActiveBuffProbabilityLocked(actor, 50, "part04:15708202:follow", 0) {
				if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
					if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
						part04RunExtraSkill(e, actor, 1, s1, tgt.Position, 4, false, false, "part04:15708202:follow")
					}
				}
				part04AdjustSlotCDLocked(actor, 3, -1, res)
			}
		},
	},
	15708203: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side {
				return
			}
			cnt, _ := part04DetonateShockLocked(e, actor, target, 1.0, res)
			if cnt > 0 {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					if foe != target {
						part04ApplyDebuffWithResist(e, actor, foe, 50000331, 2, 100, false, "part04:15708203:spread")
					}
				}
			}
		},
	},
	15708206: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.Side == actor.Side {
				return
			}
			cnt, _ := part04DetonateShockLocked(e, actor, target, 1.0, res)
			if cnt > 0 {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					part04ApplyDebuffWithResist(e, actor, foe, 50000331, 2, 100, false, "part04:15708206:spread")
				}
			}
		},
	},
	15708204: part04EnemyAssistRule("random"),
	15708208: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			rk := part04RoundKey(e, defender)
			state := e.part04RuntimeStateLocked()
			if state.s8208PushRound[rk] {
				return
			}
			state.s8208PushRound[rk] = true
			// 原文「推进本体行动条 15%」：优先定位 Boss 本体（IsBoss），其次非分身队友（不持 15708208），
			// 最后才退化为任意其他队友，避免错推另一具影分身。
			var mainBody, nonClone, fallback *CombatFighter
			for _, ally := range part04SortedLivingTeam(e, defender.Side) {
				if ally == defender {
					continue
				}
				if fallback == nil {
					fallback = ally
				}
				if ally.IsBoss && mainBody == nil {
					mainBody = ally
				}
				if skillFullFighterHoldsSkillLocked(ally, 15708208) == nil && nonClone == nil {
					nonClone = ally
				}
			}
			target := mainBody
			if target == nil {
				target = nonClone
			}
			if target == nil {
				target = fallback
			}
			if target != nil {
				e.addProceedingLocked(target, 0.15)
			}
		},
	},
	15900208: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			rk := part04RoundKey(e, defender)
			// Track hits in 1 round; 6 hits removes berserk 50166819.
			state := e.part04RuntimeStateLocked()
			k := part04WaveKey(e, defender)
			if state.s2ThrottleRound[k] != e.Round {
				state.s2ThrottleRound[k] = e.Round
				state.s2ThrottleCount[k] = 0
			}
			state.s2ThrottleCount[k]++
			if state.s2ThrottleCount[k] >= 6 {
				part04RemoveBuffStateLocked(defender, 50166819)
			}
			_ = rk
			// 15900208 的 <30% 不屈/加攻是【每场每波一次性】阈值效果：
			// 必须复用 state.threshold30Used[part04Key] 单次门控。缺此门控时，
			// 章鱼（16-14 Boss 20980001/120980001）跌破 30% 后每次受击都会刷新
			// 3 回合 50071310 不屈，永久锁 1 HP 无法击杀。
			mhp := defender.EffectiveMaxHP()
			dk := part04Key(e, defender)
			if mhp > 0 && int64(defender.HP)*100 < int64(mhp)*30 && !state.threshold30Used[dk] {
				state.threshold30Used[dk] = true
				part04ApplyBuffDirect(e, defender, defender, 50071310, 3, "part04:15900208:imm")
				part04ApplyBuffDirect(e, defender, defender, 50000001, 3, "part04:15900208:atk")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && sk != nil && sk.SkillPos == 3 {
				part04ApplyBuffDirect(e, actor, actor, 50166819, 99, "part04:15900208:rage")
			}
		},
	},
	15900310: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			if pen := e.part04RuntimeStateLocked().critChainPenalty[part04Key(e, actor)]; pen > 0 {
				part04PulseCrit(e, actor, -pen)
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, wasCrit bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || !wasCrit || sk == nil {
				return
			}
			part04RestoreCrit(e, actor)
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			state.critChainPenalty[k] += 2000
			part04RunExtraSkill(e, actor, 1, sk, target.Position, 4, false, false, "part04:15900310:chase"+itoa32(state.critChainPenalty[k]))
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	15900313: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, wasCrit bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || !wasCrit {
				return
			}
			for _, f := range part04SortedLivingTeam(e, defender.Side) {
				e.addProceedingLocked(f, 0.10)
			}
			for _, f := range e.t47LivingFoesLocked(defender) {
				e.addProceedingLocked(f, 0.10)
			}
			e.addProceedingLocked(defender, 0.05)
		},
	},
	15900320: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			state.attackedHits[k]++
			if state.attackedHits[k]%4 == 0 {
				t225ShortenDebuffs(defender)
			}
		},
	},
	15900321: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			state.attackedHits[k]++
			if state.attackedHits[k]%3 == 0 {
				t225ShortenDebuffs(defender)
			}
			if !state.onceBelow50Used[k] {
				if mhp := defender.EffectiveMaxHP(); mhp > 0 && int64(defender.HP)*2 < int64(mhp) {
					state.onceBelow50Used[k] = true
					part04ApplyBuffDirect(e, defender, defender, 50000101, 1, "part04:15900321:inv")
				}
			}
		},
	},
	15900403: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			before := target.Proceeding
			e.addProceedingLocked(target, -0.15)
			if target.Proceeding < before {
				var others []*CombatFighter
				for _, ally := range part04SortedLivingTeam(e, actor.Side) {
					if ally != actor {
						others = append(others, ally)
					}
				}
				if len(others) > 0 {
					e.addProceedingLocked(others[e.rollUniformIndexLocked(actor, int32(len(others)), SkillFWRollAxisTargetSelection, "part04:15900403:push", "part04:15900403", 0)], 0.15)
				}
			}
		},
	},
	15900703: part04EnemyAssistRule("highest-atk"),
	15900799: part04EnemyAssistRule("highest-atk"),
	15900706: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side {
					// D3-09: 被闪避或偏斜的目标跳过驱散与眩晕。
					if p2bPart01TargetDeflectedInRes(res, t) || phase3bS02TargetDodgedOrDeflected(res, t) {
						continue
					}
					e.removeFighterBuffsByTypeLocked(t, 1, -1)
					part04ApplyDebuffWithResist(e, actor, t, 50000201, 2, 100, false, "part04:15900706:stun")
				}
			}
		},
	},
	15900713: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			var best *CombatFighter
			bestDeb := int32(-1)
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side {
					continue
				}
				e.removeFighterBuffsByTypeLocked(t, 1, -1)
				if d := part04CountBuffsByType(t, 2); d > bestDeb {
					best, bestDeb = t, d
				}
			}
			if best != nil {
				part04ApplyDebuffWithResist(e, actor, best, 50000251, 2, 100, false, "part04:15900713:mark")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if !isExtraAction {
				if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
					if helper := part04PickAssistAlly(e, actor, "random"); helper != nil {
						part04RunAssistSlot1(e, helper, tgt, "part04:15900713:assist")
					}
				}
			}
		},
	},
	15900716: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			var best *CombatFighter
			bestDeb := int32(-1)
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side {
					continue
				}
				e.removeFighterBuffsByTypeLocked(t, 1, -1)
				if d := part04CountBuffsByType(t, 2); d > bestDeb {
					best, bestDeb = t, d
				}
			}
			if best != nil {
				part04ApplyDebuffWithResist(e, actor, best, 50000251, 2, 100, false, "part04:15900716:mark")
				part04ApplyDebuffWithResist(e, actor, best, 40403105, 2, 100, false, "part04:15900716:defdn")
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if !isExtraAction {
				if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
					if helper := part04PickAssistAlly(e, actor, "random"); helper != nil {
						part04RunAssistSlot1(e, helper, tgt, "part04:15900716:assist")
					}
				}
			}
		},
	},
	15900707: {
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && attacker != nil && attacker.Element != 1 {
				return part04ScaleDR(dmg, 50)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					e.addProceedingLocked(ally, 0.20)
				}
			}
		},
	},
	15900717: {
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if !ignoreDR && !isGroup && dmg > 0 {
				return part04ScaleDR(dmg, 20)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, isGroup bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !isGroup {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					e.addProceedingLocked(ally, 0.10)
				}
			}
		},
	},
	15900718: {
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if !ignoreDR && !isGroup && dmg > 0 {
				return part04ScaleDR(dmg, 30)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, isGroup bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !isGroup {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					e.addProceedingLocked(ally, 0.20)
				}
			}
		},
	},
	15900719: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil || target.EffectiveMaxHP() <= 0 {
				return 1.0
			}
			mhp := int64(target.EffectiveMaxHP())
			hp := int64(target.HP)
			amp := 1.0
			if hp*100 < mhp*60 {
				amp += 0.15
			}
			if hp*100 < mhp*40 {
				amp += 0.30
			}
			return amp
		},
	},
	15900904: {
		// D3-05: 仅对 15900904 本技能提供 +50% 攻击命中率（HitRateDelta），不污染 BuffAttrAcc 或 S2/S3。
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk != nil && ownerSk != nil && castSk == ownerSk {
				return 500
			}
			return 0
		},
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element != 2 {
				return 1.50
			}
			return 1.0
		},
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				if pen := e.part04RuntimeStateLocked().critChainPenalty[part04Key(e, actor)]; pen > 0 {
					part04PulseCrit(e, actor, -pen)
				}
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, wasCrit bool, _ *SkillExecutionResult) {
			// D3-05: 15900907 反击期间禁止追加攻击（!e.executingCounter）。
			if e == nil || e.executingCounter || actor == nil || actor.IsDead || target == nil || target.IsDead || !wasCrit || sk == nil {
				return
			}
			part04RestoreCrit(e, actor)
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			state.critChainPenalty[k] += 1500
			part04RunExtraSkill(e, actor, 1, sk, target.Position, 4, false, false, "part04:15900904:chase"+itoa32(state.critChainPenalty[k]))
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	15900906: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element == 1 {
				return 1.50
			}
			return 1.0
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && target != nil && target.IsDead && target.Side != actor.Side {
				e.t39QueueExtraTurnLocked(actor)
			}
		},
	},
	15900907: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, wasCrit bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || !wasCrit {
				return
			}
			for _, ally := range part04SortedLivingTeam(e, defender.Side) {
				if ally != defender {
					e.addProceedingLocked(ally, 0.15)
				}
			}
			if attacker != nil && !attacker.IsDead && !e.executingCounter {
				if s1 := defender.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, defender, 1, s1, attacker.Position, 3, true, false, "part04:15900907:counter")
				}
			}
		},
	},
	15900908: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || part04DeflectCountFromRes(res, target.Side, target.Position) {
				return
			}
			if s2 := actor.Skills[2]; s2 != nil && !s2.IsPassive {
				part04RunExtraSkill(e, actor, 2, s2, target.Position, 4, false, false, "part04:15900908:follow")
			}
		},
	},
	15900915: phase3bS03S900915Rule(200, 100),
	15900919: phase3bS03S900915Rule(400, 200),
	15900923: phase3bS03S900915Rule(600, 200),
	15900918: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part04PulseCrit(e, actor, 10000)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	15900922: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			part04PulseCrit(e, actor, 10000)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	15901006: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element != 3 {
				return 1.50
			}
			return 1.0
		},
	},
	// D3-02: 暗区 2 大铡刀被动 15901009「裂斩」：自身回合攻击后敌方存在 HP<25% 角色时，使用 S1(15901006) 进行追加攻击。
	15901009: {
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || isExtraAction || e.t35Draining || actor == nil || actor.IsDead || e.CurrentActor != actor {
				return
			}
			if castSk == nil || castSk.IsPassive || castSk.BoxType != 1 {
				return
			}
			var followSk *CombatSkill
			if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
				followSk = s1
			} else if mgr := config.GetConfigManager(); mgr != nil {
				if rs := mgr.ResolveSkill(15901006, 1); rs != nil {
					followSk = skillFromResolved(rs)
				}
			}
			if followSk == nil {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if mhp := foe.EffectiveMaxHP(); mhp > 0 && int64(foe.HP)*4 < int64(mhp) {
					tgt := part04FirstLivingEnemy(e, actor, targets)
					if tgt == nil {
						tgt = foe
					}
					part04RunExtraSkill(e, actor, 1, followSk, tgt.Position, 4, false, false, "part04:15901009:follow")
					return
				}
			}
		},
	},
	15901011: {DefPierce: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) float64 {
		return part04S901017Pierce(e, actor)
	}},
	15901014: {DefPierce: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) float64 {
		return part04S901017Pierce(e, actor)
	}},
	15901015: {DefPierce: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill) float64 {
		return part04S901017Pierce(e, actor)
	}},
	15901016: {
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && defender != nil && !part04HasInfluence(defender, 5102) {
				return part04ScaleDR(dmg, 45)
			}
			return dmg
		},
	},
	15901017: {
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && defender != nil && !part04HasInfluence(defender, 5102) {
				return part04ScaleDR(dmg, 45)
			}
			return dmg
		},
	},
	15901018: {
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || defender == nil {
				return dmg
			}
			return part04CapDamageByPct(defender, dmg, 20)
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dealtDmg int32, wasCrit bool, _ bool, _ bool, res *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || dealtDmg <= 0 {
				return
			}
			if attacker != nil && !attacker.IsDead {
				// Phase1B P1-10：15901018 若已挂有 bsInfluence=28 状态 150901021，基础 30% 已由
				// 通用反伤链结算；此处仅补暴击额外 +30%（未挂 150901021 时才补基础 30%），防双重反伤。
				hasReflectState := false
				for _, b := range defender.Buffs {
					if b != nil && b.StateID == 150901021 {
						hasReflectState = true
						break
					}
				}
				pct := int32(0)
				if !hasReflectState {
					pct += 30
				}
				if wasCrit {
					pct += 30
				}
				if pct > 0 {
					if raw := dealtDmg * pct / 100; raw > 0 {
						skillFullDealBonusDamageLocked(e, defender, attacker, raw, res)
					}
				}
			}
			if mhp := defender.EffectiveMaxHP(); mhp > 0 && int64(dealtDmg)*100 > int64(mhp)*15 {
				part04ApplyBuffDirect(e, defender, defender, 40102106, 2, "part04:15901018:hit")
				part04ApplyBuffDirect(e, defender, defender, 50000005, 2, "part04:15901018:def")
			}
		},
	},
	15901103: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, isGroup bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			if !isGroup {
				e.addProceedingLocked(defender, 0.10)
				return
			}
			rk := part04RoundKey(e, defender)
			state := e.part04RuntimeStateLocked()
			if !state.s2016CounterRound[rk] && attacker != nil && passiveSk != nil && !e.executingCounter {
				state.s2016CounterRound[rk] = true
				syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, -1, 1.0, defender.Side == SideEnemy)
				part04RunExtraSkill(e, defender, 2, syn, attacker.Position, 3, true, false, "part04:15901103:counter")
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 50000049, 1, 50, false, "part04:15901103:spd")
			}
		},
	},
	15901107: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				if raw := int32(float64(target.EffectiveMaxHP()) * 0.20); raw > 0 {
					skillFullDealBonusDamageLocked(e, actor, target, raw, res)
				}
			}
		},
	},
	15901201: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && !e.executingCounter && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 50000049, 2, 50, true, "part04:15901201:spd")
			}
		},
	},
	15901204: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && !e.executingCounter && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 50000049, 2, 75, true, "part04:15901204:spd")
			}
		},
	},
	15901202: part04S901202Rule(75, false),
	15901205: part04S901202Rule(100, false),
	15901208: part04S901202Rule(100, true),
	15901210: part04S901210Rule(5),
	15901211: part04S901210Rule(4),
	15901212: {PostHit: func(e *CombatEngine, a, t *CombatFighter, _ *CombatSkill, _ int32, _ bool, r *SkillExecutionResult) {
		part04BonusMaxHpPct(e, a, t, 0.05, r)
	}},
	15901215: {PostHit: func(e *CombatEngine, a, t *CombatFighter, _ *CombatSkill, _ int32, _ bool, r *SkillExecutionResult) {
		part04BonusMaxHpPct(e, a, t, 0.05, r)
	}},
	15901214: {PostHit: func(e *CombatEngine, a, t *CombatFighter, _ *CombatSkill, _ int32, _ bool, r *SkillExecutionResult) {
		part04BonusCurrHpPct(e, a, t, 0.80, r)
	}},
	15901217: {PostHit: func(e *CombatEngine, a, t *CombatFighter, _ *CombatSkill, _ int32, _ bool, r *SkillExecutionResult) {
		part04BonusCurrHpPct(e, a, t, 0.80, r)
	}},
	15901408: {
		IncomingDR: func(_ *CombatEngine, _, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && attacker != nil && attacker.Element != 2 {
				return part04ScaleDR(dmg, 50)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, wasCrit, isGroup, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !wasCrit && isGroup {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					if ally != defender {
						e.addProceedingLocked(ally, 0.30)
					}
				}
			}
		},
	},
	15901418: part04S9014ShareRule(false, false),
	15901419: part04S9014ShareRule(true, false),
	15901426: part04S9014ShareRule(false, false),
	15901427: part04S9014ShareRule(false, true),
	15901428: part04S9014ShareRule(false, true),

	15901502: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			kills := 0
			for _, t := range targets {
				if t != nil && t.IsDead && t.Side != actor.Side {
					kills++
				}
			}
			if kills == 0 {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			if state.castCounts[k] >= 3 {
				state.castCounts[k] = 0
				return
			}
			state.castCounts[k]++
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				part04RunExtraSkill(e, actor, sk.SkillPos, sk, tgt.Position, 4, false, false, "part04:15901502:recast"+itoa32(state.castCounts[k]))
			}
		},
	},
	15901506: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 50000251, 2, 100, false, "part04:15901506:mark")
				if part04CountBuffsByType(target, 2) > 0 && !e.t35Draining {
					if helper := part04PickAssistAlly(e, actor, "random"); helper != nil {
						part04RunAssistSlot1(e, helper, target, "part04:15901506:assist")
					}
				}
			}
		},
	},
	15901507: part04S9015BossRule(60, 20, 1),
	15901508: part04S9015BossRule(90, 30, 2),
	15901511: part04S9015BossRule(60, 20, 1),
	15901515: {
		CastDamageAmp: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, isGroup bool) float64 {
			if isGroup {
				return 2.50
			}
			return 1.0
		},
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, _ bool) int32 {
			if isGroup && dmg > 0 {
				return part04ScaleUp(dmg, 150)
			}
			return dmg
		},
	},
	15901601: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			cnt := part04CountBuffsByType(actor, 1)
			if cnt >= 1 {
				part04ApplyDebuffWithResist(e, actor, target, 50000033, 2, 50, false, "part04:15901601:defdn")
			}
			if cnt >= 2 && !e.t35Draining {
				if s2 := actor.Skills[2]; s2 != nil {
					castCopy := *s2
					castCopy.IsPassive = false
					castCopy.TargetAmount = -1
					castCopy.IsAOE = true
					part04RunExtraSkill(e, actor, 2, &castCopy, target.Position, 4, false, false, "part04:15901601:follow")
				}
			}
		},
	},
	// D3-04: 暗区 6 熔火之蛸 S3 15901603：仅对本技能 +50% 命中率（HitRateDelta），伤害后再清除自身全部减益。
	15901603: {
		HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if castSk != nil && ownerSk != nil && castSk == ownerSk {
				return 500
			}
			return 0
		},
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil {
				part04PulseCrit(e, actor, 10000)
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				e.removeFighterBuffsByTypeLocked(actor, 2, -1)
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	// D3-03: 暗区 5 塞壬回声被动 15901704：对热熔(Element=1)伤害 +50% 须注册在 HolderDamageAmp。
	15901704: {
		HolderDamageAmp: func(e *CombatEngine, _, target *CombatFighter, _, _ *CombatSkill, _ bool) float64 {
			if e != nil && e.passivesDisabled {
				return 1.0
			}
			if target != nil && target.Element == 1 {
				return 1.50
			}
			return 1.0
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead && part04CountBuffsByType(defender, 2) < 2 {
				part04ApplyBuffDirect(e, defender, defender, 50000001, 1, "part04:15901704:atk")
				part04AdjustAllCDsLocked(defender, -1)
			}
		},
	},
	15902003: {
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e != nil && actor != nil && part04CountBuffsByType(actor, 1) > 0 {
				part04PulseCrit(e, actor, 5000)
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	},
	15902007: part04S902007Rule(true),
	15902008: part04S902007Rule(false),
	15902404: part04S902404Rule(),
	15902405: part04S902404Rule(),
	15902423: {
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e != nil && actor != nil && !part04AnyOpponentHasInf(e, actor, 1) {
				return 1.25
			}
			return 1.0
		},
	},
	15902427: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if target == nil {
				return 1.0
			}
			cnt := part04CountBuffsByType(target, 1)
			pct := 30 - cnt*10
			if pct < 0 {
				pct = 0
			}
			return 1.0 + float64(pct)/100.0
		},
	},
	15902428: {
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e == nil || actor == nil {
				return 1.0
			}
			amp := 1.0
			if !part04AnyOpponentHasInf(e, actor, 1) {
				amp += 0.25
			}
			if !part04AnyOpponentHasInf(e, actor, 2) {
				amp += 0.25
			}
			return amp
		},
	},
	15902446: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || e.executingCounter {
				return
			}
			hasB := part04CountBuffsByType(defender, 1) > 0
			hasD := part04CountBuffsByType(defender, 2) > 0
			var slot int32 = 1
			switch {
			case !hasB && !hasD:
				slot = 1
			case !hasB && hasD:
				slot = 2
			case hasB && !hasD:
				slot = 3
			default:
				slot = 2
				state := e.part04RuntimeStateLocked()
				k := part04WaveKey(e, defender)
				if last := state.s2ThrottleRound[k]; last == 0 || e.Round-last >= 2 {
					state.s2ThrottleRound[k] = e.Round
					e.t39QueueExtraTurnPostLocked(defender)
				}
			}
			if s := defender.Skills[slot]; s != nil && !s.IsPassive {
				part04RunExtraSkill(e, defender, slot, s, attacker.Position, 3, true, false, "part04:15902446:counter")
			}
		},
	},
	15902609: {
		CastDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if part04HasInfluence(target, 5102) {
				return 1.20
			}
			return 1.0
		},
	},
	15902613: part04EnemyAssistRule("random"),
	15902627: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || !e.t35Draining {
				return
			}
			part04ApplyBuffDirect(e, defender, defender, 40901302, 1, "part04:15902627:atkdn")
			part04ApplyBuffDirect(e, defender, defender, 40403105, 1, "part04:15902627:defdn")
			for _, foe := range e.t47LivingFoesLocked(defender) {
				part04ApplyBuffDirect(e, defender, foe, 50000001, 1, "part04:15902627:atkup")
			}
		},
	},
	15903002: part04S903002Rule(35),
	15903006: part04S903002Rule(50),
	15903007: part04S903002Rule(65),
	15903009: part04AoEIncomingModRule(100, true),
	15903010: part04AoEIncomingModRule(100, true),
	15903013: part04AoEIncomingModRule(30, false),
	15903014: part04AoEIncomingModRule(50, false),
	15903704: part04EnemyAssistRule("highest-atk"),
	15903707: part04Cap24MaxHPRule(),
	15903708: part04Cap24MaxHPRule(),
	15903709: part04Cap24MaxHPRule(),
	15903802: part04Debuff2ExtraTurnRule(),
	15903804: part04OnHitSelfPush5Rule(),
	15903905: part04Debuff2ExtraTurnRule(),
	15903910: part04OnHitSelfPush5Rule(),
	15904001: {
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || e.skillFWLive == nil || e.skillFWLive.currentResult == nil || e.skillFWLive.currentResult.KnockbackLandedCount < 1 {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(actor) {
				part04ApplyDebuffWithResist(e, actor, foe, 50000049, 2, 100, false, "part04:15904001:spddn")
			}
		},
	},
	15904002: part04Debuff2ExtraTurnRule(),
	15904004: part04OnHitSelfPush5Rule(),
	15903805: {
		HolderDamageAmp: func(_ *CombatEngine, holder, _ *CombatFighter, _, _ *CombatSkill, _ bool) float64 {
			return 1.0 + 0.10*float64(part04CountBuffsByType(holder, 2))
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || castSk == nil || castSk.BoxType != 1 {
				return
			}
			for _, pair := range [][2]int32{{10003, 50000351}, {10002, 50000331}, {10001, 50000311}} {
				if !part04HasInfluence(actor, pair[0]) {
					continue
				}
				transferred := false
				for _, target := range targets {
					if target != nil && !target.IsDead && target.Side != actor.Side {
						part04ApplyDebuffWithResist(e, actor, target, pair[1], 1, 100, false, "part04:15903805:dot")
						transferred = true
					}
				}
				if transferred {
					part04RemoveBuffsByInfluenceLocked(e, actor, pair[0])
				}
			}
		},
	},
	15904102: {
		DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.50 },
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04ApplyDebuffWithResist(e, actor, target, 50000331, 2, 100, true, "part04:15904102:shock")
			}
		},
	},
	15904103: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			var best *CombatFighter
			var bestNum, bestDen int64
			for _, foe := range e.t47LivingFoesLocked(actor) {
				mhp := int64(foe.EffectiveMaxHP())
				if mhp > 0 && (best == nil || int64(foe.HP)*bestDen > bestNum*mhp) {
					best, bestNum, bestDen = foe, int64(foe.HP), mhp
				}
			}
			if best != nil {
				// 原文：「使用『精准制伏』进行追加攻击」（50% 穿防 + 无视命中与状态抗性电击 2t），
				// 对应 15904102，而非普攻 Skills[1]。
				followSk := skillFullFighterHoldsSkillLocked(actor, 15904102)
				if followSk == nil {
					followSk = part04SyntheticSkill(15904102, 1, 1, 1, 1.0, actor.Side == SideEnemy)
				}
				part04RunExtraSkill(e, actor, 2, followSk, best.Position, 4, false, false, "part04:15904103:follow")
			}
		},
	},
	15904104: {
		// 50% 贯穿防御已由 t115/t126 通用贯穿链单一承接，不再重复配置 DefPierce(0.50)。
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				st := e.part04RuntimeStateLocked()
				k := part04Key(e, actor)
				st.radarBurnUntilEnd[k] = true
				// 常规自身回合施放后本回合末先过一次 TurnEnd(2->1)，持续至下一次自身回合结束(1->0)清除；
				// 若为非自身回合额外行动触发，则至下次自身回合结束(1->0)清除。
				if !isExtraAction && e.CurrentActor == actor {
					st.radarBurnTurnsLeft[k] = 2
				} else {
					st.radarBurnTurnsLeft[k] = 1
				}
			}
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead && attacker != nil && !attacker.IsDead && e.part04RuntimeStateLocked().radarBurnUntilEnd[part04Key(e, defender)] {
				part04ApplyDebuffWithResist(e, defender, attacker, 50000351, 1, 50, false, "part04:15904104:burn")
			}
		},
	},
	15904105: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			// 原文：「自身回合行动中若受到攻击，则有 50% 的概率对自身造成〈攻击力下降〉〈命中率下降〉〈暴击率下降〉状态中的随机 1 种，持续 2 回合」
			// skillfw_live_cast.go 在 isExtraAction（含反击）期间保留 CurrentActor 为当前回合行动者，
			// 因此仅需检查 e.CurrentActor == defender，不能用 || e.executingCounter 放行非自身回合的群反。
			if e.CurrentActor != defender {
				return
			}
			if !e.rollActiveBuffProbabilityLocked(defender, 50, "part04:15904105:selfdebuff:prob", 0) {
				return
			}
			pool := []int32{50000017, 50000065, 50000081}
			idx := e.rollUniformIndexLocked(defender, int32(len(pool)), SkillFWRollAxisTrigger, "part04:15904105:selfdebuff:pick", "part04:15904105", 0)
			part04ApplyBuffDirect(e, defender, defender, pool[idx], 2, "part04:15904105:selfdebuff")
		},
		CastDamageAmp: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e != nil && actor != nil && e.part04RuntimeStateLocked().followupDmgAmp[part04Key(e, actor)] {
				return 2.0
			}
			return 1.0
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			if isExtraAction {
				state.followupDmgAmp[k] = true
			} else {
				delete(state.followupDmgAmp, k)
			}
		},
	},
	15904107: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && target != nil && !target.IsDead && target.Side != actor.Side && part04HasInfluence(target, 109) && !e.t35Draining {
				if s2 := actor.Skills[2]; s2 != nil && !s2.IsPassive {
					part04RunExtraSkill(e, actor, 2, s2, target.Position, 4, false, false, "part04:15904107:follow")
				}
			}
		},
	},
	15904203: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead && attacker != nil && !attacker.IsDead && part04HasShield(defender) {
				part04ApplyDebuffWithResist(e, defender, attacker, 50000331, 2, 100, false, "part04:15904203:shock")
			}
		},
	},
	// D2-02: 黄章鱼 P1 被动 15904207：敌方无均衡型(Career=3) 时自身防御力 +30%。
	15904207: part04KrakenPassiveRule(3, true, false, false),
	15904208: part04KrakenPassiveRule(1, false, false, true),
	15904303: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || !part04HasShield(defender) || e.executingCounter {
				return
			}
			rk := part04RoundKey(e, defender)
			state := e.part04RuntimeStateLocked()
			if state.s2016CounterRound[rk] {
				return
			}
			state.s2016CounterRound[rk] = true
			if s1 := defender.Skills[1]; s1 != nil && !s1.IsPassive {
				part04RunExtraSkill(e, defender, 1, s1, attacker.Position, 3, true, false, "part04:15904303:counter")
			}
		},
	},
	15904305: {
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side || e.t35Draining {
				return
			}
			if mhp := target.EffectiveMaxHP(); mhp > 0 && int64(target.HP)*2 < int64(mhp) {
				if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, actor, 1, s1, target.Position, 4, false, false, "part04:15904305:follow")
				}
			}
		},
	},
	15904307: part04KrakenPassiveRule(1, false, true, false),
	15904308: part04KrakenPassiveRule(4, false, false, true),

	15904503: {DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.50 }},
	15904506: {DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.60 }},
	15904507: {DefPierce: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return 0.70 }},
	15904510: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || attacker.Side == defender.Side || e.executingCounter {
				return
			}
			s3 := defender.Skills[3]
			s2 := defender.Skills[2]
			if s3 != nil && s3.CurrentCD > 0 && s2 != nil && !s2.IsPassive && s2.CurrentCD == 0 {
				if part04RunExtraSkill(e, defender, 2, s2, attacker.Position, 3, true, false, "part04:15904510:counter") {
					if s2.Cooldown > 0 {
						s2.CurrentCD = s2.Cooldown
					} else {
						s2.CurrentCD = 3
					}
				}
			}
		},
	},
	15904601: part04S904601Rule(),
	15904604: part04S904601Rule(),
	15904603: part04S904603Rule(0.75, false, 0),
	15904606: part04S904603Rule(0.75, true, 1.0),
	15904607: part04S904603Rule(1.00, true, 1.0),
	15904610: {
		IncomingDR: func(_ *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if !ignoreDR && dmg > 0 && part04HasShield(defender) {
				return part04ScaleDR(dmg, 15)
			}
			return dmg
		},
	},
	15904637: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead && !part04HasInfluence(defender, 5102) && !part04HasInfluence(defender, 5101) {
				part04ApplyBuffDirect(e, defender, defender, 50000005, 2, "part04:15904637:defup")
			}
		},
	},
	15904638: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead && !part04HasInfluence(defender, 5102) && !part04HasInfluence(defender, 5101) {
				part04ApplyBuffDirect(e, defender, defender, 50000005, 2, "part04:15904638:defup")
			}
		},
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if part04CountBuffsByType(actor, 2) < 3 {
				return 1.35
			}
			return 1.0
		},
	},
	15904702: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil {
				return
			}
			for _, foe := range e.t47LivingFoesLocked(actor) {
				if part04CountBuffsByType(foe, 2) > 0 {
					syn := part04SyntheticSkill(sk.OverviewID, sk.SkillLevel, 1, -1, 1.0, actor.Side == SideEnemy)
					part04RunExtraSkill(e, actor, 2, syn, foe.Position, 4, true, false, "part04:15904702:follow")
					for _, f2 := range e.t47LivingFoesLocked(actor) {
						part04ApplyDebuffWithResist(e, actor, f2, 40403105, 2, 100, false, "part04:15904702:defdn")
					}
					return
				}
			}
			_ = targets
		},
	},
	15905002: {
		PostHit: func(e *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ int32, wasCrit bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || !wasCrit {
				return
			}
			// 原文「暴击时减少 1 回合冷却」是施放级效果：15905002 是
			// targetAmount=-1 的全体群攻，PostHit 会按命中目标逐个触发；
			// 若直接在这里减 CD，暴击 N 个目标就会减 N 回合（实测 2~3）。
			// 用本次施放 CastID 做幂等门：同一施放最多减 1 回合。
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			var castID uint64
			if e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
				castID = e.skillFWLive.currentResult.CastID
			}
			if castID == 0 {
				// 非 live 帧（直接单测 PostHit）退化为波次+回合+技能槽，
				// 仍保证同一次施放多目标只减 1 回合。
				castID = uint64(uint32(e.Wave))<<48 | uint64(uint32(e.Round))<<32 | uint64(uint32(15905002))
			}
			if state.s5002CritCast[k] == castID {
				return
			}
			state.s5002CritCast[k] = castID
			part04AdjustAllCDsLocked(actor, -1)
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, actor)
			if state.puppetStacks[k] < 10 {
				state.puppetStacks[k]++
			}
		},
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if e == nil || holder == nil {
				return nil
			}
			st := e.part04RuntimeStateLocked().puppetStacks[part04Key(e, holder)]
			if st <= 0 {
				return nil
			}
			return []AttrModifier{
				{Enum: config.BuffAttrAtkVary, Value: st * 150},
				{Enum: config.BuffAttrDefVary, Value: st * 150},
			}
		},
	},
	15905003: {
		CritDamageDelta: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) int32 { return 1000 },
	},
	15905004: {
		PassiveDerived: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) []AttrModifier {
			return []AttrModifier{{Enum: config.BuffAttrCritMul, Value: 500}}
		},
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, castSk, _ *CombatSkill, dmg int32, _ bool, _ bool) int32 {
			if e != nil && defender != nil && dmg > 0 && castSk != nil && !castSk.IsPassive && e.CurrentActor == defender {
				return part04ScaleUp(dmg, 30)
			}
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || part04CountBuffsByType(defender, 2) >= 3 {
				return
			}
			part04ApplyBuffDirect(e, defender, defender, 50000009, 2, "part04:15905004:crit")
			part04ApplyBuffDirect(e, defender, defender, 50000087, 2, "part04:15905004:critres")
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ []*CombatFighter, directKills int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead && directKills > 0 {
				e.t39QueueExtraTurnLocked(actor)
			}
		},
	},
	15905103: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, res *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			killed := 0
			for _, ally := range part04SortedLivingTeam(e, actor.Side) {
				if ally != actor {
					wasAlive := !ally.IsDead
					ally.HP = 0
					ally.IsDead = true
					counted := e.registerKillLocked(ally, wasAlive)
					if e.finishDeathLocked(ally, wasAlive, counted) {
						killed++
						if res != nil {
							res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: ally.Side, Pos: ally.Position})
						}
					}
				}
			}
			if res != nil && killed > 0 {
				res.AllEnemiesDead = e.checkVictoryLocked()
			}
			tgt := part04FirstLivingEnemy(e, actor, targets)
			if tgt == nil {
				return
			}
			for i := 0; i < killed; i++ {
				syn := part04SyntheticSkill(15905104, 1, 1, -1, 1.0, actor.Side == SideEnemy)
				part04RunExtraSkill(e, actor, 1, syn, tgt.Position, 4, true, false, "part04:15905103:scorn"+itoa32(int32(i+1)))
			}
		},
	},
	15905105: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			e.addProceedingLocked(defender, 0.05)
			rk := part04RoundKey(e, defender)
			state := e.part04RuntimeStateLocked()
			if state.s5105CounterRound[rk] {
				return
			}
			state.s5105CounterRound[rk] = true
			e.removeFighterBuffsByTypeLocked(defender, 2, 1)
			if attacker != nil && !attacker.IsDead && !e.executingCounter {
				if s1 := defender.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, defender, 1, s1, attacker.Position, 3, true, false, "part04:15905105:counter")
				}
			}
		},
	},
	15910205: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, isGroup bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || !isGroup || e.executingCounter || passiveSk == nil {
				return
			}
			foes := e.t47LivingFoesLocked(defender)
			if len(foes) == 0 {
				return
			}
			tPos := foes[0].Position
			if attacker != nil && !attacker.IsDead && attacker.Side != defender.Side {
				tPos = attacker.Position
			}
			syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, -1, 1.0, defender.Side == SideEnemy)
			part04RunExtraSkill(e, defender, 2, syn, tPos, 3, true, false, "part04:15910205:counter")
			foes = e.t47LivingFoesLocked(defender)
			if len(foes) > 0 && e.rollActiveBuffProbabilityLocked(defender, 30, "part04:15910205:stun:prob", 0) {
				part04ApplyDebuffWithResist(e, defender, foes[e.rollUniformIndexLocked(defender, int32(len(foes)), SkillFWRollAxisTargetSelection, "part04:15910205:stun:pick", "part04:15910205", 0)], 50000201, 1, 100, false, "part04:15910205:stun")
			}
		},
	},
	15910601: {
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || part04CountBuffsByType(actor, 1) == 0 {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				if s3 := actor.Skills[3]; s3 != nil && !s3.IsPassive {
					part04RunExtraSkill(e, actor, 3, s3, tgt.Position, 4, false, false, "part04:15910601:dark")
				}
			}
		},
	},
	15910604: {
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			state.s10604Hits[k]++
			if state.s10604Hits[k]%5 == 0 {
				e.removeFighterBuffsByTypeLocked(defender, 2, 1)
			}
		},
	},
	15920704: part04EnemyAssistRule("random"),
	15980103: {
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, passiveSk *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || passiveSk == nil || e.t35Draining {
				return
			}
			mhp := defender.EffectiveMaxHP()
			if mhp <= 0 {
				return
			}
			foes := e.t47LivingFoesLocked(defender)
			if len(foes) == 0 {
				return
			}
			state := e.part04RuntimeStateLocked()
			k := part04Key(e, defender)
			tPos := foes[0].Position
			if attacker != nil && !attacker.IsDead && attacker.Side != defender.Side {
				tPos = attacker.Position
			}
			trig := false
			if !state.threshold70Used[k] && int64(defender.HP)*100 < int64(mhp)*70 {
				state.threshold70Used[k] = true
				trig = true
			} else if !state.threshold30Used[k] && int64(defender.HP)*100 < int64(mhp)*30 {
				state.threshold30Used[k] = true
				trig = true
			}
			if trig {
				syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, -1, 1.5, defender.Side == SideEnemy)
				part04RunExtraSkill(e, defender, 2, syn, tPos, 4, false, false, "part04:15980103:waltz")
				for _, foe := range e.t47LivingFoesLocked(defender) {
					e.removeFighterBuffsByTypeLocked(foe, 1, -1)
					part04ApplyDebuffWithResist(e, defender, foe, 50000231, 1, 100, false, "part04:15980103:sil")
				}
			}
		},
	},
	15980111: part04HarpS1Rule(),
	15980112: part04HarpS1Rule(),
	15980113: part04HarpS1Rule(),
	15980114: part04HarpS1Rule(),
	15980115: part04HarpS1Rule(),
	15980116: part04HarpS1Rule(),
	15980117: part04HarpS1Rule(),
	15980151: part04ElemAffinityPassiveRule(2, 1, 3, 250, true),
	15980152: part04ElemAffinityPassiveRule(2, 1, 3, 500, true),
	15980241: part04ShareAllyCounterRule(30, 50, false),
	15980242: part04ShareAllyCounterRule(30, 50, false),
	15980243: part04ShareAllyCounterRule(30, 50, false),
	15980316: part04S980316Rule(),
	15980317: part04S980316Rule(),
	15980331: part04S980331Rule(),
	15980332: part04S980331Rule(),
	15980333: part04S980331Rule(),
	15980334: part04S980331Rule(),
	15980335: part04S980331Rule(),
	15980336: part04S980331Rule(),
	15980337: part04S980331Rule(),
	15980421: part04S980421Rule(false),
	15980422: part04S980421Rule(false),
	15980423: part04S980421Rule(false),
	15980424: part04S980421Rule(false),
	15980425: part04S980421Rule(false),
	15980426: part04S980421Rule(true),
	15980427: part04S980421Rule(true),
	15980442: part04S980442Rule(250),
	15980443: part04S980442Rule(500),
	15981651: part04ShareAllyCounterRule(30, 30, false),
	15981652: part04ShareAllyCounterRule(30, 30, false),
	15981653: part04ShareAllyCounterRule(30, 40, false),
	15981654: part04ShareAllyCounterRule(30, 40, false),
	15981655: part04ShareAllyCounterRule(30, 50, false),
	15981656: part04ShareAllyCounterRule(30, 60, true),
	15981666: part04S981666Rule(250),
	15981667: part04S981666Rule(500),
	15981805: {
		PreCast: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if actor != nil && actor.HP > 1 {
				skillFullSacrificeSelfHPLocked(actor, actor.HP*30/100)
			}
		},
	},
	// 15981806 的 50% 贯穿防御已由 t115/t126 通用贯穿链单一承接，不再重复叠加 DefPierce(0.50)。
	15981821: part04Extra30AmpRule(),
	15981822: part04Extra30AmpRule(),
	15981823: part04Extra30AmpRule(),
	15981824: part04Extra30AmpRule(),
	15981851: part04Extra30AmpRule(),
	15981852: part04Extra30AmpRule(),
	15981853: part04Extra30AmpRule(),
	15981854: part04Extra30AmpRule(),
	15981855: part04Extra30AmpRule(),
	15981841: part04EnemyAssistRule("random"),
	15981842: part04EnemyAssistRule("random"),
	15981843: part04EnemyAssistRule("random"),
	15981861: part04TwinWhitePassiveRule(200, 8, false, false),
	15981862: part04TwinWhitePassiveRule(300, 8, false, false),
	15981863: part04TwinWhitePassiveRule(300, 8, false, false),
	15981864: part04TwinWhitePassiveRule(300, 12, false, true),
	15981870: part04TwinWhitePassiveRule(300, 12, true, true),
	15981865: part04TwinBlackPassiveRule(3, 0),
	15981866: part04TwinBlackPassiveRule(2, 0),
	15981867: part04TwinBlackPassiveRule(1, 32000),
	15981868: part04TwinBlackPassiveRule(1, 24000),
	15981869: part04TwinBlackPassiveRule(1, 18000),
	15981871: part04ElemAffinityPassiveRule(1, 2, 3, 250, false),
	15981872: part04ElemAffinityPassiveRule(1, 2, 3, 250, false),
	15981873: part04ElemAffinityPassiveRule(1, 2, 3, 500, false),
	15981874: part04ElemAffinityPassiveRule(1, 2, 3, 500, false),
}

func part04S901017Pierce(e *CombatEngine, actor *CombatFighter) float64 {
	if e == nil || actor == nil || skillFullFighterHoldsSkillLocked(actor, 15901017) == nil {
		return 0
	}
	for _, foe := range e.t47LivingFoesLocked(actor) {
		if !part04HasShield(foe) {
			return 0.50
		}
	}
	return 0
}

func part04S901202Rule(prob int32, withUnbuff bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			for _, t := range targets {
				if t != nil && !t.IsDead && t.Side != actor.Side {
					e.removeFighterBuffsByTypeLocked(t, 1, 1)
					e.removeFighterBuffsByTypeLocked(t, 1, 1)
				}
			}
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			part04ApplyDebuffWithResist(e, actor, target, 40901302, 2, prob, false, "part04:15901202:atkdn")
			if withUnbuff {
				part04ApplyDebuffWithResist(e, actor, target, 50000271, 2, prob, false, "part04:15901208:unbuff")
			}
		},
	}
}

func part04S901210Rule(cleanseThresh int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			if part04CountBuffsByType(defender, 2) >= cleanseThresh {
				e.removeFighterBuffsByTypeLocked(defender, 2, -1)
			}
			if attacker != nil && !attacker.IsDead && part04CountBuffsByType(attacker, 2) > 0 && !e.executingCounter {
				if s1 := defender.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, defender, 1, s1, attacker.Position, 3, true, false, "part04:15901210:counter")
				}
			}
		},
	}
}

func part04BonusMaxHpPct(e *CombatEngine, actor, target *CombatFighter, pct float64, res *SkillExecutionResult) {
	if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
		if phase3bS03IgnoresMaxHpBonusDamage(e, target) || phase3bImmuneToMaxHPDmgLocked(e, target) {
			return
		}
		if raw := int32(float64(target.EffectiveMaxHP()) * pct); raw > 0 {
			skillFullDealBonusDamageLocked(e, actor, target, raw, res)
		}
	}
}

func part04BonusCurrHpPct(e *CombatEngine, actor, target *CombatFighter, pct float64, res *SkillExecutionResult) {
	if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
		if raw := int32(float64(target.HP) * pct); raw > 0 {
			skillFullDealBonusDamageLocked(e, actor, target, raw, res)
		}
	}
}

func part04S9014ShareRule(stPushAll, checkS3ReadyDR bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if dmg <= 0 {
				return dmg
			}
			if isGroup {
				dmg = part04ScaleUp(dmg, 40)
			}
			if checkS3ReadyDR && !ignoreDR && defender != nil {
				if s3 := defender.Skills[3]; s3 != nil && !s3.IsPassive && s3.CurrentCD == 0 {
					dmg = part04ScaleDR(dmg, 30)
				}
			}
			_ = e
			return dmg
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, isGroup, _ bool, _ *SkillExecutionResult) {
			if stPushAll && e != nil && defender != nil && !defender.IsDead && !isGroup {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					e.addProceedingLocked(ally, 0.15)
				}
			}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			phase3bS03S9014HolderPostCastLocked(e, actor, castSk, passiveSk, res)
		},
	}
}

func part04S9015BossRule(baseDR, stepDR int32, cleanseCnt int) SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || e == nil || defender == nil {
				return dmg
			}
			allies := part04SortedLivingTeam(e, defender.Side)
			var cnt int32
			for _, inf := range []int32{5101, 5102, 5107} {
				for _, a := range allies {
					if part04HasInfluence(a, inf) {
						cnt++
						break
					}
				}
			}
			dr := baseDR - cnt*stepDR
			if dr <= 0 {
				return dmg
			}
			return part04ScaleDR(dmg, dr)
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead {
				e.removeFighterBuffsByTypeLocked(defender, 2, cleanseCnt)
			}
		},
	}
}

func part04S902007Rule(loseHPOnAllyDeath bool) SkillFullModifierRule {
	_ = loseHPOnAllyDeath
	return SkillFullModifierRule{
		IncomingDR: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, _ bool, ignoreDR bool) int32 {
			if ignoreDR || dmg <= 0 || e == nil || defender == nil {
				return dmg
			}
			for _, ally := range part04SortedLivingTeam(e, defender.Side) {
				if ally != defender {
					return part04ScaleDR(dmg, 30)
				}
			}
			return dmg
		},
		HolderDamageAmp: func(_ *CombatEngine, _, target *CombatFighter, _, _ *CombatSkill, _ bool) float64 {
			if target != nil && target.Element == 3 {
				return 1.50
			}
			return 1.0
		},
		OnAttackedHit: func(e *CombatEngine, defender, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, isGroup, _ bool, _ *SkillExecutionResult) {
			if e != nil && defender != nil && !defender.IsDead && !isGroup {
				for _, ally := range part04SortedLivingTeam(e, defender.Side) {
					if ally != defender {
						e.addProceedingLocked(ally, 0.30)
					}
				}
			}
		},
	}
}

func part04AnyOpponentHasInf(e *CombatEngine, actor *CombatFighter, inf int32) bool {
	for _, foe := range e.t47LivingFoesLocked(actor) {
		if part04HasInfluence(foe, inf) {
			return true
		}
	}
	return false
}

func part04S903002Rule(prob int32) SkillFullModifierRule {
	pool := []int32{50000017, 50000033, 50000081, 50000083}
	return SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			perm := e.rollPermIndicesLocked(target, len(pool), 2, SkillFWRollAxisTrigger, "part04:15903002:pick", "part04:15903002")
			for i := 0; i < 2; i++ {
				part04ApplyDebuffWithResist(e, actor, target, pool[perm[i]], 2, prob, false, "part04:15903002")
			}
		},
	}
}

func part04AoEIncomingModRule(pct int32, isIncrease bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		IncomingDR: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill, _ *CombatSkill, dmg int32, isGroup, ignoreDR bool) int32 {
			if dmg <= 0 || !isGroup {
				return dmg
			}
			if isIncrease {
				return part04ScaleUp(dmg, pct)
			}
			if ignoreDR {
				return dmg
			}
			return part04ScaleDR(dmg, pct)
		},
	}
}

func part04S904601Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead || sk == nil || !part04HasShield(actor) {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				part04RunExtraSkill(e, actor, 1, sk, tgt.Position, 4, false, false, "part04:15904601:follow")
			}
		},
	}
}

func part04S904603Rule(shieldAmp float64, cannotCrit bool, pierce float64) SkillFullModifierRule {
	return SkillFullModifierRule{
		CannotCrit: func(_ *CombatEngine, _ *CombatFighter, _ *CombatSkill) bool { return cannotCrit },
		DefPierce:  func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) float64 { return pierce },
		CastDamageAmp: func(_ *CombatEngine, actor, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if part04HasShield(actor) {
				return 1.0 + shieldAmp
			}
			return 1.0
		},
	}
}

func part04HarpS1Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			if tgt := part04FirstLivingEnemy(e, actor, targets); tgt != nil {
				if helper := part04PickAssistAlly(e, actor, "random"); helper != nil {
					part04RunAssistSlot1(e, helper, tgt, "part04:1598011x:assist")
				}
			}
			// D1-08: 遍历全部受击目标，只要任一目标存在〈诅咒〉(5998) 即触发「悼亡协奏曲」。
			for _, t := range targets {
				if t == nil || t.IsDead || t.Side == actor.Side || !part04HasInfluence(t, 5998) {
					continue
				}
				if s3 := actor.Skills[3]; s3 != nil {
					var concerto *CombatSkill
					if !s3.IsPassive {
						concerto = s3
					} else if s3.OverviewID >= 15980131 && s3.OverviewID <= 15980137 {
						concerto = skillFWCloneLiveSkill(s3)
						concerto.IsPassive = false
					}
					if concerto != nil {
						part04RunExtraSkill(e, actor, 3, concerto, t.Position, 4, false, false, "part04:1598011x:concerto")
						return
					}
				}
			}
		},
	}
}

func part04ShareAllyCounterRule(sharePct, counterProb int32, trackStack bool) SkillFullModifierRule {
	_ = sharePct // 30% 友军分担由 residual_named_t182.go bossAuditSharePct 承接（D1-05）。
	rule := SkillFullModifierRule{
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ int32, _ bool, isGroup, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead || attacker == nil || attacker.IsDead || isGroup || e.executingCounter {
				return
			}
			for i, ally := range part04SortedLivingTeam(e, defender.Side) {
				if ally != defender && e.rollActiveBuffProbabilityLocked(ally, counterProb, "part04:sharecounter", uint16(i)) {
					if s1 := ally.Skills[1]; s1 != nil && !s1.IsPassive {
						part04RunExtraSkill(e, ally, 1, s1, attacker.Position, 3, true, false, "part04:sharecounter:"+itoa32(ally.ID))
					}
				}
			}
		},
	}
	if trackStack {
		// D1-05: 15981656 每次触发反击叠加 +15% 攻击命中率与 +15% 状态命中（上限 10 层），下次攻击后由 bossAuditAfterAttackCompleteLocked 清除。
		rule.PassiveDerived = func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			stacks := e.bossAudit15981656StacksLocked(holder)
			if stacks <= 0 {
				return nil
			}
			return []AttrModifier{{Enum: config.BuffAttrAcc, Value: stacks * 150}}
		}
		rule.HitRateDelta = func(e *CombatEngine, actor, _ *CombatFighter, castSk, _ *CombatSkill) int32 {
			if castSk == nil || castSk.IsPassive {
				return 0
			}
			return e.bossAudit15981656StacksLocked(actor) * 150
		}
	}
	return rule
}

func part04S980316Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || t225CountDebuffs(actor) >= 2 {
				return
			}
			part04AdjustAllCDsWithResultLocked(e, actor, -1, res)
		},
	}
}

// D1-10: 人马 S3 15980331..37「对敌方全体造成伤害，清除自身所有减益状态」：自清减益须在伤害与电击引爆之后执行。
func part04S980331Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e != nil && actor != nil && target != nil && !target.IsDead && target.Side != actor.Side {
				part04DetonateShockLocked(e, actor, target, 1.0, res)
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e != nil && actor != nil && !actor.IsDead {
				e.removeFighterBuffsByTypeLocked(actor, 2, -1)
			}
		},
	}
}

func part04S980421Rule(withBindDispel bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill, _ int32, _ bool, _ *SkillExecutionResult) {
			if e == nil || actor == nil || target == nil || target.IsDead || target.Side == actor.Side {
				return
			}
			if withBindDispel {
				e.removeFighterBuffsByTypeLocked(target, 1, 2)
			}
			if part04HasInfluence(target, 109) {
				part04ApplyDebuffWithResist(e, actor, target, 50000201, 1, 100, false, "part04:15980421:stun")
			}
			if withBindDispel && part04HasInfluence(target, 5109) {
				e.removeFighterBuffsByTypeLocked(target, 1, 2)
			}
		},
	}
}

func part04Extra30AmpRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		CastDamageAmp: func(e *CombatEngine, _ *CombatFighter, _ *CombatFighter, _ *CombatSkill, _ bool) float64 {
			if e != nil && e.t35Draining {
				return 1.30
			}
			return 1.0
		},
	}
}

func part04TwinWhitePassiveRule(defPermille, hitPct int32, withBelow50Extra, withDefDownAura bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		PassiveDerived: func(e *CombatEngine, holder *CombatFighter, _ *CombatSkill) []AttrModifier {
			if withDefDownAura {
				phase3bS04SyncTwinWhiteDefAuraLocked(e, holder)
			}
			return []AttrModifier{{Enum: config.BuffAttrDefVary, Value: defPermille}}
		},
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if withDefDownAura {
				phase3bS04SyncTwinWhiteDefAuraLocked(e, actor)
			}
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dealtDmg int32, _ bool, _ bool, _ bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			if withDefDownAura {
				phase3bS04SyncTwinWhiteDefAuraLocked(e, defender)
			}
			mhp := defender.EffectiveMaxHP()
			if mhp > 0 && int64(dealtDmg)*100 < int64(mhp)*int64(hitPct) && !e.t35Draining {
				if foes := e.t47LivingFoesLocked(defender); len(foes) > 0 {
					tPos := foes[0].Position
					if attacker != nil && !attacker.IsDead && attacker.Side != defender.Side {
						tPos = attacker.Position
					}
					if s2 := defender.Skills[2]; s2 != nil && !s2.IsPassive {
						part04RunExtraSkill(e, defender, 2, s2, tPos, 4, false, false, "part04:15981861:grow")
					}
				}
			}
			if withBelow50Extra {
				state := e.part04RuntimeStateLocked()
				k := part04Key(e, defender)
				if !state.onceBelow50Used[k] && mhp > 0 && int64(defender.HP)*2 < int64(mhp) {
					state.onceBelow50Used[k] = true
					e.t39QueueExtraTurnPostLocked(defender)
				}
			}
		},
	}
}

func part04TwinBlackPassiveRule(debuffThresh, dmgThreshold int32) SkillFullModifierRule {
	return SkillFullModifierRule{
		// D1-06: 原文「希尔娜存在 >=N 个减益状态时受到攻击，自身对攻击者进行反击」——受击方为白双子希尔娜，挂 AllyOnAttackedHit。
		AllyOnAttackedHit: func(e *CombatEngine, defender, attacker, holder *CombatFighter, castSk, _ *CombatSkill, _ int32, _, _, landed bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || !landed || holder == nil || holder.IsDead || defender == nil || defender == holder {
				return
			}
			if attacker == nil || attacker.IsDead || attacker.Side == holder.Side || !e.t296AllowCounterLocked(attacker, castSk) || t225HasControl(holder) {
				return
			}
			if bossAuditIsWhiteTwin(defender) && bossAuditCountDebuffs(defender) >= debuffThresh {
				if s1 := holder.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, holder, 1, s1, attacker.Position, 3, true, false, "part04:15981865:counter")
				}
			}
		},
		OnAttackedHit: func(e *CombatEngine, defender, attacker *CombatFighter, _ *CombatSkill, _ *CombatSkill, dealtDmg int32, _ bool, _ bool, landed bool, _ *SkillExecutionResult) {
			if e == nil || defender == nil || defender.IsDead {
				return
			}
			if dmgThreshold > 0 && dealtDmg > dmgThreshold && !e.t35Draining {
				if foes := e.t47LivingFoesLocked(defender); len(foes) > 0 {
					tPos := foes[0].Position
					if attacker != nil && !attacker.IsDead && attacker.Side != defender.Side {
						tPos = attacker.Position
					}
					if s2 := defender.Skills[2]; s2 != nil && !s2.IsPassive {
						part04RunExtraSkill(e, defender, 2, s2, tPos, 4, false, false, "part04:15981867:wild")
					}
				}
			}
			if debuffThresh == 1 && dmgThreshold == 18000 {
				// D1-06: 15981869 受到攻击后若自身存在 >=2 个减益状态，赋予自身隐匿 1 回合。
				if landed && bossAuditCountDebuffs(defender) >= 2 {
					part04ApplyBuffDirect(e, defender, defender, phase3bStateStealth, 1, "part04:15981869:stealth")
				}
				state := e.part04RuntimeStateLocked()
				k := part04Key(e, defender)
				if mhp := defender.EffectiveMaxHP(); !state.onceBelow50Used[k] && mhp > 0 && int64(defender.HP)*2 < int64(mhp) {
					state.onceBelow50Used[k] = true
					e.t39QueueExtraTurnPostLocked(defender)
				}
			}
		},
	}
}

func part04S100211Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			var best *CombatFighter
			var bestNum, bestDen int64
			for _, foe := range e.t47LivingFoesLocked(actor) {
				mhp := int64(foe.EffectiveMaxHP())
				if mhp <= 0 {
					continue
				}
				if best == nil || int64(foe.HP)*bestDen > bestNum*mhp {
					best, bestNum, bestDen = foe, int64(foe.HP), mhp
				}
			}
			if best != nil {
				if s1 := actor.Skills[1]; s1 != nil && !s1.IsPassive {
					part04RunExtraSkill(e, actor, 1, s1, best.Position, 4, false, false, "part04:15100211:follow")
				}
			}
		},
	}
}

func part04Debuff2ExtraTurnRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || isExtraAction || actor == nil || actor.IsDead {
				return
			}
			for _, t := range targets {
				if t != nil && t.Side != actor.Side && part04CountBuffsByType(t, 2) >= 2 {
					e.t39QueueExtraTurnLocked(actor)
					return
				}
			}
		},
	}
}

func part04S108302Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ *SkillExecutionResult) {
			for _, t := range targets {
				if part04HasInfluence(t, 10001) {
					part04PulseCrit(e, actor, 10000)
					return
				}
			}
		},
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			part04RestoreCrit(e, actor)
		},
	}
}
