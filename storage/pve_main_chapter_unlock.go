package storage

import (
	"container/heap"
	"errors"
	"math"
	"sort"

	"server/config"
	"server/model"
)

// ErrNormalMainStorySectionLocked rejects ordinary-mainline battle/trial entry
// or settlement when the section itself has not been unlocked in its owning
// chapter (closes the 75-stage branchType=0/plotlock=0 bypass).
var ErrNormalMainStorySectionLocked = errors.New("normal main story section is locked")

// ErrNormalMainStoryPlotLocked rejects ordinary-mainline battle/trial/branch
// entry when the immediately configured plotlock prerequisite has not really
// been passed in its authoritative owning chapter.
var ErrNormalMainStoryPlotLocked = errors.New("normal main story plotlock prerequisite not passed")

// ErrNormalMainStoryBranchLocked rejects ordinary-mainline branchType=1 battle
// entry when its prerequisite chain has not passed or the node is unrendered in
// ChapterData_Xls (such as chapter 1's 16100121..16100123).
var ErrNormalMainStoryBranchLocked = errors.New("normal main story branch prerequisite not passed")

type mainStoryChapterEdge struct {
	fromChapter      int32
	finalSection     int32
	altFinalSections []int32
	orderEndSection  int32
	toChapter        int32
	entranceSection  int32
	entranceBattle   int32
}

func (e mainStoryChapterEdge) matchesTrigger(sectionID int32) bool {
	if sectionID == 0 {
		return false
	}
	if e.finalSection == sectionID {
		return true
	}
	for _, alt := range e.altFinalSections {
		if alt == sectionID {
			return true
		}
	}
	return false
}

// These cross-chapter gates come from the primary MapeventData_Xls type=2 exit
// graph and ChapterData/SectionData/I18n tables:
//   - Ch 1->2, 2->3, 6->7: final battle (1-10, 2-10, 6-10)
//   - Ch 3->4, 4->5, 5->6, 7->8: epilogue story only (3-ST9, 4-ST7, 5-ST3, 7-ST5)
//   - Ch 8->9..16->17: primary = final battle (8-10, 16100811 流星之泪, 10-10..16-14);
//     altFinalSections retains legacy epilogue stories (and 9-10) for idempotent
//     old-save compatibility without blocking fresh MapeventData progression.
//   - Every chapter 2..17 opens with BOTH [entranceSection (N-故事1), entranceBattle (N-1)]
//     unlocked simultaneously (N-1 padlocked by plotlock=N-故事1), matching MapeventData_Xls
//     and preventing client ChapterSectionDataManager.GetNewestSectionId() == nil crashes.
var mainStoryChapterEdges = [...]mainStoryChapterEdge{
	{30010001, 16100110, nil, 16100110, 30010002, 16910201, 16110201},
	{30010002, 16110210, nil, 16110210, 30010003, 16900201, 16100201},
	{30010003, 16900209, nil, 16900209, 30010004, 16900301, 16100301},
	{30010004, 16900307, nil, 16900307, 30010005, 16900401, 16100401},
	{30010005, 16900410, nil, 16900410, 30010006, 16900501, 16100501},
	{30010006, 16100510, nil, 16100510, 30010007, 16900601, 16100601},
	{30010007, 16900607, nil, 16900607, 30010008, 16900701, 16100701},
	{30010008, 16100710, []int32{16900707}, 16900707, 30010009, 16900801, 16100801},
	{30010009, 16100811, []int32{16100810, 16900806}, 16900806, 30010010, 16900901, 16100901},
	{30010010, 16100915, []int32{16900911}, 16900911, 30010011, 16901001, 16101101},
	{30010011, 16101110, []int32{16901011}, 16901011, 30010012, 16901201, 16101201},
	{30010012, 16101210, []int32{16901210}, 16901210, 30010013, 16901301, 16101301},
	{30010013, 16101310, []int32{16901310}, 16901310, 30010014, 16901401, 16101401},
	{30010014, 16101414, []int32{16901409}, 16901409, 30010015, 16901501, 16101501},
	{30010015, 16101514, []int32{16901509}, 16901509, 30010016, 16901601, 16101601},
	{30010016, 16101614, []int32{16901609}, 16901609, 30010017, 16901701, 16101701},
}

// mainStoryChapterEntrancePair returns (entranceStory, entranceBattle, true) for
// ordinary mainline chapters 2..17.
func mainStoryChapterEntrancePair(chapterID int32) (storyID, battleID int32, ok bool) {
	for _, edge := range mainStoryChapterEdges {
		if edge.toChapter == chapterID {
			return edge.entranceSection, edge.entranceBattle, true
		}
	}
	return 0, 0, false
}

