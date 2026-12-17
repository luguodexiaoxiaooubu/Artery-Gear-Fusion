package combat

import "server/config"

// sp_group_b_fix.go：SP 角色后 3 人（10000193 克拉丽丝 / 10000197 米尔维斯 / 10000215 蕾拉）
// 战斗核心修复辅助逻辑（不修改跨组共享文件）。

// spIsMilvusS2 匹配 SP 米尔维斯（10000197）二技能「酥香四溢」全部运行期变体（基础/Rank1/Rank4/Rank6）。
// 原文（I18nData_Xls_4.lua:2691-2800）：「为全体己方目标赋予 40%/40%/44%/44%/50%/50% 自身攻击力的〈防护罩〉状态，持续 2 回合」。
func spIsMilvusS2(ovID int32) bool {
	return ovID == 15019702 || ovID == 15019705 || ovID == 15019708 || ovID == 15019710
}

// spIsMilvusS3 匹配 SP 米尔维斯（10000197）三技能「赏味期限」全部运行期变体（基础/Rank2/Rank3/Rank5）。
// 原文（I18nData_Xls_4.lua）：「赋予自身〈美味速享〉状态，持续 2 回合；为除自身外的全体己方目标赋予〈攻击力上升〉状态，持续 2 回合」。
func spIsMilvusS3(ovID int32) bool {
	return ovID == 15019703 || ovID == 15019706 || ovID == 15019707 || ovID == 15019709
}

const (
	// 蕾拉 S2 全局拉/退条减半被动载体（BuffstateData: 50215242 bsInfluence=1024, 50215243 bsInfluence=1025）。
	spLailaGaugeUpBuffID   int32 = 50215242
	spLailaGaugeDownBuffID int32 = 50215243
)

func init() {
	RegisterSkillFullModifierPartition("PART03", map[int32]SkillFullModifierRule{
		t351BurstCoreRank: {
			PostCastPreSnapshot: func(e *CombatEngine, _ *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
				if e == nil || res == nil {
					return
				}
				for _, t := range targets {
					if t != nil && t.IsDead && spClariceHasDominionState(t) {
						skillFullAppendDeadUnitLocked(res, t)
					}
				}
			},
		},
		t351SkillRank1: spClariceHitRateRule(),
		t351SkillRank2: spClariceHitRateRule(),
		t351SkillRank3: spClariceHitRateRule(),
		t351SkillRank4: spClariceHitRateRule(),
		t351SkillRank5: spClariceHitRateRule(),
		t351SkillRank6: spClariceHitRateRule(),
	})
}

// spClariceHitRateRule 为 15019305..15019310 接入「提升自身命中率及状态命中 25%」中的物理命中率 +25%
// （250‰，对应 skillfw_live_effects.go:392 的 skillFullHitRateDeltaLocked）。
// 状态命中 +25% 已由 skill_fire_extension_t351.go:T351IntrinsicAccBonus 进入 EffectiveAcc。
func spClariceHitRateRule() SkillFullModifierRule {
	return SkillFullModifierRule{
		HitRateDelta: func(e *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
			if e != nil && e.passivesDisabled {
				return 0
			}
			if ownerSk == nil || ownerSk.SkillLevel < 1 || ownerSk.SkillLevel > 6 {
				return 0
			}
			// 追击 T351ExtensionProfile 会构造同 OverviewID 的临时 Skill；避免 castSk 与槽位 ownerSk 重复计入。
			if castSk != nil && castSk != ownerSk && castSk.OverviewID == ownerSk.OverviewID {
				return 0
			}
			return 250
		},
	}
}

func spClariceHasDominionState(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if b.StateID == h05SPClariceDominionState {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.ItemShow == h05SPClariceDominionState {
				return true
			}
		}
	}
	return false
}

