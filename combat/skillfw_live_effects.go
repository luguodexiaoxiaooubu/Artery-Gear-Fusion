package combat

// SkillFW live 6017 施法的「数值与BUFF」阶段（t4）。
// 三个 Operation 的所有者都在这一个文件：
//   - Hit：段表/暴击/减免/贯穿/护盾/掉落血与每次命中的遥测（数值与命中）；
//   - Resource：伤害派生收益（by_damage 回血、伤害盾、友军治疗）；
//   - Apply：段内 cast、lvNPassive、主动技 BUFF 与段后状态快照。
// 命中级被动观察者（反击/援助/受击族）不在这里，见 skillfw_live_reactions.go。

import (
	"log"
	"math"

	"server/config"
	"server/skilltext"
)

// isNoDamageEnemySkill reports whether a boxType==1 active skill has no native
// damage segments (SegSumRaw<=0) and its official description classifies as
// DamageIntentNoDamage (pure dispel/debuff/mark/assist skills such as 15010402,
// 15011902, 15013903, 15017802/04, 15019202/05/06, 15022202/05/06).
func isNoDamageEnemySkill(sk *CombatSkill) bool {
	if sk == nil || sk.OverviewID <= 0 || sk.BoxType != 1 || sk.IsPassive || sk.SegSumRaw > 0 {
		return false
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	hasOv := false
	tbl := ""
	if mgr := config.GetConfigManager(); mgr != nil {
		if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil {
			// Synthetic counter/followup skills built from passive rows (e.g. 15901103)
			// have IsPassive==1 in SkilloverviewData and SegSumRaw==0; never block them.
			if ov.IsPassive != 0 {
				return false
			}
			hasOv = true
			if raw := ov.ActiveDescs[lv]; raw != "" {
				tbl = skilltext.StripMarkup(raw)
			} else if raw := ov.ActiveDescs[1]; raw != "" {
				tbl = skilltext.StripMarkup(raw)
			}
		}
	}
	i18n := skilltext.SkillTextFor(sk.OverviewID, lv)
	intent, _ := skilltext.ClassifyDamageIntentTexts(hasOv, i18n, tbl, true)
	return intent == skilltext.DamageIntentNoDamage
}

// primaryHitRollKeyLocked identifies a draw in the committed native hit operation.
func (rt *SkillFWLiveRuntime) primaryHitRollKeyLocked(target *CombatFighter, axis string) SkillFWRollKey {
	return rt.currentRollKeyLocked(target, axis, "", 0)
}

func (rt *SkillFWLiveRuntime) rollPrimaryCriticalLocked(target *CombatFighter, chance int32) bool {
	if hook := t39CritRoll; hook != nil {
		return hook(chance)
	}
	key := rt.primaryHitRollKeyLocked(target, SkillFWRollAxisCritical)
	record, _ := rt.RNG.SkillFWDrawBasisPoints(key, min(chance, 10000), "effective critical chance")
	return record.Outcome
}

func (rt *SkillFWLiveRuntime) rollPrimaryDeflectionLocked(target *CombatFighter, chance int32, adjusted bool) bool {
	if adjusted {
		if outcome, known := elementDeflectPermilleOverride(chance); known {
			return outcome
		}
	} else if hook := elementDeflectRoller; hook != nil {
		return hook()
	}
	key := rt.primaryHitRollKeyLocked(target, SkillFWRollAxisDeflection)
	record, _ := rt.RNG.SkillFWDraw(key, chance, "effective deflection chance")
	return record.Outcome
}

func (rt *SkillFWLiveRuntime) rollPrimaryHeavyStrikeLocked(target *CombatFighter, chance int32) bool {
	if hook := heavyStrikeRoller; hook != nil {
		return hook(chance)
	}
	key := rt.primaryHitRollKeyLocked(target, SkillFWRollAxisHeavyStrike)
	record, _ := rt.RNG.SkillFWDraw(key, chance, "heavy strike chance")
	return record.Outcome
}

type skillFWCastHitCastState struct {
	actor                    *CombatFighter
	sk                       *CombatSkill
	res                      *SkillExecutionResult
	targetPos                int32
	isExtraAction            bool
	rates                    []float64
	amount                   int32
	supportSkill             bool
	healSkill                bool
	basePower                float64
	skillMul                 float64
	allyDmgAmp               float64
	splitMainOnly            bool
	splitActive              bool
	segCount                 int32
	supportNextSkillDmgBonus float64
	damageTargets            []*CombatFighter
	deflectedTargets         map[*CombatFighter]bool
	dodgedTargets            map[*CombatFighter]bool
	castCritOccurred         bool
	castCrit                 *t50CastCrit
	directKills              int
	damageDealtTotal         int64
	absorbedByShield         bool
	postActionProceeding     float32
}

type skillFWCastHitTargetState struct {
	target             *CombatFighter
	dmg                int32
	reported           int32
	segValues          []int32
	rawDmg             int32
	dmgType            int32
	eDefBase           int32
	eDef               int32
	mitigation         float64
	critMuls           []float64
	tTargetMul         float64
	markedHit          bool
	invHit             bool
	dodgeHit           bool
	deflected          bool
	landedDamage       bool
	dmgWeapon          int32
	dmgSuperCat        int32
	dmgReduced         int32
	dmgPostDmgReduce   int32
	shieldAbsorb       int32
	reflectAmt         int32
	hpBefore           int32
	empathyBase        int32
	transformedOnFatal bool
}

// skillFWCastHitLocked 是「数值与命中」阶段：按伤害计算、护盾吸收、致命判定、命中反应四阶段执行。
func (e *CombatEngine) skillFWCastHitLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	e.skillFullResetCastTransientLocked()
	cast := e.newSkillFWCastHitStateLocked(ctx)
	anyCleanHit := false
	for _, target := range cast.damageTargets {
		ts := e.skillFWCastHitComputeDamageLocked(ctx, cast, target)
		if !ts.dodgeHit && !ts.deflected {
			anyCleanHit = true
		}
		e.skillFWCastHitAbsorbShieldLocked(ctx, cast, ts)
		e.skillFWCastHitResolveFatalLocked(ctx, cast, ts)
		e.skillFWCastHitReactionsLocked(ctx, cast, ts)
	}
	// t67/CM-3：全部目标的偏斜与必闪均结算完毕后再执行一次技能后置状态/偷取/宕机，
	// 防止 AOE 中前置目标先触发 postTargets 把尚未判偏斜的后续目标误带入。
	if !e.damageOnlyCast && anyCleanHit {
		postTargets := ctx.targets
		if len(cast.dodgedTargets) > 0 || len(cast.deflectedTargets) > 0 {
			postTargets = make([]*CombatFighter, 0, len(ctx.targets))
			for _, tgt := range ctx.targets {
				if tgt != nil && !cast.dodgedTargets[tgt] && !cast.deflectedTargets[tgt] {
					postTargets = append(postTargets, tgt)
				}
			}
		}
		if len(postTargets) > 0 {
			shieldsBefore := make([]int32, len(postTargets))
			for i, tgt := range postTargets {
				if tgt != nil {
					shieldsBefore[i] = tgt.Shield
				}
			}
			e.t67PostSkillEffectsLocked(ctx.actor, ctx.sk, postTargets)
			e.heroB04StealLocked(ctx.actor, ctx.sk, postTargets, ctx.res)
			e.rosePrincessTransferBuffsLocked(ctx.actor, ctx.sk, postTargets)
			if ctx.sk.OverviewID == h05AkasiaS3 || ctx.sk.OverviewID == h05AkasiaS3Awaken {
				e.H05AkasiaS3HitDownLocked(ctx.actor, postTargets, ctx.sk.OverviewID, ctx.sk.SkillLevel)
			}
			if ctx.sk.OverviewID == h05SPClariceS1 {
				for _, tgt := range postTargets {
					e.H05SPClariceS1DowntimeLocked(ctx.actor, tgt, ctx.sk.SkillLevel)
				}
			}
			for i, tgt := range postTargets {
				if tgt != nil && tgt.Shield != shieldsBefore[i] {
					e.queueStageShieldSyncFallbackLocked(tgt)
				}
			}
		}
		if ctx.sk.OverviewID == h05ClariceS3 && !cast.isExtraAction {
			e.H05ClariceS3PostCastLocked(ctx.actor, ctx.sk.SkillLevel)
		}
	}
	ctx.directKills, ctx.damageDealtTotal = cast.directKills, cast.damageDealtTotal
	ctx.absorbedByShield = cast.absorbedByShield
	ctx.castCritOccurred, ctx.castCrit = cast.castCritOccurred, cast.castCrit
	ctx.deflectedTargets, ctx.dodgedTargets, ctx.damageTargets = cast.deflectedTargets, cast.dodgedTargets, cast.damageTargets
	ctx.postActionProceeding = cast.postActionProceeding
	// Kraken S3 pushes before applying Bind. A pre-existing Bind still
	// blocks the push through the normal gauge gate.
	if !e.damageOnlyCast && !ctx.isExtraAction && ctx.sk != nil && ctx.sk.OverviewID == 15017603 {
		t113ApplyCastGaugeCooldownFiltered(e, ctx.actor, ctx.sk, ctx.targets, ctx.deflectedTargets, ctx.dodgedTargets, ctx.res, &ctx.postActionProceeding)
	}
	return nil
}

