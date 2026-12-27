package handler

import (
	"server/config"
	"server/game"
	"server/model"
)

// rtaBotFlexPickIDs 为 1-2 楼高摇摆泛用强卡集合（兼具先手/反制/阵地兼容度，可隐藏终局核心轴）。
var rtaBotFlexPickIDs = map[int32]bool{
	10000198: true, // 超武装希尔维娅
	10000201: true, // 超武装零四
	10000062: true, // 伊莎贝尔
	10000217: true, // 至暗骑士维多利亚
	10000063: true, // 爱丽丝
	10000068: true, // 杰西
	10000191: true, // 因子北斗
	10000081: true, // 神乐
	10000215: true, // SP 蕾拉
	10000197: true, // 蕾薇希雅
}

// rtaBotFlexPickBonus 仅在 1 楼（pickNum==0 且尚未面对人类明确反制需求时）温和抬高高摇摆位，隐藏终局轴。
func rtaBotFlexPickBonus(tableID int32, pickNum int) int32 {
	if pickNum != 0 || tableID <= 0 {
		return 0
	}
	if rtaBotFlexPickIDs[tableID] {
		return 8
	}
	return 0
}

// evalRTA4v4Matchup 评估固定 4v4 终局对阵下 Bot 侧的综合对位净优势（正数=Bot 占优，负数=人类占优）。
func evalRTA4v4Matchup(cfg *config.ConfigManager, bot4, human4 []model.RTAPick, strategy string) int32 {
	if len(bot4) == 0 || len(human4) == 0 {
		return 0
	}
	type sideSummary struct {
		dps                              int
		bruiser                          int
		opener                           int
		burstOpener                      int
		healer                           int
		stripper                         int
		reviver                          int
		antiRevive                       int
		nonAtk                           int
		cleanser                         int
		zeroFour                         bool
		yui                              bool
		maxFastSpd                       int32
		front, control, reactive, pierce int
		elems                            [4]int
	}
	summarize := func(team []model.RTAPick) sideSummary {
		var s sideSummary
		for _, pk := range team {
			if pk.TableID <= 0 {
				continue
			}
			switch rtaBotApexRoleOf(cfg, pk.TableID) {
			case rtaRoleDPS:
				s.dps++
			case rtaRoleBruiser:
				s.bruiser++
			case rtaRoleOpener:
				s.opener++
				if entry, ok := rtaBotApexMetaByID[pk.TableID]; ok &&
					entry.Tags&(rtaApexTagSpeedSingle|rtaApexTagAoEPen|rtaApexTagAntiRevive) != 0 {
					s.burstOpener++
				}
			case rtaRoleHealer:
				s.healer++
			}
			if rtaBotIsStripper(pk.TableID) {
				s.stripper++
			}
			if rtaBotIsReviver(pk.TableID) {
				s.reviver++
			}
			if rtaBotIsCleanser(pk.TableID) {
				s.cleanser++
			}
			if pk.TableID == 10000201 {
				s.zeroFour = true
			}
			if pk.TableID == 10000097 {
				s.yui = true
			}
			if entry, ok := rtaBotApexMetaByID[pk.TableID]; ok {
				if entry.Tags&(rtaApexTagTankWall|rtaApexTagShield|rtaApexTagHpLock) != 0 {
					s.front++
				}
				if entry.Tags&rtaApexTagDebuffControl != 0 {
					s.control++
				}
				if entry.Tags&(rtaApexTagCounterAssist|rtaApexTagEvasion) != 0 {
					s.reactive++
				}
				if entry.Tags&rtaApexTagAoEPen != 0 {
					s.pierce++
				}
				if entry.Tags&rtaApexTagAntiRevive != 0 {
					s.antiRevive++
				}
				if entry.Tags&rtaApexTagNonAtk != 0 {
					s.nonAtk++
				}
				if entry.Tags&rtaApexTagRevive != 0 && !rtaBotIsReviver(pk.TableID) {
					s.reviver++
				}
			}
			if ag, ok := rtaBotGetAG(cfg, pk.TableID); ok && ag != nil {
				if ag.Element >= 1 && ag.Element <= 3 {
					s.elems[ag.Element]++
				}
				if !game.ApexRTABotSlowBuildFor(pk.TableID) && ag.Speed > s.maxFastSpd {
					s.maxFastSpd = ag.Speed
				}
			}
		}
		return s
	}

	bSum := summarize(bot4)
	hSum := summarize(human4)

	var score int32

	// 1. 输出/威胁核结构完整度（缺输出直接崩盘，双威胁位稳健；无纯 DPS 核适度扣分）
	bThreats := bSum.dps + bSum.bruiser + bSum.burstOpener
	hThreats := hSum.dps + hSum.bruiser + hSum.burstOpener
	if bThreats == 0 {
		score -= 70
	} else if bThreats >= 2 {
		score += 18
	}
	if bSum.dps+bSum.burstOpener == 0 {
		score -= 16
	}
	if hThreats == 0 {
		score += 70
	} else if hThreats >= 2 {
		score -= 18
	}
	if hSum.dps+hSum.burstOpener == 0 {
		score += 16
	}

	// 1b. 残阵核心单卡质量净差（避免 4v4 仅看职能数而低估 RTA S 绝对核心）
	for _, bp := range bot4 {
		score += rtaBotApexThreatScore(cfg, bp.TableID) / 4
	}
	for _, hp := range human4 {
		score -= rtaBotApexThreatScore(cfg, hp.TableID) / 4
	}

	// 2. 一速先手权差值
	spdDiff := bSum.maxFastSpd - hSum.maxFastSpd
	switch {
	case spdDiff >= 6000:
		score += 22
	case spdDiff >= 2000:
		score += 10
	case spdDiff <= -6000:
		score -= 22
	case spdDiff <= -2000:
		score -= 10
	}

	// 3. 复活 vs 禁复活/核心破坏闭环
	if hSum.reviver > 0 {
		if bSum.antiRevive > 0 {
			score += 24
		} else {
			score -= 22
		}
	}
	if bSum.reviver > 0 {
		if hSum.antiRevive > 0 {
			score -= 24
		} else {
			score += 22
		}
	}

	// 4. 非攻拉条 vs 零四/尤伊反制闭环
	if hSum.nonAtk > 0 && (bSum.zeroFour || bSum.yui) {
		score += 26
	}
	if bSum.nonAtk > 0 && (hSum.zeroFour || hSum.yui) {
		score -= 26
	}

	// 5. 驱散 vs 续航/保护体系闭环
	if hSum.healer+hSum.bruiser >= 2 {
		if bSum.stripper > 0 {
			score += 16
		} else {
			score -= 14
		}
	}
	if bSum.healer+bSum.bruiser >= 2 {
		if hSum.stripper > 0 {
			score -= 16
		} else {
			score += 14
		}
	}

	// 6. 10 簇克制矩阵双向净压制值
	for _, bp := range bot4 {
		score += rtaBotApexCounterPickBonus(bp.TableID, human4, nil, 3) / 3
	}
	for _, hp := range human4 {
		score -= rtaBotApexCounterPickBonus(hp.TableID, bot4, nil, 3) / 3
	}

	// 7. 4v4 属性克制净值
	var elemNet int32
	for eB := int32(1); eB <= 3; eB++ {
		if bSum.elems[eB] == 0 {
			continue
		}
		for eH := int32(1); eH <= 3; eH++ {
			if hSum.elems[eH] == 0 {
				continue
			}
			pairs := int32(bSum.elems[eB] * hSum.elems[eH])
			if rtaBotElementBeats(eB, eH) {
				elemNet += pairs * 4
			} else if rtaBotElementBeats(eH, eB) {
				elemNet -= pairs * 4
			}
		}
	}
	if elemNet > 28 {
		elemNet = 28
	} else if elemNet < -28 {
		elemNet = -28
	}
	score += elemNet

	// Judge whether the actual survivors can still execute their draft.
	// Only use public picks and base stats. Limit the added term so a
	// blueprint never outweighs losing the team's only source of damage.
	var plan int32
	switch rtaParentStrategy(strategy) {
	case rtaBotStrategySpeedCleave, rtaBotStrategyApexSpdCleave, rtaBotStrategyLowStarSuppress:
		if bSum.opener == 0 || bSum.dps+bSum.burstOpener == 0 {
			plan -= 27
		}
		if bSum.opener > 0 && spdDiff >= 2000 && bThreats >= 2 {
			plan += 17
		}
		if hSum.front+hSum.reviver >= 2 && bSum.stripper+bSum.pierce == 0 {
			plan -= 18
		}
	case rtaBotStrategyTempoControl, rtaBotStrategyApexStripLockdown:
		if bSum.stripper == 0 || bSum.control == 0 {
			plan -= 21
		} else if hSum.cleanser == 0 {
			plan += 23
		}
		if hSum.cleanser > 0 && spdDiff < 0 {
			plan -= 15
		}
	case rtaBotStrategyApexImmortalRevive, rtaBotStrategyImmortalCounter:
		if bSum.reviver == 0 || hSum.antiRevive > 0 {
			plan -= 26
		} else if bThreats >= 1 {
			plan += 17
		}
		if bSum.cleanser == 0 && hSum.control >= 2 {
			plan -= 10
		}
	case rtaBotStrategyApexJessieWall, rtaBotStrategyCounterBruiser, rtaBotStrategyLowStarPerpetual:
		if bSum.front+bSum.bruiser == 0 {
			plan -= 22
		}
		if bSum.front > 0 && bSum.healer+bSum.cleanser > 0 && hSum.pierce == 0 {
			plan += 20
		}
		if hSum.pierce+hSum.stripper >= 2 {
			plan -= 18
		}
		// Frenzy erodes healing. A wall without a finisher cannot wait forever.
		if bSum.healer >= 2 && bThreats < 2 {
			plan -= 16
		}
	case rtaBotStrategyApexAssistSnipe, rtaBotStrategyApexReactiveCounter:
		if bSum.reactive == 0 {
			plan -= 20
		} else if bThreats >= 2 {
			plan += 15
		}
		if hSum.control > 0 && bSum.cleanser == 0 {
			plan -= 15
		}
	case rtaBotStrategyDotDetonate:
		plan += 14 - 15*int32(min(2, hSum.cleanser))
		if bSum.stripper == 0 && hSum.cleanser > 0 {
			plan -= 12
		}
	case rtaBotStrategyBerserkLowHP:
		if hSum.burstOpener > 0 && bSum.front == 0 {
			plan -= 22
		}
		if bSum.front > 0 && bThreats >= 2 {
			plan += 12
		}
	}
	return score + max(-36, min(32, plan))
}