// MainStoryChapterSuccessor returns the verified ordinary-mainline successor for a settled
// trigger node. It is for response selection only; storage still validates configuration and Pass.
func MainStoryChapterSuccessor(chapterID, settledSectionID int32) (chapterIDNext, entranceSectionID int32, ok bool) {
	for _, edge := range mainStoryChapterEdges {
		if edge.fromChapter != chapterID || !edge.matchesTrigger(settledSectionID) {
			continue
		}
		return edge.toChapter, edge.entranceSection, true
	}
	return 0, 0, false
}

func requiredMainlinePlotLocks(cfg *config.ConfigManager, chapterID int32) map[int32]bool {
	if cfg == nil || chapterID <= 0 {
		return nil
	}
	req := make(map[int32]bool)
	for _, id := range cfg.GetChapterSectionIDs(chapterID) {
		sec, ok := cfg.GetSection(id)
		if !ok || sec == nil || sec.Chapter != chapterID || sec.BranchType != 0 || sec.PlotLock <= 0 {
			continue
		}
		pre, ok := cfg.GetSection(sec.PlotLock)
		if !ok || pre == nil || pre.Chapter != chapterID || pre.SectionType != 2 {
			continue
		}
		req[sec.PlotLock] = true
	}
	return req
}

type mainStoryTopoNode struct {
	id         int32
	x, y       float64
	chapterIdx int
}

type mainStoryMinHeap []mainStoryTopoNode

func (h mainStoryMinHeap) Len() int { return len(h) }
func (h mainStoryMinHeap) Less(i, j int) bool {
	if h[i].x != h[j].x {
		return h[i].x < h[j].x
	}
	// Unity 本地坐标 +Y 向上，同 X 竖列按从上到下（Y 降序）推进；
	// 同坐标（如第 9 章 16100811 与 16100810 均在 (4300,0)）优先按 ChapterData.sections 顺序，再按 id 升序兜底。
	if h[i].y != h[j].y {
		return h[i].y > h[j].y
	}
	if h[i].chapterIdx != h[j].chapterIdx {
		return h[i].chapterIdx < h[j].chapterIdx
	}
	return h[i].id < h[j].id
}
func (h mainStoryMinHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *mainStoryMinHeap) Push(x interface{}) { *h = append(*h, x.(mainStoryTopoNode)) }
func (h *mainStoryMinHeap) Pop() interface{} {
	old := *h
	n := len(old)
	item := old[n-1]
	*h = old[:n-1]
	return item
}

