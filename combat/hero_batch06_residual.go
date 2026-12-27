package combat

// t21（组06 残留条款补齐）：在本车道 t7 已通过的实现之后，补 5 处**原文明确、当前无消费者
// 或实现有误**的条款。每条只按原文取值，缺证一律 fail-open 保旧链，不填约定值。
//
//	① 15001904 奈莎觉醒 S3：〈攻击力上升〉持续 2 回合、〈无敌〉持续 1 回合（按效果名绑定）；
//	   15012903/04/11-14 可琳姆 S3 族：〈防护罩〉3 回合、〈免疫〉2 回合（同上，名字绑定）；
//	② 15012911/14 可琳姆专武：全体己方「清除 1 个减益」；15012912/13：主目标 + 主目标外
//	   随机 1/2 名（真随机取样，不用位置排序冒充随机；排除主目标重复、死亡与非己方）；
//	③ 15006803/04 杰西 S3 低血伤害分支：「伤害加成值由 15.9% 自身最大生命值变为
//	   50.9% 自身已损失生命值」；
//	④ 15004603/04/07/08 修罗：「任意角色回合结束时若自身能量值为 0，则结束「修罗模式」」，
//	   按变形前技能表快照恢复原槽并继承当前冷却（不清能量、不发资源）；
//	⑤ 受击扣能（t7 引入）与既有「每命中一次」事件契约绑定，本文件只补边界用例。

import (
	"log"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/pb"
)

var b06CorimPreCleansedCast sync.Map

// ---------------------------------------------------------------------------
// ① 指定效果的持续回合：按「效果名所在子句」绑定，不按出现顺序摊派
// ---------------------------------------------------------------------------
//
// 为什么不能在通用 parseActiveDurations 里改：它按「持续 N 回合」的出现顺序把 N 摊给
// Desc2 条目下标，而原文的叙述顺序与 Desc2 顺序并不一致：
//
//	15001904 lv1Desc2 = 50999001(攻击力上升), 50999501(无敌), 51999002(追加回合)
//	原文      = 「赋予 1 名己方目标〈无敌〉状态，持续 1 回合…为自身赋予〈攻击力上升〉状态，
//	             持续 2 回合」——顺序相反 ⇒ 攻击力上升拿到 1、无敌拿到 2，两条都错。
//	15012903/04/11-14 lv1Desc2 = 50999503(免疫), 50999701(防护罩), 50999511(受伤减轻)
//	原文      = 「…产生 20%…的〈防护罩〉状态，持续 3 回合，并产生〈免疫〉状态，持续 2 回合」
//	             ⇒ 免疫拿到 3、护罩拿到 2，两条都错。
//
// 修全表解析器会波及 1396+745 条（t163 冻结令），故只在本组技能上做**按效果名绑定**。

// b06ItemEffectName 组06 需要在原文里按名字取「持续 N 回合」的 Desc2 键。
var b06ItemEffectName = map[int32]string{
	50999001: "攻击力上升",
	50999501: "无敌",
	50999701: "防护罩",
	50999503: "免疫",
}

// b06DurationSkillSet 适用「按效果名绑定」的组06 技能（其余技能一律不动）。
var b06DurationSkillSet = map[int32]bool{
	15001903: true, // 奈莎 S3：无敌 1 回合
	15001904: true, // 奈莎觉醒 S3：攻击力上升 2、无敌 1
	15012903: true, // 可琳姆 S3：防护罩 3
	15012904: true, // 可琳姆 S4(觉醒)：防护罩 3、免疫 2
	15012911: true, // 专武 S3-1
	15012912: true, // 专武 S3-2
	15012913: true, // 专武 S3-3
	15012914: true, // 专武 S3-4
}

// reB06Dur 只认「持续 N 回合」（原文形如「持续<color=…>3</color>回合」，t12SkillTexts 已剥标签）。
var reB06Dur = regexp.MustCompile("持续\\s*([0-9]+)\\s*回合")

// b06DurationAfterName 在**含该效果名的同一句**里取「持续 N 回合」。
// 句界沿用 t31SplitSentences（。；\n，不切逗号）：原文的状态与持续回合在同一句内。
func b06DurationAfterName(text, name string) (int32, bool) {
	if strings.TrimSpace(name) == "" {
		return 0, false
	}
	for _, sentence := range t31SplitSentences(text) {
		idx := strings.Index(sentence, "〈"+name+"〉")
		if idx < 0 {
			continue
		}
		m := reB06Dur.FindStringSubmatch(sentence[idx:])
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 || n > 10 {
			return 0, false
		}
		return int32(n), true
	}
	return 0, false
}

