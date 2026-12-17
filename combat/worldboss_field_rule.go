package combat

import (
	"math"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"
)

// 总力作战周常场地规则（BattleData.fieldRule / CombatdiceData_Xls 20101..20435）与 6016 Combatdicelist 构造。
//
// 生效边界（严格对照 I18nData_Xls CombatDice_detailContent_*）：
//   - 仅当当前战斗 BattleConfig.FieldRule 包含对应规则 ID 时生效；
//   - 除 20411/20413/20415 明确写明「在场双方闪避率提升 20%」外，其余条款仅对玩家侧出战战姬生效（不含 Enemies / 支援位）；
//   - SwapWorldBossPlayerTeam 切队接力保持场规则有效，新入场队伍单位的回合计数/叠层从 0 起算。

const (
	wbDiceRule20101 int32 = 20101
	wbDiceRule20201 int32 = 20201
	wbDiceRule20301 int32 = 20301
	wbDiceRule20401 int32 = 20401
	wbDiceRule20403 int32 = 20403
	wbDiceRule20405 int32 = 20405
	wbDiceRule20411 int32 = 20411
	wbDiceRule20413 int32 = 20413
	wbDiceRule20415 int32 = 20415
	wbDiceRule20421 int32 = 20421
	wbDiceRule20423 int32 = 20423
	wbDiceRule20425 int32 = 20425
	wbDiceRule20431 int32 = 20431
	wbDiceRule20433 int32 = 20433
	wbDiceRule20435 int32 = 20435
)

// 20411/13/15 与 20421/23/25 使用的标准 BuffstateData 状态 ID（已核对 BuffstateData_Xls 与 ItemshowData_Xls）。
const (
	wbStateAtkUp     int32 = 50000001 // 〈攻击力上升〉(+50%, bsType=1, bsInfluence=1)
	wbStateSpdUp     int32 = 50000013 // 〈速度上升〉(+30%, bsType=1, bsInfluence=9)
	wbStateHoT       int32 = 50000104 // 〈持续恢复〉(bsType=1, bsInfluence=10004)
	wbStateEmergency int32 = 50057310 // 〈应急装置〉(bsType=1, bsInfluence=5002)
)

const (
	wbDerivedTag20201 = "wb:field:20201"
	wbDerivedTag20301 = "wb:field:20301"
	wbDerivedTag2042x = "wb:field:2042x"
	wbDerivedTag2043x = "wb:field:2043x"
)

func isWorldBossFieldRuleID(id int32) bool {
	switch id {
	case wbDiceRule20101, wbDiceRule20201, wbDiceRule20301,
		wbDiceRule20401, wbDiceRule20403, wbDiceRule20405,
		wbDiceRule20411, wbDiceRule20413, wbDiceRule20415,
		wbDiceRule20421, wbDiceRule20423, wbDiceRule20425,
		wbDiceRule20431, wbDiceRule20433, wbDiceRule20435:
		return true
	default:
		return false
	}
}

func wbRuleHasSuffix1(id int32) bool {
	return id == wbDiceRule20401 || id == wbDiceRule20411 || id == wbDiceRule20421 || id == wbDiceRule20431
}

func wbRuleHasSuffix3(id int32) bool {
	return id == wbDiceRule20403 || id == wbDiceRule20413 || id == wbDiceRule20423 || id == wbDiceRule20433
}

func wbRuleHasSuffix5(id int32) bool {
	return id == wbDiceRule20405 || id == wbDiceRule20415 || id == wbDiceRule20425 || id == wbDiceRule20435
}

func wbRuleIs2040x(id int32) bool {
	return id == wbDiceRule20401 || id == wbDiceRule20403 || id == wbDiceRule20405
}

func wbRuleIs2041x(id int32) bool {
	return id == wbDiceRule20411 || id == wbDiceRule20413 || id == wbDiceRule20415
}

func wbRuleIs2042x(id int32) bool {
	return id == wbDiceRule20421 || id == wbDiceRule20423 || id == wbDiceRule20425
}

func wbRuleIs2043x(id int32) bool {
	return id == wbDiceRule20431 || id == wbDiceRule20433 || id == wbDiceRule20435
}

