package handler

// ============================================================================
// CmdID 4011 / 4010 / 4009 装备扩展 handler（锁定 / 回收 / 重铸）
//
// 契约依据：client_dump/protos/ArmorGirlAndEquip.proto:100-152
//           docs/agent_cache/module_notes/protocol-dossiers/phase3-first-handler-verification.md
//
// 三个接口都遵循 4006 已确立的两阶段纪律：
//   阶段A：全校验 + 纯计算 —— 任一失败立即 return，【零资源变化】；
//   阶段B：统一扣减 —— 由 storage 的 Commit* 在同一把写锁内一次完成。
//
// 客户端回包消费点（client_dump/lua/Data/DataManager.lua）：
//   4011 :1811-1822  OnArmorGirlEquipLockCallBack   -> SetItemFromPushData(msg.equip)
//   4010 :1800-1810  OnArmorGirlEquipSaleCallBack   -> LocalDeleteEquip(msg.equip)（不读 reward）
//   4009 :1788-1799  OnArmorGirlEquipRecastCallBack -> SetItemFromPushData({msg.equip})
// 三者都只判 errorCode，因此错误码必须落在客户端可识别的枚举上。
// ============================================================================

import (
	"errors"
	"fmt"
	"sort"
	"time"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// sysCfgEquipSellFactor 是出售金币的品质加成行（SystemconfigData_Xls）。
//
// note：「装备价格根据品质加成」，data2 = [100,150,200,300,500]，
// 客户端 UIBackpackCtrl.lua:846-849 以 factor[i]/100 作为 quality=i 的系数。
const sysCfgEquipSellFactor int32 = 99900109

// errEquipLevelNotMax 是 4006「装备等级未满」，4009 用作「未强化满级不可重铸」。
//
// pb.Err_* 别名里没有这一条（constants.go 不在本任务白名单内），
// 直接引用 ErrorDefine 生成物的枚举名，改名即编译失败。
const errEquipLevelNotMax = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLevelNotMax)

// EquipExtHandler 处理 4011 锁定、4010 回收、4009 重铸。
type EquipExtHandler struct {
	store *storage.Store
}

// NewEquipExtHandler 创建 EquipExtHandler。
func NewEquipExtHandler(store *storage.Store) *EquipExtHandler {
	return &EquipExtHandler{store: store}
}

// ---------------------------------------------------------------------------
// CmdID 4011 ArmorGirlEquipLock —— 装备锁定 / 解锁
// ---------------------------------------------------------------------------

