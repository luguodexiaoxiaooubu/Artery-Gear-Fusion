package combat

// t182 G4 共用族（7 条）——原文逐字取自 I18n `Skilloverview_lv1Desc_*`（7 条 maxLevel 全 = 1，无逐级差异）：
//   ① 15004385「若使用 「万天」 攻击后敌方生命值最低的目标生命值仍高于50%，则追加使用 全体攻击对全体敌方目标造成伤害 。」（被动，skillPos=4）
//   ② 15100203「…并有 20% 概率追加使用猫球激光。」
//   ③ 15100207「…并有 15% 概率追加使用猫球激光。优先攻击攻击力最高的敌人。」
//   ④ 15102908「…并有 30% 概率追加使用「强力劈砍」。」
//   ⑤ 15107098「…并有 15% 概率追加使用猫球激光。」
//   ⑥ 15107198「…并有 15% 概率追加使用猫球激光。」
//   ⑦ 15103003「…并使随机1名可行动的己方目标 发动援助攻击 。」
//
// 三族各用既有管道，不新增第二份扣血、不新增随机源、不造行/不造 owner：
//   · 追加段 = t60 ADDITION 段（本仓唯一「追加一次攻击」段类型），扣血只在 t60 结算处；
//   · 具名技能解析 = t78 名索引（skilltext.SkillIDsByName，覆盖 skillName/actionName）∩ 持有者技能表**唯一**；
//   · 概率 = 既有 t50Roll（= t52Roll，与 t50 概率族同源，可注入）；
//   · 援助 = 既有 t125QueueAssistLocked（可行动标准：非死亡/非眩晕/无技能封锁/1 号位普攻可用）。

import (
	"fmt"
	"log"
	"regexp"
	"strings"
	"sync"

	"server/skilltext"
)

var (
	// 「并有 30% 概率追加使用「强力劈砍」。」——带引号写法
	reT182G4ProbChaseQuoted = regexp.MustCompile(`并有\s*([0-9]+)\s*%\s*概率追加使用\s*「([^」]{2,16})」`)
	// 「并有 20% 概率追加使用猫球激光。」——不带引号写法（名字以句读/空格收尾）
	reT182G4ProbChaseBare = regexp.MustCompile(`并有\s*([0-9]+)\s*%\s*概率追加使用\s*([^。，,「」\s]{2,16})`)
	// 「若使用 「万天」 攻击后敌方生命值最低的目标生命值仍高于50%，则追加使用 全体攻击对全体敌方目标造成伤害 。」
	reT182G4Manten = regexp.MustCompile(`若使用\s*「([^」]{2,16})」\s*攻击后敌方生命值最低的目标生命值仍高于\s*([0-9]+)\s*%\s*，\s*则追加使用\s*([^。]{2,16}?)\s*(?:对全体[敌地]方目标造成伤害)?\s*。`)
	// 「并使随机1名可行动的己方目标 发动援助攻击 。」
	reT182G4Assist = regexp.MustCompile(`使随机\s*([0-9]+)\s*名可行动的己方目标\s*发动援助攻击`)
)

// t182G4ProbChaseSkills ⑤条「并有 N% 概率追加使用 X」的施放技能本体（均为主动 atk1，targetNum=1）。
var t182G4ProbChaseSkills = map[int32]bool{
	15100203: true, 15100207: true, 15102908: true, 15107098: true, 15107198: true,
}

const (
	t182G4MantenChase int32 = 15004385
	t182G4AssistSkill int32 = 15103003
)

// t182G4HeldSkillByName 原文技能名 → 持有者**自己**技能表里的那一条。
// 名字来源为 t78 名索引（skillName + skillActionName 两列，归一化精确相等），
// 再用持有者技能表收窄；命中条数 != 1 一律 fail-closed（wire id 不唯一，不得猜）。
func t182G4HeldSkillByName(f *CombatFighter, name string) (*CombatSkill, bool) {
	name = strings.TrimSpace(name)
	if f == nil || name == "" {
		return nil, false
	}
	ids := skilltext.SkillIDsByName(name)
	if len(ids) == 0 {
		log.Printf("[T182G4] 名索引内无「%s」⇒ 不追加", name)
		return nil, false
	}
	var hit *CombatSkill
	n := 0
	for _, id := range ids {
		for _, sk := range f.Skills {
			if sk != nil && sk.OverviewID == id && sk.SkillLevel > 0 {
				hit = sk
				n++
			}
		}
	}
	if n != 1 {
		log.Printf("[T182G4] 「%s」在持有者技能表内命中 %d 条（要求唯一）⇒ 不追加", name, n)
		return nil, false
	}
	return hit, true
}

