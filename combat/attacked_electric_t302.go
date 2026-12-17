package combat

import (
	"log"
	"regexp"
	"strconv"
	"strings"

	"server/skilltext"
)

// t302：受击类「电击」子句三条，全部挂真实受击命中后入口（t12OnHitTriggersLocked 尾部），
// 复用既有电击状态 buffStateElectric(50000331)、既有 BuffSpec/config 口径与既有抵抗门。
//
// 原文（i18n_all_shards.lua 逐字）：
//
//	15008285（lv1，22306 行区外 26410 行）
//	  「受到攻击时，若攻击者存在自身造成的〈电击〉状态，则会延长该〈电击〉状态 1 回合。」
//	  ⇒ 延长，不是新施加；owner 必须是**持有者自己**造成的电击（SourceSide/SourcePos 比对），
//	    攻击者身上由他人（或其它单位）造成的电击一律不动。
//	15003182（lv1，22306 行）
//	  「受到攻击时，对攻击者造成〈电击〉状态，持续 2 回合；有 50% 的概率额外再对攻击者造成
//	    1 个〈电击〉状态，持续 2 回合。」
//	  ⇒ 100% 一发 + 50% 掷骰再一发（数量/持续逐项取原文）。
//	15900911（lv1，37186 行）
//	  「每第 2 次受到攻击时，对攻击者造成 电击 状态，持续 2 回合。」
//	  ⇒ 自身受击计数每满 N 次触发一次。
//
// 同文件外的 lanes（15003182 的「每受到 3 次攻击给自身护盾」、其它受击减伤/推条/反击）
// 不在本文件实现（合同要求归独立 lane），本文件只接电击子句。
const (
	t302SkillExtend int32 = 15008285 // 延长自身造成的电击
	t302SkillProb   int32 = 15003182 // 受击 100% 电击 + 50% 额外 1 个
	t302SkillEvery  int32 = 15900911 // 每第 N 次受击电击
)

var (
	reT302Extend = regexp.MustCompile(`受到攻击时，若攻击者存在自身造成的〈电击〉状态，则会延长该〈电击〉状态\s*([0-9]+)\s*回合`)
	reT302Prob   = regexp.MustCompile(`受到攻击时，对攻击者造成〈电击〉状态，持续\s*([0-9]+)\s*回合；有\s*([0-9]+)\s*%\s*的概率额外再对攻击者造成\s*([0-9]+)\s*个〈电击〉状态，持续\s*([0-9]+)\s*回合`)
	reT302Every  = regexp.MustCompile(`每第\s*([0-9]+)\s*次受到攻击时，对攻击者造成\s*电击\s*状态，持续\s*([0-9]+)\s*回合`)
)

// t302ExtendSpec 15008285：延长回合数（原文逐级取，缺一 fail-open）。
type t302ExtendSpec struct{ Extend int32 }

// t302ProbSpec 15003182：基础电击持续/概率/额外数量/额外持续。
type t302ProbSpec struct {
	Duration   int32
	ProbPct    int32
	ExtraCount int32
	ExtraDur   int32
}

// t302EverySpec 15900911：每 N 次受击、电击持续。
type t302EverySpec struct {
	Every    int32
	Duration int32
}

// t302Text 精确等级原文（不近填、不跨技能拼句）。
func t302Text(ovID, level int32) (string, bool) {
	if level <= 0 {
		return "", false
	}
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		return "", false
	}
	return skilltext.StripMarkup(raw), true
}

func t302Atoi(s string) (int32, bool) {
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int32(n), true
}

func t302ExtendSpecFor(ovID, level int32) (t302ExtendSpec, bool) {
	var out t302ExtendSpec
	text, ok := t302Text(ovID, level)
	if !ok {
		return out, false
	}
	m := reT302Extend.FindStringSubmatch(text)
	if len(m) < 2 {
		return out, false
	}
	n, ok := t302Atoi(m[1])
	if !ok {
		return out, false
	}
	out.Extend = n
	return out, true
}

func t302ProbSpecFor(ovID, level int32) (t302ProbSpec, bool) {
	var out t302ProbSpec
	text, ok := t302Text(ovID, level)
	if !ok {
		return out, false
	}
	m := reT302Prob.FindStringSubmatch(text)
	if len(m) < 5 {
		return out, false
	}
	dur, ok1 := t302Atoi(m[1])
	prob, ok2 := t302Atoi(m[2])
	cnt, ok3 := t302Atoi(m[3])
	edur, ok4 := t302Atoi(m[4])
	if !ok1 || !ok2 || !ok3 || !ok4 || prob > 100 {
		return out, false
	}
	out.Duration, out.ProbPct, out.ExtraCount, out.ExtraDur = dur, prob, cnt, edur
	return out, true
}

func t302EverySpecFor(ovID, level int32) (t302EverySpec, bool) {
	var out t302EverySpec
	text, ok := t302Text(ovID, level)
	if !ok {
		return out, false
	}
	m := reT302Every.FindStringSubmatch(text)
	if len(m) < 3 {
		return out, false
	}
	every, ok1 := t302Atoi(m[1])
	dur, ok2 := t302Atoi(m[2])
	if !ok1 || !ok2 {
		return out, false
	}
	out.Every, out.Duration = every, dur
	return out, true
}