// rtaBotBan2Minimax4v4Bonuses 对全部 5×5=25 种终局 4v4 组合做 Minimax 推演：
// 以最坏结果为主，辅以对手按公开威胁度禁人时的结果。返回相对均值的加分（[-55,+75]）。
func rtaBotBan2Minimax4v4Bonuses(cfg *config.ConfigManager, botPicks, humanPicks []model.RTAPick, strategy string) map[int32]int32 {
	activeBot := make([]model.RTAPick, 0, len(botPicks))
	for _, bp := range botPicks {
		if !bp.IsBan && bp.ID > 0 && bp.TableID > 0 {
			activeBot = append(activeBot, bp)
		}
	}
	activeHuman := make([]model.RTAPick, 0, len(humanPicks))
	for _, hp := range humanPicks {
		if !hp.IsBan && hp.ID > 0 && hp.TableID > 0 {
			activeHuman = append(activeHuman, hp)
		}
	}
	if len(activeBot) < 2 || len(activeHuman) < 2 {
		return nil
	}

	worstByHumanGUID := make(map[int32]int32, len(activeHuman))
	var sumWorst int32
	bot4 := make([]model.RTAPick, 0, len(activeBot)-1)
	human4 := make([]model.RTAPick, 0, len(activeHuman)-1)

	// Use a bounded prior, independent of the opponent's hidden selection.
	weights := make([]int32, len(activeBot))
	var sumWeight int32
	for i, bp := range activeBot {
		weights[i] = max(1, min(6, (rtaBotApexThreatScore(cfg, bp.TableID)-55)/10))
		sumWeight += weights[i]
	}
	for hi, bannedH := range activeHuman {
		human4 = human4[:0]
		for k, hp := range activeHuman {
			if k != hi {
				human4 = append(human4, hp)
			}
		}
		minVal := int32(1 << 29)
		var weighted int32
		for bi := range activeBot {
			bot4 = bot4[:0]
			for k, bp := range activeBot {
				if k != bi {
					bot4 = append(bot4, bp)
				}
			}
			val := evalRTA4v4Matchup(cfg, bot4, human4, strategy)
			weighted += weights[bi] * val
			if val < minVal {
				minVal = val
			}
		}
		robust := (3*minVal + weighted/sumWeight) / 4
		worstByHumanGUID[bannedH.ID] = robust
		sumWorst += robust
	}

	avgWorst := sumWorst / int32(len(activeHuman))
	bonuses := make(map[int32]int32, len(activeHuman))
	for guid, w := range worstByHumanGUID {
		diff := w - avgWorst
		if diff > 75 {
			diff = 75
		} else if diff < -55 {
			diff = -55
		}
		bonuses[guid] = diff
	}
	return bonuses
}

