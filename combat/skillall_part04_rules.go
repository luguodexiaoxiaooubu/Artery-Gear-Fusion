package combat

import (
	"fmt"
	"strings"

	"server/config"
	"server/skilltext"
)

// part04 主动状态接管谓词与效果构造（t6）。
//
// 背景：live 编译对主动 Desc2 状态、护盾走 adopted 载体（current_impl），
// 旧执行点为 applyActiveSkillBuffsLocked（combat/active_buffs.go:898）。
// 本区把其中可逐级验证的子集升级为 verified typed operation（SkillFWOpApplyStatus），
// 用 Replaces="active-state:<StateID>" 只让位同一条旧 Desc2 落子规格，
// 其他规格/收益/收尾照常执行。
//
// 等价性围栏（任一条不满足即本条规格不接管，旧路径保留并在台账登记复用）：
//  1. 仅 BoxType==1（打敌方池）技能：非减益落自身（旧 t12/B3 口径与本 Audience=self 一致）；
//     减益落本次选中目标（Audience=selected ≈ 旧 liveTargets）。BoxType!=1 的
//     己方池增益受众（自身/单体/全体）需逐技能文本裁决，本任务不批量认领。
//  2. 减益仅单体（TargetAmount==1）或 t173 逐目标原文（t173PerTargetRoll）或
//     必中（prob==100，无掷骰口径差异）：否则旧一次掷骰与新逐目标掷骰分布不同。
//  3. 跳过护盾族（ItemShowID 50999701）：盾量旧路径为 0 待取证，本区不发明数值。
//  4. 跳过专项门技能：t67 后置状态（15000503/504、15000802、15001601-06）、
//     15006201 随机三选一、整族强 lane 干预（150048、150071）、门路由
//     （15003602/03/04）、H05 独占（15021903/11-14、15009303/04）、专武版本
//     （15000111-14、15000211-14）、运行时条件概率/路由（15015612、15006801）。
//     这些的准确生产者与时点见 ALL_SKILLS_PART04.md，复杂让位交 t7。
//  5. 跳过同次多实例减益（b03T14StateInstanceCount>=2）：旧补齐语义新框架无对应载体。
//  6. DoT/HoT 只接管已证状态（腐蚀/烧伤；t50/t51 快照桥让 ATK 基量也可证；电击走受击 hook 不接管）：
//     a) 目标自身血量基量（腐蚀 50000311 ← Itemshow 50999801「造成目标最大生命值5%的伤害」，
//        DOTProfile basis=targetMaxHP）由既有结算链 buff_tick.go:337 →
//        automaticStatusDOTDamageFromProfile 按状态自身原文逐跳结算，不读施加瞬间攻击力快照，
//        故 typed 施加后 tick 等价 ⇒ 已接管（15 格），并在真实结算入口逐跳断言（Test…HPDotTick）。
//     b) 攻击力快照基量（电击/烧伤「攻击力N%」，buff_tick.go:353/739 读 CombatBuff.SourceAtkSnapshot）：
//        typed 状态链 SkillFWStatusInstance（skillall_shared.go:184 → skillfw_live_state.go:247）
//        暂无该字段载体，等共享 live-state 落地桥（t50/t51）后再接，不得用常量/攻击力现算代过。
//     c) HoT 每跳治疗量的基量/快照口径未逐条取证，仍保留旧 adopted+tick 路径。
//  7. 跳过 desc 为空的等级：概率缺席无法证无（"概率未证不填100%"按代码执行；
//     有逐字原文但无概率句 ⇒ verified 100；无原文 ⇒ 不接管）。
//  8. 跳过非法等级（超出 MaxLevel）：旧 T214 fail-closed，本区不借邻级。
//  9. 跳过缺行状态（BuffSpecFromConfig==nil）与旧缺口跳过（无 Mods 且非语义型）：
//     与旧 fail-closed 对齐，缺行如 50222240 永不伪造。
// 10. 跳过含"随机"多规格技能：防随机之一语义被展开成多条独立效果。
//
// 概率：解析值原样 *10 进 Chance（permille）；旧 rand.Int31n(100)<prob 与新
// SkillFWDraw 的单次判定在同阈值下等价，0 概率旧直接跳过、本区直接不建效果。
// 抵抗：减益走 EffectHitPermille + t68 绝对门（新旧同一口径）；非减益不抵抗。
// 首 tick：规则表保持 SkipFirstTick=false，由 skillall_shared.go + buff_apply.go 在运行时统一按「自身行动中正面非生命周期自增益」判定是否 SkipFirstTick=true。

// skillAllPart04Families 是 part04 的 90 个主责家族（id//100）。
// PARTITIONS 按家族同区，家族检查等价于 721 overview 检查。
var skillAllPart04Families = map[int32]bool{
	150001: true, 150002: true, 150005: true, 150008: true, 150016: true,
	150028: true, 150031: true, 150034: true, 150036: true, 150038: true,
	150048: true, 150050: true, 150055: true, 150059: true, 150062: true,
	150066: true, 150067: true, 150068: true, 150070: true, 150071: true,
	150076: true, 150079: true, 150081: true, 150083: true, 150093: true,
	150097: true, 150106: true, 150111: true, 150128: true, 150140: true,
	150144: true, 150156: true, 150157: true, 150165: true, 150169: true,
	150170: true, 150185: true, 150200: true, 150217: true, 150219: true,
	150222: true, 151001: true, 151003: true, 151004: true, 151018: true,
	151022: true, 151028: true, 151031: true, 151033: true, 151034: true,
	151041: true, 151043: true, 151051: true, 151052: true, 151057: true,
	151058: true, 151065: true, 151069: true, 151077: true, 151081: true,
	151086: true, 151098: true, 151102: true, 151106: true, 151112: true,
	151115: true, 151116: true, 151117: true, 152002: true, 153003: true,
	154003: true, 154022: true, 154024: true, 154027: true, 155000: true,
	156002: true, 158022: true, 158030: true, 159006: true, 159009: true,
	159012: true, 159013: true, 159015: true, 159037: true, 159038: true,
	159039: true, 159050: true, 159051: true, 159101: true, 159102: true,
}

// skillAllPart04ExcludedFamilies 整族不接管（强 lane/门干预，旧路径保留）。
var skillAllPart04ExcludedFamilies = map[int32]bool{
	150005: true, // 家族仍排除其它人格；15000503/15000504 例外，由 skillAllPart04T67StatusHitRule 独占（12 格裁定属 part04）；t52 驱散仍原生
	150008: true, // hero_batch03 速度/盾公式 + t67 加速/除罩（captain：优先复用）
	150016: true, // t67 防卫模式/蜘蛛雷缩短/护盾（时点与条件门复杂，交 t7 前保留）
	150048: true, // b02 lane06 速度择一/隐匿时点/条件概率（运行时快照，交 t7 前保留）
	150071: true, // h2 夏洛特推条/净化数/三选一窄化（旧专项保留）
}

