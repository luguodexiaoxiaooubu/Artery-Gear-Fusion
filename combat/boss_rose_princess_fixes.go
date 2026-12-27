package combat

import "server/config"

// 暗区 8「裙下笼舍」蔷薇姬（28860920）及伴生/常规小怪蔷薇姬（28860061 / 20100061）
// 技能原文缺口补齐：
//   1. 15902001 / 15902003「鞭挞」：将所有命中目标附带的 1 / 2 个增益状态转移给全体存活己方
//      （由 !e.damageOnlyCast 门控，确保二阶段被动 15902006 反击「鞭挞」时遵循「反击时不会偷取增益」）；
//   2. 15902002「嗜虐（一阶段）」：施放前清除自身 2 个减益（Slot 2 PreDispel），并由 active_buffs.go
//      将〈防护罩〉（50999701，3 回合）受众展开至全体存活己方；
//   3. 15106101 / 15106103「汲取」：命中非偏斜/非闪避敌方单体目标后吸收 10% 行动条
//      （目标真实扣减量回流至施法者行动后 postActionProceeding）；
//   4. 15106104「血胎（暗区 8 伴生小怪）」：目标收敛至傀儡师（BossMark==4 / IsBoss），
//      且在治疗前先清除傀儡师全部减益（Slot 2 PreDispel，解除禁疗后再恢复生命值）。
//   5. 15902004「嗜虐（二阶段）」重召部下抑制回合末对傀儡师授益（见 types.go / skillall_states.go /
//      special_skills.go / enemy_cage_puppeteer_t225.go），自净时机对齐为 before-hit。

const (
	rosePrincessS1P1        int32 = 15902001
	rosePrincessS2P1        int32 = 15902002
	rosePrincessS1P2        int32 = 15902003
	rosePrincessS2P2        int32 = 15902004
	roseMinionBasicStd      int32 = 15106101
	roseMinionBasicCage     int32 = 15106103
	roseMinionHealPuppeteer int32 = 15106104
)

// rosePrincessTransferBuffsLocked 实现 15902001（每目标 1 个）与 15902003（每目标 2 个）
// 「将所有目标附带的 1/2 个增益状态转移给全体己方目标」。
//
// 调用点位于 skillfw_live_effects.go 的 `if !e.damageOnlyCast && anyCleanHit` 块内，
// 紧随 heroB04StealLocked：
//   - postTargets 已剔除闪避/偏斜目标；
//   - 二阶段 15902006 反击走 part04RunExtraSkill(..., dmgOnly=true)，自动跳过本函数；
//   - 伤害段已先按目标增益数完成 +10%/个 增伤结算，再执行增益转移。
func (e *CombatEngine) rosePrincessTransferBuffsLocked(actor *CombatFighter, sk *CombatSkill, postTargets []*CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || len(postTargets) == 0 {
		return
	}
	var perTargetLimit int
	switch sk.OverviewID {
	case rosePrincessS1P1:
		perTargetLimit = 1
	case rosePrincessS1P2:
		perTargetLimit = 2
	default:
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	var stolen []*CombatBuff
	seen := make(map[*CombatFighter]bool, len(postTargets))
	for _, victim := range postTargets {
		if victim == nil || victim.IsDead || victim.Side == actor.Side || seen[victim] {
			continue
		}
		seen[victim] = true
		var got []*CombatBuff
		e.discardBuffsLocked(victim, func(b *CombatBuff) bool {
			if len(got) < perTargetLimit && heroB04StealEligible(mgr, b) {
				got = append(got, b)
				return true
			}
			return false
		})
		if len(got) == 0 {
			continue
		}
		for _, b := range got {
			if isShieldBuffState(b.StateID) {
				e.syncShieldAfterBuffLossLocked(victim)
				break
			}
		}
		stolen = append(stolen, got...)
	}
	if len(stolen) == 0 {
		return
	}
	label := "boss:" + itoa32(sk.OverviewID) + ":transfer"
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		al := team[pos]
		if al == nil || al.IsDead {
			continue
		}
		for _, b := range stolen {
			var spec *BuffSpec
			if isShieldBuffState(b.StateID) {
				spec = ShieldBuffSpec(b.StateID, b.Duration, b.TickValue, label)
			} else {
				spec = BuffSpecFromConfig(b.StateID, b.Duration)
				if spec == nil {
					continue
				}
				spec.Mods = append([]AttrModifier(nil), b.Mods...)
				spec.EffectID = b.EffectID
				spec.TickValue = b.TickValue
				spec.Param1 = float32(b.TickValue)
				spec.SourceAtkSnapshot = b.SourceAtkSnapshot
				spec.Label = label
			}
			spec.SourceSide, spec.SourcePos = actor.Side, actor.Position
			e.applyBuffLocked(al.Side, al.Position, spec)
		}
	}
}

