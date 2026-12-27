package handler

// Wave 5B / Wave 6：单人 RTA 宗师级 AI 影子对手档案与全 172 角色池 4 阶段 BP 战术引擎。
//
// 硬约束：
//   - 严禁读取或写入真实存档 *storage.Store（人类机库与 recentBan 仅通过 rtaBotBPContext 只读快照传入）；
//   - 全角色池开放全部 172 名合法可出战战姬（3★ 23 / 4★ 48 / 5★非SP 85 / SP 16），
//     通过 game.IsRTABotLegalTableID 严守 element>0 && len(skillInfo)>=3 && agrank>0（拦截 9 名占位/试用卡）；
//   - 内置 8 套高协同体系蓝图（含 2 套纯 3★/4★「下克上」零 5★ 阵容），支持按人类 BP 动态克制选人与队内精确配速梯度；
//   - 全流程强制校验 cfg.AreArmorGirlsSameAGConflict（5 条通道拦截 10040012 <-> 10040013 等互斥同体）；
//   - 严禁伪造榜单排名（Rank=0，搭配 PlacementNum=0, PlacementAll=10 走合法定级展示）；
//   - Pick 产出必须通过 game.RTABotPickForUnit 生成，保证选人卡片与战中快照同源。

import (
	"math/rand"
	"sort"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
)

const (
	// Wave 6 全 8 套协同体系蓝图 + 第 9 套全 172 池自由百搭强阵策略
	rtaBotStrategyLowStarPerpetual = "lowstar_perpetual"  // 纯蓝紫·下克上永动清场流（零5★）
	rtaBotStrategyLowStarSuppress  = "lowstar_suppress"   // 纯蓝紫·极速压制+盾反铁阵（零5★）
	rtaBotStrategyImmortalCounter  = "immortal_counter"   // 4★夏洛蒂+SP 不屈残血反杀阵
	rtaBotStrategySpeedCleave      = "speed_cleave"       // 一速双核核爆 Cleave 阵
	rtaBotStrategyDotDetonate      = "dot_detonate"       // 极速腐蚀/烧伤/裂电 DoT 引爆核
	rtaBotStrategyTempoControl     = "tempo_control"      // 绝时封锁·无解先手控制链
	rtaBotStrategyCounterBruiser   = "counter_bruiser"    // 高护盾保护+反外反击阵地战
	rtaBotStrategyBerserkLowHP     = "berserk_lowhp"      // 烧血狂战士·低血高穿收割阵
	rtaBotStrategyOpenMetaWildcard = "open_meta_wildcard" // 全 172 池自由百搭强阵（无固定绑定核心）

	rtaBotProfileDefaultPlatform = "bilibili"
	rtaBotProfileDefaultHead     = int32(2000)
	rtaBotProfileDefaultIcon     = int32(4001)
	rtaBotProfileDefaultLevel    = int32(60)
	rtaBotProfileGUIDStart       = int32(900001)
	rtaBotGrandmasterGuildName   = "奥托露娜骑士团"

	rtaBotCarolineTableID = int32(10000023) // 卡罗琳（#114 §2.4：避免放 1 号位防回退路径自指）

	// 受控确定性抖动阶段标签（保证同局同一阶段稳定、不同阶段独立、不同 seed 轮换）
	rtaBotJitterPhasePreBan uint64 = 1
	rtaBotJitterPhasePick   uint64 = 2
	rtaBotJitterPhaseBan2   uint64 = 3
)

// rtaHumanPowerSummary 为 Track C 传入的人类账号只读练度/定级/连败摘要（不包含 store 引用）。
type rtaHumanPowerSummary struct {
	HasData           bool
	Top6AvgCombat     int32
	Top6MaxSpeed      int32
	Top6AvgResearchLv int32
	Top6OathCount     int
	RecentLossStreak  int
	PlacementNum      int32
	PlacementAll      int32
}

// rtaBotRecentHistory 记录最近几场单人 RTA 对手用过的策略、展示名、己方战姬与人类公开亮牌，用于跨局防重复与公平记忆。
type rtaBotRecentHistory struct {
	Lineups            rtaLineupHistory
	Strategies         []string
	Names              []string
	HeroTableIDs       []int32
	HumanObservedPicks []int32
}

// rtaBotProfile 保存单场单人 RTA AI 影子对手的只读展示档案与选人构筑状态。
type rtaBotProfile struct {
	recentLineups         rtaLineupHistory
	draftSwitched         bool   // one transition per live draft
	UID                   int32  // 负数虚拟 UID（由 RTACoordinator 分配，如 -100001）
	Platform              string // 对齐人类平台（默认 "bilibili"）
	Name                  string // 展示名（如 "白银骑士团参谋"，严格 <= 8 字）
	GuildName             string
	Head                  int32 // 合法头像框（兜底 2000）
	Icon                  int32 // 合法头像（兜底 4001）
	Level                 int32 // 60
	Score                 int32 // 贴合人类分数展示
	Rank                  int32 // 0（搭配 PlacementNum=0, PlacementAll=10 避免伪造排名/0名）
	PlacementNum          int32
	PlacementAll          int32
	RecentBan             []int32
	Tier                  rtaBotTier                          // 难度档位：0=宗师(Grandmaster/Lv0), 1=巅峰(Apex/Lv5), 2=神域(Mythic/Lv10), 3=新锐(Rookie), 4=精锐(Veteran)
	Strategy              string                              // 当前战术蓝图或自由选人策略
	MatchSeed             int64                               // 局内确定性随机种子（0 表示测试手构无抖动兼容模式）
	NextGUID              int32                               // 虚拟战姬 GUID 计数器（900001 起）
	BuildByGUID           map[int32]game.RTABotBuildArchetype // 已选战姬 GUID -> 套装模板
	SpeedPriorityByGUID   map[int32]int                       // 已选战姬 GUID -> 队内配速梯度（1=1速..4=尾速）
	SlowBuildByGUID       map[int32]bool                      // 已选战姬 GUID -> 是否慢速沉底反击/自拉条构筑
	MaxSpeedByGUID        map[int32]int32                     // 已选战姬 GUID -> 可选速度上限
	AdaptiveMaxSpeed      int32                               // 自适应对局速度上限（应用于非慢核单位；0 表示不额外封顶）
	RecentHeroIDs         []int32                             // 最近对局出现过的战姬表 ID（供跨局选人降权去重）
	AdaptiveWildcard      bool                                // Apex/Mythic 高段位 ~25% 百搭变阵开关
	BuildVariantByTableID map[int32]int32                     // 战前由 MatchSeed 锁定的热门战姬合法出装变体（整局只读）
}

// PlayerCard 把 Bot 档案投影为客户端 RTAPLAYER 卡片结构。
func (p *rtaBotProfile) PlayerCard() *pb.RTAPlayerData {
	if p == nil {
		return nil
	}
	platform := p.Platform
	if platform == "" {
		platform = rtaBotProfileDefaultPlatform
	}
	head := p.Head
	if head <= 0 {
		head = rtaBotProfileDefaultHead
	}
	icon := p.Icon
	if icon <= 0 {
		icon = rtaBotProfileDefaultIcon
	}
	score := p.Score
	if score <= 0 {
		score = rtaSettingInt("initPoint", rtaDefaultInitPoint)
	}
	placementAll := p.PlacementAll
	if placementAll <= 0 {
		placementAll = rtaSettingInt("placementNum", rtaDefaultPlacementAll)
	}
	var recentBan []int32
	if len(p.RecentBan) > 0 {
		recentBan = append([]int32(nil), p.RecentBan...)
	}
	return &pb.RTAPlayerData{
		Server:       platform,
		Name:         p.Name,
		GuildName:    p.GuildName,
		Head:         head,
		Icon:         icon,
		UID:          p.UID,
		Rank:         p.Rank,
		Score:        score,
		RecentBan:    recentBan,
		PlacementNum: p.PlacementNum,
		PlacementAll: placementAll,
	}
}

type rtaBotRole uint8

const (
	rtaRoleOpener rtaBotRole = iota + 1
	rtaRoleDPS
	rtaRoleBruiser
	rtaRoleHealer
)

type rtaBotMetaTag uint32

const (
	rtaTagOpener  rtaBotMetaTag = 1 << iota
	rtaTagDispel                // 驱散/削韧/控条
	rtaTagBurst                 // 高倍率收割/爆发
	rtaTagCounter               // 反击/前排承伤
	rtaTagCleanse               // 净化/治疗/保核
	rtaTagSP                    // SP 顶级核心
	rtaTagDoT                   // 持续伤害/引爆
	rtaTagCDReset               // 减CD/再动协同
)

type rtaBotMetaEntry struct {
	TableID       int32
	Role          rtaBotRole
	Archetype     game.RTABotBuildArchetype
	TierScore     int32 // 85..100
	SpeedPriority int   // 默认队内出手梯度（1..4）
	Tags          rtaBotMetaTag
	Strategies    []string
}

type rtaBotBlueprintSlot struct {
	TableID       int32
	Archetype     game.RTABotBuildArchetype
	SpeedPriority int   // 1=一速先手 > 2=二速驱散/破防/拉条 > 3=三速再动/减CD/副核 > 4=四速收割主C
	SlowBuild     bool  // true 表示反击/铁桶/自拉条慢核，不强套速度鞋与配速阶梯
	MaxSpeed      int32 // 可选速度上限（0 表示不限）
}

type rtaBotBlueprint struct {
	ID               string
	Name             string
	PureLowStar      bool    // true 表示纯 3★/4★ 下克上阵容（优先严格只选 rare<=4）
	Apex             bool    // true 表示巅峰 Apex 蓝图
	SpeedGap         int32   // 可选队内紧凑配速间隔（0 则沿用默认 10000）
	PreferredPreBans []int32 // 可选体系天敌优先预禁表（Apex 蓝图使用）
	Core             []rtaBotBlueprintSlot
	Flex             []rtaBotBlueprintSlot
}