func (e *CombatEngine) newSkillFWCastHitStateLocked(ctx *skillFWLiveCastContext) *skillFWCastHitCastState {
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	targetPos, isExtraAction := ctx.targetPos, ctx.isExtraAction
	rates, amount := ctx.rates, ctx.amount
	segSumEff, t125RatePct := ctx.segSumEff, ctx.t125RatePct
	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-03 (server half):
	// Normalize single-branch SkillsSeg weights when sum(positive rates) deviates from 1.0
	// (e.g. 15002802/04 Σ=1.05, 15402503 Σ=0.90) while keeping multi-sum totals (Σ>=2.0) intact.
	if normRates, normSum, didNorm := holdEngineNormalizeSegmentRates(rates, segSumEff); didNorm {
		rates = normRates
		segSumEff = normSum
		ctx.rates = normRates
		ctx.segSumEff = normSum
	}
	supportSkill, healSkill, targets := ctx.supportSkill, ctx.healSkill, ctx.targets
	_ = isExtraAction
	// 伤害计算：逐段 basePower * 技能总倍率 * 段百分比 * 段暴击 * 目标 Def 减免，
	// 段值累加成总伤害。技能总倍率 = 槽位基准倍率 × 等级增伤系数（t3，见 SkillDamageMultiplier）。
	// t6（Task-Fix-05）：特殊伤害机制（生命/防御/速度转伤害，docs/AUDIT_2026-10-29.md §3.4）
	// 因客户端配表无独立数值列且客户端无本地公式，依任务约束默认禁用（Enabled=false，系数全0.0）；
	// 仅当外部显式通过 config.SetSpecialSkillScaleConfig 启用时才生效，杜绝臆造数值污染默认战斗环境。
	//
	// t61：上面这条「实验通道」不再是生产口径。带 ScaleByMaxHP/Def/Speed 标签的技能改为消费
	// **同技能同等级的 I18n 原文系数**（skilltext.StatScaleFor，见 combat/stat_scale.go）：
	// basePower = 攻击力*原文攻击力% + 生命*原文生命% + 防御*原文防御%（速度项按原文每点%），
	// 且文案既已给出完整混合伤害，则技能总倍率取 1（文本即公式，绝不再乘槽位倍率）。
	// 取不到原文系数（L7/L8 超等级、无文案、目标生命类混合项、封顶、条件、歧义）时保持
	// fail-open 原样，绝不回落到 Proposal*；显式 Enabled 的旧实验通道仅作为兼容保留在下方。
	eAtk := actor.EffectiveAtk()
	basePower := float64(eAtk)
	mulOverride := 0.0
	textApplied := false
	expSpeedApplied := false
	if textBase, textMul, applied := textStatScaleBasePowerWith(actor, sk, segSumEff); applied {
		textApplied = true
		basePower = textBase
		mulOverride = textMul
	} else if b06Base, b06Mul, ok := heroBatch06JessieS3BasePower(actor, sk); ok {
		// t21 组06：杰西 S3（15006803/15006804）低血伤害分支——原文「伤害加成值由
		// 15.9% 自身最大生命值变为 50.9% 自身已损失生命值」是**替换**而非叠加；
		// 本技能 SegSumRaw=2.0（两个同值 sum 组），原文只给一份伤害量 ⇒ 倍率归一到 1。
		textApplied = true
		basePower = b06Base
		mulOverride = b06Mul
	} else if sk != nil {
		scaleCfg := config.GetSpecialSkillScaleConfig()
		if scaleCfg.Enabled {
			if sk.ScaleByMaxHP && scaleCfg.HPScaleRate > 0 {
				basePower += float64(actor.EffectiveMaxHP()) * scaleCfg.HPScaleRate
			}
			if sk.ScaleByDef && scaleCfg.DefScaleRate > 0 {
				basePower += float64(actor.EffectiveDef()) * scaleCfg.DefScaleRate
			}
			if sk.ScaleBySpeed && scaleCfg.SpeedScaleRate > 0 {
				spd := float64(actor.EffectiveSpd())
				if spd > 1000 {
					spd /= 1000.0
				}
				basePower *= (1.0 + spd*scaleCfg.SpeedScaleRate)
				expSpeedApplied = true
			}
		}
	}
	// t184（t176 批准）：幻影三技能「自身每 N 点速度，使伤害提高 X%」的**公共乘子**。
	//
	// 独立乘子位：只乘 basePower，不动 TotalRate/skillMul，因此与 t34 文案倍率通道、
	// 以及 t179 的逐目标分流乘区（作用在 basePower 之后的逐目标覆盖）都正交。
	// R1：文本混合公式通道已接管（textApplied）时不再乘，避免与 stat_scale.go:137 双计；
	// R-extra：旧实验通道已乘过速度时让位，避免第三组速度乘区。
	if !textApplied && !expSpeedApplied {
		if mult, ok := t184SpeedBonusMultiplier(actor, sk); ok {
			basePower *= mult
		}
		// b01/t33：15003604 觉醒 S3「自身每 1 点速度，使伤害提高 0.1125%」（t184 名单
		// 未覆盖；ScaleBySpeed 标签因觉醒行无 lvNDesc 恒 false，textStatScaleBasePower
		// 的速度项不可达）。系数只来自 skilltext.StatScaleFor 原文解析（与 t184 同千分点
		// 刻度），不写死数值；只乘 basePower，与 TotalRate/skillMul 正交；基座 15003603
		// 同句未接（记缺口），此处仅认 15003604，L7+ 不接管。
		if mult, ok := HeroBatch01ChloeAwakeSpeedMult(actor, sk); ok {
			basePower *= mult
		}
		// PreloadSkillSubtable pool + user-authorized calibration 2026-11-28:
		// 15009085, 15009081 (siblings of 15009001) and 15007881 (sibling of 15007801) scale damage by +0.075% per Speed point.
		if sk != nil && (sk.OverviewID == 15009085 || sk.OverviewID == 15009081 || sk.OverviewID == 15007881) {
			spdPts := float64(actor.EffectiveSpd()) / t61SpdUnit
			basePower *= 1.0 + spdPts*0.00075
		}
	}
	if mult, ok := heroB04StealthAmpMult(actor, sk); ok {
		basePower *= mult
	}
	// t226（15012403）：「场上有目标死亡时，攻击倍率提高 25%，最多叠加 3 次」。
	// 落在独立乘子位：只乘 basePower，不改 TotalRate/skillMul，不与 active 段原文倍率双乘。
	if mult, ok := t226DeathStackMultiplier(actor); ok {
		basePower *= mult
	}

	if basePower < 0 {
		basePower = 0
	}
	skillMul := SkillDamageMultiplier(sk)
	if mulOverride > 0 {
		skillMul = mulOverride
	}
	if isExtraAction && sk != nil && sk.OverviewID == 15007881 {
		// PreloadSkillSubtable pool + user-authorized calibration 2026-11-28:
		// 15007881 post-attack chase uses branch 11007884 at 0.60x damage multiplier.
		skillMul = 0.60
		for _, br := range sk.SumBranches {
			if br.SumID == 11007884 {
				res.SkillSumID = br.SumID
				res.SkillBranchID = br.BranchID
				if len(br.Rates) > 0 {
					rates = br.Rates
					ctx.rates = br.Rates
				}
				break
			}
		}
	}
	// t125：原文改写倍率优先（例 15007502「变为对敌方全体造成 90.1% 攻击力的伤害」
	// = 本次施放 TotalRate 就是 0.901，不是槽位默认 ×段百分比）。
	if t125RatePct > 0 {
		skillMul = t125RatePct / 100.0
		t125LastAppliedRate = skillMul
	}
	// t87：15021510「除自身外的己方目标主动攻击时…其每损失1%生命值，伤害提高0.8%，
	// 最多使伤害提高40%」。只作用于主动攻击伤害主链；受益人 HP 损失现算（满血 1.0）。
	// 该乘区与同技能的自身增幅（0.5%/损失）、反击率（35%/7%）、30% 治疗相互独立。
	// 乘区在逐目标/逐段结算处统一施加（见下方 segF），这样 t179 的主/附目标覆盖
	// （targetMul 整体替换 skillMul）也不会把它吃掉；满血/无 holder 时恒为 1.0。
	// HERO-P1-04a: SP 蕾拉 Rank6「除自身外的己方目标主动攻击时」仅限己方回合主动攻击（含自身追击），
	// 排除反击（executingCounter）、援助（executingAssist）及非自身回合额外行动。
	allyDmgAmp := 1.0
	if !e.executingCounter && !e.executingAssist && (!isExtraAction || e.CurrentActor == nil || e.CurrentActor == actor) {
		allyDmgAmp = e.t87AllyDamageAmpLocked(actor)
	}
	// t179：主目标 / 主目标外两套原文倍率（15000901 / 15000904，逐目标覆盖乘区）。
	//
	// 主目标判定必须与文件末尾 MainTarget 字段**同源**（t175 M8 强制项）：两者都用
	// 「最终 targets + 同一谓词」，禁止一条用 targetPos、另一条用 tauntTarget 造成
	// 「MainTarget=true 却拿到附目标倍率」的裂缝。
	//
	// 唯一附加规则：最终只有 1 个目标时按主目标处理（t175 M8）。t250 挑衅会把
	// targets 整体替换成挑衅者、单敌关卡本来就只有 1 个目标，这两种情况下
	// 「主目标外」分支无意义——按主目标口径发给唯一目标，且与 MainTarget 一致
	// （MainTarget 在 amount==1 时也恒 true）。
	splitMainOnly := amount == 1 || len(targets) == 1
	// t176 R2：原文混合公式（textStatScaleBasePower 已 applied）时**禁止**再叠加分流乘区——
	// 那时 basePower 已是「攻击力*原文攻击% + 生命/防御原文分量」、mulOverride 已是原文
	// 剩余乘区，再乘一次主/附目标倍率就是双乘。仅在 applied=false（mulOverride==0）时启用。
	if er, ok := e.h2NioS3EmpowerLocked(actor, sk); ok {
		skillMul = er
	}
	h2ApplyPhantomS1SplitLocked(actor, sk)
	splitActive := sk != nil && sk.RateSplit && mulOverride <= 0
	// S6（**假设**，t175 未消项 U1/U2）：主目标不在最终 targets 里（targetPos 指向
	// 的位置已死/被替换/为空）时整批按附目标倍率处理，并打一次日志留痕——绝不把
	// 主目标倍率发给任何人。原文与原版在此场景的行为未知，此处取保守口径。
	if splitActive && !splitMainOnly && !splitTargetPosPresent(targets, targetPos) {
		log.Printf("[COMBAT] split_main_missing battleId=%d side=%s pos=%d ov=%d lv=%d targetPos=%d targets=%d ⇒ 全体按附目标倍率 %.4f",
			e.BattleID, actor.Side, actor.Position, sk.SkillID, sk.SkillLevel, targetPos, len(targets), sk.RateOut)
	}
	// B3：非治疗的己方池技能不产生任何命中条目 —— 既不掉血，也不飘绿字。
	// 它的效果全部由段内 buff / lvNPassive 载荷承担（本文件 :681-692）。
	// 客户端 targetlist 允许为空：CombatMainController.lua:1856 `or {}` 后
	// 0 条直接跳过，:1075-1082 的段数校验也在没有 hit 时不触发。
	damageTargets := targets
	if supportSkill && !healSkill {
		damageTargets = nil
	} else if !supportSkill && !healSkill && isNoDamageEnemySkill(sk) {
		damageTargets = nil
	}
	var supportNextSkillDmgBonus float64
	if len(damageTargets) > 0 && !healSkill && !supportSkill {
		supportNextSkillDmgBonus = e.ConsumeSupportNextSkillDmgBonusLocked(actor, sk)
		e.skillFullAllyPreAttackReactionLocked(damageTargets[0], actor, sk, amount != 1, res)
		e.wbFieldRulePreAttackLocked(actor)
	}
	return &skillFWCastHitCastState{
		actor:                    actor,
		sk:                       sk,
		res:                      res,
		targetPos:                targetPos,
		isExtraAction:            isExtraAction,
		rates:                    rates,
		amount:                   amount,
		supportSkill:             supportSkill,
		healSkill:                healSkill,
		basePower:                basePower,
		skillMul:                 skillMul,
		allyDmgAmp:               allyDmgAmp,
		splitMainOnly:            splitMainOnly,
		splitActive:              splitActive,
		segCount:                 int32(len(rates)),
		supportNextSkillDmgBonus: supportNextSkillDmgBonus,
		damageTargets:            damageTargets,
		deflectedTargets:         make(map[*CombatFighter]bool, 2),
		dodgedTargets:            make(map[*CombatFighter]bool, 2),
		castCrit:                 &t50CastCrit{Actor: actor, Skill: sk},
	}
}

