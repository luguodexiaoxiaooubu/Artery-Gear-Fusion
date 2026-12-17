package storage

// 目标歼灭（counterfeit，battleType=4）基础能源消耗（t60）
//
// 客户端真源（已逐函数读完，见 docs/analysis/counterfeit_energy_20261111/）：
//
//	work/device_lua_all/Utility.lua:9511-9555  Utility.SectionCost 的 counterfeit 分支
//	  local costid  = CounterfeitcopiesData_Xls.GetExcelData(sectionId).counterfeitCopiesCost[1]
//	  local costnum = ItemcostData_Xls.GetExcelData(costid).moneyCost
//	  mNeedGold     = Utility.FormatItemCost(costnum)["1009"]   -- 体力
//	work/device_lua_all/Utility.lua:1371-1391  Utility.FormatItemCost
//	  cost_str 是 [{itemid,costnum}] 数组，返回 itemid(字符串) -> costnum
//
// 因此「基础能源」= 该关 counterfeitCopiesCost 首项 costID 对应 ItemcostData_Xls
// 行里 itemid=1009 的 costnum。81 个关卡只落 7 个 costID（66202001..66202007），
// 对应 15/18/21/24/27/30/33（query_config 逐行核对，见报告 §2）。
//
// 基础体力按配表真源读取；定向减能凭证（1060）由本文件的
// ResolveChoiceEnergyCharge / resolveCounterfeitHalfEnergyLocked 统一按
// CounterfeitcopiesData_Xls.halfenergy* 与 SystemconfigData_Xls[99900225] /
// PromotionconfigData_Xls(template==13) 权威折算。

import (
	"log"
	"time"

	"server/config"
)

const (
	// BattleTypeMain 是客户端 EnumBattle.main（Utility.lua:15 = 1，主线普通/困难/支线）。
	BattleTypeMain int32 = 1

	// BattleTypeMaze 是客户端 EnumBattle.maze（Utility.lua:15 = 2，区域探索）。
	BattleTypeMaze int32 = 2

	// BattleTypeCounterfeit 是客户端 EnumBattle.counterfeit（Utility.lua:15 = 4），
	// 与 network 包 battleTypeCounterfeit 同值；storage 不能反向 import network，
	// 故在此独立定义，改值时两处必须同步。
	BattleTypeCounterfeit int32 = 4

	// BattleTypeSpire 是客户端 EnumBattle.spire（Utility.lua:15 = 5，热熔裂缝 / 三色塔）。
	BattleTypeSpire int32 = 5

	// BattleTypeMaterial 是客户端 EnumBattle.material（Utility.lua:15 = 3，数据采集 / 觉醒材料本），
	// 与 network 包 battleTypeMaterial 同值。MaterialData_Xls[10110] 与
	// CounterfeitcopiesData_Xls[10110] 同号，体力/掉落/记账都必须按本类型显式消歧。
	BattleTypeMaterial int32 = 3

	// BattleTypeDarkArea 是客户端 EnumBattle.DarkArea（Utility.lua:39 = 11）。
	BattleTypeDarkArea int32 = 11

	// BattleTypeCatBall 是客户端 EnumBattle.CatBall（320004/320005）。
	BattleTypeCatBall int32 = 19

	// BattleTypeEventQuest 是客户端 EnumBattle.eventQuest（专武副本 group 7 走 type=8）。
	BattleTypeEventQuest int32 = 8

	// BattleTypeGuildGvg 是客户端 EnumBattle.GuildGvg（Utility.lua:15 = 15）。
	// 与 network 包 battleTypeGuildGvg 同值；2002 免体力门、230020 建会话、
	// 6013 动态敌方队伍都依赖它。
	BattleTypeGuildGvg int32 = 15

	// BattleTypeTimeMain 是客户端 EnumBattle.TimeMain（活动/天刃塔走 type=9）。
	// 10110 同时命中 MaterialData / CounterfeitcopiesData / ActivitySpire 三张表，
	// 已解析为 9 时掉落必须只走活动爬塔真源，不能串到同号讨伐装备池。
	BattleTypeTimeMain int32 = 9

	// energyCoinItemID 是体力道具 id（客户端 CONST.ENUMCOIN.strength = 1009，
	// 与 mohCoinStrength 同值）。
	energyCoinItemID int32 = 1009

	// LegacyBaseEnergyCost 是 t60 之前**所有玩法一律**扣除的固定体力数。
	// 非目标歼灭的玩法（主线/数据采集/迷宫/塔/活动/扫荡/周BOSS…）继续用它。
	LegacyBaseEnergyCost int32 = 8
)

