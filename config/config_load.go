package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"time"
)

func newStagedConfigManager() *ConfigManager {
	return &ConfigManager{
		configData: configData{
			armorGirls:              make(map[int32]*ArmorGirlConfig),
			exclusiveWeapons:        make(map[int32]*ExclusiveWeaponConfig),
			exclusiveWeaponLevels:   make(map[int32]*ExclusiveWeaponLevelRow),
			customMadeAG:            make(map[int32]*CustomMadeAGConfig),
			customMadeBattle:        make(map[int32]*CustomMadeBattleConfig),
			enemies:                 make(map[int32]*EnemyConfig),
			enemyWaves:              make(map[int32]*EnemyWaveConfig),
			battles:                 make(map[int32]*BattleConfig),
			combatDices:             make(map[int32]*CombatDiceConfig),
			equips:                  make(map[int32]*EquipConfig),
			equipMakes:              make(map[int32]*EquipMakeConfig),
			equipRemouldCosts:       make(map[int32]*EquipRemouldCostConfig),
			equipRemouldLockCosts:   make(map[int32]*EquipRemouldLockCostConfig),
			equipRemouldMinValues:   make(map[int32]*EquipRemouldMinValueConfig),
			equipRemouldEnergies:    make(map[int32]*EquipRemouldEnergyConfig),
			equipSuits:              make(map[int32]*EquipSuitConfig),
			catFactoryLevels:        make(map[int32]*CatFactoryLevelConfig),
			resourceShipLevels:      make(map[int32]*ResourceShipLevelConfig),
			generators:              make(map[int32]*GeneratorConfig),
			homeShipLevels:          make(map[int32]*HomeShipLevelConfig),
			homeRooms:               make(map[int32]*HomeRoomConfig),
			homeRoomPoints:          make(map[int32]*HomeRoomPointConfig),
			homeComfortables:        make(map[int32]*HomeComfortableConfig),
			furnitureSuits:          make(map[int32]*FurnitureSuitConfig),
			homeEvents:              make(map[int32]*HomeEventConfig),
			expeditionAreas:         make(map[int32]*ExpeditionAreaConfig),
			expeditionMissions:      make(map[int32]*ExpeditionMissionConfig),
			expeditionLevels:        make(map[int32]*ExpeditionLevelConfig),
			expeditionSlots:         make(map[int32]*ExpeditionSlotConfig),
			equipExtraProps:         make(map[int32]*EquipExtraPropConfig),
			equipLevels:             make(map[int32]map[int32]*EquipLevelConfig),
			intensifyStones:         make(map[int32]*IntensifyStoneConfig),
			systemConfigs:           make(map[int32]*SystemConfig),
			mapData:                 make(map[int32]*MapDataConfig),
			mapEvents:               make(map[int32]*MapEventConfig),
			sections:                make(map[int32]*SectionConfig),
			chapters:                make(map[int32]*ChapterConfig),
			chapterSections:         make(map[int32][]int32),
			eventQuestGroups:        make(map[int32]*EventQuestGroupConfig),
			eventQuests:             make(map[int32]*EventQuestConfig),
			eventQuestSections:      make(map[int32][]int32),
			skills:                  make(map[int32]*SkillOverviewConfig),
			skillSums:               make(map[int32]*SkillSumConfig),
			skillBranches:           make(map[int32]*SkillBranchConfig),
			activityEvents:          make(map[int32]*ActivityEventConfig),
			activitySubs:            make(map[int32]*ActivitySubConfig),
			activityChapters:        make(map[int32]*ActivityChapterConfig),
			eventTasks:              make(map[int32]*EventTaskConfig),
			eventTaskGroups:         make(map[int32]*EventTaskGroupConfig),
			signinConfigs:           make(map[int32]*SigninConfig),
			signinRewards:           make(map[int32]*SigninRewardConfig),
			disassembleCfg:          make(map[int32]*DisassembleConfig),
			signinRewardIDsBySign:   make(map[int32][]int32),
			disassembleByKey:        make(map[DisassembleKey]*DisassembleConfig),
			experienceConfigs:       make(map[int32]*ExperienceConfig),
			experienceTasks:         make(map[int32]*ExperienceTaskConfig),
			darkAreas:               make(map[int32]*DarkAreaConfig),
			darkAreaGroups:          make(map[int32]*DarkAreaGroupConfig),
			prestiges:               make(map[int32]*PrestigeConfig),
			prestigeBuffs:           make(map[int32]*PrestigeBuffConfig),
			eventPassGroups:         make(map[int32]*EventPassGroupConfig),
			eventPasses:             make(map[int32]*EventPassConfig),
			eventPassLevels:         make(map[int32]*EventPassLevelConfig),
			prestigeByItemID:        make(map[int32][]*PrestigeConfig),
			eventPassIDsByGroup:     make(map[int32][]int32),
			stepGachaMiles:          make(map[int32]*StepGachaMileConfig),
			stepGachaMilesByGroup:   make(map[int32][]*StepGachaMileConfig),
			randomPoolGroups:        make(map[int32]*EventRandomPoolGroupConfig),
			randomPoolItems:         make(map[int32]*EventRandomPoolConfig),
			randomPoolItemsByPool:   make(map[int32][]*EventRandomPoolConfig),
			agRanksByAG:             make(map[int32][]*AgRankConfig),
			mazeGroups:              make(map[int32]*MazeGroupConfig),
			mazes:                   make(map[int32]*MazeConfig),
			monthCards:              make(map[int32]*MonthCardDataEntry),
			payments:                make(map[int32]*PaymentDataEntry),
			timeEventSections:       make(map[int32]*SectionConfig),
			unchainedSections:       make(map[int32]*UnchainedSectionConfig),
			unchainedSectionGroups:  make(map[int32]*UnchainedSectionGroupConfig),
			activityBosses:          make(map[int32]*ActivityBossConfig),
			activityBossGroups:      make(map[int32]*ActivityBossGroupConfig),
			activitySpires:          make(map[int32]*ActivitySpireConfig),
			activitySpireGroups:     make(map[int32]*ActivitySpireGroupConfig),
			ticketBossGroups:        make(map[int32]*TicketBossGroupConfig),
			activityFashions:        make(map[int32]*ActivityFashionConfig),
			activityFashionChapters: make(map[int32]*ActivityFashionChapterConfig),
			playerLevelByID:         make(map[int32]PlayerLevelRow),
			specialGoods:            make(map[int32]*SpecialGoodsConfig),
		},
	}
}

