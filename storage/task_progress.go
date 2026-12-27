package storage

// t29 任务进度推进引擎：把「玩家真实做了什么事」翻译成「哪些任务该涨进度」。
//
// 背景（t29 根因）：
//   server/storage/p0_store.go 早就有 AdvanceTaskProgressLocked（按 funType
//   广播 +delta），也有 AdvanceTaskProgressForTest 这个测试入口，但**生产路径
//   从未有任何调用点**。全仓 grep 只有测试在用，于是：
//     - 新号 8003 物化 99 条链头后，每条都是 Cur=0 / State=Doing；
//     - 没有任何业务动作会去推它，玩家永远达不到 Cur>=Max；
//     - 8002 因此永远「无可领任务」，奖励一条都发不出去（t22 实测日志
//       logs/server_traffic.log 里两条 8002 都是这个结果）。
//
// 这份文件补的就是缺失的那一环，口径遵循 AGENTS.md 第五章阶段三：
//   **真实计算，绝不静态返回**。做法是「事件 -> 计数器 -> 任务进度」三层：
//
//  1. 事件层：业务提交点（战斗结算、装备强化、熔铸、分解、战姬升级/升星、
//     技能升级、抽卡、商店购买、派遣、家园收取……）调用 RecordTaskEventLocked，
//     把「发生了什么、发生了多少次」累加进存档里的**持久计数器**；
//  2. 计数层：计数器按 (uid, counterKey) 存 int32，跨登录/重启累积，
//     是任务进度的**唯一权威来源**（不靠客户端上报，客户端从不发这类包）；
//  3. 任务层：任务进度 = min(计数器的相关取值, maxSchedule)，由
//     RecomputeTaskProgressLocked 按 funType 从计数器重算，而非累加，
//     因此重复调用是幂等的（登录、刷新、领奖前后都可以安全重算）。
//
// 【为什么用「重算」而不是「累加」】
//
//	累加型进度一旦计数器与进度各自漂移（例如某次事件只成功了一半、
//	或旧存档迁移），就再也对不上了；重算型只要计数器权威，任务进度
//	自动收敛。代价是每次重算要遍历相关 funType，但量级是 519 行，可忽略。

