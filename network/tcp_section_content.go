package network

import (
	"fmt"
	"log"
	"strconv"
	"time"

	"google.golang.org/protobuf/proto"

	"server/combat"
	"server/config"
	"server/game"
	"server/pb"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载进图内容与 battleId 解析（序章/伪境/试用/配表布局）。

// ---------------------------------------------------------------------------
// P1：非序章关卡进图内容（CmdID 6001 EnterSection）与事件化 battleId（CmdID 6004）
// ---------------------------------------------------------------------------

// battleTypeMain 是 EnumBattle.main（主线）的数值。客户端 Utility.lua:15-59 定义：
// prologue=0, main=1, maze=2, material=3, counterfeit=4, spire=5, arena=6, trail=7 …
// 这里用本地常量而不是 pb 枚举，是为了避免 pb 包里没有对应导出的编译风险；
// 数值与客户端 EnumBattle.main 必须保持一致（回归测试 test 断言）。
const battleTypeMain int32 = 1
const battleTypeMaze int32 = 2

// t5 日常作战：EnumBattle.spire(5) 与 EnumBattle.Catball(19)。
// 真源 client_dump/lua/Common/Utility.lua:15-56。塔层进战沿用 2002 时由
// 客户端自己带 type=5；猫球的 320004 请求体里没有 type 字段，必须由服务端
// 在 CreateBattleSession 时写死 19，6001 才会把 info.type=19 下发，客户端
// MapDataControl.MapType() 才会把结算改投 320005 而不是 2003
// （client_dump/lua/Common/Utility.lua:14745-14781）。
const (
	battleTypeSpire   int32 = 5
	battleTypeCatball int32 = 19
	// battleTypeMaterial = EnumBattle.material（数据采集 / 觉醒材料本，3）。
	// 真源 client_dump/lua/Common/Utility.lua:15-59：material=3、counterfeit=4。
	// 【为什么必须显式定义】MaterialData_Xls[10110]（热熔第 11 阶段，battleId=23920110）
	// 与 CounterfeitcopiesData_Xls[10110]（人马讨伐 10，battleId=23910110）**同号**，
	// 只按 sectionID 查表必然先命中目标歼灭，把数据采集关当成讨伐关下发。
	battleTypeMaterial int32 = 3
	// battleTypeCounterfeit = EnumBattle.counterfeit（t86；真源见本文件注释与 client_dump/lua/Common/Utility.lua:15）。
	battleTypeCounterfeit int32 = 4
	// battleTypeTrail = EnumBattle.trail（真源 client_dump/lua/Common/Utility.lua）。
	// 战姬试用（图鉴→选择模拟战斗）：2002 type=7，sectionId=CustommadebattleData 行号 1..8，
	// squadId=CustommadeagData 主键。试用战斗不写 pve_states/章节/掉落/支援解锁（2003 短路）。
	battleTypeTrail int32 = 7
	// battleTypeTimeMain = EnumBattle.TimeMain（限时/常驻活动主线关）。
	// 客户端 DataManager.lua:2654-2661 与 :2704-2705 强依赖 EnterSection_S2C.type1/type2/type3，
	// type2==0 时 TimeevntsubData_Xls.GetExcelData(0).type 直接 nil 崩溃，战斗加载卡死在 32%。
	battleTypeTimeMain int32 = 9
	// battleTypeWeeklyBoss = EnumBattle.weeklyBoss（异化航点 / 周 BOSS）。
	// 真源 client_dump/lua/Common/Utility.lua:27-45（weeklyBoss=10），与
	// storage.WeeklyBossBattleType 同值（storage 侧另有注释说明它是区分周 BOSS
	// 与 id 重叠的 SpireData 塔层的唯一依据）。
	battleTypeWeeklyBoss int32 = 10
	// battleTypeRogue = EnumBattle.Rogue（远途试炼 / 肉鸽）。
	battleTypeRogue int32 = 20
	// battleTypeArena = EnumBattle.arena（演习 / 竞技场，6）。
	// 关卡 sectionId 为客户端传入的 m_Data.uid（机器人/NPC 为负值 -robotID，
	// 玩家防守镜像为正值 uid），优先取生效演习赛季 ArenaseasonData_Xls.arenaBattle
	// （缺失/0 时回退默认 BattleData[23999999]），绝不能撞 DarkareaData 1..8 或回退序章。
	battleTypeArena int32 = 6
	// arenaBattleID 是演习默认/兜底 BattleData_Xls 主键（SystemconfigData[99900188]=23999999）。
	arenaBattleID int32 = 23999999
	// battleTypeGuildBoss = EnumBattle.GuildBoss（公会 Boss / 同盟推演正式讨伐，12）。
	// 关卡 sectionId 为 GuildbosssectionData 的真实 id（当前 241..244），
	// 战斗 id 必须取 GuildBossSection.BossGroupID（当前 30000035..38），
	// 绝不能落到 MapData/序章兜底。
	battleTypeGuildBoss int32 = 12
	// battleTypeGuildBossSimulate = EnumBattle.GuildBossSimulate（公会 Boss 模拟作战，13）。
	// 与 12 共用 GuildBossSection 关卡配置，但不扣次数、不改血池与追击锁。
	battleTypeGuildBossSimulate int32 = 13
	// battleTypeGuildGvg = EnumBattle.GuildGvg（公会战 GVG，15）。
	battleTypeGuildGvg int32 = 15
)

// resolveTimeMainEnterTypes 为 EnumBattle.TimeMain(9) 补齐 EnterSection_S2C 的 type1/type2/type3。
// 优先保留 2002 ChoiceSection 传入值；任一项缺失时按全活动子玩法（ContinuousH / Fashion / NOContinuous /
// ContinuousV / Boss / TicketBoss）反查 (eventID, subID, groupOrChapterID)，并回落 SectionData -> TimeeventchapterData。
func resolveTimeMainEnterTypes(sectionID, type1, type2, type3 int32) (int32, int32, int32) {
	cfg := config.GetConfigManager()
	if cfg == nil {
		return type1, type2, type3
	}
	return cfg.ResolveActivitySectionTypes(sectionID, type1, type2, type3)
}

// weeklyBossSectionContent 按 WeeklybossData_Xls 生成周 BOSS 进图内容（t16）。
//
// 【为什么必须有这条分支】WeeklybossData 的 100 个 levelId 里，1001-1005 这 5 个
// 同时存在于 SpireData_Xls（塔层），其余 95 个（11001..15015）不在任何
// MapData/SectionData/SpireData/EventquestData/... 表里。旧 buildSectionContent
// 的塔层分支在前，于是：
//   - 1001-1005 会拿**塔层** battleId（1001 -> 23930101）和塔层 scene 造内容，
//     客户端却按 WeeklybossData 的 scene/battleId 进图（26970001 / 8019，
//     见 MapDataControl.lua:689-691、MapPreLoadControl.lua:559-561）⇒ 战斗 id 错，
//     且 2003 判胜比对的是 weekly.battleId=26970001，账本永远对不上 ⇒ 必然判负。
//   - 其余 95 关落不到任何分支 ⇒ 回退序章布局（curXY=101、序章两场战斗）。
//
// 判据：会话/进图玩法类型 battleType==10（客户端 UIBattleSettlementCtrl.lua:4615
// 把 mapData.mapType 原样作为 ChoiceSection.type 上报，2002 存进 BattleSession）。
// **不能只靠 sectionID 查表** —— 1001-1005 与塔层同号，查表一定串味。
func weeklyBossSectionContent(sectionID int32, bType int32) (sectionContent, bool) {
	if bType != battleTypeWeeklyBoss {
		return sectionContent{}, false
	}
	cfgMgr := config.GetConfigManager()
	wlv, ok := cfgMgr.GetWeeklyBossLevel(sectionID)
	if !ok || wlv == nil || wlv.BattleID <= 0 {
		return sectionContent{}, false
	}
	allWawe := int32(1)
	if b, ok2 := cfgMgr.GetBattle(wlv.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
		allWawe = int32(len(b.EnemyWave))
	}
	log.Printf("[TCP] EnterSection content from WeeklybossData: section=%d group=%d scene=%s battleId=%d allWawe=%d",
		sectionID, wlv.Group, wlv.Scene, wlv.BattleID, allWawe)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        allWawe,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(wlv.BattleID)),
		fromConfig:     true,
	}, true
}

// catballSectionContent 按 CatballproblemData_Xls 生成猫球难题（battleType=19）进图内容。
//
// 猫球关卡 id=1..3 与 DarkareaData_Xls 1..8 同号，不能走无类型上下文的 buildSectionContent，
// 否则 GetDarkArea 会先命中并返回暗区 battleId=28810001..28810003。
func catballSectionContent(sectionID int32) (sectionContent, bool) {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return sectionContent{}, false
	}
	cb, ok := cfgMgr.GetCatballProblem(sectionID)
	if !ok || cb == nil || cb.BattleID <= 0 {
		return sectionContent{}, false
	}
	allWawe := int32(1)
	if b, ok2 := cfgMgr.GetBattle(cb.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
		allWawe = int32(len(b.EnemyWave))
	}
	log.Printf("[TCP] EnterSection content from CatballproblemData: section=%d battleId=%d allWawe=%d",
		sectionID, cb.BattleID, allWawe)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        allWawe,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(cb.BattleID)),
		fromConfig:     true,
	}, true
}