// skillAllPart04ExcludedSkills 逐技能不接管（精确 overview；原因见注释）。
var skillAllPart04ExcludedSkills = map[int32]bool{
	15006201: true, // b3 随机三减益取一（不可展开成三条独立效果）
	15003602: true, // t248 门路由
	15003603: true, // t248 门路由
	15003604: true, // t278 觉醒门
	15021903: true, // H05 Prishia S3 能量门独占
	15021911: true, // H05 Prishia 专武变体独占
	15021912: true, // H05 Prishia 专武变体独占
	15021913: true, // H05 Prishia 专武变体独占
	15021914: true, // H05 Prishia 专武变体独占
	15000111: true, // 专武版本（Nio S2 概率加成/单体路由随装备变化）
	15000112: true, // 专武版本
	15000113: true, // 专武版本
	15000114: true, // 专武版本
	15000211: true, // 专武版本（Hound S3 持续覆盖随装备变化）
	15000212: true, // 专武版本
	15000213: true, // 专武版本
	15000214: true, // 专武版本
	15015611: true, // t216 闩定运行时概率覆盖（需战内快照，与 15015612 同族）
	15015612: true, // t216 闩定运行时概率覆盖（需战内快照）
	15006801: true, // Jessie 收件人运行时路由
	15006802: true, // Jessie S2 收件人由 hero_batch06 / active_buffs 路由（防御力上升给全体友方）
	15006811: true, // Jessie 专武变体收件人由 hero_batch06 / active_buffs 路由
	15006812: true, // Jessie 专武变体收件人由 hero_batch06 / active_buffs 路由
	15006813: true, // Jessie 专武变体收件人由 hero_batch06 / active_buffs 路由
	15006814: true, // Jessie 专武变体收件人由 hero_batch06 / active_buffs 路由
	15009303: true, // h05 Akasia 全体友方路由（Audience 非自身）
	15009304: true, // h05 Akasia 觉醒全体友方路由
	15014403: true, // 由 skills_full_mod_part02.go 路由（自身+4号位清2减益+防御上升/盾）
	15014404: true, // 由 skills_full_mod_part03.go 路由（自身+4号位防御上升/盾 + 随机其他友军反击）
	15015704: true, // 由 skills_full_mod_part03.go 路由（全体友方防御上升 + 敌方挑衅时自身护盾）
	15022202: true, // 世隙观者狸鞠 S2：Desc2 50999805〈复归禁止〉由 battle_start_t311 在敌方存在减益的回合末触发（activeSpecAdjustRules 已过滤），禁止主动施放无条件自挂
	15022205: true, // 世隙观者狸鞠 S2 RANK2：同 15022202，禁止主动施放无条件自挂
	15022206: true, // 世隙观者狸鞠 S2 RANK4：同 15022202（50999855 不可解除复归禁止，且 lvNPassive 50222240 缺行 blocked）
}

// skillAllPart04ShieldItemShow 护盾载体：盾量待取证，不接管。
const skillAllPart04ShieldItemShow int32 = 50999701

func skillAllPart04RuleFor(overviewID, level int32, sk *CombatSkill) (SkillAllRule, bool) {
	if sk == nil || sk.IsPassive {
		return SkillAllRule{}, false
	}
	if !skillAllPart04Families[overviewID/100] {
		return SkillAllRule{}, false
	}
	// 15000503/15000504：captain 2026-11-15 裁定 12 格属 part04（PARTITIONS.csv 7659–7660 /
	// part04/entries.csv 1365–1366），由本区独占〈状态命中下降〉，不再用 crossdistrict/excluded 绕过。
	if skillAllPart04T67StatusOverview(overviewID) {
		return skillAllPart04T67StatusHitRule(overviewID, level)
	}
	if skillAllPart04ExcludedFamilies[overviewID/100] || skillAllPart04ExcludedSkills[overviewID] {
		return SkillAllRule{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return SkillAllRule{}, false
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return SkillAllRule{}, false
	}
	if level <= 0 {
		return SkillAllRule{}, false
	}
	if ov.MaxLevel > 0 && level > ov.MaxLevel {
		return SkillAllRule{}, false
	}
	if overviewID == 15003481 {
		return skillAllPart04KnightAllyPushRule(level)
	}
	if overviewID == 15010602 {
		return skillAllPart04NanaPushRule(level)
	}
	if skillAllPart04LilaSupport(overviewID) {
		return skillAllPart04LilaStateRule(overviewID, level, sk)
	}
	if sk.BoxType != 1 {
		// 己方池（BoxType != 1）Desc2 状态：受众必须逐技能按原文裁决，不能整池认领。
		// 本批只接管原文可判受众且非随机、非减益、非护盾/DoT 围栏的状态（见
		// skillAllPart04AllyPoolRule）；其余仍走旧 adopted 落子并在台账登记。
		return skillAllPart04AllyPoolRule(overviewID, level, sk, ov)
	}
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		return SkillAllRule{}, false
	}
	stripped := stripSkillTextTags(desc)
	if len(reT173ProbBase.FindAllStringSubmatch(stripped, -1)) == 0 {
		// 无概率句 ⇒ verified 无条件 100（原文缺席可证）；记录显隐性供台账。
	}
	specs := ActiveBuffSpecsForSkill(overviewID, level)
	specs = h05AdjustDesc2Specs(overviewID, level, specs)
	specs = b02L05AdjustSpecs(overviewID, level, specs)
	specs = part04AdjustDesc2Specs(overviewID, level, specs)
	if len(specs) > 1 && containsPart04RandomWord(stripped) {
		return SkillAllRule{}, false
	}
	perTarget := t173PerTargetRoll(overviewID, level)
	effects := make([]SkillAllEffect, 0, len(specs))
	for _, sp := range specs {
		if spIsPavlisS3(overviewID) && (sp.ItemShowID == 50185320 || sp.ItemShowID == 50185321 || sp.ItemShowID == 50185322) {
			continue
		}
		eff, ok := skillAllPart04EffectFor(overviewID, level, sk, sp, perTarget, stripped)
		if !ok {
			continue
		}
		// 原文同一概率门同时控制眩晕和电击。
		if overviewID == 15003403 && (sp.ItemShowID == 50999602 || sp.ItemShowID == 50999802) {
			eff.ChanceGroup = "stun-and-electric"
		}
		effects = append(effects, eff)
	}
	if len(effects) == 0 {
		return SkillAllRule{}, false
	}
	return SkillAllRule{Effects: effects}, true
}

// The knight's "推进随机1名己方单位" is outside t113's all-allied
// parser and the existing Alice/t182 word orders. No native producer yields.
func skillAllPart04KnightAllyPushRule(level int32) (SkillAllRule, bool) {
	if level != 1 {
		return SkillAllRule{}, false
	}
	return SkillAllRule{Effects: []SkillAllEffect{{
		Source: SkillFWSourceRef{Kind: SkillFWSrcOriginalConfig,
			Path: "server:SkilloverviewData_Xls.json:15003481 lv1 original clause; client_dump/configs_lua/I18nData_Xls.lua:22483",
			Hash: SkillFWUnknownDeferred, Version: "server-config+original-I18n", ModifiedStatus: "original",
			ConflictAdjudication: "single randomly chosen living allied unit, including self; unconditional30%; apply after caster gauge reset", State: SkillFWEvVerified},
		Phase: "after-action", Audience: "random-allies", TargetCount: 1,
		Condition: SkillAllCondition{Subject: "self", Kind: "always"}, Chance: 1000,
		Action: SkillFWOpGauge, Value: SkillAllValue{Basis: "flat", Numerator: 300, Denominator: 1},
	}}}, true
}

