package combat

import (
	"regexp"

	"server/config"
)

// t182：受击「护盾 + 状态」真实 producer（15003102 / 15009982）。
//
// 原文（I18n 完整句，C_TRUE_TEXT_CORRECTION 逐 cell 核过）：
//   15003102「受到攻击时为自身赋予〈防护罩〉状态，根据自身攻击力决定防护罩效果量，持续 1 回合；
//             并对攻击者造成〈电击〉状态，持续 2 回合」，L2-L4 另有「有 20/40/60% 的概率额外对目标
//             造成〈电击〉状态，持续 2 回合」。
//   15009982「受到攻击时有 50% 概率赋予自身〈防御力上升〉状态，持续 1 回合；自身生命低于最大
//             生命值的 50% 时，触发概率提升 25%；赋予自身不可解除的〈持续恢复〉状态」。
//
// 【为什么不是"靠 Desc2 概率"】Desc2 条目序列与原文子句不是一一对应：L2-L4 的 20/40/60% 属于
// 「额外电击」这一条**独立追加门**，位置式解析会把它同时套到护盾与必中电击上（实测 L2 两个 spec
// 都变 20%），既把必中电击变成 20%，也让护盾变成概率授予。这里按**子句语义**重建：
//   护盾 100%（无条件）、必中电击 100%、额外电击 = 该级 20/40/60% 独立掷一次。
//
// 【时点/目标】受击链 t12OnHitTriggersLocked（trigger_onhit_t12.go:39，生产 engine_skill.go:1006），
// 与既有 f8sOnHitGrant / t35RegisterHitDefStacks 同一时点；护盾授予**受击者自身**，电击授予**攻击者**。

const (
	t182ShieldItem    int32 = 50999701 // Desc2 防护罩条目
	t182ElectricItem  int32 = 50999802 // Desc2 电击条目
	t182ShieldDurEl   int32 = 1
	t182ElectricDurEl int32 = 2
)

// t182RollFn 受击概率门注入点（生产为 t52Roll），测试可精确控制通过/不通过。
var t182RollFn = t52Roll

// SetT182RollForTest 供测试注入确定性骰子（返回恢复函数）。
func SetT182RollForTest(fn func(int32) bool) func() {
	old := t182RollFn
	if fn == nil {
		t182RollFn = t52Roll
	} else {
		t182RollFn = fn
	}
	return func() { t182RollFn = old }
}

// t182ExtraElectricPct 15003102 L2-L4「额外电击」的独立概率门（原文 20/40/60，L1/L5+ 无此子句）。
var t182ExtraElectricPct = map[int32]int32{2: 20, 3: 40, 4: 60}

// t182OnHitGrantLocked 受击链入口：15003102 与 15009982 的授予侧。
//
// 每次受击只跑一次（由 t12OnHitTriggersLocked 的 landedDamage 门保证），不做逐段重掷。
func (e *CombatEngine) t182OnHitGrantLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead {
		return
	}
	e.t182ShieldAndElectricLocked(victim, attacker)
	e.t182DefUpAndHotLocked(victim)
}

// t182ShieldAndElectricLocked 15003102：自身护盾（60% 攻击力，1 回合）+ 攻击者必中电击（2 回合）
// + L2-L4 额外电击的独立概率门。
func (e *CombatEngine) t182ShieldAndElectricLocked(victim, attacker *CombatFighter) {
	sk := t12SkillByOverview(victim, 15003102)
	if sk == nil {
		return
	}
	specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
	var shieldState, electricState int32
	for _, sp := range specs {
		switch sp.ItemShowID {
		case t182ShieldItem:
			shieldState = sp.StateID
		case t182ElectricItem:
			electricState = sp.StateID
		}
	}
	if shieldState != 0 {
		// F1（t202）：原文「根据自身攻击力决定防护罩效果量」+「60% 攻击力」——系数只在 I18n 原文里，
		// 配表 Desc2 无系数列（ShieldAmountForSkill 因此返回 0）。这里按**原文锚定 60%（N% 攻击力）**
		// 乘受击者当期攻击力；解析不到则 fail-closed 到 0 并保留既有一次性日志语义（不猜值）。
		amount := t202ShieldAmountFromText(victim, sk)
		e.applyBuffLocked(victim.Side, victim.Position, ShieldBuffSpec(shieldState, t182ShieldDurEl,
			amount, "t182:15003102"))
	}

	if electricState != 0 {
		// 必中电击：原文「并对攻击者造成电击状态」无概率词 ⇒ 100%，不参与额外门。
		es := BuffSpecFromConfig(electricState, 1)
		es.Duration = t182ElectricDurEl
		es.SourceSide = victim.Side
		es.SourcePos = victim.Position
		e.applyBuffLocked(attacker.Side, attacker.Position, es)
		// 额外电击（L2-L4）：原文「有 N% 的概率额外对目标造成电击状态，持续 2 回合」。
		if pct, ok := t182ExtraElectricPct[sk.SkillLevel]; ok && e.rollT182PercentLocked(attacker, pct, "t182:15003102:extra-electric", uint16(attacker.Position)) {
			es2 := BuffSpecFromConfig(electricState, 1)
			es2.Duration = t182ElectricDurEl
			es2.SourceSide = victim.Side
			es2.SourcePos = victim.Position
			e.applyBuffLocked(attacker.Side, attacker.Position, es2)
		}
	}
}

