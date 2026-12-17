package combat

import (
	"fmt"
	"sort"
	"strings"
)

// ============================================================================
// 装备机制型套装 (t43)
//
// 原始依据：
//   - EquipsuitData_Xls 配表中 prop="buff" 的 8 大机制套装：
//     - 1208 免疫套装 (2件套): propVal=[50501002], "开始战斗时，获得1回合免疫状态"
//     - 1212 掠能套装 (4件套): propVal=[50501001], "恢复伤害量20%的生命"
//     - 1213 剥蚀武装 (4件套): propVal=[50501004], "攻击时，若目标身上有弱化状态，伤害量增加30%"
//     - 1214 干扰套装 (4件套): propVal=[50501005], "攻击时，以15%概率造成1回合封锁状态"
//     - 1215 反应装甲 (4件套): propVal=[50501007], "受到攻击时，以20%概率对攻击者造成1回合眩晕状态"
//     - 1216 反应引擎 (2/4/6件套): propVal=[50501009, 50501010, 50501011], "受到攻击时，每损失最大生命值的10%，增加自身5%行动条"
//     - 1217 侵染武装 (2件套): propVal=[50501012], "无视固定抵抗"
//     - 1218 装甲穿透 (2件套): propVal=[50501013], "使用单体攻击时，获得18%的额外贯穿"
//     - 1219 武装 (4件套): propVal=[50501014], "受到攻击后，"
//   - BuffstateData_Xls 对应行：
//     - 50501002 (bsType=0, bsInfluence=20101) 免疫套装触发载体
//     - 50501003 (bsType=1, bsInfluence=5003, buffItemShow=50999503, bsIcon="buff_immunity") 免疫激活态
//     - 50501001 (bsType=0, bsInfluence=20001) 掠能/吸血
//     - 50501004 (bsType=0, bsInfluence=20001) 剥蚀/弱化增伤
//     - 50501005 (bsType=0, bsInfluence=20101) 干扰/封锁触发器
//     - 50501006 (bsType=2, bsInfluence=5103, bsIcon="debuff_skilllock") 封锁状态
//     - 50501007 (bsType=0, bsInfluence=20101) 反应装甲触发器
//     - 50501008 (bsType=2, bsInfluence=5102, bsIcon="debuff_stun") 眩晕状态
//   - 数值套装：1207 反击套装 (4件套, prop="counter", propVal=[200]) 通过 panel.SuitProps
//     与 agAttrCounter(+200) 直通 CombatFighter.Counter 属性。
//   - 护盾说明：EquipsuitData_Xls 全表 19 套中无护盾套装（evidence_missing，配表无护盾四件套）。
// ============================================================================

const (
	SuitBuffImmuneTrigger int32 = 50501002 // 1208 免疫套装配表载体
	SuitBuffImmuneState   int32 = 50501003 // 1208 免疫激活状态（bsInfluence=5003）
	SuitBuffLifesteal     int32 = 50501001 // 1212 掠能吸血套装
	SuitBuffVulnerable    int32 = 50501004 // 1213 剥蚀弱化增伤套装
	SuitBuffEmp           int32 = 50501005 // 1214 干扰封锁套装
	SuitBuffSkillLock     int32 = 50501006 // 1214 封锁状态（bsInfluence=5103）
	SuitBuffReactive      int32 = 50501007 // 1215 反应装甲眩晕套装
	SuitBuffStun          int32 = 50501008 // 1215 眩晕状态（bsInfluence=5102）
	SuitBuffBoost1        int32 = 50501009 // 1216 反应引擎 2件
	SuitBuffBoost2        int32 = 50501010 // 1216 反应引擎 4件
	SuitBuffBoost3        int32 = 50501011 // 1216 反应引擎 6件
	SuitBuffUnfix         int32 = 50501012 // 1217 侵染武装
	SuitBuffPenetrate     int32 = 50501013 // 1218 装甲穿透武装
	SuitBuffCooldown      int32 = 50501014 // 1219 武装（evidence_missing：原版配表截断，无触发/减CD规则）
	SuitBuffCoop1         int32 = 50501015 // t60 1206 协同作战 2 件（text-derived 载体）
	SuitBuffCoop2         int32 = 50501016 // t60 1206 协同作战 4 件（text-derived 载体）
	SuitBuffCoop3         int32 = 50501017 // t60 1206 协同作战 6 件（text-derived 载体）
)

