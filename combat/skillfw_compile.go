package combat

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sort"
)

// SkillFW rule compiler & static EnableGate — RULE_MODEL §§1–2/4–6 (L0 def).
//
// 编译器只处理离线结构化输入，产出深拷贝的不可变 SkillFWDefinition 与唯一 RuleVersion
// （SemanticIdentity = 全量内容 SHA-256，DisplayDate 只进 DisplayName）。
// 启用门纯粹基于结构化字段与逐轴 SkillFWAxisTags 判定，不在运行时用文案正则决定业务。

// 已登记的 SkillFWEffectKind 集合（完整定义期分类；SkillFWEffectUnknown 在 skillfw_types.go）。
const (
	SkillFWEffectDamage    SkillFWEffectKind = "damage"
	SkillFWEffectHeal      SkillFWEffectKind = "heal"
	SkillFWEffectShield    SkillFWEffectKind = "shield"
	SkillFWEffectGauge     SkillFWEffectKind = "gauge"
	SkillFWEffectStatus    SkillFWEffectKind = "status"
	SkillFWEffectSummon    SkillFWEffectKind = "summon"
	SkillFWEffectMorph     SkillFWEffectKind = "morph"
	SkillFWEffectDispel    SkillFWEffectKind = "dispel"
	SkillFWEffectRevive    SkillFWEffectKind = "revive"
	SkillFWEffectExtraTurn SkillFWEffectKind = "extraTurn"
)

// 已登记的 SkillFWTiming 集合。
const (
	SkillFWTimingOnCast  SkillFWTiming = "onCast"
	SkillFWTimingOnHit   SkillFWTiming = "onHit"
	SkillFWTimingOnTick  SkillFWTiming = "onTick"
	SkillFWTimingOnDeath SkillFWTiming = "onDeath"
	SkillFWTimingOnWave  SkillFWTiming = "onWave"
	SkillFWTimingUnknown SkillFWTiming = SkillFWUnknownDeferred
)

// SkillFWCondUnconditional 显式登记的“无条件”条件引用（R-14：空 Conditions 不等于无条件）。
const SkillFWCondUnconditional SkillFWConditionRef = "unconditional"

// SkillFWSplitState 定义编译产物内多效果拆分状态（Q-01）。
type SkillFWSplitState string

const (
	SkillFWSplitDone    SkillFWSplitState = "split"
	SkillFWSplitUnsplit SkillFWSplitState = "unsplit"
	SkillFWSplitUnknown SkillFWSplitState = SkillFWUnknownDeferred
)

// SkillFWFieldProvenance 字段级来源与口径标注（RULE_MODEL §2.1）。
type SkillFWFieldProvenance struct {
	Field    string
	Source   SkillFWSourceRef
	Tag      SkillFWTextTag
	Evidence SkillFWEvidenceState
}

// SkillFWCompileEffectInput 单条效果的结构化编译输入。
type SkillFWCompileEffectInput struct {
	Kind               SkillFWEffectKind
	Targets            SkillFWTargetSelector
	EmptyPoolPolicy    string // abort | skip | fail；空即 fail-closed
	Condition          SkillFWConditionRef
	Timing             SkillFWTiming
	Chance             SkillFWChancePolicy
	Payload            SkillFWPayload
	Tags               SkillFWAxisTags
	Evidence           SkillFWEvidenceState
	SplitState         SkillFWSplitState
	SpecialGateFrozen  bool
	CandidateAsApplied bool
	FieldSources       []SkillFWFieldProvenance
}

// SkillFWCompileSkillInput 单个技能的结构化编译输入。
type SkillFWCompileSkillInput struct {
	Key           SkillFWSkillKey
	MaxLevel      int32 // R2: <=0 时最大合法等级为 1，越界拒绝、不借邻级
	RowExists     bool
	UnknownDomain bool
	Sources       []SkillFWSourceRef
	Conditions    []SkillFWConditionSpec
	Effects       []SkillFWCompileEffectInput
	CandidateOnly bool
	AppliedBy     string
}

// SkillFWCompileInput 离线编译输入包。
type SkillFWCompileInput struct {
	SnapshotID             string
	CompilerVersion        string
	RuleSchemaVersion      string
	AdoptedInterpretations []string
	DisplayDate            string // YYYYMMDD，仅进 DisplayName，不进 SemanticIdentity
	FrozenAt               string
	Provenance             []SkillFWSourceRef
	RegisteredConditions   []SkillFWConditionRef
	Skills                 []SkillFWCompileSkillInput
}

// SkillFWCompileTraceEdge 配置行到 EffectSpec 的编译溯源边（只作调试，不进运行时分支）。
type SkillFWCompileTraceEdge struct {
	Skill      SkillFWSkillKey
	Effect     SkillFWEffectKey
	SplitState SkillFWSplitState
	Fields     []SkillFWFieldProvenance
}

