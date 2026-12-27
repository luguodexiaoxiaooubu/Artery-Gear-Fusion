package combat

import (
	"log"
	"sync"

	"server/config"
)

// TickBuffSettlement 回合末结算所有「掉血/回血类」buff 的数值，并返回需要下发的特效。
//
// 与 TickBuffs 的分工：
//   - TickBuffs 只负责 Duration 递减与到期移除（t28-F5 契约，保持不变）；
//   - 本函数只负责**数值结算**（改 HP / 改护盾）并把 p1/p2/p3 填成结算后的真实值。
//
// 调用顺序必须是「先 TickBuffSettlement 再 TickBuffs」——否则当回合到期的那条 buff
// 会被先移除，导致它的 DOT 少结算一回合（客户端看到 buff 闪一下却没掉血）。
//
// 返回值是本次结算产生的坠落/回血特效，调用方把它们并入 roundendbe（fRoundEndBE）。
// 结算里被 DOT 打死的单位这里不改 DeadUnits —— 死亡由调用方（回合处理）统一收口，
// 本函数只把 HP 夹到 0 并置 IsDead，避免同回合出现两份死亡名单。
func (e *CombatEngine) TickBuffSettlement() []buffEffectWire {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.SkillFWLiveLocked().SettleBattleStatusesLocked()
}

// tickFighterSettlementLocked 结算单个角色的 DOT/HOT 效果。
// 调用方必须持有 e.mu 互斥锁。
func (e *CombatEngine) tickFighterSettlementLocked(f *CombatFighter) []buffEffectWire {
	e.wbFieldRuleOnTurnStartHookLocked(f)
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return nil
	}
	var out []buffEffectWire
	// t46-downtime：宕机「受到伤害时解除」——DOT 扣血也算受到伤害（HelpData 100202
	// content[3] desc1 / Itemshow 50999601）。循环内只置位，循环外统一改 f.Buffs，
	// 避免在 range 期间重建切片。
	hpLostToDot := false
	buffs := append([]*CombatBuff(nil), f.Buffs...)
	life := f.reviveSeq
	for _, b := range buffs {
		if f.IsDead || f.reviveSeq != life {
			break
		}
		if b == nil {
			continue
		}
		// Duration==0 已被 TickBuffs 当作永久 buff；但首回合施加时它就是 0，
		// 若这里也跳过，本回合刚挂上的 DOT 要等下一回合才生效 —— 与客户端
		// 「施加即结算」的观感不一致。因此只在 Duration<0（显式无效）时跳过。
		if b.Duration < 0 {
			continue
		}
		// 护盾类走伪效果 -1（EffectID=-1）或 bsInfluence==5099，
		// 一次性赋给 CombatFighter.Shield 的存量，不参与回合末结算。
		if b.EffectID == PseudoBuffEffectShield || isShieldBuffState(b.StateID) {
			continue
		}
		inf, ok := resolveBuffInfluence(&BuffSpec{EffectID: b.EffectID})
		if !ok {
			// t22/B9：通道统一：EffectID 为 0 时从 StateID 反查族分类
			if isHOTBuffState(b.StateID) {
				inf = BuffInfluenceHPGain
				ok = true
			} else if isDOTBuffState(b.StateID) {
				inf = BuffInfluenceHPLoss
				ok = true
			}
		}
		if !ok {
			continue
		}
		switch {
		case IsHPLossInfluence(inf):
			if b.TickValue <= 0 {
				continue
			}
			loss := b.TickValue
			if loss > f.HP {
				loss = f.HP
			}
			// t71：设备型支援免伤立场——DOT 也是伤害，立场内不造成 HP 损失；
			// 同时不置 hpLostToDot（解除宕机以实际有效伤害为据，不虚报）。
			if e.supportDamageImmuneLocked(f) {
				continue
			}
			// t80：普通无敌（bsInfluence=5001「伤害无效」）覆盖回合结算 DOT——持 buff 者
			// 实际不掉血，也不置 hpLostToDot（解除宕机以实际有效伤害为据）、不产 wire。
			if e.damageNullifiedLocked(f) {
				continue
			}
			hpBeforeDot := f.HP
			lifeBeforeDot := f.Life
			e.recordPeriodicDamageLocked(b, f, loss)
			f.HP = settleDamage(f.HP, loss).After
			hpLostToDot = true
			wireHP := f.HP
			if f.HP <= 0 {
				f.HP = 0
				wireHP = 0
				// t2：先置 IsDead 再结算 —— resolveFatalOutcomeLocked 在 !IsDead 时直接返回
				// （见本文件 resolve 首行守卫），缺此行则 DOT 致死永不触发不屈/急救、单位以 HP=0 存活。
				wasAlive := !f.IsDead
				f.IsDead = true
				// t12/C2：DOT 致死**历史不登记击杀计数**（TotalEnemyKills/TotalBossKills 少算，
				// 下游 funType41 结算读它们），也不派发死亡事件（15000703/15000704 的
				// 「敌方倒下」永不触发）。收敛到唯一实现后计数、不屈/急救回滚、死亡事件同源。
				// DeadUnits 仍不在本函数产（t5 A8：C2 与 C2b 表现合同分离）。
				counted := e.registerKillLocked(f, wasAlive)
				e.finishDeathLocked(f, wasAlive, counted)
				if f.IsDead {
					e.recordBoundaryDeathLocked(f)
				} else if f.Life == lifeBeforeDot {
					// B18: DOT 致死被 5004 不屈/wave2NpBLethalMorphProtectLocked 钳在 HP=1 时立即触发 Boss 变身，避免 1-HP 软锁。
					e.wave2NpBCheckLethalProtectMorphLocked(f, nil, nil)
					// 不屈/急救救回，保留恢复后的真实 HP；changeTarget 转阶段保持 0 让旧血条归零
					wireHP = f.HP
				}
			}
			wireEffect := b.EffectID
			if wireEffect <= 0 {
				wireEffect = automaticDOTEffectForState(b.StateID)
			}
			out = append(out, buffEffectWire{
				Side: string(f.Side), Pos: f.Position, EffectID: wireEffect,
				Param1: float32(loss), Param2: float32(wireHP), Param3: float32(f.Shield),
			})
			traceBuffID := b.EffectID
			if traceBuffID == 0 {
				traceBuffID = b.StateID
			}
			// t225：持续伤害（DOT）逐跳落一行，标明来源 buff。
			damageTrace{
				Engine: e, Source: "dot", Target: f, BuffID: traceBuffID,
				Raw: loss, HpBefore: hpBeforeDot, HpAfter: f.HP,
			}.emit()
		case IsHPGainInfluence(inf):
			gain := b.TickValue
			if gain <= 0 {
				var ok bool
				gain, ok = automaticStatusHOTGain(f, b)
				if !ok || gain <= 0 {
					continue
				}
			}
			// t10：禁疗（5106「无法恢复生命值」）拦截回血结算——不产 wire、HP 不动。
			if _, banned := e.buffStateInfluenceLocked(f, IsBanHealInfluence); banned {
				continue
			}
			maxHP := f.EffectiveMaxHP()
			gain = periodicHealBase(f.HP, maxHP, gain)
			if gain <= 0 {
				continue
			}
			healing := settleHealing[int32](f.HP, e.applyHealReceivedModifiersLocked(f, gain), maxHP)
			f.HP = healing.After
			actualRegen := max(0, healing.effective())
			if actualRegen > 0 {
				e.ensureDamageTelLocked().RecordHeal(nil, f, int64(actualRegen))
			}
			traceBuffID := b.EffectID
			if traceBuffID == 0 {
				traceBuffID = b.StateID
			}
			// t225：持续回血（HOT）逐跳落一行。
			damageTrace{
				Engine: e, Source: "regen", Target: f, BuffID: traceBuffID,
				Heal: true, HpBefore: healing.Before, HpAfter: f.HP,
			}.emit()
			wireEffect := b.EffectID
			if wireEffect <= 0 {
				wireEffect = automaticHOTEffectForState(b.StateID)
			}
			out = append(out, buffEffectWire{
				Side: string(f.Side), Pos: f.Position, EffectID: wireEffect,
				Param1: float32(actualRegen), Param2: float32(f.HP), Param3: float32(f.Shield),
			})
		}
	}
	if hpLostToDot && f.reviveSeq == life {
		e.removeDowntimeOnDamageLocked(f)
	}
	return out
}

