package handler

import (
	"math/rand"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

const (
	workshopErrRemouldStar     int32 = 4035
	workshopErrRemouldChoice   int32 = 4036
	workshopErrRemouldAllMax   int32 = 4037
	workshopErrRemouldEnergy   int32 = 4038
	workshopErrRemouldNotOpen  int32 = 4039
	workshopMaxRemouldEnergy   int32 = 100
	workshopBagMaximumSystemID int32 = 99900056
	workshopBagCostSystemID    int32 = 99900055
	workshopBagStepSystemID    int32 = 99900058
	workshopBagMaximumDefault  int32 = 1400
	workshopMaxInt32           int64 = 1<<31 - 1
)

func workshopError(failure storage.WorkshopFailure) int32 {
	switch failure {
	case storage.WorkshopOK:
		return int32(pb.Err_Success)
	case storage.WorkshopEquipMissing:
		return int32(pb.Err_EquipIsNull)
	case storage.WorkshopPendingChoice:
		return workshopErrRemouldChoice
	case storage.WorkshopResourcesMissing:
		return int32(pb.ErrorEnum_ErrorEnum_InsufficientToConsume)
	case storage.WorkshopEnergyMissing:
		return workshopErrRemouldEnergy
	default:
		return int32(pb.Err_ParamError)
	}
}

func workshopCostList(growth *config.AGGrowth, costID, multiplier int32) ([]storage.WorkshopCost, bool) {
	if growth == nil || costID <= 0 || multiplier <= 0 {
		return nil, false
	}
	row, ok := growth.ItemCost(costID)
	if !ok || row == nil {
		return nil, false
	}
	entries := append([]config.ItemCostEntry(nil), row.ItemCost...)
	entries = append(entries, row.MoneyCost...)
	if len(entries) == 0 {
		return nil, false
	}
	costs := make([]storage.WorkshopCost, 0, len(entries))
	for _, entry := range entries {
		count := int64(entry.CostNum) * int64(multiplier)
		if entry.ItemID <= 0 || entry.CostNum <= 0 || count <= 0 || count > workshopMaxInt32 {
			return nil, false
		}
		costs = append(costs, storage.WorkshopCost{ItemID: entry.ItemID, Count: int32(count)})
	}
	return costs, true
}

func workshopEnergyGain(cfg *config.ConfigManager, costs []storage.WorkshopCost) (int32, bool) {
	if cfg == nil {
		return 0, false
	}
	var total int64
	found := false
	for _, cost := range costs {
		energy, ok := cfg.EquipRemouldEnergy(cost.ItemID)
		if !ok {
			continue
		}
		found = true
		total += int64(energy) * int64(cost.Count)
		if total > workshopMaxInt32 {
			return 0, false
		}
	}
	return int32(total), found && total > 0
}

func cloneWorkshopEquip(equip *model.PlayerEquip) *model.PlayerEquip {
	if equip == nil {
		return nil
	}
	return storage.EquipInstToModel(storage.ModelToEquipInst(equip))
}

func workshopPropValues(equip *model.PlayerEquip) []*pb.PropVal {
	if equip == nil {
		return nil
	}
	wire := equipToPb(equip)
	if wire == nil {
		return nil
	}
	return wire.ExtraAttrs
}

func (h *EquipExtHandler) HandleEquipRemould(uid int32, req *pb.EquipRemouldReq) (*pb.EquipRemouldRsp, *HandlerSync) {
	equipID := int32(0)
	if req != nil {
		equipID = req.EquipId
	}
	energy := h.store.EquipRemouldEnergy(uid)
	failureCode := int32(pb.Err_ParamError)
	if req == nil || equipID <= 0 {
		return &pb.EquipRemouldRsp{ErrorCode: failureCode, EquipId: equipID, Energy: energy}, nil
	}
	cfg := config.GetConfigManager()
	if !cfg.IsEquipRemouldEnabled() {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldNotOpen, EquipId: equipID, Energy: energy}, nil
	}
	current, pending, energy, found := h.store.EquipRemouldState(uid, equipID)
	if !found || current == nil {
		return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipIsNull), EquipId: equipID, Energy: energy}, nil
	}
	if pending != nil || h.store.PendingRemouldSnapshot(uid) != nil {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: energy}, nil
	}

	equipCfg, ok := cfg.GetEquip(current.TableID)
	if !ok || equipCfg == nil {
		return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
	}
	if equipCfg.Star < cfg.EquipRemouldMinStar() {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldStar, EquipId: equipID, Energy: energy}, nil
	}
	if energy >= workshopMaxRemouldEnergy {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldNotOpen, EquipId: equipID, Energy: energy}, nil
	}
	if len(current.ExtraAttrs) == 0 || len(current.ExtraAttrs) > 4 {
		return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
	}

	growth, err := config.GetAGGrowth()
	if err != nil {
		return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
	}
	remouldCost, ok := cfg.EquipRemouldCost(equipCfg.Star, current.Quality)
	if !ok || remouldCost == nil {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldStar, EquipId: equipID, Energy: energy}, nil
	}
	costs, ok := workshopCostList(growth, remouldCost.CostID, 1)
	if !ok {
		return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
	}

	lockIDs := make(map[int32]struct{}, len(req.PropId))
	for _, propID := range req.PropId {
		if propID <= 0 {
			return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: energy}, nil
		}
		if _, duplicate := lockIDs[propID]; duplicate {
			return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: energy}, nil
		}
		lockIDs[propID] = struct{}{}
	}
	if len(lockIDs) >= len(current.ExtraAttrs) || len(lockIDs) > 3 {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: energy}, nil
	}
	if len(lockIDs) > 0 {
		lockCost, ok := cfg.EquipRemouldLockCost(equipCfg.Star, int32(len(lockIDs)))
		if !ok || lockCost == nil {
			return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldStar, EquipId: equipID, Energy: energy}, nil
		}
		lockCosts, ok := workshopCostList(growth, lockCost.CostID, 1)
		if !ok {
			return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
		}
		costs = append(costs, lockCosts...)
	}
	energyGain, ok := workshopEnergyGain(cfg, costs)
	if !ok {
		return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
	}

	candidate := cloneWorkshopEquip(current)
	allMax := true
	matchedLocks := make(map[int32]bool, len(lockIDs))
	for i := range candidate.ExtraAttrs {
		attr := &candidate.ExtraAttrs[i]
		if attr.Intensify < 2 || attr.Intensify > 5 || attr.PropID <= 0 {
			return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
		}
		propEnum, exists := cfg.SubAttrPropEnum(attr.PropID)
		minRange, maxRange, rangeOK := cfg.GetSubAttrRange(attr.PropID, attr.Intensify)
		if !exists || propEnum != attr.PropEnum || !rangeOK || minRange > maxRange || maxRange <= 0 || attr.Value < minRange || attr.Value > maxRange {
			return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
		}
		if attr.Value < maxRange {
			allMax = false
		}
		_, locked := lockIDs[attr.PropID]
		// 严禁改写 attr.Lock：PropVal.lock 是强化解锁锁（+3/+6/+9/+12），并非重塑锁定；
		// 锁定洗练仅跳过该词条重掷，保持原 attr.Lock 不变。
		if locked {
			matchedLocks[attr.PropID] = true
			continue
		}
		value, rolled := game.RollSubAttrValue(attr.PropID, attr.Intensify)
		if !rolled {
			return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: energy}, nil
		}
		if value < minRange {
			value = minRange
		}
		if value > maxRange {
			value = maxRange
		}
		if value <= 0 {
			if minRange > 0 {
				value = minRange
			} else {
				value = 1
			}
		}
		attr.Value = value
	}
	if len(matchedLocks) != len(lockIDs) {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: energy}, nil
	}
	if allMax {
		return &pb.EquipRemouldRsp{ErrorCode: workshopErrRemouldAllMax, EquipId: equipID, Energy: energy}, nil
	}
	before := takeSyncSnapshot(h.store, uid)
	failure, written, newEnergy := h.store.CommitEquipRemould(uid, equipID, current.UpdateTime, candidate, costs, energyGain)
	if failure != storage.WorkshopOK {
		return &pb.EquipRemouldRsp{ErrorCode: workshopError(failure), EquipId: equipID, Energy: newEnergy}, nil
	}
	return &pb.EquipRemouldRsp{ErrorCode: int32(pb.Err_Success), EquipId: equipID, ExtraAttrs: workshopPropValues(written), Energy: newEnergy}, before.diff(h.store, uid)
}

