package game

import (
	"log"

	"server/config"
	"server/pb"
)

// EquipIntensifyCritRateFromRates 根据 SystemconfigData_Xls[99900080].data4 的合法档位
// 与是否触发 1013 声望大成功（+50% 额外经验），选择下发给 4006 回包的 rare 键值。
//
// 客户端 UIEquipIntensifyCtrl.lua:375-379 按 m_ExpCrit[tonumber(data4[i])] = i 建表，
// 并在 :938-940 读取 crit = m_ExpCrit[msg.rare]; upgradeData.crit = crit > 1。
// 下发值必须始终属于 data4 集合（否则 m_ExpCrit[rare]==nil 会触发 Lua 报错）：
//   - 未触发大成功：取基础档 rates[0]；
//   - 触发大成功：优先取首个严格高于基础档的暴击档，若无更高档（如现网配置 {"100","100","100"}）则取尾元素。
func EquipIntensifyCritRateFromRates(rates []int32, extraExpTriggered bool) int32 {
	if len(rates) == 0 {
		return 0
	}
	base := rates[0]
	if !extraExpTriggered {
		return base
	}
	for _, r := range rates[1:] {
		if r > base {
			return r
		}
	}
	return rates[len(rates)-1]
}

// EquipIntensifyCritRateFor 返回 4006 回包 rare 的配置取值（按是否触发 1013 额外经验选择档位）。
func EquipIntensifyCritRateFor(extraExpTriggered bool) int32 {
	rates := config.GetConfigManager().IntensifyCritRates()
	if len(rates) == 0 {
		log.Printf("[EQUIP] SystemconfigData_Xls[99900080].data4 missing: rare 无合法取值")
		return 0
	}
	return EquipIntensifyCritRateFromRates(rates, extraExpTriggered)
}

// EquipIntensifyCritRate 返回 4006 回包 rare 的基础档配置取值。
func EquipIntensifyCritRate() int32 {
	return EquipIntensifyCritRateFor(false)
}

// BuildEquipIntensifyRspWithCrit 构造 4006 回包，按 extraExpTriggered 填充合法 rare 档位。
func BuildEquipIntensifyRspWithCrit(errorCode int32, equip *pb.Equip, consumed []int32, extraExpTriggered bool) *pb.EquipIntensifyRsp {
	return &pb.EquipIntensifyRsp{
		ErrorCode: errorCode,
		Equip:     equip,
		Rare:      EquipIntensifyCritRateFor(extraExpTriggered),
		Equips:    consumed,
	}
}

// BuildEquipIntensifyRsp 构造 4006 回包，并统一填充配置中的基础档 rare。
func BuildEquipIntensifyRsp(errorCode int32, equip *pb.Equip, consumed []int32) *pb.EquipIntensifyRsp {
	return BuildEquipIntensifyRspWithCrit(errorCode, equip, consumed, false)
}
