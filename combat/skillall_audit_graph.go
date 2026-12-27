package combat

import "reflect"

// SkillAllAuditIssue uses the human-facing partition slot convention
// (one based). Zero means the whole rule, or no related slot.
type SkillAllAuditIssue struct {
	Code, Severity, Field, Detail string
	Slot, Related                 int
}

type SkillAllAuditEdge struct {
	From, To int
	Kind     string
}

// A result consumer has at most one exact producer. A backwards walk over
// these links needs no recursion, including for a long, malformed cycle.
func skillAllAuditGraph(effects []SkillAllEffect) ([]SkillAllAuditEdge, []SkillAllAuditIssue) {
	at := func(i int) *SkillAllEffect { return &effects[i] }
	var edges []SkillAllAuditEdge
	var issues []SkillAllAuditIssue
	pred := make([]int, len(effects)+1)
	for i := range effects {
		d := skillAllDependencyAt(len(effects), at, i)
		// A repeated token alone proves nothing. Report equivalent clauses
		// with different provenance for review, never suppress their execution.
		e := effects[i]
		if d.code == "" && (e.Replaces != "" || e.Action == SkillFWOpAppendCast) && !(e.SameCastMultiInstance && e.Action == SkillFWOpApplyStatus) {
			for j := 0; j < i; j++ {
				other := effects[j]
				if other.Replaces != e.Replaces || other.Action != e.Action {
					continue
				}
				other.Source, other.SummonSource = e.Source, e.SummonSource
				if reflect.DeepEqual(other, e) {
					issues = append(issues, SkillAllAuditIssue{"equivalent-owner", "warning", "Replaces", "same action with distinct evidence", i + 1, j + 1})
					break
				}
			}
		}
		if d.detail != "" {
			issues = append(issues, SkillAllAuditIssue{d.code, "error", d.field, d.detail, i + 1, d.producer + 1})
		}
		if d.producer >= 0 && (d.code == "" || d.code == "source-order") {
			pred[i+1] = d.producer + 1
			edges = append(edges, SkillAllAuditEdge{From: d.producer + 1, To: i + 1, Kind: "result"})
		}
	}
	visited := make([]int, len(pred))
	for i := 1; i < len(pred); i++ {
		j := i
		for j != 0 && visited[j] == 0 {
			visited[j] = i
			j = pred[j]
		}
		if j != 0 && visited[j] == i {
			issues = append(issues, SkillAllAuditIssue{"result-cycle", "error", "Value.ResultSource", "result dependency cycle", j, pred[j]})
		}
	}
	return edges, issues
}