import (
	"fmt"
	"sort"
	"strconv"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

// 任务事件计数器键（counterKey）。
//
// 命名与 funType 语义对齐：一个 funType 可能读多个计数器（例如 funType=8
// 「消耗能源」看的是 EnergySpent，而 funType=14「消耗能源」也看它），
// 也可能多个 funType 共用一个计数器（funType=84/89 都看 MeltCount）。
const (
	// TaskCounterBattleWin 是「战斗胜利次数」（any 玩法、any 关卡）。
	TaskCounterBattleWin = "battle_win"
	// TaskCounterBattleWinMain 是「主线关卡通关次数」（TaskData.funType=7）。
	TaskCounterBattleWinMain = "battle_win_main"
	// TaskCounterBattleWinHardMain 是「主线困难关卡通关次数」（W4-3，专供公会周常 1001 funType=58；
	// 不接入主任务 funType 映射：TaskData_Xls 中无 funType=58 行）。
	TaskCounterBattleWinHardMain = "battle_win_hard_main"
	// TaskCounterEnemyKill 是「消灭敌方单位数」（funType=10 傀儡压制、41 战地报告）。
	TaskCounterEnemyKill = "enemy_kill"
	// TaskCounterEnergySpent 是「消耗能源点数」（funType=14 接下来一直都是我的回合）。
	TaskCounterEnergySpent = "energy_spent"
	// TaskCounterEquipIntensify 是「装备强化次数」（funType=11 装备强化）。
	TaskCounterEquipIntensify = "equip_intensify"
	// TaskCounterEquipMelt 是「装备熔铸次数」（funType=84 大巧不工）。
	TaskCounterEquipMelt = "equip_melt"
	// TaskCounterEquipMeltGold 是「通过熔铸获得含 1 条金色词条装备件数」（funType=88 等价交换 I–VI；保留原键名兼容老存档与测试）。
	TaskCounterEquipMeltGold = "equip_melt_gold"
	// TaskCounterEquipMeltGold2 是「通过熔铸获得含 2 条金色词条装备件数」（funType=88 点铁成金 I–V）。
	TaskCounterEquipMeltGold2 = "equip_melt_gold_2"
	// TaskCounterEquipMeltGold3 是「通过熔铸获得含 3 条金色词条装备件数」（funType=88 黄金屋 I–III）。
	TaskCounterEquipMeltGold3 = "equip_melt_gold_3"
	// TaskCounterEquipDisassemble 是「装备分解件数」（funType=89 真金百炼）。
	TaskCounterEquipDisassemble = "equip_disassemble"
	// TaskCounterEquipDisassembleGold 是「分解掉的、6 星且含金词条的装备件数」，
	// 专供 funType=89「真金百炼」。与上面的 EquipDisassemble 分开：那个是
	// 「分解了几件」（任意品质），这个是过滤后的语义计数（t35 复审 L-1）。
	TaskCounterEquipDisassembleGold = "equip_disassemble_gold"
	// TaskCounterGoldEquipStock 是**占位键**，只为让 funType=90 的任务槽被
	// AdvanceTaskProgressLocked 物化出来（该函数以 keys 非空为物化判据）。
	// 它不承载任何语义数值：case 90 的进度由 taskProgressFacts.goldEquips
	// 现算，绝不读这个计数器（t35 复审 B-1 的根因就是读了无关计数器）。
	TaskCounterGoldEquipStock = "gold_equip_stock"
	// TaskCounterAgLevelUp 是「战姬升级次数」（funType=54）。
	TaskCounterAgLevelUp = "ag_level_up"
	// TaskCounterAgStarUp 是「战姬升星次数」（funType=23 ARTERY GEAR）。
	TaskCounterAgStarUp = "ag_star_up"
	// TaskCounterAgSkillUp 是「战姬技能升级次数」（funType=24 幽冥解码）。
	TaskCounterAgSkillUp = "ag_skill_up"
	// TaskCounterAgCollect 是「收集战姬数」（funType=33 战姬秘录）。
	TaskCounterAgCollect = "ag_collect"
	// TaskCounterGachaDraw 是「抽卡次数」（funType=55 AG研究笔记）。
	TaskCounterGachaDraw = "gacha_draw"
	// TaskCounterStoreBuy 是「商店购买次数」（funType=62 资源收取）。
	TaskCounterStoreBuy = "store_buy"
	// TaskCounterDispatch 是「派遣完成次数」（funType=59 每日任务：派遣）。
	TaskCounterDispatch = "dispatch"
	// TaskCounterHomeCollect 是「家园/舰队资源收取次数」（funType=62 周常资源收取）。
	TaskCounterHomeCollect = "home_collect"
	// TaskCounterHomeCollectCatFactory 是「军备舰/猫球工厂收取次数」（funType=47 捕获猫球）。
	TaskCounterHomeCollectCatFactory = "home_collect_catfactory"
	// TaskCounterHomeCollectResourceShip 是「补给舰/资源舰收取次数」（funType=48 数值测量者 / 57）。
	TaskCounterHomeCollectResourceShip = "home_collect_resourceship"
	// TaskCounterSuperCatUpStar 是「超级猫球突破次数」（funType=100 猫球突破）。
	TaskCounterSuperCatUpStar = "supercat_star_up"
	// TaskCounterDataCollect 是「数据采集次数」（funType=8 物资补给）。
	TaskCounterDataCollect = "data_collect"
	// TaskCounterExercise 是「演习次数」（funType=46 每日任务：演习）。
	TaskCounterExercise = "exercise"
	// TaskCounterSpire 是「爬塔次数」旧计数器（保留以兼容旧引用；总力战已拆出专用计数器）。
	TaskCounterSpire = "spire"
	// TaskCounterWorldBossManual 是「手动进行总力战次数」（funType=78）。
	TaskCounterWorldBossManual = "worldboss_manual"
	// TaskCounterWorldBossSweep 是「扫荡总力战次数」（funType=79）。
	TaskCounterWorldBossSweep = "worldboss_sweep"
	// TaskCounterWorldBoss 是「完成总力挑战总次数（含手动+扫荡）」（funType=80）。
	TaskCounterWorldBoss = "worldboss_total"
	// TaskCounterMazeStep 保留历史键名（不用于 102/103）；102/103 已拆分至远途试炼专用计数器。
	TaskCounterMazeStep = "maze_step"
	// TaskCounterRogueClear 是「远途试炼通关次数」（funType=102，周常 103024「完成1次远途试炼」）。
	TaskCounterRogueClear = "rogue_clear"
	// TaskCounterRogueEnemyKill 是「远途试炼击杀敌人数」（funType=103，周常 103025「在远途试炼中击杀20个敌人」）。
	TaskCounterRogueEnemyKill = "rogue_enemy_kill"
	// TaskCounterAgWearEquip 是「战姬穿戴装备次数」（funType=76 专武）。
	TaskCounterAgWearEquip = "ag_wear_equip"
	// TaskCounterGoldSpent 是「金币消耗量」（供将来可能的消费类任务使用）。
	//
	// 注意：它**不能**用于 funType=90「金汤之固：拥有含金色词条的装备 N 件」
	// —— 那是存量语义（数背包里的装备），金币消费与之无因果关系。详见
	// taskProgressObserved 的 case 90 与 t35 复审 B-1。
	TaskCounterGoldSpent = "gold_spent"
	// TaskCounterDiamondSpent 是「钻石消耗量」（funType=5 积分）。
	TaskCounterDiamondSpent = "diamond_spent"
	// TaskCounterLoginDays 是「累计登录天数」（funType=37 累计登陆）。
	TaskCounterLoginDays = "login_days"
	// TaskCounterChapterClear 是「章节通关数」（funType=6 命运序曲）。
	TaskCounterChapterClear = "chapter_clear"
	// TaskCounterChallengeStage 是「活动/挑战关卡通关数」（funType=15/16/17/45）。
	TaskCounterChallengeStage = "challenge_stage"
	// TaskCounterSectionWinPrefix 是「按 sectionID 分键的通关次数」前缀：
	// key = section_win:<sectionID>。活动任务 funType=2 的 parameter[1] 若是
	// 具体 sectionID（如 16400794），必须只统计该关的通关次数，而不能用全局
	// challenge_stage（否则打任意关卡都能推进，t35 复审 M-2）。
	TaskCounterSectionWinPrefix = "section_win:"
	// TaskCounterEventQuestWinPrefix 是「按日常/资源本玩法分组」的通关次数键前缀（t8）：
	// key = eventquest_win:<eventQuestGroup>。分组 id 来自
	// EventquestData_Xls.eventQuestGroup（4 捕获猫球 / 5 赏金任务 / 6 晶片补给 /
	// 7 专武副本=蓝雾禁区）；雇佣任务 funType=73 的 parameter[0] 就是这个分组 id
	// （I18n CharacterTask_desc_100004「完成『蓝雾禁区』45次」；同族的
	// BattlepassnewtaskData funType=73 parameter={7,1} title=「蓝雾禁区」、
	// Ninetask 同族 {7,N}=蓝雾禁区/{4,N}=捕获猫球 可交叉印证）。
	// 必须按组分桶：全局 resource_copy 会把任一组通关都算到「蓝雾禁区」上。
	TaskCounterEventQuestWinPrefix = "eventquest_win:"
	// TaskCounterExpeditionWinPrefix 是「按派遣任务 id」的完成次数键前缀（t8）：
	// key = expedition_win:<ExpeditionmissionData id>。雇佣 funType=85
	// parameter[0]=12 即 ExpeditionmissionData_Xls["12"] name="沦陷区歼灭战"；
	// 全局 dispatch 键无法区分具体派遣。
	TaskCounterExpeditionWinPrefix = "expedition_win:"
	// TaskCounterGuildBuild 是「同盟建设提交成功次数」（t8，雇佣 funType=60
	// parameter[0]=1「同盟建设中支援捐金币」）。只在建设提交真实成功（非当日
	// 同 id 重复、非错误码）时 +1；不用金币余额/累计消费或别的捐赠替代。
	TaskCounterGuildBuild = "guild_build"
	// TaskCounterActivityCollect 是「活动货币累计收集量」。
	//
	// 供**活动任务**（EventtaskData_Xls）funType=3「收集勾玉/灰羽 N 个」使用，
	// 与 TaskData_Xls 的 42 个 funType 无关（两表 id 完全不相交，但共用
	// playerTasks 存档域，见 server/storage/activity_task_store.go）。
	// parameter[0] 是活动货币 itemID（1043/1045/1047…），末位是目标数量。
	TaskCounterActivityCollect = "activity_collect"
	// TaskCounterTargetAnnihilate 是「挑战页-目标歼灭」的关卡完成计数；t125 规格：
	// 目标歼灭只推进自身键，绝不与资源副本串味（同一次结算不得同时给两键 +1）。
	TaskCounterTargetAnnihilate = "target_annihilate"
	// TaskCounterResourceCopy 是「挑战页-资源副本」的关卡完成计数（同上，独立键）。
	TaskCounterResourceCopy = "resource_copy"
	// TaskCounterEnemyKillNormalMain / BossMain / BossCounterfeit 是 t186 的三向分流键：
	// 主线普通敌人、主线 Boss、伪境（Counterfeit）Boss 各自独立，禁止退化成单一
	// enemy_kill 计数（否则「击杀 N 个 Boss」会被普通杂兵点亮）。
	TaskCounterEnemyKillNormalMain      = "enemy_kill_normal_main"
	TaskCounterEnemyKillBossMain        = "enemy_kill_boss_main"
	TaskCounterEnemyKillBossCounterfeit = "enemy_kill_boss_counterfeit"
	// TaskCounterCatBallProblem 是「猫球难题」关卡完成计数：只在 320005 结算
	// 真判胜（LastWonBattle 命中当前 problemId）时 +1，见 t179 规格。
	TaskCounterCatBallProblem = "catball_problem"
)

// TaskEvent 是一次「业务事件」对任务系统的输入。
//
// 之所以用 key+delta 而不是直接给 funType+delta：
//   - 一次业务动作可能同时喂多个 funType（打赢一场主线既算 battle_win
//     也算 battle_win_main），由 RecomputeTaskProgressLocked 做映射；
//   - 计数器是持久事实，funType 映射是口径，两者分离后改口径不用改存档。
type TaskEvent struct {
	Key   string
	Delta int32
}

// taskCounterSet 是玩家的一份计数器快照（uid -> key -> 值）。
//
// 放在 model 包会污染存档结构体命名，且它只在 storage 内部用，
// 故此处定义；持久化时按 map[int32]map[string]int32 落到独立 kv 域。
type taskCounterSet map[string]int32

// RecordTaskEventLocked 累加一个任务事件计数器（调用方持写锁）。
//
// 返回 true 表示确有改动（调用方可据此决定是否 saveLocked）。
func (s *Store) recordTaskEventLocked(uid int32, key string, delta int32) bool {
	if key == "" || delta <= 0 {
		return false
	}
	if _, found := s.players[uid]; !found {
		return false
	}
	bucket := s.taskCounters[uid]
	if bucket == nil {
		bucket = make(taskCounterSet, 8)
		s.taskCounters[uid] = bucket
	}
	bucket[key] += delta
	s.advanceGuildWeeklyTasksForCounterLocked(uid, key, delta)
	return true
}

// RecordTaskEvents 是 recordTaskEventLocked 的持锁包装：业务提交点调用它。
//
// 语义：
//   - 累加计数器；
//   - 立即按计数器重算受影响任务的进度（让「打完这场就能领」在下一个
//     8003/8002 立刻可见，不必等登录）；
//   - 计数器有改动就 saveLocked。
//
// 为什么「计数器有改动」就是落盘条件，而不是「进度也变了」：
// 计数器本身是任务进度的**唯一权威事实源**（进度是它的投影）。若只在进度
// 变化时才落盘，那么「这次事件只让进度从 1 涨到 2（还没到 Max）」的计数器
// 增量就会在重启后丢失，玩家进度会永久倒退。t35 复审 M-3① 要求的
// 「仅新变 CanGet 才落盘」针对的是**纯重算入口**（RecomputeTaskProgress /
// RecomputeActivityTasks / RecomputeAllTaskProgress）：那里没有新事实产生，
// 只是把已有事实投影一遍，落盘属于无意义写盘。
//
// 返回本次新变成 CanGet 的任务进度（值拷贝），供调用方决定是否推 8006。
func (s *Store) RecordTaskEvents(uid int32, events []TaskEvent) []*model.PlayerTaskProgress {
	if len(events) == 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.RecordTaskEventsLocked(uid, events)
}

// RecordTaskEventsLocked 是 RecordTaskEvents 的**持锁版**，语义完全一致：
// 累加计数器 → 按计数器重算受影响任务进度 → 计数器有改动就 saveLocked。
//
// 为什么必须单独开一个导出入口（t19 G1）：
//   - 家园收取 14012 的结算闭包跑在 storage.WithHomeState 内，那已经是 s.mu
//     写锁里（WithHomeState 全程持锁，并在返回前统一 saveLocked）；
//   - 闭包里若调 RecordTaskEvents，会再次 s.mu.Lock() —— Go 的 sync.Mutex
//     不可重入，直接自锁死（与 pve_store.go 里战斗结算遇到的坑同一个）；
//   - 故与 recordTaskEventLocked 同样的约定：**调用方必须已持写锁**。
//
// 与「只记事件不重算」的区别：这里立刻重算，好让「刚收完就能领」在下一个
// 8003 推送里可见，不必等下一次登录重算。
func (s *Store) RecordTaskEventsLocked(uid int32, events []TaskEvent) []*model.PlayerTaskProgress {
	if len(events) == 0 {
		return nil
	}
	if _, found := s.players[uid]; !found {
		return nil
	}
	changedCounter := false
	for _, ev := range events {
		if s.recordTaskEventLocked(uid, ev.Key, ev.Delta) {
			changedCounter = true
		}
	}
	if !changedCounter {
		return nil
	}
	newly := s.recomputeTaskProgressLocked(uid)
	s.savePlayerLocked(uid)
	return newly
}

// RecordCurrencySpendTaskLocked 在调用方已持有 s.mu 写锁时记录金币/钻石/能源消耗任务并重算任务进度。
func (s *Store) RecordCurrencySpendTaskLocked(uid, defID, amount int32) []*model.PlayerTaskProgress {
	if amount <= 0 {
		return nil
	}
	var key string
	switch defID {
	case pb.CoinGold:
		key = TaskCounterGoldSpent
	case pb.CoinDiamond:
		key = TaskCounterDiamondSpent
	case pb.CoinStrength:
		key = TaskCounterEnergySpent
	default:
		return nil
	}
	return s.RecordTaskEventsLocked(uid, []TaskEvent{{Key: key, Delta: amount}})
}

// BattleEnemyKillsLocked 在调用方已持有 s.mu 写锁时读取并消费本场战斗遥测记录的击杀敌人数。
func (s *Store) BattleEnemyKillsLocked(uid, sectionID int32) int32 {
	tel := s.battleTelemetry[uid]
	if tel == nil || tel.EnemyKills <= 0 {
		return 0
	}
	if sectionID > 0 && tel.SectionID != 0 && tel.SectionID != sectionID {
		return 0
	}
	kills := tel.EnemyKills
	tel.EnemyKills = 0
	return kills
}

// taskCounterValueLocked 读单个计数器值（调用方持读写锁均可，但不得再取锁）。
func (s *Store) taskCounterValueLocked(uid int32, key string) int32 {
	bucket := s.taskCounters[uid]
	if bucket == nil {
		return 0
	}
	return bucket[key]
}

// TaskCounters 返回玩家计数器快照（值拷贝，供测试与诊断）。
func (s *Store) TaskCounters(uid int32) map[string]int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	bucket := s.taskCounters[uid]
	if len(bucket) == 0 {
		return map[string]int32{}
	}
	out := make(map[string]int32, len(bucket))
	for k, v := range bucket {
		out[k] = v
	}
	return out
}

