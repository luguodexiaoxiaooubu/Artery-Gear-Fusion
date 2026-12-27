package storage

import (
	"slices"
	"sort"

	"server/model"
)

// 自动战斗「技能释放方案」持久层（t6 / t2 引入，2026-11-04 改为随存档入库）。
//
// 数据落点：AutoBattleConfig.SkillPlans（domainAutoBattleConfigs 的一行，dkey=uid），
// 随 storeSnapshot 全量快照进 SQLite；不再写 data/autobattle_skill.json。
// 旧 JSON 文件已彻底下线：运行期不读不写、不再导入。
//
// 数据形状 tableID -> planID -> change -> model.AutoSkillPlan，直接对应客户端
// 1007 SetAgAutoSkillC2S（PlayerAndMall.proto:592，发包入口 UIAutoSettingCtrl.lua:1342）：
//
//	SetAgAutoSkillC2S{ agUniqId=1, repeated AutoSkill autoSkill=2, squadId=3, autoSkillIndex=4 }
//	AutoSkill{ id=1(TableID) index=2(方案序号) skillConfig=3 change=4 use=5 name=6 }
//	SkillConfig{ skillPos=1 selectAutoCondition=2 selectAutoPriority=3 index=4 skillId=5 }
//
// 为什么键里必须有 change（t2）：change 是战姬变身形态。客户端
// CombatMainController.lua:2237-2563 按 (id, index, change) 三元组定位一套方案，
// 同档不同形态是两套独立方案；早期实现只用 (tableID, planID) 两元键，保存形态 1 会
// 原地覆盖形态 0 的方案（玩家默认形态方案被悄悄替换，进图后选招变样）。
//
// 落盘语义：按 (uid, tableID, planID, change) upsert 合并（1007 可能只带玩家刚编辑的
// 那套方案，其余方案必须保留）；只有 Use==1 的方案参与选招，见 GetAutoSkillPlanSlots。

// AutoSkillPlansOfTable 是一个战姬的全部方案：planID(方案序号) -> change(形态) -> 方案。
type AutoSkillPlansOfTable map[int32]map[int32]model.AutoSkillPlan

// MaxAutoSkillPlanID 是客户端技能方案序号的合法上界。
//
// 真源 client_dump/lua/UI/UIMap/UIAutoSettingCtrl.lua:437：
// `if mplanid > 4 then x = mplanid - 4 end` —— 方案按钮每套形态 4 个，
// 方案序号按形态连续编号（形态 0: 1..4，形态 1: 5..8），故合法范围是 1..8。
// 历史 1007 曾夹带 index=0 的空壳方案；它既不能下发（客户端 autoSkill[0]
// 不存在），也不能被 effectivePlanLocked 选成生效档。
const MaxAutoSkillPlanID int32 = 8

// validAutoSkillPlanID 判断方案序号是否落在客户端可寻址的合法范围。
func validAutoSkillPlanID(planID int32) bool {
	return planID > 0 && planID <= MaxAutoSkillPlanID
}

// ValidAutoSkillPlanForm 判断 (方案序号, 形态) 是否可以进入 6001 组包与战斗选档。
//
// 硬约束来自客户端基础形态的数组下标：UIAutoCombatCtrl.lua:526-528 只把
// change==0 的条目写进 SkillAgdata.autoSkill[index]，而基础形态只有 4 个格子；
// 一旦旧档含 (change=0, index=5..8)，该条目会插到 autoSkill[5..8]，令
// autoSkill[1] 之后出现空洞、#autoSkill 失序，面板与战斗技能格随之错位。
// 因此 change==0 的合法序号严格是 1..4，不能是 5..8。
//
// change!=0（变身/其它形态）的条目不会被写进上述数组（:526 只收 change==0），
// 序号只作服务端存档键；既有存档、1006 编辑器与 t2「同档不同形态互不覆盖」
// 契约允许它与基础档同号（例如 change=2,index=3），故 1..8 全部保留，
// 不做跨形态误伤。
func ValidAutoSkillPlanForm(planID, change int32) bool {
	if !validAutoSkillPlanID(planID) || change < 0 {
		return false
	}
	if change == 0 {
		return planID <= 4
	}
	return true
}

