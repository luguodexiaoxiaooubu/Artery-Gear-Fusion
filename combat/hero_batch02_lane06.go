package combat

// hero_batch02_lane06：第二批组06（B02-G06）五位战姬的技能缺口消费层。
//
// 归属（t1 冻结）：10000042 天青之翼洛贝莉亚 15004201-03／10000043 风魔忍 15004301-03／
// 10000044 女仆猫梅可 15004401-03／10000048 匿刃幽灵 15004801-03／10000049 生命线缇安特
// 15004901-03；觉醒变体与专武变体按各自技能行的 lvNPassive / Desc2 列可达（见 REPORT.md）。
//
// 本文件只实现「原文写明、现状无消费者」的条款，且只认本组 ID：
//   1. 15004401（梅可 S1）「若目标处于〈标记〉状态，造成〈技能干扰〉状态的概率提升 25%」；
//   2. 15004403 / 15004404（梅可 S3／觉醒）「若目标处于〈标记〉状态，则变为…〈眩晕〉持续 2 回合」；
//   3. 15004801（幽灵 S1）「自身存在增益状态时，触发概率提高 25%」；
//   4. 15004201（洛贝莉亚 S1）「推进自身行动条 N%；目标存在减益状态时…推进行动条效果翻倍」
//      与同句「目标存在减益状态时，伤害提高 30%」。
//
// 状态 ID 不写死语义：一律取本技能 Desc2 解出的 spec（ActiveBuffSpecsForSkill）；
// 条件判定复用树内既有谓词 —— 弱化判定 t61TargetHasDebuff（bsType==2），
// 增益判定 t216HasBuffState（bsType==1），不新造第二套口径。
//
// 依据（逐条原文与配置列，见 docs/analysis/skills_parallel_six_batch02_20261114/lane06/REPORT.md）：
//   - 15004401 JSON lv*Desc（server/client 一致）：「有25%的概率对目标造成技能干扰状态，持续1回合。
//     若目标处于标记状态，造成技能干扰状态的概率提升25%。」Desc2 = 50999611 → 50000231（5103）；
//     标记态 50000251 由 15004402 Desc2 = 50999604 授予（5104）。
//   - 15004403/15004404 同上句法：基础「持续1回合」，标记时「持续2回合」。
//   - 15004801 JSON lv*Desc：「有35%的概率对目标造成防御力下降状态，持续2回合」＋
//     I18n lv*Desc 同句尾「自身存在增益状态时，触发概率提高 25%」。Desc2 = 50999202 → 40403105（102）。
//   - 15004201 I18n lv1..lv6（JSON 无 lvNDesc，客户端只显示压缩行）：
//     「…推进自身行动条 10/10/12/12/15/15%；目标存在减益状态时，伤害提高 30%，且推进行动条效果翻倍。」
//
// 未在此实现的条款（原文无数字、或机制形态未证）在 REPORT.md 逐条标 partial/unknown，
// 不以默认值充数。

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

// ---- 状态载体（由各技能 Desc2 的 itemshow 反查得到，注释仅标注出处） ----

const (
	b02L06StateStun      int32 = 50000201 // 眩晕：15004403/15004404 Desc2 50999602 → 5102
	b02L06StateInterfere int32 = 50000231 // 技能干扰：15004401 Desc2 50999611 → 5103
	b02L06StateMark      int32 = 50000251 // 标记：15004402 Desc2 50999604 → 5104（施加方，非本文件）
	b02L06StateDefDown   int32 = 40403105 // 防御力下降：15004801 Desc2 50999202 → 102
)

// b02L06MarkClauseSkills 是「若目标处于〈标记〉状态…」条件条款的持有者（本 lane 三位中的两位）。
var b02L06MarkClauseSkills = map[int32]bool{
	15004401: true, // 概率提升 25%
	15004403: true, // 眩晕持续 1 → 2 回合
	15004404: true, // 觉醒版同上（另加解除 2 个增益，走既有驱散通道）
}

// b02L06SelfBuffClauseSkills 是「自身存在增益状态时，触发概率提高 25%」的持有者。
var b02L06SelfBuffClauseSkills = map[int32]bool{
	15004801: true,
}

