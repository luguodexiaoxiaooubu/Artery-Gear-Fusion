package combat

// B03-G04（第三批组04）：10000066 攻城蜘蛛辛迪 / 10000067 守护者康纳 /
// 10000069 鬼牌骑士贝妮 / 10000070 黑月骑士维多利亚 / 10000073 紫苑菖蒲。
//
// 本文件只装「原文已给出数值与条件、但引擎里没有任何消费点」的子句，以及这些子句
// 需要的窄钩子（由 engine_skill.go / active_buffs.go 里的单行调用点接入）：
//
//	15006601 攻城蜘蛛_atk1（攻城形态 S1）
//	  · 「攻城形态下，造成 31.8/31.8/42.4/42.4/63.6/63.6/63.6% 自身攻击力的追加伤害，
//	    追加伤害贯穿目标 70% 防御力」→ 命中附加项（b03L04HitExtraDamage）
//	  · 「特种形态下有 N% 概率造成〈不可恢复〉」属特种形态行，本 id 不得落该状态
//	    → 状态门（b03L04ApplyStateGates）
//	15006604 攻城蜘蛛_atk1 特种（形态技能，evolSkill=[15006601]）
//	  · 〈不可恢复〉50/50/60/60/75/75/75%，持续 2 回合 → 状态门
//	  · 「目标每损失 1% 生命值，伤害提高 0.15%」→ 逐目标乘区（b03L04PerLossMul）
//	15006606 攻城蜘蛛_车下_atk3（特种形态 S3）
//	  · 「对单体敌方目标造成 146/153.3/160.6/160.6/167.9/182.5/197% 攻击力的伤害」
//	    → 基量/倍率覆盖（b03L04FormPower）；配表首段给的是攻城行倍率，不能直接用
//	  · 「目标每损失 1% 生命值，伤害提高 0.5%」→ b03L04PerLossMul
//	15006602/15006605/15006607/15006608/15006611（切换形态 S2 族）
//	  · 「获得〈追加回合〉」→ 特殊技分支后的追加回合入队
//	  · 「攻城形态下，攻击附加目标当前生命值的 1.1/1.6/2.1/2.7% 的伤害」
//	    与「特种形态下，每次攻击推进自身行动条 5/6/8/10%」→ 形态持有子句
//	  · 15006607/15006608/15006611「延长所有增益 1 回合」→ 切换前延长自身增益
//	15006901 鬼牌骑士_atk_1
//	  · 「有 70/70/80/80/100/100% 的概率解除目标 1 个增益状态」
//	  · 「攻击后有 50% 的概率使用「决斗狂热」进行 1 次追击」
//	15006903/15006904 鬼牌骑士_atk_3（觉醒）
//	  · 「解除目标 1（觉醒 2）个增益状态」（全体敌方目标）
//	15007001 黑月骑士维多利亚_1技能
//	  · 「自身行动时，「以黑月之名」变为 2 体攻击」→ 目标数覆盖
//	15007002/15007011 黑月骑士_被动
//	  · 「不会被敌方指定为攻击目标」→ 已有实现 t245DesignationPoolLocked 但从未被调用，
//	    本文件把它接到敌方单体指定目标的选择点（群体技不受影响）
//	15007301 紫苑菖蒲_1技能
//	  · 「为自身恢复造成伤害量 N% 的生命值」已由 t31 通用消费者覆盖（damageHealRulesFromText
//	    读 I18n 原句），本文件不重复实现
//	  · 「自身处于增益状态时，击退目标行动条 10%」→ 施放后推条
//	15007303 紫苑菖蒲_3技能
//	  · 「造成 53/61/61/61/61/74.2% 攻击力 + 265/305/305/305/305/371 × 自身增益状态数量 伤害」
//	    → 攻击力项由文案倍率管线覆盖，加算项在本文件（b03L04HitExtraDamage）
//
// 明确不实现的（无原证可定的部分见 REPORT 的 partial 表）：
//   · 10000067 康纳 15006702「受到攻击时，若触发闪避…」——引擎没有命中/闪避判定通道，
//     原文只给「必定闪避」类状态（5052/5054），没有闪避概率模型，属真实未知。

import (
	"regexp"
	"strconv"

	"server/config"
)

// 本组涉及的技能 id 常量（含觉醒/专武变体）。专武变体来源：
// ExclusiveweaponlevellinkData_Xls 1066001/1069001/1070001/1073001 的 level=1 行
// skillChange=[before, after]（15006607→15006611、15006902→15006911、
// 15007002→15007011、15007304→15007311）。
const (
	l04XindiS1Siege       int32 = 15006601
	l04XindiS1Special     int32 = 15006604
	l04XindiS2Siege       int32 = 15006602
	l04XindiS2Special     int32 = 15006605
	l04XindiS3Special     int32 = 15006606
	l04XindiS2SiegeAw     int32 = 15006607
	l04XindiS2SpecialAw   int32 = 15006608
	l04XindiS2SiegeEW     int32 = 15006611
	l04XindiS2SiegeEW10   int32 = 15006612
	l04XindiS2SiegeEW20   int32 = 15006613
	l04XindiS2SiegeEW30   int32 = 15006614
	l04XindiS2SpecialEW1  int32 = 15006621
	l04XindiS2SpecialEW10 int32 = 15006622
	l04XindiS2SpecialEW20 int32 = 15006623
	l04XindiS2SpecialEW30 int32 = 15006624

	l04BunnyS1     int32 = 15006901
	l04BunnyWeekS1 int32 = 15006905
	l04BunnyS3     int32 = 15006903
	l04BunnyS3Aw   int32 = 15006904

	l04VicS1 int32 = 15007001

	l04ShionS1 int32 = 15007301
	l04ShionS3 int32 = 15007303
)

