// M04 装备改属性族 handler（4052 ChangeElementAndCareer / 4053 ChangeAwakeAttr，
// 以及 4048 EquipRemould_S2C_Push 的推送体构造）。
//
// 【客户端消费口径】DataManager.lua:6511-6535：4052/4053 成功后客户端执行
// EquipDataManager.SetItemFromPushData({msg.equip}) 并 SetOldResearchEquipData(msg.old)
// —— 两个字段都必须下发（old 用于播放「属性变更」对照动画，缺 old 会走 nil 分支）。
// 发送点：UIEquipResearchSelectConditionCtrl.lua:231 SendMsg_ChangeElementAndCareer
// (m_equipId,m_curElement,m_curCareer)；UIEquipmentSynthesisChangePropCtrl.lua:100
// SendMsg_ChangeAwakeAttr(m_EquipId,m_PropEnum)。
//
// 【服务端口径】
//   - 已觉醒（AwakeLevel > 0 && AwakeAttr > 0）的装备（允许穿戴中及已锁定）才可执行 4052/4053。
//   - 消耗按 EquipresearchData_Xls[equipCfg.Type] 对应 ConditionSwitchConsume（62120001）
//     与 ExtraPropSwitchConsume（62120002）经 ItemcostData 原子扣费，幂等重复请求不扣费。
//   - 穿戴中装备通过 CommitEquipResearchChange 在锁内同步刷新战姬战力，并随 10011 下发 ArmorGirls。
package handler

import (
	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// EquipChangeHandler 处理装备改属性族。
type EquipChangeHandler struct {
	store *storage.Store
	cfg   *config.ConfigManager
}

// NewEquipChangeHandler 构造装备改属性 handler。
func NewEquipChangeHandler(store *storage.Store) *EquipChangeHandler {
	return &EquipChangeHandler{store: store, cfg: config.GetConfigManager()}
}

// failChange 返回只带 errorCode 的 4052/4053 回包。
func failChange(code int32) []byte {
	raw, _ := pb.MarshalChangeEquipAttrRsp(&pb.ChangeEquipAttrRsp{ErrorCode: code})
	return raw
}

func (h *EquipChangeHandler) configMgr() *config.ConfigManager {
	if h.cfg != nil {
		return h.cfg
	}
	return config.GetConfigManager()
}

func researchSwitchCosts(costIDs config.LooseIntList) ([]storage.WorkshopCost, int32) {
	if len(costIDs) == 0 {
		return nil, int32(pb.Err_EquipTableNull)
	}
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil, int32(pb.Err_EquipTableNull)
	}
	var out []storage.WorkshopCost
	for _, costID := range costIDs {
		if costID <= 0 {
			continue
		}
		costs, ok := workshopCostList(growth, costID, 1)
		if !ok {
			return nil, int32(pb.Err_EquipTableNull)
		}
		out = append(out, costs...)
	}
	if len(out) == 0 {
		return nil, int32(pb.Err_EquipTableNull)
	}
	return out, int32(pb.Err_Success)
}

func researchCommitFailCode(failure storage.WorkshopFailure) int32 {
	switch failure {
	case storage.WorkshopResourcesMissing:
		return int32(pb.Err_Insufficient)
	case storage.WorkshopPendingChoice:
		return workshopErrRemouldChoice
	case storage.WorkshopLocked:
		return int32(pb.Err_Locked)
	case storage.WorkshopEquipMissing:
		return int32(pb.Err_EquipIsNull)
	default:
		return int32(pb.Err_ParamError)
	}
}

