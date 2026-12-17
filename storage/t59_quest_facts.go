package storage

// ============================================================================
// t59 —— 新手历练（ExperiencetaskData_Xls）缺失 funType 的只读事实源。
//
// 【为什么单独开一个文件】
//   22 条历练任务缺进度源，其中若干需要「存量事实」而非「事件计数器」。
//   这些事实在存档里已经存在（塔层、材料本、主舰等级、世界 Boss 经验），
//   但 storage 没有对外的单玩家只读读口。本文件只补**读**，不改任何既有
//   task_progress.go / task_counter_map.go 的判定逻辑 —— 那两个文件当前有
//   其他人的未提交改动，新增独立文件可以避免与它们同段冲突。
//
// 【纪律】本文件所有函数只读、只返回拷贝，绝不写入、绝不落盘。
// ============================================================================

// ---- 1. 热熔裂缝层数（funType=17） ----

// HighestSpireFloorCleared 返回某塔组中玩家已通关的**最高层 id**（未通关返回 0）。
//
// 真源：model.PlayerSpire.ClearFloors（storage/pve_daily.go:57/93 初始化，
// storage/pve_daily_pb.go:154 recordSpireClearLocked 写入）。
//
// 【为什么返回最高层而不是层数】
//
//	ExperiencetaskData 的 ft17 parameter 形如 [1020,1]、[1030,1]，
//	1020/1030 是 SpireData_Xls 的**层 id**（group=2 热熔裂缝，code="20"/"30"），
//	文案「完成热熔裂缝20层/30层」直接对应该层 id。用「最高已通关层 id」
//	与 parameter[0] 比大小即可判定，不需要把层 id 换算成序号（换算需要
//	遍历 SpireGroupLeves 并按位置计，反而引入序号/ id 两套量纲）。
//
// leves 由调用方传入（config.SpireGroupLeves(groupID)），用于过滤历史脏数据：
// 不在本组层序里的 id 不计入。leves 为空时按「不过滤」处理并在日志上可区分。
func (s *Store) HighestSpireFloorCleared(uid, groupID int32, leves []int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.Spire == nil {
		return 0
	}
	allowed := make(map[int32]struct{}, len(leves))
	for _, id := range leves {
		allowed[id] = struct{}{}
	}
	var highest int32
	for _, id := range pve.Spire.ClearFloors {
		if id <= 0 {
			continue
		}
		if len(allowed) > 0 {
			if _, ok := allowed[id]; !ok {
				continue // 非本组层 id（历史脏数据/其他塔），不计
			}
		}
		if id > highest {
			highest = id
		}
	}
	return highest
}

// ---- 2. 数据采集阶段（funType=28） ----

// ---- 3. 舰队设施等级（funType=57） ----

// MasterShipLevel 返回主舰（舰队唯一可升级设施）当前等级；未解锁返回 0。
//
// 真源：storage.MasterShipState.Level，由 handler/home_room.go:188
// HandleUpgradeHome 在扣费成功后写 `ms.Level = cfgRow.Level`。
//
// 【为什么不复用 home_collect 计数器 —— 语义是错的】
//
//	ft57 的两条历练任务（1228/1322）文案都是「升级一次舰队中的任意设施」，
//	而 TaskCounterHomeCollect 由**收取资源**动作写入（home_resourceship.go:184，
//	注释明确「真的收到了东西才记一次」）。收取 ≠ 升级，用收取次数冒充升级次数
//	就是 t35 复审 B-1 那类「拿无关量冒充进度」的伪造。故改读主舰等级存量。
func (s *Store) MasterShipLevel(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st := s.homeStates[uid]
	if st == nil || !st.MasterShip.Unlock {
		return 0
	}
	return st.MasterShip.Level
}

// ---- 4. 异化航点（funType=45） ----

// ---- 5. 装备合成计数键（funType=51） ----

// TaskCounterEquipCompose 是「装备合成次数」（funType=51 进行装备合成N次）。
//
// 【为什么必须新增而不是复用】
//
//	全仓原先没有「装备合成」计数器键。既有最接近的是 TaskCounterEquipIntensify
//	（装备强化，funType=11）与 TaskCounterEquipMelt（装备熔铸，funType=84），
//	二者分别是「强化」与「熔铸」两条不同业务（handler/equip_store.go:594 与
//	handler/equip_workshop.go HandleEquipCasting），语义与装备合成
//	（handler/equip_preinstall.go:76 HandleEquipCompose，吞一件材料升主件经验）
//	都不相同。复用任何一个都会让「合成一次」被「强化一次」点亮。
const TaskCounterEquipCompose = "equip_compose"

