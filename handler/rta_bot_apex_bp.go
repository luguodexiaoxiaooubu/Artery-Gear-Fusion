package handler

// Apex RTA 最高难度档位：6 套节奏榜 T0/RTA-S 顶级 Meta 蓝图、63 名巅峰元池、
// 10 簇实时克制选人矩阵、精准 PreBan/Ban2 天敌封锁与分段加权遭遇率。
//
// 硬约束：
//   - 保持既有 Wave 6 的 rtaBotBlueprints(8) / rtaBotStrategies(9) / rtaBotCuratedPool 零改动；
//   - 全 6 套 Apex 蓝图与 rtaBotApexMetaTable 100% 落于 172 合法战姬池且内部零 sameAg 冲突；
//   - 不触碰 *storage.Store，不污染 2P 真人房，严格确定性复现。

import (
	"math/rand"
	"sort"

	"server/config"
	"server/game"
	"server/model"
)

// rtaBotTier 标识单人 RTA AI 影子对手的难度档位（零值兼容 Wave 6 宗师档）。
type rtaBotTier uint8

const (
	rtaBotTierGrandmaster rtaBotTier = 0 // Wave 6 宗师档（9 策略 + Lv0 深研标准构筑 + 2-ply 战术 AI）
	rtaBotTierApex        rtaBotTier = 1 // 巅峰档（6 套节奏榜 Meta + Lv5 半深研顶配构筑 + 跨单位 2/3-ply 战术 AI）
	rtaBotTierMythic      rtaBotTier = 2 // 神域满深研档（6 套节奏榜 Meta + Lv10 满深研顶配构筑 + 跨单位 2/3-ply 战术 AI）
	rtaBotTierRookie      rtaBotTier = 3 // 新锐档（5★ Lv50 + 觉醒4 + 军衔4 + 6★Lv12 3档副词条 + 205速上限）
	rtaBotTierVeteran     rtaBotTier = 4 // 精锐档（6★ Lv60 + 觉醒5 + 军衔5 + 6★Lv15 4档副词条 + 242速上限）
)

func (t rtaBotTier) isApexOrHigher() bool {
	return t == rtaBotTierApex || t == rtaBotTierMythic
}

// tacticalLevel 返回战中战术 AI 等级（0=Rookie, 1=Veteran, 2=Grandmaster, 3=Apex, 4=Mythic）。
func (t rtaBotTier) tacticalLevel() uint8 {
	switch t {
	case rtaBotTierRookie:
		return 0
	case rtaBotTierVeteran:
		return 1
	case rtaBotTierGrandmaster:
		return 2
	case rtaBotTierApex:
		return 3
	case rtaBotTierMythic:
		return 4
	default:
		return 2
	}
}

func (t rtaBotTier) stepDown() rtaBotTier {
	switch t {
	case rtaBotTierMythic:
		return rtaBotTierApex
	case rtaBotTierApex:
		return rtaBotTierGrandmaster
	case rtaBotTierGrandmaster:
		return rtaBotTierVeteran
	case rtaBotTierVeteran:
		return rtaBotTierRookie
	default:
		return rtaBotTierRookie
	}
}

const (
	// 6 套源自节奏榜 PDF 的巅峰 Apex RTA 体系蓝图 ID
	rtaBotStrategyApexSpdCleave       = "apex_spd_cleave"       // 巅峰·极速抢控核爆流
	rtaBotStrategyApexJessieWall      = "apex_jessie_wall"      // 巅峰·专武杰西反击铁桶阵
	rtaBotStrategyApexImmortalRevive  = "apex_immortal_revive"  // 巅峰·秽土转生锁血复活流
	rtaBotStrategyApexStripLockdown   = "apex_strip_lockdown"   // 巅峰·一速群驱缘神封锁链
	rtaBotStrategyApexAssistSnipe     = "apex_assist_snipe"     // 巅峰·双维多利亚援护点杀流
	rtaBotStrategyApexReactiveCounter = "apex_reactive_counter" // 巅峰·后手反制闪避游击阵

	rtaBotRookieGuildName  = "纽带新训舰队"
	rtaBotVeteranGuildName = "阵线联合编队"
	rtaBotApexGuildName    = "地月军演荣誉团"
	rtaBotMythicGuildName  = "纽带最高司令部"
	rtaBotRyzaTableID      = int32(10040001) // 炼金术士·莱莎琳·斯托特（被动 15400102 将自身 30% 伤害分摊给 1 号位友军，严禁站 1 号位）
	rtaBotUrsulaTableID    = int32(10000144) // 乌苏拉（被动 15014402 使 1 号位友军为 4 号位友军分担 35% 伤害）

	rtaBotJitterPhaseWildcard uint64 = 98
	rtaBotJitterPhaseTier     uint64 = 99
)

type rtaApexMetaTag uint32

const (
	rtaApexTagRTAS          rtaApexMetaTag = 1 << iota // 节奏榜 RTA S 核心人权（7 名）
	rtaApexTagSpeedSingle                              // 一速单体爆发威胁
	rtaApexTagNonAtk                                   // 非攻拉条/增益拐
	rtaApexTagCounterAssist                            // 反击/追击/援护体系
	rtaApexTagRevive                                   // 复活/不屈体系
	rtaApexTagHpLock                                   // 锁血肉队
	rtaApexTagTankWall                                 // 高甲/高血肉坦阵地
	rtaApexTagAoEPen                                   // 群体贯穿/百穿核
	rtaApexTagEvasion                                  // 闪避反击体系
	rtaApexTagShield                                   // 高额护盾阵
	rtaApexTagDebuffControl                            // 强控/驱散/Debuff 封锁
	rtaApexTagAntiRevive                               // 核心破坏/复归禁止
	rtaApexTagCleanse                                  // 高频群清/强续航解控
)

type rtaBotApexMetaEntry struct {
	TableID       int32
	Role          rtaBotRole
	TierScore     int32 // 90..110（RTA S = 106..110）
	SpeedPriority int   // 默认队内出手梯度（1..4）
	SlowBuild     bool  // true 表示沉底反击/自拉条/护盾慢核
	Tags          rtaApexMetaTag
}

// 5 档强游戏相关展示名池（均取材自《机动战姬：聚变》原版势力/系谱/演习荣誉，严格 <= 8 字对齐客户端创角上限）。
var rtaBotRookieDisplayNames = []string{
	"山猫见习指挥",
	"胡萝卜试飞员",
	"锻米尔科研学员",
	"阵线新晋飞行员",
	"骨架学院预备生",
	"奥特兰德见习生",
	"燃风矿团整备员",
	"十字星执勤委员",
}

var rtaBotVeteranDisplayNames = []string{
	"阵线卫队中队长",
	"鹰身女妖突击手",
	"蜘蛛特工联络官",
	"空降师团领航员",
	"纳诺克斯韧钢营",
	"先锋粒子实验官",
	"锻米尔荣誉学士",
	"蝠音猎人侦察班",
}

var rtaBotApexDisplayNames = []string{
	"奥托露娜的骑士",
	"阵线传奇飞行员",
	"先锋宇宙射线组",
	"重锤工业夺魁者",
	"纳诺克斯熔金卫",
	"煌顶比武归真者",
	"禁区无冕征服者",
	"猫球贤王近卫团",
}

var rtaBotMythicDisplayNames = []string{
	"奥托露娜的统帅",
	"锻米尔智慧之花",
	"地月军演元帅",
	"纽带舰队总指挥",
	"奥托露娜大侯爵",
	"傀儡战争终结者",
	"苍蓝断穹元帅",
	"深海遗民仲裁官",
}

// 分档原版已开放（isOpen=1）演习/段位头像框（源自 AvatarframeData_Xls）。
var rtaBotRookieHeadFrames = []int32{2000, 3021, 3042, 3038}
var rtaBotVeteranHeadFrames = []int32{3008, 3020, 3041, 3037}
var rtaBotGrandmasterHeadFrames = []int32{3003, 3010, 3019, 3040}
var rtaBotApexHeadFrames = []int32{3002, 3005, 3011, 3035, 3039}
var rtaBotMythicHeadFrames = []int32{3001, 3007, 3018, 3048}

// 全部经 AvatarData_Xls 核实 isOpen=1 且具备完整立绘 getSource 的原版战姬/指挥官头像池。
var rtaBotAllLegalAvatarIcons = []int32{
	4001, // 妮欧
	4007, // 零四
	4012, // 希尔维娅
	4046, // 修罗
	4058, // 千早
	4062, // 伊莎贝尔
	4063, // 爱丽丝
	4068, // 杰西
	4070, // 维多利亚
	4075, // 北斗
	4081, // 神乐
	4090, // 希里乌斯
	4096, // 洛可
	4112, // 篝
	4501, // 梅尔
	4602, // 首脑
	4603, // 占卜师-蕾拉
	4606, // 猫球贤王
	4608, // 迷你妮欧
	4611, // 克拉丽丝(恋依旧)
	4612, // 卡佩拉mini版
	4615, // 梅尔向前冲
	4617, // 战局交流会
	4621, // 爱丽丝·白兔糖
}

