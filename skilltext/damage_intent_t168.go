package skilltext

import (
	"regexp"
	"strings"
)

// t168：**原共享伤害意图**（DamageIntent）的唯一判定实现。
//
// 背景（t167 已证缺陷）：config/skill.go 无条件给每个主动技 `SlotBaseRate(1.0/1.5/2.2)
// × UpgradeFactor`，而 combat/engine_skill.go 在 `len(sk.Rates) == 0` 时用 `rates :=
// []float64{1.0}` 兜底单段，于是 SkillsSeg 为空的**纯状态**技能（15101604 / 15900702）
// 也被结算成一次「100% 攻击力」的普通伤害并扣真 HP（t159 实测 15101604 打掉 733）。
//
// 修复口径：把「这个技能原本有没有伤害意图」变成 config 一次判定、全程共享的一个事实，
// 引擎只按该事实决定**要不要走伤害段**。判定只认原证，不认结算产物：
//   - 不认 TargetHit / SegCount（引擎兜底单段使它们恒真）；
//   - 不认 SkillsSeg 的**默认值 1.0**（639 行空段被兜底，段数只说明客户端切几跳字）；
//   - 不认技能 ID 名单（不得做成 37 个 ID 的黑名单）。
//
// 原证只有两条，且都来自配表原始载荷（t167 §2 已逐表核过五张 Skill* 表，无伤害/倍率列）：
//  1. **原文**（I18n Skilloverview_lvNDesc_<ov>，缺则回落到 SkilloverviewData.lvNDesc）：
//     写没写「造成…伤害」/「造成伤<数值>害」/「攻击|射击|打击…+ 敌方宾语」；
//  2. **SkillsSeg 段表是否非空**（SkillbranchData.SkillsSeg 原始载荷，**不是**引擎兜底值）：
//     非空说明该技能在原包里确实被切成伤害跳字段，即使原文缺失也能把伤害意图恢复回来。
//
// 因此 2041 个可施放技能（t167 口径：ArmorgirlData.skillInfo ∪ EnemyData.admissionSkill）
// 全部落在下面四格里，没有第五种口径：
//   - 有可用原文 + 伤害句             ⇒ Damage  (source=text)
//   - 有可用原文 + 无伤害句           ⇒ NoDamage(source=text-no-damage)
//   - 无可用原文（缺失/占位）+ 有段表 ⇒ Damage  (source=payload)   ←「缺说明≠无 native 伤害」
//   - 无可用原文 + 无段表             ⇒ Unknown (source=no-evidence) ← 精确 guard，不猜 100% ATK

// DamageIntent 是技能的原伤害意图三态（+ 未标定）。
type DamageIntent int8

const (
	// 零值 (0) 表示未标定：手工构造的 CombatSkill / engine 兜底技能表，保持旧行为（按伤害处理）。
	// DamageIntentDamage = 原证表明该技能造成伤害（原文伤害句，或原段表非空）。
	DamageIntentDamage DamageIntent = 1
	// DamageIntentNoDamage = 有原文且原文没有伤害/攻击句（纯状态/治疗/护盾/增益）。
	DamageIntentNoDamage DamageIntent = 2
	// DamageIntentUnknown = 原文与段表都没有证据：精确 guard，不伪造伤害。
	DamageIntentUnknown DamageIntent = 3
)

// 判定所依据的原证类别（诊断/台账/日志用，不参与分派）。
const (
	// IntentSourceText = 原文伤害句（219「攻击动作」事件也**只**认这一来源，见 combat.t138IsAttackAction）。
	IntentSourceText = "text"
	// IntentSourceTextNoDamage = 原文存在但无伤害句。
	IntentSourceTextNoDamage = "text-no-damage"
	// IntentSourcePayload = 原文缺失/占位，但 SkillbranchData.SkillsSeg 原段表非空。
	IntentSourcePayload = "payload"
	// IntentSourceNoEvidence = 原文与段表都没有证据（未知）。
	IntentSourceNoEvidence = "no-evidence"
	// IntentSourceNoOverview = SkilloverviewData 缺行（映射缺失）。
	IntentSourceNoOverview = "no-overview"
	// IntentSourceTextTable = t192 新增：I18n 原文里没有伤害句（或不可用），但**配表 lvNDesc**
	// 里有伤害句。两份原文都是原始载荷，取并集：任何一份说了伤害就不许判成无伤害
	// （15900205 的 I18n 是改写版「造成〈塞壬支配〉状态」，配表 lv1Desc 明写「对单体敌方目标造成伤害」）。
	IntentSourceTextTable = "text-table"
)

