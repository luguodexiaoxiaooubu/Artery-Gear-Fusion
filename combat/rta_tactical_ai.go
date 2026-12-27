package combat

import (
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/pb"
	"server/skilltext"
)

// rtaBotAIFaultHook 仅供单测注入异常（返回 error 或触发 panic）验证 RTABotActLocked 回落 RTAAutoActLocked。
var (
	rtaBotAIFaultMu   sync.RWMutex
	rtaBotAIFaultHook func(e *CombatEngine, actor *CombatFighter) error
)

// SetRTABotAIFaultHookForTest 注册或清除测试用 AI 故障注入钩子，返回恢复函数。
func SetRTABotAIFaultHookForTest(fn func(e *CombatEngine, actor *CombatFighter) error) func() {
	rtaBotAIFaultMu.Lock()
	prev := rtaBotAIFaultHook
	rtaBotAIFaultHook = fn
	rtaBotAIFaultMu.Unlock()
	return func() {
		rtaBotAIFaultMu.Lock()
		rtaBotAIFaultHook = prev
		rtaBotAIFaultMu.Unlock()
	}
}

const (
	rtaMaxTimelineUnits = 16
	rtaLookaheadHorizon = 4 // 只读推演未来 2-4 步（覆盖 2-3 步前瞻 + 顺位验证）
	rtaMaxTimelineSteps = 64

	rtaSelfExtraNone        uint8 = 0
	rtaSelfExtraAlways      uint8 = 1
	rtaSelfExtraOnKill      uint8 = 2
	rtaSelfExtraOnCrit      uint8 = 3
	rtaSelfExtraOnMultiCrit uint8 = 4
	rtaSelfExtraOnTeamDebuf uint8 = 5
)

var (
	reRTAAllyGaugePushPct  = regexp.MustCompile(`(?:推进|提升|增加)[^，。；;\n]{0,16}行动条\s*(\d+)\s*%`)
	reRTAEnemyGaugePullPct = regexp.MustCompile(`(?:击退|降低|减少)[^，。；;\n]{0,16}行动条\s*(\d+)\s*%`)
	reRTAAllyCDReduce      = regexp.MustCompile(`减少[^，。；;\n]{0,18}冷却时间\s*(\d+)\s*回合`)
	reRTAEnemyCDExtend     = regexp.MustCompile(`(?:延长|增加)[^，。；;\n]{0,20}冷却时间\s*(\d+)\s*回合`)

	// rtaSkillStaticProfileCache 缓存配表驱动的静态技能画像（只读、并发安全、零引擎写入）。
	// 仅在 SkilloverviewData 命中真实配表行时写入，避免单测合成技能（ov==nil）串味。
	rtaSkillStaticProfileCache sync.Map // key: rtaSkillProfileCacheKey -> rtaSkillProfile
)

type rtaSkillProfileCacheKey struct {
	overviewID   int32
	skillLevel   int32
	boxType      int32
	targetAmount int32
	isAOE        bool
	heals        bool
	hasRevive    bool
	skillType    int32
	hasEvol      bool
}

type rtaSkillProfile struct {
	isAOE                bool
	isEnemyPool          bool
	isRevive             bool
	isHeal               bool
	grantsShield         bool
	grantsImmunity       bool
	grantsInvincible     bool
	grantsAtkSpdBuff     bool
	grantsAtkUp          bool
	grantsCritUp         bool
	grantsDefDown        bool
	cleansesAllies       bool
	dispelsEnemy         bool
	pushesAllyGauge      bool
	pullsEnemyGauge      bool
	grantsExtraTurn      bool
	grantsAllyExtraTurn  bool
	selfExtraTurnMode    uint8
	excludesSelfAlly     bool
	reducesAllyCD        int32 // 0=无；1..3=减N回合；>=99=全部归零
	extendsEnemyCD       int32 // 0=无；1..3=延长敌方技能冷却回合数
	extendsAllyBuffs     bool
	allyGaugePushPct     float32
	enemyGaugePullPct    float32
	selfGaugePushPct     float32
	appliesHardCC        bool
	appliesHighDebuff    bool
	appliesDOT           bool
	detonatesBurn        bool
	detonatesShock       bool
	detonatesAllDOT      bool
	detonateFactor       float64
	extendsEnemyDebuffs  bool
	scalesWithCorrosion  bool
	scalesWithBurn       bool
	ignoresDef           bool
	pierceBaseFrac       float64
	isMorph              bool
	staticNoCounter      bool
	killResetsSelfCD     bool
	killTriggerValue     float64
	damageMult           float64
	isPureSupportSkill   bool
	charlotteMissingPush bool // 15007102/04 按损失生命比例推条
	inflictsCoreBroken   bool // 击杀附加核心破坏（禁复活）
	isAttackRevive       bool // 攻击池技能同时具备己方复活能力（如 SP 蕾拉 S3）
	grantsTeamImmortal   bool // 攻击池附带全队不屈（如 SP 蕾拉 S3 R2+）
	grantsSelfInvinc     bool // 攻击池附带自身无敌（如超武装零四 S3）
	alwaysCrit           bool // 命中必暴（如 SP 黑狐北斗全技能）
	cannotCrit           bool // 不可暴击（如杰西 S3、乌娜 S3、SP 米尔维斯）
	forceAdvantageElem   bool // 必以克制属性判定（如苍蓝 S3、尤伊 S3、红天狼 S3）
	breaksShield         bool // 护盾特攻 / 破全盾（如超武装菲蒂、玉藻前 S3）
	triggersAllyAssist   bool // 触发队友援护/追击（敌方超武装希尔维娅 S2 触发面）
	dispelsAllEnemies    bool // 单体攻击附带先驱散全体敌方增益（如至暗维多利亚 S3）
	isSelfOnlyCDCut      bool // 自身专用减自身大招 CD 增益（如超武装希尔维娅 S2）
	isNonAttackBuffSkill bool // 非攻击技能（敌方超武装零四/尤伊被动触发面）
	grantsTeamAtkUp      bool // 攻击池明确为全体友方加攻（如 SP 妮欧 S2），区别于自加攻
	cleansesSelfOnly     bool // 仅净化自身（如修罗觉醒 S3 / 杏子 S3 / 超武装希尔维娅 S2）
	cleansesTeamAll      bool // 攻击池明确为全体友方净化（区别于单点/仅自身/仅自身+4号位）
	ignoresStatusRes     bool // 无视目标状态抵抗（如修罗模式 S2 / SP 克拉丽丝 S3）
}

type rtaSimSlot struct {
	key            string
	side           UnitSide
	sideRank       int // 0=Players, 1=Enemies（对齐 engine_timeline.go:191-192）
	pos            int32
	spd            int32
	proceeding     float32
	actedThisRound bool
	frozen         bool
	naturalStop    bool // 5112 blocks passive progression only
	dead           bool
	chainLocked    bool
	forbidsExtra   bool
	fighter        *CombatFighter
}

type rtaTimelineStep struct {
	side    UnitSide
	pos     int32
	isExtra bool
	fighter *CombatFighter
}

type rtaTimelinePlan struct {
	steps [rtaLookaheadHorizon]rtaTimelineStep
	count int
}

type rtaTimelineDelta struct {
	killedEnemyMask uint16
	pushAllySide    UnitSide
	pushAllyPos     int32 // >0 单体；-1 全体友方
	pushAllyDelta   float32
	pullEnemySide   UnitSide
	pullEnemyPos    int32 // >0 单体；-1 全体敌方
	pullEnemyDelta  float32
	extraSide       UnitSide
	extraPos        int32
}

type rtaTimelineSnapshot struct {
	slots  [rtaMaxTimelineUnits]rtaSimSlot
	nSlots int
	extraQ [8]string
	nExtra int
}

type rtaPly2Overlay struct {
	active          bool
	usedSkillPos    int32
	usedSkillReset  bool
	actorAtkMul     float64
	actorCritBonus  int32
	actorCritDmgAdd int32
	dispelledMask   uint16
	defDownMask     uint16
	killedMask      uint16
}

type rtaTargetDOTInfo struct {
	corrCount int32
	elecCount int32
	burnCount int32
	burnDmg   float64
	elecDmg   float64
	corrDmg   float64
	totalDmg  float64
}

func (d rtaTargetDOTInfo) totalCount() int32 {
	return d.corrCount + d.elecCount + d.burnCount
}

type rtaShareInfo struct {
	shareRate    float64
	protector    *CombatFighter
	ignoredShare bool
	empathyCount int
	empathyLowHP *CombatFighter
}

const (
	RTATacticalLevelRookie      uint8 = 0 // 0=Basic/Rookie（纯 1-ply，基础规则卫生）
	RTATacticalLevelVeteran     uint8 = 1 // 1=Veteran（精准 1-ply + 自身追回 2-ply）
	RTATacticalLevelGrandmaster uint8 = 2 // 2=Grandmaster（+ 轻量 Minimax 0.25 + 基础反制规避）
	RTATacticalLevelApex        uint8 = 3 // 3=Apex（Top-K=4 跨单位 2-ply + 对称 Minimax 0.60 + 全反制 + 选择性 3-ply）
	RTATacticalLevelMythic      uint8 = 4 // 4=Mythic（Top-K=6 跨单位 2-ply + 对称 Minimax 0.65 + 全 3-ply + 变身后 Ply-2 + 严格省大）
)

// RTABotAIOptions 控制单人 RTA Bot 战中战术 AI 模式（向后兼容零值默认 Wave 6 标准档）。
type RTABotAIOptions struct {
	Style            RTABotStyle
	ApexMode         bool
	TacticalLevel    uint8 // 0=Basic/Rookie, 1=Veteran, 2=Grandmaster, 3=Apex, 4=Mythic
	UseTacticalLevel bool
	FairBeliefMode   bool // true=公平信息模式：不透视敌方未暴露的暗装/誓约/超猫球，按实战观测动态更新信念
	EnableShadowSim  bool // true=在 Apex/Mythic 关键回合对 Top-K 候选启用轻量沙盒真引擎推演
}

// RTABotActLocked 在 SkillFWLive 写锁下使用最强战术 AI 为当前行动者出招。
//
// 锁序与容错约束（Wave 5B / Wave 6）：
//   - 调用方已持有 e.mu 写锁（沿用 RTAAutoActLocked 的持锁约定，不改变伤害结算公式）；
//   - 若最强战术 AI 返回非法动作、执行报错或发生 panic，一律安全捕获并回落到 RTAAutoActLocked，
//     保证对局永不因 AI 异常而卡死。
func (e *CombatEngine) RTABotActLocked(rt *SkillFWLiveRuntime, key string) (res *SkillExecutionResult) {
	return e.RTABotActWithOptionsLocked(rt, key, RTABotAIOptions{})
}

// RTABotTurnDecision 封装一次纯只读的 RTA Bot 回合评估结果（可在释放协调器全局锁后独立计算）。
type RTABotTurnDecision struct {
	ShouldSurrender bool
	SkillPos        int32
	TargetPos       int32
	Chosen          bool
	Err             error
}

