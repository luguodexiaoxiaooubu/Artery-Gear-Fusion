package storage

// ============================================================================
// t12 异化航点（周 BOSS / WeeklyBoss / 客户端 2005 Pve_S2C.weeklyBoss）
//
// 客户端链路（铁律 4 完整边界精读，行号见 client_dump/lua/）：
//   - Data/PveDataManager.lua:169-170 只有 GetStringLength(tostring(msg.weeklyBoss))>0
//     才整块覆盖 PveData.weeklyBoss ⇒ 必须下发完整结构。
//   - UI/UIWeekBoss/UIWeekBossCtrl.lua:76-144 InitData：
//     :83 m_GroupID = weeklyBoss.id；:84 group = WeeklybossgroupData_Xls[id]
//     （:143 读 group.audioId，id 不存在 ⇒ group 为 nil ⇒ 崩）
//     :86-88 chapterlevels 由 waypointLevel[i].id 组装；:265 m_Count = #chapterlevels
//     :140 m_RecommendAGList = recommendAG
//   - 同文件 :376-389 ShowRecoAGGrid 恒刷新 3 格（temp={1,2,3}），
//     :492 每格读 m_RecommendAGList[index].agId ⇒ recommendAG 必须 ≥3 条
//   - 同文件 :570-644 Showchapter：:572 WeeklybossData_Xls[levelId] →
//     :603-606 sectionData = GetWeeklyBossWayPointLevelById(levelId) →
//     BuffstateData_Xls[sectionData.buffId] → ItemshowData_Xls[buffData.buffItemShow]
//     → I18n "weeklyboss_randombuff_type_"..sectionData.buffTarget
//     三处**都无 nil 守卫** ⇒ buffId 必须是 BuffstateData 真实行，buffTarget ∈ {21,22,23}
//   - 同文件 :196-213 ShowMopUpReward :209 读 waypointLevel[1].id ⇒ 必须非空
//   - 同文件 :270-286 扫荡提示链：maxHistoryLevel → WeeklybossData.mopupLevel
//     → group → group.section → 下一组 start（:281-283 无 nil 守卫）
//
// 【与 Spire / DarkArea 的根本区别 —— 本文件最重要的一条约束】
//   周 BOSS 关卡 id（1001-1005 / 11001..15015）与 SpireData_Xls 的塔层 id
//   **完全重叠**（SpireData 也有 1001-1005，battleId=23930101..），且这些 id
//   在 SectionData_Xls 里**没有任何行**（已实测 1001/1002/2005/11001 均 0 命中）。
//   因此「这一场属于哪个玩法」唯一可靠判据是 BattleSession.BattleType
//   （客户端 Common/Utility.lua:27-45 weeklyBoss=10），绝不能靠 sectionID 查表。
//   旧链路里 settleBattleLocked 无条件调 recordSpireClearLocked，
//   GetSpireData(1001) 会命中并把周 BOSS 通关记成热熔裂缝层 —— 这是本任务
//   必须同时修掉的串味缺陷（见 pve_settle.go 的 battleType 分流）。
//
// 配表真源：server/data/config/Weeklyboss*Data_Xls.json
//（由 client_dump/lua/Game/Excel/*_Xls.lua 经 tools/lua_excel_to_json.py 转换，
//  与 Lua 逐行核对一致；加载与索引见 config/weeklyboss_config.go）
// ============================================================================

import (
	"errors"
	"log"
	"math/rand"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/model"
	"server/pb"
)

// weeklyBossBattleType 是客户端 ChoiceSection.type / BattleSession.BattleType
// 里代表「异化航点」的取值。
//
// 真源：client_dump/lua/Common/Utility.lua:27-45 的 BattleType 枚举
// （spire=5 / eventQuest=8 / TimeMain=9 / weeklyBoss=10 / DarkArea=11）。
// 这是把周 BOSS 与 id 重叠的热熔裂缝层区分开的**唯一**依据。
const weeklyBossBattleType int32 = 10

// WeeklyBossBattleType 供 handler 与测试引用。
const WeeklyBossBattleType int32 = weeklyBossBattleType

// 16001（GetMopUpReward）的拒绝原因。
//
// 这些不是「异常」，而是客户端扫荡提示链（UIWeekBossCtrl.lua:270-286）的正常
// 分支：没有可扫荡进度、本关没有扫荡奖池、本周已领过，都必须**拒绝且零发放**。
//
// 【t16 D1】handler 现在真的按原因回**非 Success** 错误码（此前一律回
// Success + 空列表）。客户端对 16001 的非 Success 有两条既有通路：
//   - UIWeekBossCtrl.lua:189-194 OnGetMopUpRewardCallBack 只在 Success 时开
//     面板并 ResetTempWeeklyBossMopUp，非 Success 什么都不做（不会弹空面板）；
//   - DataManager.lua:4403-4413 非 Success 走 ErrorMessageHandler
//     -> NetErrorMsgManager.lua:4-14 ShowErrorMsg -> 弹
//     "Neterrormsg_msg_<code>"（i18n client_dump/lua/Game/Excel/I18nData_Xls.lua:13816-13845）。
//
// 因此这里每个哨兵都对应一个**在 i18n 里真实存在文案**的错误码，映射写在
// handler 侧（server/handler/pve.go:HandleGetMopUpReward），本文件只负责语义。
var (
	// ErrWeeklyBossNoConfig 配表未加载（部署故障）：不下发、不发奖。
	// handler 映射 ErrorEnum_WeeklyBossNotFind(14001)「数据异常，请重启游戏」。
	ErrWeeklyBossNoConfig = errors.New("weeklyboss: 配表未加载")
	// ErrWeeklyBossNoProgress 玩家没有周进度结构（尚未打任何一关）：无可扫荡。
	// handler 映射 14001（同上：对玩家就是「数据异常」）。
	ErrWeeklyBossNoProgress = errors.New("weeklyboss: 无本周进度")
	// ErrWeeklyBossNothingToMopup 历史最高关 <= 0（本周一关都没通）：无可扫荡。
	// handler 映射 14001。
	ErrWeeklyBossNothingToMopup = errors.New("weeklyboss: 本周未通关任何关，无可扫荡")
	// ErrWeeklyBossMopupClaimed 该关的扫荡奖励本周已领过（防重复发放）。
	// handler 映射 ErrorEnum_GetRepeat(11000)「奖励已领取」。
	ErrWeeklyBossMopupClaimed = errors.New("weeklyboss: 本周扫荡奖励已领取")
	// ErrWeeklyBossNoMopupPool 历史最高关没有配 mopupReward 池。
	//
	// 【t16 D2：不要把「缺池」说成「不能扫荡」】mopupReward 是**配表事实**：
	// 全表只有 group1-10 的末关（1005/2005/…/10005，池 6881101..6881110）配了
	// 奖池，group11-15 的 50 个关卡 id（11001..15015）一个都没配。所以这一组
	// 本周打到任何进度都拿不到扫荡奖励 —— 是「该组没配奖池」，不是玩法禁止。
	// handler 映射 ErrorEnum_NoReward(13003)「该等级没有奖励」。
	ErrWeeklyBossNoMopupPool = errors.New("weeklyboss: 该关没有扫荡奖池（配表未配 mopupReward）")
)

// weeklyBossWeekBoundaryHour 是周重置的**业务小时**：周一 05:00（服务器本地时区）。
//
// 为什么不是 00:00：weeklyBossNextResetUnix 与 handler 的 nextWeeklyResetUnix
// （server/handler/pve.go:537-546，t244 起）都把周刷新点定在周一 05:00，
// 客户端 UICopyMainCtrl 也按 05:00 倒计时。
const weeklyBossWeekBoundaryHour = 5

