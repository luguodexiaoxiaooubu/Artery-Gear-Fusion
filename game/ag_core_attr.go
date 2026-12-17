package game

// ============================================================================
// L5 核心属性通道（t27）
//
// 客户端依据（逐字）：
//   - work/device_lua_all/mt.lua:1227-1285 CONST.AG_ATTR：REMOULD = 9999
//     「义肢化率」，是与 ATK/DEF/HP… 并列的属性枚举。
//   - work/device_lua_all/AGDataManager.lua:760-800：
//       GetAGAllProp        → result[CONST.AG_ATTR.REMOULD] = {propEnum = REMOULD, value = agData.xls.remould}
//       CompletedAGAttrs    → 追加 {propEnum = REMOULD, value = agData.xls.remould}
//     即「核心属性」唯一有客户端构造公式的字段就是 ArmorgirlData.remould → propEnum 9999。
//   - work/device_lua_all/AGDataManager.lua:969-978 CountServerAttr：coreAttrs 按
//     propEnum 纯加法并进面板「加成属性」（UIAGInfo_StrongTabCtrl.lua:1463），不乘不叠乘。
//
// ⚠ t51 更正：本通道已停用（不下发 REMOULD=9999）。原 t27 的「核心属性 = ArmorgirlData.remould」
// 判断在客户端能构造，但**下发后会让编队面板崩在 nil 算术上**（证据见 coreAttrChannel 注释与
// docs/analysis/formation_freeze_195324_20261111/）。下方历史说明保留作对照，实施以 coreAttrChannel 为准。
//
// 历史说明（t27，已停用）：本通道只产出 ArmorgirlData 的固定核心值，逐战姬、与等级/星级/军衔无关。
// append/counter 虽然也在 ArmorgirlData，但已由 buildArmorGirlAttrs:322-323 计入
// basicAttrs（客户端 Utility.lua:8600+ 的基础列表同样包含 append），在此**不重复下发**，
// 否则面板会把同一数值加两次。
//
// skillsAttrs：客户端没有构造器，proto 也无注释，配表里没有「技能→属性」列
// （SkillsumData 12 列无属性、SkilloverviewData 无属性列、SkillintensifyreturnData 仅 3 列），
// 语义无据可依，按空列表下发并登记为「缺证消费者」，不编造公式。
// ============================================================================

import (
	"server/model"
	"server/pb"
)

// CoreAttrsPropVals 把核心属性通道转成下发列表（升序 propEnum，保证回包稳定）。
//
// t51 起通道恒空 ⇒ 这里恒返回空切片（非 nil）：客户端对 nil 无守卫，空列表安全跳过。
func CoreAttrsPropVals(ag *model.ArmorGirl) []*pb.PropVal {
	if ag == nil {
		return []*pb.PropVal{}
	}
	return CoreAttrsPropValsFor(ag.TableID)
}

// CoreAttrsPropValsFor 与 CoreAttrsPropVals 同源，按 ArmorgirlData tableID 取。
// 【t51 起停用 REMOULD 下发，勿改回】：UITeamInfoCtrl.RefreshRankBuff 只拷贝 1..28，
// 9999 会触发 Lua nil 算术崩溃。
func CoreAttrsPropValsFor(tableID int32) []*pb.PropVal {
	return []*pb.PropVal{}
}

// SkillAttrsPropVals 缺证：客户端无构造器、配表无「技能→属性」列，按空列表下发。
// 详见 docs/analysis/config_numeric_restoration_20261111/CORE_CHANNEL_IMPLEMENTATION.md。
func SkillAttrsPropVals(ag *model.ArmorGirl) []*pb.PropVal {
	return []*pb.PropVal{}
}

// SkillAttrsPropValsFor 与 SkillAttrsPropVals 同源（按 tableID 版本）。
func SkillAttrsPropValsFor(tableID int32) []*pb.PropVal {
	return []*pb.PropVal{}
}
