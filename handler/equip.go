package handler

// ============================================================================
// CmdID 4006 装备强化 handler（ArmorGirlEquipIntensify）
//
// 契约依据：docs/team/plans/equip-subattr-engine.md（§1 核对单 / §4 伪代码）
//           docs/team/plans/equip-subattr-builder-workorder.md（§5 流程）
// 审计依据：docs/reviews/equip-sliceB-1.md（G4 FAIL：资源销毁级缺陷 3 项）
//
// 【铁律】本接口严格分两阶段：
//
//	阶段A：全校验 + 纯计算 —— 任一失败立即 return，【零资源变化】；
//	阶段B：统一扣减 —— 扣金币 -> 删材料 -> 扣石头 -> 写回装备，
//	        由 store.CommitIntensify 在同一把写锁内一次完成。
//
// 绝不允许在校验完成之前扣任何东西（历史缺陷：materialCost 内部就扣强化石，
// 金币不足返 7005 时石头已被扣走）。
// ============================================================================

import (
	"log"
	mathrand "math/rand"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// equipIntensifyExtraExpBonusBps 是 1013 声望触发「装备强化额外经验值」（大成功）时的经验增幅（+50% = 1.5x）。
const equipIntensifyExtraExpBonusBps int32 = 5000

// applyEquipIntensifyPrestigeExp 叠加 1017 声望经验加成（+1%..+10%）并按 1013 概率抽取额外经验。
func applyEquipIntensifyPrestigeExp(baseProvide, expBonusBps, extraProbBps int32, rollFn func(int32) int32) (int32, bool) {
	if baseProvide <= 0 {
		return baseProvide, false
	}
	provide := baseProvide
	if expBonusBps > 0 {
		provide += int32(int64(baseProvide) * int64(expBonusBps) / 10000)
	}
	triggered := false
	if extraProbBps > 0 && rollFn != nil && rollFn(10000) < extraProbBps {
		provide += int32(int64(provide) * int64(equipIntensifyExtraExpBonusBps) / 10000)
		triggered = true
	}
	return provide, triggered
}

// 4006 专用错误码别名。
//
// pb.Err_* 里只有 4009/4010/4019/4020/1006/7005 的别名，本接口还需要三个
// 语义更贴切的既有码。这里直接引用 ErrorDefine 生成物的枚举名（不是魔法数，
// 改名即编译失败）；新增 pb.Err_* 别名需要动 server/pb/constants.go，
// 该文件不在本任务白名单内，已在 handoff 说明。
const (
	// 4012「不能将穿戴的装备作为材料」—— 材料装备已穿在战姬身上。
	errEquipOnArmorGirl = int32(pb.ErrorEnum_ErrorEnum_EquipOnArmorGirl)
	// 4011「相同位置装备只能穿戴一个」—— 材料与目标装备槽位（type）不一致。
	errEquipSamePosOnlyOne = int32(pb.ErrorEnum_ErrorEnum_EquipSamePosOnlyOne)
	// 4002「当前等级已满」—— 目标装备已达强化上限（满级闸门）。
	errEquipLevelMax = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLevelMax)
	// 4004「所需资源不足」—— 请求里既没有材料装备也没有强化石。
	//
	// 审计 N4：历史实现在 equips/stones 均为空时一路算到 provide=0、costGold=0，
	// 于是"成功"返回并写回一个新的 UpdateTime —— 一次纯空转却让客户端播强化特效、
	// 也让并发版本检查失效。语义上这就是"没有提供任何强化资源"，用 4004 最贴切。
	errEquipNoMaterial = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLackOfMaterial)
	// 998「操作过于频繁」—— 审计 N5 乐观锁失败：目标装备已被并发请求改动。
	//
	// 不用 4009（该装备不存在）：装备确实还在，只是版本变了，客户端应当重拉后重试；
	// 也不新增错误码（改协议枚举要动生成物，且客户端没有对应文案）。
	errEquipStale = int32(pb.ErrorEnum_ErrorEnum_Frequentoperation)
)

// sysCfgEquipMaxIntensify SystemconfigData_Xls 主键：装备强化最大次数。
//
// 99900053.data1 = 15（note：「装备强化最大次数」）。与 99900118/99900102
// 同类，是配表主键而非硬编码数值。
const sysCfgEquipMaxIntensify int32 = 99900053

// EquipHandler 处理装备强化（CmdID 4006）。
type EquipHandler struct {
	store *storage.Store
}

// NewEquipHandler 创建 EquipHandler。
func NewEquipHandler(store *storage.Store) *EquipHandler {
	return &EquipHandler{store: store}
}

