package combat

// t182 G5 —— 原文状态族 2 条（15103104 / 15802601）与随机推条 1 条（15107199）。
//
// 原文逐字（I18n Skilloverview_lv1Desc_*）：
//   15103104「吹响号角对单体敌方目标造成伤害，并有 25% 概率嘲讽 1 回合。」
//   15802601「利用斩舰刀进行攻击，对单体敌方目标造成伤害，有 75% 概率对目标造成 攻击力下降 状态，持续 1 回合。」
//   15107199「集中能量发射激光，对单体敌方目标造成伤害，随机一名我方目标推进自身行动条 10% 。」
//
// 状态载体（这两行**都没有 lv1Desc2**，走不了 Desc2 管线 ⇒ 属「状态无 Desc2 ≠ 原不可恢复」）：
//   · 嘲讽：BuffstateData 中 bsInfluence=5107（BuffInfluenceTaunt）的行，规范显示 buffItemShow=50999607
//     （bsIcon=debuff_taunt）；同一显示被多个状态 id 复用（50000211/50000212/…）。
//   · 攻击力下降：规范显示 buffItemShow=50999201（Itemshow_description_50999201 =「攻击力下降50%」），
//     对应 bsInfluence=101 的多个状态 id（50000017/50000018/…）。
// ⇒ 按「影响族 + 规范显示」收窄后取**最小 id** 作规范编码（可复现、可交叉），并在 REPORT 披露
//   「wire 原 ID 非唯一」；数值幅度（50%）来自 Itemshow 描述，**不是**本技能文本，不据此改写。
//
// 15802601 额外披露：该行 JSON lv1Desc 只有「利用双马尾进行攻击，对单体敌方目标造成伤害。」，
// 与 I18n 原文（斩舰刀 + 75% 攻击力下降 1 回合）**不一致**。t12SkillTexts 两个来源都取，
// 因此判定照 I18n 原文成立；不一致本身登记进 REPORT，不在此处替换文本。

import (
	"log"
	"regexp"
	"strings"

	"server/config"
)

var (
	reT182G5Taunt   = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*概率嘲讽\s*([0-9]+)\s*回合`)
	reT182G5AtkDown = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*概率对目标造成\s*攻击力下降\s*状态，持续\s*([0-9]+)\s*回合`)
	// 原文用中文数词：「随机一名我方目标推进自身行动条 10% 」（不是「1 名」）
	reT182G5RandomAllyPush = regexp.MustCompile(`随机\s*([0-9一二两三四五六七八九十]+)\s*名我方目标推进自身行动条\s*([0-9]+)\s*%`)
)

const (
	t182G5TauntDisplay   int32 = 50999607
	t182G5AtkDownDisplay int32 = 50999201
	t182G5AtkDownInfl    int32 = 101
)

// t182G5Count 中文数词/阿拉伯数字 → 数量（原文写「一名」而不是「1 名」）。
func t182G5Count(s string) int32 {
	s = strings.TrimSpace(s)
	if n := parseT12Int(s, 0); n > 0 {
		return n
	}
	switch s {
	case "一":
		return 1
	case "二", "两":
		return 2
	case "三":
		return 3
	case "四":
		return 4
	case "五":
		return 5
	case "六":
		return 6
	}
	return 0
}