// rtaBotPickAntiBanResilienceBonus 在 4-5 楼选人时评估加入 tableID 后我方 4-5 人阵型的「抗 Ban 冗余度」：
// 模拟人类 Ban 掉我方最高价值单核后，剩余阵容是否仍具备输出核、不崩结构且对人类已有亮牌有反制能力。
func rtaBotPickAntiBanResilienceBonus(
	cfg *config.ConfigManager,
	tableID int32,
	botPicks, humanPicks []model.RTAPick,
	pickNum int,
	strategy string,
) int32 {
	if pickNum < 3 || tableID <= 0 || len(botPicks) < 3 {
		return 0
	}
	candTeam := make([]model.RTAPick, 0, len(botPicks)+1)
	for _, bp := range botPicks {
		if !bp.IsBan && bp.TableID > 0 {
			candTeam = append(candTeam, bp)
		}
	}
	candTeam = append(candTeam, model.RTAPick{ID: 999999, TableID: tableID})

	// 计算最差被 Ban 1 人后的剩余 3-4 人完整度：重点奖励“双核抗 Ban”（即使被 Ban 掉主 C 仍有稳定输出）
	worstScore := int32(1 << 29)
	sub := make([]model.RTAPick, 0, len(candTeam)-1)
	for dropIdx := range candTeam {
		sub = sub[:0]
		for k, pk := range candTeam {
			if k != dropIdx {
				sub = append(sub, pk)
			}
		}
		var threats, healers, openers int
		for _, pk := range sub {
			role := rtaBotApexRoleOf(cfg, pk.TableID)
			switch role {
			case rtaRoleDPS, rtaRoleBruiser:
				threats++
			case rtaRoleHealer:
				healers++
			case rtaRoleOpener:
				openers++
				if entry, ok := rtaBotApexMetaByID[pk.TableID]; ok &&
					entry.Tags&(rtaApexTagSpeedSingle|rtaApexTagAoEPen|rtaApexTagAntiRevive) != 0 {
					threats++
				}
			}
		}
		st := int32(0)
		if threats == 0 {
			st -= 48 // 单核脆断：主 C 被 Ban 即零输出
		} else if threats >= 2 {
			st += 24 // 双核冗余：Ban 一放一
		} else {
			st += 6
		}
		if healers >= 3 {
			st -= 24
		}
		if openers >= 3 && strategy != rtaBotStrategyApexStripLockdown {
			st -= 16
		}
		if len(humanPicks) >= 2 && len(sub) == len(humanPicks) {
			st += evalRTA4v4Matchup(cfg, sub, humanPicks, strategy) / 4
		}
		if st < worstScore {
			worstScore = st
		}
	}

	bonus := worstScore / 2
	if bonus > 16 {
		return 16
	}
	if bonus < -18 {
		return -18
	}
	return bonus
}

