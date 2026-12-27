package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

const (
	// FleetPlanStoreIDLimited 是舰队计划「限时兑换 / 限时补给」商店 ID（StoreData_Xls 63000021）。
	FleetPlanStoreIDLimited int32 = 63000021
	// FleetPlanStoreIDRegular 是舰队计划「常规兑换 / 常规补给」商店 ID（StoreData_Xls 63000022）。
	FleetPlanStoreIDRegular int32 = 63000022
	// FleetPlanRegularCurrencyID 是常规计划资料币种 ID（StoreData_Xls[63000022].costId = [1702]）。
	FleetPlanRegularCurrencyID int32 = 1702
	// fleetSupplyGoodsPrefix 是 GoodsData_Xls 中舰队计划商店商品的 5 位号段（91801xxx）。
	fleetSupplyGoodsPrefix int32 = 91801
	// fleetPlanDefaultFallbackDurationSec 在配表缺失时长时用于 GM 永久开放窗口展示兜底（28 天，与原表常规赛季长度一致）。
	fleetPlanDefaultFallbackDurationSec int64 = 28 * 24 * 3600
)

// FleetPlanOverride 是 GM 持久化保存的舰队计划开期覆写。
// nil 表示默认自动模式；Enabled=false 表示 GM 手动关闭舰队计划；
// Enabled=true 且 GroupID>0 表示 GM 指定开放该期舰队计划，StartTime/EndTime=0 表示该侧无边界。
type FleetPlanOverride struct {
	GroupID   int32 `json:"groupId"`
	Enabled   bool  `json:"enabled"`
	StartTime int64 `json:"startTime,omitempty"`
	EndTime   int64 `json:"endTime,omitempty"`
}

// FleetSupplyOverride 是 GM 持久化保存的限时补给（63000021）期数覆写。
// nil 或 CurrencyID==0 表示自动跟随当前激活舰队计划的实际奖励货币。
type FleetSupplyOverride struct {
	CurrencyID int32 `json:"currencyId"`
}

// BattlePassNewResolution 描述某时刻实际生效的新版舰队计划裁决结果。
type BattlePassNewResolution struct {
	Open                bool
	Source              string // "default", "gm", "closed"
	Group               *BattlePassNewGroupConfig
	GroupID             int32
	EffectiveStart      int64
	EffectiveEnd        int64
	RewardCurrencyID    int32
	TopPanelCurrencyIDs []int32
	Override            *FleetPlanOverride
}

// FleetSupplyPeriod 描述 GoodsData_Xls 中一个可选的限时补给货币期（如 1703..1710）。
type FleetSupplyPeriod struct {
	CurrencyID       int32
	GoodsIDs         []int32
	GoodsCount       int
	MatchingGroupIDs []int32
	RewardGroupIDs   []int32
}

// FleetSupplyResolution 描述某时刻限时补给（63000021）生效的货币期裁决结果。
type FleetSupplyResolution struct {
	Source               string // "auto", "gm"
	CurrencyID           int32
	ActivePassGroupID    int32
	ActivePassRewardCoin int32
	CurrencyMatched      bool
	Override             *FleetSupplyOverride
}

