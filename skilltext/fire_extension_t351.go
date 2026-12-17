package skilltext

// fire-extension t351：SP克拉丽丝「火力延伸」7 技能 × 6 等级 = 42 格文案口径。
//
// 原文依据（client_dump/configs_lua/I18nData_Xls_1.lua）：
//   15019302 lv1..6 行 1505-1510；15019305 行 1544-1549；15019306 行 1557-1562；
//   15019307 行 1570-1575；15019308 行 1583-1588；15019309 行 1596-1601；
//   15019310 行 1609-1614。
// 全 42 格：基础 74.2%、每减益 +15%、三态持续均为 1 回合；眩晕概率
//   302/305/306/307 按等级 60/60/70/70/85/85，308/309/310 按 75/75/85/85/100/100；
//   宕机概率全系 20/25/25/30/30/40。
// 配表依据（tools/query_config.py SkilloverviewData_Xls.json）：7 技能 maxLevel=6，
// lvNDesc2 全系 "50999201,50999605,50999602,50999601,50999209"；
// 被动/主动：302/305/306 isPassive=1，307-310 isPassive=0；
// cpGain：302/305=10，306-310=20。
// 状态 ID 依据（BuffstateData_Xls.json）：宕机 50000221 / 眩晕 50000201 /
// 速度下降 50000049 / 攻击力下降 50000017 / 不可强化 50000271。
// 精确等级：只接受 1..6，超等级/未知 ID 返回 ok=false（fail-open，不猜）。
// 伤害倍率以配表技能倍率为准，文案 74.2% 只作展示口径（见 combat 侧注释）。

// FireExtensionBaseRatePct 「火力延伸」基础倍率（展示口径，单位 %）。
func FireExtensionBaseRatePct() float64 { return 74.2 }

// FireExtensionPerDebuffPct 目标每存在 1 个减益状态的伤害提升（单位 %）。
func FireExtensionPerDebuffPct() float64 { return 15.0 }

// FireExtensionIsFamily 是否火力延伸 7 技能之一。
func FireExtensionIsFamily(ovID int32) bool {
	switch ovID {
	case 15019302, 15019305, 15019306, 15019307, 15019308, 15019309, 15019310:
		return true
	}
	return false
}

// FireExtensionHasAccBuff 是否带「命中率及状态命中 25%」被动（305-310）。
func FireExtensionHasAccBuff(ovID int32) bool {
	switch ovID {
	case 15019305, 15019306, 15019307, 15019308, 15019309, 15019310:
		return true
	}
	return false
}

// FireExtensionIgnoresResist 能量句是否「无视抗性」（306-310）。
func FireExtensionIgnoresResist(ovID int32) bool {
	switch ovID {
	case 15019306, 15019307, 15019308, 15019309, 15019310:
		return true
	}
	return false
}

// FireExtensionHasAllyPush 是否带「除自身外友方攻击后推条 15%」（309/310）。
func FireExtensionHasAllyPush(ovID int32) bool {
	return ovID == 15019309 || ovID == 15019310
}

// FireExtensionStunProb 眩晕概率（%，精确等级）。
func FireExtensionStunProb(ovID, level int32) (int32, bool) {
	if level < 1 || level > 6 {
		return 0, false
	}
	var table [6]int32
	switch ovID {
	case 15019302, 15019305, 15019306, 15019307:
		table = [6]int32{60, 60, 70, 70, 85, 85}
	case 15019308, 15019309, 15019310:
		table = [6]int32{75, 75, 85, 85, 100, 100}
	default:
		return 0, false
	}
	return table[level-1], true
}

// FireExtensionDowntimeProb 宕机概率（%，精确等级，全系同表）。
func FireExtensionDowntimeProb(ovID, level int32) (int32, bool) {
	if level < 1 || level > 6 {
		return 0, false
	}
	if !FireExtensionIsFamily(ovID) {
		return 0, false
	}
	table := [6]int32{20, 25, 25, 30, 30, 40}
	return table[level-1], true
}
