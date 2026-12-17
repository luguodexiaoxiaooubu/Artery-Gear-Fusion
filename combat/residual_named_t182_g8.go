package combat

import (
	"fmt"
	"log"
	"regexp"
	"strconv"

	"server/config"
)

// t182 G8：15980201（讨伐章鱼 atk5「深渊震荡」）——「如目标身上有 3 个以上增益状态，则触发『冥海怒涛』」。
//
// t216 原证（REPORT_T216 §3）：
//   - 原句：「裂缝章鱼从亚空间伸出触手，对单体敌方目标造成伤害，如目标身上有 3 个以上增益状态，则触发『冥海怒涛』。」
//   - 「冥海怒涛」不是 inline，而是同 kit 的 atk4：`skillName` 精确等于该名的 overview 行共 25 条，
//     `15980201` 所在 base 讨伐章鱼 kit（15980201 atk5 / 15980202 atk6 / **15980203 atk4** / 15980204 被动）里唯一的一条就是 15980203；
//     有 owner 的红章鱼 20815016 kit 里对应 3 技能是 15981631（同名）。
//   - 15980203 载荷：全体敌方（boxType=1, targetAmount=-1）、解除目标存在的**全部**增益状态、
//     造成〈技能干扰〉状态持续 1 回合（lv1Desc2=50999611 → BuffstateData 50000231/50000232，bsInfluence=5103）；
//     **伤害倍率原缺**（无百分比；SkillsSeg=0.05×20 只是跳字切分）。
//
// 口径（captain 明示）：阈值「3 个以上」= **>= 3**（普通语义 + t216 §4 自身写法），不得扩成 unknown；
// 名字→id 只用「SkillIDsByName ∩ 施放者实际持有」的唯一交集（复用 78 API），不按 prefix 猜；
// 倍率原缺只 guard 数值子句，不阻塞已明的触发/状态载荷。

var (
	// reT182G8BuffThreshold 「如目标身上有 N 个以上增益状态」
	reT182G8BuffThreshold = regexp.MustCompile(`如目标身上有\s*([0-9一二两三四五六七八九十]+)\s*个以上增益状态`)
	// reT182G8TriggerName 「则触发『冥海怒涛』」
	reT182G8TriggerName = regexp.MustCompile(`则触发\s*[「『]?([^」』。，]{2,16})`)
	// reT182G8DispelAllBuffs 载荷原文「解除目标存在的全部增益状态」（基座 15980203 lv1Desc 逐字）
	reT182G8DispelAllBuffs = regexp.MustCompile(`解除[^。]*全部[^。]*增益状态`)
)

// t182BuffCountLocked 目标身上的「增益状态」个数：BuffstateData.bsType == 1（buff 族；〈免疫〉等同族）。
// 不按 Duration 过滤：永久增益同样是增益，原文只说「增益状态」。
func t182BuffCountLocked(f *CombatFighter) int {
	if f == nil || len(f.Buffs) == 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
			n++
		}
	}
	return n
}

// t182G8Diag 只供测试/诊断。
var t182G8Diag struct {
	ThresholdMatched bool
	ConditionHit     bool
	PayloadResolved  bool
}

// T182G8DiagForTest 只供测试读取。
func T182G8DiagForTest() (thresholdMatched, conditionHit, payloadResolved bool) {
	return t182G8Diag.ThresholdMatched, t182G8Diag.ConditionHit, t182G8Diag.PayloadResolved
}