// HandleChangeElementAndCareer 处理 4052：改已觉醒装备的 element(1..3) / career(1..5)。
func (h *EquipChangeHandler) HandleChangeElementAndCareer(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalChangeElementAndCareerReq(body)
	if err != nil || req == nil || req.EquipID <= 0 {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	if req.Element == 0 && req.Career == 0 {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	if req.Element != 0 && (req.Element < 1 || req.Element > 3) {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	if req.Career != 0 && (req.Career < 1 || req.Career > 5) {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	cfg := h.configMgr()
	if cfg == nil || !cfg.IsEquipResearchEnabled() {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	snapshot, found := h.store.EquipWorkshopSnapshot(uid, req.EquipID)
	if !found || snapshot == nil {
		return failChange(int32(pb.Err_EquipIsNull)), nil
	}
	if pending := h.store.PendingRemouldSnapshot(uid); pending != nil && pending.ID == snapshot.ID {
		return failChange(workshopErrRemouldChoice), nil
	}
	if snapshot.AwakeLevel <= 0 || snapshot.AwakeAttr <= 0 {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	equipCfg, ok := cfg.GetEquip(snapshot.TableID)
	if !ok || equipCfg == nil || len(equipCfg.SuitID) == 0 {
		return failChange(int32(pb.Err_EquipTableNull)), nil
	}

	nextElement := snapshot.Element
	if req.Element > 0 {
		nextElement = req.Element
	}
	nextCareer := snapshot.Career
	if req.Career > 0 {
		nextCareer = req.Career
	}
	if nextElement < 1 || nextElement > 3 || nextCareer < 1 || nextCareer > 5 {
		return failChange(int32(pb.Err_ParamError)), nil
	}

	oldPb := equipToPb(snapshot)
	if nextElement == snapshot.Element && nextCareer == snapshot.Career {
		// 幂等：目标值与现值一致，零改动零扣费直接回包。
		raw, mErr := pb.MarshalChangeEquipAttrRsp(&pb.ChangeEquipAttrRsp{
			ErrorCode: int32(pb.Err_Success),
			Equip:     oldPb,
			Old:       oldPb,
		})
		if mErr != nil {
			return failChange(int32(pb.Err_ParamError)), nil
		}
		return raw, nil
	}

	researchCfg, rOk := config.GetEquipResearch(equipCfg.Type)
	if !rOk || researchCfg == nil {
		return failChange(int32(pb.Err_EquipTableNull)), nil
	}
	costs, code := researchSwitchCosts(researchCfg.ConditionSwitchConsume)
	if code != int32(pb.Err_Success) {
		return failChange(code), nil
	}

	newEquip := *snapshot
	newEquip.ExtraAttrs = append([]model.EquipSubAttr(nil), snapshot.ExtraAttrs...)
	newEquip.Element = nextElement
	newEquip.Career = nextCareer

	syncSnap := takeSyncSnapshot(h.store, uid)
	failure, updated := h.store.CommitEquipResearchChange(uid, req.EquipID, snapshot.UpdateTime, &newEquip, costs)
	if failure != storage.WorkshopOK || updated == nil {
		return failChange(researchCommitFailCode(failure)), nil
	}

	sync := syncSnap.diff(h.store, uid)
	newPb := equipToPb(updated)
	if newPb != nil {
		sync.Equips = append(sync.Equips, newPb)
	}
	if updated.AgID != 0 {
		if agInfo, agOk := h.store.ArmorGirlInfoByGUID(uid, updated.AgID); agOk && agInfo != nil {
			sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
		}
	}
	raw, mErr := pb.MarshalChangeEquipAttrRsp(&pb.ChangeEquipAttrRsp{
		ErrorCode: int32(pb.Err_Success),
		Equip:     newPb,
		Old:       oldPb,
	})
	if mErr != nil {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	return raw, sync
}

// HandleChangeAwakeAttr 处理 4053：改已觉醒装备的觉醒词条（awakeAttr）。
//
// 目标词条必须是装备上的金色副词条（!Lock && Intensify==5）且命中 EquipResearchLv
// (部位类型, 套装 id, 词条类型, 当前觉醒等级)，同时按 EquipresearchData.ExtraPropSwitchConsume 扣费。
func (h *EquipChangeHandler) HandleChangeAwakeAttr(uid int32, body []byte) ([]byte, *HandlerSync) {
	req, err := pb.UnmarshalChangeAwakeAttrReq(body)
	if err != nil || req == nil || req.EquipID <= 0 || req.AwakeAttr <= 0 {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	cfg := h.configMgr()
	if cfg == nil || !cfg.IsEquipResearchEnabled() {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	snapshot, found := h.store.EquipWorkshopSnapshot(uid, req.EquipID)
	if !found || snapshot == nil {
		return failChange(int32(pb.Err_EquipIsNull)), nil
	}
	if pending := h.store.PendingRemouldSnapshot(uid); pending != nil && pending.ID == snapshot.ID {
		return failChange(workshopErrRemouldChoice), nil
	}
	if snapshot.AwakeLevel <= 0 || snapshot.AwakeAttr <= 0 {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	equipCfg, ok := cfg.GetEquip(snapshot.TableID)
	if !ok || equipCfg == nil || len(equipCfg.SuitID) == 0 {
		return failChange(int32(pb.Err_EquipTableNull)), nil
	}
	if !hasGoldSubAttr(snapshot, req.AwakeAttr) {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	suitID := snapshot.SuitID
	if suitID <= 0 {
		suitID = equipCfg.SuitID[0]
	}
	if _, rOk := cfg.GetEquipResearchLv(equipCfg.Type, suitID, req.AwakeAttr, snapshot.AwakeLevel); !rOk {
		return failChange(int32(pb.Err_EquipTableNull)), nil
	}

	oldPb := equipToPb(snapshot)
	if snapshot.AwakeAttr == req.AwakeAttr {
		raw, mErr := pb.MarshalChangeEquipAttrRsp(&pb.ChangeEquipAttrRsp{
			ErrorCode: int32(pb.Err_Success),
			Equip:     oldPb,
			Old:       oldPb,
		})
		if mErr != nil {
			return failChange(int32(pb.Err_ParamError)), nil
		}
		return raw, nil
	}

	researchCfg, rOk := config.GetEquipResearch(equipCfg.Type)
	if !rOk || researchCfg == nil {
		return failChange(int32(pb.Err_EquipTableNull)), nil
	}
	costs, code := researchSwitchCosts(researchCfg.ExtraPropSwitchConsume)
	if code != int32(pb.Err_Success) {
		return failChange(code), nil
	}

	newEquip := *snapshot
	newEquip.ExtraAttrs = append([]model.EquipSubAttr(nil), snapshot.ExtraAttrs...)
	newEquip.AwakeAttr = req.AwakeAttr

	syncSnap := takeSyncSnapshot(h.store, uid)
	failure, updated := h.store.CommitEquipResearchChange(uid, req.EquipID, snapshot.UpdateTime, &newEquip, costs)
	if failure != storage.WorkshopOK || updated == nil {
		return failChange(researchCommitFailCode(failure)), nil
	}

	sync := syncSnap.diff(h.store, uid)
	newPb := equipToPb(updated)
	if newPb != nil {
		sync.Equips = append(sync.Equips, newPb)
	}
	if updated.AgID != 0 {
		if agInfo, agOk := h.store.ArmorGirlInfoByGUID(uid, updated.AgID); agOk && agInfo != nil {
			sync.ArmorGirls = append(sync.ArmorGirls, agInfo)
		}
	}
	raw, mErr := pb.MarshalChangeEquipAttrRsp(&pb.ChangeEquipAttrRsp{
		ErrorCode: int32(pb.Err_Success),
		Equip:     newPb,
		Old:       oldPb,
	})
	if mErr != nil {
		return failChange(int32(pb.Err_ParamError)), nil
	}
	return raw, sync
}

// BuildEquipRemouldPush 构造 4048 EquipRemould_S2C_Push{equipId,extraAttrs}。
//
// 语义（DataManager.lua:6648-6655）：仅用于登录时恢复未决重塑结果（PendingRemouldEquip），
// 客户端收到后写入 EquipDataManager.SetRemouldEquipData(msg) 并恢复红点与选择弹窗。
// 传 equipID==0 读取玩家当前未决重塑装备；传 equipID>0 仅当未决重塑恰好为该装备时构造。
// 无未决重塑或没有附加词条时返回 nil（不发空包）。
func (h *EquipChangeHandler) BuildEquipRemouldPush(uid, equipID int32) []byte {
	if h == nil || h.store == nil || uid <= 0 {
		return nil
	}
	pending := h.store.PendingRemouldSnapshot(uid)
	if pending == nil {
		return nil
	}
	if equipID > 0 && pending.ID != equipID {
		return nil
	}
	pbEquip := equipToPb(pending)
	if pbEquip == nil || len(pbEquip.ExtraAttrs) == 0 {
		return nil
	}
	raw, err := pb.MarshalEquipRemouldPush(pending.ID, pbEquip.ExtraAttrs)
	if err != nil {
		return nil
	}
	return raw
}
