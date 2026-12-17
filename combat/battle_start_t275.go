package combat

import (
	"log"
	"regexp"
	"sort"
	"strconv"

	"server/config"
)

// t275：L-BATTLE 剩余明确子句的**通用**生产消费者（战斗开始能量 / 攻击力护盾 / 初始叠层）。
//
// 与 t216 的分工（不重复 68 句）：
//   - t216 已落地 B1 关卡基础能量、B2 每场额外能量、B3 战斗开始推条、B4 战斗开始减 CD；
//     本文件**不改**它们，只在同一总线末尾追加本文件的三条新规则；
//   - 本文件新增：
//     B5「战斗开始时，赋予自身 N% 攻击力的<防护罩状态>，持续 M 回合」
//     B6「战斗开始时叠加 N 次」/「战斗开始时额外叠加 N 次「气运之刃」的被动能力」
//
// 全部按该技能**该等级原文**解析（t12Match exact-level），配不到就 log 一次不落地。

// t275Flt 解析原文里的百分比数值（失败给 0，由调用方判 <=0 即不落地）。
func t275Flt(s string) float64 {
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0
	}
	return v
}

// ---- B5：战斗开始攻击力护盾 ----

var (
	// 原文（15001504 lv1 逐字）：「战斗开始时，赋予自身<color=#E8700E> 60% </color>攻击力的
	// <防护罩状态>，持续<color=#207cef> 2 </color>回合。」
	// 注意：生产取文通道 config.StripDescTags 会把 <防护罩状态> 这类**内容标记**一并剥掉
	// （reDescTag = <[^>]*>），所以这里只锚「战斗开始时，赋予自身 N% 攻击力的…，持续 M 回合」，
	// 护盾语义由 Desc2 载体 50999701（ItemshowData 防护罩族）二次确认，不靠被剥掉的词。
	reT275BSShieldPct = regexp.MustCompile("战斗开始时[，,]赋予自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力的[^。]{0,24}?持续\\s*(\\d+)\\s*回合")
)

// t275BSShieldItem 护盾族 Desc2 键（ItemshowData 50999701「吸收伤害」）。
const t275BSShieldItem int32 = 50999701

// t275BSShieldLocked B5：战斗开始时给自己上「攻击力 N%」的护盾。
//
// 数量口径：原文显式「N% 攻击力」⇒ 盾量 = EffectiveAtk × N/100（不查任何系数表）。
// 施加一律走 ShieldBuffSpec + applyBuffLocked：noteShieldGainLocked 落 Shield、
// clipShieldBuffsLocked 受击压顶、BuffSeq 下发与到期重算全部沿用既有管线。
// 状态取该技能该等级 Desc2 里的护盾 spec（f8sSpecByItem），取不到才回落 buffStateShield。
func (e *CombatEngine) t275BSShieldLocked(f *CombatFighter, sk *CombatSkill) bool {
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT275BSShieldPct)
	if !ok || len(m) < 3 {
		return false
	}
	pct := t275Flt(m[1])
	dur := parseT12Int(m[2], 0)
	if pct <= 0 || pct > 1000 || dur <= 0 {
		return false
	}
	state := buffStateShield
	if sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, t275BSShieldItem); ok && sp.StateID != 0 {
		state = sp.StateID
	}
	amount := int32(float64(f.EffectiveAtk()) * pct / 100.0)
	if amount <= 0 {
		return false
	}
	e.applyBuffLocked(f.Side, f.Position,
		ShieldBuffSpec(state, dur, amount, "t275:bshield:"+itoa32(sk.OverviewID)))
	return true
}

// ---- B6：战斗开始初始叠层（气运之刃）----

var (
	reT275BSStacks      = regexp.MustCompile("战斗开始时叠加\\s*(\\d+)\\s*次")
	reT275BSStacksExtra = regexp.MustCompile("战斗开始时额外叠加\\s*(\\d+)\\s*次")
)