// 按策略偏好匹配的同档位主题呼应展示名（每项均严格隶属对应档位池，供策略联动抽选）。
var rtaBotStrategyPreferredNames = map[rtaBotTier]map[string][]string{
	rtaBotTierRookie: {
		rtaBotStrategyLowStarPerpetual: {"胡萝卜试飞员", "山猫见习指挥"},
		rtaBotStrategyLowStarSuppress:  {"山猫见习指挥", "燃风矿团整备员"},
		rtaBotStrategySpeedCleave:      {"阵线新晋飞行员", "胡萝卜试飞员"},
		rtaBotStrategyDotDetonate:      {"锻米尔科研学员", "骨架学院预备生"},
		rtaBotStrategyTempoControl:     {"十字星执勤委员", "锻米尔科研学员"},
		rtaBotStrategyCounterBruiser:   {"燃风矿团整备员", "奥特兰德见习生"},
		rtaBotStrategyImmortalCounter:  {"骨架学院预备生", "奥特兰德见习生"},
		rtaBotStrategyBerserkLowHP:     {"燃风矿团整备员", "阵线新晋飞行员"},
		rtaBotStrategyOpenMetaWildcard: {"奥特兰德见习生", "锻米尔科研学员"},
	},
	rtaBotTierVeteran: {
		rtaBotStrategyLowStarPerpetual: {"鹰身女妖突击手", "空降师团领航员"},
		rtaBotStrategyLowStarSuppress:  {"阵线卫队中队长", "纳诺克斯韧钢营"},
		rtaBotStrategySpeedCleave:      {"鹰身女妖突击手", "空降师团领航员"},
		rtaBotStrategyDotDetonate:      {"先锋粒子实验官", "锻米尔荣誉学士"},
		rtaBotStrategyTempoControl:     {"蜘蛛特工联络官", "蝠音猎人侦察班"},
		rtaBotStrategyCounterBruiser:   {"纳诺克斯韧钢营", "阵线卫队中队长"},
		rtaBotStrategyImmortalCounter:  {"阵线卫队中队长", "锻米尔荣誉学士"},
		rtaBotStrategyBerserkLowHP:     {"蝠音猎人侦察班", "鹰身女妖突击手"},
		rtaBotStrategyOpenMetaWildcard: {"锻米尔荣誉学士", "先锋粒子实验官"},
	},
	rtaBotTierGrandmaster: {
		rtaBotStrategyLowStarPerpetual: {"阵线王牌飞行员", "卫戍特派战术官"},
		rtaBotStrategyLowStarSuppress:  {"白银骑士团参谋", "纳诺克斯锻银卫"},
		rtaBotStrategySpeedCleave:      {"阵线王牌飞行员", "天之刃强袭指挥"},
		rtaBotStrategyDotDetonate:      {"净化者特勤队长", "锻米尔才思导师"},
		rtaBotStrategyTempoControl:     {"锻米尔才思导师", "卫戍特派战术官"},
		rtaBotStrategyCounterBruiser:   {"白银骑士团参谋", "纳诺克斯锻银卫"},
		rtaBotStrategyImmortalCounter:  {"七武士剑道教官", "净化者特勤队长"},
		rtaBotStrategyBerserkLowHP:     {"天之刃强袭指挥", "七武士剑道教官"},
		rtaBotStrategyOpenMetaWildcard: {"卫戍特派战术官", "白银骑士团参谋"},
	},
	rtaBotTierApex: {
		rtaBotStrategyApexSpdCleave:       {"阵线传奇飞行员", "先锋宇宙射线组"},
		rtaBotStrategyApexJessieWall:      {"奥托露娜的骑士", "重锤工业夺魁者"},
		rtaBotStrategyApexImmortalRevive:  {"猫球贤王近卫团", "煌顶比武归真者"},
		rtaBotStrategyApexStripLockdown:   {"奥托露娜的骑士", "禁区无冕征服者"},
		rtaBotStrategyApexAssistSnipe:     {"纳诺克斯熔金卫", "先锋宇宙射线组"},
		rtaBotStrategyApexReactiveCounter: {"煌顶比武归真者", "禁区无冕征服者"},
	},
	rtaBotTierMythic: {
		rtaBotStrategyApexSpdCleave:       {"苍蓝断穹元帅", "地月军演元帅"},
		rtaBotStrategyApexJessieWall:      {"奥托露娜的统帅", "奥托露娜大侯爵"},
		rtaBotStrategyApexImmortalRevive:  {"深海遗民仲裁官", "纽带舰队总指挥"},
		rtaBotStrategyApexStripLockdown:   {"锻米尔智慧之花", "奥托露娜大侯爵"},
		rtaBotStrategyApexAssistSnipe:     {"傀儡战争终结者", "地月军演元帅"},
		rtaBotStrategyApexReactiveCounter: {"纽带舰队总指挥", "傀儡战争终结者"},
	},
}

// 按策略关联招牌战姬头像（全部隶属 rtaBotAllLegalAvatarIcons）。
var rtaBotStrategyAvatarIcons = map[string][]int32{
	rtaBotStrategyApexSpdCleave:       {4090, 4075, 4046},       // 希里乌斯 / 北斗 / 修罗
	rtaBotStrategyApexJessieWall:      {4068, 4012, 4062},       // 杰西 / 希尔维娅 / 伊莎贝尔
	rtaBotStrategyApexImmortalRevive:  {4081, 4611, 4606},       // 神乐 / 克拉丽丝 / 猫球贤王
	rtaBotStrategyApexStripLockdown:   {4062, 4007, 4617},       // 伊莎贝尔 / 零四 / 战局交流会
	rtaBotStrategyApexAssistSnipe:     {4070, 4603, 4112},       // 维多利亚 / 占卜师-蕾拉 / 篝
	rtaBotStrategyApexReactiveCounter: {4007, 4075, 4081},       // 零四 / 北斗 / 神乐
	rtaBotStrategyLowStarPerpetual:    {4001, 4608, 4063, 4501}, // 妮欧 / 迷你妮欧 / 爱丽丝 / 梅尔
	rtaBotStrategyLowStarSuppress:     {4001, 4501, 4615, 4612}, // 妮欧 / 梅尔 / 梅尔向前冲 / 卡佩拉
	rtaBotStrategyImmortalCounter:     {4046, 4611, 4081},       // 修罗 / 克拉丽丝 / 神乐
	rtaBotStrategySpeedCleave:         {4090, 4063, 4621, 4075}, // 希里乌斯 / 爱丽丝 / 爱丽丝·白兔糖 / 北斗
	rtaBotStrategyDotDetonate:         {4096, 4058, 4112},       // 洛可 / 千早 / 篝
	rtaBotStrategyTempoControl:        {4062, 4007, 4617, 4612}, // 伊莎贝尔 / 零四 / 战局交流会 / 卡佩拉
	rtaBotStrategyCounterBruiser:      {4068, 4012, 4070},       // 杰西 / 希尔维娅 / 维多利亚
	rtaBotStrategyBerserkLowHP:        {4046, 4112, 4070},       // 修罗 / 篝 / 维多利亚
	rtaBotStrategyOpenMetaWildcard:    {4602, 4606, 4603, 4001}, // 首脑 / 猫球贤王 / 占卜师-蕾拉 / 妮欧
}

func rtaBotDisplayNamesForTier(tier rtaBotTier) []string {
	switch tier {
	case rtaBotTierRookie:
		return rtaBotRookieDisplayNames
	case rtaBotTierVeteran:
		return rtaBotVeteranDisplayNames
	case rtaBotTierApex:
		return rtaBotApexDisplayNames
	case rtaBotTierMythic:
		return rtaBotMythicDisplayNames
	default:
		return rtaBotDisplayNames
	}
}

func rtaBotGuildNameForTier(tier rtaBotTier) string {
	switch tier {
	case rtaBotTierRookie:
		return rtaBotRookieGuildName
	case rtaBotTierVeteran:
		return rtaBotVeteranGuildName
	case rtaBotTierApex:
		return rtaBotApexGuildName
	case rtaBotTierMythic:
		return rtaBotMythicGuildName
	default:
		return rtaBotGrandmasterGuildName
	}
}

func rtaBotHeadFramesForTier(tier rtaBotTier) []int32 {
	switch tier {
	case rtaBotTierRookie:
		return rtaBotRookieHeadFrames
	case rtaBotTierVeteran:
		return rtaBotVeteranHeadFrames
	case rtaBotTierApex:
		return rtaBotApexHeadFrames
	case rtaBotTierMythic:
		return rtaBotMythicHeadFrames
	default:
		return rtaBotGrandmasterHeadFrames
	}
}

func pickRTABotIdentity(rng *rand.Rand, tier rtaBotTier, strategy string, recentNames []string) (name, guildName string, head, icon int32) {
	guildName = rtaBotGuildNameForTier(tier)
	fullPool := rtaBotDisplayNamesForTier(tier)
	if len(fullPool) == 0 {
		fullPool = rtaBotDisplayNames
	}

	recentSet := make(map[string]bool, len(recentNames))
	for _, n := range recentNames {
		if n != "" {
			recentSet[n] = true
		}
	}

	filterFresh := func(pool []string) []string {
		if len(recentSet) == 0 {
			return pool
		}
		out := make([]string, 0, len(pool))
		for _, cand := range pool {
			if cand != "" && !recentSet[cand] {
				out = append(out, cand)
			}
		}
		return out
	}

	// 优先以 70% 概率匹配当前策略对应主题名（仍受跨局去重约束），其余 30% 在同档全池轮换，兼顾策略契合与新鲜度。
	var chosenPool []string
	if prefMap := rtaBotStrategyPreferredNames[tier]; prefMap != nil {
		if pref := prefMap[strategy]; len(pref) > 0 && rng.Intn(100) < 70 {
			if freshPref := filterFresh(pref); len(freshPref) > 0 {
				chosenPool = freshPref
			}
		}
	}
	if len(chosenPool) == 0 {
		if freshAll := filterFresh(fullPool); len(freshAll) > 0 {
			chosenPool = freshAll
		} else {
			chosenPool = fullPool
		}
	}
	name = chosenPool[rng.Intn(len(chosenPool))]

	frames := rtaBotHeadFramesForTier(tier)
	if len(frames) > 0 {
		head = frames[rng.Intn(len(frames))]
	} else {
		head = rtaBotProfileDefaultHead
	}

	if stratIcons := rtaBotStrategyAvatarIcons[strategy]; len(stratIcons) > 0 && rng.Intn(100) < 75 {
		icon = stratIcons[rng.Intn(len(stratIcons))]
	} else if len(rtaBotAllLegalAvatarIcons) > 0 {
		icon = rtaBotAllLegalAvatarIcons[rng.Intn(len(rtaBotAllLegalAvatarIcons))]
	} else {
		icon = rtaBotProfileDefaultIcon
	}
	return name, guildName, head, icon
}

// rtaBotApexStrategies 为巅峰档专属 6 套节奏榜 Meta 蓝图列表。
var rtaBotApexStrategies = []string{
	rtaBotStrategyApexSpdCleave,
	rtaBotStrategyApexJessieWall,
	rtaBotStrategyApexImmortalRevive,
	rtaBotStrategyApexStripLockdown,
	rtaBotStrategyApexAssistSnipe,
	rtaBotStrategyApexReactiveCounter,
}

// rtaBotApexRecentBanPool 取自节奏榜全部 7 名 RTA S 与顶级 RTA A/Arena S 威胁核心。
var rtaBotApexRecentBanPool = []int32{
	10000191, // 不动疾风.北斗 (RTA S)
	10000198, // 荣耀骑士.希尔维娅 (RTA S)
	10000201, // 淬火明心.零四 (RTA S)
	10040011, // 光之箭.鹿目圆 (RTA S)
	10000217, // 至暗骑士.维多利亚 (RTA S)
	10000090, // 苍蓝明星.希里乌斯 (RTA S)
	10000068, // 王牌骑士.杰西 (RTA S)
	10000215, // 新星烁点.蕾拉 (RTA A / Arena S)
	10000062, // 白薇骑士.伊莎贝尔 (RTA A / Arena S)
	10000112, // 迷途红刃.篝 (RTA A / Arena S)
}