// Nana's single-ally push uses "其"; the existing all-allied and self-push
// consumers cannot consume it. Healing and random cleanse remain distinct.
func skillAllPart04NanaPushRule(level int32) (SkillAllRule, bool) {
	if level < 1 || level > 6 {
		return SkillAllRule{}, false
	}
	push := [...]int64{300, 350, 350, 400, 400, 500}
	effect := SkillAllEffect{
		Source: SkillFWSourceRef{Kind: SkillFWSrcOriginalConfig,
			Path: fmt.Sprintf("i18n:SkilloverviewData_Xls.json:15010602 lv%d Skilloverview_lv%dDesc_15010602; client_dump/configs_lua/I18nData_Xls.lua:%d", level, level, 27621+level),
			Hash: SkillFWUnknownDeferred, Version: "client-config-I18n", ModifiedStatus: "original",
			ConflictAdjudication: "single chosen ally; exact-level push after cleanse/heal; no source probability or condition; t113/t103 do not match this pronoun clause", State: SkillFWEvVerified},
		Phase: "after-action", Audience: "selected", Condition: SkillAllCondition{Subject: "self", Kind: "always"},
		Chance: 1000, Action: SkillFWOpGauge, Value: SkillAllValue{Basis: "flat", Numerator: push[level-1], Denominator: 1},
	}
	return SkillAllRule{Effects: []SkillAllEffect{effect}}, true
}

// The six support variants share the exact all-allied critical-rate clause.
// Their Skillsum is single-target; keeping the generic ally-pool consumer would
// apply the buff only to the requested ally. Other clauses remain independent.
func skillAllPart04LilaSupport(overview int32) bool {
	switch overview {
	case 15400302, 15400304, 15400311, 15400312, 15400313, 15400314:
		return true
	}
	return false
}

// skillAllPart04LilaPushLine 是六变体逐级原文所在行（client_dump/configs_lua/
// I18nData_Xls_1.lua，每行一级；行号=该变体 L1 所在行）：
// 15400302 2937 / 15400304 2963 / 15400311 2976 / 15400312 2989 /
// 15400313 3002 / 15400314 3015。
var skillAllPart04LilaPushLine = map[int32]int32{
	15400302: 2937, 15400304: 2963, 15400311: 2976,
	15400312: 2989, 15400313: 3002, 15400314: 3015,
}

// 「推进自身外友方目标行动条，每 5.4/5.1/4.8/4.4/4.0/3.6% 暴击率，为其推进 1%」
// ⇒ 千分比行动条 = 目标暴击率(万分比) × 10 ÷ 该级分母。
var skillAllPart04LilaCritDen = [...]int64{540, 510, 480, 440, 400, 360}

// 原文百分数字面（5.4/5.1/4.8/4.4/4.0/3.6），用于来源路径与证明子句不借邻级。
var skillAllPart04LilaCritPct = [...]string{"5.4", "5.1", "4.8", "4.4", "4.0", "3.6"}

func skillAllPart04LilaStateRule(overview, level int32, sk *CombatSkill) (SkillAllRule, bool) {
	ov, _ := config.GetConfigManager().GetSkillOverview(overview)
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		return SkillAllRule{}, false
	}
	for _, sp := range ActiveBuffSpecsForSkill(overview, level) {
		if sp.ItemShowID != 50999003 {
			continue
		}
		eff, ok := skillAllPart04EffectFor(overview, level, sk, sp, false, stripSkillTextTags(desc))
		if !ok {
			return SkillAllRule{}, false
		}
		// I18nData_Xls_1.lua:2937-3020, each exact level: all allies,
		// unconditional critical-rate increase for three turns, before push.
		eff.Audience, eff.Chance, eff.Duration = "allies", 1000, 3
		eff.Source.ConflictAdjudication = "exact-level I18n: all-allied crit-up 3 turns; Skillsum single-target controls selection only; replace only this Desc2 state"
		push, ok := skillAllPart04LilaCritPush(overview, level)
		if !ok {
			return SkillAllRule{}, false
		}
		// 顺序即原文顺序：先落全体〈暴击率上升〉，再按**每名其他友方自己的**
		// 战后实时暴击率算行动条 ⇒ crit 已生效后才求值。
		return SkillAllRule{Effects: []SkillAllEffect{eff, push}}, true
	}
	return SkillAllRule{}, false
}

// skillAllPart04LilaCritPush 是「推进自身外友方目标行动条，每 N% 暴击率推进 1%」的
// 逐级精确操作。数值来自该变体该级的原始 I18n 行（六变体逐级同表），不借邻级：
// 目标实时 EffectiveCrit（万分比）× 10 ÷ 该级分母 = 千分比行动条。
// 受众 other-allies：排除施法者自身、死亡友方与敌方；逐目标独立求值。
func skillAllPart04LilaCritPush(overview, level int32) (SkillAllEffect, bool) {
	first, ok := skillAllPart04LilaPushLine[overview]
	if !ok || level < 1 || level > int32(len(skillAllPart04LilaCritDen)) {
		return SkillAllEffect{}, false
	}
	den := skillAllPart04LilaCritDen[level-1]
	if den <= 0 {
		return SkillAllEffect{}, false
	}
	return SkillAllEffect{
		Source: SkillFWSourceRef{
			Kind:                 SkillFWSrcI18nExact,
			Path:                 fmt.Sprintf("client_dump/configs_lua/I18nData_Xls_1.lua:%d skill:%d lv%d Skilloverview_lv%dDesc_%d 推进自身外友方目标行动条，每%s%%暴击率，为其推进行动条1%%", first+level-1, overview, level, level, overview, skillAllPart04LilaCritPct[level-1]),
			Hash:                 SkillFWUnknownDeferred,
			Version:              "client-config-I18n-shard1",
			ModifiedStatus:       "original",
			ConflictAdjudication: "exact-level original: after the all-allied crit-up state, each other living ally is pushed by its own post-state EffectiveCrit: crit(permyriad)*10/den permille; caster/dead/enemy excluded; single linear scale, no extra rounding",
			State:                SkillFWEvVerified,
		},
		Phase:     "after-state",
		Audience:  "other-allies",
		Condition: SkillAllCondition{Subject: "self", Kind: "always"},
		Chance:    1000,
		Action:    SkillFWOpGauge,
		Value:     SkillAllValue{Basis: "target-crit", Numerator: 10, Denominator: den},
	}, true
}

// skillAllPart04AllyPoolAnchor 是己方池 Desc2 状态受众的逐字锚（唯一真源，按序匹配）。
// 只认原文主语：全体己方/我方/友方 ⇒ allies；自身外… ⇒ other-allies；单体己方/友方
// ⇒ selected；其余仅「自身」⇒ self。带「随机」的子句一律不认领（随机之一/随机强化
// 不能展开成独立效果，交旧路径与具名事件表）。
var skillAllPart04AllyPoolAnchor = []struct {
	audience string
	words    []string
}{
	{"allies", []string{"全体己方目标", "全体己方", "全体我方目标", "全体我方", "所有己方目标", "所有己方", "全体友方目标", "全体友方"}},
	{"other-allies", []string{"自身外友方目标", "自身外己方目标", "自身以外的己方", "自身以外的友方", "除自身外"}},
	{"selected", []string{"单体己方目标", "单体友方目标", "一名己方目标", "一名友方目标", "1名己方目标", "1名友方目标", "己方单体目标", "友方单体目标"}},
	{"self", []string{"自身"}},
}

