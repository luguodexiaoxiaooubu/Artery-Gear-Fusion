package handler

// ============================================================================
// 养成五件套：4013 战姬觉醒 / 4015 战姬突破 / 4036 战姬升星（Batch）
//
// 三条共用同一骨架（t25 提炼）：
//   阶段A 全校验 + 纯计算（不改存档）——任一失败立即 return，零资源变化；
//   阶段B store.CommitArmorGirlGrowth 单锁复核 + 扣料 + 删狗粮 + 写回 + 落盘。
//
// 客户端语义（protocol-dossiers/4013、4015、4036）：
//   - 4013 Success → AGDataManager.UpdateData(msg.info) + NoviceGuide 检查；
//   - 4015 Success → UpdateData(msg.info) + LocalDelete(msg.rankList)；
//   - 4036 Success → 逐条 UpdateData(response[i].info) + LocalDelete(response[i].usedId)。
//   三者都靠 info.updateTime 新鲜门（AGDataManager.lua:217-231）决定是否写入，
//   因此回包 info 的 updateTime 必须严格大于旧值。
//   升星主走 4036 Batch；单体 4002 为旧入口，t25 起正确支持（复用 4036 同一规则，见 HandleArmorGirlUpStar）。
// ============================================================================

import (
	"log"
	"sort"

	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// 成长上限（配表侧：AgstarData_Xls 按星级给出成长曲线；AgrankData_Xls 每个
// agId 恰好 6 行 = 突破等级 0..5；默认种子战姬 Star/AwakeLevel 均为 6）。
//
// 4015 数据链上限 = 6（AUDIT 3.3 缺陷一，off-by-one）：
//   - 客户端 m_MaxRank = #m_LocalRankData（UIAGRankUpgradeCtrl.lua:394），即 AgrankData
//     该 agId 的行数；实测每个 agId 恰好 6 行（num=1..6）⇒ 满级 6；
//   - 文案表 UIAGRankUpgradeCtrl.lua:360-363 覆盖 0..6；
//   - Utility.Const.RANK_MAX_LV = 6；
//   - 客户端激活判定是 1-based 的 "i <= rank"（:741/:476），rank=6 表示 6 格全亮。
//
// 旧值 5 会让满链永远差一格，且与客户端预览的 m_MaxRank 不一致。
const (
	armorGirlStarMax  int32 = 6
	armorGirlAwakeMax int32 = 6
	// armorGirlRankMax 对外导出给 storage 做存档归一区间校验用（见
	// storage.ArmorGirlRankMax，二者必须一致）。
	//
	// t16：它只作为**兜底常量**保留 —— 数据链上限真实来源是按 agId 取 AgrankData
	// 行数（客户端 m_MaxRank = #m_LocalRankData），见 rankMaxFor。
	armorGirlRankMax int32 = 6
)

// rankMaxFor 返回该战姬的数据链上限（AgrankData 中该 agId 的节点条数）。
//
// 唯一真源：客户端 UIAGRankUpgradeCtrl.lua:394 m_MaxRank = #m_LocalRankData，
// 即按 agId 计数的行数；config 侧由 AgRankRowsByTable 提供（t16）。
// 配表未加载 / 该 agId 无行时回退常量 6，保证旧行为与单测环境不变。
func rankMaxFor(tableID int32) int32 {
	if max := game.RankMaxLevelOf(tableID); max > 0 {
		return max
	}
	return armorGirlRankMax
}

// buildInfo 组装完整 ARMORGIRLINFO（属性由服务端算好，客户端不另算）。
func (h *ArmorGirlHandler) buildInfo(uid int32, ag *model.ArmorGirl) *pb.ArmorGirlInfo {
	return buildPlayerArmorGirlInfo(h.store, uid, ag)
}

// HandleArmorGirlAwake (MsgID: 4013) —— 战姬觉醒（科技）。
//
// 数据源（t240 接通）：AwakeData_Xls 按 agId 分组、每组 num=1..6，字段语义：
//   - level     本级觉醒的等级门槛（客户端 AGDataManager.CheckTechUpgradable:1539-1556
//     用 levelExp.level >= awakeData[next].level 自校验）；
//   - cost      ItemcostData_Xls 的 id，展开 itemCost 才是真实材料清单（消耗口径与
//     客户端 Utility.CheckCostEnough 同源）；
//   - main      hpVary/atkVary/defVary/crit/cMul/acc/res/spd/buff/skill；
//     mainNum[0] 是该级一次性加值；main=="skill" 时 mainNum = {旧技能 id,
//     觉醒技能 id}，要把存档对应槽位替换掉（技能无数值，属性通道跳过）。
//   - extra1/extra2 恒为 "hp"/"atk" 的绝对值加值（extraNum1/2）。
//
// 属性本身由 game.buildArmorGirlAttrs 的 techAttrChannel（awakeAttrChannel）从
// AwakeLevel 累加得到，4013 只负责推进等级 + 扣料 + 技能替换。
func (h *ArmorGirlHandler) HandleArmorGirlAwake(uid int32, req *pb.ArmorGirlAwakeReq) *pb.ArmorGirlAwakeRsp {
	if req == nil || req.GetID() == 0 {
		return &pb.ArmorGirlAwakeRsp{ErrorCode: errAGNull}
	}
	target, ok := h.store.FindPlayerArmorGirl(uid, req.GetID())
	if !ok || target == nil {
		return &pb.ArmorGirlAwakeRsp{ErrorCode: errAGNull, ID: req.GetID()}
	}
	if target.AwakeLevel >= armorGirlAwakeMax {
		return &pb.ArmorGirlAwakeRsp{ErrorCode: errAGLevelMax, ID: target.GUID}
	}

	// ---- 阶段A：全校验 + 纯计算（任一失败立即 return，零资源变化）----
	nextNum := target.AwakeLevel + 1
	row, ok := awakeRow(target.TableID, nextNum)
	if !ok {
		// 配表缺行（未知战姬 / 表被裁剪）：不推进，避免「点了成功但没属性」。
		log.Printf("[GROWTH] 4013 觉醒 uid=%d ag=%d table=%d num=%d 配表缺行", uid, target.GUID, target.TableID, nextNum)
		return &pb.ArmorGirlAwakeRsp{ErrorCode: errAGSys, ID: target.GUID}
	}
	if target.Level < row.Level {
		// 等级门槛（客户端同口径；服务端权威复核）。
		return &pb.ArmorGirlAwakeRsp{ErrorCode: errAGLackMaterial, ID: target.GUID}
	}
	consume, gold, ok := resolveItemCost(row.Cost)
	if !ok {
		log.Printf("[GROWTH] 4013 觉醒 uid=%d ag=%d cost=%d 消耗表缺失", uid, target.GUID, row.Cost)
		return &pb.ArmorGirlAwakeRsp{ErrorCode: errAGSys, ID: target.GUID}
	}

	updated := *target
	updated.AwakeLevel = nextNum
	updated.UpdateTime = h.store.NextArmorGirlUpdateTime()
	skillFrom, skillTo := int32(0), int32(0)
	if row.Main == "skill" && len(row.MainNum) >= 2 && row.MainNum[0] > 0 && row.MainNum[1] > 0 {
		skillFrom, skillTo = row.MainNum[0], row.MainNum[1]
		// 深拷贝技能切片：updated 与 target 不能共享同一份底层数组，
		// 否则改写槽位会污染提交前的旧对象（失败回滚也无意义）。
		skills := make([]*model.ArmorGirlSkill, 0, len(target.Skills))
		for _, s := range target.Skills {
			if s == nil {
				continue
			}
			cp := *s
			if cp.ID == skillFrom {
				cp.ID = skillTo
				cp.UpdateTime = updated.UpdateTime
			}
			skills = append(skills, &cp)
		}
		updated.Skills = skills
	}

	// ---- 阶段B：单锁原子提交（复核库存 + 扣料/扣金 + 写回 + 落盘）----
	res := h.store.CommitArmorGirlGrowth(uid, storage.GrowthCommit{
		Updates:      []*model.ArmorGirl{&updated},
		ConsumeItems: consume,
		ConsumeGold:  gold,
	})
	if res != storage.GrowthCommitOK {
		return &pb.ArmorGirlAwakeRsp{ErrorCode: growthErrCode(res), ID: target.GUID}
	}
	if skillFrom != 0 {
		log.Printf("[GROWTH] 4013 觉醒 uid=%d ag=%d awake %d->%d 技能 %d->%d 材料=%d 金币=%d",
			uid, target.GUID, target.AwakeLevel, updated.AwakeLevel, skillFrom, skillTo, len(consume), gold)
	} else {
		log.Printf("[GROWTH] 4013 觉醒 uid=%d ag=%d awake %d->%d 材料=%d 金币=%d",
			uid, target.GUID, target.AwakeLevel, updated.AwakeLevel, len(consume), gold)
	}
	return &pb.ArmorGirlAwakeRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Info:      h.buildInfo(uid, &updated),
		ID:        updated.GUID,
	}
}

