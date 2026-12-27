package combat

// damage-ignore-defense：直伤条件忽防（SP克拉丽丝 15019303 / 15019304）。
//
// 原文（已证实）：
//   client_dump/configs_lua/I18nData_Xls_1.lua:1518（15019303 L1）
//   client_dump/configs_lua/I18nData_Xls_1.lua:1531（15019304 L1）
//   L1-L6（303:1518-1523，304:1531-1536）两句逐级同文：
//   「攻击前若目标处于宕机状态，则使本次攻击忽视目标50%防御力，"
//   「攻击前若目标处于眩晕状态，则使本次攻击忽视目标50%防御力。」
//   另两句：「对目标造成<宕机>状态，持续1回合」「不会使攻击目标解除宕机状态」。
// 配表：SkilloverviewData 15019303/15019304 均为 skillPos=3/maxLevel=6/targetNum=1。
//   BuffstateData 50000221 bsInfluence=5101（宕机）；50000201 bsInfluence=5102（眩晕）。
// 口径：
//   FACT：两条件各触发同一 50%（两句数值相同、无叠加句）。
//   FACT：5101/5102 为不同 influence，Buffs 切片异名并存（buff_apply.go 仅同名刷新），
//     共存技术上可达（如先挂眩晕再吃本技能自带宕机前的快照窗口，或外部双挂）。
//   OPEN（未知）：两条件同满足时是 50% 还是叠加，原文与配表均未写。
//     本文件按同一技能内同值单次生效实现一次 50%（CONVENTION，非 FACT）：
//     两句指向同一次攻击的同一防御项，任一成立即 50%；连乘 75%/相加 100% 均属发明。
//     若后取证到客户端公式，按证据改 Apply。
// 区分：t115/t126 是「贯穿」族，不得复用为忽视消费者。
// 消费位置（主控串行接 engine_skill.go，本文件不碰）：段初 eDef 快照处（现:595-596），
//   贯穿链之前、mitigation=1-eDef/(eDef+500)（现:619）之前；快照须在本技能宕机施加之前。

// DamageIgnoreDefenseKeepPermille 忽视 50% 后保留的防御千分比（500/1000）。
const DamageIgnoreDefenseKeepPermille int32 = 500

// 条件忽防技能（具名 ID 派发，业务条件非开关）。
const (
	DamageIgnoreDefenseSkillA int32 = 15019303
	DamageIgnoreDefenseSkillB int32 = 15019304
)

// IsDamageIgnoreDefenseSkill 命中任一条件忽防技能即 true（只认 OverviewID）。
func IsDamageIgnoreDefenseSkill(overviewID int32) bool {
	return overviewID == DamageIgnoreDefenseSkillA || overviewID == DamageIgnoreDefenseSkillB
}

// DamageIgnoreDefenseSnapshot 发动前快照：攻击前目标状态判定。
// Active 任一条件成立即 true；HasDowntime/HasStun 记录各条件，供共存用例判别。
type DamageIgnoreDefenseSnapshot struct {
	Active      bool
	HasDowntime bool
	HasStun     bool
}

// SnapshotDamageIgnoreDefense 在发动前/段初对单目标快照。
// 契约：调用方传引擎内非空 sk/target（engine_skill.go damageTargets 循环内），
//
//	sk.OverviewID 为配表正典；状态判定复用 isDowntimeBuffState/isControlBuffState。
func SnapshotDamageIgnoreDefense(sk *CombatSkill, target *CombatFighter) DamageIgnoreDefenseSnapshot {
	var snap DamageIgnoreDefenseSnapshot
	if !IsDamageIgnoreDefenseSkill(sk.OverviewID) {
		return snap
	}
	for _, b := range target.Buffs {
		if isDowntimeBuffState(b.StateID) {
			snap.HasDowntime = true
			continue
		}
		if isControlBuffState(b.StateID) {
			snap.HasStun = true
		}
	}
	snap.Active = snap.HasDowntime || snap.HasStun
	return snap
}

// Apply 将快照作用于段初实际防御：激活时 eDef*500/1000（单次 50%；
// 共存单次为当前 CONVENTION，未证实，见文件头 OPEN）。
func (s DamageIgnoreDefenseSnapshot) Apply(eDef int32) int32 {
	if !s.Active {
		return eDef
	}
	return int32(int64(eDef) * int64(DamageIgnoreDefenseKeepPermille) / 1000)
}

// ApplyDamageIgnoreDefense 单调用段初消费：快照+作用一次完成。
// 主控接线（共享入口由主控改 engine_skill.go，本文件不碰）：
//
//	eDef := target.EffectiveDef()
//	eDef = ApplyDamageIgnoreDefense(sk, target, eDef)
//
// 位置：damageTargets 循环段初 eDef 快照处（现:595-596），贯穿链之前、
// mitigation（现:619）之前；快照必须在本技能宕机施加之前（攻击前口径）。
func ApplyDamageIgnoreDefense(sk *CombatSkill, target *CombatFighter, eDef int32) int32 {
	return SnapshotDamageIgnoreDefense(sk, target).Apply(eDef)
}