// TaskCounterValue 返回单个计数器值（0 表示从未发生）。
func (s *Store) TaskCounterValue(uid int32, key string) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.taskCounters[uid][key]
}

// taskProgressFactsLocked 采集「存量语义」任务需要的旁路事实（调用方持写锁）。
//
// 与计数器严格分工：计数器回答「历史上一共发生了多少次」，facts 回答
// 「现在是什么状态」。funType=4（当前等级）、43（背包持有量）、90（当前
// 拥有的金词条装备件数）都属于后者 —— t35 复审 B-1/L-1 的教训正是把两者
// 混为一谈（用金币消费量冒充装备件数）。
func (s *Store) taskProgressFactsLocked(uid int32) taskProgressFacts {
	facts := taskProgressFacts{}
	if p := s.players[uid]; p != nil {
		facts.playerLevel = p.Level
	}
	if pve := s.playerPveStates[uid]; pve != nil {
		facts.chapters = pve.Chapters
	}
	facts.armorGirls = s.playerArmorGirls[uid]
	facts.equips = s.playerEquips[uid]
	facts.goldEquips = countGoldEquipLocked(s.playerEquips[uid])
	// t77：funType=37「累计登陆N天」读 PassState.LoginDays —— storage/pass_new.go:273
	// PassRecordLoginDay 在**真实登录成功**后按服务日去重写入的持久化事实。
	// 不用 TaskCounterLoginDays：该计数器全仓非测试代码零写入，读它等于读死键。
	if st := s.passStates[uid]; st != nil {
		facts.loginDays = st.LoginDays
	}
	// t77 + GP-2：funType=46「进行N次演习」= 竞技场 PVP 总场次（pvp.Attack 在胜负两路均累加，
	// 兼容旧存档 Attack < Wins 时取 max(Attack, Wins)），与 PVPExerciseCount 同源。
	if pl := s.players[uid]; pl != nil && pl.Combat != nil && pl.Combat.PVP != nil {
		v := pl.Combat.PVP.Attack
		if pl.Combat.PVP.Wins > v {
			v = pl.Combat.PVP.Wins
		}
		if v > 0 {
			facts.pvpExercise = v
		}
	}
	facts.itemHold = make(map[int32]int32, 4)
	// funType=43「获得一个低级熔铸道具」直接查 parameter 首位指定的道具 id，
	// 只填这一件，不复制整个背包（519 行表里只有 43 用到 itemHold）。
	if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
		if heads := cfgMgr.TasksByFunType(43); len(heads) > 0 {
			for _, taskID := range heads {
				taskCfg, ok := cfgMgr.GetTask(taskID)
				if !ok || taskCfg == nil || len(taskCfg.Parameter) == 0 {
					continue
				}
				itemID := taskCfg.Parameter[0]
				if itemID <= 0 {
					continue
				}
				if bucket := s.playerItems[uid]; bucket != nil {
					if it := bucket[itemID]; it != nil && it.Count > 0 {
						facts.itemHold[itemID] = it.Count
					}
				}
			}
		}
	}
	return facts
}

// countGoldSixStarEquipsLocked 数出「本次被分解的装备里，6 星且含金词条」的件数
// （funType=89「真金百炼」的权威口径）。调用方必须在删除前调用。
//
// 星级来源：配表 EquipData_Xls[TableID].Star（服务端不存星级，星级是配表属性，
// 与 4010 出售的品质系数同源）；金词条判定与 countGoldEquipLocked 一致。
func countGoldSixStarEquipsLocked(equips []*model.PlayerEquip, removeIDs []int32) int32 {
	if len(removeIDs) == 0 {
		return 0
	}
	want := make(map[int32]bool, len(removeIDs))
	for _, id := range removeIDs {
		want[id] = true
	}
	cfgMgr := config.GetConfigManager()
	var n int32
	for _, e := range equips {
		if e == nil || !want[e.ID] {
			continue
		}
		if cfgMgr == nil {
			continue
		}
		eqCfg, ok := cfgMgr.GetEquip(e.TableID)
		if !ok || eqCfg == nil || eqCfg.Star != 6 {
			continue
		}
		for i := range e.ExtraAttrs {
			if e.ExtraAttrs[i].Intensify == 5 {
				n++
				break
			}
		}
	}
	return n
}

// countGoldEquipLocked 数出含金色词条的装备件数（funType=90「金汤之固」的权威口径）。
//
// 金词条判定：EquipextrapropData / ExtraAttrs 里的 Intensify == 5
// （model.EquipSubAttr.Intensify 档位 2..5，5 = 金色；与 4010 出售的
//
//	EquipDataManager 口径一致）。按**件数**统计而非词条条数 —— 任务语义是
//
// 「拥有含有 N 条及以上金色词条的装备 M 件」，一件装备多条金词条只算一件。
func countGoldEquipLocked(equips []*model.PlayerEquip) int32 {
	var n int32
	for _, e := range equips {
		if e == nil {
			continue
		}
		for i := range e.ExtraAttrs {
			if e.ExtraAttrs[i].Intensify == 5 {
				n++
				break
			}
		}
	}
	return n
}

// taskServiceWeek 返回「当前服务周」的周键（YYYY-Www，北京时间周一 05:00 跨周，与 pve_weekly_boss/pass_new 同口径）。
func taskServiceWeek(now time.Time) string {
	shifted := now.In(config.CSTLocation()).Add(-time.Duration(taskRefreshHour) * time.Hour)
	year, week := shifted.ISOWeek()
	return fmt.Sprintf("%04d-W%02d", year, week)
}

func taskPeriodKeyForConfig(cfg *config.TaskConfig, now time.Time) string {
	if cfg == nil {
		return ""
	}
	switch cfg.Fresh {
	case 1:
		return taskServiceDay(now)
	case 7:
		return taskServiceWeek(now)
	default:
		return ""
	}
}

func taskBaselineCounterKey(taskID int32) string {
	return "__task_base_" + strconv.Itoa(int(taskID))
}