// awakeRow 取某战姬下一级觉醒行（AwakeData_Xls，按 agId+num 索引）。
func awakeRow(tableID, num int32) (*config.AwakeConfig, bool) {
	mgr, err := config.GetAwakeManager()
	if err != nil || mgr == nil {
		return nil, false
	}
	row, ok := mgr.Get(tableID, num)
	if !ok || row == nil {
		return nil, false
	}
	return row, true
}

// resolveItemCost 把 ItemcostData 的 id 展开成道具清单 + 金币。
// 4013 觉醒的 AwakeData.cost、4004 技能升级的 SkilloverviewData.upgradeCost
// 存的都是 ItemcostData 的 id（不是道具 id），必须经此展开后再验资/扣费。
// moneyCost 里 itemid=1001 是金币，其余按普通道具处理。
// cost<=0 视为免费（返回 nil, 0, true）。
func resolveItemCost(costID int32) (map[int32]int32, int64, bool) {
	if costID <= 0 {
		return nil, 0, true
	}
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return nil, 0, false
	}
	cost, ok := g.ItemCost(costID)
	if !ok || cost == nil {
		return nil, 0, false
	}
	items := make(map[int32]int32, len(cost.ItemCost)+len(cost.MoneyCost))
	addCost := func(e config.ItemCostEntry) {
		if e.ItemID <= 0 || e.CostNum <= 0 {
			return
		}
		if e.ItemID == 1001 {
			return // 金币单独汇总到 gold
		}
		items[e.ItemID] += e.CostNum
	}
	for _, e := range cost.ItemCost {
		addCost(e)
	}
	var gold int64
	for _, e := range cost.MoneyCost {
		if e.ItemID == 1001 && e.CostNum > 0 {
			gold += int64(e.CostNum)
			continue
		}
		addCost(e)
	}
	if len(items) == 0 {
		items = nil
	}
	return items, gold, true
}

