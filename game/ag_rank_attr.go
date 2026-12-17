package game

// ============================================================================
// L3 军衔（数据链）属性通道 —— 公式内核
//
// 唯一真源（客户端实现，逐行复刻）：
//   work/device_lua_all/AGDataManager.lua:901-914  AGDataManager.GetRankAttrValue(agTableId, rankLv)
//     for k,v in pairs(AgrankData_Xls.xls) do
//         if v.agId == agTableId then
//             if rankLv >= v.num then
//                 local enum = Utility.TurnStringToPropEnumInt(v.main)
//                 if t[enum] then t[enum] = t[enum] + v.mainNum end
//             end
//         end
//     end
//   语义要点（与觉醒通道 GetTechAttrValue:875-898 的差异，逐条对照过）：
//     1. 计入范围是「num <= rankLv 的全部节点」，不是只取最后一级；
//     2. 数值列是**标量** mainNum（觉醒通道用的是数组 mainNum[1]）；
//     3. 未识别/非面板属性名（buff=18、skill=19）不计入 —— 客户端
//        CreateEmptyAttrList()(:820-872) 里没有这两个键，`t[enum]` 判空即跳过；
//     4. main 之外的 extra1/extraNum1 在军衔表里是「RANK 光环」，走
//        GetAGRankBuffPropNew(:1597-1618) 读 BuffseverData_Xls，属于战斗内 buff，
//        不是面板数值，本通道不计（且当前导出里 extraNum1 为损坏字符串，见
//        docs/analysis/config_numeric_restoration_20261111/CONFIG_IMPLEMENTATION.md）。
//
// 接线状态（阻断，见 CONFIG_IMPLEMENTATION.md §2 B-1）：
//   ag_attr.go:92 的 rankAttrChannel 仍是返回 nil 的占位。要接线需要一个能按
//   agId 枚举 AgrankData 行的入口，而 server/config 目前只有 GetAgRank(id)
//   （p0_tables.go:346-352，按主键取单行），没有「按 agId 取全部节点」的访问器。
//   本文件先把公式做成纯函数并挂好工厂，等访问器就位后一行接线即可。
// ============================================================================

import (
	"log"
	"sort"
	"strings"

	"server/combat"
	"server/config"
	"server/model"
	"server/pb"
)

