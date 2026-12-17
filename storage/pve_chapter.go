package storage

import (
	"fmt"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/model"
	"server/pb"
)

// chapter3SectionOrder 由配表计算第三章游玩顺序（纯计算，不写全局状态）。
// cfg 为 nil 或该章无关卡时返回 nil。
//
// 【t245 修复】顺序必须按地图坐标 sectionPosX 升序，不能按 id 升序：
// 第三章的剧情关 id 是 169002xx、战斗关是 161002xx，纯 id 排序会把
// 3-故事2(16900202) 排到 3-2(16100202) 之后。实机后果：3-1 通关后
// unlockNextSection 点亮的是 3-2，而 3-2 的 plotlock=16900202 仍 Lock，
// 客户端 RefreshSectionGrid 又只为非 Lock 节点建格子 —— 剧情节点根本不显示，
// 玩家点 3-2 只会弹「请先阅读前置剧情关：3-故事2」，形成死锁。
//
// 第三章真实游玩顺序（SectionData_Xls sectionPosX）：
//
//	3-故事1(0) → 3-1(300) → 3-故事2(550) → 3-2(700) → 3-3(1100) → …
//
// 同 x 时按 sectionPosY、再按 id 兜底；支线/特殊关（branchType!=0）不进链。
// 若配表缺坐标列（旧导出全 0），退回历史口径：剧情首关提前 + 其余 id 升序。
func chapter3SectionOrder(cfg *config.ConfigManager) []int32 {
	if cfg == nil {
		return nil
	}
	ids := cfg.GetChapterSectionIDs(30010003)
	if len(ids) == 0 {
		return nil
	}
	type chapterNode struct {
		id   int32
		x, y float64
	}
	nodes := make([]chapterNode, 0, len(ids))
	hasPos := false
	for _, id := range ids {
		sec, ok := cfg.GetSection(id)
		if !ok || sec == nil {
			continue
		}
		// 支线/特殊关（SectionData_Xls.branchType!=0，如 S3-1..S3-3 = 16100221..16100223）
		// 不属于主线解锁链：客户端章节列表不按主线推进它们，第二章字面量顺序表同样
		// 只收录 16 关（该章配表 19 行）。
		if sec.BranchType != 0 {
			continue
		}
		nodes = append(nodes, chapterNode{id: id, x: sec.SectionPosX, y: sec.SectionPosY})
		if sec.SectionPosX != 0 || sec.SectionPosY != 0 {
			hasPos = true
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	if !hasPos {
		// 配表缺 sectionPosX/Y：退回旧口径（剧情首关提前 + 其余 id 升序）。
		opener := int32(0)
		for _, n := range nodes {
			sec, _ := cfg.GetSection(n.id)
			if sec != nil && sec.SectionType == 2 && (opener == 0 || n.id < opener) {
				opener = n.id
			}
		}
		out := make([]int32, 0, len(nodes))
		if opener != 0 {
			out = append(out, opener)
		}
		for _, n := range nodes {
			if n.id != opener {
				out = append(out, n.id)
			}
		}
		return out
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].x != nodes[j].x {
			return nodes[i].x < nodes[j].x
		}
		if nodes[i].y != nodes[j].y {
			return nodes[i].y < nodes[j].y
		}
		return nodes[i].id < nodes[j].id
	})
	out := make([]int32, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.id)
	}
	return out
}

// Chapter3SectionOrderIDs 返回第三章游玩顺序，并把结果刷新到 Chapter3SectionOrder
// 快照（物化路径与自检共用；配表未加载返回 nil，不缓存空结果）。
func Chapter3SectionOrderIDs() []int32 {
	ids := chapter3SectionOrder(config.GetConfigManager())
	if len(ids) > 0 {
		Chapter3SectionOrder = ids
	}
	return ids
}

