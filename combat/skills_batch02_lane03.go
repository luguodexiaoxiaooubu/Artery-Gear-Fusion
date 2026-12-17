package combat

// skills_batch02_lane03：第二批组03（5 位战姬）原文明示但此前无真实消费者的战斗条款。
//
// 【归属（CONTRACTS.md B02-G03，skillInfo 逐字）】
//
//	10000020 重锤兔托尼   15002001 / 15002002 / 15002003（觉醒 15002004；无专武）
//	10000021 黑蝎特斐尔   15002101 / 15002102 / 15002103（觉醒 15002104；专武 1021 链 15002102→111→112→113→114）
//	10000023 掌控卡罗琳   15002301 / 15002302 / 15002303（觉醒 15002304；无专武）
//	10000024 长吻鳄格里尔 15002401 / 15002402 / 15002403（觉醒 15002404；无专武）
//	10000025 喷射猛禽米尔维斯 15002501 / 15002502 / 15002503（觉醒 15002504；专武 1025 链 15002504→111→112→113→114）
//
// 【本文件的判定纪律】
//   - 数值/概率/持续/回合数一律从该技能该等级的 exact-level 原文解析（t144ExactTexts，
//     合法等级 + 精确原文），解析不到即 fail-closed，绝不套用别级或别技能的数字；
//   - 状态/属性不写死 stateID：一律走 ActiveBuffSpecsForSkill / BuffstateData 语义族；
//   - 每条子句只在唯一真实时点消费一次，并写明该时点为什么是它（不新开第二套时序）；
//   - 与既有消费者互斥/让位时显式登记，绝不双扣。
//
// 【已由既有消费者覆盖、本文件不再重复的条款（复核结论见 REPORT.md 逐人台账）】
//   - 15002002/15002004 概率+持续（batch7_state_prob_dur_t214）
//   - 15002003/15002103/15002104/1500240x/15002503 的 Desc2 状态（active_buffs 通用管线 + t214）
//   - 15002101「为自身恢复造成伤害量 N%」（t31 by_damage 回血）
//   - 15002301 暴击 → 自身全部技能 CD -N（crit_cd_t213）
//   - 15002302 暴击 → 50..75% 追加「光线裂解」（trigger_crit_t50 组 7）
//   - 15002502/15002504/15002511-14 击杀 → 重置该技能 CD（kill_family_t47 组 3/14 + engine_skill 硬编码）
//   - 15002501「50..65% 命中率下降 2 回合」（t214）
//   - 15002503「70..85% 防御力下降 2 回合 / 85..100% 宕机 1 回合」（t214）

import (
	"log"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/pb"
	"server/skilltext"
)

type l03ParseCacheKey struct {
	key  combatSkillTextParseKey
	kind string
}

type l03AccUpCacheKey struct {
	mgr     *config.ConfigManager
	descTbl *skilltext.DescTable
	epoch   [4]uintptr
}

type l03FloatBool struct {
	v  float64
	ok bool
}

type l03IntBool struct {
	v  int32
	ok bool
}

type l03HitAtkUpResult struct {
	pct float64
	max int32
	ok  bool
}

type l03NamedCDResult struct {
	name string
	n    int32
	ok   bool
}

type l03EmbeddedPassiveResult struct {
	every int32
	dur   int32
	name  string
	ok    bool
}

type l03CarolineResult struct {
	pick int32
	cd   int32
	ok   bool
}

var (
	l03StunGrantIDsCache    sync.Map // combatSkillEpochParseKey -> map[int32]bool
	l03StunOnlyPayloadCache sync.Map // combatSkillEpochParseKey -> bool
	l03AccUpStateCache      sync.Map // l03AccUpCacheKey -> l03IntBool
	l03SkillTextSpecCache   sync.Map // l03ParseCacheKey -> typed result
)

func cloneInt32BoolMap(src map[int32]bool) map[int32]bool {
	if len(src) == 0 {
		return nil
	}
	cp := make(map[int32]bool, len(src))
	for k, v := range src {
		cp[k] = v
	}
	return cp
}

// ---------------------------------------------------------------------------
// 归属名单（灰度面：置空即回滚全部组03 新增消费）
// ---------------------------------------------------------------------------

const (
	l03TonyStunSkill int32 = 15002003 // 叫醒服务（全体眩晕 + 成功添加时追加回合）
	l03TonyS1        int32 = 15002001 // 震荡锤（眩晕时额外击退）
	l03GrierPassive  int32 = 15002402 // 燃风鼓舞（攻击命中增加目标最大生命值 N% 伤害）
	l03MilvisJudge   int32 = 15002503 // 猛禽的审判（状态命中上升时清增益 + 推进自身 30%）
)

// l03PerDebuffDamageSkills 是「目标每有 1 个减益状态，伤害提升 N%」的组03 技能。
// 15002501/15002512/15002513/15002514 逐级原文与 15022202 同一句式，但 N 只从各自
// exact-level 原文取（见 l03PerDebuffDamagePct），不借用 t138 的表。
var l03PerDebuffDamageSkills = map[int32]bool{
	// B03-G04 续接：15007004（黑月骑士维多利亚 S3 觉醒）原文「…目标每有 1 个减益状态，
	// 伤害提升 20%，并造成〈眩晕〉…」与组03 同一句式 ⇒ 走**同一个**乘区与解析器
	// （l03PerDebuffDamagePct 逐级取各自原文，不借用组03 的 10%）。
	15007004: true,
	15002501: true,
	15002512: true,
	15002513: true,
	15002514: true,
}

// l03KeepsDowntimeSkills 是组03 里原文逐字写「不会使攻击目标解除宕机状态」的技能。
//
// 逐级实测（t144ExactTexts 全等级扫描）：15002501/502/504/511/512/513/514 的**每一级**
// 原文都含该句；**15002503「猛禽的审判」不含**（它的原文只有清增益 + 伤害 + 防御力下降 +
// 宕机 + 自推条，没有该例外句）。因此 503 不在名单里 —— 这是按原文核出来的差异，
// 不是遗漏；把它写进名单会让「猛禽的审判」意外变成不解宕机。
var l03KeepsDowntimeSkills = map[int32]bool{
	15002501: true,
	15002502: true,
	15002504: true,
	15002511: true,
	15002512: true,
	15002513: true,
	15002514: true,
}

// l03StunGrantStateIDs 返回该技能该等级 Desc2 里「眩晕」语义族的状态 id 集合。
// 判据不写死 id：BuffstateData.bsInfluence == 5102（眩晕族），与 h05HasStun 同口径。
func l03StunGrantStateIDs(ovID, level int32) map[int32]bool {
	key, valid := combatSkillEpochKey(ovID, level)
	if !valid {
		return nil
	}
	if v, hit := l03StunGrantIDsCache.Load(key); hit {
		return cloneInt32BoolMap(v.(map[int32]bool))
	}
	out := map[int32]bool{}
	for _, sp := range ActiveBuffSpecsForSkill(ovID, level) {
		if meta, ok := cachedBuffStateMeta(key.mgr, sp.StateID); ok && meta.influence == BuffInfluenceStun {
			out[sp.StateID] = true
		}
	}
	if len(out) == 0 {
		out = nil
	}
	l03StunGrantIDsCache.Store(key, out)
	return cloneInt32BoolMap(out)
}

// l03HasStunOnlyPayload 报告该技能该等级 Desc2 是否「只有眩晕」——只有这种形态下
// applied>0 才能等价成「眩晕成功添加」。含其它类型 spec 时不可用该等价（返回 false）。
func l03HasStunOnlyPayload(ovID, level int32) bool {
	key, valid := combatSkillEpochKey(ovID, level)
	if !valid {
		return false
	}
	if v, hit := l03StunOnlyPayloadCache.Load(key); hit {
		return v.(bool)
	}
	specs := ActiveBuffSpecsForSkill(ovID, level)
	res := len(specs) > 0
	for _, sp := range specs {
		meta, ok := cachedBuffStateMeta(key.mgr, sp.StateID)
		if !ok || meta.influence != BuffInfluenceStun {
			res = false
			break
		}
	}
	l03StunOnlyPayloadCache.Store(key, res)
	return res
}