// guildBossSectionContent 按 GuildBossSection 生成公会 Boss（battleType=12）
// 进图内容（Batch 6B Wave1）。
//
// 关键点：GuildbosssectionData 的 241..244 不在 MapData/SectionData 中。旧
// 6001 对 bType=12 落 default -> buildSectionContent 找不到 MapData 行 -> 回退
// 序章布局，客户端场景虽然按 GuildbosssectionData.mapId 进了 8137，但敌人是
// 序章怪。这里直接用 GuildBossSection.BossGroupID 作为 6001 Info.battleId，
// 6013 的 NewCombatEngineFromSquad 会按 BattleData 装出真实 Boss（29000008..11）。
//
// 非法 section（表里没有 / BossGroupID 缺失 / BattleData 缺失）必须 fail-closed，
// 由调用方回 5017，绝不静默回退序章。
func guildBossSectionContent(sectionID int32) (sectionContent, bool) {
	sec, ok := config.GetGuildBossSection(sectionID)
	if !ok || sec.BossGroupID <= 0 {
		return sectionContent{}, false
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return sectionContent{}, false
	}
	battle, ok := cfgMgr.GetBattle(sec.BossGroupID)
	if !ok || battle == nil || len(battle.EnemyWave) == 0 {
		return sectionContent{}, false
	}
	allWawe := int32(len(battle.EnemyWave))
	if allWawe <= 0 {
		allWawe = 1
	}
	log.Printf("[TCP] EnterSection content from GuildBossSection: section=%d difficulty=%d battleId=%d allWawe=%d",
		sectionID, sec.Difficulty, sec.BossGroupID, allWawe)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        allWawe,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(sec.BossGroupID)),
		fromConfig:     true,
	}, true
}

// guildGvgSectionContent 按 GuildconfigData 4001 / GuildgvgseasonData.gvgSeasonBattle
// 生成 GVG（battleType=15）进图内容（Batch 6B Wave2）。
//
// 23999998 不在 MapData/SectionData 中，敌方队伍由服务端在 6013 动态注入
// （BattleData[23999998].enemyWave 指向的 EnemywaveData 的 enemyWaveInfo 为空）。
// 这里只提供 battleId/波次数，绝不回退序章布局；section 非法一律 fail-closed。
func guildGvgSectionContent(sectionID int32) (sectionContent, bool) {
	if sectionID != config.GuildGvgBattleSectionID {
		return sectionContent{}, false
	}
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil {
		return sectionContent{}, false
	}
	battle, ok := cfgMgr.GetBattle(sectionID)
	if !ok || battle == nil || len(battle.EnemyWave) == 0 {
		return sectionContent{}, false
	}
	allWawe := int32(len(battle.EnemyWave))
	if allWawe <= 0 {
		allWawe = 2
	}
	log.Printf("[TCP] EnterSection content from GVG: section=%d battleId=%d allWawe=%d（敌方队伍 6013 动态注入）",
		sectionID, sectionID, allWawe)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        allWawe,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(sectionID)),
		fromConfig:     true,
	}, true
}

// buildSectionContentForType 是 buildSectionContent 的玩法类型感知版本（t16 / C-P0-1）。
//
// 周 BOSS（type=10）与猫球（type=19）严格按 bType 走专属构造且不回退通用扫描，
// 杜绝同号区间（周 BOSS 1001..1005 撞塔层、猫球 1..3 撞暗区）串味。
//
// 数据采集（type=3）与目标歼灭（type=4）也必须在这里互斥分流：
// 两个配表的 id 唯一重叠行就是 10110（热熔第 11 阶段 vs 人马讨伐 10），
// 无类型上下文的 buildSectionContent 会先命中 CounterfeitcopiesData，
// 把数据采集关的 battleId 下发成 23910110，客户端按 MaterialData 预加载
// 红爪 Spine、收到人马敌人后在 BattleBorn 卡死。
// resolveActiveArenaBattleID 返回 now 时刻生效演习赛季（ArenaseasonData_Xls）的 arenaBattle；
// 配表未加载、无生效赛季或 arenaBattle<=0 时回退默认 23999999（SystemconfigData[99900188]）。
func resolveActiveArenaBattleID(cfg *config.ConfigManager, now int64) int32 {
	if cfg != nil {
		if season, _, ok := cfg.ArenaSeasonFor(now); ok && season != nil && season.ArenaBattle > 0 {
			return season.ArenaBattle
		}
	}
	return arenaBattleID
}

// arenaSectionContent 构造演习（bType=6）的 6001 进图内容块。
// sectionID 为对手标识（-robotID 或真实玩家 uid），按生效赛季下发 ArenaSeasonConfig.ArenaBattle
// （缺失/0 时回退 23999999），绝不撞暗区 1..8 或回退序章布局。
func arenaSectionContent(sectionID int32) (sectionContent, bool) {
	return arenaSectionContentAt(sectionID, config.GetConfigManager(), time.Now().Unix())
}

func arenaSectionContentAt(sectionID int32, cfg *config.ConfigManager, now int64) (sectionContent, bool) {
	if sectionID == 0 {
		return sectionContent{}, false
	}
	bid := resolveActiveArenaBattleID(cfg, now)
	log.Printf("[TCP] EnterSection content from Arena: target=%d battleId=%d allWawe=1（敌方队伍 6013 动态注入）",
		sectionID, bid)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        1,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(bid)),
		fromConfig:     true,
	}, true
}

func buildSectionContentForType(sectionID int32, bType int32) (sectionContent, bool) {
	switch bType {
	case battleTypeMaterial:
		return buildMaterialSectionContent(sectionID)
	case battleTypeCounterfeit:
		c, st := counterfeitSectionContent(sectionID)
		if st != counterfeitOK {
			return sectionContent{}, false
		}
		return c, true
	case battleTypeArena:
		return arenaSectionContent(sectionID)
	case battleTypeWeeklyBoss:
		return weeklyBossSectionContent(sectionID, bType)
	case battleTypeCatball:
		return catballSectionContent(sectionID)
	case battleTypeGuildBoss, battleTypeGuildBossSimulate:
		return guildBossSectionContent(sectionID)
	case battleTypeGuildGvg:
		return guildGvgSectionContent(sectionID)
	}
	return buildSectionContent(sectionID)
}

// prologueSectionID 是灰度门控关卡：序章必须逐字节保持旧逻辑（含 CurXy=201
// 这个「跳过旁支 NPC 20000001」的既有决策），不参与配表化。
const prologueSectionID int32 = 16000000

// sectionContent 是一次 EnterSection 要下发的地图内容。
type sectionContent struct {
	curXY          int32
	points         []*pb.BattleEvtPoint
	xys            []int32
	allWawe        int32
	currentEventID int32  // FightStart 的事件游标（0 = 无游标，走旧坐标兜底）
	battleID       string // 该事件对应的 battleId 字符串（"" = 沿用外层值）

	// fromConfig 是**只读来源标记**（P1 缺口 G1 观测点，不改变任何行为语义）：
	//   true  = 内容由 buildSectionContent 从 MapData/MapeventData 配表算出；
	//   false = 内容来自序章硬编码 prologueSectionContent。
	//
	// 为什么需要它：配表路径对序章算出的值**恰好等于**旧硬编码值
	// （mapEnter=101 == 旧 curXY=101；AllWawe=2 == 旧 2），纯「值断言」无法区分
	// 「序章走了旧路径」与「序章被灰度门控放行进了配表路径」；一旦有人把灰度
	// 门控 `if sectionID != prologueSectionID` 改成 `if true`，所有值断言依然
	// 全绿（= 缺口 G1 的行为盲区）。fromConfig 把「走了哪条路径」变成可断言事实。
	fromConfig bool
}

// prologueSectionContent 是改造前的序章硬编码内容，逐字段保持不变。
func prologueSectionContent() sectionContent {
	return sectionContent{
		curXY: 101,
		points: []*pb.BattleEvtPoint{
			{Xy: proto.Int32(101), EventId: proto.Int32(20000001), Times: proto.Int32(0)},
			{Xy: proto.Int32(201), EventId: proto.Int32(20000006), Times: proto.Int32(0)},
			{Xy: proto.Int32(102), EventId: proto.Int32(20000015), Times: proto.Int32(0)},
		},
		xys:     []int32{101},
		allWawe: 2, // 16000000 两场战斗（201->23000101, 102->23000201），各 1 波
		// P1 缺口 G1 观测点：内容来源 = 序章旧硬编码（不是配表）。
		fromConfig: false,
	}
}

// counterfeitContentState 伪境内容判定三态（t86）：
// ▂ counterfeitNone —— section 无 CounterfeitCopy 行（非伪境），调用方走旧路径；
// ▂ counterfeitOK   —— 行合法，content 可直接下发并缓存；
// ▂ counterfeitBad  —— 行命中但 BattleID<=0 / BattleConfig 缺失 / 空 EnemyWave，绝不构造内容。
type counterfeitContentState int32

const (
	counterfeitNone counterfeitContentState = iota
	counterfeitOK
	counterfeitBad
)

