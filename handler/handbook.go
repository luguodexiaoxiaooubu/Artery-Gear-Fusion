package handler

import (
	"fmt"
	"log"
	"slices"
	"sort"
	"time"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"

	"google.golang.org/protobuf/proto"
)

// HandbookHandler 服务 CmdID 10017 (GetHandbook) 与 CmdID 10121 (UnlockHandbook)。
//
// 客户端接线（protocol-dossiers/10017-GetHandbook.md、10121-UnlockHandbook.md）：
//   - 10017 回包体由 buildHandbookGroupsFor 统一组装（与登录包 field 23、10018 推送
//     同源），禁止出现第二套组装逻辑。
//   - 10121 的成功回包只有 errorCode。10018 推送本身已按用户裁定恢复（构造器见
//     handler/push_gap.go:BuildGetHandbookPush，根因登记见该文件头）；客户端崩点是
//     其自身缺类 PlayerAndMall_pb.GetHandbook_S2C_Push，不是服务端协议错误。
type HandbookHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewHandbookHandler 构造。
func NewHandbookHandler(s *storage.Store, cfg *config.ConfigManager) *HandbookHandler {
	return &HandbookHandler{store: s, cfg: cfg}
}

// HandbookAGGroupIDForTableID returns the UnlockData_Xls group ID for an ArmorGirl tableId.
func HandbookAGGroupIDForTableID(tableID int32) (int32, bool) {
	return config.HandbookAGGroupIDForTableID(tableID)
}