// 原文数值表（来源：I18nData_Xls，Skilloverview_lvNDesc_<id>，逐级抄录）。
// 每一级都有原文；切片按等级 1..N 下标。
var (
	// 15006601/15006604「攻城形态下，造成 N% 自身攻击力的追加伤害」。
	l04XindiSiegeExtraPct = []float64{31.8, 31.8, 42.4, 42.4, 63.6, 63.6, 63.6}
	// 追加伤害「贯穿目标 70% 防御力」。
	l04XindiSiegeExtraPierce = 0.70
	// 15006604「特种形态下有 N% 的概率造成〈不可恢复〉状态」。
	l04XindiNoHealProb = []int32{50, 50, 60, 60, 75, 75, 75}
	// 15006606 特种形态 S3「对单体敌方目标造成 N% 攻击力的伤害」。
	l04XindiSpecialS3Rate = []float64{146, 153.3, 160.6, 160.6, 167.9, 182.5, 197}
	// 15006602 族「攻城形态下，攻击附加目标当前生命值的 N% 的伤害」。
	l04XindiSiegeHPPct = []float64{1.1, 1.6, 2.1, 2.7}
	// 15006602 族「特种形态下，每次攻击推进自身行动条 N%」。
	l04XindiSpecialPushPct = []float64{5, 6, 8, 10}
	// 15006901「有 N% 的概率解除目标 1 个增益状态」。
	l04BunnyDispelProb = []int32{70, 70, 80, 80, 100, 100}
	// 15006901「攻击后有 50% 的概率使用「决斗狂热」进行 1 次追击」。
	l04BunnyChaseProb int32 = 50
	// 15007303「+ N × 自身存在的增益状态数量 伤害」。
	l04ShionPerBuffFlat = []float64{265, 305, 305, 305, 305, 371}
	// 15007301「自身处于增益状态时，击退目标行动条 10%」。
	l04ShionKnockPct float32 = 0.10
)

// 形态持有技能 id 集合（原文把形态子句挂在「切换形态」技能的文案里）。
var (
	// 攻城形态 S2（含觉醒与专武变体）。
	l04XindiSiegeMorphIDs = map[int32]bool{
		l04XindiS2Siege:     true,
		l04XindiS2SiegeAw:   true,
		l04XindiS2SiegeEW:   true,
		l04XindiS2SiegeEW10: true,
		l04XindiS2SiegeEW20: true,
		l04XindiS2SiegeEW30: true,
	}
	// 特种形态 S2（含觉醒与专武变体）。
	l04XindiSpecialMorphIDs = map[int32]bool{
		l04XindiS2Special:     true,
		l04XindiS2SpecialAw:   true,
		l04XindiS2SpecialEW1:  true,
		l04XindiS2SpecialEW10: true,
		l04XindiS2SpecialEW20: true,
		l04XindiS2SpecialEW30: true,
	}
	// 「延长所有增益 1 回合」的形态技能（觉醒/专武版）。
	l04XindiExtendBuffMorphIDs = map[int32]bool{
		l04XindiS2SiegeAw:     true,
		l04XindiS2SpecialAw:   true,
		l04XindiS2SiegeEW:     true,
		l04XindiS2SiegeEW10:   true,
		l04XindiS2SiegeEW20:   true,
		l04XindiS2SiegeEW30:   true,
		l04XindiS2SpecialEW1:  true,
		l04XindiS2SpecialEW10: true,
		l04XindiS2SpecialEW20: true,
		l04XindiS2SpecialEW30: true,
	}
	// 全部切换形态技能（都要入队〈追加回合〉）。
	l04XindiMorphIDs = map[int32]bool{
		l04XindiS2Siege:       true,
		l04XindiS2Special:     true,
		l04XindiS2SiegeAw:     true,
		l04XindiS2SpecialAw:   true,
		l04XindiS2SiegeEW:     true,
		l04XindiS2SiegeEW10:   true,
		l04XindiS2SiegeEW20:   true,
		l04XindiS2SiegeEW30:   true,
		l04XindiS2SpecialEW1:  true,
		l04XindiS2SpecialEW10: true,
		l04XindiS2SpecialEW20: true,
		l04XindiS2SpecialEW30: true,
	}
)

// l04PickF/l04PickI 按 1 基等级取原文数值：等级 ≤0 视作 1 级，超过表长取末档
// （配表 maxLevel 与本表等长；超等级没有原版等级，取末档是既有等级链的读法，
// 不参与任何概率/状态 identity 推断）。
func l04PickF(table []float64, level int32) float64 {
	if len(table) == 0 {
		return 0
	}
	i := int(level) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(table) {
		i = len(table) - 1
	}
	return table[i]
}

func l04PickI(table []int32, level int32) int32 {
	if len(table) == 0 {
		return 0
	}
	i := int(level) - 1
	if i < 0 {
		i = 0
	}
	if i >= len(table) {
		i = len(table) - 1
	}
	return table[i]
}

// l04HeldSkill 返回持有者身上属于 ids 的第一个技能槽（形态/被动子句的载体）。
func l04HeldSkill(f *CombatFighter, ids map[int32]bool) (*CombatSkill, bool) {
	if f == nil || len(ids) == 0 {
		return nil, false
	}
	for _, sk := range f.Skills {
		if sk != nil && ids[sk.OverviewID] {
			return sk, true
		}
	}
	return nil, false
}