// rtaBotBlueprints 定义 #114/#115 核实的 8 套高协同体系蓝图（每套内部零 sameAg 冲突，含 2 套纯 3★/4★ 下克上）。
var rtaBotBlueprints = []rtaBotBlueprint{
	{
		ID:          rtaBotStrategyLowStarPerpetual,
		Name:        "纯蓝紫·下克上永动清场流",
		PureLowStar: true,
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000079, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 1},      // 缇米(3★) 1速全拉30%+必闪
			{TableID: 10000063, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 2},      // 爱丽丝(4★) 2速再动+攻强
			{TableID: 10000023, Archetype: game.RTABotArchetypeCritCycleSupport, SpeedPriority: 3}, // 卡罗琳(3★) 3速满暴减3CD
			{TableID: 10000064, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4},    // 格蕾丝(3★) 4速无限大炮
			{TableID: 10000058, Archetype: game.RTABotArchetypeCritCycleSupport, SpeedPriority: 4}, // 千早(4★) 抗Ban副核破甲再动
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000059, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 1}, // 千岁(4★) 123速
			{TableID: 10000094, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 安杰丽卡(4★)
			{TableID: 10000098, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 3},   // 莫丽丝(4★)
			{TableID: 10040021, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 轰雷(4★)
			{TableID: 10000019, Archetype: game.RTABotArchetypeAtkHealer, SpeedPriority: 2},     // 奈莎(4★)
			{TableID: 10000071, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 3},   // 夏洛蒂(4★)
		},
	},
	{
		ID:          rtaBotStrategyLowStarSuppress,
		Name:        "纯蓝紫·极速压制盾反铁阵",
		PureLowStar: true,
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000059, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 1}, // 千岁(4★) 123速点杀封技能
			{TableID: 10000094, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 安杰丽卡(4★) 双推拉+驱散破甲
			{TableID: 10000098, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 3},   // 莫丽丝(4★) 全清+单拉50%-1CD
			{TableID: 10000055, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 4},     // 德拉(4★) 反击群晕
			{TableID: 10000016, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 3},     // 防卫蜘蛛菲蒂(4★) 全驱全清减伤
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000157, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4},       // 薇拉(4★) 防御固伤嘲讽
			{TableID: 10000071, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 3},   // 夏洛蒂(4★) 不屈救场
			{TableID: 10000006, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 3},   // 玛格特(3★) 2CD群净
			{TableID: 10000014, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},   // 温妮(3★) 3T免疫
			{TableID: 10040021, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 轰雷(4★)
			{TableID: 10000064, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4}, // 格蕾丝(3★)
		},
	},
	{
		ID:   rtaBotStrategyImmortalCounter,
		Name: "不屈残血反杀阵",
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000192, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 1},    // SP格蕾丝 保护净化拉条
			{TableID: 10000071, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},    // 夏洛蒂(4★) 全体不屈+残血自拉
			{TableID: 10000215, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 3}, // SP蕾拉 1血70%反击+复活
			{TableID: 10000220, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4},  // SP苏利尔 护主不屈清扫
			{TableID: 10000197, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},    // SP米尔维斯 禁暴高速净化
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000217, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 3},
			{TableID: 10000004, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4},
			{TableID: 10000185, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},
			{TableID: 10000068, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 3},
		},
	},
	{
		ID:   rtaBotStrategySpeedCleave,
		Name: "一速双核核爆 Cleave 阵",
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000120, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 1},   // 克拉丽丝 118速单拉80%+攻大爆伤
			{TableID: 10000063, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 2},   // 爱丽丝(4★) 再动+攻强
			{TableID: 10000090, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 希里乌斯 121速高速爆杀
			{TableID: 10000003, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4}, // 梅尔 群体追击+大招翻倍
			{TableID: 10000004, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // SP妮欧 70%穿甲+重置大招
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000126, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 2},
			{TableID: 10000112, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},
			{TableID: 10000075, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3},
			{TableID: 10000193, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4},
			{TableID: 10000043, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3},
		},
	},
	{
		ID:   rtaBotStrategyDotDetonate,
		Name: "极速 DoT 引爆核",
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000102, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1}, // 死亡苏利尔 120速AoE烧伤
			{TableID: 10000056, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2}, // 卡西(4★) 117速驱散+4层电击
			{TableID: 10000096, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2}, // 洛可(3★) 2层腐蚀+延弱化+追加
			{TableID: 10040051, Archetype: game.RTABotArchetypeDebuffCleave, SpeedPriority: 3}, // 紫灵心 198%电击引爆+全拉25%
			{TableID: 10000143, Archetype: game.RTABotArchetypeNoCritAtkDoT, SpeedPriority: 4}, // 卡尔米亚 禁暴纯攻100%穿甲引爆
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000038, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3},
			{TableID: 10000112, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},
			{TableID: 10000062, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},
			{TableID: 10000191, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},
		},
	},
	{
		ID:   rtaBotStrategyTempoControl,
		Name: "绝时封锁先手控制链",
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000115, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},  // 阿黛拉 122速全驱+延CD3T
			{TableID: 10000222, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // SP狸鞠 时序封锁+束缚
			{TableID: 10040012, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 晓美焰 118速减速束缚延CD
			{TableID: 10000062, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 3},  // 伊莎贝尔 全清增益+禁强化破甲
			{TableID: 10000004, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4}, // SP妮欧 控场终结核（保输出）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000185, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 3},
			{TableID: 10000191, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},
			{TableID: 10000009, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},
			{TableID: 10000193, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4},
			{TableID: 10000112, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},
		},
	},
	{
		ID:   rtaBotStrategyCounterBruiser,
		Name: "高护盾保护反击铁桶阵",
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000219, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 1},        // SP普莉希亚 预套9000护盾
			{TableID: 10000014, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},    // 温妮(3★) 全队3T免疫
			{TableID: 10000068, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 3},        // 杰西 开局保护+70%穿甲反击
			{TableID: 10000198, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4},        // SP希尔维娅 反制反击+防御穿甲核
			{TableID: 10000217, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 3}, // SP维多利亚 援护反击拉20%
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000006, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},
			{TableID: 10000157, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4},
			{TableID: 10000055, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 4},
			{TableID: 10000138, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 3},
			{TableID: 10000156, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 3},
		},
	},
	{
		ID:   rtaBotStrategyBerserkLowHP,
		Name: "烧血狂战士低血高穿阵",
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000221, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 1},    // SP纱卡布拉 压血换全队贯穿+拉条
			{TableID: 10000217, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 2}, // SP维多利亚 保护减伤+援护连携
			{TableID: 10000074, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 3}, // 胡桃(4★) 锁血35%+残血驱2斩杀
			{TableID: 10000057, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 4}, // 千羽(4★) 残血提速+击杀拉50%
			{TableID: 10000215, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 3}, // SP蕾拉 残血70%反击+不屈复活
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000071, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},
			{TableID: 10000197, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},
			{TableID: 10000046, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 4},
			{TableID: 10000009, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},
		},
	},
}

var rtaBotBlueprintByID = func() map[string]rtaBotBlueprint {
	m := make(map[string]rtaBotBlueprint, len(rtaBotBlueprints))
	for _, bp := range rtaBotBlueprints {
		m[bp.ID] = bp
	}
	return m
}()

// rtaBotCuratedPool 收录顶级 5★/SP 及 16 名核验 3★/4★ 蓝紫战神，供 PreBan 威胁评估与全池协同评分使用。
// 注意：不含 10040013（眼镜晓美焰）以免与池内 10040012（晓美焰）产生内部 sameAg 冲突；10040013 仍在 172 全角色池内合法可选。
var rtaBotCuratedPool = []rtaBotMetaEntry{
	// === 一速/控场/拉条先手（Opener） ===
	{TableID: 10000112, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 100, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagDispel, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyTempoControl, rtaBotStrategyDotDetonate}},
	{TableID: 10000115, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 99, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagDispel | rtaTagCDReset, Strategies: []string{rtaBotStrategyTempoControl}},
	{TableID: 10000120, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeSpeedOpener, TierScore: 99, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave}},
	{TableID: 10000222, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 99, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDispel | rtaTagSP, Strategies: []string{rtaBotStrategyTempoControl}},
	{TableID: 10000191, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 98, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDispel | rtaTagSP, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyTempoControl}},
	{TableID: 10000009, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 97, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDispel | rtaTagSP, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyTempoControl, rtaBotStrategyBerserkLowHP}},
	{TableID: 10000192, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeSpeedOpener, TierScore: 97, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagCleanse | rtaTagSP, Strategies: []string{rtaBotStrategyImmortalCounter}},
	{TableID: 10000221, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeSpeedOpener, TierScore: 96, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagBurst | rtaTagSP, Strategies: []string{rtaBotStrategyBerserkLowHP, rtaBotStrategyTempoControl}},
	{TableID: 10040012, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 96, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDispel | rtaTagCDReset, Strategies: []string{rtaBotStrategyTempoControl}},
	{TableID: 10000102, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 96, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagDoT, Strategies: []string{rtaBotStrategyDotDetonate}},
	{TableID: 10000062, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 95, SpeedPriority: 3, Tags: rtaTagOpener | rtaTagDispel, Strategies: []string{rtaBotStrategyTempoControl, rtaBotStrategyDotDetonate}},
	{TableID: 10000063, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeSpeedOpener, TierScore: 97, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagCDReset, Strategies: []string{rtaBotStrategyLowStarPerpetual, rtaBotStrategySpeedCleave}},
	{TableID: 10000079, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeSpeedOpener, TierScore: 94, SpeedPriority: 1, Tags: rtaTagOpener, Strategies: []string{rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000023, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeCritCycleSupport, TierScore: 94, SpeedPriority: 3, Tags: rtaTagOpener | rtaTagCDReset, Strategies: []string{rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000094, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 93, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDispel, Strategies: []string{rtaBotStrategyLowStarSuppress, rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000056, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 93, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDoT | rtaTagDispel, Strategies: []string{rtaBotStrategyDotDetonate}},
	{TableID: 10000096, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 92, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDoT, Strategies: []string{rtaBotStrategyDotDetonate}},
	{TableID: 10000042, Role: rtaRoleOpener, Archetype: game.RTABotArchetypeDebuffOpener, TierScore: 91, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagDispel, Strategies: []string{rtaBotStrategyTempoControl}},

	// === 爆发主核 / SP 收割 / 低星神 C（DPS） ===
	{TableID: 10000004, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 100, SpeedPriority: 3, Tags: rtaTagBurst | rtaTagSP | rtaTagCDReset, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyTempoControl}},
	{TableID: 10000193, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 99, SpeedPriority: 4, Tags: rtaTagBurst | rtaTagSP, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyCounterBruiser, rtaBotStrategyTempoControl}},
	{TableID: 10000220, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 98, SpeedPriority: 4, Tags: rtaTagBurst | rtaTagSP, Strategies: []string{rtaBotStrategyImmortalCounter}},
	{TableID: 10000090, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 97, SpeedPriority: 3, Tags: rtaTagOpener | rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave}},
	{TableID: 10000003, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 97, SpeedPriority: 4, Tags: rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave}},
	{TableID: 10040051, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeDebuffCleave, TierScore: 97, SpeedPriority: 3, Tags: rtaTagBurst | rtaTagDoT | rtaTagDispel, Strategies: []string{rtaBotStrategyDotDetonate}},
	{TableID: 10000143, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeNoCritAtkDoT, TierScore: 96, SpeedPriority: 4, Tags: rtaTagBurst | rtaTagDoT, Strategies: []string{rtaBotStrategyDotDetonate}},
	{TableID: 10000126, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 96, SpeedPriority: 2, Tags: rtaTagOpener | rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave}},
	{TableID: 10000075, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 95, SpeedPriority: 3, Tags: rtaTagOpener | rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyTempoControl}},
	{TableID: 10000059, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 96, SpeedPriority: 1, Tags: rtaTagOpener | rtaTagBurst, Strategies: []string{rtaBotStrategyLowStarSuppress, rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000064, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 94, SpeedPriority: 4, Tags: rtaTagBurst | rtaTagCDReset, Strategies: []string{rtaBotStrategyLowStarPerpetual, rtaBotStrategyLowStarSuppress}},
	{TableID: 10000058, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeCritCycleSupport, TierScore: 94, SpeedPriority: 4, Tags: rtaTagBurst | rtaTagCDReset, Strategies: []string{rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000074, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeLifestealCarry, TierScore: 94, SpeedPriority: 3, Tags: rtaTagBurst | rtaTagDispel, Strategies: []string{rtaBotStrategyBerserkLowHP}},
	{TableID: 10000057, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeLifestealCarry, TierScore: 93, SpeedPriority: 4, Tags: rtaTagBurst, Strategies: []string{rtaBotStrategyBerserkLowHP}},
	{TableID: 10040021, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 93, SpeedPriority: 3, Tags: rtaTagBurst | rtaTagOpener, Strategies: []string{rtaBotStrategyLowStarPerpetual, rtaBotStrategyLowStarSuppress}},
	{TableID: 10000043, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 94, SpeedPriority: 3, Tags: rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave}},
	{TableID: 10000077, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 92, SpeedPriority: 4, Tags: rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave, rtaBotStrategyTempoControl}},
	{TableID: 10040052, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 91, SpeedPriority: 4, Tags: rtaTagBurst, Strategies: []string{rtaBotStrategySpeedCleave}},
	{TableID: 10000038, Role: rtaRoleDPS, Archetype: game.RTABotArchetypeSpeedBurstDPS, TierScore: 91, SpeedPriority: 3, Tags: rtaTagBurst | rtaTagDoT, Strategies: []string{rtaBotStrategyDotDetonate}},

	// === 反击半肉 / 防御护盾铁桶（Bruiser） ===
	{TableID: 10000215, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeCounterBruiser, TierScore: 99, SpeedPriority: 3, Tags: rtaTagCounter | rtaTagBurst | rtaTagSP, Strategies: []string{rtaBotStrategyImmortalCounter, rtaBotStrategyBerserkLowHP}},
	{TableID: 10000217, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeCounterBruiser, TierScore: 98, SpeedPriority: 2, Tags: rtaTagCounter | rtaTagBurst | rtaTagSP, Strategies: []string{rtaBotStrategyCounterBruiser, rtaBotStrategyBerserkLowHP, rtaBotStrategyImmortalCounter}},
	{TableID: 10000198, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeDefTank, TierScore: 98, SpeedPriority: 4, Tags: rtaTagCounter | rtaTagBurst | rtaTagSP, Strategies: []string{rtaBotStrategyCounterBruiser}},
	{TableID: 10000219, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeDefTank, TierScore: 97, SpeedPriority: 1, Tags: rtaTagCounter | rtaTagSP, Strategies: []string{rtaBotStrategyCounterBruiser}},
	{TableID: 10000068, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeDefTank, TierScore: 96, SpeedPriority: 3, Tags: rtaTagCounter, Strategies: []string{rtaBotStrategyCounterBruiser, rtaBotStrategyImmortalCounter}},
	{TableID: 10000055, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeHPBruiser, TierScore: 94, SpeedPriority: 4, Tags: rtaTagCounter, Strategies: []string{rtaBotStrategyLowStarSuppress, rtaBotStrategyCounterBruiser}},
	{TableID: 10000016, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeHPBruiser, TierScore: 93, SpeedPriority: 3, Tags: rtaTagCounter | rtaTagDispel | rtaTagCleanse, Strategies: []string{rtaBotStrategyLowStarSuppress}},
	{TableID: 10000157, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeDefTank, TierScore: 93, SpeedPriority: 4, Tags: rtaTagCounter, Strategies: []string{rtaBotStrategyLowStarSuppress, rtaBotStrategyCounterBruiser}},
	{TableID: 10000138, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeCounterBruiser, TierScore: 94, SpeedPriority: 3, Tags: rtaTagCounter, Strategies: []string{rtaBotStrategyCounterBruiser}},
	{TableID: 10000156, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeCounterBruiser, TierScore: 93, SpeedPriority: 3, Tags: rtaTagCounter, Strategies: []string{rtaBotStrategyCounterBruiser}},
	{TableID: 10000069, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeCounterBruiser, TierScore: 91, SpeedPriority: 3, Tags: rtaTagCounter, Strategies: []string{rtaBotStrategyCounterBruiser}},
	{TableID: 10000046, Role: rtaRoleBruiser, Archetype: game.RTABotArchetypeHPBruiser, TierScore: 92, SpeedPriority: 4, Tags: rtaTagCounter | rtaTagBurst, Strategies: []string{rtaBotStrategyBerserkLowHP}},

	// === 净化 / 不屈 / 减CD治疗（Healer） ===
	{TableID: 10000197, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 98, SpeedPriority: 2, Tags: rtaTagCleanse | rtaTagSP, Strategies: []string{rtaBotStrategyImmortalCounter, rtaBotStrategyBerserkLowHP}},
	{TableID: 10000185, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 97, SpeedPriority: 3, Tags: rtaTagCleanse | rtaTagSP | rtaTagCDReset, Strategies: []string{rtaBotStrategyTempoControl, rtaBotStrategyImmortalCounter}},
	{TableID: 10000071, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 96, SpeedPriority: 2, Tags: rtaTagCleanse, Strategies: []string{rtaBotStrategyImmortalCounter, rtaBotStrategyLowStarSuppress, rtaBotStrategyBerserkLowHP}},
	{TableID: 10000098, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 95, SpeedPriority: 3, Tags: rtaTagCleanse | rtaTagCDReset, Strategies: []string{rtaBotStrategyLowStarSuppress, rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000019, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeAtkHealer, TierScore: 93, SpeedPriority: 2, Tags: rtaTagCleanse, Strategies: []string{rtaBotStrategyLowStarPerpetual}},
	{TableID: 10000014, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 92, SpeedPriority: 2, Tags: rtaTagCleanse, Strategies: []string{rtaBotStrategyCounterBruiser, rtaBotStrategyLowStarSuppress}},
	{TableID: 10000006, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 91, SpeedPriority: 2, Tags: rtaTagCleanse, Strategies: []string{rtaBotStrategyCounterBruiser, rtaBotStrategyLowStarSuppress}},
	{TableID: 10000100, Role: rtaRoleHealer, Archetype: game.RTABotArchetypeSpeedHealer, TierScore: 90, SpeedPriority: 3, Tags: rtaTagCleanse, Strategies: []string{rtaBotStrategyCounterBruiser}},
}

