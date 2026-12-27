package combat

// t42：主动复活与召唤的 6018 patchlist 闭环。
//
// 真值边界（取证见 docs/analysis/skill_effects_20261109/... 与
// work/device_lua_all/CombatMainController.lua:1017-1063）：
//   - 服务端目前真实可达的新入场路径是 summonLocked（SkillTypeSummon）；
//   - 主动复活在旧服务端没有实现：15010103 走 SkillTypeHealRatio 只治疗存活，
//     15010803 走 SkillTypeBossChase 被当成随机伤害 + 自回血。
// 本文件只接入配表文案明确写了复活的 15010103 / 15010803，不伪造未配置技能。
//
// 复活单位必须：
//   1. 清掉旧的临时 buff（阵亡前挂的 DOT/减益等），再按被动表重装永久被动；
//   2. 重置护盾/行动条/死亡位，写回真实 HP；
//   3. 登记到 stageSpawned，由 engine_push 统一生成 CombatUnitDataBag，避免
//      alivelist/patchlist 各自手写一套字段；
//   4. 不重复累计击杀数/结算奖励（调用方不触碰 enemyKills，也不写 DeadUnits）。

import (
	"log"

	"server/config"
)

const (
	t42ReviveSingleSkill = 15010103 // 守护魔法：单个友方满血复活 + 无敌 / 无死亡时清全部减益+满血+1T无敌
	t42ReviveAllSkill    = 15010803 // 不朽福音：全部可复活友方 20% MaxHP 复活 + 全队减益-1
	t93ReviveTinySkill   = 15021503 // SP蕾拉：10% MaxHP 单体复活
	t93PostHealSkill     = 15010801 // 节制阿尔玛 S1：攻击后自身+最低血友方 7% MaxHP 回血
	t93PostHealRate      = 0.07
	t93TinyReviveRate    = 0.10
)

type t42AttackReviveSpec struct {
	count int32 // -1 = all revivable dead allies; >0 = count
	ratio float64
	spRel bool // true for SP Laila 15021503/06/07/09 (selection + 不屈/速度上升 rules)
}

var t42PureSupportReviveIDs = map[int32]bool{
	t42ReviveSingleSkill: true,
	t42ReviveAllSkill:    true,
	15010804:             true,
	15010811:             true,
	15010812:             true,
	15010813:             true,
	15010814:             true,
	15012402:             true,
	15012411:             true,
	15012412:             true,
	15012413:             true,
	15012414:             true,
	15102596:             true,
	15901413:             true,
	15901416:             true,
	15901422:             true,
	15905102:             true,
}

var t42AttackReviveSpecs = map[int32]t42AttackReviveSpec{
	15007093: {count: 2, ratio: 1.0},
	15007094: {count: 2, ratio: 1.0},
	15017693: {count: -1, ratio: 1.0},
	15017697: {count: -1, ratio: 1.0},
	15021503: {count: 1, ratio: t93TinyReviveRate, spRel: true},
	15021506: {count: 1, ratio: t93TinyReviveRate, spRel: true},
	15021507: {count: 1, ratio: t93TinyReviveRate, spRel: true},
	15021509: {count: 1, ratio: t93TinyReviveRate, spRel: true},
	15901407: {count: -1, ratio: 1.0},
	15901702: {count: 1, ratio: 1.0},
	15901703: {count: -1, ratio: 1.0},
	15901707: {count: -1, ratio: 1.0},
	15902002: {count: -1, ratio: 1.0},
	15903003: {count: 2, ratio: 1.0},
	15903008: {count: 2, ratio: 1.0},
	15903706: {count: 1, ratio: 1.0},
	15903903: {count: -1, ratio: 1.0},
	15903906: {count: -1, ratio: 1.0},
	15910206: {count: 2, ratio: 1.0},
	15980121: {count: 1, ratio: 1.0},
	15980122: {count: 1, ratio: 1.0},
	15980123: {count: 1, ratio: 1.0},
	15980124: {count: 1, ratio: 1.0},
	15980125: {count: 2, ratio: 1.0},
	15980126: {count: -1, ratio: 1.0},
	15980127: {count: -1, ratio: 1.0},
}

func t42Is150124ReviveSkill(overviewID int32) bool {
	switch overviewID {
	case 15012402, 15012411, 15012412, 15012413, 15012414:
		return true
	default:
		return false
	}
}