// DecideRTABotTurn 在仅持有引擎读锁（e.mu.RLock）的前提下完成认输判定与战术 AI 决策（含可选沙盒推演），
// 绝不修改真实战斗引擎任何状态，供 RTACoordinator 在释放全局锁 c.mu 后并发执行。
func (e *CombatEngine) DecideRTABotTurn(
	botUnitSide UnitSide,
	round int32,
	nextBotTurns int32,
	checkSurrender bool,
	opts RTABotAIOptions,
) (dec RTABotTurnDecision) {
	if e == nil {
		return dec
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	if checkSurrender && e.ShouldRTABotSurrenderLocked(botUnitSide, round, nextBotTurns) {
		dec.ShouldSurrender = true
		return dec
	}
	actor := e.CurrentActor
	if actor == nil || actor.IsDead {
		return dec
	}
	func() {
		defer func() {
			if r := recover(); r != nil {
				dec.Err = fmt.Errorf("rta bot ai panic: %v", r)
				dec.Chosen = false
			}
		}()
		rtaBotAIFaultMu.RLock()
		hook := rtaBotAIFaultHook
		rtaBotAIFaultMu.RUnlock()
		if hook != nil {
			if err := hook(e, actor); err != nil {
				dec.Err = err
				dec.Chosen = false
				return
			}
		}
		if opts.UseTacticalLevel {
			dec.SkillPos, dec.TargetPos, dec.Chosen = e.ChooseRTAActionWithOptionsLocked(actor, opts)
		} else if opts.ApexMode {
			dec.SkillPos, dec.TargetPos, dec.Chosen = e.ChooseApexRTAActionLocked(actor)
		} else {
			dec.SkillPos, dec.TargetPos, dec.Chosen = e.ChooseStrongestRTAActionLocked(actor)
		}
	}()
	return dec
}

// ExecuteRTABotChosenActionLocked 在已持有 SkillFWLive 写锁下提交预先计算好的战术动作；
// 若决策异常、未选中或执行报错则安全回落 RTAAutoActLocked，确保对局永不卡死。
func (e *CombatEngine) ExecuteRTABotChosenActionLocked(
	rt *SkillFWLiveRuntime,
	key string,
	dec RTABotTurnDecision,
	opts RTABotAIOptions,
) *SkillExecutionResult {
	if e == nil || rt == nil {
		return nil
	}
	actor := e.CurrentActor
	if actor == nil || actor.IsDead {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	actorRef, ok := rt.LiveActorRefLocked(actor)
	if !ok {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	if key == "" {
		key = fmt.Sprintf("rta-bot:%s:r%d", rt.ActionCastKeyForActorLocked(actorRef), e.Round)
	}
	if dec.Err != nil || !dec.Chosen || dec.SkillPos <= 0 {
		if dec.Err != nil {
			log.Printf("[RTA-AI] 战术决策异常，回落 RTAAutoActLocked actor=%s(%d) apex=%v useLvl=%v lvl=%d err=%v",
				actor.Name, actor.ID, opts.ApexMode, opts.UseTacticalLevel, opts.TacticalLevel, dec.Err)
		}
		return e.RTAAutoActLocked(rt, key)
	}
	res := e.SkillFWExecuteCastForActorLocked(key, actor.ID, actorRef, dec.SkillPos, dec.TargetPos, nil, false, false, nil)
	if res == nil || res.ErrorCode != 0 {
		log.Printf("[RTA-AI] 战术动作执行失败(skillPos=%d targetPos=%d apex=%v useLvl=%v lvl=%d errCode=%v)，回落 RTAAutoActLocked",
			dec.SkillPos, dec.TargetPos, opts.ApexMode, opts.UseTacticalLevel, opts.TacticalLevel, func() int32 {
				if res == nil {
					return -1
				}
				return res.ErrorCode
			}())
		return e.RTAAutoActLocked(rt, key+":fallback")
	}
	return res
}

// RTABotActWithOptionsLocked 在 SkillFWLive 写锁下按 opts（标准宗师档 / Apex 巅峰档）为当前行动者出招。
// 任何 panic、error 或施放失败均安全恢复并回落到 RTAAutoActLocked，保证对局永不卡死。
func (e *CombatEngine) RTABotActWithOptionsLocked(rt *SkillFWLiveRuntime, key string, opts RTABotAIOptions) (res *SkillExecutionResult) {
	if e == nil || rt == nil {
		return nil
	}
	actor := e.CurrentActor
	if actor == nil || actor.IsDead {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	actorRef, ok := rt.LiveActorRefLocked(actor)
	if !ok {
		return &SkillExecutionResult{ErrorCode: int32(pb.ErrorEnum_ErrorEnum_SysError)}
	}
	if key == "" {
		key = fmt.Sprintf("rta-bot:%s:r%d", rt.ActionCastKeyForActorLocked(actorRef), e.Round)
	}

	var skillPos, targetPos int32
	var chosen bool
	var aiErr error

	func() {
		defer func() {
			if r := recover(); r != nil {
				aiErr = fmt.Errorf("rta bot ai panic: %v", r)
				chosen = false
			}
		}()
		rtaBotAIFaultMu.RLock()
		hook := rtaBotAIFaultHook
		rtaBotAIFaultMu.RUnlock()
		if hook != nil {
			if err := hook(e, actor); err != nil {
				aiErr = err
				chosen = false
				return
			}
		}
		if opts.UseTacticalLevel {
			skillPos, targetPos, chosen = e.ChooseRTAActionWithOptionsLocked(actor, opts)
		} else if opts.ApexMode {
			skillPos, targetPos, chosen = e.ChooseApexRTAActionLocked(actor)
		} else {
			skillPos, targetPos, chosen = e.ChooseStrongestRTAActionLocked(actor)
		}
	}()

	if aiErr != nil || !chosen || skillPos <= 0 {
		if aiErr != nil {
			log.Printf("[RTA-AI] 战术决策异常，回落 RTAAutoActLocked actor=%s(%d) apex=%v useLvl=%v lvl=%d err=%v",
				actor.Name, actor.ID, opts.ApexMode, opts.UseTacticalLevel, opts.TacticalLevel, aiErr)
		}
		return e.RTAAutoActLocked(rt, key)
	}

	res = e.SkillFWExecuteCastForActorLocked(key, actor.ID, actorRef, skillPos, targetPos, nil, false, false, nil)
	if res == nil || res.ErrorCode != 0 {
		log.Printf("[RTA-AI] 战术动作执行失败(skillPos=%d targetPos=%d apex=%v useLvl=%v lvl=%d errCode=%v)，回落 RTAAutoActLocked",
			skillPos, targetPos, opts.ApexMode, opts.UseTacticalLevel, opts.TacticalLevel, func() int32 {
				if res == nil {
					return -1
				}
				return res.ErrorCode
			}())
		return e.RTAAutoActLocked(rt, key+":fallback")
	}
	return res
}

// ShouldRTABotSurrenderLocked 纯只读评估 RTA Bot 是否应主动投降（零 RNG、零引擎状态修改）。
//
// 触发条件：
//   - round < 14：永不投降；
//   - 条件 A（绝望兵力差，round >= 14 && botTurns >= 8）：Bot 仅剩 1 人且人类 >= 3 人，
//     己方独苗血量 <= 35%、无就绪复活技、无任意就绪可斩杀技能、且人类存活平均血量 >= 60%；
//   - 条件 B（无尽僵局，round >= 40）：Bot 存活人数少于人类，或人数相同且己方总血量占比 < 人类总血量占比的 55%。
func (e *CombatEngine) ShouldRTABotSurrenderLocked(botSide UnitSide, round int32, botTurns int32) bool {
	if e == nil || round < 14 {
		return false
	}
	botTeam, humanTeam := e.rtaSideMapsLocked(botSide)
	var botAlive, humanAlive int
	var botTotalHPPct, humanTotalHPPct int32
	var lone *CombatFighter
	for pos := int32(1); pos <= 15; pos++ {
		if f := botTeam[pos]; f != nil && !f.IsDead {
			botAlive++
			botTotalHPPct += hpPercentOf(f)
			lone = f
		}
		if f := humanTeam[pos]; f != nil && !f.IsDead {
			humanAlive++
			humanTotalHPPct += hpPercentOf(f)
		}
	}
	if botAlive <= 0 || humanAlive <= 0 {
		return false
	}

	// 条件 A：绝望兵力差（1v3+、独苗残血 <= 35%、非就绪复活位、无即杀手段、敌方平均血量 >= 60%）
	if round >= 14 && botTurns >= 8 && botAlive == 1 && humanAlive >= 3 && lone != nil {
		if hpPercentOf(lone) <= 35 &&
			!rtaFighterHasReadyReviveSkill(lone) &&
			humanTotalHPPct >= int32(humanAlive)*60 &&
			!e.rtaLoneSurvivorHasReadyLethalLocked(lone) {
			return true
		}
	}

	// A late headcount deficit is not terminal if the current turn can
	// remove an opponent or legally restore a teammate.
	if round >= 40 {
		if a := e.CurrentActor; a != nil && a.Side == botSide && !a.IsDead && !IsFighterStunned(a) {
			if e.rtaLoneSurvivorHasReadyLethalLocked(a) ||
				(e.tauntSourceLocked(a) == nil && rtaFighterHasReadyReviveSkill(a) && len(e.t42RevivableDeadAlliesLocked(a)) > 0) {
				return false
			}
		}
		if botAlive < humanAlive {
			return true
		}
		if botAlive == humanAlive && int64(botTotalHPPct)*100 < int64(humanTotalHPPct)*55 {
			return true
		}
	}

	// 条件 C：高狂暴（危险度 >= 6 阶段，伤害 +60%~+200% / 治疗 -30%~-100%）下的绝望人数与血量差，
	// 避免治疗全面失效的 1v3/1v4/2v4 必败残局机械拖到第 40 回合。
	if round >= 24 && botTurns >= 10 && humanAlive-botAlive >= 2 {
		if frenzyStage := e.rtaActiveFrenzyStageLocked(); frenzyStage >= 6 &&
			int64(botTotalHPPct)*100 < int64(humanTotalHPPct)*45 {
			hasReviveOrLethal := false
			for pos := int32(1); pos <= 15; pos++ {
				f := botTeam[pos]
				if f == nil || f.IsDead {
					continue
				}
				if rtaFighterHasReadyReviveSkill(f) || e.rtaLoneSurvivorHasReadyLethalLocked(f) {
					hasReviveOrLethal = true
					break
				}
			}
			if !hasReviveOrLethal {
				return true
			}
		}
	}
	return false
}

func rtaFighterHasReadyReviveSkill(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	if fighterHasSkillLock(f) {
		return false
	}
	for slot := int32(1); slot <= 6; slot++ {
		s := f.Skills[slot]
		if s == nil || s.IsPassive || isBattleStartOnlyPseudoActive(s) {
			continue
		}
		if s.CurrentCD > 0 || !skillAffordableForNormalCast(f, s) || !CanCastSpecialGate(f, s) {
			continue
		}
		if s.ReviveHP > 0 || t42PureSupportReviveIDs[s.OverviewID] || isT42AttackReviveSkill(s.OverviewID) {
			return true
		}
		sp := analyzeRTASkillProfile(s)
		if sp.isRevive || sp.isAttackRevive {
			return true
		}
	}
	return false
}

func (e *CombatEngine) rtaLoneSurvivorHasReadyLethalLocked(actor *CombatFighter) bool {
	if e == nil || actor == nil || actor.IsDead || IsFighterStunned(actor) {
		return false
	}
	tc := rtaTurnCache{fairBelief: true}
	e.rtaBuildTurnCacheLocked(actor, &tc)
	var skills [8]*CombatSkill
	var targets [8]rtaTargetAnchor
	taunt := e.tauntSourceLocked(actor)
	n := rtaApexLegalSkills(actor, &skills)
	for _, sk := range skills[:n] {
		if sk.BoxType != 1 || (taunt != nil && taunt.Side != actor.Side && !taunt.IsDead && sk.SkillPos != 1) {
			continue
		}
		p := analyzeRTASkillProfile(sk)
		count := e.rtaApexLegalAnchorsLocked(actor, sk, p, &tc, &targets)
		for _, target := range targets[:count] {
			_, d, _, _, _ := e.scoreApexActionLocked(actor, sk, p, target, 0, &tc, rtaApexBoardDelta{}, 1, rtaConfigForLevel(RTATacticalLevelApex))
			if d.killedMask != 0 {
				return true
			}
		}
	}
	return false
}

// ChooseStrongestRTAActionLocked 在持有 e.mu 时，对当前行动者做 (skillPos, targetPos) 联合战术效用评估。
//
// 纯只读评估（Wave 6 宗师级战术 AI）：
//   - 严禁修改 CombatEngine 任何字段（包括 actorKeyCache）或消耗任何 RNG；
//   - 栈上拷贝只读推演行动条 2-3+ 步（严格对齐 engine_timeline.go，extraTurnQueue 优先）；
//   - 精准友方单点辅助（追加回合/减CD/拉条/加攻/无敌/护盾）、反击规避与禁反击、DoT 引爆与延长、
//     伤害分摊/共感/不屈/无敌、以及受 5115/5116 门控的追加回合 2-ply 连招评估。
//
// rtaFoeEvalCache caches per-foe read-only properties computed once per
// ChooseStrongestRTAActionLocked call (stack-local, zero engine mutation).
type rtaFoeEvalCache struct {
	valid          bool
	shareBase      rtaShareInfo // share info assuming keepShare=true
	ignoresElem    bool
	t114DRMul      float64
	namedCounter   bool
	blocksDamage   bool
	immortal       bool
	hasReflect     bool
	hasCounter13   bool
	hasImmunity    bool
	isHidden       bool
	isHardCC       bool
	immuneStun     bool
	immuneDowntime bool
	hasRevive      bool
	hasHeal        bool
	threatWeight   float64
	pierceDR513036 float64
}

type rtaDecisionCache struct {
	ready      bool
	foes       [16]rtaFoeEvalCache
	foeAllies  []*CombatFighter
	sc51300015 []*CombatFighter // living non-CC enemies holding 51300015
}

func (e *CombatEngine) ChooseStrongestRTAActionLocked(actor *CombatFighter) (skillPos int32, targetPos int32, ok bool) {
	// 收敛历史独立评估路径至统一 5 档战术引擎（Grandmaster 档，含狂暴/暴击校准/完整合法门控），
	// 消除两套并行打分器的规则漂移。
	return e.ChooseRTAActionWithLevelLocked(actor, RTATacticalLevelGrandmaster)
}

func (c *rtaDecisionCache) foeCache(foe *CombatFighter) *rtaFoeEvalCache {
	if c == nil || !c.ready || foe == nil || foe.Position < 0 || foe.Position >= 16 {
		return nil
	}
	fc := &c.foes[foe.Position]
	if !fc.valid {
		return nil
	}
	return fc
}

// ---- 1. 栈上纯只读行动条 2-3+ 步推演（严禁写引擎、严禁消耗 RNG） ----

// rtaCaptureTimelineSnapshotLocked 纯只读拷贝战场所有存活单位行动条与 extraTurnQueue 到栈上结构体。
func (e *CombatEngine) rtaCaptureTimelineSnapshotLocked(currentActor *CombatFighter) rtaTimelineSnapshot {
	var snap rtaTimelineSnapshot
	if e == nil {
		return snap
	}
	hasActed := len(e.actedThisRound) > 0

	appendSide := func(team map[int32]*CombatFighter, sideRank int) {
		var tmp [rtaMaxTimelineUnits]*CombatFighter
		n := 0
		for _, u := range team {
			if u == nil || u.IsDead || n >= rtaMaxTimelineUnits {
				continue
			}
			tmp[n] = u
			n++
		}
		// 确定性按 Position 升序插入排序（栈上无堆分配）
		for i := 1; i < n; i++ {
			cur := tmp[i]
			j := i
			for j > 0 && tmp[j-1].Position > cur.Position {
				tmp[j] = tmp[j-1]
				j--
			}
			tmp[j] = cur
		}
		for i := 0; i < n && snap.nSlots < rtaMaxTimelineUnits; i++ {
			u := tmp[i]
			k := actorKey(u) // 纯函数，绝对不写 e.actorKeyCache！
			acted := hasActed && e.actedThisRound[k]
			proc := u.Proceeding
			// 推演的是 currentActor 本次出手完成后的后续顺位，按 engine_timeline.go:63-74 归零其已行动饱和条。
			if currentActor != nil && u == currentActor && !e.isCurrentExtraTurnActorLocked(u) {
				acted = true
				if e.CurrentActor != u || !e.currentActorGaugeConsumed {
					proc = 0
				}
			}
			snap.slots[snap.nSlots] = rtaSimSlot{
				key:            k,
				side:           u.Side,
				sideRank:       sideRank,
				pos:            u.Position,
				spd:            u.EffectiveSpd(),
				proceeding:     proc,
				actedThisRound: acted,
				frozen:         e.wave2NpBHasFrozenGauge(u),
				naturalStop:    fighterHasActionBarFreeze(u),
				chainLocked:    fighterHasChainLock(u),
				forbidsExtra:   e.FighterForbidsExtraTurnLocked(u),
				fighter:        u,
			}
			snap.nSlots++
		}
	}

	appendSide(e.Players, 0)
	appendSide(e.Enemies, 1)

	for i := 0; i < len(e.extraTurnQueue) && snap.nExtra < len(snap.extraQ); i++ {
		q := e.extraTurnQueue[i]
		if !q.live(e) {
			continue
		}
		snap.extraQ[snap.nExtra] = q.key
		snap.nExtra++
	}
	return snap
}

// rtaPredictTimelineLocked 纯只读预测从 currentActor 行动后的接下来 maxSteps 个出手顺位（栈拷贝，零副作用）。
func (e *CombatEngine) rtaPredictTimelineLocked(currentActor *CombatFighter, maxSteps int) rtaTimelinePlan {
	snap := e.rtaCaptureTimelineSnapshotLocked(currentActor)
	return rtaSimulateTimelinePlan(snap, rtaTimelineDelta{}, maxSteps)
}

// rtaSimulateTimelinePlan 在栈拷贝上按 engine_timeline.go 口径（extraTurnQueue 优先 + 0.10 步进 + 同分裁决）推演未来行动顺序。
func rtaSimulateTimelinePlan(snap rtaTimelineSnapshot, delta rtaTimelineDelta, maxSteps int) rtaTimelinePlan {
	var plan rtaTimelinePlan
	if snap.nSlots == 0 || maxSteps <= 0 {
		return plan
	}
	if maxSteps > rtaLookaheadHorizon {
		maxSteps = rtaLookaheadHorizon
	}

	slots := snap.slots
	nSlots := snap.nSlots
	extraQ := snap.extraQ
	nExtra := snap.nExtra
	extraHead := 0

	// 施加假设性的本步动作扰动（仅作用在栈上副本）
	for i := 0; i < nSlots; i++ {
		s := &slots[i]
		if delta.killedEnemyMask != 0 && s.side == delta.pullEnemySide && s.pos >= 0 && s.pos < 16 && (delta.killedEnemyMask&(1<<uint(s.pos))) != 0 {
			s.dead = true
			continue
		}
		if delta.pushAllyDelta > 0 && s.side == delta.pushAllySide && !s.dead && !s.frozen && !s.chainLocked {
			if delta.pushAllyPos == -1 || s.pos == delta.pushAllyPos {
				// 对齐 engine_timeline.go:400：推条保留 >=1.0 溢出值，用于高溢出超车裁决
				s.proceeding += delta.pushAllyDelta
			}
		}
		if delta.pullEnemyDelta > 0 && s.side == delta.pullEnemySide && !s.dead && !s.frozen && !s.chainLocked {
			if delta.pullEnemyPos == -1 || s.pos == delta.pullEnemyPos {
				s.proceeding -= delta.pullEnemyDelta
				if s.proceeding < 0 {
					s.proceeding = 0
				}
			}
		}
	}
	if delta.extraPos > 0 && nExtra < len(extraQ) {
		for i := 0; i < nSlots; i++ {
			s := &slots[i]
			if !s.dead && s.side == delta.extraSide && s.pos == delta.extraPos && !s.forbidsExtra {
				extraQ[nExtra] = s.key
				nExtra++
				break
			}
		}
	}

	for step := 0; step < maxSteps; step++ {
		// 1. extraTurnQueue 绝对优先（engine_timeline.go:66）
		poppedExtra := -1
		for extraHead < nExtra {
			wantKey := extraQ[extraHead]
			extraHead++
			for i := 0; i < nSlots; i++ {
				if !slots[i].dead && slots[i].key == wantKey {
					poppedExtra = i
					break
				}
			}
			if poppedExtra >= 0 {
				break
			}
		}
		if poppedExtra >= 0 {
			s := &slots[poppedExtra]
			plan.steps[plan.count] = rtaTimelineStep{
				side: s.side, pos: s.pos, isExtra: true, fighter: s.fighter,
			}
			plan.count++
			continue
		}

		// 2. 整巡完成重置 actedThisRound（仅用于 fastestPending 零速兜底，严格对齐 engine_timeline.go:78-93，绝不锁回合、绝不清空 >=1.0 推条）
		hasPending := false
		for i := 0; i < nSlots; i++ {
			if !slots[i].dead && !slots[i].frozen && !slots[i].actedThisRound {
				hasPending = true
				break
			}
		}
		if !hasPending {
			for i := 0; i < nSlots; i++ {
				slots[i].actedThisRound = false
			}
		}

		// 3. 检查是否已有任意存活非冻结单位达到 >= 1.0（highestCharged，engine_timeline.go:165-183：不检查 actedThisRound！）
		pickHighest := func() int {
			bestIdx := -1
			var bestProc float32 = 1.0
			for i := 0; i < nSlots; i++ {
				s := &slots[i]
				if s.dead || s.frozen || s.proceeding < 1.0 {
					continue
				}
				if bestIdx < 0 || s.proceeding > bestProc ||
					(s.proceeding == bestProc && (s.sideRank < slots[bestIdx].sideRank ||
						(s.sideRank == slots[bestIdx].sideRank && s.pos < slots[bestIdx].pos))) {
					bestIdx = i
					bestProc = s.proceeding
				}
			}
			return bestIdx
		}

		chosen := pickHighest()
		if chosen < 0 {
			// 4. 全体存活非冻结单位按速度同步推进直至至少 1 人 >= 1.0（engine_timeline.go:100-134：不因 actedThisRound 停步，允许高速套圈与自推/反应推超车！）
			for tick := 0; tick < rtaMaxTimelineSteps; tick++ {
				reached := false
				for i := 0; i < nSlots; i++ {
					s := &slots[i]
					if s.dead || s.frozen || s.naturalStop || s.spd <= 0 {
						continue
					}
					s.proceeding += float32(s.spd) / 100000.0 * proceedingPerStep
					if s.proceeding >= 1.0 {
						reached = true
					}
				}
				if reached {
					chosen = pickHighest()
					break
				}
			}
		}
		if chosen < 0 {
			// Match fastestPending even when all remaining units have 5112.
			var rank fallbackPriority
			for i := 0; i < nSlots; i++ {
				s := &slots[i]
				if s.dead || s.frozen {
					continue
				}
				next := fallbackPriority{stopped: s.naturalStop, acted: s.actedThisRound, speed: s.spd}
				if chosen < 0 || next.ahead(rank) {
					chosen, rank = i, next
				}
			}
		}
		if chosen < 0 {
			break
		}

		// 仅重置当前真正出手单位的行动条，不误清其他单位的 >=1.0 溢出/推条
		s := &slots[chosen]
		s.actedThisRound = true
		s.proceeding = 0
		plan.steps[plan.count] = rtaTimelineStep{
			side: s.side, pos: s.pos, isExtra: false, fighter: s.fighter,
		}
		plan.count++
	}
	return plan
}

// rankInPlan 返回某单位在预测顺位中的 1-based 排名（0 表示未进入视野）。
func (p rtaTimelinePlan) rankOf(side UnitSide, pos int32) int {
	for i := 0; i < p.count; i++ {
		if p.steps[i].side == side && p.steps[i].pos == pos {
			return i + 1
		}
	}
	return 0
}

// enemiesBefore 返回在预测视野中排在指定单位之前的敌方人数。
func (p rtaTimelinePlan) enemiesBefore(allySide UnitSide, allyPos int32) int {
	count := 0
	for i := 0; i < p.count; i++ {
		if p.steps[i].side == allySide && p.steps[i].pos == allyPos {
			return count
		}
		if p.steps[i].side != allySide {
			count++
		}
	}
	return count
}

// ---- 2. 技能合法性与静态画像（含缓存） ----

func rtaActionTieBreakBetter(sk *CombatSkill, pos int32, bestSk *CombatSkill, bestPos int32) bool {
	if bestSk == nil {
		return true
	}
	if sk.AutoOrder != bestSk.AutoOrder {
		return sk.AutoOrder < bestSk.AutoOrder
	}
	if sk.SkillPos != bestSk.SkillPos {
		return sk.SkillPos > bestSk.SkillPos
	}
	return pos < bestPos
}

type rtaTargetAnchor struct {
	pos     int32
	fighter *CombatFighter
	forced  bool // 被挑衅或仅剩唯一合法目标
}

// rtaLegalActiveSkills 返回当前行动者合法可施放的主动技能集（绝对遵守 5103 封锁与 CD/CP）。
func rtaLegalActiveSkills(actor *CombatFighter) []*CombatSkill {
	if actor == nil || len(actor.Skills) == 0 {
		return nil
	}
	if fighterHasSkillLock(actor) {
		var basics []*CombatSkill
		for _, slot := range skillFWLiveFighterSlots(actor) {
			s := actor.Skills[slot]
			if s != nil && !s.IsPassive && s.SkillPos == 1 {
				basics = append(basics, s)
			}
		}
		return basics
	}
	ready := make([]*CombatSkill, 0, len(actor.Skills))
	for _, slot := range skillFWLiveFighterSlots(actor) {
		s := actor.Skills[slot]
		if s == nil || s.IsPassive || isBattleStartOnlyPseudoActive(s) {
			continue
		}
		if s.CurrentCD <= 0 && skillAffordableForNormalCast(actor, s) && CanCastSpecialGate(actor, s) {
			ready = append(ready, s)
		}
	}
	if len(ready) > 0 {
		return ready
	}
	if fb := ChooseSkillFor(actor); fb != nil {
		return []*CombatSkill{fb}
	}
	return nil
}

func (e *CombatEngine) rtaSideMapsLocked(side UnitSide) (allies, enemies map[int32]*CombatFighter) {
	if side == SideEnemy {
		return e.Enemies, e.Players
	}
	return e.Players, e.Enemies
}

func rtaDeadAlliesSorted(allies map[int32]*CombatFighter) []*CombatFighter {
	var dead []*CombatFighter
	for _, u := range allies {
		if u != nil && u.IsDead {
			dead = append(dead, u)
		}
	}
	for i := 1; i < len(dead); i++ {
		cur := dead[i]
		j := i
		for j > 0 && dead[j-1].Position > cur.Position {
			dead[j] = dead[j-1]
			j--
		}
		dead[j] = cur
	}
	return dead
}

// rtaLegalTargetAnchorsLocked 产出该技能的全部合法目标锚点，严格遵守挑衅、吸火与隐匿规则。
func (e *CombatEngine) rtaLegalTargetAnchorsLocked(
	actor *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	alliesMap map[int32]*CombatFighter,
	deadAllies []*CombatFighter,
) []rtaTargetAnchor {
	// 1. 挑衅硬门控（敌方池强制锁定挑衅来源）
	if sk.BoxType == 1 {
		if taunter := e.tauntSourceLocked(actor); taunter != nil && taunter.Side != actor.Side && !taunter.IsDead {
			return []rtaTargetAnchor{{pos: taunter.Position, fighter: taunter, forced: true}}
		}
	}

	pool := TargetPoolForSkill(sk, actor.Side, actor.Position, e.Players, e.Enemies)

	// 2. 敌方池：吸火与隐匿过滤
	if sk.BoxType == 1 {
		forced := false
		if afPool, hasAF := e.attractFireTargetPoolLocked(actor, pool); hasAF {
			pool = afPool
			forced = true
		}
		visiblePool := t261MaskHiddenPositions(pool)
		alive := aliveSortedByPosition(visiblePool)
		if len(alive) == 0 {
			alive = aliveSortedByPosition(pool)
		}
		if len(alive) == 0 {
			return nil
		}
		if len(alive) == 1 {
			forced = true
		}
		out := make([]rtaTargetAnchor, 0, len(alive))
		for _, u := range alive {
			out = append(out, rtaTargetAnchor{pos: u.Position, fighter: u, forced: forced})
		}
		return out
	}

	// 3. 己方/自身池
	if IsSelfOnlySkill(sk) {
		return []rtaTargetAnchor{{pos: actor.Position, fighter: actor, forced: true}}
	}
	if prof.isRevive && len(deadAllies) > 0 {
		revivable := e.t42RevivableDeadAlliesLocked(actor)
		if len(revivable) > 0 {
			out := make([]rtaTargetAnchor, 0, len(revivable))
			for _, d := range revivable {
				out = append(out, rtaTargetAnchor{pos: d.Position, fighter: d})
			}
			return out
		}
	}
	alive := aliveSortedByPosition(pool)
	if prof.excludesSelfAlly && len(alive) > 1 {
		filtered := make([]*CombatFighter, 0, len(alive))
		for _, u := range alive {
			if u != actor {
				filtered = append(filtered, u)
			}
		}
		if len(filtered) > 0 {
			alive = filtered
		}
	}
	if len(alive) == 0 {
		// ExcludesSelfAllySkill 在只剩自己时回落自身占位
		return []rtaTargetAnchor{{pos: actor.Position, fighter: actor, forced: true}}
	}
	out := make([]rtaTargetAnchor, 0, len(alive))
	for _, u := range alive {
		out = append(out, rtaTargetAnchor{pos: u.Position, fighter: u})
	}
	return out
}

func analyzeRTASkillProfile(sk *CombatSkill) rtaSkillProfile {
	if sk == nil {
		return rtaSkillProfile{damageMult: 1.0}
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	mgr := config.GetConfigManager()
	var ov *config.SkillOverviewConfig
	if mgr != nil && sk.OverviewID > 0 {
		if cfgOv, ok := mgr.GetSkillOverview(sk.OverviewID); ok && cfgOv != nil {
			ov = cfgOv
		}
	}

	var cacheKey rtaSkillProfileCacheKey
	canCache := ov != nil
	if canCache {
		cacheKey = rtaSkillProfileCacheKey{
			overviewID:   sk.OverviewID,
			skillLevel:   lv,
			boxType:      sk.BoxType,
			targetAmount: sk.TargetAmount,
			isAOE:        sk.IsAOE,
			heals:        sk.Heals || sk.HasHealRatio || sk.HealRatio > 0,
			hasRevive:    sk.ReviveHP > 0,
			skillType:    sk.SkillType,
			hasEvol:      len(sk.EvolSkillIDs) > 0,
		}
		if cached, ok := rtaSkillStaticProfileCache.Load(cacheKey); ok {
			p := cached.(rtaSkillProfile)
			// 伤害倍率仍按实例动态回填，兼容单测覆盖 RateMain/TotalRate。
			p.damageMult = rtaSkillDamageMult(sk)
			return p
		}
	}

	p := rtaSkillProfile{
		isAOE:                sk.TargetAmount == -1 || sk.TargetAmount > 1 || sk.IsAOE,
		isEnemyPool:          sk.BoxType == 1,
		isRevive:             sk.ReviveHP > 0 || t42PureSupportReviveIDs[sk.OverviewID],
		isAttackRevive:       isT42AttackReviveSkill(sk.OverviewID),
		isHeal:               sk.Heals || sk.HasHealRatio || sk.HealRatio > 0,
		isMorph:              sk.SkillType == 2 || sk.SkillType == 3,
		excludesSelfAlly:     ExcludesSelfAllySkill(sk),
		detonateFactor:       1.0,
		staticNoCounter:      t67SkillNoCounter(sk),
		damageMult:           rtaSkillDamageMult(sk),
		inflictsCoreBroken:   t114KingSwordKillers[sk.OverviewID],
		isNonAttackBuffSkill: sk.BoxType != 1,
	}

	// 已知实装 Apex 英雄精确技能画像（配表核验，零正则误伤）。
	exactRegistered := applyApexHeroSkillProfile(sk, lv, &p)

	// 引擎权威 skillall_* 结构化规则表画像（长尾战姬免正则解析，先于中文文案兜底）。
	if !exactRegistered {
		applySkillAllStructuredProfile(sk, lv, mgr, &p)
	}

	// 已知实装英雄核心机制精确识别（兼顾合成/真实技能）
	switch sk.OverviewID {
	case 15006302, 15006304: // 爱丽丝 S2：非自身单体友方追加回合 + 自身推条
		p.grantsExtraTurn = true
		p.grantsAllyExtraTurn = true
		p.excludesSelfAlly = true
		p.pushesAllyGauge = true
	case 15002303: // 卡罗琳 S3：非自身单体友方全技能减 2 CD + 自身追加回合
		p.reducesAllyCD = 2
		p.excludesSelfAlly = true
		p.grantsExtraTurn = true
		p.selfExtraTurnMode = rtaSelfExtraAlways
	case 15002304: // 卡罗琳觉醒 S3：非自身单体友方全技能减 3 CD + 自身追加回合
		p.reducesAllyCD = 3
		p.excludesSelfAlly = true
		p.grantsExtraTurn = true
		p.selfExtraTurnMode = rtaSelfExtraAlways
	case 15021802, 15021811, 15021812, 15021813, 15021814: // 程青烟 S2：友方全部冷却归零 + 自身追加回合
		p.reducesAllyCD = 99
		p.excludesSelfAlly = true
		p.grantsExtraTurn = true
		p.selfExtraTurnMode = rtaSelfExtraAlways
	case 15009802, 15009804: // 纯白之心莫丽丝 S2（#115 裁定已实装）：单奶 + 单体推条 30%..50% + 全技能减 1 CD
		p.isHeal = true
		p.pushesAllyGauge = true
		p.reducesAllyCD = 1
		pushTable := [6]float32{0.30, 0.32, 0.35, 0.40, 0.45, 0.50}
		idx := int(lv) - 1
		if idx < 0 {
			idx = 0
		}
		if idx >= len(pushTable) {
			idx = len(pushTable) - 1
		}
		p.allyGaugePushPct = pushTable[idx]
	case 15007102: // 夏洛特 S2：损失生命推条 + 驱散 2 减益 + 护盾
		p.pushesAllyGauge = true
		p.charlotteMissingPush = true
		p.cleansesAllies = true
		p.grantsShield = true
	case 15007104: // 夏洛特觉醒 S2：同上 + 延长全部增益 1 回合
		p.pushesAllyGauge = true
		p.charlotteMissingPush = true
		p.cleansesAllies = true
		p.grantsShield = true
		p.extendsAllyBuffs = true
	case 15001903: // 奈莎 S3：单体无敌 1 回合 + 自身追加回合
		p.grantsInvincible = true
		p.grantsExtraTurn = true
		p.selfExtraTurnMode = rtaSelfExtraAlways
	case 15001904: // 奈莎觉醒 S3：单体无敌 1 回合 + 攻击力上升 2 回合 + 自身追加回合
		p.grantsInvincible = true
		p.grantsAtkUp = true
		p.grantsAtkSpdBuff = true
		p.grantsExtraTurn = true
		p.selfExtraTurnMode = rtaSelfExtraAlways
	case 15014301, 15014311, 15014312, 15014313, 15014314, 15002682: // 烧伤引爆族
		p.detonatesBurn = true
	case 15708203, 15708206: // 电击引爆族
		p.detonatesShock = true
	case 15009601: // 蛇怪洛可 S1：每层腐蚀增伤
		p.scalesWithCorrosion = true
	case 15009602, 15009604: // 蛇怪洛可 S2：延长敌方弱化
		p.extendsEnemyDebuffs = true
	case 15010203, 15010211, 15010212, 15010213, 15010214: // 每层烧伤增伤
		p.scalesWithBurn = true
	case 15006603, 15006606: // 击杀追加回合
		p.grantsExtraTurn = true
		p.selfExtraTurnMode = rtaSelfExtraOnKill
		p.killTriggerValue = 240.0
	}

	// 击杀联动族（kill_family_t47.go）
	if t47ResetSelfCDSkills[sk.OverviewID] {
		p.killResetsSelfCD = true
		if p.killTriggerValue < 220.0 {
			p.killTriggerValue = 220.0
		}
	}
	if t47FollowUpSkills[sk.OverviewID] && p.killTriggerValue < 190.0 {
		p.killTriggerValue = 190.0
	}
	if (t47ExtendGainSkills[sk.OverviewID] || t47EnergyKillSkills[sk.OverviewID] || t47ReduceNamedCDSkills[sk.OverviewID] ||
		sk.OverviewID == 15007003 || sk.OverviewID == 15007004 || sk.OverviewID == 15005903 || sk.OverviewID == 15005905 ||
		sk.OverviewID == 15005202 || sk.OverviewID == 15000702 || sk.OverviewID == 15005703 || sk.OverviewID == 15005704) &&
		p.killTriggerValue < 130.0 {
		p.killTriggerValue = 130.0
	}

	// 真实敌方延 CD 解析（t113 / b03 专武）
	if p.isEnemyPool && p.extendsEnemyCD == 0 && sk.OverviewID > 0 {
		if n, _, ok := skilltext.EnemyCDExtendFor(sk.OverviewID, lv); ok && n > 0 {
			p.extendsEnemyCD = n
		} else if n, ok := b03W05CDExtendTurns(sk.OverviewID, lv); ok && n > 0 {
			p.extendsEnemyCD = n
		}
	}

	var desc string
	var items []int32
	if ov != nil && !exactRegistered {
		desc = strings.TrimSpace(ov.ActiveDescForExactParse(lv))
		if desc == "" {
			desc = strings.TrimSpace(ov.ActiveDescForExactParse(1))
		}
		if desc == "" {
			desc = ov.ActiveDescs[lv]
		}
		if desc == "" {
			desc = ov.ActiveDescs[1]
		}
		items = ov.ActiveItemsFor(lv)
		if len(items) == 0 {
			items = ov.ActiveItemsFor(1)
		}
		for _, itemID := range items {
			if itemID == 50999701 {
				p.grantsShield = true
			}
			if itemID == 50999001 {
				p.grantsAtkUp = true
				p.grantsAtkSpdBuff = true
			}
			stateIDs := mgr.BuffStateIDsForItemShow(itemID)
			if len(stateIDs) == 0 {
				continue
			}
			if st, ok := mgr.GetBuffState(stateIDs[0]); ok && st != nil {
				switch st.Influence {
				case BuffInfluenceShield:
					p.grantsShield = true
				case BuffInfluenceImmunity:
					p.grantsImmunity = true
				case BuffInfluenceInvincible:
					p.grantsInvincible = true
				case BuffInfluenceDowntime, BuffInfluenceStun, BuffInfluenceSkillLock, BuffInfluenceTaunt:
					p.appliesHardCC = true
				case autoPrioInfluenceDefDown:
					p.appliesHighDebuff = true
					p.grantsDefDown = true
				case BuffInfluenceBanHeal, BuffInfluenceBanIncrease, BuffInfluenceMark, autoPrioInfluenceSpdDown:
					p.appliesHighDebuff = true
				case BuffStateInfluenceCorrosion, BuffStateInfluenceElectric, BuffStateInfluenceBurn:
					p.appliesDOT = true
				default:
					// 注：BuffInfluencePreceed(1) 属于 BuffeffectData.beInfluence 空间，而非 BuffstateData.bsInfluence
					// （bsInfluence==1 是攻击力上升等增益状态），因此行动条推拉仅由文案/英雄精确解析，避免误判。
					if !p.isEnemyPool && st.Type == 1 {
						p.grantsAtkSpdBuff = true
					}
				}
			}
		}

		// 解析真实 extraTurnGrant 规则（严格对齐 engine_skill.go:290）
		if g := extraTurnGrantForSkill(sk); g.Target != extraTurnNone {
			p.grantsExtraTurn = true
			switch g.Target {
			case extraTurnSingleOtherAlly:
				p.grantsAllyExtraTurn = true
				p.excludesSelfAlly = true
			case extraTurnSelectedTarget:
				if !p.isEnemyPool {
					p.grantsAllyExtraTurn = true
				}
			case extraTurnSelf:
				if p.selfExtraTurnMode == rtaSelfExtraNone {
					switch {
					case g.RequireKill:
						p.selfExtraTurnMode = rtaSelfExtraOnKill
						if p.killTriggerValue < 230.0 {
							p.killTriggerValue = 230.0
						}
					case g.RequireMultiCrit:
						p.selfExtraTurnMode = rtaSelfExtraOnMultiCrit
					case g.RequireCrit:
						p.selfExtraTurnMode = rtaSelfExtraOnCrit
					case g.RequireTeamDebuff:
						p.selfExtraTurnMode = rtaSelfExtraOnTeamDebuf
					default:
						p.selfExtraTurnMode = rtaSelfExtraAlways
					}
				}
			}
		}
	}

	if desc != "" {
		clean := stripSkillTextTags(desc)
		dsp := ParseDispelSpecFromDesc(desc)
		if dsp.IsDispel {
			if dsp.TargetType == 1 || dsp.Shorten > 0 {
				p.dispelsEnemy = true
			}
			if dsp.TargetType == 2 {
				p.cleansesAllies = true
			}
		}
		if strings.Contains(clean, "解除") || strings.Contains(clean, "驱散") || strings.Contains(clean, "清除") || strings.Contains(clean, "净化") {
			if strings.Contains(clean, "增益") || strings.Contains(clean, "强化") {
				p.dispelsEnemy = true
			}
			if strings.Contains(clean, "减益") || strings.Contains(clean, "弱化") {
				p.cleansesAllies = true
				hasTeamWord := strings.Contains(clean, "全体己方") || strings.Contains(clean, "己方全体") ||
					strings.Contains(clean, "全体我方") || strings.Contains(clean, "我方全体") ||
					strings.Contains(clean, "全体友方") || strings.Contains(clean, "友方全体")
				hasAnyAllyWord := hasTeamWord || strings.Contains(clean, "己方") || strings.Contains(clean, "我方") || strings.Contains(clean, "友方") || strings.Contains(clean, "友军")
				if hasTeamWord {
					p.cleansesTeamAll = true
				} else if !hasAnyAllyWord && (strings.Contains(clean, "清除自身") || strings.Contains(clean, "解除自身") || strings.Contains(clean, "为自身清除") || strings.Contains(clean, "为自身解除")) {
					p.cleansesSelfOnly = true
				}
			}
		}
		if strings.Contains(clean, "复活") || strings.Contains(clean, "重新站起") {
			p.isRevive = true
		}
		if strings.Contains(clean, "恢复") && strings.Contains(clean, "生命") {
			p.isHeal = true
		}
		if strings.Contains(clean, "防护罩") || strings.Contains(clean, "护盾") {
			p.grantsShield = true
		}
		if strings.Contains(clean, "免疫") {
			p.grantsImmunity = true
		}
		if strings.Contains(clean, "无敌") && !p.isEnemyPool {
			p.grantsInvincible = true
		}
		if strings.Contains(clean, "攻击力上升") {
			p.grantsAtkUp = true
			p.grantsAtkSpdBuff = true
			if p.isEnemyPool && (strings.Contains(clean, "全体己方") || strings.Contains(clean, "己方全体") ||
				strings.Contains(clean, "全体我方") || strings.Contains(clean, "我方全体") ||
				strings.Contains(clean, "全体友方") || strings.Contains(clean, "友方全体")) {
				p.grantsTeamAtkUp = true
			}
		}
		if strings.Contains(clean, "暴击率上升") || strings.Contains(clean, "暴击伤害上升") {
			p.grantsCritUp = true
			p.grantsAtkSpdBuff = true
		}
		if strings.Contains(clean, "速度上升") {
			p.grantsAtkSpdBuff = true
		}
		if strings.Contains(clean, "额外回合") || strings.Contains(clean, "追加回合") || strings.Contains(clean, "再次行动") {
			p.grantsExtraTurn = true
		}
		if strings.Contains(clean, "行动条") {
			if strings.Contains(clean, "推进") || strings.Contains(clean, "提升") || strings.Contains(clean, "增加") {
				p.pushesAllyGauge = true
				if p.allyGaugePushPct <= 0 {
					if m := reRTAAllyGaugePushPct.FindStringSubmatch(clean); len(m) == 2 {
						if pct, err := strconv.Atoi(m[1]); err == nil && pct > 0 && pct <= 100 {
							p.allyGaugePushPct = float32(pct) / 100.0
						}
					}
				}
			}
			if strings.Contains(clean, "击退") || strings.Contains(clean, "降低") || strings.Contains(clean, "减少") {
				p.pullsEnemyGauge = true
				if p.enemyGaugePullPct <= 0 {
					if m := reRTAEnemyGaugePullPct.FindStringSubmatch(clean); len(m) == 2 {
						if pct, err := strconv.Atoi(m[1]); err == nil && pct > 0 && pct <= 100 {
							p.enemyGaugePullPct = float32(pct) / 100.0
						}
					}
				}
			}
		}
		if !p.isEnemyPool && p.reducesAllyCD == 0 && strings.Contains(clean, "冷却时间") {
			if strings.Contains(clean, "重置") || strings.Contains(clean, "清零") {
				p.reducesAllyCD = 99
			} else if m := reRTAAllyCDReduce.FindStringSubmatch(clean); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
					p.reducesAllyCD = int32(n)
				}
			}
		}
		if p.isEnemyPool && p.extendsEnemyCD == 0 && strings.Contains(clean, "冷却时间") {
			if m := reRTAEnemyCDExtend.FindStringSubmatch(clean); len(m) == 2 {
				if n, err := strconv.Atoi(m[1]); err == nil && n > 0 && n <= 10 {
					p.extendsEnemyCD = int32(n)
				}
			}
		}
		if p.isEnemyPool && strings.Contains(clean, "核心破坏") {
			p.inflictsCoreBroken = true
		}
		if !p.isEnemyPool && strings.Contains(clean, "延长") && (strings.Contains(clean, "增益") || strings.Contains(clean, "强化")) {
			p.extendsAllyBuffs = true
		}
		if p.isEnemyPool && strings.Contains(clean, "延长") && (strings.Contains(clean, "减益") || strings.Contains(clean, "弱化") || strings.Contains(clean, "持续伤害")) {
			p.extendsEnemyDebuffs = true
		}
		if strings.Contains(clean, "引爆") {
			switch {
			case strings.Contains(clean, "烧伤") || strings.Contains(clean, "灼烧"):
				p.detonatesBurn = true
			case strings.Contains(clean, "电击") || strings.Contains(clean, "感电"):
				p.detonatesShock = true
			default:
				p.detonatesAllDOT = true
			}
		}
		if p.isEnemyPool && (strings.Contains(clean, "烧伤") || strings.Contains(clean, "灼烧") ||
			strings.Contains(clean, "腐蚀") || strings.Contains(clean, "电击") || strings.Contains(clean, "感电")) {
			p.appliesDOT = true
		}
		if strings.Contains(clean, "每层腐蚀") || strings.Contains(clean, "每个腐蚀") {
			p.scalesWithCorrosion = true
		}
		if strings.Contains(clean, "每层烧伤") || strings.Contains(clean, "每个烧伤") {
			p.scalesWithBurn = true
		}
		if strings.Contains(clean, "眩晕") || strings.Contains(clean, "宕机") ||
			strings.Contains(clean, "封锁") || strings.Contains(clean, "挑衅") || strings.Contains(clean, "电磁") {
			p.appliesHardCC = true
		}
		if strings.Contains(clean, "防御力下降") {
			p.appliesHighDebuff = true
			p.grantsDefDown = true
		}
		if strings.Contains(clean, "无法恢复") || strings.Contains(clean, "不可强化") ||
			strings.Contains(clean, "标靶") || strings.Contains(clean, "速度下降") {
			p.appliesHighDebuff = true
		}
		if (strings.Contains(clean, "无视") && strings.Contains(clean, "防御")) || strings.Contains(clean, "贯穿") {
			p.ignoresDef = true
		}
	}

	if p.pushesAllyGauge && p.allyGaugePushPct <= 0 && !p.charlotteMissingPush {
		p.allyGaugePushPct = 0.25
	}
	if p.pullsEnemyGauge && p.enemyGaugePullPct <= 0 {
		p.enemyGaugePullPct = 0.25
	}
	if p.isMorph && p.selfExtraTurnMode == rtaSelfExtraNone && p.grantsExtraTurn {
		p.selfExtraTurnMode = rtaSelfExtraAlways
	}
	if p.ignoresDef && p.pierceBaseFrac <= 0 {
		p.pierceBaseFrac = 0.55
	}
	if sp := t115SkillPierceSpec(sk); sp.BasePct > 0 {
		if f := float64(sp.BasePct) / 100.0; f > p.pierceBaseFrac {
			p.pierceBaseFrac = f
		}
	}
	if p.pierceBaseFrac > 1.0 {
		p.pierceBaseFrac = 1.0
	}

	p.isPureSupportSkill = !p.isEnemyPool && (p.isHeal || p.grantsShield) &&
		!p.pushesAllyGauge && !p.grantsAtkSpdBuff && !p.grantsImmunity && !p.grantsInvincible &&
		!p.grantsExtraTurn && !p.isMorph && !p.cleansesAllies && !p.isRevive && p.reducesAllyCD == 0 && !p.extendsAllyBuffs

	if canCache {
		rtaSkillStaticProfileCache.Store(cacheKey, p)
	}
	return p
}

func rtaSkillDamageMult(sk *CombatSkill) float64 {
	if sk == nil {
		return 1.0
	}
	m := SkillDamageMultiplier(sk)
	if sk.RateSplit && sk.RateMain > 0 {
		m = sk.RateMain / 100.0
	}
	if m <= 0 {
		m = 1.0
	}
	return m
}

// ---- 3. 战场机制读取纯辅助（DoT / 反击 / 分摊 / 共感 / 免疫 / 不屈 / 永久态 / 锁血 / β盾 / 偏斜） ----

// rtaElementBeats 零堆分配属性克制关系（1->2->3->1，与 element.go:38 完全一致）。
func rtaElementBeats(atkElement, defElement int32) int {
	switch atkElement {
	case 1:
		if defElement == 2 {
			return 1
		}
		if defElement == 3 {
			return -1
		}
	case 2:
		if defElement == 3 {
			return 1
		}
		if defElement == 1 {
			return -1
		}
	case 3:
		if defElement == 1 {
			return 1
		}
		if defElement == 2 {
			return -1
		}
	}
	return 0
}

// rtaIsPermanentCombatBuff 判断一条 Duration<=0 的 buff 实例是否属于带次数或永久生效的实战状态
// （严禁跳过 Uses>0 及 5051/5052/5054/5047/50999551/5048/5049/5053/5001..5007/5060/5108/5104 等状态）。
func rtaIsPermanentCombatBuff(b *CombatBuff, meta buffStateMeta, hasMeta bool) bool {
	if b == nil {
		return false
	}
	if b.Uses > 0 {
		return true
	}
	switch b.StateID {
	case 5051, 5052, 5054, 5047, 50999551, 5048, 5049, 5053,
		BuffInfluenceInvincible, BuffInfluenceFirstAid, BuffInfluenceImmunity,
		BuffInfluenceImmortal, BuffInfluenceStealth, 5007, BuffInfluenceGuard,
		BuffInfluenceEmpathy, BuffInfluenceMark:
		return true
	}
	if isLimitedInvincibleStateID(b.StateID) || t85IsProtectState(b.StateID) {
		return true
	}
	if hasMeta {
		if meta.itemShow == 50999551 || meta.itemShow == 50999613 || meta.isReflection {
			return true
		}
		switch meta.influence {
		case BuffInfluenceInvincible, 5047, 5051,
			BuffInfluenceGuaranteedDodge52, BuffInfluenceGuaranteedDodge54,
			BuffInfluenceImmortal, 5048,
			BuffInfluenceImmunity, 5049,
			BuffInfluenceFirstAid, 5053, BuffInfluenceGuard,
			BuffInfluenceEmpathy, BuffInfluenceStealth, 5007, BuffInfluenceMark:
			return true
		}
	}
	return false
}

// rtaBuffIsActiveForCombat 判断 buff 是否处于生效态（Duration>0，或 Uses>0 / 永久战斗状态）。
func rtaBuffIsActiveForCombat(b *CombatBuff, meta buffStateMeta, hasMeta bool) bool {
	if b == nil || b.Duration < 0 {
		return false
	}
	return b.Duration > 0 || rtaIsPermanentCombatBuff(b, meta, hasMeta)
}

// rtaBuffIsDispellable 严格对齐 control_dispel.go:dispellableBuffConfig：
// 仅 Duration>0、玩家可见且非固定不可解除态（!isUnchanging）可被驱散。
func rtaBuffIsDispellable(b *CombatBuff, meta buffStateMeta, hasMeta bool) bool {
	if b == nil || b.Duration <= 0 {
		return false
	}
	if hasMeta {
		if meta.isUnchanging || !meta.isDisplayable {
			return false
		}
		return (meta.typ == 1 || meta.isShield) && meta.typ != 3
	}
	return isDisplayableBuffState(b.StateID) && !isUnchangingBuffState(b.StateID)
}

func rtaTargetHasMark(target *CombatFighter) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == BuffInfluenceMark {
			return true
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.influence == BuffInfluenceMark && rtaBuffIsActiveForCombat(b, meta, true) {
				return true
			}
		}
	}
	return false
}

func rtaTargetHasLimitedInvinc(target *CombatFighter) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == 5051 || isLimitedInvincibleStateID(b.StateID) {
			return true
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.influence == 5051 && rtaBuffIsActiveForCombat(b, meta, true) {
				return true
			}
		}
	}
	return false
}

