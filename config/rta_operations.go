package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"time"
)

const (
	// RTAMaxGlobalBanList 是 GM 全局禁用战姬列表的安全上限。
	// 防止一次性禁选过多导致玩家机库或 AI 候选不足 5/10 名而无法开局，同时兼顾客户端主界面 UI 展示。
	RTAMaxGlobalBanList = 30
)

// RTAOperationOverride 是 GM 持久化保存的 RTA 赛季排期与全局禁用战姬覆写。
// nil 表示默认自动模式（沿用配表最新赛季、长期开放、无全局禁用、换季不重置积分）。
type RTAOperationOverride struct {
	SeasonID   int32   `json:"seasonId,omitempty"`
	Enabled    bool    `json:"enabled"`
	StartTime  int64   `json:"startTime,omitempty"`
	EndTime    int64   `json:"endTime,omitempty"`
	BanList    []int32 `json:"banList,omitempty"`
	ResetScore bool    `json:"resetScore,omitempty"`
}

// RTASeasonResolution 描述某时刻实际生效的 RTA 赛季、匹配开放窗与全局禁选裁决结果。
type RTASeasonResolution struct {
	Open           bool
	Source         string // "default", "gm", "closed"
	Season         *RTASeasonConfig
	SeasonID       int32
	EffectiveStart int64
	EffectiveEnd   int64 // 0=无结束边界（长期开放）；1=GM手动关闭；>1=具体结束Unix秒
	BanList        []int32
	ResetScore     bool
	Override       *RTAOperationOverride
}

func cloneRTAOperationOverride(src *RTAOperationOverride) *RTAOperationOverride {
	if src == nil {
		return nil
	}
	cp := *src
	if len(src.BanList) > 0 {
		cp.BanList = append([]int32(nil), src.BanList...)
	} else {
		cp.BanList = nil
	}
	return &cp
}

func normalizeRTABanList(ids []int32) []int32 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int32]struct{}, len(ids))
	out := make([]int32, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func rtaOperationOverridesEqual(a, b *RTAOperationOverride) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	if a.SeasonID != b.SeasonID ||
		a.Enabled != b.Enabled ||
		a.StartTime != b.StartTime ||
		a.EndTime != b.EndTime ||
		a.ResetScore != b.ResetScore ||
		len(a.BanList) != len(b.BanList) {
		return false
	}
	for i := range a.BanList {
		if a.BanList[i] != b.BanList[i] {
			return false
		}
	}
	return true
}

// IsRTABannableArmorGirl 判断 tableID 是否为 RTA 合法可禁用的已实装普通战姬（与 4037 图鉴开放口径一致，共 172 名）。
func (m *ConfigManager) IsRTABannableArmorGirl(tableID int32) bool {
	if m == nil || tableID <= 0 {
		return false
	}
	ag, ok := m.GetArmorGirl(tableID)
	if !ok || ag == nil || ag.Type != 1 {
		return false
	}
	if ag.Open == 1 {
		return true
	}
	if ag.OpenOrder >= 999 {
		return false
	}
	_, hasGroup := HandbookAGGroupIDForTableID(ag.ID)
	return hasGroup
}

// RTABannableArmorGirlIDs 返回全部 RTA 合法可禁用普通战姬 tableId（按稀有度降序 → SP 优先 → ID 升序）。
func (m *ConfigManager) RTABannableArmorGirlIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	ids := make([]int32, 0, len(m.armorGirls))
	for id, ag := range m.armorGirls {
		if ag == nil || ag.Type != 1 {
			continue
		}
		if ag.Open == 1 {
			ids = append(ids, id)
			continue
		}
		if ag.OpenOrder < 999 {
			if _, ok := HandbookAGGroupIDForTableID(ag.ID); ok {
				ids = append(ids, id)
			}
		}
	}
	ags := m.armorGirls
	sort.Slice(ids, func(i, j int) bool {
		a, b := ags[ids[i]], ags[ids[j]]
		if a.Rare != b.Rare {
			return a.Rare > b.Rare
		}
		if a.SpAG != b.SpAG {
			return a.SpAG > b.SpAG
		}
		return a.ID < b.ID
	})
	m.mu.RUnlock()
	return ids
}

func (m *ConfigManager) validateRTAOperationOverride(ov *RTAOperationOverride) (*RTAOperationOverride, error) {
	if ov == nil {
		return nil, nil
	}
	if ov.SeasonID < 0 {
		return nil, fmt.Errorf("invalid rta seasonId %d", ov.SeasonID)
	}
	if ov.SeasonID > 0 {
		if s, ok := m.RTASeason(ov.SeasonID); !ok || s == nil {
			return nil, fmt.Errorf("unknown rta seasonId %d", ov.SeasonID)
		}
	}
	if ov.StartTime < 0 || ov.StartTime > operationMaxUnixSeconds {
		return nil, fmt.Errorf("invalid rta startTime %d", ov.StartTime)
	}
	if ov.EndTime < 0 || ov.EndTime > operationMaxUnixSeconds {
		return nil, fmt.Errorf("invalid rta endTime %d", ov.EndTime)
	}
	if ov.StartTime > 0 && ov.EndTime > 0 && ov.EndTime <= ov.StartTime {
		return nil, errors.New("rta endTime must be after startTime")
	}

	rawSet := make(map[int32]struct{}, len(ov.BanList))
	for _, id := range ov.BanList {
		if id <= 0 {
			return nil, fmt.Errorf("invalid rta banList armorGirl id %d", id)
		}
		if _, dup := rawSet[id]; dup {
			continue
		}
		if !m.IsRTABannableArmorGirl(id) {
			return nil, fmt.Errorf("armorGirl %d is not a selectable normal RTA hero", id)
		}
		rawSet[id] = struct{}{}
	}
	normBans := normalizeRTABanList(ov.BanList)
	if len(normBans) > RTAMaxGlobalBanList {
		return nil, fmt.Errorf("rta banList exceeds max limit %d (got %d)", RTAMaxGlobalBanList, len(normBans))
	}

	cp := *ov
	cp.BanList = normBans
	return &cp, nil
}