// refreshPeriodicTasksLocked 按 TaskData_Xls.fresh（1=每日 05:00、7=每周一 05:00）
// 对已存在的周期任务做跨天/跨周在线重置，并记录新一周期的累计计数器基线，
// 确保重置后今日/本周进度从 0 起算、不误继承历史累计值。调用方持 s.mu 写锁。
func (s *Store) refreshPeriodicTasksLocked(uid int32, now time.Time) bool {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return false
	}
	bucket := s.playerTasks[uid]
	if len(bucket) == 0 {
		return false
	}
	counters := s.taskCounters[uid]
	facts := s.taskProgressFactsLocked(uid)
	changed := false
	ids := make([]int32, 0, len(bucket))
	for id := range bucket {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	for _, taskID := range ids {
		t := bucket[taskID]
		if t == nil {
			continue
		}
		taskCfg, ok := cfgMgr.GetTask(taskID)
		if !ok || taskCfg == nil || taskCfg.FunType == 27 {
			continue
		}
		periodKey := taskPeriodKeyForConfig(taskCfg, now)
		if periodKey == "" {
			continue
		}
		if t.Day == "" {
			t.Day = periodKey
			continue
		}
		if t.Day == periodKey {
			continue
		}
		if rawObs, mapped := taskProgressObserved(taskCfg, counters, facts); mapped {
			if s.taskCounters[uid] == nil {
				s.taskCounters[uid] = make(taskCounterSet, 8)
				counters = s.taskCounters[uid]
			}
			counters[taskBaselineCounterKey(taskID)] = rawObs
		}
		t.Day = periodKey
		t.Max = taskProgressMaxOf(taskCfg)
		t.Cur = 0
		t.State = model.TaskStateDoing
		t.Time = pb.NextSyncUpdateTimeMS()
		changed = true
	}
	return changed
}

// recordNewlyFinishedTasksLocked 记录本轮新变成 TaskStateCanGet 的任务 ID（调用方持 s.mu 写锁）。
func (s *Store) recordNewlyFinishedTasksLocked(uid int32, newly []*model.PlayerTaskProgress) {
	if uid <= 0 || len(newly) == 0 {
		return
	}
	if s.newlyFinishedTasks == nil {
		s.newlyFinishedTasks = make(map[int32]map[int32]struct{})
	}
	set := s.newlyFinishedTasks[uid]
	if set == nil {
		set = make(map[int32]struct{}, len(newly))
		s.newlyFinishedTasks[uid] = set
	}
	for _, t := range newly {
		if t != nil && t.TaskID > 0 && t.State == model.TaskStateCanGet {
			set[t.TaskID] = struct{}{}
		}
	}
}

// ConsumeNewlyFinishedTaskIDs 原子取出并清空该玩家自上次消费以来新达成 TaskStateCanGet 的任务 ID（升序）。
// 供网络层在 8003/8006 推送链路直接编码 FinishTask_S2C_Push（CmdID 8006）。
func (s *Store) ConsumeNewlyFinishedTaskIDs(uid int32) []int32 {
	if uid <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.consumeNewlyFinishedLocked(uid)
}

// ConsumeTaskChanges drains both queues atomically. Full lists and claim
// responses already include partial rows, so they need no additional copies.
func (s *Store) ConsumeTaskChanges(uid int32, fullList bool) ([]int32, []*model.PlayerTaskProgress) {
	s.mu.Lock()
	defer s.mu.Unlock()
	newly := s.consumeNewlyFinishedLocked(uid)
	ids := s.partialTaskIDs[uid]
	delete(s.partialTaskIDs, uid)
	if fullList || len(newly) > 0 || len(ids) == 0 {
		return newly, nil
	}
	rows := make([]*model.PlayerTaskProgress, 0, len(ids))
	for id := range ids {
		if t := s.playerTasks[uid][id]; t != nil && t.State == model.TaskStateDoing {
			cp := *t
			rows = append(rows, &cp)
		}
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].TaskID < rows[j].TaskID })
	return nil, rows
}

func (s *Store) markPartialTaskLocked(uid, taskID int32) {
	if s.partialTaskIDs == nil {
		s.partialTaskIDs = make(map[int32]map[int32]struct{})
	}
	if s.partialTaskIDs[uid] == nil {
		s.partialTaskIDs[uid] = make(map[int32]struct{})
	}
	s.partialTaskIDs[uid][taskID] = struct{}{}
}

func (s *Store) consumeNewlyFinishedLocked(uid int32) []int32 {
	set := s.newlyFinishedTasks[uid]
	if len(set) == 0 {
		return nil
	}
	out := make([]int32, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	delete(s.newlyFinishedTasks, uid)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// recomputeFunType30Locked 在 recomputeTaskProgressLocked 末尾单遍无递归聚合当日其余日常完成数，
// 驱动 funType=30（例如 103007「每日任务：达成绩效」，parameter=[103002,103003,103005,103006]）。
func (s *Store) recomputeFunType30Locked(uid int32, cfgMgr *config.ConfigManager) []*model.PlayerTaskProgress {
	if cfgMgr == nil {
		return nil
	}
	ft30IDs := cfgMgr.TasksByFunType(30)
	if len(ft30IDs) == 0 {
		return nil
	}
	bucket := s.playerTasks[uid]
	var newly []*model.PlayerTaskProgress
	for _, taskID := range ft30IDs {
		taskCfg, ok := cfgMgr.GetTask(taskID)
		if !ok || taskCfg == nil || taskCfg.FunType != 30 {
			continue
		}
		var done int32
		var target int32
		if len(taskCfg.Parameter) > 0 {
			target = int32(len(taskCfg.Parameter))
			for _, reqID := range taskCfg.Parameter {
				if reqID <= 0 || reqID == taskID {
					continue
				}
				if rt := bucket[reqID]; rt != nil && (rt.State == model.TaskStateCanGet || rt.State == model.TaskStateClaimed) {
					done++
				}
			}
		} else {
			for otherID, rt := range bucket {
				if rt == nil || otherID == taskID {
					continue
				}
				otherCfg, oOk := cfgMgr.GetTask(otherID)
				if !oOk || otherCfg == nil || otherCfg.Fresh != 1 || otherCfg.FunType == 30 || otherCfg.FunType == 27 {
					continue
				}
				target++
				if rt.State == model.TaskStateCanGet || rt.State == model.TaskStateClaimed {
					done++
				}
			}
			if target <= 0 {
				target = 1
			}
		}

		var t *model.PlayerTaskProgress
		if bucket != nil {
			t = bucket[taskID]
		}
		if t == nil {
			if done <= 0 {
				// 死槽位守卫：尚未达成任何前置日常时不在无 8003 入口的情况下预物化。
				continue
			}
			t = s.ensureTaskLocked(uid, taskID)
			bucket = s.playerTasks[uid]
			if t == nil {
				continue
			}
		}
		if t.State == model.TaskStateClaimed || t.State == TaskStateExpired {
			continue
		}
		if t.Day == "" {
			if pk := taskPeriodKeyForConfig(taskCfg, config.NowCST()); pk != "" {
				t.Day = pk
			}
		}
		t.Max = target
		cur := done
		if cur > t.Max {
			cur = t.Max
		}
		if cur < 0 {
			cur = 0
		}
		if cur == t.Cur && (cur < t.Max || t.State == model.TaskStateCanGet) && (cur >= t.Max || t.State == model.TaskStateDoing) {
			continue
		}
		before := t.State
		t.Cur = cur
		if t.Max > 0 && cur >= t.Max {
			t.Cur = t.Max
			t.State = model.TaskStateCanGet
		} else {
			t.State = model.TaskStateDoing
		}
		t.Time = pb.NextSyncUpdateTimeMS()
		if t.State == model.TaskStateDoing {
			s.markPartialTaskLocked(uid, taskID)
		}
		if t.State == model.TaskStateCanGet && before != model.TaskStateCanGet {
			cp := *t
			newly = append(newly, &cp)
		}
	}
	return newly
}

// recomputeTaskProgressLocked 按计数器重算全部可映射任务的进度（调用方持写锁）。
//
// 口径：
//   - 只重算「当前是 Doing 或 CanGet」的槽：Claimed 不回退（已领就是已领），
//     Expired 交给 RefreshDailyTaskWindows 处理；
//   - Cur = min(该 funType 的观测值, Max)；达到 Max 即 CanGet；
//   - funType 无映射（配表新增了未知 funType）时保持原样，不猜测；
//   - 末尾单遍无递归聚合当日其余日常完成数驱动 funType=30。
//
// 返回「本次新变成 CanGet」的进度值拷贝。
func (s *Store) recomputeTaskProgressLocked(uid int32) []*model.PlayerTaskProgress {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return nil
	}
	// t44 O-1：先按「计数器/存量事实」把该有的槽补齐，再重算。
	// 物化点放在这里而不是散落在 CommitEquipSale 等各处，是为了让
	// 「任何一次重算」都自愈 —— 老存档、事件入口、8003 推送走的是同一条路。
	s.materializeTaskSlotsForObservedCountersLocked(uid)
	bucket := s.playerTasks[uid]
	counters := s.taskCounters[uid]
	facts := s.taskProgressFactsLocked(uid)
	var newly []*model.PlayerTaskProgress
	now := config.NowCST()
	// 遍历存档里已有的槽（不是全表 519 行）：只算玩家真的见过的任务，
	// 新任务在下一次 EnsureTask 建槽后由本轮/下一轮重算接上。
	for taskID, t := range bucket {
		if t == nil {
			continue
		}
		if t.State == model.TaskStateClaimed || t.State == TaskStateExpired {
			continue
		}
		taskCfg, ok := cfgMgr.GetTask(taskID)
		if !ok || taskCfg == nil {
			continue
		}
		observed, mapped := taskProgressObserved(taskCfg, counters, facts)
		if !mapped {
			continue
		}
		if pk := taskPeriodKeyForConfig(taskCfg, now); pk != "" {
			if t.Day == "" {
				t.Day = pk
			}
			if base := counters[taskBaselineCounterKey(taskID)]; base > 0 {
				observed -= base
				if observed < 0 {
					observed = 0
				}
			}
		}
		max := t.Max
		if max <= 0 {
			max = taskProgressMaxOf(taskCfg)
			t.Max = max
		}
		cur := observed
		if cur > max {
			cur = max
		}
		if cur < 0 {
			cur = 0
		}
		if cur == t.Cur && (cur < max || t.State == model.TaskStateCanGet) {
			continue
		}
		before := t.State
		t.Cur = cur
		if max > 0 && cur >= max {
			t.Cur = max
			t.State = model.TaskStateCanGet
		} else {
			t.State = model.TaskStateDoing
		}
		t.Time = pb.NextSyncUpdateTimeMS()
		if t.State == model.TaskStateDoing {
			s.markPartialTaskLocked(uid, taskID)
		}
		if t.State == model.TaskStateCanGet && before != model.TaskStateCanGet {
			cp := *t
			newly = append(newly, &cp)
		}
	}
	if agg := s.recomputeFunType30Locked(uid, cfgMgr); len(agg) > 0 {
		newly = append(newly, agg...)
	}
	s.recordNewlyFinishedTasksLocked(uid, newly)
	sort.Slice(newly, func(i, j int) bool { return newly[i].TaskID < newly[j].TaskID })
	return newly
}

// RecomputeTaskProgress 是 recomputeTaskProgressLocked 的持锁包装。
//
// 调用时机：登录推送前（把计数器里累积的历史一次性反映到任务进度上）、
// 领奖前后（确保状态与计数器同源）。
func (s *Store) RecomputeTaskProgress(uid int32) []*model.PlayerTaskProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return nil
	}
	newly := s.recomputeTaskProgressLocked(uid)
	if len(newly) > 0 {
		s.savePlayerLocked(uid)
	}
	return newly
}

