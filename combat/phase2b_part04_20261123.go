package combat

import "server/config"

func init() {
	RegisterSkillFullModifierPartition("PART04", phase2bPart04Rules)
}

var phase2bPart04Rules = map[int32]SkillFullModifierRule{
	// Item 1b: 15020102/05/06（超武装零四 S2）RANK6「延时爆弹」攻击后赋予自身〈攻击力上升〉1 回合。
	15020102: phase2bZeroFourS2Rule(),
	15020105: phase2bZeroFourS2Rule(),
	15020106: phase2bZeroFourS2Rule(),

	// Item 1a: 15020103/04（超武装零四 S3/觉醒）按攻击力差值无视防御（各自上限 50%，合计上限 100%）。
	15020103: phase2bZeroFourS3Rule(),
	15020104: phase2bZeroFourS3Rule(),

	// Item 3: 15021603/11/12（换色希里乌斯 S3/EW）无条件克制属性判定 + 全体存活己方〈天狼星之光〉2 回合。
	// 注：15021604 为 S1 觉醒技，保留 skills_full_mod_part04.go 中的条件克制属性判定。
	15021603: phase2bSiriusS3Rule(),
	15021611: phase2bSiriusS3Rule(),
	15021612: phase2bSiriusS3Rule(),

	// Item 6: 15022201（世隙观者狸鞠 S1）目标处于免疫时清免疫，否则清 1 增益；其后 40..60% 概率 5 选 1 减益 1 回合。
	15022201: phase2bRikuS1Rule(),

	// Item 8b: 15400311（莉拉 S2 EW10）每个除自身外存活友方为自身 +1 能量值。
	15400311: part04S0403SupportCPRule(1, 0),
}

func phase2bZeroFourS2Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PostCastAfterReset: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
			if e == nil || !e.t35Draining || actor == nil || actor.IsDead || sk == nil {
				return
			}
			c := t124Rank201For(actor, sk.OverviewID, sk.SkillLevel)
			if c.HasAtkUp && c.AtkUpDur > 0 {
				e.t124GrantAtkUpLocked(actor, c.AtkUpDur, "t124:150201:rank6")
			}
		},
	}
}

func phase2bZeroFourS3Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		DefPierce: func(e *CombatEngine, actor, target *CombatFighter, _ *CombatSkill) float64 {
			if actor == nil || target == nil {
				return 0
			}
			diff := actor.EffectiveAtk() - target.EffectiveAtk()
			if diff <= 0 {
				return 0
			}
			pierce := float64(diff) * 0.0005
			if pierce > 0.50 {
				pierce = 0.50
			}
			maxHP := target.EffectiveMaxHP()
			if e != nil {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					if hp := foe.EffectiveMaxHP(); hp > maxHP {
						maxHP = hp
					}
				}
			}
			if maxHP > 0 && target.EffectiveMaxHP() >= maxHP {
				extra := float64(diff) * 0.00025
				if extra > 0.50 {
					extra = 0.50
				}
				pierce += extra
			}
			if pierce > 1.0 {
				pierce = 1.0
			}
			return pierce
		},
	}
}

func phase2bSiriusS3Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		ForceAdvantageElement: func(_ *CombatEngine, _, _ *CombatFighter, _ *CombatSkill) bool {
			return true
		},
	}
}

var phase2bRikuS1Probs = [6]int32{40, 40, 50, 50, 60, 60}
var phase2bRikuS1DebuffPool = [5]int32{50000017, 50000033, 50000049, 50000065, 50000081}

