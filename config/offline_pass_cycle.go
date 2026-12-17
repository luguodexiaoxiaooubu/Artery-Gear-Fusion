package config

// ============================================================================
// t17 旧版舰队指令「离线复刻周期」（用户 2026-11-06 明确授权后实施）
//
// 【可核查事实】
//   - server/data/config/EventpassgroupData_Xls.json 只有 1 组：id=282900002，
//     openTime=1608953958（2020-12-26 00:05:58 +08:00）、
//     endTime =1616639795（2021-03-25 04:36:35 +08:00），原时长 7685837 秒 ≈ 88.96 天。
//   - 客户端入口显隐是**双条件**（member-4 t15 提供判定链证据）：
//     ActivityManager.UpdateConfig 只按 12014 的 isOpen 收录配置，
//     显隐还要过 PassportDataManager.GetPassportAvailable /
//     NewPassportDataManager.GetPassportAvailable 的 TimeCenter.Now() ∈ [openTime, overTime]。
//     ⇒ 只把 isOpen 置 1 不足以点亮入口，必须让时间窗覆盖当前时刻。
//   - 服务端领取路由（15002/15004/310002/310003）本身不看时间窗，只看
//     「是否已购买该档 + 等级是否达标 + 是否已领过」，所以窗口外也能领；
//     真正拦住玩家的是客户端的入口显隐。
//
// 【授权边界（严格遵守）】
//   - 只开放旧版舰队指令这一组；保留原任务/奖励/等级条件（EventpassData /
//     EventpasslevelData 一律不动）与原时长（逐秒沿用 7685837 秒）。
//   - **不伪造原运营排期**：不改写配置表 JSON，不把新周期说成官方时间；
//     新周期在服务端内存中派生、并明确标注来源是 offline_pass_cycle.json。
//   - 不补造缺失的 Battlepassnewgroup 数据源；不等于授权其它限时活动改日期。
//
// 【周期口径】
//   - 业务时区 Asia/Shanghai；base = 首次激活当日 00:00(+08:00)。
//   - 生效窗口 = [base, base+原时长]，与原始配表时长逐秒一致。
//   - base 持久化到 data/offline_pass_cycle.json（可用环境变量
//     AGF_OFFLINE_PASS_CYCLE 覆盖路径），登录/重启读同一文件：
//     **不随登录滚动重置，也不触碰系统时钟或其它系统周期**。
//   - 窗口自然到期后本实现**不自动续期**（避免悄悄延长、也避免同一批等级奖励
//     被跨期重复领取）：需要新周期时，人工删除该文件或提升 epoch，
//     是一次显式运营决定，而不是代码的默认行为。
// ============================================================================

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// offlinePassCycleSchema / offlinePassCycleSchemaV2 / offlinePassCycleEpoch 是文件结构与口径版本。
	// v1 为单条 OfflinePassCycle；v2 为多键映射 OfflinePassCycleStore（"old:<id>" / "new:<id>"）。
	// 提升 epoch 会让已有文件失效并按「当前时刻」重建一次（显式换期用）。
	offlinePassCycleSchema   = 1
	offlinePassCycleSchemaV2 = 2
	offlinePassCycleEpoch    = 1

	offlinePassCycleFileName = "offline_pass_cycle.json"
	offlinePassCycleEnvKey   = "AGF_OFFLINE_PASS_CYCLE"
	offlinePassCycleTZName   = "Asia/Shanghai"
)

// offlinePassCycleTZ 固定业务时区；容器缺 tzdata 时退化为 +08:00 固定区，
// 与 mt.lua SERVER_CONFIG.REFRESH_TIME=5（5 点刷新）所依托的本地时区口径一致。
var offlinePassCycleTZ = func() *time.Location {
	if loc, err := time.LoadLocation(offlinePassCycleTZName); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}()

// OfflinePassCycle 是一次离线复刻周期的持久化记录。
type OfflinePassCycle struct {
	SchemaVersion int    `json:"schema_version"`
	Epoch         int    `json:"epoch"`
	GroupID       int32  `json:"group_id"`
	BaseUnix      int64  `json:"base_unix"`
	BaseLocal     string `json:"base_local"`
	OriginalOpen  int64  `json:"original_open_unix"`
	OriginalEnd   int64  `json:"original_end_unix"`
	DurationSec   int64  `json:"duration_sec"`
	TimeZone      string `json:"time_zone"`
	Note          string `json:"note"`
}