// t275BSStacksLocked B6：把「战斗开始时（额外）叠加 N 次」按原文计数单位加到**既有**
// 气运之刃层数计数器上（CombatFighter.T11302Stacks，t103/15011302 生产线的同一字段）。
// 不新建计数器、不按 buff 个数近似：一条「任意角色行动后 +1 层」的生产者
// （t11302OnAnyActionEnd）与清零时点（t11302ClearAfterOwnAttackSkill）都在同一条线上。
func (e *CombatEngine) t275BSStacksLocked(f *CombatFighter, sk *CombatSkill) bool {
	n := int32(0)
	if v, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT275BSStacks); ok {
		n = v
	} else if v, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT275BSStacksExtra); ok {
		n = v
	}
	if n <= 0 {
		return false
	}
	// 层数是否对该持有者有效，取决于它是否真的持有可叠层的被动（15011302/15011304/15011314）。
	if _, ok := t11302AtkPctPerStack(f); !ok {
		return false
	}
	f.T11302Stacks += n
	return true
}

// t275BattleStartActorLocked 每名单位战斗开始时的 B5/B6 增量（由 t216BattleStartActorLocked 末尾调用）。
func (e *CombatEngine) t275BattleStartActorLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead {
		return
	}
	for _, slot := range t114SortedSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		// B5：只对**命中该条原文**的技能取 stamp（不是本条就不占用幂等键）。
		if _, hit := t12Match(sk.OverviewID, sk.SkillLevel, reT275BSShieldPct); hit {
			if e.t216BattleStartStampOnce(f, sk.OverviewID, 'b') {
				e.t275BSShieldLocked(f, sk)
			}
		}
		// B6：初始叠层，整场一次；同样只在命中原文时占键。
		if _, hit := t12Match(sk.OverviewID, sk.SkillLevel, reT275BSStacks); hit {
			if e.t216BattleStartStampOnce(f, sk.OverviewID+tb275StackStampSalt, 'b') {
				e.t275BSStacksLocked(f, sk)
			}
		} else if _, hit := t12Match(sk.OverviewID, sk.SkillLevel, reT275BSStacksExtra); hit {
			if e.t216BattleStartStampOnce(f, sk.OverviewID+tb275StackStampSalt, 'b') {
				e.t275BSStacksLocked(f, sk)
			}
		}
	}
}

// tb275StackStampSalt 让「同一技能的护盾」与「同一技能的初始叠层」各自独立节流，
// 又不与 t216 既有 B1-B4 的键冲突。
const tb275StackStampSalt int32 = 900000000

// ---- 气运之刃叠层生产链（移植 t103/15011302：同字段、同参数、同清零时点）----

// t275LogOnce 每 key 只打一条日志（避免逐单位刷屏）。
var t275Logged = map[string]bool{}

func t275LogOnce(key, format string, args ...interface{}) {
	if t275Logged[key] {
		return
	}
	t275Logged[key] = true
	log.Printf(format, args...)
}

var reT11302AtkPct = regexp.MustCompile("增加自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力")
var reT11304DefPct = regexp.MustCompile("(?:和|及)\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*防御力")

// t11302StackSkill 返回该持有者身上的叠层被动技能（15011302 普通 / 15011304 觉醒）。
// 15011314 只是「额外叠加 1 次气运之刃」，不单独产生层数参数。
func t11302StackSkill(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	var slotBuf [16]int32
	slots := combatSortedSkillSlotsInto(f, slotBuf[:0])
	for _, ovID := range [2]int32{15011302, 15011304} {
		for _, slot := range slots {
			if sk := f.Skills[slot]; sk != nil && sk.OverviewID == ovID && sk.SkillLevel > 0 && sk.SkillLevel <= 7 {
				return sk
			}
		}
	}
	return nil
}

// t11302StackBoostLevel 返回计算「气运之刃」每层属性增幅时使用的技能等级：
// 持有 15011314 时按原文「由强化后的「洪流闪击」获得的加成值默认使用「气运之刃」+6时的属性增幅数值」，
// +6 对应 SkillLevel=7（满级 5%），避免读低等级（+0..+5）导致增幅偏低。
func t11302StackBoostLevel(f *CombatFighter, sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	lv := sk.SkillLevel
	if t12SkillByOverview(f, 15011314) != nil {
		lv = 7
	}
	return lv
}

// t11302AtkPctPerStack 每层攻击力百分比（15011302：2/2.5/2.5/3/3/4/5；15011304 同值）。
func t11302AtkPctPerStack(f *CombatFighter) (float64, bool) {
	sk := t11302StackSkill(f)
	if sk == nil {
		return 0, false
	}
	m, ok := t12Match(sk.OverviewID, t11302StackBoostLevel(f, sk), reT11302AtkPct)
	if !ok || len(m) < 2 {
		return 0, false
	}
	pct := t275Flt(m[1])
	if pct <= 0 || pct > 100 {
		return 0, false
	}
	return pct, true
}

