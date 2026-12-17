package storage

import (
	"fmt"
	"sort"
	"time"

	"server/config"

	"server/model"
	"server/pb"
)

// ============================================================================
// CmdID 4007 HangarExpansion（战姬机库扩容）的持久化。
//
// 规则来源（客户端 + 配表，已核实）：
//   - UI/UIAGStorage/UIAGStorageCtrl.lua:341-390 OnAddCapacityBtnClick / OnBuyConfirmClick：
//     step   = Systemconfig 99900061.data1 = 5      （每次扩充增加的容量）
//     消耗    = ItemcostData 66003947.moneyCost[1]   （itemid 1002 钻石，costnum 50 / step）
//     上限    = Systemconfig 99900060.data1 = 700    （战姬机库上限）
//     buyNum = 购买容量 / step，作为请求 HangarExpansion.times。
//   - Data/DataManager.lua:3064-3074：Success 时 AGDataManager.SetAGSize(msg.size)。
//
// 容量本身存放在 model.Player.AgBagSize（随玩家快照落库，登录 10002
// PlayerLoginGetInfo_S2C.armorGirls.size 同源读取），这里不新造存档通道。
// ============================================================================

// agBagSizeDefault 是改动前登录快照的硬编码容量（handler/login.go 曾写死 200），
// 老存档没有 ag_bag_size 键时沿用该值，保证已有玩家容量不倒退。
const agBagSizeDefault int32 = 200

// SkillRefreshMaxUses / SkillRefreshCooldownSeconds 来自 Systemconfig 99900181.data2
// = [1, 240, 1]：技能重置（4027）上限 1 次，每 240 小时恢复 1 次。
// 与客户端 UISkillUpgradeCtrl.GetResetCDText（:371-401）读同一份配置。
const (
	SkillRefreshMaxUses         int32 = 1
	SkillRefreshCooldownSeconds int32 = 240 * 3600
)

// GetPlayerSkillRefreshTimes 返回玩家技能重置使用记录（每项是某次已消耗次数的
// 到期 unix 秒）；未知玩家返回空非 nil 切片，语义同客户端 armorGirlRepository。
func (s *Store) GetPlayerSkillRefreshTimes(uid int32) []int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil || len(player.SkillRefreshTimes) == 0 {
		return []int32{}
	}
	return append([]int32(nil), player.SkillRefreshTimes...)
}

// SkillResetAvailable 按客户端口径算当前可用重置次数：
// 可用 = 上限 - 未到期记录数（<= now 的记录已恢复，计为可用）。
func (s *Store) SkillResetAvailable(uid int32, now int64, maxUses int32) (int32, []int32) {
	times := s.GetPlayerSkillRefreshTimes(uid)
	future := int32(0)
	for _, t := range times {
		if int64(t) > now {
			future++
		}
	}
	available := maxUses - future
	if available < 0 {
		available = 0
	}
	return available, times
}

// ConsumeSkillRefresh 在单锁内清理已到期记录并消耗一次重置额度：
// 未到期记录数达到上限时返回 false 且零改档；成功则追加 now+cooldown 到期戳并落盘。
func (s *Store) ConsumeSkillRefresh(uid int32, now int64, cooldownSeconds, maxUses int32) (bool, []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return false, []int32{}
	}
	kept := make([]int32, 0, len(player.SkillRefreshTimes)+1)
	for _, t := range player.SkillRefreshTimes {
		if int64(t) > now {
			kept = append(kept, t)
		}
	}
	if int32(len(kept)) >= maxUses {
		player.SkillRefreshTimes = kept
		return false, kept
	}
	expiry := now + int64(cooldownSeconds)
	if expiry > 2147483647 {
		expiry = 2147483647
	}
	kept = append(kept, int32(expiry))
	player.SkillRefreshTimes = kept
	s.savePlayerLocked(uid)
	return true, append([]int32(nil), kept...)
}

// ArmorGirlSkillResetResult 是 4027 技能重置提交结果（storage 不依赖业务错误码）。
type ArmorGirlSkillResetResult int

const (
	ArmorGirlSkillResetOK ArmorGirlSkillResetResult = iota
	ArmorGirlSkillResetMissing
	ArmorGirlSkillResetNoSkill
	ArmorGirlSkillResetNoLevel
	ArmorGirlSkillResetLevelMismatch
	ArmorGirlSkillResetNoRefresh
	ArmorGirlSkillResetLackCost
)