// t182G4HeldSkillByContainedName 名字不在索引里时的**伪技能载荷**路线：
// 原文点名「万天」，而配表里没有名为「万天」的技能行——它是 15004302 的技能名
// 「忍术\n「万天」」/ 动作名「忍术「万天」」里的**内嵌名**。按「名字被持有技能名包含」
// 反查，同样要求持有者技能表内唯一，否则 fail-closed（不猜、不造行）。
func t182G4HeldSkillByContainedName(f *CombatFighter, name string) (*CombatSkill, bool) {
	name = strings.TrimSpace(name)
	if f == nil || name == "" {
		return nil, false
	}
	var hit *CombatSkill
	n := 0
	for _, sk := range f.Skills {
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		nm, act, ok := skilltext.SkillNameByID(sk.OverviewID)
		if !ok {
			continue
		}
		if strings.Contains(nm, name) || strings.Contains(act, name) {
			hit = sk
			n++
		}
	}
	if n != 1 {
		log.Printf("[T182G4] 内嵌名「%s」在持有者技能表内命中 %d 条（要求唯一）⇒ fail-closed", name, n)
		return nil, false
	}
	return hit, true
}

// t182G4HeldSkillForClause 先按精确名索引，再退到内嵌名（两条路线都要求持有唯一）。
func t182G4HeldSkillForClause(f *CombatFighter, name string) (*CombatSkill, bool) {
	if sk, ok := t182G4HeldSkillByName(f, name); ok {
		return sk, true
	}
	return t182G4HeldSkillByContainedName(f, name)
}

// t182G4Diag 只供测试/诊断：最近一次 15004385 判定结果（不让「无段可派」被静默吞掉）。
var (
	t182G4DiagMu sync.Mutex
	t182G4Diag   struct {
		MantenCastMatched    bool
		MantenThresholdHit   bool
		MantenPayloadMissing bool
		// MantenPayloadSelfChain t216 §4：载荷=被动自带 Skillbranch（11004385→13004385→12004340）。
		MantenPayloadSelfChain bool
	}
)

// T182G4DiagForTest 只供测试读取诊断位。
func T182G4DiagForTest() (castMatched, thresholdHit, payloadMissing bool) {
	t182G4DiagMu.Lock()
	defer t182G4DiagMu.Unlock()
	return t182G4Diag.MantenCastMatched, t182G4Diag.MantenThresholdHit, t182G4Diag.MantenPayloadMissing
}

// reT182HighestAtkPriority 原文「优先攻击攻击力最高的敌人」——15100207 第 2 句的**目标挑选**子句。
var reT182HighestAtkPriority = regexp.MustCompile(`优先攻击攻击力最高的敌人`)

// t182SkillTargetsHighestAtkFoe 该技能原文是否点明「优先攻击攻击力最高的敌人」。
// 文案驱动，不硬编码技能 id：同词法的其它行自动获得同一口径。
func t182SkillTargetsHighestAtkFoe(sk *CombatSkill) bool {
	if sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
		return false
	}
	_, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT182HighestAtkPriority)
	return ok
}

// t182HighestAtkFoeLocked 共享 targetpicker 的唯一入口：敌中攻击力最高的存活者。
// 口径直接复用既有 t227HighestAtkFoeLocked（EffectiveAtk 比较、平手取站位最小），
// 不新造第二套「最高攻」判据。
func (e *CombatEngine) t182HighestAtkFoeLocked(holder *CombatFighter) *CombatFighter {
	if e == nil || holder == nil {
		return nil
	}
	return e.t227HighestAtkFoeLocked(holder)
}

// t182G4ParseProbChase 解析「并有 N% 概率追加使用 X」（带引号/不带引号两种写法）。
func t182G4ParseProbChase(ovID, level int32) (int32, string, bool) {
	if m, ok := t12Match(ovID, level, reT182G4ProbChaseQuoted); ok {
		return parseT12Int(m[1], 0), strings.TrimSpace(m[2]), true
	}
	if m, ok := t12Match(ovID, level, reT182G4ProbChaseBare); ok {
		return parseT12Int(m[1], 0), strings.TrimSpace(m[2]), true
	}
	return 0, "", false
}

// t182G4LivingOpponents 本次施放命中的目标里、仍存活且与 actor 异阵营的那些（保持原顺序）。
func t182G4LivingOpponents(actor *CombatFighter, targets []*CombatFighter) []*CombatFighter {
	out := make([]*CombatFighter, 0, len(targets))
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		out = append(out, t)
	}
	return out
}