// chapter4SectionOrder 由配表计算第四章游玩顺序（纯计算，不写全局状态）。
// 顺序按地图坐标 sectionPosX 升序（同 x 按 sectionPosY、id）：
// 4-故事1(0) → 4-1(300) → 4-2(700) → 4-3(1100) → 4-故事2(1333) → 4-4(1500) → …
func chapter4SectionOrder(cfg *config.ConfigManager) []int32 {
	if cfg == nil {
		return nil
	}
	ids := cfg.GetChapterSectionIDs(30010004)
	if len(ids) == 0 {
		return nil
	}
	type chapterNode struct {
		id   int32
		x, y float64
	}
	nodes := make([]chapterNode, 0, len(ids))
	hasPos := false
	for _, id := range ids {
		sec, ok := cfg.GetSection(id)
		if !ok || sec == nil {
			continue
		}
		// 支线/特殊关（branchType!=0）不进入主线游玩顺序
		if sec.BranchType != 0 {
			continue
		}
		nodes = append(nodes, chapterNode{id: id, x: sec.SectionPosX, y: sec.SectionPosY})
		if sec.SectionPosX != 0 || sec.SectionPosY != 0 {
			hasPos = true
		}
	}
	if len(nodes) == 0 {
		return nil
	}
	if !hasPos {
		opener := int32(0)
		for _, n := range nodes {
			sec, _ := cfg.GetSection(n.id)
			if sec != nil && sec.SectionType == 2 && (opener == 0 || n.id < opener) {
				opener = n.id
			}
		}
		out := make([]int32, 0, len(nodes))
		if opener != 0 {
			out = append(out, opener)
		}
		for _, n := range nodes {
			if n.id != opener {
				out = append(out, n.id)
			}
		}
		return out
	}
	sort.Slice(nodes, func(i, j int) bool {
		if nodes[i].x != nodes[j].x {
			return nodes[i].x < nodes[j].x
		}
		if nodes[i].y != nodes[j].y {
			return nodes[i].y < nodes[j].y
		}
		return nodes[i].id < nodes[j].id
	})
	out := make([]int32, 0, len(nodes))
	for _, n := range nodes {
		out = append(out, n.id)
	}
	return out
}

// Chapter4SectionOrderIDs 返回第四章游玩顺序，并把结果刷新到 Chapter4SectionOrder 快照。
func Chapter4SectionOrderIDs() []int32 {
	ids := chapter4SectionOrder(config.GetConfigManager())
	if len(ids) > 0 {
		Chapter4SectionOrder = ids
	}
	return ids
}

// chapterSectionOrder 返回某章的游玩顺序表（t3 第二章解锁：推进/下发不再只认第一章）。
// 未收录章节返回 false，调用方退回 id 升序（数据不丢失、顺序确定）。
func chapterSectionOrder(chapterID int32) ([]int32, bool) {
	if chapterID >= 30010005 && chapterID <= 30010017 {
		if order, ok := mainStoryChapterSectionOrder(chapterID); ok {
			return order, true
		}
	}
	// 困难 1-10 的展示顺序来自 ChapterData_Xls.sections；实际推进仍由
	// sectionRoad 驱动，不能用这个顺序直线解锁。
	if order, ok := config.HardChapterSectionOrder(chapterID); ok {
		return order, true
	}
	switch chapterID {
	case 30010001:
		return Chapter1SectionOrder, true
	case 30010002:
		return Chapter2SectionOrder, true
	case 30010003:
		// t217：第三章顺序不写死，按配表现算（见 Chapter3SectionOrder 注释）。
		if ids := Chapter3SectionOrderIDs(); len(ids) > 0 {
			return ids, true
		}
	case 30010004:
		// 第四章顺序按配表坐标现算。
		if ids := Chapter4SectionOrderIDs(); len(ids) > 0 {
			return ids, true
		}
	}
	// 活动章（TimeeventchapterData 4501/4502/4503…）：顺序与客户端 12003 面板同源，
	// 否则活动关的「下一节点解锁」只能靠 id 升序猜（t54）。
	if ids, ok := activitySectionOrder(chapterID); ok {
		return ids, true
	}
	return nil, false
}

// ClaimChapterChest 领取章节星数宝箱（CmdID 2007 的服务端实现）。
//
// t69 重写要点：
//  1. **奖励读表**：ChapterchestData_Xls.boxReward，不再硬编码。旧实现把
//     1001 发成金币 3000、1003 发成钻石 100 —— 实测配表 1001=10080011×1、
//     1003=1018×2，金币 3000/钻石 100 其实属于活动箱 81001001/81001003（G1）。
//  2. **入库**：统一走 GrantRewardsLocked（货币进账 / 道具进背包并生成
//     UpdateTime），上层据此拼 10011 增量推送（G2）。
//  3. **归属校验**：宝箱必须属于本章（G4 活动族不挂章节后，跨章冒领会被拒）。
//  4. 阈值 RequiredStar 每次与配表对齐（ensureChapterChestsLocked）。
func (s *Store) ClaimChapterChest(uid, chapterID, chestID int32) ([]*pb.Reward, []*pb.ChestInfo, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve, ok := s.playerPveStates[uid]
	if !ok || pve == nil {
		return nil, nil, fmt.Errorf("pve state not found")
	}

	// 章节必须存在（配表全集）——不存在即拒绝，绝不动态建脏章
	ch := s.ensureChapterLocked(pve, chapterID)
	if ch == nil {
		return nil, nil, fmt.Errorf("chapter %d not found", chapterID)
	}

	chest, ok := ch.Chests[chestID]
	if !ok {
		return nil, nil, fmt.Errorf("%w: chapter %d chest %d", ErrChestNotFound, chapterID, chestID)
	}

	if chest.IsClaimed {
		return nil, nil, fmt.Errorf("%w: chapter %d chest %d", ErrChestAlreadyClaimed, chapterID, chestID)
	}

	if ch.StarCount < chest.RequiredStar {
		return nil, nil, fmt.Errorf("%w: chapter %d star %d < required %d",
			ErrChestStarNotEnough, chapterID, ch.StarCount, chest.RequiredStar)
	}

	rewards := chestRewards(chestID)
	if len(rewards) == 0 {
		// 配表缺行：拒绝而非发空包（「静默成功」会让客户端宝箱凭空消失）
		return nil, nil, fmt.Errorf("chest %d has no reward row in ChapterchestData", chestID)
	}

	chest.IsClaimed = true

	// 入库（14 域分发桥接，内部统一 saveLocked）
	s.GrantPVERewardsLocked(uid, rewards)

	ch.UpdatedAt = time.Now().Unix()
	s.savePlayerLocked(uid)
	return rewards, chestStates(ch), nil
}

