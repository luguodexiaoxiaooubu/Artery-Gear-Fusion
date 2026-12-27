package combat

import "server/config"

func skillAllCloneCondition(c SkillAllCondition) SkillAllCondition {
	if c.And != nil {
		v := skillAllCloneCondition(*c.And)
		c.And = &v
	}
	return c
}
func skillAllConditionSubject(c SkillAllCondition, owner, target *CombatFighter, event SkillAllEvent) *CombatFighter {
	switch c.Subject {
	case "target":
		return target
	case "selected":
		return event.Selected
	case "event-actor":
		return event.Actor
	case "event-target":
		return event.Target
	}
	return owner
}

// Resolve the frozen final key to the actual still-held slot. A stale/replaced
// source pointer cannot reduce the cooldown of a replacement skill in that slot.
func (rt *SkillFWLiveRuntime) skillAllHeldSkill(f *CombatFighter, key SkillFWSkillKey) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, slot := range skillFWLiveFighterSlots(f) {
		p, ok := rt.programs[skillFWLiveProgramKey{f.skillFWActor, slot}]
		held := p.Binding.Main == key
		for _, bound := range p.Binding.Slots {
			held = held || bound == key
		}
		if ok && held && SkillFWLiveSkillKey(f.usesEnemySkillDefinitions(), p.Skill.OverviewID, p.Skill.SkillLevel) == key && f.Skills[slot] == p.Source && SkillFWLiveSkillKey(f.usesEnemySkillDefinitions(), f.Skills[slot].OverviewID, f.Skills[slot].SkillLevel) == key {
			return f.Skills[slot]
		}
	}
	return nil
}

// skillAllLivingOtherAllies counts the live same-side roster excluding self, the
// opposite side and the dead. It reads the authoritative fighters of this battle
// at evaluation time and never a stale copy.
func (rt *SkillFWLiveRuntime) skillAllLivingOtherAllies(owner *CombatFighter) int {
	count := 0
	for _, ally := range rt.FightersLocked() {
		if ally == nil || ally.IsDead || ally == owner {
			continue
		}
		if (ally.Side == SideEnemy) == (owner.Side == SideEnemy) {
			count++
		}
	}
	return count
}

