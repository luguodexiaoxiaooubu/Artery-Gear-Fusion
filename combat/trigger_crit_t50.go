package combat

// t50：F9「暴击时点」族**剩余**有证子句的真实事件消费。
//
// ============================================================================
// 一、为什么需要「事件载荷」而不是一个 bool
// ============================================================================
// t12（族 F 15006402）与 t35（15106601/15106697、115000004）用的是
// `castCritOccurred`：**本次施放是否发生过任意一次真实暴击**的布尔量
// （engine_skill.go:474 声明、:583 置位）。它只够表达「攻击触发暴击 → 我自己加点」，
// 表达不了本族剩余的四种语义：
//
//	(a) 受击侧：「自身**受到**暴击时」——需要知道被打的是谁（15007482 / 15900305）；
//	(b) 否定式：「受到攻击**未被**暴击时」——需要知道这一次命中到底暴没暴击
//	    （15006482 / 15006484）；
//	(c) 阈值：「对**至少两名目标**造成暴击时」——需要本次施放的**暴击目标数**
//	    （15005203/15005204，实现在 engine_skill.go 的 t39 文案追加回合门）；
//	(d) 目标：「暴击时对**目标**造成眩晕」——需要暴击发生的**那个**受击者
//	    （15106602/15106698）。
//
// 因此本文件定义两个**局部**载荷（都只在 executeSkillLocked 的本次施放内存活）：
//
//	t50CritHit  —— 单次命中事件：攻击者 / 受击者 / 技能 / 命中与否 / dmgType /
//	               是否偏斜 / 实际伤害。逐目标一次（不是逐段，也不是逐施放）。
//	t50CastCrit —— 本次施放汇总：命中目标数 / 暴击目标数（**按目标去重**）/
//	               未暴击目标数 / 暴击目标指针切片。
//
// 【纪律】绝不使用「全局最近一次暴击」这类跨单位状态：每个事件的攻击者与受击者
// 都由调用点显式传入，多目标战斗里 A 打出暴击不会污染 B 的判定（见测试
// TestFullSkillLifecycleT50NoCrossUnitPollution）。
//
// ============================================================================
// 二、本文件覆盖的子句与原文（真源：SkilloverviewData.lvNDesc，经 query_config）
// ============================================================================
//	组 1  15900301 / 15900322「晨星黯淡之时」lv1（maxLevel=1）
//	      「穿刺对手，对单体敌方目标造成高暴击伤害，发生暴击时继续使用本技能追击目标，
//	        每次追击降低自身暴击几率20%。」
//	组 2  15106602 / 15106698「双刃重突」lv1（maxLevel=1）
//	      「对单体敌方目标造成伤害，暴击时对目标造成眩晕状态，持续1回合。」（Desc2=50999602）
//	组 5  15006502「青金领域」lv1..3（maxLevel=3）
//	      「「青金领域」被动：青金骑士在场时使全体己方目标被暴击时受到的伤害减少10%…」
//	组 6  15006481「自由开火」lv1（maxLevel=1）
//	      「…此技能暴击时减少「白磷铝热剂燃烧弹」冷却时间1回合。」
//	组 7  15002302「欺诈射线」lv1..8（maxLevel=8）
//	      「…发生暴击时有50%的概率使用「光线裂解」。」（lv1-3=50、lv4-5=60、lv6-8=75）
//	组 8  15002382「欺诈射线」lv1
//	      「…发生暴击时追加使用「光线裂解」。」（无百分比 ⇒ 100%）
//	组 11 15007482「豪情」lv1
//	      「…受到暴击时，减少「崩山打」冷却时间1回合。」
//	组 12 15006482「生存本能（周回）」lv1
//	      「自身暴击抗性提升30%，受到攻击未被暴击时，赋予自身暴击率上升状态，持续1回合。
//	        自身攻击产生暴击时，推进自身行动条10%。」（Desc2=50999003）
//	组 13 15900305「轻盈」lv1
//	      「自身受到暴击时，推进全体己方目标行动条15%。」
//	组 14 15006484「异化」lv1
//	      「自身受到攻击未被暴击时，推进自身行动条10%。」
//
// 不重复实现（已由前置任务接线，本文件只做行为对齐核验，见 §11 报告）：
//	组 3  15106601/15106697 自身推条 20%      → trigger_crit_t35.go
//	组 4  15005203/15005204 ≥2 目标暴击追加回合 → engine_skill.go applyTextExtraTurnGrantLocked
//	组 9  15006402 攻击暴击推条 20%            → trigger_onhit_t12.go 族 F
//	组 10 115000004 己方暴击自身减 CD 1        → trigger_crit_t35.go
//
// ============================================================================
// 三、概率 / 次数 / 数值纪律
// ============================================================================
//   - 百分比、持续回合、冷却回合数一律**从该技能该等级的原文解析**（t12SkillTexts
//     的未掩码双通道），不写死、不跨等级借用；解析失败即**不改任何状态**并留日志
//     （fail-closed：宁可不触发，也不拿假值触发）。
//   - 「概率」与「次数」互不代偿：15002302 的 50/60/75% 是掷骰，15002382 的
//     「追加使用」没有百分比 ⇒ 100%，两者走不同正则，不共用默认值。
//   - 追击链（组 1）有**硬上限** t50ChaseMaxDepth，且每次追击都要重新掷暴击、
//     命中暴击才继续；每步暴击率降原文的 20 个百分点 ⇒ 自然收敛。绝不无上限递归。