// RankAttrValue 把「某个战姬的全部军衔节点」按 rankLv 累加成 AG_ATTR 映射。
//
// rows 由调用方按 agId 过滤后传入（客户端 :904 的 v.agId == agTableId）；
// rankLv 是当前数据链等级（model.ArmorGirl.Rank，4015 升链后的值）。
//
// 返回 nil 表示没有任何有效面板属性（rankLv<=0、rows 为空、或全部属性名不可识别），
// 与其它通道「nil 即全 0」的约定一致。
func RankAttrValue(rows []*config.AgRankConfig, rankLv int32) map[int32]int32 {
	if rankLv <= 0 || len(rows) == 0 {
		return nil
	}
	out := make(map[int32]int32, 3)
	for _, row := range rows {
		if row == nil || row.Num > rankLv {
			continue
		}
		enum, ok := config.PropStringEnum[row.Main]
		if !ok {
			continue
		}
		if enum == 18 || enum == 19 { // buff / skill：非面板属性（客户端空属性表里没有这两个键）
			continue
		}
		if row.MainNum == 0 {
			continue
		}
		out[enum] += row.MainNum
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// RankAttrChannel 用一组固定的军衔节点行构造可直接挂到 rankAttrChannel 的通道函数。
//
// 与 awakeAttrChannel(ag *model.ArmorGirl) map[int32]int32 同签名，接线时替换
// ag_attr.go:92 的占位即可；行来源就绪前不要接线（nil 通道 == 全 0，行为不变）。
func RankAttrChannel(rowsByTable map[int32][]*config.AgRankConfig) func(*model.ArmorGirl) map[int32]int32 {
	if len(rowsByTable) == 0 {
		return func(ag *model.ArmorGirl) map[int32]int32 { return nil }
	}
	return func(ag *model.ArmorGirl) map[int32]int32 {
		if ag == nil || ag.Rank <= 0 {
			return nil
		}
		return RankAttrValue(rowsByTable[ag.TableID], ag.Rank)
	}
}

// RankAttrMaxLevel 返回某个战姬的数据链上限（= 该 agId 的军衔节点条数）。
//
// 客户端 AGDataManager.lua:1383 用 `#m_AGRankData[tableId]` 判上限
// （UIAGRankUpgradeCtrl 的 m_MaxRank 同源），因此上限是**按战姬**的，
// 不是全局常量。server/handler/growth.go 目前用常量 armorGirlRankMax=6 兜底，
// 属阻断项（见 CONFIG_IMPLEMENTATION.md §2 B-1）。

// accumRankAttrs 把某战姬在 rankLv 下的军衔面板属性直接累加进固定数组（零 map 分配）。
func accumRankAttrs(tableID, rankLv int32, dst *[agAttrMaxSlot]int32) bool {
	if rankLv <= 0 || tableID <= 0 {
		return false
	}
	rows := config.AgRankRowsByTable(tableID)
	if len(rows) == 0 {
		return false
	}
	hasAny := false
	for _, row := range rows {
		if row == nil || row.Num > rankLv || row.MainNum == 0 {
			continue
		}
		enum, ok := config.PropStringEnum[row.Main]
		if !ok || enum <= 0 || enum == 18 || enum == 19 || int(enum) >= len(dst) {
			continue
		}
		dst[enum] += row.MainNum
		hasAny = true
	}
	return hasAny
}

func rankPropValsFromArr(arr *[agAttrMaxSlot]int32) []*pb.PropVal {
	count := 0
	for k := int32(1); k < agAttrMaxSlot; k++ {
		if arr[k] != 0 {
			count++
		}
	}
	if count == 0 {
		return []*pb.PropVal{}
	}
	pvs := make([]pb.PropVal, count)
	ints := make([]int32, count*2)
	out := make([]*pb.PropVal, count)
	idx := 0
	for k := int32(1); k < agAttrMaxSlot; k++ {
		v := arr[k]
		if v == 0 {
			continue
		}
		ints[idx*2] = k
		ints[idx*2+1] = v
		pvs[idx].PropEnum = &ints[idx*2]
		pvs[idx].Value = &ints[idx*2+1]
		out[idx] = &pvs[idx]
		idx++
	}
	return out
}

// RankAttrsPropVals 返回 ArmorGirlInfo.rankAttrs（proto 字段 21）的下发值。
//
// 与面板加成同源：都走 RankAttrValue，因此"面板里算进去的军衔属性"与
// "rankAttrs 里下发的军衔属性"逐值一致（客户端 UIAGInfo 的军衔分栏按这份渲染）。
// 无任何军衔属性时返回空切片（客户端 #rankAttrs 判空安全，绝不发 nil）。
func RankAttrsPropVals(ag *model.ArmorGirl) []*pb.PropVal {
	if ag == nil || ag.Rank <= 0 {
		return []*pb.PropVal{}
	}
	var arr [agAttrMaxSlot]int32
	if !accumRankAttrs(ag.TableID, ag.Rank, &arr) {
		return []*pb.PropVal{}
	}
	return rankPropValsFromArr(&arr)
}

// RankAttrsPropValsFor 按 (tableID, rankLv) 直接取，供没有 *model.ArmorGirl 的
// 装配点（编队/支线面板）复用同一份口径，避免各写一套。
func RankAttrsPropValsFor(tableID int32, rankLv int32) []*pb.PropVal {
	if rankLv <= 0 {
		return []*pb.PropVal{}
	}
	var arr [agAttrMaxSlot]int32
	if !accumRankAttrs(tableID, rankLv, &arr) {
		return []*pb.PropVal{}
	}
	return rankPropValsFromArr(&arr)
}

// RankMaxLevelOf 返回某战姬的数据链上限（该 agId 的节点条数）；未知/无行时返回 0。
//
// 客户端 UIAGRankUpgradeCtrl.lua:394 的 m_MaxRank = #m_LocalRankData 即此值；
// handler 侧用它替换写死的 armorGirlRankMax=6（0 时由调用方回退旧常量）。
func RankMaxLevelOf(tableID int32) int32 {
	return RankAttrMaxLevel(config.AgRankRowsByTable(tableID))
}

func RankAttrMaxLevel(rows []*config.AgRankConfig) int32 {
	var max int32
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.Num > max {
			max = row.Num
		}
	}
	return max
}

// RankAuraSpecs 把一个战姬的军衔节点解析成战斗内光环输入（t99）。
//
// 口径与面板通道 RankAttrValue 完全一致：计入「Num <= rankLv」的全部节点（客户端
// AGDataManager.lua:1601 的 `for i = rankLv, 1, -1`），差别只在取哪一列 ——
// 面板取 main/mainNum，光环只取 `Extra1 == "buff"` 行的 ExtraNum1（BuffseverData id）。
//
// 只输出**配表真实存在且能换算**的行：
//
//	· prop 无 AG_ATTR 对应（实测 e1atk/e2atk/e3atk/e1def/e2def/e3def）→ 跳过并记日志，不猜普通 atk；
//	· Extra1 == "skill" 的行（60 行，引用 150004xx 技能）不是属性光环 → 不处理；
//	· 输出按 (RowID, SevID) 升序，保证同一存档每次构造出同一个切片（测试与快照可比）。
func RankAuraSpecs(tableID, rankLv int32) []combat.RankAuraSpec {
	if tableID <= 0 || rankLv <= 0 {
		return nil
	}
	rows := config.AgRankRowsByTable(tableID)
	if len(rows) == 0 {
		return nil
	}
	out := make([]combat.RankAuraSpec, 0, 4)
	for _, row := range rows {
		if row == nil || row.Num > rankLv {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(row.Extra1), "buff") {
			continue
		}
		for _, sevID := range row.ExtraNum1 {
			if sevID <= 0 {
				continue
			}
			target, mods, ok := config.RankBuffModifierOf(sevID)
			if !ok {
				log.Printf("[RANK] 军衔光环跳过 tableId=%d row=%d sev=%d（prop 无 AG_ATTR 对应 / 目标类型未知 / 配表缺行）",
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
