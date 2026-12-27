package combat

import (
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

// ActiveBuffSpec 主动技能单个 Desc2 条目的落子规格。
type ActiveBuffSpec struct {
	ItemShowID  int32
	StateID     int32
	Probability int32
	Duration    int32
	IsDebuff    bool
	HasMods     bool
	// Uses 次数型状态的剩余次数（t29）：>0 时该状态由次数决定有效期，0 = 按 Duration。
	Uses int32
}

var (
	// K2（t5 A3）：持续回合只接受两种可证形态——「持续N回合」与「N回合内」，
	// 先把富文本标签剥掉再匹配（原文常见「持续<color=#207cef>2</color>回合」）。
	// 裸「N回合」刻意不接受：它会把「缩短增益2回合」「第3回合」「每2回合」
	// 误当成持续时长；残差技能按 t5 要求逐条列原因，不靠放宽正则蒙过去。
	reActiveDur   = regexp.MustCompile("持续\\s*([0-9]+)\\s*(?:个|状态)?回合")
	reActiveDurIn = regexp.MustCompile("([0-9]+)\\s*(?:个|状态)?回合内")
)

// 富文本标签剥离复用 engine_skill.go:1332 的 reSkillTextTag（同包，避免重复声明）。

func containsAnySub(s string, subs []string) bool {
	for _, w := range subs {
		if w != "" && strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// —— t9：门自有技能的「冻结解析」 ——
//
// 与 base 版 parseActiveProbabilities / parseActiveDurations **逐字等价**（正则、
// 主动段截断、逐项/广播/默认值语义全部照抄），只改名以保留旧口径给 activeDescGateOwned
// 里的技能使用。t20 退役专项门后连本段一起删除。
var (
	reActivePctFrozen = regexp.MustCompile("([0-9]+)\\s*%")
	reActiveDurFrozen = regexp.MustCompile("持续\\s*([0-9]+)\\s*回合")
)

func parseActiveProbabilitiesFrozen(desc string, n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = 100
	}
	if n == 0 || desc == "" {
		return out
	}
	active := desc
	if i := strings.Index(desc, "\n"); i >= 0 {
		active = desc[:i]
	}
	ms := reActivePctFrozen.FindAllStringSubmatch(active, -1)
	if len(ms) == 0 {
		return out
	}
	vals := make([]int32, 0, len(ms))
	for _, m := range ms {
		v, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil {
			continue
		}
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		vals = append(vals, int32(v))
	}
	if len(vals) == n {
		return vals
	}
	if len(vals) == 1 {
		for i := range out {
			out[i] = vals[0]
		}
	}
	return out
}

func parseActiveDurationsFrozen(desc string, n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = 1
	}
	if n == 0 || desc == "" {
		return out
	}
	ms := reActiveDurFrozen.FindAllStringSubmatch(desc, -1)
	if len(ms) == 0 {
		return out
	}
	vals := make([]int32, 0, len(ms))
	for _, m := range ms {
		v, err := strconv.ParseInt(m[1], 10, 32)
		if err != nil || v <= 0 {
			continue
		}
		if v > 10 {
			v = 10
		}
		vals = append(vals, int32(v))
	}
	if len(vals) == n {
		return vals
	}
	if len(vals) == 1 {
		for i := range out {
			out[i] = vals[0]
		}
	}
	return out
}

// activeDescGateOwned 列出已被专项门逐技能钉住数值的技能。
//
// t9/K1-K2 的通用解析器修复（未掩码原文 + 角色化概率 + 扩展时长形态）**不覆盖**
// 这些技能，理由有三：
//  1. 这 27 个技能的数值由门在解析之后逐技能覆盖，门才是权威；通用解析器再改一次
//     就形成双源冲突（tp5 §2「时序分开」要求同一条数值只有一个来源）。
//  2. 门的回滚/超等级基线语义是「门关掉就回到旧解析值」，通用解析器一改，基线即失真。
//  3. 这些技能在 t122/t169/t178/batch6/batch7/t248/t265/t272/t278 里已有等价或更强的
//     取证，不依赖 K1/K2。
//
// t20 统一合并、退役这些门之后，把本表清空即可让 K1/K2 全量生效；
// 依据与逐项出处见 docs/analysis/complete_skill_repair_v2/active/ACTIVE_REPAIR_DECISIONS.md。
// gateOwnedIllegalKeepsDefaults 列出「超等级（非法级）时禁止借用近级 JSON 百分比」的
// 门自有技能：它们的近级文案里出现的百分比不是状态概率（15003004 的 35% 是伤害条件
// 「目标生命值低于最大生命值的 35%」），借用会把 35 当成〈持续恢复〉的发动概率。
// 超等级本身没有原版等级，行为由对应专项门的 fail-open 结论钉住（t278：p=100/d=1）。
var gateOwnedIllegalKeepsDefaults = map[int32]bool{
	15003004: true,
}

var activeDescGateOwned = map[int32]bool{
	15000603: true, // batch6 时长（t169）
	15000604: true, // t248/t265/t272 净化+时长
	15000901: true, // t178 概率
	15000904: true, // t178 概率
	15001402: true, // batch6 时长/概率
	15001403: true, // batch6 时长/概率
	15001501: true, // batch6 概率/时长
	15001503: true, // batch6 时长
	15001701: true, // batch6 时长
	15002002: true, // batch7 状态绑定
	15002003: true, // batch7 状态绑定
	15002501: true, // batch7 状态绑定
	15002503: true, // batch7 状态绑定（t214）
	15002601: true, // batch7 状态绑定
	15002603: true, // batch7 状态绑定
	15002703: true, // t248/t265/t272 路由
	15002704: true, // t248/t265/t272 路由（t272 主体）
	15003004: true, // t278 觉醒状态
	15003301: true, // t248/t265 路由+概率
	15003304: true, // t278 觉醒状态
	15003602: true, // t248 路由
	15003603: true, // t248 路由
	15003604: true, // t278 觉醒状态
	15003702: true, // t248 路由（50999209 速度下降家族）
	15003703: true, // t248/t265/t272 路由
	15003704: true, // t278 觉醒数值
	15007303: true, // t122 概率/时长
}

var (
	// t173：概率必须锚定到「概率/几率/机率」措辞，不能按位置取「第 N 个百分数」。
	// 旧实现把描述里**任何**数字% 都当候选（含「100.7% 攻击力」这类伤害百分比），
	// 一旦候选数与 Desc2 条目数不等就整体回落 100 —— 15004401 L1「有 25% 的概率…
	// 若目标处于〈标记〉状态，造成〈技能干扰〉状态的概率提升 25%」因此被读成「必中」
	// （实测 spec prob=100），原文只给了 25%。
	reT173ProbBase = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*的?\s*(?:概率|几率|机率)`)
	// 「概率提升 N%」是条件追加门，不是基础概率。
	reT173ProbRaise = regexp.MustCompile(`(?:概率|几率|机率)\s*(?:提升|提高|增加|\+|＋)\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
)

// parseActiveProbabilities 按原文语义取「基础概率」。
//
// 规则全部来自原文措辞，不做「取第一个百分数」或固定邻词的猜测：
//  1. 只认锚定形式「N% 的概率 / N% 几率 / N% 机率」（先去掉 <color> 富文本标签，
//     压缩文案里的数字被标签包着，不去标签则「35%</color>的概率」不匹配）；
//  2. 排除「概率提升 N%」这类条件追加门；
//  3. 候选数 == 条目数 ⇒ 按原文顺序一一对应；候选数 > 条目数 ⇒ 取**前 n 个**；
//     候选数 == 1 ⇒ 该技能全部条目同一概率（原有语义）；候选数 == 0 ⇒ 100（原文未写概率）。
func parseActiveProbabilities(desc string, n int) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = 100
	}
	if n == 0 || desc == "" {
		return out
	}
	// 只解析主动段（第一个换行之前）：被动段的百分数不是施法概率（沿用 t13/B4）。
	active := desc
	if i := strings.Index(desc, "\n"); i >= 0 {
		active = desc[:i]
	}
	active = skilltext.StripMarkup(active)
	raises := map[string]bool{}
	for _, m := range reT173ProbRaise.FindAllStringSubmatch(active, -1) {
		raises[m[1]] = true
	}
	vals := make([]int32, 0, n)
	for _, m := range reT173ProbBase.FindAllStringSubmatch(active, -1) {
		if raises[m[1]] && len(vals) > 0 {
			// 同一段既写基础概率又写「提升 N%」时，提升值不是基础值。
			continue
		}
		v, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			continue
		}
		if v < 0 {
			v = 0
		}
		if v > 100 {
			v = 100
		}
		vals = append(vals, int32(v+0.5))
		if len(vals) == n {
			break
		}
	}
	if len(vals) == 0 {
		// 原文没有任何「N% 的概率」句 ⇒ 该效果无条件施加，基础概率 100。
		// （旧实现会从「受到伤害减少15%」这类**效果值**里捡到 15，把它当施法概率；
		// 15001603 / 15003202 即此类，见 ACTIVE_STATE.patch 与
		// docs/analysis/complete_skill_repair_v2/active_state/REPORT.md §「无概率句」条。）
		return out
	}
	if len(vals) == 1 {
		for i := range out {
			out[i] = vals[0]
		}
		return out
	}
	for i := 0; i < n && i < len(vals); i++ {
		out[i] = vals[i]
	}
	return out
}

func parseActiveDurations(desc string, n int) []int32 {
	return parseActiveDurationsWithPassive(desc, n, false)
}

func parseActiveDurationsForOverview(ov *config.SkillOverviewConfig, desc string, n int) []int32 {
	return parseActiveDurationsWithPassive(desc, n, ov != nil && ov.IsPassive == 1)
}

func parseActiveDurationsWithPassive(desc string, n int, isPassive bool) []int32 {
	out := make([]int32, n)
	for i := range out {
		out[i] = 1
	}
	if n == 0 || desc == "" {
		return out
	}
	vals := activeDurationValuesWithPassive(desc, isPassive)
	if len(vals) == 0 {
		return out
	}
	if len(vals) == n {
		return vals
	}
	// 条数不符维持旧口径（回落到 1 或单值广播），不按位置硬对（t5 A3：C8 多值
	// 位置对齐无绑定属结构性，必须保留现状）。
	if len(vals) == 1 {
		for i := range out {
			out[i] = vals[0]
		}
	}
	return out
}

