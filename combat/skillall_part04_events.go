package combat

import "server/config"

// part04 被动与事件结论（t6）。
//
// 本区被动 overview（含体验怪/敌方被动与追击弹药如 15000205）的触发语义
// 已有生产消费者，不由 SkillAll 事件规则重复认领：
//  - lvNPassive 永久挂载：AttachPassiveSkills（战斗/波次装配，skillfw_live_compile.go
//    SkillFWLiveCompileInputForSkill 被动分支 adopted 载体，timing onWave）。
//  - 受击/回合/死亡/追击/协战事件：attacked_clauses、later_cond、t35 追击/反击/
//    援助队列、t60、extraTurn/dispel 具名表（各表按技能 ID 精确键控）。
//  - 15000205 自锐性航弹：hero_b03g01.go b03LeilaAmmo 弹药槽消费（t35 裂隙箭雨同构）。
//  - 支援周期攻击（157001xx 组）与 Supportassist 入场：support.go 独立费用池。
//
// 因此本区 Phase=event 的 SkillAll 规则在 t6 为空；若后续发现某被动触发在
// 上述表中确无消费者，由 t7 按准确函数/时点/原版证据接线，本区届时再登记
// 具名事件规则。本文件保留审计 helper 供测试与台账使用。

// skillAllPart04IgnoresElementCounter covers both sides of the
// 15014002/15014004 and EW1..30 (15014011..14) passive clause. The real passive
// carrier must be mounted; 50140210 is a generic influence and is never
// interpreted on its own. AttachPassiveSkills does not mount passives when the
// engine disables them.
func skillAllPart04IgnoresElementCounter(f *CombatFighter) bool {
	if f == nil || f.IsDead || !f.HasBuff(50140210) {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.IsPassive && sk.SkillLevel >= 1 && sk.SkillLevel <= 7 &&
			(sk.OverviewID == 15014002 || sk.OverviewID == 15014004 ||
				(sk.OverviewID >= 15014011 && sk.OverviewID <= 15014014)) {
			return true
		}
	}
	return false
}

// skillAllPart04VeronicaDefBonus covers the permanent 30% defense clause of
// awakened 15014004 L1–7. All levels mount 50140250; requiring both the
// passive and its carrier avoids granting it when passives are disabled.
func skillAllPart04VeronicaDefBonus(f *CombatFighter) bool {
	if f == nil || f.IsDead || !f.HasBuff(50140250) {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.IsPassive && sk.OverviewID == 15014004 && sk.SkillLevel >= 1 && sk.SkillLevel <= 7 {
			return true
		}
	}
	return false
}

// skillAllPart04OnGuardianDodgeLocked consumes both guaranteed dodge (5052) and
// natural evasion/deflect (influence==0) for the 15006782 L1 passive (D4-01).
func (e *CombatEngine) skillAllPart04OnGuardianDodgeLocked(defender *CombatFighter, influence int32, res *SkillExecutionResult) {
	if e == nil || e.passivesDisabled || defender == nil || defender.IsDead || res == nil || (influence != 0 && influence != BuffInfluenceGuaranteedDodge52) {
		return
	}
	for _, slot := range skillFWLiveFighterSlots(defender) {
		sk := defender.Skills[slot]
		if sk != nil && sk.IsPassive && sk.OverviewID == 15006782 && sk.SkillLevel == 1 {
			e.l04GrantHiddenLocked(defender, 1)
			e.l04ReduceAllOwnCDLocked(defender, 1, res)
			return
		}
	}
}

