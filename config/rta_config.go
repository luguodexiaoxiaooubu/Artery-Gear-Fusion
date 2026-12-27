package config

// ============================================================================
// M25 RTA 赛季配表族
//
// 真源：server/data/config/RealtimearenaseasonData_Xls.json
//       由 tools/lua_excel_to_json.py 从 client_dump/lua/Game/Excel/
//       RealtimearenaseasonData_Xls.lua 逐行转换（32 行，bad=0）。
//
// 为什么必须进服务端配表：
//   - UIRTAPreBanCtrl.lua:88 `m_PreBanNum = RealtimearenaseasonData_Xls.GetExcelData(
//     m_S2CRtaServerInfo.seasonId).preBanNum` —— 300000 下发的 seasonId 若不在表里，
//     客户端取到 nil 后取字段直接报错，预禁用界面打不开；
//   - MapPreLoadControl.lua:578-579 用 seasonBg / battleFrenzy 进 RTA 战场；
//   - 因此「赛季 id 真值」是 RTA 全部流程的前置条件，不能在 handler 里写死 0/1。
// ============================================================================

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
)

// RTASeasonRewardEntry 是 RealtimearenaseasonData_Xls.seasonRewardGrade1..8 的单条奖励。
type RTASeasonRewardEntry struct {
	ItemID    int32 `json:"itemid"`
	RewardNum int32 `json:"rewardnum"`
}

// RTASeasonRewardList 兼容数组 [{"itemid":1079,"rewardnum":50}]、空对象 {} 与 null。
type RTASeasonRewardList []RTASeasonRewardEntry

// UnmarshalJSON 实现 json.Unmarshaler。
func (l *RTASeasonRewardList) UnmarshalJSON(b []byte) error {
	*l = nil
	if len(b) == 0 || string(b) == "null" || string(b) == "{}" {
		return nil
	}
	var arr []RTASeasonRewardEntry
	if err := json.Unmarshal(b, &arr); err == nil {
		*l = arr
		return nil
	}
	return nil
}

// RTASeasonConfig 是 RealtimearenaseasonData_Xls 单行（RTA 赛季）。
type RTASeasonConfig struct {
	ID                 int32               `json:"id"`
	SeasonName         string              `json:"seasonName"`
	SeasonType         int32               `json:"seasonType"`
	SeasonVer          int32               `json:"seasonVer"`
	SeasonBg           int32               `json:"seasonBg"`
	SeasonStart        int32               `json:"seasonStart"`
	SeasonEnd          int32               `json:"seasonEnd"`
	Settlement         int32               `json:"seasonSettlement"`
	BattleFrenzy       int32               `json:"battleFrenzy"`
	PreBanSwitch       int32               `json:"preBanSwitch"`
	PreBanNum          int32               `json:"preBanNum"`
	SeasonRewardGrade1 RTASeasonRewardList `json:"seasonRewardGrade1"`
	SeasonRewardGrade2 RTASeasonRewardList `json:"seasonRewardGrade2"`
	SeasonRewardGrade3 RTASeasonRewardList `json:"seasonRewardGrade3"`
	SeasonRewardGrade4 RTASeasonRewardList `json:"seasonRewardGrade4"`
	SeasonRewardGrade5 RTASeasonRewardList `json:"seasonRewardGrade5"`
	SeasonRewardGrade6 RTASeasonRewardList `json:"seasonRewardGrade6"`
	SeasonRewardGrade7 RTASeasonRewardList `json:"seasonRewardGrade7"`
	SeasonRewardGrade8 RTASeasonRewardList `json:"seasonRewardGrade8"`
}

