package combat

// t31：伤害型技能文案里的「造成伤害量 % 回血」规则（by_damage 治疗）与治疗暴击口径。
//
// 承接 t97 遗留：32 个技能文案写有「为X恢复造成伤害量的 Y% 的生命值」，但引擎只在
// 己方池治疗技（sk.Heals，dmgType=5）里回血，伤害技能（boxType=1）从不回血。
//
// 证据与承载边界（本文件只处理两者都明确的子集）：
//   - 证据：原始 I18n 首句显式给出「为<目标>恢复(攻击)造成伤害量 Y%的生命值」，
//     目标从文案可确定为 自身 / 全体我方目标(含己方) / 生命值比例最低的己方目标。
//   - 承载：同一次施放的实际伤害量在 engine_skill.go 的目标循环里可得（目标 HP 的实际
//     损失，已扣护盾吸收）；客户端把治疗表现为 dmgType=5 的 hit（CombatActorBase.lua:1035-1038
//     stagedmgtype == 5 → hp += showhitnum），服务端 TargetHits 可承载。
//   - 不处理：带条件前缀的条款（击杀/若/当/偏斜/触发/每…）—— 条件状态没有通用事件承载，
//     按 unsupported 保留；同技能出现多个不同规则时整体判不可用（不取第一个充数）。
//
// 系数来源仍是原文，不写任何硬编码表；结果不落 skillHealRatios。