// counterfeitSectionContent 伪境内容严格构造（t86）。
func counterfeitSectionContent(sectionID int32) (sectionContent, counterfeitContentState) {
	cfgMgr := config.GetConfigManager()
	cf, ok := cfgMgr.GetCounterfeitCopy(sectionID)
	if !ok || cf == nil {
		return sectionContent{}, counterfeitNone
	}
	if cf.BattleID <= 0 {
		return sectionContent{}, counterfeitBad
	}
	b, bok := cfgMgr.GetBattle(cf.BattleID)
	if !bok || b == nil || len(b.EnemyWave) == 0 {
		return sectionContent{}, counterfeitBad
	}
	log.Printf("[TCP] EnterSection content from CounterfeitcopiesData: section=%d battleId=%d allWawe=%d",
		sectionID, cf.BattleID, len(b.EnemyWave))
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        int32(len(b.EnemyWave)),
		currentEventID: 0,
		battleID:       strconv.Itoa(int(cf.BattleID)),
		fromConfig:     true,
	}, counterfeitOK
}

// buildSectionContent 按 MapData_Xls.evtGroup 生成非序章关卡内容。
// ok=false 表示该 section 没有 MapData 行（调用方回退序章布局）。
//
// 【t13】暗区（压制暗区 / Daily Combat）先行分支：
//
//	DarkareaData_Xls 的 8 行（sectionId 1..8）**全部不在 MapData_Xls**，
//	客户端进图时也不读 MapData，而是在 MapPreLoadControl.lua:563-564 与
//	MapDataControl.lua:695 直接取 DarkareaData 的 .scene 与 .battleId。
//	因此服务端若只查 MapData，这 8 关会静默退化成序章布局（curXY=101、
//	两场序章战斗），表现为「点暗区进了个空地图」。
//
//	暗区的战斗波次来自 battleId（2881000x）本身，没有地图事件游标，
//	所以 currentEventID=0、allWawe 取该 battle 的敌方波次数。
func buildSectionContent(sectionID int32) (sectionContent, bool) {
	cfgMgr := config.GetConfigManager()
	// t86：伪境行走严格口径。
	if c, st := counterfeitSectionContent(sectionID); st != counterfeitNone {
		if st != counterfeitOK {
			return sectionContent{}, false
		}
		return c, true
	}
	// t166：数据采集（觉醒材料本，MaterialData_Xls 10010..10046）单场直进战斗。
	if _, ok := cfgMgr.GetMaterialCopy(sectionID); ok {
		return buildMaterialSectionContent(sectionID)
	}
	if dark, ok := cfgMgr.GetDarkArea(sectionID); ok && dark != nil && dark.BattleID > 0 {

		allWawe := int32(1)
		if b, ok2 := cfgMgr.GetBattle(dark.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
			allWawe = int32(len(b.EnemyWave))
		}
		log.Printf("[TCP] EnterSection content from DarkareaData: section=%d scene=%s battleId=%d allWawe=%d",
			sectionID, dark.Scene, dark.BattleID, allWawe)
		return sectionContent{
			curXY:          0,
			points:         nil,
			xys:            nil,
			allWawe:        allWawe,
			currentEventID: 0,
			battleID:       strconv.Itoa(int(dark.BattleID)),
			fromConfig:     true,
		}, true
	}
	// 【t5】塔（热熔裂缝 / 属性塔）与猫球难题：
	//   - 客户端进图不读 MapData，而是
	//     MapDataControl.lua:695 / MapPreLoadControl.lua:563-564（暗区）、
	//     SpireData_Xls（塔）、CatballproblemData_Xls（猫球，见
	//     client_dump/lua/Logic/Map/MapDataControl.lua:717-719）直接取 scene/battleId；
	//   - 这些 sectionId（塔 1001../101001..，猫球 1/2/3）都不在 MapData_Xls 里，
	//     若只查 MapData 会静默退化成序章布局（表现为「进了个空地图」）。
	// 因此与暗区同样先置一个「无地图事件、单场战斗」的内容块。
	if sp, ok := cfgMgr.GetSpireData(sectionID); ok && sp != nil && sp.BattleID > 0 {
		allWawe := int32(1)
		if b, ok2 := cfgMgr.GetBattle(sp.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
			allWawe = int32(len(b.EnemyWave))
		}
		log.Printf("[TCP] EnterSection content from SpireData: section=%d battleId=%d allWawe=%d",
			sectionID, sp.BattleID, allWawe)
		return sectionContent{
			curXY:          0,
			points:         nil,
			xys:            nil,
			allWawe:        allWawe,
			currentEventID: 0,
			battleID:       strconv.Itoa(int(sp.BattleID)),
			fromConfig:     true,
		}, true
	}
	if cb, ok := cfgMgr.GetCatballProblem(sectionID); ok && cb != nil && cb.BattleID > 0 {
		allWawe := int32(1)
		if b, ok2 := cfgMgr.GetBattle(cb.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
			allWawe = int32(len(b.EnemyWave))
		}
		log.Printf("[TCP] EnterSection content from CatballproblemData: section=%d battleId=%d allWawe=%d",
			sectionID, cb.BattleID, allWawe)
		return sectionContent{
			curXY:          0,
			points:         nil,
			xys:            nil,
			allWawe:        allWawe,
			currentEventID: 0,
			battleID:       strconv.Itoa(int(cb.BattleID)),
			fromConfig:     true,
		}, true
	}
	// 【t2】资源本 / 活动资源关（EventquestData_Xls）：
	//
	//	11000100 / 22000100 / 33000100 / 44000100 这些 sectionId 既不在 MapData_Xls
	//	也不在 SectionData_Xls，客户端进图时直接读 EventquestData 的 scene + battleId
	//	（MapPreLoadControl.lua:540-542、MapDataControl.lua:661-663，
	//	 mapType == EnumBattle.eventQuest(8)）。缺这一条分支时 buildSectionContent
	//	返回 false -> 上游静默回退序章布局（curXY=101、两场 20000001/20000006），
	//	实机上就是「点前往作战进资源本，地图是主线序章、战斗 id 全错」。
	//
	//	资源本没有地图事件游标（客户端不发 6010 移动），所以 currentEventID=0，
	//	波次数取 battleId 对应 BattleData.enemyWave 的长度（每关 2 波）。
	if q, ok := cfgMgr.GetEventQuest(sectionID); ok && q != nil && q.BattleID > 0 {
		allWawe := int32(1)
		if b, ok2 := cfgMgr.GetBattle(q.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
			allWawe = int32(len(b.EnemyWave))
		}
		log.Printf("[TCP] EnterSection content from EventquestData: section=%d group=%d scene=%d battleId=%d allWawe=%d",
			sectionID, q.EventQuestGroup, q.Scene, q.BattleID, allWawe)
		return sectionContent{
			curXY:          0,
			points:         nil,
			xys:            nil,
			allWawe:        allWawe,
			currentEventID: 0,
			battleID:       strconv.Itoa(int(q.BattleID)),
			fromConfig:     true,
		}, true
	}
	// 全活动直进单场子玩法（NOContinuous / Boss / ContinuousV / TicketBoss）：
	// 无 MapData_Xls 格子，必须校验 BattleID 在 BattleData_Xls 有效后生成单场内容（避免 940101..940104 缺表战斗或回退序章）。
	if u, ok := cfgMgr.GetUnchainedSection(sectionID); ok && u != nil {
		return buildSingleBattleSectionContent(cfgMgr, "TimeeventunchainedsectionData", sectionID, u.BattleID)
	}
	if b, ok := cfgMgr.GetActivityBoss(sectionID); ok && b != nil {
		return buildSingleBattleSectionContent(cfgMgr, "TimeeventbossbattleData", sectionID, b.BattleID)
	}
	if sp, ok := cfgMgr.GetActivitySpire(sectionID); ok && sp != nil {
		return buildSingleBattleSectionContent(cfgMgr, "TimeeventspireData", sectionID, sp.BattleID)
	}
	if tb, ok := cfgMgr.GetTicketBoss(sectionID); ok && tb != nil {
		return buildSingleBattleSectionContent(cfgMgr, "TimeeventticketbossbattleData", sectionID, tb.BattleID)
	}
	return buildMapDataSectionContent(cfgMgr, sectionID)
}

func buildTimeMainSectionContent(sectionID, activitySubID int32) (sectionContent, bool) {
	cfgMgr := config.GetConfigManager()
	if cfgMgr == nil || sectionID <= 0 {
		return sectionContent{}, false
	}
	if meta, ok := cfgMgr.ResolveActivitySectionMeta(sectionID, activitySubID); ok && meta != nil && meta.BattleID > 0 {
		return buildSingleBattleSectionContent(cfgMgr, meta.SourceTable, sectionID, meta.BattleID)
	}
	return buildMapDataSectionContent(cfgMgr, sectionID)
}