// periodicHealBase caps a periodic heal to the missing HP using int64
// arithmetic to avoid overflow at int32 boundaries.
func periodicHealBase(hp, maxHP, gain int32) int32 {
	if gain <= 0 {
		return 0
	}
	missing := int64(maxHP) - int64(hp)
	if missing <= 0 {
		return 0
	}
	if int64(gain) > missing {
		gain = int32(missing)
	}
	return gain
}

// resolveFatalOutcomeLocked 在 HP 已被夹到 0 的死亡判定点消费不屈/急救两类
// BuffstateData.bsInfluence 类别（t10）：
//   - 5004 不屈：「不会死亡，受到致命伤害会以1点生命值存活」——HP=1、IsDead=false，
//     不屈 buff 保留（desc 是持续性语义，无一次性列，全表 21 行无一例外）。
//   - 5002 急救：「死亡时，将会以30%生命值复活」——以 MaxHP*30/100 复活并**移除**
//     该急救 buff 实例（一次性触发；全表 9 行可解析值全部=30%，见 t10 审计）。
//
// 非死亡路径（HP>0）原样返回，零开销。wire 特效由调用方决定是否入队。
// 调用方必须持有 e.mu。
func (e *CombatEngine) resolveFatalOutcomeLocked(f *CombatFighter) {
	if f == nil || f.HP > 0 || !f.IsDead {
		return
	}
	// All successful fatal returns share this post-transition aura refresh.
	// Confirmed deaths trigger Rogue 104001 rotation to the next living ally in pos 1..4.
	defer func() {
		if !f.IsDead && f.HP > 0 {
			e.refreshSupportRogueAuraForReviveLocked(f)
		} else if f.IsDead {
			e.rogueOnFighterDiedLocked(f)
		}
	}()
	// t249：15007582 致命承接（恢复 1 点生命 + 不屈 dur 回合；已有不屈走下面 5004 分支）。
	if e.t249LethalBlackFoxLocked(f) {
		return
	}
	if e.phase3bLethal15007585Locked(f) {
		return
	}
	if e.wave2NpALethal15006692Locked(f) {
		return
	}
	if e.wave2NpBLethalMorphProtectLocked(f) {
		return
	}
	// t114 G7：胡桃热血（15007404）致命回 1 点 + 不屈 1 回合（9/8/7…轮限次）。
	if e.t114GutsReturnLocked(f) {
		return
	}
	// B03-G01（lane01/t2）：梅瑞 S2 泡影致死拦截（HP 锁 1 + 解除回血 + 普攻追加）。
	if e.b03MeiLethalLocked(f) {
		return
	}
	// SP 北斗 S3 RANK6（15019110）：致命恢复 1 点生命 + 不屈 1 回合 + 重置都牟刈之刃 CD（7 回合间隔）。
	if e.spBeidouLethalIndomLocked(f) {
		return
	}
	if _, ok := e.buffStateInfluenceLocked(f, IsImmortalInfluence); ok {
		f.HP = 1
		f.IsDead = false
		return
	}
	// HERO-P0-03：SP 妮欧致命「回归战场」（15000402/05..10）排在〈不屈〉之后，
	// 避免持有不屈时白耗 6 回合被动 CD，并在内部严格服从核心破坏、复归禁止与被动封禁。
	if !e.rogueForbidsReviveLocked(f) && e.t114LethalReturnLocked(f) {
		return
	}
	// t114 G19 + Phase1B P1-6：核心破坏标记、敌方存活〈复归禁止〉(5007) 或 Rogue 104001 均拦截急救自动复活；
	// 急救回血基数使用 EffectiveMaxHP()。
	if _, ok := e.buffStateInfluenceLocked(f, IsFirstAidInfluence); ok && !f.T114CoreBroken && !e.rogueForbidsReviveLocked(f) && !e.enemyHasReviveBanLocked(f.Side) {
		healed := int32(float64(f.EffectiveMaxHP()) * 0.30)
		if healed < 1 {
			healed = 1
		}
		e.resetRevivedFighterLocked(f, healed)
		e.wbFieldRuleOnEmergencyReviveLocked(f)
		e.wbFieldRuleOnReviveLocked(f)
	}
}