// l04GainBuffCount 统计单位当前「增益状态」数量。
//
// 口径与 t16HasGainBuffLocked 同源（BuffstateData.bsType==1、bsInfluence==20001 的
// 属性增益族），但需要**计数**而不是布尔：15007303 的原文是「× 自身存在的增益状态数量」。
// 永久被动（Duration<=0）不计：原文「自身存在的增益状态」指可数的战斗内增益。
func l04GainBuffCount(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	var n int32
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 1 {
			n++
		}
	}
	return n
}

// l04DropItem 从 spec 列表里摘掉指定 ItemshowData 条目（形态互斥：同一条原文的
// 另一种形态子句不得落到本形态上）。
func l04DropItem(out []ActiveBuffSpec, itemID int32) []ActiveBuffSpec {
	if len(out) == 0 {
		return out
	}
	kept := out[:0]
	for _, sp := range out {
		if sp.ItemShowID == itemID {
			continue
		}
		kept = append(kept, sp)
	}
	return kept
}

// b03L04ApplyStateGates 形态相关的状态门（由 ActiveBuffSpecsForSkill 尾部调用）。
//
// 15006601 与 15006604 的 lvNDesc 逐字相同：一条原文里同时写着攻城形态行与特种形态行。
// 配表 evolSkill 给出形态链（15006601 evolSkill=[15006604]，15006604 evolSkill=[15006601]），
// 因此 15006601 = 攻城形态本体、15006604 = 特种形态本体（与 t115FormClause 对
// 15006603/15006606 的同一读法）。〈不可恢复〉只属特种形态行 ⇒ 攻城本体不落；
// 特种本体的概率原文在**第三行**（首行只有伤害句），通用解析器只读首行恒得 100，故在此钉住。
func b03L04ApplyStateGates(overviewID, level int32, out []ActiveBuffSpec) []ActiveBuffSpec {
	switch overviewID {
	case l04XindiS1Siege:
		// 攻城形态：〈不可恢复〉不得落（itemShow 50999606）。
		return l04DropItem(out, 50999606)
	case l04XindiS1Special:
		for i := range out {
			if out[i].ItemShowID != 50999606 {
				continue
			}
			out[i].Probability = l04PickI(l04XindiNoHealProb, level)
			// 「持续 2 回合」是同一句里逐级不变的原文数值。
			out[i].Duration = 2
		}
	}
	// B03-G04（t23）：〈免疫〉持续回合按**该技能该等级原文**补齐（「之后赋予自身〈免疫〉状态，
	// 持续 2 回合」）。t338 的既有表只覆盖旧 id，专武 10/20/30 级与互斥形态双子需要同口径；
	// 判据是原文 + 状态名解析，不改 t338 旧行为、不写死 id。
	if dur := l04NamedDurationByID(overviewID, level, "免疫"); dur > 0 {
		immuneIDs := make(map[int32]bool, 4)
		for _, id := range t317StateIDsForName("免疫") {
			immuneIDs[id] = true
		}
		for i := range out {
			if !immuneIDs[out[i].StateID] {
				continue
			}
			out[i].Duration = dur
		}
	}
	return out
}

// b03L04FormPower 形态耦合技能的基量/倍率覆盖：15006606（特种形态 S3）。
//
// 原文「攻城形态下…70.5% 攻击力 + 3% 目标最大生命值」「特种形态下…146% 攻击力」两行
// 数值不同，而 15006603/15006606 的 lvNDesc 逐字相同（t115 已核）。配表首段倍率给的是
// 攻城行，直接拿来打在特种形态上就是形态污染（t103FormCoupledExcluded 已因此让位）。
// 本函数只在 15006606 生效：basePower=攻击力、mul=原文特种倍率（段和≠1 时按段比例归一，
// 保证 Σ段值 = 攻击力 × 原文倍率）。
func b03L04FormPower(actor *CombatFighter, sk *CombatSkill, segSum float64) (float64, float64, bool) {
	if actor == nil || sk == nil || actor.IsDead || sk.OverviewID != l04XindiS3Special {
		return 0, 0, false
	}
	rate := l04PickF(l04XindiSpecialS3Rate, sk.SkillLevel) / 100.0
	if rate <= 0 {
		return 0, 0, false
	}
	if segSum > 0 && absF(segSum-1.0) > 1e-6 {
		rate /= segSum
	}
	return float64(actor.EffectiveAtk()), rate, true
}

// b03L04PerLossMul 逐目标乘区：「目标每损失 1% 生命值，伤害提高 N%」。
//
// 15006604（特种 S1）N=0.15、15006606（特种 S3）N=0.5。语义是**乘区**而不是加算基量：
// 原文写「伤害提高 N%」，与 t35LifestealAmpFactor 的「每损失 1% 生命值伤害提高 N%」同读法。
// 判据时点 = 本次命中结算前目标的 HP（与 t227 余项乘区同一时点）。
func b03L04PerLossMul(target *CombatFighter, sk *CombatSkill) (float64, bool) {
	if target == nil || sk == nil || target.IsDead {
		return 0, false
	}
	var perPct float64
	switch sk.OverviewID {
	case l04XindiS1Special:
		perPct = 0.15
	case l04XindiS3Special:
		perPct = 0.5
	default:
		return 0, false
	}
	maxHP := float64(target.EffectiveMaxHP())
	if maxHP <= 0 {
		return 0, false
	}
	lost := 1.0 - float64(target.HP)/maxHP
	if lost <= 0 {
		return 1.0, true
	}
	// lost 是 0..1 的比例，×100 得「已损失百分点」；perPct 是每 1 点的增量%。
	return 1.0 + perPct*lost, true
}

