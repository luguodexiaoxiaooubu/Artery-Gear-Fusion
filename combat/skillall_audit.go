package combat

import (
	"fmt"
	"strings"
)

// SkillAllAuditRule is an authored partition row, before live assembly.
// The two skill spaces share overview data but never share effect identity.
type SkillAllAuditRule struct {
	Key       SkillFWSkillKey
	MaxLevel  int32
	Partition string
	Effects   []SkillAllEffect
}

// SkillAllAuditCatalog supplies exact lookups from a single snapshot. A nil
// function explicitly means unavailable and must not be treated as "found".
type SkillAllAuditCatalog struct {
	MaxLevel func(SkillFWSkillKey) (int32, bool)
	State    func(int32) bool
	Summon   func(int32) bool
}

type SkillAllAuditReference struct {
	Slot                  int
	Field, Domain, Status string
	ID                    int32
	Skill                 SkillFWSkillKey
}
type SkillAllRuleAnalysis struct {
	Edges      []SkillAllAuditEdge
	References []SkillAllAuditReference
	Issues     []SkillAllAuditIssue
}

func (a *SkillAllRuleAnalysis) add(slot int, code, severity, field, detail string) {
	a.Issues = append(a.Issues, SkillAllAuditIssue{Code: code, Severity: severity, Slot: slot, Field: field, Detail: detail})
}

func (a *SkillAllRuleAnalysis) reference(c SkillAllAuditCatalog, r SkillAllAuditReference) {
	r.Status = "unresolved"
	switch r.Domain {
	case "skill":
		if !skillAllReferenceKey(r.Skill) {
			r.Status = "invalid"
		} else if c.MaxLevel != nil {
			maxLevel, ok := c.MaxLevel(r.Skill)
			switch {
			case !ok:
				r.Status = "missing"
			case !SkillFWIsLevelLegal(r.Skill.Level, maxLevel):
				r.Status = "level"
			default:
				r.Status = "resolved"
			}
		}
	case "state", "summon":
		lookup := c.State
		if r.Domain == "summon" {
			lookup = c.Summon
		}
		if r.ID <= 0 {
			r.Status = "invalid"
		} else if lookup != nil {
			if lookup(r.ID) {
				r.Status = "resolved"
			} else {
				r.Status = "missing"
			}
		}
	}
	a.References = append(a.References, r)
	if r.Status != "resolved" {
		severity := "error"
		if r.Status == "unresolved" {
			severity = "warning"
		}
		a.add(r.Slot, "reference-"+r.Status, severity, r.Field, fmt.Sprintf("%s %d (%s, level %d)", r.Domain, r.ID, r.Skill.Space, r.Skill.Level))
	}
}

func (a *SkillAllRuleAnalysis) source(slot int, field string, src SkillFWSourceRef) {
	if src.State != SkillFWEvVerified || !combatSlimMeta && strings.TrimSpace(src.Path) == "" {
		a.add(slot, "source-unverified", "error", field, "missing verified evidence or path")
	}
	switch src.Kind {
	case SkillFWSrcOriginalConfig, SkillFWSrcDeviceLua, SkillFWSrcI18nExact:
	case SkillFWSrcCurrentImpl, SkillFWSrcHistorical:
		a.add(slot, "source-indirect", "warning", field+".Kind", "secondary source alone cannot establish the original rule")
	default:
		a.add(slot, "source-kind", "error", field+".Kind", "unknown source kind")
	}
	// Provenance completeness is distinct from the rule's enable decision.
	var missing []string
	for _, v := range []struct{ k, val string }{{"Hash", src.Hash}, {"Version", src.Version}, {"ExtractionTime", src.ExtractionTime}, {"ModifiedStatus", src.ModifiedStatus}} {
		if t := strings.TrimSpace(v.val); t == "" || strings.EqualFold(t, "unknown") {
			missing = append(missing, v.k)
		}
	}
	if len(missing) > 0 {
		a.add(slot, "source-metadata", "info", field, strings.Join(missing, ", "))
	}
}