// CommitArmorGirlSkillReset（4027）在同一把写锁内完成技能重置的全部校验与写入：
// 复核实例归属 -> 目标技能存在 -> 当前等级 > 1 且与 handler 计算时快照一致 ->
// 重置次数未达上限 -> 全部费用足够；然后一次性扣费 -> 技能等级回 1 ->
// 发放返还材料 -> 追加本次次数到期记录 -> 统一落盘。
// 任一复核失败都在任何写入之前返回，资源/技能/次数均保持不变（不先单独落次数）。
// 费用与返还均由 handler 依真实配表算好后传入（storage 不读配置）。
func (s *Store) CommitArmorGirlSkillReset(uid, guid, skillID, expectLevel int32, now int64, cooldownSeconds, maxUses int32, updateTime string, returns, costs []*pb.Reward) (ArmorGirlSkillResetResult, *model.ArmorGirl, []int32, []*model.PlayerItem) {
	s.mu.Lock()
	defer s.mu.Unlock()

	player := s.players[uid]
	if player == nil {
		return ArmorGirlSkillResetMissing, nil, nil, nil
	}
	target, ok := s.findPlayerArmorGirlLocked(uid, guid)
	if !ok || target == nil {
		return ArmorGirlSkillResetMissing, nil, nil, nil
	}
	var skill *model.ArmorGirlSkill
	for _, sk := range target.Skills {
		if sk != nil && sk.ID == skillID {
			skill = sk
			break
		}
	}
	if skill == nil {
		return ArmorGirlSkillResetNoSkill, nil, nil, nil
	}
	if skill.Level <= 1 {
		return ArmorGirlSkillResetNoLevel, nil, nil, nil
	}
	if expectLevel > 0 && skill.Level != expectLevel {
		return ArmorGirlSkillResetLevelMismatch, nil, nil, nil
	}

	kept := make([]int32, 0, len(player.SkillRefreshTimes)+1)
	for _, t := range player.SkillRefreshTimes {
		if int64(t) > now {
			kept = append(kept, t)
		}
	}
	if maxUses <= 0 || int32(len(kept)) >= maxUses {
		player.SkillRefreshTimes = kept
		return ArmorGirlSkillResetNoRefresh, nil, kept, nil
	}

	// 全部费用先校验后扣除：任一不足都在改动前返回。
	nowUnix := time.Now().Unix()
	for _, c := range costs {
		if c == nil || c.GetCount() <= 0 {
			continue
		}
		if !s.hasCurrencyAtLocked(uid, c.GetDefId(), int64(c.GetCount()), nowUnix) {
			return ArmorGirlSkillResetLackCost, nil, kept, nil
		}
	}
	for _, c := range costs {
		if c == nil || c.GetCount() <= 0 {
			continue
		}
		s.deductCurrencyAtLocked(uid, c.GetDefId(), int64(c.GetCount()), nowUnix)
	}

	// 技能回退到 1 级并发放返还材料（返还由调用方依配表给出）。
	skill.Level = 1
	skill.UpdateTime = updateTime
	target.UpdateTime = updateTime
	expiry := now + int64(cooldownSeconds)
	if expiry > 2147483647 {
		expiry = 2147483647
	}
	kept = append(kept, int32(expiry))
	player.SkillRefreshTimes = kept
	_, items := s.GrantRewardsLocked(uid, returns)
	s.savePlayerLocked(uid)

	snapshot := *target
	return ArmorGirlSkillResetOK, &snapshot, append([]int32(nil), kept...), items
}

// AgBagSize 返回玩家当前战姬机库容量；未知玩家/老存档返回默认 200。
func (s *Store) AgBagSize(uid int32) int32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil || player.AgBagSize <= 0 {
		return agBagSizeDefault
	}
	return player.AgBagSize
}

// CommitAgBagExpansion 复用 4008 CommitEquipBagExpansion 的同构提交路径：
// 单锁内复核 times/step/maximum 与上限，整体校验费用后一次性扣除，再写容量并落盘。
// 任一失败都在扣费前返回，不产生部分扣除/半写入。
func (s *Store) CommitAgBagExpansion(uid, times, step, maximum int32, costs []WorkshopCost) (WorkshopFailure, int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return WorkshopPlayerMissing, 0
	}
	current := player.AgBagSize
	if current <= 0 {
		current = agBagSizeDefault
	}
	if times <= 0 || step <= 0 || maximum <= 0 {
		return WorkshopInvalid, current
	}
	next64 := int64(current) + int64(times)*int64(step)
	if current >= maximum || next64 > int64(maximum) {
		return WorkshopInvalid, current
	}
	normalized, ok := normalizeWorkshopCosts(costs)
	if !ok {
		return WorkshopInvalid, current
	}
	for _, cost := range normalized {
		if s.currencyBalanceLocked(uid, cost.ItemID) < cost.Count {
			return WorkshopResourcesMissing, current
		}
	}
	if !s.deductWorkshopCostsLocked(uid, normalized) {
		return WorkshopResourcesMissing, current
	}
	player.AgBagSize = int32(next64)
	s.savePlayerLocked(uid)
	return WorkshopOK, player.AgBagSize
}

// ============================================================================
// CmdID 4016 ArmorGirlSale（战姬出售/分解）的持久化。
//
// 规则来源（客户端 + 配表，已核实）：
//   - 请求 saleArmorGirl 是战姬**实例 id**（model.ArmorGirl.GUID）：UIAGSaleCtrl.lua:435-439
//     用 m_saleList[i].serverData.id 组包，RequestCenter.lua:728-734 原样 append。
//   - 返还：ArmorgirlData_Xls.rewards 指向 ItemcostData_Xls 一行（样本 10000001 -> 66300204，
//     note="战姬贩卖"，moneyCost=[{1001 金币,300},{1022,1}]），逐只累加；本函数只负责
//     把 handler 算好的返还真实入账（不走静态返回值）。
//   - 客户端 DataManager.lua:2115-2126 成功后 LocalDelete(msg.saleArmorGirl) 并展示 msg.reward，
//     故回包必须带回真实删除的实例 id 与返还列表。
// ============================================================================

// ArmorGirlSaleCommit 是 4016 出售提交结果（storage 不依赖业务错误码，由 handler 翻译）。
type ArmorGirlSaleCommit int

