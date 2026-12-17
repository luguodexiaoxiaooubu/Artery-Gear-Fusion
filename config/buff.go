package config

import "sort"

// 战斗 BUFF 三张表（t20）：BuffstateData / BuffeffectData / BuffseverData。
//
// 【三张表的分工（铁律4 精读结论，不是猜的）】
//
//	BuffstateData_Xls  —— 「buff 状态」：一个 buff 挂在单位身上时，客户端要显示什么。
//	  bsIcon / bsFloatText / bsFloatType  战斗界面 buff 图标与浮字（combatUI_* 文案）
//	  bsAddEffect / bsSustainEffect       施加瞬间 / 持续期间的特效 id（CombateffectData）
//	  bsInfluence                         展示语义枚举（5101/5102 = 特殊待机动作，
//	                                      见 CombatActorBase.lua:1341-1345；5997 = 排异展示条目）
//	  buffItemShow                        图标条目（ItemshowData_Xls，排异是 50999999）
//	BuffeffectData_Xls —— 「buff 特效」：这一下具体发生了什么（掉血/回血/推进值/战力）。
//	  客户端 CombatActorBase:TriggerBuffEffect（CombatActorBase.lua:1362-1437）按
//	  beInfluence 分支消费 parameter1~3：
//	    1     -> RefreshPreceedCell(parameter1)        推进值变化
//	    2/4   -> BuffRefreshHpbar(true,  p1,p2,p3)     掉血（4 带受击动作）
//	    3/5   -> BuffRefreshHpbar(false, p1,p2,p3)     回血
//	    6/11023/11024 -> RefreshRoleCP(parameter2)     战力显示
//	    11013/11025/10001 -> 掉血（同 2）
//	  buffeffectid < 0 是协议约定的特殊值（-1 护盾值 / -2 抵抗 / -3 免疫 / -4 反伤），
//	  不走配表，直接看 CombatActorBase.lua:1363-1379。
//	BuffseverData_Xls  —— 「静态养成」属性修正：prop/propVal，prop 是 AG_ATTR 的
//	  名字形式（atk/def/hp/spd/crit/cMul/acc/res/append/atkVary/defVary/hpVary/
//	  spdVary/expGain），propVal 语义见 AGAttrEnumForBuffProp 的注释。
//	  bsTargetType 是作用对象枚举（0/1/2/21，实测只有这 4 种）。
//	  ⚠ 它**不是**战斗内 BUFF 的数值源：本表 id 与 BuffstateData.id 不是同一套 id
//	  空间（全表交集仅 14 行，且这 14 行都不被任何技能引用），187 行的受众是
//	  AgrankData/AwakeData/RecommendagData/WeeklybossrecommendData 等养成系统。
//	  战斗内 BUFF 的数值真源是 BuffstateData.buffItemShow → ItemshowData.description，
//	  由 buff_modifier.go 解析成属性修正（t7）。

// BuffStateConfig 对应 BuffstateData_Xls（6537 行）。
type BuffStateConfig struct {
	ID            int32  `json:"id"`
	Type          int32  `json:"bsType"`
	Influence     int32  `json:"bsInfluence"`
	ItemShow      int32  `json:"buffItemShow"`
	Icon          string `json:"bsIcon"`
	AddEffect     int32  `json:"bsAddEffect"`
	SustainEffect int32  `json:"bsSustainEffect"`
	FloatType     int32  `json:"bsFloatType"`
	FloatText     string `json:"bsFloatText"`
	SoundID       int32  `json:"soundID"`
}

// BuffEffectConfig 对应 BuffeffectData_Xls（5307 行）。
type BuffEffectConfig struct {
	ID        int32  `json:"id"`
	Influence int32  `json:"beInfluence"`
	AddEffect int32  `json:"beAddEffect"`
	FloatType int32  `json:"beFloatType"`
	FloatText string `json:"beFloatText"`
	SoundID   int32  `json:"soundID"`
}