func buildMapDataSectionContent(cfgMgr *config.ConfigManager, sectionID int32) (sectionContent, bool) {
	md, ok := cfgMgr.GetMapData(sectionID)
	if !ok || md == nil {
		return sectionContent{}, false
	}
	points := make([]*pb.BattleEvtPoint, 0, len(md.EvtGroup))
	for _, eg := range md.EvtGroup {
		points = append(points, &pb.BattleEvtPoint{
			Xy:      proto.Int32(eg.Point),
			EventId: proto.Int32(eg.Event),
			Times:   proto.Int32(0),
		})
	}
	allWawe, _ := cfgMgr.AllWaweForSection(sectionID)
	// t64：进图游标取「第一个代表战斗的点」，而不是「第一个 type==3 的点」。
	// 1-4 / 1-8 的首点是 type=12 过场（20010401 / 20010801，jumpId 指向真正的
	// 首战），旧口径会直接跳过它、把 6001 的 battleId 发成第二场 23010402。
	cur := cfgMgr.FirstCombatPointInMap(sectionID)
	battleID := ""
	if bid, ok2 := cfgMgr.BattleIDForMapEventResolved(cur); ok2 {
		battleID = strconv.Itoa(int(bid))
	}
	log.Printf("[TCP] EnterSection content from config: section=%d mapEnter=%d points=%d allWawe=%d firstEvent=%d battleId=%s",
		sectionID, md.MapEnter, len(points), allWawe, cur, battleID)
	return sectionContent{
		curXY:          md.MapEnter,
		points:         points,
		xys:            []int32{md.MapEnter},
		allWawe:        allWawe,
		currentEventID: cur,
		battleID:       battleID,
		fromConfig:     true, // P1 缺口 G1 观测点：内容来源 = 配表
	}, true
}

// battleIDFromEvent 返回当前事件游标对应的 battleId（仅 COMBAT 事件有；否则 false）。
func battleIDFromEvent(state *tcpConnState) (string, bool) {
	if state == nil || state.currentEventID == 0 {
		return "", false
	}
	// t64：游标可能停在 type=12 过场点上（客户端对它只发 6003 就 EndCurrentEvent，
	// 但服务端的游标advance/回退路径仍可能读到它），此时沿 jumpId 解析出真正的战斗。
	bid, ok := config.GetConfigManager().BattleIDForMapEventResolved(state.currentEventID)
	if !ok {
		return "", false
	}
	return strconv.Itoa(int(bid)), true
}

// isMapEncounterSection reports whether non-prologue sectionID uses a
// MapData.evtGroup walking map (normal/hard mainline, activity story/trial maps,
// TimeeventsectionData maps, and maze maps) where distinct map coordinates are
// separate encounters rather than same-point wave chains.
func isMapEncounterSection(cfg *config.ConfigManager, sectionID int32) bool {
	if cfg == nil || sectionID == 0 || sectionID == prologueSectionID {
		return false
	}
	md, ok := cfg.GetMapData(sectionID)
	if !ok || md == nil || len(md.EvtGroup) == 0 {
		return false
	}
	if isMainlineStoryMapSection(cfg, sectionID) {
		return true
	}
	if sec, sok := cfg.GetSection(sectionID); sok && sec != nil {
		return sec.SectionType == 1 || sec.SectionType == 3
	}
	if _, mok := cfg.GetMaze(sectionID); mok {
		return true
	}
	_, tok := cfg.GetTimeEventSection(sectionID)
	return tok
}

func isMapEncounterState(cfg *config.ConfigManager, state *tcpConnState) bool {
	if state == nil || cfg == nil {
		return false
	}
	switch state.battleType {
	case battleTypeSpire, battleTypeArena, battleTypeCatball, battleTypeCounterfeit,
		battleTypeWeeklyBoss, battleTypeWorldBoss, battleTypeGuildBoss, battleTypeGuildBossSimulate, battleTypeRogue:
		return false
	}
	if state.battleType == battleTypeMaze {
		return state.sectionID != 0 && state.sectionID != prologueSectionID
	}
	return isMapEncounterSection(cfg, state.sectionID)
}

// mapPointForEvent returns the MapData.evtGroup coordinate that owns eventID.
// Events reached only through jumpId are not separate map points and therefore
// do not get an entry here.
func mapPointForEvent(cfg *config.ConfigManager, sectionID, eventID int32) (int32, bool) {
	if cfg == nil || sectionID == 0 || eventID == 0 {
		return 0, false
	}
	md, ok := cfg.GetMapData(sectionID)
	if !ok || md == nil {
		return 0, false
	}
	for _, point := range md.EvtGroup {
		if point.Event == eventID {
			return point.Point, true
		}
	}
	return 0, false
}

// combatEventAtMapPoint resolves the configured combat event at curXY without
// relying on the connection's possibly-ahead event cursor.
func combatEventAtMapPoint(cfg *config.ConfigManager, sectionID, curXY int32) (eventID, battleID int32, ok bool) {
	if cfg == nil || sectionID == 0 || curXY == 0 {
		return 0, 0, false
	}
	md, found := cfg.GetMapData(sectionID)
	if !found || md == nil {
		return 0, 0, false
	}
	for _, point := range md.EvtGroup {
		if point.Point != curXY {
			continue
		}
		if bid, resolved := cfg.BattleIDForMapEventResolved(point.Event); resolved {
			return point.Event, bid, true
		}
	}
	return 0, 0, false
}

// fightStartBattleID 是 6004 FightStart 的 battleId 三级解析（t52）。
//
//	① 当前事件游标（主线/多波次地图经 battleIDFromEvent 命中，fromEvent=true）；
//	② 6001 内容块缓存（塔/暗区/猫球等 currentEventID==0 的单场战斗，直用
//	   进图时缓存的 content.battleID，fromEvent=false）；
//	③ 旧坐标映射兜底 prologueBattleIDForXY（只剩序章能到这里）。
//
// 回归红线：① 命中时行为与旧代码逐字一致；序章 contentFromConfig 恒 false
// 且 contentBattleID 恒 ""，恒落到 ③；6008 离图会清缓存，不会把上一关的
// battleID 带到下一场误发的 6004 里。
func fightStartBattleID(state *tcpConnState) (string, bool) {
	if state != nil && state.currentEventID != 0 {
		cfg := config.GetConfigManager()
		currentEventID := state.currentEventID
		if isMapEncounterState(cfg, state) {
			currentPoint, pointOK := mapPointForResolvedEvent(cfg, state.sectionID, currentEventID)
			if !pointOK || currentPoint != state.curXY {
				eventID, battleID, found := combatEventAtMapPoint(cfg, state.sectionID, state.curXY)
				if found {
					log.Printf("[TCP] FightStart map point: event=%d point=%d -> curXY=%d event=%d battle=%d",
						currentEventID, currentPoint, state.curXY, eventID, battleID)
					state.currentEventID = eventID
					return strconv.Itoa(int(battleID)), true
				}
			}
		}
	}
	if idStr, ok := battleIDFromEvent(state); ok {
		return idStr, true
	}
	if state != nil && state.contentFromConfig && state.contentBattleID != "" {
		return state.contentBattleID, false
	}
	var curXY int32
	if state != nil {
		curXY = state.curXY
	}
	return prologueBattleIDForXY(curXY), false
}

// nextBattleAfterClear 判断「本场战斗打完后，是否要留在同一场战斗里续推下一场」。
//
// 返回 (nextBattleID, true) 时，调用方（6019 清场分支）必须**不推 6021 BattleEnd**，
// 改为 combatEngine.LoadBattle(nextBattleID) + 再推一包 6014 BattleStart_S2C_Push，
// 让客户端走 ToBattle 的切波分支（not m_CreateCombat -> ForceAllDie(只清敌方)
// -> StartWaveDeadDelay -> BattleBorn + StartNextCombat）。
//
// 序章（16000000）恒返回 false：它的 battleId 走 prologueBattleIDForXY 坐标兜底
// （session.currentEventID 在序章门控期恒为 0），实机链路已验收通过，
// 一旦改成服务端连推 6014 会打乱既有的 6021 + MapEvent 推进路径。
//
// 普通主线里不同 MapData.evtGroup 坐标代表独立地图战斗点。它们必须在每场
// 结束时下发 6021 回图，再由客户端走到下一点发新的 6004/6013；只有本场事件
// 与下一候选事件位于同一坐标的真实事件链才允许直接续推 6014。
//
// 判定顺序：
//  1. FightStart 已经把 currentEventID 推进到"下一场 COMBAT 事件"，优先用它；
//     且必须与刚打完的 battleId 不同（防止同一场被连推两次）。
//  2. 若游标不可用，按 MapData.evtGroup 顺序线性扫描，找到 currentBattleID
//     对应的 COMBAT 事件，取其下一个 COMBAT 事件。
//  3. 候选事件必须与本场事件属于同一地图坐标；跨坐标一律返回 false。
//
// 两种路径都要求目标 battleId：
//   - 在 BattleData_Xls 里存在且有 enemyWave（否则宁可退回 6021 判胜 ——
//     空战场会让客户端 BattleBorn 收到 0 个敌人，再次触发 rolexls 崩溃那类连锁故障）；
//   - **本会话还没下发过**（state.hasFought）。这是回跳的硬护栏：
//     多波次地图里游标一旦失效，①/② 都可能把"已胜波次"当成"下一场"，
//     没有这条护栏就会 23010203 -> 23010202 来回跳，永不收口。
//
// 返回 (battleID, sourceEvent, ok)：
//   - sourceEvent 是 battleID 对应的 **地图事件 id**，调用方用它把
//     state.currentEventID 推进到 NextCombatEventInMap(section, sourceEvent)。
//     多波次会话中客户端不再发 6004，游标只能由调用方推进。
func nextBattleAfterClear(state *tcpConnState, currentBattleID int32) (int32, int32, bool) {
	if state == nil || state.sectionID == 0 || state.sectionID == prologueSectionID {
		return 0, 0, false
	}
	cfg := config.GetConfigManager()
	sourceEventID := state.battleEvent(currentBattleID)
	mapEncounter := isMapEncounterState(cfg, state)
	canContinue := func(currentEventID, nextEventID int32) bool {
		if !mapEncounter {
			return true
		}
		return sameMapPointForEvents(cfg, state.sectionID, currentEventID, nextEventID)
	}

	valid := func(bid int32) bool {
		if bid == 0 || bid == currentBattleID {
			return false
		}
		// 硬护栏：本会话已下发过的战斗绝不重用（1-2 三波死循环的根因）。
		if state.hasFought(bid) {
			return false
		}
		b, ok := cfg.GetBattle(bid)
		return ok && b != nil && len(b.EnemyWave) > 0
	}

	// ① FightStart 推进后的游标（正常链路：6004 时已 NextCombatEventInMap）
	//
	// t64：用 Resolved 口径 —— 游标可能停在 type=12 过场点上（1-10 的末点
	// 20011003 就是），此时 battleId 要沿 jumpId 取到 BOSS 战 23011003。
	if ev := state.currentEventID; ev != 0 {
		if bid, ok := cfg.BattleIDForMapEventResolved(ev); ok && valid(bid) && canContinue(sourceEventID, ev) {
			return bid, ev, true
		}
	}

	// ② 回退：按 evtGroup 的战斗点顺序线性扫描
	//
	// t64：改用 FirstCombatPointInMap / NextCombatBattleInMap，让「战斗点」包含
	// jumpId 链落到 COMBAT 的过场点（1-4 / 1-8 的首点、1-10 的末点）。
	for cur := cfg.FirstCombatPointInMap(state.sectionID); cur != 0; cur = cfg.NextCombatEventInMap(state.sectionID, cur) {
		bid, ok := cfg.BattleIDForMapEventResolved(cur)
		if !ok || bid != currentBattleID {
			continue
		}
		next, nbid := cfg.NextCombatBattleInMap(state.sectionID, cur)
		if next == 0 {
			return 0, 0, false
		}
		if valid(nbid) && canContinue(cur, next) {
			return nbid, next, true
		}
		return 0, 0, false
	}
	return 0, 0, false
}

