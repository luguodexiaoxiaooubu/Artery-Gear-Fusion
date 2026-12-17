package config

import "math"

// ============================================================================
// 战姬面板属性统一计算内核（CG-08）
//
// 统一 game/ag_attr.go 与 combat/squad_engine.go 的面板计算公式，消除两处漂移：
//   1. Basic[1..4] = floor(base + techFlat)（不含 techVary），Basic[5..10] = meta.Base*；
//   2. Last[1..4] 保持未取整 float64 乘区 (base+techFlat)*(1+techVary*0.001)*(1+bonusVary*0.001)+bonusFlat，
//      末位单次 floor；
//   3. Last[5..10] = Basic[k] + Tech[k] + Bonus[k]（无 vary 乘区）；
//   4. 面板层统一按 SystemconfigData_Xls(99900103/99900104/99900107) 截断暴击/爆伤/援护上限。
//
// 下沉至 config 包的原因：server/game 已在 6 个文件 import server/combat，
// 两者共同依赖 server/config，下沉到 config 保持无环单向依赖。
// ============================================================================

const (
	// AGAttrMaxSlot 覆盖 AG_ATTR 1..28（全部战斗/面板属性枚举）。
	AGAttrMaxSlot = 29

	// AGAttrVaryScale 对应客户端 Utility.Const.AttrVary（Common/Utility.lua:323）。
	AGAttrVaryScale = 0.001

	// EQ-2：面板属性上限 SystemconfigData_Xls 主键与千分比默认值（Utility.lua:1555-1577）。
	SysCfgPanelCritCap     int32 = 99900103 // 暴击属性上限（data1=1000 -> 100.0%）
	SysCfgPanelCritMulCap  int32 = 99900104 // 爆伤属性上限（data1=3500 -> 350.0%）
	SysCfgPanelAppendCap   int32 = 99900107 // 助攻/援护属性上限（data1=200 -> 20.0%）
	DefaultPanelCritCap    int32 = 1000
	DefaultPanelCritMulCap int32 = 3500
	DefaultPanelAppendCap  int32 = 200
)

// AGPanelInputs 承载单名战姬面板计算的纯数值输入。
type AGPanelInputs struct {
	BaseAtk     float64
	BaseDef     float64
	BaseHP      float64
	BaseSpd     float64
	BaseCrit    int32
	BaseCritMul int32
	BaseAcc     int32
	BaseRes     int32
	BaseAppend  int32
	BaseCounter int32
	Tech        [AGAttrMaxSlot]int32 // 科技/觉醒固定值（1..10）与千分比乘区（14..17）
	Bonus       [AGAttrMaxSlot]int32 // 军衔/装备/套装/誓约/专武等固定值（1..10）与千分比乘区（14..17）
	CfgMgr      *ConfigManager       // 可选；nil 时回退 GetConfigManager() 读取上限配置
}

// AGPanelResult 是统一战姬面板计算的输出（Basic[1..10] 与 Last[1..10]）。
type AGPanelResult struct {
	Basic [11]int32
	Last  [AGAttrMaxSlot]int32
}

// ComputeArmorGirlPanelFromInputs 按权威公式（game/ag_attr.go 口径）计算战姬 Basic/Last 面板。
func ComputeArmorGirlPanelFromInputs(in AGPanelInputs) AGPanelResult {
	var res AGPanelResult

	// Basic[1..4] = 含成长与科技固定值但未乘百分比的基座值（CountLastAttr 的入参语义）。
	res.Basic[1] = int32(math.Floor(in.BaseAtk + float64(in.Tech[1])))
	res.Basic[2] = int32(math.Floor(in.BaseDef + float64(in.Tech[2])))
	res.Basic[3] = int32(math.Floor(in.BaseHP + float64(in.Tech[3])))
	res.Basic[4] = int32(math.Floor(in.BaseSpd + float64(in.Tech[4])))
	res.Basic[5] = in.BaseCrit
	res.Basic[6] = in.BaseCritMul
	res.Basic[7] = in.BaseAcc
	res.Basic[8] = in.BaseRes
	res.Basic[9] = in.BaseAppend
	res.Basic[10] = in.BaseCounter

	// Last[1..4]：保留未取整 float64 乘区 + 末位单次 floor。
	res.Last[1] = int32(math.Floor((in.BaseAtk+float64(in.Tech[1]))*
		(1+float64(in.Tech[14])*AGAttrVaryScale)*
		(1+float64(in.Bonus[14])*AGAttrVaryScale) +
		float64(in.Bonus[1])))
	res.Last[2] = int32(math.Floor((in.BaseDef+float64(in.Tech[2]))*
		(1+float64(in.Tech[15])*AGAttrVaryScale)*
		(1+float64(in.Bonus[15])*AGAttrVaryScale) +
		float64(in.Bonus[2])))
	res.Last[3] = int32(math.Floor((in.BaseHP+float64(in.Tech[3]))*
		(1+float64(in.Tech[16])*AGAttrVaryScale)*
		(1+float64(in.Bonus[16])*AGAttrVaryScale) +
		float64(in.Bonus[3])))
	res.Last[4] = int32(math.Floor((in.BaseSpd+float64(in.Tech[4]))*
		(1+float64(in.Tech[17])*AGAttrVaryScale)*
		(1+float64(in.Bonus[17])*AGAttrVaryScale) +
		float64(in.Bonus[4])))

	// Last[5..10]：crit/cMul/acc/res/append/counter 的科技与外围加成均为固定值直加（无 vary 乘区）。
	for k := int32(5); k <= 10; k++ {
		res.Last[k] = res.Basic[k] + in.Tech[k] + in.Bonus[k]
	}

	// EQ-2：面板层截断暴击/爆伤/援护上限。
	ClampPanelStatCaps(&res.Last, in.CfgMgr)
	return res
}

func panelStatCapFromConfig(cfg *ConfigManager, sysCfgID, fallback int32) int32 {
	if cfg == nil {
		cfg = GetConfigManager()
	}
	if cfg != nil {
		if sc, ok := cfg.GetSystemConfig(sysCfgID); ok && sc != nil {
			if v := sc.Data1Int(); v > 0 {
				return v
			}
		}
	}
	return fallback
}

// ClampPanelStatCaps 按 SystemconfigData_Xls(99900103/99900104/99900107)
// 截断暴击/爆伤/援护面板上限，与客户端 Utility.lua:1555-1577 展示口径一致。
func ClampPanelStatCaps(lastVals *[AGAttrMaxSlot]int32, cfgMgr *ConfigManager) {
	if lastVals == nil {
		return
	}
	if capV := panelStatCapFromConfig(cfgMgr, SysCfgPanelCritCap, DefaultPanelCritCap); lastVals[5] > capV {
		lastVals[5] = capV
	}
	if capV := panelStatCapFromConfig(cfgMgr, SysCfgPanelCritMulCap, DefaultPanelCritMulCap); lastVals[6] > capV {
		lastVals[6] = capV
	}
	if capV := panelStatCapFromConfig(cfgMgr, SysCfgPanelAppendCap, DefaultPanelAppendCap); lastVals[9] > capV {
		lastVals[9] = capV
	}
}
