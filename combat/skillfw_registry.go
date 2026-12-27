package combat

import (
	"fmt"
	"reflect"
	"sort"
	"sync"
	"sync/atomic"
)

// SkillFW immutable definition registry & versioned cache — RULE_MODEL §§3–4 (L0 def).
//
// 实现 SkillFWDefinitionSource 接口；按 RuleVersion.SemanticIdentity（CacheKey）严格隔离，
// 写入时深拷贝不可变副本，读取时返回深拷贝，支持 Evict 按场回收与 DiffRules 版本对照。

// SkillFWRecompiledSlot 记录两个版本间发生重编址或变更的 Slot（Q-01）。
type SkillFWRecompiledSlot struct {
	Skill      SkillFWSkillKey
	Slot       uint16
	OldKind    SkillFWEffectKind
	NewKind    SkillFWEffectKind
	ChangeType string // added | removed | modified
}

// SkillFWRuleDiff 两个 RuleVersion 之间的结构化差异。
type SkillFWRuleDiff struct {
	OldVersion      SkillFWRuleVersion
	NewVersion      SkillFWRuleVersion
	Added           []SkillFWSkillKey
	Removed         []SkillFWSkillKey
	Changed         []SkillFWSkillKey
	RecompiledSlots []SkillFWRecompiledSlot
}

type skillFWRegistryEntry struct {
	imm      SkillFWImmutableDefinition
	gateOnce sync.Once
	gateDec  SkillFWEnableDecision
	effDecs  []SkillFWEnableDecision
	gateIss  []SkillFWIssue
}

func (e *skillFWRegistryEntry) ensureGate(r *SkillFWRegistry) {
	e.gateOnce.Do(func() {
		effDecs, allIssues := r.GateEffects(e.imm.def)
		e.effDecs = effDecs
		e.gateIss = allIssues
		e.gateDec = skillFWBuildSkillGateDecision(SkillFWEffectKey{Skill: e.imm.def.Key}, effDecs, allIssues)
	})
}

type skillFWRegistryBucket struct {
	version SkillFWRuleVersion
	defs    map[SkillFWSkillKey]*skillFWRegistryEntry
	conds   map[SkillFWConditionRef]bool
}

type skillFWEffectGateSource interface {
	SkillFWDefinitionSource
	GateEffects(def SkillFWDefinition) ([]SkillFWEnableDecision, []SkillFWIssue)
}

type skillFWReadOnlyDefSource interface {
	lookupSkillReadOnly(key SkillFWSkillKey, ver SkillFWRuleVersion) (*SkillFWDefinition, bool)
}

type skillFWFastGateDefSource interface {
	gateRegisteredSkillReadOnly(key SkillFWSkillKey, ver SkillFWRuleVersion) (*SkillFWDefinition, SkillFWEnableDecision, []SkillFWIssue, bool)
	gateRegisteredEffectsReadOnly(key SkillFWSkillKey, ver SkillFWRuleVersion) (*SkillFWDefinition, []SkillFWEnableDecision, []SkillFWIssue, bool)
}

// SkillFWRegistry 线程安全的不可变定义注册表（按 SemanticIdentity 隔离）。
type SkillFWRegistry struct {
	mu       sync.RWMutex
	buckets  map[string]*skillFWRegistryBucket
	evictGen atomic.Uint64
}

// NewSkillFWRegistry 创建空注册表。
func NewSkillFWRegistry() *SkillFWRegistry {
	return &SkillFWRegistry{
		buckets: make(map[string]*skillFWRegistryBucket),
	}
}

// Register 登记一次离线编译输出；禁止覆盖既有同 SemanticIdentity 桶的原地内容。
func (r *SkillFWRegistry) Register(out SkillFWCompileOutput) []SkillFWIssue {
	var issues []SkillFWIssue
	issues = append(issues, SkillFWValidateRuleVersion(out.Rules)...)
	if out.Rules.CacheKey != out.Rules.SemanticIdentity {
		issues = append(issues, SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeUnknownDomain,
			SkillFWEffectKey{},
			"rule version CacheKey must equal SemanticIdentity",
			true,
		))
	}
	if skillFWHasBlockingIssue(issues) {
		return issues
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if _, exists := r.buckets[out.Rules.SemanticIdentity]; exists {
		return []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeUnknownDomain,
			SkillFWEffectKey{},
			fmt.Sprintf("rule version %q already registered (immutable)", out.Rules.SemanticIdentity),
			true,
		)}
	}

	defs := make(map[SkillFWSkillKey]*skillFWRegistryEntry, len(out.Defs))
	conds := skillFWBuildRegisteredConditions(nil)
	for _, imm := range out.Defs {
		// 验证归属版本身份一致（R-16）。
		if !SkillFWSemanticEqual(imm.def.RuleVersion, out.Rules) {
			return []SkillFWIssue{SkillFWNewIssue(
				SkillFWClsValidation,
				SkillFWCodeUnknownDomain,
				SkillFWEffectKey{Skill: imm.def.Key},
				"definition RuleVersion does not match compile output Rules",
				true,
			)}
		}
		for _, c := range imm.def.Conditions {
			if c.Ref != "" && c.Ref != SkillFWUnknownDeferred && (c.Evidence == SkillFWEvVerified || c.Evidence == SkillFWEvAdopted) {
				conds[c.Ref] = true
			}
		}
		// imm is already sealed and deep-copied by skillFWNewImmutableDefinition.
		defs[imm.def.Key] = &skillFWRegistryEntry{imm: imm}
	}

	r.buckets[out.Rules.SemanticIdentity] = &skillFWRegistryBucket{
		version: SkillFWCloneRuleVersion(out.Rules),
		defs:    defs,
		conds:   conds,
	}
	return nil
}