func activeDurationValuesWithPassive(desc string, isPassive bool) []int32 {
	// 与 parseActiveProbabilities 一致：主动技能只解析主动段（第一个换行之前），
	// 避免 I18n 被动段（如 15004603 修罗模式）混入候选计数导致主动状态时长落回默认 1。
	// 但被动技能（isPassive=1，如 15000302）第一行是触发条件，实际子技能体在 \n 之后，不得截断。
	active := desc
	if !isPassive {
		if i := strings.Index(active, "\n"); i >= 0 {
			active = active[:i]
		}
	}
	clean := skilltext.StripMarkup(active)
	type span struct {
		start int
		end   int
		val   int32
	}
	spans := make([]span, 0, 2)
	add := func(m []int) {
		if len(m) < 4 || m[2] < 0 || m[3] < 0 {
			return
		}
		v, err := strconv.ParseInt(clean[m[2]:m[3]], 10, 32)
		if err != nil || v <= 0 {
			return
		}
		if v > 10 {
			v = 10
		}
		spans = append(spans, span{start: m[0], end: m[1], val: int32(v)})
	}
	for _, m := range reActiveDur.FindAllStringSubmatchIndex(clean, -1) {
		add(m)
	}
	for _, m := range reActiveDurIn.FindAllStringSubmatchIndex(clean, -1) {
		dup := false
		for _, s := range spans {
			if m[0] >= s.start && m[1] <= s.end {
				dup = true
				break
			}
		}
		if !dup {
			add(m)
		}
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	vals := make([]int32, 0, len(spans))
	for _, s := range spans {
		vals = append(vals, s.val)
	}
	return vals
}

func wantDebuffFromDesc(desc string) *bool {
	if desc == "" {
		return nil
	}
	isDeb := strings.Contains(desc, "\u654c\u65b9") || strings.Contains(desc, "\u654c\u4eba") || strings.Contains(desc, "\u654c\u519b")
	isBuff := strings.Contains(desc, "\u81ea\u8eab") || strings.Contains(desc, "\u5df1\u65b9") || strings.Contains(desc, "\u6211\u65b9") || strings.Contains(desc, "\u53cb\u65b9") || strings.Contains(desc, "\u5168\u4f53\u5df1\u65b9")
	if isDeb && !isBuff {
		b := true
		return &b
	}
	if isBuff && !isDeb {
		b := false
		return &b
	}
	return nil
}

func representativeStateForItemShow(itemShow int32) (int32, bool, bool) {
	return representativeStateForItemShowWithHint(itemShow, nil)
}

// familyDominantType 计算某 itemShow 家族里「显式 bsType」的多数派（1=buff，2=debuff）。
// 返回 (类型, 是否可判)：家族里全是 0/未知 ⇒ 不可判；1 与 2 数量相等 ⇒ 用文案提示裁决，
// 提示也为 nil 时不可判（交回旧口径，不猜）。
//
// t9/K3（t5 裁决：K3 逐族联合判定，**不**全局把 bt0 翻成减益）：t3 的
// host_contradiction 证据显示 itemShow 50999209 家族里最小 id 的 21000031 是 bsType=0，
// 它抢走了 bt2 代表行的位置，使「速度下降」这类真减益被当成增益挂到施法者；
// 同根因 65 技能 / 266 对，反向（家族无 bt2 却判成减益）0 对。
func familyDominantType(mgr *config.ConfigManager, ids []int32, want *bool) (int32, bool) {
	n1, n2 := 0, 0
	for _, id := range ids {
		st, ok := mgr.GetBuffState(id)
		if !ok || st == nil {
			continue
		}
		switch st.Type {
		case 1:
			n1++
		case 2:
			n2++
		}
	}
	switch {
	case n1 == 0 && n2 == 0:
		return 0, false
	case n2 == 0:
		return 1, true
	case n1 == 0:
		return 2, true
	case n1 > n2:
		return 1, true
	case n2 > n1:
		return 2, true
	}
	if want != nil {
		if *want {
			return 2, true
		}
		return 1, true
	}
	return 0, false
}

func representativeStateForItemShowWithHint(itemShow int32, want *bool) (int32, bool, bool) {
	mgr := config.GetConfigManager()
	// B1：防卫蜘蛛菲蒂 S3（15001603）lvNDesc2=50016310 指向防卫模式展示图标 50016330
	// （bsType=0, bsInfluence=20001, bsIcon=buff_spider_unchanging）；同 buffItemShow 下的
	// 50999021/50999022 为 bsType=1 / bsInfluence=5002（急救自动复活），绝不得被误选为代表行。
	if itemShow == 50016310 && mgr != nil {
		if st, ok := mgr.GetBuffState(50016330); ok && st != nil {
			return 50016330, st.Type == 2, len(mgr.BuffModifiersForState(50016330)) > 0
		}
	}
	ids := cachedBuffStateIDsForItemShow(mgr, itemShow)
	if len(ids) == 0 {
		// 世隙观者狸鞠 S3（15022203/04）lvNDesc2 的 50999610〈时序封锁〉对应 BuffstateData 50222310
		// （bsType=2, bsInfluence=5114, bsFloatText=buffstate_text_50999610，配表 buffItemShow 标为 50999605）。
		if itemShow == 50999610 && mgr != nil {
			if st, ok := mgr.GetBuffState(50222310); ok && st != nil {
				return 50222310, st.Type == 2, false
			}
		}
		// 15008081/15008084（正义伊贝丽丝敌方变体 S1）lv1Desc2 直接填入 BuffstateData ID 50080110，
		// 其 buffItemShow=50999001 不以 50080110 作为 ItemshowData 键；直接映射到该状态行以便
		// phase3EnemyBuffRecipientsLocked 随机己方路由生效（15008001 由 applyOneActiveBuffSpecLocked 独占抑制，不双触发）。
		if itemShow == HeroBatch01IberisS1Buff && mgr != nil {
			if st, ok := mgr.GetBuffState(HeroBatch01IberisS1Buff); ok && st != nil {
				hasMods := len(mgr.BuffModifiersForState(HeroBatch01IberisS1Buff)) > 0
				return HeroBatch01IberisS1Buff, st.Type == 2, hasMods
			}
		}
		return 0, false, false
	}
	// K3：代表状态 ID 的选取**保持旧口径**（有 Mods 优先、按 id 升序、文案提示过滤），
	// 只把「敌我判定」升级为家族联合判定：tp5/K3 要求逐族看 itemShow 全部 state 的
	// bsType 分布，不全局把 bt0 翻成减益，也不改已被专项门钉住的状态 ID。
	// famType 可判时用它定 IsDebuff；不可判（无显式类型 / 平局无提示）时沿用所选行的 Type。
	famType, famOK := familyDominantType(mgr, ids, want)
	finish := func(id int32, st *config.BuffStateConfig, hasMods bool) (int32, bool, bool) {
		if famOK {
			return id, famType == 2, hasMods
		}
		return id, st.Type == 2, hasMods
	}
	if want != nil {
		wantType := int32(1)
		if *want {
			wantType = 2
		}
		for _, id := range ids {
			st, ok := mgr.GetBuffState(id)
			if !ok || st == nil {
				continue
			}
			if st.Type != wantType {
				continue
			}
			if mods := mgr.BuffModifiersForState(id); len(mods) > 0 || isAutomaticDOTState(id) {
				return finish(id, st, true)
			}
		}
		for _, id := range ids {
			st, ok := mgr.GetBuffState(id)
			if !ok || st == nil {
				continue
			}
			if st.Type != wantType {
				continue
			}
			return finish(id, st, false)
		}
	}
	for _, id := range ids {
		st, ok := mgr.GetBuffState(id)
		if !ok || st == nil {
			continue
		}
		if mods := mgr.BuffModifiersForState(id); len(mods) > 0 || isAutomaticDOTState(id) {
			return finish(id, st, true)
		}
	}
	st, ok := mgr.GetBuffState(ids[0])
	if !ok || st == nil {
		return 0, false, false
	}
	return finish(ids[0], st, false)
}

// ActiveBuffOverride 配表外实测覆盖：某些主动技的 Desc2 只有光秃 itemshow
// （无概率/持续回合描述），parseActive* 只能给出 100/1；真实值由幸存测试
// 钉死的覆盖表在返回前补上（t151：15401303/15401304 -> 50999614，100/2）。
type ActiveBuffOverride struct {
	Probability int32
	Duration    int32
}

var activeBuffOverrides = map[int32]map[int32]ActiveBuffOverride{
	15401303: {50999614: {Probability: 100, Duration: 2}},
	15401304: {50999614: {Probability: 100, Duration: 2}},
}

// t169FlatDurationOverrides 与 activeBuffOverrides **语义相同、应用点相同**，单列一张表只是因为
// t151 的守护测试 TestT151_5115NoCollateral 把 activeBuffOverrides 的条目集合锁成
// 「只有 15401303/15401304」，往那张表加条目会误触发他任务的守护（会逼着本任务改别人的测试）。
// 两张表在 ActiveBuffSpecsForSkill 里由同一个循环统一应用；是否合并成一张，交 captain 裁决。
//
// 15000603（玛格特 S3「羽落」）为什么需要 flat 覆写：
//   - Desc2 只有光秃 itemshow 50999503（免疫），压缩文案 lvNDesc 把数字包在富文本里
//     （「持续<color=#207cef>2</color>回合」），parseActiveDurations 恒 miss ⇒ 旧值 Duration=1；
//     而原文 I18n 写「持续 2 回合」。
//   - flat 覆写三条件均成立（t163 §4a）：六级概率皆 100（压缩文案无任何 N%）；
//     单 item→单 state（50999503 → 50000371，免疫）；时长只有单值 2。
//   - 只覆盖概率/时长，**不改选靶**：原文「赋予目标免疫」与压缩文案「赋予全体己方目标免疫」
//     的目标冲突仍保留（t161/t163 已登记，不在本任务裁决范围）。
var t169FlatDurationOverrides = map[int32]map[int32]ActiveBuffOverride{
	15000603: {50999503: {Probability: 100, Duration: 2}},
}

// b03L04EndowDurationOverrides 为菖蒲四档「赋性」提供按 itemshow 的精确时长绑定。
// I18nData_Xls.lua:25603-25640 六级原文固定为：隐匿 2 回合，命中/暴击/攻击档位
// 状态 1 回合。Desc2 列顺序与原文语序不同，逐位置解析会把隐匿的 2 回合串给命中状态。
var b03L04EndowDurationOverrides = map[int32]map[int32]ActiveBuffOverride{
	15007311: {
		50999555: {Probability: 100, Duration: 2},
	},
	15007312: {
		50999555: {Probability: 100, Duration: 2},
		50999014: {Probability: 100, Duration: 1},
	},
	15007313: {
		50999555: {Probability: 100, Duration: 2},
		50999014: {Probability: 100, Duration: 1},
		50999003: {Probability: 100, Duration: 1},
	},
	15007314: {
		50999555: {Probability: 100, Duration: 2},
		50999014: {Probability: 100, Duration: 1},
		50999003: {Probability: 100, Duration: 1},
		50999001: {Probability: 100, Duration: 1},
	},
}

// SemanticOnlyActiveStates 语义型主动状态白名单：无属性 Mods、行为全靠
// Influence 挂载点实现，落子时不得按 GAP 跳过。
// 50413310（5115 禁制结界，挂载点 queueExtraTurnLocked 门控）在列；
// 5116 族（50412210）走 Influence 族放行（见 taunt.go isSemanticOnlyInfluenceAllowed），
// 不放进本按 id 白名单——t9/K5 起 50412210 由 Influence 5116 放行，本表仍只有 1 条。
// 5107 挑衅族不进本表：它按 Influence 判定（见 taunt.go semanticOnlyStateAllowed），
// 一行 80+ 个 stateID，硬编码 stateID 既易漏也难维护。
var SemanticOnlyActiveStates = map[int32]bool{
	50413310: true,
	// 50081310（破魔，bsType=1、bsInfluence=20001、buffItemShow=50081310、
	// bsIcon=buff_pomo）无属性 Mods，但**有真实消费点**：
	//   · 组03 神乐 15008101 一级原文「自身存在破魔状态的时候，变为清除 2 个不同目标的减益状态」
	//     ⇒ combat/hero_batch03.go 的 b03HasHamag/b03KaguraS1CleanseLocked 按该状态分流；
	//   · 组03 神乐 15008103/15008104/15008111..15008114 的 level*ActiveItems 直接列 50081310
	//     （ItemshowData 50999001 + 50081310 两行），原文「为全体我方目标赋予〈攻击力上升〉和〈破魔〉，
	//     持续 2 回合」——不落子则技能描述与实战不符（旧「主动BUFF缺口」日志）；
	//   · combat/turn_boundary_t35.go 的破魔推条条件（AGF_T35_POMO_PUSH，默认关）与
	//     combat/event_round_t225.go 的 t225Start08111 也读同一 stateID。
	// 只按 id 放行这一行，不按 bsInfluence=20001 整族 fail-open：该族共 400+ 行，
	// 绝大多数没有任何服务端消费点，整族放行会把未知语义当成已实现。
	50081310: true,
}

type activeBuffSpecsCacheKey struct {
	mgr             *config.ConfigManager
	ov              *config.SkillOverviewConfig
	descTbl         *skilltext.DescTable
	epoch           [4]uintptr
	overviewID      int32
	level           int32
	textDescEnabled bool
	t272FollowUp    bool
	gateMask        uint16
}

func activeBuffSpecsGateMask() uint16 {
	var mask uint16
	if len(batch7ProbSkills) > 0 {
		mask |= 1 << 0
	}
	if len(batch7DurSkills) > 0 {
		mask |= 1 << 1
	}
	if len(batch8DurationSkills) > 0 {
		mask |= 1 << 2
	}
	if len(batch8DebuffRoutes) > 0 {
		mask |= 1 << 3
	}
	if len(batch8ProbabilityStates) > 0 {
		mask |= 1 << 4
	}
	if len(awkStateRules) > 0 {
		mask |= 1 << 5
	}
	if len(ericaAwakeStates) > 0 {
		mask |= 1 << 6
	}
	if len(t338VerifiedDur) > 0 {
		mask |= 1 << 7
	}
	if len(t284SpeedDownProb) > 0 {
		mask |= 1 << 8
	}
	return mask
}

var activeBuffSpecsCache sync.Map // activeBuffSpecsCacheKey -> []ActiveBuffSpec

func cloneActiveBuffSpecs(src []ActiveBuffSpec) []ActiveBuffSpec {
	if src == nil {
		return nil
	}
	if len(src) == 0 {
		return []ActiveBuffSpec{}
	}
	cp := make([]ActiveBuffSpec, len(src))
	copy(cp, src)
	return cp
}

func ActiveBuffSpecsForSkill(overviewID int32, level int32) []ActiveBuffSpec {
	return activeBuffSpecsForSkill(overviewID, level, false)
}

func (e *CombatEngine) activeBuffSpecsForSkillLocked(overviewID int32, level int32) []ActiveBuffSpec {
	followUp := e != nil && e.t272IsForceShock100() && overviewID == t272FollowSkill
	return activeBuffSpecsForSkill(overviewID, level, followUp)
}

func activeBuffSpecsForSkill(overviewID int32, level int32, t272FollowUp bool) []ActiveBuffSpec {
	mgr := config.GetConfigManager()
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return nil
	}
	if level <= 0 {
		level = 1
	}
	key := activeBuffSpecsCacheKey{
		mgr:             mgr,
		ov:              ov,
		descTbl:         skilltext.DefaultDescTable(),
		epoch:           mgr.BuffStateCacheEpoch(),
		overviewID:      overviewID,
		level:           level,
		textDescEnabled: skilltext.TextDescEnabled(),
		t272FollowUp:    t272FollowUp,
		gateMask:        activeBuffSpecsGateMask(),
	}
	if v, hit := activeBuffSpecsCache.Load(key); hit {
		return cloneActiveBuffSpecs(v.([]ActiveBuffSpec))
	}
	items := ov.ActiveItemsFor(level)
	if len(items) == 0 {
		activeBuffSpecsCache.Store(key, ([]ActiveBuffSpec)(nil))
		return nil
	}
	// t9/K1-K2：概率与持续回合改读**未掩码**原文（t5 A3）。JSON lvNDesc 路径逐字不变；
	// 只有回落 I18n 的技能不再被 MaskNumbers 抹掉数字。展示层仍用 ActiveDescFor。
	// t173：概率/持续按**合法级精确原文**解析。ActiveDescForParse 对部分技能仍回落压缩
	// lvNDesc（数字在富文本里、伤害% 与状态概率同句），个别技能与原文不一致（15003201
	// 压缩文案写「持续 2 回合」而原文 1 回合）⇒ 先走 t144 的 exact-level 通道。
	desc := ov.ActiveDescForExactParse(level)
	if desc == "" {
		desc = ov.ActiveDescForParse(level)
	}

	illegalLevel := ov.MaxLevel > 0 && level > ov.MaxLevel
	var probs, durs []int32
	if illegalLevel {
		// T214 合同 §9-3：**非法等级 fail-closed**——不解析任何等级文本（exact 通道对非法级返回空，
		// 回落通道会 near 借用相邻等级文案）。概率改读修复前的 JSON 冻结口径（不默认 100、
		// 也不套用相邻等级的原文），持续回合取默认 1（不得套用被借用等级的 d）。
		// 概率来源：JSON lvNDesc 的**最近合法级**（旧实现即 near 回落 JSON，测试合同 §9-3
		// 明确"near 回落 L5 的 75%"，但不得套用被借用等级的持续回合）。
		nearLv := level
		if ov.MaxLevel > 0 && nearLv > ov.MaxLevel {
			nearLv = ov.MaxLevel
		}
		probs = parseActiveProbabilitiesFrozen(ov.ActiveJSONDescFor(nearLv), len(items))
		durs = make([]int32, len(items))
		for i := range durs {
			durs[i] = 1
		}
	} else {
		probs = parseActiveProbabilities(desc, len(items))
		durs = parseActiveDurationsForOverview(ov, desc, len(items))
	}
	if activeDescGateOwned[overviewID] {
		// 门自有技能：输入与解析器都退回修复前口径，避免与专项门形成双源覆盖
		// （见 activeDescGateOwned 的说明）。
		// t144/t214：门自有技能的非法级同样**禁止跨等级借用 I18n 原文**。
		// ActiveDescFor 会经 i18nDescFor → skilltext.DescForNear 近填相邻等级文案
		// （15003004 L7 借到 L6 的「生命值低于35%」⇒ 概率被读成 35），因此这里改用
		// **JSON 通道**（ActiveDescForParse）的最近合法级：JSON 没有该级键就返回空，
		// 解析结果为静态默认 100，正是 t278 §fail-open 要的「保旧」。
		nearLv := level
		if ov.MaxLevel > 0 && nearLv > ov.MaxLevel {
			nearLv = ov.MaxLevel
		}
		frozenDesc := ov.ActiveJSONDescFor(nearLv)
		if illegalLevel && gateOwnedIllegalKeepsDefaults[overviewID] {
			// t278：15003004 的 JSON 近级首行只有「若目标生命值低于最大生命值的 35%」这条
			// **伤害条件**，冻结口径会把 35 当概率摊给〈持续恢复〉。该技能的超等级行为由
			// t278 专项门钉住（fail-open 保静态默认 100/1），这里显式不取近级百分比。
			probs = make([]int32, len(items))
			for i := range probs {
				probs[i] = 100
			}
		} else {
			probs = parseActiveProbabilitiesFrozen(frozenDesc, len(items))
		}
		durs = parseActiveDurationsFrozen(frozenDesc, len(items))
	}
	if illegalLevel {
		// T214 §9-3：非法等级不得套用被借用等级的持续回合（原文可能写 d=2），一律回默认 1。
		durs = make([]int32, len(items))
		for i := range durs {
			durs[i] = 1
		}
	}
	want := wantDebuffFromDesc(desc)
	passiveSet := map[int32]bool{}
	for _, pid := range ov.Passive(level) {
		if pid > 0 {
			passiveSet[pid] = true
		}
	}
	out := make([]ActiveBuffSpec, 0, len(items))
	for i, itemID := range items {
		if itemID <= 0 {
			continue
		}
		stateID, isDebuff, hasMods := representativeStateForItemShowWithHint(itemID, want)
		if stateID == 0 {
			continue
		}
		if activeDescGateOwned[overviewID] {
			// t9/K3：门自有技能保留旧敌我口径，路由由专项门（t248/t265/t272/t278）负责，
			// 通用家族判定不二次裁决，避免双源冲突与其回滚基线失真。
			if st, ok := mgr.GetBuffState(stateID); ok && st != nil {
				isDebuff = st.Type == 2
			}
		}
		if passiveSet[stateID] {
			continue
		}
		dur := durs[i]
		if dur <= 0 {
			dur = 1
		}
		out = append(out, ActiveBuffSpec{ItemShowID: itemID, StateID: stateID, Probability: probs[i], Duration: dur, IsDebuff: isDebuff, HasMods: hasMods})

		// t327：登记技能的句内概率按**状态名所在子句**绑定，不按位置摊派（15005311 的
		// 〈不可恢复〉〈眩晕〉无条件、只有〈烧伤〉70%）。未登记技能与未命名/未映射条目不在此改。
		if t327ClauseProbOwned[overviewID] {
			if p, okp := t327ClauseProbability(skilltext.StripMarkup(desc), itemID); okp {
				out[len(out)-1].Probability = p
			}
		}
	}
	if !illegalLevel && !activeDescGateOwned[overviewID] && len(out) > 0 {
		applyActiveClauseNameDurations(mgr, desc, out)
	}
	// t151 实测覆盖 + t169 持续回合覆盖：配表无 lvNDesc 的条目按覆盖表修正概率/持续。
	// 两张表语义与优先级完全相同（互不重叠：t151 只有 15401303/4，t169 只有 15000603）。
	for _, table := range []map[int32]map[int32]ActiveBuffOverride{activeBuffOverrides, t169FlatDurationOverrides, b03L04EndowDurationOverrides} {
		ovr, ok := table[overviewID]
		if !ok {
			continue
		}
		for i := range out {
			if o, ok := ovr[out[i].ItemShowID]; ok {
				out[i].Probability = o.Probability
				out[i].Duration = o.Duration
			}
		}
	}
	// t122：名单技能按**未屏蔽原文**接入发动概率。
	// 15007303（紫苑菖蒲 S3）的 JSON lvNDesc 全空，ActiveDescFor 回落 I18n 又被
	// MaskNumbers 屏蔽数字，parseActiveProbabilities 拿不到任何百分号 ⇒ 旧值恒 100，
	// 低级变成「必中」（t120 实测 L1 ≈86%≈抵抗上限）。原文是 75/75/85/85/100/100。
	out = shobuApplyT122Probability(overviewID, level, out)
	// t169：同一名单技能按**未屏蔽原文**接入持续回合（t163 §4b：7303 不进 flat 覆写表，
	// 因为覆写表没有等级维，会把 t122 的逐级概率阶梯一起钉死）。抽不出就保持解析器原值 1。
	out = shobuApplyT122Duration(overviewID, level, out)
	// t189：修罗（901/904）「攻击力下降」状态按未屏蔽原文接入逐级概率（t178 裁定）。
	// 与抵抗（87% 上限）、主附倍率、速度乘子都是彼此独立的通道，本行只动 Probability。
	out = shobuApplyT178Probability(overviewID, level, out)
	// t201（t194 合同 A）：第六批原文概率门 + 指定状态持续回合门，两个 sibling **互不依赖**——
	// 概率门只写 Probability（仅 15001501），时长门只写 Duration（1402/1403/1501/1503/1701）。
	// 任一门 fail-open 只保该门旧值，另一门照常生效；都不动抵抗门、覆写表与通用解析器。
	out = batch6ApplyProbability(overviewID, level, out)
	out = batch6ApplyDuration(overviewID, level, out)
	// t225（t214 合同 / t218 R1-R2）：第七批逐状态绑定门——按 ItemshowData 状态名把原文的
	// 概率与持续回合分别写回该状态的 spec（15002503 双状态各自绑定）。名单置空即整批回滚。
	out = batch7ApplyStateBindings(overviewID, level, out)
	// t248（t241 §2 D2/D3）：第八批指定状态持续回合门 + 两处错误宿主路由门（两个 sibling 门）。
	// 时长只写 Duration（3602 速度上升/3603 隐匿+眩晕/3702 速度下降/3703 速度上升），
	// 路由只把 3301×50999611 与 3702×50999209 的 IsDebuff 翻成 true（代表状态行/概率/抵抗链不动）。
	out = batch8ApplyStateGates(overviewID, level, out)
	out = wave2NpAAdjustActiveBuffSpecs(overviewID, level, out)
	// t338：逐格核验表（原文持续N回合、N≥2、spec 单条且仍为默认 1）补位。
	// 来源：338 lane 的单 hunk（339 独立复验 PASS，43/43 baseDur1→text_n，state/probability 不变）。
	out = t338ApplyVerifiedDuration(overviewID, level, out)
	// t265（t260 F1-base / O1-a）：第八批静态概率门——3301 技能干扰基础阶梯、3703 速度上升 100。
	out = batch8ApplyProbabilityGates(overviewID, level, out)
	// B02-G01(t2)：15000701 烧伤 35% 静态门（载体无数字，六级恒定）。
	out = b02StaticProbGate(overviewID, level, out)
	// t256：电击/眩晕按含该状态名的原文子句取概率（被动技能没有主动段，旧口径恒 100）。
	// 15708207 原文为「有<color=#c7001635% </color>的概率造成〈电击〉」，parseActiveProbabilities 已用 reT173Tag
	// 解析出精确的 35%；t256 读未去标签文本会把该残缺标签句误判为无概率（100%），故不得覆盖 15708207。
	if overviewID != 15708207 {
		out = t256ApplyStateClauseProbability(overviewID, level, out)
	}
	// t272: 追加施放上下文里电击概率按原文提高至 100% (该上下文之外不变)。
	out = t272ForceShock100(out, t272FollowUp)
	// t272（t270 O2-a/b/c）：艾莉卡觉醒 15002704 两状态——技能干扰翻敌方宿主 + d2（概率矩阵不动）、
	// 速度上升概率取原文分句（无 % ⇒ 100）。只写 IsDebuff/Probability/Duration，名单置空即回滚。
	out = ericaAwakeApplyStateGates(overviewID, level, out)
	// t50：把「只在暴击时施加」的状态从通用落子里摘掉（15106602/15106698 的眩晕，
	// 原文条件=暴击、无百分比 ⇒ 概率解析会给 100% 的假「必中」）。
	out = t50CritOnlySpecGate(overviewID, out)
	// t278（t276 A/B/C）：五个觉醒版状态补时长（3004 持续恢复/3304 不可强化/3604 隐匿+防护罩/3704 速度下降）、
	// 3704 速度下降翻敌方宿主（概率 p=100 回退保持，AWK-P2 未修）、3004 持续恢复概率 100。
	out = batch8AwakeApplyStateGates(overviewID, level, out)
	out = StatusNumericsApplyBindings(overviewID, level, out)
	out = spGroupAAdjustActiveBuffSpecs(overviewID, level, out)
	// t21 组06：指定效果名的持续回合按原文子句绑定（攻升 2/无敌 1/护罩 3/免疫 2），
	// 不按「持续 N 回合」出现顺序摊派；只作用于 b06DurationSkillSet，其它技能原样返回。
	out = heroBatch06ApplySpecDurations(overviewID, level, out)
	// t29：〈受伤减轻〉「1 次」= 次数型（原文次数，不摊回合数）。
	out = heroBatch06ApplyCountSemantics(overviewID, level, out)
	// B02-G04：〈防护罩〉〈状态抵抗上升〉按原文「获得 N 回合…」写回持续回合
	//（15003203/15003204；链尾=最后写值，只动 Duration，见 skills_batch02_lane04.go）。
	out = b02L04ApplyShieldDurations(overviewID, level, out)
	// B03-G05（t21）：专武替换行的「随机友方两态 / 除自身外速度上升 / 自身速度大幅上升 / 过载充能++」
	// 无法由 Desc2 表达（随机、二选一、除自身、时点），由 b03_lane05_weapon.go 自管，这里剔除以免双触发。
	out = b03W05FilterRandomAllySpecs(overviewID, level, out)
	// B03-G04：形态耦合状态门（15006601 攻城本体不得落〈不可恢复〉；15006604 特种本体按
	// 原文第三行的逐级概率钉住）。见 skills_batch03_lane04.go。
	out = b03L04ApplyStateGates(overviewID, level, out)
	// 风魔忍 S3 家族（15004303/15004311..14）lvNDesc2 中的 50999802（电击）属于击杀追击「胧灭」(15004304)，
	// 主技能单目标命中不得无击杀直接施加电击。
	if t47FollowUpSkills[overviewID] && len(out) > 0 {
		filtered := out[:0]
		for _, sp := range out {
			if sp.ItemShowID == 50999802 {
				continue
			}
			filtered = append(filtered, sp)
		}
		out = filtered
	}
	// 15009682/15009602/15009604（蛇怪洛可 S2/觉醒/航点）原生 I18n 仅延长既有腐蚀、不造成新腐蚀，
	// lv1Desc2=50999801 为展示伪状态，须屏蔽。
	if (overviewID == 15009682 || overviewID == 15009602 || overviewID == 15009604) && len(out) > 0 {
		filtered := out[:0]
		for _, sp := range out {
			if sp.ItemShowID == 50999801 {
				continue
			}
			filtered = append(filtered, sp)
		}
		out = filtered
	}
	// 辛迪 EW20/30 S2 双形态（15006613/14/23/24，SkillType=2 变身技）：lvNDesc2 的 50999001（攻击力上升）与
	// 50999004（暴击伤害上升）为攻击后被动图标，非主动 S2 施放赋予；须在 ActiveBuffSpecsForSkill 处过滤，
	// 避免特殊技/SkillFW 管线在非攻击变身时误挂 2t 攻升/暴伤升。
	if (overviewID == 15006613 || overviewID == 15006614 || overviewID == 15006623 || overviewID == 15006624) && len(out) > 0 {
		filtered := out[:0]
		for _, sp := range out {
			if sp.ItemShowID == 50999001 || sp.ItemShowID == 50999004 {
				continue
			}
			filtered = append(filtered, sp)
		}
		out = filtered
	}
	// PreloadSkillSubtable pool + user-authorized calibration 2026-11-28:
	// 15900205 原生 Desc2=50193320 (塞壬支配) 为模板误挂，实际效果为 1t 电击 + 减益延长 1t。
	if overviewID == 15900205 && len(out) > 0 {
		filtered := out[:0]
		for _, sp := range out {
			if sp.ItemShowID == 50193320 || sp.StateID == 50193320 {
				continue
			}
			filtered = append(filtered, sp)
		}
		out = filtered
	}
	// The duration for a shield can differ from the adjacent burn/resist clause.
	for i := range out {
		if out[i].ItemShowID != 50999701 {
			continue
		}
		switch overviewID {
		case 15003203, 15003204, 15003283: // Skilloverview, 轻便装甲
			out[i].Duration = 3
		case 15014302, 15018302, 15018304: // 灼心复燃、冰点尾刃
			out[i].Duration = 2
		}
	}
	activeBuffSpecsCache.Store(key, out)
	return cloneActiveBuffSpecs(out)
}