import (
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

// damageHealTarget 文案可确定的回血对象类别。
type damageHealTarget int

const (
	damageHealSelf         damageHealTarget = iota + 1 // 为自身恢复…
	damageHealAllAllies                                // 为全体我方/己方目标恢复…
	damageHealLowestHpAlly                             // 为我方/己方生命值比例最低的目标恢复…
)

// damageHealCondition 条款的触发条件类别（t37）。只有引擎已有明确事件/状态承载的条件
// 才会出现在这里；其余条件前缀（偏斜/触发/每/且/若…）继续按 unsupported 跳过。
//
// t24 修正：**「当…」本身不是「无承载」的理由**。此前把「当自身生命值低于…时」笼统归入
// 「当…一律 unsupported」，导致 15006013/15006014 被判无承载；实际该句阈值(50%)、
// 比例(50%)、受者(自身)、条件(施法者自身 HP 比例) 四项齐全，引擎也有按施法者当前 HP
// 求值的承载 ⇒ 已具名化为 damageHealCondSelfBelowHalf，不再走泛化「当…」拦截。
type damageHealCondition int

const (
	damageHealCondNone             damageHealCondition = iota // 无条件（每次施放都结算）
	damageHealCondKill                                        // 击杀目标时（本次施放 directKills > 0）
	damageHealCondAnyAllyBelowHalf                            // 若有己方目标生命比例低于50%（施放时求值）
	// damageHealCondSelfBelowHalf t24：**自身**生命比例低于 50%（施放时求值）。
	//
	// 与 damageHealCondAnyAllyBelowHalf 严格区分：那条问的是「任意己方单位」，
	// 本条问的是「施法者自己」。原文（15006013/15006014 逐级 L1..L5 完全一致）：
	// 「当**自身**生命值低于自身最大生命值的50%时，攻击可为**自身**恢复造成伤害量 50% 的生命值」。
	// 阈值 50% 与比例 50% 均由同一句给出，无缺项。
	damageHealCondSelfBelowHalf
)

// damageHealBasis 是该条款的**治疗基数**类别（B25）。
//
// 零值保持既有 by_damage 口径，既有规则字面量（damageHealRule{Ratio,Target,Cond,ThresholdPct}）不受影响。
type damageHealBasis int

const (
	damageHealBasisByDamage   damageHealBasis = iota // 0：造成伤害量 × 比例（t31/t37 既有口径）
	damageHealBasisLostHPSelf                        // 1：自身已损失生命值 × 比例（B25：15401601）
)

// damageHealRule 一条由文案确定的 by_damage 回血规则。
type damageHealRule struct {
	Ratio  float64
	Target damageHealTarget
	Cond   damageHealCondition
	// ThresholdPct 条件阈值（百分数，0 = 该条件不使用阈值）。
	// t24：15006013/15006014 的「低于自身最大生命值的 50% 时」逐级原文给出 50，
	// 这里**从原文解析**而非写死，便于后续若有不同阈值时同口径生效。
	ThresholdPct float64
	// Basis 治疗基数类别（B25）。零值 = 既有 by_damage；damageHealBasisLostHPSelf 见 t31LostHPSelfHealRule。
	Basis damageHealBasis
	// OutsideRatio 「自身回合外」分支的比例（0 = 该条款没有回合外分支）。
	OutsideRatio float64
}

const (
	// T31DeHealEnvKey 是 t207 的「的」字解析开关（显式启用制）。
	//
	// 原文事实：15001901 六级都写作「为我方生命值比例最低的目标恢复造成伤害量的  10% 的生命值」
	// （work/device_lua_all/I18nData_Xls.lua:21494-21499），即「造成伤害量」与数值之间多一个「的」；
	// 旧模板要求两者紧贴，六级全部解析失败（t195/t196 唯一确认缺口）。由于全表还有其它技能走同一
	// 模板，这里做成独立开关：未设置/关闭时行为与本任务之前完全一致，只有显式开启才允许那个「的」。
	T31DeHealEnvKey = "AGF_T31_DE_HEAL"
)

// T31DeHealEnabled 判断「的」字解析是否开启：只认 1/true/on/yes（大小写不敏感、忽略首尾空白）；
// 未设置、空串、0/false/off/no/disable/disabled、拼错值或其它杂值一律关闭。逐次读取环境，不缓存。
func T31DeHealEnabled() bool {
	return envSwitchT31DeHeal.enabled()
}

var (
	// b01：再接受无「造成」的「恢复[攻击]伤害量[的]N%」写法。原版证据仅此一处：
	// I18nData_Xls.lua:22435-22441（15003401 L1-L7「并为自身恢复伤害量的 20%/20%/20%/25%/25%/30%/30% 的生命值」）。
	// 全表扫「恢复伤害量」仅命中该技能七级 + 一条装备套装文案（无「为…恢复」前缀，不命中本模板）。
	// 15001901（t207 开关保护）含「造成」走第一分支，开关语义不变。
	t31DamageHealTargetPat = `为(自身|全体我方目标|全体己方目标|我方生命值比例最低的目标|己方生命值比例最低的目标)恢复(?:攻击)?(?:造成伤害量|伤害量(?:的)?)`

	// 默认口径：伤害量与数值必须紧贴（t31 起的既有行为，一行不改）。
	t31DamageHealRe = regexp.MustCompile(t31DamageHealTargetPat + `\s*(` + t97NumPat + `)\s*%\s*的生命值`)

	// t207 口径：允许「造成伤害量」后出现**一个**可选的「的」（`(?:的)?`，不是贪婪的 `.*?`，
	// 因此「两个的」「的后面跟别的字」都不会被当成合法模板）。
	t31DamageHealReOptionalDe = regexp.MustCompile(t31DamageHealTargetPat + `(?:的)?\s*(` + t97NumPat + `)\s*%\s*的生命值`)

	// t31ConditionMarkers 条件前缀标记：命中位置之前（同一句内）出现任一即视为条件条款。
	t31ConditionMarkers = []string{"击杀", "若", "当", "偏斜", "触发", "每"}

	t31DamageHealCache sync.Map // int64((ovID*100+lv)<<1 | 开关位) -> t31CachedRule
)

// t31DamageHealReFor 按开关状态选模板（关闭 = 既有严格模板）。
func t31DamageHealReFor(deHeal bool) *regexp.Regexp {
	if deHeal {
		return t31DamageHealReOptionalDe
	}
	return t31DamageHealRe
}

// B25（15401601 杏子1技能「击枪乱舞」）：伤害技的**自身已损失生命值**自疗条款，
// 原文成对给出「回合内 N% / 自身回合外仅 M%」两个比例。
//
// 与 by_damage 条款的分工（因此单独成支，既有模板/结构/消费一行不改）：
//   - 基数不是「造成伤害量」，而是**自身已损失生命值**（与 combat/heal.go 的 HealBasisLostHP 同口径），
//     所以不读 damage、也不按每 target/每 hit 反复结算（调用点 applyTextDamageHealLocked 每次施放一次）；
//   - 同一句两个比例 ⇒ t97「多值即歧义」继续生效（catalog 不放宽）：本支只在**成对**、
//     M<N、且引号内技能名确属本技能（skilltext.SkillNameIDs，I18n 真源）时才成立；
//   - 「自身回合外」判定：反击/援助/追击等额外行动由 skill_extra_stages.go:32 以 isExtraAction=true 施放，
//     skillfw_live_cast.go:755-757 只在 !isExtraAction 时才把 e.CurrentActor 改成施法者；
//     因此结算时刻 e.CurrentActor != actor 即「不在自己的回合内」。
var (
	reT31LostHPSelfBase = regexp.MustCompile(`为自身恢复\s*(` + t97NumPat + `)\s*%\s*已损失生命值的血量`)
	reT31LostHPSelfOut  = regexp.MustCompile(`自身回合外使用「([^」]{1,32})」时[，,]\s*仅恢复\s*(` + t97NumPat + `)\s*%\s*已损失生命值的血量`)
	t31LostHPSelfCache  sync.Map
)

type t31LostHPSelfCached struct {
	rule damageHealRule
	ok   bool
}

// t31LostHPSelfHealRule 解析**这一条**真实技能的「自身已损失生命值」自疗条款。
//
// 【作用域：精确 ID + 精确等级，不泛化】（root 源码审后收窄）
// 只对 ovID == 15401601（杏子1技能「击枪乱舞」，I18n 六行逐级实核）产规则；等级必须精确给出，
// level<=0 直接不产规则，**不回落 L1**。文本来源是 t97SkillTexts(ovID, level) = 该技能**该等级**的
// 原文本级文本（不扫全仓、不借近级），因此不存在「拿别的等级/别的技能凑数」的路径。
//
// 只有**整条成对**才返回 ok：任一数值缺失、两个比例相等或回合外比例更大、
// 引号内技能名不属于本技能，都返回 ok=false（= 本技能没有这条 healing rule，
// 施放语义保持原样，绝不编造比例、也不回落到其它比例）。
func t31LostHPSelfHealRule(ovID, level int32) (damageHealRule, bool) {
	if ovID != 15401601 || level <= 0 {
		return damageHealRule{}, false
	}
	key, valid := combatSkillRawKey(ovID, level)
	if !valid {
		key = combatSkillTextParseKey{
			descTbl:         skilltext.DefaultDescTable(),
			textDescEnabled: skilltext.TextDescEnabled(),
			ovID:            ovID,
			level:           level,
		}
	}
	if v, hit := t31LostHPSelfCache.Load(key); hit {
		c := v.(t31LostHPSelfCached)
		return c.rule, c.ok
	}
	out := t31LostHPSelfCached{}
	for _, text := range t97SkillTexts(ovID, level) {
		bm := reT31LostHPSelfBase.FindAllStringSubmatch(text, -1)
		om := reT31LostHPSelfOut.FindAllStringSubmatch(text, -1)
		if len(bm) != 1 || len(om) != 1 {
			continue
		}
		inPct, err1 := strconv.ParseFloat(bm[0][1], 64)
		outPct, err2 := strconv.ParseFloat(om[0][2], 64)
		if err1 != nil || err2 != nil {
			continue
		}
		if inPct <= 0 || inPct > 100 || outPct <= 0 || outPct >= inPct {
			continue
		}
		if !t31QuotedSkillNameIsSelf(ovID, om[0][1]) {
			continue
		}
		out.rule = damageHealRule{
			Ratio:        inPct / 100.0,
			OutsideRatio: outPct / 100.0,
			Target:       damageHealSelf,
			Cond:         damageHealCondNone,
			Basis:        damageHealBasisLostHPSelf,
		}
		out.ok = true
		break
	}
	t31LostHPSelfCache.Store(key, out)
	return out.rule, out.ok
}

// t31QuotedSkillNameIsSelf 校验原文引号内的技能名是否确属本技能（I18n "Skilloverview_skillName_<ovID>"）。
func t31QuotedSkillNameIsSelf(ovID int32, quoted string) bool {
	name := strings.TrimSpace(quoted)
	if name == "" {
		return false
	}
	for _, id := range skilltext.SkillNameIDs(name) {
		if id == ovID {
			return true
		}
	}
	return false
}

const spLeilaS2HealBuffEffectID int32 = 51215200

func byDamageHealBuffEffectID(ovID int32) int32 {
	switch ovID {
	case 15021502, 15021505, 15021508, 15021510:
		return spLeilaS2HealBuffEffectID
	default:
		return genericHealBuffEffectID
	}
}

// t31ApplyLostHPSelfHealLocked 结算「自身已损失生命值」自疗：回合内用 Ratio、回合外（e.CurrentActor != actor）用 OutsideRatio。
//
// 基数 lost = EffectiveMaxHP() - HP（与 heal.go 的 HealBasisLostHP 逐字同口径）；
// 写点沿用既有治疗口径：禁疗拦截 → f8sReduceHeal 修正 → MaxHP 钳制 → RecordHeal → damageTrace →
// TargetHits 追加 dmgType=5 的 heal hit（客户端 CombatActorBase.lua 只认 stagedmgtype==5 才 hp+/飘绿字）。
// 不新开通道、不翻转 sk.Heals、不写敌方池。
func (e *CombatEngine) t31ApplyLostHPSelfHealLocked(actor *CombatFighter, sk *CombatSkill, rule damageHealRule, res *SkillExecutionResult) int {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead {
		return 0
	}
	ratio := rule.Ratio
	outside := e.CurrentActor != actor
	if outside && rule.OutsideRatio > 0 {
		ratio = rule.OutsideRatio
	}
	lost := actor.EffectiveMaxHP() - actor.HP
	if lost <= 0 || ratio <= 0 {
		return 0
	}
	amt := int32(float64(lost) * ratio)
	if amt <= 0 {
		return 0
	}
	actual, _ := e.applyFighterHealLocked(actor, actor, sk, amt, "heal")
	if actual <= 0 {
		return 0
	}
	e.ensureDamageTelLocked().RecordHeal(actor, actor, int64(actual))
	res.TargetHits = append(res.TargetHits, e.healHit(actor, actual))
	log.Printf("[Combat] lostHP 自身治疗 battleId=%d skill=%d lv=%d outsideTurn=%v ratio=%.4f lost=%d healed=%d",
		e.BattleID, sk.OverviewID, sk.SkillLevel, outside, ratio, lost, actual)
	return 1
}

type t31DamageHealCacheKey struct {
	mgr             *config.ConfigManager
	ov              *config.SkillOverviewConfig
	descTbl         *skilltext.DescTable
	textDescEnabled bool
	deHeal          bool
	ovID            int32
	level           int32
}

type t31CachedRule struct {
	rules []damageHealRule
	ok    bool
}

func cloneDamageHealRules(src []damageHealRule) []damageHealRule {
	if len(src) == 0 {
		return nil
	}
	cp := make([]damageHealRule, len(src))
	copy(cp, src)
	return cp
}

// damageHealRulesFromText 解析某技能某等级文案里的 by_damage 回血规则。
//
// t31 只接受无条件条款；t37 在引擎已有明确承载的前提下补两类条件条款：
//   - 击杀目标时（本次施放 directKills > 0，引擎在目标循环里现成累计）
//   - 若有己方目标生命比例低于50%（施放时按当前 HP/MaxHP 求值，不需要新事件）
//
// 其余条件前缀（偏斜/触发/每/当…）仍按 unsupported 跳过；同目标同条件出现多个不同比例
// 视为歧义，整体 ok=false（不取第一个充数）。
func damageHealRulesFromText(ovID, level int32) ([]damageHealRule, bool) {
	if ovID <= 0 {
		return nil, false
	}
	if level <= 0 {
		level = 1
	}
	mgr := config.GetConfigManager()
	var ov *config.SkillOverviewConfig
	if mgr != nil {
		if gotOv, ok := mgr.GetSkillOverview(ovID); ok && gotOv != nil {
			ov = gotOv
			if ov.MaxLevel > 0 && level > ov.MaxLevel {
				return nil, false
			}
		}
	}
	// t207：开关逐次读取（不缓存开关值）；缓存键带上开关位、TextDescEnabled 与配置指针，两种口径的结果互不覆盖。
	deHeal := T31DeHealEnabled()
	key := t31DamageHealCacheKey{
		mgr:             mgr,
		ov:              ov,
		descTbl:         skilltext.DefaultDescTable(),
		textDescEnabled: skilltext.TextDescEnabled(),
		deHeal:          deHeal,
		ovID:            ovID,
		level:           level,
	}
	if v, hit := t31DamageHealCache.Load(key); hit {
		c := v.(t31CachedRule)
		return cloneDamageHealRules(c.rules), c.ok
	}
	rules, ok, ambiguous := t31ParseDamageHealRules(ovID, level, t97SkillTexts(ovID, level), t31DamageHealReFor(deHeal))
	if ambiguous {
		t97LogOnce("t31-amb:"+strconv.FormatInt(t97CacheKey(ovID, level), 10)+":"+strconv.FormatBool(deHeal),
			"[Combat] by_damage 回血规则多值歧义 skill=%d lv=%d：整体判不可用", ovID, level)
	}
	out := t31CachedRule{rules: rules, ok: ok}
	t31DamageHealCache.Store(key, out)
	return cloneDamageHealRules(rules), ok
}

// t31ParseDamageHealRules 从给定文案候选解析 by_damage 回血规则（纯函数：不读配表、不写缓存）。
//
// 比例一律取自原文匹配组，代码里没有任何「技能→比例」表；因此可以直接用合成文案验证
// 「解析跟随原文」而不是硬编码。re 由开关决定（严格模板 / 允许一个可选的「的」）。
func t31ParseDamageHealRules(ovID, level int32, texts []string, re *regexp.Regexp) ([]damageHealRule, bool, bool) {
	byCond := make(map[[2]int]damageHealRule, 2)
	ambiguous := false
	for _, text := range texts {
		// t28：作用域从「首行」放宽到**整段描述**。
		//
		// 原版事实：by_damage 条款并不总在首行。实测 197 行 by_damage 条款里有 34 行落在
		// 第 2..4 行（15021502/15021505/15021508/15021510 的「为自身恢复造成伤害量30%的生命值。」
		// 在末行；15006013/15006014 的「当自身生命值低于…时，攻击可为自身恢复…」在第 3 行；
		// 15014001 的「对热熔目标：为自身恢复造成伤害量 20%…」在第 2 行）。首行作用域会把
		// 其中无条件的那 24 行静默丢掉（只打 unsupported 日志），这是解析缺口而不是原版缺证据。
		//
		// 放宽是安全的：模板本身要求「为<目标>恢复[攻击]造成伤害量 N% 的生命值」这一完整句式，
		// 补充说明行不会命中；条件条款仍由 t37ConditionOf 按句内前缀拦截（下面新增的目标属性
		// 限定符也算条件）。放宽后逐条由 TestFullSkillNumericByDamageAllRows 的 197 行表守住。
		line := text
		for _, sentence := range t31SplitSentences(line) {
			for _, m := range re.FindAllStringSubmatchIndex(sentence, -1) {
				targetPhrase := sentence[m[2]:m[3]]
				ratioStr := sentence[m[4]:m[5]]
				prefix := sentence[:m[0]]
				cond, condOK := t37ConditionOf(prefix)
				if !condOK {
					t97LogOnce("t31-cond:"+strconv.Itoa(int(ovID))+":"+strconv.Itoa(int(level)),
						"[Combat] by_damage 回血条款带无承载条件前缀，按 unsupported 跳过 skill=%d lv=%d", ovID, level)
					continue
				}
				v, err := strconv.ParseFloat(ratioStr, 64)
				if err != nil || v <= 0 || v > t97PctUpperBound {
					continue
				}
				rule := damageHealRule{Ratio: v / 100.0, Target: t31TargetOf(targetPhrase), Cond: cond}
				if cond == damageHealCondSelfBelowHalf {
					// 阈值同样取自**本句**原文（不写死 50）；解析失败 ⇒ 该条不成立。
					mth := t37SelfBelowHalfPrefix.FindStringSubmatch(t37StripSpaces(prefix))
					if len(mth) < 2 {
						continue
					}
					thv, therr := strconv.ParseFloat(strings.TrimSpace(mth[1]), 64)
					if therr != nil || thv <= 0 || thv > 100 {
						continue
					}
					rule.ThresholdPct = thv
				}
				if rule.Target == 0 {
					continue
				}
				k := [2]int{int(rule.Target), int(rule.Cond)}
				if prev, seen := byCond[k]; seen {
					if prev.Ratio != rule.Ratio {
						ambiguous = true
					}
					continue
				}
				byCond[k] = rule
			}
		}
	}
	// t16(G1)：第二遍只认「…恢复生命值，根据自身最大生命值…」或 I18n「…恢复 N% 自身最大生命值的血量」；
	// 目标分类仍走 t31TargetOf、条件仍走 t37ConditionOf，不新造第二套文本门。
	if !ambiguous {
		for _, src := range texts {
			for _, sentence := range t31SplitSentences(src) {
				if !strings.Contains(sentence, "自身最大生命值") {
					continue
				}
				for _, m := range t31ByTextRe.FindAllStringSubmatchIndex(sentence, -1) {
					targetPhrase := sentence[m[2]:m[3]]
					prefix := sentence[:m[0]]
					if strings.Contains(prefix, "时") || strings.Contains(prefix, "处于") {
						continue
					}
					cond, condOK := t37ConditionOf(prefix)
					if !condOK {
						continue
					}
					rule := damageHealRule{Ratio: t31RatioByTextMaxHP, Target: t31TargetOf(targetPhrase), Cond: cond}
					if rule.Target == 0 {
						continue
					}
					k := [2]int{int(rule.Target), int(rule.Cond)}
					if _, seen := byCond[k]; seen {
						continue
					}
					byCond[k] = rule
				}
			}
		}
	}
	if ambiguous || len(byCond) == 0 {
		return nil, false, ambiguous
	}
	// 稳定顺序：无条件规则在前，条件规则在后（t31 兼容包装取到无条件规则）。
	rules := make([]damageHealRule, 0, len(byCond))
	for _, rule := range byCond {
		if rule.Cond == damageHealCondNone {
			rules = append(rules, rule)
		}
	}
	for _, rule := range byCond {
		if rule.Cond != damageHealCondNone {
			rules = append(rules, rule)
		}
	}
	return rules, true, false
}

// damageHealFromText t31 兼容包装：返回无条件规则（无条件优先），无则返回第一条。
func damageHealFromText(ovID, level int32) (damageHealRule, bool) {
	rules, ok := damageHealRulesFromText(ovID, level)
	if !ok || len(rules) == 0 {
		return damageHealRule{}, false
	}
	return rules[0], true
}

// t37ConditionOf 判断条款前缀的条件类别；ok=false 表示条件没有承载（unsupported）。
func t37ConditionOf(prefix string) (damageHealCondition, bool) {
	p := t37StripSpaces(prefix)
	if strings.Contains(p, "击杀目标时") {
		return damageHealCondKill, true
	}
	if t37AllyBelowHalfPrefix.MatchString(p) {
		return damageHealCondAnyAllyBelowHalf, true
	}
	// t24：15006013 / 15006014「当**自身**生命值低于自身最大生命值的 50% 时，攻击可为自身恢复…」。
	// 必须排在通用的「当/若」拦截（t31HasCondition）**之前**，否则会被当成「无承载条件」跳过——
	// 这正是此前两条被判 unsupported 的原因。阈值 50% 与受者「自身」都由这一句给出，
	// 引擎已有「按施法者自身当前 HP 比例求值」的承载（t37ConditionMetLocked），因此可接。
	if t37SelfBelowHalfPrefix.MatchString(p) {
		return damageHealCondSelfBelowHalf, true
	}
	// t28：目标属性限定符（「对热熔目标：…」「对苍晶目标：…」）是条件条款：
	// 只有特定属性的敌方目标才触发，引擎没有「按目标属性选分支」的承载，按 unsupported 保留。
	// 实测 15014001 的 4 个等级属于此列（原文第 2 行「对热熔目标：为自身恢复造成伤害量 20% 的生命值」）。
	if t31TargetQualifierRe.MatchString(p) {
		return damageHealCondNone, false
	}
	if t31HasCondition(prefix) {
		return damageHealCondNone, false
	}
	return damageHealCondNone, true
}

// t31TargetQualifierRe 匹配「对<属性>目标：」这类目标属性限定前缀（属性名从 1..6 字不限，
// 但必须是「对…目标：」的完整形态，避免把普通「…目标，」误判成条件）。
var t31TargetQualifierRe = regexp.MustCompile(`对[^，。；：]{1,6}目标：`)

var t37AllyBelowHalfPrefix = regexp.MustCompile(`若有己方目标生命比例低于\s*50\s*%`)

// t37SelfBelowHalfPrefix 匹配「当自身生命值低于自身最大生命值的 50% 时」这一族条件前缀。
// 原文真源：I18n Skilloverview_lvNDesc_15006013 / _15006014（L1..L5 逐级完全一致）。
var t37SelfBelowHalfPrefix = regexp.MustCompile(`当自身生命值低于自身最大生命值的\s*(\d+(?:\.\d+)?)\s*%\s*时`)

// t16(G1)/t48-H1：另一条同形子句——「为<同侧目标>恢复生命值，根据自身最大生命值决定(增)恢复量」。
// 该子句**没有百分比**（数额只在 I18n Skilloverview_lvNDesc_*，server JSON 六级零数字），
// 因此金额只能由 heal.go:113 的 HealAmountForSkill 提供；本文件只做 t31 既有的目标分类。
// 两种原版措辞都要覆盖：
//
//	15010001「…并为我方生命值比例最低的目标恢复生命值，根据自身最大生命值决定恢复量。」
//	15010102「…为我方血量比例最低的目标清除全部减益状态，并恢复生命值，根据自身最大生命值增恢复量。」
//
// 后者目标短语与「恢复生命值」之间还夹着清除减益子句，且用「血量」而非「生命值」。
var t31ByTextRe = regexp.MustCompile(`为(自身|全体我方目标|全体己方目标|我方生命值比例最低的目标|己方生命值比例最低的目标|我方血量比例最低的目标|己方血量比例最低的目标)[^。；\n]*?恢复(?:生命值|\s*[0-9]+(?:\.[0-9]+)?\s*%\s*自身最大生命值的血量)`)

// t31RatioByTextMaxHP 是「比例不由伤害量推导、由 HealAmountForSkill 定值」的哨兵比值。
const t31RatioByTextMaxHP = -1

// t37StripSpaces 去掉半角/全角空格与制表符，供条件前缀比对（文案里空格位置不固定）。
func t37StripSpaces(s string) string {
	return strings.Map(func(r rune) rune {
		if r == ' ' || r == '　' || r == '	' {
			return -1
		}
		return r
	}, s)
}

func t31TargetOf(phrase string) damageHealTarget {
	switch phrase {
	case "自身":
		return damageHealSelf
	case "全体我方目标", "全体己方目标":
		return damageHealAllAllies
	case "我方生命值比例最低的目标", "己方生命值比例最低的目标",
		"我方血量比例最低的目标", "己方血量比例最低的目标":
		return damageHealLowestHpAlly
	default:
		return 0
	}
}

// t31SplitSentences 按句号/分号/换行切句（逗号不切：条件前缀与条款常在同一句内）。
func t31SplitSentences(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == '。' || r == '；' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if strings.TrimSpace(f) != "" {
			out = append(out, f)
		}
	}
	return out
}