// l04SiegeExtraHit 15006601/15006604「攻城形态下，造成 N% 自身攻击力的追加伤害，
// 追加伤害贯穿目标 70% 防御力」。
//
// 防护：贯穿只作用于这一笔追加伤害，不改主伤害的减免；公式与主循环同源
// （mitigation = 1 - def/(def+500)），只是这里的 def 先按原文打掉 70%。
func l04SiegeExtraHit(actor, target *CombatFighter, level int32) int32 {
	if actor == nil || target == nil || target.IsDead {
		return 0
	}
	pct := l04PickF(l04XindiSiegeExtraPct, level)
	if pct <= 0 {
		return 0
	}
	def := float64(target.EffectiveDef()) * (1.0 - l04XindiSiegeExtraPierce)
	mit := DefenseMitigation(def)
	bonus := int32(float64(actor.EffectiveAtk()) * pct / 100.0 * mit)
	if bonus < 1 {
		bonus = 1
	}
	return bonus
}

// b03L04HitExtraDamage 命中附加项（加算在本次命中的伤害量上，不进乘区、不进 TotalRate）。
//
// 与 t103 C2 / l03GrierHitMaxHPDamage 同一 attach 语义：加算后调用方必须同步
// reported/segValues（客户端只读 FinalValue 飘字）。
func b03L04HitExtraDamage(actor, target *CombatFighter, sk *CombatSkill) int32 {
	if actor == nil || target == nil || sk == nil || target.IsDead {
		return 0
	}
	var bonus int32
	// 15006601 攻城形态 S1 追加伤害（贯穿 70% 防御）。15006604 是特种形态本体，
	// 原文该行属攻城形态 ⇒ 不在此结算。
	if sk.OverviewID == l04XindiS1Siege {
		bonus += l04SiegeExtraHit(actor, target, sk.SkillLevel)
	}
	// 攻城形态持有子句：「攻击附加目标当前生命值的 N% 的伤害」。
	// 载体是形态技能（15006602/15006607/15006611），生效于持有者的每次攻击（不含被动）。
	if !sk.IsPassive && sk.OverviewID != 0 {
		if msk, ok := l04HeldSkill(actor, l04XindiSiegeMorphIDs); ok && target.HP > 0 {
			pct := l04PickF(l04XindiSiegeHPPct, msk.SkillLevel)
			if pct > 0 {
				bonus += int32(float64(target.HP) * pct / 100.0)
			}
		}
	}
	// 15007303「+ N × 自身存在的增益状态数量 伤害」：加算项逐目标同一值。
	if sk.OverviewID == l04ShionS3 {
		if n := l04GainBuffCount(actor); n > 0 {
			bonus += int32(l04PickF(l04ShionPerBuffFlat, sk.SkillLevel) * float64(n))
		}
	}
	return bonus
}

// b03L04PostCastPush 施放后的自身推条（百分比，返回 0.05 = 5%）。
//
// 15006605/15006608「特种形态下，每次攻击推进自身行动条 5/6/8/10%」：
// 载体是特种形态技能，数值按**该技能自身等级**取（形态技能与主技能等级各自独立）。
// 只对伤害技能生效（原文「每次攻击」）。
func b03L04PostCastPush(actor *CombatFighter, sk *CombatSkill) float32 {
	if actor == nil || sk == nil || sk.IsPassive || sk.OverviewID == 0 {
		return 0
	}
	msk, ok := l04HeldSkill(actor, l04XindiSpecialMorphIDs)
	if !ok {
		return 0
	}
	pct := l04PickF(l04XindiSpecialPushPct, msk.SkillLevel)
	if pct <= 0 {
		return 0
	}
	return float32(pct) / 100.0
}

// b03L04PostCastLocked 常规施放收尾的原文子句（由 engine_skill.go 的 !isExtraAction
// 收尾块调用；额外行动不重复触发）。
func (e *CombatEngine) b03L04PostCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil {
		return
	}
	switch sk.OverviewID {
	case l04BunnyS1:
		e.l04BunnyS1PostLocked(actor, sk, targets, res)
	case l04BunnyWeekS1:
		e.l04BunnyWeekS1PostLocked(actor, sk, targets)
	case l04BunnyS3, l04BunnyS3Aw:
		count := 1
		if sk.OverviewID == l04BunnyS3Aw {
			count = 2 // 觉醒版原文「解除目标 2 个增益状态」
		}
		for _, t := range targets {
			if t == nil || t.IsDead {
				continue
			}
			e.ExecuteDispelLocked(t, 1, count)
		}
	case l04ShionS1:
		// 「自身处于增益状态时，击退目标行动条 10%」。
		if l04GainBuffCount(actor) <= 0 {
			return
		}
		for _, t := range targets {
			if t == nil || t.IsDead {
				continue
			}
			e.addProceedingLocked(t, -l04ShionKnockPct)
		}
	}
	// B03-G04（t23）：15006613/614「自身使用单体攻击后〈暴击伤害上升〉/群体攻击后〈攻击力上升〉，
	// 持续 1 回合」——判据与状态名来自持有者自有技能原文，单/群用本次施放的真实目标数。
	e.b03L04XindiPostAttackLocked(actor, sk)
}

