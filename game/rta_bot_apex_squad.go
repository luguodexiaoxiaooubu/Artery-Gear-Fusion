package game

// Apex（巅峰，Lv5 装备半深研）与 Mythic（神域，Lv10 装备满深研）单人 RTA 100% 合法顶配构筑器。
//
// 严格遵守全游戏合法规则（零假属性、零越界词条、零零6★套装、零联动誓约）：
//   1. 誓约 Lv10 + 3 条互斥 Lv10 誓约洗练词条：严格门控于 FavorOathEnabled() && OathOpen==1 && HasOathLevels(id)
//      （全池 151/172 名非联动战姬开启；21 名 1004xxxx 联动战姬严守 FavorTime=0 / Favorability=0 / FavorRemouldAttrs=nil）；
//   2. 副词条 100% 5 档顶值（rollPcts={100,100,100,100}，速度 5 档顶值 16000，严格落于 EquipextrapropData [lo, hi]）；
//   3. 科研舰装备深研（EquipresearchlvData_Xls）：Apex 全 6 件 Lv5 半深研，Mythic 全 6 件 Lv10 满深研（绑定穿戴者属性/职业 + 5 档金词条）；
//   4. 暴击溢出自动回收：基于生产 buildArmorGirlAttrs 实时统计非副词条基线暴击 + 逐槽累计暴击，
//      总暴击 >= 1000 (100%) 后剩余部位停止 roll 暴击并重定向至次优战斗词条；
//   5. 节奏榜单卡硬规则与 BiS 套装/猫球/誓约覆写：
//      - 8 名禁暴硬锁（10000143/10000197/10000147/10000068/10000130/10040051/10000167/10040041）：零 crit/cMul 主副词条、套装与誓约；
//      - 2 名必暴免暴率硬锁（10000191 因子北斗 / 10000155 库努特）：零 crit 主副词条、1203 套装与暴击誓约，最大化爆伤；
//      - 10000198 超武装希尔维娅控血上限（<= 19,500，避开 HP%/HP 主副词条、1201 套装与坚韧誓约以吃满 S2 推条）；
//      - 10000197 因子米尔维斯攻击下限（>= 5,185，吃满 R5 被动独立增伤上限且禁暴）；
//      - 灵活 6 槽套装布局（4+2 / 2+2+2 / 6件套如 1216(6) 六反应引擎、1205(4)+1208(2)、1216(4)+1208(2)，仅用 15 套合法 6★ Q5 套装）；
//      - 全部顶级战姬职业校验合法的 BiS Q5 满级超级猫球覆写。

import (
	"server/config"
	"server/model"
)

const (
	rtaBotApexCritCap        int32 = 1000     // 100.0% 面板暴击率阈值
	rtaBotApexHPCeilingHero  int32 = 10000198 // 荣耀骑士.希尔维娅（超武装希尔维娅）：控血 <= 19,500 吃满 S2 推条
	rtaBotApexOathMaxLevel   int32 = 10
	rtaBotApexOathRippleLv   int32 = 10
	rtaBotApexRippleCodeCrit int32 = 6 // 200x0610: crit +20%
	rtaBotApexRippleCodeCmul int32 = 7 // 200x0710: cMul +25%
	rtaBotApexRippleCodeHP   int32 = 2 // 200x0210: hpVary +25%
)

// rtaBotApexNoCritHeroIDs 为 Apex 模式下扩展的 8 名禁暴击硬锁战姬（配表实证禁止暴击或暴击减暴伤）。
var rtaBotApexNoCritHeroIDs = map[int32]bool{
	10000143: true, // 地底恶龙.卡尔米亚
	10000197: true, // 疾影闪禽.米尔维斯（因子米尔维斯）
	10000147: true, // 空旅猎兵.谢珀特
	10000068: true, // 王牌骑士.杰西（S3 禁暴）
	10000130: true, // 镰之魔法少女.乌娜（S3 禁暴）
	10040051: true, // 守护女神.紫灵心（暴击时爆伤 -50%）
	10000167: true, // 钢骨忠魂.刘星瑶（禁暴猛毒）
	10040041: true, // 缸中之脑.珊瑚（禁暴）
}

// rtaBotApexGuaranteedCritHeroIDs 为全技能/反击必暴战姬：严禁堆任何暴击率，专注爆伤与主属性。
var rtaBotApexGuaranteedCritHeroIDs = map[int32]bool{
	10000191: true, // 不动疾风.北斗（因子北斗：全技能命中必暴）
	10000155: true, // 柴油王.库努特（受暴反击必暴）
}

// rtaBotApexSlowBuildHeroIDs 标记节奏榜实证的固有底速/反击/六反应沉底战姬。
var rtaBotApexSlowBuildHeroIDs = map[int32]bool{
	10000138: true, // 异旅苍响.缘（-70% 速被动，靠队友 3 主动技自推 100% 超车）
	10000068: true, // 王牌骑士.杰西（4抵抗+2免疫 沉底纯肉保护）
	10000070: true, // 黑月骑士.维多利亚（4反应+2免疫 不可选中沉底援护主C）
	10040011: true, // 光之箭.鹿目圆（六反应引擎 1216(6) 半肉输出）
	10000162: true, // 愿之魔法少女.拉莉丝（20专开场复归禁止+70%锁血，纯肉沉底）
	10040016: true, // 赤红之枪.佐仓杏子（4反应+2免疫 沉底分摊保护）
	10000109: true, // 战车.戴安娜（六反应引擎 1216(6) 纯肉反追击盾奶）
	10000155: true, // 柴油王.库努特（受暴必暴反击半肉）
}

// ApexRTABotSlowBuildFor 报告指定战姬在 Apex 构筑下是否固有采用沉底/非速度鞋构筑。
func ApexRTABotSlowBuildFor(tableID int32) bool {
	return rtaBotApexSlowBuildHeroIDs[tableID]
}