// normalizeSkillPlan 去掉无法映射到战斗技能的槽位（skillPos<=0），并按 planID 归一。
// 不做数值区间校验：客户端可配置的 skillPos 只有 1~3，越界槽位在选招时自然取不到技能。
func normalizeSkillPlan(plan model.AutoSkillPlan) model.AutoSkillPlan {
	out := plan
	out.Slots = make([]model.SkillPlanSlot, 0, len(plan.Slots))
	for _, s := range plan.Slots {
		if s.SkillPos <= 0 {
			continue
		}
		out.Slots = append(out.Slots, s)
	}
	return out
}

// SaveAutoSkillPlans 写入 1007 携带的全部技能方案并标记存档待落库。
// 仅应在 1007 SetAgAutoSkill 分发处调用；tableID<=0 的方案无法在战斗中定位战姬，直接忽略。
// 键为 (uid, tableID, planID, change)：同战姬同档的不同形态各存一份，互不覆盖。
func (s *Store) SaveAutoSkillPlans(uid int32, plans []model.AutoSkillPlan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.autoBattleConfigLocked(uid)
	if cfg.SkillPlans == nil {
		cfg.SkillPlans = make(map[int32]AutoSkillPlansOfTable)
	}
	for _, plan := range plans {
		// 20261130：只接受客户端可寻址的合法方案序号（1..8）。历史空壳 index=0
		// 与越界序号不再入库，避免污染 effectivePlanLocked 的选择与 6001 下发。
		if plan.TableID <= 0 || !validAutoSkillPlanID(plan.PlanID) {
			continue
		}
		ofTable := cfg.SkillPlans[plan.TableID]
		if ofTable == nil {
			ofTable = make(AutoSkillPlansOfTable)
			cfg.SkillPlans[plan.TableID] = ofTable
		}
		variants := ofTable[plan.PlanID]
		if variants == nil {
			variants = make(map[int32]model.AutoSkillPlan)
			ofTable[plan.PlanID] = variants
		}
		variants[plan.Change] = normalizeSkillPlan(plan)
	}
	s.savePlayerLocked(uid)
}

// SaveAutoSkillPlans 是 Store.SaveAutoSkillPlans 的包级入口（handler/测试沿用旧签名）。
// 方案已随快照入库，写失败只会发生在快照序列化，故此处恒返回 nil 以保持既有调用点语义。
func SaveAutoSkillPlans(uid int32, plans []model.AutoSkillPlan) error {
	GetStore().SaveAutoSkillPlans(uid, plans)
	return nil
}

// autoSkillPlansOfTableLocked 返回该战姬的方案表（只读引用；nil 表示无方案）。
// Caller must hold s.mu（读锁即可）。
func (s *Store) autoSkillPlansOfTableLocked(uid, tableID int32) AutoSkillPlansOfTable {
	cfg := s.autoBattleConfigOrNilLocked(uid)
	if cfg == nil {
		return nil
	}
	return cfg.SkillPlans[tableID]
}

// preferredVariantLocked 从一个档位的多形态方案里挑出客户端默认命中的那一套：
// 优先 Change==0（默认形态，任何形态下都适用），其次 change 最小的形态。
func preferredVariantLocked(variants map[int32]model.AutoSkillPlan) (model.AutoSkillPlan, bool) {
	if len(variants) == 0 {
		return model.AutoSkillPlan{}, false
	}
	if plan, ok := variants[0]; ok {
		return plan, true
	}
	changes := make([]int32, 0, len(variants))
	for ch := range variants {
		changes = append(changes, ch)
	}
	sort.Slice(changes, func(i, j int) bool { return changes[i] < changes[j] })
	return variants[changes[0]], true
}