// BuildChapterInfoPB converts model.PlayerChapter to pb.ChapterInfo
func BuildChapterInfoPB(ch *model.PlayerChapter) *pb.ChapterInfo {
	if ch == nil {
		return nil
	}

	// t3：按本章游玩顺序表输出（此前写死 Chapter1SectionOrder，第二章有存档也下发空）。
	// 未收录章节退回 id 升序：数据不丢失、顺序确定。
	order, ok := chapterSectionOrder(ch.ChapterID)
	if !ok {
		order = make([]int32, 0, len(ch.Sections))
		for secID := range ch.Sections {
			order = append(order, secID)
		}
		sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	} else if _, isAct := activitySectionOrder(ch.ChapterID); !isAct {
		inOrder := make(map[int32]bool, len(order))
		for _, secID := range order {
			inOrder[secID] = true
		}
		var extras []int32
		cfg := config.GetConfigManager()
		for secID, sec := range ch.Sections {
			if sec == nil || inOrder[secID] {
				continue
			}
			if cfg != nil {
				secCfg, okCfg := cfg.GetSection(secID)
				if !okCfg || secCfg == nil || secCfg.Chapter != ch.ChapterID {
					continue
				}
			} else if sec.ChapterID != 0 && sec.ChapterID != ch.ChapterID {
				continue
			}
			extras = append(extras, secID)
		}
		if len(extras) > 0 {
			sort.Slice(extras, func(i, j int) bool { return extras[i] < extras[j] })
			merged := make([]int32, len(order), len(order)+len(extras))
			copy(merged, order)
			order = append(merged, extras...)
		}
	}
	var pbSecs []*pb.SectionInfo
	for _, secID := range order {
		sec, ok := ch.Sections[secID]
		if !ok {
			continue
		}
		var pbStars []*pb.StarInfo
		var completedTasks []int32
		for _, star := range sec.Stars {
			num := int32(0)
			if star.Achieved {
				num = 1
				completedTasks = append(completedTasks, star.StarID)
			}
			pbStars = append(pbStars, &pb.StarInfo{
				TaskId: proto.Int32(star.StarID),
				Num:    proto.Int32(num),
			})
		}
		pbSecs = append(pbSecs, &pb.SectionInfo{
			SectionId: proto.Int32(sec.SectionID),
			State:     proto.Int32(int32(sec.State)),
			Tasks:     completedTasks,
			Stars:     pbStars,
			Display:   proto.Int32(1),
		})
	}

	var pbChests []*pb.ChestInfo
	var cIDs []int
	for cID := range ch.Chests {
		cIDs = append(cIDs, int(cID))
	}
	sort.Ints(cIDs)
	for _, idInt := range cIDs {
		cID := int32(idInt)
		c := ch.Chests[cID]
		state := int32(0)
		if c.IsClaimed {
			state = 2
		} else if ch.StarCount >= c.RequiredStar {
			state = 1
		}
		pbChests = append(pbChests, &pb.ChestInfo{
			ChestId: proto.Int32(c.ChestID),
			State:   proto.Int32(state),
		})
	}

	isNewVal := int32(0)
	if ch.IsNew {
		isNewVal = 1
	}

	lastSecID, lastSecID1 := resolveChapterPBAnchorIDs(config.GetConfigManager(), ch, order)

	return &pb.ChapterInfo{
		ChapterId:      proto.Int32(ch.ChapterID),
		Sections:       pbSecs,
		Chests:         pbChests,
		LastSectionId:  proto.Int32(lastSecID),
		IsNew:          proto.Int32(isNewVal),
		Display:        proto.Int32(1),
		LastSectionId1: proto.Int32(lastSecID1),
		LastSectionId2: proto.Int32(0),
	}
}

