package skilltext

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

// ---------------------------------------------------------------------------
// t34 / B14b：文案主伤害倍率的「只读取数层」
//
// 用户裁定「技能数值以文本为主」，策略 B+D（分槽灰度 + 仅玩家 AG）。本层只回答一个
// 问题：某个技能概述 id 的某一级，文案首句是否给出**唯一一个**「造成 N% 攻击力」？
// 给出则返回 N（百分数），否则返回拒用原因字符串（fail-open，调用方保持现值）。
//
// 三条纪律沿用 B12（见 parse.go 包注释）：
//  1. 只读：不 import config/combat/network，不改变任何战斗状态；
//  2. 不升格：本层只输出「文案里写了多少」，是否真的替换 TotalRate 由 config 层裁决；
//  3. 不猜：判不出来就返回原因，绝不返回兜底数值。
//
// 判定口径与 B14a 差异表（docs/analysis/skill_implementation_audit_20261108/B14a）
// 完全一致，逐条对应：
//   - firstClause：先截到第一个换行，再截到第一个「。」（不切逗号/分号）；
//   - 锚点：`造成 … N% (自身)攻击力`，即百分比后必须紧跟「攻击力」，
//     否则「造成 50% 的伤害」这类非攻击力倍率会被误当总倍率；
//   - t39/D1：允许「造成」与数字之间插入**白名单**连词（多段总计/多段/共计/总计），
//     因为 15005803/15005804 写的是「造成多段总计 144.2% 攻击力的伤害」。
//     白名单是穷举枚举，不得改成 `.*?` 之类的通配——那会把「造成多段伤害，
//     消耗 50% 当前生命值」这类条件句误当主倍率（t34 §4-D1 反例）；
//   - 首句出现「主目标外」→ split_main_offtarget（需要按目标分流）；
//   - 首句出现「自身最大生命值」→ hybrid_atk_plus_maxhp（生命值分量无字段）；
//   - 首句出现「强化」→ enhanced_in_first_sentence（基础/强化无法在无能量时区分）；
//   - 首句出现两个及以上「造成…攻击力」→ multi_in_first_sentence（追加攻击等）；
//   - 与 B12 解析器的首值不一致 → parser_disagrees（同句语义有歧义）；
//   - 0 < N <= 1000 之外 → pct_out_of_range。
// ---------------------------------------------------------------------------

// primaryPctRe 与 B14a 差异表工具用的正则同源（docs/.../B14a/audit_tool_main.go.txt:19）；
// t39 在原正则的「造成\\s*」后增加白名单连词分组，其余部分逐字不变。
var primaryPctRe = regexp.MustCompile("造成\\s*(?:(?:多段总计|多段|共计|总计)\\s*)?([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*(?:自身)?攻击力")

// reNonDamageMaxHP 匹配首句中属于治疗或护盾（非伤害公式）的「自身最大生命值」子句，
// 避免 15010102/15010104/15010001 等「造成 X% 攻击力的伤害…恢复 Y% 自身最大生命值的血量」
// 被误判成 hybrid_atk_plus_maxhp 而 fail-open 到槽位基准倍率。
var reNonDamageMaxHP = regexp.MustCompile(`(?:恢复|回复)[^，。；]*?自身最大生命值的(?:血量|生命值)|(?:赋予|获得)[^，。；]*?自身最大生命值的[〈<]?防护罩`)

func hasSplitMainOfftarget(clause string) bool {
	if !strings.Contains(clause, "主目标外") {
		return false
	}
	for _, part := range strings.FieldsFunc(clause, func(r rune) bool { return r == '；' || r == ';' }) {
		if !strings.Contains(part, "主目标外") {
			continue
		}
		if strings.Contains(part, "伤害") || strings.Contains(part, "攻击力") {
			return true
		}
	}
	return false
}

func hasHybridMaxHPDamage(clause string, hasSingleAtkMatch bool) bool {
	if !strings.Contains(clause, "自身最大生命值") {
		return false
	}
	if !hasSingleAtkMatch {
		return true
	}
	cleaned := reNonDamageMaxHP.ReplaceAllString(clause, "")
	return strings.Contains(cleaned, "自身最大生命值")
}