// prologueBattleIDForXY 是改造前的「坐标 -> battleId」映射，原样保留为兜底。
func prologueBattleIDForXY(curXY int32) string {
	if curXY == 102 || curXY == 202 || curXY == 302 || curXY == 402 {
		return "23000201"
	}
	return "23000101"
}

func buildSingleBattleSectionContent(cfgMgr *config.ConfigManager, tableName string, sectionID, battleID int32) (sectionContent, bool) {
	if cfgMgr == nil || battleID <= 0 {
		return sectionContent{}, false
	}
	b, ok := cfgMgr.GetBattle(battleID)
	if !ok || b == nil {
		log.Printf("[TCP] %s section=%d invalid/missing BattleData battleId=%d (fail-closed)", tableName, sectionID, battleID)
		return sectionContent{}, false
	}
	allWawe := int32(1)
	if len(b.EnemyWave) > 0 {
		allWawe = int32(len(b.EnemyWave))
	}
	log.Printf("[TCP] EnterSection content from %s: section=%d battleId=%d allWawe=%d",
		tableName, sectionID, battleID, allWawe)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        allWawe,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(battleID)),
		fromConfig:     true,
	}, true
}

// uniqueMaterialCounterfeitBattleType 返回本关**唯一**归属的玩法类型
// （3=数据采集 / 4=目标歼灭）；两张表同时占号（10110）或都不占号时 ok=false。
//
// 6001 缺类型兜底只能依赖这个唯一归属：同号双表必须由可信会话类型或胜利账本
// battleId 决定，绝不按表序猜（否则客户端预加载与 6014 下发会串玩法）。
func uniqueMaterialCounterfeitBattleType(sectionID int32) (int32, bool) {
	cfg := config.GetConfigManager()
	if cfg == nil || sectionID <= 0 {
		return 0, false
	}
	mat, hasMat := cfg.GetMaterialCopy(sectionID)
	hasMat = hasMat && mat != nil && mat.BattleID > 0
	cf, hasCounterfeit := cfg.GetCounterfeitCopy(sectionID)
	hasCounterfeit = hasCounterfeit && cf != nil && cf.BattleID > 0
	switch {
	case hasMat && !hasCounterfeit:
		return battleTypeMaterial, true
	case hasCounterfeit && !hasMat:
		return battleTypeCounterfeit, true
	default:
		return 0, false
	}
}

// sectionOwnedByBothMaterialAndCounterfeit 判断本关是否被两张表同时占号。
// 这种关卡在缺少可信玩法类型时必须 fail-closed，不能按表序猜。
func sectionOwnedByBothMaterialAndCounterfeit(sectionID int32) bool {
	cfg := config.GetConfigManager()
	if cfg == nil || sectionID <= 0 {
		return false
	}
	mat, hasMat := cfg.GetMaterialCopy(sectionID)
	cf, hasCounterfeit := cfg.GetCounterfeitCopy(sectionID)
	return hasMat && mat != nil && mat.BattleID > 0 &&
		hasCounterfeit && cf != nil && cf.BattleID > 0
}

// sectionContainsBattleForType 是 sectionContainsBattle 的「玩法归属」版本：
// 已解析出的 3/4 类型只认对应配表的 battleId，拒绝另一张同号表的 battleId。
// 其它玩法仍走通用校验（历史内容/战斗链完全不变）。
func sectionContainsBattleForType(cfg *config.ConfigManager, sectionID, battleID, battleType int32) bool {
	if battleType == battleTypeArena {
		return sectionID != 0 && (battleID == resolveActiveArenaBattleID(cfg, time.Now().Unix()) || battleID == arenaBattleID)
	}
	if cfg == nil || sectionID <= 0 || battleID <= 0 {
		return false
	}
	switch battleType {
	case battleTypeMaterial:
		if cf, ok := cfg.GetCounterfeitCopy(sectionID); ok && cf != nil && cf.BattleID == battleID {
			return false
		}
	case battleTypeCounterfeit:
		if mat, ok := cfg.GetMaterialCopy(sectionID); ok && mat != nil && mat.BattleID == battleID {
			return false
		}
	case battleTypeGuildBoss, battleTypeGuildBossSimulate:
		if gb, ok := config.GetGuildBossSection(sectionID); ok && gb.BossGroupID == battleID {
			return true
		}
		return false
	}
	return sectionContainsBattle(cfg, sectionID, battleID)
}

// sectionContainsBattle 判断关卡是否包含指定的战斗 ID。
func sectionContainsBattle(cfg *config.ConfigManager, sectionID, battleID int32) bool {
	if cfg == nil || sectionID <= 0 || battleID <= 0 {
		return false
	}
	for cur := cfg.FirstCombatPointInMap(sectionID); cur != 0; cur = cfg.NextCombatEventInMap(sectionID, cur) {
		if bid, ok := cfg.BattleIDForMapEventResolved(cur); ok && bid == battleID {
			return true
		}
	}
	if final, ok := cfg.FinalBattleForSection(sectionID); ok && final == battleID {
		return true
	}
	if spire, ok := cfg.GetSpireData(sectionID); ok && spire != nil && spire.BattleID == battleID {
		return true
	}
	if dark, ok := cfg.GetDarkArea(sectionID); ok && dark != nil && dark.BattleID == battleID {
		return true
	}
	if cf, ok := cfg.GetCounterfeitCopy(sectionID); ok && cf != nil && cf.BattleID == battleID {
		return true
	}
	// t166 / 20261129：数据采集表同样承载 battleId（10110 -> 23920110）。
	// 缺失这一分支时，bType=3 的 10110 只有在 battleId 恰好等于讨伐行
	// （23910110）时才被认作本关战斗，6004 的归属校验会拒绝合法战斗。
	if mat, ok := cfg.GetMaterialCopy(sectionID); ok && mat != nil && mat.BattleID == battleID {
		return true
	}
	// Batch 6B Wave1：公会 Boss 的 battleId 来自 GuildBossSection.BossGroupID。
	if gb, ok := config.GetGuildBossSection(sectionID); ok && gb.BossGroupID == battleID {
		return true
	}
	// Batch 6B Wave2：GVG 固定 section/battleId = 23999998（GuildconfigData 4001）。
	if sectionID == config.GuildGvgBattleSectionID && battleID == config.GuildGvgBattleSectionID {
		return true
	}
	if row, ok := cfg.GetCustomMadeBattle(sectionID); ok && row != nil && row.BattleID == battleID {
		return true
	}
	if wlv, ok := cfg.GetWeeklyBossLevel(sectionID); ok && wlv != nil && wlv.BattleID == battleID {
		return true
	}
	if u, ok := cfg.GetUnchainedSection(sectionID); ok && u != nil && u.BattleID == battleID {
		return true
	}
	if b, ok := cfg.GetActivityBoss(sectionID); ok && b != nil && b.BattleID == battleID {
		return true
	}
	if sp, ok := cfg.GetActivitySpire(sectionID); ok && sp != nil && sp.BattleID == battleID {
		return true
	}
	if tb, ok := cfg.GetTicketBoss(sectionID); ok && tb != nil && tb.BattleID == battleID {
		return true
	}
	return false
}

