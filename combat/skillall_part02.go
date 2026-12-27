package combat

import (
	"log"
	"server/config"
	"strconv"
	"strings"
	"sync"
)

func init() { SkillAllRegisterPartition("part02", SkillAllPart02Rules) }

// skillAllPart02ConfigEvidence cites one exact server-config skill text clause.
// The clause is quoted verbatim from SkilloverviewData_Xls lv<N>Desc of that
// overview, so the numeric/condition/lifetime of the rule is bound to that row
// and to that level only.
func skillAllPart02ConfigEvidence(overview, level int32, clause string) SkillFWSourceRef {
	if combatSlimMeta {
		return SkillFWSourceRef{
			Kind:           SkillFWSrcOriginalConfig,
			Hash:           "unknown",
			ModifiedStatus: "unknown",
			State:          SkillFWEvVerified,
		}
	}
	return SkillFWSourceRef{
		Kind:           SkillFWSrcOriginalConfig,
		Path:           "SkilloverviewData_Xls:" + strconv.Itoa(int(overview)) + ":lv" + strconv.Itoa(int(level)) + "Desc:" + clause,
		Hash:           "unknown",
		Version:        "server/data/config snapshot 2026-11-14 (survey02 SOURCE_MANIFEST)",
		ModifiedStatus: "unknown",
		State:          SkillFWEvVerified,
	}
}

// skillAllPart02I18nEvidence cites the exact I18n key of a level whose json
// lvNDesc column is empty. The key is the only original text for that level and
// is never substituted with a neighbouring level.
func skillAllPart02I18nEvidence(overview, level int32, clause string) SkillFWSourceRef {
	if combatSlimMeta {
		return SkillFWSourceRef{
			Kind:           SkillFWSrcI18nExact,
			Hash:           "unknown",
			ModifiedStatus: "unknown",
			State:          SkillFWEvVerified,
		}
	}
	return SkillFWSourceRef{
		Kind:           SkillFWSrcI18nExact,
		Path:           "Skilloverview_lv" + strconv.Itoa(int(level)) + "Desc_" + strconv.Itoa(int(overview)) + ":" + clause,
		Hash:           "unknown",
		Version:        "work/device_lua_all I18nData_Xls(.1..4) exact key index 2026-11-14",
		ModifiedStatus: "unknown",
		State:          SkillFWEvVerified,
	}
}

// SkillAllPart02Rules is the frozen part02 provider: an exact
// (overview, level) lookup with no neighbour fallback and no enemy/overview key
// merging. false means this partition authors nothing for that exact key; the
// current production consumer keeps that cell (see ALL_SKILLS_PART02.md).
var (
	skillAllPart0217694ChoiceOnce sync.Once
	skillAllPart0217694Choices    []int32
)

func skillAllPart0217694StateChoices() ([]int32, bool) {
	if config.GetConfigManager() == nil {
		return nil, false
	}
	skillAllPart0217694ChoiceOnce.Do(func() {
		want := false
		for _, item := range []int32{50999010, 50999011, 50999003, 50999503} {
			id, _, _ := representativeStateForItemShowWithHint(item, &want)
			if id <= 0 {
				return
			}
			skillAllPart0217694Choices = append(skillAllPart0217694Choices, id)
		}
	})
	if len(skillAllPart0217694Choices) != 4 {
		return nil, false
	}
	out := make([]int32, 4)
	copy(out, skillAllPart0217694Choices)
	return out, true
}

func SkillAllPart02Rules(key SkillFWSkillKey, sk CombatSkill) (SkillAllRule, bool) {
	if key.Level <= 0 {
		return SkillAllRule{}, false
	}
	if rule, ok := skillsRemP12Part02Rule(key, sk); ok {
		return rule, true
	}
	if effects, ok := skillAllPart02ComputedEffects(key); ok {
		return SkillAllRule{Effects: effects}, true
	}
	rules, ok := skillAllPart02AuthoredIndex()[skillAllPart02CellKey{Overview: key.ID, Level: key.Level}]
	if !ok {
		return SkillAllRule{}, false
	}
	return rules, true
}

// skillAllPart02BurnItemShow is the Desc2 ItemShow that carries the burn state of
// the 15010202 family. It is the only key used to pick the state: the exact state
// id always comes from the same-cell ActiveBuffSpecsForSkill entry, never from a
// name match across the 107 buffstates sharing this ItemShow.
const skillAllPart02BurnItemShow int32 = 50999803