func (e *CombatEngine) tickAutomaticStatusDOTLocked(f *CombatFighter) []buffEffectWire {
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return nil
	}
	var out []buffEffectWire
	// t46-downtime：机制类状态 DOT（烧伤/腐蚀/感电…）扣血同样解除宕机；同样循环外改 f.Buffs。
	hpLostToAutoDot := false
	autoBuffs := append([]*CombatBuff(nil), f.Buffs...)
	life := f.reviveSeq
	for _, b := range autoBuffs {
		if f.IsDead || f.reviveSeq != life {
			break
		}
		if b == nil || b.Duration < 0 || b.EffectID != 0 || b.TickValue != 0 || isHOTBuffState(b.StateID) {
			continue
		}
		damage, ok := automaticStatusDOTDamage(f, b)
		if !ok {
			continue
		}
		loss := damage
		if loss > f.HP {
			loss = f.HP
		}
		// t71：机制类状态 DOT（烧伤/腐蚀/感电…）同样是伤害，免伤立场内归零，
		// 不置 hpLostToAutoDot、不派发 HP-loss wire。
		if e.supportDamageImmuneLocked(f) {
			continue
		}
		// t80：普通无敌（bsInfluence=5001）同样覆盖机制类状态 DOT（烧伤/腐蚀/感电…）：
		// 不置 hpLostToAutoDot、不派发 HP-loss wire、不触发致死链。
		if e.damageNullifiedLocked(f) {
			continue
		}
		hpBeforeAutoDot := f.HP
		lifeBeforeAutoDot := f.Life
		e.recordPeriodicDamageLocked(b, f, loss)
		f.HP = settleDamage(f.HP, loss).After
		hpLostToAutoDot = true
		wireHP := f.HP
		morphedOnAutoDot := false
		if f.HP <= 0 {
			f.HP = 0
			wireHP = 0
			wasAlive := !f.IsDead
			f.IsDead = true
			// t12/C2：机制类状态 DOT（烧伤/腐蚀/感电）致死同上——历史漏登记与漏派发。
			counted := e.registerKillLocked(f, wasAlive)
			e.finishDeathLocked(f, wasAlive, counted)
			if !f.IsDead && f.Life == lifeBeforeAutoDot {
				// B18: 自动状态 DOT（腐蚀/烧伤/感电）致死被 5004 不屈或 wave2NpBLethalMorphProtectLocked
				// 钳在 HP=1 时立刻触发 Boss 变身，避免 1-HP 软锁。
				morphedOnAutoDot = e.wave2NpBCheckLethalProtectMorphLocked(f, nil, nil)
				wireHP = f.HP
			}
		}
		// t2：机制类状态 DOT 的 wire 只承担 HP-loss/血条刷新，不能借用
		// 51000101（beFloatText「分摊」）。状态本身的「烧伤/腐蚀/感电」
		// 由 BuffstateData.bsFloatText 在施加时播放，逐跳不再显示错误文案。
		tickEffect := automaticDOTEffectForState(b.StateID)
		damageTrace{
			Engine: e, Source: "dot", Target: f, BuffID: b.StateID,
			Raw: loss, HpBefore: hpBeforeAutoDot, HpAfter: f.HP,
		}.emit()
		out = append(out, buffEffectWire{
			Side: string(f.Side), Pos: f.Position, EffectID: tickEffect,
			Param1: float32(loss), Param2: float32(wireHP), Param3: float32(f.Shield),
		})
		if morphedOnAutoDot {
			break // 变身已清除全部减益，跳过后续已被驱散的 DOT
		}
	}
	if hpLostToAutoDot && f.reviveSeq == life {
		e.removeDowntimeOnDamageLocked(f)
	}
	return out
}

var (
	dotHotValueMissingLogged sync.Map
	statusDOTValuesMu        sync.RWMutex
	statusDOTValues          = map[int32]int32{}
)

const (
	automaticHOTEffectClean int32 = 51999004 // BuffeffectData 中 beInfluence=3、beFloatType=0、无 beFloatText
	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-10:
	// BuffstateData[150980101] sits in bsInfluence=10003 (Burn bucket) but carries
	// buffItemShow=50999801 (腐蚀), bsIcon="buff_parasite", bsFloatText="buffstate_text_50999901".
	// Explicitly resolve it as Corrosion (5% target EffectiveMaxHP, ignoring damage reduction).
	buffStateCorrosion150980101 int32 = 150980101
)

func automaticHOTEffectForState(stateID int32) int32 {
	return automaticHOTEffectClean
}

