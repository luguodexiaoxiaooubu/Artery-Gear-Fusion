package config

import "strings"

// EnemyResistMask 表示 EnemyData_Xls.resist（及 SystemconfigData_Xls[99900033].data3）
// 定义的 18 种敌方先天绝对对抗/免疫位掩码（a..p 共 16 种状态免疫 + '1'/'2' 两种机制免疫）。
//
// 依据（全表实证）：
//   - SystemconfigData_Xls[99900033].data3：a..p (Type=1) 与 1/2 (Type=2)
//   - I18nData_Xls_1.lua:14824-14857：buffresist_Word_* / buffresist_Desc_*
//   - BuffstateData_Xls.json（6537 行）& ItemshowData_Xls*.json：各状态 bsInfluence 与 buffItemShow
type EnemyResistMask uint32

const (
	// ResistDowntime ('a')：免疫宕机（debuff_downtime，bsInfluence=5101 / buffItemShow=50999601,50999651）
	ResistDowntime EnemyResistMask = 1 << iota
	// ResistStun ('b')：免疫眩晕（debuff_stun，bsInfluence=5102 / buffItemShow=50999602,50999652）
	ResistStun
	// ResistSkillLock ('c')：免疫技能干扰（debuff_skilllock，bsInfluence=5103 / buffItemShow=50999611,50999661）
	ResistSkillLock
	// ResistTaunt ('d')：免疫挑衅（debuff_taunt，bsInfluence=5107；含 0/5108 空间下 buffItemShow=50999607/50999657）
	ResistTaunt
	// ResistPoison ('e')：免疫腐蚀（debuff_poison，bsInfluence=10001；含怜悯 50999806/50999856，排除 10003 烧伤桶占位行）
	ResistPoison
	// ResistSpdDown ('f')：免疫速度下降（debuff_spddown，bsInfluence=109 / buffItemShow=50999209,50999259,50999309,50999359,50138230，排除 20001 混合大类）
	ResistSpdDown
	// ResistAtkDown ('g')：免疫攻击力下降（debuff_atkdown，bsInfluence=101 / buffItemShow=50999201,50999251,50999301,50999351）
	ResistAtkDown
	// ResistDefDown ('h')：免疫防御力下降（debuff_defdown，bsInfluence=102；含 1102 桶下 buffItemShow=50999202 等非 0 减益行）
	ResistDefDown
	// ResistCoreBreak ('i')：免疫核心破坏（debuff_break_unchanging，bsInfluence=5111 / buffItemShow=51999006）
	ResistCoreBreak
	// ResistHitDown ('j')：免疫命中率下降（debuff_hitdown，bsInfluence=114 / buffItemShow=50999214,50999264,50999314,50999364）
	ResistHitDown
	// ResistChain ('k')：免疫束缚（debuff_chain，bsInfluence=5109 / buffItemShow=50999609,50999659）
	ResistChain
	// ResistBanIncrease ('l')：免疫不可强化（debuff_banincrease，bsInfluence=5105；排除 5114 时序封锁桶的 50999605 占位）
	ResistBanIncrease
	// ResistBanHeal ('m')：免疫不可恢复（debuff_banheal，bsInfluence=5106 / buffItemShow=50999606,50999656）
	ResistBanHeal
	// ResistStagnate ('n')：免疫停滞（debuff_stagnate，bsInfluence=5112 / buffItemShow=50999608,50999658）
	ResistStagnate
	// ResistOverheat ('o')：免疫武装过热（debuff_uncold，buffItemShow=50999612,50999662；5113 桶内排除 50999606/50999656 禁疗行）
	ResistOverheat
	// ResistPassiveLock ('p')：免疫被动干扰 / 时序封锁（debuff_passivelock，bsInfluence=5114 / buffItemShow=50999610,50999660）
	ResistPassiveLock
	// ResistGaugeReduce ('1')：免疫行动条减少（buffresist_Desc_1）
	ResistGaugeReduce
	// ResistCooldownExtend ('2')：免疫冷却时间延长（buffresist_Desc_2）
	ResistCooldownExtend
)

type enemyResistEntry struct {
	Code rune
	Bit  EnemyResistMask
}

// enemyResistTable 按规范输出顺序排列：a..p 后接 1、2。
var enemyResistTable = []enemyResistEntry{
	{'a', ResistDowntime},
	{'b', ResistStun},
	{'c', ResistSkillLock},
	{'d', ResistTaunt},
	{'e', ResistPoison},
	{'f', ResistSpdDown},
	{'g', ResistAtkDown},
	{'h', ResistDefDown},
	{'i', ResistCoreBreak},
	{'j', ResistHitDown},
	{'k', ResistChain},
	{'l', ResistBanIncrease},
	{'m', ResistBanHeal},
	{'n', ResistStagnate},
	{'o', ResistOverheat},
	{'p', ResistPassiveLock},
	{'1', ResistGaugeReduce},
	{'2', ResistCooldownExtend},
}

var enemyResistCodeToBit = func() map[rune]EnemyResistMask {
	m := make(map[rune]EnemyResistMask, len(enemyResistTable))
	for _, entry := range enemyResistTable {
		m[entry.Code] = entry.Bit
	}
	return m
}()

// ParseEnemyResist 解析 EnemyData_Xls.resist 字符串为 EnemyResistMask。
// 仅识别 'a'..'p'、'1'、'2'（区分大小写，与原表一致），忽略空白与未知字符。
func ParseEnemyResist(resist string) EnemyResistMask {
	if resist == "" {
		return 0
	}
	var mask EnemyResistMask
	for _, ch := range resist {
		if bit, ok := enemyResistCodeToBit[ch]; ok {
			mask |= bit
		}
	}
	return mask
}

