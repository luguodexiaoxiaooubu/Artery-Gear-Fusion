package combat

import (
	"fmt"
	"maps"
	"math"
	"server/config"
	"slices"
	"time"
)

const (
	rtaShadowTopK         = 3
	rtaShadowSamples      = 3
	rtaShadowTotalBudget  = 3500 * time.Microsecond
	rtaShadowSample2Limit = 2000 * time.Microsecond
)

type rtaShadowUnitSnap struct {
	present     bool
	alive       bool
	hp          int32
	maxHP       int32
	shield      int32
	coreBroken  bool
	proceeding  float32
	hardCC      bool
	skillLocked bool
	defDown     bool
	invincible  bool
	immortal    bool
	posBuffCnt  int32
	debuffCnt   int32
	threatVal   float64
	hasRevive   bool
}

type rtaShadowBaseline struct {
	actorSide  UnitSide
	actorPos   int32
	units      [2][16]rtaShadowUnitSnap
	extraCount [2]int
}

func cloneCombatSkillForShadow(sk *CombatSkill) *CombatSkill {
	if sk == nil {
		return nil
	}
	cp := *sk
	// Rates / SumBranches / Passives / EvolSkillIDs / SummonSpecs 为只读配表元数据，战斗内不修改，浅共享零分配。
	return &cp
}

func cloneFighterForShadow(f *CombatFighter, maskHidden bool, ub *rtaUnitBelief) *CombatFighter {
	if f == nil {
		return nil
	}
	cp := *f
	cp.SkillListPb = nil
	cp.T114SnapHadBuff = nil

	if len(f.Skills) > 0 {
		cp.Skills = make(map[int32]*CombatSkill, len(f.Skills))
		for k, sk := range f.Skills {
			cp.Skills[k] = cloneCombatSkillForShadow(sk)
		}
	} else {
		cp.Skills = nil
	}
	if len(f.MorphOriginSkills) > 0 {
		cp.MorphOriginSkills = make(map[int32]*CombatSkill, len(f.MorphOriginSkills))
		for k, sk := range f.MorphOriginSkills {
			cp.MorphOriginSkills[k] = cloneCombatSkillForShadow(sk)
		}
	} else {
		cp.MorphOriginSkills = nil
	}
	cp.detachSimulationBuffs()
	if len(f.SuitBuffs) > 0 {
		cp.SuitBuffs = slices.Clone(f.SuitBuffs)
	}
	if len(f.RankAura) > 0 {
		cp.RankAura = slices.Clone(f.RankAura)
	}
	if len(f.RankAuraMods) > 0 {
		cp.RankAuraMods = slices.Clone(f.RankAuraMods)
	}
	if len(f.SkillAllDerived) > 0 {
		cp.SkillAllDerived = make([]SkillAllDerivedAttr, len(f.SkillAllDerived))
		for i, d := range f.SkillAllDerived {
			cp.SkillAllDerived[i] = SkillAllDerivedAttr{
				Key:  d.Key,
				Mods: slices.Clone(d.Mods),
			}
		}
	}
	if f.supportRogueShields != nil {
		cp.supportRogueShields = slices.Clone(f.supportRogueShields)
	}
	if len(f.OathRippleIDs) > 0 {
		cp.OathRippleIDs = slices.Clone(f.OathRippleIDs)
	}
	if len(f.T227Marks) > 0 {
		cp.T227Marks = make(map[int32]int32, len(f.T227Marks))
		for k, v := range f.T227Marks {
			cp.T227Marks[k] = v
		}
	} else {
		cp.T227Marks = nil
	}
	if len(f.T114Stamps) > 0 {
		cp.T114Stamps = make(map[int32]int32, len(f.T114Stamps))
		for k, v := range f.T114Stamps {
			cp.T114Stamps[k] = v
		}
	} else {
		cp.T114Stamps = nil
	}
	if len(f.T225Marks) > 0 {
		cp.T225Marks = make(map[int32]int32, len(f.T225Marks))
		for k, v := range f.T225Marks {
			cp.T225Marks[k] = v
		}
	} else {
		cp.T225Marks = nil
	}

	// Fog-of-War 一致性守卫：公平模式下沙盒推演绝不透视敌方尚未暴露的暗装反击/反应/猫球/誓约。
	if maskHidden {
		maskRTAEnemyGear(&cp, ub)
	}

	return &cp
}

