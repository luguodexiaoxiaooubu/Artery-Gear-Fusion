package combat

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
)

// t299：L-ATTACKED 的**条件减伤**统一消费者。
//
// 分工：推条/反击/挑衅/受击自身状态已由 t296 落地，本文件只做「受到伤害降低」，
// 且**不覆盖**既有 t104/t78/t98 减伤乘区、偏斜、贯穿、护盾、t54 封顶 —— 本文件在
// 这些之后、写血之前只做一次百分比折减。
//
// 叠加口径按原文：15016802 明写「存在多个伤害降低效果时，取最大的伤害降低效果生效」，
// 故同一 hit 内各机制取最大值，不相乘、不相加。

var (
	// 15015802/804：受到攻击时伤害降低 B%，每损失 P% 生命提升 S%，最多提升至 C%。
	reT299Loss = regexp.MustCompile("自身受到攻击时[，,]使自身受到伤害降低\\s*(\\d+)\\s*%[，,]自身每损失\\s*(\\d+)\\s*%生命值[，,]使为自身提供的伤害降低效果提升\\s*(\\d+)\\s*%[，,]最多使伤害降低效果提升至\\s*(\\d+)\\s*%")
	// 15015804：首次受到攻击时伤害降低 N%。
	reT299First = regexp.MustCompile("自身首次受到攻击时[，,]使自身受到伤害降低\\s*(\\d+)\\s*%")
	// 15005313：有敌方处于烧伤→A%，全部敌方烧伤→B%。
	reT299BurnAny = regexp.MustCompile("自身受到攻击时若有敌方目标处于烧伤状态[，,]使自身受到攻击伤害降低\\s*(\\d+)\\s*%")
	reT299BurnAll = regexp.MustCompile("自身受到攻击时若全部敌方目标均处于烧伤状态[，,]使自身受到攻击伤害降低\\s*(\\d+)\\s*%")
	// 15016802：冰凝封禁（有/全部）。「若敌方所有目标均处于冰凝封禁状态…」为同句后半子句，前面不重复「自身受到攻击时」。
	reT299FrostAny = regexp.MustCompile("自身受到攻击时[，,]若敌方有处于冰凝封禁状态的目标[，,]则使受到攻击伤害降低\\s*(\\d+)\\s*%")
	reT299FrostAll = regexp.MustCompile("(?:自身受到攻击时[，,])?若敌方所有目标均处于冰凝封禁状态[，,]则使受到攻击伤害降低\\s*(\\d+)\\s*%")
	// 15018502 族：攻击者速度 >160/200/240 → 12%/18%/24%。
	reT299Speed = regexp.MustCompile("自身受到攻击时[，,]根据攻击者的速度大于(\\d+)/(\\d+)/(\\d+)使自身受到伤害降低(\\d+)%/(\\d+)%/(\\d+)%")
	// HERO-P1-06：仅 Rank 2+（15018506/09/10）含全体攻击友方扩展子句，基础 15018502 无此句。
	reT299SpeedAoeAlly = regexp.MustCompile("自身受到全体攻击时[，,]使该效果对全体己方目标生效")
	// 15016467/468/477/478/487/488：攻击者每 1 个增益状态使其伤害提升 N%（等价自身受到伤害降低）。
	// 15019705/708/710：按受击目标攻击力每 N 点→M%，自身 cap A%、其它友方 cap B%。
	reT299AtkPer = regexp.MustCompile("每\\s*(\\d+)\\s*攻击力[，,]使为目标提供的伤害降低效果提升\\s*(\\d+)\\s*%[，,]最多使自身伤害降低效果提升至\\s*(\\d+)\\s*%[，,]最多使自身外友方目标伤害降低效果提升至\\s*(\\d+)\\s*%")
	// 15019102/05/07/08（暴击攻击时）及 15019109（攻击时）：若自身处于式神融合状态→降低 N%（取最大）。
	reT299Fusion = regexp.MustCompile("受到(?:暴击)?攻击时[，,]若自身处于式神融合状态[，,]则使自身受到伤害降低\\s*(\\d+)\\s*%")
	// 15016468：受到攻击时若自身处于增益状态→使攻击者的伤害提升量减少 N%（加减合并，可为负）。
	reT299DmgUpMinus = regexp.MustCompile("自身受到攻击时若处于增益状态[，,]则使攻击者的伤害提升量减少\\s*(\\d+)\\s*%")
	// 15016467 族：受到攻击伤害高于 N 点→为自身清除 M 个增益状态。
	reT299ClearOnHigh = regexp.MustCompile("若自身受到攻击伤害高于\\s*(\\d+)\\s*点[，,]则为自身清除\\s*(\\d+)\\s*个增益状态")
	// 15001502：每 N 点能量提升自身 M% 攻击力，任意角色回合开始时刷新。
	reT299CPAtk   = regexp.MustCompile("根据自身的能量[，,]每\\s*(\\d+)\\s*点能量[，,]提升自身\\s*(\\d+)\\s*%\\s*的攻击力")
	reT299GainPer = regexp.MustCompile("自身受到攻击时[，,]会根据攻击者的增益状态数目为攻击者增加伤害[，,]每有\\s*(\\d+)\\s*个增益状态[，,]伤害提升\\s*(\\d+)\\s*%")
)