// buildHandbookGroupsFor 组装某玩家的图鉴组列表（登录包 field 23 / 10017 回包 / 10018 推送同源）。
//
// 口径：
//  1. 战姬图鉴组 =「玩家当前拥有战姬对应的 UnlockData 组」∪「存档历史已解锁图鉴组」（并幂等落盘当前拥有战姬的组，防止分解后丢失收集进度）；
//  2. 誓约剧情图鉴组 = 已触发誓约战姬（FavorTime>0）对应的 unlockContentType14 组；
//  3. 支援战姬图鉴组 = 玩家已解锁支援战姬反查 unlockContentType5 组；
//  4. 事件组 = handbookEventGroupsFor：组 id 即关卡 sectionId，仅 State==Pass 才下发；
//  5. 通用初始组 99999999 = 音乐鉴赏（全 72 首，type=13）、基础词条（type=7）与初始 CG（type=10），所有已创建角色均下发并落盘；
//  6. 存档里已有时间戳的条目保留其时间戳，去重追加。
func buildHandbookGroupsFor(uid int32, store *storage.Store, cfg *config.ConfigManager) []*pb.HandbookGroup {
	now := int32(time.Now().Unix())
	times := make(map[int32]int32)
	hasPlayer := false
	if store != nil {
		if snap, ok := store.HandbookSnapshot(uid); ok {
			hasPlayer = true
			for _, g := range snap {
				if g != nil {
					times[g.ID] = g.Time
				}
			}
		}
	}
	out := make([]*pb.HandbookGroup, 0, len(times)+16)
	seen := make(map[int32]bool, len(times)+16)
	addGroup := func(id, t int32) {
		if id <= 0 || seen[id] {
			return
		}
		if t <= 0 {
			if v, ok := times[id]; ok && v != 0 {
				t = v
			} else {
				t = now
			}
		}
		seen[id] = true
		out = append(out, &pb.HandbookGroup{Id: proto.Int32(id), Time: proto.Int32(t)})
	}
	var toPersist []int32
	if store != nil {
		fm := config.GetFavorManager()
		for _, ag := range store.GetPlayerArmorGirls(uid) {
			if ag == nil {
				continue
			}
			agTime := int32(ag.GetTime)
			if ag.GetTime > 1_000_000_000_000 { // 毫秒 -> 秒
				agTime = int32(ag.GetTime / 1000)
			}
			if gid, ok := config.HandbookAGGroupIDForTableID(ag.TableID); ok {
				t := times[gid]
				if t <= 0 {
					t = agTime
				}
				addGroup(gid, t)
				if hasPlayer && times[gid] == 0 {
					times[gid] = t
					toPersist = append(toPersist, gid)
				}
			}
			if ag.Favorability > 0 && fm != nil {
				lv, _ := fm.CalcFavorLevel(ag.TableID, ag.Favorability)
				for _, vgid := range config.HandbookFavorVoiceGroupsFor(ag.TableID, lv) {
					vt := times[vgid]
					if vt <= 0 {
						vt = agTime
					}
					addGroup(vgid, vt)
					if hasPlayer && times[vgid] == 0 {
						times[vgid] = vt
						toPersist = append(toPersist, vgid)
					}
				}
			}
			if ag.FavorTime > 0 {
				if ogid, ok := config.HandbookOathPlotGroupIDForAG(ag.TableID); ok {
					ot := times[ogid]
					if ot <= 0 {
						ot = int32(ag.FavorTime)
						if ag.FavorTime > 1_000_000_000_000 {
							ot = int32(ag.FavorTime / 1000)
						}
					}
					addGroup(ogid, ot)
					if hasPlayer && times[ogid] == 0 {
						times[ogid] = ot
						toPersist = append(toPersist, ogid)
					}
				}
			}
		}
		// 支援战姬图鉴组（unlockContentType5）：4053/4034 等路径解锁的支援库存；
		// 支援面板“已拥有”只读 m_HandbookData[5][SupportagData.id]，必须在这里补组。
		for _, sg := range store.GetPlayerSupportGirls(uid) {
			if sg == nil {
				continue
			}
			sgTime := int32(sg.GetTime)
			if sg.GetTime > 1_000_000_000_000 { // 毫秒 -> 秒
				sgTime = int32(sg.GetTime / 1000)
			}
			if gid, ok := config.HandbookSupportGroupIDForID(sg.ID); ok {
				t := times[gid]
				if t <= 0 && sgTime > 0 {
					t = sgTime
				}
				addGroup(gid, t)
				if hasPlayer && times[gid] == 0 {
					times[gid] = t
					toPersist = append(toPersist, gid)
				}
			} else if cfg != nil {
				if gid, ok := cfg.SupportHandbookGroupFor(sg.ID); ok {
					t := times[gid]
					if t <= 0 && sgTime > 0 {
						t = sgTime
					}
					addGroup(gid, t)
					if hasPlayer && times[gid] == 0 {
						times[gid] = t
						toPersist = append(toPersist, gid)
					}
				}
			}
			if sg.Favorability > 0 && fm != nil {
				configAGID := sg.ShowID
				if configAGID <= 0 {
					configAGID = sg.ID
				}
				lv, _ := fm.CalcFavorLevel(configAGID, sg.Favorability)
				for _, vgid := range config.HandbookFavorVoiceGroupsFor(sg.ID, lv) {
					vt := times[vgid]
					if vt <= 0 && sgTime > 0 {
						vt = sgTime
					}
					addGroup(vgid, vt)
					if hasPlayer && times[vgid] == 0 {
						times[vgid] = vt
						toPersist = append(toPersist, vgid)
					}
				}
			}
		}
	}
	for _, g := range handbookEventGroupsFor(uid, store, cfg) {
		addGroup(g.GetId(), g.GetTime())
	}
	if hasPlayer {
		if times[config.HandbookUniversalGroupID] == 0 {
			times[config.HandbookUniversalGroupID] = now
			toPersist = append(toPersist, config.HandbookUniversalGroupID)
		}
		addGroup(config.HandbookUniversalGroupID, times[config.HandbookUniversalGroupID])
	}
	if store != nil && len(toPersist) > 0 {
		store.UnlockHandbook(uid, toPersist)
	}
	extra := make([]int32, 0, len(times))
	for id := range times {
		if !seen[id] {
			extra = append(extra, id)
		}
	}
	sort.Slice(extra, func(i, j int) bool { return extra[i] < extra[j] })
	for _, id := range extra {
		addGroup(id, times[id])
	}
	return out
}

