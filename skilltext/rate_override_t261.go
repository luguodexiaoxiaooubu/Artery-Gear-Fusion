package skilltext

// t261：15003703（苍雷希尔雷安 S3「3散射」）**第 4 级**单条文案倍率恢复。
//
// ## 为什么需要这一条白名单（已证实，t254 / t259 复核）
//
// I18n 原文（work/device_lua_all/I18nData_Xls.lua:22668，与 client_dump 同源哈希
// 3BE0E296B9C36427409AE2AC34F63CE593DDC4C6B9142F07D301AB843CEA3958）把「伤害」拆到了
// 百分数两侧：
//
//	造成伤<color> 104.1% </color>攻击力害
//
// 本包的严格锚点（rates.go 的 primaryPctRe）要求「造成」后只隔空白/白名单连词就出现数字，
// 于是 0 命中 ⇒ 被判 no_primary_clause ⇒ config.applyTextDamageRate 写 Note 即 return，
// 保留 SlotBaseRate(2.2) × UpgradeFactor(1.10) = 2.42。也就是「数值是对的、句子是坏的」：
// 宽松解析器（parse.go）其实已抽到 DamagePercents=[104.1]，只是锚点先行失败。
//
// ## 为什么是白名单（t259 C3 首选），而不是改锚点（C2）
//
// 锚点层放宽（容错 ≤N 个汉字 / 残字修补）会影响全部 8161 条合法级文案的匹配面，
// 误接收风险无法构造性归零；C3 是**单条显式名单**：作用域恰 1 个 (id, level)，
// 删条目即回滚，且只能接管本来就因 no_primary_clause 被拒的条目——
// 条件句/多值歧义/主目标分流/生命值混合/强化形态/越界这些拒用原因一条都不碰。
//
// ## 104.1 的确定性分级（不拔高）
//
//   - 已证实：原文数值完好（I18n 逐字节 104.1%），且该级升级项是「行动条增加量增加 10%」
//     （不是伤害项），故 L4 伤害应与 L3 持平；
//   - **推断**：原版实际生效值 = 104.1%（本白名单即按此推断取值）；
//   - 未知（保持开放，见 docs/analysis/batch8_rate_restore_20261112/）：
//     U1 字序错位成因（设备与客户端导出的两份 I18n 字节完全相同，不是哪一侧被改坏）；
//     U2 原版是否会同样 fail-open（若原版也走同一套锚点，则原版 L4 也是 2.42）；
//     U3 UI 是否显示数值（真机未测）；
//     U4 其余 9 条「含攻击力却拒用」的条目是否也该放行（本文件只接 1 条，其余冻结）。
//
// ## 回滚
//
// 删掉 rateOverridesT261 里对应条目（或整表置空）即回到改动前行为：L4 重新判
// no_primary_clause、TotalRate 回 2.42。测试用 SetRateOverridesT261ForTest 覆盖。
// 注意与 AGF_TEXT_DAMAGE=0 的回滚是**两条不同机制**：前者只影响 L4 且 Note=no_primary_clause；
// 后者整批关闭文案通道、五级全回槽位基线且 Note=disabled_by_env，数值虽同为 2.42 但语义不同，
// 报告中不得混为一谈（config/rate_override_t261_test.go 分别断言）。
//
// ## 与 t255（单套段表）的关系
//
// 正交：t255 改「一次施放用几段表/哪个池」，本文件只改「该级文案倍率取多少」。
// 两者都会影响每目标伤害，但**断言必须分开**：本修复的单套基线是 ATK×1.041×Σseg(1.0)×减免，
// 绝不能把双套时代的 1145/2662 当成本修复的期望值（t259 R1）。

import (
	"log"
	"sync"
)

// whyNoPrimaryClause 是「首句没有满足严格锚点的攻击力倍率」的拒用原因码。
//
// 抽成常量是为了让「生产者（PrimaryDamagePercent）」与「消费者（Lookup 的白名单门）」
// 用同一个字符串，避免白名单门因为字面量漂移而永远不生效。
const whyNoPrimaryClause = "no_primary_clause"

// rateOverridesT261 是**唯一**的白名单：一个技能的一个等级。
//
// 名单之外一行都不加（t259 R6：其它级冻结；其余 9 条含「攻击力」的拒用条目另立）。
// 值 = 原文百分数（104.1 表示 104.1%），不是倍率小数。
var (
	rateOverridesT261Mu sync.RWMutex
	rateOverridesT261   = map[int32]map[int32]float64{
		15003703: {4: 104.1},
	}
)

// rateOverrideT261Logged 让每条白名单命中只落一条日志（进程级去重）。
var rateOverrideT261Logged sync.Map

// rateOverrideT261 返回该 (id, level) 的白名单值。ok=false 表示不在名单里。
//
// 读锁保护：支持并发读取与测试期安全热替换。
func rateOverrideT261(id, level int32) (float64, bool) {
	rateOverridesT261Mu.RLock()
	defer rateOverridesT261Mu.RUnlock()
	levels, ok := rateOverridesT261[id]
	if !ok {
		return 0, false
	}
	pct, ok := levels[level]
	if !ok {
		return 0, false
	}
	return pct, true
}

// logRateOverrideT261 每个 (id, level) 只打一条，便于从运行日志确认「这条是白名单生效」，
// 而不是被误当成严格解析成功。
func logRateOverrideT261(id, level int32, pct float64) {
	key := int64(id)*100 + int64(level)
	if _, loaded := rateOverrideT261Logged.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	log.Printf("[SkillText] t261 白名单生效 id=%d lv=%d pct=%.1f%%（严格锚点判 no_primary_clause，按原文单条恢复；U1/U2 开放）",
		id, level, pct)
}

// RateOverrideT261Snapshot 返回白名单的深拷贝快照（审计/测试用，禁止用返回值改内部表）。
func RateOverrideT261Snapshot() map[int32]map[int32]float64 {
	rateOverridesT261Mu.RLock()
	defer rateOverridesT261Mu.RUnlock()
	out := make(map[int32]map[int32]float64, len(rateOverridesT261))
	for id, levels := range rateOverridesT261 {
		cp := make(map[int32]float64, len(levels))
		for lv, pct := range levels {
			cp[lv] = pct
		}
		out[id] = cp
	}
	return out
}

// SetRateOverridesT261ForTest 临时替换白名单（nil = 整表回滚到改动前行为），返回恢复函数。
//
// 只给测试/诊断用；生产路径不调用。恢复函数幂等（重复调用只还原一次原表）。
func SetRateOverridesT261ForTest(repl map[int32]map[int32]float64) func() {
	rateOverridesT261Mu.Lock()
	saved := rateOverridesT261
	rateOverridesT261 = repl
	rateOverridesT261Mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			rateOverridesT261Mu.Lock()
			rateOverridesT261 = saved
			rateOverridesT261Mu.Unlock()
		})
	}
}