// l04BunnyS1PostLocked 15006901：解除 1 个增益（原文概率）+ 50% 概率「决斗狂热」追击 1 次。
//
// 追击伤害的落地：引擎没有独立的「追击段」扣血通道（t60 队列只产演出 stage，
// 追加段由结算处统一扣血），因此这里按 bossChaseLocked 的同一条最小序列落地
// （护盾吸收 → 掉血 → 死亡登记 → 追加一条 TargetHit），并把它挂在同一次施放里。
func (e *CombatEngine) l04BunnyS1PostLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if len(targets) == 0 {
		return
	}
	prob := l04PickI(l04BunnyDispelProb, sk.SkillLevel)
	for _, t := range targets {
		if t == nil {
			continue
		}
		if !t.IsDead && prob > 0 && e.rollActiveBuffProbabilityLocked(t, prob, "l04:bunny:s1:dispel", uint16(t.Position)) {
			e.ExecuteDispelLocked(t, 1, 1)
		}
		if !t16IsDuelCarrier(actor) {
			continue
		}
		chaseTarget := t
		if chaseTarget.IsDead {
			foes := e.t47LivingFoesLocked(actor)
			if len(foes) == 0 {
				continue
			}
			chaseTarget = foes[e.rollUniformIndexLocked(actor, int32(len(foes)), SkillFWRollAxisTargetSelection, "l04:bunny:s1:chase-retarget", "l04:bunny:s1:chase-retarget", 0)]
		}
		if !e.rollActiveBuffProbabilityLocked(chaseTarget, l04BunnyChaseProb, "l04:bunny:s1:chase", uint16(chaseTarget.Position)) {
			continue
		}
		// B03-G04（t25）：追击是「决斗狂热」三来源之一（专武 912/913 +10%、914 +20%）。
		out, ok := e.l04DuelStrikeLocked(actor, chaseTarget, l04DuelSrcChase)
		if !ok || out.Dmg <= 0 {
			continue
		}
		e.l04ApplyExtraHitOutcomeLocked(actor, chaseTarget, out)
		res.TargetHits = append(res.TargetHits, TargetHit{
			PosIndex:    chaseTarget.Position,
			DmgType:     out.DmgType,
			DamageValue: out.Dmg,
			FinalHp:     chaseTarget.HP,
			FinalShield: chaseTarget.Shield,
			SegCount:    1,
			SegValues:   []int32{out.Dmg},
			MainTarget:  false,
			Side:        chaseTarget.Side,
			IsDead:      chaseTarget.IsDead,
		})
	}
}

// l04BunnyWeekS1PostLocked 15006905：只把 50%「决斗狂热」追击排入真实 t60 反应列。
// 该记录在 t60 结算前不是已发生命中，因此绝不提前写入 res.TargetHits。
func (e *CombatEngine) l04BunnyWeekS1PostLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if len(targets) == 0 {
		return
	}
	prob := l04PickI(l04BunnyDispelProb, sk.SkillLevel)
	var chaseTarget *CombatFighter
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if chaseTarget == nil {
			chaseTarget = t
		}
		if prob > 0 && e.rollActiveBuffProbabilityLocked(t, prob, "l04:bunnyweek:s1:dispel", uint16(t.Position)) {
			e.ExecuteDispelLocked(t, 1, 1)
		}
	}
	if chaseTarget == nil {
		foes := e.t47LivingFoesLocked(actor)
		if len(foes) > 0 {
			chaseTarget = foes[e.rollUniformIndexLocked(actor, int32(len(foes)), SkillFWRollAxisTargetSelection, "l04:bunnyweek:s1:chase-retarget", "l04:bunnyweek:s1:chase-retarget", 0)]
		}
	}
	if chaseTarget == nil || !t16IsDuelCarrier(actor) || !e.rollActiveBuffProbabilityLocked(chaseTarget, l04BunnyChaseProb, "l04:bunnyweek:s1:chase", uint16(chaseTarget.Position)) {
		return
	}
	out, ok := e.l04DuelStrikeLocked(actor, chaseTarget, l04DuelSrcChase)
	if !ok || out.Dmg <= 0 {
		return
	}
	e.l04QueueDuelReactionLocked(actor, chaseTarget, 3, out)
}

// l04ApplyExtraHitLocked 把一笔追加伤害落到目标身上（护盾吸收 → 掉血 → 死亡登记）。
// 序列与主循环（engine_skill.go 的护盾/掉血/死亡点）同源，但不重复主循环的
// 逐段乘区与状态机：追加伤害的数值已经由 singleHitDamageLocked 算好。
func (e *CombatEngine) l04ApplyExtraHitLocked(actor, target *CombatFighter, dmg int32) {
	e.l04ApplyExtraHitOutcomeLocked(actor, target, singleHitOutcome{Dmg: dmg, DmgType: DmgTypeOrdinary})
}

func (e *CombatEngine) l04ApplyExtraHitOutcomeLocked(actor, target *CombatFighter, out singleHitOutcome) {
	if e == nil || target == nil || target.IsDead || out.Dmg <= 0 {
		return
	}
	dmgType := out.DmgType
	if dmgType <= 0 {
		dmgType = DmgTypeOrdinary
	}
	if e.damageNullifiedLocked(target) || e.supportDamageImmuneLocked(target) {
		return
	}
	shieldAbsorb, dmg := e.absorbShieldLocked(target, out.Dmg, "b03_aux")
	if dmg <= 0 {
		if shieldAbsorb > 0 {
			damageTrace{
				Engine: e, Source: "b03_aux", Target: target, DmgType: dmgType,
				ShieldAbsorb: shieldAbsorb, HpBefore: target.HP, HpAfter: target.HP,
			}.emit()
		}
		return
	}
	hpBefore := target.HP
	target.HP = settleDamage(target.HP, dmg).After
	if target.HP == 0 {
		target.IsDead = true
		counted := e.registerKillLocked(target, true)
		e.finishDeathLocked(target, true, counted)
	}
	damageTrace{
		Engine: e, Source: "b03_aux", Target: target, DmgType: dmgType,
		ShieldAbsorb: shieldAbsorb, HpBefore: hpBefore, HpAfter: target.HP,
	}.emit()
}

