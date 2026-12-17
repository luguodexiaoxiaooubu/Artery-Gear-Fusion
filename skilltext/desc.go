package skilltext

// t36 / N1：技能文案的「原文回落层」。
//
// 背景（docs/analysis/skill_numeric_20261109/REPORT.md §3）：服务端读技能文案有两条
// 不对称的通道 ——
//   通道 A（伤害倍率）：skilltext.RateTable，读 I18nData_Xls.lua，覆盖 2945 条；
//   通道 B（效果判定）：config.SkillOverviewConfig.ActiveDescFor，只读配表 JSON 的
//     lvNDesc，全表仅 1532/2945（52.0%）非空、玩家 306/615（49.8%）。
// 于是 DescribesHeal / ShieldBasisForSkill 等「按措辞判定」的逻辑对一半技能看不到文案，
// 静默回落默认值（治疗被判成伤害、护盾基准被判成 maxhp）。
//
// 本文件补的是**同一份真源**（I18nData_Xls.lua）的原始文案视图：只回答「这条技能这一级
// 的文案原文是什么」，不做任何数值抽取、不判断语义。语义判定仍由 config/combat 层负责，
// 因此不构成「升格」，也不违反包注释的三条纪律。
//
// 【为什么不在这里抽百分比】通道 B 的消费方（治疗/护盾/挑衅/增益归属）要的是措辞与
// 边界（第一个换行前 = 主动段），不是数值；把百分比也搬过来会让「概率数字被当成伤害
// 倍率」这类误用有了入口。数值一律仍走 RateTable（它有自己的严格闸门）。