// BaseEnergyCost 返回一次**胜利**结算应扣除的基础能源。
//
//   - 压制暗区（battleType == 11）：按 DarkareaData.enterCost[0] -> ItemcostData.moneyCost[1009]（配表 66204001 为 0）；
//   - 数据采集（battleType == 3）：只按 MaterialData_Xls.counterfeitCopiesCost 解析；
//   - 目标歼灭（battleType == 4）：只按 CounterfeitcopiesData_Xls.counterfeitCopiesCost 解析；
//   - battleType == 0（直连/单测旧路径）：先目标歼灭后数据采集的原有兜底序；
//   - 其它玩法：LegacyBaseEnergyCost。
//
// 【为什么 3/4 必须显式互斥】MaterialData_Xls[10110]（热熔第 11 阶段，66203007=22 体）
// 与 CounterfeitcopiesData_Xls[10110]（人马讨伐 10，66202005=27 体）**同号**。
// 旧实现先查目标歼灭表，数据采集关被扣成 27 体；battleType 是客户端 2002 上报的
// 玩法类型，也是 2003 结算与 MOH 共用的权威口径，因此 3/4 按它直取对应配表。
//
// 配表缺失/悬空（costID 非正、ItemcostData 缺行、moneyCost 里没有 1009）时
// **回落旧 8 并打日志**：既不扣 0（白嫖），也不猜数值。
// 该函数是纯函数（只读配置），2003 回包的 power、settleBattleLocked 的真实扣费、
// 代理作战（MOH）的每轮成本三处共用它，保证「显示值 = 实际扣费」。
func BaseEnergyCost(sectionID, battleType int32) int32 {
	if battleType == BattleTypeDarkArea {
		if cost, ok := darkAreaBaseEnergyCost(sectionID); ok {
			return cost
		}
		return LegacyBaseEnergyCost
	}
	if battleType == BattleTypeSpire {
		if cost, ok := spireBaseEnergyCost(sectionID); ok {
			return cost
		}
	}
	if eq, ok := eventQuestOf(sectionID); ok && eq != nil && eq.BattleID > 0 {
		useNoTime := false
		if mgr := config.GetConfigManager(); mgr != nil {
			if g, gok := mgr.GetEventQuestGroup(eq.EventQuestGroup); gok && g != nil && g.Type == 1 && g.DefaultCount <= 0 {
				useNoTime = true
			}
		}
		if cost, ok := eventQuestBaseEnergyCost(sectionID, useNoTime); ok {
			return cost
		}
		log.Printf("[PVE] 资源本基础能源配表缺失 section=%d useNoTime=%v（不再兜底旧 %d），请检查 EventquestData_Xls/ItemcostData_Xls",
			sectionID, useNoTime, LegacyBaseEnergyCost)
		return 0
	}
	// 同号消歧：MaterialData_Xls[10110] 与 CounterfeitcopiesData_Xls[10110] 同时存在，
	// 旧实现「先 target 表后 data 表」按表猜玩法，会让数据采集热熔第 11 阶段按
	// 人马讨伐 10 的 66202005 扣 27 体（配表真值 66203007 = 22 体）。
	// battleType 是客户端 2002 上报的玩法类型，是唯一权威判据：3 只查 MaterialData，
	// 4 只查 CounterfeitcopiesData；0（旧调用点/单测未带类型）保留原兜底序。
	switch battleType {
	case BattleTypeMaterial:
		if cost, ok := materialBaseEnergyCost(sectionID); ok {
			return cost
		}
		log.Printf("[PVE] 数据采集基础能源配表缺失 section=%d battleType=%d（保持旧 %d），请检查 MaterialData_Xls/ItemcostData_Xls",
			sectionID, battleType, LegacyBaseEnergyCost)
		return LegacyBaseEnergyCost
	case BattleTypeCounterfeit:
		if cost, ok := counterfeitBaseEnergyCost(sectionID); ok {
			return cost
		}
		log.Printf("[PVE] 目标歼灭基础能源配表缺失 section=%d battleType=%d（保持旧 %d），请检查 CounterfeitcopiesData_Xls/ItemcostData_Xls",
			sectionID, battleType, LegacyBaseEnergyCost)
		return LegacyBaseEnergyCost
	}
	if hasCounterfeitConfig(sectionID) {
		if cost, ok := counterfeitBaseEnergyCost(sectionID); ok {
			return cost
		}
		log.Printf("[PVE] 目标歼灭基础能源配表缺失 section=%d battleType=%d（保持旧 %d），请检查 CounterfeitcopiesData_Xls/ItemcostData_Xls",
			sectionID, battleType, LegacyBaseEnergyCost)
		return LegacyBaseEnergyCost
	}
	if battleType != BattleTypeMain && hasMaterialConfig(sectionID) {
		if cost, ok := materialBaseEnergyCost(sectionID); ok {
			return cost
		}
		log.Printf("[PVE] 数据采集基础能源配表缺失 section=%d battleType=%d（保持旧 %d），请检查 MaterialData_Xls/ItemcostData_Xls",
			sectionID, battleType, LegacyBaseEnergyCost)
		return LegacyBaseEnergyCost
	}
	if cost, ok := sectionBaseEnergyCost(sectionID); ok {
		return cost
	}
	if hasMaterialConfig(sectionID) {
		if cost, ok := materialBaseEnergyCost(sectionID); ok {
			return cost
		}
		log.Printf("[PVE] 数据采集基础能源配表缺失 section=%d battleType=%d（保持旧 %d），请检查 MaterialData_Xls/ItemcostData_Xls",
			sectionID, battleType, LegacyBaseEnergyCost)
		return LegacyBaseEnergyCost
	}
	return LegacyBaseEnergyCost
}

