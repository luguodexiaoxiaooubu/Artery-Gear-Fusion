package combat

import "server/config"

// t85：按文本资料反推的标记/冰凝/伤害分担规则。
// 标记 5104 的 15% 易伤已在主伤害链存在；本文件补齐必中、冰凝叠层转眩晕、5053 分担。
// 冰凝每层 -10% 速度、最多 5 层；满 5 层清 1109 并施加 1 回合 5102 眩晕。

const (
	T85MarkDamageMul       = 1.15
	T85FrozenMaxStacks     = 5
	T85FrozenSpeedPerStack = 0.10
	T85FrozenStunStateID   = int32(50000201) // 1 回合眩晕
	T85ProtectShareRate    = 0.20            // REPORT §2.4 的 20%~30% 取下界
)

func t85BuffInfluence(stateID int32) (int32, bool) {
	meta, ok := cachedBuffStateMeta(config.GetConfigManager(), stateID)
	if !ok {
		return 0, false
	}
	return meta.influence, true
}

func t85IsFrozenState(stateID int32) bool {
	inf, ok := t85BuffInfluence(stateID)
	return ok && inf == 1109
}

// t85HasFrozenBuff 判断角色身上当前是否挂有任一 1109 冰凝状态。
func t85HasFrozenBuff(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && t85IsFrozenState(b.StateID) {
			return true
		}
	}
	return false
}

// t85SyncFrozenStacks 在状态移除/到期/驱散/换场后同步冰凝层数：
// 若角色身上已无任何 1109 冰凝状态，归零 FrozenStacks，避免永久减速与跨次累加残留。
func t85SyncFrozenStacks(f *CombatFighter) {
	if f == nil || f.FrozenStacks <= 0 {
		return
	}
	if !t85HasFrozenBuff(f) {
		f.FrozenStacks = 0
	}
}

// t85EffectiveFrozenStacks 返回应由 t85 冰凝层数结算的有效层数（0..T85FrozenMaxStacks）。
// 读侧强制要求角色身上仍持有至少 1 条 1109 状态，防止任何直接改写 f.Buffs 的路径留下幽灵减速。
func t85EffectiveFrozenStacks(f *CombatFighter) int32 {
	if f == nil || f.FrozenStacks <= 0 || !t85HasFrozenBuff(f) {
		return 0
	}
	if f.FrozenStacks > T85FrozenMaxStacks {
		return T85FrozenMaxStacks
	}
	return f.FrozenStacks
}

// t85IsFrozenFiveActive 判定目标当前是否处于「满 5 层冰凝封禁触发的冰冻态」：
//   - 持有由满 5 层冰凝转化而来的眩晕实例（Label == "text:t85:frozen_to_stun" && Duration > 0），或
//   - 当前 1109 冰凝有效层数达到 T85FrozenMaxStacks(5)（如夹具直接挂载 5 层态 50168004 或手动设置 FrozenStacks>=5）。
func t85IsFrozenFiveActive(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	if t85EffectiveFrozenStacks(f) >= T85FrozenMaxStacks {
		return true
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if b.Label == "text:t85:frozen_to_stun" && b.StateID == T85FrozenStunStateID {
			return true
		}
	}
	return false
}

func t85IsProtectState(stateID int32) bool {
	inf, ok := t85BuffInfluence(stateID)
	return ok && inf == 5053
}

// t85AfterBuffAppliedLocked 在每次成功施加 1109 后累计层数；满 5 层清空
// 全部 1109 状态并转化为 1 回合眩晕。调用方持 e.mu。
func (e *CombatEngine) t85AfterBuffAppliedLocked(f *CombatFighter, spec *BuffSpec) {
	if e == nil || f == nil || spec == nil || f.IsDead || !t85IsFrozenState(spec.StateID) {
		return
	}
	f.FrozenStacks++
	if f.FrozenStacks < T85FrozenMaxStacks {
		return
	}
	e.removeFighterBuffsLocked(f, "t85_frozen_to_stun", func(b *CombatBuff) bool {
		return t85IsFrozenState(b.StateID)
	})
	f.FrozenStacks = 0
	e.applyBuffLocked(f.Side, f.Position, &BuffSpec{
		StateID: T85FrozenStunStateID, Duration: 1,
		Label: "text:t85:frozen_to_stun", SourceSide: spec.SourceSide, SourcePos: spec.SourcePos,
	})
}

// t85ShareDamageLocked 让 5053 的施加者为受击队友分担 20% 伤害。
// 分担者只走一次护盾→HP→resolveFatalOutcome，不递归触发 5053。
// t91/F-70-6：带 t84ProtectOnceLabel 的单次实例在分担后按标移除（「下 1 次」计数）；
// 无标实例行为不变。本循环不查 Duration（既有语义，15003282 的 Duration=0 实例亦在此消费）。
// #25（B6-T1 Option A）：单体主舞台的分担 echo 记录 OriginPos=原受击位
// （表现层字段，不改任何伤害数值；是否下发由 buildRoundSkillPushLocked 白名单裁决）。
func (e *CombatEngine) t85ShareDamageLocked(target *CombatFighter, dmg int32) int32 {
	if e == nil || target == nil || dmg <= 0 {
		return dmg
	}
	for i, b := range target.Buffs {
		if b == nil || !t85IsProtectState(b.StateID) {
			continue
		}
		protector := e.fighterLocked(b.SourceSide, b.SourcePos)
		if protector == nil || protector == target || protector.IsDead {
			continue
		}
		share := int32(float64(dmg) * T85ProtectShareRate)
		if share < 1 {
			share = 1
		}
		if share > dmg {
			share = dmg
		}
		e.t85ApplyProtectorDamageWithOriginLocked(protector, share, target.Position)
		if b.Label == t84ProtectOnceLabel {
			e.t84ConsumeProtectOnceLocked(target, i)
		}
		return dmg - share
	}
	return dmg
}