func cloneFleetPlanOverride(src *FleetPlanOverride) *FleetPlanOverride {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func cloneFleetSupplyOverride(src *FleetSupplyOverride) *FleetSupplyOverride {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func fleetPlanOverridesEqual(a, b *FleetPlanOverride) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func fleetSupplyOverridesEqual(a, b *FleetSupplyOverride) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return *a == *b
}

func computeFleetSupplyCurrencySetFromGoods(goods []*GoodsConfig) map[int32]bool {
	out := make(map[int32]bool, 8)
	for _, g := range goods {
		if g == nil || g.ID/1000 != fleetSupplyGoodsPrefix || len(g.CostID) == 0 {
			continue
		}
		cid := g.CostID[0]
		if cid > 0 && cid != FleetPlanRegularCurrencyID {
			out[cid] = true
		}
	}
	return out
}

func computeBattlePassNewTopPanelCurrencies(g *BattlePassNewGroupConfig, limitedSet map[int32]bool) []int32 {
	if g == nil || len(g.BpShopTopPanel) == 0 || len(limitedSet) == 0 {
		return nil
	}
	seen := make(map[int32]bool, len(g.BpShopTopPanel))
	out := make([]int32, 0, len(g.BpShopTopPanel))
	for _, pair := range g.BpShopTopPanel {
		if len(pair) == 0 {
			continue
		}
		cid := pair[0]
		if limitedSet[cid] && !seen[cid] {
			seen[cid] = true
			out = append(out, cid)
		}
	}
	return out
}

// buildFleetPlanDerivedCachesLocked 在 LoadAllConfigs 的 staged 阶段预计算只读派生索引，
// 避免热路径（3005/3001/10002）每次查询都重扫 goods 与 battlePassNewLevels。
// 调用方须确保独占 staged 或持有 m.mu 写锁。
func (m *ConfigManager) buildFleetPlanDerivedCachesLocked() {
	if m == nil {
		return
	}
	goodsSlice := m.goodsSorted
	if !m.goodsSortedReady {
		goodsSlice = buildSortedGoodsSlice(m.goods)
	}
	limitedSet := computeFleetSupplyCurrencySetFromGoods(goodsSlice)

	groupIDs := make([]int32, 0, len(m.battlePassNewGroups))
	for gid := range m.battlePassNewGroups {
		groupIDs = append(groupIDs, gid)
	}
	sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })

	topPanelByGroup := make(map[int32][]int32, len(groupIDs))
	rewardByGroup := make(map[int32]int32, len(groupIDs))
	var defaultGID, fallbackWithReward int32
	for _, gid := range groupIDs {
		g := m.battlePassNewGroups[gid]
		topCoins := computeBattlePassNewTopPanelCurrencies(g, limitedSet)
		if len(topCoins) > 0 {
			topPanelByGroup[gid] = topCoins
		}
		var rewardCoin int32
		if g != nil && len(limitedSet) > 0 {
			for _, passID := range g.ContainPass {
				for _, row := range m.battlePassNewLevelsByPass[passID] {
					if row == nil {
						continue
					}
					for _, rw := range row.Reward {
						if limitedSet[rw.ItemID] {
							rewardCoin = rw.ItemID
							break
						}
					}
					if rewardCoin > 0 {
						break
					}
				}
				if rewardCoin > 0 {
					break
				}
			}
		}
		if rewardCoin > 0 {
			rewardByGroup[gid] = rewardCoin
			if fallbackWithReward == 0 {
				fallbackWithReward = gid
			}
			if defaultGID == 0 && len(topCoins) == 1 && topCoins[0] == rewardCoin {
				defaultGID = gid
			}
		}
	}
	if defaultGID == 0 {
		if fallbackWithReward > 0 {
			defaultGID = fallbackWithReward
		} else if len(groupIDs) > 0 {
			defaultGID = groupIDs[0]
		}
	}

	m.fleetSupplyCurrencyCache = limitedSet
	m.bpNewTopPanelCurrenciesByGroup = topPanelByGroup
	m.bpNewRewardCurrencyByGroup = rewardByGroup
	m.defaultBattlePassNewGroupID = defaultGID
	m.fleetPlanCachesBuilt = true
}

func (m *ConfigManager) fleetSupplyCurrencySet() map[int32]bool {
	if m == nil {
		return make(map[int32]bool)
	}
	m.mu.RLock()
	if m.fleetPlanCachesBuilt {
		cached := m.fleetSupplyCurrencyCache
		m.mu.RUnlock()
		return cached
	}
	m.mu.RUnlock()
	return computeFleetSupplyCurrencySetFromGoods(m.AllGoods())
}

// IsValidFleetSupplyCurrency 判断 currencyID 是否为 GoodsData_Xls 91801xxx 中真实存在的限时补给货币。
func (m *ConfigManager) IsValidFleetSupplyCurrency(currencyID int32) bool {
	if m == nil || currencyID <= 0 || currencyID == FleetPlanRegularCurrencyID {
		return false
	}
	return m.fleetSupplyCurrencySet()[currencyID]
}

// BattlePassNewTopPanelCurrencies 返回某期舰队计划 bpShopTopPanel 中声明的限时补给货币 ID 列表。
func (m *ConfigManager) BattlePassNewTopPanelCurrencies(groupID int32) []int32 {
	if m == nil || groupID <= 0 {
		return nil
	}
	m.mu.RLock()
	if m.fleetPlanCachesBuilt {
		cached := m.bpNewTopPanelCurrenciesByGroup[groupID]
		m.mu.RUnlock()
		if len(cached) == 0 {
			return nil
		}
		out := make([]int32, len(cached))
		copy(out, cached)
		return out
	}
	m.mu.RUnlock()

	g, ok := m.GetBattlePassNewGroup(groupID)
	if !ok || g == nil || len(g.BpShopTopPanel) == 0 {
		return nil
	}
	return computeBattlePassNewTopPanelCurrencies(g, m.fleetSupplyCurrencySet())
}