func (rt *SkillFWLiveRuntime) skillAllConditionLocked(c SkillAllCondition, owner, target *CombatFighter, event SkillAllEvent) bool {
	if c.And != nil && !rt.skillAllConditionLocked(*c.And, owner, target, event) {
		return false
	}
	c.And = nil
	f := skillAllConditionSubject(c, owner, target, event)
	switch c.Kind {
	case "not-deflected-or-dodged":
		if owner == nil || f == nil || rt.currentResult == nil {
			return false
		}
		for _, h := range rt.currentResult.HitFacts {
			if h.Actor == owner.skillFWActor && h.Target == f.skillFWActor && (h.Deflected || h.Dodged) {
				return false
			}
		}
		return true
	case "damage-positive":
		if owner == nil || rt.currentResult == nil {
			return false
		}
		targetScoped := c.Subject == "target" || c.Subject == "selected" || c.Subject == "event-target"
		if targetScoped && f == nil {
			return false
		}
		for _, h := range rt.currentResult.HitFacts {
			if h.Actor == owner.skillFWActor && h.Attack && h.Damage > 0 && (!targetScoped || h.Target == f.skillFWActor) {
				return true
			}
		}
		return event.Attack && event.Actor == owner && event.Damage > 0 && (!targetScoped || event.Target == f)
	case "enemy-damage-positive":
		if owner == nil || rt.currentResult == nil {
			return false
		}
		for _, h := range rt.currentResult.HitFacts {
			if h.Actor != owner.skillFWActor || !h.Attack || h.Damage <= 0 {
				continue
			}
			if tgt, ok := rt.FighterLocked(h.Target); ok && tgt != nil && (tgt.Side == SideEnemy) != (owner.Side == SideEnemy) {
				return true
			}
		}
		return false
	case "knockback-landed-at-least":
		return rt.currentResult != nil && rt.currentResult.KnockbackLandedCount >= int(c.Value)
	case "has-corrosion-stacks":
		return c.Value > 0 && corrosionStackCount(f) >= c.Value
	case "enemy-any-corrosion-stacks":
		if owner == nil || c.Value <= 0 {
			return false
		}
		for _, foe := range rt.Engine.t47LivingFoesLocked(owner) {
			if corrosionStackCount(foe) >= c.Value {
				return true
			}
		}
		return false
	case "cd-ready", "cd-on-cooldown":
		sk := rt.skillAllHeldSkill(f, c.Skill)
		return sk != nil && (c.Kind == "cd-ready" && sk.CurrentCD == 0 || c.Kind == "cd-on-cooldown" && sk.CurrentCD > 0)
	case "other-ally-alive-count-at-least", "other-ally-alive-count-below":
		// t33: only the live same-side roster is counted: real admitted fighters,
		// excluding self, the opposite side and the dead. Whether a single skill may
		// then grant an extra attack or a support action stays the author's exact
		// evidence, not a shared cap.
		count := rt.skillAllLivingOtherAllies(owner)
		if c.Kind == "other-ally-alive-count-below" {
			// "除自身外己方目标全部死亡" is expressed as count < 1: an empty other-ally
			// roster therefore satisfies it, and whether that empty case is legal stays
			// the owning partition's original-text decision.
			return count < int(c.Value)
		}
		return count >= int(c.Value)
	case "non-basic-attack":
		return event.Attack && !event.BasicAttack
	case "aoe-attack":
		return event.Attack && event.DesignGroup
	case "single-extra-or-reaction":
		return event.Attack && event.DesignSingle && event.Extra
	case "ally-has-debuff", "other-ally-has-debuff":
		if owner == nil {
			return false
		}
		exclSelf := c.Kind == "other-ally-has-debuff"
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead || (exclSelf && ally == owner) {
				continue
			}
			if (ally.Side == SideEnemy) == (owner.Side == SideEnemy) && t225CountDebuffs(ally) > 0 {
				return true
			}
		}
		return false
	case "enemy-any-has-debuff":
		if owner == nil {
			return false
		}
		for _, foe := range rt.FightersLocked() {
			if foe == nil || foe.IsDead {
				continue
			}
			if (foe.Side == SideEnemy) != (owner.Side == SideEnemy) && t225CountDebuffs(foe) > 0 {
				return true
			}
		}
		return false
	case "enemy-any-debuff-count-at-least":
		if owner == nil {
			return false
		}
		for _, foe := range rt.FightersLocked() {
			if foe == nil || foe.IsDead {
				continue
			}
			if (foe.Side == SideEnemy) != (owner.Side == SideEnemy) && t225CountDebuffs(foe) >= int(c.Value) {
				return true
			}
		}
		return false
	case "ally-has-state", "other-ally-has-state":
		if owner == nil {
			return false
		}
		exclSelf := c.Kind == "other-ally-has-state"
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead || (exclSelf && ally == owner) {
				continue
			}
			if (ally.Side == SideEnemy) == (owner.Side == SideEnemy) && skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-state", Value: c.Value}, owner, ally, event) {
				return true
			}
		}
		return false
	case "ally-has-influence":
		if owner == nil {
			return false
		}
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead {
				continue
			}
			if (ally.Side == SideEnemy) == (owner.Side == SideEnemy) && skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-influence", Value: c.Value}, owner, ally, event) {
				return true
			}
		}
		return false
	case "enemy-any-has-state", "enemy-all-have-state", "enemy-any-has-influence", "enemy-all-have-influence":
		if owner == nil {
			return false
		}
		checkInf := c.Kind == "enemy-any-has-influence" || c.Kind == "enemy-all-have-influence"
		requireAll := c.Kind == "enemy-all-have-state" || c.Kind == "enemy-all-have-influence"
		kind := "has-state"
		if checkInf {
			kind = "has-influence"
		}
		living := 0
		for _, foe := range rt.FightersLocked() {
			if foe == nil || foe.IsDead || (foe.Side == SideEnemy) == (owner.Side == SideEnemy) {
				continue
			}
			living++
			ok := skillAllCondition(SkillAllCondition{Subject: "target", Kind: kind, Value: c.Value}, owner, foe, event)
			if !requireAll && ok {
				return true
			}
			if requireAll && !ok {
				return false
			}
		}
		return requireAll && living > 0
	case "enemy-none-has-state":
		if owner == nil {
			return false
		}
		for _, foe := range rt.FightersLocked() {
			if foe == nil || foe.IsDead || (foe.Side == SideEnemy) == (owner.Side == SideEnemy) {
				continue
			}
			if skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-state", Value: c.Value}, owner, foe, event) {
				return false
			}
		}
		return true
	case "ally-all-have-influence", "ally-all-lack-debuff":
		if owner == nil {
			return false
		}
		living := 0
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead || (ally.Side == SideEnemy) != (owner.Side == SideEnemy) {
				continue
			}
			living++
			if c.Kind == "ally-all-have-influence" {
				if !skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-influence", Value: c.Value}, owner, ally, event) {
					return false
				}
			} else if skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-debuff"}, owner, ally, event) {
				return false
			}
		}
		return living > 0
	case "ally-has-buff":
		for _, ally := range rt.FightersLocked() {
			if !ally.IsDead && (ally.Side == SideEnemy) == (owner.Side == SideEnemy) && skillAllCondition(SkillAllCondition{Subject: "target", Kind: "has-buff"}, owner, ally, event) {
				return true
			}
		}
		return false
	case "applied-state":
		res := rt.currentResult
		if f == nil || res == nil {
			return false
		}
		for _, buff := range f.Buffs {
			if buff == nil {
				continue
			}
			k := buff.Application
			if k.Seq > res.ApplicationStart && k.TargetSide == f.Side && k.TargetPos == f.Position && k.SourceSide == owner.Side && k.SourcePos == owner.Position && k.BuffID == c.Value {
				if meta, known := rt.State.StatusMeta[buff]; known && meta.Source != owner.skillFWActor {
					continue
				}
				return true
			}
		}
		return false
	}
	return skillAllCondition(c, owner, target, event)
}