// SkillFWCompileOutput 离线编译输出。
type SkillFWCompileOutput struct {
	Defs      []SkillFWImmutableDefinition
	Decisions []SkillFWEnableDecision
	Rules     SkillFWRuleVersion
	Trace     []SkillFWCompileTraceEdge
	Issues    []SkillFWIssue
}

// SkillFWIsLevelLegal 按 R2 判定技能等级是否合法（maxLevel<=0 → 仅 level==1 合法，越界不借邻级）。
func SkillFWIsLevelLegal(level, maxLevel int32) bool {
	if level < 1 {
		return false
	}
	if maxLevel <= 0 {
		return level == 1
	}
	return level <= maxLevel
}

func skillFWEffectKindKnown(k SkillFWEffectKind) bool {
	switch k {
	case SkillFWEffectDamage, SkillFWEffectHeal, SkillFWEffectShield,
		SkillFWEffectGauge, SkillFWEffectStatus, SkillFWEffectSummon,
		SkillFWEffectMorph, SkillFWEffectDispel, SkillFWEffectRevive,
		SkillFWEffectExtraTurn:
		return true
	}
	return false
}

func skillFWTimingKnown(t SkillFWTiming) bool {
	switch t {
	case SkillFWTimingOnCast, SkillFWTimingOnHit, SkillFWTimingOnTick,
		SkillFWTimingOnDeath, SkillFWTimingOnWave:
		return true
	}
	return false
}

func skillFWHasSpecialGateTag(tags SkillFWAxisTags) bool {
	return tags.Damage == SkillFWTxtFrozenSpecialGate ||
		tags.Gauge == SkillFWTxtFrozenSpecialGate ||
		tags.Heal == SkillFWTxtFrozenSpecialGate ||
		tags.Shield == SkillFWTxtFrozenSpecialGate ||
		tags.Chance == SkillFWTxtFrozenSpecialGate ||
		tags.Duration == SkillFWTxtFrozenSpecialGate ||
		tags.Condition == SkillFWTxtFrozenSpecialGate
}

func skillFWPrimaryAxisTag(kind SkillFWEffectKind, tags SkillFWAxisTags) (SkillFWTextTag, bool) {
	switch kind {
	case SkillFWEffectDamage:
		return tags.Damage, true
	case SkillFWEffectHeal:
		return tags.Heal, true
	case SkillFWEffectShield:
		return tags.Shield, true
	case SkillFWEffectGauge:
		return tags.Gauge, true
	case SkillFWEffectStatus:
		return tags.Duration, true
	default:
		return "", false
	}
}

func skillFWDeriveSkillTextTag(effects []SkillFWEffectSpec) SkillFWTextTag {
	if len(effects) == 0 {
		return SkillFWTxtNone
	}
	hasUnknown := false
	hasNone := false
	hasDefault := false
	hasOverride := false
	for _, eff := range effects {
		if skillFWHasSpecialGateTag(eff.Tags) {
			return SkillFWTxtFrozenSpecialGate
		}
		all := []SkillFWTextTag{
			eff.Tags.Damage, eff.Tags.Gauge, eff.Tags.Heal,
			eff.Tags.Shield, eff.Tags.Chance, eff.Tags.Duration, eff.Tags.Condition,
		}
		for _, tag := range all {
			switch tag {
			case SkillFWTxtNone:
				hasNone = true
			case SkillFWTxtUnknown:
				hasUnknown = true
			case SkillFWTxtImplDefault100, SkillFWTxtImplDefault1:
				hasDefault = true
			case SkillFWTxtOverride:
				hasOverride = true
			}
		}
	}
	if hasNone {
		return SkillFWTxtNone
	}
	if hasUnknown {
		return SkillFWTxtUnknown
	}
	if hasDefault {
		return SkillFWTxtImplDefault100
	}
	if hasOverride {
		return SkillFWTxtOverride
	}
	return SkillFWTxtExplicit
}

func skillFWBuildRegisteredConditions(extra []SkillFWConditionRef) map[SkillFWConditionRef]bool {
	m := map[SkillFWConditionRef]bool{
		SkillFWCondUnconditional: true,
	}
	for _, c := range extra {
		if c != "" && c != SkillFWUnknownDeferred {
			m[c] = true
		}
	}
	return m
}