func ActiveBuffGapNote(spec ActiveBuffSpec) string {
	if spec.HasMods {
		return ""
	}
	mgr := config.GetConfigManager()
	name := ""
	if show, ok := mgr.GetItemShow(spec.ItemShowID); ok && show != nil {
		name = show.Name + "/" + show.Description
	}
	st, _ := mgr.GetBuffState(spec.StateID)
	icon := ""
	if st != nil {
		icon = st.Icon
	}
	return "itemshow " + itoa32(spec.ItemShowID) + "(" + name + ") state " + itoa32(spec.StateID) + "(" + icon + ")无属性Mods跳过"
}

// BuffInfluenceForbidExtraTurn 5115 禁制结界：bsInfluence=5115 的 buff 持有者
// 不得获得追加回合（t151）。只认 Influence，不认角色 id；5116 同族命中（t9/K5）。
const BuffInfluenceForbidExtraTurn int32 = 5115

// DebuffResistanceHook 抵抗判定测试钩子签名（t38）。
type DebuffResistanceHook func(caster, target *CombatFighter, spec ActiveBuffSpec) bool

var debuffResistanceHookForTest DebuffResistanceHook

// SetDebuffResistanceHookForTest 设置用于测试的抵抗判定钩子。
func SetDebuffResistanceHookForTest(h DebuffResistanceHook) {
	debuffResistanceHookForTest = h
}

