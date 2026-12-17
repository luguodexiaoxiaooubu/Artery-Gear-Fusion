package combat

// t16(G6/H7)：原文「并有 N% 概率追加使用「<具名技能>」」的生产消费。
//
// 根因（t48 H7）：既有 named_active_t125.go 的 reT125Append(:61) 要求「追加使用「名」」带引号，
// 且只在 reT125UseAfter(:107) 分支内消费并要求 BelowPct>0||GaugePct>0(:131)，spec 无概率字段
// ⇒ 15100203/15100207/15107098/15107198/15102908 这些「并有 N% 概率追加使用…」全部零命中。
//
// 本文件只做三件事，且都在 t48 允许范围内：
//  1. 解析概率 + 具名技能名（引号可有可无，右侧以 。；，终止）；概率缺失 ⇒ 不接管（禁止当 100%）。
//  2. 名字→候选 ovID 用 skilltext.SkillNameIDs（I18n Skilloverview_skillName_<id> 反解，t48 §4.1），
//     再与**施法者当前 Skills** 取交集；恰好 1 个才落子，0 或 ≥2 ⇒ 记 unknown 日志并返回（禁止多义任选）。
//  3. 掷骰走既有 t60Roll，追加施放走既有 t35RunExtraLocked（与 t114/t35 同一通道，不新开执行器）。