// t182G4DispatchChase 派发一次具名追加：预算 = floor(EffectiveAtk × 该具名技能倍率)，下限 1；
// 段为 ADDITION(stageparam=4) 并带被追加技能自己的 sum/branch/ov（客户端取表需要）。
func (e *CombatEngine) t182G4DispatchChase(actor *CombatFighter, piece *CombatSkill, targets []*CombatFighter, allFoes bool) int {
	if e == nil || actor == nil || piece == nil || actor.IsDead {
		return 0
	}
	rate := SkillDamageMultiplier(piece)
	if rate <= 0 {
		rate = 1.0
	}
	list := targets
	if allFoes {
		list = e.t182AliveFoes(actor)
	}
	batchKey := ""
	if len(list) > 1 {
		batchKey = fmt.Sprintf("t182g4:%s:%d:%d:%d", actorKey(actor), piece.OverviewID, e.Round, len(e.t60Actions))
	}
	sent := 0
	for _, tgt := range list {
		if tgt == nil || tgt.IsDead {
			continue
		}
		if _, ok := e.queueSingleHitActionLocked(singleHitActionSpec{
			Stageparam: 4,
			Actor:      actor,
			Target:     tgt,
			Skill:      piece,
			Rate:       rate,
			Kind:       oathAttackFollowup,
			BatchKey:   batchKey,
		}); ok {
			sent++
		}
	}
	return sent
}

// t182G4AfterCastLocked G4 共用族的唯一消费者（常规施放域内调用；额外行动段不进入）。
func (e *CombatEngine) t182G4AfterCastLocked(actor *CombatFighter, cast *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) bool {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || e.t182G4Depth > 0 || cast == nil {
		return false
	}
	e.t182G4Depth++
	defer func() { e.t182G4Depth-- }()
	t182G4DiagMu.Lock()
	t182G4Diag.MantenCastMatched, t182G4Diag.MantenThresholdHit, t182G4Diag.MantenPayloadMissing = false, false, false
	t182G4Diag.MantenPayloadSelfChain = false
	t182G4DiagMu.Unlock()

	fired := false

	// ①②③④⑤⑥ 「并有 N% 概率追加使用 X」（施放技能本体即触发者）
	if t182G4ProbChaseSkills[cast.OverviewID] {
		prob, name, ok := t182G4ParseProbChase(cast.OverviewID, cast.SkillLevel)
		if !ok {
			log.Printf("[T182G4] %d lv=%d 追加原文解析失败 ⇒ 不追加", cast.OverviewID, cast.SkillLevel)
		} else if prob <= 0 {
			log.Printf("[T182G4] %d 追加概率=%d 非法 ⇒ 不追加", cast.OverviewID, prob)
		} else if prob < 100 && !e.rollT50PercentLocked(actor, prob, "t182g4:probchase:"+itoa32(cast.OverviewID), uint16(actor.Position)) {
			// 「有 N% 的概率」才掷骰；未命中就是没有这次追加，不降级成别的行为。
		} else if piece, ok := t182G4HeldSkillForClause(actor, name); ok {
			// 目标：原文带「优先攻击攻击力最高的敌人」时，追加段也锚到该目标（同一 targetpicker）；
			// 否则沿用本次施放命中的异阵营目标。
			chaseTargets := t182G4LivingOpponents(actor, targets)
			if t182SkillTargetsHighestAtkFoe(cast) {
				if best := e.t182HighestAtkFoeLocked(actor); best != nil {
					chaseTargets = []*CombatFighter{best}
				}
			}
			if n := e.t182G4DispatchChase(actor, piece, chaseTargets, false); n > 0 {
				log.Printf("[T182G4] %d 追加「%s」(ov=%d, prob=%d%%) 派发 %d 段", cast.OverviewID, name, piece.OverviewID, prob, n)
				fired = true
			}
		}
	}

	// ① 15004385 被动：使用「万天」攻击后，敌方生命值最低者仍**高于**阈值 ⇒ 追加「全体攻击」。
	if sk := t12SkillByOverview(actor, t182G4MantenChase); sk != nil {
		if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT182G4Manten); ok {
			castName := strings.TrimSpace(m[1])
			threshold := parseT12Int(m[2], 0)
			payload := strings.TrimSpace(m[3])
			if t182G4CastMatchesName(cast, castName) {
				t182G4DiagMu.Lock()
				t182G4Diag.MantenCastMatched = true
				t182G4DiagMu.Unlock()
				lowest, okLow := t182G4LowestHpFoe(e, actor)
				if okLow && t182G4AbovePct(lowest, threshold) {
					t182G4DiagMu.Lock()
					t182G4Diag.MantenThresholdHit = true
					t182G4DiagMu.Unlock()
					if piece, okP := t182G4HeldSkillForClause(actor, payload); okP {
						if n := e.t182G4DispatchChase(actor, piece, nil, true); n > 0 {
							log.Printf("[T182G4] 15004385 最低血目标仍高于 %d%% ⇒ 追加「%s」全体 %d 段", threshold, payload, n)
							fired = true
						}
					} else {
						// t216 §4 原证：「全体攻击」不是技能实体（5 片 overview/Skillsum/Skillshow 0 命中），
						// 但被动**自带的** Skillbranch 就是载荷：
						//   11004385(boxType=1, targetAmount=-1 全体敌方) → 13004385(note=风魔_atk4,
						//   Skills={12004340}, SkillsSeg=0.1×10) → show 12004340「影手里剑」。
						// ⇒ 不新造 id，直接用本次持有的 15004385 自身（sk）派全体追加段；
						//   倍率原文仍缺，只按该技能自身 resolved 倍率计算（不新造百分比）。
						n := e.t182G4DispatchChase(actor, sk, nil, true)
						if n > 0 {
							t182G4DiagMu.Lock()
							t182G4Diag.MantenPayloadSelfChain = true
							t182G4DiagMu.Unlock()
							log.Printf("[T182G4] 15004385 条件成立 ⇒ 用被动自带 branch(11004385→13004385→12004340) 派全体追加 %d 段（倍率原缺，未新造数字）", n)
							fired = true
						}
					}
				}
			}
		} else {
			log.Printf("[T182G4] 15004385 lv=%d 原文解析失败 ⇒ 不追加", sk.SkillLevel)
		}
	}

	// ⑦ 15103003「使随机1名可行动的己方目标发动援助攻击」——复用 t125 援助管道（不另造随机源）。
	if cast.OverviewID == t182G4AssistSkill {
		if m, ok := t12Match(cast.OverviewID, cast.SkillLevel, reT182G4Assist); ok {
			if n := parseT12Int(m[1], 0); n > 0 {
				// 援助是否真的入队由管道本身决定（可行动友方为空/被控/无普攻时不入队），
				// 因此以「入队前后段数差」为准，不无条件当作已触发。
				before := len(e.t60Actions)
				e.t125QueueAssistLocked(actor, cast, targets, res, t125Spec{
					OwnerOv: cast.OverviewID, Level: cast.SkillLevel, Kind: t125KindAssistTarget, AssistRandom: n,
				})
				if len(e.t60Actions) > before {
					fired = true
				} else {
					log.Printf("[T182G4] 15103003 无可行动友方 ⇒ 未产生援助段（原句随机 N=%d 名）", n)
				}
			}
		} else {
			log.Printf("[T182G4] 15103003 lv=%d 援助原文解析失败 ⇒ 不援助", cast.SkillLevel)
		}
	}

	return fired
}