var rtaBotMetaByID = func() map[int32]rtaBotMetaEntry {
	m := make(map[int32]rtaBotMetaEntry, len(rtaBotCuratedPool))
	for _, e := range rtaBotCuratedPool {
		m[e.TableID] = e
	}
	return m
}()

var rtaBotDisplayNames = []string{
	"白银骑士团参谋",
	"七武士剑道教官",
	"净化者特勤队长",
	"天之刃强袭指挥",
	"阵线王牌飞行员",
	"纳诺克斯锻银卫",
	"锻米尔才思导师",
	"卫戍特派战术官",
}

// rtaBotStrategies 包含全部 8 套协同体系蓝图 + 第 9 套全 172 池自由百搭强阵策略。
var rtaBotStrategies = []string{
	rtaBotStrategyLowStarPerpetual,
	rtaBotStrategyLowStarSuppress,
	rtaBotStrategyImmortalCounter,
	rtaBotStrategySpeedCleave,
	rtaBotStrategyDotDetonate,
	rtaBotStrategyTempoControl,
	rtaBotStrategyCounterBruiser,
	rtaBotStrategyBerserkLowHP,
	rtaBotStrategyOpenMetaWildcard,
}

var rtaBotRecentBanPool = []int32{
	10000112, 10000004, 10000193, 10000191,
	10000115, 10000120, 10000222, 10000215,
	10000217, 10000198, 10000197, 10000185,
}

// newRTABotProfile 生成单局 AI 影子对手档案（确定性 seed 驱动，按分段加权抽取宗师/巅峰/神域档位，不读写真实存档）。
func newRTABotProfile(botUID int32, platform string, humanScore int32, cfg *config.ConfigManager, seed int64) *rtaBotProfile {
	return newRTABotProfileWithTier(botUID, platform, humanScore, cfg, seed, 0)
}

// newRTABotProfileWithTier 生成单局 AI 影子对手档案；tierOverride: 0=分段加权自动, 1=强制Grandmaster(Lv0), 2=强制Apex(Lv5), 3=强制Mythic(Lv10), 4=强制Rookie, 5=强制Veteran。
func newRTABotProfileWithTier(botUID int32, platform string, humanScore int32, cfg *config.ConfigManager, seed int64, tierOverride int) *rtaBotProfile {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if platform == "" {
		platform = rtaBotProfileDefaultPlatform
	}
	baseScore := humanScore
	if baseScore <= 0 {
		baseScore = rtaSettingInt("initPoint", rtaDefaultInitPoint)
	}
	matchSeed := deriveRTABotMatchSeed(botUID, seed)
	tier := rtaBotRollTierDeterministic(matchSeed, baseScore, tierOverride)
	return buildRTABotProfileCore(botUID, platform, baseScore, cfg, matchSeed, tier, 0, rtaBotRecentHistory{}, false)
}

// newRTABotProfileAdaptive 生成渐进自适应 5 档 AI 影子对手档案（融合分数、人类练度、定级进度、连败保护与跨局防重复）。
// tierOverride: 0=自适应自动, 1=GM, 2=Apex, 3=Mythic, 4=Rookie, 5=Veteran。
func newRTABotProfileAdaptive(
	botUID int32,
	platform string,
	humanScore int32,
	cfg *config.ConfigManager,
	seed int64,
	tierOverride uint8,
	power rtaHumanPowerSummary,
	hist rtaBotRecentHistory,
) *rtaBotProfile {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if platform == "" {
		platform = rtaBotProfileDefaultPlatform
	}
	baseScore := humanScore
	if baseScore <= 0 {
		baseScore = rtaSettingInt("initPoint", rtaDefaultInitPoint)
	}
	matchSeed := deriveRTABotMatchSeed(botUID, seed)
	tier := rtaBotRollTierAdaptive(matchSeed, baseScore, tierOverride, power)
	adaptiveMaxSpd := rtaBotAdaptiveMaxSpeed(tier, baseScore, power)
	adaptiveWildcard := tier.isApexOrHigher() && rtaBotRollAdaptiveWildcard(matchSeed)
	return buildRTABotProfileCore(botUID, platform, baseScore, cfg, matchSeed, tier, adaptiveMaxSpd, hist, adaptiveWildcard)
}

func deriveRTABotMatchSeed(botUID int32, seed int64) int64 {
	matchSeed := seed
	if matchSeed == 0 {
		matchSeed = int64(uint64(uint32(botUID))*0x9e3779b97f4a7c15 ^ 0x517cc1b727220a95)
		if matchSeed == 0 {
			matchSeed = 0x517cc1b727220a95
		}
	}
	return matchSeed
}

func pickRTABotStrategyWithAntiRepeat(rng *rand.Rand, pool []string, recent []string) string {
	if len(pool) == 0 {
		return rtaBotStrategySpeedCleave
	}
	if len(recent) > 0 {
		recentSet := make(map[string]bool, len(recent))
		for _, s := range recent {
			if s != "" {
				recentSet[s] = true
			}
		}
		fresh := make([]string, 0, len(pool))
		for _, cand := range pool {
			if !recentSet[cand] {
				fresh = append(fresh, cand)
			}
		}
		if len(fresh) > 0 {
			return fresh[rng.Intn(len(fresh))]
		}
	}
	return pool[rng.Intn(len(pool))]
}

func buildRTABotProfileCore(
	botUID int32,
	platform string,
	baseScore int32,
	cfg *config.ConfigManager,
	matchSeed int64,
	tier rtaBotTier,
	adaptiveMaxSpd int32,
	hist rtaBotRecentHistory,
	adaptiveWildcard bool,
) *rtaBotProfile {
	rng := rand.New(rand.NewSource(matchSeed))

	var score int32
	var strategy string
	var banPool []int32

	switch tier {
	case rtaBotTierMythic:
		delta := int32(rng.Intn(91) + 45) // [+45, +135] 神域满深研对手展示分
		score = baseScore + delta
		if score < rtaDefaultInitPoint {
			score = rtaDefaultInitPoint
		}
		strategy = rtaPickDiversePlan(rng, tier, hist)
		banPool = append([]int32(nil), rtaBotApexRecentBanPool...)
	case rtaBotTierApex:
		delta := int32(rng.Intn(81) + 15) // [+15, +95] 巅峰对手压迫感展示分
		score = baseScore + delta
		if score < rtaDefaultInitPoint {
			score = rtaDefaultInitPoint
		}
		strategy = rtaPickDiversePlan(rng, tier, hist)
		banPool = append([]int32(nil), rtaBotApexRecentBanPool...)
	case rtaBotTierRookie:
		delta := int32(rng.Intn(81) - 60) // [-60, +20] 新锐渐进分段展示
		score = baseScore + delta
		if score < rtaDefaultInitPoint {
			score = rtaDefaultInitPoint
		}
		strategy = rtaPickDiversePlan(rng, tier, hist)
		banPool = append([]int32(nil), rtaBotRecentBanPool...)
	case rtaBotTierVeteran:
		delta := int32(rng.Intn(91) - 45) // [-45, +45] 精锐渐进分段展示
		score = baseScore + delta
		if score < rtaDefaultInitPoint {
			score = rtaDefaultInitPoint
		}
		strategy = rtaPickDiversePlan(rng, tier, hist)
		banPool = append([]int32(nil), rtaBotRecentBanPool...)
	default: // rtaBotTierGrandmaster
		delta := int32(rng.Intn(111) - 45) // [-45, +65] 贴合人类当前分段
		score = baseScore + delta
		if score < rtaDefaultInitPoint {
			score = rtaDefaultInitPoint
		}
		strategy = rtaPickDiversePlan(rng, tier, hist)
		banPool = append([]int32(nil), rtaBotRecentBanPool...)
	}

	name, guildName, head, icon := pickRTABotIdentity(rng, tier, rtaParentStrategy(strategy), hist.Names)

	rng.Shuffle(len(banPool), func(i, j int) {
		banPool[i], banPool[j] = banPool[j], banPool[i]
	})
	var recentBan []int32
	for _, cand := range banPool {
		if rtaBotIsLegalTableID(cfg, cand) && !rtaBotSliceHasConflict(cfg, recentBan, cand) {
			recentBan = append(recentBan, cand)
			if len(recentBan) >= 2 {
				break
			}
		}
	}

	var recentHeroIDs []int32
	for _, id := range hist.HeroTableIDs {
		if id > 0 {
			recentHeroIDs = append(recentHeroIDs, id)
		}
	}

	var buildVariants map[int32]int32
	if tier.isApexOrHigher() && matchSeed != 0 {
		buildVariants = game.RollRTABotBuildVariantsPreBP(matchSeed)
	}
	return &rtaBotProfile{
		recentLineups:         hist.Lineups,
		UID:                   botUID,
		Platform:              platform,
		Name:                  name,
		GuildName:             guildName,
		Head:                  head,
		Icon:                  icon,
		Level:                 rtaBotProfileDefaultLevel,
		Score:                 score,
		Rank:                  0,
		PlacementNum:          0,
		PlacementAll:          rtaSettingInt("placementNum", rtaDefaultPlacementAll),
		RecentBan:             recentBan,
		Tier:                  tier,
		Strategy:              strategy,
		MatchSeed:             matchSeed,
		NextGUID:              rtaBotProfileGUIDStart,
		BuildByGUID:           make(map[int32]game.RTABotBuildArchetype, 8),
		SpeedPriorityByGUID:   make(map[int32]int, 8),
		SlowBuildByGUID:       make(map[int32]bool, 8),
		MaxSpeedByGUID:        make(map[int32]int32, 8),
		AdaptiveMaxSpeed:      adaptiveMaxSpd,
		RecentHeroIDs:         recentHeroIDs,
		AdaptiveWildcard:      adaptiveWildcard,
		BuildVariantByTableID: buildVariants,
	}
}

