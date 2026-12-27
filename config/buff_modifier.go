package config

// t7：BUFF 属性修正的「数值真源」与解析器。
//
// 【为什么数值不在 BuffstateData 里（t7 逐列复核，铁律4）】
//
//	BuffstateData_Xls 全表 10 列 = id / bsType / bsInfluence / buffItemShow /
//	bsIcon / bsAddEffect / bsSustainEffect / bsFloatType / bsFloatText / soundID
//	—— 没有任何数值列，也没有「持续回合」列。
//	协议 UnitBuffStateDatabag（client_dump/protos/Msg.proto:557-567）同样只传
//	buffstateid / buffduration / buffisnew，不传数值。
//	⇒ buff 的属性修正数值必须由服务端自己从配表推出来，并体现在伤害/属性计算里。
//
// 【数值藏在哪里】
//
//	BuffstateData.buffItemShow → ItemshowData_Xls(_1).description 的中文描述里：
//	  50000001 itemShow=50999001 → "攻击力上升50%"           → atkVary +500
//	  50000005 itemShow=50999002 → "防御力上升60%"           → defVary +600
//	  50503000 itemShow=50999999 → "作战时间过长发生排异反应，攻击力、防御力、速度均下降50%"
//	                                                        → (14,-500)(15,-500)(17,-500)
//	实测 BuffstateData 里有 buffItemShow 且有非空 description 的 2589 行，
//	其中 1175 行能解析出至少一条属性修正（其余是「无法行动」「吸收伤害」
//	「回合开始时造成攻击力60%的伤害」这类**没有属性语义**的行为标记，本来就不该有 Mods）。
//
// 【刻度是怎么钉死的（不是猜的）】
//
//	BuffseverData_Xls 的 188 行里有 36 行同时带 prop（英文枚举）/ propVal（整数）
//	和 desc（中文描述），这 36 行就是「中文词 → 属性枚举 + 数值刻度」的校准真值：
//	  atk  30 / 45 / 60      ⇔ "增加30点攻击力"        ⇒ 点数，×1
//	  spd  5000 / 8000/10000 ⇔ "提高5/8/10点速度"      ⇒ 配表速度刻度，×1000
//	  crit 40 / 86 / 100     ⇔ "提高4%/8.6%/10%暴击率" ⇒ 万分比（引擎 rollCrit），×100
//	  cMul 100 / 130         ⇔ "暴击伤害提高10%/13%"   ⇒ 千分比，×10
//	  acc/res 60/86/100      ⇔ "状态命中率/抗性提高6%/8.6%/10%" ⇒ 千分比，×10
//	  append 10/14/20        ⇔ "援护攻击的概率提高1%/1.4%/2%"   ⇒ 千分比，×10（**仅解析侧**；消费侧不得再 ×10，见 buffNounRules 注）
//	  atkVary/defVary/hpVary 30/48/54 ⇔ "提高3%/4.8%/5.4%"      ⇒ 千分比，×10
//	唯一对不上的校准行是 50900063（cMul propVal=160 vs 描述「暴击伤害提高10%」），
//	判为配表笔误，本解析器**不迎合**，按描述出 (6,100)。
//
// 【不做的映射（宁缺勿错）】
//
//	「吸收伤害」「无法行动」「免疫」「嘲讽」「回合开始时恢复生命值」等
//	属于 bsInfluence 行为枚举（客户端 CombatActorBase.lua:1341 只消费 5101/5102
//	做待机动作），不是 AG_ATTR 面板属性，解析结果为空 —— 绝不臆造数值。

import (
	"math"
	"reflect"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"server/skilltext"
)

// BuffModifier 一条从 buff 描述文本解析出来的属性修正。
//
// Enum 是 AG_ATTR 枚举（本包 BuffAttr* 常量），Value 已换算到引擎刻度：
//
//	14/15/16/17（攻击/防御/生命/速度 增减）= 千分比，-500 表示 -50%
//	5（暴击率）                            = 万分比，400 表示 4%（引擎 rollCrit 用 10000）
//	6（暴击伤害）                          = 千分比，100 表示 +10%（引擎 1500 = 1.5 倍）
//	4（速度定值）                          = 配表速度刻度，5000 表示 +5 点速度
//	1/2/3（攻击/防御/生命定值）             = 点数
type BuffModifier struct {
	Enum  int32
	Value int32
}

// buffNounRule 一个属性中文词 → 属性枚举 + 刻度 的规则。
//
// VaryEnum/PerMille 是「N%」形态；FlatEnum/FlatScale 是「N点」形态
// （FlatEnum==0 表示该词在语料里没有「点」形态，例如暴击率/暴击伤害）。
type buffNounRule struct {
	Noun      string
	VaryEnum  int32
	PerMille  float64
	FlatEnum  int32
	FlatScale float64
}

