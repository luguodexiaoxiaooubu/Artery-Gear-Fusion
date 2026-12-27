package combat

import (
	"log"
	"math"
	"reflect"
	"strings"
	"sync"
)

var (
	defaultProbabilityRollPtr = reflect.ValueOf(defaultProbabilityRoll).Pointer()
	defaultT52RollPtr         = reflect.ValueOf(defaultT52Roll).Pointer()
	defaultEffectHitRollPtr   = reflect.ValueOf(defaultEffectHitRoll).Pointer()
	defaultT52WrapperPtr      = reflect.ValueOf(t52Roll).Pointer()
)

func isProbabilityRollerCustom() bool {
	if probabilityRoller == nil {
		return false
	}
	return reflect.ValueOf(probabilityRoller).Pointer() != defaultProbabilityRollPtr
}

func isT52RollCustom() bool {
	if t52RollFn == nil {
		return false
	}
	return reflect.ValueOf(t52RollFn).Pointer() != defaultT52RollPtr
}

func isEffectHitRollerCustom() bool {
	if effectHitRoller == nil {
		return false
	}
	return reflect.ValueOf(effectHitRoller).Pointer() != defaultEffectHitRollPtr
}

func isCustomWrapperOverT52(fn func(int32) bool) bool {
	return fn != nil && reflect.ValueOf(fn).Pointer() != defaultT52WrapperPtr
}

// Hooks are process-wide test overrides. Keep each registration distinct,
// including nil (temporarily opt back into normal seed derivation).
type battleSeedHook struct {
	fn   func(*CombatEngine) (uint64, bool)
	prev *battleSeedHook
}

var battleSeedHooks struct {
	sync.Mutex
	head *battleSeedHook
}

func currentBattleSeedHook() *battleSeedHook {
	battleSeedHooks.Lock()
	defer battleSeedHooks.Unlock()
	return battleSeedHooks.head
}

// SetBattleSeedForTest returns an idempotent cleanup. Removing a registration
// out of order must not remove or resurrect any other registration.
func SetBattleSeedForTest(fn func(*CombatEngine) (uint64, bool)) func() {
	battleSeedHooks.Lock()
	hook := &battleSeedHook{fn: fn, prev: battleSeedHooks.head}
	battleSeedHooks.head = hook
	battleSeedHooks.Unlock()
	return func() {
		battleSeedHooks.Lock()
		defer battleSeedHooks.Unlock()
		for link := &battleSeedHooks.head; *link != nil; link = &(*link).prev {
			if *link == hook {
				*link = hook.prev
				hook.prev = nil
				return
			}
		}
	}
}

// skillFWBattleSeed binds a battle RNG to the real battle identity. SessionID is
// the opaque battle/session identity supplied by the entry point. BattleID and
// UID keep simultaneous battles from sharing a seed.
func skillFWBattleSeed(e *CombatEngine) uint64 {
	// Snapshot under the mutex, but never invoke a callback under it.
	if h := currentBattleSeedHook(); h != nil && h.fn != nil {
		if seed, ok := h.fn(e); ok {
			return seed
		}
	}
	h := uint64(1469598103934665603)
	mix := func(v uint64) {
		h ^= v
		h *= 1099511628211
	}
	mix(skillFWStringHash(e.SessionID))
	mix(uint64(int64(e.BattleID)))
	mix(uint64(int64(e.UID)))
	mix(skillFWStringHash(string(e.playerSide)))
	return h
}

