package handler

// ============================================================================
// CmdID 4001 战姬升级 handler（ArmorGirlUpLevel）
//
// 契约依据：docs/team/plans/armorgirl-4001-builder-workorder.md
//           docs/team/plans/armorgirl-growth.md（C-AG1/C-AG2/C-AG4/C-AG5/C-AG8）
//
// 严格两阶段：
//   阶段A 全校验 + 纯计算（PlanUpLevel）—— 任一失败立即 return，零资源变化；
//   阶段B store.CommitArmorGirlUpLevel 单锁复核 + 写回目标 + 删除材料。
// ============================================================================

import (
	"log"
	"sort"
	"time"

	"server/combat"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// 4001 使用的 ErrorDefine 错误码（引用枚举名，非魔法数）。
const (
	errAGNull         = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlIsNull)          // 4001 战姬不存在
	errAGLevelMax     = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLevelMax)        // 4002 已达等级上限
	errAGLackMaterial = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLackOfMaterial)  // 4004 材料不合法
	errAGLocked       = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlIsLocked)        // 4005 材料已锁定
	errAGInRoom       = int32(pb.ErrorEnum_ErrorEnum_InRoom)                   // 12005 战姬在母舰房间中
	errAGInExpedition = int32(pb.ErrorEnum_ErrorEnum_ARMOR_GIRL_IN_EXPEDITION) // 18002 战姬在远征派遣中
	errAGNoGold       = int32(pb.ErrorEnum_ErrorEnum_NoGold)                   // 7005 金币不足
	errAGSys          = int32(pb.ErrorEnum_ErrorEnum_SysError)                 // 1001 服务端异常
)

// ArmorGirlHandler 处理战姬养成（CmdID 4001）。
type ArmorGirlHandler struct {
	store *storage.Store
}

// NewArmorGirlHandler 创建 ArmorGirlHandler。
func NewArmorGirlHandler(store *storage.Store) *ArmorGirlHandler {
	return &ArmorGirlHandler{store: store}
}

// HandleArmorGirlUpLevel (MsgID: 4001) —— 战姬升级。
//
// 响应语义（客户端 DataManager.lua:1690~1703）：
//   - errorCode == 9 时客户端执行 UpdateData(msg.info) 与 LocalDelete(msg.usedId)；
//   - info 必须是升级后的完整对象，且 updateTime 严格大于旧值（C-AG1/C-AG8）；
//   - usedId 必须是真实被删除的材料实例 id（C-AG5）；
//   - rate 交给 UI 判定 rate > 1 是否播暴击（C-AG4）。
//
// 本接口不需要额外 NTF：info 即完整状态。
func (h *ArmorGirlHandler) HandleArmorGirlUpLevel(uid int32, req *pb.ArmorGirlUpLevelReq) *pb.ArmorGirlUpLevelRsp {
	if req == nil || req.SourceID == 0 {
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGNull}
	}

	target, ok := h.store.FindPlayerArmorGirl(uid, req.SourceID)
	if !ok || target == nil {
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGNull}
	}

	// 材料校验：跳过 0（客户端 CalcExpPreview 也跳过 <=0），禁自身/重复/不存在。
	//
	// 客户端材料筛选口径（UIAGStorageCtrl.lua:850~857 SELECT_MATERIAL_1 与 AGDataManager.lua:1508~1536）：
	//   - 已锁定（isLock）或穿戴装备的材料不可消耗；
	//   - 排除自身与升 rank 专用战姬（UP_RANK_3/4/5）及敌方单位（ENEMY）；
	//   - 经验猫球（type=6）、升星素材（type=2）、普通战姬（type=1，含同名与异名）均可手动选作升级材料
	//     （UIAGInfo_StrongTabCtrl.lua:192~282 仅"推荐添加"自动筛选 type=6；:360~431 对异名有数据链素材弹 rank_up_tip_6）。
	seen := make(map[int32]bool, len(req.UsedIDs))
	materials := make([]*model.ArmorGirl, 0, len(req.UsedIDs))
	usedIDs := make([]int32, 0, len(req.UsedIDs))
	for _, id := range req.UsedIDs {
		if id <= 0 {
			continue
		}
		if id == target.GUID || seen[id] {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLackMaterial}
		}
		mat, ok := h.store.FindPlayerArmorGirl(uid, id)
		if !ok || mat == nil {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGNull}
		}
		if mat.IsLock {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLocked}
		}
		matType, ok := game.ArmorGirlTableType(mat.TableID)
		if !ok {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGNull}
		}
		if !game.IsAllowedUpLevelMaterialType(matType) {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLackMaterial}
		}
		if len(h.store.WornEquipIDs(uid, id)) > 0 {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLackMaterial}
		}
		if h.store.ArmorGirlHomeRoomID(uid, id) > 0 {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLackMaterial}
		}
		if h.store.IsArmorGirlInPVPDefend(uid, id) {
			return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLackMaterial}
		}
		seen[id] = true
		materials = append(materials, mat)
		usedIDs = append(usedIDs, id)
	}
	if len(materials) == 0 {
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLackMaterial}
	}

	plan, err := game.PlanUpLevel(target, materials)
	if err != nil {
		log.Printf("[4001] PlanUpLevel uid=%d source=%d failed: %v", uid, target.GUID, err)
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGSys}
	}
	if target.Level >= plan.MaxLevel {
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGLevelMax}
	}

	// 阶段A 完成：在副本上写升级结果，绝不改动 store 内对象。
	updated := *target
	updated.Level = plan.ToLevel
	updated.CurExp = plan.RemainExp
	updated.MaxExp = plan.MaxExp
	// 强化同时提升数据链（UIAGInfo_StrongTabCtrl.lua:360~371 / rank_up_tip_2）：
	// 仅目标自身允许升 rank（type=NORMAL，Systemconfig 99900138）且材料为同名战姬时，
	// 每只同名战姬贡献 1 + mat.Rank 级，超限截断至 armorGirlRankMax(6)；异名战姬仅提供经验。
	rankUp := target.Rank
	targetType, _ := game.ArmorGirlTableType(target.TableID)
	if targetType == game.AGTypeNormal {
		for _, mat := range materials {
			if mat.TableID == target.TableID {
				rankUp += mat.Rank + 1
			}
		}
		if limit := rankMaxFor(target.TableID); rankUp > limit {
			rankUp = limit
		}
	}
	updated.Rank = rankUp
	updated.UpdateTime = h.store.NextArmorGirlUpdateTime()
	applySPRankSkillsOnCopy(&updated, updated.UpdateTime)

	// 穿戴归属与 10002 同源（buildPlayerArmorGirlAttrDeps）：同一请求内只取一次快照。
	attrDeps := buildPlayerArmorGirlAttrDeps(h.store, uid, &updated)
	info := game.BuildArmorGirlInfo(&updated, attrDeps)
	if info == nil {
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGSys}
	}

	// 阶段B：单锁复核金币/目标/材料并落库（任一失败整单零改动）。
	switch h.store.CommitArmorGirlUpLevel(uid, &updated, usedIDs, plan.GoldCost) {
	case storage.UpLevelCommitNoGold:
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGNoGold}
	case storage.UpLevelCommitFailed:
		log.Printf("[4001] commit failed uid=%d source=%d used=%v gold=%d", uid, target.GUID, usedIDs, plan.GoldCost)
		return &pb.ArmorGirlUpLevelRsp{ErrorCode: errAGNull}
	}

	// 战力同源重建（t107）：commit 成功即代表 updated 已被刷新，这里用同一个对象重算一次。
	if rebuilt := game.BuildArmorGirlInfo(&updated, attrDeps); rebuilt != nil {
		info = rebuilt
	}

	return &pb.ArmorGirlUpLevelRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Info:      info,
		UsedIDs:   usedIDs,
		Rate:      plan.Rate,
	}
}

