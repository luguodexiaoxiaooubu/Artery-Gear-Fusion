package combat

import (
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

// t239：敌人**被动/触发时点**的驱散 cell（t199 只做了主动施放通道）。
//
// 本文件处理其中的「回合结束时自我净化」族（12 个 cell）：
//
//	15100213/214/215、15107009/010/011、15107109/110/111：
//	  「任意角色回合结束时，若自身存在减益数目大于等于 N 个时，解除自身 2 个减益状态。」
//	15903804/15903910/15904004：
//	  「自身回合结束时，若自身存在减益数目大于等于 4 个，则解除自身 2 个减益状态
//	    并赋予自身〈…〉状态，持续 2 回合。」
//
// 触发时点**必须**是真实生命周期入口 `onActorTurnEndLocked`（每个行动者的回合结束），
// 不能套主动施放门；数量/阈值/类别全部由原文逐级读，缺一 fail-open。
const (
	t239TrigAnyTurnEnd = iota + 1 // 任意角色回合结束时
	t239TrigOwnTurnEnd            // 自身回合结束时
)

// t239CleanseSpec 一名敌人被动净化 cell 的参数化规格。
type t239CleanseSpec struct {
	Trigger   int
	Threshold int     // 自身减益数 ≥ Threshold
	Count     int     // 解除数量（原文「解除自身 N 个减益状态」）
	Grant     []int32 // 15903xxx 家族：解除后赋予自身的状态（原文只给名字；t317 精确反查落子行）
	GrantDur  int32   // 原文「持续 M 回合」
	GrantFrom int32   // 承载该子句的技能 overview id（施加 label 用）
}

var (
	reT239Threshold = regexp.MustCompile(`减益(?:状态)?(?:数目)?(?:个数)?大于等于\s*([0-9]+)\s*个`)
	reT239Count     = regexp.MustCompile(`解除自身\s*([0-9]+)\s*个减益状态`)
)

type t239SpecCacheKey struct {
	mgr       *config.ConfigManager
	buffEpoch [4]uintptr
	descTbl   *skilltext.DescTable
	ovID      int32
	level     int32
}

type t239SpecCacheVal struct {
	spec t239CleanseSpec
	ok   bool
}

type t239HitSpecCacheKey struct {
	descTbl *skilltext.DescTable
	ovID    int32
	level   int32
}

type t239HitSpecCacheVal struct {
	spec t239HitSpec
	ok   bool
}

var (
	t239SpecCache    sync.Map // t239SpecCacheKey -> t239SpecCacheVal
	t239HitSpecCache sync.Map // t239HitSpecCacheKey -> t239HitSpecCacheVal
)

// t239SpecFor 解析该技能该级是否为「回合结束自我净化」cell 并取原值。
func t239SpecFor(ovID, level int32) (t239CleanseSpec, bool) {
	var out t239CleanseSpec
	if level <= 0 {
		return out, false
	}
	mgr := config.GetConfigManager()
	var epoch [4]uintptr
	if mgr != nil {
		epoch = mgr.BuffStateCacheEpoch()
	}
	cacheKey := t239SpecCacheKey{
		mgr:       mgr,
		buffEpoch: epoch,
		descTbl:   skilltext.DefaultDescTable(),
		ovID:      ovID,
		level:     level,
	}
	if v, hit := t239SpecCache.Load(cacheKey); hit {
		res := v.(t239SpecCacheVal)
		return res.spec, res.ok
	}
	raw, ok := skilltext.DescFor(ovID, level) // 精确等级，不近填
	if !ok || strings.TrimSpace(raw) == "" {
		t239SpecCache.Store(cacheKey, t239SpecCacheVal{})
		return out, false
	}
	text := skilltext.StripMarkup(raw)
	if !strings.Contains(text, "回合结束时") || !strings.Contains(text, "解除自身") {
		t239SpecCache.Store(cacheKey, t239SpecCacheVal{})
		return out, false
	}
	tm := reT239Threshold.FindStringSubmatch(text)
	cm := reT239Count.FindStringSubmatch(text)
	if len(tm) < 2 || len(cm) < 2 {
		t239SpecCache.Store(cacheKey, t239SpecCacheVal{})
		return out, false
	}
	th, err1 := strconv.Atoi(tm[1])
	cnt, err2 := strconv.Atoi(cm[1])
	if err1 != nil || err2 != nil || th <= 0 || cnt <= 0 {
		t239SpecCache.Store(cacheKey, t239SpecCacheVal{})
		return out, false
	}
	out.Threshold, out.Count = th, cnt
	if strings.Contains(text, "自身回合结束时") {
		out.Trigger = t239TrigOwnTurnEnd
	} else {
		out.Trigger = t239TrigAnyTurnEnd
	}
	// t317：第二分句「并赋予自身〈…〉状态，持续 M 回合」——名字在配表里没有中文列，
	// 只能经 BuffstateData.buffItemShow → I18n Itemshow_name_<id> 反查落子行；
	// 名字/时长/落子行任一缺失都不猜，Grant 保持空（机制缺口按原文披露）。
	if states, dur, ok := t317CleanseGrantFor(ovID, level); ok {
		out.Grant, out.GrantDur = states, dur
	}
	t239SpecCache.Store(cacheKey, t239SpecCacheVal{spec: out, ok: true})
	return out, true
}

// t239HolderSpec 该单位当前是否持有此类被动（取第一个可解析的技能）。
func t239HolderSpec(f *CombatFighter) (t239CleanseSpec, bool) {
	if f == nil {
		return t239CleanseSpec{}, false
	}
	for _, sk := range f.Skills {
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		if spec, ok := t239SpecFor(sk.OverviewID, sk.SkillLevel); ok {
			spec.GrantFrom = sk.OverviewID
			return spec, true
		}
	}
	return t239CleanseSpec{}, false
}

// t239DebuffCount 自身减益数（bsType 2/4 或控制类；标记状态不计，与驱散口径一致）。
func t239DebuffCount(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	n := 0
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if mgr != nil {
			if cfg, ok := mgr.GetBuffState(b.StateID); ok && cfg != nil {
				if cfg.Type == 3 {
					continue
				}
				if cfg.Type == 2 || cfg.Type == 4 || isControlBuffState(b.StateID) {
					n++
					continue
				}
			}
			continue
		}
		if isControlBuffState(b.StateID) {
			n++
		}
	}
	return n
}

