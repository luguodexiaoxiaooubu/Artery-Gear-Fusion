package combat

// B03-G04（t23）：专武四档链与互斥形态（evolSkill 双子行）的可达叶子及已知消费者。
//
// 正向归属（query_config ExclusiveweaponlevellinkData 全 milestone 实查，本 lane
// out/ew_chain_lane04.json；不是按 level1 首换行概括）：
//
//	10000066 辛迪     15006607 →L1 15006611 →L10 15006612 →L20 15006613 →L30 15006614
//	                  （每档的 evolSkill 指向互斥形态双子：15006621/622/623/624，原文与 611..614 逐字同）
//	10000069 贝妮     15006902 →L1 15006911 →L10 15006912 →L20 15006913 →L30 15006914
//	10000070 维多利亚 15007002 →L1 15007011 →L10 15007012 →L20 15007013 →L30 15007014
//	10000073 菖蒲     15007304 →L1 15007311 →L10 15007312 →L20 15007313 →L30 15007314
//	10000067 康纳     ExclusiveweaponData 无 1067 行（t5 原证），不再核。
//
// 判据全部**文本驱动**（该技能该等级精确原文的子串/正则），不按 id 前缀打包、不把首级常量套全档；
// 消费者全部复用既有通道：形态落点（specialStageCastTargetsLocked）、战斗开始
// （applyBattleStartPassivesCore）、阵亡叠层（t226OnUnitDiedLocked）、赋性（t227 家族三/四）、
// 逐目标伤害乘区（engine_skill）、暴击伤害（EffectiveCritMul）、6018 cdlist。

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/skilltext"
)

type l04StrCacheKey struct {
	key combatSkillTextParseKey
	str string
}

type l04SpecCacheKey struct {
	key  combatSkillTextParseKey
	kind string
}

type l04EndowCacheKey struct {
	descTbl *skilltext.DescTable
	ovID    int32
	level   int32
}

type l04DownStackResult struct {
	capN       int32
	statPct    float64
	critDmgPct float64
	ok         bool
}

type l04DuelSpecResult struct {
	spec t16DuelSpec
	ok   bool
}

type l04FloatBool struct {
	v  float64
	ok bool
}

type l04IntBool struct {
	v  int32
	ok bool
}

type l04XindiPostResult struct {
	singleName string
	singleDur  int32
	groupName  string
	groupDur   int32
}

type l04EndowSpecResult struct {
	throttleRounds int32
	dur            int32
	names          []string
	ok             bool
}

var (
	l04PlainTextCache sync.Map // combatSkillTextParseKey -> string
	l04TextHasCache   sync.Map // l04StrCacheKey -> bool
	l04NamedDurCache  sync.Map // l04StrCacheKey -> int32
	l04TextSpecCache  sync.Map // l04SpecCacheKey -> typed result
	l04EndowSpecCache sync.Map // l04EndowCacheKey -> l04EndowSpecResult
)