// heroBatch06ApplySpecDurations 在 ActiveBuffSpecsForSkill 尾部把上面几个效果名的持续回合
// 写回各自 spec。逐级取原文（JSON 先、I18n 兜底，任一给出数字即用）；取不到保持原值。
func heroBatch06ApplySpecDurations(overviewID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 || !b06DurationSkillSet[overviewID] {
		return specs
	}
	if level <= 0 {
		level = 1
	}
	for i := range specs {
		name, ok := b06ItemEffectName[specs[i].ItemShowID]
		if !ok {
			continue
		}
		for _, text := range t12SkillTexts(overviewID, level) {
			n, ok := b06DurationAfterName(text, name)
			if !ok {
				continue
			}
			specs[i].Duration = n
			break
		}
	}
	return specs
}

// ---------------------------------------------------------------------------
// ② 可琳姆 S3 专武族「清除减益」的收件人
// ---------------------------------------------------------------------------
//
// 原文（I18n lvNDesc_15012911-14，六级同句；server JSON 的 lvNDesc **没有这一句**，
// 客户端 configs_lua 行内 lv1Desc 与 server JSON 一致（同样缺句）——即该子句只存在于
// I18n 文案表，故只能从 I18n 取值，通用 ParseDispelSpecFromDesc 走 JSON 展示串必然 miss）：
//
//	15012911：「为主目标清除 1 个减益状态后，为全体己方目标恢复…」
//	15012912：「为主目标及主目标外随机 1 个目标清除 1 个减益状态后…」
//	15012913：「为主目标及主目标外随机 2 个目标清除 1 个减益状态后…」
//	15012914：「为全体己方目标清除 1 个减益状态后…」
//
// 收件人纪律：主目标 = 本次施放选择的目标（治疗主体）；「主目标外随机 N 个目标」必须
// **真随机**抽取（ChooseTargets 是按位置升序取前 N，属排序不是随机，不可用），
// 且排除主目标本身（原文「主目标外」）、死亡单位与敌方；「全体己方」= 存活己方。
// 数量按原文每目标 1 个（reB06CorimCleanse* 的第二组捕获），不擅自改分布。

var (
	reB06CorimCleanseMainOnly = regexp.MustCompile("为主目标清除\\s*([0-9]+)\\s*个减益状态")
	reB06CorimCleanseMainRand = regexp.MustCompile("为主目标及主目标外随机\\s*([0-9]+)\\s*个目标清除\\s*([0-9]+)\\s*个减益状态")
	reB06CorimCleanseAll      = regexp.MustCompile("为全体己方目标清除\\s*([0-9]+)\\s*个减益状态")
)

// b06CorimCleanseSkills 适用本条的技能（可琳姆 S3 专武族）。
var b06CorimCleanseSkills = map[int32]bool{
	15012911: true, 15012912: true, 15012913: true, 15012914: true,
}

// b06CorimCleanseSpec 解析该技能该等级的「清除减益」结构：
//
//	mainOnly=true  ⇒ 只有主目标；否则 extra = 主目标外随机目标数（可 0）；
//	allAllies=true ⇒ 全体己方；count = 每目标清除数量。
func b06CorimCleanseSpec(overviewID, level int32) (mainOnly bool, extra int, allAllies bool, count int, ok bool) {
	if !b06CorimCleanseSkills[overviewID] {
		return false, 0, false, 0, false
	}
	if level <= 0 {
		level = 1
	}
	for _, text := range t12SkillTexts(overviewID, level) {
		if m := reB06CorimCleanseMainRand.FindStringSubmatch(text); m != nil {
			n, err1 := strconv.Atoi(m[1])
			c, err2 := strconv.Atoi(m[2])
			if err1 != nil || err2 != nil || n <= 0 || c <= 0 {
				return false, 0, false, 0, false
			}
			return false, n, false, c, true
		}
		if m := reB06CorimCleanseMainOnly.FindStringSubmatch(text); m != nil {
			c, err := strconv.Atoi(m[1])
			if err != nil || c <= 0 {
				return false, 0, false, 0, false
			}
			return true, 0, false, c, true
		}
		if m := reB06CorimCleanseAll.FindStringSubmatch(text); m != nil {
			c, err := strconv.Atoi(m[1])
			if err != nil || c <= 0 {
				return false, 0, false, 0, false
			}
			return false, 0, true, c, true
		}
	}
	return false, 0, false, 0, false
}

