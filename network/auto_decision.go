package network

import (
	"log"
	"os"
	"server/combat"
	"server/storage"
)

func autoPlanSquadID(battleType, squadID int32) int32 {
	if battleType == battleTypeWorldBoss || battleType == battleTypeCatball || squadID <= 0 {
		return 0
	}
	return squadID
}

type autoTurn struct {
	skill          *combat.CombatSkill
	result         *combat.SkillExecutionResult
	target, filter int32
	priority       combat.TargetPriority
}

func pickAutoSkillTrace(actor *combat.CombatFighter, engine *combat.CombatEngine, bossOnly bool, slots []combat.SkillPlanSlot, trace combat.AutoSkillTrace) *combat.CombatSkill {
	if len(slots) == 0 {
		slots = combat.EquippedAutoPlan(actor)
	}
	var allies, foes map[int32]*combat.CombatFighter
	if engine != nil {
		allies, foes = engine.Players, engine.Enemies
	}
	if trace != nil && bossOnly && !engineHasAliveBoss(engine) {
		for _, slot := range slots {
			if slot.SkillPos == 3 {
				trace(slot, "boss_only")
			}
		}
	}
	return combat.ChooseAutoSkill(actor, filterSlotsByBossOnly(engine, bossOnly, slots), allies, foes, trace)
}

// executeAutoTurn is shared by TCP and offline combat. The turn snapshot
// is released before evaluating conditions or taking the engine lock.
func executeAutoTurn(store *storage.Store, uid, battleType, squadID int32, engine *combat.CombatEngine, actor *combat.CombatFighter, manualSide string, manualPos int32) autoTurn {
	var out autoTurn
	if actor == nil || engine == nil || store == nil || actor.IsDead {
		return out
	}
	form := combat.CombatFormChange(actor)
	plan := store.AutoPlanForTurn(uid, autoPlanSquadID(battleType, squadID), actor.ID, form)
	slots := plan.Slots
	if len(slots) == 0 {
		slots = combat.EquippedAutoPlan(actor)
	}
	var trace combat.AutoSkillTrace
	legacyLog := os.Getenv("AGF_AUTO_TRACE") == "1"
	recording := engine.IsRecordingBattle()
	if legacyLog || recording {
		trace = func(slot combat.SkillPlanSlot, reason string) {
			if recording {
				engine.RecordAutoDecision(actor, slot, reason, 0)
			}
			if !legacyLog {
				return
			}
			log.Printf("[Auto] actor=%d pos=%d form=%d requested=%d plan=%d default=%t slot=%d order=%d cond=%d priority=%d reason=%s", actor.ID, actor.Position, form, plan.Preferred, plan.PlanID, len(plan.Slots) == 0, slot.SkillPos, slot.Index, slot.Condition, slot.Priority, reason)
		}
	}
	sk := pickAutoSkillTrace(actor, engine, plan.BossOnly, slots, trace)
	if sk == nil {
		return out
	}
	cast := func(sk *combat.CombatSkill) autoTurn {
		t := autoTurn{skill: sk}
		var capture func(string, int32)
		var selected combat.SkillPlanSlot
		var route string
		if recording {
			selected = combat.SkillPlanSlot{SkillPos: sk.SkillPos, SkillID: sk.OverviewID}
			capture = func(reason string, priority int32) {
				if reason == "boss" {
					filterSlot := selected
					filterSlot.Priority = priority
					engine.RecordAutoDecision(actor, filterSlot, reason, 0)
					return
				}
				route = reason
				selected.Priority = priority
			}
		}
		t.target, t.filter, t.priority = resolveTurnTargetObserved(engine, plan.BossFilter, actor, sk, slots, manualSide, manualPos, capture)
		if recording {
			engine.RecordAutoDecision(actor, selected, route, t.target)
		}
		t.result = engine.ExecuteSkillForActor(actor, sk.SkillPos, t.target)
		if recording {
			reason := "rejected"
			if t.result != nil && t.result.ErrorCode == 0 {
				reason = "accepted"
			}
			engine.RecordAutoDecision(actor, selected, reason, t.target)
		}
		if legacyLog {
			log.Printf("[Auto] actor=%d skill=%d focus=%d target=%d filter=%d accepted=%t", actor.ID, sk.OverviewID, manualPos, t.target, t.filter, t.result != nil && t.result.ErrorCode == 0)
		}
		return t
	}
	out = cast(sk)
	if (out.result == nil || out.result.ErrorCode != 0) && sk.SkillPos != 1 && !actor.IsDead {
		if basic := combat.ChooseAutoSkill(actor, []combat.SkillPlanSlot{{SkillPos: 1}}, engine.Players, engine.Enemies, trace); basic != nil && basic.SkillPos == 1 {
			return cast(basic)
		}
	}
	return out
}