func (h *EquipExtHandler) HandleEquipRemouldChoice(uid int32, req *pb.EquipRemouldChoiceReq) (*pb.EquipRemouldChoiceRsp, *HandlerSync) {
	if req == nil || req.EquipId <= 0 || (req.KeepOrApply != 0 && req.KeepOrApply != 1) {
		return &pb.EquipRemouldChoiceRsp{ErrorCode: workshopErrRemouldChoice}, nil
	}
	apply := req.KeepOrApply == 1
	before := takeSyncSnapshot(h.store, uid)
	failure, written := h.store.CommitEquipRemouldChoice(uid, req.EquipId, apply)
	if failure != storage.WorkshopOK {
		rsp := &pb.EquipRemouldChoiceRsp{ErrorCode: workshopError(failure), KeepOrApply: req.KeepOrApply}
		if current, found := h.store.EquipWorkshopSnapshot(uid, req.EquipId); found {
			rsp.Equip = equipToPb(current)
		}
		return rsp, nil
	}
	sync := before.diff(h.store, uid)
	if apply && written != nil && written.AgID != 0 {
		if agInfo, ok := h.store.ArmorGirlInfoByGUID(uid, written.AgID); ok && agInfo != nil {
			sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
		}
	}
	return &pb.EquipRemouldChoiceRsp{ErrorCode: int32(pb.Err_Success), Equip: equipToPb(written), KeepOrApply: req.KeepOrApply}, sync
}

