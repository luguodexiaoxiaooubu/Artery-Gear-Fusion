package config

// t91 编队族：SystemconfigData_Xls 99900052「可用小队数」合法队号集合。
//
// 真源：server/data/config/SystemconfigData_Xls.json（Lua 重建，见 t45 审计），
// data3 = {main:[1..10], eTower:[51..54], pvp:[61..64], rogue:[71]}。
// 1004 按 squadID upsert：合法但从未创建的特殊队（肉鸽 71 等）按需建队；
// 非法队号整包 fail-closed（防脏存档与篡改）。
// 1002 改名只接受已存在的队（特殊队须先经 1004 创建）。

import (
	"encoding/json"
	"fmt"
	"log"
	"path/filepath"
	"sort"
)

// formationSlotRow 复用 SystemConfig（data3 多态：99900004 行是 string，
// 强类型 map 会整表 Unmarshal 失败；只解 99900052 一行的 data3）。
type formationSlotRow = SystemConfig

// formationSlots 合法队号集合（只读；加载期构建）。
type formationSlots struct {
	valid  map[int32]bool
	groups map[int32]string
	order  []int32
}

// LoadFormationSlots 加载 99900052 队号集合（在 LoadAllConfigs 第 13 段调用）。
func (m *ConfigManager) LoadFormationSlots(dir string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.loadFormationSlotsLocked(dir)
}

func (m *ConfigManager) loadFormationSlotsLocked(dir string) error {
	rows := map[int32]*formationSlotRow{}
	if err := loadJSONMap(filepath.Join(dir, "SystemconfigData_Xls.json"), &rows); err != nil {
		return fmt.Errorf("failed to load SystemconfigData (formation slots): %w", err)
	}
	row, ok := rows[99900052]
	if !ok || row == nil {
		return fmt.Errorf("SystemconfigData 缺少 99900052 可用小队数")
	}
	groups := map[string][]int32{}
	if err := json.Unmarshal(row.Data3, &groups); err != nil {
		return fmt.Errorf("99900052.data3 不是分组表：%w", err)
	}
	seen := make(map[int32]bool)
	idGroups := make(map[int32]string)
	var order []int32
	// 固定分组顺序，保证 ValidSquadIDs 稳定输出（测试断言用）。
	for _, grp := range []string{"main", "eTower", "pvp", "rogue"} {
		for _, id := range groups[grp] {
			if !seen[id] {
				seen[id] = true
				idGroups[id] = grp
				order = append(order, id)
			}
		}
	}
	if len(order) == 0 {
		return fmt.Errorf("SystemconfigData 99900052.data3 为空")
	}
	sort.Slice(order, func(i, j int) bool { return order[i] < order[j] })
	m.formationSlots = &formationSlots{valid: seen, groups: idGroups, order: order}
	log.Printf("[CONFIG] FormationSlots loaded: %d squad ids", len(order))
	return nil
}

// IsValidSquadID 合法队号判定（未加载时 fail-closed 返回 false）。
func (m *ConfigManager) IsValidSquadID(id int32) bool {
	if m == nil {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.formationSlots == nil {
		return false
	}
	return m.formationSlots.valid[id]
}

// SquadIDGroup 返回合法队号所属分组（"main" / "eTower" / "pvp" / "rogue"，未知返回 ""）。
func (m *ConfigManager) SquadIDGroup(id int32) string {
	if m == nil {
		return ""
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.formationSlots == nil {
		return ""
	}
	return m.formationSlots.groups[id]
}

// IsValidSquadIDForBattleType 判断 squadID 是否允许用于指定 battleType。
//   - EnumBattle.Rogue (20): 只能用 "rogue" 组 (71)
//   - EnumBattle.arena (6): 允许 "pvp" 组 (61..64) 及兼容旧档 "main" 组 (1..10)
//   - EnumBattle.spire (5): 允许 "main" (1..10) 与三色塔 "eTower" (51..54)
//   - 其余玩法（含 EnumBattle.GuildBoss=12、EnumBattle.Catball=19、EnumBattle.TimeMain=9）: 必须属于 "main" 组 (1..10)
func (m *ConfigManager) IsValidSquadIDForBattleType(squadID, battleType, _ int32) bool {
	grp := m.SquadIDGroup(squadID)
	if grp == "" {
		return false
	}
	switch battleType {
	case 20: // EnumBattle.Rogue
		return grp == "rogue"
	case 6: // EnumBattle.arena
		return grp == "pvp" || grp == "main"
	case 5: // EnumBattle.spire (热熔裂缝用 main，三色塔用 eTower)
		return grp == "main" || grp == "eTower"
	default:
		return grp == "main"
	}
}

// ValidSquadIDs 合法队号升序表（测试/文档用）。
func (m *ConfigManager) ValidSquadIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.formationSlots == nil {
		return nil
	}
	return append([]int32(nil), m.formationSlots.order...)
}

// IsArmorGirlForbidBattle 根据 SystemconfigData 99900134.data2 判断该战姬表 ID 是否禁止上阵编队
// （如经验/升星/通用 RANK 猫球 type ∈ {3,4,5,6}）。
func (m *ConfigManager) IsArmorGirlForbidBattle(tableID int32) bool {
	if m == nil || tableID <= 0 {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	ag, ok := m.armorGirls[tableID]
	if !ok || ag == nil {
		return false
	}
	cfg, ok := m.systemConfigs[99900134]
	if !ok || cfg == nil {
		return false
	}
	for _, t := range cfg.Data2Ints() {
		if ag.Type == t {
			return true
		}
	}
	return false
}

// AreArmorGirlsSameAGConflict 判断两个战姬表 ID 是否触发 ArmorgirlData_Xls.sameAg 互斥（不能同队上阵）。
func (m *ConfigManager) AreArmorGirlsSameAGConflict(tableID1, tableID2 int32) bool {
	if m == nil || tableID1 <= 0 || tableID2 <= 0 {
		return false
	}
	if tableID1 == tableID2 {
		return true
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if ag1 := m.armorGirls[tableID1]; ag1 != nil {
		for _, s := range ag1.SameAG {
			if s == tableID2 {
				return true
			}
		}
	}
	if ag2 := m.armorGirls[tableID2]; ag2 != nil {
		for _, s := range ag2.SameAG {
			if s == tableID1 {
				return true
			}
		}
	}
	return false
}