// skillAllPart02ComputedEffects authors the two rules whose parameter cannot live
// in the static table because the applied state id is resolved per cell.
//
// A. 15010202/15010204 lv1-6 and 15010292 lv1 (enemy-space compat): the original
// clause is "每成功添加 1 个〈烧伤〉状态，推进自身行动条 25%". Only the per-success
// gauge push is authored here: the amount of burn instances handed out by
// b03T14TopUpStateInstancesLocked is a different (still open) clause, and this rule
// never applies the state itself. AppliedState counts real successful applications
// of that exact state by this owner inside the current cast
// (skillall_shared.go:72-79 reads stageStateAppliances), so resisted/immune
// instances count zero and a replay does not add again.
//
// B. 15017694 lv1: both parameter-complete clauses of the row are authored in
// original sentence order, each with its own exact evidence:
//  1. "自身受到攻击触发暴击时，有 20% 概率解除自身 1 个增益" — dispel 1, critical gate;
//  2. "自身受到攻击后，为除自身外全体友军赋予状态命中上升、状态抵抗上升、暴击率上升和
//     免疫状态中的1种，持续2回合，该效果每2回合只能发生1次" — 1-of-4 StateChoices grant to
//     the holder's other allies, Duration 2.
//
// Clause 2 is a frequency cap on the last SUCCESSFUL grant, so it is frozen as
// Cooldown 2 on the round clock: skillall_states.go:187-213 records a stamp only
// when the operation succeeded and sets Next = clock + Cooldown, so the next
// allowed grant is exactly two rounds later. It is deliberately NOT Period 2:
// Period is measured from the named clock's absolute zero point
// (skillall_states.go:140-141 gives "round" the packed value Wave<<32|Round, see
// ALL_SKILLS_STATE_INTERFACE.md §10), and the first observed delta at battle start
// (Wave 1/Round 1, engine.go:20-22) is already 2^32+1, so skillAllPeriodDue
// (skillall_states.go:160-186) stays "due" on every later execution inside the
// same round and cannot express "once per 2 rounds" for this clause.
func skillAllPart02ComputedEffects(key SkillFWSkillKey) ([]SkillAllEffect, bool) {
	if effects, ok := skillAllPart02StateEffects(key); ok {
		effects = append(effects, skillAllPart02ActiveObserverEffects(key)...)
		return effects, true
	}
	switch key.ID {
	case 15003982:
		if key != SkillFWLiveSkillKey(false, 15003982, 1) && key != SkillFWLiveSkillKey(true, 15003982, 1) {
			return nil, false
		}
		for _, sp := range ActiveBuffSpecsForSkill(15003982, 1) {
			if sp.ItemShowID != 50999001 {
				continue
			}
			// Exact original clause: one roll after the whole attack, not per hit.
			// The random push/knock sentence has no proved amounts or weights.
			return []SkillAllEffect{{
				Source: SkillFWSourceRef{Kind: SkillFWSrcI18nExact, Path: "client_dump/configs_lua/I18nData_Xls.lua:22827/Skilloverview_lv1Desc_15003982",
					Hash: "unknown", Version: "unknown", ExtractionTime: "unknown", ModifiedStatus: "unknown", State: SkillFWEvVerified,
					AdoptedInterpretation: "攻击后50%概率赋予自身攻击力上升50%，持续2回合；随机行动条数值与权重未知、未实现"},
				Phase: "event", Event: "after-cast", OwnerRole: "actor", Audience: "self",
				Condition: SkillAllCondition{Subject: "self", Kind: "attack"},
				Chance:    500, Action: SkillFWOpApplyStatus, StateID: sp.StateID, Duration: 2,
			}}, true
		}
		return nil, false
	case 15003781:
		if key != SkillFWLiveSkillKey(true, 15003781, 1) {
			return nil, false
		}
		return []SkillAllEffect{{Source: skillAllPart02ConfigEvidence(15003781, 1, "击退目标行动条10%"), Phase: "after-action", Audience: "selected", Condition: SkillAllCondition{Subject: "self", Kind: "always"}, Chance: 1000, Action: SkillFWOpGauge, Value: SkillAllValue{Basis: "flat", Numerator: -100, Denominator: 1}, Replaces: "cast-enemy-knock"}}, true
	case 15010202, 15010204:
		if key.Level < 1 || key.Level > 6 {
			return nil, false
		}
	case 15010292:
		if key.Level != 1 {
			return nil, false
		}
		// skillAllPart02ActiveObserverEffects authors the 15017201-family passive
		// observer clauses, which share the same exact cells as the cast-time active
		// states above (one rule per cell, never a second owner). The cast-time state
		// effects keep their order first; the observers follow in original sentence
		// order: ally-attack CP for all six actives (once per attack via after-cast, never per hit or target), then the other-ally single-hit
		// self push for 15017213/14 only. The self-hit gauge sentence stays
		// unauthored (全体目标 audience unproven).
	case 15018303:
		// 原句（device_lua_all/I18nData_Xls_1.lua:1028-1033，逐级同句）：对全体敌方目标造成
		// 63.6/70.0/70.0/…% 攻击力+…% 自身最大生命值伤害，解除全体目标 2 个增益状态后，以
		// 60/60/65/65/75/75% 的概率对全体目标造成〈挑衅〉状态，持续 1 回合。
		// 持有者：ArmorgirlData 10000183「中庭巨蟒」的 skillInfo 含 15018303；配表六级见
		// skillall_part02_rules.go:1479-1484（itemShow 50999607 =〈挑衅〉）。
		// 本 case 只落「解除全体目标 2 个增益状态」这一句：伤害与后半句的挑衅概率/持续仍由伤害链与
		// Desc2 载体原生落子（不经 Replaces、不接管任何状态），因此不覆盖既有 state；
		// 该 ID 此前由 part03 作者落过同一句（已按 targeted 撤回），迁到本区后全局 owner 唯一：
		// part02 的 authored 表无 15018303 条目，不会触发重复 authoring panic。
		// 迁移契约（part03 作者的 batch08 门）：同一个 key 只允许一个 owner（skillAllLookup 对第二个
		// owner 直接 panic），因此这条规则对两个命名空间都成立，只按等级门限、不按 Space 过滤。
		if key.Level < 1 || key.Level > 6 {
			return nil, false
		}
		source := skillAllPart02I18nEvidence(key.ID, key.Level, "解除全体目标2个增益状态")
		source.AdoptedInterpretation = "解除全体目标2个增益状态"
		return []SkillAllEffect{{
			Source:    source,
			Phase:     "after-hit",
			Audience:  "enemies",
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    1000,
			Action:    SkillFWOpDispel,
			Count:     2,
		}}, true
	case 15016203, 15016204:
		// 原句（I18nData_Xls.lua:29813-29818，逐级同句）：使用该技能前，解除单体目标全部
		// 〈增益状态〉。对单体目标造成 …% 攻击力的伤害，有 75% 的概率对目标造成〈防御力下降〉
		// 状态，持续 2 回合。后半句（75%/2 回合/伤害倍率）由 Desc2 载体与伤害链负责，本 case 不碰。
		// 持有者：ArmorgirlData 10000162 的 skillInfo 含 15016203（iter_rows shards=True 的列表
		// 成员扫描；觉醒 15016204 的载体关系见 t35_natural_t70_test.go:444-446）。配表六级见
		// skillall_part02_rules.go:1285-1290（Skillsum 11016230..11016235）。
		// 为什么今天 0 次生效（逐条排除，改前实读）：
		//   · ParseDispelSpecFromDesc 只认 解除/驱散/净化 + 「强化/个强化状态/所有强化状态/弱化…」
		//     短语（control_dispel.go:386-401），也不走清除系动词分支（409-419），故 IsDispel=false；
		//   · skills_batch03_lane03.go:682-707 的文本驱动解除只匹配逐字「解除目标身上全部〈增益状态〉」，
		//     本句是「解除单体目标全部〈增益状态〉」⇒ 不匹配；
		//   · skills_batch02_lane04.go:72-78,218-250 是白名单 +「有 P% 的概率…K 个」形式 ⇒ 不覆盖；
		//   · enemy_status_t199.go:206-232 的 t199 通道被 t199IsEnemyActiveSkill 限定为敌方 ⇒ 玩家侧不适用。
		// 时点按原文「使用该技能前」= before-hit：prepare 把 before-hit 效果插在命中步之前
		// （skillfw_live_cast.go:655-659），因此解除发生在伤害结算前；全部解除 = Count -1。
		//
		// 同一句还存在于觉醒格 15016204「星河跃迁」：原句 I18nData_Xls.lua:29826-29831 逐级同句
		// （首句与 16203 逐字相同，只有伤害同值、状态概率 75/75/85/85/100/100 与持续由 Desc2 负责）；
		// 授予方是 AwakeData_Xls.lua:973 id=969 agId=10000162 num=3 main="skill" mainNum={15016203,15016204}，
		// 底座 ArmorgirlData skillInfo 只有 15016203；配表六级 skillall_part02_rules.go:1291-1296。
		// 因此两格共用这一形状，Source 由 key.ID/key.Level 各自绑定该级 I18n 键，不复制第二段代码。
		if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 6 {
			return nil, false
		}
		return []SkillAllEffect{{
			Source:    skillAllPart02I18nEvidence(key.ID, key.Level, "使用该技能前，解除单体目标全部增益状态"),
			Phase:     "before-hit",
			Audience:  "selected",
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    1000,
			Action:    SkillFWOpDispel,
			Count:     -1,
		}}, true
	case 15017202, 15017204, 15017211, 15017212, 15017213, 15017214:
		// The same observer sequence also applies when state specs are
		// unavailable. Keep the existing exact-space/level gate in one place.
		effects := skillAllPart02ActiveObserverEffects(key)
		return effects, len(effects) > 0
	case 15016103:
		if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 3 {
			return nil, false
		}
		return []SkillAllEffect{{
			Source:    skillAllPart02I18nEvidence(key.ID, key.Level, "攻击后若目标生命值大于0，则重置「御龙车」的冷却时间"),
			Phase:     "after-hit",
			Audience:  "self",
			Condition: SkillAllCondition{Subject: "selected", Kind: "hp-positive", And: &SkillAllCondition{Subject: "self", Kind: "attack"}},
			Chance:    1000,
			Action:    SkillFWOpCD,
			CDSkill:   key,
			CDMode:    "reset",
			Replaces:  "named-cd-reset",
		}}, true
	case 15013801:
		// I18n exact per level (Skilloverview_lv1..lv6Desc_15013801):
		//   1. 若目标不处于增益状态，则推进自身行动条 5/5/6/6/8/8% (here in after-action);
		//   2. 若目标处于增益状态，则有 75/75/85/85/100/100% 的概率解除全体目标 1 个增益状态:
		//      the primary target is dispelled here in after-action AFTER the self-push gate
		//      (so mutual exclusivity with lacks-any-gain is preserved), while all other living
		//      enemies are dispelled in skills_full_mod_part02.go using the primary target's
		//      gain state (avoiding per-target Condition re-evaluation dropping foe2 when primary
		//      only held 1 gain buff).
		if key.Level < 1 || key.Level > 6 {
			return nil, false
		}
		gain := [...]int64{50, 50, 60, 60, 80, 80}[key.Level-1]
		dispelChance := [...]int32{750, 750, 850, 850, 1000, 1000}[key.Level-1]
		return skillAllMustSequence(
			skillAllWhen("no-gain-push", SkillAllCondition{Subject: "selected", Kind: "lacks-any-gain"}, SkillAllEffect{
				Source: skillAllPart02I18nEvidence(key.ID, key.Level, "若目标不处于增益状态，则推进自身行动条"+itoa32(int32(gain/10))+"%"),
				// Phase must be after-action, not after-hit: a regular (non-extra) action sets
				// actor.Proceeding = 0 at the cast tail (skillfw_live_cast.go:905-906) and only
				// after-action typed ops land behind that reset (skillfw_live_cast.go:165-169,
				// skillall_shared.go:299-306). An after-hit self push would be written and then
				// wiped in the same frame, i.e. no real effect at all.
				Phase:    "after-action",
				Audience: "self",
				Chance:   1000,
				Action:   SkillFWOpGauge,
				Value:    SkillAllValue{Basis: "flat", Numerator: gain, Denominator: 1},
			}),
			skillAllWhen("gain-dispel", SkillAllCondition{Subject: "selected", Kind: "has-any-gain"}, SkillAllEffect{
				Source:   skillAllPart02I18nEvidence(key.ID, key.Level, "若目标处于增益状态，则有"+itoa32(dispelChance/10)+"%的概率解除全体目标1个增益状态"),
				Phase:    "after-action",
				Audience: "primary",
				Chance:   dispelChance,
				Action:   SkillFWOpDispel,
				Count:    1,
			}),
		), true
	case 15013803:
		// Original I18nData_Xls.lua:28880-28885, six cells with the same value:
		// "延长全体目标所有技能冷却时间1回合". ArmorgirlData 10000138 grants
		// the player-side skill. The generic t113 text parser returns false on
		// these cells (the pre-edit census reports enemy_cd_ok=false), so this
		// typed rule owns the clause and the Replace token keeps a future text
		// parser from double-extending the same cooldowns.
		if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 6 {
			return nil, false
		}
		source := skillAllPart02I18nEvidence(15013803, key.Level, "延长全体目标所有技能冷却时间1回合")
		source.AdoptedInterpretation = "施放后使全体敌方目标的所有技能冷却时间增加1回合"
		return []SkillAllEffect{{
			Source:    source,
			Phase:     "after-action",
			Audience:  "enemies",
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    1000,
			Action:    SkillFWOpCD,
			CDMode:    "adjust",
			CDSlot:    0,
			Value:     SkillAllValue{Basis: "flat", Numerator: 1, Denominator: 1},
			Replaces:  "cast-enemy-cd-extend",
		}}, true
	case 15017694:
		if key.Level != 1 {
			return nil, false
		}
		choices, ok := skillAllPart0217694StateChoices()
		if !ok {
			return nil, false
		}
		return skillAllMustSequence(
			skillAllWhen("critical-dispel", SkillAllCondition{Subject: "self", Kind: "critical", Value: 0}, SkillAllEffect{
				Source:    skillAllPart02ConfigEvidence(15017694, 1, "自身受到攻击触发暴击时，有20%概率解除自身1个增益"),
				Phase:     "event",
				Event:     "hit",
				OwnerRole: "target",
				Audience:  "self",
				Chance:    200,
				Action:    SkillFWOpDispel,
				Count:     1,
			}),
			skillAllWhen("ally-status", SkillAllCondition{Subject: "self", Kind: "always"}, SkillAllEffect{
				Source:       skillAllPart02I18nEvidence(15017694, 1, "自身受到攻击后，为除自身外全体友军赋予状态命中上升、状态抵抗上升、暴击率上升和免疫状态中的1种，持续2回合，该效果每2回合只能发生1次"),
				Phase:        "event",
				Event:        "hit",
				OwnerRole:    "target",
				Audience:     "other-allies",
				Chance:       1000,
				Action:       SkillFWOpApplyStatus,
				StateChoices: choices,
				Duration:     2,
				TriggerClock: "round",
				Cooldown:     2,
			}),
		), true
	case 15980402:
		if key.Level != 1 {
			return nil, false
		}
		return []SkillAllEffect{{
			Source:    skillAllPart02ConfigEvidence(15980402, 1, "当自身被攻击时，减少「恩赐」的冷却时间1回合"),
			Phase:     "event",
			Event:     "hit",
			OwnerRole: "target",
			Audience:  "self",
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    1000,
			Action:    SkillFWOpCD,
			CDSkill:   key,
			CDMode:    "adjust",
			Value:     SkillAllValue{Basis: "flat", Numerator: -1, Denominator: 1},
		}}, true
	case 15104704:
		if key.Level != 1 {
			return nil, false
		}
		return []SkillAllEffect{{
			Source:       skillAllPart02ConfigEvidence(15104704, 1, "受到攻击时，推进全体己方目标行动条10%。每回合最多触发1次"),
			Phase:        "event",
			Event:        "hit",
			OwnerRole:    "target",
			Audience:     "allies",
			Condition:    SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:       1000,
			Action:       SkillFWOpGauge,
			Value:        SkillAllValue{Basis: "flat", Numerator: 100, Denominator: 1},
			TriggerClock: "round",
			MaxTriggers:  1,
		}}, true
	case 15107102, 15107104:
		if key.Level != 1 ||
			(key != SkillFWLiveSkillKey(false, key.ID, 1) && key != SkillFWLiveSkillKey(true, key.ID, 1)) {
			return nil, false
		}
		return []SkillAllEffect{{
			Source:      skillAllPart02I18nEvidence(key.ID, 1, "随机一名我方目标推进自身行动条10%"),
			Phase:       "after-action",
			Audience:    "random-allies",
			TargetCount: 1,
			Condition:   SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:      1000,
			Action:      SkillFWOpGauge,
			Value:       SkillAllValue{Basis: "flat", Numerator: 100, Denominator: 1},
			Replaces:    "cast-random-ally-push",
		}}, true
	case 15901604:
		// Original I18nData_Xls_1.lua:27699 says that after taking an attack, if
		// the holder still has a gain, it advances its own action gauge by 15%.
		// The carrier is EnemyData_Xls_3.lua:1708 (28860916 admissionSkill). This
		// is enemy-exclusive: the Skilloverview row is passive with skillPos 0.
		if key != SkillFWLiveSkillKey(true, 15901604, 1) {
			return nil, false
		}
		source := skillAllPart02I18nEvidence(15901604, 1, "当自身受到攻击后，若自身仍持有增益效果则推进自身行动条15%")
		source.AdoptedInterpretation = "敌方被动：受击后若自身仍持有增益，则自身行动条推进15%；最大生命值伤害加成免疫另留待证"
		return []SkillAllEffect{{
			Source:    source,
			Phase:     "event",
			Event:     "hit",
			OwnerRole: "target",
			Audience:  "self",
			Condition: SkillAllCondition{Subject: "self", Kind: "has-any-gain"},
			Chance:    1000,
			Action:    SkillFWOpGauge,
			Value:     SkillAllValue{Basis: "flat", Numerator: 150, Denominator: 1},
		}}, true
	default:
		return nil, false
	}
	stateID := int32(0)
	for _, spec := range ActiveBuffSpecsForSkill(key.ID, key.Level) {
		if spec.ItemShowID == skillAllPart02BurnItemShow && spec.StateID > 0 {
			stateID = spec.StateID
			break
		}
	}
	if stateID == 0 {
		return nil, false
	}
	return skillAllMustSequence(skillAllPerState("burn-push", stateID, 250, SkillAllEffect{
		Source:    skillAllPart02I18nEvidence(key.ID, key.Level, "每成功添加 1 个〈烧伤〉状态，推进自身行动条 25%"),
		Phase:     "after-state",
		Audience:  "self",
		Condition: SkillAllCondition{Subject: "self", Kind: "always", Value: 0},
		Chance:    1000,
		Action:    SkillFWOpGauge,
	})), true
}