// handbookEventGroupsFor 返回该玩家按 PvE 进度/母舰事件/活动道具已解锁的图鉴组。
//
// 判定真源（fail-closed，绝不凭空送「已完成」）：
//  1. 普通 section 组：PlayerPveState.Chapters[*].Sections[组id].State == Pass；
//  2. 活动 section 组：ActivitySections[组id].State == Pass（PassedSections 已合并）；
//  3. 特殊 CG 组：config.handbookGroupSectionOverride 映射到真实 section（如
//     20230001 猫球叛乱 → 16400952 猫球崛起1-3）；
//  4. 活动道具 CG 组：config.handbookGroupItemOverride 映射到道具 id，背包持有才发；
//  5. 母舰剧情组：MasterShip.TriggeredEventID 已含 eventNum（14017 或登录回填）。
//
// 旧实现只认「组 id == section id」且要求 len(EventIDs)>0，导致 type10-only 的
// 第九章 16100810 / 第三章 16100210 在通关后永不下载；本函数改用 HasContent()。
func handbookEventGroupsFor(uid int32, store *storage.Store, cfg *config.ConfigManager) []*pb.HandbookGroup {
	if store == nil || cfg == nil {
		return nil
	}
	groups := cfg.HandbookUnlockGroups()
	if len(groups) == 0 {
		return nil
	}
	// 老存档回填：客户端 106052 不发送 14017，但若当前房间/角色/好感已满足
	// HomeeventData 真源条件，就在登录/10017 组装时幂等补记（未满足不补）。
	store.BackfillEligibleHomeEvents(uid, cfg)
	passed := store.PassedSections(uid)
	homeTriggered := make(map[int32]bool)
	for _, id := range store.HomeTriggeredEventIDs(uid) {
		homeTriggered[id] = true
	}
	now := int32(time.Now().Unix())
	out := make([]*pb.HandbookGroup, 0, len(passed)+16)
	seen := make(map[int32]bool, len(passed)+16)
	add := func(id int32, firstPass int64) {
		if id <= 0 || seen[id] {
			return
		}
		t := int32(firstPass)
		if t <= 0 {
			t = now
		}
		seen[id] = true
		out = append(out, &pb.HandbookGroup{Id: proto.Int32(id), Time: proto.Int32(t)})
	}
	for _, g := range groups {
		if g == nil || g.ID <= 0 || !g.HasContent() {
			continue
		}
		// 活动道具 CG（2034/2038/3032/3033/3034）：没有节表，按背包持有解锁。
		if itemID, ok := config.HandbookGroupGateItem(g.ID); ok {
			if itemID > 0 && store.PlayerItemCount(uid, itemID) > 0 {
				add(g.ID, int64(now))
			}
			continue
		}
		// 母舰剧情组：组 id 就是 eventNum；只认已触发记录。
		if homeTriggered[g.ID] {
			add(g.ID, int64(now))
			continue
		}
		gateSectionID := g.ID
		if secID, ok := config.HandbookGroupGateSection(g.ID); ok {
			gateSectionID = secID
		}
		// 没有节表 → 进度不可知 → 安全跳过（不臆造通关状态）。
		if _, ok := cfg.GetSection(gateSectionID); !ok {
			continue
		}
		if t, ok := passed[gateSectionID]; ok {
			add(g.ID, t)
			continue
		}
		// 活动剧情关（sectionType=2）本身可能不产生 2010 Pass；若同活动章
		// 后续关卡已 Pass，说明该剧情节点已经越过，按后续关卡的首通时间补组。
		if t, ok := activityPlotFallbackPassTime(cfg, gateSectionID, passed); ok {
			add(g.ID, t)
		}
	}
	return out
}