// t239OnActorTurnEndLocked 真实生命周期入口：每个行动者回合结束时判定一次。
// 触发语义严格按原文：
//   - t239TrigOwnTurnEnd：只有 holder 自己回合结束才触发；
//   - t239TrigAnyTurnEnd：任意角色回合结束都触发。
func (e *CombatEngine) t239OnActorTurnEndLocked(actor *CombatFighter) {
	if e == nil {
		return
	}
	for _, holder := range e.t239AllFighters() {
		spec, ok := t239HolderSpec(holder)
		if !ok {
			continue
		}
		if spec.Trigger == t239TrigOwnTurnEnd && actor != nil && holder != actor {
			continue
		}
		if t239DebuffCount(holder) < spec.Threshold {
			continue
		}
		removed := e.ExecuteDispelLocked(holder, 2, spec.Count)
		if len(removed) == 0 {
			continue
		}
		log.Printf("[Combat] t239 被动净化 holder=%s side=%s pos=%d trigger=%d threshold=%d count=%d removed=%d",
			holder.Name, holder.Side, holder.Position, spec.Trigger, spec.Threshold, spec.Count, len(removed))
		// t317：原文顺序是「解除…并赋予自身…」——解除成功之后、同一时点立刻赋予，
		// 不走主动施放门、不另起时点（唯一消费点仍是本 onActorTurnEnd 派发）。
		if len(spec.Grant) > 0 {
			e.t317ApplyCleanseGrantLocked(holder, spec.Grant, spec.GrantDur, spec.GrantFrom)
		}
	}
}

// t239AllFighters 双方全部存活单位。
func (e *CombatEngine) t239AllFighters() []*CombatFighter {
	return e.allLivingFightersLocked()
}

// ——— t239 第二批：受击触发的被动驱散（6 cell）———
//
// 原文（逐字，15100113 / 15100114 / 15106809 / 15106810 / 15106909 / 15106910 同构）：
//
//	「受到攻击时，分别 2 次解除**增益状态最多的 1 名己方目标** 1 个增益状态。」
//	「受到暴击攻击时 / 受到单体攻击时 / 受到暴击单体攻击时，分别 2 次解除…」
//
// 语义要点（严格照原文，不得改写）：
//   - holder 是**敌人**，被解除的是 holder 的**己方**（同阵营）单位增益，不是敌方；
//   - 「分别 2 次」= 解除动作执行 **2 次**，每次解除 **1 个**增益状态；
//   - 每次选择「增益状态最多的 1 名己方目标」（其余同数按位置序稳定）。
const (
	t239HitAny        = iota + 1 // 受到攻击时
	t239HitCrit                  // 受到暴击攻击时
	t239HitSingle                // 受到单体攻击时
	t239HitCritSingle            // 受到暴击单体攻击时
)