// LookupSkill 按 (SkillKey, RuleVersion) 查询不可变定义，返回深拷贝（PARAM_ORDER 与 core §2 一致）。
func (r *SkillFWRegistry) LookupSkill(key SkillFWSkillKey, ver SkillFWRuleVersion) (SkillFWDefinition, bool) {
	imm, ok := r.LookupImmutable(key, ver)
	if !ok {
		return SkillFWDefinition{}, false
	}
	return imm.Definition(), true
}

// lookupSkillReadOnly returns a pointer to the sealed internal SkillFWDefinition
// with zero allocations/clones. Callers MUST treat the returned definition as
// strictly read-only.
func (r *SkillFWRegistry) lookupSkillReadOnly(key SkillFWSkillKey, ver SkillFWRuleVersion) (*SkillFWDefinition, bool) {
	if r == nil || ver.SemanticIdentity == "" || !skillFWSpaceKnown(key.Space) || key.ID <= 0 {
		return nil, false
	}
	r.mu.RLock()
	bucket, ok := r.buckets[ver.SemanticIdentity]
	if !ok {
		r.mu.RUnlock()
		return nil, false
	}
	entry, found := bucket.defs[key]
	r.mu.RUnlock()
	if !found || entry == nil {
		return nil, false
	}
	return &entry.imm.def, true
}

// gateRegisteredSkillReadOnly returns the sealed definition and its cached
// SkillFWEnableDecision/issues (evaluated at most once per registered entry).
// Callers MUST treat the returned definition and issues slice as read-only.
func (r *SkillFWRegistry) gateRegisteredSkillReadOnly(key SkillFWSkillKey, ver SkillFWRuleVersion) (*SkillFWDefinition, SkillFWEnableDecision, []SkillFWIssue, bool) {
	if r == nil || ver.SemanticIdentity == "" || !skillFWSpaceKnown(key.Space) || key.ID <= 0 {
		return nil, SkillFWEnableDecision{}, nil, false
	}
	r.mu.RLock()
	bucket, ok := r.buckets[ver.SemanticIdentity]
	if !ok {
		r.mu.RUnlock()
		return nil, SkillFWEnableDecision{}, nil, false
	}
	entry, found := bucket.defs[key]
	r.mu.RUnlock()
	if !found || entry == nil {
		return nil, SkillFWEnableDecision{}, nil, false
	}
	entry.ensureGate(r)
	return &entry.imm.def, entry.gateDec, entry.gateIss, true
}

// gateRegisteredEffectsReadOnly returns the sealed definition and its cached
// per-effect enable decisions/issues (evaluated at most once per registered entry).
// Callers MUST treat the returned slices as read-only.
func (r *SkillFWRegistry) gateRegisteredEffectsReadOnly(key SkillFWSkillKey, ver SkillFWRuleVersion) (*SkillFWDefinition, []SkillFWEnableDecision, []SkillFWIssue, bool) {
	if r == nil || ver.SemanticIdentity == "" || !skillFWSpaceKnown(key.Space) || key.ID <= 0 {
		return nil, nil, nil, false
	}
	r.mu.RLock()
	bucket, ok := r.buckets[ver.SemanticIdentity]
	if !ok {
		r.mu.RUnlock()
		return nil, nil, nil, false
	}
	entry, found := bucket.defs[key]
	r.mu.RUnlock()
	if !found || entry == nil {
		return nil, nil, nil, false
	}
	entry.ensureGate(r)
	return &entry.imm.def, entry.effDecs, entry.gateIss, true
}