func skillAllCountBuffs(f *CombatFighter, kind string) int {
	if f == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if skillAllStatusClass(b, kind, 0) {
			n++
		}
	}
	return n
}

// 希琳二技只对除自身外当前生命值最低的一人净化及推条。
func isHileenGroupHeal(id int32) bool {
	switch id {
	case 15010002, 15010004, 15010011, 15010012, 15010013, 15010014:
		return true
	}
	return false
}

func (rt *SkillFWLiveRuntime) skillAllPickExtremeAlly(owner *CombatFighter, excludeSelf bool, pickHighestAtk bool, candidate SkillAllCondition, event SkillAllEvent) *CombatFighter {
	if owner == nil {
		return nil
	}
	var best *CombatFighter
	for _, ally := range rt.FightersLocked() {
		if ally == nil || ally.IsDead || (excludeSelf && ally == owner) {
			continue
		}
		if (ally.Side == SideEnemy) != (owner.Side == SideEnemy) {
			continue
		}
		if candidate.Kind != "" && !rt.skillAllConditionLocked(candidate, owner, ally, event) {
			continue
		}
		if best == nil {
			best = ally
			continue
		}
		if pickHighestAtk {
			a1, a2 := ally.EffectiveAtk(), best.EffectiveAtk()
			if a1 > a2 || (a1 == a2 && ally.Position < best.Position) {
				best = ally
			}
			continue
		}
		// lowest HP ratio: compare ally.HP/ally.EffectiveMaxHP vs best.HP/best.EffectiveMaxHP via cross-product
		if excludeSelf && isHileenGroupHeal(event.Skill.ID) && event.Actor == owner {
			if ally.HP < best.HP || (ally.HP == best.HP && ally.Position < best.Position) {
				best = ally
			}
			continue
		}
		m1 := int64(ally.EffectiveMaxHP())
		if m1 <= 0 {
			m1 = 1
		}
		m2 := int64(best.EffectiveMaxHP())
		if m2 <= 0 {
			m2 = 1
		}
		left := int64(ally.HP) * m2
		right := int64(best.HP) * m1
		if left < right || (left == right && ally.Position < best.Position) {
			best = ally
		}
	}
	return best
}

func skillAllCountMatchingState(f *CombatFighter, filter int32) int {
	if f == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if filter == 0 {
			n++
			continue
		}
		if filter > 10000 {
			if b.StateID == filter {
				n++
			}
			continue
		}
		if cfg, ok := config.GetConfigManager().GetBuffState(b.StateID); ok && cfg != nil && cfg.Influence == filter {
			n++
		}
	}
	return n
}