// taskProgressObserved 把 funType + 计数器映射成「已观测到的进度值」。
//
// mapped=false 表示这个 funType 没有事件/存量映射（例如 funType=5 积分、
// funType=27 时间窗、funType=30 跨任务聚合由专门逻辑处理），此时保持进度不动，绝不编造。
//
// parameter 语义（从 TaskData_Xls.desc 反推，全 42 个 funType 逐个核对过）：
//   - parameter 末位 = 目标次数（maxSchedule，见 taskProgressMaxOf）；
//   - parameter 首位 = 目标对象 id / 分类 id（funType=6 是 sectionID、
//     funType=15 是 stageID、funType=8 是副本类型 id），对进度计算不参与。
//
// taskProgressFacts 是「存量语义」任务需要的旁路事实，与计数器分开放：
// 计数器是**事件累加**（击杀了多少、强化了几次），facts 是**当前状态快照**
// （现在几级、背包里有几件）。两类不能混：混了就会出现 B-1 那种
// 「用消费量冒充持有量」的伪造进度。
type taskProgressFacts struct {
	playerLevel int32                          // 指挥官等级（funType=4）
	itemHold    map[int32]int32                // 背包持有量（funType=43）
	chapters    map[int32]*model.PlayerChapter // PVE章节/关卡快照（funType=6）
	armorGirls  []*model.ArmorGirl             // 战姬等级/科技层/星级快照（funType=19/31/55/56/63/64）
	goldEquips  int32                          // 含金词条的装备件数（funType=90）
	// t77 新增三个存量事实源（九宫格首组必需，均取自真实存档而非新造计数器）：
	equips      []*model.PlayerEquip // 装备强化等级快照（funType=18）
	loginDays   int32                // 生涯累计登录天数（funType=37）
	pvpExercise int32                // 竞技场演习场次 Wins+Attack（funType=46）
}