// rtaBotBPContext 为 BP 各阶段决策的只读输入上下文（不包含任何 store 引用）。
type rtaBotBPContext struct {
	Cfg                *config.ConfigManager
	SystemBans         []int32
	BotPreBans         []int32
	HumanPreBans       []int32
	BotPicks           []model.RTAPick
	HumanPicks         []model.RTAPick
	HumanRecentBan     []int32         // 建房时只读快照，避免持 c.mu 锁读 store
	HumanObservedPicks []int32         // 历史交手中人类公开亮过的常用战姬（公平信息，不偷看未公开机库）
	HumanRoster        []model.RTAPick // 仅保留向后兼容字段；线上房间建房时置 nil 严禁透视私密仓库
	PreBanNum          int
	BotIsFirstPick     bool
}

// rtaBotDecidePreBan 阶段 1（BAN_1）：结合人类机库高练度核心、历史常 Ban 与当前体系天敌，返回合法预禁战姬表 ID。
func rtaBotDecidePreBan(profile *rtaBotProfile, ctx rtaBotBPContext) []int32 {
	if isRTABotApexBP(profile) {
		return rtaBotApexDecidePreBan(profile, ctx)
	}
	cfg := rtaBotCfg(ctx.Cfg)
	want := ctx.PreBanNum
	if want <= 0 {
		want = 1
	}
	strategy := rtaBotStrategyOf(profile)

	rosterByTable := make(map[int32]model.RTAPick, len(ctx.HumanRoster))
	for _, rp := range ctx.HumanRoster {
		if rp.TableID <= 0 {
			continue
		}
		prev, exists := rosterByTable[rp.TableID]
		if !exists || rtaBotBuildPowerScore(rp) > rtaBotBuildPowerScore(prev) {
			rosterByTable[rp.TableID] = rp
		}
	}
	recentSet := make(map[int32]bool, len(ctx.HumanRecentBan))
	for _, id := range ctx.HumanRecentBan {
		if id > 0 {
			recentSet[id] = true
		}
	}

	observedRank := make(map[int32]int, len(ctx.HumanObservedPicks))
	for idx, id := range ctx.HumanObservedPicks {
		if id > 0 {
			if _, exists := observedRank[id]; !exists {
				observedRank[id] = idx + 1
			}
		}
	}

	candSeen := make(map[int32]bool, len(rosterByTable)+len(observedRank)+len(rtaBotCuratedPool))
	cands := make([]int32, 0, len(rosterByTable)+len(observedRank)+len(rtaBotCuratedPool))
	for id := range observedRank {
		if !candSeen[id] {
			candSeen[id] = true
			cands = append(cands, id)
		}
	}
	for id := range rosterByTable {
		if !candSeen[id] {
			candSeen[id] = true
			cands = append(cands, id)
		}
	}
	for _, entry := range rtaBotCuratedPool {
		if !candSeen[entry.TableID] {
			candSeen[entry.TableID] = true
			cands = append(cands, entry.TableID)
		}
	}

	matchSeed := rtaBotMatchSeedOf(profile)
	var bpPtr *rtaBotBlueprint
	if bp, hasBP := lookupRTABotBlueprint(strategy); hasBP {
		bpCopy := bp
		bpPtr = &bpCopy
	}
	type scoredBan struct {
		tableID int32
		score   int32
	}
	scored := make([]scoredBan, 0, len(cands))
	for _, id := range cands {
		if !rtaBotIsLegalTableID(cfg, id) {
			continue
		}
		if rtaBotSliceHasConflict(cfg, ctx.SystemBans, id) || rtaBotSliceHasConflict(cfg, ctx.BotPreBans, id) {
			continue
		}
		sc := rtaBotMetaThreatScore(cfg, id)
		if rank := observedRank[id]; rank > 0 {
			bonus := int32(52 - (rank-1)*4)
			if bonus < 24 {
				bonus = 24
			}
			sc += bonus
		}
		if rp, owned := rosterByTable[id]; owned {
			sc += 42 + rtaBotBuildPowerScore(rp)
		}
		sc += rtaBotCounterStrategyThreat(cfg, id, strategy)
		sc += rtaBotPreBanSelfCorePenalty(cfg, bpPtr, id, ctx.BotIsFirstPick)
		if recentSet[id] {
			sc -= 45
		}
		sc += rtaBotSeedJitter(matchSeed, rtaBotJitterPhasePreBan, id, 18)
		scored = append(scored, scoredBan{tableID: id, score: sc})
	}
	sort.Slice(scored, func(i, j int) bool {
		if scored[i].score != scored[j].score {
			return scored[i].score > scored[j].score
		}
		return scored[i].tableID < scored[j].tableID
	})

	chosen := make([]int32, 0, want)
	for _, sb := range scored {
		if len(chosen) >= want {
			break
		}
		if rtaBotSliceHasConflict(cfg, chosen, sb.tableID) {
			continue
		}
		chosen = append(chosen, sb.tableID)
	}
	// 全 172 角色池兜底：确保任何极端系统禁用下均能产满 want 个合法预禁 ID。
	if len(chosen) < want && cfg != nil {
		for _, id := range game.RTABotAllLegalTableIDs(cfg) {
			if len(chosen) >= want {
				break
			}
			if rtaBotSliceHasConflict(cfg, ctx.SystemBans, id) ||
				rtaBotSliceHasConflict(cfg, ctx.BotPreBans, id) ||
				rtaBotSliceHasConflict(cfg, chosen, id) {
				continue
			}
			chosen = append(chosen, id)
		}
	}
	return chosen
}

// rtaBotChooseCounterStrategy 根据人类已亮明阵容趋势，为尚未开选的 Bot 选择最优克制蓝图（保留纯低星与全池自由百搭倾向）。
func rtaBotChooseCounterStrategy(cfg *config.ConfigManager, baseStrategy string, humanPicks []model.RTAPick) string {
	if len(humanPicks) == 0 || baseStrategy == rtaBotStrategyOpenMetaWildcard {
		return baseStrategy
	}
	if bp, ok := rtaBotBlueprintByID[baseStrategy]; ok && bp.PureLowStar {
		// 纯蓝紫体系保持零 5★ 特色，但按人类首抢在 2 套纯低星体系间动态切换克制。
		var humanSpeed, humanTank int
		for _, hp := range humanPicks {
			switch rtaBotRoleOf(cfg, hp.TableID) {
			case rtaRoleOpener:
				humanSpeed++
			case rtaRoleBruiser, rtaRoleHealer:
				humanTank++
			}
		}
		if humanSpeed > humanTank {
			return rtaBotStrategyLowStarSuppress
		}
		if humanTank > humanSpeed {
			return rtaBotStrategyLowStarPerpetual
		}
		return baseStrategy
	}

	var humanOpeners, humanBurst, humanBruisers, humanHealers int
	for _, hp := range humanPicks {
		switch rtaBotRoleOf(cfg, hp.TableID) {
		case rtaRoleOpener:
			humanOpeners++
		case rtaRoleDPS:
			humanBurst++
		case rtaRoleBruiser:
			humanBruisers++
		case rtaRoleHealer:
			humanHealers++
		}
	}
	switch {
	case humanOpeners >= 2 || (humanOpeners >= 1 && humanBurst >= 1):
		// 人类走抢速核爆 -> 切高护盾反击铁桶阵或不屈反杀阵硬克。
		if baseStrategy == rtaBotStrategyImmortalCounter {
			return rtaBotStrategyImmortalCounter
		}
		return rtaBotStrategyCounterBruiser
	case humanBruisers >= 2 || (humanBruisers >= 1 && humanHealers >= 1):
		// 人类走肉盾/反击阵地 -> 切 DoT 引爆核或烧血高穿狂战破盾穿甲。
		if baseStrategy == rtaBotStrategyBerserkLowHP {
			return rtaBotStrategyBerserkLowHP
		}
		return rtaBotStrategyDotDetonate
	case humanHealers >= 2:
		// 人类双奶拖回合 -> 切一速核爆 Cleave 抢节奏击穿，或保留绝时封锁控 CD。
		if baseStrategy == rtaBotStrategyTempoControl {
			return rtaBotStrategyTempoControl
		}
		return rtaBotStrategySpeedCleave
	case humanHealers >= 1 && humanOpeners == 0 && humanBurst == 0 && humanBruisers == 0:
		// 人类纯慢速奶/复活开局 -> 切一速核爆 Cleave 直接抢先手强攻。
		return rtaBotStrategySpeedCleave
	default:
		return baseStrategy
	}
}