// defaultProbabilityRoll is the compatibility implementation for consumers
// that do not yet carry a committed SkillFW operation. Core active-skill gates
// use CombatEngine.rollActiveBuffProbabilityLocked and the battle RNG.
//
// 与 t295 之前的内联表达式 rand.Int31n(100) >= prob 德摩根等价：两者都在同一处只抽一次
// rand.Int31n(100)，比较方向相反、放行结果相同。写成命名函数是为了让测试能用函数代码
// 指针（reflect.ValueOf(...).Pointer()）断言「恢复默认」确实指回它，而不依赖随机数种子
// （Go 1.20 起 math/rand 顶层 Seed 弃用、1.24 起默认 no-op，用种子做证明是假证明）。
func defaultProbabilityRoll(prob int32) bool {
	if prob <= 0 {
		return false
	}
	if prob >= 100 {
		return true
	}
	return skillFWCompatInt32n(100) < prob
}

// probabilityRoller 是主动技能概率掷骰的唯一入口（t295）。生产恒为 defaultProbabilityRoll；
// 测试用 SetProbabilityRollForTest 替换以获得确定性，恢复后逐位回到默认。
var (
	probabilityRoller       = defaultProbabilityRoll
	probabilityRollerCustom bool
)

// SetProbabilityRollForTest 仅供测试替换概率掷骰实现，返回恢复默认的闭包；传 nil 等价于恢复默认。
// 生产代码不得调用（沿用本包其他 *ForTest 钩子的纪律：调用方一律 defer/Cleanup 恢复）。
func SetProbabilityRollForTest(fn func(prob int32) bool) func() {
	if fn == nil {
		probabilityRoller = defaultProbabilityRoll
		probabilityRollerCustom = false
	} else {
		probabilityRoller = fn
		probabilityRollerCustom = true
	}
	return func() {
		probabilityRoller = defaultProbabilityRoll
		probabilityRollerCustom = false
	}
}

// debuffResisted 是「这个 debuff 是否被目标抵抗」的**唯一**判定入口（t46 收敛）。
//
// 【为什么要有这个函数】t38 当时把判定内联在挂载循环里，同时留下注释说
// 「原版数学公式无据，生产不硬编码伪造公式」。t46 复核后确认该判断仍然成立，
// 于是把结论固化成一个有名字、有文档、可被测试直接调用的函数 —— 而不是继续
// 让一段 if 悬在 400 行的大循环中间。属性通路（EffectiveAcc/EffectiveRes）
// 只在这里被读到，将来若拿到真实公式，改这一个函数即可。
//
// 【t41 起生产语义：固定抵抗 13%，最终命中率硬上限 87%】证据是客户端帮助原文
// （work/device_lua_all/HelpData_Xls.lua:18，id=104002「效果判定」）：
//
//	desc4「3.若判定技能将会产生效果，将会以技能或状态效果命中的几率来判定技能效果是否发动。」
//	desc5「但在战斗中，所有单位都将拥有固定的效果抵抗，无论最后的效果命中率达到多少，
//	       都不会超过87%。」
//	desc6「4.如果一个技能带有多个负面效果，每个效果都将单独计算效果抵抗率，来判定是否命中。」
//
// 因此 t46 的 evidence_missing 已被原文补齐：命中率 = 100% + EffectiveAcc − EffectiveRes，
// 再钳到 ≤8700（固定抵抗 ≥13%）。实现与常数集中在 buff_query.go 的 EffectHitPermille /
// effectHitResisted（唯一改动点），本函数只负责「测试钩子优先，生产走真实判定」。
//
// 【为什么仍然不用 15% / max(150, Res-Acc)】那两个数是外部经验假说，与 104002 的
// 87% 上限口径不同；本条只用原文给出的基线 100% 与上限 87%，不引入第三个幻数。
//
// 【属性仍然必须读】caster.EffectiveAcc() 与 target.EffectiveRes() 经
// EffectHitPermille 真实参与判定（t46 的「无人读取」缺陷保持修复状态）。
//
// 【测试钩子语义不变】debuffResistanceHookForTest 非 nil 时完全接管判定，
// 返回 true 表示「被抵抗」。所有依赖「必然命中」的既有用例必须显式把它固定为
// false 并用 defer 恢复——不得在包级默认值上做手脚（t41 契约）。
func debuffResisted(caster, target *CombatFighter, spec ActiveBuffSpec) bool {
	if caster == nil || target == nil {
		return false
	}
	if spec.StateID > 0 && resistGateClassForState(spec.StateID) == resistGateSkip {
		if spec.IsDebuff {
			log.Printf("[Combat][resist-audit] state=%d 标为 debuff 但 bsType=1/3/护盾，跳过抵抗门", spec.StateID)
		}
		return false
	}
	if debuffResistanceHookForTest != nil {
		return debuffResistanceHookForTest(caster, target, spec)
	}
	// 生产路径（t41）：固定抵抗 13% ⇒ 命中率上限 87%（HelpData 104002 desc5）。
	return effectHitResisted(caster, target)
}

// FighterForbidsExtraTurn 判断单位是否处于禁制结界下：身上任一 Duration>0 的
// buff，其 BuffstateData.bsInfluence==5115 即拦截 queueExtraTurnLocked 入队。
// Duration<=0 视为过期，不阻；未知 StateID 跳过；config manager 为空返回 false。
// 与 fighterHasSkillLock / fighterHasChainLock 同范式。
func FighterForbidsExtraTurn(f *CombatFighter) bool {
	if f == nil {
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
		cfg, ok := cachedBuffStateConfig(mgr, b.StateID)
		if !ok || cfg == nil {
			continue
		}
		// HERO-P0-10：5115（禁制结界）是作用于自身、阻自身追加回合的减益；
		// 5116（绝对秩序 50412210, I18nData_Xls.lua:11919「无效敌方获得的追加回合效果」）是自身增益，
		// 仅由 OpponentVoidsExtraTurnLocked 阻拦对侧敌方，不得误封持有者自身追加回合。
		if cfg.Influence == BuffInfluenceForbidExtraTurn {
			return true
		}
	}
	return false
}

// OpponentVoidsExtraTurnLocked 判断 f 的对侧是否存在存活单位持有 5116〈绝对秩序〉（Duration>0）。
func (e *CombatEngine) OpponentVoidsExtraTurnLocked(f *CombatFighter) bool {
	if e == nil || f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	oppTeam := e.Enemies
	if f.Side == SideEnemy || (e.Enemies != nil && e.Enemies[f.Position] == f) {
		oppTeam = e.Players
	}
	for _, pos := range combatPositions() {
		foe := oppTeam[pos]
		if foe == nil || foe.IsDead {
			continue
		}
		for _, b := range foe.Buffs {
			if b == nil || b.Duration <= 0 {
				continue
			}
			cfg, ok := cachedBuffStateConfig(mgr, b.StateID)
			if ok && cfg != nil && IsOpponentVoidExtraTurnInfluence(cfg.Influence) {
				return true
			}
		}
	}
	return false
}

// FighterForbidsExtraTurnLocked 综合判定单位是否被禁制追加回合（自身 5115 或敌方存活单位持 5116）。
func (e *CombatEngine) FighterForbidsExtraTurnLocked(f *CombatFighter) bool {
	return FighterForbidsExtraTurn(f) || e.OpponentVoidsExtraTurnLocked(f)
}

func (e *CombatEngine) applyActiveSkillBuffsLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	return e.applyActiveSkillBuffsWithHitsLocked(actor, sk, targets, nil)
}

// applyActiveSkillBuffsWithHitsLocked uses only this cast’s hit result when available.
func (e *CombatEngine) applyActiveSkillBuffsWithHitsLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, result *SkillExecutionResult) int {
	return e.applyActiveSkillBuffsWithHitsExLocked(actor, sk, targets, result, false)
}

// applyActiveSkillBuffsWithHitsExLocked executes post-cast dispel/buff clauses; when skipTargetFallback is
// true (all enemy targets dodged/deflected), enemy target fallback is suppressed while self-directed clauses still run.
// activeDispelExclusiveOwned lists active skills whose dispel/cleanse clauses
// are exclusively handled by dedicated hero/partition rules, skipping the
// generic dispelStealMultiLocked / skillsBatch05DispelSpecForActor fallback (#147/#148).
var activeDispelExclusiveOwned = map[int32]bool{
	15980426:       true, // part04S980421Rule
	15980427:       true, // part04S980421Rule
	l03MilvisJudge: true, // l03MilvisCleanseGainsLocked
	l04BunnyS1:     true, // b03L04PostCastLocked
	l04BunnyWeekS1: true, // b03L04PostCastLocked
	l04BunnyS3:     true, // b03L04PostCastLocked
	l04BunnyS3Aw:   true, // b03L04PostCastLocked
	b03L06AngelS1:  true, // b03L06AngelicaS1DispelLocked
	15022003:       true, // 换色苏利尔 part04
	15022005:       true, // 换色苏利尔 part04
	15022006:       true, // 换色苏利尔 part04
	15014702:       true, // 谢珀特 part03
	15014704:       true, // 谢珀特 part03
	15405301:       true, // 女神候补生 part04
	15405103:       true, // 绀紫之心 PreCast part04
	15405104:       true, // 绀紫之心 PreCast part04
	15402301:       true, // 15402301 50% 驱散与击退由专属规则独占，避免通用链二次驱散
	15008601:       true, // 15008601 75% 随机净化 1 名带减益己方由专属规则独占
	15901202:       true, // 15901202/05/08 分别 2 次驱散由专属规则独占
	15901205:       true,
	15901208:       true,
	15016675:       true, // A-P0-11: 星火燎原 自身有护盾才清自盾+驱目标2增益+击退30% 由 skills_full_mod_part03 独占
	15014703:       true, // B-P0-05: 晖芒掠影 攻击力高于目标时攻击前无视抗性全驱散 由 skills_full_modifiers PreCast 独占
	15006691:       true, // B-P0-05: 制导轰炸 伤害<目标MaxHP 15% 才全驱散 由 phase3b_nonplayer_s01 PostHit 独占
	15405303:       true, // B-P0-03: 行星女神变 按敌方人数(4/2..3/1)分支驱散 由 part04S045303Rule 独占
	15405304:       true, // B-P0-03: 行星女神变觉醒 按敌方人数分支驱散 由 part04S045303Rule 独占
	15004211:       true, // HERO-P0-16: 洛贝莉亚 EW S3 攻击前清除 1 增益移至 Slot 2 PreDispel 独占
	15004212:       true, // HERO-P0-16: 洛贝莉亚 EW S3 攻击前清除 1 增益移至 Slot 2 PreDispel 独占
	15004213:       true, // HERO-P0-16: 洛贝莉亚 EW S3 攻击前清除 1 增益移至 Slot 2 PreDispel 独占
	15004214:       true, // HERO-P0-16: 洛贝莉亚 EW S3 攻击前清除 1 增益移至 Slot 2 PreDispel 独占
	15008102:       true, // HERO-P1-18: 神乐 S2 治疗前清除全体己方 2 减益移至 Slot 2 PreDispel 独占
	15004607:       true, // 觉醒修罗 S3（变身前）施放前清除自身全部减益由 morphLocked 独占，避免伤害后二次误净
	15004608:       true, // 觉醒修罗 S3（修罗态）施放前清除自身全部减益由 heroBatch06ShuraS3PreCleanseLocked (Slot 2 PreDispel) 独占
	15106104:       true, // 暗区 8 伴生小怪蔷薇姬 S2 治疗前清除傀儡师全部减益由 rosePrincessPreCleanseLocked (Slot 2 PreDispel) 独占
	15022203:       true, // 世隙观者狸鞠 S3 清除全体敌方 2 增益移至 PreCast（先于〈时序封锁〉与伤害）独占
	15022204:       true, // 世隙观者狸鞠觉醒 S3 同上
}