// currentRollKeyLocked builds the identity for a draw from the currently
// committed operation. Compatibility callbacks that are not executing an
// operation receive a stable Wave/Round identity instead of a fixed value.
// The caller must hold Engine.mu.
func (rt *SkillFWLiveRuntime) currentRollKeyLocked(target *CombatFighter, axis, cause string, ordinal uint16) SkillFWRollKey {
	key := SkillFWRollKey{
		BattleID: int64(rt.Engine.BattleID),
		Scope:    SkillFWIdemScopeCast,
		Axis:     axis,
		Ordinal:  ordinal,
		Cause:    cause,
	}
	if frame := rt.currentResult; frame != nil && len(frame.Operations) > 0 {
		operation := rt.operationLocked(frame)
		key.Effect = operation.Effect
		key.InvocationID = operation.InvocationID
		key.CastOrSettlementID = frame.CastID
		if frame.SettlementID != 0 {
			key.CastOrSettlementID = frame.SettlementID
			key.Scope = SkillFWIdemScopeSettlement
		}
	} else if strings.HasPrefix(cause, "legacy:random-targets:") {
		key.AmbientID = uint64(uint32(rt.Engine.Wave))<<32 | uint64(uint32(rt.Engine.Round))
	} else {
		key.AmbientID = rt.RNG.nextAmbientID()
	}
	if target != nil {
		ref := rt.ActorLocked(target)
		key.Target = &ref
	}
	return key
}

func (rt *SkillFWLiveRuntime) rollBasisPointsLocked(target *CombatFighter, chance int32, axis, cause, source string, ordinal uint16) bool {
	if rt == nil || rt.RNG == nil {
		return false
	}
	switch {
	case chance < 0:
		chance = 0
	case chance > 10000:
		chance = 10000
	}
	record, issues := rt.RNG.SkillFWDrawBasisPoints(rt.currentRollKeyLocked(target, axis, cause, ordinal), chance, source)
	return !skillFWHasBlockingIssue(issues) && record.Outcome
}

func (rt *SkillFWLiveRuntime) rollPermilleLocked(target *CombatFighter, chance int32, axis, cause, source string, ordinal uint16) bool {
	if rt == nil || rt.RNG == nil {
		return false
	}
	switch {
	case chance < 0:
		chance = 0
	case chance > 1000:
		chance = 1000
	}
	record, issues := rt.RNG.SkillFWDraw(rt.currentRollKeyLocked(target, axis, cause, ordinal), chance, source)
	return !skillFWHasBlockingIssue(issues) && record.Outcome
}

func (rt *SkillFWLiveRuntime) rollPercentLocked(target *CombatFighter, chance int32, axis, cause, source string, ordinal uint16) bool {
	switch {
	case chance <= 0:
		return rt.rollBasisPointsLocked(target, 0, axis, cause, source, ordinal)
	case chance >= 100:
		return rt.rollBasisPointsLocked(target, 10000, axis, cause, source, ordinal)
	default:
		return rt.rollBasisPointsLocked(target, chance*100, axis, cause, source, ordinal)
	}
}

func (rt *SkillFWLiveRuntime) rollChanceLocked(target *CombatFighter, chance float64, cause, source string, ordinal uint16) bool {
	if math.IsNaN(chance) || chance <= 0 {
		return rt.rollBasisPointsLocked(target, 0, SkillFWRollAxisTrigger, cause, source, ordinal)
	}
	if chance >= 1 {
		return rt.rollBasisPointsLocked(target, 10000, SkillFWRollAxisTrigger, cause, source, ordinal)
	}
	return rt.rollBasisPointsLocked(target, int32(math.Round(chance*10000)), SkillFWRollAxisTrigger, cause, source, ordinal)
}

func (rt *SkillFWLiveRuntime) rollCriticalLocked(target *CombatFighter, chance int32, cause, source string, ordinal uint16) bool {
	return rt.rollBasisPointsLocked(target, chance, SkillFWRollAxisCritical, cause, source, ordinal)
}

func (e *CombatEngine) rollCriticalLocked(target *CombatFighter, chance int32, cause string) bool {
	if e == nil || chance <= 0 {
		return false
	}
	return e.SkillFWLiveLocked().rollCriticalLocked(target, chance, cause, cause, 0)
}

func (e *CombatEngine) rollChanceLocked(target *CombatFighter, chance float64, cause string) bool {
	if e == nil {
		return false
	}
	return e.SkillFWLiveLocked().rollChanceLocked(target, chance, cause, cause, 0)
}

func (e *CombatEngine) rollActiveBuffProbabilityLocked(target *CombatFighter, chance int32, cause string, ordinal uint16) bool {
	if isProbabilityRollerCustom() {
		return probabilityRoller(chance)
	}
	if e == nil {
		return defaultProbabilityRoll(chance)
	}
	return e.SkillFWLiveLocked().rollPercentLocked(target, chance, SkillFWRollAxisTrigger, cause, cause, ordinal)
}