func (h *EquipExtHandler) HandleEquipRemouldFullEnergy(uid int32, req *pb.EquipRemouldFullEnergyReq) (*pb.EquipRemouldFullEnergyRsp, *HandlerSync) {
	equipID, propID := int32(0), int32(0)
	if req != nil {
		equipID, propID = req.EquipId, req.PropId
	}
	currentEnergy := h.store.EquipRemouldEnergy(uid)
	if req == nil || equipID <= 0 || propID <= 0 {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: int32(pb.Err_ParamError), EquipId: equipID, Energy: currentEnergy}, nil
	}
	cfg := config.GetConfigManager()
	if !cfg.IsEquipRemouldEnabled() {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldNotOpen, EquipId: equipID, Energy: currentEnergy}, nil
	}
	current, pending, currentEnergy, found := h.store.EquipRemouldState(uid, equipID)
	if !found || current == nil {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: int32(pb.Err_EquipIsNull), EquipId: equipID, Energy: currentEnergy}, nil
	}
	if pending != nil || h.store.PendingRemouldSnapshot(uid) != nil {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: currentEnergy}, nil
	}
	equipCfg, ok := cfg.GetEquip(current.TableID)
	if !ok || equipCfg == nil {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: int32(pb.Err_EquipTableNull), EquipId: equipID, Energy: currentEnergy}, nil
	}
	if equipCfg.Star < cfg.EquipRemouldMinStar() {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldStar, EquipId: equipID, Energy: currentEnergy}, nil
	}
	if currentEnergy < workshopMaxRemouldEnergy {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldEnergy, EquipId: equipID, Energy: currentEnergy}, nil
	}
	candidate := cloneWorkshopEquip(current)
	attrIndex := -1
	for i := range candidate.ExtraAttrs {
		if candidate.ExtraAttrs[i].PropID == propID {
			attrIndex = i
			break
		}
	}
	if attrIndex < 0 {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldChoice, EquipId: equipID, Energy: currentEnergy}, nil
	}
	// 原版满能重塑口径（UIEquipRemouldResultFullCtrl.lua:31-60、UIEquipmentSynthesisCtrl.lua:1503-1509）：
	// 同品质必升（不调用 NextSubAttrIntensify 升色档，保持 Intensify 与 Lock 不变），
	// 零道具/零金币消耗（仅扣 100 能量）；从 EquipremouldminvalueData_Xls 取最小提升步长 minStep，
	// 在闭区间 [min(old+minStep, maxRange), maxRange] 均匀随机掷出新值。
	attr := &candidate.ExtraAttrs[attrIndex]
	if attr.Intensify < 2 || attr.Intensify > 5 {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldNotOpen, EquipId: equipID, Energy: currentEnergy}, nil
	}
	minRange, maxRange, rangeOK := cfg.GetSubAttrRange(attr.PropID, attr.Intensify)
	if !rangeOK || minRange > maxRange || maxRange <= 0 {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldNotOpen, EquipId: equipID, Energy: currentEnergy}, nil
	}
	if attr.Value >= maxRange {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldAllMax, EquipId: equipID, Energy: currentEnergy}, nil
	}
	minStep, hasMinStep := cfg.EquipRemouldMinValue(attr.PropEnum)
	if !hasMinStep || minStep <= 0 {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopErrRemouldNotOpen, EquipId: equipID, Energy: currentEnergy}, nil
	}
	low := attr.Value + minStep
	if low > maxRange {
		low = maxRange
	}
	newVal := low
	if span := maxRange - low + 1; span > 1 {
		newVal = low + int32(rand.Intn(int(span)))
	}
	attr.Value = newVal

	before := takeSyncSnapshot(h.store, uid)
	failure, written, energy := h.store.CommitEquipFullEnergy(uid, equipID, current.UpdateTime, candidate, nil)
	if failure != storage.WorkshopOK {
		return &pb.EquipRemouldFullEnergyRsp{ErrorCode: workshopError(failure), EquipId: equipID, Energy: energy}, nil
	}
	sync := before.diff(h.store, uid)
	if written != nil && written.AgID != 0 {
		if agInfo, ok := h.store.ArmorGirlInfoByGUID(uid, written.AgID); ok && agInfo != nil {
			sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
		}
	}
	// 回包字段对齐 UIEquipRemouldResultFullCtrl.lua:31-60：
	// ExtraAttrs 填重塑前旧词条，Equip 填重塑后新装备，Energy 填扣 100 后的剩余能量。
	return &pb.EquipRemouldFullEnergyRsp{
		ErrorCode:  int32(pb.Err_Success),
		EquipId:    equipID,
		ExtraAttrs: workshopPropValues(current),
		Equip:      equipToPb(written),
		Energy:     energy,
	}, sync
}