// effectivePlanLocked 从同一战姬的多套方案里挑出客户端当前生效的那一套（唯一实现）。
// 代打选招（GetAutoSkillPlanSlots）与 6001 回填（GetAutoSkillPlansForSend）共用它，保证两端同源。
//
// 【权威来源是编队槽位，不是 AutoSkill.use】（2026-11-03 实测修正）
//
// 客户端 UIAutoSettingCtrl.copyData :1384 在保存时对**每一条**方案硬编码
// `_a.use = 0`，因此 1007 落到服务端的 use 永远是 0；玩家真正「启用哪一档」
// 只体现在编队槽位 auto_skill_index（UIAutoSettingCtrl.initData :1291-1295 用
// `index == skillIndex` 判 use=1，SaveSkill :1359 把 `msg.autoSkillIndex = mplanid`
// 一并发给服务端，由 SetFormationSlotAutoSkillIndex 落库）。
//
// 旧实现在此处要求 `plan.Use == 1` 才放行，导致真实存档（use 全 0）一律落到
// `return false` → 6001 的 AutoConfig.AutoSkill 为空 → 客户端
// CombatMainController :2315-2320 回落到 {必杀, 技能, 普攻} 兜底队列，
// 玩家设置的「只普攻」完全不生效（症状：设置了只普攻，自动战斗仍先放必杀）。
//
// 现行判定：
//  1. preferPlanID>0（编队槽位选了档）且该档存在 → **直接采用该档**，不看 Use；
//     同档多形态优先 change==0（默认形态任何形态下都适用），否则取 change 最小者。
//  2. 无有效 prefer（未配置编队/槽位未选）→ 依次退让：
//     Use==1 且 change==0 → Use==1 任意形态 → change==0 → change 最小者。
//     最后两级保证「玩家已保存方案但 use 未回填」时仍能下发，而不是静默丢弃。
//  3. 真正无方案才返回 false（调用方沿用既有 autoOrder 选招）。
//
// 服务端不掌握变身形态，故 change!=0 的方案不判为无效：客户端仍按
// change==currentForm 命中（CombatMainController.lua:2246-2305）。
func effectivePlanLocked(byTable AutoSkillPlansOfTable, preferPlanID int32) (model.AutoSkillPlan, bool) {
	if len(byTable) == 0 {
		return model.AutoSkillPlan{}, false
	}
	sortedChanges := func(variants map[int32]model.AutoSkillPlan) []int32 {
		changes := make([]int32, 0, len(variants))
		for ch := range variants {
			changes = append(changes, ch)
		}
		sort.Slice(changes, func(i, j int) bool { return changes[i] < changes[j] })
		return changes
	}
	// 第一优先：编队槽位所选档位（玩家显式选择，权威）。
	if validAutoSkillPlanID(preferPlanID) {
		if variants, ok := byTable[preferPlanID]; ok {
			if defaultPlan, ok := variants[0]; ok && ValidAutoSkillPlanForm(preferPlanID, 0) {
				return defaultPlan, true
			}
			changes := sortedChanges(variants)
			for _, ch := range changes {
				if !ValidAutoSkillPlanForm(preferPlanID, ch) {
					continue
				}
				return variants[ch], true
			}
		}
	}
	// 退让一：Use==1（旧口径；1008/其他入口可能显式写过 use）且默认形态。
	ids := make([]int32, 0, len(byTable))
	for id := range byTable {
		// 跳过历史空壳 index=0 与越界档位：它们不是客户端可寻址的方案，
		// 若参与退让链会被选成 use=1，导致真正的正档全部 use=0。
		if !validAutoSkillPlanID(id) {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		if !ValidAutoSkillPlanForm(id, 0) {
			continue
		}
		if defaultPlan, ok := byTable[id][0]; ok && defaultPlan.Use == 1 {
			return defaultPlan, true
		}
	}
	// 退让二：Use==1 任意形态（形态由客户端按 currentForm 命中）。
	var useFallback *model.AutoSkillPlan
	for _, id := range ids {
		variants := byTable[id]
		for _, ch := range sortedChanges(variants) {
			if !ValidAutoSkillPlanForm(id, ch) {
				continue
			}
			if plan := variants[ch]; plan.Use == 1 {
				cp := plan
				useFallback = &cp
				break
			}
		}
		if useFallback != nil {
			break
		}
	}
	if useFallback != nil {
		return *useFallback, true
	}
	// 退让三/四：use 未被回填（客户端 copyData 恒写 0）时仍下发已保存方案。
	for _, id := range ids {
		if !ValidAutoSkillPlanForm(id, 0) {
			continue
		}
		if defaultPlan, ok := byTable[id][0]; ok {
			return defaultPlan, true
		}
	}
	for _, id := range ids {
		variants := byTable[id]
		for _, ch := range sortedChanges(variants) {
			if !ValidAutoSkillPlanForm(id, ch) {
				continue
			}
			return variants[ch], true
		}
	}
	return model.AutoSkillPlan{}, false
}

// formPlanID 把编队槽位里的客户端原始方案号（1..8）映射成指定形态的存储档位。
//
// 真源 UIAutoSettingCtrl.lua:437-439：`if mplanid > 4 then x = mplanid - 4 end` ——
// 每套形态 4 个按钮，基础形态按钮 1..4 对应存档 planID 1..4，变身形态按钮 1..4
// 对应存档 planID 5..8。客户端把原始 mplanid 原样写进编队 autoSkillIndex，
// 因此服务端取方案必须先还原按钮 x，再按当前形态选 x 或 x+4：
//
//	x = ((preferPlanID-1) % 4) + 1
//	form=0 -> x；form!=0 -> x+4
//
// preferPlanID<=0/越界返回 0（调用方走旧退让链）。
func formPlanID(preferPlanID, form int32) int32 {
	if !validAutoSkillPlanID(preferPlanID) {
		return 0
	}
	x := ((preferPlanID - 1) % 4) + 1
	if form == 1 {
		return x + 4
	}
	return x
}

// autoSkillPlanButtonIndex 返回方案号对应的 4 格按钮下标（1..4）；非法方案号返回 0。
// 6001 的 use 标记按按钮槽位对齐两套形态，客户端无论当前 change 命中哪一套都能找到
// 「当前选中档」。
func autoSkillPlanButtonIndex(planID int32) int32 {
	if !validAutoSkillPlanID(planID) {
		return 0
	}
	return ((planID - 1) % 4) + 1
}

// effectivePlanForFormLocked 按「编队选择号 + 当前形态」挑出生效方案（唯一实现）。
//
// 先按按钮匹配现代形态档，再兼容旧同号形态档和基础档。
// 指定按钮缺失时，将全局回退方案再次映射到当前形态。
func effectivePlanForFormLocked(byTable AutoSkillPlansOfTable, preferPlanID, form int32) (model.AutoSkillPlan, bool) {
	if len(byTable) == 0 {
		return model.AutoSkillPlan{}, false
	}
	pick := func(planID, change int32) (model.AutoSkillPlan, bool) {
		if !validAutoSkillPlanID(planID) || !ValidAutoSkillPlanForm(planID, change) {
			return model.AutoSkillPlan{}, false
		}
		variants := byTable[planID]
		if len(variants) == 0 {
			return model.AutoSkillPlan{}, false
		}
		plan, ok := variants[change]
		return plan, ok
	}
	byButton := func(id int32) (model.AutoSkillPlan, bool) {
		button := autoSkillPlanButtonIndex(id)
		if form == 1 {
			if plan, ok := pick(formPlanID(button, 1), 1); ok {
				return plan, true
			}
			if plan, ok := pick(button, 1); ok {
				return plan, true
			}
		}
		return pick(button, 0)
	}
	if plan, ok := byButton(preferPlanID); ok {
		return plan, true
	}
	// A missing formation preference still selects a button, not a fixed form.
	fallback, ok := effectivePlanLocked(byTable, 0)
	if !ok {
		return model.AutoSkillPlan{}, false
	}
	if plan, ok := byButton(fallback.PlanID); ok {
		return plan, true
	}
	// Never apply a transformation-only plan to an untransformed fighter.
	if form == 0 && fallback.Change == 1 {
		for id := int32(1); id <= 4; id++ {
			if plan, ok := pick(id, 0); ok {
				return plan, true
			}
		}
		return model.AutoSkillPlan{}, false
	}
	return fallback, true
}

// GetAutoSkillPlanSlots 取该战姬当前启用方案的技能槽位（拷贝；无方案返回 nil）。
// 未携带编队选择号的老调用口径：等价 preferPlanID == 0，既有行为不变。
func GetAutoSkillPlanSlots(uid, tableID int32) []model.SkillPlanSlot {
	return GetAutoSkillPlanSlotsSelected(uid, tableID, 0)
}

// GetAutoSkillPlanSlotsSelected 是保留旧签名的兼容包装：等价 form=0（基础形态）。
func (s *Store) GetAutoSkillPlanSlotsSelected(uid, tableID, preferPlanID int32) []model.SkillPlanSlot {
	return s.GetAutoSkillPlanSlotsSelectedForForm(uid, tableID, preferPlanID, 0)
}

// GetAutoSkillPlanSlotsSelected 全局 store 快捷方式（见方法注释）。
func GetAutoSkillPlanSlotsSelected(uid, tableID, preferPlanID int32) []model.SkillPlanSlot {
	return GetStore().GetAutoSkillPlanSlotsSelected(uid, tableID, preferPlanID)
}

// GetAutoSkillPlanSlotsSelectedForForm 按「编队选择号 + 当前形态」取生效方案槽位（拷贝）。
// form 来自 combat.CombatFormChange(actor)：0=基础形态，1=变身形态。战斗代打必须用它，
// 否则修罗/菲蒂/辛迪变身后仍按基础方案选招（S3 autoOrder=1 会继续被优先选中）。
func (s *Store) GetAutoSkillPlanSlotsSelectedForForm(uid, tableID, preferPlanID, form int32) []model.SkillPlanSlot {
	s.mu.RLock()
	defer s.mu.RUnlock()
	plan, ok := effectivePlanForFormLocked(s.autoSkillPlansOfTableLocked(uid, tableID), preferPlanID, form)
	if !ok {
		return nil
	}
	return append([]model.SkillPlanSlot(nil), plan.Slots...)
}

// GetAutoSkillPlanSlotsSelectedForForm 全局 store 快捷方式（见方法注释）。
func GetAutoSkillPlanSlotsSelectedForForm(uid, tableID, preferPlanID, form int32) []model.SkillPlanSlot {
	return GetStore().GetAutoSkillPlanSlotsSelectedForForm(uid, tableID, preferPlanID, form)
}

// GetAutoSkillPlansForSend 返回 6001 BattleSectionInfo.Config.AutoSkill 要下发的方案集合（t10）。
//
// 【2026-11-30 契约修正：从「每战姬一条」改为「每战姬全部已存方案」】
//
// 客户端 UIAutoCombatCtrl.lua:265-266 把 AllSkillData.autoSkill[k].index 当作
// **Lua 数组下标**写进 SkillAgdata[i].autoSkill[index]，随后 :281-294 用
// `for n = 1, #SkillAgdata[i].autoSkill` 遍历，:293/1234/:1673 与
// UIAutoSettingCtrl.lua:1298 还直接读 autoSkill[1]。旧实现只下发「当前生效」的那一条：
// 玩家选方案 2/3/4 时服务端只发 index=2/3/4，客户端 autoSkill[1] 为 nil、#autoSkill==0，
// 设置面板打开即崩/空白，战斗中切方案也因本地缺多档数据而错写。
//
// 现行规则：
//   - 每名战姬下发**全部已保存方案**（全部档位 × 全部形态），按 (PlanID, Change) 升序；
//   - 只有 effectivePlanLocked 选出的那一套 Use=1，其余 Use=0（客户端 CombatMainController
//     :2276 以 use==1 优先命中；1006 回读与战斗内面板据此显示「当前方案」）；
//   - 6001 组包侧（network.fillAutoSkillIndexGaps）再补齐 index 1..N 的空档，保证客户端
//     数组下标连续 —— storage 不依赖 handler 的默认技能表，避免包依赖倒置。
//
// **use 不是权威字段**：客户端保存时恒写 use=0，effectivePlanLocked 的退让链保证
// 「已保存但 use 未回填」的方案仍会被选中并标成 use=1。
// 输出按战姬 TableID 升序，保证同一存档的 6001 帧内容确定。
func (s *Store) GetAutoSkillPlansForSend(uid int32, prefer map[int32]int32) []model.AutoSkillPlan {
	s.mu.RLock()
	defer s.mu.RUnlock()
	cfg := s.autoBattleConfigOrNilLocked(uid)
	if cfg == nil || len(cfg.SkillPlans) == 0 {
		return nil
	}
	byTable := cfg.SkillPlans
	tables := make([]int32, 0, len(byTable))
	for id := range byTable {
		tables = append(tables, id)
	}
	sort.Slice(tables, func(i, j int) bool { return tables[i] < tables[j] })
	out := make([]model.AutoSkillPlan, 0, len(tables))
	for _, tableID := range tables {
		variants := byTable[tableID]
		if len(variants) == 0 {
			continue
		}
		effective, hasEffective := effectivePlanLocked(variants, prefer[tableID])
		// 2026-11-30 形态方案契约：use 按「4 格按钮槽位」标，而不是按原始 planID。
		// 同一按钮在基础形态（planID=x）与变身形态（planID=x+4）各有一套方案时，
		// 两套都必须 use=1，客户端才能按当前 change 命中「玩家实际选中的档」；
		// 否则变身后方案 use=0，客户端回退到别的档位（修罗 S3 错位的客户端侧放大因素）。
		effButton := autoSkillPlanButtonIndex(effective.PlanID)
		planIDs := make([]int32, 0, len(variants))
		for id := range variants {
			planIDs = append(planIDs, id)
		}
		sort.Slice(planIDs, func(i, j int) bool { return planIDs[i] < planIDs[j] })
		for _, planID := range planIDs {
			// 方案序号 0 与越界序号不是客户端合法档位（客户端 index 从 1 开始，
			// 上界 8，见 MaxAutoSkillPlanID）；历史 1007 夹带过 index=0 的空壳。
			if !validAutoSkillPlanID(planID) {
				continue
			}
			changes := make([]int32, 0, len(variants[planID]))
			for ch := range variants[planID] {
				changes = append(changes, ch)
			}
			sort.Slice(changes, func(i, j int) bool { return changes[i] < changes[j] })
			for _, ch := range changes {
				// 20261130 final：(change, index) 联合校验。旧存档可能含
				// (change=0, index=5..8) 这类错形态组合，会被写进基础形态
				// autoSkill[index] 造成数组空洞；过滤掉。变身形态与基础档
				// 同号的存量键保留（见 ValidAutoSkillPlanForm 的客户端依据）。
				if !ValidAutoSkillPlanForm(planID, ch) {
					continue
				}
				plan := variants[planID][ch]
				sent := plan
				sent.Slots = append([]model.SkillPlanSlot(nil), plan.Slots...)
				sent.Use = 0
				if hasEffective && autoSkillPlanButtonIndex(planID) == effButton {
					sent.Use = 1
				}
				out = append(out, sent)
			}
		}
	}
	return out
}

// GetAutoSkillPlansForSend 全局 store 快捷方式（见方法注释）。
func GetAutoSkillPlansForSend(uid int32, prefer map[int32]int32) []model.AutoSkillPlan {
	return GetStore().GetAutoSkillPlansForSend(uid, prefer)
}

// SelectedAutoSkillPlanIDs 取某编队各战姬槽位的已选方案序号（tableID→planID）。
// 6001 进图与代打选招据此优先命中玩家所选档位；槽位未选（<=0）的不在表内，
// 调用方回退既有最小 planID 规则，未配置编队时维持兼容默认行为。
//
// 【2026-11-30 兜底】找不到该编队时（例如总力战/WorldBoss 的多队号、无普通编队绑定的
// 特殊玩法），改用方案自身的 Use==1 作为绑定：客户端保存时恒写 use=0，但 1007 handler
// 会按 autoSkillIndex 回填 use=1，因此「玩家最后一次选的档」仍在存档里。
// 这样特殊玩法不会错读普通编队 1..3 的槽位选择。
func (s *Store) SelectedAutoSkillPlanIDs(uid, squadID int32) map[int32]int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.selectedAutoSkillPlanIDsLocked(uid, squadID)
}