// activityPlotFallbackPassTime 是活动剧情节点的进度回退：
// 组 id 对应 sectionType=2 的活动剧情关，若同章后续任一关卡已 Pass，则视为已越过。
// 只对活动章（TimeeventchapterData.sections）生效；主线剧情仍要求自身真的 Pass。
func activityPlotFallbackPassTime(cfg *config.ConfigManager, sectionID int32, passed map[int32]int64) (int64, bool) {
	if cfg == nil || sectionID <= 0 || len(passed) == 0 {
		return 0, false
	}
	sec, ok := cfg.GetSection(sectionID)
	if !ok || sec == nil || sec.SectionType != 2 {
		return 0, false
	}
	chapterID, ok := cfg.ActivityChapterOfSection(sectionID)
	if !ok || chapterID <= 0 {
		return 0, false
	}
	ch, ok := cfg.GetActivityChapter(chapterID)
	if !ok || ch == nil || len(ch.Sections) == 0 {
		return 0, false
	}
	idx := -1
	for i, id := range ch.Sections {
		if id == sectionID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return 0, false
	}
	for j := idx + 1; j < len(ch.Sections); j++ {
		if t, ok := passed[ch.Sections[j]]; ok {
			return t, true
		}
	}
	return 0, false
}

// HandleGetHandbook 处理 10017 拉取图鉴。
func (h *HandbookHandler) HandleGetHandbook(uid int32) (*pb.GetHandbookRsp, error) {
	groups := buildHandbookGroupsFor(uid, h.store, h.cfg)
	log.Printf("[HANDBOOK] 10017 uid=%d 下发图鉴 %d 组", uid, len(groups))
	return &pb.GetHandbookRsp{
		ErrorCode: int32(pb.Err_Success),
		Handbook:  groups,
	}, nil
}

// BuildSectionUnlockDelta 返回「某一关结算后需要增量下发的图鉴事件组」，
// 供网关拼进 10011 的 handbook 字段（wire tag 0x92 0x01 = field 18, bytes）。
//
// 为什么只发单组：客户端 HandbookDataManager.UpdateData（:399-431）→ AddData
// （:435-497）是纯增量 upsert（m_HandbookData[type][eventID] = time），不发全量
// 也能让图鉴页 x/y 当次刷新；全量重发只会撑大推送并覆盖已有时间戳。
//
// 特殊 CG 组（20230001 → 16400952 猫球崛起1-3）在 GetHandbookUnlockGroup(关卡 id)
// 查不到时按反向映射把组 id 换成真实图鉴组，保证活动关 Pass 当次也能刷 CG。
//
// 返回 nil 表示「没有该 id 的图鉴组 / 该关未通关 / 该组不服务任何内容（EVENT 或 CG）」——
// 调用方不得发包（未通关绝不能刷成已完成）。
func (h *HandbookHandler) BuildSectionUnlockDelta(uid, sectionID int32) *pb.PlayerChangeInfo {
	if h == nil || h.store == nil || h.cfg == nil || sectionID <= 0 {
		return nil
	}
	groupIDs := make([]int32, 0, 2)
	seen := make(map[int32]bool, 2)
	if g, ok := h.cfg.GetHandbookUnlockGroup(sectionID); ok && g != nil && g.HasContent() {
		groupIDs = append(groupIDs, sectionID)
		seen[sectionID] = true
	}
	// 特殊 CG 组：同一关可能既有自己的 type11 剧情组，又有异号 CG 组
	// （16400952 猫球崛起1-3 → 额外 20230001 猫球叛乱 CG）。
	if gid, mapped := config.HandbookGroupForGatedSection(sectionID); mapped && !seen[gid] {
		if g, ok := h.cfg.GetHandbookUnlockGroup(gid); ok && g != nil && g.HasContent() {
			groupIDs = append(groupIDs, gid)
			seen[gid] = true
		}
	}
	sec, ok := h.store.GetPlayerSection(uid, sectionID)
	if !ok || sec == nil || sec.State != model.SectionStatePass {
		return nil
	}
	t := int32(sec.FirstPassTime)
	if t <= 0 {
		t = int32(time.Now().Unix())
	}
	// P1：活动章战斗关 Pass 时，把同章中位于它之前的剧情节点组一并增量下发。
	// 客户端在活动地图上本来就要越过这些剧情格才能到达战斗关；若等下次登录/10017
	// 才靠 activityPlotFallbackPassTime 补发，图鉴活动页当次仍是锁定。
	if chID, ok := h.cfg.ActivityChapterOfSection(sectionID); ok && chID > 0 {
		if ch, ok := h.cfg.GetActivityChapter(chID); ok && ch != nil && len(ch.Sections) > 0 {
			for _, sid := range ch.Sections {
				if sid == sectionID {
					break
				}
				if seen[sid] {
					continue
				}
				secCfg, ok := h.cfg.GetSection(sid)
				if !ok || secCfg == nil || secCfg.SectionType != 2 {
					continue
				}
				g, ok := h.cfg.GetHandbookUnlockGroup(sid)
				if !ok || g == nil || !g.HasContent() {
					continue
				}
				seen[sid] = true
				groupIDs = append(groupIDs, sid)
			}
		}
	}
	if len(groupIDs) == 0 {
		return nil
	}
	out := make([]pb.PlayerChangeHandbook, 0, len(groupIDs))
	for _, gid := range groupIDs {
		out = append(out, pb.PlayerChangeHandbook{ID: gid, Time: t})
	}
	return &pb.PlayerChangeInfo{Handbook: out}
}