var (
	// reL04DownStack 「每当场上有目标倒下，提高自身 X% 攻击力及防御力[，提高自身 Y% 暴击伤害]，最多叠加 N 次」
	// 覆盖 15007002/711（无暴伤）与 15007012/713/714（有暴伤、上限 5 或 8）。
	reL04DownStack = regexp.MustCompile("每当场上有目标倒下，提高自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力及防御力(?:，提高自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*暴击伤害)?\\s*，最多叠加\\s*([0-9]+)\\s*次")
	// reL04StartStack 「战斗开始时，自身叠加 N 层被动属性提升，仅能生效一次」
	reL04StartStack = regexp.MustCompile("战斗开始时，自身叠加\\s*([0-9]+)\\s*层被动属性提升")
	// reL04PerBuffDmg 「自身每 1 个增益状态使伤害提高 N%」（15006612/614 及互斥形态 622/624）
	reL04PerBuffDmg = regexp.MustCompile("自身每\\s*1\\s*个增益状态使伤害提高\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// reL04SingleAfter / reL04GroupAfter 「自身使用单体/群体攻击后，赋予自身〈X〉状态，持续 N 回合」
	reL04SingleAfter    = regexp.MustCompile("自身使用单体攻击后，赋予自身[<〈]([^>〉]+)[>〉]状态，持续\\s*([0-9]+)\\s*回合")
	reL04GroupAfter     = regexp.MustCompile("自身使用群体攻击后，赋予自身[<〈]([^>〉]+)[>〉]状态，持续\\s*([0-9]+)\\s*回合")
	reL04EndowSelfBuffs = regexp.MustCompile("赋予自身((?:[<〈][^>〉]+[>〉]、?)+)状态，持续\\s*([0-9]+)\\s*回合")
	// reL04EndowThrottle 「该技能每 N 回合可触发 1 次」
	reL04EndowThrottle       = regexp.MustCompile("该技能每\\s*([0-9]+)\\s*回合可触发\\s*[0-9]+\\s*次")
	reL04AngleName           = regexp.MustCompile("[<〈]([^>〉]+)[>〉]")
	reL04NamedDurationPrefix = regexp.MustCompile("赋予自身\\s*[<〈]?")
	reL04NamedDurationSuffix = regexp.MustCompile("^[>〉]?\\s*状态\\s*[，,]?\\s*持续\\s*([0-9]+)\\s*回合")
)

func l04MatchNamedDuration(text, name string) int32 {
	if text == "" || name == "" {
		return 0
	}
	for _, loc := range reL04NamedDurationPrefix.FindAllStringIndex(text, -1) {
		rest := text[loc[1]:]
		if !strings.HasPrefix(rest, name) {
			continue
		}
		if m := reL04NamedDurationSuffix.FindStringSubmatch(rest[len(name):]); m != nil {
			if n := parseT12Int(m[1], 0); n > 0 {
				return n
			}
		}
	}
	return 0
}

// l04OwnedSkillByText 在自有槽位里找第一个「该等级精确原文包含全部关键子串」的技能。
// 用于替代 id 名单：同一句原文在多个专武档/互斥形态下复用时自动同口径生效。
func l04OwnedSkillByText(f *CombatFighter, keys ...string) *CombatSkill {
	if f == nil || len(keys) == 0 {
		return nil
	}
	for _, sk := range f.Skills {
		if sk == nil {
			continue
		}
		for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
			hit := true
			for _, key := range keys {
				if !strings.Contains(text, key) {
					hit = false
					break
				}
			}
			if hit {
				return sk
			}
		}
	}
	return nil
}

// l04TextHas 该技能该等级原文是否含某子串（形态技落点/延长判据）。
func l04TextHas(sk *CombatSkill, key string) bool {
	if sk == nil || key == "" {
		return false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return false
	}
	ck := l04StrCacheKey{key: textKey, str: key}
	if v, hit := l04TextHasCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
	for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
		if strings.Contains(text, key) {
			found = true
			break
		}
	}
	l04TextHasCache.Store(ck, found)
	return found
}

func l04DownStackSpec(ovID, level int32) l04DownStackResult {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return l04DownStackResult{}
	}
	ck := l04SpecCacheKey{key: textKey, kind: "downStack"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		return v.(l04DownStackResult)
	}
	var res l04DownStackResult
	if m := reL04DownStack.FindStringSubmatch(t226Joined(ovID, level)); m != nil {
		res.ok = true
		res.capN = parseT12Int(m[3], 0)
		if p, err := strconv.ParseFloat(m[1], 64); err == nil && p > 0 {
			res.statPct = p / 100.0
		}
		if m[2] != "" {
			if p, err := strconv.ParseFloat(m[2], 64); err == nil && p > 0 {
				res.critDmgPct = p / 100.0
			}
		}
	}
	l04TextSpecCache.Store(ck, res)
	return res
}