// AutoTurnPlan is a detached view, consistent even when tactics change between turns.
type AutoTurnPlan struct {
	Preferred, PlanID, BossFilter int32
	BossOnly                      bool
	Slots                         []model.SkillPlanSlot
}

func (s *Store) AutoPlanForTurn(uid, squadID, tableID, form int32) AutoTurnPlan {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out AutoTurnPlan
	cfg := s.autoBattleConfigOrNilLocked(uid)
	if cfg == nil {
		return out
	}
	out.BossOnly = normalizeBossOnly(cfg.BossOnly) == 1
	out.BossFilter = normalizeBossFilter(cfg.BossFilter)
	if squadID > 0 {
		out.Preferred = s.selectedAutoSkillPlanIDsLocked(uid, squadID)[tableID]
	}
	if plan, ok := effectivePlanForFormLocked(cfg.SkillPlans[tableID], out.Preferred, form); ok {
		out.PlanID = plan.PlanID
		out.Slots = append([]model.SkillPlanSlot(nil), plan.Slots...)
	}
	return out
}

func (s *Store) selectedAutoSkillPlanIDsLocked(uid, squadID int32) map[int32]int32 {
	out := make(map[int32]int32)
	f := s.findFormationLocked(uid, squadID)
	if f == nil {
		cfg := s.autoBattleConfigOrNilLocked(uid)
		if cfg == nil {
			return out
		}
		for tableID, variants := range cfg.SkillPlans {
			if plan, ok := effectivePlanLocked(variants, 0); ok && plan.Use == 1 && validAutoSkillPlanID(plan.PlanID) {
				out[tableID] = plan.PlanID
			}
		}
		return out
	}
	agTable := make(map[int32]int32, len(s.playerArmorGirls[uid]))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil {
			agTable[ag.GUID] = ag.TableID
		}
	}
	for _, sl := range f.Slots {
		if sl == nil || !validAutoSkillPlanID(sl.AutoSkillIndex) {
			continue
		}
		if tid, ok := agTable[sl.ArmorGirlGUID]; ok && tid > 0 {
			out[tid] = sl.AutoSkillIndex
		}
	}
	return out
}

