package combat

// t78 —— 文本内具名动作（没有独立技能行）的解析与「具名反击」执行。
//
// 原文出处 15014402（I18n Skilloverview_lv1Desc_15014402，逐字）：
//   「…自身反击时将使用「砰砰咚咚！」进行反击。己方 4 号位的友军受到攻击时，自身有 35% 概率反击，
//     若其受到攻击后生命比例低于 40%，则使进行反击的概率提升至 100%。
//     「砰砰咚咚！」：对单体敌方目标造成 127.2% 攻击力+12.7% 自身最大生命值的伤害，
//     有 50% 的概率对目标造成〈眩晕〉状态，持续 1 回合，并推进自身行动条 10%。」
//
// 关键事实（t78 实测，见台账）：
//   · 15014402 的配表 skillName 是**空串**，I18n skillName/actionName 才是「砰砰咚咚！」；
//   · 该名字在技能表里**没有独立行**（不是「缺载体」，而是文本内伪技能定义）；
//   · 但它的**完整参数就在同一段原文里** ⇒ 按 t16（决斗狂热）已审做法：
//     不新造技能行、不造 owner，用持有者该槽位的 SumID/BranchID/OverviewID 做演出段，
//     数值全部来自原文解析，解析不出即 fail-closed。
//
// 与 t296 的分工：t296 的 C3 分支负责「号位限定 + 低血提升」的**触发判定与概率**，
// 具名技能存在时由 t296QueueNamedCounter 执行；本文件只在**技能表里没有该名字**时接管执行，
// 并且只接管一次（同一持有者的 Stageparam==3 段已存在时不再入队）。

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

// t78StunStateID 是〈眩晕〉的真实 BuffstateData 行（与 t214 冻结锚 50000201 同源）。
const t78StunStateID = int32(50000201)