// t182G8AfterCastLocked 15980201 的唯一消费者（常规施放域）。
// 命中任一目标身上增益数 >= N 时，追放同 kit 的「冥海怒涛」并按其原文施加：全体伤害段 + 解除全部增益 + 〈技能干扰〉1 回合。
func (e *CombatEngine) t182G8AfterCastLocked(actor *CombatFighter, cast *CombatSkill, targets []*CombatFighter) bool {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || cast == nil {
		return false
	}
	m, ok := t12Match(cast.OverviewID, cast.SkillLevel, reT182G8BuffThreshold)
	if !ok {
		return false
	}
	n := t182G7Count(m[1])
	if n <= 0 {
		return false
	}
	nameM, okN := t12Match(cast.OverviewID, cast.SkillLevel, reT182G8TriggerName)
	if !okN {
		log.Printf("[T182G8] %d 阈值已解析但载荷名缺失 ⇒ 不触发", cast.OverviewID)
		return false
	}
	name := nameM[1]
	t182G8Diag.ThresholdMatched = true
	t182G8Diag.ConditionHit = false
	t182G8Diag.PayloadResolved = false

	// 条件：本次实际命中目标里，有任一目标增益数 >= N（「3 个以上」= >=3，按 t216 §4 口径）。
	hit := false
	for _, tgt := range targets {
		if tgt == nil || tgt.IsDead || tgt.Side == actor.Side {
			continue
		}
		if t182BuffCountLocked(tgt) >= n {
			hit = true
			break
		}
	}
	if !hit {
		log.Printf("[T182G8] %d 目标增益数均 < %d ⇒ 不触发「%s」", cast.OverviewID, n, name)
		return false
	}
	t182G8Diag.ConditionHit = true

	// 名字→id：只用 SkillIDsByName ∩ 施放者实际持有 的唯一交集（复用 78 API），不按 prefix 猜。
	piece, okP := t182G4HeldSkillForClause(actor, name)
	if !okP {
		log.Printf("[T182G8] %d「%s」在持有者技能表内无唯一命中 ⇒ fail-closed（不按前缀猜、不新造 id）", cast.OverviewID, name)
		return false
	}
	t182G8Diag.PayloadResolved = true

	// 伤害预算（t247 口径，替代 t230 的「用配置倍率」）：
	// 原证复核结果——载荷自己的原文、overview/sum/branch/show 原始字段都**没有**伤害倍率：
	//   15981631 overview 只有 skillPos=3 / targetNum=2 / isCharge=1；Skillsum 11981631 的
	//   stParam 只有两个召唤参数（20416033→PosIndex1、20416034→PosIndex2），无 rate 字段；
	//   Skillbranch/Skillshow 无该 id 行。Go 侧的 2.2 只是 SkillDamageMultiplier 对 skillPos=3
	//   的**槽位缺省**（SlotBaseRate 表），不是原配表数值 ⇒ 不得当「恢复原数」。
	// 因此新未知 damageBudget：fail-closed 不派伤害段，且不再回落成 min 1 / 100% / 2.2。
	// AOE 目标范围、状态载荷、解除增益三条已明条款保持不变（用 foes 单独给）。
	segs, budgetNote := e.t247G8DamageBudgetLocked(actor, piece)
	// 召唤（t254 修 t248 §1）：变体 15981631 的**载荷自身** Skillsum 11981631（skillType=6）
	// stParam 明确给出两条召唤：{SummonID=20416033,PosIndex=1,Replace=0} /
	// {SummonID=20416034,PosIndex=2,Replace=0}。skillType=6 的既有唯一 consumer 就是
	// special_skills.go 的 summonLocked（经 runSpecialSkillLocked case SkillTypeSummon）。
	// 「触发即施放该载荷」是 t182/t230 一贯读法 ⇒ 触发链必须消费这条**已明、无需任何数值假设**的效果；
	// 伤害量 unknown 不得把召唤一起吞掉（t248 §1）。Replace=0 ⇒ 只填空位，落位被占则跳过（原语义）。
	summoned := e.t247G8SummonPayloadLocked(actor, piece, cast)
	foes := e.t182AliveFoes(actor)
	// 状态载荷：走既有 Desc2 施加管线（〈技能干扰〉1 回合），不另写一套。
	applied := e.applyActiveSkillBuffsLocked(actor, piece, foes)
	// t230（修 t183 F6）：「解除目标存在的全部增益状态」是**原文子句**，不是 Desc2 载荷。
	// 上一版只做 Desc2 状态 + 伤害段，实测（真实 held + 目标 3 个增益）一个增益都没被解除。
	// 这里补执行：只读**载荷自己**的原文，命中则走既有 ExecuteDispelLocked（1=解除强化，
	// Count=0 为全部）。不跨变体取名索引里其它同名行的句子（基座 15980203 有这条，
	// 红章鱼变体 15981631 的原文只有「技能干扰 1 回合 + 不可恢复」）。
	dispelled := e.t182G8DispelAllBuffsLocked(actor, piece, foes)
	log.Printf("[T182G8] %d 触发「%s」id=%d 段=%d 状态=%d 驱散=%d 召唤=%d（%s）",
		cast.OverviewID, name, piece.OverviewID, segs, applied, dispelled, summoned, budgetNote)
	return segs > 0 || applied > 0 || dispelled > 0 || summoned > 0
}

