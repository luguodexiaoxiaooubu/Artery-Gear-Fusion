package storage

import (
	"errors"
	"log"

	"server/config"
	"server/model"
)

// ErrHardChapterSectionLocked rejects settlement or battle allocation for a
// hard-chapter node whose authoritative entry gate is not open.
var ErrHardChapterSectionLocked = errors.New("hard chapter section locked")

func hardChapterSectionPassedInChapter(pve *model.PlayerPveState, chapterID, sectionID int32) bool {
	if pve == nil || chapterID == 0 || sectionID == 0 {
		return false
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false
	}
	sectionCfg, ok := cfg.GetSection(sectionID)
	if !ok || sectionCfg == nil || sectionCfg.Chapter != chapterID {
		return false
	}
	chapter := pve.Chapters[chapterID]
	if chapter == nil {
		return false
	}
	section := chapter.Sections[sectionID]
	return section != nil && section.State == model.SectionStatePass
}

func hardChapterNormalPrerequisiteMetLocked(pve *model.PlayerPveState, rule config.HardChapterUnlockRequirement) bool {
	if hardChapterSectionPassedInChapter(pve, rule.NormalChapterID, rule.NormalPrerequisiteID) {
		return true
	}
	if rule.AltNormalPrerequisiteID != 0 && hardChapterSectionPassedInChapter(pve, rule.NormalChapterID, rule.AltNormalPrerequisiteID) {
		return true
	}
	return false
}

func hardChapterRequirementsMetLocked(pve *model.PlayerPveState, rule config.HardChapterUnlockRequirement) bool {
	if pve == nil {
		return false
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false
	}
	globalCfg, ok := cfg.GetSection(config.HardModeFunctionOpenSectionID)
	if !ok || globalCfg == nil || !hardChapterSectionPassedInChapter(pve, globalCfg.Chapter, config.HardModeFunctionOpenSectionID) {
		return false
	}
	if !hardChapterNormalPrerequisiteMetLocked(pve, rule) {
		return false
	}
	if rule.PreviousHardChapterID == 0 {
		return true
	}
	previousCfg, ok := cfg.GetSection(rule.PreviousHardFinalSection)
	if !ok || previousCfg == nil || previousCfg.Chapter != rule.PreviousHardChapterID {
		return false
	}
	previous := pve.Chapters[rule.PreviousHardChapterID]
	if previous == nil {
		return false
	}
	final := previous.Sections[rule.PreviousHardFinalSection]
	return final != nil && final.State == model.SectionStatePass
}

func hardChapterHasPlayableSection(chapter *model.PlayerChapter) bool {
	if chapter == nil {
		return false
	}
	for _, section := range chapter.Sections {
		if section != nil && section.State != model.SectionStateLock {
			return true
		}
	}
	return false
}