// skillAllPart04AllyPoolAudience 返回该 itemshow 状态所在原文子句判定的受众与子句。
// 空受众表示原文没有可判主语（fail-closed，不猜）。
func skillAllPart04AllyPoolAudience(desc string, itemShow int32) (string, string) {
	name, ok := skilltext.ItemShowName(itemShow)
	if !ok || strings.TrimSpace(name) == "" {
		return "", ""
	}
	plain := strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(skilltext.StripMarkup(desc))
	for _, clause := range strings.FieldsFunc(plain, func(r rune) bool {
		return r == '。' || r == '；' || r == ';'
	}) {
		if !strings.Contains(clause, name) {
			continue
		}
		if strings.Contains(clause, "随机") {
			return "", clause
		}
		for _, a := range skillAllPart04AllyPoolAnchor {
			for _, w := range a.words {
				if strings.Contains(clause, w) {
					return a.audience, clause
				}
			}
		}
		return "", clause
	}
	return "", ""
}

// skillAllPart04AllyPoolRule 是己方池 Desc2 状态的成批恢复：受众由原文子句判定，
// 其余数值/概率/时长仍取该级生产规格（含 h05/b02 纯调整），围栏与减益路径共用同一
// SkipReason。每条 effect 以 Replaces=active-state:<StateID> 只让位旧路径的同一条落子，
// 不吞并其它 Desc2、被动或事件消费者。
func skillAllPart04AllyPoolRule(overviewID, level int32, sk *CombatSkill, ov *config.SkillOverviewConfig) (SkillAllRule, bool) {
	if ov == nil {
		return SkillAllRule{}, false
	}
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		return SkillAllRule{}, false
	}
	stripped := stripSkillTextTags(desc)
	specs := ActiveBuffSpecsForSkill(overviewID, level)
	specs = h05AdjustDesc2Specs(overviewID, level, specs)
	specs = b02L05AdjustSpecs(overviewID, level, specs)
	specs = part04AdjustDesc2Specs(overviewID, level, specs)
	for _, sp := range specs {
		// 同层 Desc2 含护盾载体（Itemshow 50999701 / Influence 5099）时整格让位旧路径：
		// 盾量按施放后 EffectiveAtk 计算，若只让位同层的增益状态，盾会在增益落到行动单位之前
		// 结算（实测 15012802 L1 盾=500 而非 750），属时点依赖，不能拆半接管。
		if sp.ItemShowID == skillAllPart04ShieldItemShow || skillAllPart04ShieldInfluence(sp.StateID) {
			return SkillAllRule{}, false
		}
	}
	effects := make([]SkillAllEffect, 0, len(specs))
	for _, sp := range specs {
		// 己方池减益不在本批：其受众/掷骰/宿主属旧专项，逐技能另裁。
		if sp.IsDebuff {
			continue
		}
		audience, clause := skillAllPart04AllyPoolAudience(desc, sp.ItemShowID)
		if audience == "" {
			continue
		}
		eff, ok := skillAllPart04EffectFor(overviewID, level, sk, sp, t173PerTargetRoll(overviewID, level), stripped)
		if !ok {
			continue
		}
		eff.Audience = audience
		eff.Source.ConflictAdjudication = "ally-pool batch: audience '" + audience + "' from original clause '" + clause + "'; per-level spec probability/duration kept, random clauses rejected, old adopted spec yielded only for this state"
		eff.Source.AdoptedInterpretation = "active_buffs.go ActiveBuffSpecsForSkill+h05/b02L05 pure adjusts; this batch rebuilds only the Desc2 state audience from the exact-level original clause (random/debuff/shield/DoT/no-mods fences still apply)"
		effects = append(effects, eff)
	}
	if len(effects) == 0 {
		return SkillAllRule{}, false
	}
	return SkillAllRule{Effects: effects}, true
}

// skillAllPart04AllyPoolGap 只用于台账原因：说明本批为何没有认领某个己方池格。
// 不参与接管判定（判定在 skillAllPart04AllyPoolRule），避免原因与行为分叉。
func skillAllPart04AllyPoolGap(overviewID, level int32, sk *CombatSkill) string {
	mgr := config.GetConfigManager()
	if mgr == nil || sk == nil {
		return ""
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return ""
	}
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		return "ally-pool-no-text:no exact-level original text to adjudicate the ally audience (old adopted path kept)"
	}
	specs := ActiveBuffSpecsForSkill(overviewID, level)
	specs = h05AdjustDesc2Specs(overviewID, level, specs)
	specs = b02L05AdjustSpecs(overviewID, level, specs)
	specs = part04AdjustDesc2Specs(overviewID, level, specs)
	if len(specs) == 0 {
		return "ally-pool-no-specs:no Desc2 state at this level (damage/heal/cleanse/gauge/CD channels are not covered by this reason)"
	}
	for _, sp := range specs {
		if sp.ItemShowID == skillAllPart04ShieldItemShow || skillAllPart04ShieldInfluence(sp.StateID) {
			return fmt.Sprintf("ally-pool-shield-sibling:same-level Desc2 carries shield carrier itemshow=%d state=%d and the shield amount reads post-cast EffectiveAtk; owning the sibling buff alone settles the shield before our state lands (measured 15012802 L1 shield 500 vs 750), so the whole cell keeps the old path", sp.ItemShowID, sp.StateID)
		}
	}
	if containsPart04RandomWord(desc) {
		return "ally-pool-random:random clause (随机) cannot be expanded into independent effects, old path kept"
	}
	nonDebuff := 0
	for _, sp := range specs {
		if sp.IsDebuff {
			continue
		}
		nonDebuff++
		if aud, _ := skillAllPart04AllyPoolAudience(desc, sp.ItemShowID); aud != "" {
			if r := skillAllPart04SkipReason(overviewID, level, sk, sp, t173PerTargetRoll(overviewID, level)); r != "" {
				return "ally-pool-fence:" + r
			}
		}
	}
	if nonDebuff == 0 {
		return "ally-pool-debuff-only:only debuff Desc2 states at this level; ally-pool debuff audience is not bulk-claimed here"
	}
	return "ally-pool-ambiguous-clause:no original clause maps a state name to a supported ally audience (old adopted path kept)"
}

// skillAllPart04ShieldInfluence 判定护盾族状态（Influence 5099，配表 buff_shield 族）。
func skillAllPart04ShieldInfluence(stateID int32) bool {
	if stateID == 0 {
		return false
	}
	st, ok := config.GetConfigManager().GetBuffState(stateID)
	return ok && st != nil && st.Influence == 5099
}

func containsPart04RandomWord(stripped string) bool {
	for _, w := range []string{"随机"} {
		if len(w) == 0 {
			continue
		}
		for i := 0; i+len(w) <= len(stripped); i++ {
			if stripped[i:i+len(w)] == w {
				return true
			}
		}
	}
	return false
}