func (h *EquipExtHandler) HandleEquipBackpackExpansion(uid int32, req *pb.EquipBackpackExpansionReq) (*pb.EquipBackpackExpansionRsp, *HandlerSync) {
	currentSize := h.store.EquipBagSize(uid)
	if req == nil || req.Times <= 0 {
		return &pb.EquipBackpackExpansionRsp{ErrorCode: int32(pb.Err_ParamError), Size: currentSize}, nil
	}
	cfg := config.GetConfigManager()
	maximumRow, hasMaximum := cfg.GetSystemConfig(workshopBagMaximumSystemID)
	stepRow, hasStep := cfg.GetSystemConfig(workshopBagStepSystemID)
	costRow, hasCost := cfg.GetSystemConfig(workshopBagCostSystemID)
	if !hasMaximum || !hasStep || !hasCost || maximumRow == nil || stepRow == nil || costRow == nil {
		return &pb.EquipBackpackExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: currentSize}, nil
	}
	maximum, step, costID := maximumRow.Data1Int(), stepRow.Data1Int(), costRow.Data1Int()
	if maximum <= 0 {
		maximum = workshopBagMaximumDefault
	}
	if step <= 0 || costID <= 0 {
		return &pb.EquipBackpackExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: currentSize}, nil
	}
	growth, err := config.GetAGGrowth()
	if err != nil {
		return &pb.EquipBackpackExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: currentSize}, nil
	}
	costs, ok := workshopCostList(growth, costID, req.Times)
	if !ok {
		return &pb.EquipBackpackExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: currentSize}, nil
	}
	before := takeSyncSnapshot(h.store, uid)
	failure, size := h.store.CommitEquipBagExpansion(uid, req.Times, step, maximum, costs)
	if failure != storage.WorkshopOK {
		return &pb.EquipBackpackExpansionRsp{ErrorCode: workshopError(failure), Size: size}, nil
	}
	return &pb.EquipBackpackExpansionRsp{ErrorCode: int32(pb.Err_Success), Size: size}, before.diff(h.store, uid)
}