// b03L04DownStackLocked 阵亡叠层（文本驱动）：层上限、攻防百分比、暴击伤害百分比全部来自
// 持有者自有技能该等级原文，因此 15007002（5 层）/711（5 层）/712（+6% 暴伤）/714（8 层）
// 各自按自己的数字生效，不共用首级常量。
func (e *CombatEngine) b03L04DownStackLocked(holder *CombatFighter) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	sk := l04OwnedSkillByText(holder, "每当场上有目标倒下，提高自身")
	if sk == nil {
		return
	}
	spec := l04DownStackSpec(sk.OverviewID, sk.SkillLevel)
	if !spec.ok {
		return
	}
	if spec.capN > 0 && holder.T226DownStatStacks < spec.capN {
		holder.T226DownStatStacks++
	}
	if spec.statPct > 0 {
		holder.T226DownStatPct = spec.statPct
	}
	if spec.critDmgPct > 0 {
		holder.T226DownCritDmgPct = spec.critDmgPct
	}
}

// l04NamedDuration 原文「赋予自身〈X〉状态，持续 N 回合」的 N（该技能该等级）。
func l04NamedDuration(sk *CombatSkill, name string) int32 {
	if sk == nil {
		return 0
	}
	return l04NamedDurationByID(sk.OverviewID, sk.SkillLevel, name)
}

// l04NamedDurationByID 同 l04NamedDuration，但不依赖 *CombatSkill（active_buffs 门只需要 id+level）。
func l04NamedDurationByID(ovID, level int32, name string) int32 {
	if ovID <= 0 || level <= 0 || name == "" {
		return 0
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0
	}
	ck := l04StrCacheKey{key: textKey, str: name}
	if v, hit := l04NamedDurCache.Load(ck); hit {
		return v.(int32)
	}
	var dur int32
	for _, text := range t144ExactTexts(ovID, level) {
		if n := l04MatchNamedDuration(text, name); n > 0 {
			dur = n
			break
		}
	}
	l04NamedDurCache.Store(ck, dur)
	return dur
}

// l04GrantNamedStateLocked 按状态名解析真实 Buffstate 代表行并授予（幂等：已有同名状态不重复施加）。
func (e *CombatEngine) l04GrantNamedStateLocked(f *CombatFighter, name string, dur int32) bool {
	if e == nil || f == nil || f.IsDead || dur <= 0 || name == "" {
		return false
	}
	ids := t317StateIDsForName(name)
	if len(ids) == 0 {
		return false
	}
	stateID := ids[0]
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration > 0 {
			return false
		}
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return false
	}
	spec.SourceSide = f.Side
	spec.SourcePos = f.Position
	spec.Label = "b03l04:" + name
	return e.applyBuffLocked(f.Side, f.Position, spec)
}

func l04PerBuffDmgPct(ovID, level int32) (float64, bool) {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := l04SpecCacheKey{key: textKey, kind: "perBuffDmg"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		res := v.(l04FloatBool)
		return res.v, res.ok
	}
	var res l04FloatBool
	if m := reL04PerBuffDmg.FindStringSubmatch(t226Joined(ovID, level)); m != nil {
		if pct, err := strconv.ParseFloat(m[1], 64); err == nil && pct > 0 {
			res = l04FloatBool{v: pct, ok: true}
		}
	}
	l04TextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l04PerBuffDamageMultiplier 15006612/614（及互斥形态 622/624）「获得被动能力，自身进行攻击时，
// 自身每 1 个增益状态使伤害提高 N%」：N 逐档解析（3% / 8%），增益数走 t35 同源的 bsType==1 计数。
func (e *CombatEngine) l04PerBuffDamageMultiplier(actor *CombatFighter) float64 {
	if actor == nil {
		return 1.0
	}
	sk := l04OwnedSkillByText(actor, "自身每", "个增益状态使伤害提高")
	if sk == nil {
		return 1.0
	}
	pct, ok := l04PerBuffDmgPct(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 {
		return 1.0
	}
	n := l04GainBuffCount(actor)
	if n <= 0 {
		return 1.0
	}
	return 1.0 + pct/100.0*float64(n)
}

func l04XindiPostAttackSpec(ovID, level int32) l04XindiPostResult {
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return l04XindiPostResult{}
	}
	ck := l04SpecCacheKey{key: textKey, kind: "xindiPost"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		return v.(l04XindiPostResult)
	}
	text := t226Joined(ovID, level)
	var res l04XindiPostResult
	if m := reL04SingleAfter.FindStringSubmatch(text); m != nil {
		res.singleName = m[1]
		res.singleDur = parseT12Int(m[2], 1)
	}
	if m := reL04GroupAfter.FindStringSubmatch(text); m != nil {
		res.groupName = m[1]
		res.groupDur = parseT12Int(m[2], 1)
	}
	l04TextSpecCache.Store(ck, res)
	return res
}

// b03L04XindiPostAttackLocked 15006613/614「自身使用单体攻击后，赋予自身〈暴击伤害上升〉状态，
// 持续 1 回合；自身使用群体攻击后，赋予自身〈攻击力上升〉状态，持续 1 回合」。
// 单/群判据用本次施放技能的真实目标数（TargetAmount：1=单体，其它=群体/全体），状态名与回合数
// 从原文解析（不写死状态 id）。
func (e *CombatEngine) b03L04XindiPostAttackLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.IsPassive || sk.BoxType != 1 {
		return
	}
	holder := l04OwnedSkillByText(actor, "自身使用单体攻击后，赋予自身")
	if holder == nil {
		return
	}
	spec := l04XindiPostAttackSpec(holder.OverviewID, holder.SkillLevel)
	if sk.TargetAmount == 1 {
		if spec.singleName != "" {
			e.l04GrantNamedStateLocked(actor, spec.singleName, spec.singleDur)
		}
		return
	}
	if spec.groupName != "" {
		e.l04GrantNamedStateLocked(actor, spec.groupName, spec.groupDur)
	}
}

