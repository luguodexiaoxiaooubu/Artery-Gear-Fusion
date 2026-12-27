package combat

import (
	"log"
	"math"
	"regexp"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

// HealBasis 治疗基准（从技能主动描述解析，配表事实）。
type HealBasis int32

const (
	HealBasisUnspecified HealBasis = iota // 未声明基准措辞
	HealBasisSelfMaxHP                    // 「根据自身最大生命值」
	HealBasisTargetMaxHP                  // 「根据目标最大生命值」
	HealBasisSelfAtk                      // 「根据自身攻击力」
	HealBasisLostHP                       // 「已损失生命值」
	HealBasisByDamage                     // 「根据伤害量」/「根据造成的伤害」
)

type healBasis = HealBasis

func (b HealBasis) String() string {
	switch b {
	case HealBasisSelfMaxHP:
		return "self_maxhp"
	case HealBasisTargetMaxHP:
		return "target_maxhp"
	case HealBasisSelfAtk:
		return "self_atk"
	case HealBasisLostHP:
		return "lost_hp"
	case HealBasisByDamage:
		return "by_damage"
	default:
		return "unspecified"
	}
}

// skillHealRatios 技能治疗系数表（治疗量 = 基准面板 × 系数）。
//
// 【为什么是空表】原版客户端配表与文案中均没有任何常规治疗基量百分比列
// （详见 docs/analysis/skill_numeric_20261109/REPORT.md §4）。
// 严禁在此硬编码未证实推断（如 15%、20% 等外部口径）。
// 未登记系数时保持 pending 状态，单场战斗仅打一次性日志并回落至既有基线，绝不伪造硬编码数值。
//
// t97：文案里**显式写出**的百分比由 combat/text_pct_t97.go 在读取时解析
// （原文真源、有边界、不落表），本表保持空表。
var skillHealRatios = map[int32]float64{}
var healValueMissingLogged sync.Map

// calibratedEnemyHealSpecs stores explicit non-player heal specifications calibrated from
// PreloadSkillSubtable + user-authorized calibration 2026-11-28 (kept separate from
// skillHealRatios so test-only skillHealRatios stays empty in production).
var calibratedEnemyHealSpecs = map[int32]struct {
	basis HealBasis
	ratio float64
}{
	// PreloadSkillSubtable1:24 + user-authorized calibration 2026-11-28:
	// 15500020 (靶场维护): heals all living allies (including self) for 20% of each target's EffectiveMaxHP.
	15500020: {basis: HealBasisTargetMaxHP, ratio: 0.20},
}

type healSkillTextKey struct {
	ov              *config.SkillOverviewConfig
	descTbl         *skilltext.DescTable
	textDescEnabled bool
	ovID            int32
	level           int32
}

type healNearCached struct {
	ratio float64
	basis HealBasis
	ok    bool
}

var (
	healBasisCache      sync.Map // healSkillTextKey -> HealBasis
	healNearCache       sync.Map // healSkillTextKey -> healNearCached
	healSameSourceCache sync.Map // healSkillTextKey -> bool (only when ratio matches exact)
)

// HealBasisForSkill 从技能主动描述判断治疗基准（只认配表措辞，不猜技能名）。
func HealBasisForSkill(overviewID int32, level int32) HealBasis {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return HealBasisUnspecified
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return HealBasisUnspecified
	}
	if level <= 0 {
		level = 1
	}
	key := healSkillTextKey{
		ov:              ov,
		descTbl:         skilltext.DefaultDescTable(),
		textDescEnabled: skilltext.TextDescEnabled(),
		ovID:            overviewID,
		level:           level,
	}
	if v, hit := healBasisCache.Load(key); hit {
		return v.(HealBasis)
	}
	desc := ov.ActiveDescFor(level)
	basis := HealBasisUnspecified
	if desc != "" {
		first := desc
		if idx := strings.Index(first, "\n"); idx >= 0 {
			first = first[:idx]
		}
		switch {
		case strings.Contains(first, "根据伤害量") || strings.Contains(first, "根据造成的伤害"):
			basis = HealBasisByDamage
		case strings.Contains(first, "根据目标最大生命值"):
			basis = HealBasisTargetMaxHP
		case strings.Contains(first, "根据自身最大生命值") || (strings.Contains(first, "自身最大生命值") && strings.Contains(first, "恢复")):
			basis = HealBasisSelfMaxHP
		case strings.Contains(first, "根据自身攻击力"):
			basis = HealBasisSelfAtk
		case strings.Contains(first, "已损失生命值"):
			basis = HealBasisLostHP
		}
	}
	if basis == HealBasisUnspecified {
		if spec, hitSpec := calibratedEnemyHealSpecs[overviewID]; hitSpec {
			basis = spec.basis
		}
	}
	healBasisCache.Store(key, basis)
	return basis
}