// HandleArmorGirlRank (MsgID: 4015) —— 战姬突破（数据链升链）。
//
// 消耗口径（AUDIT 3.3 缺陷二：旧实现把 rankList 当【道具 id】逐个扣 1，语义完全错位）：
// rankList 是客户端选中的【战姬实例 id】列表，不是道具 id。
//   - RequestCenter.lua:600-607  SendMsg_ArmorGirlRank(agId, usedIds) → msg.rankList:append
//   - UIAGRankUpgradeCtrl.lua:184  AGDataManager.GetAGData(m_SelectMaterial[i])
//   - DataManager.lua:1734-1745     Success → UpdateData(msg.info) + AGDataManager.LocalDelete(msg.rankList)
//
// 成功后这些战姬实例被【删除】（客户端按实例 id 本地删除），不是扣道具。
//
// 加级公式（缺陷三）：客户端 RefreshNextRank（UIAGRankUpgradeCtrl.lua:729-734）是
//
//	m_NextRank = curRank + Σ(素材.rank + 1)
//
// 即每个素材贡献 rank+1 级（素材本身带的数据链也折算进去）。旧实现固定 +1。
//
// 素材合法性（AGDataManager.CheckRankMaterialAvailable :1398-1406，经
// CheckStrongMaterialAvailable :1508-1536 复核）：素材必须未穿戴装备、未锁定、
// 不在编队/支援/宿舍/PVP/任务/公会战/Rogue 队伍里，且 star/awakeLevel 不得高于目标。
// 其中「未被使用」类限制由 storage.CommitArmorGirlGrowth 的锁内复核兜底
// （GrowthCommitBadDrop / GrowthCommitDropWearsEquip 分别映射 4005 / 4004）。
//
// 偏差登记：
//   - 客户端 SortTable（:769-814）还有第三类素材「专用升链素材」判据 xls.rankAg ==
//     目标 tableId，但服务端 ArmorgirlData_Xls 表结构里没有 rankAg 列
//     （见 config/ag_growth.go AGMetaConfig），无法表达，故不做该校验；
//   - 「拒绝素材 rank>0」按客户端原版规则 CheckStrongMaterialAvailable:1518-1519
//     （已被客户端注释掉的 available=6 分支）实现，错误码取 4015
//     TryToUsingHighRankArmorGirl（"不能使用有数据链战姬作为素材"）。
func (h *ArmorGirlHandler) HandleArmorGirlRank(uid int32, req *pb.ArmorGirlRankReq) *pb.ArmorGirlRankRsp {
	if req == nil || req.GetID() == 0 {
		return &pb.ArmorGirlRankRsp{ErrorCode: errAGNull}
	}
	target, ok := h.store.FindPlayerArmorGirl(uid, req.GetID())
	if !ok || target == nil {
		return &pb.ArmorGirlRankRsp{ErrorCode: errAGNull}
	}
	if target.Rank >= rankMaxFor(target.TableID) {
		return &pb.ArmorGirlRankRsp{ErrorCode: errAGLevelMax}
	}
	used := req.GetRankList()
	if len(used) == 0 {
		return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
	}

	all := h.store.GetPlayerArmorGirls(uid)
	byGUID := make(map[int32]*model.ArmorGirl, len(all))
	for _, ag := range all {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}
	targetMeta, _ := h.rankMeta(target.TableID)

	// 阶段A：按【战姬实例 id】逐个校验素材，并累加本次加级数（不改存档）。
	seen := make(map[int32]bool, len(used))
	rankUp := target.Rank
	for _, id := range used {
		if id <= 0 || id == target.GUID || seen[id] {
			// 空 id / 吃自己 / 同一素材重复出现（客户端 CheckSameAG :177-208 已拦，服务端兜底）。
			return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
		}
		mat := byGUID[id]
		if mat == nil || mat.IsLock {
			// 实例不存在或已锁定：同 4036 狗粮口径，按「材料不足」回报。
			return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
		}
		if len(h.store.WornEquipIDs(uid, id)) > 0 {
			// 素材还穿着装备：删实例会让装备 AgID 悬空，先让玩家经 4005 卸下。
			return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
		}
		if h.store.ArmorGirlHomeRoomID(uid, id) > 0 {
			return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
		}
		if h.store.IsArmorGirlInPVPDefend(uid, id) {
			return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
		}
		// 客户端已注释原版 available=6 拒绝分支，支持素材自带 rank 继承（UIAGRankUpgradeCtrl.lua:734 m_NextRank = m_NextRank + ag.rank + 1）。
		if !rankMaterialAllowed(target, targetMeta, mat) {
			return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
		}
		seen[id] = true
		// 客户端 :734 m_NextRank = m_NextRank + ag.rank + 1。
		rankUp += mat.Rank + 1
	}
	if limit := rankMaxFor(target.TableID); rankUp > limit {
		// 客户端 :736-739 超限会把预览夹到 m_MaxRank 并弹 rank_lv_overflow_tip；
		// 服务端按上限截断（与客户端预览一致，不拒绝整单）。
		rankUp = limit
	}
	if rankUp <= target.Rank {
		return &pb.ArmorGirlRankRsp{ErrorCode: errAGLackMaterial}
	}

	updated := *target
	updated.Rank = rankUp
	updated.UpdateTime = h.store.NextArmorGirlUpdateTime()
	applySPRankSkillsOnCopy(&updated, updated.UpdateTime)

	// 阶段B：原子提交（删除素材 AG 实例 + 写回目标）。
	res := h.store.CommitArmorGirlGrowth(uid, storage.GrowthCommit{
		Updates: []*model.ArmorGirl{&updated},
		DropAGs: append([]int32(nil), used...),
	})
	if res != storage.GrowthCommitOK {
		return &pb.ArmorGirlRankRsp{ErrorCode: growthErrCode(res)}
	}
	usedCopy := append([]int32(nil), used...)
	log.Printf("[GROWTH] 4015 突破 uid=%d ag=%d rank %d->%d 消耗素材AG %v", uid, target.GUID, target.Rank, updated.Rank, usedCopy)
	return &pb.ArmorGirlRankRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Info:      h.buildInfo(uid, &updated),
		RankList:  usedCopy,
	}
}