// reL03StunExtraTurn 最小必要原句模板（原文「成功添加〈眩晕〉状态时赋予自身〈追加回合〉」）。
// 标记符号（〈〉）在 strip 后已统一，故只认裸词序。
var reL03StunExtraTurn = regexp.MustCompile("成功添加\\s*[〈「]?\\s*眩晕\\s*[〉」]?\\s*状态时赋予自身\\s*[〈「]?\\s*追加回合\\s*[〉」]?")

// l03TextHasStunExtraTurn 该技能该等级原文是否逐字含「成功添加〈眩晕〉状态时赋予自身〈追加回合〉」。
func l03TextHasStunExtraTurn(ovID, level int32) bool {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "stunExtraTurn"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
	for _, text := range t144ExactTexts(ovID, level) {
		if reL03StunExtraTurn.MatchString(text) {
			found = true
			break
		}
	}
	l03SkillTextSpecCache.Store(ck, found)
	return found
}

// l03TonyStunExtraTurnLocked 15002003「成功添加〈眩晕〉状态时赋予自身〈追加回合〉」的真实消费。
// stunLanded 是本次施放「眩晕 spec 真实落地」的事实（由 applyActiveSkillBuffsLocked 的
// 实际返回值折算），不是文本推断。返回是否真的入队。
func (e *CombatEngine) l03TonyStunExtraTurnLocked(actor *CombatFighter, sk *CombatSkill, stunLanded bool) bool {
	if e == nil || actor == nil || sk == nil || actor.IsDead {
		return false
	}
	if sk.OverviewID != l03TonyStunSkill || sk.IsPassive {
		return false
	}
	if !stunLanded {
		return false
	}
	if !l03TextHasStunExtraTurn(sk.OverviewID, sk.SkillLevel) {
		return false
	}
	before := len(e.extraTurnQueue)
	e.t39QueueExtraTurnLocked(actor)
	if len(e.extraTurnQueue) == before {
		return false
	}
	log.Printf("[COMBAT] b02-lane03 15002003 眩晕成功添加 => 自身追加回合 battleId=%d side=%s pos=%d lv=%d",
		e.BattleID, actor.Side, actor.Position, sk.SkillLevel)
	return true
}

// reL03StunExtraKnock 原文「当目标处于〈眩晕〉状态时，额外击退目标行动条 N%」。
var reL03StunExtraKnock = regexp.MustCompile("目标处于\\s*[〈「]?\\s*眩晕\\s*[〉」]?\\s*状态时\\s*[，,]?\\s*额外击退目标行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")

