package config

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// PropStringEnum 客户端 mt.lua 中 CONST.AG_ATTR 的字符串->枚举映射
// （Utility.Const.AttrStringEnumDic 用的就是这套）
var PropStringEnum = map[string]int32{
	"atk": 1, "def": 2, "hp": 3, "spd": 4,
	"crit": 5, "cMul": 6, "acc": 7, "res": 8,
	"append": 9, "counter": 10,
	"healVary": 11, "beDmg": 12, "beHeal": 13,
	"atkVary": 14, "defVary": 15, "hpVary": 16, "spdVary": 17,
	"buff": 18, "skill": 19,
	"expGain": 20, "remould": 9999,
}

// EquipMakeConfig EquipmakeData_Xls：装备主属性（槽位 + 档位 -> 属性类型与数值）
type EquipMakeConfig struct {
	ID        int32  `json:"id"`
	EquipID   int32  `json:"equipId"`
	CostID    int32  `json:"costId"`
	EquipType int32  `json:"equipType"`
	Type      int32  `json:"type"` // 槽位 1..6
	Sort      int32  `json:"sort"` // 档位 1..3
	PropType  string `json:"propType"`
	PropValue int32  `json:"propValue"`
}

// EquipSuitConfig EquipsuitData_Xls：套装效果
type EquipSuitConfig struct {
	ID      int32   `json:"id"`
	Name    string  `json:"name"`
	BaseNum int32   `json:"baseNum"` // 每多少件算一层
	Num     []int32 `json:"num"`     // 件数档位
	Prop    string  `json:"prop"`
	PropVal []int32 `json:"propVal"`
	Type    int32   `json:"type"`
}

// PropEnumName 属性枚举 -> 配表字符串名（仅用于日志/测试可读性）
func PropEnumName(enum int32) string {
	for k, v := range PropStringEnum {
		if v == enum {
			return k
		}
	}
	return "?"
}

// PropValue 属性键值对（协议 PropVal 的精简形式）
type PropValue struct {
	PropEnum int32
	Value    int32
}

// EquipSlotAndTier 从装备 id 解析 (槽位, 档位)。
// 装备 id 编码为 4100 + A + 0 + 档位 + 槽位（档位在下标6，槽位在下标7），例如：
//
//	41000011 -> 档1 槽1   41000021 -> 档2 槽1   41000012 -> 档1 槽2
//	41005011 -> 档1 槽1   41005016 -> 档1 槽6
//
// 不符合该编码的装备（如序章专属 41414143、体验关 47160371）返回 ok=false。
func EquipSlotAndTier(equipID int32) (slot int32, tier int32, ok bool) {
	s := strconv.Itoa(int(equipID))
	if len(s) != 8 || s[0:4] != "4100" {
		return 0, 0, false
	}
	tier = int32(s[6] - '0')
	slot = int32(s[7] - '0')
	if slot < 1 || slot > 6 || tier < 1 || tier > 9 {
		return 0, 0, false
	}
	return slot, tier, true
}

// suitCountForLocked 是客户端 EquipDataManager.GetActiveSuits 的等价实现。
// 调用方必须已经持有 m.mu。
func (m *ConfigManager) suitCountForLocked(equipIDs []int32) map[int32]int32 {
	counts := map[int32]int32{}
	for _, id := range equipIDs {
		if id <= 0 {
			continue
		}
		eq, ok := m.equips[id]
		if !ok || len(eq.SuitID) == 0 {
			continue
		}
		// 配表的 suitId 是"可成为的套装"候选池；装备实例最终属于哪一个由服务端决定。
		// 这里取候选池首项（客户端旧代码 dataConfig.suitId[1] 也是这个口径）。
		counts[eq.SuitID[0]]++
	}
	return counts
}

// BuildEquipAttrs 按配表计算一件战姬 6 件装备带来的属性。
//
// equipsAttrs：装备主属性（EquipmakeData 按 槽位+档位 查 atk/hp/def 固定值）
// suitAttrs  ：套装属性（EquipsuitData，按客户端 GetActiveSuits 的分层算法）
//
// 说明：
//   - 槽位 4/5/6 的主属性配表为 propType='ran'（随机/百分比池），配表本身不给具体数值，故不产出；
//   - prop 为 buff/skill 的套装是机制型（反击/吸血/免疫等），不产生面板属性，故不产出。
//
// t5 起本函数拆成主属性/套装两半：真实面板口径已改为「装备实例字段」
// （见 server/game/equip_attrs_instance.go），配表口径只在实例缺主属性时兜底。
// 本函数保持原行为不变（等价于 BuildEquipMainAttrsByTableID +
// BuildSuitAttrsByTableID），既有调用方与测试无需改动。
func (m *ConfigManager) BuildEquipAttrs(equipIDs []int32) (equipsAttrs, suitAttrs []PropValue) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.buildEquipMainAttrsByTableIDLocked(equipIDs), m.buildSuitAttrsByTableIDLocked(equipIDs)
}