// skillAllPart02StateEffects resolves only the same-cell Desc2 state identity.
// Probability, lifetime and audience below come from that level's original
// clause, independent of the generic parser's ordinal pairing. Only the exact
// active-state producer yields; the weapon probability adjustment is downstream
// of that yield and therefore cannot add its historical guessed bonus again.
func skillAllPart02ActiveObserverEffects(key SkillFWSkillKey) []SkillAllEffect {
	switch key.ID {
	case 15017202, 15017204, 15017211, 15017212, 15017213, 15017214:
	default:
		return nil
	}
	if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 6 {
		return nil
	}
	gain := [...]int32{5, 7, 7, 7, 10, 10}[key.Level-1]
	cp := skillAllWhen("ally-attack", SkillAllCondition{Subject: "event-actor", Kind: "has-buff", Value: 0, And: &SkillAllCondition{Subject: "self", Kind: "attack"}}, SkillAllEffect{
		Source:    skillAllPart02I18nEvidence(key.ID, key.Level, "有增益状态的友军攻击时，为自身增加"+itoa32(gain)+"能量值"),
		Phase:     "event",
		Event:     "after-cast",
		OwnerRole: "actor-ally",
		Audience:  "self",
		Chance:    1000,
		Action:    SkillFWOpResource,
		Value:     SkillAllValue{Basis: "flat", Numerator: int64(gain), Denominator: 1},
	})
	if key.ID == 15017213 || key.ID == 15017214 {
		return skillAllMustSequence(cp,
			skillAllWhen("single-hit", SkillAllCondition{Subject: "self", Kind: "design-single"}, SkillAllEffect{
				Source:    skillAllPart02I18nEvidence(key.ID, key.Level, "除自身外友方目标受到单体攻击时，推进自身行动条10%"),
				Phase:     "event",
				Event:     "hit",
				OwnerRole: "target-other-ally",
				Audience:  "self",
				Chance:    1000,
				Action:    SkillFWOpGauge,
				Value:     SkillAllValue{Basis: "flat", Numerator: 100, Denominator: 1},
			}),
		)
	}
	return skillAllMustSequence(cp)
}