// rtaBotApexHeroArchetype 为 Apex 节奏榜核心战姬的精确流派映射（未列出者回落 DefaultRTABotArchetypeFor）。
var rtaBotApexHeroArchetype = map[int32]RTABotBuildArchetype{
	// RTA S 级（7 名）
	10000191: RTABotArchetypeSpeedBurstDPS, // 因子北斗（满速高爆伤，0暴击率）
	10000198: RTABotArchetypeDefTank,       // 超武装.希尔维娅（高速高防双暴控血）
	10000201: RTABotArchetypeSpeedBurstDPS, // 超武装.零四（128极速输出）
	10040011: RTABotArchetypeSpeedBurstDPS, // 鹿目圆（六反应半肉输出）
	10000217: RTABotArchetypeDebuffOpener,  // 至暗骑士.维多利亚（高速纯肉高命中）
	10000090: RTABotArchetypeSpeedBurstDPS, // 苍蓝明星.希里乌斯（127满速输出）
	10000068: RTABotArchetypeDefTank,       // 王牌骑士.杰西（4抵抗+2免疫沉底纯肉禁暴）

	// T0 / RTA A / 竞技场 S 与专项对策
	10000004: RTABotArchetypeSpeedBurstDPS,  // 因子妮欧
	10000215: RTABotArchetypeLifestealCarry, // 因子蕾拉（4吸血+2免疫）
	10000197: RTABotArchetypeAtkHealer,      // 因子米尔维斯（高速高攻>=5185+生防禁暴）
	10040022: RTABotArchetypeSpeedBurstDPS,  // 短剑
	10000216: RTABotArchetypeLifestealCarry, // 灼灼明星.希里乌斯
	10000062: RTABotArchetypeDebuffOpener,   // 白薇骑士.伊莎贝尔
	10000120: RTABotArchetypeSpeedOpener,    // 鸢尾眷属.克拉丽丝
	10000190: RTABotArchetypeLifestealCarry, // 超武装.凯蒂
	10000002: RTABotArchetypeSpeedBurstDPS,  // 超武装.蕾拉
	10000081: RTABotArchetypeSpeedHealer,    // 四天刃.神乐
	10000130: RTABotArchetypeHPBruiser,      // 乌娜（高速高血禁暴）
	10000042: RTABotArchetypeDebuffOpener,   // 洛贝莉亚
	10000112: RTABotArchetypeDebuffOpener,   // 篝
	10000046: RTABotArchetypeHPBruiser,      // 大修罗
	10000053: RTABotArchetypeDebuffOpener,   // 辉煌孔雀.帕芙妮丝
	10000070: RTABotArchetypeSpeedBurstDPS,  // 黑月骑士.维多利亚（4反应+2免疫沉底半肉）
	10000097: RTABotArchetypeSpeedBurstDPS,  // 尤伊（4爆伤+2穿透）
	10000013: RTABotArchetypeSpeedBurstDPS,  // 幻影
	10000063: RTABotArchetypeSpeedOpener,    // 爱丽丝
	10000192: RTABotArchetypeSpeedOpener,    // 超武装.格蕾丝
	10000008: RTABotArchetypeSpeedBurstDPS,  // 超武装.菲蒂
	10000222: RTABotArchetypeDebuffOpener,   // 狸鞠
	10000220: RTABotArchetypeSpeedOpener,    // 僧娑洛.苏利尔
	10000221: RTABotArchetypeSpeedBurstDPS,  // 纱卡布拉
	10040012: RTABotArchetypeDebuffOpener,   // 晓美焰（大）
	10040016: RTABotArchetypeDefTank,        // 佐仓杏子
	10040023: RTABotArchetypeDebuffOpener,   // 猎刃
	10040001: RTABotArchetypeLifestealCarry, // 莱莎
	10000218: RTABotArchetypeSpeedHealer,    // 程青烟
	10000129: RTABotArchetypeSpeedHealer,    // 可琳姆
	10000138: RTABotArchetypeSpeedBurstDPS,  // 缘（底速4爆伤+2免疫高命中）
	10000126: RTABotArchetypeSpeedBurstDPS,  // 今井
	10000115: RTABotArchetypeDebuffOpener,   // 阿黛拉
	10000139: RTABotArchetypeDebuffOpener,   // 玉藻前
	10000075: RTABotArchetypeSpeedBurstDPS,  // 普通北斗
	10000060: RTABotArchetypeSpeedBurstDPS,  // 出云（六反应输出）
	10000178: RTABotArchetypeDefTank,        // 娜娜因
	10000108: RTABotArchetypeSpeedHealer,    // 阿尔玛
	10000170: RTABotArchetypeSpeedHealer,    // 葛里欣
	10000100: RTABotArchetypeSpeedHealer,    // 希琳
	10000101: RTABotArchetypeSpeedHealer,    // 蕾薇希雅
	10000033: RTABotArchetypeDebuffOpener,   // 梅瑞狄斯
	10000185: RTABotArchetypeSpeedHealer,    // 因子孔雀
	10000168: RTABotArchetypeDebuffOpener,   // 锋芒澄心.刘星瑶
	10040014: RTABotArchetypeSpeedBurstDPS,  // 巴麻美
	10000162: RTABotArchetypeDefTank,        // 拉莉丝
	10000158: RTABotArchetypeLifestealCarry, // 娅格林
	10000109: RTABotArchetypeSpeedHealer,    // 戴安娜（六反应纯肉）
	10000156: RTABotArchetypeDefTank,        // 辉锑骑士.普莉希亚
	10000183: RTABotArchetypeHPBruiser,      // 洛蕾尔
	10000143: RTABotArchetypeNoCritAtkDoT,   // 卡尔米亚
	10000043: RTABotArchetypeSpeedBurstDPS,  // 忍
	10000155: RTABotArchetypeLifestealCarry, // 库努特（必暴反击半肉）
	10040051: RTABotArchetypeNoCritAtkDoT,   // 紫灵心（无暴击引爆）
	10000167: RTABotArchetypeNoCritAtkDoT,   // 钢骨忠魂.刘星瑶
	10040041: RTABotArchetypeNoCritAtkDoT,   // 珊瑚
	10000147: RTABotArchetypeNoCritAtkDoT,   // 谢珀特
	10000193: RTABotArchetypeDebuffCleave,   // SP 克拉丽丝
	10000219: RTABotArchetypeDefTank,        // 夜烬骑士.普莉希亚
	10000003: RTABotArchetypeSpeedBurstDPS,  // 重装兔.梅尔
}

// ApexRTABotArchetypeFor 返回指定战姬在 Apex 档位下的最优构筑流派（供 BP 与测试查询）。
func ApexRTABotArchetypeFor(cfg *config.ConfigManager, tableID int32) RTABotBuildArchetype {
	if arch, ok := rtaBotApexHeroArchetype[tableID]; ok {
		return arch
	}
	return DefaultRTABotArchetypeFor(cfg, tableID)
}

func normalizeBotApexArchetype(arch RTABotBuildArchetype, agCfg *config.ArmorGirlConfig) RTABotBuildArchetype {
	if isValidRTABotArchetype(arch) {
		return arch
	}
	if agCfg != nil {
		if override, ok := rtaBotApexHeroArchetype[agCfg.ID]; ok {
			return override
		}
	}
	return normalizeBotArchetype("", agCfg)
}

func isRTABotApexNoCritHero(tableID int32) bool {
	return rtaBotApexNoCritHeroIDs[tableID]
}

func isRTABotApexGuaranteedCritHero(tableID int32) bool {
	return rtaBotApexGuaranteedCritHeroIDs[tableID]
}

func makeSuitLayout4Plus2(s4, s2 int32) [7]int32 {
	return [7]int32{1: s4, 2: s4, 3: s4, 4: s4, 5: s2, 6: s2}
}

func makeSuitLayout2Plus2Plus2(s1, s2, s3 int32) [7]int32 {
	return [7]int32{1: s1, 2: s1, 3: s2, 4: s2, 5: s3, 6: s3}
}

