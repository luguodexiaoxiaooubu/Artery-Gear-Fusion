package combat

import (
	"regexp"
	"strings"

	"server/config"
)

func (e *CombatEngine) ensureDamageTelLocked() *DamageTelemetry {
	if e.DamageTel == nil {
		e.DamageTel = NewDamageTelemetry()
	}
	return e.DamageTel
}

// CollectDamageRecords 导出本场战斗全员伤害明细遥测（t8）。
// 包含造成伤害、受击承伤、恢复生命与最终阵亡标记，按 (Type, Pos, ID) 升序排重输出。
func (e *CombatEngine) CollectDamageRecords() []FighterDamageRecord {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.DamageTel == nil {
		return nil
	}
	for _, p := range e.Players {
		if p != nil {
			e.DamageTel.UpdateDead(p, p.IsDead)
		}
	}
	for _, en := range e.Enemies {
		if en != nil {
			e.DamageTel.UpdateDead(en, en.IsDead)
		}
	}
	return e.DamageTel.Collect()
}

// currentWaveLocked 返回 6014 下发的波次号（1 基），调用方必须已持有 e.mu。
//
// 兜底为 1：客户端用 changeSide.wave 同时做 UI 计数和
// enemyWavelist[wave] 的索引，下发 0/负值会取到 nil 表行（spine 资源缺失）。
func (e *CombatEngine) currentWaveLocked() int32 {
	if e.Wave < 1 {
		return 1
	}
	return e.Wave
}

func (e *CombatEngine) teamForSideLocked(side UnitSide) map[int32]*CombatFighter {
	if side == SideEnemy {
		return e.Enemies
	}
	return e.Players
}

func (e *CombatEngine) hasLivingTeamDebuffLocked(side UnitSide) bool {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, actor := range e.teamForSideLocked(side) {
		if actor == nil || actor.IsDead {
			continue
		}
		for _, buff := range actor.Buffs {
			if buff == nil {
				continue
			}
			state, ok := mgr.GetBuffState(buff.StateID)
			if ok && state != nil && state.Type == 2 {
				return true
			}
		}
	}
	return false
}

func (e *CombatEngine) hasBuffInfluenceLocked(actor *CombatFighter, influence int32, positiveDurationOnly bool) bool {
	if actor == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, buff := range actor.Buffs {
		if buff == nil || (positiveDurationOnly && buff.Duration <= 0) {
			continue
		}
		state, ok := mgr.GetBuffState(buff.StateID)
		if ok && state != nil && state.Influence == influence {
			return true
		}
	}
	return false
}

func hasSkillOverview(actor *CombatFighter, overviewID int32) bool {
	if actor == nil {
		return false
	}
	for _, skill := range actor.Skills {
		if skill != nil && skill.OverviewID == overviewID {
			return true
		}
	}
	return false
}

func (e *CombatEngine) applyVeraTauntActionBarLocked(target, attacker *CombatFighter) {
	if target == nil || target.IsDead || attacker == nil || !hasSkillOverview(target, 15015702) {
		return
	}
	if e.hasBuffInfluenceLocked(attacker, 5107, true) {
		e.addProceedingLocked(target, 0.15)
	}
}

func reviveTargetPullRate(level int32) float32 {
	switch level {
	case 1, 2, 3:
		return 0.10
	case 4, 5:
		return 0.15
	case 6, 7, 8:
		return 0.20
	default:
		return 0
	}
}

func roundStartStatusPullRate(level int32) float32 {
	switch level {
	case 1:
		return 0.10
	case 2:
		return 0.12
	case 3, 4:
		return 0.14
	case 5:
		return 0.17
	case 6:
		return 0.20
	default:
		return 0
	}
}