// t84ConsumeProtectOnceLocked 移除目标身上指定下标的单次援护实例（F-70-6「下 1 次」计数）。
// 调用方正在遍历该 slice 且移除后立即返回，不继续遍历；下标越界或实例无标时空操作。
// 移除的是文本明令的机制自身生命周期（t85 冰凝转眩晕前例），不受 isUnchangingBuffState 约束；
// guard 族非盾载体，移除后无需护盾重算（带盾载体才需 syncShieldAfterBuffLossLocked，见下式）。
func (e *CombatEngine) t84ConsumeProtectOnceLocked(target *CombatFighter, idx int) {
	if target == nil || idx < 0 || idx >= len(target.Buffs) {
		return
	}
	b := target.Buffs[idx]
	if b == nil || b.Label != t84ProtectOnceLabel {
		return
	}
	shielded := isShieldBuffState(b.StateID)
	e.forgetBuffLocked(target.detachBuffAt(idx))
	if shielded && e != nil {
		e.syncShieldAfterBuffLossLocked(target)
	}
}

func (e *CombatEngine) t85ApplyProtectorDamageLocked(protector *CombatFighter, dmg int32) {
	res := e.currentCastResultLocked()
	e.t85ApplyProtectorDamageWithEchoLocked(protector, dmg, res, DmgTypeOrdinary, 0)
}

// t85ApplyProtectorDamageWithOriginLocked 结算保护者分担伤害并记录「援护格挡」表现层
// 原受击位（#25 / B6-T1 Option A）。originPos>0 时本次 echo 的 OriginPos 指向原受击者，
// 6018 打包白名单通过后客户端播放挡刀冲位/让位/回位演出；伤害数值与既路径完全一致。
func (e *CombatEngine) t85ApplyProtectorDamageWithOriginLocked(protector *CombatFighter, dmg int32, originPos int32) {
	res := e.currentCastResultLocked()
	e.t85ApplyProtectorDamageWithEchoLocked(protector, dmg, res, DmgTypeOrdinary, originPos)
}

// t85ApplyProtectorDamageWithEchoLocked 结算保护者分担伤害并向 6018 同步 ShareEchoes 与 DeadUnits（Phase1C P1-9）。
// originPos 仅入 TargetHit.OriginPos 表现层字段（0 = 无援护转移），不参与任何数值结算。
func (e *CombatEngine) t85ApplyProtectorDamageWithEchoLocked(protector *CombatFighter, dmg int32, res *SkillExecutionResult, dmgType int32, originPos int32) {
	if protector == nil || protector.IsDead || dmg <= 0 {
		return
	}
	if e.supportDamageImmuneLocked(protector) {
		return
	}
	if e.damageNullifiedLocked(protector) {
		return
	}
	hpBefore, shieldBefore := protector.HP, protector.Shield
	shieldAbsorb, dmg := e.absorbShieldLocked(protector, dmg, "share")
	if dmg > 0 {
		protector.HP = settleDamage(protector.HP, dmg).After
		if protector.HP == 0 {
			wasAlive := !protector.IsDead
			protector.IsDead = true
			counted := e.registerKillLocked(protector, wasAlive)
			e.finishDeathLocked(protector, wasAlive, counted)
		}
	}
	if hpBefore != protector.HP || shieldAbsorb > 0 {
		dt := dmgType
		if dt <= 0 {
			dt = DmgTypeOrdinary
		}
		damageTrace{
			Engine: e, Source: "share", Target: protector, DmgType: dt,
			ShieldAbsorb: shieldAbsorb, HpBefore: hpBefore, HpAfter: protector.HP,
		}.emit()
	}
	if res != nil {
		actual := (hpBefore - protector.HP) + (shieldBefore - protector.Shield)
		if actual > 0 {
			if dmgType <= 0 {
				dmgType = DmgTypeOrdinary
			}
			res.ShareEchoes = append(res.ShareEchoes, TargetHit{
				PosIndex:    protector.Position,
				DmgType:     dmgType,
				DamageValue: actual,
				FinalHp:     protector.HP,
				FinalShield: protector.Shield,
				SegCount:    1,
				SegValues:   []int32{actual},
				MainTarget:  false,
				Side:        protector.Side,
				IsDead:      protector.IsDead,
				OriginPos:   originPos,
			})
		}
		if protector.IsDead {
			dup := false
			for _, d := range res.DeadUnits {
				if d.Side == protector.Side && d.Pos == protector.Position {
					dup = true
					break
				}
			}
			if !dup {
				res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: protector.Side, Pos: protector.Position})
			}
		}
	}
}