// t299ReductionPctLocked 返回本 hit 的条件减伤百分比（取各机制最大值）与命中来源标签。
func (e *CombatEngine) t299ReductionPctLocked(victim, attacker *CombatFighter, isAoe bool) (int32, string) {
	if e == nil || victim == nil || attacker == nil {
		return 0, ""
	}
	best, tag := int32(0), ""
	// HERO-P0-14: 格蕾丝〈识藏明锋〉(50192210) 为状态效果（非被动），受非识藏目标攻击减伤 60%，与其它减伤取最大。
	if v := heroAuditDuelIncomingDRPct(victim, attacker); v > best {
		best, tag = v, "duel:50192210"
	}
	if e.passivesDisabled {
		return best, tag
	}
	// HERO-P0-09: 鹿目圆专武 15401111..14 自身首回合开始前减伤 12%/30%，并入取最大减伤池。
	if v := e.heroAuditMadokaDRPctLocked(victim); v > best {
		best, tag = v, "madoka:firstturn"
	}
	// HERO-P1-05: SP 修罗 15000902/05/06 能量减伤 10%/15%/20%，并入取最大减伤池并受 passivesDisabled/5114 约束。
	if v := e.b02ShuraDRPctForT299Locked(victim); v > best {
		best, tag = v, "shura:cp"
	}
	if !e.fighterHasPassiveLockLocked(victim) {
		for _, sk := range victim.Skills {
			if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
				continue
			}
			ov, lv := sk.OverviewID, sk.SkillLevel
			// M1 按自身损失生命 + 首击
			if m, ok := e.t12MatchLocked(ov, lv, reT299Loss); ok {
				base := parseT12Int(m[1], 0)
				per := parseT12Int(m[2], 0)
				step := parseT12Int(m[3], 0)
				capV := parseT12Int(m[4], 0)
				if base > 0 && per > 0 && step > 0 && capV > 0 {
					lost := t299LostPct(victim)
					v := base + (lost/per)*step
					if v > capV {
						v = capV
					}
					if v > best {
						best, tag = v, "loss:"+itoa32(ov)
					}
				}
			}
			if m, ok := e.t12MatchLocked(ov, lv, reT299First); ok {
				if first, ok2 := e.t299FirstHit(victim, ov); ok2 {
					if v := parseT12Int(m[1], 0); first && v > best {
						best, tag = v, "first:"+itoa32(ov)
					}
				}
			}
			// M2 敌方状态条件（烧伤 / 冰凝封禁）
			if m, ok := e.t12MatchLocked(ov, lv, reT299BurnAll); ok {
				if _, all := t299FoeMarkers(e, attacker.Side, "烧伤"); all {
					if v := parseT12Int(m[1], 0); v > best {
						best, tag = v, "burn-all:"+itoa32(ov)
					}
				}
			}
			if m, ok := e.t12MatchLocked(ov, lv, reT299FrostAll); ok {
				if _, all := t299FoeMarkers(e, attacker.Side, "冰凝封禁"); all {
					if v := parseT12Int(m[1], 0); v > best {
						best, tag = v, "frost-all:"+itoa32(ov)
					}
				}
			}
			if m, ok := e.t12MatchLocked(ov, lv, reT299BurnAny); ok {
				if anyFoe, _ := t299FoeMarkers(e, attacker.Side, "烧伤"); anyFoe {
					if v := parseT12Int(m[1], 0); v > best {
						best, tag = v, "burn-any:"+itoa32(ov)
					}
				}
			}
			if m, ok := e.t12MatchLocked(ov, lv, reT299FrostAny); ok {
				if anyFoe, _ := t299FoeMarkers(e, attacker.Side, "冰凝封禁"); anyFoe {
					if v := parseT12Int(m[1], 0); v > best {
						best, tag = v, "frost-any:"+itoa32(ov)
					}
				}
			}
			// M3 攻击者速度档位（EffectiveSpd 为千分点，原文阈值 t1/t2/t3 为面板显示速度点）
			if m, ok := e.t12MatchLocked(ov, lv, reT299Speed); ok {
				t1, t2, t3 := t299Atoi(m[1]), t299Atoi(m[2]), t299Atoi(m[3])
				s1, s2, s3 := t299Atoi(m[4]), t299Atoi(m[5]), t299Atoi(m[6])
				if v := t299SpeedTierPct(attacker.EffectiveSpd(), t1, t2, t3, s1, s2, s3); v > best {
					best, tag = v, "speed:"+itoa32(ov)
				}
			}
		}
	}
	// M6 能量阈值（15000907 / 15000909）：≥20/40/60 → 16/24/32%。
	if !e.fighterHasPassiveLockLocked(victim) {
		for _, sk := range victim.Skills {
			if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
				continue
			}
			if sk.OverviewID != 15000907 && sk.OverviewID != 15000909 {
				continue
			}
			// 能量值 = CombatFighter.CP（t216 的「基础能量值」同字段，BaseCP 为上限）。
			v := int32(0)
			if victim.CP >= 60 {
				v = 32
			} else if victim.CP >= 40 {
				v = 24
			} else if victim.CP >= 20 {
				v = 16
			}
			if v > best {
				best, tag = v, "energy"
			}
		}
	}
	if best < 0 {
		best = 0
	}
	if best > 100 {
		best = 100
	}
	// 侧向机制：友方持有者提供的减伤（15019705/708/710 攻击力档、18502 群体扩展、19109 融合）。
	if v, tag2 := e.t299SideReductionPctLocked(victim, attacker, isAoe); v > best {
		best, tag = v, tag2
	}
	return best, tag
}