// rtaBotApexMidDraftPivot 在 2-3 楼期间，若原定 Apex 蓝图的前 2 核心均被对手抢空/封死且我方尚未锁入其中任何一名核心，
// 自动评估并平稳转轴至最匹配我方已选与最克制人类已亮阵容的兼容 Apex 蓝图。
func rtaBotApexMidDraftPivot(cfg *config.ConfigManager, currentStrategy string, ctx rtaBotBPContext) string {
	pickNum := len(ctx.BotPicks)
	if pickNum < 1 || pickNum > 2 || !isRTABotApexStrategy(currentStrategy) {
		return currentStrategy
	}
	if curBP, ok := rtaBotApexBlueprintByID[currentStrategy]; ok && len(curBP.Core) > 0 {
		limit := 2
		if len(curBP.Core) < limit {
			limit = len(curBP.Core)
		}
		for i := 0; i < limit; i++ {
			for _, picked := range ctx.BotPicks {
				if rtaBotPairConflict(cfg, picked.TableID, curBP.Core[i].TableID) {
					return currentStrategy
				}
			}
		}
	}
	if rtaBotApexBlueprintViable(cfg, currentStrategy, ctx) {
		return currentStrategy
	}

	bestStrategy := currentStrategy
	bestScore := int32(-1 << 30)
	for _, st := range rtaBotApexStrategies {
		if st == currentStrategy || !rtaBotApexBlueprintViable(cfg, st, ctx) {
			continue
		}
		bp, ok := rtaBotApexBlueprintByID[st]
		if !ok {
			continue
		}
		var sc int32
		// 1. 与我方已选棋子的重合契合度
		for _, picked := range ctx.BotPicks {
			for _, sl := range bp.Core {
				if sl.TableID == picked.TableID {
					sc += 35
				}
			}
			for _, sl := range bp.Flex {
				if sl.TableID == picked.TableID {
					sc += 20
				}
			}
		}
		// 2. 可用核心与克制人类亮牌得分
		availCores := 0
		for _, sl := range bp.Core {
			if !rtaBotPickConflict(cfg, sl.TableID, ctx) {
				availCores++
				sc += rtaBotApexCounterPickBonus(sl.TableID, ctx.HumanPicks, ctx.BotPicks, pickNum) / 2
			}
		}
		sc += int32(availCores * 15)
		if sc > bestScore {
			bestScore = sc
			bestStrategy = st
		}
	}
	return bestStrategy
}