// b06RandomPickLocked 经 battle RNG 无放回抽取 n 个（n <= 0 或池空返回 nil）。
func (e *CombatEngine) b06RandomPickLocked(pool []*CombatFighter, n int) []*CombatFighter {
	if n <= 0 || len(pool) == 0 {
		return nil
	}
	return e.chooseRandomFightersLocked(pool, int32(n), "b06:corim-cleanse:pick", "b06:corim-cleanse")
}

// heroBatch06CorimCleanseTargetsLocked 计算本条技能本次施放的净化收件人（调用方持 e.mu）。
// main 取本次施放的目标（castTargets 首个存活者），缺失时退回施法者自身。
func (e *CombatEngine) heroBatch06CorimCleanseTargetsLocked(actor *CombatFighter, sk *CombatSkill, castTargets []*CombatFighter) ([]*CombatFighter, int, bool) {
	if e == nil || actor == nil || sk == nil {
		return nil, 0, false
	}
	mainOnly, extra, allAllies, count, ok := b06CorimCleanseSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return nil, 0, false
	}
	// 主目标 = 本次施放玩家选中的目标（engine_skill.go 每次施放入口写 e.curTargetPos），
	// 不是 buff 收件人列表的第一个——治疗类技能的收件人是「全体己方」，列表按位置排序，
	// 取首个会把 1 号位当成主目标。
	main := actor
	if f := e.teamForSideLocked(actor.Side)[e.curTargetPos]; f != nil && !f.IsDead {
		main = f
	} else {
		for _, t := range castTargets {
			if t != nil && !t.IsDead {
				main = t
				break
			}
		}
	}
	if allAllies {
		return b06LivingAllies(e, actor), count, true
	}
	out := []*CombatFighter{main}
	if mainOnly || extra <= 0 {
		return out, count, true
	}
	allies := b06LivingAllies(e, actor)
	pool := make([]*CombatFighter, 0, len(allies))
	for _, f := range allies {
		if f == nil || f.IsDead || f == main {
			continue
		}
		pool = append(pool, f)
	}
	return append(out, e.b06RandomPickLocked(pool, extra)...), count, true
}

// heroBatch06CorimPreCleanseLocked 在治疗/命中前执行可琳姆专武净化（「为主目标…清除 1 个减益状态后，为全体己方目标恢复…」），
// 并标记当前 live cast 已完成前净化，避免后续 applyActiveSkillBuffsLocked 重复净化。
func (e *CombatEngine) heroBatch06CorimPreCleanseLocked(actor *CombatFighter, sk *CombatSkill, castTargets []*CombatFighter) bool {
	if !e.heroBatch06CorimCleanseLocked(actor, sk, castTargets) {
		return false
	}
	if rt := e.skillFWLive; rt != nil && rt.currentResult != nil {
		b06CorimPreCleansedCast.Store(rt.currentResult, true)
	}
	return true
}

// heroBatch06CorimCleanseLocked 执行本条技能的净化（按原文收件人）。
// 返回 true 表示**本条技能由本函数接管**（调用方跳过通用 dispel 分支）。
func (e *CombatEngine) heroBatch06CorimCleanseLocked(actor *CombatFighter, sk *CombatSkill, castTargets []*CombatFighter) bool {
	if e == nil || actor == nil || sk == nil {
		return false
	}
	if rt := e.skillFWLive; rt != nil && rt.currentResult != nil {
		if _, already := b06CorimPreCleansedCast.LoadAndDelete(rt.currentResult); already {
			return true
		}
	}
	targets, count, ok := e.heroBatch06CorimCleanseTargetsLocked(actor, sk, castTargets)
	if !ok {
		return false
	}
	removed := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		removed += len(e.ExecuteDispelLocked(t, 2, count))
	}
	log.Printf("[Combat] b06 %d 清除减益 recipients=%d removed=%d count=%d", sk.OverviewID, len(targets), removed, count)
	return true
}