import (
	"log"
	"regexp"
	"sort"
	"strings"

	"server/config"
)

// t50CritHit 单次命中事件（逐目标一次，不是逐段）。
type t50CritHit struct {
	Attacker  *CombatFighter
	Victim    *CombatFighter
	SkillOV   int32
	SkillLv   int32
	DmgType   int32
	Landed    bool
	Deflected bool
	Damage    int32

	// CounterSuppressed 仅针对本次命中；零值保留原先允许反击的行为。
	CounterSuppressed bool
}

// Crit 报告这次命中是否「真实暴击」（未命中 / 偏斜不算）。
func (h t50CritHit) Crit() bool {
	return h.Landed && h.DmgType == DmgTypeCrit
}

// t50CastCrit 本次施放的暴击汇总。critVictims 按目标去重，顺序 = 命中顺序。
type t50CastCrit struct {
	Actor       *CombatFighter
	Skill       *CombatSkill
	Hits        int
	CritHits    int
	CritTargets int
	NotCritHits int
	critVictims []*CombatFighter
}

// note 记录一个命中目标（同一目标只会 note 一次，调用方在段循环外层调用）。
func (c *t50CastCrit) note(victim *CombatFighter, dmgType int32, landed bool) {
	if c == nil || victim == nil {
		return
	}
	c.Hits++
	switch {
	case landed && dmgType == DmgTypeCrit:
		c.CritHits++
		c.CritTargets++
		c.critVictims = append(c.critVictims, victim)
	case landed:
		c.NotCritHits++
	}
}

// AnyCrit 报告本次施放是否对任意目标造成过暴击。
func (c *t50CastCrit) AnyCrit() bool { return c != nil && c.CritTargets > 0 }

// t50Roll 是本族**唯一**的概率掷骰入口（生产恒为 t52Roll，与全仓文案概率同源）。
//
// 为什么要独立一个 var：15002302 的原文概率是 50/50/50/60/60/75/75/75，既不是 0
// 也不是 100，端到端用例无法在不注入的情况下精确断言「掷骰失败 = 不追加」。
// 注入点沿用 t60Roll 的既有范式：生产路径逐位不变（默认值就是 t52Roll 本身）。
var t50Roll = t52Roll

// SetT50RollForTest 供测试注入确定性骰子（返回恢复函数，fn=nil 恢复默认）。
func SetT50RollForTest(fn func(int32) bool) func() {
	old := t50Roll
	if fn == nil {
		t50Roll = t52Roll
	} else {
		t50Roll = fn
	}
	return func() { t50Roll = old }
}

// ---------------------------------------------------------------------------
// 原文正则（逐 ID 独立，绝不共用默认值；解析失败 = fail-closed 不触发）
// ---------------------------------------------------------------------------

