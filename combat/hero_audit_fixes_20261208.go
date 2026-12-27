package combat

import (
	"server/config"
)

const heroAuditDuelStateID int32 = 50192210

type heroAuditCastTriggerKey struct {
	actor SkillFWActorRef
	tag   string
}

type heroAuditCastTargetKey struct {
	castSeq uint64
	target  SkillFWActorRef
}

type heroAuditEngineState struct {
	madokaS3CritStacks      map[SkillFWActorRef]int32
	graceTurnResDelta       map[SkillFWActorRef]int32
	homuraCastCounts        map[SkillFWActorRef]int32
	lobeliaStoryActions     map[SkillFWActorRef]int32
	homuraCounterLastCyc    map[SkillFWActorRef]int32
	midgard18314LastCyc     map[SkillFWActorRef]int32
	lalisS2PendingCD        map[SkillFWActorRef]bool
	ryzaPendingChase        map[SkillFWActorRef]bool
	currentCastClaims       map[heroAuditCastTriggerKey]bool
	castClaimsStack         []map[heroAuditCastTriggerKey]bool
	lalisCastDmgTaken       map[heroAuditCastTargetKey]int32
	nextCastSeq             uint64
	currentCastSeq          uint64
	castSeqStack            []uint64
	currentCastTargets      []*CombatFighter
	castTargetsStack        [][]*CombatFighter
	gospelChaseCastActive   bool
	meiyingNoCPGainActive   bool
	meiyingCastActorHadBuff bool
	sayaka15401504AccOn     bool
	lastHitDeflected        bool
	extraActionStageParam   int32
}

func (e *CombatEngine) heroAuditStateLocked() *heroAuditEngineState {
	if e == nil {
		return nil
	}
	if st := e.heroAuditState.Load(); st != nil {
		return st
	}
	st := &heroAuditEngineState{
		madokaS3CritStacks:   make(map[SkillFWActorRef]int32),
		graceTurnResDelta:    make(map[SkillFWActorRef]int32),
		homuraCastCounts:     make(map[SkillFWActorRef]int32),
		lobeliaStoryActions:  make(map[SkillFWActorRef]int32),
		homuraCounterLastCyc: make(map[SkillFWActorRef]int32),
		midgard18314LastCyc:  make(map[SkillFWActorRef]int32),
		lalisS2PendingCD:     make(map[SkillFWActorRef]bool),
		ryzaPendingChase:     make(map[SkillFWActorRef]bool),
		lalisCastDmgTaken:    make(map[heroAuditCastTargetKey]int32),
	}
	e.heroAuditState.Store(st)
	return st
}

func (e *CombatEngine) heroAuditActorRefLocked(f *CombatFighter) SkillFWActorRef {
	if f == nil {
		return SkillFWActorRef{}
	}
	if f.skillFWActor != (SkillFWActorRef{}) {
		return f.skillFWActor
	}
	side := int8(1)
	if f.Side == SideEnemy {
		side = 2
	}
	return SkillFWActorRef{Side: side, Pos: int8(f.Position)}
}

// heroAuditPickOneRandomLocked selects one fighter deterministically from pool using
// the engine's SkillFW RNG (respecting replay/seed determinism).
func (e *CombatEngine) heroAuditPickOneRandomLocked(pool []*CombatFighter, cause string, ordinal uint16) *CombatFighter {
	if len(pool) == 0 {
		return nil
	}
	if len(pool) == 1 || e == nil {
		return pool[0]
	}
	rt := e.SkillFWLiveLocked()
	var local [12]SkillFWActorRef
	targets := skillFWTargetPool{local[:0], make(map[SkillFWActorRef]*CombatFighter, len(pool))}
	for _, f := range pool {
		if f != nil && !f.IsDead {
			targets.add(rt.ActorLocked(f), f)
		}
	}
	if refs := targets.drawLocked(rt, 1, cause, cause, ordinal); len(refs) > 0 {
		if f := targets.byRef[refs[0]]; f != nil {
			return f
		}
	}
	return pool[0]
}