// t11302DefPctPerStack 每层防御力百分比（只有 15011304 原文写「和 N% 防御力」）。
func t11302DefPctPerStack(f *CombatFighter) (float64, bool) {
	sk := t11302StackSkill(f)
	if sk == nil {
		return 0, false
	}
	m, ok := t12Match(sk.OverviewID, t11302StackBoostLevel(f, sk), reT11304DefPct)
	if !ok || len(m) < 2 {
		return 0, false
	}
	pct := t275Flt(m[1])
	if pct <= 0 || pct > 100 {
		return 0, false
	}
	return pct, true
}

// t11302AtkScale / t11302DefScale 层数 → 属性倍率（1 + 层数 × 每层%）。
func t11302AtkScale(f *CombatFighter) float64 {
	if f == nil || f.T11302Stacks <= 0 {
		return 1.0
	}
	pct, ok := t11302AtkPctPerStack(f)
	if !ok {
		return 1.0
	}
	return 1.0 + float64(f.T11302Stacks)*pct/100.0
}

func t11302DefScale(f *CombatFighter) float64 {
	if f == nil || f.T11302Stacks <= 0 {
		return 1.0
	}
	pct, ok := t11302DefPctPerStack(f)
	if !ok {
		return 1.0
	}
	return 1.0 + float64(f.T11302Stacks)*pct/100.0
}

// 15011314 的追加概率和次数从当前等级原文读取。
var reT11314ActionExtra = regexp.MustCompile(`任意目标行动结束时，自身有\s*([0-9]+)\s*%\s*的概率额外叠加\s*([0-9]+)\s*次`)

// t11302OnAnyActionEnd 任意单位行动结束后：持有叠层被动的角色层数 +1。
func (e *CombatEngine) t11302OnAnyActionEnd() {
	if e == nil {
		return
	}
	fighters := e.t11302AllFighters()
	sort.Slice(fighters, func(i, j int) bool {
		if fighters[i].Side != fighters[j].Side {
			return fighters[i].Side < fighters[j].Side
		}
		return fighters[i].Position < fighters[j].Position
	})
	for _, f := range fighters {
		if _, ok := t11302AtkPctPerStack(f); !ok {
			continue
		}
		f.T11302Stacks++
		for _, slot := range t114SortedSlots(f) {
			sk := f.Skills[slot]
			if sk == nil || sk.IsPassive || sk.OverviewID != 15011314 {
				continue
			}
			m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT11314ActionExtra)
			if !ok || len(m) != 3 {
				break
			}
			chance, err1 := strconv.Atoi(m[1])
			count, err2 := strconv.Atoi(m[2])
			if err1 == nil && err2 == nil && chance > 0 && chance <= 100 && count > 0 && e.rollT52PercentLocked(f, int32(chance), "t275:15011314:action-extra", uint16(f.Position)) {
				f.T11302Stacks += int32(count)
			}
			break
		}
	}
}

// t11302ClearAfterOwnAttackSkill 自身使用**攻击技能**（非被动）后清除层数；解析失败不清（失败安全）。
func t11302ClearAfterOwnAttackSkill(f *CombatFighter, skillIdx int32) {
	if f == nil {
		return
	}
	sk := t11302SkillByIndex(f, skillIdx)
	if sk == nil {
		return
	}
	t11302OnOwnAttackSkill(f, sk)
}

func t11302SkillByIndex(f *CombatFighter, skillIdx int32) *CombatSkill {
	if sk := f.Skills[skillIdx]; sk != nil {
		return sk
	}
	return f.Skills[skillIdx+1]
}

func t11302OnOwnAttackSkill(f *CombatFighter, sk *CombatSkill) {
	if f == nil || sk == nil || sk.IsPassive {
		return
	}
	f.T11302Stacks = 0
}

func (e *CombatEngine) t11302AllFighters() []*CombatFighter {
	return e.allLivingFightersLocked()
}

// 保留 config 引用（f8sSpecByItem 之外的兜底查询点，避免将来删 import 时误改语义）。
var _ = config.GetConfigManager
