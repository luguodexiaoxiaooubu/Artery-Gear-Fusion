package config

// t97：专武全表数据驱动的等级链解析（ExclusiveweaponData_Xls +
// ExclusiveweaponlevellinkData_Xls）。
//
// 动机：此前「专武 → 当前等级 → 等阶 + 版本技能替换」的走查逻辑只存在于
// game/weapon_skill.go（assembleWeapon），且战斗侧看不到同一份解析结果；
// t29 报告缺陷 13 指出 combat/exclusive_weapon.go 只硬编码 5 件专武。
//
// 本文件把等级链走查收敛为配表层的单点实现，覆盖**全表 72 件专武**：
//   - milestone 行（level ∈ {1,10,20,30}）的 skillChange=[before,after] 是版本
//     技能链，after 即该档位的可执行技能 overview；
//   - 等级链方向：after(lv10).before == after(lv1)，依次串联（全表实测 72/72）；
//   - 等阶真值唯一来源是 milestone 行的 level（WeaponTierOfLevel）。
//
// 纪律（fail-closed）：等级行缺失、skillChange 形态非法、milestone 等级非常规时
// 返回 ok=false，由调用方保持原生技能与原生面板，绝不猜值。
// 版本技能行本身是否存在于 SkilloverviewData 由 combat/game 调用方判定
// （主表 + 分片 _1/_2 合并后，全表 72 件 × 4 阶共 288 项均存在于 SkilloverviewData）。

import (
	"encoding/json"
	"sort"
	"strings"
)

// ExclusiveWeaponChange 描述某件专武在某个 milestone 档位上的技能版本替换。
type ExclusiveWeaponChange struct {
	WeaponID int32 // 专武 id（ExclusiveweaponData.id，如 1001）
	Level    int32 // milestone 等级（1/10/20/30）
	Tier     int   // 等阶 0..3（与 WeaponTierOfLevel 同口径）
	BeforeOv int32 // 替换前技能 overview（链上一档的 after）
	AfterOv  int32 // 替换后技能 overview（该档位可执行技能）
}

// weaponLevelPair 解析等级行的 skillChange=[before, after] 双元组。
// 级内行（{}）或形态异常返回 ok=false（与 WeaponLevelAfter 同源，额外保留 before）。
func weaponLevelPair(row *ExclusiveWeaponLevelRow) (before, after int32, ok bool) {
	if row == nil || len(row.SkillChange) == 0 {
		return 0, 0, false
	}
	if !strings.HasPrefix(strings.TrimSpace(string(row.SkillChange)), "[") {
		return 0, 0, false
	}
	var pair []int32
	if err := json.Unmarshal(row.SkillChange, &pair); err != nil || len(pair) != 2 {
		return 0, 0, false
	}
	if pair[1] <= 0 {
		return 0, 0, false
	}
	return pair[0], pair[1], true
}

// ExclusiveWeaponIDs 返回全表专武 id（升序）。用于全表数据驱动核对与测试。
func (m *ConfigManager) ExclusiveWeaponIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.exclusiveWeaponIDsSorted)
	}
	ids := make([]int32, 0, len(m.exclusiveWeapons))
	for id, w := range m.exclusiveWeapons {
		if w == nil {
			continue
		}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// GetExclusiveWeaponIDs 全局便捷入口。
func GetExclusiveWeaponIDs() []int32 {
	return GetConfigManager().ExclusiveWeaponIDs()
}

// ExclusiveWeaponChangeForLevel 解析某件专武在**指定等级**下生效的版本替换。
//
// 走查口径与 game.assembleWeapon 一致：从当前等级行向下找最后一行非空 skillChange
// （级内行的 skillChange 是 {} 空对象，自然跳过），该行必须是 milestone 等级。
// 当前等级行缺失、整条链无有效行、或命中行的 level 非常规 milestone ⇒ ok=false。
func (m *ConfigManager) ExclusiveWeaponChangeForLevel(weaponID, level int32) (ExclusiveWeaponChange, bool) {
	if m == nil || weaponID <= 0 {
		return ExclusiveWeaponChange{}, false
	}
	if level < 1 {
		level = 1
	}
	if level > 30 {
		// 等级越界不向下钳位：30 级以上在等级链里不存在，钳位等于替调用方猜档位。
		return ExclusiveWeaponChange{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cur, ok := m.exclusiveWeaponLevels[weaponID*1000+level]
	if !ok || cur == nil {
		return ExclusiveWeaponChange{}, false
	}
	from := cur.Level
	if from <= 0 {
		from = level
	}
	for lv := from; lv >= 1; lv-- {
		row, ok := m.exclusiveWeaponLevels[weaponID*1000+lv]
		if !ok || row == nil {
			continue
		}
		before, after, ok := weaponLevelPair(row)
		if !ok {
			continue
		}
		tier := WeaponTierOfLevel(row.Level)
		if tier < 0 {
			continue
		}
		return ExclusiveWeaponChange{
			WeaponID: weaponID,
			Level:    row.Level,
			Tier:     tier,
			BeforeOv: before,
			AfterOv:  after,
		}, true
	}
	return ExclusiveWeaponChange{}, false
}

// ExclusiveWeaponMilestoneChanges 返回该专武全部 milestone 替换（按等级升序）。
// 用于「通用技能升级链」核对：before/after 必须首尾相连、等阶严格 0..3 递增。
func (m *ConfigManager) ExclusiveWeaponMilestoneChanges(weaponID int32) []ExclusiveWeaponChange {
	if m == nil || weaponID <= 0 {
		return nil
	}
	out := make([]ExclusiveWeaponChange, 0, 4)
	for _, lv := range []int32{1, 10, 20, 30} {
		ch, ok := m.ExclusiveWeaponChangeForLevel(weaponID, lv)
		if !ok || ch.Level != lv {
			continue
		}
		out = append(out, ch)
	}
	return out
}

// ExclusiveWeaponVersionSkill 返回该专武在某等级下的版本技能配表行与等阶。
// 版本技能行缺失（全表 23 件，多为未上线 AG 的 154xxx 段）时 ok=false。
func (m *ConfigManager) ExclusiveWeaponVersionSkill(weaponID, level int32) (*SkillOverviewConfig, int, bool) {
	ch, ok := m.ExclusiveWeaponChangeForLevel(weaponID, level)
	if !ok {
		return nil, 0, false
	}
	ov, ok := m.GetSkillOverview(ch.AfterOv)
	if !ok || ov == nil {
		return nil, 0, false
	}
	return ov, ch.Tier, true
}

// ExclusiveWeaponBasePassives 返回该专武在某等级下的「基础被动」载荷
// （版本技能的 lvNPassive 列，按技能等级就近取值）。
//
// 语义依据：专武版本技能 isPassive=1 时（全表 10 件，如 1021 首脑狂热），
// 被动效果完全由该技能的 lvNPassive → BuffstateData 承载；等级取原生技能等级
// （1..6），版本技能自身 6 档 ladder 与之一一对应。
func (m *ConfigManager) ExclusiveWeaponBasePassives(weaponID, level, skillLevel int32) []int32 {
	ov, _, ok := m.ExclusiveWeaponVersionSkill(weaponID, level)
	if !ok || ov == nil {
		return nil
	}
	if skillLevel <= 0 {
		skillLevel = 1
	}
	ids := ov.Passive(skillLevel)
	if len(ids) == 0 {
		return nil
	}
	out := make([]int32, 0, len(ids))
	for _, id := range ids {
		if id > 0 {
			out = append(out, id)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