// intensifyPlan 阶段A 的计算产物：材料/金币消耗与待删除清单。
//
// 它只是"算出来的账"，不代表任何资源已被扣减。
type intensifyPlan struct {
	provide     int32           // 材料提供的总经验
	costGold    int64           // 金币总消耗
	materialIDs []int32         // 去重后的材料装备实例 id（= 待删除 = 回包 equips）
	stoneUse    map[int32]int32 // 强化石 id -> 消耗数量（同一 id 出现 N 次即 N 颗）
}

// HandleEquipIntensify (MsgID: 4006) —— 装备强化。
//
// 阶段A（全校验，任一失败【零资源变化】）：
//
//  1. 目标装备存在性（EquipIsNull）
//  2. 归属：已穿戴 / 已锁定均允许强化（强化后 IsLock 状态保持不变）
//  3. tableId 必须在 EquiplistData_Xls（4020）
//  4. 满级闸门：enhanced >= 99900053.data1（4002）
//  5. 材料合法性：存在、非自身、同 type 槽位、未穿戴、未锁定、去重
//  6. 金币充足（7005）
//  7. 强化石充足（4019）
//
// 阶段B（统一扣减，store 单锁原子提交）：扣金币 -> 删材料 -> 扣石头 -> 写回装备。
//
// 注意：本接口【不需要】额外 Notify —— 回包的 msg.equip 即完整装备，
// 客户端 DataManager.lua:1780 直接 SetItemFromPushData({msg.equip}) 落库。
func (h *EquipHandler) HandleEquipIntensify(uid int32, req *pb.EquipIntensifyReq) *pb.EquipIntensifyRsp {
	// ---------- 阶段A-1：目标装备与归属 ----------
	if req == nil {
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipIsNull), nil, nil)
	}

	// 1. 取被强化装备
	eqModel, ok := h.store.FindEquip(uid, req.Equip)
	if !ok || eqModel == nil {
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipIsNull), nil, nil)
	}
	if pending := h.store.PendingRemouldSnapshot(uid); pending != nil && pending.ID == eqModel.ID {
		return game.BuildEquipIntensifyRsp(workshopErrRemouldChoice, nil, nil)
	}

	// 2. 已穿戴与已锁定主体装备均【允许】强化：锁定只保护装备不被吞噬/出售，
	//    且强化后 IsLock 状态原样保留；材料侧的 worn/locked/跨槽位校验仍由 planIntensify 保持。

	// 3. tableId 必须在 EquiplistData_Xls 存在，否则客户端整条装备不入库（C5）。
	cfg := config.GetConfigManager()
	equipCfg, has := cfg.GetEquip(eqModel.TableID)
	if !has || equipCfg == nil {
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipTableNull), nil, nil)
	}
	star := equipCfg.Star

	// 4. 满级闸门：满级后客户端改走重铸、不再发 4006，服务端必须自己拦住，
	//    否则会「扣石头 + 回成功」而等级一点没涨（审计实证 stones 50->49）。
	maxLv, hasMax := equipMaxIntensifyLevel(star)
	if !hasMax {
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipTableNull), nil, nil)
	}
	if eqModel.Enhanced >= maxLv {
		return game.BuildEquipIntensifyRsp(errEquipLevelMax, nil, nil)
	}

	// ---------- 阶段A-2：材料合法性 + 金币/石头充足（纯计算） ----------
	plan, errCode := h.planIntensify(uid, equipCfg, req)
	if errCode != int32(pb.Err_Success) {
		return game.BuildEquipIntensifyRsp(errCode, nil, nil)
	}

	// ---------- 阶段B-0：先算出结果（仍不落库，避免"扣完才发现配表缺行"） ----------
	inst := storage.ModelToEquipInst(eqModel)
	oldEnhanced := inst.Enhanced
	expBonusBps, extraProbBps := h.store.EquipIntensifyPrestigeBonus(uid)
	effectiveProvide, extraExpTriggered := applyEquipIntensifyPrestigeExp(plan.provide, expBonusBps, extraProbBps, func(n int32) int32 {
		return int32(mathrand.Intn(int(n)))
	})
	if extraExpTriggered {
		log.Printf("[EQUIP] uid=%d equip=%d 触发 1013 声望强化额外经验: base=%d -> %d",
			uid, eqModel.ID, plan.provide, effectiveProvide)
	}
	newLevel, remainExp, ok := game.CalcExpLv(star, oldEnhanced, inst.Exp, effectiveProvide)
	if !ok {
		// 配表缺该 (star, level)：不猜，直接失败（此时仍未扣任何资源）。
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipTableNull), nil, nil)
	}
	inst.Enhanced = newLevel
	// lead 拍板：升级后 exp 存【溢出余量】（非当前级进度）。
	inst.Exp = remainExp

	// 词条：跨档时产生变化事件（A1~A4 全部收敛在 game 包）
	game.ApplySubAttrEvents(inst, game.RollSubAttrIntensify(inst, oldEnhanced, newLevel))

	// 主词条成长：等级提升后主属性必须按成长表重算（3★ 攻击 = floor(73*(4+L)/4)，
	// L7 = 200）。引擎早就存在（game/equip_main_attr_growth_apply.go:22），但历史上
	// 从未被调用 —— 现场存档 70000001 已经 +7，主属性还停在 L0 的 73，
	// 客户端「攻击 73 ▶ 73」就是这么来的。必须在 UpdateTime 之前算完。
	game.ApplyMainAttrGrowth(inst, star, newLevel)

	// updateTime 必须严格递增（C3/C9）
	inst.UpdateTime = h.store.NextEquipUpdateTime()

	// ---------- 阶段B-1：统一扣减 + 写回（store 单锁原子提交） ----------
	//
	// 审计 N5：把阶段A 读到的旧版本（Enhanced/UpdateTime）一并交给 store，
	// 由它在同一把写锁内复核；版本已变则由 DebitStale 原子拒绝，
	// 本次基于旧版本算出的结果绝不会覆盖别人的新结果。
	updated := storage.EquipInstToModel(inst)
	switch h.store.CommitIntensify(uid, storage.IntensifyDebit{
		Gold:               plan.costGold,
		StoneUse:           plan.stoneUse,
		RemoveIDs:          plan.materialIDs,
		Equip:              updated,
		ExpectedEquipID:    eqModel.ID,
		ExpectedSet:        true,
		ExpectedEnhanced:   eqModel.Enhanced,
		ExpectedUpdateTime: eqModel.UpdateTime,
	}) {
	case storage.DebitOK:
		// 继续回包
	case storage.DebitNoGold:
		return game.BuildEquipIntensifyRsp(int32(pb.Err_NoGold), nil, nil)
	case storage.DebitNoStone:
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipStoneNull), nil, nil)
	case storage.DebitStale:
		// 审计 N5：锁内发现目标装备已被并发请求改动（或已被吃掉）。
		// 本次计算结果基于旧版本，必须原子拒绝；客户端弹「操作过于频繁」
		// （NeterrormsgData_Xls[998]）并 Refresh 重拉真实状态，玩家可直接重试。
		return game.BuildEquipIntensifyRsp(errEquipStale, nil, nil)
	case storage.DebitPendingRemould:
		return game.BuildEquipIntensifyRsp(workshopErrRemouldChoice, nil, nil)
	default:
		return game.BuildEquipIntensifyRsp(int32(pb.Err_EquipIsNull), nil, nil)
	}

	return game.BuildEquipIntensifyRspWithCrit(int32(pb.Err_Success), equipToPb(updated), plan.materialIDs, extraExpTriggered)
}