func t31HasCondition(prefix string) bool {
	for _, marker := range t31ConditionMarkers {
		if strings.Contains(prefix, marker) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------------------
// t27：「获得被动」的持有者作用域（owner scope）
// ---------------------------------------------------------------------------
//
// 原文（I18n Skilloverview_lvNDesc_15006013 / _15006014，L1..L5 逐级完全一致）：
//
//	获得被动：当自身生命值低于自身最大生命值的50%时，攻击可为自身恢复造成伤害量 50% 的生命值。
//
// 【为什么不能只看「本次施放的 overviewID」】t24 的实现走
// applyTextDamageHealLocked(sk=本次施放)，取源是 damageHealRulesFromText(sk.OverviewID, ...)。
// 这只覆盖「施放 15006013/15006014 本身」的情形。而原句写的是「**获得被动**…攻击可为自身恢复」：
//   - 前缀「获得被动：」= 该技能授予持有者一个**常驻被动**（同文件 / 同槽位的
//     「获得被动：战斗开始后，自身攻击每产生 1 次偏斜…持续至战斗结束」是同一标记的常驻被动）；
//   - 主语是**无限定的「攻击」**，不是「本次攻击」——同一段里「本次攻击偏斜时…」明确写了
//     「本次攻击」，可见作者区分了「本次」与「常驻」两种作用域；
//   - 该句**未点名任何招式**（对照 15006014 末句明确点名「使用「地狱变相」击杀目标后…」）。
// ⇒ 正确范围是**持有 15006013/15006014 的单位，其本人的任何攻击**，不是「载体技能本身」。
//   载体 ID 只决定「谁拥有这条被动、按几级解析」，**不是**触发技能 ID。
//
// 【本函数只做一件事】在施放收尾处，按**持有者自己技能栏里真实拥有的** 15006013/15006014
// 解析该被动条款（等级取所持有槽位的真实 SkillLevel），供与 cast 级规则合并。
// 不从全配置表扫、不按角色 ID 假授、不外溢给同队其它角色 —— 只看 actor.Skills 里实际持有的槽位。

// b3L03PassiveSelfHealCarrierIDs 携带「低血攻击吸血」常驻被动的技能（t24 已核清的原文载体）。
var b3L03PassiveSelfHealCarrierIDs = map[int32]bool{
	15006013: true,
	15006014: true,
}

// b3L03OwnerScopedHealRules 返回持有者**本人实际拥有**的低血吸血被动规则（owner scope）。
//
// 返回的每条规则的 Cond 固定为 damageHealCondSelfBelowHalf（即为该已核清条款），
// 阈值/比例取所持有槽位那一级的原文，不写死。
// 未持有 / 被禁用被动 / 原文解析失败 ⇒ 返回 nil（fail-closed，不猜）。
func b3L03OwnerScopedHealRules(actor *CombatFighter, passivesDisabled bool) []damageHealRule {
	if actor == nil || actor.IsDead || passivesDisabled {
		return nil
	}
	var out []damageHealRule
	for _, slot := range sortedSkillSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil || !b3L03PassiveSelfHealCarrierIDs[sk.OverviewID] {
			continue
		}
		rules, ok := damageHealRulesFromText(sk.OverviewID, sk.SkillLevel)
		if !ok {
			continue
		}
		for _, r := range rules {
			// 只认已核清的「自身低于阈值」条款，不把其它「获得被动」未知句顺带放大。
			if r.Cond != damageHealCondSelfBelowHalf {
				continue
			}
			out = append(out, r)
		}
	}
	return out
}

// t31MergeHealRules 合并 cast 级与 owner 级规则，按 (Cond, Target) 去重。
//
// 去重语义：cast 级优先（同一 skill 自身施放时即为同一条款，不因两路命中而双回血）。
// 顺序稳定：先 cast 级（原顺序），后 owner 级补充项。
func t31MergeHealRules(castRules, ownerRules []damageHealRule) []damageHealRule {
	if len(ownerRules) == 0 {
		return castRules
	}
	seen := make(map[[2]int]bool, len(castRules)+len(ownerRules))
	out := make([]damageHealRule, 0, len(castRules)+len(ownerRules))
	for _, r := range castRules {
		k := [2]int{int(r.Cond), int(r.Target)}
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, r)
	}
	for _, r := range ownerRules {
		k := [2]int{int(r.Cond), int(r.Target)}
		if seen[k] {
			continue // 载体技能自己施放 ⇒ cast 级已覆盖，绝不双回
		}
		seen[k] = true
		out = append(out, r)
	}
	return out
}