// rankMaterialAllowed 判定 mat 能否作为 target 的数据链素材。
//
// 对应客户端 UIAGRankUpgradeCtrl.SortTable（:769-814）的入选规则，服务端可表达的
// 只有两类（第三类「专用升链素材」需要配表 rankAg 列，服务端表结构缺失）：
//  1. 同 tableId（:781 all[i].serverData.tableId == 目标 tableId）；
//  2. 通用升链素材（:785-789）：rare 与 CONST.AG_TYPE.UP_RANK_3/4/5 对齐
//     （rare=3→type=3、rare=4→type=4、rare=5→type=5）。
//
// 另外复刻 CheckRankMaterialAvailable（AGDataManager.lua:1398-1406）的星级门槛：
// 素材 star / awakeLevel 不得高于目标，否则 available=2（High_Star）不可用。
// 配表缺失（meta 查不到）时退化为「只认同 tableId」，绝不放行任意实例。
func rankMaterialAllowed(target *model.ArmorGirl, targetMeta *config.AGMetaConfig, mat *model.ArmorGirl) bool {
	if target == nil || mat == nil {
		return false
	}
	// :1401 素材星级 / 觉醒等级高于目标则不可用。
	if mat.Star > target.Star || mat.AwakeLevel > target.AwakeLevel {
		return false
	}
	if mat.TableID == target.TableID {
		return true // :781
	}
	matMeta, ok := getAGMeta(mat.TableID)
	if !ok {
		return false
	}
	if targetMeta == nil {
		return false
	}
	// :785-789 通用升链素材：目标 rare == 3/4/5 时，素材 type 必须等于目标的 rare
	// （ag.rare == 3 → 素材 type == UP_RANK_3，以此类推）。客户端不比较素材 rare。
	if targetMeta.Rare < agUpRankType3 || targetMeta.Rare > agUpRankType5 {
		return false
	}
	return matMeta.Type == targetMeta.Rare
}

