package game

// ============================================================================
// 装备随机主词条生成（t5）
//
// 背景：部位 4/5/6 的装备在配表（ItemshowData.description_ex1）里主属性是
// 空表，客户端 UIEquipTipCtrl.lua:367-390 对空表直接显示"随机获取主要属性"；
// EquipmakeData 对应行是 propType="ran" / propValue=0。也就是说原游戏里这三
// 个部位的主属性是【服务端铸造时随机生成后下发】的，配表本身不给值。
//
// 本文件只做纯随机：照抄 server/game/equip_roll.go 的 RNG 范式（可注入种子），
// 不碰任何配表解析、不碰存档。字段口径（枚举 / 量纲 / 星级基础值）见
// docs/agent_cache/module_notes/equip_mainattr_capture_evidence.md。
//
// 【口径】部位候选池由客户端运行时 I18nData_Xls_1.lua Help_content_100501、
// UIEquipAutoWearCtrl.lua:68-93,309-313 及 ItemshowData_Xls.lua 72 件固定主属性 5/6 号位装备证实（EQ-5）：
//   部位 4（推进系统）：通用 6 项 + 速度(4)
//   部位 5（瞄准元件）：通用 6 项 + 暴击率(5) / 暴击伤害(6)
//   部位 6（增幅元件）：通用 6 项 + 状态命中(7) / 状态抵抗(8)
// 通用属性（攻击/防御/生命 + 攻击%/防御%/生命%）无部位限制，三个部位都保留。
//
// 【假设声明】用户授权的补全设定：部位 4/5/6 在【本部位候选池内等权】随机。
// 帮助文本不涉及权重，配表也不给权重（EquipmakeData propType="ran"/propValue=0）；
// 实现后若拿到真实抓包权重，应替换 randomMainAttrCandidatesBySlot 的抽取方式，
// 而不是改基础值表。
// ============================================================================

import (
	"math/rand"
	"sync"
	"time"
)

// 属性枚举：与 server/config/equip.go PropStringEnum、客户端 mt.lua
// CONST.AG_ATTR 同一套口径（atk=1 def=2 hp=3 spd=4 crit=5 cMul=6 acc=7 res=8
// atkVary=14 defVary=15 hpVary=16）。
const (
	RandomMainAttrAtk     int32 = 1
	RandomMainAttrDef     int32 = 2
	RandomMainAttrHp      int32 = 3
	RandomMainAttrSpd     int32 = 4
	RandomMainAttrCrit    int32 = 5
	RandomMainAttrCMul    int32 = 6
	RandomMainAttrAcc     int32 = 7
	RandomMainAttrRes     int32 = 8
	RandomMainAttrAtkVary int32 = 14
	RandomMainAttrDefVary int32 = 15
	RandomMainAttrHpVary  int32 = 16
)

// randomMainAttrCandidates 随机主词条的 11 类候选全集（用户 m00275 表的全部列）。
// 顺序固定：它是各部位候选池的并集，也被 IsRandomMainAttrCandidate 用来判"是否属于
// 随机主词条体系"；具体某个部位能抽到哪几类见 randomMainAttrCandidatesBySlot。
var randomMainAttrCandidates = []int32{
	RandomMainAttrAtk, RandomMainAttrDef, RandomMainAttrHp, RandomMainAttrSpd,
	RandomMainAttrCrit, RandomMainAttrCMul, RandomMainAttrAcc, RandomMainAttrRes,
	RandomMainAttrAtkVary, RandomMainAttrDefVary, RandomMainAttrHpVary,
}

// randomMainAttrSlotCommon 通用属性：攻击/防御/生命 + 三个百分比变体。
// 帮助 100501 只对速度/命中/抵抗/暴击/暴伤做部位限制，通用属性三部位都保留。
var randomMainAttrSlotCommon = []int32{
	RandomMainAttrAtk, RandomMainAttrDef, RandomMainAttrHp,
	RandomMainAttrAtkVary, RandomMainAttrDefVary, RandomMainAttrHpVary,
}

// randomMainAttrCandidatesBySlot 部位 -> 候选池（EQ-5，依据运行时 Help_content_100501 与 UIEquipAutoWearCtrl.lua:68-87）。
// 顺序固定：抽取按下标取模，改顺序会改变固定种子下的序列。
//   - 部位 4 推进系统：通用 + 速度；不含 暴击/暴伤/命中/抵抗
//   - 部位 5 瞄准元件：通用 + 暴击/暴伤；不含 速度/命中/抵抗
//   - 部位 6 增幅元件：通用 + 状态命中/状态抗性；不含 速度/暴击/暴伤
var randomMainAttrCandidatesBySlot = map[int32][]int32{
	4: append(append([]int32{}, randomMainAttrSlotCommon...), RandomMainAttrSpd),
	5: append(append([]int32{}, randomMainAttrSlotCommon...), RandomMainAttrCrit, RandomMainAttrCMul),
	6: append(append([]int32{}, randomMainAttrSlotCommon...), RandomMainAttrAcc, RandomMainAttrRes),
}

