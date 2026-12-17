package handler

import (
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

const (
	errPreinstallName = int32(pb.ErrorEnum_ErrorEnum_EquipPreinstallName)
	errPreinstallSet  = int32(pb.ErrorEnum_ErrorEnum_EquipPreinstallSet)
	errPreinstallHave = int32(pb.ErrorEnum_ErrorEnum_EquipPreinstallHave)
	errComposeOnGirl  = int32(pb.ErrorEnum_ErrorEnum_EquipOnArmorGirl)
	errComposeSamePos = int32(pb.ErrorEnum_ErrorEnum_EquipSamePosOnlyOne)
)

func pbPreinstallToModel(p *pb.EquipPreinstall) *model.EquipPreinstall {
	if p == nil {
		return &model.EquipPreinstall{}
	}
	return &model.EquipPreinstall{ID: p.ID, Equips: append([]int32(nil), p.Equips...), Name: p.Name, Top: p.Top, Time: p.Time}
}

func modelPreinstallToPb(p *model.EquipPreinstall) *pb.EquipPreinstall {
	if p == nil {
		return nil
	}
	return &pb.EquipPreinstall{ID: p.ID, Equips: append([]int32(nil), p.Equips...), Name: p.Name, Top: p.Top, Time: p.Time}
}

func preinstallErrCode(res storage.PreinstallResult) int32 {
	switch res {
	case storage.PreinstallBadName:
		return errPreinstallName
	case storage.PreinstallDuplicate:
		return errPreinstallHave
	case storage.PreinstallMissing:
		return int32(pb.Err_EquipIsNull)
	default:
		return errPreinstallSet
	}
}

func (h *EquipExtHandler) HandleAddEquipPreinstall(uid int32, req *pb.AddEquipPreinstallReq) *pb.AddEquipPreinstallRsp {
	if req == nil || req.Preinstall == nil {
		return &pb.AddEquipPreinstallRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	// QuickequipmentpreinstallData_Xls 为系统快捷预设目录；允许按需查询参考，个人预设由用户保存。
	_ = config.AllQuickEquipPreinstalls()
	saved, res := h.store.SaveEquipPreinstall(uid, pbPreinstallToModel(req.Preinstall))
	if res != storage.PreinstallOK {
		return &pb.AddEquipPreinstallRsp{ErrorCode: preinstallErrCode(res)}
	}
	return &pb.AddEquipPreinstallRsp{ErrorCode: int32(pb.Err_Success), Preinstall: modelPreinstallToPb(saved)}
}

func (h *EquipExtHandler) HandleRemoveEquipPreinstall(uid int32, req *pb.RemoveEquipPreinstallReq) *pb.RemoveEquipPreinstallRsp {
	if req == nil || req.ID <= 0 {
		return &pb.RemoveEquipPreinstallRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	if !h.store.RemoveEquipPreinstall(uid, req.ID) {
		return &pb.RemoveEquipPreinstallRsp{ErrorCode: int32(pb.Err_EquipIsNull)}
	}
	return &pb.RemoveEquipPreinstallRsp{ErrorCode: int32(pb.Err_Success), ID: req.ID}
}

func (h *EquipExtHandler) BuildEquipPreinstallPush(uid int32) ([]byte, error) {
	list := h.store.ListEquipPreinstalls(uid)
	pps := make([]*pb.EquipPreinstall, 0, len(list))
	for _, p := range list {
		pps = append(pps, modelPreinstallToPb(p))
	}
	return pb.MarshalEquipPreinstallPush(&pb.EquipPreinstallPush{Preinstalls: pps, Size: storage.MaxEquipPreinstalls})
}

// HandleEquipCompose 保持单返回值兼容签名，内部委托 HandleEquipComposeWithSync。
func (h *EquipExtHandler) HandleEquipCompose(uid int32, req *pb.EquipComposeReq) *pb.EquipComposeRsp {
	rsp, _ := h.HandleEquipComposeWithSync(uid, req)
	return rsp
}

// HandleEquipComposeWithSync 处理 4023 EquipCompose（科研舰装备合成）：
//   - 按 EquipfusionData_Xls(masterCfg.Star, masterCfg.Type) 校验材料品质 changeStar，并扣除 extraCostID；
//   - 禁止白装（Quality==1）、1★ 主/副装备、已觉醒装备、锁定/穿戴中副装备及待决重塑冲突装备（4036）；
//   - 接入 Systemconfig 99900196（重复词条禁合）与 99900197（限同歼灭套装类型合成，按 EquipSuit.Type 比较）；
//   - 将副装备全部副词条及副词条品质（ExtraQuality）转移给主装备；若某条副词条与主装备主属性同枚举且未禁合，
//     按同档位在副装备词条星级池（PickSubAttrPropIDForStar）重掷新词条并保证数值 > 0；
//   - 转移后严格按主装备当前 Enhanced 重算每条词条的 Lock（不照抄副装备 Lock），再决定是否继承经验并触发跳点，
//     同时按「品质 = clamp(1 + 副词条数, 1, 5)」同步更新主装备 Quality；
//   - 主装备允许锁定及穿戴中并在锁内同步刷新战姬战力与 10011 推送。
func (h *EquipExtHandler) HandleEquipComposeWithSync(uid int32, req *pb.EquipComposeReq) (*pb.EquipComposeRsp, *HandlerSync) {
	fail := func(code int32) (*pb.EquipComposeRsp, *HandlerSync) {
		return &pb.EquipComposeRsp{ErrorCode: code}, nil
	}
	if req == nil || req.Master <= 0 || req.Slave <= 0 || req.Master == req.Slave || req.Type != 2 {
		return fail(int32(pb.Err_ParamError))
	}
	master, ok := h.store.EquipWorkshopSnapshot(uid, req.Master)
	if !ok || master == nil {
		return fail(int32(pb.Err_EquipIsNull))
	}
	slave, ok := h.store.EquipWorkshopSnapshot(uid, req.Slave)
	if !ok || slave == nil {
		return fail(int32(pb.Err_EquipIsNull))
	}
	if _, pendingM, _, _ := h.store.EquipRemouldState(uid, req.Master); pendingM != nil {
		return fail(workshopErrRemouldChoice)
	}
	if _, pendingS, _, _ := h.store.EquipRemouldState(uid, req.Slave); pendingS != nil {
		return fail(workshopErrRemouldChoice)
	}
	if slave.IsLock {
		return fail(int32(pb.Err_Locked))
	}
	if slave.AgID != 0 {
		return fail(errComposeOnGirl)
	}
	if master.AwakeAttr != 0 || master.AwakeLevel != 0 || slave.AwakeAttr != 0 || slave.AwakeLevel != 0 {
		return fail(int32(pb.Err_ParamError))
	}
	if master.Quality == 1 || slave.Quality == 1 {
		return fail(int32(pb.Err_ParamError))
	}

	cfg := config.GetConfigManager()
	masterCfg, ok := cfg.GetEquip(master.TableID)
	if !ok || masterCfg == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	slaveCfg, ok := cfg.GetEquip(slave.TableID)
	if !ok || slaveCfg == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	if masterCfg.Star <= 1 || slaveCfg.Star <= 1 {
		return fail(int32(pb.Err_ParamError))
	}
	if slaveCfg.Type != masterCfg.Type {
		return fail(errComposeSamePos)
	}
	if cfg.IsEquipComposeSameSuitOnly() {
		masterSuitID := master.SuitID
		if masterSuitID <= 0 && len(masterCfg.SuitID) > 0 {
			masterSuitID = masterCfg.SuitID[0]
		}
		slaveSuitID := slave.SuitID
		if slaveSuitID <= 0 && len(slaveCfg.SuitID) > 0 {
			slaveSuitID = slaveCfg.SuitID[0]
		}
		masterSuit, mSuitOk := cfg.GetEquipSuit(masterSuitID)
		slaveSuit, sSuitOk := cfg.GetEquipSuit(slaveSuitID)
		if !mSuitOk || masterSuit == nil || !sSuitOk || slaveSuit == nil || masterSuit.Type != slaveSuit.Type {
			return fail(int32(pb.Err_ParamError))
		}
	}
	fusionCfg, ok := cfg.GetEquipFusion(masterCfg.Star, masterCfg.Type)
	if !ok || fusionCfg == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	slaveExtraQuality := slave.ExtraQuality
	if slaveExtraQuality <= 0 {
		slaveExtraQuality = slaveCfg.Star
	}
	if !fusionCfg.AllowsSlaveQuality(slaveExtraQuality) {
		return fail(int32(pb.Err_ParamError))
	}

	inst := storage.ModelToEquipInst(master)
	mainEnum := int32(0)
	if inst.MainAttrs != nil && inst.MainAttrs.PropEnum > 0 {
		mainEnum = inst.MainAttrs.PropEnum
	} else if resolvedEnum, _, rOk := cfg.ResolveEquipMainAttr(master.TableID, nil); rOk {
		mainEnum = resolvedEnum
	}
	if cfg.IsEquipComposeRepeatAttrForbidden() && mainEnum > 0 {
		for _, a := range slave.ExtraAttrs {
			if a.PropEnum == mainEnum {
				return fail(int32(pb.Err_ParamError))
			}
		}
	}

	growth, gErr := config.GetAGGrowth()
	if gErr != nil || growth == nil {
		return fail(int32(pb.Err_EquipTableNull))
	}
	var costs []storage.WorkshopCost
	if fusionCfg.ExtraCostID > 0 {
		c, cOk := workshopCostList(growth, fusionCfg.ExtraCostID, 1)
		if !cOk {
			return fail(int32(pb.Err_EquipTableNull))
		}
		costs = append(costs, c...)
	}
	if req.Inherit {
		if master.Enhanced >= cfg.EquipMaxIntensifyLevel() {
			return fail(int32(pb.Err_ParamError))
		}
		if fusionCfg.ExpCostID > 0 {
			c, cOk := workshopCostList(growth, fusionCfg.ExpCostID, 1)
			if !cOk {
				return fail(int32(pb.Err_EquipTableNull))
			}
			costs = append(costs, c...)
		}
	}

	transferred := make([]game.SubAttr, len(slave.ExtraAttrs))
	used := make(map[int32]bool, len(slave.ExtraAttrs)+1)
	if mainEnum > 0 {
		used[mainEnum] = true
	}
	for i, a := range slave.ExtraAttrs {
		transferred[i] = game.SubAttr{
			PropEnum:  a.PropEnum,
			PropID:    a.PropID,
			Intensify: a.Intensify,
			Value:     a.Value,
			No:        int32(i + 1),
		}
		if a.PropEnum > 0 {
			used[a.PropEnum] = true
		}
	}
	// 副装备中若含与主装备主属性同枚举的副词条，按原版规则在副装备词条星级池同档位重掷。
	for i := range transferred {
		if mainEnum <= 0 || transferred[i].PropEnum != mainEnum {
			continue
		}
		tier := transferred[i].Intensify
		if tier < game.SubAttrTierMin || tier > game.SubAttrTierMax {
			tier = game.NewAttrInitialIntensify
		}
		for attempt := 0; attempt < 16; attempt++ {
			pid, enum, pOk := game.PickSubAttrPropIDForStar(slaveExtraQuality, tier, used)
			if !pOk {
				break
			}
			val, vOk := game.RollSubAttrValue(pid, tier)
			if !vOk || val <= 0 {
				continue
			}
			used[enum] = true
			transferred[i].PropID = pid
			transferred[i].PropEnum = enum
			transferred[i].Intensify = tier
			transferred[i].Value = val
			break
		}
	}
	// 严格按主装备当前强化等级重算锁定态（绝不照抄副装备 Lock），堵住 +15 副装合到 +0 主装白嫖跳档漏洞。
	unlockLvs := game.SubAttrUnlockLevelsOf()
	for i := range transferred {
		transferred[i].Lock = i < len(unlockLvs) && inst.Enhanced < unlockLvs[i]
	}
	inst.ExtraAttrs = transferred

	if req.Inherit {
		slaveLv, lvOk := cfg.GetEquipLevel(slaveCfg.Star, slave.Enhanced)
		if !lvOk {
			return fail(int32(pb.Err_EquipTableNull))
		}
		provide := slaveLv.Provide + int32(float64(slave.Exp)*game.EquipExpDiscountRatio())
		oldEnhanced := inst.Enhanced
		newLevel, remainExp, cOk := game.CalcExpLv(masterCfg.Star, oldEnhanced, inst.Exp, provide)
		if !cOk {
			return fail(int32(pb.Err_EquipTableNull))
		}
		inst.Enhanced = newLevel
		inst.Exp = remainExp
		game.ApplySubAttrEvents(inst, game.RollSubAttrIntensify(inst, oldEnhanced, newLevel))
		game.ApplyMainAttrGrowth(inst, masterCfg.Star, newLevel)
	}

	updated := storage.EquipInstToModel(inst)
	updated.ExtraQuality = slaveExtraQuality
	// 对齐 Systemconfig 99900160=2（READ_SERVER）与 HelpData_Xls:21：装备品质 = clamp(1 + 副词条数量, 1, 5)。
	quality := int32(1 + len(updated.ExtraAttrs))
	if quality < 1 {
		quality = 1
	} else if quality > 5 {
		quality = 5
	}
	updated.Quality = quality

	syncSnap := takeSyncSnapshot(h.store, uid)
	failure, committed := h.store.CommitEquipCompose(uid, master.ID, slave.ID, master.UpdateTime, updated, costs)
	switch failure {
	case storage.WorkshopOK:
		if committed == nil {
			return fail(int32(pb.Err_ParamError))
		}
		// t59：装备合成成功 → 累加 equip_compose 计数器。
		h.store.RecordEquipCompose(uid)
		sync := syncSnap.diff(h.store, uid)
		pbEquip := storage.EquipToPb(committed)
		if pbEquip != nil {
			sync.Equips = append(sync.Equips, pbEquip)
		}
		if committed.AgID != 0 {
			if agInfo, agOk := h.store.ArmorGirlInfoByGUID(uid, committed.AgID); agOk && agInfo != nil {
				sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
			}
		}
		return &pb.EquipComposeRsp{ErrorCode: int32(pb.Err_Success), Equip: pbEquip}, sync
	case storage.WorkshopEquipMissing:
		return fail(int32(pb.Err_EquipIsNull))
	case storage.WorkshopPendingChoice:
		return fail(workshopErrRemouldChoice)
	case storage.WorkshopLocked:
		return fail(int32(pb.Err_Locked))
	case storage.WorkshopOnGirl:
		return fail(errComposeOnGirl)
	case storage.WorkshopResourcesMissing:
		return fail(int32(pb.Err_Insufficient))
	case storage.WorkshopStaleEquip:
		return fail(int32(pb.ErrorEnum_ErrorEnum_Frequentoperation))
	default:
		return fail(int32(pb.Err_ParamError))
	}
}