// BattleEnergyCharge 描述单次战斗/轮次的权威体力与减能凭证结算方案。
type BattleEnergyCharge struct {
	BasePower    int32 // 折前基础体力
	PowerCost    int32 // 折后实际体力（未用凭证时等于 BasePower）
	UseVoucher   bool  // 本次是否真正触发减能凭证（1060）
	VoucherID    int32 // 凭证货币 ID（CounterfeitcopiesData.halfenergyid[0]，当前 1060）
	VoucherCount int32 // 单次消耗凭证数（CounterfeitcopiesData.halfenergyid[1]，当前 1）
}

// ResolveChoiceEnergyCharge 为 2002 ChoiceSection 预检解析本次进战的权威体力与减能凭证方案。
func (s *Store) ResolveChoiceEnergyCharge(uid, sectionID, battleType int32, wantVoucher bool, multipleReward int32) BattleEnergyCharge {
	now := time.Now().Unix()
	if s == nil {
		base := BaseEnergyCost(sectionID, battleType)
		return BattleEnergyCharge{BasePower: base, PowerCost: base}
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	base := s.battleEnergyCostLocked(uid, sectionID, battleType, now)
	return s.resolveCounterfeitHalfEnergyLocked(uid, sectionID, battleType, base, wantVoucher, multipleReward, now)
}

// resolveCounterfeitHalfEnergyLocked 依据原版配表与客户端规则裁决单次目标歼灭是否生效减能凭证：
//   - 仅限目标歼灭（battleType == BattleTypeCounterfeit）；
//   - 基础体力 > 0 且非多倍奖励（multipleReward <= 1）；
//   - 全局开关 99900225==1 且当前无生效中的体力减免活动（PromotionconfigData template==13）；
//   - 关卡配表 halfenergy==1 且 halfenergyid/halfenergynum 合法；
//   - 玩家当前持有足额凭证货币（currencyBalanceAtLocked >= voucherCount）。
//
// 任一条件不满足则回退全价体力且 UseVoucher=false。Caller must hold s.mu (read or write).
func (s *Store) resolveCounterfeitHalfEnergyLocked(
	uid, sectionID, battleType, basePower int32,
	wantVoucher bool,
	multipleReward int32,
	now int64,
) BattleEnergyCharge {
	charge := BattleEnergyCharge{
		BasePower: basePower,
		PowerCost: basePower,
	}
	if !wantVoucher || basePower <= 0 || multipleReward > 1 || battleType != BattleTypeCounterfeit {
		return charge
	}
	cfg := config.GetConfigManager()
	if cfg == nil || !cfg.IsHalfEnergyVoucherEnabledAt(time.Unix(now, 0)) {
		return charge
	}
	itemID, itemCount, rateBps, ok := cfg.CounterfeitHalfEnergySpec(sectionID)
	if !ok {
		return charge
	}
	if s == nil || uid <= 0 || s.currencyBalanceAtLocked(uid, itemID, now) < int64(itemCount) {
		return charge
	}
	charge.PowerCost = config.ApplyHalfEnergyDiscount(basePower, rateBps)
	charge.UseVoucher = true
	charge.VoucherID = itemID
	charge.VoucherCount = itemCount
	return charge
}

// BattleEnergyCost 返回针对玩家当前状态的关卡基础体力消耗（2002 预检与 2003 实扣共用同一口径）。
func (s *Store) BattleEnergyCost(uid, sectionID, battleType int32) int32 {
	if s == nil {
		return BaseEnergyCost(sectionID, battleType)
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.battleEnergyCostLocked(uid, sectionID, battleType, time.Now().Unix())
}

func (s *Store) battleEnergyCostLocked(uid, sectionID, battleType int32, now int64) int32 {
	if battleType == BattleTypeSpire {
		if cost, ok := spireBaseEnergyCost(sectionID); ok {
			return cost
		}
	}
	if battleType != BattleTypeDarkArea {
		if eq, ok := eventQuestOf(sectionID); ok && eq != nil && eq.BattleID > 0 {
			useNoTime, _ := s.eventQuestUseNoTimeLocked(uid, sectionID, now)
			if cost, okCost := eventQuestBaseEnergyCost(sectionID, useNoTime); okCost {
				return cost
			}
			log.Printf("[PVE] 资源本基础能源配表缺失 uid=%d section=%d useNoTime=%v（不再兜底旧 %d）",
				uid, sectionID, useNoTime, LegacyBaseEnergyCost)
			return 0
		}
	}
	return BaseEnergyCost(sectionID, battleType)
}

func eventQuestOf(sectionID int32) (*config.EventQuestConfig, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil, false
	}
	return mgr.GetEventQuest(sectionID)
}

func eventQuestBaseEnergyCost(sectionID int32, useNoTime bool) (int32, bool) {
	return eventQuestBaseEnergyCostWith(sectionID, useNoTime, eventQuestOf, itemCostRowOf)
}

func eventQuestBaseEnergyCostWith(
	sectionID int32,
	useNoTime bool,
	eqOf func(int32) (*config.EventQuestConfig, bool),
	itemOf func(int32) (*config.ItemCostConfig, bool),
) (int32, bool) {
	eq, ok := eqOf(sectionID)
	if !ok || eq == nil {
		return 0, false
	}
	costs := eq.EventQuestCost
	if useNoTime {
		costs = eq.NoTimeEventQuestCost
	}
	if len(costs) == 0 || costs[0] <= 0 {
		return 0, false
	}
	row, ok := itemOf(costs[0])
	if !ok || row == nil {
		return 0, false
	}
	for _, e := range row.MoneyCost {
		if e.ItemID == energyCoinItemID {
			if e.CostNum < 0 {
				return 0, true
			}
			return e.CostNum, true
		}
	}
	return 0, true
}

func darkAreaBaseEnergyCost(sectionID int32) (int32, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	da, ok := mgr.GetDarkArea(sectionID)
	if !ok || da == nil || len(da.EnterCost) == 0 || da.EnterCost[0] <= 0 {
		return 0, false
	}
	row, ok := itemCostRowOf(da.EnterCost[0])
	if !ok || row == nil {
		return 0, false
	}
	for _, e := range row.MoneyCost {
		if e.ItemID == energyCoinItemID {
			if e.CostNum < 0 {
				return 0, true
			}
			return e.CostNum, true
		}
	}
	return 0, true
}

// spireBaseEnergyCost 解析热熔裂缝 / 三色塔（battleType=5）的体力消耗：
// SpireData_Xls.enterCost[0] -> ItemcostData_Xls.moneyCost[1009]（配表 66204001..05 均为 0）。
func spireBaseEnergyCost(sectionID int32) (int32, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	sp, ok := mgr.GetSpireData(sectionID)
	if !ok || sp == nil {
		return 0, false
	}
	if len(sp.EnterCost) == 0 || sp.EnterCost[0] <= 0 {
		return 0, true
	}
	row, ok := itemCostRowOf(sp.EnterCost[0])
	if !ok || row == nil {
		return 0, false
	}
	for _, e := range row.MoneyCost {
		if e.ItemID == energyCoinItemID {
			if e.CostNum < 0 {
				return 0, true
			}
			return e.CostNum, true
		}
	}
	return 0, true
}

// sectionBaseEnergyCost 解析主线/困难/支线关卡（SectionData_Xls.mapCost）的体力消耗：
// 对齐客户端 Utility.SectionCost（work/device_lua_all/Utility.lua:9479-9489）：
// mapCost==0 -> 0；mapCost==66201000 -> 8（普通）；mapCost==66201001 -> 12（困难）。
func sectionBaseEnergyCost(sectionID int32) (int32, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	sec, ok := mgr.GetSection(sectionID)
	if !ok || sec == nil {
		return 0, false
	}
	if sec.MapCost == 0 {
		return 0, true
	}
	if sec.MapCost < 0 {
		return 0, true
	}
	row, ok := itemCostRowOf(sec.MapCost)
	if !ok || row == nil {
		return 0, false
	}
	for _, e := range row.MoneyCost {
		if e.ItemID == energyCoinItemID {
			if e.CostNum < 0 {
				return 0, true
			}
			return e.CostNum, true
		}
	}
	return 0, true
}

// hasCounterfeitConfig 判断该关卡是否真是目标歼灭关（配表命中且 battleId 有效）。
// 与 tcp_cmd_section.go:248 的 `cf.BattleID > 0` 判据一致。
func hasCounterfeitConfig(sectionID int32) bool {
	cf, ok := counterfeitCopyOf(sectionID)
	return ok && cf != nil && cf.BattleID > 0
}

func counterfeitCopyOf(sectionID int32) (*config.CounterfeitCopyConfig, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil, false
	}
	return mgr.GetCounterfeitCopy(sectionID)
}