// rtaBotApexBlueprints 定义 6 套源自节奏榜 PDF 的最高难度 RTA 协同蓝图（全部合法且零 internal sameAg 冲突）。
var rtaBotApexBlueprints = []rtaBotBlueprint{
	{
		ID:               rtaBotStrategyApexSpdCleave,
		Name:             "巅峰·极速抢控核爆流",
		Apex:             true,
		SpeedGap:         6000,
		PreferredPreBans: []int32{10000068, 10000198, 10000215},
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000191, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 1}, // 因子北斗（1速必暴核爆）
			{TableID: 10000201, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 2}, // 超武装零四（128速百穿无敌）
			{TableID: 10000090, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 苍蓝希里乌斯（127速23循环）
			{TableID: 10000013, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4}, // 秘刺幻影（R4全队+12速光环）
			{TableID: 10000112, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},  // 迷途红刃篝（双一速群驱退条）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000126, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 2}, // 副会长今井
			{TableID: 10000217, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 至暗骑士维多利亚
			{TableID: 10000003, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4}, // 重装兔梅尔
			{TableID: 10000043, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 风魔忍
			{TableID: 10000075, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 2}, // 黑狐北斗
			{TableID: 10000002, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 猎犬蕾拉
		},
	},
	{
		ID:               rtaBotStrategyApexJessieWall,
		Name:             "巅峰·专武杰西反击铁桶阵",
		Apex:             true,
		PreferredPreBans: []int32{10000062, 10000201, 10000008},
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000068, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4, SlowBuild: true},        // 专武杰西（沉底高抗保护反伤）
			{TableID: 10000198, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 1},                         // 超武装希尔维娅（高防双暴控血）
			{TableID: 10040011, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 4, SlowBuild: true}, // 六反应鹿目圆（受击自推85%群穿）
			{TableID: 10000197, Archetype: game.RTABotArchetypeAtkHealer, SpeedPriority: 2},                       // 因子米尔维斯（常驻减伤独立增伤）
			{TableID: 10000130, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 3},                       // 乌娜（高血禁暴100%贯穿）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000170, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},              // 葛里欣（反群攻固防+全体无敌）
			{TableID: 10000046, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 3},                // 三天刃修罗（70%锁血回盾）
			{TableID: 10000156, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 3},                  // 辉锑普莉希亚（群穿40%减伤）
			{TableID: 10000219, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 2},                  // 夜烬普莉希亚（预套高额护盾）
			{TableID: 10000218, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},              // 程青烟（清CD配乌娜首轮开大）
			{TableID: 10040016, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4, SlowBuild: true}, // 佐仓杏子（20%分摊+全队暴抗）
		},
	},
	{
		ID:               rtaBotStrategyApexImmortalRevive,
		Name:             "巅峰·秽土转生锁血复活流",
		Apex:             true,
		PreferredPreBans: []int32{10040022, 10000002, 10000162},
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000215, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 3}, // 因子蕾拉（锁血反击+群复活不屈）
			{TableID: 10000220, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 1},    // 僧娑洛苏利尔（致死强保不屈+群清免疫）
			{TableID: 10000004, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 2},  // 因子妮欧（满血拉条复活+70%贯穿）
			{TableID: 10000081, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 1},    // 四天刃神乐（高速破魔续航321循环）
			{TableID: 10000101, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},    // 蕾薇希雅（RTA特化满血复活无敌奶）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10040016, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4, SlowBuild: true}, // 佐仓杏子
			{TableID: 10000108, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},              // 节制阿尔玛（全队复活+3T免疫）
			{TableID: 10000100, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},              // 希琳（极致群奶全清拉条）
			{TableID: 10000046, Archetype: game.RTABotArchetypeHPBruiser, SpeedPriority: 3},                // 三天刃修罗
			{TableID: 10000129, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},              // 奶油兔可琳姆
		},
	},
	{
		ID:               rtaBotStrategyApexStripLockdown,
		Name:             "巅峰·一速群驱缘神封锁链",
		Apex:             true,
		SpeedGap:         7000,
		PreferredPreBans: []int32{10000185, 10000191, 10000081},
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000112, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},                  // 迷途红刃篝（1速无反击群驱退条）
			{TableID: 10000062, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},                  // 白薇伊莎贝尔（无反击全驱大破甲禁强）
			{TableID: 10000042, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},                  // 洛贝莉亚（对红+8%条无视命中群驱）
			{TableID: 10000138, Archetype: game.RTABotArchetypeDebuffCleave, SpeedPriority: 4, SlowBuild: true}, // 异旅苍响缘（底速高命中自推100%延CD无敌）
			{TableID: 10040012, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},                  // 影之烈焰晓美焰（绝对秩序禁拉条追回）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000222, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 世隙观者狸鞠（时序封锁）
			{TableID: 10000115, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},  // 阿黛拉（126速延3T CD）
			{TableID: 10000168, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 锋芒澄心刘星瑶（冰凝减速永控）
			{TableID: 10000053, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 2},  // 辉煌孔雀帕芙妮丝（群驱禁疗烧伤）
			{TableID: 10000201, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 超武装零四
			{TableID: 10000193, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // SP克拉丽丝
		},
	},
	{
		ID:               rtaBotStrategyApexAssistSnipe,
		Name:             "巅峰·双维多利亚援护点杀流",
		Apex:             true,
		PreferredPreBans: []int32{10000198, 10000109, 10000201},
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000217, Archetype: game.RTABotArchetypeDebuffOpener, SpeedPriority: 1},                    // 至暗骑士维多利亚（无接触群驱破甲双援护）
			{TableID: 10000070, Archetype: game.RTABotArchetypeCounterBruiser, SpeedPriority: 4, SlowBuild: true}, // 黑月骑士维多利亚（沉底不可选中双体溅射）
			{TableID: 10000197, Archetype: game.RTABotArchetypeAtkHealer, SpeedPriority: 2},                       // 因子米尔维斯（独立增伤+S1援护）
			{TableID: 10000002, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3},                   // 猎犬蕾拉（高甲特攻+核心破坏禁复活）
			{TableID: 10000120, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 1},                     // 鸢尾眷属克拉丽丝（单拉80%大攻爆伤）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000063, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 2},   // 爱丽丝（备选追加回合拐）
			{TableID: 10000090, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 苍蓝明星希里乌斯
			{TableID: 10000178, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 2},       // 欢唱兔娜娜因（稳定拉最高攻援护）
			{TableID: 10040014, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 4}, // 金黄之丝巴麻美（群体百穿）
			{TableID: 10000221, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3}, // 千织银梭纱卡布拉
		},
	},
	{
		ID:               rtaBotStrategyApexReactiveCounter,
		Name:             "巅峰·后手反制闪避游击阵",
		Apex:             true,
		PreferredPreBans: []int32{10000060, 10000198, 10000068},
		Core: []rtaBotBlueprintSlot{
			{TableID: 10000201, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 1},  // 超武装零四（反非攻抑拉条百穿无敌）
			{TableID: 10000097, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 3},  // 猎影追锋尤伊（敌非攻满能追回全清）
			{TableID: 10040022, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 2}, // 短剑（偏斜反击+核心破坏禁复活）
			{TableID: 10000216, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 2}, // 灼灼明星希里乌斯（必定闪避逆属暴击）
			{TableID: 10000190, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 3}, // 超武装凯蒂（偏斜反击电磁杀手）
		},
		Flex: []rtaBotBlueprintSlot{
			{TableID: 10000060, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 3},               // 零天刃出云（闪避克星S3必中追击）
			{TableID: 10000008, Archetype: game.RTABotArchetypeSpeedBurstDPS, SpeedPriority: 2},                // 破雷弛风菲蒂（破全盾对盾百穿）
			{TableID: 10000185, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 2},                  // 因子孔雀（自动群清+高速减伤）
			{TableID: 10000162, Archetype: game.RTABotArchetypeDefTank, SpeedPriority: 4, SlowBuild: true},     // 愿之魔法少女拉莉丝（开局复归禁止）
			{TableID: 10000109, Archetype: game.RTABotArchetypeSpeedHealer, SpeedPriority: 4, SlowBuild: true}, // 战车戴安娜（反援护反击套盾减穿）
			{TableID: 10000158, Archetype: game.RTABotArchetypeLifestealCarry, SpeedPriority: 3},               // 狂兽娅格林（绕过锁血强杀）
			{TableID: 10000192, Archetype: game.RTABotArchetypeSpeedOpener, SpeedPriority: 2},                  // 行路踏雪格蕾丝（开局标记牵制）
		},
	},
}

var rtaBotApexBlueprintByID = func() map[string]rtaBotBlueprint {
	m := make(map[string]rtaBotBlueprint, len(rtaBotApexBlueprints))
	for _, bp := range rtaBotApexBlueprints {
		m[bp.ID] = bp
	}
	return m
}()

// lookupRTABotBlueprint 统一检索原有蓝图和按档位分配的扩展阵容。
func lookupRTABotBlueprint(id string) (rtaBotBlueprint, bool) {
	if bp, ok := rtaBotBlueprintByID[id]; ok {
		return bp, true
	}
	if _, ok := rtaPoolIndex.designs[id]; ok && config.GetConfigManager().IsLoaded() {
		b, found := rtaExtendedBlueprints()[id]
		return b, found
	}
	bp, ok := rtaBotApexBlueprintByID[id]
	return bp, ok
}

// isRTABotApexStrategy 判断策略是否采用高阶构筑。
func isRTABotApexStrategy(strategy string) bool {
	if d, ok := rtaPoolIndex.designs[strategy]; ok {
		return d.tier.isApexOrHigher()
	}
	_, ok := rtaBotApexBlueprintByID[strategy]
	return ok
}

