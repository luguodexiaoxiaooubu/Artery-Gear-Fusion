package combat

import "server/config"

// Phase 2B PART02（SkilloverviewID 15007604..15014403）剩余 P1/P2 修复规则注册。
// 本文件仅注册未在 skills_full_mod_part02.go 及 builtInSkillFullModifierIDs 出现的技能 ID。
func init() {
	RegisterSkillFullModifierPartition("PART02", map[int32]SkillFullModifierRule{
		// 15007613/14（白狐银河 EW）：先赋予自身〈状态命中上升〉(50999010)，使同次施放的 85%〈电击〉掷骰可享受命中加成。
		15007613: {
			PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead || sk == nil {
					return
				}
				e.b03W05ApplyPreCastAccLocked(actor, sk)
			},
		},
		15007614: {
			PreCast: func(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead || sk == nil {
					return
				}
				e.b03W05ApplyPreCastAccLocked(actor, sk)
			},
		},

		// 15007703（妮娜 S3）：「最终黎明命中率额外提高 50%」（千分比 +500）。
		// skillFullHitRateDeltaLocked 会同时对 castSk 与 actor.Skills 中的槽位技能调用 HitRateDelta，
		// 因此仅在 castSk == ownerSk 时返回 500，防止被双算为 +1000。
		15007703: {
			HitRateDelta: func(_ *CombatEngine, _, _ *CombatFighter, castSk, ownerSk *CombatSkill) int32 {
				if castSk != nil && castSk.OverviewID == 15007703 && castSk == ownerSk {
					return 500
				}
				return 0
			},
		},

		// 15007804（奎因觉醒 S3）：Desc2 同时带 50999009(40102114) 与 50999109(40102116)，
		// 与 skills_bulk_part02_complex.go 的 Replaces 配合，在 PostCastPreSnapshot 兜底去重重复速度类增益。
		15007804: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				part02Dedup15007804SpeedBuffsLocked(e, actor)
			},
		},

		// 15008113/14（神乐 EW20/30）：推进除自身外攻击力最高的 1 名友方目标行动条 15%。
		15008113: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				part02PushHighestAtkAllyLocked(e, actor, 0.15)
			},
		},
		15008114: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				part02PushHighestAtkAllyLocked(e, actor, 0.15)
			},
		},

		// 15010913（战车戴安娜 EW20）：受击推条后为我方全体清除 1 个减益状态（每 2 回合最多 1 次）。
		15010913: {
			AllyOnAttackedHit: part02Mod109CleanseOnAttackedHit,
		},

		// 15011101（拳豪狞猫桃香 S1）：成功添加〈攻击力下降〉状态时赋予自身〈攻击力上升〉状态，持续 2 回合。
		15011101: {
			PreCast: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, _ []*CombatFighter, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				st := e.part02RuntimeStateLocked()
				st.mod111PreSeq[t35ActorRefForEngineLocked(e, actor)] = e.buffApplySeq
			},
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, _ bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				st := e.part02RuntimeStateLocked()
				ref := t35ActorRefForEngineLocked(e, actor)
				preSeq := st.mod111PreSeq[ref]
				delete(st.mod111PreSeq, ref)

				mgr := config.GetConfigManager()
				if mgr == nil {
					return
				}
				appliedAtkDown := false
				for _, t := range targets {
					if t == nil || t.Side == actor.Side {
						continue
					}
					for _, b := range t.Buffs {
						if b == nil || b.Duration <= 0 || b.Application.Seq <= preSeq {
							continue
						}
						bs, ok := mgr.GetBuffState(b.StateID)
						if ok && bs != nil && bs.Influence == 101 {
							appliedAtkDown = true
							break
						}
					}
					if appliedAtkDown {
						break
					}
				}
				if appliedAtkDown {
					part01ApplySelfBuff(e, actor, 40102124, 2, "part02mod:15011101:atkup")
				} else if len(actor.Buffs) > 0 {
					e.removeFighterBuffsLocked(actor, "part02mod:15011101:strip", func(b *CombatBuff) bool {
						return b.StateID == 40102124 && b.Application.Seq > preSeq
					})
				}
			},
		},

		// 15011503/04（阿黛拉 S3）：补齐自推条漏算的「+10% × 命中目标数」（基础 30/40/50% 已由 t103SelfGaugePush 结算）。
		15011503: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				cnt := 0
				for _, t := range targets {
					if t != nil && t.Side != actor.Side {
						cnt++
					}
				}
				if cnt > 0 {
					part02AddPostActionSelfGaugeLocked(e, actor, int64(cnt)*100, isExtraAction)
				}
			},
		},
		15011504: {
			PostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, _ *CombatSkill, targets []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
				if e == nil || actor == nil || actor.IsDead {
					return
				}
				cnt := 0
				for _, t := range targets {
					if t != nil && t.Side != actor.Side {
						cnt++
					}
				}
				if cnt > 0 {
					part02AddPostActionSelfGaugeLocked(e, actor, int64(cnt)*100, isExtraAction)
				}
			},
		},

		// 15013802/04（异旅苍响缘 S2）：「自身若处于增益状态，本次攻击不会被反击」。
		15013802: {
			CannotBeCounter: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill) bool {
				return actor != nil && !actor.IsDead && (selfHasGainBuff(actor) || part01CountGainBuffs(actor) > 0)
			},
		},
		15013804: {
			CannotBeCounter: func(_ *CombatEngine, actor *CombatFighter, _ *CombatSkill) bool {
				return actor != nil && !actor.IsDead && (selfHasGainBuff(actor) || part01CountGainBuffs(actor) > 0)
			},
		},
	})
}