// ---------------------------------------------------------------------------
// ③ 杰西 S3（15006803/15006804）低血伤害分支
// ---------------------------------------------------------------------------
//
// 原文（I18n lvNDesc_15006803 / 15006804，逐级）：
//
//	「召唤白兔僚机一起攻击，对单体敌方目标造成 53% 攻击力+ 15.9% 自身最大生命值的伤害，
//	  贯穿目标 50%（L3+ 100%）防御力，但无法触发暴击；
//	  赋予全体己方目标〈防护罩〉状态，效果量相当于自身最大生命值的 10%（L3 12%）…
//	  自身生命值低于一半时，伤害加成值由 15.9% 自身最大生命值变为
//	  50.9% 自身已损失生命值，效果变为赋予自身〈防护罩〉状态…16%（L3 20%）…」
//
// 分支语义（逐字）：低血时生命项**被替换**（不是叠加）——「由 A 变为 B」，攻击力项不变。
//
// 段结构（t29 修正）：本技能每级给**两个** sum（低血分支 + 正常分支，逐行取证见下方 ⑤），
// 两套 SkillsSeg 逐位相同（0.1,0.1,14×0.05,0.1 共 17 段，各自 Σ=1.0）。config.ResolveSkill
// 会把**每个** sum 的段表 append 进 Rates（config/skill.go:1415-1436）⇒ SegSumRaw=2.0、34 段，
// 而协议每个 stage 只带一个 skillbranchid（Msg.proto COMBATSTAGEDATABAG）。
// 因此 t29 起不再用 1/SegSumRaw 把两套「归一掉」（那只是把总伤比值调回 1，双套段/双份事件仍在）：
// 由 ⑤ 在目标/段计算前按同一施放 HP 快照选中一套的 rates/sumid/branchid，本函数只把倍率
// 归一到**选中那一套**的段和（Σ=1.0 ⇒ mul=1.0）。选中失败（配表结构不符）时保持旧口径。
func heroBatch06JessieS3BasePower(actor *CombatFighter, sk *CombatSkill) (float64, float64, bool) {
	if actor == nil || sk == nil {
		return 0, 0, false
	}
	if sk.OverviewID != 15006803 && sk.OverviewID != 15006804 {
		return 0, 0, false
	}
	level := sk.SkillLevel
	if level <= 0 {
		level = 1
	}
	var atkPct, maxHPPct float64
	found := false
	for _, text := range t12SkillTexts(sk.OverviewID, level) {
		if m := reB06JessieS3Damage.FindStringSubmatch(text); m != nil {
			a, err1 := strconv.ParseFloat(m[1], 64)
			b, err2 := strconv.ParseFloat(m[2], 64)
			if err1 != nil || err2 != nil || a <= 0 || b <= 0 {
				return 0, 0, false
			}
			atkPct, maxHPPct, found = a/100.0, b/100.0, true
		}
	}
	if !found {
		return 0, 0, false
	}
	atk := float64(actor.EffectiveAtk())
	maxHP := float64(actor.EffectiveMaxHP())
	base := atk * atkPct
	if heroBatch06JessieLowHP(actor) {
		lost := maxHP - float64(actor.HP)
		if lost < 0 {
			lost = 0
		}
		ratio, ok := heroBatch06JessieS3LowHPPct(sk.OverviewID, level)
		if !ok {
			return 0, 0, false // 低血句缺失/多值 ⇒ fail-open 保旧倍率链，不臆造
		}
		base += lost * ratio
	} else {
		base += maxHP * maxHPPct
	}
	mul := 1.0
	if sel, ok := heroBatch06JessieS3BranchForCast(actor, sk); ok {
		sum := 0.0
		for _, r := range sel.Rates {
			sum += r
		}
		if sum > 0 {
			mul = 1.0 / sum
		}
	} else if sk.SegSumRaw > 0 {
		mul = 1.0 / sk.SegSumRaw
	}
	if base < 0 {
		base = 0
	}
	return base, mul, true
}

var (
	reB06JessieS3Damage = regexp.MustCompile("对单体敌方目标造成\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力\\s*\\+\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*自身最大生命值")
	reB06JessieS3LowHP  = regexp.MustCompile("伤害加成值由\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*自身最大生命值变为\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*自身已损失生命值")
)

// heroBatch06JessieS3LowHPPct 取低血分支替换后的「已损失生命值」比值（50.9% ⇒ 0.509）。
func heroBatch06JessieS3LowHPPct(overviewID, level int32) (float64, bool) {
	if level <= 0 {
		level = 1
	}
	for _, text := range t12SkillTexts(overviewID, level) {
		m := reB06JessieS3LowHP.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		v, err := strconv.ParseFloat(m[2], 64)
		if err != nil || v <= 0 || v > 1000 {
			return 0, false
		}
		return v / 100.0, true
	}
	return 0, false
}