const (
	// ArmorGirlSaleOK 表示删除 + 发奖 + 落盘全部完成。
	ArmorGirlSaleOK ArmorGirlSaleCommit = iota
	// ArmorGirlSaleMissing 表示请求里有不属于该玩家（或已不存在）的战姬实例。
	ArmorGirlSaleMissing
	// ArmorGirlSaleInvalid 表示请求为空、含重复 id 或非法 id。
	ArmorGirlSaleInvalid
	// ArmorGirlSaleInHome 表示请求里包含正驻留在母舰房间中的战姬（不可退役）。
	ArmorGirlSaleInHome
	// ArmorGirlSaleLocked 表示请求里包含已锁定的战姬（不可退役）。
	ArmorGirlSaleLocked
	// ArmorGirlSaleHasEquip 表示请求里包含穿戴装备的战姬（不可退役）。
	ArmorGirlSaleHasEquip
	// ArmorGirlSaleInExpedition 表示请求里包含正在执行远征任务的战姬（不可退役）。
	ArmorGirlSaleInExpedition
	// ArmorGirlSaleInPVP 表示请求里包含处于演习防守编队中的战姬（不可退役）。
	ArmorGirlSaleInPVP
)

// CommitArmorGirlSale 在单锁内完成 4016 的真实删除与发放：
//  1. 复核每个实例仍属于该玩家（任一缺失 -> 零改动返回 Missing，不删不发）；
//  2. 从机库移除实例，并清掉编队里指向它的出战槽位/支援位（删了战姬不能留悬挂引用）；
//  3. GrantRewardsLocked 按 handler 依配表展开的返还真实入账（1001 金币等走货币，其余入背包）；
//  4. 统一落盘。
//
// 返回值第二个是实际被删除的实例 id 列表，供回包 saleArmorGirl 使用。
func (s *Store) CommitArmorGirlSale(uid int32, guids []int32, rewards []*pb.Reward) (ArmorGirlSaleCommit, []int32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	failure, deleted := s.commitArmorGirlSaleLocked(uid, guids, rewards)
	if failure != ArmorGirlSaleOK {
		return failure, nil
	}
	s.savePlayerLocked(uid)
	return ArmorGirlSaleOK, deleted
}

// commitArmorGirlSaleLocked 是 CommitArmorGirlSale 的锁内主体（t211 抽出）。
//
// 抽出的原因：代理作战「自动退役战姬」（3005）在结算那一把锁内退役本轮
// 刚入手的低星战姬，避免玩家中途看到它们进机库又被删。
// Caller must hold s.mu；不落盘。
func (s *Store) commitArmorGirlSaleLocked(uid int32, guids []int32, rewards []*pb.Reward) (ArmorGirlSaleCommit, []int32) {
	if len(guids) == 0 {
		return ArmorGirlSaleInvalid, nil
	}
	seen := make(map[int32]bool, len(guids))
	for _, g := range guids {
		if g <= 0 || seen[g] {
			return ArmorGirlSaleInvalid, nil
		}
		seen[g] = true
		ag, ok := s.findPlayerArmorGirlLocked(uid, g)
		if !ok || ag == nil {
			return ArmorGirlSaleMissing, nil
		}
		if ag.IsLock {
			return ArmorGirlSaleLocked, nil
		}
		if len(WornEquipIDsFrom(s.playerEquips[uid], g)) > 0 {
			return ArmorGirlSaleHasEquip, nil
		}
		if s.armorGirlHomeRoomIDLocked(uid, g) > 0 {
			return ArmorGirlSaleInHome, nil
		}
		if s.isArmorGirlInActiveExpeditionLocked(uid, g) {
			return ArmorGirlSaleInExpedition, nil
		}
		if s.isArmorGirlInPVPDefendLocked(uid, g) {
			return ArmorGirlSaleInPVP, nil
		}
	}
	s.migrateSuperCatBallsLocked(uid)
	ballByID := s.playerSuperCatBalls[uid]
	kept := make([]*model.ArmorGirl, 0, len(s.playerArmorGirls[uid]))
	removedTables := make(map[int32]bool, len(guids))
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && seen[ag.GUID] {
			removedTables[ag.TableID] = true
			s.unbindSuperCatBallOfAGLocked(ballByID, ag)
			continue
		}
		kept = append(kept, ag)
	}
	s.playerArmorGirls[uid] = kept
	// 防御性清理任何仍指向已删除战姬的装备归属（如 ID==0 历史脏项），确保绝不遗留悬挂 AgID。
	if equips := s.playerEquips[uid]; len(equips) > 0 {
		for i, pe := range equips {
			if pe != nil && seen[pe.AgID] {
				cp := *pe
				cp.AgID = 0
				equips[i] = &cp
			}
		}
	}
	// 统一清理编队出战位、主界面看板以及母舰房间对已删除战姬的悬挂引用；
	// Assist 槽位仅在 4016 历史上按实例 GUID 过滤以保持既有兼容。
	for _, f := range s.playerFormations[uid] {
		if f == nil {
			continue
		}
		for i, assist := range f.Assist {
			if seen[assist] {
				f.Assist[i] = 0
			}
		}
	}
	s.clearFormationRefsLocked(uid, seen, removedTables)
	s.GrantRewardsLocked(uid, rewards)
	deleted := make([]int32, 0, len(guids))
	deleted = append(deleted, guids...)
	return ArmorGirlSaleOK, deleted
}

