package config

// 支援战姬图鉴解锁组（UnlockData_Xls 的 unlockContentType5 部分）。
//
// 为什么单独落表：
//   - UnlockData 里支援组 contentType={3,5}，id 形如 21001/22001/23002；
//   - 客户端支援面板“已拥有”只认 HandbookDataManager.GetDataByType(5)，
//     即 m_HandbookData[5][SupportagData.id]；4034 只写 AGDataManager 的
//     支援列表，不会写这张图鉴表；
//   - 服务端此前只下发 195 个 contentType 含 1 的 AG 基线组与 contentType
//     含 11 的事件组，支援组永远不下发，面板因此恒显示“未获得”。
//
// 真源与导出：work/_gen_handbook_unlock.py（同时生成
// HandbookUnlockGroup_Xls.json 与本表），不得手工编辑 JSON。

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
)

// SupportHandbookGroupConfig 是一行支援战姬图鉴解锁组。
//
//   - ID         解锁组 id（客户端 HANDBOOKGROUP.id，如 22001）
//   - SupportIDs 该组解锁的 SupportagData_Xls 主键（如 22000001）
//   - ContentType 该组全部 content 类型（3=展示图鉴 5=支援战姬），仅供排查
type SupportHandbookGroupConfig struct {
	ID          int32   `json:"id"`
	SupportIDs  []int32 `json:"supportIds"`
	ContentType []int32 `json:"contentType"`
}

func (m *ConfigManager) loadSupportHandbookGroupsLocked(dir string) error {
	groups := make(map[int32]*SupportHandbookGroupConfig)
	bySupport := make(map[int32]int32)
	if err := loadJSONMap(filepath.Join(dir, "SupportHandbookGroup_Xls.json"), &groups); err != nil {
		if os.IsNotExist(err) {
			m.supportHandbookGroups = groups
			m.supportHandbookBySupport = bySupport
			log.Printf("[CONFIG] SupportHandbookGroup_Xls 缺失：支援图鉴组不下发（面板会显示未获得）")
			return nil
		}
		return fmt.Errorf("failed to load SupportHandbookGroup: %w", err)
	}

	ids := make([]int32, 0, len(groups))
	for id := range groups {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })

	kept, dropped := 0, 0
	for _, id := range ids {
		g := groups[id]
		if g == nil || id <= 0 || len(g.SupportIDs) == 0 {
			delete(groups, id)
			dropped++
			continue
		}
		if g.ID == 0 {
			g.ID = id
		}
		// 同一支援 id 只允许映射到一个组；按组 id 升序处理，保证确定性。
		filtered := make([]int32, 0, len(g.SupportIDs))
		for _, supportID := range g.SupportIDs {
			if supportID <= 0 {
				continue
			}
			if prev, ok := bySupport[supportID]; ok {
				log.Printf("[CONFIG] SupportHandbookGroup_Xls 支援 %d 同时属于组 %d/%d，保留 %d",
					supportID, prev, g.ID, prev)
				continue
			}
			bySupport[supportID] = g.ID
			filtered = append(filtered, supportID)
		}
		if len(filtered) == 0 {
			delete(groups, id)
			dropped++
			continue
		}
		g.SupportIDs = filtered
		kept++
	}
	m.supportHandbookGroups = groups
	m.supportHandbookBySupport = bySupport
	log.Printf("[CONFIG] SupportHandbookGroup_Xls 支援图鉴组 %d 组（丢弃空行 %d，支援映射 %d）",
		kept, dropped, len(m.supportHandbookBySupport))
	return nil
}

// SupportHandbookGroupFor 按支援战姬 id 反查图鉴解锁组 id。
func (m *ConfigManager) SupportHandbookGroupFor(supportID int32) (int32, bool) {
	if m == nil || supportID <= 0 {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	gid, ok := m.supportHandbookBySupport[supportID]
	return gid, ok
}

// IsSupportHandbookGroupID 报告 groupID 是否为已加载的支援战姬图鉴组（unlockContentType5）。
func (m *ConfigManager) IsSupportHandbookGroupID(groupID int32) bool {
	if groupID <= 0 {
		return false
	}
	if IsSupportHandbookGroupID(groupID) {
		return true
	}
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, ok := m.supportHandbookGroups[groupID]
	return ok
}