// ---------------------------------------------------------------------------
// ④ 修罗「修罗模式」退场：任意角色回合结束时若自身能量值为 0，则结束模式
// ---------------------------------------------------------------------------
//
// 原文（server 配表 15004603/04/07/08 与客户端 configs_lua 行内 lv1Desc 逐字一致）：
// 「「修罗模式」：进入「修罗模式」，技能效果获得提升。自身回合结束时，消耗 15 能量值；
//   任意角色回合结束时若自身能量值为 0，则结束「修罗模式」。」
//
// 需要三件事实，全部取自已证结构，不猜技能 ID、不清能量、不发资源：
//  1. 「哪些技能算模式形态」= SkilloverviewData.evolSkill 链（15004603→15004604 等），
//     即 b06ShuraForm 集合（既有实现，来自配表 evolSkill，不是硬编码猜测）；
//  2. 「原槽身份」= 变形前技能表快照（special_skills.go morphLocked 首次变形时记录），
//     退出时按槽位恢复，冷却**继承当前形态槽的冷却**（不重置、不返还资源）；
//  3. 「何时判」= 个体回合结束总线（任意角色回合结束都会走），且在 t35「自身回合结束
//     消耗 15 能量」之后求值（同一函数内顺序保证：CP 先扣 15，再判 0）。

// heroBatch06ShuraHoldsForm 只按技能表判定是否处于模式形态（不含状态 buff 兜底）。
func heroBatch06ShuraHoldsForm(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && b06ShuraForm[sk.OverviewID] {
			return true
		}
	}
	return false
}

// b06SnapshotSkills 复制技能表（结构体副本，避免与快照共享 CurrentCD）。
func b06SnapshotSkills(skills map[int32]*CombatSkill) map[int32]*CombatSkill {
	if len(skills) == 0 {
		return nil
	}
	out := make(map[int32]*CombatSkill, len(skills))
	for slot, sk := range skills {
		if sk == nil {
			continue
		}
		cp := *sk
		out[slot] = &cp
	}
	return out
}

// heroBatch06ShuraExitModeLocked 退出模式：恢复变形前技能表与基础 ShowID，冷却继承当前形态槽。
// 返回是否真的退出（未处于模式 / CP>0 / 无快照 一律 false）。
func (e *CombatEngine) heroBatch06ShuraExitModeLocked(holder *CombatFighter) bool {
	if e == nil || holder == nil || holder.IsDead {
		return false
	}
	if holder.CP > 0 || !heroBatch06ShuraHoldsForm(holder) {
		return false
	}
	if !e.revertFighterMorphToBaseLocked(holder) {
		return false
	}
	// 模式状态（隐形标记 50046310 与展示图标 50046320）若在身，随退出一并移除；不触碰能量与其他 buff。
	e.removeFighterBuffsLocked(holder, "shura_mode_exit", func(b *CombatBuff) bool {
		return b.StateID == t225StAshura || b.StateID == b06ShuraModeIconState
	})
	log.Printf("[Combat] b06 修罗模式退出 side=%s pos=%d cp=%d showID=%d slots=%v", holder.Side, holder.Position, holder.CP, holder.ShowID, skillSlotsOf(holder.Skills))
	return true
}

const b06ShuraExitOverviewID int32 = 15004609 // 三天刃修罗_解除变身（skillType=2, 11004690 / 13004690 / atk_7）

// heroBatch06ShuraModeExitSweepLocked 在任意角色回合结束时扫描双方持有者（原文「任意角色」）。
// 若在回合边界（AdvanceTimeline -> onActorTurnEndLocked，如修罗自身回合末耗能归零）触发退出，
// 登记 6016.Patchlist 补丁，禁止静默切回技能表与 ShowID 而不通知客户端。
func (e *CombatEngine) heroBatch06ShuraModeExitSweepLocked() int {
	if e == nil {
		return 0
	}
	n := 0
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead {
				continue
			}
			if e.heroBatch06ShuraExitModeLocked(f) {
				e.recordTransformPatchLocked(f)
				n++
			}
		}
	}
	return n
}