type SectionLayout struct {
	SectionID      int32
	CurXY          int32
	Points         []*pb.BattleEvtPoint
	AllWawe        int32
	CurrentEventID int32
	BattleID       string
}

// BuildSectionLayoutForType 返回 sectionID 在指定玩法类型下的配表化布局
// （t16：周 BOSS 需要按 battleType==10 分流，见 buildSectionContentForType）。
//
// 只读投影，不改变任何会话状态，仅供测试与排障使用。
func BuildSectionLayoutForType(sectionID int32, bType int32) (SectionLayout, bool) {
	c, ok := buildSectionContentForType(sectionID, bType)
	if !ok {
		return SectionLayout{}, false
	}
	return SectionLayout{
		SectionID:      sectionID,
		CurXY:          c.curXY,
		Points:         c.points,
		AllWawe:        c.allWawe,
		CurrentEventID: c.currentEventID,
		BattleID:       c.battleID,
	}, true
}

// BuildSectionLayoutFor 返回 sectionID 的配表化布局；ok=false 表示没有 MapData。
//
// 只读投影，不改变任何会话状态，仅供测试与排障使用。
func BuildSectionLayoutFor(sectionID int32) (SectionLayout, bool) {
	c, ok := buildSectionContent(sectionID)
	if !ok {
		return SectionLayout{}, false
	}
	return SectionLayout{
		SectionID:      sectionID,
		CurXY:          c.curXY,
		Points:         c.points,
		AllWawe:        c.allWawe,
		CurrentEventID: c.currentEventID,
		BattleID:       c.battleID,
	}, true
}

// PrologueSectionID 暴露序章门控 id，供守护测试断言灰度门控生效。
func PrologueSectionID() int32 { return prologueSectionID }

// BuildPrologueSquadForBattle exposes buildPrologueSquadForBattle so tests can
// assert that the EnterSection/BattleEnd squad packets carry the same player
// side as the combat packets (SidePlayerFor(uid)). The client adopts the side
// from BattleStartPush as sideAID, so any drift here would desync the map and
// combat views.
func BuildPrologueSquadForBattle(battleID int32, uid int32) *pb.BattleSquad {
	return buildPrologueSquadForBattle(battleID, uid)
}

// prologueBattleIDs 是序章 16000000 地图内真正发生战斗的 battleId 序列，
// 与 prologueSectionContent().points 的 COMBAT 事件一一对应
// （xy=201 -> 20000006/23000101，xy=102 -> 20000015/23000201）。
var prologueBattleIDs = []int32{23000101, 23000201}

// buildPrologueSectionSquad 构造「序章进图（6001）编队」= 首战出战队 + 后续战斗仅预加载位。
//
// 【为什么 6001 仍要携带第二战的战姬，以及为什么必须设 pos=0 / hp=0 / isDied=true】
//  1. 预加载约束（t11）：客户端 MapPreLoadControl.Pre()（MapPreLoadControl.lua:704-748）
//     对 EnumBattle.prologue 因 MapDataManager.ForceLoading(prologue)==false，会无视
//     pos 与 hp 对 msg.squad.armorGirls 里的每一项执行 AGLOAD + SKILLLOAD。
//     第二战（23000201：莫丽丝/幽灵/妮欧/希里乌斯）经 Transmit_S2C -> MapHelper.ReBuild
//     切换场景，不会重跑 Pre 也不会重发 6001；若不在 6001 中预加载，第二战 BattleBorn
//     取不到 Spine 会抛 SkeletonAnimation=nil 卡死。
//  2. 首战地图出镜约束（2026-11-22 11:29:02 现场）：MapDataManager.lua:1223 用
//     `_set.active = _set.hp > 0` 决定该战姬是否进入 MapDataControl.BuildSceneData 的
//     m_SceneData.roleList（MapDataControl.lua:576）并在 MapRoleControl.InitRole 生成
//     3D 地图行走角色。此前把第二战战姬赋成 pos=3..5 且满血，导致莫丽丝/幽灵在第一战
//     还没开打就提前出现在序章首战地图上。
//  3. 修正口径：首战（23000101）2 人保持 pos=1..2、hp>0、isDied=false；仅用于第二战
//     Spine/技能预加载的后续战姬（莫丽丝/幽灵/希里乌斯）设为 pos=0、position=0、hp=0、
//     isDied=true —— 既让 MapPreLoadControl 完整预加载 Spine 与技能，又保证
//     `_set.active == false` 不出现在首战地图与首战小队栏中。第二战 6014 BattleStart
//     仍按 buildPrologueSquadForBattle(23000201) 满血 pos=1..4 正常上场。
func buildPrologueSectionSquad(uid int32) *pb.BattleSquad {
	merged := &pb.BattleSquad{
		Id:            proto.Int32(1),
		SupportType:   proto.Int32(0),
		SupportEnergy: proto.Int32(0),
	}
	seen := map[int32]bool{}
	nextBaseID := int32(0)
	activePos := int32(0)
	preloadOnly := 0
	for bIdx, battleID := range prologueBattleIDs {
		sq := buildPrologueSquadForBattle(battleID, uid)
		isFirstBattle := bIdx == 0
		for _, g := range sq.GetArmorGirls() {
			if g == nil || g.GetBase() == nil {
				continue
			}
			tableID := g.GetBase().GetTableId()
			if seen[tableID] {
				continue
			}
			seen[tableID] = true
			nextBaseID++
			g.Base.Id = proto.Int32(nextBaseID)
			if isFirstBattle {
				activePos++
				if g.Ag != nil {
					g.Ag.Pos = proto.Int32(activePos)
				}
				g.Position = proto.Int32(activePos)
				g.IsDied = proto.Bool(false)
			} else {
				// 仅用于序章第二战 Spine/技能预加载，不得在首战地图/小队中出镜。
				if g.Ag != nil {
					g.Ag.Pos = proto.Int32(0)
					g.Ag.Hp = proto.Int32(0)
				}
				g.Position = proto.Int32(0)
				g.IsDied = proto.Bool(true)
				preloadOnly++
			}
			merged.ArmorGirls = append(merged.ArmorGirls, g)
		}
	}
	log.Printf("[TCP] 序章 6001 编队装配完成: 首战活跃=%d人(pos1..%d), 后续战仅预加载=%d人(pos=0,hp=0 不入首战地图)",
		activePos, activePos, preloadOnly)
	return merged
}

// BuildPrologueSectionSquad 暴露序章 6001 编队（两战试用队并集），供守护测试断言
// 6014 每一场战斗的出战单位都已被 6001 编队覆盖。
func BuildPrologueSectionSquad(uid int32) *pb.BattleSquad {
	return buildPrologueSectionSquad(uid)
}

// PrologueBattleIDs 暴露序章地图内的战斗顺序，供测试遍历。
func PrologueBattleIDs() []int32 {
	out := make([]int32, len(prologueBattleIDs))
	copy(out, prologueBattleIDs)
	return out
}

// buildCustomAGBattleUnit（t3 提取共享）：按 CustommadeagData 行构建一个试用战姬战斗单位。
// 逻辑与 buildPrologueSquadForBattle 的逐 AG 段完全一致（序章/试用共用）。
func propValuesToPb(props []config.PropValue) []*pb.PropVal {
	if len(props) == 0 {
		return []*pb.PropVal{}
	}
	out := make([]*pb.PropVal, 0, len(props))
	for _, p := range props {
		out = append(out, &pb.PropVal{
			PropEnum: proto.Int32(p.PropEnum),
			Value:    proto.Int32(p.Value),
		})
	}
	return out
}