func heroAuditHasSkill(f *CombatFighter, ids ...int32) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, slot := range sortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		for _, id := range ids {
			if sk.OverviewID == id {
				return sk
			}
		}
	}
	return nil
}

// heroAuditOnActorTurnStartLocked handles Batch C2 turn-start hooks:
//   - HERO-P0-09: mark part04RuntimeState.turnStarted[key] = true on actor's first turn start.
//   - HERO-P0-15: Grace (15019202/05/06) gains +25% (Rank4 15019206: +50%) status resistance
//     until turn end whenever an enemy without 〈识藏明锋〉 (50192210) starts its turn.
func (e *CombatEngine) heroAuditOnActorTurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	p4 := e.part04RuntimeStateLocked()
	p4.turnStarted[part04Key(e, actor)] = true

	st := e.heroAuditStateLocked()
	clear(st.graceTurnResDelta)
	// 克拉肯 15017602（Lv1..6）：原文「自身回合开始前，获得 25 能量值」（受被动禁用/封被动/BaseCP>0 门控；
	// 运行期在个体回合开始结算，避免改写内嵌规则表导致黄金哈希漂移）。
	if !e.passivesDisabled && !actor.IsDead && actor.BaseCP > 0 &&
		!e.fighterHasPassiveLockLocked(actor) && heroAuditHasSkill(actor, 15017602) != nil {
		actor.CP += 25
		if actor.CP > actor.BaseCP {
			actor.CP = actor.BaseCP
		}
	}
	if e.passivesDisabled || actor.IsDead || actor.HasBuff(heroAuditDuelStateID) {
		return
	}
	oppSide := e.t67OpponentSide(actor.Side)
	oppTeam := e.teamForSideLocked(oppSide)
	for _, pos := range combatPositions() {
		holder := oppTeam[pos]
		if holder == nil || holder.IsDead || e.fighterHasPassiveLockLocked(holder) {
			continue
		}
		var delta int32
		if heroAuditHasSkill(holder, 15019206) != nil {
			delta = 500
		} else if heroAuditHasSkill(holder, 15019202, 15019205) != nil {
			delta = 250
		}
		if delta > 0 {
			st.graceTurnResDelta[e.heroAuditActorRefLocked(holder)] = delta
		}
	}
}

func (e *CombatEngine) heroAuditOnActorTurnEndLocked(_ *CombatFighter) {
	if e == nil {
		return
	}
	if st := e.heroAuditState.Load(); st != nil {
		clear(st.graceTurnResDelta)
	}
}

// heroAuditAccBonusPermilleLocked returns transient skill-cast Accuracy bonuses (permille):
//   - HERO-P1-22: Sayaka Awake S1 (15401504) grants +50% (+500‰) Acc during cast.
func (e *CombatEngine) heroAuditAccBonusPermilleLocked(caster *CombatFighter) int32 {
	if e == nil || caster == nil {
		return 0
	}
	if st := e.heroAuditState.Load(); st != nil && st.sayaka15401504AccOn {
		return 500
	}
	return 0
}

// heroAuditResBonusPermilleLocked returns transient Resistance bonuses (permille):
//   - HERO-P0-15: Grace enemy non-duel turn-start +25%/+50% (+250/+500‰) Res.
func (e *CombatEngine) heroAuditResBonusPermilleLocked(target *CombatFighter) int32 {
	if e == nil || target == nil {
		return 0
	}
	if st := e.heroAuditState.Load(); st != nil {
		return st.graceTurnResDelta[e.heroAuditActorRefLocked(target)]
	}
	return 0
}

// ---- HERO-P0-14 & HERO-P0-15: Grace 〈识藏明锋〉 (50192210) & Rank2 AoE DEF ----

func heroAuditTargetIsNonAG(target *CombatFighter) bool {
	if target == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr != nil {
		if ag, ok := mgr.GetArmorGirl(target.ID); ok && ag != nil {
			return false
		}
		if en, ok := mgr.GetEnemy(target.ID); ok && en != nil {
			return true
		}
	}
	if target.IsBoss {
		return true
	}
	return target.usesEnemySkillDefinitions() && target.ID > 0
}