var (
	// 组 1「发生暴击时继续使用本技能追击目标，每次追击降低自身暴击几率N%」
	reT50ChasePenalty = regexp.MustCompile("发生暴击时继续使用本技能追击目标.{0,4}?每次追击降低自身暴击几率\\s*(\\d+)\\s*%")
	// 组 2「暴击时对目标造成眩晕状态，持续N回合」——持续回合单独解析
	reT50StunDuration = regexp.MustCompile("暴击时对目标造成眩晕状态.{0,4}?持续\\s*(\\d+)\\s*回合")
	// 组 5「被暴击时受到的伤害减少N%」
	reT50CritReceivedReduce = regexp.MustCompile("被暴击时受到的伤害减少\\s*(\\d+(?:\\.\\d+)?)%")
	// 组 6「此技能暴击时减少「X」冷却时间N回合」
	reT50CritCooldown = regexp.MustCompile("此技能暴击时减少「(.+?)」冷却时间\\s*(\\d+)\\s*回合")
	// 组 7「发生暴击时有N%的概率使用「X」」
	reT50CritCastProb = regexp.MustCompile("发生暴击时有\\s*(\\d+)%\\s*的概率使用「(.+?)」")
	// 组 8「发生暴击时追加使用「X」」（无百分比 ⇒ 100%）
	reT50CritCastAlways = regexp.MustCompile("发生暴击时追加使用「(.+?)」")
	// 组 11「受到暴击时，减少「X」冷却时间N回合」
	reT50CritReceivedCooldown = regexp.MustCompile("受到暴击时，减少「(.+?)」冷却时间\\s*(\\d+)\\s*回合")
	// 组 12「受到攻击未被暴击时，赋予自身X状态，持续N回合」
	reT50UncritBuff = regexp.MustCompile("受到攻击未被暴击时，赋予自身(.+?)状态.{0,4}?持续\\s*(\\d+)\\s*回合")
	// 组 12 第三句「自身攻击产生暴击时，推进自身行动条N%」
	reT50OwnCritProceed = regexp.MustCompile("自身攻击产生暴击时，推进自身行动条\\s*(\\d+)%")
	// 组 13「自身受到暴击时，推进全体己方目标行动条N%」
	reT50CritReceivedAllyProceed = regexp.MustCompile("自身受到暴击时，推进全体己方目标行动条\\s*(\\d+)%")
	// 组 14「自身受到攻击未被暴击时，推进自身行动条N%」
	reT50UncritSelfProceed = regexp.MustCompile("自身受到攻击未被暴击时，推进自身行动条\\s*(\\d+)%")
)

// ---------------------------------------------------------------------------
// 名单（逐组一个集合；每个 ID 都在 §文档 里对应一句原文，禁止把不同组的判定混用）
// ---------------------------------------------------------------------------

// 组 1：暴击 → 继续使用本技能追击（每次追击 -N% 自身暴击率）。
var t50ChaseSkills = map[int32]bool{15900301: true, 15900322: true}

// 组 2：暴击 → 对暴击目标造成眩晕（秒数取原文）。
var t50CritStunSkills = map[int32]bool{15106602: true, 15106698: true}

// 组 5：被暴击时受到的伤害减少 N%（持有者在场即对全体己方生效）。
const t50CritReduceReceivedSkill int32 = 15006502

// 组 6：本技能暴击 → 减少「X」冷却 N 回合（X 按名在**持有者自己的技能表**里定位）。
const t50CritCooldownSkill int32 = 15006481

// 组 7 / 组 8：暴击 → 使用「X」（概率随等级，组 8 无百分比）。
var t50CritCastNamedSkills = map[int32]bool{15002302: true, 15002382: true}

// 组 11：受到暴击 → 减少「X」冷却 N 回合。
const t50CritReceivedCooldownSkill int32 = 15007482

// 组 12：受到攻击未被暴击 → 自身获得暴击率上升；自身攻击暴击 → 自身推条。
const t50CritResistOnUncritSkill int32 = 15006482

// 组 13：自身受到暴击 → 全体己方推进。
const t50CritReceivedAllyProceedSkill int32 = 15900305

// 组 14：受到攻击未被暴击 → 自身推进。
const t50UncritSelfProceedSkill int32 = 15006484

// 眩晕的展示载体（ItemshowData 50999602「眩晕 / 无法行动」）。落子行由
// BuffstateData.buffItemShow 反查，不硬编码 stateID。
const t50StunItemShow int32 = 50999602

// 暴击率上升的展示载体（ItemshowData 50999003「暴击率上升50%」，组 12 的 Desc2）。
const t50CritUpItemShow int32 = 50999003

// t50ChaseMaxDepth 追击链硬上限。原文没有给次数上限，但每一步都要重新掷暴击且
// 暴击率按原文每步 -20 个百分点 ⇒ 最迟第 6 步必然 <=0 收敛；这里的上限只是
// 「绝不无上限递归」的保险丝，正常数据下永远摸不到。
const t50ChaseMaxDepth = 8

// ---------------------------------------------------------------------------
// 通用小工具
// ---------------------------------------------------------------------------

// t50OwnSkillsByNameLocked 在**持有者自己的技能表**里按配表 skillName 精确匹配。
//
// 为什么不按 id：原文只给技能名（「光线裂解」「崩山打」「白磷铝热剂燃烧弹」），
// 而同一个名字在世界观里有多个版本行（15002301/15002381、15007403/15007483、
// 15006403/15006404/15006483）。按名在**本人技能表**里取，天然只命中他真正
// 装配的那个变体，既不需要猜 id，也不会改到别的角色的同名技能。
func t50OwnSkillsByNameLocked(f *CombatFighter, name string) []*CombatSkill {
	if f == nil || name == "" {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	want := config.NormalizeSkillName(name)
	if want == "" {
		return nil
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i] < slots[j] })
	out := make([]*CombatSkill, 0, 2)
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		ov, ok := mgr.GetSkillOverview(sk.OverviewID)
		if !ok || ov == nil {
			continue
		}
		if config.NormalizeSkillName(ov.SkillName) == want {
			out = append(out, sk)
		}
	}
	return out
}