// rtaBotDecidePick 阶段 2（PICK_1..10）：按 8 套体系蓝图、全 172 角色池、五人抗 Ban 结构与针对性克制选出下一名战姬。
func rtaBotDecidePick(profile *rtaBotProfile, ctx rtaBotBPContext) (model.RTAPick, bool) {
	maybePivotRTADraft(profile, ctx)
	if isRTABotApexBP(profile) {
		return rtaBotApexDecidePick(profile, ctx)
	}
	cfg := rtaBotCfg(ctx.Cfg)
	strategy := rtaBotStrategyOf(profile)

	// 若尚未落子且人类已先手亮牌，按人类首手动态切换克制体系（不破坏测试中显式指定但无先手限制的场景）。
	if _, expanded := rtaPoolIndex.designs[strategy]; !expanded && (profile == nil || !profile.draftSwitched) && len(ctx.BotPicks) == 0 && len(ctx.HumanPicks) > 0 && !ctx.BotIsFirstPick {
		countered := rtaBotChooseCounterStrategy(cfg, strategy, ctx.HumanPicks)
		strategy = countered
		if profile != nil {
			profile.Strategy = strategy
		}
	}

	bp, hasBP := lookupRTABotBlueprint(strategy)
	isWildcard := strategy == rtaBotStrategyOpenMetaWildcard
	matchSeed := rtaBotMatchSeedOf(profile)
	recentHeroSet := rtaBotRecentHeroSet(profile)
	coreSlotByID := make(map[int32]rtaBotBlueprintSlot, 8)
	coreIdxByID := make(map[int32]int, 8)
	flexSlotByID := make(map[int32]rtaBotBlueprintSlot, 8)
	if hasBP {
		for idx, sl := range bp.Core {
			coreSlotByID[sl.TableID] = sl
			coreIdxByID[sl.TableID] = idx
		}
		for _, sl := range bp.Flex {
			flexSlotByID[sl.TableID] = sl
		}
	}

	// 统计 Bot 已选阵容职能与属性分布。
	var botOpeners, botDPS, botBruisers, botHealers int
	botElemCount := map[int32]int{}
	for _, pk := range ctx.BotPicks {
		role := rtaBotRoleOf(cfg, pk.TableID)
		switch role {
		case rtaRoleOpener:
			botOpeners++
		case rtaRoleDPS:
			botDPS++
		case rtaRoleBruiser:
			botBruisers++
		case rtaRoleHealer:
			botHealers++
		}
		if ag, ok := rtaBotGetAG(cfg, pk.TableID); ok && ag != nil {
			botElemCount[ag.Element]++
		}
	}

	// 分析人类已亮明阵容倾向（抢速核爆 / 肉奶阵地 / 高爆主核）。
	var humanOpeners, humanBurst, humanTankHeal int
	var humanMaxSpeed int32
	for _, hp := range ctx.HumanPicks {
		role := rtaBotRoleOf(cfg, hp.TableID)
		switch role {
		case rtaRoleOpener:
			humanOpeners++
		case rtaRoleDPS:
			humanBurst++
		case rtaRoleBruiser, rtaRoleHealer:
			humanTankHeal++
		}
		if ag, ok := rtaBotGetAG(cfg, hp.TableID); ok && ag != nil {
			if ag.Speed > humanMaxSpeed {
				humanMaxSpeed = ag.Speed
			}
			if ag.SpAG == 1 && (ag.Career == 1 || ag.Career == 2) {
				humanBurst++
			}
		}
	}

	pickNum := len(ctx.BotPicks) // 0..4

	fit := rtaDraftFitFor(strategy, ctx)
	scoreCandidate := func(tableID int32) (score int32, arch game.RTABotBuildArchetype, spdPrio int) {
		ag, _ := rtaBotGetAG(cfg, tableID)
		role := rtaBotRoleOf(cfg, tableID)

		var tier int32 = 72
		var tags rtaBotMetaTag
		if entry, ok := rtaBotMetaByID[tableID]; ok {
			tier = entry.TierScore
			tags = entry.Tags
			arch = entry.Archetype
			spdPrio = entry.SpeedPriority
		} else {
			if ag != nil {
				tier = 62 + ag.Rare*4
				if ag.SpAG == 1 {
					tier += 14
					tags |= rtaTagSP
				}
				if ag.Speed >= 115000 {
					tier += 8
				}
			}
			arch = game.DefaultRTABotArchetypeFor(cfg, tableID)
			spdPrio = rtaBotDefaultSpeedPriorityForRole(role)
		}

		if isWildcard {
			// 全 172 池自由百搭模式：统一走 DefaultRTABotArchetypeFor + rtaBotDefaultSpeedPriorityForRole，
			// 并适度压平头部评分差，让精选卡与全池非精选强卡均可凭职能+克制+种子偏好出战。
			arch = game.DefaultRTABotArchetypeFor(cfg, tableID)
			spdPrio = rtaBotDefaultSpeedPriorityForRole(role)
			if tier > 84 {
				tier = 84 + (tier-84)/2
			}
		}

		sc := tier

		// 1. 蓝图核心与备选体系协同加权：
		//    前 1-2 名灵魂核心保留较高权重，其余 Core[2:] 下调至与 Flex 及 172 池同职能强卡可竞争区间。
		isMandatoryCore0 := false
		if hasBP {
			if sl, isCore := coreSlotByID[tableID]; isCore {
				if coreIdxByID[tableID] == 0 && !isWildcard {
					isMandatoryCore0 = true
				}
				if coreIdxByID[tableID] < 2 {
					sc += 72
				} else {
					sc += 36
				}
				arch = sl.Archetype
				spdPrio = sl.SpeedPriority
			} else if sl, isFlex := flexSlotByID[tableID]; isFlex {
				sc += 32
				arch = sl.Archetype
				spdPrio = sl.SpeedPriority
			}
			if bp.PureLowStar {
				// 纯蓝紫下克上模式：强约束仅选 3★/4★（仅当全 71 名低星全不可用时才会放行 5★）。
				if ag != nil && ag.Rare <= 4 {
					sc += 120
				} else {
					sc -= 260
				}
			}
		}
		if len(recentHeroSet) > 0 && recentHeroSet[tableID] && !isMandatoryCore0 {
			sc -= 28
		}
		if entry, ok := rtaBotMetaByID[tableID]; ok {
			for _, st := range entry.Strategies {
				if st == strategy {
					sc += 10
					break
				}
			}
		}

		// 2. 五人抗 Ban 完整阵容结构约束（任意被 Ban 1 人后仍保留先手/控场 + 核心收割 + 续航/反制）
		switch role {
		case rtaRoleOpener:
			if botOpeners == 0 {
				sc += 58
				if pickNum == 0 || pickNum == 4 {
					sc += 12
				}
			} else if botOpeners == 1 {
				if strategy == rtaBotStrategySpeedCleave || strategy == rtaBotStrategyTempoControl ||
					strategy == rtaBotStrategyDotDetonate || strategy == rtaBotStrategyLowStarPerpetual {
					sc += 22
				} else {
					sc -= 6
				}
			} else if strategy != rtaBotStrategyTempoControl && strategy != rtaBotStrategyDotDetonate &&
				strategy != rtaBotStrategyLowStarPerpetual {
				sc -= 36
			}
		case rtaRoleDPS:
			if botDPS == 0 {
				sc += 52
				if pickNum >= 2 {
					sc += 16
				}
			} else if botDPS == 1 {
				sc += 34
				if pickNum >= 3 {
					sc += 14
				}
			} else if botDPS == 2 {
				if strategy == rtaBotStrategySpeedCleave {
					sc += 8
				} else {
					sc -= 18
				}
			} else {
				sc -= 40
			}
		case rtaRoleBruiser:
			if botBruisers == 0 && (strategy == rtaBotStrategyCounterBruiser || strategy == rtaBotStrategyImmortalCounter ||
				strategy == rtaBotStrategyBerserkLowHP || strategy == rtaBotStrategyLowStarSuppress || isWildcard || humanOpeners >= 1) {
				sc += 38
			} else if botBruisers+botHealers == 0 && pickNum >= 2 {
				sc += 30
			} else if botBruisers >= 3 {
				sc -= 30
			}
		case rtaRoleHealer:
			if botHealers == 0 {
				if strategy == rtaBotStrategyCounterBruiser || strategy == rtaBotStrategyImmortalCounter ||
					strategy == rtaBotStrategyLowStarSuppress {
					sc += 36
				} else if isWildcard && pickNum >= 1 {
					sc += 32
				} else if pickNum >= 2 && botBruisers == 0 {
					sc += 26
				}
			} else if botHealers >= 2 || strategy != rtaBotStrategyImmortalCounter {
				sc -= 45
			}
		}

		// 3. 动态见招拆招（针对人类已选阵容）
		if humanOpeners >= 2 {
			if role == rtaRoleBruiser {
				sc += 34 // 免疫/护盾/反击直克高速抢速队
			}
			if role == rtaRoleOpener && ag != nil && ag.Speed > humanMaxSpeed {
				sc += 22 // 速度反超对手一速
			}
		}
		if humanTankHeal >= 2 {
			if role == rtaRoleDPS {
				sc += 28
			}
			if tags&(rtaTagDispel|rtaTagDoT|rtaTagSP) != 0 {
				sc += 20 // 驱散/DoT/SP 破盾破阵
			}
		}
		if humanBurst >= 2 {
			if role == rtaRoleHealer && botHealers == 0 {
				sc += 26
			}
			if role == rtaRoleBruiser && botBruisers < 2 {
				sc += 22
			}
		}

		// 4. 属性分散（避免纯单色队被元素克制）
		if ag != nil && ag.Element > 0 {
			switch botElemCount[ag.Element] {
			case 2:
				sc -= 8
			case 3, 4:
				sc -= 20
			}
		}

		// 5. 先手 1 楼：非纯蓝紫体系优先亮泛用核心隐藏真实走向。
		if ctx.BotIsFirstPick && pickNum == 0 && !isWildcard && (!hasBP || !bp.PureLowStar) && tags&rtaTagSP != 0 {
			sc += 10
		}

		// 6. 受控局内种子偏好抖动：同蓝图每局轮换变阵，自由百搭池更宽覆盖全 172 战姬。
		jitterSpan := int32(28)
		if isWildcard {
			jitterSpan = 34
		}
		sc += fit.score(tableID) - profile.lineupPenalty(ctx.BotPicks, tableID)
		sc += rtaBotSeedJitter(matchSeed, rtaBotJitterPhasePick, tableID, jitterSpan)
		return sc, arch, spdPrio
	}

	// 汇总候选全集：蓝图核心 + 蓝图备选 + 精选强卡池 + 全 172 名合法角色池（确保全角色开放、绝不遗漏任意低星/联动/SP）。
	candIDs := game.RTABotAllLegalTableIDs(cfg)
	if len(candIDs) == 0 {
		// 极简未加载全表配置时的测试兜底
		seen := make(map[int32]bool, len(rtaBotCuratedPool))
		for _, e := range rtaBotCuratedPool {
			if !seen[e.TableID] {
				seen[e.TableID] = true
				candIDs = append(candIDs, e.TableID)
			}
		}
	}

	var bestID int32
	var bestArch game.RTABotBuildArchetype
	var bestSpdPrio int
	bestScore := int32(-1 << 30)
	found := false

	for _, id := range candIDs {
		if rtaBotPickConflict(cfg, id, ctx) {
			continue
		}
		sc, arch, spdPrio := scoreCandidate(id)
		if !found || sc > bestScore || (sc == bestScore && id < bestID) {
			found = true
			bestID = id
			bestArch = arch
			bestSpdPrio = spdPrio
			bestScore = sc
		}
	}

	if !found || bestID <= 0 {
		return model.RTAPick{}, false
	}

	guid := allocRTABotGUID(profile, ctx.BotPicks)
	if profile != nil {
		if profile.BuildByGUID == nil {
			profile.BuildByGUID = make(map[int32]game.RTABotBuildArchetype, 8)
		}
		profile.BuildByGUID[guid] = bestArch
		if profile.SpeedPriorityByGUID == nil {
			profile.SpeedPriorityByGUID = make(map[int32]int, 8)
		}
		profile.SpeedPriorityByGUID[guid] = bestSpdPrio
	}
	pick := game.RTABotPickForUnit(game.RTABotUnitSpec{
		GUID:          guid,
		TableID:       bestID,
		Archetype:     bestArch,
		SpeedPriority: bestSpdPrio,
		Tier:          rtaBotBuildTierForProfile(profile),
	})
	return pick, true
}

// rtaBotDecideBan2 阶段 3（BAN_2）：评估拆散人类 5 人阵型的最大破坏收益（结合我方已选阵容、一速/速度光环、体系支点与属性克制），返回目标人类战姬 GUID（pick.ID）。
func rtaBotDecideBan2(profile *rtaBotProfile, ctx rtaBotBPContext) int32 {
	if isRTABotApexBP(profile) {
		return rtaBotApexDecideBan2(profile, ctx)
	}
	cfg := rtaBotCfg(ctx.Cfg)
	strategy := rtaBotStrategyOf(profile)

	var openerCnt, dpsCnt, healerCnt int
	for _, hp := range ctx.HumanPicks {
		if hp.IsBan || hp.ID <= 0 {
			continue
		}
		switch rtaBotRoleOf(cfg, hp.TableID) {
		case rtaRoleOpener:
			openerCnt++
		case rtaRoleDPS:
			dpsCnt++
		case rtaRoleHealer:
			healerCnt++
		}
	}

	matchSeed := rtaBotMatchSeedOf(profile)
	minimaxBonuses := rtaBotBan2Minimax4v4Bonuses(cfg, ctx.BotPicks, ctx.HumanPicks, strategy)
	var bestGUID int32
	var bestTableID int32
	bestScore := int32(-1 << 30)

	for _, hp := range ctx.HumanPicks {
		if hp.IsBan || hp.ID <= 0 {
			continue
		}
		role := rtaBotRoleOf(cfg, hp.TableID)
		sc := rtaBotBuildPowerScore(hp) + rtaBotMetaThreatScore(cfg, hp.TableID)
		sc += rtaBotCounterStrategyThreat(cfg, hp.TableID, strategy)
		sc += rtaBotStandardNemesisBonus(cfg, hp.TableID, ctx.BotPicks)
		sc += rtaBotBan2TacticalBonus(cfg, hp, ctx, strategy)
		sc += minimaxBonuses[hp.ID]

		switch role {
		case rtaRoleOpener:
			if openerCnt == 1 {
				sc += 46
			}
		case rtaRoleDPS:
			if dpsCnt == 1 {
				sc += 52
			}
		case rtaRoleHealer:
			if healerCnt == 1 {
				sc += 36
			}
		}
		sc += rtaBotSeedJitter(matchSeed, rtaBotJitterPhaseBan2, hp.TableID, 18)

		if bestGUID == 0 || sc > bestScore || (sc == bestScore && (hp.TableID < bestTableID || (hp.TableID == bestTableID && hp.ID < bestGUID))) {
			bestGUID = hp.ID
			bestTableID = hp.TableID
			bestScore = sc
		}
	}
	return bestGUID
}