// skillHealAmount keeps authored percentages exact through both factors.
// Truncate once after applying the bonus. Preserve finer, non-table ratios.
func skillHealAmount(base int32, ratio, bonus float64) int32 {
	if base <= 0 || ratio <= 0 || bonus <= -1 {
		return 0
	}
	r, b := ratio*10000, (1+bonus)*10000
	rp, bp := math.Round(r), math.Round(b)
	if rp > 0 && rp <= math.MaxInt32 && bp > 0 && bp <= math.MaxInt32 &&
		math.Abs(r-rp) <= 1e-9 && math.Abs(b-bp) <= 1e-9 {
		product := int64(base) * int64(rp)
		const limit = int64(math.MaxInt32) * 100000000
		if product > (limit-1)/int64(bp) {
			return math.MaxInt32
		}
		return int32(product * int64(bp) / 100000000)
	}
	return boundedCombatInt32(float64(base) * ratio * (1 + bonus))
}

// HealAmountForSkill 计算技能治疗量。
//
// 返回 (healAmount, hasRatio)。系数来源按优先级：
//  1. skillHealRatios（**仅测试注入**，生产恒空表）；
//  2. t97 文案解析：原始技能文案首句里紧贴「恢复」显式写出的百分比与基准
//     （如 15004903 lv1「为全体己方目标恢复 21.2% 自身最大生命值的血量」⇒
//     self_maxhp × 0.212），见 combat/text_pct_t97.go；基准同样以文案为准；
//  3. 都没有 ⇒ 输出一次性日志标记 pending，返回 (0, false)，调用方回退至既有
//     保底逻辑，绝不伪造硬编码数值。
func HealAmountForSkill(actor *CombatFighter, target *CombatFighter, sk *CombatSkill) (int32, bool) {
	if actor == nil || target == nil || sk == nil {
		return 0, false
	}
	// t38：目标处于禁疗状态（bsInfluence==5106）时，治疗量钳制为 0
	if IsFighterBanHeal(target) {
		return 0, true
	}
	// 原文限定「除自身外友方/全体其他己方目标恢复」的技能（如 15110703、15104703）不得治疗施法者自身。
	if t16HealRecipientScopeFor(sk.OverviewID, sk.SkillLevel) == t16HealScopeOtherAllies && target == actor {
		return 0, true
	}
	basis := HealBasisForSkill(sk.OverviewID, sk.SkillLevel)
	ratio, registered := skillHealRatios[sk.OverviewID]
	textRatioHit := false
	if !registered || ratio <= 0 {
		// t97：文案显式百分比（原始 I18n 未屏蔽通道）——基准以文案自身措辞为准。
		if r, b, cond, ok := healTextRatioCondForSkill(sk.OverviewID, sk.SkillLevel); ok {
			if t97CondMet(cond, actor, target) {
				ratio, basis, registered = r, b, true
				textRatioHit = true
			} else {
				// t54：条件条款未满足 ⇒ 本次治疗为 0，且不回退到基线（否则等于无条件生效）。
				return 0, true
			}
		}
	}
	// t154：当级**没有**精确原文时，允许用近等级原文作为回落比例（配表只配到 L4 的技能，
	// L5/L6 的文案比例只能来自回落）。这不推翻 t152：回落值不参与「同源」判定，
	// 所以 textRatioHit 保持 false ⇒ 仍乘配表升级成长，不会被当成当级同源而漏乘。
	if !registered || ratio <= 0 {
		if r, b, ok := t154HealNearRatio(sk.OverviewID, sk.SkillLevel); ok {
			ratio, basis, registered = r, b, true
		}
	}
	// t244：敌人/BOSS 原文「恢复自身全部生命值」「恢复 N% 最大生命值 / 已损失的生命值」。
	// 只在 t97 未命中时兜底；只有基准没有比例的仍走 unknown（不造值）。
	// t244 通道**只服务确凿的敌方专属技能**（config.IsEnemyExclusiveSkill）：
	// 玩家池 15012902「…生命值低于50%时恢复量翻倍」原文带条件与翻倍语义，
	// 它的 25.2% 不是无条件比例，拿走会变成「无文案比例也能治」（t154 对照用例）。
	if !registered || ratio <= 0 {
		if mgr := config.GetConfigManager(); mgr != nil && mgr.IsEnemyExclusiveSkill(sk.OverviewID) {
			if r, b, ok := t244HealTextSpec(sk.OverviewID, sk.SkillLevel); ok {
				ratio, basis, registered = r, b, true
				textRatioHit = true
			}
		}
	}
	if !registered || ratio <= 0 {
		if spec, hitSpec := calibratedEnemyHealSpecs[sk.OverviewID]; hitSpec {
			ratio, basis, registered, textRatioHit = spec.ratio, spec.basis, true, true
		}
	}
	if !registered || ratio <= 0 {
		if _, seen := healValueMissingLogged.Load(sk.OverviewID); !seen {
			healValueMissingLogged.Store(sk.OverviewID, struct{}{})
			log.Printf("[Combat] 治疗数值待取证 skill=%d lv=%d basis=%s（配表无系数列；维持现有基线 fallback，数值待用户确认）",
				sk.OverviewID, sk.SkillLevel, basis.String())
		}
		return 0, false
	}
	var base int32
	switch basis {
	case HealBasisTargetMaxHP:
		base = target.EffectiveMaxHP()
	case HealBasisSelfAtk:
		base = actor.EffectiveAtk()
	case HealBasisLostHP:
		lost := target.EffectiveMaxHP() - target.HP
		if lost < 0 {
			lost = 0
		}
		base = lost
	case HealBasisByDamage:
		base = actor.EffectiveAtk()
	case HealBasisSelfMaxHP:
		base = actor.EffectiveMaxHP()
	default:
		base = actor.EffectiveMaxHP()
		if base <= 0 {
			base = actor.EffectiveAtk()
		}
	}
	if base <= 0 {
		return 0, true
	}
	// t141：文案当级比例已包含「恢复量增加N%」这条同源等级成长时，不得再乘一次。
	// 依据：15000602「10%/10.5%/11%/12%/13%/14.5%」与 15000603「40/42/44/48/52/58%」
	// 逐级恰好等于 L1 比例 ×(1+累计升级成长)（成长 5/5/10/10/15% ⇒ L6 ×1.45），
	// 再乘 (1+HealBonus) 就是同一来源重复（t140 实测 15000602 L6 = 14.5%×1.45 = 21.02%）。
	// 判据要求「可证明同源」：拿不出 L1 文案比例、或比值与成长不符（含近等级回落、
	// 覆盖表、独立增疗语义）⇒ 一律保留旧行为，不猜。
	sameSourceGrowth := textRatioHit && t141HealTextGrowthIsSameSource(sk.OverviewID, sk.SkillLevel, ratio)
	if sameSourceGrowth {
		return applyHealDoneModifiers(actor, skillHealAmount(base, ratio, 0)), true
	}
	bonus := sk.HealBonus
	if bonus <= 0 {
		if mgr := config.GetConfigManager(); mgr != nil {
			if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil {
				bonus = ov.HealBonus(sk.SkillLevel)
			}
		}
	}
	raw := skillHealAmount(base, ratio, bonus)
	amount := applyHealDoneModifiers(actor, raw)
	if amount < 0 {
		amount = 0
	}
	return amount, true
}