// IsSuitBuffImmune 判断状态 ID 是否属于 1208 免疫套装的免疫范畴。
func IsSuitBuffImmune(stateID int32) bool {
	return stateID == SuitBuffImmuneTrigger || stateID == SuitBuffImmuneState
}

// CalcActiveSuitBuffs 根据战姬装备的套装 ID 列表（包含 6 个部位的 suitId，0 表示未激活/空槽）
// 计算激活的机制型套装 Buff ID 列表。
//
// 原始配表规则（EquipsuitData_Xls.json）：
//   - 只有 prop == "buff" 的套装才产生机制 Buff（数值型套装如 1201..1207 走面板与战斗属性通道）。
//   - 所需件数按 baseNum 判定：
//   - 2件套：件数 >= 2 触发（如 1208 免疫、1217 侵染、1218 贯穿）；
//   - 4件套：件数 >= 4 触发（如 1212 吸血、1213 剥蚀、1214 干扰、1215 反应装甲、1219 武装）；
//   - 梯级套（1216 反应引擎，num=[2, 4, 6]）：>=6 给 50501011，>=4 给 50501010，>=2 给 50501009。
func CalcActiveSuitBuffs(suitIDs []int32) []int32 {
	if len(suitIDs) == 0 {
		return nil
	}
	counts := make(map[int32]int)
	for _, id := range suitIDs {
		if id > 0 {
			counts[id]++
		}
	}
	if len(counts) == 0 {
		return nil
	}

	var buffs []int32
	// 1208 免疫套装 (2件套): propVal=[50501002]
	if counts[1208] >= 2 {
		buffs = append(buffs, SuitBuffImmuneTrigger)
	}
	// t60 1206 协同作战套装 (2/4/6件套)，避免与 1216 的阶梯 ID 混用。
	if counts[1206] >= 6 {
		buffs = append(buffs, SuitBuffCoop3)
	} else if counts[1206] >= 4 {
		buffs = append(buffs, SuitBuffCoop2)
	} else if counts[1206] >= 2 {
		buffs = append(buffs, SuitBuffCoop1)
	}
	// 1212 掠能吸血套装 (4件套): propVal=[50501001]
	if counts[1212] >= 4 {
		buffs = append(buffs, SuitBuffLifesteal)
	}
	// 1213 剥蚀弱化增伤 (4件套): propVal=[50501004]
	if counts[1213] >= 4 {
		buffs = append(buffs, SuitBuffVulnerable)
	}
	// 1214 干扰封锁 (4件套): propVal=[50501005]
	if counts[1214] >= 4 {
		buffs = append(buffs, SuitBuffEmp)
	}
	// 1215 反应装甲眩晕 (4件套): propVal=[50501007]
	if counts[1215] >= 4 {
		buffs = append(buffs, SuitBuffReactive)
	}
	// 1216 反应引擎 (2/4/6件套): propVal=[50501009, 50501010, 50501011]
	if counts[1216] >= 6 {
		buffs = append(buffs, SuitBuffBoost3)
	} else if counts[1216] >= 4 {
		buffs = append(buffs, SuitBuffBoost2)
	} else if counts[1216] >= 2 {
		buffs = append(buffs, SuitBuffBoost1)
	}
	// 1217 侵染武装 (2件套): propVal=[50501012]
	if counts[1217] >= 2 {
		buffs = append(buffs, SuitBuffUnfix)
	}
	// 1218 装甲穿透武装 (2件套): propVal=[50501013]
	if counts[1218] >= 2 {
		buffs = append(buffs, SuitBuffPenetrate)
	}
	// 1219 武装 (4件套): propVal=[50501014]
	if counts[1219] >= 4 {
		buffs = append(buffs, SuitBuffCooldown)
	}

	sort.Slice(buffs, func(i, j int) bool { return buffs[i] < buffs[j] })
	return buffs
}