// LookupImmutable 返回不可变定义句柄。
func (r *SkillFWRegistry) LookupImmutable(key SkillFWSkillKey, ver SkillFWRuleVersion) (SkillFWImmutableDefinition, bool) {
	if r == nil || ver.SemanticIdentity == "" || !skillFWSpaceKnown(key.Space) || key.ID <= 0 {
		return SkillFWImmutableDefinition{}, false
	}
	r.mu.RLock()
	bucket, ok := r.buckets[ver.SemanticIdentity]
	if !ok {
		r.mu.RUnlock()
		return SkillFWImmutableDefinition{}, false
	}
	entry, found := bucket.defs[key]
	r.mu.RUnlock()
	if !found || entry == nil {
		return SkillFWImmutableDefinition{}, false
	}
	return entry.imm, true
}

// LookupEffect 按 (EffectKey, RuleVersion) 查询单条效果定义的深拷贝。
func (r *SkillFWRegistry) LookupEffect(key SkillFWEffectKey, ver SkillFWRuleVersion) (SkillFWEffectSpec, bool) {
	imm, ok := r.LookupImmutable(key.Skill, ver)
	if !ok {
		return SkillFWEffectSpec{}, false
	}
	return imm.Effect(key.Slot)
}

// GateSkill 实现 SkillFWDefinitionSource.GateSkill。
func (r *SkillFWRegistry) GateSkill(def SkillFWDefinition) (SkillFWEnableDecision, []SkillFWIssue) {
	effDecs, allIssues := r.GateEffects(def)
	return skillFWBuildSkillGateDecision(SkillFWEffectKey{Skill: def.Key}, effDecs, allIssues), allIssues
}

// GateEffects 返回逐 EffectSpec 的启用门裁决，并合并注册表中保留的编译期静态问题（如缺行/未拆/空池策略）。
func (r *SkillFWRegistry) GateEffects(def SkillFWDefinition) ([]SkillFWEnableDecision, []SkillFWIssue) {
	r.mu.RLock()
	var bucket *skillFWRegistryBucket
	if def.RuleVersion.SemanticIdentity != "" {
		bucket = r.buckets[def.RuleVersion.SemanticIdentity]
	}
	var entry *skillFWRegistryEntry
	var hasImm bool
	var regConds map[SkillFWConditionRef]bool
	if bucket != nil {
		entry, hasImm = bucket.defs[def.Key]
		if entry == nil {
			hasImm = false
		}
		regConds = bucket.conds
	}
	r.mu.RUnlock()

	if regConds == nil {
		regConds = skillFWBuildRegisteredConditions(nil)
	}
	effDecs, allIssues := skillFWEnableGateEffectsInternal(def, regConds, true)
	if !hasImm {
		return effDecs, allIssues
	}

	// 合并编译期已判定的问题（仅保留来自编译检查而非外部篡改的补充项）。
	compileSkillDec := entry.imm.skillDecision
	compileEffDecs := entry.imm.effectDecisions

	if len(effDecs) == 0 && len(compileSkillDec.Issues) > 0 {
		merged := skillFWMergeUniqueIssues(allIssues, compileSkillDec.Issues)
		return effDecs, merged
	}

	compileByKey := make(map[SkillFWEffectKey]SkillFWEnableDecision, len(compileEffDecs))
	for _, cd := range compileEffDecs {
		compileByKey[cd.Key] = cd
	}

	mergedAll := make([]SkillFWIssue, 0, len(allIssues))
	mergedAll = append(mergedAll, allIssues...)
	for i := range effDecs {
		if cd, ok := compileByKey[effDecs[i].Key]; ok {
			effDecs[i].Issues = skillFWMergeUniqueIssues(effDecs[i].Issues, cd.Issues)
			if skillFWHasBlockingIssue(effDecs[i].Issues) {
				effDecs[i] = skillFWDecision(effDecs[i].Key, false, effDecs[i].Issues)
			}
			mergedAll = skillFWMergeUniqueIssues(mergedAll, cd.Issues)
		}
	}
	return effDecs, mergedAll
}