func hasMaterialConfig(sectionID int32) bool {
	mat, ok := materialCopyOf(sectionID)
	return ok && mat != nil && mat.BattleID > 0
}

// uniqueMaterialCounterfeitType 返回本关**唯一**归属的玩法类型（3=数据采集、
// 4=目标歼灭）；两张表同时有效占号（10110）或都不占号时返回 ok=false。
//
// 旧直连入口只有在唯一归属时才允许补分类：同号双表无法从 sectionID 可靠判定，
// 必须由可信会话类型或 6019 胜利账本 battleId 决定。
func uniqueMaterialCounterfeitType(sectionID int32) (int32, bool) {
	hasMaterial := hasMaterialConfig(sectionID)
	hasCounterfeit := hasCounterfeitConfig(sectionID)
	switch {
	case hasMaterial && !hasCounterfeit:
		return BattleTypeMaterial, true
	case hasCounterfeit && !hasMaterial:
		return BattleTypeCounterfeit, true
	default:
		return 0, false
	}
}

func materialCopyOf(sectionID int32) (*config.MaterialCopyConfig, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil, false
	}
	return mgr.GetMaterialCopy(sectionID)
}

func materialBaseEnergyCost(sectionID int32) (int32, bool) {
	return materialBaseEnergyCostWith(sectionID, materialCopyOf, itemCostRowOf)
}

