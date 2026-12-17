package storage

// funType -> 计数器键 的翻译表，以及「战斗结算/章节通关」的归类助手。
//
// 为什么需要这张表：
//   - 生产提交点用的是**事件语义**（打完一场主线、强化一次装备、熔铸一次）；
//   - 配表用的是 **funType 语义**（TaskData_Xls.funType）；
//   - AdvanceTaskProgressLocked 的历史入参也是 funType。
// 三者必须有一处权威映射，否则「事件发生了但任务没动」这类问题无法定位。
// 本文件就是那一处：**只在这里**把 funType 翻成计数器键，别处一律引用常量。

import (
	"sort"
	"strconv"

	"server/config"
)

// taskCounterKeysForFunType 返回某 funType 消费的计数器键（可能有多个）。
//
// 返回空切片表示该 funType 不消费事件计数器（或暂无权威数据源）：
//   - funType=4  指挥官等级：读玩家 Level，不是计数器；
//   - funType=5  积分：语义未确证（parameter=[1143,100] 无写盘源，保持 fail-closed）；
//   - funType=19 战姬训练：由 task_progress.go case 19 按 facts.armorGirls 存量统计；
//   - funType=27 每日补给：由 RefreshDailyTaskWindows 时间窗权威处理；
//   - funType=30 完成所有每日任务：由 recomputeTaskProgressLocked 末尾单遍无递归聚合当日前置日常完成数；
//   - funType=55 AG研究笔记：由 task_progress.go case 55 按 facts.armorGirls.Rank 存量统计；
//   - funType=56 阿尔弗斯α/β培养：由 task_progress.go case 56 按 facts.armorGirls TableID+Star 存量统计。
//
// 这些宁可不推进（玩家看到进度不动），也绝不编造 —— 编造进度会让客户端
// 显示「已完成」但点领取时服务端拒绝，比不动更糟。
func taskCounterKeysForFunType(funType int32) []string {
	switch funType {
	case 6:
		return []string{TaskCounterChapterClear}
	case 7:
		return []string{TaskCounterBattleWinMain}
	case 8:
		// t161：funType=8 有 4 条配表（103003 [3,1] / 103005 [4,1] /
		// 110004 [4,3] / 111104 [8,2]），三条反向键必须都能物化任务槽，
		// 否则「目标歼灭」「资源副本」永远建不出槽（有进度无任务）。
		return []string{
			TaskCounterDataCollect,
			TaskCounterTargetAnnihilate,
			TaskCounterResourceCopy,
		}
	case 10:
		// funType=10 是旧的「任意玩法中消灭 N 个敌方单位」总数语义，保留单键。
		return []string{TaskCounterEnemyKill}
	case 41:
		// t186：funType=41 按 (玩法, 敌种) 精确取键，三键都要能物化任务槽，
		// 否则「在主线中消灭 N 个 Boss」这类任务永远建不出槽。
		return []string{
			TaskCounterEnemyKillNormalMain,
			TaskCounterEnemyKillBossMain,
			TaskCounterEnemyKillBossCounterfeit,
		}
	case 11:
		return []string{TaskCounterEquipIntensify}
	case 14:
		return []string{TaskCounterEnergySpent}
	case 15, 16, 17, 45:
		return []string{TaskCounterChallengeStage}
	case 23:
		return []string{TaskCounterAgStarUp}
	case 24:
		return []string{TaskCounterAgSkillUp}
	case 33:
		return []string{TaskCounterAgCollect}
	case 37:
		return []string{TaskCounterLoginDays}
	case 84:
		return []string{TaskCounterEquipMelt}
	case 88:
		// funType=88（101312..101325 等价交换 / 点铁成金 / 黄金屋）按熔铸后金词条档位 1/2/3 分键计数，
		// 不与 funType=84（任意熔铸次数 equip_melt）共用键；三键全部登记，避免快照/重算与槽位物化漏刷。
		return []string{
			TaskCounterEquipMeltGold,
			TaskCounterEquipMeltGold2,
			TaskCounterEquipMeltGold3,
		}
	case 46:
		return []string{TaskCounterExercise}
	case 98:
		// t178 审计 §3 / t179：98「完成 N 次猫球难题」原与 46（演习）共用
		// TaskCounterExercise，而演习玩法服务端未实现、该键在非测试代码中零写入
		// ⇒ 反向索引（taskCounterOwners）只能把 catball_problem 反查成空集，
		// 物化入口 materializeTaskSlotsForObservedCountersLocked 连 funType 候选
		// 都拿不到，funType=98 一条槽都建不出来。故拆开：98 只认专用计数器，
		// 46 保持演习口径不变（猫球结算因此不再有机会污染 exercise）。
		return []string{TaskCounterCatBallProblem}
	case 47:
		return []string{TaskCounterHomeCollectCatFactory}
	case 48, 57:
		return []string{TaskCounterHomeCollectResourceShip}
	case 62:
		return []string{TaskCounterHomeCollect}
	case 59:
		// t35 复审 L-2：funType=59「每日任务：派遣」在 task_progress.go 里走
		// TaskCounterDispatch，这里曾误归到 home_collect 一组，导致「派遣」任务
		// 靠家园收取点亮。两处映射已合并为同一份真相。
		return []string{TaskCounterDispatch}
	case 54:
		return []string{TaskCounterAgLevelUp}
	case 55:
		// 科技层由 task_progress.go case 55 直接读存量快照 facts.armorGirls.Rank，不消费事件计数器。
		return nil
	case 76:
		return []string{TaskCounterAgWearEquip}
	case 78:
		return []string{TaskCounterWorldBossManual}
	case 79:
		return []string{TaskCounterWorldBossSweep}
	case 80:
		return []string{TaskCounterWorldBoss}
	case 89:
		return []string{TaskCounterEquipDisassembleGold}
	case 90:
		// t35 复审 B-1：funType=90 是**存量语义**（数背包里的金词条装备），
		// 不消费任何事件计数器。但 AdvanceTaskProgressLocked 用「keys 非空」
		// 决定是否物化任务槽，所以这里仍需给一个占位键，否则任务永远建不出槽。
		// 占位键只承担「让任务槽存在」的职责，其数值由 taskProgressFacts 的
		// goldEquips 提供 —— taskProgressObserved 的 case 90 不读这个计数器。
		return []string{TaskCounterGoldEquipStock}
	case 100:
		return []string{TaskCounterSuperCatUpStar}
	case 102:
		return []string{TaskCounterRogueClear}
	case 103:
		return []string{TaskCounterRogueEnemyKill}
	}
	return nil
}