func (e *CombatEngine) debuffResistedLocked(caster, target *CombatFighter, spec ActiveBuffSpec, cause string, ordinal uint16) bool {
	if caster == nil || target == nil {
		return false
	}
	if spec.StateID > 0 && resistGateClassForState(spec.StateID) == resistGateSkip {
		if spec.IsDebuff {
			log.Printf("[Combat][resist-audit] state=%d 标为 debuff 但 bsType=1/3/护盾，跳过抵抗门", spec.StateID)
		}
		return false
	}
	if debuffResistanceHookForTest != nil {
		return debuffResistanceHookForTest(caster, target, spec)
	}
	chance := EffectHitPermilleInEngine(e, caster, target)
	if outcome, known := effectHitRollForTest(chance); known {
		return outcome
	}
	if e == nil {
		return defaultEffectHitRoll(chance)
	}
	rt := e.SkillFWLiveLocked()
	record, issues := rt.RNG.SkillFWDrawBasisPoints(
		rt.currentRollKeyLocked(target, SkillFWRollAxisStatusHit, cause, ordinal),
		chance,
		cause+":EffectHitPermille",
	)
	if skillFWHasBlockingIssue(issues) {
		return true
	}
	// SkillFWDrawBasisPoints.Outcome means "hit". This function's true result
	// means "resisted", matching effectHitRoller and the test hook.
	return !record.Outcome
}

// uniformIndexRollOverrideForTest 仅供测试注入确定性均匀索引抽样；生产恒为 nil。
var uniformIndexRollOverrideForTest func(n int32) (int32, bool)

// SetUniformIndexRollForTest 仅供测试注入 rollUniformIndexLocked 的确定性索引抽样，
// 返回恢复闭包（defer 还原）。nil 或返回 handled=false 时走生产 SkillFWBattleRNG.SkillFWDrawIndex。
func SetUniformIndexRollForTest(fn func(n int32) (int32, bool)) func() {
	prev := uniformIndexRollOverrideForTest
	uniformIndexRollOverrideForTest = fn
	return func() { uniformIndexRollOverrideForTest = prev }
}

func (e *CombatEngine) rollUniformIndexLocked(target *CombatFighter, population int32, axis, cause, source string, ordinal uint16) int32 {
	if e == nil || population <= 1 {
		return 0
	}
	if fn := uniformIndexRollOverrideForTest; fn != nil {
		if idx, handled := fn(population); handled {
			if idx < 0 || idx >= population {
				return 0
			}
			return idx
		}
	}
	rt := e.SkillFWLiveLocked()
	idx, issues := rt.RNG.SkillFWDrawIndex(rt.currentRollKeyLocked(target, axis, cause, ordinal), population, source)
	if skillFWHasBlockingIssue(issues) || idx < 0 || idx >= population {
		return 0
	}
	return idx
}

// A selection pool preserves input order and the original actor identity.
// Each caller decides whether duplicates are weighted or suppressed.
type skillFWTargetPool struct {
	refs  []SkillFWActorRef
	byRef map[SkillFWActorRef]*CombatFighter
}

func (p *skillFWTargetPool) add(ref SkillFWActorRef, f *CombatFighter) {
	p.refs = append(p.refs, ref)
	p.byRef[ref] = f
}

func (p *skillFWTargetPool) drawLocked(rt *SkillFWLiveRuntime, count int32, cause, source string, ordinal uint16) []SkillFWActorRef {
	if len(p.refs) == 0 {
		return nil
	}
	key := rt.currentRollKeyLocked(nil, SkillFWRollAxisTargetSelection, cause, ordinal)
	selected, issues := rt.RNG.SkillFWChooseTargets(key, p.refs, count, source)
	if skillFWHasBlockingIssue(issues) {
		return nil
	}
	return selected
}