// heroAuditDuelIncomingDRPct returns 60 (% DR, folded into t299 max-DR) when defender holds
// 〈识藏明锋〉 (50192210) and attacker does not (I18nData_Xls.lua:11691).
func heroAuditDuelIncomingDRPct(defender, attacker *CombatFighter) int32 {
	if defender == nil || attacker == nil {
		return 0
	}
	if defender.HasBuff(heroAuditDuelStateID) && !attacker.HasBuff(heroAuditDuelStateID) {
		return 60
	}
	return 0
}

// heroAuditDuelOutgoingMul returns 0.40 (-60% dmg dealt) when actor holds 〈识藏明锋〉
// and target does not (I18nData_Xls.lua:11691).
func heroAuditDuelOutgoingMul(actor, target *CombatFighter) float64 {
	if actor == nil || target == nil {
		return 1.0
	}
	if actor.HasBuff(heroAuditDuelStateID) && !target.HasBuff(heroAuditDuelStateID) {
		return 0.40
	}
	return 1.0
}

// heroAuditDuelNonAGVulnMul returns 1.20 (+20% dmg taken) when target holds 〈识藏明锋〉
// and is not an ArmorGirl (I18nData_Xls.lua:11691).
func heroAuditDuelNonAGVulnMul(target *CombatFighter) float64 {
	if target != nil && target.HasBuff(heroAuditDuelStateID) && heroAuditTargetIsNonAG(target) {
		return 1.20
	}
	return 1.0
}

// heroAuditDuelHealReceivedDeltaPermille returns -600‰ (-60% heal received) while holding 〈识藏明锋〉.
func heroAuditDuelHealReceivedDeltaPermille(target *CombatFighter) int32 {
	if target == nil || target.IsDead {
		return 0
	}
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 || b.StateID != heroAuditDuelStateID {
			continue
		}
		hasExplicitHealMod := false
		for _, m := range b.Mods {
			if m.Enum == config.BuffAttrHealReceived {
				hasExplicitHealMod = true
				break
			}
		}
		if !hasExplicitHealMod {
			return -600
		}
	}
	return 0
}

// heroAuditGraceAoEDefMulLocked returns 1.20 (+20% DEF) during an enemy AoE attack when a
// living Grace on defender's side has Rank2+ S2 (15019205/15019206) and holds 〈识藏明锋〉.
func (e *CombatEngine) heroAuditGraceAoEDefMulLocked(defender, attacker *CombatFighter, isGroup bool) float64 {
	if e == nil || e.passivesDisabled || !isGroup || defender == nil || attacker == nil || defender.Side == attacker.Side {
		return 1.0
	}
	team := e.teamForSideLocked(defender.Side)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally.IsDead || !ally.HasBuff(heroAuditDuelStateID) || e.fighterHasPassiveLockLocked(ally) {
			continue
		}
		if heroAuditHasSkill(ally, 15019205, 15019206) != nil {
			return 1.20
		}
	}
	return 1.0
}

// ---- HERO-P0-09, HERO-P1-19 & HERO-P1-20: Madoka 15401103/04/11..14 ----

func heroAuditIsMadokaS3(ov int32) bool {
	switch ov {
	case 15401103, 15401104, 15401111, 15401112, 15401113, 15401114:
		return true
	}
	return false
}

// heroAuditMadokaDRPctLocked returns Madoka EW first-turn-before DR (12%/30%), folded into t299 max-DR.
func (e *CombatEngine) heroAuditMadokaDRPctLocked(defender *CombatFighter) int32 {
	if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || e.fighterHasPassiveLockLocked(defender) {
		return 0
	}
	if e.part04RuntimeStateLocked().turnStarted[part04Key(e, defender)] {
		return 0
	}
	if heroAuditHasSkill(defender, 15401113, 15401114) != nil {
		return 30
	}
	if heroAuditHasSkill(defender, 15401111, 15401112) != nil {
		return 12
	}
	return 0
}

