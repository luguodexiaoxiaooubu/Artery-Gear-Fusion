package combat

// t182 —— 94 残余具名事件里三族「已证未施工」条款的唯一实现点：
//   ① 15006102「处于〈怪力〉状态，攻击后使用「凯旋挥击」进行追击，对全体敌方目标造成 74.2% 攻击力的伤害」；
//   ② 15014402「使 1 号位的友军为 4 号位的友军分担 20/22/24/27/30/35% 伤害」（按持有者当前等级原文取值）；
//   ③ 15002184「受到暴击攻击时，减少自身技能冷却时间 1 回合」（无具名 ⇒ 自身全部技能）。
//
// 三条都只复用既有管道，不新增第二份扣血/第二份随机：
//   · 追击段走 t60 ADDITION 队列，由 t60 结算处唯一扣血（本次不写任何 HP）；
//   · 分担沿用 t103AllyShareDamageLocked → t85ApplyProtectorDamageLocked（分担者才是真正受伤方）；
//   · 减 CD 沿用 t50ReduceCooldownLocked（与组 11 具名减 CD 同一入口）。

import (
	"fmt"
	"log"
	"regexp"
)

// reT182KailinSweep 15006102 第 4 句：追击比例（「74.2% 攻击力」）。
var reT182KailinSweep = regexp.MustCompile(`处于〈怪力〉状态，攻击后使用「凯旋挥击」进行追击，对全体敌方目标造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力的伤害`)

// reT182SlotShare 15014402 第 1 句：位置限定的友军分担（1 号位替 4 号位）。
var reT182SlotShare = regexp.MustCompile(`使\s*1\s*号位的友军为\s*4\s*号位的友军分担\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*伤害`)

// reT182CritSelfCD 15002184：受暴击减**自身全部技能**冷却（无具名 ⇒ 不能按名字反解）。
var reT182CritSelfCD = regexp.MustCompile(`受到暴击攻击时，减少自身技能冷却时间\s*([0-9]+)\s*回合`)

const (
	t182SkillKailinSweep int32 = 15006102
	t182SkillSlotShare   int32 = 15014402
	t182SkillCritSelfCD  int32 = 15002184
)

// 状态门复用既有 t35HasState（不新造状态判据）。

// t182MonsterStateIDs 〈怪力〉载体：15006102 的 Desc2 状态，与 t35BEffStateSelf 同一取数口
// （bore 到 ActiveBuffSpecsForSkill ⇒ BuffstateData），不另外硬编码状态 id。
func t182MonsterStateIDs(ovID, level int32) []int32 {
	specs := ActiveBuffSpecsForSkill(ovID, level)
	out := make([]int32, 0, len(specs))
	for _, sp := range specs {
		if sp.StateID > 0 {
			out = append(out, sp.StateID)
		}
	}
	return out
}

// t182AliveFoes 与 actor 异阵营的存活单位（按 Position 升序，保证派发顺序稳定）。
func (e *CombatEngine) t182AliveFoes(actor *CombatFighter) []*CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	foeSide := SideEnemy
	if actor.Side == SideEnemy {
		foeSide = e.playerSide
	}
	pool := e.teamForSideLocked(foeSide)
	out := make([]*CombatFighter, 0, len(pool))
	for _, pos := range combatPositions() {
		f := pool[pos]
		if f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	return out
}

// t182KailinSweepLocked 15006102 第 4 句：〈怪力〉存续期「攻击后」用「凯旋挥击」对**全体敌方目标**追击。
//
// 原句逐字：「处于〈怪力〉状态，攻击后使用「凯旋挥击」进行追击，对全体敌方目标造成 74.2% 攻击力的伤害。」
// 工程约定（原文未写，必须与原文分开）：
//
//	· 每次**常规施放**最多追一次（t182SweepDepth 递归门）；额外行动段不触发（避免追加→追击→追加链）；
//	· 追击段为 Stageparam=4（ADDITION，与 t125/t50/t12 的既有追加段同一线上语义），
//	  预算值 = floor(EffectiveAtk × 74.2%)、下限 1（与既有 extra 段同口径），不在此处扣血；
//	· 「全体敌方目标」= 异阵营全部存活单位；已死亡目标不派假段。
func (e *CombatEngine) t182KailinSweepLocked(actor *CombatFighter, res *SkillExecutionResult) bool {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return false
	}
	if e.t182SweepDepth > 0 {
		return false
	}
	sk := t12SkillByOverview(actor, t182SkillKailinSweep)
	if sk == nil {
		return false
	}
	pct, ok := t35TextNum(sk.OverviewID, sk.SkillLevel, reT182KailinSweep)
	if !ok || pct <= 0 || pct > 1000 {
		log.Printf("[T182] 15006102 lv=%d 追击比例解析失败 ⇒ 不追击", sk.SkillLevel)
		return false
	}
	inState := false
	for _, sid := range t182MonsterStateIDs(sk.OverviewID, sk.SkillLevel) {
		if t35HasState(actor, sid) {
			inState = true
			break
		}
	}
	if !inState {
		return false // 未处于〈怪力〉：原句前提不成立
	}
	// 单段伤害走**唯一**单段公式（含减免/标记/剥离/守护/过载/暴击），与既有追加/追击段同源；
	// 本文件不再自己写「atk × 倍率」这一套（原动作的 M/O 基准项见
	// docs/analysis/complete_skill_repair_v2/residual_trigger_impl_v1/CROSSPOINT_T182_bodycoeff_196_197_198.md）。
	rate := pct / 100.0
	foes := e.t182AliveFoes(actor)
	if len(foes) == 0 {
		return false
	}
	e.t182SweepDepth++
	defer func() { e.t182SweepDepth-- }()
	batchKey := fmt.Sprintf("t182:sweep:%s:%d:%d", actorKey(actor), e.Round, len(e.t60Actions))
	for _, foe := range foes {
		e.queueSingleHitActionLocked(singleHitActionSpec{
			Stageparam:       4,
			Actor:            actor,
			Target:           foe,
			Skill:            sk,
			Rate:             rate,
			Kind:             oathAttackFollowup,
			BatchKey:         batchKey,
			NotifySpecialHit: true,
		})
	}
	return true
}