// ============================================================================
// CmdID 4007 战姬机库扩容（HangarExpansion）。规则依据见 storage/ag_first_store.go 顶部注释：
// step = Systemconfig 99900061（5）、消耗 = ItemcostData 99900062 指向 66003947（钻石 1002 × 50/step）、
// 上限 = Systemconfig 99900060（700）；客户端 OnBuyConfirmClick 把「购买容量 / step」作为 times 发出。
// 回包只有 errorCode + size（DataManager.lua:3064-3074），size 即扩容后的真实容量。
// ============================================================================

const (
	agBagMaximumSystemID int32 = 99900060 // 战姬机库上限 700
	agBagStepSystemID    int32 = 99900061 // 每次扩充 +5
	agBagCostSystemID    int32 = 99900062 // 扩充消耗（ItemcostData 主键）
)

func (h *ArmorGirlHandler) HandleHangarExpansion(uid int32, req *pb.HangarExpansionReq) *pb.HangarExpansionRsp {
	current := h.store.AgBagSize(uid)
	if req == nil || req.Times <= 0 {
		return &pb.HangarExpansionRsp{ErrorCode: int32(pb.Err_ParamError), Size: current}
	}
	cfg := config.GetConfigManager()
	maximumRow, hasMaximum := cfg.GetSystemConfig(agBagMaximumSystemID)
	stepRow, hasStep := cfg.GetSystemConfig(agBagStepSystemID)
	costRow, hasCost := cfg.GetSystemConfig(agBagCostSystemID)
	if !hasMaximum || !hasStep || !hasCost || maximumRow == nil || stepRow == nil || costRow == nil {
		return &pb.HangarExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: current}
	}
	maximum, step, costID := maximumRow.Data1Int(), stepRow.Data1Int(), costRow.Data1Int()
	if maximum <= 0 || step <= 0 || costID <= 0 {
		return &pb.HangarExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: current}
	}
	growth, err := config.GetAGGrowth()
	if err != nil {
		return &pb.HangarExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: current}
	}
	costs, ok := workshopCostList(growth, costID, req.Times)
	if !ok {
		return &pb.HangarExpansionRsp{ErrorCode: int32(pb.Err_EquipTableNull), Size: current}
	}
	failure, size := h.store.CommitAgBagExpansion(uid, req.Times, step, maximum, costs)
	return &pb.HangarExpansionRsp{ErrorCode: workshopError(failure), Size: size}
}

// ============================================================================
// CmdID 4016 战姬出售/分解（ArmorGirlSale）。规则依据见 storage/ag_first_store.go
// 顶部注释：请求里的 agId 是实例 id（ArmorGirl.GUID）；返还 = 该战姬
// ArmorgirlData_Xls.rewards 指向的 ItemcostData 行全部条目（样本 10000001 ->
// 66300204 = 1001 金币 ×300 + 1022 ×1），逐只累加；客户端成功后
// LocalDelete(msg.saleArmorGirl) 并展示 msg.reward（DataManager.lua:2115-2126）。
// ============================================================================

// HandleArmorGirlSale (MsgID: 4016) —— 战姬出售/分解：校验归属 → 依配表算返还 →
// 单锁内删实例 + 发奖 + 落盘 → 回包携带真实删除 id 与返还列表。
func (h *ArmorGirlHandler) HandleArmorGirlSale(uid int32, req *pb.ArmorGirlSaleReq) (*pb.ArmorGirlSaleRsp, *HandlerSync) {
	if req == nil || len(req.AGIDs) == 0 {
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGNull}, nil
	}
	growth, err := config.GetAGGrowth()
	if err != nil {
		log.Printf("[4016] load AG growth config failed: %v", err)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGSys}, nil
	}
	counts := make(map[int32]int32, 2)
	order := make([]int32, 0, 2)
	seen := make(map[int32]bool, len(req.AGIDs))
	for _, id := range req.AGIDs {
		if id <= 0 || seen[id] {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGNull}, nil
		}
		seen[id] = true
		ag, ok := h.store.FindPlayerArmorGirl(uid, id)
		if !ok || ag == nil {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGNull}, nil
		}
		// 锁定、穿戴装备、驻留母舰房间或处于远征派遣中的战姬不可退役
		// （与客户端 UIAGSaleCtrl / AGDataManager.CheckStrongMaterialAvailable 及 4001/4015/4036/4029 同口径）。
		if ag.IsLock {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGLocked}, nil
		}
		if len(h.store.WornEquipIDs(uid, id)) > 0 {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGLackMaterial}, nil
		}
		if h.store.ArmorGirlHomeRoomID(uid, id) > 0 {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGInRoom}, nil
		}
		if h.store.IsArmorGirlInActiveExpedition(uid, id) {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGInExpedition}, nil
		}
		if h.store.IsArmorGirlInPVPDefend(uid, id) {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGLackMaterial}, nil
		}
		meta, ok := growth.Meta(ag.TableID)
		if !ok || meta == nil || meta.Rewards <= 0 {
			log.Printf("[4016] ArmorgirlData %d missing rewards", ag.TableID)
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGSys}, nil
		}
		cost, ok := growth.ItemCost(meta.Rewards)
		if !ok || cost == nil {
			log.Printf("[4016] ItemcostData %d missing (rewards of ArmorgirlData %d)", meta.Rewards, ag.TableID)
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGSys}, nil
		}
		entries := make([]config.ItemCostEntry, 0, len(cost.MoneyCost)+len(cost.ItemCost))
		entries = append(entries, cost.MoneyCost...)
		entries = append(entries, cost.ItemCost...)
		if len(entries) == 0 {
			return &pb.ArmorGirlSaleRsp{ErrorCode: errAGSys}, nil
		}
		for _, e := range entries {
			if e.ItemID <= 0 || e.CostNum <= 0 {
				continue
			}
			if _, exists := counts[e.ItemID]; !exists {
				order = append(order, e.ItemID)
			}
			counts[e.ItemID] += e.CostNum
		}
	}
	if len(order) == 0 {
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGSys}, nil
	}
	rewards := make([]*pb.Reward, 0, len(order))
	for _, defID := range order {
		rewards = append(rewards, newAGSaleReward(defID, counts[defID]))
	}
	snap := takeSyncSnapshot(h.store, uid)
	failure, deleted := h.store.CommitArmorGirlSale(uid, req.AGIDs, rewards)
	switch failure {
	case storage.ArmorGirlSaleMissing, storage.ArmorGirlSaleInvalid:
		log.Printf("[4016] commit failed uid=%d ags=%v failure=%d", uid, req.AGIDs, failure)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGNull}, nil
	case storage.ArmorGirlSaleLocked:
		log.Printf("[4016] blocked locked sale uid=%d ags=%v", uid, req.AGIDs)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGLocked}, nil
	case storage.ArmorGirlSaleHasEquip:
		log.Printf("[4016] blocked equipped sale uid=%d ags=%v", uid, req.AGIDs)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGLackMaterial}, nil
	case storage.ArmorGirlSaleInHome:
		log.Printf("[4016] blocked in-home sale uid=%d ags=%v", uid, req.AGIDs)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGInRoom}, nil
	case storage.ArmorGirlSaleInExpedition:
		log.Printf("[4016] blocked in-expedition sale uid=%d ags=%v", uid, req.AGIDs)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGInExpedition}, nil
	case storage.ArmorGirlSaleInPVP:
		log.Printf("[4016] blocked in-pvp-defend sale uid=%d ags=%v", uid, req.AGIDs)
		return &pb.ArmorGirlSaleRsp{ErrorCode: errAGLackMaterial}, nil
	}
	return &pb.ArmorGirlSaleRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Rewards:   rewards,
		AGIDs:     deleted,
	}, snap.diff(h.store, uid)
}

// newAGSaleReward 组装一条 4016 返还（Type=2 与既有 handler 的道具奖励口径一致）。
func newAGSaleReward(defID, count int32) *pb.Reward {
	typ := int32(2)
	return &pb.Reward{DefId: &defID, Count: &count, Type: &typ}
}

