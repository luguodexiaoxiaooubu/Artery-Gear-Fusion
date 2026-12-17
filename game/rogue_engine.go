package game

import (
	mathrand "math/rand"
	"sort"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

// ============================================================================
// M28 远途试炼（Rogue）服务端规则引擎
//
// 纯规则计算与状态推进，依赖 config.ConfigManager 的 11 张原生 Lua 无损配表。
// 所有持久化、货币与道具原子增减由 caller（handler/storage）在 WithCombat 写锁内执行。
// ============================================================================

const (
	RogueChapterLocked     int32 = 0
	RogueChapterUnlocked   int32 = 1
	RogueChapterCleared    int32 = 2
	RogueDefaultSquadID    int32 = 71
	RogueMinBattleRemainHP int32 = 1
)

// RogueNewRand 构造单次随机源（在调用侧使用，不放包级全局）。
func RogueNewRand(seed int64) *mathrand.Rand {
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	return mathrand.New(mathrand.NewSource(seed))
}

func appendUniqueInt32Rogue(slice []int32, val int32) []int32 {
	if val == 0 {
		return slice
	}
	for _, v := range slice {
		if v == val {
			return slice
		}
	}
	return append(slice, val)
}

func containsInt32Rogue(slice []int32, val int32) bool {
	for _, v := range slice {
		if v == val {
			return true
		}
	}
	return false
}

// RogueNextWeeklyResetUnix 计算下一次肉鸽周重置时间戳（每周一 05:00 北京时间 CST，与 WeeklyBoss 同界限）。
func RogueNextWeeklyResetUnix(now time.Time) int32 {
	loc := config.CSTLocation()
	t := now.In(loc)
	daysSinceMonday := (int(t.Weekday()) + 6) % 7
	monday05 := time.Date(t.Year(), t.Month(), t.Day()-daysSinceMonday, 5, 0, 0, 0, loc)
	if !t.Before(monday05) {
		monday05 = monday05.AddDate(0, 0, 7)
	}
	return int32(monday05.Unix())
}

// RogueEnsureWeeklyState 检查并执行幂等周重置；若跨越周界限则清空 ClaimedPoint/RoguePoints 并重置 MultiRewardTimes，
// 返回 crossed=true 提示调用方将 1802 货币余额同步清零。
func RogueEnsureWeeklyState(cfg *config.ConfigManager, st *model.RogueState, now time.Time) (crossed bool) {
	if st == nil || cfg == nil {
		return false
	}
	g := cfg.RogueGlobal()
	defaultMulti := g.MultiRewardCount
	if defaultMulti <= 0 {
		defaultMulti = 6
	}
	nextReset := RogueNextWeeklyResetUnix(now)

	if st.RefreshTime > 0 && int64(st.RefreshTime) <= now.Unix() {
		st.ClaimedPoint = nil
		st.RoguePoints = 0
		st.MultiRewardTimes = defaultMulti
		st.RefreshTime = nextReset
		st.WeeklyInitialized = true
		return true
	}

	if !st.WeeklyInitialized {
		st.WeeklyInitialized = true
		if st.RefreshTime <= 0 {
			st.RefreshTime = nextReset
		}
		if st.MultiRewardTimes == 0 && len(st.ClaimedPoint) == 0 && st.RoguePoints == 0 {
			st.MultiRewardTimes = defaultMulti
		}
	}
	return false
}

// RogueSyncChapterUnlocks 幂等对齐默认解锁章（1001/1002/1003）及通关后续章节（2001/2002/2003）。
func RogueSyncChapterUnlocks(cfg *config.ConfigManager, st *model.RogueState) {
	if cfg == nil || st == nil {
		return
	}
	if st.ChapterStatus == nil {
		st.ChapterStatus = make(map[int32]int32)
	}
	g := cfg.RogueGlobal()
	for _, chID := range g.DefaultUnlockChapter {
		if st.ChapterStatus[chID] == RogueChapterLocked {
			st.ChapterStatus[chID] = RogueChapterUnlocked
		}
	}
	for _, chID := range cfg.RogueChapterIDs() {
		ch, ok := cfg.RogueChapter(chID)
		if !ok || ch == nil {
			continue
		}
		if ch.UnlockAfterClear == 0 {
			if _, exists := st.ChapterStatus[chID]; !exists {
				st.ChapterStatus[chID] = RogueChapterUnlocked
			}
			continue
		}
		if st.ChapterStatus[ch.UnlockAfterClear] == RogueChapterCleared && st.ChapterStatus[chID] == RogueChapterLocked {
			st.ChapterStatus[chID] = RogueChapterUnlocked
		} else if _, exists := st.ChapterStatus[chID]; !exists {
			st.ChapterStatus[chID] = RogueChapterLocked
		}
	}
}

// RogueSyncSupportUnlocks 根据默认解锁与章节通关/支援人数条件同步解锁的基础支援战姬与图鉴。
func RogueSyncSupportUnlocks(cfg *config.ConfigManager, st *model.RogueState) {
	if cfg == nil || st == nil {
		return
	}
	all := cfg.RogueAllSupportAGs()
	changed := true
	for changed {
		changed = false
		for _, sup := range all {
			if sup == nil || sup.BaseAg != 1 {
				continue
			}
			if containsInt32Rogue(st.SupportAgs, sup.ID) {
				continue
			}
			unlocked := false
			switch sup.Unlock {
			case 1:
				unlocked = true
			case 2:
				if sup.UnlockChapter > 0 {
					req := sup.UnlockClearTimes
					if req <= 0 {
						req = 1
					}
					if st.ChapterStatus[sup.UnlockChapter] == RogueChapterCleared && req <= 1 {
						unlocked = true
					}
				} else if sup.UnlockSupportNum > 0 {
					if int32(len(st.SupportAgs)) >= sup.UnlockSupportNum {
						unlocked = true
					}
				}
			}
			if unlocked {
				st.SupportAgs = appendUniqueInt32Rogue(st.SupportAgs, sup.ID)
				if sup.CodexShow == 1 {
					st.HandBooks = appendUniqueInt32Rogue(st.HandBooks, sup.ID)
				}
				changed = true
			}
		}
	}
}

// RogueFindBaseSupportID 返回指定支援战姬（可能是进阶形态如 111）所属的基础行 ID（如 101）。
func RogueFindBaseSupportID(cfg *config.ConfigManager, supportID int32) *config.RogueSupportAGConfig {
	sup, ok := cfg.RogueSupportAG(supportID)
	if !ok || sup == nil {
		return nil
	}
	if sup.BaseAg == 1 {
		return sup
	}
	for _, cand := range cfg.RogueAllSupportAGs() {
		if cand != nil && cand.BaseAg == 1 && cand.Group == sup.Group {
			return cand
		}
	}
	return sup
}

// RogueBuildRunSections 按 RoguesectionData（initSection + sectionPct）为章节生成有序小节列表。
func RogueBuildRunSections(cfg *config.ConfigManager, chapterID int32, rnd *mathrand.Rand) []int32 {
	ids := cfg.RogueSections(chapterID)
	if len(ids) == 0 {
		return nil
	}
	if rnd == nil {
		rnd = RogueNewRand(0)
	}
	var initSec int32
	rest := make([]int32, 0, len(ids))
	for _, id := range ids {
		sec, ok := cfg.RogueSection(id)
		if !ok || sec == nil {
			continue
		}
		if sec.InitSection == 1 && initSec == 0 {
			initSec = id
			continue
		}
		pct := sec.SectionPct
		if pct <= 0 || pct >= 100 || rnd.Int31n(100) < pct {
			rest = append(rest, id)
		}
	}
	sort.Slice(rest, func(i, j int) bool { return rest[i] < rest[j] })
	out := make([]int32, 0, len(ids))
	if initSec > 0 {
		out = append(out, initSec)
	}
	out = append(out, rest...)
	return out
}

// RogueGenerateSectionNodes 根据 RoguesectionData.nodeNum 与 nodePool/2/3 生成该节的候选节点 ID 列表。
func RogueGenerateSectionNodes(cfg *config.ConfigManager, sectionID int32, rnd *mathrand.Rand) []int32 {
	sec, ok := cfg.RogueSection(sectionID)
	if !ok || sec == nil {
		return nil
	}
	if rnd == nil {
		rnd = RogueNewRand(0)
	}
	pools := make([][]int32, 0, 3)
	for _, poolIDs := range [][]int32{sec.NodePool, sec.NodePool2, sec.NodePool3} {
		var combined []int32
		for _, pid := range poolIDs {
			combined = append(combined, cfg.RogueNodesInPool(pid)...)
		}
		if len(combined) > 0 {
			pools = append(pools, combined)
		}
	}
	if len(pools) == 0 {
		return nil
	}

	target := sec.NodeNumMin
	if sec.NodeNumMax > sec.NodeNumMin {
		target += rnd.Int31n(sec.NodeNumMax - sec.NodeNumMin + 1)
	}
	if target <= 0 {
		target = int32(len(pools))
	}

	// 单池多节点（典型为 initSection=100200：nodePool={1100} 共 3 个初始节点，nodeNum={3,3}）
	if len(pools) == 1 && target > 1 {
		pool := append([]int32(nil), pools[0]...)
		if sec.InitSection == 1 && int32(len(pool)) <= target {
			sort.Slice(pool, func(i, j int) bool { return pool[i] < pool[j] })
			return pool
		}
		rnd.Shuffle(len(pool), func(i, j int) { pool[i], pool[j] = pool[j], pool[i] })
		if int32(len(pool)) > target {
			pool = pool[:target]
		}
		return pool
	}

	// 多池各抽 1 个；若池数量多于 target（如 100218 节 nodeNum={2,2} 但配置了 3 个池），随机选 target 个池
	chosenPools := make([]int, len(pools))
	for i := range pools {
		chosenPools[i] = i
	}
	if int32(len(chosenPools)) > target {
		rnd.Shuffle(len(chosenPools), func(i, j int) { chosenPools[i], chosenPools[j] = chosenPools[j], chosenPools[i] })
		chosenPools = chosenPools[:target]
		sort.Ints(chosenPools)
	}
	out := make([]int32, 0, len(chosenPools))
	for _, pi := range chosenPools {
		cand := pools[pi]
		out = append(out, cand[rnd.Intn(len(cand))])
	}
	return out
}

// RogueRollEventGroupForNode 为指定节点按 RogueeventgroupData.eventWeight 权重抽取事件组。
func RogueRollEventGroupForNode(cfg *config.ConfigManager, nodeID int32, rnd *mathrand.Rand) *config.RogueEventGroupConfig {
	nodeCfg, ok := cfg.RogueNode(nodeID)
	if !ok || nodeCfg == nil {
		return nil
	}
	if nodeCfg.CertainEventID > 0 {
		if eg, ok := cfg.RogueEventGroup(nodeCfg.CertainEventID); ok {
			return eg
		}
	}
	list := cfg.RogueEventGroupsInPool(nodeID)
	if len(list) == 0 {
		return nil
	}
	if rnd == nil {
		rnd = RogueNewRand(0)
	}
	var total int32
	for _, eg := range list {
		if eg != nil && eg.EventWeight > 0 {
			total += eg.EventWeight
		}
	}
	if total <= 0 {
		return list[rnd.Intn(len(list))]
	}
	roll := rnd.Int31n(total)
	var acc int32
	for _, eg := range list {
		if eg == nil || eg.EventWeight <= 0 {
			continue
		}
		acc += eg.EventWeight
		if roll < acc {
			return eg
		}
	}
	return list[0]
}

// rogueSupportGroupWeightBoost 从配表 RogueuniqueincreaseData_Xls 查询对应职业流派的权重增幅常量
// （201001..201005 均配置为 effectInfo.weight=40；RoguesupportagData_Xls 与 RogueconfigData_Xls
// 未单独定义支援战姬权重列，故复用配表既有职业超频增幅常量）。
func rogueSupportGroupWeightBoost(cfg *config.ConfigManager, skillGroup int32) int32 {
	if cfg == nil || skillGroup <= 0 {
		return 0
	}
	for _, ui := range cfg.RogueAllUniqueIncreases() {
		if ui != nil && ui.EffectGroup == skillGroup && ui.EffectWeight > 0 {
			return ui.EffectWeight
		}
	}
	for _, ui := range cfg.RogueAllUniqueIncreases() {
		if ui != nil && ui.EffectGroup > 0 && ui.EffectWeight > 0 {
			return ui.EffectWeight
		}
	}
	return 0
}

// RogueBlessWeightBoostByGroup 统计当前局内持有的增幅核心（201001..201005）
// 与当前支援战姬（RoguesupportagData.skillGroup）对指定祝福流派的额外权重。
func RogueBlessWeightBoostByGroup(cfg *config.ConfigManager, st *model.RogueState) map[int32]int32 {
	boost := make(map[int32]int32, 6)
	if cfg == nil || st == nil {
		return boost
	}
	for _, coreID := range st.RunCores {
		c, ok := cfg.RogueUniqueIncrease(coreID)
		if !ok || c == nil || c.EffectGroup <= 0 || c.EffectWeight <= 0 {
			continue
		}
		boost[c.EffectGroup] += c.EffectWeight
	}
	if st.SupportID > 0 {
		if sup, ok := cfg.RogueSupportAG(st.SupportID); ok && sup != nil && sup.SkillGroup > 0 {
			if w := rogueSupportGroupWeightBoost(cfg, sup.SkillGroup); w > 0 {
				boost[sup.SkillGroup] += w
			}
		}
	}
	return boost
}

func weightedPickIntsNoReplace(items []int32, weights []int32, count int32, rnd *mathrand.Rand) []int32 {
	if count <= 0 || len(items) == 0 {
		return nil
	}
	if int(count) >= len(items) {
		out := append([]int32(nil), items...)
		rnd.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
		return out
	}
	poolItems := append([]int32(nil), items...)
	poolWeights := append([]int32(nil), weights...)
	out := make([]int32, 0, count)
	for int32(len(out)) < count && len(poolItems) > 0 {
		var sum int32
		for _, w := range poolWeights {
			if w > 0 {
				sum += w
			}
		}
		idx := 0
		if sum <= 0 {
			idx = rnd.Intn(len(poolItems))
		} else {
			r := rnd.Int31n(sum)
			var acc int32
			for i, w := range poolWeights {
				if w <= 0 {
					continue
				}
				acc += w
				if r < acc {
					idx = i
					break
				}
			}
		}
		out = append(out, poolItems[idx])
		poolItems = append(poolItems[:idx], poolItems[idx+1:]...)
		poolWeights = append(poolWeights[:idx], poolWeights[idx+1:]...)
	}
	return out
}

// RogueBuildEventParamState 根据 RogueeventData 为单个事件生成权威候选（祝福/奇物/丢弃/升级列表）。
func RogueBuildEventParamState(cfg *config.ConfigManager, st *model.RogueState, eventID int32, rnd *mathrand.Rand) *model.RogueEventParamState {
	return rogueBuildEventParamStateEx(cfg, st, eventID, rnd, nil, nil)
}

func rogueBuildEventParamStateEx(cfg *config.ConfigManager, st *model.RogueState, eventID int32, rnd *mathrand.Rand, excludeBless, excludeCores map[int32]bool) *model.RogueEventParamState {
	if rnd == nil {
		rnd = RogueNewRand(0)
	}
	p := &model.RogueEventParamState{EventID: eventID}
	ev, ok := cfg.RogueEvent(eventID)
	if !ok || ev == nil {
		return p
	}
	switch ev.EventType {
	case 4: // GetBless
		minStar, maxStar := int32(1), int32(3)
		if len(ev.EventParm2) >= 1 {
			minStar = ev.EventParm2[0]
		}
		if len(ev.EventParm2) >= 2 {
			maxStar = ev.EventParm2[1]
		} else if len(ev.EventParm2) == 1 {
			maxStar = minStar
		}
		wantCount := int32(3)
		if len(ev.EventParm3) >= 1 && ev.EventParm3[0] > 0 {
			wantCount = ev.EventParm3[0]
		}
		boost := RogueBlessWeightBoostByGroup(cfg, st)
		unownedFresh, unownedFreshW := []int32{}, []int32{}
		unownedUsed, unownedUsedW := []int32{}, []int32{}
		ownedFresh, ownedFreshW := []int32{}, []int32{}
		ownedUsed, ownedUsedW := []int32{}, []int32{}
		for _, sg := range cfg.RogueAllSkillGroups() {
			if sg == nil {
				continue
			}
			if len(ev.EventParm1) > 0 && !containsInt32Rogue(ev.EventParm1, sg.Group) {
				continue
			}
			if sg.Star < minStar || sg.Star > maxStar {
				continue
			}
			w := int32(100) + boost[sg.Group]
			used := excludeBless != nil && excludeBless[sg.ID]
			if containsInt32Rogue(st.BlessList, sg.ID) {
				if used {
					ownedUsed = append(ownedUsed, sg.ID)
					ownedUsedW = append(ownedUsedW, w)
				} else {
					ownedFresh = append(ownedFresh, sg.ID)
					ownedFreshW = append(ownedFreshW, w)
				}
			} else {
				if used {
					unownedUsed = append(unownedUsed, sg.ID)
					unownedUsedW = append(unownedUsedW, w)
				} else {
					unownedFresh = append(unownedFresh, sg.ID)
					unownedFreshW = append(unownedFreshW, w)
				}
			}
		}
		picked := weightedPickIntsNoReplace(unownedFresh, unownedFreshW, wantCount, rnd)
		if int32(len(picked)) < wantCount && len(ownedFresh) > 0 {
			more := weightedPickIntsNoReplace(ownedFresh, ownedFreshW, wantCount-int32(len(picked)), rnd)
			picked = append(picked, more...)
		}
		if int32(len(picked)) < wantCount && len(unownedUsed) > 0 {
			more := weightedPickIntsNoReplace(unownedUsed, unownedUsedW, wantCount-int32(len(picked)), rnd)
			picked = append(picked, more...)
		}
		if int32(len(picked)) < wantCount && len(ownedUsed) > 0 {
			more := weightedPickIntsNoReplace(ownedUsed, ownedUsedW, wantCount-int32(len(picked)), rnd)
			picked = append(picked, more...)
		}
		p.ParamList = picked

	case 5: // GetQiWu
		wantCount := int32(3)
		if len(ev.EventParm2) >= 1 && ev.EventParm2[0] > 0 {
			wantCount = ev.EventParm2[0]
		}
		unownedFresh, unownedFreshW := []int32{}, []int32{}
		unownedUsed, unownedUsedW := []int32{}, []int32{}
		ownedFresh, ownedFreshW := []int32{}, []int32{}
		ownedUsed, ownedUsedW := []int32{}, []int32{}
		for _, ui := range cfg.RogueAllUniqueIncreases() {
			if ui == nil {
				continue
			}
			if len(ev.EventParm1) > 0 && !containsInt32Rogue(ev.EventParm1, ui.FunctionGroup) {
				continue
			}
			used := excludeCores != nil && excludeCores[ui.ID]
			if containsInt32Rogue(st.RunCores, ui.ID) {
				if used {
					ownedUsed = append(ownedUsed, ui.ID)
					ownedUsedW = append(ownedUsedW, 100)
				} else {
					ownedFresh = append(ownedFresh, ui.ID)
					ownedFreshW = append(ownedFreshW, 100)
				}
			} else {
				if used {
					unownedUsed = append(unownedUsed, ui.ID)
					unownedUsedW = append(unownedUsedW, 100)
				} else {
					unownedFresh = append(unownedFresh, ui.ID)
					unownedFreshW = append(unownedFreshW, 100)
				}
			}
		}
		picked := weightedPickIntsNoReplace(unownedFresh, unownedFreshW, wantCount, rnd)
		if int32(len(picked)) < wantCount && len(ownedFresh) > 0 {
			more := weightedPickIntsNoReplace(ownedFresh, ownedFreshW, wantCount-int32(len(picked)), rnd)
			picked = append(picked, more...)
		}
		if int32(len(picked)) < wantCount && len(unownedUsed) > 0 {
			more := weightedPickIntsNoReplace(unownedUsed, unownedUsedW, wantCount-int32(len(picked)), rnd)
			picked = append(picked, more...)
		}
		if int32(len(picked)) < wantCount && len(ownedUsed) > 0 {
			more := weightedPickIntsNoReplace(ownedUsed, ownedUsedW, wantCount-int32(len(picked)), rnd)
			picked = append(picked, more...)
		}
		p.ParamList = picked

	case 6: // AbandonBless（严格遵守 eventParm1/eventParm2 流派与星级条件，无匹配时不回退低星）
		wantCount := int32(1)
		if len(ev.EventParm3) >= 1 && ev.EventParm3[0] > 0 {
			wantCount = ev.EventParm3[0]
		}
		cands := filterOwnedBlessings(cfg, st, ev.EventParm1, ev.EventParm2, false)
		p.ParamBlessList = pickBlessBeans(cands, wantCount, rnd)

	case 7: // AbandonQiWu
		wantCount := int32(1)
		if len(ev.EventParm1) >= 1 && ev.EventParm1[0] > 0 {
			wantCount = ev.EventParm1[0]
		}
		w := make([]int32, len(st.RunCores))
		for i := range w {
			w[i] = 100
		}
		p.ParamList = weightedPickIntsNoReplace(st.RunCores, w, wantCount, rnd)

	case 10: // UpBless（严格遵守 eventParm1/eventParm2 流派与星级条件，无匹配时不回退低星）
		wantCount := int32(1)
		if len(ev.EventParm3) >= 1 && ev.EventParm3[0] > 0 {
			wantCount = ev.EventParm3[0]
		}
		cands := filterOwnedBlessings(cfg, st, ev.EventParm1, ev.EventParm2, true)
		p.ParamBlessList = pickBlessBeans(cands, wantCount, rnd)
	}
	return p
}

func rogueBlessMaxTier(cfg *config.ConfigManager, sg *config.RogueSkillGroupConfig) int32 {
	if sg == nil {
		return 1
	}
	if cfg != nil {
		if mt := cfg.RogueSkillGroupMaxTier(sg.ID); mt > 0 {
			return mt
		}
	}
	if sg.ChangeAvailable == 1 {
		if sg.Star >= 3 {
			return 3
		}
		return 2
	}
	return 1
}

func filterOwnedBlessings(cfg *config.ConfigManager, st *model.RogueState, groups, starRange []int32, onlyUpgradeable bool) []*model.RogueBlessBeanState {
	if st == nil || len(st.BlessList) == 0 {
		return nil
	}
	minStar, maxStar := int32(1), int32(3)
	if len(starRange) >= 1 {
		minStar = starRange[0]
		maxStar = minStar
	}
	if len(starRange) >= 2 {
		maxStar = starRange[1]
	}
	out := make([]*model.RogueBlessBeanState, 0, len(st.BlessList))
	for _, id := range st.BlessList {
		sg, ok := cfg.RogueSkillGroup(id)
		if !ok || sg == nil {
			continue
		}
		if len(groups) > 0 && !containsInt32Rogue(groups, sg.Group) {
			continue
		}
		if len(starRange) > 0 && (sg.Star < minStar || sg.Star > maxStar) {
			continue
		}
		curType := int32(0)
		if st.BlessTypes != nil {
			curType = st.BlessTypes[id]
		}
		if onlyUpgradeable {
			maxTier := rogueBlessMaxTier(cfg, sg)
			if curType >= maxTier {
				continue
			}
		}
		out = append(out, &model.RogueBlessBeanState{ID: id, Type: curType})
	}
	return out
}

func pickBlessBeans(cands []*model.RogueBlessBeanState, count int32, rnd *mathrand.Rand) []*model.RogueBlessBeanState {
	if count <= 0 || len(cands) == 0 {
		return nil
	}
	cp := make([]*model.RogueBlessBeanState, len(cands))
	for i, c := range cands {
		b := *c
		cp[i] = &b
	}
	rnd.Shuffle(len(cp), func(i, j int) { cp[i], cp[j] = cp[j], cp[i] })
	if int32(len(cp)) > count {
		cp = cp[:count]
	}
	return cp
}

// rogueEventSeqIsValid 按事件序列的前置条件计算 BranchIsValid / GroupEventIsValid：
//   - eventType=6 (AbandonBless) / 10 (UpBless): 必须存在至少 1 个满足流派+星级+可升级条件的已持有祝福；
//   - eventType=7 (AbandonQiWu): 必须至少持有 1 个局内增幅核心；
//   - eventType=9 (AbandonRogueConst): 当前 1803 肉鸽币余额必须 >= 该分支/事件组累计扣币额。
func rogueEventSeqIsValid(cfg *config.ConfigManager, params []*model.RogueEventParamState, coinBalance int32) bool {
	if cfg == nil {
		return true
	}
	var needCoin int32
	for _, p := range params {
		if p == nil {
			continue
		}
		ev, ok := cfg.RogueEvent(p.EventID)
		if !ok || ev == nil {
			continue
		}
		switch ev.EventType {
		case 6, 10:
			if len(p.ParamBlessList) == 0 {
				return false
			}
		case 7:
			if len(p.ParamList) == 0 {
				return false
			}
		case 9:
			if len(ev.EventParm1) > 0 && ev.EventParm1[0] > 0 {
				needCoin += ev.EventParm1[0]
			}
		}
	}
	if needCoin > 0 && coinBalance < needCoin {
		return false
	}
	return true
}

func buildRogueEventParamChain(cfg *config.ConfigManager, st *model.RogueState, evIDs []int32, rnd *mathrand.Rand) []*model.RogueEventParamState {
	usedBless := make(map[int32]bool)
	usedCores := make(map[int32]bool)
	out := make([]*model.RogueEventParamState, 0, len(evIDs))
	for _, evID := range evIDs {
		p := rogueBuildEventParamStateEx(cfg, st, evID, rnd, usedBless, usedCores)
		out = append(out, p)
		if ev, ok := cfg.RogueEvent(evID); ok && ev != nil {
			switch ev.EventType {
			case 4:
				for _, bid := range p.ParamList {
					usedBless[bid] = true
				}
			case 5:
				for _, cid := range p.ParamList {
					usedCores[cid] = true
				}
			}
		}
	}
	return out
}

// RogueBuildCurNodeState 在 ConfirmNode 选定 nodeID 后生成完整的运行期 RogueNodeState（默认余额按 0 校验）。
func RogueBuildCurNodeState(cfg *config.ConfigManager, st *model.RogueState, nodeID int32, rnd *mathrand.Rand) *model.RogueNodeState {
	return RogueBuildCurNodeStateWithCoin(cfg, st, nodeID, 0, rnd)
}

// RogueBuildCurNodeStateWithCoin 在 ConfirmNode 选定 nodeID 后按当前 1803 肉鸽币余额与局内祝福/奇物状态
// 生成完整的运行期 RogueNodeState（含真实 GroupEventIsValid / BranchIsValid 及多步链去重候选）。
func RogueBuildCurNodeStateWithCoin(cfg *config.ConfigManager, st *model.RogueState, nodeID int32, coinBalance int32, rnd *mathrand.Rand) *model.RogueNodeState {
	eg := RogueRollEventGroupForNode(cfg, nodeID, rnd)
	node := &model.RogueNodeState{ID: nodeID}
	if eg == nil {
		node.GroupEventIsValid = true
		return node
	}
	node.NodeEventID = eg.ID
	if eg.EventType == 1 {
		if len(eg.EventParm1) > 0 {
			node.GroupEventID = eg.EventParm1[0]
		}
		node.GroupParams = buildRogueEventParamChain(cfg, st, eg.EventParm1, rnd)
		node.GroupEventIsValid = rogueEventSeqIsValid(cfg, node.GroupParams, coinBalance)
		return node
	}

	// eventType 2/3: 分支事件组（非空 eventParm1/2/3 各为一条可选分支）
	branchRaw := [][]int32{eg.EventParm1, eg.EventParm2, eg.EventParm3}
	var branchID int32
	for _, evIDs := range branchRaw {
		if len(evIDs) == 0 {
			continue
		}
		branchID++
		params := buildRogueEventParamChain(cfg, st, evIDs, rnd)
		br := &model.RogueBranchState{
			BranchID:      branchID,
			GroupEventID:  evIDs[0],
			GroupParams:   params,
			BranchIsValid: rogueEventSeqIsValid(cfg, params, coinBalance),
		}
		node.BranchEvents = append(node.BranchEvents, br)
	}
	return node
}

// RogueGrantBlessToRun 为当前探索赋予祝福（含永久图鉴登记），并判断是否触发支援战姬 3 祝福进阶三选一。
func RogueGrantBlessToRun(cfg *config.ConfigManager, st *model.RogueState, blessID int32) {
	if cfg == nil || st == nil || blessID <= 0 {
		return
	}
	if _, ok := cfg.RogueSkillGroup(blessID); !ok {
		return
	}
	if !containsInt32Rogue(st.BlessList, blessID) {
		st.BlessList = append(st.BlessList, blessID)
		if st.BlessTypes == nil {
			st.BlessTypes = make(map[int32]int32)
		}
		st.BlessTypes[blessID] = 0
	}
	st.Buffs = appendUniqueInt32Rogue(st.Buffs, blessID)
	RogueCheckSupportUpgradeTrigger(cfg, st)
}

// RogueCheckSupportUpgradeTrigger 检查当前支援战姬所属流派是否收集满 upgradeCondition(3) 个祝福并首次触发进阶三选一。
func RogueCheckSupportUpgradeTrigger(cfg *config.ConfigManager, st *model.RogueState) {
	if cfg == nil || st == nil || st.SupportID <= 0 || st.SupportAGPendingUpgrade {
		return
	}
	base := RogueFindBaseSupportID(cfg, st.SupportID)
	if base == nil || base.UpgradeCondition <= 0 || len(base.UpgradeID) == 0 {
		return
	}
	if containsInt32Rogue(st.UpgradedSupportGroups, base.Group) {
		return
	}
	var matchCount int32
	for _, bid := range st.BlessList {
		if sg, ok := cfg.RogueSkillGroup(bid); ok && sg != nil && sg.Group == base.SkillGroup {
			matchCount++
		}
	}
	if matchCount >= base.UpgradeCondition {
		st.SupportAGPendingUpgrade = true
		st.SupportUpgradeIDs = append([]int32(nil), base.UpgradeID...)
		st.UpgradedSupportGroups = appendUniqueInt32Rogue(st.UpgradedSupportGroups, base.Group)
	}
}

// RogueRemoveBlessFromRun 从本局祝福列表与层级映射中移除指定祝福。
func RogueRemoveBlessFromRun(st *model.RogueState, blessID int32) bool {
	if st == nil || blessID <= 0 {
		return false
	}
	idx := -1
	for i, id := range st.BlessList {
		if id == blessID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false
	}
	st.BlessList = append(st.BlessList[:idx], st.BlessList[idx+1:]...)
	delete(st.BlessTypes, blessID)
	return true
}

// RogueGrantCoreToRun 赋予增幅核心（奇物）到当前局与永久图鉴，并返回该奇物附带的立刻获币数（301001..301003）。
func RogueGrantCoreToRun(cfg *config.ConfigManager, st *model.RogueState, coreID int32) (bonusCoin int32) {
	if cfg == nil || st == nil || coreID <= 0 {
		return 0
	}
	coreCfg, ok := cfg.RogueUniqueIncrease(coreID)
	if !ok || coreCfg == nil {
		return 0
	}
	st.RunCores = appendUniqueInt32Rogue(st.RunCores, coreID)
	if coreCfg.CodexShow == 1 {
		st.Cores = appendUniqueInt32Rogue(st.Cores, coreID)
	}
	return coreCfg.EffectGetCoin
}

// RogueRemoveCoreFromRun 从当前局中移除指定奇物。
func RogueRemoveCoreFromRun(st *model.RogueState, coreID int32) bool {
	if st == nil || coreID <= 0 {
		return false
	}
	for i, id := range st.RunCores {
		if id == coreID {
			st.RunCores = append(st.RunCores[:i], st.RunCores[i+1:]...)
			return true
		}
	}
	return false
}

// RogueUpgradeBlessByEvent 执行事件类升级（10 UpBless：升级到下一形态并按 star 返回变更结果）。
func RogueUpgradeBlessByEvent(cfg *config.ConfigManager, st *model.RogueState, blessID int32) *pb.RogueBlessEnhancedBean {
	if cfg == nil || st == nil || !containsInt32Rogue(st.BlessList, blessID) {
		return nil
	}
	sg, ok := cfg.RogueSkillGroup(blessID)
	if !ok || sg == nil {
		return nil
	}
	if st.BlessTypes == nil {
		st.BlessTypes = make(map[int32]int32)
	}
	before := st.BlessTypes[blessID]
	after := before + 1
	maxTier := rogueBlessMaxTier(cfg, sg)
	if after > maxTier {
		after = maxTier
	}
	st.BlessTypes[blessID] = after
	return &pb.RogueBlessEnhancedBean{
		BlessID:    blessID,
		BeforeType: before,
		AfterType:  after,
	}
}

// RogueShopUpgradeBless 执行祝福强化商店（350007）：
// change=false: type==0 -> 升到 type=1（或若 changeAvailable==1 可随机/选定分支 1..maxTier），扣 UpdateCost；
// change=true:  需 changeAvailable==1 且 type>0 -> 切换分支，扣 ChangeCost。
func RogueShopUpgradeBless(cfg *config.ConfigManager, st *model.RogueState, blessID int32, change bool, rnd *mathrand.Rand) (cost int32, bean *pb.RogueBlessEnhancedBean, ok bool) {
	if cfg == nil || st == nil || !containsInt32Rogue(st.BlessList, blessID) {
		return 0, nil, false
	}
	sg, exists := cfg.RogueSkillGroup(blessID)
	if !exists || sg == nil {
		return 0, nil, false
	}
	if st.BlessTypes == nil {
		st.BlessTypes = make(map[int32]int32)
	}
	before := st.BlessTypes[blessID]
	maxTier := rogueBlessMaxTier(cfg, sg)
	if !change {
		if before > 0 {
			return 0, nil, false
		}
		after := int32(1)
		if maxTier > 1 {
			if rnd == nil {
				rnd = RogueNewRand(0)
			}
			after = 1 + rnd.Int31n(maxTier)
		}
		return sg.UpdateCost, &pb.RogueBlessEnhancedBean{
			BlessID:    blessID,
			BeforeType: before,
			AfterType:  after,
		}, true
	}
	// change == true: 需 changeAvailable == 1 且当前已处于强化状态 (>0)
	if sg.ChangeAvailable != 1 || before <= 0 || maxTier < 2 {
		return 0, nil, false
	}
	cands := make([]int32, 0, maxTier-1)
	for t := int32(1); t <= maxTier; t++ {
		if t != before {
			cands = append(cands, t)
		}
	}
	if rnd == nil {
		rnd = RogueNewRand(0)
	}
	after := cands[rnd.Intn(len(cands))]
	return sg.ChangeCost, &pb.RogueBlessEnhancedBean{
		BlessID:    blessID,
		BeforeType: before,
		AfterType:  after,
	}, true
}

// RogueBlessRefundCoin 计算 14 SoldBless 退回肉鸽币数量（对齐 UIRogueSaleBlessngCtrl.lua:144: (eventParm1[0] * 0.1) * getCost）。
func RogueBlessRefundCoin(cfg *config.ConfigManager, ev *config.RogueEventConfig, blessIDs []int32) int32 {
	if cfg == nil || ev == nil {
		return 0
	}
	rateTenths := int32(10)
	if len(ev.EventParm1) > 0 && ev.EventParm1[0] > 0 {
		rateTenths = ev.EventParm1[0]
	}
	var sum int32
	seen := make(map[int32]bool, len(blessIDs))
	for _, bid := range blessIDs {
		if bid <= 0 || seen[bid] {
			continue
		}
		seen[bid] = true
		if sg, ok := cfg.RogueSkillGroup(bid); ok && sg != nil && sg.GetCost > 0 {
			sum += (sg.GetCost * rateTenths) / 10
		}
	}
	return sum
}

// RogueBuildRecoverTeamList 合并局内已记录的 AG 残血状态与当前 71 号编队（新入队战姬默认 100% HP）。
func RogueBuildRecoverTeamList(st *model.RogueState, squadAGIDs []int32) []*model.RogueAGHP {
	hpMap := make(map[int32]int32, len(st.Ags)+len(squadAGIDs))
	order := make([]int32, 0, len(st.Ags)+len(squadAGIDs))
	if st != nil {
		for _, a := range st.Ags {
			if a == nil || a.AgID <= 0 {
				continue
			}
			if _, seen := hpMap[a.AgID]; !seen {
				order = append(order, a.AgID)
			}
			hpMap[a.AgID] = a.HP
		}
	}
	for _, agID := range squadAGIDs {
		if agID <= 0 {
			continue
		}
		if _, seen := hpMap[agID]; !seen {
			order = append(order, agID)
			hpMap[agID] = 100
		}
	}
	out := make([]*model.RogueAGHP, 0, len(order))
	for _, agID := range order {
		out = append(out, &model.RogueAGHP{AgID: agID, HP: hpMap[agID]})
	}
	return out
}

// RogueApplyLossHP 执行事件 12 LossHP：存活战姬按百分比扣血（最低保留 1%）。
func RogueApplyLossHP(st *model.RogueState, squadAGIDs []int32, pct int32) {
	if st == nil || pct <= 0 {
		return
	}
	list := RogueBuildRecoverTeamList(st, squadAGIDs)
	for _, a := range list {
		if a.HP <= 0 {
			continue
		}
		a.HP -= pct
		if a.HP < RogueMinBattleRemainHP {
			a.HP = RogueMinBattleRemainHP
		}
	}
	st.Ags = list
}

// RogueApplyRecoverHP 执行事件 13 RecoverHP：存活战姬按百分比回血（上限 100%）。
func RogueApplyRecoverHP(st *model.RogueState, squadAGIDs []int32, pct int32) {
	if st == nil || pct <= 0 {
		return
	}
	list := RogueBuildRecoverTeamList(st, squadAGIDs)
	for _, a := range list {
		if a.HP <= 0 {
			continue
		}
		a.HP += pct
		if a.HP > 100 {
			a.HP = 100
		}
	}
	st.Ags = list
}

// RogueAdvanceNodeOrSection 完成当前节点（记入 FinishedNodes），推进到 runSectionIDs 下一节；
// 若已是最后一节则返回 completedChapter=true。
func RogueAdvanceNodeOrSection(cfg *config.ConfigManager, st *model.RogueState, rnd *mathrand.Rand) (completedChapter bool) {
	if st == nil {
		return false
	}
	if st.CurNodeID > 0 {
		st.FinishedNodes = appendUniqueInt32Rogue(st.FinishedNodes, st.CurNodeID)
	}
	if st.CurSectionID > 0 {
		st.WinSections = appendUniqueInt32Rogue(st.WinSections, st.CurSectionID)
		// 记录该节实际选中的节点，供 350000/350001 的已通小节回填 curNode（客户端画连线用）。
		if st.CurNodeID > 0 {
			if st.WinSectionNodes == nil {
				st.WinSectionNodes = make(map[int32]int32)
			}
			st.WinSectionNodes[st.CurSectionID] = st.CurNodeID
		}
	}
	st.CurNodeID = 0
	st.CurNode = nil

	var nextSec int32
	if len(st.RunSectionIDs) > 0 {
		for i, id := range st.RunSectionIDs {
			if id == st.CurSectionID && i+1 < len(st.RunSectionIDs) {
				nextSec = st.RunSectionIDs[i+1]
				break
			}
		}
	} else if st.CurChapterID > 0 {
		ids := cfg.RogueSections(st.CurChapterID)
		for i, id := range ids {
			if id == st.CurSectionID && i+1 < len(ids) {
				nextSec = ids[i+1]
				break
			}
		}
	}
	if nextSec == 0 {
		return true
	}
	st.CurSectionID = nextSec
	if st.SectionNodes == nil {
		st.SectionNodes = make(map[int32][]int32)
	}
	st.SectionNodes[nextSec] = RogueGenerateSectionNodes(cfg, nextSec, rnd)
	return false
}

// RogueActiveBattleEventID 返回当前待战斗事件 ID（仅当当前节点尚未完成且挂有 eventType 1..3 的战斗事件时有效）。
func RogueActiveBattleEventID(cfg *config.ConfigManager, st *model.RogueState) (eventID int32, battleID int32, ok bool) {
	if cfg == nil || st == nil || st.CurChapterID <= 0 || st.CurNode == nil {
		return 0, 0, false
	}
	eg, exists := cfg.RogueEventGroup(st.CurNode.NodeEventID)
	if !exists || eg == nil {
		return 0, 0, false
	}
	var params []*model.RogueEventParamState
	var finished []int32
	if eg.EventType == 1 {
		params = st.CurNode.GroupParams
		finished = st.CurNode.FinishGroup
	} else {
		br := findBranchByID(st.CurNode, st.CurNode.BranchID)
		if br == nil {
			return 0, 0, false
		}
		params = br.GroupParams
		finished = br.FinishGroup
	}
	for _, p := range params {
		if p == nil || containsInt32Rogue(finished, p.EventID) {
			continue
		}
		ev, evOk := cfg.RogueEvent(p.EventID)
		if evOk && ev != nil && ev.EventType >= 1 && ev.EventType <= 3 && len(ev.EventParm1) > 0 {
			return p.EventID, ev.EventParm1[0], true
		}
		break
	}
	return 0, 0, false
}

func findBranchByID(node *model.RogueNodeState, branchID int32) *model.RogueBranchState {
	if node == nil || branchID <= 0 {
		return nil
	}
	for _, br := range node.BranchEvents {
		if br != nil && br.BranchID == branchID {
			return br
		}
	}
	return nil
}

// RogueFinalizeRunClearOrQuit 清算一局结束（通关 Exit=17 或主动放弃 QuitChapterSettle=350018）。
func RogueFinalizeRunClearOrQuit(cfg *config.ConfigManager, st *model.RogueState, cleared bool, now time.Time) (settledChapter int32, runBless []*pb.RogueBless, runCores []int32, runPoints int32) {
	settledChapter = st.CurChapterID
	runPoints = st.RunPoints
	for _, bid := range st.BlessList {
		t := int32(0)
		if st.BlessTypes != nil {
			t = st.BlessTypes[bid]
		}
		runBless = append(runBless, &pb.RogueBless{ID: bid, Type: t})
	}
	runCores = append([]int32(nil), st.RunCores...)

	if cleared && st.CurChapterID > 0 {
		if st.ChapterStatus == nil {
			st.ChapterStatus = make(map[int32]int32)
		}
		st.ChapterStatus[st.CurChapterID] = RogueChapterCleared
		RogueSyncChapterUnlocks(cfg, st)
		RogueSyncSupportUnlocks(cfg, st)
	}

	g := cfg.RogueGlobal()
	cd := g.RogueCD
	if cd <= 0 {
		cd = 300
	}
	st.CD = int32(now.Unix()) + cd

	// 清除局内运行态（保留永久图鉴 Buffs/Cores/HandBooks、周积分 ClaimedPoint、CD 等）
	st.CurChapterID = 0
	st.CurSectionID = 0
	st.CurNodeID = 0
	st.CurNode = nil
	st.RunSectionIDs = nil
	st.SectionNodes = nil
	st.FinishedNodes = nil
	st.WinSections = nil
	st.WinSectionNodes = nil
	st.BlessList = nil
	st.BlessTypes = nil
	st.RunCores = nil
	st.RunPoints = 0
	st.Ags = nil
	st.RecoverStore = nil
	st.SupportID = 0
	st.IsSetSupportAG = false
	st.SupportAGPendingUpgrade = false
	st.SupportUpgradeIDs = nil
	st.UpgradedSupportGroups = nil
	st.PendingBattle = nil
	return settledChapter, runBless, runCores, runPoints
}
