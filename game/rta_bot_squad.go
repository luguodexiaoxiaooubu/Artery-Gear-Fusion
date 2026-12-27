package game

// Wave 5B / Wave 6：单人 RTA 宗师级 AI 影子对手满配合法 SquadDataSource 合成器。
//
// 设计原则（严格零伪造、零真库存读写）：
//   - 全内存只读实现 SquadDataSource（不实现 AllPlayerUIDs / CombatSnapshot，
//     满足 rta_squad_t73.go 的 !isPersistentStoreLike 守卫）；
//   - 全 172 名可出战战姬（3★ 23 / 4★ 48 / 5★非SP 85 / SP 16）均查真实配表升至 6★ Lv60 顶配：
//     满觉醒（含技能替换）、满军衔（含 SP Rank 技能蜕变）、满技能等级、（若有）Lv30 满突破专武、
//     15 套合法 6★ 品质5 装备（14 套 49053xxx + 暴击 1203 44000001..06）、合法成长主词条、
//     真 6★ 真实行 50000408..50000418 合法闭区间副词条与按流派匹配的品质5 满级超级猫球；
//   - 支持队内合法精确配速（在 50000418 2..5 档合法闭区间内闭式反解副词条与 4 号位主词条，
//     保证同队出手梯度 1速 > 2速 > 3速 > 4速 且每条词条严格落于配表合法区间）；
//   - RTABotPickForUnit 与 NewRTABotSquadSource 共用 resolveBotUnitMeta，
//     保证选人卡片（PICKAGINFO）与进图战斗快照（BattleSquad / SquadInput）逐字段同源。

import (
	"sort"

	"server/config"
	"server/model"
)

// RTABotBuildArchetype 表示 AI 战姬的满配合法装备/猫球构筑流派。
type RTABotBuildArchetype string

const (
	// 既有 4 大核心流派（保持 100% 兼容）
	RTABotArchetypeSpeedOpener    RTABotBuildArchetype = "speed_opener"    // 速度1210(4)+免疫1208(2)
	RTABotArchetypeSpeedBurstDPS  RTABotBuildArchetype = "speed_burst"     // 速度1210/暴伤1211(4)+穿透1218/暴击1203(2)
	RTABotArchetypeCounterBruiser RTABotBuildArchetype = "counter_bruiser" // 反击1207(4)+免疫1208(2)
	RTABotArchetypeSpeedHealer    RTABotBuildArchetype = "speed_healer"    // 速度1210(4)+抵抗1205(2)

	// Wave 6 扩充流派（全部合法 6★ 品质5 套装，零 6★ 套装 1206/1214/1215/1219 绝不使用）
	RTABotArchetypeCritCycleSupport RTABotBuildArchetype = "crit_cycle"     // 速度1210(4)+暴击1203(2) 满暴减CD循环（卡罗琳等）
	RTABotArchetypeAtkHealer        RTABotBuildArchetype = "atk_healer"     // 速度1210(4)+免疫1208(2) 攻击缩放奶（奈莎等）
	RTABotArchetypeHPBruiser        RTABotBuildArchetype = "hp_bruiser"     // 反击1207(4)+生命1201/免疫1208(2) 生命缩放战士
	RTABotArchetypeDefTank          RTABotBuildArchetype = "def_tank"       // 反应引擎1216/反击1207(4)+防御1202(2) 防御缩放坦
	RTABotArchetypeNoCritAtkDoT     RTABotBuildArchetype = "nocrit_atk_dot" // 攻击1209(4)+命中1204(2) 禁暴纯攻/烧伤引爆
	RTABotArchetypeDebuffOpener     RTABotBuildArchetype = "debuff_opener"  // 速度1210(4)+侵染1217(2) 极速破免/控场/挂DoT
	RTABotArchetypeLifestealCarry   RTABotBuildArchetype = "lifesteal"      // 掠能1212(4)+穿透1218/暴击1203(2) 烧血/残血吸血核
	RTABotArchetypeDebuffCleave     RTABotBuildArchetype = "debuff_cleave"  // 剥蚀1213(4)+暴击1203/穿透1218(2) 弱化增伤波浪核
)

// RTABotBuildTier 控制 RTA AI 影子战姬的构筑档位。
// 零值 RTABotBuildTierStandard 100% 保持 Wave 6 原有构筑行为。
type RTABotBuildTier uint8

const (
	RTABotBuildTierStandard RTABotBuildTier = 0
	RTABotBuildTierApex     RTABotBuildTier = 1
	RTABotBuildTierMythic   RTABotBuildTier = 2
	RTABotBuildTierRookie   RTABotBuildTier = 3
	RTABotBuildTierVeteran  RTABotBuildTier = 4

	rtaBotApexResearchLevel      int32 = 5
	rtaBotMythicResearchLevel    int32 = 10
	rtaBotRookieDefaultMaxSpeed  int32 = 205000 // 新锐档默认一速上限（205.0 面板速）
	rtaBotVeteranDefaultMaxSpeed int32 = 242000 // 精锐档默认一速上限（242.0 面板速）
)

const (
	rtaBotSkillModeMax      uint8 = 0
	rtaBotSkillModeCap4     uint8 = 1 // Rookie: min(4, maxLv)
	rtaBotSkillModeMaxMinus uint8 = 2 // Veteran: max(1, maxLv-1)
)

type rtaBotTierBuildParams struct {
	targetLevel     int32
	targetStar      int32
	awakeCap        int32
	rankCap         int32 // 0 表示不限制（吃满配表最大军衔）
	skillMode       uint8
	weaponTargetLv  int32
	superCatStar    int32
	superCatEnhance int32
	equipEnhanced   int32
	subAttrTier     int32
	rollPcts        [4]int32
	defaultMaxSpeed int32
}

func rtaBotBuildParamsFor(tier RTABotBuildTier) rtaBotTierBuildParams {
	switch tier {
	case RTABotBuildTierRookie:
		return rtaBotTierBuildParams{
			targetLevel:     55, // resolveBotUnitMeta 会按 Systemconfig[99900047] 5★ 上限 50 合法截断
			targetStar:      5,
			awakeCap:        4,
			rankCap:         4,
			skillMode:       rtaBotSkillModeCap4,
			weaponTargetLv:  10,
			superCatStar:    4,
			superCatEnhance: 20,
			equipEnhanced:   12,
			subAttrTier:     3,
			rollPcts:        [4]int32{70, 65, 60, 55},
			defaultMaxSpeed: rtaBotRookieDefaultMaxSpeed,
		}
	case RTABotBuildTierVeteran:
		return rtaBotTierBuildParams{
			targetLevel:     60,
			targetStar:      6,
			awakeCap:        5,
			rankCap:         5,
			skillMode:       rtaBotSkillModeMaxMinus,
			weaponTargetLv:  20,
			superCatStar:    4,
			superCatEnhance: 25,
			equipEnhanced:   15,
			subAttrTier:     4,
			rollPcts:        [4]int32{80, 75, 70, 65},
			defaultMaxSpeed: rtaBotVeteranDefaultMaxSpeed,
		}
	default:
		return rtaBotTierBuildParams{
			targetLevel:     rtaBotMaxLevel,
			targetStar:      rtaBotMaxStar,
			awakeCap:        rtaBotMaxAwake,
			rankCap:         0,
			skillMode:       rtaBotSkillModeMax,
			weaponTargetLv:  30,
			superCatStar:    rtaBotSuperCatStar,
			superCatEnhance: rtaBotSuperCatEnhanced,
			equipEnhanced:   rtaBotEquipEnhanced,
			subAttrTier:     rtaBotSubAttrTier,
			rollPcts:        [4]int32{95, 90, 85, 80},
			defaultMaxSpeed: 0,
		}
	}
}

func effectiveBotUnitMaxSpeed(spec RTABotUnitSpec) int32 {
	capSpd := rtaBotBuildParamsFor(spec.Tier).defaultMaxSpeed
	if spec.MaxSpeed > 0 {
		if capSpd <= 0 || spec.MaxSpeed < capSpd {
			capSpd = spec.MaxSpeed
		}
	}
	return capSpd
}

func (t RTABotBuildTier) isApexLike() bool {
	return t == RTABotBuildTierApex || t == RTABotBuildTierMythic
}

// RTABotResearchLevelForTier 返回指定构筑档位对应的装备深研目标等级（Standard=0，Apex=5，Mythic=10）。
func RTABotResearchLevelForTier(tier RTABotBuildTier) int32 {
	switch tier {
	case RTABotBuildTierApex:
		return rtaBotApexResearchLevel
	case RTABotBuildTierMythic:
		return rtaBotMythicResearchLevel
	default:
		return 0
	}
}

// RTABotUnitSpec 描述 AI 影子对手的一名出战/已选战姬。
type RTABotUnitSpec struct {
	GUID          int32                // 正数唯一虚拟实例 ID（如 900001..900010）
	TableID       int32                // ArmorgirlData_Xls 合法战姬 ID
	Archetype     RTABotBuildArchetype // 合法 6★Lv15 套装与猫球模板（留空按战姬机制自动匹配）
	SpeedPriority int                  // 可选队内配速梯度：0=不强制；1=1速先手 > 2=2速驱散/破防 > 3=3速拐/副核 > 4=4速主C
	TargetSpeed   int32                // 可选万分位精确目标速度（0=按 SpeedPriority 相对队内一速阶梯求解）
	Tier          RTABotBuildTier      // 0=Standard(Lv0深研), 1=Apex(Lv5半深研), 2=Mythic(Lv10满深研), 3=Rookie(5★/Lv12/3档), 4=Veteran(6★/Lv15/4档)
	SpeedGap      int32                // 可选队内相邻速度梯度间隔（如 6000..8000）；0 使用默认 rtaBotSpeedGap(10000)
	MaxSpeed      int32                // 可选万分位速度上限；0=不封顶
	SlowBuild     bool                 // true=不强制速度鞋与配速梯队，保留非速度 4 号位主词条与战斗副词条
	BuildVariant  int32                // 战前 MatchSeed 锁定的合法出装变体号（0=主流构筑, 1+=合法副流派）
}

const (
	rtaBotDefaultName        = "奥特兰德演习官"
	rtaBotDefaultHeadFrame   = int32(2000)
	rtaBotDefaultAvatarIcon  = int32(4001)
	rtaBotMaxLevel           = int32(60)
	rtaBotMaxStar            = int32(6)
	rtaBotMaxAwake           = int32(6)
	rtaBotEquipStar          = int32(6)
	rtaBotEquipEnhanced      = int32(15)
	rtaBotSubAttrTier        = int32(5)
	rtaBotSuperCatStar       = int32(5)
	rtaBotSuperCatEnhanced   = int32(30)
	rtaBotVirtualGUIDBase    = int32(900001)
	rtaBotVirtualEquipIDBase = int32(910001)
	rtaBotVirtualCatIDBase   = int32(920001)
	rtaBotSpeedGap           = int32(10000) // 同队相邻出手梯度的安全速度间隔（10.0 面板速）
)