// t182G5StateID 载体选取：**复用既有代表行选择器** + 影响族硬 guard。
//
// 为什么不再用「最小 id」：§8.1 初期用最小 id 当规范编码，实测审计（本包
// TestT182G5CarrierEquivalence）证明**同显示候选并非等价**：
//   - 嘲讽 50999607 / 影响族 5107：86 行分 2 组，83 行 soundID=17005107、
//     3 行（50065110..50065112）soundID=17005102 —— 只差音效；
//   - 攻击力下降 50999201 / 影响族 101：137 行分 3 组，1 行 150902623 是 **bsType=0**
//     （其余 135 行 bsType=2）、1 行 150900203 soundID=17000109。
//
// 即最小 id 可能是异类行 ⇒ 用它当「原唯一 id」是猜。
//
// 这里改用工程里已有、且有证据支撑的代表行选择器
// representativeStateForItemShowWithHint（active_buffs.go:468，t9/K3 家族多数派 bsType
// + 有数值 Mods 优先 + id 升序；host_contradiction 证据见其注释），随后再用**影响族**
// （5107 嘲讽 / 101 攻击力下降）做硬 guard：族不符就 fail-closed，不猜。
// 两条原文都是对敌方施加的减益 ⇒ wantDebuff = true。
//
// 层数：BuffstateData 全表 10 列（id/bsType/bsInfluence/buffItemShow/bsIcon/bsAddEffect/
// bsSustainEffect/bsFloatType/bsFloatText/soundID）**没有层数列** ⇒ 层数不由 state 行决定，
// 本处不臆造叠层语义。
func t182G5StateID(display, influence int32) (int32, bool) {
	if display <= 0 {
		return 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	wantDebuff := true
	id, _, _ := representativeStateForItemShowWithHint(display, &wantDebuff)
	if id == 0 {
		log.Printf("[T182G5] 显示 %d 无代表行 ⇒ 不施加（influence=%d）", display, influence)
		return 0, false
	}
	st, ok := mgr.GetBuffState(id)
	if !ok || st == nil {
		return 0, false
	}
	if influence != 0 && st.Influence != influence {
		log.Printf("[T182G5] 代表行 %d 影响族=%d 与原文要求 %d 不符 ⇒ fail-closed（不施加）",
			id, st.Influence, influence)
		return 0, false
	}
	return id, true
}

// t182G5ApplyState 按原文概率给目标施加一个规范状态。
func (e *CombatEngine) t182G5ApplyState(actor *CombatFighter, cast *CombatSkill, victims []*CombatFighter, prob, dur, display, influence int32, label string) int {
	if e == nil || actor == nil || cast == nil || prob <= 0 || dur <= 0 || len(victims) == 0 {
		return 0
	}
	stateID, ok := t182G5StateID(display, influence)
	if !ok {
		log.Printf("[T182G5] %d 状态载体解析失败 display=%d influence=%d ⇒ 不施加", cast.OverviewID, display, influence)
		return 0
	}
	if prob < 100 && !e.rollT50PercentLocked(nil, prob, label+":"+itoa32(cast.OverviewID)+":"+itoa32(stateID)+":prob", 0) {
		return 0 // 「有 N% 的概率」未命中：没有这次状态，不降级
	}
	applied := 0
	for _, v := range victims {
		if v == nil || v.IsDead || v.Side == actor.Side {
			continue
		}
		// 固定抵抗 + 概率抵抗：走全仓统一抵抗门 stateResistBlockLocked / applyStateWithResistGateLocked。
		if e.applyStateWithResistGateLocked(actor, v, stateID, prob, dur, stateApplyOptions{
			ItemShowID:    display,
			Cause:         label + ":" + itoa32(cast.OverviewID) + ":" + itoa32(stateID) + ":resist",
			Ordinal:       uint16(v.Position),
			Label:         label + ":" + itoa32(cast.OverviewID),
			LegacyHostile: true,
		}) {
			applied++
		} else {
			log.Printf("[T182G5] %d 状态 %d 未施加（被抵抗/免疫） side=%v pos=%d", cast.OverviewID, stateID, v.Side, v.Position)
		}
	}
	return applied
}

// t182G5AfterCastLocked G5 唯一消费者（常规施放域；额外行动段不进入）。
func (e *CombatEngine) t182G5AfterCastLocked(actor *CombatFighter, cast *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) bool {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || cast == nil {
		return false
	}
	fired := false
	victims := t182G4LivingOpponents(actor, targets)

	// 15103104「并有 25% 概率嘲讽 1 回合」
	if m, ok := t12Match(cast.OverviewID, cast.SkillLevel, reT182G5Taunt); ok {
		prob := parseT12Int(m[1], 0)
		dur := parseT12Int(m[2], 0)
		if n := e.t182G5ApplyState(actor, cast, victims, prob, dur, t182G5TauntDisplay, BuffInfluenceTaunt, "t182g5:taunt"); n > 0 {
			log.Printf("[T182G5] %d 嘲讽 %d 回合（prob=%d%%）落在 %d 个目标", cast.OverviewID, dur, prob, n)
			fired = true
		}
	}

	// 15802601「有 75% 概率对目标造成 攻击力下降 状态，持续 1 回合」
	if m, ok := t12Match(cast.OverviewID, cast.SkillLevel, reT182G5AtkDown); ok {
		prob := parseT12Int(m[1], 0)
		dur := parseT12Int(m[2], 0)
		if n := e.t182G5ApplyState(actor, cast, victims, prob, dur, t182G5AtkDownDisplay, t182G5AtkDownInfl, "t182g5:atkdown"); n > 0 {
			log.Printf("[T182G5] %d 攻击力下降 %d 回合（prob=%d%%）落在 %d 个目标", cast.OverviewID, dur, prob, n)
			fired = true
		}
	}

	// 15107199「随机一名我方目标推进自身行动条 10%」
	if m, ok := t12Match(cast.OverviewID, cast.SkillLevel, reT182G5RandomAllyPush); ok {
		n := t182G5Count(m[1])
		pct := parseT12Int(m[2], 0)
		if n > 0 && pct > 0 && !e.SkillFWLiveLocked().SkillAllOwnsSelfGaugeLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), cast.OverviewID, cast.SkillLevel), int64(pct)*10) {
			pool := e.teamForSideLocked(actor.Side)
			picked := e.randomTargetsLocked(pool, n, actor.Position)
			for _, ally := range picked {
				if ally == nil || ally.IsDead {
					continue
				}
				e.addProceedingLocked(ally, float32(pct)/100.0)
				fired = true
			}
			if len(picked) == 0 {
				log.Printf("[T182G5] %d 随机推条：己方池为空 ⇒ 不推进", cast.OverviewID)
			}
		}
	}
	return fired
}
