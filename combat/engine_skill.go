package combat

import (
	"math"
	"strings"

	"server/config"
	"server/skilltext"
)

// ExecuteSkill calculates damages for skill cast.
//
// The requested agID is authoritative: the fighter whose turn the client
// played (from the 6016 RoundStartPush) must be the one whose skill executes,
// otherwise the 6018 push carries another actor's skill IDs and the client
// plays the wrong animation (e.g. Nio's ult never shows). The previous code
// ignored agID and always used CurrentActor, so any client/server timeline
// desync silently executed the wrong fighter's skill.
//
// t157：未知/阵亡/零 agID **不再回落** CurrentActor/Players[1]。旧回落链会把
// 「阵亡战姬的 TableID」静默换成当前活着的另一名单位，6018 里出现别人的技能与
// 命中（死 ID → 活 CurrentActor 错位）；fighterByID 已排除阵亡，解析失败即拒绝
// （errorCode=1001、零命中、不占回合、不改任何状态）。合法调用方（6017 必填
// agID、自动代打/RTA/敌方 AI 传 actor.ID）都带真实单位 ID，不受影响。
// ExecuteSkill 执行一次技能（无段内额外 buff 施加）。
func (e *CombatEngine) ExecuteSkill(agID int32, skillIdx int32, targetPos int32) *SkillExecutionResult {
	return e.executeSkillInternal(agID, skillIdx, targetPos, nil, false, false)
}

// ExecuteSkillForActor is the instance-exact compatibility entry for callers
// that already hold the fighter selected by battle flow.
func (e *CombatEngine) ExecuteSkillForActor(actor *CombatFighter, skillIdx int32, targetPos int32) *SkillExecutionResult {
	return e.executeSkillForActorInternal(actor, skillIdx, targetPos, nil, false, false)
}

// ExecuteExtraSkill 执行非自身回合的额外行动（如反击、援护、追击）。
// 不占用本轮行动标记（actedThisRound 不置 true），不覆盖主要当前行动者。
func (e *CombatEngine) ExecuteExtraSkill(agID int32, skillIdx int32, targetPos int32) *SkillExecutionResult {
	return e.executeSkillInternal(agID, skillIdx, targetPos, nil, true, false)
}

func (e *CombatEngine) ExecuteExtraSkillForActor(actor *CombatFighter, skillIdx int32, targetPos int32) *SkillExecutionResult {
	return e.executeSkillForActorInternal(actor, skillIdx, targetPos, nil, true, false)
}

// ExecuteSkillWithForcedCasts 是**测试/未来配表扩展专用**入口：在段窗口内施加
// 调用方显式给定的 buff。
//
// 【t52 纪律】生产路径禁止调用它 —— 生产技能 → BUFF 状态装配只有一条权威通道：
// 构建期 AttachPassiveSkills 按 SkilloverviewData.lvNPassive 挂载永久 buff
// （见 passive.go 头注释：主动技能段内 buff 在配表中没有任何结构化映射，
// SkillsumData / SkillbranchData / SkillshowData 已逐表核查）。
// t48 遗留的"调用方显式传 BuffCast"临时形态因此被降级为本入口，
// 唯一使用者是 server/tests/stage_presentation_test.go（验证 postbe/postbs 分流）。
//
// 门控语义保持不变（t24/B13 ① + t61 ①）：每条 cast 只在本技能实际施放对象
// （castTargets / specialStageCastTargetsLocked）中落地 —— 见
// server/tests/special_cast_gate_test.go 的两条守护。需要"显式落点、不过门控"的
// 段表现通道用例请用 ExecuteSkillWithExplicitCasts。
func (e *CombatEngine) ExecuteSkillWithForcedCasts(agID int32, skillIdx int32, targetPos int32, casts []BuffCast) *SkillExecutionResult {
	return e.executeSkillInternal(agID, skillIdx, targetPos, casts, false, false)
}