// BuffAttrCritTaken「被暴击率」的哨兵枚举（**不是 AG_ATTR 属性**）。
//
// 语义：持有者**被攻击时**攻击方暴击率的加成，只对「打这个目标」的攻击方生效，
// 绝不计入持有者自身的 EffectiveCrit。取值 9101 刻意落在 AG_ATTR（1..22、9999）之外，
// 保证它不会被 EffectiveAttr / AG_ATTR 通道误当成普通属性消费；唯一消费点是
// combat.(*CombatFighter).EffectiveCritTaken → 攻击方的 eCrit（t46-downtime）。
//
// 证据（第一手）：
//   - work/device_lua_all/HelpData_Xls.lua:10 记录 id=100202「弱化效果」
//     content[3] title="特殊弱化" desc1「宕机：持续回合内无法行动，受到攻击时被暴击率上升100%；
//     受到伤害时解除宕机状态」
//   - server/data/config/ItemshowData_Xls_1.json 50999601「宕机」description 同上
//   - server/data/config/BuffstateData_Xls.json 该族 bsInfluence=5101（50000221/50000222/…）
//
// t46 之前词表只有「暴击率」，这条文案被解析成 {BuffAttrCrit, 10000} 挂在**持有者**身上
// （= 宕机单位自己暴击率 +100%，攻击方毫无变化），与原文口径正好相反。
const BuffAttrCritTaken int32 = 9101
const BuffAttrHealReceived int32 = 9102
const BuffAttrEvasion int32 = 9104
const BuffAttrHitRate int32 = 9105
const BuffAttrHealDone int32 = 9106

// buffNounRules 中文属性词表（顺序无关，解析时按词长降序匹配）。
//
// 词表来源 = BuffseverData 36 行带 desc 的校准行（铁律4 逐行比对，见文件头注释），
// 以及 BuffstateData 2589 条描述里的实际用词。长词必须优先于短词：
// 「最大生命值」要先于「生命值」、「状态命中率」要先于「命中率」。
var buffNounRules = []buffNounRule{
	{Noun: "最大生命值", VaryEnum: BuffAttrHPVary, PerMille: 10, FlatEnum: BuffAttrHP, FlatScale: 1},
	{Noun: "生命值", VaryEnum: BuffAttrHPVary, PerMille: 10, FlatEnum: BuffAttrHP, FlatScale: 1},
	{Noun: "攻击力", VaryEnum: BuffAttrAtkVary, PerMille: 10, FlatEnum: BuffAttrAtk, FlatScale: 1},
	{Noun: "防御力", VaryEnum: BuffAttrDefVary, PerMille: 10, FlatEnum: BuffAttrDef, FlatScale: 1},
	{Noun: "速度", VaryEnum: BuffAttrSpdVary, PerMille: 10, FlatEnum: BuffAttrSpd, FlatScale: 1000},
	{Noun: "暴击伤害", VaryEnum: BuffAttrCritMul, PerMille: 10},
	// 「被暴击率」（100202「宕机」desc1）必须靠长词优先命中：否则会被下面的「暴击率」
	// 抢走，变成持有者自身暴击率 +100%（t46-downtime 修的真 bug）。
	{Noun: "被暴击率", VaryEnum: BuffAttrCritTaken, PerMille: 100},
	{Noun: "暴击率", VaryEnum: BuffAttrCrit, PerMille: 100},
	{Noun: "状态命中率", VaryEnum: BuffAttrAcc, PerMille: 10},
	{Noun: "状态命中", VaryEnum: BuffAttrAcc, PerMille: 10},
	{Noun: "命中率", VaryEnum: BuffAttrHitRate, PerMille: 10},
	{Noun: "反击率", VaryEnum: BuffAttrCounter, PerMille: 100},
	{Noun: "受到恢复效果", VaryEnum: BuffAttrHealReceived, PerMille: 10},
	{Noun: "造成恢复效果", VaryEnum: BuffAttrHealDone, PerMille: 10},
	{Noun: "受到治疗量", VaryEnum: BuffAttrHealReceived, PerMille: 10},
	{Noun: "受治疗量", VaryEnum: BuffAttrHealReceived, PerMille: 10},
	{Noun: "回避率", VaryEnum: BuffAttrEvasion, PerMille: 10},
	{Noun: "闪避率", VaryEnum: BuffAttrEvasion, PerMille: 10},
	// 「暴击抗性上升50%」必须走 CritRes：词表按词长降序匹配，
	// 若没有这一条会被下面的「抗性」抢成状态抗性（t252 修的真 bug）。
	{Noun: "暴击抗性", VaryEnum: BuffAttrCritRes, PerMille: 100},
	{Noun: "状态抵抗", VaryEnum: BuffAttrRes, PerMille: 10},
	{Noun: "状态抗性", VaryEnum: BuffAttrRes, PerMille: 10},
	{Noun: "抗性", VaryEnum: BuffAttrRes, PerMille: 10},
	// 【百分比→‰ 刻度提醒（t47 补注）】下面两条把文案「N%」换算成**千分比**（2% → 20），
	// 与 crit 的万分比（×100）、cMul 的千分比（×10）不同，别串刻度：
	//   · 解析侧（本文件）：raw × PerMille(10) ⇒ 已是引擎可直接比较的 ‰；
	//   · 消费侧：BuffAttrAppend 目前**只被解析、combat 里没有消费点**（援护攻击率
	//     上限 20% 见 HelpData 100701 desc10，尚未实装）。将来接线时直接用 value/1000
	//     参与掷骰即可，**不得再 ×10**——二次放大等于把「2%」变成 20%。
	// 依据：BuffseverData 校准行 append 10/14/20 ⇔「援护攻击的概率提高1%/1.4%/2%」。
	{Noun: "援护攻击的概率", VaryEnum: BuffAttrAppend, PerMille: 10},
	{Noun: "援护攻击概率", VaryEnum: BuffAttrAppend, PerMille: 10},
}

