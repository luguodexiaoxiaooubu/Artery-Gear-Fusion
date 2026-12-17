package skilltext

// hero-batch05：05 组 5 位战姬配表口径（纯数据，无战斗副作用）。
//
// 原文依据（client_dump/configs_lua）：
//   SP克拉丽丝 S1 15019301 L1..L6 I18nData_Xls_1.lua:1492-1497；S3 15019303 L1..L6 :1518-1523。
//   瓦蕾莉亚 S1 15009901 L1..L7 / S2 15009902 L1..L4（被动，maxLv=4）/ S3 15009903 L1..L7
//     I18nData_Xls.lua:27151-27189；S2 概率 50/55/65/75（L1..L4），HP<=50% 时 +25。
//   艾卡西亚 S1 15009301 L1..L6 / S2 15009302 L1..L6 / S3 15009303 L1..L6
//     I18nData_Xls.lua:26729-26767；S3 防御上升持续 2 回合（压缩 lvNDesc，I18n 只写 1 回合处以配表 Desc2 语义为准见下）。
//     注：S3 I18n L1..L6 写防御上升持续 2 回合、命中降低 1 回合、无敌 1 回合；Desc2=50999002,50999501（防升+无敌）。
//     命中降低无 Desc2 条目，载体取 Buffstate 50000083（itemshow 50999210，bsInfluence=110，debuff）。
//   克拉丽斯 S1 15012001 L1..L6 / S2 15012002 L1..L6 / S3 15012003 L1..L6
//     I18nData_Xls.lua:28386-28424；S2 Desc2=50999001,50999003,50999101,50999004；S3 Desc2=50999506。
//   普莉西亚 S1 15021901 L1..L6 / S2 15021902 L1..L6（被动）/ S3 15021903 L1..L6
//     I18nData_Xls_1.lua:2306-2344；S3 Desc2=50999201,50999204；S2 Desc2=50999701。
// 配表依据：tools/query_config.py SkilloverviewData_Xls.json <id>（isPassive/skillPos/maxLevel/
// targetNum/cpGain/lvNCD/lvNDesc2/lvNPassive）；BuffstateData_Xls.json --where buffItemShow=<id>。
// 等级一律 1-based 精确等级，超界返回 ok=false（fail-closed，不猜不借级）。

func lookupLevel[T any](level int32, table []T) (T, bool) {
	var zero T
	if level < 1 || int(level) > len(table) {
		return zero, false
	}
	return table[level-1], true
}

var (
	h05SPClariceS1DownProbs  = []int32{35, 35, 40, 40, 50, 50}
	h05ValeriaS2Probs        = []int32{50, 55, 65, 75}
	h05ClariceS1PushPcts     = []float64{8, 8, 11, 11, 15, 15}
	h05ClariceS2PushPcts     = []float64{40, 45, 55, 55, 65, 80}
	h05ClariceS3CounterRates = []float64{137.8, 151.5, 151.5, 151.5, 151.5, 179.1}
	h05ClariceS3PushPcts     = []float64{20, 20, 25, 25, 35, 35}
)

// ---------- SP克拉丽丝 ----------

func H05SPClariceS1DowntimeProb(level int32) (int32, bool) {
	return lookupLevel(level, h05SPClariceS1DownProbs)
}

// ---------- 瓦蕾莉亚 ----------

func H05ValeriaS2Prob(level int32) (int32, bool) { return lookupLevel(level, h05ValeriaS2Probs) }

// ---------- 艾卡西亚 ----------

func H05AkasiaS3HitDownProb(level int32) (int32, bool) {
	return lookupLevel(level, h05SPClariceS1DownProbs)
}

// ---------- 克拉丽斯 ----------

func H05ClariceS1PushPct(level int32) (float64, bool) {
	return lookupLevel(level, h05ClariceS1PushPcts)
}
func H05ClariceS2PushPct(level int32) (float64, bool) {
	return lookupLevel(level, h05ClariceS2PushPcts)
}
func H05ClariceS3CounterRate(level int32) (float64, bool) {
	return lookupLevel(level, h05ClariceS3CounterRates)
}
func H05ClariceS3CounterPushPct(level int32) (float64, bool) {
	return lookupLevel(level, h05ClariceS3PushPcts)
}

// ---------- 普莉西亚 ----------

// H05PrishiaS2ShieldAmount 能量档位护罩量（L1..L6 × 档0/1/2）。
func H05PrishiaS2ShieldAmount(level int32, tier int) (int32, bool) {
	if tier < 0 || tier > 2 {
		return 0, false
	}
	bump := [6]int32{0, 200, 400, 600, 800, 1000}
	if level < 1 || level > 6 {
		return 0, false
	}
	return (2000 + bump[level-1]) * (int32(tier) + 1), true
}

func H05PrishiaS2Refund(tier int) (int32, bool) {
	if tier < 0 || tier > 2 {
		return 0, false
	}
	return int32(tier + 2), true
}

// H05PrishiaS3TierProb 能量门档位概率（档0:≥20 攻击下降；档1:≥40 攻击下降；档2:≥60 攻击下降+暴伤下降）。
func H05PrishiaS3TierProb(level int32, tier int) (int32, bool) {
	if level < 1 || level > 6 || tier < 0 || tier > 2 {
		return 0, false
	}
	t0 := [6]int32{45, 45, 50, 50, 60, 60}
	t1 := [6]int32{85, 85, 90, 90, 100, 100}
	if tier == 0 {
		return t0[level-1], true
	}
	return t1[level-1], true
}