// t247G8DamageBudgetLocked G8 追加伤害预算的唯一出口（t247 修复 t184 F1/F2 的伪造倍率问题）。
//
// 口径：**文本倍率 unknown + 原配表无倍率字段 ⇒ damageBudget = 新未知**，直接 fail-closed，
// 不派伤害段，也不再回落成 min 1 / 默认 100% / 槽位缺省 2.2。任何「按配置倍率结算」的写法都
// 等于用 Go 槽位表缺省冒充原参数，已被 t247 撤掉。
// 将来若从原 Lua/query 证出该载荷的伤害倍率，只需在 t247G8OriginalRate 里登记真值并放行派段。
func (e *CombatEngine) t247G8DamageBudgetLocked(actor *CombatFighter, piece *CombatSkill) (int, string) {
	if e == nil || actor == nil || piece == nil || actor.IsDead {
		return 0, "damageBudget=unknown（无载荷）"
	}
	if rate, ok := t247G8OriginalRate(piece); ok && rate > 0 {
		// 有原证倍率：**把真值真正传进派段**（t254 修 t248 §3：旧写法丢弃 rate，即使登记真值也会
		// 退回 t182G4DispatchChase 内部的槽位 2.2 与下限 1）。
		note := "原证倍率=" + t247FormatRate(rate)
		// 诊断位记录引擎**实际使用**的倍率：这里确有原证参数并真的派段 ⇒ Rate=rate、Authored=true。
		t16G8LastRate = t16RateProvenance{Rate: rate, Authored: true, Detail: note}
		return e.t247G8DispatchWithRateLocked(actor, piece, rate), note
	}
	log.Printf("[T182G8] 载荷 %d 文本倍率缺且原配表无倍率字段 ⇒ damageBudget=unknown，不派伤害段（不回落 min1/100%%/槽位 2.2；AOE/状态/驱散保持）", piece.OverviewID)
	note := "文本倍率缺：damageBudget=unknown（无原证参数，不派伤害段）"
	// 诊断位如实记录：没有派段 ⇒ 实际使用率是 0（不是槽位基准 2.2，也不是 min 1）。
	t16G8LastRate = t16RateProvenance{Rate: 0, Authored: false, Detail: note}
	return 0, note
}

// t247G8DispatchWithRateLocked 按**外部给定的 rate** 派 ADDITION 段（t254 新增）。
// 与 t182G4DispatchChase 的差别只有两点，正是 t248 §3 指出的两处回落：
//   - 倍率用形参 rate，不读 SkillDamageMultiplier（不回落槽位 2.2）；
//   - 不做 `if dmg < 1 { dmg = 1 }` 的保底（不回落 min 1；预算不足就是不足）。
//
// 段身份/落点/结算语义与既有追加段一致（Stageparam=4 + 载荷 sum/branch/ov）。
func (e *CombatEngine) t247G8DispatchWithRateLocked(actor *CombatFighter, piece *CombatSkill, rate float64) int {
	if e == nil || actor == nil || piece == nil || actor.IsDead || rate <= 0 {
		return 0
	}
	atk := actor.EffectiveAtk()
	if float64(atk)*rate < 1 {
		// 预算不足 1 点 ⇒ 不派段、也不借 singleHitDamageLocked 内部的「至少 1」保底
		// （t248 §3 指出的 min 1 回落；这里在调用前就短路）。
		log.Printf("[T182G8] 载荷 %d 原证倍率 %.6f 下预算 <1（atk=%d）⇒ 不派段（不借用 min 1 保底）", piece.OverviewID, rate, atk)
		return 0
	}
	foes := e.t182AliveFoes(actor)
	batchKey := ""
	if len(foes) > 1 {
		batchKey = fmt.Sprintf("t247g8:%s:%d:%d:%d", actorKey(actor), piece.OverviewID, e.Round, len(e.t60Actions))
	}
	sent := 0
	for _, tgt := range foes {
		if tgt == nil || tgt.IsDead {
			continue
		}
		if _, ok := e.queueSingleHitActionLocked(singleHitActionSpec{
			Stageparam:    4,
			Actor:         actor,
			Target:        tgt,
			Skill:         piece,
			Atk:           atk,
			Rate:          rate,
			Kind:          oathAttackFollowup,
			NoMinOneClamp: true,
			BatchKey:      batchKey,
		}); ok {
			sent++
		}
	}
	return sent
}

// t247G8SummonPayloadLocked 消费载荷自己的 SummonSpecs（t254 修 t248 §1）。
// 只认载荷自身配表给出的召唤（id/落位/Replace 全在表里），不新造 id、不按 prefix 猜；
// 落位占用与 Replace=0 的跳过语义由既有 summonLocked 负责，这里不重复实现。
func (e *CombatEngine) t247G8SummonPayloadLocked(actor *CombatFighter, piece *CombatSkill, cast *CombatSkill) int {
	if e == nil || actor == nil || piece == nil || actor.IsDead || len(piece.SummonSpecs) == 0 {
		return 0
	}
	// 原文条件（I18nData_Xls_1.lua:27720 Skilloverview_lv1Desc_15981631）：
	// 「若使用该技能时无其它友军存在，则召唤两名部下」⇒ **只有施放者一侧没有其它存活友军时**才召唤。
	sideMap := e.Enemies
	if actor.Side == e.playerSide {
		sideMap = e.Players
	}
	allies := 0
	for _, u := range sideMap {
		if u != nil && !u.IsDead && u != actor {
			allies++
		}
	}
	if allies > 0 {
		log.Printf("[T182G8] 载荷 %d 触发时同侧仍有 %d 个其它友军 ⇒ 按原文「无其它友军存在」条件不召唤", piece.OverviewID, allies)
		return 0
	}
	before := e.t247G8SummonRoster()
	// summonLocked 需要 res 来回填段表现；触发域没有独立施放回包 ⇒ 给空 res（只影响表现字段）。
	if e.summonLocked(actor, piece, &SkillExecutionResult{}) {
		after := e.t247G8SummonRoster()
		return after - before
	}
	_ = cast
	return 0
}