func phase2bRikuS1Rule() SkillFullModifierRule {
	return SkillFullModifierRule{
		PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
			if e == nil || actor == nil {
				return
			}
			st := e.part02RuntimeStateLocked()
			st.mod111PreSeq[t35ActorRefForEngineLocked(e, actor)] = e.buffApplySeq
		},
		PostHit: func(e *CombatEngine, actor, target *CombatFighter, sk *CombatSkill, _ int32, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || target == nil || target.IsDead || target.Side == actor.Side || sk == nil {
				return
			}
			if part04HasInfluence(target, 5003) {
				part04StripInfluencesLocked(e, target, 5003)
			} else {
				e.ExecuteDispelLocked(target, 1, 1)
			}
		},
		PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, _ int, _ bool, res *SkillExecutionResult) {
			if e == nil || actor == nil || actor.IsDead || sk == nil {
				return
			}
			st := e.part02RuntimeStateLocked()
			ref := t35ActorRefForEngineLocked(e, actor)
			preSeq := st.mod111PreSeq[ref]
			delete(st.mod111PreSeq, ref)
			mgr := config.GetConfigManager()
			for _, target := range targets {
				if target == nil || target.IsDead || target.Side == actor.Side {
					continue
				}
				// Strip any Desc2 debuffs stamped by active_buffs.go so only the 1-of-5 debuff lands.
				if mgr != nil {
					e.removeFighterBuffsLocked(target, "phase2b:15022201:strip", func(b *CombatBuff) bool {
						if b.Application.Seq <= preSeq {
							return false
						}
						cfg, ok := mgr.GetBuffState(b.StateID)
						return ok && cfg != nil && cfg.Type == 2
					})
				}
				if part04DeflectCountFromRes(res, target.Side, target.Position) {
					continue
				}
				prob := phase2bRikuS1Probs[part04LvIdx(sk, len(phase2bRikuS1Probs))]
				if !e.rollActiveBuffProbabilityLocked(target, prob, "part04:15022201:pick", 0) {
					continue
				}
				pick := e.rollUniformIndexLocked(target, int32(len(phase2bRikuS1DebuffPool)), SkillFWRollAxisTrigger, "part04:15022201:state", "part04:15022201", 0)
				part04ApplyDebuffWithResist(e, actor, target, phase2bRikuS1DebuffPool[pick], 1, 100, false, "part04:15022201:debuff")
			}
		},
	}
}

func phase2bHasAnySkill(f *CombatFighter, ids ...int32) (*CombatSkill, int32, bool) {
	if f == nil || len(f.Skills) == 0 {
		return nil, 0, false
	}
	for _, slot := range skillFullSortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		for _, id := range ids {
			if sk.OverviewID == id {
				return sk, slot, true
			}
		}
	}
	return nil, 0, false
}

// phase2bZeroFourGaugeGainScaleLocked 返回 15020102/05/06（超武装零四）敌方行动条增加量光环缩放倍率：
// 敌方施放单体技能期间全体敌人行动条增加量 -85% (×0.15)，群体技能期间 -35% (×0.65)。
// 由 coordinator 在 engine_timeline.go:addProceedingLocked 接入：
//
//	if amount > 0 { amount *= e.phase2bZeroFourGaugeGainScaleLocked(actor) }
func (e *CombatEngine) phase2bZeroFourGaugeGainScaleLocked(target *CombatFighter) float32 {
	if e == nil || target == nil || e.passivesDisabled || e.skillFWLive == nil || e.skillFWLive.currentResult == nil {
		return 1.0
	}
	frame := e.skillFWLive.currentResult
	caster, ok := e.skillFWLive.FighterLocked(frame.Request.Actor)
	if !ok || caster == nil || target.Side != caster.Side {
		return 1.0
	}
	hasHolder := false
	for _, foe := range e.t47LivingFoesLocked(caster) {
		if _, _, ok := phase2bHasAnySkill(foe, 15020102, 15020105, 15020106); ok {
			hasHolder = true
			break
		}
	}
	if !hasHolder {
		return 1.0
	}
	if frame.Plan.DesignSingle {
		return 0.15
	}
	if frame.Plan.DesignGroup {
		return 0.65
	}
	return 1.0
}

// phase2bLilaAllyCritLocked 处理 15400302/04/11..14（莉拉）被动：
// 除自身外友方目标触发暴击时，推进持有者行动条 10% 并增加自身 1 CP。
// 由 coordinator 在 skillfw_live_reactions.go:skillFWHitObserversLocked 接入：
//
//	e.phase2bLilaAllyCritLocked(actor, f.DmgType)
func (e *CombatEngine) phase2bLilaAllyCritLocked(actor *CombatFighter, dmgType int32) {
	if e == nil || e.passivesDisabled || actor == nil || dmgType != DmgTypeCrit {
		return
	}
	for _, ally := range part04SortedLivingTeam(e, actor.Side) {
		if ally == actor {
			continue
		}
		if _, _, ok := phase2bHasAnySkill(ally, 15400302, 15400304, 15400311, 15400312, 15400313, 15400314); ok {
			// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-04: 面对多目标 AoE 暴击时，莉拉 S2
			// (15400302/04/11..14) 友方暴击推条 +10% / +1 CP 每次技能施放最多触发 1 次。
			if !e.heroAuditClaimCastTriggerLocked(ally, "lila_15400302") {
				continue
			}
			e.addProceedingLocked(ally, 0.10)
			e.t35AddCPLocked(ally, 1)
		}
	}
}

var phase2bDualFireRates = [6]float64{0.848, 0.890, 0.933, 0.933, 1.018, 1.102}