// taskCounterOwners 是 taskCounterKeysForFunType 的**反向索引**（计数器键 → 被喂食的 funType）。
//
// 【t44 为什么会需要反向查询】
//
//	O-1 的死角是「计数器有值，但没有任何事件按 funType 触发过，所以槽不存在」。
//	要在重算入口修它，得先回答「这个计数器会喂哪些 funType」，而正向表
//	（funType → keys）没有索引，硬编码一份反向表又会立刻与正向表漂移 ——
//	这正是 t35 L-2（funType=59 两处映射分叉）的翻版。
//	所以这里由 taskCounterKeysForFunType **现扫全表**反推，唯一真相仍是那张 switch。
//
// 参数 counterKeys 是「本次关心哪些键」的过滤集（nil = 返回全部，供测试/诊断用）：
//
//	全量反推要遍历 TaskData 的 99 个 funType，每次重算都扫一遍不值得，
//	而调用方（重算入口）手里恰好只有当下有值的几个键。
func taskCounterOwners(counterKeys []string) map[string][]int32 {
	wanted := make(map[string]struct{}, len(counterKeys))
	for _, k := range counterKeys {
		if k != "" {
			wanted[k] = struct{}{}
		}
	}
	if counterKeys != nil && len(wanted) == 0 {
		return nil
	}

	funTypes := make([]int32, 0, len(taskFunTypeUniverse))
	for funType := range taskFunTypeUniverse {
		funTypes = append(funTypes, funType)
	}
	sort.Slice(funTypes, func(i, j int) bool { return funTypes[i] < funTypes[j] })

	out := make(map[string][]int32, len(funTypes))
	for _, funType := range funTypes {
		for _, k := range taskCounterKeysForFunType(funType) {
			if k == "" {
				continue
			}
			if counterKeys != nil {
				if _, hit := wanted[k]; !hit {
					continue
				}
			}
			out[k] = append(out[k], funType)
		}
	}
	return out
}