func taskProgressObserved(cfg *config.TaskConfig, counters taskCounterSet, facts taskProgressFacts) (int32, bool) {
	if cfg == nil {
		return 0, false
	}
	get := func(key string) int32 {
		if counters == nil {
			return 0
		}
		return counters[key]
	}
	level := facts.playerLevel
	itemHold := facts.itemHold
	goldEquipCount := facts.goldEquips
	itemID := int32(0)
	if len(cfg.Parameter) > 0 {
		itemID = cfg.Parameter[0]
	}
	switch cfg.FunType {
	case 4: // 指挥官等级（desc「指挥官达到N级」）：直接读玩家等级，不是计数器。
		// t35 复审 M-1：原注释声称「见 taskProgressObservedWithLevel」，但该函数
		// 从未存在（grep 只命中注释本身），funType=4 因而永不推进。这里改用
		// 存量事实源 taskPlayerLevel（由 recomputeTaskProgressLocked 传入）。
		if level <= 0 {
			return 0, false
		}
		return level, true
	case 5: // 积分（parameter=[1143, 目标分]）：读钻石消耗累计不符合语义，未映射。
		return 0, false
	case 6: // 章节通关：按参数 sectionID 截止，要求同章可见普通主线关卡全部 Pass。
		if len(cfg.Parameter) < 1 || cfg.Parameter[0] <= 0 {
			return 0, false
		}
		cfgMgr := config.GetConfigManager()
		if cfgMgr == nil {
			return 0, false
		}
		cutoffID := cfg.Parameter[0]
		cutoff, ok := cfgMgr.GetSection(cutoffID)
		if !ok || cutoff == nil || cutoff.Chapter <= 0 || cutoff.SectionType != 1 || cutoff.BranchType != 0 || cutoff.Hide != 0 {
			return 0, false
		}
		chapterID := cutoff.Chapter
		chapter := facts.chapters[chapterID]
		required := 0
		cutoffFound := false
		for _, sectionID := range cfgMgr.GetChapterSectionIDs(chapterID) {
			if sectionID > cutoffID {
				continue
			}
			section, ok := cfgMgr.GetSection(sectionID)
			if !ok || section == nil {
				return 0, false
			}
			if section.Chapter != chapterID || section.SectionType != 1 || section.BranchType != 0 || section.Hide != 0 {
				continue
			}
			required++
			if sectionID == cutoffID {
				cutoffFound = true
			}
			if chapter == nil {
				return 0, true
			}
			progress := chapter.Sections[sectionID]
			if progress == nil || progress.State != model.SectionStatePass {
				return 0, true
			}
		}
		if required == 0 || !cutoffFound {
			return 0, false
		}
		return 1, true
	case 7: // 每日任务：自主行动（完成1次主线关卡）
		return get(TaskCounterBattleWinMain), true
	case 8: // 物资补给 / 目标歼灭 / 资源副本（完成N次数据采集 / 资源副本）
		// t161：funType=8 的四条配表共享同一 funType，只能按 parameter[0] 分族：
		//   103003 [3,1] 物资补给（数据采集） -> data_collect；
		//   103005 [4,1] / 110004 [4,3] 目标歼灭 -> target_annihilate；
		//   111104 [8,2] 资源副本 -> resource_copy。
		// 未知编号必须 fail-closed：回退读 data_collect 会让「目标歼灭」被
		// 数据采集点亮（t35 B-1 同型伪造进度）。
		if len(cfg.Parameter) < 2 || cfg.Parameter[0] <= 0 {
			return 0, false
		}
		switch cfg.Parameter[0] {
		case 3:
			return get(TaskCounterDataCollect), true
		case 4:
			return get(TaskCounterTargetAnnihilate), true
		case 8:
			// t77：同编号在两套表里语义不同，按来源分流（见 TaskConfig.FromNineTask）。
			if cfg.FromNineTask {
				// 九宫格 100019/100029/100039/100049「进行N次捕获猫球」：
				// 捕获猫球 = 猫球玩法（320005/320007 结算），计数器 catball_problem。
				// 不读 resource_copy —— 打资源副本不能算捕获猫球。
				return get(TaskCounterCatBallProblem), true
			}
			return get(TaskCounterResourceCopy), true
		}
		return 0, false
	case 10: // 傀儡压制（任意玩法中消灭N个敌方单位）
		return get(TaskCounterEnemyKill), true
	case 11: // 装备强化（强化任意装备N次）
		return get(TaskCounterEquipIntensify), true
	case 14: // 接下来一直都是我的回合（消耗N点能源）
		return get(TaskCounterEnergySpent), true
	case 15, 16, 17: // 混沌战线/战地钟声/狱火的堡垒：挑战关卡完成数（t67）。
		// 按 Parameter[0] 读分键 section_win:<id>：胜利只推目标族、跨关为 0。
		// 缺参/非正数→(0,false) fail-closed，绝不回退读全局 challenge_stage
		//（旧全局噪声不得冒充对象次数；历史不反推、不清洗）。
		if itemID <= 0 {
			return 0, false
		}
		return get(taskCounterSectionWinKey(itemID)), true
	// ---- t77：九宫格首组必需、但 TaskData 里零行的 funType ----
	// 下面四个 funType（18/31/63/64）在 TaskData_Xls 中**没有任何行**
	// （实测 grep funType==18/31/63/64 全表 0 命中），只出现在
	// NinetaskData_Xls，因此新增分支对既有 519 条主任务零影响。
	case 18: // [强化等级, 件数]：将N件装备强化至该等级
		// 100012 [15,1]「将1件装备强化至+15」/ 100022 [15,3] / 100032 [15,7] / 100042 [15,13]。
		// 存量事实：PlayerEquip.Enhanced（storage/equip_store.go 强化后落盘），
		// 数「当前强化等级 >= parameter[0]」的件数——这是持有量语义，
		// 不是「强化次数」，所以分解掉装备后会回落，符合文案「将N件强化至+15」。
		if len(cfg.Parameter) < 1 || cfg.Parameter[0] <= 0 {
			return 0, false
		}
		var n18 int32
		for _, eq := range facts.equips {
			if eq != nil && eq.Enhanced >= cfg.Parameter[0] {
				n18++
			}
		}
		return n18, true
	case 31: // [战姬TableID, 等级, 件数]：指定战姬强化至N级
		// 100013 [10000043,30,1]「风魔忍强化至30级」/ 100023 [...,40,1] /
		// 100033 [...,50,1] / 100043 [...,60,1]。
		// 与 funType=19「任意战姬 Level 达到 N」区别：31 限定 TableID。
		if len(cfg.Parameter) < 2 || cfg.Parameter[0] <= 0 || cfg.Parameter[1] <= 0 {
			return 0, false
		}
		var n31 int32
		for _, girl := range facts.armorGirls {
			if girl != nil && girl.TableID == cfg.Parameter[0] && girl.Level >= cfg.Parameter[1] {
				n31++
			}
		}
		return n31, true
	case 63: // [战姬TableID, 科技层]：指定战姬科技提升至N层
		// 100017 [10000043,3] / 100027 [...,4] / 100037 [...,5] / 100047 [...,6]。
		// 「科技层」= ArmorGirl.Rank（与 funType=55「AG研究笔记」同一字段、同一判据，
		// storage task_progress.go 的 case 55 已用 girl.Rank）。
		if len(cfg.Parameter) < 2 || cfg.Parameter[0] <= 0 || cfg.Parameter[1] <= 0 {
			return 0, false
		}
		var n63 int32
		for _, girl := range facts.armorGirls {
			if girl != nil && girl.TableID == cfg.Parameter[0] && girl.Rank >= cfg.Parameter[1] {
				n63++
			}
		}
		return n63, true
	case 64: // [战姬TableID, 次数]：指定战姬技能升级N次
		// 100018 [10000043,1]「风魔忍技能升级1次」/ 100028 [...,2] / 100038 / 100048。
		// 存量事实：该战姬 Skills[].Level 相对初始 1 级升了几级（每级=1 次升级，
		// handler/growth.go:606 的 4004 技能升级固定 +1 级），取组内最大值。
		if len(cfg.Parameter) < 2 || cfg.Parameter[0] <= 0 || cfg.Parameter[1] <= 0 {
			return 0, false
		}
		var n64 int32
		for _, girl := range facts.armorGirls {
			if girl == nil || girl.TableID != cfg.Parameter[0] {
				continue
			}
			var ups int32
			for _, sk := range girl.Skills {
				if sk != nil && sk.Level > 1 {
					ups += sk.Level - 1
				}
			}
			if ups > n64 {
				n64 = ups
			}
		}
		return n64, true
	case 45: // 异化回战：服务端无配表归属，未映射（t161/t63），不借全局键推进。
		return 0, false
	case 19: // 战姬训练：统计 Level 达到 parameter[0] 的战姬数量。
		if len(cfg.Parameter) != 2 || cfg.Parameter[0] <= 0 || cfg.Parameter[1] <= 0 {
			return 0, false
		}
		var count int32
		for _, girl := range facts.armorGirls {
			if girl != nil && girl.Level >= cfg.Parameter[0] {
				count++
			}
		}
		return count, true
	case 23: // ARTERY GEAR（N名战姬星级升为M星）
		return get(TaskCounterAgStarUp), true
	case 24: // 幽冥解码（强化N次战姬技能）
		return get(TaskCounterAgSkillUp), true
	case 27: // 每日补给：时间窗任务，由 RefreshDailyTaskWindows 专门处理，不走计数器。
		return 0, false
	case 30: // 完成所有每日任务：需要跨任务聚合，未映射（避免与其他任务互相递归）。
		return 0, false
	case 33: // 战姬秘录（收集N名战姬）
		return get(TaskCounterAgCollect), true
	case 37: // 累计登陆N天（parameter[0] 为目标天数）
		// t77：改读 PassState.LoginDays（storage/pass_new.go:273 PassRecordLoginDay
		// 在真实登录成功后按服务日去重写入的持久化事实）。
		// 旧的 TaskCounterLoginDays 计数器全仓非测试代码零写入 ⇒ 恒为 0，
		// 九宫格 100014「累计登录1天」与主任务 ft37 全部永远不可达。
		days := facts.loginDays
		if days <= 0 {
			days = get(TaskCounterLoginDays)
		}
		if cfg.FromNineTask {
			// 【九宫格的 ft37 参数比主任务偏移 1，按文案反推】
			// 实测四行：100014 [2]→「累计登录1天」、100024 [3]→「2天」、
			// 100034 [4]→「3天」、100044 [5]→「4天」，即描述天数恒 = param-1；
			// 而 TaskData 101067 [5] 的描述就是「累计登陆5天」。
			// 故九宫格口径：门槛 = param[0]-1，达成即 1（maxSchedule 恒 1，见
			// storage.nineTaskMaxSchedule）。两种口径都来自文案，不是臆造。
			if len(cfg.Parameter) < 1 || cfg.Parameter[0] <= 1 {
				return 0, false
			}
			if days >= cfg.Parameter[0]-1 {
				return 1, true
			}
			return 0, true
		}
		if days > 0 {
			return days, true
		}
		return 0, true
	case 41: // 战地报告（按玩法与敌种精确计数，t186）。
		// [1,1] 主线普通、[1,2] 主线 Boss、[4,3] 目标歼灭 Boss；
		// 其它组合（含参数不足、未知编号）一律 fail-closed —— 绝不回退读
		// 旧 enemy_kill 总数，否则「一般敌方单位」会被 Boss 击杀点亮。
		if len(cfg.Parameter) < 2 {
			return 0, false
		}
		var key41 string
		switch {
		case cfg.Parameter[0] == 1 && cfg.Parameter[1] == 1:
			key41 = TaskCounterEnemyKillNormalMain
		case cfg.Parameter[0] == 1 && cfg.Parameter[1] == 2:
			key41 = TaskCounterEnemyKillBossMain
		case cfg.Parameter[0] == 4 && cfg.Parameter[1] == 3:
			key41 = TaskCounterEnemyKillBossCounterfeit
		default:
			return 0, false
		}
		return get(key41), true
	case 43: // 获得一个低级熔铸道具（parameter=[60000171, 1]）。
		// t35 复审 L-1：原实现用 EquipMelt>0 布尔顶替，任何熔铸都会点亮。
		// 改为存量事实：背包里该道具的**持有量**（道具 id 取 parameter 首位）。
		if itemID <= 0 {
			return 0, false
		}
		return itemHold[itemID], true
	case 46: // 每日任务：演习（完成N次演习）
		// t77：TaskCounterExercise 全仓非测试代码零写入（演习玩法未实现），
		// 读它等于读死键 ⇒ 九宫格 100015「进行10次演习」恒为 0。
		// 改读竞技场 PVP 真实场次 Wins+Attack，与 handler/experience.go ft46 同源。
		if facts.pvpExercise > 0 {
			return facts.pvpExercise, true
		}
		return get(TaskCounterExercise), true
	case 47: // 捕获猫球：军备舰收取N次猫球
		return get(TaskCounterHomeCollectCatFactory), true
	case 48, 57: // 数值测量者：补给舰收取N次资源
		return get(TaskCounterHomeCollectResourceShip), true
	case 62: // 每周任务：资源收取（舰队收取N次资源）
		return get(TaskCounterHomeCollect), true
	case 54: // 进行一次战姬升级
		return get(TaskCounterAgLevelUp), true
	case 55: // AG研究笔记：统计科技层 Rank 达到 parameter[0] 的战姬数量。
		if len(cfg.Parameter) != 2 || cfg.Parameter[0] <= 0 || cfg.Parameter[1] <= 0 {
			return 0, false
		}
		var count int32
		for _, girl := range facts.armorGirls {
			if girl != nil && girl.Rank >= cfg.Parameter[0] {
				count++
			}
		}
		return count, true
	case 56: // 阿尔弗斯α/β培养：按指定 TableID 与最低 Star 统计角色数。
		if len(cfg.Parameter) != 3 || cfg.Parameter[0] <= 0 || cfg.Parameter[1] <= 0 || cfg.Parameter[2] <= 0 {
			return 0, false
		}
		var count int32
		for _, girl := range facts.armorGirls {
			if girl != nil && girl.TableID == cfg.Parameter[0] && girl.Star >= cfg.Parameter[1] {
				count++
			}
		}
		return count, true
	case 59: // 每日任务：派遣
		return get(TaskCounterDispatch), true
	case 76: // 打造或升级一次专武
		return get(TaskCounterAgWearEquip), true
	case 78: // 手动进行一次总力战
		return get(TaskCounterWorldBossManual), true
	case 79: // 扫荡一次总力战
		return get(TaskCounterWorldBossSweep), true
	case 80: // 完成总力挑战N次（含手动+扫荡）
		return get(TaskCounterWorldBoss), true
	case 84: // 大巧不工（进行N次装备熔铸）
		return get(TaskCounterEquipMelt), true
	case 88: // 等价交换 / 点铁成金 / 黄金屋（通过熔铸获得含有N条金色词条的装备M件）
		// TaskData_Xls 101312..101325 全 14 行均为 parameter=[N, M]：
		//   - Parameter[0] = N（1/2/3）：熔铸后装备含有的金色词条条数；
		//   - Parameter[1] = M（1..10 / 1..5 / 1..3）：目标装备件数（由 taskProgressMaxOf 取末位 Parameter[len-1]）。
		// 按 Parameter[0] 分档读取对应计数器：
		//   <=1 读 TaskCounterEquipMeltGold（"equip_melt_gold"，兼容老存档）、
		//     2 读 TaskCounterEquipMeltGold2（"equip_melt_gold_2"）、
		//   >=3 读 TaskCounterEquipMeltGold3（"equip_melt_gold_3"）。
		goldTier := int32(1)
		if len(cfg.Parameter) > 0 {
			goldTier = cfg.Parameter[0]
		}
		switch {
		case goldTier >= 3:
			return get(TaskCounterEquipMeltGold3), true
		case goldTier == 2:
			return get(TaskCounterEquipMeltGold2), true
		default:
			return get(TaskCounterEquipMeltGold), true
		}
	case 89: // 真金百炼（分解N件含金色词条的6星装备）。
		// t35 复审 L-1：原实现用未过滤的 EquipDisassemble 顶替，分解任意装备都算。
		// 改为专用计数器：CommitEquipSale 在删除前按「6 星 + 含金词条」逐件判定，
		// 只有命中的装备才累加 TaskCounterEquipDisassembleGold。
		return get(TaskCounterEquipDisassembleGold), true
	case 90: // 金汤之固（拥有N件含金色词条的装备）。
		// t35 复审 B-1（blocker）：原实现 return get(TaskCounterGoldSpent) 把
		// 「金币消耗量」当成「拥有金词条装备件数」—— 玩家随便买东西就能把
		// 「拥有金装备」任务刷到可领，属伪造进度，违反阶段三禁止编造铁律。
		// 现值改为**存量统计**：数背包里 ExtraAttrs 含 Intensify==5（金词条）
		// 的装备件数，由 recomputeTaskProgressLocked 通过 goldEquipCount 传入。
		return goldEquipCount, true
	case 98: // 猫球难题（完成N次）
		// t178 审计 §3 / t179：原实现读 TaskCounterExercise（演习），而演习玩法
		// 服务端未实现、该键在非测试代码中零写入 ⇒ 98 永久 0 进度。改读专用
		// 计数器 catball_problem，只由 320005 权威判胜与 320007 有效券跳过写入。
		return get(TaskCounterCatBallProblem), true
	case 100: // 猫球突破N次
		return get(TaskCounterSuperCatUpStar), true
	case 102: // 远途试炼：完成N次远途试炼（周常 103024）
		return get(TaskCounterRogueClear), true
	case 103: // 远途试炼：在远途试炼中击杀N个敌人（周常 103025）
		return get(TaskCounterRogueEnemyKill), true
	}
	return 0, false
}