// SetDotHotValueForTest 供定向测试登记状态数值（生产代码保持表为空）。
func SetDotHotValueForTest(stateID int32, value int32) {
	statusDOTValuesMu.Lock()
	defer statusDOTValuesMu.Unlock()
	if value <= 0 {
		delete(statusDOTValues, stateID)
		dotHotValueMissingLogged.Delete(stateID)
		return
	}
	statusDOTValues[stateID] = value
}

// ResetDotHotValueMissingLoggedForTest 供测试清除日志去重标记。
func ResetDotHotValueMissingLoggedForTest(stateID int32) {
	dotHotValueMissingLogged.Delete(stateID)
}

// IsDotHotValueMissingLoggedForTest 供测试断言是否已打缺失日志。
func IsDotHotValueMissingLoggedForTest(stateID int32) bool {
	_, seen := dotHotValueMissingLogged.Load(stateID)
	return seen
}

func automaticStatusDOTDamage(target *CombatFighter, buff *CombatBuff) (int32, bool) {
	if target == nil || buff == nil || isHOTBuffState(buff.StateID) {
		return 0, false
	}
	statusDOTValuesMu.RLock()
	val, hasVal := statusDOTValues[buff.StateID]
	statusDOTValuesMu.RUnlock()
	if hasVal && val > 0 {
		return val, true
	}

	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-10:
	// Treat BuffstateData[150980101] unambiguously as Corrosion (5% target MaxHP, ignoring
	// damage reduction) matching its player-facing buffItemShow=50999801 / bsIcon="buff_parasite",
	// never Burn (ATK-based), even if config lookup is unavailable in minimal fixtures.
	if buff.StateID == buffStateCorrosion150980101 {
		maxHP := target.EffectiveMaxHP()
		if maxHP <= 0 {
			return 0, false
		}
		damage := int32(float64(maxHP) * 0.05)
		if damage < 1 {
			damage = 1
		}
		return damage, true
	}

	// t6：数据化口径优先 —— 读该状态**自己的** Itemshow 原文（config.DOTProfileForState）。
	// 改前只认 3 个写死常量，同族其余 277/309 行一律 0 伤害；全表映射后按原文结算，
	// 并修正两族与常量不一致的口径（50999806 怜悯=当前生命值18%、50451110 裂电激雷=攻击力45%）。
	// 解析不出时返回 false，落回下面的既有常量分支（fail-open，行为与改前一致）。
	if dmg, ok := automaticStatusDOTDamageFromProfile(target, buff); ok {
		return dmg, true
	}

	switch buff.StateID {
	case buffStateCorrosion:
		maxHP := target.EffectiveMaxHP()
		if maxHP <= 0 {
			return 0, false
		}
		damage := int32(float64(maxHP) * 0.05)
		if damage < 1 {
			damage = 1
		}
		return damage, true
	case buffStateBurn, buffStateElectric, rogueStateBurnUnchanging, rogueStateElectricInfectDot:
		if buff.SourceAtkSnapshot <= 0 {
			return 0, false
		}
		rate := 0.60
		if buff.StateID == buffStateElectric || buff.StateID == rogueStateElectricInfectDot {
			rate = 0.30
		}
		effectiveDef := float64(target.EffectiveDef()) * 0.30 // ignore 70% DEF
		mitigation := DefenseMitigation(effectiveDef)
		damage := FinalizeMitigatedDamage(float64(buff.SourceAtkSnapshot)*rate*mitigation, RoundTrunc, false)
		// t26/B-2：受伤减轻（itemshow 50999511）对电击/烧伤生效，与技能伤害同口径
		// （×800/1000，最低 1，多状态只生效一次）。文案依据：
		//   电击 50999802「回合开始时，造成攻击力30%的伤害，无视70%的防御力」
		//   烧伤 50999803「回合开始时，造成攻击力60%的伤害，无视70%的防御力」
		//   —— 两者都只声明无视防御，未声明无视减伤状态；只有腐蚀 50999801 明写
		//   「无视减伤状态」，因此上面 corrosion 分支不加这段（保持无视）。
		// 「无视70%防御」已由 effectiveDef*0.30 表达，与减伤乘区互不影响。
		if damage > 0 && fighterHasDamageReductionBuff(target) {
			damage = ApplyFlatDamageReduction800(damage, false)
		}
		if damage < 1 {
			damage = 1
		}
		return damage, true
	}

	// t22/B9：族判定：若属于腐蚀/烧伤/电击/HOT族但无配表数值，记录一次性日志，不产生 wire 也不造成伤害
	if isDOTOrHOTBuffState(buff.StateID) {
		if _, seen := dotHotValueMissingLogged.Load(buff.StateID); !seen {
			dotHotValueMissingLogged.Store(buff.StateID, struct{}{})
			log.Printf("[Combat] DOT/HOT数值待取证 stateID=%d（配表无数值列；状态照挂，结算值 0）", buff.StateID)
		}
		return 0, false
	}

	return 0, false
}

// TickActorBuffSettlement 仅结算当前行动者的 DOT/HOT（角色自身行动回合结算语义）。
func (e *CombatEngine) TickActorBuffSettlement(actor *CombatFighter) []buffEffectWire {
	if e == nil || actor == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.SkillFWLiveLocked().SettleActorStatusesLocked(actor)
}

// tickFighterBuffsLocked 递减单个角色的 buff 剩余持续时间，到期移除。
// 调用方必须持有 e.mu 互斥锁。
func (e *CombatEngine) tickFighterBuffsLocked(f *CombatFighter) []string {
	return e.tickFighterBuffsExcludingSeqLocked(f, 0, 0)
}