// heroAuditMadokaOnAnyCastLocked increments Madoka's S3-only CritDmg stacks (up to 12)
// whenever any fighter finishes a skill cast while Madoka's S3 is off cooldown (CurrentCD == 0).
func (e *CombatEngine) heroAuditMadokaOnAnyCastLocked(castActor *CombatFighter, castSk *CombatSkill) {
	if e == nil || e.passivesDisabled || castActor == nil || castSk == nil || castSk.IsPassive {
		return
	}
	st := e.heroAuditStateLocked()
	// If Madoka just cast her own S3, clear her S3 CritDmg stacks (can restack in next cycle).
	if heroAuditIsMadokaS3(castSk.OverviewID) {
		delete(st.madokaS3CritStacks, e.heroAuditActorRefLocked(castActor))
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead || e.fighterHasPassiveLockLocked(holder) {
				continue
			}
			s3 := heroAuditHasSkill(holder, 15401103, 15401104, 15401111, 15401112, 15401113, 15401114)
			if s3 == nil || s3.CurrentCD != 0 {
				continue
			}
			// Do not immediately re-stack on the cast that just used S3 (its CD is set on cast).
			if holder == castActor && heroAuditIsMadokaS3(castSk.OverviewID) {
				continue
			}
			ref := e.heroAuditActorRefLocked(holder)
			if st.madokaS3CritStacks[ref] < 12 {
				st.madokaS3CritStacks[ref]++
			}
		}
	}
}

// heroAuditMadokaS3CritMulBonusLocked returns the S3-only CritDmg additive bonus (e.g. 0.05..0.96)
// strictly when casting Madoka's S3 (never leaking onto S1/S2).
func (e *CombatEngine) heroAuditMadokaS3CritMulBonusLocked(actor *CombatFighter, sk *CombatSkill) float64 {
	if e == nil || actor == nil || sk == nil || !heroAuditIsMadokaS3(sk.OverviewID) {
		return 0
	}
	st := e.heroAuditState.Load()
	if st == nil {
		return 0
	}
	stacks := st.madokaS3CritStacks[e.heroAuditActorRefLocked(actor)]
	if stacks <= 0 {
		return 0
	}
	perStack := 0.05
	switch {
	case sk.SkillLevel >= 5:
		perStack = 0.08
	case sk.SkillLevel >= 3:
		perStack = 0.06
	}
	return float64(stacks) * perStack
}

// ---- HERO-P0-11: Homura 15401202/11..14 holder cast counter for 〈绝对秩序〉 ----

func (e *CombatEngine) heroAuditHomuraOnHolderCastLocked(actor *CombatFighter, castSk *CombatSkill) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive {
		return
	}
	if e.fighterHasPassiveLockLocked(actor) {
		return
	}
	var threshold int32
	switch {
	case heroAuditHasSkill(actor, 15401214) != nil:
		threshold = 5
	case heroAuditHasSkill(actor, 15401211, 15401212, 15401213) != nil:
		threshold = 6
	case heroAuditHasSkill(actor, 15401202) != nil:
		threshold = 7
	default:
		return
	}
	st := e.heroAuditStateLocked()
	ref := e.heroAuditActorRefLocked(actor)
	st.homuraCastCounts[ref]++
	if st.homuraCastCounts[ref]%threshold == 0 {
		part04ApplyBuffDirect(e, actor, actor, 50412210, 2, "part04:15401202:order")
	}
}

// ---- HERO-P0-16: Lobelia EW S3 (15004211..14) Slot-2 Pre-Attack Dispel 1 Buff ----

func (e *CombatEngine) heroAuditLobeliaPreDispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || sk == nil || sk.SkillLevel <= 0 {
		return
	}
	var prob int32
	switch sk.OverviewID {
	case 15004211, 15004212, 15004213:
		prob = 50
	case 15004214:
		prob = 100
	default:
		return
	}
	for i, tgt := range targets {
		if tgt == nil || tgt.IsDead || tgt.Side == actor.Side {
			continue
		}
		if prob < 100 && !e.rollT52PercentLocked(tgt, prob, "hero:1500421x:predispel", uint16(i)) {
			continue
		}
		e.ExecuteHostileDispelWithResistLocked(actor, tgt, sk, 1, "hero:1500421x:predispel-res")
	}
}