// CloneForShadowRolloutLocked 深拷贝当前战斗引擎核心作战状态，生成一个完全独立、静默、
// 零副作用的沙盒推演引擎副本。绝不修改源引擎任何字段、切片、map 或 RNG。
//
// 当 fairBelief=true 时，会对 actorSide 对立阵营中尚未被实时观测到的隐藏套装/猫球/誓约进行脱敏遮罩，
// 确保真引擎沙盒推演严格遵守 Fog-of-War 公平信息边界。
func (e *CombatEngine) CloneForShadowRolloutLocked(seed uint64, actorSide UnitSide, fairBelief bool) (*CombatEngine, *SkillFWLiveRuntime) {
	if e == nil {
		return nil, nil
	}
	sim := &CombatEngine{
		shadowSim:                 true,
		buffApplySeq:              e.buffApplySeq,
		SessionID:                 e.SessionID,
		UID:                       e.UID,
		PeerUID:                   e.PeerUID,
		BattleID:                  e.BattleID,
		Wave:                      e.Wave,
		TotalWave:                 e.TotalWave,
		Round:                     e.Round,
		CycleRound:                e.CycleRound,
		State:                     e.State,
		playerSide:                e.playerSide,
		BattleType:                e.BattleType,
		LoseCondition:             e.LoseCondition,
		LoseConditionS:            e.LoseConditionS,
		rejectionEnabled:          e.rejectionEnabled,
		wearyFrozen:               e.wearyFrozen,
		passivesDisabled:          e.passivesDisabled,
		currentActorGaugeConsumed: e.currentActorGaugeConsumed,
		currentTurnIsExtra:        e.currentTurnIsExtra,
		roundStartTurnID:          e.roundStartTurnID,
		roundStartAppliedTurnID:   e.roundStartAppliedTurnID,
		enemyKills:                e.enemyKills,
		bossKills:                 e.bossKills,
		arenaDiceInited:           e.arenaDiceInited,
		arenaDiceActive:           e.arenaDiceActive,
		arenaDiceStarted:          e.arenaDiceStarted,
		arenaDiceJustFired:        e.arenaDiceJustFired,
		arenaDiceStage:            e.arenaDiceStage,
		arenaDiceCD:               e.arenaDiceCD,
		arenaDiceLastTurnID:       e.arenaDiceLastTurnID,
		spireStimulantPower:       e.spireStimulantPower,
		T311FirstTurnBattle:       e.T311FirstTurnBattle,
		t82AdditionRound:          e.t82AdditionRound,
		Players:                   make(map[int32]*CombatFighter, len(e.Players)),
		Enemies:                   make(map[int32]*CombatFighter, len(e.Enemies)),
		actedThisRound:            make(map[string]bool, len(e.actedThisRound)+2),
	}

	oldToNew := make(map[*CombatFighter]*CombatFighter, len(e.Players)+len(e.Enemies))
	for pos, f := range e.Players {
		if f == nil {
			continue
		}
		mask := fairBelief && f.Side != actorSide
		var ub *rtaUnitBelief
		if mask {
			ub = e.rtaBeliefUnitReadOnlyLocked(f)
		}
		nf := cloneFighterForShadow(f, mask, ub)
		sim.Players[pos] = nf
		oldToNew[f] = nf
	}
	for pos, f := range e.Enemies {
		if f == nil {
			continue
		}
		mask := fairBelief && f.Side != actorSide
		var ub *rtaUnitBelief
		if mask {
			ub = e.rtaBeliefUnitReadOnlyLocked(f)
		}
		nf := cloneFighterForShadow(f, mask, ub)
		sim.Enemies[pos] = nf
		oldToNew[f] = nf
	}
	if e.CurrentActor != nil {
		sim.CurrentActor = oldToNew[e.CurrentActor]
	}

	for k, v := range e.actedThisRound {
		sim.actedThisRound[k] = v
	}
	if len(e.extraTurnQueue) > 0 {
		sim.extraTurnQueue = make([]queuedExtraTurn, 0, len(e.extraTurnQueue))
		for _, q := range e.extraTurnQueue {
			sim.extraTurnQueue = append(sim.extraTurnQueue, queuedExtraTurn{
				reviveSeq: q.reviveSeq,
				key:       q.key,
				owner:     oldToNew[q.owner],
			})
		}
	}
	if len(e.t296Once) > 0 {
		sim.t296Once = make(map[string]int32, len(e.t296Once))
		for k, v := range e.t296Once {
			sim.t296Once[k] = v
		}
	}
	if len(e.t296Gate) > 0 {
		sim.t296Gate = make(map[string]int32, len(e.t296Gate))
		for k, v := range e.t296Gate {
			sim.t296Gate[k] = v
		}
	}
	if len(e.t296Shots) > 0 {
		sim.t296Shots = make(map[string]t296Shot, len(e.t296Shots))
		for k, v := range e.t296Shots {
			sim.t296Shots[k] = v
		}
	}
	if len(e.t299First) > 0 {
		sim.t299First = make(map[string]bool, len(e.t299First))
		for k, v := range e.t299First {
			sim.t299First[k] = v
		}
	}
	if len(e.t82AdditionCounts) > 0 {
		sim.t82AdditionCounts = make(map[string]int32, len(e.t82AdditionCounts))
		for k, v := range e.t82AdditionCounts {
			sim.t82AdditionCounts[k] = v
		}
	}
	if len(e.t82AdditionConsumed) > 0 {
		sim.t82AdditionConsumed = make(map[string]int32, len(e.t82AdditionConsumed))
		for k, v := range e.t82AdditionConsumed {
			sim.t82AdditionConsumed[k] = v
		}
	}
	if len(e.t216BSDone) > 0 {
		sim.t216BSDone = make(map[t216StartStampKey]bool, len(e.t216BSDone))
		for k, v := range e.t216BSDone {
			sim.t216BSDone[k] = v
		}
	}
	if e.fieldRuleExt != nil {
		fr := *e.fieldRuleExt
		fr.lastActor = oldToNew[e.fieldRuleExt.lastActor]
		if len(e.fieldRuleExt.turnEnds) > 0 {
			fr.turnEnds = make(map[actorPosKey]int32, len(e.fieldRuleExt.turnEnds))
			for k, v := range e.fieldRuleExt.turnEnds {
				fr.turnEnds[k] = v
			}
		}
		if len(e.fieldRuleExt.lastTurnEndID) > 0 {
			fr.lastTurnEndID = make(map[actorPosKey]uint64, len(e.fieldRuleExt.lastTurnEndID))
			for k, v := range e.fieldRuleExt.lastTurnEndID {
				fr.lastTurnEndID[k] = v
			}
		}
		sim.fieldRuleExt = &fr
	}

	rt := &SkillFWLiveRuntime{
		Engine:        sim,
		RNG:           SkillFWNewBattleRNG(int64(sim.BattleID), seed),
		allRoundClock: uint64(uint32(sim.Round)),
		gens:          make(map[skillFWSlotKey]uint32),
		casts:         make(map[string]SkillFWLiveResult),
		settlements:   make(map[string]SkillFWLiveResult),
	}
	if e.skillFWLive != nil {
		srcRT := e.skillFWLive
		rt.Definitions = srcRT.Definitions
		rt.Loadout = srcRT.Loadout
		rt.Economy = srcRT.Economy
		rt.allRoundClock = srcRT.allRoundClock
		rt.castSeq, rt.settlementSeq = srcRT.castSeq, srcRT.settlementSeq
		rt.eventSeq = srcRT.eventSeq
		rt.ownerTurns = maps.Clone(srcRT.ownerTurns)
		rt.allStartEmitted = maps.Clone(srcRT.allStartEmitted)
		rt.allLimits = maps.Clone(srcRT.allLimits)
		rt.periodicOwner = oldToNew[srcRT.periodicOwner]
		rt.periodicStartSeq = srcRT.periodicStartSeq
		for k, v := range srcRT.gens {
			rt.gens[k] = v
		}
	}
	rt.State = &SkillFWLiveState{
		Runtime:    rt,
		commits:    make(map[uint64]skillFWCommitRecord),
		castActors: make(map[uint64]SkillFWActorRef),
		deltas:     make(map[SkillFWDeltaIdemKey]skillFWIdemRecord),
		StatusMeta: make(map[*CombatBuff]SkillFWLiveStatusMeta),
	}
	// CreatedCast/periodic cutoffs refer to the original timeline. Remap
	// status metadata to the cloned buff instances without sharing keys.
	if src := e.skillFWLive; src != nil && src.State != nil && len(src.State.StatusMeta) > 0 {
		for orig, copyF := range oldToNew {
			for i, b := range orig.Buffs {
				if meta, ok := src.State.StatusMeta[b]; ok && b != nil {
					rt.State.StatusMeta[copyF.Buffs[i]] = meta
				}
			}
		}
	}
	sim.skillFWLive = rt
	for _, f := range rt.FightersLocked() {
		if f.skillFWActor == (SkillFWActorRef{}) {
			rt.ActorLocked(f)
		}
	}
	if e.skillFWLive != nil && len(e.skillFWLive.programs) > 0 {
		srcRT := e.skillFWLive
		rt.programs = make(map[skillFWLiveProgramKey]skillFWLiveProgram, len(srcRT.programs))
		for pk, prog := range srcRT.programs {
			pCopy := prog
			if f, ok := rt.FighterLocked(pk.Actor); ok && f != nil {
				if sk := f.Skills[prog.Slot]; sk != nil {
					pCopy.Source = sk
					pCopy.Skill = *cloneCombatSkillForShadow(sk)
				}
			}
			rt.programs[pk] = pCopy
		}
		rt.eventMaskAll = srcRT.eventMaskAll
		rt.eventMaskReady = srcRT.eventMaskReady
		rt.eventMaskDefs = srcRT.eventMaskDefs
		rt.eventMaskRules = srcRT.eventMaskRules
		rt.eventMaskEvictGen = srcRT.eventMaskEvictGen
	}
	return sim, rt
}