const (
	rtaBotPhantomTableID     int32 = 10000013 // 密刺幻影（R1+R4 全队 +12000 速度光环）
	rtaBotPhantomSpeedImprnt int32 = 12000
)

func rtaBotElementBeats(atkElem, defElem int32) bool {
	return (atkElem == 1 && defElem == 2) || (atkElem == 2 && defElem == 3) || (atkElem == 3 && defElem == 1)
}

func rtaBotIsStripper(tableID int32) bool {
	switch tableID {
	case 10000112, 10000062, 10000042, 10000115, 10000217,
		10000053, 10000094, 10000056, 10000016, 10000139, 10000191, 10000222:
		return true
	}
	if e, ok := rtaBotMetaByID[tableID]; ok && e.Tags&rtaTagDispel != 0 {
		return true
	}
	return false
}

func rtaBotIsDebuffer(tableID int32) bool {
	if e, ok := rtaBotApexMetaByID[tableID]; ok && e.Tags&rtaApexTagDebuffControl != 0 {
		return true
	}
	if e, ok := rtaBotMetaByID[tableID]; ok && e.Tags&(rtaTagDoT|rtaTagDispel) != 0 {
		return true
	}
	switch tableID {
	case 10000138, 10040012, 10000222, 10000168, 10000102, 10000096,
		10000143, 10040051, 10000193, 10000033, 10040023, 10000167:
		return true
	}
	return false
}

func rtaBotIsAllyPushEnabler(tableID int32) bool {
	switch tableID {
	case 10000063, // 爱丽丝（指定友方追加回合）
		10000120, // 克拉丽斯（单拉80%+攻大爆伤）
		10000105, // 兼容指定 ID
		10000079, // 缇米（全队拉条30%）
		10000098, // 莫丽丝（单拉50%-1CD）
		10000221, // SP纱卡布拉（全队拉条+贯穿）
		10000218: // 程青烟（清CD核心启动器）
		return true
	}
	return false
}

func rtaBotIsSlowNuker(cfg *config.ConfigManager, tableID int32) bool {
	role := rtaBotRoleOf(cfg, tableID)
	if e, ok := rtaBotApexMetaByID[tableID]; ok {
		role = e.Role
		if e.SlowBuild && role == rtaRoleDPS {
			return true
		}
	}
	if role != rtaRoleDPS {
		return false
	}
	if ag, ok := rtaBotGetAG(cfg, tableID); ok && ag != nil && ag.Speed > 0 && ag.Speed < 112000 {
		return true
	}
	return false
}

func rtaBotIsReviver(tableID int32) bool {
	if e, ok := rtaBotApexMetaByID[tableID]; ok && e.Tags&rtaApexTagRevive != 0 {
		return true
	}
	switch tableID {
	case 10000215, 10000004, 10000220, 10000101, 10000108, 10000071:
		return true
	}
	return false
}

func rtaBotIsCleanser(tableID int32) bool {
	if e, ok := rtaBotApexMetaByID[tableID]; ok && e.Tags&rtaApexTagCleanse != 0 {
		return true
	}
	if e, ok := rtaBotMetaByID[tableID]; ok && e.Tags&rtaTagCleanse != 0 {
		return true
	}
	return false
}

func rtaBotIsDoTApplicator(tableID int32) bool {
	switch tableID {
	case 10000102, 10000056, 10000096, 10000053, 10000038, 10000167:
		return true
	}
	return false
}

func rtaBotIsDoTDetonator(tableID int32) bool {
	return tableID == 10040051 || tableID == 10000143
}

// rtaBotStandardNemesisBonus 面向 Standard/Rookie/Veteran/GM 的 Ban2 我方阵容天敌感知：
// 结合 10 簇克制矩阵与我方实际选人特征（弱化/DoT 怕群清、抢速爆发怕反击铁桶）识别直接克星。
func rtaBotStandardNemesisBonus(cfg *config.ConfigManager, humanTableID int32, botPicks []model.RTAPick) int32 {
	if humanTableID <= 0 || len(botPicks) == 0 {
		return 0
	}
	var bonus int32
	for _, cl := range rtaApexCounterClusters {
		isCounter := false
		for _, cid := range cl.Counters {
			if cid == humanTableID {
				isCounter = true
				break
			}
		}
		if !isCounter {
			continue
		}
		hits := 0
		for _, bp := range botPicks {
			if bp.IsBan {
				continue
			}
			for _, tid := range cl.Triggers {
				if bp.TableID == tid {
					hits++
					break
				}
			}
		}
		if hits == 1 {
			bonus += 32
		} else if hits >= 2 {
			bonus += 52
		}
	}

	var botDebuffDoT, botFastBurst int
	for _, bp := range botPicks {
		if bp.IsBan {
			continue
		}
		if rtaBotIsDebuffer(bp.TableID) || rtaBotIsDoTApplicator(bp.TableID) || rtaBotIsDoTDetonator(bp.TableID) {
			botDebuffDoT++
		}
		role := rtaBotRoleOf(cfg, bp.TableID)
		if role == rtaRoleOpener || role == rtaRoleDPS {
			botFastBurst++
		}
	}
	if botDebuffDoT >= 2 && rtaBotIsCleanser(humanTableID) {
		bonus += 22
	}
	if botFastBurst >= 3 {
		if e, ok := rtaBotMetaByID[humanTableID]; ok && e.Tags&rtaTagCounter != 0 {
			bonus += 18
		}
	}
	if bonus > 85 {
		bonus = 85
	}
	return bonus
}

// rtaBotBan2TacticalBonus 为 Standard 与 Apex Ban2 共用的高阶战术评估：
//  1. 抢速/速度光环识别（人类唯一比我方一速更快的先手或幻影 10000013 速度光环 -> +55）；
//  2. 体系支点（唯一群驱+2+弱化、唯一再动/拉条拐+慢核、拖回合唯一复活/净化、DoT 引爆对、乌苏拉/莱莎分摊核心）；
//  3. 元素克制（人类输出核心克制我方 >= 2 名已选战姬 -> +18..28）。
func rtaBotBan2TacticalBonus(cfg *config.ConfigManager, hp model.RTAPick, ctx rtaBotBPContext, _ string) int32 {
	if hp.ID <= 0 || hp.TableID <= 0 {
		return 0
	}
	var total int32

	// 1. 抢速 & 速度光环分析（仅在 BotPicks 非空时触发）
	var botMaxSpd int32
	botHasPhantom := false
	var botDebuffCnt int
	for _, bp := range ctx.BotPicks {
		if bp.IsBan || bp.TableID <= 0 {
			continue
		}
		if bp.TableID == rtaBotPhantomTableID {
			botHasPhantom = true
		}
		if rtaBotIsDebuffer(bp.TableID) || rtaBotIsDoTApplicator(bp.TableID) || rtaBotIsDoTDetonator(bp.TableID) {
			botDebuffCnt++
		}
	}
	for _, bp := range ctx.BotPicks {
		if bp.IsBan || bp.TableID <= 0 {
			continue
		}
		if ag, ok := rtaBotGetAG(cfg, bp.TableID); ok && ag != nil {
			spd := ag.Speed
			if botHasPhantom && bp.TableID != rtaBotPhantomTableID {
				spd += rtaBotPhantomSpeedImprnt
			}
			if spd > botMaxSpd {
				botMaxSpd = spd
			}
		}
	}

	humanHasPhantom := false
	for _, h := range ctx.HumanPicks {
		if !h.IsBan && h.TableID == rtaBotPhantomTableID {
			humanHasPhantom = true
			break
		}
	}

	if botMaxSpd > 0 {
		var fasterOpeners int
		var fastestFasterSpd int32
		var hpIsFasterOpener bool
		var hpEffSpd int32
		phantomStealsT1 := false

		for _, h := range ctx.HumanPicks {
			if h.IsBan || h.ID <= 0 || h.TableID <= 0 {
				continue
			}
			ag, ok := rtaBotGetAG(cfg, h.TableID)
			if !ok || ag == nil {
				continue
			}
			role := rtaBotRoleOf(cfg, h.TableID)
			isOpenerContestor := role == rtaRoleOpener || ag.Speed >= 115000
			if !isOpenerContestor {
				continue
			}
			rawSpd := ag.Speed
			effSpd := rawSpd
			if humanHasPhantom && h.TableID != rtaBotPhantomTableID {
				effSpd += rtaBotPhantomSpeedImprnt
			}
			if rawSpd <= botMaxSpd && effSpd > botMaxSpd {
				phantomStealsT1 = true
			}
			if effSpd > botMaxSpd {
				fasterOpeners++
				if effSpd > fastestFasterSpd {
					fastestFasterSpd = effSpd
				}
				if h.ID == hp.ID {
					hpIsFasterOpener = true
					hpEffSpd = effSpd
				}
			}
		}

		if hpIsFasterOpener {
			if fasterOpeners == 1 {
				total += 55
			} else if fasterOpeners == 2 {
				if hpEffSpd == fastestFasterSpd {
					total += 30
				} else {
					total += 24
				}
			}
		} else if hp.TableID == rtaBotPhantomTableID && phantomStealsT1 {
			total += 55
		}
	}

	// 2. 体系支点 / 连招核心检测（仅统计实战练度达标或未填等级的测试单位，忽略 Lv1 低星凑数卡）
	isBuiltPartner := func(h model.RTAPick) bool {
		return h.Level == 0 || h.Level >= 40
	}
	var strippers, debuffers, pushEnablers, slowNukers int
	var revivers, cleansers, bruisersHealers, squishyCarries, frontTanks int
	var dotApps, dotDets int
	for _, h := range ctx.HumanPicks {
		if h.IsBan || h.ID <= 0 || h.TableID <= 0 || !isBuiltPartner(h) {
			continue
		}
		if rtaBotIsStripper(h.TableID) {
			strippers++
		}
		if rtaBotIsDebuffer(h.TableID) {
			debuffers++
		}
		if rtaBotIsAllyPushEnabler(h.TableID) {
			pushEnablers++
		}
		if rtaBotIsSlowNuker(cfg, h.TableID) {
			slowNukers++
		}
		if rtaBotIsReviver(h.TableID) {
			revivers++
		}
		if rtaBotIsCleanser(h.TableID) {
			cleansers++
		}
		if rtaBotIsDoTApplicator(h.TableID) {
			dotApps++
		}
		if rtaBotIsDoTDetonator(h.TableID) {
			dotDets++
		}
		role := rtaBotRoleOf(cfg, h.TableID)
		if role == rtaRoleBruiser || role == rtaRoleHealer {
			bruisersHealers++
		}
		if role == rtaRoleDPS {
			squishyCarries++
		}
		if role == rtaRoleBruiser {
			frontTanks++
		}
	}

	var comboBonus int32
	if isBuiltPartner(hp) {
		// (a) 唯一群驱支撑 2+ 名其他弱化/控场手
		otherDebuffers := debuffers
		if rtaBotIsDebuffer(hp.TableID) {
			otherDebuffers--
		}
		if strippers == 1 && rtaBotIsStripper(hp.TableID) && otherDebuffers >= 2 {
			comboBonus += 44
		}
		// (b) 唯一再动/拉条核心（爱丽丝/克拉丽斯/缇米/莫丽丝等）赋能慢速核爆 C
		otherSlowNukers := slowNukers
		if rtaBotIsSlowNuker(cfg, hp.TableID) {
			otherSlowNukers--
		}
		if pushEnablers == 1 && rtaBotIsAllyPushEnabler(hp.TableID) && otherSlowNukers >= 1 {
			if otherSlowNukers >= 2 {
				comboBonus += 52
			} else {
				comboBonus += 46
			}
		}
		// (c) 拖回合肉奶阵中的唯一复活或唯一净化
		if bruisersHealers >= 3 {
			if revivers == 1 && rtaBotIsReviver(hp.TableID) {
				comboBonus += 36
			}
			if cleansers == 1 && rtaBotIsCleanser(hp.TableID) {
				if botDebuffCnt >= 2 {
					comboBonus += 44
				} else {
					comboBonus += 32
				}
			}
		}
		// (d) DoT 挂毒/烧伤/电击 + 引爆手组合
		if dotApps >= 1 && dotDets >= 1 {
			if dotDets == 1 && rtaBotIsDoTDetonator(hp.TableID) {
				comboBonus += 50
			} else if dotApps == 1 && rtaBotIsDoTApplicator(hp.TableID) {
				comboBonus += 36
			}
		}
		// (e) 乌苏拉（10000144）/ 莱莎（10040001）伤害分摊支点
		if hp.TableID == rtaBotUrsulaTableID && squishyCarries >= 2 {
			comboBonus += 36
		}
		if hp.TableID == rtaBotRyzaTableID && frontTanks >= 1 {
			comboBonus += 36
		}
	}
	if comboBonus > 75 {
		comboBonus = 75
	}
	total += comboBonus

	// 3. 元素克制威胁（人类输出/战士核心克制我方 >= 2 名战姬）
	if ag, ok := rtaBotGetAG(cfg, hp.TableID); ok && ag != nil && ag.Element > 0 && len(ctx.BotPicks) > 0 {
		role := rtaBotRoleOf(cfg, hp.TableID)
		if role == rtaRoleDPS || role == rtaRoleBruiser || ag.Career == 1 || ag.Career == 2 {
			advCnt := 0
			for _, bp := range ctx.BotPicks {
				if bp.IsBan || bp.TableID <= 0 {
					continue
				}
				if bag, okB := rtaBotGetAG(cfg, bp.TableID); okB && bag != nil && rtaBotElementBeats(ag.Element, bag.Element) {
					advCnt++
				}
			}
			switch {
			case advCnt >= 4:
				total += 28
			case advCnt == 3:
				total += 24
			case advCnt == 2:
				total += 18
			}
		}
	}
	return total
}