// OnBattleStartPassives 重放超级猫球「战斗开始 / 首回合」被动与开局光环（t11 第三批），
// 内部获取 e.mu 写锁；已持锁路径必须调用 OnBattleStartPassivesLocked 或 applyBattleStartPassivesCore。
//
// 幂等：先全清本函数挂过的 buff（Label 前缀 supercat:），再按当前场况重挂，
// 因此在构建期（NewCombatEngineFromSquad / NewTrialCombatEngine）、LoadBattle 换战局、
// AdvanceWave 换波三处重复调用都安全。序章（passivesDisabled）与未佩戴单位直接跳过。
//
// 覆盖效果：
//   - 51300005「瞄准靶心！」：自身首回合结束前状态命中 +40%~80%（Duration=1，
//     自身回合结束时 TickActorBuffs 递减消失）。
//   - 51300014「铜墙铁壁！」：战斗开始时为攻击力最高的 1 名友方赋予
//     12%~24% 自身最大生命值的〈防护罩〉（2 回合）+〈免疫〉（1 回合）。
//     防护罩值走 PseudoBuffEffectShield（applyBuffLocked 同步写 f.Shield），
//     图标载体用 BuffstateData 真实行 50001320，免疫载体用 50000371。
func (e *CombatEngine) OnBattleStartPassives() {
	if e == nil || e.passivesDisabled {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.applyBattleStartPassivesCore()
}

// OnBattleStartPassivesLocked 是已持锁路径使用的战斗开始被动入口（调用方必须持有 e.mu）。
func (e *CombatEngine) OnBattleStartPassivesLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	e.applyBattleStartPassivesCore()
}

