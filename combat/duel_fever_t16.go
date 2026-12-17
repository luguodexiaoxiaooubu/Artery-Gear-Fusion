package combat

// t16(H8) 15006902「决斗狂热」：原文（I18n Skilloverview_lvNDesc_15006902，六个等级逐条核过）
//   「援护攻击概率提升 7%。追击、援护攻击和反击时，使用「决斗狂热」进行攻击。
//    「决斗狂热」：解除目标 2 个增益状态，对单体敌方目标造成 127.2% 攻击力的伤害，
//     当目标没有增益状态时，伤害 15% 提升。」
//    逐级倍率 127.2 / 133.6 / 139.9 / 146.3 / 152.6 / 165.4。
//
// 该技能配表 isPassive=1、level1 为空、无 Desc2 ⇒ 文本内具名伪技能，不新造技能行；
// 客户端显示名取自 15006902 自身（skillName=决斗狂热），故 stage 用持有者该槽位的
// SumID/BranchID/OverviewID。数值全部来自原文，解析不出即 ok=false，不猜。

import (
	"regexp"
	"strconv"

	"server/config"
	"server/skilltext"
)

const (
	t16DuelOverviewID = int32(15006902)
)

var (
	t16DuelRateRe   = regexp.MustCompile(`造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力的伤害`)
	t16DuelClearRe  = regexp.MustCompile(`解除目标\s*([0-9]+)\s*个增益状态`)
	t16DuelBonusRe  = regexp.MustCompile(`伤害\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*提升`)
	t16DuelAssistRe = regexp.MustCompile(`援护攻击概率提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	// 原文带 <color=#xxxxxx>…</color> 富文本标签，解析前先剥标签，避免标签把数字与动词撕开。
	t16DuelTagRe = regexp.MustCompile(`</?color[^>]*>`)
)

type t16DuelSpec struct {
	Rate       float64
	ClearCount int
	BonusPct   float64
	AssistPct  int32
}

func t16DuelSpecFor(level int) (t16DuelSpec, bool) {
	raw, ok := skilltext.SkillDescFromI18n(t16DuelOverviewID, level)
	text := raw
	if !ok {
		return t16DuelSpec{}, false
	}
	text = t16DuelTagRe.ReplaceAllString(text, "")
	m := t16DuelRateRe.FindStringSubmatch(text)
	if m == nil {
		return t16DuelSpec{}, false
	}
	rate, err := strconv.ParseFloat(m[1], 64)
	if err != nil || rate <= 0 {
		return t16DuelSpec{}, false
	}
	sp := t16DuelSpec{Rate: rate}
	if m2 := t16DuelClearRe.FindStringSubmatch(text); m2 != nil {
		if n, e2 := strconv.Atoi(m2[1]); e2 == nil && n > 0 {
			sp.ClearCount = n
		}
	}
	if m3 := t16DuelBonusRe.FindStringSubmatch(text); m3 != nil {
		if f, e3 := strconv.ParseFloat(m3[1], 64); e3 == nil && f > 0 {
			sp.BonusPct = f
		}
	}
	if m4 := t16DuelAssistRe.FindStringSubmatch(text); m4 != nil {
		if f, e4 := strconv.ParseFloat(m4[1], 64); e4 == nil && f > 0 {
			sp.AssistPct = int32(f + 0.5)
		}
	}
	if sp.ClearCount == 0 || sp.BonusPct == 0 || sp.AssistPct == 0 {
		return t16DuelSpec{}, false
	}
	return sp, true
}

// t16IsDuelCarrier 该单位是否持有「决斗狂热」本体。
// B03-G04（t25）：除 15006902 外，专武 15006911..914 的 skillPos=2、isPassive=0 正是替换该
// 被动槽的变体行，原文自带整套「决斗狂热」子句与「援护攻击概率提升 7%」⇒ 同样算载体。
// 判定按自有技能原文（l04DuelCarrierSlot），不按 id 前缀枚举。
func t16IsDuelCarrier(f *CombatFighter) bool {
	if hasSkillOverview(f, t16DuelOverviewID) {
		return true
	}
	return l04DuelCarrierSlot(f) != nil
}

func t16DuelSlot(f *CombatFighter) (int32, *CombatSkill) {
	if f == nil {
		return 0, nil
	}
	for slot, sk := range f.Skills {
		if sk != nil && sk.OverviewID == t16DuelOverviewID {
			return slot, sk
		}
	}
	return 0, nil
}

// t16HasGainBuffLocked 目标当前是否带「增益状态」（配表 bsType=1、非永久被动）。
func t16HasGainBuffLocked(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || st.Type != 1 {
			continue
		}
		return true
	}
	return false
}

// t16DuelFeverStrikeLocked 执行一次「决斗狂热」。返回单段伤害与 DmgType；持有者/文本缺失 ok=false。
func (e *CombatEngine) t16DuelFeverStrikeLocked(attacker, target *CombatFighter) (singleHitOutcome, bool) {
	if e == nil || attacker == nil || target == nil || attacker.IsDead || target.IsDead {
		return singleHitOutcome{}, false
	}
	_, sk := t16DuelSlot(attacker)
	if sk == nil {
		return singleHitOutcome{}, false
	}
	sp, ok := t16DuelSpecFor(int(sk.SkillLevel))
	if !ok {
		return singleHitOutcome{}, false
	}
	hadGain := t16HasGainBuffLocked(target)
	if sp.ClearCount > 0 {
		removeFighterBuffsInternal(target, 1, sp.ClearCount, e)
	}
	mult := sp.Rate / 100
	if !hadGain {
		mult *= 1 + sp.BonusPct/100
	}
	out := e.singleHitDamageWithKindLocked(attacker, target, attacker.EffectiveAtk(), mult, sk, e.oathAttackKindLocked(false))
	if out.Dmg < 1 {
		out.Dmg = 1
	}
	return out, true
}