// rtaBotEquipSuitTableIDs 为全表 15 套合法 6★ 品质5（金色）EquiplistData_Xls 部位 1..6 ID。
// 纠偏真源（#113）：1202=防御、1209=攻击、1212=掠能吸血；1203=暴击走官方 6★Q5 通用件 44000001..06；
// 配表中无任何 6★ 装备的 4 套（1206/1214/1215/1219）绝不列入。
var rtaBotEquipSuitTableIDs = map[int32][6]int32{
	1201: {49053141, 49053142, 49053143, 49053144, 49053145, 49053146}, // 生命 2/4/6
	1202: {49053231, 49053232, 49053233, 49053234, 49053235, 49053236}, // 防御 2/4/6
	1203: {44000001, 44000002, 44000003, 44000004, 44000005, 44000006}, // 暴击 2/4/6
	1204: {49053251, 49053252, 49053253, 49053254, 49053255, 49053256}, // 命中 2/4/6
	1205: {49053271, 49053272, 49053273, 49053274, 49053275, 49053276}, // 抵抗 2/4/6
	1207: {49053261, 49053262, 49053263, 49053264, 49053265, 49053266}, // 反击 4
	1208: {49053151, 49053152, 49053153, 49053154, 49053155, 49053156}, // 免疫 2
	1209: {49053171, 49053172, 49053173, 49053174, 49053175, 49053176}, // 攻击 4
	1210: {49053181, 49053182, 49053183, 49053184, 49053185, 49053186}, // 速度 4
	1211: {49053161, 49053162, 49053163, 49053164, 49053165, 49053166}, // 暴伤 4
	1212: {49053191, 49053192, 49053193, 49053194, 49053195, 49053196}, // 掠能吸血 4
	1213: {49053211, 49053212, 49053213, 49053214, 49053215, 49053216}, // 剥蚀弱化增伤 4
	1216: {49053221, 49053222, 49053223, 49053224, 49053225, 49053226}, // 反应引擎 2/4/6
	1217: {49053241, 49053242, 49053243, 49053244, 49053245, 49053246}, // 侵染无视固定抵抗 2
	1218: {49053201, 49053202, 49053203, 49053204, 49053205, 49053206}, // 装甲穿透 2
}

// rtaBot6StarSubAttrPropIDs 对应 EquipextrapropData_Xls 中原版真 6★ 金色装备 11 类属性行（50000408..50000418，第 6 块）。
// 避开 50000001..50000077 序章/试用异常高值行与 7★/8★ 块，确保每条副词条严格落在真 6★ 2..5 档闭区间内。
var rtaBot6StarSubAttrPropIDs = map[int32]int32{
	agAttrAcc:     50000408, // acc:     5档 [209, 270]
	agAttrAtk:     50000409, // atk:     5档 [184, 232]
	agAttrAtkVary: 50000410, // atkVary: 5档 [209, 270]
	agAttrCmul:    50000411, // cMul:    5档 [194, 250]
	agAttrCrit:    50000412, // crit:    5档 [124, 160]
	agAttrDef:     50000413, // def:     5档 [136, 171]
	agAttrDefVary: 50000414, // defVary: 5档 [209, 270]
	agAttrHP:      50000415, // hp:      5档 [805, 1021]
	agAttrHPVary:  50000416, // hpVary:  5档 [209, 270]
	agAttrRes:     50000417, // res:     5档 [209, 270]
	agAttrSpd:     50000418, // spd:     2..5档 [1000..16000] 连续闭区间
}

// rtaBotNoCritHeroIDs 标记「被动禁止触发暴击且无暴转攻」的战姬（#114 §2.3）。
// 无论外部传入何种 Archetype，装备主/副词条与套装均严禁出现暴击/暴伤。
var rtaBotNoCritHeroIDs = map[int32]bool{
	10000143: true, // 卡尔米亚（禁暴击，烧伤引爆+100%穿甲）
	10000197: true, // 疾影闪禽米尔维斯（禁暴击，高速净化辅助）
	10000147: true, // 谢珀特（禁暴击）
}

// rtaBotHeroDefaultArchetype 按角色真实战斗机制精准覆写默认流派（修正 #114 §2.3 全部错配陷阱）。
var rtaBotHeroDefaultArchetype = map[int32]RTABotBuildArchetype{
	// 1. 暴击触发循环战术/辅助（必须 100% 暴击，绝不可走零暴击 SpeedOpener）
	10000023: RTABotArchetypeCritCycleSupport, // 掌控卡罗琳（3★，暴击减CD循环）
	10000058: RTABotArchetypeCritCycleSupport, // 千早（4★，暴击减CD + S3暴击追加）

	// 2. 高速暴击核爆输出（速度>=115，必须走暴击/爆伤输出，绝不可落入 SpeedOpener）
	10000059: RTABotArchetypeSpeedBurstDPS, // 千岁（4★，123全游第一速点杀）
	10000090: RTABotArchetypeSpeedBurstDPS, // 希里乌斯（121速）
	10000126: RTABotArchetypeSpeedBurstDPS, // 今井（122速）
	10040022: RTABotArchetypeSpeedBurstDPS, // 短剑（121速）
	10000161: RTABotArchetypeSpeedBurstDPS, // 斯默可（120速）
	10000075: RTABotArchetypeSpeedBurstDPS, // 北斗（121速）
	10000043: RTABotArchetypeSpeedBurstDPS, // 忍（115速）
	10000004: RTABotArchetypeSpeedBurstDPS, // 傀儡之王妮欧（115速 SP）
	10000067: RTABotArchetypeSpeedBurstDPS, // 康纳（115速）
	10000064: RTABotArchetypeSpeedBurstDPS, // 格蕾丝（3★，自带+50%暴击无限大炮）
	10000003: RTABotArchetypeSpeedBurstDPS, // 梅尔（群体追击+大招翻倍）
	10000038: RTABotArchetypeSpeedBurstDPS, // 赤鬼东云（被动暴击/爆伤转攻击，适合吃暴伤面板）
	10000220: RTABotArchetypeSpeedBurstDPS, // SP苏利尔（护主不屈收割）
	10040021: RTABotArchetypeSpeedBurstDPS, // 轰雷（4★，击退全攻）

	// 3. 攻击力/伤害缩放奶妈（Career=5，绝不可走 HPVary 零攻击 SpeedHealer）
	10000019: RTABotArchetypeAtkHealer, // 先驱者奈莎（4★）

	// 4. 生命缩放战士/盾卫（5号位突出 HPVary，绝不可走 atkVary）
	10000001: RTABotArchetypeHPBruiser, // 云雀妮欧（3★，HP缩放）
	10000172: RTABotArchetypeHPBruiser, // 梅莺（5★，HP缩放）
	10000046: RTABotArchetypeHPBruiser, // 三天刃修罗（5★，HP缩放）
	10000055: RTABotArchetypeHPBruiser, // 德拉（4★，HP反击群晕）
	10000016: RTABotArchetypeHPBruiser, // 防卫蜘蛛菲蒂（4★，HP驱散盾卫）

	// 5. 防御缩放坦/反击穿甲核（突出 DEFVary + 1202 防御套）
	10000198: RTABotArchetypeDefTank, // SP希尔维娅（DEF缩放50%穿甲）
	10000012: RTABotArchetypeDefTank, // 粉鸢希尔维娅（4★，DEF缩放）
	10000030: RTABotArchetypeDefTank, // 戴恩（4★，DEF缩放）
	10000065: RTABotArchetypeDefTank, // 奈莫菲拉（DEF缩放）
	10000157: RTABotArchetypeDefTank, // 薇拉（4★，DEF固伤嘲讽）
	10000068: RTABotArchetypeDefTank, // 王牌骑士杰西（全队保护+70%穿甲反击）
	10000144: RTABotArchetypeDefTank, // 乌苏拉（1号位替4号位分担35%伤害+反击）
	10000219: RTABotArchetypeDefTank, // SP普莉希亚（预套9000护盾）

	// 6. 禁暴击纯攻 / DoT 引爆核（避开暴击/暴伤）
	10000143: RTABotArchetypeNoCritAtkDoT, // 卡尔米亚
	10000147: RTABotArchetypeNoCritAtkDoT, // 谢珀特
	10000197: RTABotArchetypeSpeedHealer,  // SP米尔维斯（禁暴高速辅奶）

	// 7. 烧血/残血吸血战士与反击核心
	10000074: RTABotArchetypeLifestealCarry, // 鬼金棒胡桃（4★）
	10000057: RTABotArchetypeLifestealCarry, // 御巫折鹤千羽（4★）
	10000215: RTABotArchetypeCounterBruiser, // SP蕾拉（1血70%反击）
	10000217: RTABotArchetypeCounterBruiser, // SP维多利亚（援护反击拉条）

	// 8. 弱化波浪/DoT 引爆手与极速控场破免手
	10040051: RTABotArchetypeDebuffCleave, // 紫灵心（裂电198%引爆）
	10000102: RTABotArchetypeDebuffOpener, // 死亡苏利尔（120速AoE烧伤）
	10000096: RTABotArchetypeDebuffOpener, // 洛可（3★，2层腐蚀+延弱化+追加）
	10000056: RTABotArchetypeDebuffOpener, // 卡西（4★，117速驱散+4层电击）
	10000094: RTABotArchetypeDebuffOpener, // 安杰丽卡（4★，双推拉+驱散破甲）
	10000115: RTABotArchetypeDebuffOpener, // 阿黛拉（122速驱散延CD）
	10000222: RTABotArchetypeDebuffOpener, // SP狸鞠（时序封锁+束缚）
	10040012: RTABotArchetypeDebuffOpener, // 晓美焰（118速减速束缚延CD）
	10000062: RTABotArchetypeDebuffOpener, // 伊莎贝尔（全清增益+禁强化+破甲）
	10000112: RTABotArchetypeDebuffOpener, // 迷途红刃（122速击退+驱散）

	// 9. 一速拉条/开局保护辅控
	10000079: RTABotArchetypeSpeedOpener, // 缇米（3★，115速全拉30%+开局必闪）
	10000063: RTABotArchetypeSpeedOpener, // 爱丽丝（4★，指定友方追加回合）
	10000120: RTABotArchetypeSpeedOpener, // 克拉丽丝（118速单拉80%+攻大爆伤）
	10000192: RTABotArchetypeSpeedOpener, // SP格蕾丝（保护净化拉条）
	10000221: RTABotArchetypeSpeedOpener, // SP纱卡布拉（烧血换全队贯穿+拉条）

	// 10. 抗压净化/不屈治疗
	10000098: RTABotArchetypeSpeedHealer, // 莫丽丝（4★，全清+单拉50%-1CD）
	10000071: RTABotArchetypeSpeedHealer, // 夏洛蒂（4★，全体不屈+残血自拉）
	10000014: RTABotArchetypeSpeedHealer, // 温妮（3★，全体3T免疫）
	10000006: RTABotArchetypeSpeedHealer, // 玛格特（3★，2CD群净回血）
	10000185: RTABotArchetypeSpeedHealer, // SP小孔雀（全驱+全队CD-1）
}