// 之所以用结构体而不是一堆参数：战斗结算是最重要的任务事件来源，
// 需要同时表达「哪张图 / 是不是主线 / 杀了多少敌人 / 是不是首次通关」，
// 参数列表一旦超过三个就无法在调用点看出语义。
type BattleTaskFacts struct {
	SectionID int32
	// IsWin 只允许 true 时才进来（失败不推进任何任务）。
	IsWin bool
	// EnemyKills 是本场击杀的敌方单位数（引擎累计，可能为 0）。
	EnemyKills int32
	BossKills  int32 // 其中 Boss 敌种的数量（旧遥测缺省 0，t186）
	// FirstPass 表示这是该关卡**首次**通关（影响章节通关计数）。
	FirstPass bool
	// BattleType 是本场玩法类型（EnumBattle，2003 的 BattleSession.BattleType）。
	// 10110 同时存在于 MaterialData_Xls（数据采集热熔 11）与
	// CounterfeitcopiesData_Xls（人马讨伐 10）：只按 sectionID 查表会让两个
	// 玩法互相点亮对方的任务计数。0 表示调用方未提供（旧调用点/单测），
	// 保留原来的查表口径。
	BattleType int32
}

// TaskEventsForBattle 把一次战斗胜利翻译成任务事件列表。
//
// 口径：
//   - 任意胜利都算 battle_win（funType 目前无一消费它，但保留为通用事实）；
//   - 主线（ChapterData.type==1 的章节下、且 hide!=1 的关卡）才计
//     battle_win_main，对应 funType=7「完成1次主线关卡」；
//   - 困难/活动/暗区关卡计 challenge_stage（funType=15/16/17/45）；
//   - EnemyKills 直接累加（funType=10/41）；
//   - FirstPass 且该章所有 section 都通关时，由 recompute 阶段的
//     observeTaskCountersLocked 重新推导 chapter_clear，这里不直接加。
func TaskEventsForBattle(facts BattleTaskFacts) []TaskEvent {
	if !facts.IsWin {
		return nil
	}
	events := []TaskEvent{{Key: TaskCounterBattleWin, Delta: 1}}
	if facts.EnemyKills > 0 {
		events = append(events, TaskEvent{Key: TaskCounterEnemyKill, Delta: facts.EnemyKills})
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return events
	}
	if isMainlineSection(cfgMgr, facts.SectionID) {
		events = append(events, TaskEvent{Key: TaskCounterBattleWinMain, Delta: 1})
	} else {
		events = append(events, TaskEvent{Key: TaskCounterChallengeStage, Delta: 1})
		// W4-3：主线困难关卡（ChapterData.type==2, 30020001..30020017, hide!=1）
		// 记 battle_win_hard_main，专供公会周常 1001（funType=58），不接主任务 funType 映射。
		if facts.BattleType != BattleTypeMaterial && facts.BattleType != BattleTypeCounterfeit && isHardMainlineSection(cfgMgr, facts.SectionID) {
			events = append(events, TaskEvent{Key: TaskCounterBattleWinHardMain, Delta: 1})
		}
	}
	// ---- t186：funType=41 按 (玩法, 敌种) 三向分流 ----
	//
	// 旧实现只写 enemy_kill 单一总数（那是 funType=10 的语义），于是
	// 「在主线中消灭 N 个一般敌方单位」会被 Boss 击杀或目标歼灭的击杀点亮。
	// 按真实遥测拆分：
	//   - 目标歼灭（CounterfeitcopiesData 命中）：击杀只进 boss_counterfeit [4,3]；
	//   - 主线（ChapterData.type==1 且非隐藏关）：EnemyKills 含 Boss，
	//     非 Boss = EnemyKills-BossKills 进 normal_main [1,1]，Boss 进 boss_main [1,2]；
	//   - 其余玩法（困难/活动/暗区/资源本）：不产出 41 族键（fail-closed，
	//     宁可不推进也不跨玩法计数）。
	bossKills := facts.BossKills
	if bossKills < 0 {
		bossKills = 0
	}
	if bossKills > facts.EnemyKills {
		bossKills = facts.EnemyKills
	}
	// 20261129 同号隔离：10110 同时命中 MaterialData 与 CounterfeitcopiesData。
	// battleType 为 3/4 时严格只认对应表；0（旧调用点/单测）保留原查表口径
	// （Boss 击杀按伪境、funType=8 按材料优先）。其他非零玩法类型一律不产出
	// 这两族计数（fail-closed，宁可不动也不跨玩法点亮）。
	battleIsMaterial := false
	battleIsCounterfeit := false
	switch facts.BattleType {
	case BattleTypeMaterial:
		battleIsMaterial = true
	case BattleTypeCounterfeit:
		battleIsCounterfeit = true
	case 0:
		_, battleIsCounterfeit = cfgMgr.GetCounterfeitCopy(facts.SectionID)
		_, battleIsMaterial = cfgMgr.GetMaterialCopy(facts.SectionID)
	}
	if battleIsCounterfeit {
		if bossKills > 0 {
			events = append(events, TaskEvent{Key: TaskCounterEnemyKillBossCounterfeit, Delta: bossKills})
		}
	} else if isMainlineSection(cfgMgr, facts.SectionID) {
		if normal := facts.EnemyKills - bossKills; normal > 0 {
			events = append(events, TaskEvent{Key: TaskCounterEnemyKillNormalMain, Delta: normal})
		}
		if bossKills > 0 {
			events = append(events, TaskEvent{Key: TaskCounterEnemyKillBossMain, Delta: bossKills})
		}
	}
	// ---- t161：funType=8 的事件来源分族（数据采集 / 目标歼灭 / 资源副本）----
	//
	// 三个来源按玩法类型/配表判定（10110 是 MaterialData 与 CounterfeitcopiesData
	// 唯一重叠行，故 battleType=3/4 必须显式互斥，不能只靠查表顺序）：
	//   MaterialData_Xls       = 数据采集关     -> data_collect（103003 [3,1]）
	//   CounterfeitcopiesData  = 目标歼灭关     -> target_annihilate（103005 [4,1] / 110004 [4,3]）
	//   EventquestData         = 资源副本关     -> resource_copy（111104 [8,2]）
	// 都不命中就不写任何 funType=8 键：宁可进度不动，也不跨族点亮。
	if battleIsMaterial {
		events = append(events, TaskEvent{Key: TaskCounterDataCollect, Delta: 1})
	} else if battleIsCounterfeit {
		events = append(events, TaskEvent{Key: TaskCounterTargetAnnihilate, Delta: 1})
	} else if eq, ok := cfgMgr.GetEventQuest(facts.SectionID); ok {
		events = append(events, TaskEvent{Key: TaskCounterResourceCopy, Delta: 1})
		// t8：同一场真实胜利再按 EventquestData.eventQuestGroup 分桶记一次，
		// 供雇佣 funType=73「完成指定玩法 N 次」按组取用。分组 id 来自配表，
		// 不拿 battleType 或「任意战斗成功」顶替；非资源本关卡不进本分支。
		if eq != nil && eq.EventQuestGroup > 0 {
			if k := taskCounterEventQuestWinKey(eq.EventQuestGroup); k != "" {
				events = append(events, TaskEvent{Key: k, Delta: 1})
			}
		}
	}
	// t35 复审 M-2：活动任务 funType=2 的 parameter[1] 可能指定具体 sectionID

	// （如 16400794），必须能按关卡单独统计，否则「完成 N 次『阿修罗道』关卡」
	// 会被任意关卡推进。这里为每个通关的 sectionID 记一条分键计数，
	// activityTaskObserved 按 parameter[1] 精确取用。
	if facts.SectionID > 0 {
		events = append(events, TaskEvent{
			Key:   taskCounterSectionWinKey(facts.SectionID),
			Delta: 1,
		})
	}
	return events
}