func l04EndowSelfBuffSpec(ovID, level int32) l04EndowSpecResult {
	ck := l04EndowCacheKey{
		descTbl: skilltext.DefaultDescTable(),
		ovID:    ovID,
		level:   level,
	}
	if v, hit := l04EndowSpecCache.Load(ck); hit {
		return v.(l04EndowSpecResult)
	}
	var res l04EndowSpecResult
	raw, ok := skilltext.SkillDescFromI18n(ovID, int(level))
	if ok {
		text := t16DuelTagRe.ReplaceAllString(raw, "")
		if m := reL04EndowSelfBuffs.FindStringSubmatch(text); m != nil {
			if mt := reL04EndowThrottle.FindStringSubmatch(text); mt != nil {
				res.throttleRounds = parseT12Int(mt[1], 0)
			}
			if dur := parseT12Int(m[2], 0); dur > 0 {
				matches := reL04AngleName.FindAllStringSubmatch(m[1], -1)
				names := make([]string, 0, len(matches))
				for _, nm := range matches {
					names = append(names, nm[1])
				}
				res.dur = dur
				res.names = names
				res.ok = true
			}
		}
	}
	l04EndowSpecCache.Store(ck, res)
	return res
}

// b03L04EndowSelfBuffsLocked 15007312/713/714「「赋性」：…赋予自身〈命中率上升〉[〈暴击率上升〉
// [〈攻击力上升〉]]状态，持续 1 回合」：名字与回合全部来自未剥离语义尖括号的精确原文。
// 状态属于整包触发的一部分，因此必须服从「该技能每 N 回合可触发 1 次」的 cooldown。
func (e *CombatEngine) b03L04EndowSelfBuffsLocked(holder *CombatFighter, ov int32) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	sk := t12SkillByOverview(holder, ov)
	if sk == nil {
		return
	}
	spec := l04EndowSelfBuffSpec(sk.OverviewID, sk.SkillLevel)
	if !spec.ok {
		return
	}
	if spec.throttleRounds > 0 {
		if last, seen := holder.T227Marks[ov]; seen && e.Round-last < spec.throttleRounds {
			return
		}
	}
	for _, name := range spec.names {
		e.l04GrantNamedStateLocked(holder, name, spec.dur)
	}
}

// b03L04OwnsEndowSelfBuffPayload 这四档的 Desc2 同时含隐匿与赋性档位状态；
// t227 synthetic 额外技能已由 b03L04EndowSelfBuffsLocked 按原文语序授予，通用状态
// 管线必须让位，避免第二次施加或把“隐匿 2 回合”的位置时长串给命中状态。
func b03L04OwnsEndowSelfBuffPayload(sk *CombatSkill) bool {
	if sk == nil || !sk.T227Extra {
		return false
	}
	switch sk.OverviewID {
	case 15007311, 15007312, 15007313, 15007314:
		return true
	default:
		return false
	}
}