func materialBaseEnergyCostWith(
	sectionID int32,
	copyOf func(int32) (*config.MaterialCopyConfig, bool),
	itemOf func(int32) (*config.ItemCostConfig, bool),
) (int32, bool) {
	mat, ok := copyOf(sectionID)
	if !ok || mat == nil || len(mat.CounterfeitCopiesCost) == 0 || mat.CounterfeitCopiesCost[0] <= 0 {
		return 0, false
	}
	row, ok := itemOf(mat.CounterfeitCopiesCost[0])
	if !ok || row == nil {
		return 0, false
	}
	for _, e := range row.MoneyCost {
		if e.ItemID == energyCoinItemID && e.CostNum > 0 {
			return e.CostNum, true
		}
	}
	return 0, false
}

func itemCostRowOf(costID int32) (*config.ItemCostConfig, bool) {
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil, false
	}
	return growth.ItemCost(costID)
}

// counterfeitBaseEnergyCost 用真实配表解析单关的基础能源；ok=false 表示配表不足。
func counterfeitBaseEnergyCost(sectionID int32) (int32, bool) {
	return counterfeitBaseEnergyCostWith(sectionID, counterfeitCopyOf, itemCostRowOf)
}

// counterfeitBaseEnergyCostWith 是纯解析核心（注入查表函数，便于钉死深层回退分支）。
func counterfeitBaseEnergyCostWith(
	sectionID int32,
	copyOf func(int32) (*config.CounterfeitCopyConfig, bool),
	itemOf func(int32) (*config.ItemCostConfig, bool),
) (int32, bool) {
	cf, ok := copyOf(sectionID)
	if !ok || cf == nil || len(cf.CounterfeitCopiesCost) == 0 || cf.CounterfeitCopiesCost[0] <= 0 {
		return 0, false
	}
	row, ok := itemOf(cf.CounterfeitCopiesCost[0])
	if !ok || row == nil {
		return 0, false
	}
	for _, e := range row.MoneyCost {
		if e.ItemID == energyCoinItemID && e.CostNum > 0 {
			return e.CostNum, true
		}
	}
	return 0, false
}