func skillFWComputeRuleVersion(in SkillFWCompileInput, sortedSkills []SkillFWCompileSkillInput) SkillFWRuleVersion {
	h := sha256.New()
	writeStr := func(s string) {
		var lenBuf [4]byte
		binary.LittleEndian.PutUint32(lenBuf[:], uint32(len(s)))
		_, _ = h.Write(lenBuf[:])
		_, _ = h.Write([]byte(s))
	}
	writeI32 := func(v int32) {
		var buf [4]byte
		binary.LittleEndian.PutUint32(buf[:], uint32(v))
		_, _ = h.Write(buf[:])
	}
	writeI64 := func(v int64) {
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], uint64(v))
		_, _ = h.Write(buf[:])
	}
	writeBool := func(b bool) {
		if b {
			_, _ = h.Write([]byte{1})
		} else {
			_, _ = h.Write([]byte{0})
		}
	}

	// 注意：DisplayDate 与 FrozenAt 均不参与 SemanticIdentity 计算（R-16）。
	writeStr(in.SnapshotID)
	writeStr(in.CompilerVersion)
	writeStr(in.RuleSchemaVersion)

	adopted := make([]string, len(in.AdoptedInterpretations))
	copy(adopted, in.AdoptedInterpretations)
	sort.Strings(adopted)
	writeI32(int32(len(adopted)))
	for _, item := range adopted {
		writeStr(item)
	}

	regConds := make([]string, 0, len(in.RegisteredConditions))
	for _, c := range in.RegisteredConditions {
		regConds = append(regConds, string(c))
	}
	sort.Strings(regConds)
	writeI32(int32(len(regConds)))
	for _, c := range regConds {
		writeStr(c)
	}

	writeI32(int32(len(sortedSkills)))
	for _, sk := range sortedSkills {
		writeStr(string(sk.Key.Space))
		writeI32(sk.Key.ID)
		writeI32(sk.Key.Level)
		writeI32(sk.MaxLevel)
		writeBool(sk.RowExists)
		writeBool(sk.UnknownDomain)
		writeBool(sk.CandidateOnly)
		writeStr(sk.AppliedBy)

		writeI32(int32(len(sk.Sources)))
		for _, src := range sk.Sources {
			writeStr(string(src.Kind))
			writeStr(src.Path)
			writeStr(src.Hash)
			writeStr(src.Version)
			writeStr(string(src.State))
			writeStr(src.AdoptedInterpretation)
		}

		writeI32(int32(len(sk.Conditions)))
		for _, cond := range sk.Conditions {
			writeStr(string(cond.Ref))
			writeStr(string(cond.Evidence))
		}

		writeI32(int32(len(sk.Effects)))
		for _, eff := range sk.Effects {
			writeStr(string(eff.Kind))
			writeStr(eff.Targets.Kind)
			writeI32(eff.Targets.Count)
			writeStr(eff.EmptyPoolPolicy)
			writeStr(string(eff.Condition))
			writeStr(string(eff.Timing))
			writeI32(eff.Chance.Permille)
			writeStr(string(eff.Evidence))
			writeStr(string(eff.SplitState))
			writeBool(eff.SpecialGateFrozen)
			writeBool(eff.CandidateAsApplied)
			writeStr(string(eff.Tags.Damage))
			writeStr(string(eff.Tags.Gauge))
			writeStr(string(eff.Tags.Heal))
			writeStr(string(eff.Tags.Shield))
			writeStr(string(eff.Tags.CP))
			writeStr(string(eff.Tags.Chance))
			writeStr(string(eff.Tags.Duration))
			writeStr(string(eff.Tags.Condition))
			if eff.Payload.Damage != nil {
				writeBool(true)
				writeI64(eff.Payload.Damage.Value)
			} else {
				writeBool(false)
			}
			if eff.Payload.Gauge != nil {
				writeBool(true)
				writeI64(eff.Payload.Gauge.Value)
			} else {
				writeBool(false)
			}
			if eff.Payload.Heal != nil {
				writeBool(true)
				writeI64(eff.Payload.Heal.Value)
			} else {
				writeBool(false)
			}
			if eff.Payload.Shield != nil {
				writeBool(true)
				writeI64(eff.Payload.Shield.Value)
			} else {
				writeBool(false)
			}
			if eff.Payload.CP != nil {
				writeBool(true)
				writeI64(eff.Payload.CP.Value)
			} else {
				writeBool(false)
			}
			writeStr(skillAllPayloadIdentity(eff.Payload.All))
			writeI32(int32(len(eff.Payload.RawTextNumbers)))
			for _, n := range eff.Payload.RawTextNumbers {
				writeI32(n)
			}
			writeI32(int32(len(eff.Payload.Mods)))
			for _, mod := range eff.Payload.Mods {
				writeStr(mod.Kind)
				writeI64(mod.Value)
			}
		}
	}

	semID := "sha256:" + hex.EncodeToString(h.Sum(nil))
	datePart := in.DisplayDate
	if datePart == "" {
		datePart = "undated"
	}
	display := fmt.Sprintf("rv-%s-%s", datePart, semID[7:15])

	prov := make([]SkillFWSourceRef, len(in.Provenance))
	copy(prov, in.Provenance)

	return SkillFWRuleVersion{
		DisplayName:      display,
		SemanticIdentity: semID,
		CacheKey:         semID,
		Provenance:       prov,
		FrozenAt:         in.FrozenAt,
	}
}