import (
	"log"
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

var (
	// 既有措辞：「并有 N% 概率追加使用「名」」。
	t16AppendRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*概率追加使用\s*「?([^」。；，]{2,12})」?`)
	// t39：另一种**已证**措辞「攻击后有 N% 概率使用「名」进行 K 次追加攻击」。
	//
	// 原文出处：菲蒂（10000008）1 技能觉醒 15000804，I18n Skilloverview_lv1..lv6Desc_15000804
	// 逐级同句（work/device_lua_all/I18nData_Xls.lua:20781-20786，L1）：

	//	…攻击时若目标处于〈防护罩〉状态，则使本次攻击伤害额外提高 35%；
	//	攻击后有 35% 概率使用「疾影突袭」进行 1 次追加攻击，进行追加攻击时，不会再次触发追加攻击。
	//
	// 名字真源不是配表 skillName 列（该列是内部占位「小蜘蛛S1」），而是 I18n
	// Skilloverview_skillName_15000801 / _15000804 = 疾影突袭（t38 已证，key 后缀即 ovID）；
	// 因此这里**只解析原文**，名字→id 仍走 skilltext.SkillNameIDs ∩ 施放者当前技能槽唯一化，
	// 不写死任何技能 id。
	//
	// K 只接受 1：原文逐级都是「1 次」，其它值**不接管**（既不把"多次"当一次，也不自造循环）。
	t16AppendUseRe = regexp.MustCompile(`([0-9]+(?:\.[0-9]+)?)\s*%\s*概率使用\s*「([^」]{2,16})」\s*进行\s*([0-9]+)\s*次追加攻击`)
)

// t16AppendSpec 是原文解析结果：概率百分比 + 具名技能名。
type t16AppendSpec struct {
	ProbPct float64
	Name    string
}

func t16AppendSpecFor(ovID, level int32) (t16AppendSpec, bool) {
	if ovID <= 0 || level <= 0 {
		return t16AppendSpec{}, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return t16AppendSpec{}, false
	}
	ov, ok := mgr.GetSkillOverview(ovID)
	if !ok || ov == nil {
		return t16AppendSpec{}, false
	}
	if ov.MaxLevel > 0 && level > ov.MaxLevel {
		return t16AppendSpec{}, false
	}
	return t16AppendSpecFromDesc(stripSkillTextTags(ov.ActiveDescForExactParse(level)), ovID, level)
}

// t16AppendSpecFromDesc 只做原文解析（入参为已去色标文本）：概率 + 具名技能名。
// t39：两条措辞候选按「先既有、后新增」顺序尝试；两条都要求原文显式给出概率（缺失/越界不接管），
// 新增措辞还要求追加次数恰为 1（其它次数记 unknown 并拒绝，禁止冒充支持）。
func t16AppendSpecFromDesc(desc string, ovID, level int32) (t16AppendSpec, bool) {
	if desc == "" {
		return t16AppendSpec{}, false
	}
	m := t16AppendRe.FindStringSubmatch(desc)
	if m == nil {
		u := t16AppendUseRe.FindStringSubmatch(desc)
		if u == nil {
			return t16AppendSpec{}, false
		}
		k, err := strconv.Atoi(u[3])
		if err != nil || k != 1 {
			log.Printf("[Combat] t39 原文追加次数非 1，不接管 ov=%d lv=%d k=%q name=%q", ovID, level, u[3], u[2])
			return t16AppendSpec{}, false
		}
		m = []string{u[0], u[1], u[2]}
	}
	p, err := strconv.ParseFloat(m[1], 64)
	if err != nil || p <= 0 || p > 100 {
		return t16AppendSpec{}, false
	}
	name := strings.TrimSpace(m[2])
	if name == "" {
		return t16AppendSpec{}, false
	}
	return t16AppendSpec{ProbPct: p, Name: name}, true
}

// t16AppendSlot 用「名字候选 ∩ 施法者当前技能槽」唯一化；返回 0 表示不可唯一确定。
func t16AppendSlot(actor *CombatFighter, name string) (slot int32, ovID int32, ok bool) {
	ids := skilltext.SkillNameIDs(name)
	if len(ids) == 0 || actor == nil {
		return 0, 0, false
	}
	cand := make(map[int32]bool, len(ids))
	for _, id := range ids {
		cand[id] = true
	}
	var slots []int32
	var picked int32
	for _, s := range t114SortedSlots(actor) {
		sk := actor.Skills[s]
		if sk == nil || !cand[sk.OverviewID] {
			continue
		}
		slots = append(slots, s)
		picked = sk.OverviewID
	}
	if len(slots) != 1 {
		return 0, 0, false
	}
	return slots[0], picked, true
}

// t16RollForTest / t16AppendFired 是**同包测试注入与观测**（生产默认 nil，不影响行为）：
// t48 §5 要求「测试可注入种子」，本树没有全局 RNG 注入点，故只对本通道做可控掷骰与命中计数。
var (
	t16RollForTest    func(pct float64) bool
	t16AppendFired    int
	t16AppendUniquely int
)

// t16Roll 走生产 t60Roll；测试可注入。
func t16Roll(pct float64) bool {
	if t16RollForTest != nil {
		return t16RollForTest(pct)
	}
	// t60Roll 的入参是整数百分点；原文概率都是整数，四舍五入保序。
	return t60Roll(int32(pct + 0.5))
}

// t16AppendOnPostCastLocked 在常规施放收尾按原文概率追加使用具名技能。
func (e *CombatEngine) t16AppendOnPostCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || !t35IsAlive(actor) || sk == nil || res == nil {
		return
	}
	spec, ok := t16AppendSpecFor(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return
	}
	slot, ovID, unique := t16AppendSlot(actor, spec.Name)
	if !unique {
		log.Printf("[Combat] t16 追加目标不可唯一确定 skill=%d lv=%d name=%q（候选 %d 个，持有者交集非 1，保持 unknown）",
			sk.OverviewID, sk.SkillLevel, spec.Name, len(skilltext.SkillNameIDs(spec.Name)))
		return
	}
	tpos := t114MainTargetPos(res)
	if tpos == 0 {
		return
	}
	if appendSk := actor.Skills[slot]; appendSk == nil || appendSk.BoxType == 1 {
		living := e.t35FirstLivingEnemyLocked(actor)
		if living == nil {
			return
		}
		foePool := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
		if !t35IsAlive(foePool[tpos]) {
			tpos = living.Position
		}
	}
	t16AppendUniquely++ // 到达掷骰即计数（唯一化成功后才走到这里）
	if !e.rollT16PercentLocked(actor, spec.ProbPct, "t16:append:"+itoa32(sk.OverviewID), uint16(actor.Position)) {
		return
	}
	log.Printf("[Combat] t16 概率追加命中 skill=%d lv=%d prob=%.1f%% append=%d slot=%d",
		sk.OverviewID, sk.SkillLevel, spec.ProbPct, ovID, slot)
	t16AppendFired++
	e.t35RunExtraLocked(t35ExtraReq{actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: tpos,
		key: t35EventKey("t16append", actor.ID, sk.OverviewID)})
}