// BattlePassNewRewardCurrency 返回某期舰队计划在 BattlepassnewlevelData_Xls 中实际发放的限时补给货币 ID。
func (m *ConfigManager) BattlePassNewRewardCurrency(groupID int32) int32 {
	if m == nil || groupID <= 0 {
		return 0
	}
	m.mu.RLock()
	if m.fleetPlanCachesBuilt {
		cached := m.bpNewRewardCurrencyByGroup[groupID]
		m.mu.RUnlock()
		return cached
	}
	m.mu.RUnlock()

	limitedSet := m.fleetSupplyCurrencySet()
	if len(limitedSet) == 0 {
		return 0
	}
	for _, passID := range m.BattlePassNewIDsForGroup(groupID) {
		for _, row := range m.BattlePassNewLevelsForPass(passID) {
			if row == nil {
				continue
			}
			for _, rw := range row.Reward {
				if limitedSet[rw.ItemID] {
					return rw.ItemID
				}
			}
		}
	}
	return 0
}

// DefaultBattlePassNewGroupID 按原版配表选出默认激活的舰队计划期数：
// 优先选第一个「实际等级奖励货币」与「客户端顶栏 bpShopTopPanel 唯一限时币」完全一致的组
// （实测为 20231018：containPass=[7011,7012,7013]，等级奖励与顶栏均为 1709 计划资料η，
// 同时保持与老存档 7011..7013 档位进度及 1709 库存完全兼容）。
func (m *ConfigManager) DefaultBattlePassNewGroupID() int32 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	if m.fleetPlanCachesBuilt {
		gid := m.defaultBattlePassNewGroupID
		m.mu.RUnlock()
		return gid
	}
	m.mu.RUnlock()

	ids := m.BattlePassNewGroupIDs()
	if len(ids) == 0 {
		return 0
	}
	var fallbackWithReward int32
	for _, gid := range ids {
		rewardCoin := m.BattlePassNewRewardCurrency(gid)
		if rewardCoin <= 0 {
			continue
		}
		if fallbackWithReward == 0 {
			fallbackWithReward = gid
		}
		topCoins := m.BattlePassNewTopPanelCurrencies(gid)
		if len(topCoins) == 1 && topCoins[0] == rewardCoin {
			return gid
		}
	}
	if fallbackWithReward > 0 {
		return fallbackWithReward
	}
	return ids[0]
}

// FleetSupplyPeriods 返回 GoodsData_Xls 中全部可选的限时补给货币期（按货币 ID 升序）。
func (m *ConfigManager) FleetSupplyPeriods() []FleetSupplyPeriod {
	if m == nil {
		return nil
	}
	byCurrency := make(map[int32][]int32, 8)
	for _, g := range m.AllGoods() {
		if g == nil || g.ID/1000 != fleetSupplyGoodsPrefix || len(g.CostID) == 0 {
			continue
		}
		cid := g.CostID[0]
		if cid <= 0 || cid == FleetPlanRegularCurrencyID {
			continue
		}
		byCurrency[cid] = append(byCurrency[cid], g.ID)
	}
	if len(byCurrency) == 0 {
		return nil
	}
	currencies := make([]int32, 0, len(byCurrency))
	for cid := range byCurrency {
		currencies = append(currencies, cid)
	}
	sort.Slice(currencies, func(i, j int) bool { return currencies[i] < currencies[j] })

	topGroups := make(map[int32][]int32, len(currencies))
	rewardGroups := make(map[int32][]int32, len(currencies))
	for _, gid := range m.BattlePassNewGroupIDs() {
		for _, cid := range m.BattlePassNewTopPanelCurrencies(gid) {
			topGroups[cid] = append(topGroups[cid], gid)
		}
		if rcid := m.BattlePassNewRewardCurrency(gid); rcid > 0 {
			rewardGroups[rcid] = append(rewardGroups[rcid], gid)
		}
	}

	out := make([]FleetSupplyPeriod, 0, len(currencies))
	for _, cid := range currencies {
		gids := byCurrency[cid]
		sort.Slice(gids, func(i, j int) bool { return gids[i] < gids[j] })
		out = append(out, FleetSupplyPeriod{
			CurrencyID:       cid,
			GoodsIDs:         gids,
			GoodsCount:       len(gids),
			MatchingGroupIDs: topGroups[cid],
			RewardGroupIDs:   rewardGroups[cid],
		})
	}
	return out
}