func captureShadowUnitSnap(f *CombatFighter, threatVal float64, hasRevive bool) rtaShadowUnitSnap {
	if f == nil {
		return rtaShadowUnitSnap{}
	}
	sn := rtaShadowUnitSnap{
		present:    true,
		alive:      !f.IsDead && f.HP > 0,
		hp:         f.HP,
		maxHP:      f.MaxHP,
		shield:     f.Shield,
		coreBroken: f.T114CoreBroken,
		proceeding: f.Proceeding,
		threatVal:  threatVal,
		hasRevive:  hasRevive,
	}
	if sn.maxHP <= 0 {
		sn.maxHP = 1
	}
	if !sn.alive {
		return sn
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		inf := b.StateID
		itemShow := int32(0)
		if mgr != nil {
			if meta, hasMeta := cachedBuffStateMeta(mgr, b.StateID); hasMeta {
				if b.Duration > 0 {
					if meta.typ == 1 {
						sn.posBuffCnt++
					} else if meta.typ == 2 {
						sn.debuffCnt++
					}
				}
				if meta.influence != 0 {
					inf = meta.influence
				}
				itemShow = meta.itemShow
			}
		}
		switch inf {
		case BuffInfluenceDowntime, BuffInfluenceStun, BuffInfluenceTaunt:
			if b.Duration > 0 {
				sn.hardCC = true
			}
		case BuffInfluenceSkillLock:
			if b.Duration > 0 {
				sn.skillLocked = true
			}
		case autoPrioInfluenceDefDown:
			if b.Duration > 0 {
				sn.defDown = true
			}
		case BuffInfluenceInvincible, 5047, 5051:
			sn.invincible = true
		case BuffInfluenceImmortal, 5048:
			sn.immortal = true
		}
		if itemShow == 50999551 {
			sn.invincible = true
		}
	}
	return sn
}

