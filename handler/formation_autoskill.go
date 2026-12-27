package handler

import (
	"fmt"
	"sort"

	"server/combat"
	"server/config"
	"server/pb"
	"server/storage"
)

// buildAutoSkillEntries 组装 1006 GetAgAutoSkill 的回包条目（t2：全档/全形态回读）。
//
// 默认档（indices：1-4 ∪ 已存改名档，change==0 空槽）为基础，再叠加该战姬**全部已保存方案**
// （storage.GetAutoSkillPlansOfTable：每个方案序号 × 每个变身形态各一条）。
//
// 为什么不能复用 GetAutoSkillPlansForSend：那个 helper 为 6001 战斗面板服务，每个战姬只返回
// 「当前生效」的一套。1006 是玩家编辑面板的读取入口，只回一套会让玩家切到形态 1 时看到空方案，
// 也就无法把已保存的全部档位/形态内容与名称回显（t2 验收①）。两条读取路径语义不同，不可互换。
//
// 客户端消费点：UIAutoSettingCtrl.RefreshSkill :510-538 按 (index=方案序号, change=形态)
// 查条目后渲染 entry.skillConfig（读 skillId/index/skillPos）；Utility.AutoSkillSet :16721
// 在 change!=0 时读 skillConfig[1].index，故「change!=0 且无槽位」的方案不下发，
// 避免客户端索引空表。
func buildAutoSkillEntries(store *storage.Store, uid, agTableID int32, indices []int32, names map[int32]string) []*pb.AutoSkillEntry {
	return mergeAutoSkillEntries(agTableID, indices, names,
		store.GetAutoSkillPlansOfTable(uid, agTableID), DefaultAutoSkillSlots(agTableID))
}

// DefaultAutoSkillSlots 生成默认档的 skillConfig：该战姬 skillInfo 全部技能，
// 默认释放顺序/条件/目标优先级全部取 SkilloverviewData 的配表真源列。
//
// 为什么默认档必须带内容（2026-11-03 实测）：1006 原实现对未保存的默认档只发
// {ID,Index,Change,Name}，不带 field 3。客户端 Utility.AutoSkillSet :16697 在
// change==0 分支不碰 skillConfig，但 UIAutoSettingCtrl.initData :1302 会
// `for k = 1, #mSkillData.autoSkill[i].skillConfig do` 逐档遍历，RefreshSkill :522
// 同样按 skillConfig 建格子 —— 空表即"面板打开后中间技能格子全空、玩家无法编辑"。
//
// 取值口径对齐客户端「恢复默认设置」UIAutoSettingCtrl.SureRestData :259-265：
//   - index            <- autoOrder
//   - selectAutoCondition <- defaultAutoCondition
//   - selectAutoPriority  <- defaultAutoPriority
//
// 有 skillId 才能让客户端 SkilloverviewData_Xls.GetExcelData 取到行
// （RefreshSkill :532 与 SetSkillCell :568 都直接解引用，0/未知 id 会崩）。
//
// 同一 skillPos 出现多次时后者覆盖前者，与客户端 initData :1308-1313
// 「按 skillPos 反查 skillId」的行为一致。输出按 autoOrder 升序，与客户端
// initData :1316-1321 的 table.sort(index) 结果一致。
//
// 导出原因（2026-11-04）：6001 的 buildAutoConfig 也要为「从未保存过方案」的出战战姬
// 下发同一份默认档（客户端 UIAutoCombatCtrl.SetSkillcell :1288-1306 在 autoSkill 为 nil
// 时走配表行分支，那条分支的元素没有 skillId，GetExcelData(nil) 直接崩
// 「attempt to index local 'tempskilldata' (a nil value)」）。两处必须同源，
// 否则 1006 面板与战斗内面板的默认技能顺序会漂移。
func DefaultAutoSkillSlots(agTableID int32) []combat.SkillPlanSlot {
	if agTableID <= 0 {
		return nil
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return nil
	}
	agCfg, ok := cfg.GetArmorGirl(agTableID)
	if !ok || agCfg == nil || len(agCfg.SkillInfo) == 0 {
		return nil
	}
	byPos := make(map[int32]combat.SkillPlanSlot, len(agCfg.SkillInfo))
	for _, skillID := range agCfg.SkillInfo {
		if skillID <= 0 {
			continue
		}
		ov, ok := cfg.GetSkillOverview(skillID)
		if !ok || ov == nil || ov.SkillPos < 1 || ov.SkillPos > 3 {
			continue
		}
		// 2026-11-30：被动的 S2（全库 61 名战姬，如 SP蕾拉 15021502、风魔 15004302）
		// 永远不能被自动战斗主动释放，写进默认方案只会多一个死槽（客户端面板显示
		// 「被动」，服务端 ChooseSkillForWithPlan 也会跳过），并挤占 S1/S3 的排序。
		// 与客户端 CombatMainController 跳过 isPassive 的既有语义对齐。
		if ov.IsPassive == 1 {
			continue
		}
		byPos[ov.SkillPos] = combat.SkillPlanSlot{
			SkillPos:  ov.SkillPos,
			Condition: ov.DefaultAutoCondition,
			Priority:  ov.DefaultAutoPriority,
			Index:     ov.AutoOrder,
			SkillID:   skillID,
		}
	}
	if len(byPos) == 0 {
		return nil
	}
	out := make([]combat.SkillPlanSlot, 0, len(byPos))
	for _, slot := range byPos {
		out = append(out, slot)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Index != out[j].Index {
			return out[i].Index < out[j].Index
		}
		return out[i].SkillPos < out[j].SkillPos
	})
	return out
}