// HandleEquipLock (MsgID: 4011) —— 批量锁定或解锁装备。
//
// 客户端语义（UIEquipIntensifyCtrl.lua:190-199 OnLockBtnClick）：
//
//	equip.isLock 为真 -> 发 lock=2（解锁）；否则发 lock=1（锁定）。
//
// 因此服务端 lock=1 置 IsLock=true、lock=2 置 IsLock=false，
// 其它取值一律 ParamError（不猜）。本接口不消耗任何资源，
// 也不做「已穿戴禁止锁定」的限制 —— 客户端 UIBackpackCtrl.lua:1765
// 只把已穿戴/已锁定装备置灰不可选，锁定本身是纯标记位。
func (h *EquipExtHandler) HandleEquipLock(uid int32, req *pb.EquipLockReq) *pb.EquipLockRsp {
	if req == nil || len(req.Equip) == 0 {
		return &pb.EquipLockRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	// 阶段A：逐条解析 lock 语义并校验装备存在，任一失败零改动。
	changes := make([]storage.EquipLockChange, 0, len(req.Equip))
	seen := make(map[int32]bool, len(req.Equip))
	for _, entry := range req.Equip {
		if entry == nil {
			return &pb.EquipLockRsp{ErrorCode: int32(pb.Err_ParamError)}
		}
		lock, ok := entry.LockAction()
		if !ok {
			return &pb.EquipLockRsp{ErrorCode: int32(pb.Err_ParamError)}
		}
		if seen[entry.Equip] {
			// 同一件装备在一次请求里出现两次：语义自相矛盾，直接拒绝。
			return &pb.EquipLockRsp{ErrorCode: int32(pb.Err_ParamError)}
		}
		seen[entry.Equip] = true
		if _, found := h.store.FindEquip(uid, entry.Equip); !found {
			return &pb.EquipLockRsp{ErrorCode: int32(pb.Err_EquipIsNull)}
		}
		changes = append(changes, storage.EquipLockChange{EquipID: entry.Equip, Lock: lock})
	}

	// 阶段B：单锁原子提交（全部成功或全部不变）。
	updated, ok := h.store.CommitEquipLock(uid, changes)
	if !ok {
		return &pb.EquipLockRsp{ErrorCode: int32(pb.Err_EquipIsNull)}
	}
	out := &pb.EquipLockRsp{ErrorCode: int32(pb.Err_Success)}
	for _, e := range updated {
		out.Equip = append(out.Equip, equipToPb(e))
	}
	return out
}

// ---------------------------------------------------------------------------
// CmdID 4042 MarkEquip —— 装备星标 / 取消星标
// ---------------------------------------------------------------------------

// HandleEquipMark (MsgID: 4042) —— 批量设置装备星标。
//
// 客户端语义（UIEquipDetailCtrl.lua:87-92，UITipStoreCtrl.lua:3515-3518）：
//
//	mark==1 的装备点按钮发 0（取消），否则发 1（标记）；回包由
//	DataManager.OnMarkEquipCallBack（DataManager.lua:1825-1835）以 errorCode==Success
//	门控后 SetItemFromPushData(msg.equip) 落库 —— 回包必须带变更后的完整 Equip。
//
// 两阶段纪律（与 4011 同源）：阶段A 全校验（空单/长度不等/非法值/重复 id/
// 装备不存在任一命中即 ParamError/EquipIsNull 且零改动），阶段B 单锁原子提交。
func (h *EquipExtHandler) HandleEquipMark(uid int32, req *pb.MarkEquipReq) *pb.MarkEquipRsp {
	if req == nil || len(req.EquipID) == 0 || len(req.EquipID) != len(req.EquipMark) {
		return &pb.MarkEquipRsp{ErrorCode: int32(pb.Err_ParamError)}
	}
	changes := make([]storage.EquipMarkChange, 0, len(req.EquipID))
	seen := make(map[int32]bool, len(req.EquipID))
	for i, id := range req.EquipID {
		mark := req.EquipMark[i]
		if mark != 0 && mark != 1 {
			return &pb.MarkEquipRsp{ErrorCode: int32(pb.Err_ParamError)}
		}
		if seen[id] {
			return &pb.MarkEquipRsp{ErrorCode: int32(pb.Err_ParamError)}
		}
		seen[id] = true
		if _, found := h.store.FindEquip(uid, id); !found {
			return &pb.MarkEquipRsp{ErrorCode: int32(pb.Err_EquipIsNull)}
		}
		changes = append(changes, storage.EquipMarkChange{EquipID: id, Mark: mark})
	}
	updated, ok := h.store.CommitEquipMark(uid, changes)
	if !ok {
		return &pb.MarkEquipRsp{ErrorCode: int32(pb.Err_EquipIsNull)}
	}
	out := &pb.MarkEquipRsp{ErrorCode: int32(pb.Err_Success)}
	for _, e := range updated {
		out.Equip = append(out.Equip, equipToPb(e))
	}
	return out
}

// ---------------------------------------------------------------------------
// CmdID 4010 ArmorGirlEquipSale —— 批量回收装备
// ---------------------------------------------------------------------------

// saleFactor 取某品质的出售金币系数（百分比）。
//
// 权威来源 SystemconfigData_Xls[99900109].data2；配表缺行时退回 100（=1.0 倍），
// 保证不会因为配表缺失把整条回收链路打死。
func saleFactor(cfg *config.ConfigManager) []int32 {
	if sc, ok := cfg.GetSystemConfig(sysCfgEquipSellFactor); ok && sc != nil {
		if arr := sc.Data2Ints(); len(arr) > 0 {
			return arr
		}
	}
	return nil
}

// equipGoldAttrNum 复算客户端的 goldAttrNum。
//
// 客户端口径（client_dump/lua/Data/EquipData.lua:179-204）：
//
//	attrColors = {0,0,0,0,0}
//	for _, item in ipairs(extraAttrs) do attrColors[item.intensify] = attrColors[item.intensify] + 1 end
//	self.equip.goldAttrNum = attrColors[5]
//
// 即「副词条中 intensify==5 的条数」，取值 0..4。
func equipGoldAttrNum(e *model.PlayerEquip) int32 {
	var n int32
	if e == nil {
		return 0
	}
	for _, a := range e.ExtraAttrs {
		if a.Intensify == 5 {
			n++
		}
	}
	return n
}

// saleMaterialCost 复算单件装备的可回收材料。
//
// 严格照抄 EquipDataManager.GetEquipCastReturn（client_dump/lua/Data/EquipDataManager.lua:922-945）：
//
//	star = EquiplistData_Xls[tableId].star
//	if equip.extraQuality ~= 0 and equip.extraQuality ~= star then return nil end
//	suit = EquipsuitData_Xls[equip.suitId]        -- 注意用的是 suit.type 而非 suit.id
//	costID = ExtrapropdisassembleData[suit.type][star][quality][goldAttrNum].costID
//	return ItemcostData_Xls[costID].itemCost
//
// 返回 nil 表示「不可回收材料」（客户端此时只给金币，不弹错误）。
func (h *EquipExtHandler) saleMaterialCost(cfg *config.ConfigManager, e *model.PlayerEquip, equipCfg *config.EquipConfig) []config.ItemCostEntry {
	// extraQuality 非 0 且不等于星级 => 客户端判定不可回收。
	if e.ExtraQuality != 0 && e.ExtraQuality != equipCfg.Star {
		return nil
	}
	suit, ok := cfg.GetEquipSuit(e.SuitID)
	if !ok || suit == nil {
		return nil
	}
	row, ok := cfg.GetDisassemble(suit.Type, equipCfg.Star, e.Quality, equipGoldAttrNum(e))
	if !ok || row == nil {
		return nil
	}
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil
	}
	itemCost, ok := growth.ItemCost(row.CostID)
	if !ok || itemCost == nil {
		return nil
	}
	return itemCost.ItemCost
}