// ---- HERO-P1-18: Kagura S2 (15008102) Slot-2 Pre-Heal Cleanse 2 Debuffs ----

func (e *CombatEngine) heroAuditKaguraPreCleanseLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != b03KaguraS2 {
		return
	}
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally.IsDead {
			continue
		}
		e.ExecuteDispelLocked(ally, 2, 2)
	}
}

// ---- HERO-P0-06 & HERO-P0-07: Suilier S2/Awake (15010202/15010204) Burn distribution & post-reset push ----

func (e *CombatEngine) heroAuditSuilierApplyBurnsLocked(rt *SkillFWLiveRuntime, actorRef SkillFWActorRef, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec, liveTargets []*CombatFighter, dur int32, label string) int {
	if e == nil || rt == nil || actor == nil || sk == nil {
		return 0
	}
	totalBurns := 2
	if sk.OverviewID == 15010204 {
		totalBurns = 4
	}
	var living []*CombatFighter
	for _, t := range liveTargets {
		if t != nil && !t.IsDead && t.Side != actor.Side {
			living = append(living, t)
		}
	}
	if len(living) == 0 {
		return 0
	}
	applied := 0
	for k := 0; k < totalBurns; k++ {
		rc := e.heroAuditPickOneRandomLocked(living, activeBuffRandomCause(sk, sp, "suilier-burn-target"), uint16(k))
		if rc == nil || rc.IsDead {
			continue
		}
		if e.stateResistBlockLocked(actor, rc, resistGateSpecFromActive(sp, true), activeBuffRandomCause(sk, sp, "resistance"), uint16(k)) != resistNotBlocked {
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(rc.Side),
				Pos:      rc.Position,
				EffectID: PseudoBuffEffectResist,
			})
			continue
		}
		line := buildActiveBuffStatusDeltaLine(actorRef, sp, dur, 0, false, nil, false, 1, label)
		if out, _, ok := rt.ApplyActiveBuffDeltaLocked(actor, rc, sk, []SkillFWDeltaLine{line}); ok && out.AppliedLines > 0 {
			applied++
		}
	}
	return applied
}

// ---- HERO-P2-09: Ryza S2 (15400102) pending 100-CP chase flush after t35Draining unwinds ----

func (e *CombatEngine) heroAuditFlushPendingRyzaChaseLocked() {
	if e == nil || e.t35Draining || e.passivesDisabled {
		return
	}
	st := e.heroAuditState.Load()
	if st == nil || len(st.ryzaPendingChase) == 0 {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead || e.fighterHasPassiveLockLocked(holder) {
				continue
			}
			ref := e.heroAuditActorRefLocked(holder)
			if !st.ryzaPendingChase[ref] {
				continue
			}
			delete(st.ryzaPendingChase, ref)
			parent := e.traceTakeChase(ref)
			passiveSk := heroAuditHasSkill(holder, 15400102)
			if passiveSk == nil || holder.CP < 100 {
				continue
			}
			foes := e.t47LivingFoesLocked(holder)
			if len(foes) == 0 {
				continue
			}
			rate := part04RateByLv040102[part04LvIdx(passiveSk, len(part04RateByLv040102))]
			syn := part04SyntheticSkill(passiveSk.OverviewID, passiveSk.SkillLevel, 1, -1, rate, holder.Side == SideEnemy)
			e.traceChase(ref, parent, func() bool {
				return part04RunExtraSkill(e, holder, 2, syn, foes[0].Position, 4, false, false, "part04:15400102:chase")
			})
		}
	}
}

// ---- HERO-P1-07: SP Pavlis S3 (15018503/05/07/08) Post-Damage/Heal, Pre-SkillLock Dispel ----

func (e *CombatEngine) heroAuditPavlisPreApplyDispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	switch sk.OverviewID {
	case 15018503, 15018505, 15018507, 15018508:
	default:
		return
	}
	for _, foe := range targets {
		if foe == nil || foe.IsDead || foe.Side == actor.Side {
			continue
		}
		e.ExecuteHostileDispelWithResistLocked(actor, foe, sk, 2, "hero:1501850x:dispel-res")
	}
}