// rtaBotApexHeroRecipes 定义全部节奏榜顶级 Apex 战姬的单卡 BiS 装备配方。
// 所有套装 ID 严格选自 rtaBotEquipSuitTableIDs 的 15 套合法 6★ Q5 套装，严禁 1206/1214/1215/1219。
var rtaBotApexHeroRecipes = map[int32]rtaBotEquipRecipe{
	// === RTA S 级（7 名）===
	10000191: { // 因子北斗：1210(4)+1216(2) 满速高爆伤（全技能必暴 -> 0% 暴击率）
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCmul, agAttrAtkVary, agAttrAcc, agAttrAtk, agAttrHPVary, agAttrDefVary},
		noCritRate:  true,
	},
	10000198: { // 超武装.希尔维娅：1210(4)+1216(2) 高速高防双暴，控血 <= 19,500（零 HP%/HP 主副词条）
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrDefVary},
		slot4Alt:    agAttrDefVary,
		subPriority: []int32{agAttrDefVary, agAttrCrit, agAttrCmul, agAttrSpd, agAttrDef, agAttrRes, agAttrAcc, agAttrAtkVary, agAttrAtk},
		avoidHP:     true,
	},
	10000201: { // 超武装.零四：1210(4)+1208(2) 128 极速输出
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
	},
	10040011: { // 鹿目圆：1216(6) 六反应引擎 半肉高双暴（SlowBuild 非速度鞋）
		suit4:       1216,
		suit2:       1216,
		slotSuits:   makeSuitLayout2Plus2Plus2(1216, 1216, 1216),
		slotMain:    [7]int32{4: agAttrAtkVary, 5: agAttrCmul, 6: agAttrHPVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrHPVary, agAttrDefVary, agAttrAtk, agAttrHP, agAttrDef},
	},
	10000217: { // 至暗骑士.维多利亚：1210(4)+1216(2) 高速纯肉高命中
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000090: { // 苍蓝明星.希里乌斯：1210(4)+1218(2) 满速输出穿透
		suit4:       1210,
		suit2:       1218,
		slotSuits:   makeSuitLayout4Plus2(1210, 1218),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
	},
	10000068: { // 王牌骑士.杰西：1205(4)+1208(2) 沉底高抗纯肉禁暴
		suit4:       1205,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1205, 1208),
		slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrHPVary, agAttrRes, agAttrDefVary, agAttrHP, agAttrDef, agAttrAcc, agAttrAtkVary},
		noCrit:      true,
	},

	// === 综合 T0 / 核心 RTA A ===
	10000004: { // 因子妮欧：1210(4)+1208(2)
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrHPVary, agAttrAtk, agAttrDefVary},
	},
	10000215: { // 因子蕾拉：1212(4)+1208(2) 吸血续航反击核
		suit4:       1212,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1212, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrSpd, agAttrHPVary, agAttrAtk, agAttrDefVary},
	},
	10000197: { // 因子米尔维斯：1210(4)+1208(2) 禁暴高速高攻（ATK >= 5,185 满 R5 上限）+ 生防
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary, agAttrRes, agAttrDef, agAttrHP},
		noCrit:      true,
	},
	10040022: { // 短剑：1210(4)+1208(2) 满速闪避反击核心破坏
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrHPVary, agAttrAtk, agAttrDefVary},
	},
	10000216: { // 灼灼明星.希里乌斯：1212(4)+1208(2) 必定闪避吸血反击
		suit4:       1212,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1212, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrSpd, agAttrHPVary, agAttrAtk, agAttrDefVary},
	},
	10000062: { // 白薇骑士.伊莎贝尔：1210(4)+1216(2) 满速纯肉高命中
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000120: { // 鸢尾眷属.克拉丽丝：1210(4)+1216(2) 满速纯肉
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrHPVary},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP, agAttrDef, agAttrAcc},
	},
	10000190: { // 超武装.凯蒂：1212(4)+1208(2) 半肉闪避反击
		suit4:       1212,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1212, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrHPVary, agAttrSpd, agAttrDefVary, agAttrAtk},
	},
	10000002: { // 超武装.蕾拉：1210(4)+1208(2) 满速高甲特攻+核心破坏
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
	},
	10000081: { // 四天刃.神乐：1210(4)+1208(2) 高速高抗纯肉奶
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000130: { // 镰之魔法少女.乌娜：1210(4)+1216(2) 高速极限生命禁暴
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrHPVary},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrHPVary, agAttrSpd, agAttrHP, agAttrDefVary, agAttrRes, agAttrDef, agAttrAtkVary},
		noCrit:      true,
	},
	10000042: { // 天青之翼.洛贝莉亚：1210(4)+1216(2) 高速纯肉高命中
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000112: { // 迷途红刃.篝：1210(4)+1216(2) 126 满速高命中启动器
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000046: { // 三天刃.修罗（大修罗）：1212(4)+1216(2) 生命半肉输出
		suit4:       1212,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1212, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrHPVary},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrHPVary, agAttrCrit, agAttrCmul, agAttrSpd, agAttrHP, agAttrDefVary, agAttrRes},
	},
	10000053: { // 辉煌孔雀.帕芙妮丝：1210(4)+1208(2) 满速高命中
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrAtkVary, agAttrHP},
	},
	10000070: { // 黑月骑士.维多利亚：1216(4)+1208(2) 沉底半肉双体主C（SlowBuild）
		suit4:       1216,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1216, 1208),
		slotMain:    [7]int32{4: agAttrAtkVary, 5: agAttrCmul, 6: agAttrHPVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrHPVary, agAttrDefVary, agAttrAtk, agAttrHP},
	},
	10000097: { // 猎影追锋.尤伊：1211(4)+1218(2) 高暴伤穿透后手反制刺客
		suit4:       1211,
		suit2:       1218,
		slotSuits:   makeSuitLayout4Plus2(1211, 1218),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrSpd, agAttrAtk, agAttrHPVary, agAttrDefVary},
	},
	10000013: { // 秘刺.幻影：1210(4)+1208(2) 高速输出 + R4 全队 +12 速
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
	},
	10000192: { // 超武装.格蕾丝：1210(4)+1216(2) 高速高抗纯肉
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000008: { // 超武装.菲蒂：1210(4)+1208(2) 护盾特攻高速输出
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary},
	},
	10000222: { // 世隙观者.狸鞠：1210(4)+1216(2) 高速高命中时序封锁
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000220: { // 僧娑洛.苏利尔：1210(4)+1216(2) 高速高抗保人不屈
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrCrit, agAttrAtkVary, agAttrHP},
	},
	10000221: { // 千织银梭.纱卡布拉：1210(4)+1208(2) 半肉高攻输出
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrHPVary, agAttrDefVary, agAttrAtk},
	},
	10040012: { // 影之烈焰.晓美焰（大）：1210(4)+1216(2) 满速纯肉高命中
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10040016: { // 赤红之枪.佐仓杏子：1216(4)+1208(2) 沉底纯肉分摊保护（SlowBuild）
		suit4:       1216,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1216, 1208),
		slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrDefVary, 6: agAttrHPVary},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP, agAttrDef, agAttrAcc},
	},
	10040023: { // 猎刃：1210(4)+1216(2) 高速控场半肉
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrCrit, agAttrAtkVary},
	},
	10040001: { // 莱莎琳.斯托特：1212(4)+1208(2) 1号位分摊反击半肉输出
		suit4:       1212,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1212, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrHPVary},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrHPVary, agAttrAtkVary, agAttrDefVary, agAttrSpd, agAttrAcc},
	},
	10000218: { // 程青烟：1210(4)+1216(2) 高速高抗纯肉
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000129: { // 可琳姆：1210(4)+1216(2) 高速高抗纯肉
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000138: { // 异旅苍响.缘：1211(4)+1208(2) 底速高命中高双暴（SlowBuild，绝不堆速度）
		suit4:       1211,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1211, 1208),
		slotMain:    [7]int32{4: agAttrAtkVary, 5: agAttrCmul, 6: agAttrAcc},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAcc, agAttrAtkVary, agAttrAtk, agAttrHPVary, agAttrDefVary},
	},
	10000126: { // 副会长.今井：1210(4)+1216(2) 126 满速核爆启动器
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrHPVary},
	},
	10000115: { // 阿黛拉：1210(4)+1216(2) 126 满速高命中双连控
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000139: { // 玉藻前：1210(4)+1216(2) 满速纯肉高命中
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef, agAttrRes},
	},
	10000075: { // 普通北斗：1210(4)+1216(2) 127 满速命中输出
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAcc},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrCrit, agAttrCmul, agAttrAcc, agAttrAtkVary, agAttrAtk},
	},
	10000060: { // 零天刃.出云：1216(6) 六反应引擎高速输出（闪避杀手）
		suit4:       1216,
		suit2:       1216,
		slotSuits:   makeSuitLayout2Plus2Plus2(1216, 1216, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrHPVary, agAttrAtk, agAttrDefVary},
	},
	10000178: { // 娜娜因：1210(4)+1216(2) 高速高抗援护坦
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrHPVary, agAttrRes, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000108: { // 节制.阿尔玛：1210(4)+1216(2) 高速高抗群复活奶
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000170: { // 藤紫骑士.葛里欣：1210(4)+1208(2) 高速高抗群无敌神奶
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000100: { // 希琳：1210(4)+1216(2) 高速高抗纯肉奶
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrHPVary, agAttrRes, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000101: { // 蕾薇希雅：1210(4)+1216(2) 高速高抗复活无敌奶
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000033: { // 梅瑞狄斯：1210(4)+1218(2) 骚扰延 CD
		suit4:       1210,
		suit2:       1218,
		slotSuits:   makeSuitLayout4Plus2(1210, 1218),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP},
	},
	10000185: { // 因子孔雀：1210(4)+1205(2) 高速高抗群清减伤奶
		suit4:       1210,
		suit2:       1205,
		slotSuits:   makeSuitLayout4Plus2(1210, 1205),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000168: { // 锋芒澄心.刘星瑶：1210(4)+1216(2) 高速高命中冰控
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrAcc},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrAcc, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},

	// === 专项对策 & 其余关键卡 ===
	10040014: { // 巴麻美：1211(4)+1208(2) 攻差群体百穿核
		suit4:       1211,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1211, 1208),
		slotMain:    [7]int32{4: agAttrAtkVary, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrAtk, agAttrSpd, agAttrHPVary},
	},
	10000162: { // 拉莉丝：1216(4)+1208(2) 沉底纯肉复归禁止对策（SlowBuild）
		suit4:       1216,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1216, 1208),
		slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP, agAttrDef, agAttrAcc},
	},
	10000158: { // 娅格林：1211(4)+1208(2) 锁血杀手半肉输出
		suit4:       1211,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1211, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrAtkVary, agAttrHPVary, agAttrSpd, agAttrAtk},
	},
	10000109: { // 戴安娜：1216(6) 六反应纯肉高血反追击盾奶（SlowBuild）
		suit4:       1216,
		suit2:       1216,
		slotSuits:   makeSuitLayout2Plus2Plus2(1216, 1216, 1216),
		slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrHPVary, agAttrDefVary, agAttrRes, agAttrHP, agAttrDef},
	},
	10000156: { // 辉锑骑士.普莉希亚：1210(4)+1208(2) 高速高抗反群穿坦
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrHPVary, 6: agAttrRes},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrSpd, agAttrRes, agAttrHPVary, agAttrDefVary, agAttrHP, agAttrDef},
	},
	10000155: { // 柴油王.库努特：1212(4)+1218(2) 必暴反击半肉（0% 暴击率 + 高爆伤生防）
		suit4:       1212,
		suit2:       1218,
		slotSuits:   makeSuitLayout4Plus2(1212, 1218),
		slotMain:    [7]int32{4: agAttrHPVary, 5: agAttrCmul, 6: agAttrHPVary},
		slot4Alt:    agAttrHPVary,
		subPriority: []int32{agAttrCmul, agAttrHPVary, agAttrDefVary, agAttrAtkVary, agAttrHP, agAttrDef, agAttrAtk},
		noCritRate:  true,
	},
	10000143: { // 卡尔米亚：1210(4)+1208(2) 禁暴高攻防
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrAtkVary, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrAtkVary, agAttrAtk, agAttrDefVary, agAttrHPVary, agAttrAcc},
		noCrit:      true,
	},
	10040051: { // 紫灵心：1210(4)+1208(2) 禁暴高速高攻电击引爆
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrAtkVary, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrSpd, agAttrAtkVary, agAttrAtk, agAttrAcc, agAttrHPVary, agAttrDefVary},
		noCrit:      true,
	},
	10000219: { // 夜烬骑士.普莉希亚：1216(4)+1202(2) 防御护盾保护
		suit4:       1216,
		suit2:       1202,
		slotSuits:   makeSuitLayout4Plus2(1216, 1202),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrDefVary, 6: agAttrDefVary},
		slot4Alt:    agAttrDefVary,
		subPriority: []int32{agAttrDefVary, agAttrHPVary, agAttrSpd, agAttrDef, agAttrRes, agAttrHP},
	},
	10000003: { // 重装兔.梅尔：1210(4)+1208(2) 群追输出
		suit4:       1210,
		suit2:       1208,
		slotSuits:   makeSuitLayout4Plus2(1210, 1208),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrAtk, agAttrHPVary},
	},
	10000193: { // SP 克拉丽丝：1210(4)+1216(2) 满速弱化穿甲核
		suit4:       1210,
		suit2:       1216,
		slotSuits:   makeSuitLayout4Plus2(1210, 1216),
		slotMain:    [7]int32{4: agAttrSpd, 5: agAttrCmul, 6: agAttrAtkVary},
		slot4Alt:    agAttrAtkVary,
		subPriority: []int32{agAttrCrit, agAttrCmul, agAttrSpd, agAttrAtkVary, agAttrAcc, agAttrHPVary},
	},
}