// t299SideReductionPctLocked 扫描受击方**全队**的持有者（原文「最多使自身外友方目标伤害降低
// 效果提升至 N%」与「全体攻击时扩展全体友方」要求 owner ≠ 受击者）。
func (e *CombatEngine) t299SideReductionPctLocked(victim, attacker *CombatFighter, isAoe bool) (int32, string) {
	if e == nil || victim == nil || attacker == nil || e.passivesDisabled {
		return 0, ""
	}
	best, tag := int32(0), ""
	for _, ally := range e.teamForSideLocked(victim.Side) {
		if ally == nil || ally.IsDead {
			continue
		}
		for _, sk := range ally.Skills {
			if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
				continue
			}
			ov, lv := sk.OverviewID, sk.SkillLevel
			// M4：每 N 攻击力 → M%，自身 cap A%，其它友方 cap B%。
			if m, ok := e.t12MatchLocked(ov, lv, reT299AtkPer); ok {
				per, step := t299Atoi(m[1]), t299Atoi(m[2])
				capSelf, capAlly := t299Atoi(m[3]), t299Atoi(m[4])
				if per > 0 && step > 0 {
					v := victim.EffectiveAtk() / per * step
					lim := capAlly
					if ally == victim {
						lim = capSelf
					}
					if lim > 0 && v > lim {
						v = lim
					}
					if v > best {
						best, tag = v, "atk:"+itoa32(ov)
					}
				}
			}
			// M3 群体扩展：仅含「自身受到全体攻击时，使该效果对全体己方目标生效」的 Rank2+ 15018506/09/10 才给友方。
			if isAoe && ally != victim && !e.fighterHasPassiveLockLocked(ally) {
				if _, okAoe := e.t12MatchLocked(ov, lv, reT299SpeedAoeAlly); okAoe {
					if m, ok := e.t12MatchLocked(ov, lv, reT299Speed); ok {
						t1, t2, t3 := t299Atoi(m[1]), t299Atoi(m[2]), t299Atoi(m[3])
						s1, s2, s3 := t299Atoi(m[4]), t299Atoi(m[5]), t299Atoi(m[6])
						if v := t299SpeedTierPct(attacker.EffectiveSpd(), t1, t2, t3, s1, s2, s3); v > best {
							best, tag = v, "speed-aoe:"+itoa32(ov)
						}
					}
				}
			}
			// M7 式神融合（15019102/05/07/08 暴击减伤；15019109 全攻击减伤）：均在 t299 取最大池内结算。
			if ally == victim && !e.fighterHasPassiveLockLocked(victim) {
				if m, ok := e.t12MatchLocked(ov, lv, reT299Fusion); ok && t299HasFusionState(victim) {
					if ov == 15019109 || t299OwnsSkill(victim, 15019119) || e.t296LastHitCrit {
						if v := t299Atoi(m[1]); v > best {
							best, tag = v, "fusion:"+itoa32(ov)
						}
					}
				}
			}
		}
	}
	return best, tag
}