// b02L06ClauseRaisePct 条件加成的百分点（原文「提升/提高 25%」）。
const b02L06ClauseRaisePct int32 = 25

// b02L06MainTarget 取本次施放的主目标：单目标技能的唯一目标即主目标。
// targets 为空（全体技/未选到）时返回 nil —— 条件不成立，调用方保持原值。
func b02L06MainTarget(targets []*CombatFighter) *CombatFighter {
	for _, t := range targets {
		if t != nil {
			return t
		}
	}
	return nil
}

func b02L06TargetHasMark(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	if f.HasBuff(b02L06StateMark) {
		return true
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && IsMarkInfluence(st.Influence) {
			return true
		}
	}
	return false
}

// b02L06MeikoS3AwakeDispelLocked：15004404（女仆猫梅可觉醒 S3）
// 原文：「若目标处于〈标记〉状态，则变为…持续 2 回合；并解除目标 2 个增益状态。」
// 仅对未偏斜、未闪避且存活、处于〈标记〉状态的敌方命中目标生效；无标记时不驱散。
func (e *CombatEngine) b02L06MeikoS3AwakeDispelLocked(actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != 15004404 {
		return
	}
	for _, t := range liveTargets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		if !b02L06TargetHasMark(t) {
			continue
		}
		e.applyActiveDispelDeltaLocked(actor, t, sk, 1, 2, "b02l06:15004404:dispel")
	}
}

// b02L06SpecAdjust 在通用 Desc2 落子之前按原文条件改写概率/持续回合。
//
// ok=true 时 prob/dur 为原文口径（已按条件加成），ok=false 表示本技能/本条 spec 不归本层管，
// 调用方必须逐字保持原解析值（fail-open）。
//
// 调用方须持 e.mu（读目标 buff 列表）。
func b02L06SpecAdjust(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec, targets []*CombatFighter) (int32, int32, bool) {
	if sk == nil || actor == nil {
		return 0, 0, false
	}
	if sp.Probability <= 0 {
		// 概率 0 是原文「0% 概率」的合法解析结果，不做加成（不得把 0 变成必中）。
		return 0, 0, false
	}
	if b02L06MarkClauseSkills[sk.OverviewID] {
		main := b02L06MainTarget(targets)
		if main == nil || !b02L06TargetHasMark(main) {
			return 0, 0, false
		}
		switch {
		case sk.OverviewID == 15004401 && sp.StateID == b02L06StateInterfere:
			return clampPct(sp.Probability + b02L06ClauseRaisePct), sp.Duration, true
		case (sk.OverviewID == 15004403 || sk.OverviewID == 15004404) && sp.StateID == b02L06StateStun:
			// 原文「则变为…持续 2 回合」：不是「+2」，是把该状态的持续**改为** 2 回合。
			return sp.Probability, 2, true
		}
		return 0, 0, false
	}
	if b02L06SelfBuffClauseSkills[sk.OverviewID] && sp.StateID == b02L06StateDefDown {
		if !t216HasBuffState(actor) {
			return 0, 0, false
		}
		return clampPct(sp.Probability + b02L06ClauseRaisePct), sp.Duration, true
	}
	return 0, 0, false
}

// clampPct 把概率夹到 [1,100]：原文「提升 25%」后的上限仍是 100，且不得因加成变成 0。
func clampPct(v int32) int32 {
	if v > 100 {
		return 100
	}
	if v < 1 {
		return 1
	}
	return v
}

// ---- 15004201：推进自身行动条（含「目标存在减益状态时…翻倍」）与同句条件增伤 ----