// ============================================================================
// CmdID 4026 ArmorGirlChangeFashion（战姬换时装）的持久化。
//
// 规则来源（客户端 + 配表，已核实）：
//   - 请求 armorGirlId 是战姬**实例 id**（model.ArmorGirl.GUID）：客户端
//     RequestCenter.lua:886-891 SendMsg_ChangeFashion(agId, fashionId) 原样填入；
//     DataManager.lua:3523-3534 OnFashionChangeCallBack 仅在 errorCode == Success 时
//     AGDataManager.UpdateData(msg.armorGirl) —— 客户端是整对象替换，回包必须是换装后完整信息。
//   - fashionId 是 ShowagData_Xls 主键；默认时装 ArmorgirlData.showAG 与 tableID*10 同源
//     （storage/store.go 初始化 10000001 -> 100000010；network/tcp_server.go:4179 同样 tableID*10），
//     故「是否属于这只战姬」用 fashionId/10 == tableID 判定（跨战姬时装拒绝穿戴）。
//   - 落点：model.ArmorGirl.FashionID（json:"fashion_id"），随玩家快照落库；
//     登录 10002 的 armorGirls[].fashionId（handler/login.go:434）与
//     agFashions（handler/login_fashion_handbook.go:22 buildPlayerFashions）读同一字段，
//     因此真实写盘 + 冷加载即可恢复，不需要额外 NTF（回包 armorGirl 即完整状态）。
// ============================================================================

// ArmorGirlFashionCommit 是 4026 换装提交结果（storage 不依赖业务错误码，由 handler 翻译）。
type ArmorGirlFashionCommit int

const (
	// ArmorGirlFashionOK 表示时装已写入目标战姬并落盘。
	ArmorGirlFashionOK ArmorGirlFashionCommit = iota
	// ArmorGirlFashionMissing 表示实例不存在或不属于该玩家。
	ArmorGirlFashionMissing
	// ArmorGirlFashionInvalid 表示 fashionId 非法（<=0）。
	ArmorGirlFashionInvalid
)

// SetArmorGirlFashion 在单锁内复核实例归属后写入 fashionId 与 updateTime，并统一落盘。
// 归属/配表校验由 handler 依配表完成（storage 不读配置），这里只做存在性复核防越权。
// ArmorGirlRankResetResult 是 4028 数据链重置的提交结果。
type ArmorGirlRankResetResult int

const (
	ArmorGirlRankResetOK ArmorGirlRankResetResult = iota
	ArmorGirlRankResetMissing
	ArmorGirlRankResetNoRank
	ArmorGirlRankResetNoDiamond
)

// CommitArmorGirlRankReset（4028）在同一把写锁内复核归属 / Rank>0 / 钻石，
// 然后扣钻石 -> Rank=0 -> 追加返还素材实例 -> 落盘。任一复核失败零改动。
func (s *Store) CommitArmorGirlRankReset(uid, guid, diamond int32, updateTime string, restores []*model.ArmorGirl) (ArmorGirlRankResetResult, *model.ArmorGirl, []*model.ArmorGirl) {
	s.mu.Lock()
	defer s.mu.Unlock()

	target, ok := s.findPlayerArmorGirlLocked(uid, guid)
	if !ok || target == nil {
		return ArmorGirlRankResetMissing, nil, nil
	}
	if target.Rank <= 0 {
		return ArmorGirlRankResetNoRank, nil, nil
	}
	if diamond > 0 {
		player := s.players[uid]
		if player == nil || player.Diamond < diamond {
			return ArmorGirlRankResetNoDiamond, nil, nil
		}
		player.Diamond -= diamond
	}
	target.Rank = 0
	target.UpdateTime = updateTime
	made := make([]*model.ArmorGirl, 0, len(restores))
	for _, inst := range restores {
		if inst == nil {
			continue
		}
		inst.GUID = s.allocAGUID()
		inst.PlayerUID = uid
		inst.UpdateTime = updateTime
		if inst.Equips == nil {
			inst.Equips = []int32{0, 0, 0, 0, 0, 0}
		}
		s.playerArmorGirls[uid] = append(s.playerArmorGirls[uid], inst)
		made = append(made, inst)
	}
	// 4028 清了目标的数据链、并新建了返还实例 ⇒ 战力全部同源刷新（回包直接用）。
	s.refreshCombatLocked(target)
	for _, inst := range made {
		s.refreshCombatLocked(inst)
	}
	s.savePlayerLocked(uid)
	return ArmorGirlRankResetOK, target, made
}

func (s *Store) SetArmorGirlFashion(uid, guid, fashionID int32, updateTime string) (*model.ArmorGirl, ArmorGirlFashionCommit) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ag, ok := s.findPlayerArmorGirlLocked(uid, guid)
	if !ok || ag == nil {
		return nil, ArmorGirlFashionMissing
	}
	if fashionID <= 0 {
		return nil, ArmorGirlFashionInvalid
	}
	ag.FashionID = fashionID
	ag.UpdateTime = updateTime
	s.savePlayerLocked(uid)
	snapshot := *ag
	return &snapshot, ArmorGirlFashionOK
}