// rtaBotSuperCatByArchetype 按构筑流派优先匹配的品质5 满级超级猫球（全部经 #113 核实引擎实装，使用时严格校验 limit 职业）。
var rtaBotSuperCatByArchetype = map[RTABotBuildArchetype][]int32{
	RTABotArchetypeSpeedOpener:      {51300051, 51300055, 51300038, 51300016, 51300056, 51300040, 51300014},
	RTABotArchetypeDebuffOpener:     {51300017, 51300051, 51300061, 51300029, 51300042, 51300044},
	RTABotArchetypeSpeedBurstDPS:    {51300031, 51300032, 51300052, 51300013, 51300027, 51300064, 51300016, 51300041},
	RTABotArchetypeDebuffCleave:     {51300011, 51300052, 51300029, 51300042, 51300044},
	RTABotArchetypeNoCritAtkDoT:     {51300062, 51300042, 51300011, 51300044, 51300052},
	RTABotArchetypeCritCycleSupport: {51300038, 51300055, 51300013, 51300051, 51300017},
	RTABotArchetypeCounterBruiser:   {51300058, 51300015, 51300041, 51300034, 51300016, 51300020},
	RTABotArchetypeHPBruiser:        {51300049, 51300015, 51300041, 51300034, 51300020, 51300046},
	RTABotArchetypeLifestealCarry:   {51300049, 51300031, 51300034, 51300041, 51300020},
	RTABotArchetypeDefTank:          {51300036, 51300050, 51300014, 51300015, 51300020, 51300046},
	RTABotArchetypeSpeedHealer:      {51300059, 51300063, 51300018, 51300030, 51300054, 51300040},
	RTABotArchetypeAtkHealer:        {51300040, 51300059, 51300018, 51300063, 51300044},
}

// rtaBotSuperCatByCareer 按职业 1..5 兜底的品质5 实装超级猫球。
var rtaBotSuperCatByCareer = map[int32][]int32{
	1: {51300013, 51300031, 51300011, 51300052, 51300056, 51300044},
	2: {51300016, 51300041, 51300047, 51300053, 51300044},
	3: {51300014, 51300036, 51300015, 51300050, 51300020},
	4: {51300017, 51300051, 51300038, 51300055, 51300042, 51300020},
	5: {51300059, 51300063, 51300018, 51300019, 51300054, 51300030, 51300020},
}

var rtaBotSuperCatUniversal = []int32{51300044, 51300020, 51300034, 51300026, 51300046}

// IsRTABotLegalTableID 校验战姬表 ID 是否属于完整可出战的 172 名全角色池（#114/#115 守卫）：
// 过滤 6 名未完工占位卡（element==0 / len(skillInfo)<3）与 3 名 1001xxxx 序章/剧情体验卡（Agrank==0）。
func IsRTABotLegalTableID(cfg *config.ConfigManager, tableID int32) bool {
	if tableID <= 0 {
		return false
	}
	if tableID >= 10010000 && tableID < 10040000 {
		return false
	}
	if cfg == nil {
		return true
	}
	ag, ok := cfg.GetArmorGirl(tableID)
	if !ok || ag == nil {
		return false
	}
	if ag.Type != AGTypeNormal || cfg.IsArmorGirlForbidBattle(tableID) {
		return false
	}
	if ag.Element <= 0 || len(ag.SkillInfo) < 3 {
		return false
	}
	if ag.ShowAG <= 0 {
		return false
	}
	if cfg.IsLoaded() {
		if !cfg.HasShowAG(ag.ShowAG) {
			return false
		}
		if len(cfg.AgRankRows(tableID)) == 0 {
			return false
		}
	}
	return true
}