// RateTable 是「技能概述 id + 等级 → 文案主伤害百分比」的只读索引。
type RateTable struct {
	rates    map[string]float64
	why      map[string]string
	ratesInt map[uint64]float64
	whyInt   map[uint64]string
	// entries 是建立索引时看到的文案条目数（用于启动日志与报告核对）。
	entries int
}

func rateKey(id, level int32) string {
	return strconv.FormatInt(int64(id), 10) + "/" + strconv.FormatInt(int64(level), 10)
}

func rateIntKey(id, level int32) uint64 {
	return uint64(uint32(id))<<32 | uint64(uint32(level))
}

// BuildRateTable 用已解析的文案条目建立索引。同 id+level 重复时后者覆盖（不应发生）。
func BuildRateTable(entries []Entry) *RateTable {
	t := &RateTable{
		rates:    make(map[string]float64, len(entries)),
		why:      make(map[string]string, len(entries)/4),
		ratesInt: make(map[uint64]float64, len(entries)),
		whyInt:   make(map[uint64]string, len(entries)/4),
		entries:  len(entries),
	}
	for _, e := range entries {
		pct, reason := PrimaryDamagePercent(e)
		k := rateKey(e.Key.ID, e.Key.Level)
		ik := rateIntKey(e.Key.ID, e.Key.Level)
		if reason != "" {
			t.why[k] = reason
			t.whyInt[ik] = reason
			delete(t.rates, k)
			delete(t.ratesInt, ik)
			continue
		}
		t.rates[k] = pct
		t.ratesInt[ik] = pct
		delete(t.why, k)
		delete(t.whyInt, ik)
	}
	return t
}

// Lookup 返回某技能某级的文案主伤害百分比；reason 非空表示该级不可用（fail-open）。
//
// 空表（文案文件缺失/未加载）时一律返回 reason="table_empty"，
// 调用方据此保持现值并打日志——绝不因为「没有文案」而改动数值。
func (t *RateTable) Lookup(id, level int32) (float64, string) {
	if t == nil || len(t.rates) == 0 && len(t.why) == 0 {
		return 0, "table_empty"
	}
	ik := rateIntKey(id, level)
	if pct, ok := t.ratesInt[ik]; ok {
		return pct, ""
	}
	if reason, ok := t.whyInt[ik]; ok {
		// t261：**单条白名单**只接管「严格锚点判 no_primary_clause」的条目（t259 C3）。
		// 作用域 = rate_override_t261.go 里的 {15003703: {4: 104.1}}；其余任何拒用原因
		// （条件句/多值歧义/主目标分流/生命值混合/强化形态/越界）一律原样返回，零误收。
		// 取值放在 Lookup 而不是建表处：rates/why 两张映射保持严格解析的原样，
		// 651 条「含百分数却拒用」清单逐条不变，运行期删掉名单即回滚（无需重建索引）。
		if reason == whyNoPrimaryClause {
			if pct, hit := rateOverrideT261(id, level); hit {
				logRateOverrideT261(id, level, pct)
				return pct, ""
			}
			// t188：后句/ markup-split 唯一伤害锚点接管（审计域 16 ID，真规则非硬编码）。
			// 只进 no_primary_clause 门；rates/why 映射不变；被动红线由 config 闸守。
			if pct, hit := LaterSentencePctFor(id, level); hit {
				logRateLaterT188(id, level, pct, LaterSentenceHybridFor(id, level))
				return pct, ""
			}
		}
		return 0, reason
	}
	return 0, "no_entry"
}

// Entries 返回建立索引时看到的文案条目数。
func (t *RateTable) Entries() int {
	if t == nil {
		return 0
	}
	return t.entries
}

// Usable 返回可用的「技能/等级」条数（不区分技能归属）。
func (t *RateTable) Usable() int {
	if t == nil {
		return 0
	}
	return len(t.rates)
}

