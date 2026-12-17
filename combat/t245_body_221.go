package combat

// t245：221 本体的真实 consumer（镜丝缠 15022102 / RANK3 15022105 / RANK5 15022106）。
//
// 依据
//   - 原子账：docs/analysis/complete_skill_repair_v2/rank221_body_requirements_v1/
//     REPORT_T244.md（A1..A12）+ INVENTORY_221_BODY_ATOMS_T244.csv；
//   - 原文：inputs/i18n_all_shards.lua（18,808,254 B / D9458C4ADAC604F616FAF9D89184BD9C
//     F674DE88396FE025D3C6FA671A39ED3C）逐级 Skilloverview_lv{N}Desc_{15022102,15022105,15022106}。
//
// 现状（本轮开工前，逐条核过）：
//   - 已实现且在别处有 consumer：A3 伤害%（skilltext.RateTable）、A4 贯穿 30%
//     （pierce_followup_t126）、A10 回合初清 1 减益（event_round_t225:t225Start22102）、
//     A11/A12 RANK 额外贯穿（rank_damage_t124）。
//   - **A8 也早已有 consumer**：t31/t37 的通用 by_damage 解析器把本族 lv1..6 的
//     「若有己方目标生命比例低于50%，为全体己方目标恢复攻击造成伤害量30%的生命值」
//     解析成 1 条规则 {Cond=AnyAllyBelowHalf, Target=AllAllies, Ratio=0.30}，
//     由 applyTextDamageHealLocked 结算（守卫见 verify_t48_i18n_test.go:20-119）。
//     ⇒ t244 §5 把 A8 记成「无 consumer」是漏搜（当时只按 heal.go 的 maxHP 基量找），
//     本轮**不重复实现**，只补公开回归断言（t245_body_221_test.go 的 A8 段）。
//   - 真正无 consumer 的 6 条（本轮补）：A1 跨技能 CD 门/写入、A2 消耗友方当前 HP、
//     A5/A6 本次攻击的 flat ATK 预算、A7 全体低血时减「纯白幻梦」CD、A9 不可被敌方指定。
//
// 纪律
//   - 参数一律从**该级原文**解析（t144ExactTexts：I18n 精确键优先、缺键回落配表；
//     非法级 fail-closed），代码里没有任何「技能 id → 数值」表，也没有逐级数组；
//   - 只对 221 本体族生效（t124IsSkill221，与 t124 同一名单）：A1/A2/A5/A6/A7/A9 的句子
//     就写在本族自己的描述里，因此「谁有这句谁生效」，不额外按 id 分支；
//   - 只作用于**本次攻击/本次施放**：不写持久 buff、不改 EffectiveAtk 链、不落状态；
//   - 消耗不是伤害：HP 直扣 + 一条 dmgType=5 的「HP 变化行」（FinalValue 取负）——
//     客户端 CombatActorBase.lua:1035-1038 的 heal 分支只做 hp += showhitnum（负值即掉血），
//     CombatRoleUIBase.lua:443-444 对 hitnum<=0 不出数字，:1040-1051 的吸盾分支完全不经过
//     ⇒ 不吸盾、不吃减伤/暴击/贯穿/无敌、不产受击事件、不触发反击/受击族联动。
//     stage 结束时客户端按 FinalHp 快照（:1075-1082）把血条拉到服务端权威值。

import (
	"log"
	"math"
	"regexp"
	"strconv"
	"sync"
)