func (e *CombatEngine) applyActiveSkillBuffsWithHitsExLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, result *SkillExecutionResult, skipTargetFallback bool) int {
	if e == nil || actor == nil || sk == nil || sk.IsPassive || sk.T227Extra {
		return 0
	}
	if e.passivesDisabled {
		return 0
	}
	if isSayaPrelude(sk.OverviewID) {
		return e.applySayaPreludeLocked(actor, sk)
	}
	liveTargets := e.resolveActiveBuffLiveTargetsLocked(actor, sk, targets, skipTargetFallback)
	if e.applyActiveDispelPipelineLocked(actor, sk, liveTargets) {
		return 0
	}

	// 组03 神乐 15008102：延长必须排在驱散之后、护盾施加之前（原文「之后」才上盾）。
	e.b03KaguraS2ExtendGainsLocked(actor, sk)

	if handled, count := e.applyExclusiveDesc2PayloadLocked(actor, sk, liveTargets); handled {
		return count
	}
	specs, extended := e.resolveActiveBuffSpecsLocked(actor, sk, liveTargets, skipTargetFallback)
	if len(specs) == 0 {
		return extended
	}
	// hero-batch05 t19：15019304〈塞壬支配〉的条件判定必须在本次 Desc2 状态落子之前快照。
	applied := extended
	applied += e.H05SPClariceDominionLocked(actor, liveTargets, sk.OverviewID, sk.SkillLevel)
	for specOrdinal, sp := range specs {
		applied += e.applyOneActiveBuffSpecLocked(actor, sk, targets, liveTargets, result, skipTargetFallback, sp, uint16(specOrdinal))
	}
	// t173：原文「有 N% 的概率减少「X」冷却时间 M 回合」属主动施放后的直接效果。
	if n := e.t173ApplyNamedCDLocked(actor, sk); n > 0 {
		applied += n
	}
	return applied
}

func (e *CombatEngine) resolveActiveBuffLiveTargetsLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, skipTargetFallback bool) []*CombatFighter {
	var liveTargets []*CombatFighter
	if len(targets) > 0 {
		liveTargets = make([]*CombatFighter, 0, len(targets))
	}
	for _, t := range targets {
		if t != nil && !t.IsDead {
			liveTargets = append(liveTargets, t)
		}
	}
	if len(targets) == 0 && !skipTargetFallback {
		// t173：仅当调用方传入的 targets 列表本身为空时才按技能目标域回落；
		// 若 targets 非空但目标已被本技能伤害击杀（len(liveTargets)==0），绝不得重选其他存活敌人。
		pool := TargetPoolForSkill(sk, actor.Side, actor.Position, e.Players, e.Enemies)
		n := int32(1)
		switch {
		case sk.TargetAmount < 0:
			n = int32(len(pool))
		case sk.TargetAmount > 1:
			n = sk.TargetAmount
		}
		if n > 0 {
			liveTargets = ChooseTargets(pool, n)
		}
	}
	return liveTargets
}

func (e *CombatEngine) applyActiveDispelPipelineLocked(actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter) bool {
	// HOOK_B02（组02）：夏洛特 S2 延长 / 嘉嘉 S2 驱散先于通用驱散链（原文时点）。
	e.h2CharlotteS204ExtendLocked(actor, sk, liveTargets)
	e.h2JiajiaS204DispelLocked(actor, sk, liveTargets)
	// B02-G06（lane06/t12）：15004305「将目标附带的 1 个增益状态转移至自身」。
	e.b02L06TransferGainToSelfLocked(actor, sk, liveTargets)
	// B02-G06：15004404 女仆猫梅可觉醒 S3「若目标处于〈标记〉状态…并解除目标 2 个增益状态」。
	e.b02L06MeikoS3AwakeDispelLocked(actor, sk, liveTargets)
	if activeDispelExclusiveOwned[sk.OverviewID] {
		return false
	}
	if e.heroBatch06CorimCleanseLocked(actor, sk, liveTargets) {
		return false
	}
	if e.dispelStealMultiLocked(actor, sk, liveTargets) {
		return false
	}
	dispelSpec := skillsBatch05DispelSpecForActor(actor, sk)
	if !dispelSpec.IsDispel {
		return false
	}
	if e.skillFWLive != nil &&
		e.skillFWLive.SkillAllOwnsActiveDispelLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), dispelSpec.TargetType) {
		// SkillFW 独占主动驱散子句，只跳过通用驱散块，继续向下执行后续 Desc2 状态挂载（#158）。
		return false
	}
	if target, count, ok := skillsBulkPart03NativeSelfCleanseDirection(actor, sk); ok {
		// PART03 P0-4: 15900311's exact clause is "为自身清除2个减益状态".
		e.applyActiveDispelDeltaLocked(actor, target, sk, 2, count, "active:dispel-self-cleanse")
		return true
	}
	if count, ok := h2CharlotteS2CleanseCount(sk.OverviewID, sk.SkillLevel); ok {
		dispelSpec.Count = count
	}
	if sk.OverviewID == 15007104 || sk.OverviewID == 15901007 || sk.OverviewID == 15901013 {
		dispelSpec.TargetType = 2
	}
	if fixed, ok := b02L06DispelSpecFixup(sk, dispelSpec); ok {
		dispelSpec = fixed
	}
	if dispelSpec.TargetType == 1 {
		for _, t := range liveTargets {
			if t == nil || t.IsDead {
				continue
			}
			if !e.rollT52PercentLocked(t, dispelSpec.Probability, "active:dispel-enemy", uint16(t.Position)) {
				continue
			}
			if dispelSpec.Shorten > 0 {
				e.applyActiveShortenDeltaLocked(actor, t, sk, dispelSpec.Shorten, "active:shorten-enemy")
			} else {
				e.applyActiveDispelDeltaLocked(actor, t, sk, 1, dispelSpec.Count, "active:dispel-enemy")
			}
		}
	} else if dispelSpec.TargetType == 2 {
		cleanseTargets := liveTargets
		if picked, ok := e.margotCleanseT146TargetsLocked(actor, sk, liveTargets); ok {
			cleanseTargets = picked
		} else if spIsPavlisS2(sk.OverviewID) {
			cleanseTargets = t16AllLivingAllies(e, actor)
			dispelSpec.Count = 2
		} else if picked, ok := e.wave2NpACleanseTargetsLocked(actor, sk); ok {
			cleanseTargets = picked
		} else if IsSelfOnlySkill(sk) || sk.BoxType == 1 || len(cleanseTargets) == 0 {
			cleanseTargets = []*CombatFighter{actor}
		}
		for _, t := range cleanseTargets {
			if t != nil && !t.IsDead && e.rollT52PercentLocked(t, dispelSpec.Probability, "active:dispel-ally", uint16(t.Position)) {
				e.applyActiveDispelDeltaLocked(actor, t, sk, 2, dispelSpec.Count, "active:dispel-ally")
			}
		}
	}
	return false
}

func (e *CombatEngine) applyExclusiveDesc2PayloadLocked(actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter) (bool, int) {
	if T351OwnsDesc2Payload(sk.OverviewID, sk.SkillLevel) {
		return true, e.T351ApplyExtensionStatesLocked(actor, liveTargets, sk.OverviewID, sk.SkillLevel)
	}
	if H05ClariceOwnsS2Payload(sk.OverviewID) {
		if len(liveTargets) > 0 && e.H05ClariceS2PostCastLocked(actor, liveTargets[0], sk.OverviewID, sk.SkillLevel) {
			return true, 2
		}
		return true, 0
	}
	if H05ClariceOwnsS3Payload(sk.OverviewID) {
		return true, e.H05ClariceS3PostCastLocked(actor, sk.SkillLevel)
	}
	if H05PrishiaOwnsS3Payload(sk.OverviewID) {
		return true, e.H05PrishiaApplyS3Locked(actor, liveTargets, sk.SkillLevel, actor.CP)
	}
	if t42OwnsDesc2Payload(sk.OverviewID) {
		return true, 0
	}
	return false, 0
}

func (e *CombatEngine) resolveActiveBuffSpecsLocked(actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter, skipTargetFallback bool) ([]ActiveBuffSpec, int) {
	e.b3L03IberisCleanseAllGainsLocked(actor, sk, liveTargets)
	e.h2JiajiaS2StripLocked(actor, sk)
	specs := e.activeBuffSpecsForSkillLocked(sk.OverviewID, sk.SkillLevel)
	specs = skillsBatch05AdjustActiveSpecs(actor, sk, specs)
	specs = h05AdjustDesc2Specs(sk.OverviewID, sk.SkillLevel, specs)
	specs = b02L05AdjustSpecs(sk.OverviewID, sk.SkillLevel, specs)
	specs = e.b3L03RandomOneOfSpecsLocked(sk.OverviewID, sk.SkillLevel, specs)
	specs = b03L02AdjustSpecs(sk.OverviewID, sk.SkillLevel, specs)
	specs = e.h2CharlotteS3NarrowSpecsLocked(actor, sk, specs)
	specs = b02L06NarrowSpecs(actor, sk, specs)
	// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-06a: Sirius S1 (15009001) accepts both
	// 〈速度上升〉 (50999009) and 〈速度大幅上升〉 (50999109/40102116 / bsInfluence==9).
	if sk.OverviewID != b03L06SiriusS1 || !heroAuditHasSpdUpOrLarge(actor) {
		specs = b03L06NarrowSpecs(actor, sk, specs)
	}
	specs = e.wave2NpANarrowSpecsLocked(actor, sk, specs)
	specs = e.wave2NpBNarrowSpecsLocked(actor, sk, specs)
	specs = heroBatch06FilterShuraS3Specs(sk.OverviewID, specs)
	specs = lane1AdjustActiveSpecs(sk, specs)
	if sk.OverviewID == 15004302 && !sk.IsPassive {
		if bhSpec, ok := t125MantenBanHealSpec(sk.OverviewID, sk.SkillLevel); ok {
			specs = append(specs, bhSpec)
		}
	}
	// 15009682（航点蛇怪洛可2技能）：原版使「自己造成的〈腐蚀〉状态持续时间增加 2 回合」，且不附带新挂腐蚀。
	extended15009682 := 0
	if sk.OverviewID == 15009682 && !sk.IsPassive && !skipTargetFallback {
		for _, t := range liveTargets {
			if t == nil || t.IsDead || t.Side == actor.Side {
				continue
			}
			for _, b := range t.Buffs {
				if b != nil && b.Duration > 0 && isCorrosionBuffState(b.StateID) && b.SourceSide == actor.Side && b.SourcePos == actor.Position {
					b.Duration += 2
					extended15009682++
				}
			}
		}
	}
	if len(specs) == 0 {
		return nil, extended15009682
	}
	specs = batch8ApplyProbabilityRuntime(actor, sk, specs)
	specs = skillsBulkPart03ApplySelfGainProbability(actor, sk.OverviewID, sk.SkillLevel, specs)
	specs = e.b02RuntimeSpecGateLocked(actor, sk, specs)
	return specs, extended15009682
}