// rtaBotDecideTrim 阶段 4（TRIM）：过滤被禁单位并按战术站位输出至多 4 个出战 GUID：
//   - 乌苏拉（10000144）固定置于 1 号位，并把主脆皮输出置于 4 号位吃满被动 15014402 的 35% 伤害分摊；
//   - 前排保护/反击坦（DefTank/HPBruiser/CounterBruiser/杰西/杏子）优先 1 号位，避免脆皮一速抢占 1 号位；
//   - 莱莎（10040001）被动 15400102 将 30% 伤害转给 1 号位友军（pos1==defender 时失效），严禁站 1 号位，固定放 2~4 号位；
//   - 卡罗琳（10000023）严禁站 1 号位（#114 §2.4 防回退选标自指）。
func rtaBotDecideTrim(profile *rtaBotProfile, ctx rtaBotBPContext) []int32 {
	cfg := rtaBotCfg(ctx.Cfg)
	type trimCandidate struct {
		pick     model.RTAPick
		arch     game.RTABotBuildArchetype
		slotRank int32
		protRank int32 // 同属 slotRank=1 前排时，专属护卫（杰西/杏子）优先于通用半肉
		speed    int32
		baseAtk  int32
		baseHP   int32
	}
	cands := make([]trimCandidate, 0, len(ctx.BotPicks))
	seen := make(map[int32]bool, len(ctx.BotPicks))

	for _, pk := range ctx.BotPicks {
		if pk.IsBan || pk.ID <= 0 || seen[pk.ID] {
			continue
		}
		seen[pk.ID] = true
		var arch game.RTABotBuildArchetype
		if profile != nil && profile.BuildByGUID != nil {
			arch = profile.BuildByGUID[pk.ID]
		}
		role := rtaBotRoleOf(cfg, pk.TableID)
		if arch == "" {
			arch = rtaBotArchetypeForRole(cfg, pk.TableID, role)
		}
		slotRank := rtaBotTrimSlotRank(arch)
		var protRank int32 = 2
		if rule, hasRule := rtaBotTrimRuleFor(pk.TableID); hasRule {
			slotRank = rule.slotRank
			protRank = rule.protRank
		} else if arch == game.RTABotArchetypeDefTank {
			slotRank = 1
			protRank = 1
		}
		var spd, atk, hp int32
		if ag, ok := rtaBotGetAG(cfg, pk.TableID); ok && ag != nil {
			spd = ag.Speed
			atk = ag.BaseAtk
			hp = ag.BaseHP
		}
		cands = append(cands, trimCandidate{
			pick:     pk,
			arch:     arch,
			slotRank: slotRank,
			protRank: protRank,
			speed:    spd,
			baseAtk:  atk,
			baseHP:   hp,
		})
	}

	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].slotRank != cands[j].slotRank {
			return cands[i].slotRank < cands[j].slotRank
		}
		if cands[i].protRank != cands[j].protRank {
			return cands[i].protRank < cands[j].protRank
		}
		if cands[i].speed != cands[j].speed {
			return cands[i].speed > cands[j].speed
		}
		return cands[i].pick.ID < cands[j].pick.ID
	})

	limit := len(cands)
	if limit > 4 {
		limit = 4
	}

	// 1 号位禁用守卫：由数据驱动表 rtaBotTrimPositionRules 统一守卫（卡罗琳/莱莎等绝不落入 1 号位）。
	isForbidSlot1 := func(tid int32) bool {
		r, ok := rtaBotTrimRuleFor(tid)
		return ok && r.forbidSlot1
	}
	if limit >= 2 && isForbidSlot1(cands[0].pick.TableID) {
		for i := 1; i < limit; i++ {
			if !isForbidSlot1(cands[i].pick.TableID) {
				cands[0], cands[i] = cands[i], cands[0]
				break
			}
		}
	}

	// 乌苏拉（10000144）1 号位 ↔ 4 号位协同：将主脆皮输出移至 4 号位（cands[3]）吃满 35% 伤害分摊。
	if limit == 4 && cands[0].pick.TableID == rtaBotUrsulaTableID {
		carryPrio := func(c trimCandidate) int32 {
			switch c.arch {
			case game.RTABotArchetypeSpeedBurstDPS, game.RTABotArchetypeDebuffCleave,
				game.RTABotArchetypeNoCritAtkDoT, game.RTABotArchetypeLifestealCarry:
				return 3
			case game.RTABotArchetypeCritCycleSupport, game.RTABotArchetypeSpeedOpener, game.RTABotArchetypeDebuffOpener:
				return 2
			case game.RTABotArchetypeSpeedHealer, game.RTABotArchetypeAtkHealer:
				return 1
			default:
				if rtaBotRoleOf(cfg, c.pick.TableID) == rtaRoleDPS {
					return 3
				}
				return 0
			}
		}
		bestIdx := 3
		bestPrio := carryPrio(cands[3])
		for i := 1; i < 3; i++ {
			p := carryPrio(cands[i])
			if p > bestPrio ||
				(p == bestPrio && cands[i].baseAtk > cands[bestIdx].baseAtk) ||
				(p == bestPrio && cands[i].baseAtk == cands[bestIdx].baseAtk && cands[i].baseHP < cands[bestIdx].baseHP) {
				bestIdx = i
				bestPrio = p
			}
		}
		if bestIdx != 3 {
			cands[bestIdx], cands[3] = cands[3], cands[bestIdx]
		}
	}

	out := make([]int32, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, cands[i].pick.ID)
	}
	return out
}

// rtaBotBuildSquadSource 按 Bot 档案与已选战姬构造只读内存 SquadDataSource（含同队合法精确配速梯度 1..4）。
func rtaBotBuildSquadSource(profile *rtaBotProfile, picks []model.RTAPick) game.SquadDataSource {
	cfg := config.GetConfigManager()
	var botUID int32
	var botName string
	var buildByGUID map[int32]game.RTABotBuildArchetype
	var prioByGUID map[int32]int
	var slowByGUID map[int32]bool
	var maxSpdByGUID map[int32]int32
	var variantByTableID map[int32]int32
	var adaptiveMaxSpd int32
	isApex := isRTABotApexBP(profile)
	buildTier := rtaBotBuildTierForProfile(profile)
	var apexBP *rtaBotBlueprint
	var speedGap int32
	if profile != nil {
		botUID = profile.UID
		botName = profile.Name
		buildByGUID = profile.BuildByGUID
		prioByGUID = profile.SpeedPriorityByGUID
		slowByGUID = profile.SlowBuildByGUID
		maxSpdByGUID = profile.MaxSpeedByGUID
		variantByTableID = profile.BuildVariantByTableID
		adaptiveMaxSpd = profile.AdaptiveMaxSpeed
		if isApex {
			if bp, ok := lookupRTABotBlueprint(profile.Strategy); ok {
				bpCopy := bp
				apexBP = &bpCopy
				speedGap = bp.SpeedGap
			}
		}
	}

	type activeEntry struct {
		pick         model.RTAPick
		arch         game.RTABotBuildArchetype
		rawPrio      int
		baseSpeed    int32
		origIdx      int
		slowBuild    bool
		maxSpeed     int32
		buildVariant int32
	}
	active := make([]activeEntry, 0, len(picks))
	banned := make([]model.RTAPick, 0, 2)
	seen := make(map[int32]bool, len(picks))

	for idx, pk := range picks {
		if pk.ID <= 0 || pk.TableID <= 0 || seen[pk.ID] {
			continue
		}
		seen[pk.ID] = true
		if pk.IsBan {
			banned = append(banned, pk)
			continue
		}
		var arch game.RTABotBuildArchetype
		if buildByGUID != nil {
			arch = buildByGUID[pk.ID]
		}
		if arch == "" {
			if isApex {
				arch = game.ApexRTABotArchetypeFor(cfg, pk.TableID)
			} else {
				arch = game.DefaultRTABotArchetypeFor(cfg, pk.TableID)
			}
		}
		rawPrio := 0
		if prioByGUID != nil {
			rawPrio = prioByGUID[pk.ID]
		}
		if rawPrio <= 0 {
			rawPrio = rtaBotSpeedPriorityFor(cfg, profile, pk.TableID, arch)
		}
		var spd int32
		if ag, ok := rtaBotGetAG(cfg, pk.TableID); ok && ag != nil {
			spd = ag.Speed
		}
		var slowBuild bool
		var maxSpd int32
		var buildVariant int32
		if maxSpdByGUID != nil {
			maxSpd = maxSpdByGUID[pk.ID]
		}
		if variantByTableID != nil {
			buildVariant = variantByTableID[pk.TableID]
		}
		if isApex {
			if slowByGUID != nil {
				if v, ok := slowByGUID[pk.ID]; ok {
					slowBuild = v
				} else {
					slowBuild = rtaBotApexSlowBuildOf(apexBP, pk.TableID)
				}
			} else {
				slowBuild = rtaBotApexSlowBuildOf(apexBP, pk.TableID)
			}
			if vSlow, hasOverride := game.RTABotBuildVariantSlowBuild(pk.TableID, buildVariant); hasOverride {
				slowBuild = vSlow
			}
		}
		if !slowBuild && adaptiveMaxSpd > 0 && (maxSpd == 0 || adaptiveMaxSpd < maxSpd) {
			maxSpd = adaptiveMaxSpd
		}
		active = append(active, activeEntry{
			pick:         pk,
			arch:         arch,
			rawPrio:      rawPrio,
			baseSpeed:    spd,
			origIdx:      idx,
			slowBuild:    slowBuild,
			maxSpeed:     maxSpd,
			buildVariant: buildVariant,
		})
	}

	// 按蓝图/职能出手梯度排序，并为出战非慢速战姬分配严格递增的 SpeedPriority（1..4），
	// 使 NewRTABotSquadSource 闭式求解精确配速，首轮连招不乱速。
	specs := make([]game.RTABotUnitSpec, 0, len(active)+len(banned))
	if !isApex {
		sort.SliceStable(active, func(i, j int) bool {
			if active[i].rawPrio != active[j].rawPrio {
				return active[i].rawPrio < active[j].rawPrio
			}
			if active[i].baseSpeed != active[j].baseSpeed {
				return active[i].baseSpeed > active[j].baseSpeed
			}
			return active[i].origIdx < active[j].origIdx
		})
		for rankIdx, ae := range active {
			spdPrio := rankIdx + 1
			if spdPrio > 4 {
				spdPrio = 0
			}
			specs = append(specs, game.RTABotUnitSpec{
				GUID:          ae.pick.ID,
				TableID:       ae.pick.TableID,
				Archetype:     ae.arch,
				SpeedPriority: spdPrio,
				Tier:          buildTier,
				MaxSpeed:      ae.maxSpeed,
			})
		}
	} else {
		fastActive := make([]activeEntry, 0, len(active))
		slowActive := make([]activeEntry, 0, len(active))
		for _, ae := range active {
			if ae.slowBuild {
				slowActive = append(slowActive, ae)
			} else {
				fastActive = append(fastActive, ae)
			}
		}
		sort.SliceStable(fastActive, func(i, j int) bool {
			if fastActive[i].rawPrio != fastActive[j].rawPrio {
				return fastActive[i].rawPrio < fastActive[j].rawPrio
			}
			if fastActive[i].baseSpeed != fastActive[j].baseSpeed {
				return fastActive[i].baseSpeed > fastActive[j].baseSpeed
			}
			return fastActive[i].origIdx < fastActive[j].origIdx
		})
		for rankIdx, ae := range fastActive {
			spdPrio := rankIdx + 1
			if spdPrio > 4 {
				spdPrio = 0
			}
			specs = append(specs, game.RTABotUnitSpec{
				GUID:          ae.pick.ID,
				TableID:       ae.pick.TableID,
				Archetype:     ae.arch,
				SpeedPriority: spdPrio,
				Tier:          buildTier,
				SpeedGap:      speedGap,
				MaxSpeed:      ae.maxSpeed,
				SlowBuild:     false,
				BuildVariant:  ae.buildVariant,
			})
		}
		for _, ae := range slowActive {
			specs = append(specs, game.RTABotUnitSpec{
				GUID:          ae.pick.ID,
				TableID:       ae.pick.TableID,
				Archetype:     ae.arch,
				SpeedPriority: 0,
				Tier:          buildTier,
				SpeedGap:      speedGap,
				MaxSpeed:      ae.maxSpeed,
				SlowBuild:     true,
				BuildVariant:  ae.buildVariant,
			})
		}
	}
	for _, pk := range banned {
		var arch game.RTABotBuildArchetype
		if buildByGUID != nil {
			arch = buildByGUID[pk.ID]
		}
		spec := game.RTABotUnitSpec{
			GUID:      pk.ID,
			TableID:   pk.TableID,
			Archetype: arch,
			Tier:      buildTier,
		}
		if isApex {
			spec.SlowBuild = rtaBotApexSlowBuildOf(apexBP, pk.TableID)
		}
		specs = append(specs, spec)
	}
	return game.NewRTABotSquadSource(botUID, botName, specs)
}