// tickFighterBuffsExcludingSeqLocked 与 tickFighterBuffsLocked 同口径，但跳过
// Application.Seq 落在 (excludeSeqStart, excludeSeqEnd] 区间内的状态——用于在
// 同一次 6019 RunActorRoundEndLocked 中，防止 Slot 1 "turn-end" 刚挂上的 1T/2T 状态
// 立刻被 Slot 3 自吞噬。
func (e *CombatEngine) tickFighterBuffsExcludingSeqLocked(f *CombatFighter, excludeSeqStart, excludeSeqEnd uint64) []string {
	return e.advanceFighterBuffsLocked(f, excludeSeqStart, excludeSeqEnd, nil)
}

// Count actual decrements in the same pass as expiry. A skipped instance,
// nil slot or later reaction must not be counted as a clock transition.
func (e *CombatEngine) advanceFighterBuffsLocked(f *CombatFighter, excludeSeqStart, excludeSeqEnd uint64, out *SkillFWLifecycleOutcome) []string {
	return e.advanceStatusDurationsLocked(f, excludeSeqStart, excludeSeqEnd, out, nil)
}

// Only a live owner turn has a start boundary. Whole-battle and offline clocks
// deliberately operate without one.
func (e *CombatEngine) advanceStatusDurationsLocked(f *CombatFighter, excludeSeqStart, excludeSeqEnd uint64, out *SkillFWLifecycleOutcome, turn *SkillFWLiveRuntime) []string {
	if f != nil {
		defer e.tickSupportRogueShieldsLocked(f, out)
		defer e.rogueOnActorTurnEndTickLocked(f)
		defer e.part04OnActorTurnEndLocked(f)
		if e.CurrentActor == f {
			defer e.wbFieldRuleOnActorTurnEndLocked(f)
		}
	}
	if f == nil || len(f.Buffs) == 0 {
		return nil
	}
	var logs []string
	expiredShield := false
	expiredStun := false
	kept := f.Buffs[:0]
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		// A status applied after its owner's start could not tick yet. Consume
		// any existing skip at this same boundary, never on a second turn.
		if turn != nil && turn.afterPeriodicStart(f, b.Application.Seq) && b.periodicAtOwnerStart() {
			b.SkipFirstTick = false
			kept = append(kept, b)
			continue
		}
		if excludeSeqEnd > excludeSeqStart && b.Application.Seq > excludeSeqStart && b.Application.Seq <= excludeSeqEnd {
			kept = append(kept, b)
			continue
		}
		paused := b.Uses > 0 || rogueIs104001StandbyState(b.StateID)
		step := stepStatusClock(b.Duration, b.SkipFirstTick, paused, b.Duration > 0)
		b.SkipFirstTick = false
		beforeDuration := b.Duration
		b.Duration = step.remaining
		if e.observations != nil && !step.expired && beforeDuration > 0 {
			reason := "tick"
			if paused {
				reason = "paused"
			} else if b.Duration == beforeDuration {
				reason = "skip_first"
			}
			e.observeBuffLocked(reason, f, b, "clock=turn")
		}
		step.record(out)
		if !step.expired {
			kept = append(kept, b)
			continue
		}
		expiredShield = expiredShield || isShieldBuffState(b.StateID)
		expiredStun = expiredStun || b.StateID == t35StunStateID
		logs = append(logs, "expired side="+string(f.Side)+" pos="+itoa32(f.Position)+" buff="+itoa32(b.StateID))
		e.logBuffEventLocked("expire", f, b, "")
		e.forgetBuffLocked(b)
	}
	f.Buffs = kept
	t85SyncFrozenStacks(f)
	// t13/B4：护盾 buff 到期后必须把盾量收回 —— 否则 CombatFighter.Shield 会
	// 作为「幽灵护盾」永久吸收伤害（客户端 6016 的 currentroundactor.shield
	// 每回合都会把它重新画出来）。syncShieldAfterBuffLossLocked 只认护盾族，
	// 其它 buff 的到期不影响盾量。
	if expiredShield {
		e.syncShieldAfterBuffLossLocked(f)
	}
	if expiredStun {
		e.phase3bS02OnStunExpiredLocked(f)
	}
	return logs
}

// syncShieldAfterBuffLossLocked 按「仍存活的护盾 buff」重算盾量。
//
// 语义：客户端只有一个 self.shield 标量（CombatActorBase.lua:163/183/425），
// 因此服务端也维护单一标量；取各护盾 buff 记账值（TickValue，施加时写入、
// 受击时同步扣减）中的最大值，并把它当作盾量上限收敛 —— 这是「护盾过期后
// 继续吸收伤害」这一幽灵护盾缺陷的修复点。
func (e *CombatEngine) syncShieldAfterBuffLossLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	best := int32(0)
	for _, b := range f.Buffs {
		if b == nil || !isShieldBuffState(b.StateID) {
			continue
		}
		v := b.TickValue
		if v > f.Shield {
			v = f.Shield
		}
		if v > best {
			best = v
		}
	}
	e.clipSupportRogueShieldsLocked(f)
	if sourceBest := f.supportRogueShieldBest(); sourceBest > best {
		best = sourceBest
	}
	// 只回收 buff 背书的那一部分：nonBuff 是 SkillFW 直接盾增量等不挂状态护盾的存量
	//（51300003 现已走 ShieldBuffSpec 计入背书层），必须原样保留，避免到期重算一并抹掉。
	old := f.Shield
	f.replaceShieldBacking(best)
	want := f.Shield
	if want != old {
		log.Printf("[Combat] %s 护盾收敛 side=%s pos=%d %d -> %d",
			combatLogCtx(e), f.Side, f.Position, old, want)
		e.logShieldEventLocked("sync", f, old, want, 0, "expire_sync")
		if !f.IsDead {
			// 客户端 RefreshBuffShow / FinalShield=0 均不覆写 self.shield，须推伪效果 -1 (Param1=want)；
			// 已死亡单位只收敛内存不发 -1（DisplayBuffEffectList 不判死，会对已死单位调用 RefreshHpBar）。
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(f.Side),
				Pos:      f.Position,
				EffectID: PseudoBuffEffectShield,
				Param1:   float32(want),
			})
		}
	}
}