// t245 原文模板（全部按 t144ExactTexts 的已 StripDescTags+NormalizeParseText 文本匹配；
// 全角/半角逗号与空格位置不固定，故一律 \\s* + [，,]? 容错，绝不靠 normalize 猜内容）。
var (
	// A3：「对单体敌方目标造成 127.2% 攻击力的伤害」（逐级 127.2/133.6/139.9/146.3/152.6/165.4）
	reT245Rate = regexp.MustCompile("对单体敌方目标造成\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力的伤害")
	// A2：「消耗除自身外全体己方目标当前 10% 生命值」
	reT245Cost = regexp.MustCompile("消耗除自身外全体己方目标当前\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*生命值")
	// A5：「每名己方目标最多因「镜丝缠」的被动能力为自身提供 1000 点攻击力」
	reT245Cap = regexp.MustCompile("每名己方目标最多因「([^」]+)」的被动能力为自身提供\\s*([0-9]+)\\s*点攻击力")
	// A6：「使用「鸣刺」/「镜丝缠」/「纯白幻梦」攻击时，除自身外己方目标每损失 1000 点生命，
	//      使本次攻击提高 100/100/160 点攻击力」
	reT245Passive = regexp.MustCompile("使用「([^」]+)」/「([^」]+)」/「([^」]+)」攻击时，除自身外己方目标每损失\\s*([0-9]+)\\s*点生命，使本次攻击提高\\s*([0-9]+)\\s*/\\s*([0-9]+)\\s*/\\s*([0-9]+)\\s*点攻击力")
	// A1 前置门：「「纯白幻梦」处于可以使用的状态时才能使用」
	reT245CDGate = regexp.MustCompile("「([^」]+)」处于可以使用的状态时才能使用")
	// A1 后置：「使用后将会使「纯白幻梦」进入 3 回合的冷却状态」
	reT245CDSet = regexp.MustCompile("使用后将会使「([^」]+)」进入\\s*([0-9]+)\\s*回合的冷却状态")
	// A7：「若全体己方目标的生命比例均低于 50%，则为自身减少「纯白幻梦」的冷却时间 2 回合」
	reT245AllLowCD = regexp.MustCompile("若全体己方目标的生命比例均低于\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%[，,]?则为自身减少「([^」]+)」的冷却时间\\s*([0-9]+)\\s*回合")
	// A9：「场上有可作为攻击目标的己方目标存在时，不会被敌方指定为攻击目标」
	reT245NoDesignation = regexp.MustCompile("场上有可作为攻击目标的己方目标存在时[，,]?\\s*不会被敌方指定为攻击目标")
)

// t245Clauses 一条 221 本体原文解析出来的可执行参数（0 值 = 该句不存在 ⇒ 不生效）。
type t245Clauses struct {
	// A3：原文总倍率（%攻击力）
	RatePct float64
	RateOK  bool
	// A2
	CostPct int32
	CostOK  bool
	// A5 + A6
	PerProviderCap int32     // 「每名己方目标最多因「X」的被动能力为自身提供 N 点攻击力」里的 N
	PerHP          int32     // 「除自身外己方目标每损失 N 点生命」
	Names          [3]string // A6 名单：鸣刺 / 镜丝缠 / 纯白幻梦（句内顺序即下标）
	Rates          [3]int32  // A6 三个换算值，与 Names 同下标
	BudgetOK       bool
	// A1
	CDSet  int32
	GateOK bool
	SetOK  bool
	// A7
	AllLowPct int32
	AllLowCD  int32
	AllLowOK  bool
	// A9
	NoDesignation bool
}

var t245ClauseCache sync.Map // int64(ov*100+lv) -> t245Clauses