// weeklyBossWeekKey 把时刻折算成「周标识」（年*100 + ISO 周序号）。
//
// 【t16 D3：周界必须与刷新点同一口径】
// ISOWeek 的换周点是周一 00:00，而本玩法的刷新点是周一 05:00。若直接用
// t.ISOWeek()，每周一会有一段 5 小时窗口处于「周标识已换新、Time 仍指向
// 本周一 05:00（已过）」的撕裂状态：ensureWeeklyBossLocked 会在这 5 小时里
// 把进度当成跨周清空，而客户端倒计时又认为本周还没结束。
// 这里先把时刻**回拨 5 小时**再取 ISOWeek，等价于「以周一 05:00 为换周边界」，
// 与 weeklyBossNextResetUnix 完全对齐。
//
// 已知边界（都是取模轮换策略的固有性质，如实标注、不做「修正」以免更假）：
//   - 跨公历年：ISO 年第 1 周可能落在公历 12 月末（如 2027-01-01 仍属 2026-W53）。
//     回拨 5 小时后取 ISOWeek 结果仍是**同一业务周**，所以跨年那一周不会像
//     直接用公历年那样跳格；year 取的是 ISO 周年，weekKey 仍连续。
//   - 第 53 周：ISO 六年里有年份含 53 周（2026 年含），weekKey=202653 参与取模
//     不越界，只是轮转多占一格。
//   - 时区：全部用服务器本地时区（now.Location()），跨时区部署时周界随时区平移。
func weeklyBossWeekKey(t time.Time) int32 {
	shifted := t.In(config.CSTLocation()).Add(-time.Duration(weeklyBossWeekBoundaryHour) * time.Hour)
	year, week := shifted.ISOWeek()
	return int32(year)*100 + int32(week)
}

// WeeklyBossWeekKeyFor 是 weeklyBossWeekKey 的导出镜像，仅供测试与排障断言
// 「某个时刻属于哪个业务周」（不改任何状态）。
func WeeklyBossWeekKeyFor(t time.Time) int32 { return weeklyBossWeekKey(t) }

// WeeklyBossNextResetFor 是 weeklyBossNextResetUnix 的导出镜像，仅供测试断言
// 周界与刷新点同源（同样不改状态）。
func WeeklyBossNextResetFor(t time.Time) int64 { return weeklyBossNextResetUnix(t) }

// weeklyBossNextResetUnix 返回下一次周重置时刻（下周一 05:00，与 handler 的
// nextWeeklyResetUnix 同口径，见 server/handler/pve.go:507-516）。
//
// 2005 的 Time 必须是**未来的**重置时刻，不能是 0，也不能是过去值：
// 客户端 UICopyMainCtrl.lua:186/288 用 Now() >= time 判定「该刷新了」，
// 0 会让它每秒重发一次 2005（t244 实测每秒弹「通讯中…」）；
// 发过去值同样会立刻触发一次重刷。
func weeklyBossNextResetUnix(now time.Time) int64 {
	loc := config.CSTLocation()
	now = now.In(loc)
	next := time.Date(now.Year(), now.Month(), now.Day(), 5, 0, 0, 0, loc)
	// time.Weekday 周日=0，故 (Weekday+6)%7 得到「距本周一的天数」。
	next = next.AddDate(0, 0, -((int(now.Weekday()) + 6) % 7))
	if !next.After(now) {
		next = next.AddDate(0, 0, 7)
	}
	return next.Unix()
}

// weeklyBossGroupEnv 是「本周用哪一组」的显式配置入口（环境变量名）。
//
// 【为什么需要它】WeeklybossgroupData_Xls 有 15 组，但**哪一周开哪一组是运营
// 排期**，工作区里没有任何周次表（captures/ 目录不存在，docs/ 与 PROGRESS.md
// 也无运营周依据，已实测）。因此默认的取模轮换只能算「临时策略」，不是原版
// 逻辑。运营要按真实排期上线时，用这个环境变量直接钉组，无需改代码重编译：
//
//	AGF_WEEKLYBOSS_GROUP=11   （取 WeeklybossgroupData_Xls 的真实组号 1..15）
//
// 取值非法/该组不存在时**不静默忽略**：写一条 ERROR 级日志并按临时策略继续，
// 避免运维配错却以为生效了。
const weeklyBossGroupEnv = "AGF_WEEKLYBOSS_GROUP"

// weeklyBossConfiguredGroup 读取显式配置的组号；未配置返回 0。
func weeklyBossConfiguredGroup(cfg *config.ConfigManager) int32 {
	raw := strings.TrimSpace(os.Getenv(weeklyBossGroupEnv))
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		log.Printf("[WEEKLYBOSS] ERROR %s=%q 不是整数，忽略并按临时轮换策略推导组号", weeklyBossGroupEnv, raw)
		return 0
	}
	gid := int32(v)
	if _, ok := cfg.GetWeeklyBossGroup(gid); !ok {
		log.Printf("[WEEKLYBOSS] ERROR %s=%d 不在 WeeklybossgroupData_Xls 中（合法组号见配表），忽略并按临时轮换策略推导", weeklyBossGroupEnv, gid)
		return 0
	}
	return gid
}

// firstWeeklyBossGroup 返回档位阶梯的第 1 组（= 每周重开的起点）。
//
// 口径 B 下「档位回第 1 组」就是回到 WeeklybossgroupData_Xls 升序的第一个
// 真实组号（正常为 1）。0 表示配表缺失，调用方必须回空骨架而不是发假组号
// （客户端 :84 用组号查表，查不到即 nil，:143 直接崩）。
func firstWeeklyBossGroup(cfg *config.ConfigManager) int32 {
	if cfg == nil {
		return 0
	}
	ids := cfg.WeeklyBossGroupIDs()
	if len(ids) == 0 {
		return 0
	}
	return ids[0]
}

// weeklyBossLevelRank 返回关卡在 15 组×5 关阶梯中的顺序 (group, stageIdx, ok)。
// 仅对存在于 WeeklybossData_Xls 的关卡返回 ok=true。
func weeklyBossLevelRank(cfg *config.ConfigManager, levelID int32) (int32, int32, bool) {
	if cfg == nil || levelID <= 0 {
		return 0, 0, false
	}
	lv, ok := cfg.GetWeeklyBossLevel(levelID)
	if !ok || lv == nil {
		return 0, 0, false
	}
	levels := cfg.WeeklyBossLevelsOfGroup(lv.Group)
	for i, lid := range levels {
		if lid == levelID {
			return lv.Group, int32(i), true
		}
	}
	// 兜底：group11-15 的备选变体行（11011..15015）不在 group.leves 中，按 code("1".."5") 定序。
	if codeIdx, err := strconv.Atoi(strings.TrimSpace(lv.Code)); err == nil && codeIdx > 0 {
		return lv.Group, int32(codeIdx - 1), true
	}
	return lv.Group, levelID % 10, true
}

// weeklyBossIsHigherLevel 判断 candidate 的阶梯位置是否严格高于 current。
func weeklyBossIsHigherLevel(cfg *config.ConfigManager, candidate, current int32) bool {
	cg, cs, cok := weeklyBossLevelRank(cfg, candidate)
	if !cok {
		return false
	}
	eg, es, eok := weeklyBossLevelRank(cfg, current)
	if !eok {
		return true
	}
	if cg != eg {
		return cg > eg
	}
	return cs > es
}

// weeklyBossHighestLevelFromSlice 返回切片中阶梯位置最高的合法关卡 ID；无合法关返回 0。
func weeklyBossHighestLevelFromSlice(cfg *config.ConfigManager, levels []int32) int32 {
	best := int32(0)
	for _, id := range levels {
		if weeklyBossIsHigherLevel(cfg, id, best) {
			best = id
		}
	}
	return best
}