// mergeAutoSkillEntries 纯函数：默认档 ∪ 该战姬全部已保存方案。
//
// 规则（客户端按 (index, change) 唯一命中一条）：
//   - change==0 且 planID 命中默认档 → 替换该默认档（带完整 skillConfig/use/name）；
//   - change==0 但 planID 不在默认档 → 追加（玩家自建的第 5 档）；
//   - change!=0 → 一律追加（与同序号默认档并存，客户端按当前形态命中其一）；
//     但无槽位的 change!=0 方案不下发，避免 Utility.AutoSkillSet :16721 索引空表。
//
// 输出顺序确定：先按 indices 升序输出基础档，再按 planID 升序、同 planID 内 change 升序
// 输出追加的已保存方案，保证同一存档的 1006 回包内容稳定。
func mergeAutoSkillEntries(agTableID int32, indices []int32, names map[int32]string, plans []combat.AutoSkillPlan, defaultSlots []combat.SkillPlanSlot) []*pb.AutoSkillEntry {
	out := make([]*pb.AutoSkillEntry, 0, len(indices)+len(plans))
	emitted := make(map[[2]int32]bool, len(plans))

	byKey := make(map[[2]int32]combat.AutoSkillPlan, len(plans))
	for _, plan := range plans {
		byKey[[2]int32{plan.PlanID, plan.Change}] = plan
	}

	for _, idx := range indices {
		if plan, ok := byKey[[2]int32{idx, 0}]; ok {
			out = append(out, autoSkillEntryFromPlan(plan, names[idx]))
			emitted[[2]int32{idx, 0}] = true
			continue
		}
		// 未保存的默认档：带 skillConfig，否则客户端面板打开后中间格子全空
		// （UIAutoSettingCtrl.initData :1302 / RefreshSkill :522 按该字段建格）。
		out = append(out, &pb.AutoSkillEntry{
			ID:          agTableID,
			Index:       idx,
			Change:      0,
			Name:        names[idx],
			SkillConfig: slotsToPbSkillConfigs(defaultSlots),
		})
	}

	ordered := append([]combat.AutoSkillPlan(nil), plans...)
	sort.SliceStable(ordered, func(i, j int) bool {
		if ordered[i].PlanID != ordered[j].PlanID {
			return ordered[i].PlanID < ordered[j].PlanID
		}
		return ordered[i].Change < ordered[j].Change
	})
	for _, plan := range ordered {
		key := [2]int32{plan.PlanID, plan.Change}
		if emitted[key] {
			continue
		}
		if plan.Change != 0 && len(plan.Slots) == 0 {
			continue
		}
		out = append(out, autoSkillEntryFromPlan(plan, names[plan.PlanID]))
		emitted[key] = true
	}
	return out
}

