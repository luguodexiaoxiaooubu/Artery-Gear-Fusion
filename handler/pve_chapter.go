package handler

import (
	"log"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// 本文件由 pve.go 机械切分而来（零语义变更），承载章节列表、周常 Boss 与活动章节分组构建逻辑。

// buildWeeklyBossPayload 组装 2005 的 weeklyBoss（t12）。
//
// 正常路径：storage.BuildWeeklyBoss 按三张 Weeklyboss* 真源表真实装配。
// 降级路径（配表未加载 / 组号解析失败）：退回**非空骨架**，只保证
// 「id 是配表真实组号 + time 是未来重置时刻」这两条客户端硬要求，
// 不发任何关卡、不声称任何进度、不发任何奖励（fail-closed）。
// 绝不发 id=0：UIWeekBossCtrl.lua:84 用它查 WeeklybossgroupData_Xls，
// 查不到时 group=nil，:143 group.audioId 直接崩。
func (h *PveHandler) buildWeeklyBossPayload(uid int32) *pb.WeeklyBoss {
	if wb := h.store.BuildWeeklyBoss(uid); wb != nil {
		return wb
	}
	log.Printf("[WEEKLYBOSS] 2005 降级为非空骨架 uid=%d（配表未加载或组号解析失败，不再发关卡）", uid)
	return &pb.WeeklyBoss{
		WaypointLevel: []*pb.WaypointLevel{},
		Id:            proto.Int32(1),
		Time:          proto.Int32(int32(nextWeeklyResetUnix())),
		Mopup:         proto.Int32(0),
		RecommendAG:   []*pb.RecommendAG{},
		WeekRefresh:   proto.Int32(0),
	}
}

// ---------------------------------------------------------------------------
// 主城 2005 载荷里「觉醒材料 / 目标歼灭」两块的历史占位数据
//
// 真源核验结论（t9 审计，可用 tools/query_config.py 复现）：
//   - MaterialgroupData_Xls(3 行)、CounterfeitcopiesgroupData_Xls(5 行)、
//     CounterfeitcopiesData_Xls(81 行)、MazegroupData_Xls(2 行)、MazeData_Xls(6 行)、
//     WeeklybossgroupData_Xls(15 行)、WeeklybossData_Xls(100 行) 在本工作区内
//     只有 client_dump/configs 的「有损导出」，server/data/config 下没有任何副本。
//   - 「有损」的证据是可比对的同结构表：SpiregroupData_Xls 2 在 server 源里 leves
//     是完整的 102 元素数组 [1001,1002,...,1102]，在 client 源里只有 "{1001"
//     （在第一个逗号处被截断）；DarkareagroupData_Xls 1 同理（"[1..8]" vs "{1"）。
//   - captures/ 为空，没有任何停服前的 2005 真包可对照。
//
// 因此这里不伪造关卡列表，只下发「组骨架」：
//   - 组 id 取自配表 id 列（整数列不参与数组截断，完整可信）；
//   - 每组成员的 clear 一律 false，即 fail-closed：不声称任何关卡已通关、
//     不发放任何奖励；成员只保留配表 leves 里 100% 真实的首个元素。
//
// 客户端对「成员少」是容错的：关卡格子由客户端自己的配表 leves 渲染，
// 服务端只提供每关 clear（PveDataManager.GetHandleDisplayData），缺成员只会
// 显示为未通关；但「组数少」会 nil 崩（见 HandlePve 内的行内注释）。
//
// 一旦拿到未截断的真源表，应改为像 BuildClimbingTowers / BuildDarkAreaGroup
// 那样按 leves / 分组字段完整装配，并删掉这两个骨架表。

// ---------------------------------------------------------------------------
// 章节树（2008 ChapterListPush）与日常副本分组（2005 eventGroup）
// ---------------------------------------------------------------------------

// BuildChapterListInfo 组装 2008 ChapterListPush_S2C.info（也是 2003 回包的
// chapters 来源）。
//
// 数据源 = ChapterData_Xls（章节全集，34 章）× SectionData_Xls（每章关卡）
// + 玩家存档进度。**只发 ChapterData 里存在的 id**：客户端
// ChapterSectionDataManager.UpdateInfo:200 对每个 chapterId 都会
// ChapterData_Xls.GetExcelData(id).sections，脏 id 会直接 nil 索引崩溃。
//
// 老快照（Chapters 为空 / 缺某章）走「全锁定但关卡列表非空」分支，不 panic。
func (h *PveHandler) BuildChapterListInfo(uid int32) []*pb.ChapterInfo {
	cfg := config.GetConfigManager()
	chapterIDs := cfg.ChapterIDs()
	if len(chapterIDs) == 0 {
		return nil
	}

	var pve *model.PlayerPveState
	if h.store != nil {
		pve = h.store.GetPlayerPveState(uid)
	}

	infos := make([]*pb.ChapterInfo, 0, len(chapterIDs))
	for _, chID := range chapterIDs {
		infos = append(infos, buildChapterInfo(cfg, pve, chID))
	}
	return infos
}

// buildChapterInfo 组装单个章节；有进度时复用 storage 的转换（含宝箱/星级/
// 最近关卡），再补齐配表里尚未进度的关卡。
func buildChapterInfo(cfg *config.ConfigManager, pve *model.PlayerPveState, chID int32) *pb.ChapterInfo {
	var progress *model.PlayerChapter
	if pve != nil {
		progress = pve.Chapters[chID]
	}

	info := &pb.ChapterInfo{ChapterId: proto.Int32(chID)}
	seen := make(map[int32]struct{})
	if progress != nil {
		info = storage.BuildChapterInfoPB(progress)
		if info == nil {
			info = &pb.ChapterInfo{ChapterId: proto.Int32(chID)}
		}
		for _, s := range info.GetSections() {
			seen[s.GetSectionId()] = struct{}{}
		}
	}

	// 「配表关卡补全」：把本章全部未隐藏关卡（hide==0）补进 info.Sections。
	//
	// 历史上开启时导致 2008 ChapterListPush 载荷从 594B 膨胀到 5944B：
	// 34 章 × 467 个可见 section。客户端 ChapterSectionDataManager.UpdateInfo
	// (:203~248) 会遍历服务端 sections 建状态表，并按 state==1 定位
	// nowopensections ⇒ 全量 state=0 项污染章节 open/lastSectionId 逻辑，
	// 且与客户端 ChapterData.sections 对不上导致关卡节点错位。
	//
	// 现在默认关闭：2008/2003 只携带**存档进度**关卡（回到 594B 形态）。
	// 代码保留，便于将来研究时统一处理。
	if enableSectionExpansion {
		for _, secID := range cfg.GetChapterSectionIDs(chID) {
			if _, ok := seen[secID]; ok {
				continue
			}
			sec, ok := cfg.GetSection(secID)
			if !ok {
				continue // 索引来自 SectionData 自身，理论上不会发生
			}
			if sec.Hide != 0 {
				continue // hide=1 是剧情/隐藏关，章节列表不展示
			}
			info.Sections = append(info.Sections, &pb.SectionInfo{
				SectionId: proto.Int32(secID),
				State:     proto.Int32(int32(model.SectionStateLock)), // 0: 未通关/未解锁
				Tasks:     []int32{},
				Display:   proto.Int32(1),
			})
		}
	}

	// 「只发存档进度」的裁剪：补全块关闭时，把存档里 state==0（未解锁）的
	// section 也剔掉，只保留已解锁/已通关的关卡。
	//
	// 原因：客户端 ChapterSectionDataManager.UpdateInfo:203~248 按服务端
	// sections 建状态表，state==0 项与客户端 ChapterData.sections 对不上会
	// 造成关卡节点错位；而且 34 章各带一批 state=0 项会把载荷撑大
	// （实测 1254B vs 只发 chapterId 的 306B）。
	if !enableSectionExpansion {
		kept := info.Sections[:0]
		for _, s := range info.Sections {
			if s.GetState() != int32(model.SectionStateLock) {
				kept = append(kept, s)
			}
		}
		info.Sections = kept
	}

	// 「当前章节合成首关」：**只有玩家当前所在那一章**允许合成 1 个
	// state=1 的首关；其余章节一律不下发 sections（保持关闭态）。
	//
	// 客户端 ChapterSectionDataManager.UpdateInfo:203~248 **只**按服务端下发的
	// sections 建状态表：
	//   - 任意 state≠0 ⇒ mChapterInfos[id].open = true；
	//   - state==1 且该关 branchType==0 ⇒ nowopensections（写 latestSection /
	//     lastSectionId）。
	// 若某章的 sections 为空 ⇒ open=false、nowopensections=nil ⇒ 章节节点
	// 永远不可交互（实测 UISection 3/3 点击无响应）。
	//
	// 合成规则：取该章「第一个非隐藏（hide==0）且 branchType==0」的关卡
	// （SectionData_Xls 语义，GetChapterSectionIDs 已按 id 升序），
	// 合成**恰好一个** state=1 的 SectionInfo。
	// 有进度关卡（已存在 state≠0 的存档关卡）的章节保持现状，不重复添加。
	// 注意：这里**不是**把本章全部关卡塞回去（那是 5944B 形态，已被回退）。
	//
	// 例外：**整个存档的 chapters 为空**（老快照，早于 30010001 播种）时保持
	// 旧的「全锁定」形态 —— 该形态由 chapter_data_test.go 的老快照用例锁定，
	// 不在本次修复范围内。
	if !legacyChapterArchive(pve) {
		if chID == currentChapterID(cfg, pve) && !chapterHasPlayableSection(info.Sections) {
			if secID, ok := firstPlayableSectionID(cfg, chID); ok && !chapterHasSection(info.Sections, secID) {
				// If the synthesized first playable battle has a same-chapter plotlock
				// (true for all Normal Ch 2..17), include its entrance story ahead of it
				// so the chapter cannot deadlock on plotlock.
				if secCfg, sok := cfg.GetSection(secID); sok && secCfg != nil && secCfg.PlotLock > 0 {
					if plotCfg, pok := cfg.GetSection(secCfg.PlotLock); pok && plotCfg != nil && plotCfg.Chapter == chID && !chapterHasSection(info.Sections, plotCfg.ID) {
						info.Sections = append(info.Sections, &pb.SectionInfo{
							SectionId: proto.Int32(plotCfg.ID),
							State:     proto.Int32(int32(model.SectionStateUnlock)),
							Tasks:     []int32{},
							Display:   proto.Int32(1),
						})
					}
				}
				info.Sections = append(info.Sections, &pb.SectionInfo{
					SectionId: proto.Int32(secID),
					// 老快照只在服务端当前普通章完全没有可玩节点时兜底合成。
					// 合成必须表达真实“已开放未通关”，不得伪造 Pass。客户端会走
					// Prefab_Effect_UI_bofangtishi 解锁提示，资源和当前安装包版本
					// 由真机验收确认。
					State:   proto.Int32(int32(model.SectionStateUnlock)),
					Tasks:   []int32{},
					Display: proto.Int32(1),
				})
				if info.GetLastSectionId() == 0 {
					info.LastSectionId = proto.Int32(secID)
				}
				if info.GetLastSectionId1() == 0 {
					info.LastSectionId1 = proto.Int32(secID)
				}
			}
		}
	} else if len(info.Sections) == 0 {
		// 老快照：全锁定但关卡列表非空（老快照形态，见 chapter_data_test.go）。
		if secIDs := cfg.GetChapterSectionIDs(chID); len(secIDs) > 0 {
			info.Sections = append(info.Sections, &pb.SectionInfo{
				SectionId: proto.Int32(secIDs[0]),
				State:     proto.Int32(int32(model.SectionStateLock)),
				Tasks:     []int32{},
				Display:   proto.Int32(1),
			})
		}
	}

	// Preserve storage.BuildChapterInfoPB's authoritative play order (chapterSectionOrder,
	// then branches) instead of re-sorting by SectionId ascending. Live client
	// UISectionCtrl.RefreshSectionGrid renders in ChapterData_Xls.sections order, while
	// ChapterSectionDataManager.UpdateInfo/UpdateChapterInfo picks the LAST state==1 &&
	// branchType==0 item as nowopensections/latestSection, so 2008 MUST match 2003/2010
	// play order (also ensures Hard Ch1 interludes 17000101..03 precede battles 16300105/07/09).

	// t69 G3：本章宝箱列。存档里有进度时 BuildChapterInfoPB 已按存档状态填好；
	// 没有进度（含「当前章合成首关」这一章）时按配表归属补一列 state=0 的宝箱，
	// 让客户端章节面板开箱列表非空。
	//
	// 只补**本章**（合成首关最多一章），因此不会撑破 2008 的 800B 载荷预算
	// （chapter_push_size_test 锁定上限）。
	// 只补「玩家当前章」这一章（合成首关最多一章）：34 章全补会把 2008 载荷
	// 从 594B 涨到 1069B，突破 800B 预算（chapter_push_size_test 锁定）。
	if len(info.Chests) == 0 && (progress != nil || chID == currentChapterID(cfg, pve)) {
		info.Chests = configChestsForChapter(cfg, chID, progress)
	}
	if info.Chests == nil {
		info.Chests = []*pb.ChestInfo{}
	}
	if info.Display == nil {
		info.Display = proto.Int32(1)
	}
	return info
}

// configChestsForChapter 按配表归属生成某章的宝箱列表（state 由存档星数判定）。
//
// 仅在存档没有该章进度时使用：此时星数必然为 0 ⇒ 全部 state=0（未达成）。
// 已领取/可领取状态一律以存档为准（BuildChapterInfoPB 路径）。
func configChestsForChapter(cfg *config.ConfigManager, chID int32, progress *model.PlayerChapter) []*pb.ChestInfo {
	ids := cfg.ChapterChestIDsForChapter(chID)
	if len(ids) == 0 {
		return nil
	}
	starCount := int32(0)
	if progress != nil {
		starCount = progress.StarCount
	}
	out := make([]*pb.ChestInfo, 0, len(ids))
	for _, chestID := range ids {
		def, ok := cfg.GetChapterChest(chestID)
		if !ok {
			continue
		}
		state := int32(0)
		if starCount >= def.StarLevel {
			state = 1
		}
		out = append(out, &pb.ChestInfo{
			ChestId: proto.Int32(chestID),
			State:   proto.Int32(state),
		})
	}
	return out
}

// legacyChapterArchive 判断存档是否属于「老快照」形态：整个 pve 存档里
// 一条章节记录都没有（早于 30010001 播种的存档）。
// 该形态由 chapter_data_test.go 的老快照用例锁定（全锁定、不合成首关）。
func legacyChapterArchive(pve *model.PlayerPveState) bool {
	return pve != nil && len(pve.Chapters) == 0
}

// currentChapterID 返回「玩家当前所在那一章」的 id（确定性规则）。
//
// 规则：
//  1. 存档里已有**普通主线章节**进度 ⇒ 若有多章，取 id 最大的那一章；
//     困难章即使已开放也不参与普通章节焦点计算。
//  2. 存档完全没有章节进度 ⇒ 取 **id 最小的那一章**（章节 id 升序第一个）。
//
// 只有这一章允许合成 state=1 的首关；其余章节一律不下发 sections，
// 保持关闭态（open=false）。实机教训：34 章全开 ⇒ UIChapter → UISection
// 切换 3/3 卡死；单章开启是客户端期望的形态。
func currentChapterID(cfg *config.ConfigManager, pve *model.PlayerPveState) int32 {
	if pve != nil && len(pve.Chapters) > 0 {
		maxID := int32(0)
		first := true
		for id, ch := range pve.Chapters {
			if ch == nil {
				continue
			}
			if cfg != nil {
				chapterCfg, ok := cfg.GetChapter(id)
				if !ok || chapterCfg == nil || chapterCfg.Type != 1 || chapterCfg.Normal != 0 {
					continue
				}
			}
			if first || id > maxID {
				maxID = id
				first = false
			}
		}
		if !first {
			return maxID
		}
	}
	if cfg == nil {
		return 0
	}
	ids := cfg.ChapterIDs()
	if len(ids) == 0 {
		return 0
	}
	return ids[0] // ChapterIDs 已按 id 升序
}

// chapterHasPlayableSection 判断章节当前是否已有「可玩」关卡（state≠0）。
// 客户端 UpdateInfo:214 只要有一项 state≠0 就把章节置 open=true。
func chapterHasPlayableSection(sections []*pb.SectionInfo) bool {
	for _, s := range sections {
		if s.GetState() != int32(model.SectionStateLock) {
			return true
		}
	}
	return false
}

// chapterHasSection 判断章节是否已下发过该关卡（防合成时重复）。
func chapterHasSection(sections []*pb.SectionInfo, secID int32) bool {
	for _, s := range sections {
		if s.GetSectionId() == secID {
			return true
		}
	}
	return false
}

// firstPlayableSectionID 返回该章「第一个非隐藏（hide==0）且 branchType==0」
// 的关卡 id。客户端 UpdateInfo:218 只对 state==1 的关卡读
// SectionData_Xls.branchType==0 才认作 nowopensections ⇒ 分支关卡不能当首关。
// 找不到（如整章都是隐藏/分支关）时返回 false，不合成。
func firstPlayableSectionID(cfg *config.ConfigManager, chID int32) (int32, bool) {
	if cfg == nil {
		return 0, false
	}
	for _, secID := range cfg.GetChapterSectionIDs(chID) {
		sec, ok := cfg.GetSection(secID)
		if !ok || sec == nil {
			continue
		}
		if sec.Hide != 0 {
			continue // hide=1 是剧情/隐藏关，章节列表不展示
		}
		if sec.BranchType != 0 {
			continue // 分支关不能作为 nowopensections
		}
		return secID, true
	}
	return 0, false
}

// buildEventGroupChapters 组装 2005 Pve_S2C.eventGroup.chapters。
//
// 分组来自 EventquestgroupData_Xls（4 捕获猫球 / 5 赏金任务 / 6 晶片补给 /
// 7 专武副本），每组的关卡来自 EventquestData_Xls.eventQuestGroup。
//
// t2 起改为按存档进度下发（storage.BuildEventQuestGroups）：
//   - section 条数就是客户端的「当前可打关」游标
//     （UIExpDungeonsCtrl.lua:384-523 curChapter = #m_EventQuestChapterData，
//     index < curChapter 已完成、index == curChapter 当前关、index > curChapter
//     未解锁），因此只能下发「已通关 + 当前这一关」；
//   - remainingTime 是当日剩余次数（0 次时客户端 type==2 会拦进图），
//     buyTime 是今日已买次数（客户端显示 limitBuy - buyTime）。
//
// 旧实现恒发全量 + Clear=false + 满次数，表现是「永远停在未解锁」「首通角标
// 永不亮」「买次数无效」——即实机截图里资源页签卡片全灰的那一类。
func (h *PveHandler) buildEventGroupChapters(uid int32) []*pb.EventQuestGroup {
	return h.store.BuildEventQuestGroups(uid)
}

// nextWeeklyResetUnix 返回下一个周一 05:00（服务器本地时区）的 Unix 秒。
//
// 只用于 weeklyBoss.time（周 BOSS 的刷新时间点）的**降级骨架**（配表未装载
// 时才走到，见 buildWeeklyBossPayload）。正常路径的 Time 由
// storage.BuildWeeklyBoss 用 storage.weeklyBossNextResetUnix 计算。
//
// 【t16 D3：单一真源】这里不再自己算一遍，而是转调 storage 侧同一函数：
// 周界（哪些时刻算同一业务周）与刷新点（Time 指向哪个时刻）必须是同一口径，
// 两处各写一份公式迟早会漂移（例如只改一边的小时数）。见
// server/storage/pve_weekly_boss.go 的 weeklyBossWeekBoundaryHour 与
// weeklyBossWeekKey 注释。
func nextWeeklyResetUnix() int64 {
	return storage.WeeklyBossNextResetFor(time.Now())
}