// botApexEquipRecipeFor 生成 Apex 档位的合法装备配方，并强制执行禁暴/必暴/控血三道硬守卫。
func botApexEquipRecipeFor(arch RTABotBuildArchetype, agCfg *config.ArmorGirlConfig) rtaBotEquipRecipe {
	var recipe rtaBotEquipRecipe
	if agCfg != nil {
		if override, ok := rtaBotApexHeroRecipes[agCfg.ID]; ok {
			recipe = override
			recipe.subPriority = append([]int32(nil), override.subPriority...)
		} else {
			recipe = botEquipRecipeFor(arch, agCfg)
			recipe.slotSuits = makeSuitLayout4Plus2(recipe.suit4, recipe.suit2)
		}
	} else {
		recipe = botEquipRecipeFor(arch, nil)
		recipe.slotSuits = makeSuitLayout4Plus2(recipe.suit4, recipe.suit2)
	}

	if agCfg == nil {
		return recipe
	}
	return applyBotApexRecipeHardGuards(recipe, agCfg)
}

func applyBotApexRecipeHardGuards(recipe rtaBotEquipRecipe, agCfg *config.ArmorGirlConfig) rtaBotEquipRecipe {
	if agCfg == nil {
		return recipe
	}

	if isRTABotApexNoCritHero(agCfg.ID) {
		recipe.noCrit = true
	}
	if isRTABotApexGuaranteedCritHero(agCfg.ID) {
		recipe.noCritRate = true
	}
	if agCfg.ID == rtaBotApexHPCeilingHero {
		recipe.avoidHP = true
	}

	// 硬守卫 1：禁暴战姬（8 名）严禁 1203/1211 套装与 crit/cMul 主副词条。
	if recipe.noCrit {
		for s := int32(1); s <= 6; s++ {
			sid := recipe.suitForSlot(s)
			if sid == 1211 {
				recipe.slotSuits[s] = 1209
			} else if sid == 1203 {
				recipe.slotSuits[s] = 1208
			}
		}
		if recipe.suit4 == 1211 {
			recipe.suit4 = 1209
		}
		if recipe.suit2 == 1203 {
			recipe.suit2 = 1208
		}
		for s := 4; s <= 6; s++ {
			if recipe.slotMain[s] == agAttrCrit || recipe.slotMain[s] == agAttrCmul {
				if agCfg.Career == 3 || agCfg.Career == 5 {
					recipe.slotMain[s] = agAttrHPVary
				} else {
					recipe.slotMain[s] = agAttrAtkVary
				}
			}
		}
		if recipe.slot4Alt == agAttrCrit || recipe.slot4Alt == agAttrCmul {
			recipe.slot4Alt = agAttrAtkVary
		}
		filtered := make([]int32, 0, len(recipe.subPriority))
		for _, e := range recipe.subPriority {
			if e != agAttrCrit && e != agAttrCmul {
				filtered = append(filtered, e)
			}
		}
		recipe.subPriority = filtered
	}

	// 硬守卫 2：必暴战姬（10000191 / 10000155）严禁 1203 暴击套与 crit 暴击率主副词条，保留 cMul 暴伤。
	if recipe.noCritRate {
		for s := int32(1); s <= 6; s++ {
			if recipe.suitForSlot(s) == 1203 {
				recipe.slotSuits[s] = 1216
			}
		}
		if recipe.suit2 == 1203 {
			recipe.suit2 = 1216
		}
		for s := 4; s <= 6; s++ {
			if recipe.slotMain[s] == agAttrCrit {
				if s == 5 {
					recipe.slotMain[s] = agAttrCmul
				} else {
					recipe.slotMain[s] = agAttrAtkVary
				}
			}
		}
		if recipe.slot4Alt == agAttrCrit {
			recipe.slot4Alt = agAttrAtkVary
		}
		filtered := make([]int32, 0, len(recipe.subPriority))
		for _, e := range recipe.subPriority {
			if e != agAttrCrit {
				filtered = append(filtered, e)
			}
		}
		recipe.subPriority = filtered
	}

	// 硬守卫 3：10000198 超武装希尔维娅严禁 1201 生命套与 HP/HP% 随机主词条/副词条，确保 HP <= 19,500。
	if recipe.avoidHP {
		for s := int32(1); s <= 6; s++ {
			if recipe.suitForSlot(s) == 1201 {
				recipe.slotSuits[s] = 1202
			}
		}
		if recipe.suit2 == 1201 {
			recipe.suit2 = 1202
		}
		for s := 4; s <= 6; s++ {
			if recipe.slotMain[s] == agAttrHPVary || recipe.slotMain[s] == agAttrHP {
				recipe.slotMain[s] = agAttrDefVary
			}
		}
		if recipe.slot4Alt == agAttrHPVary || recipe.slot4Alt == agAttrHP {
			recipe.slot4Alt = agAttrDefVary
		}
		filtered := make([]int32, 0, len(recipe.subPriority))
		for _, e := range recipe.subPriority {
			if e != agAttrHPVary && e != agAttrHP {
				filtered = append(filtered, e)
			}
		}
		recipe.subPriority = filtered
	}

	return recipe
}