// t50ReduceCooldownLocked 把**指定技能**的当前冷却减 n 回合（下限 0）。
//
// 与 t12ReduceAllCooldownsLocked 的区别只在「目标集合」：本族原文点名的是一
// 个具名技能，不是全部技能，因此不能复用「全体 -1」。只改 CurrentCD，
// 不碰 Cooldown/InitCD（配表常量）。
func t50ReduceCooldownLocked(f *CombatFighter, skills []*CombatSkill, n int32) int {
	if f == nil || n <= 0 {
		return 0
	}
	changed := 0
	for _, sk := range skills {
		if sk == nil || sk.IsPassive || sk.CurrentCD <= 0 {
			continue
		}
		next := sk.CurrentCD - n
		if next < 0 {
			next = 0
		}
		if next != sk.CurrentCD {
			sk.CurrentCD = next
			changed++
		}
	}
	return changed
}

// t50RepresentativeStateLocked 按 Itemshow 反查一个有数值语义的代表状态行。
//
// 取舍口径与 config.BuffStateIDsForItemShow 的注释一致：**有数值 Mods 优先、id 最小**。
// 眩晕（5102）族没有属性 Mods，因此取 id 最小行（50000201，与 t46/t248/t278 的
// 冻结锚同值）；暴击率上升族取 50000009（t7 的 c7 锚：crit +5000 万分比）。
func t50RepresentativeStateLocked(itemShow int32) int32 {
	mgr := config.GetConfigManager()
	if mgr == nil || itemShow <= 0 {
		return 0
	}
	ids := cachedBuffStateIDsForItemShow(mgr, itemShow)
	if len(ids) == 0 {
		return 0
	}
	best := int32(0)
	for _, id := range ids {
		if len(mgr.BuffModifiersForState(id)) > 0 {
			return id
		}
	}
	best = ids[0]
	return best
}

// t50ApplyTimedStateLocked 在触发时点给目标挂一个带时长的状态（走生产挂载路径，
// 因此免疫/不可强化/状态抵抗门全部照旧生效）。
func (e *CombatEngine) t50ApplyTimedStateLocked(src, target *CombatFighter, itemShow, dur int32, label string) bool {
	if e == nil || target == nil || target.IsDead || dur <= 0 {
		return false
	}
	stateID := t50RepresentativeStateLocked(itemShow)
	if stateID <= 0 {
		return false
	}
	return e.applyStateWithResistGateLocked(src, target, stateID, 100, dur, stateApplyOptions{
		ItemShowID:       itemShow,
		Cause:            label + ":resist",
		Ordinal:          uint16(target.Position),
		Label:            label,
		LegacyHostile:    false, // 仅 bsType=2/4/控制状态（含 bsType=0 控制）走抵抗门
		QueueResistFloat: true,
	})
}

// t50ParsePct 从某 ID 某等级的原文取一个百分比/整数（fail-closed）。
func t50ParsePct(ovID, level int32, re *regexp.Regexp) (int32, bool) {
	m, ok := t12Match(ovID, level, re)
	if !ok {
		return 0, false
	}
	v := parseT12Int(m[1], 0)
	if v <= 0 {
		return 0, false
	}
	return v, true
}

// ---------------------------------------------------------------------------
// 受击侧派发（逐命中事件）
// ---------------------------------------------------------------------------

// t50OnHitCritLocked 单次命中后派发受击侧「暴击 / 未暴击」族。调用方持 e.mu。
//
// 语义边界（全部来自原文逐字）：
//   - 「受到攻击」= 真实命中（Landed）；被闪避/被偏斜不算受到攻击；
//   - 「受到暴击」= 该次命中 dmgType==3（重击 4 不是暴击）；
//   - 「未被暴击」= 真实命中且 dmgType!=3（含重击）。
//
// 每个目标一次（段循环外调用点传入的是「该目标的本次命中」），
// 因此多段技能不会把同一个受击事件重复派发多次。
func (e *CombatEngine) t50OnHitCritLocked(h t50CritHit) {
	if e == nil || e.passivesDisabled {
		return
	}
	victim, attacker := h.Victim, h.Attacker
	if victim == nil || attacker == nil || victim.IsDead {
		return
	}
	// 只对「敌方打我方/我方打敌方」成立：同阵营命中不产生受击暴击事件。
	if victim.Side == attacker.Side {
		return
	}
	if !h.Landed {
		return
	}
	if h.Crit() {
		e.t50HitCritLocked(h)
		return
	}
	e.t50HitUncritLocked(h)
}