// isRTABotApexBP 判断当前档案是否走 Apex/Mythic BP/配速/顶配构筑管线：
// 显式指定 Apex 蓝图或 Apex/Mythic 档未覆写为 Standard 策略时返回 true；
// 若测试覆写了 Standard 策略（如 lowstar_perpetual / open_meta_wildcard），自动回落 Standard 保持零回归。
func isRTABotApexBP(profile *rtaBotProfile) bool {
	if profile == nil {
		return false
	}
	if isRTABotApexStrategy(profile.Strategy) {
		return true
	}
	return profile.Tier.isApexOrHigher() && profile.Strategy == ""
}

func rtaBotBuildTierForProfile(profile *rtaBotProfile) game.RTABotBuildTier {
	if profile == nil {
		return game.RTABotBuildTierStandard
	}
	switch profile.Tier {
	case rtaBotTierRookie:
		return game.RTABotBuildTierRookie
	case rtaBotTierVeteran:
		return game.RTABotBuildTierVeteran
	case rtaBotTierMythic:
		if isRTABotApexBP(profile) {
			return game.RTABotBuildTierMythic
		}
		return game.RTABotBuildTierStandard
	case rtaBotTierApex:
		if isRTABotApexBP(profile) {
			return game.RTABotBuildTierApex
		}
		return game.RTABotBuildTierStandard
	default:
		if isRTABotApexBP(profile) {
			return game.RTABotBuildTierApex
		}
		return game.RTABotBuildTierStandard
	}
}

// rtaBotApexWildcardBoostIDs 为高段位 AdaptiveWildcard 模式（~25%）加权的非蓝图 Core[0..1] 强力对策与特色核心，
// 避免高分段对局长期固化在相同的 11 张 Core[0..1] 战姬上。
var rtaBotApexWildcardBoostIDs = map[int32]int32{
	10000046: 26, // 三天刃修罗
	10040001: 26, // 莱莎
	10000144: 28, // 乌苏拉
	10000219: 26, // 夜烬骑士普莉希亚
	10000060: 26, // 零天刃出云
	10000109: 26, // 战车戴安娜
	10040016: 26, // 赤红之枪佐仓杏子
	10000193: 26, // SP克拉丽丝
	10000170: 22, // 葛里欣
	10000156: 22, // 辉锑普莉希亚
	10000008: 22, // 超武装菲蒂
	10000162: 22, // 拉莉丝
	10000158: 22, // 娅格林
	10000185: 22, // 因子孔雀
	10000218: 22, // 程青烟
	10000129: 22, // 可琳姆
	10000139: 22, // 玉藻前
	10000178: 22, // 娜娜因
	10040014: 22, // 巴麻美
	10000168: 22, // 刘星瑶
	10000221: 22, // 纱卡布拉
	10000222: 22, // 狸鞠
	10000115: 22, // 阿黛拉
	10000192: 22, // 超武装格蕾丝
	10000183: 22, // 洛蕾尔
}

// rtaBotApexMetaTable 收录节奏榜全部 7 名 RTA S、顶级 RTA A/Arena S、8 名专项对策卡及 3 名配表强 5★/SP（共 63 名，内部零 sameAg 冲突）。
var rtaBotApexMetaTable = []rtaBotApexMetaEntry{
	// === RTA S（7 名）===
	{TableID: 10000191, Role: rtaRoleOpener, TierScore: 110, SpeedPriority: 1, Tags: rtaApexTagRTAS | rtaApexTagSpeedSingle},
	{TableID: 10000198, Role: rtaRoleBruiser, TierScore: 110, SpeedPriority: 1, Tags: rtaApexTagRTAS | rtaApexTagTankWall | rtaApexTagAoEPen},
	{TableID: 10000201, Role: rtaRoleDPS, TierScore: 110, SpeedPriority: 1, Tags: rtaApexTagRTAS | rtaApexTagAoEPen},
	{TableID: 10000068, Role: rtaRoleBruiser, TierScore: 109, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagRTAS | rtaApexTagTankWall | rtaApexTagCounterAssist | rtaApexTagShield},
	{TableID: 10000217, Role: rtaRoleOpener, TierScore: 108, SpeedPriority: 1, Tags: rtaApexTagRTAS | rtaApexTagSpeedSingle | rtaApexTagCounterAssist},
	{TableID: 10000090, Role: rtaRoleDPS, TierScore: 107, SpeedPriority: 3, Tags: rtaApexTagRTAS | rtaApexTagSpeedSingle},
	{TableID: 10040011, Role: rtaRoleBruiser, TierScore: 106, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagRTAS | rtaApexTagAoEPen},

	// === T0 + 顶级 RTA A / Arena S ===
	{TableID: 10000215, Role: rtaRoleBruiser, TierScore: 104, SpeedPriority: 3, Tags: rtaApexTagRevive | rtaApexTagCounterAssist | rtaApexTagHpLock},
	{TableID: 10000197, Role: rtaRoleHealer, TierScore: 104, SpeedPriority: 2, Tags: rtaApexTagNonAtk | rtaApexTagCleanse},
	{TableID: 10000062, Role: rtaRoleOpener, TierScore: 103, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10000112, Role: rtaRoleOpener, TierScore: 103, SpeedPriority: 1, Tags: rtaApexTagDebuffControl},
	{TableID: 10000004, Role: rtaRoleDPS, TierScore: 102, SpeedPriority: 2, Tags: rtaApexTagRevive},
	{TableID: 10040022, Role: rtaRoleDPS, TierScore: 102, SpeedPriority: 2, Tags: rtaApexTagEvasion | rtaApexTagCounterAssist | rtaApexTagAntiRevive},
	{TableID: 10000216, Role: rtaRoleDPS, TierScore: 101, SpeedPriority: 2, Tags: rtaApexTagEvasion | rtaApexTagCounterAssist},
	{TableID: 10000097, Role: rtaRoleDPS, TierScore: 101, SpeedPriority: 3, Tags: rtaApexTagSpeedSingle},
	{TableID: 10000120, Role: rtaRoleOpener, TierScore: 100, SpeedPriority: 1, Tags: rtaApexTagNonAtk},
	{TableID: 10000013, Role: rtaRoleDPS, TierScore: 100, SpeedPriority: 4, Tags: rtaApexTagSpeedSingle},

	// === 其余 RTA A / Arena S 主力 ===
	{TableID: 10000190, Role: rtaRoleDPS, TierScore: 99, SpeedPriority: 3, Tags: rtaApexTagEvasion | rtaApexTagCounterAssist},
	{TableID: 10000002, Role: rtaRoleDPS, TierScore: 99, SpeedPriority: 3, Tags: rtaApexTagAntiRevive | rtaApexTagCounterAssist},
	{TableID: 10000081, Role: rtaRoleHealer, TierScore: 99, SpeedPriority: 1, Tags: rtaApexTagNonAtk | rtaApexTagCleanse},
	{TableID: 10000130, Role: rtaRoleBruiser, TierScore: 99, SpeedPriority: 3, Tags: rtaApexTagTankWall | rtaApexTagAntiRevive},
	{TableID: 10000042, Role: rtaRoleOpener, TierScore: 98, SpeedPriority: 1, Tags: rtaApexTagDebuffControl},
	{TableID: 10000220, Role: rtaRoleBruiser, TierScore: 98, SpeedPriority: 1, Tags: rtaApexTagRevive | rtaApexTagCleanse},
	{TableID: 10000070, Role: rtaRoleDPS, TierScore: 98, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagCounterAssist},
	{TableID: 10000138, Role: rtaRoleDPS, TierScore: 98, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagDebuffControl},
	{TableID: 10000170, Role: rtaRoleHealer, TierScore: 98, SpeedPriority: 2, Tags: rtaApexTagCleanse | rtaApexTagNonAtk},
	{TableID: 10000222, Role: rtaRoleOpener, TierScore: 97, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10040012, Role: rtaRoleOpener, TierScore: 97, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10040016, Role: rtaRoleBruiser, TierScore: 97, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagTankWall},
	{TableID: 10000185, Role: rtaRoleHealer, TierScore: 97, SpeedPriority: 2, Tags: rtaApexTagCleanse},
	{TableID: 10000046, Role: rtaRoleBruiser, TierScore: 96, SpeedPriority: 3, Tags: rtaApexTagHpLock | rtaApexTagShield},
	{TableID: 10000053, Role: rtaRoleOpener, TierScore: 96, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10000126, Role: rtaRoleDPS, TierScore: 96, SpeedPriority: 2, Tags: rtaApexTagSpeedSingle},
	{TableID: 10000115, Role: rtaRoleOpener, TierScore: 96, SpeedPriority: 1, Tags: rtaApexTagDebuffControl},
	{TableID: 10000060, Role: rtaRoleDPS, TierScore: 96, SpeedPriority: 3, Tags: rtaApexTagHpLock},
	{TableID: 10000008, Role: rtaRoleDPS, TierScore: 96, SpeedPriority: 2},
	{TableID: 10000101, Role: rtaRoleHealer, TierScore: 96, SpeedPriority: 2, Tags: rtaApexTagRevive | rtaApexTagCleanse},
	{TableID: 10000193, Role: rtaRoleDPS, TierScore: 96, SpeedPriority: 3},
	{TableID: 10000168, Role: rtaRoleOpener, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10000075, Role: rtaRoleDPS, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagSpeedSingle},
	{TableID: 10000063, Role: rtaRoleOpener, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagNonAtk},
	{TableID: 10000218, Role: rtaRoleHealer, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagCleanse | rtaApexTagNonAtk},
	{TableID: 10000108, Role: rtaRoleHealer, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagRevive | rtaApexTagCleanse},
	{TableID: 10000100, Role: rtaRoleHealer, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagCleanse},
	{TableID: 10000219, Role: rtaRoleBruiser, TierScore: 95, SpeedPriority: 2, Tags: rtaApexTagTankWall | rtaApexTagShield},
	{TableID: 10000003, Role: rtaRoleDPS, TierScore: 95, SpeedPriority: 4, Tags: rtaApexTagSpeedSingle},
	{TableID: 10000129, Role: rtaRoleHealer, TierScore: 94, SpeedPriority: 2, Tags: rtaApexTagShield | rtaApexTagCleanse},
	{TableID: 10000192, Role: rtaRoleBruiser, TierScore: 94, SpeedPriority: 2, Tags: rtaApexTagCleanse},
	{TableID: 10000221, Role: rtaRoleDPS, TierScore: 94, SpeedPriority: 3, Tags: rtaApexTagHpLock | rtaApexTagAoEPen},
	{TableID: 10000139, Role: rtaRoleOpener, TierScore: 94, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10040023, Role: rtaRoleOpener, TierScore: 94, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},
	{TableID: 10040001, Role: rtaRoleBruiser, TierScore: 94, SpeedPriority: 3, Tags: rtaApexTagCounterAssist},
	{TableID: 10000178, Role: rtaRoleBruiser, TierScore: 93, SpeedPriority: 2, Tags: rtaApexTagCounterAssist | rtaApexTagCleanse},
	{TableID: 10000033, Role: rtaRoleOpener, TierScore: 92, SpeedPriority: 2, Tags: rtaApexTagDebuffControl},

	// === 8 名专项反制卡（tierlist_extract.md §3.2）+ 莉拉 ===
	{TableID: 10040014, Role: rtaRoleDPS, TierScore: 92, SpeedPriority: 4, Tags: rtaApexTagAoEPen},
	{TableID: 10000156, Role: rtaRoleBruiser, TierScore: 92, SpeedPriority: 3, Tags: rtaApexTagTankWall},
	{TableID: 10000162, Role: rtaRoleBruiser, TierScore: 91, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagAntiRevive | rtaApexTagHpLock},
	{TableID: 10000158, Role: rtaRoleDPS, TierScore: 91, SpeedPriority: 3},
	{TableID: 10000109, Role: rtaRoleHealer, TierScore: 91, SpeedPriority: 4, SlowBuild: true, Tags: rtaApexTagCleanse | rtaApexTagShield},
	{TableID: 10000043, Role: rtaRoleDPS, TierScore: 91, SpeedPriority: 3, Tags: rtaApexTagSpeedSingle},
	{TableID: 10000183, Role: rtaRoleBruiser, TierScore: 90, SpeedPriority: 3, Tags: rtaApexTagShield},
	{TableID: 10000143, Role: rtaRoleDPS, TierScore: 90, SpeedPriority: 3},
	{TableID: 10040003, Role: rtaRoleDPS, TierScore: 90, SpeedPriority: 3},
}

