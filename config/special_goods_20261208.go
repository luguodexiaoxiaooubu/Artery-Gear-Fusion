package config

import (
	"fmt"
	"log"
	mathrand "math/rand"
	"path/filepath"
	"sort"
)

// SpecialGoodsConfig 对应 server/data/config/SpecialgoodsData_Xls.json（4 行，id=1..4）。
//
// 原版真源：client_dump/configs_lua/SpecialgoodsData_Xls.lua:5-8，客户端在
// work/device_lua_all/unknown_f97c2a19.lua:307 显式 require：
//   - id=1 (note="可随机装备")          : data2 = 24 件随机装备表 ID（43070011..43307016）
//   - id=2 (note="装备数量概率")        : data3 = [[1,60],[2,25],[3,15]]
//   - id=3 (note="装备金色词条数量")    : data3 = [[1,50],[2,25],[3,25]]
//   - id=4 (note="装备品质（决定词条数量）"): data1 = 5
type SpecialGoodsConfig struct {
	ID    int32       `json:"id"`
	Note  string      `json:"note"`
	Data1 int32       `json:"data1"`
	Data2 IntList     `json:"data2"`
	Data3 IntListList `json:"data3"`
	Data4 IntList     `json:"data4"`
	Data5 int32       `json:"data5"`
	Data6 IntList     `json:"data6"`
}

const (
	SpecialGoodsRowEquipPool   int32 = 1 // 可随机装备列表（data2）
	SpecialGoodsRowEquipCount  int32 = 2 // 装备数量权重表（data3）
	SpecialGoodsRowGoldAffixes int32 = 3 // 金色词条数量权重表（data3）
	SpecialGoodsRowQuality     int32 = 4 // 装备品质（data1=5）
)

// SpecialGoodsEquipRoll 描述一次 SpecialgoodsData 权威随机装备抽取的规格。
type SpecialGoodsEquipRoll struct {
	EquipTableID   int32
	Quality        int32
	GoldSubAttrNum int32
}

func (m *ConfigManager) loadSpecialGoodsLocked(dir string) error {
	var rows map[int32]*SpecialGoodsConfig
	if err := loadOptionalJSONMap(filepath.Join(dir, "SpecialgoodsData_Xls.json"), &rows); err != nil {
		return fmt.Errorf("failed to load SpecialgoodsData: %w", err)
	}
	if rows == nil {
		rows = make(map[int32]*SpecialGoodsConfig)
	}
	m.specialGoods = rows
	if len(rows) > 0 {
		log.Printf("[CONFIG] SpecialgoodsData_Xls loaded: %d rows", len(rows))
	}
	return nil
}

// GetSpecialGoods 按主键（1..4）返回 SpecialgoodsData_Xls 行。
func (m *ConfigManager) GetSpecialGoods(id int32) (*SpecialGoodsConfig, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.specialGoods == nil {
		return nil, false
	}
	row, ok := m.specialGoods[id]
	return row, ok
}