// BuffSeverConfig 对应 BuffseverData_Xls（188 行）。
type BuffSeverConfig struct {
	ID         int32  `json:"id"`
	TargetType int32  `json:"bsTargetType"`
	Prop       string `json:"prop"`
	PropVal    int32  `json:"propVal"`
}

// AG_ATTR 枚举值（与 server/game/ag_attr.go:31-47、客户端 Common/CONST.lua 一致）。
//
// 【为什么在 config 包里再写一遍】config 不能 import game（game 已 import config，
// 会成环），而 BUFF 属性修正的换算必须在 config 层完成（中文属性词只有这里认识）。
// 这些常量是**协议/配表级**常量，不是业务实现，重复定义不构成双源——
// 真正的双源风险在换算公式：只存在于 buff_modifier.go 的 buffModifierValue 一处，
// 换算结果已是引擎刻度，combat 层直接用（见 combat.BuffSpecFromConfig）。
const (
	BuffAttrAtk     int32 = 1
	BuffAttrDef     int32 = 2
	BuffAttrHP      int32 = 3
	BuffAttrSpd     int32 = 4
	BuffAttrCrit    int32 = 5
	BuffAttrCritMul int32 = 6
	BuffAttrAcc     int32 = 7
	BuffAttrRes     int32 = 8
	BuffAttrAppend  int32 = 9
	BuffAttrCounter int32 = 10
	BuffAttrAtkVary int32 = 14
	BuffAttrDefVary int32 = 15
	BuffAttrHPVary  int32 = 16
	BuffAttrSpdVary int32 = 17
	BuffAttrExpGain int32 = 20
	// BuffAttrCritRes 暴击抗性（万分比）：抵扣攻击方的暴击率，不是状态抗性。
	// 与 BuffAttrRes（状态抗性）语义不同，两者在中文描述里都带「抗性」二字，
	// 词表必须靠「暴击抗性」这个长词优先命中（t252）。
	BuffAttrCritRes int32 = 21
)

// buffSeverPropEnums 把 BuffseverData.prop 的字符串形式映射到 AG_ATTR 枚举。
//
// 全表实测的 20 个 prop 值里，e1atk/e2atk/e3atk/e1def/e2def/e3def（各 2 行）
// 是「按属性克制的攻击/防御」，AG_ATTR 里没有对应枚举（客户端只在 UI 展示），
// 这里显式不映射：调用方拿到 false 必须跳过并记日志，绝不能猜成普通 atk。
var buffSeverPropEnums = map[string]int32{
	"atk":     BuffAttrAtk,
	"def":     BuffAttrDef,
	"hp":      BuffAttrHP,
	"spd":     BuffAttrSpd,
	"crit":    BuffAttrCrit,
	"cMul":    BuffAttrCritMul,
	"acc":     BuffAttrAcc,
	"res":     BuffAttrRes,
	"append":  BuffAttrAppend,
	"counter": BuffAttrCounter,
	"atkVary": BuffAttrAtkVary,
	"defVary": BuffAttrDefVary,
	"hpVary":  BuffAttrHPVary,
	"spdVary": BuffAttrSpdVary,
	"expGain": BuffAttrExpGain,
}

// AGAttrEnumForBuffProp 把 BuffseverData.prop 映射成 AG_ATTR 枚举。
//
// 返回值语义：
//   - 固定值枚举（1/2/3/4/5/6/7/8/9/10/20）：propVal 是**绝对数值**，直接相加；
//   - 百分比枚举（14/15/16/17）：propVal 是**千分比**（180 = +18%），
//     换算口径与 game.attrVary = 0.001、Utility.Const.AttrVary 完全一致；
//   - ok=false：该 prop 无 AG_ATTR 对应（e1atk 系列），调用方必须跳过。
func AGAttrEnumForBuffProp(prop string) (int32, bool) {
	enum, ok := buffSeverPropEnums[prop]
	return enum, ok
}

// BuffPropIsPerMille 判断某个 AG_ATTR 枚举是不是「千分比」形态。
func BuffPropIsPerMille(enum int32) bool {
	switch enum {
	case BuffAttrAtkVary, BuffAttrDefVary, BuffAttrHPVary, BuffAttrSpdVary:
		return true
	}
	return false
}