func (p *skillFWTargetPool) fighters(refs []SkillFWActorRef) []*CombatFighter {
	if refs == nil {
		return nil
	}
	out := make([]*CombatFighter, 0, len(refs))
	for _, ref := range refs {
		if f := p.byRef[ref]; f != nil {
			out = append(out, f)
		}
	}
	return out
}

func (e *CombatEngine) chooseRandomFightersLocked(pool []*CombatFighter, count int32, cause, source string) []*CombatFighter {
	if e == nil || len(pool) == 0 || count <= 0 {
		return nil
	}
	if int(count) >= len(pool) {
		out := make([]*CombatFighter, len(pool))
		copy(out, pool)
		return out
	}
	rt := e.SkillFWLiveLocked()
	var local [12]SkillFWActorRef
	targets := skillFWTargetPool{local[:0], make(map[SkillFWActorRef]*CombatFighter, len(pool))}
	for _, f := range pool {
		if f == nil {
			continue
		}
		ref := rt.ActorLocked(f)
		if _, exists := targets.byRef[ref]; !exists {
			targets.add(ref, f)
		}
	}
	return targets.fighters(targets.drawLocked(rt, count, cause, source, 0))
}

func (e *CombatEngine) rollPermIndicesLocked(target *CombatFighter, population, count int, axis, cause, source string) []int {
	if population <= 0 || count <= 0 {
		return nil
	}
	if count > population {
		count = population
	}
	pool := make([]int, population)
	for i := range pool {
		pool[i] = i
	}
	out := make([]int, 0, count)
	for i := 0; i < count; i++ {
		rem := len(pool) - i
		pick := i + int(e.rollUniformIndexLocked(target, int32(rem), axis, cause, source, uint16(i)))
		pool[i], pool[pick] = pool[pick], pool[i]
		out = append(out, pool[i])
	}
	return out
}

func (e *CombatEngine) rollT52PercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if percent >= 100 {
		return true
	}
	if percent <= 0 {
		return false
	}
	if isT52RollCustom() {
		return t52RollFn(percent)
	}
	if e == nil {
		return defaultT52Roll(percent)
	}
	return e.SkillFWLiveLocked().rollPercentLocked(target, percent, SkillFWRollAxisTrigger, cause, cause, ordinal)
}

func (e *CombatEngine) rollT60PercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t60Roll) {
		return t60Roll(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT61PercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t61Roll) {
		return t61Roll(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT50PercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t50Roll) {
		return t50Roll(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT35CounterPercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t35CounterRoll) {
		return t35CounterRoll(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT35AppendPercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t35AppendRollFn) {
		return t35AppendRollFn(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT12CounterPercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t12CounterRollFn) {
		return t12CounterRollFn(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT182PercentLocked(target *CombatFighter, percent int32, cause string, ordinal uint16) bool {
	if isCustomWrapperOverT52(t182RollFn) {
		return t182RollFn(percent)
	}
	return e.rollT52PercentLocked(target, percent, cause, ordinal)
}

func (e *CombatEngine) rollT16PercentLocked(target *CombatFighter, pct float64, cause string, ordinal uint16) bool {
	if t16RollForTest != nil {
		return t16RollForTest(pct)
	}
	return e.rollT60PercentLocked(target, int32(pct+0.5), cause, ordinal)
}

func (e *CombatEngine) rollT296PercentLocked(target *CombatFighter, pct int32, cause string, ordinal uint16) bool {
	if pct >= 100 {
		return true
	}
	if pct <= 0 {
		return false
	}
	return e.rollT60PercentLocked(target, pct, cause, ordinal)
}

func (e *CombatEngine) superCatRollPermilleLocked(target *CombatFighter, permille int32, cause string, ordinal uint16) bool {
	if permille <= 0 {
		return false
	}
	if permille >= 1000 {
		return true
	}
	if isProbabilityRollerCustom() {
		pct := (permille + 5) / 10
		if pct <= 0 {
			pct = 1
		}
		return probabilityRoller(pct)
	}
	if e == nil {
		return superCatRollPermille(permille)
	}
	return e.SkillFWLiveLocked().rollPermilleLocked(target, permille, SkillFWRollAxisTrigger, cause, cause, ordinal)
}
