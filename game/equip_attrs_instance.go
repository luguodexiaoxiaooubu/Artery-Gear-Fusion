package game

// ============================================================================
// L4 装备/套装属性通道：实例口径（t5）
//
// 客户端有两处会显示装备加成，口径都必须与服务端一致：
//  1. 单件装备面板：Data/AGDataManager.lua:917-967 GetEquipAttrValue
//       t[equip.mainAttrs.propEnum] += equip.mainAttrs.value
//       for _, a := range equip.extraAttrs { ... t[a.propEnum] += a.value }
//     —— 只认服务端下发的【实例字段】。
//  2. AG 详情加成属性：UI/UIAGInfo/UIAGInfo_StrongTabCtrl.lua:728-733
//       m_BonusAttr = CountServerAttr(rankAttrs/equipsAttrs/suitAttrs/...)
//     —— 只认服务端聚合后的 equipsAttrs / suitAttrs。
//
// 历史缺陷：服务端聚合走 config.BuildEquipAttrs（EquipmakeData 的 槽位+档位 固定值）。
// 该口径对 tier=0 的装备（如 1-10 首通武器 41005001）与槽位 4/5/6 的随机主属性件
// 恒返回空，于是「单件面板有 73 攻击、角色详情加成 0」自相矛盾。
//
// 本文件改为【实例优先】：
//  - 主属性：实例 MainAttrs 有效即用；缺失时按真源表（ItemshowData.description_ex1
//    + (槽位,星级) 兜底）解析；最后才回退 EquipmakeData 槽位+档位。
//  - 副词条（Fix-04）：实例 ExtraAttrs 中 lock==false 且 PropEnum>0 的条目逐条计入
//    equips（与 AGDataManager.lua:938-960 同口径：lock==true 跳过；awakeAttr+element/
//    career 研究等级加成属外围演进，本切片按直加 value 口径，不臆造 researchLv 乘区）。
//  - 套装：按实例 SuitID 计数（客户端套装视图按下发 suitId 建立），
//    实例 SuitID 缺失时回退 EquiplistData.suitId[0]。
// ============================================================================

import (
	"fmt"
	"log"
	"math"
	"strconv"
	"sync"

	"server/config"
	"server/model"
)

var (
	// instanceMainAttrWarnSeen 按 tableId 去重：槽位 4/5（如 41015014）配表本身未填
	// description_ex1，服务端不臆造数值，保持零贡献并只告警一次，避免战斗请求刷屏。
	instanceMainAttrWarnSeen sync.Map
)