// RTABotAllLegalTableIDs 返回当前配置下全部完整可出战战姬表 ID（升序；全配置下精确为 172 名：3★ 23 / 4★ 48 / 5★非SP 85 / SP 16）。
func RTABotAllLegalTableIDs(cfg *config.ConfigManager) []int32 {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil {
		return nil
	}
	seen := make(map[int32]bool, 192)
	add := func(id int32) {
		if id <= 0 || seen[id] {
			return
		}
		if IsRTABotLegalTableID(cfg, id) {
			seen[id] = true
		}
	}
	for _, row := range cfg.AgRankAllRows() {
		if row != nil {
			add(row.AgID)
		}
	}
	if awakeMgr, err := config.GetAwakeManager(); err == nil && awakeMgr != nil {
		for _, id := range awakeMgr.AGIDs() {
			add(id)
		}
	}
	for _, rare := range []int32{5, 4, 3} {
		for _, id := range cfg.RareArmorGirlIDs(rare) {
			add(id)
		}
	}
	out := make([]int32, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// DefaultRTABotArchetypeFor 返回指定战姬的机制感知默认构筑流派（供 BP 与测试查询）。
func DefaultRTABotArchetypeFor(cfg *config.ConfigManager, tableID int32) RTABotBuildArchetype {
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	var agCfg *config.ArmorGirlConfig
	if cfg != nil && tableID > 0 {
		agCfg, _ = cfg.GetArmorGirl(tableID)
	}
	return normalizeBotArchetype("", agCfg)
}

// rtaBotSquadSource 为纯内存只读 SquadDataSource，严禁接触任何持久化存储。
type rtaBotSquadSource struct {
	botUID    int32
	player    *model.Player
	girls     []*model.ArmorGirl
	formation *model.Formation
	equips    []*model.PlayerEquip
	wornByAG  map[int32][]int32
	weapons   map[int32]*model.ArmorGirlWeapon
	catBalls  map[int32]*model.SuperCatBall
}

func (s *rtaBotSquadSource) GetPlayer(uid int32) (*model.Player, bool) {
	if s == nil || uid != s.botUID || s.player == nil {
		return nil, false
	}
	cp := *s.player
	return &cp, true
}

func (s *rtaBotSquadSource) GetPlayerArmorGirls(uid int32) []*model.ArmorGirl {
	if s == nil || uid != s.botUID || len(s.girls) == 0 {
		return nil
	}
	out := make([]*model.ArmorGirl, len(s.girls))
	copy(out, s.girls)
	return out
}

func (s *rtaBotSquadSource) GetPlayerFormations(uid int32) []*model.Formation {
	if s == nil || uid != s.botUID || s.formation == nil {
		return nil
	}
	return []*model.Formation{s.formation}
}

func (s *rtaBotSquadSource) GetPlayerEquips(uid int32) []*model.PlayerEquip {
	if s == nil || uid != s.botUID || len(s.equips) == 0 {
		return nil
	}
	out := make([]*model.PlayerEquip, len(s.equips))
	copy(out, s.equips)
	return out
}

func (s *rtaBotSquadSource) WornEquipIDs(uid, agGUID int32) []int32 {
	if s == nil || uid != s.botUID {
		return nil
	}
	ids := s.wornByAG[agGUID]
	if len(ids) == 0 {
		return nil
	}
	out := make([]int32, len(ids))
	copy(out, ids)
	return out
}

func (s *rtaBotSquadSource) GetPlayerSuperCatBall(uid, id int32) (*model.SuperCatBall, bool) {
	if s == nil || uid != s.botUID {
		return nil, false
	}
	cb, ok := s.catBalls[id]
	return cb, ok && cb != nil
}

func (s *rtaBotSquadSource) GetArmorGirlWeapon(uid, agGUID int32) (*model.ArmorGirlWeapon, bool) {
	if s == nil || uid != s.botUID {
		return nil, false
	}
	w, ok := s.weapons[agGUID]
	return w, ok && w != nil
}

func (s *rtaBotSquadSource) GetSupportAuto(int32) (int32, int32) {
	return 0, 0
}

type rtaBotUnitMeta struct {
	guid       int32
	tableID    int32
	level      int32
	star       int32
	awakeLevel int32
	rank       int32
	fashionID  int32
	weapon     *model.ArmorGirlWeapon
	agCfg      *config.ArmorGirlConfig
}

// resolveBotUnitMeta 是 RTABotPickForUnit 与 NewRTABotSquadSource 共享的唯一战姬元数据真源。
func resolveBotUnitMeta(cfg *config.ConfigManager, spec RTABotUnitSpec, fallbackGUID int32) rtaBotUnitMeta {
	guid := spec.GUID
	if guid <= 0 {
		guid = fallbackGUID
	}
	params := rtaBotBuildParamsFor(spec.Tier)
	meta := rtaBotUnitMeta{
		guid:       guid,
		tableID:    spec.TableID,
		level:      params.targetLevel,
		star:       params.targetStar,
		awakeLevel: params.awakeCap,
	}
	if cfg == nil || spec.TableID <= 0 {
		return meta
	}
	agCfg, ok := cfg.GetArmorGirl(spec.TableID)
	if !ok || agCfg == nil {
		return meta
	}
	meta.agCfg = agCfg
	meta.fashionID = agCfg.ShowAG

	// 严格按配表星级上限截断（SystemconfigData_Xls[99900047]：5★ 最高 Lv50，6★ 最高 Lv60）。
	if g, err := config.GetAGGrowth(); err == nil && g != nil {
		if maxLv := g.MaxLevel(meta.star); maxLv > 0 && meta.level > maxLv {
			meta.level = maxLv
		}
	}

	if awakeMgr, err := config.GetAwakeManager(); err == nil && awakeMgr != nil {
		if maxNum := awakeMgr.MaxNum(spec.TableID); maxNum > 0 {
			if maxNum > params.awakeCap {
				maxNum = params.awakeCap
			}
			meta.awakeLevel = maxNum
		} else {
			meta.awakeLevel = 0
		}
	}

	rank := RankAttrMaxLevel(config.AgRankRowsByTable(spec.TableID))
	if rank < 0 {
		rank = 0
	}
	if params.rankCap > 0 && rank > params.rankCap {
		rank = params.rankCap
	}
	meta.rank = rank
	meta.weapon = buildBotExclusiveWeaponForLevel(cfg, guid, spec.TableID, params.weaponTargetLv)
	return meta
}

// RTABotPickForUnit 生成与合成 ArmorGirl/Weapon 完全同源的 model.RTAPick 快照。
func RTABotPickForUnit(spec RTABotUnitSpec) model.RTAPick {
	cfg := config.GetConfigManager()
	meta := resolveBotUnitMeta(cfg, spec, rtaBotVirtualGUIDBase)
	excl := int32(0)
	if meta.weapon != nil {
		excl = 1
	}
	return model.RTAPick{
		ID:         meta.guid,
		TableID:    meta.tableID,
		Level:      meta.level,
		Star:       meta.star,
		Tech:       meta.awakeLevel,
		ExclWeapon: excl,
		Rank:       meta.rank,
		FashionID:  meta.fashionID,
	}
}

type rtaBotPreparedUnit struct {
	spec   RTABotUnitSpec
	meta   rtaBotUnitMeta
	arch   RTABotBuildArchetype
	recipe rtaBotEquipRecipe
}

type rtaBotSpeedPlan struct {
	active          bool
	slot4Enum       int32
	slotSubSpd      [7]int32 // 部位 1..6 精确速度副词条原始值（0 表示该部位不带速度副词条）
	slotSubTier     [7]int32 // 部位 1..6 对应合法档位（2..5）
	slotResearchSpd [7]bool  // 部位 1..6 是否将装备深研分配给速度（仅 Intensify==5 且 researchLv>0 时生效）
	spdPropID       int32
}

// NewRTABotSquadSource 构造只读内存 SquadDataSource。
// 全部战姬、技能、专属武装、15 套 6★Lv15 装备与合法闭区间副词条、精确配速梯度、品质5满级超级猫球均查真实配表构造。
func NewRTABotSquadSource(botUID int32, botName string, units []RTABotUnitSpec) SquadDataSource {
	if botName == "" {
		botName = rtaBotDefaultName
	}
	cfg := config.GetConfigManager()
	src := &rtaBotSquadSource{
		botUID: botUID,
		player: &model.Player{
			UID:              botUID,
			Name:             botName,
			Level:            rtaBotMaxLevel,
			Icon:             rtaBotDefaultAvatarIcon,
			HeadFrame:        rtaBotDefaultHeadFrame,
			DefaultFormation: 1,
		},
		girls:     make([]*model.ArmorGirl, 0, len(units)),
		formation: &model.Formation{SquadID: 1},
		equips:    make([]*model.PlayerEquip, 0, len(units)*6),
		wornByAG:  make(map[int32][]int32, len(units)),
		weapons:   make(map[int32]*model.ArmorGirlWeapon, len(units)),
		catBalls:  make(map[int32]*model.SuperCatBall, len(units)),
	}

	prepared := make([]rtaBotPreparedUnit, 0, len(units))
	seenGUID := make(map[int32]bool, len(units))
	for idx, spec := range units {
		meta := resolveBotUnitMeta(cfg, spec, rtaBotVirtualGUIDBase+int32(idx))
		if meta.agCfg == nil || seenGUID[meta.guid] {
			continue
		}
		seenGUID[meta.guid] = true
		var arch RTABotBuildArchetype
		var recipe rtaBotEquipRecipe
		if spec.Tier.isApexLike() {
			arch = normalizeBotApexArchetype(spec.Archetype, meta.agCfg)
			recipe = botApexEquipRecipeForVariant(arch, meta.agCfg, spec.BuildVariant)
		} else {
			arch = normalizeBotArchetype(spec.Archetype, meta.agCfg)
			recipe = botEquipRecipeFor(arch, meta.agCfg)
		}
		prepared = append(prepared, rtaBotPreparedUnit{
			spec:   spec,
			meta:   meta,
			arch:   arch,
			recipe: recipe,
		})
	}

	speedPlans := solveBotTeamSpeedPlans(cfg, botUID, prepared)

	nextEquipID := rtaBotVirtualEquipIDBase
	nextCatID := rtaBotVirtualCatIDBase
	for idx, pu := range prepared {
		skills := buildBotSkillsForTier(cfg, pu.meta.agCfg, pu.meta.awakeLevel, pu.meta.rank, pu.spec.Tier)

		var favorTime int64
		var favorability int32
		var favorRemould []*model.FavorProp
		var equips []*model.PlayerEquip
		var cb *model.SuperCatBall
		if pu.spec.Tier.isApexLike() {
			researchLv := effectiveBotResearchLevel(cfg, pu.meta.agCfg, pu.spec.Tier)
			favorTime, favorability, favorRemould = buildBotOath(cfg, pu.meta.agCfg, pu.arch, pu.recipe)
			equips = buildBotEquipsApex(cfg, botUID, pu.meta, pu.recipe, speedPlans[idx], researchLv, favorTime, favorability, favorRemould, &nextEquipID)
			cb = buildBotSuperCatBallApex(pu.meta.guid, pu.meta.agCfg, pu.arch, nextCatID)
		} else {
			params := rtaBotBuildParamsFor(pu.spec.Tier)
			equips = buildBotEquipsForParams(cfg, pu.meta.guid, pu.meta.agCfg, pu.arch, pu.recipe, speedPlans[idx], params, &nextEquipID)
			cb = buildBotSuperCatBallForParams(pu.meta.guid, pu.meta.agCfg, pu.arch, nextCatID, params.superCatStar, params.superCatEnhance)
		}

		wornIDs := make([]int32, 0, len(equips))
		for _, eq := range equips {
			src.equips = append(src.equips, eq)
			wornIDs = append(wornIDs, eq.ID)
		}
		src.wornByAG[pu.meta.guid] = wornIDs

		var catID int32
		if cb != nil {
			catID = cb.ID
			src.catBalls[cb.ID] = cb
			nextCatID++
		}
		if pu.meta.weapon != nil {
			src.weapons[pu.meta.guid] = pu.meta.weapon
		}

		ag := &model.ArmorGirl{
			GUID:              pu.meta.guid,
			PlayerUID:         botUID,
			TableID:           pu.meta.tableID,
			Star:              pu.meta.star,
			Level:             pu.meta.level,
			AwakeLevel:        pu.meta.awakeLevel,
			Rank:              pu.meta.rank,
			FashionID:         pu.meta.fashionID,
			Favorability:      favorability,
			CurPower:          100,
			IsLock:            true,
			Skills:            skills,
			Equips:            append([]int32(nil), wornIDs...),
			FavorTime:         favorTime,
			FavorRemouldAttrs: favorRemould,
			SuperCatBallId:    catID,
		}
		src.girls = append(src.girls, ag)
		if len(src.formation.Slots) < maxSquadSlots {
			src.formation.Slots = append(src.formation.Slots, &model.FormationSlot{
				Position:      int32(len(src.formation.Slots) + 1),
				ArmorGirlGUID: pu.meta.guid,
			})
		}
	}
	return src
}

func isRTABotNoCritHero(tableID int32) bool {
	return rtaBotNoCritHeroIDs[tableID]
}

func isValidRTABotArchetype(arch RTABotBuildArchetype) bool {
	switch arch {
	case RTABotArchetypeSpeedOpener,
		RTABotArchetypeSpeedBurstDPS,
		RTABotArchetypeCounterBruiser,
		RTABotArchetypeSpeedHealer,
		RTABotArchetypeCritCycleSupport,
		RTABotArchetypeAtkHealer,
		RTABotArchetypeHPBruiser,
		RTABotArchetypeDefTank,
		RTABotArchetypeNoCritAtkDoT,
		RTABotArchetypeDebuffOpener,
		RTABotArchetypeLifestealCarry,
		RTABotArchetypeDebuffCleave:
		return true
	}
	return false
}

func normalizeBotArchetype(arch RTABotBuildArchetype, agCfg *config.ArmorGirlConfig) RTABotBuildArchetype {
	if isValidRTABotArchetype(arch) {
		return arch
	}
	if agCfg == nil {
		return RTABotArchetypeSpeedBurstDPS
	}
	if override, ok := rtaBotHeroDefaultArchetype[agCfg.ID]; ok {
		return override
	}
	// 全 172 名按职业与面板特征兜底：绝不因 Speed>=115000 把强袭刺客错转为零暴击 SpeedOpener。
	switch agCfg.Career {
	case 1: // 强袭
		return RTABotArchetypeSpeedBurstDPS
	case 2: // 均衡
		if agCfg.BaseHP >= 350 && agCfg.BaseAtk < 95 {
			return RTABotArchetypeCounterBruiser
		}
		return RTABotArchetypeSpeedBurstDPS
	case 3: // 防卫
		if agCfg.BaseDef >= 92 {
			return RTABotArchetypeDefTank
		}
		return RTABotArchetypeCounterBruiser
	case 4: // 战术
		if agCfg.Speed >= 110000 {
			return RTABotArchetypeDebuffOpener
		}
		return RTABotArchetypeSpeedOpener
	case 5: // 修复
		return RTABotArchetypeSpeedHealer
	default:
		return RTABotArchetypeSpeedBurstDPS
	}
}

func buildBotSkills(cfg *config.ConfigManager, agCfg *config.ArmorGirlConfig, awakeLv, rank int32) []*model.ArmorGirlSkill {
	return buildBotSkillsForTier(cfg, agCfg, awakeLv, rank, RTABotBuildTierStandard)
}

func buildBotSkillsForTier(cfg *config.ConfigManager, agCfg *config.ArmorGirlConfig, awakeLv, rank int32, tier RTABotBuildTier) []*model.ArmorGirlSkill {
	if agCfg == nil || len(agCfg.SkillInfo) == 0 {
		return nil
	}
	params := rtaBotBuildParamsFor(tier)
	ids := make([]int32, len(agCfg.SkillInfo))
	copy(ids, agCfg.SkillInfo)

	// 按真实觉醒链（1..awakeLv）替换觉醒强化技能 ID。
	if awakeLv > 0 {
		if awakeMgr, err := config.GetAwakeManager(); err == nil && awakeMgr != nil {
			for num := int32(1); num <= awakeLv; num++ {
				row, ok := awakeMgr.Get(agCfg.ID, num)
				if !ok || row == nil || row.Main != "skill" || len(row.MainNum) < 2 {
					continue
				}
				fromID, toID := row.MainNum[0], row.MainNum[1]
				for i, cur := range ids {
					if cur == fromID {
						ids[i] = toID
					}
				}
			}
		}
	}

	// 按 SP 战姬 Rank 链替换技能 ID（非 SP 返回 nil，不改动）。
	if steps := config.SPRankSkillSteps(agCfg.ID, rank); len(steps) > 0 {
		for _, step := range steps {
			for i, cur := range ids {
				if cur == step[0] {
					ids[i] = step[1]
				}
			}
		}
	}

	out := make([]*model.ArmorGirlSkill, 0, len(ids))
	for _, sid := range ids {
		if sid <= 0 {
			continue
		}
		maxLv := int32(1)
		if cfg != nil {
			if ov, ok := cfg.GetSkillOverview(sid); ok && ov != nil {
				switch {
				case ov.MaxLevel > 0:
					maxLv = ov.MaxLevel
				case len(ov.UpgradeCost) > 0:
					maxLv = int32(len(ov.UpgradeCost) + 1)
				default:
					for lv := range ov.Levels {
						if lv > maxLv {
							maxLv = lv
						}
					}
				}
			}
		}
		if maxLv < 1 {
			maxLv = 1
		}
		skillLv := maxLv
		switch params.skillMode {
		case rtaBotSkillModeCap4:
			if skillLv > 4 {
				skillLv = 4
			}
		case rtaBotSkillModeMaxMinus:
			if skillLv > 1 {
				skillLv = maxLv - 1
			}
		}
		if skillLv < 1 {
			skillLv = 1
		}
		out = append(out, &model.ArmorGirlSkill{
			ID:    sid,
			Level: skillLv,
		})
	}
	return out
}

func buildBotExclusiveWeapon(cfg *config.ConfigManager, agGUID, tableID int32) *model.ArmorGirlWeapon {
	return buildBotExclusiveWeaponForLevel(cfg, agGUID, tableID, 30)
}

func buildBotExclusiveWeaponForLevel(cfg *config.ConfigManager, agGUID, tableID, targetLv int32) *model.ArmorGirlWeapon {
	if cfg == nil || tableID <= 0 {
		return nil
	}
	if targetLv <= 0 {
		targetLv = 30
	}
	wcfg, ok := cfg.GetExclusiveWeaponByAgID(tableID)
	if !ok || wcfg == nil || wcfg.ID <= 0 {
		return nil
	}
	var maxLv, maxLevelID int32
	for lv := targetLv; lv >= 1; lv-- {
		lid := wcfg.ID*1000 + lv
		if row, has := cfg.GetExclusiveWeaponLevel(lid); has && row != nil {
			maxLv = row.Level
			maxLevelID = lid
			break
		}
	}
	if maxLevelID <= 0 {
		return nil
	}

	unlockID := wcfg.LevelUnlock
	if unlockID <= 0 {
		unlockID = wcfg.ID*1000 + 1
	}
	for step := 0; step < 10; step++ {
		uRow, has := cfg.GetExclusiveWeaponLevelUnlock(unlockID)
		if !has || uRow == nil || uRow.LevelMax >= maxLv || uRow.NextLevelMax <= 0 || uRow.NextLevelMax == unlockID {
			break
		}
		if nextRow, hasNext := cfg.GetExclusiveWeaponLevelUnlock(uRow.NextLevelMax); !hasNext || nextRow == nil {
			break
		}
		unlockID = uRow.NextLevelMax
	}

	w := &model.ArmorGirlWeapon{
		ID:            agGUID,
		WeaponID:      wcfg.ID,
		LevelID:       maxLevelID,
		LevelUnlockID: unlockID,
	}
	// 仅当专武在当前配置下通过 WeaponSkillVersion/lookupWeaponStatic 校验时装配。
	if _, valid := lookupWeaponStatic(tableID, w); !valid {
		return nil
	}
	return w
}

type rtaBotEquipRecipe struct {
	suit4       int32
	suit2       int32
	slotSuits   [7]int32 // 可选逐槽位（1..6）合法套装 ID，支持 4+2 / 2+2+2 / 6件套；为 0 时回落 suit4/suit2
	slotMain    [7]int32 // 下标 4/5/6 为随机槽主词条枚举
	slot4Alt    int32    // 配速无需速度鞋时的合法 4 号位主词条
	subPriority []int32
	noCrit      bool // Apex 扩展禁暴硬锁（零 crit/cMul）
	noCritRate  bool // 必暴免暴率硬锁（零 crit，保留高 cMul）
	avoidHP     bool // 10000198 超武装希尔维娅控血锁（避开 HP%/HP 主副词条与套装）
}

func (r rtaBotEquipRecipe) suitForSlot(slot int32) int32 {
	if slot >= 1 && slot <= 6 && r.slotSuits[slot] > 0 {
		return r.slotSuits[slot]
	}
	if slot >= 5 {
		return r.suit2
	}
	return r.suit4
}

func botEquipRecipeFor(arch RTABotBuildArchetype, agCfg *config.ArmorGirlConfig) rtaBotEquipRecipe {
	var recipe rtaBotEquipRecipe
	switch arch {
	case RTABotArchetypeSpeedOpener:
		slot6 := agAttrAcc
		if agCfg != nil && agCfg.Career == 5 {
			slot6 = agAttrHPVary
		}
		recipe = rtaBotEquipRecipe{
			suit4:       1210, // 速度 4件
			suit2:       1208, // 免疫 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: slot6},
			slot4Alt:    agAttrHPVary,
			subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP},
		}
	case RTABotArchetypeDebuffOpener:
		recipe = rtaBotEquipRecipe{
			suit4:       1210, // 速度 4件
			suit2:       1217, // 侵染无视固定抵抗 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
			slot4Alt:    agAttrHPVary,
			subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrAtkVary, agAttrRes},
		}
	case RTABotArchetypeCritCycleSupport:
		// 卡罗琳/千早：速度 4件 + 暴击 1203 2件 + 5号位暴击主词条，确保 100% 满暴驱动减CD/追加循环。
		recipe = rtaBotEquipRecipe{
			suit4:       1210, // 速度 4件
			suit2:       1203, // 暴击 2件（44000001..06）
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCrit, 6: agAttrAtkVary},
			slot4Alt:    agAttrAtkVary,
			subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrHPVary, agAttrAcc},
		}
	case RTABotArchetypeAtkHealer:
		// 先驱者奈莎：攻击/伤害缩放奶，速度 4件 + 免疫 2件，主/副词条堆攻击+速度。
		recipe = rtaBotEquipRecipe{
			suit4:       1210, // 速度 4件
			suit2:       1208, // 免疫 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrAtkVary, 6: agAttrAtkVary},
			slot4Alt:    agAttrAtkVary,
			subPriority: []int32{agAttrSpd, agAttrAtkVary, agAttrCrit, agAttrHPVary, agAttrAtk, agAttrRes},
		}
	case RTABotArchetypeCounterBruiser:
		slot5 := agAttrCmul
		if agCfg != nil && agCfg.Career == 3 {
			slot5 = agAttrHPVary
		}
		recipe = rtaBotEquipRecipe{
			suit4:       1207, // 反击 4件
			suit2:       1208, // 免疫 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: slot5, 6: agAttrHPVary},
			slot4Alt:    agAttrHPVary,
			subPriority: []int32{agAttrHPVary, agAttrCrit, agAttrCmul, agAttrSpd, agAttrDefVary, agAttrAtkVary, agAttrRes},
		}
	case RTABotArchetypeHPBruiser:
		slot5 := agAttrCmul
		if agCfg != nil && agCfg.Career == 3 {
			slot5 = agAttrHPVary
		}
		recipe = rtaBotEquipRecipe{
			suit4:       1207, // 反击 4件
			suit2:       1201, // 生命 2件（+15% 生命）
			slotMain:    [7]int32{4: agAttrSpd, 5: slot5, 6: agAttrHPVary},
			slot4Alt:    agAttrHPVary,
			subPriority: []int32{agAttrHPVary, agAttrHP, agAttrCrit, agAttrCmul, agAttrSpd, agAttrDefVary, agAttrRes},
		}
	case RTABotArchetypeDefTank:
		suit4 := int32(1207) // 反击 4件
		if agCfg != nil && (agCfg.ID == 10000219 || agCfg.ID == 10000198) {
			suit4 = 1216 // 反应引擎 4件（受击推条反超车）
		}
		slot5 := agAttrDefVary
		if agCfg != nil && agCfg.ID == 10000198 {
			slot5 = agAttrCmul // SP希尔维娅为防御缩放爆发核
		}
		recipe = rtaBotEquipRecipe{
			suit4:       suit4,
			suit2:       1202, // 防御 2件（#113 纠偏：1202=防御）
			slotMain:    [7]int32{4: agAttrSpd, 5: slot5, 6: agAttrDefVary},
			slot4Alt:    agAttrDefVary,
			subPriority: []int32{agAttrDefVary, agAttrHPVary, agAttrDef, agAttrRes, agAttrSpd, agAttrCrit, agAttrCmul},
		}
	case RTABotArchetypeNoCritAtkDoT:
		// 禁暴击纯攻/烧伤引爆（卡尔米亚/谢珀特）：攻击 1209 4件 + 命中 1204 2件，严禁任何暴击/爆伤词条。
		recipe = rtaBotEquipRecipe{
			suit4:       1209, // 攻击 4件（#113 纠偏：1209=攻击）
			suit2:       1204, // 命中 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrAtkVary, 6: agAttrAtkVary},
			slot4Alt:    agAttrAtkVary,
			subPriority: []int32{agAttrAtkVary, agAttrSpd, agAttrAcc, agAttrAtk, agAttrHPVary, agAttrDefVary},
		}
	case RTABotArchetypeLifestealCarry:
		// 烧血狂战/吸血续航核（胡桃/千羽）：掠能吸血 1212 4件 + 穿透 1218 2件。
		recipe = rtaBotEquipRecipe{
			suit4:       1212, // 掠能吸血 4件（#113 纠偏：1212=掠能）
			suit2:       1218, // 装甲穿透 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
			slot4Alt:    agAttrAtkVary,
			subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrSpd, agAttrHPVary, agAttrAtk},
		}
	case RTABotArchetypeDebuffCleave:
		// 弱化波浪/裂电引爆核（紫灵心等）：剥蚀 1213 4件 + 暴击 1203 2件。
		recipe = rtaBotEquipRecipe{
			suit4:       1213, // 剥蚀 4件（目标有弱化+30%伤）
			suit2:       1203, // 暴击 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
			slot4Alt:    agAttrAtkVary,
			subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrAcc, agAttrAtk},
		}
	case RTABotArchetypeSpeedHealer:
		recipe = rtaBotEquipRecipe{
			suit4:       1210, // 速度 4件
			suit2:       1205, // 抵抗 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
			slot4Alt:    agAttrHPVary,
			subPriority: []int32{agAttrSpd, agAttrHPVary, agAttrRes, agAttrDefVary, agAttrHP, agAttrDef},
		}
	default: // RTABotArchetypeSpeedBurstDPS
		suit4 := int32(1210) // 速度 4件
		if agCfg != nil && agCfg.Speed > 0 && agCfg.Speed < 107000 {
			suit4 = 1211 // 慢速高爆核采用暴伤 4件（如格蕾丝/SP芙兰/SP苏利尔）
		}
		recipe = rtaBotEquipRecipe{
			suit4:       suit4,
			suit2:       1218, // 穿透 2件
			slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
			slot4Alt:    agAttrAtkVary,
			subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrAtk, agAttrHPVary},
		}
	}

	// 禁暴击角色硬守卫（10000143/10000197/10000147）：即使外部指定了暴击流派，也强制剥离暴击/暴伤与 1203/1211 套装。
	if agCfg != nil && isRTABotNoCritHero(agCfg.ID) {
		if recipe.suit4 == 1211 {
			recipe.suit4 = 1209
		}
		if recipe.suit2 == 1203 {
			recipe.suit2 = 1204
		}
		for s := 4; s <= 6; s++ {
			if recipe.slotMain[s] == agAttrCrit || recipe.slotMain[s] == agAttrCmul {
				if agCfg.Career == 5 {
					recipe.slotMain[s] = agAttrHPVary
				} else {
					recipe.slotMain[s] = agAttrAtkVary
				}
			}
		}
		filtered := make([]int32, 0, len(recipe.subPriority))
		for _, e := range recipe.subPriority {
			if e != agAttrCrit && e != agAttrCmul {
				filtered = append(filtered, e)
			}
		}
		recipe.subPriority = filtered
	}
	return recipe
}