// SelectedPVPDefendAutoSkillPlanIDs 取玩家演习防守编队（PVP.DefendSet）各槽位已选自动技能方案序号（tableID→planID）。
// 供演习真人镜像防守方 AI 消费 1007(squadId=-1) 保存的防守自动技能方案。
func (s *Store) SelectedPVPDefendAutoSkillPlanIDs(uid int32) map[int32]int32 {
	if s == nil || uid <= 0 {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make(map[int32]int32)
	p := s.players[uid]
	if p == nil || p.Combat == nil || p.Combat.PVP == nil || len(p.Combat.PVP.DefendSet) == 0 {
		return out
	}
	agTable := make(map[int32]int32, len(s.playerArmorGirls[uid]))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil {
			agTable[ag.GUID] = ag.TableID
		}
	}
	for _, sl := range p.Combat.PVP.DefendSet {
		if sl == nil || !validAutoSkillPlanID(sl.AutoSkillIndex) {
			continue
		}
		if tid, ok := agTable[sl.ArmorGirlID]; ok && tid > 0 {
			out[tid] = sl.AutoSkillIndex
		}
	}
	return out
}

// GetAutoSkillPlansOfTable 返回该战姬已保存的全部方案（全部档位 × 全部形态，拷贝）。
//
// 与 GetAutoSkillPlansForSend 的区别：后者只下发每战姬「当前生效」的一套（6001 战斗面板要
// 与服务端代打同源）；而 1006 getAgAutoSkill 是玩家编辑面板的读取入口，必须把每个档位、
// 每个形态的完整方案都回读，否则玩家切到形态 1 会看到空方案（t2 验收①）。
// 输出顺序确定：planID 升序，同 planID 内 change 升序。
func (s *Store) GetAutoSkillPlansOfTable(uid, tableID int32) []model.AutoSkillPlan {
	s.mu.RLock()
	defer s.mu.RUnlock()
	byTable := s.autoSkillPlansOfTableLocked(uid, tableID)
	if len(byTable) == 0 {
		return nil
	}
	planIDs := make([]int32, 0, len(byTable))
	for id := range byTable {
		planIDs = append(planIDs, id)
	}
	sort.Slice(planIDs, func(i, j int) bool { return planIDs[i] < planIDs[j] })
	out := make([]model.AutoSkillPlan, 0, len(planIDs))
	for _, planID := range planIDs {
		variants := byTable[planID]
		changes := make([]int32, 0, len(variants))
		for ch := range variants {
			changes = append(changes, ch)
		}
		sort.Slice(changes, func(i, j int) bool { return changes[i] < changes[j] })
		for _, ch := range changes {
			plan := variants[ch]
			plan.Slots = append([]model.SkillPlanSlot(nil), plan.Slots...)
			out = append(out, plan)
		}
	}
	return out
}