func filterWorldBossFieldRules(raw []int32) []int32 {
	if len(raw) == 0 {
		return nil
	}
	var out []int32
	for _, id := range raw {
		if !isWorldBossFieldRuleID(id) {
			continue
		}
		dup := false
		for _, prev := range out {
			if prev == id {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, id)
		}
	}
	return out
}

func (e *CombatEngine) wbFieldRuleIDsLocked() []int32 {
	if e == nil || e.passivesDisabled {
		return nil
	}
	if e.wbFieldRulesInited {
		return e.wbFieldRules
	}
	if e.BattleID <= 0 {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	bCfg, ok := mgr.GetBattle(e.BattleID)
	if !ok || bCfg == nil {
		return nil
	}
	return filterWorldBossFieldRules(bCfg.FieldRule)
}

func (e *CombatEngine) wbHasRuleMatchLocked(pred func(int32) bool) bool {
	for _, id := range e.wbFieldRuleIDsLocked() {
		if pred(id) {
			return true
		}
	}
	return false
}

func (e *CombatEngine) wbHasRuleLocked(targetID int32) bool {
	for _, id := range e.wbFieldRuleIDsLocked() {
		if id == targetID {
			return true
		}
	}
	return false
}

func (e *CombatEngine) wbIsPlayerFighterLocked(f *CombatFighter) bool {
	if e == nil || f == nil || e.passivesDisabled {
		return false
	}
	if f.Side != e.playerSide {
		return false
	}
	return e.Players[f.Position] == f
}

func (e *CombatEngine) wbFieldRuleOnInitWaveLocked(battleID int32) {
	if e == nil {
		return
	}
	e.wbFieldRules = nil
	e.wbFieldRulesInited = true
	if !e.passivesDisabled && battleID > 0 {
		if mgr := config.GetConfigManager(); mgr != nil {
			if bCfg, ok := mgr.GetBattle(battleID); ok && bCfg != nil {
				e.wbFieldRules = filterWorldBossFieldRules(bCfg.FieldRule)
			}
		}
	}
	e.wbFieldRuleSyncAllPlayersLocked()
}

func (e *CombatEngine) wbFieldRuleOnLoadBattleLocked() {
	if e == nil {
		return
	}
	e.wbDiceFirstTurnID = 0
	for _, f := range e.Players {
		if f == nil {
			continue
		}
		f.WBRuleTurnEnds = 0
		f.WBRuleLastTurnEndID = 0
		f.WBRuleLastTurnStartID = 0
		f.WBRule20201AtkStacks = 0
		f.WBRule2042xAtkStacks = 0
		f.WBRuleDied = false
		f.WBRuleRevivePending = false
		f.WBRuleReviveAcked = false
		wbDropDerivedTagLocked(f, wbDerivedTag20201)
		wbDropDerivedTagLocked(f, wbDerivedTag20301)
		wbDropDerivedTagLocked(f, wbDerivedTag2042x)
		wbDropDerivedTagLocked(f, wbDerivedTag2043x)
	}
}

func (e *CombatEngine) wbFieldRuleOnTeamSwapLocked() {
	if e == nil {
		return
	}
	e.wbDiceFirstTurnID = 0
	e.wbFieldRuleSyncAllPlayersLocked()
}

func wbSetDerivedTagLocked(f *CombatFighter, tag string, mods []AttrModifier) {
	if f == nil {
		return
	}
	kept := f.SkillAllDerived[:0]
	for _, entry := range f.SkillAllDerived {
		if entry.Key.Tag == tag {
			continue
		}
		kept = append(kept, entry)
	}
	if len(mods) > 0 {
		kept = append(kept, SkillAllDerivedAttr{
			Key:  SkillAllDerivedKey{Owner: f.skillFWActor, Tag: tag},
			Mods: mods,
		})
	}
	f.SkillAllDerived = kept
}

func wbDropDerivedTagLocked(f *CombatFighter, tag string) {
	if f == nil || len(f.SkillAllDerived) == 0 {
		return
	}
	wbSetDerivedTagLocked(f, tag, nil)
}

func (e *CombatEngine) wbFieldRuleSyncFighterLocked(f *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(f) {
		return
	}
	if e.wbHasRuleLocked(wbDiceRule20201) && f.WBRule20201AtkStacks > 0 {
		wbSetDerivedTagLocked(f, wbDerivedTag20201, []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: f.WBRule20201AtkStacks * 200}})
	} else {
		wbDropDerivedTagLocked(f, wbDerivedTag20201)
	}
	if e.wbHasRuleLocked(wbDiceRule20301) {
		wbSetDerivedTagLocked(f, wbDerivedTag20301, []AttrModifier{{Enum: config.BuffAttrCounter, Value: 2500}})
	} else {
		wbDropDerivedTagLocked(f, wbDerivedTag20301)
	}
	if e.wbHasRuleMatchLocked(wbRuleIs2042x) && f.WBRule2042xAtkStacks > 0 {
		wbSetDerivedTagLocked(f, wbDerivedTag2042x, []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: f.WBRule2042xAtkStacks * 300}})
	} else {
		wbDropDerivedTagLocked(f, wbDerivedTag2042x)
	}
	if e.wbHasRuleMatchLocked(wbRuleIs2043x) {
		wbSetDerivedTagLocked(f, wbDerivedTag2043x, []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: -500}})
	} else {
		wbDropDerivedTagLocked(f, wbDerivedTag2043x)
	}
}

