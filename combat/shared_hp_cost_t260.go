package combat

import (
	"log"
	"math"
	"regexp"
	"strconv"
)

// t260：原文生命消耗的**共享原语**（不再按技能族/名单分支）。
//
// 原文类别（t259 逐格取证）：除自身外全体己方目标，按**当前**生命值的百分比扣血，作为施放代价。
//   - 镜丝缠 15022102/105/106：当前 10%；
//   - 纯白幻梦 15022103/111/114 等：当前 20%。
//
// 取整/致死口径：**向下取整**且**不致死**（保留 >=1 HP）——「消耗」是资源代价，不是伤害；
// 原文没有「可致死」写法，取保守口径并在此披露（与 t245 A2 同口径，本原语即其共享化）。
//
// 交付通道：TargetHit{DmgType: 5, DamageValue: -loss}（客户端 HP 变化分支）。
// 客户端 callee 已核对：CombatActorBase.lua:1024-1090 OnHit 中 dmgType5 走 hp=min(maxhp,hp+v)，
// 负值即掉血；:1035-1038 只做 hp+=，**不进** :1040-1051 的吸盾分支 => 不吸盾、不出跳字。
var reT260AllyCost = regexp.MustCompile("消耗[^。；，]*?当前\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*生命值")

// t260CostPctOfSkill 从**该级原文**解析消耗百分比（类规则，无 ID 名单）。
func t260CostPctOfSkill(sk *CombatSkill) (int32, bool) {
	if sk == nil || sk.IsPassive {
		return 0, false
	}
	for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
		if text == "" {
			continue
		}
		if m := reT260AllyCost.FindStringSubmatch(text); len(m) == 2 {
			v, err := strconv.ParseFloat(m[1], 64)
			if err == nil && v > 0 && v <= 100 {
				return int32(v), true
			}
		}
	}
	return 0, false
}

// t260ApplyAllyHpCostLocked 共享原语：按 pct 对除自身外全体存活己方扣当前 HP。
// 返回实际扣血总量；0 = 无人可扣/无此句。只写 HP 与 HpCostRows，不碰盾、不产生受击事件。
func (e *CombatEngine) t260ApplyAllyHpCostLocked(actor *CombatFighter, res *SkillExecutionResult, pct int32, src string) int32 {
	if e == nil || actor == nil || res == nil || pct <= 0 {
		return 0
	}
	team := e.teamForSideLocked(actor.Side)
	total := int32(0)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally == actor || ally.IsDead || ally.HP <= 0 {
			continue
		}
		loss := int32(math.Floor(float64(ally.HP) * float64(pct) / 100.0))
		if loss >= ally.HP {
			loss = ally.HP - 1
		}
		if loss <= 0 {
			continue
		}
		hpBefore := ally.HP
		ally.HP -= loss
		total += loss
		damageTrace{
			Engine: e, Source: "hp_cost", Actor: actor, Target: ally,
			HpBefore: hpBefore, HpAfter: ally.HP,
		}.emit()
		e.queuePreStageHPCostWireLocked(ally, loss)
		res.HpCostRows = append(res.HpCostRows, TargetHit{
			PosIndex:    ally.Position,
			DmgType:     t245HpChangeDmgType,
			DamageValue: -loss,
			FinalHp:     ally.HP,
			FinalShield: ally.Shield,
			SegCount:    1,
			SegValues:   []int32{-loss},
			MainTarget:  false,
			Side:        ally.Side,
		})
	}
	if total > 0 {
		log.Printf("[T260] 共享原语 生命消耗 src=%s battleId=%d side=%s pos=%d pct=%d total=%d",
			src, e.BattleID, actor.Side, actor.Position, pct, total)
	}
	return total
}