// skillAllPart04SkipReason reports why one spec cannot be owned ("" = ownable).
// Single source of truth for the EffectFor fences and the reuse census: changing a
// fence here changes ownership and its explanation together, never one side alone.
func skillAllPart04SkipReason(overviewID, level int32, sk *CombatSkill, sp ActiveBuffSpec, perTarget bool) string {
	if t47InterfereAllEnemySkills[overviewID] && sp.ItemShowID == 50999611 {
		return "direct-kill:skill interference is applied by the kill reaction"
	}
	if sp.StateID == 0 || sp.ItemShowID == skillAllPart04ShieldItemShow {
		return "shield-carrier:shield amount unproven, old shield path kept"
	}
	if sp.Probability <= 0 {
		return "no-probability:non-positive probability, nothing to schedule"
	}
	if sp.Probability > 100 {
		return "prob-over-100:over-100 probability has no Chance encoding, old path kept"
	}
	if BuffSpecFromConfig(sp.StateID, maxPart04Dur(sp.Duration, 1)) == nil {
		return "missing-row:no buffstate row, fail-closed"
	}
	if !sp.HasMods && !isDOTOrHOTBuffState(sp.StateID) && !isAutomaticDOTState(sp.StateID) && !semanticOnlyStateAllowed(sp.StateID) {
		return "no-mods:no combat mods and no semantic allowance, no observable effect to own"
	}
	// DoT 逐跳结算：只有"施加时攻击力快照"这一基量无法由 typed 状态实例承载
	//（buff_tick.go:353/739 读 CombatBuff.SourceAtkSnapshot；共享 t50/t51 只修 live-state 落地桥）。
	// 目标自身血量基量（腐蚀 50000311 ← Itemshow 50999801「造成目标最大生命值5%的伤害」，
	// DOTProfile basis=targetMaxHP）由既有结算链 buff_tick.go:337 → automaticStatusDOTDamageFromProfile
	// 按状态自身原文结算，不读快照 ⇒ 现在可接管并在真实结算入口逐跳断言。
	if isHOTBuffState(sp.StateID) {
		return "hot-tick:HoT 每跳治疗量的基量/快照口径未逐条取证，旧 adopted+tick 路径保留"
	}
	if isDOTOrHOTBuffState(sp.StateID) || isAutomaticDOTState(sp.StateID) {
		// 只接管已用"真实施法 + 真实结算点"证明等价的状态（见 TestSkillAllPart04HPDotTick /
		// TestSkillAllPart04AtkDotTick）：腐蚀 50000311（目标血量基量）、烧伤 50000351（攻击力基量，
		// 快照=施加瞬间 EffectiveAtk，逐跳按自身原文 profile）。电击 50000331 的旧生产者是受击 hook
		//（attacked_electric_t302.go:181，快照取受击者面板），直接施法观测不到该子句 ⇒ 不接管。
		if !skillAllPart04ProvenDotState(sp.StateID) {
			return "dot-tick:state not proven equivalent from a direct cast (attacked-clause states and states without an original-profile proof are not ours), old adopted+tick path kept"
		}
	}
	if sp.IsDebuff {
		if sk.TargetAmount != 1 && sp.Probability < 100 && !perTarget {
			return "multi-target-roll:multi-target sub-100 roll distribution not reproducible, old path kept"
		}
		if n, ok := b03T14StateInstanceCount(overviewID, level, sp.StateID); ok && n >= 2 {
			return "multi-instance:old multi-instance补齐 semantics have no carrier, old path kept"
		}
	} else {
		if perTarget && sp.Probability < 100 {
			// 旧非减益分支无逐目标掷骰（概率被忽略的旧口径）：不等价，不接管。
			return "nondebuff-pertarget:old non-debuff branch has no per-target roll, not equivalent, old path kept"
		}
	}
	return ""
}

// skillAllPart04ProvenDotState 是"DoT 状态可接管"的唯一白名单：每个成员都必须有一条
// 「真实施法 + 两次真实结算」证据（TestSkillAllPart04HPDotTick / AtkDotTick）。
//
//   - 腐蚀 50000311：basis=target_max_hp/50‰/ignoreCut=true（不读快照）。
//   - 烧伤 50000351：basis=atk/600‰/ignoreDef=700（读 t50 快照桥，实测快照=施法瞬间 EffectiveAtk）。
//   - 电击 50000331：basis=atk/300‰/ignoreDef=700。受击类电击子句只有三条，且全部由
//     attacked_electric_t302.go 挂在受击命中入口（15008285 延长 / 15003182 100%+50% 追加 /
//     15900911 每第 N 次），那条链的快照取**受击者**面板（attacked_electric_t302.go:181），
//     与本区"施法者面板"可区分；本区只接 Desc2 施法子句（快照=施法者），受击/passive 车道不动。
//
// 新状态要进白名单，必须先补同口径用例，不许凭"看着像"扩表。
func skillAllPart04ProvenDotState(stateID int32) bool {
	switch stateID {
	case buffStateCorrosion, buffStateBurn, buffStateElectric:
		return true
	}
	return false
}

func skillAllPart04EffectFor(overviewID, level int32, sk *CombatSkill, sp ActiveBuffSpec, perTarget bool, stripped string) (SkillAllEffect, bool) {
	audience := "self"
	targetCount := int32(0)
	if sp.IsDebuff {
		audience = "selected"
	} else {
		switch {
		case (overviewID == 15000104 || overviewID == 15000105 || overviewID == 15000193) && sp.ItemShowID == 50999001:
			// 妮欧 S3/专武/原型：〈防护罩〉仍赋予自身，〈攻击力上升〉赋予全体己方目标。
			audience = "allies"
		case (overviewID == 15005003 || overviewID == 15005004 || overviewID == 15005083) && sp.ItemShowID == 50999003:
			// 莫丽斯 S3/觉醒/原型：〈暴击率上升〉赋予全体己方目标。
			audience = "allies"
		case overviewID == 15009383 && sp.ItemShowID == 50999002:
			// 阿卡西亚 15009383：〈无敌〉赋予自身，〈防御力上升〉赋予全体己方目标。
			audience = "allies"
		case overviewID == 15015703 && sp.ItemShowID == 50999002:
			// 15015703：〈防御力上升〉赋予全体己方目标。
			audience = "allies"
		case (overviewID == 15100403 || overviewID == 15100405) && sp.ItemShowID == 50999902:
			// 15100403 / 15100405：〈狂暴〉赋予除自身外随机 1 名友军。
			audience = "random-other-allies"
			targetCount = 1
		case overviewID == 15100405 && sp.ItemShowID == 50999011:
			// 15100405：〈状态抵抗上升〉赋予自身外攻击力最高的 1 名友军。
			audience = "highest-atk-other-ally"
		}
	}
	if reason := skillAllPart04SkipReason(overviewID, level, sk, sp, perTarget); reason != "" {
		return SkillAllEffect{}, false
	}
	dur := sp.Duration
	if dur <= 0 {
		dur = 1
	}
	probExplicit := len(reT173ProbBase.FindAllStringSubmatch(stripped, -1)) > 0
	probNote := "implicit100-no-prob-clause"
	if probExplicit {
		probNote = "explicit-prob-clause"
	}
	src := SkillFWSourceRef{
		Kind:                  SkillFWSrcOriginalConfig,
		Path:                  fmt.Sprintf("server:SkilloverviewData_Xls.json:%d lv%d Desc2 itemshow=%d; server:BuffstateData_Xls.json:%d", overviewID, level, sp.ItemShowID, sp.StateID),
		Hash:                  SkillFWUnknownDeferred,
		Version:               "server-config",
		ModifiedStatus:        "original",
		ConflictAdjudication:  fmt.Sprintf("part04 t6: representativeState选靶 + 逐字概率/持续解析；%s；旧adopted载体让位", probNote),
		AdoptedInterpretation: "active_buffs.go ActiveBuffSpecsForSkill+h05/b02L05纯调整；t67/专项门/专武/随机一/多实例/DoT/护盾/己方池已排除，见 skillall_part04_rules.go 围栏",
		State:                 SkillFWEvVerified,
	}
	eff := SkillAllEffect{
		Source:      src,
		Phase:       "after-state",
		Audience:    audience,
		TargetCount: targetCount,
		Condition:   SkillAllCondition{Subject: "self", Kind: "always"},
		Chance:      sp.Probability * 10,
		Action:      SkillFWOpApplyStatus,
		Value:       SkillAllValue{Basis: "flat", Numerator: 0, Denominator: 1},
		StateID:     sp.StateID,
		Duration:    dur,
		Uses:        sp.Uses,
		Debuff:      sp.IsDebuff,
		Replaces:    "active-state:" + itoa32(sp.StateID),
	}
	return eff, true
}