func mainStoryChapterSectionOrder(chapterID int32) ([]int32, bool) {
	cfg := config.GetConfigManager()
	if cfg == nil || !isNormalMainStoryChapter(cfg, chapterID) {
		return nil, false
	}
	nodeChapterIdx := func(id int32) int {
		if idx := config.ChapterDataSectionIndex(chapterID, id); idx >= 0 {
			return idx
		}
		return math.MaxInt32
	}
	nodes := make([]mainStoryTopoNode, 0)
	nodeMap := make(map[int32]*config.SectionConfig)
	hasCoordinates := false
	for _, id := range cfg.GetChapterSectionIDs(chapterID) {
		section, ok := cfg.GetSection(id)
		if !ok || section == nil || section.Chapter != chapterID || section.BranchType != 0 {
			continue
		}
		nodes = append(nodes, mainStoryTopoNode{
			id:         id,
			x:          section.SectionPosX,
			y:          section.SectionPosY,
			chapterIdx: nodeChapterIdx(id),
		})
		nodeMap[id] = section
		if section.SectionPosX != 0 || section.SectionPosY != 0 {
			hasCoordinates = true
		}
	}
	if len(nodes) == 0 {
		return nil, false
	}
	var order []int32
	if !hasCoordinates {
		order = make([]int32, 0, len(nodes))
		for _, n := range nodes {
			order = append(order, n.id)
		}
		sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	} else {
		// Topological ordering over plotlock edges, MapeventData_Xls same-chapter exit edges,
		// and forward one-way sectionRoad edges (pre.x <= cur.x, non-bidirectional) guarantees
		// exact progression order across Ch5-17 (including Ch9 16100811 -> 16100810 -> 16900806,
		// Ch10 10-特殊1..5, and same-X vertical columns in Ch9/11/12/13).
		adj := make(map[int32]map[int32]bool, len(nodes))
		indeg := make(map[int32]int, len(nodes))
		for id := range nodeMap {
			adj[id] = make(map[int32]bool)
		}
		addEdge := func(from, to int32) {
			if from == to || nodeMap[from] == nil || nodeMap[to] == nil {
				return
			}
			if !adj[from][to] {
				adj[from][to] = true
				indeg[to]++
			}
		}
		containsID := func(list []int32, target int32) bool {
			for _, v := range list {
				if v == target {
					return true
				}
			}
			return false
		}
		for id, sec := range nodeMap {
			if sec.PlotLock > 0 {
				addEdge(sec.PlotLock, id)
			}
			for _, preID := range sec.SectionRoad {
				pre := nodeMap[preID]
				if pre == nil || preID == id {
					continue
				}
				if !containsID(pre.SectionRoad, id) && pre.SectionPosX <= sec.SectionPosX {
					addEdge(preID, id)
				}
			}
			if sec.SectionType != 2 {
				if sameTargets, _, hasExit := cfg.NormalMainlineExitUnlocks(id); hasExit {
					for _, targetID := range sameTargets {
						if nodeMap[targetID] != nil {
							addEdge(id, targetID)
						}
					}
				}
			}
		}
		pq := make(mainStoryMinHeap, 0, len(nodes))
		for _, n := range nodes {
			if indeg[n.id] == 0 {
				pq = append(pq, n)
			}
		}
		heap.Init(&pq)
		order = make([]int32, 0, len(nodes))
		for pq.Len() > 0 {
			u := heap.Pop(&pq).(mainStoryTopoNode)
			order = append(order, u.id)
			for v := range adj[u.id] {
				indeg[v]--
				if indeg[v] == 0 {
					vSec := nodeMap[v]
					heap.Push(&pq, mainStoryTopoNode{
						id:         v,
						x:          vSec.SectionPosX,
						y:          vSec.SectionPosY,
						chapterIdx: nodeChapterIdx(v),
					})
				}
			}
		}
		if len(order) != len(nodes) {
			sort.Slice(nodes, func(i, j int) bool {
				if nodes[i].x != nodes[j].x {
					return nodes[i].x < nodes[j].x
				}
				// 与 mainStoryMinHeap.Less 一致：同 X 竖列按 Y 降序，同坐标按 ChapterData.sections 序，再按 id 升序兜底。
				if nodes[i].y != nodes[j].y {
					return nodes[i].y > nodes[j].y
				}
				if nodes[i].chapterIdx != nodes[j].chapterIdx {
					return nodes[i].chapterIdx < nodes[j].chapterIdx
				}
				return nodes[i].id < nodes[j].id
			})
			order = order[:0]
			for _, n := range nodes {
				order = append(order, n.id)
			}
		}
	}
	var entrance, final int32
	for _, edge := range mainStoryChapterEdges {
		if edge.toChapter == chapterID {
			entrance = edge.entranceSection
		}
		if edge.fromChapter == chapterID {
			final = edge.orderEndSection
		}
	}
	if chapterID == 30010017 {
		final = 16901707
	}
	contains := func(id int32) bool {
		for _, value := range order {
			if value == id {
				return true
			}
		}
		return false
	}
	move := func(id int32, first bool) {
		if id == 0 || !contains(id) {
			return
		}
		for i, value := range order {
			if value == id {
				order = append(order[:i], order[i+1:]...)
				break
			}
		}
		if first {
			order = append([]int32{id}, order...)
		} else {
			order = append(order, id)
		}
	}
	move(entrance, true)
	if final != entrance {
		move(final, false)
	}
	return order, true
}

func isNormalMainStoryChapter(cfg *config.ConfigManager, chapterID int32) bool {
	chapter, ok := cfg.GetChapter(chapterID)
	return ok && chapter != nil && chapter.Type == 1 && chapter.Normal == 0
}

