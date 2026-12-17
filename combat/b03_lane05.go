package combat

// B03-G05（lane05）：黑狐北斗/白狐银河/妮娜/奎因/缇米的原证子句消费。
//
// 本文件只补**原先没有任何消费者**的两条原文条款，其余子句复用既有消费点
// （逐条对应见 docs/analysis/skills_parallel_six_batch03_20261114/lane05/REPORT.md）：
//
//  1. 15007603（白狐银河 S3）「目标每附带 1 个减益效果便增加 12% 的伤害」——
//     t138 只接 15022202/205/206；b02-lane03 的 reL03PerDebuffDamage 认的是
//     「目标每有 N 个减益状态，伤害提升 M%」措辞，与本句不同形（实测该解析器对本技能
//     全级 miss）。本文件按本句自己的结构取数，乘区语义与 b02-lane03 同一条
//     （逐目标、1 + 每层% × 目标当前减益数、减益数走 t35DebuffCount 的 bsType==2 口径）。
//  2. 15007702（妮娜 S2「破晓形态」）「重置「最终黎明」的冷却时间」——
//     t173 只认「有 N% 的概率减少「X」冷却时间 M 回合」；t47#6 是**击杀时**减
//     「破晓形态」CD（15007703/15007783 侧）；t226 是队友死亡时的具名重置。
//     本句是「施放本技能时重置具名技能 CD」，此前无消费者（实测 S3 CurrentCD 不变）。
//
// 数值一律取**该技能该等级的精确原文**（t144ExactTexts：精确等级、不近填、不跨技能），
// 取不到即 fail-closed（返回 1.0 / 不重置），绝不写死数字。