// l03StunExtraKnockPct 返回条件追加击退比例（0.10 = 10%）。缺句/越界 ⇒ ok=false。
func l03StunExtraKnockPct(ovID, level int32) (float64, bool) {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "stunExtraKnock"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03FloatBool)
		return res.v, res.ok
	}
	var res l03FloatBool
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03StunExtraKnock.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil || v <= 0 || v > 100 {
			res = l03FloatBool{}
			break
		}
		res = l03FloatBool{v: v / 100.0, ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l03TonyStunExtraKnockLocked 15002001 第二句的条件追加击退。只在目标（本次实际命中的
// 单体目标）结算后仍处于眩晕（bsInfluence 5102 族）时生效。返回累计击退比例（日志/用例用）。
func (e *CombatEngine) l03TonyStunExtraKnockLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) float64 {
	if e == nil || actor == nil || sk == nil || actor.IsDead || sk.IsPassive {
		return 0
	}
	if sk.OverviewID != l03TonyS1 {
		return 0
	}
	pct, ok := l03StunExtraKnockPct(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 {
		return 0
	}
	applied := 0.0
	for _, tgt := range targets {
		if tgt == nil || tgt.IsDead || tgt.Side == actor.Side {
			continue
		}
		if !h05HasStun(tgt) {
			continue
		}
		e.addProceedingLocked(tgt, -float32(pct))
		applied += pct
		log.Printf("[COMBAT] b02-lane03 15002001 眩晕额外击退 battleId=%d target=%s%d pct=%.3f",
			e.BattleID, tgt.Side, tgt.Position, pct)
	}
	return applied
}

// ---------------------------------------------------------------------------
// 2) 15002402「攻击命中时会增加目标最大生命值的 N% 的伤害」（被动，pos=2）
// ---------------------------------------------------------------------------
//
// 原文（L1..L5：1.1 / 1.7 / 2.3 / 3.2 / 4；L6 回落 1.1）：
//
//	格里尔的攻击命中时会增加目标最大生命值的 1.1% 的伤害。
//
// 为什么此前不下发：skilltext.TargetHPMixedFor 只认「造成 A% 攻击力 + B% 目标生命值」
// 这种单实例完整公式；本句没有攻击力项、也没有「造成…伤害」句式，而是「增加…的伤害」
// —— 是附加在既有伤害上的固定项，属于不同语义（TargetHPMixedFor 走 THNoFormula 分支）。
//
// 口径：值取原文百分比 × 目标有效最大生命值（EffectiveMaxHP），与 51300001
// 「攻击时增加目标最大生命值的 1.5%~3% 的伤害」同一 attach 语义与同一基量口径；
// 加成是加算到本次命中伤害上（不是乘区），因此与 51300001 并列、在护盾吸收之前。
//
// 时点：engine_skill.go 逐目标段值汇总之后、51300001 的同一位置（dmgWeapon 赋值之前），
// 因为此处 dmg 已经是「本次命中对该目标的伤害量」，附加项直接加在它上面即符合
// 「增加…的伤害」；减伤/封顶/护盾全部在其后，不会被绕过。

// reL03PassiveMaxHPDamage 原文「攻击命中时会增加目标最大生命值的 N% 的伤害」。
var reL03PassiveMaxHPDamage = regexp.MustCompile("攻击命中时会增加目标最大生命值的\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*的伤害")

// l03PassiveMaxHPDamagePct 返回该技能该等级原文的目标最大生命值百分比（0.011 = 1.1%）。
func l03PassiveMaxHPDamagePct(ovID, level int32) (float64, bool) {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "passiveMaxHP"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03FloatBool)
		return res.v, res.ok
	}
	var res l03FloatBool
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03PassiveMaxHPDamage.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil || v <= 0 || v > 100 {
			res = l03FloatBool{}
			break
		}
		res = l03FloatBool{v: v / 100.0, ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l03GrierPassiveSkill 返回持有者身上 15002402 被动的技能槽（没有则 nil）。
func l03GrierPassiveSkill(f *CombatFighter) *CombatSkill {
	return t12SkillByOverview(f, l03GrierPassive)
}

// l03GrierHitMaxHPDamage 本次命中应附加的「目标最大生命值 N%」伤害量。
// 只在攻击者是 15002402 持有者时返回 >0；数值只来自原文。
func l03GrierHitMaxHPDamage(actor, target *CombatFighter) int32 {
	if actor == nil || target == nil || actor.IsDead || target.IsDead {
		return 0
	}
	sk := l03GrierPassiveSkill(actor)
	if sk == nil || !sk.IsPassive {
		return 0
	}
	pct, ok := l03PassiveMaxHPDamagePct(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 {
		return 0
	}
	maxHP := target.EffectiveMaxHP()
	if maxHP <= 0 {
		return 0
	}
	bonus := int32(float64(maxHP) * pct)
	if bonus < 0 {
		return 0
	}
	return bonus
}

// ---------------------------------------------------------------------------
// 3) 150025xx「目标每有 1 个减益状态，伤害提升 N%」
// ---------------------------------------------------------------------------
//
// 原文（15002501 L1..L6、15002512/513/514 L1..L6 逐字同句）：
//
//	…对单体/全体敌方目标造成 X% 攻击力的伤害，目标每有 1 个减益状态，伤害提升 10%。
//
// 为什么此前不下发：TargetHPMixedFor 只认目标生命值混合项；这句是每层减益增伤，
// 与 t138 的 15022202 同句式但不在同一名单（t138 只接 15022202/205/206）。
//
// 口径（与 t138Amp222 同乘区语义）：乘区 = 1 + 每层% × 目标当前减益数，
// 减益数走 t35DebuffCount（bsType==2 结构化口径，与 t351/t138 同源）。
// 位置：逐目标乘在本次命中伤害上，因为原文主语是「目标每有 1 个减益状态」——逐目标成立。

// reL03PerDebuffDamage 原文「目标每有 N 个减益状态，伤害提升 M%」。
var reL03PerDebuffDamage = regexp.MustCompile("目标每有\\s*([0-9]+)\\s*个减益状态\\s*[，,]?\\s*伤害提升\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")

// l03PerDebuffDamagePct 返回该技能该等级原文的「每层减益增伤百分点」（10 => 每层 +10%）。
// 「每有 N 个」里的 N 全表实测为 1；若不是 1 则按 N 归一（每 N 个一层），不猜。
func l03PerDebuffDamagePct(ovID, level int32) (float64, bool) {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "perDebuff"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03FloatBool)
		return res.v, res.ok
	}
	var res l03FloatBool
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03PerDebuffDamage.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		per, err1 := strconv.Atoi(m[1])
		pct, err2 := strconv.ParseFloat(m[2], 64)
		if err1 != nil || err2 != nil || per <= 0 || pct <= 0 || pct > 1000 {
			res = l03FloatBool{}
			break
		}
		res = l03FloatBool{v: pct / float64(per), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l03PerDebuffDamageMultiplier 返回该技能该等级对给定目标的每减益增伤乘区（无则 1.0）。
func l03PerDebuffDamageMultiplier(sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || target == nil || sk.IsPassive || !l03PerDebuffDamageSkills[sk.OverviewID] {
		return 1.0
	}
	pct, ok := l03PerDebuffDamagePct(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 {
		return 1.0
	}
	n := t35DebuffCount(target)
	if n <= 0 {
		return 1.0
	}
	return 1.0 + pct/100.0*float64(n)
}

// ---------------------------------------------------------------------------
// 4) 150025xx「不会使攻击目标解除宕机状态」
// ---------------------------------------------------------------------------
//
// 原文（米尔维斯 S1/S2/S3、觉醒 S3、专武四段全部逐字含此句）：
//   「…。不会使攻击目标解除宕机状态。」
//
// HelpData 100202 的宕机规则是「受到伤害时解除」。本句是该技能自己的例外：
// 本次伤害不得解除目标的宕机。既有 T351KeepsDowntime（skill_fire_extension_t351.go）
// 只覆盖火力延伸 7 技能 + 压制攻势 S1 + 爆裂核心 303/304；米尔维斯全族从未接入。
//
// 这里不改 T351KeepsDowntime（那会把组03 的语义塞进另一任务的灰度名单），
// 而是提供同一 hook 位（engine_skill.go removeDowntimeOnDamageLocked 的守卫）的
// 组03 谓词，二者取或；判据仍逐条来自原文，不按 hero id 猜。

// reL03KeepsDowntime 原文「不会使攻击目标解除宕机状态」。
var reL03KeepsDowntime = regexp.MustCompile("不会使攻击目标解除宕机状态")

// l03KeepsDowntime 报告该技能该等级的原文是否写「不会使攻击目标解除宕机状态」。
// 名单内 8 个 id 每一级原文都含此句（见 REPORT 逐级取证）；原文缺失时返回 false
// 以免在文本通道故障时静默改变宕机语义。
func l03KeepsDowntime(sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive || !l03KeepsDowntimeSkills[sk.OverviewID] {
		return false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "keepsDowntime"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
	for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
		if reL03KeepsDowntime.MatchString(text) {
			found = true
			break
		}
	}
	l03SkillTextSpecCache.Store(ck, found)
	return found
}

// ---------------------------------------------------------------------------
// 5) 15002503「自身处于状态命中上升状态时，清除全体敌方目标 N 个增益状态」+「推进自身行动条 M%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L6 逐字同构）：
//
//	米尔维斯从高空发动攻击，自身处于状态命中上升状态时，清除全体敌方目标 1 个增益状态，
//	其后对全体敌方目标造成 111.3% 攻击力的伤害，有 70% 的概率对目标造成〈防御力下降〉的
//	状态，持续 2 回合；有 85% 的概率对目标造成〈宕机〉状态，持续 1 回合；推进自身行动条 30%。
//
// (a) 清除增益：条件载体 = 施法者身上是否持 bsInfluence==10 的「状态命中上升」族状态
//     （BuffstateData 50000389 等，与 t351/t19 同一语义族；不写死单行 id，用影响族判定）。
//     个数从原文解析（reL03CleanseGain）。清除走唯一既有通道
//     ExecuteDispelLocked(target, 1=强化, count)，因此 11001 表现/记录与既有驱散完全一致。
//     时点：本次施放的段前 —— 原文「…清除…，其后对全体敌方目标造成…伤害」，
//     「其后」明确把伤害排在清除之后；落地在 applyActiveSkillBuffsLocked 之前，
//     与原文顺序一致，且不影响伤害数值链（清增益不改攻击/防御/倍率）。
// (b) 推进自身 M%：条件词「状态命中上升时」只辖前半句；后半句「；推进自身行动条 30%」
//     与伤害并列。SelfGaugePushFor 因同句条件词整句拒收（实测 ok=false），故按原文
//     结构单独解析，累加进 postActionProceeding（与 t103/t113 同一注入点）。

// l03MilvisAccUpInfluence 是「状态命中上升」的 bsInfluence 值。
//
// 取证：BuffstateData 50000389/50000390/50000391/50000392/40102104/40102105/40400001/
// 50025220 等 14 行全部 bsInfluence==10、buffItemShow==50999010，而
// I18n Itemshow_name_50999010 == 「状态命中上升」。⇒ 该状态的语义键是 influence 10，
// 不是 buffeff 系的 5003（5003 是 BuffeffectData.beInfluence 的另一套 id 空间，不可混用）。
// 判据同时要求 itemshow 名为「状态命中上升」，避免把同 influence 的别的族算进来。
const l03MilvisAccUpInfluence int32 = 10

// l03MilvisHoldsAccUp 施法者是否处于「状态命中上升」状态。
func l03MilvisHoldsAccUp(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		cfg, ok := cachedBuffStateConfig(mgr, b.StateID)
		if !ok || cfg == nil {
			continue
		}
		if cfg.Influence != l03MilvisAccUpInfluence {
			continue
		}
		// 同名复核：influence 10 的行 itemshow 均为 50999010「状态命中上升」；
		// 名字通道缺失时按 influence 族放行（与 t317 状态名反查同一 fail-open 口径）。
		if name, ok := skilltext.ItemShowName(cfg.ItemShow); ok && name != "" {
			if name != "状态命中上升" {
				continue
			}
		}
		return true
	}
	return false
}

// reL03CleanseGain 原文「清除全体敌方目标 N 个增益状态」。
var reL03CleanseGain = regexp.MustCompile("清除全体敌方目标\\s*([0-9]+)\\s*个增益状态")

// l03CleanseGainCount 返回该技能该等级原文的「清除 N 个增益状态」的 N（缺句/越界 => ok=false）。
func l03CleanseGainCount(ovID, level int32) (int, bool) {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "cleanseGain"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03IntBool)
		return int(res.v), res.ok
	}
	var res l03IntBool
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03CleanseGain.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 || n > 10 {
			res = l03IntBool{}
			break
		}
		res = l03IntBool{v: int32(n), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return int(res.v), res.ok
}

// reL03SelfGaugeA/B 取「；推进自身行动条 N%」这类独立子句（两种原文语序）。
var (
	reL03SelfGaugeA = regexp.MustCompile("^推进自身行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reL03SelfGaugeB = regexp.MustCompile("^推进自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*的?行动条")
)

// l03MilvisSelfGaugePct 返回「；推进自身行动条 N%」的比例（0.30 = 30%）。
// 只在独立子句（按 ；/; /。/换行 切分后以「推进自身」开头）里取数，绝不从带条件的整句里抓。
func l03MilvisSelfGaugePct(ovID, level int32) (float64, bool) {
	if ovID != l03MilvisJudge {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "milvisGauge"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03FloatBool)
		return res.v, res.ok
	}
	var res l03FloatBool
outer:
	for _, text := range t144ExactTexts(ovID, level) {
		for _, clause := range strings.FieldsFunc(text, func(r rune) bool {
			return r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
		}) {
			c := strings.TrimSpace(clause)
			for _, re := range []*regexp.Regexp{reL03SelfGaugeA, reL03SelfGaugeB} {
				m := re.FindStringSubmatch(c)
				if m == nil {
					continue
				}
				v, err := strconv.ParseFloat(m[1], 64)
				if err != nil || v <= 0 || v > 100 {
					res = l03FloatBool{}
					break outer
				}
				res = l03FloatBool{v: v / 100.0, ok: true}
				break outer
			}
		}
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l03MilvisCleanseGainsLocked 15002503 的段前清增益。返回实际被清除的增益条目数。
func (e *CombatEngine) l03MilvisCleanseGainsLocked(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || actor == nil || sk == nil || actor.IsDead || sk.IsPassive {
		return 0
	}
	if sk.OverviewID != l03MilvisJudge {
		return 0
	}
	if !l03MilvisHoldsAccUp(actor) {
		return 0
	}
	n, ok := l03CleanseGainCount(sk.OverviewID, sk.SkillLevel)
	if !ok || n <= 0 {
		return 0
	}
	cleaned := 0
	for _, pos := range combatPositions() {
		var foe *CombatFighter
		if actor.Side == SideEnemy {
			foe = e.Players[pos]
		} else {
			foe = e.Enemies[pos]
		}
		if foe == nil || foe.IsDead {
			continue
		}
		// targetType=1（解除强化）与 ParseDispelSpecFromDesc 的「清除…增益状态」同口径，
		// 个数取原文 N。
		if removed := e.ExecuteDispelLocked(foe, 1, n); len(removed) > 0 {
			cleaned += len(removed)
		}
	}
	if cleaned > 0 {
		log.Printf("[COMBAT] b02-lane03 15002503 状态命中上升 => 清除全体敌方增益 battleId=%d pos=%d n=%d lv=%d",
			e.BattleID, actor.Position, cleaned, sk.SkillLevel)
	}
	return cleaned
}

// l03MilvisSelfGauge 15002503「；推进自身行动条 N%」的比例（无则 0）。
func l03MilvisSelfGauge(sk *CombatSkill) float64 {
	if sk == nil || sk.IsPassive || sk.OverviewID != l03MilvisJudge {
		return 0
	}
	pct, ok := l03MilvisSelfGaugePct(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 || pct > 1.0 {
		return 0
	}
	return pct
}

// ---------------------------------------------------------------------------
// 6) 15002102 族（含专武 15002111-114）
//    「受到攻击时增加 N 能量值」+「受到攻击时，增加自身 P% 攻击力，最多叠加 M 次，
//      自身使用攻击技能后重新叠加」
// ---------------------------------------------------------------------------
//
// 原文（15002102 L1..L6 与专武 111/112/113/114 逐字同构）：
//
//	战斗让特斐尔更加狂热，受到攻击时增加 5 能量值并有 10% 的概率使自身获得〈追加回合〉；
//	该技能有 3 回合冷却。受到攻击时，增加自身 10% 攻击力，最多叠加 5 次，
//	自身使用攻击技能后重新叠加。
//
// 三个子句的归属：
//   - 「受到攻击时增加 N 能量值」→ 本文件新增（既有 energy_text_t35.go 只覆盖「击杀…获得」，
//     heroBatch06ShuraOnHitCPLocked 只覆盖 15004603 族的**消耗**）；
//   - 「有 P% 的概率使自身获得〈追加回合〉」→ 既有 t296 reT296ExtraTurn 已覆盖同措辞
//     （「受到攻击时有 N% 的概率使自身获得追加回合」），本文件不重复；
//   - 「增加自身 P% 攻击力，最多叠加 M 次，自身使用攻击技能后重新叠加」→ 本文件新增。
//
// 为什么用「层数 + EffectiveAtk 乘区」而不是 buff：原文没有状态名（不是〈攻击力上升〉），
// 也没有 Desc2 载体，且语义是「受击累加、自家攻击技能后清零」的派生量，与
// t11302AtkScale / T226DownStatStacks 同族（派生字段 + EffectiveAtk 乘区），
// 不伪造 BuffstateData 行、不进 f.Buffs 污染下发列表。

// l03AtkStackSkills 是「受到攻击时增加自身 P% 攻击力，最多叠加 M 次」的组03 名单
// （15002102 基础 + 专武 1021 的 4 个等级段）。
var l03AtkStackSkills = map[int32]bool{
	15002102: true,
	15002111: true,
	15002112: true,
	15002113: true,
	15002114: true,
}

var (
	reL03HitAtkUp = regexp.MustCompile("受到攻击时\\s*[，,]?\\s*增加自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力\\s*[，,]\\s*最多叠加\\s*([0-9]+)\\s*次")
	reL03HitCP    = regexp.MustCompile("受到攻击时增加\\s*([0-9]+)\\s*能量值")
)

// l03HitAtkUpSpec 返回该技能该等级「受击叠攻击」的（每层百分比, 最大层数）。
func l03HitAtkUpSpec(ovID, level int32) (float64, int32, bool) {
	if !l03AtkStackSkills[ovID] {
		return 0, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "hitAtkUp"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03HitAtkUpResult)
		return res.pct, res.max, res.ok
	}
	var res l03HitAtkUpResult
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03HitAtkUp.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		pct, err1 := strconv.ParseFloat(m[1], 64)
		max, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil || pct <= 0 || pct > 100 || max <= 0 || max > 99 {
			res = l03HitAtkUpResult{}
			break
		}
		res = l03HitAtkUpResult{pct: pct, max: int32(max), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.pct, res.max, res.ok
}

// l03HitCPValue 返回该技能该等级「受到攻击时增加 N 能量值」的 N。
func l03HitCPValue(ovID, level int32) (int32, bool) {
	if !l03AtkStackSkills[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "hitCP"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03IntBool)
		return res.v, res.ok
	}
	var res l03IntBool
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03HitCP.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 || n > 999 {
			res = l03IntBool{}
			break
		}
		res = l03IntBool{v: int32(n), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l03AtkStackHolder 返回持有「受击叠攻击」被动/技能的单位技能槽（无则 nil）。
func l03AtkStackHolder(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	var slotBuf [16]int32
	for _, slot := range combatSortedSkillSlotsInto(f, slotBuf[:0]) {
		sk := f.Skills[slot]
		if sk == nil {
			continue
		}
		if l03AtkStackSkills[sk.OverviewID] {
			return sk
		}
	}
	return nil
}

// l03OnAttackedStackLocked 受击时：充能 + 叠攻击层数。
// 由 t12OnHitTriggersLocked 同一时点派发（真实命中、目标存活、异阵营），
// 与 t296 的「受到攻击时有 N% 概率获得追加回合」完全同域。
func (e *CombatEngine) l03OnAttackedStackLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || victim.IsDead || attacker == nil {
		return
	}
	if victim.Side == attacker.Side {
		return
	}
	sk := l03AtkStackHolder(victim)
	if sk == nil {
		return
	}
	if n, ok := l03HitCPValue(sk.OverviewID, sk.SkillLevel); ok && n > 0 {
		if gained := e.t35AddCPLocked(victim, n); gained > 0 {
			log.Printf("[COMBAT] b02-lane03 15002102 受击充能 battleId=%d holder=%s%d +%d cp=%d",
				e.BattleID, victim.Side, victim.Position, gained, victim.CP)
		}
	}
	pct, max, ok := l03HitAtkUpSpec(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 || max <= 0 {
		return
	}
	if victim.L03AtkUpStacks < max {
		victim.L03AtkUpStacks++
	}
	victim.L03AtkUpPctMilli = int32(pct*1000) * victim.L03AtkUpStacks
}

// l03ResetAtkStacksOnAttackLocked 自身使用攻击技能后重新叠加（层数归零）。
// 与 T11302「自身攻击技能后清零」同一时点域（常规施放收尾），额外行动不清零。
func (e *CombatEngine) l03ResetAtkStacksOnAttackLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive {
		return
	}
	if sk.Heals || len(sk.Rates) == 0 {
		return
	}
	if l03AtkStackHolder(actor) == nil {
		return
	}
	actor.L03AtkUpStacks = 0
	actor.L03AtkUpPctMilli = 0
}

// L03AtkStackStateForTest 只读暴露当前叠层（供定向用例断言「受击叠加 + 攻击后清零」）。
func L03AtkStackStateForTest(f *CombatFighter) (int32, int32) {
	if f == nil {
		return 0, 0
	}
	return f.L03AtkUpStacks, f.L03AtkUpPctMilli
}

// ---------------------------------------------------------------------------
// 7) 15002102 族「受到攻击时增加 N 能量值并有 P% 的概率使自身获得〈追加回合〉」
// ---------------------------------------------------------------------------
//
// 原文（15002102 L1..L6 与专武 15002111-114）：
//
//	战斗让特斐尔更加狂热，受到攻击时增加 5 能量值并有 10% 的概率使自身获得〈追加回合〉；
//	该技能有 3 回合冷却。…
//
// 为什么既有 t296 的 reT296ExtraTurn 接不到：它的模板是
// 「受到攻击时有 N% 概率使自身获得追加回合」——要求「受到攻击时」直接紧跟数字。本句在
// 中间夹了「增加 5 能量值并有」，整句匹配失败（实测 reT296ExtraTurn 对本句无命中）。
// 因此这里按本句的**完整结构**另取一次，且只在「受击」这一真实事件上掷骰。

// reL03HitExtraTurn 原文「受到攻击时增加 N 能量值并有 P% 的概率使自身获得〈追加回合〉」。
var reL03HitExtraTurn = regexp.MustCompile("受到攻击时增加\\s*[0-9]+\\s*能量值并有\\s*([0-9]+)\\s*%\\s*的?概率使自身获得\\s*[〈「]?\\s*追加回合\\s*[〉」]?")

// l03HitExtraTurnProb 返回该技能该等级「受击 P% 概率获得追加回合」的 P。缺句 => ok=false。
func l03HitExtraTurnProb(ovID, level int32) (int32, bool) {
	if !l03AtkStackSkills[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "hitExtraTurn"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03IntBool)
		return res.v, res.ok
	}
	var res l03IntBool
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03HitExtraTurn.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		p, err := strconv.Atoi(m[1])
		if err != nil || p <= 0 || p > 100 {
			res = l03IntBool{}
			break
		}
		res = l03IntBool{v: int32(p), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l03TefelHitExtraTurnLocked 受击概率追加回合。与充能/叠层同一时点（真实命中、异阵营），
// 概率逐级从原文取；queueExtraTurnDedupLocked 自身去重 + 5115 禁制门，触发演出走
// Skillsum 11002120 / Skillbranch 13002120 的 SPSKILL(5) 舞台（11026 落在该舞台 postbe）。
func (e *CombatEngine) l03TefelHitExtraTurnLocked(victim *CombatFighter, sk *CombatSkill) bool {
	if e == nil || victim == nil || victim.IsDead || sk == nil || sk.CurrentCD > 0 {
		return false
	}
	prob, ok := l03HitExtraTurnProb(sk.OverviewID, sk.SkillLevel)
	if !ok || prob <= 0 {
		return false
	}
	if prob < 100 && !e.rollActiveBuffProbabilityLocked(victim, prob, "teffel:hit-extra-turn", 0) {
		return false
	}
	if !e.queueExtraTurnDedupLocked(victim) {
		return false
	}
	if sk.Cooldown > 0 {
		sk.CurrentCD = sk.Cooldown
		if entry := buildCdlistEntry(victim, sk, e.Players, e.Enemies); entry != nil {
			e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
		}
	}
	sumID, branchID := sk.SumID, sk.BranchID
	if sumID <= 0 || branchID <= 0 {
		sumID, branchID, _, _ = resolveDisplaySkillSpec(victim, sk.OverviewID, sk.SkillLevel)
	}
	if sumID > 0 && branchID > 0 {
		triggerStage := &pb.CombatStageDataBag{
			Stageparam:    proto.Int32(5),
			Actside:       proto.String(string(victim.Side)),
			Actpos:        proto.Int32(victim.Position),
			Skillsumid:    proto.Int32(sumID),
			Skillbranchid: proto.Int32(branchID),
			Skillovid:     proto.Int32(sk.OverviewID),
			Targetlist:    []*pb.TargetUnitDataBag{},
			Deathlist:     []*pb.CombatDeathDataBag{},
			Alivelist:     []*pb.CombatUnitDataBag{},
			Battleid:      proto.Int32(e.BattleID),
			Waveindex:     proto.Int32(e.Wave),
			Supportparam:  proto.Int32(0),
			Supportpt:     proto.Int32(e.supportPt),
			Actorcp:       proto.Int32(victim.CP),
		}
		if !e.isProloguePresentationSuppressedLocked() {
			attachBuffEffects(triggerStage, fStagePostBE, []buffEffectWire{{
				Side: string(victim.Side), Pos: victim.Position, EffectID: ExtraRoundEffectID(),
			}})
		}
		e.pendingExtraStages = append(e.pendingExtraStages, triggerStage)
	} else {
		e.queueBuffEffectLocked(buffEffectWire{
			Side: string(victim.Side), Pos: victim.Position, EffectID: ExtraRoundEffectID(),
		})
	}
	log.Printf("[COMBAT] b02-lane03 15002102 受击概率追加回合 battleId=%d holder=%s%d p=%d sum=%d branch=%d",
		e.BattleID, victim.Side, victim.Position, prob, sumID, branchID)
	return true
}

// ---------------------------------------------------------------------------
// 8) 15002513 / 15002514「释放技能时，使「猛禽的审判」的冷却时间减少 N 回合」
// ---------------------------------------------------------------------------
//
// 原文（15002513/514 L1..L6 逐字同构，紧接在「不会使攻击目标解除宕机状态」之后）：
//
//	…不会使攻击目标解除宕机状态。释放技能时，使「猛禽的审判」的冷却时间减少 1 回合。
//
// 为什么既有消费者接不到：
//   - t173 的 reT173NamedCD 要求「有 N% 的概率减少「X」冷却时间 M 回合」——本句**没有概率词**，
//     且动词顺序是「使「X」的冷却时间减少 M 回合」（t173 只认「减少「X」冷却时间」）；
//   - t47 的具名减 CD 名单只有 15007703/15007783，不含 513/514。
// 因此整句此前无消费者（实测 T173NamedCDForTest(15002513, lv) 全级 ok=false）。
//
// 具名解析走 skilltext.SkillOverviewsByExactName（I18n 技能名 → overviewID，与 t173 的
// 名称→id 反查同族），解析不到即 fail-closed，不猜 id。减少的量逐级从原文取。

// reL03NamedCDByCast 原文「释放技能时，使「X」的冷却时间减少 N 回合」。
var reL03NamedCDByCast = regexp.MustCompile("释放技能时\\s*[，,]\\s*使\\s*「([^」]{1,16})」\\s*的冷却时间减少\\s*([0-9]+)\\s*回合")

// l03NamedCDByCastSpec 返回（技能名, 减少回合数）。缺句/越界 => ok=false。
func l03NamedCDByCastSpec(ovID, level int32) (string, int32, bool) {
	if !l03NamedCDByCastSkills[ovID] {
		return "", 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return "", 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "namedCD"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03NamedCDResult)
		return res.name, res.n, res.ok
	}
	var res l03NamedCDResult
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03NamedCDByCast.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[2])
		if err != nil || n <= 0 || n > 10 {
			res = l03NamedCDResult{}
			break
		}
		res = l03NamedCDResult{name: m[1], n: int32(n), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.name, res.n, res.ok
}

// l03NamedCDByCastSkills 是「释放技能时，使「X」的冷却时间减少 N 回合」的组03 名单
// （15002513/514：米尔维斯专武 1025 的第 3/4 段）。
var l03NamedCDByCastSkills = map[int32]bool{
	15002513: true,
	15002514: true,
}

// l03ApplyNamedCDByCastLocked 按原文减少**具名技能**的冷却。
// 时点：与 t173ApplyNamedCDLocked 同一个收尾点（active_buffs.go 尾部），
// 两者写的是不同技能、不同句式，互不覆盖；本句无概率词，恒生效。
func (e *CombatEngine) l03ApplyNamedCDByCastLocked(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive {
		return 0
	}
	name, n, ok := l03NamedCDByCastSpec(sk.OverviewID, sk.SkillLevel)
	if !ok || name == "" || n <= 0 {
		return 0
	}
	ids := skilltext.SkillOverviewsByExactName(name)
	if len(ids) == 0 {
		t275LogOnce("l03:namedcd:"+itoa32(sk.OverviewID),
			"[Combat] b02-lane03 具名技能名无 id 映射（不下发）skill=%d name=%s", sk.OverviewID, name)
		return 0
	}
	reduced := 0
	// The name index returns a sorted copy and can repeat an overview across shards.
	for _, id := range slices.Compact(ids) {
		target := t12SkillByOverview(actor, id)
		if target == nil || target.CurrentCD <= 0 {
			continue
		}
		target.CurrentCD -= n
		if target.CurrentCD < 0 {
			target.CurrentCD = 0
		}
		reduced++
	}
	if reduced > 0 {
		log.Printf("[COMBAT] b02-lane03 具名减冷却 battleId=%d sk=%d lv=%d name=%s n=%d hit=%d",
			e.BattleID, sk.OverviewID, sk.SkillLevel, name, n, reduced)
	}
	return reduced
}

// ---------------------------------------------------------------------------
// 9) 15002504 / 511 / 512 / 513 / 514「本次攻击会以克制目标的属性进行判定」
// ---------------------------------------------------------------------------
//
// 原文（504/511/512/513/514 的每一级逐字含该句）：
//
//	米尔维斯展开联装炮，对全体敌方目标造成 84.8% 攻击力的伤害，目标每有 1 个减益状态，
//	伤害提升 10%。本次攻击会以克制目标的属性进行判定，击杀目标时重置该技能的冷却时间。
//
// 这与尤伊 S3（15009703/15009704）的同一句**完全同构**，既有 h2YuiS3CounterElement 的
// 实现口径（1→3、2→1、3→1 的 ElementBeats 环，借 target.Element 反查克制属性，再交给
// elementRelationFor 求关系）就是本句的正确语义，直接复用同一张环表，不另立新口径。

// reL03CounterElement 原文「本次攻击会以克制目标的属性进行判定」。
var reL03CounterElement = regexp.MustCompile("本次攻击会以克制目标的属性进行判定")

// l03MilvisCounterSkills 是组03 含该句的名单（米尔维斯本体 504 + 专武 1025 的 511-514）。
var l03MilvisCounterSkills = map[int32]bool{
	15002504: true,
	15002584: true, // L1 exact clause; live consumes the compiled modifier
	15002511: true,
	15002512: true,
	15002513: true,
	15002514: true,
}

// l03MilvisCounterElement 返回「克制目标」的攻击属性。逐级核对原文，缺句 => false。
func l03MilvisCounterElement(sk *CombatSkill, target *CombatFighter) (int32, bool) {
	if sk == nil || target == nil || target.IsDead || !l03MilvisCounterSkills[sk.OverviewID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "counterElem"}
	var found bool
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		found = v.(bool)
	} else {
		for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
			if reL03CounterElement.MatchString(text) {
				found = true
				break
			}
		}
		l03SkillTextSpecCache.Store(ck, found)
	}
	if !found {
		return 0, false
	}
	el, ok := h2CounterElement[target.Element]
	if !ok {
		return 0, false
	}
	return el, true
}

// l03CounterElementFor 是伤害链上的统一入口：先问既有尤伊 S3 通道，再问组03 米尔维斯通道。
// 两张名单按 overviewID 互斥，不会重复改写 elemRel；都不命中 => (0,false)，不改 elemRel。
func l03CounterElementFor(sk *CombatSkill, target *CombatFighter) (int32, bool) {
	if el, ok := h2YuiS3CounterElement(sk, target); ok {
		return el, true
	}
	return l03MilvisCounterElement(sk, target)
}

// ---------------------------------------------------------------------------
// 10) 15002501「不会触发援助攻击」
// ---------------------------------------------------------------------------
//
// 原文（15002501 每一级逐字含该句，紧接「不会使攻击目标解除宕机状态」之后）：
//
//	…不会使攻击目标解除宕机状态，不会触发援助攻击。
//
// 为什么必须新增：既有两条抑制通道 —— e.t125SuppressAssist（只在 15007502 的具名改写窗口
// 置位）与 H05SPClariceSuppressAssist（只认 15019301）—— 都不含 15002501，因此本技能当前
// **会**触发援助攻击，与原文相反。
//
// 口径：与 H05SPClariceSuppressAssist 完全同构（同条件位、同「按 overviewID 判族」的粒度），
// 只是名单按原文解析得出，不写死单 id。

// reL03NoAssist 原文「不会触发援助攻击」。
var reL03NoAssist = regexp.MustCompile("不会触发援助攻击")

// l03SuppressAssist 该技能是否「不会触发援助攻击」。按原文逐级取证，缺句 => false。
func l03SuppressAssist(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "noAssist"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
	for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
		if reL03NoAssist.MatchString(text) {
			found = true
			break
		}
	}
	l03SkillTextSpecCache.Store(ck, found)
	return found
}

// ---------------------------------------------------------------------------
// 11) 15002514 内嵌「被动能力：首次任意目标回合开始时及自身每 N 次回合结束时，
//     赋予自身〈状态命中上升〉状态，持续 M 回合」
// ---------------------------------------------------------------------------
//
// 原文（15002514 的每一级 Desc 末尾，紧跟主动句之后，用 \n 分隔的独立段）：
//
//	…释放技能时，使「猛禽的审判」的冷却时间减少 1 回合。
//	被动能力：首次任意目标回合开始时及自身每 2 次回合结束时，赋予自身〈状态命中上升〉状态，持续 2 回合。
//
// 为什么必须新接：全仓 grep「首次任意目标回合开始时」在生产树里 **零命中** —— 这条被动
// 此前完全没有消费者。它不是 15002503 的可选前置，而是 15002503「自身处于状态命中上升状态时
// 清除全体敌方 1 个增益状态」的**条件供给源**：没有它，15002503 的清增益在生产里永不成立。
//
// 时点（两个，都必须真实）：
//   - 「首次任意目标回合开始时」：本场战斗里**第一次**发生任意角色回合开始，给一次；
//   - 「自身每 N 次回合结束时」：持有者自己的回合结束时，按自身计数取模，每满 N 次给一次。
//
// 载体：BuffstateData 中 buffItemShow==50999010（I18n Itemshow_name ==「状态命中上升」）
// 的真实状态行。原文没写具体行 id，因此从配表按「名字+influence」取族内**最小 id**（50000389）
// 作为唯一代表，不写死业务语义之外的东西；取不到即 fail-closed 不下发。

// reL03EmbeddedPassive 解析内嵌被动段。「首次任意目标回合开始时」与「自身每 N 次回合结束时」
// 两个触发条件在同句里用「及」连接，N/M 逐级从原文取（15002514 全级 N=2、M=2）。
var reL03EmbeddedPassive = regexp.MustCompile("被动能力：首次任意目标回合开始时及自身每\\s*([0-9]+)\\s*次回合结束时[，,]\\s*赋予自身〈([^〉]{1,16})〉状态[，,]\\s*持续\\s*([0-9]+)\\s*回合")

// l03EmbeddedPassive 持有内嵌被动段的技能名单（目前只有专武 1025 末段 15002514）。
var l03EmbeddedPassiveSkills = map[int32]bool{
	15002514: true,
}

// l03EmbeddedPassiveSpec 返回（每 N 次自身回合结束, 状态名, 持续回合数）。缺段/越界 => ok=false。
func l03EmbeddedPassiveSpec(ovID, level int32) (every, dur int32, name string, ok bool) {
	if !l03EmbeddedPassiveSkills[ovID] {
		return 0, 0, "", false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, "", false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "embeddedPassive"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03EmbeddedPassiveResult)
		return res.every, res.dur, res.name, res.ok
	}
	var res l03EmbeddedPassiveResult
	for _, text := range t144ExactTexts(ovID, level) {
		m := reL03EmbeddedPassive.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		n, err1 := strconv.Atoi(m[1])
		d, err2 := strconv.Atoi(m[3])
		if err1 != nil || err2 != nil || n <= 0 || n > 10 || d <= 0 || d > 10 {
			res = l03EmbeddedPassiveResult{}
			break
		}
		res = l03EmbeddedPassiveResult{every: int32(n), dur: int32(d), name: m[2], ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.every, res.dur, res.name, res.ok
}

// l03EmbeddedPassiveState 把状态名换成真实 BuffstateData 行。名字必须等于「状态命中上升」
// 且 influence==10（与 l03MilvisHoldsAccUp 同一判据），否则 fail-closed。
func l03EmbeddedPassiveState(name string) (int32, bool) {
	if name != "状态命中上升" {
		return 0, false
	}
	id, ok := l03AccUpStateID()
	if !ok {
		return 0, false
	}
	return id, true
}

// l03AccUpStateID 取「状态命中上升」族的最小真实 id（族判据：influence==10 且
// itemshow 名为「状态命中上升」）。供 15002503 与 15002514 两处共用同一判据。
func l03AccUpStateID() (int32, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	ak := l03AccUpCacheKey{
		mgr:     mgr,
		descTbl: skilltext.DefaultDescTable(),
		epoch:   mgr.BuffStateCacheEpoch(),
	}
	if v, hit := l03AccUpStateCache.Load(ak); hit {
		res := v.(l03IntBool)
		return res.v, res.ok
	}
	var res l03IntBool
	// 族内候选走既有反查（bsInfluence → 升序 id），不自己扫全表。
	for _, id := range mgr.BuffStateIDsForInfluence(l03MilvisAccUpInfluence) {
		cfg, ok := cachedBuffStateConfig(mgr, id)
		if !ok || cfg == nil {
			continue
		}
		name, okName := skilltext.ItemShowName(cfg.ItemShow)
		if !okName || name != "状态命中上升" {
			continue
		}
		res = l03IntBool{v: id, ok: true} // 升序取首个 = 族内最小真实行
		break
	}
	l03AccUpStateCache.Store(ak, res)
	return res.v, res.ok
}

// l03MilvisPassiveGrantLocked 给持有者挂上内嵌被动的状态。
func (e *CombatEngine) l03MilvisPassiveGrantLocked(holder *CombatFighter, sk *CombatSkill) bool {
	if e == nil || holder == nil || holder.IsDead || sk == nil {
		return false
	}
	every, dur, name, ok := l03EmbeddedPassiveSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return false
	}
	_ = every
	stateID, ok := l03EmbeddedPassiveState(name)
	if !ok {
		return false
	}
	bs := BuffSpecFromConfig(stateID, dur)
	bs.Duration = dur
	bs.SourceSide, bs.SourcePos = holder.Side, holder.Position
	bs.Label = "l03:milvis:embedded:" + itoa32(sk.OverviewID)
	e.applyBuffLocked(holder.Side, holder.Position, bs)
	log.Printf("[COMBAT] b02-lane03 15002514 内嵌被动赋予 %d 持续 %d battleId=%d pos=%d",
		stateID, dur, e.BattleID, holder.Position)
	return true
}

// l03MilvisPassiveOnTurnStartLocked 「首次任意目标回合开始时」——本场战斗第一次任意角色
// 回合开始，每个持有者各得一次（一次性标记，消费即置位）。
func (e *CombatEngine) l03MilvisPassiveOnTurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	for _, holder := range e.l03EmbeddedPassiveHolders() {
		if holder.L03EmbeddedPassiveFired {
			continue
		}
		holder.L03EmbeddedPassiveFired = true
		for _, slot := range skillFWLiveFighterSlots(holder) {
			sk := holder.Skills[slot]
			if sk != nil && l03EmbeddedPassiveSkills[sk.OverviewID] {
				e.l03MilvisPassiveGrantLocked(holder, sk)
				break
			}
		}
	}
}