// taskCounterSectionWinKey 生成「按 sectionID 分键的通关次数」计数器键。
func taskCounterSectionWinKey(sectionID int32) string {
	if sectionID <= 0 {
		return ""
	}
	return TaskCounterSectionWinPrefix + strconv.Itoa(int(sectionID))
}

// taskCounterEventQuestWinKey 生成「按日常/资源本玩法分组」的通关次数键（t8）。
func taskCounterEventQuestWinKey(groupID int32) string {
	if groupID <= 0 {
		return ""
	}
	return TaskCounterEventQuestWinPrefix + strconv.Itoa(int(groupID))
}

// taskCounterExpeditionWinKey 生成「按派遣任务 id」的完成次数键（t8）。
func taskCounterExpeditionWinKey(missionID int32) string {
	if missionID <= 0 {
		return ""
	}
	return TaskCounterExpeditionWinPrefix + strconv.Itoa(int(missionID))
}

// TaskCounterEventQuestWinKey / TaskCounterExpeditionWinKey 把分桶键格式暴露给
// 生产侧记账（handler 的派遣完成、日常账）与用例，避免前缀两处硬编码造成漂移。
func TaskCounterEventQuestWinKey(groupID int32) string {
	return taskCounterEventQuestWinKey(groupID)
}

func TaskCounterExpeditionWinKey(missionID int32) string {
	return taskCounterExpeditionWinKey(missionID)
}

