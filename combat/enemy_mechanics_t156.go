package combat

// t156 —— 敌人/BOSS 原文明示的行动条与冷却效果（cast 时真实结算）。
//
// 背景：t141 只恢复了敌方「首句主伤害倍率」36 cell；敌人专属技能（config
// IsEnemyExclusiveSkill，1426 id）里其余原文明示、且**没有 Desc2 状态载体**的效果仍无
// enemy 侧消费者。本文件先落三类只能由原文给出量、引擎已有真实挂载点的效果（有 Desc2
// 状态载体的「状态/属性/DOT/HOT/盾」走既有 active_buffs 通用消费者，不在本文件重复）：
//   1. 「（并）推进自身行动条 N%」                         —— 施放后推进施法者自身（并入
//      postActionProceeding，在攻方 Proceeding 归零之后再生效，与 t125/t139 同域）；
//   2. 「击退/削减（全体/单体/随机N名）敌方目标行动条 N%」  —— 施放时削减对手行动条；
//   3. 「使全体己方目标技能冷却时间减少 N 回合」            —— 本次施法 CD 写入之后整体减 N。
//
// 纪律（全部 fail-closed，不猜）：
//   - 只对**确凿敌方专属**技能生效（config.IsEnemyExclusiveSkill），玩家共享 id 不走这里；
//   - 只对**主动**技能、敌方阵营施法者生效（被动触发时机本文件不可见）；
//   - 原文取自 t144 唯一取源口 t144ExactTexts（合法等级 + 精确原文，不近填、无则跳过）；
//   - 命中句出现触发/条件/双档词（时/后/若/每/当/暴击/击杀/强化为…）视为条件语义，整句跳过；
//   - 每类只取第一个命中值，不做多档强化推演；数值越界（<=0 或 >100%）跳过。

import (
	"regexp"
	"strconv"
	"sync"

	"server/config"
)

var (
	// 原文两种写法：「推进自身行动条 30%」与「为自身推进行动条 30%」。
	reT156SelfGauge    = regexp.MustCompile(`(?:推进|为自身推进)自身行动条\s*(\d+(?:\.\d+)?)\s*%`)
	reT156SelfGaugeAlt = regexp.MustCompile(`为自身推进行动条\s*(\d+(?:\.\d+)?)\s*%`)
	reT156KnockEnemy   = regexp.MustCompile(`(?:击退|削减)(?:全体|单体|随机\s*\d+\s*名)?敌方(?:全体)?目标行动条\s*(\d+(?:\.\d+)?)\s*%`)
	// 己方减速两种原句：「使全体己方目标技能冷却时间减少 N 回合」与
	// 「为除自身外 N 名己方目标减少全部技能冷却时间 N 回合」。
	reT156AllyCD     = regexp.MustCompile(`使全体(?:己方|我方|友方)目标技能冷却时间减少\s*(\d+)\s*回合`)
	reT156AllyCDAlts = regexp.MustCompile(`为除自身外\s*(\d+)\s*名己方目标减少全部技能冷却时间\s*(\d+)\s*回合`)
	// reT156Conditional 条件/触发语义标记：命中即视为「不是 cast 时无条件效果」。
	// 必须是**触发短语**，不能用裸「时/后」（会误伤「冷却时间」这类词）。
	// B-P0-07 & B-P2-01：补齐「击杀目标时」「每成功」「目标没有增益状态时」「解除成功时」「成功添加」，
	// 拦截 15110402 / 15010292 / 15016476 / 15103504 的条件推条误伤。
	reT156Conditional = regexp.MustCompile(`受到攻击时|受到伤害时|受击时|回合开始时|回合结束时|战斗开始时|使用后|攻击后|行动后|击杀时|击杀目标时|暴击时|若|每当|每回合|每有|每成功|目标没有增益状态时|解除成功时|成功添加|强化为`)
)

// t156Spec 是某技能某等级在**施放时**可无条件结算的原文效果。
type t156Spec struct {
	SelfGauge  float64 // 推进自身行动条比例（0.30 = 30%）
	EnemyGauge float64 // 削减敌方行动条比例
	AllyCD     int32   // 己方技能冷却减少回合数
	AllyCDPick int32   // 0 = 全体己方；N = 「除自身外 N 名己方目标」
}

func (sp t156Spec) empty() bool {
	return sp.SelfGauge <= 0 && sp.EnemyGauge <= 0 && sp.AllyCD <= 0
}

var t156Cache sync.Map // "ovID/lv" -> t156Spec

func t156ParseSpec(overviewID, level int32) (t156Spec, bool) {
	key := strconv.Itoa(int(overviewID)) + "/" + strconv.Itoa(int(level))
	if v, ok := t156Cache.Load(key); ok {
		sp, _ := v.(t156Spec)
		return sp, !sp.empty()
	}
	var sp t156Spec
	for _, text := range t144ExactTexts(overviewID, level) {
		plain := config.StripDescTags(text)
		for _, sentence := range t31SplitSentences(plain) {
			if reT156Conditional.MatchString(sentence) {
				continue
			}
			if m := reT156SelfGauge.FindStringSubmatch(sentence); m != nil && sp.SelfGauge == 0 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 100 {
					sp.SelfGauge = v / 100.0
				}
			} else if m := reT156SelfGaugeAlt.FindStringSubmatch(sentence); m != nil && sp.SelfGauge == 0 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 100 {
					sp.SelfGauge = v / 100.0
				}
			}
			if m := reT156KnockEnemy.FindStringSubmatch(sentence); m != nil && sp.EnemyGauge == 0 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 100 {
					sp.EnemyGauge = v / 100.0
				}
			}
			if m := reT156AllyCD.FindStringSubmatch(sentence); m != nil && sp.AllyCD == 0 {
				if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 10 {
					sp.AllyCD = int32(v)
				}
			}
			if m := reT156AllyCDAlts.FindStringSubmatch(sentence); m != nil && sp.AllyCD == 0 {
				pick, err1 := strconv.Atoi(m[1])
				cd, err2 := strconv.Atoi(m[2])
				if err1 == nil && err2 == nil && pick > 0 && pick <= 6 && cd > 0 && cd <= 10 {
					sp.AllyCD = int32(cd)
					sp.AllyCDPick = int32(pick)
				}
			}
		}
	}
	t156Cache.Store(key, sp)
	return sp, !sp.empty()
}

