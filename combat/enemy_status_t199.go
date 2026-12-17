package combat

// t199 —— 敌人/BOSS 主动技能的原文直效通道（驱散/净化严格化 + 概率锚定）。
//
// 依据 docs/analysis/complete_skill_repair_v2/enemy_status/ 的 census（对 t156 台账
// pending_* 的 1180 个 (skill,level) 实测现状）：
//   - pending_dispel 102 cell 里 **99 cell 的原文明确写了「解除…N 个增益状态」，但通用解析器
//     只认「解除强化/个强化状态」这类固定短语，写成「增益状态」就整句漏掉**；
//   - 8 cell 的驱散带句内概率（「有 50% 的概率解除目标 1 个增益状态」），DispelSpec.Probability
//     恒 0 ⇒ 变成必定驱散；
//   - pending_prob_state/control 209 cell 里 9 cell 的原文有明确「N% 的概率」，旧
//     activeProbabilityValues 的属性语境词会把它们丢掉 ⇒ 概率被读成 100（必中）。
//
// 纪律：
//  1. 只服务 IsEnemyExclusiveSkill 的敌方主动技能；玩家侧 t52/t67 的既有结论一字不动；
//  2. 只认原文明确措辞（动词 + 增益/减益方向 + N 个/全部 + 句内概率），抽不到即不做；
//  3. 数量/类别/概率/时长都不猜，宁可少做也不越权。

import (
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
)

var (
	reT199Tag        = regexp.MustCompile(`<[^>]*>`)
	reT199ProbBase   = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*的?\s*(?:概率|几率|机率)`)
	reT199ProbRaise  = regexp.MustCompile(`(?:概率|几率|机率)\s*(?:提升|提高|增加|\+|＋)\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reT199DispelVerb = regexp.MustCompile(`解除|驱散|净化|清除|移除|消除`)
	// 数量只认「N 个」且**后面不是回合/次**（「每7个回合」是周期不是数量；Go RE2 无
	// 前瞻，故把后缀也纳入匹配，再在 t199CountInClause 里跳过带后缀的命中）。
	reT199Count       = regexp.MustCompile(`([0-9]+|[一二两三四五])\s*个(回合|次)?`)
	reT199Dur         = regexp.MustCompile(`(?:持续|持续时间)\s*([0-9]+)\s*个?回合`)
	reT199ReduceGain  = regexp.MustCompile(`(?:增益状态|强化状态|增益效果)[^，,。；;]{0,8}?减少\s*([0-9]+)\s*回合`)
	reT199AllState    = regexp.MustCompile(`(?:全部|所有)\s*(?:的)?\s*[〈<]?(?:增益|减益|负面|弱化|强化|状态|效果)`)
	reT199AllNonState = regexp.MustCompile(`(?:全部|所有)(?:己方|友方|我方|敌方|目标|技能)`)
	reT199CondDispel  = regexp.MustCompile(`(?:成功解除|解除成功|成功清除|清除成功|若解除|若清除|每解除|每清除)`)
	reT199ProbTail    = regexp.MustCompile(`有\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*的?\s*(?:概率|几率|机率)\s*$`)
	reT199Newline     = regexp.MustCompile(`\n`)
)

// t199Plain 去富文本标签（原文数字常被 <color> 包住）。
func t199Plain(desc string) string { return reT199Tag.ReplaceAllString(desc, "") }

// t199ActiveSection 取主动段（第一个换行之前），被动段不参与直效解析。
func t199ActiveSection(desc string) string {
	plain := t199Plain(desc)
	if i := reT199Newline.FindStringIndex(plain); i != nil {
		return plain[:i[0]]
	}
	return plain
}

// t199Clauses 按句号/分号切子句：概率与动词必须同句才算绑定（不跨句借概率）。
func t199Clauses(section string) []string {
	repl := strings.NewReplacer("；", "\n", ";", "\n", "。", "\n")
	return strings.Split(repl.Replace(section), "\n")
}