// PrimaryDamagePercent 判定一条文案是否给出唯一的主伤害百分比（B14a 口径）。
// 返回 (百分比, "") 表示可用；返回 (0, reason) 表示 fail-open 及原因。
func PrimaryDamagePercent(e Entry) (float64, string) {
	clause := FirstClause(e.Raw)
	if clause == "" {
		return 0, "empty_text"
	}
	matches := primaryPctRe.FindAllStringSubmatch(clause, -1)
	reason := ""
	switch {
	case len(matches) == 0:
		reason = whyNoPrimaryClause
	case len(matches) > 1:
		reason = "multi_in_first_sentence"
	}
	switch {
	case hasSplitMainOfftarget(clause):
		reason = "split_main_offtarget"
	case hasHybridMaxHPDamage(clause, len(matches) == 1):
		reason = "hybrid_atk_plus_maxhp"
	case hasEnhanceFormWordIn(clause, len(matches) > 0):
		reason = "enhanced_in_first_sentence"
	}
	if reason != "" {
		return 0, reason
	}
	v, err := strconv.ParseFloat(matches[0][1], 64)
	if err != nil {
		return 0, "unparsable"
	}
	if v <= 0 || v > 1000 {
		return 0, "pct_out_of_range"
	}
	// B12 解析器用更宽的锚点（不要求「攻击力」紧跟），若它抽到的首值与此不同，
	// 说明同句存在两个百分比语义（例：「造成 50% 伤害并使目标受到 30% 攻击力…」），
	// 一律 fail-open，避免把附加效果当主倍率。
	if len(e.DamagePercents) > 0 && e.DamagePercents[0] != v {
		return 0, "parser_disagrees"
	}
	return v, ""
}

// FirstClause 取文案首句：先截到第一个换行，再截到第一个「。」，并去掉颜色标记。
func FirstClause(raw string) string {
	s := raw
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	if i := strings.Index(s, "。"); i >= 0 {
		s = s[:i]
	}
	return strings.TrimSpace(StripMarkup(s))
}

// ---------------------------------------------------------------------------
// 默认表：进程内一次加载（真机 Lua 优先，客户端导出作兜底）
// ---------------------------------------------------------------------------

type defaultRateSnapshot struct {
	table *RateTable

	// t36/N1：与 table **同一次加载**的原始条目缓存。
	// DescTable（原始文案回落层）复用它，避免为了取文案而二次读盘
	// （I18nData_Xls.lua 5MB，二次加载会让启动日志与耗时都翻倍）。
	entries []Entry
}

var (
	defaultRateMu  sync.Mutex
	defaultRatePtr atomic.Pointer[defaultRateSnapshot]
)

