package combat

import "reflect"

// The phase index is also the dependency order. Event callbacks have no
// guaranteed position relative to another callback or to an active cast.
const (
	skillAllBeforeHit = iota
	skillAllAfterHit
	skillAllAfterState
	skillAllAfterAction
)

var skillAllCastPhases = [...]string{
	skillAllBeforeHit: "before-hit", skillAllAfterHit: "after-hit",
	skillAllAfterState: "after-state", skillAllAfterAction: "after-action",
}

func skillAllPhaseIndex(name string) int {
	for i, p := range skillAllCastPhases {
		if p == name {
			return i
		}
	}
	return -1
}

// countUnits distinguishes the number of affected units/instances from a
// single successful hit. A numeric amount (HP, gauge, etc.) is not a count.
type skillAllActionRule struct {
	kind       SkillFWEffectKind
	countUnits bool
}

var skillAllActions = map[SkillFWOpKind]skillAllActionRule{
	SkillFWOpDamage:         {SkillFWEffectDamage, false},
	SkillFWOpHeal:           {SkillFWEffectHeal, false},
	SkillFWOpShield:         {SkillFWEffectShield, false},
	SkillFWOpGauge:          {SkillFWEffectGauge, false},
	SkillFWOpDispel:         {SkillFWEffectDispel, true},
	SkillFWOpCleanse:        {SkillFWEffectDispel, true},
	SkillFWOpApplyStatus:    {SkillFWEffectStatus, false},
	SkillFWOpResource:       {SkillFWEffectStatus, false},
	SkillFWOpCD:             {SkillFWEffectStatus, false},
	SkillFWOpAppendCast:     {SkillFWEffectStatus, false},
	SkillFWOpReaction:       {SkillFWEffectStatus, false},
	SkillFWOpRemoveStatus:   {SkillFWEffectStatus, true},
	SkillFWOpExtraTurn:      {SkillFWEffectStatus, true},
	SkillFWOpSummon:         {SkillFWEffectStatus, true},
	SkillFWOpTransferStatus: {SkillFWEffectStatus, true},
	SkillFWOpExtendStatus:   {SkillFWEffectStatus, true},
	SkillFWOpShortenStatus:  {SkillFWEffectStatus, true},
	SkillFWOpDeriveAttr:     {SkillFWEffectStatus, true},
	SkillFWOpClearDerived:   {SkillFWEffectStatus, true},
	SkillFWOpDetonate:       {SkillFWEffectStatus, true},
	SkillFWOpAllyAssist:     {SkillFWEffectStatus, true},
}

// Check before cloning, recursive condition validation or writing identity.
func skillAllConditionCycle(head *SkillAllCondition) bool {
	slow, fast := head, head
	for fast != nil && fast.And != nil {
		slow, fast = slow.And, fast.And.And
		if slow == fast {
			return true
		}
	}
	return false
}

func skillAllDependencies(n int, at func(int) *SkillAllEffect) string {
	_, why := skillAllFirstDependency(n, at)
	return why
}

func skillAllFirstDependency(n int, at func(int) *SkillAllEffect) (int, string) {
	for i := 0; i < n; i++ {
		if problem := skillAllDependencyAt(n, at, i); problem.detail != "" {
			return i, problem.detail
		}
	}
	return -1, ""
}

// The compiler stops at the first bad consumer. The offline audit walks all
// slots with this same predicate. Internal positions are zero based, -1 is absent.
type skillAllDependency struct {
	producer            int
	code, field, detail string
}

func skillAllDependencyAt(n int, at func(int) *SkillAllEffect, i int) skillAllDependency {
	none := skillAllDependency{producer: -1}
	e := at(i)
	if e == nil {
		return none
	}
	if skillAllConditionCycle(&e.Condition) {
		return skillAllDependency{-1, "condition-cycle", "Condition", "condition cycle"}
	}
	if skillAllConditionCycle(&e.Candidate) {
		return skillAllDependency{-1, "condition-cycle", "Candidate", "condition cycle"}
	}
	for j := 0; j < i; j++ {
		prev := at(j)
		if prev == nil {
			continue
		}
		if e.ChanceGroup != "" && prev.ChanceGroup == e.ChanceGroup && prev.Chance != e.Chance {
			return skillAllDependency{j, "chance-conflict", "ChanceGroup", "conflicting clause chances"}
		}
		takeover := e.Replaces != "" && e.Replaces == prev.Replaces
		appendOnce := e.Action == SkillFWOpAppendCast && prev.Action == e.Action
		multiStatus := e.Action == SkillFWOpApplyStatus && e.SameCastMultiInstance
		if (takeover || appendOnce) && !multiStatus && reflect.DeepEqual(e, prev) {
			return skillAllDependency{j, "duplicate-owner", "Replaces", "duplicate primitive replacement or one-shot append"}
		}
	}
	v := e.Value
	if v.Basis != "applied-count" {
		return none
	}
	if v.AppliedState < 0 || (v.AppliedState > 0) == (v.ResultSource != "") {
		return skillAllDependency{-1, "source-count", "Value", "applied-count needs one source"}
	}
	// Native applications need no synthetic producer.
	if v.AppliedState > 0 {
		return none
	}
	src := -1
	for j := 0; j < n; j++ {
		if p := at(j); p != nil && p.Source.Path == v.ResultSource {
			if src >= 0 {
				return skillAllDependency{-1, "ambiguous-source", "Value.ResultSource", "ambiguous result source"}
			}
			src = j
		}
	}
	if src < 0 {
		return skillAllDependency{-1, "missing-source", "Value.ResultSource", "missing result source"}
	}
	prior, rank := skillAllPhaseIndex(at(src).Phase), skillAllPhaseIndex(e.Phase)
	if prior < 0 || prior > rank || prior == rank && src >= i {
		return skillAllDependency{src, "source-order", "Value.ResultSource", "result source must execute earlier"}
	}
	return skillAllDependency{producer: src}
}