// slotsToPbSkillConfigs 把方案槽位转成 1006 的 skillConfig 子消息列表。
// 与 autoSkillEntryFromPlan :92-101 同源，抽出来给默认档复用（避免两处字段口径漂移）。
func slotsToPbSkillConfigs(slots []combat.SkillPlanSlot) []*pb.SkillConfig {
	if len(slots) == 0 {
		return nil
	}
	out := make([]*pb.SkillConfig, 0, len(slots))
	for _, slot := range slots {
		skillPos, cond, prio, order, skillID := slot.SkillPos, slot.Condition, slot.Priority, slot.Index, slot.SkillID
		out = append(out, &pb.SkillConfig{
			SkillPos:            &skillPos,
			SelectAutoCondition: &cond,
			SelectAutoPriority:  &prio,
			Index:               &order,
			SkillId:             &skillID,
		})
	}
	return out
}

// autoSkillEntryFromPlan 把已保存方案转成 1006 条目（字段与 6001 的 autoSkillFromPlan 对齐）。
// name 非空优先（1008 改名落库值），否则回退方案自带名。
func autoSkillEntryFromPlan(plan combat.AutoSkillPlan, name string) *pb.AutoSkillEntry {
	if name == "" {
		name = plan.Name
	}
	entry := &pb.AutoSkillEntry{
		ID:          plan.TableID,
		Index:       plan.PlanID,
		Change:      plan.Change,
		Use:         plan.Use,
		Name:        name,
		SkillConfig: slotsToPbSkillConfigs(plan.Slots),
	}
	return entry
}

// normalizeSavedAutoSkillSlots 把 1007 入库的槽位按 skillId 的配表真源归一化：
//   - SkillID>0 时必须能查到 SkilloverviewData，且不能是被动（isPassive=1）；
//     无效/被动槽直接丢弃（旧客户端把 RANK 展示行 15000916 当 S3 存过）。
//   - skillPos 一律以配表 SkillPos 为准（15000916 的 skillPos 已由 3 修为 2）。
//   - SkillID==0 的旧档/默认档保持原 SkillPos，不做误删（客户端历史上存过空 id）。
func normalizeSavedAutoSkillSlots(slots []combat.SkillPlanSlot) []combat.SkillPlanSlot {
	if len(slots) == 0 {
		return nil
	}
	cfg := config.GetConfigManager()
	out := make([]combat.SkillPlanSlot, 0, len(slots))
	for _, slot := range slots {
		if slot.SkillPos <= 0 {
			continue
		}
		if slot.SkillID > 0 && cfg != nil {
			ov, ok := cfg.GetSkillOverview(slot.SkillID)
			if !ok || ov == nil || ov.IsPassive == 1 || ov.SkillPos < 1 || ov.SkillPos > 3 {
				continue
			}
			slot.SkillPos = ov.SkillPos
		}
		out = append(out, slot)
	}
	return out
}

