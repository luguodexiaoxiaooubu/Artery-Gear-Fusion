package config

import "sort"

// sortedStaticCaches holds pre-sorted read-only snapshots and hot-path indexes
// of static config tables built once during LoadAllConfigs and atomically
// published via swapConfigFieldsLocked. All public getters return shallow
// copies of these slices for mutation safety, and fall back to on-demand
// sorting when sortedStaticCachesReady is false (e.g. synthetic unit tests that
// populate maps directly without calling LoadAllConfigs).
type sortedStaticCaches struct {
	sortedStaticCachesReady bool

	storesSorted                       []*StoreConfig
	storeLimitsSorted                  []*StoreLimitConfig
	taskIDsSorted                      []int32
	taskIDsByFunType                   map[int32][]int32
	taskChainHeadsAll                  []int32
	taskChainHeadsByType               map[int32][]int32
	agRankAllSorted                    []*AgRankConfig
	handbookEntryIDsSorted             []int32
	eventPassesSorted                  []*EventPassConfig
	eventPassGroupIDsSorted            []int32
	eventPassLevelsByPass              map[int32][]*EventPassLevelConfig
	experienceConfigIDsSorted          []int32
	darkAreaIDsSorted                  []int32
	prestigeItemIDsSorted              []int32
	monthCardsSorted                   []*MonthCardDataEntry
	paymentsSorted                     []*PaymentDataEntry
	dailypacksSorted                   []*DailypackConfig
	openTimedActivityIDsSorted         []int32
	promotionsByTemplate               map[int32][]*PromotionConfig
	mazeGroupsSorted                   []*MazeGroupConfig
	mazesSorted                        []*MazeConfig
	buffStateIDsSorted                 []int32
	buffStateIDsByItemShow             map[int32][]int32
	buffStateIDsByInfluence            map[int32][]int32
	passiveBuffStateIDsSorted          []int32
	skillOverviewIDsSorted             []int32
	skillIDsByExactName                map[string][]int32
	eventIDsSorted                     []int32
	allActivitySubIDsByEvent           map[int32][]int32
	unchainedSectionGroupIDsSorted     []int32
	activityBossGroupIDsSorted         []int32
	activitySpireGroupIDsSorted        []int32
	ticketBossGroupIDsSorted           []int32
	activityPvpTaskIDsSorted           []int32
	activityPvpTaskIDsByGroup          map[int32][]int32
	activityPvpGroupsSorted            []int32
	alchemyExploreIDsSorted            []int32
	charHireGroupIDsSorted             []int32
	arenaMadeRobotIDsSorted            []int32
	rogueNodeIDsSorted                 []int32
	rogueSupportAGsSorted              []*RogueSupportAGConfig
	rogueSkillGroupsSorted             []*RogueSkillGroupConfig
	rogueUniqueIncreasesSorted         []*RogueUniqueIncreaseConfig
	rogueCodexRewardsSorted            []*RogueCodexRewardConfig
	exclusiveWeaponIDsSorted           []int32
	nineTaskLibraryIDsSorted           []int32
	nineTaskIDsByGroup                 map[int32][]int32
	nineTaskGroupIDsByLibrary          map[int32][]int32
	weeklyBossRecommendIDsSorted       []int32
	counterfeitGroupsSorted            []*CounterfeitGroupConfig
	supportsByType                     map[int32][]*SupportAgConfig
	equipExtraPropIDsSorted            []int32
	subAttrCandidatesByIntensify       map[int32][]int32
	strictSubAttrCandidatesByIntensify map[int32][]int32
	equipIDsSorted                     []int32
	chapterIDsSorted                   []int32
	eventQuestGroupIDsSorted           []int32
	cardpoolIDsSorted                  []int32
	rareArmorGirlIDsByRare             map[int32][]int32
	homeRoomsSorted                    []*HomeRoomConfig
	homeEventsSorted                   []*HomeEventConfig
	expeditionAreasSorted              []*ExpeditionAreaConfig
	expeditionSlotsSorted              []*ExpeditionSlotConfig
	handbookUnlockGroupsSorted         []*HandbookUnlockGroupConfig
	materialGroupsSorted               []*MaterialGroupConfig
	catballAGsSorted                   []*CatballAGConfig
	signinConfigIDsSorted              []int32
	battlePassNewGroupIDsSorted        []int32
}