// ObserveTaskCountersLocked 从玩家存档的**存量事实**重新推导计数器（调用方持写锁）。
//
// 为什么要「存量推导」：
//   - 计数器是新域，老存档没有它 ⇒ 老玩家登录时全部为 0，任务永远不动；
//   - 但存档里本来就有很多可直接观测的事实：战姬数量、章节通关数、
//     装备件数、指挥官等级；
//   - 因此登录时用这些存量事实**抬升**计数器（只增不减），把历史补齐。
//
// 口径：取 max(现值, 观测值)，绝不回退 —— 否则玩家一旦分解装备就会看到
// 任务进度倒退（而「累计」类任务本就不该倒退）。
func (s *Store) observeTaskCountersLocked(uid int32) bool {
	p := s.players[uid]
	if p == nil {
		return false
	}
	changed := false
	bump := func(key string, value int32) {
		if key == "" || value <= 0 {
			return
		}
		bucket := s.taskCounters[uid]
		if bucket == nil {
			bucket = make(taskCounterSet, 8)
			s.taskCounters[uid] = bucket
		}
		if bucket[key] < value {
			bucket[key] = value
			changed = true
		}
	}
	// 战姬数量（funType=33 战姬秘录）。
	bump(TaskCounterAgCollect, int32(len(s.playerArmorGirls[uid])))
	// 章节通关数（funType=6 命运序曲）：章节下所有 section 都 Pass 的章节数。
	if pve := s.playerPveStates[uid]; pve != nil {
		bump(TaskCounterChapterClear, int32(countClearedChapters(pve)))
	}
	// 指挥官等级（funType=4「指挥官达到N级」直接由等级判定，见 TaskLevelTasks）。
	return changed
}

// countClearedChapters 数出「该章节下所有 section 都已通关」的章节数。
//
// 只看存档里已有记录的章节：没有 section 记录的章节视为未通关，
// 这与客户端 ChapterData 的解锁链一致（没打过的章不可能是「已完成」）。
func countClearedChapters(pve *model.PlayerPveState) int {
	if pve == nil || len(pve.Chapters) == 0 {
		return 0
	}
	n := 0
	for _, ch := range pve.Chapters {
		if ch == nil || len(ch.Sections) == 0 {
			continue
		}
		allPassed := true
		for _, sec := range ch.Sections {
			if sec == nil || sec.State != model.SectionStatePass {
				allPassed = false
				break
			}
		}
		if allPassed {
			n++
		}
	}
	return n
}

// taskFunTypeUniverse 是 taskCounterKeysForFunType 覆盖到的全部 funType。
//
// 与那张 switch 一一对应，必须同步维护；之所以需要它，是因为反向索引
// （taskCounterOwners）只能靠「枚举正向表」来反推，没有别的索引可查。
// 守护用例 TestTaskFunTypeUniverseMatchesCounterMap 会逐条比对两者，
// 任何一侧新增映射而忘记登记都会立刻红灯。
var taskFunTypeUniverse = map[int32]struct{}{
	6: {}, 7: {}, 8: {}, 10: {}, 11: {}, 14: {}, 15: {}, 16: {}, 17: {},
	23: {}, 24: {}, 33: {}, 37: {}, 41: {}, 45: {}, 46: {}, 47: {}, 48: {},
	54: {}, 55: {}, 57: {}, 59: {}, 62: {}, 76: {}, 78: {}, 79: {}, 80: {},
	84: {}, 88: {}, 89: {}, 90: {}, 98: {}, 100: {}, 102: {}, 103: {},
}

