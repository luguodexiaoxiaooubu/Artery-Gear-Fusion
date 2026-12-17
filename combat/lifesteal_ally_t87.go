package combat

// t87：15021510（SP蕾拉2技能-RANK6）里**独立**的一条己方增伤子句：
//
//	「除自身外的己方目标主动攻击时，获得伤害提高效果，其每损失1%生命值，
//	  伤害提高0.8%，最多使伤害提高40%」
//
// 该句 lv1..lv6 全文逐字相同（I18nData_Xls_1.lua 的 Skilloverview_lvNDesc_15021510），
// 故 0.8 / 40 两个系数在 6 个合法等级上恒等；没有等级成长。
//
// 【与同技能其它子句的分工】同一份原文里另有：
//   - 自身伤害增幅「每损失1%生命值，伤害提高0.5%」→ t35 的 dmg_per_hp（作用于**自身**）
//   - 自身反击率提升 35% / 每损失10%生命 +7%（最多35%）→ 反击概率通道
//   - 为自身恢复造成伤害量 30% → 治疗通道
// 本文件只实现「除自身外的己方目标」这条：**受益人不是持有者自己**，
// 基量是**受益人自己的 HP 损失比例**，量纲是「伤害提高百分比」，
// 因此绝不能复用 0.5%（自身增幅）或 30%（治疗）或 35/7%（反击率）的系数。
//
// 【触发面】原文限定「主动攻击时」：本乘区只在主动技能的伤害主链里叠加
// （engine_skill.go 的 skillMul 处），不进入反击/反伤/DOT 等被动输出通道。
//
// 【多宿主】原文没有给「多名持有者同时在场」的叠加规则，故按**单份**生效
// （同 side 多持有者时取同一公式值，不累加），此处为未证边界，不擅自造叠加规则。

import (
	"regexp"
	"strconv"
)

// T87AllyAmpSkill 是持有该子句的技能（SP蕾拉 2 技能 RANK6，maxLevel=6，isPassive=1）。
const T87AllyAmpSkill int32 = 15021510

var (
	t87TagRe  = regexp.MustCompile(`(?is)</?(?:color(?:=[^>]*)?|b|i|size(?:=[^>]*)?)>`)
	t87AllyRe = regexp.MustCompile("除自身外的己方目标主动攻击时[^。；\n]{0,40}?每损失\\s*1%\\s*生命值[^。；\n]{0,12}?伤害提高\\s*(\\d+(?:\\.\\d+)?)%[^。；\n]{0,24}?最多使伤害提高\\s*(\\d+(?:\\.\\d+)?)%")
)

// t87AllyAmpParams 逐等级从原文解析 (每 1% 生命损失的增伤%, 上限%)。
// 只认该技能该等级的原文（JSON lvNDesc 优先、I18n 回落，由 t12SkillTexts 统一提供）；
// 解析失败即 ok=false，不近填、不借用别的等级或别的子句的数字。
func t87AllyAmpParams(level int32) (perLossPct, capPct float64, ok bool) {
	for _, text := range t12SkillTexts(T87AllyAmpSkill, level) {
		plain := t87TagRe.ReplaceAllString(text, "")
		m := t87AllyRe.FindStringSubmatch(plain)
		if m == nil {
			continue
		}
		per, err1 := strconv.ParseFloat(m[1], 64)
		capv, err2 := strconv.ParseFloat(m[2], 64)
		if err1 != nil || err2 != nil || per <= 0 || capv <= 0 {
			continue
		}
		return per, capv, true
	}
	return 0, 0, false
}

// t87HolderForSideLocked 返回该 side 上真正装配了 15021510 的持有者（可能多名）。
func (e *CombatEngine) t87HoldersLocked(side UnitSide) []*CombatFighter {
	if e == nil || e.passivesDisabled {
		return nil
	}
	out := make([]*CombatFighter, 0, 2)
	e.eachFighterLocked(func(f *CombatFighter) {
		if f == nil || f.IsDead || f.Side != side || e.fighterHasPassiveLockLocked(f) {
			return
		}
		if sk := t12SkillByOverview(f, T87AllyAmpSkill); sk != nil {
			out = append(out, f)
		}
	})
	return out
}

// t87AllyDamageAmpLocked 返回攻击者本次**主动攻击**的伤害乘区（≥1）。
//
// 判定顺序（全部来自原文，不硬编码 player side / Skills[1] / 全局 IsPassive）：
//  1. 受益范围：与持有者同 side，且**不是持有者本人**（「除自身外的己方目标」）；
//  2. 基量：受益人**当前** HP 损失比例（每次调用现算 ⇒ HP 变化即时重算，满血为 1.0）；
//  3. 幅度：损失% × perLoss，并夹到 capPct 上限（过 cap 不再增长）。
func (e *CombatEngine) t87AllyDamageAmpLocked(attacker *CombatFighter) float64 {
	if e == nil || attacker == nil || attacker.IsDead {
		return 1.0
	}
	holders := e.t87HoldersLocked(attacker.Side)
	if len(holders) == 0 {
		return 1.0
	}
	best := 1.0
	for _, h := range holders {
		if h == attacker {
			continue // 「除自身外」：持有者自己不吃这条
		}
		sk := t12SkillByOverview(h, T87AllyAmpSkill)
		if sk == nil {
			continue
		}
		per, capPct, ok := t87AllyAmpParams(sk.SkillLevel)
		if !ok {
			continue
		}
		maxHP := attacker.EffectiveMaxHP()
		if maxHP <= 0 {
			maxHP = attacker.MaxHP
		}
		if maxHP <= 0 {
			continue
		}
		lossPct := float64(maxHP-attacker.HP) / float64(maxHP) * 100.0
		if lossPct <= 0 {
			continue // 满血：无损失，不增伤
		}
		amp := per * lossPct
		if amp > capPct {
			amp = capPct // 上限来自原文「最多使伤害提高 N%」
		}
		if mult := 1.0 + amp/100.0; mult > best {
			best = mult // 多宿主不叠加：取同一公式的单份值
		}
	}
	return best
}
