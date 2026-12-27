package combat

// Evidence lives on the battle, not the account. Commit only at the live
// top-level cast boundary, after rejection/replay handling.
type rtaSideMemory struct {
	focusPos, focusGUID, focusRound int32
	lastCleanse, lastBurst          int32
}
type rtaPublicHistory struct {
	protected, firstMove, lastMove, lastBig, lastHit, hpLossPct int32
}

func (e *CombatEngine) observeRTACastLocked(a *CombatFighter, sk *CombatSkill, target int32, res *SkillExecutionResult) {
	if e.BattleType != 18 || e.shadowSim || a == nil || a.Position < 1 || a.Position >= 16 || sk == nil || res == nil || res.ErrorCode != 0 {
		return
	}
	b := e.ensureRTABeliefLocked()
	side := e.rtaBeliefSlotIdxLocked(a.Side)
	mem := &b.plans[side]
	u := &b.units[side][a.Position]
	if u.firstMove == 0 {
		u.firstMove = e.Round
	}
	u.lastMove = e.Round
	p := analyzeRTASkillProfile(sk)
	if sk.SkillPos >= 2 {
		u.lastBig = e.Round
	}
	if p.cleansesTeamAll || (p.cleansesAllies && !p.cleansesSelfOnly) {
		mem.lastCleanse = e.Round
	}
	_, enemies := e.rtaSideMapsLocked(a.Side)
	if sk.BoxType != 1 {
		if !p.isAOE && target > 0 && target < 16 && target != a.Position && (p.isHeal || p.grantsInvincible || p.grantsShield || p.grantsAllyExtraTurn) {
			peer := &b.units[side][target]
			peer.protected = min(4, peer.protected+1)
		}
		return
	}
	if sk.SkillPos == 3 {
		mem.lastBurst = e.Round
	}
	for _, hit := range res.TargetHits {
		if hit.Side == a.Side || hit.DamageValue <= 0 || hit.Dodged || hit.DmgType == 5 || hit.PosIndex < 1 || hit.PosIndex >= 16 {
			continue
		}
		f := enemies[hit.PosIndex]
		if f == nil || f.MaxHP <= 0 {
			continue
		}
		h := &b.units[1-side][hit.PosIndex]
		h.lastHit = e.Round
		h.hpLossPct = int32(min(100, int64(hit.DamageValue)*100/int64(f.MaxHP)))
		if !p.isAOE && !f.IsDead && (hit.MainTarget || target == hit.PosIndex) {
			mem.focusPos, mem.focusGUID, mem.focusRound = f.Position, f.GUID, e.Round
		}
	}
}

type rtaMatchPlan struct {
	focus, guard                    int32
	bait, punish, attrition, behind bool
}

func (e *CombatEngine) rtaReadPlan(tc *rtaTurnCache) rtaMatchPlan {
	var p rtaMatchPlan
	if e.rtaBelief == nil {
		return p
	}
	side := e.rtaBeliefSlotIdxLocked(tc.actorSide)
	mine, theirs := e.rtaBelief.plans[side], e.rtaBelief.plans[1-side]
	p.behind = tc.aliveCnt[0] < tc.aliveCnt[1]
	p.punish = theirs.lastCleanse > 0 && e.Round-theirs.lastCleanse <= 3
	var best float64
	for _, pos := range tc.alivePos[1][:tc.aliveCnt[1]] {
		u := &tc.units[1][pos]
		if u.fighter == nil || rtaFlagsBlockDamage(u.flags) || u.flags&rtaFlagHidden != 0 {
			continue
		}
		if u.hasCleanseSkill && u.readyBigSkillCnt > 0 && !p.punish && !p.behind {
			p.bait = true
		}
		h := e.rtaBelief.units[1-side][pos]
		v := u.threatVal*.15 + float64(100-u.hpPct)*.4 + float64(h.protected)*13
		if h.firstMove > 0 && h.firstMove <= 3 && h.lastBig > 0 && u.readyBigSkillCnt > 0 {
			v += 12
		}
		if h.lastHit > 0 && e.Round-h.lastHit <= 4 && h.hpLossPct > 25 {
			v += 14
		}
		if mine.focusPos == pos && mine.focusGUID == u.fighter.GUID && e.Round-mine.focusRound <= 5 {
			v += 38
		}
		if u.hasReviveSkill && tc.enemyHasReviver {
			v += 28
		}
		if v > best {
			p.focus, best = pos, v
		}
	}
	var carries int
	var sustain bool
	for _, pos := range tc.alivePos[0][:tc.aliveCnt[0]] {
		u := &tc.units[0][pos]
		if u.hasHealSkill || u.hasProtectSkill {
			sustain = true
		}
		if readyRTAFinisher(u.fighter) && u.flags&rtaFlagHardCC == 0 {
			p.guard = pos
			carries++
		}
	}
	if carries != 1 || tc.units[0][p.guard].hpPct > 55 {
		p.guard = 0
	}
	p.attrition = sustain && !p.behind && tc.frenzyStage > 0 && tc.frenzyStage < 7 && theirs.lastBurst > 0 && e.Round-theirs.lastBurst <= 3
	return p
}
func (p rtaMatchPlan) value(tc *rtaTurnCache, c *rtaApexCand) float64 {
	pos := c.anchor.pos
	if pos <= 0 || pos >= 16 {
		return 0
	}
	q, d := c.prof, &c.delta
	var v float64
	if c.sk.BoxType != 1 {
		if p.guard != 0 && (pos == p.guard || q.isAOE) && (q.grantsInvincible || q.grantsShield || (q.isHeal && tc.units[0][p.guard].healRecvMul > 0 && tc.units[0][p.guard].flags&rtaFlagBanHeal == 0)) {
			v += 48
		}
		if p.attrition && tc.allyMinHPPct < 65 && (q.grantsShield || q.grantsImmunity) {
			v += 20
		}
		return v
	}
	if p.focus == pos && !q.isAOE && !rtaFlagsBlockDamage(tc.units[1][pos].flags) {
		v += 24
	}
	if d.killedMask != 0 {
		if p.behind || (tc.enemyHasReviver && (d.coreBrokenMask != 0 || tc.units[1][pos].hasReviveSkill)) {
			v += 40
		}
		return v
	}
	if p.punish && (d.stunMask|d.skillLockMask|d.defBrokenMask) != 0 {
		v += 32
	}
	if p.bait && !p.punish {
		if c.sk.SkillPos == 1 && (q.appliesDOT || q.grantsDefDown) {
			v += 16
		}
		if c.sk.SkillPos == 3 && q.appliesHardCC && d.stunMask == 0 && !p.behind {
			v -= 22
		}
	}
	if p.behind && (c.grantsExtra || d.stunMask != 0) {
		v += 20
	}
	return v
}