import (
	"fmt"
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

// reB03L05PerDebuff 原文「目标每附带 1 个减益效果便增加 12% 的伤害」。
var reB03L05PerDebuff = regexp.MustCompile("目标每附带\\s*([0-9]+)\\s*个减益效果便增加\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*的伤害")

// reB03L05ResetCD 原文「重置「最终黎明」的冷却时间」。
var reB03L05ResetCD = regexp.MustCompile(`重置「([^」]{1,16})」的冷却时间`)

// b03L05PassiveSectionMarkers 主动段内联被动分隔词：用于截断同一段中后置的被动能力描述
// （例如 15000419/15019120「…额外获得被动能力，…重置…」、15007784「…；被动：…」、
// 15402413/14「…获得被动能力，…」），避免被动段内的具名 CD 重置子句被当作主动施放效果。
var b03L05PassiveSectionMarkers = []string{
	"获得被动",
	"被动能力",
	"被动：",
	"被动:",
}

// b03L05ResetCondMarkers 同句位于「重置「X」的冷却时间」之前的条件/触发事件/概率前提词。
// 命中任意一项即视为条件或事件触发重置（由各自专用消费者接管），不得走本文件无条件主动重置：
//   - 条件攻击重置：15014702/04（攻击后若…）、15016103（攻击后若目标生命值大于0）、
//     15019310/20（攻击后若存在处于宕机状态的目标…）；
//   - 击杀/致死/回合开始/队友死亡等事件重置：15000409/10/19、15000502、15001682、
//     15006014、15006692、15007502、15017203、15019110/20。
var b03L05ResetCondMarkers = []string{
	"若",
	"如果",
	"当",
	"只要",
	"除非",
	"时",
	"概率",
	"几率",
	"击杀",
	"死亡",
	"阵亡",
	"受到",
	"致命",
	"致死",
	"回合开始",
	"回合结束",
	"攻击后",
	"攻击敌方目标后",
	"使用「",
	"被动",
}

// b03L05PerDebuffPct 返回「每 N 个减益效果 +M%」折算的每层百分点（M/N）。
func b03L05PerDebuffPct(ovID, level int32) (float64, bool) {
	// t14：不再按 id 白名单排除合法替换行（觉醒 15007604 同句）；匹配失败即 fail-closed，
	// 因此不需要 id 保护，也不会把其它技能误算进来。
	if ovID <= 0 || level <= 0 {
		return 0, false
	}
	for _, text := range t144ExactTexts(ovID, level) {
		m := reB03L05PerDebuff.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		per, err1 := strconv.Atoi(m[1])
		pct, err2 := strconv.ParseFloat(m[2], 64)
		if err1 != nil || err2 != nil || per <= 0 || pct <= 0 || pct > 1000 {
			return 0, false
		}
		return pct / float64(per), true
	}
	return 0, false
}

// b03L05PerDebuffAmp 逐目标「每减益增伤」乘区（无该条款/无减益 ⇒ 1.0）。
// 与原版口径一致：1 + 每层% × 目标当前减益数；不与 b02/t138 名单重叠（id 不同）。
func b03L05PerDebuffAmp(sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || target == nil || sk.IsPassive {
		return 1.0
	}
	pct, ok := b03L05PerDebuffPct(sk.OverviewID, sk.SkillLevel)
	if !ok || pct <= 0 {
		return 1.0
	}
	n := t35DebuffCount(target)
	if n <= 0 {
		return 1.0
	}
	return 1.0 + pct/100.0*float64(n)
}

// b03L05HasConditionalOrEventPrefix 判定同句在「重置「X」的冷却时间」之前是否带有条件、
// 事件触发或概率前提。
func b03L05HasConditionalOrEventPrefix(prefix string) bool {
	for _, m := range b03L05ResetCondMarkers {
		if strings.Contains(prefix, m) {
			return true
		}
	}
	return false
}

// b03L05UnconditionalActiveResetName 仅从主动段（截断 \n/\r 后的被动段与内联被动标记）
// 提取无条件主动施放即触发的「重置「X」的冷却时间」目标名。
// 任何被动段、条件句（若/如果/当/时/攻击后等）或事件触发句（致死/击杀/回合开始等）一律拒绝。
func b03L05UnconditionalActiveResetName(text string) (string, bool) {
	active := text
	if idx := strings.IndexAny(active, "\r\n"); idx >= 0 {
		active = active[:idx]
	}
	for _, marker := range b03L05PassiveSectionMarkers {
		if idx := strings.Index(active, marker); idx >= 0 {
			active = active[:idx]
		}
	}
	matches := reB03L05ResetCD.FindAllStringSubmatchIndex(active, -1)
	for _, loc := range matches {
		mStart := loc[0]
		sentStart := 0
		if prevPeriod := strings.LastIndex(active[:mStart], "。"); prevPeriod >= 0 {
			sentStart = prevPeriod + len("。")
		}
		prefix := active[sentStart:mStart]
		if b03L05HasConditionalOrEventPrefix(prefix) {
			continue
		}
		return active[loc[2]:loc[3]], true
	}
	return "", false
}

// b03L05ResetCDName 返回无条件主动施放类技能在该等级主动段原文里「重置「X」的冷却时间」的 X。
// 全库合法命中仅覆盖无条件主动重置族（妮娜破晓形态 15007702/04/11..14/82/84 →「最终黎明」、
// 换色苏利尔驱逐 15022002/04/11..14 →「怒放与凋亡」、茉汀莉安秘密花园 15402402/04/11..14/92 →「深拥之吻」）；
// 所有被动技（isPassive!=0）、\n 后被动能力段（如 SP 北斗 15019110、15017203、15000409/10、15006014）
// 与条件句（如 15014702/04、15016103、15019310/20）一律 fail-closed 返回 ("", false)。
func b03L05ResetCDName(ovID, level int32) (string, bool) {
	if ovID <= 0 || level <= 0 {
		return "", false
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if ov, ok := mgr.GetSkillOverview(ovID); ok && ov != nil && ov.IsPassive != 0 {
			return "", false
		}
	}
	for _, text := range t144ExactTexts(ovID, level) {
		if name, ok := b03L05UnconditionalActiveResetName(text); ok {
			return name, true
		}
	}
	return "", false
}

// b03L05NamedCDResetLocked 施放 15007702 时重置「最终黎明」的冷却时间。
//
// 落点：常规行动收尾（!isExtraAction 域，调用方持 e.mu），与 b02-lane03 的
// 「释放技能时减少具名技能 CD」（l03ApplyNamedCDByCastLocked）同一时点。
// 名字→overviewID 走 skilltext.SkillOverviewsByExactName（I18n 技能名真源），
// 解析不到即 fail-closed（不猜 id）；只动**持有者自己技能表里**命中该名字的技能，
// 因此不会跨角色借 id。CD 改写后按既有 cdlist 通道重下发（t235 口径：pos=站位）。
func (e *CombatEngine) b03L05NamedCDResetLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) int {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead {
		return 0
	}
	if sk.IsPassive {
		return 0
	}
	name, ok := b03L05ResetCDName(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	ids := skilltext.SkillOverviewsByExactName(name)
	if len(ids) == 0 {
		return 0
	}
	set := make(map[int32]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	n := 0
	for _, slot := range sortedSkillSlots(actor) {
		s := actor.Skills[slot]
		if s == nil || s.IsPassive || !set[s.OverviewID] {
			continue
		}
		// t30：本次施放若已有冻结定义里的显式 Replaces token 接管该确切技能/槽，
		// 只让位这一个槽；其它同名技能或其它槽仍按原句重置（逐槽判定，绝不整函数 return）。
		if e.SkillFWLiveLocked().SkillAllOwnsNamedCDResetLocked(actor, sk, slot) {
			continue
		}
		s.CurrentCD = 0
		if entry := buildCdlistEntry(actor, s, e.Players, e.Enemies); entry != nil {
			res.CooldownUpdates = append(res.CooldownUpdates, entry)
		}
		n++
	}
	if n > 0 {
		actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	}
	return n
}

// b03L05FormSkills 是 S1「黑狐1技能」的单套选套白名单：**只有 15007501 一行**。
//
// 原证：原文「北斗攻击目标，对单体敌方目标造成 90.1% 攻击力的伤害…」（I18n
// Skilloverview_lv1Desc_15007501，7 级同句式）+ SkilloverviewData.targetNum=1；
// 配表该等级挂两套 sum：1100752x（note「黑狐2-1技能分支」、targetAmount=-1 全体、
// targetOnly=0、branch 3 段）与 1100751x（note「黑狐1」、targetAmount=1、targetOnly=1、
// branch 1 段）。config.ResolveSkill 的公共路径取**首套**池参数、把**两套**段表 append 进
// Rates（segSum=2.0）⇒ 现状是 S1 变成全体、段数 4 段（实测 E1/E2 双跳同倍率）。
// 全体形态只应由 t125 窗口（致死伤害无效后「繁华阳炎」变全体）在**本次施放**上打开：
// 窗口本身走 t125CastOverrideLocked 置 amount=-1（engine_skill.go，晚于本钩子），
// 与这里选单目标套不冲突。
//
// 本文件只覆写本次施放的 locals（rates/amount/targetOnly）与 res 的两个 id，
// sk 槽位指针一个字段不动（t219 R1/t255 同纪律）。结构断言不成立即 fail-open 保留旧行为。
var b03L05FormSkills = map[int32]string{
	15007501: "原文「对单体敌方目标」+ targetNum=1 + 非分支 sum amount=1/targetOnly=1 ⇒ 默认单目标套（全体仅 t125 窗口）",
}

// b03L05FormWarned 结构断言失败时每个 (ovID, level) 只打一次日志。
var b03L05FormWarned sync.Map

func b03L05FormWarnf(ovid, lv int32, format string, args ...interface{}) {
	key := int64(ovid)*100 + int64(lv)
	if _, loaded := b03L05FormWarned.LoadOrStore(key, struct{}{}); loaded {
		return
	}
	log.Printf("[COMBAT] B03-G05 单套选套 fail-open ov=%d lv=%d: %s（保留旧叠加/首套行为）", ovid, lv, fmt.Sprintf(format, args...))
}

// b03L05FormChoiceForSkill 为 15007501 本次施放选定「单目标套」。
// ok=false 表示不接管（不在名单/等级非法/配表取不到/结构断言不成立），回落旧行为。
func b03L05FormChoiceForSkill(ovid, lv int32) (formChoice, bool) {
	if _, listed := b03L05FormSkills[ovid]; !listed {
		return formChoice{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return formChoice{}, false
	}
	ov, ok := mgr.GetSkillOverview(ovid)
	if !ok || ov == nil {
		return formChoice{}, false
	}
	if lv < 1 || lv > ov.MaxLevel {
		return formChoice{}, false
	}
	sums := ov.Level(lv)
	if len(sums) != 2 {
		b03L05FormWarnf(ovid, lv, "该等级 sum 数=%d，期望 2（主套+分支套）", len(sums))
		return formChoice{}, false
	}
	main, ok := mgr.GetSkillSum(sums[1])
	if !ok || main == nil {
		b03L05FormWarnf(ovid, lv, "主套 sum=%d 取不到 Skillsum 行", sums[1])
		return formChoice{}, false
	}
	variant, ok := mgr.GetSkillSum(sums[0])
	if !ok || variant == nil {
		b03L05FormWarnf(ovid, lv, "分支套 sum=%d 取不到 Skillsum 行", sums[0])
		return formChoice{}, false
	}
	if main.TargetAmount != 1 || main.TargetOnly != 1 {
		b03L05FormWarnf(ovid, lv, "主套 sum=%d 的 amount=%d/only=%d，期望 1/1（单体）", sums[1], main.TargetAmount, main.TargetOnly)
		return formChoice{}, false
	}
	if variant.TargetAmount != -1 {
		b03L05FormWarnf(ovid, lv, "分支套 sum=%d 的 amount=%d，期望 -1（全体）", sums[0], variant.TargetAmount)
		return formChoice{}, false
	}
	br, ok := mgr.GetSkillBranch(main.FloorBranch)
	if !ok || br == nil || len(br.SkillsSeg) == 0 {
		b03L05FormWarnf(ovid, lv, "主套 sum=%d 的 branch=%d 无 SkillsSeg", sums[1], main.FloorBranch)
		return formChoice{}, false
	}
	seg := make([]float64, len(br.SkillsSeg))
	copy(seg, br.SkillsSeg)
	return formChoice{
		Rates:      seg,
		Amount:     main.TargetAmount,
		TargetOnly: main.TargetOnly,
		SumID:      sums[1],
		BranchID:   main.FloorBranch,
	}, true
}