// clipShieldBuffsLocked 在受击吸收后把护盾 buff 的记账值压到当前真实盾量，
// 保证「吸收 → 到期重算」不会把已经消耗掉的盾量复活。
func (e *CombatEngine) clipShieldBuffsLocked(f *CombatFighter) {
	if f == nil {
		return
	}
	e.clipSupportRogueShieldsLocked(f)
	for _, b := range f.Buffs {
		if b == nil || !isShieldBuffState(b.StateID) {
			continue
		}
		if b.TickValue > f.Shield {
			b.TickValue = f.Shield
		}
	}
	if f.ShieldBuffBacked > f.Shield {
		f.ShieldBuffBacked = f.Shield
	}
}

// purgeBrokenShieldBuffsLocked 在破盾（f.Shield <= 0）后清除已耗尽的护盾 buff，
// 避免破盾后客户端继续残留 0 值护盾图标或误判「处于护盾状态」。
func (e *CombatEngine) purgeBrokenShieldBuffsLocked(f *CombatFighter, reason string) {
	if f == nil || f.Shield > 0 || len(f.Buffs) == 0 {
		return
	}
	kept := f.Buffs[:0]
	for _, b := range f.Buffs {
		if b != nil && isShieldBuffState(b.StateID) && b.TickValue <= 0 {
			e.logBuffEventLocked("remove", f, b, "shield_broken:"+reason)
			e.forgetBuffLocked(b)
			continue
		}
		kept = append(kept, b)
	}
	for i := len(kept); i < len(f.Buffs); i++ {
		f.Buffs[i] = nil
	}
	f.Buffs = kept
	f.ShieldBuffBacked = 0
}

// absorbShieldLocked 统一护盾吸收入口：按 min(dmg, f.Shield) 扣减护盾、同步裁剪
// 护盾 buff 账本与 ShieldBuffBacked，破盾时清除已耗尽护盾 buff，并写出 [SHIELD] absorb 轨迹日志。
func (e *CombatEngine) absorbShieldLocked(f *CombatFighter, dmg int32, label string) (absorbed, remain int32) {
	if f == nil || dmg <= 0 || f.Shield <= 0 {
		return 0, dmg
	}
	before := f.Shield
	split := splitShield(before, dmg)
	f.Shield = split.ShieldAfter
	e.clipShieldBuffsLocked(f)
	if f.Shield <= 0 {
		e.purgeBrokenShieldBuffsLocked(f, label)
	}
	e.logShieldEventLocked("absorb", f, before, f.Shield, 0, label)
	return split.Absorbed, split.Remaining
}

// stripShieldsLocked 显式除罩（15000802 / 菲蒂 S3 / SkillFWFieldShieldStrip）：
// 移除全部可解除的护盾状态（bsInfluence==5099 且非免疫罩 50999751）、清除己方支援变体盾
// 与非 buff 背书护盾层（nonBuff），并将 f.Shield / f.ShieldBuffBacked 收敛为剩余不可解护盾
// 的最大值；若盾量变化且单位存活，仅下发一条 PseudoBuffEffectShield(-1, Param1=best) 同步客户端。
func (e *CombatEngine) stripShieldsLocked(f *CombatFighter, reason string) bool {
	if f == nil || f.IsDead {
		return false
	}
	oldShield := f.Shield
	removedBuff := false
	if len(f.Buffs) > 0 {
		var kept []*CombatBuff
		for i, b := range f.Buffs {
			if b != nil && isShieldBuffState(b.StateID) && !isUnchangingBuffState(b.StateID) {
				if kept == nil {
					kept = make([]*CombatBuff, i, len(f.Buffs)-1)
					copy(kept, f.Buffs[:i])
				}
				removedBuff = true
				if e != nil {
					e.logBuffEventLocked("remove", f, b, reason)
					e.forgetBuffLocked(b)
				}
				continue
			}
			if kept != nil {
				kept = append(kept, b)
			}
		}
		if removedBuff {
			f.Buffs = kept
		}
	}
	if len(f.supportRogueShields) > 0 {
		keptSupport := make([]supportRogueShield, 0, len(f.supportRogueShields))
		for _, s := range f.supportRogueShields {
			if supportRogueShieldOwned(s) {
				continue
			}
			keptSupport = append(keptSupport, s)
		}
		f.supportRogueShields = keptSupport
	}
	best := int32(0)
	for _, b := range f.Buffs {
		if b == nil || !isShieldBuffState(b.StateID) {
			continue
		}
		v := b.TickValue
		if v > oldShield {
			v = oldShield
		}
		if v > best {
			best = v
		}
	}
	f.Shield = best
	f.ShieldBuffBacked = best
	if best != oldShield && e != nil {
		log.Printf("[Combat] %s 护盾解除 side=%s pos=%d %d -> %d",
			combatLogCtx(e), f.Side, f.Position, oldShield, best)
		e.logShieldEventLocked("strip", f, oldShield, best, 0, reason)
		if !f.IsDead {
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(f.Side),
				Pos:      f.Position,
				EffectID: PseudoBuffEffectShield,
				Param1:   float32(best),
			})
		}
	}
	return removedBuff || best != oldShield
}

// TickActorBuffs 递减指定行动者自身的 buff 剩余持续时间，到期移除。
func (e *CombatEngine) TickActorBuffs(actor *CombatFighter) []string {
	if e == nil || actor == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	logs := e.SkillFWLiveLocked().TickActorBuffsLocked(actor)
	if e.CurrentActor != actor {
		e.wbFieldRuleOnActorTurnEndLocked(actor)
	}
	return logs
}

