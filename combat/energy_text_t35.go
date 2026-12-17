package combat

// t35/D5：能量（CP）与行动条（Proceeding）的**分离**与文本驱动消费。
//
// 量纲（t34 已核，本轮复核）：
//   - 能量 = CombatFighter.CP，上限 BaseCP（types.go:349-351；战斗初始化 BaseCP:100）；
//   - 行动条 = CombatFighter.Proceeding，[0,1] 区间（engine_timeline.go addProceedingLocked）。
//   ⇒ 二者不得混用。
//
// 为什么**不**新增「每 N 点能量 → M%」的通用伤害乘区：
//   该族（本轮扫描 117 cell / 98 技能）已有专属消费者——
//     · t299 attacked_reduction_t299.go:42-43 的 15001502「每 1 点能量提升 1% 攻击力」；
//     · t311 battle_start_t311.go:99/1013 的 15021902/905/906「每 1 点能量提升 N% 防御力」。
//   再加一条通用乘区就是**双算**。故 skilltext 的 EnergyScale 只作证据字段，不接线。
//
// 为什么**不**重写「击杀获得能量」整族：
//   t47 kill_family_t47.go:46 的 t47EnergyKillSkills 已按 id 白名单覆盖 150046xx/150004xx；
//   t226 event_death_t226.go:87-113 已覆盖「场上有目标阵亡时增加 N 能量值」（15001502 族）。
//   本文件的消费者只补**两家都没覆盖**的措辞：持有者自己击杀时的「(每)击杀…增加 N 能量值」。

import (
	"regexp"
	"strings"
	"sync"

	"server/config"
	"server/skilltext"
)

var (
	// 「获得 N 能量值 / 增加自身 N 点能量」（动词在「能量」之前，故与阈值/消耗句式不冲突）。
	t35GainValueRe = regexp.MustCompile("(?:获得|增加)\\s*(?:自身)?\\s*([0-9]+)\\s*(?:点)?\\s*能量")
	// 「不会获得能量值」反向子句。
	t35GainSuppressRe = regexp.MustCompile("不会获得能量")
	// 「有 50% 的概率」里的概率值（掩码 ＿% 取不到 ⇒ 上层 fail-closed，不掷不赌）。
	t35ChanceRe = regexp.MustCompile("([0-9]+)\\s*%\\s*的概率")
)

type t35EnergyTextCacheKey struct {
	mgr             *config.ConfigManager
	ov              *config.SkillOverviewConfig
	descTbl         *skilltext.DescTable
	textDescEnabled bool
	level           int32
}

var t35EnergyTextCache sync.Map // t35EnergyTextCacheKey -> []string

// t35EnergyTexts 取当级**精确且未掩码**原文（JSON lvNDesc 优先，缺级回落 I18n raw；不近填）。
func t35EnergyTexts(ovID, level int32) []string {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	ov, ok := mgr.GetSkillOverview(ovID)
	if !ok || ov == nil {
		return nil
	}
	if level <= 0 {
		level = 1
	}
	key := t35EnergyTextCacheKey{
		mgr:             mgr,
		ov:              ov,
		descTbl:         skilltext.DefaultDescTable(),
		textDescEnabled: skilltext.TextDescEnabled(),
		level:           level,
	}
	if v, hit := t35EnergyTextCache.Load(key); hit {
		return v.([]string)
	}
	desc := stripSkillTextTags(ov.ActiveDescForExactParse(level))
	var out []string
	if desc != "" {
		out = strings.FieldsFunc(desc, func(r rune) bool {
			return r == '；' || r == ';' || r == '。' || r == '\n' || r == '\r'
		})
	}
	t35EnergyTextCache.Store(key, out)
	return out
}

// t35KillEnergyClause 取技能原文里「击杀/击败…获得 N 能量值」子句的数值与概率。
//
// ok=false 的三种情形都必须 fail-closed（不默认发能量）：
//
//	· 子句含「」具名技能 —— 触发者要靠 名称→id 映射（t34 D4 unknown），无法核验；
//	· 子句写概率但概率被掩码成 ＿% —— 没有可掷的数值；
//	· 子句里的数值被掩码。
func t35KillEnergyClause(ovID, level int32) (gain int32, chance int32, ok bool) {
	for _, clause := range t35EnergyTexts(ovID, level) {
		if !strings.Contains(clause, "击杀") && !strings.Contains(clause, "击败") {
			continue
		}
		m := t35GainValueRe.FindStringSubmatch(clause)
		if m == nil {
			continue
		}
		if strings.Contains(clause, "「") || strings.Contains(clause, "」") {
			// 具名触发：15006102「维尔贝娜在使用「战斧重劈」和「旋风猛袭」击败敌人时」、
			// 15012403「使用「光火流离」击杀目标时」——D4 名称映射未知，单列 unknown。
			return 0, 0, false
		}
		v, okv := t35LeadingInt(m[1])
		if !okv || v <= 0 {
			continue
		}
		if strings.Contains(clause, "概率") {
			pm := t35ChanceRe.FindStringSubmatch(clause)
			if pm == nil {
				return 0, 0, false
			}
			pv, okp := t35LeadingInt(pm[1])
			if !okp || pv <= 0 || pv > 100 {
				return 0, 0, false
			}
			return v, pv, true
		}
		return v, 100, true
	}
	return 0, 0, false
}

// t35EnergyGainSuppressedForSkill 「不会获得能量值」反向子句。
func t35EnergyGainSuppressedForSkill(ovID, level int32) bool {
	for _, clause := range t35EnergyTexts(ovID, level) {
		if t35GainSuppressRe.MatchString(clause) {
			return true
		}
	}
	return false
}