// BuildEquipMainAttrsByTableID 按【配表 id】计算装备主属性（EquipmakeData 槽位+档位口径）。
//
// 局限（历史缺陷，t5 已用真源表补齐）：EquipSlotAndTier 要求 id 形如
// 4100<S><T>（tier=s[6]、slot=s[7]），而 1-10 首通武器 41005001 的 s[6]='0'
// → tier=0 → 直接跳过；槽位 4/5/6 的 EquipmakeData 是 propType="ran"/propValue=0。
// 因此该口径对这些装备恒返回空，必须由调用方先用实例字段/真源表解析。
func (m *ConfigManager) BuildEquipMainAttrsByTableID(equipIDs []int32) (equipsAttrs []PropValue) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.buildEquipMainAttrsByTableIDLocked(equipIDs)
}

// buildEquipMainAttrsByTableIDLocked 的调用方必须已经持有 m.mu。
func (m *ConfigManager) buildEquipMainAttrsByTableIDLocked(equipIDs []int32) (equipsAttrs []PropValue) {
	for _, id := range equipIDs {
		if id <= 0 {
			continue
		}
		// 真源优先：ItemshowData.description_ex1（客户端 Tooltip/ConstructEquip 同一份）。
		if prop, value, ok := m.resolveEquipMainAttrLocked(id, nil); ok {
			equipsAttrs = append(equipsAttrs, PropValue{PropEnum: prop, Value: value})
			continue
		}
		slot, tier, ok := EquipSlotAndTier(id)
		if !ok {
			continue
		}
		if eq, has := m.equips[id]; has && eq.Type > 0 && eq.Type != slot {
			// id 解析出的槽位与配表 type 不一致，说明该 id 不是这套编码，跳过以免算错
			continue
		}
		mk := m.equipMakeBySlotTierLocked(slot, tier)
		if mk == nil {
			continue
		}
		enum, known := PropStringEnum[mk.PropType]
		if !known || mk.PropType == "ran" || mk.PropValue == 0 {
			continue
		}
		equipsAttrs = append(equipsAttrs, PropValue{PropEnum: enum, Value: mk.PropValue})
	}
	return equipsAttrs
}

// BuildSuitAttrsByTableID 按【配表 id】计算套装属性（套装 id 取 EquiplistData.suitId[0]）。
func (m *ConfigManager) BuildSuitAttrsByTableID(equipIDs []int32) []PropValue {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.buildSuitAttrsByTableIDLocked(equipIDs)
}

// buildSuitAttrsByTableIDLocked 的调用方必须已经持有 m.mu。
func (m *ConfigManager) buildSuitAttrsByTableIDLocked(equipIDs []int32) []PropValue {
	return m.buildSuitAttrsLocked(m.suitCountForLocked(equipIDs))
}

// BuildSuitAttrsBySuitIDs 按【实例 suitId 列表】计算套装属性。
//
// 客户端套装视图按实例 suitId 建立（EquipData 用下发的 equip.suitId），
// 因此实例口径必须用实例 suitId 计数，而不是反查 EquiplistData。
func (m *ConfigManager) BuildSuitAttrsBySuitIDs(suitIDs []int32) []PropValue {
	if len(suitIDs) == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if len(suitIDs) <= 8 {
		var ids [8]int32
		var cnts [8]int32
		n := 0
		for _, id := range suitIDs {
			if id <= 0 {
				continue
			}
			found := false
			for i := 0; i < n; i++ {
				if ids[i] == id {
					cnts[i]++
					found = true
					break
				}
			}
			if !found {
				ids[n] = id
				cnts[n] = 1
				n++
			}
		}
		if n == 0 {
			return nil
		}
		var suitAttrs []PropValue
		for i := 0; i < n; i++ {
			if pv, ok := m.buildSuitAttrEntryLocked(ids[i], cnts[i]); ok {
				suitAttrs = append(suitAttrs, pv)
			}
		}
		return suitAttrs
	}
	counts := make(map[int32]int32, len(suitIDs))
	for _, id := range suitIDs {
		if id > 0 {
			counts[id]++
		}
	}
	return m.buildSuitAttrsLocked(counts)
}

func (m *ConfigManager) buildSuitAttrEntryLocked(suitID, n int32) (PropValue, bool) {
	suit, ok := m.equipSuits[suitID]
	if !ok || suit.BaseNum <= 0 || len(suit.PropVal) == 0 {
		return PropValue{}, false
	}
	if suit.Prop == "buff" || suit.Prop == "skill" {
		return PropValue{}, false // 机制型套装，不产生面板属性
	}
	enum, known := PropStringEnum[suit.Prop]
	if !known {
		return PropValue{}, false
	}
	layers := n / suit.BaseNum
	if layers <= 0 {
		return PropValue{}, false
	}
	return PropValue{PropEnum: enum, Value: suit.PropVal[0] * layers}, true
}