// BuildHomeEventUnlockDelta 返回「本次新触发的母舰剧情事件」对应的图鉴组增量，
// 供 14017 网关拼进 10011 field 18。组 id 就是 eventNum（604010xx）。
//
// 只下发 HomeeventData 已核的 eventNum 且配置存在 HasContent 的组；空列表返回 nil，
// 调用方不得当空包发出。
func (h *HandbookHandler) BuildHomeEventUnlockDelta(eventNums []int32) *pb.PlayerChangeInfo {
	if h == nil || h.cfg == nil || len(eventNums) == 0 {
		return nil
	}
	now := int32(time.Now().Unix())
	seen := make(map[int32]bool, len(eventNums))
	out := make([]pb.PlayerChangeHandbook, 0, len(eventNums))
	for _, id := range eventNums {
		if id <= 0 || seen[id] {
			continue
		}
		g, ok := h.cfg.GetHandbookUnlockGroup(id)
		if !ok || g == nil || !g.HasContent() {
			continue
		}
		seen[id] = true
		out = append(out, pb.PlayerChangeHandbook{ID: id, Time: now})
	}
	if len(out) == 0 {
		return nil
	}
	return &pb.PlayerChangeInfo{Handbook: out}
}

// BuildSupportUnlockDelta 返回「本次新解锁支援战姬对应的图鉴组」，
// 供网关拼进 10011 的 handbook 字段（field 18）。
//
// 与 BuildSectionUnlockDelta 的区别：支援组 id 不是关卡 sectionId，必须用
// cfg.SupportHandbookGroupFor 从 SupportagData.id 反查（如 22000001 -> 22001）。
// 客户端 HandbookDataManager.UpdateData -> AddData 会把组展开成
// m_HandbookData[5][22000001]，支援面板据此把“未获得”切成“已拥有”。
//
// 返回 nil 表示没有可下发的组（未知支援 id / 空列表），调用方不得发包。
func (h *HandbookHandler) BuildSupportUnlockDelta(newSupports []*pb.SupportGirl) *pb.PlayerChangeInfo {
	if h == nil || h.cfg == nil || len(newSupports) == 0 {
		return nil
	}
	now := int32(time.Now().Unix())
	seen := make(map[int32]bool, len(newSupports))
	out := make([]pb.PlayerChangeHandbook, 0, len(newSupports))
	for _, sg := range newSupports {
		if sg == nil {
			continue
		}
		gid, ok := h.cfg.SupportHandbookGroupFor(sg.GetId())
		if !ok || seen[gid] {
			continue
		}
		seen[gid] = true
		out = append(out, pb.PlayerChangeHandbook{ID: gid, Time: now})
	}
	if len(out) == 0 {
		return nil
	}
	return &pb.PlayerChangeInfo{Handbook: out}
}