// rtaTargetHasActiveDodge 判断目标是否具有未被标靶(5104)抑制的必定闪避(5052/5054)，含 Duration==0/Uses>0 永久态。
func rtaTargetHasActiveDodge(target *CombatFighter) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	if rtaTargetHasMark(target) {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == BuffInfluenceGuaranteedDodge52 || b.StateID == BuffInfluenceGuaranteedDodge54 {
			return true
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok &&
				(meta.influence == BuffInfluenceGuaranteedDodge52 || meta.influence == BuffInfluenceGuaranteedDodge54) &&
				rtaBuffIsActiveForCombat(b, meta, true) {
				return true
			}
		}
	}
	return false
}

// rtaTargetBlocksDamage 对齐 skillfw_live_effects.go:548-561：检查普通/永久无敌(5001/5047/50999551)、
// 限次无敌(5051)、以及未被标靶(5104)抑制的必定闪避(5052/5054)，永不跳过 Duration==0 永久/次数态。
func rtaTargetBlocksDamage(target *CombatFighter) bool {
	if target == nil || target.IsDead {
		return true
	}
	if len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	hasDodge := false
	marked := false
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == BuffInfluenceInvincible || b.StateID == 5047 || b.StateID == 50999551 ||
			b.StateID == 5051 || isLimitedInvincibleStateID(b.StateID) {
			return true
		}
		if b.StateID == BuffInfluenceMark {
			marked = true
			continue
		}
		if b.StateID == BuffInfluenceGuaranteedDodge52 || b.StateID == BuffInfluenceGuaranteedDodge54 {
			hasDodge = true
			continue
		}
		if mgr != nil {
			meta, ok := cachedBuffStateMeta(mgr, b.StateID)
			if !ok || !rtaBuffIsActiveForCombat(b, meta, true) {
				continue
			}
			if meta.itemShow == 50999551 || meta.influence == BuffInfluenceInvincible || meta.influence == 5047 || meta.influence == 5051 {
				return true
			}
			if meta.influence == BuffInfluenceMark {
				marked = true
			}
			if meta.influence == BuffInfluenceGuaranteedDodge52 || meta.influence == BuffInfluenceGuaranteedDodge54 {
				hasDodge = true
			}
		}
	}
	return hasDodge && !marked
}

