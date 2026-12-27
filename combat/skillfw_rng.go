package combat

import (
	"sync"
	"sync/atomic"
)

// SkillFW deterministic battle RNG — RNG_AND_FAILURES §1–2 (L3 eff 拥有的行为对象).
//
// 每场一个 SkillFWBattleRNG，无任何包级可变随机源（禁止隐式全局 rand）。
// 抽样按 RollKey 键化派生（seed + BattleID + CastOrSettlementID + EffectKey +
// InvocationID + TargetRef + Axis + Ordinal），因此：
//   - 同 key 必得同样本（重放不重掷，游标不回退）；
//   - 不同用途轴各自独立，任何一轴都不替代另一轴；
//   - 抽样与调用顺序无关，但仍按 drawIndex 单调记账，供审计与复现。
//
// 未知分布/未知轴不抽样：返回 ValidationIssue/unknown_domain（R-08 不猜）。
// 概率 0‰ / 1000‰ 为确定性边界，不消耗游标（Distribution=certain）。

// SkillFW 抽样用途轴（RNG_AND_FAILURES §1：各用途分离，使用者各自抽样）。
const (
	SkillFWRollAxisAttackHit         = "attack_hit"
	SkillFWRollAxisTargetSelection   = "target_selection"
	SkillFWRollAxisTrigger           = "trigger"
	SkillFWRollAxisStatusHit         = "status_hit"
	SkillFWRollAxisCritical          = "critical"
	SkillFWRollAxisDeflection        = "deflection"
	SkillFWRollAxisHeavyStrike       = "heavy_strike"
	SkillFWRollAxisCount             = "count"
	SkillFWRollAxisDispel            = "dispel"
	SkillFWRollAxisInitialProceeding = "initial_proceeding"
)

// 分布与算法标识：只登记本实现实际支持的单一 permille 分布与键化算法。
const (
	SkillFWRollDistBasisPoints = "basis_points"
	SkillFWRollDistPermille    = "permille"
	SkillFWRollDistCertain     = "certain"
	SkillFWRNGAlgorithm        = "splitmix64-keyed-v1"
)

func skillFWRollAxisKnown(axis string) bool {
	switch axis {
	case SkillFWRollAxisAttackHit, SkillFWRollAxisTargetSelection, SkillFWRollAxisTrigger,
		SkillFWRollAxisStatusHit, SkillFWRollAxisCritical, SkillFWRollAxisCount,
		SkillFWRollAxisDispel, SkillFWRollAxisDeflection, SkillFWRollAxisHeavyStrike,
		SkillFWRollAxisInitialProceeding:
		return true
	}
	return false
}

// SkillFWRollKey 抽样键；目标为可选项（无目标轴不传）。
type SkillFWRollKey struct {
	Distribution       string // empty retains the original permille key mapping
	BattleID           int64
	CastOrSettlementID uint64
	Scope              string // cast | settlement
	Effect             SkillFWEffectKey
	InvocationID       uint64
	Target             *SkillFWActorRef
	Axis               string
	Ordinal            uint16
	// Cause distinguishes random consumers that share an operation/target/axis.
	// It is part of the sample identity and the audit string.
	Cause string
	// AmbientID identifies compatibility draws made outside a committed live
	// operation. Live draws keep it zero.
	AmbientID uint64
}

// SkillFWRollRecord 一次抽样记录（只读事实：键、游标、样本、概率来源与结果）。
type SkillFWRollRecord struct {
	Population, SelectedIndex int32 // uniform target choice, separate distribution
	Key                       SkillFWRollKey
	DrawIndex                 uint64
	Sample                    uint64
	ProbabilityScale          int32 // 1000 or 10000, explicit audit units
	Permille                  int32 // numerator in ProbabilityScale units (legacy name)
	Outcome                   bool
	Distribution              string
	ProbabilitySource         string
}

// skillFWActorHash 身份 → 抽样键散列输入。
func skillFWActorHash(r SkillFWActorRef) uint64 {
	return uint64(uint16(r.Side))<<48 | uint64(uint16(r.Pos))<<32 | uint64(r.Gen)
}