// l04VicS1IsTwoTargetCast 判定 15007001「以黑月之名」本次施放是否为 2 体分支（非反击）。
// P2-D1：prepareCastSelectBranchLocked 选支（11007020..26 vs 11007010..16）与
// prepareCastResolveTargetsLocked 扩目标（l04VicS1Targets）唯一共源本函数。
func l04VicS1IsTwoTargetCast(e *CombatEngine, sk *CombatSkill) bool {
	return sk != nil && sk.OverviewID == l04VicS1 && (e == nil || !e.executingCounter)
}

// l04VicS1Targets 15007001「自身行动时，「以黑月之名」变为 2 体攻击」。
//
// 目标数由原文决定（配表 targetNum=1）：保留引擎已选定的目标为主目标，按站位顺序
// 补一名存活敌方；不足 2 名时保持原样（不造目标）。
func l04VicS1Targets(pool map[int32]*CombatFighter, chosen []*CombatFighter) []*CombatFighter {
	if len(chosen) != 1 || chosen[0] == nil {
		return chosen
	}
	if len(pool) == 0 {
		return chosen
	}
	main := chosen[0]
	for _, pos := range SortedAlivePositions(pool) {
		f := pool[pos]
		if f == nil || f.IsDead || f == main {
			continue
		}
		return []*CombatFighter{main, f}
	}
	return chosen
}

// A9「场上有可作为攻击目标的己方目标存在时，不会被敌方指定为攻击目标」在本组的载体技能。
// 既有 t245BodyClauses 的名单门是 t124IsSkill221（只有 15022102/205/206），黑月骑士的
// 15007002/15007011 不在其内，因此这里按同一句原文自建解析器（不冒充 t245 的名单）。
var (
	l04NoDesignationIDs = map[int32]bool{
		15007002: true,
		15007011: true, // 专武变体 Lv1（EW_skillChange_15007011）
		15007012: true, // 专武变体 Lv10
		15007013: true, // 专武变体 Lv20
		15007014: true, // 专武变体 Lv30
	}
	reL04NoDesignation = regexp.MustCompile("场上有可作为攻击目标的己方目标存在时[，,]?\\s*不会被敌方指定为攻击目标")
)

// l04NoDesignation 该单位是否持有 A9 本体句（只读原文，技能等级决定能读到哪一级文案）。
func l04NoDesignation(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, sk := range f.Skills {
		if sk == nil || !l04NoDesignationIDs[sk.OverviewID] {
			continue
		}
		for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
			if reL04NoDesignation.MatchString(text) {
				return true
			}
		}
	}
	return false
}

// l04FilterNoDesignation 把 A9 持有者从**可指定**候选里剔除。
// 条件不成立（除它以外没有可被攻击的己方目标）时原样返回 —— 与 t245DesignationPoolLocked
// 同一口径（原文「场上有可作为攻击目标的己方目标存在时」）。
func l04FilterNoDesignation(pool map[int32]*CombatFighter) map[int32]*CombatFighter {
	if len(pool) == 0 {
		return pool
	}
	others := 0
	for _, f := range pool {
		if f != nil && !f.IsDead && !l04NoDesignation(f) {
			others++
		}
	}
	if others == 0 {
		return pool
	}
	out := make(map[int32]*CombatFighter, len(pool))
	for pos, f := range pool {
		if f == nil || l04NoDesignation(f) {
			continue
		}
		out[pos] = f
	}
	if len(out) == 0 {
		return pool
	}
	return out
}

// b03L04DesignationPool 敌方「指定目标」候选池过 A9 门（15007002/15007011）。
// 只对**指定型**（targetAmount>0）技能生效：群体技不是「指定」，落点不受影响。
func (e *CombatEngine) b03L04DesignationPool(pool map[int32]*CombatFighter, amount int32) map[int32]*CombatFighter {
	if e == nil || amount <= 0 {
		return pool
	}
	// 221 族（镜丝缠 15022102/205/206）的同一句由 t245 的既有实现消费，先过它再过本组门。
	return l04FilterNoDesignation(e.t245DesignationPoolLocked(pool))
}

// b03L04PostMorphLocked 切换形态技能的收尾（特殊技分支调用；常规伤害路径不经过这里）。
//
// 原文（I18n Skilloverview_lvNDesc_15006602/605/607/608/611 首行）：
//
//	15006602/605「在攻城形态和特种形态之间切换，并获得〈追加回合〉。」
//	15006607/608/611「…切换，延长所有增益 1 回合，并获得〈追加回合〉。」
//
// 顺序按原文：先延长增益，再获得追加回合。引擎的特殊技分支此前既不延长也不入队，
// 形态切换后直接进 StateTurnEnd，等于丢掉原文的追加回合。
func (e *CombatEngine) b03L04PostMorphLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || actor.IsDead {
		return
	}
	// B03-G04（t23）：判据由 id 名单改为原文首句「在攻城形态和特种形态之间切换」，
	// 因此 t5 的 602/605/607/608/611 与专武 10/20/30 级 612/613/614、互斥形态 621..624 全部可达。
	if !l04TextHas(sk, "在攻城形态和特种形态之间切换") {
		return
	}
	// B03-G04（t23）：判据由 id 名单改为原文（「延长所有增益 N 回合」），因此 15006607/
	// 15006611/612/613/614 与互斥形态 621..624 自动同口径生效。
	if l04TextHas(sk, "延长所有增益") {
		// 原文顺序：先「延长所有增益 1 回合」，**之后**才赋予〈免疫〉（15006611）。
		// 本技能 Desc2 自己刚赋予的状态不参与本次延长，否则会把 2 回合的〈免疫〉延长成 3 回合。
		e.l04ExtendOwnGainBuffsLocked(actor, 1, l04OwnDesc2States(sk))
	}
	e.queueExtraTurnLocked(actor)
}