// HandleEquipSale (MsgID: 4010) —— 批量回收装备，产出金币 + 拆解材料。
//
// 阶段A（任一失败零改动）：
//  1. 请求非空
//  2. 每件装备存在（EquipIsNull）
//  3. 未穿戴（EquipHasBeenWorn）—— 客户端 UIBackpackCtrl.lua:1765 的置灰条件
//  4. 未锁定（Locked）
//  5. 逐件算金币 + 拆解材料并按 itemid 聚合
//
// 阶段B：store.CommitEquipSale 在同一写锁内「删装备 + 发奖励」。
//
// 回包 reward 顺序照抄客户端 UISellConfirmCtrl.lua:56-140：
// 金币恒在首位，其余材料按 itemid 升序。
func (h *EquipExtHandler) HandleEquipSale(uid int32, req *pb.EquipSaleReq) (*pb.EquipSaleRsp, *HandlerSync) {
	if req == nil || len(req.Equip) == 0 {
		return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}
	cfg := config.GetConfigManager()
	factors := saleFactor(cfg)

	// 阶段A：校验 + 纯计算。
	pendingEquip := h.store.PendingRemouldSnapshot(uid)
	seen := make(map[int32]bool, len(req.Equip))
	var gold int64
	materialSum := make(map[int32]int32)
	materialOrder := make([]int32, 0, 8)
	for _, equipID := range req.Equip {
		if seen[equipID] {
			return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
		}
		seen[equipID] = true
		eq, found := h.store.FindEquip(uid, equipID)
		if !found || eq == nil {
			return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_EquipIsNull)}, nil
		}
		if pendingEquip != nil && pendingEquip.ID == eq.ID {
			return &pb.EquipSaleRsp{ErrorCode: workshopErrRemouldChoice}, nil
		}
		if eq.AgID != 0 {
			return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_EquipHasBeenWorn)}, nil
		}
		if eq.IsLock {
			return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_Locked)}, nil
		}
		equipCfg, ok := cfg.GetEquip(eq.TableID)
		if !ok || equipCfg == nil {
			return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_EquipTableNull)}, nil
		}
		// 金币 = price * factor[quality] / 100（整数；对齐客户端 UIBackpackCtrl.lua:611 读实例 equip.quality）。
		effQuality := eq.Quality
		if effQuality <= 0 {
			effQuality = equipCfg.Quality
		}
		factor := int32(100)
		if int(effQuality) >= 1 && int(effQuality) <= len(factors) {
			factor = factors[effQuality-1]
		}
		gold += int64(equipCfg.Price) * int64(factor) / 100
		for _, c := range h.saleMaterialCost(cfg, eq, equipCfg) {
			if c.ItemID == 0 || c.CostNum <= 0 {
				continue
			}
			if _, had := materialSum[c.ItemID]; !had {
				materialOrder = append(materialOrder, c.ItemID)
			}
			materialSum[c.ItemID] += c.CostNum
		}
	}

	// 构造奖励列表：金币首位，材料按 itemid 升序。
	rewards := make([]*pb.Reward, 0, 1+len(materialOrder))
	var goldReward *pb.Reward
	if gold > 0 {
		goldReward = &pb.Reward{DefId: proto32(pb.CoinGold), Count: proto32(int32(gold)), Type: proto32(2)}
		rewards = append(rewards, goldReward)
	}
	sort.Slice(materialOrder, func(i, j int) bool { return materialOrder[i] < materialOrder[j] })
	for _, itemID := range materialOrder {
		count := materialSum[itemID]
		if count <= 0 {
			continue
		}
		rw := &pb.Reward{DefId: proto32(itemID), Count: proto32(count), Type: proto32(2)}
		if show, ok := cfg.GetItemShow(itemID); ok && show != nil {
			rw.Type = proto32(show.Type)
			rw.Quality = proto32(show.Quality)
		}
		rewards = append(rewards, rw)
	}

	// 阶段B：单锁原子提交（删装备 + 发奖励）。
	before := takeSyncSnapshot(h.store, uid)
	failure, _, _ := h.store.CommitEquipSale(uid, req.Equip, rewards)
	switch failure {
	case storage.SaleOK:
		// 继续回包
	case storage.SaleWornEquip:
		return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_EquipHasBeenWorn)}, nil
	case storage.SaleLockedEquip:
		return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_Locked)}, nil
	case storage.SalePendingRemould:
		return &pb.EquipSaleRsp{ErrorCode: workshopErrRemouldChoice}, nil
	default:
		return &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_EquipIsNull)}, nil
	}

	rsp := &pb.EquipSaleRsp{ErrorCode: int32(pb.Err_Success), Reward: rewards, Equip: req.Equip}
	return rsp, before.diff(h.store, uid)
}