// weeklyBossSweepPlan 描述一次跨周自动扫荡的权威推导结果。
type weeklyBossSweepPlan struct {
	MopupLevel    int32   // WeeklybossData_Xls[maxHistory].mopupLevel（>0 表示触发自动扫荡，如 1005..13005）
	TargetGroupID int32   // 自动扫荡后本周起始挑战航点组（如 mopupLevel=1005 -> 2，13005 -> 14）
	SweptGroups   []int32 // 本周已被自动扫荡完成的航点组（升序，如 1..1 / 1..13）
	SweptLevels   []int32 // 本周已被自动扫荡完成的全部关卡 ID（按组与 leves 顺序）
}

// weeklyBossSweepPlanForMopupLevel 根据扫荡目标关 ID（如 1005..10005 / 11005 / 13005）
// 推导自动扫荡覆盖的组、关卡以及本周起始挑战组。
//
// 客户端与配表依据：
//   - UIWeekBossCtrl.lua:270-286：mopupLevel==-1 -> 1001；mopupLevel==13005 -> 14001；
//     其余 -> WeeklybossgroupData[WeeklybossData[mopupLevel].group].section -> .start
//   - I18n WeeklyBoss_Sweep_Relevant_Description（I18nData_Xls_2.lua:5810）：
//     通关 13-5 前自动扫荡到历史最高进度的上一个航点第 1 关；通关 13-5 后自动扫荡到航点 14-1。
func weeklyBossSweepPlanForMopupLevel(cfg *config.ConfigManager, mopupLevel int32) weeklyBossSweepPlan {
	firstGid := firstWeeklyBossGroup(cfg)
	plan := weeklyBossSweepPlan{TargetGroupID: firstGid}
	if cfg == nil || mopupLevel <= 0 {
		return plan
	}
	mRow, ok := cfg.GetWeeklyBossLevel(mopupLevel)
	if !ok || mRow == nil {
		return plan
	}
	sweptMaxGroup := mRow.Group
	mGrp, gok := cfg.GetWeeklyBossGroup(sweptMaxGroup)
	if !gok || mGrp == nil {
		return plan
	}
	targetGroup := mGrp.Section
	if mopupLevel == 13005 {
		if lv14001, ok14 := cfg.GetWeeklyBossLevel(14001); ok14 && lv14001 != nil && lv14001.Group > 0 {
			targetGroup = lv14001.Group
		}
	}
	if _, tok := cfg.GetWeeklyBossGroup(targetGroup); !tok {
		targetGroup = sweptMaxGroup
	}
	groupIDs := cfg.WeeklyBossGroupIDs()
	sweptGroups := make([]int32, 0, len(groupIDs))
	sweptLevels := make([]int32, 0, len(groupIDs)*5)
	for _, gid := range groupIDs {
		if gid <= sweptMaxGroup {
			sweptGroups = append(sweptGroups, gid)
			sweptLevels = append(sweptLevels, cfg.WeeklyBossLevelsOfGroup(gid)...)
		}
	}
	if len(sweptGroups) == 0 || len(sweptLevels) == 0 {
		return plan
	}
	return weeklyBossSweepPlan{
		MopupLevel:    mopupLevel,
		TargetGroupID: targetGroup,
		SweptGroups:   sweptGroups,
		SweptLevels:   sweptLevels,
	}
}

// weeklyBossAutoSweepPlan 按历史最高通关关推导跨周自动扫荡方案。
func weeklyBossAutoSweepPlan(cfg *config.ConfigManager, maxHistory int32) weeklyBossSweepPlan {
	firstGid := firstWeeklyBossGroup(cfg)
	plan := weeklyBossSweepPlan{TargetGroupID: firstGid}
	if cfg == nil || maxHistory <= 0 {
		return plan
	}
	lv, ok := cfg.GetWeeklyBossLevel(maxHistory)
	if !ok || lv == nil || lv.MopupLevel <= 0 {
		return plan
	}
	return weeklyBossSweepPlanForMopupLevel(cfg, lv.MopupLevel)
}

// ensureWeeklyBossLocked 补齐/滚动周 BOSS 进度结构并在真实跨周时执行自动扫荡。
//
// 返回是否发生改动（调用方据此决定落盘）。
// 规则：
//   - 老存档幂等迁移：先从既有 ClearLevels 回填永久历史最高关 MaxHistoryLevel（绝不丢失跨周前进度）。
//   - 真实跨周（周一 05:00 CST，prevWeek != 0）：
//     1) 历史最高关满足扫荡条件（WeeklybossData[MaxHistoryLevel].mopupLevel > 0，即至少通关 2-5）：
//     自动将已扫荡航点组（1..sweptMaxGroup）写入本周 ClearLevels，起始档位推进到目标航点组
//     （如 2-5 -> 2-1，13-5 及以上 -> 14-1），并置 PendingMopupLevel = mopupLevel 待 16001 领奖。
//     2) 历史最高关未达扫荡条件（未通关或 1-1..2-4，mopupLevel == -1）：
//     清空本周 ClearLevels，档位回第 1 组（0/75），PendingMopupLevel = 0。
func (s *Store) ensureWeeklyBossLocked(pve *model.PlayerPveState, now int64) bool {
	if pve == nil {
		return false
	}
	cfg := config.GetConfigManager()
	weekKey := weeklyBossWeekKey(time.Unix(now, 0))
	firstGid := firstWeeklyBossGroup(cfg)
	if firstGid == 0 {
		return false
	}
	changed := false
	if pve.WeeklyBoss == nil {
		// 新号：本周尚未开始，档位=第 1 组、无通关、无需播报刷新提示。
		// RefreshNoticeWeek 直接对齐本周键 ⇒ 新号永远不会误弹「本周进度已刷新」。
		pve.WeeklyBoss = &model.PlayerWeeklyBoss{
			WeekIndex:         weekKey,
			GroupID:           firstGid,
			ClearLevels:       []int32{},
			ClearedAt:         map[int32]int64{},
			RefreshNoticeWeek: weekKey,
			UpdatedAt:         now,
		}
		return true
	}
	wb := pve.WeeklyBoss
	// 老存档幂等迁移：必须在跨周清 ClearLevels 之前回填 MaxHistoryLevel，
	// 这样跨周前尚未升级的老存档在首次登录触发跨周时也能正常触发自动扫荡。
	if best := weeklyBossHighestLevelFromSlice(cfg, wb.ClearLevels); weeklyBossIsHigherLevel(cfg, best, wb.MaxHistoryLevel) {
		wb.MaxHistoryLevel = best
		changed = true
	}
	if wb.WeekIndex != weekKey {
		prevWeek := wb.WeekIndex
		wb.WeekIndex = weekKey
		wb.MopupClaimed = []int32{}
		wb.PendingMopupLevel = 0
		plan := weeklyBossAutoSweepPlan(cfg, wb.MaxHistoryLevel)
		if prevWeek != 0 && plan.MopupLevel > 0 {
			// 真实跨周且历史最高进度达到自动扫荡门槛：直接置好已扫荡关卡与起始组，并挂起 16001 领奖资格。
			wb.ClearLevels = cloneInt32Slice(plan.SweptLevels)
			wb.ClearedAt = make(map[int32]int64, len(plan.SweptLevels))
			for _, lid := range plan.SweptLevels {
				wb.ClearedAt[lid] = now
			}
			wb.PendingMopupLevel = plan.MopupLevel
			if configured := weeklyBossConfiguredGroup(cfg); configured != 0 {
				wb.GroupID = configured
			} else {
				wb.GroupID = plan.TargetGroupID
			}
			wb.RefreshNoticeWeek = prevWeek
			log.Printf("[WEEKLYBOSS] 跨周重置并自动扫荡 uid=%d week %d -> %d：maxHistory=%d mopupLevel=%d 扫荡组=%v(%d关) 起始组=%d，待 16001 领奖",
				pve.UID, prevWeek, weekKey, wb.MaxHistoryLevel, plan.MopupLevel, plan.SweptGroups, len(plan.SweptLevels), wb.GroupID)
		} else {
			// 历史进度不足（未通关或 <=2-4，mopupLevel=-1）或旧档首次补齐：本周从 0/75 第 1 组开始。
			wb.ClearLevels = []int32{}
			wb.ClearedAt = map[int32]int64{}
			if configured := weeklyBossConfiguredGroup(cfg); configured != 0 {
				wb.GroupID = configured
			} else {
				wb.GroupID = firstGid
			}
			if prevWeek != 0 {
				wb.RefreshNoticeWeek = prevWeek
				log.Printf("[WEEKLYBOSS] 跨周重置(无自动扫荡) uid=%d week %d -> %d：maxHistory=%d 未达扫荡门槛，清本周进度并回第 1 组 group=%d",
					pve.UID, prevWeek, weekKey, wb.MaxHistoryLevel, wb.GroupID)
			} else {
				wb.RefreshNoticeWeek = weekKey
				log.Printf("[WEEKLYBOSS] 旧档初始化 uid=%d week=%d：静默对齐，不播报刷新提示 group=%d",
					pve.UID, weekKey, wb.GroupID)
			}
		}
		wb.UpdatedAt = now
		changed = true
	}
	// 防御性清理：若 PendingMopupLevel 已记入本周 MopupClaimed 或配表无效，归零。
	if wb.PendingMopupLevel > 0 {
		alreadyClaimed := false
		for _, claimed := range wb.MopupClaimed {
			if claimed == wb.PendingMopupLevel {
				alreadyClaimed = true
				break
			}
		}
		if alreadyClaimed || weeklyBossSweepPlanForMopupLevel(cfg, wb.PendingMopupLevel).MopupLevel == 0 {
			wb.PendingMopupLevel = 0
			changed = true
		}
	}
	// 同步 GroupID：显式配置 AGF_WEEKLYBOSS_GROUP 优先；否则与本周真实通关阶梯位置同源。
	if configured := weeklyBossConfiguredGroup(cfg); configured != 0 {
		if wb.GroupID != configured {
			wb.GroupID = configured
			changed = true
		}
	} else {
		clearedSet := make(map[int32]struct{}, len(wb.ClearLevels))
		for _, id := range wb.ClearLevels {
			clearedSet[id] = struct{}{}
		}
		if ladderGroup, _, _ := weeklyBossLadderPos(cfg, cfg.WeeklyBossGroupIDs(), int32(len(clearedSet))); ladderGroup != 0 {
			if wb.GroupID != ladderGroup {
				wb.GroupID = ladderGroup
				changed = true
			}
		} else if wb.GroupID == 0 {
			wb.GroupID = firstGid
			changed = true
		}
	}
	// 旧档缺 RefreshNoticeWeek（字段为 0）⇒ 视为「从未播报」，静默对齐到
	// 本周键，**不**弹提示。绝不能把 0 当成「实际发生了跨周」。
	if wb.RefreshNoticeWeek == 0 {
		wb.RefreshNoticeWeek = weekKey
		changed = true
	}
	if wb.ClearLevels == nil {
		wb.ClearLevels = []int32{}
		changed = true
	}
	if wb.ClearedAt == nil {
		wb.ClearedAt = map[int32]int64{}
		changed = true
	}
	if wb.UpdatedAt == 0 {
		wb.UpdatedAt = now
		changed = true
	}
	return changed
}