// skillFWCastHitComputeDamageLocked 阶段 1：伤害计算（防御/贯穿、克制/偏斜/暴击/重击、分段、减伤/分担/封顶）。
func (e *CombatEngine) skillFWCastHitComputeDamageLocked(ctx *skillFWLiveCastContext, cast *skillFWCastHitCastState, target *CombatFighter) *skillFWCastHitTargetState {
	actor, sk := cast.actor, cast.sk
	healSkill := cast.healSkill

	ts := &skillFWCastHitTargetState{target: target, dmgType: DmgTypeOrdinary}
	eDefBase, eDef, ignoreDamageReduction := e.computeHitEffectiveDefLocked(actor, target, sk, healSkill, cast.amount)
	ts.eDefBase, ts.eDef = eDefBase, eDef

	elemRel, mitigation, guardMul, dmgType, markedHit, inv, deflected, dodgeInf := e.computeHitElementAndDeflectLocked(ctx, actor, target, sk, ts, eDef, healSkill, ignoreDamageReduction, cast.amount)

	critMul := 1.0
	if !healSkill && !ts.dodgeHit {
		critMul, mitigation, dmgType = e.computeHitCritAndThumpLocked(ctx, cast, actor, target, sk, elemRel, deflected, ignoreDamageReduction, dmgType, mitigation, guardMul)
	}

	dmg, reported, rawDmg, dmgWeapon, dmgSuperCat, segValues, critMuls, targetMul := e.computeHitOffenseAndSegmentsLocked(ctx, cast, target, dmgType, critMul, mitigation)
	if healSkill {
		dmg, reported, segValues, dmgType = e.applyCastHitHealLocked(cast, target, eDef, mitigation, critMuls, markedHit, dmg, reported, segValues)
	} else {
		dmg, reported, segValues = e.applyCastHitDefensiveMitigationLocked(cast, target, ts, dmg, reported, segValues, dmgType, inv, deflected, dodgeInf, ignoreDamageReduction)
	}

	ts.dmg = dmg
	ts.reported = reported
	ts.segValues = segValues
	ts.rawDmg = rawDmg
	ts.dmgType = dmgType
	ts.mitigation = mitigation
	ts.critMuls = critMuls
	ts.tTargetMul = targetMul
	ts.markedHit = markedHit
	ts.deflected = deflected
	ts.dmgWeapon = dmgWeapon
	ts.dmgSuperCat = dmgSuperCat
	return ts
}

func (e *CombatEngine) computeHitEffectiveDefLocked(actor, target *CombatFighter, sk *CombatSkill, healSkill bool, amount int32) (eDefBase, eDef int32, ignoreDamageReduction bool) {
	feidiShielded := b03FeidiHasShield(target)
	ignoreDamageReduction = sk != nil && sk.OverviewID == b03FeidiS3 && feidiShielded
	if ignoreDamageReduction {
		e.b03FeidiS3StripLocked(target)
	}
	eDefBase = target.EffectiveDef()
	if !healSkill {
		if addDefP := e.skillFullPreAttackAllyDefPermilleLocked(target, actor, sk, amount != 1); addDefP > 0 {
			eDefBase = boundedCombatInt32(math.Round(float64(eDefBase) * (1.0 + float64(addDefP)/1000.0)))
		}
		if graceDefMul := e.heroAuditGraceAoEDefMulLocked(target, actor, amount != 1); graceDefMul > 1.0 {
			eDefBase = boundedCombatInt32(math.Round(float64(eDefBase) * graceDefMul))
		}
	}
	eDef = eDefBase
	if sk != nil {
		eDef = ApplyDamageIgnoreDefense(sk, target, eDef)
	}
	eDef = exclusiveWeaponPiercedDef(actor, target, eDef)
	eDef = t61PiercedDef(actor, sk, eDef)
	eDef = e.buffDefPierceLocked(actor, eDef)
	if sk != nil && sk.OverviewID == b03FeidiS3 {
		eDef = int32(float64(eDef) * (1 - b03FeidiS3PiercePct(feidiShielded)))
	} else {
		eDef = e.t126PiercedDefForTargetLocked(actor, target, sk, eDef)
	}
	eDef = e.skillFullDefPierceLocked(actor, target, sk, eDef)
	if !healSkill {
		if scPierce := superCatPreAttackDefPierce(actor, target, amount != 1); scPierce > 0 {
			eDef = max(int32(math.Round(float64(eDef)*(1.0-scPierce))), 0)
		}
		eDef = e.wbFieldRulePiercedDefLocked(actor, sk, amount, eDef)
		eDef = e.wbEnragePiercedDefLocked(actor, eDef)
		e.rogueConsume40304PreHitLocked(actor, target)
		eDef = e.rogue40304PiercedDefLocked(actor, target, eDef)
	}
	target.T114PiercedPending = !healSkill && eDef < eDefBase
	return eDefBase, eDef, ignoreDamageReduction
}

func (e *CombatEngine) resolveHitElementRelationLocked(ctx *skillFWLiveCastContext, actor, target *CombatFighter, sk *CombatSkill) int {
	// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04: bsInfluence=5011 ("不受克制关系影响")
	// neutralizes elemental counter/disadvantage when carried by either attacker or defender.
	if holdEngineHasInfluence5011IgnoreElement(actor) || holdEngineHasInfluence5011IgnoreElement(target) {
		return 0
	}
	elemRel := elementRelationFor(actor, target)
	overrideElement := func(element int32) int {
		attackActor := *actor
		attackActor.Element = element
		return elementRelationFor(&attackActor, target)
	}
	if ctx.castCounterElement {
		if element, ok := h2CounterElement[target.Element]; ok {
			return overrideElement(element)
		}
	} else if element, ok := l03CounterElementFor(sk, target); ok {
		return overrideElement(element)
	}
	if element, ok := b02L05CounterElement(sk, target); ok {
		return overrideElement(element)
	}
	if (e.skillFullForceAdvantageElementLocked(actor, target, sk) || holdEngineHasInfluence20004ForceAdvantage(actor)) && !t320IgnoresElementCounter(target) && !skillAllPart04IgnoresElementCounter(target) && !enemyPassiveIgnoresElementCounter(target) && !superCatIgnoresElementCounter(actor, target) {
		return 1
	}
	if element, ok := b03L02CounterElement(sk, target); ok {
		return overrideElement(element)
	}
	if element, ok := b03L06CounterElement(sk, target); ok {
		return overrideElement(element)
	}
	return elemRel
}