// l03MilvisPassiveOnTurnEndLocked 「自身每 N 次回合结束时」——只数持有者**自己**的回合结束。
func (e *CombatEngine) l03MilvisPassiveOnTurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	for _, holder := range e.l03EmbeddedPassiveHolders() {
		if holder != actor {
			continue
		}
		for _, slot := range skillFWLiveFighterSlots(holder) {
			sk := holder.Skills[slot]
			if sk == nil {
				continue
			}
			every, _, _, ok := l03EmbeddedPassiveSpec(sk.OverviewID, sk.SkillLevel)
			if !ok {
				continue
			}
			holder.L03OwnTurnEnds++
			if holder.L03OwnTurnEnds%every != 0 {
				continue
			}
			e.l03MilvisPassiveGrantLocked(holder, sk)
			break
		}
	}
}

// l03EmbeddedPassiveHolders 双方阵营中持内嵌被动的存活单位。
func (e *CombatEngine) l03EmbeddedPassiveHolders() []*CombatFighter {
	out := make([]*CombatFighter, 0, 4)
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead {
				continue
			}
			for _, sk := range f.Skills {
				if sk != nil && l03EmbeddedPassiveSkills[sk.OverviewID] {
					out = append(out, f)
					break
				}
			}
		}
	}
	return out
}