func skillAllPart02StateEffects(key SkillFWSkillKey) ([]SkillAllEffect, bool) {
	type stateClause struct {
		item, chance, duration int32
		audience, clause       string
	}
	var clauses []stateClause
	debuff, exactI18n := true, false
	switch key.ID {
	case 15001203, 15001211, 15001212, 15001213, 15001214:
		if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 4 {
			return nil, false
		}
		exactI18n = true
		var atkDownChances [4]int32
		switch key.ID {
		case 15001203:
			atkDownChances = [4]int32{500, 600, 600, 750}
		case 15001211:
			atkDownChances = [4]int32{550, 650, 650, 800}
		case 15001212:
			atkDownChances = [4]int32{650, 750, 750, 900}
		case 15001213, 15001214:
			atkDownChances = [4]int32{750, 850, 850, 1000}
		}
		chance := atkDownChances[key.Level-1]
		provokeChance := [...]int32{750, 850, 850, 1000}[key.Level-1]
		clauses = []stateClause{
			{50999607, provokeChance, 2, "primary", "有" + itoa32(provokeChance/10) + "%的概率对单体敌方目标造成〈挑衅〉状态，持续2回合"},
			{50999201, chance, 2, "enemies", "有" + itoa32(chance/10) + "%的概率对全体敌方目标造成〈攻击力下降〉状态，持续2回合"},
		}
	case 15001781, 15001784:
		enemy := key.ID == 15001784
		if key.Level != 1 || key != SkillFWLiveSkillKey(enemy, key.ID, 1) {
			return nil, false
		}
		chance := int32(500)
		if enemy {
			chance = 1000
		}
		clauses = []stateClause{{50999202, chance, 2, "selected", "有" + itoa32(chance/10) + "%的概率对目标造成防御力下降状态，持续2回合"}}
	case 15002082:
		if key != SkillFWLiveSkillKey(true, 15002082, 1) {
			return nil, false
		}
		clauses = []stateClause{
			{50999209, 750, 2, "selected", "分别有75%的概率对目标造成速度下降和攻击力下降状态，持续2回合"},
			{50999201, 750, 2, "selected", "分别有75%的概率对目标造成速度下降和攻击力下降状态，持续2回合"},
		}
	case 15017202, 15017204, 15017211, 15017212, 15017213, 15017214:
		if key.Space != SkillFWSpaceSkillOverview || key.Level < 1 || key.Level > 6 {
			return nil, false
		}
		debuff, exactI18n = false, true
		clauses = []stateClause{{50999001, 1000, 2, "allies", "赋予全体友方目标〈攻击力上升〉状态，持续2回合"}}
		if key.ID != 15017202 {
			duration := int32(2)
			if key.ID == 15017204 || key.ID == 15017211 {
				duration = 1
			}
			clause := "赋予全体友方目标〈受伤减轻〉状态，持续1回合"
			if duration == 2 {
				clause = "赋予全体友方目标〈攻击力上升〉和〈受伤减轻〉状态，持续2回合"
			}
			clauses = append(clauses, stateClause{50999511, 1000, duration, "allies", clause})
		}
		// 15017214 regeneration remains with its original producer pending the
		// exact heal amount/start-turn consumer; a zero TickValue is not a rule.
	case 15002083:
		if key != SkillFWLiveSkillKey(true, 15002083, 1) {
			return nil, false
		}
		clauses = []stateClause{{50999602, 750, 1, "enemies", "对全体敌方目标各有75%的概率造成眩晕状态，持续1回合"}}
	default:
		return nil, false
	}
	specs := ActiveBuffSpecsForSkill(key.ID, key.Level)
	effects := make([]SkillAllEffect, 0, len(clauses))
	for _, clause := range clauses {
		stateID := int32(0)
		for _, sp := range specs {
			if sp.ItemShowID == clause.item {
				stateID = sp.StateID
				break
			}
		}
		if stateID == 0 {
			return nil, false
		}
		source := skillAllPart02ConfigEvidence(key.ID, key.Level, clause.clause)
		if exactI18n {
			source = skillAllPart02I18nEvidence(key.ID, key.Level, clause.clause)
		}
		effects = append(effects, SkillAllEffect{
			Source: source,
			Phase:  "after-state", Audience: clause.audience,
			Condition: SkillAllCondition{Subject: "self", Kind: "always"},
			Chance:    clause.chance, Action: SkillFWOpApplyStatus,
			StateID: stateID, Duration: clause.duration, Debuff: debuff,
			Replaces: "active-state:" + itoa32(stateID),
		})
	}
	return effects, true
}

