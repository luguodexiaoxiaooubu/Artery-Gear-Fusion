package combat

import (
	"log"

	"server/config"
)

// 军衔（RANK）光环在战斗内的落地（t99）。
//
// 链路：AgrankData（extra1="buff" + extraNum1[1]）→ BuffseverData（prop/propVal/
// bsTargetType）→ 本文件按作用对象结算成「目标单位的属性修正合并层」。
//
// 为什么修正不进 f.Buffs：BuffseverData 行不是 BuffstateData 状态（两套 id 空间，
// 全表交集仅 14 行且都不被技能引用）。若伪造一个 StateID 塞进 f.Buffs，会污染
// 下发给客户端的 buff 列表、并与同名 StateID 的真实 buff 走「同名刷新」分支被覆盖
// （buff_apply.go:130-171 只按 StateID 合并，StateID=0 还会与超级猫球等 0 号载体互撞）。
// 因此这里用一个独立的只读合并层 RankAuraMods，由 rankAuraMergedBuffs 在
// Effective* 取值处并入 —— 数值链路与真实 buff 完全相同（同一个 AttrModifier 刻度），
// 但不动 buff 生命周期、不下发图标。

// RankAuraSpec 一条军衔光环输入（由 game.RankAuraSpecs 按存档战姬军衔等级解析）。
type RankAuraSpec struct {
	// RowID 是 AgrankData 行 id（= 军衔节点序号来源），仅用于日志与测试定位。
	RowID int32
	// SevID 是 BuffseverData id（= 该行 extraNum1[1]），用于日志与测试定位。
	SevID int32
	// Target 是 bsTargetType：1=自己、2=其他队友、21=己方全体（config.BuffSeverTarget*）。
	Target int32
	// Mods 已是引擎刻度的属性修正（config.RankBuffModifierOf 换算）。
	Mods []AttrModifier
}

// ApplyRankAuraBuffs 重算全场的军衔光环修正（幂等）。
//
// 调用时机：战斗开始（OnBattleStartPassivesLocked 末尾）与任何需要重算的场次切换；
// 每次调用都先清零再按当前存活来源重挂，因此**死亡来源的加成本次即消失**，
// 换编队/换战局只要重新构造快照并重算，旧光环不会残留。
func (e *CombatEngine) ApplyRankAuraBuffs() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applyRankAuraBuffsCore()
}

// applyRankAuraBuffsCore 无锁内核，调用方必须持有 e.mu。
func (e *CombatEngine) applyRankAuraBuffsCore() {
	if e == nil {
		return
	}
	// 1. 幂等清零：光环是「按当前存活来源重算」的派生量，绝不跨场累积。
	for _, f := range e.Players {
		if f != nil {
			f.RankAuraMods = nil
		}
	}
	for _, f := range e.Enemies {
		if f != nil {
			f.RankAuraMods = nil
		}
	}

	// 2. 按来源结算。来源必须是存活单位（RTA/PvP 中 e.Enemies 也是带军衔的真实战姬编队，
	// PVE 怪物 src.RankAura 为空，天然不触发）；死亡/退场的来源不再提供光环。
	applied := 0
	sourceUnits := 0
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, src := range sortedFighters(team) {
			if src == nil || src.IsDead || len(src.RankAura) == 0 {
				continue
			}
			sourceUnits++
			for _, spec := range src.RankAura {
				if len(spec.Mods) == 0 {
					continue
				}
				for _, tgt := range e.rankAuraTargetsLocked(src, spec.Target) {
					tgt.RankAuraMods = append(tgt.RankAuraMods, spec.Mods...)
					applied++
				}
			}
		}
	}
	// 3. BUG-SP-02 / BUG-WIRE-07：当最大生命光环随来源阵亡而撤销时，将存活单位当前 HP 钳位至最新 EffectiveMaxHP()，
	// 防止出现 HP > EffectiveMaxHP() 越界（与 calibClampFighterHPToMax 同口径，不触碰死亡单位），
	// 并通过 51999004 (beInfluence=3, Param1=0) 静默同步客户端血条（无受击动作、无飘字）。
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range sortedFighters(team) {
			if f == nil || f.IsDead {
				continue
			}
			if maxHP := f.EffectiveMaxHP(); maxHP > 0 && f.HP > maxHP {
				f.HP = maxHP
				e.queueSilentHPSyncWireLocked(f)
			}
		}
	}
	if applied > 0 {
		log.Printf("[COMBAT] 军衔光环 battleId=%d 施加 %d 条（来源 %d 名存活战姬）",
			e.BattleID, applied, sourceUnits)
	}
}

// rankAuraTargetsLocked 按 bsTargetType 取作用对象（严格限定在 src 同阵营侧，防跨侧泄漏）。
//
// 目标必须是存活单位：死人不持有光环，复活后的下一轮重算会重新挂上。
func (e *CombatEngine) rankAuraTargetsLocked(src *CombatFighter, target int32) []*CombatFighter {
	if src == nil {
		return nil
	}
	switch target {
	case config.BuffSeverTargetSelf:
		if src.IsDead {
			return nil
		}
		return []*CombatFighter{src}
	case config.BuffSeverTargetAlly, config.BuffSeverTargetAllParty:
	default:
		return nil
	}
	var out []*CombatFighter
	for _, f := range sortedFighters(e.teamForSideLocked(src.Side)) {
		if f == nil || f.IsDead || f.Side != src.Side {
			continue
		}
		if target == config.BuffSeverTargetAlly && f == src {
			continue // 「小队中其他单位」不含自己
		}
		out = append(out, f)
	}
	return out
}
