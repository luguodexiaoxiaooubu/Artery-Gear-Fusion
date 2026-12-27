package combat

import "log"

// SkillFWHasBlockingIssue exposes the existing severity policy across packages.
func SkillFWHasBlockingIssue(issues []SkillFWIssue) bool { return skillFWHasBlockingIssue(issues) }

func (rt *SkillFWLiveRuntime) recordInstallIssuesLocked(issues []SkillFWIssue) {
	rt.installIssues = append([]SkillFWIssue(nil), issues...)
}

// SkillFWIssues returns an owned copy of the latest attempted assembly's issues.
func (e *CombatEngine) SkillFWIssues() []SkillFWIssue {
	e.mu.RLock()
	defer e.mu.RUnlock()
	if e.skillFWLive == nil {
		return nil
	}
	return append([]SkillFWIssue(nil), e.skillFWLive.installIssues...)
}

// SkillFWInstallReady reports the latest candidate. A blocked candidate leaves
// the previous installed definitions and completed receipts intact.
func (e *CombatEngine) SkillFWInstallReady() bool {
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.skillFWLive == nil || !skillFWHasBlockingIssue(e.skillFWLive.installIssues)
}

func (e *CombatEngine) skillFWLogInstallIssuesLocked(issues []SkillFWIssue) {
	if e == nil || e.shadowSim {
		return
	}
	blocking, nonblocking, first := 0, 0, -1
	for i, iss := range issues {
		if iss.Blocking {
			blocking++
			if first < 0 {
				first = i
			}
		} else {
			nonblocking++
		}
	}
	if first >= 0 {
		iss := issues[first]
		log.Printf("[SKILLFW] battle=%d candidate blocked; blocking=%d nonblocking=%d first=%s/%s %s", e.BattleID, blocking, nonblocking, iss.Class, iss.Code, iss.Detail)
	} else if nonblocking > 0 {
		log.Printf("[SKILLFW] battle=%d candidate ready; nonblocking=%d", e.BattleID, nonblocking)
	}
}