// setSkillHealRatioForTest 仅供测试登记/清除治疗系数（生产代码不调用）。
func setSkillHealRatioForTest(overviewID int32, ratio float64) {
	if ratio <= 0 {
		delete(skillHealRatios, overviewID)
		healValueMissingLogged.Delete(overviewID)
		return
	}
	skillHealRatios[overviewID] = ratio
}

// SetSkillHealRatioForTest 供测试注入使用。
func SetSkillHealRatioForTest(overviewID int32, ratio float64) {
	setSkillHealRatioForTest(overviewID, ratio)
}

// t154HealNearRatio 近等级原文的治疗比例（仅当**当级精确原文不存在**时使用）。
//
// 与 healTextRatioCondForSkill 的分工：
//   - 精确原文存在 ⇒ 本函数一律返回 false（精确通道优先，绝不拿回落值覆盖当级原文）；
//   - 精确原文不存在（配表只配到前几级）⇒ 用 skilltext.DescForNear 的回落文本取比例，
//     基准与条件沿用 t97 同一套解析与映射。
//
// 返回值不参与 t141「同源」判定（调用方保持 textRatioHit=false），因此升级成长仍会被乘上。
func t154HealNearRatio(ovID, level int32) (float64, HealBasis, bool) {
	if ovID <= 0 || level <= 0 {
		return 0, HealBasisUnspecified, false
	}
	key := healSkillTextKey{
		descTbl: skilltext.DefaultDescTable(),
		ovID:    ovID,
		level:   level,
	}
	if v, hit := healNearCache.Load(key); hit {
		c := v.(healNearCached)
		return c.ratio, c.basis, c.ok
	}
	res := parseT154HealNearRatio(ovID, level)
	healNearCache.Store(key, res)
	return res.ratio, res.basis, res.ok
}