func buildCustomAGBattleUnit(customID int32, pos int32, uid int32) *pb.BattleArmorGirl {
	cfgMgr := config.GetConfigManager()
	spec := combat.BuildTrialUnitSpec(customID, pos, false)
	u := spec.Unit
	tableID := u.TableID
	hp := u.HP
	atk := u.Atk
	def := u.Def
	showAG := u.ShowID
	agLevel := u.Level
	agStar := spec.Star
	agAwake := spec.AwakeLevel
	agRank := u.Rank

	var pbSkills []*pb.ArmorGirlSkill
	var skillListPb []*pb.SkillInfoDataBag
	for slot := int32(1); slot <= int32(len(u.Skills)+3); slot++ {
		sk, ok := u.Skills[slot]
		if !ok || sk == nil {
			continue
		}
		ovID := sk.OverviewID
		if ovID <= 0 {
			ovID = sk.SkillID
		}
		lv := sk.SkillLevel
		if lv <= 0 {
			lv = 1
		}
		pbSkills = append(pbSkills, &pb.ArmorGirlSkill{
			Id:         proto.Int32(ovID),
			Level:      proto.Int32(lv),
			UpdateTime: proto.String("0"),
		})
		skillListPb = append(skillListPb, &pb.SkillInfoDataBag{
			Side:      proto.String(string(combat.SidePlayerFor(uid))),
			Pos:       proto.Int32(slot),
			Skillovid: proto.Int32(ovID),
			Cd:        proto.Int32(0),
			Skilllv:   proto.Int32(lv),
			Sumid:     proto.Int32(sk.SumID),
		})
	}

	equipsAttrs := propValuesToPb(spec.EquipsAttrs)
	suitAttrs := propValuesToPb(spec.SuitAttrs)
	basicAttrs := propValuesToPb(spec.BasicAttrs)
	lastAttrs := propValuesToPb(spec.LastAttrs)

	favorability := int32(0)
	favorTime := int64(0)
	favorType := int32(0)
	favorProps := config.GetFavorManager().GetFavorAttrs(tableID, favorability, favorTime)
	favorAttrs := []*pb.PropVal{}
	for _, p := range favorProps {
		favorAttrs = append(favorAttrs, &pb.PropVal{PropEnum: proto.Int32(p.PropEnum), Value: proto.Int32(p.Value)})
	}

	unitID := pos
	if spec.Found {
		unitID = customID
	}
	maxExp := int32(10000)
	if exp, ok := game.ArmorGirlMaxExp(tableID, agLevel); ok && exp > 0 {
		maxExp = exp
	}
	combatVal := game.CountFightValue(lastAttrs, agLevel)
	if combatVal <= 0 && spec.ConfigCombat > 0 {
		combatVal = spec.ConfigCombat
	}
	cpInit := int32(0)
	if agCfg, ok := cfgMgr.GetArmorGirl(tableID); ok && agCfg != nil && agCfg.BaseCP > 0 {
		cpInit = agCfg.CP
		if cpInit < 0 {
			cpInit = 0
		} else if cpInit > agCfg.BaseCP {
			cpInit = agCfg.BaseCP
		}
	}

	base := &pb.ArmorGirlInfo{
		Id:      proto.Int32(unitID),
		TableId: proto.Int32(tableID),
		IsLock:  proto.Bool(true),
		LevelExp: &pb.LevelExp{
			Level:  proto.Int32(agLevel),
			CurExp: proto.Int32(0),
			MaxExp: proto.Int32(maxExp),
		},
		Star:              proto.Int32(agStar),
		Skills:            pbSkills,
		BasicAttrs:        basicAttrs,
		EquipsAttrs:       equipsAttrs,
		SuitAttrs:         suitAttrs,
		CoreAttrs:         game.CoreAttrsPropValsFor(tableID),
		SkillsAttrs:       game.SkillAttrsPropValsFor(tableID),
		CurPower:          proto.Int32(hp),
		PowerUnixTs:       proto.Int32(0),
		Equips:            spec.EquipIDs,
		Combat:            proto.Int32(combatVal),
		GetTime:           proto.Int32(0),
		Favorability:      proto.Int32(favorability),
		LastAttrs:         lastAttrs,
		AwakeLevel:        proto.Int32(agAwake),
		Rank:              proto.Int32(agRank),
		RankAttrs:         game.RankAttrsPropValsFor(tableID, agRank),
		Mask:              proto.Int32(0),
		FashionId:         proto.Int32(showAG),
		InPVP:             proto.Int32(0),
		UpdateTime:        proto.String("0"),
		FavorAttrs:        favorAttrs,
		FavorRemouldAttrs: []*pb.FavorProp{},
		FavorType:         proto.Int32(favorType),
		FavorTime:         proto.Int32(int32(favorTime)),
	}
	combatUnit := &pb.CombatUnitDataBag{
		Side:         proto.String(string(combat.SidePlayerFor(uid))),
		Id:           proto.Int32(tableID),
		Showid:       proto.Int32(showAG),
		Pos:          proto.Int32(pos),
		Hp:           proto.Int32(hp),
		Maxhp:        proto.Int32(hp),
		Cp:           proto.Int32(cpInit),
		Shield:       proto.Int32(0),
		Proceeding:   proto.Float32(0.0),
		Skilllist:    skillListPb,
		Level:        proto.Int32(agLevel),
		Isag:         proto.Bool(true),
		Iselite:      proto.Bool(false),
		Mask:         proto.Int32(0),
		Weary:        proto.Int32(0),
		Life:         proto.Int32(1),
		Showbufflist: combat.EmptyBuffStateBag(combat.SidePlayerFor(uid), pos),
	}
	return &pb.BattleArmorGirl{
		Base:     base,
		Ag:       combatUnit,
		Act:      proto.Int32(atk),
		Def:      proto.Int32(def),
		Position: proto.Int32(pos),
	}
}

// buildSectionTrialSquad constructs synchronized SquadInput and BattleSquad for any trial/exConfigure
// section (both sectionType==3 stages and Custommadebattle trail=7).
func buildSectionTrialSquad(uid int32, sectionID int32, customIDs []int32, rejectionEnabled bool) (*combat.SquadInput, *pb.BattleSquad) {
	snap := combat.BuildTrialSquadInput(uid, customIDs, rejectionEnabled)
	agList := make([]*pb.BattleArmorGirl, 0, len(customIDs))
	pos := int32(1)
	for _, cid := range customIDs {
		if cid <= 0 {
			continue
		}
		agList = append(agList, buildCustomAGBattleUnit(cid, pos, uid))
		pos++
	}
	log.Printf("[TCP] trial section squad built: uid=%d section=%d customIDs=%v", uid, sectionID, customIDs)
	return snap, &pb.BattleSquad{
		Id:            proto.Int32(1),
		ArmorGirls:    agList,
		SupportType:   proto.Int32(0),
		SupportEnergy: proto.Int32(0),
	}
}

// buildTrialSquadForBattle（t3 战姬试用）：编队 = [会话SquadID(试用战姬)] + ExConfigure 友军。
func buildTrialSquadForBattle(uid int32, sectionID int32, squadID int32) (*pb.BattleSquad, error) {
	cfgMgr := config.GetConfigManager()
	if squadID == 0 {
		return nil, fmt.Errorf("trial squad: missing customAG id (session squadId)")
	}
	if _, ok := cfgMgr.GetCustomMadeAG(squadID); !ok {
		return nil, fmt.Errorf("trial squad: customAG %d not in CustommadeagData", squadID)
	}
	row, ok := cfgMgr.GetCustomMadeBattle(sectionID)
	if !ok || row == nil {
		return nil, fmt.Errorf("trial squad: section %d not in CustommadebattleData", sectionID)
	}
	customIDs := []int32{squadID}
	customIDs = append(customIDs, row.ExConfigure...)
	_, squad := buildSectionTrialSquad(uid, sectionID, customIDs, false)
	return squad, nil
}

// buildTrialSectionContent（t3 战姬试用）：内容真源 = CustommadebattleData_Xls（sectionId 1..8）。
func buildTrialSectionContent(sectionID int32) (sectionContent, bool) {
	cfgMgr := config.GetConfigManager()
	row, ok := cfgMgr.GetCustomMadeBattle(sectionID)
	if !ok || row == nil || row.BattleID <= 0 {
		return sectionContent{}, false
	}
	allWawe := int32(1)
	if b, ok2 := cfgMgr.GetBattle(row.BattleID); ok2 && b != nil && len(b.EnemyWave) > 0 {
		allWawe = int32(len(b.EnemyWave))
	}
	log.Printf("[TCP] EnterSection content from CustommadebattleData: section=%d battleId=%d allWawe=%d",
		sectionID, row.BattleID, allWawe)
	return sectionContent{
		curXY:          0,
		points:         nil,
		xys:            nil,
		allWawe:        allWawe,
		currentEventID: 0,
		battleID:       strconv.Itoa(int(row.BattleID)),
		fromConfig:     true,
	}, true
}

// BuildCounterfeitSectionContentForTest 伪境(6001)内容构建的测试接缝。
//
// 口径与 buildSectionContent / buildTrialSectionContent 同源：section 读
// CounterfeitcopiesData 真源的 battleId，波次读 BattleConfig.EnemyWave 长度；
// 无数据行、无 battleId、无 BattleConfig 或零波次一律 ok=false（上游 5017），
// 绝不回退序章布局。生产 6021 接线不在本函数改动范围内。
func BuildCounterfeitSectionContentForTest(sectionID int32) (string, int32, bool) {
	cfgMgr := config.GetConfigManager()
	c, ok := cfgMgr.GetCounterfeitCopy(sectionID)
	if !ok || c == nil || c.BattleID <= 0 {
		return "", 0, false
	}
	b, bok := cfgMgr.GetBattle(c.BattleID)
	if !bok || b == nil || len(b.EnemyWave) == 0 {
		return "", 0, false
	}
	return strconv.Itoa(int(c.BattleID)), int32(len(b.EnemyWave)), true
}