func (m *ConfigManager) decodeRTAOperationOverride(raw json.RawMessage) (*RTAOperationOverride, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var ov RTAOperationOverride
	if err := decodeJSONValue(raw, &ov); err != nil {
		return nil, err
	}
	return m.validateRTAOperationOverride(&ov)
}

// RTAOperationOverrideSnapshot 返回当前已加载的 RTA GM 覆写快照（深拷贝，未设置时返回 nil）。
func (m *ConfigManager) RTAOperationOverrideSnapshot() *RTAOperationOverride {
	if m == nil {
		return nil
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	if !m.operationLoaded {
		return nil
	}
	return cloneRTAOperationOverride(m.operationRTAOverride)
}

// SetRTAOperationOverride 原子校验、持久化并发布 RTA 赛季排期与全局禁用战姬 GM 覆写。
// ov == nil 表示恢复默认自动模式。
func (m *ConfigManager) SetRTAOperationOverride(ov *RTAOperationOverride) error {
	if m == nil {
		return errors.New("config manager is nil")
	}
	normalized, err := m.validateRTAOperationOverride(ov)
	if err != nil {
		return err
	}

	m.operationMu.Lock()
	defer m.operationMu.Unlock()
	if !m.operationLoaded {
		return errors.New("operation overrides must be loaded before writing")
	}
	if rtaOperationOverridesEqual(m.operationRTAOverride, normalized) {
		return nil
	}

	if err := persistOperationOverrides(
		m.operationPath,
		m.operationModes,
		m.operationSchedules,
		m.operationFleetPlanOverride,
		m.operationFleetSupplyOverride,
		normalized,
	); err != nil {
		return err
	}
	m.operationRTAOverride = normalized
	m.operationRTARevision++
	return nil
}

// ResolveRTAAt 返回 now 时刻权威生效的 RTA 赛季、匹配开放状态、客户端时间窗与全局禁选列表。
func (m *ConfigManager) ResolveRTAAt(now int64) RTASeasonResolution {
	if m == nil {
		return RTASeasonResolution{Open: true, Source: "default"}
	}
	ov := m.RTAOperationOverrideSnapshot()

	var season *RTASeasonConfig
	if ov != nil && ov.SeasonID > 0 {
		season, _ = m.RTASeason(ov.SeasonID)
	}
	if season == nil {
		m.mu.RLock()
		season, _ = m.activeRTASeasonFromTableLocked(now)
		m.mu.RUnlock()
	}
	var seasonID int32
	if season != nil {
		seasonID = season.ID
	}

	if ov == nil {
		return RTASeasonResolution{
			Open:           season != nil,
			Source:         "default",
			Season:         season,
			SeasonID:       seasonID,
			EffectiveStart: 0,
			EffectiveEnd:   0,
			BanList:        nil,
			ResetScore:     false,
			Override:       nil,
		}
	}

	banList := append([]int32(nil), ov.BanList...)
	if !ov.Enabled {
		return RTASeasonResolution{
			Open:           false,
			Source:         "closed",
			Season:         season,
			SeasonID:       seasonID,
			EffectiveStart: ov.StartTime,
			EffectiveEnd:   1, // 显式下发已过期时间戳，客户端隐藏倒计时且战后退主城
			BanList:        banList,
			ResetScore:     ov.ResetScore,
			Override:       ov,
		}
	}

	open := season != nil
	if ov.StartTime > 0 && now < ov.StartTime {
		open = false
	}
	if ov.EndTime > 0 && now >= ov.EndTime {
		open = false
	}
	return RTASeasonResolution{
		Open:           open,
		Source:         "gm",
		Season:         season,
		SeasonID:       seasonID,
		EffectiveStart: ov.StartTime,
		EffectiveEnd:   ov.EndTime,
		BanList:        banList,
		ResetScore:     ov.ResetScore,
		Override:       ov,
	}
}

// RTARevisionAt 返回 now 时刻的 RTA GM 覆写及时间边界版本号。
func (m *ConfigManager) RTARevisionAt(now int64) uint64 {
	if m == nil {
		return 0
	}
	m.operationMu.RLock()
	defer m.operationMu.RUnlock()
	var boundaryCount uint64
	if m.operationRTAOverride != nil && m.operationRTAOverride.Enabled {
		if m.operationRTAOverride.StartTime > 0 && now >= m.operationRTAOverride.StartTime {
			boundaryCount++
		}
		if m.operationRTAOverride.EndTime > 0 && now >= m.operationRTAOverride.EndTime {
			boundaryCount++
		}
	}
	return (m.operationRTARevision << operationRevisionTimeShift) | boundaryCount
}

// RTARevision 返回当前时刻的 RTA GM 版本号。
func (m *ConfigManager) RTARevision() uint64 {
	return m.RTARevisionAt(time.Now().Unix())
}