// skillFWStringHash FNV-1a 64，仅用于把轴名并入抽样键。
func skillFWStringHash(s string) uint64 {
	var h uint64 = 1469598103934665603
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 1099511628211
	}
	return h
}

// skillFWRollSample 键化派生样本。同键必同值，与抽样顺序无关。
func skillFWRollSample(seed uint64, key SkillFWRollKey) uint64 {
	h := seed ^ 0x9E3779B97F4A7C15
	mix := func(v uint64) {
		h ^= v + 0x9E3779B97F4A7C15 + (h << 6) + (h >> 2)
	}
	mix(uint64(key.BattleID))
	mix(key.CastOrSettlementID)
	mix(skillFWStringHash(key.Scope))
	mix(skillFWStringHash(string(key.Effect.Skill.Space)))
	mix(uint64(uint32(key.Effect.Skill.ID)))
	mix(uint64(uint32(key.Effect.Skill.Level)))
	mix(uint64(key.Effect.Slot))
	mix(key.InvocationID)
	mix(uint64(key.Ordinal))
	mix(skillFWStringHash(key.Axis))
	mix(skillFWStringHash(key.Cause))
	mix(key.AmbientID)
	if key.Distribution != "" {
		mix(skillFWStringHash(key.Distribution))
	}
	if key.Target != nil {
		mix(skillFWActorHash(*key.Target))
	} else {
		mix(0xFFFFFFFFFFFFFFFF)
	}
	// splitmix64 终混。
	h += 0x9E3779B97F4A7C15
	h = (h ^ (h >> 30)) * 0xBF58476D1CE4E5B9
	h = (h ^ (h >> 27)) * 0x94D049BB133111EB
	return h ^ (h >> 31)
}

// SkillFWBattleRNG 单场随机源；实现内部互斥，可在同一场多次调用。
type SkillFWBattleRNG struct {
	mu         sync.Mutex
	battleID   int64
	seed       uint64
	drawSeq    uint64
	ambientSeq uint64
	// Only the pointer index grows. Once published, a slot and its target
	// remain immutable even while another goroutine reads an old prefix.
	records       []*SkillFWRollRecord
	unusedRecords []SkillFWRollRecord
	unusedTargets []SkillFWActorRef
}

// recordLocked owns the input target independently of the caller and the
// returned record. Keeping the shared pointer would let a later cast rewrite
// the audit trail of an already sampled operation.
func (r *SkillFWBattleRNG) recordLocked(rec SkillFWRollRecord) {
	if rec.Key.Target != nil {
		// Consume each slot once. Old pages remain reachable through records;
		// snapshots never expose these pointers to the caller.
		if len(r.unusedTargets) == 0 {
			// Long battles allocate several pages at once. Advance only
			// into the untouched tail, never back into published slots.
			if cap(r.unusedTargets) == 0 {
				size := 64
				if len(r.records) >= 256 {
					size = 512
				}
				r.unusedTargets = make([]SkillFWActorRef, 0, size)
			}
			r.unusedTargets = r.unusedTargets[:64]
		}
		r.unusedTargets[0] = *rec.Key.Target
		rec.Key.Target = &r.unusedTargets[0]
		r.unusedTargets = r.unusedTargets[1:]
	}
	// Ramp up small battles gradually and cap the unused tail at 255.
	// No record is ever moved, reused or exposed to a snapshot.
	if len(r.unusedRecords) == 0 {
		r.unusedRecords = make([]SkillFWRollRecord, max(1, min(len(r.records), 256)))
	}
	slot := &r.unusedRecords[0]
	r.unusedRecords = r.unusedRecords[1:]
	*slot = rec
	r.records = append(r.records, slot)
}

func (r *SkillFWBattleRNG) nextAmbientID() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ambientSeq++
	return r.ambientSeq
}