// t245BodyClauses 解析本族某级原文里的本体参数。
//
// 唯一名单门是 t124IsSkill221（15022102/205/206）：这三行是「镜丝缠」本体，
// A1/A2/A5/A6/A7/A9 的句子逐字写在它们的描述里（15022101/103 的描述没有这些句子，
// 因此自然不生效，不需要额外拉黑）。
func t245BodyClauses(ov, lv int32) t245Clauses {
	var out t245Clauses
	if !t124IsSkill221(ov) || lv <= 0 {
		return out
	}
	key := int64(ov)*100 + int64(lv)
	if v, hit := t245ClauseCache.Load(key); hit {
		return v.(t245Clauses)
	}
	for _, text := range t144ExactTexts(ov, lv) {
		if text == "" {
			continue
		}
		if !out.RateOK {
			if m := reT245Rate.FindStringSubmatch(text); len(m) == 2 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 {
					out.RatePct, out.RateOK = v, true
				}
			}
		}
		if !out.CostOK {
			if m := reT245Cost.FindStringSubmatch(text); len(m) == 2 {
				if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v <= 100 {
					out.CostPct, out.CostOK = int32(v), true
				}
			}
		}
		if !out.BudgetOK {
			// A5 的 cap 句与 A6 的名单句在同一段原文里；两句都解析到才启用。
			if cap, owner, okCap := t245CapFromText(ov, lv); okCap {
				if names, rates, perHP, okRates := t245PassiveRates(ov, lv); okRates && perHP > 0 {
					// 「每名己方目标最多因「X」的被动能力…」里的 X 必须就是名单里的那个被动，
					// 否则说明两句不是同一套（原文变更）⇒ fail-closed，不启用预算。
					for i, n := range names {
						if n == owner && rates[i] > 0 {
							out.PerProviderCap, out.PerHP = cap, perHP
							out.Names, out.Rates, out.BudgetOK = names, rates, true
							break
						}
					}
				}
			}
		}
		if !out.GateOK {
			if m := reT245CDGate.FindStringSubmatch(text); len(m) == 2 {
				out.GateOK = true
			}
		}
		if !out.SetOK {
			if m := reT245CDSet.FindStringSubmatch(text); len(m) == 3 {
				if v, err := strconv.Atoi(m[2]); err == nil && v > 0 {
					out.CDSet, out.SetOK = int32(v), true
				}
			}
		}
		if !out.AllLowOK {
			if m := reT245AllLowCD.FindStringSubmatch(text); len(m) == 4 {
				pct, e1 := strconv.ParseFloat(m[1], 64)
				cd, e2 := strconv.Atoi(m[3])
				if e1 == nil && e2 == nil && pct > 0 && pct <= 100 && cd > 0 {
					out.AllLowPct, out.AllLowCD, out.AllLowOK = int32(pct), int32(cd), true
				}
			}
		}
		if !out.NoDesignation && reT245NoDesignation.MatchString(text) {
			out.NoDesignation = true
		}
	}
	// A1 的两句是同一对（前置门 + 后置写入）；只解析到一半时不启用任一方向，避免「只锁不放」。
	if out.GateOK != out.SetOK {
		out.GateOK, out.SetOK, out.CDSet = false, false, 0
	}
	t245ClauseCache.Store(key, out)
	return out
}

// ResetT245ClauseCacheForTest 清解析缓存（测试切换文案/等级时用）。
func ResetT245ClauseCacheForTest() { t245ClauseCache = sync.Map{} }

// t245CapFromText 解析某级原文里的 A5 cap 句（不限技能族：鸣刺/纯白幻梦的描述里也有同一句，
// 只是数值不同——鸣刺 1000、纯白幻梦 2400、15022114 3200，实测逐级一致，见 REPORT §6 表）。
//
// 返回 (cap, 被动名, ok)。取不到原文（无键/非法等级）时 ok=false。
func t245CapFromText(ov, lv int32) (int32, string, bool) {
	if lv <= 0 {
		return 0, "", false
	}
	for _, text := range t144ExactTexts(ov, lv) {
		if text == "" {
			continue
		}
		if m := reT245Cap.FindStringSubmatch(text); len(m) == 3 {
			if v, err := strconv.Atoi(m[2]); err == nil && v > 0 {
				return int32(v), m[1], true
			}
		}
	}
	return 0, "", false
}

// t245PassiveRates 解析 A6 名单句：「使用「鸣刺」/「镜丝缠」/「纯白幻梦」攻击时，除自身外己方目标
// 每损失 N 点生命，使本次攻击提高 a/b/c 点攻击力」。只有「镜丝缠」本族三行的描述里写了这句。
func t245PassiveRates(ov, lv int32) (names [3]string, rates [3]int32, perHP int32, ok bool) {
	if lv <= 0 {
		return names, rates, 0, false
	}
	for _, text := range t144ExactTexts(ov, lv) {
		if text == "" {
			continue
		}
		m := reT245Passive.FindStringSubmatch(text)
		if len(m) != 8 {
			continue
		}
		ato := func(s string) int32 {
			v, err := strconv.Atoi(s)
			if err != nil || v <= 0 {
				return 0
			}
			return int32(v)
		}
		perHP, rates = ato(m[4]), [3]int32{ato(m[5]), ato(m[6]), ato(m[7])}
		names = [3]string{m[1], m[2], m[3]}
		if perHP > 0 && rates[0] > 0 && rates[1] > 0 && rates[2] > 0 {
			return names, rates, perHP, true
		}
	}
	return names, rates, 0, false
}

