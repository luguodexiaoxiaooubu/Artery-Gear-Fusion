package combat

import (
	"log"
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

// reB03ExtendGains 匹配「延长全体己方目标全部增益状态 N 回合」。
// 只认「延长」「全体己方目标」「全部增益状态」「N 回合」四段齐全的写法；
// 任一段缺失即不解析（不猜、不按「+1」自造）。
var reB03ExtendGains = regexp.MustCompile(`延长全体己方目标全部增益状态\s*([0-9]+)\s*回合`)

// b03KaguraS2ExtendTurns 从该技能该等级的精确原文取延长回合数。
// 取源与 t248/t199 同口径：skilltext.DescFor（合法等级精确原文，无 near 回落）。
func b03KaguraS2ExtendTurns(ovID, level int32) (int32, bool) {
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		return 0, false
	}
	m := reB03ExtendGains.FindStringSubmatch(skilltext.StripMarkup(raw))
	if len(m) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(m[1]))
	if err != nil || n <= 0 || n > 10 {
		return 0, false
	}
	return int32(n), true
}

// 组03 神乐 15008102（修祓式）「延长全体己方目标全部增益状态 1 回合」的文本消费者。
//
// 【原文（I18n Skilloverview_lvNDesc_15008102，L1-L8 同句、仅数值随级变化）】
//
//	为全体己方目标清除 2 个减益状态后，为全体己方目标恢复 12% 自身最大生命值的血量，
//	延长全体己方目标全部增益状态 1 回合。之后为全体我方目标赋予 20% 自身最大生命值的
//	〈防护罩〉，持续 2 回合。
//
// 【顺序（全部来自这一句的字面先后，不按预期挑）】
//
//	① 清除 2 个减益　② 恢复血量　③ 延长全部增益 1 回合　④（之后）赋予防护罩 2 回合
//
// 关键推论：延长在「赋予防护罩」**之前**。所以本次施放新授予的护盾**不在**延长范围内 ——
// 它按原文只持续 2 回合。反过来做（先上盾再延长）会把新盾变 3 回合，与原文顺序矛盾。
//
// 【配对实现】
//   - ①②由既有通道完成：t67/t199 的驱散派发（active_buffs.go）与 HealAmountForSkill
//     （engine_skill.go 治疗段）。
//   - ④由既有 ActiveBuffSpecsForSkill（lv1Desc2 = 50999701 → 护盾族 5099）完成。
//   - 本文件只补 ③ —— 此前全库没有「延长…全部增益状态」的消费者（只有击杀族的
//     t47KillExtendGainLocked 处理「击杀目标时延长自身全部增益」），于是这一句被整句丢弃。
//
// 【延长口径（逐条都有结构化判据，不猜）】
//   - 「增益」= BuffstateData.bsType==1（与 buff_apply/t47 同口径）。
//   - 「回合」= CombatBuff.Duration>0 的有限回合状态。Duration<=0 表示永久/常驻
//     （types 里 CombatBuff.Duration 注释：<=0 表示永久不递减），常驻状态保持常驻，
//     **不**把 0 改成 1 —— 原文延长的是「回合数」，常驻没有回合数可加。
//   - 「次数型」= CombatBuff.Uses>0（t29：限次无敌/受伤减轻「1 次」这类由次数决定有效期）。
//     其次数不走 Duration，本函数**不碰** Uses，也不因为该实例同时带有限 Duration
//     就把 Duration 加一（那等于把「1 次」变成「1 次 + 1 回合」，原文没有这句）。
//   - 「增益」= bsType==1 **或** 既有护盾族 isShieldBuffState（bsInfluence==5099）。
//     t23/F1 原证：I18n SuperCatBallSkill_lv1Desc_51300045 / Itemshow_description_51300045
//     原文直接把〈防护罩〉枚举进「随机增益状态(防护罩、防御力提升、免疫、持续恢复其中之一)」，
//     即原版自己的「增益状态」是包含防护罩的；仓库既有判据 control_dispel.go:322（t42）
//     也正是「Type==1 || isShieldBuffState(...)」这一并集。护盾行 bsType 恒为 0（中性），
//     若只认 Type==1 会把原版明确算作增益的护盾漏掉。这里沿用同一并集，**不**因此放开
//     其它中立行（Type==0 非护盾族）与负面行（Type==2/4）。
//   - 「负面/中立」不延长：Type==2/4 与「Type==0 且非护盾族」都不进上面那个并集，天然排除。
//   - 「敌方」不延长：收件人只取施法者一侧的存活单位（t16AllLivingAllies，含施法者自身）。
//   - 「解除禁止」不是「不可延长」：5114（无法添加新的增益状态）只拦**新施加**，
//     不拦已存在状态的回合数延长，故本函数**不**读它。反过来说，本函数也不新增任何状态，
//     所以有 5114 时延长照样生效 —— 与「禁止添加」的语义一致。
func (e *CombatEngine) b03KaguraS2ExtendGainsLocked(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != b03KaguraS2 {
		return 0
	}
	if actor.IsDead || e.passivesDisabled {
		return 0
	}
	n, ok := b03KaguraS2ExtendTurns(sk.OverviewID, sk.SkillLevel)
	if !ok || n <= 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	extended := 0
	for _, ally := range t16AllLivingAllies(e, actor) {
		if ally == nil {
			continue
		}
		for _, b := range ally.Buffs {
			if b == nil {
				continue
			}
			// 次数型：有效期由次数决定，不加回合（Uses 保持原值）。
			if b.Uses > 0 {
				continue
			}
			// 常驻（Duration<=0）：保持常驻，不把 0 变成 1。
			if b.Duration <= 0 {
				continue
			}
			// 仅延长玩家可见增益，排除内部隐藏触发载体（如 50081330/50081340）。
			if !isDisplayableBuffState(b.StateID) {
				continue
			}
			st, ok := mgr.GetBuffState(b.StateID)
			if !ok || st == nil {
				continue
			}
			// 增益 = Type==1 或护盾族（见文件头「增益」条：原版把〈防护罩〉枚举进增益状态，
			// 仓库既有判据 control_dispel.go:322 同为 Type==1||isShieldBuffState）。
			// 只做这一个正面并集，其余 Type==0 中立行与 Type==2/4 负面行仍排除。
			if st.Type != 1 && !isShieldBuffState(b.StateID) {
				continue
			}
			b.Duration += n
			extended++
		}
	}
	if extended > 0 {
		log.Printf("[Combat] b03 神乐S2 延长增益 battleId=%d side=%s pos=%d skill=%d lv=%d turns=%d 条数=%d",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID, sk.SkillLevel, n, extended)
	}
	return extended
}