// normalMainStorySectionEntryErrorLocked enforces server-authoritative unlock
// state for ALL ordinary-mainline (30010001..30010017) non-branch combat/trial
// sections (SectionType == 1 || SectionType == 3), closing the 75-stage
// plotlock=0 bypass across 2002/6001/2003.
func normalMainStorySectionEntryErrorLocked(pve *model.PlayerPveState, sectionID int32) error {
	cfg := config.GetConfigManager()
	if cfg == nil || pve == nil || sectionID == 0 {
		return nil
	}
	section, ok := cfg.GetSection(sectionID)
	if !ok || section == nil ||
		(section.SectionType != 1 && section.SectionType != 3) ||
		section.BranchType != 0 ||
		!isNormalMainStoryChapter(cfg, section.Chapter) {
		return nil
	}
	// 1-1 (16100101) is the universal root stage of the game; allow legacy snapshots
	// whose Chapters map lacks 30010001 to materialize and clear 1-1 cleanly.
	if sectionID == 16100101 {
		return nil
	}
	chapter := pve.Chapters[section.Chapter]
	if chapter == nil {
		return ErrNormalMainStorySectionLocked
	}
	sec := chapter.Sections[sectionID]
	if sec == nil || sec.State == model.SectionStateLock {
		return ErrNormalMainStorySectionLocked
	}
	return nil
}

// NormalMainStorySectionEntryError is the shared 2002/6001/2003 entry gate for
// all ordinary-mainline combat/trial nodes.
func (s *Store) NormalMainStorySectionEntryError(uid, sectionID int32) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return normalMainStorySectionEntryErrorLocked(s.playerPveStates[uid], sectionID)
}

// normalMainStoryPlotLockEntryErrorLocked applies to an immediate explicit
// plotlock on any ordinary-mainline combat, trial (sectionType=3, e.g. 14-14,
// 16100811, 10-特殊1..4), or branch combat node (e.g. Ch11 16101111). The
// prerequisite is resolved by its configured owner chapter before reading save
// state, so reused section IDs in hard/activity chapters cannot satisfy the gate.
func normalMainStoryPlotLockEntryErrorLocked(pve *model.PlayerPveState, sectionID int32) error {
	cfg := config.GetConfigManager()
	if cfg == nil || pve == nil || sectionID == 0 {
		return nil
	}
	section, ok := cfg.GetSection(sectionID)
	if !ok || section == nil || section.PlotLock <= 0 ||
		(section.SectionType != 1 && section.SectionType != 3) ||
		!isNormalMainStoryChapter(cfg, section.Chapter) {
		return nil
	}
	prerequisite, ok := cfg.GetSection(section.PlotLock)
	if !ok || prerequisite == nil || prerequisite.Chapter != section.Chapter || (prerequisite.BranchType != 0 && prerequisite.SectionType != 2) {
		return ErrNormalMainStoryPlotLocked
	}
	chapter := pve.Chapters[section.Chapter]
	if chapter == nil {
		return ErrNormalMainStoryPlotLocked
	}
	passed := chapter.Sections[section.PlotLock]
	if passed == nil || passed.State != model.SectionStatePass {
		return ErrNormalMainStoryPlotLocked
	}
	return nil
}

// NormalMainStoryPlotLockEntryError is the shared 2002/6001 entry gate.
func (s *Store) NormalMainStoryPlotLockEntryError(uid, sectionID int32) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return normalMainStoryPlotLockEntryErrorLocked(s.playerPveStates[uid], sectionID)
}

func normalMainStoryBranchEntryErrorLocked(pve *model.PlayerPveState, sectionID int32) error {
	cfg := config.GetConfigManager()
	if cfg == nil || pve == nil || sectionID == 0 {
		return nil
	}
	section, ok := cfg.GetSection(sectionID)
	if !ok || section == nil || section.SectionType != 1 || section.BranchType != 1 ||
		!isNormalMainStoryChapter(cfg, section.Chapter) {
		return nil
	}
	rule, ok := config.MainlineBranchRuleBySection(sectionID)
	if !ok || !rule.RenderedInChapterData || rule.ChapterID != section.Chapter || len(rule.Prerequisites) == 0 {
		return ErrNormalMainStoryBranchLocked
	}
	if !config.MainlineChapterHasRenderedSection(section.Chapter, sectionID) {
		return ErrNormalMainStoryBranchLocked
	}
	chapter := pve.Chapters[section.Chapter]
	if chapter == nil {
		return ErrNormalMainStoryBranchLocked
	}
	// Preserve replay access for legacy saves where this rendered branch was already passed.
	if cur := chapter.Sections[sectionID]; cur != nil && cur.State == model.SectionStatePass {
		return nil
	}
	for _, preID := range rule.Prerequisites {
		preCfg, pok := cfg.GetSection(preID)
		if !pok || preCfg == nil || preCfg.Chapter != section.Chapter {
			return ErrNormalMainStoryBranchLocked
		}
		preSec := chapter.Sections[preID]
		if preSec == nil || preSec.State != model.SectionStatePass {
			return ErrNormalMainStoryBranchLocked
		}
	}
	return nil
}

