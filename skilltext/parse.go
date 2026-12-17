// Package skilltext 是无状态的技能文案（lvNDesc/lvNDesc2）结构化数值抽取器。
//
// 目的：把客户端 I18n / Skilloverview 配表中明确写出来的数值（伤害百分比、能量阈值/消耗、
// 推条/击退、冷却增减、治疗/护罩/属性缩放等）按严格锚点抽成结构化条目，保留原文与来源，
// 供 config/combat 规则层与离线审计统一消费。
//
// 约束纪律：
//  1. 无环依赖：本包不 import combat/config/network，只做纯文本与配表静态解析；
//  2. 不猜测：解析不到或存在条件/歧义的字段保持零值/ok=false 并在 Entry.Notes 记录原因，
//     禁止用默认值或估算值填补；
//  3. 线程安全：所有共享表与测试覆盖钩子均受同步原语保护。
package skilltext

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Source 标记文案来源，便于双来源交叉核对（client_dump 与真机 device_lua_all）。
type Source string

const (
	// SourceClientDump 是客户端导出的配表原始 Lua（可能被打过补丁）。
	SourceClientDump Source = "client_dump/configs_lua/I18nData_Xls.lua"
	// SourceDeviceLua 是模拟器上实际运行的 Lua（真机口径，优先级更高）。
	SourceDeviceLua Source = "work/device_lua_all/I18nData_Xls.lua"
)

// TextKey 是一条技能文案的定位键：Skilloverview 的 lv<Level>Desc。
type TextKey struct {
	Kind  string // 目前只有 "Skilloverview"
	ID    int32  // 技能 overview id，例如 15000403
	Level int32  // 1..8
}

// String 返回便于日志/报告使用的稳定键，例如 Skilloverview/15000403/lv1。
func (k TextKey) String() string {
	kind := k.Kind
	if kind == "" {
		kind = "Skilloverview"
	}
	return kind + "/" + strconv.FormatInt(int64(k.ID), 10) + "/lv" + strconv.FormatInt(int64(k.Level), 10)
}

// Entry 一条文案的抽取结果。Raw 永远保留原文，便于回查。
type Entry struct {
	Key    TextKey
	Source Source
	Raw    string

	// DamagePercents 是「攻击力的伤害」同句中的百分比，按出现顺序。
	// 多段/群体技能可能给出多个数值，调用方必须自己判断语义，不得累加。
	DamagePercents []float64
	// EnhancedPercents 是含「强化」的句子里的百分比（能量强化后的数值）。
	EnhancedPercents []float64
	// EnergyThreshold 是「能量达到 N」的 N（nil 表示文案未写阈值）。
	EnergyThreshold *int32
	// EnergyCost 是「消耗 N 能量」的 N（nil 表示未写出具体消耗量）。
	EnergyCost *int32
	// ConsumesAllEnergy 对应「消耗自身全部能量」这类无数字描述。
	ConsumesAllEnergy bool
	// EnergyGain 是「(额外)获得 N 点能量值 / 增加自身 N 点能量」的 N（t35/D5 新增）。
	// nil 表示文案没写获得量；本字段只记录原文，不代表应当发放。
	EnergyGain *int32
	// EnergyGainSuppress 对应「不会获得能量值」（t35/D5 新增）。
	EnergyGainSuppress bool
	// EnergyCompare 是「能量为 N / 能量 ≥ N / 低于 N」这类**比较/等值**语义（t35/D5 新增）。
	// 与 EnergyThreshold 的区别：后者只认「能量达到 N」的阈值句式，且不含比较方向。
	EnergyCompare *EnergyCompare
	// EnergyScale 是「每 N 点能量，伤害提高 M%」的缩放语义（t35/D5 新增）。
	EnergyScale *EnergyScale
	// Notes 记录「文案里出现了相关词但没能结构化」的原因，禁止猜值。
	Notes []string
}

// EnergyCompare 能量比较语义（Op ∈ {"=", ">=", ">", "<", "<="}）。
type EnergyCompare struct {
	Op    string
	Value int32
}

// EnergyScale 「每 Per 点能量 → Pct%」的线性缩放。
type EnergyScale struct {
	Per int32
	Pct float64
}

// HasValues 表示至少抽到一个数值字段（用于覆盖率统计）。
func (e Entry) HasValues() bool {
	return len(e.DamagePercents) > 0 || len(e.EnhancedPercents) > 0 ||
		e.EnergyThreshold != nil || e.EnergyCost != nil || e.ConsumesAllEnergy ||
		e.EnergyGain != nil || e.EnergyGainSuppress || e.EnergyCompare != nil || e.EnergyScale != nil
}