// t50HitCritLocked 受到暴击：组 13（全体己方推条）、组 11（减少具名技能冷却）。
func (e *CombatEngine) t50HitCritLocked(h t50CritHit) {
	victim := h.Victim

	// 组 13 15900305「自身受到暴击时，推进全体己方目标行动条15%。」
	if sk := t12SkillByOverview(victim, t50CritReceivedAllyProceedSkill); sk != nil {
		if pct, ok := t50ParsePct(sk.OverviewID, sk.SkillLevel, reT50CritReceivedAllyProceed); ok {
			team := e.teamForSideLocked(victim.Side)
			for _, pos := range combatPositions() {
				if ally := team[pos]; ally != nil && !ally.IsDead {
					e.addProceedingLocked(ally, float32(pct)/100.0)
				}
			}
		} else {
			log.Printf("[T50] 15900305 lv=%d 推进比例解析失败 ⇒ 不推进", sk.SkillLevel)
		}
	}

	// t114 受暴击扩展批（G6b 具名反击 / G7 主动减 CD，见 lifecycle_text_t114_hitc.go）。
	e.t114OnCrittedWithPolicyLocked(victim, h.Attacker, !h.CounterSuppressed)

	// t182：15002184「受到暴击攻击时，减少自身技能冷却时间 1 回合」——原文**没有具名技能**，
	// 作用域是持有者自身全部技能，因此不能走下面组 11 的「按技能名反解」路径（否则会因找不到
	// 名字而 fail-closed 或误减同族名技能）。放在组 11 之前，避免组 11 的 return 吞掉本句。
	if sk := t12SkillByOverview(victim, t182SkillCritSelfCD); sk != nil {
		if m, ok := t12Match(t182SkillCritSelfCD, sk.SkillLevel, reT182CritSelfCD); ok {
			if n := parseT12Int(m[1], 0); n > 0 {
				if cnt := t50ReduceCooldownLocked(victim, t182OwnSkills(victim), n); cnt > 0 {
					log.Printf("[T182] 15002184 受暴击减自身技能 CD %d 回合（%d 个技能）", n, cnt)
				}
			}
		} else {
			log.Printf("[T182] 15002184 lv=%d 原文解析失败 ⇒ 不触发", sk.SkillLevel)
		}
	}

	// 组 11 15007482「受到暴击时，减少「崩山打」冷却时间1回合。」
	if sk := t12SkillByOverview(victim, t50CritReceivedCooldownSkill); sk != nil {
		m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT50CritReceivedCooldown)
		if !ok {
			log.Printf("[T50] 15007482 lv=%d 具名减 CD 原文解析失败 ⇒ 不触发", sk.SkillLevel)
			return
		}
		name := strings.TrimSpace(m[1])
		n := parseT12Int(m[2], 0)
		targets := t50OwnSkillsByNameLocked(victim, name)
		if len(targets) == 0 {
			log.Printf("[T50] 15007482 持有者技能表内没有「%s」（本人未装配该变体）⇒ 不触发", name)
			return
		}
		t50ReduceCooldownLocked(victim, targets, n)
	}
}

// t50HitUncritLocked 受到攻击未被暴击：组 12（自身暴击率上升）、组 14（自身推条）。
func (e *CombatEngine) t50HitUncritLocked(h t50CritHit) {
	victim := h.Victim

	// 组 12 15006482「受到攻击未被暴击时，赋予自身暴击率上升状态，持续1回合。」
	if sk := t12SkillByOverview(victim, t50CritResistOnUncritSkill); sk != nil {
		m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT50UncritBuff)
		if !ok {
			log.Printf("[T50] 15006482 lv=%d 未暴击赋状态原文解析失败 ⇒ 不触发", sk.SkillLevel)
		} else if dur := parseT12Int(m[2], 0); dur > 0 {
			// 状态载体取该技能 Desc2 声明的 Itemshow 50999003（「暴击率上升50%」）。
			e.t50ApplyTimedStateLocked(victim, victim, t50CritUpItemShow, dur,
				"t50:uncrit-critup:"+itoa32(sk.OverviewID))
		}
	}

	// 组 14 15006484「自身受到攻击未被暴击时，推进自身行动条10%。」
	if sk := t12SkillByOverview(victim, t50UncritSelfProceedSkill); sk != nil {
		if pct, ok := t50ParsePct(sk.OverviewID, sk.SkillLevel, reT50UncritSelfProceed); ok {
			e.addProceedingLocked(victim, float32(pct)/100.0)
		} else {
			log.Printf("[T50] 15006484 lv=%d 推进比例解析失败 ⇒ 不推进", sk.SkillLevel)
		}
	}
}