func (e *CombatEngine) wbFieldRuleSyncAllPlayersLocked() {
	if e == nil {
		return
	}
	for _, pos := range combatPositions() {
		if f := e.Players[pos]; f != nil {
			e.wbFieldRuleSyncFighterLocked(f)
		}
	}
}

// wbFieldRuleCombatDiceListLocked 构造 6016 CombatActionDataBag.combatdicelist。
//
// 仅在首回合首次下发（或切队接力后的首次 6016）携带 dicecd=0，触发客户端 UICombatCtrl.ShowDiceWig(true)
// 与 RefreshDiceInfo 展示并仅播放一次开场 showCombatEff；后续回合省略本列表，避免每回合反复触发
// showDelay 阻塞战斗节奏，同时保持右上角规则角标与详情面板持续有效。
func (e *CombatEngine) wbFieldRuleCombatDiceListLocked() []*pb.CombatDiceDataBag {
	rules := e.wbFieldRuleIDsLocked()
	if len(rules) == 0 {
		return nil
	}
	if e.roundStartTurnID > 0 && e.wbDiceFirstTurnID > 0 && e.roundStartTurnID != e.wbDiceFirstTurnID {
		return nil
	}
	side := string(e.playerSide)
	out := make([]*pb.CombatDiceDataBag, 0, len(rules))
	for _, ruleID := range rules {
		out = append(out, &pb.CombatDiceDataBag{
			Side:   proto.String(side),
			Diceid: proto.Int32(ruleID),
			Dicecd: proto.Int32(0),
		})
	}
	return out
}

func wbIsNonSingleAttack(sk *CombatSkill, amount int32) bool {
	return amount == -1 || amount > 1 || (sk != nil && sk.IsAOE)
}

func wbAddCPBounded(f *CombatFighter, gain int32) {
	if f == nil || gain <= 0 || f.BaseCP <= 0 {
		return
	}
	f.CP += gain
	if f.CP > f.BaseCP {
		f.CP = f.BaseCP
	}
}

// wbFieldRulePreAttackLocked 在攻击计算前执行：20401/20403/20405 攻击前为自身增加 10 点能量。
func (e *CombatEngine) wbFieldRulePreAttackLocked(actor *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(actor) || actor.IsDead {
		return
	}
	if e.wbHasRuleMatchLocked(wbRuleIs2040x) {
		wbAddCPBounded(actor, 10)
	}
}

// wbFieldRulePiercedDefLocked 在防御贯穿环节应用尾号 3（20403/20413/20423/20433）单体攻击 +20% 额外贯穿。
func (e *CombatEngine) wbFieldRulePiercedDefLocked(actor *CombatFighter, sk *CombatSkill, amount, eDef int32) int32 {
	if eDef <= 0 || !e.wbIsPlayerFighterLocked(actor) || wbIsNonSingleAttack(sk, amount) {
		return eDef
	}
	if !e.wbHasRuleMatchLocked(wbRuleHasSuffix3) {
		return eDef
	}
	pierced := int32(math.Round(float64(eDef) * 0.80))
	if pierced < 0 {
		pierced = 0
	}
	return pierced
}