// heroBatch06ShuraModeExitStagesForPushLocked 在 6018 行动段结算结束且无待消费追加回合、战斗未终结时，
// 检查是否有能量归零的修罗仍处于形态技能表；若退出成功，同步生成 15004609（SPSKILL=5）解除变身段，
// 驱动客户端 CombatActorBase:SetRoundSkillData -> ChangeFormSkill() 切回原姿态与原技能栏。
// B9：当 extraTurnQueue 非空时暂缓退出（由 turn_boundary_t35.go 在进入追加回合时同步跳过静默扫退），
// 待追加回合结束、extraTurnQueue 清空后由该回合 6018 正式下发 15004609 解除变身段；若在普通回合末
// 耗能归零触发 sweep，则由 heroBatch06ShuraModeExitSweepLocked 写入 6016.Patchlist，杜绝静默退变身。
// B21：未觉醒与觉醒修罗均固定使用 15004609 / 11004690（设备 Lua CombatActorBase.lua:515-520 仅白名单 15004609/15000909）。
// 若本次主技能本身正是进入修罗模式的 15004603/15004607，本回合内不立刻同包自退（兼容 BaseCP=0 夹具，
// 也避免同包既播变身又播变回）。
func (e *CombatEngine) heroBatch06ShuraModeExitStagesForPushLocked(res *SkillExecutionResult) []*pb.CombatStageDataBag {
	if e == nil || e.hasLiveExtraTurnLocked() {
		return nil
	}
	justEntered := res != nil && (res.SkillOvID == b06ShuraS3 || res.SkillOvID == 15004607)
	cfgMgr := config.GetConfigManager()
	var exitResolved *config.ResolvedSkill
	if cfgMgr != nil {
		exitResolved = cfgMgr.ResolveSkill(b06ShuraExitOverviewID, 1)
	}
	var out []*pb.CombatStageDataBag
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := team[pos]
			if f == nil || f.IsDead {
				continue
			}
			if justEntered && f.Side == res.ActorSide && f.Position == res.ActorPos {
				continue
			}
			if !e.heroBatch06ShuraExitModeLocked(f) {
				continue
			}
			if exitResolved == nil || exitResolved.SumID <= 0 || exitResolved.BranchID <= 0 {
				continue
			}
			out = append(out, &pb.CombatStageDataBag{
				Stageparam:    proto.Int32(5), // CONST.ROUNDSTAGE.SPSKILL
				Actside:       proto.String(string(f.Side)),
				Actpos:        proto.Int32(f.Position),
				Skillsumid:    proto.Int32(exitResolved.SumID),
				Skillbranchid: proto.Int32(exitResolved.BranchID),
				Skillovid:     proto.Int32(b06ShuraExitOverviewID),
				Targetlist:    []*pb.TargetUnitDataBag{},
				Deathlist:     []*pb.CombatDeathDataBag{},
				Alivelist:     []*pb.CombatUnitDataBag{},
				Battleid:      proto.Int32(e.BattleID),
				Waveindex:     proto.Int32(e.Wave),
				Supportparam:  proto.Int32(0),
				Supportpt:     proto.Int32(e.supportPt),
				Actorcp:       proto.Int32(f.CP),
			})
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// ⑤ 杰西 S3（15006803/15006804）两套 sum 的 HP 互斥选择（t29）
// ---------------------------------------------------------------------------
//
// 取证（server/data/config，tools/query_config.py 逐行只读）：
//
//	15006803 level1=[11006835,11006830] level2=[11006836,11006831] level3=[11006837,11006832]
//	15006804 level1=[11006845,11006840] level2=[11006846,11006841] level3=[11006847,11006842]
//
//	SkillsumData：1100683x / 1100684x 八行逐行同形（skillType=1 / boxType=1 /
//	targetAmount=1 / targetOnly 同值），只有 floorBranch 指向的 branch 不同。
//	SkillbranchData（server 侧 4 字段）：
//	  13006835 note="3技能-低血量分支"，13006830 note="3技能"；
//	  13006845 note="觉醒3技能-低血量分支"，13006840 note="觉醒3技能"；
//	  L2/L3 的八行 note 为空（配表未填），但 id 布局与 L1 同构：
//	  正常族 13006830/31/32 与 13006840/41/42，低血族 13006835/36/37 与 13006845/46/47。
//	四行 Skills=[12006830,12006831]（Skinskills 同）、SkillsSeg 逐位相同
//	  = [0.1,0.1,14×0.05,0.1]（17 段，Σ=1.0）。
//
// 结论（已证）：每级的两个 sum 是**同一技能的两种血线分支**，不是顺序演出——两套的段率/
// 子技能/皮肤表逐字段相同，唯一差别是 floorBranch 与 note（L1 逐字写明「低血量分支」）。
// 原文（I18n lvNDesc_15006803/04）只给一份伤害量，且低血句是「由 A 变为 B」的替换。
// 因此一次施放只执行一套：由施放起手的 HP 快照（heroBatch06JessieLowHP）二选一。
//
// 实现纪律（对齐 t219 R1 / t253 R2-R3 / t229 / t284）：
//   - 只返回本次施放的只读选择，sk 槽位指针一个字段都不动（冷却/充能/行动权都在它上面）；
//   - 由 engine_skill.go 覆写本次施放的 locals rates 与 res 的 SkillSumID/SkillBranchID，
//     三者在**选目标池之前**定下（协议每个 stage 只有一个 sumid/branchid）；
//   - 选中套的段和必须 ≈1.0（结构断言），不成立即 fail-open 回旧链，不猜数值。
//
// 未证：L2/L3 的 note 在配表里为空，「低血族 id 更大」是基于 L1 两处逐字 note 加两个技能
// 三级 id 布局同构的**推断**；若取到反证，只需改本函数的 lowIdx 判定。

// heroBatch06BranchChoice 是本次施放选中的一套（只读快照）。
type heroBatch06BranchChoice struct {
	Rates    []float64
	SumID    int32
	BranchID int32
	Low      bool
}

// heroBatch06JessieS3BranchForCast 按施放起手 HP 快照选中杰西 S3 的一套 sum/branch。
func heroBatch06JessieS3BranchForCast(actor *CombatFighter, sk *CombatSkill) (heroBatch06BranchChoice, bool) {
	var out heroBatch06BranchChoice
	if actor == nil || sk == nil {
		return out, false
	}
	if sk.OverviewID != 15006803 && sk.OverviewID != 15006804 {
		return out, false
	}
	level := sk.SkillLevel
	if level <= 0 {
		level = 1
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return out, false
	}
	ov, ok := mgr.GetSkillOverview(sk.OverviewID)
	if !ok || ov == nil {
		return out, false
	}
	sumIDs := ov.Level(level)
	if len(sumIDs) == 0 || len(sumIDs) > 2 {
		return out, false // 本技能每级恒 1-2 套；出现第三套说明配表漂移，交回旧链
	}
	type b06Cand struct {
		sumID    int32
		branchID int32
		rates    []float64
		note     string
	}
	cands := make([]b06Cand, 0, len(sumIDs))
	for _, sumID := range sumIDs {
		sum, ok := mgr.GetSkillSum(sumID)
		if !ok || sum == nil {
			return out, false
		}
		br, ok := mgr.GetSkillBranch(sum.FloorBranch)
		if !ok || br == nil || len(br.SkillsSeg) == 0 {
			return out, false
		}
		cands = append(cands, b06Cand{sumID: sumID, branchID: sum.FloorBranch, rates: br.SkillsSeg, note: br.Note})
	}
	lowHP := heroBatch06JessieLowHP(actor)
	pick := 0
	if len(cands) == 2 {
		lowIdx := -1
		for i, c := range cands {
			if strings.Contains(c.note, "低血量") {
				if lowIdx >= 0 {
					return out, false // 两套都自称低血分支：语义不明，交回旧链
				}
				lowIdx = i
			}
		}
		if lowIdx < 0 {
			// 配表 note 未填（L2/L3）：按 id 布局认定 floorBranch 更大的一套为低血分支（推断，见未证）。
			lowIdx = 0
			for i := 1; i < len(cands); i++ {
				if cands[i].branchID > cands[lowIdx].branchID {
					lowIdx = i
				}
			}
		}
		pick = 0
		if lowHP {
			pick = lowIdx
		} else if lowIdx == 0 {
			pick = 1
		}
	}
	chosen := cands[pick]
	sum := 0.0
	for _, r := range chosen.rates {
		sum += r
	}
	if sum <= 0 || math.Abs(sum-1.0) > 0.01 {
		return out, false // 结构断言：单套段率 Σ=1（配表实测 17 段求和 1.0）
	}
	out.Rates = append([]float64(nil), chosen.rates...)
	out.SumID = chosen.sumID
	out.BranchID = chosen.branchID
	out.Low = lowHP
	return out, true
}

// ---------------------------------------------------------------------------
// ⑥ 可琳姆族受伤减轻「1 次」= 次数型消费（t29）
// ---------------------------------------------------------------------------
//
// 原文（I18n lvNDesc_15012903/04/11-14）：「…赋予血量最少的友方目标〈受伤减轻〉状态 1 次」。
// 状态真源：BuffstateData 40502124（bsInfluence=20001 / buffItemShow=50999511 /
// bsAddEffect=7000105）→ ItemshowData_Xls_1 50999511 name=受伤减轻
// description="受到伤害降低20%"（type=18）。数值真源就是这句 20%，不是任何回合数字。
//
// 为什么「1 次」不能当回合数：BuffstateData 全表 10 列没有次数/回合列，
// ItemshowData_Xls_1 也没有；旧实现给这个 Desc2 条目摊到的 Duration=2 来自通用
// 「持续 N 回合」的位置摊派，原文没有任何回合数支撑。这里把「1 次」落成**次数**：
// CombatBuff.Uses=1，由 t98 减伤消费点在第一次命中后扣掉
// （buff_query.go consumeDamageReductionChargeLocked），扣到 0 即移除该状态实例。
// Duration 同取 1（与「1 次」同值的最小数，不臆造回合数），既有回合 tick 仍照常递减。
//
// 未证（保持未知）：
//   - 「受到伤害」是否包含 DOT 逐跳：DOT 减伤点（buff_tick.go:387/790）仍生效但不消费次数；
//   - 多段命中是否算「多次」：按本引擎「每命中一次」事件契约，一次施放对同一目标只算一次命中，
//     因此只消费 1 次（与既有受击扣能同口径）。

// b06CountedStateSkills 适用「N 次」次数语义的组06 技能（其余技能一律不动）。
var b06CountedStateSkills = map[int32]bool{
	15012903: true,
	15012904: true,
	15012911: true,
	15012912: true,
	15012913: true,
	15012914: true,
}

// reB06Times 只认「受伤减轻〉状态 N 次」（同句内，个位次数）。
var reB06Times = regexp.MustCompile("受伤减轻〉?状态\\s*([0-9]+)\\s*次")

// heroBatch06ApplyCountSemantics 在 ActiveBuffSpecsForSkill 尾部把「N 次」写回受伤减轻 spec。
func heroBatch06ApplyCountSemantics(overviewID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 || !b06CountedStateSkills[overviewID] {
		return specs
	}
	n := int32(0)
	for _, text := range t12SkillTexts(overviewID, level) {
		if m := reB06Times.FindStringSubmatch(text); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 9 {
				n = int32(v)
			}
		}
	}
	if n <= 0 {
		return specs // 原文没有次数 ⇒ 保持原值，不猜
	}
	for i := range specs {
		if specs[i].ItemShowID != buffItemShowDamageReduction {
			continue
		}
		specs[i].Uses = n
		specs[i].Duration = 1
	}
	return specs
}