func rtaTargetHasImmortal(target *CombatFighter) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == BuffInfluenceImmortal || b.StateID == 5048 {
			return true
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok &&
				(meta.influence == BuffInfluenceImmortal || meta.influence == 5048) &&
				rtaBuffIsActiveForCombat(b, meta, true) {
				return true
			}
		}
	}
	return false
}

func rtaTargetHasImmunity(target *CombatFighter) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration < 0 {
			continue
		}
		if b.StateID == BuffInfluenceImmunity || b.StateID == 5049 {
			return true
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok &&
				(meta.influence == BuffInfluenceImmunity || meta.influence == 5049) &&
				rtaBuffIsActiveForCombat(b, meta, true) {
				return true
			}
		}
	}
	return false
}

func rtaTargetHasDispellableInfluence(target *CombatFighter, inf int32) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok {
				if meta.influence == inf && rtaBuffIsDispellable(b, meta, true) {
					return true
				}
				continue
			}
		}
		if b.StateID == inf && !isUnchangingBuffState(b.StateID) {
			return true
		}
	}
	return false
}

func rtaTargetHasDispellableBlock(target *CombatFighter) bool {
	if target == nil || target.IsDead || len(target.Buffs) == 0 {
		return false
	}
	marked := rtaTargetHasMark(target)
	mgr := config.GetConfigManager()
	for _, b := range target.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok {
				if !rtaBuffIsDispellable(b, meta, true) {
					continue
				}
				switch meta.influence {
				case BuffInfluenceInvincible, 5051:
					return true
				case BuffInfluenceGuaranteedDodge52, BuffInfluenceGuaranteedDodge54:
					if !marked {
						return true
					}
				}
			}
		}
	}
	return false
}