func captureRTAShadowBaseline(e *CombatEngine, actorSide UnitSide, actorPos int32, tc *rtaTurnCache) rtaShadowBaseline {
	base := rtaShadowBaseline{
		actorSide: actorSide,
		actorPos:  actorPos,
	}
	allyMap, enemyMap := e.rtaSideMapsLocked(actorSide)
	for pos := int32(1); pos <= 15; pos++ {
		if f := allyMap[pos]; f != nil {
			th := 100.0
			rev := false
			if tc != nil {
				th = tc.units[0][pos].threatVal
				rev = tc.units[0][pos].hasReviveSkill
			}
			base.units[0][pos] = captureShadowUnitSnap(f, th, rev)
		}
		if f := enemyMap[pos]; f != nil {
			th := 100.0
			rev := false
			if tc != nil {
				th = tc.units[1][pos].threatVal
				rev = tc.units[1][pos].hasReviveSkill
			}
			base.units[1][pos] = captureShadowUnitSnap(f, th, rev)
		}
	}
	for _, q := range e.extraTurnQueue {
		if q.owner == nil || q.owner.IsDead {
			continue
		}
		if q.owner.Side == actorSide {
			base.extraCount[0]++
		} else {
			base.extraCount[1]++
		}
	}
	return base
}

func evaluateRTAShadowBoardDelta(sim *CombatEngine, base *rtaShadowBaseline) float64 {
	if sim == nil || base == nil {
		return 0
	}
	allyMap, enemyMap := sim.rtaSideMapsLocked(base.actorSide)
	score := 0.0

	// 1. 敌方损失与受控收益（正分）
	for pos := int32(1); pos <= 15; pos++ {
		b := base.units[1][pos]
		if !b.present {
			continue
		}
		after := captureShadowUnitSnap(enemyMap[pos], b.threatVal, b.hasRevive)
		threatMul := 0.85 + math.Min(1.2, b.threatVal/260.0)*0.45

		if b.alive && !after.alive {
			killVal := 240.0 * threatMul
			if b.hasRevive {
				killVal += 75.0
			}
			if after.coreBroken && !b.coreBroken {
				killVal += 55.0
			}
			score += killVal
			continue
		}
		if !b.alive && after.alive {
			// 罕见：触发敌方急救/复活救回
			score -= 190.0 * threatMul
			continue
		}
		if !b.alive {
			continue
		}

		hpLoss := float64(b.hp-after.hp) / float64(b.maxHP)
		shLoss := float64(b.shield-after.shield) / float64(b.maxHP)
		score += (hpLoss*185.0 + shLoss*95.0) * threatMul

		if after.hardCC && !b.hardCC {
			score += 85.0 * threatMul
		}
		if after.skillLocked && !b.skillLocked {
			score += 55.0 * threatMul
		}
		if after.defDown && !b.defDown {
			score += 48.0 * threatMul
		}
		if dDebuff := after.debuffCnt - b.debuffCnt; dDebuff > 0 {
			score += float64(dDebuff) * 16.0
		}
		if stripped := b.posBuffCnt - after.posBuffCnt; stripped > 0 {
			score += float64(stripped) * 24.0
		}
		if b.invincible && !after.invincible {
			score += 55.0
		}
		if b.immortal && !after.immortal {
			score += 55.0
		}
		// 行动条退条（正值）/ 敌方反推条如 1216 反应引擎（负值）
		gaugeSwing := float64(b.proceeding - after.proceeding)
		score += gaugeSwing * 75.0 * threatMul
	}

	// 2. 己方存活、血盾净值、净化、增益与反击反伤损失
	for pos := int32(1); pos <= 15; pos++ {
		b := base.units[0][pos]
		if !b.present {
			continue
		}
		after := captureShadowUnitSnap(allyMap[pos], b.threatVal, b.hasRevive)
		threatMul := 0.85 + math.Min(1.2, b.threatVal/260.0)*0.45

		if b.alive && !after.alive {
			// 己方因反击/反伤/追击暴毙 -> 重惩罚！
			loss := 270.0 * threatMul
			if pos == base.actorPos || b.hasRevive {
				loss += 70.0
			}
			score -= loss
			continue
		}
		if !b.alive && after.alive {
			// 成功复活友方
			revVal := 240.0 * threatMul
			revVal += float64(after.hp) / float64(after.maxHP) * 60.0
			score += revVal
			continue
		}
		if !b.alive {
			continue
		}

		hpDelta := float64(after.hp-b.hp) / float64(b.maxHP)
		shDelta := float64(after.shield-b.shield) / float64(b.maxHP)
		// 扣血（遭反击/自伤）比等量回血权重更高，抑制送死换血
		if hpDelta < 0 {
			score += hpDelta * 205.0 * threatMul
		} else {
			score += hpDelta * 155.0 * threatMul
		}
		score += shDelta * 95.0 * threatMul

		if b.hardCC && !after.hardCC {
			score += 75.0 * threatMul
		}
		if cleansed := b.debuffCnt - after.debuffCnt; cleansed > 0 {
			score += float64(cleansed) * 26.0
		}
		if gained := after.posBuffCnt - b.posBuffCnt; gained > 0 {
			score += float64(gained) * 18.0
		}
		if after.invincible && !b.invincible {
			score += 55.0
		}
		if after.immortal && !b.immortal {
			score += 45.0
		}
		// 跳过行动者自身常规回合归零的 Proceeding 变动，评估队友拉条与行动者自推收益
		if pos != base.actorPos {
			gaugeGain := float64(after.proceeding - b.proceeding)
			score += gaugeGain * 75.0 * threatMul
		} else if after.proceeding > 0.05 {
			score += float64(after.proceeding) * 70.0
		}
	}

	// 3. 真实追加回合队列差值（己方追回正分，敌方插队追回如尤伊/反应触发负分）
	var afterExtra [2]int
	for _, q := range sim.extraTurnQueue {
		if q.owner == nil || q.owner.IsDead {
			continue
		}
		if q.owner.Side == base.actorSide {
			afterExtra[0]++
		} else {
			afterExtra[1]++
		}
	}
	if dAllyEx := afterExtra[0] - base.extraCount[0]; dAllyEx != 0 {
		score += float64(dAllyEx) * 115.0
	}
	if dEnemyEx := afterExtra[1] - base.extraCount[1]; dEnemyEx != 0 {
		score -= float64(dEnemyEx) * 125.0
	}
	return score
}