// spClariceForceExitLocked 消费 50193320〈塞壬支配〉（bsInfluence=5110，I18n Itemshow_description_50193320:
// 「强制目标立即退场」）。
// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-02（HERO-P2-03）：
//   - Boss 单位（target.IsBoss）免疫强制立即退场（禁止秒杀讨伐/总力/爬塔首领）；
//   - 非 Boss 单位携带〈不屈〉(5004) 或〈急救〉(5002) 时先经规范入口剥离保命/复活状态，再经 finishDeathLocked 干净退场。
func (e *CombatEngine) spClariceForceExitLocked(target *CombatFighter) {
	if e == nil || target == nil || target.IsDead {
		return
	}
	if target.IsBoss {
		e.queueImmunityFloatLocked(target)
		return
	}
	mgr := config.GetConfigManager()
	e.removeFighterBuffsLocked(target, "sp_clarice_force_exit", func(b *CombatBuff) bool {
		if b == nil {
			return false
		}
		if b.StateID == BuffInfluenceImmortal || b.StateID == BuffInfluenceFirstAid {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil &&
				(IsImmortalInfluence(st.Influence) || IsFirstAidInfluence(st.Influence)) {
				return true
			}
		}
		return false
	})
	wasAlive := !target.IsDead
	target.HP = 0
	target.IsDead = true
	counted := e.registerKillLocked(target, wasAlive)
	e.finishDeathLocked(target, wasAlive, counted)
}

func spLailaHoldsAuraSkill(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.SkillLevel > 0 && t35LifestealProfiles[sk.OverviewID] {
			return true
		}
	}
	return false
}

// spLailaHasGaugeAuraLocked 判断场上是否存在存活的蕾拉 S2 全局拉/退条减半光环持有者。
// 原文（I18nData_Xls_1.lua:1809/1848/1887/1913）：「自身在场时，在场全体目标行动条增加量下降50%，行动条减少量下降50%」。
// 载体：BuffstateData 50215242(bsInfluence=1024) / 50215243(bsInfluence=1025) 或持有 15021502/05/08/10。
func (e *CombatEngine) spLailaHasGaugeAuraLocked(forGain bool) bool {
	if e == nil || e.passivesDisabled {
		return false
	}
	buffID := spLailaGaugeDownBuffID
	if forGain {
		buffID = spLailaGaugeUpBuffID
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead {
				continue
			}
			if f.HasBuff(buffID) || spLailaHoldsAuraSkill(f) {
				return true
			}
		}
	}
	return false
}

func (e *CombatEngine) spLailaAdjustActionBarLocked(amount float32) float32 {
	if e == nil || amount == 0 {
		return amount
	}
	if amount > 0 && e.spLailaHasGaugeAuraLocked(true) {
		return amount * 0.5
	}
	if amount < 0 && e.spLailaHasGaugeAuraLocked(false) {
		return amount * 0.5
	}
	return amount
}

func (e *CombatEngine) spLailaAdjustGaugePermilleLocked(permille int64) int64 {
	if e == nil || permille == 0 {
		return permille
	}
	if permille > 0 && e.spLailaHasGaugeAuraLocked(true) {
		return permille / 2
	}
	if permille < 0 && e.spLailaHasGaugeAuraLocked(false) {
		return permille / 2
	}
	return permille
}

// spLailaRefreshCounterBonusEffectiveMaxHPLocked 使用 EffectiveMaxHP（含装备/被动加成后上限）
// 重算 15021502/05/08/10 受击损失百分比对应的反击率加成，覆盖 attacked_events_t296.go
// 使用裸 MaxHP 的偏差。
func spLailaRefreshCounterBonusEffectiveMaxHPLocked(victim *CombatFighter, sk *CombatSkill) {
	if victim == nil || victim.IsDead || sk == nil {
		return
	}
	ov, lv := sk.OverviewID, sk.SkillLevel
	m, ok := t12Match(ov, lv, reT296CounterRateBase)
	if !ok {
		return
	}
	ms, ok2 := t12Match(ov, lv, reT296CounterRateStep)
	if !ok2 {
		return
	}
	base := parseT12Int(m[1], 0)
	if base <= 0 {
		return
	}
	per := parseT12Int(ms[1], 0)
	step := parseT12Int(ms[2], 0)
	capV := parseT12Int(ms[3], 0)
	effMaxHP := victim.EffectiveMaxHP()
	if per > 0 && step > 0 && effMaxHP > 0 {
		lostPct := int32(0)
		if victim.HP < effMaxHP {
			lostPct = int32(int64(effMaxHP-victim.HP) * 100 / int64(effMaxHP))
		}
		add := (lostPct / per) * step
		if add > capV {
			add = capV
		}
		victim.T114CounterBonus = (base + add) * 100
	}
}