var rtaBotApexMetaByID = func() map[int32]rtaBotApexMetaEntry {
	m := make(map[int32]rtaBotApexMetaEntry, len(rtaBotApexMetaTable))
	for _, e := range rtaBotApexMetaTable {
		m[e.TableID] = e
	}
	return m
}()

// rtaApexCounterCluster 编码 tierlist_extract.md §5.1 的全部 10 簇实时动态反制矩阵。
type rtaApexCounterCluster struct {
	Name      string
	Triggers  []int32 // 对手已亮出的触发战姬 ID
	Counters  []int32 // 按优先级排序的高优反制战姬 ID
	BaseBonus int32   // 单触发命中加分
	MaxBonus  int32   // 多触发叠加封顶
}

var rtaApexCounterClusters = []rtaApexCounterCluster{
	{
		Name:      "anti_speed_single",
		Triggers:  []int32{10000191, 10000090, 10000217, 10000075, 10000126},
		Counters:  []int32{10000068, 10040016},
		BaseBonus: 50,
		MaxBonus:  76,
	},
	{
		Name:      "anti_non_attack",
		Triggers:  []int32{10000120, 10000063, 10000081, 10000197},
		Counters:  []int32{10000201, 10000097, 10040012},
		BaseBonus: 50,
		MaxBonus:  76,
	},
	{
		Name:      "anti_counter_assist",
		Triggers:  []int32{10000215, 10000217, 10040022, 10000190, 10040001, 10000070},
		Counters:  []int32{10000198, 10000222, 10000109},
		BaseBonus: 48,
		MaxBonus:  74,
	},
	{
		Name:      "anti_revive",
		Triggers:  []int32{10000215, 10000004, 10000220, 10000101, 10000108},
		Counters:  []int32{10040022, 10000002, 10000162, 10000130},
		BaseBonus: 50,
		MaxBonus:  78,
	},
	{
		Name:      "anti_hp_lock",
		Triggers:  []int32{10000215, 10000046, 10000060},
		Counters:  []int32{10000158, 10000062, 10000053},
		BaseBonus: 46,
		MaxBonus:  70,
	},
	{
		Name:      "anti_tank_wall",
		Triggers:  []int32{10000198, 10000068, 10000130},
		Counters:  []int32{10000062, 10000190, 10000143, 10040003},
		BaseBonus: 48,
		MaxBonus:  72,
	},
	{
		Name:      "anti_aoe_pen",
		Triggers:  []int32{10040011, 10000201, 10040014},
		Counters:  []int32{10000170, 10000156, 10000108},
		BaseBonus: 48,
		MaxBonus:  72,
	},
	{
		Name:      "anti_evasion",
		Triggers:  []int32{10040022, 10000216, 10000190},
		Counters:  []int32{10000060, 10000198},
		BaseBonus: 54,
		MaxBonus:  80,
	},
	{
		Name:      "anti_shield",
		Triggers:  []int32{10000183, 10000129, 10000068, 10000219},
		Counters:  []int32{10000008, 10000139},
		BaseBonus: 52,
		MaxBonus:  78,
	},
	{
		Name:      "anti_debuff_control",
		Triggers:  []int32{10000112, 10000042, 10000168, 10000138, 10000062, 10000115},
		Counters:  []int32{10000185, 10000081, 10000100, 10000129},
		BaseBonus: 46,
		MaxBonus:  70,
	},
}

// rtaBotTierWeightsPct 返回各分段对应的 (Apex百分比, Mythic百分比)：
//   - <1400:      GM 60% / Apex 30% / Mythic 10%（高压合计 40%）
//   - 1400..1799: GM 40% / Apex 35% / Mythic 25%（高压合计 60%）
//   - 1800..2199: GM 20% / Apex 40% / Mythic 40%（高压合计 80%）
//   - >=2200:     GM 10% / Apex 30% / Mythic 60%（高压合计 90%）
func rtaBotTierWeightsPct(humanScore int32) (apexPct, mythicPct int) {
	switch {
	case humanScore >= 2200:
		return 30, 60
	case humanScore >= 1800:
		return 40, 40
	case humanScore >= 1400:
		return 35, 25
	default:
		return 30, 10
	}
}

// rtaBotApexChancePct 返回分段加权的高阶（Apex + Mythic）遭遇百分比。
func rtaBotApexChancePct(humanScore int32) int {
	apexPct, mythicPct := rtaBotTierWeightsPct(humanScore)
	return apexPct + mythicPct
}

// rtaBotRollTierDeterministic 基于 SplitMix64 确定性决定单场难度档位。
// tierOverride: 0=按分段加权自动, 1=强制 Grandmaster(Lv0), 2=强制 Apex(Lv5), 3=强制 Mythic(Lv10), 4=强制 Rookie, 5=强制 Veteran。
func rtaBotRollTierDeterministic(matchSeed int64, humanScore int32, tierOverride int) rtaBotTier {
	switch tierOverride {
	case 1:
		return rtaBotTierGrandmaster
	case 2:
		return rtaBotTierApex
	case 3:
		return rtaBotTierMythic
	case 4:
		return rtaBotTierRookie
	case 5:
		return rtaBotTierVeteran
	}
	x := uint64(matchSeed) + 0x9e3779b97f4a7c15
	x ^= rtaBotJitterPhaseTier
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x = x ^ (x >> 31)
	roll := int(x % 100)
	apexPct, mythicPct := rtaBotTierWeightsPct(humanScore)
	if roll < mythicPct {
		return rtaBotTierMythic
	}
	if roll < mythicPct+apexPct {
		return rtaBotTierApex
	}
	return rtaBotTierGrandmaster
}

// rtaBotRollTierAdaptive 融合分段分数、人类前六战姬练度/速度/深研、定级进度与连败保护，
// 在 5 档（Rookie/Veteran/Grandmaster/Apex/Mythic）中确定性抽取渐进难度档位。
func rtaBotRollTierAdaptive(matchSeed int64, humanScore int32, tierOverride uint8, power rtaHumanPowerSummary) rtaBotTier {
	switch tierOverride {
	case 1:
		return rtaBotTierGrandmaster
	case 2:
		return rtaBotTierApex
	case 3:
		return rtaBotTierMythic
	case 4:
		return rtaBotTierRookie
	case 5:
		return rtaBotTierVeteran
	}

	var bracket int
	switch {
	case humanScore >= 2100:
		bracket = 4
	case humanScore >= 1700:
		bracket = 3
	case humanScore >= 1400:
		bracket = 2
	case humanScore >= 1200:
		bracket = 1
	default:
		bracket = 0
	}

	// 定级初期（前 3 场）与休闲/中期机库平滑保护，防止过早撞上终局深研对手。
	if power.PlacementAll > 0 && power.PlacementNum < 3 {
		bracket = 0
	}
	if power.HasData {
		if power.Top6AvgCombat < 4800 && power.Top6MaxSpeed < 210000 {
			if bracket > 0 {
				bracket = 0
			}
		} else if power.Top6AvgCombat < 6200 && power.Top6MaxSpeed < 245000 {
			if bracket > 1 {
				bracket = 1
			}
		}
	}

	// 5 档权重表：[Rookie, Veteran, GM, Apex, Mythic]，每行严格求和 = 100。
	weights := [5][5]int{
		0: {65, 30, 5, 0, 0},
		1: {20, 50, 25, 5, 0},
		2: {0, 5, 55, 35, 5},
		3: {0, 0, 20, 50, 30},
		4: {0, 0, 5, 35, 60},
	}[bracket]

	x := uint64(matchSeed) + 0x9e3779b97f4a7c15
	x ^= rtaBotJitterPhaseTier
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x = x ^ (x >> 31)
	roll := int(x % 100)

	var tier rtaBotTier
	acc := weights[0]
	switch {
	case roll < acc:
		tier = rtaBotTierRookie
	case roll < acc+weights[1]:
		tier = rtaBotTierVeteran
	case roll < acc+weights[1]+weights[2]:
		tier = rtaBotTierGrandmaster
	case roll < acc+weights[1]+weights[2]+weights[3]:
		tier = rtaBotTierApex
	default:
		tier = rtaBotTierMythic
	}

	// 战力天花板硬守卫：深研未成型不刷 Mythic，低练度不刷 Apex。
	if tier == rtaBotTierMythic && power.HasData && power.Top6AvgResearchLv < 3 && humanScore < 2000 {
		tier = rtaBotTierApex
	}
	if tier == rtaBotTierApex && power.HasData && power.Top6AvgCombat < 5000 && power.Top6MaxSpeed < 220000 && humanScore < 1600 {
		tier = rtaBotTierGrandmaster
	}

	// 连败保护（>= 2 连败自动降 1 档，最低降至 Rookie）。
	if power.RecentLossStreak >= 2 {
		tier = tier.stepDown()
	}
	return tier
}