// L03EmbeddedPassiveStateForTest 只读暴露内嵌被动的解析结果与族内代表行。
func L03EmbeddedPassiveSpecForTest(ovID, level int32) (int32, int32, string, bool) {
	return l03EmbeddedPassiveSpec(ovID, level)
}

func L03AccUpStateIDForTest() (int32, bool) { return l03AccUpStateID() }

// ---------------------------------------------------------------------------
// 12) 15002303 / 15002304「为除自身外 N 名己方目标减少全部技能冷却时间 M 回合；
//     并使自身获得〈追加回合〉」
// ---------------------------------------------------------------------------
//
// 原文（两技能全 6 级逐字同构，只有 M 不同）：
//
//	卡罗琳释放电离子散布立场，为除自身外 1 名己方目标减少全部技能冷却时间 2 回合；
//	并使自身获得〈追加回合〉。            （15002304 为 3 回合）
//
// 【t19 已证的原版语义】该技能是**主动单体友方技**（SkillsumData 11002330/11002340：
// skillType=1、boxType=4、targetAmount=1、markType=2）。目标位来自**玩家手选**：
// CombatRoleUIBase.lua:192-194(_OnTargetClick→serverpos) → CombatMainController.lua:1917-1941
// (:1936 SendMsg_RoundSkill(actorid, targetpos, skillIndex, round)) → SocketReqCenter.lua:274-282
// (msg.selectIndex=_selectindex) → 服务端 tcp_cmd_battle.go:417
// ExecuteSkill(GetAgId(), GetUseIndex(), GetSelectIndex())，即 **selectIndex 就是引擎 targetPos**。
// 「除自身外」在 SkilloverviewData(53 字段)/SkillsumData(10 字段)/SkillbranchData(4 字段)
// 三表里都没有承载字段，只在 lvNDesc 原文里 ⇒ 只能由服务端实现表达。
//
// 【为什么不能复用 t156】enemy_mechanics_t156.go:116-128 的 t156Applicable 要求
// 「确凿敌方专属技能 + 敌方阵营施法者」，15002303/304 是玩家英雄、共享 id，永远进不去；
// 而它内部的 ChooseTargets(pool, pick) 是**位置升序**启发式（敌方 AI 无人手选时的兜底），
// 玩家侧若沿用它就是把「位置升序」冒充成目标选择规则。因此这里**不放宽 t156 门禁**，
// 另走「手选位置直接判定 + fail-closed」，t156 对 1426 个敌方技能的语义一行不动。
//
// 【为什么不能把 Desc2=51999002 当状态】该 id 在 BuffeffectData_Xls.lua:15 是
// beInfluence=1 / beAddEffect=7000307 的**表现件**（无 beFloatText、无数值）；
// 实测 ActiveBuffSpecsForSkill(15002303/304, 1..3) 均为 0 条，未被当状态挂上。
// 真正的追加回合由既有 applyTextExtraTurnGrantLocked（engine_skill.go:2037）经
// t39QueueExtraTurnLocked 入队 + 11026/buffeff_text_51999002 表现落地，本文件不重复接。