// t199AnchoredProbabilities 抽取锚定在「N% 的概率/几率/机率」上的基础概率序列。
//
// 与 t173（已独立验证 pass）同口径：先剥标签；排除「概率提升 N%」这类条件追加量
// （它不是基础概率）；按原文顺序返回，上限 100。
func t199AnchoredProbabilities(active string) []int32 {
	plain := t199Plain(active)
	raises := map[string]bool{}
	for _, m := range reT199ProbRaise.FindAllStringSubmatch(plain, -1) {
		raises[m[1]] = true
	}
	out := make([]int32, 0, 4)
	for _, m := range reT199ProbBase.FindAllStringSubmatch(plain, -1) {
		if raises[m[1]] && len(out) > 0 {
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
		out = append(out, int32(v+0.5))
	}
	return out
}

// t199IsEnemyActiveSkill 门禁：确凿敌方专属 + 非被动 + 施法者为敌方。
func t199IsEnemyActiveSkill(actor *CombatFighter, sk *CombatSkill) bool {
	if sk == nil || sk.IsPassive || sk.OverviewID <= 0 {
		return false
	}
	if actor != nil && !actor.usesEnemySkillDefinitions() {
		return false
	}
	mgr := config.GetConfigManager()
	return mgr != nil && mgr.IsEnemyExclusiveSkill(sk.OverviewID)
}

type t199DispelParse struct {
	verb           string
	targetType     int32
	count          int
	probability    int32
	shorten        int
	skippedTrigger bool
}

var t199DispelCache sync.Map // "ov/lv" -> t199DispelParse

// t199CommaClauses 按逗号切分句内子句，用于隔离无关动词（如「强化友军」「强化自身」）与数量限定词。
func t199CommaClauses(sent string) []string {
	repl := strings.NewReplacer("，", "\n", ",", "\n")
	return strings.Split(repl.Replace(sent), "\n")
}

// t199HasGainWord 判定驱散/缩短子句是否指向增益/强化状态；排除动词「强化友军/强化自身」与状态名「不可强化」。
func t199HasGainWord(clause string) bool {
	if strings.Contains(clause, "不可强化") || strings.Contains(clause, "禁止强化") || strings.Contains(clause, "无法强化") {
		return strings.Contains(clause, "增益")
	}
	return strings.Contains(clause, "增益") || strings.Contains(clause, "强化状态") || strings.Contains(clause, "强化效果")
}

// t199IsAllCountClause 区分「全部/所有增益(减益)状态」与「全部己方目标/所有目标/所有技能冷却」。
func t199IsAllCountClause(clause string) bool {
	if reT199AllState.MatchString(clause) {
		return true
	}
	if _, ok := t199CountInClause(clause); ok {
		return false
	}
	if strings.Contains(clause, "全部") || strings.Contains(clause, "所有") {
		return !reT199AllNonState.MatchString(clause)
	}
	return false
}

// t199IsNonActionDispelClause 过滤条件回调句（「成功解除…时」「解除成功时」）与元描述（「使解除增益状态这一效果无视…」）。
func t199IsNonActionDispelClause(clause string) bool {
	if strings.Contains(clause, "不可解除") || strings.Contains(clause, "无法解除") ||
		strings.Contains(clause, "不能被清除") || strings.Contains(clause, "不可清除") ||
		strings.Contains(clause, "这一效果") {
		return true
	}
	trimmed := strings.TrimSpace(clause)
	if strings.HasSuffix(trimmed, "时") && reT199CondDispel.MatchString(trimmed) {
		return true
	}
	return false
}

// t199ParseDispel 逐子句解析「动词 + 方向 + 数量 + 句内概率 + 缩短时长」。
func t199ParseDispel(overviewID, level int32) t199DispelParse {
	key := strconv.Itoa(int(overviewID)) + "/" + strconv.Itoa(int(level))
	if v, ok := t199DispelCache.Load(key); ok {
		st, _ := v.(t199DispelParse)
		return st
	}
	var st t199DispelParse
	text := t199ExactText(overviewID, level)
	if text == "" {
		t199DispelCache.Store(key, st)
		return st
	}
	for _, sent := range t199Clauses(t199ActiveSection(text)) {
		sent = strings.TrimSpace(sent)
		if sent == "" {
			continue
		}
		// 跳过延迟到回合开始/结束才触发的条件句（如 15016463「自身回合开始时，若自身仍处于防护罩状态，则为自身清除全部减益状态」），
		// 避免施放当刻提前净化；同时标记 skippedTrigger 禁止下游回退到旧 ParseDispelSpecFromDesc。
		if strings.Contains(sent, "回合开始时") || strings.Contains(sent, "回合结束时") {
			st.skippedTrigger = true
			continue
		}
		subClauses := t199CommaClauses(sent)
		for idx, rawClause := range subClauses {
			clause := strings.TrimSpace(rawClause)
			if clause == "" {
				continue
			}
			if t199IsNonActionDispelClause(clause) {
				st.skippedTrigger = true
				continue
			}
			// 支持「使目标增益状态减少 N 回合」（如 15006381）以及「缩短…增益状态…N 回合」。
			if !strings.Contains(clause, "冷却") && t199HasGainWord(clause) {
				if m := reT199ReduceGain.FindStringSubmatch(clause); m != nil {
					if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 10 {
						st.verb = "减少"
						st.targetType = 1
						st.shorten = v
						if pr := t199AnchoredProbabilities(clause); len(pr) > 0 {
							st.probability = pr[0]
						} else if idx > 0 {
							if pm := reT199ProbTail.FindStringSubmatch(strings.TrimSpace(subClauses[idx-1])); pm != nil {
								if prPrev := t199AnchoredProbabilities(subClauses[idx-1]); len(prPrev) > 0 {
									st.probability = prPrev[0]
								}
							}
						}
						t199DispelCache.Store(key, st)
						return st
					}
				}
			}
			verb := reT199DispelVerb.FindString(clause)
			if verb == "" {
				continue
			}
			if strings.Contains(clause, "冷却") && !strings.Contains(clause, "增益") &&
				!strings.Contains(clause, "减益") && !strings.Contains(clause, "弱化") && !strings.Contains(clause, "负面") {
				continue
			}
			typ := int32(0)
			hasGain := t199HasGainWord(clause)
			hasLoss := strings.Contains(clause, "减益") || strings.Contains(clause, "弱化") || strings.Contains(clause, "负面")
			switch {
			case hasGain:
				// 与旧口径一致：同时出现两个方向时按「解除强化」优先。
				typ = 1
			case hasLoss:
				typ = 2
			}
			if typ == 0 {
				continue
			}
			st.verb = verb
			st.targetType = typ
			if t199IsAllCountClause(clause) {
				st.count = 0
			} else if n, ok := t199CountInClause(clause); ok {
				st.count = n
			} else {
				st.count = 1
			}
			// 句内概率只认**动词之前**的那一段（若前一个逗号分段以「有 N% 的概率」结尾则继承该概率）。
			if verbIdx := strings.Index(clause, verb); verbIdx > 0 {
				if pr := t199AnchoredProbabilities(clause[:verbIdx]); len(pr) > 0 {
					st.probability = pr[0]
				}
			} else if pr := t199AnchoredProbabilities(clause); len(pr) > 0 {
				st.probability = pr[0]
			}
			if st.probability == 0 && idx > 0 {
				if pm := reT199ProbTail.FindStringSubmatch(strings.TrimSpace(subClauses[idx-1])); pm != nil {
					if prPrev := t199AnchoredProbabilities(subClauses[idx-1]); len(prPrev) > 0 {
						st.probability = prPrev[0]
					}
				}
			}
			if strings.Contains(clause, "缩短") && !strings.Contains(clause, "冷却") {
				if m := reT199Dur.FindStringSubmatch(clause); m != nil {
					if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 10 {
						st.shorten = v
					}
				}
			}
			t199DispelCache.Store(key, st)
			return st
		}
	}
	t199DispelCache.Store(key, st)
	return st
}

// t199CountInClause 取子句里第一个「N 个」数量（跳过「N个回合/N个次」这类周期写法）。
func t199CountInClause(clause string) (int, bool) {
	for _, m := range reT199Count.FindAllStringSubmatch(clause, -1) {
		if len(m) > 2 && m[2] != "" {
			continue
		}
		return t199CountValue(m[1]), true
	}
	return 0, false
}

func t199CountValue(s string) int {
	if v, err := strconv.Atoi(s); err == nil && v >= 0 && v <= 10 {
		return v
	}
	switch s {
	case "一":
		return 1
	case "二", "两":
		return 2
	case "三":
		return 3
	case "四":
		return 4
	case "五":
		return 5
	}
	return 1
}

// t199DispelSpecForActor 在既有 t67 结论之上补敌方原文写法（既有已解析的字段一律保留）。
func t199DispelSpecForActor(actor *CombatFighter, sk *CombatSkill) DispelSpec {
	base := t67DispelSpecForActor(actor, sk)
	if !t199IsEnemyActiveSkill(actor, sk) {
		return base
	}
	st := t199ParseDispel(sk.OverviewID, sk.SkillLevel)
	if st.targetType == 0 {
		// B-P0-04：当 t199 已显式跳过延迟/条件/否定驱散子句（如 15016463）且本技能无其他主动驱散子句时，
		// 严禁静默回退到旧 t67/ParseDispelSpecFromDesc。
		if st.skippedTrigger {
			return DispelSpec{}
		}
		return base
	}
	spec := base
	// 原文可判时以原文为准：既有 t52/t67 对「解除…增益状态」这类写法只给了默认值
	// （Count=1、Probability=0=必定），直接沿用会与原文的数量/概率不符。
	spec.IsDispel = true
	spec.TargetType = st.targetType
	spec.Count = st.count
	if spec.Shorten == 0 && st.shorten > 0 && st.targetType == 1 {
		spec.Shorten = st.shorten
	}
	// DispelSpec 的既有语义：Probability 0 与 100 都表示「必定」。原文没写概率句时显式置
	// 100，避免下游 t52Roll(0) 把「必定解除」当成「永不解除」。
	if st.probability > 0 {
		spec.Probability = st.probability
	} else {
		spec.Probability = 100
	}
	return spec
}

var t199TextCache sync.Map // "ov/lv" -> string

// t199ExactText 取合法等级精确原文（t144 唯一取源口；无原文返回空，不 near 回落）。
func t199ExactText(overviewID, level int32) string {
	key := strconv.Itoa(int(overviewID)) + "/" + strconv.Itoa(int(level))
	if v, ok := t199TextCache.Load(key); ok {
		s, _ := v.(string)
		return s
	}
	texts := t144ExactTexts(overviewID, level)
	out := ""
	for _, t := range texts {
		if strings.TrimSpace(t) != "" {
			out = t
			break
		}
	}
	t199TextCache.Store(key, out)
	return out
}