// computeBotUnitZeroFlatSpeed 用真实生产属性管线 buildArmorGirlAttrs 计算该战姬不含装备固定速度（4号位鞋与速度副词条为 0）时的面板速度。
// 因 ag_attr.go:549-552 中 bonus[4] 位于 spdVary 乘区之外，最终面板速度严格等于 zeroFlatSpd + 装备固定速度总和。
func computeBotUnitZeroFlatSpeed(cfg *config.ConfigManager, botUID int32, meta rtaBotUnitMeta, recipe rtaBotEquipRecipe) int32 {
	if cfg == nil || meta.agCfg == nil {
		return 0
	}
	ag := &model.ArmorGirl{
		GUID:       meta.guid,
		PlayerUID:  botUID,
		TableID:    meta.tableID,
		Star:       meta.star,
		Level:      meta.level,
		AwakeLevel: meta.awakeLevel,
		Rank:       meta.rank,
	}
	var worn []int32
	var dummyEquips []*model.PlayerEquip
	for slot := int32(1); slot <= 6; slot++ {
		sid := recipe.suitForSlot(slot)
		tableID, _ := resolveBotEquipTableID(cfg, sid, slot)
		if tableID <= 0 {
			continue
		}
		eqID := int32(100 + slot)
		worn = append(worn, eqID)
		// 仅保留 SuitID 以结算 1210 速度 4 件套（+25% spdVary），主属性填非速度枚举防止回退读取。
		dummyEquips = append(dummyEquips, &model.PlayerEquip{
			ID:        eqID,
			TableID:   tableID,
			SuitID:    sid,
			MainAttrs: &model.EquipSubAttr{PropEnum: agAttrAtk, Intensify: 5, Value: 1},
		})
	}
	deps := AttrDeps{
		WornEquipIDs:    worn,
		PlayerEquips:    dummyEquips,
		ExclusiveWeapon: WeaponPanelBonus(meta.tableID, meta.weapon),
	}
	panel := buildArmorGirlAttrs(ag, deps)
	return lastAttrValue(panel.Last, agAttrSpd)
}