func t42Is150108ReviveSkill(overviewID int32) bool {
	switch overviewID {
	case t42ReviveAllSkill, 15010804, 15010811, 15010812, 15010813, 15010814:
		return true
	default:
		return false
	}
}

func t42OwnsDesc2Payload(overviewID int32) bool {
	if t42Is150108ReviveSkill(overviewID) || t42Is150124ReviveSkill(overviewID) || phase3bS03OwnsSpecialDesc2(overviewID) {
		return true
	}
	switch overviewID {
	case t42ReviveSingleSkill, 15021503, 15021506, 15021507, 15021509:
		return true
	default:
		return false
	}
}

func isT42AttackReviveSkill(overviewID int32) bool {
	_, ok := t42AttackReviveSpecs[overviewID]
	return ok
}

// T42HandledReviveIDs returns a copy of all overview IDs whose revive flow is owned by revive_patch_t42.go.
func T42HandledReviveIDs() map[int32]bool {
	out := make(map[int32]bool, len(t42PureSupportReviveIDs)+len(t42AttackReviveSpecs))
	for id := range t42PureSupportReviveIDs {
		out[id] = true
	}
	for id := range t42AttackReviveSpecs {
		out[id] = true
	}
	return out
}

// isT42ReviveSkill 只认有配表原文证据的主动复活技（含纯辅助复活及 SP 蕾拉直调兼容性）。
func isT42ReviveSkill(overviewID int32) bool {
	return t42PureSupportReviveIDs[overviewID] || overviewID == t93ReviveTinySkill
}

// runT42ReviveSkillLocked 在 runSpecialSkillLocked 的 switch 之前调用。
// 返回 true 表示本技能已按复活语义处理完，调用方不得再走伤害/回血/boss追击分支。
func (e *CombatEngine) runT42ReviveSkillLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) bool {
	if e == nil || actor == nil || sk == nil || res == nil {
		return false
	}
	switch sk.OverviewID {
	case t42ReviveSingleSkill:
		return e.t42ReviveSingleLocked(actor, sk, targetPos, res)
	case t42ReviveAllSkill, 15010804, 15010811, 15010812, 15010813, 15010814:
		return e.t42Revive150108Locked(actor, sk, res)
	case 15012402, 15012411, 15012412, 15012413, 15012414:
		return e.t42Revive150124Locked(actor, sk, targetPos, res)
	case 15102596:
		return e.t42Revive15102596Locked(actor, res)
	case 15901413, 15901416:
		e.t42ReviveAllAtRatioLocked(actor, 1.0, res)
		return true
	case 15901422:
		for _, f := range e.t42ReviveAllAtRatioLocked(actor, 1.0, res) {
			e.addProceedingLocked(f, 1.0)
		}
		return true
	case 15905102:
		e.t42ReviveAllAtRatioLocked(actor, 1.0, res)
		e.t42ApplyBuffSimpleLocked(actor, actor, 50000001, 2, "t42:15905102:atk")
		e.t42ApplyBuffSimpleLocked(actor, actor, 50000013, 2, "t42:15905102:spd")
		return true
	case t93ReviveTinySkill:
		return e.t93ReviveTinyLocked(actor, sk, targetPos, res)
	default:
		return false
	}
}

// t42RevivableDeadAlliesLocked 按位置升序返回可复活的同侧阵亡单位。
// 与 engine_passive.go:285 revivableDeadAlliesLocked 同口径：排除自己、5007 复归禁止。
// enemyHasReviveBanLocked 检查对方阵营存活单位是否持有〈复归禁止〉（bsInfluence=5007，
// Itemshow 50999805/50999855「自身处于该状态时，敌方死亡目标无法复活」）。
func (e *CombatEngine) enemyHasReviveBanLocked(side UnitSide) bool {
	if e == nil {
		return false
	}
	opponents := e.Enemies
	if side == SideEnemy {
		opponents = e.Players
	}
	for _, opp := range opponents {
		if opp == nil || opp.IsDead {
			continue
		}
		if e.hasBuffInfluenceLocked(opp, 5007, false) {
			return true
		}
	}
	return false
}

func (e *CombatEngine) t42RevivableDeadAlliesLocked(actor *CombatFighter) []*CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	if e.enemyHasReviveBanLocked(actor.Side) {
		return nil
	}
	team := e.teamForSideLocked(actor.Side)
	out := make([]*CombatFighter, 0, len(team))
	for pos := int32(1); pos <= 12; pos++ {
		f := team[pos]
		if f == nil || f == actor || !f.IsDead {
			continue
		}
		if f.T114CoreBroken {
			continue
		}
		out = append(out, f)
	}
	return out
}