// applyTextDamageHealLocked 在伤害型技能结算后，按文案规则回血（每次施放一次，不重复触发）。
//
// directKills 是本次施放直接击杀的目标数（t37：供「击杀目标时，额外为…恢复」条款求值）；
// 「若有己方目标生命比例低于50%」按施放时的 HP/MaxHP 状态求值。返回实际产生治疗的目标数
// （0 = 无规则/条件不满足/无伤害/全被禁疗）。
//
// 调用方持 e.mu，且在目标伤害循环之后、段后 buff 快照之前调用。
func (e *CombatEngine) applyTextDamageHealLocked(actor *CombatFighter, sk *CombatSkill, damage int64, directKills int, res *SkillExecutionResult) int {
	return e.applyTextHitHealLocked(actor, sk, damage, directKills, res, false)
}

// A fully absorbed hit can pay a max-HP heal, but earns no lifesteal.
func (e *CombatEngine) applyTextHitHealLocked(actor *CombatFighter, sk *CombatSkill, damage int64, directKills int, res *SkillExecutionResult, absorbed bool) int {
	if e == nil || actor == nil || sk == nil || res == nil {
		return 0
	}
	// t37 重入防护：同一次施放的 res 只允许结算一次（重复调用不会二次回血、不会重复落 hit）。
	if res.textDamageHealDone {
		return 0
	}
	// B25：先结算「自身已损失生命值」自疗（基数不是伤害量，故不受下面 damage<=0 早退影响）。
	// 只有原文确实成对给出「回合内 N% / 自身回合外仅 M%」的技能才有规则；
	// 其余技能走原路径，闸门顺序与置位时机逐字未变。
	if !(sk.IsPassive && !t35LifestealProfiles[sk.OverviewID]) {
		if rule, ok := t31LostHPSelfHealRule(sk.OverviewID, sk.SkillLevel); ok {
			res.textDamageHealDone = true
			return e.t31ApplyLostHPSelfHealLocked(actor, sk, rule, res)
		}
	}
	if (damage <= 0 && !absorbed) || (sk.IsPassive && !t35LifestealProfiles[sk.OverviewID]) {
		return 0
	}
	// t27：规则来源 = cast 级（本次施放技能自己的原文）∪ owner 级（持有者真实拥有的
	// 15006013/15006014「获得被动」条款）。原句「获得被动：…攻击可为自身恢复…」的
	// 主语是无限定的「攻击」而非「本次攻击」，因此持有者本人的**其它攻击**（S1 等）同样适用；
	// 载体 ID 只用于确定「谁拥有、按几级解析」，不是触发技能 ID。
	// 合并按 (Cond,Target) 去重且 cast 级优先 ⇒ 载体技能自己施放时不会两路各回一次。
	var castRules []damageHealRule
	if e.skillFWLive == nil || !e.skillFWLive.SkillAllOwnsActiveHealLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)) {
		castRules, _ = damageHealRulesFromText(sk.OverviewID, sk.SkillLevel)
	}
	var ownerRules []damageHealRule
	if damage > 0 {
		ownerRules = b3L03OwnerScopedHealRules(actor, e.passivesDisabled)
	} else {
		var independent []damageHealRule
		for _, rule := range castRules {
			if rule.Ratio == t31RatioByTextMaxHP {
				independent = append(independent, rule)
			}
		}
		if len(independent) == 0 {
			return 0
		}
		castRules = independent
	}
	res.textDamageHealDone = true
	rules := t31MergeHealRules(castRules, ownerRules)
	if len(rules) == 0 {
		return 0
	}
	applied := 0
	for _, rule := range rules {
		if !e.t37RuleConditionMetLocked(actor, rule, directKills) {
			continue
		}
		// t16：哨兵规则不在伤害量上求值，改为逐目标用 HealAmountForSkill 定值（下面 target 循环内解析）。
		amount := int32(0)
		if rule.Ratio != t31RatioByTextMaxHP {
			amount = boundedCombatInt32(float64(damage) * rule.Ratio)
			if amount <= 0 {
				continue
			}
		}
		var targets []*CombatFighter
		// t16：受者以 **I18n 原句**为准（188/199 已证真实客户端只认 I18n 文案）。
		// 起因：t31 走的是 server JSON 的**去数字模板**，15010102 原句是
		// 「为全体我方目标清除 2 个减益状态，并恢复 12% 自身最大生命值的血量」，
		// 而模板只剩「为我方血量比例最低的目标清除全部减益状态，并恢复生命值…」，
		// 于是受者被旧分类判成「血量最低的单个友军」，全队只奶到 1 人。
		// 这里只对「由 HealAmountForSkill 定值」的哨兵规则改判受者；
		// 120/15010001 这类原句确实写「生命值比例最低的目标」的技能 scope=unknown，保持 t31 分类。
		if rule.Ratio == t31RatioByTextMaxHP {
			scopeLv := sk.SkillLevel
			if scopeLv <= 0 {
				scopeLv = 1
			}
			if scope, ok := t16HealScopeFor(sk.OverviewID, scopeLv); ok {
				switch scope {
				case t16HealScopeAllAllies:
					targets = t16AllLivingAllies(e, actor)
				case t16HealScopeSelf:
					if !actor.IsDead {
						targets = []*CombatFighter{actor}
					}
				}
			}
		}
		if len(targets) == 0 {
			switch rule.Target {
			case damageHealSelf:
				if !actor.IsDead {
					targets = []*CombatFighter{actor}
				}
			case damageHealAllAllies:
				team := e.teamForSideLocked(actor.Side)
				for _, pos := range combatPositions() {
					if f := team[pos]; f != nil && !f.IsDead {
						targets = append(targets, f)
					}
				}
			case damageHealLowestHpAlly:
				team := e.teamForSideLocked(actor.Side)
				var best *CombatFighter
				bestRatio := 2.0
				for _, pos := range combatPositions() {
					f := team[pos]
					if f == nil || f.IsDead || f.MaxHP <= 0 {
						continue
					}
					r := float64(f.HP) / float64(f.MaxHP)
					if best == nil || r < bestRatio {
						best, bestRatio = f, r
					}
				}
				if best != nil {
					targets = []*CombatFighter{best}
				}
			}
		}
		n := 0
		for _, t := range targets {
			amt := amount
			if rule.Ratio == t31RatioByTextMaxHP {
				v, ok := HealAmountForSkill(actor, t, sk)
				if !ok || v <= 0 {
					continue
				}
				amt = v
			}
			actual, _ := e.applyFighterHealLocked(actor, t, sk, amt, "heal")
			if actual <= 0 {
				continue
			}
			e.ensureDamageTelLocked().RecordHeal(actor, t, int64(actual))
			hit := e.healHit(t, actual)
			hit.ViaPostbe = true
			hit.PostbeEffectID = byDamageHealBuffEffectID(sk.OverviewID)
			res.TargetHits = append(res.TargetHits, hit)
			n++
		}
		if n > 0 {
			log.Printf("[Combat] by_damage 回血 battleId=%d skill=%d ratio=%.3f cond=%d damage=%d target=%d healed=%d",
				e.BattleID, sk.OverviewID, rule.Ratio, rule.Cond, damage, rule.Target, n)
			applied += n
		}
	}
	return applied
}