func effectiveBotResearchLevel(cfg *config.ConfigManager, agCfg *config.ArmorGirlConfig, tier RTABotBuildTier) int32 {
	if cfg == nil || !cfg.IsEquipResearchEnabled() || agCfg == nil {
		return 0
	}
	if agCfg.Element < 1 || agCfg.Element > 3 || agCfg.Career < 1 || agCfg.Career > 5 {
		return 0
	}
	return RTABotResearchLevelForTier(tier)
}

func canResearchBotEquipAttr(cfg *config.ConfigManager, eqCfg *config.EquipConfig, suitID, propEnum, targetLv int32) bool {
	if cfg == nil || !cfg.IsEquipResearchEnabled() || eqCfg == nil || eqCfg.Star < 6 || suitID <= 0 || propEnum <= 0 || targetLv <= 0 {
		return false
	}
	for lv := int32(0); lv < targetLv; lv++ {
		row, ok := cfg.GetEquipResearchLv(eqCfg.Type, suitID, propEnum, lv)
		if !ok || row == nil {
			return false
		}
		if row.MaxLv > 0 && targetLv > row.MaxLv {
			return false
		}
	}
	return true
}

func calcBotSlotResearchedSpeed(cfg *config.ConfigManager, recipe rtaBotEquipRecipe, slot, rawVal, researchLv int32) (int32, bool) {
	if cfg == nil || rawVal <= 0 || researchLv <= 0 {
		return rawVal, false
	}
	suitID := recipe.suitForSlot(slot)
	tableID, eqCfg := resolveBotEquipTableID(cfg, suitID, slot)
	if tableID <= 0 || eqCfg == nil {
		return rawVal, false
	}
	if suitID <= 0 && len(eqCfg.SuitID) > 0 {
		suitID = eqCfg.SuitID[0]
	}
	if !canResearchBotEquipAttr(cfg, eqCfg, suitID, agAttrSpd, researchLv) {
		return rawVal, false
	}
	pe := &model.PlayerEquip{
		TableID:    tableID,
		SuitID:     suitID,
		AwakeAttr:  agAttrSpd,
		AwakeLevel: researchLv,
	}
	eff := CalcEquipAttrValueWithResearchLv(cfg, pe, agAttrSpd, rawVal)
	if eff <= 0 {
		return rawVal, false
	}
	return eff, true
}

func solveBotSlotRawSpeedForTarget(
	cfg *config.ConfigManager,
	recipe rtaBotEquipRecipe,
	slot int32,
	tier5Lo, tier5Hi int32,
	targetEff, minEff, maxEff int32,
	researchLv int32,
	strictNoExceed bool,
) (rawVal, effVal int32, ok bool) {
	if tier5Lo <= 0 || tier5Hi < tier5Lo {
		return 0, 0, false
	}
	evalCand := func(candRaw int32) {
		eff, okRes := calcBotSlotResearchedSpeed(cfg, recipe, slot, candRaw, researchLv)
		if !okRes || eff < minEff || eff > maxEff {
			return
		}
		if strictNoExceed && eff > targetEff {
			return
		}
		diff := eff - targetEff
		if diff < 0 {
			diff = -diff
		}
		if !ok {
			rawVal, effVal, ok = candRaw, eff, true
			return
		}
		bestDiff := effVal - targetEff
		if bestDiff < 0 {
			bestDiff = -bestDiff
		}
		if diff < bestDiff ||
			(diff == bestDiff && eff <= targetEff && effVal > targetEff) ||
			(diff == bestDiff && eff == effVal && candRaw > rawVal) {
			rawVal, effVal = candRaw, eff
		}
	}

	evalCand(tier5Lo)
	firstMult := ((tier5Lo + 99) / 100) * 100
	for r := firstMult; r <= tier5Hi; r += 100 {
		evalCand(r)
	}
	evalCand(tier5Hi)
	return rawVal, effVal, ok
}

// solveBotTeamSpeedPlans 在真 6★ 速度副词条合法闭区间（2..maxSubTier 档）与可选装备深研下，反解同队速度梯度方案（1速 > 2速 > 3速 > 4速）。
// 支持 Rookie(3档/Lv12/默认205速封顶)、Veteran(4档/Lv15/默认242速封顶)、Standard/Apex/Mythic(5档/Lv15)、
// SlowBuild（跳过强制速度梯队并锁非速度 4 号位与零速度副词条）、SpeedGap（自定义间隔）与 MaxSpeed（速度封顶）。
func solveBotTeamSpeedPlans(cfg *config.ConfigManager, botUID int32, units []rtaBotPreparedUnit) []rtaBotSpeedPlan {
	plans := make([]rtaBotSpeedPlan, len(units))
	if cfg == nil || len(units) == 0 {
		return plans
	}

	spdPropID, _, tier5Hi, okSpd5 := resolveBotSubAttrRange(cfg, agAttrSpd, rtaBotSubAttrTier)
	if !okSpd5 || tier5Hi <= 0 {
		return plans
	}

	var ordered []int
	var teamGap int32
	for i, pu := range units {
		if pu.spec.SpeedGap > 0 && teamGap == 0 {
			teamGap = pu.spec.SpeedGap
		}
		if pu.spec.SlowBuild {
			altSlot4 := pu.recipe.slot4Alt
			if altSlot4 <= 0 || altSlot4 == agAttrSpd || !IsRandomMainAttrSlotCandidate(4, altSlot4) {
				if pu.recipe.avoidHP {
					altSlot4 = agAttrDefVary
				} else {
					altSlot4 = agAttrHPVary
				}
			}
			plans[i] = rtaBotSpeedPlan{
				active:    true,
				slot4Enum: altSlot4,
				spdPropID: spdPropID,
			}
			continue
		}
		effMaxSpd := effectiveBotUnitMaxSpeed(pu.spec)
		if pu.spec.SpeedPriority > 0 || pu.spec.TargetSpeed > 0 || effMaxSpd > 0 {
			ordered = append(ordered, i)
		}
	}
	if len(ordered) == 0 {
		return plans
	}

	// 按 SpeedPriority 升序排列（未填 SpeedPriority 但填了 TargetSpeed/MaxSpeed 的置后独立求解）。
	sort.SliceStable(ordered, func(a, b int) bool {
		pa := units[ordered[a]].spec.SpeedPriority
		pb := units[ordered[b]].spec.SpeedPriority
		if pa == 0 {
			pa = 99
		}
		if pb == 0 {
			pb = 99
		}
		if pa != pb {
			return pa < pb
		}
		return ordered[a] < ordered[b]
	})

	speedSubSlots := [5]int32{1, 2, 3, 5, 6}

	var prevTarget int32
	hasPrev := false
	for _, idx := range ordered {
		pu := units[idx]
		params := rtaBotBuildParamsFor(pu.spec.Tier)
		maxSubTier := params.subAttrTier
		unitSpdPropID, tierLo, tierHi, okTierSpd := resolveBotSubAttrRange(cfg, agAttrSpd, maxSubTier)
		if !okTierSpd || tierHi <= 0 {
			unitSpdPropID, tierLo, tierHi, _ = resolveBotSubAttrRange(cfg, agAttrSpd, rtaBotSubAttrTier)
			maxSubTier = rtaBotSubAttrTier
		}
		spdBoots, okBoots := MainAttrGrowthValue(rtaBotEquipStar, agAttrSpd, params.equipEnhanced)
		if !okBoots || spdBoots <= 0 {
			if params.equipEnhanced == 12 {
				spdBoots = 28000
			} else {
				spdBoots = 35000
			}
		}

		zeroFlat := computeBotUnitZeroFlatSpeed(cfg, botUID, pu.meta, pu.recipe)
		researchLv := effectiveBotResearchLevel(cfg, pu.meta.agCfg, pu.spec.Tier)

		var maxSubSum int32
		if researchLv > 0 {
			for _, s := range speedSubSlots {
				if eff, okRes := calcBotSlotResearchedSpeed(cfg, pu.recipe, s, tierHi, researchLv); okRes && eff > tierHi {
					maxSubSum += eff
				} else {
					maxSubSum += tierHi
				}
			}
		} else {
			maxSubSum = 5 * tierHi
		}
		maxAchievable := zeroFlat + spdBoots + maxSubSum

		peakSubSpd := tierLo + (tierHi-tierLo)*params.rollPcts[0]/100
		peakSubSum := 5 * peakSubSpd
		if pu.spec.Tier.isApexLike() {
			peakSubSum = maxSubSum
		}

		gap := rtaBotSpeedGap
		if pu.spec.SpeedGap > 0 {
			gap = pu.spec.SpeedGap
		} else if teamGap > 0 {
			gap = teamGap
		}

		effMaxSpd := effectiveBotUnitMaxSpeed(pu.spec)
		var desired int32
		switch {
		case pu.spec.TargetSpeed > 0:
			desired = pu.spec.TargetSpeed
		case pu.spec.SpeedPriority == 0 && effMaxSpd > 0:
			desired = zeroFlat + spdBoots + peakSubSum
		case !hasPrev:
			desired = zeroFlat + spdBoots + peakSubSum
		default:
			desired = prevTarget - gap
		}
		if effMaxSpd > 0 && desired > effMaxSpd {
			desired = effMaxSpd
		}
		if desired < zeroFlat {
			desired = zeroFlat
		}
		if desired > maxAchievable {
			desired = maxAchievable
		}

		plan, achievedFlat := buildBotUnitSpeedPlan(cfg, pu.recipe, spdBoots, unitSpdPropID, desired-zeroFlat, researchLv, maxSubTier)
		plans[idx] = plan
		if pu.spec.SpeedPriority > 0 {
			prevTarget = zeroFlat + achievedFlat
			hasPrev = true
		}
	}
	return plans
}