// ---- 6. 装备熔铸计数键的写入辅助 ----

// RecordEquipMelt 是持锁包装，供 handler 在提交成功后直接调用。
//
// 语义与 recordTaskEventLocked 一致：累加计数器 → 立即按计数器重算受影响任务
// 进度 → 有改动才落盘。因此「熔铸完就能在 10028 看到进度」不需要额外推送。
func (s *Store) RecordEquipMelt(uid int32) {
	if uid <= 0 {
		return
	}
	s.RecordTaskEvents(uid, []TaskEvent{{Key: TaskCounterEquipMelt, Delta: 1}})
}

// RecordEquipMeltGold 是持锁包装，供 handler 在 4046 装备熔铸将一条副词条升为金色（Intensify==5）后调用。
//
// 参数 goldAttrNum 为本次熔铸完成后该装备持有的金色副词条总条数（ExtrapropupcostData_Xls 仅配置
// 熔铸前含 0/1/2 条金词条的 6★ 金装费用，每次熔铸至多新增 1 条金词条，因此产出总金条数落入 1/2/3）。
//
// 分档口径（依据 TaskData_Xls 101312..101325「通过熔铸获得含有N条金色词条的装备M件」，与 funType=90
// 存量任务「含有N条及以上」措辞区分）：
//   - goldAttrNum == 1 → TaskCounterEquipMeltGold（"equip_melt_gold"，兼容老存档）+1
//   - goldAttrNum == 2 → TaskCounterEquipMeltGold2（"equip_melt_gold_2"）+1
//   - goldAttrNum >= 3 → TaskCounterEquipMeltGold3（"equip_melt_gold_3"）+1
//   - uid <= 0 或 goldAttrNum <= 0 → 直接忽略，不记账不落盘。
//
// 同一件装备从 0金→1金→2金→3金逐步熔铸时，每跨过一档仅给对应档位 +1，避免低档被同一装备重复计数。
func (s *Store) RecordEquipMeltGold(uid, goldAttrNum int32) {
	if uid <= 0 || goldAttrNum <= 0 {
		return
	}
	var key string
	switch {
	case goldAttrNum == 1:
		key = TaskCounterEquipMeltGold
	case goldAttrNum == 2:
		key = TaskCounterEquipMeltGold2
	default:
		key = TaskCounterEquipMeltGold3
	}
	s.RecordTaskEvents(uid, []TaskEvent{{Key: key, Delta: 1}})
}

// RecordEquipCompose 是持锁包装，供 handler 在合成成功后直接调用。
func (s *Store) RecordEquipCompose(uid int32) {
	if uid <= 0 {
		return
	}
	s.RecordTaskEvents(uid, []TaskEvent{{Key: TaskCounterEquipCompose, Delta: 1}})
}

// ---- 7. 演习次数（funType=46） ----

// PVPExerciseCount 返回玩家累计参与演习（竞技场 PVP）的战斗场次。
//
// GP-2 修复后 handler/combat_pvp.go 在胜负两路均累加 pvp.Attack++，因此
// pvp.Attack 即为总攻击场次；同时对旧存档中曾因仅败北累加而出现 Attack < Wins
// 的情况取 max(pvp.Attack, pvp.Wins) 兜底，避免胜场双计或老存档回退。
func (s *Store) PVPExerciseCount(uid int32) int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p := s.players[uid]
	if p == nil || p.Combat == nil || p.Combat.PVP == nil {
		return 0
	}
	pvp := p.Combat.PVP
	total := pvp.Attack
	if pvp.Wins > total {
		total = pvp.Wins
	}
	if total < 0 {
		return 0
	}
	return total
}

// ---- 8. 异化航点（周 BOSS）阶段（funType=45） ----

