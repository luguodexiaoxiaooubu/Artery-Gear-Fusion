package combat

// SkillFW bridge sources — 只读适配：定义源 / 经济口径 / 身份翻译（L0/L1 数据接入）。
//
// 文件组归属：组合根装配时所需的真实只读适配。行为实现不在本文件：
//   - 定义源即冻结期编译产物 *SkillFWRegistry（已实现 SkillFWDefinitionSource，
//     见文件尾编译期断言；本文件不另包一层）。
//   - 经济口径 SkillFWTableEconomy 为“表”形态：生产装配时由 main/组合根把配表
//     cost 列灌入，未灌入（缺 key）即零费用 + 非阻断 UnknownDeferred 注记——
//     不伪造费用口径，不把夹具常数塞进生产路径。收益（cpGain 等）无配表证据，
//     生产表一律不带收益；离线候选用例的收益由测试显式注入。
//   - 身份翻译 SkillFWActorTranslator 只读冻结装配（loadout）与注入的双方侧字串，
//     AgID→单位这类旧引擎有状态查找不在此列（生产接线缺口，见 IMPLEMENTATION_REPORT）。
//   - 技能 stage 身份（sum/branch）由 SkillFWStageResolver 注入：当前仅离线表实现；
//     未解析即拒绝组包（不猜 sum/branch 口径）。

// SkillFWTableEconomy 只读经济表：cost 列快照（key→费用行）。
type SkillFWTableEconomy struct {
	Cost map[SkillFWSkillKey][]SkillFWCommitLine
}

// SkillFWNewTableEconomy 构造经济表（nil map 视为空表）。
func SkillFWNewTableEconomy(cost map[SkillFWSkillKey][]SkillFWCommitLine) *SkillFWTableEconomy {
	if cost == nil {
		cost = make(map[SkillFWSkillKey][]SkillFWCommitLine)
	}
	return &SkillFWTableEconomy{Cost: cost}
}

// SkillFWEconomy 实现 SkillFWEconomySource：只读查表。缺 key 不拒绝 cast，
// 按零费用放行并附非阻断 UnknownDeferred（旧路未知技能同样不收费，见 engine_skill 门控注释）。
func (t *SkillFWTableEconomy) SkillFWEconomy(key SkillFWSkillKey, level int32) (SkillFWCastEconomy, []SkillFWIssue) {
	if t == nil {
		return SkillFWCastEconomy{}, []SkillFWIssue{SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeMissingRow,
			SkillFWEffectKey{Skill: key}, "economy table not installed", true)}
	}
	lines, ok := t.Cost[key]
	if !ok {
		return SkillFWCastEconomy{}, []SkillFWIssue{SkillFWNewIssue(SkillFWClsUnknownDeferred, SkillFWCodeUnknownDomain,
			SkillFWEffectKey{Skill: key}, "no cost row for skill; zero cost applied (unproven)", false)}
	}
	out := SkillFWCastEconomy{}
	if lines != nil {
		out.Cost = append([]SkillFWCommitLine{}, lines...)
	}
	_ = level
	return out, nil
}

// SkillFWActorTranslator 侧字串 ↔ ActorRef 与技能键 ↔ 槽位绑定的只读翻译。
// 数据源：冻结装配（loadout）+ 注入的双方侧字串；不读旧引擎、不读配表。
type SkillFWActorTranslator struct {
	playerSide string
	enemySide  string
	bySidePos  map[string]map[int32]SkillFWActorRef
	byActor    map[SkillFWActorRef]SkillFWAssemblyResult
}

// SkillFWNewActorTranslator 构造翻译器：side 字串为空即拒绝构造（无缺省侧）。
func SkillFWNewActorTranslator(loadout SkillFWResolvedLoadout, playerSide, enemySide string) (*SkillFWActorTranslator, []SkillFWIssue) {
	if playerSide == "" || enemySide == "" {
		return nil, []SkillFWIssue{SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain,
			SkillFWEffectKey{}, "actor translator requires both side strings", true)}
	}
	t := &SkillFWActorTranslator{
		playerSide: playerSide,
		enemySide:  enemySide,
		bySidePos:  map[string]map[int32]SkillFWActorRef{playerSide: {}, enemySide: {}},
		byActor:    make(map[SkillFWActorRef]SkillFWAssemblyResult, len(loadout.Units)),
	}
	for _, u := range loadout.Units {
		side, ok := t.SkillFWSideString(u.Actor)
		if !ok {
			return nil, []SkillFWIssue{SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain,
				SkillFWEffectKey{}, "loadout actor side is neither player nor enemy", true)}
		}
		t.bySidePos[side][int32(u.Actor.Pos)] = u.Actor
		t.byActor[u.Actor] = u
	}
	return t, nil
}

// SkillFWSideString ActorRef → 侧字串（Side==1 为玩家侧；其余一律敌方，无第三侧）。
func (t *SkillFWActorTranslator) SkillFWSideString(ref SkillFWActorRef) (string, bool) {
	if t == nil {
		return "", false
	}
	if ref.Side == 1 {
		return t.playerSide, true
	}
	if ref.Side == 2 {
		return t.enemySide, true
	}
	return "", false
}

// SkillFWResolveActor 侧字串 + pos → ActorRef（Gen 含在内；只读冻结装配）。
func (t *SkillFWActorTranslator) SkillFWResolveActor(side string, pos int32) (SkillFWActorRef, bool) {
	if t == nil {
		return SkillFWActorRef{}, false
	}
	ref, ok := t.bySidePos[side][pos]
	return ref, ok
}

// skillFWCastBindingContains 冻结 FinalBinding 是否含该技能（主技能或已生效副槽）。
func skillFWCastBindingContains(b SkillFWFinalBinding, key SkillFWSkillKey) bool {
	if b.Main == key {
		return true
	}
	for _, s := range b.Slots {
		if s == key {
			return true
		}
	}
	return false
}

// SkillFWResolveSkill 技能键 → 该单位冻结绑定内的 (overviewID, level)。
// overviewID 取自 SourceSlot（存档源），level 取自同槽；绑定外技能返回 false。
func (t *SkillFWActorTranslator) SkillFWResolveSkill(actor SkillFWActorRef, key SkillFWSkillKey) (int32, int32, bool) {
	if t == nil {
		return 0, 0, false
	}
	u, ok := t.byActor[actor]
	if !ok || !skillFWCastBindingContains(u.Final, key) {
		return 0, 0, false
	}
	return u.Source.OverviewID, u.Source.Level, true
}

// SkillFWStageResolver 技能键 → stage 身份（sum/branch）。实现由调用方注入；
// 当前仅离线表实现；生产未注入即组包拒绝（见 network 映射）。
type SkillFWStageResolver func(key SkillFWSkillKey) (sumID, branchID int32, ok bool)

// SkillFWTableStageResolver 离线 stage 表（测试/离线候选显式注入，adopted 证据）。
func SkillFWTableStageResolver(table map[SkillFWSkillKey][2]int32) SkillFWStageResolver {
	return func(key SkillFWSkillKey) (int32, int32, bool) {
		if table == nil {
			return 0, 0, false
		}
		ids, ok := table[key]
		if !ok {
			return 0, 0, false
		}
		return ids[0], ids[1], true
	}
}

// 编译期断言：冻结 Registry 即定义源，不另包适配层。
var _ SkillFWDefinitionSource = (*SkillFWRegistry)(nil)

// 编译期断言：只读经济表满足编排的经济形态。
var _ SkillFWEconomySource = (*SkillFWTableEconomy)(nil).SkillFWEconomy