func (e *CombatEngine) computeHitElementAndDeflectLocked(ctx *skillFWLiveCastContext, actor, target *CombatFighter, sk *CombatSkill, ts *skillFWCastHitTargetState, eDef int32, healSkill, ignoreDamageReduction bool, amount int32) (elemRel int, mitigation, guardMul float64, dmgType int32, markedHit, inv, deflected bool, dodgeInf int32) {
	elemRel = e.resolveHitElementRelationLocked(ctx, actor, target, sk)
	mitigation = DefenseMitigation(float64(eDef))
	if healSkill {
		mitigation = 1.0
	}
	dmgType = DmgTypeOrdinary
	guardMul = 1.0
	if healSkill {
		return
	}
	if _, marked := e.buffStateInfluenceLocked(target, IsMarkInfluence); marked {
		markedHit = true
		mitigation *= 1.15
	}
	// 无敌（5001/限次/支援）优先于必定闪避（5052/5054），标记（5104）抑制必闪。
	_, inv = e.buffStateInfluenceLocked(target, IsInvincibleInfluence)
	if !inv && e.consumeLimitedInvincibleLocked(target) {
		inv = true
	}
	if !inv && e.supportInvincibleLocked(target) {
		inv = true
	}
	if !inv && !markedHit {
		if inf, dodged := e.guaranteedDodgeInfluenceLocked(target); dodged && e.consumeGuaranteedDodgeLocked(target) {
			ts.dodgeHit = true
			dodgeInf = inf
			dmgType = DmgTypeDodge
		}
	}
	mitigation *= t61PeelMultiplier(actor, target)
	if !ignoreDamageReduction {
		guardMul = e.t67GuardDamageMultiplier(target)
		// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04: bsInfluence=5999 防卫模式 (50999023)
		// applies -15% team mitigation without double-stacking when t67GuardDamageMultiplier is active.
		guardMul *= e.holdEngineGuard5999DamageMulLocked(target, guardMul)
		mitigation *= guardMul
		mitigation *= t114OverchargeDRMul(target)
	}
	mitigation *= e.t320GroupDamageMul(target, sk)
	if !ignoreDamageReduction {
		mitigation *= e.t311BanReviveDRMul(target)
		mitigation *= t261HiddenDamageMultiplier(target, sk, amount)
		if !e.passivesDisabled {
			mitigation *= 1 - float64(HeroBatch01LydiaCoolingReduction(target))/100
		}
		mitigation *= oathDefenseDamageMultiplier(actor, target, false)
		e.observeRTAHitTakenLocked(target)
	}
	if !ts.dodgeHit {
		if target.consumePendingDeflect() {
			deflected = true
			mitigation *= elementDeflectMultiplier()
		}
		if !deflected && e.t311ConsumeForceDeflect(target) {
			deflected = true
			mitigation *= elementDeflectMultiplier()
		}
		if !deflected {
			if elemRel == 1 {
				mitigation *= elementAdvantageMultiplier()
			}
			evasion := effectiveFlatAttrFighter(0, target, config.BuffAttrEvasion, 0) + superCatEvasionPermille(target) + e.skillFullEvasionDeltaLocked(target, actor, sk) + e.wbFieldRuleEvasionDeltaLocked(target) + e.arenaFieldRuleEvasionDeltaLocked(target)
			hitRate := fighterAttackHitRateBuffPermille(actor) + superCatHitRatePermille(actor) + oathHitRatePermille(actor) + e.skillFullHitRateDeltaLocked(actor, target, sk)
			if evasion == 0 && hitRate == 0 {
				if elemRel == -1 && e.skillFWLive.rollPrimaryDeflectionLocked(target, ElementDeflectChancePercent*10, false) {
					deflected = true
					mitigation *= elementDeflectMultiplier()
				}
			} else {
				baseDeflect := int32(0)
				if elemRel == -1 {
					baseDeflect = ElementDeflectChancePercent * 10
				}
				netDeflect := baseDeflect + evasion - hitRate
				if e.skillFWLive.rollPrimaryDeflectionLocked(target, netDeflect, true) {
					deflected = true
					mitigation *= elementDeflectMultiplier()
				}
			}
		}
		if deflected {
			dmgType = DmgTypeDodge
			mitigation *= e.arenaFieldRuleDeflectDamageMulLocked()
		}
	}
	return
}

func (e *CombatEngine) computeHitCritAndThumpLocked(ctx *skillFWLiveCastContext, cast *skillFWCastHitCastState, actor, target *CombatFighter, sk *CombatSkill, elemRel int, deflected, ignoreDamageReduction bool, dmgType int32, mitigation, guardMul float64) (float64, float64, int32) {
	critMul := 1.0
	eCrit := effectiveHitCritBasisPoints(actor, target, elemRel)
	if !deflected && !actor.CritForbidden && !ctx.castCannotCrit && !heroBatch06CastForbidsCrit(sk) && !e.skillFullCannotCritLocked(actor, sk) && (ctx.castMustCrit || (!e.passivesDisabled && HeroBatch01LydiaMustCrit(actor)) || (eCrit > 0 && e.skillFWLive.rollPrimaryCriticalLocked(target, eCrit))) {
		critMul = BaseCritMultiplier(actor, nil)
		critMul = exclusiveWeaponCritMul(actor, sk, critMul)
		if bonus := e.b03CastCritBonusLocked(actor, sk); bonus > 0 {
			critMul *= 1.0 + bonus
		}
		if bonus := t114CastCritDmgBonusLocked(actor, sk); bonus > 0 {
			critMul += bonus
		}
		if delta := e.skillFullCritDamageDeltaLocked(actor, target, sk); delta != 0 {
			critMul += float64(delta) / 1000.0
			if critMul < 1.01 {
				critMul = 1.01
			}
		}
		if bonus := e.heroAuditMadokaS3CritMulBonusLocked(actor, sk); bonus > 0 {
			critMul += bonus
		}
		critMul = ApplyCritMitigation(critMul, target)
		dmgType = 3
		cast.castCritOccurred = true
	}
	if dmgType == DmgTypeOrdinary && !deflected {
		if e.skillFWLive.rollPrimaryHeavyStrikeLocked(target, heavyStrikeChancePermille(elemRel)) {
			critMul = heavyStrikeMultiplier()
			dmgType = DmgTypeThump
		}
	}
	// The pre-hit shield may already have been stripped. Reuse the captured
	// damage-reduction bypass for received-critical passives, not crit stats.
	if dmgType == DmgTypeCrit && !ignoreDamageReduction {
		critDRMul := e.t50CritReceivedDamageMultiplierLocked(target)
		mitigation *= t67CritDamageAdjustment(target, guardMul, critDRMul)
	}
	return critMul, mitigation, dmgType
}

