package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
)

// ============================================================================
// 装备主属性真源：ItemshowData_Xls 的 description_ex1 / description_ex2 / description_ex3
// ============================================================================
//
// 为什么需要这张表：
//   - client_dump/configs/ItemshowData_Xls.json 的 description_ex1 被旧抽取脚本在第一个
//     逗号处截断（"{1"），服务端拿不到主属性词条与数值，铸造出来的装备只能是空壳
//     （协议 mainAttrs = {propEnum:0, value:0} → 客户端 I18nUtility.GetAttrName(0)
//     回退显示 "attr_0"、数值 0）。
//   - 客户端 Utility.ConstructEquip（Common/Utility.lua:8269-8341）与装备 Tooltip
//     （UI/Misc/UIEquipTipCtrl.lua:371-433）都以 ItemshowData 为唯一真源：
//         description_ex1 = {属性枚举, 数值}   —— 主属性
//         description_ex2 = {{propEnum,intensify,value},...} —— 副词条预览
//         description_ex3 = {套装 id}
//   - 因此这两张表按 docs/reviews/config-truncation-audit.md 的『新表接入铁律』从
//     client_dump/lua/Game/Excel/ItemshowData_Xls.lua 重建（生成器
//     work/_gen_itemshow_equip_attr.py），禁止直接拷 client_dump 的 JSON。

// EquipShowSubAttr 词条（主属性或副词条预览）：
//   - 主属性只用 PropEnum/Value；
//   - 副词条预览额外带 Intensify（客户端 Tooltip 用 math.max(intensify,1) 决定条数）。
type EquipShowSubAttr struct {
	PropEnum  int32 `json:"propEnum"`
	Intensify int32 `json:"intensify"`
	Value     int32 `json:"value"`
}

// EquipShowAttrConfig ItemshowEquipAttr_Xls：单件装备的配表主属性（Lua 重建）。
//
// MainProp/MainValue 为 0 表示「该装备配表本身没填主属性」（如序章试用件
// 41015014/41015015 的 description_ex1 是空表），此时服务端保持原样并记日志，
// 绝不臆造数值。
type EquipShowAttrConfig struct {
	ID        int32              `json:"id"`
	Type      int32              `json:"type"`
	Quality   int32              `json:"quality"`
	MainProp  int32              `json:"mainProp"`
	MainValue int32              `json:"mainValue"`
	SuitID    int32              `json:"suitId"`
	SubAttrs  []EquipShowSubAttr `json:"subAttrs"`
}

// HasMainAttr 配表是否给了可用的主属性（词条与数值都 > 0）。
func (c *EquipShowAttrConfig) HasMainAttr() bool {
	return c != nil && c.MainProp > 0 && c.MainValue > 0
}

// EquipMainAttrPoolConfig ItemshowEquipAttrFallback_Xls：按 (槽位, 星级) 兜底的主属性池。
//
// 只覆盖槽位 1~3：实测 ItemshowData 里同 (槽位,星级) 的主属性一致
// （槽位1/3星=攻击73、槽位2/3星=生命361、槽位3/3星=防御41 …）。
// 槽位 4~6 的主属性在设计上就是随机池（同 (槽位,星级) 出现多种词条，且 spd=3000
// 这类千分比口径尚未证实），服务端不臆造 —— 那里继续留空，交给后续随机池切片。
//
// 主键 = Slot*100 + Star（loadJSONMap 只接受十进制整数键）。
type EquipMainAttrPoolConfig struct {
	Slot    int32              `json:"slot"`
	Star    int32              `json:"star"`
	Options []EquipShowSubAttr `json:"options"`
}

// maxEquipStarForPool 兜底池的星级上界（配表实测 star 1..8）。
const maxEquipStarForPool = 9

// loadEquipShowAttrTables 加载两张装备主属性表（缺文件降级，损坏 JSON / 非 NotExist 错误显式返回）。
func loadEquipShowAttrTables(dir string, m *ConfigManager) error {
	if err := loadJSONMap(filepath.Join(dir, "ItemshowEquipAttr_Xls.json"), &m.equipShowAttrs); err != nil {
		m.equipShowAttrs = nil
		return err
	}
	log.Printf("[CONFIG] ItemshowEquipAttr_Xls loaded: %d rows", len(m.equipShowAttrs))

	if err := loadJSONMap(filepath.Join(dir, "ItemshowEquipAttrFallback_Xls.json"), &m.equipMainAttrPool); err != nil {
		m.equipMainAttrPool = nil
		if errors.Is(err, os.ErrNotExist) {
			// 单件真值表已经加载成功，兜底池缺失只降级到「没有 (槽位,星级) 兜底」。
			log.Printf("[CONFIG] ItemshowEquipAttrFallback_Xls 未加载（%v）：槽位1~3 (槽位,星级) 主属性兜底已禁用", err)
			return nil
		}
		return fmt.Errorf("failed to load ItemshowEquipAttrFallback: %w", err)
	}
	log.Printf("[CONFIG] ItemshowEquipAttrFallback_Xls loaded: %d pools", len(m.equipMainAttrPool))
	return nil
}