// ---------------------------------------------------------------------------
// B03-G04（t25）：15006911..914 的两条已证专武子句（t23 曾列为工程缺口，本轮接真实生产/消费）
// ---------------------------------------------------------------------------
//
// 原文（I18n 逐档实查，本 lane out/i18n_lane04_raw.txt；EW 表 skillChange 的增量句另见
// EW_skillChange_15006911..914）：
//
//	全部四档（15006911..914）skillPos=2 / isPassive=0 —— 它们本身就是替换原被动槽
//	15006902「决斗狂热」的变体行，原文自带整套「决斗狂热」子句与「援护攻击概率提升 7%」：
//	  911/912：「每 5 次除自身外友方目标回合结束时，自身进入援助攻击概率提升至 100% 的状态，
//	            自身使用援助攻击后清除援助攻击概率提升状态。…概率提升效果无法叠加。」
//	  913/914：同上，门槛「每 3 次」。
//	  912/913：「使用「决斗狂热」进行追击、援护攻击和反击时，伤害额外提升 10%。」
//	  914：     同上，数值 20%。
//
// 事件与消费者（沿用已核口径，不新建第二套事件）：
//   · 计数：`onActorTurnEndLocked`（turn_boundary_t35.go，真实「个体回合结束」总线）尾部；
//     只数**同队、非持有者本人**的回合结束，一次真实回合只计一次；追击/援护/反击的演出帧
//     不经过该总线，因此不会伪造回合计。
//   · 概率：`t60QueueAdditionLocked` 的援护候选掷骰处——命中原状态即 100%（原文「提升至
//     100%」，不是加成、不叠加），并在**真正打出那次援助攻击后**清除。
//   · 增伤：`l04DuelStrikeLocked` 只在追击/援护/反击三个来源上乘 (1+N%)。
//   · 载体识别改为原文驱动：持有 15006902 **或** 自有的专武变体行（其原文含「决斗狂热」：本体
//     段）都算载体；否则装专武的战姬反而失去本体子句（t16 原先只认 id 15006902）。