// String 便于日志/台账输出。
func (d DamageIntent) String() string {
	switch d {
	case DamageIntentDamage:
		return "damage"
	case DamageIntentNoDamage:
		return "no-damage"
	case DamageIntentUnknown:
		return "unknown"
	default:
		return "unspecified"
	}
}

var (
	// 伤害句一：造成 … 伤害（含「造成 116.6% 攻击力的伤害」「造成伤害」「造成 106% 攻击力+
	// 10.6% 自身最大生命值的伤害」等写法；窗口限制在一句话内，避免跨句拼出「造成…效果…伤害」）。
	reDamageClause = regexp.MustCompile("造成[^。；]{0,48}?伤害")
	// 伤害句二：StripMarkup 后「伤害」被数值隔开的写法（15003703 lv4 实测原文变成
	// 「对全体敌方目标造成伤 104.1% 攻击力害」），窗口更窄以免误拼。
	reDamageSplit = regexp.MustCompile("造成伤[^。；]{0,16}?害")
	// 攻击动词 + 敌方宾语（不匹配「援助攻击/援护攻击/普通攻击/攻击力」）。
	reAttackVerb = regexp.MustCompile("(?:攻击|射击|打击|斩击|突刺|撞击|轰击)(?:敌方|敌人|全体敌方|单体敌方)")
	// ---- t192（修 t170-F1）：攻击句式的**宾语句**扩展 ----
	//
	// t168 的正则只认动词**紧邻**敌方宾语，于是「攻击全体敌人」「攻击单体敌人」「攻击所有敌人」
	// 这类在动词与宾语之间夹范围词的写法全部漏判，落到 NoDamage(text-no-damage)，把真攻击的伤害段
	// 一起挡掉（t170 实测：15910302/15910602 父树 2 命中行 −1000/−1466 ⇒ 修复前 0 命中行）。
	// 现在允许动词后 0~8 字（不跨标点/换行）再出现敌人/敌方/敌军，但**排除定语用法**：
	// 「攻击力」「受到攻击时」「普通攻击后」「反击/追击/追加攻击/援护攻击/支援攻击」都不是本句式。
	// 窗口里额外排除引号/括号：否则「使用「幽暗打击」反击敌方」（15902446）会把技能名里的「打击」
	// 当成动词（gap=」反击）误判成攻击句。
	reAttackEnemyObject = regexp.MustCompile("(?:攻击|射击|打击|斩击|突刺|撞击|轰击)([^。；，,、！？「」『』〈〉《》【】()（）\n]{0,8}?)(?:敌人|敌方|敌军)")
	// 「对/向 … 进行|发动|发起 攻击」句式：15200394「对敌方单体目标进行攻击」、15910102
	// 「对全体敌方目标发动攻击」。窗口限制在同一句内，且必须出现「进行/发动/发起/展开 + 攻击」，
	// 因此「使用全体攻击进行反击」「进行追加攻击」都不会命中（动词不是攻击，或没有对/向引导）。
	reAttackPerform = regexp.MustCompile("(?:对|向)[^。；，,、！？「」『』〈〉《》【】()（）\n]{0,14}?(?:进行|发动|发起|展开)(?:一次|1次|一次地)?(?:攻击|射击)")
	// 「对/向 … 敌方/敌人 … 击退」句式：击退行动条是**对敌方目标发动的进攻效果**，句式里没有
	// 「状态/增益/治疗」宾语。t192 用它裁定 15111501「对敌方单体目标，击退目标行动条 10%」：
	// 该技能是全表 154 处「击退」里唯一没有伤害句的主动单目标技能，且配表真值为
	// SkillsumData.note「蝎子远程小怪ATK1」、SkillshowData.note「沙漠强盗atk1」/aniName atk_1、
	// SkillbranchData.SkillsSeg=[1] ⇒ 判真攻击（详见 docs REPORT_T192 §7 台账）。
	// 反例（不得命中）：「每次己方单位回合结束时，击退全体敌方目标行动条 5%」（15002383，宾语在前且
	// 无对/向引导）、「攻击会击退目标行动条」（15003902，无敌方宾语）。
	reKnockbackOnEnemy = regexp.MustCompile("(?:对|向)[^。；]{0,12}?(?:敌人|敌方)([^。；]{0,14}?)击退")
	// 击退句式里出现这些词 ⇒ 是「对敌方造成〈某状态〉，并击退」，宾语是状态，不算攻击句。
	// 决定性反例：15910705「对全体敌方目标造成〈不可强化〉状态，并击退行动条 20%」（纯状态，段表为空），
	// 与被裁定为真攻击的 15111501「对敌方单体目标，击退目标行动条 10%」的唯一差别就在这里。
	reStateObjectWord = regexp.MustCompile("造成|施加|附加|赋予|状态|效果")
	// 动词后紧跟的定语/被动标记：命中即说明这是「攻击力/受到攻击时/…」而不是「攻击某个敌人」。
	// t192 补「对/向/以/用/来」：15003302「使用普通攻击对敌人进行追加攻击」的 gap=「对」，
	// 那是「普通攻击 + 对敌人 + 进行追加攻击」的跨短语拼接，不是本技能的伤害句。
	reAttackVerbQualifier = regexp.MustCompile("^(?:力|时|后|前|率|次|者|数|速度|顺序|范围|距离|间隔|属性|目标数|伤害|反击|追击|追加|援护|支援|被|将|会|可|无|不|对|向|以|用|来)")
	// 占位文案：形如「测试技能181」「寄生花傀儡攻击1」「蛾子技能3」——是名字不是句子，
	// 不能当「原文没有伤害句」的证据（否则这 7 个 BOSS 技会被误判成纯状态）。
	// 判据：整串以「技能/攻击 + 数字」结尾，且不含任何句读标点、长度很短。
	// 实测占位名两类写法：中文「测试技能181 / 寄生花傀儡攻击1 / 蛾子技能3」与配表 lvNDesc 里的
	// 英文缩写「寄生花傀儡atk1」（15106201 的 lv1Desc 原文），两者都是名字不是句子。
	rePlaceholderName = regexp.MustCompile(`(?i)^(?:\S{0,12}?)(?:技能|攻击|atk|skill)\s*[0-9]+$`)
)