// t182G4CastMatchesName 本次施放的技能是否就是原文点名的那个（用 t78 名索引反查 id 集合，再做交集）。
func t182G4CastMatchesName(cast *CombatSkill, name string) bool {
	if cast == nil || name == "" {
		return false
	}
	for _, id := range skilltext.SkillIDsByName(name) {
		if id == cast.OverviewID {
			return true
		}
	}
	// 索引里没有「万天」这种行名（它是 15004302 技能名「忍术『万天』」的内嵌名）
	// ⇒ 退到内嵌名比较；仍然只认「本次施放自己的名字里含该名字」这一条。
	if nm, act, ok := skilltext.SkillNameByID(cast.OverviewID); ok {
		if strings.Contains(nm, name) || strings.Contains(act, name) {
			return true
		}
	}
	return false
}

// t182G4LowestHpFoe 敌方存活单位里生命值**百分比**最低的那一个（并列取位次最小，保证确定性）。
func t182G4LowestHpFoe(e *CombatEngine, actor *CombatFighter) (*CombatFighter, bool) {
	if e == nil {
		return nil, false
	}
	var best *CombatFighter
	for _, f := range e.t182AliveFoes(actor) {
		if best == nil || t182G4HpPermille(f) < t182G4HpPermille(best) {
			best = f
		}
	}
	return best, best != nil
}

// t182G4HpPermille 生命值千分比（整数比较，避免浮点边界）。
func t182G4HpPermille(f *CombatFighter) int64 {
	if f == nil || f.MaxHP <= 0 {
		return 0
	}
	return int64(f.HP) * 1000 / int64(f.MaxHP)
}

// t182G4AbovePct 严格「高于」pct%（阈值不取等：原句为「高于50%」）。
func t182G4AbovePct(f *CombatFighter, pct int32) bool {
	if f == nil || f.MaxHP <= 0 || pct < 0 {
		return false
	}
	return int64(f.HP)*100 > int64(pct)*int64(f.MaxHP)
}

// （异阵营存活单位统一走 e.t182AliveFoes，不另立第二份取数口。）