// wbFieldRuleEvasionDeltaLocked 返回目标在场闪避率修正（千分比）：
//   - 20301：玩家侧出战战姬基础闪避率 -25%（-250）；
//   - 20411/20413/20415：在场双方闪避率 +20%（+200）。
func (e *CombatEngine) wbFieldRuleEvasionDeltaLocked(target *CombatFighter) int32 {
	if e == nil || target == nil || target.IsDead || e.passivesDisabled {
		return 0
	}
	var delta int32
	if e.wbHasRuleMatchLocked(wbRuleIs2041x) {
		if e.wbIsPlayerFighterLocked(target) || (target.Side == SideEnemy && e.Enemies[target.Position] == target) {
			delta += 200
		}
	}
	if e.wbHasRuleLocked(wbDiceRule20301) && e.wbIsPlayerFighterLocked(target) {
		delta -= 250
	}
	return delta
}

// wbFieldRuleDamageAmpLocked 返回场规则造成的乘法伤害倍率：
//   - 尾号 1（20401/20411/20421/20431）：非单体攻击 +50%；
//   - 尾号 5（20405/20415/20425/20435）：追加攻击（isExtraAction && !executingCounter）+15%；
//   - 20201：非单体攻击 +20%；
//   - 20401/20403/20405：自身每 20 点能量伤害 +5%（上限 +25%）。
func (e *CombatEngine) wbFieldRuleDamageAmpLocked(actor *CombatFighter, sk *CombatSkill, amount int32, isExtraAction bool) float64 {
	if !e.wbIsPlayerFighterLocked(actor) {
		return 1.0
	}
	mult := 1.0
	nonSingle := wbIsNonSingleAttack(sk, amount)
	if nonSingle && e.wbHasRuleMatchLocked(wbRuleHasSuffix1) {
		mult *= 1.50
	}
	if nonSingle && e.wbHasRuleLocked(wbDiceRule20201) {
		mult *= 1.20
	}
	if isExtraAction && !e.executingCounter && e.wbHasRuleMatchLocked(wbRuleHasSuffix5) {
		mult *= 1.15
	}
	if e.wbHasRuleMatchLocked(wbRuleIs2040x) && actor.CP >= 20 {
		steps := actor.CP / 20
		if steps > 5 {
			steps = 5
		}
		if steps > 0 {
			mult *= 1.0 + 0.05*float64(steps)
		}
	}
	return mult
}

// wbFieldRuleSelfMaxHPDamageLocked 计算 20431/20433/20435 基于自身最大生命值的额外伤害。
// 单体攻击 42.4% 自身最大生命值，非单体/群体攻击 31.8% 自身最大生命值；不触发目标最大生命值免疫门。
func (e *CombatEngine) wbFieldRuleSelfMaxHPDamageLocked(actor *CombatFighter, sk *CombatSkill, amount int32) int32 {
	if !e.wbIsPlayerFighterLocked(actor) || !e.wbHasRuleMatchLocked(wbRuleIs2043x) {
		return 0
	}
	maxHP := actor.EffectiveMaxHP()
	if maxHP <= 0 {
		return 0
	}
	ratio := 0.424
	if wbIsNonSingleAttack(sk, amount) {
		ratio = 0.318
	}
	bonus := int32(math.Round(float64(maxHP) * ratio))
	if bonus < 0 {
		return 0
	}
	return bonus
}