// t42ReviveSingleLocked 处理 15010103：有可复活目标时复活一个指定友方并恢复全部生命。
// 无复活目标时返回 false，交回既有 healRatio 分支（治疗存活目标）。
func (e *CombatEngine) t42ReviveSingleLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) bool {
	candidates := e.t42RevivableDeadAlliesLocked(actor)
	if len(candidates) == 0 {
		// 原文：无可复活目标时，指定己方目标清全部减益、恢复全部生命并赋予应急装置。
		e.t93NoDeadSupportLocked(actor, sk, targetPos, res)
		return true
	}
	target := candidates[0]
	for _, c := range candidates {
		if c.Position == targetPos {
			target = c
			break
		}
	}
	heal := target.MaxHP
	if heal < 1 {
		heal = 1
	}
	if !e.t42ReviveFighterLocked(target, heal, res) {
		return false
	}
	e.t42ApplyReviveActiveBuffsLocked(actor, sk, target)
	log.Printf("[COMBAT] t42 主动复活 battleId=%d skill=%d side=%s pos=%d target=%s#%d hp=%d/%d",
		e.BattleID, sk.OverviewID, actor.Side, actor.Position, target.Side, target.Position, target.HP, target.MaxHP)
	return true
}

// t42ReviveFighterLocked 完成真正的死亡→存活状态转换，并登记本段新入场。
// 调用方必须持有 e.mu 写锁（executeSkillInternal 的窗口）。
func (e *CombatEngine) t42ReviveFighterLocked(f *CombatFighter, hp int32, res *SkillExecutionResult) bool {
	if e == nil || f == nil || !f.IsDead {
		return false
	}
	if hp < 1 {
		hp = 1
	}
	if f.MaxHP > 0 && hp > f.MaxHP {
		hp = f.MaxHP
	}
	e.resetRevivedFighterLocked(f, hp)
	e.refreshSupportRogueAuraForReviveLocked(f)
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	e.noteSpawnedLocked(f)
	if res != nil {
		res.TargetHits = append(res.TargetHits, e.healHit(f, hp))
	}
	if e.skillFWLive != nil {
		e.skillFWLive.AdmitFormationLocked()
	}
	e.skillFullRefreshAllPassiveDerivedLocked()
	return true
}

// t42ApplyReviveActiveBuffsLocked 把复活技的附加状态（15010103 的无敌）落到
// 真正被复活的单位。不能依赖 applyActiveSkillBuffsLocked 的段内落点：它按
// boxType!=1 回落到施法者，会把无敌挂到复活者自己身上。
func (e *CombatEngine) t42ApplyReviveActiveBuffsLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter) {
	if actor == nil || sk == nil || target == nil || target.IsDead {
		return
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, lv) {
		if sp.StateID <= 0 {
			continue
		}
		dur := sp.Duration
		// SP 蕾拉 S3（15021506/07/09）原文：「〈不屈〉1 回合，和〈速度上升〉状态，持续 2 回合」。
		if (sk.OverviewID == 15021506 || sk.OverviewID == 15021507 || sk.OverviewID == 15021509) && sp.ItemShowID == 50999009 && dur < 2 {
			dur = 2
		}
		spec := BuffSpecFromConfig(sp.StateID, dur)
		if spec == nil {
			continue
		}
		spec.WithSourceAtkSnapshot(actor.EffectiveAtk())
		spec.Label = "t42revive:" + itoa32(sk.OverviewID)
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		spec.SkipFirstTick = target == actor && e.CurrentActor == actor
		e.applyBuffLocked(target.Side, target.Position, spec)
	}
}

// t42SpawnedFightersLocked 读取本段登记的新入场单位，供
// specialStageCastTargetsLocked 把复活技的段内 buff 落到复活目标。
// 与 spawnedUnitBagsLocked 同一份登记、同一个去重键。
func (e *CombatEngine) t42SpawnedFightersLocked() []*CombatFighter {
	if e == nil || len(e.stageSpawned) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(e.stageSpawned))
	out := make([]*CombatFighter, 0, len(e.stageSpawned))
	for _, key := range e.stageSpawned {
		if _, dup := seen[key]; dup {
			continue
		}
		f := e.fighterByKeyLocked(key)
		if f == nil || f.IsDead {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, f)
	}
	return out
}