type skillAllPart02CellKey struct {
	Overview, Level int32
}

var (
	skillAllPart02RulesOnce sync.Once
	skillAllPart02RulesByID map[skillAllPart02CellKey]SkillAllRule
)

func skillAllPart02AuthoredIndex() map[skillAllPart02CellKey]SkillAllRule {
	skillAllPart02RulesOnce.Do(func() {
		skillAllPart02RulesByID = make(map[skillAllPart02CellKey]SkillAllRule, len(skillAllPart02AuthoredRules))
		for _, authored := range skillAllPart02AuthoredRules {
			k := skillAllPart02CellKey{Overview: authored.Overview, Level: authored.Level}
			if _, dup := skillAllPart02RulesByID[k]; dup {
				log.Printf("[COMBAT] WARN: duplicate part02 authoring key: overview=%d level=%d", k.Overview, k.Level)
				continue
			}
			effects := make([]SkillAllEffect, len(authored.Effects))
			copy(effects, authored.Effects)
			skillAllPart02RulesByID[k] = SkillAllRule{Effects: effects}
		}
	})
	return skillAllPart02RulesByID
}

// SkillAllPart02AuthoredCells returns the exact keys this partition authors, in
// table order. Tests and the ledger use it; it never invents a key.
func SkillAllPart02AuthoredCells() []skillAllPart02CellKey {
	var out []skillAllPart02CellKey
	for _, authored := range skillAllPart02AuthoredRules {
		out = append(out, skillAllPart02CellKey{Overview: authored.Overview, Level: authored.Level})
	}
	return out
}