// t245BodyCostLocked A2：消耗除自身外全体己方目标当前 N% 生命值。
//
// 取整与致死口径（Q2）：**向下取整**且**不致死**（保留 ≥1 HP）——「消耗」是资源代价，
// 不是伤害；致死会让一次主动施放变成自杀手段，且原文没有「可致死/不少于 1」的写法，
// 取保守口径并在此披露。返回实际消耗总量（0 = 无此句/无人可扣）。
//
// 顺序：在所有门控（含 A1）通过之后、伤害结算之前，一次施放只执行一次（调用点在
// engine_skill.go 的主路径上，额外行动分支不进入）。
func (e *CombatEngine) t245BodyCostLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) int32 {
	if e == nil || actor == nil || sk == nil || res == nil || sk.IsPassive {
		return 0
	}
	// t260：共享层已就绪时走共享原语（类规则解析 + 共享扣血原语），本族只做薄委派。
	if pct, ok := t260CostPctOfSkill(sk); ok {
		return e.t260ApplyAllyHpCostLocked(actor, res, pct, "221-delegate")
	}
	cl := t245BodyClauses(sk.OverviewID, sk.SkillLevel)
	if !cl.CostOK || cl.CostPct <= 0 {
		return 0
	}
	team := e.teamForSideLocked(actor.Side)
	total := int32(0)
	for _, pos := range combatPositions() {
		ally := team[pos]
		if ally == nil || ally == actor || ally.IsDead || ally.HP <= 0 {
			continue
		}
		loss := int32(math.Floor(float64(ally.HP) * float64(cl.CostPct) / 100.0))
		if loss >= ally.HP {
			loss = ally.HP - 1 // 不致死：保留 ≥1
		}
		if loss <= 0 {
			continue
		}
		hpBefore := ally.HP
		ally.HP -= loss
		total += loss
		damageTrace{
			Engine: e, Source: "hp_cost", Actor: actor, Target: ally, Skill: sk,
			HpBefore: hpBefore, HpAfter: ally.HP,
		}.emit()
		e.queuePreStageHPCostWireLocked(ally, loss)
		// dmgType=5（客户端的「HP 变化」分支）+ FinalValue 取负：不吸盾、不出跳字、不做受击演出。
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
		log.Printf("[T245] 221 本体消耗 battleId=%d side=%s pos=%d ov=%d lv=%d pct=%d total=%d",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID, sk.SkillLevel, cl.CostPct, total)
	}
	return total
}

// t245HpChangeDmgType 客户端「HP 变化」通道（CombatActorBase.lua:76 注释：1普通2闪避3暴击4重击5治疗；
// :1035-1038 只做 hp += showhitnum）。负值即掉血，且不进入 :1040-1051 的吸盾分支。
const t245HpChangeDmgType int32 = 5

// t245NoDesignation holds A9 clause（该单位是否持有「不会被敌方指定为攻击目标」本体句）。
func t245NoDesignation(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	hit := false
	t311EachSkill(f, func(sk *CombatSkill) {
		if hit || sk == nil {
			return
		}
		if t245BodyClauses(sk.OverviewID, sk.SkillLevel).NoDesignation {
			hit = true
		}
	})
	return hit
}

// t245DesignationPoolLocked A9：把「不会被敌方指定为攻击目标」的持有者从**可指定**候选里剔除。
//
// 原文：「场上有可作为攻击目标的己方目标存在时，不会被敌方指定为攻击目标」。
//   - 条件不成立（除它以外没有可被攻击的己方）⇒ 原样返回，它可以被指定；
//   - 只影响「指定」（单目标锚点 / MainTarget），不影响全体技的伤害落点（群体技并未「指定」它）；
//   - 不冒充无敌/隐身、不改嘲讽优先级（Q6：5107 强制攻击是挑衅方强制，不是敌方指定）。
func (e *CombatEngine) t245DesignationPoolLocked(pool map[int32]*CombatFighter) map[int32]*CombatFighter {
	if e == nil || len(pool) == 0 {
		return pool
	}
	others := 0
	for _, f := range pool {
		if f != nil && !f.IsDead && !t245NoDesignation(f) {
			others++
		}
	}
	if others == 0 {
		return pool
	}
	out := make(map[int32]*CombatFighter, len(pool))
	for pos, f := range pool {
		if f == nil || t245NoDesignation(f) {
			continue
		}
		out[pos] = f
	}
	if len(out) == 0 {
		return pool
	}
	return out
}