// rtaBotApexHeroOathCodes 映射顶级 Apex 非联动战姬的 PDF 推荐誓约涟漪词条号（01..36，按优先级降序）。
// 仅用于 OathOpen==1 且 HasOathLevels(id) 的 151 名非联动战姬；21 名 1004xxxx 联动战姬绝不生效。
var rtaBotApexHeroOathCodes = map[int32][]int32{
	// 01强击 02坚韧 03抵御 04校准 05稳固 06暴击 07重创 08格挡 09捍卫 16回击 17援护
	// 18精准 19血战 20酣战 21顺势 23据守 25锐利 26横扫 28必杀 31势如破竹 32攻回 33受回 34增益反击 36背水
	10000191: {20, 7, 18, 25, 32}, // 因子北斗：酣战/重创/精准
	10000198: {9, 8, 7, 3, 18},    // 超武装希尔维娅：捍卫/格挡/重创（严禁 02 坚韧）
	10000201: {20, 26, 7, 21, 18}, // 超武装零四：酣战/横扫/重创
	10000217: {18, 4, 32, 9, 8},   // 至暗维多利亚：精准/校准/攻击回旋
	10000090: {20, 25, 7, 21, 32}, // 苍蓝希里乌斯：酣战/锐利/重创
	10000068: {9, 8, 33, 5, 36},   // 王牌骑士杰西：捍卫/格挡/受击回旋（禁暴）
	10000004: {20, 26, 7, 25, 21}, // 因子妮欧：酣战/横扫/重创
	10000215: {16, 33, 34, 32, 7}, // 因子蕾拉：回击/受击回旋/增益反击
	10000197: {9, 8, 1, 33, 32},   // 因子米尔维斯：捍卫/格挡/强击（吃满 ATK>=5185，禁暴）
	10000216: {20, 25, 32, 7, 21}, // 灼灼希里乌斯：酣战/锐利/攻击回旋
	10000062: {18, 4, 32, 9, 8},   // 白薇伊莎贝尔：精准/校准/攻击回旋
	10000120: {9, 8, 33, 5, 2},    // 克拉丽丝：捍卫/格挡/受击回旋
	10000190: {16, 34, 19, 36, 7}, // 超武装凯蒂：回击/增益反击/血战
	10000002: {20, 25, 7, 21, 32}, // 超武装蕾拉：酣战/锐利/重创
	10000081: {9, 8, 5, 33, 2},    // 神乐：捍卫/格挡/稳固状态
	10000130: {2, 9, 8, 28, 33},   // 乌娜：坚韧/捍卫/格挡（禁暴）
	10000042: {18, 4, 32, 9, 8},   // 洛贝莉亚：精准/校准/攻击回旋
	10000112: {18, 4, 32, 9, 8},   // 篝：精准/校准/攻击回旋
	10000046: {2, 9, 19, 8, 7},    // 大修罗：坚韧/捍卫/血战
	10000053: {18, 4, 32, 26, 9},  // 辉煌孔雀帕芙妮丝：精准/校准/攻击回旋
	10000070: {20, 25, 7, 21, 32}, // 黑月维多利亚：酣战/锐利/重创
	10000097: {25, 21, 7, 20, 32}, // 尤伊：锐利/顺势/重创
	10000013: {20, 26, 31, 7, 17}, // 幻影：酣战/横扫/势如破竹
	10000063: {9, 8, 33, 5, 2},    // 爱丽丝：捍卫/格挡/受击回旋
	10000192: {9, 8, 5, 33, 2},    // 超武装格蕾丝：捍卫/格挡/稳固状态
	10000008: {20, 25, 7, 21, 32}, // 超武装菲蒂：酣战/锐利/重创
	10000222: {18, 4, 32, 9, 8},   // 狸鞠：精准/校准/攻击回旋
	10000220: {18, 32, 33, 9, 8},  // 僧娑洛苏利尔：精准/攻击回旋/受击回旋
	10000221: {19, 26, 7, 21, 1},  // 纱卡布拉：血战/横扫/重创
	10000218: {9, 8, 32, 5, 33},   // 程青烟：捍卫/格挡/攻击回旋
	10000129: {9, 8, 33, 5, 2},    // 可琳姆：捍卫/格挡/受击回旋
	10000138: {4, 18, 26, 7, 32},  // 缘：校准/精准/横扫
	10000126: {18, 4, 32, 20, 7},  // 今井：精准/校准/攻击回旋
	10000115: {18, 4, 32, 9, 8},   // 阿黛拉：精准/校准/攻击回旋
	10000139: {18, 4, 32, 9, 8},   // 玉藻前：精准/校准/攻击回旋
	10000075: {18, 4, 32, 20, 7},  // 普通北斗：精准/校准/攻击回旋
	10000060: {25, 19, 21, 7, 28}, // 出云：锐利/血战/顺势
	10000178: {8, 9, 33, 5, 2},    // 娜娜因：格挡/捍卫/受击回旋
	10000108: {8, 9, 5, 33, 2},    // 阿尔玛：格挡/捍卫/稳固状态
	10000170: {8, 9, 33, 5, 2},    // 葛里欣：格挡/捍卫/受击回旋
	10000100: {8, 9, 5, 33, 2},    // 希琳：格挡/捍卫/稳固状态
	10000101: {8, 9, 5, 33, 2},    // 蕾薇希雅：格挡/捍卫/稳固状态
	10000033: {18, 4, 32, 19, 33}, // 梅瑞狄斯：精准/校准/攻击回旋
	10000185: {9, 8, 5, 33, 2},    // 因子孔雀：捍卫/格挡/稳固状态
	10000168: {18, 4, 32, 9, 8},   // 锋芒澄心刘星瑶：精准/校准/攻击回旋
	10000162: {9, 8, 2, 5, 33},    // 拉莉丝：捍卫/格挡/坚韧
	10000158: {19, 25, 7, 28, 1},  // 娅格林：血战/锐利/重创
	10000109: {9, 8, 2, 5, 33},    // 戴安娜：捍卫/格挡/坚韧
	10000156: {9, 8, 5, 33, 2},    // 辉锑普莉希亚：捍卫/格挡/稳固状态
	10000183: {9, 8, 2, 33, 5},    // 洛蕾尔：捍卫/格挡/坚韧
	10000143: {1, 28, 18, 20, 32}, // 卡尔米亚：强击/必杀精通/精准（禁暴）
	10000147: {1, 28, 18, 20, 32}, // 谢珀特：强击/必杀精通/精准（禁暴）
	10000167: {4, 1, 32, 18, 9},   // 钢骨忠魂刘星瑶：校准/强击/攻击回旋（禁暴）
	10000155: {7, 16, 36, 19, 9},  // 库努特：重创/回击/背水一战（必暴）
	10000193: {20, 7, 18, 26, 32}, // SP克拉丽丝：酣战/重创/精准
	10000219: {9, 8, 3, 33, 2},    // 夜烬普莉希亚：捍卫/格挡/抵御
	10000003: {20, 26, 7, 31, 1},  // 重装兔梅尔：酣战/横扫/重创
	10000043: {20, 26, 7, 31, 1},  // 风魔忍：酣战/横扫/重创
}

// rtaBotApexArchOathCodes 为其余非联动战姬提供按流派匹配的 Lv10 誓约洗练词条兜底。
var rtaBotApexArchOathCodes = map[RTABotBuildArchetype][]int32{
	RTABotArchetypeSpeedOpener:      {4, 32, 2, 9, 8},
	RTABotArchetypeDebuffOpener:     {18, 4, 32, 9, 8},
	RTABotArchetypeSpeedBurstDPS:    {20, 7, 28, 1, 18},
	RTABotArchetypeCritCycleSupport: {1, 7, 32, 20, 18},
	RTABotArchetypeDebuffCleave:     {20, 7, 26, 1, 4},
	RTABotArchetypeNoCritAtkDoT:     {1, 4, 28, 18, 32},
	RTABotArchetypeLifestealCarry:   {19, 7, 25, 1, 9},
	RTABotArchetypeCounterBruiser:   {16, 9, 8, 34, 2},
	RTABotArchetypeHPBruiser:        {2, 9, 8, 33, 23},
	RTABotArchetypeDefTank:          {9, 8, 33, 3, 5},
	RTABotArchetypeSpeedHealer:      {5, 9, 33, 8, 2},
	RTABotArchetypeAtkHealer:        {1, 9, 8, 33, 5},
}