func rtaBotRecentHeroSet(profile *rtaBotProfile) map[int32]bool {
	if profile == nil || len(profile.RecentHeroIDs) == 0 {
		return nil
	}
	m := make(map[int32]bool, len(profile.RecentHeroIDs))
	for _, id := range profile.RecentHeroIDs {
		if id > 0 {
			m[id] = true
		}
	}
	return m
}

func rtaBotCfg(cfg *config.ConfigManager) *config.ConfigManager {
	if cfg != nil {
		return cfg
	}
	return config.GetConfigManager()
}

func rtaBotStrategyOf(profile *rtaBotProfile) string {
	if profile != nil && profile.Strategy != "" {
		return profile.Strategy
	}
	return rtaBotStrategySpeedCleave
}

func rtaBotMatchSeedOf(profile *rtaBotProfile) int64 {
	if profile == nil {
		return 0
	}
	return profile.MatchSeed
}

// rtaBotSeedJitter 基于 SplitMix64 在 [-span, +span] 产生确定性受控偏好抖动。
// 当 seed == 0（测试手构无种子档案）或 span <= 0 时固定返回 0，保持完全向后兼容。
func rtaBotSeedJitter(seed int64, phase uint64, tableID int32, span int32) int32 {
	if seed == 0 || span <= 0 {
		return 0
	}
	x := uint64(seed) ^ (phase * 0x9e3779b97f4a7c15) ^ (uint64(uint32(tableID)) * 0xbf58476d1ce4e5b9)
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x = x ^ (x >> 31)
	width := uint64(span)*2 + 1
	return int32(x%width) - span
}

func rtaBotGetAG(cfg *config.ConfigManager, tableID int32) (*config.ArmorGirlConfig, bool) {
	if cfg == nil || tableID <= 0 {
		return nil, false
	}
	return cfg.GetArmorGirl(tableID)
}

func rtaBotIsLegalTableID(cfg *config.ConfigManager, tableID int32) bool {
	return game.IsRTABotLegalTableID(cfg, tableID)
}

func rtaBotPairConflict(cfg *config.ConfigManager, a, b int32) bool {
	if a <= 0 || b <= 0 {
		return false
	}
	if a == b {
		return true
	}
	if cfg != nil && cfg.AreArmorGirlsSameAGConflict(a, b) {
		return true
	}
	return false
}

func rtaBotSliceHasConflict(cfg *config.ConfigManager, list []int32, tableID int32) bool {
	for _, item := range list {
		if rtaBotPairConflict(cfg, item, tableID) {
			return true
		}
	}
	return false
}

func rtaBotPicksHaveConflict(cfg *config.ConfigManager, picks []model.RTAPick, tableID int32) bool {
	for _, pk := range picks {
		if rtaBotPairConflict(cfg, pk.TableID, tableID) {
			return true
		}
	}
	return false
}

func rtaBotPickConflict(cfg *config.ConfigManager, tableID int32, ctx rtaBotBPContext) bool {
	if !rtaBotIsLegalTableID(cfg, tableID) {
		return true
	}
	if rtaBotSliceHasConflict(cfg, ctx.SystemBans, tableID) ||
		rtaBotSliceHasConflict(cfg, ctx.BotPreBans, tableID) ||
		rtaBotSliceHasConflict(cfg, ctx.HumanPreBans, tableID) ||
		rtaBotPicksHaveConflict(cfg, ctx.BotPicks, tableID) ||
		rtaBotPicksHaveConflict(cfg, ctx.HumanPicks, tableID) {
		return true
	}
	return false
}

func rtaBotRoleOf(cfg *config.ConfigManager, tableID int32) rtaBotRole {
	if entry, ok := rtaBotMetaByID[tableID]; ok {
		return entry.Role
	}
	if ag, ok := rtaBotGetAG(cfg, tableID); ok && ag != nil {
		switch ag.Career {
		case 5:
			return rtaRoleHealer
		case 3:
			return rtaRoleBruiser
		case 4:
			return rtaRoleOpener
		case 2:
			if ag.BaseHP >= 350 && ag.BaseAtk < 95 {
				return rtaRoleBruiser
			}
			return rtaRoleDPS
		default:
			return rtaRoleDPS
		}
	}
	return rtaRoleDPS
}

func rtaBotArchetypeForRole(cfg *config.ConfigManager, tableID int32, role rtaBotRole) game.RTABotBuildArchetype {
	if entry, ok := rtaBotMetaByID[tableID]; ok {
		return entry.Archetype
	}
	return game.DefaultRTABotArchetypeFor(cfg, tableID)
}

func rtaBotDefaultSpeedPriorityForRole(role rtaBotRole) int {
	switch role {
	case rtaRoleOpener:
		return 1
	case rtaRoleHealer:
		return 2
	case rtaRoleBruiser:
		return 3
	default:
		return 4
	}
}

func rtaBotTrimSlotRank(arch game.RTABotBuildArchetype) int32 {
	switch arch {
	case game.RTABotArchetypeDefTank, game.RTABotArchetypeHPBruiser, game.RTABotArchetypeCounterBruiser:
		return 1
	case game.RTABotArchetypeSpeedOpener, game.RTABotArchetypeDebuffOpener:
		return 2
	case game.RTABotArchetypeSpeedBurstDPS, game.RTABotArchetypeLifestealCarry,
		game.RTABotArchetypeDebuffCleave, game.RTABotArchetypeNoCritAtkDoT, game.RTABotArchetypeCritCycleSupport:
		return 3
	case game.RTABotArchetypeSpeedHealer, game.RTABotArchetypeAtkHealer:
		return 4
	default:
		return 3
	}
}

func rtaBotSpeedPriorityFor(cfg *config.ConfigManager, profile *rtaBotProfile, tableID int32, arch game.RTABotBuildArchetype) int {
	if profile != nil {
		if bp, ok := lookupRTABotBlueprint(profile.Strategy); ok {
			for _, sl := range bp.Core {
				if sl.TableID == tableID {
					return sl.SpeedPriority
				}
			}
			for _, sl := range bp.Flex {
				if sl.TableID == tableID {
					return sl.SpeedPriority
				}
			}
		}
		if isRTABotApexBP(profile) {
			if entry, ok := rtaBotApexMetaByID[tableID]; ok && entry.SpeedPriority > 0 {
				return entry.SpeedPriority
			}
		}
	}
	if entry, ok := rtaBotMetaByID[tableID]; ok && entry.SpeedPriority > 0 {
		return entry.SpeedPriority
	}
	switch arch {
	case game.RTABotArchetypeSpeedOpener:
		return 1
	case game.RTABotArchetypeDebuffOpener:
		return 2
	case game.RTABotArchetypeCritCycleSupport, game.RTABotArchetypeSpeedHealer, game.RTABotArchetypeAtkHealer:
		return 3
	default:
		return rtaBotDefaultSpeedPriorityForRole(rtaBotRoleOf(cfg, tableID))
	}
}

func rtaBotBuildPowerScore(p model.RTAPick) int32 {
	return p.Star*6 + p.Level/4 + p.Tech*5 + p.Rank*6 + p.ExclWeapon*25
}

func rtaBotMetaThreatScore(cfg *config.ConfigManager, tableID int32) int32 {
	var sc int32
	if entry, ok := rtaBotMetaByID[tableID]; ok {
		sc += entry.TierScore / 2
	}
	if ag, ok := rtaBotGetAG(cfg, tableID); ok && ag != nil {
		if ag.SpAG == 1 {
			sc += 30
		}
		if ag.Speed >= 115000 {
			sc += 22
		} else if ag.Speed >= 110000 {
			sc += 12
		}
		sc += ag.Rare * 3
	}
	return sc
}

func rtaBotCounterStrategyThreat(cfg *config.ConfigManager, tableID int32, strategy string) int32 {
	role := rtaBotRoleOf(cfg, tableID)
	ag, _ := rtaBotGetAG(cfg, tableID)
	switch strategy {
	case rtaBotStrategySpeedCleave, rtaBotStrategyLowStarPerpetual:
		if role == rtaRoleOpener || (ag != nil && ag.Speed >= 115000) || role == rtaRoleBruiser {
			return 20
		}
	case rtaBotStrategyCounterBruiser, rtaBotStrategyImmortalCounter, rtaBotStrategyLowStarSuppress:
		if role == rtaRoleDPS || (ag != nil && ag.SpAG == 1) {
			return 20
		}
	case rtaBotStrategyTempoControl, rtaBotStrategyDotDetonate:
		if role == rtaRoleHealer || (ag != nil && ag.Speed >= 118000) {
			return 20
		}
	case rtaBotStrategyBerserkLowHP:
		if role == rtaRoleOpener || role == rtaRoleDPS {
			return 18
		}
	case rtaBotStrategyOpenMetaWildcard:
		if ag != nil && (ag.SpAG == 1 || ag.Speed >= 118000) {
			return 16
		}
	}
	return 0
}

func allocRTABotGUID(profile *rtaBotProfile, existing []model.RTAPick) int32 {
	used := make(map[int32]bool, len(existing)+8)
	for _, pk := range existing {
		if pk.ID > 0 {
			used[pk.ID] = true
		}
	}
	if profile != nil && profile.BuildByGUID != nil {
		for gid := range profile.BuildByGUID {
			if gid > 0 {
				used[gid] = true
			}
		}
	}
	next := rtaBotProfileGUIDStart
	if profile != nil && profile.NextGUID > 0 {
		next = profile.NextGUID
	}
	for used[next] {
		next++
	}
	if profile != nil {
		profile.NextGUID = next + 1
	}
	return next
}