// TickBuffs 回合结束时递减所有 buff 的剩余回合，返回到期日志。
//
// 契约（t28-F5 已钉死，与 PercentBuffSpec/BuffSpec 构造一致）：
//   - Duration > 0：剩余回合数，每 tick 减 1，**减到 0 的那一 tick 移除并记日志**；
//   - Duration <= 0（0 或负数）：**永久 buff**，既不递减也不移除。
//
// PercentBuffSpec(..., duration=0, ...) 造出来的正是永久 buff（排异 50503000 就是它）。
func (e *CombatEngine) TickBuffs() []string {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.SkillFWLiveLocked().TickBattleBuffsLocked()
}

// ClearBuffs 战斗结束/换场时清空所有 buff 与待发特效。
func (e *CombatEngine) ClearBuffs() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.SkillFWLiveLocked().ClearStatusesLocked(0)
}

func (e *CombatEngine) clearBuffsLocked() {
	e.clearBuffsKeepLocked(0)
}

// clearBuffsKeepLocked 清空所有 buff，但保留 StateID == keepStateID 的实例。
// keepStateID <= 0 表示全清（普通换场/战斗结束）。
//
// t55（t40 §6 边界统一）：换波（AdvanceWave）与换 battleId（LoadBattle）必须
// **保留排异减益 50503000** —— 排异的 weary 已被推进到 -1（表示"已生效"），
// 若这里把 buff 一起清掉就会出现「weary 恒 -1 但 -50% 消失」的 t34 遗留缺陷。
// 保留时把 IsNew 置 false：换场不是"新施加"，禁止客户端重播施加特效。
func (e *CombatEngine) clearBuffsKeepLocked(keepStateID int32) {
	clearSide := func(m map[int32]*CombatFighter) {
		for _, f := range m {
			if f == nil {
				continue
			}
			f.supportRogueShields = nil
			if keepStateID <= 0 || len(f.Buffs) == 0 {
				f.Buffs = nil
				f.FrozenStacks = 0
				// t13/B4：换场/战斗结束清 buff 时盾量与记账一并归零，
				// 否则下一场第一帧 6014/6016 会把上一场的盾重新画出来。
				f.Shield = 0
				f.ShieldBuffBacked = 0
				continue
			}
			kept := make([]*CombatBuff, 0, len(f.Buffs))
			for _, b := range f.Buffs {
				if b == nil || b.StateID != keepStateID {
					continue
				}
				b.IsNew = false
				kept = append(kept, b)
			}
			if len(kept) == 0 {
				f.Buffs = nil
			} else {
				f.Buffs = kept
			}
			t85SyncFrozenStacks(f)
			// 保留路径（排异 50503000）：换场/LoadBattle 清场时非护盾保留白名单，
			// 必须将 Shield 与 ShieldBuffBacked 全部清零，避免 nonBuff 盾量跨战泄漏。
			if !isShieldBuffState(keepStateID) {
				f.Shield = 0
				f.ShieldBuffBacked = 0
			} else {
				e.syncShieldAfterBuffLossLocked(f)
			}
		}
	}
	clearSide(e.Players)
	clearSide(e.Enemies)
	e.pendingEffects = nil
	e.stagePreEffects = nil
	e.stagePreStates = nil
	e.stagePostEffects = nil
	e.stagePostStates = nil
}

// ConsumePendingBuffEffects 取走本轮累积的 buff 特效（下发给 6016 preparebelist 后调用）。
func (e *CombatEngine) ConsumePendingBuffEffects() []buffEffectWire {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	out := e.pendingEffects
	e.pendingEffects = nil
	return out
}

// PeekPendingBuffEffects 只读当前攒下的 buff 特效（供 BuildRoundStartPush 使用）。
func (e *CombatEngine) PeekPendingBuffEffects() []buffEffectWire {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if len(e.pendingEffects) == 0 {
		return nil
	}
	return append([]buffEffectWire(nil), e.pendingEffects...)
}

// ClearBuffNewFlags 把本方所有单位的 IsNew 复位（showbufflist 下发过一次后）。
func (e *CombatEngine) ClearBuffNewFlags() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range m {
			if f == nil {
				continue
			}
			for _, b := range f.Buffs {
				if b != nil {
					b.IsNew = false
				}
			}
		}
	}
}

// BuffDebugSummary 供日志/测试使用：side:pos=buff1,buff2。
func (e *CombatEngine) BuffDebugSummary() []string {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	var out []string
	collect := func(m map[int32]*CombatFighter) {
		for _, pos := range combatPositions() {
			f, ok := m[pos]
			if !ok || len(f.Buffs) == 0 {
				continue
			}
			line := string(f.Side) + ":" + itoa32(f.Position) + "="
			for i, b := range f.Buffs {
				if b == nil {
					continue
				}
				if i > 0 {
					line += ","
				}
				line += itoa32(b.StateID) + "(" + itoa32(b.Duration) + ")"
			}
			out = append(out, line)
		}
	}
	collect(e.Players)
	collect(e.Enemies)
	return out
}