func rtaShadowRiskWeights(tc *rtaTurnCache) (wMean, wMin, wMax float64) {
	if tc == nil {
		return 0.85, 0.15, 0.0
	}
	allyAlive := tc.aliveCnt[0]
	enemyAlive := tc.aliveCnt[1]
	if allyAlive > enemyAlive {
		return 0.65, 0.35, 0.0 // 顺风稳健：规避低概率暴毙反击线
	}
	if allyAlive < enemyAlive {
		return 0.70, 0.0, 0.30 // 逆风搏上限：倾向高收益翻盘线
	}
	var allyPct, enemyPct int32
	for i := 0; i < allyAlive; i++ {
		allyPct += tc.units[0][tc.alivePos[0][i]].hpPct
	}
	for i := 0; i < enemyAlive; i++ {
		enemyPct += tc.units[1][tc.alivePos[1][i]].hpPct
	}
	if enemyPct > 0 {
		ratio := float64(allyPct) / float64(enemyPct)
		if ratio >= 1.25 {
			return 0.65, 0.35, 0.0
		}
		if ratio <= 0.78 {
			return 0.70, 0.0, 0.30
		}
	}
	return 0.85, 0.15, 0.0
}

func rtaShadowSeedFor(e *CombatEngine, actorPos int32, skillOv int32, targetPos int32, sample int) uint64 {
	var h uint64 = 0x9e3779b97f4a7c15
	if e != nil {
		h ^= uint64(uint32(e.BattleID)) * 0xbf58476d1ce4e5b9
		h ^= uint64(uint32(e.Round+1)) * 0x94d049bb133111eb
	}
	h ^= uint64(uint32(actorPos)) << 8
	h ^= uint64(uint32(skillOv)) * 0x517cc1b727220a95
	h ^= uint64(uint32(targetPos)) << 24
	h ^= uint64(sample+1) * 0x9e3779b97f4a7c15
	h = (h ^ (h >> 30)) * 0xbf58476d1ce4e5b9
	h = (h ^ (h >> 27)) * 0x94d049bb133111eb
	return h ^ (h >> 31)
}