// ExecuteSkillWithExplicitCasts 是 ExecuteSkillWithForcedCasts 的"显式落点"变体：
// casts 里的 (Side,Pos) 由调用方给定即权威落点，不再用本技能的 targetlist 二次门控。
//
// t81：段表现（CombatStageDataBag prebe/prebs/postbe/postbs）的通道用例需要
// 「攻击技 + 给己方挂 buff」这种组合 —— 普攻/必杀的 targets 全是敌方，己方目标
// 不在其中，按门控会被整段跳过，postbe(10) 恒为 0。本入口只服务该测试场景，
// 生产路径的 casts 恒为 nil，行为不变。
func (e *CombatEngine) ExecuteSkillWithExplicitCasts(agID int32, skillIdx int32, targetPos int32, casts []BuffCast) *SkillExecutionResult {
	return e.executeSkillInternal(agID, skillIdx, targetPos, casts, false, true)
}

// explicitCasts 为 true 时 casts 是【调用方显式指定的落点】（ExecuteSkillWithForcedCasts，
// 测试/未来配表扩展通道），applyStageCastsLocked 不再按本技能实际施放对象二次门控；
// 生产技能（casts==nil）不受影响。
// executeSkillInternal 是加锁外壳；真正的实现在 executeSkillLocked。
func (e *CombatEngine) executeSkillInternal(agID int32, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool) *SkillExecutionResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.executeSkillLocked(agID, skillIdx, targetPos, casts, isExtraAction, explicitCasts)
}

func (e *CombatEngine) executeSkillForActorInternal(actor *CombatFighter, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool) *SkillExecutionResult {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.executeSkillForActorLocked(actor, skillIdx, targetPos, casts, isExtraAction, explicitCasts)
}

// executeSkillLocked 是 executeSkillInternal 的**锁内 primitive**（调用方必须已持 e.mu）。
// t35：反击/援助是"同周期内"的额外行动（t46 §A：COUNTER/ADDITION 在同周期播完才 RoundEnd→6019），
// 因此必须能在已持锁的伤害结算路径内就地执行，而不是等到下一周期。
// 直接调用 ExecuteExtraSkill 会因 sync.Mutex 非重入而死锁（ExecuteExtraSkill → executeSkillInternal → Lock）。
// 本函数拆出后，公共入口的加锁语义完全不变，生产行为不变。
func (e *CombatEngine) executeSkillLocked(agID int32, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool) *SkillExecutionResult {
	return e.executeSkillWithOverrideLocked(agID, skillIdx, targetPos, casts, isExtraAction, explicitCasts, nil)
}

func (e *CombatEngine) executeSkillForActorLocked(actor *CombatFighter, skillIdx int32, targetPos int32, casts []BuffCast, isExtraAction bool, explicitCasts bool) *SkillExecutionResult {
	return e.executeSkillWithOverrideForActorLocked(actor, skillIdx, targetPos, casts, isExtraAction, explicitCasts, nil)
}