// 通用升链素材类型（CONST.lua:681-683 UP_RANK_3..5）。
const (
	agUpRankType3 int32 = 3
	agUpRankType5 int32 = 5
)

// getAGMeta 查 ArmorgirlData 元数据（Type/Rare），配表不可用时返回 false。
func getAGMeta(tableID int32) (*config.AGMetaConfig, bool) {
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return nil, false
	}
	return g.Meta(tableID)
}

// rankMeta 是 getAGMeta 的薄封装（保留 targetMeta 语义可读性）。
func (h *ArmorGirlHandler) rankMeta(tableID int32) (*config.AGMetaConfig, bool) {
	return getAGMeta(tableID)
}

// starUpGold 返回 star → star+1 的金币消耗（Systemconfig 99900051 → ItemcostData）。
func (h *ArmorGirlHandler) starUpGold(star int32) (int64, bool) {
	g, err := config.GetAGGrowth()
	if err != nil || g == nil {
		return 0, false
	}
	return g.StarUpGold(star)
}

// HandleArmorGirlUpStarBatch (MsgID: 4036) —— 战姬升星（唯一通道）。
//
// 消耗口径（客户端口径，勿再收紧）：usedId 是作为狗粮的其他战姬实例，规则为
// **同星级**（不是同 tableId）——客户端升星素材列表 UIAGStorageCtrl.lua:858-874 只按
// `star == curAgStar` 过滤并排除猫球、锁定、佩戴装备、编队中；数量恒等于目标当前星级
// （UIAGInfo_StrongTabCtrl.lua:391 `#m_MaterialList < m_AgData.star`）。
// 旧实现要求 feed.TableID == target.TableID，导致「进阶」永远报 4004 所需道具不足
// （存档里没有同名同星级狗粮时 100% 复现，2026-11-04 现场）。
// 金币：Systemconfig 99900051 按星级计费（3★→4★ = 2000），随同一次提交扣除。
func (h *ArmorGirlHandler) HandleArmorGirlUpStarBatch(uid int32, req *pb.ArmorGirlUpStarBatchReq) *pb.ArmorGirlUpStarBatchRsp {
	reqs := req.GetRequests()
	if len(reqs) == 0 {
		return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGNull}
	}

	all := h.store.GetPlayerArmorGirls(uid)
	byGUID := make(map[int32]*model.ArmorGirl, len(all))
	for _, ag := range all {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}

	var goldCost int64
	updates := make([]*model.ArmorGirl, 0, len(reqs))
	drops := make([]int32, 0, len(reqs)*2)
	seenTarget := make(map[int32]bool, len(reqs))
	seenDrop := make(map[int32]bool, len(reqs)*2)
	responses := make([]*pb.UpStarResponse, 0, len(reqs))

	// 阶段A：逐条校验并计算新状态，全部通过才提交。
	for _, one := range reqs {
		if one == nil || one.SourceID == 0 {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGNull}
		}
		target := byGUID[one.SourceID]
		if target == nil {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGNull}
		}
		if seenTarget[target.GUID] {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
		}
		if target.Star >= armorGirlStarMax {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLevelMax}
		}
		if targetMeta, ok := getAGMeta(target.TableID); ok && targetMeta != nil && (targetMeta.Type == game.AGTypeUpExp || len(targetMeta.Star) == 0) {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
		}
		// 狗粮数量恒等于当前星级（1★要1只、3★要3只），服务端按权威口径校验，
		// 不拿「非空」放行——否则 1 只狗粮就能白升一星。
		if len(one.UsedIDs) != int(target.Star) {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
		}
		for _, id := range one.UsedIDs {
			if id == target.GUID || seenDrop[id] {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			feed := byGUID[id]
			if feed == nil || feed.IsLock {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			// 禁止将经验猫球（ArmorgirlData.Type == 6）作为升星材料；保留 Type == 2 升星素材阿尔弗斯正常使用。
			if feedMeta, ok := getAGMeta(feed.TableID); ok && feedMeta != nil && feedMeta.Type == game.AGTypeUpExp {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			// t30/F3：狗粮身上还穿着装备时拒绝（先经 4005 卸下），防止删狗粮
			// 后装备 AgID 悬空。storage.CommitArmorGirlGrowth 锁内还有同义复核。
			if len(h.store.WornEquipIDs(uid, id)) > 0 {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			if h.store.ArmorGirlHomeRoomID(uid, id) > 0 {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			if h.store.IsArmorGirlInPVPDefend(uid, id) {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			// 同星级即可当狗粮（不同角色也行）；旧实现误要求同 tableId。
			if feed.Star != target.Star {
				return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGLackMaterial}
			}
			seenDrop[id] = true
		}
		seenTarget[target.GUID] = true

		updated := *target
		updated.Star = target.Star + 1
		// 升星同时提升数据链（UIAGInfo_StrongTabCtrl.lua:865-883 / rank_up_tip_3）：
		// 狗粮中每只同名战姬贡献 1 + feed.Rank 级，超限截断至 armorGirlRankMax(6)。
		rankUp := target.Rank
		for _, id := range one.UsedIDs {
			feed := byGUID[id]
			if feed != nil && feed.TableID == target.TableID {
				rankUp += feed.Rank + 1
			}
		}
		if limit := rankMaxFor(target.TableID); rankUp > limit {
			rankUp = limit
		}
		updated.Rank = rankUp
		updated.UpdateTime = h.store.NextArmorGirlUpdateTime()
		applySPRankSkillsOnCopy(&updated, updated.UpdateTime)
		// 进阶金币：缺配表行按服务端异常处理，绝不放行免费升星。
		if v, ok := h.starUpGold(target.Star); ok {
			goldCost += v
		} else {
			return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: errAGSys}
		}
		updates = append(updates, &updated)
		drops = append(drops, one.UsedIDs...)
		responses = append(responses, &pb.UpStarResponse{
			UsedIDs: append([]int32(nil), one.UsedIDs...),
		})
	}

	// 阶段B：原子提交（批量删狗粮 + 批量写回）。
	// 4036 升星：每成功升一星上报一次 ag_star_up（funType=23「3名战姬升为4星」等）。
	res := h.store.CommitArmorGirlGrowth(uid, storage.GrowthCommit{
		Updates:     updates,
		DropAGs:     drops,
		ConsumeGold: goldCost,
		TaskEvents:  []storage.TaskEvent{{Key: storage.TaskCounterAgStarUp, Delta: int32(len(updates))}},
	})
	if res != storage.GrowthCommitOK {
		return &pb.ArmorGirlUpStarBatchRsp{ErrorCode: growthErrCode(res)}
	}
	for i, up := range updates {
		responses[i].Info = h.buildInfo(uid, up)
		log.Printf("[GROWTH] 4036 升星 uid=%d ag=%d star->%d rank->%d 狗粮=%v 金币=%d", uid, up.GUID, up.Star, up.Rank, responses[i].UsedIDs, goldCost)
	}
	sort.Slice(drops, func(i, j int) bool { return drops[i] < drops[j] })
	return &pb.ArmorGirlUpStarBatchRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Response:  responses,
	}
}

// HandleArmorGirlUpStar (MsgID: 4002) —— 战姬升星单体（旧入口）。
//
// t25：与 4036 Batch 语义等价（ArmorGirlUpStar{sourceId=1,usedId=2} vs Batch requests[1]），
// 不复制第二套校验/扣费/提交规则：直接构造单条 BatchReq 复用 HandleArmorGirlUpStarBatch 全量逻辑
// （同星级狗粮数=当前星级、锁定/装备/编队检查、金币 rank、原子提交、updateTime 前进）。
// 4002 S2C 为 Batch 首条 Response 的单体展开（error1/info2/usedId3）。
func (h *ArmorGirlHandler) HandleArmorGirlUpStar(uid int32, req *pb.ArmorGirlUpStarReq) *pb.ArmorGirlUpStarRsp {
	if req == nil || req.SourceID == 0 {
		return &pb.ArmorGirlUpStarRsp{ErrorCode: errAGNull}
	}
	batchRsp := h.HandleArmorGirlUpStarBatch(uid, &pb.ArmorGirlUpStarBatchReq{
		Requests: []*pb.UpStarRequest{{SourceID: req.SourceID, UsedIDs: req.UsedIDs}},
	})
	if batchRsp == nil {
		return &pb.ArmorGirlUpStarRsp{ErrorCode: errAGSys}
	}
	if batchRsp.ErrorCode != int32(pb.ErrorEnum_ErrorEnum_Success) || len(batchRsp.Response) == 0 {
		return &pb.ArmorGirlUpStarRsp{ErrorCode: batchRsp.ErrorCode}
	}
	one := batchRsp.Response[0]
	return &pb.ArmorGirlUpStarRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		Info:      one.Info,
		UsedIDs:   append([]int32(nil), one.UsedIDs...),
	}
}