// equipMaxIntensifyLevel 取装备强化等级上限。
//
// 权威来源 SystemconfigData_Xls[99900053].data1 = 15（note：装备强化最大次数）；
// 配表缺行时退回「EquiplevelData 该星级最高等级」，绝不硬编码 15。
// ok=false 表示两处都取不到：调用方必须报错，不可臆造上限。
func equipMaxIntensifyLevel(star int32) (int32, bool) {
	cfg := config.GetConfigManager()
	if sc, ok := cfg.GetSystemConfig(sysCfgEquipMaxIntensify); ok {
		if v := sc.Data1Int(); v > 0 {
			return v, true
		}
	}
	levels := cfg.GetEquipLevelStarLevels(star)
	if len(levels) == 0 {
		return 0, false
	}
	return levels[len(levels)-1], true
}

// planIntensify 阶段A：校验全部材料并算出经验/金币消耗。
//
// 【重要】本函数只读：不扣金币、不扣石头、不删装备。历史缺陷正是在这里扣了
// 强化石，导致后续金币校验失败时资源已被销毁（审计缺陷 1）。
//
// 口径严格照抄客户端：
//   - 材料装备：exp = expTable[matStar][matEnhanced].provide + mat.exp * (99900102.data1/100)
//     金币 = floor(exp * expTable[targetStar][0].cost/1000)
//   - 强化石：exp = stone.provide，金币 = floor(stone.provide * expTable[targetStar][0].stoneCost/1000)
//
// 材料合法性（对齐客户端 EquipDataManager.GetIntensifyList:528）：
// 存在 / 非自身 / 同 type 槽位 / agId==0 / isLock==false / 去重。
func (h *EquipHandler) planIntensify(uid int32, targetCfg *config.EquipConfig, req *pb.EquipIntensifyReq) (*intensifyPlan, int32) {
	cfg := config.GetConfigManager()

	// 金币系数行：客户端 :920 用【被强化装备】的 star（level 0 行即该星级的系数）
	costRow, has := cfg.GetEquipLevel(targetCfg.Star, 0)
	if !has {
		return nil, int32(pb.Err_EquipTableNull)
	}

	// 审计 N4：材料装备与强化石【同时为空】的请求必须在这里拒绝。
	//
	// 历史实现一路算到 provide=0 / costGold=0 / 空材料清单，直接返回成功，
	// 于是阶段B 仍然写回一个带着新 UpdateTime 的"没强化任何东西"的装备，
	// 客户端还会播一遍强化特效。既浪费一次落盘，也让 N5 的版本检查失去意义。
	// 用 4004「所需资源不足」，客户端弹提示并 Refresh 重拉。
	if len(req.Equips) == 0 && len(req.Stones) == 0 {
		return nil, errEquipNoMaterial
	}

	plan := &intensifyPlan{
		stoneUse:    make(map[int32]int32, len(req.Stones)),
		materialIDs: make([]int32, 0, len(req.Equips)),
	}
	seen := make(map[int32]bool, len(req.Equips))

	pendingEquip := h.store.PendingRemouldSnapshot(uid)

	// --- 材料装备 ---
	for _, id := range req.Equips {
		// 自身不可作材料（审计缺陷 4b）
		if id == req.Equip {
			return nil, int32(pb.Err_EquipIsNull)
		}
		// 去重：同一 id 出现多次只算一次经验、也只删一次（审计缺陷 4d）
		if seen[id] {
			continue
		}
		seen[id] = true

		m, has := h.store.FindEquip(uid, id)
		if !has || m == nil {
			return nil, int32(pb.Err_EquipIsNull)
		}
		if pendingEquip != nil && pendingEquip.ID == m.ID {
			return nil, workshopErrRemouldChoice
		}
		matCfg, has := cfg.GetEquip(m.TableID)
		if !has || matCfg == nil {
			return nil, int32(pb.Err_EquipTableNull)
		}
		// 槽位必须与目标一致（客户端 GetIntensifyList:528 要求 type 相同）
		if matCfg.Type != targetCfg.Type {
			return nil, errEquipSamePosOnlyOne
		}
		// 已穿戴的装备不能当材料（审计缺陷 4a）
		if m.AgID != 0 {
			return nil, errEquipOnArmorGirl
		}
		// 已锁定的装备不能当材料：吃掉即玩家不可逆损失（审计缺陷 4a）
		if m.IsLock {
			return nil, int32(pb.Err_Locked)
		}

		lvl, has := cfg.GetEquipLevel(matCfg.Star, m.Enhanced)
		if !has {
			return nil, int32(pb.Err_EquipTableNull)
		}
		// 客户端 RefreshCostEquip:918 —— 材料装备的 exp 按【材料自身】的 star 分表取值
		e := lvl.Provide + int32(float64(m.Exp)*game.EquipExpDiscountRatio())
		plan.provide += e
		plan.costGold += int64(e) * int64(costRow.Cost) / 1000
		plan.materialIDs = append(plan.materialIDs, id)
	}

	// --- 强化石（客户端 stones 传的是物品 id，不是实例 id；重复 = 用多颗） ---
	for _, id := range req.Stones {
		stone, has := cfg.GetIntensifyStone(id)
		if !has || stone == nil {
			return nil, int32(pb.Err_EquipStoneNull)
		}
		plan.stoneUse[id]++
		plan.provide += stone.Provide
		plan.costGold += int64(stone.Provide) * int64(costRow.StoneCost) / 1000
	}

	// --- 金币充足（阶段A 拦下，绝不在扣完石头之后才发现钱不够） ---
	p, ok := h.store.GetPlayer(uid)
	if !ok || p == nil {
		return nil, int32(pb.Err_EquipIsNull)
	}
	if p.Gold < plan.costGold {
		return nil, int32(pb.Err_NoGold)
	}

	// --- 强化石充足（按 id 汇总后比对持有量） ---
	// 必须用合并口径 StoneBalance（items 优先、旧账本兜底）：强化石在 t19/t30
	// 之后就是普通道具，权威在 items 背包；旧的 GetStoneCount 只读迁移前的
	// playerStones，生产路径已无写入者，只认它会让真机必现 4019。
	for id, n := range plan.stoneUse {
		if h.store.StoneBalance(uid, id) < n {
			return nil, int32(pb.Err_EquipStoneNull)
		}
	}

	return plan, int32(pb.Err_Success)
}

// equipToPb 把存档对象转成协议 Equip（t2 起委托 storage.EquipToPb，单源口径）。
// 字段齐全性见 storage.EquipToPb 注释。
func equipToPb(e *model.PlayerEquip) *pb.Equip {
	return storage.EquipToPb(e)
}