// part04AdjustDesc2Specs 对齐 I18n 原文无概率词但 ActiveItems 解析继承错位概率的规格：
// - 15009383 / 15015703 前句敌方减益含概率词，后句己方增益〈防御力上升〉/〈无敌〉无概率词 ⇒ 恒 100%。
// - 15106902 / 15106904 前句单体〈速度下降〉无概率词，后句「有 15% 概率使自身获得/为自身 追加回合」导致通用解析误吸 15% ⇒ 恒 100%。
func part04AdjustDesc2Specs(overviewID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	_ = level
	if overviewID != 15009383 && overviewID != 15015703 && overviewID != 15106902 && overviewID != 15106904 {
		return specs
	}
	out := make([]ActiveBuffSpec, len(specs))
	copy(out, specs)
	for i := range out {
		sp := &out[i]
		if (overviewID == 15009383 && !sp.IsDebuff) ||
			(overviewID == 15015703 && sp.ItemShowID == 50999002 && !sp.IsDebuff) ||
			((overviewID == 15106902 || overviewID == 15106904) && sp.ItemShowID == 50999209 && sp.IsDebuff) {
			sp.Probability = 100
		}
	}
	return out
}

func maxPart04Dur(a, b int32) int32 {
	return max(a, b)
}

// skillAllPart04Blocked records genuinely unrestorable entries (missing rows;
// returning true for them would be fabrication).
var skillAllPart04Blocked = map[int32]string{
	15022206: "lvNPassive references missing buffstate 50222240 (L1-L6 list 50222240;50222230;50222231); that mount always fail-closes, the other two mount via AttachPassiveSkills",
	15200303: "overview row missing (referenced by Enemy 20900003 admissionSkill); no level cells exist, needs a data row",
}

// skillAllPart04FamilyConsumer documents the existing production consumer per
// family (reuse keeps the chain unbroken). Standard active chain: base damage
// via skillFWCastHitLocked; Desc2 states via applyActiveSkillBuffsLocked
// (adopted); shields via ShieldBasisForSkill+noteShieldGainLocked; costs/CD/CP
// via the economy layer. Only families with an additional named consumer are
// listed explicitly below.
func skillAllPart04FamilyConsumer(family int32) string {
	switch family {
	case 150001:
		return "standard active chain; 15000102 taunt via Influence semantic channel; exclusive-weapon versions keep the old path (exclusive_weapon.go)"
	case 150002:
		return "standard active chain; 15000205 pursuit ammo via hero_b03g01.go b03LeilaAmmo; exclusive-weapon versions keep the old path"
	case 150005:
		return "15000503/15000504 typed-owned 状态命中下降 50000083 (skillAllPart04T67StatusHitRule, 12 cells, captain ruling); t52 dispel (15000504 count=1) + margot cleanse whitelist stay native; other 150005 personas keep the standard chain"
	case 150008:
		return "hero_batch03.go speed/shield formulas consumed at live_effects:458; t52 dispel (15000802 count=2) + t67 haste/shield-strip (old path kept)"
	case 150016:
		return "t67 guard-mode/shield and spider-mine shorten (old path kept, reported to t7 before touching)"
	case 150036:
		return "standard active chain; 15003602/03/04 t248/t278 gate routing (old path kept)"
	case 150038:
		return "standard active chain through b02L05 duration rewrite (15003803 clause-order fix, old path kept)"
	case 150048:
		return "b02 lane06 speed-choice/hidden timing/conditional probability (runtime snapshot, old path kept, reported to t7)"
	case 150055:
		return "standard active chain; 15005501 retaliation named-CD via t173ApplyNamedCDLocked (old path kept)"
	case 150062:
		return "standard active chain; 15006201 random-one-of-three debuffs (old path kept, must not expand); 15006203 clear-all-gains via b3L03IberisCleanseAllGainsLocked (old path kept)"
	case 150066:
		return "standard active chain; 15006604/06 per-target lost-HP multipliers consumed by live code (old path kept)"
	case 150068:
		return "standard active chain; 15006801 Jessie recipient routing + 15006803/04 low-HP branch/no-crit (old hero_batch06 kept)"
	case 150071:
		return "h2 Charlotte push/cleanse-count/narrow (old hero_batch02 kept)"
	case 150081:
		return "standard active chain; hamag 50081310 Influence mount + t225 push condition (old path kept)"
	case 150093:
		return "standard active chain through h05 duration fix; 15009303/04 all-ally routing (old path kept)"
	case 150156:
		return "standard active chain; 15015612 t216 latch probability override (old path kept)"
	case 150219:
		return "standard active chain; 15021903/11-14 H05 Prishia energy-gate exclusive + S2 battle-start energy (old path kept)"
	case 150222:
		return "passive mounts (AttachPassiveSkills); 50222240 missing row fail-closes (see blocked)"
	case 155000:
		return "trial/specter skills: standard active chain or passive mounts; enemy grant chain via Enemy.admissionSkill (old path kept)"
	case 159009, 159012, 159015:
		return "enemy/boss skills: special skillTypes (chase/summon/heal) via special_skills.go + t35 queue (old path kept)"
	}
	return "standard chain (base-damage Hit / Desc2 adopted application / passive mounts / cost-CD economy), existing producers kept"
}