// growthErrCode 把 storage 提交结果翻译成客户端错误码。
func growthErrCode(res storage.GrowthCommitResult) int32 {
	switch res {
	case storage.GrowthCommitTargetMissing:
		return errAGNull
	case storage.GrowthCommitBadDrop:
		return errAGLocked
	case storage.GrowthCommitDropWearsEquip:
		return errAGLackMaterial
	case storage.GrowthCommitLackItem:
		return errAGLackMaterial
	default:
		return errAGSys
	}
}

// ============================================================================
// 切片五b：4004 技能升级 / 4005 装备穿脱
//
// 4004 客户端消费链（DataManager.lua:1706-1719）：
//   ArmorGirlUpSkill_s2c → Success 分支 AGDataManager.UpdateSkillLevel(msg.id, msg.skill)
//   UpdateSkillLevel（AGDataManager.lua:412-440）先按 id 找战姬，再按 skill.id 找技能，
//   并【严格比较 updateTime】：tonumber(skill.updateTime) > 现存时间才写入。
//   ⇒ 回包 skill.updateTime 必须前进，且 id 必须是战姬 GUID（不是 skillId）。
//
// 4005 客户端消费链：
//   Success 分支 AGDataManager.UpdateDataList(msg.info)（数组）
//              + EquipDataManager.SetItemFromPushData(msg.equips)（装备全量）。
//   ⇒ 回包必须给出「属性被改动的战姬」与「归属变化的装备」两类全量对象。
//
// 消耗口径（4004，t241 修正）：SkilloverviewData_Xls.upgradeCost 存的是
// ItemcostData 的 id 列表（长度 = maxLevel-1，例如 15000103 → [66000131..66000135]），
// 不是道具 id。66000131 展开后是「材料 60000021×1 + 金币 420」，与客户端面板
// 底部「消耗 420」和材料格 28/1 完全一致。列表为空表示该技能不消耗道具。
// ============================================================================