// t37RuleConditionMetLocked 按**整条规则**求值（需要阈值时用它，不用 t37ConditionMetLocked）。
//
// t24：SelfBelowHalf 的阈值来自原文，必须随规则一起传，不能退回写死 50%。
func (e *CombatEngine) t37RuleConditionMetLocked(actor *CombatFighter, rule damageHealRule, directKills int) bool {
	if rule.Cond == damageHealCondSelfBelowHalf {
		if actor == nil || actor.IsDead || actor.MaxHP <= 0 {
			return false
		}
		th := rule.ThresholdPct / 100.0
		if th <= 0 {
			return false // 阈值未解析 ⇒ fail-closed，不猜 50%
		}
		// 严格「低于」：恰好等于阈值不触发（与既有 AnyAllyBelowHalf 同口径）。
		return float64(actor.HP) < th*float64(actor.MaxHP)
	}
	return e.t37ConditionMetLocked(actor, rule.Cond, directKills)
}

// t37ConditionMetLocked 条件条款求值：只用引擎现成的状态/事件，不新造协议。
func (e *CombatEngine) t37ConditionMetLocked(actor *CombatFighter, cond damageHealCondition, directKills int) bool {
	switch cond {
	case damageHealCondNone:
		return true
	case damageHealCondKill:
		return directKills > 0
	case damageHealCondAnyAllyBelowHalf:
		team := e.teamForSideLocked(actor.Side)
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead || f.MaxHP <= 0 {
				continue
			}
			if float64(f.HP) < 0.5*float64(f.MaxHP) {
				return true
			}
		}
	}
	// damageHealCondSelfBelowHalf 需要阈值，由 t37RuleConditionMetLocked 处理。
	return false
}