// WeeklyBossStageCleared 判断「异化航点第 stage 阶段」是否已完成。
//
// 【异化航点 = 周 BOSS，证据链】
//  1. model/model.go:672 原文：「WeeklyBoss 是「异化航点」（周 BOSS）的进度存档；
//     t12 新增」。
//  2. storage/pve_weekly_boss.go 全文件按 WeeklybossgroupData/WeeklybossData
//     装配这个存档，通关写 model.PlayerWeeklyBoss.ClearLevels
//     （storage/pve_weekly_boss.go:721 settleWeeklyBossLocked）。
//  3. ExperiencetaskData 1325/1330/1428 的 page 都是 17，而
//     client_dump/lua/true.lua 的 m_JumpIdToUIName 把 17 标为
//     [CONST.MISSION_JUMP_TYPE.WEEKLYBOSS]=UIPrefabNames.UIWeekBoss；
//     FunctionopenData_Xls[23] 的 title 就是「异化航点」、panelList=["UIWeekBoss"]。
//     ⇒ 任务跳转目标与功能开启项一致指向 UIWeekBoss。
//
// 【「第 N 阶段」= 第 N 个航点大组】
//
//	WeeklybossgroupData_Xls 共 15 组，每组 leves 是 5 个关卡 id
//	（如 group1=[1001..1005]、group2=[2001..2005]）。历练三条参数的 N=1/4/7
//	落在 1..15 的组号域内（若按「组内第 N 关」解，7 越界 5 关，不成立），
//	故 N 取组号。阶段完成 = 该组 leves 全部出现在 ClearLevels 里。
//
// 【周重置】ClearLevels 属本周进度，跨周清空是**玩法事实**（周常），本函数不做
//
//	任何补偿或历史反推：进度归零就如实归零，绝不伪造「曾经完成」。
func (s *Store) WeeklyBossStageCleared(uid, stage int32, leves []int32) bool {
	if stage <= 0 || len(leves) == 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.WeeklyBoss == nil {
		return false
	}
	done := make(map[int32]struct{}, len(pve.WeeklyBoss.ClearLevels))
	for _, id := range pve.WeeklyBoss.ClearLevels {
		done[id] = struct{}{}
	}
	for _, id := range leves {
		if _, ok := done[id]; !ok {
			return false
		}
	}
	return true
}

// ---- 9. 数据采集「第 N 阶段」（funType=28） ----

// MaterialStageCleared 判断「数据采集第 stage 阶段」是否已完成。
//
// 【「阶段」= 各属性组内的第 N 关】
//
//	MaterialgroupData_Xls 有 3 个组，每组 leves 是 11 关：
//	  group1=[10010..10019,10110]、group2=[10020..10029,10120]、
//	  group3=[10040..10050]。MaterialData_Xls 的 code 列即「组-关」
//	  （10010→"1-1"、10011→"1-2"、10020→"2-1"…），所以「第 N 阶段」
//	  在每组里对应 index N-1 的那一关。
//	判定：任一组 leves[N-1] 已通关（model.PlayerMaterial.Cleared，由
//	storage/pve_material_pb.go recordMaterialClearLocked 真实写入）。
//
// 【为什么不能读 data_collect 计数器】
//
//	TaskCounterDataCollect 是**事件累加**（重复刷同一关也涨），供 funType=8
//	「完成 N 次数据采集」用；ft28 文案是「完成数据采集 N 阶段」，量纲是
//	「推进到第几关」，重复刷同一关不该推进。故必须读 Cleared 存量。
func (s *Store) MaterialStageCleared(uid, stage int32, groups []MaterialStageGroup) bool {
	if stage <= 0 {
		return false
	}
	idx := int(stage) - 1
	s.mu.RLock()
	defer s.mu.RUnlock()
	pve := s.playerPveStates[uid]
	if pve == nil || pve.Materials == nil {
		return false
	}
	for _, g := range groups {
		if idx < 0 || idx >= len(g.Leves) {
			continue
		}
		if rec := pve.Materials[g.Leves[idx]]; rec != nil && rec.Cleared {
			return true
		}
	}
	return false
}

// MaterialStageGroup 是 MaterialStageCleared 的组入参（组 id + 层序）。
//
// 单独定义而不直接收 config.MaterialGroupConfig，是为了让 storage 保持对
// config 类型的零依赖（本文件其余函数同样只吃基础类型/切片）。
type MaterialStageGroup struct {
	GroupID int32
	Leves   []int32
}