// applyShadowRolloutExpectimaxLocked 对 2/3-ply 后的 Top-K（最多 3 个）候选执行轻量真引擎沙盒推演：
//   - 按样本外循环（sample 0 先覆盖全部 Top-K，预算允许再补 sample 1），确保所有参与比较的候选样本数严格一致；
//   - 结合顺/均/逆风 Expectimax 风险偏好（稳健避险 vs 搏高上限）给出零均值相对修正在内的高保真决策加成；
//   - 若某候选在真引擎中实际返回非 0 ErrorCode（非法/条件未满足），施加 -400 硬惩罚；
//   - 严守 3.5ms 预算与 panic 隔离，绝不污染真实引擎状态。
func (e *CombatEngine) applyShadowRolloutExpectimaxLocked(
	actor *CombatFighter,
	allCands []rtaApexCand,
	topIdx []int,
	totals []float64,
	tc *rtaTurnCache,
	level uint8,
	policy rtaPolicy,
) {
	n := len(topIdx)
	if e == nil || actor == nil || n < 2 || e.shadowSim {
		return
	}

	// 按 2/3-ply 总分挑出前 rtaShadowTopK 个索引（指向 topIdx/totals 槽位）
	k := n
	if k > rtaShadowTopK {
		k = rtaShadowTopK
	}
	var pickSlot [rtaShadowTopK]int
	var used [rtaApexMaxTopK]bool
	for pi := 0; pi < k; pi++ {
		best := -1
		for ti := 0; ti < n; ti++ {
			if used[ti] {
				continue
			}
			if best < 0 || totals[ti] > totals[best]+1e-6 {
				best = ti
			}
		}
		if best < 0 {
			k = pi
			break
		}
		used[best] = true
		pickSlot[pi] = best
	}
	if k < 2 {
		return
	}

	plan := planRTAShadow(level, tc.aliveCnt[0]+tc.aliveCnt[1], totals[pickSlot[0]]-totals[pickSlot[1]], &allCands[topIdx[pickSlot[0]]])
	k = min(k, plan.width)
	start := time.Now()
	base := captureRTAShadowBaseline(e, actor.Side, actor.Position, tc)
	var sampleScores [rtaShadowTopK][rtaShadowSamples]float64
	var sampleIllegal [rtaShadowTopK]bool
	completedSamples := 0

	for sample := 0; sample < plan.samples; sample++ {
		if sample > 0 && !policy.fixedWork && time.Since(start) >= rtaShadowSample2Limit {
			break
		}
		sampleOK := true
		pendingIllegal := sampleIllegal
		var trials [rtaShadowTopK]rtaShadowTrial
		for pi := 0; pi < k; pi++ {
			if !policy.fixedWork && time.Since(start) >= rtaShadowTotalBudget {
				sampleOK = false
				break
			}
			slot := pickSlot[pi]
			cand := &allCands[topIdx[slot]]
			if cand.sk == nil || cand.anchor.pos <= 0 {
				pendingIllegal[pi] = true
				continue
			}
			seed := rtaShadowSeedFor(e, actor.Position, cand.sk.OverviewID, cand.anchor.pos, sample)
			val, illegal, ok := e.runSingleShadowRolloutLocked(actor, cand.sk.SkillPos, cand.anchor.pos, seed, tc.fairBelief, &base, sample, &trials[pi])
			if !ok {
				sampleOK = false
				break
			}
			if illegal {
				pendingIllegal[pi] = true
				sampleScores[pi][sample] = -400.0
			} else {
				sampleScores[pi][sample] = val
			}
		}
		if !sampleOK {
			break
		}
		sampleIllegal = pendingIllegal
		completedSamples++
		// Reuse first-cast clones. Finish a full depth before committing it.
		for depth := 0; depth < plan.replies; depth++ {
			var next [rtaShadowTopK]float64
			for pi := 0; pi < k; pi++ {
				if sampleIllegal[pi] {
					continue
				}
				if !policy.fixedWork && time.Since(start) >= rtaShadowTotalBudget {
					sampleOK = false
					break
				}
				value, valid := trials[pi].follow(&base)
				if !valid {
					sampleOK = false
					break
				}
				next[pi] = value
			}
			if !sampleOK {
				break
			}
			discount := policy.reply
			if depth > 0 {
				discount *= discount
			}
			for pi := 0; pi < k; pi++ {
				current := sampleScores[pi][sample]
				sampleScores[pi][sample] = current + discount*(next[pi]-current)
			}
		}
		if !sampleOK {
			break
		}
	}

	if completedSamples == 0 {
		return
	}

	wMean, wMin, wMax := rtaShadowRiskWeights(tc)
	var expScores [rtaShadowTopK]float64
	validSum := 0.0
	validCnt := 0
	for pi := 0; pi < k; pi++ {
		if sampleIllegal[pi] {
			continue
		}
		if completedSamples == 1 {
			expScores[pi] = sampleScores[pi][0]
		} else {
			scores := sampleScores[pi][:completedSamples]
			mean := 0.0
			for _, x := range scores {
				mean += x / float64(completedSamples)
			}
			minS, maxS := slices.Min(scores), slices.Max(scores)
			expScores[pi] = wMean*mean + wMin*minS + wMax*maxS
		}
		validSum += expScores[pi]
		validCnt++
	}

	avg := 0.0
	if validCnt > 0 {
		avg = validSum / float64(validCnt)
	}
	for pi := 0; pi < k; pi++ {
		slot := pickSlot[pi]
		if sampleIllegal[pi] {
			totals[slot] -= 400.0
			continue
		}
		if validCnt >= 2 {
			totals[slot] += policy.shadow * (expScores[pi] - avg)
		}
	}
}