func (a *SkillAllRuleAnalysis) references(c SkillAllAuditCatalog, slot int, k SkillFWSkillKey, e *SkillAllEffect) {
	state := func(field string, id int32) {
		a.reference(c, SkillAllAuditReference{Slot: slot, Field: field, Domain: "state", ID: id})
	}
	skill := func(field string, key SkillFWSkillKey) {
		a.reference(c, SkillAllAuditReference{Slot: slot, Field: field, Domain: "skill", ID: key.ID, Skill: key})
	}
	if e.StateID != 0 {
		state("StateID", e.StateID)
	}
	for j, id := range e.StateChoices {
		state(fmt.Sprintf("StateChoices[%d]", j), id)
	}
	if e.Value.AppliedState != 0 {
		state("Value.AppliedState", e.Value.AppliedState)
	}
	// skillAllCountMatchingState interprets smaller filters as influence IDs.
	if (e.Value.Basis == "self-state-count" || e.Value.Basis == "target-state-count") && e.Value.StateFilter > 10000 {
		state("Value.StateFilter", e.Value.StateFilter)
	}
	if e.CDSkill != (SkillFWSkillKey{}) {
		skill("CDSkill", e.CDSkill)
	}
	if e.Action == SkillFWOpAppendCast {
		skill("AppendSkill", e.AppendSkill)
	}
	if e.Action == SkillFWOpReaction {
		skill("ReactionOverview", SkillFWSkillKey{Space: k.Space, ID: e.ReactionOverview, Level: e.ReactionLevel})
	}
	if e.Action == SkillFWOpSummon {
		a.source(slot, "SummonSource", e.SummonSource)
		for j, sp := range e.SummonSpecs {
			a.reference(c, SkillAllAuditReference{Slot: slot, Field: fmt.Sprintf("SummonSpecs[%d]", j), Domain: "summon", ID: sp.SummonID})
		}
	}
	for _, chain := range []struct {
		name string
		head *SkillAllCondition
	}{{"Condition", &e.Condition}, {"Candidate", &e.Candidate}} {
		if skillAllConditionCycle(chain.head) {
			continue
		}
		for depth, n := 0, chain.head; n != nil; depth, n = depth+1, n.And {
			switch n.Kind {
			case "has-state", "lacks-state", "applied-state", "ally-has-state", "other-ally-has-state", "enemy-any-has-state", "enemy-none-has-state", "enemy-all-have-state":
				state(fmt.Sprintf("%s[%d].Value", chain.name, depth), n.Value)
			case "cd-ready", "cd-on-cooldown":
				skill(fmt.Sprintf("%s[%d].Skill", chain.name, depth), n.Skill)
			}
		}
	}
}

// SkillAllAnalyze performs a read-only preflight. It never installs a rule,
// consults a running battle or draws randomness. Slots refer to authored order.
func SkillAllAnalyze(r SkillAllAuditRule, c SkillAllAuditCatalog) SkillAllRuleAnalysis {
	var a SkillAllRuleAnalysis
	if !skillAllReferenceKey(r.Key) {
		a.add(0, "owner-key", "error", "Key", "expected a positive combat skill key")
	}
	if !SkillFWIsLevelLegal(r.Key.Level, r.MaxLevel) {
		a.add(0, "owner-level", "error", "Key.Level", "illegal level for overview row")
	}
	if c.MaxLevel != nil {
		limit, ok := c.MaxLevel(r.Key)
		if !ok {
			a.add(0, "owner-missing", "error", "Key", "owner absent from catalog")
		} else if limit != r.MaxLevel {
			a.add(0, "owner-limit", "error", "MaxLevel", "owner level bound differs from catalog")
		}
	}
	if len(r.Effects) == 0 {
		a.add(0, "empty-rule", "error", "Effects", "no authored effects")
	}
	edges, issues := skillAllAuditGraph(r.Effects)
	a.Edges = edges
	a.Issues = append(a.Issues, issues...)
	for i := range r.Effects {
		e := &r.Effects[i]
		slot := i + 1
		a.source(slot, "Source", e.Source)
		if why := skillAllValidate(*e, r.Key); why != "" && why != "condition cycle" && why != "missing verified per-effect source" {
			a.add(slot, "typed-effect", "error", "Effect", why)
		}
		if e.Phase != "event" && e.OwnerRole != "" {
			a.add(slot, "unused-role", "warning", "OwnerRole", "owner role outside an event")
		}
		if e.Value.Basis != "applied-count" && (e.Value.ResultSource != "" || e.Value.AppliedState != 0) {
			a.add(slot, "unused-source", "error", "Value", "only applied-count consumes a result source")
		}
		a.references(c, slot, r.Key, e)
	}
	return a
}