// ============================================================================
// CmdID 4029 ArmorGirlReturn（战姬重置/回退）的持久化。
//
// 规则来源（客户端 + 配表，已核实）：
//   - I18nData_Xls_1.lua:11158 ag_reset_tip：星阶回退至原始星阶、等级回退至 1 级、
//     数据链（Rank）清零、技能等级清零，并获得返还。
//   - 客户端门控 UIAGInfo_InfoTabCtrl.lua:742-770 依次拒绝：锁定 / 穿戴装备 /
//     主界面展示组 / 编队 中的战姬；本文件提供后两者的服务端同源判定。
//   - 两段式：confirm=0 只做预览（零改档），confirm=1 才真正重置 + 返还
//     （UIAGInfo_InfoTabCtrl.lua:770 / UIAGInfoCtrl.lua:1258-1260）。
//
// 【能力边界（如实标注，不造假状态）】
//   - 战姬科技等级（AwakeLevel）：I18nData_Xls_1.lua:11158 ag_reset_tip 明确
//     「科技等级清零」，4013 消耗来自 AwakeData_Xls.cost（仅消耗科技密钥道具）；
//     4029 清零 ag.AwakeLevel、回退 AwakeData.main=="skill" 替换的技能 ID，并返还
//     1..AwakeLevel 各级固定消耗道具。全局玩家科技树（TechTreeInfo 4033/4035）不受影响。
//   - 升星狗粮数量：AgstarData_Xls 只有 hpGrow/atkGrow/defGrow（无消耗列），
//     4036 每阶狗粮数完全由客户端 usedId 决定且服务端不落账，因此
//     "每阶消耗几份"不可从现存状态反推——本接口不虚构狗粮返还（见 handler 注释）。
// ============================================================================

// ArmorGirlResetResult 是 4029 重置提交结果（storage 不依赖业务错误码）。
type ArmorGirlResetResult int

const (
	// ArmorGirlResetOK 表示重置 + 返还 + 落盘全部完成。
	ArmorGirlResetOK ArmorGirlResetResult = iota
	// ArmorGirlResetMissing 表示实例不存在或不属于该玩家。
	ArmorGirlResetMissing
	// ArmorGirlResetBlocked 表示命中客户端同源门控（锁定/展示组/编队），零改动。
	ArmorGirlResetBlocked
)

// ArmorGirlResetPlan 是 handler 已依配表算好的重置目标与返还（storage 不读配置）。
type ArmorGirlResetPlan struct {
	Level          int32
	CurExp         int32
	MaxExp         int32
	Star           int32
	AwakeLevel     int32
	Rank           int32
	SkillLevel     int32
	SkillIDRestore map[int32]int32
	UpdateTime     string
	// Gold 是返还的金币（直接入账 player.Gold，无需经过货币道具 id）。
	Gold int64
	// Rewards 是返还的道具/货币（GrantRewardsLocked 真实入账）。
	Rewards []*pb.Reward
	// Restores 是以"合法新实例"代表的返还战姬素材（GUID 由 storage 分配）。
	Restores []*model.ArmorGirl
}

// agInFormationLocked 判定实例是否在任意编队的出战位或支援位。调用方须持锁。
func (s *Store) agInFormationLocked(uid, guid int32) bool {
	if guid <= 0 {
		return false
	}
	for _, f := range s.playerFormations[uid] {
		if f == nil {
			continue
		}
		for _, slot := range f.Slots {
			if slot != nil && slot.ArmorGirlGUID == guid {
				return true
			}
		}
		for _, assist := range f.Assist {
			if assist == guid {
				return true
			}
		}
	}
	return false
}

// agInShowGroupLocked 判定实例是否在主界面展示组（DIYGroup.ArmorGirlID）。
// 客户端 CheckIsShowId(agId) 判的就是这一组（model.DIYGroup，随快照落库）。
func (s *Store) agInShowGroupLocked(uid, guid int32) bool {
	if guid <= 0 {
		return false
	}
	for _, g := range s.playerDIYGroups[uid] {
		if g != nil && g.ArmorGirlID == guid {
			return true
		}
	}
	return false
}

// AGInFormation 是 4029 门控的只读入口（编队中的战姬不能重置）。
func (s *Store) AGInFormation(uid, guid int32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agInFormationLocked(uid, guid)
}

// AGInShowGroup 是 4029 门控的只读入口（主界面展示组中的战姬不能重置）。
func (s *Store) AGInShowGroup(uid, guid int32) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.agInShowGroupLocked(uid, guid)
}