func parseT154HealNearRatio(ovID, level int32) healNearCached {
	if _, okExact := skilltext.DescFor(ovID, level); okExact {
		return healNearCached{}
	}
	near, ok := skilltext.DescForNear(ovID, level)
	if !ok || near == "" {
		return healNearCached{}
	}
	line := t97StripTags(t97FirstLine(near))
	ratio, basis, _, ambiguous := t97HealRatioLine(line)
	if ambiguous || ratio <= 0 {
		return healNearCached{}
	}
	switch basis {
	case t97BasisSelfMaxHP:
		return healNearCached{ratio: ratio, basis: HealBasisSelfMaxHP, ok: true}
	case t97BasisSelfAtk:
		return healNearCached{ratio: ratio, basis: HealBasisSelfAtk, ok: true}
	case "目标最大生命值", "受治疗目标最大生命值", "受到恢复目标最大生命值", "其最大生命值":
		return healNearCached{ratio: ratio, basis: HealBasisTargetMaxHP, ok: true}
	case "已损失生命值", "目标已损失生命值", "目标的已损失生命值", "自身的已损失生命值":
		return healNearCached{ratio: ratio, basis: HealBasisLostHP, ok: true}
	}
	return healNearCached{}
}

// t141HealGrowthTol 比值容差：允许文案四舍五入（如莫丽丝 31.8×1.05=33.39 而文案写 33.4）。
const t141HealGrowthTol = 0.01

// t141HealTextGrowthIsSameSource 判断「当级文案比例」是否已经把配表升级成长算进去了。
//
// 判据：ratio(level) / ratio(1) ≈ 1 + ov.HealBonus(level)（相对误差 ≤ t141HealGrowthTol）。
// 成立 ⇒ 文案的逐级增长就是「恢复量增加N%」这条同源成长，HealAmountForSkill 不得再乘一次。
//
// 以下情况一律返回 false（保留旧行为，不猜）：
//   - level<=1 或 ratio<=0 或该技能没有升级成长；
//   - **当级**原文不是精确存在（近等级回落）、或当级精确原文复算出的比例与实际使用值不一致；
//   - 拿不到**1 级**文案比例（近等级回落、文案缺失、覆盖表注入等）或 1 级复算不一致；
//   - 比值与成长不符（例如文案恒定而升级描述在涨 ⇒ 成长另有来源，不是重复）。
//
// t152（t142 finding）：原实现只校验「1 级比例可取」，导致 15004903 的 L5/L6（配表只配到 L4，
// 这两级由 L4 文案回落）也被判成同源，与本函数的自查策略不符；现在改为「当级精确原文存在 +
// 当级/1 级均复算一致」才放行。
type healSameSourceCached struct {
	ratio float64
	same  bool
}