var rtaBotApexUniversalOathCodes = []int32{9, 8, 33, 32, 23, 18, 5, 1, 3}

// buildBotOath 为 Apex 战姬构造合法的 Lv10 誓约与 3 条互斥 Lv10 誓约洗练词条。
// 严格门控：FavorOathEnabled() && agCfg.OathOpen==1 && fm.HasOathLevels(agCfg.ID)。
// 所有 21 名 1004xxxx 联动战姬严格返回 (0, 0, nil)。
func buildBotOath(
	cfg *config.ConfigManager,
	agCfg *config.ArmorGirlConfig,
	arch RTABotBuildArchetype,
	recipe rtaBotEquipRecipe,
) (favorTime int64, favorability int32, remould []*model.FavorProp) {
	if cfg == nil || agCfg == nil || !cfg.FavorOathEnabled() || agCfg.OathOpen != 1 {
		return 0, 0, nil
	}
	fm := config.GetFavorManager()
	if fm == nil || !fm.HasOathLevels(agCfg.ID) {
		return 0, 0, nil
	}

	oathCfg := fm.GetOathLevel(agCfg.ID, rtaBotApexOathMaxLevel)
	if oathCfg == nil {
		list := fm.GetOathLevelList(agCfg.ID)
		if len(list) == 0 {
			return 0, 0, nil
		}
		oathCfg = list[len(list)-1]
	}
	if oathCfg == nil || oathCfg.Value <= 0 {
		return 0, 0, nil
	}

	slotCount := int(oathCfg.OathRippleNum)
	if slotCount <= 0 {
		slotCount = 3
	}
	if slotCount > 3 {
		slotCount = 3
	}

	pools := [3]int32{agCfg.OathSkillpool1, agCfg.OathSkillpool2, agCfg.OathSkillpool3}
	defaultPools := [3]int32{2001, 2002, 2003}
	for i := 0; i < 3; i++ {
		if pools[i] <= 0 {
			pools[i] = defaultPools[i]
		}
	}

	candidates := make([]int32, 0, 16)
	candidates = append(candidates, rtaBotApexHeroOathCodes[agCfg.ID]...)
	candidates = append(candidates, rtaBotApexArchOathCodes[arch]...)
	candidates = append(candidates, rtaBotApexUniversalOathCodes...)

	isForbiddenCode := func(code int32) bool {
		if code <= 0 || code > 99 {
			return true
		}
		if recipe.noCrit && (code == rtaBotApexRippleCodeCrit || code == rtaBotApexRippleCodeCmul) {
			return true
		}
		if recipe.noCritRate && code == rtaBotApexRippleCodeCrit {
			return true
		}
		if recipe.avoidHP && code == rtaBotApexRippleCodeHP {
			return true
		}
		return false
	}

	chosen := make([]int32, 0, slotCount)
	usedCodes := make(map[int32]bool, slotCount)
	usedGroups := make(map[int32]bool, slotCount)

	for slot := 0; slot < slotCount; slot++ {
		pool := pools[slot]
		for _, code := range candidates {
			if usedCodes[code] || isForbiddenCode(code) {
				continue
			}
			tid := pool*10000 + code*100 + rtaBotApexOathRippleLv
			lvCfg := fm.GetRippleLevel(tid)
			if lvCfg == nil || lvCfg.Level != rtaBotApexOathRippleLv || lvCfg.LevelWeight <= 0 {
				continue
			}
			// 复核 OathAdvance，双保险防止禁暴/必暴/控血规则被绕过。
			if recipe.noCrit && (lvCfg.OathAdvance == "crit" || lvCfg.OathAdvance == "cMul") {
				continue
			}
			if recipe.noCritRate && lvCfg.OathAdvance == "crit" {
				continue
			}
			if recipe.avoidHP && lvCfg.OathAdvance == "hpVary" {
				continue
			}
			if usedGroups[lvCfg.Group] {
				continue
			}
			usedCodes[code] = true
			usedGroups[lvCfg.Group] = true
			chosen = append(chosen, tid)
			break
		}
	}

	if len(chosen) == 0 {
		return 1, oathCfg.Value, nil
	}
	locks := make([]bool, len(chosen))
	return 1, oathCfg.Value, []*model.FavorProp{
		{
			Index:   0,
			TableID: chosen,
			IsLock:  locks,
		},
	}
}