// ---------------------------------------------------------------------------
// 施放侧派发（本次施放汇总）
// ---------------------------------------------------------------------------

// t50OnCastCritLocked 本次施放**真实发生过暴击**时派发施放侧族。调用方持 e.mu。
//
// 只在常规行动（!isExtraAction）分支调用：与 t12 族 F / t35 / t213 同一判定域，
// 追加行动（反击/协战/追击）不重复触发本族，避免链式放大。
func (e *CombatEngine) t50OnCastCritLocked(sum *t50CastCrit, res *SkillExecutionResult) {
	if e == nil || sum == nil || sum.Actor == nil || sum.Skill == nil || e.passivesDisabled {
		return
	}
	if sum.Actor.IsDead || !sum.AnyCrit() {
		return
	}
	e.t50CastCritStunLocked(sum)
	e.t50CastChaseLocked(sum)
	e.t50CastCritCooldownLocked(sum)
	e.t50CastCritNamedLocked(sum)
	e.t50CastSelfProceedLocked(sum)
	// t114 G33：15016104 自身暴击 → 减少自身所有技能 1 回合冷却。
	e.t114OnCastCritLocked(sum)
}

// t50CastCritSpeedDownLocked 处理 HERO-P1-04b（15021504 SP 蕾拉觉醒 S1）：
// 「暴击时造成速度下降状态，持续1回合」——仅对本次真实暴击的目标施加（走正常抵抗门），
// 作为 S1 主动技能本体词条，反击/追击暴击与被动封禁下同样生效。
func (e *CombatEngine) t50CastCritSpeedDownLocked(sum *t50CastCrit) {
	if e == nil || sum == nil || sum.Actor == nil || sum.Actor.IsDead || sum.Skill == nil {
		return
	}
	if sum.Skill.OverviewID != 15021504 || len(sum.critVictims) == 0 {
		return
	}
	for _, v := range sum.critVictims {
		if v == nil || v.IsDead {
			continue
		}
		e.applyStateWithResistGateLocked(sum.Actor, v, 50000049, 100, 1, stateApplyOptions{
			ItemShowID:       50999209,
			Cause:            "t50:crit-spddown:15021504:resist",
			Ordinal:          uint16(v.Position),
			Label:            "t50:crit-spddown:15021504",
			QueueResistFloat: true,
		})
	}
}

// 组 2 15106602/15106698「暴击时对目标造成眩晕状态，持续N回合」。
func (e *CombatEngine) t50CastCritStunLocked(sum *t50CastCrit) {
	sk := sum.Skill
	if !t50CritStunSkills[sk.OverviewID] {
		return
	}
	dur, ok := t50ParsePct(sk.OverviewID, sk.SkillLevel, reT50StunDuration)
	if !ok {
		log.Printf("[T50] %d lv=%d 眩晕持续回合解析失败 ⇒ 不挂眩晕", sk.OverviewID, sk.SkillLevel)
		return
	}
	for _, v := range sum.critVictims {
		e.t50ApplyTimedStateLocked(sum.Actor, v, t50StunItemShow, dur,
			"t50:crit-stun:"+itoa32(sk.OverviewID))
	}
}