// reL03ExcludeSelf 原文「为除自身外 N 名己方目标减少全部技能冷却时间 M 回合」。
var reL03ExcludeSelf = regexp.MustCompile("为除自身外\\s*([0-9]+)\\s*名己方目标减少全部技能冷却时间\\s*([0-9]+)\\s*回合")

// l03CarolineAllyCDSkills 是组03 含该句的技能名单（卡罗琳 S3 基座 + 觉醒）。
// 只认这两条：手选友方通道是按它们的原文取证出来的，不做泛化。
var l03CarolineAllyCDSkills = map[int32]bool{
	15002303: true,
	15002304: true,
}

// l03CarolineAllyCDSpec 返回（除自身外目标数 N, 减 CD 回合数 M）。缺句/越界 => ok=false。
// 逐级从**当级精确原文**取（t144 口径），不借邻级。
func l03CarolineAllyCDSpec(ovID, level int32) (pick, cd int32, ok bool) {
	if !l03CarolineAllyCDSkills[ovID] {
		return 0, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, false
	}
	ck := l03ParseCacheKey{key: textKey, kind: "carolineAllyCD"}
	if v, hit := l03SkillTextSpecCache.Load(ck); hit {
		res := v.(l03CarolineResult)
		return res.pick, res.cd, res.ok
	}
	var res l03CarolineResult
	for _, text := range t144ExactTexts(ovID, level) {
		plain := config.StripDescTags(text)
		m := reL03ExcludeSelf.FindStringSubmatch(plain)
		if m == nil {
			continue
		}
		n, err1 := strconv.Atoi(m[1])
		d, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil || n <= 0 || n > 6 || d <= 0 || d > 10 {
			res = l03CarolineResult{}
			break
		}
		res = l03CarolineResult{pick: int32(n), cd: int32(d), ok: true}
		break
	}
	l03SkillTextSpecCache.Store(ck, res)
	return res.pick, res.cd, res.ok
}