// buildInstanceEquipAttrs 计算一名战姬穿戴装备带来的 (equipsAttrs, suitAttrs)。
//
// 归属只认 deps.WornEquipIDs（实例 id），实例 → 配表 id 的映射只用同一请求内的
// deps.PlayerEquips 快照（与 ag_attr.go 既有纪律一致，禁止按 AgID 反推归属）。
func buildInstanceEquipAttrs(deps AttrDeps) (equips, suit []config.PropValue) {
	if len(deps.WornEquipIDs) == 0 {
		return nil, nil
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return nil, nil
	}

	// 热路径（<=16 件穿戴装备，常规最多 6 件）：若调用方预建了 EquipByID 则 O(1) 查表；
	// 否则单次线性匹配，零 map 分配。
	if len(deps.WornEquipIDs) <= 16 {
		var wornBuf [16]int32
		wornN := 0
		for _, id := range deps.WornEquipIDs {
			if id != 0 {
				wornBuf[wornN] = id
				wornN++
			}
		}
		if wornN == 0 {
			return nil, nil
		}
		var matched [16]*model.PlayerEquip
		if deps.EquipByID != nil {
			for j := 0; j < wornN; j++ {
				matched[j] = deps.EquipByID[wornBuf[j]]
			}
		} else {
			for _, pe := range deps.PlayerEquips {
				if pe == nil || pe.ID == 0 {
					continue
				}
				for j := 0; j < wornN; j++ {
					if pe.ID == wornBuf[j] {
						matched[j] = pe
					}
				}
			}
		}
		equips = make([]config.PropValue, 0, wornN*5)
		var suitBuf [16]int32
		suitN := 0
		for j := 0; j < wornN; j++ {
			pe := matched[j]
			if pe == nil || pe.TableID <= 0 {
				continue
			}
			if pv, ok := equipMainAttrPropValue(cfg, pe); ok {
				equips = append(equips, pv)
			}
			equips = appendEquipExtraAttrPropValuesForWearer(equips, cfg, pe, deps.WearerElement, deps.WearerCareer)
			suitBuf[suitN] = equipSuitIDOf(cfg, pe)
			suitN++
		}
		if suitN == 0 {
			return equips, nil
		}
		return equips, cfg.BuildSuitAttrsBySuitIDs(suitBuf[:suitN])
	}

	worn := wornEquipIDsFor(deps)
	if len(worn) == 0 {
		return nil, nil
	}
	index := deps.EquipByID
	if index == nil {
		index = indexPlayerEquips(deps.PlayerEquips)
	}
	equips = make([]config.PropValue, 0, len(worn)*5)
	suitIDs := make([]int32, 0, len(worn))
	for _, id := range worn {
		pe := index[id]
		if pe == nil || pe.TableID <= 0 {
			continue
		}
		if pv, ok := equipMainAttrPropValue(cfg, pe); ok {
			equips = append(equips, pv)
		}
		equips = appendEquipExtraAttrPropValuesForWearer(equips, cfg, pe, deps.WearerElement, deps.WearerCareer)
		suitIDs = append(suitIDs, equipSuitIDOf(cfg, pe))
	}
	if len(suitIDs) == 0 {
		return equips, nil
	}
	return equips, cfg.BuildSuitAttrsBySuitIDs(suitIDs)
}

// equipMainAttrPropValue 取一件装备实例的主属性（实例 → 真源表 → EquipmakeData 兜底）。
//
// 槽位 4/5（如 41015014）配表 ItemshowData.description_ex1 为空且 EquipmakeData 为
// ran/0：三源皆无时返回 ok=false（零贡献），调用方不得臆造数值；此处按 tableId 去重
// 记一次告警，与 storage 归一/铸造口径一致（见 equip_attr_normalize.go）。
func equipMainAttrPropValue(cfg *config.ConfigManager, pe *model.PlayerEquip) (config.PropValue, bool) {
	if pe.MainAttrs != nil && pe.MainAttrs.PropEnum > 0 && pe.MainAttrs.Value > 0 {
		return config.PropValue{PropEnum: pe.MainAttrs.PropEnum, Value: pe.MainAttrs.Value}, true
	}
	if prop, value, ok := cfg.ResolveEquipMainAttr(pe.TableID, nil); ok {
		return config.PropValue{PropEnum: prop, Value: value}, true
	}
	if attrs := cfg.BuildEquipMainAttrsByTableID([]int32{pe.TableID}); len(attrs) > 0 {
		return attrs[0], true
	}
	if _, seen := instanceMainAttrWarnSeen.LoadOrStore(pe.TableID, struct{}{}); !seen {
		log.Printf("[SQUAD] 装备实例无可信主属性（ItemshowData 未填 / 槽位4~6随机池），按零贡献回退不臆造: tableId=%d equip=%d（同类告警按 tableId 去重）", pe.TableID, pe.ID)
	}
	return config.PropValue{}, false
}