// GradeRewards 返回指定 RTA 段位（1..8）对应的赛季结算奖励列表（对齐 UIRTASeasonRankingCtrl.lua:158）。
func (s *RTASeasonConfig) GradeRewards(grade int32) []RTASeasonRewardEntry {
	if s == nil {
		return nil
	}
	var src RTASeasonRewardList
	switch grade {
	case 1:
		src = s.SeasonRewardGrade1
	case 2:
		src = s.SeasonRewardGrade2
	case 3:
		src = s.SeasonRewardGrade3
	case 4:
		src = s.SeasonRewardGrade4
	case 5:
		src = s.SeasonRewardGrade5
	case 6:
		src = s.SeasonRewardGrade6
	case 7:
		src = s.SeasonRewardGrade7
	case 8:
		src = s.SeasonRewardGrade8
	default:
		return nil
	}
	if len(src) == 0 {
		return nil
	}
	out := make([]RTASeasonRewardEntry, len(src))
	copy(out, src)
	return out
}

// LoadRTASeasonTable 加载 RTA 赛季表并预计算派生索引。
//
// fail-fast：RTA 域所有下发给客户端的赛季字段都必须来自本表，缺表即不可继续
// （与 LoadCombatConfigs 的纪律一致）。
func (m *ConfigManager) LoadRTASeasonTable(actualDir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadRTASeasonTableLocked(actualDir)
}

func (m *ConfigManager) loadRTASeasonTableLocked(actualDir string) error {
	seasons := map[int32]*RTASeasonConfig{}
	if err := loadOptionalJSONMap(filepath.Join(actualDir, "RealtimearenaseasonData_Xls.json"), &seasons); err != nil {
		return fmt.Errorf("failed to load RealtimearenaseasonData: %w", err)
	}
	if len(seasons) == 0 {
		m.rtaSeasons = seasons
		m.rtaLatestSeasonID = 0
		return nil
	}
	ids := make([]int32, 0, len(seasons))
	for id := range seasons {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	m.rtaSeasons = seasons
	m.rtaLatestSeasonID = ids[len(ids)-1]
	return nil
}

// RTASeason 按 id 取赛季（不存在返回 false，调用方必须回真实错误码而不是编造）。
func (m *ConfigManager) RTASeason(id int32) (*RTASeasonConfig, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.rtaSeasons == nil {
		return nil, false
	}
	s, ok := m.rtaSeasons[id]
	return s, ok
}

// RTALatestSeasonID 返回表中最大赛季 id（本服的「当前赛季」）。
func (m *ConfigManager) RTALatestSeasonID() int32 {
	if m == nil {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.rtaLatestSeasonID
}

// RTASeasonIDs 返回配表内全部合法 RTA 赛季 id（升序拷贝）。
func (m *ConfigManager) RTASeasonIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.rtaSeasons) == 0 {
		return nil
	}
	ids := make([]int32, 0, len(m.rtaSeasons))
	for id := range m.rtaSeasons {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// activeRTASeasonFromTableLocked 按配表自身时间窗（否则回落最大 id）取赛季；调用方须持 m.mu 读锁。
func (m *ConfigManager) activeRTASeasonFromTableLocked(now int64) (*RTASeasonConfig, bool) {
	if len(m.rtaSeasons) == 0 {
		return nil, false
	}
	var best *RTASeasonConfig
	for _, s := range m.rtaSeasons {
		if s != nil && int64(s.SeasonStart) <= now && now <= int64(s.Settlement) {
			if best == nil || s.ID > best.ID {
				best = s
			}
		}
	}
	if best != nil {
		return best, true
	}
	s, ok := m.rtaSeasons[m.rtaLatestSeasonID]
	return s, ok
}

// ActiveRTASeason 取当前生效赛季：若 GM 已指定有效赛季则优先使用，
// 否则优先选时间窗覆盖 now 的赛季，最终回落到表内最大 id。
func (m *ConfigManager) ActiveRTASeason(now int64) (*RTASeasonConfig, bool) {
	if m == nil {
		return nil, false
	}
	if ov := m.RTAOperationOverrideSnapshot(); ov != nil && ov.SeasonID > 0 {
		if s, ok := m.RTASeason(ov.SeasonID); ok && s != nil {
			return s, true
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.activeRTASeasonFromTableLocked(now)
}
