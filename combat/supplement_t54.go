package combat

// t54：F9 遗留的两条「非暴击时点轴」有据子句的真实实现。
//
//   G11 15007482「豪情」lv1（isPassive=1，skillPos=2，maxLevel=1）
//       「受到攻击时，单次受到的伤害量不会超过最大生命值的20%，根据自身受到的伤害
//         推进自身行动条；受到暴击时，减少「崩山打」冷却时间1回合。」
//       → 本文件实现「单次伤害上限」这一句；暴击减 CD 已由 t50 实现；
//         「根据自身受到的伤害推进自身行动条」的真缺证见 docs（不补猜比例）。
//
//   G12 15006482「生存本能」lv1（isPassive=1，skillPos=2，maxLevel=1，Desc2=50999003）
//       「自身暴击抗性提升30%，受到攻击未被暴击时，赋予自身暴击率上升状态，持续1回合。
//         自身攻击产生暴击时，推进自身行动条10%。」
//       → 本文件实现「暴击抗性 +30%」，接既有 CritResPassivePermyriad / EffectiveCritRes；
//         后两句已由 t50 实现（trigger_crit_t50.go）。
//
// 【数值纪律】百分比一律从**该技能该等级的原文**解析（config.StripDescTags 去 <color>
// 标记，与 t12/t50 同一条未掩码双通道），不写死 20/30；解析失败 = fail-closed 不生效
// 并留日志，绝不拿假值生效。

import (
	"log"
	"regexp"
)

// 两个子句的宿主 overview id（配表 SkilloverviewData 行号）。
const (
	t54DamageCapSkill int32 = 15007482 // 豪情：单次伤害上限
	t54CritResSkill   int32 = 15006482 // 生存本能：暴击抗性 +N%
)

var (
	// 「单次受到的伤害量不会超过最大生命值的N%」
	reT54DamageCap = regexp.MustCompile("单次受到的伤害量不会超过最大生命值的\\s*(\\d+)\\s*%")
	// 「自身暴击抗性提升N%」
	reT54CritRes = regexp.MustCompile("自身暴击抗性提升\\s*(\\d+)\\s*%")
)

// t54DamageCapPct 取持有者「豪情」该等级的伤害上限百分比（1..100）。
// 没有该技能、原文解析失败、或数值越界都返回 (0,false) —— 调用方据此不生效。
func t54DamageCapPct(f *CombatFighter) (int32, bool) {
	sk := t12SkillByOverview(f, t54DamageCapSkill)
	if sk == nil {
		return 0, false
	}
	pct, ok := t12MatchInt(t54DamageCapSkill, sk.SkillLevel, reT54DamageCap)
	if !ok {
		log.Printf("[T54] 15007482 lv=%d 伤害上限百分比原文解析失败 ⇒ 不生效", sk.SkillLevel)
		return 0, false
	}
	if pct <= 0 || pct > 100 {
		log.Printf("[T54] 15007482 lv=%d 伤害上限百分比=%d%% 越界 ⇒ 不生效", sk.SkillLevel, pct)
		return 0, false
	}
	return pct, true
}

// t54CapIncomingHitLocked 对「单次受到的伤害量」应用 15007482 的百分比上限。
//
// 返回 (可能被夹取后的伤害, 是否真的夹取过)。dmg<=0（无敌/闪避/全盾吸收）不夹取。
//
// 【「最大生命值」取动态有效值】原文只说「最大生命值」，实现取 EffectiveMaxHP()
// （含 buff 的生命百分比修正），因此战斗中最大生命被增益改变时上限随之改变，
// 不是构建期常量快照。
//
// 调用方必须已持 e.mu（只读 f.Skills / f.MaxHP 与派生属性）。
func (e *CombatEngine) t54CapIncomingHitLocked(victim *CombatFighter, dmg int32) (int32, bool) {
	if e == nil || victim == nil || dmg <= 0 {
		return dmg, false
	}
	// 序章（passivesDisabled）不装配被动：本上限同样不生效。
	if e.passivesDisabled {
		return dmg, false
	}
	// t296：15901018「伤害不会超过自身最大生命值的 20%」在同一层（写血前、护盾吸收前）
	// 夹取；与 15007482 的上限互不替代，两者都生效时取更小者。
	t296Applied := false
	if capped, applied := e.t296CapIncomingHitLocked(victim, dmg); applied {
		dmg = capped
		t296Applied = true
	}
	pct, ok := t54DamageCapPct(victim)
	if !ok {
		// t296 已夹取时也必须把 applied 透出，否则调用方会忽略夹取后的值。
		return dmg, t296Applied
	}
	maxHP := victim.EffectiveMaxHP()
	if maxHP <= 0 {
		return dmg, false
	}
	capValue := int32(int64(maxHP) * int64(pct) / 100)
	if capValue < 1 {
		capValue = 1
	}
	if dmg <= capValue {
		return dmg, t296Applied
	}
	log.Printf("[T54] 15007482 伤害上限生效 side=%s pos=%d pct=%d%% maxhp=%d raw=%d cap=%d",
		victim.Side, victim.Position, pct, maxHP, dmg, capValue)
	return capValue, true
}

// t54CritResPassivePermyriad 返回持有者「生存本能」给出的被动暴击抗性（万分比）。
// 非持有者返回 0。与东云（shinonome.go）同一派生字段，由 EffectiveCritRes() 加和。
func t54CritResPassivePermyriad(f *CombatFighter) int32 {
	sk := t12SkillByOverview(f, t54CritResSkill)
	if sk == nil {
		return 0
	}
	pct, ok := t12MatchInt(t54CritResSkill, sk.SkillLevel, reT54CritRes)
	if !ok {
		log.Printf("[T54] 15006482 lv=%d 暴击抗性百分比原文解析失败 ⇒ 不生效", sk.SkillLevel)
		return 0
	}
	if pct <= 0 || pct > 100 {
		log.Printf("[T54] 15006482 lv=%d 暴击抗性百分比=%d%% 越界 ⇒ 不生效", sk.SkillLevel, pct)
		return 0
	}
	return pct * 100 // % → 万分比（30 → 3000），与 EffectiveCritRes 同刻度
}

// t54ScaleSegmentValues 把逐段伤害按比例重标到 total（末个正权重段轧差），
// 非空段列合计为 max(total, 0)。没有正权重时沿用末段兜底。
//
// 为什么要重标：客户端 CombatActorBase.OnHit（work/device_lua_all/CombatActorBase.lua:1024-1090）
// 用 stagedmgvalue(=FinalValue) × 段百分比 逐段飘字，**不读服务端段值**（proto
// TargetUnitDatabag 无 SegValues 字段）。因此只要 FinalValue 被夹取，飘字总额就正确；
// 段值同步重标是为了服务端内部口径（Σ段值 == 总额，既有伤害日志/断言一直依赖这一关系）。
func t54ScaleSegmentValues(segValues []int32, total int32) []int32 {
	if len(segValues) == 0 {
		return segValues
	}
	out := make([]int32, len(segValues))
	if total <= 0 {
		return out
	}
	var sum int64
	last := -1
	for i, v := range segValues {
		if v > 0 {
			sum += int64(v)
			last = i
		}
	}
	if last < 0 {
		out[len(out)-1] = total
		return out
	}
	left := total
	for i, v := range segValues[:last] {
		if v > 0 {
			out[i] = int32(int64(v) * int64(total) / sum)
			left -= out[i]
		}
	}
	out[last] = left
	return out
}
