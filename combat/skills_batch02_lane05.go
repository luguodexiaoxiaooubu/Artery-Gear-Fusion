package combat

// 第二批 B02-G05（lane05）五位战姬「可证战斗归属」的缺口消费点。
//
// 归属（t1 冻结，docs/analysis/skills_parallel_six_batch02_20261114/CONTRACTS.md）：**
//
//	10000035 红莲舞华   S1 15003501 / 被动 15003502 / S3 15003503 / S3觉醒 15003504
//	10000037 苍雷希尔雷安 S1 15003701 / S2 15003702 / S3 15003703 / S2觉醒 15003704
//	10000038 赤鬼东云   S1 15003801 / 被动 15003802 / S3 15003803 / S3觉醒 15003804
//	10000039 太刀猫凯蒂 S1 15003901 / 被动 15003902 / S3 15003903 / S3觉醒 15003904
//	10000041 爆破金雉菲比 S1 15004101 / S2 15004102 / S3 15004103 / S3觉醒 15004104
//
// 觉醒形态来自 AwakeData.num=3 的 main="skill" 行（15003503→15003504、15003702→15003704、
// 15003803→15003804、15003903→15003904、15004103→15004104），战斗入口是存档
// ArmorGirl.Skills 的 ID 列表（4013 觉醒替换后的权威槽位）→ combat.BuildAGSkillsFromIDs，
// 不是本文件的事。五位在 ExclusiveweaponData 中**没有**专武行（agId 10000035/37/38/39/41
// 全表 0 命中）⇒ 无专武形态可做。军衔（RANK）光环走既有 t99 通道（AgrankData.extra1="buff"
// → BuffseverData），五位各有 num1..6 行，不在本文件重复实现。
//
// 【本文件只补「原文写明、生产缺机制」的五类子句】每一类都在注释里给出 I18n 原文出处与
// 逐级数值。数值表直接从原文抄录（与 config/shinonome.go 同款做法：配表没有任何数值列，
// 原文是唯一真源）；原文可读时再做一次交叉校验，不一致只告警、不静默改值。
//

// 15003902「猫咪步伐」：
//   - 子句 A（每次攻击提高技能伤害 +5%，最多 5 层）：实现在 wave2_player_boss_20261123.go（user-authorized calibration on 2026-11-28 / JP Wiki wikiru.jp）。
//   - 子句 B（50%/50% 随机击退目标 15..20% 或推进自身 20..25%）：实现在本文件第七节（user-authorized calibration on 2026-11-28）。
//   - 五位以外的技能：本文件所有名单都是显式 ID 名单，其它技能零影响。

import (
	"log"
	"strings"

	"server/config"
	"server/skilltext"
)

// b02L05Plain 去富文本标签并去掉空白，用于原文交叉校验（不参与数值计算）。
var b02L05TagReplacer = strings.NewReplacer(
	"<color=#E8700E>", "", "</color>", "",
	"<color=#009B12>", "", "<color=#c70016>", "",
	"<color=#e49c00>", "", "<color=#207cef>", "",
)

func b02L05Plain(s string) string {
	return strings.Join(strings.Fields(b02L05TagReplacer.Replace(s)), "")
}

// b02L05ExactText 取该技能该等级的精确原文（I18n 通道；JSON lvNDesc 在五位身上多为空或无数字）。
// ok=false 表示原文未加载（例如未设 AGF_I18N_LUA）——调用方据此跳过交叉校验，不改变行为。
func b02L05ExactText(ovID, level int32) (string, bool) {
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		return "", false
	}
	return b02L05Plain(raw), true
}