// ============================================================================
// CmdID 4026 战姬换时装（ArmorGirlChangeFashion）。
//
// 协议（pb/ag_ext_manual.go:187-283 手写编解码）：
//   req  ArmorGirlChangeFashion     { armorGirlId(实例 GUID), fashionId(ShowagData 主键) }
//   rsp  ArmorGirlChangeFashion_S2C { errorCode, armorGirl(ARMORGIRLINFO 完整对象) }
//
// 校验顺序（任一失败零改动）：实例归属 -> fashionId 归零则回落配表默认 showAG ->
// ShowagData 存在性 -> 同战姬归属（fashionId/10 == TableID）。成功后单锁定稿并落盘，
// 回包携带换装后的完整 ARMORGIRLINFO（fashionId 字段 23）供客户端整对象替换。
// ============================================================================

// errAGFashionNotExist 是 ShowagData 无此 id（含跨战姬时装）的拒绝码（4022）。
var errAGFashionNotExist = int32(pb.ErrorEnum_ErrorEnum_FashionNotExist)

// HandleArmorGirlChangeFashion (MsgID: 4026) —— 战姬换时装。
func (h *ArmorGirlHandler) HandleArmorGirlChangeFashion(uid int32, req *pb.ArmorGirlChangeFashionReq) *pb.ArmorGirlChangeFashionRsp {
	if req == nil || req.ArmorGirlID <= 0 {
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	ag, ok := h.store.FindPlayerArmorGirl(uid, req.ArmorGirlID)
	if !ok || ag == nil {
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: errAGNull}
	}
	fashionID, failCode := resolveArmorGirlFashionID(ag.TableID, req.FashionID)
	if failCode != 0 {
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: failCode}
	}
	if !playerOwnsFashion(h.store, uid, ag.TableID, ag.FashionID, fashionID, false) {
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: errAGFashionNotExist}
	}
	updated, failure := h.store.SetArmorGirlFashion(uid, ag.GUID, fashionID, h.store.NextArmorGirlUpdateTime())
	switch failure {
	case storage.ArmorGirlFashionMissing:
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: errAGNull}
	case storage.ArmorGirlFashionInvalid:
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	info := h.buildInfo(uid, updated)
	if info == nil {
		return &pb.ArmorGirlChangeFashionRsp{ErrorCode: errAGSys}
	}
	return &pb.ArmorGirlChangeFashionRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		ArmorGirl: info,
	}
}

// resolveArmorGirlFashionID 依配表把请求的 fashionId 归一成可穿戴时装 id：
//   - 0 表示「换回默认时装」，取 ArmorgirlData.showAG（兜底 FashionData_Xls defaultMark==1）；
//   - 必须存在于 ShowagData_Xls 或 FashionData_Xls（禁止虚拟 id 写进存档）；
//   - 归属须匹配该战姬（支持 FashionData_Xls.agBelonging、showAgConnect 关联形态如 101000161、
//     defaultMark==1 如 100400411，以及 10010001/10010042/10010046 剧情变体的 showAG 归属）。
//
// 返回 (fashionID, 0) 表示通过；否则 (0, 错误码)。
func resolveArmorGirlFashionID(tableID, reqFashionID int32) (int32, int32) {
	cfg := config.GetConfigManager()
	if cfg == nil || tableID <= 0 {
		return 0, errAGSys
	}
	fashionID := reqFashionID
	if fashionID == 0 {
		if meta, ok := cfg.GetArmorGirl(tableID); ok && meta != nil && meta.ShowAG > 0 {
			fashionID = meta.ShowAG
		} else if defID, dok := config.DefaultFashionID(tableID); dok && defID > 0 {
			fashionID = defID
		} else {
			return 0, errAGSys
		}
	}
	_, hasFashion := config.GetFashionData(fashionID)
	if !cfg.HasShowAG(fashionID) && !hasFashion {
		return 0, errAGFashionNotExist
	}

	fashionOwner, hasOwner := config.FashionBelongingOrConnect(fashionID)
	if !hasOwner || fashionOwner <= 0 {
		fashionOwner = fashionID / 10
	}
	if fashionOwner == tableID {
		return fashionID, 0
	}
	// 剧情/变体战姬（如 10010001 -> showAG=100000010 / 10010046 -> showAG=101000460）与正主共用 agBelonging 皮肤桶。
	if meta, ok := cfg.GetArmorGirl(tableID); ok && meta != nil && meta.ShowAG > 0 {
		baseOwner, ok2 := config.FashionBelongingOrConnect(meta.ShowAG)
		if !ok2 || baseOwner <= 0 {
			baseOwner = meta.ShowAG / 10
		}
		if baseOwner > 0 && fashionOwner == baseOwner {
			return fashionID, 0
		}
	}
	return 0, errAGFashionNotExist
}

// playerOwnsFashion 判定玩家是否有权穿戴或展示 targetFashionID：
//  1. 实例或展示组当前正穿着它（老存档零破坏兼容）；
//  2. 目标战姬（或剧情变体的正主）配表默认皮肤 showAG / DefaultMark==1，或支援战姬 showAG；
//  3. 玩家已解锁时装列表 OwnFashions 含有该时装或其规范 ID；
//  4. 当 allowAnyOwnedAGWear=true（10113 看板）且玩家名下任一已拥有战姬实例正穿着它（老存档兼容）。
func playerOwnsFashion(store *storage.Store, uid, agTableID, curFashionID, targetFashionID int32, allowAnyOwnedAGWear bool) bool {
	if targetFashionID <= 0 {
		return false
	}
	canonID := config.CanonicalFashionID(targetFashionID)
	matchesFashion := func(fid int32) bool {
		if fid <= 0 {
			return false
		}
		if fid == targetFashionID || (canonID > 0 && fid == canonID) {
			return true
		}
		return canonID > 0 && config.CanonicalFashionID(fid) == canonID
	}
	if matchesFashion(curFashionID) {
		return true
	}

	cfg := config.GetConfigManager()
	baseOwner := int32(0)
	if cfg != nil && agTableID > 0 {
		if meta, ok := cfg.GetArmorGirl(agTableID); ok && meta != nil {
			if matchesFashion(meta.ShowAG) {
				return true
			}
			if meta.ShowAG > 0 {
				if bo, ok2 := config.ResolveFashionOwner(meta.ShowAG); ok2 && bo > 0 && bo != agTableID {
					baseOwner = bo
					if baseMeta, ok3 := cfg.GetArmorGirl(baseOwner); ok3 && baseMeta != nil && matchesFashion(baseMeta.ShowAG) {
						return true
					}
				}
			}
		}
		if sup, ok := cfg.GetSupportAG(agTableID); ok && sup != nil && matchesFashion(sup.ShowAG) {
			return true
		}
	}
	if fd, ok := config.GetFashionData(canonID); ok && fd != nil && fd.DefaultMark == 1 {
		owner, hasOwner := config.ResolveFashionOwner(canonID)
		if hasOwner && (owner == agTableID || (baseOwner > 0 && owner == baseOwner)) {
			return true
		}
	}
	if store == nil || uid <= 0 {
		return false
	}
	ownedFashions, _, _, _, _, ok := store.PlayerProfileUnlockSnapshot(uid)
	if ok {
		for _, fid := range ownedFashions {
			if matchesFashion(fid) {
				return true
			}
		}
	}
	if allowAnyOwnedAGWear {
		for _, ag := range store.GetPlayerArmorGirls(uid) {
			if ag != nil && matchesFashion(ag.FashionID) {
				return true
			}
		}
	}
	return false
}