// SkillFWCompile 执行作者期离线规则编译，返回深拷贝的不可变定义批与启用门结果。
func SkillFWCompile(in SkillFWCompileInput) (SkillFWCompileOutput, []SkillFWIssue) {
	var allIssues []SkillFWIssue
	if in.SnapshotID == "" || in.CompilerVersion == "" || in.RuleSchemaVersion == "" {
		allIssues = append(allIssues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeUnknownDomain,
			SkillFWEffectKey{},
			"compile input requires snapshot, compiler version, and rule schema version",
			true,
		))
	}

	sortedSkills := make([]SkillFWCompileSkillInput, len(in.Skills))
	copy(sortedSkills, in.Skills)
	sort.Slice(sortedSkills, func(i, j int) bool {
		a, b := sortedSkills[i].Key, sortedSkills[j].Key
		if a.Space != b.Space {
			return a.Space < b.Space
		}
		if a.ID != b.ID {
			return a.ID < b.ID
		}
		return a.Level < b.Level
	})

	// Direct compiler callers can supply raw payloads without going through
	// skillAllCompileRule. Never hash or freeze a cyclic condition chain.
	valid := sortedSkills[:0]
	for _, sk := range sortedSkills {
		slot, why := skillAllFirstDependency(len(sk.Effects), func(i int) *SkillAllEffect { return sk.Effects[i].Payload.All })
		if why != "" {
			allIssues = append(allIssues, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, SkillFWEffectKey{Skill: sk.Key, Slot: uint16(slot)}, why, true))
			continue
		}
		valid = append(valid, sk)
	}
	sortedSkills = valid
	rules := skillFWComputeRuleVersion(in, sortedSkills)
	regConds := skillFWBuildRegisteredConditions(in.RegisteredConditions)

	out := SkillFWCompileOutput{
		Defs:      make([]SkillFWImmutableDefinition, 0, len(sortedSkills)),
		Decisions: make([]SkillFWEnableDecision, 0, len(sortedSkills)),
		Rules:     SkillFWCloneRuleVersion(rules),
	}

	for _, sk := range sortedSkills {
		var skillCompileIssues []SkillFWIssue
		baseEffectKey := SkillFWEffectKey{Skill: sk.Key}

		skillCompileIssues = append(skillCompileIssues, SkillFWValidateSkillKey(sk.Key)...)
		if !SkillFWIsLevelLegal(sk.Key.Level, sk.MaxLevel) {
			skillCompileIssues = append(skillCompileIssues, SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeUnknownDomain,
				baseEffectKey,
				fmt.Sprintf("illegal skill level %d for maxLevel %d", sk.Key.Level, sk.MaxLevel),
				true,
			))
		}
		if !sk.RowExists {
			skillCompileIssues = append(skillCompileIssues, SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeMissingRow,
				baseEffectKey,
				"referenced config row missing",
				true,
			))
		}
		if sk.UnknownDomain {
			skillCompileIssues = append(skillCompileIssues, SkillFWNewIssue(
				SkillFWClsUnknownDeferred,
				SkillFWCodeUnknownDomain,
				baseEffectKey,
				"skill belongs to unverified/unknown domain",
				true,
			))
		}

		sources := make([]SkillFWSourceRef, len(sk.Sources))
		copy(sources, sk.Sources)
		conditions := make([]SkillFWConditionSpec, len(sk.Conditions))
		copy(conditions, sk.Conditions)

		// 校验已声明 ConditionSpec 是否都在编译期已登记条件集合中。
		for i := range conditions {
			if conditions[i].Ref == "" || conditions[i].Ref == SkillFWUnknownDeferred {
				continue
			}
			if !regConds[conditions[i].Ref] {
				conditions[i].Evidence = SkillFWEvUnknown
				skillCompileIssues = append(skillCompileIssues, SkillFWNewIssue(
					SkillFWClsValidation,
					SkillFWCodeConditionUnreg,
					baseEffectKey,
					fmt.Sprintf("condition %q not registered", conditions[i].Ref),
					true,
				))
			}
		}

		effects := make([]SkillFWEffectSpec, len(sk.Effects))
		candidateEffects := make([]SkillFWEffectKey, len(sk.Effects))
		appliedEffects := make([]SkillFWEffectKey, 0, len(sk.Effects))
		fieldProvMap := make(map[SkillFWEffectKey][]SkillFWFieldProvenance, len(sk.Effects))
		splitMap := make(map[SkillFWEffectKey]SkillFWSplitState, len(sk.Effects))
		effectCompileIssues := make([][]SkillFWIssue, len(sk.Effects))

		for i, effIn := range sk.Effects {
			ek := SkillFWEffectKey{Skill: sk.Key, Slot: uint16(i)}
			tags := effIn.Tags
			if effIn.SpecialGateFrozen {
				tags.Condition = SkillFWTxtFrozenSpecialGate
			}
			spec := SkillFWEffectSpec{
				Key:       ek,
				Kind:      effIn.Kind,
				Targets:   effIn.Targets,
				Condition: effIn.Condition,
				Timing:    effIn.Timing,
				Chance:    effIn.Chance,
				Payload:   SkillFWClonePayload(effIn.Payload),
				Tags:      tags,
				EmptyPool: SkillFWEmptyPoolPolicy(effIn.EmptyPoolPolicy),
				Evidence:  effIn.Evidence,
			}
			effects[i] = spec
			candidateEffects[i] = ek

			splitState := effIn.SplitState
			if splitState == "" {
				splitState = SkillFWSplitDone
			}
			splitMap[ek] = splitState

			if len(effIn.FieldSources) > 0 {
				fpCopy := make([]SkillFWFieldProvenance, len(effIn.FieldSources))
				copy(fpCopy, effIn.FieldSources)
				fieldProvMap[ek] = fpCopy
				for _, fp := range fpCopy {
					if fp.Source.Hash == "" {
						effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
							SkillFWClsValidation,
							SkillFWCodeUnknownDomain,
							ek,
							fmt.Sprintf("field %q source hash must not be empty (use %q if unavailable)", fp.Field, SkillFWUnknownDeferred),
							true,
						))
					}
					if fp.Evidence == SkillFWEvNone || fp.Tag == SkillFWTxtNone {
						effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
							SkillFWClsValidation,
							SkillFWCodeNoText,
							ek,
							fmt.Sprintf("field %q has no text source", fp.Field),
							true,
						))
					} else if fp.Evidence == SkillFWEvUnknown || fp.Tag == SkillFWTxtUnknown {
						effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
							SkillFWClsUnknownDeferred,
							SkillFWCodeUnknownDomain,
							ek,
							fmt.Sprintf("field %q evidence is unknown", fp.Field),
							true,
						))
					}
				}
			}

			if effIn.EmptyPoolPolicy == "" {
				effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
					SkillFWClsUnknownDeferred,
					SkillFWCodeUnknownDomain,
					ek,
					"empty target pool policy must be explicit (fail-closed)",
					true,
				))
			} else {
				switch SkillFWEmptyPoolPolicy(effIn.EmptyPoolPolicy) {
				case SkillFWEmptyPoolSkip, SkillFWEmptyPoolAbort, SkillFWEmptyPoolFail:
				default:
					effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
						SkillFWClsValidation,
						SkillFWCodeUnknownDomain,
						ek,
						"empty target pool policy "+effIn.EmptyPoolPolicy+" is not skip|abort|fail",
						true,
					))
				}
			}
			if effIn.Condition != "" && effIn.Condition != SkillFWUnknownDeferred && !regConds[effIn.Condition] {
				effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
					SkillFWClsValidation,
					SkillFWCodeConditionUnreg,
					ek,
					fmt.Sprintf("effect condition %q not registered", effIn.Condition),
					true,
				))
			}
			if splitState == SkillFWSplitUnsplit {
				effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
					SkillFWClsUnknownDeferred,
					SkillFWCodeUnknownDomain,
					ek,
					"effect text is unsplit candidate (U1)",
					true,
				))
			}
			if effIn.CandidateAsApplied {
				effectCompileIssues[i] = append(effectCompileIssues[i], SkillFWNewIssue(
					SkillFWClsValidation,
					SkillFWCodeCandidateAsApplied,
					ek,
					"candidate effect promoted directly as applied without authoring decision",
					true,
				))
				appliedEffects = append(appliedEffects, ek)
			}

			out.Trace = append(out.Trace, SkillFWCompileTraceEdge{
				Skill:      sk.Key,
				Effect:     ek,
				SplitState: splitState,
				Fields:     fieldProvMap[ek],
			})
		}

		// 构建临时定义先跑逐效果静态 EnableGate，仅将通过门控（且非 CandidateOnly/unsplit）的落子写入 AppliedSet。
		appliedBy := sk.AppliedBy
		if appliedBy == "" && !sk.CandidateOnly {
			appliedBy = "compile_authoring_gate"
		}
		draftDef := SkillFWDefinition{
			Key:            sk.Key,
			RuleVersion:    SkillFWCloneRuleVersion(rules),
			Sources:        sources,
			DerivedTextTag: skillFWDeriveSkillTextTag(effects),
			Conditions:     conditions,
			Effects:        effects,
			Candidates:     SkillFWCandidateSet{Effects: candidateEffects},
			Applied:        SkillFWAppliedSet{Effects: appliedEffects, DecidedBy: appliedBy},
		}

		if !sk.CandidateOnly && !skillFWHasBlockingIssue(skillCompileIssues) {
			gateDecisions, _ := skillFWEnableGateEffectsInternal(draftDef, regConds, false)
			for i, dec := range gateDecisions {
				if dec.Enabled && !skillFWHasBlockingIssue(effectCompileIssues[i]) && !sk.Effects[i].CandidateAsApplied {
					appliedEffects = append(appliedEffects, effects[i].Key)
				}
			}
			draftDef.Applied.Effects = appliedEffects
		}

		// 最终逐效果裁决（含编译期问题）。
		rawEffectDecisions, _ := skillFWEnableGateEffectsInternal(draftDef, regConds, true)
		finalEffectDecisions := make([]SkillFWEnableDecision, len(rawEffectDecisions))
		var skillAggIssues []SkillFWIssue
		skillAggIssues = append(skillAggIssues, skillCompileIssues...)

		for i, dec := range rawEffectDecisions {
			merged := make([]SkillFWIssue, 0, len(skillCompileIssues)+len(effectCompileIssues[i])+len(dec.Issues))
			merged = append(merged, skillCompileIssues...)
			merged = append(merged, effectCompileIssues[i]...)
			merged = append(merged, dec.Issues...)
			finalEffectDecisions[i] = skillFWDecision(dec.Key, !skillFWHasBlockingIssue(merged), merged)
			skillAggIssues = append(skillAggIssues, effectCompileIssues[i]...)
			skillAggIssues = append(skillAggIssues, dec.Issues...)
		}
		if len(rawEffectDecisions) == 0 {
			// 0 条效果时，仍以 skillCompileIssues + draftDef 级 Gate 结果汇总。
			skillDec, _ := skillFWEnableGateSkillInternal(draftDef, regConds)
			skillAggIssues = append(skillAggIssues, skillDec.Issues...)
		}

		skillDecision := skillFWBuildSkillGateDecision(baseEffectKey, finalEffectDecisions, skillAggIssues)

		imm := skillFWNewImmutableDefinition(draftDef, skillDecision, finalEffectDecisions, fieldProvMap, splitMap)
		out.Defs = append(out.Defs, imm)
		out.Decisions = append(out.Decisions, SkillFWCloneEnableDecision(skillDecision))
		allIssues = append(allIssues, skillAggIssues...)
	}

	out.Issues = allIssues
	return out, allIssues
}