// ---------------------------------------------------------------------------
// CmdID 4009 ArmorGirlEquipRecast —— 装备重铸（副词条数值重掷）
// ---------------------------------------------------------------------------

// recastCosts 取某星级满级重铸的消耗清单。
//
// 客户端口径（UIEquipIntensifyCtrl.lua:339-349）：
//
//	for _, v in ipairs(EquiplevelData_Xls) do
//	  if v.recast ~= 0 then ExcelData[v.star].recast = v.recast end
//	end
//
// 实测只有 level=15（满级）行带 recast=66003948，
// ItemcostData_Xls[66003948] = {note:"重铸消耗",
//
//	itemCost:[{itemid:60000011,costnum:10}], moneyCost:[{itemid:1001,costnum:200}]}
//
// 返回 nil 表示该星级没有重铸消耗配置 —— 调用方必须报错，不可免单。
func (h *EquipExtHandler) recastCosts(cfg *config.ConfigManager, star int32) []storage.ItemAmount {
	maxLv, ok := equipMaxIntensifyLevel(star)
	if !ok {
		return nil
	}
	lv, ok := cfg.GetEquipLevel(star, maxLv)
	if !ok || lv == nil || lv.Recast == 0 {
		return nil
	}
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil
	}
	cost, ok := growth.ItemCost(lv.Recast)
	if !ok || cost == nil {
		return nil
	}
	out := make([]storage.ItemAmount, 0, len(cost.ItemCost)+len(cost.MoneyCost))
	for _, c := range cost.ItemCost {
		if c.ItemID == 0 || c.CostNum <= 0 {
			continue
		}
		out = append(out, storage.ItemAmount{ItemID: c.ItemID, Count: c.CostNum})
	}
	for _, c := range cost.MoneyCost {
		if c.ItemID == 0 || c.CostNum <= 0 {
			continue
		}
		out = append(out, storage.ItemAmount{ItemID: c.ItemID, Count: c.CostNum})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// HandleEquipRecast (MsgID: 4009) —— 装备重铸。
//
// 【重要】客户端 4009 的发送点已被注释（UIEquipIntensifyCtrl.lua:134-137
// 「-- PanelManager.OpenFlyText('重铸功能已弃用')」、UISuperCatStarUpCtrl.lua:110-111），
// 服务端仍按协议 + 配表实现，供 GM / 后续版本复用。
//
// 门禁（阶段A）：
//  1. 装备存在（EquipIsNull）
//  2. 已强化满级（ArmorGirlLevelNotMax=4006）—— 客户端 m_MaxLv 判据
//  3. 该星级满级行有 recast 配置，否则 EquipTableNull（不猜消耗）
//  4. 允许已锁定装备重铸并保持 IsLock 状态
//
// 阶段B：先重掷全部副词条数值，再由 CommitEquipRecast 原子扣费 + 写回。
func (h *EquipExtHandler) HandleEquipRecast(uid int32, req *pb.EquipRecastReq) (*pb.EquipRecastRsp, *HandlerSync) {
	if req == nil || req.Equip == 0 {
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}
	cfg := config.GetConfigManager()
	eq, found := h.store.FindEquip(uid, req.Equip)
	if !found || eq == nil {
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_EquipIsNull)}, nil
	}
	if pending := h.store.PendingRemouldSnapshot(uid); pending != nil && pending.ID == eq.ID {
		return &pb.EquipRecastRsp{ErrorCode: workshopErrRemouldChoice}, nil
	}
	equipCfg, ok := cfg.GetEquip(eq.TableID)
	if !ok || equipCfg == nil {
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_EquipTableNull)}, nil
	}
	maxLv, hasMax := equipMaxIntensifyLevel(equipCfg.Star)
	if !hasMax {
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_EquipTableNull)}, nil
	}
	if eq.Enhanced < maxLv {
		return &pb.EquipRecastRsp{ErrorCode: errEquipLevelNotMax}, nil
	}
	costs := h.recastCosts(cfg, equipCfg.Star)
	if len(costs) == 0 {
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_EquipTableNull)}, nil
	}

	// 阶段B-0：先算出结果（此时仍未扣任何资源）。
	inst := storage.ModelToEquipInst(eq)
	for i := range inst.ExtraAttrs {
		if v, ok := game.RollSubAttrValue(inst.ExtraAttrs[i].PropID, inst.ExtraAttrs[i].Intensify); ok {
			inst.ExtraAttrs[i].Value = v
		}
	}
	updated := storage.EquipInstToModel(inst)
	updated.UpdateTime = h.store.NextEquipUpdateTime()

	// 阶段B-1：单锁原子提交（复核余额 -> 扣费 -> 写回）。
	before := takeSyncSnapshot(h.store, uid)
	failure, written := h.store.CommitEquipRecast(uid, storage.RecastDebit{Equip: updated, Costs: costs})
	switch failure {
	case storage.RecastOK:
		// 继续回包
	case storage.RecastLockedEquip:
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_Locked)}, nil
	case storage.RecastNoCost:
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_InsufficientToConsume)}, nil
	case storage.RecastPendingRemould:
		return &pb.EquipRecastRsp{ErrorCode: workshopErrRemouldChoice}, nil
	default:
		return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_EquipIsNull)}, nil
	}
	return &pb.EquipRecastRsp{ErrorCode: int32(pb.Err_Success), Equip: equipToPb(written)}, before.diff(h.store, uid)
}