// wbFieldRuleOnDeflectedLocked 处理 20411/20413/20415：玩家侧出战战姬受击产生偏斜时，
// 强袭型(Career=1)赋〈攻击力上升〉1回合、战术型(Career=4)赋〈速度上升〉1回合、其他职业赋〈持续恢复〉1回合。
func (e *CombatEngine) wbFieldRuleOnDeflectedLocked(target *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(target) || target.IsDead || !e.wbHasRuleMatchLocked(wbRuleIs2041x) {
		return
	}
	stateID := wbStateHoT
	if mgr := config.GetConfigManager(); mgr != nil {
		if agCfg, ok := mgr.GetArmorGirl(target.ID); ok && agCfg != nil {
			switch agCfg.Career {
			case 1:
				stateID = wbStateAtkUp
			case 4:
				stateID = wbStateSpdUp
			default:
				stateID = wbStateHoT
			}
		}
	}
	spec := BuffSpecFromConfig(stateID, 1)
	spec.Label = "wb:field:2041x:deflect"
	e.applyBuffLocked(target.Side, target.Position, spec)
}

// wbFieldRuleOnCounterHitLocked 处理 20301：玩家侧出战战姬反击命中时解除目标 1 个增益状态。
func (e *CombatEngine) wbFieldRuleOnCounterHitLocked(attacker, target *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(attacker) || target == nil || target.IsDead || !e.wbHasRuleLocked(wbDiceRule20301) {
		return
	}
	e.ExecuteDispelLocked(target, 1, 1)
}

func (e *CombatEngine) wbFieldRuleHealSelfLocked(actor *CombatFighter, rawHeal int32, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || rawHeal <= 0 {
		return
	}
	actual, _ := e.applyFighterHealLocked(actor, actor, nil, rawHeal, "heal")
	if actual <= 0 {
		return
	}
	e.ensureDamageTelLocked().RecordHeal(actor, actor, int64(actual))
	if res != nil {
		hit := e.healHit(actor, actual)
		hit.ViaPostbe = true
		hit.PostbeEffectID = genericHealBuffEffectID
		res.TargetHits = append(res.TargetHits, hit)
	}
}

// wbFieldRulePostAttackResourceLocked 处理攻击后收益：
//   - 尾号 1：非单体攻击后为自身推进 5% 行动条；
//   - 尾号 5：追加攻击（isExtraAction && !executingCounter）后为自身恢复造成伤害 15% 的生命值；
//   - 20101：攻击后恢复 12% 自身最大生命值；若能量 > 0，增加自身 10 能量。
func (e *CombatEngine) wbFieldRulePostAttackResourceLocked(ctx *skillFWLiveCastContext) {
	if ctx == nil || ctx.healSkill || ctx.supportSkill || len(ctx.damageTargets) == 0 {
		return
	}
	actor := ctx.actor
	if !e.wbIsPlayerFighterLocked(actor) || actor.IsDead {
		return
	}
	if wbIsNonSingleAttack(ctx.sk, ctx.amount) && e.wbHasRuleMatchLocked(wbRuleHasSuffix1) {
		if ctx.isExtraAction {
			e.addProceedingLocked(actor, 0.05)
		} else {
			ctx.postActionProceeding += 0.05
		}
	}
	if ctx.isExtraAction && !e.executingCounter && ctx.damageDealtTotal > 0 && e.wbHasRuleMatchLocked(wbRuleHasSuffix5) {
		rawHeal := int32(math.Round(float64(ctx.damageDealtTotal) * 0.15))
		if rawHeal > 0 {
			e.wbFieldRuleHealSelfLocked(actor, rawHeal, ctx.res)
		}
	}
	if e.wbHasRuleLocked(wbDiceRule20101) {
		if maxHP := actor.EffectiveMaxHP(); maxHP > 0 {
			rawHeal := int32(math.Round(float64(maxHP) * 0.12))
			if rawHeal > 0 {
				e.wbFieldRuleHealSelfLocked(actor, rawHeal, ctx.res)
			}
		}
		if actor.CP > 0 {
			wbAddCPBounded(actor, 10)
		}
	}
}

// wbFieldRuleOnDeathLocked 处理真实死亡事件：
//   - 记录 WBRuleDied 供 20201 复活后检测；
//   - 20421/20423/20425：出战战姬死亡时叠加提升 30% 攻击力（最多 3 层，复活后保留生效）。
func (e *CombatEngine) wbFieldRuleOnDeathLocked(f *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(f) || !f.IsDead {
		return
	}
	f.WBRuleDied = true
	if e.wbHasRuleMatchLocked(wbRuleIs2042x) {
		if f.WBRule2042xAtkStacks < 3 {
			f.WBRule2042xAtkStacks++
		}
		e.wbFieldRuleSyncFighterLocked(f)
	}
}