// recordWeeklyBossClearWithStatusLocked 记账并返回：
//   - valid：关卡是否存在于 WeeklybossData_Xls；
//   - firstClear：本周是否首次通关该关（重复通关为 false，按 Help_content_100802 desc4 不重复发奖）；
//   - completedGroup：若本次首通恰好补齐所在航点全部关卡，返回该航点组（每周每组至多触发一次）。
func (s *Store) recordWeeklyBossClearWithStatusLocked(pve *model.PlayerPveState, sectionID int32, now int64) (valid bool, firstClear bool, completedGroup *config.WeeklyBossGroupConfig) {
	if pve == nil || sectionID == 0 {
		return false, false, nil
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false, false, nil
	}
	lv, ok := cfg.GetWeeklyBossLevel(sectionID)
	if !ok || lv == nil {
		return false, false, nil
	}
	s.ensureWeeklyBossLocked(pve, now)
	wb := pve.WeeklyBoss
	if wb == nil {
		return false, false, nil
	}
	alreadyCleared := false
	for _, id := range wb.ClearLevels {
		if id == sectionID {
			alreadyCleared = true
			break
		}
	}
	wb.ClearLevels = appendUniqueInt32(wb.ClearLevels, sectionID)
	if weeklyBossIsHigherLevel(cfg, sectionID, wb.MaxHistoryLevel) {
		wb.MaxHistoryLevel = sectionID
	}
	if wb.ClearedAt == nil {
		wb.ClearedAt = map[int32]int64{}
	}
	if !alreadyCleared {
		wb.ClearedAt[sectionID] = now
	}
	if configured := weeklyBossConfiguredGroup(cfg); configured != 0 {
		wb.GroupID = configured
	} else {
		clearedSet := make(map[int32]struct{}, len(wb.ClearLevels))
		for _, id := range wb.ClearLevels {
			clearedSet[id] = struct{}{}
		}
		if ladderGroup, _, _ := weeklyBossLadderPos(cfg, cfg.WeeklyBossGroupIDs(), int32(len(clearedSet))); ladderGroup != 0 {
			wb.GroupID = ladderGroup
		}
	}
	wb.UpdatedAt = now
	if alreadyCleared {
		return true, false, nil
	}
	// 检查本次首通是否恰好完成了所在航点的全部关卡（leves）。
	// 由于 alreadyCleared==false 且 sectionID 属于该组 leves，全通状态本周至多由 false 转为 true 一次。
	if grp, gok := cfg.GetWeeklyBossGroup(lv.Group); gok && grp != nil && len(grp.Leves) > 0 {
		inGroup := false
		for _, lid := range grp.Leves {
			if lid == sectionID {
				inGroup = true
				break
			}
		}
		if inGroup {
			clearedSet := make(map[int32]bool, len(wb.ClearLevels))
			for _, id := range wb.ClearLevels {
				clearedSet[id] = true
			}
			allCleared := true
			for _, lid := range grp.Leves {
				if !clearedSet[lid] {
					allCleared = false
					break
				}
			}
			if allCleared {
				completedGroup = grp
			}
		}
	}
	return true, true, completedGroup
}

// weeklyBossLadderPos 把「累计通关进度」折算成客户端 UI 要的
// (展示组号 id, 本组已通关数 clearInGroup)。
//
// 【为什么必须由进度反推，而不是让组号决定进度 —— t4 根因】
// 客户端两处公式完全一致：
//
//	UICopyMainCtrl.lua:990  curNum = (WeeklyBossdata().id - 1) * 5 + clearNum
//	UIWeekBossCtrl.lua:100  curNum = (WeeklyBossdata().id - 1) * 5 + clearNum
//
// 分母恒为 WeeklybossgroupData 行数*5 = 15*5 = 75（:984-986 / :991）。
// 所以 id 是**阶梯档位**而不是「本周抽到哪一组」：id=N 等价于「前 N-1 组
// 共 (N-1)*5 关都已被跨过」。旧实现用 weekKey%15 决定 id，玩家的
// cleared 却是 0，两者一拼就是凭空的 50/75（实测 uid=100004：
// group=11 cleared=0 => (11-1)*5+0 = 50）。这里让 id 从真实进度反推，
// 分子才等于玩家真正打过的关数。
//
// 规则（与客户端 UIWeekBossCtrl.lua:525-559 的「组内逐关解锁」一致）：
//
//	cleared  = 本组已通数 (0..5)；满 5 关即进入下一组。
//	ladderIdx= cleared/5 组偏移，id = 从 1 起数的第 (偏移+1) 个真实组号。
//	累计已通关总数 frontier 供 BuildWeeklyBoss 与日志使用。
//
// 边界：进度打满最后一组时收敛到末组满格（保持 75/75，不越界成不存在的
// 组号 —— 客户端 :84 查不到 group 会 nil 崩，:143 直接索引）。
func weeklyBossLadderPos(cfg *config.ConfigManager, groupIDs []int32, cleared int32) (groupID int32, clearInGroup int32, frontier int32) {
	if cfg == nil || len(groupIDs) == 0 {
		return 0, 0, 0
	}
	total := int32(len(groupIDs)) * 5
	if cleared < 0 {
		cleared = 0
	}
	if cleared > total {
		cleared = total
	}
	frontier = cleared
	idx := cleared / 5
	if idx >= int32(len(groupIDs)) {
		idx = int32(len(groupIDs)) - 1
	}
	groupID = groupIDs[idx]
	clearInGroup = cleared - idx*5
	if clearInGroup > 5 {
		clearInGroup = 5
	}
	return groupID, clearInGroup, frontier
}