// AllSpecialGoods 返回全部 SpecialgoodsData_Xls 行（按 ID 升序）。
func (m *ConfigManager) AllSpecialGoods() []*SpecialGoodsConfig {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(m.specialGoods) == 0 {
		return nil
	}
	out := make([]*SpecialGoodsConfig, 0, len(m.specialGoods))
	for _, row := range m.specialGoods {
		if row != nil {
			out = append(out, row)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// IsSpecialGoodsEquipID 判定某装备表 ID 是否属于 SpecialgoodsData[1].data2 装备池。
func (m *ConfigManager) IsSpecialGoodsEquipID(equipID int32) bool {
	if m == nil || equipID <= 0 {
		return false
	}
	row, ok := m.GetSpecialGoods(SpecialGoodsRowEquipPool)
	if !ok || row == nil || len(row.Data2) == 0 {
		return false
	}
	for _, id := range row.Data2 {
		if id == equipID {
			return true
		}
	}
	return false
}

// RollSpecialGoodsGoldCount 按 SpecialgoodsData[3].data3（金色词条数量权重）与
// SpecialgoodsData[4].data1（品质=5）掷出单件随机装备的金色词条数量与品质。
func (m *ConfigManager) RollSpecialGoodsGoldCount(rnd *mathrand.Rand) (goldCount, quality int32, ok bool) {
	if m == nil {
		return 0, 0, false
	}
	goldRow, okGold := m.GetSpecialGoods(SpecialGoodsRowGoldAffixes)
	qualRow, okQual := m.GetSpecialGoods(SpecialGoodsRowQuality)
	if !okGold || goldRow == nil || !okQual || qualRow == nil || qualRow.Data1 <= 0 {
		return 0, 0, false
	}
	g, okRoll := rollWeightedPairInt32(goldRow.Data3, rnd)
	if !okRoll || g <= 0 {
		return 0, 0, false
	}
	return g, qualRow.Data1, true
}

// RollSpecialGoodsEquips 严格按 SpecialgoodsData_Xls（id=1..4）执行服务端权威随机装备抽取：
//  1. 按 id=2 data3 权重抽取本次产出的装备数量（1:60 / 2:25 / 3:15）；
//  2. 每件装备从 id=1 data2（24 件）均匀抽取装备表 ID；
//  3. 每件装备按 id=3 data3 权重抽取金色词条数量（1:50 / 2:25 / 3:25）；
//  4. 品质取自 id=4 data1（5）。
//
// 任一配置行缺失或权重非法时 fail-closed 返回 (nil, false)，绝不臆造装备或概率。
func (m *ConfigManager) RollSpecialGoodsEquips(rnd *mathrand.Rand) ([]SpecialGoodsEquipRoll, bool) {
	if m == nil {
		return nil, false
	}
	poolRow, ok1 := m.GetSpecialGoods(SpecialGoodsRowEquipPool)
	cntRow, ok2 := m.GetSpecialGoods(SpecialGoodsRowEquipCount)
	goldRow, ok3 := m.GetSpecialGoods(SpecialGoodsRowGoldAffixes)
	qualRow, ok4 := m.GetSpecialGoods(SpecialGoodsRowQuality)
	if !ok1 || !ok2 || !ok3 || !ok4 || poolRow == nil || cntRow == nil || goldRow == nil || qualRow == nil {
		return nil, false
	}
	if len(poolRow.Data2) == 0 || qualRow.Data1 <= 0 {
		return nil, false
	}
	equipCount, okCnt := rollWeightedPairInt32(cntRow.Data3, rnd)
	if !okCnt || equipCount <= 0 {
		return nil, false
	}
	rolls := make([]SpecialGoodsEquipRoll, 0, equipCount)
	for i := int32(0); i < equipCount; i++ {
		var idx int
		if rnd != nil {
			idx = rnd.Intn(len(poolRow.Data2))
		} else {
			idx = mathrand.Intn(len(poolRow.Data2))
		}
		equipID := poolRow.Data2[idx]
		goldNum, okGold := rollWeightedPairInt32(goldRow.Data3, rnd)
		if !okGold || goldNum <= 0 || equipID <= 0 {
			return nil, false
		}
		rolls = append(rolls, SpecialGoodsEquipRoll{
			EquipTableID:   equipID,
			Quality:        qualRow.Data1,
			GoldSubAttrNum: goldNum,
		})
	}
	return rolls, true
}

func rollWeightedPairInt32(pairs [][]int32, rnd *mathrand.Rand) (int32, bool) {
	if len(pairs) == 0 {
		return 0, false
	}
	var total int64
	for _, p := range pairs {
		if len(p) >= 2 && p[1] > 0 {
			total += int64(p[1])
		}
	}
	if total <= 0 {
		return 0, false
	}
	var roll int64
	if rnd != nil {
		roll = rnd.Int63n(total)
	} else {
		roll = mathrand.Int63n(total)
	}
	var acc int64
	for _, p := range pairs {
		if len(p) < 2 || p[1] <= 0 {
			continue
		}
		acc += int64(p[1])
		if roll < acc {
			return p[0], true
		}
	}
	return 0, false
}