import (
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

// DescTable 是「技能概述 id + 等级 → 原始文案」的只读索引。
//
// 内部按 id 分组存放并预排序等级，使 LookupNear 的时间复杂度与技能等级数（≤8）相关，
// 而不是与全表条目数（3389）相关 —— ActiveDescFor 在战斗与解析路径上调用极频繁。
type DescTable struct {
	byID    map[int32]map[int32]string
	levels  map[int32][]int32
	entries int
}

// BuildDescTable 用已解析的文案条目建立索引（同 id+level 后者覆盖，不应发生）。
func BuildDescTable(entries []Entry) *DescTable {
	t := &DescTable{
		byID:    make(map[int32]map[int32]string, len(entries)),
		levels:  make(map[int32][]int32, len(entries)),
		entries: len(entries),
	}
	for _, e := range entries {
		if e.Raw == "" {
			continue
		}
		id, lv := e.Key.ID, e.Key.Level
		if id <= 0 || lv <= 0 {
			continue
		}
		m, ok := t.byID[id]
		if !ok {
			m = make(map[int32]string, 8)
			t.byID[id] = m
		}
		m[lv] = e.Raw
	}
	for id, m := range t.byID {
		ls := make([]int32, 0, len(m))
		for lv := range m {
			ls = append(ls, lv)
		}
		sort.Slice(ls, func(i, j int) bool { return ls[i] < ls[j] })
		t.levels[id] = ls
	}
	return t
}

// Lookup 返回某技能某级的文案原文；ok=false 表示文案文件里没有这一条（精确匹配）。
func (t *DescTable) Lookup(id, level int32) (string, bool) {
	if t == nil {
		return "", false
	}
	m, ok := t.byID[id]
	if !ok {
		return "", false
	}
	s, ok := m[level]
	return s, ok
}

// LookupNear 按 ActiveDescFor 的同一口径就近取值：优先精确等级，其次 <=level 的
// 最大等级，最后退到最小等级（对应 config 层「n 级缺失向下回落、全缺取最小级」）。
//
// 为什么口径必须与 config 层一致：本表是 ActiveDescFor 的**回落层**，两级选择规则
// 不一致会让同一技能在「JSON 有文案」与「只有 I18n 文案」时表现不同。
func (t *DescTable) LookupNear(id, level int32) (string, bool) {
	if t == nil {
		return "", false
	}
	if level <= 0 {
		level = 1
	}
	m, ok := t.byID[id]
	if !ok || len(m) == 0 {
		return "", false
	}
	if s, ok := m[level]; ok && s != "" {
		return s, true
	}
	best := int32(0)
	for _, lv := range t.levels[id] {
		if lv <= level {
			best = lv
		}
	}
	if best > 0 {
		if s := m[best]; s != "" {
			return s, true
		}
	}
	ls := t.levels[id]
	if len(ls) > 0 {
		if s := m[ls[0]]; s != "" {
			return s, true
		}
	}
	return "", false
}

// Entries 返回建立索引时看到的条目数（诊断用）。
func (t *DescTable) Entries() int {
	if t == nil {
		return 0
	}
	return t.entries
}

// Usable 返回有非空原文的技能数（不是条目数）。
func (t *DescTable) Usable() int {
	if t == nil {
		return 0
	}
	return len(t.byID)
}

var (
	descMu       sync.Mutex
	descTablePtr atomic.Pointer[DescTable]
)

// DefaultDescTable 返回进程内共享的只读文案原文索引。
//
// 与 DefaultTable 共用同一次 I18nData_Xls.lua 解析结果（loadedEntries），不二次读盘；
// 只有在 RateTable 已被测试替换成内存表（loadedEntries == nil）时，才自力加载一次。
// 加载失败不是致命错误：返回空表 ⇒ 调用方保持原有「无文案」行为。
func DefaultDescTable() *DescTable {
	if tbl := descTablePtr.Load(); tbl != nil {
		return tbl
	}
	descMu.Lock()
	defer descMu.Unlock()
	if tbl := descTablePtr.Load(); tbl != nil {
		return tbl
	}
	// 先确保 RateTable 的加载逻辑跑过（它负责选路径并填 loadedEntries）。
	DefaultTable()
	var tbl *DescTable
	if entries := loadedEntries(); len(entries) > 0 {
		tbl = BuildDescTable(entries)
	} else {
		// t46：与 DefaultTable 同口径分片合并（首值保留），避免单文件回退与主表不一致。
		//
		// t9：这里原本是一段**未去重**的内联循环（t7 VERIFICATION §8 实测证据）。一旦
		// loadedEntries() 为空 —— 首次加载失败/为空，或测试用 SetDefaultTableForTest(nil)
		// 重置过表 —— 它会把 10 份候选分片再解析一遍，并刷出 8,161 条「分片冲突保留首值」
		// （t7 隔离回归里实测 16,323 条，全部落在这个分支）。
		// 改为复用 loadShards：内容相同的第二个来源直接跳过。合并口径（同 id+level 保留
		// 首值）与失败语义（无可读分片 → 空表）都不变。
		tbl = descFromShards(i18nCandidates())
	}
	descTablePtr.Store(tbl)
	return tbl
}

// descFromShards 按候选顺序分片加载并合并成文案表（回退路径的唯一实现）。
//
// 抽成独立函数是为了能用临时目录直接测回退语义（DefaultDescTable 的候选路径不可注入）：
//   - 内容不同的分片仍然合并：后片里首源没有的 key 必须补进来，不能"凑够分片就停"；
//   - 内容相同的第二个来源只解析一次（走 loadShards 的按内容去重）；
//   - 合并口径仍是「同 id+level 保留首值」，与 DefaultTable 逐字一致；
//   - 没有任何可读分片时返回空表 ⇒ 调用方保持原有「无文案」行为（失败语义不变）。
func descFromShards(candidates []string) *DescTable {
	perFile, perSource, _ := loadShards(candidates)
	if len(perFile) == 0 {
		return BuildDescTable(nil)
	}
	merged, _, _ := MergeEntriesFirstWins(perFile, perSource)
	return BuildDescTable(merged)
}

// SetDefaultDescTableForTest 覆盖进程内默认文案索引（仅测试用；传 nil 恢复未加载）。
func SetDefaultDescTableForTest(t *DescTable) {
	descMu.Lock()
	defer descMu.Unlock()
	descTablePtr.Store(t)
}

// digitRunRe 匹配文案里的数字串（含小数），用于 MaskNumbers。
var digitRunRe = regexp.MustCompile("[0-9]+(?:[.][0-9]+)?")

// MaskNumbers 把文案里的数字串替换成占位符（全角下划线），保留全部措辞与标点。
//
// 【为什么必须屏蔽】本回落层只服务**措辞判定**（治疗、护盾基准、特殊转伤害、增益/减益
// 归属），这些判定全部基于中文词，不需要数字。但 desc 同时被另外两个纯数字解析器消费
// （combat/active_buffs.go 的 parseActiveProbabilities 与 parseActiveDurations，都用宽正则
// 抓百分比与「持续N回合」），它们从未针对 I18n 文案做过审计：实测 158 个「JSON 无文案、
// 仅有 I18n 文案」的主动增益技能里，19 个会在首句抓到非概率语义的百分比（如「贯穿 30%
// 防御」「恢复 15% 目标最大生命值」「持续 2 回合」），直接回落会让这些技能的施法概率从
// 默认 100% 掉到 6%~75%，且方向随机。屏蔽数字后，两个数字解析器看到的仍是「没有数字」，
// 行为与回落前逐字一致；而措辞判定完全不受影响。
//
// 数值真源始终是 skilltext.RateTable（它有自己的严格闸门 PrimaryDamagePercent），
// 本函数不改变任何数值语义。
func MaskNumbers(s string) string {
	if s == "" {
		return s
	}
	return digitRunRe.ReplaceAllString(s, "＿")
}

// ---------------------------------------------------------------------------
// t36/N1：文案原文回落的运行期开关（AGF_TEXT_DESC）
// ---------------------------------------------------------------------------

// TextDescEnvKey 是「文案原文回落」的回滚开关。
//
// 为什么与 AGF_TEXT_DAMAGE 分开：那个开关决定**伤害倍率**是否用文案值整体替换（改数值），
// 本开关决定**效果判定**（治疗、护盾基准、特殊转伤害措辞）能否看到只有 I18n 才有的文案
// （改分流与目标池行为）。两者影响面不同，必须能分别回滚。
const TextDescEnvKey = "AGF_TEXT_DESC"

// TextDescEnabled 报告文案原文回落是否生效（默认 true）。
//
// 与 TextDamageEnabled 同款语义：每次现读环境变量，绝不做启动快照，支持运行期回滚。
// 取值 0/false/no/off/n/disable/disabled -> 关闭；其余（含未设置）-> 开启。
func TextDescEnabled() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(TextDescEnvKey))) {
	case "0", "false", "no", "off", "n", "disable", "disabled":
		return false
	default:
		return true
	}
}

// DescFor 是给外部调用方的便捷入口：等价于 DefaultDescTable().Lookup(id, level)。
func DescFor(id, level int32) (string, bool) {
	return DefaultDescTable().Lookup(id, level)
}

// DescForNear 等价于 DefaultDescTable().LookupNear(id, level)。
func DescForNear(id, level int32) (string, bool) {
	return DefaultDescTable().LookupNear(id, level)
}