// rtaBotApexSuperCatByHero 为全部顶级 Apex 战姬指定职业合法的 BiS Q5 满级超级猫球序列。
// 运行时仍严格经 scbCfg.Limit == 0 || scbCfg.Limit == agCfg.Career 校验并逐级回落。
var rtaBotApexSuperCatByHero = map[int32][]int32{
	// RTA S 级
	10000191: {51300017, 51300051, 51300038, 51300044}, // 因子北斗（战术4：高命中+破闪避）
	10000198: {51300020, 51300016, 51300041, 51300026}, // 超武装希尔维娅（均衡2：首回30%减伤）
	10000201: {51300032, 51300031, 51300052},           // 超武装零四（强袭1：幻影球）
	10040011: {51300020, 51300032, 51300031},           // 鹿目圆（强袭1：首回30%减伤）
	10000217: {51300016, 51300026, 51300020, 51300047}, // 至暗维多利亚（均衡2：反非攻拉条/抗暴）
	10000090: {51300032, 51300031, 51300013},           // 苍蓝希里乌斯（强袭1：幻影球）
	10000068: {51300036, 51300050, 51300014, 51300026}, // 王牌骑士杰西（防御3：分摊减穿球）

	// T0 / RTA A / 专项对策
	10000004: {51300032, 51300031, 51300020},           // 因子妮欧（强袭1：幻影球）
	10000215: {51300020, 51300016, 51300041, 51300053}, // 因子蕾拉（均衡2：首回30%减伤）
	10000197: {51300026, 51300063, 51300059},           // 因子米尔维斯（维修5：抗暴缓和球）
	10040022: {51300033, 51300032, 51300031},           // 短剑（强袭1：凯蒂闪避反击球）
	10000216: {51300033, 51300032, 51300031},           // 灼灼希里乌斯（强袭1：凯蒂闪避反击球）
	10000062: {51300051, 51300017, 51300061},           // 白薇伊莎贝尔（战术4：群攻退条球）
	10000120: {51300038, 51300055, 51300026},           // 克拉丽丝（战术4）
	10000190: {51300033, 51300049, 51300020},           // 超武装凯蒂（强袭1：凯蒂球）
	10000002: {51300032, 51300031, 51300052},           // 超武装蕾拉（强袭1：幻影球）
	10000081: {51300063, 51300026, 51300059},           // 四天刃神乐（维修5：非攻群清奶球）
	10000130: {51300020, 51300026, 51300016, 51300041}, // 乌娜（均衡2：减伤/抗暴）
	10000042: {51300017, 51300051, 51300061},           // 洛贝莉亚（战术4：高命中球）
	10000112: {51300017, 51300051, 51300061},           // 篝（战术4：高命中球）
	10000046: {51300020, 51300049, 51300026},           // 大修罗（强袭1）
	10000053: {51300017, 51300042, 51300051},           // 辉煌孔雀帕芙妮丝（战术4）
	10000070: {51300037, 51300032, 51300020},           // 黑月维多利亚（强袭1：出云球）
	10000097: {51300031, 51300032, 51300013},           // 尤伊（强袭1：幽灵球）
	10000013: {51300052, 51300032, 51300031},           // 幻影（强袭1）
	10000063: {51300038, 51300055, 51300026},           // 爱丽丝（战术4）
	10000192: {51300014, 51300036, 51300050, 51300026}, // 超武装格蕾丝（防御3：开场盾免球）
	10000008: {51300032, 51300031, 51300052},           // 超武装菲蒂（强袭1：幻影球）
	10000222: {51300017, 51300051, 51300061},           // 狸鞠（战术4：高命中球）
	10000220: {51300026, 51300020, 51300031},           // 僧娑洛苏利尔（强袭1：抗暴缓和球）
	10000221: {51300051, 51300020, 51300044},           // 纱卡布拉（战术4）
	10040012: {51300017, 51300051, 51300061},           // 晓美焰（战术4：高命中球）
	10040016: {51300036, 51300014, 51300050, 51300026}, // 佐仓杏子（防御3：分摊/开场盾免）
	10040023: {51300017, 51300051, 51300061},           // 猎刃（战术4）
	10040001: {51300020, 51300058, 51300049},           // 莱莎（强袭1）
	10000218: {51300063, 51300026, 51300059},           // 程青烟（维修5：非攻群清奶球）
	10000129: {51300063, 51300026, 51300059},           // 可琳姆（维修5）
	10000138: {51300016, 51300047, 51300020, 51300041}, // 缘（均衡2：反非攻自推/减伤）
	10000126: {51300032, 51300052, 51300031},           // 今井（强袭1）
	10000115: {51300017, 51300051, 51300061},           // 阿黛拉（战术4）
	10000139: {51300017, 51300051, 51300061},           // 玉藻前（战术4）
	10000075: {51300032, 51300031, 51300029},           // 普通北斗（强袭1）
	10000060: {51300037, 51300032, 51300020},           // 出云（强袭1：出云球）
	10000178: {51300014, 51300036, 51300050},           // 娜娜因（防御3：开场盾免球）
	10000108: {51300026, 51300063, 51300059},           // 阿尔玛（维修5：抗暴缓和球）
	10000170: {51300026, 51300063, 51300059},           // 葛里欣（维修5：抗暴缓和球）
	10000100: {51300063, 51300026, 51300059},           // 希琳（维修5：非攻群清奶球）
	10000101: {51300026, 51300063, 51300059},           // 蕾薇希雅（维修5：抗暴缓和球）
	10000033: {51300017, 51300051, 51300061},           // 梅瑞狄斯（战术4）
	10000185: {51300063, 51300026, 51300059},           // 因子孔雀（维修5：非攻群清奶球）
	10000168: {51300017, 51300051, 51300061},           // 锋芒澄心刘星瑶（战术4）
	10040014: {51300052, 51300031, 51300032},           // 巴麻美（强袭1）
	10000162: {51300026, 51300020, 51300017},           // 拉莉丝（战术4：抗暴减伤保活）
	10000158: {51300032, 51300049, 51300020},           // 娅格林（强袭1）
	10000109: {51300026, 51300063, 51300059},           // 戴安娜（维修5：抗暴缓和球）
	10000156: {51300036, 51300014, 51300050},           // 辉锑普莉希亚（防御3）
	10000183: {51300014, 51300036, 51300015},           // 洛蕾尔（防御3：开场盾免球）
	10000143: {51300062, 51300020, 51300031},           // 卡尔米亚（强袭1）
	10000043: {51300032, 51300052, 51300031},           // 风魔忍（强袭1）
	10000155: {51300058, 51300049, 51300020},           // 库努特（强袭1：反击球）
	10000193: {51300016, 51300041, 51300020},           // SP克拉丽丝（均衡2）
	10000219: {51300026, 51300020, 51300016},           // 夜烬普莉希亚（均衡2）
	10000003: {51300052, 51300032, 51300031},           // 重装兔梅尔（强袭1）
}

// buildBotSuperCatBallApex 按单卡 BiS -> 流派 -> 职业 -> 通用顺序挑选 5★ Lv30 Q5 合法猫球。
func buildBotSuperCatBallApex(agGUID int32, agCfg *config.ArmorGirlConfig, arch RTABotBuildArchetype, instanceID int32) *model.SuperCatBall {
	if agCfg == nil {
		return nil
	}
	scm := config.GetSuperCatManager()
	if scm == nil {
		return nil
	}
	if ids := rtaBotApexSuperCatByHero[agCfg.ID]; len(ids) > 0 {
		for _, tableID := range ids {
			scbCfg, ok := scm.GetSuperCatBallConfig(tableID)
			if !ok || scbCfg == nil || scbCfg.Quality != 5 {
				continue
			}
			if scbCfg.Limit != 0 && scbCfg.Limit != agCfg.Career {
				continue
			}
			return &model.SuperCatBall{
				ID:       instanceID,
				TableID:  tableID,
				AgID:     agGUID,
				Enhanced: rtaBotSuperCatEnhanced,
				Time:     1,
				Lock:     true,
				Star:     rtaBotSuperCatStar,
			}
		}
	}
	return buildBotSuperCatBall(agGUID, agCfg, arch, instanceID)
}

// computeBotUnitCritWithoutSubAttrs 使用生产管线 buildArmorGirlAttrs 计算该战姬
// 在不含装备副词条时的准确面板暴击率（含基础+觉醒+军衔+技能+专武+套装1203+誓约+6件主词条）。
func computeBotUnitCritWithoutSubAttrs(
	cfg *config.ConfigManager,
	botUID int32,
	meta rtaBotUnitMeta,
	recipe rtaBotEquipRecipe,
	slotMainEnums [7]int32,
	slotMainVals [7]int32,
	favorTime int64,
	favorability int32,
	favorRemould []*model.FavorProp,
) int32 {
	if cfg == nil || meta.agCfg == nil {
		return 0
	}
	ag := &model.ArmorGirl{
		GUID:              meta.guid,
		PlayerUID:         botUID,
		TableID:           meta.tableID,
		Star:              meta.star,
		Level:             meta.level,
		AwakeLevel:        meta.awakeLevel,
		Rank:              meta.rank,
		FavorTime:         favorTime,
		Favorability:      favorability,
		FavorRemouldAttrs: favorRemould,
	}
	worn := make([]int32, 0, 6)
	dummyEquips := make([]*model.PlayerEquip, 0, 6)
	for slot := int32(1); slot <= 6; slot++ {
		sid := recipe.suitForSlot(slot)
		tableID, _ := resolveBotEquipTableID(cfg, sid, slot)
		if tableID <= 0 {
			continue
		}
		eqID := int32(200 + slot)
		worn = append(worn, eqID)
		mEnum := slotMainEnums[slot]
		mVal := slotMainVals[slot]
		if mEnum <= 0 || mVal <= 0 {
			mEnum = agAttrAtk
			mVal = 1
		}
		dummyEquips = append(dummyEquips, &model.PlayerEquip{
			ID:        eqID,
			TableID:   tableID,
			SuitID:    sid,
			MainAttrs: &model.EquipSubAttr{PropEnum: mEnum, Intensify: 5, Value: mVal},
		})
	}
	deps := AttrDeps{
		WornEquipIDs:    worn,
		PlayerEquips:    dummyEquips,
		ExclusiveWeapon: WeaponPanelBonus(meta.tableID, meta.weapon),
	}
	panel := buildArmorGirlAttrs(ag, deps)
	return lastAttrValue(panel.Last, agAttrCrit)
}