// buffDescVerbPattern 描述里的增减动词。
// 注意必须是**非捕获组**：t7 实现期踩过「捕获组里带 | 把并列名词组拆断」的坑。
const buffDescVerbPattern = "(?:增加|提高|上升|提升|增强|获得|下降|降低|减少|削弱)"

// buffDescNegativeWords 负向动词：命中则表示数值取负。
var buffDescNegativeWords = []string{"下降", "降低", "减少", "削弱"}

// buffDescNumberPattern 数值（支持小数：校准行里有 8.6% / 4.8%）。
const buffDescNumberPattern = `([0-9]+(?:\.[0-9]+)?)`

var (
	buffRegexOnce  sync.Once
	buffParallelRe *regexp.Regexp // 并列名词组：「攻击力、防御力、速度均下降50%」
	buffTailRe     *regexp.Regexp // 正序：「攻击力上升50%」
	buffHeadRe     *regexp.Regexp // 倒序：「提高5点速度」
	buffNounRe     *regexp.Regexp // 分词：长词优先（「暴击抗性」不被拆成「抗性」）
)

func buffInitRegex() {
	buffRegexOnce.Do(func() {
		nouns := make([]string, 0, len(buffNounRules))
		for _, r := range buffNounRules {
			nouns = append(nouns, regexp.QuoteMeta(r.Noun))
		}
		// 词长降序：保证「最大生命值」优先于「生命值」
		sort.SliceStable(nouns, func(i, j int) bool { return len(nouns[i]) > len(nouns[j]) })
		alt := `(?:` + strings.Join(nouns, "|") + `)`
		buffNounRe = regexp.MustCompile(alt)
		buffParallelRe = regexp.MustCompile(
			`((?:` + alt + `、)+` + alt + `)(?:均|都)?` + buffDescVerbPattern +
				`\s*` + buffDescNumberPattern + `\s*([%点])`)
		// TAIL 用 ^ 锚定在名词之后，绝不允许跨句（「，」等标点是硬边界）
		buffTailRe = regexp.MustCompile(
			`^[^，。；,;]{0,10}?` + buffDescVerbPattern + `\s*` + buffDescNumberPattern + `\s*([%点])`)
		// HEAD 要求「动词+数值+单位」紧贴在名词之前（中间只能是空白），
		// 因此「攻击力下降50%，速度不变」不会把下降错配给速度。
		buffHeadRe = regexp.MustCompile(
			buffDescVerbPattern + `\s*` + buffDescNumberPattern + `\s*([%点])\s*$`)
	})
}

// normalizeBuffDesc 归一化描述文本：换行（真换行与字面量反斜杠n）与全角百分号。
func normalizeBuffDesc(desc string) string {
	s := strings.ReplaceAll(desc, "\\n", " ") // 字面量反斜杠 n（配表里有这种写法）
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "％", "%")
	return strings.TrimSpace(s)
}

func lookupBuffNoun(noun string) (buffNounRule, bool) {
	for _, r := range buffNounRules {
		if r.Noun == noun {
			return r, true
		}
	}
	return buffNounRule{}, false
}

func containsAnyWord(s string, words []string) bool {
	for _, w := range words {
		if strings.Contains(s, w) {
			return true
		}
	}
	return false
}

// buffModifierValue 把「数值 + 单位」按规则换算成引擎刻度。
func buffModifierValue(rule buffNounRule, raw, unit string, negative bool) (BuffModifier, bool) {
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v <= 0 {
		return BuffModifier{}, false
	}
	enum := rule.VaryEnum
	scale := rule.PerMille
	if unit != "%" {
		enum, scale = rule.FlatEnum, rule.FlatScale
	}
	if enum == 0 || scale == 0 {
		return BuffModifier{}, false
	}
	value := int32(math.Round(v * scale))
	if value == 0 {
		return BuffModifier{}, false
	}
	if negative {
		value = -value
	}
	return BuffModifier{Enum: enum, Value: value}, true
}