// randomMainAttrBaseByStar 星级 -> 属性枚举 -> 基础值（用户 m00275 权威表，
// 原始展示值，未做量纲换算）。
//
// 列顺序即用户表：攻击 / 生命 / 防御 / 速度 / 生命% / 攻击% / 防御% /
// 暴击 / 暴击伤害 / 状态命中 / 状态抵抗。
// 状态抵抗取【状态抵抗列】而非复用命中列（队长裁决 m00203）。
var randomMainAttrBaseByStar = map[int32]map[int32]int32{
	1: {
		RandomMainAttrAtk: 20, RandomMainAttrHp: 99, RandomMainAttrDef: 10, RandomMainAttrSpd: 1,
		RandomMainAttrHpVary: 2, RandomMainAttrAtkVary: 2, RandomMainAttrDefVary: 2,
		RandomMainAttrCrit: 1, RandomMainAttrCMul: 3, RandomMainAttrAcc: 2, RandomMainAttrRes: 2,
	},
	2: {
		RandomMainAttrAtk: 50, RandomMainAttrHp: 247, RandomMainAttrDef: 26, RandomMainAttrSpd: 2,
		RandomMainAttrHpVary: 3, RandomMainAttrAtkVary: 3, RandomMainAttrDefVary: 3,
		RandomMainAttrCrit: 2, RandomMainAttrCMul: 4, RandomMainAttrAcc: 3, RandomMainAttrRes: 3,
	},
	3: {
		RandomMainAttrAtk: 73, RandomMainAttrHp: 361, RandomMainAttrDef: 41, RandomMainAttrSpd: 3,
		RandomMainAttrHpVary: 5, RandomMainAttrAtkVary: 5, RandomMainAttrDefVary: 5,
		RandomMainAttrCrit: 4, RandomMainAttrCMul: 5, RandomMainAttrAcc: 6, RandomMainAttrRes: 5,
	},
	4: {
		RandomMainAttrAtk: 92, RandomMainAttrHp: 454, RandomMainAttrDef: 50, RandomMainAttrSpd: 4,
		RandomMainAttrHpVary: 6, RandomMainAttrAtkVary: 6, RandomMainAttrDefVary: 6,
		RandomMainAttrCrit: 5, RandomMainAttrCMul: 6, RandomMainAttrAcc: 7, RandomMainAttrRes: 6,
	},
	5: {
		RandomMainAttrAtk: 109, RandomMainAttrHp: 537, RandomMainAttrDef: 61, RandomMainAttrSpd: 5,
		RandomMainAttrHpVary: 8, RandomMainAttrAtkVary: 8, RandomMainAttrDefVary: 8,
		RandomMainAttrCrit: 7, RandomMainAttrCMul: 9, RandomMainAttrAcc: 8, RandomMainAttrRes: 8,
	},
	6: {
		RandomMainAttrAtk: 125, RandomMainAttrHp: 611, RandomMainAttrDef: 70, RandomMainAttrSpd: 7,
		RandomMainAttrHpVary: 10, RandomMainAttrAtkVary: 10, RandomMainAttrDefVary: 10,
		RandomMainAttrCrit: 9, RandomMainAttrCMul: 11, RandomMainAttrAcc: 10, RandomMainAttrRes: 10,
	},
}

// maxRandomMainAttrStar 星级基础值表的最高星级（用户只给到 6 星）。
const maxRandomMainAttrStar int32 = 6

var (
	mainAttrRandMu sync.Mutex
	// 生产默认源：仅用于初始化，测试必须用 SeedMainAttrRand 显式固定种子（队长裁决 m00204）。
	mainAttrRand = rand.New(rand.NewSource(time.Now().UnixNano()))
)

// SeedMainAttrRand 重置随机主词条生成器的种子（测试注入固定 seed 用）。
func SeedMainAttrRand(seed int64) {
	mainAttrRandMu.Lock()
	defer mainAttrRandMu.Unlock()
	mainAttrRand = rand.New(rand.NewSource(seed))
}

// mainAttrIntn 返回 [0,n) 的伪随机数；n<=0 返回 0（永不 panic）。
func mainAttrIntn(n int) int {
	if n <= 0 {
		return 0
	}
	mainAttrRandMu.Lock()
	defer mainAttrRandMu.Unlock()
	return mainAttrRand.Intn(n)
}

// IsRandomMainAttrSlot 报告某个槽位（EquiplistData.type）的主词条是否为随机池。
// 部位 1/2/3 是配表固定的 atk/hp/def，绝不由本层产出。
func IsRandomMainAttrSlot(slot int32) bool {
	return slot >= 4 && slot <= 6
}

// IsRandomMainAttrCandidate 报告枚举是否属于 11 类随机主词条候选。
func IsRandomMainAttrCandidate(enum int32) bool {
	for _, c := range randomMainAttrCandidates {
		if c == enum {
			return true
		}
	}
	return false
}

// RandomMainAttrCandidateCount 返回候选类数（11 类全集）。
func RandomMainAttrCandidateCount() int {
	return len(randomMainAttrCandidates)
}