func (rt *SkillFWLiveRuntime) skillAllAmount(v SkillAllValue, actor, target *CombatFighter, event SkillAllEvent) int64 {
	var base int64
	switch v.Basis {
	case "flat":
		base = 1
	case "actor-atk":
		base = int64(actor.EffectiveAtk())
	case "actor-def":
		base = int64(actor.EffectiveDef())
	case "actor-maxhp":
		base = int64(actor.EffectiveMaxHP())
	case "actor-hp":
		base = int64(actor.HP)
	case "actor-losthp":
		base = int64(actor.EffectiveMaxHP() - actor.HP)
	case "actor-speed":
		// EffectiveSpd() is in milli-points (1000 = 1.0 displayed speed); callers using
		// this basis must account for the 1000x scale in Denominator.
		base = int64(actor.EffectiveSpd())
	case "actor-current-cp":
		if actor != nil {
			base = int64(actor.CP)
		}
	case "self-buff-count":
		base = int64(skillAllCountBuffs(actor, "buff"))
	case "self-debuff-count":
		base = int64(t225CountDebuffs(actor))
	case "self-state-count":
		base = int64(skillAllCountMatchingState(actor, v.StateFilter))
	case "target-buff-count":
		base = int64(skillAllCountBuffs(target, "buff"))
	case "target-debuff-count":
		base = int64(t225CountDebuffs(target))
	case "target-state-count":
		base = int64(skillAllCountMatchingState(target, v.StateFilter))
	case "target-maxhp", "recipient-maxhp":
		if target != nil {
			base = int64(target.EffectiveMaxHP())
		}
	case "target-hp", "recipient-hp":
		if target != nil {
			base = int64(target.HP)
		}
	case "target-losthp", "recipient-losthp":
		if target != nil {
			base = max(0, int64(target.EffectiveMaxHP()-target.HP))
		}
	case "knockback-landed-count":
		if rt != nil && rt.currentResult != nil {
			base = int64(rt.currentResult.KnockbackLandedCount)
		}
	case "target-crit":
		// t26: the beneficiary target's real crit chance in permyriad (the same
		// scale rollCrit uses). Read-only: the shared executor never writes Crit,
		// copies buffs or re-derives anything from the plan. The per-level
		// coefficient (Numerator/Denominator) stays author input from the owning
		// partition; no skill ID is matched here.
		base = int64(target.EffectiveCrit())
	case "event-damage":
		base = int64(event.Damage)
	case "ally-alive-count", "other-ally-alive-count":
		if actor != nil {
			excludeSelf := v.Basis == "other-ally-alive-count"
			for _, ally := range rt.FightersLocked() {
				if ally == nil || ally.IsDead || (excludeSelf && ally == actor) {
					continue
				}
				if (ally.Side == SideEnemy) == (actor.Side == SideEnemy) {
					base++
				}
			}
		}
	case "enemy-alive-count":
		if actor != nil {
			for _, foe := range rt.FightersLocked() {
				if foe == nil || foe.IsDead {
					continue
				}
				if (foe.Side == SideEnemy) != (actor.Side == SideEnemy) {
					base++
				}
			}
		}
	}
	out := base*v.Numerator/v.Denominator + v.Offset
	if v.MaxCap > 0 && out > v.MaxCap {
		out = v.MaxCap
	}
	return out
}

// skillAllHitMatches applies the condition subject rule to one committed hit
// fact. "self" accepts a hit this fighter took part in; every other subject is
// the hit's target.
func skillAllHitMatches(hit SkillAllHitFact, subject string, f *CombatFighter) bool {
	if f == nil {
		return false
	}
	switch subject {
	case "self":
		return hit.Actor == f.skillFWActor || hit.Target == f.skillFWActor
	case "event-actor":
		return hit.Actor == f.skillFWActor
	default:
		return hit.Target == f.skillFWActor
	}
}