// SkillFWNewBattleRNG 构造某一场的随机源。seed 为该场不透明种子（由入口给定）。
func SkillFWNewBattleRNG(battleID int64, seed uint64) *SkillFWBattleRNG {
	return &SkillFWBattleRNG{battleID: battleID, seed: seed}
}

// SkillFWBattleID 返回该随机源所属战斗。
func (r *SkillFWBattleRNG) SkillFWBattleID() int64 { return r.battleID }

// SkillFWSeed 返回该场种子（复现边界所需）。
func (r *SkillFWBattleRNG) SkillFWSeed() uint64 { return r.seed }

// SkillFWAlgorithm 返回算法标识。
func (r *SkillFWBattleRNG) SkillFWAlgorithm() string { return SkillFWRNGAlgorithm }

// SkillFWDraw 按 RollKey 与概率（‰）抽样。返回的 Issue 非空即未抽样、游标不变。
func (r *SkillFWBattleRNG) SkillFWDraw(key SkillFWRollKey, permille int32, probabilitySource string) (SkillFWRollRecord, []SkillFWIssue) {
	if key.Distribution != "" {
		return SkillFWRollRecord{}, skillFWLiveIssue(SkillFWCodeUnknownDomain, "permille draw cannot use a different distribution key")
	}
	return r.skillFWDrawScaled(key, permille, 1000, SkillFWRollDistPermille, probabilitySource)
}

// SkillFWDrawBasisPoints preserves exact effect-hit values without dividing by ten.
func (r *SkillFWBattleRNG) SkillFWDrawBasisPoints(key SkillFWRollKey, basisPoints int32, probabilitySource string) (SkillFWRollRecord, []SkillFWIssue) {
	key.Distribution = SkillFWRollDistBasisPoints
	return r.skillFWDrawScaled(key, basisPoints, 10000, SkillFWRollDistBasisPoints, probabilitySource)
}

func (r *SkillFWBattleRNG) skillFWDrawScaled(key SkillFWRollKey, permille, scale int32, distribution, probabilitySource string) (SkillFWRollRecord, []SkillFWIssue) {
	if !skillFWRollAxisKnown(key.Axis) {
		return SkillFWRollRecord{}, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation, SkillFWCodeUnknownDomain, key.Effect,
			"roll with unregistered axis "+key.Axis, true)}
	}
	if key.Scope != SkillFWIdemScopeCast && key.Scope != SkillFWIdemScopeSettlement {
		return SkillFWRollRecord{}, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation, SkillFWCodeUnknownDomain, key.Effect,
			"roll with out-of-domain scope "+key.Scope, true)}
	}
	if permille < 0 || permille > scale {
		return SkillFWRollRecord{}, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation, SkillFWCodeUnknownDomain, key.Effect,
			"roll probability outside declared scale", true)}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rec := SkillFWRollRecord{Key: key, Permille: permille, ProbabilityScale: scale, ProbabilitySource: probabilitySource}
	if permille == 0 || permille == scale {
		rec.Distribution = SkillFWRollDistCertain
		rec.Outcome = permille == scale
		r.recordLocked(rec)
		return rec, nil
	}
	r.drawSeq++
	rec.DrawIndex = r.drawSeq
	rec.Distribution = distribution
	rec.Sample = skillFWRollSample(r.seed, key)
	rec.Outcome = int64(rec.Sample%uint64(scale)) < int64(permille)
	r.recordLocked(rec)
	return rec, nil
}