// phase2bMamiTryAssistDualFireLocked 处理 15401402/04（巴麻美）被动：
// 自身触发援助攻击时，使用「双重炮火」进行援助攻击。
// 由 coordinator 在 text_derived_t60.go:t60QueueAdditionLocked 接入：
//
//	if e.phase2bMamiTryAssistDualFireLocked(ally, target) { return }
func (e *CombatEngine) phase2bMamiTryAssistDualFireLocked(ally, target *CombatFighter) bool {
	if e == nil || e.passivesDisabled || ally == nil || ally.IsDead || target == nil || target.IsDead {
		return false
	}
	sk, slot, ok := phase2bHasAnySkill(ally, 15401402, 15401404)
	if !ok || sk == nil {
		return false
	}
	rate := phase2bDualFireRates[part04LvIdx(sk, len(phase2bDualFireRates))]
	syn := &CombatSkill{
		OverviewID:   sk.OverviewID,
		SkillLevel:   sk.SkillLevel,
		SkillPos:     slot,
		SumID:        sk.SumID,
		BranchID:     sk.BranchID,
		BoxType:      1,
		TargetAmount: -1,
		TotalRate:    rate,
		Rates:        []float64{1.0},
	}
	ran := e.t35RunExtraLocked(t35ExtraReq{
		actor:            ally.ID,
		actorRef:         t35ActorRefForEngineLocked(e, ally),
		actorRefRequired: true,
		slot:             slot,
		targetPos:        target.Position,
		key:              t35EventKey("part04:15401402:assist", ally.ID, target.ID),
		stageparam:       4,
		skill:            syn,
	})
	if !ran {
		return false
	}
	e.t82NoteExtraAttackLocked(ally)
	e.t114OnSpecialHitLocked(target, 4)
	ally.L04AssistRateUp = false
	return true
}

var phase2bShortSwordDodgeProbs = [6]int32{50, 50, 70, 70, 100, 100}

// phase2bShortSwordBattleStartLocked 处理 15402202（短剑 S2）战斗开始时
// 50/50/70/70/100/100% 概率赋予自身〈回避率上升〉2 回合。
// 由 coordinator 在 battle_start_t311.go:t311BattleStartActorLocked 接入：
//
//	e.phase2bShortSwordBattleStartLocked(f)
func (e *CombatEngine) phase2bShortSwordBattleStartLocked(f *CombatFighter) {
	if e == nil || e.passivesDisabled || f == nil || f.IsDead {
		return
	}
	sk, _, ok := phase2bHasAnySkill(f, 15402202)
	if !ok || sk == nil {
		return
	}
	if !e.t216BattleStartStampOnce(f, 15402202+t311SaltDodge, 'w') {
		return
	}
	prob := phase2bShortSwordDodgeProbs[part04LvIdx(sk, len(phase2bShortSwordDodgeProbs))]
	if e.rollActiveBuffProbabilityLocked(f, prob, "part04:15402202:bs:dodge", 0) {
		part04ApplyBuffDirect(e, f, f, 50422210, 2, "part04:15402202:dodge")
	}
}

// phase2bMaltilianPostAttackPushLocked 处理 15402413/14（茉汀莉安 EW20/30）被动：
// 自身攻击后，推进自身行动条 10%（需在行动条清零之后落条）。
// 由 coordinator 在 skillfw_live_cast.go AfterCast 行动条清零之后接入：
//
//	e.phase2bMaltilianPostAttackPushLocked(actor, sk)
func (e *CombatEngine) phase2bMaltilianPostAttackPushLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || sk == nil {
		return
	}
	if sk.IsPassive || sk.Heals || sk.BoxType != 1 {
		return
	}
	if _, _, ok := phase2bHasAnySkill(actor, 15402413, 15402414); ok {
		e.addProceedingLocked(actor, 0.10)
	}
}

// phase2bHomuraBattleStartLocked 处理 15401202/11..14（晓美焰 S2/EW）：
// 战斗开始时赋予自身〈绝对秩序〉(50412210) 2 回合。
// HERO-P2-07a: 与 skills_bulk_part04_full_verified 的 SkillAll battle-start 双向去重，
// 若持有者已有 50412210 则不再重复挂载。
func (e *CombatEngine) phase2bHomuraBattleStartLocked(f *CombatFighter) {
	if e == nil || e.passivesDisabled || f == nil || f.IsDead {
		return
	}
	if _, _, ok := phase2bHasAnySkill(f, 15401202, 15401211, 15401212, 15401213, 15401214); !ok {
		return
	}
	if f.HasBuff(50412210) {
		return
	}
	if !e.t216BattleStartStampOnce(f, 15401202, 'b') {
		return
	}
	part04ApplyBuffDirect(e, f, f, 50412210, 2, "part04:15401202:bs:order")
}