// rosePrincessPreCleanseLocked 在 Slot 2 PreDispel（伤害/治疗结算前）执行前置净化：
//   - 15902004「清除自身全部减益状态，对全体敌方目标造成伤害…」：伤害前先自净全部减益
//     （保留 skillall_batch_a_wave2_p2_20261125 既有 after-hit 清全减益契约，表哈希零变更）；
//   - 15106104「为傀儡师清除全部减益状态，并为其恢复生命值」：治疗前先清空傀儡师减益（解除禁疗），
//     并登记于 activeDispelExclusiveOwned，避免 Slot 6 ApplyStep 二次重复净化。
//   - 注：15902002 自净 2 减益已由内嵌 part04Complex[34]（Phase="before-hit", Replaces="active-cleanse"）独占，
//     此处绝不重复执行。
func (e *CombatEngine) rosePrincessPreCleanseLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	switch sk.OverviewID {
	case rosePrincessS2P2:
		e.ExecuteDispelLocked(actor, 2, 0)
	case roseMinionHealPuppeteer:
		for _, t := range targets {
			if t != nil && !t.IsDead && t.Side == actor.Side {
				e.ExecuteDispelLocked(t, 2, 0)
			}
		}
	}
}

// rosePrincess15106104TargetsLocked 将 15106104「血胎」目标锁定为傀儡师：
// 优先采用经波次验证的 BossMark==4 目标，非真实波次单测回落至己方存活 IsBoss 单位。
func (e *CombatEngine) rosePrincess15106104TargetsLocked(actor *CombatFighter) []*CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	if target := e.enemyCagePuppeteerBossMarkFourTargetLocked(actor); target != nil {
		return []*CombatFighter{target}
	}
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		f := team[pos]
		if f != nil && !f.IsDead && f.IsBoss {
			return []*CombatFighter{f}
		}
	}
	return nil
}

// rosePrincessGaugeAbsorbLocked 实现 15106101 / 15106103「对单体敌方目标造成伤害，并吸收目标 10% 行动条」。
//
// 仅对实际命中（非偏斜、非闪避）的存活敌方生效；目标经 addProceedingLocked 走完推条免疫/抗性/
// 减幅与下界钳制后，实际扣除的行动条差值累加入 postAction（于常规行动归零后回流给施法者）。
func (e *CombatEngine) rosePrincessGaugeAbsorbLocked(
	actor *CombatFighter,
	sk *CombatSkill,
	targets []*CombatFighter,
	deflectedTargets, dodgedTargets map[*CombatFighter]bool,
	postAction *float32,
) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || postAction == nil || e.damageOnlyCast || t113Disabled() {
		return
	}
	if sk.OverviewID != roseMinionBasicStd && sk.OverviewID != roseMinionBasicCage {
		return
	}
	const absorbAmount float32 = 0.10
	seen := make(map[*CombatFighter]bool, len(targets))
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side || seen[t] {
			continue
		}
		seen[t] = true
		if deflectedTargets[t] || dodgedTargets[t] {
			continue
		}
		before := t.Proceeding
		e.addProceedingLocked(t, -absorbAmount)
		if drained := before - t.Proceeding; drained > 0 {
			*postAction += drained
		}
	}
}