// SkillFWEnableGate 对 SkillFWDefinition 执行 9 条静态启用门检查（不读战斗状态、不依赖 DerivedTextTag、不用文本正则）。
func SkillFWEnableGate(def SkillFWDefinition) (SkillFWEnableDecision, []SkillFWIssue) {
	return skillFWEnableGateSkillInternal(def, skillFWBuildRegisteredConditions(nil))
}

// SkillFWEnableGateEffects 返回逐 EffectSpec 的启用门裁决（支持同技能内 S#0=new / S#1=legacy，ASSEMBLY §8 基线序列 A）。
func SkillFWEnableGateEffects(def SkillFWDefinition) ([]SkillFWEnableDecision, []SkillFWIssue) {
	return skillFWEnableGateEffectsInternal(def, skillFWBuildRegisteredConditions(nil), true)
}

func skillFWEnableGateSkillInternal(def SkillFWDefinition, regConds map[SkillFWConditionRef]bool) (SkillFWEnableDecision, []SkillFWIssue) {
	effDecs, allIssues := skillFWEnableGateEffectsInternal(def, regConds, true)
	return skillFWBuildSkillGateDecision(SkillFWEffectKey{Skill: def.Key}, effDecs, allIssues), allIssues
}

func skillFWEnableGateEffectsInternal(def SkillFWDefinition, regConds map[SkillFWConditionRef]bool, checkApplied bool) ([]SkillFWEnableDecision, []SkillFWIssue) {
	skillLevelIssues := skillFWCheckDefinitionHeader(def)

	if len(def.Effects) == 0 {
		skillLevelIssues = append(skillLevelIssues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeMissingRow,
			SkillFWEffectKey{Skill: def.Key},
			"skill definition contains no effects",
			true,
		))
		return nil, skillLevelIssues
	}

	// 建立 Conditions 索引与 Effects 索引。
	condMap := make(map[SkillFWConditionRef]SkillFWConditionSpec, len(def.Conditions))
	for _, c := range def.Conditions {
		condMap[c.Ref] = c
	}

	effectByKey := make(map[SkillFWEffectKey]int, len(def.Effects))
	perEffectIssues := make([][]SkillFWIssue, len(def.Effects))
	for i, eff := range def.Effects {
		effectByKey[eff.Key] = i
		perEffectIssues[i] = skillFWCheckSingleEffect(def, eff, condMap, regConds)
		// Public gates may receive definitions that never passed through
		// SkillFWCompile. Preserve sibling-level decisions on this path.
		if checkApplied && eff.Payload.All != nil {
			d := skillAllDependencyAt(len(def.Effects), func(j int) *SkillAllEffect { return def.Effects[j].Payload.All }, i)
			if d.detail != "" && d.code != "condition-cycle" {
				perEffectIssues[i] = append(perEffectIssues[i], SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, eff.Key, d.detail, true))
			}
		}
	}

	// R11/U1: 候选集 vs 作者期裁决集检查。
	appliedSet := make(map[SkillFWEffectKey]bool, len(def.Applied.Effects))
	for _, ak := range def.Applied.Effects {
		appliedSet[ak] = true
	}
	if checkApplied && len(def.Candidates.Effects) > 0 {
		for _, ck := range def.Candidates.Effects {
			if idx, ok := effectByKey[ck]; ok && !appliedSet[ck] {
				perEffectIssues[idx] = append(perEffectIssues[idx], SkillFWNewIssue(
					SkillFWClsUnknownDeferred,
					SkillFWCodeUnknownDomain,
					ck,
					"effect remains candidate-only and is not in applied set",
					true,
				))
			}
		}
	}
	if len(def.Applied.Effects) > 0 && (def.Applied.DecidedBy == "" || def.Applied.DecidedBy == "candidate") {
		for i := range def.Effects {
			perEffectIssues[i] = append(perEffectIssues[i], SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeCandidateAsApplied,
				def.Effects[i].Key,
				"applied set missing explicit authoring decision",
				true,
			))
		}
	}
	for _, ak := range def.Applied.Effects {
		idx, ok := effectByKey[ak]
		if !ok {
			skillLevelIssues = append(skillLevelIssues, SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeCandidateAsApplied,
				ak,
				"applied effect key not present in definition effects",
				true,
			))
			continue
		}
		if skillFWHasBlockingIssue(perEffectIssues[idx]) {
			perEffectIssues[idx] = append(perEffectIssues[idx], SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeCandidateAsApplied,
				ak,
				"effect with blocking gate issues cannot appear in applied set",
				true,
			))
		}
	}

	decisions := make([]SkillFWEnableDecision, len(def.Effects))
	allIssues := make([]SkillFWIssue, 0, len(skillLevelIssues))
	allIssues = append(allIssues, skillLevelIssues...)

	for i, eff := range def.Effects {
		merged := make([]SkillFWIssue, 0, len(skillLevelIssues)+len(perEffectIssues[i]))
		merged = append(merged, skillLevelIssues...)
		merged = append(merged, perEffectIssues[i]...)
		decisions[i] = skillFWDecision(eff.Key, !skillFWHasBlockingIssue(merged), merged)
		allIssues = append(allIssues, perEffectIssues[i]...)
	}
	return decisions, allIssues
}