// CurrentActorMatchesSkillRequest applies the client 6017 ownership check.
// Explicit TableID calls outside the network ingress retain the legacy API
// semantics through ExecuteSkill.
func (e *CombatEngine) CurrentActorMatchesSkillRequest(agID int32) bool {
	if e == nil || agID == 0 {
		return false
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	return e.CurrentActor != nil && !e.CurrentActor.IsDead &&
		e.CurrentActor.Side != SideEnemy && e.CurrentActor.ID == agID
}

// executeSkillWithOverrideLocked 的整请求执行器已按业务阶段分解到 skillfw_live_cast.go
// （准入/费用/目标/Project）、skillfw_live_effects.go（数值/收益/状态）与
// skillfw_live_reactions.go（命中级与施放级反应）。引擎不再有第二个施法控制流。

// appendCastCooldownLocked 把本次施法技能的当前冷却追加进 6018 的 cdlist（t11/B2）。
//
// 为什么必须下发：客户端的技能冷却只有一个真源 —— 6014/6016 的 skilllist.cd
// （work/device_lua_all/CombatActorBase.lua:240 初值、:432 回合开始覆盖）与
// 6018/6016 的 cdlist（RefreshSkill :264-303 只读 cd 字段）。真机 Lua 里没有任何
// 本地 CD 递减，ForceChangeSkillCD（:305-315）也没有调用点。旧码只在两条
// kill-reset 特判里写 cdlist，普通施法写进 SkillListPb 却不进 cdlist ⇒ 施法后
// 本回合剩余时间里客户端仍把该技能画成「可用」（额外行动/连续行动可直接再放）。
//
// 去重：kill-reset（engine_skill.go 的 15002502 / 15021802 分支）已用 cd=0 写入
// 同 skillovid 的条目，这里以它为准直接返回，绝不覆盖成施法后的非零值。
func (e *CombatEngine) appendCastCooldownLocked(res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill) {
	// Phase1C P1-12：允许有基础冷却的技能（sk.Cooldown>0）在被减 CD 至 0 时也同步 cd=0 到 6018 cdlist；
	// 仍跳过无冷却普攻（Cooldown<=0 且 CurrentCD<=0）。
	if res == nil || actor == nil || sk == nil || (sk.CurrentCD <= 0 && sk.Cooldown <= 0) {
		return
	}
	for _, cd := range res.CooldownUpdates {
		if cd != nil && cd.GetSkillovid() == sk.OverviewID {
			return
		}
	}
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	// t235：条目 pos 取 actor.Position（旧码复用 SkillListPb 条目，pos=技能槽位键）。
	// 命中条件仍等价：buildCdlistEntry 对「不在 actor.Skills 里的合成技能」返回 nil，
	// 与旧实现「SkillListPb 里找不到该 skillovid 就不下发」一致。
	if entry := buildCdlistEntry(actor, sk, e.Players, e.Enemies); entry != nil {
		res.CooldownUpdates = append(res.CooldownUpdates, entry)
	}
}

// specialStageCastTargetsWithPosLocked 取特殊技段内 buff 的落点对象：
//   - 复活 / 赋自身免疫优先沿用既有专用对象规则；
//   - boxType!=1（己方池支援/回血类）：回落施法者自身；
//   - boxType==1（敌方池特殊技）：与常规单体索敌同源，遵守挑衅、隐匿/不可指定池与玩家手选 targetPos，
//     targetPos<=0 或失效时回落最前排存活敌人（不再强行丢弃 targetPos 硬选 1 号位）。
func specialStageCastTargetsWithPosLocked(e *CombatEngine, sk *CombatSkill, actor *CombatFighter, targetPos int32) []*CombatFighter {
	// t42：复活技的段内附加状态必须落到本次复活的单位，不能按 boxType!=1
	// 回落到施法者（否则 15010103 的无敌会挂到复活者自己身上）。
	if sk != nil && sk.OverviewID == 15905102 {
		return []*CombatFighter{actor}
	}
	if sk != nil && t42Is150124ReviveSkill(sk.OverviewID) {
		if revived := e.t42SpawnedFightersLocked(); len(revived) > 0 {
			return revived
		}
		return nil
	}
	if sk != nil && isT42ReviveSkill(sk.OverviewID) {
		if revived := e.t42SpawnedFightersLocked(); len(revived) > 0 {
			return revived
		}
		if sk.OverviewID == t42ReviveSingleSkill {
			pool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
			if targets := SelectSkillTargets(pool, sk.TargetAmount, sk.TargetOnly, targetPos); len(targets) > 0 {
				return targets
			}
		}
	}
	// B03-G04 续接：15006611（专武+1 攻城形态 S2）的 Desc2 只有一条〈免疫〉，原文
	// 「…之后赋予自身〈免疫〉状态，持续 2 回合」明确是**自身**状态。按 boxType==1 的
	// 默认回落会把它挂到最前排敌人身上（错落点），故按原文把落点钉为施法者自身。
	// B03-G04（t23）：判据由 id 名单改为原文「赋予自身〈免疫〉」⇒ 15006611/612/613/614 与
	// 互斥形态 621..624 的 Desc2〈免疫〉全部落到施法者自身，不再按 boxType==1 回落到敌人。
	if sk != nil && l04TextHas(sk, "赋予自身〈免疫〉") {
		return []*CombatFighter{actor}
	}
	if sk != nil && sk.BoxType != 1 {
		return []*CombatFighter{actor}
	}
	if taunt := e.tauntSourceLocked(actor); taunt != nil && !taunt.IsDead && taunt.Side != actor.Side {
		return []*CombatFighter{taunt}
	}
	pool := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
	amount := int32(1)
	targetOnly := int32(0)
	if sk != nil {
		if sk.TargetAmount != 0 {
			amount = sk.TargetAmount
		}
		targetOnly = sk.TargetOnly
	}
	pool = e.b03L04DesignationPool(pool, amount)
	if targets := SelectSkillTargets(pool, amount, targetOnly, targetPos); len(targets) > 0 {
		return targets
	}
	return nil
}

// applyStageCastsLocked 在段窗口内施加 buff。t24/B13 ①：落点由「阵营门控」
// （旧 ownSideOnly = boxType!=1 二次判定）改为「本技能实际施放对象」同源驱动：
// 每条 cast 只在 targets 中确实存在的 (Side, Pos) 上落地；targets 为空（非治疗
// 己方池技无 recipients 时回落施法者）则整段不施加，与 active_buffs.go 的
// recipients 分发口径一致。
func (e *CombatEngine) applyStageCastsLocked(casts []BuffCast, targets []*CombatFighter, source *CombatFighter, explicit bool) {
	for _, c := range casts {
		// explicit=true：调用方显式给定的 (Side,Pos) 即权威落点（只校验单位存在，
		// 由 applyBuffLocked 兜底），不做「本技能实际施放对象」门控 —— 见
		// ExecuteSkillWithForcedCasts 的注释；生产路径 casts 恒为 nil，不受影响。
		if !explicit {
			hit := false
			for _, t := range targets {
				if t != nil && t.Side == c.Side && t.Position == c.Pos {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		spec := &BuffSpec{StateID: c.StateID, Duration: c.Duration, EffectID: c.EffectID, Label: c.Label}
		if source != nil && isAttackSnapshotDOTState(c.StateID) {
			spec.WithSourceAtkSnapshot(source.EffectiveAtk())
		}
		e.applyBuffLocked(c.Side, c.Pos, spec)
	}
}

// t39CritRoll overrides the primary and compatibility critical rolls in tests.
var t39CritRoll func(int32) bool

// SetCritRollForTest overrides a roll and returns a function to restore it.
// Passing nil uses the production random source.
func SetCritRollForTest(fn func(eCrit int32) bool) func() {
	old := t39CritRoll
	t39CritRoll = fn
	return func() { t39CritRoll = old }
}

func legacyCritRoll(e *CombatEngine, target *CombatFighter, criticalChance int32) bool {
	if hook := t39CritRoll; hook != nil {
		return hook(criticalChance)
	}
	return e.rollCriticalLocked(target, criticalChance, "legacy:critical")
}

// extraTurnTarget 是文案解析出的追加回合目标集合。
type extraTurnTarget int

const (
	extraTurnNone extraTurnTarget = iota
	extraTurnSelf
	extraTurnSingleOtherAlly
	extraTurnAllOtherAllies
	extraTurnAllAllies
	extraTurnSelectedTarget
)

// extraTurnGrant 是技能文案中「追加回合/额外回合」的完整语义。
//
// t35：条件不再只靠四个 bool，而是 t35ExtraTurnRule 的语法结果；四个 bool 保留为
// 兼容字段（既有用例与门都读它们），由规则派生，语义不变。
type extraTurnGrant struct {
	Target            extraTurnTarget
	RequireKill       bool
	RequireTeamDebuff bool
	RequireCrit       bool
	RequireMultiCrit  bool
	Rule              t35ExtraTurnRule
}

func stripSkillTextTags(s string) string {
	return strings.TrimSpace(skilltext.StripMarkup(s))
}

// extraTurnGrantForSkill 从 SkilloverviewData.lvNDesc 原文解析追加回合语义。
//
// 判定顺序：只取包含「追加回合/额外回合」的那一句 → 解析可落地条件（击杀、
// 己方目标处于减益、暴击、至少两名目标暴击）→ 解析目标（除自身外单体/全体、
// 自身、全体己方）。无法判定的触发条件（成功添加减益、目标身上存在某状态、
// 行动条为0、受到攻击/回合结束等被动触发、概率触发、命中触发）一律返回
// none：宁可不下发，也不凭技能 id 猜测。15021802 等无 lvNDesc 的技能由既有
// 硬编码特判保留，不在此表扩张。
func extraTurnGrantForSkill(sk *CombatSkill) extraTurnGrant {
	if sk == nil || sk.IsPassive {
		return extraTurnGrant{}
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return extraTurnGrant{}
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return extraTurnGrant{}
	}
	level := sk.SkillLevel
	if level <= 0 {
		level = 1
	}
	// t35：读**当级精确**原文（t144 口径）。ActiveDescFor 在缺级时会近填相邻等级，
	// 造成「非法等级读到高级文案」的错给；exact 通道缺级返回空 ⇒ 自然 fail-closed。
	desc := stripSkillTextTags(ov.ActiveDescForExactParse(level))
	if desc == "" {
		return extraTurnGrant{}
	}
	// B-P1-06：双形态共文技能（15006603 攻城形态 vs 15006606 特种形态）先按形态切分对应行，
	// 避免攻城形态 AoE 错吃特种形态的「击杀目标时获得〈追加回合〉」。
	desc = t115FormClause(desc, sk.OverviewID)
	clause := ""
	for _, part := range strings.FieldsFunc(desc, func(r rune) bool {
		return r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
	}) {
		if strings.Contains(part, "追加回合") || strings.Contains(part, "额外回合") {
			clause = strings.TrimSpace(part)
			break
		}
	}
	if clause == "" {
		return extraTurnGrant{}
	}
	g := extraTurnGrant{}
	// t35：条件语法（取代 t39 的 10 词黑名单裸表）。不可求值/未识别的条件一律
	// fail-closed 返回 none——宁可不下发，也不按「主语省略=自身」默认给正效果。
	rule := t35ParseExtraTurnRule(clause)
	g.Rule = rule
	if rule.has(t35CondUnevaluable) {
		t275LogOnce("t35:extraturn:"+itoa32(sk.OverviewID),
			"[Combat] t35 追加回合条件不可求值（不下发） skill=%d lv=%d why=%s",
			sk.OverviewID, sk.SkillLevel, rule.Why)
		return extraTurnGrant{}
	}
	// t334：解析层认得出、但**本通道没有求值载体**的两族必须 fail-closed，不能静默忽略：
	//   · t82CondCastDeflected「本次攻击产生偏斜时」（15006093 等）——偏斜事实由条件事件族消费；
	//   · t82CondAllyExtraAttackThreshold「队友每进行 N 次追加攻击后」（15021703 RANK5）——
	//     计数由 t82 追加攻击计数通道消费。
	// 忽略它们会让「附加条件」变成「无条件」（实测 15006093 BOSS 波次与 15021703 都误发追加回合，
	// TestT70NaturalD1DeflectBossWave / TestT70NaturalD1EveryNGirl / TestT35D1ExtraTurnGatedByText 全红）。
	if rule.has(t82CondCastDeflected) || rule.has(t82CondAllyExtraAttackThreshold) {
		t275LogOnce("t334:extraturn:"+itoa32(sk.OverviewID),
			"[Combat] t334 追加回合条件在本通道无载体（不下发） skill=%d lv=%d conds=%v",
			sk.OverviewID, sk.SkillLevel, rule.Conds)
		return extraTurnGrant{}
	}
	g.RequireKill = rule.has(t35CondKill)
	g.RequireTeamDebuff = rule.has(t35CondTeamDebuff)
	g.RequireMultiCrit = rule.has(t35CondMultiCrit)
	g.RequireCrit = rule.has(t35CondCrit) && !g.RequireMultiCrit
	switch {
	case strings.Contains(clause, "除自身以外单体己方"),
		strings.Contains(clause, "除自身以外1名己方"),
		strings.Contains(clause, "除自身外1名己方"),
		strings.Contains(clause, "除自身外的1名己方"):
		g.Target = extraTurnSingleOtherAlly
	case strings.Contains(clause, "除自身外") && strings.Contains(clause, "全体己方"):
		g.Target = extraTurnAllOtherAllies
	case strings.Contains(clause, "使自身获得"),
		strings.Contains(clause, "赋予自身"),
		strings.Contains(clause, "自身获得"):
		g.Target = extraTurnSelf
	case strings.Contains(clause, "全体己方"):
		g.Target = extraTurnAllAllies
	case strings.Contains(clause, "1名己方"):
		g.Target = extraTurnSingleOtherAlly
	case strings.Contains(clause, "赋予目标"),
		strings.Contains(clause, "使目标获得"):
		g.Target = extraTurnSelectedTarget
	default:
		// 「在形态间切换，并获得追加回合」等主语省略句：施法者自身。
		g.Target = extraTurnSelf
	}
	return g
}

// applyTextExtraTurnGrantLocked 把文案语义落到 extraTurnQueue 与 51999002 表现。
// 调用方持 e.mu（executeSkillInternal），因此不能调用带锁的 QueueExtraRoundDisplay，
// 直接按同一 wire 结构写入 stagePreEffects（prebe，11026 族 = buffeff_text_51999002）。
func (e *CombatEngine) applyTextExtraTurnGrantLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, kills int, res *SkillExecutionResult) {
	if actor == nil || res == nil {
		return
	}
	g := extraTurnGrantForSkill(sk)
	if g.Target == extraTurnNone {
		return
	}
	if g.RequireKill && kills <= 0 {
		return
	}
	if g.RequireTeamDebuff && !e.hasLivingTeamDebuffLocked(actor.Side) {
		return
	}
	critTargets := 0
	for _, h := range res.TargetHits {
		if h.DmgType == 3 {
			critTargets++
		}
	}
	if g.RequireCrit && critTargets == 0 {
		return
	}
	if g.RequireMultiCrit && critTargets < 2 {
		return
	}
	// t35：新增可求值条件（全部读「结算后」的真实战场状态，不读文本里的占位数字）。
	// 击杀族在语法层已归一成 Rule；这里与旧 bool 门并列，保证「未击杀不下发」。
	if g.Rule.has(t35CondKill) && kills <= 0 {
		return
	}
	if g.Rule.has(t35CondTargetState) {
		// 「若攻击后目标处于〈X〉状态，则…」：X 由本技能自己的 Desc2 spec 名解析；
		// 解析不到（无同名 spec）⇒ 不可求值 ⇒ 不下发，绝不默认满足。
		states, ok := t35ResolveCondStates(sk.OverviewID, sk.SkillLevel, g.Rule.StateName)
		if !ok {
			t275LogOnce("t35:extraturn:state:"+itoa32(sk.OverviewID),
				"[Combat] t35 追加回合条件状态无载体（不下发） skill=%d lv=%d state=%s",
				sk.OverviewID, sk.SkillLevel, g.Rule.StateName)
			return
		}
		if !t35TargetHoldsAnyState(targets, states) {
			return
		}
	}
	if g.Rule.has(t35CondAllEnemiesDebuffed) && !e.t35AllFoesDebuffed(actor) {
		return
	}
	if g.Rule.has(t35CondAnyTargetDebuffMin) && !e.t35AnyFoeDebuffCountAtLeast(actor, g.Rule.DebuffMin) {
		return
	}
	if g.Rule.has(t35CondSelfEnergy) && !t35EnergyCondSatisfied(actor, g.Rule.EnergyOp, g.Rule.EnergyVal) {
		return
	}
	e.queueExtraTurnForGrantTargetLocked(actor, g.Target, targets)
}

func (e *CombatEngine) queueExtraTurnForGrantTargetLocked(actor *CombatFighter, target extraTurnTarget, targets []*CombatFighter) {
	switch target {
	case extraTurnSelf:
		e.t39QueueExtraTurnLocked(actor)
	case extraTurnSingleOtherAlly:
		for _, f := range targets {
			if f != nil && f != actor && !f.IsDead {
				e.t39QueueExtraTurnLocked(f)
				return
			}
		}
	case extraTurnAllOtherAllies:
		team := e.teamForSideLocked(actor.Side)
		for _, pos := range combatPositions() {
			if f := team[pos]; f != nil && f != actor && !f.IsDead {
				e.t39QueueExtraTurnLocked(f)
			}
		}
	case extraTurnAllAllies:
		team := e.teamForSideLocked(actor.Side)
		for _, pos := range combatPositions() {
			if f := team[pos]; f != nil && !f.IsDead {
				e.t39QueueExtraTurnLocked(f)
			}
		}
	case extraTurnSelectedTarget:
		for _, f := range targets {
			if f != nil && !f.IsDead {
				e.t39QueueExtraTurnLocked(f)
				return
			}
		}
	}
}

// queueExtraTurnDedupLocked 保留 5115/5116 禁制、死亡边界与队列去重，仅当本次确实入队时返回 true。
func (e *CombatEngine) queueExtraTurnDedupLocked(f *CombatFighter) bool {
	if e == nil || f == nil || f.IsDead || e.FighterForbidsExtraTurnLocked(f) {
		return false
	}
	key := actorKey(f)
	for _, q := range e.extraTurnQueue {
		if q.owner == f && q.key == key && q.reviveSeq == f.reviveSeq {
			return false
		}
	}
	before := len(e.extraTurnQueue)
	e.queueExtraTurnLocked(f)
	return len(e.extraTurnQueue) > before
}

// t39QueueExtraTurnLocked 是主动施放追加回合的文案路径入口：保留 5115 禁制、
// 死亡边界与队列去重，并为每个真正入队的单位补一条 11026 追加回合表现（prebe）。
func (e *CombatEngine) t39QueueExtraTurnLocked(f *CombatFighter) {
	if !e.queueExtraTurnDedupLocked(f) {
		return
	}
	e.stagePreEffects = append(e.stagePreEffects, buffEffectWire{
		Side: string(f.Side), Pos: f.Position, EffectID: ExtraRoundEffectID(),
	})
}

// t39QueueExtraTurnPostLocked 是受击触发追加回合的文案路径入口：保留 5115 禁制、
// 死亡边界与队列去重，通过 queueBuffEffectLocked 把 11026 表现放到 postbe(10)/roundendbe(8)
// （绝不写 stagePreEffects / prebe(8)）。
func (e *CombatEngine) t39QueueExtraTurnPostLocked(f *CombatFighter) bool {
	if !e.queueExtraTurnDedupLocked(f) {
		return false
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side: string(f.Side), Pos: f.Position, EffectID: ExtraRoundEffectID(),
	})
	return true
}

// splitTargetPosPresent 报告 targetPos 是否仍在本次实际结算的 targets 里（t179 S6 判据）。
//
// 用于「主目标已死/被替换/位置为空」的保守口径：此时全体按附目标倍率结算，
// 绝不把主目标倍率发给任何其他目标（原文在原版此场景的行为未知，见 U1/U2）。
func splitTargetPosPresent(targets []*CombatFighter, targetPos int32) bool {
	for _, f := range targets {
		if f != nil && !f.IsDead && f.Position == targetPos {
			return true
		}
	}
	return false
}

// t179HealSegValues 把「一次合同治疗量」按既有段权重摊成协议段值。
//
// 正权重按比例截断，末个正权重段收尾。全无有效权重时沿用末段兜底。
func t179HealSegValues(amount int32, rates []float64) (int32, []int32) {
	return splitWeightedTotal(amount, rates)
}

// splitWeightedTotal divides a fixed total without applying a new per-segment floor.
func splitWeightedTotal(amount int32, rates []float64) (int32, []int32) {
	amount = max(amount, 0)
	seg := make([]int32, len(rates))
	if amount == 0 || len(rates) == 0 {
		return amount, seg
	}
	last := -1
	var sum float64
	for i, r := range rates {
		if r > 0 {
			last = i
			sum += r
		}
	}
	if last < 0 {
		seg[len(seg)-1] = amount
		return amount, seg
	}
	left := amount
	for i, r := range rates[:last] {
		if r > 0 {
			// A decimal weight sum can put an exact integer one ULP below
			// its boundary (21 * 0.1 / (0.1+0.2)). Keep true fractions truncated.
			share := float64(amount) * r / sum
			seg[i] = min(left, boundedCombatInt32(math.Nextafter(share, math.Inf(1))))
			left -= seg[i]
		}
	}
	seg[last] = left
	return amount, seg
}