// rtaBotAdaptiveMaxSpeed 基于人类前六最高速与档位计算平滑速度上限，防止非高分段被 +70 速单方面碾压。
func rtaBotAdaptiveMaxSpeed(tier rtaBotTier, humanScore int32, power rtaHumanPowerSummary) int32 {
	if !power.HasData || power.Top6MaxSpeed <= 0 {
		return 0
	}
	if tier.isApexOrHigher() && humanScore >= 1800 {
		return 0
	}
	var margin, floorSpd, ceilSpd int32
	switch tier {
	case rtaBotTierRookie:
		margin, floorSpd, ceilSpd = 10000, 165000, 205000
	case rtaBotTierVeteran:
		margin, floorSpd, ceilSpd = 15000, 195000, 242000
	case rtaBotTierGrandmaster:
		margin, floorSpd, ceilSpd = 20000, 225000, 275000
	case rtaBotTierApex:
		margin, floorSpd, ceilSpd = 25000, 250000, 290000
	case rtaBotTierMythic:
		margin, floorSpd, ceilSpd = 30000, 260000, 305000
	default:
		return 0
	}
	capSpd := power.Top6MaxSpeed + margin
	if capSpd < floorSpd {
		capSpd = floorSpd
	}
	if capSpd > ceilSpd {
		capSpd = ceilSpd
	}
	return capSpd
}

// rtaBotRollAdaptiveWildcard 确定性抽取高段位（Apex/Mythic）~25% 的百搭变阵开关。
func rtaBotRollAdaptiveWildcard(matchSeed int64) bool {
	if matchSeed == 0 {
		return false
	}
	x := uint64(matchSeed) + 0x9e3779b97f4a7c15
	x ^= rtaBotJitterPhaseWildcard
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	x = x ^ (x >> 31)
	return x%100 < 25
}

// rtaBotPreBanSelfCorePenalty 保护 Bot 自身蓝图前两名核心，防止先手/后手误自 Ban 核心骨架。
func rtaBotPreBanSelfCorePenalty(cfg *config.ConfigManager, bp *rtaBotBlueprint, candID int32, botFirst bool) int32 {
	if bp == nil || candID <= 0 {
		return 0
	}
	if len(bp.Core) >= 1 && rtaBotPairConflict(cfg, candID, bp.Core[0].TableID) {
		if botFirst {
			return -180
		}
		return -110
	}
	if len(bp.Core) >= 2 && rtaBotPairConflict(cfg, candID, bp.Core[1].TableID) {
		if botFirst {
			return -90
		}
		return -55
	}
	return 0
}

func rtaBotApexRoleOf(cfg *config.ConfigManager, tableID int32) rtaBotRole {
	if entry, ok := rtaBotApexMetaByID[tableID]; ok {
		return entry.Role
	}
	return rtaBotRoleOf(cfg, tableID)
}

func rtaBotApexSlowBuildOf(bp *rtaBotBlueprint, tableID int32) bool {
	if bp != nil {
		for _, sl := range bp.Core {
			if sl.TableID == tableID {
				return sl.SlowBuild
			}
		}
		for _, sl := range bp.Flex {
			if sl.TableID == tableID {
				return sl.SlowBuild
			}
		}
	}
	if entry, ok := rtaBotApexMetaByID[tableID]; ok && entry.SlowBuild {
		return true
	}
	return game.ApexRTABotSlowBuildFor(tableID)
}

func rtaBotApexThreatScore(cfg *config.ConfigManager, tableID int32) int32 {
	base := rtaBotMetaThreatScore(cfg, tableID)
	entry, ok := rtaBotApexMetaByID[tableID]
	if !ok {
		return base
	}
	sc := entry.TierScore / 2
	if entry.Tags&rtaApexTagRTAS != 0 {
		sc += 26
	} else if entry.TierScore >= 100 {
		sc += 14
	}
	if ag, okAG := rtaBotGetAG(cfg, tableID); okAG && ag != nil {
		if ag.SpAG == 1 {
			sc += 24
		}
		if ag.Speed >= 115000 {
			sc += 18
		} else if ag.Speed >= 110000 {
			sc += 10
		}
		sc += ag.Rare * 3
	}
	if sc > base {
		return sc
	}
	return base
}

func rtaBotApexCounterStrategyThreat(tableID int32, strategy string) int32 {
	entry, ok := rtaBotApexMetaByID[tableID]
	if !ok {
		return 0
	}
	switch strategy {
	case rtaBotStrategyApexSpdCleave:
		if entry.Tags&(rtaApexTagTankWall|rtaApexTagCounterAssist|rtaApexTagRevive) != 0 {
			return 20
		}
	case rtaBotStrategyApexJessieWall:
		if entry.Tags&(rtaApexTagDebuffControl|rtaApexTagAoEPen) != 0 || tableID == 10000008 || tableID == 10000062 {
			return 20
		}
	case rtaBotStrategyApexImmortalRevive:
		if entry.Tags&rtaApexTagAntiRevive != 0 || tableID == 10000158 {
			return 26
		}
	case rtaBotStrategyApexStripLockdown:
		if entry.Tags&rtaApexTagCleanse != 0 || tableID == 10000191 || tableID == 10000185 {
			return 22
		}
	case rtaBotStrategyApexAssistSnipe:
		if tableID == 10000198 || tableID == 10000109 || tableID == 10000201 || tableID == 10000068 {
			return 22
		}
	case rtaBotStrategyApexReactiveCounter:
		if tableID == 10000060 || tableID == 10000198 || tableID == 10000068 {
			return 22
		}
	}
	return 0
}