func (e *CombatEngine) computeHitOffenseAndSegmentsLocked(ctx *skillFWLiveCastContext, cast *skillFWCastHitCastState, target *CombatFighter, dmgType int32, critMul, mitigation float64) (dmg, reported, rawDmg, dmgWeapon, dmgSuperCat int32, segValues []int32, critMuls []float64, targetMul float64) {
	actor, sk := cast.actor, cast.sk
	rates, amount := cast.rates, cast.amount
	supportSkill, healSkill := cast.supportSkill, cast.healSkill
	basePower, skillMul, allyDmgAmp := cast.basePower, cast.skillMul, cast.allyDmgAmp

	laterAmp := e.t227ActiveAmpLocked(actor, sk, target)
	laterAmp *= e.b02TargetAmpLocked(actor, sk, target, cast.damageTargets)
	laterAmp *= e.b03TargetAmpLocked(actor, sk, target)
	laterAmp *= l03PerDebuffDamageMultiplier(sk, target)
	laterAmp *= e.l04PerBuffDamageMultiplier(actor)
	laterAmp *= b03L05PerDebuffAmp(sk, target)
	laterAmp *= e.b03W05WeaponAmpLocked(actor, sk, target)
	var rogueFlatBonus int32
	if !healSkill && !supportSkill {
		laterAmp *= e.skillFullDamageAmpLocked(actor, target, sk, amount != 1)
		laterAmp *= heroAuditDuelOutgoingMul(actor, target)
		laterAmp *= heroAuditDuelNonAGVulnMul(target)
		oathIsGroup := amount == -1 || amount > 1
		oathIsSingle := amount == 1
		laterAmp *= oathOffenseDamageMultiplier(actor, target, sk, oathIsSingle, oathIsGroup, e.oathAttackKindLocked(cast.isExtraAction))
		rMul, rFlat := e.rogueDamageAmpLocked(actor, target, sk, cast.isExtraAction, dmgType)
		laterAmp *= rMul
		laterAmp *= e.wbFieldRuleDamageAmpLocked(actor, sk, amount, cast.isExtraAction)
		laterAmp *= e.wbEnrageDamageAmpLocked(actor)
		// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04: bsInfluence=5 (狂暴/极度狂暴) damage amp.
		laterAmp *= holdEngineEnrageDamageAmpLocked(actor)
		laterAmp *= e.arenaFieldRuleDamageAmpLocked(actor, target, sk, amount, cast.isExtraAction)
		rogueFlatBonus = rFlat
	}
	targetMul = skillMul
	if cast.splitActive {
		switch {
		case cast.splitMainOnly || target.Position == cast.targetPos:
			targetMul = sk.RateMain
		default:
			targetMul = sk.RateOut
		}
		if targetMul <= 0 {
			targetMul = skillMul
		}
	}
	critMuls = make([]float64, len(rates))
	for i := range critMuls {
		critMuls[i] = critMul
	}
	targetMul *= T351DamageMultiplierForSkill(sk, target)
	targetMul *= e.b02ShuraTargetMultiplierLocked(actor, sk, target, !healSkill && !supportSkill)
	targetMul *= b02L06TargetDamageMul(sk, target)
	tBasePower := basePower
	if !healSkill && !supportSkill && target.T114PiercedPending {
		tBasePower *= e.arenaFieldRulePiercedAtkMulLocked()
	}
	tTargetMul := targetMul
	if !phase3bImmuneToMaxHPDmgLocked(e, target) && !phase3bS03IgnoresMaxHpBonusDamage(e, target) {
		if bp, mul, ok := targetHPBasePowerWith(actor, target, sk, ctx.segSumEff); ok {
			tBasePower = bp
			tTargetMul = mul
		}
	}
	if bp, mul, ok := b03L04FormPower(actor, sk, ctx.segSumEff); ok {
		tBasePower, tTargetMul = bp, mul
	}
	if sk != nil {
		if bp, mul, ok := b03FeidiTargetPower(actor, target, sk); ok {
			tBasePower, tTargetMul = bp, mul
		}
		if bp, mul, ok := e.skillFullOverridePowerLocked(actor, target, sk, ctx.segSumEff); ok {
			tBasePower, tTargetMul = bp, mul
		}
		perLossApplied := false
		if mul, ok := b02L05TargetLostHPMul(target, sk); ok {
			tTargetMul *= mul
			perLossApplied = true
		}
		if mul, ok := b03L04PerLossMul(target, sk); ok {
			tTargetMul *= mul
			perLossApplied = true
		}
		if !perLossApplied && !healSkill && !supportSkill && !b02TargetLostHPSkills[sk.OverviewID] && sk.OverviewID != 15004301 && sk.OverviewID != 15006403 && sk.OverviewID != 15006404 && sk.OverviewID != 15006603 && sk.OverviewID != 15401401 {
			if mul := t115PerLossForSkill(sk, target); mul > 1.0 {
				tTargetMul *= mul
			}
		}
	}
	if !healSkill && !supportSkill {
		tTargetMul *= b03L06SpeedPctMul(actor, sk)
		tTargetMul *= b03L06SpeedDiffMul(actor, sk, target)
	}
	b02LowHPMul := b02L04LowHpDamageMultiplier(sk, target)
	b3L03Mul := b3L03SelfLostHPMul(actor, sk) * b3L03TargetLostHPMul(target, sk) * b3L03GaugeAmpMul(actor, sk) * b3L03CritExtraDmgMul(sk, dmgType)

	// [CALIBRATED-USER-AUTH-20261208] HOLD-ENG-03 (server half):
	// Skip 0-weight dummy segments (appending 0 instead of clamping to 1) and place the
	// rounding residual on the last positive-weight segment.
	lastPosIdx := -1
	for i, rate := range rates {
		if rate > 0 {
			lastPosIdx = i
		}
	}
	totalF := 0.0
	segValues = make([]int32, 0, len(rates))
	for i, rate := range rates {
		if rate <= 0 {
			segValues = append(segValues, 0)
			continue
		}
		segF := tBasePower * tTargetMul * rate * critMul * mitigation * allyDmgAmp * laterAmp * b02LowHPMul * b3L03Mul
		totalF += segF
		var v int32
		if i == lastPosIdx {
			v = FinalizeMitigatedDamage(totalF, RoundTrunc, false) - reported
			if v < 1 {
				v = 1
			}
		} else {
			v = FinalizeMitigatedDamage(segF, RoundTrunc, true)
		}
		// A single hit and the sum of its segments must both fit int32.
		v = min(v, math.MaxInt32-reported)
		segValues = append(segValues, v)
		reported += v
	}
	if totalF > math.MaxInt32 {
		// Saturate the hit as a whole. Do not let the first segment consume
		// the entire budget when several weights contribute.
		reported, segValues = splitWeightedTotal(math.MaxInt32, rates)
	}
	dmg = reported
	rawDmg = dmg
	if nd := e.exclusiveWeaponExtraDamageLocked(actor, cast.isExtraAction, supportSkill, dmg); nd != dmg {
		scaleHitDamage(&dmg, &reported, &segValues, nd)
	}
	if nd := e.t103ExtraAttackBonusLocked(actor, cast.isExtraAction, supportSkill, dmg); nd != dmg {
		scaleHitDamage(&dmg, &reported, &segValues, nd)
	}
	if cast.supportNextSkillDmgBonus > 0 && !supportSkill && !healSkill {
		scaleHitDamage(&dmg, &reported, &segValues, boundedCombatInt32(math.Round(float64(dmg)*(1.0+cast.supportNextSkillDmgBonus))))
	}
	dmgWeapon = dmg
	if !supportSkill {
		if !phase3bImmuneToMaxHPDmgLocked(e, target) && !phase3bS03IgnoresMaxHpBonusDamage(e, target) {
			if bonus := b03L04HitExtraDamage(actor, target, sk); bonus > 0 {
				scaleHitDamage(&dmg, &reported, &segValues, addHitBonus(dmg, bonus))
			}
			if bonus := l03GrierHitMaxHPDamage(actor, target); bonus > 0 {
				scaleHitDamage(&dmg, &reported, &segValues, addHitBonus(dmg, bonus))
			}
		}
		if bonus := e.wbFieldRuleSelfMaxHPDamageLocked(actor, sk, amount); bonus > 0 {
			scaleHitDamage(&dmg, &reported, &segValues, addHitBonus(dmg, bonus))
		}
		if nd := e.superCatApplyOffenseBonus(actor, target, sk, dmg, amount != 1); nd != dmg {
			scaleHitDamage(&dmg, &reported, &segValues, nd)
		}
		if bonus := e.skillFullAllyFlatBonusDamageLocked(actor, target, sk); bonus > 0 {
			scaleHitDamage(&dmg, &reported, &segValues, addHitBonus(dmg, bonus))
		}
		if rogueFlatBonus > 0 {
			scaleHitDamage(&dmg, &reported, &segValues, addHitBonus(dmg, rogueFlatBonus))
		}
	}
	if dmg < 1 {
		scaleHitDamage(&dmg, &reported, &segValues, 1)
	}
	dmgSuperCat = dmg
	return
}

func (e *CombatEngine) applyCastHitHealLocked(cast *skillFWCastHitCastState, target *CombatFighter, eDef int32, mitigation float64, critMuls []float64, markedHit bool, dmg, reported int32, segValues []int32) (int32, int32, []int32, int32) {
	actor, sk, res, rates := cast.actor, cast.sk, cast.res, cast.rates
	dmgType := int32(5)
	healDoneApplied := false
	if ratioAmount, ok := HealAmountForSkill(actor, target, sk); ok {
		dmg = ratioAmount
		healDoneApplied = true
	}
	if h3Amount, ok := t16H3ApplyMainLocked(actor, target, sk, res); ok {
		dmg = h3Amount
		healDoneApplied = false
	}
	if !healDoneApplied {
		dmg = applyHealDoneModifiers(actor, dmg)
	}
	if _, banned := e.buffStateInfluenceLocked(target, IsBanHealInfluence); banned {
		dmg = 0
	}
	dmg = e.applyHealReceivedModifiersLocked(target, dmg)
	reported, segValues = t179HealSegValues(dmg, rates)
	healing := settleHealing[int64](target.HP, dmg, target.EffectiveMaxHP())
	target.HP = healing.After
	// Stage 2 D2-1: Resume telemetry records effective HP restored across all heal paths;
	// 6018 reported floating text retains the requested amount for client display parity.
	e.ensureDamageTelLocked().RecordHeal(actor, target, int64(healing.effective()))
	damageTrace{
		Engine: e, Source: "heal", Actor: actor, Target: target, Skill: sk,
		DmgType: dmgType, BaseAtk: int64(cast.basePower), SkillMul: cast.skillMul,
		Rates: rates, CritMuls: critMuls, Def: eDef, Mitigation: mitigation,
		requestedHeal: dmg, Marked: markedHit, Heal: true, HpBefore: healing.Before, HpAfter: target.HP,
	}.emit()
	return dmg, reported, segValues, dmgType
}