func (e *CombatEngine) runSingleShadowRolloutLocked(
	actor *CombatFighter,
	skillPos int32,
	targetPos int32,
	seed uint64,
	fairBelief bool,
	base *rtaShadowBaseline,
	sample int,
	trial *rtaShadowTrial,
) (score float64, illegal bool, ok bool) {
	defer func() {
		if recover() != nil {
			score = 0
			illegal = false
			ok = false
		}
	}()
	sim, rt := e.CloneForShadowRolloutLocked(seed, actor.Side, fairBelief)
	if sim == nil || rt == nil {
		return 0, false, false
	}
	simActor := sim.CurrentActor
	if simActor == nil || simActor.Side != actor.Side || simActor.Position != actor.Position {
		allyMap, _ := sim.rtaSideMapsLocked(actor.Side)
		simActor = allyMap[actor.Position]
		sim.CurrentActor = simActor
	}
	if simActor == nil || simActor.IsDead {
		return 0, true, true
	}
	actorRef, bound := rt.LiveActorRefLocked(simActor)
	if !bound {
		return 0, true, true
	}
	key := fmt.Sprintf("rta-shadow:r%d:p%d:s%d:t%d:k%d", sim.Round, actor.Position, skillPos, targetPos, sample)
	res := sim.SkillFWExecuteCastForActorLocked(key, simActor.ID, actorRef, skillPos, targetPos, nil, false, false, nil)
	if res == nil || res.ErrorCode != 0 {
		return 0, true, true
	}
	*trial = rtaShadowTrial{sim: sim, rt: rt}
	return evaluateRTAShadowBoardDelta(sim, base), false, true
}