func buildPrologueSquadForBattle(battleID int32, uid int32) *pb.BattleSquad {
	// 序章两场战斗的试用队只认 SectionData_Xls 16000000.exConfigure：
	// 每 4 槽一场，23000101 取槽 1-4、23000201 取槽 5-8，0 是空位。
	trialCustomIDs := config.PrologueTrialCustomIDsWithFallback(prologueSectionID, battleID)
	cfgMgr := config.GetConfigManager()

	var agList []*pb.BattleArmorGirl
	for i, customID := range trialCustomIDs {
		pos := int32(i + 1)
		customCfg, _ := cfgMgr.GetCustomMadeAG(customID)
		tableID := int32(10010001)
		if customCfg != nil {
			tableID = customCfg.ArmorGirlID
		}
		agCfg, _ := cfgMgr.GetArmorGirl(tableID)

		hp := int32(8500)
		atk := int32(1250)
		def := int32(980)
		showAG := int32(100000010)
		if agCfg != nil {
			// 面板基础值 = 配表基础值 x 等级/星级缩放系数。
			// 系数按"序章战斗应在几轮内结束"标定（见 TestPrologueBattleLength）：
			// 试炼战姬 60 级 6 星，需在 3~5 轮内击破 28000 HP 的序章 BOSS。
			hp = agCfg.BaseHP * combat.PrologueHPScale
			atk = agCfg.BaseAtk * combat.PrologueAtkScale
			def = agCfg.BaseDef * combat.PrologueDefScale
			showAG = agCfg.ShowAG
		}

		var pbSkills []*pb.ArmorGirlSkill
		var skillListPb []*pb.SkillInfoDataBag
		if agCfg != nil {
			// 技能等级来自 CustommadeagData.skillLevel（各试用战姬不同，不能写死 6）
			var skillLevels []int32
			if customCfg != nil {
				skillLevels = customCfg.SkillLevel
			}
			skillsMap := combat.BuildAGSkills(tableID, skillLevels)
			for sIdx, sID := range agCfg.SkillInfo {
				slot := int32(sIdx + 1)
				lv := int32(1)
				if sIdx < len(skillLevels) && skillLevels[sIdx] > 0 {
					lv = skillLevels[sIdx]
				}
				// 协议 sumid 必须是 Skillsum id（客户端用它查 SkillsumData 取目标/段数），不是 Skilloverview id
				sumID := int32(0)
				if sk, ok := skillsMap[slot]; ok && sk != nil {
					sumID = sk.SumID
					if sk.SkillLevel > 0 {
						lv = sk.SkillLevel
					}
				}
				pbSkills = append(pbSkills, &pb.ArmorGirlSkill{
					Id:         proto.Int32(sID),
					Level:      proto.Int32(lv),
					UpdateTime: proto.String("0"),
				})
				skillListPb = append(skillListPb, &pb.SkillInfoDataBag{
					Side:      proto.String(string(combat.SidePlayerFor(uid))),
					Pos:       proto.Int32(slot),
					Skillovid: proto.Int32(sID),
					Cd:        proto.Int32(0),
					Skilllv:   proto.Int32(lv),
					Sumid:     proto.Int32(sumID),
				})
			}
		}

		// 试用战姬的等级/星级/觉醒/突破/战力/装备全部来自 CustommadeagData，不能写死
		agLevel, agStar, agAwake, agRank := int32(60), int32(6), int32(6), int32(0)
		combatVal := int32(5000)
		var equipIDs []int32
		if customCfg != nil {
			if customCfg.AGLevel > 0 {
				agLevel = customCfg.AGLevel
			}
			if customCfg.AGStar > 0 {
				agStar = customCfg.AGStar
			}
			if customCfg.AGAwake > 0 {
				agAwake = customCfg.AGAwake
			}
			agRank = customCfg.AGRank
			if customCfg.Combat > 0 {
				combatVal = customCfg.Combat
			}
			equipIDs = append(equipIDs, customCfg.EquipList...)
		}
		// 协议固定 6 个装备位
		for len(equipIDs) < 6 {
			equipIDs = append(equipIDs, 0)
		}
		if len(equipIDs) > 6 {
			equipIDs = equipIDs[:6]
		}
		// 装备数值按配表计算：主属性 -> equipsAttrs，套装属性 -> suitAttrs
		// （客户端 UIAGInfo_StrongTabCtrl 把两者都累加进加成属性）
		equipsAttrs := []*pb.PropVal{}
		suitAttrs := []*pb.PropVal{}
		if ea, sa := cfgMgr.BuildEquipAttrs(equipIDs); true {
			for _, p := range ea {
				equipsAttrs = append(equipsAttrs, &pb.PropVal{PropEnum: proto.Int32(p.PropEnum), Value: proto.Int32(p.Value)})
			}
			for _, p := range sa {
				suitAttrs = append(suitAttrs, &pb.PropVal{PropEnum: proto.Int32(p.PropEnum), Value: proto.Int32(p.Value)})
			}
			// 装备必须真正参与战斗，不能只发给客户端做显示。
			// 叠加口径走 game.ApplyEquipProps（唯一实现）：这里【不得】再有第二份 switch，
			// 否则公式一改就是"战斗对、试用队错"的双源。
			hp, atk, def, _ = game.ApplyEquipProps(hp, atk, def, 0, ea, sa)
		}
		agNote := fmt.Sprintf("table:%d", tableID)
		if agCfg != nil {
			agNote = agCfg.Note
		}
		log.Printf("[TCP] 编队战姬 %s(pos%d) 等级=%d 星级=%d 觉醒=%d 突破=%d 战力=%d 装备=%v 主属性=%v 套装=%v",
			agNote, pos, agLevel, agStar, agAwake, agRank, combatVal, equipIDs, fmtPropList(equipsAttrs), fmtPropList(suitAttrs))

		favorability := int32(0)
		favorTime := int64(0)
		favorType := int32(0)
		favorProps := config.GetFavorManager().GetFavorAttrs(tableID, favorability, favorTime)
		favorAttrs := []*pb.PropVal{}
		for _, p := range favorProps {
			favorAttrs = append(favorAttrs, &pb.PropVal{PropEnum: proto.Int32(p.PropEnum), Value: proto.Int32(p.Value)})
		}

		attrs := []*pb.PropVal{
			{PropEnum: proto.Int32(1), Value: proto.Int32(atk)},
			{PropEnum: proto.Int32(2), Value: proto.Int32(def)},
			{PropEnum: proto.Int32(3), Value: proto.Int32(110)},
			{PropEnum: proto.Int32(4), Value: proto.Int32(hp)},
		}

		base := &pb.ArmorGirlInfo{
			Id:      proto.Int32(pos),
			TableId: proto.Int32(tableID),
			IsLock:  proto.Bool(true),
			LevelExp: &pb.LevelExp{
				Level:  proto.Int32(agLevel),
				CurExp: proto.Int32(0),
				MaxExp: proto.Int32(10000),
			},
			Star:              proto.Int32(agStar),
			Skills:            pbSkills,
			BasicAttrs:        attrs,
			EquipsAttrs:       equipsAttrs,
			SuitAttrs:         suitAttrs,
			CoreAttrs:         game.CoreAttrsPropValsFor(tableID),
			SkillsAttrs:       game.SkillAttrsPropValsFor(tableID),
			CurPower:          proto.Int32(hp),
			PowerUnixTs:       proto.Int32(0),
			Equips:            equipIDs,
			Combat:            proto.Int32(combatVal),
			GetTime:           proto.Int32(0),
			Favorability:      proto.Int32(favorability),
			LastAttrs:         attrs,
			AwakeLevel:        proto.Int32(agAwake),
			Rank:              proto.Int32(agRank),
			RankAttrs:         game.RankAttrsPropValsFor(tableID, agRank),
			Mask:              proto.Int32(0),
			FashionId:         proto.Int32(tableID * 10),
			InPVP:             proto.Int32(0),
			UpdateTime:        proto.String("0"),
			FavorAttrs:        favorAttrs,
			FavorRemouldAttrs: []*pb.FavorProp{},
			FavorType:         proto.Int32(favorType),
			FavorTime:         proto.Int32(int32(favorTime)),
		}

		combatUnit := &pb.CombatUnitDataBag{
			Side:       proto.String(string(combat.SidePlayerFor(uid))),
			Id:         proto.Int32(tableID),
			Showid:     proto.Int32(showAG),
			Pos:        proto.Int32(pos),
			Hp:         proto.Int32(hp),
			Maxhp:      proto.Int32(hp),
			Cp:         proto.Int32(100),
			Shield:     proto.Int32(0),
			Proceeding: proto.Float32(0.0),
			Skilllist:  skillListPb,
			Level:      proto.Int32(60),
			Isag:       proto.Bool(true),
			Iselite:    proto.Bool(false),
			Mask:       proto.Int32(0),
			Weary:      proto.Int32(0),
			Life:       proto.Int32(1),
			// 序章回退编队是面板快照，不是战斗会话：此刻确实没有 buff。
			Showbufflist: combat.EmptyBuffStateBag(combat.SidePlayerFor(uid), pos),
		}

		agList = append(agList, &pb.BattleArmorGirl{
			Base:     base,
			Ag:       combatUnit,
			Act:      proto.Int32(atk),
			Def:      proto.Int32(def),
			Position: proto.Int32(pos),
		})
	}

	return &pb.BattleSquad{
		Id:            proto.Int32(1),
		ArmorGirls:    agList,
		SupportType:   proto.Int32(0),
		SupportEnergy: proto.Int32(0),
	}
}

func defaultSupportGirlEnergy(uid int32) []*pb.SupportGirlEnergy {
	return []*pb.SupportGirlEnergy{
		{
			Side:   proto.String(string(combat.SidePlayerFor(uid))),
			Energy: proto.Int32(100),
			Girl:   []*pb.SupportGirl{},
			Used:   []int32{},
		},
	}
}