func (m *ConfigManager) validateFleetPlanOverride(ov *FleetPlanOverride) error {
	if ov == nil {
		return nil
	}
	if ov.GroupID < 0 {
		return fmt.Errorf("fleetPlan groupId %d must be non-negative", ov.GroupID)
	}
	if ov.Enabled && ov.GroupID <= 0 {
		return errors.New("fleetPlan groupId must be positive when enabled")
	}
	if ov.GroupID > 0 {
		if g, ok := m.GetBattlePassNewGroup(ov.GroupID); !ok || g == nil {
			return fmt.Errorf("fleetPlan group %d does not exist", ov.GroupID)
		}
	}
	if ov.StartTime < 0 || ov.StartTime > operationMaxUnixSeconds {
		return fmt.Errorf("fleetPlan startTime %d is outside int32 unix range", ov.StartTime)
	}
	if ov.EndTime < 0 || ov.EndTime > operationMaxUnixSeconds {
		return fmt.Errorf("fleetPlan endTime %d is outside int32 unix range", ov.EndTime)
	}
	if ov.StartTime > 0 && ov.EndTime > 0 && ov.EndTime <= ov.StartTime {
		return fmt.Errorf("fleetPlan endTime %d must be greater than startTime %d", ov.EndTime, ov.StartTime)
	}
	return nil
}

func (m *ConfigManager) validateFleetSupplyOverride(ov *FleetSupplyOverride) error {
	if ov == nil {
		return nil
	}
	if ov.CurrencyID < 0 {
		return fmt.Errorf("fleetSupply currencyId %d must be non-negative", ov.CurrencyID)
	}
	if ov.CurrencyID == 0 {
		return nil
	}
	if !m.IsValidFleetSupplyCurrency(ov.CurrencyID) {
		return fmt.Errorf("fleetSupply currencyId %d is not a valid limited supply currency", ov.CurrencyID)
	}
	return nil
}

func (m *ConfigManager) decodeFleetPlanOverride(raw json.RawMessage) (*FleetPlanOverride, error) {
	var ov *FleetPlanOverride
	if err := decodeJSONValue(raw, &ov); err != nil {
		return nil, err
	}
	if err := m.validateFleetPlanOverride(ov); err != nil {
		return nil, err
	}
	return ov, nil
}

func (m *ConfigManager) decodeFleetSupplyOverride(raw json.RawMessage) (*FleetSupplyOverride, error) {
	var ov *FleetSupplyOverride
	if err := decodeJSONValue(raw, &ov); err != nil {
		return nil, err
	}
	if err := m.validateFleetSupplyOverride(ov); err != nil {
		return nil, err
	}
	if ov != nil && ov.CurrencyID == 0 {
		return nil, nil
	}
	return ov, nil
}