func (e *CombatEngine) applyOneActiveBuffSpecLocked(actor *CombatFighter, sk *CombatSkill, targets, liveTargets []*CombatFighter, result *SkillExecutionResult, skipTargetFallback bool, sp ActiveBuffSpec, ordinal uint16) int {
	// The Chitose silence belongs to t47's direct-kill reaction.
	if t47InterfereAllEnemySkills[sk.OverviewID] && sp.ItemShowID == 50999611 {
		return 0
	}
	// B-P0-08：15009704（百武轰箭）的〈攻击力下降〉(50999201) 仅在击杀目标时对全体敌方生效，由 t114KillNamedLocked 独占。
	if sk.OverviewID == 15009704 && sp.ItemShowID == 50999201 {
		return 0
	}
	// Yield only this exact current cast spec to its admitted frozen rule.
	if rt := e.skillFWLive; rt != nil && rt.currentResult != nil && rt.currentResult.Request.Actor == actor.skillFWActor && rt.SkillAllOwnsPrimitiveLocked(SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel), "active-state:"+itoa32(sp.StateID)) {
		return 0
	}
	// B03-G02(lane02) M-02/M-03/M-04：15005601/02/04 电击与 15005703/04 应急装置由本组接管。
	if b03L02OwnsElectricSpec(sk.OverviewID, sp.ItemShowID) || b03L02KillGatedSpec(sk.OverviewID, sp.ItemShowID) {
		return 0
	}
	if heroB04OwnsSpec(sk.OverviewID, sp.ItemShowID) || H05SPClariceS3PayloadOwns(sk.OverviewID, sp.ItemShowID) || (sk.OverviewID == 15008001 && sp.StateID == HeroBatch01IberisS1Buff) {
		return 0
	}
	if t11303OwnsCritDmgItem(sk.OverviewID, sp.ItemShowID) {
		return 0
	}
	// t67/B1：防卫蜘蛛菲蒂 15001603 的防卫模式展示态 50016330 由 t67OpenDefenseLocked 独占以永久态（Duration=0）挂载；
	// 此处让位避免通用主动 BUFF 管线用配表 Duration=1 覆盖永久态。
	if sk.OverviewID == 15001603 && sp.StateID == T67GuardDisplayStateID {
		return 0
	}
	shieldState := isShieldBuffState(sp.StateID)
	dotHotState := isDOTOrHOTBuffState(sp.StateID)
	injectedMods := activeBuffSkillInjectedMods(sk, sp)
	// 15100403/0405/7403/7405/7503/7505 的〈狂暴〉(150100401 / 50999902) 在配表里无数值 Mods，
	// 原版 I18n 明确定义为「提升400%攻击力」（BuffAttrAtkVary = 4000）。
	if len(injectedMods) == 0 && sp.StateID == 150100401 && sp.ItemShowID == 50999902 {
		switch sk.OverviewID {
		case 15100403, 15100405, 15107403, 15107405, 15107503, 15107505:
			injectedMods = []AttrModifier{{Enum: config.BuffAttrAtkVary, Value: 4000}}
		}
	}
	if !sp.HasMods && len(injectedMods) == 0 && !shieldState && !dotHotState && !semanticOnlyStateAllowed(sp.StateID) {
		log.Printf("[Combat] %s 主动BUFF缺口 skill=%d lv=%d %s", combatLogCtx(e), sk.OverviewID, sk.SkillLevel, ActiveBuffGapNote(sp))
		return 0
	}
	ignoresHit := heroAuditActiveDebuffIgnoresHit(sk, sp)
	if skipTargetFallback && sp.IsDebuff && !ignoresHit {
		return 0
	}
	prob, dur, singleTarget := exclusiveWeaponSpecAdjust(actor, sk, sp)
	if d, ok := h2CharlotteDurOverride(sk, sp); ok {
		dur = d
	}
	if p, ok := t216MeiStunProbOverride(actor, sk, sp); ok {
		prob = p
	}
	if p, ok := h2JiajiaS1MarkProbOverride(actor, sk, targets); ok {
		prob = p
	}
	if p, ok := t216KnifeSpecProbOverride(actor, sk, sp); ok {
		prob = p
	}
	if p2, d2, ok2 := b02L06SpecAdjust(actor, sk, sp, targets); ok2 {
		prob, dur = p2, d2
	}
	if p3, d3, ok3 := b02L06KnownSpecAdjust(actor, sk, sp, targets); ok3 {
		prob, dur = p3, d3
	}
	t11301ProbBonus, t11301IgnoreResist := t11301StackBonus(actor, sk, sp)
	if t11301ProbBonus > 0 {
		prob = min(prob+t11301ProbBonus, 100)
	}
	// 独立多层持续伤害在每层内掷概率，不能先用同一概率筛掉整组。
	perTargetRoll := t173DebuffPerTargetRoll(sk, sp) ||
		(sp.IsDebuff && independentDOTSkill(sk.OverviewID, sp.StateID))
	if prob < 100 && !perTargetRoll {
		if prob <= 0 {
			return 0
		}
		if !e.rollActiveBuffProbabilityLocked(nil, prob, activeBuffRandomCause(sk, sp, "chance"), ordinal) {
			log.Printf("[Combat] %s 状态概率未中 skill=%d lv=%d state=%d prob=%d%% cause=%s",
				combatLogCtx(e), sk.OverviewID, sk.SkillLevel, sp.StateID, prob, activeBuffRandomCause(sk, sp, "chance"))
			return 0
		}
	}
	var shieldVal int32
	if shieldState {
		shieldVal = ShieldAmountForSkill(actor, sk)
		if shieldVal == 0 {
			if amt, ok := heroBatch06JessieS2EWShieldAmount(actor, sk); ok {
				shieldVal = amt
			}
		}
		if shieldVal < 0 {
			shieldVal = 0
		}
	} else if len(injectedMods) == 0 && !hasEffectiveConfigMods(sp.StateID) && !isAutomaticDOTState(sp.StateID) && !dotHotState && !semanticOnlyStateAllowed(sp.StateID) {
		log.Printf("[Combat] %s 主动BUFF缺口 skill=%d lv=%d %s", combatLogCtx(e), sk.OverviewID, sk.SkillLevel, ActiveBuffGapNote(sp))
		return 0
	}
	rt := e.SkillFWLiveLocked()
	actorRef := rt.ActorLocked(actor)
	label := "active:" + itoa32(sk.OverviewID)
	if sp.IsDebuff {
		debuffTargets := liveTargets
		if ignoresHit && len(debuffTargets) == 0 {
			// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-01: 15400104 lv1-6 ignores hit/deflect/dodge
			// when inflicting Mark (50999604): recover living hostile targets from the current cast
			// even when the attack deflected or dodged (skipTargetFallback == true).
			for _, ct := range e.heroAuditCurrentCastTargetsLocked() {
				if ct != nil && !ct.IsDead && ct.Side != actor.Side {
					debuffTargets = append(debuffTargets, ct)
				}
			}
			if len(debuffTargets) == 0 && e.curTargetPos > 0 {
				if opp := e.opposingTeamForSideLocked(actor.Side); opp != nil {
					if ct := opp[e.curTargetPos]; ct != nil && !ct.IsDead {
						debuffTargets = append(debuffTargets, ct)
					}
				}
			}
		}
		return e.applyActiveDebuffSpecLocked(rt, actorRef, actor, sk, debuffTargets, result, sp, prob, dur, shieldVal, shieldState, injectedMods, singleTarget, perTargetRoll, t11301IgnoreResist, ordinal, label)
	}
	return e.applyActiveAllyBuffSpecLocked(rt, actorRef, actor, sk, liveTargets, skipTargetFallback, sp, dur, shieldVal, shieldState, injectedMods, singleTarget, label)
}

func activeDebuffInstanceCount(sk *CombatSkill, sp ActiveBuffSpec) int32 {
	if want, ok := b03T14StateInstanceCount(sk.OverviewID, sk.SkillLevel, sp.StateID); ok && want > 1 {
		return int32(want)
	}
	return 0
}

// 白狐银河的电击与帕芙妮丝的烧伤，每份独立掷概率和抵抗。
func independentDOTSkill(id, state int32) bool {
	switch id {
	case 15007601, 15007612, 15007613, 15007614, 15005303, 15005304, 15005311:
		return isDOTBuffState(state)
	}
	return false
}

func (e *CombatEngine) applyActiveDebuffSpecLocked(rt *SkillFWLiveRuntime, actorRef SkillFWActorRef, actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter, result *SkillExecutionResult, sp ActiveBuffSpec, prob, dur, shieldVal int32, shieldState bool, injectedMods []AttrModifier, singleTarget, perTargetRoll, t11301IgnoreResist bool, ordinal uint16, label string) int {
	// HERO-P0-06/07: 死亡苏利尔 S2/觉醒（15010202/04）总计随机分配 2/4 个〈烧伤〉（非每人 2/4 个），
	// 并把 +25%/层自推延迟至行动条归零后结算。
	if (sk.OverviewID == 15010202 || sk.OverviewID == 15010204) && sp.ItemShowID == skillAllPart02BurnItemShow {
		return e.heroAuditSuilierApplyBurnsLocked(rt, actorRef, actor, sk, sp, liveTargets, dur, label)
	}
	recipients := liveTargets
	if singleTarget {
		// HERO-P2-01: 粉鸢希尔维娅 EW+1..+20（15001211..13）挑衅为「随机单体敌方」；EW+30（15001214）为所选主目标。
		if sk.OverviewID >= 15001211 && sk.OverviewID <= 15001213 && sp.ItemShowID == itemShowTaunt {
			recipients = e.exclusiveWeaponRandomSingleTargetLocked(liveTargets)
		} else {
			recipients = e.exclusiveWeaponSingleTargetLocked(liveTargets)
		}
	}
	if b02SilviaS3TauntSingle(e, sk, sp) {
		recipients = e.exclusiveWeaponSingleTargetLocked(liveTargets)
	}
	if fixed, ok := phase3EnemyDebuffRecipientsLocked(e, actor, sk, sp, liveTargets); ok {
		recipients = fixed
	}
	if len(recipients) == 0 {
		return 0
	}
	ignoreStatusResistance := (sk.OverviewID == 15010802 && sk.SkillLevel >= 1 &&
		sk.SkillLevel <= 8 && sp.ItemShowID == 50999211) ||
		(sk.OverviewID == 15011102 && sp.ItemShowID == 50999203) ||
		heroBatch06ShuraS2IgnoresResistLocked(actor, sk) ||
		t11301IgnoreResist
	topUpWant := activeDebuffInstanceCount(sk, sp)
	independentMultiDOT := topUpWant > 1 && independentDOTSkill(sk.OverviewID, sp.StateID)
	applied := 0
	for _, rc := range recipients {
		if rc == nil || rc.IsDead {
			continue
		}
		if independentMultiDOT {
			for inst := int32(0); inst < topUpWant; inst++ {
				instOrd := ordinal*16 + uint16(inst)
				if prob < 100 {
					if prob <= 0 {
						continue
					}
					if !e.rollActiveBuffProbabilityLocked(rc, prob, activeBuffRandomCause(sk, sp, "per-inst-chance"), instOrd) {
						continue
					}
				}
				if !ignoreStatusResistance {
					switch e.stateResistBlockLocked(actor, rc, resistGateSpecFromActive(sp, true), activeBuffRandomCause(sk, sp, "resistance"), instOrd) {
					case resistBlockedFixed, resistBlockedEffectHit:
						e.queueBuffEffectLocked(buffEffectWire{
							Side:     string(rc.Side),
							Pos:      rc.Position,
							EffectID: PseudoBuffEffectResist,
						})
						continue
					}
				}
				line := buildActiveBuffStatusDeltaLine(actorRef, sp, dur, shieldVal, shieldState, injectedMods, false, 0, label)
				if out, _, ok := rt.ApplyActiveBuffDeltaLocked(actor, rc, sk, []SkillFWDeltaLine{line}); ok && out.AppliedLines > 0 {
					applied++
				}
			}
			continue
		}
		if perTargetRoll && prob < 100 {
			if prob <= 0 {
				continue
			}
			if !e.rollActiveBuffProbabilityLocked(rc, prob, activeBuffRandomCause(sk, sp, "per-target-chance"), ordinal) {
				log.Printf("[Combat] %s 状态概率未中 skill=%d lv=%d state=%d prob=%d%% target=%s pos=%d cause=%s",
					combatLogCtx(e), sk.OverviewID, sk.SkillLevel, sp.StateID, prob, rc.Name, rc.Position,
					activeBuffRandomCause(sk, sp, "per-target-chance"))
				continue
			}
		}
		if !ignoreStatusResistance {
			switch e.stateResistBlockLocked(actor, rc, resistGateSpecFromActive(sp, true), activeBuffRandomCause(sk, sp, "resistance"), ordinal) {
			case resistBlockedFixed:
				e.queueBuffEffectLocked(buffEffectWire{
					Side:     string(rc.Side),
					Pos:      rc.Position,
					EffectID: PseudoBuffEffectResist,
				})
				continue
			case resistBlockedEffectHit:
				e.queueBuffEffectLocked(buffEffectWire{
					Side:     string(rc.Side),
					Pos:      rc.Position,
					EffectID: PseudoBuffEffectResist,
				})
				log.Printf("[Combat] %s 状态抵抗 actor=%s target=%s pos=%d state=%d cause=%s permille=%d",
					combatLogCtx(e), actor.Name, rc.Name, rc.Position, sp.StateID,
					activeBuffRandomCause(sk, sp, "resistance"), EffectHitPermilleInEngine(e, actor, rc))
				continue
			}
		}
		rcDur := dur
		if sk.OverviewID == 15016102 && sp.ItemShowID == 50999202 {
			rcDur = 1
			matches := 0
			crit := false
			if result != nil {
				for _, hit := range result.TargetHits {
					if hit.Side == rc.Side && hit.PosIndex == rc.Position {
						matches++
						crit = hit.DmgType == DmgTypeCrit
					}
				}
			}
			if matches == 1 && crit {
				rcDur = 2
			}
		}
		line := buildActiveBuffStatusDeltaLine(actorRef, sp, rcDur, shieldVal, shieldState, injectedMods, false, topUpWant, label)
		if out, _, ok := rt.ApplyActiveBuffDeltaLocked(actor, rc, sk, []SkillFWDeltaLine{line}); ok && out.AppliedLines > 0 {
			applied++
		}
	}
	return applied
}