// weeklyBossMaxHistoryLevel 返回下发给客户端的 maxHistoryLevel（客户端 GetWeeklyBossMaxHistoryLevel）。
//
// 语义：玩家跨周累计的历史最高已通关关卡 ID（无历史通关则 -1，客户端缺省值）。
// 客户端 UIWeekBossCtrl.lua:270-286 用它算「下周自动扫荡到 X」提示，:209 + UIGetRewardsCtrl.lua:404
// 用它展示「您历史最高进度为 %s，本次自动为您扫荡至 %s」，且 :274 无 nil 守卫，
// 因此只能返回存在于 WeeklybossData_Xls 的真实关卡 ID 或 -1。
func weeklyBossMaxHistoryLevel(cfg *config.ConfigManager, wb *model.PlayerWeeklyBoss) int32 {
	if cfg == nil || wb == nil {
		return -1
	}
	best := wb.MaxHistoryLevel
	if bestFromClear := weeklyBossHighestLevelFromSlice(cfg, wb.ClearLevels); weeklyBossIsHigherLevel(cfg, bestFromClear, best) {
		best = bestFromClear
	}
	if best <= 0 {
		return -1
	}
	if _, ok := cfg.GetWeeklyBossLevel(best); !ok {
		return -1
	}
	return best
}

// weeklyBossMopupFlag 推导 2005/2006 的 weeklyBoss.mopup 字段。
//
// 客户端两处消费点：
//   - UIWeekBossCtrl.lua:258-261：mopup > 0 时进入页面立刻 SendMsgGetMopUpReward（16001）；
//   - UICopyMainCtrl.lua:993：unlock and GetWeeklyBossMopUp() > 1 时点亮副本大厅红点。
//
// 因此有待领跨周自动扫荡时必须下发扫荡目标关 ID（1005..10005 / 11005 / 13005，均 > 1），
// 无待领或已领过时下发 0。
func weeklyBossMopupFlag(cfg *config.ConfigManager, wb *model.PlayerWeeklyBoss) int32 {
	if cfg == nil || wb == nil || wb.PendingMopupLevel <= 0 {
		return 0
	}
	for _, claimed := range wb.MopupClaimed {
		if claimed == wb.PendingMopupLevel {
			return 0
		}
	}
	plan := weeklyBossSweepPlanForMopupLevel(cfg, wb.PendingMopupLevel)
	if plan.MopupLevel <= 0 {
		return 0
	}
	return plan.MopupLevel
}

// BuildWeeklyBoss 组装 2005 的 weeklyBoss。
//
// 只下发本周一个组（WeeklybossgroupData_Xls 的 id）、该组 leves 顺序的关卡
// （waypointLevel：id/clear 全量诚实地反映存档），外加 ≥3 条推荐战姬。
//
// 配表缺失时回「空骨架」而不是发明关卡：id=0 会让客户端 :84 查表得到 nil
// 并在 :143 崩，因此骨架里连 id 都不填 0 —— 直接回 nil 更安全
// （调用方按「无数据」处理，客户端保留上一份 weeklyBoss 不覆盖）。
func (s *Store) BuildWeeklyBoss(uid int32) *pb.WeeklyBoss {
	return s.buildWeeklyBoss(uid, true)
}

// BuildWeeklyBossView 组合同源的 weeklyBoss 只读视图（供 2006 PvePush 使用）。
//
// 与 BuildWeeklyBoss 的唯一差别：
//   - 不消费 weekRefresh 播报标记（视图恒发 0）。2006 是状态同步通道，
//     不能顺手把「本周刷新提示」记成已播报，否则玩家永远收不到那次提示；
//   - 不写存档（无 saveLocked），不打 2005 的汇总日志。
//
// 仍会跑 ensureWeeklyBossLocked 的同周对齐/跨周清理，内存视图与 2005 完全
// 一致；持久化只发生在真正的落盘点（结算/2005 播报），与 2005 行为相同。
func (s *Store) BuildWeeklyBossView(uid int32) *pb.WeeklyBoss {
	return s.buildWeeklyBoss(uid, false)
}