// l04ExtendOwnGainBuffsLocked 把自身全部「增益状态」延长 turns 回合（永久被动不动）。
// 计数口径与 l04GainBuffCount 同源（BuffstateData.bsType==1、Duration>0）。
func (e *CombatEngine) l04ExtendOwnGainBuffsLocked(f *CombatFighter, turns int32, skip map[int32]bool) {
	if e == nil || f == nil || f.IsDead || turns <= 0 {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if skip[b.StateID] {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || st.Type != 1 {
			continue
		}
		b.Duration += turns
	}
	// 段后状态快照重算：延长的 Duration 要随 stagePostStates 下发，客户端图标倒计时才会变。
	e.refreshStagePostStatesLocked()
}

// ---------------------------------------------------------------------------
// B03-G04 续接（t12）：战斗开始子句 + 专武变体（15007311）的监听面
// ---------------------------------------------------------------------------

// b03L04OnBattleStartLocked 本组战斗开始入口（由 applyBattleStartPassivesCore 末尾调用）。
//
// 只处理原文明确写「战斗开始时…自身…」的两条子句，不碰任何装备/军衔/额外被动层。
func (e *CombatEngine) b03L04OnBattleStartLocked() {
	if e == nil || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead {
				continue
			}
			e.b03L04BattleStartFighterLocked(f)
		}
	}
}

// b03L04BattleStartFighterLocked 单个单位的战斗开始子句。
func (e *CombatEngine) b03L04BattleStartFighterLocked(f *CombatFighter) {
	if f == nil || f.IsDead {
		return
	}
	// B03-G04（t23，文本驱动替代 t12 的 id 门）：15007011/712/713 原文「战斗开始时，自身叠加
	// 1 层被动属性提升，仅能生效一次」，15007014 是「叠加 3 层」——层数与攻防/暴伤百分比
	// 全部按**该持有者自有技能该等级原文**解析，因此四档各自生效、互不套用首级常量。
	// 「仅能生效一次」 ⇒ 用 max 幂等：重复调用（LoadBattle/重挂）不会越叠越多。
	if sk := l04OwnedSkillByText(f, "战斗开始时，自身叠加"); sk != nil {
		text := t226Joined(sk.OverviewID, sk.SkillLevel)
		if m := reL04StartStack.FindStringSubmatch(text); m != nil {
			if n := parseT12Int(m[1], 0); n > 0 && f.T226DownStatStacks < n {
				f.T226DownStatStacks = n
			}
		}
		if m := reL04DownStack.FindStringSubmatch(text); m != nil {
			if p, err := strconv.ParseFloat(m[1], 64); err == nil && p > 0 {
				f.T226DownStatPct = p / 100.0
			}
			if m[2] != "" {
				if p, err := strconv.ParseFloat(m[2], 64); err == nil && p > 0 {
					f.T226DownCritDmgPct = p / 100.0
				}
			}
		}
	}
	// 15007311/712/713/714：「获得被动：战斗开始时赋予自身〈隐匿〉状态，持续 N 回合」。
	// 状态行与回合都来自原文/配置（t317StateIDsForName），不写死。
	if sk := l04OwnedSkillByText(f, "战斗开始时赋予自身"); sk != nil {
		if dur := l04NamedDuration(sk, "隐匿"); dur > 0 {
			e.l04GrantHiddenLocked(f, dur)
		}
	}
}

// l04OwnDesc2States 本技能本等级 Desc2 的 state 集合。
//
// 用途：形态技能的原文顺序是「延长所有增益 → 之后赋予〈免疫〉」，因此本次施放自己
// 刚赋予的状态不得被本次延长（15006611 实例：免疫 2 回合被延长成 3 回合即时序错误）。
func l04OwnDesc2States(sk *CombatSkill) map[int32]bool {
	out := make(map[int32]bool, 4)
	if sk == nil {
		return out
	}
	for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if sp.StateID > 0 {
			out[sp.StateID] = true
		}
	}
	return out
}

// l04GrantHiddenLocked 按状态名解析真实 Buffstate 代表行并授予自身〈隐匿〉。
// 状态 id 走 t317StateIDsForName（配置解析，不是写死/猜 UI id）；已有同名状态时幂等跳过。
func (e *CombatEngine) l04GrantHiddenLocked(f *CombatFighter, dur int32) {
	if e == nil || f == nil || f.IsDead || dur <= 0 {
		return
	}
	ids := t317StateIDsForName("隐匿")
	if len(ids) == 0 {
		return
	}
	stateID := ids[0]
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration > 0 {
			return
		}
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return
	}
	spec.SourceSide = f.Side
	spec.SourcePos = f.Position
	spec.Label = "b03l04:hidden"
	e.applyBuffLocked(f.Side, f.Position, spec)
}