// Has 判断当前掩码是否包含指定免疫位（支持多 bit 组合全部命中）。
func (m EnemyResistMask) Has(flag EnemyResistMask) bool {
	return flag != 0 && (m&flag) == flag
}

// ImmuneGaugeReduce 判断是否免疫行动条减少（resist 含 '1'）。
func (m EnemyResistMask) ImmuneGaugeReduce() bool {
	return (m & ResistGaugeReduce) != 0
}

// ImmuneCooldownExtend 判断是否免疫冷却时间延长（resist 含 '2'）。
func (m EnemyResistMask) ImmuneCooldownExtend() bool {
	return (m & ResistCooldownExtend) != 0
}

// Canonical 返回规范排序后的 resist 字符串（a..p 接 1、2）。
func (m EnemyResistMask) Canonical() string {
	if m == 0 {
		return ""
	}
	var b strings.Builder
	for _, entry := range enemyResistTable {
		if (m & entry.Bit) != 0 {
			b.WriteRune(entry.Code)
		}
	}
	return b.String()
}

// BuffStateResistBit 根据 BuffstateData 的 (bsInfluence, buffItemShow) 返回其归属的
// 状态免疫位（ResistDowntime .. ResistPassiveLock）；无对应免疫类别返回 0。
//
// 消歧契约（经 BuffstateData_Xls 全 6537 行实测零重叠）：
//   - l (5105 不可强化) vs p (5114 时序封锁/被动干扰)：50222310..50222312 与 50999033 在配表中
//     借用了 buffItemShow=50999605，故 bsInfluence==5114 严格归 p，不触发 l。
//   - m (5106 不可恢复) vs o (5113 武装过热)：50999034 在配表中 bsInfluence==5113 但
//     buffItemShow=50999606（debuff_banheal），严格归 m；50166320..50166322（50999612）归 o。
//   - d (5107 挑衅)：0/5108 空间中 buffItemShow=50999607/50999657 同样是挑衅，而 5108+50999613 为共感领域。
//   - e (10001 腐蚀)：包含 50999806/50999856 怜悯；排除 10003 烧伤桶占位行 150980101。
//   - f (109 速度下降)：包含 50138230 缘专用速度下降；排除 20001 混合大类的被动占位行 50063804/50063805。
//   - h (102 防御力下降)：包含 1102 桶中 buffItemShow!=0 的减益行（150910402），排除 buffItemShow==0 的被动行。
func BuffStateResistBit(bsInfluence, buffItemShow int32) EnemyResistMask {
	// 1. 优先按唯一/消歧后的 bsInfluence 归类。
	switch bsInfluence {
	case 5101:
		return ResistDowntime
	case 5102:
		return ResistStun
	case 5103:
		return ResistSkillLock
	case 5107:
		return ResistTaunt
	case 10001:
		return ResistPoison
	case 109:
		return ResistSpdDown
	case 101:
		return ResistAtkDown
	case 102:
		return ResistDefDown
	case 5111:
		return ResistCoreBreak
	case 114:
		return ResistHitDown
	case 5109:
		return ResistChain
	case 5105:
		return ResistBanIncrease
	case 5106:
		return ResistBanHeal
	case 5112:
		return ResistStagnate
	case 5114:
		return ResistPassiveLock
	case 5113:
		if buffItemShow == 50999606 || buffItemShow == 50999656 {
			return ResistBanHeal
		}
		return ResistOverheat
	case 1102:
		if buffItemShow != 0 {
			return ResistDefDown
		}
		return 0
	case 0, 5108:
		if buffItemShow == 50999607 || buffItemShow == 50999657 {
			return ResistTaunt
		}
		if bsInfluence == 5108 {
			return 0
		}
	case 10003, 20001:
		return 0
	}

	// 2. 按 buffItemShow 补全无 bsInfluence 或新扩展行的映射。
	switch buffItemShow {
	case 50999601, 50999651:
		return ResistDowntime
	case 50999602, 50999652:
		return ResistStun
	case 50999611, 50999661:
		return ResistSkillLock
	case 50999607, 50999657:
		return ResistTaunt
	case 50999801, 50999851, 50999806, 50999856:
		return ResistPoison
	case 50999209, 50999259, 50999309, 50999359, 50138230:
		return ResistSpdDown
	case 50999201, 50999251, 50999301, 50999351:
		return ResistAtkDown
	case 50999202, 50999252, 50999302, 50999352:
		return ResistDefDown
	case 51999006:
		return ResistCoreBreak
	case 50999214, 50999264, 50999314, 50999364:
		return ResistHitDown
	case 50999609, 50999659:
		return ResistChain
	case 50999605, 50999655:
		return ResistBanIncrease
	case 50999606, 50999656:
		return ResistBanHeal
	case 50999608, 50999658:
		return ResistStagnate
	case 50999612, 50999662:
		return ResistOverheat
	case 50999610, 50999660:
		return ResistPassiveLock
	}
	return 0
}

// BlocksBuffState 判断当前免疫掩码是否拦截指定 (bsInfluence, buffItemShow) 的状态施加。
func (m EnemyResistMask) BlocksBuffState(bsInfluence, buffItemShow int32) bool {
	if m == 0 {
		return false
	}
	bit := BuffStateResistBit(bsInfluence, buffItemShow)
	return bit != 0 && (m&bit) != 0
}

// BlocksBuffStateConfig 判断当前免疫掩码是否拦截指定 BuffStateConfig 的状态施加。
func (m EnemyResistMask) BlocksBuffStateConfig(st *BuffStateConfig) bool {
	if m == 0 || st == nil {
		return false
	}
	return m.BlocksBuffState(st.Influence, st.ItemShow)
}