// t93NoDeadSupportLocked：15010103 无死亡目标时，按实机 I18n 原文对指定存活己方
// 清除全部减益、恢复全部生命并赋予 1 回合〈无敌〉（不再硬编码旧表应急装置 50057310）；
// 不得误改未选中的队友，也不得生成复活 patchlist。
func (e *CombatEngine) t93NoDeadSupportLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil {
		return
	}
	pool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
	targets := SelectSkillTargets(pool, sk.TargetAmount, sk.TargetOnly, targetPos)
	for _, target := range targets {
		if target == nil || target.IsDead {
			continue
		}
		e.ExecuteDispelLocked(target, 2, 0)
		e.t42ApplyReviveActiveBuffsLocked(actor, sk, target)
	}
	// stParam=1 即恢复目标全部生命；沿用通用比例治疗链以保留禁疗与 TargetHit 口径。
	e.healRatioLocked(actor, sk, targetPos, res)
}

// t93ShortenAlliedDebuffsLocked：15010803 复活后，全体己方 bsType=2 持续时间 -1。
func (e *CombatEngine) t93ShortenAlliedDebuffsLocked(actor *CombatFighter, turns int32) {
	if e == nil || actor == nil || turns <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	team := e.teamForSideLocked(actor.Side)
	for pos := int32(1); pos <= 12; pos++ {
		f := team[pos]
		if f == nil || f.IsDead {
			continue
		}
		e.removeFighterBuffsLocked(f, "t93_shorten_debuff", func(b *CombatBuff) bool {
			st, ok := mgr.GetBuffState(b.StateID)
			if ok && st != nil && st.Type == 2 && b.Duration > 0 {
				b.Duration -= turns
				return b.Duration <= 0
			}
			return false
		})
	}
}

// t93ReviveTinyLocked：15021503 单体 10% MaxHP 复活。
func (e *CombatEngine) t93ReviveTinyLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) bool {
	candidates := e.t42RevivableDeadAlliesLocked(actor)
	if len(candidates) == 0 {
		return false
	}
	target := candidates[0]
	for _, c := range candidates {
		if c.Position == targetPos {
			target = c
			break
		}
	}
	heal := int32(float64(target.MaxHP) * t93TinyReviveRate)
	if heal < 1 {
		heal = 1
	}
	if !e.t42ReviveFighterLocked(target, heal, res) {
		return false
	}
	e.t42ApplyReviveActiveBuffsLocked(actor, sk, target)
	return true
}

// t93PostAttackHealLocked：15010801 攻击后自身 + 生命比例最低的存活友方各回 7% MaxHP。
func (e *CombatEngine) t93PostAttackHealLocked(actor *CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || res == nil {
		return
	}
	recipients := make([]*CombatFighter, 0, 2)
	recipients = append(recipients, actor)
	team := e.teamForSideLocked(actor.Side)
	var lowest *CombatFighter
	lowestRatio := 2.0
	for pos := int32(1); pos <= 12; pos++ {
		f := team[pos]
		if f == nil || f == actor || f.IsDead {
			continue
		}
		mhp := f.EffectiveMaxHP()
		if mhp <= 0 {
			continue
		}
		r := float64(f.HP) / float64(mhp)
		if r < lowestRatio {
			lowestRatio = r
			lowest = f
		}
	}
	if lowest != nil {
		recipients = append(recipients, lowest)
	}
	for _, f := range recipients {
		if f == nil || f.IsDead {
			continue
		}
		mhp := f.EffectiveMaxHP()
		if mhp <= 0 {
			continue
		}
		heal := int32(float64(mhp) * t93PostHealRate)
		if heal < 1 {
			heal = 1
		}
		if IsFighterBanHeal(f) {
			heal = 0
		}
		if heal > 0 {
			healing := settleHealing[int32](f.HP, e.applyHealReceivedModifiersLocked(f, heal), mhp)
			f.HP = healing.After
			if actual := healing.effective(); actual > 0 {
				e.ensureDamageTelLocked().RecordHeal(actor, f, int64(actual))
			}
		}
		res.TargetHits = append(res.TargetHits, e.healHit(f, heal))
	}
}