// ---------------------------------------------------------------------------
// B03-G04 续接（t16）：已证闪避事件的后置消费者（15006702 守护者被动）
// ---------------------------------------------------------------------------
//
// 原文（I18n 精确级 L1–L4 逐级实查，本 lane out/i18n_lane04_raw.txt）：
//
//	「自身 回避率 提高 35/40/45/50% 。回避成功时，赋予自身〈隐匿〉状态，持续 1 回合，
//	  并减少自身技能冷却时间 1 回合。」
//
// 可定 / 不可定分开（依据公共专题 shared/ATTACK_RESOLUTION.md，t13 一次取证）：
//   - 可定（本节实现）：**回避成功之后**的两个后置效果——隐匿 + 自身全技能 CD-1。
//     触发点只用已证的**真实闪避事件**：t117 必定闪避（bsInfluence 5052，float 文案
//     「必闪」，专题 §1.2）在 engine_skill.go 消费一个实例的那一瞬，是 Go 里唯一已证的
//     「整次攻击被闪避」事实；普攻/技能同一条主链，不另建判定入口（专题 §4 归属钩子）。
//   - 不可定（partial，不实现）：回避率 +35~50% 的检定公式。专题 §3-1/§3-2 明确缺
//     「攻击命中/回避检定公式与单位换算」「回避检定时点与语义」，故**不掷骰、不设默认
//     命中率、不把 Acc/Res 混入攻击判定**（专题 §2：Acc/Res 是 debuff 口径）。
//     15006702 无 Desc2、无 lvNPassive（query_config 实查）⇒ 这 35% 也没有状态载体，
//     不能靠「Desc2 通用管线」假装已消费。
//   - 5054（float「替罪羊」）机制未证（专题 §1.2）。本组**不**沿用 5052/5054 并组假设，
//     只认 5052 这一条已证「必闪」；5054 保留 partial，不冒领为「回避成功」。

const l04ConnorPassive int32 = 15006702

var (
	// reL04ConnorHidden 原文「赋予自身〈隐匿〉状态，持续 N 回合」。
	reL04ConnorHidden = regexp.MustCompile("〈隐匿〉\\s*状态\\s*[，,]?\\s*持续\\s*([0-9]+)\\s*回合")
	// reL04ConnorCD 原文「减少自身技能冷却时间 N 回合」。
	reL04ConnorCD = regexp.MustCompile("减少自身技能冷却时间\\s*([0-9]+)\\s*回合")
)

// l04ConnorClauseFor 取该被动该等级原文里的（隐匿持续回合, CD 减少回合）。
// 逐级数值一律来自原文，不写死；解析失败返回 ok=false（fail-closed，不猜默认值）。
func l04ConnorClauseFor(ovID, level int32) (hidden int32, cd int32, ok bool) {
	for _, text := range t144ExactTexts(ovID, level) {
		hm := reL04ConnorHidden.FindStringSubmatch(text)
		cm := reL04ConnorCD.FindStringSubmatch(text)
		if hm == nil || cm == nil {
			continue
		}
		h, err1 := strconv.Atoi(hm[1])
		c, err2 := strconv.Atoi(cm[1])
		if err1 != nil || err2 != nil || h <= 0 || c <= 0 {
			continue
		}
		return int32(h), int32(c), true
	}
	return 0, 0, false
}

// b03L04OnProvenDodgeLocked 已证必定闪避（5052）或自然回避（influence==0，由自然闪避/偏斜路径触发）发生时的后置消费者。
//
// 只认已证的「必闪」5052 与自然回避 0；5054 原文 float 是「替罪羊」（专题 §1.2），机制未证，继续拦截。
func (e *CombatEngine) b03L04OnProvenDodgeLocked(defender *CombatFighter, influence int32, res *SkillExecutionResult) {
	if e == nil || defender == nil || res == nil || defender.IsDead {
		return
	}
	if influence != 0 && influence != BuffInfluenceGuaranteedDodge52 {
		return
	}
	if e.passivesDisabled || e.fighterHasPassiveLockLocked(defender) {
		return
	}
	sk := t12SkillByOverview(defender, l04ConnorPassive)
	if sk == nil {
		return
	}
	hidden, cd, ok := l04ConnorClauseFor(l04ConnorPassive, sk.SkillLevel)
	if !ok {
		return
	}
	e.l04GrantHiddenLocked(defender, hidden)
	e.l04ReduceAllOwnCDLocked(defender, cd, res)
}

// l04ReduceAllOwnCDLocked 自身全部非被动槽冷却 -n（下限 0），只把**真的变了**的槽按
// 6018 cdlist 条目下发（与 crit_cd_t213 的「减少自身全部技能 N 回合冷却时间」同口径：
// pos=站位口径的 buildCdlistEntry + 同 skillovid 先到先得去重；本就在 0 的槽跳过、不银行化）。
func (e *CombatEngine) l04ReduceAllOwnCDLocked(f *CombatFighter, n int32, res *SkillExecutionResult) {
	if e == nil || f == nil || res == nil || n <= 0 {
		return
	}
	changed := make([]*CombatSkill, 0, len(f.Skills))
	for _, slot := range f.Skills {
		if slot == nil || slot.IsPassive || slot.CurrentCD <= 0 {
			continue
		}
		slot.CurrentCD -= n
		if slot.CurrentCD < 0 {
			slot.CurrentCD = 0
		}
		changed = append(changed, slot)
	}
	if len(changed) == 0 {
		return
	}
	f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	for _, slot := range changed {
		if critCooldownAlreadyQueued(res, slot.OverviewID) {
			continue
		}
		if entry := buildCdlistEntry(f, slot, e.Players, e.Enemies); entry != nil {
			res.CooldownUpdates = append(res.CooldownUpdates, entry)
		}
	}
}

// guaranteedDodgeInfluenceLocked 取目标身上第一个必定闪避实例的 bsInfluence
// （识别只看 bsInfluence，不看 buffItemShow，与 t117 一致）；无实例 ok=false。
// 调用方必须持有 e.mu。
func (e *CombatEngine) guaranteedDodgeInfluenceLocked(f *CombatFighter) (int32, bool) {
	if f == nil || e == nil {
		return 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, false
	}
	idx := e.guaranteedDodgeIndexLocked(f)
	if idx < 0 || int(idx) >= len(f.Buffs) {
		return 0, false
	}
	b := f.Buffs[idx]
	if b == nil {
		return 0, false
	}
	st, ok := mgr.GetBuffState(b.StateID)
	if !ok || st == nil {
		return 0, false
	}
	return st.Influence, true
}