// ---------------------------------------------------------------------------
// 一、15003504 / 15003703：「为全体己方目标赋予〈X〉状态」的收件人
//
// 【原文（I18n Skilloverview_lvNDesc_15003504，L1..L7）】
//
//	舞华施展自己绝妙的剑技，对全体敌方目标造成 84.8..110.2% 攻击力 + 6.4..8.3%
//	自身最大生命值的伤害；为全体己方目标赋予〈攻击力上升〉状态，持续 2 回合。
//
// 【原文（I18n Skilloverview_lvNDesc_15003703，L1..L5）】
//
//	希尔雷安跃向空中，对全体敌方目标造成 94.6..118.3% 攻击力的伤害，为全体己方目标
//	赋予〈速度上升〉状态，持续 2 回合；同时推进自身行动条 40/40/40/50/50%。
//
// 【缺口】两条都是「伤害技能（boxType=1）+ 己方全体增益」。applyActiveSkillBuffsLocked
// 的非减益分支对 boxType==1 一律回落施法者（active_buffs.go 的 t12/B3 注释），实测
// 15003504 只有施法者身上出现 40102124（攻击力上升）、15003703 只有施法者出现 40102114
// （速度上升），与原文「全体己方目标」矛盾（t248 O1-b / t265 已登记未修，本批补上）。
//
// 【收件人口径】存活同侧全体（t16AllLivingAllies，含施法者自身）——原文写「全体己方目标」，
// 施法者本身就是己方目标之一，其它「全体己方」消费者（b03KaguraS2、h2JiajiaS2）同口径。
// ---------------------------------------------------------------------------

var b02L05AllyWideBuffSkills = map[int32]map[int32]bool{
	15003504: {50999001: true}, // 〈攻击力上升〉→ BuffstateData 40102124（bsInfluence 1）
	15003703: {50999009: true}, // 〈速度上升〉→ BuffstateData 40102114（bsInfluence 9）
}

// b02L05AllyWideBuffRecipients 返回该 Desc2 条目应落的收件人（nil,false = 不改路由）。
func b02L05AllyWideBuffRecipients(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil || actor.IsDead || sp.IsDebuff {
		return nil, false
	}
	items, ok := b02L05AllyWideBuffSkills[sk.OverviewID]
	if !ok || !items[sp.ItemShowID] {
		return nil, false
	}
	if text, ok := b02L05ExactText(sk.OverviewID, sk.SkillLevel); ok {
		if !strings.Contains(text, "为全体己方目标赋予") {
			t97LogOnce("b02l05-allywide:"+itoa32(sk.OverviewID),
				"[Combat] b02L05 %d L%d 原文未见「为全体己方目标赋予」，按 fail-closed 不改收件人",
				sk.OverviewID, sk.SkillLevel)
			return nil, false
		}
	}
	allies := t16AllLivingAllies(e, actor)
	if len(allies) == 0 {
		return nil, false
	}
	return allies, true
}

// ---------------------------------------------------------------------------
// 二、15003803「烧伤 2 回合 + 防御力下降 1 回合」的持续回合
//
// 【原文（I18n Skilloverview_lvNDesc_15003803，L1..L6 逐级同句，只有伤害倍率变）】
//
//	对单体敌方目标造成 180.2..243.3% 攻击力的伤害，对目标造成〈烧伤〉状态，持续 2 回合，
//	〈防御力下降〉状态，持续 1 回合。
//
// 【缺口】该技能 lvNDesc2 = "50999202,50999803"（防御力下降在前、烧伤在后），而原文句序
// 是「烧伤 2 回合」在前、「防御力下降 1 回合」在后。通用 parseActiveDurations 按 Desc2 顺序
// 配句内「持续 N 回合」⇒ 两个状态的时长被互换（实测 15003803 L2：燃烧 50000351 只 1 回合、
// 防御力下降 40403105 却 2 回合）。觉醒版 15003804 原文写「〈烧伤〉和〈防御力下降〉状态，
// 持续 2 回合」，Desc2 顺序与句序一致 ⇒ 本来就对，不在名单内。
// ---------------------------------------------------------------------------

var b02L05StateDurationRules = map[int32]map[int32]int32{
	15003803: {
		50999803: 2, // 〈烧伤〉→ 50000351（bsInfluence 10003）
		50999202: 1, // 〈防御力下降〉→ 40403105（bsInfluence 102）
	},
}