// applyEquipmentSuitPassivesCore 无锁内核，调用方必须持有 e.mu。
//
// 幂等：先清理前缀为 equip_suit: 的已挂载套装 buff，再按当前场上存活战姬与敌方的 SuitBuffs 重新挂载。
func (e *CombatEngine) applyEquipmentSuitPassivesCore() {
	if e == nil {
		return
	}
	// 1. 幂等清理
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil {
				continue
			}
			e.removeFighterBuffsLocked(f, "equip_suit_reset", func(b *CombatBuff) bool {
				return strings.HasPrefix(b.Label, "equip_suit:")
			})
		}
	}

	// 2. 挂载机制型套装被动
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			if f := team[pos]; f != nil {
				e.applyEquipmentSuitPassivesForFighterLocked(f, true)
			}
		}
	}
}

// applyEquipmentSuitPassivesForFighterLocked 按单位自身 SuitBuffs 挂载机制型套装被动（调用方持 e.mu）。
// includeBattleStart=true 包含 1208 战斗开始 1 回合免疫；复活场景传 false，只重挂常驻套装载体。
func (e *CombatEngine) applyEquipmentSuitPassivesForFighterLocked(f *CombatFighter, includeBattleStart bool) {
	if e == nil || f == nil || f.IsDead || len(f.SuitBuffs) == 0 {
		return
	}
	for _, buffID := range f.SuitBuffs {
		switch buffID {
		case SuitBuffImmuneTrigger, SuitBuffImmuneState:
			if !includeBattleStart {
				continue
			}
			// 1208 免疫套装：开始战斗时，获得1回合免疫状态
			// 正确 StateID 真源依据：BuffstateData_Xls 50501003 (bsInfluence=5003, buffItemShow=50999503, bsIcon="buff_immunity")
			// 50501002 为 EquipsuitData 载体 ID (bsInfluence=20101)，其实际战斗生效状态为 50501003
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffImmuneState,
				Duration: 1,
				Label:    "equip_suit:1208:immune",
			})
		case SuitBuffLifesteal:
			// 1212 掠能吸血：被动常驻载体（Duration<=0），吸血具体触发依据配表缺失待定
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffLifesteal,
				Duration: 0,
				Label:    "equip_suit:1212:vampire",
			})
		case SuitBuffVulnerable:
			// 1213 剥蚀武装：被动常驻载体（Duration<=0）
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffVulnerable,
				Duration: 0,
				Label:    "equip_suit:1213:vulnerable",
			})
		case SuitBuffEmp:
			// 1214 干扰套装：被动常驻载体（Duration<=0）
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffEmp,
				Duration: 0,
				Label:    "equip_suit:1214:emp",
			})
		case SuitBuffReactive:
			// 1215 反应装甲：被动常驻载体（Duration<=0）
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffReactive,
				Duration: 0,
				Label:    "equip_suit:1215:reactive",
			})
		case SuitBuffBoost1, SuitBuffBoost2, SuitBuffBoost3:
			// 1216 反应引擎：被动常驻载体（Duration<=0）
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  buffID,
				Duration: 0,
				Label:    fmt.Sprintf("equip_suit:1216:%d", buffID),
			})
		case SuitBuffUnfix:
			// 1217 侵染武装：被动常驻载体（Duration<=0）
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffUnfix,
				Duration: 0,
				Label:    "equip_suit:1217:unfix",
			})
		case SuitBuffPenetrate:
			// 1218 装甲穿透：被动常驻载体（Duration<=0）
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffPenetrate,
				Duration: 0,
				Label:    "equip_suit:1218:penetrate",
			})
		case SuitBuffCooldown:
			// 1219 武装：被动常驻载体（Duration<=0）。
			// 核对结论（evidence_missing，不得臆造）：work/device_lua_all/EquipsuitData_Xls.lua:23 与
			// client_dump/configs_lua/EquipsuitData_Xls.lua:23 均仅写 name="武装"、desc="受到攻击后，"、
			// type=6、displayOrder=0；BuffstateData_Xls.lua:3500 50501014 为 bsType=0/bsInfluence=20001/
			// buffItemShow=0；全量 I18nData_Xls*.lua 无 Equipsuit_*_1219 与 Itemshow_description_50501014。
			// 仅保留载体挂载，维持 evidence_missing 边界（见 integration_t56_test.go:381）。
			e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
				StateID:  SuitBuffCooldown,
				Duration: 0,
				Label:    "equip_suit:1219:cooldown",
			})
		}
	}
}
