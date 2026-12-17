package combat

// t16(H9) 15007785「异化」原文（I18n Skilloverview_lv1Desc_15007785）：
//   「受到攻击后生命值低于最大生命值的40%时，会立刻发动「破晓形态」，
//     这个效果本次战斗只会发动一次。」
//
// 「破晓形态」是配表里既有主动技能 15007702（skillName/skillActionName=破晓形态，
// note=刃之魔法少女妮娜_2技能，isPassive=0、skillPos=2、lv1CD=5，lv1Desc2=50999001,51999002），
// 因此本支只负责**触发**，效果全部由该技能本体施放承担（重置「最终黎明」CD / 追加回合 /
// 攻击力上升 2 回合），不臆造任何形态效果。
//
// 一次性标记纪律：只有 15007702 真实执行成功才置位；持有者没有该技能、或本次执行拿不到
// 结果时保持未消耗（fail-closed），否则会白吞掉本场唯一一次机会。

import (
	"regexp"
	"strconv"

	"server/skilltext"
)

const (
	t16DawnOverviewID  = int32(15007785)
	t16DawnFormSkillID = int32(15007702)
)

var (
	t16DawnThresholdRe = regexp.MustCompile(`低于最大生命值的\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	t16DawnTagRe       = regexp.MustCompile(`</?color[^>]*>`)
)

// t16DawnThresholdPct 从原文取「低于最大生命值的 N%」里的 N；取不到即 ok=false（不猜默认值）。
func t16DawnThresholdPct() (float64, bool) {
	raw, ok := skilltext.SkillDescFromI18n(t16DawnOverviewID, 1)
	if !ok {
		return 0, false
	}
	m := t16DawnThresholdRe.FindStringSubmatch(t16DawnTagRe.ReplaceAllString(raw, ""))
	if m == nil {
		return 0, false
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil || v <= 0 || v >= 100 {
		return 0, false
	}
	return v, true
}

func t16SkillSlotOf(f *CombatFighter, overviewID int32) int32 {
	if f == nil {
		return 0
	}
	for slot, sk := range f.Skills {
		if sk != nil && sk.OverviewID == overviewID {
			return slot
		}
	}
	return 0
}

// t16DawnFormOnDamagedLocked 受击后的判定（调用方必须已持 e.mu）。
// 返回 true 表示本场这次「破晓形态」已真实发动并置位。
func (e *CombatEngine) t16DawnFormOnDamagedLocked(defender *CombatFighter) bool {
	if e == nil || defender == nil || defender.IsDead {
		return false
	}
	if !hasSkillOverview(defender, t16DawnOverviewID) || defender.T16DawnUsed {
		return false
	}
	if defender.MaxHP <= 0 {
		return false
	}
	pct, ok := t16DawnThresholdPct()
	if !ok {
		return false
	}
	// 原文「低于」：等于阈值不发动。
	if float64(defender.HP)*100 >= float64(defender.MaxHP)*pct {
		return false
	}
	// D4-08: 优先匹配航点高难/普通版「破晓形态」(15007784 / 15007782)，再回退玩家版 15007702。
	var slot, dawnID int32
	for _, cand := range []int32{15007784, 15007782, t16DawnFormSkillID} {
		if s := t16SkillSlotOf(defender, cand); s != 0 {
			slot, dawnID = s, cand
			break
		}
	}
	if slot == 0 {
		return false // 没有「破晓形态」本体 ⇒ 不消耗这一次（fail-closed）
	}
	if !e.t35RunExtraLocked(t35ExtraReq{
		actor:            defender.ID,
		actorRef:         t35ActorRefForEngineLocked(e, defender),
		actorRefRequired: true,
		slot:             slot,
		targetPos:        0,
		stageparam:       4,
		key:              t35EventKey("t16:dawn-form", defender.ID, dawnID),
	}) {
		return false
	}
	defender.T16DawnUsed = true
	return true
}