// FleetPlanOverrideSnapshot 返回当前已加载的舰队计划 GM 覆写副本（nil 表示默认自动）。
func (m *ConfigManager) FleetPlanOverrideSnapshot() *FleetPlanOverride {
	if m == nil {
		return nil
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	if !m.operationLoaded {
		return nil
	}
	return cloneFleetPlanOverride(m.operationFleetPlanOverride)
}

// FleetSupplyOverrideSnapshot 返回当前已加载的限时补给 GM 覆写副本（nil 表示自动跟随）。
func (m *ConfigManager) FleetSupplyOverrideSnapshot() *FleetSupplyOverride {
	if m == nil {
		return nil
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	if !m.operationLoaded {
		return nil
	}
	return cloneFleetSupplyOverride(m.operationFleetSupplyOverride)
}

// SetFleetPlanAndSupplyOverride 原子校验、持久化并发布舰队计划与/或限时补给 GM 覆写。
// updatePlan=true 且 plan==nil 表示恢复舰队计划默认；
// updateSupply=true 且 (supply==nil || supply.CurrencyID==0) 表示恢复限时补给自动跟随。
func (m *ConfigManager) SetFleetPlanAndSupplyOverride(
	plan *FleetPlanOverride,
	updatePlan bool,
	supply *FleetSupplyOverride,
	updateSupply bool,
) error {
	if m == nil {
		return errors.New("config manager is nil")
	}
	if !updatePlan && !updateSupply {
		return nil
	}
	if updatePlan {
		if err := m.validateFleetPlanOverride(plan); err != nil {
			return err
		}
	}
	if updateSupply {
		if supply != nil && supply.CurrencyID == 0 {
			supply = nil
		}
		if err := m.validateFleetSupplyOverride(supply); err != nil {
			return err
		}
	}

	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	if !m.operationLoaded {
		return errors.New("operation overrides must be loaded before writing")
	}

	nextPlan := cloneFleetPlanOverride(m.operationFleetPlanOverride)
	if updatePlan {
		nextPlan = cloneFleetPlanOverride(plan)
	}
	nextSupply := cloneFleetSupplyOverride(m.operationFleetSupplyOverride)
	if updateSupply {
		nextSupply = cloneFleetSupplyOverride(supply)
	}
	if fleetPlanOverridesEqual(m.operationFleetPlanOverride, nextPlan) &&
		fleetSupplyOverridesEqual(m.operationFleetSupplyOverride, nextSupply) {
		return nil
	}

	if err := persistOperationOverrides(m.operationPath, m.operationModes, m.operationSchedules, nextPlan, nextSupply, m.operationRTAOverride); err != nil {
		return err
	}
	m.operationFleetPlanOverride = nextPlan
	m.operationFleetSupplyOverride = nextSupply
	m.operationFleetPlanRevision++
	return nil
}

// FleetPlanRevision 返回舰队计划与限时补给覆写及时间边界的版本号（每次请求动态计算）。
func (m *ConfigManager) FleetPlanRevision() uint64 {
	return m.FleetPlanRevisionAt(time.Now().Unix())
}

// FleetPlanRevisionAt 返回 now 时刻的舰队计划/补给版本号（用于确定性测试与边界监听）。
func (m *ConfigManager) FleetPlanRevisionAt(now int64) uint64 {
	if m == nil {
		return 0
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	var boundaryCount uint64
	if m.operationFleetPlanOverride != nil && m.operationFleetPlanOverride.Enabled {
		if m.operationFleetPlanOverride.StartTime > 0 && now >= m.operationFleetPlanOverride.StartTime {
			boundaryCount++
		}
		if m.operationFleetPlanOverride.EndTime > 0 && now > m.operationFleetPlanOverride.EndTime {
			boundaryCount++
		}
	}
	return (m.operationFleetPlanRevision << operationRevisionTimeShift) | boundaryCount
}

func fleetPlanEffectiveWindow(g *BattlePassNewGroupConfig, ov *FleetPlanOverride, now int64) (int64, int64) {
	dur := fleetPlanDefaultFallbackDurationSec
	if g != nil {
		if g.OfflineCycle != nil && g.OfflineCycle.DurationSec > 0 {
			dur = g.OfflineCycle.DurationSec
		} else if g.EndTime > g.OpenTime {
			dur = g.EndTime - g.OpenTime
		}
	}
	if ov == nil {
		if g != nil && g.OpenTime > 0 && g.EndTime >= g.OpenTime {
			return g.OpenTime, g.EndTime
		}
		return 0, 0
	}
	start := ov.StartTime
	end := ov.EndTime
	switch {
	case start > 0 && end > 0:
		return start, end
	case start == 0 && end > 0:
		if g != nil && g.OpenTime > 0 && g.OpenTime <= now && g.OpenTime < end {
			start = g.OpenTime
		} else if now < end {
			start = now - 60
			if start < 1 {
				start = 1
			}
		} else {
			start = end - dur
			if start < 1 {
				start = 1
			}
		}
		return start, end
	case start > 0 && end == 0:
		end = start + dur
		if g != nil && g.EndTime > end {
			end = g.EndTime
		}
		if end > operationMaxUnixSeconds {
			end = operationMaxUnixSeconds
		}
		return start, end
	default:
		// GM 长期开启且未指定上下界：优先沿用离线复刻周期（若覆盖 now），否则按 now 构造覆盖窗口。
		if g != nil && g.OpenTime > 0 && g.EndTime >= g.OpenTime && now >= g.OpenTime && now <= g.EndTime {
			return g.OpenTime, g.EndTime
		}
		start = now - 60
		if start < 1 {
			start = 1
		}
		end = now + dur
		if end > operationMaxUnixSeconds {
			end = operationMaxUnixSeconds
		}
		return start, end
	}
}

// ResolveBattlePassNewAt 动态裁决 now 时刻生效的新版舰队计划期数、窗口与奖励币种。
func (m *ConfigManager) ResolveBattlePassNewAt(now int64) BattlePassNewResolution {
	if m == nil {
		return BattlePassNewResolution{Source: "closed"}
	}
	m.operationMu.RLock()
	opLoaded := m.operationLoaded
	ov := cloneFleetPlanOverride(m.operationFleetPlanOverride)
	m.operationMu.RUnlock()

	if opLoaded && ov != nil {
		gid := ov.GroupID
		if gid <= 0 {
			gid = m.DefaultBattlePassNewGroupID()
		}
		g, ok := m.GetBattlePassNewGroup(gid)
		if !ok || g == nil {
			gid = m.DefaultBattlePassNewGroupID()
			g, _ = m.GetBattlePassNewGroup(gid)
		}
		res := BattlePassNewResolution{
			Group:               g,
			GroupID:             gid,
			RewardCurrencyID:    m.BattlePassNewRewardCurrency(gid),
			TopPanelCurrencyIDs: m.BattlePassNewTopPanelCurrencies(gid),
			Override:            ov,
		}
		if !ov.Enabled {
			res.Open = false
			res.Source = "closed"
			res.EffectiveStart = 1
			res.EffectiveEnd = 2
			return res
		}
		res.Source = "gm"
		inWindow := true
		if ov.StartTime > 0 && now < ov.StartTime {
			inWindow = false
		}
		if ov.EndTime > 0 && now > ov.EndTime {
			inWindow = false
		}
		res.Open = inWindow
		res.EffectiveStart, res.EffectiveEnd = fleetPlanEffectiveWindow(g, ov, now)
		return res
	}

	gid := m.DefaultBattlePassNewGroupID()
	g, ok := m.GetBattlePassNewGroup(gid)
	if !ok || g == nil {
		return BattlePassNewResolution{Source: "closed"}
	}
	open := g.OpenTime > 0 && g.EndTime >= g.OpenTime && now >= g.OpenTime && now <= g.EndTime
	return BattlePassNewResolution{
		Open:                open,
		Source:              "default",
		Group:               g,
		GroupID:             gid,
		EffectiveStart:      g.OpenTime,
		EffectiveEnd:        g.EndTime,
		RewardCurrencyID:    m.BattlePassNewRewardCurrency(gid),
		TopPanelCurrencyIDs: m.BattlePassNewTopPanelCurrencies(gid),
	}
}

// ResolveFleetSupplyAt 动态裁决 now 时刻限时补给商店（63000021）应上架的货币期。
func (m *ConfigManager) ResolveFleetSupplyAt(now int64) FleetSupplyResolution {
	if m == nil {
		return FleetSupplyResolution{Source: "auto"}
	}
	bp := m.ResolveBattlePassNewAt(now)
	m.operationMu.RLock()
	opLoaded := m.operationLoaded
	ov := cloneFleetSupplyOverride(m.operationFleetSupplyOverride)
	m.operationMu.RUnlock()

	var currencyID int32
	source := "auto"
	if opLoaded && ov != nil && ov.CurrencyID > 0 && m.IsValidFleetSupplyCurrency(ov.CurrencyID) {
		currencyID = ov.CurrencyID
		source = "gm"
	} else {
		if bp.RewardCurrencyID > 0 {
			currencyID = bp.RewardCurrencyID
		} else if len(bp.TopPanelCurrencyIDs) > 0 {
			currencyID = bp.TopPanelCurrencyIDs[0]
		} else if storeCfg, ok := m.GetStore(FleetPlanStoreIDLimited); ok && storeCfg != nil && len(storeCfg.CostID) > 0 {
			currencyID = storeCfg.CostID[0]
		}
	}
	matched := bp.RewardCurrencyID == 0 || currencyID == bp.RewardCurrencyID
	return FleetSupplyResolution{
		Source:               source,
		CurrencyID:           currencyID,
		ActivePassGroupID:    bp.GroupID,
		ActivePassRewardCoin: bp.RewardCurrencyID,
		CurrencyMatched:      matched,
		Override:             ov,
	}
}