// ---------------------------------------------------------------------------
// CmdID 4014 ArmorGirlEquipMake —— 装备制造（锻造）
// ---------------------------------------------------------------------------

// HandleArmorGirlEquipMake 处理装备制造请求（MsgID: 4014）。
//
// 契约规则（严格二阶段）：
//
//	阶段A：只读全校验（参数、配表、背包容量 4013、材料道具 4018），任一失败立即 return，【零资源变化】；
//	阶段B：扣减材料道具 + 新增白装入库。
//
// 装备生成规则：
//   - Quality: 1 (白装，装备制造固定产出白装)
//   - Enhanced: 0, Exp: 0, IsLock: false, AgID: 0
//   - MainAttrs: 依据 EquipmakeData 的 propType 与 propValue 填充固定基础属性
//   - ExtraAttrs: nil (白装无副词条)
//   - SuitID: 映射自 equipType (1->1201, 2->1209, 3->1202, 4->1210)
//   - UpdateTime: NextEquipUpdateTime 严格单调递增
func (h *EquipExtHandler) HandleArmorGirlEquipMake(uid int32, req *ArmorGirlEquipMakeReq) (*ArmorGirlEquipMakeRsp, *HandlerSync) {
	// ---------- 阶段A-1：参数校验 ----------
	if req == nil || req.Id <= 0 {
		return &ArmorGirlEquipMakeRsp{ErrorCode: int32(pb.Err_ParamError)}, nil
	}

	// ---------- 阶段A-2：配表校验 ----------
	cfg := config.GetConfigManager()
	makeCfg, ok := cfg.GetEquipMake(req.Id)
	if !ok || makeCfg == nil {
		return &ArmorGirlEquipMakeRsp{ErrorCode: int32(pb.Err_EquipTableNull)}, nil
	}

	// ---------- 阶段B-0：装备属性模板构建 ----------
	var suitID int32
	switch makeCfg.EquipType {
	case 1:
		suitID = 1201
	case 2:
		suitID = 1209
	case 3:
		suitID = 1202
	case 4:
		suitID = 1210
	default:
		suitID = 1201
	}

	now := time.Now().Unix()
	// t5：主属性优先取真源表（ItemshowData.description_ex1，客户端 Tooltip 与
	// EquipData 面板用的同一份数值）；配表没填时才回退 EquipmakeData 的
	// 槽位+档位固定值（41000011 这类不在 ItemshowData/EquiplistData 的配方走这条，
	// 既有用例断言 mainAttrs.Value == 63）。
	mainProp, mainValue, mainAttrFromShow := cfg.ResolveEquipMainAttr(makeCfg.EquipID, nil)
	if !mainAttrFromShow {
		mainProp = config.PropStringEnum[makeCfg.PropType]
		if mainProp == 0 {
			mainProp = 1
		}
		mainValue = makeCfg.PropValue
	}

	equipStar := int32(1)
	if equipDef, ok := cfg.GetEquip(makeCfg.EquipID); ok && equipDef != nil && equipDef.Star > 0 {
		equipStar = equipDef.Star
	}

	template := &model.PlayerEquip{
		TableID:      makeCfg.EquipID,
		SuitID:       suitID,
		Quality:      1, // 白装
		ExtraQuality: equipStar,
		Time:         int32(now),
		MainAttrs: &model.EquipSubAttr{
			PropEnum: mainProp,
			// PropID 是副词条随机池 id，主属性没有池：真源行留 0（与铸造口径一致），
			// EquipmakeData 回退口径沿用旧值 mainProp（历史行为，客户端不读）。
			PropID: mainProp,
			Value:  mainValue,
		},
		ExtraAttrs: nil,
	}

	// ---------- 阶段B-1：单写锁原子校验上限+发号+扣减材料+入库 ----------
	res, madeEquip, consumedItem := h.store.CommitEquipMake(uid, makeCfg.CostID, 1, template)
	switch res {
	case storage.EquipMakeBagLimit:
		return &ArmorGirlEquipMakeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_EquipLimit)}, nil
	case storage.EquipMakeNoItem, storage.EquipMakeNoPlayer:
		return &ArmorGirlEquipMakeRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_ItemLimit)}, nil
	}

	sync := &HandlerSync{}
	if consumedItem != nil {
		sync.Items = append(sync.Items, pb.PlayerChangeItem{
			ID:         consumedItem.ID,
			Count:      consumedItem.Count,
			UpdateTime: consumedItem.UpdateTime,
		})
	}

	return &ArmorGirlEquipMakeRsp{
		ErrorCode: int32(pb.Err_Success),
		Equip:     equipToPb(madeEquip),
	}, sync
}