// 15006696 L1: after being attacked, the attacker has a 20% chance
// to receive stun for one round. The caller supplies the existing attacked event.
func (e *CombatEngine) skillAllPart04OnSpiderAttackedLocked(victim, attacker *CombatFighter) {
	if e == nil || e.passivesDisabled || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead || victim.Side == attacker.Side {
		return
	}
	for _, slot := range skillFWLiveFighterSlots(victim) {
		sk := victim.Skills[slot]
		if sk == nil || !sk.IsPassive || sk.OverviewID != 15006696 || sk.SkillLevel != 1 {
			continue
		}
		spec := t296SpecFor(sk.OverviewID, sk.SkillLevel, BuffInfluenceStun)
		if spec == nil || !e.rollT296PercentLocked(attacker, 20, "part04:15006696:stun:prob", uint16(attacker.Position)) {
			return
		}
		if e.stateResistBlockLocked(victim, attacker, resistGateSpec{StateID: spec.StateID, Duration: 1, LegacyHostile: true}, "part04:15006696:stun:resist", uint16(attacker.Position)) != resistNotBlocked {
			e.t302QueueResistLocked(attacker)
			return
		}
		spec.Duration = 1
		spec.Label = "part04:15006696:stun"
		spec.SourceSide, spec.SourcePos = victim.Side, victim.Position
		e.applyBuffLocked(attacker.Side, attacker.Position, spec)
		return
	}
}

// 15000194 L1: a taunted attacker provokes the holder to counter with
// the actually held 15000191. A taunt source match is not required by the text.
func (e *CombatEngine) skillAllPart04OnNeoAttackedLocked(victim, attacker *CombatFighter) {
	if e == nil || e.passivesDisabled || e.executingCounter || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead || victim.Side == attacker.Side {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	taunted := false
	for _, buff := range attacker.Buffs {
		if buff == nil {
			continue
		}
		state, ok := mgr.GetBuffState(buff.StateID)
		if ok && state != nil && state.ItemShow == BuffItemShowForcedAttack {
			taunted = true
			break
		}
	}
	if !taunted {
		return
	}
	var passive bool
	var counter *CombatSkill
	var slot int32
	for _, candidate := range t114SortedSlots(victim) {
		sk := victim.Skills[candidate]
		if sk == nil || sk.SkillLevel != 1 {
			continue
		}
		if sk.IsPassive && sk.OverviewID == 15000194 {
			passive = true
		}
		if !sk.IsPassive && sk.OverviewID == 15000191 {
			counter, slot = sk, candidate
		}
	}
	if passive && counter != nil {
		e.t35RunExtraLocked(t35ExtraReq{
			actor: victim.ID, actorRef: t35ActorRefForEngineLocked(e, victim), actorRefRequired: true, slot: slot, targetPos: attacker.Position,
			key:        t35EventKey("part04:15000194", victim.ID, attacker.ID),
			stageparam: 3, skill: counter, counter: true,
		})
	}
}

// skillAllPart04NeoAfter191HitLocked queues the damage-only 192 profile when
// the 191 counter target has a debuff. The source text does not require a hit
// or positive damage, so the observer's landed flag is deliberately unused.
func (e *CombatEngine) skillAllPart04NeoAfter191HitLocked(actor, target *CombatFighter, sk *CombatSkill, _ bool) {
	if e == nil || !e.executingCounter || actor == nil || target == nil || actor.IsDead || target.IsDead || actor.Side == target.Side || sk == nil || sk.OverviewID != 15000191 || sk.SkillLevel != 1 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	hasDebuff := false
	for _, buff := range target.Buffs {
		if buff == nil {
			continue
		}
		state, ok := mgr.GetBuffState(buff.StateID)
		if ok && state != nil && state.Type == 2 {
			hasDebuff = true
			break
		}
	}
	if !hasDebuff {
		return
	}
	for _, slot := range t114SortedSlots(actor) {
		child := actor.Skills[slot]
		if child != nil && !child.IsPassive && child.OverviewID == 15000192 && child.SkillLevel == 1 {
			e.t35RunExtraLocked(t35ExtraReq{
				actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: target.Position,
				key:        t35EventKey("part04:15000191:15000192", actor.ID, target.ID),
				stageparam: 4, skill: child, counter: true, damageOnly: true,
			})
			return
		}
	}
}