// ============================================================================
// CmdID 4029 ArmorGirlReturn（战姬重置）handler。
//
// 契约依据（已核实）：
//   - I18nData_Xls_1.lua:11158 ag_reset_tip：星阶回退至原始星阶 / 等级回退至 1 级 /
//     数据链等级清零 / 技能等级清零 / 并获得返还（科技等级在本仓库无存储，恒为 0）。
//   - 拒绝四连 UIAGInfo_InfoTabCtrl.lua:742-770：锁定 / 穿戴装备 / 主界面展示组 / 编队。
//   - 两段式 confirm：0 = 预览（零改档）、1 = 执行（UIAGInfo_InfoTabCtrl.lua:770、
//     UIAGInfoCtrl.lua:1258-1260）。回包消费 UIAGInfoCtrl.lua:1136：confirm==1 走
//     SetReturnedAgId + 刷新，否则用 returnedArmorGirls 与 rewards 打开预览面板。
//   - 协议 ArmorGirlAndEquip.proto:296-306：rsp{errorCode, returnedArmorGirls, rewards, confirm}。
//
// 返还口径（全部由"现存状态 + 配表"闭式反推，不写死样本）：
//   - 等级经验：Σ_{lv=1..Level-1} AGGrowth.LevelExp(rare, lv)，按经验猫球 bigExp 折算成
//     猫球实例（挑选策略见 catBallReturnMaterial；服务端兼容补偿，非精确官方返还，
//     历史投喂组成未记账，按份数向上取整可能多补）；
//   - 金币：AGGrowth.GoldCostForRare(rare) × (Level-1)（服务端兼容估算，非精确官方返还，
//     历史投喂组成未记账）；该式不是可证下界，也不属于「每星最低 1 份 / Rank 代表实例」
//     那类下界裁定；
//   - 技能：4004 每次升级消耗 UpgradeCost[当前等级-1] 指定的升级素材各 1 件，4029 按此件数
//     返还；4027 的重置费用另按 ItemcostData.itemCost 逐项 costnum 聚合，两者口径不同；
//   - 数据链：4015 规则「每条素材贡献 rank+1，且素材 rank 必须为 0」=> 消耗素材数 == Rank，
//     以同 tableId 的合法新实例返还（服务端兼容策略，不冒称官方历史还原）；
//   - 升星狗粮：AgstarData_Xls 无消耗列、4036 每阶狗粮数由客户端 usedId 决定且服务端不落账，
//     无法反推——本接口如实不返还该维度（见 storage 注释与交付说明），不虚构数量。
// ============================================================================

// agInt32 返回 int32 指针（pb.Reward 的 required 字段需要非 nil）。
func agInt32(v int32) *int32 { return &v }

// HandleArmorGirlReturn (MsgID: 4029) —— 战姬重置（两段式）。
func (h *ArmorGirlHandler) HandleArmorGirlReturn(uid int32, req *pb.ArmorGirlReturnReq) *pb.ArmorGirlReturnRsp {
	rsp, _ := h.handleArmorGirlReturn(uid, req)
	return rsp
}

// HandleArmorGirlReturnWithSync 是 4029 的双通道增量同步版本：
// 成功执行（confirm=1）时返回 10011 所需货币/道具增量与变动战姬快照（含被重置战姬与新建实例）。
func (h *ArmorGirlHandler) HandleArmorGirlReturnWithSync(uid int32, req *pb.ArmorGirlReturnReq) (*pb.ArmorGirlReturnRsp, *HandlerSync, []*pb.ArmorGirlInfo) {
	snap := takeSyncSnapshot(h.store, uid)
	rsp, resetInfo := h.handleArmorGirlReturn(uid, req)
	if rsp == nil || rsp.ErrorCode != int32(pb.ErrorEnum_ErrorEnum_Success) || req == nil || req.Confirm != 1 {
		return rsp, nil, nil
	}
	changedAGs := make([]*pb.ArmorGirlInfo, 0, 1+len(rsp.ReturnedArmorGirls))
	if resetInfo != nil {
		changedAGs = append(changedAGs, resetInfo)
	}
	for _, info := range rsp.ReturnedArmorGirls {
		if info != nil {
			changedAGs = append(changedAGs, info)
		}
	}
	return rsp, snap.diff(h.store, uid), changedAGs
}

func (h *ArmorGirlHandler) handleArmorGirlReturn(uid int32, req *pb.ArmorGirlReturnReq) (*pb.ArmorGirlReturnRsp, *pb.ArmorGirlInfo) {
	if req == nil || req.ArmorGirlID == 0 {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGNull}, nil
	}
	target, ok := h.store.FindPlayerArmorGirl(uid, req.ArmorGirlID)
	if !ok || target == nil {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGNull}, nil
	}
	// 门控与客户端同源（UIAGInfo_InfoTabCtrl.lua:742-770）：任一命中即拒绝，零改档。
	if target.IsLock {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGLocked}, nil
	}
	if len(h.store.WornEquipIDs(uid, target.GUID)) > 0 {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGLackMaterial}, nil
	}
	if h.store.AGInShowGroup(uid, target.GUID) {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGLackMaterial}, nil
	}
	if h.store.AGInFormation(uid, target.GUID) {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGLackMaterial}, nil
	}
	if h.store.IsArmorGirlInPVPDefend(uid, target.GUID) {
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGLackMaterial}, nil
	}

	// 检查是否存在限时特例重置活动（AgresetData_Xls），仅在活动有效期内生效。
	if arCfg, hasResetEvent := config.GetAgResetConfig(target.TableID); hasResetEvent {
		nowUnix := time.Now().Unix()
		if nowUnix >= arCfg.StartTime && nowUnix <= arCfg.EndTime {
			log.Printf("[4029] uid=%d ag=%d 命中限时重置活动 id=%d", uid, target.GUID, arCfg.ID)
		}
	}
	plan, rewards, restores, code := h.planArmorGirlReset(uid, target)
	if code != 0 {
		return &pb.ArmorGirlReturnRsp{ErrorCode: code}, nil
	}

	if req.Confirm != 1 {
		// 预览：零改档；returnedArmorGirls 仅作展示占位（Id=0，尚未创建）。
		previews := make([]*pb.ArmorGirlInfo, 0, len(restores))
		for _, base := range restores {
			if info := h.buildInfo(uid, base); info != nil {
				previews = append(previews, info)
			}
		}
		return &pb.ArmorGirlReturnRsp{
			ErrorCode:          int32(pb.ErrorEnum_ErrorEnum_Success),
			Rewards:            rewards,
			ReturnedArmorGirls: previews,
			Confirm:            0,
		}, nil
	}

	res, resetAG, created := h.store.CommitArmorGirlReset(uid, target.GUID, plan)
	switch res {
	case storage.ArmorGirlResetBlocked:
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGLocked}, nil
	case storage.ArmorGirlResetMissing:
		return &pb.ArmorGirlReturnRsp{ErrorCode: errAGNull}, nil
	}
	infos := make([]*pb.ArmorGirlInfo, 0, len(created))
	for _, ag := range created {
		if info := h.buildInfo(uid, ag); info != nil {
			infos = append(infos, info)
		}
	}
	var resetInfo *pb.ArmorGirlInfo
	if resetAG != nil {
		if info, ok := h.store.ArmorGirlInfoByGUID(uid, resetAG.GUID); ok && info != nil {
			resetInfo = info
		} else {
			resetInfo = h.buildInfo(uid, resetAG)
		}
	}
	log.Printf("[4029] uid=%d ag=%d 重置完成：返还技能/素材实例=%d 金币=%d", uid, target.GUID, len(infos), plan.Gold)
	return &pb.ArmorGirlReturnRsp{
		ErrorCode:          int32(pb.ErrorEnum_ErrorEnum_Success),
		Rewards:            rewards,
		ReturnedArmorGirls: infos,
		Confirm:            1,
	}, resetInfo
}

// sysCfgRankResetCost / itemCoinDiamond 是 4028 消耗配置入口：
// SystemconfigData_Xls[99900150].data2 按稀有度给 ItemcostData_Xls 行 id，
// 该行 moneyCost[0] 才是真正扣除项（rare=3 -> 66206023 -> {1002 钻石, 200}）。
const (
	sysCfgRankResetCost int32 = 99900150
	itemCoinDiamond     int32 = 1002
)