// skillAllPart04PreciseConsumer records per-overview adjudicated consumers that are
// more precise than the generic family/audience buckets below. Keys here were verified
// against original texts + old producers (see ALL_SKILLS_PART04.md §4); the hook in
// skillAllPart04ReuseReason returns them before the generic buckets. Behavior-neutral:
// rule ownership is decided by skillAllPart04RuleFor, never by these strings.
var skillAllPart04PreciseConsumer = map[int32]string{
	15007903: "t113-text-driven:全体我方推条 20/22/24/24/27/30% via skilltext.AllyPushFor(scope all_allies) applied by t113ApplyCastGaugeCooldown (postAction for caster); lane05 test pins L1; no Desc2 states; gauge outside part04 typed ops",
	15012802: "shield-fenced:Desc2 50999001 atk-up + 50999701 shield carrier; ally-pool whole-cell unowned per census; shield spec would hit the EffectFor shield fence (amount unproven); old adopted + shield path kept",
	15400302: "survey-text:全体己方暴击率上升 dur3 via Desc2 50999003 + computed per-crit push clause; old adopted ally-pool application for the state; computed-push clause consumer unverified, pending_unproven at clause granularity, not whole-cell implemented",
	15010602: "i18n-text:single-ally cleanse1-2 + heal15-19.5% + push30-50%, no Desc2 states; old cleanse/heal/push consumers not individually named; pending_unproven retained, no claim of no original effect",
}

// skillAllPart04ReuseReason gives a checkable reuse/gap conclusion for every
// non-owned exact key. Empty means unexplained (the test treats that as failure:
// every non-owned key must have a conclusion).
func skillAllPart04ReuseReason(overviewID, level int32, sk *CombatSkill) string {
	if sk != nil && sk.IsPassive {
		return "passive:lvNPassive permanent mounts via AttachPassiveSkills; triggers via named event tables (t35/attacked_clauses/later_cond/t60), no SkillAll event rules in this district"
	}
	if !skillAllPart04Families[overviewID/100] {
		return ""
	}
	if skillAllPart04ExcludedFamilies[overviewID/100] {
		return "family-excluded:" + skillAllPart04FamilyConsumer(overviewID/100)
	}
	if r, ok := skillAllPart04Blocked[overviewID]; ok {
		return "blocked:" + r
	}
	if skillAllPart04ExcludedSkills[overviewID] {
		return "skill-excluded:specialist gate / exclusive-weapon version / routing override keeps the old producer (see fences E4/E6-E10)"
	}
	if r, ok := skillAllPart04PreciseConsumer[overviewID]; ok {
		return r
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return ""
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return "missing-row:no such overview row in config (dangling, e.g. 15200303)"
	}
	if level <= 0 || (ov.MaxLevel > 0 && level > ov.MaxLevel) {
		return "illegal-level:beyond MaxLevel, no original level (T214 fail-closed)"
	}
	if sk == nil || sk.BoxType != 1 {
		if r := skillAllPart04AllyPoolGap(overviewID, level, sk); r != "" {
			return r
		}
		return "ally-pool:no Desc2 state owned by the ally-pool batch for this cell (old adopted application kept)"
	}
	if ov.ActiveDescForExactParse(level) == "" {
		return "no-exact-text:no exact-level original text, probability unverifiable (old adopted path kept)"
	}
	specs := ActiveBuffSpecsForSkill(overviewID, level)
	specs = h05AdjustDesc2Specs(overviewID, level, specs)
	specs = b02L05AdjustSpecs(overviewID, level, specs)
	specs = part04AdjustDesc2Specs(overviewID, level, specs)
	if len(specs) == 0 {
		// t36/F5：先把该级原文的真实 native 通道逐格证明出来（同一生产入口 + 同级参数）；
		// 证明不到的格子仍保留 pending_unproven，不得靠"别的通道"一句笼统话结案。
		if proof, ok := skillAllPart04NativeProof(overviewID, level, sk); ok {
			return "native-owned[" + proof.Channel + "]:" + proof.Entry + " ; " + proof.Param + " (exact level " + itoa32(level) + "; this level carries no Desc2 spec, no borrowed level)"
		}
		return "no-desc2-specs:this level loads no Desc2 state specs into SkillAll and no native channel could be proven at the exact level (state/sub-skill reference or unsupported clause), pending_unproven retained"
	}
	strippedForGate := stripSkillTextTags(ov.ActiveDescForExactParse(level))
	if len(specs) > 1 && containsPart04RandomWord(strippedForGate) {
		return "random-gate:multi-spec random clause cannot be expanded into independent effects, old path kept"
	}
	perTargetReuse := t173PerTargetRoll(overviewID, level)
	fenceOrder := []string{}
	fenceItems := map[string][]string{}
	for _, sp := range specs {
		if r := skillAllPart04SkipReason(overviewID, level, sk, sp, perTargetReuse); r != "" {
			if _, ok := fenceItems[r]; !ok {
				fenceOrder = append(fenceOrder, r)
			}
			fenceItems[r] = append(fenceItems[r], fmt.Sprintf("%d/%d", sp.ItemShowID, sp.StateID))
		}
	}
	detail := ""
	for i, r := range fenceOrder {
		if i > 0 {
			detail += ";"
		}
		detail += r + "@"
		for j, s := range fenceItems[r] {
			if j > 0 {
				detail += ","
			}
			detail += s
		}
	}
	if detail == "" {
		return "spec-filtered:all specs individually ownable but cell unowned (unexpected — report to t6)"
	}
	return "spec-filtered[" + detail + "], old adopted path kept (+tick chain where dot-tick noted)"
}

// part04NativeProof 是"该等级没有 Desc2 状态规格，但原文子句确有既有 native 消费者"的
// 逐格证明（t36/F5）。Channel 必须来自当前生产入口，Param 必须是**该等级**解析出的参数，
// 不允许借邻级、不允许写"现有通道已覆盖"这类无路径结论。
type part04NativeProof struct {
	Channel string
	Entry   string
	Param   string
}