// OfflinePassCycleStore 是 schema_version=2 的多键映射容器，
// 按 "old:<groupID>" / "new:<groupID>" 独立持久化各通行证组周期锚点，避免互踢重置。
type OfflinePassCycleStore struct {
	SchemaVersion int                         `json:"schema_version"`
	Epoch         int                         `json:"epoch"`
	Cycles        map[string]OfflinePassCycle `json:"cycles"`
}

// OfflinePassCycleKeyOld 返回旧版通行证组的持久化映射键。
func OfflinePassCycleKeyOld(groupID int32) string {
	return fmt.Sprintf("old:%d", groupID)
}

// OfflinePassCycleKeyNew 返回新版通行证组的持久化映射键。
func OfflinePassCycleKeyNew(groupID int32) string {
	return fmt.Sprintf("new:%d", groupID)
}

// Window 返回生效窗口 [start, end]（unix 秒，闭区间，含端点）。
func (c OfflinePassCycle) Window() (int64, int64) {
	return c.BaseUnix, c.BaseUnix + c.DurationSec
}

// Active 判断 now 是否落在窗口内（闭区间，与客户端 <= / >= 判定一致）。
func (c OfflinePassCycle) Active(now time.Time) bool {
	start, end := c.Window()
	sec := now.Unix()
	return sec >= start && sec <= end
}

// OfflinePassCyclePath 返回周期文件路径。
// 默认与配置文件同级的 data/ 目录（configDir 为 data/config 时即 data/）；
// AGF_OFFLINE_PASS_CYCLE 可显式覆盖（测试与多实例部署用）。
func OfflinePassCyclePath(configDir string) string {
	if p := os.Getenv(offlinePassCycleEnvKey); p != "" {
		return p
	}
	return filepath.Join(filepath.Dir(configDir), offlinePassCycleFileName)
}

// LoadOrCreateOfflinePassCycle 读取既有周期文件；不存在/结构过期/组不匹配时
// 按 now 生成一次并原子落盘。created 表示本次是否新建（用于日志与测试）。
//
// 关键不变量：只要文件存在且版本/组/时长匹配，返回值与 now 无关 ——
// 这就是「不随登录滚动」的实现保证。
func LoadOrCreateOfflinePassCycle(path string, groupID int32, origOpen, origEnd int64, now time.Time) (OfflinePassCycle, bool, error) {
	duration := origEnd - origOpen
	if duration <= 0 {
		return OfflinePassCycle{}, false, fmt.Errorf("原始周期非法：open=%d end=%d（时长必须为正）", origOpen, origEnd)
	}
	if raw, err := os.ReadFile(path); err == nil {
		var cur OfflinePassCycle
		if jsonErr := json.Unmarshal(raw, &cur); jsonErr == nil &&
			cur.SchemaVersion == offlinePassCycleSchema &&
			cur.Epoch == offlinePassCycleEpoch &&
			cur.GroupID == groupID &&
			cur.OriginalOpen == origOpen && cur.OriginalEnd == origEnd &&
			cur.DurationSec == duration && cur.BaseUnix > 0 {
			return cur, false, nil
		}
		// 文件存在但口径不符：备份原文件后按当前时刻重建（不静默覆盖）。
		if bakErr := os.Rename(path, path+".bak"); bakErr != nil {
			return OfflinePassCycle{}, false, fmt.Errorf("周期文件口径不符且备份失败：%w", bakErr)
		}
	}
	local := now.In(offlinePassCycleTZ)
	base := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, offlinePassCycleTZ)
	cyc := OfflinePassCycle{
		SchemaVersion: offlinePassCycleSchema,
		Epoch:         offlinePassCycleEpoch,
		GroupID:       groupID,
		BaseUnix:      base.Unix(),
		BaseLocal:     base.Format("2006-01-02 15:04:05 -0700"),
		OriginalOpen:  origOpen,
		OriginalEnd:   origEnd,
		DurationSec:   duration,
		TimeZone:      offlinePassCycleTZName,
		Note:          "旧版舰队指令离线复刻周期：base=首次激活日 00:00(+08:00)，时长沿用原配表；非官方运营排期",
	}
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return OfflinePassCycle{}, false, fmt.Errorf("创建周期文件目录失败：%w", err)
		}
	}
	raw, err := json.MarshalIndent(cyc, "", "  ")
	if err != nil {
		return OfflinePassCycle{}, false, err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return OfflinePassCycle{}, false, fmt.Errorf("写入周期文件失败：%w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return OfflinePassCycle{}, false, fmt.Errorf("提交周期文件失败：%w", err)
	}
	return cyc, true, nil
}