// rankResetCost 返回 4028 的重置消耗（目前配表只给钻石 1002）。
func rankResetCost(rare int32) (int32, int64, bool) {
	cfgMgr := config.GetConfigManager()
	sc, ok := cfgMgr.GetSystemConfig(sysCfgRankResetCost)
	if !ok || sc == nil {
		return 0, 0, false
	}
	arr := sc.Data2Ints()
	if rare < 1 || int(rare) > len(arr) || arr[rare-1] <= 0 {
		return 0, 0, false
	}
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return 0, 0, false
	}
	cost, ok := g.ItemCost(arr[rare-1])
	if !ok || cost == nil {
		return 0, 0, false
	}
	for _, m := range cost.MoneyCost {
		if m.ItemID == itemCoinDiamond && m.CostNum > 0 {
			return m.ItemID, int64(m.CostNum), true
		}
	}
	return 0, 0, false
}

// HandleArmorGirlRankReturn (MsgID: 4028) —— 数据链（Rank）重置与返还。
//
// 客户端语义（UIAGRankUpgradeCtrl.lua）：rank==0 本地拦截（rank_reset_tip_2）；
// 首次点击发 confirm=0 拿预览与消耗，确认框再发 confirm=1（:232-234 / :279）。
// 返还依据：4015 每次升 Rank 消耗 1 只同 tableId、rank==0 的素材实例
// （growth.go:226 拒绝 mat.Rank>0，一条素材 rank+1），故按 Rank 份同 tableId
// 代表实例返还；原始 GUID 与历史额外投入不可恢复（删除后不复用、无账本）。
func (h *ArmorGirlHandler) HandleArmorGirlRankReturn(uid int32, req *pb.ArmorGirlRankReturnReq) *pb.ArmorGirlRankReturnRsp {
	if req == nil || req.ArmorGirlID == 0 {
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGNull}
	}
	target, ok := h.store.FindPlayerArmorGirl(uid, req.ArmorGirlID)
	if !ok || target == nil {
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGNull}
	}
	if target.Rank <= 0 {
		if req.Confirm == 1 {
			return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGLackMaterial}
		}
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success)}
	}
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGSys}
	}
	meta, ok := g.Meta(target.TableID)
	if !ok || meta == nil {
		log.Printf("[4028] 缺 ArmorgirlData 行 tableID=%d", target.TableID)
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGSys}
	}
	_, diamond, ok := rankResetCost(meta.Rare)
	if !ok {
		log.Printf("[4028] 重置消耗配置缺失 rare=%d (Systemconfig %d / Itemcost)", meta.Rare, sysCfgRankResetCost)
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGSys}
	}
	maxExp, hasExp := g.LevelExp(meta.Rare, 1)
	if !hasExp || maxExp <= 0 {
		maxExp = 100
	}
	nowStr := h.store.NextArmorGirlUpdateTime()
	now := time.Now().Unix()
	items := make([]*pb.RankReturnArmorGirl, 0, target.Rank)
	restores := make([]*model.ArmorGirl, 0, target.Rank)
	for i := int32(0); i < target.Rank; i++ {
		restores = append(restores, &model.ArmorGirl{
			PlayerUID:  uid,
			TableID:    target.TableID,
			Star:       1,
			Level:      1,
			MaxExp:     maxExp,
			Rank:       0,
			GetTime:    now,
			UpdateTime: nowStr,
			Equips:     []int32{0, 0, 0, 0, 0, 0},
		})
		items = append(items, &pb.RankReturnArmorGirl{Type: 1, ArmorGirlTableID: target.TableID})
	}
	if req.Confirm != 1 {
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success), ReturnedArmorGirls: items}
	}
	oldRank := target.Rank
	res, ag, made := h.store.CommitArmorGirlRankReset(uid, target.GUID, int32(diamond), nowStr, restores)
	switch res {
	case storage.ArmorGirlRankResetOK:
	case storage.ArmorGirlRankResetMissing:
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGNull}
	case storage.ArmorGirlRankResetNoRank, storage.ArmorGirlRankResetNoDiamond:
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGLackMaterial}
	default:
		return &pb.ArmorGirlRankReturnRsp{ErrorCode: errAGSys}
	}
	if oldRank > 0 {
		if healed := h.store.RestoreArmorGirlRankSkills(uid, target.GUID, oldRank, h.store.NextArmorGirlUpdateTime()); healed != nil {
			ag = healed
		}
	}
	for i := range items {
		if i < len(made) {
			items[i].ArmorGirlInfo = h.buildInfo(uid, made[i])
		}
	}
	log.Printf("[4028] uid=%d ag=%d 数据链重置完成：返还素材=%d 钻石=%d", uid, target.GUID, len(made), diamond)
	return &pb.ArmorGirlRankReturnRsp{
		ErrorCode:          int32(pb.ErrorEnum_ErrorEnum_Success),
		ArmorGirl:          h.buildInfo(uid, ag),
		ReturnedArmorGirls: items,
	}
}

// HandleArmorGirlRankReturnWithSync 是 4028 的双通道增量同步版本：
// 成功执行（confirm=1）时返回 10011 所需货币增量与变动战姬快照（含目标战姬与新建实例）。
func (h *ArmorGirlHandler) HandleArmorGirlRankReturnWithSync(uid int32, req *pb.ArmorGirlRankReturnReq) (*pb.ArmorGirlRankReturnRsp, *HandlerSync, []*pb.ArmorGirlInfo) {
	snap := takeSyncSnapshot(h.store, uid)
	rsp := h.HandleArmorGirlRankReturn(uid, req)
	if rsp == nil || rsp.ErrorCode != int32(pb.ErrorEnum_ErrorEnum_Success) || req == nil || req.Confirm != 1 {
		return rsp, nil, nil
	}
	changedAGs := make([]*pb.ArmorGirlInfo, 0, 1+len(rsp.ReturnedArmorGirls))
	if rsp.ArmorGirl != nil {
		changedAGs = append(changedAGs, rsp.ArmorGirl)
	}
	for _, it := range rsp.ReturnedArmorGirls {
		if it != nil && it.ArmorGirlInfo != nil {
			changedAGs = append(changedAGs, it.ArmorGirlInfo)
		}
	}
	return rsp, snap.diff(h.store, uid), changedAGs
}

// sysCfgSkillReset 是 4027 的次数规则入口：SystemconfigData_Xls[99900181].data2 =
// [上限次数, 恢复小时, 每次恢复点数]，与客户端 UISkillUpgradeCtrl.GetResetCDText(:371-401)
// 同源，不用固定常量替代配置。
const sysCfgSkillReset int32 = 99900181

// skillResetRules 读取 4027 的次数规则：返回上限次数与恢复周期（秒）。
func skillResetRules() (int32, int32, bool) {
	sc, ok := config.GetConfigManager().GetSystemConfig(sysCfgSkillReset)
	if !ok || sc == nil {
		return 0, 0, false
	}
	arr := sc.Data2Ints()
	if len(arr) < 2 || arr[0] <= 0 || arr[1] <= 0 {
		return 0, 0, false
	}
	return arr[0], arr[1] * 3600, true
}