// t239HitSpec 受击类 cell 的触发条件（原文语气词逐条对应）。
type t239HitSpec struct {
	Cond    int
	Count   int // 每次解除数量（原文「解除…1 个」=1）
	Repeats int // 执行次数（原文「分别 2 次」=2）
}

var reT239AllyBuffDispel = regexp.MustCompile(`分别\s*([0-9]+)\s*次解除增益状态最多的\s*([0-9]+)\s*名己方目标\s*([0-9]+)\s*个增益状态`)

// t239HitSpecFor 解析受击类 cell；不含该子句的技能返回 ok=false（不套主动门）。
func t239HitSpecFor(ovID, level int32) (t239HitSpec, bool) {
	var out t239HitSpec
	cacheKey := t239HitSpecCacheKey{
		descTbl: skilltext.DefaultDescTable(),
		ovID:    ovID,
		level:   level,
	}
	if v, hit := t239HitSpecCache.Load(cacheKey); hit {
		res := v.(t239HitSpecCacheVal)
		return res.spec, res.ok
	}
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		t239HitSpecCache.Store(cacheKey, t239HitSpecCacheVal{})
		return out, false
	}
	text := skilltext.StripMarkup(raw)
	m := reT239AllyBuffDispel.FindStringSubmatch(text)
	if len(m) < 4 {
		t239HitSpecCache.Store(cacheKey, t239HitSpecCacheVal{})
		return out, false
	}
	rep, e1 := strconv.Atoi(m[1])
	names, e2 := strconv.Atoi(m[2])
	cnt, e3 := strconv.Atoi(m[3])
	if e1 != nil || e2 != nil || e3 != nil || rep <= 0 || names != 1 || cnt <= 0 {
		t239HitSpecCache.Store(cacheKey, t239HitSpecCacheVal{})
		return out, false
	}
	crit := strings.Contains(text, "受到暴击") && strings.Contains(text, "攻击时")
	single := strings.Contains(text, "受到单体") || strings.Contains(text, "暴击单体攻击")
	switch {
	case crit && single:
		out.Cond = t239HitCritSingle
	case crit:
		out.Cond = t239HitCrit
	case single:
		out.Cond = t239HitSingle
	default:
		out.Cond = t239HitAny
	}
	out.Repeats, out.Count = rep, cnt
	t239HitSpecCache.Store(cacheKey, t239HitSpecCacheVal{spec: out, ok: true})
	return out, true
}

// t239IsBuffState 增益（bsType==1 或护盾态；标记 bsType==3 不算）。
func t239IsBuffState(stateID int32) bool {
	mgr := config.GetConfigManager()
	if mgr != nil {
		if cfg, ok := mgr.GetBuffState(stateID); ok && cfg != nil {
			if cfg.Type == 3 {
				return false
			}
			return cfg.Type == 1 || isShieldBuffState(stateID)
		}
	}
	return isShieldBuffState(stateID)
}

// t239BuffCount 单位身上的增益个数（用于「增益状态最多」的选择）。
func t239BuffCount(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	n := 0
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if t239IsBuffState(b.StateID) {
			n++
		}
	}
	return n
}

// t239MostBuffedAllyLocked holder 的**己方**存活单位中增益最多的一名（位置序稳定）。
func (e *CombatEngine) t239MostBuffedAllyLocked(holder *CombatFighter) *CombatFighter {
	if holder == nil {
		return nil
	}
	var best *CombatFighter
	bestN := -1
	for _, f := range e.t239AllFighters() {
		if f.Side != holder.Side {
			continue
		}
		if n := t239BuffCount(f); n > bestN || (n == bestN && best != nil && f.Position < best.Position) {
			best, bestN = f, n
		}
	}
	if bestN <= 0 {
		return nil
	}
	return best
}

// t239OnHitLocked 受击后入口（真实命中之后调用）：按原文条件判定 6 个 cell。
// isCrit 来自 DmgType==DmgTypeCrit；designTargets 为**配表设计目标数** sk.TargetAmount
// （1=单体，-1/其它=群体/全体）。原文「受到单体攻击时」指技能本身是单体技能，不能用
// len(targets)：群体技能在引擎内逐目标结算，len(targets) 恒为 1，会误触发单体 cell。
func (e *CombatEngine) t239OnHitLocked(victim, attacker *CombatFighter, isCrit bool, designTargets int32) {
	if e == nil || victim == nil || victim.IsDead || attacker == nil || victim.Side == attacker.Side {
		return
	}
	spec, ok := t239HitSpecOf(victim)
	if !ok {
		return
	}
	switch spec.Cond {
	case t239HitCrit:
		if !isCrit {
			return
		}
	case t239HitSingle:
		if designTargets != 1 {
			return
		}
	case t239HitCritSingle:
		if !isCrit || designTargets != 1 {
			return
		}
	}
	for i := 0; i < spec.Repeats; i++ {
		tgt := e.t239MostBuffedAllyLocked(victim)
		if tgt == nil {
			return
		}
		removed := e.ExecuteDispelLocked(tgt, 1, spec.Count) // 1 = 解除增益
		if len(removed) == 0 {
			return
		}
		log.Printf("[Combat] t239 受击驱散 holder=%s cond=%d 目标=%s pos=%d removed=%d 第%d次",
			victim.Name, spec.Cond, tgt.Name, tgt.Position, len(removed), i+1)
	}
}