// ensureHardChapterUnlocksLocked materializes verified hard chapters 1-17 and
// unlocks only their configured entrance. It never copies a normal Pass into a
// hard Pass and never awards a hard clear.
func (s *Store) ensureHardChapterUnlocksLocked(pve *model.PlayerPveState, now int64) bool {
	if pve == nil || pve.Chapters == nil {
		return false
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false
	}

	changed := false
	for _, chapterID := range config.HardChapterUnlockRuleIDs() {
		rule, ok := config.HardChapterUnlockRule(chapterID)
		if !ok || !hardChapterRequirementsMetLocked(pve, rule) {
			continue
		}
		chapterCfg, ok := cfg.GetChapter(chapterID)
		if !ok || chapterCfg == nil || chapterCfg.Type != 2 || chapterCfg.Normal != rule.NormalChapterID {
			continue
		}
		entranceCfg, ok := cfg.GetSection(rule.EntranceSectionID)
		if !ok || entranceCfg == nil || entranceCfg.Chapter != chapterID || entranceCfg.BranchType != 0 {
			continue
		}
		order, ok := config.HardChapterSectionOrder(chapterID)
		if !ok {
			continue
		}

		chapter := pve.Chapters[chapterID]
		chapterChanged := false
		if chapter == nil {
			chapter = &model.PlayerChapter{
				ChapterID:     chapterID,
				Chests:        initChapterChests(chapterID),
				Sections:      make(map[int32]*model.PlayerSection),
				LastSectionID: rule.EntranceSectionID,
				IsNew:         true,
				UpdatedAt:     now,
			}
			pve.Chapters[chapterID] = chapter
			chapterChanged = true
		}
		if chapter.Sections == nil {
			chapter.Sections = make(map[int32]*model.PlayerSection)
			chapterChanged = true
		}
		if chapter.Chests == nil {
			chapter.Chests = initChapterChests(chapterID)
			chapterChanged = true
		}
		if chapter.LastSectionID == 0 {
			chapter.LastSectionID = rule.EntranceSectionID
			chapterChanged = true
		}

		for _, sectionID := range order {
			sectionCfg, ok := cfg.GetSection(sectionID)
			if !ok || sectionCfg == nil || sectionCfg.Chapter != chapterID {
				continue
			}
			if chapter.Sections[sectionID] != nil {
				continue
			}
			chapter.Sections[sectionID] = &model.PlayerSection{
				SectionID: sectionID,
				ChapterID: chapterID,
				State:     model.SectionStateLock,
				PassCount: 0,
				StarBits:  0,
				Stars:     initSectionStars(sectionID),
				UpdatedAt: now,
			}
			chapterChanged = true
		}

		entrance := chapter.Sections[rule.EntranceSectionID]
		if entrance == nil {
			entrance = &model.PlayerSection{
				SectionID: rule.EntranceSectionID,
				ChapterID: chapterID,
				State:     model.SectionStateLock,
				Stars:     initSectionStars(rule.EntranceSectionID),
			}
			chapter.Sections[rule.EntranceSectionID] = entrance
			chapterChanged = true
		}
		if entrance.State == model.SectionStateLock {
			entrance.State = model.SectionStateUnlock
			entrance.UpdatedAt = now
			chapterChanged = true
			log.Printf("[PVE] 困难章节 %d 入口 %d 解锁", chapterID, rule.EntranceSectionID)
		}

		if chapterChanged {
			chapter.UpdatedAt = now
			changed = true
		}
	}
	return changed
}

// hardChapterFrontierLastSectionIDLocked computes the authoritative main-combat
// frontier (sectionType == 1 && branchType == 0) in ChapterData order:
//   - furthest Unlock main battle section if any exists;
//   - else furthest Pass main battle section;
//   - else rule.EntranceSectionID.
//
// Returns 0 when the chapter has no playable section so all-Lock chapters are
// never mutated.
func hardChapterFrontierLastSectionIDLocked(cfg *config.ConfigManager, chapter *model.PlayerChapter, rule config.HardChapterUnlockRequirement) int32 {
	if cfg == nil || chapter == nil || !hardChapterHasPlayableSection(chapter) {
		return 0
	}
	order, ok := config.HardChapterSectionOrder(chapter.ChapterID)
	if !ok {
		return rule.EntranceSectionID
	}
	var lastUnlock, lastPass int32
	for _, sectionID := range order {
		section := chapter.Sections[sectionID]
		if section == nil || section.State == model.SectionStateLock {
			continue
		}
		sectionCfg, ok := cfg.GetSection(sectionID)
		if !ok || sectionCfg == nil || sectionCfg.Chapter != chapter.ChapterID || sectionCfg.SectionType != 1 || sectionCfg.BranchType != 0 {
			continue
		}
		switch section.State {
		case model.SectionStateUnlock:
			lastUnlock = sectionID
		case model.SectionStatePass:
			lastPass = sectionID
		}
	}
	if lastUnlock != 0 {
		return lastUnlock
	}
	if lastPass != 0 {
		return lastPass
	}
	return rule.EntranceSectionID
}