// skillResetReturnsAndCosts 依客户端 AGDataManager.lua:1209-1236 的口径聚合 4027 的
// 返还与费用（纯计算，零改档）：
//   - 技能 2..curLv 每级消耗 SkilloverviewData.upgradeCost[i] 指出的道具；
//   - 该道具在 ItemcostData.itemCost 中的每个组成项按真实 costnum 累加（不是每级固定 1 个）；
//   - 只有出现在 SkillintensifyreturnData（键=returnItemId）里的材料才返还；
//   - 费用 = Σ 返还数量 × ItemcostData(costItemId).moneyCost 的各组成项。
func skillResetReturnsAndCosts(g *config.AGGrowth, ov *config.SkillOverviewConfig, curLv int32) ([]*pb.Reward, []*pb.Reward, bool) {
	if g == nil || ov == nil || curLv <= 1 || int(curLv)-1 > len(ov.UpgradeCost) {
		return nil, nil, false
	}
	material := map[int32]int64{}
	for lv := int32(2); lv <= curLv; lv++ {
		itemID := ov.UpgradeCost[lv-2]
		if itemID <= 0 {
			continue
		}
		row, ok := g.ItemCost(itemID)
		if !ok || row == nil || len(row.ItemCost) == 0 {
			continue
		}
		for _, e := range row.ItemCost {
			if e.ItemID > 0 && e.CostNum > 0 {
				material[e.ItemID] += int64(e.CostNum)
			}
		}
	}
	keys := make([]int32, 0, len(material))
	for id := range material {
		keys = append(keys, id)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	returns := make([]*pb.Reward, 0, len(keys))
	fees := map[int32]int64{}
	for _, itemID := range keys {
		row, ok := g.SkillIntensifyReturn(itemID)
		if !ok || row == nil {
			continue
		}
		retID := row.ReturnItemID
		if retID <= 0 {
			retID = itemID
		}
		cnt := material[itemID]
		returns = append(returns, &pb.Reward{DefId: agInt32(retID), Count: agInt32(int32(cnt))})
		if costRow, ok := g.ItemCost(row.CostItemID); ok && costRow != nil {
			for _, m := range costRow.MoneyCost {
				if m.ItemID > 0 && m.CostNum > 0 {
					fees[m.ItemID] += int64(m.CostNum) * cnt
				}
			}
		}
	}
	if len(returns) == 0 {
		return nil, nil, false
	}
	feeIDs := make([]int32, 0, len(fees))
	for id := range fees {
		feeIDs = append(feeIDs, id)
	}
	for i := 1; i < len(feeIDs); i++ {
		for j := i; j > 0 && feeIDs[j] < feeIDs[j-1]; j-- {
			feeIDs[j], feeIDs[j-1] = feeIDs[j-1], feeIDs[j]
		}
	}
	costs := make([]*pb.Reward, 0, len(feeIDs))
	for _, id := range feeIDs {
		costs = append(costs, &pb.Reward{DefId: agInt32(id), Count: agInt32(int32(fees[id]))})
	}
	return returns, costs, true
}

// HandleArmorGirlSkillReset (MsgID: 4027) —— 技能重置与材料返还。
//
// 客户端 UISkillUpgradeCtrl.lua:117-125 成功后消费 armorGirl 与 armorGirlRepository
// （reward/cost 仅展示）；本协议无 confirm，一次请求即真实执行。
// 次数上限/恢复周期取 Systemconfig 99900181；等级快照 curLv 参与聚合后传给同锁提交，
// 提交内复核等级未变、次数与费用后一次性扣费 + 回退技能 + 发返还 + 写次数记录。
func (h *ArmorGirlHandler) HandleArmorGirlSkillReset(uid int32, req *pb.ArmorGirlSkillIntensifyReturnReq) *pb.ArmorGirlSkillIntensifyReturnRsp {
	if req == nil || req.ArmorGirlID == 0 || req.SkillID == 0 {
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGNull}
	}
	target, ok := h.store.FindPlayerArmorGirl(uid, req.ArmorGirlID)
	if !ok || target == nil {
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGNull}
	}
	curLv := int32(0)
	for _, sk := range target.Skills {
		if sk != nil && sk.ID == req.SkillID {
			curLv = sk.Level
			break
		}
	}
	if curLv == 0 {
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGNull}
	}
	if curLv <= 1 {
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGLackMaterial}
	}
	ov, ok := config.GetConfigManager().GetSkillOverview(req.SkillID)
	if !ok || ov == nil {
		log.Printf("[4027] 缺 SkilloverviewData 行 skillID=%d", req.SkillID)
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGSys}
	}
	maxUses, cooldown, ok := skillResetRules()
	if !ok {
		log.Printf("[4027] 次数规则缺失 Systemconfig %d", sysCfgSkillReset)
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGSys}
	}
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGSys}
	}
	returns, costs, ok := skillResetReturnsAndCosts(g, ov, curLv)
	if !ok {
		log.Printf("[4027] 返还/费用配置不完整 skillID=%d level=%d", req.SkillID, curLv)
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGSys}
	}
	now := time.Now().Unix()
	updateTime := h.store.NextArmorGirlUpdateTime()
	res, snap, times, _ := h.store.CommitArmorGirlSkillReset(uid, target.GUID, req.SkillID, curLv, now, cooldown, maxUses, updateTime, returns, costs)
	switch res {
	case storage.ArmorGirlSkillResetOK:
	case storage.ArmorGirlSkillResetMissing, storage.ArmorGirlSkillResetNoSkill:
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGNull}
	case storage.ArmorGirlSkillResetNoLevel, storage.ArmorGirlSkillResetLevelMismatch,
		storage.ArmorGirlSkillResetNoRefresh, storage.ArmorGirlSkillResetLackCost:
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGLackMaterial}
	default:
		return &pb.ArmorGirlSkillIntensifyReturnRsp{ErrorCode: errAGSys}
	}
	log.Printf("[4027] uid=%d ag=%d 技能 %d 重置完成：lv=%d->1 返还=%d 费用项=%d 次数上限=%d 周期=%ds",
		uid, target.GUID, req.SkillID, curLv, len(returns), len(costs), maxUses, cooldown)
	return &pb.ArmorGirlSkillIntensifyReturnRsp{
		ErrorCode:           int32(pb.ErrorEnum_ErrorEnum_Success),
		ArmorGirl:           h.buildInfo(uid, snap),
		Reward:              returns,
		Cost:                costs,
		ArmorGirlRepository: &pb.ArmorGirlRepository{SkillRefreshTimes: times},
	}
}

// HandleArmorGirlSkillResetWithSync 是 4027 的双通道增量同步版本：
// 成功时返回 10011 所需货币（如钻石）与返还道具全量差分。
func (h *ArmorGirlHandler) HandleArmorGirlSkillResetWithSync(uid int32, req *pb.ArmorGirlSkillIntensifyReturnReq) (*pb.ArmorGirlSkillIntensifyReturnRsp, *HandlerSync) {
	snap := takeSyncSnapshot(h.store, uid)
	rsp := h.HandleArmorGirlSkillReset(uid, req)
	if rsp == nil || rsp.ErrorCode != int32(pb.ErrorEnum_ErrorEnum_Success) {
		return rsp, nil
	}
	return rsp, snap.diff(h.store, uid)
}

// catBallIDFirst / catBallIDLast 是 ArmorgirlData_Xls 中经验猫球（expType==2）的连续
// id 区间；具体 (element, rare) -> id 的对应关系一律从配表读取，不按算式猜。
const (
	catBallIDFirst int32 = 10080001
	catBallIDLast  int32 = 10080012
)

// catBallReturnMaterial 为 4029 的经验素材返还挑选真实经验猫球实例。
//
// 兼容策略（服务端选择，非官方消耗还原）：合法候选 = ArmorgirlData 中 expType==2、
// rare <= 目标 rare、且 element 与目标相同或为无属性(0) 的猫球；候选内按真实
// AgupconfData.BigExp 取最大，平局按 tableID 升序取最小。同属性只是候选来源之一，
// 代码不优先同属性，也不声称这是官方投放口径或可证下界。
// 单位经验取选中猫球 rare 档的 bigExp（4001 对 expType!=1 用 bigExp，
// 见 server/game/ag_level.go:86-89），不因 exp==0 跳过。
//
// 口径声明：份数 = ceil(Σ LevelExp(rare,1..Level-1) / 单只猫球经验)，属
// 「兼容估算 / 服务端兼容补偿，非精确官方返还，历史投喂组成未记账」，向上取整可能多补；
// 这不是可证下界——下界裁定只适用于「每星最低 1 份」与「Rank 代表实例」。
func catBallReturnMaterial(g *config.AGGrowth, element, rare int32) (int32, int32, bool) {
	if g == nil {
		return 0, 0, false
	}
	bestID, bestExp := int32(0), int32(0)
	for id := catBallIDFirst; id <= catBallIDLast; id++ {
		m, ok := g.Meta(id)
		if !ok || m == nil || m.ExpType != 2 || m.Rare <= 0 || m.Rare > rare {
			continue
		}
		if m.Element != element && m.Element != 0 {
			continue
		}
		up, ok := g.UpConf(m.Rare)
		if !ok || up == nil || up.BigExp <= 0 {
			continue
		}
		if up.BigExp > bestExp || (up.BigExp == bestExp && (bestID == 0 || id < bestID)) {
			bestID, bestExp = id, up.BigExp
		}
	}
	if bestID == 0 {
		return 0, 0, false
	}
	return bestID, bestExp, true
}