// HandleUnlockHandbook 处理 10121 解锁图鉴。
//
// 返回值第二个是解锁后的全量图鉴组（与 10017 回包同源同构）。注意：网关层 t46 起
// 不再把它编码成 10018 下发（死通道），仅作存档口径一致性之用。
// 配表 HandbookentryData_Xls 没有消耗列（字段只有 id/type/layoutType/fileType/
// title/number/desc/relateEntry）⇒ 解锁不扣任何资产，也无需 Delta Sync；
// 若将来接入带消耗的解锁表，在这里补扣费并走 GrantRewards/CurrencySnapshot。
func (h *HandbookHandler) HandleUnlockHandbook(uid int32, req *pb.UnlockHandbookReq) (*pb.UnlockHandbookRsp, []*pb.HandbookGroup, error) {
	if h == nil || h.store == nil {
		return &pb.UnlockHandbookRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)}, nil, nil
	}
	ids := req.GetHandbookId()
	if len(ids) == 0 {
		return &pb.UnlockHandbookRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)}, nil, nil
	}
	// 按组类型执行精确资格门控（所有请求均为 UnlockData_Xls 组 ID体系），任一不合格即整包拒绝、不写存档。
	agList := h.store.GetPlayerArmorGirls(uid)
	supList := h.store.GetPlayerSupportGirls(uid)
	var passed map[int32]int64
	valid := make([]int32, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		ok, reason := h.isHandbookGroupEligibleForUnlock(uid, id, agList, supList, &passed)
		if !ok {
			log.Printf("[HANDBOOK] 10121 uid=%d 拒绝解锁图鉴 id=%d（%s），整包拒绝", uid, id, reason)
			return &pb.UnlockHandbookRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)}, nil, nil
		}
		valid = append(valid, id)
	}
	if len(valid) == 0 {
		return &pb.UnlockHandbookRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_FAIL)}, nil, nil
	}
	unlocked := h.store.UnlockHandbook(uid, valid)
	log.Printf("[HANDBOOK] 10121 uid=%d 请求解锁 %v，当前存档已解锁 %d 组", uid, valid, len(unlocked))
	groups := buildHandbookGroupsFor(uid, h.store, h.cfg)
	return &pb.UnlockHandbookRsp{ErrorCode: int32(pb.Err_Success)}, groups, nil
}