// TaskCounterSectionWinKeyForTest exposes the production section_win counter key
// (taskCounterSectionWinKey) for tests: section_win:<sectionID>, empty for <=0.
// The key is consumed by TaskEventsForBattle (per-section win event) and resolved
// by activityTaskObserved/taskProgressObserved via parameter[1].
func TaskCounterSectionWinKeyForTest(sectionID int32) string {
	return taskCounterSectionWinKey(sectionID)
}

// SectionWinKeyForTest 暴露分键通关计数器的键格式（仅测试用）。
//
// 存在理由：t35 复审 M-2 要求「活动任务 funType=2 只算 parameter[1] 指定的关卡」，
// 守护用例必须能构造「打了某个具体关卡」这一事件；键格式属于实现细节，
// 但断言两侧必须同源，因此导出而不是在测试里硬编码前缀。
func SectionWinKeyForTest(sectionID int32) string { return taskCounterSectionWinKey(sectionID) }

// isMainlineSection 判断某关卡是否属于「主线」（ChapterData.type == 1）。
//
// SectionData_Xls.chapter 是章节->关卡映射的唯一可靠来源
// （ChapterData_Xls.sections 列在导出表里被截断，见 config.SectionConfig 注释），
// 因此先取 section 的 chapter，再按 chapter 的 type 判主线：
//
//	30010001..30010017 = 主线（type=1）；
//	30020001..30020017 = 困难（type=2）。
//
// hide==1 的关卡（剧情/隐藏关，如 16900101..16900105）不计主线：
// 客户端章节列表都不展示它们，计入主线会让「完成1次主线关卡」被剧情关刷满。
func isMainlineSection(cfgMgr *config.ConfigManager, sectionID int32) bool {
	if cfgMgr == nil || sectionID <= 0 {
		return false
	}
	sec, ok := cfgMgr.GetSection(sectionID)
	if !ok || sec == nil {
		return false
	}
	if sec.Hide == 1 {
		return false
	}
	if sec.Chapter <= 0 {
		return false
	}
	ch, ok := cfgMgr.GetChapter(sec.Chapter)
	if !ok || ch == nil {
		return false
	}
	return ch.Type == 1
}

// isHardMainlineSection 判断某关卡是否属于「主线困难」（ChapterData.type == 2，
// 章节号 30020001..30020017，且 hide != 1），与 config_query_pve.go:220-228 同源。
func isHardMainlineSection(cfgMgr *config.ConfigManager, sectionID int32) bool {
	if cfgMgr == nil || sectionID <= 0 {
		return false
	}
	sec, ok := cfgMgr.GetSection(sectionID)
	if !ok || sec == nil || sec.Hide == 1 {
		return false
	}
	if sec.Chapter < 30020001 || sec.Chapter > 30020017 {
		return false
	}
	ch, ok := cfgMgr.GetChapter(sec.Chapter)
	if !ok || ch == nil {
		return false
	}
	return ch.Type == 2
}