func (e *CombatEngine) applyCastHitDefensiveMitigationLocked(cast *skillFWCastHitCastState, target *CombatFighter, ts *skillFWCastHitTargetState, dmg, reported int32, segValues []int32, dmgType int32, inv, deflected bool, dodgeInf int32, ignoreDamageReduction bool) (int32, int32, []int32) {
	actor, sk, res := cast.actor, cast.sk, cast.res
	amount, supportSkill := cast.amount, cast.supportSkill

	reduction := e.superCatMaxIncomingDR(target, sk, dmgType == DmgTypeCrit, amount != 1, ignoreDamageReduction, 0.0)
	if dmg > 0 && reduction > 0 && !ignoreDamageReduction {
		scaleHitDamage(&dmg, &reported, &segValues, max(int32(float64(dmg)*(1.0-reduction)), 1))
	}
	if !ignoreDamageReduction {
		if rdr := e.rogueIncomingDRLocked(target, actor); rdr > 0 {
			scaleHitDamage(&dmg, &reported, &segValues, max(int32(float64(dmg)*(1.0-rdr)), 1))
		}
	}
	ts.dmgReduced = dmg
	// 51300003: 自身受到攻击时有概率赋予自身护盾（每 2 回合 1 次）。
	if effMax := target.EffectiveMaxHP(); target.SuperCatBallID == 51300003 && target.SuperCatCD <= 0 && effMax > 0 {
		chance, shieldRatio := config.GetSuperCatManager().Get51300003Shield(target.SuperCatSkillLv)
		if e.rollChanceLocked(target, chance, "supercat:51300003:shield") {
			shieldVal := int32(float64(effMax) * shieldRatio)
			e.applyBuffLocked(target.Side, target.Position, ShieldBuffSpec(buffStateShield, 2, shieldVal, "supercat:51300003:shield"))
			target.SuperCatCD = 2
		}
	}
	if inv {
		ts.invHit = true
		zeroHitDamage(&dmg, &reported, segValues)
	}
	if ts.dodgeHit {
		zeroHitDamage(&dmg, &reported, segValues)
		e.b03L04OnProvenDodgeLocked(target, dodgeInf, res)
		e.skillAllPart04OnGuardianDodgeLocked(target, dodgeInf, res)
	}
	if dmg > 0 && !ignoreDamageReduction && e.targetHasDamageReductionBuff(target) {
		scaleHitDamage(&dmg, &reported, &segValues, ApplyFlatDamageReduction800(dmg, true))
		e.consumeDamageReductionChargeLocked(target)
	}
	if dmg > 0 {
		if pct, ok := e.t84DR84ActiveLocked(target); !ignoreDamageReduction && ok && pct > 0 && pct < 1000 {
			scaleHitDamage(&dmg, &reported, &segValues, max(int32(float64(dmg)*float64(1000-pct)/1000.0), 1))
		}
	}
	if dmg > 0 && !ignoreDamageReduction {
		if mul := e.b03W05DamageTakenMulLocked(target); mul > 0 && mul < 1 {
			scaleHitDamage(&dmg, &reported, &segValues, max(int32(float64(dmg)*mul), 1))
		}
		if nd := e.applyElementDamageReduceLocked(actor, target, dmg); nd != dmg {
			scaleHitDamage(&dmg, &reported, &segValues, nd)
		}
	}
	ts.dmgPostDmgReduce = dmg
	if dmg > 0 && (t227KeepShare(sk) && !h2YuiS1IgnoreShare(e, sk, actor)) {
		dmgBeforeShare := dmg
		dmg = e.resolveMaxAllyShareDamageLocked(target, dmg, res, dmgType)
		if dmg < dmgBeforeShare {
			scaleHitDamage(&dmg, &reported, &segValues, dmg)
		}
	}
	if dmg > 0 {
		singleTarget15980204 := amount == 1
		if !singleTarget15980204 && amount != -1 && amount <= 1 {
			t97LogOnce("f8s-9802-amount:"+itoa32(amount), "[Combat] 15980204 单体判定：设计目标数未可判，隔离为不减免")
		}
		if permille, ok := e.f8sSingleHitReductionPermilleLocked(target, singleTarget15980204); ok {
			scaleHitDamage(&dmg, &reported, &segValues, max(int32(int64(dmg)*int64(10000-permille)/10000), 0))
		}
	}
	if dmg > 0 {
		if delta := e.t299AttackerDmgUpDeltaLocked(target, actor); delta != 0 {
			scaleHitDamage(&dmg, &reported, &segValues, boundedHP(int64(dmg)*(100+int64(delta))/100))
		}
	}
	if dmg > 0 {
		// HERO-P1-09: 在 t299ReductionPctLocked 与受击反应前写入当次命中暴击态，
		// 供 SP 北斗式神融合暴击减伤（t299 取最大池）与 15901018 反射暴击加成消费。
		e.t296LastHitCrit = (dmgType == DmgTypeCrit)
		if pct, _ := e.t299ReductionPctLocked(target, actor, amount != 1); !ignoreDamageReduction && pct > 0 {
			scaleHitDamage(&dmg, &reported, &segValues, max(int32(int64(dmg)*int64(100-pct)/100), 0))
		}
		if nd := e.skillFullIncomingDRWithCritLocked(target, actor, sk, dmg, amount != 1, dmgType == DmgTypeCrit, ignoreDamageReduction); nd != dmg {
			scaleHitDamage(&dmg, &reported, &segValues, nd)
		}
		if nd := e.phase3bDeflectIncomingDRLocked(target, dmg, deflected, ignoreDamageReduction); nd != dmg {
			scaleHitDamage(&dmg, &reported, &segValues, nd)
		}
		if nd := e.phase3bS04DeflectDRLocked(target, dmg, deflected, ignoreDamageReduction); nd != dmg {
			scaleHitDamage(&dmg, &reported, &segValues, nd)
		}
	}
	if dmg > 0 {
		if capped, applied := e.t54CapIncomingHitLocked(target, dmg); applied {
			scaleHitDamage(&dmg, &reported, &segValues, capped)
		}
	}
	if capped, applied := e.b03HutaoCapLocked(target, dmg); applied {
		scaleHitDamage(&dmg, &reported, &segValues, capped)
	}
	if capped, applied := e.heroBatch06ShuraCapLocked(target, dmg); applied {
		scaleHitDamage(&dmg, &reported, &segValues, capped)
	}
	if capped, applied := e.b3L03CapIncomingHitLocked(target, dmg); applied {
		scaleHitDamage(&dmg, &reported, &segValues, capped)
	}
	if dmg > 0 {
		e.t299ClearOnHighDamageLocked(target, dmg)
		ts.landedDamage = true
		if !supportSkill && e.t125LethalNullifyLocked(target, dmg) {
			zeroHitDamage(&dmg, &reported, segValues)
		}
	}
	return dmg, reported, segValues
}

// skillFWCastHitAbsorbShieldLocked 阶段 2：护盾吸收与扣血（含护盾 buff 账本裁剪与致死保护）。
func (e *CombatEngine) skillFWCastHitAbsorbShieldLocked(_ *skillFWLiveCastContext, cast *skillFWCastHitCastState, ts *skillFWCastHitTargetState) {
	if cast.healSkill {
		return
	}
	target := ts.target
	dmg := ts.dmg
	// 护盾吸收：破盾余量进 HP（客户端 CombatActorBase.onHit 同口径），统一经 absorbShieldLocked
	// 裁剪护盾 buff 记账值并输出 [SHIELD] 轨迹。
	ts.shieldAbsorb, dmg = e.absorbShieldLocked(target, dmg, "main_hit")
	cast.absorbedByShield = cast.absorbedByShield || ts.shieldAbsorb > 0
	if dmg > 0 && dmg >= target.HP && !cast.supportSkill && e.skillFullAllyLethalPreventLocked(target, cast.actor, cast.sk, dmg) {
		if target.HP > 1 {
			dmg = target.HP - 1
		} else {
			dmg = 0
		}
	}
	loss := settleDamage(target.HP, dmg)
	ts.hpBefore, target.HP = loss.Before, loss.Unclamped
	// t31 and t35 consume the pre-fatal amount, including overkill but excluding shields.
	if !cast.supportSkill && loss.Before > loss.Unclamped {
		cast.damageDealtTotal += int64(loss.Amount)
		ts.empathyBase = loss.Amount
	}
	ts.dmg = dmg
}

// skillFWCastHitResolveFatalLocked 阶段 3：致命判定（置死、核心破坏、击杀计数、不屈/急救回滚、DeadUnits 收口）。
func (e *CombatEngine) skillFWCastHitResolveFatalLocked(_ *skillFWLiveCastContext, cast *skillFWCastHitCastState, ts *skillFWCastHitTargetState) {
	if cast.healSkill {
		return
	}
	target, res := ts.target, cast.res
	if target.HP <= 0 {
		target.HP = 0
		// t2：只在「存活→死亡」跳变时计数（目标池已滤 IsDead，此守卫防未来复用双算）。
		wasAlive := !target.IsDead
		target.IsDead = true
		// t114 G19：国王与水晶剑族致死先打核心破坏标记（须在 finishDeathLocked
		// 的急救结算之前，否则复活压制来不及生效）。
		e.t114MarkCoreBreakLocked(cast.sk, target)
		lifeBefore := target.Life
		counted := e.registerKillLocked(target, wasAlive)
		// t10：不屈（5004）/ 急救（5002）在死亡置位点消费；急救/不屈复活时回滚击杀与死亡名单。
		stillDead := e.finishDeathLocked(target, wasAlive, counted)
		ts.transformedOnFatal = !stillDead && target.Life != lifeBefore
		if !stillDead {
			for i := len(res.DeadUnits) - 1; i >= 0; i-- {
				if res.DeadUnits[i].Side == target.Side && res.DeadUnits[i].Pos == target.Position {
					res.DeadUnits = append(res.DeadUnits[:i], res.DeadUnits[i+1:]...)
					break
				}
			}
		}
		if target.IsDead {
			cast.directKills++
			dup := false
			for _, d := range res.DeadUnits {
				if d.Side == target.Side && d.Pos == target.Position {
					dup = true
					break
				}
			}
			if !dup {
				res.DeadUnits = append(res.DeadUnits, DeadUnit{Side: target.Side, Pos: target.Position})
			}
			// HERO-P0-01: 15001311..14 密刺幻影敌方死亡推条已由 finishDeathLocked -> t114OnAnyUnitDownLocked
			// 单次结算（+20%/+25%），不再重复调用 applyExclusiveWeaponDeathPushLocked。
		}
	}
}

