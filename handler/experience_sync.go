package handler

import (
	"server/config"
	"server/storage"
)

// One view per read phase. Never reuse one across a mutation or store it on
// the shared handler. A check of 11 equipment tasks needs one inventory pass.
type trainingView struct {
	h          *ExperienceHandler
	uid        int32
	levels     storage.TrainingLevels
	haveLevels bool
	roster     []storage.TrainingUnit
}

func (v *trainingView) gearAtLeast(level int32) int32 {
	if !v.haveLevels {
		v.levels = v.h.store.TrainingEquipLevels(v.uid)
		v.haveLevels = true
	}
	return v.levels.AtLeast(level)
}

func (v *trainingView) units() []storage.TrainingUnit {
	if v.roster == nil {
		v.roster = v.h.store.TrainingRoster(v.uid)
	}
	return v.roster
}

// TrainingScope identifies the facts an operation can change. A zero mask is a
// cheap no-op even when the caller has no experience handler (e.g. RTA).
type TrainingScope uint16

const (
	TrainingPVE TrainingScope = 1 << iota
	TrainingEquip
	TrainingRoster
	TrainingDraw
	TrainingSkill
	TrainingHome
	TrainingExercise
	TrainingAll = TrainingPVE | TrainingEquip | TrainingRoster | TrainingDraw | TrainingSkill | TrainingHome | TrainingExercise
)

func trainingScopeForType(ft int32) TrainingScope {
	switch ft {
	case 6, 15, 17, 28, 29, 45:
		return TrainingPVE
	case 18, 51, 84:
		return TrainingEquip
	case 23, 25, 55, 56:
		return TrainingRoster
	case 21:
		return TrainingDraw
	case 24:
		return TrainingSkill
	case 47, 48, 57:
		return TrainingHome
	case 46:
		return TrainingExercise
	default:
		return 0
	}
}

func (h *ExperienceHandler) indexTrainingRules() {
	h.trainingRules = make(map[TrainingScope][]*config.ExperienceTaskConfig)
	for _, expID := range h.cfg.ExperienceConfigIDs() {
		for _, stage := range h.cfg.ExperienceStageTaskIDs(expID) {
			for _, id := range stage {
				row, ok := h.cfg.GetExperienceTask(id)
				if !ok || row == nil {
					continue
				}
				domain := trainingScopeForType(row.FunType)
				h.trainingRules[domain] = append(h.trainingRules[domain], row)
			}
		}
	}
}

type trainingCheck struct {
	rule *config.ExperienceTaskConfig
	cur  int32
}

// TrainingWatch is request-local. Both reads run inside the existing UID
// dispatch lock. Claims and deferred offline results have their own triggers.
type TrainingWatch struct {
	uid    int32
	checks []trainingCheck
}

func (h *ExperienceHandler) WatchTraining(uid int32, scope TrainingScope) *TrainingWatch {
	if scope == 0 || uid <= 0 || h == nil || h.cfg == nil || h.store == nil {
		return nil
	}
	h.trainingOnce.Do(h.indexTrainingRules)
	claimed, _, ok := h.store.ExpStateSnapshot(uid)
	if !ok {
		return nil
	}
	count := 0
	for domain, rules := range h.trainingRules {
		if domain&scope != 0 {
			count += len(rules)
		}
	}
	if count == 0 {
		return nil
	}
	v := trainingView{h: h, uid: uid}
	w := &TrainingWatch{uid: uid, checks: make([]trainingCheck, 0, count)}
	for domain, rules := range h.trainingRules {
		if domain&scope == 0 {
			continue
		}
		for _, r := range rules {
			if claimed[r.ID] {
				continue
			}
			_, cur := v.progress(r)
			w.checks = append(w.checks, trainingCheck{r, cur})
		}
	}
	return w
}

// A changed task requires a complete replacement: InitData clears both lists.
func (h *ExperienceHandler) ChangedTrainingPush(uid int32, w *TrainingWatch) []byte {
	if w == nil || w.uid != uid || h == nil || h.store == nil || h.cfg == nil {
		return nil
	}
	v := trainingView{h: h, uid: uid}
	for _, c := range w.checks {
		if _, cur := v.progress(c.rule); cur != c.cur {
			return h.BuildExperiencePush(uid)
		}
	}
	return nil
}