// rtaBotApexDecidePreBan 巅峰档阶段 1（BAN_1）：结合蓝图天敌 PreferredPreBans、人类机库高练核心与 RTA S 威胁（紧凑 ±8 抖动）。
func rtaBotApexDecidePreBan(profile *rtaBotProfile, ctx rtaBotBPContext) []int32 {
	cfg := rtaBotCfg(ctx.Cfg)
	want := ctx.PreBanNum
	if want <= 0 {
		want = 1
	}
	strategy := rtaBotStrategyOf(profile)
	bp, hasBP := lookupRTABotBlueprint(strategy)
	prefRank := make(map[int32]int, 4)
	if hasBP {
		for idx, id := range bp.PreferredPreBans {
			prefRank[id] = idx + 1
		}
	}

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

	candSeen := make(map[int32]bool, len(rosterByTable)+len(observedRank)+len(rtaBotApexMetaTable)+len(rtaBotCuratedPool))
	cands := make([]int32, 0, len(rosterByTable)+len(observedRank)+len(rtaBotApexMetaTable)+len(rtaBotCuratedPool))
	addCand := func(id int32) {
		if id > 0 && !candSeen[id] {
			candSeen[id] = true
			cands = append(cands, id)
		}
	}
	for id := range observedRank {
		addCand(id)
	}
	for id := range rosterByTable {
		addCand(id)
	}
	if hasBP {
		for _, id := range bp.PreferredPreBans {
			addCand(id)
		}
	}
	for _, entry := range rtaBotApexMetaTable {
		addCand(entry.TableID)
	}
	for _, entry := range rtaBotCuratedPool {
		addCand(entry.TableID)
	}

	matchSeed := rtaBotMatchSeedOf(profile)
	type scoredBan struct {
		tableID int32
		score   int32
	}
	scored := make([]scoredBan, 0, len(cands))
	var bpPtr *rtaBotBlueprint
	if hasBP {
		bpCopy := bp
		bpPtr = &bpCopy
	}
	for _, id := range cands {
		if !rtaBotIsLegalTableID(cfg, id) {
			continue
		}
		if rtaBotSliceHasConflict(cfg, ctx.SystemBans, id) || rtaBotSliceHasConflict(cfg, ctx.BotPreBans, id) {
			continue
		}
		sc := rtaBotApexThreatScore(cfg, id)
		if rank := observedRank[id]; rank > 0 {
			bonus := int32(56 - (rank-1)*4)
			if bonus < 28 {
				bonus = 28
			}
			sc += bonus
		}
		if rp, owned := rosterByTable[id]; owned {
			sc += 42 + rtaBotBuildPowerScore(rp)
		}
		if rank := prefRank[id]; rank > 0 {
			switch rank {
			case 1:
				sc += 54
			case 2:
				sc += 40
			default:
				sc += 28
			}
		}
		sc += rtaBotApexCounterStrategyThreat(id, strategy)
		sc += rtaBotPreBanSelfCorePenalty(cfg, bpPtr, id, ctx.BotIsFirstPick)
		if recentSet[id] {
			sc -= 45
		}
		sc += rtaBotSeedJitter(matchSeed, rtaBotJitterPhasePreBan, id, 8)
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

// rtaBotApexBlueprintViable 检查目标 Apex 蓝图核心前 2 名是否至少还有 1 名未冲突可用，避免切入被对手抢空/封死的阵型。
func rtaBotApexBlueprintViable(cfg *config.ConfigManager, strategy string, ctx rtaBotBPContext) bool {
	bp, ok := lookupRTABotBlueprint(strategy)
	if !ok || len(bp.Core) == 0 {
		return false
	}
	limit := 2
	if len(bp.Core) < limit {
		limit = len(bp.Core)
	}
	for i := 0; i < limit; i++ {
		if !rtaBotPickConflict(cfg, bp.Core[i].TableID, ctx) {
			return true
		}
	}
	return false
}

// rtaBotApexChooseCounterStrategy 巅峰档后手 0 选动态切轴：在 6 套 Apex 蓝图间精准反制人类先手亮牌。
func rtaBotApexChooseCounterStrategy(cfg *config.ConfigManager, baseStrategy string, ctx rtaBotBPContext) string {
	if len(ctx.HumanPicks) == 0 || !isRTABotApexStrategy(baseStrategy) {
		return baseStrategy
	}
	var speedSingle, nonAtk, revive, tankWall, counterAssist, evasion, debuffCtrl int
	var openers, burst, bruisers, healers int
	for _, hp := range ctx.HumanPicks {
		if entry, ok := rtaBotApexMetaByID[hp.TableID]; ok {
			if entry.Tags&rtaApexTagSpeedSingle != 0 {
				speedSingle++
			}
			if entry.Tags&rtaApexTagNonAtk != 0 {
				nonAtk++
			}
			if entry.Tags&rtaApexTagRevive != 0 {
				revive++
			}
			if entry.Tags&rtaApexTagTankWall != 0 {
				tankWall++
			}
			if entry.Tags&rtaApexTagCounterAssist != 0 {
				counterAssist++
			}
			if entry.Tags&rtaApexTagEvasion != 0 {
				evasion++
			}
			if entry.Tags&rtaApexTagDebuffControl != 0 {
				debuffCtrl++
			}
		}
		switch rtaBotApexRoleOf(cfg, hp.TableID) {
		case rtaRoleOpener:
			openers++
		case rtaRoleDPS:
			burst++
		case rtaRoleBruiser:
			bruisers++
		case rtaRoleHealer:
			healers++
		}
	}

	pickAvailable := func(preferred ...string) string {
		for _, st := range preferred {
			if st == baseStrategy && rtaBotApexBlueprintViable(cfg, st, ctx) {
				return st
			}
		}
		for _, st := range preferred {
			if rtaBotApexBlueprintViable(cfg, st, ctx) {
				return st
			}
		}
		return baseStrategy
	}

	switch {
	case revive > 0 && healers > 0 && counterAssist == 0 && bruisers == 0 && speedSingle == 0:
		// 人类亮出纯慢速复活奶开局（如蕾薇希雅/阿尔玛且无反击防线） -> 切极速抢控核爆直接抢节奏秒杀，或反制闪避/援护点杀
		return pickAvailable(rtaBotStrategyApexSpdCleave, rtaBotStrategyApexReactiveCounter, rtaBotStrategyApexAssistSnipe)
	case revive > 0:
		// 人类亮出复活/不屈核心 -> 切反制闪避(短剑+拉莉丝) 或 双维多利亚援护点杀(猎犬蕾拉核心破坏)
		return pickAvailable(rtaBotStrategyApexReactiveCounter, rtaBotStrategyApexAssistSnipe)
	case nonAtk > 0 && speedSingle == 0 && tankWall == 0:
		// 人类亮出非攻拉条/增益拐 -> 切后手反制阵(超武装零四+尤伊直接锁死非攻)
		return pickAvailable(rtaBotStrategyApexReactiveCounter, rtaBotStrategyApexStripLockdown)
	case speedSingle > 0 || openers >= 2 || (openers >= 1 && burst >= 1):
		// 人类抢速核爆/一速点杀 -> 切专武杰西反击铁桶阵 或 后手反制游击阵
		return pickAvailable(rtaBotStrategyApexJessieWall, rtaBotStrategyApexReactiveCounter)
	case tankWall > 0 || bruisers >= 2 || (bruisers >= 1 && healers >= 1):
		// 人类铁桶肉队 -> 切一速群驱缘神封锁(伊莎贝尔大破甲禁强) 或 双维多利亚援护点杀(破甲双援护+高甲特攻)
		return pickAvailable(rtaBotStrategyApexStripLockdown, rtaBotStrategyApexAssistSnipe)
	case evasion > 0:
		// 人类闪避反击阵 -> 切专武杰西铁桶(希尔维娅反制偏斜反击) 或 后手反制(出云)
		return pickAvailable(rtaBotStrategyApexJessieWall, rtaBotStrategyApexReactiveCounter)
	case counterAssist > 0:
		// 人类反击/援护体系 -> 切杰西铁桶(希尔维娅) 或 群驱封锁(狸鞠时序封锁)
		return pickAvailable(rtaBotStrategyApexJessieWall, rtaBotStrategyApexStripLockdown)
	case debuffCtrl > 0:
		// 人类强控/Debuff 启动 -> 切秽土转生高抗续航(神乐+苏利尔) 或 后手反制(因子孔雀)
		return pickAvailable(rtaBotStrategyApexImmortalRevive, rtaBotStrategyApexReactiveCounter)
	case healers >= 2 || (healers >= 1 && openers == 0 && burst == 0 && bruisers == 0):
		// 人类慢速拖回合纯奶/净化开局 -> 切极速抢控核爆阵直接爆破，或群驱封锁链压制
		return pickAvailable(rtaBotStrategyApexSpdCleave, rtaBotStrategyApexStripLockdown)
	default:
		return baseStrategy
	}
}

// rtaBotApexCounterPickBonus 计算候选战姬针对人类已亮出阵容的 10 簇动态反制加分。
func rtaBotApexCounterPickBonus(tableID int32, humanPicks, botPicks []model.RTAPick, pickNum int) int32 {
	if len(humanPicks) == 0 || tableID <= 0 {
		return 0
	}
	var total int32
	for _, cl := range rtaApexCounterClusters {
		counterIdx := -1
		for idx, cid := range cl.Counters {
			if cid == tableID {
				counterIdx = idx
				break
			}
		}
		if counterIdx < 0 {
			continue
		}
		triggersHit := 0
		for _, hp := range humanPicks {
			for _, tid := range cl.Triggers {
				if hp.TableID == tid {
					triggersHit++
					break
				}
			}
		}
		if triggersHit == 0 {
			continue
		}
		bonus := cl.BaseBonus
		if triggersHit >= 2 {
			bonus += int32(triggersHit-1) * 24
			if bonus > cl.MaxBonus {
				bonus = cl.MaxBonus
			}
		}
		switch counterIdx {
		case 0:
			// 首选反制满权重
		case 1:
			bonus = bonus * 92 / 100
		default:
			bonus = bonus * 84 / 100
		}
		// 若我方已选入同一簇的反制位，适度衰减避免过度堆砌单一对策破坏 5 人抗 Ban 协同
		alreadyHasCounter := false
		for _, bp := range botPicks {
			for _, cid := range cl.Counters {
				if bp.TableID == cid {
					alreadyHasCounter = true
					break
				}
			}
			if alreadyHasCounter {
				break
			}
		}
		if alreadyHasCounter {
			bonus = bonus * 45 / 100
		}
		if pickNum >= 2 {
			bonus = bonus * 115 / 100
		}
		total += bonus
	}
	if total > 110 {
		total = 110
	}
	return total
}

// rtaBotApexDecidePick 巅峰档阶段 2（PICK_1..10）：融合 6 套 Apex 蓝图、后手切轴、10 簇实时反制矩阵、5 选抗 Ban 结构与 ±16 抖动。
func rtaBotApexDecidePick(profile *rtaBotProfile, ctx rtaBotBPContext) (model.RTAPick, bool) {
	cfg := rtaBotCfg(ctx.Cfg)
	strategy := rtaBotStrategyOf(profile)
	if !isRTABotApexStrategy(strategy) {
		strategy = rtaBotStrategyApexSpdCleave
	}

	// 后手未落子时按人类先手亮牌动态切换最优克制 Apex 蓝图；2-3 楼若原核心被抢空/封死则平稳中途转轴
	_, expanded := rtaPoolIndex.designs[strategy]
	if profile != nil && profile.draftSwitched {
		expanded = true
	}
	if !expanded && len(ctx.BotPicks) == 0 && len(ctx.HumanPicks) > 0 && !ctx.BotIsFirstPick {
		countered := rtaBotApexChooseCounterStrategy(cfg, strategy, ctx)
		strategy = countered
		if profile != nil {
			profile.Strategy = strategy
		}
	} else if !expanded && len(ctx.BotPicks) >= 1 && len(ctx.BotPicks) <= 2 {
		pivoted := rtaBotApexMidDraftPivot(cfg, strategy, ctx)
		if pivoted != strategy {
			strategy = pivoted
			if profile != nil {
				profile.Strategy = strategy
			}
		}
	}

	bp, hasBP := lookupRTABotBlueprint(strategy)
	adaptiveWildcard := profile != nil && profile.AdaptiveWildcard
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

	var botOpeners, botDPS, botBruisers, botHealers int
	botElemCount := map[int32]int{}
	for _, pk := range ctx.BotPicks {
		switch rtaBotApexRoleOf(cfg, pk.TableID) {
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
	pickNum := len(ctx.BotPicks) // 0..4

	fit := rtaDraftFitFor(strategy, ctx)
	scoreCandidate := func(tableID int32) (score int32, arch game.RTABotBuildArchetype, spdPrio int, slowBuild bool, maxSpd int32) {
		ag, _ := rtaBotGetAG(cfg, tableID)
		role := rtaBotApexRoleOf(cfg, tableID)

		var tier int32 = 64
		var apexTags rtaApexMetaTag
		if entry, ok := rtaBotApexMetaByID[tableID]; ok {
			tier = entry.TierScore
			apexTags = entry.Tags
			spdPrio = entry.SpeedPriority
			slowBuild = entry.SlowBuild
		} else if std, okStd := rtaBotMetaByID[tableID]; okStd {
			tier = 74 + (std.TierScore-85)/2
			if tier < 72 {
				tier = 72
			}
			spdPrio = std.SpeedPriority
		} else {
			if ag != nil {
				tier = 56 + ag.Rare*4
				if ag.SpAG == 1 {
					tier += 12
				}
				if ag.Speed >= 115000 {
					tier += 6
				}
			}
			spdPrio = rtaBotDefaultSpeedPriorityForRole(role)
		}
		if adaptiveWildcard && tableID == rtaBotUrsulaTableID && tier < 95 {
			tier = 95
		}
		arch = game.ApexRTABotArchetypeFor(cfg, tableID)
		if !slowBuild {
			slowBuild = game.ApexRTABotSlowBuildFor(tableID)
		}

		sc := tier

		// 1. Apex 蓝图核心与替补协同加权（保留 1-2 名核心骨架，3-5 楼留足空间给 10 簇实时克制；
		//    AdaptiveWildcard 模式降低核心锁定权重并抬高高分段对策/特色面孔，提升高段位阵容新鲜度）
		isMandatoryCore0 := false
		if hasBP {
			if sl, isCore := coreSlotByID[tableID]; isCore {
				if coreIdxByID[tableID] == 0 && !adaptiveWildcard {
					isMandatoryCore0 = true
				}
				if adaptiveWildcard {
					if coreIdxByID[tableID] < 2 {
						sc += 22
					} else {
						sc += 16
					}
				} else if coreIdxByID[tableID] < 2 {
					sc += 68
				} else {
					sc += 42
				}
				if sl.Archetype != "" {
					arch = sl.Archetype
				}
				if sl.SpeedPriority > 0 {
					spdPrio = sl.SpeedPriority
				}
				if sl.SlowBuild {
					slowBuild = true
				}
				maxSpd = sl.MaxSpeed
			} else if sl, isFlex := flexSlotByID[tableID]; isFlex {
				if adaptiveWildcard {
					sc += 18
				} else {
					sc += 30
				}
				if sl.Archetype != "" {
					arch = sl.Archetype
				}
				if sl.SpeedPriority > 0 {
					spdPrio = sl.SpeedPriority
				}
				if sl.SlowBuild {
					slowBuild = true
				}
				maxSpd = sl.MaxSpeed
			}
		}
		if adaptiveWildcard {
			if boost, ok := rtaBotApexWildcardBoostIDs[tableID]; ok {
				sc += boost
			}
		}

		// 跨局防重复：对最近出现过的非强制核心战姬施加 -28 惩罚，促进连续对局轮换新阵容。
		if len(recentHeroSet) > 0 && recentHeroSet[tableID] && !isMandatoryCore0 {
			sc -= 28
		}

		// 2. 10 簇实时动态反制矩阵加权（tierlist_extract.md §5.1）
		sc += rtaBotApexCounterPickBonus(tableID, ctx.HumanPicks, ctx.BotPicks, pickNum)

		// 3. 5 选抗 Ban 完整职能结构（按 Apex 蓝图体系差异化适配）
		switch role {
		case rtaRoleOpener:
			switch strategy {
			case rtaBotStrategyApexSpdCleave, rtaBotStrategyApexStripLockdown, rtaBotStrategyApexAssistSnipe:
				if botOpeners == 0 {
					sc += 42
				} else if botOpeners == 1 {
					sc += 22
				} else if botOpeners >= 3 && strategy != rtaBotStrategyApexStripLockdown {
					sc -= 26
				}
			case rtaBotStrategyApexJessieWall, rtaBotStrategyApexImmortalRevive:
				if botOpeners >= 2 {
					sc -= 24
				}
			default:
				if botOpeners == 0 && pickNum <= 1 {
					sc += 20
				} else if botOpeners >= 2 {
					sc -= 20
				}
			}
		case rtaRoleDPS:
			threatUnits := botDPS + botBruisers
			if botDPS == 0 {
				if strategy == rtaBotStrategyApexJessieWall {
					sc += 18
				} else {
					sc += 38
					if pickNum >= 2 {
						sc += 14
					}
				}
			} else if botDPS == 1 && threatUnits < 3 {
				sc += 24
			} else if botDPS >= 3 && strategy != rtaBotStrategyApexSpdCleave && strategy != rtaBotStrategyApexReactiveCounter {
				sc -= 24
			}
		case rtaRoleBruiser:
			if strategy == rtaBotStrategyApexJessieWall || strategy == rtaBotStrategyApexImmortalRevive {
				if botBruisers < 2 {
					sc += 32
				} else if botBruisers == 2 {
					sc += 12
				} else {
					sc -= 22
				}
			} else if botBruisers == 0 && pickNum >= 2 {
				sc += 16
			} else if botBruisers >= 3 {
				sc -= 24
			}
		case rtaRoleHealer:
			if botHealers == 0 {
				if strategy == rtaBotStrategyApexJessieWall || strategy == rtaBotStrategyApexImmortalRevive || strategy == rtaBotStrategyApexAssistSnipe {
					sc += 32
				} else if pickNum >= 2 && botBruisers == 0 {
					sc += 16
				}
			} else if botHealers == 1 {
				if strategy == rtaBotStrategyApexImmortalRevive {
					sc += 18 // 秽土转生允许双奶（神乐+蕾薇希雅）抗 Ban
				} else {
					sc -= 28
				}
			} else {
				sc -= 48
			}
		}

		// 4. 属性分散（适度避免 4 同色被元素压制）
		if ag != nil && ag.Element > 0 {
			switch botElemCount[ag.Element] {
			case 2:
				sc -= 5
			case 3, 4:
				sc -= 14
			}
		}

		// 5. 先手 1-2 楼高摇摆泛用卡隐蔽意图 + 4-5 楼抗 Ban 双核冗余博弈加权
		if ctx.BotIsFirstPick && pickNum == 0 && apexTags&rtaApexTagRTAS != 0 {
			sc += 12
		}
		sc += rtaBotFlexPickBonus(tableID, pickNum)
		sc += rtaBotPickAntiBanResilienceBonus(cfg, tableID, ctx.BotPicks, ctx.HumanPicks, pickNum, strategy)

		// 6. 巅峰受控变阵抖动（普通 ±16，AdaptiveWildcard 拓宽至 ±26 鼓励百搭变阵）
		jitterSpan := int32(16)
		if adaptiveWildcard {
			jitterSpan = 26
		}
		sc += fit.score(tableID) - profile.lineupPenalty(ctx.BotPicks, tableID)
		sc += rtaBotSeedJitter(matchSeed, rtaBotJitterPhasePick, tableID, jitterSpan)
		return sc, arch, spdPrio, slowBuild, maxSpd
	}

	candIDs := game.RTABotAllLegalTableIDs(cfg)
	if len(candIDs) == 0 {
		seen := make(map[int32]bool, len(rtaBotApexMetaTable))
		for _, e := range rtaBotApexMetaTable {
			if !seen[e.TableID] {
				seen[e.TableID] = true
				candIDs = append(candIDs, e.TableID)
			}
		}
	}

	var bestID int32
	var bestArch game.RTABotBuildArchetype
	var bestSpdPrio int
	var bestSlow bool
	var bestMaxSpd int32
	bestScore := int32(-1 << 30)
	found := false

	for _, id := range candIDs {
		if rtaBotPickConflict(cfg, id, ctx) {
			continue
		}
		sc, arch, spdPrio, slowBuild, maxSpd := scoreCandidate(id)
		if !found || sc > bestScore || (sc == bestScore && id < bestID) {
			found = true
			bestID = id
			bestArch = arch
			bestSpdPrio = spdPrio
			bestSlow = slowBuild
			bestMaxSpd = maxSpd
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
		if profile.SlowBuildByGUID == nil {
			profile.SlowBuildByGUID = make(map[int32]bool, 8)
		}
		profile.SlowBuildByGUID[guid] = bestSlow
		if bestMaxSpd > 0 {
			if profile.MaxSpeedByGUID == nil {
				profile.MaxSpeedByGUID = make(map[int32]int32, 8)
			}
			profile.MaxSpeedByGUID[guid] = bestMaxSpd
		}
	}
	pick := game.RTABotPickForUnit(game.RTABotUnitSpec{
		GUID:          guid,
		TableID:       bestID,
		Archetype:     bestArch,
		SpeedPriority: bestSpdPrio,
		Tier:          rtaBotBuildTierForProfile(profile),
		SlowBuild:     bestSlow,
		MaxSpeed:      bestMaxSpd,
	})
	return pick, true
}

// rtaBotApexNemesisBonus 反向查表 10 簇克制矩阵：若人类所选战姬是 Bot 已选阵容的直接天敌，给予极高 Ban2 权重。
func rtaBotApexNemesisBonus(humanTableID int32, botPicks []model.RTAPick, strategy string) int32 {
	if humanTableID <= 0 {
		return 0
	}
	var bonus int32
	for _, cl := range rtaApexCounterClusters {
		counterIdx := -1
		for idx, cid := range cl.Counters {
			if cid == humanTableID {
				counterIdx = idx
				break
			}
		}
		if counterIdx < 0 {
			continue
		}
		botHits := 0
		for _, bp := range botPicks {
			if bp.IsBan {
				continue
			}
			for _, tid := range cl.Triggers {
				if bp.TableID == tid {
					botHits++
					break
				}
			}
		}
		if botHits == 0 {
			continue
		}
		hitBonus := int32(60)
		if botHits >= 2 {
			hitBonus = 90
		}
		if counterIdx == 1 {
			hitBonus = hitBonus * 92 / 100
		} else if counterIdx >= 2 {
			hitBonus = hitBonus * 85 / 100
		}
		bonus += hitBonus
	}
	if bp, ok := lookupRTABotBlueprint(strategy); ok {
		for idx, id := range bp.PreferredPreBans {
			if id == humanTableID {
				switch idx {
				case 0:
					bonus += 34
				case 1:
					bonus += 24
				default:
					bonus += 16
				}
				break
			}
		}
	}
	if bonus > 130 {
		bonus = 130
	}
	return bonus
}

// rtaBotApexDecideBan2 巅峰档阶段 3（BAN_2）：精准封杀人类 RTA S 支点与我方阵型的直接天敌（紧凑 ±6 抖动）。
func rtaBotApexDecideBan2(profile *rtaBotProfile, ctx rtaBotBPContext) int32 {
	cfg := rtaBotCfg(ctx.Cfg)
	strategy := rtaBotStrategyOf(profile)

	var openerCnt, dpsCnt, healerCnt int
	for _, hp := range ctx.HumanPicks {
		if hp.IsBan || hp.ID <= 0 {
			continue
		}
		switch rtaBotApexRoleOf(cfg, hp.TableID) {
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
		role := rtaBotApexRoleOf(cfg, hp.TableID)
		sc := rtaBotBuildPowerScore(hp) + rtaBotApexThreatScore(cfg, hp.TableID)
		sc += rtaBotApexCounterStrategyThreat(hp.TableID, strategy)
		sc += rtaBotApexNemesisBonus(hp.TableID, ctx.BotPicks, strategy)
		sc += rtaBotBan2TacticalBonus(cfg, hp, ctx, strategy)
		sc += minimaxBonuses[hp.ID]

		if entry, ok := rtaBotApexMetaByID[hp.TableID]; ok && entry.Tags&rtaApexTagRTAS != 0 {
			sc += 34
		}

		switch role {
		case rtaRoleOpener:
			if openerCnt == 1 {
				sc += 42
			}
		case rtaRoleDPS:
			if dpsCnt == 1 {
				sc += 48
			}
		case rtaRoleHealer:
			if healerCnt == 1 {
				sc += 32
			}
		}
		sc += rtaBotSeedJitter(matchSeed, rtaBotJitterPhaseBan2, hp.TableID, 6)

		if bestGUID == 0 || sc > bestScore || (sc == bestScore && (hp.TableID < bestTableID || (hp.TableID == bestTableID && hp.ID < bestGUID))) {
			bestGUID = hp.ID
			bestTableID = hp.TableID
			bestScore = sc
		}
	}
	return bestGUID
}