// SkillFWChooseTargets selects without replacement from the real, ordered pool.
// Every selected index has its own keyed target_selection record; a singleton is
// deterministic. It never chooses before Commit or substitutes first/lowest HP.
func (r *SkillFWBattleRNG) SkillFWChooseTargets(key SkillFWRollKey, pool []SkillFWActorRef, count int32, source string) ([]SkillFWActorRef, []SkillFWIssue) {
	if key.Axis != SkillFWRollAxisTargetSelection || count <= 0 {
		return nil, skillFWLiveIssue(SkillFWCodeUnknownDomain, "target selection requires explicit axis/count")
	}
	if len(pool) == 0 {
		return nil, nil
	}
	// A caller may make several independent one-target draws in the same
	// invocation. Keep its base ordinal and reject wrap before recording anything.
	take := min(len(pool), int(count))
	if take-1 > int(^uint16(0)-key.Ordinal) {
		return nil, skillFWLiveIssue(SkillFWCodeUnknownDomain, "target selection ordinal overflow")
	}
	// Preserve stable removal order. Most formations fit on the stack.
	var local [32]SkillFWActorRef
	candidates := append(local[:0], pool...)
	selected := make([]SkillFWActorRef, 0, take)
	r.mu.Lock()
	defer r.mu.Unlock()
	for len(candidates) > 0 && len(selected) < int(count) {
		k := key
		k.Distribution = "uniform_index"
		k.Ordinal = key.Ordinal + uint16(len(selected))
		rec := SkillFWRollRecord{Key: k, Population: int32(len(candidates)), Distribution: "uniform_index", ProbabilitySource: source, Outcome: true}
		index := 0
		if len(candidates) > 1 {
			r.drawSeq++
			rec.DrawIndex = r.drawSeq
			rec.Sample = skillFWRollSample(r.seed, k)
			index = int(rec.Sample % uint64(len(candidates)))
		}
		rec.SelectedIndex = int32(index)
		r.recordLocked(rec)
		selected = append(selected, candidates[index])
		candidates = append(candidates[:index], candidates[index+1:]...)
	}
	return selected, nil
}

// SkillFWDrawIndex samples a uniform index in [0, population) keyed by RollKey.
func (r *SkillFWBattleRNG) SkillFWDrawIndex(key SkillFWRollKey, population int32, source string) (int32, []SkillFWIssue) {
	if !skillFWRollAxisKnown(key.Axis) {
		return 0, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation, SkillFWCodeUnknownDomain, key.Effect,
			"roll with unregistered axis "+key.Axis, true)}
	}
	if key.Scope != SkillFWIdemScopeCast && key.Scope != SkillFWIdemScopeSettlement {
		return 0, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation, SkillFWCodeUnknownDomain, key.Effect,
			"roll with out-of-domain scope "+key.Scope, true)}
	}
	if population <= 0 {
		return 0, []SkillFWIssue{SkillFWNewIssue(
			SkillFWClsValidation, SkillFWCodeUnknownDomain, key.Effect,
			"uniform index draw requires positive population", true)}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	k := key
	k.Distribution = "uniform_index"
	rec := SkillFWRollRecord{
		Key:               k,
		Population:        population,
		Distribution:      "uniform_index",
		ProbabilitySource: source,
		Outcome:           true,
	}
	if population == 1 {
		rec.Distribution = SkillFWRollDistCertain
		rec.SelectedIndex = 0
		r.recordLocked(rec)
		return 0, nil
	}
	r.drawSeq++
	rec.DrawIndex = r.drawSeq
	rec.Sample = skillFWRollSample(r.seed, k)
	index := int32(rec.Sample % uint64(population))
	rec.SelectedIndex = index
	r.recordLocked(rec)
	return index, nil
}

var skillFWCompatSeq atomic.Uint64

// skillFWCompatInt32n provides a lock-free uniform fallback strictly for
// standalone compatibility test helpers without a CombatEngine.
func skillFWCompatInt32n(n int32) int32 {
	if n <= 1 {
		return 0
	}
	z := skillFWCompatSeq.Add(0x9E3779B97F4A7C15)
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	z ^= z >> 31
	return int32(z % uint64(n))
}

// SkillFWRollPageMax bounds one incremental read.
const SkillFWRollPageMax = 512

type SkillFWRollPage struct {
	Records     []SkillFWRollRecord
	Next        int
	More, Valid bool
}