// heroBatch06CorimRecipients 受伤减轻只挂「血量最少的友方目标」（原文逐字，
// 15012903/04/11-14 同句）。同一技能的其他 Desc2 条目（防护罩/免疫）仍走通用
// recipients —— 它们原文写的是「全体己方」「1 名己方」，不能一起收窄。
// 生命比例口径复用 f8sLowestHPRatioAllyLocked（HP/MaxHP，含施法者本人）。
func heroBatch06CorimRecipients(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil || !b06CountedStateSkills[sk.OverviewID] {
		return nil, false
	}
	if sp.ItemShowID != buffItemShowDamageReduction {
		return nil, false
	}
	low := e.f8sLowestHPRatioAllyLocked(actor)
	if low == nil || low.IsDead {
		return nil, false
	}
	return []*CombatFighter{low}, true
}

// ---------------------------------------------------------------------------
// ⑦ 杰西 S3「无法触发暴击」= 本次施放禁暴击（t29）
// ---------------------------------------------------------------------------
//
// 原文（I18n lvNDesc_15006803 / 15006804 各级同句）：「…贯穿目标 50%（L3+ 100%）防御力，
// 但无法触发暴击」。真实消费点：engine_skill.go 暴击掷骰门（与 t103 的
// CombatFighter.CritForbidden 同一道门）。
//
// 与 t103 同口径：禁暴击 = **不掷骰**，不是把暴击率算成 0（否则白消耗随机序列；
// 攻击力侧的转换另由 CritConvAtkPctMilli 承担，两者不可互替）。
// 只认这两个技能 ID + 当级原文命中，不改其他任何技能的暴击行为。
func heroBatch06CastForbidsCrit(sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	if sk.OverviewID != 15006803 && sk.OverviewID != 15006804 {
		return false
	}
	level := sk.SkillLevel
	if level <= 0 {
		level = 1
	}
	for _, text := range t12SkillTexts(sk.OverviewID, level) {
		if strings.Contains(text, "无法触发暴击") {
			return true
		}
	}
	return false
}