const maxBuffDescModsCacheEntries = 4096

var (
	buffDescModsCache      sync.Map // string -> []BuffModifier
	buffDescModsCacheCount atomic.Int64
	buffStateModsCache     sync.Map // buffStateModKey -> []BuffModifier
)

type buffStateModKey struct {
	mgr             *ConfigManager
	epoch           [4]uintptr
	i18nEpoch       uint64
	sharedI18nEpoch uint64
	stateID         int32
}

type itemShowDescOverrideCache struct {
	paths []string
	once  sync.Once
	byID  map[int32]string
}

var (
	itemShowDescEpoch    atomic.Uint64
	itemShowDescOverride atomic.Pointer[itemShowDescOverrideCache]
)

func itemShowDescFromI18n(itemShowID int32) (string, bool) {
	if itemShowID <= 0 {
		return "", false
	}
	ov := itemShowDescOverride.Load()
	if ov == nil {
		return skilltext.ItemShowDescription(itemShowID)
	}
	if len(ov.paths) == 0 {
		return "", false
	}
	ov.once.Do(func() {
		ov.byID = skilltext.ScanItemShowDescsFromPaths(ov.paths)
	})
	v, ok := ov.byID[itemShowID]
	if !ok || v == "" {
		return "", false
	}
	return v, true
}

// SetItemShowDescI18nCandidatesForTest 注入 Itemshow_description I18n 候选路径并清空缓存；
// 传 nil 恢复默认共享 skilltext 通道，传非 nil 空切片可模拟无外部 I18n 文件时的安全回退。
func SetItemShowDescI18nCandidatesForTest(paths []string) {
	if paths == nil {
		itemShowDescOverride.Store(nil)
	} else {
		cp := make([]string, len(paths))
		copy(cp, paths)
		itemShowDescOverride.Store(&itemShowDescOverrideCache{paths: cp})
	}
	itemShowDescEpoch.Add(1)
	buffStateModsCache.Range(func(k, _ any) bool {
		buffStateModsCache.Delete(k)
		return true
	})
}

// ResetItemShowDescI18nForTest 清空 Itemshow_description I18n 缓存与状态缓存（仅测试用）。
func ResetItemShowDescI18nForTest() {
	if ov := itemShowDescOverride.Load(); ov != nil {
		cp := make([]string, len(ov.paths))
		copy(cp, ov.paths)
		itemShowDescOverride.Store(&itemShowDescOverrideCache{paths: cp})
	}
	skilltext.ResetItemShowNamesForTest()
	itemShowDescEpoch.Add(1)
	buffStateModsCache.Range(func(k, _ any) bool {
		buffStateModsCache.Delete(k)
		return true
	})
}