// GetBuffState 取一条 buff 状态定义（BuffstateData_Xls）。
func (m *ConfigManager) GetBuffState(id int32) (*BuffStateConfig, bool) {
	if m == nil || id == 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.buffStates[id]
	return cfg, ok
}

// GetBuffEffect 取一条 buff 特效定义（BuffeffectData_Xls）。
func (m *ConfigManager) GetBuffEffect(id int32) (*BuffEffectConfig, bool) {
	if m == nil || id == 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.buffEffects[id]
	return cfg, ok
}

// GetBuffSever 取一条 buff 属性修正定义（BuffseverData_Xls）。
func (m *ConfigManager) GetBuffSever(id int32) (*BuffSeverConfig, bool) {
	if m == nil || id == 0 {
		return nil, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	cfg, ok := m.buffSevers[id]
	return cfg, ok
}

// BuffStateIDsForItemShow 按 buffItemShow 反查全部 BuffstateData id（升序）。
//
// 主动技能 Desc2 只给 Itemshow id（如 50999002），战斗落子必须先反查到
// BuffstateData 行才能拿到 bsType（敌我）/bsIcon（下发门控）与 Mods（数值）。
// 同一 Itemshow 常对应多行（如 50999201→137 行）：调用方按「有数值 Mods 优先、
// id 最小」选代表行，本函数只做全量枚举不做取舍。
func (m *ConfigManager) BuffStateIDsForItemShow(itemShow int32) []int32 {
	if m == nil || itemShow == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.buffStateIDsByItemShow[itemShow])
	}
	out := make([]int32, 0, 4)
	for id, st := range m.buffStates {
		if st != nil && st.ItemShow == itemShow {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// BuffInfluenceCounts 返回 bsInfluence → 行数（全表统计，回归与遥测用）。
//
// t11：t8 账本把 6537 行按 111 个 bsInfluence 取值分类（36 个逐项登记 / 75 个余量），
// 但那些数字此前只能靠离线脚本算；本访问器让服务端测试**直接用加载后的表**复算
// 同一组数字，防止「账本是快照、代码与数据已漂移」。
//
// 只读、不缓存：对 6537 行做一次线性统计，仅供测试/诊断，不在战斗热路径调用。
func (m *ConfigManager) BuffInfluenceCounts() map[int32]int {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[int32]int, 128)
	for _, st := range m.buffStates {
		if st == nil {
			continue
		}
		out[st.Influence]++
	}
	return out
}

// BuffStateIDsForInfluence 返回某 bsInfluence 下的全部 BuffstateData id（升序）。
//
// 与 BuffStateIDsForItemShow 反向：那条是「Itemshow id → 落子行」，本条是
// 「行为族 → 族内全部行」，供按族回归使用（每族至少取一行真实数据）。
// 未知取值/空表返回 nil，不构造幻影行。
func (m *ConfigManager) BuffStateIDsForInfluence(inf int32) []int32 {
	if m == nil || inf == 0 {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.buffStateIDsByInfluence[inf])
	}
	out := make([]int32, 0, 8)
	for id, st := range m.buffStates {
		if st != nil && st.Influence == inf {
			out = append(out, id)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// AllBuffStateIDs 返回 BuffstateData 的全部 id（升序）。
//
// t317：原文只给状态名（「赋予自身〈防御力大幅上升〉状态」）而不给 Itemshow id 的子句，
// 需要按名字在整表里反查落子行；本访问器只做只读枚举，不做取舍。
func (m *ConfigManager) AllBuffStateIDs() []int32 {
	if m == nil {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.sortedStaticCachesReady {
		return cloneSlice(m.buffStateIDsSorted)
	}
	return sortedMapKeys(m.buffStates)
}

// BuffTableSizes 返回三张表的行数（守护测试断言「确实加载到了整表」）。
func (m *ConfigManager) BuffTableSizes() (states, effects, severs int) {
	if m == nil {
		return 0, 0, 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return len(m.buffStates), len(m.buffEffects), len(m.buffSevers)
}