// TextIsAttackClause 报告「该原文是否表达伤害/攻击意图」（原文须已 StripMarkup）。
// t159 起 219 事件判据、t168 起伤害意图判据共用本函数，杜绝两套互相矛盾的正则。
//
// t192 扩充三类句式（逐条来自 t170-F1 实测漏判，见 reAttackEnemyObject / reAttackPerform 注释）：
//  1. 动词与宾语之间夹范围词：「攻击全体敌人」「攻击单体敌人」「攻击所有敌人」；
//  2. 「对/向 … 进行|发动 攻击」：「对敌方单体目标进行攻击」「对全体敌方目标发动攻击」；
//  3. 保留 t168 的「动词紧邻敌方宾语」与两条「造成…伤害」。
//
// 因为 219 事件（combat.t138IsAttackAction）与伤害意图共用本函数，扩充后两者**同时**生效，
// 不再出现「伤害按新句式恢复、事件仍按旧句式漏发」的矛盾（15910302/15910602 即此类）。
// stripNonSkillDamageSentences removes only the non-skill pierce damage sub-clauses
// that explicitly state their damage is not treated as skill damage (e.g. 15013903
// 「对处于防护罩状态的目标造成 300% 防护罩数值的贯穿伤害，贯穿伤害不计算目标防御力、不被视为技能伤害…」),
// while preserving real attack sub-clauses in the same sentence (e.g. 15015701
// 「对单体敌方目标造成 84.8% 攻击力+ 53% 自身防御力的伤害，…，无视命中状态对目标造成 500 的贯穿伤害，贯穿伤害…不被视为技能伤害…」).
func stripNonSkillDamageSentences(text string) string {
	if !strings.Contains(text, "不被视为技能伤害") {
		return text
	}
	stripSentence := func(seg string) string {
		if !strings.Contains(seg, "不被视为技能伤害") {
			return seg
		}
		// Split the sentence on Chinese/ASCII commas and drop the sub-clause stating
		// "不被视为技能伤害" plus its immediately preceding pierce-damage sub-clause (if any).
		var parts []string
		last := 0
		for i := 0; i < len(seg); {
			if strings.HasPrefix(seg[i:], "，") {
				parts = append(parts, seg[last:i])
				i += len("，")
				last = i
				continue
			}
			if seg[i] == ',' {
				parts = append(parts, seg[last:i])
				i++
				last = i
				continue
			}
			i++
		}
		parts = append(parts, seg[last:])
		drop := make([]bool, len(parts))
		for idx, p := range parts {
			if strings.Contains(p, "不被视为技能伤害") {
				drop[idx] = true
				if idx > 0 && strings.Contains(parts[idx-1], "贯穿伤害") {
					drop[idx-1] = true
				}
			}
		}
		var out strings.Builder
		for idx, p := range parts {
			if drop[idx] {
				continue
			}
			if out.Len() > 0 {
				out.WriteString("，")
			}
			out.WriteString(p)
		}
		return out.String()
	}
	var b strings.Builder
	start := 0
	for i := 0; i < len(text); {
		if strings.HasPrefix(text[i:], "。") {
			b.WriteString(stripSentence(text[start : i+len("。")]))
			i += len("。")
			start = i
			continue
		}
		if text[i] == '\n' {
			b.WriteString(stripSentence(text[start : i+1]))
			i++
			start = i
			continue
		}
		i++
	}
	if start < len(text) {
		b.WriteString(stripSentence(text[start:]))
	}
	return b.String()
}