// GetEquipShowAttr 取单件装备的配表主属性行（未加载/无该行返回 nil）。
func (m *ConfigManager) GetEquipShowAttr(tableID int32) *EquipShowAttrConfig {
	if m == nil || tableID <= 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.equipShowAttrs[tableID]
}

// lookupMainAttrPool 取 (槽位,星级) 的主属性池；缺该键时按最近星级回退。
// 调用方必须已持有 m.mu 的读锁（见 ResolveEquipMainAttr）。
func (m *ConfigManager) lookupMainAttrPool(slot, star int32) *EquipMainAttrPoolConfig {
	if m == nil || len(m.equipMainAttrPool) == 0 || slot <= 0 {
		return nil
	}
	if p := m.equipMainAttrPool[slot*100+star]; p != nil && len(p.Options) > 0 {
		return p
	}
	// 星级缺失（配表里该星级没样本）：取星级最接近的池，距离相同取低星级（更保守）。
	var best *EquipMainAttrPoolConfig
	bestDist := int32(1 << 30)
	for s := int32(1); s <= maxEquipStarForPool; s++ {
		p := m.equipMainAttrPool[slot*100+s]
		if p == nil || len(p.Options) == 0 {
			continue
		}
		d := s - star
		if d < 0 {
			d = -d
		}
		if d < bestDist {
			best, bestDist = p, d
		}
	}
	return best
}

// ResolveEquipMainAttr 解析一件装备应有的主属性（词条枚举 + 数值）。
//
// 取值顺序：
//  1. ItemshowData 单件真值（description_ex1，客户端 Tooltip 用的就是它）；
//  2. (槽位, 星级) 兜底池（只覆盖槽位 1~3；星级缺失取最近星级）。
//
// pick 为 nil 时取池内第一项（确定性，便于测试）；非 nil 时以 pick(len(options)) 选一项
// （服务端铸造想给随机主属性时传入）。返回 ok=false 表示「没有可信来源」，
// 调用方必须保持原状并记日志，禁止臆造。
func (m *ConfigManager) ResolveEquipMainAttr(tableID int32, pick func(n int) int) (prop, value int32, ok bool) {
	if m == nil || tableID <= 0 {
		return 0, 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.resolveEquipMainAttrLocked(tableID, pick)
}

// resolveEquipMainAttrLocked uses the same config snapshot as the caller.
// The caller must hold m.mu.
func (m *ConfigManager) resolveEquipMainAttrLocked(tableID int32, pick func(n int) int) (prop, value int32, ok bool) {
	if row := m.equipShowAttrs[tableID]; row.HasMainAttr() {
		return row.MainProp, row.MainValue, true
	}
	eq := m.equips[tableID]
	if eq == nil || eq.Type < 1 || eq.Type > 3 {
		return 0, 0, false
	}
	pool := m.lookupMainAttrPool(eq.Type, eq.Star)
	if pool == nil {
		return 0, 0, false
	}
	idx := 0
	if pick != nil {
		if n := len(pool.Options); n > 0 {
			idx = pick(n)
			if idx < 0 || idx >= n {
				idx = 0
			}
		}
	}
	opt := pool.Options[idx]
	if opt.PropEnum <= 0 || opt.Value <= 0 {
		return 0, 0, false
	}
	return opt.PropEnum, opt.Value, true
}

// ResolveEquipSuitID 解析一件装备的套装 id：优先 ItemshowData 的 description_ex3，
// 取不到返回 0（调用方继续用 EquiplistData.suitId[0] 兜底）。
func (m *ConfigManager) ResolveEquipSuitID(tableID int32) int32 {
	if m == nil || tableID <= 0 {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if row := m.equipShowAttrs[tableID]; row != nil && row.SuitID > 0 {
		return row.SuitID
	}
	return 0
}