// l03ExcludesSelfFromMarklist 该技能的可选目标是否必须排除施法者自身。
//
// 依据原文「除自身外」。客户端渲染层本来就这样预设：CombatMainController.lua:324-343 的
// 己方分支里，只有 marklist[k] 为真才 ShowMark(true,0)；施法者自己被 :332-334 归进
// whitetable「提亮但不给可选标记」。把施法者从 marklist 里去掉后，客户端行为是
// 「自己亮着但不可点」，不产生新分支，也不改任何字段结构。
func l03ExcludesSelfFromMarklist(ovID, level int32) bool {
	_, _, ok := l03CarolineAllyCDSpec(ovID, level)
	return ok
}

// l03CarolineAllyCDLocked 按玩家手选的 targetPos 给那一名友方减全部技能冷却。
//
// 目标口径（严格按 t19 已证的手选链，不用任何启发式）：
//   - targetPos 必须落在**本技能的目标池**里（boxType=4 ⇒ 施法者同侧），且该单位存活；
//   - 必须是**除自身外**：targetPos == 施法者站位 ⇒ 不结算；
//   - 不按位置升序 / 不随机 / 不挑最低血 —— 原文与协议里都没有这些规则。
//
// fail-closed 边界（原文未证，不发明规则）：
//   - targetPos <= 0（「自动」按钮路径 CombatMainController.lua:1913-1915 OnSelectTarget(0)）
//     ⇒ 不减 CD，也不改错误码、不退款、不回落任何默认目标；
//   - targetPos 非法/已阵亡/指向自己 ⇒ 同上，保持现状（不误减）。
//     这些是**原版服务端行为未知**的部分，如实留白而不是猜一个规则。
//
// 发布通道：与既有「重置友方全部技能冷却」15021802 同口径（engine_skill.go:1588-1596）——
// 逐槽 buildCdlistEntry(目标友方, 槽技能) 追加到 res.CooldownUpdates，条目的 pos 是
// **该友方的站位**（不是技能槽位），客户端据此刷新它那一栏的 cd。
func (e *CombatEngine) l03CarolineAllyCDLocked(res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill, targetPos int32) int {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead {
		return 0
	}
	pick, cd, ok := l03CarolineAllyCDSpec(sk.OverviewID, sk.SkillLevel)
	if !ok || pick <= 0 || cd <= 0 {
		return 0
	}
	// 手选位置即权威：<=0 表示原版「自动」路径，其规则未知 ⇒ 不结算。
	if targetPos <= 0 {
		t275LogOnce("l03:caroline:autopos:"+itoa32(sk.OverviewID),
			"[Combat] b02-lane03 15002303 族 targetPos<=0（自动路径原版规则未知，不减 CD） skill=%d lv=%d",
			sk.OverviewID, sk.SkillLevel)
		return 0
	}
	pool := TargetPoolForBoxType(4, actor.Side, e.Players, e.Enemies)
	chosen := pool[targetPos]
	if chosen == nil || chosen.IsDead || chosen == actor {
		// 非法/阵亡/指向自身：「除自身外」是硬约束，不找替身。
		return 0
	}
	n := t12ReduceAllCooldownsLocked(chosen, cd)
	if n <= 0 {
		return 0
	}
	chosen.SkillListPb = BuildSkillListPb(chosen, e.Players, e.Enemies)
	for _, slot := range sortedSkillSlots(chosen) {
		targetSkill := chosen.Skills[slot]
		if targetSkill == nil || targetSkill.IsPassive {
			continue
		}
		if entry := buildCdlistEntry(chosen, targetSkill, e.Players, e.Enemies); entry != nil {
			res.CooldownUpdates = append(res.CooldownUpdates, entry)
		}
	}
	log.Printf("[COMBAT] b02-lane03 15002303 族手选友方减冷却 battleId=%d sk=%d lv=%d pick=%d cd=%d target=%s%d 命中技能=%d",
		e.BattleID, sk.OverviewID, sk.SkillLevel, pick, cd, chosen.Side, chosen.Position, n)
	return n
}