// repairHardChapterSectionRoadsLocked unlocks every hard node whose complete
// authoritative predecessor set is already Pass and idempotently reconciles
// LastSectionID to the main-combat frontier. Existing Unlock/Pass nodes are
// never downgraded to Lock, and empty-road roots stay untouched unless they
// are the verified chapter entrance or an explicit interlude/branch rule.
func repairHardChapterSectionRoadsLocked(chapter *model.PlayerChapter, now int64) bool {
	if chapter == nil {
		return false
	}
	chapterRule, ok := config.HardChapterUnlockRule(chapter.ChapterID)
	if !ok {
		return false
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false
	}
	rules := config.HardChapterSectionRoads(chapter.ChapterID)

	changed := false
	for {
		stepChanged := false
		for _, rule := range rules {
			target := chapter.Sections[rule.SectionID]
			if target == nil || target.State != model.SectionStateLock {
				continue
			}
			allPassed := true
			for _, roadID := range rule.Roads {
				predecessor := chapter.Sections[roadID]
				if predecessor == nil || predecessor.State != model.SectionStatePass {
					allPassed = false
					break
				}
			}
			if !allPassed {
				continue
			}
			target.State = model.SectionStateUnlock
			target.UpdatedAt = now
			stepChanged = true
			log.Printf("[PVE] 困难章节 %d sectionRoad 解锁 %d，前置=%v", chapter.ChapterID, rule.SectionID, rule.Roads)
		}
		for _, rule := range config.HardChapterInterludeRulesForChapter(chapter.ChapterID) {
			target := chapter.Sections[rule.SectionID]
			if target == nil || target.State != model.SectionStateLock {
				continue
			}
			predecessor := chapter.Sections[rule.PrerequisiteSectionID]
			if predecessor == nil || predecessor.State != model.SectionStatePass {
				continue
			}
			sectionCfg, ok := cfg.GetSection(rule.SectionID)
			if !ok || sectionCfg == nil || sectionCfg.Chapter != chapter.ChapterID || sectionCfg.SectionType != 5 {
				continue
			}
			target.State = model.SectionStateUnlock
			target.UpdatedAt = now
			stepChanged = true
			log.Printf("[PVE] 困难章节 %d 间章解锁 %d，前置=%d", chapter.ChapterID, rule.SectionID, rule.PrerequisiteSectionID)
		}
		for _, rule := range config.HardChapterBranchRulesForChapter(chapter.ChapterID) {
			target := chapter.Sections[rule.SectionID]
			if target == nil || target.State != model.SectionStateLock {
				continue
			}
			predecessor := chapter.Sections[rule.PrerequisiteSectionID]
			if predecessor == nil || predecessor.State != model.SectionStatePass {
				continue
			}
			sectionCfg, ok := cfg.GetSection(rule.SectionID)
			if !ok || sectionCfg == nil || sectionCfg.Chapter != chapter.ChapterID || sectionCfg.BranchType != 1 {
				continue
			}
			target.State = model.SectionStateUnlock
			target.UpdatedAt = now
			stepChanged = true
			log.Printf("[PVE] 困难章节 %d 分支根解锁 %d，前置=%d", chapter.ChapterID, rule.SectionID, rule.PrerequisiteSectionID)
		}
		if !stepChanged {
			break
		}
		changed = true
	}
	if frontier := hardChapterFrontierLastSectionIDLocked(cfg, chapter, chapterRule); frontier != 0 && chapter.LastSectionID != frontier {
		chapter.LastSectionID = frontier
		changed = true
	}
	if changed {
		chapter.UpdatedAt = now
	}
	return changed
}

func unlockHardChapterNextSections(chapter *model.PlayerChapter, _ int32, now int64) bool {
	if chapter == nil {
		return false
	}
	return repairHardChapterSectionRoadsLocked(chapter, now)
}

// repairHardChapterUnlockChainLocked is the idempotent load/settlement repair
// for verified hard 1-17 saves.
func (s *Store) repairHardChapterUnlockChainLocked(pve *model.PlayerPveState, now int64) bool {
	if pve == nil {
		return false
	}
	changed := s.ensureHardChapterUnlocksLocked(pve, now)
	for _, chapterID := range config.HardChapterUnlockRuleIDs() {
		if repairHardChapterSectionRoadsLocked(pve.Chapters[chapterID], now) {
			changed = true
		}
	}
	return changed
}

func hardChapterSectionRuleLocked(sectionID int32) (config.HardChapterUnlockRequirement, bool) {
	cfg := config.GetConfigManager()
	if cfg == nil {
		return config.HardChapterUnlockRequirement{}, false
	}
	sectionCfg, ok := cfg.GetSection(sectionID)
	if !ok || sectionCfg == nil {
		return config.HardChapterUnlockRequirement{}, false
	}
	rule, ok := config.HardChapterUnlockRule(sectionCfg.Chapter)
	if !ok || rule.EntranceSectionID == 0 {
		return config.HardChapterUnlockRequirement{}, false
	}
	return rule, true
}