var (
	// reL04AllyTurnEnd 「每 N 次除自身外友方目标回合结束时」
	reL04AllyTurnEnd = regexp.MustCompile("每\\s*([0-9]+)\\s*次除自身外友方目标回合结束时")
	// reL04DuelExtra 「使用「决斗狂热」进行追击、援护攻击和反击时，伤害额外提升 N%」
	reL04DuelExtra = regexp.MustCompile("使用\\s*「决斗狂热」\\s*进行追击、援护攻击和反击时，伤害额外提升\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// reL04DuelBody 「「决斗狂热」：解除目标」——本体段的判别句（追击句里没有这个冒号+解除）
	reL04DuelBody = regexp.MustCompile("「决斗狂热」\\s*：\\s*解除目标")
)

const l04DuelWeekCarrier int32 = 15006906

// l04PlainText 技能该等级原文，剥掉 <color=…> 富文本标签（数字才好正则化）。
func l04PlainText(sk *CombatSkill) string {
	if sk == nil {
		return ""
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return ""
	}
	if v, hit := l04PlainTextCache.Load(textKey); hit {
		return v.(string)
	}
	s := t16DuelTagRe.ReplaceAllString(t226Joined(sk.OverviewID, sk.SkillLevel), "")
	l04PlainTextCache.Store(textKey, s)
	return s
}

// l04DuelCarrierSlot 承载「决斗狂热」本体原文的自有技能槽：基础 15006902 优先，其次按原文
// 识别周回被动 15006906 与专武变体 15006911..914（SkillPos 从小到大取唯一）。
func l04DuelCarrierSlot(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	if _, sk := t16DuelSlot(f); sk != nil {
		return sk
	}
	var best *CombatSkill
	for _, sk := range f.Skills {
		if sk == nil || !reL04DuelBody.MatchString(l04PlainText(sk)) {
			continue
		}
		if best == nil || sk.SkillPos < best.SkillPos {
			best = sk
		}
	}
	return best
}

// l04DuelSpecForSkill 从承载槽自身原文解析「决斗狂热」本体参数（与 t16 同一组正则，
// 逐级数值来自该槽该等级原文；解析不出即 ok=false，不猜）。
func l04DuelSpecForSkill(sk *CombatSkill) (t16DuelSpec, bool) {
	if sk == nil {
		return t16DuelSpec{}, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return t16DuelSpec{}, false
	}
	ck := l04SpecCacheKey{key: textKey, kind: "duelSpec"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		res := v.(l04DuelSpecResult)
		return res.spec, res.ok
	}
	res := l04DuelSpecUncached(sk)
	l04TextSpecCache.Store(ck, res)
	return res.spec, res.ok
}

func l04DuelSpecUncached(sk *CombatSkill) l04DuelSpecResult {
	text := l04PlainText(sk)
	if text == "" {
		return l04DuelSpecResult{}
	}
	m := t16DuelRateRe.FindStringSubmatch(text)
	if m == nil {
		return l04DuelSpecResult{}
	}
	rate, err := strconv.ParseFloat(m[1], 64)
	if err != nil || rate <= 0 {
		return l04DuelSpecResult{}
	}
	sp := t16DuelSpec{Rate: rate}
	if m2 := t16DuelClearRe.FindStringSubmatch(text); m2 != nil {
		if n, e2 := strconv.Atoi(m2[1]); e2 == nil && n > 0 {
			sp.ClearCount = n
		}
	}
	if m3 := t16DuelBonusRe.FindStringSubmatch(text); m3 != nil {
		if f3, e3 := strconv.ParseFloat(m3[1], 64); e3 == nil && f3 > 0 {
			sp.BonusPct = f3
		}
	}
	if m4 := t16DuelAssistRe.FindStringSubmatch(text); m4 != nil {
		if f4, e4 := strconv.ParseFloat(m4[1], 64); e4 == nil && f4 > 0 {
			sp.AssistPct = int32(f4 + 0.5)
		}
	}
	if sp.ClearCount == 0 || sp.BonusPct == 0 || sp.AssistPct == 0 {
		return l04DuelSpecResult{}
	}
	return l04DuelSpecResult{spec: sp, ok: true}
}

// l04DuelWeekSpecForSkill 周回 15006906 只公开明确的解除增益数；原文没有伤害倍率，
// 也没有「目标无增益时伤害提升」的数值，因此这里不伪造 Rate/BonusPct，由结算链沿用
// 原有中性伤害基线并且不附加条件增伤。
func l04DuelWeekSpecForSkill(sk *CombatSkill) (t16DuelSpec, bool) {
	if sk == nil || sk.OverviewID != l04DuelWeekCarrier {
		return t16DuelSpec{}, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return t16DuelSpec{}, false
	}
	ck := l04SpecCacheKey{key: textKey, kind: "duelWeekSpec"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		res := v.(l04DuelSpecResult)
		return res.spec, res.ok
	}
	var res l04DuelSpecResult
	text := l04PlainText(sk)
	if reL04DuelBody.MatchString(text) {
		if m := t16DuelClearRe.FindStringSubmatch(text); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				res = l04DuelSpecResult{spec: t16DuelSpec{ClearCount: n}, ok: true}
			}
		}
	}
	l04TextSpecCache.Store(ck, res)
	return res.spec, res.ok
}

// l04DuelSource 「决斗狂热」的施放来源。只有原文枚举的三来源吃专武增伤；
// 普通主动施放/真正额外回合用 l04DuelSrcDirect 表示不加成。
type l04DuelSource int32

const (
	l04DuelSrcDirect l04DuelSource = iota
	l04DuelSrcChase
	l04DuelSrcAssist
	l04DuelSrcCounter
)

