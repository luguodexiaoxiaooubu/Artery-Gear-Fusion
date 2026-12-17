package combat

// t249：三个有原值被动治疗的实际生产通道（独立 enemy_passive_heal_v1）。
// 背景（t242 F3）：15902005/15904401/15007582 触发时点与数值明确但无消费点。
// 本文件只接真实 HP 恢复；同句驱散/清CD/追加回合/变身/反击/推条留给各自 lane。
// 原文见 I18nData_Xls_1.lua（技能行 SkilloverviewData_Xls_2.lua；server JSON 缺行，以 Lua 为准）。
// 取数口 t144ExactTexts（合法级+精确原文）；once 标记挂持有者；禁疗钳零。

import (
	"regexp"
	"strconv"

	"server/config"
)

// NOTE: regex backslash-s below is charcode-built to survive transport.

var t249Heal15902005 = []int32{15902005, 15902006}
var t249ImmortalState int32 = 50999002

var t249ReBelowPct = regexp.MustCompile(`生命比例低于\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
var t249ReLostHp = regexp.MustCompile(`恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*已损失的生命值`)
var t249ReOnce = regexp.MustCompile(`该效果仅能生效\s*([0-9]+)\s*次`)
var t249ReHpEq = regexp.MustCompile(`生命值为\s*([0-9]+)\s*，则为自身恢复[^，0-9]{0,8}\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*最大生命值`)

// t249ParseAmount 通用正整数解析（parseT12Int 只认 0-99 百分比，固定值另走这里）。
func t249ParseAmount(s string) int32 {
	v, err := strconv.Atoi(s)
	if err != nil || v <= 0 {
		return 0
	}
	return int32(v)
}

var t249ReFlatHeal = regexp.MustCompile(`受到攻击后为自身恢复\s*([0-9]+)\s*点生命`)
var t249ReLethalOne = regexp.MustCompile(`受到致命伤害时，恢复\s*([0-9]+)\s*点生命`)
var t249ReLethalDur = regexp.MustCompile(`不屈.{0,8}持续\s*([0-9]+)\s*回合`)

// t249SkillOf 取持有者身上三族任一合法技能（合法级由 t144ExactTexts 门控）。
func t249SkillOf(f *CombatFighter, ids []int32) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, ov := range ids {
		if sk := t12SkillByOverview(f, ov); sk != nil {
			if len(t144ExactTexts(sk.OverviewID, sk.SkillLevel)) > 0 {
				return sk
			}
		}
	}
	return nil
}

// t249Exclusive 持有技能须是确凿敌方专属（与 t156/t199 同纪律）。
func t249Exclusive(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	mgr := config.GetConfigManager()
	return mgr != nil && mgr.IsEnemyExclusiveSkill(sk.OverviewID)
}

// t249ApplyHealLocked 直接 HP 恢复：收敛至 applyFighterHealLocked + RecordHeal，返回实际恢复量。
func t249ApplyHealLocked(e *CombatEngine, f *CombatFighter, amount int32) int32 {
	if e == nil || f == nil || f.IsDead || amount <= 0 {
		return 0
	}
	if f.EffectiveMaxHP() <= 0 {
		return 0
	}
	actual, _ := e.applyFighterHealLocked(f, f, nil, amount, "t249")
	if actual <= 0 {
		return 0
	}
	e.ensureDamageTelLocked().RecordHeal(f, f, int64(actual))
	return actual
}

// t249OnHitHealLocked 受击后被动治疗（15902005/15902006/15904401）。
// 由 engine_skill.go 在 t12OnHitTriggersLocked 之后调用（res 在作用域内，治疗落 healHit）。
func (e *CombatEngine) t249OnHitHealLocked(victim, attacker *CombatFighter, landed bool, res *SkillExecutionResult) {
	if e == nil || victim == nil || attacker == nil || res == nil || !landed {
		return
	}
	if victim.IsDead || victim.Side == attacker.Side {
		return
	}
	if sk := t249SkillOf(victim, t249Heal15902005); sk != nil && t249ExclusiveOrMorph(sk) {
		e.t249Heal15902005Locked(victim, sk, res)
	}
	if sk := t249SkillOf(victim, []int32{15904401}); sk != nil && t249Exclusive(sk) {
		if actual := t249ApplyHealLocked(e, victim, t249Flat15904401(sk)); actual > 0 {
			res.TargetHits = append(res.TargetHits, e.healHit(victim, actual))
		}
	}
}

// t249Heal15902005Locked 15902005/15902006 两处受击治疗：
// (b) HP==eq 精确命中优先（保留 once 给后面的 <阈值）；(a) 未消费 once 且 HP 严格低于阈值 → ratio 已损失。
func (e *CombatEngine) t249Heal15902005Locked(victim *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || victim == nil || victim.IsDead {
		return
	}
	joined := t249Joined(sk)
	maxHP := victim.EffectiveMaxHP()
	if maxHP <= 0 {
		return
	}
	// D3-01: HP==1 恢复 30% 最大生命属二阶段（15902006 / 变身后）能力，不得劫持一阶段（15902005）<30% HP 变身流程。
	if (sk != nil && sk.OverviewID == 15902006) || victim.T249Once15902005 {
		if m := t249ReHpEq.FindStringSubmatch(joined); m != nil {
			eq := parseT12Int(m[1], -1)
			ratio := parseT12Float(m[2])
			if eq >= 0 && ratio > 0 && ratio <= 100 && victim.HP == eq {
				if actual := t249ApplyHealLocked(e, victim, int32(float64(maxHP)*ratio/100.0)); actual > 0 {
					res.TargetHits = append(res.TargetHits, e.healHit(victim, actual))
				}
				return
			}
		}
	}
	mThr := t249ReBelowPct.FindStringSubmatch(joined)
	mRatio := t249ReLostHp.FindStringSubmatch(joined)
	mOnce := t249ReOnce.FindStringSubmatch(joined)
	if mThr != nil && mRatio != nil && mOnce != nil && !victim.T249Once15902005 {
		thr := parseT12Float(mThr[1])
		ratio := parseT12Float(mRatio[1])
		once := parseT12Int(mOnce[1], 0)
		if thr > 0 && thr < 100 && ratio > 0 && ratio <= 100 && once >= 1 {
			if int64(victim.HP)*100 < int64(thr)*int64(maxHP) {
				// 15902005：先标记单场触发（防重入），再按原文顺序：
				// 清除自身全部减益状态 → 恢复 40% 已损失生命 → 清除全部技能冷却 → 获得追加回合 → 追加使用「变身」。
				victim.T249Once15902005 = true
				e.ExecuteDispelLocked(victim, 2, 0)
				if refreshedMax := victim.EffectiveMaxHP(); refreshedMax > 0 {
					maxHP = refreshedMax
				}
				lost := maxHP - victim.HP
				if lost < 0 {
					lost = 0
				}
				if actual := t249ApplyHealLocked(e, victim, int32(float64(lost)*ratio/100.0)); actual > 0 {
					res.TargetHits = append(res.TargetHits, e.healHit(victim, actual))
				}
				for _, slot := range skillFWLiveFighterSlots(victim) {
					if s := victim.Skills[slot]; s != nil {
						s.CurrentCD = 0
					}
				}
				victim.SkillListPb = BuildSkillListPb(victim, e.Players, e.Enemies)
				if !e.passivesDisabled {
					e.t39QueueExtraTurnPostLocked(victim)
					if sk != nil && sk.OverviewID == 15902005 {
						morphSlot := int32(0)
						for _, slot := range skillFWLiveFighterSlots(victim) {
							s := victim.Skills[slot]
							if s == sk || (s != nil && s.OverviewID == 15902005) {
								morphSlot = slot
								break
							}
						}
						if morphSlot == 0 {
							morphSlot = sk.SkillPos
						}
						if morphSlot == 0 {
							morphSlot = 3
						}
						baseSkill := sk
						if baseSkill.SumID <= 0 || baseSkill.SkillType == 0 {
							lv := baseSkill.SkillLevel
							if lv <= 0 {
								lv = 1
							}
							if rs := config.GetConfigManager().ResolveSkill(15902005, lv); rs != nil {
								if resolved := skillFromResolved(rs); resolved != nil {
									baseSkill = resolved
								}
							}
						}
						morphCast := *baseSkill
						morphCast.IsPassive = false
						morphCast.Cooldown = 0
						morphCast.CurrentCD = 0
						// 变身主动施放不再重贴被动列表，避免小怪已死时重新挂回 150902006 不屈。
						morphCast.Passives = nil
						e.t35RunExtraLocked(t35ExtraReq{
							actor:            victim.ID,
							actorRef:         t35ActorRefForEngineLocked(e, victim),
							actorRefRequired: true,
							slot:             morphSlot,
							targetPos:        victim.Position,
							stageparam:       4,
							key:              t35EventKey("t249:morph15902005", victim.ID, baseSkill.OverviewID),
							skill:            &morphCast,
						})
					}
				}
				return
			}
		}
	}
}

// t249Clear15902005ImmortalWhenAloneLocked 15902005/15902006：
// 除自身外没有其它友方目标时，清除自身的不屈状态（5004），任意角色回合开始时判定。
func (e *CombatEngine) t249Clear15902005ImmortalWhenAloneLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	rosters := []map[int32]*CombatFighter{e.Players, e.Enemies}
	for _, roster := range rosters {
		if len(roster) == 0 {
			continue
		}
		livingCount := 0
		for _, f := range roster {
			if f != nil && !f.IsDead && f.HP > 0 {
				livingCount++
			}
		}
		if livingCount > 1 {
			continue
		}
		for _, pos := range combatPositions() {
			f := roster[pos]
			if f == nil || f.IsDead || f.HP <= 0 {
				continue
			}
			if skillFullFighterHoldsSkillLocked(f, t249Heal15902005...) == nil {
				continue
			}
			phase3bRemoveBuffsByInfluenceLocked(e, f, BuffInfluenceImmortal)
		}
	}
}

// t249Flat15904401 15904401 固定值（原文 2000）。
func t249Flat15904401(sk *CombatSkill) int32 {
	if sk == nil {
		return 0
	}
	if m := t249ReFlatHeal.FindStringSubmatch(t249Joined(sk)); m != nil {
		return t249ParseAmount(m[1])
	}
	return 0
}

// t249LethalBlackFoxLocked 15007582 致命承接：恢复 1 点生命 + 可解除不屈 dur 回合 + 重置 15007583 CD。
// 由 resolveFatalOutcomeLocked 头部调用；命中则 HP=1/IsDead=false，kill 回滚与
// 死亡事件抑制走既有漏斗；已有不屈 buff 的持有者走通用 5004 分支，这里不重复授予。
func (e *CombatEngine) t249LethalBlackFoxLocked(f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || !f.IsDead || f.HP > 0 {
		return false
	}
	sk := t249SkillOf(f, []int32{15007582})
	if sk == nil || !t249Exclusive(sk) {
		return false
	}
	// t289（t270 F1）：原文「只能触发 1 次」——持有者/战斗生命周期 once 门。
	// 首次结算成功即置位；3 回合到期/死亡/复活后均不再触发（到期≠重置，无原证）。
	if f.T289Once15007582 {
		return false
	}
	joined := t249Joined(sk)
	mOne := t249ReLethalOne.FindStringSubmatch(joined)
	mDur := t249ReLethalDur.FindStringSubmatch(joined)
	if mOne == nil || mDur == nil {
		return false
	}
	flat := t249ParseAmount(mOne[1])
	dur := t249ParseAmount(mDur[1])
	if flat <= 0 || dur <= 0 {
		return false
	}
	if _, ok := e.buffStateInfluenceLocked(f, IsImmortalInfluence); ok {
		return false
	}
	spec := BuffSpecFromConfig(t249ImmortalState, dur)
	if spec == nil {
		return false
	}
	spec.Label = "t249:15007582:buqu"
	spec.SourceSide = f.Side
	spec.SourcePos = f.Position
	f.HP = flat
	if f.HP < 1 {
		f.HP = 1
	}
	f.IsDead = false
	f.T289Once15007582 = true
	e.applyBuffLocked(f.Side, f.Position, spec)
	e.resetSkillCDByOverviewLocked(f, 15007583)
	return true
}

// t249ExclusiveOrMorph 15902006 是 15902005 的变身后形态（evolSkill 链，文本逐字相同），
// 未进 IsEnemyExclusiveSkill 的 admission 派生集合；其 lv1Passive 为空、无 Desc2，
// 无玩家表可达路径，故与专属同等放行（仅此一个写死例外，附证据链，见 REPORT）。
func t249ExclusiveOrMorph(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	if sk.OverviewID == 15902006 {
		return true
	}
	return t249Exclusive(sk)
}

func t249Joined(sk *CombatSkill) string {
	joined := ""
	for _, s := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
		joined += s
	}
	return joined
}