// t302SkillOf 持有判定（逐技能读原文；不匹配的一律 ok=false）。
func t302SkillOf(f *CombatFighter, ovID int32) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID == ovID {
			return sk
		}
	}
	return nil
}

// t302QueueResistLocked 抵抗表现（与 active_buffs.go 的主动施加同一伪效果与文案口径）。
func (e *CombatEngine) t302QueueResistLocked(target *CombatFighter) {
	if e == nil || target == nil {
		return
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist,
	})
}

// t302ApplyElectricLocked 对攻击者施加电击：复用既有状态 id/BuffSpec、t68 固定抵抗与
// debuffResisted 单一抵抗入口（施加是施加 ⇒ 该吃的抵抗照吃；不新增概率、不改生产概率）。
func (e *CombatEngine) t302ApplyElectricLocked(holder, attacker *CombatFighter, dur int32, label string) bool {
	if e == nil || holder == nil || attacker == nil || attacker.IsDead || dur <= 0 {
		return false
	}
	gate := resistGateSpec{StateID: buffStateElectric, Duration: dur, LegacyHostile: true}
	switch e.stateResistBlockLocked(holder, attacker, gate, label+":resist", uint16(attacker.Position)) {
	case resistBlockedFixed:
		e.t302QueueResistLocked(attacker)
		return false
	case resistBlockedEffectHit:
		e.t302QueueResistLocked(attacker)
		log.Printf("[Combat] t302 电击被抵抗 holder=%s target=%s pos=%d dur=%d",
			holder.Name, attacker.Name, attacker.Position, dur)
		return false
	}
	bs := BuffSpecFromConfig(buffStateElectric, dur)
	bs.SourceSide, bs.SourcePos = holder.Side, holder.Position
	bs.Label = label
	bs.WithSourceAtkSnapshot(holder.EffectiveAtk())
	return e.applyBuffLocked(attacker.Side, attacker.Position, bs)
}

// t302ExtendOwnElectricLocked 15008285：攻击者身上由**持有者自己**造成的电击延长 N 回合。
// 只改 owner 匹配的那一条（SourceSide/SourcePos 双比对，与 t35b 重置子句同口径）；
// 他人来源的电击、没有电击、电击已到期（Duration<=0）都不动，也不新施加。
func (e *CombatEngine) t302ExtendOwnElectricLocked(holder, attacker *CombatFighter, n int32) int32 {
	if e == nil || holder == nil || attacker == nil || n <= 0 {
		return 0
	}
	extended := int32(0)
	for _, b := range attacker.Buffs {
		if b == nil || !isElectricBuffState(b.StateID) || b.Duration <= 0 {
			continue
		}
		if b.SourceSide != holder.Side || b.SourcePos != holder.Position {
			continue // 不是自身造成的电击：不延长
		}
		b.Duration += n
		b.IsNew = true
		extended++
	}
	if extended > 0 {
		log.Printf("[Combat] t302 延长自身电击 holder=%s target=%s pos=%d extend=%d 条数=%d",
			holder.Name, attacker.Name, attacker.Position, n, extended)
	}
	return extended
}

// t302OnAttackedLocked 受击后入口（真实命中、双方存活、异阵营；由 t12OnHitTriggersLocked 尾部调用）。
// hits 为本次受击后的累计受击次数（由 t317CountHitLocked 统一自增，本函数不再自增）。
func (e *CombatEngine) t302OnAttackedLocked(victim, attacker *CombatFighter, hits int32) {
	if e == nil || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead {
		return
	}
	if victim.Side == attacker.Side {
		return
	}
	// 15008285：延长自身造成的电击（不新施加、不动他人来源）
	if sk := t302SkillOf(victim, t302SkillExtend); sk != nil {
		if spec, ok := t302ExtendSpecFor(sk.OverviewID, sk.SkillLevel); ok {
			e.t302ExtendOwnElectricLocked(victim, attacker, spec.Extend)
		}
	}
	// 15003182：100% 一发 + 原文概率额外一发
	if sk := t302SkillOf(victim, t302SkillProb); sk != nil {
		if spec, ok := t302ProbSpecFor(sk.OverviewID, sk.SkillLevel); ok {
			e.t302ApplyElectricLocked(victim, attacker, spec.Duration, "attacked:t302:15003182")
			if spec.ProbPct > 0 && e.rollActiveBuffProbabilityLocked(attacker, spec.ProbPct, "t302:15003182:extra", uint16(attacker.Position)) {
				for i := int32(0); i < spec.ExtraCount; i++ {
					e.t302ApplyElectricLocked(victim, attacker, spec.ExtraDur, "attacked:t302:15003182:extra")
				}
			}
		}
	}
	// 15900911：每第 N 次受击
	if sk := t302SkillOf(victim, t302SkillEvery); sk != nil {
		if spec, ok := t302EverySpecFor(sk.OverviewID, sk.SkillLevel); ok {
			if spec.Every > 0 && hits > 0 && hits%spec.Every == 0 {
				e.t302ApplyElectricLocked(victim, attacker, spec.Duration, "attacked:t302:15900911")
			}
		}
	}
}