func l04DuelExtraPctBySkill(sk *CombatSkill) (float64, bool) {
	if sk == nil {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return 0, false
	}
	ck := l04SpecCacheKey{key: textKey, kind: "duelExtraPct"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		res := v.(l04FloatBool)
		return res.v, res.ok
	}
	var res l04FloatBool
	if m := reL04DuelExtra.FindStringSubmatch(l04PlainText(sk)); m != nil {
		if pct, err := strconv.ParseFloat(m[1], 64); err == nil && pct > 0 {
			res = l04FloatBool{v: pct, ok: true}
		}
	}
	l04TextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// l04DuelExtraPct 承载槽原文里的「追击、援护攻击和反击时，伤害额外提升 N%」。
func l04DuelExtraPct(f *CombatFighter) (float64, bool) {
	sk := l04DuelCarrierSlot(f)
	if sk == nil {
		return 0, false
	}
	return l04DuelExtraPctBySkill(sk)
}

// l04DuelStrikeLocked 执行一次「决斗狂热」：完整原文行按本体倍率/解除/无增益 +N% 结算；
// 周回 06 只有明确解增益数，伤害沿用原有无倍率基线且不附加未证的条件增伤。
// 再按来源叠加专武的「伤害额外提升」（912/913 +10%、914 +20%；其余来源不纳）。
func (e *CombatEngine) l04DuelStrikeLocked(attacker, target *CombatFighter, src l04DuelSource) (singleHitOutcome, bool) {
	if e == nil || attacker == nil || target == nil || attacker.IsDead || target.IsDead {
		return singleHitOutcome{}, false
	}
	sk := l04DuelCarrierSlot(attacker)
	if sk == nil {
		return singleHitOutcome{}, false
	}
	sp, ok := l04DuelSpecForSkill(sk)
	if !ok {
		sp, ok = l04DuelWeekSpecForSkill(sk)
		if !ok {
			return singleHitOutcome{}, false
		}
	}
	hadGain := t16HasGainBuffLocked(target)
	if sp.ClearCount > 0 {
		removeFighterBuffsInternal(target, 1, sp.ClearCount, e)
	}
	mult := 1.0
	if sp.Rate > 0 {
		mult = sp.Rate / 100
	}
	if !hadGain && sp.BonusPct > 0 {
		mult *= 1 + sp.BonusPct/100
	}
	kind := e.oathAttackKindLocked(false)
	switch src {
	case l04DuelSrcChase:
		kind = oathAttackFollowup
	case l04DuelSrcAssist:
		kind = oathAttackAssist
	case l04DuelSrcCounter:
		kind = oathAttackCounter
	}
	switch src {
	case l04DuelSrcChase, l04DuelSrcAssist, l04DuelSrcCounter:
		if pct, okPct := l04DuelExtraPct(attacker); okPct && pct > 0 {
			mult *= 1 + pct/100
		}
	}
	out := e.singleHitDamageWithKindLocked(attacker, target, attacker.EffectiveAtk(), mult, sk, kind)
	if out.Dmg < 1 {
		out.Dmg = 1
	}
	return out, true
}

func l04AllyTurnEndN(sk *CombatSkill) (int32, bool) {
	if sk == nil {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return 0, false
	}
	ck := l04SpecCacheKey{key: textKey, kind: "allyTurnEndN"}
	if v, hit := l04TextSpecCache.Load(ck); hit {
		res := v.(l04IntBool)
		return res.v, res.ok
	}
	var res l04IntBool
	if m := reL04AllyTurnEnd.FindStringSubmatch(l04PlainText(sk)); m != nil {
		if n := parseT12Int(m[1], 0); n > 0 {
			res = l04IntBool{v: n, ok: true}
		}
	}
	l04TextSpecCache.Store(ck, res)
	return res.v, res.ok
}

// b03L04AllyTurnEndCountLocked 个体回合结束总线上的计数（唯一生产点）。
func (e *CombatEngine) b03L04AllyTurnEndCountLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead || f == actor || f.Side != actor.Side {
				continue
			}
			sk := l04DuelCarrierSlot(f)
			if sk == nil {
				continue
			}
			n, ok := l04AllyTurnEndN(sk)
			if !ok || n <= 0 {
				continue
			}
			f.L04AllyTurnEnds++
			if f.L04AllyTurnEnds >= n {
				f.L04AllyTurnEnds = 0
				// 「无法叠加」⇒ 布尔位；已在提升态再触发不延长（原文没有叠加回合）。
				f.L04AssistRateUp = true
			}
		}
	}
}