// t35CPGainSuppressed 「不会获得能量值」抑制判定（**不变式断言**，不是写入门控）。
//
// 不能把它挂到 engine_skill.go 的两处 cpGain 写入上。15008203 的原文是
// 「…获得 60 点能量值。使用该技能追加攻击时，不会获得能量值。」——常规施放照给 60，
// 只有**追加攻击**那一次不给。而那两处写入本来就带 `!isExtraAction` 守卫
// （engine_skill.go:375 / :1439，额外行动一律不充能），所以这条原文**已由现有结构满足**；
// 再加一层会误杀常规施放的 60 点。本函数供用例断言该不变式，不作为新的写入门控。
func t35CPGainSuppressed(ovID, level int32) bool {
	return t35EnergyGainSuppressedForSkill(ovID, level)
}

// t35AddCPLocked 按原文数值充能并夹到 BaseCP（与 t10/t47 同口径：BaseCP<=0 不充能）。
func (e *CombatEngine) t35AddCPLocked(f *CombatFighter, n int32) int32 {
	if f == nil || n <= 0 || f.BaseCP <= 0 {
		return 0
	}
	before := f.CP
	f.CP += n
	if f.CP > f.BaseCP {
		f.CP = f.BaseCP
	}
	return f.CP - before
}

// t35OnKillEnergyLocked 击杀结算点上的**原文驱动**充能（自然入口：engine_skill.go:1409 击杀结算）。
//
// 语义：持有者自己击杀目标时，扫它自己技能的原文里「(每)击杀…增加 N 能量值」子句并发能量。
//
//	· 概率型（15400111/112/113/114「每击杀一个目标，有 50%/100% 的概率增加自身 20/30 能量值」）
//	  按原文**逐次**掷骰：原文主语是「每击杀一个目标」，所以 kills=N 时掷 N 次、每次命中各发一份
//	  gain，不是"掷一次决定全部 N 个目标"（t87 修复：旧实现一次掷骰后放大 gain*kills，
//	  与「每…一个目标」的逐次语义不符，且会让 AOE 多杀的结果被一次运气决定全部成败）。
//	  100% 分支不掷骰（保持 t35 现状）；每次发放都经 t35AddCPLocked 夹到 BaseCP，
//	  因此上限被多次命中摊薄时，先发的先占、后发的补到上限为止。
//	  概率被掩码则不掷也不发。
//	· 具名触发型（15006102 / 15012403）依赖 名称→id 映射（t34 D4 unknown）⇒ 不发，单列 unknown。
//	· t47EnergyKillSkills 名单内的 id 由 t47 发放，这里跳过，避免双充能。
//
// 返回值只用于日志（每条事件的 skill:金额 或 roll-fail）。
// t35OnKillEnergyLocked 保留原签名（既有用例/内部调用），等价于「无具名上下文」的结算。
func (e *CombatEngine) t35OnKillEnergyLocked(killer *CombatFighter, kills int) []string {
	return e.t35OnKillEnergyWithSkillLocked(killer, nil, kills)
}

// t35OnKillEnergyWithSkillLocked 是带**本次击杀技能**上下文的版本（t78）。
//
// 为什么需要 acting：具名子句（15006102「在使用「战斧重劈」和「旋风猛袭」击败敌人时」、
// 15012403「使用「光火流离」击杀目标时」）只在**击杀那一下由原文指定的具名技能打出**时才成立。
// acting=nil（旧入口）时具名子句一律不计，非具名子句行为与 t87 完全一致。
func (e *CombatEngine) t35OnKillEnergyWithSkillLocked(killer *CombatFighter, acting *CombatSkill, kills int) []string {
	if e == nil || killer == nil || kills <= 0 || killer.IsDead {
		return nil
	}
	var events []string
	for _, slot := range t114SortedSlots(killer) {
		sk := killer.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		// B-P1-05 / HERO-P1-25：主动技能的「每击杀一个目标…增加自身能量」只属于该技能自身施放的击杀，
		// 不得串扰同角色其它主动技能（如 15400111..14 S3 击杀回能泄漏到 S1/S2 击杀）。
		if acting != nil && !sk.IsPassive && sk != acting && sk.OverviewID != acting.OverviewID {
			continue
		}
		if t47EnergyKillSkills[sk.OverviewID] {
			continue
		}
		gain, chance, ok := t35KillEnergyClause(sk.OverviewID, sk.SkillLevel)
		if !ok {
			continue
		}
		// 原文「每击杀一个目标，有 N% 的概率…」⇒ **逐次独立掷骰**（t87）。
		// kills=N 时掷 N 次；100% 分支不掷骰；每命中一次各发一份 gain，各自夹 BaseCP。
		var added int32
		misses := 0
		for i := 0; i < kills; i++ {
			if chance < 100 && !e.rollT35CounterPercentLocked(killer, chance, "t35:killenergy:"+itoa32(sk.OverviewID), uint16(i)) {
				misses++
				continue
			}
			if n := e.t35AddCPLocked(killer, gain); n > 0 {
				added += n
			}
		}
		if added > 0 {
			events = append(events, "gain:"+itoa32(sk.OverviewID)+":"+itoa32(added))
		}
		if misses > 0 {
			events = append(events, "roll-fail:"+itoa32(sk.OverviewID)+"x"+itoa32(int32(misses)))
		}
	}
	// t78：具名击杀充能（原文「」里点名的技能打出这一下击杀才成立）。
	if ev := e.t78NamedKillEnergyLocked(killer, acting, kills); len(ev) > 0 {
		events = append(events, ev...)
	}
	return events
}