func buildBotUnitSpeedPlan(cfg *config.ConfigManager, recipe rtaBotEquipRecipe, spdBoots, spdPropID, needFlat, researchLv, maxSubTier int32) (rtaBotSpeedPlan, int32) {
	plan := rtaBotSpeedPlan{
		active:    true,
		spdPropID: spdPropID,
	}
	altSlot4 := recipe.slot4Alt
	if altSlot4 <= 0 || !IsRandomMainAttrSlotCandidate(4, altSlot4) {
		altSlot4 = agAttrHPVary
	}
	if needFlat <= 0 {
		plan.slot4Enum = altSlot4
		return plan, 0
	}

	var slots []int32
	var rem int32
	var achieved int32
	if needFlat >= spdBoots {
		plan.slot4Enum = agAttrSpd
		rem = needFlat - spdBoots
		achieved = spdBoots
		slots = []int32{1, 2, 3, 5, 6}
	} else {
		plan.slot4Enum = altSlot4
		rem = needFlat
		slots = []int32{1, 2, 3, 4, 5, 6}
	}

	if maxSubTier < 2 || maxSubTier > rtaBotSubAttrTier {
		maxSubTier = rtaBotSubAttrTier
	}

	type tierRange struct {
		tier int32
		lo   int32
		hi   int32
	}
	var ranges []tierRange
	var minLegal, maxLegal int32
	for tier := maxSubTier; tier >= 2; tier-- {
		lo, hi, ok := cfg.GetSubAttrRange(spdPropID, tier)
		if !ok || hi <= 0 {
			continue
		}
		ranges = append(ranges, tierRange{tier: tier, lo: lo, hi: hi})
		if minLegal == 0 || lo < minLegal {
			minLegal = lo
		}
		if hi > maxLegal {
			maxLegal = hi
		}
	}
	if len(ranges) == 0 || rem < minLegal {
		return plan, achieved
	}

	// 当启用装备深研且目标速度需要突破 5 件非深研上限（len(slots)*maxLegal）时，
	// 仅对最少所需的槽位分配速度深研，将其余槽的深研留给战斗/抗性词条。
	if researchLv > 0 && rem > int32(len(slots))*maxLegal {
		tier5Lo, tier5Hi, ok5 := cfg.GetSubAttrRange(spdPropID, rtaBotSubAttrTier)
		if ok5 && tier5Hi > 0 {
			type resCand struct {
				slot  int32
				effLo int32
				effHi int32
			}
			var researchable []resCand
			for _, s := range slots {
				effHi, okHi := calcBotSlotResearchedSpeed(cfg, recipe, s, tier5Hi, researchLv)
				if !okHi || effHi <= tier5Hi {
					continue
				}
				effLo, okLo := calcBotSlotResearchedSpeed(cfg, recipe, s, tier5Lo, researchLv)
				if !okLo || effLo <= 0 || effLo > effHi {
					effLo = tier5Hi
				}
				researchable = append(researchable, resCand{slot: s, effLo: effLo, effHi: effHi})
			}

			extraNeed := rem - int32(len(slots))*tier5Hi
			var rCount int
			var gainAcc int32
			for rCount < len(researchable) && gainAcc < extraNeed {
				gainAcc += researchable[rCount].effHi - tier5Hi
				rCount++
			}
			if rCount > 0 {
				resSet := make(map[int32]bool, rCount)
				for i := 0; i < rCount; i++ {
					resSet[researchable[i].slot] = true
				}
				resRem := rem
				for _, s := range slots {
					if resSet[s] {
						continue
					}
					plan.slotSubSpd[s] = tier5Hi
					plan.slotSubTier[s] = rtaBotSubAttrTier
					achieved += tier5Hi
					resRem -= tier5Hi
				}
				suffixMin := make([]int32, rCount+1)
				suffixMax := make([]int32, rCount+1)
				for i := rCount - 1; i >= 0; i-- {
					suffixMin[i] = suffixMin[i+1] + researchable[i].effLo
					suffixMax[i] = suffixMax[i+1] + researchable[i].effHi
				}
				for i := 0; i < rCount; i++ {
					rc := researchable[i]
					remSlots := int32(rCount - i)
					share := resRem / remSlots
					minAllowed := rc.effLo
					if i < rCount-1 {
						if slackMin := resRem - suffixMax[i+1]; slackMin > minAllowed {
							minAllowed = slackMin
						}
					}
					maxAllowed := resRem - suffixMin[i+1]
					if maxAllowed > rc.effHi {
						maxAllowed = rc.effHi
					}
					if maxAllowed < minAllowed {
						maxAllowed = minAllowed
					}
					strictNoExceed := (i == rCount-1)
					raw, eff, okSolve := solveBotSlotRawSpeedForTarget(
						cfg, recipe, rc.slot, tier5Lo, tier5Hi,
						share, minAllowed, maxAllowed, researchLv, strictNoExceed,
					)
					if !okSolve {
						raw = tier5Lo
						if effLow, okL := calcBotSlotResearchedSpeed(cfg, recipe, rc.slot, tier5Lo, researchLv); okL {
							eff = effLow
						} else {
							raw = tier5Hi
							eff = tier5Hi
						}
					}
					plan.slotSubSpd[rc.slot] = raw
					plan.slotSubTier[rc.slot] = rtaBotSubAttrTier
					plan.slotResearchSpd[rc.slot] = true
					achieved += eff
					resRem -= eff
				}
				return plan, achieved
			}
		}
	}

	// 用最少所需件数达成目标速度，把剩余装备的副词条槽位解放给暴击/爆伤/攻/血/防/抗。
	k := int((rem + maxLegal - 1) / maxLegal)
	if k < 1 {
		k = 1
	}
	if k > len(slots) {
		k = len(slots)
	}
	if maxSlotsByMin := int(rem / minLegal); k > maxSlotsByMin && maxSlotsByMin >= 1 {
		k = maxSlotsByMin
	}
	if rem > int32(k)*maxLegal {
		rem = int32(k) * maxLegal
	}

	baseShare := rem / int32(k)
	extra := rem % int32(k)

	snapToLegal := func(v int32) (tier, val int32, ok bool) {
		for _, r := range ranges {
			if v >= r.lo && v <= r.hi {
				return r.tier, v, true
			}
		}
		// 若极简配置存在档位间隙，向下吸附至不超标的最高合法值。
		var bestTier, bestVal int32
		for _, r := range ranges {
			if r.hi <= v && r.hi > bestVal {
				bestTier, bestVal = r.tier, r.hi
			}
		}
		if bestVal > 0 {
			return bestTier, bestVal, true
		}
		return 0, 0, false
	}

	for i := 0; i < k; i++ {
		share := baseShare
		if int32(i) < extra {
			share++
		}
		tier, val, ok := snapToLegal(share)
		if !ok || val <= 0 {
			continue
		}
		s := slots[i]
		plan.slotSubSpd[s] = val
		plan.slotSubTier[s] = tier
		achieved += val
	}
	return plan, achieved
}

func buildBotEquips(
	cfg *config.ConfigManager,
	agGUID int32,
	agCfg *config.ArmorGirlConfig,
	arch RTABotBuildArchetype,
	recipe rtaBotEquipRecipe,
	speedPlan rtaBotSpeedPlan,
	nextEquipID *int32,
) []*model.PlayerEquip {
	return buildBotEquipsForParams(cfg, agGUID, agCfg, arch, recipe, speedPlan, rtaBotBuildParamsFor(RTABotBuildTierStandard), nextEquipID)
}

