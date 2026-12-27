package combat

// t125：原文「跨技能具名改写」与「强化援助攻击对象」的生产消费。详见交付报告 NAMED_EFFECTS_LEDGER。

import (
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

type t125Kind int

const (
	t125KindNone t125Kind = iota
	t125KindAOEOverride
	t125KindConditional
	t125KindAssistTarget
)

type t125Spec struct {
	OwnerOv int32
	Level   int32
	Kind    t125Kind

	OverrideName   string
	RatePct        float64
	ForceAOE       bool
	NoAssist       bool
	CooldownRounds int32
	ResetName      string

	TriggerName string
	AppendName  string
	BelowPct    float64
	GaugePct    float64

	AssistRandom      int32
	AssistBest        int32
	HealPct           float64
	BestNeedsNoDebuff bool
}

type t125Pending struct {
	SkillID  int32
	RatePct  float64
	ForceAOE bool
	NoAssist bool
}

var (
	reT125AOE         = regexp.MustCompile(`「([^」]{2,16})」\s*变为对敌方全体造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
	reT125CD          = regexp.MustCompile(`每\s*([0-9]+)\s*回合可触发`)
	reT125Reset       = regexp.MustCompile(`重置\s*「([^」]{2,16})」\s*的冷却时间`)
	reT125NoAssist    = regexp.MustCompile(`不会触发援助攻击`)
	reT125UseAfter    = regexp.MustCompile(`使用\s*「([^」]{2,16})」\s*后`)
	reT125Append      = regexp.MustCompile(`追加使用\s*「([^」]{2,16})」`)
	reT125Below       = regexp.MustCompile(`低于最大生命值的\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reT125Gauge       = regexp.MustCompile(`推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reT125NamedDamage = regexp.MustCompile(`「([^」]{2,16})」\s*[：:][^。]*?造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力`)
	reT125AssistRand  = regexp.MustCompile(`使随机\s*([0-9]+)\s*名可行动的友军进行援助攻击`)
	reT125AssistHeal  = regexp.MustCompile(`在攻击前为该友军恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*其最大生命值`)
	reT125AssistBest  = regexp.MustCompile(`强化为使攻击力最高的\s*([0-9]+)\s*名可行动的友军进行援助攻击`)
	reT125NoDebuff    = regexp.MustCompile(`自身不处于减益状态时`)
	reT125Tag         = regexp.MustCompile(`<[^>]*>`)
	reT125MantenHeal  = regexp.MustCompile(`「万天」\s*[：:][^。]*?有\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*的概率造成\s*〈?不可恢复〉?\s*状态\s*[，,]?\s*持续\s*([0-9]+)\s*回合`)
)

func t125Strip(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\r", "")
	return reT125Tag.ReplaceAllString(s, "")
}

func t125ParseSpec(ovID, level int32, desc string) (t125Spec, bool) {
	if desc == "" {
		return t125Spec{}, false
	}
	s := t125Strip(desc)
	sp := t125Spec{OwnerOv: ovID, Level: level}

	if m := reT125AOE.FindStringSubmatch(s); m != nil {
		if rate, err := strconv.ParseFloat(m[2], 64); err == nil && rate > 0 && rate <= 1000 {
			sp.Kind = t125KindAOEOverride
			sp.OverrideName = m[1]
			sp.RatePct = rate
			sp.ForceAOE = true
			sp.NoAssist = reT125NoAssist.MatchString(s)
			if cm := reT125CD.FindStringSubmatch(s); cm != nil {
				if v, e2 := strconv.Atoi(cm[1]); e2 == nil && v > 0 {
					sp.CooldownRounds = int32(v)
				}
			}
			if rm := reT125Reset.FindStringSubmatch(s); rm != nil {
				sp.ResetName = rm[1]
			}
			return sp, true
		}
	}

	if um := reT125UseAfter.FindStringSubmatch(s); um != nil {
		if am := reT125Append.FindStringSubmatch(s); am != nil {
			sp.Kind = t125KindConditional
			sp.TriggerName = um[1]
			sp.AppendName = am[1]
			if bm := reT125Below.FindStringSubmatch(s); bm != nil {
				if v, err := strconv.ParseFloat(bm[1], 64); err == nil && v > 0 && v <= 100 {
					sp.BelowPct = v
				}
			}
			if gm := reT125Gauge.FindStringSubmatch(s); gm != nil {
				if v, err := strconv.ParseFloat(gm[1], 64); err == nil && v > 0 && v <= 100 {
					sp.GaugePct = v
				}
			}
			for _, nm := range reT125NamedDamage.FindAllStringSubmatch(s, -1) {
				if nm[1] != sp.AppendName {
					continue
				}
				if v, err := strconv.ParseFloat(nm[2], 64); err == nil && v > 0 && v <= 1000 {
					sp.RatePct = v
				}
				break
			}
			if sp.BelowPct > 0 || sp.GaugePct > 0 {
				return sp, true
			}
		}
	}

	if rm := reT125AssistRand.FindStringSubmatch(s); rm != nil {
		if n, err := strconv.Atoi(rm[1]); err == nil && n > 0 && n <= 9 {
			sp.Kind = t125KindAssistTarget
			sp.AssistRandom = int32(n)
			if hm := reT125AssistHeal.FindStringSubmatch(s); hm != nil {
				if v, e2 := strconv.ParseFloat(hm[1], 64); e2 == nil && v > 0 && v <= 100 {
					sp.HealPct = v
				}
			}
			if bm := reT125AssistBest.FindStringSubmatch(s); bm != nil {
				if m2, e3 := strconv.Atoi(bm[1]); e3 == nil && m2 > 0 && m2 <= 9 {
					sp.AssistBest = int32(m2)
					sp.BestNeedsNoDebuff = reT125NoDebuff.MatchString(s)
				}
			}
			return sp, true
		}
	}
	return t125Spec{}, false
}

var t125Cache sync.Map

func t125SpecOf(sk *CombatSkill) (t125Spec, bool) {
	if sk == nil || sk.OverviewID == 0 {
		return t125Spec{}, false
	}
	key := int64(sk.OverviewID)<<32 | int64(uint32(sk.SkillLevel))
	if v, hit := t125Cache.Load(key); hit {
		sp, _ := v.(t125Spec)
		return sp, sp.Kind != t125KindNone
	}
	sp := t125Spec{}
	if desc, ok := skilltext.DescFor(sk.OverviewID, sk.SkillLevel); ok {
		if parsed, ok2 := t125ParseSpec(sk.OverviewID, sk.SkillLevel, desc); ok2 {
			sp = parsed
		}
	}
	t125Cache.Store(key, sp)
	return sp, sp.Kind != t125KindNone
}

// T125ParseSpecForTest 只供测试。
func T125ParseSpecForTest(ovID, level int32, desc string) (float64, int, bool) {
	sp, ok := t125ParseSpec(ovID, level, desc)
	return sp.RatePct, int(sp.Kind), ok
}

func t125Holders(f *CombatFighter) []t125Spec {
	if f == nil || len(f.Skills) == 0 {
		return nil
	}
	out := make([]t125Spec, 0, 2)
	for _, slot := range sortedSkillSlots(f) {
		if sp, ok := t125SpecOf(f.Skills[slot]); ok {
			out = append(out, sp)
		}
	}
	return out
}

func t125NoteChar(ov *config.SkillOverviewConfig) string {
	if ov == nil {
		return ""
	}
	n := strings.TrimSpace(ov.Note)
	if n == "" {
		return ""
	}
	if i := strings.IndexByte(n, '_'); i > 0 {
		return n[:i]
	}
	return n
}

func t125IsExcludedVariant(note string) bool {
	return strings.Contains(note, "高难") || strings.Contains(note, "航点") || strings.Contains(note, "Hatk")
}

func t125SkillNameMatches(ov *config.SkillOverviewConfig, name string) bool {
	if ov == nil || name == "" {
		return false
	}
	norm := config.NormalizeSkillName(ov.SkillName)
	return norm == config.NormalizeSkillName(name) || strings.HasSuffix(norm, config.NormalizeSkillName("「"+name+"」"))
}

func t125SkillMatchesName(ownerOv, candID int32, name string) bool {
	mgr := config.GetConfigManager()
	if mgr == nil || ownerOv == 0 || candID == 0 || candID == ownerOv || name == "" {
		return false
	}
	ownerOvCfg, ok := mgr.GetSkillOverview(ownerOv)
	if !ok || ownerOvCfg == nil {
		return false
	}
	ownerChar := t125NoteChar(ownerOvCfg)
	if ownerChar == "" {
		return false
	}
	candOv, ok := mgr.GetSkillOverview(candID)
	if !ok || candOv == nil || candOv.IsPassive != 0 || t125NoteChar(candOv) != ownerChar || t125IsExcludedVariant(candOv.Note) {
		return false
	}
	return t125SkillNameMatches(candOv, name)
}

func t125ResolveNamedSkill(ownerOv int32, name string) (int32, string) {
	mgr := config.GetConfigManager()
	if mgr == nil || name == "" {
		return 0, ""
	}
	ownerChar := ""
	if ov, ok := mgr.GetSkillOverview(ownerOv); ok && ov != nil {
		ownerChar = t125NoteChar(ov)
		// 自身为被动挂载行但自带完整攻击段定义（如 15004302 忍术「万天」 level1..6=[11004320..25]）时，
		// 优先使用自身玩家技能行，避免落入周回/敌方同名行 15004382。
		if !t125IsExcludedVariant(ov.Note) && t125SkillNameMatches(ov, name) {
			if rs := mgr.ResolveSkill(ownerOv, 1); rs != nil && rs.BoxType == 1 && rs.SumID > 0 && len(rs.Rates) > 0 {
				return ownerOv, ov.Note
			}
		}
	}
	if ownerChar == "" {
		return 0, ""
	}
	ids := mgr.SkillIDsByExactName(name)
	if len(ids) == 0 {
		want := config.NormalizeSkillName("「" + name + "」")
		for _, id := range mgr.AllSkillOverviewIDs() {
			ov, ok := mgr.GetSkillOverview(id)
			if !ok || ov == nil {
				continue
			}
			if strings.HasSuffix(config.NormalizeSkillName(ov.SkillName), want) {
				ids = append(ids, id)
			}
		}
	}
	best := int32(0)
	bestNote := ""
	rejected := make([]int32, 0, 4)
	for _, id := range ids {
		ov, ok := mgr.GetSkillOverview(id)
		if !ok || ov == nil {
			continue
		}
		if id == ownerOv || ov.IsPassive != 0 || t125NoteChar(ov) != ownerChar {
			rejected = append(rejected, id)
			continue
		}
		note := ov.Note
		if t125IsExcludedVariant(note) {
			rejected = append(rejected, id)
			continue
		}
		if best == 0 || id < best {
			best, bestNote = id, note
		}
	}
	if best == 0 {
		return 0, ""
	}
	if len(rejected) > 0 {
		log.Printf("[T125] 具名解析 owner=%d name=%q 取 %d（note=%q）；排除 %v", ownerOv, name, best, bestNote, rejected)
	}
	return best, bestNote
}

// T125ResolveNamedSkillForTest 只供测试。
func T125ResolveNamedSkillForTest(ownerOv int32, name string) (int32, string) {
	return t125ResolveNamedSkill(ownerOv, name)
}

func t125Ready(f *CombatFighter, sp t125Spec, round int32) bool {
	if sp.CooldownRounds <= 0 {
		return true
	}
	if f.T125LastTriggerRound == 0 {
		return true
	}
	return round-f.T125LastTriggerRound >= sp.CooldownRounds
}

func (e *CombatEngine) t125CastOverrideLocked(actor *CombatFighter, sk *CombatSkill) (float64, bool, bool) {
	if actor == nil || sk == nil {
		return 0, false, false
	}
	p := actor.T125Pending
	if p.SkillID == 0 || p.SkillID != sk.OverviewID {
		return 0, false, false
	}
	actor.T125Pending = t125Pending{}
	log.Printf("[T125] 具名改写生效 battleId=%d side=%s pos=%d ov=%d rate=%.1f aoe=%v noAssist=%v",
		e.BattleID, actor.Side, actor.Position, sk.OverviewID, p.RatePct, p.ForceAOE, p.NoAssist)
	return p.RatePct, p.ForceAOE, p.NoAssist
}

func (e *CombatEngine) t125LethalNullifyLocked(target *CombatFighter, dmg int32) bool {
	if e == nil || target == nil || target.IsDead || dmg <= 0 || target.HP <= 0 {
		return false
	}
	if dmg < target.HP {
		return false
	}
	for _, sp := range t125Holders(target) {
		if sp.Kind != t125KindAOEOverride {
			continue
		}
		if !t125Ready(target, sp, e.Round) {
			continue
		}
		want, _ := t125ResolveNamedSkill(sp.OwnerOv, sp.OverrideName)
		if want == 0 {
			log.Printf("[T125] 改写目标名解析失败 owner=%d name=%q ⇒ fail-closed", sp.OwnerOv, sp.OverrideName)
			continue
		}
		target.T125Pending = t125Pending{SkillID: want, RatePct: sp.RatePct, ForceAOE: sp.ForceAOE, NoAssist: sp.NoAssist}
		target.T125LastTriggerRound = e.Round
		if sp.ResetName != "" {
			rid, _ := t125ResolveNamedSkill(sp.OwnerOv, sp.ResetName)
			for _, s := range target.Skills {
				if s != nil && ((rid != 0 && s.OverviewID == rid) || t125SkillMatchesName(sp.OwnerOv, s.OverviewID, sp.ResetName)) {
					s.CurrentCD = 0
				}
			}
		}
		log.Printf("[T125] 致死伤害无效 battleId=%d side=%s pos=%d ov=%d lv=%d dmg=%d 窗口技能=%d rate=%.1f round=%d",
			e.BattleID, target.Side, target.Position, sp.OwnerOv, sp.Level, dmg, want, sp.RatePct, e.Round)
		return true
	}
	return false
}

func (e *CombatEngine) t125PostCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult, isExtraAction bool) float32 {
	if e == nil || !t35IsAlive(actor) || sk == nil {
		return 0
	}
	gauge := float32(0)
	for _, sp := range t125Holders(actor) {
		switch sp.Kind {
		case t125KindConditional:
			gauge += e.t125ConditionalAfterCastLocked(actor, sk, targets, sp, isExtraAction)
		case t125KindAssistTarget:
			if sk.OverviewID == sp.OwnerOv {
				e.t125QueueAssistLocked(actor, sk, targets, res, sp)
			}
		}
	}
	return gauge
}

func (e *CombatEngine) t125ConditionalAfterCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, sp t125Spec, isExtraAction bool) float32 {
	if isExtraAction {
		return 0
	}
	if !t125SkillMatchesName(sp.OwnerOv, sk.OverviewID, sp.TriggerName) {
		return 0
	}
	var primary *CombatFighter
	if len(targets) > 0 {
		primary = targets[0]
	}
	living := e.t35FirstLivingEnemyLocked(actor)
	primaryAlive := t35IsAlive(primary)
	below := false
	if primary != nil && primary.MaxHP > 0 {
		if primaryAlive {
			below = float64(primary.HP)*100.0/float64(primary.MaxHP) < sp.BelowPct
		} else {
			// 主目标已被本次「胧月」击杀：若敌方全灭绝不触发；若仍有其他存活敌方，
			// 「万天」为全体敌方攻击（HP==0 < 50%），回退至存活敌方站位执行 AOE。
			if living == nil {
				return 0
			}
			below = true
		}
	}
	if below {
		if living == nil {
			return 0
		}
		appID, note := t125ResolveNamedSkill(sp.OwnerOv, sp.AppendName)
		if appID == 0 || sp.RatePct <= 0 {
			log.Printf("[T125] 追加施放解析失败 owner=%d append=%q rate=%.1f ⇒ fail-closed", sp.OwnerOv, sp.AppendName, sp.RatePct)
			return 0
		}
		tp := living.Position
		if primaryAlive {
			tp = primary.Position
		}
		var chaseSk *CombatSkill
		chaseLv := sp.Level
		if held := t12SkillByOverview(actor, appID); held != nil && held.SkillLevel > 0 {
			chaseLv = held.SkillLevel
		}
		if chaseLv <= 0 {
			chaseLv = 1
		}
		if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
			if rs := cfgMgr.ResolveSkill(appID, chaseLv); rs != nil {
				chaseSk = skillFromResolved(rs)
				chaseSk.IsPassive = false
				chaseSk.BoxType = 1
				chaseSk.TargetAmount = -1
				chaseSk.TargetOnly = 0
				chaseSk.TotalRate = sp.RatePct / 100.0
				chaseSk.TextRateApplied = true
				chaseSk.TextRatePct = sp.RatePct
			}
		}
		if chaseSk == nil {
			log.Printf("[T125] 追加施放技能解析失败 owner=%d appID=%d lv=%d ⇒ fail-closed", sp.OwnerOv, appID, chaseLv)
			return 0
		}
		actor.T125Pending = t125Pending{SkillID: appID, RatePct: sp.RatePct, ForceAOE: true}
		e.t35RunExtraLocked(t35ExtraReq{
			actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: appID, targetPos: tp,
			skill: chaseSk,
			key:   t35EventKey("t125append", actor.ID, tp),
		})
		log.Printf("[T125] 条件追加施放 battleId=%d side=%s pos=%d trigger=%d append=%d(note=%q) rate=%.1f",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID, appID, note, sp.RatePct)
		return 0
	}
	if primaryAlive && sp.GaugePct > 0 {
		// 交给调用方并入 postActionProceeding：非额外行动在本函数之后会把 Proceeding 归零，
		// 直接加在这里会被抹掉（原文是「推进自身行动条」，应在归零之后生效）。
		log.Printf("[T125] 条件未命中改推进行动条 battleId=%d side=%s pos=%d trigger=%d gauge=%.1f",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID, sp.GaugePct)
		return float32(sp.GaugePct / 100.0)
	}
	return 0
}

// t125MantenBanHealSpec 从 15004302（「万天」）原文解析〈不可恢复〉条款（50% 概率、持续 2 回合）。
func t125MantenBanHealSpec(ovID, level int32) (ActiveBuffSpec, bool) {
	if ovID != 15004302 {
		return ActiveBuffSpec{}, false
	}
	if level <= 0 {
		level = 1
	}
	desc, ok := skilltext.DescFor(ovID, level)
	if !ok || desc == "" {
		return ActiveBuffSpec{}, false
	}
	m := reT125MantenHeal.FindStringSubmatch(t125Strip(desc))
	if m == nil {
		return ActiveBuffSpec{}, false
	}
	pf, err1 := strconv.ParseFloat(m[1], 64)
	dur, err2 := strconv.Atoi(m[2])
	if err1 != nil || err2 != nil || pf <= 0 || dur <= 0 {
		return ActiveBuffSpec{}, false
	}
	prob := int32(pf + 0.5)
	if prob > 100 {
		prob = 100
	}
	return ActiveBuffSpec{
		ItemShowID:  50999606,
		StateID:     50000291,
		Probability: prob,
		Duration:    int32(dur),
		IsDebuff:    true,
	}, true
}

// t125PickAssistHelper 按原文选择援助者：
//   - noDebuff 且原文有「强化为使攻击力最高的 N 名可行动的友军」时 = 攻击力最高的可行动友军；
//   - 否则 = 随机 N 名可行动友军中的第一名（随机源与 t55 boss 追击同源：确定性 RNG）。
func t125PickAssistHelper(e *CombatEngine, actor *CombatFighter, pool map[int32]*CombatFighter, sp t125Spec, noDebuff bool) *CombatFighter {
	if len(pool) == 0 {
		return nil
	}
	if noDebuff && sp.BestNeedsNoDebuff && sp.AssistBest > 0 {
		var helper *CombatFighter
		best := int32(0)
		for _, pos := range SortedAlivePositions(pool) {
			ally := pool[pos]
			if ally == nil {
				continue
			}
			if helper == nil || ally.EffectiveAtk() > best {
				helper, best = ally, ally.EffectiveAtk()
			}
		}
		return helper
	}
	n := sp.AssistRandom
	if n <= 0 {
		n = 1
	}
	if picked := e.randomTargetsLocked(pool, n, actor.Position); len(picked) > 0 {
		return picked[0]
	}
	return nil
}

// t125QueueAssistLocked：按原文选择援助者 → 攻击前治疗 → 入队 ADDITION(stageparam=4)。
func (e *CombatEngine) t125QueueAssistLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult, sp t125Spec) {
	var target *CombatFighter
	for _, t := range targets {
		if t35IsAlive(t) && t.Side != actor.Side {
			target = t
			break
		}
	}
	if target == nil {
		return
	}
	team := e.teamForSideLocked(actor.Side)
	pool := make(map[int32]*CombatFighter, len(team))
	for pos, ally := range team {
		if !t35IsAlive(ally) || ally == actor {
			continue
		}
		if IsFighterStunned(ally) || fighterHasSkillLock(ally) || ally.Skills[1] == nil {
			continue
		}
		pool[pos] = ally
	}
	if len(pool) == 0 {
		return
	}
	helper := t125PickAssistHelper(e, actor, pool, sp, !t61TargetHasDebuff(actor))
	if helper == nil {
		return
	}
	if sp.HealPct > 0 {
		heal := int32(float64(helper.MaxHP) * sp.HealPct / 100.0)
		if heal < 1 {
			heal = 1
		}
		actual, banned := e.applyFighterHealLocked(actor, helper, sk, heal, "t125_assist_heal")
		if actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(actor, helper, int64(actual))
		}
		if banned {
			heal = 0
		}
		if res != nil {
			if actual > 0 {
				res.TargetHits = append(res.TargetHits, e.healHit(helper, actual))
			} else {
				res.TargetHits = append(res.TargetHits, e.healHit(helper, heal))
			}
		}
	}
	out, _ := e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam: 4,
		Actor:      helper,
		Target:     target,
		Skill:      t60UsableBasicSkill(helper),
		Rate:       1.0,
		Kind:       oathAttackAssist,
	})
	log.Printf("[T125] 援助攻击入队 battleId=%d side=%s pos=%d helper=%d(atk=%d) target=%d dmg=%d healPct=%.1f best=%v",
		e.BattleID, actor.Side, actor.Position, helper.Position, helper.EffectiveAtk(), target.Position, out.Dmg, sp.HealPct, sp.BestNeedsNoDebuff)
}

// t125LastAppliedRate 只供测试：最近一次被原文改写接管后的实际技能倍率。
var t125LastAppliedRate float64

// T125LastAppliedRateForTest 只供测试。
func T125LastAppliedRateForTest() float64 { return t125LastAppliedRate }

// T125PendingForTest 只供测试：读取当前改写窗口。
func T125PendingForTest(f *CombatFighter) (int32, float64, bool, bool) {
	if f == nil {
		return 0, 0, false, false
	}
	p := f.T125Pending
	return p.SkillID, p.RatePct, p.ForceAOE, p.NoAssist
}
