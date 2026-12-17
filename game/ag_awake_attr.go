package game

// ============================================================================
// L2 科技（觉醒）属性通道（t240）
//
// 语义对齐客户端 UIAGInfo_TechTabCtrl.lua:423-520「觉醒详情」：
//   - main 是主属性名（atk/def/hp/spd/crit/cMul/acc/res/atkVary/defVary/
//     hpVary/spdVary 有数值）；main=="skill" 时 mainNum=[觉醒前技能id,
//     觉醒后技能id]（技能替换由 handler 4013 完成，本通道跳过）；
//     main=="buff" 是战斗内 buff（BuffseverData），也不产生面板数值。
//   - extra1/extra2 是附加固定属性（全表恒为 hp/atk）。
//
// 数值单位与 ArmorgirlData 的基础属性一致：hp/atk/def 为绝对值，crit/cMul/
// acc/res 为千分比面板值（120=12.0%），atkVary/defVary/hpVary/spdVary 为
// 千分比乘区（30=3%，见 ag_attr.go:329-333 的 attrVary 公式）。
//
// 累加范围是 1..awakeLevel 的**全部已激活等级**（客户端 :374 的
// "awakeLevel >= i 即已激活"），不是只取最后一级。
// ============================================================================

import (
	"log"
	"sort"
	"strings"

	"server/combat"
	"server/config"
	"server/model"
)

// accumAwakeAttrs 把 AwakeData_Xls 的 1..AwakeLevel 逐级累加进固定数组（零 map 分配）。
func accumAwakeAttrs(ag *model.ArmorGirl, dst *[agAttrMaxSlot]int32) bool {
	if ag == nil || ag.AwakeLevel <= 0 {
		return false
	}
	mgr, err := config.GetAwakeManager()
	if err != nil || mgr == nil {
		return false
	}
	hasAny := false
	for num := int32(1); num <= ag.AwakeLevel; num++ {
		row, ok := mgr.Get(ag.TableID, num)
		if !ok || row == nil {
			continue
		}
		if awakeAccumPropArr(dst, row.Main, row.MainNum) {
			hasAny = true
		}
		if awakeAccumPropArr(dst, row.Extra1, row.ExtraNum1) {
			hasAny = true
		}
		if awakeAccumPropArr(dst, row.Extra2, row.ExtraNum2) {
			hasAny = true
		}
	}
	return hasAny
}

func awakeAccumPropArr(dst *[agAttrMaxSlot]int32, name string, nums []int32) bool {
	if name == "" || len(nums) == 0 || nums[0] == 0 {
		return false
	}
	enum, ok := config.PropStringEnum[name]
	if !ok || enum <= 0 || enum == 18 || enum == 19 || int(enum) >= len(dst) {
		return false
	}
	dst[enum] += nums[0]
	return true
}

// AwakeAuraSpecs 把战姬已激活觉醒节点里 main=="buff"（18 行，num=3）的 BuffseverData
// 解析为战斗内光环输入（经 SquadUnitInput.RankAura 由 combat.applyRankAuraBuffsCore 按 bsTargetType 结算）。
//
// 依据：AwakeData_Xls 18 行 main=="buff"（mainNum 引用 BuffseverData 50900011/31/52/143/153/162，
// 全部 bsTargetType=2 队友光环）；客户端 AGDataManager.lua:875-898 将其从个人面板剔除，
// UIAGInfo_TechTabCtrl.lua:675-680,939-947 按 awakeLevel >= num 展示并激活。
func AwakeAuraSpecs(tableID, awakeLv int32) []combat.RankAuraSpec {
	if tableID <= 0 || awakeLv <= 0 {
		return nil
	}
	mgr, err := config.GetAwakeManager()
	if err != nil || mgr == nil {
		return nil
	}
	out := make([]combat.RankAuraSpec, 0, 2)
	for lv := int32(1); lv <= awakeLv; lv++ {
		row, ok := mgr.Get(tableID, lv)
		if !ok || row == nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(row.Main), "buff") {
			continue
		}
		for _, sevID := range row.MainNum {
			if sevID <= 0 {
				continue
			}
			target, mods, ok := config.RankBuffModifierOf(sevID)
			if !ok {
				log.Printf("[AWAKE] 觉醒光环跳过 tableId=%d row=%d sev=%d（prop 无对应 / 目标类型未知 / 配表缺行）",
					tableID, row.ID, sevID)
				continue
			}
			spec := combat.RankAuraSpec{RowID: row.ID, SevID: sevID, Target: target, Mods: make([]combat.AttrModifier, 0, len(mods))}
			for _, m := range mods {
				spec.Mods = append(spec.Mods, combat.AttrModifier{Enum: m.Enum, Value: m.Value})
			}
			out = append(out, spec)
		}
	}
	if len(out) == 0 {
		return nil
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].RowID != out[j].RowID {
			return out[i].RowID < out[j].RowID
		}
		return out[i].SevID < out[j].SevID
	})
	return out
}