// itoa32 轻量整数转字符串（避免为日志引入 strconv 依赖扩散）。
func itoa32(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [11]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// automaticStatusDOTDamageFromProfile 用配表原文口径结算一跳 DOT（t6）。
//
// 真源：BuffstateData.buffItemShow → ItemshowData.description（见 config/buff_dot_profile.go）。
// 支持三种基量：目标最大生命值 / 目标当前生命值 / 施加时攻击力快照。
// 「无视减伤状态」按原文决定是否吃受伤减轻；「无视N%的防御力」按原文数值折算减免。
// 返回 false 表示本条没有可用原文口径，调用方回落到既有常量分支。
func automaticStatusDOTDamageFromProfile(target *CombatFighter, buff *CombatBuff) (int32, bool) {
	if target == nil || buff == nil {
		return 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	prof, ok := mgr.DOTProfileForState(buff.StateID)
	if !ok || prof.Permille <= 0 {
		return 0, false
	}
	rate := float64(prof.Permille) / 1000.0
	var damage int32
	switch prof.Basis {
	case config.DOTBasisTargetMaxHP:
		maxHP := target.EffectiveMaxHP()
		if maxHP <= 0 {
			return 0, false
		}
		damage = int32(float64(maxHP) * rate)
	case config.DOTBasisCurrentHP:
		// 「当前生命值」= 结算这一跳之前的血量（先算后扣，与逐跳累计一致）。
		if target.HP <= 0 {
			return 0, false
		}
		damage = int32(float64(target.HP) * rate)
	case config.DOTBasisAtk:
		if buff.SourceAtkSnapshot <= 0 {
			return 0, false
		}
		ignore := prof.IgnoreDef
		if ignore < 0 {
			ignore = 0
		}
		if ignore > 1000 {
			ignore = 1000
		}
		effDef := float64(target.EffectiveDef()) * (1.0 - float64(ignore)/1000.0)
		mitigation := DefenseMitigation(effDef)
		damage = FinalizeMitigatedDamage(float64(buff.SourceAtkSnapshot)*rate*mitigation, RoundTrunc, false)
	default:
		return 0, false
	}
	// t26/B-2 口径保留：只有原文写「无视减伤状态」的族（腐蚀 50999801）不吃受伤减轻；
	// 电击/烧伤原文只写「无视70%的防御力」，仍受受伤减轻影响（×800/1000，最低 1）。
	//
	// 【t28 · 实现假设，不是原版证据】
	// 怜悯 50999806 原文：「…造成目标当前生命值18%的伤害，将被视为一种腐蚀状态判定」。
	// 「视为腐蚀判定」有两种读法：
	//   读法 A（当前实现）：只影响状态归类与后续判定（引爆/可否解除等），伤害结算仍按本状态
	//     自己的原文——本状态原文没有「无视减伤状态」，因此吃受伤减轻（1800 → 1440）。
	//   读法 B：既然"视为腐蚀"，也应继承腐蚀的「无视减伤状态」（1800）。
	// 现有原版材料（Itemshow 50999806 全文、该族 12 行 BuffstateData、BuffeffectData 无减伤字段）
	// 不足以裁决；故此处显式标为实现假设，由 TestFullSkillNumericDOTIgnoreCutFollowsText 冻结，
	// 一有新的客户端消费侧证据即改。记录位置：FIXED_EFFECTS.csv note、IMPLEMENTATION.md §10。
	if damage > 0 && !prof.IgnoreCut && fighterHasDamageReductionBuff(target) {
		damage = ApplyFlatDamageReduction800(damage, false)
	}
	if damage < 1 {
		damage = 1
	}
	return damage, true
}

// Only the old player formation crosses a physical PvE wave boundary.
// Battle entry, packet reconstruction and a rejected AdvanceWave never call this.
func (e *CombatEngine) advanceWaveStatusesLocked() {
	for _, pos := range combatPositions() {
		f := e.Players[pos]
		if f == nil || f.IsDead {
			continue
		}
		kept := f.Buffs[:0]
		shieldExpired := false
		for _, b := range f.Buffs {
			if b == nil {
				continue
			}
			// Enemies leave the map. An old taunt must not target the new occupant.
			if b.SourceSide == SideEnemy && b.SourcePos > 0 {
				b.detachedSourcePos, b.SourcePos = b.SourcePos, 0
			}
			if b.Duration > 0 && b.Uses <= 0 && !rogueIs104001StandbyState(b.StateID) {
				b.SkipFirstTick = false
				b.Duration--
				if b.Duration == 0 {
					shieldExpired = shieldExpired || isShieldBuffState(b.StateID)
					e.logBuffEventLocked("expire", f, b, "clock=wave")
					e.forgetBuffLocked(b)
					continue
				}
				e.logBuffEventLocked("tick", f, b, "clock=wave")
			}
			kept = append(kept, b)
		}
		clear(f.Buffs[len(kept):])
		f.Buffs = kept
		t85SyncFrozenStacks(f)
		if len(f.supportRogueShields) > 0 {
			// These are timed effects, not support units. Do not alter Active,
			// holding costs, assist strikes, or the floating support schedule.
			for i, s := range f.supportRogueShields {
				if supportRogueShieldOwned(s) {
					f.supportRogueShields[i].SkipFirstTick = false
				}
			}
			e.tickSupportRogueShieldsLocked(f, nil)
		}
		if shieldExpired {
			e.syncShieldAfterBuffLossLocked(f)
		}
	}
	// 6014 replaces every unit's shield. Never play obsolete absolute values
	// after this snapshot, including values belonging to a replaced enemy.
	kept := e.pendingEffects[:0]
	for _, w := range e.pendingEffects {
		if w.EffectID != PseudoBuffEffectShield {
			kept = append(kept, w)
		}
	}
	e.pendingEffects = kept
}

// Opening sacrifices bypass damage. Clear even undispellable shield layers,
// without emitting an absorb or dispel, before recording the boundary death.
func (e *CombatEngine) clearSacrificeShieldsLocked(f *CombatFighter) {
	e.removeFighterBuffsLocked(f, "opening_sacrifice", func(b *CombatBuff) bool {
		return b != nil && isShieldBuffState(b.StateID)
	})
	f.Shield, f.ShieldBuffBacked = 0, 0
	f.supportRogueShields = nil
}