// i18nCandidates 是 I18nData_Xls.lua 的候选路径。服务端一般在 server/ 下启动，
// 测试在 server/tests / server/skilltext 下运行，故覆盖 0~3 层上级目录。
// 也允许用环境变量 AGF_I18N_LUA 显式指定（部署到别处时用）。
func i18nCandidates() []string {
	i18nOverrideMu.RLock()
	override := i18nCandidatesOverride
	i18nOverrideMu.RUnlock()
	if len(override) > 0 { // t103/a2 测试注入（默认 nil，生产无影响）
		out := make([]string, len(override))
		copy(out, override)
		return out
	}
	if p := strings.TrimSpace(os.Getenv("AGF_I18N_LUA")); p != "" {
		return []string{p}
	}
	// t46:真机优先的 base/_1.._4 分片 Desc 加载，client_dump 同源兜底。
	// 同key保留首值（见 MergeEntriesFirstWins），禁止后片静默覆盖。
	//
	// 在线更新源（updates/latest.json）将 33 份运行时 Lua 扁平落盘至 data/config/<shard>，
	// 完整 ZIP/APK 打包至 data/config/lua/<shard>；每个配置目录先探扁平路径再探 lua/ 子目录，
	// 既让单文件控制台冷启动在线初始化开箱即用，也让老包在线更新后新版 Lua 覆盖旧包。
	shards := []string{"I18nData_Xls.lua", "I18nData_Xls_1.lua", "I18nData_Xls_2.lua", "I18nData_Xls_3.lua", "I18nData_Xls_4.lua"}
	roots := []string{"", "..", "../..", "../../.."}
	out := make([]string, 0, len(shards)*10+len(roots)*len(shards)*4)
	seen := make(map[string]struct{}, 64)
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		if _, dup := seen[p]; dup {
			return
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	addCfgDir := func(cfgDir string) {
		cfgDir = strings.TrimSpace(cfgDir)
		if cfgDir == "" {
			return
		}
		for _, s := range shards {
			add(filepath.Join(cfgDir, s))
		}
		for _, s := range shards {
			add(filepath.Join(cfgDir, "lua", s))
		}
	}
	if envCfg := strings.TrimSpace(os.Getenv("AGF_CONFIG_DIR")); envCfg != "" {
		addCfgDir(envCfg)
	}
	if envData := strings.TrimSpace(os.Getenv("AGF_DATA_DIR")); envData != "" {
		addCfgDir(filepath.Join(envData, "config"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		exeDir := filepath.Dir(exe)
		addCfgDir(filepath.Join(exeDir, "data", "config"))
	}
	for _, r := range roots {
		addCfgDir(filepath.Join(r, "data", "config"))
	}
	for _, r := range roots {
		for _, s := range shards {
			add(filepath.Join(r, "work/device_lua_all/"+s))
		}
	}
	for _, r := range roots {
		for _, s := range shards {
			add(filepath.Join(r, "client_dump/configs_lua/"+s))
		}
	}
	return out
}

// MergeEntriesFirstWins 按候选顺序合并多分片条目，同 id+level 保留首值并记录冲突来源。
// 返回合并后条目、冲突数、每来源条目数。禁止后片静默覆盖。
func MergeEntriesFirstWins(perFile [][]Entry, perSource []string) ([]Entry, int, map[string]int) {
	seen := make(map[string]int)
	counts := make(map[string]int)
	var out []Entry
	conflicts := 0
	for fi, entries := range perFile {
		src := ""
		if fi < len(perSource) {
			src = perSource[fi]
		}
		counts[src] = len(entries)
		for _, e := range entries {
			k := e.Key.String()
			if _, ok := seen[k]; ok {
				conflicts++
				log.Printf("[SkillText] 分片冲突保留首值: key=%s 首源=%s 后源=%s", k, perSource[seen[k]], src)
				continue
			}
			seen[k] = fi
			out = append(out, e)
		}
	}
	return out, conflicts, counts
}

// fileDigest 返回文件内容的 SHA-256 摘要与字节数（只读，不解析）。
//
// t6：只用来识别「同一份字节被两个来源各放了一份」，不参与任何取值。
// 读取失败返回 ok=false，调用方按「无法判定重复」处理（照旧解析，fail-open）。
func fileDigest(path string) (digest string, size int64, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, false
	}
	return hex.EncodeToString(h.Sum(nil)), n, true
}

// loadShards 按候选顺序解析可读的分片，并按**内容**跳过重复来源。
//
// t6：i18nCandidates() 会同时列出 work/device_lua_all 与 client_dump/configs_lua
// 两个来源，5 个分片各解析两遍（实测 18,809,836 B × 2 = 37.6 MB，首次 6001
// EnterSection 被 sync.Once 挡在门内 17.74 s：客户端 2026-11-10 21:17:31.802 发出
// → 21:17:49.539 才收到回包，之后整条挂机链都在这段黑洞里错位）。
//
// 为什么按内容、不按别的：
//   - 按路径去重无效：roots 有 ""/".."/"../.."/"../../.." 四层，同一物理文件会以不同
//     相对路径出现多次，而真正重复的是**另一份拷贝**（两个来源的字节完全相同）；
//   - 按「凑够 5 个分片即停」会漏掉「device 只有 3 片、client_dump 补 2 片」的部署，
//     那 2 片的文案会整体丢失，进而改变文案倍率取值；
//   - 内容相同 ⇒ 旧实现里这些条目全部落进 MergeEntriesFirstWins 的「保留首值」冲突
//     分支，跳过的键在合并结果里本来就不存在，因此不改变任何 key 的取值
//     （守 TestSkillTextTableUnchanged 与 TestI18nCandidatesSkipByteIdenticalShards）。
//
// 读盘失败按无法判定重复处理（照旧解析，fail-open），行为与修复前一致。
// 上限仍是 10 份：即使部署里真有 10 份不同内容的分片，也不会无限遍历候选表。
// dedupI18nShards 按候选顺序过滤存在的非目录分片，并基于文件内容 SHA-256 跳过重复来源（最多保留 10 份）。
func dedupI18nShards(candidates []string) (paths []string, sources []Source, skippedDup int) {
	parsed := make(map[string]string, 8) // 内容摘要 -> 首次命中的路径
	for _, p := range candidates {
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		if digest, size, ok := fileDigest(p); ok {
			if first, dup := parsed[digest]; dup {
				if skippedDup == 0 {
					log.Printf("[SkillText] 文案分片内容相同，跳过重复解析: keep=%s (%d B) skip=%s", first, size, p)
				}
				skippedDup++
				continue
			}
			parsed[digest] = p
		}
		src := SourceDeviceLua
		if strings.Contains(p, "client_dump") {
			src = SourceClientDump
		}
		paths = append(paths, p)
		sources = append(sources, src)
		if len(paths) >= 10 {
			break
		}
	}
	return paths, sources, skippedDup
}

func loadShards(candidates []string) (perFile [][]Entry, perSource []string, skippedDup int) {
	paths, sources, skippedDup := dedupI18nShards(candidates)
	for i, p := range paths {
		entries, err := LoadI18nFile(p, sources[i])
		if err != nil {
			log.Printf("[SkillText] 读取文案失败（fail-open，跳过该分片）: path=%s err=%v", p, err)
			continue
		}
		perFile = append(perFile, entries)
		perSource = append(perSource, p)
	}
	return perFile, perSource, skippedDup
}

func hasI18nCandidatesOverride() bool {
	i18nOverrideMu.RLock()
	has := len(i18nCandidatesOverride) > 0
	i18nOverrideMu.RUnlock()
	return has
}

// DefaultTable 返回进程内共享的只读索引；首次调用时复用 getSharedI18n 单次扫盘结果。
//
// 加载失败不是致命错误（只读工具层）：返回空表 ⇒ 所有技能 fail-open 保持现值，
// 只打一条日志。加载成功后 TotalRate 的替换由 config.ResolveSkill 逐条裁决。
func DefaultTable() *RateTable {
	if st := defaultRatePtr.Load(); st != nil {
		return st.table
	}
	defaultRateMu.Lock()
	defer defaultRateMu.Unlock()
	if st := defaultRatePtr.Load(); st != nil {
		return st.table
	}

	shared := getSharedI18n()
	var (
		tbl     *RateTable
		entries []Entry
	)
	explicitPath := ""
	if !hasI18nCandidatesOverride() {
		explicitPath = strings.TrimSpace(os.Getenv("AGF_I18N_LUA"))
	}
	if shared.rateFileCount == 0 {
		if explicitPath != "" {
			log.Printf("[SkillText] 显式文案路径读取失败（fail-open）: path=%s", explicitPath)
		} else {
			log.Printf("[SkillText] 未找到 I18nData_Xls.lua（fail-open，保持现有倍率）；可用 AGF_I18N_LUA 指定路径")
		}
		tbl = BuildRateTable(nil)
	} else {
		entries = shared.rateEntries
		tbl = BuildRateTable(entries)
		if explicitPath != "" {
			log.Printf("[SkillText] 文案倍率表已加载(显式路径): path=%s entries=%d usable=%d", explicitPath, tbl.Entries(), tbl.Usable())
		} else {
			log.Printf("[SkillText] 文案倍率表已加载(分片合并): files=%d skipped_dup=%d entries=%d usable=%d conflicts=%d",
				shared.rateFileCount, shared.rateSkippedDup, tbl.Entries(), tbl.Usable(), shared.rateConflicts)
		}
	}
	st := &defaultRateSnapshot{
		table:   tbl,
		entries: entries,
	}
	defaultRatePtr.Store(st)
	return st.table
}

// TableFromFile 从指定文件建立索引（测试与一次性比对用）。
func TableFromFile(path string) (*RateTable, error) {
	entries, err := LoadI18nFile(path, SourceDeviceLua)
	if err != nil {
		return nil, err
	}
	return BuildRateTable(entries), nil
}

// SetDefaultTableForTest 覆盖进程内默认表（仅测试用；传 nil 恢复为未加载状态）。
func SetDefaultTableForTest(t *RateTable) {
	defaultRateMu.Lock()
	defer defaultRateMu.Unlock()
	if t == nil {
		defaultRatePtr.Store(nil)
		return
	}
	defaultRatePtr.Store(&defaultRateSnapshot{
		table:   t,
		entries: nil,
	})
}

// loadedEntries 返回 DefaultTable 首次加载时看到的原始条目（可能为 nil）。
func loadedEntries() []Entry {
	if st := defaultRatePtr.Load(); st != nil {
		return st.entries
	}
	return nil
}

// ---------------------------------------------------------------------------
// t14 / P1-1：文案倍率运行期回滚开关（AGF_TEXT_DAMAGE）
// ---------------------------------------------------------------------------

// TextDamageEnvKey 是文案倍率回滚开关的环境变量名。
const TextDamageEnvKey = "AGF_TEXT_DAMAGE"

var (
	textDamageMu        sync.Mutex
	textDamageLastKnown = -1 // -1 未求值；0 关闭；1 开启。仅用于「状态翻转才打日志」
	textDamageWarned    = map[string]struct{}{}
)

// TextDamageEnabled 报告文案倍率是否生效（默认 true）。
//
// 与 combat/damage_log.go 的 sync.Once 写法**刻意不同**：AGF_LOG_DAMAGE 只是日志开关，
// 启动读一次无害；本开关决定**服务端权威伤害数值**，必须能运行期回滚，故每次调用都现读
// 环境变量，绝不做启动快照（P1-1 硬要求）。
//
// 取值（大小写不敏感 + 去首尾空白）：
//   - 0/false/no/off/n/disable/disabled  -> 关闭
//   - 1/true/yes/on/y/enable/enabled     -> 开启
//   - 未设置 / 空串                       -> 开启（保持 B14b 已接入的 107 例行为）
//   - 其他任意值                          -> 开启 + 一次性告警
//     （宁可不改数值，也不让误配把玩法静默改掉）
func TextDamageEnabled() bool {
	raw, set := os.LookupEnv(TextDamageEnvKey)
	on := true
	if set {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "", "1", "true", "yes", "on", "y", "enable", "enabled":
			on = true
		case "0", "false", "no", "off", "n", "disable", "disabled":
			on = false
		default:
			on = true
			warnTextDamageIllegal(raw)
		}
	}
	logTextDamageTransition(raw, set, on)
	return on
}

// logTextDamageTransition 在首次求值与每次状态翻转时各打一条（不刷屏）。
func logTextDamageTransition(raw string, set, on bool) {
	cur := 0
	if on {
		cur = 1
	}
	textDamageMu.Lock()
	prev := textDamageLastKnown
	textDamageLastKnown = cur
	textDamageMu.Unlock()
	if prev == cur {
		return
	}
	switch {
	case !set || strings.TrimSpace(raw) == "":
		log.Printf("[SkillText] 文案倍率开关：%s 未设置（默认开启，玩家一槽文本倍率生效）", TextDamageEnvKey)
	case on:
		log.Printf("[SkillText] 文案倍率开关：%s=%s（已开启，玩家一槽文本倍率生效）", TextDamageEnvKey, raw)
	default:
		log.Printf("[SkillText] 文案倍率开关：%s=%s（已关闭，回退 SlotBaseRate*UpgradeFactor）", TextDamageEnvKey, raw)
	}
}

// warnTextDamageIllegal 同一非法取值只告警一次。
func warnTextDamageIllegal(raw string) {
	textDamageMu.Lock()
	_, seen := textDamageWarned[raw]
	if !seen {
		textDamageWarned[raw] = struct{}{}
	}
	textDamageMu.Unlock()
	if seen {
		return
	}
	log.Printf("[SkillText] %s=%q 不是合法开关值（按默认「开启」处理）；合法关闭值示例：0 / false / off",
		TextDamageEnvKey, raw)
}

// ResetTextDamageStateForTest 复位开关状态缓存，使下一次求值重新打日志（仅测试用）。
func ResetTextDamageStateForTest() {
	textDamageMu.Lock()
	textDamageLastKnown = -1
	textDamageWarned = map[string]struct{}{}
	textDamageMu.Unlock()
}

func hasEnhanceFormWord(clause string) bool {
	s := clause
	for {
		i := strings.Index(s, "〈")
		if i < 0 {
			break
		}
		j := strings.Index(s[i:], "〉")
		if j < 0 {
			break
		}
		s = s[:i] + s[i+j+len("〉"):]
	}
	for _, w := range []string{"不可强化", "无法强化", "强化无效", "可强化"} {
		s = strings.ReplaceAll(s, w, "")
	}
	return strings.Contains(s, "强化")
}
func hasEnhanceFormWordIn(clause string, haveAnchor bool) bool {
	if !haveAnchor {
		return strings.Contains(clause, "强化")
	}
	return hasEnhanceFormWord(clause)
}