func (e *CombatEngine) t42ApplyBuffSimpleLocked(actor, target *CombatFighter, stateID, duration int32, label string) {
	if e == nil || target == nil || target.IsDead || stateID <= 0 {
		return
	}
	spec := BuffSpecFromConfig(stateID, duration)
	if spec == nil {
		spec = &BuffSpec{StateID: stateID, Duration: duration}
	}
	spec.Label = label
	if actor != nil {
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		spec.WithSourceAtkSnapshot(actor.EffectiveAtk())
	}
	e.applyBuffLocked(target.Side, target.Position, spec)
}

func (e *CombatEngine) t42ReviveAllAtRatioLocked(actor *CombatFighter, ratio float64, res *SkillExecutionResult) []*CombatFighter {
	candidates := e.t42RevivableDeadAlliesLocked(actor)
	revived := make([]*CombatFighter, 0, len(candidates))
	for _, f := range candidates {
		maxHP := f.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = f.MaxHP
		}
		hp := int32(float64(maxHP) * ratio)
		if hp < 1 {
			hp = 1
		}
		if e.t42ReviveFighterLocked(f, hp, res) {
			revived = append(revived, f)
		}
	}
	return revived
}

func (e *CombatEngine) t42PickRandomDeadAlliesLocked(actor *CombatFighter, candidates []*CombatFighter, count int32) []*CombatFighter {
	if len(candidates) == 0 || count == 0 {
		return nil
	}
	if count < 0 || int(count) >= len(candidates) {
		return candidates
	}
	_ = actor
	return e.chooseRandomFightersLocked(candidates, count, "t42:revive-pick", "t42:revive")
}

func (e *CombatEngine) t42Revive150108Locked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) bool {
	if sk.OverviewID == t42ReviveAllSkill || e.skillFWLive == nil || e.skillFWLive.currentResult == nil {
		e.t93ShortenAlliedDebuffsLocked(actor, 1)
	}
	ratio := 0.20
	if sk.OverviewID == 15010813 || sk.OverviewID == 15010814 {
		ratio = 0.30
	}
	revived := e.t42ReviveAllAtRatioLocked(actor, ratio, res)
	allies := skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side))
	if sk.OverviewID >= 15010811 && sk.OverviewID <= 15010814 {
		for _, ally := range allies {
			e.t42ApplyBuffSimpleLocked(actor, ally, 50000371, 3, "t42:150108:immune")
		}
	}
	if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
		for _, ally := range allies {
			agCfg, ok := cfgMgr.GetArmorGirl(ally.ID)
			if !ok || agCfg == nil {
				continue
			}
			var stateID int32
			switch agCfg.Career {
			case 1:
				stateID = 40102124
			case 2:
				stateID = 50108311
			case 3:
				stateID = 50108312
			case 4:
				stateID = 50108313
			case 5:
				stateID = 50108314
			}
			if stateID > 0 {
				e.t42ApplyBuffSimpleLocked(actor, ally, stateID, 3, "t42:150108:career")
			}
		}
	}
	if len(revived) > 0 {
		log.Printf("[COMBAT] t42 群体复活 battleId=%d skill=%d side=%s pos=%d 目标数=%d",
			e.BattleID, sk.OverviewID, actor.Side, actor.Position, len(revived))
	}
	return true
}

func (e *CombatEngine) t42Revive150124Locked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) bool {
	candidates := e.t42RevivableDeadAlliesLocked(actor)
	if len(candidates) == 0 {
		return true
	}
	target := candidates[0]
	for _, c := range candidates {
		if c.Position == targetPos {
			target = c
			break
		}
	}
	maxHP := target.EffectiveMaxHP()
	if maxHP <= 0 {
		maxHP = target.MaxHP
	}
	hp := int32(float64(maxHP) * 0.30)
	if hp < 1 {
		hp = 1
	}
	if !e.t42ReviveFighterLocked(target, hp, res) {
		return true
	}
	pushes := [6]float32{0.50, 0.50, 0.70, 0.70, 1.00, 1.00}
	idx := int(sk.SkillLevel) - 1
	if idx < 0 {
		idx = 0
	} else if idx >= len(pushes) {
		idx = len(pushes) - 1
	}
	e.addProceedingLocked(target, pushes[idx])
	spec := BuffSpecFromConfig(50124220, 99)
	if spec == nil {
		spec = &BuffSpec{StateID: 50124220, Duration: 99}
	}
	spec.Duration = 99
	spec.Uses = 1
	spec.Label = "t42:150124:limited"
	spec.SourceSide = actor.Side
	spec.SourcePos = actor.Position
	e.applyBuffLocked(target.Side, target.Position, spec)
	return true
}