// planArmorGirlReset 依配表与现存状态生成重置目标与返还（阶段A，纯计算，零改档）。
func (h *ArmorGirlHandler) planArmorGirlReset(uid int32, target *model.ArmorGirl) (*storage.ArmorGirlResetPlan, []*pb.Reward, []*model.ArmorGirl, int32) {
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		log.Printf("[4029] AGGrowth load failed uid=%d: %v", target.PlayerUID, err)
		return nil, nil, nil, errAGSys
	}
	meta, ok := g.Meta(target.TableID)
	if !ok || meta == nil {
		log.Printf("[4029] 缺 ArmorgirlData 行 tableID=%d", target.TableID)
		return nil, nil, nil, errAGSys
	}
	rare := meta.Rare
	// 原始星阶依据（不是把 rare 当 Star 的别名）：
	//   1) ArmorgirlData_Xls.star 是「每星阶的 StarData 行 id 列表」，按 ag.Star-1 取用
	//      （server/game/ag_attr.go:285-286），并非「初始星阶」数值字段；
	//   2) 建实例时星阶来自抽卡档：server/storage/gacha.go:569 'Star: oc.Tier'
	//      （档位映射 r->3 / sr->4 / ur->5，见 server/config/cardpool.go）；
	//   3) 兜底归一 server/storage/armorgirl_star.go:24-33 把 star<1 修正为 1。
	// 因此重置基线取该实例的抽卡档位（稀有度档）。
	baseStar := rare
	if baseStar < 1 {
		baseStar = 1
	}
	if baseStar > armorGirlStarMax {
		baseStar = armorGirlStarMax
	}
	maxExp, ok := g.LevelExp(rare, 1)
	if !ok || maxExp <= 0 {
		return nil, nil, nil, errAGSys
	}
	cfgMgr := config.GetConfigManager()
	now := h.store.NextArmorGirlUpdateTime()

	// newAGInstance 构造一只返还素材实例（与 storage/gacha.go 建实例同口径）。
	newAGInstance := func(tableID, star int32) *model.ArmorGirl {
		inst := &model.ArmorGirl{
			TableID:    tableID,
			Star:       star,
			Level:      1,
			CurExp:     0,
			MaxExp:     maxExp,
			Rank:       0,
			GetTime:    time.Now().Unix(),
			UpdateTime: now,
			Equips:     []int32{0, 0, 0, 0, 0, 0},
		}
		if agCfg, ok := cfgMgr.GetArmorGirl(tableID); ok && agCfg != nil {
			inst.FashionID = agCfg.ShowAG
			for _, sid := range agCfg.SkillInfo {
				inst.Skills = append(inst.Skills, &model.ArmorGirlSkill{ID: sid, Level: 1, UpdateTime: now})
			}
		}
		return inst
	}

	rewards := make([]*pb.Reward, 0, 8)
	restores := make([]*model.ArmorGirl, 0, target.Rank)

	// 等级经验 + 金币返还（4001 的真实消耗）。
	var gold int64
	if target.Level > 1 {
		expSum := int32(0)
		for lv := int32(1); lv < target.Level; lv++ {
			e, ok := g.LevelExp(rare, lv)
			if !ok {
				log.Printf("[4029] 缺 AglevelData rare=%d level=%d", rare, lv)
				return nil, nil, nil, errAGSys
			}
			expSum += e
		}
		// 4001 的经验素材是真实经验猫球实例（expType==2），单位经验取该猫球 rare 档的
		// AgupconfData.bigExp（server/game/ag_level.go:86-89 同口径，exp==0 也走 bigExp）。
		ballID, ballExp, ok := catBallReturnMaterial(g, meta.Element, rare)
		if !ok {
			log.Printf("[4029] 无可用 expType==2 经验猫球 element=%d rare=%d", meta.Element, rare)
			return nil, nil, nil, errAGSys
		}
		// 兼容估算 / 服务端兼容补偿，非精确官方返还：按 Level-1 累计经验 / 单只猫球经验
		// 向上取整，可能多补（不是可证下界）。
		n := (expSum + ballExp - 1) / ballExp
		for i := int32(0); i < n; i++ {
			restores = append(restores, newAGInstance(ballID, baseStar))
		}
		if per, ok := g.GoldCostForRare(rare); ok && per > 0 {
			gold = per * int64(target.Level-1)
		}
	}

	// 战姬科技（AwakeLevel）清零与觉醒替换技能回退：
	// 1) I18nData_Xls_1.lua:11158 ag_reset_tip 明确「科技等级清零，并获得：」；
	// 2) AwakeData_Xls[1..target.AwakeLevel] 仅消耗科技密钥道具（moneyCost 为空），
	//    与 4013 同源调用 resolveItemCost(row.Cost) 返还；
	// 3) main=="skill" 阶段把原技能 ID 替换为 mainNum[1]，重置必须逆序还原为原技能 ID，
	//    与 storage/ag_awake_normalize.go 保持幂等一致。
	skillIDRestore := make(map[int32]int32)
	itemCounts := make(map[int32]int32, len(target.Skills)+int(target.AwakeLevel))
	if target.AwakeLevel > 0 {
		for num := int32(1); num <= target.AwakeLevel; num++ {
			row, ok := awakeRow(target.TableID, num)
			if !ok || row == nil {
				continue
			}
			if items, awakeGold, ok := resolveItemCost(row.Cost); ok {
				gold += awakeGold
				for itemID, n := range items {
					if itemID > 0 && n > 0 {
						itemCounts[itemID] += n
					}
				}
			}
		}
	}
	var weaponVersions map[int32]int32
	if h.store != nil {
		if w, ok := h.store.GetArmorGirlWeapon(uid, target.GUID); ok && w != nil {
			weaponVersions = game.WeaponSkillVersion(target.TableID, w)
		}
	}
	if target.AwakeLevel > 0 || target.Rank > 0 || len(weaponVersions) > 0 {
		rankSteps := config.ReverseSPRankSkillSteps(target.TableID, target.Rank, 0)
		for _, sk := range target.Skills {
			if sk == nil || sk.ID <= 0 {
				continue
			}
			if len(weaponVersions) > 0 {
				if skOv := combat.SkillForOverview(sk.ID, 1); skOv != nil && skOv.SkillPos > 0 {
					if afterOv, isWeaponSlot := weaponVersions[skOv.SkillPos]; isWeaponSlot && afterOv > 0 {
						// 4029 仅重置科技/等级/技能等级，保留已解锁专武：专武槽位技能保持当前专武版本技能。
						if sk.ID != afterOv {
							skillIDRestore[sk.ID] = afterOv
						}
						continue
					}
				}
			}
			curID := sk.ID
			for num := target.AwakeLevel; num >= 1; num-- {
				row, ok := awakeRow(target.TableID, num)
				if !ok || row == nil || row.Main != "skill" || len(row.MainNum) < 2 {
					continue
				}
				from, to := row.MainNum[0], row.MainNum[1]
				if from > 0 && to > 0 && curID == to {
					curID = from
				}
			}
			for _, step := range rankSteps {
				if curID == step[0] {
					curID = step[1]
				}
			}
			if curID != sk.ID {
				skillIDRestore[sk.ID] = curID
			}
		}
	}

	// 技能升级道具返还（t67 / t66 复核方案）：SkilloverviewData.upgradeCost[level-1]
	// 存的是 **ItemcostData 的 id**（6600xxxx），不是道具 id。
	for _, sk := range target.Skills {
		if sk == nil || sk.Level <= 1 {
			continue
		}
		ov, ok := cfgMgr.GetSkillOverview(sk.ID)
		if (!ok || ov == nil || len(ov.UpgradeCost) == 0) && skillIDRestore[sk.ID] > 0 {
			ov, ok = cfgMgr.GetSkillOverview(skillIDRestore[sk.ID])
		}
		if !ok || ov == nil {
			continue
		}
		for lv := int32(1); lv < sk.Level; lv++ {
			idx := int(lv - 1)
			if idx < 0 || idx >= len(ov.UpgradeCost) {
				continue
			}
			costID := ov.UpgradeCost[idx]
			if costID <= 0 {
				continue
			}
			items, _, ok := resolveItemCost(costID)
			if !ok {
				log.Printf("[4029] 技能材料返还缺 ItemcostData costID=%d skill=%d lv=%d，跳过该级", costID, sk.ID, lv)
				continue
			}
			for itemID, n := range items {
				if itemID <= 0 || n <= 0 {
					continue
				}
				itemCounts[itemID] += n
			}
		}
	}
	// 固定顺序：resolveItemCost 返回 map，迭代无序；按道具 id 升序输出，保证同一存档
	// 两次预览的 rewards 顺序一致（客户端按 defId 累加，顺序不影响数值）。
	itemOrder := make([]int32, 0, len(itemCounts))
	for itemID := range itemCounts {
		itemOrder = append(itemOrder, itemID)
	}
	sort.Slice(itemOrder, func(i, j int) bool { return itemOrder[i] < itemOrder[j] })
	for _, id := range itemOrder {
		rewards = append(rewards, &pb.Reward{DefId: agInt32(id), Count: agInt32(itemCounts[id])})
	}

	// 升星素材返还（4036 的真实消耗）：每成功升一星至少消耗 1 只同 tableId、未锁定、
	// 未穿装备的实例（server/handler/growth.go:311-331 要求 UsedIDs 非空并逐个校验
	// 同 tableId / 未锁定 / 无装备；协议未限制单次只数，历史精确只数无法从存档反推）。
	// 故按可证下界「每星 1 只」返还同 tableId 代表实例，既不清空星阶也不凭空多返。
	if target.Star > baseStar {
		for star := baseStar; star < target.Star; star++ {
			restores = append(restores, newAGInstance(target.TableID, baseStar))
		}
	}

	// 数据链素材返还：4015 每条素材 rank+1 且素材 rank==0 => 消耗数 == Rank。
	if target.Rank > 0 {
		for i := int32(0); i < target.Rank; i++ {
			restores = append(restores, newAGInstance(target.TableID, baseStar))
		}
	}

	plan := &storage.ArmorGirlResetPlan{
		Level:          1,
		CurExp:         0,
		MaxExp:         maxExp,
		Star:           baseStar,
		AwakeLevel:     0,
		Rank:           0,
		SkillLevel:     1,
		SkillIDRestore: skillIDRestore,
		UpdateTime:     now,
		Gold:           gold,
		Rewards:        rewards,
		Restores:       restores,
	}
	return plan, rewards, restores, 0
}