// SkillFWRollLedgerPage reads from a record offset, including deterministic
// entries. More describes the captured prefix only. Reuse Next after appends.
func (r *SkillFWBattleRNG) SkillFWRollLedgerPage(cursor, limit int) SkillFWRollPage {
	if cursor < 0 || limit <= 0 {
		return SkillFWRollPage{}
	}
	r.mu.Lock()
	n := len(r.records)
	if cursor > n {
		r.mu.Unlock()
		return SkillFWRollPage{}
	}
	end := cursor + min(limit, SkillFWRollPageMax, n-cursor)
	src := r.records[cursor:end:end]
	r.mu.Unlock()
	return SkillFWRollPage{Records: skillFWCloneRolls(src), Next: end, More: end < n, Valid: true}
}

// SkillFWRollLedger returns an independent snapshot in record order.
func (r *SkillFWBattleRNG) SkillFWRollLedger() []SkillFWRollRecord {
	r.mu.Lock()
	src := r.records
	r.mu.Unlock()
	return skillFWCloneRolls(src)
}

// recordLocked only appends and never overwrites a published record or
// target. Cloning a captured prefix need not block unrelated draws.
func skillFWCloneRolls(src []*SkillFWRollRecord) []SkillFWRollRecord {
	out := make([]SkillFWRollRecord, len(src))
	n := 0
	for i, rec := range src {
		out[i] = *rec
		if rec.Key.Target != nil {
			n++
		}
	}
	if n > 0 {
		targets := make([]SkillFWActorRef, n)
		for i := range out {
			if ref := out[i].Key.Target; ref != nil {
				targets[0] = *ref
				out[i].Key.Target = &targets[0]
				targets = targets[1:]
			}
		}
	}
	return out
}

// SkillFWRollCount 返回真实抽样次数（不含确定性边界记录）。
func (r *SkillFWBattleRNG) SkillFWRollCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return int(r.drawSeq)
}

// SkillFWRollRefsFor 返回指定 (CastOrSettlementID, InvocationID) 的抽样引用，
// 供 EffectResult.RollRefs 按 Invocation 记账。Key 为规范化键串。
func (r *SkillFWBattleRNG) SkillFWRollRefsFor(castOrSettlementID, invocationID uint64) []SkillFWRollRef {
	r.mu.Lock()
	src := r.records
	r.mu.Unlock()
	var out []SkillFWRollRef
	for _, rec := range src {
		if rec.Key.CastOrSettlementID != castOrSettlementID || rec.Key.InvocationID != invocationID {
			continue
		}
		out = append(out, SkillFWRollRef{Key: skillFWRollKeyString(rec.Key), Value: int64(rec.Permille)})
	}
	return out
}

// skillFWRollKeyString 规范化抽样键串（审计用；不作为身份判据）。
func skillFWRollKeyString(k SkillFWRollKey) string {
	if k.Distribution != "" {
		unit := k.Distribution
		k.Distribution = ""
		return skillFWRollKeyString(k) + "|" + unit
	}
	target := "-"
	if k.Target != nil {
		target = skillFWActorString(*k.Target)
	}
	out := skillFWIntString(k.BattleID) + "|" + skillFWUintString(k.CastOrSettlementID) + "|" + k.Scope +
		"|" + string(k.Effect.Skill.Space) + ":" + skillFWIntString(int64(k.Effect.Skill.ID)) +
		":" + skillFWIntString(int64(k.Effect.Skill.Level)) + ":" + skillFWUintString(uint64(k.Effect.Slot)) +
		"|" + skillFWUintString(k.InvocationID) + "|" + target + "|" + k.Axis + "|" + skillFWUintString(uint64(k.Ordinal))
	if k.Cause != "" {
		out += "|cause=" + k.Cause
	}
	if k.AmbientID != 0 {
		out += "|ambient=" + skillFWUintString(k.AmbientID)
	}
	return out
}

func skillFWIntString(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func skillFWUintString(v uint64) string {
	if v == 0 {
		return "0"
	}
	var buf [24]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func skillFWActorString(r SkillFWActorRef) string {
	return skillFWIntString(int64(r.Side)) + ":" + skillFWIntString(int64(r.Pos)) + ":" + skillFWUintString(uint64(r.Gen))
}