// CommitArmorGirlReset 在单锁内复核门控后执行 4029：
//  1. 复核实例归属、锁定、编队/展示组引用（任一命中 -> 零改动 Blocked）；
//  2. 写回 handler 算好的基线（等级/经验/星阶/数据链/技能等级）；
//  3. GrantRewardsLocked 真实发放返还道具；
//  4. 以新实例（新 GUID、基线技能等级）落地返还的战姬素材；
//  5. 统一落盘。
//
// 返回重置后的目标快照与新建实例列表，供回包 returnedArmorGirls 使用。
func (s *Store) CommitArmorGirlReset(uid, guid int32, plan *ArmorGirlResetPlan) (ArmorGirlResetResult, *model.ArmorGirl, []*model.ArmorGirl) {
	if plan == nil || guid <= 0 {
		return ArmorGirlResetMissing, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	ag, ok := s.findPlayerArmorGirlLocked(uid, guid)
	if !ok || ag == nil {
		return ArmorGirlResetMissing, nil, nil
	}
	if ag.IsLock || s.agInFormationLocked(uid, guid) || s.agInShowGroupLocked(uid, guid) || s.isArmorGirlInPVPDefendLocked(uid, guid) {
		return ArmorGirlResetBlocked, nil, nil
	}

	s.migrateSuperCatBallsLocked(uid)
	s.unbindSuperCatBallOfAGLocked(s.playerSuperCatBalls[uid], ag)

	ag.Level = plan.Level
	ag.CurExp = plan.CurExp
	ag.MaxExp = plan.MaxExp
	ag.Star = plan.Star
	ag.AwakeLevel = plan.AwakeLevel
	ag.Rank = plan.Rank
	ag.UpdateTime = plan.UpdateTime
	for _, sk := range ag.Skills {
		if sk != nil {
			if origID, ok := plan.SkillIDRestore[sk.ID]; ok && origID > 0 {
				sk.ID = origID
			}
			sk.Level = plan.SkillLevel
			sk.UpdateTime = plan.UpdateTime
		}
	}

	if len(plan.Rewards) > 0 {
		s.GrantRewardsLocked(uid, plan.Rewards)
	}
	if plan.Gold > 0 {
		if player := s.players[uid]; player != nil {
			player.Gold += plan.Gold
		}
	}

	created := make([]*model.ArmorGirl, 0, len(plan.Restores))
	for _, base := range plan.Restores {
		if base == nil {
			continue
		}
		inst := *base
		inst.GUID = s.allocAGUID()
		inst.PlayerUID = uid
		inst.UpdateTime = plan.UpdateTime
		skills := make([]*model.ArmorGirlSkill, 0, len(base.Skills))
		for _, sk := range base.Skills {
			if sk == nil {
				continue
			}
			skills = append(skills, &model.ArmorGirlSkill{ID: sk.ID, Level: plan.SkillLevel, UpdateTime: plan.UpdateTime})
		}
		inst.Skills = skills
		s.playerArmorGirls[uid] = append(s.playerArmorGirls[uid], &inst)
		created = append(created, &inst)
	}

	// 4029 把目标打回基线、并新建了返还实例 ⇒ 战力同源刷新。
	// 必须发生在 snapshot 之前，否则回包 combat 还是旧值。
	s.refreshCombatLocked(ag)
	for _, inst := range created {
		s.refreshCombatLocked(inst)
	}
	s.savePlayerLocked(uid)
	snapshot := *ag
	return ArmorGirlResetOK, &snapshot, created
}

// ============================================================================
// CmdID 4033 TechTreeGetReward（科技树星级奖励领取）的持久化。
//
// 规则依据（客户端 + 配表，已核实）：
//   - 奖励行 TechtreestarrewardData_Xls{id, starLevel, reward[{itemid,rewardnum}], unlockNode[]}；
//   - 门槛 HandbookDataManager.GetTechTreeRewardState(rewardId, curStarNum)：
//     curStarNum < starLevel -> 不可领；已领(receivedRewardId) -> 3；否则可领；
//   - curStarNum 口径 UIHb_TechTreeDetailCtrl.lua:134-139 /
//     UIHb_TechTreeDetailRightCtrl.lua:116-121：遍历该树节点 agId，累加玩家在该战姬上
//     已达的最高星级（maxStar，未拥有记 0）；
//   - 领奖后客户端 UpdateTechTreeData 把 reward.unlockNode 并入 m_UnlockedNode 并记
//     receivedRewardId —— 服务端在同一把锁内写 Player.TechTrees/TechTreeReceivedRewardIDs。
//
// 所有拒绝路径都在写任何状态之前返回（零改动）；成功路径「发奖 + 记已领 + 并入节点 +
// 落盘」同锁一次完成，避免先记已领再另外发奖。
// ============================================================================

// TechTreeRewardOutcome 是 4033 领奖提交的终态；非 OK 一律零改动。
type TechTreeRewardOutcome int32

const (
	TechTreeRewardOK          TechTreeRewardOutcome = iota
	TechTreeRewardTreeMissing                       // 树/奖励行不存在，或奖励不属于该树 starRewards
	TechTreeRewardNotInTree
	TechTreeRewardStarNotEnough // 当前星级未达 starLevel
	TechTreeRewardAlreadyClaimed
)

// TechTreeStarNum 返回玩家在某棵科技树上的当前星级（客户端同口径）。
func (s *Store) TechTreeStarNum(uid, treeID int32) int32 {
	cfg, err := config.GetAGGrowth()
	if err != nil || cfg == nil {
		return 0
	}
	tree, ok := cfg.TechTree(treeID)
	if !ok {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	player := s.players[uid]
	if player == nil {
		return 0
	}
	return s.techTreeStarNumLocked(cfg, player, tree)
}

// techTreeStarNumLocked 复刻客户端 m_StarNum 累加口径：树的全部节点（rootNode 起
// 沿 childNode 图遍历，去重）中，每个节点 agId 取玩家历史已达的最高星级
// （与客户端 UIHb_TechTreeDetailCtrl.lua:139 PlayerDataManager.GetPlayerAGStat(agId).maxStar 一致）。
func (s *Store) techTreeStarNumLocked(cfg *config.AGGrowth, player *model.Player, tree *config.TechTreeConfig) int32 {
	maxStar := s.playerStatMapLocked(player.UID)
	var total int32
	for _, node := range techTreeNodes(cfg, tree) {
		if node.AGID <= 0 {
			continue
		}
		total += maxStar[node.AGID]
	}
	return total
}

// techTreePlayerOwnsAGLocked 检查玩家图鉴/持有记录是否拥有指定战姬或支援战姬（对齐客户端
// UIHb_TechTreeDetailCtrl.lua:401-405,547-551：HANDBOOK_TYPE.AG || HANDBOOK_TYPE.SUPPORT_AG）。
// 兼容老存档幂等：同时认可当前持有战姬、历史最高星级记录（含曾拥有后出售）、支援战姬列表及持久化图鉴组。
func (s *Store) techTreePlayerOwnsAGLocked(uid, agID int32) bool {
	if s == nil || uid <= 0 || agID <= 0 {
		return false
	}
	for _, ag := range s.playerArmorGirls[uid] {
		if ag != nil && ag.TableID == agID {
			return true
		}
	}
	if stats := s.playerStatMapLocked(uid); stats[agID] > 0 {
		return true
	}
	for _, sg := range s.playerSupportGirls[uid] {
		if sg != nil && sg.ID == agID {
			return true
		}
	}
	if hb := s.playerHandbook[uid]; len(hb) > 0 {
		if gid, ok := config.HandbookAGGroupIDForTableID(agID); ok && hb[gid] != nil {
			return true
		}
		if gid, ok := config.HandbookSupportGroupIDForID(agID); ok && hb[gid] != nil {
			return true
		}
	}
	return false
}

// techTreeDefaultUnlockedNodes 返回一棵已开放科技树中默认解锁的文件节点 ID（升序）：
// 仅包含 agId == 0 且 unlockStarNum <= 0 的可达文件节点；
// 若节点配置了 UnLockAgId / UnLockAgNum > 0（如 id=7,8,9,29），必须满足图鉴/持有数量 >= UnLockAgNum
// （对齐客户端 UIHb_TechTreeDetailCtrl.lua:400-407,546-553）。
// 注意：tree 2/5/6/8 的 rootNode 自身带有 unlockStarNum > 0（12/18 星），必须随 4033 领奖解锁，不可按 rootNode 盲目放行。
func techTreeDefaultUnlockedNodes(cfg *config.AGGrowth, tree *config.TechTreeConfig, ownsAG func(int32) bool) []int32 {
	if cfg == nil || tree == nil || tree.Open != 1 || len(tree.RootNode) == 0 {
		return nil
	}
	var out []int32
	for _, node := range techTreeNodes(cfg, tree) {
		if node == nil || node.AGID != 0 || node.UnlockStarNum > 0 {
			continue
		}
		if node.UnLockAgNum > 0 && len(node.UnLockAgID) > 0 {
			if ownsAG == nil {
				continue
			}
			var owned int32
			seen := make(map[int32]bool, len(node.UnLockAgID))
			for _, agID := range node.UnLockAgID {
				if agID <= 0 || seen[agID] {
					continue
				}
				seen[agID] = true
				if ownsAG(agID) {
					owned++
				}
			}
			if owned < node.UnLockAgNum {
				continue
			}
		}
		out = append(out, node.ID)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// techTreeNodes 返回一棵科技树的全部节点（rootNode 起 BFS，去重）。
func techTreeNodes(cfg *config.AGGrowth, tree *config.TechTreeConfig) []*config.TechTreeNodeConfig {
	seen := map[int32]bool{}
	var out []*config.TechTreeNodeConfig
	queue := append([]int32(nil), tree.RootNode...)
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		if seen[id] {
			continue
		}
		seen[id] = true
		node, ok := cfg.TechTreeNode(id)
		if !ok {
			continue
		}
		out = append(out, node)
		queue = append(queue, node.ChildNode...)
	}
	return out
}

// CommitTechTreeReward 在单锁内完成 4033 的全部校验、发奖与状态落盘。
// 返回真实发放的奖励列表（仅 OK 时非空），供 4033 回包 rewards 使用。
func (s *Store) CommitTechTreeReward(uid, treeID, rewardID int32) (TechTreeRewardOutcome, []*pb.Reward, error) {
	cfg, err := config.GetAGGrowth()
	if err != nil {
		return TechTreeRewardTreeMissing, nil, err
	}
	tree, ok := cfg.TechTree(treeID)
	if !ok {
		return TechTreeRewardTreeMissing, nil, nil
	}
	row, ok := cfg.TechTreeReward(rewardID)
	if !ok || !techTreeContainsInt32(tree.StarRewards, rewardID) {
		return TechTreeRewardNotInTree, nil, nil
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	player := s.players[uid]
	if player == nil {
		return TechTreeRewardTreeMissing, nil, fmt.Errorf("player %d not loaded", uid)
	}
	if techTreeContainsInt32(player.TechTreeReceivedRewardIDs, rewardID) {
		return TechTreeRewardAlreadyClaimed, nil, nil
	}
	if s.techTreeStarNumLocked(cfg, player, tree) < row.StarLevel {
		return TechTreeRewardStarNotEnough, nil, nil
	}

	granted := make([]*pb.Reward, 0, len(row.Reward))
	for _, entry := range row.Reward {
		if entry.RewardNum <= 0 || entry.ItemID <= 0 {
			continue
		}
		defID, count := entry.ItemID, entry.RewardNum
		granted = append(granted, &pb.Reward{DefId: &defID, Count: &count})
	}
	if len(granted) > 0 {
		s.GrantRewardsLocked(uid, granted)
	}

	player.TechTreeReceivedRewardIDs = append(player.TechTreeReceivedRewardIDs, rewardID)
	ownsAG := func(agID int32) bool { return s.techTreePlayerOwnsAGLocked(uid, agID) }
	state := ensureTechTreeLocked(player, treeID, techTreeDefaultUnlockedNodes(cfg, tree, ownsAG))
	for _, nodeID := range row.UnlockNode {
		if !techTreeContainsInt32(state.UnlockID, nodeID) {
			state.UnlockID = append(state.UnlockID, nodeID)
		}
	}
	s.savePlayerLocked(uid)
	return TechTreeRewardOK, granted, nil
}

// ensureTechTreeLocked 取（或创建）玩家的某棵树进度，并确保默认 0 星文件节点已并入。
func ensureTechTreeLocked(player *model.Player, treeID int32, defaultNodes []int32) *model.TechTreeState {
	for _, t := range player.TechTrees {
		if t != nil && t.ID == treeID {
			for _, nodeID := range defaultNodes {
				if !techTreeContainsInt32(t.UnlockID, nodeID) {
					t.UnlockID = append(t.UnlockID, nodeID)
				}
			}
			return t
		}
	}
	state := &model.TechTreeState{ID: treeID}
	for _, nodeID := range defaultNodes {
		if !techTreeContainsInt32(state.UnlockID, nodeID) {
			state.UnlockID = append(state.UnlockID, nodeID)
		}
	}
	player.TechTrees = append(player.TechTrees, state)
	return state
}

func techTreeContainsInt32(list []int32, want int32) bool {
	for _, v := range list {
		if v == want {
			return true
		}
	}
	return false
}

// TechTreeInfo 按玩家存档与配表组装 10002/4035/4038 的 TECHTREEINFO：
//   - receivedRewardId 来自 Player.TechTreeReceivedRewardIDs；
//   - trees{id, unlockId} 幂等合并：
//     1) 全部已开放科技树中 agId == 0 && unlockStarNum <= 0 的默认文件节点（老/新存档均自动可读，避免客户端弹「获得0颗星后即可解锁」）；
//     2) 已领取奖励 TechTreeReceivedRewardIDs 对应配表的 unlockNode；
//     3) 存档中已持久化的 Player.TechTrees；
//   - 未领取/无解锁时仍返回非 nil 空列表（Msg.proto:836-839 契约）。
func (s *Store) TechTreeInfo(uid int32) *pb.TechTreeInfo {
	cfg, _ := config.GetAGGrowth()

	s.mu.RLock()
	defer s.mu.RUnlock()
	info := &pb.TechTreeInfo{
		ReceivedRewardId: []int32{},
		Trees:            []*pb.TechTree{},
	}
	player := s.players[uid]
	if player == nil {
		return info
	}
	info.ReceivedRewardId = append(info.ReceivedRewardId, player.TechTreeReceivedRewardIDs...)

	claimedSet := make(map[int32]bool, len(player.TechTreeReceivedRewardIDs))
	for _, rid := range player.TechTreeReceivedRewardIDs {
		claimedSet[rid] = true
	}

	merged := make(map[int32]map[int32]bool)
	addUnlock := func(treeID, nodeID int32) {
		if treeID <= 0 || nodeID <= 0 {
			return
		}
		set := merged[treeID]
		if set == nil {
			set = make(map[int32]bool)
			merged[treeID] = set
		}
		set[nodeID] = true
	}

	if cfg != nil {
		ownsAG := func(agID int32) bool { return s.techTreePlayerOwnsAGLocked(uid, agID) }
		for _, tree := range cfg.TechTrees() {
			if tree == nil || tree.Open != 1 {
				continue
			}
			for _, nodeID := range techTreeDefaultUnlockedNodes(cfg, tree, ownsAG) {
				addUnlock(tree.ID, nodeID)
			}
			for _, rid := range tree.StarRewards {
				if !claimedSet[rid] {
					continue
				}
				if row, ok := cfg.TechTreeReward(rid); ok && row != nil {
					for _, nodeID := range row.UnlockNode {
						addUnlock(tree.ID, nodeID)
					}
				}
			}
		}
	}

	for _, st := range player.TechTrees {
		if st == nil || st.ID <= 0 {
			continue
		}
		if merged[st.ID] == nil {
			merged[st.ID] = make(map[int32]bool)
		}
		for _, nodeID := range st.UnlockID {
			addUnlock(st.ID, nodeID)
		}
	}

	treeIDs := make([]int32, 0, len(merged))
	for tid := range merged {
		treeIDs = append(treeIDs, tid)
	}
	sort.Slice(treeIDs, func(i, j int) bool { return treeIDs[i] < treeIDs[j] })
	for _, tid := range treeIDs {
		set := merged[tid]
		unlocks := make([]int32, 0, len(set))
		for nid := range set {
			unlocks = append(unlocks, nid)
		}
		sort.Slice(unlocks, func(i, j int) bool { return unlocks[i] < unlocks[j] })
		id := tid
		info.Trees = append(info.Trees, &pb.TechTree{
			Id:       &id,
			UnlockId: unlocks,
		})
	}
	return info
}