// 组 1 15900301/15900322「发生暴击时继续使用本技能追击目标，每次追击降低自身暴击几率N%」。
//
// 实现要点：
//   - 每次追击都是一次**新的攻击**，因此要重新掷暴击（用 t39CritRoll，与主伤害同源、
//     可被测试注入）；只有这一次追击真的暴击，才继续下一击 —— 这就是原文
//     「发生暴击时继续使用本技能」的链式语义；
//   - 每追击一次，后续掷骰的暴击率按原文降 N 个百分点；
//   - 追击以 ADDITION(stageparam=4) 行动段下发（本仓唯一「追加一次攻击」的段类型），
//     带本次技能的 skillsum/branch/ov，客户端才取得到表；
//   - 硬上限 t50ChaseMaxDepth，绝不无上限递归。
func (e *CombatEngine) t50CastChaseLocked(sum *t50CastCrit) {
	sk := sum.Skill
	if !t50ChaseSkills[sk.OverviewID] || len(sum.critVictims) == 0 {
		return
	}
	stepPct, ok := t50ParsePct(sk.OverviewID, sk.SkillLevel, reT50ChasePenalty)
	if !ok {
		log.Printf("[T50] %d lv=%d 追击降暴击比例解析失败 ⇒ 不追击", sk.OverviewID, sk.SkillLevel)
		return
	}
	rate := SkillDamageMultiplier(sk)
	if rate <= 0 {
		rate = 1.0
	}
	target := sum.critVictims[0]
	penalty := int32(0)
	step := stepPct * 100 // % → 万分比
	for depth := 0; depth < t50ChaseMaxDepth; depth++ {
		if target == nil || target.IsDead || sum.Actor.IsDead {
			return
		}
		eCrit := sum.Actor.EffectiveCrit() - target.EffectiveCritRes() - penalty
		if eCrit <= 0 || !legacyCritRoll(e, target, eCrit) {
			return
		}
		e.queueSingleHitActionLocked(singleHitActionSpec{
			Stageparam:    4,
			Actor:         sum.Actor,
			Target:        target,
			Skill:         sk,
			Rate:          rate,
			Kind:          oathAttackFollowup,
			HasForcedCrit: true,
			ForcedCrit:    true,
		})
		penalty += step
	}
}

// 组 6 15006481「此技能暴击时减少「X」冷却时间N回合」。
func (e *CombatEngine) t50CastCritCooldownLocked(sum *t50CastCrit) {
	sk := sum.Skill
	if sk.OverviewID != t50CritCooldownSkill {
		return
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT50CritCooldown)
	if !ok {
		log.Printf("[T50] 15006481 lv=%d 具名减 CD 原文解析失败 ⇒ 不触发", sk.SkillLevel)
		return
	}
	name := strings.TrimSpace(m[1])
	n := parseT12Int(m[2], 0)
	targets := t50OwnSkillsByNameLocked(sum.Actor, name)
	if len(targets) == 0 {
		log.Printf("[T50] 15006481 持有者技能表内没有「%s」⇒ 不触发", name)
		return
	}
	t50ReduceCooldownLocked(sum.Actor, targets, n)
}

// 组 7 / 组 8 15002302（有概率）/ 15002382（追加使用，无百分比 ⇒ 100%）：
// 暴击后「使用「光线裂解」」= 追加一次该技能的 ADDITION 行动段。
func (e *CombatEngine) t50CastCritNamedLocked(sum *t50CastCrit) {
	sk := sum.Skill
	if !t50CritCastNamedSkills[sk.OverviewID] || len(sum.critVictims) == 0 {
		return
	}
	prob := int32(100)
	name := ""
	if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT50CritCastProb); ok {
		prob = parseT12Int(m[1], 0)
		name = strings.TrimSpace(m[2])
	} else if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT50CritCastAlways); ok {
		name = strings.TrimSpace(m[1])
	}
	if name == "" || prob <= 0 {
		log.Printf("[T50] %d lv=%d 追加技能原文解析失败 ⇒ 不追加", sk.OverviewID, sk.SkillLevel)
		return
	}
	// 「有 N% 的概率」才掷骰；「追加使用」没有百分比 ⇒ 100%，不掷骰（概率与
	// 「次数」互不代偿：掷骰失败就是没这次追加，而不是降级成别的次数）。
	if prob < 100 && !e.rollT50PercentLocked(sum.Actor, prob, "t50:critcast:"+itoa32(sk.OverviewID), 0) {
		return
	}
	cast := t50OwnSkillsByNameLocked(sum.Actor, name)
	if len(cast) == 0 {
		log.Printf("[T50] %d 持有者技能表内没有「%s」⇒ 不追加", sk.OverviewID, name)
		return
	}
	piece := cast[0]
	target := sum.critVictims[0]
	if target == nil || target.IsDead {
		return
	}
	rate := SkillDamageMultiplier(piece)
	if rate <= 0 {
		rate = 1.0
	}
	e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam: 4,
		Actor:      sum.Actor,
		Target:     target,
		Skill:      piece,
		Rate:       rate,
		Kind:       oathAttackFollowup,
	})
}

// 组 12 第三句 15006482「自身攻击产生暴击时，推进自身行动条10%。」
func (e *CombatEngine) t50CastSelfProceedLocked(sum *t50CastCrit) {
	sk := sum.Skill
	if sk.OverviewID != t50CritResistOnUncritSkill {
		return
	}
	if e.skillFWLive != nil && e.skillFWLive.currentResult != nil &&
		e.skillFWLive.SkillAllHasActorEventRuleLocked(sum.Actor, "after-cast", SkillFWOpGauge) {
		return
	}
	pct, ok := t50ParsePct(sk.OverviewID, sk.SkillLevel, reT50OwnCritProceed)
	if !ok {
		log.Printf("[T50] 15006482 lv=%d 自身暴击推条比例解析失败 ⇒ 不推进", sk.SkillLevel)
		return
	}
	e.addProceedingLocked(sum.Actor, float32(pct)/100.0)
}