func buildBotEquipsForParams(
	cfg *config.ConfigManager,
	agGUID int32,
	agCfg *config.ArmorGirlConfig,
	arch RTABotBuildArchetype,
	recipe rtaBotEquipRecipe,
	speedPlan rtaBotSpeedPlan,
	params rtaBotTierBuildParams,
	nextEquipID *int32,
) []*model.PlayerEquip {
	if cfg == nil {
		return nil
	}
	equipEnhanced := params.equipEnhanced
	if equipEnhanced <= 0 {
		equipEnhanced = rtaBotEquipEnhanced
	}
	unlockLvs := SubAttrUnlockLevelsOf()
	mainTier := MainAttrIntensifyTier(equipEnhanced, unlockLvs)
	noCrit := agCfg != nil && isRTABotNoCritHero(agCfg.ID)

	out := make([]*model.PlayerEquip, 0, 6)
	for slot := int32(1); slot <= 6; slot++ {
		suitID := recipe.suit4
		if slot >= 5 {
			suitID = recipe.suit2
		}
		tableID, eqCfg := resolveBotEquipTableID(cfg, suitID, slot)
		if tableID <= 0 || eqCfg == nil {
			continue
		}
		star := eqCfg.Star
		if star <= 0 {
			star = rtaBotEquipStar
		}
		desiredMain := recipe.slotMain[slot]
		if slot == 4 && speedPlan.active && speedPlan.slot4Enum > 0 {
			desiredMain = speedPlan.slot4Enum
		}
		mainEnum := resolveBotMainAttrEnum(cfg, tableID, slot, desiredMain)
		mainVal, ok := MainAttrGrowthValue(star, mainEnum, equipEnhanced)
		if !ok || mainVal <= 0 {
			if resolvedEnum, resolvedVal, has := cfg.ResolveEquipMainAttr(tableID, nil); has && resolvedVal > 0 {
				mainEnum = resolvedEnum
				mainVal = resolvedVal
			}
		}
		if mainEnum <= 0 || mainVal <= 0 {
			continue
		}

		extraAttrs := buildBotSubAttrsForParams(cfg, slot, mainEnum, recipe.subPriority, speedPlan, noCrit, params.subAttrTier, params.rollPcts)
		eqID := *nextEquipID
		*nextEquipID++

		quality := eqCfg.Quality
		if quality <= 0 {
			quality = 5
		}
		out = append(out, &model.PlayerEquip{
			ID:           eqID,
			TableID:      tableID,
			AgID:         agGUID,
			Enhanced:     equipEnhanced,
			SuitID:       suitID,
			Quality:      quality,
			ExtraQuality: star,
			Time:         1,
			IsLock:       true,
			MainAttrs: &model.EquipSubAttr{
				PropEnum:  mainEnum,
				Intensify: mainTier,
				Value:     mainVal,
				No:        0,
				Lock:      false,
			},
			ExtraAttrs: extraAttrs,
		})
	}
	return out
}

func resolveBotEquipTableID(cfg *config.ConfigManager, suitID, slot int32) (int32, *config.EquipConfig) {
	if cfg == nil || slot < 1 || slot > 6 {
		return 0, nil
	}
	if ids, ok := rtaBotEquipSuitTableIDs[suitID]; ok {
		cand := ids[slot-1]
		if eq, has := cfg.GetEquip(cand); has && eq != nil && eq.Type == slot && int32SliceContains(eq.SuitID, suitID) {
			return cand, eq
		}
	}
	var bestID int32
	var bestCfg *config.EquipConfig
	for _, id := range cfg.EquipIDs() {
		eq, ok := cfg.GetEquip(id)
		if !ok || eq == nil || eq.Type != slot || !int32SliceContains(eq.SuitID, suitID) {
			continue
		}
		if bestCfg == nil || eq.Star > bestCfg.Star || (eq.Star == bestCfg.Star && eq.Quality > bestCfg.Quality) {
			bestID = id
			bestCfg = eq
		}
	}
	return bestID, bestCfg
}

func resolveBotMainAttrEnum(cfg *config.ConfigManager, tableID, slot, desired int32) int32 {
	if slot >= 1 && slot <= 3 {
		if prop, _, ok := cfg.ResolveEquipMainAttr(tableID, nil); ok && prop > 0 {
			return prop
		}
		switch slot {
		case 1:
			return agAttrAtk
		case 2:
			return agAttrHP
		case 3:
			return agAttrDef
		}
	}
	if desired > 0 && IsRandomMainAttrSlotCandidate(slot, desired) {
		return desired
	}
	if cands := RandomMainAttrCandidatesForSlot(slot); len(cands) > 0 {
		return cands[0]
	}
	return agAttrHPVary
}

// buildBotSubAttrs 构造 4 条不重复、不与主词条冲突、严格处于 EquipextrapropData 合法闭区间的副词条。
// 当 speedPlan.active 为真时，该部位的速度副词条严格按配速求解结果写入（含准确档位 2..5）；
// 当 noCrit 为真时，严格排除 agAttrCrit 与 agAttrCmul。
func buildBotSubAttrs(
	cfg *config.ConfigManager,
	slot int32,
	mainEnum int32,
	priority []int32,
	speedPlan rtaBotSpeedPlan,
	noCrit bool,
) []model.EquipSubAttr {
	return buildBotSubAttrsForParams(cfg, slot, mainEnum, priority, speedPlan, noCrit, rtaBotSubAttrTier, [4]int32{95, 90, 85, 80})
}

func buildBotSubAttrsForParams(
	cfg *config.ConfigManager,
	slot int32,
	mainEnum int32,
	priority []int32,
	speedPlan rtaBotSpeedPlan,
	noCrit bool,
	subAttrTier int32,
	rollPcts [4]int32,
) []model.EquipSubAttr {
	if cfg == nil {
		return nil
	}
	if subAttrTier < 2 || subAttrTier > rtaBotSubAttrTier {
		subAttrTier = rtaBotSubAttrTier
	}
	out := make([]model.EquipSubAttr, 0, MaxSubAttrHardCap)
	used := map[int32]bool{mainEnum: true}

	if speedPlan.active {
		if slot >= 1 && slot <= 6 && speedPlan.slotSubSpd[slot] > 0 && !used[agAttrSpd] {
			used[agAttrSpd] = true
			out = append(out, model.EquipSubAttr{
				PropEnum:  agAttrSpd,
				PropID:    speedPlan.spdPropID,
				Intensify: speedPlan.slotSubTier[slot],
				Value:     speedPlan.slotSubSpd[slot],
				No:        int32(len(out) + 1),
				Lock:      false,
			})
		} else {
			// 配速未给该槽位分配速度副词条时，禁止后续优先级/兜底回填额外速度破坏精确梯度。
			used[agAttrSpd] = true
		}
	}

	tryAdd := func(enum int32) {
		if len(out) >= MaxSubAttrHardCap || enum <= 0 || used[enum] {
			return
		}
		if noCrit && (enum == agAttrCrit || enum == agAttrCmul) {
			return
		}
		propID, minV, maxV, ok := resolveBotSubAttrRange(cfg, enum, subAttrTier)
		if !ok || maxV <= 0 {
			return
		}
		pct := rollPcts[len(out)]
		val := minV + (maxV-minV)*pct/100
		if val < minV {
			val = minV
		}
		if val > maxV {
			val = maxV
		}
		if val <= 0 {
			val = maxV
		}
		used[enum] = true
		out = append(out, model.EquipSubAttr{
			PropEnum:  enum,
			PropID:    propID,
			Intensify: subAttrTier,
			Value:     val,
			No:        int32(len(out) + 1),
			Lock:      false,
		})
	}

	for _, enum := range priority {
		tryAdd(enum)
	}
	if len(out) < MaxSubAttrHardCap {
		fallbackOrder := []int32{
			agAttrSpd, agAttrHPVary, agAttrDefVary, agAttrAtkVary,
			agAttrCrit, agAttrCmul, agAttrAcc, agAttrRes, agAttrHP, agAttrAtk, agAttrDef,
		}
		for _, enum := range fallbackOrder {
			tryAdd(enum)
			if len(out) >= MaxSubAttrHardCap {
				break
			}
		}
	}
	return out
}

func resolveBotSubAttrRange(cfg *config.ConfigManager, propEnum, tier int32) (propID, minV, maxV int32, ok bool) {
	if cfg == nil {
		return 0, 0, 0, false
	}
	if pid, exists := rtaBot6StarSubAttrPropIDs[propEnum]; exists {
		if enum, hasEnum := cfg.SubAttrPropEnum(pid); hasEnum && enum == propEnum {
			if lo, hi, hasRange := cfg.GetSubAttrRange(pid, tier); hasRange && hi > 0 {
				return pid, lo, hi, true
			}
		}
	}
	// 兜底：若极简配置不含 50000408..50000418，则优先匹配严格合法 6★ 行，其次常规行 >= 50000078。
	var fallbackPID, fallbackLo, fallbackHi int32
	for _, pid := range cfg.SubAttrCandidates(tier) {
		enum, hasEnum := cfg.SubAttrPropEnum(pid)
		if !hasEnum || enum != propEnum {
			continue
		}
		lo, hi, hasRange := cfg.GetSubAttrRange(pid, tier)
		if !hasRange || hi <= 0 {
			continue
		}
		if cfg.IsStrictLegalSubAttrPropID(pid) {
			return pid, lo, hi, true
		}
		if fallbackPID == 0 || (fallbackPID < 50000078 && pid >= 50000078) {
			fallbackPID, fallbackLo, fallbackHi = pid, lo, hi
		}
	}
	if fallbackPID != 0 {
		return fallbackPID, fallbackLo, fallbackHi, true
	}
	return 0, 0, 0, false
}

func buildBotSuperCatBall(agGUID int32, agCfg *config.ArmorGirlConfig, arch RTABotBuildArchetype, instanceID int32) *model.SuperCatBall {
	return buildBotSuperCatBallForParams(agGUID, agCfg, arch, instanceID, rtaBotSuperCatStar, rtaBotSuperCatEnhanced)
}

func buildBotSuperCatBallForParams(agGUID int32, agCfg *config.ArmorGirlConfig, arch RTABotBuildArchetype, instanceID, star, enhanced int32) *model.SuperCatBall {
	if agCfg == nil {
		return nil
	}
	if star <= 0 {
		star = rtaBotSuperCatStar
	}
	if enhanced <= 0 {
		enhanced = rtaBotSuperCatEnhanced
	}
	scm := config.GetSuperCatManager()
	if scm == nil {
		return nil
	}
	tryPick := func(ids []int32) *model.SuperCatBall {
		for _, tableID := range ids {
			scbCfg, ok := scm.GetSuperCatBallConfig(tableID)
			if !ok || scbCfg == nil {
				continue
			}
			if scbCfg.Limit != 0 && scbCfg.Limit != agCfg.Career {
				continue
			}
			return &model.SuperCatBall{
				ID:       instanceID,
				TableID:  tableID,
				AgID:     agGUID,
				Enhanced: enhanced,
				Time:     1,
				Lock:     true,
				Star:     star,
			}
		}
		return nil
	}
	if cb := tryPick(rtaBotSuperCatByArchetype[arch]); cb != nil {
		return cb
	}
	if cb := tryPick(rtaBotSuperCatByCareer[agCfg.Career]); cb != nil {
		return cb
	}
	return tryPick(rtaBotSuperCatUniversal)
}

func int32SliceContains(list []int32, target int32) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}