// applyBattleStartPassivesCore 无锁内核，调用方必须持有 e.mu。
func (e *CombatEngine) applyBattleStartPassivesCore() {
	if e.passivesDisabled {
		return
	}
	e.enterTextDescScopeLocked()
	defer e.exitTextDescScopeLocked()
	// 幂等：清掉本函数挂过的所有 supercat: buff（属性层随之移除），再重挂。
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil {
				continue
			}
			e.removeFighterBuffsLocked(f, "supercat_reset", func(b *CombatBuff) bool {
				return strings.HasPrefix(b.Label, "supercat:")
			})
			e.superCatResetFighterState(f)
		}
	}

	// B03-G05（t21）：合法专武替换行的战斗开始时点条款（过载充能++ / 苍晶角色速度快照）。
	// 与 supercat 被动同域：ctor/LoadBattle/AdvanceWave 都会重放本内核，函数内自带幂等清理。
	e.b03W05BattleStartLocked()

	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead || f.SuperCatBallID == 0 {
				continue
			}
			switch f.SuperCatBallID {
			case 51300005:
				// 首回合状态命中增益：Duration=1（自身回合结束递减消失）。
				// 载体用 51300005 的 buffItemShow 族真实行（状态命中纯属性，
				// 不需要图标），StateID 置 0 以免臆造不存在的 BuffstateData。
				accVary := config.GetSuperCatManager().Get51300005AccVary(f.SuperCatSkillLv)
				spec := &BuffSpec{
					StateID:  0,
					Duration: 1,
					Mods:     []AttrModifier{{Enum: config.BuffAttrAcc, Value: accVary}},
					Label:    "supercat:51300005",
				}
				if e.applyBuffLocked(f.Side, f.Position, spec) {
					f.SuperCatAccApplied = true
				}
			case 51300014:
				// 为攻击力最高的 1 名友方（含自身）上防护罩+免疫。
				target := e.highestAtkAllyLocked(f)
				if target == nil {
					continue
				}
				shieldVal := int32(float64(f.EffectiveMaxHP()) * config.GetSuperCatManager().Get51300014Shield(f.SuperCatSkillLv))
				if shieldVal < 0 {
					shieldVal = 0
				}
				// 防护罩（2 回合）：图标载体 BuffstateData 50001320，值走 PseudoBuffEffectShield。
				// t81：必须走 ShieldBuffSpec —— 盾量要同时写 TickValue（buff 层记账）
				// 与 Param1（下发 parameter1）。旧实现只手写 Param1，而
				// noteShieldGainLocked 从 buff.TickValue 取授予量（buff_apply.go:198），
				// TickValue=0 ⇒ f.Shield 恒 0 ⇒ 6014/6015/6018 的 shield 全为 0，
				// 客户端血条永远看不到这层防护罩（数值副作用丢失）。
				e.applyBuffLocked(target.Side, target.Position,
					ShieldBuffSpec(buffStateShield, 2, shieldVal, "supercat:51300014:shield"))
				// 免疫（1 回合）：BuffstateData 50000371（bsInfluence=5003）。
				e.applyBuffLocked(target.Side, target.Position, &BuffSpec{
					StateID:  buffStateImmune,
					Duration: 1,
					Label:    "supercat:51300014:immune",
				})
			default:
				e.superCatBattleStartUnitLocked(f)
			}
		}
	}

	// t43：装备机制型套装战斗开始钩子（如 1208 免疫套装 1 回合免疫）。
	e.applyEquipmentSuitPassivesCore()
	// t99：军衔（RANK）光环战斗开始钩子（AgrankData extra1=buff → BuffseverData）。
	// 放在套装之后：光环是纯属性合并层，不参与免疫/护盾等状态门禁的先后判定。
	e.applyRankAuraBuffsCore()
	// B03-G04 续接：本组战斗开始子句（15007011「战斗开始时自身叠加 1 层被动属性提升，
	// 仅能生效一次」、15007311「战斗开始时赋予自身〈隐匿〉持续 2 回合」）。
	e.b03L04OnBattleStartLocked()
	// t114 G3：15007711~15007714 战斗开始获得〈过载充能++〉（幂等重挂，见实现注释）。
	e.t114BattleStartLocked()
	// t299：纱卡布拉开战时按初始能量刷新攻击力，使开战护盾与攻击加成同步生效。
	e.t299RefreshCPAtkLocked()
	// t216 L-BATTLE：关卡开始基础能量 / 每场战斗开始额外能量 / 战斗开始推条 / 战斗开始减 CD。
	// 自带 (施放者|技能|作用域|波次) 幂等门，ctor/LoadBattle/AdvanceWave 三处重放不会双发。
	e.t216BattleStartLocked()
	// 若 t216 战初充能改变了能量，补刷一次使开战首回合前攻击力已与当前 CP 对齐。
	e.t299RefreshCPAtkLocked()
	// t103 / 15007904 觉醒首句：每场战斗开始时，使自身受到的下次攻击发生偏斜（每波幂等一次，双侧对称）。
	e.t103ApplyBattleStartDeflectLocked()
	// SkillAll battle-start / wave-start typed passive rules (emits only if already installed).
	e.applyBattleStartSkillAllLocked()
	// 22000204 / 15700284 肉鸽乌鸦 Lv3 装备防词条（幂等重挂）。
	e.applySupportRogueEquipBonusesLocked()
	// 誓约洗练条件态初刷（须在套装免疫/超猫护盾/开局被动落地之后）。
	e.oathOnBattleStartLocked()
}

// highestAtkAllyLocked 取施法者同侧攻击力（EffectiveAtk）最高的存活单位（含自身）。
// 平手取站位最小者，保证确定性。持锁调用。
func (e *CombatEngine) highestAtkAllyLocked(self *CombatFighter) *CombatFighter {
	if self == nil {
		return nil
	}
	var best *CombatFighter
	bestAtk := int32(-1)
	for _, a := range e.teamForSideLocked(self.Side) {
		if a == nil || a.IsDead {
			continue
		}
		atk := a.EffectiveAtk()
		if best == nil || atk > bestAtk || (atk == bestAtk && a.Position < best.Position) {
			best, bestAtk = a, atk
		}
	}
	return best
}

func (e *CombatEngine) applyRoundStartStatusSkillsLocked() {
	if e.roundStartAppliedTurnID == e.roundStartTurnID {
		return
	}
	e.roundStartAppliedTurnID = e.roundStartTurnID
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, actor := range skillFullSortedFightersLocked(team) {
			if actor == nil || actor.IsDead || !e.hasLivingTeamDebuffLocked(actor.Side) {
				continue
			}
			for _, slot := range skillFWLiveFighterSlots(actor) {
				skill := actor.Skills[slot]
				if skill != nil && skill.OverviewID == 15405202 && !skill.IsPassive {
					e.addProceedingLocked(actor, roundStartStatusPullRate(skill.SkillLevel))
					break
				}
			}
		}
	}
}