// isHandbookGroupEligibleForUnlock 按 UnlockData_Xls 所属组类型核验玩家是否具备点亮资格。
// 各组集合与配表真源互斥：通用(99999999) / 战姬(type1) / 支援(type5) / 誓约(type14) /
// 好感语音(type3) / 事件CG词条(HandbookUnlockGroup_Xls：道具/母舰事件/关卡/无前置活动)。
func (h *HandbookHandler) isHandbookGroupEligibleForUnlock(
	uid, id int32,
	agList []*model.ArmorGirl,
	supList []*model.SupportGirl,
	passedCache *map[int32]int64,
) (bool, string) {
	if id == config.HandbookUniversalGroupID {
		return true, ""
	}
	if config.IsAGHandbookGroupID(id) {
		for _, ag := range agList {
			if ag == nil {
				continue
			}
			if gid, ok := config.HandbookAGGroupIDForTableID(ag.TableID); ok && gid == id {
				return true, ""
			}
		}
		return false, "ag not owned"
	}
	if config.IsSupportHandbookGroupID(id) || (h.cfg != nil && h.cfg.IsSupportHandbookGroupID(id)) {
		for _, sg := range supList {
			if sg == nil {
				continue
			}
			if gid, ok := config.HandbookSupportGroupIDForID(sg.ID); ok && gid == id {
				return true, ""
			}
			if h.cfg != nil {
				if gid, ok := h.cfg.SupportHandbookGroupFor(sg.ID); ok && gid == id {
					return true, ""
				}
			}
		}
		return false, "support ag not owned"
	}
	if config.IsOathPlotHandbookGroupID(id) {
		for _, ag := range agList {
			if ag == nil || ag.FavorTime <= 0 {
				continue
			}
			if ogid, ok := config.HandbookOathPlotGroupIDForAG(ag.TableID); ok && ogid == id {
				return true, ""
			}
		}
		return false, "oath not completed"
	}
	if config.IsFavorVoiceHandbookGroupID(id) {
		fm := config.GetFavorManager()
		if fm != nil {
			for _, ag := range agList {
				if ag == nil || ag.Favorability <= 0 {
					continue
				}
				lv, _ := fm.CalcFavorLevel(ag.TableID, ag.Favorability)
				if slices.Contains(config.HandbookFavorVoiceGroupsFor(ag.TableID, lv), id) {
					return true, ""
				}
			}
			for _, sg := range supList {
				if sg == nil || sg.Favorability <= 0 {
					continue
				}
				configAGID := sg.ShowID
				if configAGID <= 0 {
					configAGID = sg.ID
				}
				lv, _ := fm.CalcFavorLevel(configAGID, sg.Favorability)
				if slices.Contains(config.HandbookFavorVoiceGroupsFor(sg.ID, lv), id) {
					return true, ""
				}
			}
		}
		return false, "favor voice level not reached or entity not owned"
	}
	if h.cfg != nil {
		if g, found := h.cfg.GetHandbookUnlockGroup(id); found && g != nil && g.HasContent() {
			if itemID, ok := config.HandbookGroupGateItem(g.ID); ok {
				if itemID > 0 && h.store.PlayerItemCount(uid, itemID) > 0 {
					return true, ""
				}
				return false, fmt.Sprintf("gate item %d not owned", itemID)
			}
			if knownHome, homeOK := h.store.IsHomeEventHandbookEligible(uid, g.ID, h.cfg); knownHome {
				if homeOK {
					return true, ""
				}
				return false, "home event prerequisites not met"
			}
			gateSectionID := g.ID
			if secID, ok := config.HandbookGroupGateSection(g.ID); ok {
				gateSectionID = secID
			}
			if _, hasSec := h.cfg.GetSection(gateSectionID); hasSec {
				if *passedCache == nil {
					*passedCache = h.store.PassedSections(uid)
				}
				if _, ok := (*passedCache)[gateSectionID]; ok {
					return true, ""
				}
				if _, ok := activityPlotFallbackPassTime(h.cfg, gateSectionID, *passedCache); ok {
					return true, ""
				}
				return false, fmt.Sprintf("gate section %d not passed", gateSectionID)
			}
			// 无关卡/道具/母舰前置的活动剧情组（如莱莎炼金默认剧情 70000010..70000039），合法放行。
			return true, ""
		}
	}
	return false, "unknown handbook group"
}

// DiffHandbookGroups 计算 before -> after 新增解锁的图鉴组增量列表（按 id 升序）。
func DiffHandbookGroups(before, after map[int32]int32) []pb.PlayerChangeHandbook {
	if len(after) == 0 {
		return nil
	}
	now := int32(time.Now().Unix())
	var ids []int32
	for id := range after {
		if id <= 0 {
			continue
		}
		if _, seen := before[id]; !seen {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]pb.PlayerChangeHandbook, 0, len(ids))
	for _, id := range ids {
		t := after[id]
		if t <= 0 {
			t = now
		}
		out = append(out, pb.PlayerChangeHandbook{ID: id, Time: t})
	}
	return out
}