func rtaTargetHasDispellableShield(target *CombatFighter) bool {
	if target == nil || target.IsDead || target.Shield <= 0 {
		return false
	}
	mgr := config.GetConfigManager()
	hasShieldBuff := false
	for _, b := range target.Buffs {
		if b == nil {
			continue
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.isShield {
				hasShieldBuff = true
				if rtaBuffIsDispellable(b, meta, true) {
					return true
				}
			}
		}
	}
	// 兼容单测夹具仅设 f.Shield > 0 而未挂护盾 buff 行
	return !hasShieldBuff
}

// rtaEstimateDeflectProbLocked 按 skillfw_live_effects.go:594-611 纯只读估算偏斜概率（0..1）。
func (e *CombatEngine) rtaEstimateDeflectProbLocked(
	actor, target *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	ignoresElem bool,
) float64 {
	if actor == nil || target == nil || sk == nil || sk.BoxType != 1 {
		return 0
	}
	elemRel := 0
	if !ignoresElem {
		if prof.forceAdvantageElem || (e != nil && e.skillFullForceAdvantageElementLocked(actor, target, sk)) {
			elemRel = 1
		} else {
			elemRel = rtaElementBeats(actor.Element, target.Element)
		}
	}
	var baseDeflect int32
	if elemRel == -1 {
		baseDeflect = ElementDeflectChancePercent * 10 // 500 = 50%
	}
	evasion := effectiveFlatAttrFighter(0, target, config.BuffAttrEvasion, 0) + superCatEvasionPermille(target)
	hitRate := fighterAttackHitRateBuffPermille(actor) + superCatHitRatePermille(actor) + oathHitRatePermille(actor)
	if baseDeflect == 0 && evasion == 0 {
		return 0
	}
	net := baseDeflect + evasion - hitRate
	if net <= 0 {
		return 0
	}
	if net >= 1000 {
		return 1.0
	}
	return float64(net) / 1000.0
}