func (e *CombatEngine) applyActiveAllyBuffSpecLocked(rt *SkillFWLiveRuntime, actorRef SkillFWActorRef, actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter, skipTargetFallback bool, sp ActiveBuffSpec, dur, shieldVal int32, shieldState bool, injectedMods []AttrModifier, singleTarget bool, label string) int {
	recipients := liveTargets
	if singleTarget {
		recipients = e.exclusiveWeaponSingleTargetLocked(liveTargets)
	}
	if IsSelfOnlySkill(sk) || sk.BoxType == 1 || (len(recipients) == 0 && !skipTargetFallback) {
		recipients = []*CombatFighter{actor}
	}
	if (sk.OverviewID == 15401603 || sk.OverviewID == 15401611 ||
		sk.OverviewID == 15401612 || sk.OverviewID == 15401613 || sk.OverviewID == 15401614) &&
		sp.ItemShowID == 50999026 {
		recipients = t16AllLivingAllies(e, actor)
	}
	if fixed, ok := heroBatch06JessieRecipients(e, actor, sk, sp); ok {
		recipients = fixed
	}
	if fixed, ok := heroBatch06NashaRecipients(actor, sk, sp); ok {
		recipients = fixed
	}
	if fixed, ok := heroBatch06CorimRecipients(e, actor, sk, sp); ok {
		recipients = fixed
	}
	if fixed, ok := h2JiajiaS2Recipients(e, actor, sk, sp); ok {
		recipients = fixed
	}
	if fixed, ok := b02WinnieS1Recipients(e, actor, sk, sp); ok {
		recipients = fixed
	}
	if (sk.OverviewID == h05AkasiaS3 || sk.OverviewID == h05AkasiaS3Awaken) && sp.ItemShowID == 50999002 {
		recipients = t16AllLivingAllies(e, actor)
	}
	if sk.OverviewID >= 15000407 && sk.OverviewID <= 15000410 && sp.ItemShowID == 50999001 {
		recipients = t16AllLivingAllies(e, actor)
	}
	if spIsPavlisS2(sk.OverviewID) {
		recipients = t16AllLivingAllies(e, actor)
	}
	if (spIsMilvusS2(sk.OverviewID) || sk.OverviewID == rosePrincessS2P1) && (sp.ItemShowID == 50999701 || isShieldBuffState(sp.StateID)) {
		recipients = t16AllLivingAllies(e, actor)
	}
	if spIsMilvusS3(sk.OverviewID) {
		switch sp.ItemShowID {
		case 50197310:
			recipients = []*CombatFighter{actor}
		case 50999001:
			recipients = phase3OtherLivingAllies(e, actor)
		}
	}
	if fixed, ok := phase3EnemyBuffRecipientsLocked(e, actor, sk, sp, liveTargets); ok {
		recipients = fixed
	}
	if (sk.OverviewID == 15100403 || sk.OverviewID == 15100405) && sp.ItemShowID == 50999902 {
		recipients = phase3PickRandomN(e, phase3OtherLivingAllies(e, actor), 1, "p3a:0403")
	}
	if fixed, ok := e.wave2NpABuffRecipientsLocked(actor, sk, sp, liveTargets); ok {
		recipients = fixed
	}
	if fixed, ok := b02L05AllyWideBuffRecipients(e, actor, sk, sp); ok {
		recipients = fixed
	}
	if fixed, ok := b03L06AllyWideRecipients(e, actor, sk, sp); ok {
		recipients = fixed
	}
	if sk.OverviewID == 15011902 && sp.ItemShowID == 50999006 {
		recipients = t16AllLivingAllies(e, actor)
	}
	applied := 0
	for _, rc := range recipients {
		if rc == nil || rc.IsDead {
			continue
		}
		skipFirst := rc == actor && e.CurrentActor == actor && !sp.IsDebuff && !isDebuffBuffState(sp.StateID)
		line := buildActiveBuffStatusDeltaLine(actorRef, sp, dur, shieldVal, shieldState, injectedMods, skipFirst, 0, label)
		if out, _, ok := rt.ApplyActiveBuffDeltaLocked(actor, rc, sk, []SkillFWDeltaLine{line}); ok && out.AppliedLines > 0 {
			applied++
		}
	}
	return applied
}

func hasEffectiveConfigMods(stateID int32) bool {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, m := range mgr.BuffModifiersForState(stateID) {
		if m.Value != 0 {
			return true
		}
	}
	return false
}

func buildActiveBuffStatusDeltaLine(actorRef SkillFWActorRef, sp ActiveBuffSpec, dur int32, shieldVal int32, shieldState bool, injectedMods []AttrModifier, skipFirst bool, topUpWant int32, label string) SkillFWDeltaLine {
	var effectRef SkillFWEffectPresentationRef
	var param1 float32
	var uses int32
	var shieldTick int32
	var appliedVal int64
	if shieldState {
		if shieldVal > 0 {
			shieldTick = shieldVal
			appliedVal = int64(shieldVal)
			param1 = float32(shieldVal)
			effectRef = SkillFWEffectPresentationRef{Space: SkillFWSpaceBuffEffect, ID: PseudoBuffEffectShield}
		}
	} else {
		uses = sp.Uses
	}
	prov := SkillFWWriteProvenance{Ownership: SkillFWOwnNew, Display: label}
	status := &SkillFWStatusInstance{
		StateID:       sp.StateID,
		Space:         SkillFWSpaceBuffState,
		ItemShowID:    sp.ItemShowID,
		Source:        actorRef,
		Applied:       SkillFWAppliedPayload{Value: appliedVal},
		Remaining:     SkillFWLifetime{Total: dur, Remaining: dur},
		IsNew:         true,
		IsDebuff:      sp.IsDebuff,
		SkipFirstTick: skipFirst,
		ShieldTick:    shieldTick,
		Uses:          uses,
		Label:         label,
		Mods:          append([]AttrModifier(nil), injectedMods...),
		Param1:        param1,
		TopUpWant:     topUpWant,
		EffectRef:     effectRef,
		Provenance:    prov,
	}
	return SkillFWDeltaLine{
		Field:      SkillFWFieldStatus,
		Op:         SkillFWDeltaAdd,
		Value:      appliedVal,
		Buff:       status,
		EffectRef:  effectRef,
		Provenance: prov,
	}
}

func (e *CombatEngine) applyActiveDispelDeltaLocked(actor, target *CombatFighter, sk *CombatSkill, dispelType int32, count int, label string) int {
	if e == nil || target == nil {
		return 0
	}
	// [CALIBRATED-USER-AUTH-20261208] HOLD-HERO-08b: hostile active buff-dispel (dispelType==1,
	// opposing side) respects Effect Hit vs Effect Resistance unless the skill explicitly specifies
	// "无视状态抗性"/"无视抗性"/"必定". Self/ally cleanse (dispelType==2) bypasses resistance.
	if dispelType == 1 && actor != nil && actor.Side != target.Side && !dispelSkillIgnoresResist(sk) {
		if !hasDispellableBuffOfType(target, 1) {
			return 0
		}
		if e.hostileDispelResistedLocked(actor, target, sk, label+":resist") {
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(target.Side),
				Pos:      target.Position,
				EffectID: PseudoBuffEffectResist,
			})
			return 0
		}
	}
	if count < 0 {
		count = 0
	}
	rt := e.SkillFWLiveLocked()
	line := SkillFWDeltaLine{
		Field:      SkillFWFieldDispel,
		Op:         SkillFWDeltaRemove,
		DispelType: dispelType,
		Value:      int64(count),
		Provenance: SkillFWWriteProvenance{Ownership: SkillFWOwnNew, Display: label},
	}
	out, _, ok := rt.ApplyActiveBuffDeltaLocked(actor, target, sk, []SkillFWDeltaLine{line})
	if !ok {
		return 0
	}
	return out.AppliedLines
}

func (e *CombatEngine) applyActiveShortenDeltaLocked(actor, target *CombatFighter, sk *CombatSkill, shorten int, label string) int {
	if e == nil || target == nil || shorten <= 0 {
		return 0
	}
	rt := e.SkillFWLiveLocked()
	line := SkillFWDeltaLine{
		Field:      SkillFWFieldShorten,
		Op:         SkillFWDeltaAdd,
		Value:      int64(shorten),
		Provenance: SkillFWWriteProvenance{Ownership: SkillFWOwnNew, Display: label},
	}
	out, _, ok := rt.ApplyActiveBuffDeltaLocked(actor, target, sk, []SkillFWDeltaLine{line})
	if !ok {
		return 0
	}
	return out.AppliedLines
}

func activeBuffRandomCause(sk *CombatSkill, spec ActiveBuffSpec, gate string) string {
	overview, level := int32(0), int32(0)
	if sk != nil {
		overview, level = sk.OverviewID, sk.SkillLevel
	}
	return "active-state:" + itoa32(overview) + ":" + itoa32(level) + ":" +
		itoa32(spec.StateID) + ":" + gate
}

type activeSpecFieldOverride struct {
	itemShow int32
	setProb  int32 // >0 overrides Probability
	setDur   int32 // >0 overrides Duration
	minDur   int32 // >0 sets Duration when Duration <= 0
}

type activeSpecAdjustPolicy struct {
	dropItemShows    []int32
	dropShieldStates bool
	overrides        []activeSpecFieldOverride
}

var activeSpecAdjustRules = buildActiveSpecAdjustRules()