// HandleSetAgAutoSkill 处理 CmdID 1007（保存自动技能方案）。返回已编码 S2C。
//
// 客户端发包 UIAutoSettingCtrl.lua:1342 SendSkill：agUniqId 填战姬实例 GUID，
// autoSkill[i].id 才是战姬 TableID（CombatMainController 按 TableID 查方案）。
// 服务端先按「实例 GUID → 存档战姬 → TableID」归一，再交给
// storage.SaveAutoSkillPlans（按 (uid, TableID, 方案序号, 形态) upsert 原子落盘），
// 因此战斗代打（GetAutoSkillPlanSlots）、6001 回填（GetAutoSkillPlansForSend）与
// 1006 回读（GetAutoSkillPlansOfTable）读到的键与 1007 保存一致。
//
// 回包仅 errorCode（PlayerAndMall.proto:592 SetAgAutoSkill_S2C{required int32 errorCode = 1}），
// 客户端 UIAutoSettingCtrl 只判 0；无法定位战姬（GUID 与方案都不带 TableID）时回 FAIL，
// 不用空成功掩盖。
func (h *PlayerHandler) HandleSetAgAutoSkill(uid int32, req *combat.SetAgAutoSkillReq) ([]byte, error) {
	if req == nil {
		return nil, fmt.Errorf("nil SetAgAutoSkillReq")
	}
	tableID := int32(0)
	if ag, ok := h.store.GetArmorGirl(uid, req.AgUniqID); ok && ag != nil {
		tableID = ag.TableID
	}
	// 【use 回填】（2026-11-03 实测修正）
	// 客户端 UIAutoSettingCtrl.copyData :1384 保存时对所有条目硬编码 `_a.use = 0`，
	// 玩家「启用哪一档」只由编队槽位 auto_skill_index 承载（initData :1291-1295 用
	// `index == skillIndex` 判 use=1；SaveSkill :1359 走 msg.autoSkillIndex）。
	// 服务端若不回填，存档里 use 全 0，与玩家真实选择不符；此处按 req.AutoSkillIndex
	// 归一，使 1006 回读与 6001 下发的 use 都与玩家最后选择一致。
	// 语义对齐客户端 initData：命中所选档 → use=1，其余 → use=0（不做多档并存的去重，
	// 客户端同一 (index, change) 只有一条，所以只可能命中一条）。
	plans := make([]combat.AutoSkillPlan, 0, len(req.Plans))
	for _, plan := range req.Plans {
		if plan.TableID <= 0 {
			plan.TableID = tableID
		}
		if plan.TableID <= 0 {
			continue
		}
		if req.AutoSkillIndex > 0 {
			if plan.PlanID == req.AutoSkillIndex {
				plan.Use = 1
			} else {
				plan.Use = 0
			}
		}
		// 2026-11-30：SkillPos 以 skillId 的配表真源为准归一化。
		// 旧存档/错误客户端可能送来 (skillPos=3, skillId=15000916) 这类展示行错槽；
		// 该行 note/sum 都是 S2、配表 skillPos 已修为 2，入库必须按同一真源写回，
		// 否则服务端自动战斗会把 2 技能当必杀槽释放。SkillID==0 的旧档保持原样。
		plan.Slots = normalizeSavedAutoSkillSlots(plan.Slots)
		plans = append(plans, plan)
	}
	if len(plans) == 0 {
		formationErrLog("SetAgAutoSkill bad args uid=%d agUniqId=%d plans=%d", uid, req.AgUniqID, len(req.Plans))
		return combat.MarshalSetAgAutoSkillRsp(int32(pb.ErrorEnum_ErrorEnum_FAIL)), nil
	}
	h.store.SaveAutoSkillPlans(uid, plans)
	// 1007 附带的选择号（squadId + autoSkillIndex）落编队槽位：与 1004 同源，
	// 冷加载后编队回读的槽位选择与玩家最后一次选择一致。找不到队/槽位不 fail
	// 整包（主业存方案已成功）。
	//
	// squadId == -1 是竞技场防守编队（客户端 UIAutoSettingCtrl.SendSkill :1345-1347
	// 在 JJCDefTeamInfo 面板里固定发 -1），选择号要写回 PVP.DefendSet 而不是普通编队。
	if req.AutoSkillIndex > 0 && req.AgUniqID > 0 {
		switch {
		case req.SquadID == -1:
			if !h.store.SetPVPDefendSlotAutoSkillIndex(uid, req.AgUniqID, req.AutoSkillIndex) {
				formationErrLog("SetAgAutoSkill 竞技场防守槽位未命中 uid=%d agUniqId=%d index=%d",
					uid, req.AgUniqID, req.AutoSkillIndex)
			}
		case req.SquadID > 0:
			h.store.SetFormationSlotAutoSkillIndex(uid, req.SquadID, req.AgUniqID, req.AutoSkillIndex)
		}
	}
	return combat.MarshalSetAgAutoSkillRsp(int32(pb.Err_Success)), nil
}