// armorGirlSkillMaxDefault 是配表查不到技能行时的等级上限兜底。
const armorGirlSkillMaxDefault int32 = 6

// HandleArmorGirlUpSkill (MsgID: 4004) —— 战姬技能升级。
func (h *ArmorGirlHandler) HandleArmorGirlUpSkill(uid int32, req *pb.ArmorGirlUpSkillReq) *pb.ArmorGirlUpSkillRsp {
	if req == nil || req.GetID() == 0 || req.GetSkillID() == 0 {
		return &pb.ArmorGirlUpSkillRsp{ErrorCode: errAGNull}
	}
	target, ok := h.store.FindPlayerArmorGirl(uid, req.GetID())
	if !ok || target == nil {
		return &pb.ArmorGirlUpSkillRsp{ErrorCode: errAGNull}
	}

	// 定位技能（ag.Skills 是存档内的技能实例，ID 即 SkilloverviewData 的技能 id）。
	var cur *model.ArmorGirlSkill
	for _, sk := range target.Skills {
		if sk != nil && sk.ID == req.GetSkillID() {
			cur = sk
			break
		}
	}
	if cur == nil {
		return &pb.ArmorGirlUpSkillRsp{ErrorCode: errAGNull}
	}

	maxLevel := armorGirlSkillMaxDefault
	var upgradeCost []int32
	if cfg, ok := config.GetConfigManager().GetSkillOverview(cur.ID); ok && cfg != nil {
		if cfg.MaxLevel > 0 {
			maxLevel = cfg.MaxLevel
		}
		upgradeCost = cfg.UpgradeCost
	}
	if cur.Level >= maxLevel {
		return &pb.ArmorGirlUpSkillRsp{ErrorCode: errAGLevelMax, ID: target.GUID}
	}

	// 阶段A：拷贝新状态 + 计算消耗（失败即零变化）。
	updated := *target
	updated.Skills = make([]*model.ArmorGirlSkill, 0, len(target.Skills))
	nextLevel := cur.Level + 1
	now := h.store.NextArmorGirlUpdateTime()
	for _, sk := range target.Skills {
		if sk == nil {
			continue
		}
		cp := *sk
		if cp.ID == cur.ID {
			cp.Level = nextLevel
			cp.UpdateTime = now // 必须前进，否则客户端新鲜门丢弃
		}
		updated.Skills = append(updated.Skills, &cp)
	}
	updated.UpdateTime = now

	commit := storage.GrowthCommit{
		Updates:    []*model.ArmorGirl{&updated},
		TaskEvents: []storage.TaskEvent{{Key: storage.TaskCounterAgSkillUp, Delta: 1}},
	}
	if idx := cur.Level - 1; idx >= 0 && int(idx) < len(upgradeCost) && upgradeCost[idx] > 0 {
		items, gold, ok := resolveItemCost(upgradeCost[idx])
		if !ok {
			log.Printf("[GROWTH] 4004 技能升级 uid=%d skill=%d 消耗表缺失 cost=%d", uid, cur.ID, upgradeCost[idx])
			return &pb.ArmorGirlUpSkillRsp{ErrorCode: errAGSys, ID: target.GUID}
		}
		commit.ConsumeItems = items
		commit.ConsumeGold = gold
	}

	// 阶段B：原子提交。
	if res := h.store.CommitArmorGirlGrowth(uid, commit); res != storage.GrowthCommitOK {
		return &pb.ArmorGirlUpSkillRsp{ErrorCode: growthErrCode(res), ID: target.GUID}
	}
	log.Printf("[GROWTH] 4004 技能升级 uid=%d ag=%d skill=%d lv %d->%d 消耗=%v 金币=%d",
		uid, target.GUID, cur.ID, cur.Level, nextLevel, commit.ConsumeItems, commit.ConsumeGold)
	return &pb.ArmorGirlUpSkillRsp{
		ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success),
		ID:        updated.GUID,
		Skill:     &pb.ArmorGirlSkillInfo{ID: cur.ID, Level: nextLevel, UpdateTime: now},
	}
}