// t299SpeedTierPct 按攻击者千分点速度（EffectiveSpd，1000 = 1.0 显示速度）与原文显示速度档位阈值比较。
func t299SpeedTierPct(spdMilli, t1, t2, t3, s1, s2, s3 int32) int32 {
	spd := int64(spdMilli)
	if t3 > 0 && spd > int64(t3)*1000 {
		return s3
	}
	if t2 > 0 && spd > int64(t2)*1000 {
		return s2
	}
	if t1 > 0 && spd > int64(t1)*1000 {
		return s1
	}
	return 0
}

// t299OwnsSkill 判该单位是否持有指定 overview 技能（任意槽位）。
func t299OwnsSkill(f *CombatFighter, ov int32) bool {
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID == ov && sk.SkillLevel > 0 {
			return true
		}
	}
	return false
}

// t299FusionStateIDs 式神融合的真实状态 id（来自配表/I18n，不是猜测）：
// 50191310 = I18n buffstate_text_50191310 / Itemshow_name_50191310「式神融合」，
// Itemshow 记「黑狐专属状态」type=18，description「北斗的暴击伤害上升50%，该状态不会被视为增益状态」。
var t299FusionStateIDs = map[int32]bool{50191310: true}

// t299HasFusionState 式神融合状态判定。融合状态由形态/变身 lane 赋予，
// 本 lane 只做**存在性**判定：按真实状态 id（t299FusionStateIDs）判正，
// 并保留 bsIcon 含 "fusion" 的兼容正判（历史口径，实际全表 0 命中）。
func t299HasFusionState(f *CombatFighter) bool {
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil {
			continue
		}
		// t16(H8/H9)：原锚是 Desc2→状态本体，不是 icon 文案：15019103（SP北斗黑狐3技能）的
		// lv1Desc2="51999001,50999606,50191310"，50191310=I18n「式神融合」；而它的 icon 是
		// buff_hokutou_unchanging（全表 bsIcon 含 fusion 的行数=0，t68 FUSION_PROBE_T68.txt:5）。
		// 因此按**真实状态 id** 判正，icon 检查保留作兼容正判（不删旧行为）。
		if t299FusionStateIDs[b.StateID] || strings.Contains(strings.ToLower(st.Icon), "fusion") {
			return true
		}
	}
	return false
}

// t299AttackerDmgUpDeltaLocked：汇总受击方对攻击者「伤害提升量」的加减修正（可为正可为负，
// 如 15016467 族「攻击者每有 N 个增益状态，伤害提升 M%」与 15016468「减少 N%」同区加减合并），
// 与乘算减伤分开：先作用在攻击者的伤害提升上，再进入取最大的乘算减伤。
func (e *CombatEngine) t299AttackerDmgUpDeltaLocked(victim, attacker *CombatFighter) int32 {
	if e == nil || victim == nil || attacker == nil || e.passivesDisabled {
		return 0
	}
	var delta int32
	for _, sk := range victim.Skills {
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		ov, lv := sk.OverviewID, sk.SkillLevel
		if m, ok := e.t12MatchLocked(ov, lv, reT299DmgUpMinus); ok {
			if t299BuffCount(victim) > 0 {
				delta -= t299Atoi(m[1])
			}
		}
		if m, ok := e.t12MatchLocked(ov, lv, reT299GainPer); ok {
			perN := parseT12Int(m[1], 1)
			pct := parseT12Int(m[2], 0)
			if perN > 0 && pct > 0 {
				n := t299BuffCount(attacker)
				delta += (n / perN) * pct
			}
		}
	}
	return delta
}

// t299ClearOnHighDamageLocked：15016467 族「受到攻击伤害高于 N 点，为自身清除 M 个增益状态」。
// 在落血前按**本次最终伤害**判定，每次命中最多清一次。
func (e *CombatEngine) t299ClearOnHighDamageLocked(victim *CombatFighter, dmg int32) {
	if e == nil || victim == nil || dmg <= 0 || e.passivesDisabled {
		return
	}
	for _, sk := range victim.Skills {
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		m, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT299ClearOnHigh)
		if !ok {
			continue
		}
		thr, n := t299Atoi(m[1]), t299Atoi(m[2])
		if thr <= 0 || n <= 0 || dmg <= thr {
			continue
		}
		e.t299RemoveGainBuffsLocked(victim, n)
		return
	}
}