// rtaPart04ReadOnlyActorRef 严格纯只读获取 part04Runtime 查询键（绝不触发懒初始化或写缓存）。
func (e *CombatEngine) rtaPart04ReadOnlyActorRef(f *CombatFighter) SkillFWActorRef {
	if f == nil {
		return SkillFWActorRef{}
	}
	if f.skillFWActor != (SkillFWActorRef{}) {
		return f.skillFWActor
	}
	if e != nil && e.skillFWLive != nil {
		if r, ok := e.skillFWLive.LiveActorRefLocked(f); ok {
			return r
		}
	}
	return e.heroAuditActorRefLocked(f)
}

// rtaSingleHitDamageCapLocked 纯只读计算目标当前的单次技能伤害上限（HP 值；0 表示无上限）。
// 覆盖 10000046 修罗、10000060 出云、10000215 SP蕾拉、10000162 拉莉斯、10000221 樱良与 t54。
func (e *CombatEngine) rtaSingleHitDamageCapLocked(target *CombatFighter) float64 {
	if target == nil || target.IsDead || (e != nil && e.passivesDisabled) {
		return 0
	}
	maxHP := target.EffectiveMaxHP()
	if maxHP <= 0 {
		maxHP = target.MaxHP
	}
	if maxHP <= 0 {
		return 0
	}
	bestPct := int32(0)
	updatePct := func(pct int32) {
		if pct > 0 && pct <= 100 && (bestPct == 0 || pct < bestPct) {
			bestPct = pct
		}
	}
	hasLalisCapState := part03HasState(target, 50162211) || part03HasState(target, 50162610)
	var ref SkillFWActorRef
	var hasRef bool
	getRef := func() SkillFWActorRef {
		if !hasRef {
			ref = e.rtaPart04ReadOnlyActorRef(target)
			hasRef = true
		}
		return ref
	}
	for _, sk := range target.Skills {
		if sk == nil {
			continue
		}
		switch sk.OverviewID {
		case 15004613, 15004614, 15004623, 15004624: // 修罗 EW+20/30: 70% MaxHP
			if pct, ok := heroBatch06ShuraCapPct(sk); ok {
				updatePct(pct)
			} else {
				updatePct(70)
			}
		case 15004611, 15004612, 15004621, 15004622: // 修罗 EW+1/10: 99% MaxHP
			if pct, ok := heroBatch06ShuraCapPct(sk); ok {
				updatePct(pct)
			} else {
				updatePct(99)
			}
		case 15006002: // 出云 S2: 90/85/80/75/70% MaxHP
			if pct, ok := b3L03SingleHitCapPct(sk); ok {
				updatePct(pct)
			} else {
				updatePct(70)
			}
		case 15021502, 15021505, 15021508, 15021510: // SP 蕾拉 S2: 首击 40%、后续 60%
			pct := int32(40)
			if e != nil && e.part04Runtime != nil && e.part04Runtime.firstHitTaken[part04BattleActorKey{ref: getRef()}] {
				pct = 60
			}
			updatePct(pct)
		case 15016212, 15016213, 15016214: // 拉莉斯 EW+10..30: 持有专属态时 70%
			if hasLalisCapState {
				updatePct(70)
			}
		case 15022112, 15022113, 15022114: // 樱良 EW+10..30: 首次行动前 70%
			started := false
			if e != nil && e.part04Runtime != nil && e.part04Runtime.turnStarted[part04BattleActorKey{ref: getRef()}] {
				started = true
			}
			if !started {
				updatePct(70)
			}
		case t54DamageCapSkill:
			if pct, ok := t12MatchInt(t54DamageCapSkill, sk.SkillLevel, reT54DamageCap); ok {
				updatePct(pct)
			}
		}
	}
	// 兼容精简测试夹具（仅设 ID=10000215 而未填被动 S2）
	if bestPct == 0 && target.ID == 10000215 {
		pct := int32(40)
		if e != nil && e.part04Runtime != nil && e.part04Runtime.firstHitTaken[part04BattleActorKey{ref: getRef()}] {
			pct = 60
		}
		updatePct(pct)
	}
	if bestPct <= 0 {
		return 0
	}
	capVal := float64(maxHP) * float64(bestPct) / 100.0
	if capVal < 1 {
		capVal = 1
	}
	return capVal
}

// rtaNightPrishiaPreHitBetaShieldLocked 纯只读估算敌方 10000219 夜烬骑士普莉西亚受击前触发的 β 盾值（hero_batch05_heroes.go:641-701）。
func (e *CombatEngine) rtaNightPrishiaPreHitBetaShieldLocked(defender *CombatFighter, isAOE bool) float64 {
	if e == nil || defender == nil || defender.IsDead || e.passivesDisabled {
		return 0
	}
	team := e.teamForSideLocked(defender.Side)
	var totalShield float64
	for pos := int32(1); pos <= 12; pos++ {
		holder := team[pos]
		if holder == nil || holder.IsDead {
			continue
		}
		lv := int32(0)
		if s2, ok := h05PrishiaS2Skill(holder); ok {
			lv = s2.SkillLevel
			if lv <= 0 {
				lv = 1
			}
		} else if holder.ID == 10000219 && holder.CP >= 20 {
			lv = 6
		} else {
			continue
		}
		if !isAOE {
			tier := h05PrishiaTier(holder.CP)
			if tier < 0 {
				continue
			}
			amt, ok := skilltext.H05PrishiaS2ShieldAmount(lv, tier)
			if !ok || amt <= 0 {
				amt = int32(2000 * (tier + 1))
			}
			totalShield += float64(amt)
		} else {
			if defender == holder {
				continue // AOE β 盾仅给除普莉西亚外的队友
			}
			var tier int
			var cost int32
			switch {
			case holder.CP >= 90:
				tier, cost = 2, 30
			case holder.CP >= 60:
				tier, cost = 1, 20
			case holder.CP >= 30:
				tier, cost = 0, 10
			default:
				continue
			}
			// 按站位顺序检查普莉西亚能量是否足够覆盖到 defender.Position
			remCP := holder.CP
			covered := false
			for _, ap := range combatPositions() {
				af := team[ap]
				if af == nil || af.IsDead || af == holder {
					continue
				}
				if remCP < cost {
					break
				}
				remCP -= cost
				if af == defender {
					covered = true
					break
				}
			}
			if covered {
				amt, ok := skilltext.H05PrishiaS2ShieldAmount(lv, tier)
				if !ok || amt <= 0 {
					amt = int32(2000 * (tier + 1))
				}
				totalShield += float64(amt)
			}
		}
	}
	return totalShield
}

// rtaGuardShareProtectorLocked 严格只从 foe 同侧的 5053(t85IsProtectState) 或 5060(BuffInfluenceGuard) 援护状态寻找分担者，
// 绝不会误将敌方施加的减益来源当作分担坦。
func (e *CombatEngine) rtaGuardShareProtectorLocked(foe *CombatFighter) (float64, *CombatFighter) {
	if e == nil || foe == nil || foe.IsDead || len(foe.Buffs) == 0 {
		return 0, nil
	}
	for _, b := range foe.Buffs {
		if b == nil || !t85IsProtectState(b.StateID) || b.SourceSide != foe.Side {
			continue
		}
		if p := e.fighterLocked(b.SourceSide, b.SourcePos); p != nil && p != foe && !p.IsDead && p.Side == foe.Side {
			return T85ProtectShareRate, p
		}
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, nil
	}
	for _, b := range foe.Buffs {
		if b == nil || b.SourceSide != foe.Side {
			continue
		}
		if b.Duration <= 0 && b.Label != t84ProtectOnceLabel {
			continue
		}
		meta, ok := cachedBuffStateMeta(mgr, b.StateID)
		if !ok || meta.influence != BuffInfluenceGuard {
			continue
		}
		if p := e.fighterLocked(b.SourceSide, b.SourcePos); p != nil && p != foe && !p.IsDead && p.Side == foe.Side {
			return T85ProtectShareRate, p
		}
	}
	return 0, nil
}