// skillAllPart02LevelCell is one frozen per-level structural expectation.
type skillAllPart02LevelCell struct {
	Overview, Level, CompatMax int32
	Sums, Passive, Desc2       []int32
	CD                         int32
}

var (
	skillAllPart02GridOnce sync.Once
	skillAllPart02GridByID map[skillAllPart02CellKey]skillAllPart02LevelCell
)

// skillAllPart02LevelCells parses the frozen 1974-cell structure table. It is
// data, not a second registry: no production consumer reads it.
func skillAllPart02LevelCells() map[skillAllPart02CellKey]skillAllPart02LevelCell {
	skillAllPart02GridOnce.Do(func() {
		skillAllPart02GridByID = make(map[skillAllPart02CellKey]skillAllPart02LevelCell, 2048)
		for _, line := range strings.Split(skillAllPart02LevelGrid, "\n") {
			fields := strings.Fields(line)
			if len(fields) != 7 {
				continue
			}
			cell := skillAllPart02LevelCell{
				Overview:  skillAllPart02Atoi(fields[0]),
				Level:     skillAllPart02Atoi(fields[1]),
				CompatMax: skillAllPart02Atoi(fields[2]),
				Sums:      skillAllPart02IDList(fields[3]),
				CD:        skillAllPart02Atoi(fields[4]),
				Passive:   skillAllPart02IDList(fields[5]),
				Desc2:     skillAllPart02IDList(fields[6]),
			}
			skillAllPart02GridByID[skillAllPart02CellKey{Overview: cell.Overview, Level: cell.Level}] = cell
		}
	})
	return skillAllPart02GridByID
}

func skillAllPart02Atoi(s string) int32 {
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0
	}
	return int32(v)
}

func skillAllPart02IDList(s string) []int32 {
	if s == "" || s == "0" {
		return nil
	}
	parts := strings.Split(s, ";")
	out := make([]int32, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		out = append(out, skillAllPart02Atoi(p))
	}
	return out
}

// SkillAllPart02LevelCell exposes the frozen structure of one exact cell so the
// engineering test can compare it with the live config manager.
func SkillAllPart02LevelCell(overview, level int32) (skillAllPart02LevelCell, bool) {
	cell, ok := skillAllPart02LevelCells()[skillAllPart02CellKey{Overview: overview, Level: level}]
	return cell, ok
}