// ============================================================================
// CmdID 4033 TechTreeGetReward（科技树星级奖励领取）
//
// 协议：client_dump/protos/ArmorGirlAndEquip.proto:347-355；客户端发送
// RequestCenter.lua:776，回包 DataManager.lua:3441（成功分支不回改本地状态，
// 状态由 4035/4038 的 TechTreeInfo{trees{id,unlockId[]}, receivedRewardId} 回灌）。
//
// 校验/发奖/落盘全部在 storage.CommitTechTreeReward 的单锁内完成：请求树存在且
// rewardId 属于该树 starRewards、星级门槛按玩家真实战姬星级推导、未领、发真实
// rewardnum、记已领并并入 unlockNode、落盘；任一拒绝零改动。
// 本函数只做终态 -> ErrorDefine 映射，回包只带 4033 已核的 rewards 字段。
//
// 接入点：TCP 分发 case（server/network/tcp_server.go）由公共接线任务另行接线，
// 本处不冒充 TCP/实机已闭环；4038 状态通知可直接复用 Player.TechTrees /
// Player.TechTreeReceivedRewardIDs 组装 TechTreeInfo。
// ============================================================================

// HandleTechTreeGetRewardWithSync 处理 4033，并返回成功路径的真实资源增量载荷。
//
// 4033 回包只有 rewards 字段，但 GrantRewardsLocked 实际改动的货币/道具必须经现有
// HandlerSync（10011 PlayerChangeInfo）交给后续接线消费。载荷由 takeSyncSnapshot /
// diff 对比提交前后的存档得出（余额被清零也如实体现）；拒绝路径返回 nil，不产生
// 任何成功同步。TCP 分发由公共接线任务调用本函数并消费 sync，不新增通用框架。
func HandleTechTreeGetRewardWithSync(uid int32, req *pb.TechTreeGetRewardReq) (*pb.TechTreeGetRewardRsp, *HandlerSync) {
	store := storage.GetStore()
	rsp := &pb.TechTreeGetRewardRsp{}
	if req == nil {
		rsp.ErrorCode = errAGNull
		return rsp, nil
	}
	snap := takeSyncSnapshot(store, uid)
	outcome, rewards, err := store.CommitTechTreeReward(uid, req.ID, req.TechTreeRewardID)
	if err != nil {
		log.Printf("[4033] uid=%d tree=%d reward=%d commit error: %v", uid, req.ID, req.TechTreeRewardID, err)
		rsp.ErrorCode = errAGSys
		return rsp, nil
	}
	switch outcome {
	case storage.TechTreeRewardOK:
		rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_Success)
		rsp.Rewards = rewards
		return rsp, snap.diff(store, uid)
	case storage.TechTreeRewardStarNotEnough:
		rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlStarNotEnough)
	case storage.TechTreeRewardAlreadyClaimed:
		rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_GetRepeat)
	default:
		// 树不存在 / 奖励行不存在 / 奖励不属于该树 starRewards
		rsp.ErrorCode = errAGNull
	}
	return rsp, nil
}

// HandleTechTreeGetReward 保留原签名（只回协议字段），供只关心回包的调用方；
// 需要 10011 增量的接线请用 HandleTechTreeGetRewardWithSync。
func HandleTechTreeGetReward(uid int32, req *pb.TechTreeGetRewardReq) *pb.TechTreeGetRewardRsp {
	rsp, _ := HandleTechTreeGetRewardWithSync(uid, req)
	return rsp
}

// ============================================================================
// CmdID 4035 GetTechTree（科技树查询）
//
// 协议：ArmorGirlAndEquip.proto:339-345，空请求 + TECHTREEINFO 回包；
// 客户端 DataManager.lua:3449 OnGetTechTreeCallBack 成功后调用
// HandbookDataManager.UpdateTechTreeData(techTreeInfo) 回灌本地状态。
// 数据源与 4033 提交共用 Player.TechTrees / Player.TechTreeReceivedRewardIDs，
// 因此 4033 刚领取的奖励与解锁节点在这里可立即回读；TCP case 由公共接线任务接线。
// ============================================================================

// HandleGetTechTree 处理 4035：返回玩家真实科技树进度（空账号返回空列表）。
func HandleGetTechTree(uid int32) *pb.GetTechTreeRsp {
	return &pb.GetTechTreeRsp{
		ErrorCode:    int32(pb.ErrorEnum_ErrorEnum_Success),
		TechTreeInfo: storage.GetStore().TechTreeInfo(uid),
	}
}

// ============================================================================
// CmdID 4038 TechTreeInfo 纯推送（S2C）
//
// 组包入口：供接线方（t35 公共接线）在 4033 领奖成功并落盘后调用，
// 把最新科技树状态推给客户端，使其看到 receivedRewardId / unlockId 变化。
// 数据源与 4035 完全同源（storage.TechTreeInfo），不新增存储、不做请求路由。
// 这是先跑通的服务端兼容触发，不声称已确证官方全部触发时机。
// ============================================================================

// BuildTechTreeInfoPush 组装 4038 推送载荷（失败时返回 error，由接线方决定是否忽略）。
func BuildTechTreeInfoPush(uid int32) ([]byte, error) {
	return pb.MarshalTechTreeInfoPush(storage.GetStore().TechTreeInfo(uid))
}