// buildWeeklyBoss 是 BuildWeeklyBoss / BuildWeeklyBossView 的共同主体。
// consumeRefreshNotice=true 表示本次回包就是 2005（唯一携带周刷新播报的通道）。
func (s *Store) buildWeeklyBoss(uid int32, consumeRefreshNotice bool) *pb.WeeklyBoss {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg := config.GetConfigManager()
	if cfg == nil {
		log.Printf("[WEEKLYBOSS] 配置未加载：2005 weeklyBoss 不下发")
		return nil
	}
	now := time.Now().Unix()
	state := s.playerPveStates[uid]
	if state == nil {
		state = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = state
	}
	ensureChanged := s.ensureWeeklyBossLocked(state, now)
	wb := state.WeeklyBoss
	if wb == nil {
		log.Printf("[WEEKLYBOSS] uid=%d 无周进度结构：2005 weeklyBoss 不下发", uid)
		return nil
	}
	clearedSet := make(map[int32]bool, len(wb.ClearLevels))
	for _, id := range wb.ClearLevels {
		clearedSet[id] = true
	}

	groupIDs := cfg.WeeklyBossGroupIDs()
	frontier := int32(len(clearedSet))
	gid := wb.GroupID
	groupSource := "按本周通关/自动扫荡进度推导"
	if configured := weeklyBossConfiguredGroup(cfg); configured != 0 {
		gid = configured
		groupSource = "显式配置 " + weeklyBossGroupEnv
	} else if ladderGroup, _, _ := weeklyBossLadderPos(cfg, groupIDs, frontier); ladderGroup != 0 {
		gid = ladderGroup
	}
	if gid == 0 && len(groupIDs) > 0 {
		gid = groupIDs[0]
	}
	levels := cfg.WeeklyBossLevelsOfGroup(gid)
	if gid == 0 || len(levels) == 0 {
		log.Printf("[WEEKLYBOSS] 配表缺失：group=%d levels=%d，2005 weeklyBoss 不下发", gid, len(levels))
		return nil
	}

	waypoints := make([]*pb.WaypointLevel, 0, len(levels))
	clearedCount := 0
	factorMissing := 0
	for _, levelID := range levels {
		clear := clearedSet[levelID]
		if clear {
			clearedCount++
		}
		wp, ok := buildWeeklyBossWaypoint(cfg, levelID, clear, wb.WeekIndex)
		if !ok {
			factorMissing++
		}
		waypoints = append(waypoints, wp)
	}
	if factorMissing > 0 {
		// 只记一次：异化因子配表缺失时客户端 Showchapter :603-606 会 nil 崩，
		// 这是部署故障而不是玩家行为，必须让它显眼。
		log.Printf("[WEEKLYBOSS] uid=%d 有 %d 关无法确定异化因子（buffId 未注入）：客户端 :603-606 可能 nil 索引",
			uid, factorMissing)
	}

	maxHistory := weeklyBossMaxHistoryLevel(cfg, wb)
	mopup := weeklyBossMopupFlag(cfg, wb)

	// 【weekRefresh 一次性播报（t9）】
	// 只有「本周还没播报过」才置 1。是否播报由 RefreshNoticeWeek（业务周键）
	// 与当前周键比较决定，与 RefreshTime 无关（后者是 Unix 秒，语义不同）。
	// 关键：置 1 之后**必须真的把这份回包发出去**才算播报成功，所以标记
	// wb.RefreshNoticeWeek 的写入放在下面「确认 out 非 nil 之后」，绝不在
	// 构造期就记账——否则配表缺失等提前 return 会让客户端永远收不到 1，
	// 服务端却以为已经播报过。
	weekKey := weeklyBossWeekKey(time.Unix(now, 0))
	weekRefresh := int32(0)
	if consumeRefreshNotice && wb.RefreshNoticeWeek != weekKey {
		weekRefresh = 1
	}

	out := &pb.WeeklyBoss{
		WaypointLevel:   waypoints,
		Id:              proto.Int32(gid),
		Time:            proto.Int32(int32(weeklyBossNextResetUnix(time.Now()))),
		Mopup:           proto.Int32(mopup),
		RecommendAG:     s.buildWeeklyBossRecommendAGLocked(cfg, gid),
		WeekRefresh:     proto.Int32(weekRefresh),
		MaxHistoryLevel: proto.Int32(maxHistory),
	}

	// 走到这里说明回包已完整构造，本次 2005 **一定会**把结果发出去：
	// 若本次触发了跨周重置/自动扫荡、老档迁移或一次性刷新播报，立刻落盘，
	// 确保进程重启前已扫荡进度与待领 PendingMopupLevel 持久化不丢失。
	if consumeRefreshNotice && (weekRefresh == 1 || ensureChanged) {
		if weekRefresh == 1 {
			wb.RefreshNoticeWeek = weekKey
		}
		wb.UpdatedAt = now
		s.savePlayerLocked(uid)
	}

	// 组号来源必须写进日志：运维看日志就能分辨当前跑的是哪一种，不用猜。
	// t4 起默认来源是「按累计通关进度推导」，同时打印累计进度与 UI 分子，
	// 让「界面上的 N/75」可以直接对账：
	//   uiNum = (group-1)*5 + clearedInGroup，分母恒为 len(groupIDs)*5。
	clearedInGroup := 0
	for _, levelID := range levels {
		if clearedSet[levelID] {
			clearedInGroup++
		}
	}
	uiNum := (gid-1)*5 + int32(clearedInGroup)
	// 只读视图（2006）不打这条汇总日志：它会在每次状态同步里各打一遍，
	// 把真正代表「玩家打开副本界面」的 2005 记录淹掉。
	if consumeRefreshNotice {
		log.Printf("[WEEKLYBOSS] 2005 weeklyBoss uid=%d group=%d levels=%d cleared=%d frontier=%d uiNum=%d/%d maxHistory=%d mopup=%d recommend=%d week=%d 来源=%s",
			uid, gid, len(waypoints), clearedCount, frontier, uiNum, int32(len(groupIDs))*5,
			maxHistory, mopup, len(out.RecommendAG), wb.WeekIndex, groupSource)
	}
	return out
}

// buildWeeklyBossRecommendAGLocked 组装推荐战姬列表。
//
// 客户端 :376-389 ShowRecoAGGrid 恒刷新 3 格、:492 逐格读 recommendAG[index].agId
// ⇒ 少于 3 条必崩（nil 索引）。因此这里保证**至少 3 条**，且 agId 全部取自
// WeeklybossrecommendData_Xls.recoAG 的真实战姬 TableID（不发明 id）。
// 组号→推荐组的映射同样没有配表真源，按组号对推荐组数取模确定性选取。
//
// 注意：服务端 pb 的 RecommendAG 只有 id 字段（无 agId/buffId），
// 客户端要的是 agId。字段号 1 在两边的语义不同，这里必须走
// pb 的 unknown-field 注入（见 weeklyboss_wire.go），不能直接填 Id。
func (s *Store) buildWeeklyBossRecommendAGLocked(cfg *config.ConfigManager, groupID int32) []*pb.RecommendAG {
	recIDs := cfg.WeeklyBossRecommendIDs()
	if len(recIDs) == 0 {
		return nil
	}
	idx := int(groupID) % len(recIDs)
	if idx < 0 {
		idx += len(recIDs)
	}
	row, ok := cfg.GetWeeklyBossRecommend(recIDs[idx])
	if !ok || row == nil || len(row.RecoAG) == 0 {
		return nil
	}
	// 取前 3 个真实战姬 id（客户端只展示 3 格）。
	picked := row.RecoAG
	if len(picked) > 3 {
		picked = picked[:3]
	}
	// buffId：WeeklybossrecommendData_Xls.buff 首项（实测 id1/2/3 =
	// 50900164/5/6，均在 BuffseverData_Xls，prop=atk propVal=300 ⇒ 显示 30%）。
	// 客户端 :496-497 用它算 WeekUp 百分比，缺字段同样 nil 崩。
	buffID := int32(0)
	if len(row.Buff) > 0 {
		buffID = row.Buff[0]
	}
	out := make([]*pb.RecommendAG, 0, len(picked))
	for _, agID := range picked {
		if agID <= 0 {
			continue
		}
		out = append(out, buildWeeklyBossRecommendAG(agID, buffID))
	}
	if len(out) < 3 {
		log.Printf("[WEEKLYBOSS] 推荐战姬不足 3 条（组=%d 取到 %d 条）：客户端 ShowRecoAGGrid 恒渲染 3 格，可能 nil 索引",
			groupID, len(out))
	}
	return out
}

// ---------------------------------------------------------------------------
// t12：异化航点的结算分支
// ---------------------------------------------------------------------------