// t50CritReceivedDamageMultiplierLocked 组 5 15006502：
// 「青金骑士在场时使全体己方目标被暴击时受到的伤害减少N%」。
//
// 生效判据全部来自原文：① 持有者存活（「在场」）；② 与受击者同阵营（「全体己方」）；
// ③ 本次伤害是暴击（「被暴击时」）。N 取原文，不写死 10。
// 返回本次伤害的乘区（未命中条件时 1.0）。
func (e *CombatEngine) t50CritReceivedDamageMultiplierLocked(victim *CombatFighter) float64 {
	if e == nil || e.passivesDisabled || victim == nil {
		return 1.0
	}
	team := e.teamForSideLocked(victim.Side)
	for _, pos := range combatPositions() {
		holder := team[pos]
		if holder == nil || holder.IsDead {
			continue
		}
		sk := t12SkillByOverview(holder, t50CritReduceReceivedSkill)
		if sk == nil {
			continue
		}
		pct, ok := t50ParsePct(sk.OverviewID, sk.SkillLevel, reT50CritReceivedReduce)
		if !ok {
			log.Printf("[T50] 15006502 lv=%d 减伤比例解析失败 ⇒ 不减免", sk.SkillLevel)
			continue
		}
		mul := 1.0 - float64(pct)/100.0
		if mul < 0 {
			mul = 0
		}
		// t114 G6：自身受暴击减伤叠加组 5（取最大口径，见 t114SelfCritDRMul）。
		return t114SelfCritDRMul(victim, mul)
	}
	// t114 G6：无组 5 持有者在场时，自身受暴击减伤独立生效（同上取最大口径）。
	return t114SelfCritDRMul(victim, 1.0)
}

// t114SelfCritDRMul 自身持有 15014302/15015511 时的受暴击减伤乘区（逐级解析，取最大）。
func t114SelfCritDRMul(victim *CombatFighter, base float64) float64 {
	mul := base
	for _, ov := range []int32{15014302, 15015511} {
		if sk := t12SkillByOverview(victim, ov); sk != nil {
			if p, ok := t114MatchInt(ov, sk.SkillLevel, reT114CritDR); ok && p > 0 && p <= 100 {
				m2 := 1.0 - float64(p)/100.0
				if m2 < mul {
					mul = m2
				}
			}
		}
	}
	return b25KnutCritDRMul(victim, mul)
}

// skOverviewForT50 / skLevelForT50 是事件载荷里的空安全取值（sk 可能为 nil）：
// 段内 buff 技能在没有配表技能时会走 ChooseSkillFor 兜底，载荷构造点不假定非空。
func skOverviewForT50(sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	return sk.OverviewID
}

func skLevelForT50(sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	return sk.SkillLevel
}

// t50CritOnlySpecGate 把「只在暴击时施加」的状态从通用 lvNDesc2 落子里摘掉。
//
// 15106602 / 15106698「双刃重突」的 Desc2 声明会施加 50999602（眩晕），而 lvNDesc
// 写的是「**暴击时**对目标造成眩晕状态，持续1回合」。通用落子（ActiveBuffSpecsForSkill
// → parseActiveProbabilities）看不出该条件：这条原文没有任何百分比 ⇒ 概率解析得 100，
// 结果变成「每次施放必然眩晕」，与原文矛盾。这里把该 spec 的概率置 0（通用路径
// 直接跳过），由 t50CastCritStunLocked 在真实暴击时按 100% 施加。
// 只对这两个 ID + 眩晕载体生效；其它技能的眩晕落子（如 15500009）完全不受影响。
func t50CritOnlySpecGate(overviewID int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 {
		return specs
	}
	// HERO-P1-04b: 15021504（SP 蕾拉觉醒 S1）「暴击时造成速度下降状态，持续1回合」
	// 仅在真实暴击时由 t50CastCritSpeedDownLocked 施加，通用 Desc2 落子置 0。
	if overviewID == 15021504 {
		for i := range specs {
			if specs[i].ItemShowID == 50999209 {
				specs[i].Probability = 0
			}
		}
		return specs
	}
	if !t50CritStunSkills[overviewID] {
		return specs
	}
	for i := range specs {
		if specs[i].ItemShowID != t50StunItemShow {
			continue
		}
		specs[i].Probability = 0
	}
	return specs
}