func skillAllCondition(c SkillAllCondition, owner, target *CombatFighter, event SkillAllEvent) bool {
	if c.And != nil && !skillAllCondition(*c.And, owner, target, event) {
		return false
	}
	f := skillAllConditionSubject(c, owner, target, event)
	switch c.Kind {
	case "attack":
		return event.Attack
	case "design-single":
		return event.Attack && event.DesignSingle
	case "direct-kill", "hp-before-below", "landed", "critical", "deflected":
		if event.Hits != nil {
			for _, hit := range event.Hits {
				if f == nil {
					continue
				}
				if !skillAllHitMatches(hit, c.Subject, f) {
					continue
				}
				if c.Kind == "direct-kill" && hit.DirectKill || c.Kind == "landed" && hit.Landed || c.Kind == "critical" && hit.Critical || c.Kind == "deflected" && hit.Deflected || c.Kind == "hp-before-below" && int64(hit.HPBefore)*1000 < int64(f.EffectiveMaxHP())*int64(c.Value) {
					return true
				}
			}
			return false
		}
		if c.Kind == "direct-kill" {
			return event.DirectKill
		}
	}
	if c.Kind == "not-critical" {
		// t33: the negation of this attack's own committed hit facts. Because it
		// reads hits, a non-attack event (no hits at all) can never satisfy it, and
		// it never looks at the actor's initial Crit panel value.
		if f == nil || len(event.Hits) == 0 {
			return false
		}
		matched := 0
		for _, hit := range event.Hits {
			if !skillAllHitMatches(hit, c.Subject, f) {
				continue
			}
			matched++
			if hit.Critical {
				return false
			}
		}
		return matched > 0
	}
	f = skillAllConditionSubject(c, owner, target, event)
	switch c.Kind {
	case "always":
		return true
	case "not-self":
		return f != nil && owner != nil && f != owner
	case "landed":
		return event.Landed
	case "critical":
		return event.Critical
	case "deflected":
		return event.Deflected
	case "normal-action":
		return !event.Extra
	case "extra-action":
		return event.Extra
	case "basic-attack":
		return event.BasicAttack && !event.Extra
	case "normal-group-attack":
		// 15900204 原句「受到群体攻击时…追加攻击、反击、援护攻击时不会触发」。
		// 群体取冻结 plan 的最窄事实 DesignGroup（amount>1||amount==-1，由
		// skillfw_live_cast.go prepare 冻结、构造器复制到 event），不把当前命中人数
		// 当设计群体，也不把 !DesignSingle 当群体等价物（amount=0 会被 selector 当单体）。
		// 非 extra 取真实 CastInput.Extra/isExtraCast 域；旧 DesignSingle/Extra 语义不变。
		return event.Attack && event.DesignGroup && !event.Extra
	}
	if f == nil {
		return false
	}
	switch c.Kind {
	case "hp-positive":
		return f.HP > 0 && !f.IsDead
	case "speed-below":
		// EffectiveSpd() is in milli-points (1000 = 1.0 displayed speed), whereas
		// rule thresholds authored from skill text (e.g. 175 / 140) are in displayed speed points.
		return int64(f.EffectiveSpd()) < int64(c.Value)*1000
	case "lacks-influence":
		c.Kind = "has-influence"
		c.And = nil
		return !skillAllCondition(c, owner, target, event)
	case "hp-below":
		return int64(f.HP)*1000 < int64(f.EffectiveMaxHP())*int64(c.Value)
	case "hp-at-most":
		return int64(f.HP)*1000 <= int64(f.EffectiveMaxHP())*int64(c.Value)
	case "hp-at-least":
		return int64(f.HP)*1000 >= int64(f.EffectiveMaxHP())*int64(c.Value)
	case "hp-above":
		return int64(f.HP)*1000 > int64(f.EffectiveMaxHP())*int64(c.Value)
	case "hp-equals-points":
		// t29: absolute current HP **points**, never a ratio of MaxHP. Value=1 means
		// exactly 1 HP, so HP 0 and HP 2 are both false for Value 1 no matter what
		// MaxHP is. Only the resolved subject's authoritative Fighter.HP is read, at
		// execution/event time (after any 不屈 1-HP rollback or real death).
		return int64(f.HP) == int64(c.Value)
	case "cp-at-least":
		return f.CP >= c.Value
	case "cp-below":
		return f.CP < c.Value
	case "rank-at-least":
		return f.Rank >= c.Value
	case "target-is-boss":
		return f.IsBoss
	case "target-debuff-count-at-least", "self-debuff-count-at-least":
		return t225CountDebuffs(f) >= int(c.Value)
	case "self-buff-count-at-least", "target-buff-count-at-least":
		return skillAllCountBuffs(f, "buff") >= int(c.Value)
	case "lacks-any-gain", "lacks-buff":
		c.Kind = "has-buff"
		return !skillAllCondition(c, owner, target, event)
	case "lacks-debuff":
		c.Kind = "has-debuff"
		return !skillAllCondition(c, owner, target, event)
	case "lacks-shield":
		c.Kind = "has-shield"
		return !skillAllCondition(c, owner, target, event)
	case "has-frozen-5":
		return t85IsFrozenFiveActive(f)
	case "has-buff", "has-debuff", "has-any-gain", "has-immortal", "has-shield", "has-influence", "has-state-influence":
		for _, b := range f.Buffs {
			if b == nil {
				continue
			}
			cfg, ok := config.GetConfigManager().GetBuffState(b.StateID)
			if !ok {
				continue
			}
			if cfg == nil {
				continue
			}
			if c.Kind == "has-shield" && isShieldBuffState(b.StateID) || (c.Kind == "has-influence" || c.Kind == "has-state-influence") && cfg.Influence == c.Value {
				return true
			}
			if c.Kind == "has-immortal" && cfg.Influence == BuffInfluenceImmortal || (c.Kind == "has-buff" || c.Kind == "has-any-gain") && (cfg.Type == 1 || isShieldBuffState(b.StateID)) || c.Kind == "has-debuff" && (cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(b.StateID)) {
				return true
			}
		}
		return false
	case "has-state", "lacks-state":
		has := false
		for _, b := range f.Buffs {
			if b != nil && b.StateID == c.Value {
				has = true
				break
			}
		}
		if c.Kind == "has-state" {
			return has
		}
		return !has
	}
	return false
}
func (rt *SkillFWLiveRuntime) skillAllTargets(e SkillAllEffect, owner *CombatFighter, selected []SkillFWActorRef, event SkillAllEvent) []SkillFWActorRef {
	var out []SkillFWActorRef
	if e.Audience == "random-allies" {
		e.Audience = "allies"
	}
	if e.Audience == "random-other-allies" {
		e.Audience = "other-allies"
	}
	if e.Audience == "random-enemies" {
		e.Audience = "enemies"
	}
	add := func(f *CombatFighter) {
		if f != nil && !f.IsDead && (e.Candidate.Kind == "" || rt.skillAllConditionLocked(e.Candidate, owner, f, event)) {
			out = append(out, f.skillFWActor)
		}
	}
	switch e.Audience {
	case "primary":
		if event.Selected != nil {
			selected = []SkillFWActorRef{event.Selected.skillFWActor}
		} else if rt.currentResult != nil {
			selected = []SkillFWActorRef{rt.currentResult.Plan.Primary}
		}
		for _, ref := range selected {
			if f, ok := rt.FighterLocked(ref); ok {
				add(f)
			}
		}
		return out
	case "self":
		add(owner)
	case "event-actor":
		add(event.Actor)
	case "event-target":
		add(event.Target)
	case "lowest-spd-enemy":
		if owner == nil {
			return out
		}
		candidates := make([]*CombatFighter, 0, 4)
		for _, fighter := range rt.FightersLocked() {
			if fighter == nil || fighter.IsDead {
				continue
			}
			if (fighter.Side == SideEnemy) == (owner.Side == SideEnemy) {
				continue
			}
			if e.Candidate.Kind != "" && !rt.skillAllConditionLocked(e.Candidate, owner, fighter, event) {
				continue
			}
			candidates = append(candidates, fighter)
		}
		if lowest := skillsParallelB02LowestSpeedOpponent(owner, candidates); lowest != nil {
			out = append(out, lowest.skillFWActor)
		}
		return out
	case "lowest-hp-ally":
		add(rt.skillAllPickExtremeAlly(owner, false, false, e.Candidate, event))
		return out
	case "lowest-hp-other-ally":
		add(rt.skillAllPickExtremeAlly(owner, true, false, e.Candidate, event))
		return out
	case "highest-atk-ally":
		add(rt.skillAllPickExtremeAlly(owner, false, true, e.Candidate, event))
		return out
	case "highest-atk-other-ally":
		add(rt.skillAllPickExtremeAlly(owner, true, true, e.Candidate, event))
		return out
	case "highest-hp-ally":
		if owner == nil {
			return out
		}
		var best *CombatFighter
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead || (ally.Side == SideEnemy) != (owner.Side == SideEnemy) {
				continue
			}
			if e.Candidate.Kind != "" && !rt.skillAllConditionLocked(e.Candidate, owner, ally, event) {
				continue
			}
			if best == nil {
				best = ally
				continue
			}
			m1, m2 := max(int64(ally.EffectiveMaxHP()), 1), max(int64(best.EffectiveMaxHP()), 1)
			lhs, rhs := int64(ally.HP)*m2, int64(best.HP)*m1
			if lhs > rhs || (lhs == rhs && ally.Position < best.Position) {
				best = ally
			}
		}
		add(best)
		return out
	case "lowest-hp-enemy":
		if owner == nil {
			return out
		}
		var best *CombatFighter
		for _, foe := range rt.FightersLocked() {
			if foe == nil || foe.IsDead || (foe.Side == SideEnemy) == (owner.Side == SideEnemy) {
				continue
			}
			if e.Candidate.Kind != "" && !rt.skillAllConditionLocked(e.Candidate, owner, foe, event) {
				continue
			}
			if best == nil {
				best = foe
				continue
			}
			m1, m2 := max(int64(foe.EffectiveMaxHP()), 1), max(int64(best.EffectiveMaxHP()), 1)
			lhs, rhs := int64(foe.HP)*m2, int64(best.HP)*m1
			if lhs < rhs || (lhs == rhs && foe.Position < best.Position) {
				best = foe
			}
		}
		add(best)
		return out
	case "highest-atk-enemy":
		if owner == nil {
			return out
		}
		var best *CombatFighter
		for _, foe := range rt.FightersLocked() {
			if foe == nil || foe.IsDead || (foe.Side == SideEnemy) == (owner.Side == SideEnemy) {
				continue
			}
			if e.Candidate.Kind != "" && !rt.skillAllConditionLocked(e.Candidate, owner, foe, event) {
				continue
			}
			if best == nil {
				best = foe
				continue
			}
			a1, a2 := foe.EffectiveAtk(), best.EffectiveAtk()
			if a1 > a2 || (a1 == a2 && foe.Position < best.Position) {
				best = foe
			}
		}
		add(best)
		return out
	case "debuffed-allies":
		if owner == nil {
			return out
		}
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead || (ally.Side == SideEnemy) != (owner.Side == SideEnemy) || t225CountDebuffs(ally) == 0 {
				continue
			}
			add(ally)
		}
		return out
	case "most-debuffed-ally":
		if owner == nil {
			return out
		}
		var best *CombatFighter
		bestCnt := 0
		for _, ally := range rt.FightersLocked() {
			if ally == nil || ally.IsDead || (ally.Side == SideEnemy) != (owner.Side == SideEnemy) {
				continue
			}
			if e.Candidate.Kind != "" && !rt.skillAllConditionLocked(e.Candidate, owner, ally, event) {
				continue
			}
			cnt := t225CountDebuffs(ally)
			if cnt <= 0 {
				continue
			}
			if best == nil || cnt > bestCnt || (cnt == bestCnt && ally.Position < best.Position) {
				best, bestCnt = ally, cnt
			}
		}
		add(best)
		return out
	case "other-enemies":
		var primaryRef SkillFWActorRef
		if event.Selected != nil {
			primaryRef = event.Selected.skillFWActor
		} else if rt.currentResult != nil {
			primaryRef = rt.currentResult.Plan.Primary
		}
		for _, f := range rt.FightersLocked() {
			if f == nil || f.IsDead {
				continue
			}
			if (f.Side == SideEnemy) != (owner.Side == SideEnemy) && f.skillFWActor != primaryRef {
				add(f)
			}
		}
		return out
	case "selected":
		for _, ref := range selected {
			if f, ok := rt.FighterLocked(ref); ok {
				add(f)
			}
		}
	default:
		for _, f := range rt.FightersLocked() {
			same := (f.Side == SideEnemy) == (owner.Side == SideEnemy)
			if e.Audience == "enemies" && !same || e.Audience == "allies" && same || e.Audience == "other-allies" && same && f != owner {
				add(f)
			}
		}
	}
	return out
}