// skillFWCastHitReactionsLocked 阶段 4：命中反应（宕机解除、共感、偏斜、观察者、后置状态、反伤、遥测与 TargetHit）。
func (e *CombatEngine) skillFWCastHitReactionsLocked(ctx *skillFWLiveCastContext, cast *skillFWCastHitCastState, ts *skillFWCastHitTargetState) {
	actor, sk, res := cast.actor, cast.sk, cast.res
	target := ts.target
	syncExtraTriggered := false
	preObsHp, preObsShield := target.HP, target.Shield
	hitsLenBefore := len(res.TargetHits)
	leadingSentinelsBefore := countLeadingDeadTargetSentinels(res.TargetHits)
	if !cast.healSkill {
		if ts.empathyBase > 0 {
			if !T351KeepsDowntime(actor, sk) && !l03KeepsDowntime(sk) {
				e.removeDowntimeOnDamageLocked(target)
			}
			e.applyEmpathyReflectLocked(res, target, ts.empathyBase)
			e.t226OnHitFamilyLocked(res, target, actor, cast.amount, ts.dmgType, ts.empathyBase)
		}
		if ts.deflected {
			e.t311OnDeflectedLocked(target, actor)
			e.t82OnDeflectedVictimLocked(target, actor)
			e.b03L04OnProvenDodgeLocked(target, 0, res)
			e.skillAllPart04OnGuardianDodgeLocked(target, 0, res)
			e.b3L03OnDeflectedCritStackLocked(actor)
			e.wbFieldRuleOnDeflectedLocked(target)
			cast.deflectedTargets[target] = true
			dupDeflect := false
			for _, d := range res.DeflectedUnits {
				if d.Side == target.Side && d.Pos == target.Position {
					dupDeflect = true
					break
				}
			}
			if !dupDeflect {
				res.DeflectedUnits = append(res.DeflectedUnits, DeadUnit{Side: target.Side, Pos: target.Position})
			}
		}
		if ts.dodgeHit {
			cast.dodgedTargets[target] = true
		}
		preObsHp, preObsShield = target.HP, target.Shield
		extraLenBefore := len(e.pendingExtraStages)
		e.skillFWHitObserversLocked(ctx, skillFWHitObserverFacts{Actor: actor, Target: target, Skill: sk, Res: res, CastCrit: cast.castCrit,
			HPBefore: ts.hpBefore, DmgType: ts.dmgType, Damage: ts.dmg, Landed: ts.landedDamage, Dodged: ts.dodgeHit, Deflected: ts.deflected, Pierced: ts.eDef < ts.eDefBase,
			DesignTargetAmount: cast.amount, ConditionalCounterAllowed: ctx.conditionalCounterAllowed,
			SupportSkill: cast.supportSkill, HealSkill: cast.healSkill})
		syncExtraTriggered = len(e.pendingExtraStages) > extraLenBefore
		if !ts.dodgeHit {
			stHA := e.heroAuditStateLocked()
			prevDefl := stHA.lastHitDeflected
			stHA.lastHitDeflected = ts.deflected
			e.skillFullPostHitLocked(actor, target, sk, ts.dmg, ts.dmgType == 3, res)
			stHA.lastHitDeflected = prevDefl
			e.superCatAfterHitTargetLocked(actor, target, sk, ts.dmgType == 3, cast.amount != 1, cast.isExtraAction)
			// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04: bsInfluence=20103 (250606010..16) carrier post-hit.
			e.holdEngineApplyCatBall20103PostHitLocked(actor, target)
			if e.executingCounter && !ts.deflected && ts.landedDamage {
				e.wbFieldRuleOnCounterHitLocked(actor, target)
			}
		}
	}
	// t13 反伤/反射结算
	if !cast.supportSkill && ts.dmg > 0 && actor != nil && target != nil {
		if reflectPermille, maxHPCapPermille, ok := e.targetReflectionSpecLocked(target); ok && reflectPermille > 0 {
			reflectDmg := int32(float64(ts.dmg) * float64(reflectPermille) / 1000.0)
			if maxHPCapPermille > 0 {
				capDmg := int32(int64(target.EffectiveMaxHP()) * int64(maxHPCapPermille) / 1000)
				if capDmg < 0 {
					capDmg = 0
				}
				if reflectDmg > capDmg {
					reflectDmg = capDmg
				}
			}
			ts.reflectAmt = e.t226LandReflectLocked(res, target, actor, reflectDmg)
		}
	}
	hpAfter, shieldAfter := target.HP, preObsShield
	if syncExtraTriggered {
		hpAfter = preObsHp
	}
	// 受击后的观察者/后置路径（如受击补盾、后置驱散、附加伤扣盾）可能改变 target.Shield，
	// 而 TargetHit.FinalShield 固定为受击瞬间快照 preObsShield；在非致死变身且未触发同步追加
	// 舞台时，兜底保证 stage.postbe 末尾存在与当前 target.Shield 一致的伪效果 -1。
	if !ts.transformedOnFatal && !syncExtraTriggered && target.Shield != shieldAfter {
		e.queueStageShieldSyncFallbackLocked(target)
	}
	// t24 F3 语义对齐：supportSkill 不写 RecordDamage。
	if !cast.supportSkill {
		e.ensureDamageTelLocked().RecordDamage(actor, target, creditedHit(ts.shieldAbsorb, ts.hpBefore, ts.dmg))
		e.ensureDamageTelLocked().UpdateDead(target, target.IsDead)
		damageTrace{
			Engine: e, Source: "skill", Actor: actor, Target: target, Skill: sk,
			DmgType:        ts.dmgType,
			BaseAtk:        int64(cast.basePower),
			SkillMul:       ts.tTargetMul,
			Rates:          cast.rates,
			CritMuls:       ts.critMuls,
			SegVals:        ts.segValues,
			Def:            ts.eDef,
			Mitigation:     ts.mitigation,
			Marked:         ts.markedHit,
			Raw:            ts.rawDmg,
			AfterWeapon:    ts.dmgWeapon,
			AfterSuperCat:  ts.dmgSuperCat,
			AfterReduce:    ts.dmgReduced,
			AfterDmgReduce: ts.dmgPostDmgReduce,
			Invincible:     ts.invHit,
			Dodged:         ts.dodgeHit,
			ShieldAbsorb:   ts.shieldAbsorb,
			HpBefore:       ts.hpBefore,
			HpAfter:        hpAfter,
			Reflected:      ts.reflectAmt,
		}.emit()
	}
	if ts.landedDamage {
		e.applyVeraTauntActionBarLocked(target, actor)
	}
	if !cast.healSkill && !cast.supportSkill {
		e.rogueOnHitTakenWithDetailsLocked(target, actor, ts.dmg, ts.shieldAbsorb, cast.amount != 1, ts.dmgType == DmgTypeCrit, ts.dodgeHit, ts.deflected, res)
	}
	mainTarget := cast.amount == 1 || target.Position == cast.targetPos
	finalHp, finalShield := hpAfter, shieldAfter
	if ts.transformedOnFatal {
		finalHp, finalShield = 0, 0
	}
	dmgHit := TargetHit{
		PosIndex:    target.Position,
		DmgType:     ts.dmgType,
		DamageValue: ts.reported,
		FinalHp:     finalHp,
		FinalShield: finalShield,
		SegCount:    cast.segCount,
		SegValues:   ts.segValues,
		MainTarget:  mainTarget,
		Side:        target.Side,
		IsDead:      target.IsDead,
		Dodged:      ts.dodgeHit,
	}
	// B22 + R2：受击观察者（如暗区 8F 15902005 t249OnHitHealLocked）可能在 skillFWHitObserversLocked 内
	// 向 res.TargetHits 追加后置治疗/反击命中；必须把主伤害 TargetHit 插入在观察者追加条目之前，
	// 保持时间序 [damage(preObsHp), heal(healedHp)]，确保 dedupeStageTargetlist 生成的 Postbe 51999998
	// 携带治疗后 FinalHp 而非被倒序伤害覆盖成治疗前 HP。
	// 同时兼容 enemyCatballChaseGuardPostHit 在头部前置的死目标哨兵（PosIndex==0 && MainTarget && DamageValue==0 && SegCount==0）：
	// 按新增头部哨兵数偏移插入点，严禁把哨兵挤离索引 0。
	insertIdx := hitsLenBefore
	if prepended := countLeadingDeadTargetSentinels(res.TargetHits) - leadingSentinelsBefore; prepended > 0 {
		insertIdx += prepended
	}
	for insertIdx < len(res.TargetHits) && isDeadTargetSentinelHit(res.TargetHits[insertIdx]) {
		insertIdx++
	}
	if insertIdx < len(res.TargetHits) {
		res.TargetHits = append(res.TargetHits, TargetHit{})
		copy(res.TargetHits[insertIdx+1:], res.TargetHits[insertIdx:])
		res.TargetHits[insertIdx] = dmgHit
	} else {
		res.TargetHits = append(res.TargetHits, dmgHit)
	}
	// 半血剧情触发器
	e.checkStoryTrigger(target)
}

func isDeadTargetSentinelHit(h TargetHit) bool {
	return h.PosIndex == 0 && h.MainTarget && h.DamageValue == 0 && h.SegCount == 0
}

func countLeadingDeadTargetSentinels(hits []TargetHit) int {
	n := 0
	for n < len(hits) && isDeadTargetSentinelHit(hits[n]) {
		n++
	}
	return n
}

// queueStageShieldSyncFallbackLocked 兜底确保 stage.postbe 末尾存在与 target.Shield
// 一致的伪效果 -1，供客户端在 StageEnd 收敛；若该目标最后一条 -1 已一致则不重复入队。
func (e *CombatEngine) queueStageShieldSyncFallbackLocked(target *CombatFighter) {
	if e == nil || target == nil {
		return
	}
	side := string(target.Side)
	want := float32(target.Shield)
	for i := len(e.stagePostEffects) - 1; i >= 0; i-- {
		w := e.stagePostEffects[i]
		if w.Side == side && w.Pos == target.Position && w.EffectID == PseudoBuffEffectShield {
			if w.Param1 == want {
				return
			}
			break
		}
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     side,
		Pos:      target.Position,
		EffectID: PseudoBuffEffectShield,
		Param1:   want,
	})
}

// hasOffensiveHit reports whether the post-hit non-damage clauses are eligible:
// non-heal, non-support casts that either dealt positive HP damage or had the hit
// absorbed by a shield.
func hasOffensiveHit(total int64, absorbed, heal, support bool) bool {
	return !heal && !support && (total > 0 || absorbed)
}