// resolveChapterPBAnchorIDs computes sanitized (LastSectionId, LastSectionId1) for
// ChapterInfo wire payloads across both Normal (30010001..30010017) and Hard
// (30020001..30020017) mainline chapters:
//   - LastSectionId1 drives live client UISectionCtrl.LaySectionCell:947,987-1005 map
//     scroll focus and UIChapterCtrl.ChapterCellClick:624, so it MUST point to an
//     actually rendered (non-Lock, non-vanished-hide=1-Pass) section in this chapter
//     (for Hard: sectionType==1 && branchType==0 only, never type=5 interludes).
//   - LastSectionId ignores orphan/foreign IDs (e.g. 10304 in 100004.db), vanished
//     hide=1 trials/stories, and Hard type=5 interludes.
func resolveChapterPBAnchorIDs(cfg *config.ConfigManager, ch *model.PlayerChapter, order []int32) (lastSecID, lastSecID1 int32) {
	if ch == nil {
		return 0, 0
	}
	if cfg == nil {
		return ch.LastSectionID, 0
	}
	chapterCfg, ok := cfg.GetChapter(ch.ChapterID)
	if !ok || chapterCfg == nil || (chapterCfg.Type != 1 && chapterCfg.Type != 2) {
		return ch.LastSectionID, 0
	}

	hasPlayable := false
	for _, secID := range order {
		if sec := ch.Sections[secID]; sec != nil && sec.State != model.SectionStateLock {
			hasPlayable = true
			break
		}
	}
	if !hasPlayable {
		return ch.LastSectionID, 0
	}

	if chapterCfg.Type == 1 && chapterCfg.Normal == 0 {
		// Normal Mainline (30010001..30010017)
		if isValidNormalLastSectionID(cfg, ch, ch.LastSectionID) {
			lastSecID = ch.LastSectionID
		} else {
			lastSecID = sanitizeNormalChapterLastSectionID(cfg, ch, order)
		}
		var latestRenderedUnlock int32
		var latestRenderedPass int32
		for _, secID := range order {
			sec := ch.Sections[secID]
			if sec == nil || sec.State == model.SectionStateLock {
				continue
			}
			secCfg, sok := cfg.GetSection(secID)
			if !sok || secCfg == nil || secCfg.Chapter != ch.ChapterID || secCfg.BranchType != 0 {
				continue
			}
			// LaySectionCell:692 skips hide==1 && Pass nodes, so never point scroll focus there.
			if secCfg.Hide != 0 && sec.State == model.SectionStatePass {
				continue
			}
			if sec.State == model.SectionStateUnlock {
				latestRenderedUnlock = secID
			} else if sec.State == model.SectionStatePass {
				latestRenderedPass = secID
			}
		}
		if latestRenderedUnlock != 0 {
			lastSecID1 = latestRenderedUnlock
		} else if latestRenderedPass != 0 {
			lastSecID1 = latestRenderedPass
		} else {
			lastSecID1 = lastSecID
		}
		return lastSecID, lastSecID1
	}

	if chapterCfg.Type == 2 {
		// Hard Mainline (30020001..30020017): sectionType==1 && branchType==0 frontier only
		// (never type=5 interludes 17000101..04 where LaySectionCell Select is nil).
		isHardMainBattle := func(id int32) bool {
			if id <= 0 {
				return false
			}
			sec := ch.Sections[id]
			if sec == nil || sec.State == model.SectionStateLock {
				return false
			}
			secCfg, sok := cfg.GetSection(id)
			return sok && secCfg != nil && secCfg.Chapter == ch.ChapterID && secCfg.SectionType == 1 && secCfg.BranchType == 0
		}
		var latestUnlockMain int32
		var latestPassMain int32
		for _, secID := range order {
			if !isHardMainBattle(secID) {
				continue
			}
			if ch.Sections[secID].State == model.SectionStateUnlock {
				latestUnlockMain = secID
			} else if ch.Sections[secID].State == model.SectionStatePass {
				latestPassMain = secID
			}
		}
		frontier := latestUnlockMain
		if frontier == 0 {
			frontier = latestPassMain
		}
		lastSecID1 = frontier
		if isHardMainBattle(ch.LastSectionID) {
			lastSecID = ch.LastSectionID
		} else {
			lastSecID = frontier
		}
		return lastSecID, lastSecID1
	}

	return ch.LastSectionID, 0
}