// buildSuitAttrsLocked 套装分层算法：件数 / baseNum = 层数，每层加 propVal[0]。
// 调用方必须已经持有 m.mu。
func (m *ConfigManager) buildSuitAttrsLocked(counts map[int32]int32) (suitAttrs []PropValue) {
	for suitID, n := range counts {
		if pv, ok := m.buildSuitAttrEntryLocked(suitID, n); ok {
			suitAttrs = append(suitAttrs, pv)
		}
	}
	return suitAttrs
}

// equipMakeBySlotTierLocked 取某槽位某档位的主属性配置（同槽位同档位在配表中唯一）。
// 调用方必须已经持有 m.mu。
func (m *ConfigManager) equipMakeBySlotTierLocked(slot, tier int32) *EquipMakeConfig {
	for _, mk := range m.equipMakes {
		if mk.Type == slot && mk.Sort == tier {
			return mk
		}
	}
	return nil
}

// ============================================================================
// CmdID 4006 装备强化 —— 副词条随机池 EquipextrapropData_Xls
// ============================================================================

// EquipExtraPropConfig EquipextrapropData_Xls：装备副词条随机池（2092 行）。
//
// regionColour 与 regionValue 的关系：regionValue 是 len(regionColour)+1 个
// 档位分界点，第 i 档（regionColour[i]）的取值闭区间是
//
//	[regionValue[i], regionValue[i+1]-1]
//
// 全表只有两种形态：[2,3,4,5]（2087 行）与 [5]（5 行退化配置，见
// degenerateExtraPropIDs）。
type EquipExtraPropConfig struct {
	ID           int32   `json:"id"`
	Prop         string  `json:"prop"` // spd/hp/crit/cMul/acc/atk/atkVary/hpVary/res/def/defVary
	TipsOrder    int32   `json:"tipsOrder"`
	RegionColour []int32 `json:"regionColour"`
	RegionValue  []int32 `json:"regionValue"`
}

// GetEquip 按 tableId 取装备配置（EquiplistData_Xls）。
func (m *ConfigManager) GetEquip(id int32) (*EquipConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.equips[id]
	return cfg, ok
}

// GetEquipSuit 按 suitId 取套装配置（EquipsuitData_Xls）。
//
// 用途：CmdID 4010 装备分解回收按 suitType 查表
// （客户端 EquipDataManager.GetEquipCastReturn 用 EquipsuitData_Xls[...].type），
// 而 ExtrapropdisassembleData_Xls 的四维首键正是这个 suitType。
func (m *ConfigManager) GetEquipSuit(id int32) (*EquipSuitConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.equipSuits[id]
	return cfg, ok
}

// GetEquipExtraProp 按 propID 取副词条池配置。
func (m *ConfigManager) GetEquipExtraProp(id int32) (*EquipExtraPropConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.equipExtraProps[id]
	return cfg, ok
}

// GetEquipExtraProps 返回全部副词条池配置（只读快照，测试/校验用）。
func (m *ConfigManager) GetEquipExtraProps() map[int32]*EquipExtraPropConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[int32]*EquipExtraPropConfig, len(m.equipExtraProps))
	for k, v := range m.equipExtraProps {
		out[k] = v
	}
	return out
}