// buildBotEquipsApex 为 Apex/Mythic 战姬构造 6 件 100% 合法 6★ Q5 Lv15 装备：
//   - 支持灵活 6 槽套装（4+2 / 2+2+2 / 6件套）；
//   - 副词条 100% 5 档合法顶值（rollPcts={100,100,100,100}）；
//   - 若 researchLv > 0（Apex=5 / Mythic=10），为每件装备合法写入匹配的 Element/Career/AwakeAttr/AwakeLevel；
//   - 追踪累计暴击率，总暴击 >= 1000 后自动重定向至次优战斗词条；
//   - 严格守卫禁暴（8名）、必暴免暴率（2名）、控血（10000198）。
func buildBotEquipsApex(
	cfg *config.ConfigManager,
	botUID int32,
	meta rtaBotUnitMeta,
	recipe rtaBotEquipRecipe,
	speedPlan rtaBotSpeedPlan,
	researchLv int32,
	favorTime int64,
	favorability int32,
	favorRemould []*model.FavorProp,
	nextEquipID *int32,
) []*model.PlayerEquip {
	if cfg == nil {
		return nil
	}
	unlockLvs := SubAttrUnlockLevelsOf()
	mainTier := MainAttrIntensifyTier(rtaBotEquipEnhanced, unlockLvs)

	type resolvedSlot struct {
		slot     int32
		suitID   int32
		tableID  int32
		star     int32
		eqCfg    *config.EquipConfig
		mainEnum int32
		mainVal  int32
	}
	resolved := make([]resolvedSlot, 0, 6)
	var mainEnums [7]int32
	var mainVals [7]int32

	for slot := int32(1); slot <= 6; slot++ {
		suitID := recipe.suitForSlot(slot)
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
		mainVal, ok := MainAttrGrowthValue(star, mainEnum, rtaBotEquipEnhanced)
		if !ok || mainVal <= 0 {
			if resolvedEnum, resolvedVal, has := cfg.ResolveEquipMainAttr(tableID, nil); has && resolvedVal > 0 {
				mainEnum = resolvedEnum
				mainVal = resolvedVal
			}
		}
		if mainEnum <= 0 || mainVal <= 0 {
			continue
		}
		mainEnums[slot] = mainEnum
		mainVals[slot] = mainVal
		resolved = append(resolved, resolvedSlot{
			slot:     slot,
			suitID:   suitID,
			tableID:  tableID,
			star:     star,
			eqCfg:    eqCfg,
			mainEnum: mainEnum,
			mainVal:  mainVal,
		})
	}

	runningCrit := computeBotUnitCritWithoutSubAttrs(
		cfg, botUID, meta, recipe, mainEnums, mainVals, favorTime, favorability, favorRemould,
	)

	out := make([]*model.PlayerEquip, 0, len(resolved))
	for _, rs := range resolved {
		skipCritRate := recipe.noCrit || recipe.noCritRate || runningCrit >= rtaBotApexCritCap
		extraAttrs, addedCrit := buildBotSubAttrsApex(
			cfg, rs.slot, rs.mainEnum, recipe.subPriority, speedPlan,
			recipe.noCrit, skipCritRate, recipe.avoidHP,
		)
		runningCrit += addedCrit

		eqID := *nextEquipID
		*nextEquipID++

		quality := rs.eqCfg.Quality
		if quality <= 0 {
			quality = 5
		}
		eq := &model.PlayerEquip{
			ID:           eqID,
			TableID:      rs.tableID,
			AgID:         meta.guid,
			Enhanced:     rtaBotEquipEnhanced,
			SuitID:       rs.suitID,
			Quality:      quality,
			ExtraQuality: rs.star,
			Time:         1,
			IsLock:       true,
			MainAttrs: &model.EquipSubAttr{
				PropEnum:  rs.mainEnum,
				Intensify: mainTier,
				Value:     rs.mainVal,
				No:        0,
				Lock:      false,
			},
			ExtraAttrs: extraAttrs,
		}
		if researchLv > 0 && meta.agCfg != nil &&
			meta.agCfg.Element >= 1 && meta.agCfg.Element <= 3 &&
			meta.agCfg.Career >= 1 && meta.agCfg.Career <= 5 {
			critCapped := recipe.noCrit || recipe.noCritRate || runningCrit >= rtaBotApexCritCap
			awakeAttr := chooseBotEquipResearchAttr(
				cfg, rs.eqCfg, rs.suitID, rs.slot, extraAttrs, recipe.subPriority,
				speedPlan, recipe.noCrit, critCapped, recipe.avoidHP, researchLv,
			)
			if awakeAttr > 0 {
				eq.Element = meta.agCfg.Element
				eq.Career = meta.agCfg.Career
				eq.AwakeAttr = awakeAttr
				eq.AwakeLevel = researchLv
				if awakeAttr == agAttrCrit {
					for _, sub := range extraAttrs {
						if !sub.Lock && sub.PropEnum == agAttrCrit && sub.Value > 0 {
							boosted := CalcEquipAttrValueWithResearchLv(cfg, eq, agAttrCrit, sub.Value)
							if boosted > sub.Value {
								runningCrit += boosted - sub.Value
							}
							break
						}
					}
				}
			}
		}
		out = append(out, eq)
	}
	return out
}

func chooseBotEquipResearchAttr(
	cfg *config.ConfigManager,
	eqCfg *config.EquipConfig,
	suitID, slot int32,
	extraAttrs []model.EquipSubAttr,
	priority []int32,
	speedPlan rtaBotSpeedPlan,
	noCrit, skipCritRate, avoidHP bool,
	researchLv int32,
) int32 {
	if cfg == nil || eqCfg == nil || len(extraAttrs) == 0 || researchLv <= 0 {
		return 0
	}
	if suitID <= 0 && len(eqCfg.SuitID) > 0 {
		suitID = eqCfg.SuitID[0]
	}
	goldSet := make(map[int32]bool, len(extraAttrs))
	for _, sub := range extraAttrs {
		if sub.Lock || sub.Intensify != rtaBotSubAttrTier || sub.PropEnum <= 0 {
			continue
		}
		goldSet[sub.PropEnum] = true
	}
	canPick := func(enum int32, allowCrit bool) bool {
		if !goldSet[enum] {
			return false
		}
		if noCrit && (enum == agAttrCrit || enum == agAttrCmul) {
			return false
		}
		if avoidHP && (enum == agAttrHPVary || enum == agAttrHP) {
			return false
		}
		if enum == agAttrCrit && !allowCrit {
			return false
		}
		if speedPlan.active && enum == agAttrSpd && !speedPlan.slotResearchSpd[slot] {
			return false
		}
		return canResearchBotEquipAttr(cfg, eqCfg, suitID, enum, researchLv)
	}

	if speedPlan.active && speedPlan.slotResearchSpd[slot] && canPick(agAttrSpd, false) {
		return agAttrSpd
	}
	for _, enum := range priority {
		if canPick(enum, false) {
			return enum
		}
	}
	for _, sub := range extraAttrs {
		if canPick(sub.PropEnum, false) {
			return sub.PropEnum
		}
	}
	if !skipCritRate && canPick(agAttrCrit, true) {
		return agAttrCrit
	}
	return 0
}

// buildBotSubAttrsApex 构造 Apex 100% 5 档合法顶值副词条（rollPcts={100,100,100,100}），
// 支持暴击溢出裁剪（skipCritRate）、禁暴（noCrit）与控血（avoidHP）。
func buildBotSubAttrsApex(
	cfg *config.ConfigManager,
	slot int32,
	mainEnum int32,
	priority []int32,
	speedPlan rtaBotSpeedPlan,
	noCrit bool,
	skipCritRate bool,
	avoidHP bool,
) ([]model.EquipSubAttr, int32) {
	if cfg == nil {
		return nil, 0
	}
	rollPcts := [4]int32{100, 100, 100, 100}
	out := make([]model.EquipSubAttr, 0, MaxSubAttrHardCap)
	used := map[int32]bool{mainEnum: true}
	var addedCrit int32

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
			// 配速未分配速度副词条（或 SlowBuild 禁速度副词条）时，封锁回填额外速度。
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
		if skipCritRate && enum == agAttrCrit {
			return
		}
		if avoidHP && (enum == agAttrHPVary || enum == agAttrHP) {
			return
		}
		propID, minV, maxV, ok := resolveBotSubAttrRange(cfg, enum, rtaBotSubAttrTier)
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
		if enum == agAttrCrit {
			addedCrit += val
		}
		out = append(out, model.EquipSubAttr{
			PropEnum:  enum,
			PropID:    propID,
			Intensify: rtaBotSubAttrTier,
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
			agAttrDefVary, agAttrAtkVary, agAttrHPVary, agAttrCmul,
			agAttrCrit, agAttrRes, agAttrAcc, agAttrDef, agAttrAtk, agAttrHP, agAttrSpd,
		}
		for _, enum := range fallbackOrder {
			tryAdd(enum)
			if len(out) >= MaxSubAttrHardCap {
				break
			}
		}
	}
	return out, addedCrit
}