func TextIsAttackClause(text string) bool {
	if text == "" {
		return false
	}
	text = stripNonSkillDamageSentences(text)
	if text == "" {
		return false
	}
	if reDamageClause.MatchString(text) {
		return true
	}
	if reDamageSplit.MatchString(text) {
		return true
	}
	if reAttackVerb.MatchString(text) {
		return true
	}
	// 宾语句：动词后 0~8 字出现敌人/敌方/敌军，且紧跟动词的不是定语（攻击力/受到攻击时/…）。
	for _, m := range reAttackEnemyObject.FindAllStringSubmatch(text, -1) {
		if len(m) < 2 {
			continue
		}
		if reAttackVerbQualifier.MatchString(m[1]) {
			continue
		}
		return true
	}
	// 「对/向 … 进行|发动 攻击」句式。
	if reAttackPerform.MatchString(text) {
		return true
	}
	// 「对/向 … 敌方/敌人 … 击退」句式（15111501）：宾语不是状态才行。
	for _, m := range reKnockbackOnEnemy.FindAllStringSubmatch(text, -1) {
		if len(m) < 2 || reStateObjectWord.MatchString(m[1]) {
			continue
		}
		return true
	}
	return false
}

// IsPlaceholderText 报告该文本是否只是占位名（「测试技能181」这类）。
func IsPlaceholderText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || len(trimmed) > 24 {
		return false
	}
	if strings.ContainsAny(trimmed, "。，、；,;！？!?：:") {
		return false
	}
	return rePlaceholderName.MatchString(trimmed)
}

// pureNameMaxRunes 与 rePureNameBlocker：t192「无标点短纯名字」判据的两个常量。
const pureNameMaxRunes = 10

var (
	// 纯名字里**不该出现**的任意效果/动作/指代词。出现任何一个即说明它是句子或状态描述，
	// 不能当作「名字、没有可用说明」处理。
	rePureNameBlocker = regexp.MustCompile("造成|恢复|治疗|护盾|防护罩|召唤|支援|提升|提高|降低|减少|增加|获得|赋予|清除|驱散|免疫|闪避|反击|追击|追加|援护|使|为|对|并|若|则|时|后|前|每|自身|己方|友方|我方|全体|敌方|敌人|目标|状态|回合|概率|效果|伤害|攻击|技能|冷却|行动条|能量|生命")
	// 纯名字里不该出现的字符：句读标点、百分号与阿拉伯/全角数字（数字说明是数值句）。
	rePureNameForbidden = regexp.MustCompile("[。，、；：,;！？!?…%0-9０-９]")
)

// IsPureNameText 报告该文本是否只是「无标点短纯名字」（「灭亡必杀」这类技能名）。
//
// 为什么必须与「原文没有伤害句」分开（t170-F2）：15500024 的可用原文就是「灭亡必杀」四个字。
// 它是名字，不是「该技能不造成伤害」的证据；若按 NoDamage 处理，就会把这个技能原本的伤害段
// （SkillbranchData.SkillsSeg 非空）一起挡掉（父树 1 命中行 −500 ⇒ 修复前 0 命中行）。
// 因此这类文本视为「无可用原文」，与占位名同一条通道回落到段表载荷
// （ClassifyDamageIntent ⇒ Damage(source=payload)；段表也空时 ⇒ Unknown(no-evidence)）。
//
// 判据刻意收窄，避免把真正的短句判成名字：
//   - 长度 ≤ 10 字（技能名远短于说明句）；
//   - 不含任何句读标点、百分号、数字；
//   - 不含 rePureNameBlocker 里任何一个效果/动作/指代词（「召唤技能」「全体攻击」因此**不算**纯名字，
//     「造成伤害」「恢复生命」同样不算）。
//
// 实测全表（2945 个技能、8016 个合法等级格）命中面见 t192 台账：只有 15500024 一个技能因此改变分类，
// 15200299「召唤技能」等被 blocker 正确挡住（召唤域伤害未实现，单列未知，见 REPORT_T192 §6）。
func IsPureNameText(text string) bool {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return false
	}
	if len([]rune(trimmed)) > pureNameMaxRunes {
		return false
	}
	if rePureNameForbidden.MatchString(trimmed) {
		return false
	}
	if rePureNameBlocker.MatchString(trimmed) {
		return false
	}
	return true
}