func skillFWCheckDefinitionHeader(def SkillFWDefinition) []SkillFWIssue {
	var issues []SkillFWIssue
	baseKey := SkillFWEffectKey{Skill: def.Key}
	issues = append(issues, SkillFWValidateSkillKey(def.Key)...)
	if def.Key.Level <= 0 {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeUnknownDomain,
			baseKey,
			"skill level must be positive",
			true,
		))
	}
	issues = append(issues, SkillFWValidateRuleVersion(def.RuleVersion)...)
	if len(def.Sources) == 0 {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeMissingRow,
			baseKey,
			"definition has no provenance sources",
			true,
		))
	} else {
		for _, src := range def.Sources {
			switch src.State {
			case SkillFWEvNone:
				issues = append(issues, SkillFWNewIssue(
					SkillFWClsValidation,
					SkillFWCodeMissingRow,
					baseKey,
					fmt.Sprintf("source %q missing row", src.Path),
					true,
				))
			case SkillFWEvUnknown, "":
				issues = append(issues, SkillFWNewIssue(
					SkillFWClsUnknownDeferred,
					SkillFWCodeUnknownDomain,
					baseKey,
					fmt.Sprintf("source %q evidence unknown", src.Path),
					true,
				))
			}
			if src.Hash == "" {
				issues = append(issues, SkillFWNewIssue(
					SkillFWClsValidation,
					SkillFWCodeUnknownDomain,
					baseKey,
					fmt.Sprintf("source %q hash empty (use %q when unavailable)", src.Path, SkillFWUnknownDeferred),
					true,
				))
			}
		}
	}
	if len(def.Conditions) == 0 {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeConditionUnreg,
			baseKey,
			"empty condition list is not unconditional (R-14)",
			true,
		))
	}
	return issues
}