func swapConfigFieldsLocked(dst, src *ConfigManager) {
	dst.configData = src.configData
}

// LoadAllConfigs loads and deserializes all JSON configs into an isolated staging
// structure using a bounded worker pool, validates cross-table invariants, and
// atomically publishes the validated snapshot under m.mu.Lock().
func (m *ConfigManager) LoadAllConfigs(dir string) error {
	startTime := time.Now()
	var memBefore runtime.MemStats
	runtime.ReadMemStats(&memBefore)

	// Fallback path check (AGF_CONFIG_DIR / AGF_DATA_DIR / exeDir/data/config / CWD fallbacks)
	candidates := configDirCandidates(dir)

	actualDir := ""
	for _, c := range candidates {
		if fi, err := os.Stat(c); err == nil && fi.IsDir() {
			actualDir = c
			break
		}
	}
	if actualDir == "" {
		return fmt.Errorf("config directory not found in candidates: %v", candidates)
	}

	staged := newStagedConfigManager()
	var stagedWeaponUnlocks map[int32]*ExclusiveWeaponLevelUnlockRow
	var stagedFavor *stagedFavorTables
	var stagedSuperCat *stagedSuperCatTables
	var stagedAGHensin map[int32]int32
	var stagedEnemyHensin map[int32]int32

	// Optional binary snapshot cache (disabled unless AGF_CONFIG_CACHE_DIR is explicitly set).
	cacheDir := strings.TrimSpace(os.Getenv(ConfigCacheDirEnvKey))
	cacheEnabled := cacheDir != ""
	var cacheFingerprint string
	cacheHit := false
	cacheSaved := false
	cacheHasGoods := false
	cacheHasItemShow := false
	if cacheEnabled {
		if fp, fpErr := computeConfigDirFingerprint(actualDir); fpErr != nil {
			log.Printf("[CONFIG] binary cache fingerprint failed (%s): %v", actualDir, fpErr)
		} else {
			cacheFingerprint = fp
			if payload, hit, cacheErr := loadConfigBinCache(cacheDir, fp); hit && payload != nil {
				stagedWeaponUnlocks = applyBinCachePayload(staged, payload)
				cacheHit = true
				cacheHasGoods = payload.HasGoods
				cacheHasItemShow = payload.HasItemShow
				log.Printf("[CONFIG] binary snapshot cache HIT (%s, fp=%s)", cacheDir, fp[:16])
			} else if cacheErr != nil {
				log.Printf("[CONFIG] binary snapshot cache invalid, falling back to streaming JSON (%s): %v", cacheDir, cacheErr)
			}
		}
	}

	// Wave A: 无相互依赖的独立配表通过有界并发 worker pool 载入暂存结构 staged。
	// 每个任务只写 staged 上互不重叠的字段，失败则直接中止且零污染现有 m。
	waveA := make([]func() error, 0, 56)

	if !cacheHit {
		waveA = append(waveA,
			// 3. EnemyData（5 分片）
			func() error {
				if err := loadEnemyShards(actualDir, &staged.enemies,
					"EnemyData_Xls", "EnemyData_Xls_1", "EnemyData_Xls_2", "EnemyData_Xls_3", "EnemyData_Xls_4"); err != nil {
					return fmt.Errorf("failed to load EnemyData: %w", err)
				}
				return nil
			},
			// 4. EnemywaveData（2 分片）
			func() error {
				if err := loadShardedJSONMap(actualDir, "EnemywaveData", &staged.enemyWaves, true,
					"EnemywaveData_Xls", "EnemywaveData_Xls_1"); err != nil {
					return fmt.Errorf("failed to load EnemywaveData: %w", err)
				}
				return nil
			},
			// 5. BattleData（2 分片）
			func() error {
				if err := loadShardedJSONMap(actualDir, "BattleData", &staged.battles, true,
					"BattleData_Xls", "BattleData_Xls_1"); err != nil {
					return fmt.Errorf("failed to load BattleData: %w", err)
				}
				return nil
			},
			// 6. SectionData（2 分片）
			func() error {
				if err := loadShardedJSONMap(actualDir, "SectionData", &staged.sections, true,
					"SectionData_Xls", "SectionData_Xls_1"); err != nil {
					return fmt.Errorf("failed to load SectionData: %w", err)
				}
				return nil
			},
			// 6.0.1 RewardpoolData_Xls
			func() error {
				return staged.loadRewardPoolTablesLocked(actualDir)
			},
			// 6.0.1 Buff 三表
			func() error {
				if err := loadJSONMap(filepath.Join(actualDir, "BuffstateData_Xls.json"), &staged.buffStates); err != nil {
					return fmt.Errorf("failed to load BuffstateData: %w", err)
				}
				if len(staged.buffStates) == 0 {
					return fmt.Errorf("BuffstateData is empty: buff kernel has no ground truth")
				}
				return nil
			},
			func() error {
				if err := loadJSONMap(filepath.Join(actualDir, "BuffeffectData_Xls.json"), &staged.buffEffects); err != nil {
					return fmt.Errorf("failed to load BuffeffectData: %w", err)
				}
				if len(staged.buffEffects) == 0 {
					return fmt.Errorf("BuffeffectData is empty: buff kernel has no ground truth")
				}
				return nil
			},
			func() error {
				if err := loadJSONMap(filepath.Join(actualDir, "BuffseverData_Xls.json"), &staged.buffSevers); err != nil {
					return fmt.Errorf("failed to load BuffseverData: %w", err)
				}
				if len(staged.buffSevers) == 0 {
					return fmt.Errorf("BuffseverData is empty: buff kernel has no attribute modifiers")
				}
				return nil
			},
			// 专属武装（原版基础 APK 可能为空表；有完整热更数据时自动加载）
			func() error {
				unlocks, err := staged.loadExclusiveWeaponsStaged(actualDir)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] ExclusiveweaponData 未找到（%v）：跳过专武表（基础 APK 模式）", err)
						return nil
					}
					return fmt.Errorf("failed to load ExclusiveweaponData: %w", err)
				}
				if len(staged.exclusiveWeapons) == 0 || len(staged.exclusiveWeaponLevels) == 0 {
					log.Printf("[CONFIG] ExclusiveweaponData 为空（基础 APK 模式）：专武装配功能将按空表降级")
				}
				stagedWeaponUnlocks = unlocks
				return nil
			},
			// 7. EquiplistData（可选表；存在但损坏时报错）
			func() error {
				if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquiplistData_Xls.json"), &staged.equips); err != nil {
					return fmt.Errorf("failed to load EquiplistData: %w", err)
				}
				return nil
			},
			// 7.5 EquipextrapropData（后期热更表；缺失时基础 APK 模式跳过）
			func() error {
				if err := loadJSONMap(filepath.Join(actualDir, "EquipextrapropData_Xls.json"), &staged.equipExtraProps); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] EquipextrapropData_Xls 未找到（%v）：跳过副属性进阶表（基础 APK 模式）", err)
						return nil
					}
					return fmt.Errorf("failed to load EquipextrapropData: %w", err)
				}
				if err := staged.validateEquipExtraProps(); err != nil {
					return fmt.Errorf("EquipextrapropData invariants violated: %w", err)
				}
				return nil
			},
			// 7.65 可选显示校验源（单次流式同时提取 showEnemyIDs 与 hensinForm）
			func() error {
				hensin, err := staged.loadShowEnemyAllWithHensinLocked(actualDir)
				if err != nil {
					staged.showEnemyIDs = nil
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] ShowenemyData_Xls 未加载（%v）：showid 可显示性校验已禁用（不影响启动）", err)
						return nil
					}
					return fmt.Errorf("failed to load ShowenemyData: %w", err)
				}
				stagedEnemyHensin = hensin
				return nil
			},
			func() error {
				costs := map[int32]*ItemCostConfig{}
				err := loadShardedJSONMap(actualDir, "ItemcostData", &costs, true,
					"ItemcostData_Xls", "ItemcostData_Xls_1", "ItemcostData_Xls_2")
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] ItemcostData_Xls 未找到（%v）：使用空表降级（最小测试目录兼容）", err)
						return nil
					}
					return fmt.Errorf("failed to load ItemcostData: %w", err)
				}
				if len(costs) > 0 {
					staged.itemCosts = costs
				}
				return nil
			},
			func() error {
				if err := loadEquipShowAttrTables(actualDir, staged); err != nil {
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] ItemshowEquipAttr_Xls 未加载（%v）：装备主属性回退到 EquipmakeData 口径", err)
						return nil
					}
					return fmt.Errorf("failed to load ItemshowEquipAttr: %w", err)
				}
				return nil
			},
			// 7.7 MapData / MapeventData（跨表校验在 Wave B）
			func() error {
				if err := loadJSONMap(filepath.Join(actualDir, "MapData_Xls.json"), &staged.mapData); err != nil {
					return fmt.Errorf("failed to load MapData: %w", err)
				}
				return nil
			},
			func() error {
				if err := loadJSONMap(filepath.Join(actualDir, "MapeventData_Xls.json"), &staged.mapEvents); err != nil {
					return fmt.Errorf("failed to load MapeventData: %w", err)
				}
				return nil
			},
			// 8. 技能链
			func() error {
				if err := staged.loadSkillOverviews(actualDir,
					"SkilloverviewData_Xls", "SkilloverviewData_Xls_1", "SkilloverviewData_Xls_2"); err != nil {
					return fmt.Errorf("failed to load SkilloverviewData: %w", err)
				}
				return nil
			},
			func() error {
				if err := staged.loadSkillSums(filepath.Join(actualDir, "SkillsumData_Xls.json")); err != nil {
					return fmt.Errorf("failed to load SkillsumData: %w", err)
				}
				return nil
			},
			func() error {
				if err := staged.loadSkillBranches(filepath.Join(actualDir, "SkillbranchData_Xls.json")); err != nil {
					return fmt.Errorf("failed to load SkillbranchData: %w", err)
				}
				return nil
			},
			func() error {
				if err := staged.loadSkillShows(filepath.Join(actualDir, "SkillshowData_Xls.json")); err != nil {
					return fmt.Errorf("failed to load SkillshowData: %w", err)
				}
				return nil
			},
			// 10b. ShowagData（单次流式扫描同时构建 showAGIDs + showAGSwapAni + hensinForm）
			func() error {
				hensin, err := staged.loadShowAGAllWithHensinLocked(actualDir)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] ShowagData_Xls 未加载（%v）：支援位秀 id 自检与援护格挡换位演出将按 fail-closed 关闭", err)
						return nil
					}
					return err
				}
				stagedAGHensin = hensin
				return nil
			},
			// 24b. EquipresearchlvData（流式直填目标索引，不建临时 byID map）
			func() error {
				lvs := make(map[equipResearchKey]*EquipResearchLvConfig, 4096)
				err := streamJSONValues(filepath.Join(actualDir, "EquipresearchlvData_Xls.json"), func(_ string, cfg *EquipResearchLvConfig) error {
					lvs[equipResearchKey{
						equipType:  cfg.EquipType,
						suitType:   cfg.SuitType,
						propType:   cfg.ExtraPropType,
						researchLv: cfg.ResearchLv,
					}] = cfg
					return nil
				})
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						log.Printf("[CONFIG] EquipresearchlvData_Xls 未找到（%v）：跳过可选深研表", err)
						return nil
					}
					return fmt.Errorf("failed to load EquipresearchlvData: %w", err)
				}
				if len(lvs) > 0 {
					staged.equipResearchLvs = lvs
				}
				return nil
			},
		)
	} else {
		// Binary cache hit: only rebuild derived indexes & invariants on cached tables.
		waveA = append(waveA,
			func() error {
				return staged.rebuildRewardPoolGroupsFromRowsLocked()
			},
			func() error {
				if err := staged.validateEquipExtraProps(); err != nil {
					return fmt.Errorf("EquipextrapropData invariants violated: %w", err)
				}
				return nil
			},
			func() error {
				hensin, err := loadShowAGHensinOnly(actualDir)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return nil
					}
					return err
				}
				stagedAGHensin = hensin
				return nil
			},
			func() error {
				hensin, err := loadShowEnemyHensinOnly(actualDir)
				if err != nil {
					if errors.Is(err, os.ErrNotExist) {
						return nil
					}
					return err
				}
				stagedEnemyHensin = hensin
				return nil
			},
		)
	}

	waveA = append(waveA,
		// 1. ArmorgirlData
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "ArmorgirlData_Xls.json"), &staged.armorGirls); err != nil {
				return fmt.Errorf("failed to load ArmorgirlData: %w", err)
			}
			return nil
		},
		// 2. CustommadeagData
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "CustommadeagData_Xls.json"), &staged.customMadeAG); err != nil {
				return fmt.Errorf("failed to load CustommadeagData: %w", err)
			}
			return nil
		},
		// 2b. CustommadebattleData（t3 战姬试用 trail=7）
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "CustommadebattleData_Xls.json"), &staged.customMadeBattle); err != nil {
				return fmt.Errorf("failed to load CustommadebattleData: %w", err)
			}
			return nil
		},
		// 6.0 SectionstarData_Xls
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "SectionstarData_Xls.json"), &staged.sectionStars); err != nil {
				return fmt.Errorf("failed to load SectionstarData: %w", err)
			}
			if len(staged.sectionStars) == 0 {
				return fmt.Errorf("SectionstarData is empty: 2003 star evaluation has no ground truth")
			}
			return nil
		},
		// 6.0.1b Spire / Catball / CatballAG
		func() error {
			return staged.loadSpireTablesLocked(actualDir)
		},
		func() error {
			return staged.loadCatballTablesLocked(actualDir)
		},
		func() error {
			return staged.loadCatballAGTablesLocked(actualDir)
		},
		// 6.0.2 CombatsectionconfigData_Xls
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "CombatsectionconfigData_Xls.json"), &staged.combatSections); err != nil {
				return fmt.Errorf("failed to load CombatsectionconfigData: %w", err)
			}
			if len(staged.combatSections) == 0 {
				return fmt.Errorf("CombatsectionconfigData is empty: rejectionAvailable gate has no ground truth")
			}
			return nil
		},
		// 6.1 章节与日常副本三表（跨表索引与校验在 Wave B）
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "ChapterData_Xls.json"), &staged.chapters); err != nil {
				return fmt.Errorf("failed to load ChapterData: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "EventquestgroupData_Xls.json"), &staged.eventQuestGroups); err != nil {
				return fmt.Errorf("failed to load EventquestgroupData: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "EventquestData_Xls.json"), &staged.eventQuests); err != nil {
				return fmt.Errorf("failed to load EventquestData: %w", err)
			}
			return nil
		},
		// 7. EquipmakeData / EquipsuitData（可选表；存在但损坏时报错）
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipmakeData_Xls.json"), &staged.equipMakes); err != nil {
				return fmt.Errorf("failed to load EquipmakeData: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipsuitData_Xls.json"), &staged.equipSuits); err != nil {
				return fmt.Errorf("failed to load EquipsuitData: %w", err)
			}
			return nil
		},
		// 7.6 EquiplevelData / IntensifystoneData / Equipremould* / SystemconfigData
		func() error {
			levels := make(map[int32]map[int32]*EquipLevelConfig, 8)
			if err := streamJSONValues(filepath.Join(actualDir, "EquiplevelData_Xls.json"), func(_ string, row *EquipLevelConfig) error {
				if levels[row.Star] == nil {
					levels[row.Star] = make(map[int32]*EquipLevelConfig, 20)
				}
				levels[row.Star][row.Level] = row
				return nil
			}); err != nil {
				return fmt.Errorf("failed to load EquiplevelData: %w", err)
			}
			staged.equipLevels = levels
			if err := staged.validateEquipLevels(); err != nil {
				return fmt.Errorf("EquiplevelData invariants violated: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "IntensifystoneData_Xls.json"), &staged.intensifyStones); err != nil {
				return fmt.Errorf("failed to load IntensifystoneData: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipremouldcostData_Xls.json"), &staged.equipRemouldCosts); err != nil {
				return fmt.Errorf("load EquipremouldcostData_Xls: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipremouldlockcostData_Xls.json"), &staged.equipRemouldLockCosts); err != nil {
				return fmt.Errorf("load EquipremouldlockcostData_Xls: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipremouldminvalueData_Xls.json"), &staged.equipRemouldMinValues); err != nil {
				return fmt.Errorf("load EquipremouldminvalueData_Xls: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipremouldenergyData_Xls.json"), &staged.equipRemouldEnergies); err != nil {
				return fmt.Errorf("load EquipremouldenergyData_Xls: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "SystemconfigData_Xls.json"), &staged.systemConfigs); err != nil {
				return fmt.Errorf("failed to load SystemconfigData: %w", err)
			}
			if err := staged.validateSubAttrUnlockLevels(); err != nil {
				return fmt.Errorf("SystemconfigData invariants violated: %w", err)
			}
			if err := staged.validateEquipExpDiscount(); err != nil {
				return fmt.Errorf("SystemconfigData invariants violated: %w", err)
			}
			if err := staged.validateIntensifyCritRates(); err != nil {
				return fmt.Errorf("SystemconfigData invariants violated: %w", err)
			}
			return nil
		},
		// 7.66 Counterfeitcopies / Material
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "CounterfeitcopiesData_Xls.json"), &staged.counterfeitCopies); err != nil {
				return fmt.Errorf("failed to load CounterfeitcopiesData: %w", err)
			}
			if err := loadJSONMap(filepath.Join(actualDir, "CounterfeitcopiesgroupData_Xls.json"), &staged.counterfeitGroups); err != nil {
				return fmt.Errorf("failed to load CounterfeitcopiesgroupData: %w", err)
			}
			if err := staged.validateCounterfeitTables(); err != nil {
				return fmt.Errorf("Counterfeitcopies invariants violated: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadJSONMap(filepath.Join(actualDir, "MaterialData_Xls.json"), &staged.materiaCopies); err != nil {
				return fmt.Errorf("failed to load MaterialData: %w", err)
			}
			if err := loadJSONMap(filepath.Join(actualDir, "MaterialgroupData_Xls.json"), &staged.materiaGroups); err != nil {
				return fmt.Errorf("failed to load MaterialgroupData: %w", err)
			}
			if err := staged.validateMaterialTables(); err != nil {
				return fmt.Errorf("MaterialData invariants violated: %w", err)
			}
			return nil
		},
		// 9. P0 批配表
		func() error {
			return staged.loadP0TablesLockedWithCache(actualDir, cacheHit && cacheHasGoods, cacheHit && cacheHasItemShow)
		},
		// 10. Support 家族四表
		func() error {
			return staged.loadSupportTablesLocked(actualDir, false)
		},
		// 11. 章节星数宝箱
		func() error {
			return staged.loadChapterChestTablesLocked(actualDir)
		},
		// 12. 抽卡池（roster override 依赖 armorGirls+cardpools，在 Wave B 执行）
		func() error {
			return staged.loadCardpoolTableLocked(actualDir)
		},
		// 13. 编队族
		func() error {
			return staged.loadFormationSlotsLocked(actualDir)
		},
		// 14. 家园族 13 表
		func() error {
			return staged.loadHomeConfigs(actualDir)
		},
		// 15. 活动/签到/分解族 8 表
		func() error {
			return staged.loadActivityConfigs(actualDir)
		},
		// 15b. 活动商店三表
		func() error {
			return staged.loadActivityStoreTablesLocked(actualDir)
		},
		// 15c. 九宫格 Ninetask + Lua 补齐
		func() error {
			if err := staged.loadNinetaskTablesLocked(actualDir); err != nil {
				return err
			}
			if filled, src := staged.enrichNinetaskFromLuaLocked(); filled > 0 {
				log.Printf("[CONFIG] Ninetask 参数/奖励已从 Lua 补齐 %d 行（源 %s）", filled, src)
			} else {
				log.Printf("[CONFIG] 警告：未找到 NinetaskData_Xls.lua，九宫格任务沿用截断 JSON" +
					"（maxSchedule 可能与配表不符，单条任务奖励为空）")
			}
			return nil
		},
		// 15c2. 特别接待室雇佣两表
		func() error {
			return staged.loadCharHireTablesLocked(actualDir)
		},
		// 15c2b. 莱莎炼金探险表
		func() error {
			return staged.loadAlchemyTablesLocked(actualDir)
		},
		// 15c2c. 积分树节点表
		func() error {
			return staged.loadRewardTreeTablesLocked(actualDir)
		},
		// 15c3-5. 公会三族表
		func() error {
			return staged.loadGuildBuildTableLocked(actualDir)
		},
		func() error {
			staged.loadGuildSignTablesLocked()
			return nil
		},
		// 15c6. 指挥官等级经验表（PlayerlevelData_Xls）
		func() error {
			staged.loadPlayerLevelTableLocked(actualDir)
			return nil
		},
		// 15c7. 场地规则表（CombatdiceData_Xls）
		func() error {
			return staged.loadCombatDicesLocked(actualDir)
		},
		// 15d. PVP 活动任务表
		func() error {
			return staged.loadActivityPvpTaskTableLocked(actualDir)
		},
		// 16. t13 + battlePassNew 基础表与索引（离线复刻周期落盘放在 Wave B）
		func() error {
			return staged.loadT13TablesAndIndexes(actualDir)
		},
		// 17. 签到补给礼包族
		func() error {
			return staged.loadSupplyPackConfigs(actualDir)
		},
		// 18. 好感度与誓约五表
		func() error {
			st, err := loadFavorTablesStaged(actualDir)
			if err != nil {
				return err
			}
			stagedFavor = st
			return nil
		},
		// 19. 超级猫球四表
		func() error {
			st, err := loadSuperCatTablesStaged(actualDir)
			if err != nil {
				return err
			}
			stagedSuperCat = st
			return nil
		},
		// 20. 战斗四域族
		func() error {
			return staged.loadCombatConfigsLockedWithOptions(actualDir, true)
		},
		// 21. 抽卡阶梯里程与随机商店配表
		func() error {
			if err := staged.loadStepGachaMileTableLocked(actualDir); err != nil {
				return fmt.Errorf("failed to load StepGachaMile: %w", err)
			}
			return nil
		},
		func() error {
			return staged.loadRandomStoreConfigsLocked(actualDir)
		},
		// 22. Round 11：区域探索 Maze 与月卡/充值 Lua 真源配表
		func() error {
			return staged.loadMazeTablesLocked(actualDir)
		},
		func() error {
			return staged.loadPaymentAndMonthCardTablesLocked(actualDir)
		},
		// 23. 全活动关卡与子玩法配置表
		func() error {
			return staged.loadTimeEventSectionTableLocked(actualDir)
		},
		func() error {
			return staged.loadActivityModeTablesLocked(actualDir)
		},
		// 24. 可选附表并入 ConfigManager 重载周期（避免 sync.Once 启动快照陈旧）
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "ExtrapropupcostData_Xls.json"), &staged.extraPropUpCosts); err != nil {
				return fmt.Errorf("failed to load ExtrapropupcostData: %w", err)
			}
			return nil
		},
		func() error {
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "StorelimitData_Xls.json"), &staged.storeLimits); err != nil {
				return fmt.Errorf("failed to load StorelimitData: %w", err)
			}
			return nil
		},
		func() error {
			return staged.loadSpecialGoodsLocked(actualDir)
		},
		func() error {
			raw := make(map[int32]*EquipFusionConfig)
			if err := loadOptionalJSONMap(filepath.Join(actualDir, "EquipfusionData_Xls.json"), &raw); err != nil {
				return fmt.Errorf("failed to load EquipfusionData: %w", err)
			}
			if len(raw) > 0 {
				byKey := make(map[equipFusionKey]*EquipFusionConfig, len(raw))
				for _, row := range raw {
					if row == nil || row.Star <= 0 || row.Type <= 0 {
						continue
					}
					byKey[equipFusionKey{star: row.Star, equipType: row.Type}] = row
				}
				staged.equipFusionMap = byKey
			}
			return nil
		},
	)

	if err := runConfigLoadTasks(waveA); err != nil {
		return err
	}

	// Wave B: 跨表索引、跨表校验及依赖 Wave A 产物的加载步骤（串行、确定性）
	if _, err := os.Stat(filepath.Join(actualDir, "ItemshowData_Xls.json")); err == nil && len(staged.itemShow) > 0 {
		ids := make(map[int32]bool, len(staged.itemShow))
		for id := range staged.itemShow {
			ids[id] = true
		}
		staged.itemShowIDs = ids
		log.Printf("[CONFIG] ItemshowData_Xls loaded: %d ids (shared)", len(staged.itemShowIDs))
	} else {
		staged.itemShowIDs = nil
		log.Printf("[CONFIG] ItemshowData_Xls 未加载：装备可显示性校验已禁用（不影响启动）")
	}
	staged.attachSharedItemCosts()
	staged.loadGuildLevelTablesLocked()
	staged.buildChapterSectionIndex()
	if err := staged.validateChapters(); err != nil {
		return fmt.Errorf("ChapterData/SectionData invariants violated: %w", err)
	}
	if err := staged.validateMapData(); err != nil {
		return fmt.Errorf("MapData/MapeventData invariants violated: %w", err)
	}
	if err := staged.validateRogueCrossTableRefsLocked(); err != nil {
		return fmt.Errorf("RogueData invariants violated: %w", err)
	}
	if err := staged.loadCardpoolRosterOverridesLocked(actualDir); err != nil {
		return err
	}
	// 必须放在 loadP0TablesLocked 之后（依赖 staged.itemShow 的 "异化因子" 集合）
	if err := staged.loadWeeklyBossConfigs(actualDir); err != nil {
		return err
	}
	// 离线复刻周期（兼容 AGF_OFFLINE_PASS_CYCLE），仅在所有配表校验通过后才写盘
	if err := staged.applyAllOfflinePassCyclesLocked(actualDir); err != nil {
		return err
	}

	// 局部字符串驻留（加载完立即丢弃驻留表，零常驻 map 内存）
	interner := newStringInterner()
	staged.internAllConfigStringsLocked(interner)
	internUnique, internHits := interner.Stats()
	interner = nil

	staged.buildFleetPlanDerivedCachesLocked()
	staged.buildSortedStaticCachesLocked()

	// 若开启本地二进制缓存且本次未命中，在全表校验全部通过后原子落盘。
	if cacheEnabled && !cacheHit && cacheFingerprint != "" {
		payload := buildBinCachePayload(staged, stagedWeaponUnlocks)
		if err := saveConfigBinCache(cacheDir, cacheFingerprint, payload); err != nil {
			log.Printf("[CONFIG] binary snapshot cache save failed (%s): %v", cacheDir, err)
		} else {
			cacheSaved = true
		}
		payload = nil
	}

	tables, rows := staged.countLoadedTablesAndRowsLocked()
	var memAfter runtime.MemStats
	runtime.ReadMemStats(&memAfter)
	stats := LoadStats{
		LoadedAtUnix:     time.Now().Unix(),
		ConfigDir:        actualDir,
		DurationMs:       time.Since(startTime).Milliseconds(),
		TableCount:       tables,
		RowCount:         rows,
		StreamingJSON:    true,
		CacheEnabled:     cacheEnabled,
		CacheHit:         cacheHit,
		CacheSaved:       cacheSaved,
		CacheFingerprint: cacheFingerprint,
		InternedUnique:   internUnique,
		InternedHits:     internHits,
		HeapAllocBytes:   memAfter.HeapAlloc,
		HeapObjects:      memAfter.HeapObjects,
		HeapDeltaBytes:   int64(memAfter.HeapAlloc) - int64(memBefore.HeapAlloc),
	}
	staged.isLoaded = true

	// Wave C: 全部校验无误后一次性持锁原子替换
	m.mu.Lock()
	stats = recordGlobalLoadStats(stats)
	staged.loadStats = stats
	swapConfigFieldsLocked(m, staged)
	m.reloadEpoch.Add(1)
	m.invalidateSkillClassificationCachesLocked()
	skillGroupCacheMu.Lock()
	delete(skillGroupCaches, m)
	skillGroupCacheMu.Unlock()
	if stagedWeaponUnlocks != nil {
		exclusiveWeaponLevelUnlocksMu.Lock()
		exclusiveWeaponLevelUnlocks = stagedWeaponUnlocks
		exclusiveWeaponLevelUnlocksMu.Unlock()
	}
	GetFavorManager().applyStaged(stagedFavor)
	GetSuperCatManager().applyStaged(stagedSuperCat)
	commitShowHensinIndex(m, stagedAGHensin, stagedEnemyHensin)
	m.mu.Unlock()

	// Release transient JSON decode buffers on memory-constrained mobile devices.
	staged = nil
	stagedWeaponUnlocks = nil
	stagedFavor = nil
	stagedSuperCat = nil
	if runtime.GOOS == "android" {
		runtime.GC()
		debug.FreeOSMemory()
	}

	return nil
}