func buildActiveSpecAdjustRules() map[int32]activeSpecAdjustPolicy {
	entries := []struct {
		ids    []int32
		policy activeSpecAdjustPolicy
	}{
		// 摩根 S2：3 条被动减益（攻击力/速度/暴击伤害下降）仅由被动触发，禁止自挂。
		{[]int32{15014102}, activeSpecAdjustPolicy{dropItemShows: []int32{50999201, 50999209, 50999204}}},
		// 换色苏利尔 S2 家族：〈不屈〉由 part04S022002Rule 按 HP>=50% 条件被动接管。
		{[]int32{15022002, 15022004, 15022011, 15022012, 15022013, 15022014}, activeSpecAdjustPolicy{dropItemShows: []int32{50999504}}},
		// 换色苏利尔 S3 家族：全队〈免疫〉由 part04S022003Rule 按己方不屈条件接管。
		{[]int32{15022003, 15022005, 15022006}, activeSpecAdjustPolicy{dropItemShows: []int32{50999503}}},
		// 谢珀特 S2/觉醒：〈隐匿〉仅由被动触发（event_round_t225.go 的 t225Start14702 接管）。
		{[]int32{15014702, 15014704}, activeSpecAdjustPolicy{dropItemShows: []int32{50999505}}},
		// 副会长今井觉醒 S2：〈隐匿〉与〈攻击力上升〉属阵亡触发被动（skills_bulk_part02_complex 接管）。
		{[]int32{15012604}, activeSpecAdjustPolicy{dropItemShows: []int32{50999505, 50999001}}},
		// 薇拉觉醒 S3：全队〈防御力上升〉与挑衅条件自盾由 skills_full_mod_part03 独占。
		{[]int32{15015704}, activeSpecAdjustPolicy{dropItemShows: []int32{50999002, 50999701}}},
		// 薇拉 S3：全队〈防御力上升〉无条件 100% 持续 1 回合，不被挑衅概率串染。
		{[]int32{15015703}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{{itemShow: 50999002, setProb: 100, minDur: 1}}}},
		// 刀狩行光 S3（15005103）：〈共感领域〉(50999613→50051310) 须在攻击前对主目标外随机 1 名敌方施加，
		// 由 skills_full_mod_part02 PreCast 独占，禁止通用 Slot 6 伤害后挂给主目标。
		{[]int32{15005103}, activeSpecAdjustPolicy{dropItemShows: []int32{50999613}}},
		// 世隙观者狸鞠 S3 / 觉醒 S3（15022203/04）：〈时序封锁〉(50999610→50222310) 须在伤害前由 part04S022203Rule PreCast 施加，
		// 仅保留〈束缚〉(50999609) 在 Slot 6 伤害后结算。
		{[]int32{15022203, 15022204}, activeSpecAdjustPolicy{dropItemShows: []int32{50999610}}},
		// 短角蜥戴恩觉醒 S3（15003004）：〈持续恢复〉(50999804) 仅在击杀敌人时由 t47KillHotLocked 赋予，
		// 禁止通用 Slot 6 无条件挂载（同时保留 batch8_awake_state_t278 解析规则供 t47NamedSpecs 复用）。
		{[]int32{15003004}, activeSpecAdjustPolicy{dropItemShows: []int32{50999804}}},
		// 绀紫之心 S1：〈裂电激雷〉(50451110) 由 skills_full_mod_part04 Slot 4 独占，防止 Slot 6 双挂独立 DOT。
		{[]int32{15405101}, activeSpecAdjustPolicy{dropItemShows: []int32{50451110}}},
		// 女神候补生 S3 / 觉醒 S3：按敌方人数分支的〈攻击力下降〉/〈攻击力大幅下降〉由 part04S045303Rule 独占，
		// 禁止通用 Slot 6 无条件追加 50999201 导致单敌双降攻或 2~4 敌重复施加。
		{[]int32{15405303, 15405304}, activeSpecAdjustPolicy{dropItemShows: []int32{50999201}}},
		// 绀紫之心 S3：〈裂电激雷〉由 part04S045103Rule 独占；自身〈速度上升〉100% 持续 2 回合。
		{[]int32{15405103}, activeSpecAdjustPolicy{
			dropItemShows: []int32{50451110},
			overrides:     []activeSpecFieldOverride{{itemShow: 50999009, setProb: 100, setDur: 2}},
		}},
		// 绀紫之心觉醒 S3：除 15405103 外，〈限次无敌〉(50999506→40500001) 由 part04S045103Rule 在命中处于电击目标时条件付与，禁止无条件预挂。
		{[]int32{15405104}, activeSpecAdjustPolicy{
			dropItemShows: []int32{50451110, 50999506},
			overrides:     []activeSpecFieldOverride{{itemShow: 50999009, setProb: 100, setDur: 2}},
		}},
		// 雷神觉醒 S3：全队〈限次无敌〉(50999506→50138310 Uses=1) 已由 skills_full_mod_part02 PostCastPreSnapshot 接管。
		{[]int32{15013803}, activeSpecAdjustPolicy{dropItemShows: []int32{50999506}}},
		// 斯莫克 S3：〈神火印记〉/〈灭绝神火〉(50161310, 50161320) 已由 phase2a_hero_p0_20261123 smokoApplyExactBrandLocked 接管。
		{[]int32{15016103}, activeSpecAdjustPolicy{dropItemShows: []int32{50161310, 50161320}}},
		// 希斯缇娜 / 特化：〈复归禁止〉(50999805 / 50999855) 由 battle_start_t311 在回合结束按条件触发。
		{[]int32{15022202, 15022205}, activeSpecAdjustPolicy{dropItemShows: []int32{50999805}}},
		{[]int32{15022206}, activeSpecAdjustPolicy{dropItemShows: []int32{50999855}}},
		// 换色希里乌斯 S2 / R3 / R6：〈必定闪避〉(50079210→50216241) 为开战/回合末被动触发，由 skillsFullPart04ComplexRule 独占。
		{[]int32{15021602, 15021615, 15021616}, activeSpecAdjustPolicy{dropItemShows: []int32{50079210}}},
		// 拉莉斯专武 +20/+30：不可解除的〈复归禁止〉(50999855→50162610) 已由 lvNPassive 携带并于 passive.go dur=2 施放自挂。
		{[]int32{15016213, 15016214}, activeSpecAdjustPolicy{dropItemShows: []int32{50999855}}},
		// 行路踏雪格蕾丝 S3 / 科技3：〈防护罩〉(>=50% HP) 由 skills_full_mod_part03 精确按级系数施加，
		// 〈限次无敌〉(<50% HP，1次) 由 part03Wave2Complex / skills_full_mod_part03 按生命比例条件付与，禁止通用 Desc2 无条件预挂。
		{[]int32{15019203, 15019204}, activeSpecAdjustPolicy{dropItemShows: []int32{50999506, 50999701}}},
		// 纱卡布拉 S3/专武：〈持续恢复〉由 part04S022103Rule 按己方生命<50% 条件接管。
		{[]int32{15022103, 15022111, 15022112, 15022113, 15022114}, activeSpecAdjustPolicy{dropItemShows: []int32{50999804}}},
		// 菲蒂 S1 / 中庭巨蟒 S2 / 修罗 EW S2：Desc2 50999701 仅用于图鉴展示，运行时过滤消除 0 值假盾。
		{[]int32{15001601, 15001604, 15018302, 15018304, 15004612, 15004613, 15004614, 15004622, 15004623, 15004624}, activeSpecAdjustPolicy{
			dropItemShows:    []int32{50999701},
			dropShieldStates: true,
		}},
		// 黑灵之心 EW20 S3：〈命中率上升〉仅属回合开始被动。
		{[]int32{15405213}, activeSpecAdjustPolicy{dropItemShows: []int32{50999014}}},
		// SP 蕾拉 S3：全队〈速度上升〉持续 2 回合（〈不屈〉维持 1 回合）。
		{[]int32{15021506, 15021507, 15021509}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{{itemShow: 50999009, setDur: 2}}}},
		// 会计莉兹贝思 S3 / 觉醒 S3：〈吸引火力〉(50999510→40300002) 由 skills_full_mod_part02 仅赋予最大生命值最高的单个己方目标，
		// 禁止通用 Desc2 将 50127330 施加给全体己方目标。
		{[]int32{15012703, 15012704}, activeSpecAdjustPolicy{dropItemShows: []int32{50999510}}},
		// 安姬蒂特 S3 / 觉醒 S3：非演习时无视抵抗的〈防御力下降〉(50999202) 与 15402604 全队 20% 护盾(50999701)
		// 由 skills_full_mod_part04 独占，防止演习 PvP 泄漏破甲及 PvE 双挂。
		{[]int32{15402603}, activeSpecAdjustPolicy{dropItemShows: []int32{50999202}}},
		{[]int32{15402604}, activeSpecAdjustPolicy{dropItemShows: []int32{50999202, 50999701}}},
		// 科洛蒂娅 S3：〈防御力下降〉由 part04 仅对存在增益状态的目标施加。
		{[]int32{15400203}, activeSpecAdjustPolicy{dropItemShows: []int32{50999202}}},
		// A-P0-12：璀璨猎刃（15402302 及专武 15402311..14）的〈命中率降低〉(50999214) 仅在 100 CP 反击时由 part04S042302Rule 施加，禁止主动普放泄漏及反击双掷骰。
		{[]int32{15402302, 15402311, 15402312, 15402313, 15402314}, activeSpecAdjustPolicy{dropItemShows: []int32{50999214}}},
		// 轰雷 S3/专武 & 短剑 S3 & 黑蝎觉醒 S3：自身 2 回合〈攻击力上升〉已由 PreCast 在伤害前施加。
		{[]int32{15402103, 15402111, 15402112, 15402113, 15402114, 15402203, 15002104}, activeSpecAdjustPolicy{dropItemShows: []int32{50999001}}},
		// 短剑觉醒/专武 S3：自身 2 回合〈攻击力上升〉与〈速度上升〉已由 PreCast 在伤害前施加。
		{[]int32{15402204, 15402211, 15402212, 15402213, 15402214}, activeSpecAdjustPolicy{dropItemShows: []int32{50999001, 50999009}}},
		// 娜娜因 S2/觉醒：主动段全部减益（攻降/命中降/不可强化）与〈防护罩〉持续 2 回合。
		{[]int32{15017802, 15017804}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{
			{itemShow: 50999201, setDur: 2},
			{itemShow: 50999214, setDur: 2},
			{itemShow: 50999607, setDur: 2},
			{itemShow: 50999701, setDur: 2},
		}}},
		// 破雷菲蒂 S2：自身/全队 2 回合〈速度上升〉由 text_derived_t67 独占。
		{[]int32{15000802}, activeSpecAdjustPolicy{dropItemShows: []int32{50999009}}},
		// 奈莫菲拉觉醒 S3 / 粉鸢希尔维娅觉醒 S2：自身 2 回合〈防御力上升〉已由 PreCast 在伤害前施加。
		{[]int32{15006504, 15001204}, activeSpecAdjustPolicy{dropItemShows: []int32{50999002}}},
		// 猎犬蕾拉 S1：自身〈速度上升〉无条件 100% 持续 1 回合，不被追击概率串染。
		{[]int32{15000201}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{{itemShow: 50999009, setProb: 100, setDur: 1}}}},
		// 杰西 S2/专武：全体己方〈防御力上升〉按原文持续 2 回合。
		{[]int32{15006802, 15006811, 15006812, 15006813, 15006814}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{{itemShow: 50999002, setDur: 2}}}},
		// 辛迪 EW20/30 S2 双形态：〈攻击力上升〉与〈暴击伤害上升〉为攻击后被动。
		{[]int32{15006613, 15006614, 15006623, 15006624}, activeSpecAdjustPolicy{dropItemShows: []int32{50999001, 50999004}}},
		// 裂爪秃鹫 S3（15708203/15708206）：〈电击〉仅在电击引爆成功后由 part04 扩散施加，禁止无条件预挂主目标。
		{[]int32{15708203, 15708206}, activeSpecAdjustPolicy{dropItemShows: []int32{50999802}}},
		// 裂爪秃鹫 S2（15708202）：自身〈速度上升〉2 回合为无条件 100%，不被后句追击 50% 概率串染。
		{[]int32{15708202}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{{itemShow: 50999009, setProb: 100, setDur: 2}}}},
		// 识藏明锋（15019202/05/06）：〈攻击力上升〉仅在敌方无识藏明锋的回合结束被动触发，非主动施放直接付与。
		{[]int32{15019202, 15019205, 15019206}, activeSpecAdjustPolicy{dropItemShows: []int32{50999001}}},
		// 基多拉幼体 S1（15910601）：〈防御力下降〉仅在追加「暗物质冲击」时全体 50% 2 回合施加，主单体技能不直挂。
		{[]int32{15910601}, activeSpecAdjustPolicy{dropItemShows: []int32{50999202}}},
		// 15005082：眩晕 75% 1 回合、防御力下降 100% 2 回合（不被前句 75% 串染）。
		{[]int32{15005082}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{{itemShow: 50999202, setProb: 100, setDur: 2}}}},
		// 15105402/04/99：「挑衅全体敌人，有 100% 概率造成 命中率下降 状态，持续 2 回合」两态同属 2 回合。
		{[]int32{15105402, 15105404}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{
			{itemShow: 50999607, setDur: 2},
			{itemShow: 50999214, setDur: 2},
			{itemShow: 50999701, setDur: 1},
		}}},
		{[]int32{15105499}, activeSpecAdjustPolicy{overrides: []activeSpecFieldOverride{
			{itemShow: 50999607, setDur: 2},
			{itemShow: 50999214, setDur: 2},
			{itemShow: 50999701, setDur: 2},
		}}},
	}
	rules := make(map[int32]activeSpecAdjustPolicy, 68)
	for _, entry := range entries {
		for _, id := range entry.ids {
			rules[id] = entry.policy
		}
	}
	return rules
}

// lane1AdjustActiveSpecs 在主动技能落子阶段按声明式策略表收窄/校正 Desc2 条目。
func lane1AdjustActiveSpecs(sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if sk == nil || len(specs) == 0 {
		return specs
	}
	policy, ok := activeSpecAdjustRules[sk.OverviewID]
	if !ok {
		return specs
	}
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		if policy.dropShieldStates && isShieldBuffState(sp.StateID) {
			continue
		}
		dropped := false
		for _, id := range policy.dropItemShows {
			if sp.ItemShowID == id {
				dropped = true
				break
			}
		}
		if dropped {
			continue
		}
		for _, ov := range policy.overrides {
			if sp.ItemShowID != ov.itemShow {
				continue
			}
			if ov.setProb > 0 {
				sp.Probability = ov.setProb
			}
			if ov.setDur > 0 {
				sp.Duration = ov.setDur
			}
			if ov.minDur > 0 && sp.Duration <= 0 {
				sp.Duration = ov.minDur
			}
		}
		out = append(out, sp)
	}
	return out
}

// --- Consolidated from buff_duration_verified_t338.go, skills_bulk_part03_p0_t199_self_target.go ---

// t338VerifiedDur 保留逐格核验持续回合兜底映射（既有条目已由原生未掩码 I18n 解析覆盖）。
var t338VerifiedDur = map[int32]map[int32]int32{}

// t338ApplyVerifiedDuration 把逐格核验表写到 spec 上；只在默认值上补位。
func t338ApplyVerifiedDuration(overviewID, level int32, out []ActiveBuffSpec) []ActiveBuffSpec {
	if len(out) != 1 {
		return out
	}
	m, ok := t338VerifiedDur[overviewID]
	if !ok {
		return out
	}
	d, ok := m[level]
	if !ok || d < 2 {
		return out
	}
	if out[0].Duration != 1 {
		return out
	}
	out[0].Duration = d
	return out
}

// skillsBulkPart03NativeSelfCleanseDirection redirects 15900311's exact clause
// "为自身清除2个减益状态" to the cast actor instead of liveTargets.
func skillsBulkPart03NativeSelfCleanseDirection(actor *CombatFighter, sk *CombatSkill) (target *CombatFighter, count int, ok bool) {
	if actor == nil || sk == nil || sk.OverviewID != 15900311 || sk.SkillLevel != 1 {
		return nil, 0, false
	}
	return actor, 2, true
}

// applyActiveClauseNameDurations 按主动段句内状态名就近绑定「持续 N (个|状态)?回合」，
// 修正多状态顺序与 Desc2 不一致导致时长互换（如 15100302/15107302/15105302/15005082/15103107/15900715/15902445）
// 或因共享「持续 N 回合」/跨段条目数量不等回落为 1 回合（如 15009704/15004812/15900303/15900918/15904108/15905002）。
// 仅更新能与主动段明确状态名+持续子句绑定的条目，未匹配条目保持原值（fail-closed）。
func applyActiveClauseNameDurations(mgr *config.ConfigManager, desc string, out []ActiveBuffSpec) {
	if mgr == nil || desc == "" || len(out) == 0 {
		return
	}
	active, _, _ := strings.Cut(strings.ReplaceAll(desc, "\\n", "\n"), "\n")
	plain := skilltext.StripMarkup(active)
	if !reActiveDur.MatchString(plain) {
		return
	}
	type nameEntry struct {
		specIdx int
		aliases []string
	}
	entries := make([]nameEntry, 0, len(out))
	for i, sp := range out {
		show, ok := mgr.GetItemShow(sp.ItemShowID)
		if !ok || show == nil {
			continue
		}
		name := strings.TrimSpace(show.Name)
		if name == "" {
			continue
		}
		aliases := []string{name}
		switch name {
		case "攻击力上升":
			aliases = append(aliases, "攻击上升")
		case "攻击力下降":
			aliases = append(aliases, "攻击下降")
		case "防御力上升":
			aliases = append(aliases, "防御上升")
		case "防御力下降":
			aliases = append(aliases, "防御下降")
		}
		entries = append(entries, nameEntry{specIdx: i, aliases: aliases})
	}
	if len(entries) == 0 {
		return
	}
	bound := make(map[int]int32, len(out))
	for _, sent := range strings.FieldsFunc(plain, func(r rune) bool {
		return r == '。' || r == '；' || r == ';' || r == '\n'
	}) {
		var pending []int
		for _, seg := range strings.FieldsFunc(sent, func(r rune) bool {
			return r == '，' || r == ',' || r == '、'
		}) {
			var hit []int
			for _, ent := range entries {
				matched := false
				for _, al := range ent.aliases {
					if strings.Contains(seg, al) {
						matched = true
						break
					}
				}
				if matched {
					hit = append(hit, ent.specIdx)
				}
			}
			if len(hit) > 0 {
				pending = hit
			}
			ms := reActiveDur.FindAllStringSubmatch(seg, -1)
			if len(ms) == 0 || len(pending) == 0 {
				continue
			}
			if len(ms) == 1 {
				if v, err := strconv.Atoi(ms[0][1]); err == nil && v > 0 {
					if v > 10 {
						v = 10
					}
					for _, idx := range pending {
						if _, exists := bound[idx]; !exists {
							bound[idx] = int32(v)
						}
					}
				}
				pending = nil
				continue
			}
			for i := 0; i < len(ms) && i < len(pending); i++ {
				if v, err := strconv.Atoi(ms[i][1]); err == nil && v > 0 {
					if v > 10 {
						v = 10
					}
					idx := pending[i]
					if _, exists := bound[idx]; !exists {
						bound[idx] = int32(v)
					}
				}
			}
			pending = nil
		}
	}
	for idx, dur := range bound {
		out[idx].Duration = dur
	}
}