// HandleArmorGirlWearAndTearEquip (MsgID: 4005) —— 装备穿戴/卸下。
//
// 归属写入【唯一入口】是 storage.SetEquipOwners（见 equip_owner.go 头注释与
// equip_store.go:77 的指针替换契约），本函数只做请求整形与回包组装，绝不直接
// 改 PlayerEquip.AgID。
func (h *ArmorGirlHandler) HandleArmorGirlWearAndTearEquip(uid int32, req *pb.ArmorGirlWearAndTearEquipReq) *pb.ArmorGirlWearAndTearEquipRsp {
	if req == nil || req.GetID() == 0 {
		return &pb.ArmorGirlWearAndTearEquipRsp{ErrorCode: errAGNull}
	}
	want := req.GetEquips()
	res, changed, affected := h.store.SetEquipOwners(uid, req.GetID(), want)
	switch res {
	case storage.EquipOwnerAGMissing:
		return &pb.ArmorGirlWearAndTearEquipRsp{ErrorCode: errAGNull}
	case storage.EquipOwnerEquipMissing:
		return &pb.ArmorGirlWearAndTearEquipRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_EquipIsNull)}
	case storage.EquipOwnerBadRequest:
		return &pb.ArmorGirlWearAndTearEquipRsp{ErrorCode: errAGLackMaterial}
	}

	// 回包：受影响战姬的完整 ARMORGIRLINFO + 归属变化装备的完整 EQUIP。
	rsp := &pb.ArmorGirlWearAndTearEquipRsp{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_Success)}
	for _, g := range affected {
		if ag, ok := h.store.FindPlayerArmorGirl(uid, g); ok && ag != nil {
			rsp.Info = append(rsp.Info, h.buildInfo(uid, ag))
		}
	}
	for _, e := range changed {
		if e == nil {
			continue
		}
		if pe, ok := h.store.FindEquip(uid, e.ID); ok && pe != nil {
			rsp.Equips = append(rsp.Equips, equipToPb(pe))
		}
	}
	log.Printf("[GROWTH] 4005 装备穿脱 uid=%d ag=%d 请求 %v 变更装备 %d 件 影响战姬 %v",
		uid, req.GetID(), want, len(rsp.Equips), affected)
	return rsp
}

// applySPRankSkillsOnCopy 在副本 ag 上执行 SP 战姬数据链升级的技能替换（05..10），
// 深拷贝 Skills 切片后再改写 ID 与 UpdateTime，避免提交失败时污染 store 内原对象。
func applySPRankSkillsOnCopy(ag *model.ArmorGirl, updateTime string) {
	if ag == nil || ag.Rank <= 0 || len(ag.Skills) == 0 {
		return
	}
	steps := config.SPRankSkillSteps(ag.TableID, ag.Rank)
	if len(steps) == 0 {
		return
	}
	cloned := make([]*model.ArmorGirlSkill, 0, len(ag.Skills))
	for _, sk := range ag.Skills {
		if sk == nil {
			continue
		}
		cp := *sk
		cloned = append(cloned, &cp)
	}
	ag.Skills = cloned
	for _, step := range steps {
		from, to := step[0], step[1]
		for _, sk := range ag.Skills {
			if sk.ID == from {
				sk.ID = to
				if updateTime != "" {
					sk.UpdateTime = updateTime
				}
				break
			}
		}
	}
}