// ---- HERO-P2-10: Lalis EW S2 (15016211..14) Deferred Self-Kill CD Refund ----

func (e *CombatEngine) heroAuditFlushLalisS2PendingCDLocked(actor *CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	st := e.heroAuditState.Load()
	if st == nil || len(st.lalisS2PendingCD) == 0 {
		return
	}
	ref := e.heroAuditActorRefLocked(actor)
	if !st.lalisS2PendingCD[ref] {
		return
	}
	delete(st.lalisS2PendingCD, ref)
	s2 := actor.Skills[2]
	if s2 == nil || s2.IsPassive || s2.CurrentCD <= 0 {
		return
	}
	s2.CurrentCD--
	if s2.CurrentCD < 0 {
		s2.CurrentCD = 0
	}
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	if res != nil {
		if entry := buildCdlistEntry(actor, s2, e.Players, e.Enemies); entry != nil {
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

// ---- HOLD-HERO-01 / 04 / 05 / 06a: Cast-scoped tracking & calibrated hero rules ----

// heroAuditPushCastSeqLocked assigns a fresh monotonic castSeq for the current attacking/active
// skill cast while preserving any enclosing outer castSeq on a stack so nested reactions
// (e.g. counters/chases) never clobber outer multi-target cast tracking.
// [CALIBRATED-USER-AUTH-20261208]
func (e *CombatEngine) heroAuditPushCastSeqLocked(targets []*CombatFighter) {
	if e == nil {
		return
	}
	st := e.heroAuditStateLocked()
	st.castSeqStack = append(st.castSeqStack, st.currentCastSeq)
	st.castTargetsStack = append(st.castTargetsStack, st.currentCastTargets)
	st.castClaimsStack = append(st.castClaimsStack, st.currentCastClaims)
	st.nextCastSeq++
	st.currentCastSeq = st.nextCastSeq
	st.currentCastClaims = nil
	if len(targets) > 0 {
		copied := make([]*CombatFighter, len(targets))
		copy(copied, targets)
		st.currentCastTargets = copied
	} else {
		st.currentCastTargets = nil
	}
}

// heroAuditPopCastSeqLocked cleans per-cast cumulative damage entries for the finishing cast
// and restores the enclosing cast frame (including its isolated trigger-claim map).
// [CALIBRATED-USER-AUTH-20261208]
func (e *CombatEngine) heroAuditPopCastSeqLocked() {
	if e == nil {
		return
	}
	st := e.heroAuditState.Load()
	if st == nil {
		return
	}
	finishingSeq := st.currentCastSeq
	if finishingSeq > 0 && len(st.lalisCastDmgTaken) > 0 {
		for _, tgt := range st.currentCastTargets {
			if tgt != nil {
				delete(st.lalisCastDmgTaken, heroAuditCastTargetKey{
					castSeq: finishingSeq,
					target:  e.heroAuditActorRefLocked(tgt),
				})
			}
		}
	}
	if n := len(st.castSeqStack); n > 0 {
		st.currentCastSeq = st.castSeqStack[n-1]
		st.castSeqStack = st.castSeqStack[:n-1]
	} else {
		st.currentCastSeq = 0
	}
	if n := len(st.castTargetsStack); n > 0 {
		st.currentCastTargets = st.castTargetsStack[n-1]
		st.castTargetsStack = st.castTargetsStack[:n-1]
	} else {
		st.currentCastTargets = nil
	}
	if n := len(st.castClaimsStack); n > 0 {
		st.currentCastClaims = st.castClaimsStack[n-1]
		st.castClaimsStack = st.castClaimsStack[:n-1]
	} else {
		st.currentCastClaims = nil
	}
}

// heroAuditCurrentCastTargetsLocked returns the targets frozen for the current skill cast.
func (e *CombatEngine) heroAuditCurrentCastTargetsLocked() []*CombatFighter {
	if e == nil {
		return nil
	}
	if st := e.heroAuditState.Load(); st != nil && len(st.currentCastTargets) > 0 {
		return st.currentCastTargets
	}
	return nil
}

// heroAuditClaimCastTriggerLocked caps passive reactions (HOLD-HERO-04: Ryza S2 15400102
// and Lila S2 15400302/04/11..14) to once per attacking skill cast when executing inside a cast.
// Per-frame claim maps are stacked alongside castSeqStack so synchronous nested reactions
// (e.g. an enemy counterattack during Ryza's chase) cannot clobber the outer cast's claim.
// Outside an active cast (currentCastSeq == 0, e.g. direct unit test calls), returns true.
// [CALIBRATED-USER-AUTH-20261208]
func (e *CombatEngine) heroAuditClaimCastTriggerLocked(holder *CombatFighter, tag string) bool {
	if e == nil || holder == nil {
		return false
	}
	st := e.heroAuditStateLocked()
	if st.currentCastSeq == 0 {
		return true
	}
	key := heroAuditCastTriggerKey{
		actor: e.heroAuditActorRefLocked(holder),
		tag:   tag,
	}
	if st.currentCastClaims != nil && st.currentCastClaims[key] {
		return false
	}
	if st.currentCastClaims == nil {
		st.currentCastClaims = make(map[heroAuditCastTriggerKey]bool)
	}
	st.currentCastClaims[key] = true
	return true
}

// heroAuditLalisCapIncomingDmgLocked enforces Lalis EW+10/20/30 (15016212/13/14) single-attack
// 70% MaxHP damage cap cumulatively across all hit segments / sub-hits of the same skill cast.
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-05
func (e *CombatEngine) heroAuditLalisCapIncomingDmgLocked(defender *CombatFighter, dmg int32) int32 {
	if defender == nil || dmg <= 0 {
		return dmg
	}
	if !(part03HasState(defender, 50162211) || part03HasState(defender, 50162610)) {
		return dmg
	}
	capTotal := int32(float64(defender.EffectiveMaxHP()) * 0.70)
	if capTotal <= 0 {
		return dmg
	}
	if e == nil {
		if dmg > capTotal {
			return capTotal
		}
		return dmg
	}
	st := e.heroAuditStateLocked()
	if st.currentCastSeq == 0 {
		if dmg > capTotal {
			return capTotal
		}
		return dmg
	}
	if st.lalisCastDmgTaken == nil {
		st.lalisCastDmgTaken = make(map[heroAuditCastTargetKey]int32)
	}
	key := heroAuditCastTargetKey{
		castSeq: st.currentCastSeq,
		target:  e.heroAuditActorRefLocked(defender),
	}
	used := st.lalisCastDmgTaken[key]
	remaining := capTotal - used
	if remaining < 0 {
		remaining = 0
	}
	capped := dmg
	if capped > remaining {
		capped = remaining
	}
	st.lalisCastDmgTaken[key] = used + capped
	return capped
}

// heroAuditActiveDebuffIgnoresHit reports whether an active debuff spec ignores hit/deflect/dodge.
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-01: Ryza Awake S1 (15400104) unified across lv1-6
// to ignore hit/deflect when inflicting 〈标记〉 (50999604), matching I18nData_Xls_1.lua:2747 lv1.
func heroAuditActiveDebuffIgnoresHit(sk *CombatSkill, sp ActiveBuffSpec) bool {
	if sk == nil {
		return false
	}
	return sk.OverviewID == 15400104 && sk.SkillLevel >= 1 && sk.SkillLevel <= 6 && sp.ItemShowID == 50999604
}

// heroAuditHasSpdUpOrLarge checks whether f currently holds either 〈速度上升〉 (50999009) or
// 〈速度大幅上升〉 (50999109 / 40102116 / bsInfluence == 9).
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-06a: Sirius S1 (15009001) accepts both speed-up tiers.
func heroAuditHasSpdUpOrLarge(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		switch b.StateID {
		case 40102114, 40102116, 50999009, 50999109:
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil &&
				(st.Influence == 9 || st.ItemShow == 50999009 || st.ItemShow == 50999109) {
				return true
			}
		}
	}
	return false
}