// skillFWCastResourceLocked 是「伤害派生收益」阶段。
func (e *CombatEngine) skillFWCastResourceLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	targets, healSkill, supportSkill := ctx.targets, ctx.healSkill, ctx.supportSkill
	damageDealtTotal, directKills := ctx.damageDealtTotal, ctx.directKills
	// t31：伤害型技能的文案 by_damage 回血（如 15002101「为自身恢复造成伤害量 30% 的生命值」）。
	// 只在「伤害技能 + 文案给出无条件规则 + 本次有实际伤害」时生效，每次施放结算一次。
	// t16(H3)：heal 分支的收尾支（>50% 时为全体己方额外恢复）。放在伤害/治疗目标循环之后、
	// 段后 buff 快照之前，与 t31 by_damage 回血同一位置；mark 门保证只对命中合同的施放生效。
	e.t16H3AllAlliesLocked(actor, sk, res)

	// 命中护盾保留与伤害量无关的效果。奈莎的按伤害回血仍先于通用规则。
	if sk != nil && hasOffensiveHit(damageDealtTotal, ctx.absorbedByShield, healSkill, supportSkill) {
		if damageDealtTotal > 0 {
			e.heroBatch06NashaS1Locked(actor, sk, damageDealtTotal, res)
		}
		e.applyTextHitHealLocked(actor, sk, damageDealtTotal, directKills, res, ctx.absorbedByShield)
		// B03-G06（lane06）伤害后的原证子句（同一位置：伤害循环之后、段后 buff 快照之前）：
		//   15008503/504「为我方全体目标恢复 N% 受治疗目标最大生命值的血量」；
		//   15009402/404「目标生命值一半以上 ⇒〈防御力下降〉；一半以下 ⇒ 击退行动条」；
		//   15009401「有 N% 的概率解除目标 K 个增益状态」；
		//   15008601「有 N% 的概率，为随机 1 名带减益的己方目标清除 K 个减益状态」。
		//   四条与通用 t31 回血 / t113 击退 / control_dispel 驱散互不命中（见 hero_batch03_lane06.go）。
		e.b03L06AllyWideHealLocked(actor, sk, res)
		e.b03L06AngelicaS2ConditionalLocked(actor, sk, res)
		e.b03L06AngelicaS1DispelLocked(actor, sk, targets)
		e.b03L06KomachiS1CleanseLocked(actor, sk)
	}
	// b02 lane05：15003701「当目标处于〈速度下降〉状态时，延长自身增益状态 1 回合」。
	// 位置与 t31 by_damage 回血同段（伤害循环之后、段后 buff 快照之前），本技能不改任何他人状态。
	e.b02L05HayateS1ExtendLocked(actor, sk, res)

	e.heroB04ApplyDamageShieldLocked(actor, sk, damageDealtTotal, res)
	// #119-22(a): 茉汀莉安觉醒专武 S2 15402412..14 原文「为自身恢复 25% 自身攻击力的生命值，
	// 赋予自身〈攻击力上升〉状态」：恢复必须排在 ApplyStep 施加〈攻击力上升〉之前，
	// 否则按攻升后的 150% ATK 计算会多回 50%（part04S042412Rule 尾部有 part04ResHasHealFor 防重）。
	if sk != nil && (sk.OverviewID == 15402412 || sk.OverviewID == 15402413 || sk.OverviewID == 15402414) &&
		actor != nil && !actor.IsDead && !part04ResHasHealFor(res, actor) {
		if raw := int32(float64(actor.EffectiveAtk()) * 0.25); raw > 0 {
			skillFullHealFighterLocked(e, actor, actor, raw, res)
		}
	}
	e.wbFieldRulePostAttackResourceLocked(ctx)
	return nil
}

func (e *CombatEngine) resolveMaxAllyShareDamageLocked(target *CombatFighter, dmg int32, res *SkillExecutionResult, dmgType int32) int32 {
	if e == nil || target == nil || dmg <= 0 {
		return dmg
	}
	guardRate := e.guardShareCandidateRateLocked(target)
	var t103Holder *CombatFighter
	t103Pct := 0.0
	for _, holder := range e.t103AlliesLocked(target) {
		if pct, ok := e.t182SharePctWithEngineLocked(holder, target); ok && pct > t103Pct {
			t103Pct = pct
			t103Holder = holder
		}
	}
	t103Rate := t103Pct / 100.0
	_, scRate := e.superCatMaxShareCandidateLocked(target)
	if guardRate <= 0 && t103Rate <= 0 && scRate <= 0 {
		return dmg
	}
	if guardRate >= t103Rate && guardRate >= scRate {
		return e.guardShareDamageLocked(target, dmg)
	}
	if t103Rate >= scRate && t103Holder != nil {
		share := int32(float64(dmg) * t103Pct / 100.0)
		if share <= 0 {
			return dmg
		}
		if share > dmg {
			share = dmg
		}
		e.t85ApplyProtectorDamageWithEchoLocked(t103Holder, share, res, dmgType, 0)
		dmg -= share
		if dmg < 0 {
			dmg = 0
		}
		return dmg
	}
	return e.superCatAllyShareLocked(target, dmg)
}

// skillFWCastApplyLocked 是「状态与BUFF落点」阶段。
func (e *CombatEngine) skillFWCastApplyLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	// 192「仅造成伤害」：整段 ApplyStep 是 192 自身状态/载荷漏斗，直接跳过；
	// 不清 Desc2、不碰 config 按 ID 回读（状态根本不进施加入口）。受击者反应在
	// HitStep/observer，不在此处，故完全保留。
	if e.damageOnlyCast {
		return nil
	}
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	targets, casts, explicitCasts, isExtraAction := ctx.targets, ctx.casts, ctx.explicitCasts, ctx.isExtraAction
	castTargets, deflectedTargets, dodgedTargets := ctx.castTargets, ctx.deflectedTargets, ctx.dodgedTargets
	// t24/B13 ①：段内 buff 落点 = 本技能实际施放对象（castTargets，与 heal/
	// recipients 同源），不再用 boxType!=1 二次判定阵营。
	e.applyStageCastsLocked(casts, castTargets, actor, explicitCasts)

	// t6 + t36 + Phase1B P1-5：偏斜目标与必闪目标（5052/5054）均从攻击效果落点中剔除。
	effTargets := targets
	if len(deflectedTargets) > 0 || len(dodgedTargets) > 0 {
		effTargets = make([]*CombatFighter, 0, len(targets))
		// t216：15015612 族原文「有 N% 的概率**忽视偏斜情况**对目标造成〈眩晕〉」，
		// 仅豁免偏斜，不豁免必定闪避。
		exempt := t216MeiDeflectExempt(sk)
		for _, tgt := range targets {
			if tgt == nil {
				continue
			}
			if dodgedTargets[tgt] {
				continue
			}
			if deflectedTargets[tgt] && !exempt {
				continue
			}
			effTargets = append(effTargets, tgt)
		}
	}
	l03StunLanded := false
	allTargetsEvaded := len(effTargets) == 0 && (len(deflectedTargets) > 0 || len(dodgedTargets) > 0)
	if len(effTargets) > 0 || (len(deflectedTargets) == 0 && len(dodgedTargets) == 0) {
		// HOOK_B02（组02 t14）：修罗 S2 施放单点能量（增益落子走下面通用链，此处只加能量，防双落子）。
		e.b02ShuraS2CastEnergyLocked(actor, sk)
		hasLivingEffTarget := false
		for _, t := range effTargets {
			if t != nil && !t.IsDead {
				hasLivingEffTarget = true
				break
			}
		}
		if !(len(effTargets) > 0 && !hasLivingEffTarget && sk != nil && sk.BoxType == 1 && !heroBatch06PassiveSelfOnly(sk.OverviewID)) {
			e.applySkillPassivesLocked(actor, sk, effTargets)
		}
		// B03-G05（t21）：15007512+「缩短目标增益状态持续时间 N 回合后，赋予目标〈眩晕〉…」——
		// 原文语序是"先缩短、后落状态"，因此在本技能的状态落子之前逐目标缩短（只动增益）；
		// 偏斜目标已被 effTargets 剔除（与"偏斜不吃效果"一致）。
		e.b03W05ShortenTargetGainsLocked(sk, effTargets)
		// B03-G05（t21）：15007514「并延长目标全部技能冷却时间 1 回合」——复用 t113 的真实 CD 延长通道
		// （解析器不成立时本函数兜底，两条路径互斥）。
		e.b03W05ExtendTargetCDLocked(sk, effTargets, res)
		// HERO-P1-07: SP 小孔雀 S3（15018503/05/07/08）在伤害与 100% 吸血团疗之后、技能干扰之前驱散命中敌方 2 增益（偏斜/闪避目标已从 effTargets 剔除）。
		e.heroAuditPavlisPreApplyDispelLocked(actor, sk, effTargets)
		if !(isExtraAction && sk != nil && (sk.OverviewID == h05ClariceS3 || b03L04OwnsEndowSelfBuffPayload(sk))) {
			// HERO-P1-22 (I18nData_Xls_1.lua:3503-3508): 沙耶香觉醒 S1（15401504）自身处于增益状态时，
			// 本次 S1 过程自身状态命中 +50% (+500‰)。
			stHA := e.heroAuditStateLocked()
			prevSayakaAcc := stHA.sayaka15401504AccOn
			stHA.sayaka15401504AccOn = sk != nil && sk.OverviewID == 15401504 && t216HasBuffState(actor)
			if n := e.applyActiveSkillBuffsWithHitsLocked(actor, sk, effTargets, res); n > 0 {
				l03StunLanded = l03HasStunOnlyPayload(sk.OverviewID, sk.SkillLevel)
			}
			stHA.sayaka15401504AccOn = prevSayakaAcc
			// 地底恶龙（15014301/11..14 及 S3 被动引爆）：须在 S1 施加自身〈烧伤〉之后、
			// Slot 8 触发 15014302「灼心复燃」追击之前引爆，避免回溯引爆追击刚挂上的烧伤。
			e.part02KarumiaPreReactionDetonateLocked(actor, sk, effTargets, res)
		}
	} else if allTargetsEvaded {
		// All enemy targets dodged/deflected: skip enemy target buffs/dispels (and target fallback),
		// but still apply cast-time self-directed cleanses/buffs.
		if !(isExtraAction && sk != nil && (sk.OverviewID == h05ClariceS3 || b03L04OwnsEndowSelfBuffPayload(sk))) {
			e.applyActiveSkillBuffsWithHitsExLocked(actor, sk, nil, res, true)
		}
	}

	// A-06: Arena Weather 40 post-attack gauge & Weather 60/100 turn-end settlement
	// (placed after ApplyStep so Weather 40 observes debuffs applied by this attack, and
	// before refreshStagePostStatesLocked so Weather 60's 3rd-turn evasion buff enters postbs).
	e.arenaFieldRulePostActionLocked(ctx)

	// 段后的 buff 状态（buffisnew=true，客户端据此重播新图标）。
	// 同时登记本次 postbs 已首播的施加事件，供同包 roundendbs 去重。
	e.refreshStagePostStatesLocked()
	ctx.l03StunLanded = l03StunLanded
	return nil
}