// LoadOrCreateOfflinePassCycleForKey 读取或按 key 写入 v2 多键映射周期文件（offline_pass_cycle.json）：
//   - 若为 v2 文件且 cycles[key] 匹配当前组/时长，直接返回已有锚点（不重写、不漂移）；
//   - 若为 v2 文件但缺少 key，则保留其它键并原子追加该 key（绝不触发 .bak 互踢）；
//   - 若为旧版 v1 单条文件且结构合法，平滑迁移为 v2 map 条目并完整保留原 BaseUnix 锚点；
//   - 仅当文件损坏或 epoch 不兼容时才备份 .bak 后重建。
func LoadOrCreateOfflinePassCycleForKey(path, key string, groupID int32, origOpen, origEnd int64, now time.Time) (OfflinePassCycle, bool, error) {
	if key == "" || groupID <= 0 {
		return OfflinePassCycle{}, false, fmt.Errorf("周期键或组 ID 非法：key=%q groupID=%d", key, groupID)
	}
	duration := origEnd - origOpen
	if duration <= 0 {
		return OfflinePassCycle{}, false, fmt.Errorf("原始周期非法：open=%d end=%d（时长必须为正）", origOpen, origEnd)
	}

	var store OfflinePassCycleStore
	hasStore := false
	needMigrateWrite := false

	if raw, err := os.ReadFile(path); err == nil {
		var v2 OfflinePassCycleStore
		if json.Unmarshal(raw, &v2) == nil &&
			v2.SchemaVersion == offlinePassCycleSchemaV2 &&
			v2.Epoch == offlinePassCycleEpoch &&
			v2.Cycles != nil {
			store = v2
			hasStore = true
			if cur, ok := store.Cycles[key]; ok &&
				cur.Epoch == offlinePassCycleEpoch &&
				cur.GroupID == groupID &&
				cur.OriginalOpen == origOpen &&
				cur.OriginalEnd == origEnd &&
				cur.DurationSec == duration &&
				cur.BaseUnix > 0 {
				return cur, false, nil
			}
		} else {
			// 尝试平滑迁移旧版 v1 单条记录，保留原锚点而不踢出 .bak。
			var v1 OfflinePassCycle
			if json.Unmarshal(raw, &v1) == nil &&
				v1.SchemaVersion == offlinePassCycleSchema &&
				v1.Epoch == offlinePassCycleEpoch &&
				v1.GroupID > 0 &&
				v1.OriginalOpen > 0 &&
				v1.OriginalEnd > v1.OriginalOpen &&
				v1.DurationSec == v1.OriginalEnd-v1.OriginalOpen &&
				v1.BaseUnix > 0 {
				migratedKey := inferLegacyOfflineCycleKey(v1.GroupID, key, groupID)
				v1.SchemaVersion = offlinePassCycleSchemaV2
				store = OfflinePassCycleStore{
					SchemaVersion: offlinePassCycleSchemaV2,
					Epoch:         offlinePassCycleEpoch,
					Cycles:        map[string]OfflinePassCycle{migratedKey: v1},
				}
				hasStore = true
				needMigrateWrite = true
				if migratedKey == key &&
					v1.GroupID == groupID &&
					v1.OriginalOpen == origOpen &&
					v1.OriginalEnd == origEnd &&
					v1.DurationSec == duration {
					if err := writeOfflinePassCycleStoreAtomic(path, store); err != nil {
						return OfflinePassCycle{}, false, err
					}
					return v1, false, nil
				}
			} else {
				_ = os.Remove(path + ".bak")
				if bakErr := os.Rename(path, path+".bak"); bakErr != nil {
					return OfflinePassCycle{}, false, fmt.Errorf("周期文件口径不符且备份失败：%w", bakErr)
				}
			}
		}
	}

	if !hasStore {
		store = OfflinePassCycleStore{
			SchemaVersion: offlinePassCycleSchemaV2,
			Epoch:         offlinePassCycleEpoch,
			Cycles:        make(map[string]OfflinePassCycle, 4),
		}
	}

	local := now.In(offlinePassCycleTZ)
	base := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, offlinePassCycleTZ)
	cyc := OfflinePassCycle{
		SchemaVersion: offlinePassCycleSchemaV2,
		Epoch:         offlinePassCycleEpoch,
		GroupID:       groupID,
		BaseUnix:      base.Unix(),
		BaseLocal:     base.Format("2006-01-02 15:04:05 -0700"),
		OriginalOpen:  origOpen,
		OriginalEnd:   origEnd,
		DurationSec:   duration,
		TimeZone:      offlinePassCycleTZName,
		Note:          "通行证离线复刻周期(v2)：base=首次激活日 00:00(+08:00)，时长沿用原配表；非官方运营排期",
	}
	store.Cycles[key] = cyc
	if err := writeOfflinePassCycleStoreAtomic(path, store); err != nil {
		return OfflinePassCycle{}, false, err
	}
	_ = needMigrateWrite
	return cyc, true, nil
}