// t247G8SummonRoster 当前场上单位总数（含召唤/占位），用于统计本次真正建成的召唤数。
func (e *CombatEngine) t247G8SummonRoster() int {
	if e == nil {
		return 0
	}
	n := 0
	for _, u := range e.Players {
		if u != nil {
			n++
		}
	}
	for _, u := range e.Enemies {
		if u != nil {
			n++
		}
	}
	return n
}

// t247FormatRate 只用于日志/预算说明的倍率格式化（保留 4 位，避免科学计数）。
func t247FormatRate(r float64) string {
	return strconv.FormatFloat(r, 'f', 4, 64)
}

// SetT247G8OriginalRateForTest 测试专用：登记某载荷的**原证**倍率（真值来自原配表时才允许登记）。
// 传 rate<=0 或空则清除。生产默认表为空 ⇒ 一律走 damageBudget=unknown 守卫。
func SetT247G8OriginalRateForTest(id int32, rate float64) {
	if t247G8RateRegistry == nil {
		t247G8RateRegistry = map[int32]float64{}
	}
	if rate <= 0 {
		delete(t247G8RateRegistry, id)
		return
	}
	t247G8RateRegistry[id] = rate
}

// t247G8RateRegistry 原证倍率登记表（生产为空）。键 = 载荷 overviewID。
var t247G8RateRegistry = map[int32]float64{}

// t247G8OriginalRate 原证倍率登记表。当前**空**：G8 三条载荷（15980203/15981631 …）
// 在原 overview/sum/branch/show 里都没有倍率字段（见 t247G8DamageBudgetLocked 注释）。
// 返回 (rate, true) 才允许派段；登记的真值会被真正传进派段（t254）。
func t247G8OriginalRate(piece *CombatSkill) (float64, bool) {
	if piece == nil {
		return 0, false
	}
	if r, ok := t247G8RateRegistry[piece.OverviewID]; ok && r > 0 {
		return r, true
	}
	// 无 case 的空 switch 已删除（t248 §3 的「死代码 + 未来陷阱」）：登记表为空即无原证。
	return 0, false
}

// t182G8DispelAllBuffsLocked 「解除目标存在的全部增益状态」的执行点。
//
// 取句来源：**载荷自身**原文（本次真实 held 的那条技能）。原文无概率子句 ⇒ 无条件执行
// （这不是「把未知概率当 100%」，而是原文没有这条子句）；数量「全部」⇒ Count=0。
// 载荷自身原文没有该子句就不做（fail-closed），并由调用方日志说明。
func (e *CombatEngine) t182G8DispelAllBuffsLocked(actor *CombatFighter, piece *CombatSkill, foes []*CombatFighter) int {
	if e == nil || piece == nil || len(foes) == 0 {
		return 0
	}
	if spec := t199DispelSpecForActor(actor, piece); spec.IsDispel {
		return 0 // held 变体自带驱散子句 ⇒ 既有管线已做，不重复解除
	}
	if !t182G8PayloadHasDispelAllBuffs(piece) {
		log.Printf("[T182G8] 载荷 %d 原文无「解除全部增益」子句 ⇒ 不驱散", piece.OverviewID)
		return 0
	}
	removedN := 0
	for _, foe := range foes {
		if foe == nil || foe.IsDead || foe.Side == actor.Side {
			continue
		}
		removedN += len(e.ExecuteDispelLocked(foe, 1, 0))
	}
	if removedN > 0 {
		log.Printf("[T182G8] 载荷 %d 解除全部增益 实清=%d", piece.OverviewID, removedN)
	}
	return removedN
}

// t182G8PayloadHasDispelAllBuffs 载荷自身原文里是否有「解除…全部增益状态」子句。
//
// 为什么不直接用 ParseDispelSpecFromDesc：它只认「解除强化 / 个强化状态 / 全部强化状态」等
// 既有短语表，而这条子句逐字是「解除目标存在的全部增益状态」——「解除…全部…增益」形态
// 不在表内，实测对该句返回 IsDispel=false（会静默不驱散）。因此用子句自己的原句形态。
func t182G8PayloadHasDispelAllBuffs(piece *CombatSkill) bool {
	if piece == nil {
		return false
	}
	for lv := int32(1); lv <= 6; lv++ {
		for _, txt := range t144ExactTexts(piece.OverviewID, lv) {
			if reT182G8DispelAllBuffs.MatchString(txt) {
				return true
			}
		}
	}
	return false
}
