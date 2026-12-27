package combat

import "fmt"

// All candidates get the same horizon. The budget is checked between native
// casts. A partially evaluated frontier never contributes to the ordering.
type rtaShadowPlan struct{ width, samples, replies int }

func planRTAShadow(level uint8, alive int, gap float64, leader *rtaApexCand) rtaShadowPlan {
	plan := rtaShadowPlan{width: 3, samples: 2}
	chain := leader.grantsExtra || leader.prof.isMorph || leader.prof.isRevive || leader.delta.revivedAllyMask != 0
	if gap > 240 && !chain && alive > 4 {
		return rtaShadowPlan{width: 2, samples: 1}
	}
	if level == RTATacticalLevelMythic && (chain || gap < 95 || alive <= 4) {
		plan.width = 2
		plan.replies = 1
		if alive <= 4 || chain {
			plan.replies = 2
		}
	}
	if gap < 35 && alive <= 4 {
		plan.samples = 3
	}
	return plan
}

type rtaShadowTrial struct {
	sim *CombatEngine
	rt  *SkillFWLiveRuntime
}

// One timeline slot, not necessarily the other team. A forced skip consumes
// the slot. Never run a second rollout recursively or use the live RNG.
func (trial *rtaShadowTrial) follow(base *rtaShadowBaseline) (score float64, ok bool) {
	defer func() {
		if recover() != nil {
			score, ok = 0, false
		}
	}()
	sim, rt := trial.sim, trial.rt
	if sim == nil || !sim.shadowSim || rt == nil || rt.Engine != sim {
		return 0, false
	}
	if !sim.IsAllPlayersDead() && !sim.IsAllEnemiesDead() {
		if a := sim.CurrentActor; a != nil {
			end := rt.RunActorRoundEndLocked(rt.RoundEndKeyLocked(a), a)
			if skillFWHasBlockingIssue(end.Result.Issues) {
				return 0, false
			}
		}
		if !sim.IsAllPlayersDead() && !sim.IsAllEnemiesDead() {
			rt.NextRoundLocked()
			a := rt.AdvanceTimelineLocked()
			if a == nil {
				return 0, false
			}
			if !a.IsDead && !IsFighterStunned(a) {
				sk, tp, chosen := sim.ChooseRTAActionWithLevelLocked(a, RTATacticalLevelVeteran)
				ref, bound := rt.LiveActorRefLocked(a)
				if !chosen || !bound {
					return 0, false
				}
				key := fmt.Sprintf("rta-reply:%d:%d", sim.Round, a.Position)
				res := sim.SkillFWExecuteCastForActorLocked(key, a.ID, ref, sk, tp, nil, false, false, nil)
				if res == nil || res.ErrorCode != 0 {
					return 0, false
				}
			}
		}
	}
	return evaluateRTAShadowBoardDelta(sim, base), true
}