// t182SlotSharePct 15014402 第 1 句的分担百分比（按持有者**当前等级**原文取值：20/22/24/27/30/35）。
func t182SlotSharePct(f *CombatFighter) (float64, bool) {
	return t103PassivePct(f, t182SkillSlotShare, reT182SlotShare)
}

// t182SharePctFor 常驻友军分担的**按受击者取数**口：
// 先沿用 t103（15009302「为友军分担 N%」）/ t226（15100311 族「分担 20%」）的既有取数，
// 再补 15014402 的**位置限定**写法：持有者必须在 1 号位、且只替 4 号位友军分担。
//
// 原句：「使 1 号位的友军为 4 号位的友军分担 20% 伤害。」——两个位置都是**原文明写**的，
// 因此不能落成「任意友军按 N% 分担」（那会把 2/3 号位也拉进来，与原文不符）。
func t182SharePctFor(holder, victim *CombatFighter) (float64, bool) {
	if pct, ok := t103OrT226SharePct(holder); ok {
		return pct, true
	}
	// b26：15401602「为友军分担 12/13/14/16/18/20% 伤害」——常驻、对全体**除自身外**友军；
	// 原文没有位置限定（不同于下面 15014402 的「1 号位替 4 号位」），因此放在位置门之前；
	// 取数走 b26KyokoSharePct（精确 ovID + 当级原文），其后语义仍由 t103AllyShareDamageLocked 承担。
	if pct, ok := b26KyokoSharePct(holder); ok {
		return pct, true
	}
	if holder == nil || victim == nil || holder.Side != victim.Side || holder == victim {
		return 0, false
	}
	// 15012702（会计莉兹贝思 S2）：「为友军分担 12/14/14/16/16/18/18/20% 伤害」（L1-L8，无位置限定）。
	if pct, ok := t103PassivePct(holder, 15012702, reT103AllySharePct); ok {
		return pct, true
	}
	if holder.Position != 1 || victim.Position != 4 {
		return 0, false
	}
	return t182SlotSharePct(holder)
}

// t182SharePctWithEngineLocked 是带战局视角的友军分担取数口：
// 15014402 原文「使 1 号位的友军为 4 号位的友军分担 N% 伤害」的被动持有者（乌苏拉）
// 本人可以在任意位置（非仅 1 号位），只要同侧存在 1 号位友军与 4 号位友军且任一存活队友持有 15014402，
// 就由 1 号位友军为 4 号位分担（需 passive_15009302_t103.go:181 改调本函数）。
func (e *CombatEngine) t182SharePctWithEngineLocked(sharer, victim *CombatFighter) (float64, bool) {
	if pct, ok := t182SharePctFor(sharer, victim); ok {
		return pct, true
	}
	if e == nil || e.passivesDisabled || sharer == nil || victim == nil || sharer.Side != victim.Side || sharer == victim {
		return 0, false
	}
	if pct, ok := phase3bAllySharePct15009382(sharer, victim); ok {
		return pct, true
	}
	if pct, ok := phase3bS03AllySharePct(sharer); ok {
		return pct, true
	}
	if pct, ok := bossAuditSharePct(sharer, victim); ok {
		return pct, true
	}
	if sharer.Position != 1 || victim.Position != 4 {
		return 0, false
	}
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(victim.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		if pct, ok := t182SlotSharePct(ally); ok {
			return pct, true
		}
	}
	return 0, false
}

// t182OwnSkills 15002184「减少自身技能冷却时间 N 回合」的作用域 = 持有者自身全部技能
// （原文没有具名 ⇒ 不得复用组 11 的「按名字反解」路径）。
func t182OwnSkills(f *CombatFighter) []*CombatSkill {
	if f == nil {
		return nil
	}
	out := make([]*CombatSkill, 0, len(f.Skills))
	for _, sk := range f.Skills {
		if sk != nil && sk.SkillLevel > 0 && sk.OverviewID > 0 {
			out = append(out, sk)
		}
	}
	return out
}