func (e *CombatEngine) revivableDeadAlliesLocked(actor *CombatFighter) int {
	if actor == nil {
		return 0
	}
	if e.enemyHasReviveBanLocked(actor.Side) {
		return 0
	}
	count := 0
	for _, ally := range e.teamForSideLocked(actor.Side) {
		if ally == nil || ally == actor || !ally.IsDead {
			continue
		}
		if ally.T114CoreBroken {
			continue
		}
		count++
	}
	return count
}

// --- Consolidated from passive_plain_crit.go, passive_ally_cleanse.go, enemy_passive_events.go ---

var rePlainCritPassive = regexp.MustCompile("^[[:space:]]*暴击率提升[[:space:]]*([0-9]+)[[:space:]]*%[[:space:]]*。?[[:space:]]*$")

// plainCritPassivePermyriad implements the single-clause L1 texts at
// 15106603 and 15106699: critical chance +25%.
func plainCritPassivePermyriad(f *CombatFighter) int32 {
	for _, overview := range []int32{15106603, 15106699} {
		sk := t12SkillByOverview(f, overview)
		if sk == nil || sk.SkillLevel != 1 || !sk.IsPassive {
			continue
		}
		pct, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, rePlainCritPassive)
		if !ok || pct <= 0 || pct > 100 {
			return 0
		}
		return pct * 100
	}
	return 0
}

const n15AllyCleanseOverview int32 = 15005884

// n15AllyCleanseOnActorTurnStartLocked 某单位开始行动时，为该单位同侧的每个
// 15005884 持有者解除其自身 1 个减益状态。
func (e *CombatEngine) n15AllyCleanseOnActorTurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			holder := team[pos]
			if holder == nil || holder.IsDead || holder.Side != actor.Side {
				continue
			}
			sk := t12SkillByOverview(holder, n15AllyCleanseOverview)
			if sk == nil || !sk.IsPassive || sk.SkillLevel != 1 {
				continue
			}
			if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
				continue
			}
			e.ExecuteDispelLocked(holder, 2, 1)
		}
	}
}

const (
	enemyNonAttackGaugeOverviewID int32 = 115000003
	krakenStunCursorMark          int32 = t225KeyOwnEndBase + 42
)

// enemyPassiveGaugeAfterNonAttackLocked grants +50% gauge after a hostile non-attack cast.
func (e *CombatEngine) enemyPassiveGaugeAfterNonAttackLocked(caster *CombatFighter, skill *CombatSkill) {
	if !h2IsNonAttackCast(skill) {
		return
	}
	for _, holder := range e.t47LivingFoesLocked(caster) {
		passive := t12SkillByOverview(holder, enemyNonAttackGaugeOverviewID)
		if passive != nil && passive.IsPassive && passive.SkillLevel == 1 {
			e.addProceedingLocked(holder, 0.5)
		}
	}
}

// krakenStunAfterOwnTurnLocked implements the 1-4 rotation stun across four Kraken phases.
func (e *CombatEngine) krakenStunAfterOwnTurnLocked(holder *CombatFighter) {
	if e.passivesDisabled {
		return
	}
	for _, overviewID := range [...]int32{15904207, 15904208, 15904307, 15904308} {
		passive := t12SkillByOverview(holder, overviewID)
		if passive == nil || !passive.IsPassive || passive.SkillLevel != 1 {
			continue
		}
		marks := t225Marks(holder)
		position := marks[krakenStunCursorMark] + 1
		marks[krakenStunCursorMark] = position % 4
		target := e.fighterLocked(t225FoeSide(e, holder), position)
		part04ApplyDebuffWithResist(e, holder, target, t35StunStateID, 1, 100, false, "kraken:stun")
		return
	}
}