// wbFieldRuleOnEmergencyReviveLocked 处理 20421/20423/20425 应急装置(5002)免死复活路径（D2-11）：
// resolveFatalOutcomeLocked 在进入 wbFieldRuleOnDeathLocked 之前即通过 5002 复活并将 f.IsDead 复原为 false，
// 因此在此同步累计「自身死亡时叠加提升 30% 攻击力（最多 3 层）」。
func (e *CombatEngine) wbFieldRuleOnEmergencyReviveLocked(f *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(f) {
		return
	}
	f.WBRuleDied = true
	if e.wbHasRuleMatchLocked(wbRuleIs2042x) {
		if f.WBRule2042xAtkStacks < 3 {
			f.WBRule2042xAtkStacks++
		}
		e.wbFieldRuleSyncFighterLocked(f)
	}
}

// wbFieldRuleOnReviveLocked 标记单位刚通过急救(5002)等复活回归战场，供 20201 在其下个回合开始时触发。
func (e *CombatEngine) wbFieldRuleOnReviveLocked(f *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(f) || f.IsDead {
		return
	}
	f.WBRuleRevivePending = true
}

// wbFieldRuleOnTurnStartHookLocked 在个体回合开始（selectActorWithExtraLocked -> SettleActorStatusesLocked）触发：
//   - 登记首次回合 wbDiceFirstTurnID，确保 6016 Combatdicelist 仅首回合下发一次；
//   - 20201：出战战姬复活/回归战场后，其自身下个回合开始时解除全体敌方全部增益并叠加 +20% 攻击力（最多 3 层）。
func (e *CombatEngine) wbFieldRuleOnTurnStartHookLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || e.passivesDisabled {
		return
	}
	if e.CurrentActor != f {
		return
	}
	if e.roundStartTurnID > 0 {
		if e.wbDiceFirstTurnID == 0 {
			e.wbDiceFirstTurnID = e.roundStartTurnID
		}
		if f.WBRuleLastTurnStartID == e.roundStartTurnID {
			return
		}
		f.WBRuleLastTurnStartID = e.roundStartTurnID
	}
	if !e.wbIsPlayerFighterLocked(f) {
		return
	}
	e.wbFieldRuleSyncFighterLocked(f)
	revived := f.WBRuleRevivePending || f.WBRuleDied || (f.SuperCatRevived && !f.WBRuleReviveAcked)
	if !revived {
		return
	}
	f.WBRuleRevivePending = false
	f.WBRuleDied = false
	f.WBRuleReviveAcked = true
	if !e.wbHasRuleLocked(wbDiceRule20201) {
		return
	}
	for _, pos := range combatPositions() {
		if foe := e.Enemies[pos]; foe != nil && !foe.IsDead {
			e.ExecuteDispelLocked(foe, 1, 0)
		}
	}
	if f.WBRule20201AtkStacks < 3 {
		f.WBRule20201AtkStacks++
	}
	e.wbFieldRuleSyncFighterLocked(f)
}

// wbFieldRuleOnActorTurnEndLocked 在个体回合结束（6019 / TickActorBuffs）触发：
// 20421/20423/20425 出战战姬每第 5 次回合结束时赋予自身〈应急装置〉2 回合。
func (e *CombatEngine) wbFieldRuleOnActorTurnEndLocked(f *CombatFighter) {
	if !e.wbIsPlayerFighterLocked(f) || f.IsDead {
		return
	}
	if e.roundStartTurnID > 0 {
		if f.WBRuleLastTurnEndID == e.roundStartTurnID {
			return
		}
		f.WBRuleLastTurnEndID = e.roundStartTurnID
	}
	if !e.wbHasRuleMatchLocked(wbRuleIs2042x) {
		return
	}
	f.WBRuleTurnEnds++
	if f.WBRuleTurnEnds%5 == 0 {
		spec := BuffSpecFromConfig(wbStateEmergency, 2)
		spec.Label = "wb:field:2042x:emergency"
		e.applyBuffLocked(f.Side, f.Position, spec)
	}
}