// ============================================================================
// CmdID 4014 装备制造 ArmorGirlEquipMake 协议编解码 (in-scope 手工编解码)
// ============================================================================

type ArmorGirlEquipMakeReq struct {
	Id int32
}

type ArmorGirlEquipMakeRsp struct {
	ErrorCode int32
	Equip     *pb.Equip
}

func MarshalArmorGirlEquipMakeReq(req *ArmorGirlEquipMakeReq) ([]byte, error) {
	if req == nil {
		return nil, errors.New("nil ArmorGirlEquipMakeReq")
	}
	b := make([]byte, 0, 8)
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(req.Id))
	return b, nil
}

func UnmarshalArmorGirlEquipMakeReq(data []byte) (*ArmorGirlEquipMakeReq, error) {
	req := &ArmorGirlEquipMakeReq{}
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		data = data[n:]
		switch num {
		case 1:
			v, m := protowire.ConsumeVarint(data)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			req.Id = int32(v)
			data = data[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, data)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			data = data[m:]
		}
	}
	return req, nil
}

func MarshalArmorGirlEquipMakeRsp(rsp *ArmorGirlEquipMakeRsp) ([]byte, error) {
	if rsp == nil {
		return nil, errors.New("nil ArmorGirlEquipMakeRsp")
	}
	b := make([]byte, 0, 16)
	b = protowire.AppendTag(b, 1, protowire.VarintType)
	b = protowire.AppendVarint(b, uint64(rsp.ErrorCode))
	if rsp.Equip != nil {
		raw, err := proto.Marshal(rsp.Equip)
		if err != nil {
			return nil, fmt.Errorf("marshal nested Equip: %w", err)
		}
		b = protowire.AppendTag(b, 2, protowire.BytesType)
		b = protowire.AppendBytes(b, raw)
	}
	return b, nil
}

func UnmarshalArmorGirlEquipMakeRsp(data []byte) (*ArmorGirlEquipMakeRsp, error) {
	rsp := &ArmorGirlEquipMakeRsp{}
	for len(data) > 0 {
		num, typ, n := protowire.ConsumeTag(data)
		if n < 0 {
			return nil, protowire.ParseError(n)
		}
		data = data[n:]
		switch num {
		case 1:
			v, m := protowire.ConsumeVarint(data)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			rsp.ErrorCode = int32(v)
			data = data[m:]
		case 2:
			if typ != protowire.BytesType {
				return nil, fmt.Errorf("field 2 (equip): unexpected wire type %d", typ)
			}
			payload, m := protowire.ConsumeBytes(data)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			eq := &pb.Equip{}
			if err := proto.Unmarshal(payload, eq); err != nil {
				return nil, fmt.Errorf("unmarshal nested Equip: %w", err)
			}
			rsp.Equip = eq
			data = data[m:]
		default:
			m := protowire.ConsumeFieldValue(num, typ, data)
			if m < 0 {
				return nil, protowire.ParseError(m)
			}
			data = data[m:]
		}
	}
	return rsp, nil
}