// ---------------------------------------------------------------------------
// CmdID 4046 EquipCasting —— 装备熔铸/淬炼
// ---------------------------------------------------------------------------

// EquipCastingReq 对应 CmdID 4046 请求
type EquipCastingReq struct {
	EquipID int32
}

// EquipCastingRsp 对应 CmdID 4046 回包
type EquipCastingRsp struct {
	ErrorCode int32
}

// HandleEquipCasting (MsgID: 4046) —— 装备熔铸/淬炼。
//
// 客户端依据：
//   - RequestCenter.SendMsg_EquipCasting(equipId) (RequestCenter.lua:2231-2235)
//   - DataManager.OnArmorGirlEquipCastingCallBack (DataManager.lua:2103-2112)
//   - UIEquipmentSynthesisCtrl.ShowForgeEquip (UIEquipmentSynthesisCtrl.lua:2399-2415)
//
// 业务纪律：
//  1. 门控前置：若装备不存在或 ID<=0，直接拒绝（零改动），返回 Err_EquipIsNull 或 Err_ParamError；
//  2. 装备状态校验：允许穿戴中及已锁定装备熔铸并保留 AgID/IsLock/Mark；若装备处于未决重塑态则拒绝返回 4036；
//  3. 铸造执行：调用原子提交写回副本与 UpdateTime 并触发事务落盘；穿戴中同步刷新战姬战力并推 ArmorGirls；
//  4. 回包门控：返回 pb.Err_Success (9)。
func (h *EquipExtHandler) HandleEquipCasting(uid int32, req *EquipCastingReq) (*EquipCastingRsp, *HandlerSync) {
	fail := func(code int32) (*EquipCastingRsp, *HandlerSync) {
		return &EquipCastingRsp{ErrorCode: code}, nil
	}
	if req == nil || req.EquipID <= 0 {
		return fail(int32(pb.Err_ParamError))
	}

	snapshot, found := h.store.EquipWorkshopSnapshot(uid, req.EquipID)
	if !found || snapshot == nil {
		return fail(int32(pb.Err_EquipIsNull))
	}
	if pending := h.store.PendingRemouldSnapshot(uid); pending != nil && pending.ID == snapshot.ID {
		return fail(workshopErrRemouldChoice)
	}

	cfg := config.GetConfigManager()
	equipCfg, ok := cfg.GetEquip(snapshot.TableID)
	if !ok || equipCfg == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	suitID := snapshot.SuitID
	if suitID <= 0 && len(equipCfg.SuitID) > 0 {
		suitID = equipCfg.SuitID[0]
	}
	if suitID <= 0 {
		return fail(int32(pb.Err_EquipTableNull))
	}
	suitCfg, sOk := cfg.GetEquipSuit(suitID)
	if !sOk || suitCfg == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}

	// 统计装备当前金色副词条数量 (Intensify == 5)
	var goldAttrNum int32
	for _, attr := range snapshot.ExtraAttrs {
		if attr.Intensify == 5 {
			goldAttrNum++
		}
	}

	// 按 (star, quality, suitType, goldAttrNum) 查找真实淬炼/熔铸费用配表
	costCfg, cOk := cfg.GetExtraPropUpCost(equipCfg.Star, snapshot.Quality, suitCfg.Type, goldAttrNum)
	if !cOk || costCfg == nil || costCfg.CostID <= 0 {
		return fail(int32(pb.Err_EquipTableNull))
	}

	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	costs, ok := workshopCostList(growth, costCfg.CostID, 1)
	if !ok || len(costs) == 0 {
		return fail(int32(pb.Err_EquipTableNull))
	}

	// 原版熔铸规则（I18nData_Xls_1.lua:9803-9807、UIEquipmentSynthesisCtrl.lua:1197-1211）：
	// 1. 在所有未满金（Intensify < 5）且下一档区间合法的副词条中（不过滤 attr.Lock，支持 +0~+11 6★ 金装），
	//    筛出当前品质最低（Intensify 最小）的候选；
	// 2. 若多条并列最低，在并列最低候选中均匀随机选 1 条；
	// 3. 仅提升一个品质等级（NextSubAttrIntensify: 2绿->3蓝->4紫->5金），数值按目标档合法闭区间 [minVal, maxVal] 重掷。
	type castCandidate struct {
		idx      int
		nextTier int32
		minVal   int32
		maxVal   int32
	}
	var lowestTier int32
	var eligible []castCandidate
	for i := range snapshot.ExtraAttrs {
		attr := &snapshot.ExtraAttrs[i]
		if attr.Intensify >= 5 {
			continue
		}
		nextTier, hasNext := cfg.NextSubAttrIntensify(attr.PropID, attr.Intensify)
		if !hasNext || nextTier <= attr.Intensify {
			continue
		}
		minVal, maxVal, hasRange := cfg.GetSubAttrRange(attr.PropID, nextTier)
		if !hasRange || minVal > maxVal || maxVal <= 0 {
			continue
		}
		cand := castCandidate{idx: i, nextTier: nextTier, minVal: minVal, maxVal: maxVal}
		if len(eligible) == 0 || attr.Intensify < lowestTier {
			lowestTier = attr.Intensify
			eligible = eligible[:0]
			eligible = append(eligible, cand)
		} else if attr.Intensify == lowestTier {
			eligible = append(eligible, cand)
		}
	}
	if len(eligible) == 0 {
		return fail(int32(pb.Err_EquipTableNull))
	}

	newEquip := cloneWorkshopEquip(snapshot)
	chosen := eligible[rand.Intn(len(eligible))]
	targetAttr := &newEquip.ExtraAttrs[chosen.idx]
	targetAttr.Intensify = chosen.nextTier
	if rolled, rOk := game.RollSubAttrValue(targetAttr.PropID, chosen.nextTier); rOk && rolled >= chosen.minVal && rolled <= chosen.maxVal && rolled > 0 {
		if rolled > targetAttr.Value {
			targetAttr.Value = rolled
		} else if chosen.maxVal > targetAttr.Value {
			targetAttr.Value = chosen.maxVal
		} else {
			targetAttr.Value = rolled
		}
	} else {
		targetAttr.Value = chosen.maxVal
	}

	// 提交前采集资源快照（阶段 A 校验已全部通过），用于生成与 10011 同口径的资源终值增量。
	syncSnap := takeSyncSnapshot(h.store, uid)

	// 阶段 B：局部单锁原子提交（同锁复核归属、未处于待决重塑态、版本一致、全量费用充足，一次性扣除并写回落盘）
	failure, updated := h.store.CommitEquipCasting(uid, req.EquipID, snapshot.UpdateTime, newEquip, costs)
	if failure != storage.WorkshopOK || updated == nil {
		switch failure {
		case storage.WorkshopResourcesMissing:
			return fail(int32(pb.ErrorEnum_ErrorEnum_InsufficientToConsume))
		case storage.WorkshopPendingChoice:
			return fail(workshopErrRemouldChoice)
		case storage.WorkshopEquipMissing:
			return fail(int32(pb.Err_EquipIsNull))
		case storage.WorkshopStaleEquip:
			return fail(int32(pb.Err_ParamError))
		default:
			return fail(int32(pb.Err_ParamError))
		}
	}

	// 成功：增量同步 = 资源终值差分 + 实际提交的装备（穿戴中时附带战姬快照）。
	// 客户端 EquipCasting_S2C 只有 errorCode，UI 读 EquipData，装备变更必须随
	// 10011 PlayerChangeInfo.Equips(tag5) 下发，不能只回成功码。
	// t59：熔铸成功 → 累加 equip_melt 计数器（funType=84）；
	// 升为金词条（chosen.nextTier == 5）→ 按熔铸后总金词条数记 funType=88 成就任务。
	h.store.RecordEquipMelt(uid)
	if chosen.nextTier == 5 {
		h.store.RecordEquipMeltGold(uid, goldAttrNum+1)
	}

	sync := syncSnap.diff(h.store, uid)
	if pbEquip := equipToPb(updated); pbEquip != nil {
		sync.Equips = append(sync.Equips, pbEquip)
	}
	if updated.AgID != 0 {
		if agInfo, ok := h.store.ArmorGirlInfoByGUID(uid, updated.AgID); ok && agInfo != nil {
			sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
		}
	}
	return &EquipCastingRsp{ErrorCode: int32(pb.Err_Success)}, sync
}