// appendEquipExtraAttrPropValuesForWearer 取一件装备实例的副词条，并按原版 AGDataManager.GetEquipAttrValue
// 与 Utility.GetEquipAttrValueWithResearchLv 口径结算深研属性/职业匹配加成：
//   - lock==true 跳过；PropEnum<=0 跳过；
//   - 当 equip.AwakeAttr > 0 && equip.AwakeLevel > 0 && a.PropEnum == equip.AwakeAttr 时，
//     若已知穿戴者属性/职业，则仅当 wearerElement == equip.Element && wearerCareer == equip.Career 时
//     累加 EquipresearchlvData_Xls[0..AwakeLevel-1].IncreaseRange 乘区；否则按原值直加。
func appendEquipExtraAttrPropValuesForWearer(out []config.PropValue, cfg *config.ConfigManager, pe *model.PlayerEquip, wearerElement, wearerCareer int32) []config.PropValue {
	if pe == nil || len(pe.ExtraAttrs) == 0 {
		return out
	}
	for _, a := range pe.ExtraAttrs {
		if a.Lock {
			continue
		}
		if a.PropEnum <= 0 {
			continue
		}
		val := a.Value
		if pe.AwakeAttr > 0 && pe.AwakeLevel > 0 && a.PropEnum == pe.AwakeAttr {
			matched := (wearerElement == 0 && wearerCareer == 0) ||
				(wearerElement == pe.Element && wearerCareer == pe.Career)
			if matched {
				val = CalcEquipAttrValueWithResearchLv(cfg, pe, a.PropEnum, val)
			}
		}
		out = append(out, config.PropValue{PropEnum: a.PropEnum, Value: val})
	}
	return out
}

func isResearchPercentProp(propEnum int32) bool {
	switch propEnum {
	case agAttrCrit, agAttrCmul, agAttrAcc, agAttrRes, agAttrAppend,
		agAttrAtkVary, agAttrDefVary, agAttrHPVary, agAttrSpdVary, agAttrRemould:
		return true
	default:
		return false
	}
}

// CalcEquipAttrValueWithResearchLv 对单条深研词条按客户端 Utility.GetEquipAttrValueWithResearchLv
// （Common/Utility.lua:18982-19062）精确结算增幅：
//   - AllIncrease = 1.0 + sum_{j=0}^{AwakeLevel-1}(IncreaseRange[j] / 10000.0)
//   - 速度（SPD=4）按 %.1f 的 baseValue/1000 乘 AllIncrease * 1000；
//   - 百分比词条按 %.1f 的 baseValue*0.1 乘 AllIncrease * 10；
//   - 其余固定值按 baseValue * AllIncrease；
//   - 截断小数后若小数部分 > 0.999 则向上进 1。
func CalcEquipAttrValueWithResearchLv(cfg *config.ConfigManager, pe *model.PlayerEquip, propEnum, baseValue int32) int32 {
	if cfg == nil || pe == nil || pe.AwakeLevel <= 0 || pe.AwakeAttr <= 0 || propEnum != pe.AwakeAttr {
		return baseValue
	}
	equipCfg, ok := cfg.GetEquip(pe.TableID)
	if !ok || equipCfg == nil {
		return baseValue
	}
	suitID := equipSuitIDOf(cfg, pe)
	if suitID <= 0 {
		return baseValue
	}
	allIncrease := 1.0
	for lv := int32(0); lv < pe.AwakeLevel; lv++ {
		if row, ok := cfg.GetEquipResearchLv(equipCfg.Type, suitID, pe.AwakeAttr, lv); ok && row != nil {
			allIncrease += float64(row.IncreaseRange) / 10000.0
		}
	}
	var result float64
	if propEnum == agAttrSpd {
		useNum, err := strconv.ParseFloat(fmt.Sprintf("%.1f", float64(baseValue)/1000.0), 64)
		if err != nil {
			useNum = float64(baseValue) / 1000.0
		}
		result = useNum * allIncrease * 1000.0
	} else if isResearchPercentProp(propEnum) {
		useNum, err := strconv.ParseFloat(fmt.Sprintf("%.1f", float64(baseValue)*0.1), 64)
		if err != nil {
			useNum = float64(baseValue) * 0.1
		}
		result = useNum * allIncrease * 10.0
	} else {
		result = float64(baseValue) * allIncrease
	}
	vr, vf := math.Modf(result)
	if vf > 0.999 {
		vr++
	}
	return int32(vr)
}

// equipSuitIDOf 取一件装备实例的套装 id：实例 SuitID → EquiplistData.suitId[0]。
func equipSuitIDOf(cfg *config.ConfigManager, pe *model.PlayerEquip) int32 {
	if pe.SuitID > 0 {
		return pe.SuitID
	}
	if def, ok := cfg.GetEquip(pe.TableID); ok && def != nil && len(def.SuitID) > 0 {
		return def.SuitID[0]
	}
	return 0
}