// EquipExtraPropIDs 返回全部 propID（升序，便于可复现的遍历/测试）。
func (m *ConfigManager) EquipExtraPropIDs() []int32 {
	m.mu.RLock()
	if m.sortedStaticCachesReady {
		out := cloneSlice(m.equipExtraPropIDsSorted)
		m.mu.RUnlock()
		return out
	}
	ids := make([]int32, 0, len(m.equipExtraProps))
	for id := range m.equipExtraProps {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// EquipIDs 返回全部装备配置 id（升序）。
func (m *ConfigManager) EquipIDs() []int32 {
	m.mu.RLock()
	if m.sortedStaticCachesReady {
		out := cloneSlice(m.equipIDsSorted)
		m.mu.RUnlock()
		return out
	}
	ids := make([]int32, 0, len(m.equips))
	for id := range m.equips {
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// subAttrRangeLocked 返回 propID 在档位 intensify 下的取值闭区间 [min, max]。
//
// 区间公式的唯一出处（对齐客户端 EquipDataManager.lua:1047~1059
// GetEquipExtralPropRange），调用方必须已持有 m.mu：
//
//	idx = regionColour 中首次出现 intensify 的下标
//	min = regionValue[idx],  max = regionValue[idx+1] - 1
//
// ok=false 表示该 propID 在该档位【没有合法取值】，两种成因：
//  1. intensify ∉ regionColour（该 propID 不覆盖这一档）；
//  2. 区间为空，即 max < min。配表有 134 行形如 regionValue=[0,1,1,1,1]，
//     其 3/4/5 档按上式得到 [1,0]。【假设 A5】空区间一律视为"无值"：
//     宁可少抽一个退化词条，也绝不产出越界值（客户端对越界值的行为未知，
//     崩或显示异常都不可接受），因此不得把空区间收成单点。
func (m *ConfigManager) subAttrRangeLocked(cfg *EquipExtraPropConfig, intensify int32) (min, max int32, ok bool) {
	if cfg == nil {
		return 0, 0, false
	}
	idx := -1
	for i, c := range cfg.RegionColour {
		if c == intensify {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(cfg.RegionValue) {
		return 0, 0, false
	}
	min = cfg.RegionValue[idx]
	max = cfg.RegionValue[idx+1] - 1
	if max < min {
		return 0, 0, false // 假设 A5：空区间 = 无合法值
	}
	return min, max, true
}

// GetSubAttrRange 返回 propID 在档位 intensify 下的取值闭区间 [min, max]。
//
// 区间公式见 subAttrRangeLocked（唯一出处，本函数只负责加读锁）。
// ok=false 表示该 propID 不覆盖该档位，或该档区间为空（【假设 A5】）；
// 调用方必须跳过该候选，绝不可按空区间取值。
func (m *ConfigManager) GetSubAttrRange(propID, intensify int32) (min, max int32, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, has := m.equipExtraProps[propID]
	if !has {
		return 0, 0, false
	}
	return m.subAttrRangeLocked(cfg, intensify)
}

// NextSubAttrIntensify 返回 propID 在 cur 档之上的下一档（用于已满 4 条时的跳点）。
// ok=false 表示 cur 已是该 propID 的最高档（或 cur 不在 regionColour 内）。
func (m *ConfigManager) NextSubAttrIntensify(propID, cur int32) (int32, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, has := m.equipExtraProps[propID]
	if !has {
		return 0, false
	}
	for i, c := range cfg.RegionColour {
		if c == cur && i+1 < len(cfg.RegionColour) {
			return cfg.RegionColour[i+1], true
		}
	}
	return 0, false
}

// SubAttrPropEnum 返回 propID 对应的属性枚举（PropStringEnum）。
func (m *ConfigManager) SubAttrPropEnum(propID int32) (int32, bool) {
	m.mu.RLock()
	cfg, has := m.equipExtraProps[propID]
	m.mu.RUnlock()
	if !has {
		return 0, false
	}
	enum, known := PropStringEnum[cfg.Prop]
	if !known {
		return 0, false
	}
	return enum, true
}

// StrictLegalMaxEquipStar 与原版真 6★ 副词条 ID 区间常量（EquipextrapropData 第 6 块：50000408..50000418）。
// 注：50000474..50000539 为 7★ 块，50000540..50000803 为 8★ 块。
const (
	StrictLegalMaxEquipStar int32 = 6
	CanonicalSubAttrMinID   int32 = 50000408
	CanonicalSubAttrMaxID   int32 = 50000418
)

// StrictLegalEquipEnabled 报告是否启用严格合法装备限制（AGF_STRICT_LEGAL_EQUIP=1/true/yes/on）。
// 按请求动态读取环境变量，保证单测可通过 t.Setenv 切换且默认（未设置）保持关闭。
func StrictLegalEquipEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AGF_STRICT_LEGAL_EQUIP"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (m *ConfigManager) canonicalSubAttrMaxMapLocked() map[int32]int32 {
	maxMap := make(map[int32]int32, 11)
	if m == nil {
		return maxMap
	}
	for id := CanonicalSubAttrMinID; id <= CanonicalSubAttrMaxID; id++ {
		row := m.equipExtraProps[id]
		if row == nil {
			continue
		}
		enum, known := PropStringEnum[row.Prop]
		if !known {
			continue
		}
		if _, maxV, ok := m.subAttrRangeLocked(row, 5); ok && maxV > maxMap[enum] {
			maxMap[enum] = maxV
		}
	}
	return maxMap
}

func (m *ConfigManager) isStrictLegalSubAttrRowLocked(row *EquipExtraPropConfig, canonMax map[int32]int32) bool {
	if row == nil {
		return false
	}
	// 彻底剔除 50000001..50000077 序章/NPC/开发行（含其中数值未超 6★ 的行）。
	if row.ID >= 50000001 && row.ID <= 50000077 {
		return false
	}
	enum, known := PropStringEnum[row.Prop]
	if !known {
		return false
	}
	// 排除仅含 [5] 档的退化 NPC/开发行（如 50000045/46/56/67/68）。
	if len(row.RegionColour) < 4 {
		return false
	}
	limit := canonMax[enum]
	for _, c := range row.RegionColour {
		if _, maxV, ok := m.subAttrRangeLocked(row, c); ok && limit > 0 && maxV > limit {
			return false
		}
	}
	return true
}

// CanonicalSubAttrPropID 返回 propEnum 对应的原版真 6★ 副词条配表行 ID（50000408..50000418）。
func (m *ConfigManager) CanonicalSubAttrPropID(propEnum int32) int32 {
	if m == nil || propEnum <= 0 {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for id := CanonicalSubAttrMinID; id <= CanonicalSubAttrMaxID; id++ {
		if row := m.equipExtraProps[id]; row != nil && PropStringEnum[row.Prop] == propEnum {
			return id
		}
	}
	canonMax := m.canonicalSubAttrMaxMapLocked()
	var best int32
	for id, row := range m.equipExtraProps {
		if row != nil && PropStringEnum[row.Prop] == propEnum && m.isStrictLegalSubAttrRowLocked(row, canonMax) {
			if id > best {
				best = id
			}
		}
	}
	return best
}

// CanonicalSubAttrMax 返回 propEnum 在正规 6★ 副词条第 5 档下的最大合法存值。
func (m *ConfigManager) CanonicalSubAttrMax(propEnum int32) (int32, bool) {
	if m == nil || propEnum <= 0 {
		return 0, false
	}
	propID := m.CanonicalSubAttrPropID(propEnum)
	if propID <= 0 {
		return 0, false
	}
	_, maxV, ok := m.GetSubAttrRange(propID, 5)
	if !ok || maxV <= 0 {
		return 0, false
	}
	return maxV, true
}

// IsStrictLegalSubAttrPropID 报告 propID 是否属于严格合法装备允许的可玩副词条池。
func (m *ConfigManager) IsStrictLegalSubAttrPropID(propID int32) bool {
	if m == nil || propID <= 0 {
		return false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	row := m.equipExtraProps[propID]
	return m.isStrictLegalSubAttrRowLocked(row, m.canonicalSubAttrMaxMapLocked())
}

// CanonicalSubAttrStarRange 返回指定星级（1..6；>6 钳制到 6★）在 EquipextrapropData_Xls 中
// 对应的标准 11 属性副词条行闭区间 [minID, maxID]。
//
// 配表核实结论（2092 行；50000078..50000473 每星级 6 槽位 × 11 属性 = 66 行，同星级 6 组完全一致；
// 3★~6★ 区间已与 ItemshowEquipAttr_Xls 固定装备预览副词条逐档交叉核验）：
//   - 1★：50000078..50000088（全为 [0,1,1,1,1] 零值退化行，1★ 装备无副词条）
//   - 2★：50000144..50000154
//   - 3★：50000210..50000220
//   - 4★：50000276..50000286
//   - 5★：50000342..50000352
//   - 6★：50000408..50000418（同 CanonicalSubAttrMinID..CanonicalSubAttrMaxID）
//
// 严禁映射到 7★（50000474..50000539）、8★（50000540..50000803）或序章/NPC 行（50000001..50000077）。
func CanonicalSubAttrStarRange(star int32) (minID, maxID int32, ok bool) {
	if star < 1 {
		return 0, 0, false
	}
	if star > StrictLegalMaxEquipStar {
		star = StrictLegalMaxEquipStar
	}
	base := int32(50000078) + (star-1)*66
	return base, base + 10, true
}

// SubAttrCandidatesForStar 返回指定星级（1..6；>6 钳制到 6★）在 targetIntensify 档位下
// 可产出正值（min<=max 且 max>0）的标准副词条 propID 列表（升序）。
//
// 按星级隔离候选池，严禁混入 7★/8★（50000474..50000803）或序章/NPC 行（50000001..50000077）。
// 1★ 标准行均为 [0,1,1,1,1] 零值退化行，返回空切片。
// 仅当精简测试配置完全缺失对应星级标准行段时，才安全回退到严格合法可玩行（仍排除 NPC 与 7★/8★）。
func (m *ConfigManager) SubAttrCandidatesForStar(star, targetIntensify int32) []int32 {
	if m == nil || star <= 0 {
		return nil
	}
	minID, maxID, ok := CanonicalSubAttrStarRange(star)
	if !ok {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	rangePresent := false
	ids := make([]int32, 0, 11)
	for id := minID; id <= maxID; id++ {
		row, exists := m.equipExtraProps[id]
		if !exists || row == nil {
			continue
		}
		rangePresent = true
		if _, maxV, valid := m.subAttrRangeLocked(row, targetIntensify); valid && maxV > 0 {
			ids = append(ids, id)
		}
	}
	if rangePresent {
		return ids
	}

	canonMax := m.canonicalSubAttrMaxMapLocked()
	fallback := make([]int32, 0, len(m.equipExtraProps))
	for id, row := range m.equipExtraProps {
		if id >= 50000474 && id <= 50000803 {
			continue
		}
		if !m.isStrictLegalSubAttrRowLocked(row, canonMax) {
			continue
		}
		if _, maxV, valid := m.subAttrRangeLocked(row, targetIntensify); valid && maxV > 0 {
			fallback = append(fallback, id)
		}
	}
	sort.Slice(fallback, func(i, j int) bool { return fallback[i] < fallback[j] })
	return fallback
}

// SubAttrPropIDForStarAndEnum 返回指定星级（1..6；>6 钳制到 6★）与属性枚举对应的
// 标准副词条配表行 ID（位于 CanonicalSubAttrStarRange(star) 内）。
// 仅当精简测试配置缺失标准星级行段时，安全回退到严格合法且不含 7★/8★ 的匹配行。
func (m *ConfigManager) SubAttrPropIDForStarAndEnum(star, propEnum int32) (int32, bool) {
	if m == nil || star <= 0 || propEnum <= 0 {
		return 0, false
	}
	minID, maxID, ok := CanonicalSubAttrStarRange(star)
	if !ok {
		return 0, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	rangePresent := false
	for id := minID; id <= maxID; id++ {
		row, exists := m.equipExtraProps[id]
		if !exists || row == nil {
			continue
		}
		rangePresent = true
		if PropStringEnum[row.Prop] == propEnum {
			return id, true
		}
	}
	if rangePresent {
		return 0, false
	}

	canonMax := m.canonicalSubAttrMaxMapLocked()
	var best int32
	for id, row := range m.equipExtraProps {
		if id >= 50000474 && id <= 50000803 {
			continue
		}
		if row == nil || PropStringEnum[row.Prop] != propEnum {
			continue
		}
		if !m.isStrictLegalSubAttrRowLocked(row, canonMax) {
			continue
		}
		if best == 0 || id < best {
			best = id
		}
	}
	return best, best > 0
}

// SubAttrCandidates 返回在 targetIntensify 档位【可产出合法值】的全部 propID（升序）。
//
// 入池条件（两条同时满足，任一不满足即剔除）：
//  1. 【红线 2】targetIntensify ∈ regionColour：5 行 [5] 退化配置在 2/3/4 档
//     不可用，否则客户端拿到的词条档位与 regionColour 不匹配会崩；
//  2. 【假设 A5】该档区间非空（min <= max），判定复用 GetSubAttrRange
//     （即 subAttrRangeLocked），不在此重复实现区间公式。
//
// 条件 2 剔除的是配表中 134 行"零宽档位"（regionValue=[0,1,1,1,1] 的 3/4/5
// 档）：空区间没有任何合法取值，宁可少抽一个退化词条，也绝不产出越界值。
// 开启严格合法装备模式（AGF_STRICT_LEGAL_EQUIP=1）时，额外过滤超越正规 6★ 上限的
// 非可玩 NPC/测试词条行。
func (m *ConfigManager) SubAttrCandidates(targetIntensify int32) []int32 {
	strict := StrictLegalEquipEnabled()
	m.mu.RLock()
	if m.sortedStaticCachesReady && targetIntensify >= 1 && targetIntensify <= 5 {
		var out []int32
		if strict {
			out = cloneSlice(m.strictSubAttrCandidatesByIntensify[targetIntensify])
		} else {
			out = cloneSlice(m.subAttrCandidatesByIntensify[targetIntensify])
		}
		m.mu.RUnlock()
		return out
	}
	var canonMax map[int32]int32
	if strict {
		canonMax = m.canonicalSubAttrMaxMapLocked()
	}
	ids := make([]int32, 0, len(m.equipExtraProps))
	for id, cfg := range m.equipExtraProps {
		// subAttrRangeLocked 已内含条件 1（intensify ∉ regionColour 时 ok=false）
		// 与条件 2（空区间时 ok=false），故两者共用同一份区间公式。
		if _, _, ok := m.subAttrRangeLocked(cfg, targetIntensify); !ok {
			continue
		}
		if strict && !m.isStrictLegalSubAttrRowLocked(cfg, canonMax) {
			continue
		}
		ids = append(ids, id)
	}
	m.mu.RUnlock()
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// degenerateExtraPropIDs 配表中 regionColour=[5]、regionValue=[a,a+1] 的 5 行
// 退化配置。它们【是合法的】（第 5 档仍可取到 a 这一个值），
// 加载期不变量校验不得把它们判为错误。
var degenerateExtraPropIDs = []int32{50000045, 50000046, 50000056, 50000067, 50000068}

// DegenerateExtraPropIDs 返回退化配置 id 列表（只读副本，测试/文档对照用）。
func DegenerateExtraPropIDs() []int32 {
	out := make([]int32, len(degenerateExtraPropIDs))
	copy(out, degenerateExtraPropIDs)
	return out
}

// validateEquipExtraProps 加载期不变量校验（fail-fast）。
//
// 违反任一条即返回 error，由 GetConfigManager 的 log.Fatalf 终止进程：
// 空表/坏表会让每个玩家拿不到合法词条，带病启动比直接崩溃危险得多。
// Caller must already hold m.mu (LoadAllConfigs acquires the write lock).
func (m *ConfigManager) validateEquipExtraProps() error {
	if len(m.equipExtraProps) == 0 {
		return fmt.Errorf("EquipextrapropData_Xls is empty")
	}
	ids := make([]int32, 0, len(m.equipExtraProps))
	for id := range m.equipExtraProps {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	for _, id := range ids {
		cfg := m.equipExtraProps[id]
		if cfg == nil {
			return fmt.Errorf("EquipextrapropData_Xls[%d] is null", id)
		}
		if len(cfg.RegionColour) == 0 {
			return fmt.Errorf("EquipextrapropData_Xls[%d] has empty regionColour", id)
		}
		// 不变量 1：档位分界点个数 = 档位数 + 1
		if len(cfg.RegionValue) != len(cfg.RegionColour)+1 {
			return fmt.Errorf("EquipextrapropData_Xls[%d]: len(regionValue)=%d != len(regionColour)+1=%d",
				id, len(cfg.RegionValue), len(cfg.RegionColour)+1)
		}
		// 不变量 2：每个档位 ∈ {2,3,4,5}（0/1 会让客户端崩）
		for _, c := range cfg.RegionColour {
			if c < 2 || c > 5 {
				return fmt.Errorf("EquipextrapropData_Xls[%d]: regionColour contains illegal intensify %d (want 2..5)", id, c)
			}
		}
		// 不变量 3：regionValue 单调不减（否则区间 max < min）
		for i := 1; i < len(cfg.RegionValue); i++ {
			if cfg.RegionValue[i] < cfg.RegionValue[i-1] {
				return fmt.Errorf("EquipextrapropData_Xls[%d]: regionValue not monotonic at index %d (%v)",
					id, i, cfg.RegionValue)
			}
		}
	}
	return nil
}

// GetEquipMake 按 makeId 取装备制造配方配置（EquipmakeData_Xls）。
func (m *ConfigManager) GetEquipMake(id int32) (*EquipMakeConfig, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.equipMakes[id]
	return cfg, ok
}

// ExtraPropUpCostConfig 对应 ExtrapropupcostData_Xls：装备淬炼/熔铸费用表
type ExtraPropUpCostConfig struct {
	ID          int32 `json:"id"`
	Star        int32 `json:"star"`
	Quality     int32 `json:"quality"`
	SuitType    int32 `json:"suitType"`
	GoldAttrNum int32 `json:"goldAttrNum"`
	CostID      int32 `json:"costID"`
}

var (
	extraPropUpCostsOnce sync.Once
	extraPropUpCosts     map[int32]*ExtraPropUpCostConfig
)

func initExtraPropUpCosts() {
	candidates := configDirCandidates("")
	for _, c := range candidates {
		p := filepath.Join(c, "ExtrapropupcostData_Xls.json")
		fi, err := os.Stat(p)
		if err != nil {
			if !os.IsNotExist(err) {
				log.Printf("[CONFIG] ExtrapropupcostData_Xls 访问失败: path=%s err=%v", p, err)
				return
			}
			continue
		}
		if fi.IsDir() {
			continue
		}
		var m map[int32]*ExtraPropUpCostConfig
		if err := loadJSONMap(p, &m); err != nil {
			log.Printf("[CONFIG] ExtrapropupcostData_Xls 加载失败: path=%s err=%v", p, err)
			return
		}
		if len(m) > 0 {
			extraPropUpCosts = m
			return
		}
	}
}

// GetExtraPropUpCost 按 (star, quality, suitType, goldAttrNum) 查找熔铸/淬炼消耗配置。
func (m *ConfigManager) GetExtraPropUpCost(star, quality, suitType, goldAttrNum int32) (*ExtraPropUpCostConfig, bool) {
	var table map[int32]*ExtraPropUpCostConfig
	if m != nil {
		m.mu.RLock()
		table = m.extraPropUpCosts
		m.mu.RUnlock()
	}
	if table == nil {
		extraPropUpCostsOnce.Do(initExtraPropUpCosts)
		table = extraPropUpCosts
	}
	for _, cfg := range table {
		if cfg != nil && cfg.Star == star && cfg.Quality == quality && cfg.SuitType == suitType && cfg.GoldAttrNum == goldAttrNum {
			return cfg, true
		}
	}
	return nil, false
}

// EquipResearchLvConfig 对应 EquipresearchlvData_Xls：装备觉醒/深研配置表
type EquipResearchLvConfig struct {
	ID             int32 `json:"id"`
	EquipType      int32 `json:"EquipType"`
	SuitType       int32 `json:"SuitType"`
	ExtraPropType  int32 `json:"ExtraPropType"`
	ResearchLv     int32 `json:"ResearchLv"`
	IncreaseRange  int32 `json:"IncreaseRange"`
	MaxLv          int32 `json:"MaxLv"`
	UpgradeConsume int32 `json:"UpgradeConsume"`
}

type equipResearchKey struct {
	equipType  int32
	suitType   int32
	propType   int32
	researchLv int32
}

var (
	equipResearchLvsOnce sync.Once
	equipResearchLvs     map[equipResearchKey]*EquipResearchLvConfig
)

func initEquipResearchLvs() {
	candidates := configDirCandidates("")
	for _, dir := range candidates {
		p := filepath.Join(dir, "EquipresearchlvData_Xls.json")
		byID := make(map[int32]*EquipResearchLvConfig)
		if err := loadJSONMap(p, &byID); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			log.Printf("[CONFIG] EquipresearchlvData_Xls 加载失败: path=%s err=%v", p, err)
			return
		}
		if len(byID) == 0 {
			continue
		}
		lvs := make(map[equipResearchKey]*EquipResearchLvConfig, len(byID))
		for _, cfg := range byID {
			if cfg == nil {
				continue
			}
			lvs[equipResearchKey{
				equipType:  cfg.EquipType,
				suitType:   cfg.SuitType,
				propType:   cfg.ExtraPropType,
				researchLv: cfg.ResearchLv,
			}] = cfg
		}
		equipResearchLvs = lvs
		return
	}
}

// GetEquipResearchLv 按（装备类型, 套装, 词条类型, 研究等级）取装备觉醒/深研行。
func (m *ConfigManager) GetEquipResearchLv(equipType, suitType, propType, researchLv int32) (*EquipResearchLvConfig, bool) {
	var table map[equipResearchKey]*EquipResearchLvConfig
	if m != nil {
		m.mu.RLock()
		table = m.equipResearchLvs
		m.mu.RUnlock()
	}
	if table == nil {
		equipResearchLvsOnce.Do(initEquipResearchLvs)
		table = equipResearchLvs
	}
	cfg, ok := table[equipResearchKey{
		equipType:  equipType,
		suitType:   suitType,
		propType:   propType,
		researchLv: researchLv,
	}]
	return cfg, ok
}

// ============================================================================
// t16：装备研究开关消耗表 EquipresearchData_Xls（6 行）
//
// 该表此前零引用（既无结构体也无加载）。惰性单例，可选表：缺失只让「研究开关
// 消耗」降级为空，不阻断启动。消费点（装备研究协议）服务端尚未实现。
// ============================================================================
var (
	equipResearchMu     sync.RWMutex
	equipResearchDir    string
	equipResearchEpoch  uint64
	equipResearchLoaded bool
	equipResearch       map[int32]*EquipResearchConfig
	equipResearchErr    error
)

// EquipResearchTable 返回装备研究开关消耗表（按 resolveAGConfigDir() 与全局重载代次缓存，
// 支持目录切换与热重载自动刷新）。
func EquipResearchTable() (map[int32]*EquipResearchConfig, error) {
	dir, err := resolveAGConfigDir()
	if err != nil {
		return nil, err
	}
	dirKey := normalizeConfigDirKey(dir)
	epoch := currentGlobalConfigReloadEpoch()

	equipResearchMu.RLock()
	if equipResearchLoaded && equipResearchDir == dirKey && equipResearchEpoch == epoch {
		tbl, loadErr := equipResearch, equipResearchErr
		equipResearchMu.RUnlock()
		return tbl, loadErr
	}
	equipResearchMu.RUnlock()

	equipResearchMu.Lock()
	defer equipResearchMu.Unlock()
	if equipResearchLoaded && equipResearchDir == dirKey && equipResearchEpoch == epoch {
		return equipResearch, equipResearchErr
	}
	tbl := make(map[int32]*EquipResearchConfig)
	loadErr := loadJSONMap(filepath.Join(dir, "EquipresearchData_Xls.json"), &tbl)
	if loadErr != nil {
		log.Printf("[CONFIG] EquipresearchData 未加载（%v）：研究开关消耗降级为空", loadErr)
	}
	equipResearchDir = dirKey
	equipResearchEpoch = epoch
	equipResearch = tbl
	equipResearchErr = loadErr
	equipResearchLoaded = true
	return tbl, loadErr
}

// GetEquipResearch 返回装备研究开关消耗行。
func GetEquipResearch(id int32) (*EquipResearchConfig, bool) {
	tbl, err := EquipResearchTable()
	if err != nil || len(tbl) == 0 {
		return nil, false
	}
	c, ok := tbl[id]
	return c, ok
}