func cloneSlice[T any](src []T) []T {
	out := make([]T, len(src))
	copy(out, src)
	return out
}

func cloneSliceOrNil[T any](src []T) []T {
	if len(src) == 0 {
		return nil
	}
	out := make([]T, len(src))
	copy(out, src)
	return out
}

func buildSortedNonNilValues[T any](mp map[int32]*T, getID func(*T) int32) []*T {
	out := make([]*T, 0, len(mp))
	for _, v := range mp {
		if v != nil {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return getID(out[i]) < getID(out[j]) })
	return out
}

func buildSortedNonNilKeys[T any](mp map[int32]*T) []int32 {
	out := make([]int32, 0, len(mp))
	for id, v := range mp {
		if v != nil {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func buildSortedPassiveBuffStateIDs(skills map[int32]*SkillOverviewConfig) []int32 {
	seen := make(map[int32]struct{}, 256)
	for _, ov := range skills {
		if ov == nil {
			continue
		}
		for _, ids := range ov.Passives {
			for _, id := range ids {
				if id > 0 {
					seen[id] = struct{}{}
				}
			}
		}
	}
	out := make([]int32, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func buildSortedHandbookUnlockGroups(mp map[int32]*HandbookUnlockGroupConfig) []*HandbookUnlockGroupConfig {
	out := make([]*HandbookUnlockGroupConfig, 0, len(mp))
	for _, g := range mp {
		if g != nil && g.HasContent() {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func buildSortedPrestigeItemIDs(mp map[int32][]*PrestigeConfig) []int32 {
	out := make([]int32, 0, len(mp))
	for id, rows := range mp {
		if len(rows) > 0 {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func buildBuffStateIndexes(states map[int32]*BuffStateConfig) (byItemShow, byInfluence map[int32][]int32) {
	byItemShow = make(map[int32][]int32, 512)
	byInfluence = make(map[int32][]int32, 128)
	for id, st := range states {
		if st == nil {
			continue
		}
		if st.ItemShow != 0 {
			byItemShow[st.ItemShow] = append(byItemShow[st.ItemShow], id)
		}
		if st.Influence != 0 {
			byInfluence[st.Influence] = append(byInfluence[st.Influence], id)
		}
	}
	for _, ids := range byItemShow {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	for _, ids := range byInfluence {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	return byItemShow, byInfluence
}

func buildSkillIDsByExactName(skills map[int32]*SkillOverviewConfig) map[string][]int32 {
	out := make(map[string][]int32, len(skills)/2+1)
	for id, ov := range skills {
		if ov == nil {
			continue
		}
		norm := NormalizeSkillName(ov.SkillName)
		if norm == "" {
			continue
		}
		out[norm] = append(out[norm], id)
	}
	for _, ids := range out {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	return out
}

func buildTaskIndexes(tasks map[int32]*TaskConfig) (byFunType map[int32][]int32, headsAll []int32, headsByType map[int32][]int32) {
	byFunType = make(map[int32][]int32, 64)
	referenced := make(map[int32]struct{}, len(tasks))
	for id, t := range tasks {
		if t == nil {
			continue
		}
		byFunType[t.FunType] = append(byFunType[t.FunType], id)
		if t.NextTask > 0 {
			referenced[t.NextTask] = struct{}{}
		}
	}
	for _, ids := range byFunType {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	headsByType = make(map[int32][]int32, 16)
	for id, t := range tasks {
		if t == nil {
			continue
		}
		if _, isRef := referenced[id]; isRef {
			continue
		}
		headsAll = append(headsAll, id)
		headsByType[t.Type] = append(headsByType[t.Type], id)
	}
	sort.Slice(headsAll, func(i, j int) bool { return headsAll[i] < headsAll[j] })
	for _, ids := range headsByType {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	return byFunType, headsAll, headsByType
}

func buildSupportsByType(supportAGs map[int32]*SupportAgConfig) map[int32][]*SupportAgConfig {
	out := make(map[int32][]*SupportAgConfig, 4)
	for _, cfg := range supportAGs {
		if cfg == nil {
			continue
		}
		out[cfg.SupportType] = append(out[cfg.SupportType], cfg)
	}
	for _, list := range out {
		if len(list) > 1 {
			sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
		}
	}
	return out
}

func (m *ConfigManager) buildRareArmorGirlIndexLocked() map[int32][]int32 {
	limited := m.nonNormalLimitedArmorGirlSetLocked()
	byRare := make(map[int32][]int32, 6)
	for id, ag := range m.armorGirls {
		if isPublicGachaArmorGirl(ag) && !limited[id] {
			byRare[ag.Rare] = append(byRare[ag.Rare], id)
		}
	}
	for _, ids := range byRare {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	return byRare
}

func buildActivityPvpTaskIndexes(tasks map[int32]*ActivityPvpTaskConfig) (byGroup map[int32][]int32, groups []int32) {
	type row struct {
		id   int32
		sort int32
	}
	tmp := make(map[int32][]row, 16)
	for id, c := range tasks {
		if c == nil {
			continue
		}
		tmp[c.GroupID] = append(tmp[c.GroupID], row{id: id, sort: c.TaskSort})
	}
	byGroup = make(map[int32][]int32, len(tmp))
	groups = make([]int32, 0, len(tmp))
	for gid, rows := range tmp {
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].sort != rows[j].sort {
				return rows[i].sort < rows[j].sort
			}
			return rows[i].id < rows[j].id
		})
		ids := make([]int32, len(rows))
		for i, r := range rows {
			ids[i] = r.id
		}
		byGroup[gid] = ids
		if gid > 0 {
			groups = append(groups, gid)
		}
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i] < groups[j] })
	return byGroup, groups
}

func buildNineTaskIndexes(tasks map[int32]*NinetaskConfig, groups map[int32]*NinetaskGroupConfig) (tasksByGroup, groupsByLibrary map[int32][]int32) {
	tasksByGroup = make(map[int32][]int32, len(groups)+1)
	for id, n := range tasks {
		if n != nil {
			tasksByGroup[n.Type] = append(tasksByGroup[n.Type], id)
		}
	}
	for _, ids := range tasksByGroup {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	groupsByLibrary = make(map[int32][]int32, 8)
	for id, g := range groups {
		if g != nil {
			groupsByLibrary[g.LibraryID] = append(groupsByLibrary[g.LibraryID], id)
		}
	}
	for _, ids := range groupsByLibrary {
		if len(ids) > 1 {
			sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		}
	}
	return tasksByGroup, groupsByLibrary
}

func buildEventPassLevelsByPass(levels map[int32]*EventPassLevelConfig) map[int32][]*EventPassLevelConfig {
	out := make(map[int32][]*EventPassLevelConfig, 8)
	for _, row := range levels {
		if row == nil {
			continue
		}
		out[row.BelongPass] = append(out[row.BelongPass], row)
	}
	for _, rows := range out {
		if len(rows) > 1 {
			sort.Slice(rows, func(i, j int) bool {
				if rows[i].LevelNum != rows[j].LevelNum {
					return rows[i].LevelNum < rows[j].LevelNum
				}
				return rows[i].ID < rows[j].ID
			})
		}
	}
	return out
}

func buildPromotionIndexes(promos map[int32]*PromotionConfig) (openTimed []int32, byTemplate map[int32][]*PromotionConfig) {
	seen := make(map[int32]bool, 64)
	byTemplate = make(map[int32][]*PromotionConfig, 16)
	for _, row := range promos {
		if row == nil {
			continue
		}
		byTemplate[row.Template] = append(byTemplate[row.Template], row)
		if row.Open == 1 && row.Template == 1 && row.activityID > 0 && !seen[row.activityID] {
			seen[row.activityID] = true
			openTimed = append(openTimed, row.activityID)
		}
	}
	sort.Slice(openTimed, func(i, j int) bool { return openTimed[i] < openTimed[j] })
	for _, rows := range byTemplate {
		if len(rows) > 1 {
			sort.Slice(rows, func(i, j int) bool {
				if rows[i].StartTime != rows[j].StartTime {
					return rows[i].StartTime > rows[j].StartTime
				}
				return rows[i].ID > rows[j].ID
			})
		}
	}
	return openTimed, byTemplate
}

func buildAllActivitySubIDsByEvent(events map[int32]*ActivityEventConfig, subs map[int32]*ActivitySubConfig) map[int32][]int32 {
	out := make(map[int32][]int32, len(events))
	for evID, ev := range events {
		if ev == nil || len(ev.SubEvent) == 0 {
			continue
		}
		var list []int32
		for _, sid := range ev.SubEvent {
			if sub, ok := subs[sid]; ok && sub != nil {
				list = append(list, sid)
			}
		}
		if len(list) > 0 {
			out[evID] = list
		}
	}
	return out
}

func buildRogueOrderedValues[T any](ids []int32, mp map[int32]*T) []*T {
	out := make([]*T, 0, len(ids))
	for _, id := range ids {
		if c := mp[id]; c != nil {
			out = append(out, c)
		}
	}
	return out
}

// buildSortedStaticCachesLocked populates all pre-sorted static slices and
// hot-path indexes on a staged ConfigManager before atomic swap into the live manager.
func (m *ConfigManager) buildSortedStaticCachesLocked() {
	m.storesSorted = buildSortedNonNilValues(m.stores, func(v *StoreConfig) int32 { return v.ID })
	m.storeLimitsSorted = buildSortedNonNilValues(m.storeLimits, func(v *StoreLimitConfig) int32 { return v.ID })
	m.taskIDsSorted = sortedMapKeys(m.tasks)
	m.taskIDsByFunType, m.taskChainHeadsAll, m.taskChainHeadsByType = buildTaskIndexes(m.tasks)
	if len(m.agRanks) > 0 {
		m.agRankAllSorted = buildSortedNonNilValues(m.agRanks, func(v *AgRankConfig) int32 { return v.ID })
	} else {
		m.agRankAllSorted = nil
	}
	m.handbookEntryIDsSorted = sortedMapKeys(m.handbookEntries)
	m.eventPassesSorted = buildSortedNonNilValues(m.eventPasses, func(v *EventPassConfig) int32 { return v.ID })
	m.eventPassGroupIDsSorted = buildSortedNonNilKeys(m.eventPassGroups)
	m.eventPassLevelsByPass = buildEventPassLevelsByPass(m.eventPassLevels)
	m.experienceConfigIDsSorted = buildSortedNonNilKeys(m.experienceConfigs)
	m.darkAreaIDsSorted = buildSortedNonNilKeys(m.darkAreas)
	m.prestigeItemIDsSorted = buildSortedPrestigeItemIDs(m.prestigeByItemID)
	m.monthCardsSorted = buildSortedNonNilValues(m.monthCards, func(v *MonthCardDataEntry) int32 { return v.ID })
	m.paymentsSorted = buildSortedNonNilValues(m.payments, func(v *PaymentDataEntry) int32 { return v.ID })
	m.dailypacksSorted = buildSortedNonNilValues(m.dailypacks, func(v *DailypackConfig) int32 { return v.ID })
	m.openTimedActivityIDsSorted, m.promotionsByTemplate = buildPromotionIndexes(m.promotionConfigs)
	m.mazeGroupsSorted = buildSortedNonNilValues(m.mazeGroups, func(v *MazeGroupConfig) int32 { return v.ID })
	m.mazesSorted = buildSortedNonNilValues(m.mazes, func(v *MazeConfig) int32 { return v.ID })
	m.buffStateIDsSorted = sortedMapKeys(m.buffStates)
	m.buffStateIDsByItemShow, m.buffStateIDsByInfluence = buildBuffStateIndexes(m.buffStates)
	m.passiveBuffStateIDsSorted = buildSortedPassiveBuffStateIDs(m.skills)
	m.skillOverviewIDsSorted = sortedMapKeys(m.skills)
	m.skillIDsByExactName = buildSkillIDsByExactName(m.skills)
	m.eventIDsSorted = sortedMapKeys(m.activityEvents)
	m.allActivitySubIDsByEvent = buildAllActivitySubIDsByEvent(m.activityEvents, m.activitySubs)
	m.unchainedSectionGroupIDsSorted = sortedMapKeys(m.unchainedSectionGroups)
	m.activityBossGroupIDsSorted = sortedMapKeys(m.activityBossGroups)
	m.activitySpireGroupIDsSorted = sortedMapKeys(m.activitySpireGroups)
	m.ticketBossGroupIDsSorted = sortedMapKeys(m.ticketBossGroups)
	m.activityPvpTaskIDsSorted = sortedMapKeys(m.activityPvpTasks)
	m.activityPvpTaskIDsByGroup, m.activityPvpGroupsSorted = buildActivityPvpTaskIndexes(m.activityPvpTasks)
	m.alchemyExploreIDsSorted = sortedMapKeys(m.alchemyExplores)
	m.charHireGroupIDsSorted = sortedMapKeys(m.charHireGroups)
	m.arenaMadeRobotIDsSorted = sortedMapKeys(m.arenaMadeRobots)
	m.rogueNodeIDsSorted = sortedMapKeys(m.rogueNodes)
	m.rogueSupportAGsSorted = buildRogueOrderedValues(m.rogueSupportAGIDs, m.rogueSupportAGs)
	m.rogueSkillGroupsSorted = buildRogueOrderedValues(m.rogueSkillGroupIDs, m.rogueSkillGroups)
	m.rogueUniqueIncreasesSorted = buildRogueOrderedValues(m.rogueUniqueIncreaseIDs, m.rogueUniqueIncreases)
	m.rogueCodexRewardsSorted = buildRogueOrderedValues(m.rogueCodexRewardIDs, m.rogueCodexRewards)
	m.exclusiveWeaponIDsSorted = buildSortedNonNilKeys(m.exclusiveWeapons)
	m.nineTaskLibraryIDsSorted = sortedMapKeys(m.ninetaskLibrarys)
	m.nineTaskIDsByGroup, m.nineTaskGroupIDsByLibrary = buildNineTaskIndexes(m.ninetasks, m.ninetaskGroups)
	m.weeklyBossRecommendIDsSorted = sortedMapKeys(m.weeklyBossRecommends)
	m.counterfeitGroupsSorted = buildSortedNonNilValues(m.counterfeitGroups, func(v *CounterfeitGroupConfig) int32 { return v.ID })
	m.supportsByType = buildSupportsByType(m.supportAGs)
	m.equipExtraPropIDsSorted = sortedMapKeys(m.equipExtraProps)
	canonMax := m.canonicalSubAttrMaxMapLocked()
	m.subAttrCandidatesByIntensify = make(map[int32][]int32, 5)
	m.strictSubAttrCandidatesByIntensify = make(map[int32][]int32, 5)
	for intensify := int32(1); intensify <= 5; intensify++ {
		ids := make([]int32, 0, len(m.equipExtraProps))
		strictIDs := make([]int32, 0, len(m.equipExtraProps))
		for id, cfg := range m.equipExtraProps {
			if _, _, ok := m.subAttrRangeLocked(cfg, intensify); ok {
				ids = append(ids, id)
				if m.isStrictLegalSubAttrRowLocked(cfg, canonMax) {
					strictIDs = append(strictIDs, id)
				}
			}
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		sort.Slice(strictIDs, func(i, j int) bool { return strictIDs[i] < strictIDs[j] })
		m.subAttrCandidatesByIntensify[intensify] = ids
		m.strictSubAttrCandidatesByIntensify[intensify] = strictIDs
	}
	m.equipIDsSorted = sortedMapKeys(m.equips)
	m.chapterIDsSorted = buildSortedNonNilKeys(m.chapters)
	m.eventQuestGroupIDsSorted = buildSortedNonNilKeys(m.eventQuestGroups)
	m.cardpoolIDsSorted = sortedMapKeys(m.cardpools)
	m.rareArmorGirlIDsByRare = m.buildRareArmorGirlIndexLocked()
	m.homeRoomsSorted = buildSortedNonNilValues(m.homeRooms, func(v *HomeRoomConfig) int32 { return v.ID })
	m.homeEventsSorted = buildSortedNonNilValues(m.homeEvents, func(v *HomeEventConfig) int32 { return v.ID })
	m.expeditionAreasSorted = buildSortedNonNilValues(m.expeditionAreas, func(v *ExpeditionAreaConfig) int32 { return v.ID })
	m.expeditionSlotsSorted = buildSortedNonNilValues(m.expeditionSlots, func(v *ExpeditionSlotConfig) int32 { return v.ID })
	m.handbookUnlockGroupsSorted = buildSortedHandbookUnlockGroups(m.handbookUnlockGroups)
	m.materialGroupsSorted = buildSortedNonNilValues(m.materiaGroups, func(v *MaterialGroupConfig) int32 { return v.ID })
	m.catballAGsSorted = buildSortedNonNilValues(m.catballAGs, func(v *CatballAGConfig) int32 { return v.ID })
	m.signinConfigIDsSorted = sortedMapKeys(m.signinConfigs)
	m.battlePassNewGroupIDsSorted = sortedMapKeys(m.battlePassNewGroups)
	m.sortedStaticCachesReady = true
}