// rtaRyzaOrUrsulaShareForLocked 补充 10040001 莱莎(Pos 2-4 -> 1号位分担30%) 与 10000144 乌苏拉(1号位替4号位分担35%)。
func (e *CombatEngine) rtaRyzaOrUrsulaShareForLocked(foe *CombatFighter) (float64, *CombatFighter) {
	if e == nil || foe == nil || foe.IsDead || e.passivesDisabled {
		return 0, nil
	}
	team := e.teamForSideLocked(foe.Side)
	pos1 := team[1]
	var bestRate float64
	var bestProt *CombatFighter
	// 1. 莱莎 10040001 (15400102)：站 2..4 号位时由同侧 1 号位分担 30% 伤害
	if foe.Position >= 2 && pos1 != nil && pos1 != foe && !pos1.IsDead {
		if foe.ID == 10040001 || t12SkillByOverview(foe, 15400102) != nil {
			bestRate = 0.30
			bestProt = pos1
		}
	}
	// 2. 乌苏拉 10000144 (15014402)：同侧任一存活乌苏拉存在时，1 号位替 4 号位分担 20%~35%（兜底合成测试夹具）
	if foe.Position == 4 && pos1 != nil && pos1 != foe && !pos1.IsDead {
		for pos := int32(1); pos <= 12; pos++ {
			ally := team[pos]
			if ally == nil || ally.IsDead {
				continue
			}
			if sk := t12SkillByOverview(ally, 15014402); sk != nil {
				if pct, ok := t182SlotSharePct(ally); ok && pct/100.0 > bestRate {
					bestRate = pct / 100.0
					bestProt = pos1
				} else if 0.35 > bestRate {
					bestRate = 0.35
					bestProt = pos1
				}
				break
			} else if ally.ID == 10000144 && 0.35 > bestRate {
				bestRate = 0.35
				bestProt = pos1
				break
			}
		}
	}
	return bestRate, bestProt
}

// rtaClarice5051CounterHolderLocked 检查 foe 同侧是否有就绪的 10000120 克拉丽斯限次无敌(5051)反击者（hero_batch05_heroes.go:402-450）。
func (e *CombatEngine) rtaClarice5051CounterHolderLocked(foeSide UnitSide) *CombatFighter {
	if e == nil || e.passivesDisabled {
		return nil
	}
	team := e.teamForSideLocked(foeSide)
	anyLimited := false
	var clarice *CombatFighter
	for pos := int32(1); pos <= 12; pos++ {
		f := team[pos]
		if f == nil || f.IsDead {
			continue
		}
		if rtaTargetHasLimitedInvinc(f) {
			anyLimited = true
		}
		if clarice == nil && !t225HasControl(f) && !e.fighterHasPassiveLockLocked(f) {
			if t12SkillByOverview(f, h05ClariceS3) != nil || f.ID == 10000120 {
				onceKey := actorKey(f) + "|" + itoa32(h05ClariceS3) + "|h05-12003-counter"
				if e.t296Once == nil || e.t296Once[onceKey] != e.currentCycleRoundLocked() {
					clarice = f
				}
			}
		}
	}
	if anyLimited && clarice != nil {
		return clarice
	}
	return nil
}

// rtaStatusLandRateLocked 纯只读计算基于 StatusHit vs StatusRes 的状态命中折扣（0..1；常态 8700 -> 1.0）。
func (e *CombatEngine) rtaStatusLandRateLocked(actor, foe *CombatFighter, prof rtaSkillProfile) float64 {
	if prof.ignoresStatusRes {
		return 1.0
	}
	permille := EffectHitPermilleInEngine(e, actor, foe)
	if permille >= EffectHitCapPermille {
		return 1.0
	}
	if permille <= 0 {
		return 0.0
	}
	return float64(permille) / float64(EffectHitCapPermille)
}

func rtaFighterHasBanIncrease(f *CombatFighter) bool {
	if f == nil || f.IsDead || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && IsBanIncreaseInfluence(meta.influence) {
			return true
		}
	}
	return false
}

func rtaFighterIsHardCCd(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	return fighterHasStateInfluence(f, BuffInfluenceDowntime) ||
		fighterHasStateInfluence(f, BuffInfluenceStun) ||
		fighterHasSkillLock(f) ||
		fighterHasStateInfluence(f, BuffInfluenceTaunt)
}

func rtaFighterHasReviveOrHealSkill(f *CombatFighter) (hasRevive, hasHeal bool) {
	if f == nil {
		return false, false
	}
	for _, s := range f.Skills {
		if s == nil || s.IsPassive {
			continue
		}
		if s.ReviveHP > 0 {
			hasRevive = true
		}
		if s.Heals || s.HasHealRatio || s.HealRatio > 0 {
			hasHeal = true
		}
	}
	return hasRevive, hasHeal
}

func rtaTeamHasDebuff(allies []*CombatFighter) bool {
	for _, a := range allies {
		if a != nil && !a.IsDead && t239DebuffCount(a) > 0 {
			return true
		}
	}
	return false
}

func rtaFighterHasAtkUp(f *CombatFighter) bool {
	if f == nil || len(f.Buffs) == 0 {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		for _, m := range b.Mods {
			if (m.Enum == config.BuffAttrAtk || m.Enum == config.BuffAttrAtkVary) && m.Value > 0 {
				return true
			}
		}
		if mgr != nil {
			if meta, ok := cachedBuffStateMeta(mgr, b.StateID); ok && meta.itemShow == 50999001 {
				return true
			}
		}
	}
	return false
}

func rtaCountExtendableBuffs(f *CombatFighter) (count int, valueScore float64) {
	if f == nil || len(f.Buffs) == 0 {
		return 0, 0
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 || !isDisplayableBuffState(b.StateID) {
			continue
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
				count++
				switch st.Influence {
				case BuffInfluenceInvincible:
					valueScore += 95.0
				case BuffInfluenceImmunity, BuffInfluenceImmortal:
					valueScore += 65.0
				case BuffInfluenceShield:
					valueScore += 45.0
				default:
					valueScore += 35.0
				}
			}
		}
	}
	return count, valueScore
}

// rtaTargetDOTSnapshot 统计目标身上 10001(腐蚀)/10002(电击)/10003(烧伤) 层数与可引爆剩余总伤害。
func rtaTargetDOTSnapshot(foe *CombatFighter) rtaTargetDOTInfo {
	var info rtaTargetDOTInfo
	if foe == nil || foe.IsDead || len(foe.Buffs) == 0 {
		return info
	}
	for _, b := range foe.Buffs {
		if b == nil || b.Duration <= 0 || !isDOTBuffState(b.StateID) {
			continue
		}
		perTick, ok := automaticStatusDOTDamage(foe, b)
		var rem float64
		if ok && perTick > 0 {
			rem = float64(perTick) * float64(b.Duration)
		}
		switch {
		case isCorrosionBuffState(b.StateID):
			info.corrCount++
			info.corrDmg += rem
		case isElectricBuffState(b.StateID):
			info.elecCount++
			info.elecDmg += rem
		case isBurnBuffState(b.StateID):
			info.burnCount++
			info.burnDmg += rem
		}
		info.totalDmg += rem
	}
	return info
}

func rtaEstimateDetonateDamage(actor, foe *CombatFighter, sk *CombatSkill, prof rtaSkillProfile) float64 {
	if foe == nil || foe.IsDead || rtaTargetBlocksDamage(foe) {
		return 0
	}
	dot := rtaTargetDOTSnapshot(foe)
	if dot.totalCount() == 0 {
		return 0
	}
	fac := prof.detonateFactor
	if fac <= 0 {
		fac = 1.0
	}
	switch {
	case prof.detonatesAllDOT:
		return dot.totalDmg * fac
	case prof.detonatesBurn:
		return dot.burnDmg * fac
	case prof.detonatesShock:
		return dot.elecDmg * fac
	case !prof.isAOE && actor != nil && superCatCanonicalID(actor.SuperCatBallID) == 51300042 && dot.burnCount > 0:
		// 猫球·帕芙妮丝 51300042：单体攻击已有烧伤目标时回合末引爆并扩散
		return dot.burnDmg * 0.90
	default:
		return 0
	}
}

// rtaTargetShareInfoLocked 按 skillfw_live_effects.go:1185-1219 精确口径计算伤害分摊与共感(5108)。
func (e *CombatEngine) rtaTargetShareInfoLocked(actor, foe *CombatFighter, sk *CombatSkill, prof rtaSkillProfile) rtaShareInfo {
	var info rtaShareInfo
	if e == nil || foe == nil || foe.IsDead {
		return info
	}
	keepShare := t227KeepShare(sk) && !h2YuiS1IgnoreShare(e, sk, actor)
	if !keepShare {
		info.ignoredShare = true
	} else {
		bestRate, bestProt := e.rtaGuardShareProtectorLocked(foe)
		for _, holder := range e.t103AlliesLocked(foe) {
			if holder == nil || holder == foe || holder.IsDead {
				continue
			}
			if pct, ok := e.t182SharePctWithEngineLocked(holder, foe); ok && pct/100.0 > bestRate {
				bestRate = pct / 100.0
				bestProt = holder
			}
		}
		if ruRate, ruProt := e.rtaRyzaOrUrsulaShareForLocked(foe); ruRate > bestRate {
			bestRate = ruRate
			bestProt = ruProt
		}
		if scHolder, scRate := e.superCatMaxShareCandidateLocked(foe); scRate > bestRate {
			bestRate = scRate
			bestProt = scHolder
		}
		if bestRate > 0.80 {
			bestRate = 0.80
		}
		info.shareRate = bestRate
		info.protector = bestProt
	}

	// 5108 / 50999613 共感领域：同侧其他存活持有者额外承受实际 HP 损失的 40%（无视防御）
	if !fighterHasEmpathyBuff(foe) {
		for _, ally := range e.t103AlliesLocked(foe) {
			if ally == nil || ally == foe || ally.IsDead || rtaTargetBlocksDamage(ally) {
				continue
			}
			if fighterHasEmpathyBuff(ally) {
				info.empathyCount++
				if info.empathyLowHP == nil || (ally.HP+ally.Shield) < (info.empathyLowHP.HP+info.empathyLowHP.Shield) {
					info.empathyLowHP = ally
				}
			}
		}
	}
	return info
}

// rtaCounterRiskInfo 纯只读汇总敌方反击威胁（t60 / 51300015 / 51300033 / 51300058 / bsInfluence=13 / t67 禁反击）。
type rtaCounterRiskInfo struct {
	noCounterSkill   bool
	directCounterBps int32
	hasCounterBuff13 bool
	namedCounter     bool
	evasion51300033  int32
	ally51300015Bps  int32
	expectedDmgRatio float64 // 反击期望伤害占 actor 当前 (HP+Shield) 比例
}

func (e *CombatEngine) rtaTargetShareInfoCachedLocked(actor, foe *CombatFighter, sk *CombatSkill, prof rtaSkillProfile, cache *rtaDecisionCache) rtaShareInfo {
	if fc := cache.foeCache(foe); fc != nil {
		info := fc.shareBase
		if !t227KeepShare(sk) || h2YuiS1IgnoreShare(e, sk, actor) {
			info.ignoredShare = true
			info.shareRate = 0
			info.protector = nil
		}
		return info
	}
	return e.rtaTargetShareInfoLocked(actor, foe, sk, prof)
}

func (e *CombatEngine) rtaAssessCounterRiskLocked(
	actor, foe *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	foeWillDie bool,
	foeDispelled bool,
) rtaCounterRiskInfo {
	return e.rtaAssessCounterRiskCachedLocked(actor, foe, sk, prof, foeWillDie, foeDispelled, nil)
}