func part02Dedup15007804SpeedBuffsLocked(e *CombatEngine, actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		if ally == actor {
			if part02HasBuffState(ally, 40102116) && part02HasBuffState(ally, 40102114) {
				part02RemoveBuffStateLocked(e, ally, 40102114)
			}
		} else {
			if part02HasBuffState(ally, 40102114) && part02HasBuffState(ally, 40102116) {
				part02RemoveBuffStateLocked(e, ally, 40102116)
			}
		}
		part02DedupBuffStateEntries(e, ally, 40102114)
		part02DedupBuffStateEntries(e, ally, 40102116)
		part02DedupBuffStateEntries(e, ally, 40102124)
	}
}

func part02HasBuffState(f *CombatFighter, stateID int32) bool {
	return fighterHasActiveState(f, stateID)
}

func part02RemoveBuffStateLocked(e *CombatEngine, f *CombatFighter, stateID int32) {
	if f == nil || stateID <= 0 {
		return
	}
	e.removeFighterBuffsLocked(f, "part02_remove_state", func(b *CombatBuff) bool {
		return b.StateID == stateID
	})
}

func part02DedupBuffStateEntries(e *CombatEngine, f *CombatFighter, stateID int32) {
	if f == nil || stateID <= 0 || len(f.Buffs) < 2 {
		return
	}
	var best *CombatBuff
	for _, b := range f.Buffs {
		if b == nil || b.StateID != stateID {
			continue
		}
		if best == nil || b.Duration > best.Duration || (b.Duration == best.Duration && b.Application.Seq > best.Application.Seq) {
			best = b
		}
	}
	if best == nil {
		return
	}
	e.removeFighterBuffsLocked(f, "part02_dedup_state", func(b *CombatBuff) bool {
		return b.StateID == stateID && b != best
	})
}

func part02PushHighestAtkAllyLocked(e *CombatEngine, actor *CombatFighter, delta float32) {
	if e == nil || actor == nil || actor.IsDead || delta <= 0 {
		return
	}
	var best *CombatFighter
	var bestAtk int32
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
		if ally == nil || ally.IsDead || ally == actor {
			continue
		}
		atk := ally.EffectiveAtk()
		if best == nil || atk > bestAtk {
			best = ally
			bestAtk = atk
		}
	}
	if best != nil {
		e.addProceedingLocked(best, delta)
	}
}

func part02Mod109CleanseOnAttackedHit(e *CombatEngine, _, attacker, holder *CombatFighter, _, _ *CombatSkill, _ int32, _ bool, isGroup bool, landed bool, _ *SkillExecutionResult) {
	if e == nil || e.passivesDisabled || !landed || isGroup || holder == nil || holder.IsDead || attacker == nil || attacker.Side == holder.Side {
		return
	}
	if !e.executingCounter && !e.t35Draining && !p12CurrentCastIsExtraLocked(e) {
		return
	}
	st := e.part02RuntimeStateLocked()
	ref := t35ActorRefForEngineLocked(e, holder)
	if st.mod109CleanseUsed[ref] && e.Round-st.mod109CleanseRound[ref] < 2 {
		return
	}
	st.mod109CleanseUsed[ref] = true
	st.mod109CleanseRound[ref] = e.Round
	for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
		if ally == nil || ally.IsDead {
			continue
		}
		e.ExecuteDispelLocked(ally, 2, 1)
	}
}

// part02AddPostActionSelfGaugeLocked 在 SkillFWCastAfterCastLocked 的行动条归零之前（PostCastPreSnapshot 阶段）
// 将非额外行动的自身推条写入 PendingSelfGauge，确保不被随后的 actor.Proceeding = 0.0 抹除；
// 若已归零、处于额外行动或无 live 帧（如直调测试），直接写入 addProceedingLocked。
func part02AddPostActionSelfGaugeLocked(e *CombatEngine, actor *CombatFighter, permille int64, isExtraAction bool) {
	addPostActionSelfGaugeLocked(e, actor, permille, isExtraAction)
}

// t225End14402 15014402（乌苏拉 S2）第 2 句：
// 「若自身处于 1 号位，自身回合结束时赋予自身〈持续恢复〉状态，持续 2 回合（每 2 回合最多触发 1 次）」。
// 供 @coordinator 在 event_round_t225.go 的 t225RoundOVs / t225RoundEndLocked 接入。
func (e *CombatEngine) t225End14402(actor, holder *CombatFighter, _ *CombatSkill) {
	if e == nil || e.passivesDisabled || actor == nil || holder == nil || actor != holder || holder.IsDead || holder.Position != 1 {
		return
	}
	const key = t225KeyThrottle + 10
	if !t225ThrottleOK(holder, key, 2, e.Round) {
		return
	}
	if t225GrantState(e, holder, 40402154, 2, "t225:15014402:heal") {
		t225ThrottleSet(holder, key, e.Round)
	}
}