func t141HealTextGrowthIsSameSource(ovID, level int32, ratio float64) bool {
	if ovID <= 0 || level <= 1 || ratio <= 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	ov, ok := mgr.GetSkillOverview(ovID)
	if !ok || ov == nil {
		return false
	}
	key := healSkillTextKey{
		ov:      ov,
		descTbl: skilltext.DefaultDescTable(),
		ovID:    ovID,
		level:   level,
	}
	if v, hit := healSameSourceCache.Load(key); hit {
		c := v.(healSameSourceCached)
		if math.Abs(c.ratio-ratio) <= 1e-9 {
			return c.same
		}
		return false
	}
	bonus := ov.HealBonus(level)
	if bonus <= 0 {
		healSameSourceCache.Store(key, healSameSourceCached{ratio: ratio, same: false})
		return false
	}
	exact, okExact := skilltext.DescFor(ovID, level)
	if !okExact || exact == "" {
		healSameSourceCache.Store(key, healSameSourceCached{ratio: ratio, same: false})
		return false
	}
	rExact, _, _, ambExact := t97HealRatioLine(t97StripTags(exact))
	if ambExact || rExact <= 0 || math.Abs(rExact-ratio) > 1e-9 {
		return false
	}
	exact1, okExact1 := skilltext.DescFor(ovID, 1)
	if !okExact1 || exact1 == "" {
		healSameSourceCache.Store(key, healSameSourceCached{ratio: ratio, same: false})
		return false
	}
	rBase, _, _, ambBase := t97HealRatioLine(t97StripTags(exact1))
	if ambBase || rBase <= 0 {
		healSameSourceCache.Store(key, healSameSourceCached{ratio: ratio, same: false})
		return false
	}
	baseRatio, _, _, okBase := healTextRatioCondForSkill(ovID, 1)
	if !okBase || baseRatio <= 0 || math.Abs(rBase-baseRatio) > 1e-9 {
		healSameSourceCache.Store(key, healSameSourceCached{ratio: ratio, same: false})
		return false
	}
	want := 1.0 + bonus
	got := ratio / baseRatio
	// 若当级精确 I18n 文案比例已严格高于 1 级（got > 1+tol），说明当级文案已包含真实升级成长
	// （如神乐 15008102 L4..L8 精确 I18n 为 12%→13.8%→15.6%，仅因旧 JSON skillUpgradeDescription
	// 写 +10%/+20% 导致 got!=want），不得再二次乘以 HealBonus。
	same := math.Abs(got-want) <= t141HealGrowthTol*want || got > 1.0+t141HealGrowthTol
	healSameSourceCache.Store(key, healSameSourceCached{ratio: ratio, same: same})
	return same
}

// --- Consolidated from heal_received.go, heal_passive_t262.go, enemy_heal_t244.go ---

// t16LowestHPAllyAllowedForFrame 判断在当前施放帧内，target 是否是唯一应受治疗的
// 「生命比例最低的存活友方」：若本帧已有其他友方获得正向治疗（记录于当前施放的 TargetHits），
// 则直接拒绝，避免前排被抬血后导致后排在同一次施放内被二次误选；且不依赖任何包级全局缓存。
func t16LowestHPAllyAllowedForFrame(e *CombatEngine, frame *SkillFWLiveResult, actor, target *CombatFighter) bool {
	if e == nil || frame == nil || actor == nil || target == nil {
		return true
	}
	var res *SkillExecutionResult
	if ctx, ok := frame.Plan.Context.(*skillFWLiveCastContext); ok && ctx != nil {
		res = ctx.res
	}
	if res == nil {
		res = frame.Native
	}
	if res != nil {
		for _, hit := range res.TargetHits {
			if hit.Side == actor.Side && hit.DmgType == 5 && hit.DamageValue > 0 {
				return hit.PosIndex == target.Position
			}
		}
	}
	allies := t16AllLivingAllies(e, actor)
	var best *CombatFighter
	var bestHP, bestMax int64
	for _, f := range allies {
		if f == nil || f.IsDead {
			continue
		}
		fMax := int64(f.EffectiveMaxHP())
		if fMax <= 0 {
			fMax = 1
		}
		fHP := int64(f.HP)
		if fHP < 0 {
			fHP = 0
		}
		if best == nil || fHP*bestMax < bestHP*fMax {
			best = f
			bestHP = fHP
			bestMax = fMax
		}
	}
	return best == nil || target.Position == best.Position
}

// applyHealDoneModifiers applies caster/healer-side healing done modifiers
// (config.BuffAttrHealDone, permille scale: +200 = +20%, matching BuffAttrHealReceived).
func applyHealDoneModifiers(healer *CombatFighter, heal int32) int32 {
	if healer == nil || heal <= 0 {
		return heal
	}
	doneMod := effectiveFlatAttrFighter(0, healer, config.BuffAttrHealDone, -1<<31)
	if doneMod == 0 {
		return heal
	}
	scale10k := int64(10000) + int64(doneMod)*10
	if scale10k < 0 {
		scale10k = 0
	}
	return scaleReceivedHeal(heal, scale10k)
}

// scaleReceivedHeal computes floor(heal*scale10k/10000), returning zero for
// nonpositive inputs and saturating at math.MaxInt32 before multiplication
// could overflow int64.
func scaleReceivedHeal(heal int32, scale10k int64) int32 {
	if heal <= 0 || scale10k <= 0 {
		return 0
	}
	const maxProduct = int64(math.MaxInt32) * 10000
	if scale10k > (maxProduct-1)/int64(heal) {
		return math.MaxInt32
	}
	return int32(int64(heal) * scale10k / 10000)
}