// settleWeeklyBossLocked 处理一场异化航点战斗的结算（battleType=10 专用）。
//
// 【为什么必须独立成支 —— 不能复用主线/塔层链路】
//
//	WeeklybossData_Xls 的关卡 id（1001-1005 / 11001-15005）：
//	  1) 与 SpireData_Xls 的塔层 id **完全重叠**（1001-1005 两边都有），
//	     走 recordSpireClearLocked 会把周 BOSS 通关记成热熔裂缝层；
//	  2) 在 SectionData_Xls / MapData_Xls / SectionStarData_Xls 里**没有行**
//	     （已实测 1001/1002/2005/11001 均 0 命中），主线那套
//	     「建 PlayerSection + 判星 + 解锁下一关 + 章节重算」全部无源可依，
//	     硬走只会在 Chapters[30010001] 里塞进假关卡（污染主线第一章面板，
//	     且客户端 ChapterSectionDataManager 会把它当主线关渲染）。
//	因此 battleType==10 时一律走本分支：只记周 BOSS 进度 + 周 BOSS 掉落，
//	**不碰**章节/Galaxy 星位/解锁链，也**不扣体力**（enterCost 实测
//	ItemcostData[66207001].moneyCost=[{1009,0}]，即 0 消耗）。
//
// Caller must hold s.mu。不落盘（由 settleBattleLocked 的统一出口落盘）。
func (s *Store) settleWeeklyBossLocked(uid, sectionID int32, isWin bool) (*model.PlayerChapter, []*pb.Reward, []int32, []*pb.AgExp, *SettleGrantDetail, error) {
	pve := s.playerPveStates[uid]
	if pve == nil {
		pve = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = pve
	}
	now := time.Now().Unix()
	cfg := config.GetConfigManager()

	// 章节视图：周 BOSS 不属于任何章节，但 2003 回包必须能过
	// buildSettleChapters（它拿 nil 会回 nil，客户端遍历空表即无改动）。
	// 这里给主线第一章的**只读视图**，让回包保持非空且绝不写入假关卡。
	var chapter *model.PlayerChapter
	if pve.Chapters != nil {
		chapter = pve.Chapters[30010001]
	}

	granted := &SettleGrantDetail{}
	var rewards []*pb.Reward
	var agExpList []*pb.AgExp

	if !isWin {
		// 失败：零发放、零进度（与主线同口径：失败不消耗、不推进）。
		log.Printf("[WEEKLYBOSS] 2003 周BOSS结算失败 uid=%d level=%d：零发放零进度", uid, sectionID)
		return chapter, rewards, nil, agExpList, granted, nil
	}

	valid, firstClear, completedGroup := s.recordWeeklyBossClearWithStatusLocked(pve, sectionID, now)
	if !valid {
		// 配表没有这一关：不记假进度。仍返回成功骨架（客户端已打完，
		// 服务端不认账时不能回错误码把玩家卡在结算面板）。
		log.Printf("[WEEKLYBOSS] 2003 周BOSS关卡 %d 不在 WeeklybossData 配表：不记账、零掉落 uid=%d", sectionID, uid)
		return chapter, rewards, nil, agExpList, granted, nil
	}

	if firstClear {
		lv, _ := cfg.GetWeeklyBossLevel(sectionID)
		drops := s.weeklyBossSettleDropsLocked(uid, sectionID, lv, cfg, newDropRand())
		if completedGroup != nil && len(completedGroup.PointRewardID) > 0 {
			// Help_content_100802 desc4: 完成航点全部关卡获得额外航点奖励（每周每航点仅一次）。
			// UIWeekBossCtrl.lua:102-112 展示 WeeklybossgroupData_Xls.pointRewardId。
			for _, ra := range completedGroup.PointRewardID {
				itemID64, err := strconv.ParseInt(strings.TrimSpace(ra.ItemID), 10, 32)
				if err != nil || itemID64 <= 0 || ra.Num <= 0 {
					continue
				}
				itemID := int32(itemID64)
				if exists, loaded := cfg.HasItemShow(itemID); loaded && !exists {
					log.Printf("[WEEKLYBOSS] uid=%d group=%d pointReward id=%d 无 Itemshow 行：已跳过", uid, completedGroup.ID, itemID)
					continue
				}
				drops.rewards = append(drops.rewards, &pb.Reward{
					DefId: proto.Int32(itemID),
					Count: proto.Int32(ra.Num),
					Type:  proto.Int32(2),
				})
				drops.itemIDs = append(drops.itemIDs, &pb.Reward{
					DefId: proto.Int32(itemID),
					Count: proto.Int32(ra.Num),
				})
			}
			log.Printf("[WEEKLYBOSS] 2003 航点 %d 全通发放额外 pointRewardId uid=%d level=%d count=%d",
				completedGroup.ID, uid, sectionID, len(completedGroup.PointRewardID))
		}
		s.GrantDropsIntoDetailLocked(uid, granted, drops.itemIDs, newDropRand())
		granted.Equips = append(granted.Equips, drops.newEquips...)
		granted.ArmorGirls = append(granted.ArmorGirls, drops.newAGs...)
		rewards = append(rewards, drops.rewards...)
	} else {
		log.Printf("[WEEKLYBOSS] 2003 周BOSS关卡 %d 本周已通关：重复通关零奖励 uid=%d", sectionID, uid)
	}

	// 战姬经验：真源是 SectionData_Xls.girlExp，而周 BOSS 关卡不在该表 ⇒
	// 配表口径即「不发经验」。这里显式查一次并记录，避免被误读为遗漏。
	if cfg != nil {
		if sec, ok := cfg.GetSection(sectionID); !ok || sec == nil || sec.GirlExp <= 0 {
			log.Printf("[WEEKLYBOSS] 2003 周BOSS关卡 %d 无 SectionData 经验定义：战姬/指挥官经验均零发放", sectionID)
		}
	}

	// 任务事件：周 BOSS 胜利同样算一次 battle_win（客户端任务面板会推进）。
	facts := BattleTaskFacts{
		SectionID:  sectionID,
		IsWin:      true,
		EnemyKills: enemyKillsLocked(s, uid),
		BossKills:  bossKillsLocked(s, uid),
		FirstPass:  firstClear,
	}
	for _, ev := range TaskEventsForBattle(facts) {
		s.recordTaskEventLocked(uid, ev.Key, ev.Delta)
	}
	s.recomputeTaskProgressLocked(uid)

	wb := pve.WeeklyBoss
	cleared := 0
	if wb != nil {
		cleared = len(wb.ClearLevels)
	}

	log.Printf("[WEEKLYBOSS] 2003 周BOSS结算成功 uid=%d level=%d rewards=%d 本周已通=%d",
		uid, sectionID, len(rewards), cleared)
	return chapter, rewards, nil, agExpList, granted, nil
}

