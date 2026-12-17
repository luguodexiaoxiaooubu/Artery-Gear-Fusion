package config

import (
	"sync/atomic"
)

// LoadStats captures runtime telemetry from the most recent successful
// LoadAllConfigs execution for GM runtime monitoring and diagnostics.
type LoadStats struct {
	LoadedAtUnix     int64  `json:"loaded_at_unix"`
	ConfigDir        string `json:"config_dir"`
	DurationMs       int64  `json:"duration_ms"`
	TableCount       int    `json:"table_count"`
	RowCount         int    `json:"row_count"`
	StreamingJSON    bool   `json:"streaming_json"`
	CacheEnabled     bool   `json:"cache_enabled"`
	CacheHit         bool   `json:"cache_hit"`
	CacheSaved       bool   `json:"cache_saved"`
	CacheFingerprint string `json:"cache_fingerprint,omitempty"`
	InternedUnique   int    `json:"interned_unique"`
	InternedHits     int64  `json:"interned_hits"`
	HeapAllocBytes   uint64 `json:"heap_alloc_bytes"`
	HeapObjects      uint64 `json:"heap_objects"`
	HeapDeltaBytes   int64  `json:"heap_delta_bytes"`
	TotalLoadCount   uint64 `json:"total_load_count"`
}

var (
	latestLoadStats  atomic.Pointer[LoadStats]
	totalConfigLoads atomic.Uint64
)

// GetLoadStats returns a read-only copy of the latest successful LoadAllConfigs
// telemetry snapshot (zero-valued if LoadAllConfigs has not succeeded yet).
func GetLoadStats() LoadStats {
	p := latestLoadStats.Load()
	if p == nil {
		return LoadStats{}
	}
	return *p
}

// GetLoadStats returns the LoadStats snapshot recorded on this ConfigManager.
func (m *ConfigManager) GetLoadStats() LoadStats {
	if m == nil {
		return LoadStats{}
	}
	m.mu.RLock()
	st := m.loadStats
	m.mu.RUnlock()
	return st
}

func recordGlobalLoadStats(st LoadStats) LoadStats {
	st.TotalLoadCount = totalConfigLoads.Add(1)
	cp := st
	latestLoadStats.Store(&cp)
	return cp
}