// t182DefUpAndHotLocked 15009982：50% 概率自身防御力上升 1 回合（自身生命<最大生命值 50% 时 +25% ⇒ 75%）。
//
// 【已知未知·不造】原文后句「赋予自身不可解除的〈持续恢复〉状态」在该技能 Desc2 里没有对应
// itemshow（配表 items=[50999002] 只有防御力上升），其 stateID 需从 Buffeffect/Buffsever 反查；
// 未拿到该 id 前不猜 id、不自造持续回合（原文亦无周期系数），此处如实留空。
func (e *CombatEngine) t182DefUpAndHotLocked(victim *CombatFighter) {
	sk := t12SkillByOverview(victim, 15009982)
	if sk == nil {
		return
	}
	specs := ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel)
	if len(specs) == 0 {
		return
	}
	// F2（t202）：原文后句「赋予自身不可解除的〈持续恢复〉状态」是**独立、无条件**子句：
	// 概率门只属于前句「防御力上升」，不得把 50/75% 套到 HOT 上。
	//
	// 身份链（本配表实测，非猜测）：Skilloverview/15009982.lv1Passive = [50099802, 50099805]；
	// 其中 50099802 bsInfluence=20101（防御力上升侧的被动载体）、**50099805 = BuffstateData 真实行**：
	// buffItemShow=50999804、bsIcon=buff_healontime、bsAddEffect=7000102 ⇒ 即〈持续恢复〉HOT state。
	// （原合同给的 itemshow 50999854 在 BuffstateData/Buffeffect/Buffsever 三表与 ItemshowData 均为零命中，
	//   故改用 lv1Passive 载体链取真实 state；不拿其它 state 冒充。）
	// 原文只写「不可解除」、未写持续回合与周期系数 ⇒ 只按 state 自身定义授予，不自造数值；
	// 「不可解除」在 BuffstateData 无显式列（已记录为配表未提供可核字段）。
	if _, ok := config.GetConfigManager().GetBuffState(t202HotStateID); ok {
		hb := BuffSpecFromConfig(t202HotStateID, 1)
		hb.SourceSide = victim.Side
		hb.SourcePos = victim.Position
		e.applyBuffLocked(victim.Side, victim.Position, hb)
	} else {
		t97LogOnce("t202-hot-missing", "[Combat] 15009982 HOT state 50099805 配表缺失，未授予")
	}

	pct := int32(50)
	if victim.MaxHP > 0 && float64(victim.HP)/float64(victim.MaxHP) < 0.5 {
		pct += 25
	}
	if !e.rollT182PercentLocked(victim, pct, "t182:15009982:defup", uint16(victim.Position)) {
		return
	}

	for _, sp := range specs {
		bs := BuffSpecFromConfig(sp.StateID, 1)
		if sp.Duration > 0 {
			bs.Duration = sp.Duration
		}
		bs.SourceSide = victim.Side
		bs.SourcePos = victim.Position
		e.applyBuffLocked(victim.Side, victim.Position, bs)
	}
}

// t202HotItemShow = 15009982「不可解除的持续恢复」的 itemshow（captain 侧 183 取证给出）。
// t202HotStateID = 15009982「不可解除的〈持续恢复〉」真实 state（经 lv1Passive 载体链取证）。
// 证据：Skilloverview/15009982.lv1Passive=[50099802,50099805]；BuffstateData/50099805
// buffItemShow=50999804、bsIcon=buff_healontime、bsAddEffect=7000102。
const t202HotStateID int32 = 50099805

// reT202AtkPct 锚定原文「N% 攻击力」（取系数，不取描述里的其它百分数）。
var reT202AtkPct = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)

// t202ShieldAmountFromText 按原文系数 × 受击者当期攻击力算盾量。
//
// 原文（I18n 合法级整句）：「受到攻击时为自身赋予〈防护罩〉状态，根据自身攻击力决定防护罩效果量…60% 攻击力」。
// 解析不到系数时返回 0（与旧 ShieldAmountForSkill 的 fail-closed 一致），绝不回落到「估算值」。
func t202ShieldAmountFromText(victim *CombatFighter, sk *CombatSkill) int32 {
	if victim == nil || sk == nil {
		return 0
	}
	pct, ok := t35TextNumIn(sk.OverviewID, sk.SkillLevel, reT202AtkPct, "")
	if !ok || pct <= 0 {
		t97LogOnce("t202-shield-pct:"+itoa32(sk.OverviewID), "[Combat] 15003102 护盾系数原文未解析，盾量按 0（fail-closed）")
		return 0
	}
	atk := victim.EffectiveAtk()
	if atk <= 0 {
		return 0
	}
	return int32(float64(atk)*float64(pct)/100.0 + 0.5)
}