// T156AppliesForTest 暴露门禁结果给用例（只读）：阵营/被动/确凿敌方专属三条门都过才算 true。
func T156AppliesForTest(e *CombatEngine, actor *CombatFighter, sk *CombatSkill) bool {
	sp, ok := e.t156Applicable(actor, sk)
	return ok && !sp.empty()
}

// T156SpecForTest 暴露解析结果给用例（只读，避免用例自造规则）。
func T156SpecForTest(overviewID, level int32) (selfGauge, enemyGauge float64, allyCD int32, ok bool) {
	sp, ok := t156ParseSpec(overviewID, level)
	return sp.SelfGauge, sp.EnemyGauge, sp.AllyCD, ok
}

// t156Applicable 是两条钩子共用的门禁：确凿敌方专属 + 主动技能 + 敌方阵营施法者 + 活着。
func (e *CombatEngine) t156Applicable(actor *CombatFighter, sk *CombatSkill) (t156Spec, bool) {
	if e == nil || actor == nil || sk == nil || sk.IsPassive || sk.OverviewID <= 0 || actor.IsDead {
		return t156Spec{}, false
	}
	if !actor.usesEnemySkillDefinitions() {
		return t156Spec{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil || !mgr.IsEnemyExclusiveSkill(sk.OverviewID) {
		return t156Spec{}, false
	}
	return t156ParseSpec(sk.OverviewID, sk.SkillLevel)
}

// t156EnemyCastGaugeLocked 处理行动条两类：立即削减对手行动条，并把「推进自身」的比例
// 返回给调用方并入 postActionProceeding（攻方 Proceeding 归零之后再补，避免被抹掉）。
func (e *CombatEngine) t156EnemyCastGaugeLocked(actor *CombatFighter, sk *CombatSkill) float64 {
	sp, ok := e.t156Applicable(actor, sk)
	if !ok {
		return 0
	}
	if sp.EnemyGauge > 0 {
		// 本通道只从敌方阵营施法者进入（见 t156Applicable），对手池即 e.Players。
		// 走 addProceedingLocked（负增量）：与 t35 同一挂载点，钳制到 [0,1] 并随包下发
		// beInfluence==1 的 BuffEffectDatabag；同时尊重 t72 束缚（免疫行动条增减）。
		for _, tgt := range skillFullSortedFightersLocked(e.Players) {
			if tgt == nil || tgt.IsDead {
				continue
			}
			e.addProceedingLocked(tgt, -float32(sp.EnemyGauge))
		}
	}
	return sp.SelfGauge
}

// t156EnemyCastCooldownLocked 在本次施法 CD 写入之后，按原文给同阵营全体减 N 回合。
// res 为可选发布口：省略或 nil 时保持旧语义（只减内存 CD、返回条数），供既有
// 2 参测试与无 res 调用复用；传入时把本次已减 CD 的友方逐槽追加到既有 6018
// cdlist（buildCdlistEntry / res.CooldownUpdates），**不再次减 CD**、不改目标池/门禁。
func (e *CombatEngine) t156EnemyCastCooldownLocked(actor *CombatFighter, sk *CombatSkill, res ...*SkillExecutionResult) int {
	sp, ok := e.t156Applicable(actor, sk)
	if !ok || sp.AllyCD <= 0 {
		return 0
	}
	// A-P0-08：若当前已提交的 SkillAll 冻结规则已持有同技能、同受众、同减量的主动画冷却减免（如 15111003），t156 让位避免双减 CD。
	audience := "allies"
	if sp.AllyCDPick > 0 {
		audience = "other-allies"
	}
	if e.skillFWLive != nil && e.skillFWLive.SkillAllOwnsCastCDLocked(
		SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel),
		sp.AllyCD,
		audience,
	) {
		return 0
	}
	pool := make(map[int32]*CombatFighter, len(e.teamForSideLocked(actor.Side)))
	for _, ally := range e.teamForSideLocked(actor.Side) {
		if ally == nil || ally.IsDead {
			continue
		}
		if sp.AllyCDPick > 0 && ally == actor {
			continue // 「除自身外」：施法者本人不在减 CD 目标里
		}
		pool[ally.Position] = ally
	}
	targets := make([]*CombatFighter, 0, len(pool))
	if sp.AllyCDPick > 0 {
		targets = ChooseTargets(pool, sp.AllyCDPick)
	} else {
		for _, ally := range pool {
			targets = append(targets, ally)
		}
	}
	applied := 0
	for _, ally := range targets {
		applied += t12ReduceAllCooldownsLocked(ally, sp.AllyCD)
		if len(res) == 0 || res[0] == nil {
			continue
		}
		ally.SkillListPb = BuildSkillListPb(ally, e.Players, e.Enemies)
		for _, targetSkill := range sortedSkillSlots(ally) {
			ts := ally.Skills[targetSkill]
			if ts == nil || ts.IsPassive {
				continue
			}
			if entry := buildCdlistEntry(ally, ts, e.Players, e.Enemies); entry != nil {
				res[0].CooldownUpdates = append(res[0].CooldownUpdates, entry)
			}
		}
	}
	return applied
}