// TaskFunTypeUniverseForTest 暴露反向索引的枚举域给 server/tests 做同步守卫。
//
// 存在的理由与 TaskChainHeadsForFunTypeForTest 相同：守护用例必须能与
// 生产侧的口径**逐条比对**，而不是自己再抄一份 funType 清单 —— 抄一份
// 就等于制造第二份真相（O-2 的病根）。
func TaskFunTypeUniverseForTest() []int32 {
	out := make([]int32, 0, len(taskFunTypeUniverse))
	for funType := range taskFunTypeUniverse {
		out = append(out, funType)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// TaskCounterOwnersForTest 暴露反向索引（计数器键 → funType）给测试。
func TaskCounterOwnersForTest(counterKeys []string) map[string][]int32 {
	return taskCounterOwners(counterKeys)
}

// materializeTaskSlotsForObservedCountersLocked 按「存量事实」补齐任务槽（调用方持写锁）。
//
// 【t44 O-1：为什么需要它】
//
//	recomputeTaskProgressLocked 只重算**存档里已有的槽**，槽从哪来原本只有一条路：
//	事件按 funType 走 AdvanceTaskProgressLocked，或 8003 推送时 handler 侧按页签
//	EnsureTaskChain。于是出现「计数器有值、判定逻辑也对，但根本没有槽」的死角：
//	新号分解一件 6 星金词条装备 → CommitEquipSale 记了 equip_disassemble_gold=1、
//	也调了 recomputeTaskProgressLocked，但 funType=89 的链头从未被物化，
//	于是 funType=89 槽数恒为 0，任务在面板上不存在。
//
// 【口径：全部存量，不猜事件】
//
//	只采样两类**必然可以从存档里观测到**的事实，且与 taskProgressObserved 同源：
//	  - 各计数器现值（key → value），经 taskCounterOwners 反查出 funType；
//	  - 指挥官等级（funType=4）、金词条装备件数（funType=90）这类存量事实。
//	不使用**具体** taskProgressFacts，是因为 funType=43 要读 parameter 指定的道具
//	持有量：若在这里用空 itemHold 采样，就会把「背包里没有该道具」误判成
//	「没有观测源」而跳过物化（方向上是假红，但会漏掉一个合法的物化源）。
//
// 【守卫（绝不产生死槽位）】
//  1. taskProgressObserved 必须返回 mapped；funType=6/19/55/56 由章节和战姬快照提供
//     权威数据源，5（积分）、27（时间窗）、30（跨任务聚合）等仍未映射，不应物化死槽。
//  2. taskCounterKeysForFunType 必须非空，或 funType 属于直接快照源 4/6/19/55/56/90；
//     前者是事件计数器声明，后者由玩家等级、章节或战姬存量事实提供权威观察值。
//
// 【惰性契约不破】
//
//	只物化「观测值 > 0」的 funType，不做全表 99 链头物化：新号仍然是 0 槽，
//	8003 一次性下发上百条任务的老问题不会因此复发。
//
// 返回存档是否被改动。
func (s *Store) materializeTaskSlotsForObservedCountersLocked(uid int32) bool {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return false
	}
	if _, found := s.players[uid]; !found {
		return false
	}

	// 1) 事件计数器 → 被喂食的 funType。
	candidates := make(map[int32]struct{}, 16)
	if bucket := s.taskCounters[uid]; bucket != nil {
		for key, value := range bucket {
			if value <= 0 || key == TaskCounterGoldEquipStock {
				// 占位键（见 task_counter_map.go case 90）：它只用于让
				// funType=90 建槽，本身不是任何任务的进度来源，跳过。
				continue
			}
			for _, funType := range taskCounterOwners([]string{key})[key] {
				candidates[funType] = struct{}{}
			}
		}
	}

	// 2) 存量事实 → 直接对应的 funType（与 taskProgressObserved 同源）。
	facts := s.taskProgressFactsLocked(uid)
	if facts.playerLevel > 0 {
		candidates[4] = struct{}{}
	}
	if len(facts.chapters) > 0 {
		candidates[6] = struct{}{}
	}
	if len(facts.armorGirls) > 0 {
		candidates[19] = struct{}{}
		candidates[55] = struct{}{}
		candidates[56] = struct{}{}
	}
	if facts.goldEquips > 0 {
		candidates[90] = struct{}{}
	}
	if facts.pvpExercise > 0 {
		candidates[46] = struct{}{}
	}

	if len(candidates) == 0 {
		return false
	}

	order := make([]int32, 0, len(candidates))
	for funType := range candidates {
		order = append(order, funType)
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })

	changed := false
	for _, funType := range order {
		heads := s.cfgTaskHeadsForFunType(funType)
		if len(heads) == 0 {
			continue
		}
		// 守卫 1：该族必须「真的被推进过」——观测值严格超过出生基线。
		//
		// 【为什么不是「可判定(mapped)」，也不是单纯的 observed > 0】
		// 新号出生即 commander level=1（t5NewStore 建号 level=1），而 funType=4 里
		// 存在 parameter=[1]「指挥官达到 1 级」的任务 111101（max=1）：任何
		// 「该族能判定」或「observed > 0」的阈值都会在**每个新号**上成立，
		// 物化后立刻 CanGet —— 既污染 8006 红点，也让「纯重算不产生新事实」的
		// M-3① 契约（tests/t35_review_fix_test.go
		// TestM3PureRecomputeDoesNotArmSnapshot）当场破功（实测 newly CanGet=1）。
		// 所以判据是 observed > baseline（空计数器 + 中性 facts 下的出生观测值）：
		// 达到基线不算推进，越过了才算。这样物化出来的每个槽都代表真实进度，
		// 惰性契约（不物化全表 99 链）也同时保住。
		if !s.taskFunTypeHasPositiveObservationLocked(uid, cfgMgr, heads, facts) {
			continue
		}
		// 守卫 2：该 funType 必须有既定数据源。
		hasSource := len(taskCounterKeysForFunType(funType)) > 0 || funType == 4 || funType == 6 || funType == 19 || funType == 55 || funType == 56 || funType == 90
		if !hasSource {
			continue
		}
		for _, head := range heads {
			// ensureTaskLocked 对已存在的槽原样返回，所以「是否新增」要自己判：
			// 否则 changed 恒真，每次重算都会白写一次存档。
			if _, exists := s.playerTasks[uid][head]; exists {
				continue
			}
			s.ensureTaskLocked(uid, head)
			changed = true
		}
	}
	return changed
}

// taskFunTypeHasPositiveObservationLocked 判断某 funType 的链头里是否至少有一条
// 「可判定**且观测值严格超过出生基线**」。
//
// 为什么不能用 observed > 0：新号出生就是 commander level=1，funType=4 的
// 111101（parameter=[1]，max=1）在出生时 observed 已经等于 1，>0 恒成立。
// 正确判据是 observed > baseline，baseline = 空计数器 + 中性 facts（无物品、装备、
// 章节、战姬快照）下同一任务观测到的值 —— 即「出生就该有的那一份」。达到基线不算推进，
// 越过了才算真的动过。
//
// 这里用真实 facts（含 itemHold）：「有没有数据源」由守卫 2
// （taskCounterKeysForFunType==nil 且非 4/90 直接跳过）单独负责，两道守卫
// 职责不重叠 —— 否则 funType=43 会因为「背包里暂时没有该道具」而被误判成
// 「没有数据源」。
func (s *Store) taskFunTypeHasPositiveObservationLocked(uid int32, cfgMgr *config.ConfigManager, heads []int32, facts taskProgressFacts) bool {
	counters := s.taskCounters[uid]
	neutral := facts
	neutral.itemHold = nil
	neutral.chapters = nil
	neutral.armorGirls = nil
	neutral.goldEquips = 0
	neutral.pvpExercise = 0
	neutral.loginDays = 0
	for _, id := range heads {
		taskCfg, ok := cfgMgr.GetTask(id)
		if !ok || taskCfg == nil {
			continue
		}
		observed, mapped := taskProgressObserved(taskCfg, counters, facts)
		if !mapped {
			continue
		}
		var baseline int32
		if base, baseMapped := taskProgressObserved(taskCfg, nil, neutral); baseMapped {
			baseline = base
		}
		if observed > baseline {
			return true
		}
	}
	return false
}

// RecomputeAllTaskProgress 是登录推送前的统一入口：
// 跨天/跨周周期重置 + 时间窗 → 存量推导（战姬数/章节数）→ 重算任务进度（含 funType=30）→ 时间窗二次收口。
func (s *Store) RecomputeAllTaskProgress(uid int32) {
	s.RecomputeAllTaskProgressWithNewly(uid)
}

// RecomputeAllTaskProgressWithNewly 是 RecomputeAllTaskProgress 的返回值版，
// 额外返回本轮新达成 TaskStateCanGet 的任务进度拷贝。
func (s *Store) RecomputeAllTaskProgressWithNewly(uid int32) []*model.PlayerTaskProgress {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, found := s.players[uid]; !found {
		return nil
	}
	now := config.NowCST()
	changed := s.refreshDailyTaskWindowsLocked(uid, now)
	if s.observeTaskCountersLocked(uid) {
		changed = true
	}
	newly := s.recomputeTaskProgressLocked(uid)
	if len(newly) > 0 {
		changed = true
	}
	if s.refreshDailyTaskWindowsLocked(uid, now) {
		changed = true
	}
	if changed {
		s.savePlayerLocked(uid)
	}
	return newly
}