var (
	reT78ColorTag = regexp.MustCompile(`</?color[^>]*>`)
	t78AtkPctRe   = regexp.MustCompile(`造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
	t78MaxHPPctRe = regexp.MustCompile(`\+\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*自身最大生命值`)
	t78StunRe     = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的?概率对目标造成[〈<]([^〉>]{1,8})[〉>]状态[，,]?\s*持续\s*([0-9]+)\s*回合`)
	t78SelfPushRe = regexp.MustCompile(`推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
)

type t78NamedAction struct {
	Name           string
	AtkPct         float64
	MaxHPPct       float64
	StunChance     int32
	StunStateName  string
	StunDur        int32
	SelfProceedPct float64
	Source         string
}

// t78NamedActionText 取当级原文（I18n 精确优先，缺失回落 config 精确文案）。
func t78NamedActionText(ovID, level int32) (string, string) {
	if level <= 0 {
		level = 1
	}
	if txt, ok := skilltext.DescFor(ovID, level); ok && strings.TrimSpace(txt) != "" {
		return reT78ColorTag.ReplaceAllString(txt, ""), "i18n"
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return "", ""
	}
	ov, ok := mgr.GetSkillOverview(ovID)
	if !ok || ov == nil {
		return "", ""
	}
	txt := ov.ActiveDescForExactParse(level)
	if strings.TrimSpace(txt) == "" {
		return "", ""
	}
	return reT78ColorTag.ReplaceAllString(txt, ""), "json_degraded"
}

// t78ParseNamedAction 从该技能当级原文里解析具名动作定义（「名字」：…）。
// 名字必须与原文定义块精确一致；攻击力百分比缺失 ⇒ ok=false（不猜倍率）。
func t78ParseNamedAction(ovID, level int32, name string) (t78NamedAction, bool) {
	if name == "" {
		return t78NamedAction{}, false
	}
	plain, source := t78NamedActionText(ovID, level)
	if plain == "" {
		return t78NamedAction{}, false
	}
	start := -1
	for _, sep := range []string{"「" + name + "」：", "「" + name + "」:"} {
		if i := strings.Index(plain, sep); i >= 0 && (start < 0 || i < start) {
			start = i + len(sep)
		}
	}
	if start < 0 {
		return t78NamedAction{}, false
	}
	seg := plain[start:]
	// 定义块到下一个「」定义或文本结束为止。
	if j := strings.Index(seg, "\n「"); j > 0 {
		seg = seg[:j]
	}
	out := t78NamedAction{Name: name, Source: source}
	if m := t78AtkPctRe.FindStringSubmatch(seg); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 5000 {
			out.AtkPct = v
		}
	}
	if out.AtkPct <= 0 {
		return t78NamedAction{}, false
	}
	if m := t78MaxHPPctRe.FindStringSubmatch(seg); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 1000 {
			out.MaxHPPct = v
		}
	}
	if m := t78StunRe.FindStringSubmatch(seg); m != nil {
		p, e1 := strconv.ParseInt(m[1], 10, 32)
		d, e2 := strconv.ParseInt(m[3], 10, 32)
		if e1 == nil && e2 == nil && p > 0 && p <= 100 && d > 0 && d <= 20 {
			out.StunChance = int32(p)
			out.StunStateName = m[2]
			out.StunDur = int32(d)
		}
	}
	if m := t78SelfPushRe.FindStringSubmatch(seg); m != nil {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 100 {
			out.SelfProceedPct = v
		}
	}
	return out, true
}

// t78ParsePct 解析 0..100 的百分数捕获组。
//
// 为什么不复用 parseT12Int：它把 >99 的值当作失败返回 fallback（t12 族内原文只有「1 回合」，
// 该上界对那里是安全的），而「概率提升至 100%」正好是边界值，用它会得到 0。
func t78ParsePct(s string) (int32, bool) {
	v, err := strconv.ParseInt(s, 10, 32)
	if err != nil || v <= 0 || v > 100 {
		return 0, false
	}
	return int32(v), true
}

// t78QueueNamedActionCounterLocked 用具名文本动作发起一次 Stageparam=3 反击。
// 返回 false = 未入队（无定义 / 死亡 / 眩晕 / 技能锁定 / 已有反击段）。
func (e *CombatEngine) t78QueueNamedActionCounterLocked(holder, attacker *CombatFighter, carrier *CombatSkill, name string) bool {
	// counter 域内禁止 legacy 具名反击再入队（同 t296QueueNamedCounter），防反击互链。
	if e == nil || e.executingCounter || holder == nil || attacker == nil || carrier == nil {
		return false
	}
	if holder.IsDead || attacker.IsDead || holder.Side == attacker.Side {
		return false
	}
	if IsFighterStunned(holder) || fighterHasSkillLock(holder) {
		return false
	}
	if t35CounterQueuedFor(e, holder) {
		return false // 同一次受击只给一段反击（t12/t296/t35 共用纪律）
	}
	act, ok := t78ParseNamedAction(carrier.OverviewID, carrier.SkillLevel, name)
	if !ok {
		t275LogOnce("t78:counter:nodef:"+itoa32(carrier.OverviewID)+":"+name,
			"[Combat] t78 具名反击动作在原文里无完整参数（不执行） skill=%d name=%s",
			carrier.OverviewID, name)
		return false
	}
	atk := holder.EffectiveAtk()
	if atk <= 0 {
		return false
	}
	rate := act.AtkPct / 100.0
	if act.MaxHPPct > 0 && holder.MaxHP > 0 {
		// 原文「+X% 自身最大生命值的伤害」是同一段的第二项，换算成同一倍率口径：
		// rate = AtkPct/100 + MaxHPPct/100 * MaxHP / Atk（线性，等价于先加基再乘减免）。
		rate += act.MaxHPPct / 100.0 * float64(holder.MaxHP) / float64(atk)
	}
	out, _ := e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam:       3,
		Actor:            holder,
		Target:           attacker,
		Skill:            carrier,
		Atk:              atk,
		Rate:             rate,
		Kind:             oathAttackCounter,
		NotifySpecialHit: true,
	})
	// 具名动作自带的追加效果（全部来自同一段原文；缺参数即为 0 ⇒ 不执行）。
	if act.StunChance > 0 && act.StunDur > 0 {
		if e.rollT296PercentLocked(attacker, act.StunChance, "t78:counter:stun:"+itoa32(carrier.OverviewID), uint16(attacker.Position)) {
			if spec := BuffSpecFromConfig(t78StunStateID, act.StunDur); spec != nil {
				e.applyBuffLocked(attacker.Side, attacker.Position, spec)
			}
		}
	}
	if act.SelfProceedPct > 0 {
		e.addProceedingLocked(holder, float32(act.SelfProceedPct)/100.0)
	}
	t275LogOnce("t78:counter:queued:"+itoa32(carrier.OverviewID)+":"+name,
		"[Combat] t78 文本内具名反击 skill=%d name=%s atk%%=%.1f hp%%=%.1f dmg=%d stun=%d%%/%d push=%.1f%%",
		carrier.OverviewID, name, act.AtkPct, act.MaxHPPct, out.Dmg, act.StunChance, act.StunDur, act.SelfProceedPct)
	return true
}

// T78NamedActionForTest 只供测试。
func T78NamedActionForTest(ovID, level int32, name string) (atkPct, maxHPPct float64, stunChance, stunDur int32, push float64, ok bool) {
	a, ok2 := t78ParseNamedAction(ovID, level, name)
	if !ok2 {
		return 0, 0, 0, 0, 0, false
	}
	return a.AtkPct, a.MaxHPPct, a.StunChance, a.StunDur, a.SelfProceedPct, true
}