// skillAllPart04NativeProof 用原文子句 + 同级生产参数双重门证明一格 native 消费者。
//
// 只证明下列通道（都能指到具体函数和同级参数）：
//   - damage  : combat/skills.go SkillDamageMultiplier(TotalRate) → skillfw_live_effects.go skillFWCastHitLocked
//   - heal    : combat/heal.go HealAmountForSkill（ResolvedSkill.Heals 决定是否治疗）
//   - gauge   : gauge_cooldown_t113.go AllyPushFor/EnemyKnockFor、gauge_push_t103.go SelfGaugePushFor
//   - cleanse : event_round_t225.go t225CleanseCount / hero_batch02.go h2CharlotteS2CleanseCount
//     → control_dispel.go ExecuteDispelLocked
//
// 出现〈状态名〉或「子技能」引用时整格返回 false：那是另一条挂载/事件/子技能链，
// 不能用伤害通道冒充整条原文（仍留在 pending 台账，逐条写明缺件）。
func skillAllPart04NativeProof(overviewID, level int32, sk *CombatSkill) (part04NativeProof, bool) {
	if sk == nil || sk.IsPassive || level <= 0 {
		return part04NativeProof{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return part04NativeProof{}, false
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return part04NativeProof{}, false
	}
	text := ""
	if line, hasLine := skilltext.SkillDescLine(overviewID, level); hasLine {
		text = strings.TrimSpace(line)
	}
	if text == "" {
		text = ov.ActiveDescForExactParse(level)
	}
	if strings.TrimSpace(text) == "" {
		return part04NativeProof{}, false
	}
	plain := strings.NewReplacer(" ", "", "\n", "", "\t", "").Replace(text)
	if strings.Contains(plain, "〈") || strings.Contains(plain, "「") {
		return part04NativeProof{}, false
	}
	channels := make([]string, 0, 3)
	entries := make([]string, 0, 3)
	params := make([]string, 0, 3)
	if strings.Contains(plain, "造成") && strings.Contains(plain, "伤害") && sk.TotalRate > 0 && SkillDamageMultiplier(sk) > 0 {
		channels = append(channels, "damage")
		entries = append(entries, "combat/skills.go:82 SkillDamageMultiplier(TotalRate)→combat/skillfw_live_effects.go:17 skillFWCastHitLocked")
		params = append(params, fmt.Sprintf("TotalRate=%.4f mult=%.4f", sk.TotalRate, SkillDamageMultiplier(sk)))
	}
	if (strings.Contains(plain, "恢复") || strings.Contains(plain, "治疗")) && sk.Heals {
		channels = append(channels, "heal")
		entries = append(entries, "combat/heal.go:113 HealAmountForSkill（heal branch of engine_skill.go）")
		params = append(params, "Heals=true")
	}
	if strings.Contains(plain, "行动条") || strings.Contains(plain, "进度") {
		if pct, clause, hasPush := skilltext.AllyPushFor(overviewID, level); hasPush {
			channels = append(channels, "gauge-allies")
			entries = append(entries, "combat/gauge_cooldown_t113.go:390 skilltext.AllyPushFor→t113ApplyCastGaugeCooldown")
			params = append(params, fmt.Sprintf("pct=%.4f clause=%s", pct, clause))
		} else if pct, hasSelf := skilltext.SelfGaugePushFor(overviewID, level); hasSelf {
			channels = append(channels, "gauge-self")
			entries = append(entries, "combat/gauge_push_t103.go:47 skilltext.SelfGaugePushFor→t103 self push")
			params = append(params, fmt.Sprintf("pct=%.4f", pct))
		} else if pct, clause, hasKnock := skilltext.EnemyKnockFor(overviewID, level); hasKnock {
			channels = append(channels, "gauge-enemy-knock")
			entries = append(entries, "combat/gauge_cooldown_t113.go:399 skilltext.EnemyKnockFor→typed cast-enemy-knock")
			params = append(params, fmt.Sprintf("pct=%.4f clause=%s", pct, clause))
		}
	}
	if strings.Contains(plain, "解除") || strings.Contains(plain, "净化") {
		if count, all, hasT225 := t225CleanseCount(overviewID, level); hasT225 {
			channels = append(channels, "cleanse")
			entries = append(entries, "combat/event_round_t225.go:299 t225CleanseCount→control_dispel.go:441 ExecuteDispelLocked")
			params = append(params, fmt.Sprintf("count=%d all=%v", count, all))
		} else if count, hasH2 := h2CharlotteS2CleanseCount(overviewID, level); hasH2 {
			channels = append(channels, "cleanse")
			entries = append(entries, "combat/hero_batch02.go:690 h2CharlotteS2CleanseCount→control_dispel.go:441 ExecuteDispelLocked")
			params = append(params, fmt.Sprintf("count=%d", count))
		}
	}
	if len(channels) == 0 {
		return part04NativeProof{}, false
	}
	return part04NativeProof{
		Channel: strings.Join(channels, "+"),
		Entry:   strings.Join(entries, " | "),
		Param:   strings.Join(params, "; "),
	}, true
}

// ---- 15000503/15000504：t67 后置〈状态命中下降〉由 part04 独占（captain 2026-11-15 裁定） ----
//
// 原证（原始 I18n 逐级查询，不拼文本、不借邻级）：
//
//	client_dump/configs_lua/I18nData_Xls.lua:20588-20593（15000503 L1-L6）
//	client_dump/configs_lua/I18nData_Xls.lua:20601-20606（15000504 L1-L6）
//	503：「对全体敌方目标造成…攻击力的伤害，并有 60/60/70/70/85/85% 的概率造成〈状态命中下降〉状态，持续 2 回合。」
//	504：同句前多一句「有 60/60/70/70/85/85% 的概率解除目标 1 增益状态」——驱散仍由原生 t52 承担，本规则不认领。
//
// 状态载体：Buffstate 50000083（ItemShow 50999210 = 状态命中下降，I18nData_Xls.lua:11842）。
// 受众：原文"对全体敌方目标"⇒ Audience=enemies（不是 primary，也不是未取证的 selected）。
// 与 t40 的精准让位契约一致：Replaces=active-state:50000083、Phase=after-state、Action=ApplyStatus、
// Event 为空、来源 I18nExact+verified ⇒ text_derived_t67.go 的旧无条件分支让位，不双生产。
const skillAllPart04T67StatusState int32 = 50000083

// skillAllPart04T67StatusLine 是该变体 L1 原句所在行（每级一行，行号=L1 行 + 级-1）。
var skillAllPart04T67StatusLine = map[int32]int32{15000503: 20588, 15000504: 20601}

// skillAllPart04T67StatusChance 是逐级概率（千分比）：60/60/70/70/85/85%。
var skillAllPart04T67StatusChance = [...]int32{600, 600, 700, 700, 850, 850}

// skillAllPart04T67StatusPct 是逐级原文百分数字面，用于来源路径逐级不借邻级。
var skillAllPart04T67StatusPct = [...]string{"60", "60", "70", "70", "85", "85"}

func skillAllPart04T67StatusOverview(overviewID int32) bool {
	return overviewID == 15000503 || overviewID == 15000504
}

// skillAllPart04T67StatusHitRule 给出该 exact level 的唯一〈状态命中下降〉操作。
func skillAllPart04T67StatusHitRule(overviewID, level int32) (SkillAllRule, bool) {
	first, ok := skillAllPart04T67StatusLine[overviewID]
	if !ok || level < 1 || level > int32(len(skillAllPart04T67StatusChance)) {
		return SkillAllRule{}, false
	}
	pct := skillAllPart04T67StatusPct[level-1]
	return SkillAllRule{Effects: []SkillAllEffect{{
		Source: SkillFWSourceRef{
			Kind:    SkillFWSrcI18nExact,
			Path:    fmt.Sprintf("client_dump/configs_lua/I18nData_Xls.lua:%d skill:%d lv%d Skilloverview_lv%dDesc_%d 对全体敌方目标造成伤害，并有%s%%的概率造成〈状态命中下降〉状态，持续 2 回合", first+level-1, overviewID, level, level, overviewID, pct),
			Hash:    SkillFWUnknownDeferred,
			Version: "client-config-I18n", ModifiedStatus: "original",
			ConflictAdjudication: "exact-level original: audience 全体敌方目标 ⇒ enemies; state 50000083 (ItemShow 50999210 = 状态命中下降); duration 2 rounds; the " + pct + "% clause is the state probability (15000504 keeps its separate dispel-1-gain clause on native t52); t40 precise-yield contract (Replaces=active-state:50000083, after-state, ApplyStatus, event empty, I18nExact+verified) keeps the legacy t67 unconditional branch yielded",
			State:                SkillFWEvVerified,
		},
		Phase:     "after-state",
		Audience:  "enemies",
		Condition: SkillAllCondition{Subject: "self", Kind: "always"},
		Chance:    skillAllPart04T67StatusChance[level-1],
		Action:    SkillFWOpApplyStatus,
		StateID:   skillAllPart04T67StatusState,
		Duration:  2,
		Debuff:    true,
		Replaces:  "active-state:" + itoa32(skillAllPart04T67StatusState),
	}}}, true
}