func hardChapterSectionEntryErrorLocked(pve *model.PlayerPveState, sectionID int32) error {
	rule, ok := hardChapterSectionRuleLocked(sectionID)
	if !ok {
		return nil
	}
	if pve != nil {
		if chapter := pve.Chapters[rule.ChapterID]; chapter != nil {
			if section := chapter.Sections[sectionID]; section != nil && section.State == model.SectionStatePass {
				// Historical clears remain replayable even if older data did not
				// persist every normal prerequisite.
				return nil
			}
		}
	}
	if !hardChapterRequirementsMetLocked(pve, rule) {
		return ErrHardChapterSectionLocked
	}
	// The configured entrance is allowed once all chapter-level gates pass; the
	// caller materializes it as Unlock without manufacturing a Pass.
	if sectionID == rule.EntranceSectionID {
		return nil
	}
	chapter := pve.Chapters[rule.ChapterID]
	if chapter == nil {
		return ErrHardChapterSectionLocked
	}
	section := chapter.Sections[sectionID]
	if section == nil {
		return ErrHardChapterSectionLocked
	}
	if interlude, ok := config.HardChapterInterludeRule(sectionID); ok {
		if interlude.ChapterID != rule.ChapterID {
			return ErrHardChapterSectionLocked
		}
		predecessor := chapter.Sections[interlude.PrerequisiteSectionID]
		if predecessor == nil || predecessor.State != model.SectionStatePass {
			return ErrHardChapterSectionLocked
		}
		return nil
	}
	if branch, ok := config.HardChapterBranchRule(sectionID); ok {
		if branch.ChapterID != rule.ChapterID {
			return ErrHardChapterSectionLocked
		}
		predecessor := chapter.Sections[branch.PrerequisiteSectionID]
		if predecessor == nil || predecessor.State != model.SectionStatePass {
			return ErrHardChapterSectionLocked
		}
		return nil
	}
	// A real Unlock and a stale Lock are both allowed only when the exact
	// sectionRoad predecessor set has passed. This prevents an old dirty Unlock
	// from bypassing the configured entry chain.
	for _, roadRule := range config.HardChapterSectionRoads(rule.ChapterID) {
		if roadRule.SectionID != sectionID {
			continue
		}
		for _, roadID := range roadRule.Roads {
			predecessor := chapter.Sections[roadID]
			if predecessor == nil || predecessor.State != model.SectionStatePass {
				return ErrHardChapterSectionLocked
			}
		}
		return nil
	}
	return ErrHardChapterSectionLocked
}

// HardChapterSectionEntryError is the public entry gate used by 2002 before
// allocating a battle session. Non-verified sections always pass through.
func (s *Store) HardChapterSectionEntryError(uid, sectionID int32) error {
	if _, ok := hardChapterSectionRuleLocked(sectionID); !ok {
		return nil
	}
	pve := s.GetPlayerPveState(uid)
	s.mu.RLock()
	defer s.mu.RUnlock()
	return hardChapterSectionEntryErrorLocked(pve, sectionID)
}

// HardChapterProgressOpenedBy returns hard chapters whose verified entry gate
// is completed by this settlement and which now contain a real Unlock/Pass.
func HardChapterProgressOpenedBy(pve *model.PlayerPveState, settledSectionID int32) []int32 {
	if pve == nil || settledSectionID == 0 {
		return nil
	}
	out := make([]int32, 0, 1)
	for _, chapterID := range config.HardChapterUnlockRuleIDs() {
		rule, ok := config.HardChapterUnlockRule(chapterID)
		if !ok || !hardChapterRequirementsMetLocked(pve, rule) {
			continue
		}
		if settledSectionID != config.HardModeFunctionOpenSectionID &&
			settledSectionID != rule.NormalPrerequisiteID &&
			(rule.AltNormalPrerequisiteID == 0 || settledSectionID != rule.AltNormalPrerequisiteID) &&
			settledSectionID != rule.PreviousHardFinalSection {
			continue
		}
		if hardChapterHasPlayableSection(pve.Chapters[chapterID]) {
			out = append(out, chapterID)
		}
	}
	return out
}