// t299RemoveGainBuffsLocked 清除 n 个可驱散真实增益（与 part01CountGainBuffs / dispellableBuffConfig 口径对齐，
// 跳过不可解除态与减益/无图标被动载体），经 removeFighterBuffsLocked 自动同步护盾账本与轨迹日志。
func (e *CombatEngine) t299RemoveGainBuffsLocked(f *CombatFighter, n int32) {
	if f == nil || n <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	removed := int32(0)
	e.removeFighterBuffsLocked(f, "t299_remove_gain", func(b *CombatBuff) bool {
		if removed >= n || b == nil || b.Duration <= 0 {
			return false
		}
		if isUnchangingBuffState(b.StateID) {
			return false
		}
		if isShieldBuffState(b.StateID) {
			removed++
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
				removed++
				return true
			}
		}
		return false
	})
}

// t299RefreshCPAtkLocked：15001502「每 1 点能量提升自身 1% 攻击力，任意角色回合开始时刷新」。
func (e *CombatEngine) t299RefreshCPAtkLocked() {
	if e == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead || (!t299OwnsSkill(f, 15001502) && !b03KabulaS2Owned(f)) {
				continue
			}
			if e.passivesDisabled || e.fighterHasPassiveLockLocked(f) {
				f.T299CPAtkPctMilli = 0
				continue
			}
			per, pct := int32(0), int32(0)
			for _, sk := range f.Skills {
				// B03-G01（lane01/t2）：卡布拉 S2 觉醒/专武版同族同效。
				if sk == nil || !b03KabulaS2Family[sk.OverviewID] || sk.SkillLevel <= 0 {
					continue
				}
				if m, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT299CPAtk); ok {
					per, pct = t299Atoi(m[1]), t299Atoi(m[2])
				}
			}
			if per <= 0 || pct <= 0 {
				f.T299CPAtkPctMilli = 0
				continue
			}
			f.T299CPAtkPctMilli = f.CP / per * pct * 1000
		}
	}
}

// t299Atoi 只做十进制解析（原文参数均为纯数字，含空白时先裁掉）。
func t299Atoi(s string) int32 {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return int32(n)
}

func t299LostPct(f *CombatFighter) int32 {
	maxHP := f.EffectiveMaxHP()
	if maxHP <= 0 || f.HP >= maxHP {
		return 0
	}
	return (maxHP - f.HP) * 100 / maxHP
}

// t299FirstHit 首次受击判定：每个 (单位, 技能) 只在第一次命中时成立。
func (e *CombatEngine) t299FirstHit(f *CombatFighter, ov int32) (bool, bool) {
	if e.t299First == nil {
		e.t299First = map[string]bool{}
	}
	key := actorKey(f) + "|" + itoa32(ov)
	if e.t299First[key] {
		return false, true
	}
	e.t299First[key] = true
	return true, true
}

func t299BuffCount(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	n := int32(0)
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if isShieldBuffState(b.StateID) {
			n++
			continue
		}
		if mgr == nil {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil {
			continue
		}
		// 「增益状态」统一口径（与 part01CountGainBuffs 一致）：仅计真实增益（bsType == 1）及护盾，
		// 杜绝把 bsType=2 减益或 bsType=0 无图标被动载体计入增益。
		if st.Type == 1 {
			n++
		}
	}
	return n
}

// t299FoeMarkers 判攻击者侧（victim 的敌方）是否有 / 全部有指定标记状态。
func t299FoeMarkers(e *CombatEngine, attackerSide UnitSide, marker string) (any bool, all bool) {
	foes := e.teamForSideLocked(attackerSide)
	total := 0
	all = true
	mgr := config.GetConfigManager()
	for _, pos := range combatPositions() {
		f := foes[pos]
		if f == nil || f.IsDead {
			continue
		}
		total++
		has := false
		for _, b := range f.Buffs {
			if b == nil {
				continue
			}
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && t299MarkerMatch(st, marker) {
				has = true
				break
			}
		}
		if has {
			any = true
		} else {
			all = false
		}
	}
	if total == 0 {
		return false, false
	}
	return any, all
}

// t299MarkerMatch 标记名 → buffstate 语义：烧伤与冰凝封禁均以 FloatText 文案前缀识别。
func t299MarkerMatch(st *config.BuffStateConfig, marker string) bool {
	switch marker {
	case "烧伤":
		return st.Influence == 10003 || st.ItemShow == 50999803 || strings.Contains(st.Icon, "debuff_burn") || strings.Contains(st.FloatText, "burn") || strings.Contains(st.FloatText, "烧伤")
	case "冰凝封禁":
		return st.ItemShow == 50168000 || strings.Contains(st.Icon, "debuff_frozen") || strings.Contains(st.FloatText, "50168000") || strings.Contains(st.FloatText, "freeze") || strings.Contains(st.FloatText, "冰凝")
	}
	return false
}