// NormalMainStoryBranchEntryError is the shared 2002/2003 anti-skip gate for
// ordinary-mainline branchType=1 combat nodes.
func (s *Store) NormalMainStoryBranchEntryError(uid, sectionID int32) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return normalMainStoryBranchEntryErrorLocked(s.playerPveStates[uid], sectionID)
}

func (s *Store) ensureMainStoryChapterUnlocksLocked(pve *model.PlayerPveState, now int64) bool {
	if pve == nil || pve.Chapters == nil {
		return false
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return false
	}
	changed := false
	// Iterate in verified chapter order so an old save with several already-passed finals is
	// repaired to its reachable closure in this call, without awarding anything or inventing Pass.
	for _, edge := range mainStoryChapterEdges {
		if !isNormalMainStoryChapter(cfg, edge.fromChapter) || !isNormalMainStoryChapter(cfg, edge.toChapter) {
			continue
		}
		validSection := func(id, owner int32) bool {
			sec, ok := cfg.GetSection(id)
			return ok && sec != nil && sec.Chapter == owner && sec.BranchType == 0
		}
		if !validSection(edge.finalSection, edge.fromChapter) || !validSection(edge.entranceSection, edge.toChapter) || !validSection(edge.entranceBattle, edge.toChapter) {
			continue
		}
		source := pve.Chapters[edge.fromChapter]
		if source == nil {
			continue
		}
		passed := func(id int32) bool {
			sec := source.Sections[id]
			return sec != nil && sec.State == model.SectionStatePass
		}
		triggered := passed(edge.finalSection)
		if !triggered {
			for _, alt := range edge.altFinalSections {
				if validSection(alt, edge.fromChapter) && passed(alt) {
					triggered = true
					break
				}
			}
		}
		if !triggered {
			continue
		}

		targetChanged := false
		target := pve.Chapters[edge.toChapter]
		if target == nil {
			target = &model.PlayerChapter{
				ChapterID:     edge.toChapter,
				Chests:        initChapterChests(edge.toChapter),
				Sections:      make(map[int32]*model.PlayerSection),
				LastSectionID: edge.entranceBattle,
				IsNew:         true,
				UpdatedAt:     now,
			}
			pve.Chapters[edge.toChapter] = target
			targetChanged = true
			changed = true
		}
		if target.Sections == nil {
			target.Sections = make(map[int32]*model.PlayerSection)
			targetChanged = true
			changed = true
		}
		if target.Chests == nil {
			target.Chests = initChapterChests(edge.toChapter)
			targetChanged = true
			changed = true
		}
		for _, sectionID := range cfg.GetChapterSectionIDs(edge.toChapter) {
			sectionCfg, ok := cfg.GetSection(sectionID)
			if !ok || sectionCfg == nil || sectionCfg.Chapter != edge.toChapter || sectionCfg.BranchType != 0 {
				continue
			}
			if target.Sections[sectionID] == nil {
				target.Sections[sectionID] = &model.PlayerSection{SectionID: sectionID, ChapterID: edge.toChapter, State: model.SectionStateLock, PassCount: 0, StarBits: 0, Stars: initSectionStars(sectionID), UpdatedAt: now}
				targetChanged = true
				changed = true
			}
		}
		// Unlock BOTH entranceStory (N-故事1) and entranceBattle (N-1, plotlock=N-故事1)
		// simultaneously to match MapeventData_Xls and prevent client GetNewestSectionId() == nil.
		for _, openID := range []int32{edge.entranceSection, edge.entranceBattle} {
			node := target.Sections[openID]
			if node == nil {
				node = &model.PlayerSection{SectionID: openID, ChapterID: edge.toChapter, State: model.SectionStateLock, Stars: initSectionStars(openID)}
				target.Sections[openID] = node
				targetChanged = true
				changed = true
			}
			if node.State == model.SectionStateLock {
				node.State = model.SectionStateUnlock
				node.UpdatedAt = now
				targetChanged = true
				changed = true
			}
		}
		if target.LastSectionID == 0 || target.LastSectionID == edge.entranceSection {
			order, _ := chapterSectionOrder(edge.toChapter)
			wantLast := sanitizeNormalChapterLastSectionID(cfg, target, order)
			if wantLast == 0 {
				wantLast = edge.entranceBattle
			}
			if wantLast != target.LastSectionID {
				target.LastSectionID = wantLast
				targetChanged = true
				changed = true
			}
		}
		if targetChanged {
			target.UpdatedAt = now
		}
	}
	return changed
}