func hasGoldSubAttr(equip *model.PlayerEquip, propEnum int32) bool {
	if equip == nil || propEnum <= 0 {
		return false
	}
	for _, a := range equip.ExtraAttrs {
		if !a.Lock && a.Intensify == 5 && a.PropEnum == propEnum {
			return true
		}
	}
	return false
}

// HandleEquipAwake 处理 4051 EquipAwake：装备觉醒升级。
// 门槛：系统开关开启、6 星装备、强化等级满级（>=15）、存在对应金词条（Intensify==5）；允许穿戴中及已锁定装备。
// 0 级首升校验并写入玩家选择的 element(1..3)/career(1..5)/awakeAttr；之后沿既有选择只升 AwakeLevel 至 MaxLv(10)。
// 费用取 EquipResearchLv 行的 UpgradeConsume（0 = 封顶/免消耗，非封顶经 Itemcost 实扣），
// new/old 都完整回包（客户端 UIEquipAwakeCtrl 用 old 播升级动画）；穿戴中时同步推送战姬刷新。
func (h *EquipExtHandler) HandleEquipAwake(uid int32, req *pb.EquipAwakeReq) (*pb.EquipAwakeRsp, *HandlerSync) {
	fail := func(code int32) (*pb.EquipAwakeRsp, *HandlerSync) {
		return &pb.EquipAwakeRsp{ErrorCode: code}, nil
	}
	if req == nil || req.EquipID <= 0 {
		return fail(int32(pb.Err_ParamError))
	}
	cfg := config.GetConfigManager()
	if !cfg.IsEquipResearchEnabled() {
		return fail(int32(pb.Err_ParamError))
	}
	snapshot, found := h.store.EquipWorkshopSnapshot(uid, req.EquipID)
	if !found || snapshot == nil {
		return fail(int32(pb.Err_EquipIsNull))
	}
	if pending := h.store.PendingRemouldSnapshot(uid); pending != nil && pending.ID == snapshot.ID {
		return fail(workshopErrRemouldChoice)
	}

	equipCfg, ok := cfg.GetEquip(snapshot.TableID)
	if !ok || equipCfg == nil || len(equipCfg.SuitID) == 0 {
		return fail(int32(pb.Err_EquipTableNull))
	}
	if equipCfg.Star < 6 || snapshot.Enhanced < cfg.EquipMaxIntensifyLevel() {
		return fail(int32(pb.Err_ParamError))
	}

	// 觉醒研究表主键 = (装备部位类型, 套装 id, 词条类型, 当前觉醒等级)：
	// 套装维度用的是 Equiplist 的原始 suitId（如 1201），不是 EquipSuit 行的 Type。
	suitID := snapshot.SuitID
	if suitID <= 0 {
		suitID = equipCfg.SuitID[0]
	}
	propType := snapshot.AwakeAttr
	if snapshot.AwakeLevel == 0 {
		if req.Element < 1 || req.Element > 3 || req.Career < 1 || req.Career > 5 || req.AwakeAttr <= 0 {
			return fail(int32(pb.Err_ParamError))
		}
		propType = req.AwakeAttr
	}
	if !hasGoldSubAttr(snapshot, propType) {
		return fail(int32(pb.Err_ParamError))
	}

	row, rOk := cfg.GetEquipResearchLv(equipCfg.Type, suitID, propType, snapshot.AwakeLevel)
	if !rOk || row == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	if row.MaxLv > 0 && snapshot.AwakeLevel >= row.MaxLv {
		return fail(int32(pb.Err_ParamError))
	}
	var costs []storage.WorkshopCost
	if row.UpgradeConsume > 0 {
		growth, gErr := config.GetAGGrowth()
		if gErr != nil || growth == nil {
			return fail(int32(pb.Err_EquipTableNull))
		}
		var cOk bool
		costs, cOk = workshopCostList(growth, row.UpgradeConsume, 1)
		if !cOk {
			return fail(int32(pb.Err_EquipTableNull))
		}
	}

	oldPb := equipToPb(snapshot)
	newEquip := *snapshot
	newEquip.ExtraAttrs = append([]model.EquipSubAttr(nil), snapshot.ExtraAttrs...)
	newEquip.AwakeLevel = snapshot.AwakeLevel + 1
	if snapshot.AwakeLevel == 0 {
		newEquip.Element = req.Element
		newEquip.Career = req.Career
		newEquip.AwakeAttr = req.AwakeAttr
	}

	syncSnap := takeSyncSnapshot(h.store, uid)
	failure, updated := h.store.CommitEquipAwake(uid, req.EquipID, snapshot.UpdateTime, &newEquip, costs)
	if failure != storage.WorkshopOK || updated == nil {
		switch failure {
		case storage.WorkshopResourcesMissing:
			return fail(int32(pb.Err_Insufficient))
		case storage.WorkshopPendingChoice:
			return fail(workshopErrRemouldChoice)
		case storage.WorkshopLocked:
			return fail(int32(pb.Err_Locked))
		case storage.WorkshopEquipMissing:
			return fail(int32(pb.Err_EquipIsNull))
		default:
			return fail(int32(pb.Err_ParamError))
		}
	}

	sync := syncSnap.diff(h.store, uid)
	if pbEquip := equipToPb(updated); pbEquip != nil {
		sync.Equips = append(sync.Equips, pbEquip)
	}
	if updated.AgID != 0 {
		if agInfo, ok := h.store.ArmorGirlInfoByGUID(uid, updated.AgID); ok && agInfo != nil {
			sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
		}
	}
	return &pb.EquipAwakeRsp{ErrorCode: int32(pb.Err_Success), Equip: equipToPb(updated), Old: oldPb}, sync
}