// t239HitSpecOf 受击类 cell 的持有判定（逐技能读原文）。
func t239HitSpecOf(f *CombatFighter) (t239HitSpec, bool) {
	if f == nil {
		return t239HitSpec{}, false
	}
	for _, sk := range f.Skills {
		if sk == nil || sk.SkillLevel <= 0 || sk.IsPassive {
			continue
		}
		if spec, ok := t239HitSpecFor(sk.OverviewID, sk.SkillLevel); ok {
			return spec, true
		}
		if sk.IsPassive {
			continue
		}
	}
	// 被动形态（isPassive=1）同样承载该子句，单独再扫一遍
	for _, sk := range f.Skills {
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		if spec, ok := t239HitSpecFor(sk.OverviewID, sk.SkillLevel); ok {
			return spec, true
		}
	}
	return t239HitSpec{}, false
}

// ——— t239 第三批：受击叠自身状态、自身行动后解除（15980441 / 15980442 / 15980443）———
//
// 原文（逐字）：`受到攻击时，自身叠加防御力上升状态（与攻击力上升状态），直到自身行动后解除。`
//   - 触发时点 = **受到攻击时**（真实命中后入口），受 passivesDisabled 门控；
//   - 目标是**自身**（holder 自己），使用铁笼姬专属不可驱散状态 150980413(bsType=0 防御力上升) / 150980412(bsType=0 攻击力上升)；
//   - 解除时点 = **自身行动后**（行动后 = 下个自身回合结束时清除，见 t239ClearHitGrantsLocked）。
var t239HitGrantSkills = []int32{15980441, 15980442, 15980443}

// t239HitGrantLabel 该技能授予状态时使用的 label（与 active_buffs.go 施加口径一致）。
func t239HitGrantLabel(ovID int32) string { return "active:" + itoa32(ovID) }

// t239OnHitGrantSelfLocked 受击后把自身技能状态叠给自己（不可驱散 bsType=0，同名刷新，受 passivesDisabled 门控）。
func (e *CombatEngine) t239OnHitGrantSelfLocked(victim *CombatFighter) {
	if e == nil || e.passivesDisabled || victim == nil || victim.IsDead {
		return
	}
	for _, ovID := range t239HitGrantSkills {
		sk := t12SkillByOverview(victim, ovID)
		if sk == nil || sk.SkillLevel <= 0 {
			continue
		}
		var stateIDs []int32
		switch ovID {
		case 15980441:
			stateIDs = []int32{150980413}
		case 15980442, 15980443:
			stateIDs = []int32{150980412, 150980413}
		}
		for _, stateID := range stateIDs {
			// 事件驱动解除（「直到自身行动后解除」）：使用引擎无回合约定 Duration=0，
			// 客户端图标不显示伪回合数 99，也不走自然回合递减，由 t239ClearHitGrantsLocked 精确清除。
			bs := BuffSpecFromConfig(stateID, 0)
			if bs == nil {
				continue
			}
			bs.SourceSide = victim.Side
			bs.SourcePos = victim.Position
			bs.Label = t239HitGrantLabel(ovID)
			e.applyBuffLocked(victim.Side, victim.Position, bs)
		}
	}
}

// t239ClearHitGrantsLocked 自身行动后解除：清除 label 属于上述技能的状态（精确匹配，不误删他人状态）。
func (e *CombatEngine) t239ClearHitGrantsLocked(actor *CombatFighter) {
	if e == nil || actor == nil {
		return
	}
	want := make(map[string]bool, len(t239HitGrantSkills))
	for _, ovID := range t239HitGrantSkills {
		want[t239HitGrantLabel(ovID)] = true
	}
	e.removeFighterBuffsLocked(actor, "t239_clear_hit_grants", func(b *CombatBuff) bool {
		if !want[b.Label] {
			return false
		}
		log.Printf("[Combat] t239 受击叠层到期解除 actor=%s pos=%d state=%d label=%s", actor.Name, actor.Position, b.StateID, b.Label)
		return true
	})
}