// countLoadedTablesAndRowsLocked counts non-empty primary config tables and total
// loaded rows on a staged ConfigManager for LoadStats reporting.
func (m *ConfigManager) countLoadedTablesAndRowsLocked() (tables, rows int) {
	add := func(n int) {
		if n > 0 {
			tables++
			rows += n
		}
	}
	add(len(m.armorGirls))
	add(len(m.exclusiveWeapons))
	add(len(m.exclusiveWeaponLevels))
	add(len(m.customMadeAG))
	add(len(m.customMadeBattle))
	add(len(m.enemies))
	add(len(m.enemyWaves))
	add(len(m.battles))
	add(len(m.equips))
	add(len(m.equipMakes))
	add(len(m.equipRemouldCosts))
	add(len(m.equipRemouldLockCosts))
	add(len(m.equipRemouldMinValues))
	add(len(m.equipRemouldEnergies))
	add(len(m.equipSuits))
	add(len(m.counterfeitCopies))
	add(len(m.counterfeitGroups))
	add(len(m.materiaCopies))
	add(len(m.materiaGroups))
	add(len(m.sections))
	add(len(m.sectionStars))
	add(len(m.rewardPools))
	add(len(m.combatSections))
	add(len(m.itemShow))
	add(len(m.itemList))
	add(len(m.goods))
	add(len(m.stores))
	add(len(m.tasks))
	add(len(m.mails))
	add(len(m.handbookEntries))
	add(len(m.handbookUnlockGroups))
	add(len(m.supportHandbookGroups))
	add(len(m.agStars))
	add(len(m.agRanks))
	add(len(m.supportAGs))
	add(len(m.supportFirepowers))
	add(len(m.supportFloats))
	add(len(m.supportAssists))
	add(len(m.showAGIDs))
	add(len(m.cardpools))
	add(len(m.alchemyExplores))
	add(len(m.rewardTreeNodes))
	add(len(m.chapterChests))
	add(len(m.buffStates))
	add(len(m.buffEffects))
	add(len(m.buffSevers))
	add(len(m.chapters))
	add(len(m.eventQuestGroups))
	add(len(m.eventQuests))
	add(len(m.equipExtraProps))
	for _, lvMap := range m.equipLevels {
		rows += len(lvMap)
	}
	if len(m.equipLevels) > 0 {
		tables++
	}
	add(len(m.intensifyStones))
	add(len(m.systemConfigs))
	add(len(m.showEnemyIDs))
	add(len(m.equipShowAttrs))
	add(len(m.equipMainAttrPool))
	add(len(m.mapData))
	add(len(m.mapEvents))
	add(len(m.skills))
	add(len(m.skillSums))
	add(len(m.skillBranches))
	add(len(m.skillShows))
	add(len(m.catFactoryLevels))
	add(len(m.resourceShipLevels))
	add(len(m.generators))
	add(len(m.homeShipLevels))
	add(len(m.homeRooms))
	add(len(m.homeRoomPoints))
	add(len(m.homeComfortables))
	add(len(m.furnitureSuits))
	add(len(m.homeEvents))
	add(len(m.expeditionAreas))
	add(len(m.expeditionMissions))
	add(len(m.expeditionLevels))
	add(len(m.expeditionSlots))
	add(len(m.activityEvents))
	add(len(m.activitySubs))
	add(len(m.activityChapters))
	add(len(m.eventTasks))
	add(len(m.eventTaskGroups))
	add(len(m.signinConfigs))
	add(len(m.signinRewards))
	add(len(m.disassembleCfg))
	add(len(m.eventStores))
	add(len(m.eventGoods))
	add(len(m.ticketBosses))
	add(len(m.timeEventSections))
	add(len(m.unchainedSections))
	add(len(m.unchainedSectionGroups))
	add(len(m.activityBosses))
	add(len(m.activityBossGroups))
	add(len(m.activitySpires))
	add(len(m.activitySpireGroups))
	add(len(m.ticketBossGroups))
	add(len(m.activityFashions))
	add(len(m.activityFashionChapters))
	add(len(m.ninetasks))
	add(len(m.ninetaskGroups))
	add(len(m.ninetaskLibrarys))
	add(len(m.activityPvpTasks))
	add(len(m.charHireGroups))
	add(len(m.charHireTasks))
	add(len(m.guildBuilds))
	add(len(m.guildLevels))
	add(len(m.playerLevels))
	add(len(m.experienceConfigs))
	add(len(m.experienceTasks))
	add(len(m.darkAreas))
	add(len(m.darkAreaGroups))
	add(len(m.prestiges))
	add(len(m.prestigeBuffs))
	add(len(m.eventPassGroups))
	add(len(m.eventPasses))
	add(len(m.eventPassLevels))
	add(len(m.weeklyBossLevels))
	add(len(m.weeklyBossGroups))
	add(len(m.weeklyBossRecommends))
	add(len(m.spires))
	add(len(m.spireGroups))
	add(len(m.spireLimits))
	add(len(m.catballProblems))
	add(len(m.catballGroups))
	add(len(m.catballStrengths))
	add(len(m.catballEquips))
	add(len(m.catballAGs))
	add(len(m.promotionConfigs))
	add(len(m.dailypacks))
	add(len(m.arenaSeasons))
	add(len(m.arenaRanks))
	add(len(m.arenaRobots))
	add(len(m.arenaMadeRobots))
	add(len(m.wbBossSeasons))
	add(len(m.wbBosses))
	add(len(m.wbBossLevels))
	add(len(m.wbRankRewards))
	add(len(m.wbSeasonRewards))
	add(len(m.wbTeamOpen))
	add(len(m.rogueChapters))
	add(len(m.rogueSections))
	add(len(m.rogueNodes))
	add(len(m.roguePoints))
	add(len(m.rogueConfigEntries))
	add(len(m.rogueEventGroups))
	add(len(m.rogueEvents))
	add(len(m.rogueSupportAGs))
	add(len(m.rogueSkillGroups))
	add(len(m.rogueUniqueIncreases))
	add(len(m.rogueCodexRewards))
	add(len(m.rtaSeasons))
	add(len(m.battlePassNewGroups))
	add(len(m.battlePassNewPasses))
	add(len(m.battlePassNewLevels))
	add(len(m.battlePassNewTasks))
	add(len(m.stepGachaMiles))
	add(len(m.randomPoolGroups))
	add(len(m.randomPoolItems))
	add(len(m.mazeGroups))
	add(len(m.mazes))
	add(len(m.monthCards))
	add(len(m.payments))
	add(len(m.extraPropUpCosts))
	add(len(m.equipResearchLvs))
	add(len(m.storeLimits))
	add(len(m.specialGoods))
	add(len(m.itemCosts))
	return tables, rows
}