// Evict 按场回收指定 RuleVersion 缓存桶（不影响其他活跃版本）。
func (r *SkillFWRegistry) Evict(ver SkillFWRuleVersion) bool {
	if ver.SemanticIdentity == "" {
		return false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.buckets[ver.SemanticIdentity]; !ok {
		return false
	}
	delete(r.buckets, ver.SemanticIdentity)
	r.evictGen.Add(1)
	return true
}

// DiffRules 对照两个已登记版本之间的技能与 Slot 变更（Q-01 稳定性追踪）。
func (r *SkillFWRegistry) DiffRules(oldVer, newVer SkillFWRuleVersion) (SkillFWRuleDiff, []SkillFWIssue) {
	var issues []SkillFWIssue
	issues = append(issues, SkillFWValidateRuleVersion(oldVer)...)
	issues = append(issues, SkillFWValidateRuleVersion(newVer)...)
	if skillFWHasBlockingIssue(issues) {
		return SkillFWRuleDiff{}, issues
	}

	r.mu.RLock()
	oldBucket, okOld := r.buckets[oldVer.SemanticIdentity]
	newBucket, okNew := r.buckets[newVer.SemanticIdentity]
	r.mu.RUnlock()

	if !okOld || !okNew {
		return SkillFWRuleDiff{}, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation,
			SkillFWCodeMissingRow,
			SkillFWEffectKey{},
			"cannot diff unregistered rule version",
			true,
		)}
	}

	diff := SkillFWRuleDiff{
		OldVersion: SkillFWCloneRuleVersion(oldBucket.version),
		NewVersion: SkillFWCloneRuleVersion(newBucket.version),
	}

	for k := range newBucket.defs {
		if _, exists := oldBucket.defs[k]; !exists {
			diff.Added = append(diff.Added, k)
		}
	}
	for k := range oldBucket.defs {
		if _, exists := newBucket.defs[k]; !exists {
			diff.Removed = append(diff.Removed, k)
		}
	}
	for k, oldEntry := range oldBucket.defs {
		newEntry, exists := newBucket.defs[k]
		if !exists {
			continue
		}
		oldDef := oldEntry.imm.def
		newDef := newEntry.imm.def
		// 忽略 RuleVersion 字段差异比较技能本体是否变化。
		oldCmp := oldDef
		newCmp := newDef
		oldCmp.RuleVersion = SkillFWRuleVersion{}
		newCmp.RuleVersion = SkillFWRuleVersion{}
		if !reflect.DeepEqual(oldCmp, newCmp) {
			diff.Changed = append(diff.Changed, k)
			diff.RecompiledSlots = append(diff.RecompiledSlots, skillFWDiffSlots(k, oldDef.Effects, newDef.Effects)...)
		}
	}

	skillFWSortSkillKeys(diff.Added)
	skillFWSortSkillKeys(diff.Removed)
	skillFWSortSkillKeys(diff.Changed)
	return diff, nil
}

func skillFWDiffSlots(skill SkillFWSkillKey, oldEffs, newEffs []SkillFWEffectSpec) []SkillFWRecompiledSlot {
	maxLen := len(oldEffs)
	if len(newEffs) > maxLen {
		maxLen = len(newEffs)
	}
	var out []SkillFWRecompiledSlot
	for i := 0; i < maxLen; i++ {
		slot := uint16(i)
		hasOld := i < len(oldEffs)
		hasNew := i < len(newEffs)
		switch {
		case !hasOld && hasNew:
			out = append(out, SkillFWRecompiledSlot{
				Skill: skill, Slot: slot, NewKind: newEffs[i].Kind, ChangeType: "added",
			})
		case hasOld && !hasNew:
			out = append(out, SkillFWRecompiledSlot{
				Skill: skill, Slot: slot, OldKind: oldEffs[i].Kind, ChangeType: "removed",
			})
		default:
			if !reflect.DeepEqual(oldEffs[i], newEffs[i]) {
				out = append(out, SkillFWRecompiledSlot{
					Skill: skill, Slot: slot, OldKind: oldEffs[i].Kind, NewKind: newEffs[i].Kind, ChangeType: "modified",
				})
			}
		}
	}
	return out
}

func skillFWSortSkillKeys(keys []SkillFWSkillKey) {
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].Space != keys[j].Space {
			return keys[i].Space < keys[j].Space
		}
		if keys[i].ID != keys[j].ID {
			return keys[i].ID < keys[j].ID
		}
		return keys[i].Level < keys[j].Level
	})
}

func skillFWMergeUniqueIssues(base, extra []SkillFWIssue) []SkillFWIssue {
	out := make([]SkillFWIssue, 0, len(base)+len(extra))
	seen := make(map[string]bool, len(base)+len(extra))
	add := func(iss SkillFWIssue) {
		sig := fmt.Sprintf("%s|%s|%s:%d:%d:%d|%t|%s",
			iss.Class, iss.Code, iss.Key.Skill.Space, iss.Key.Skill.ID, iss.Key.Skill.Level, iss.Key.Slot, iss.Blocking, iss.Detail)
		if !seen[sig] {
			seen[sig] = true
			out = append(out, iss)
		}
	}
	for _, iss := range base {
		add(iss)
	}
	for _, iss := range extra {
		add(iss)
	}
	return out
}