var (
	// b02L06PushRe 「推进自身行动条 N%」（15004201 原文形态；与 t103 的正则同义但独立，
	// 因为本技能带「翻倍」后段条件，t103 的严格门会整句拒绝该技能——原文依据见文件头）。
	b02L06PushRe = regexp.MustCompile("推进自身行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// b02L06DoubleRe 「推进行动条效果翻倍」：只有出现该后段时本层才接管翻倍语义。
	b02L06DoubleRe = regexp.MustCompile("推进行动条效果翻倍")
	// b02L06DebuffDmgRe 「目标存在减益状态时，伤害提高 N%」。
	b02L06DebuffDmgRe = regexp.MustCompile("目标存在减益状态时，伤害提高\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
)

type b02L06PushParsed struct {
	push   float32 // 基础自推比例（0.10 = 10%）
	double bool    // 是否带「翻倍」后段
	dmgMul float64 // 同句条件增伤乘区（1.30 = +30%）
	okPush bool
	okDmg  bool
}

var b02L06ParseCache sync.Map // key: ovID*100+level -> b02L06PushParsed

// b02L06Parse 读该技能该等级的**精确等级**原文并解析本层需要的两条子句。
// 只看精确等级（不借相邻级文案）；文案缺失即两条都不可用。
func b02L06Parse(ovID, level int32) b02L06PushParsed {
	key := int64(ovID)*100 + int64(level%100)
	if v, ok := b02L06ParseCache.Load(key); ok {
		return v.(b02L06PushParsed)
	}
	var out b02L06PushParsed
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		b02L06ParseCache.Store(key, out)
		return out
	}
	text := skilltext.StripMarkup(raw)
	if m := b02L06PushRe.FindStringSubmatch(text); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 100 {
			out.push = float32(v) / 100.0
			out.okPush = true
		}
	}
	if !b02L06DoubleRe.MatchString(text) {
		// 「翻倍」是本层接管的前提：没有该后段时基础推条仍归 t103 的严格门，
		// 本层不重复结算（否则同一句被两个通道各推一次）。
		out.push = 0
		out.okPush = false
		out.double = false
	} else {
		out.double = true
	}
	if m := b02L06DebuffDmgRe.FindStringSubmatch(text); len(m) == 2 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 1000 {
			out.dmgMul = 1.0 + v/100.0
			out.okDmg = true
		}
	}
	b02L06ParseCache.Store(key, out)
	return out
}

// ResetB02L06ParseCacheForTest 清空解析缓存（测试替换文案时用）。
func ResetB02L06ParseCacheForTest() {
	b02L06ParseCache.Range(func(k, _ any) bool {
		b02L06ParseCache.Delete(k)
		return true
	})
}

// b02L06SelfGaugePush 返回 15004201 / 15004281(L1) 本次施放应推进自身的行动条比例。
//
// ok=false：非本技能 / 文案缺失 / 无「翻倍」后段 ⇒ 调用方保持原有 t103 通道结果。
// 条件「目标存在减益状态时…推进行动条效果翻倍」：15004201 按主目标判定，15004281（群体）按任一命中目标判定。
func b02L06SelfGaugePush(sk *CombatSkill, targets []*CombatFighter) (float32, bool) {
	if sk == nil || sk.SkillLevel <= 0 {
		return 0, false
	}
	switch sk.OverviewID {
	case 15004201:
	case 15004281:
		if sk.SkillLevel != 1 {
			return 0, false
		}
	default:
		return 0, false
	}
	p := b02L06Parse(sk.OverviewID, sk.SkillLevel)
	if !p.okPush {
		return 0, false
	}
	push := p.push
	hasDebuff := false
	if sk.OverviewID == 15004281 {
		for _, t := range targets {
			if t != nil && t61TargetHasDebuff(t) {
				hasDebuff = true
				break
			}
		}
	} else {
		hasDebuff = t61TargetHasDebuff(b02L06MainTarget(targets))
	}
	if p.double && hasDebuff {
		push *= 2
	}
	if push <= 0 || push > 1.0 {
		return 0, false
	}
	return push, true
}

// b02L06TargetDamageMul 返回 15004201 或 15004281/L1 对某个目标的原文条件增伤乘区。
//
// 「目标存在减益状态时，伤害提高 30%」——逐目标判定（同一技能对不同目标可不同）。
// 非本技能或文案缺失时恒 1.0（零回归）。
func b02L06TargetDamageMul(sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || sk.SkillLevel <= 0 {
		return 1.0
	}
	switch sk.OverviewID {
	case 15004201:
	case 15004281:
		if sk.SkillLevel != 1 {
			return 1.0
		}
	default:
		return 1.0
	}
	p := b02L06Parse(sk.OverviewID, sk.SkillLevel)
	if !p.okDmg {
		return 1.0
	}
	if !t61TargetHasDebuff(target) {
		return 1.0
	}
	return p.dmgMul
}