// b02L05AdjustSpecs 在用 Desc2 顺序解析后，按原文句序改写指定状态的持续回合。
func b02L05AdjustSpecs(ovID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	rules, ok := b02L05StateDurationRules[ovID]
	if !ok || len(specs) == 0 {
		return specs
	}
	if text, ok := b02L05ExactText(ovID, level); ok {
		if !strings.Contains(text, "〈烧伤〉状态，持续2回合") || !strings.Contains(text, "〈防御力下降〉状态，持续1回合") {
			t97LogOnce("b02l05-dur:"+itoa32(ovID),
				"[Combat] b02L05 %d L%d 原文与时长表不一致，按 fail-closed 保持通用解析", ovID, level)
			return specs
		}
	}
	out := make([]ActiveBuffSpec, len(specs))
	copy(out, specs)
	for i := range out {
		if d, hit := rules[out[i].ItemShowID]; hit {
			out[i].Duration = d
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// 三、15003901「本次攻击会以克制目标的属性进行判定」
//
// 【原文（I18n Skilloverview_lvNDesc_15003901，L1..L6 逐级同句）】
//
//	对单体敌方目标造成 95.4/100.2/104.9/114.5/124/133.6% 攻击力的伤害，
//	本次攻击会以克制目标的属性进行判定。
//
// 【口径同 15009703/15009704（hero_batch02.go H2-8，同一句逐字相同的原文）】本次攻击的
// 攻击属性改为「克制目标属性的那一属性」：ElementBeats 环 1→2→3→1 ⇒ 对目标 1 用 3、
// 对 2 用 1、对 3 用 2（map 1:3, 2:1, 3:2，复用 h2CounterElement，不新造第二张表）。
// 之后的关系/倍率/偏斜全部走 element.go 既有通道（优势 ×1.10、暴击率 +15%、被克偏斜），
// 本文件只负责「按哪一属性判定」，不新增任何倍率。
// ---------------------------------------------------------------------------

var b02L05CounterElementSkills = map[int32]bool{
	15003901: true,
}

// b02L05CounterElement 返回该技能本次攻击应使用的克制属性；ok=false 表示不改。
func b02L05CounterElement(sk *CombatSkill, target *CombatFighter) (int32, bool) {
	if sk == nil || target == nil || target.IsDead || !b02L05CounterElementSkills[sk.OverviewID] {
		return 0, false
	}
	el, ok := h2CounterElement[target.Element]
	if !ok || el <= 0 {
		return 0, false
	}
	return el, true
}

// ---------------------------------------------------------------------------
// 四、15003502「七武精神」子句 A：其他己方目标受到单体攻击时推进其行动条
//
// 【原文（I18n Skilloverview_lvNDesc_15003502，maxLevel=4，2 个 lvNPassive 标记位
// 5003521x/50035220 都只有 bsInfluence，没有数值列）】
//
//	lv1「当其他己方目标受到单体攻击时，推进其行动条 5%；自身受到攻击时，推进全体己方目标行动条 10%」
//	lv2 6% / 11%    lv3 8% / 13%    lv4 10% / 15%
//
// 【本批实测结论（更正上一版误判）】这两句子句的消费状态**不同**，必须分开算：
//   - 子句 B「自身受到攻击时，推进全体己方目标行动条 M%」**已有消费者**：
//     lifecycle_text_t216_lanes.go 的 L-ATTACKED ⑤，正则
//     reT216HitAllyPush = "受到攻击时[，,]推进全体己方目标行动条\s*([\d.]+)\s*%"
//     （t12Match 读该技能该等级 I18n 原文，逐级取值，非名单）。本文件**不再实现**，
//     否则同一句会推两次（实测：加钩子前 L1 = +10%，加钩子后变 +20%）。
//   - 子句 A「当其他己方目标受到单体攻击时，推进其行动条 N%」**没有消费者**：
//     t296 的同族正则 reT296PushAllyOnAlly 只认「友军受到单体攻击时，推进其行动条」，
//     原文写的是「其他己方目标受到单体攻击时」，措辞不同 ⇒ 匹配不上（t296 文件中
//     全族正则逐个核对，无一命中）；t216 ⑤ 只管「自身受到攻击」，且是全体而非单体被击者。
//     实测：被打友军行动条增长 0%（本批修复前）。
//
// 【子句 A 的作用域】
//   - 限定「单体攻击」（原文逐字）：本次施放的目标数必须为 1（targetCount==1）；
//   - 受益人 = 被打的那名友军（不含持有者自己，原文「其他己方目标」）。
//
// 【时点】与 t296 受击族同点（engine_skill.go 真实命中的受击块），不新开时序；
// 【次数】原文没有「每回合 1 次」类限制 ⇒ 不去重。
// ---------------------------------------------------------------------------

const b02L05Bushido int32 = 15003502

// 子句 A 逐级百分比（I18n Skilloverview_lvNDesc_15003502：lv1..lv4 = 5/6/8/10）。
var b02L05BushidoAlly = [4]float64{5, 6, 8, 10}

// b02L05BushidoAllyPushOnAttackedLocked 是 15003502 子句 A 的消费者。
func (e *CombatEngine) b02L05BushidoAllyPushOnAttackedLocked(victim, attacker *CombatFighter, targetCount int) {
	if e == nil || e.passivesDisabled || victim == nil || attacker == nil || targetCount != 1 {
		return
	}
	if victim.IsDead || attacker.IsDead || victim.Side == attacker.Side {
		return
	}
	team := e.teamForSideLocked(victim.Side)
	for _, pos := range combatPositions() {
		holder := team[pos]
		if holder == nil || holder.IsDead || holder == victim {
			continue
		}
		hs := t12SkillByOverview(holder, b02L05Bushido)
		if hs == nil {
			continue
		}
		lv := hs.SkillLevel
		if lv < 1 || lv > int32(len(b02L05BushidoAlly)) {
			continue
		}
		if pct := b02L05BushidoAlly[lv-1]; pct > 0 {
			e.addProceedingLocked(victim, float32(pct)/100.0)
		}
	}
}

// ---------------------------------------------------------------------------
// 五、15003701「当目标处于〈速度下降〉状态时，延长自身增益状态 1 回合」
//
// 【原文（I18n Skilloverview_lvNDesc_15003701，L1..L5，延长回合数恒 1）】
//
//	希尔雷安展现出超高的射术，对单体敌方目标造成 85.9/90.2/98.7/107.3/120.2% 攻击力的伤害；
//	当目标处于〈速度下降〉状态时，延长自身增益状态 1 回合。
//
// 【缺口】全仓「延长…增益状态」的消费者只有 b03KaguraS2（全体己方、无条件）与
// t47KillExtendGainLocked（击杀族），没有「条件 = 目标带速度下降、受益人 = 自身」这一支
// ⇒ 该子句生产上从未生效（实测：目标带 21000031 速度下降时自身 40102124 的 Duration 不变）。
//
// 【口径】
//   - 条件：本次施放命中的主目标（res.TargetHits 里非治疗、异侧）身上有 bsInfluence==109
//     的状态（BuffstateData 21000031「速度下降」的 Influence；配表里速度下降族都用 109）。
//   - 收益：施法者自己身上的「增益」= bsType==1 或护盾族（与 b03KaguraS2ExtendGainsLocked
//     同一并集）；次数型（Uses>0）不加回合、常驻（Duration<=0）不把 0 改成 1。
//   - 回合数 1 来自原文（五级同值），不做等级推导。
// ---------------------------------------------------------------------------

const (
	b02L05HayateS1           int32 = 15003701
	b02L05SpeedDownInfluence int32 = 109
	b02L05HayateExtendTurns  int32 = 1
)

// b02L05HayateS1ExtendLocked 在本次施放命中后，按原文条件延长施法者自身的增益回合。
func (e *CombatEngine) b02L05HayateS1ExtendLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) int {
	if e == nil || actor == nil || sk == nil || res == nil {
		return 0
	}
	if sk.OverviewID != b02L05HayateS1 || actor.IsDead || e.passivesDisabled {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	cond := false
	for _, h := range res.TargetHits {
		if h.Side == actor.Side || h.DmgType == 5 {
			continue
		}
		tf := e.teamForSideLocked(h.Side)[h.PosIndex]
		if tf == nil || tf.IsDead {
			continue
		}
		if e.hasBuffInfluenceLocked(tf, b02L05SpeedDownInfluence, true) {
			cond = true
			break
		}
	}
	if !cond {
		return 0
	}
	extended := 0
	for _, b := range actor.Buffs {
		if b == nil || b.Uses > 0 || b.Duration <= 0 {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil {
			continue
		}
		if st.Type != 1 && !isShieldBuffState(b.StateID) {
			continue
		}
		b.Duration += b02L05HayateExtendTurns
		extended++
	}
	if extended > 0 {
		log.Printf("[Combat] b02L05 15003701 延长自身增益 battleId=%d side=%s pos=%d lv=%d 条数=%d",
			e.BattleID, actor.Side, actor.Position, sk.SkillLevel, extended)
	}
	return extended
}

// ---------------------------------------------------------------------------
// 六、15003903 / 15003904「目标每损失 1% 生命值，伤害提高 X%」
//
// 【原文（I18n Skilloverview_lvNDesc_15003903，L1..L6）】
//
//	凯蒂利用灵巧的身姿对敌人发动攻击，对单体敌方目标造成 159/167/174.9/174.9/190.8/214.7%
//	攻击力的伤害，目标每损失 1% 生命值，伤害提高 0.2%。
//
// 【原文（15003904 觉醒版，L1..L6 同句）】同一句，只有增伤为 0.5%（觉醒强化）。
//
// 【缺口】B 类「目标生命值」混合项的生产消费者 target_hp_mix_t103 只吃「A% 攻击力 + B%
// 目标(最大/已损失/当前)生命值」这种**加法基量**写法；本族是「每损失 1% → 伤害提高 X%」的
// **乘区**写法，全仓没有消费者（实测 15003903 L1：目标满血 1325、目标半血仍 1325，
// 0.2% 完全没生效；15003904 与 15003903 同值，觉醒的 0.5% 也没生效）。
//
// 【口径（实现口径，非原版证明）】
//   - 基数取目标**已损失生命比例**：lost% = (EffectiveMaxHP - HP) / EffectiveMaxHP × 100，
//     与 target_hp_mix 的「目标已损失生命值 = EffectiveMaxHP - HP」同基量（原版是否走
//     「有效最大生命」未知，登记为 U）。
//   - 乘区 = 1 + lost% × X% / 100（X = 0.2 / 0.5）。原文没有封顶（「最多」类词），故不封顶。
//   - 只在伤害侧生效；治疗/无目标不动。
// ---------------------------------------------------------------------------

var b02L05TargetLostHPPct = map[int32]float64{
	15003903: 0.2, // 「目标每损失 1% 生命值，伤害提高 0.2%」
	15003904: 0.5, // 觉醒版 0.5%
}

// b02L05TargetLostHPMul 返回该技能的「目标已损失生命」伤害乘区（>=1）。
func b02L05TargetLostHPMul(target *CombatFighter, sk *CombatSkill) (float64, bool) {
	if target == nil || sk == nil || target.IsDead {
		return 0, false
	}
	per, ok := b02L05TargetLostHPPct[sk.OverviewID]
	if !ok || per <= 0 {
		return 0, false
	}
	maxHP := int32(target.EffectiveMaxHP())
	if maxHP <= 0 {
		return 0, false
	}
	lost := float64(maxHP-target.HP) / float64(maxHP) * 100.0
	if lost <= 0 {
		return 0, false
	}
	if lost > 100 {
		lost = 100
	}
	return 1.0 + lost*per/100.0, true
}

// ---------------------------------------------------------------------------
// 七、15003902「猫咪步伐」子句 B（user-authorized calibration on 2026-11-28）
//
// 【原文（I18n Skilloverview_lvNDesc_15003902，L1..L6；`work/device_lua_all/I18nData_Xls.lua` 22785-22790）】
//
//	lv1 「每次攻击都会提高凯蒂的技能伤害，最多叠加 5 次；凯蒂的攻击会随机击退目标行动条 15%
//	     或推进自身行动条 20%。」
//	lv2..lv6 逐级 +1%：击退 16/17/18/19/20%，推进 21/22/23/24/25%。
//	（配表交叉证据：skillUpgradeDescription 五条均为「行动条变化量增加 1%」。）
//
// 【定标口径（2026-11-28 用户授权）】
//   - 均匀 50% / 50% 二选一（rollUniformIndexLocked(actor, 2, SkillFWRollAxisTrigger, ...)）：
//     * Roll 0：击退主目标行动条 15/16/17/18/19/20%（受目标抵抗与偏斜/免疫门控；主目标 nil/死亡/偏斜时跳过）；
//     * Roll 1：推进自身行动条 20/21/22/23/24/25%（经 part02AddPostActionSelfGaugeLocked 延迟至施放末归零后落地）。
//   - 触发门槛：非被动攻击技能（BoxType==1）且有实际命中目标；e.passivesDisabled 或凯蒂被动被封印（5114）时跳过。
// ---------------------------------------------------------------------------

// User-authorized calibration on 2026-11-28: Katie 15003902 Lv1..6 pushback/self-push values & uniform 50/50 split.
var (
	b02L05KatiePushbackPct  = [6]float32{0.15, 0.16, 0.17, 0.18, 0.19, 0.20}
	b02L05KatieSelfPermille = [6]int64{200, 210, 220, 230, 240, 250}
)

var b02L05KatieStepRollForTest func() (int32, bool)

// SetKatieStepRollForTest overrides the 50/50 uniform branch roll of 15003902 in tests.
func SetKatieStepRollForTest(fn func() (int32, bool)) func() {
	prev := b02L05KatieStepRollForTest
	b02L05KatieStepRollForTest = fn
	return func() { b02L05KatieStepRollForTest = prev }
}

func b02L05KatiePrimaryTargetLocked(e *CombatEngine, actor *CombatFighter, targets []*CombatFighter, res *SkillExecutionResult) *CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	if res != nil {
		for _, h := range res.TargetHits {
			if h.MainTarget && h.Side != actor.Side {
				if tf := e.teamForSideLocked(h.Side)[h.PosIndex]; tf != nil {
					return tf
				}
			}
		}
	}
	for _, t := range targets {
		if t != nil && t.Side != actor.Side {
			return t
		}
	}
	return nil
}

func b02L05KatieTargetDeflectedOrDodgedLocked(e *CombatEngine, target *CombatFighter, res *SkillExecutionResult) bool {
	if target == nil {
		return true
	}
	if t216MeiDeflected(res, target) {
		return true
	}
	if e != nil && e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
		for _, hf := range e.skillFWLive.currentResult.HitFacts {
			if hf.Target == target.skillFWActor && (hf.Deflected || hf.Dodged) {
				return true
			}
		}
	}
	return false
}

// b02L05KatieStepPostCastLocked executes Clause B of 15003902 after Katie's attack.
func (e *CombatEngine) b02L05KatieStepPostCastLocked(actor *CombatFighter, castSk, passiveSk *CombatSkill, targets []*CombatFighter, isExtraAction bool, res *SkillExecutionResult) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || castSk.IsPassive || castSk.BoxType != 1 || passiveSk == nil {
		return
	}
	if e.fighterHasPassiveLockLocked(actor) {
		return
	}
	if res == nil || len(res.TargetHits) == 0 {
		return
	}
	lv := passiveSk.SkillLevel
	if lv < 1 || lv > 6 {
		return
	}
	idx := int(lv - 1)
	rollIdx := int32(-1)
	if b02L05KatieStepRollForTest != nil {
		if v, handled := b02L05KatieStepRollForTest(); handled {
			rollIdx = v
		}
	}
	if rollIdx < 0 {
		rollIdx = e.rollUniformIndexLocked(actor, 2, SkillFWRollAxisTrigger, "b02L05:15003902:step", "b02L05:15003902", 0)
	}
	if rollIdx == 0 {
		target := b02L05KatiePrimaryTargetLocked(e, actor, targets, res)
		if target == nil || target.IsDead || target.Side == actor.Side || b02L05KatieTargetDeflectedOrDodgedLocked(e, target, res) {
			return
		}
		if e.stateResistBlockLocked(actor, target, resistGateSpec{Probability: 100, LegacyHostile: true}, "b02L05:15003902:knockback", 0) != resistNotBlocked {
			e.queueBuffEffectLocked(buffEffectWire{Side: string(target.Side), Pos: target.Position, EffectID: PseudoBuffEffectResist})
			return
		}
		e.addProceedingLocked(target, -b02L05KatiePushbackPct[idx])
		return
	}
	part02AddPostActionSelfGaugeLocked(e, actor, b02L05KatieSelfPermille[idx], isExtraAction)
}