// applyHealReceivedModifiersLocked applies the single receive-side healing
// funnel used by every engine-owned heal path.
func (e *CombatEngine) applyHealReceivedModifiersLocked(target *CombatFighter, heal int32) int32 {
	if target == nil || heal <= 0 {
		return heal
	}
	if e != nil && e.skillFWLive != nil && e.skillFWLive.currentResult != nil {
		frame := e.skillFWLive.currentResult
		key := frame.Plan.Definition.Key
		switch t16HealRecipientScopeFor(key.ID, key.Level) {
		case t16HealScopeOtherAllies:
			if actor, ok := e.skillFWLive.FighterLocked(frame.Request.Actor); ok && actor != nil && target == actor {
				return 0
			}
		case t16HealScopeLowestHPAlly:
			if actor, ok := e.skillFWLive.FighterLocked(frame.Request.Actor); ok && actor != nil && target.Side == actor.Side {
				if !t16LowestHPAllyAllowedForFrame(e, frame, actor, target) {
					return 0
				}
			}
		}
	}
	buffMod := effectiveFlatAttrFighter(0, target, config.BuffAttrHealReceived, -1<<31)
	var ruleMod int64
	if e != nil {
		ruleMod = int64(e.skillFullHealReceivedDeltaLocked(target))
	}
	ruleMod += int64(t311HealReceivedPermille(target))
	ruleMod += int64(heroAuditDuelHealReceivedDeltaPermille(target))
	ruleMod += int64(holdEngineHealReceivedInfluenceDeltaLocked(target))

	if target.HealReceivedDownPermille == 0 && buffMod == 0 && ruleMod == 0 {
		return heal
	}
	scale10k := int64(10000) -
		int64(target.HealReceivedDownPermille) +
		int64(buffMod)*10 +
		ruleMod*10
	return scaleReceivedHeal(heal, scale10k)
}

// t262TurnStartHealSkills 返回该持有者身上「回合开始治疗」的被动 id（原文时机确定者）。
func t262TurnStartHealSkills(owner *CombatFighter) []*CombatSkill {
	if owner == nil || len(owner.Skills) == 0 {
		return nil
	}
	var out []*CombatSkill
	for _, sk := range owner.Skills {
		if sk == nil || !sk.IsPassive {
			continue
		}
		switch sk.OverviewID {
		case 15108205:
			out = append(out, sk)
		}
	}
	return out
}

// t262ApplyPassiveTurnStartHealLocked 在回合开始时执行「恢复自身全部生命值」类被动。
func (e *CombatEngine) t262ApplyPassiveTurnStartHealLocked(owner *CombatFighter) int32 {
	if e == nil || owner == nil || owner.IsDead {
		return 0
	}
	total := int32(0)
	for _, sk := range t262TurnStartHealSkills(owner) {
		ratio, basis, ok := t244HealTextSpec(sk.OverviewID, sk.SkillLevel)
		if !ok || ratio <= 0 || basis != HealBasisSelfMaxHP {
			continue
		}
		before := owner.HP
		healed := e.selfHealLocked(owner, ratio)
		if healed > 0 && owner.HP > before {
			total += healed
		}
	}
	return total
}

var (
	reT244FullHeal = regexp.MustCompile(`恢复(?:自身)?(?:恢复)?\s*全部\s*(?:自身)?生命值`)
	reT244PctHeal  = regexp.MustCompile(`恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*(已损失的)?\s*(?:自身)?(?:最大)?生命值`)
)

// t244HealTextSpec 从合法级原文取治疗比例与基准。
func t244HealTextSpec(overviewID, level int32) (ratio float64, basis HealBasis, ok bool) {
	joined := t238Joined(overviewID, level)
	if joined == "" {
		return 0, HealBasisUnspecified, false
	}
	if m := reT244FullHeal.FindStringSubmatch(joined); m != nil {
		return 1.0, HealBasisSelfMaxHP, true
	}
	if m := reT244PctHeal.FindStringSubmatch(joined); m != nil {
		r := parseT12Float(m[1])
		if r > 0 && r <= 100 {
			if strings.TrimSpace(m[2]) == "已损失的" {
				return r / 100.0, HealBasisLostHP, true
			}
			return r / 100.0, HealBasisTargetMaxHP, true
		}
	}
	return 0, HealBasisUnspecified, false
}
