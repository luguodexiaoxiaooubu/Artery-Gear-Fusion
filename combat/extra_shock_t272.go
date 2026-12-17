package combat

import (
	"server/config"
	"sync"
	"sync/atomic"
)

// t272: 15007602 (银河协同式神) 的原文追加条款。
//
// i18n Skilloverview_lvNDesc_15007602:
//   有 85/90/100% 概率造成电击状态，持续 2 回合。
//   若攻击后目标处于电击状态，则追加使用银月缭乱(15007601)。
//   追加攻击时，电击状态触发概率提高至 100%。
//
// 触发点: executeSkillLocked 尾部 (命中与状态施加都已完成, !isExtraAction),
// 与既有追击/额外行动同域, 因此反击/援助/追加本身不会再触发本追加 (不递归).
// 追加上下文通过 t35ExtraReq.t272ForceShock100 在 executeExtraSkillStageLocked 内按引擎作用域开启,
// 只在该上下文内把 50000331 概率取原文 100%,
// 普通施放 (15007602 的 85/90/100, 15007682 的 75, 手放 15007601 的 35/40/50) 不变.

const (
	t272FollowSkill      int32 = 15007601
	t272EnemyFollowSkill int32 = 15007681
	t272ShockState       int32 = 50000331
)

// t272TriggerSkills：触发追加的具名技能集合。
// 基础 15007602 + 专武替换行 15007611..15007614 + 航点 Boss 版 15007682（D4-02，追击 15007681）。
var t272TriggerSkills = map[int32]bool{
	15007602: true,
	15007611: true,
	15007612: true,
	15007613: true,
	15007614: true,
	15007682: true,
}

var (
	t272FollowUpMu     sync.RWMutex
	t272FollowUpScopes = map[*CombatEngine]int{}
	t272FollowUpCount  int32
)

func (e *CombatEngine) t272EnterForceShock100() func() {
	if e == nil {
		return func() {}
	}
	t272FollowUpMu.Lock()
	t272FollowUpScopes[e]++
	t272FollowUpMu.Unlock()
	return func() {
		t272FollowUpMu.Lock()
		if cur := t272FollowUpScopes[e] - 1; cur <= 0 {
			delete(t272FollowUpScopes, e)
		} else {
			t272FollowUpScopes[e] = cur
		}
		t272FollowUpMu.Unlock()
	}
}

func (e *CombatEngine) t272IsForceShock100() bool {
	if e == nil {
		return false
	}
	t272FollowUpMu.RLock()
	active := t272FollowUpScopes[e] > 0
	t272FollowUpMu.RUnlock()
	return active
}

func t272FollowUpCountSnapshot() int32 {
	return atomic.LoadInt32(&t272FollowUpCount)
}

func t272RecordFollowUp() {
	atomic.AddInt32(&t272FollowUpCount, 1)
}

// t272ForceShock100 在追加施放上下文里把电击概率提到原文 100%。
func t272ForceShock100(specs []ActiveBuffSpec, followUp bool) []ActiveBuffSpec {
	if !followUp {
		return specs
	}
	for i := range specs {
		if specs[i].StateID == t272ShockState {
			specs[i].Probability = 100
		}
	}
	return specs
}

// t272ExtraShockFollowUpLocked 攻击后检查本次实际攻击的目标当前是否处于电击, 是则追加一次银月缭乱。
// HERO-P0-05: 仅检查本次施放实际命中的 attackedTargets（不再扫敌方全队取低站位无关目标），
// 并在 t272HasShock 中按电击族（bsInfluence==10002 / itemShow==50999802）且 Duration>0 校验。
func (e *CombatEngine) t272ExtraShockFollowUpLocked(actor *CombatFighter, sk *CombatSkill, attackedTargets []*CombatFighter) {
	if e == nil || !t35IsAlive(actor) || sk == nil || sk.IsPassive || !t272TriggerSkills[sk.OverviewID] {
		return
	}
	idx, ok := t272FollowSkillIndexFor(actor, sk.OverviewID)
	if !ok {
		return
	}
	var target *CombatFighter
	for _, f := range attackedTargets {
		// t292：IsDead 由唯一的死亡写入点在结算期落地，同一施放内被击杀的目标此刻可能仍是 HP<=0/未标死，
		// 两种都按「已死」跳过（死亡目标不吃状态，也不该被追加）。
		if f == nil || f.IsDead || f.HP <= 0 || f.Side == actor.Side || !t272HasShock(f) {
			continue
		}
		target = f
		break
	}
	if target == nil {
		return
	}
	t272FollowUpLocked(e, actor, idx, target)
}

// t272FollowUpLocked 将一次追加施放排入 t35 额外行动队列（调用方已持有 e.mu）。
func t272FollowUpLocked(e *CombatEngine, actor *CombatFighter, idx int32, target *CombatFighter) {
	e.t35RunExtraLocked(t35ExtraReq{
		actor:             actor.ID,
		actorRef:          t35ActorRefForEngineLocked(e, actor),
		actorRefRequired:  true,
		slot:              idx,
		targetPos:         target.Position,
		stageparam:        4,
		key:               t35EventKey("t272:shock-follow", actor.ID, target.ID),
		t272ForceShock100: true,
	})
}

func t272HasShock(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if b.StateID == t272ShockState {
			return true
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && (st.Influence == 10002 || st.ItemShow == 50999802) {
				return true
			}
		}
	}
	return false
}

func t272FollowSkillIndexFor(actor *CombatFighter, castOverviewID int32) (int32, bool) {
	want := t272FollowSkill
	if castOverviewID == 15007682 {
		want = t272EnemyFollowSkill
	}
	for _, idx := range skillFullSortedSkillSlots(actor) {
		if s := actor.Skills[idx]; s != nil && s.OverviewID == want {
			return idx, true
		}
	}
	return t272FollowSkillIndex(actor)
}

func t272FollowSkillIndex(actor *CombatFighter) (int32, bool) {
	for _, idx := range skillFullSortedSkillSlots(actor) {
		if s := actor.Skills[idx]; s != nil && (s.OverviewID == t272FollowSkill || s.OverviewID == t272EnemyFollowSkill) {
			return idx, true
		}
	}
	return 0, false
}