// RandomMainAttrCandidatesForSlot 返回部位 4/5/6 的主词条候选池（副本）。
// 非法部位返回 nil。副本是为了避免调用方改到内部表（改表会影响固定种子的序列）。
func RandomMainAttrCandidatesForSlot(slot int32) []int32 {
	pool, ok := randomMainAttrCandidatesBySlot[slot]
	if !ok {
		return nil
	}
	out := make([]int32, len(pool))
	copy(out, pool)
	return out
}

// RandomMainAttrCandidateCountForSlot 返回该部位候选类数（非法部位返回 0）。
// 部位 4 = 7 类、部位 5 = 8 类、部位 6 = 8 类（t45）。
func RandomMainAttrCandidateCountForSlot(slot int32) int {
	return len(randomMainAttrCandidatesBySlot[slot])
}

// IsRandomMainAttrSlotCandidate 报告某枚举能否在该部位作为主词条出现。
// 例：速度(4) 只在部位 4；暴击(5)/暴伤(6) 只在部位 5；命中(7)/抵抗(8) 只在部位 6。
func IsRandomMainAttrSlotCandidate(slot, enum int32) bool {
	for _, c := range randomMainAttrCandidatesBySlot[slot] {
		if c == enum {
			return true
		}
	}
	return false
}

// clampRandomMainAttrStar 把星级收敛到基础值表覆盖的 [1,6]。
//
// 【假设】配表 star 为 0 或超过 6 时按最近边界取值：用户只给出 1~6 星，
// 更高星级的基础值属于 t6（成长）范围，t5 不外推。
func clampRandomMainAttrStar(star int32) int32 {
	if star < 1 {
		return 1
	}
	if star > maxRandomMainAttrStar {
		return maxRandomMainAttrStar
	}
	return star
}

// scaleRandomMainAttrValue 把用户表的展示值换算成协议里的存储值。
//
// 量纲依据（已实证）：
//   - 速度：客户端 Utility.lua:1603-1625 按 value/1000 显示并保留 1 位 -> ×1000；
//   - 百分比词条（crit/cMul/acc/res/atkVary/defVary/hpVary）：
//     客户端 GetAttrValueString 走 value * AttrVary(0.001) * 100 -> 展示值 = value/10，
//     故 value = 展示值 ×10；
//   - atk/def/hp：平值，原样存储。
func scaleRandomMainAttrValue(enum, base int32) int32 {
	switch enum {
	case RandomMainAttrSpd:
		return base * 1000
	case RandomMainAttrCrit, RandomMainAttrCMul, RandomMainAttrAcc, RandomMainAttrRes,
		RandomMainAttrAtkVary, RandomMainAttrDefVary, RandomMainAttrHpVary:
		return base * 10
	default:
		return base
	}
}

// RandomMainAttrBaseValue 返回某星级某枚举的【已换算】主词条数值（测试/校验用）。
// ok=false 表示该枚举不在这 11 类里，或星级没有基础值。
func RandomMainAttrBaseValue(star, enum int32) (value int32, ok bool) {
	row, has := randomMainAttrBaseByStar[clampRandomMainAttrStar(star)]
	if !has {
		return 0, false
	}
	base, has := row[enum]
	if !has || base <= 0 {
		return 0, false
	}
	return scaleRandomMainAttrValue(enum, base), true
}

// RollRandomMainAttr 为部位 4/5/6 抽一条随机主词条。
//
// slot 必须是 4/5/6（否则 ok=false），star 决定基础值档位；
// 返回值已做量纲换算，可直接写进 model.EquipSubAttr.Value。
// mainAttrIntnWithRand 可注入随机源的骰子：r==nil 走锁定全局源，r!=nil 走显式源。
func mainAttrIntnWithRand(r *rand.Rand, n int) int {
	if n <= 0 {
		return 0
	}
	if r != nil {
		return r.Intn(n)
	}
	return mainAttrIntn(n)
}

// RollRandomMainAttrWithRand 可注入随机源的主词条抽取（口径与 RollRandomMainAttr 一致）。
//
// t45：抽取范围是【该部位的候选池】（randomMainAttrCandidatesBySlot），不是 11 类全集；
// 池内等权（帮助与配表都不给权重）。跨部位并集仍是 11 类，故
// IsRandomMainAttrCandidate 的语义不变。
func RollRandomMainAttrWithRand(slot, star int32, r *rand.Rand) (propEnum int32, value int32, ok bool) {
	if !IsRandomMainAttrSlot(slot) {
		return 0, 0, false
	}
	pool := randomMainAttrCandidatesBySlot[slot]
	if len(pool) == 0 {
		return 0, 0, false
	}
	idx := mainAttrIntnWithRand(r, len(pool))
	enum := pool[idx]
	v, has := RandomMainAttrBaseValue(star, enum)
	if !has {
		return 0, 0, false
	}
	return enum, v, true
}

// RollRandomMainAttr 为部位 4/5/6 抽一条随机主词条（全局源；显式源用 WithRand 版）。
func RollRandomMainAttr(slot, star int32) (propEnum int32, value int32, ok bool) {
	return RollRandomMainAttrWithRand(slot, star, nil)
}