func (e *CombatEngine) t42Revive15102596Locked(actor *CombatFighter, res *SkillExecutionResult) bool {
	picked := e.t42PickRandomDeadAlliesLocked(actor, e.t42RevivableDeadAlliesLocked(actor), 3)
	for _, f := range picked {
		maxHP := f.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = f.MaxHP
		}
		if maxHP < 1 {
			maxHP = 1
		}
		e.t42ReviveFighterLocked(f, maxHP, res)
	}
	if healed := e.selfHealLocked(actor, 1.0); healed > 0 && res != nil {
		res.TargetHits = append(res.TargetHits, e.healHit(actor, healed))
	}
	return true
}

func (e *CombatEngine) runT42PostAttackReviveLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil {
		return
	}
	spec, ok := t42AttackReviveSpecs[sk.OverviewID]
	if !ok {
		return
	}
	candidates := e.t42RevivableDeadAlliesLocked(actor)
	if spec.spRel {
		var revivedTarget *CombatFighter
		if len(candidates) > 0 {
			target := candidates[0]
			for _, c := range candidates {
				if c.Position == targetPos {
					target = c
					break
				}
			}
			maxHP := target.EffectiveMaxHP()
			if maxHP <= 0 {
				maxHP = target.MaxHP
			}
			hp := int32(float64(maxHP) * spec.ratio)
			if hp < 1 {
				hp = 1
			}
			if e.t42ReviveFighterLocked(target, hp, res) {
				revivedTarget = target
			}
		}
		upgradedAllAllies := sk.OverviewID == 15021506 || sk.OverviewID == 15021507 || sk.OverviewID == 15021509 ||
			(sk.OverviewID == 15021503 && skillFullFighterHoldsSkillLocked(actor, 15021516) != nil)
		if upgradedAllAllies {
			buffSourceID := sk.OverviewID
			if buffSourceID == 15021503 {
				buffSourceID = 15021506
			}
			buffSk := &CombatSkill{OverviewID: buffSourceID, SkillLevel: sk.SkillLevel}
			for _, ally := range skillFullSortedFightersLocked(e.teamForSideLocked(actor.Side)) {
				e.t42ApplyReviveActiveBuffsLocked(actor, buffSk, ally)
			}
		} else if revivedTarget != nil {
			e.t42ApplyReviveActiveBuffsLocked(actor, sk, revivedTarget)
		}
		return
	}
	picked := e.t42PickRandomDeadAlliesLocked(actor, candidates, spec.count)
	for _, f := range picked {
		maxHP := f.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = f.MaxHP
		}
		hp := int32(float64(maxHP) * spec.ratio)
		if hp < 1 {
			hp = 1
		}
		e.t42ReviveFighterLocked(f, hp, res)
	}
}

// Reset temporary combat state only on an actual revival. The caller
// reapplies mode-specific auras and any effects granted by the revive.
func (e *CombatEngine) resetRevivedFighterLocked(f *CombatFighter, hp int32) {
	f.reviveSeq++
	// 清掉阵亡前留下的临时状态；先还原变身前基态技能与 ShowID（B7），再由 attachPassivesForLocked 幂等重装基态被动，
	// 防止菲蒂 15001606 形态被动（50016311/50016312）或修罗/辛迪形态技能残留进 Patchlist。
	e.removeFighterBuffsLocked(f, "revive_reset", func(*CombatBuff) bool { return true })
	f.FrozenStacks = 0
	f.Shield = 0
	f.ShieldBuffBacked = 0
	f.supportRogueShields = nil
	f.GuardEnergy = 0
	f.IsDead = false
	f.HP = hp
	f.Proceeding = 0
	markUnitRevivedLocked(f)
	e.revertFighterMorphToBaseLocked(f)
	e.attachPassivesForLocked(f)
	e.applyEquipmentSuitPassivesForFighterLocked(f, false)
	e.applyRankAuraBuffsCore()
	// Temporary max HP may have expired. Clamp after rebuilding permanent effects.
	if cap := f.EffectiveMaxHP(); cap > 0 && f.HP > cap {
		f.HP = cap
	}
}