// BuildWeeklyBossMopupRewards 计算并原子发放 16001 异化航点跨周自动扫荡奖励。
//
// 客户端与配表依据：
//   - UIWeekBossCtrl.lua:257-261：进入页面时 mopup > 0 自动发 16001；
//   - UIWeekBossCtrl.lua:196-213 + UIGetRewardsCtrl.lua:399-412：
//     展示「您历史最高进度为 <maxHistoryLevel>，本次自动为您扫荡至 <waypointLevel[1].id>，并获得以下通关奖励」；
//   - UISectionRewardListCtrl.lua:117-134：((weeklyBoss.id-1)*5+clearNum)/5 >= index 即标「已领取」，
//     故被自动扫荡跳过的航点组（1..sweptMaxGroup）的关卡基础奖励与组全通奖励（WeeklybossgroupData.pointRewardId）
//     必须一并汇总发放，与玩家手动逐关打通该范围的总收益严格一致：
//     1) 关卡奖励：mopupLevel 自身配了 WeeklybossData.mopupReward（1005..10005 -> 池 6881101..6881110，
//     数值严格等于 1..N 组逐关 serverRewardid 之和）时直接读该池；group11-13（11005/13005）
//     mopupReward 列为空时，按被扫荡的每一关的 WeeklybossData.serverRewardid 逐关汇总。
//     2) 航点全通额外奖励：按 WeeklybossgroupData_Xls[g].pointRewardId 逐组汇总（含资金、钻石、异化样本、猫球/道具）。
//
// 所有拒绝分支都在清除 PendingMopupLevel / 写 MopupClaimed / saveLocked 之前，拒绝不消耗状态。
func (s *Store) BuildWeeklyBossMopupRewards(uid int32) ([]*pb.Reward, *SettleGrantDetail, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	cfg := config.GetConfigManager()
	if cfg == nil {
		return nil, nil, ErrWeeklyBossNoConfig
	}
	now := time.Now().Unix()
	state := s.playerPveStates[uid]
	if state == nil {
		state = s.initDefaultPveState(uid)
		s.playerPveStates[uid] = state
	}
	s.ensureWeeklyBossLocked(state, now)
	wb := state.WeeklyBoss
	if wb == nil {
		return nil, nil, ErrWeeklyBossNoProgress
	}
	targetMopup := wb.PendingMopupLevel
	if targetMopup <= 0 {
		if len(wb.MopupClaimed) > 0 {
			return nil, nil, ErrWeeklyBossMopupClaimed
		}
		return nil, nil, ErrWeeklyBossNothingToMopup
	}
	for _, claimed := range wb.MopupClaimed {
		if claimed == targetMopup {
			wb.PendingMopupLevel = 0
			return nil, nil, ErrWeeklyBossMopupClaimed
		}
	}
	plan := weeklyBossSweepPlanForMopupLevel(cfg, targetMopup)
	if plan.MopupLevel <= 0 || len(plan.SweptGroups) == 0 {
		return nil, nil, ErrWeeklyBossNoMopupPool
	}

	rnd := newDropRand()
	order := make([]int32, 0, 12)
	totals := make(map[int32]int32, 12)
	addReward := func(itemID, count int32) {
		if itemID <= 0 || count <= 0 {
			return
		}
		if exists, loaded := cfg.HasItemShow(itemID); loaded && !exists {
			log.Printf("[WEEKLYBOSS] uid=%d mopup id=%d 无 Itemshow 行：客户端无法渲染，已跳过", uid, itemID)
			return
		}
		if _, seen := totals[itemID]; !seen {
			order = append(order, itemID)
		}
		totals[itemID] += count
	}
	collectPools := func(poolIDs []int32) {
		for _, poolID := range poolIDs {
			if poolID <= 0 {
				continue
			}
			if fixedRows, isFixed := cfg.FixedRewardPoolRows(poolID); isFixed {
				for _, row := range fixedRows {
					if row != nil {
						addReward(row.RewardID, row.RewardValue)
					}
				}
				continue
			}
			row, rok := cfg.RollRewardPool(poolID, rnd)
			if !rok || row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
				log.Printf("[WEEKLYBOSS] uid=%d mopup 池 %d 空奖行/无权重：跳过", uid, poolID)
				continue
			}
			addReward(row.RewardID, row.RewardValue)
		}
	}

	// 1. 扫荡关卡基础奖励：1..10 组优先读 mopupReward 池（6881101..6881110），
	//    11..13 组（mopupReward 列为空）按被扫荡关卡的 serverRewardid 逐关汇总。
	if mLv, ok := cfg.GetWeeklyBossLevel(plan.MopupLevel); ok && mLv != nil && len(mLv.MopupReward) > 0 {
		collectPools(mLv.MopupReward)
	} else {
		for _, levelID := range plan.SweptLevels {
			if slv, sok := cfg.GetWeeklyBossLevel(levelID); sok && slv != nil {
				collectPools(slv.ServerRewardID)
			}
		}
	}

	// 2. 扫荡跨越航点组的额外全通奖励（WeeklybossgroupData_Xls.pointRewardId），
	//    与手动全通该航点时 settleWeeklyBossLocked 的发奖真源严格一致。
	for _, gid := range plan.SweptGroups {
		grp, gok := cfg.GetWeeklyBossGroup(gid)
		if !gok || grp == nil {
			continue
		}
		for _, ra := range grp.PointRewardID {
			itemID64, err := strconv.ParseInt(strings.TrimSpace(ra.ItemID), 10, 32)
			if err != nil || itemID64 <= 0 || ra.Num <= 0 {
				continue
			}
			addReward(int32(itemID64), ra.Num)
		}
	}

	if len(order) == 0 {
		return nil, nil, ErrWeeklyBossNoMopupPool
	}
	drops := settleDrops{
		rewards: make([]*pb.Reward, 0, len(order)),
		itemIDs: make([]*pb.Reward, 0, len(order)),
	}
	for _, itemID := range order {
		cnt := totals[itemID]
		if cnt <= 0 {
			continue
		}
		drops.rewards = append(drops.rewards, &pb.Reward{
			DefId: proto.Int32(itemID),
			Count: proto.Int32(cnt),
			Type:  proto.Int32(rewardTypeOf(itemID)),
		})
		drops.itemIDs = append(drops.itemIDs, &pb.Reward{
			DefId: proto.Int32(itemID),
			Count: proto.Int32(cnt),
		})
	}
	if len(drops.itemIDs) == 0 {
		return nil, nil, ErrWeeklyBossNoMopupPool
	}

	granted := &SettleGrantDetail{}
	s.GrantDropsIntoDetailLocked(uid, granted, drops.itemIDs, rnd)
	wb.PendingMopupLevel = 0
	wb.MopupClaimed = appendUniqueInt32(wb.MopupClaimed, targetMopup)
	wb.UpdatedAt = now
	s.savePlayerLocked(uid)

	log.Printf("[WEEKLYBOSS] 16001 跨周自动扫荡领奖 uid=%d maxHistory=%d mopupLevel=%d 扫荡组=%v 奖励=%d 项",
		uid, wb.MaxHistoryLevel, targetMopup, plan.SweptGroups, len(drops.rewards))
	return drops.rewards, granted, nil
}

// weeklyBossSettleDropsLocked 生成一次周 BOSS 关卡通关掉落。
//
// 真源：WeeklybossData_Xls.serverRewardid（每关是 [组专属池 68801xx, 770041]
// 或仅 [770041]）。RewardpoolData_Xls 中 type==2 为固定全发池（rewardId==0 为
// 策划模板空槽而非空奖概率），优先走 cfg.FixedRewardPoolRows 全量发放有效行
// （保证 x001..x004 必掉 1072×10、x005 必掉 1072×10 + 1001×2000）；非固定池
// 走 RollRewardPool 加权单抽。
//
// 2003 结算回包 Reward.Type 口径（UIBattleSettlementCtrl.lua:2139-2156, 2402-2433）：
// 1=首次通关、3=目标奖励、2=普通掉落；对 1001 金币仅 Type=2 会累加进 GlodFont
// 文本（Type=1/3 会被塞进道具格并触发 +1500 兜底），故普通通关掉落统一填 2。
// Caller must hold s.mu (write)。
func (s *Store) weeklyBossSettleDropsLocked(uid, levelID int32, lv *config.WeeklyBossLevelConfig, cfg *config.ConfigManager, rnd *rand.Rand) settleDrops {
	out := settleDrops{}
	if cfg == nil || lv == nil {
		return out
	}
	appendSettleRow := func(row *config.RewardPoolConfig) {
		if row == nil || row.RewardID <= 0 || row.RewardValue <= 0 {
			return
		}
		if exists, loaded := cfg.HasItemShow(row.RewardID); loaded && !exists {
			log.Printf("[WEEKLYBOSS] uid=%d level=%d id=%d 无 Itemshow 行：客户端无法渲染，已跳过", uid, levelID, row.RewardID)
			return
		}
		out.rewards = append(out.rewards, &pb.Reward{
			DefId: proto.Int32(row.RewardID),
			Count: proto.Int32(row.RewardValue),
			Type:  proto.Int32(2),
		})
		out.itemIDs = append(out.itemIDs, &pb.Reward{
			DefId: proto.Int32(row.RewardID),
			Count: proto.Int32(row.RewardValue),
		})
	}
	for _, poolID := range lv.ServerRewardID {
		if poolID <= 0 {
			continue
		}
		if fixedRows, isFixed := cfg.FixedRewardPoolRows(poolID); isFixed {
			for _, row := range fixedRows {
				appendSettleRow(row)
			}
			continue
		}
		// 诊断必须精确到「配表到底缺了哪一环」：区分缺池、权重全 0 与抽中空奖行。
		rows := cfg.RewardPoolRows(poolID)
		if len(rows) == 0 {
			log.Printf("[WEEKLYBOSS] uid=%d level=%d 掉落池 %d 不在 RewardpoolData_Xls（配表缺池）：本次无掉落", uid, levelID, poolID)
			continue
		}
		var weightSum int64
		for _, prow := range rows {
			if prow != nil && prow.Weight > 0 {
				weightSum += int64(prow.Weight)
			}
		}
		if weightSum <= 0 {
			log.Printf("[WEEKLYBOSS] uid=%d level=%d 掉落池 %d 有 %d 行但权重全为 0（配表异常）：本次无掉落", uid, levelID, poolID, len(rows))
			continue
		}
		row, ok := cfg.RollRewardPool(poolID, rnd)
		if !ok || row == nil {
			log.Printf("[WEEKLYBOSS] uid=%d level=%d 掉落池 %d 权重合计 %d 但抽取未命中（异常，请排查）：本次无掉落", uid, levelID, poolID, weightSum)
			continue
		}
		if row.RewardID <= 0 || row.RewardValue <= 0 {
			log.Printf("[WEEKLYBOSS] uid=%d level=%d 命中掉落池 %d 的空奖行 id=%d weight=%d（该池 %d 行、权重合计 %d）：按配表本次无掉落",
				uid, levelID, poolID, row.ID, row.Weight, len(rows), weightSum)
			continue
		}
		appendSettleRow(row)
	}
	return out
}