// GetAutoSkillPlansOfTable 全局 store 快捷方式（见方法注释）。
func GetAutoSkillPlansOfTable(uid, tableID int32) []model.AutoSkillPlan {
	return GetStore().GetAutoSkillPlansOfTable(uid, tableID)
}

// GetAutoSkillPlan 取指定方案序号的完整配置（单测与 6001 回填用；不存在返回 false）。
// 同档多形态时返回客户端默认命中的那套（change==0 优先）；要精确定位形态用
// GetAutoSkillPlanForChange。
func (s *Store) GetAutoSkillPlan(uid, tableID, planID int32) (model.AutoSkillPlan, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	plan, ok := preferredVariantLocked(s.autoSkillPlansOfTableLocked(uid, tableID)[planID])
	plan.Slots = slices.Clone(plan.Slots)
	return plan, ok
}

// GetAutoSkillPlan 全局 store 快捷方式（见方法注释）。
func GetAutoSkillPlan(uid, tableID, planID int32) (model.AutoSkillPlan, bool) {
	return GetStore().GetAutoSkillPlan(uid, tableID, planID)
}

// GetAutoSkillPlanForChange 取指定 (战姬, 方案序号, 形态) 的完整方案（不存在返回 false）。
// 形态是方案身份的一部分：同档不同形态各自独立、互不覆盖（t2 验收②）。
func (s *Store) GetAutoSkillPlanForChange(uid, tableID, planID, change int32) (model.AutoSkillPlan, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	plan, ok := s.autoSkillPlansOfTableLocked(uid, tableID)[planID][change]
	plan.Slots = slices.Clone(plan.Slots)
	return plan, ok
}

// GetAutoSkillPlanForChange 全局 store 快捷方式（见方法注释）。
func GetAutoSkillPlanForChange(uid, tableID, planID, change int32) (model.AutoSkillPlan, bool) {
	return GetStore().GetAutoSkillPlanForChange(uid, tableID, planID, change)
}

// SetAutoBattleBossSettings publishes both options from a single request together.
func (s *Store) SetAutoBattleBossSettings(uid, filter, only int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cfg := s.autoBattleConfigLocked(uid)
	cfg.BossFilter = normalizeBossFilter(filter)
	cfg.BossOnly = normalizeBossOnly(only)
	s.savePlayerLocked(uid)
}