// rtaBotTrimPositionRule 描述战姬在 Trim 4 人站位排序中的声明式规则。
type rtaBotTrimPositionRule struct {
	slotRank    int32 // 0=必 1 号位(乌苏拉), 1=专属前排护卫/肉坦, 3=强制后排
	protRank    int32 // 同 slotRank=1 时的护卫优先级（0 最高）
	forbidSlot1 bool  // true=严禁落入 1 号位
}

// rtaBotTrimPositionRules 将全库站位敏感型战姬规则集中数据化，便于持续扩展与回归守护。
var rtaBotTrimPositionRules = map[int32]rtaBotTrimPositionRule{
	rtaBotUrsulaTableID:   {slotRank: 0, protRank: 0},                    // 乌苏拉：1 号位为 4 号位主 C 分担 35% 伤害
	10000068:              {slotRank: 1, protRank: 0},                    // 专武杰西：专属 1 号位保护坦
	10040016:              {slotRank: 1, protRank: 0},                    // 佐仓杏子：专属 1 号位护卫坦
	10000198:              {slotRank: 1, protRank: 1},                    // 超武装希尔维娅：高防反击前排
	10000217:              {slotRank: 1, protRank: 1},                    // 至暗骑士维多利亚：前排反击/护盾核
	10000046:              {slotRank: 1, protRank: 1},                    // 修罗：高血前排半肉
	rtaBotRyzaTableID:     {slotRank: 3, protRank: 2, forbidSlot1: true}, // 莱莎：30% 伤害转给 1 号位，严禁站 1 号位
	rtaBotCarolineTableID: {slotRank: 3, protRank: 2, forbidSlot1: true}, // 卡罗琳：严禁站 1 号位防回退自指
}

func rtaBotTrimRuleFor(tableID int32) (rtaBotTrimPositionRule, bool) {
	r, ok := rtaBotTrimPositionRules[tableID]
	return r, ok
}