func inferLegacyOfflineCycleKey(legacyGroupID int32, reqKey string, reqGroupID int32) string {
	if legacyGroupID == reqGroupID && reqKey != "" {
		return reqKey
	}
	// 旧版舰队指令固定为 282900002；其余 2023xxxx 组来自新版通行证。
	if legacyGroupID >= 280000000 {
		return OfflinePassCycleKeyOld(legacyGroupID)
	}
	return OfflinePassCycleKeyNew(legacyGroupID)
}

func writeOfflinePassCycleStoreAtomic(path string, store OfflinePassCycleStore) error {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("创建周期文件目录失败：%w", err)
		}
	}
	raw, err := json.MarshalIndent(store, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(raw, '\n'), 0o644); err != nil {
		return fmt.Errorf("写入周期文件失败：%w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		return fmt.Errorf("提交周期文件失败：%w", err)
	}
	return nil
}

// ApplyOfflinePassCycles 对「已过期」的通行证组套用离线复刻周期。
//
// 只在原表窗口已经过去时生效（仍在原周期内的组一律不动，避免影响未来真表）；
// 改写的是内存中的 OpenTime/EndTime 与 OfflineCycle 标记，配置 JSON 文件保持原样。
func (m *ConfigManager) ApplyOfflinePassCycles(configDir string) error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.applyOfflinePassCyclesLocked(configDir)
}

// applyOfflinePassCyclesLocked 是加载器持写锁时使用的内部入口。
// 调用方必须已经持有 m.mu，本函数不会再获取 RWMutex。
func (m *ConfigManager) applyOfflinePassCyclesLocked(configDir string) error {
	if m == nil || len(m.eventPassGroups) == 0 {
		return nil
	}
	path := OfflinePassCyclePath(configDir)
	now := time.Now()
	for _, gid := range m.eventPassGroupIDsLocked() {
		g, ok := m.eventPassGroups[gid]
		if !ok || g == nil {
			continue
		}
		if g.OpenTime <= 0 || g.EndTime <= g.OpenTime {
			continue
		}
		if now.Unix() <= g.EndTime {
			// 原周期仍在进行：不介入。
			continue
		}
		cyc, _, err := LoadOrCreateOfflinePassCycleForKey(path, OfflinePassCycleKeyOld(g.ID), g.ID, g.OpenTime, g.EndTime, now)
		if err != nil {
			return fmt.Errorf("通行证组 %d 离线复刻周期失败：%w", g.ID, err)
		}
		start, end := cyc.Window()
		g.OfflineCycle = &cyc
		g.OpenTime = start
		g.EndTime = end
	}
	return nil
}

// OfflinePassCycleForGroup 返回某组实际使用的离线复刻周期（未套用返回 false）。
func (m *ConfigManager) OfflinePassCycleForGroup(groupID int32) (*OfflinePassCycle, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	g, ok := m.eventPassGroups[groupID]
	if !ok || g == nil || g.OfflineCycle == nil {
		return nil, false
	}
	cyc := *g.OfflineCycle
	return &cyc, true
}