// SkillTextFor 取该技能该等级的原文（已 StripMarkup）：优先该级，缺级时用 DescForNear
// 就近取同技能已声明等级（配表里大量技能只有 lv1Desc，逐级没有独立句子；就近取仍是
// 同一技能的原文，不是从结算或段倍率倒推）。都没有 ⇒ 返回空串。
func SkillTextFor(ov, level int32) string {
	if ov <= 0 {
		return ""
	}
	if raw, ok := DescForNear(ov, level); ok && raw != "" {
		return StripMarkup(raw)
	}
	if raw, ok := DescForNear(ov, 1); ok && raw != "" {
		return StripMarkup(raw)
	}
	return ""
}

// UsableSkillText 报告该原文能不能当「伤害证据」（非空、不是占位名、不是无标点短纯名字）。
func UsableSkillText(text string) bool {
	return text != "" && !IsPlaceholderText(text) && !IsPureNameText(text)
}

// ClassifyDamageIntentTexts 是 t192 起的**完整**判定：原文取一份，来源标清楚。
//
//   - i18nText  = skilltext.SkillTextFor（I18n Skilloverview_lvNDesc_<ov>，缺级就近）；
//   - tableText = 配表 SkilloverviewData.lvNDesc（调用方已 StripMarkup）。
//
// 取值**优先级**（t192 队长裁定，逐字落到这里）：
//  1. 现 I18n 原文存在 ⇒ **只认它**。不拿配表旧文案去补「已被改版删掉的子句」：
//     实例 15900205——I18n 现文「对单体敌方目标造成〈塞壬支配〉状态」而配表 lv1Desc 旧文
//     「对单体敌方目标造成伤害，造成〈电击〉状态」；旧文属改版前文案，不得据此恢复伤害。
//  2. I18n 缺失 ⇒ 按原 getter 的**缺键回落**取配表 lvNDesc（与 SkillTextFor/ActiveDescFor 同口径），
//     此时来源标 text-table，便于和 t167 的 D-text 对账（15106701/15106702/15802402 即此类）。
//
// 段表 SkillsSeg 只作「原包有没有把该技能切成伤害跳字段」的**存在性**证据（t168 口径），
// 绝不当倍率/数值来源：它是客户端跳字切分（config/skill.go t3 注释）。
func ClassifyDamageIntentTexts(hasOverview bool, i18nText, tableText string, tableSegsEmpty bool) (DamageIntent, string) {
	if !hasOverview {
		return DamageIntentUnknown, IntentSourceNoOverview
	}
	if i18nText != "" {
		// t192：占位名（「测试技能181」）与无标点短纯名字（「灭亡必杀」）都不是「原文说没有伤害」的证据，
		// 一律按「无可用原文」回落到段表载荷（t170-F2）。
		if !UsableSkillText(i18nText) {
			return classifyNoUsableText(tableSegsEmpty)
		}
		if TextIsAttackClause(i18nText) {
			return DamageIntentDamage, IntentSourceText
		}
		return DamageIntentNoDamage, IntentSourceTextNoDamage
	}
	if tableText != "" {
		if !UsableSkillText(tableText) {
			return classifyNoUsableText(tableSegsEmpty)
		}
		if TextIsAttackClause(tableText) {
			return DamageIntentDamage, IntentSourceTextTable
		}
		return DamageIntentNoDamage, IntentSourceTextNoDamage
	}
	return classifyNoUsableText(tableSegsEmpty)
}

// classifyNoUsableText 是「两份原文都不可用」时的两条出口（t168 原口径，逐字保留）：
// 段表非空 ⇒ 按原载荷恢复伤害；段表也空 ⇒ unknown 精确 guard。
func classifyNoUsableText(tableSegsEmpty bool) (DamageIntent, string) {
	if !tableSegsEmpty {
		return DamageIntentDamage, IntentSourcePayload
	}
	return DamageIntentUnknown, IntentSourceNoEvidence
}