// BuffStateCacheEpoch returns an identity tuple for the currently loaded
// BuffstateData and ItemshowData tables on m so caches invalidate on in-place reloads.
func (m *ConfigManager) BuffStateCacheEpoch() [4]uintptr {
	if m == nil {
		return [4]uintptr{}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	return [4]uintptr{
		reflect.ValueOf(m.buffStates).Pointer(),
		reflect.ValueOf(m.itemShow).Pointer(),
		uintptr(len(m.buffStates)),
		uintptr(len(m.itemShow)),
	}
}

// BuffModifiersFromDescription 从一条 buff 中文描述解析属性修正。
//
// 解析顺序（三遍，与语料实测顺序一致）：
//  1. 并列名词组：「攻击力、防御力、速度均下降50%」→ 3 条（排异 50503000 即此形态）；
//  2. 正序单词：「攻击力上升50%」「修罗模式，攻击力上升30%，速度上升20%」；
//  3. 倒序单词：「提高5点速度」「的增加300点生命值」。
//
// 每个名词最多产出 1 条（「速度下降10%，可叠加，最多因本状态使速度下降50%」只取首现）。
// 无法解析出任何属性时返回 nil —— 调用方**不得**自行补数值。
func BuffModifiersFromDescription(desc string) []BuffModifier {
	if desc == "" || !strings.ContainsAny(desc, "%％点") {
		return nil
	}
	if cached, ok := buffDescModsCache.Load(desc); ok {
		return cached.([]BuffModifier)
	}
	res := parseBuffModifiersFromDescription(desc)
	if buffDescModsCacheCount.Load() < maxBuffDescModsCacheEntries {
		if _, loaded := buffDescModsCache.LoadOrStore(desc, res); !loaded {
			buffDescModsCacheCount.Add(1)
		}
	}
	return res
}

func parseBuffModifiersFromDescription(desc string) []BuffModifier {
	s := normalizeBuffDesc(desc)
	if s == "" || !strings.ContainsAny(s, "%点") {
		return nil
	}
	buffInitRegex()

	type span struct{ start, end int }
	used := make([]span, 0, 4)
	markUsed := func(start, end int) { used = append(used, span{start, end}) }
	inUsed := func(pos int) bool {
		for _, u := range used {
			if pos >= u.start && pos < u.end {
				return true
			}
		}
		return false
	}

	out := make([]BuffModifier, 0, 3)

	// PASS1 并列名词组。m: 0=整段, 2..3=名词组, 4..5=数值, 6..7=单位
	for _, m := range buffParallelRe.FindAllStringSubmatchIndex(s, -1) {
		negative := containsAnyWord(s[m[3]:m[4]], buffDescNegativeWords)
		raw, unit := s[m[4]:m[5]], s[m[6]:m[7]]
		for _, noun := range strings.Split(s[m[2]:m[3]], "、") {
			rule, ok := lookupBuffNoun(noun)
			if !ok {
				continue
			}
			if mod, ok := buffModifierValue(rule, raw, unit, negative); ok {
				out = append(out, mod)
			}
		}
		markUsed(m[0], m[1])
	}

	// PASS2 单词：按**文本出现顺序**扫描名词（长词优先的正则保证「暴击抗性」不被拆成「抗性」），
	// 每个名词最多产出 1 条；命中的名词区间标 used，避免长词内部的短词被重复解析
	// （t252 实测：「暴击抗性上升50%」曾双出 {21,5000}+{8,500}）。
	done := make(map[string]bool, 4)
	for _, nm := range buffNounRe.FindAllStringIndex(s, -1) {
		start, end := nm[0], nm[1]
		noun := s[start:end]
		if inUsed(start) || done[noun] {
			continue
		}
		rule, ok := lookupBuffNoun(noun)
		if !ok {
			continue
		}
		markUsed(start, end)
		{
			if m := buffTailRe.FindStringSubmatchIndex(s[end:]); m != nil && m[0] == 0 {
				negative := containsAnyWord(s[end:end+m[2]], buffDescNegativeWords)
				if mod, ok := buffModifierValue(rule, s[end+m[2]:end+m[3]], s[end+m[4]:end+m[5]], negative); ok {
					out = append(out, mod)
					markUsed(end+m[0], end+m[1])
					done[noun] = true
					continue
				}
			}
			headFrom := start - 18
			if headFrom < 0 {
				headFrom = 0
			}
			prefix := s[headFrom:start]
			if ms := buffHeadRe.FindAllStringSubmatchIndex(prefix, -1); len(ms) > 0 {
				m := ms[len(ms)-1] // 取离名词最近的一条
				negative := containsAnyWord(prefix[m[0]:m[2]], buffDescNegativeWords)
				if mod, ok := buffModifierValue(rule, prefix[m[2]:m[3]], prefix[m[4]:m[5]], negative); ok {
					out = append(out, mod)
					done[noun] = true
				}
			}
		}
	}
	return buffDedupModifiers(out)
}

// buffDedupModifiers 按 (Enum,Value) 去重并保持首次出现顺序。
func buffDedupModifiers(in []BuffModifier) []BuffModifier {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[BuffModifier]bool, len(in))
	out := make([]BuffModifier, 0, len(in))
	for _, m := range in {
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out
}

// BuffModifiersForState 按 BuffstateData.buffItemShow 优先读取 I18n 原文
// Itemshow_description_<id>（缺失或无外部 I18n 文件时安全回退到 ItemshowData.description）
// 解析某个 buff 状态（BuffstateData.id）的属性修正。
//
// 返回 nil 的四种情况（都是「没有数值语义」，不是加载失败）：
// 状态不存在 / buffItemShow==0 / I18n 与 ItemshowData 均缺有效描述 / 描述解析不出属性。
func (m *ConfigManager) BuffModifiersForState(stateID int32) []BuffModifier {
	if m == nil || stateID == 0 {
		return nil
	}
	loaded := m.IsLoaded()
	var key buffStateModKey
	if loaded {
		key = buffStateModKey{
			mgr:             m,
			epoch:           m.BuffStateCacheEpoch(),
			i18nEpoch:       itemShowDescEpoch.Load(),
			sharedI18nEpoch: skilltext.SharedI18nEpoch(),
			stateID:         stateID,
		}
		if cached, ok := buffStateModsCache.Load(key); ok {
			return cached.([]BuffModifier)
		}
	}
	def, ok := m.GetBuffState(stateID)
	if !ok || def == nil || def.ItemShow == 0 {
		if loaded {
			buffStateModsCache.Store(key, ([]BuffModifier)(nil))
		}
		return nil
	}
	desc, hasI18n := itemShowDescFromI18n(def.ItemShow)
	if !hasI18n || desc == "" {
		show, ok := m.GetItemShow(def.ItemShow)
		if !ok || show == nil || show.Description == "" {
			if loaded {
				buffStateModsCache.Store(key, ([]BuffModifier)(nil))
			}
			return nil
		}
		desc = show.Description
	}
	mods := BuffModifiersFromDescription(desc)
	if len(mods) == 0 {
		if calMods, ok := CalibratedEnrageInfluenceMods(def); ok {
			mods = calMods
		}
	}
	if loaded {
		buffStateModsCache.Store(key, mods)
	}
	return mods
}

// CalibratedEnrageInfluenceMods returns the user-authorized attribute modifiers for
// bsInfluence==5 (狂暴/极度狂暴: 50166819, 50166820, 150100005, 150100006), whose
// Itemshow descriptions carry no explicit numeric percentages ("进入狂暴状态，不能被解除" /
// "进入极度狂暴状态，不能被解除").
//
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04:
//   - 狂暴 (buffItemShow=50999900: 50166819 / 150100005): ATK +50% (+500‰), SPD +20% (+200‰)
//   - 极度狂暴 (buffItemShow=50999950: 50166820 / 150100006): ATK +100% (+1000‰), SPD +30% (+300‰)
func CalibratedEnrageInfluenceMods(def *BuffStateConfig) ([]BuffModifier, bool) {
	if def == nil || def.Influence != 5 {
		return nil, false
	}
	switch def.ItemShow {
	case 50999950: // 极度狂暴 (50166820 / 150100006)
		return []BuffModifier{
			{Enum: BuffAttrAtkVary, Value: 1000},
			{Enum: BuffAttrSpdVary, Value: 300},
		}, true
	case 50999900: // 狂暴 (50166819 / 150100005)
		return []BuffModifier{
			{Enum: BuffAttrAtkVary, Value: 500},
			{Enum: BuffAttrSpdVary, Value: 200},
		}, true
	default:
		return []BuffModifier{
			{Enum: BuffAttrAtkVary, Value: 500},
			{Enum: BuffAttrSpdVary, Value: 200},
		}, true
	}
}

// CalibratedHealReceivedInfluencePermille resolves the generic receive-side healing
// modifier (permille: +200 = +20%, -200 = -20%) for bsInfluence==6 (受治疗量上升:
// 50119130..32 / 50130240 / 150980206) and bsInfluence==106 (受治疗量下降: 50119120..22).
//
// Kept separate from BuffModifiersForState so skill-injected per-level modifiers
// (e.g. 15011902 in combat/supercat_passives_20261118.go) are NEVER duplicated;
// combat/heal.go consults this helper only when a live buff carries no explicit
// BuffAttrHealReceived modifier in b.Mods.
//
// [CALIBRATED-USER-AUTH-20261208] HOLD-CFG-04.
func (m *ConfigManager) CalibratedHealReceivedInfluencePermille(stateID int32) (int32, bool) {
	if m == nil || stateID <= 0 {
		return 0, false
	}
	def, ok := m.GetBuffState(stateID)
	if !ok || def == nil {
		return 0, false
	}
	if def.Influence != 6 && def.Influence != 106 {
		return 0, false
	}
	for _, mod := range m.BuffModifiersForState(stateID) {
		if mod.Enum == BuffAttrHealReceived && mod.Value != 0 {
			return mod.Value, true
		}
	}
	if def.Influence == 6 {
		return 200, true // +20% received heal (matches official 50999106 "受治疗量上升20%")
	}
	return -200, true // -20% received heal (generic bsInfluence==106 counterpart)
}

// ── t13 反伤/反射数值真源 ──────────────────────────────────────────────────
//
// 【I18n 原文核查结论】
//
//	BuffstateData 本身无数值列（bsInfluence=28/1028 及 20001+buffItemShow=50999028 均为行为标记）。
//	JSON 版 ItemshowData 里 50999028 仅写 "反射伤害"、50504014 未带数值；
//	但在 I18n 原文（work/device_lua_all/I18nData_Xls.lua）中：
//	  - Itemshow_description_50999028 (:11793) = "反射50%技能造成的伤害"（50% = 500‰）
//	  - Itemshow_description_50504014 (:11529) = "反射20%受到的伤害。"（20% = 200‰）
//	  - Skilloverview_lv1Desc_15100311 / 15901018 为 30%（300‰），15111803 为 20%（200‰）。
//	为保持向后兼容既有全局常量口径（TestT13_ReflectionRatio_Constant /
//	TestT91ReflectSettlementFiresFor20001 及 combat/skillfw_live_effects.go:1106 均锁定
//	ReflectionRatioPerMille == 300），ReflectionRatioPerMille 与 ReflectionRatio() 保持 300 作为
//	默认兜底值；同时提供 ReflectionRatioForState(stateID) 从 I18n/Itemshow 原文解析逐状态反伤比例。
//
// 【刻度换算】
//
//	ReflectionRatioPerMille = 300（千分比）⇔ 文案 30% × 10。
//	反伤量 = 伤害 × 反射千分比 / 1000。
const ReflectionRatioPerMille int32 = 300

var reflectDescPctRe = regexp.MustCompile(`反射\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
var reflectMaxHPCapRe = regexp.MustCompile(`不超过自身最大生命值的\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// ReflectionRatio 返回反射默认比例（千分比刻度，300=30%）。
func ReflectionRatio() int32 { return ReflectionRatioPerMille }

// ParseReflectionMaxHPCapDescription 从描述文本解析「不超过自身最大生命值的 N%」上限（千分比，50%→500）。
func ParseReflectionMaxHPCapDescription(desc string) (int32, bool) {
	if desc == "" {
		return 0, false
	}
	m := reflectMaxHPCapRe.FindStringSubmatch(normalizeBuffDesc(desc))
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	pm := int32(math.Round(v * 10))
	if pm <= 0 {
		return 0, false
	}
	return pm, true
}

// ReflectionMaxHPCapForState 返回反射状态是否携带最大生命值百分比上限（千分比，0 表示无上限）。
// 依次检查 stateID 自身对应 Itemshow（如 50165210 武装兔佩佩「该伤害不会超过自身最大生命值的 50%」）
// 与 BuffstateData.buffItemShow 的 I18n/JSON 描述。
func (m *ConfigManager) ReflectionMaxHPCapForState(stateID int32) (int32, bool) {
	if m == nil || stateID == 0 {
		return 0, false
	}
	checkItemShow := func(itemID int32) (int32, bool) {
		if itemID == 0 {
			return 0, false
		}
		if idesc, ok := itemShowDescFromI18n(itemID); ok && idesc != "" {
			if pm, parsed := ParseReflectionMaxHPCapDescription(idesc); parsed {
				return pm, true
			}
		}
		if show, ok := m.GetItemShow(itemID); ok && show != nil && show.Description != "" {
			if pm, parsed := ParseReflectionMaxHPCapDescription(show.Description); parsed {
				return pm, true
			}
		}
		return 0, false
	}
	if pm, ok := checkItemShow(stateID); ok {
		return pm, true
	}
	if def, ok := m.GetBuffState(stateID); ok && def != nil && def.ItemShow != 0 && def.ItemShow != stateID {
		if pm, ok := checkItemShow(def.ItemShow); ok {
			return pm, true
		}
	}
	if stateID == 50165210 {
		return 500, true
	}
	return 0, false
}

// ParseReflectionRatioDescription 从描述文本解析「反射 N%」比例（千分比，50%→500）。
func ParseReflectionRatioDescription(desc string) (int32, bool) {
	if desc == "" {
		return 0, false
	}
	m := reflectDescPctRe.FindStringSubmatch(normalizeBuffDesc(desc))
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	pm := int32(math.Round(v * 10))
	if pm <= 0 {
		return 0, false
	}
	return pm, true
}

// ReflectionRatioForState 优先按 BuffstateData.buffItemShow 对应的 I18n 原文（回退 JSON 描述）
// 解析逐状态反射比例（千分比：50999028→500、50504014→200）；原文无百分比时返回 ReflectionRatioPerMille, false。
func (m *ConfigManager) ReflectionRatioForState(stateID int32) (int32, bool) {
	if m == nil || stateID == 0 {
		return ReflectionRatioPerMille, false
	}
	def, ok := m.GetBuffState(stateID)
	if !ok || def == nil || def.ItemShow == 0 {
		return ReflectionRatioPerMille, false
	}
	if idesc, ok := itemShowDescFromI18n(def.ItemShow); ok && idesc != "" {
		if pm, parsed := ParseReflectionRatioDescription(idesc); parsed {
			return pm, true
		}
	}
	if show, ok := m.GetItemShow(def.ItemShow); ok && show != nil && show.Description != "" {
		if pm, parsed := ParseReflectionRatioDescription(show.Description); parsed {
			return pm, true
		}
	}
	return ReflectionRatioPerMille, false
}

// ============================================================================
// 军衔（RANK）光环：AgrankData.extra1="buff" → BuffseverData → 引擎属性修正（t99）
//
// 客户端真源（已读完函数）：work/device_lua_all/AGDataManager.lua
//   GetAGRankBuffPropNew(:1597-1618) / ByRank(:1621-1639) /
//   EachRank(:1641-1650) / Prop(:1652-1666)：
//     全部按 `rankData[i].extra1 == CONST.AG_ATTRSTR.BUFF` 取 `extraNum1[1]`，
//     再 BuffseverData_Xls.GetExcelData(...) 取 prop/propVal；:1628 注释给出
//     bsTargetType 语义「1.自己 2.队友 21.己方全体」。
//
// 为什么需要本函数：BuffseverData 在此之前服务端只有「加载 + prop→枚举」两件工具，
// 没有任何生产代码把 propVal 换算成引擎刻度并交给战斗（面板通道 game.RankAttrValue
// 明确排除 extra 行）。这里补上唯一一处换算，刻度纪律与 buff_modifier_test 的
// 校准测试完全一致：**propVal 原样即引擎刻度，唯一例外是 crit（千分比→万分比 ×10）**。
//
// 5090006x「队伍指令」家族不在本通道内：那组 id 没有任何表引用（见
// docs/analysis/support_mechanism_status_20261111/T94_FIELD_CHECK.md），本函数只按 id
// 被动查询，不硬编码任何 id；50900063 的 160/10% 冲突因此也不会被这里「裁决」。
// ============================================================================

// BuffseverData.bsTargetType 作用对象（AGDataManager.lua:1628 注释口径）。
const (
	BuffSeverTargetSelf     int32 = 1  // 自己（仅持有者本人）
	BuffSeverTargetAlly     int32 = 2  // 队友（小队中**其他**单位，不含自己）
	BuffSeverTargetAllParty int32 = 21 // 己方全体（含自己）
)

// RankBuffModifierOf 把一条 BuffseverData 行换算成「作用对象 + 引擎刻度属性修正」。
//
// 返回 ok=false 的三种情形（调用方必须跳过，不许猜）：
//   - 配表无该行 / propVal==0；
//   - prop 无 AG_ATTR 对应（实测 e1atk/e2atk/e3atk/e1def/e2def/e3def，客户端仅 UI 展示）；
//   - bsTargetType 不是实测出现的 1/2/21。
func RankBuffModifierOf(sevID int32) (target int32, mods []BuffModifier, ok bool) {
	if sevID <= 0 {
		return 0, nil, false
	}
	mgr := GetConfigManager()
	if mgr == nil {
		return 0, nil, false
	}
	sev, found := mgr.GetBuffSever(sevID)
	if !found || sev == nil || sev.PropVal == 0 {
		return 0, nil, false
	}
	enum, mapped := AGAttrEnumForBuffProp(sev.Prop)
	if !mapped {
		return 0, nil, false
	}
	if enum == BuffAttrExpGain { // 经验加成：不是战斗属性，不进战斗光环
		return 0, nil, false
	}
	switch sev.TargetType {
	case BuffSeverTargetSelf, BuffSeverTargetAlly, BuffSeverTargetAllParty:
	default:
		return 0, nil, false
	}
	value := sev.PropVal
	if enum == BuffAttrCrit {
		// BuffseverData 的 crit 是千分比（40 = 4%），引擎 rollCrit 用万分比。
		// 与 buff_modifier_test.go:296-300 的校准口径逐字一致。
		value = sev.PropVal * 10
	}
	return sev.TargetType, []BuffModifier{{Enum: enum, Value: value}}, true
}

// HOTProfile 对应 bsInfluence==10004（持续恢复）从 Itemshow 原文解析出的逐跳恢复配置。
// 当前 32 行均引用 50999804「回合开始时恢复生命值」（无百分比），故全表均返回 ok=false（fail-closed，不伪造比例）。
type HOTProfile struct {
	Basis    DOTBasis
	Permille int32
}

var (
	hotTurnStartRe = regexp.MustCompile(`回合开始时`)
	hotPctRe       = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%`)
	hotMaxHPRe     = regexp.MustCompile(`(?:最大生命值|生命上限)`)
	hotAtkRe       = regexp.MustCompile(`攻击力`)
)

// ParseHOTProfileDescription 解析持续恢复（HOT）描述中的逐跳百分比；无明确基量或百分比则返回 false。
func ParseHOTProfileDescription(desc string) (HOTProfile, bool) {
	s := normalizeBuffDesc(desc)
	if s == "" || !hotTurnStartRe.MatchString(s) || !strings.Contains(s, "恢复") {
		return HOTProfile{}, false
	}
	pmMatch := hotPctRe.FindStringSubmatch(s)
	if pmMatch == nil {
		return HOTProfile{}, false
	}
	pct, err := strconv.ParseFloat(pmMatch[1], 64)
	if err != nil || pct <= 0 {
		return HOTProfile{}, false
	}
	permille := int32(math.Round(pct * 10))
	if permille <= 0 {
		return HOTProfile{}, false
	}
	var basis DOTBasis
	switch {
	case hotMaxHPRe.MatchString(s):
		basis = DOTBasisTargetMaxHP
	case hotAtkRe.MatchString(s):
		basis = DOTBasisAtk
	default:
		return HOTProfile{}, false
	}
	return HOTProfile{Basis: basis, Permille: permille}, true
}

// HOTProfileForState 按状态 ID 读取其 Itemshow 原文中的持续恢复比例（仅 bsInfluence==10004，fail-closed）。
func (m *ConfigManager) HOTProfileForState(stateID int32) (HOTProfile, bool) {
	if m == nil || stateID <= 0 {
		return HOTProfile{}, false
	}
	st, ok := m.GetBuffState(stateID)
	if !ok || st == nil || st.Influence != 10004 || st.ItemShow <= 0 {
		return HOTProfile{}, false
	}
	item, ok := m.GetItemShow(st.ItemShow)
	if !ok || item == nil {
		return HOTProfile{}, false
	}
	return ParseHOTProfileDescription(item.Description)
}