func skillFWCheckSingleEffect(
	def SkillFWDefinition,
	eff SkillFWEffectSpec,
	condMap map[SkillFWConditionRef]SkillFWConditionSpec,
	regConds map[SkillFWConditionRef]bool,
) []SkillFWIssue {
	var issues []SkillFWIssue

	// 1. Key 空间与归属技能一致性。
	issues = append(issues, SkillFWValidateSkillKey(eff.Key.Skill)...)
	if eff.Key.Skill != def.Key {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeNamespaceMix,
			eff.Key,
			"effect key skill does not match definition skill",
			true,
		))
	}

	// 2. Kind / Targets / Timing。
	if !skillFWEffectKindKnown(eff.Kind) {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsUnknownDeferred,
			SkillFWCodeUnknownDomain,
			eff.Key,
			fmt.Sprintf("unverified effect kind %q", eff.Kind),
			true,
		))
	}
	if eff.Targets.Kind == "" || eff.Targets.Kind == SkillFWUnknownDeferred {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsUnknownDeferred,
			SkillFWCodeUnknownDomain,
			eff.Key,
			"target selector is unknown (G5)",
			true,
		))
	}
	if !skillFWTimingKnown(eff.Timing) {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsUnknownDeferred,
			SkillFWCodeUnknownDomain,
			eff.Key,
			fmt.Sprintf("unverified effect timing %q", eff.Timing),
			true,
		))
	}

	// 3. 专项门 27 / 65 frozen（只看逐轴 Tags，不看 DerivedTextTag）。
	if skillFWHasSpecialGateTag(eff.Tags) {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeSpecialGateFrozen,
			eff.Key,
			"effect hits unverified special gate",
			true,
		))
	}

	// 4. 文本与数值轴来源检查。
	if eff.Evidence == SkillFWEvNone {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeNoText,
			eff.Key,
			"effect has no text source",
			true,
		))
	} else if eff.Evidence == SkillFWEvUnknown || eff.Evidence == "" {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsUnknownDeferred,
			SkillFWCodeUnknownDomain,
			eff.Key,
			"effect evidence is unknown",
			true,
		))
	}

	if axisTag, hasAxis := skillFWPrimaryAxisTag(eff.Kind, eff.Tags); hasAxis {
		switch axisTag {
		case SkillFWTxtNone:
			issues = append(issues, SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeNoText,
				eff.Key,
				"primary payload axis has no text source",
				true,
			))
		case SkillFWTxtUnknown, "":
			issues = append(issues, SkillFWNewIssue(
				SkillFWClsUnknownDeferred,
				SkillFWCodeUnknownDomain,
				eff.Key,
				"primary payload axis tag is unknown",
				true,
			))
		}
	}

	// 5. Numeric payloads and authored typed payloads have separate validators.
	if eff.Payload.All != nil {
		// Direct compile inputs can bypass skillAllCompileRule. Check the
		// frozen owner and outer effect kind here as well as at assembly.
		if rule, ok := skillAllActions[eff.Payload.All.Action]; ok && rule.kind != eff.Kind {
			issues = append(issues, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, eff.Key, "effect kind disagrees with typed action", true))
		}
		if why := skillAllValidate(*eff.Payload.All, def.Key); why != "" {
			issues = append(issues, SkillFWNewIssue(SkillFWClsValidation, SkillFWCodeUnknownDomain, eff.Key, why, true))
		}
	} else {
		switch eff.Kind {
		case SkillFWEffectDamage:
			if eff.Payload.Damage == nil {
				issues = append(issues, SkillFWNewIssue(SkillFWClsUnknownDeferred, SkillFWCodeUnknownDomain, eff.Key, "damage effect missing damage payload", true))
			}
		case SkillFWEffectHeal:
			if eff.Payload.Heal == nil {
				issues = append(issues, SkillFWNewIssue(SkillFWClsUnknownDeferred, SkillFWCodeUnknownDomain, eff.Key, "heal effect missing heal payload", true))
			}
		case SkillFWEffectShield:
			if eff.Payload.Shield == nil {
				issues = append(issues, SkillFWNewIssue(SkillFWClsUnknownDeferred, SkillFWCodeUnknownDomain, eff.Key, "shield effect missing shield payload", true))
			}
		case SkillFWEffectGauge:
			if eff.Payload.Gauge == nil {
				issues = append(issues, SkillFWNewIssue(SkillFWClsUnknownDeferred, SkillFWCodeUnknownDomain, eff.Key, "gauge effect missing gauge payload", true))
			}
		}

	}
	// 6. 条件登记检查（R-14）。
	condRef := eff.Condition
	if condRef == "" {
		condRef = SkillFWCondUnconditional
	}
	if eff.Condition == SkillFWUnknownDeferred || eff.Tags.Condition == SkillFWTxtUnknown || eff.Tags.Condition == SkillFWTxtNone || eff.Tags.Condition == "" {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeConditionUnreg,
			eff.Key,
			"condition tag/ref unverified or missing",
			true,
		))
	} else if spec, ok := condMap[condRef]; !ok || (spec.Evidence != SkillFWEvVerified && spec.Evidence != SkillFWEvAdopted) || !regConds[condRef] && eff.Condition == "" {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeConditionUnreg,
			eff.Key,
			fmt.Sprintf("condition %q not registered with valid evidence", condRef),
			true,
		))
	}

	// 7. 概率轴标签检查（t22 / t23）。
	switch eff.Tags.Chance {
	case SkillFWTxtImplDefault100, SkillFWTxtImplDefault1:
		// 显式标明默认回落：记录非阻断 Issue。
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeChanceMasked,
			eff.Key,
			fmt.Sprintf("chance axis uses explicit default tag %q", eff.Tags.Chance),
			false,
		))
	case SkillFWTxtUnknown, SkillFWTxtNone, "":
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsUnknownDeferred,
			SkillFWCodeChanceMasked,
			eff.Key,
			"chance axis evidence missing",
			true,
		))
	}
	if eff.Chance.Permille < 0 || eff.Chance.Permille > 1000 {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeUnknownDomain,
			eff.Key,
			"chance permille out of [0,1000]",
			true,
		))
	}

	return issues
}

func skillFWHasBlockingIssue(issues []SkillFWIssue) bool {
	for _, iss := range issues {
		if iss.Blocking {
			return true
		}
	}
	return false
}