var (
	colorTagRe        = regexp.MustCompile("(?is)(?:<color=[^<>]*>|<color=#[0-9a-f]{6}|</color>|</?(?:b|i|size(?:=[^<>]*)?)>)")
	percentRe         = regexp.MustCompile("([0-9]+(?:\\.[0-9]+)?)\\s*%")
	energyThresholdRe = regexp.MustCompile("能量(?:值)?\\s*达到\\s*([0-9]+)")
	energyCostRe      = regexp.MustCompile("消耗\\s*([0-9]+)\\s*(?:点)?\\s*能量")
	energyAllRe       = regexp.MustCompile("消耗(?:自身)?全部能量")
	// 「造成 … N%」：锚点「造成」+ 40 字内 + 不跨标点。多段技会命中多次。
	damagePctRe = regexp.MustCompile("造成[^，。；;\n%]{0,40}?([0-9]+(?:\\.[0-9]+)?)\\s*%")

	// t35/D5：能量获得 / 抑制 / 比较 / 缩放。
	// 「(额外)获得 N 能量值」「获得 N 点能量」：动词在「能量」之前，故不能用上面阈值/消耗的两条。
	energyGainRe = regexp.MustCompile("获得\\s*([0-9]+)\\s*(?:点)?\\s*能量")
	// 「增加自身 N 点能量」「增加 N 能量值」（15000402/15006102 的第二种措辞）。
	energyGainAddRe = regexp.MustCompile("增加\\s*(?:自身)?\\s*([0-9]+)\\s*(?:点)?\\s*能量")
	// 「不会获得能量值」（15008203 反向型：追加攻击不充能）。
	energyGainSuppressRe = regexp.MustCompile("不会获得能量")
	// 「能量为 N / 能量 ≥ N / 能量低于 N / 能量达到 N」：方向词统一折叠成 Op。
	energyCompareRe = regexp.MustCompile("能量(?:值)?\\s*(大于等于|不小于|大于|小于等于|不大于|小于|低于|高于|为|达到|[><=≥≤]+)\\s*([0-9]+)")
	// 「每 N 点能量，伤害提高 M%」（line 116 注释提到的假值来源，此处按语义单独记录）。
	energyScaleRe = regexp.MustCompile("每\\s*([0-9]+)\\s*点能量[，,]?\\s*(?:伤害)?\\s*(?:提高|增加|提升)\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
)

// sentenceSep 把文案切成句子：句号、分号、换行。逗号/顿号保留在句内，
// 因为「每1点能量，伤害提高0.2%」这类条件必须与主句一起看。
const sentenceSep = "。；;\n"

// StripMarkup 统一剥离 Unity 富文本标记（含未闭合 <color=#xxxxxx 及 <b>/<i>/<size>），只保留可见文本。
func StripMarkup(s string) string {
	return colorTagRe.ReplaceAllString(s, "")
}

func splitSentences(s string) []string {
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return strings.ContainsRune(sentenceSep, r)
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if t := strings.TrimSpace(p); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func parseEntry(key TextKey, src Source, raw string) Entry {
	e := Entry{Key: key, Source: src, Raw: raw}
	if e.Key.Kind == "" {
		e.Key.Kind = "Skilloverview"
	}
	text := StripMarkup(raw)
	// 伤害百分比只认「造成 … N%」这一种句式：
	// 用「句内含攻击力+伤害」当条件会把「自身每 1 点能量，伤害提高 0.2%」
	// 也吞进伤害列表（实测 15000903 出现 106,0.2 的假值），因此改为
	// 以动词「造成」为锚点、限定 40 字内、且不允许跨标点。
	for _, m := range damagePctRe.FindAllStringSubmatch(text, -1) {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			e.DamagePercents = append(e.DamagePercents, v)
		}
	}
	percentSentences := 0
	for _, sent := range splitSentences(text) {
		hasPct := percentRe.MatchString(sent)
		if hasPct {
			percentSentences++
		}
		if hasPct && strings.Contains(sent, "强化") {
			for _, m := range percentRe.FindAllStringSubmatch(sent, -1) {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil {
					e.EnhancedPercents = append(e.EnhancedPercents, v)
				}
			}
		}
		if m := energyThresholdRe.FindStringSubmatch(sent); m != nil && e.EnergyThreshold == nil {
			if v, err := strconv.ParseInt(m[1], 10, 32); err == nil {
				tmp := int32(v)
				e.EnergyThreshold = &tmp
			}
		}
		if m := energyCostRe.FindStringSubmatch(sent); m != nil && e.EnergyCost == nil {
			if v, err := strconv.ParseInt(m[1], 10, 32); err == nil {
				tmp := int32(v)
				e.EnergyCost = &tmp
			}
		}
		if energyAllRe.MatchString(sent) {
			e.ConsumesAllEnergy = true
		}
	}
	// t35/D5：能量四类语义（原文只记录，不参与任何战斗裁决——见包内纪律 1）。
	if m := energyGainRe.FindStringSubmatch(text); m != nil {
		if v, err := strconv.ParseInt(m[1], 10, 32); err == nil && v > 0 {
			tmp := int32(v)
			e.EnergyGain = &tmp
		}
	}
	if e.EnergyGain == nil {
		if m := energyGainAddRe.FindStringSubmatch(text); m != nil {
			if v, err := strconv.ParseInt(m[1], 10, 32); err == nil && v > 0 {
				tmp := int32(v)
				e.EnergyGain = &tmp
			}
		}
	}
	if energyGainSuppressRe.MatchString(text) {
		e.EnergyGainSuppress = true
	}
	if m := energyCompareRe.FindStringSubmatch(text); m != nil {
		if v, err := strconv.ParseInt(m[2], 10, 32); err == nil {
			e.EnergyCompare = &EnergyCompare{Op: normalizeEnergyOp(m[1]), Value: int32(v)}
		}
	}
	if m := energyScaleRe.FindStringSubmatch(text); m != nil {
		per, err1 := strconv.ParseInt(m[1], 10, 32)
		pct, err2 := strconv.ParseFloat(m[2], 64)
		if err1 == nil && err2 == nil && per > 0 {
			e.EnergyScale = &EnergyScale{Per: int32(per), Pct: pct}
		}
	}
	if len(e.DamagePercents) == 0 && len(e.EnhancedPercents) == 0 && percentSentences > 0 {
		e.Notes = append(e.Notes, "文案含百分比但未与「攻击力…伤害」同句，未结构化")
	}
	if strings.Contains(text, "能量") && e.EnergyThreshold == nil && e.EnergyCost == nil &&
		!e.ConsumesAllEnergy && e.EnergyGain == nil && !e.EnergyGainSuppress &&
		e.EnergyCompare == nil && e.EnergyScale == nil {
		e.Notes = append(e.Notes, "文案含「能量」但未写出阈值/消耗量，未结构化")
	}
	if len(e.DamagePercents) > 1 {
		e.Notes = append(e.Notes, "同一句出现多个伤害百分比，语义需人工判定（不得累加）")
	}
	return e
}

// normalizeEnergyOp 把文案里的方向词折叠成统一比较符（只认明确措辞，不猜）。
func normalizeEnergyOp(s string) string {
	switch strings.TrimSpace(s) {
	case "大于等于", "不小于", ">=", "≥":
		return ">="
	case "大于", "高于", ">":
		return ">"
	case "小于等于", "不大于", "<=", "≤":
		return "<="
	case "小于", "低于", "<":
		return "<"
	default:
		// 「为」「达到」按等值记录；方向语义（达到=门槛）由消费方另判。
		return "="
	}
}

// Parse 解析单条文案（src 只作标记，不参与解析）。
func Parse(key TextKey, src Source, raw string) Entry {
	return parseEntry(key, src, raw)
}

// Conflict 双来源交叉核对的一处差异。
type Conflict struct {
	Key   TextKey
	Field string
	A     string
	B     string
}

// Diff 按 (ID, Level) 对齐两组来源的条目，返回抽取结果不一致的字段。
// 用途：报告里证明「client_dump 与 device_lua_all 的说法是否一致」。
func Diff(a, b []Entry) []Conflict {
	index := func(list []Entry) map[string]Entry {
		m := make(map[string]Entry, len(list))
		for _, e := range list {
			m[e.Key.String()] = e
		}
		return m
	}
	ia, ib := index(a), index(b)
	keys := make([]string, 0, len(ia))
	for k := range ia {
		if _, ok := ib[k]; ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []Conflict
	compare := func(key TextKey, field, x, y string) {
		if x != y {
			out = append(out, Conflict{Key: key, Field: field, A: x, B: y})
		}
	}
	for _, k := range keys {
		ea, eb := ia[k], ib[k]
		compare(ea.Key, "damage_percents", floats(ea.DamagePercents), floats(eb.DamagePercents))
		compare(ea.Key, "enhanced_percents", floats(ea.EnhancedPercents), floats(eb.EnhancedPercents))
		compare(ea.Key, "energy_threshold", intPtr(ea.EnergyThreshold), intPtr(eb.EnergyThreshold))
		compare(ea.Key, "energy_cost", intPtr(ea.EnergyCost), intPtr(eb.EnergyCost))
		compare(ea.Key, "consumes_all_energy", strconv.FormatBool(ea.ConsumesAllEnergy), strconv.FormatBool(eb.ConsumesAllEnergy))
	}
	return out
}

func floats(v []float64) string {
	parts := make([]string, 0, len(v))
	for _, f := range v {
		parts = append(parts, strconv.FormatFloat(f, 'f', -1, 64))
	}
	return strings.Join(parts, ",")
}

func intPtr(v *int32) string {
	if v == nil {
		return ""
	}
	return strconv.FormatInt(int64(*v), 10)
}