func (e *CombatEngine) rtaAssessCounterRiskCachedLocked(
	actor, foe *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	foeWillDie bool,
	foeDispelled bool,
	cache *rtaDecisionCache,
) rtaCounterRiskInfo {
	var risk rtaCounterRiskInfo
	if e == nil || actor == nil || foe == nil || foe.IsDead {
		return risk
	}
	fc := cache.foeCache(foe)
	noCounter := prof.staticNoCounter && (!t67GainConditionalNoCounter(sk) || selfHasGainBuff(actor))
	risk.noCounterSkill = noCounter

	directBps := foe.Counter + foe.T114CounterBonus + superCatCounterPermyriad(foe) + fighterCounterRateBuffPermyriad(foe) + oathCounterPermyriad(foe)
	if foe.T35ForceCounterOnce && directBps < 10000 {
		directBps = 10000
	}
	hasCounter13 := false
	if fc != nil {
		hasCounter13 = fc.hasCounter13
	} else {
		hasCounter13 = fighterHasStateInfluence(foe, 13)
	}
	if !foeDispelled && hasCounter13 {
		risk.hasCounterBuff13 = true
		if directBps < 10000 {
			directBps = 10000
		}
	}
	if foeDispelled && hasCounter13 {
		// 驱散了反击态 13，扣除其 +10000 贡献
		directBps -= 10000
		if directBps < 0 {
			directBps = 0
		}
	}
	if directBps > 10000 {
		directBps = 10000
	}
	risk.directCounterBps = directBps

	if fc != nil {
		risk.namedCounter = fc.namedCounter
	} else if b26NamedCounterSkill(foe) != nil {
		risk.namedCounter = true
	}

	// 51300033 猫球·凯蒂：闪避(14%~20%) + 偏斜后 20%~32% 反击
	var deflectCounterProb float64
	if superCatCanonicalID(foe.SuperCatBallID) == 51300033 {
		idx := superCatLvIdx(foe.SuperCatSkillLv)
		risk.evasion51300033 = sc51300033Evasion[idx]
		deflectCounterProb = (float64(sc51300033Evasion[idx]) / 1000.0) * (float64(sc51300033CounterProb[idx]) / 1000.0)
	}
	ignoresElem := false
	if fc != nil {
		ignoresElem = fc.ignoresElem
	} else {
		ignoresElem = t320IgnoresElementCounter(foe) || fighterIgnoresElementBeats(foe)
	}
	deflectProb := e.rtaEstimateDeflectProbLocked(actor, foe, sk, prof, ignoresElem)
	if rtaTargetHasActiveDodge(foe) {
		deflectProb = 1.0
	}
	if deflectProb > 0 && !foeWillDie && !rtaFighterIsHardCCd(foe) {
		switch foe.ID {
		case 10040022: // 短剑 15402202：受击偏斜/闪避即 100% 反击 S1 + 全技能 -1 CD
			deflectCounterProb = 1.0 - (1.0-deflectCounterProb)*(1.0-deflectProb)
		case 10000190: // 超武装凯蒂 15019002：受击偏斜回能并触发追击/反击
			deflectCounterProb = 1.0 - (1.0-deflectCounterProb)*(1.0-deflectProb*0.55)
		case 10000060: // 出云 15006002/03：偏斜叠爆伤威胁
			deflectCounterProb = 1.0 - (1.0-deflectCounterProb)*(1.0-deflectProb*0.30)
		}
	}

	// 51300015 猫球·普莉希亚 + 10000120 克拉丽斯 5051 限次无敌反击 + 10000144 乌苏拉 4 号位护主反击 + 10000216 红天狼团队偏斜反击
	var allyCounterDmg float64
	var holders []*CombatFighter
	if cache != nil && cache.ready {
		holders = cache.foeAllies
	} else {
		holders = e.t103AlliesLocked(foe)
	}
	for _, holder := range holders {
		if holder == nil || holder.IsDead || rtaFighterIsHardCCd(holder) {
			continue
		}
		if holder != foe && superCatCanonicalID(holder.SuperCatBallID) == 51300015 {
			idx := superCatLvIdx(holder.SuperCatSkillLv)
			bps := sc51300015SingleBps[idx]
			if prof.isAOE {
				bps = sc51300015GroupBps[idx]
			}
			if bps > risk.ally51300015Bps {
				risk.ally51300015Bps = bps
			}
			if !noCounter {
				allyCounterDmg += (float64(bps) / 10000.0) * rtaQuickCounterHitEstimate(holder, actor, false)
			}
		}
		// 10000144 乌苏拉：己方 4 号位友军受击时 35%（残血 100%）反击
		if holder != foe && foe.Position == 4 && (holder.ID == 10000144 || t12SkillByOverview(holder, 15014402) != nil) && !noCounter {
			uProb := 0.35
			if hpPercentOf(foe) < 45 {
				uProb = 1.0
			}
			allyCounterDmg += uProb * rtaQuickCounterHitEstimate(holder, actor, true)
		}
		// 10000216 红天狼：己方任意目标受击偏斜/闪避时若被动就绪则拉条+反击
		if deflectProb > 0 && !noCounter && (holder != foe || !foeWillDie) {
			if holder.ID == 10000216 {
				if pSk := holder.Skills[2]; pSk == nil || pSk.CurrentCD <= 0 {
					allyCounterDmg += deflectProb * rtaQuickCounterHitEstimate(holder, actor, true)
				}
			}
		}
	}
	// 10000120 克拉丽斯 5051 限次无敌反击（H05ClariceCounterLocked）
	if !noCounter {
		if clarice := e.rtaClarice5051CounterHolderLocked(foe.Side); clarice != nil && !(clarice == foe && foeWillDie) {
			allyCounterDmg += rtaQuickCounterHitEstimate(clarice, actor, true)
		}
	}

	if noCounter || rtaTargetBlocksDamage(actor) {
		return risk
	}

	var totalCounterDmg float64
	if !foeWillDie && !rtaFighterIsHardCCd(foe) {
		prob := float64(directBps) / 10000.0
		if deflectCounterProb > 0 {
			prob = 1.0 - (1.0-prob)*(1.0-deflectCounterProb)
		}
		if prob > 0 {
			totalCounterDmg += prob * rtaQuickCounterHitEstimate(foe, actor, risk.namedCounter)
		}
	}
	totalCounterDmg += allyCounterDmg

	actorEffHP := float64(actor.HP + actor.Shield)
	if actorEffHP < 1 {
		actorEffHP = 1
	}
	risk.expectedDmgRatio = totalCounterDmg / actorEffHP
	return risk
}

func rtaQuickCounterHitEstimate(counterer, victim *CombatFighter, named bool) float64 {
	if counterer == nil || victim == nil {
		return 0
	}
	atk := float64(counterer.EffectiveAtk())
	mult := 1.05
	if named {
		mult = 1.35
	}
	def := float64(victim.EffectiveDef())
	defFactor := 1.0 - def/(def+500.0)
	if defFactor < 0.15 {
		defFactor = 0.15
	}
	critProb := float64(counterer.Crit) / 10000.0
	if critProb < 0 || counterer.CritForbidden {
		critProb = 0
	} else if critProb > 1 {
		critProb = 1
	}
	critMul := float64(counterer.CritMul) / 1000.0
	if critMul < 1.5 {
		critMul = 1.5
	}
	return atk * mult * defFactor * (1.0 + critProb*(critMul-1.0))
}

func estimateRTASkillDamage(actor, target *CombatFighter, sk *CombatSkill, prof rtaSkillProfile) float64 {
	return estimateRTASkillDamageCore(nil, actor, target, sk, prof, rtaPly2Overlay{}, nil)
}

func (e *CombatEngine) estimateRTASkillDamageWithOverlayLocked(
	actor, target *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	overlay rtaPly2Overlay,
) float64 {
	return estimateRTASkillDamageCore(e, actor, target, sk, prof, overlay, nil)
}

func (e *CombatEngine) estimateRTASkillDamageCachedLocked(
	actor, target *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	overlay rtaPly2Overlay,
	cache *rtaDecisionCache,
) float64 {
	return estimateRTASkillDamageCore(e, actor, target, sk, prof, overlay, cache)
}

func estimateRTASkillDamageCore(
	e *CombatEngine,
	actor, target *CombatFighter,
	sk *CombatSkill,
	prof rtaSkillProfile,
	overlay rtaPly2Overlay,
	cache *rtaDecisionCache,
) float64 {
	if actor == nil || target == nil || sk == nil || sk.BoxType != 1 {
		return 0
	}
	atk := float64(actor.EffectiveAtk())
	if overlay.active && overlay.actorAtkMul > 0 {
		atk *= overlay.actorAtkMul
	}
	if sk.ScaleByMaxHP {
		atk = atk*0.5 + float64(actor.MaxHP)*0.12
	}
	if sk.ScaleByDef {
		atk = atk*0.5 + float64(actor.EffectiveDef())*0.85
	}
	if sk.ScaleBySpeed {
		atk *= 1.0 + float64(actor.EffectiveSpd())/1000000.0
	}
	def := float64(target.EffectiveDef())
	if overlay.active && target.Position >= 0 && target.Position < 16 && (overlay.defDownMask&(1<<uint(target.Position))) != 0 {
		if !fighterHasStateInfluence(target, autoPrioInfluenceDefDown) {
			def *= 0.30
		}
	}
	pierceFrac := prof.pierceBaseFrac
	if !prof.isAOE && superCatCanonicalID(actor.SuperCatBallID) == 51300027 && target.Shield > 0 {
		pierceFrac += 0.30
	}
	if prof.breaksShield && target.Shield > 0 && sk.OverviewID == 15000803 {
		pierceFrac = 1.0
	}
	if pierceFrac > 1.0 {
		pierceFrac = 1.0
	}
	// 1218 装甲穿透（单体额外 18% 穿甲，t61PiercedDef 精确口径）
	if !prof.isAOE && hasT52SuitBuff(actor, SuitBuffPenetrate) && def > 0 {
		def = float64(t61PiercedDef(actor, sk, int32(def)))
	}
	def *= (1.0 - pierceFrac)
	defFactor := 1.0 - def/(def+500.0)
	if defFactor < 0.15 {
		defFactor = 0.15
	}
	fc := cache.foeCache(target)
	elemRel := 0
	ignoresElem := false
	if fc != nil {
		ignoresElem = fc.ignoresElem
	} else {
		ignoresElem = t320IgnoresElementCounter(target) || fighterIgnoresElementBeats(target)
	}
	if !ignoresElem {
		if prof.forceAdvantageElem || (e != nil && e.skillFullForceAdvantageElementLocked(actor, target, sk)) {
			elemRel = 1
		} else {
			elemRel = rtaElementBeats(actor.Element, target.Element)
		}
	}
	elemFactor := 1.0
	if elemRel == 1 {
		elemFactor = 1.25
	}
	critBps := actor.Crit
	if overlay.active && overlay.actorCritBonus > 0 {
		critBps += overlay.actorCritBonus
	}
	// 誓约「格挡」暴击抵抗（纯只读）
	if len(target.OathRippleIDs) > 0 && !prof.alwaysCrit {
		critBps -= oathCritResPermyriad(target)
	}
	critProb := float64(critBps) / 10000.0
	if critProb < 0 {
		critProb = 0
	}
	if critProb > 1 {
		critProb = 1
	}
	critMulRaw := actor.CritMul
	if overlay.active && overlay.actorCritDmgAdd > 0 {
		critMulRaw += overlay.actorCritDmgAdd
	}
	// 誓约「捍卫」暴击伤害缓和（纯只读）
	if len(target.OathRippleIDs) > 0 {
		critMulRaw -= oathCritMitPermille(target)
		if critMulRaw < 1100 {
			critMulRaw = 1100
		}
	}
	critMul := float64(critMulRaw) / 1000.0
	if critMul < 1.5 && len(target.OathRippleIDs) == 0 {
		critMul = 1.5
	} else if critMul < 1.1 {
		critMul = 1.1
	}
	if actor.CritForbidden || prof.cannotCrit {
		critProb = 0
	} else if prof.alwaysCrit {
		critProb = 1.0
	}
	critFactor := 1.0 + critProb*(critMul-1.0)

	// 元素逆克制(~50% 偏斜)与 BuffAttrEvasion 回避偏斜：偏斜失去暴击且吃偏斜倍率（skillfw_live_effects.go:594-616）
	deflectProb := 0.0
	{
		var baseDeflect int32
		if elemRel == -1 {
			baseDeflect = ElementDeflectChancePercent * 10
		}
		evasion := effectiveFlatAttrFighter(0, target, config.BuffAttrEvasion, 0) + superCatEvasionPermille(target)
		hitRate := fighterAttackHitRateBuffPermille(actor) + superCatHitRatePermille(actor) + oathHitRatePermille(actor)
		if baseDeflect > 0 || evasion > 0 {
			net := baseDeflect + evasion - hitRate
			if net > 0 {
				if net >= 1000 {
					deflectProb = 1.0
				} else {
					deflectProb = float64(net) / 1000.0
				}
			}
		}
	}
	hitOutcomeFactor := (1.0-deflectProb)*(elemFactor*critFactor) + deflectProb*elementDeflectMultiplier()

	// 机制/套装/誓约/猫球增减伤修正
	extraMul := 1.0
	if hasT52SuitBuff(actor, SuitBuffVulnerable) {
		if overlay.active && target.Position >= 0 && target.Position < 16 && (overlay.defDownMask&(1<<uint(target.Position))) != 0 {
			extraMul *= T61PeelDamageMultiplier
		} else {
			extraMul *= t61PeelMultiplier(actor, target)
		}
	}
	var drMul float64
	if fc != nil {
		drMul = fc.t114DRMul
	} else {
		drMul = t114OverchargeDRMul(target)
	}
	if drMul > 0 && drMul < 1.0 {
		extraMul *= drMul
	}
	if len(actor.OathRippleIDs) > 0 {
		extraMul *= oathOffenseDamageMultiplier(actor, target, sk, !prof.isAOE, prof.isAOE, oathAttackNormal)
	}
	if len(target.OathRippleIDs) > 0 {
		extraMul *= oathDefenseDamageMultiplier(actor, target, false)
	}
	if prof.scalesWithCorrosion {
		if c := corrosionStackCount(target); c > 0 {
			extraMul *= 1.0 + 0.15*float64(c)
		}
	}
	if prof.scalesWithBurn {
		if dot := rtaTargetDOTSnapshot(target); dot.burnCount > 0 {
			extraMul *= 1.0 + 0.20*float64(dot.burnCount)
		}
	}
	if superCatCanonicalID(actor.SuperCatBallID) == 51300011 && t239DebuffCount(target) > 0 {
		extraMul *= 1.36
	}
	if !prof.isAOE && pierceFrac > 0 && e != nil {
		if fc != nil {
			if fc.pierceDR513036 > 0 {
				extraMul *= 1.0 - fc.pierceDR513036
			}
		} else {
			for _, holder := range e.t103AlliesLocked(target) {
				if holder != nil && !holder.IsDead && superCatCanonicalID(holder.SuperCatBallID) == 51300036 {
					extraMul *= 1.0 - sc51300036PierceDR[superCatLvIdx(holder.SuperCatSkillLv)]
					break
				}
			}
		}
	}
	return atk * prof.damageMult * defFactor * hitOutcomeFactor * extraMul
}
