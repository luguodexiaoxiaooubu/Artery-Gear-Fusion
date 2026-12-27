package combat

// B03-G06（lane06）五位战姬的原证已知消费者：10000082 裂爪秃鹫康德尔 /
// 10000085 火之魔法少女佩蕾 / 10000086 樱之魔法少女小町 / 10000094 绿辉骑士安杰丽卡 /
// 10000090 苍蓝明星希里乌斯。
//
// 归属集合（skillInfo + 觉醒替换 + 专武链，逐条证据见 lane06 REPORT §1）：
//   10000082: 15008201/15008202/15008203 + 觉醒 15008204（S2 位）
//   10000085: 15008501/15008502（被动位）/15008503 + 觉醒 15008504（S3 位）
//   10000086: 15008601/15008602/15008603 + 觉醒 15008604（S2 位）
//   10000094: 15009401/15009402/15009403 + 觉醒 15009404（S2 位）
//   10000090: 15009001/15009002/15009003 + 觉醒 15009004（S3 位）+ 专武 1090 链
//             15009011(专武1)→15009012(专武10)→15009013(专武20)→15009014(专武30)
// 航点（15008281-285 / 15008581-584 / 15009081-082）与 exSkill（远征）不是玩家可达战斗
// 归属，不计入本表，理由见报告。
//
// 本文件只补「通用链覆盖不到」且原文明确的子句。数值/概率/回合一律按当级精确原文
// （t144ExactTexts：JSON 未掩码原文在前、I18n 精确键原文在后），缺级/缺句一律 fail-closed。
// 状态 id 不写死，全部由 Desc2 的 itemshow 行反查（representativeStateForItemShowWithHint）。
//
// 接线点（行号指本 lane 生产源）：
//   active_buffs.go   spec 链尾（b02L06NarrowSpecs 之后） → b03L06NarrowSpecs
//   active_buffs.go   非 debuff 收件人链尾               → b03L06AllyWideRecipients
//   engine_skill.go   属性关系链（b02L05CounterElement 之后）→ b03L06CounterElement
//   engine_skill.go   逐目标乘区（b02L05TargetLostHPMul 之后）→ b03L06SpeedPctMul / b03L06SpeedDiffMul
//   engine_skill.go   伤害后（applyTextDamageHealLocked 之后）→ b03L06AllyWideHealLocked
//                                                            b03L06AngelicaS2ConditionalLocked
//                                                            b03L06AngelicaS1DispelLocked
//                                                            b03L06KomachiS1CleanseLocked
//   engine_skill.go   cpGain 之后（!isExtraAction 域）        → b03L06KandallPostCastLocked
//   engine_skill.go   t47KillFamilyLocked 之后                → b03L06SiriusKillClauseLocked
//                                                            b03L06HiddenPassiveLocked
//   engine_skill.go   t139AllyAttackAfterLocked 之后          → b03L06PerleFlameGuardOnAllyCastLocked

import (
	"log"
	"regexp"
	"strconv"
	"strings"

	"server/config"
)

// b03L06OwnedSkills 本组五位全部可达技能行（含觉醒替换版与专武链）。
var b03L06OwnedSkills = map[int32]bool{
	// 10000082 裂爪秃鹫康德尔
	15008201: true, 15008202: true, 15008203: true, 15008204: true,
	// 10000085 火之魔法少女佩蕾
	15008501: true, 15008502: true, 15008503: true, 15008504: true,
	// 10000086 樱之魔法少女小町
	15008601: true, 15008602: true, 15008603: true, 15008604: true,
	// 10000094 绿辉骑士安杰丽卡
	15009401: true, 15009402: true, 15009403: true, 15009404: true,
	// 10000090 苍蓝明星希里乌斯（含专武链）
	15009001: true, 15009002: true, 15009003: true, 15009004: true,
	15009011: true, 15009012: true, 15009013: true, 15009014: true,
}

// 本组涉及的 Desc2 itemshow 行（SkilloverviewData.lvNDesc2 原值，不是状态号）。
const (
	b03L06ItemDefDown int32 = 50999202 // 〈防御力下降〉
	b03L06ItemSpdUp   int32 = 50999009 // 〈速度上升〉
	b03L06ItemHidden  int32 = 50999505 // 〈隐匿〉
	b03L06ItemShield  int32 = 50999701 // 〈防护罩〉
)

const (
	b03L06KandallS1    int32 = 15008201
	b03L06PerleS2      int32 = 15008502
	b03L06PerleS3      int32 = 15008503
	b03L06PerleS3Awake int32 = 15008504
	b03L06KomachiS1    int32 = 15008601
	b03L06AngelS1      int32 = 15009401
	b03L06AngelS2      int32 = 15009402
	b03L06AngelS2Awake int32 = 15009404
	b03L06SiriusS1     int32 = 15009001
	b03L06SiriusS3W1   int32 = 15009011
	b03L06SiriusS3W10  int32 = 15009012
	b03L06SiriusS3W20  int32 = 15009013
	b03L06SiriusS3W30  int32 = 15009014
)

var (
	// 15008201「攻击产生暴击时，额外获得 N 点能量值」
	reB03L06KandallCritCP = regexp.MustCompile("攻击产生暴击时，额外获得\\s*(\\d+)\\s*点能量值")
	// 15008201「…并追加使用 「罪孽裁决」 进行追加攻击」
	reB03L06KandallFullCast = regexp.MustCompile("追加使用\\s*「\\s*([^」]{1,16}?)\\s*」")
	// 15008502「有 N% 几率对减益状态最多的我方目标释放 「火焰庇护」」
	reB03L06PerleProb = regexp.MustCompile("有\\s*(\\d+)\\s*%\\s*几率对减益状态最多的我方目标释放")
	// 15008502「「火焰庇护」 ：清除 N 个减益状态」
	reB03L06PerleCount = regexp.MustCompile("清除\\s*(\\d+)\\s*个减益状态")
	// 15008503/504「为我方全体目标恢复 N% 受治疗目标最大生命值的血量」（存在性闸门）
	reB03L06HealAllAllies = regexp.MustCompile("为我方全体目标恢复\\s*[0-9]+(?:\\.[0-9]+)?\\s*%\\s*受治疗目标最大生命值的血量")
	// 15008504「并为我方全体目标赋予〈速度上升〉状态，持续 N 回合」
	reB03L06SpdUpAllAllies = regexp.MustCompile("为我方全体目标赋予〈?\\s*速度上升\\s*〉?状态，持续\\s*(\\d+)\\s*回合")
	// 15008601「有 N% 的概率，为随机 M 名具有减益状态的己方目标清除 K 个减益状态」
	reB03L06KomachiCleanse = regexp.MustCompile("有\\s*(\\d+)\\s*%\\s*的概率，为随机\\s*(\\d+)\\s*名具有减益状态的己方目标清除\\s*(\\d+)\\s*个减益状态")
	// 15009401「有 N% 的概率解除目标 K 个增益状态」
	reB03L06AngelDispel = regexp.MustCompile("有\\s*(\\d+)\\s*%\\s*的概率解除目标\\s*(\\d+)\\s*个增益状态")
	// 15009402/404「目标生命值一半以上时，对目标造成〈防御力下降〉状态，持续 N 回合」
	reB03L06AngelDefDownDur = regexp.MustCompile("目标生命值一半以上时，对目标造成〈?\\s*防御力下降\\s*〉?状态，持续\\s*(\\d+)\\s*回合")
	// 15009402/404「目标生命值一半以下时，击退目标行动条 N%」
	reB03L06AngelLowKnock = regexp.MustCompile("目标生命值一半以下时，击退目标行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// 15009004/911-914「本次攻击会以克制目标的属性进行判定」
	reB03L06CounterElement = regexp.MustCompile("本次攻击会以克制目标的属性进行判定")
	// 15009011-914「自身速度每比目标高 N 点，额外提高 M% 伤害」
	reB03L06SpeedDiff = regexp.MustCompile("自身速度每比目标高\\s*(\\d+)\\s*点，额外提高\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*伤害")
	// 15009011-914「自身每 N 点速度，提高 M% 伤害」（专武链自身档，基座由 StatScale 通道生效）
	reB03L06SpeedPerPoint = regexp.MustCompile("自身每\\s*(\\d+)\\s*点速度，提高\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*伤害")
	// 15009012/913/914「赋予除自身外全体己方目标〈速度上升〉状态，持续 N 回合」
	reB03L06SpdUpOtherAllies = regexp.MustCompile("赋予除自身外全体己方目标〈?\\s*速度上升\\s*〉?状态，持续\\s*(\\d+)\\s*回合")
	// 15009013/914「攻击后若有敌方目标死亡，则赋予自身〈隐匿〉状态，持续 N 回合，该效果每 M 回合可触发 K 次」
	reB03L06HiddenPassive = regexp.MustCompile("攻击后若有敌方目标死亡，则赋予自身〈?\\s*隐匿\\s*〉?状态，持续\\s*(\\d+)\\s*回合，该效果每\\s*(\\d+)\\s*回合可触发\\s*(\\d+)\\s*次")
	// 15009014「并赋予自身 N% 攻击力的<防护罩状态>，持续 M 回合」
	// 注意 <防护罩状态> 是配表富文本标签，t144 已剥标签（原文里该名字消失），因此模板只锚定
	// 「N% 攻击力的 … 持续 M 回合」，不依赖被打掉的名字。
	reB03L06ShieldSelf = regexp.MustCompile("赋予自身\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%\\s*攻击力的[^。\\n]{0,14}?持续\\s*(\\d+)\\s*回合")
)

// b03L06BoolPtr 供 representativeStateForItemShowWithHint 的 want 参数。
func b03L06BoolPtr(v bool) *bool { return &v }

// b03L06StateID 由 Desc2 itemshow 行反查状态 id（不写死状态号）。
//
// 一级：representativeStateForItemShowWithHint 按走向取代表状态；
// 二级（护盾族专用，hint 缺失时上面会返回 ok=false）：扫本组技能该 itemshow 的 Desc2 载荷，
// 取同 itemshow 的 StateID——两者都是配表口径，不含猜测。
func b03L06StateID(itemShow int32, wantDebuff bool) (int32, bool) {
	if st, _, ok := representativeStateForItemShowWithHint(itemShow, b03L06BoolPtr(wantDebuff)); ok && st > 0 {
		return st, true
	}
	for id := range b03L06OwnedSkills {
		for lv := int32(1); lv <= 8; lv++ {
			for _, sp := range ActiveBuffSpecsForSkill(id, lv) {
				if sp.ItemShowID == itemShow && sp.StateID > 0 && sp.IsDebuff == wantDebuff {
					return sp.StateID, true
				}
			}
		}
	}
	return 0, false
}

// b03L06HasSpdUp 判定单位是否带有任意来源的有效〈速度上升〉增益（HERO-P1-16：
// 兼容 buffItemShow==50999009 或 bsInfluence==9，而非仅认单一 stateID 40102114）。
func b03L06HasSpdUp(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		if mgr != nil {
			if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && (st.ItemShow == b03L06ItemSpdUp || st.Influence == 9) {
				return true
			}
		}
	}
	return false
}

// b03L06HasState 单位身上是否有该状态（仍在计时）。
func b03L06HasState(f *CombatFighter, stateID int32) bool {
	return fighterHasActiveState(f, stateID)
}

// b03L06Match 在本组技能该等级的精确原文里匹配 re（非本组技能一律不读）。
func b03L06Match(ovID, level int32, re *regexp.Regexp) ([]string, bool) {
	if !b03L06OwnedSkills[ovID] || level <= 0 {
		return nil, false
	}
	return t12Match(ovID, level, re)
}

// b03L06HasClause 该技能该级精确原文里是否存在该句（存在性闸门，不做数值解析）。
func b03L06HasClause(ovID, level int32, re *regexp.Regexp) bool {
	_, ok := b03L06Match(ovID, level, re)
	return ok
}

// b03L06Atoi 解析十进制整数（失败 0）。
func b03L06Atoi(s string) int32 {
	v, err := strconv.ParseInt(strings.TrimSpace(s), 10, 32)
	if err != nil {
		return 0
	}
	return int32(v)
}

// b03L06Atof 解析十进制小数（失败 0）。
func b03L06Atof(s string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0
	}
	return v
}

// b03L06MatchInt 取第 1 个捕获组为 int32（越界/缺失 fail-closed）。
func b03L06MatchInt(sk *CombatSkill, re *regexp.Regexp, max int32) (int32, bool) {
	if sk == nil {
		return 0, false
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, re)
	if !ok {
		return 0, false
	}
	v := b03L06Atoi(m[1])
	if v <= 0 || v > max {
		return 0, false
	}
	return v, true
}

// b03L06NameMatches 原文引号里的技能名与配表 skillName 是否同一技能（归一化精确比较，
// 与 t50 同口径：只做空白归一，不做前缀/包含匹配）。
func b03L06NameMatches(quoted, skillName string) bool {
	q := config.NormalizeSkillName(quoted)
	if q == "" {
		return false
	}
	return q == config.NormalizeSkillName(skillName)
}

// b03L06SkillSlotByName 在持有者技能表里按「原文引号里的技能名」定位槽位；
// 定位不到（未装该技能/名字不符）⇒ ok=false，调用方 fail-closed（不猜 id）。
func b03L06SkillSlotByName(f *CombatFighter, quotedName string) (*CombatSkill, int32, bool) {
	if f == nil || quotedName == "" {
		return nil, 0, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil, 0, false
	}
	candidates := map[int32]bool{}
	for _, id := range mgr.SkillIDsByExactName(quotedName) {
		candidates[id] = true
	}
	for _, slot := range sortedSkillSlots(f) {
		sk := f.Skills[slot]
		if sk == nil || sk.IsPassive || !candidates[sk.OverviewID] {
			continue
		}
		if ov, ok := mgr.GetSkillOverview(sk.OverviewID); ok && ov != nil && b03L06NameMatches(quotedName, ov.SkillName) {
			return sk, slot, true
		}
	}
	return nil, 0, false
}

// ---------------------------------------------------------------------------
// A. spec 收窄：把「条件子句 / 击杀子句」从常规 Desc2 落子里摘掉（由下方显式授予）
// ---------------------------------------------------------------------------

// b03L06NarrowSpecs 在通用 Desc2 落子之前按原文收窄本组技能的状态载荷。
//
//	15009001「自身处于〈速度上升〉状态时，对目标造成〈防御力下降〉状态，持续 2 回合」
//	         ⇒ 无〈速度上升〉时不挂〈防御力下降〉（Desc2 是无条件载荷 p100 d2）。
//	15009402/404「目标生命值一半以上时…〈防御力下降〉；一半以下时击退行动条 N%」
//	         ⇒ 逐目标按血量裁决，见 b03L06AngelicaS2ConditionalLocked。
//	15009012/913/914 的〈速度上升〉〈隐匿〉〈防护罩〉属「击杀目标时…」「获得被动能力…」子句
//	         ⇒ 常规落子摘除，由 b03L06SiriusKillClauseLocked / b03L06HiddenPassiveLocked 授予。
func b03L06NarrowSpecs(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if sk == nil || len(specs) == 0 || !b03L06OwnedSkills[sk.OverviewID] {
		return specs
	}
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		switch sk.OverviewID {
		case b03L06SiriusS1:
			if sp.ItemShowID == b03L06ItemDefDown && !b03L06HasSpdUp(actor) {
				continue
			}
		case b03L06AngelS2, b03L06AngelS2Awake:
			if sp.ItemShowID == b03L06ItemDefDown {
				continue
			}
		case b03L06SiriusS3W10, b03L06SiriusS3W20, b03L06SiriusS3W30:
			if sp.ItemShowID == b03L06ItemSpdUp || sp.ItemShowID == b03L06ItemHidden || sp.ItemShowID == b03L06ItemShield {
				continue
			}
		}
		out = append(out, sp)
	}
	return out
}

// b03L06AllyWideRecipients 15008504「并为我方全体目标赋予〈速度上升〉状态，持续 2 回合」：
// 伤害技能 boxType==1 时通用口径只挂施法者，与原文「我方全体目标」不符。
// 只在原文确实写该句时接管；其余技能/条目原样返回 (nil,false)。
func b03L06AllyWideRecipients(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != b03L06PerleS3Awake {
		return nil, false
	}
	if sp.ItemShowID != b03L06ItemSpdUp || sp.IsDebuff {
		return nil, false
	}
	if !b03L06HasClause(sk.OverviewID, sk.SkillLevel, reB03L06SpdUpAllAllies) {
		return nil, false
	}
	allies := t16AllLivingAllies(e, actor)
	if len(allies) == 0 {
		return nil, false
	}
	return allies, true
}

// ---------------------------------------------------------------------------
// B. 15008503 / 15008504：伤害后为我方全体恢复生命值
// ---------------------------------------------------------------------------

// b03L06AllyWideHealLocked「对敌方全体目标造成伤害，为我方全体目标恢复 12% 受治疗目标最大
// 生命值的血量」——通用 t31 by_damage 规则表对该句式恒 miss（damageHealRulesFromText ok=false），
// 且本技能是纯伤害技（boxType=1）不受 t16 治疗作用域展开覆盖 ⇒ 实测我方 HP 一点不涨。
//
// 治疗量走既有 HealAmountForSkill（t97 已认「受治疗目标最大生命值」基准，逐级 12%/13.2%/…）；
// 落地写点、禁疗拦截、引擎受疗修正、遥测与 healHit 全部复用 t31 同一套（不新造公式与表现通道）。
func (e *CombatEngine) b03L06AllyWideHealLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead {
		return
	}
	if sk.OverviewID != b03L06PerleS3 && sk.OverviewID != b03L06PerleS3Awake {
		return
	}
	if !b03L06HasClause(sk.OverviewID, sk.SkillLevel, reB03L06HealAllAllies) {
		return
	}
	healed := 0
	for _, t := range t16AllLivingAllies(e, actor) {
		if t == nil || t.IsDead {
			continue
		}
		amt, ok := HealAmountForSkill(actor, t, sk)
		if !ok || amt <= 0 {
			continue
		}
		actual, _ := e.applyFighterHealLocked(actor, t, sk, amt, "heal")
		if actual <= 0 {
			continue
		}
		e.ensureDamageTelLocked().RecordHeal(actor, t, int64(actual))
		res.TargetHits = append(res.TargetHits, e.healHit(t, actual))
		healed++
	}
	if healed > 0 {
		log.Printf("[b03L06] 全体友方治疗 battleId=%d skill=%d lv=%d healed=%d",
			e.BattleID, sk.OverviewID, sk.SkillLevel, healed)
	}
}

// ---------------------------------------------------------------------------
// C. 15008201 康德尔：暴击额外充能 + 能量满消耗全部并追加「罪孽裁决」
// ---------------------------------------------------------------------------

// b03L06KandallPostCastLocked 15008201（L1 逐字）：
//
//	对单体敌方目标造成 106% + 4.2% 目标最大生命值的伤害，获得 20 点能量值，攻击产生暴击时，
//	额外获得 20 点能量值；攻击后若能量值充满，则消耗全部能量并追加使用「罪孽裁决」进行追加攻击。
//
// 时点：基础充能（cpGain=20/40/60）已由 engine_skill.go 通用写点完成，本函数在其之后；
// 追加施放走 executeSkillLocked(isExtraAction=true)：额外行动不再充能（15008203 原文「使用该技能
// 追加攻击时，不会获得能量值」由该守卫满足）、不写冷却、且不会再进入本函数（防递归）。
// 目标沿用本次施放已定格的 e.curTargetPos（与 t40 同源），不重新选目标。
func (e *CombatEngine) b03L06KandallPostCastLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead || sk.OverviewID != b03L06KandallS1 {
		return
	}
	if actor.BaseCP <= 0 {
		return
	}
	// 暴击额外充能：暴击事实只取本次施放的真实命中类型（dmgtype==3），绝不二次掷骰。
	if gain, ok := b03L06MatchInt(sk, reB03L06KandallCritCP, 1000); ok {
		crit := false
		for _, h := range res.TargetHits {
			if h.DmgType == DmgTypeCrit {
				crit = true
				break
			}
		}
		if crit {
			if n := e.t35AddCPLocked(actor, gain); n > 0 {
				log.Printf("[b03L06] 康德尔暴击充能 battleId=%d skill=%d gain=%d cp=%d/%d",
					e.BattleID, sk.OverviewID, n, actor.CP, actor.BaseCP)
			}
		}
	}
	// 能量充满 ⇒ 消耗全部能量并追加「罪孽裁决」。
	if actor.CP < actor.BaseCP {
		return
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06KandallFullCast)
	if !ok {
		return
	}
	quoted := m[1]
	target, slot, okSlot := b03L06SkillSlotByName(actor, quoted)
	if !okSlot || target == nil {
		// 名字定位失败不得凭空改 id（未证不猜）：只记日志，不追加。
		log.Printf("[b03L06] 15008201 追加技能名定位失败 name=%q lv=%d ⇒ 不追加", quoted, sk.SkillLevel)
		return
	}
	living := e.t35FirstLivingEnemyLocked(actor)
	if living == nil {
		return
	}
	foes := e.Enemies
	if actor.Side == SideEnemy {
		foes = e.Players
	}
	targetPos := e.curTargetPos
	if cur := foes[targetPos]; cur == nil || cur.IsDead || cur.HP <= 0 {
		targetPos = living.Position
	}
	actorRef, okRef := e.SkillFWLiveLocked().LiveActorRefLocked(actor)
	if !okRef {
		return
	}
	actor.CP = 0
	log.Printf("[b03L06] 康德尔能量充满追加 battleId=%d slot=%d ov=%d target=%d",
		e.BattleID, slot, target.OverviewID, targetPos)
	e.executeImmediateFollowUpLocked(actor, actorRef, slot, targetPos)
}

// ---------------------------------------------------------------------------
// D. 15008502 佩蕾被动：我方（含自身）释放攻击技能 ⇒ 概率对减益最多的友方「火焰庇护」
// ---------------------------------------------------------------------------

// b03L06PerleFlameGuardOnAllyCastLocked「包括自身在内的我方目标释放攻击技能时，有 30/35/40/45/50%
// 几率对减益状态最多的我方目标释放「火焰庇护」。「火焰庇护」：清除 1 个减益状态，每回合可触发 1 次。」
//
// 口径（逐条披露）：
//   - 触发者：施放者是持有者同阵营的存活单位（含持有者自身），且本次施放是攻击技能
//     （boxType==1 且非被动）——原文「释放攻击技能」；治疗/支援技不触发。
//   - 频率：每持有者每回合 1 次（t296EveryNRounds n=1，与「每回合可触发 1 次」同义）。
//   - 概率先掷、命中后才占用本回合配额：原文未写「掷空是否消耗次数」，属本实现的工程口径，
//     已在报告登记为未知。
//   - 目标：持有者同阵营中减益数最多者（并列取位置最小），无减益则不触发。
//   - 清除走既有 ExecuteDispelLocked(TargetType=2)，个数取原文（恒 1）。
func (e *CombatEngine) b03L06PerleFlameGuardOnAllyCastLocked(caster *CombatFighter, cast *CombatSkill) {
	if e == nil || caster == nil || cast == nil || caster.IsDead || e.passivesDisabled {
		return
	}
	if cast.IsPassive || cast.BoxType != 1 {
		return
	}
	team := e.teamForSideLocked(caster.Side)
	if len(team) == 0 {
		return
	}
	for _, pos := range SortedAlivePositions(team) {
		holder := team[pos]
		if holder == nil || holder.IsDead {
			continue
		}
		for _, slot := range sortedSkillSlots(holder) {
			sk := holder.Skills[slot]
			if sk == nil || sk.OverviewID != b03L06PerleS2 || sk.SkillLevel <= 0 {
				continue
			}
			prob, ok := b03L06MatchInt(sk, reB03L06PerleProb, 100)
			if !ok {
				continue
			}
			if !e.rollActiveBuffProbabilityLocked(holder, prob, "b03L06:perle:flameguard", uint16(holder.Position)) {
				continue
			}
			count, okc := b03L06MatchInt(sk, reB03L06PerleCount, 5)
			if !okc {
				count = 1
			}
			if !e.t296EveryNRounds(holder, sk.OverviewID, "flameguard", 1) {
				continue
			}
			target := b03L06MostDebuffedAlly(e, holder)
			if target == nil {
				continue
			}
			if removed := e.ExecuteDispelLocked(target, 2, int(count)); len(removed) > 0 {
				log.Printf("[b03L06] 火焰庇护 battleId=%d holder=%d caster=%d target=%d p=%d removed=%d",
					e.BattleID, holder.Position, caster.Position, target.Position, prob, len(removed))
			}
		}
	}
}

// b03L06MostDebuffedAlly 同阵营中减益状态数最多的存活单位（无减益 ⇒ nil）。
func b03L06MostDebuffedAlly(e *CombatEngine, holder *CombatFighter) *CombatFighter {
	if e == nil || holder == nil {
		return nil
	}
	team := e.teamForSideLocked(holder.Side)
	var best *CombatFighter
	var bestN int32
	for _, pos := range SortedAlivePositions(team) {
		f := team[pos]
		if f == nil || f.IsDead {
			continue
		}
		n := t35DebuffCount(f)
		if n <= 0 {
			continue
		}
		if best == nil || n > bestN {
			best, bestN = f, n
		}
	}
	return best
}

// ---------------------------------------------------------------------------
// E. 15008601 小町 S1：概率为随机 1 名带减益的己方目标清除 1 个减益
// ---------------------------------------------------------------------------

// b03L06KomachiS1CleanseLocked「对单体敌方目标造成伤害，有 75/75/75/85/100/100% 的概率，为随机 1
// 名具有减益状态的己方目标清除 1 个减益状态」。
//
// 为什么必须单独实现：通用驱散链对玩家技能只走 t67 措辞、对敌方技能走 t199；本句「清除…减益状态」
// 且作用域是「己方目标」，两条通道都不命中（实测友方身上的减益一个都没清）。t248 虽能给出
// TargetType=2/count=1，但概率被当成默认 100 且没有「随机挑 1 名带减益的友方」语义，故不复用。
func (e *CombatEngine) b03L06KomachiS1CleanseLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || sk.OverviewID != b03L06KomachiS1 || sk.SkillLevel <= 0 || actor.IsDead {
		return
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06KomachiCleanse)
	if !ok {
		return
	}
	prob := b03L06Atoi(m[1])
	names := b03L06Atoi(m[2])
	count := b03L06Atoi(m[3])
	if prob <= 0 || prob > 100 || names <= 0 || names > 5 || count <= 0 || count > 5 {
		log.Printf("[b03L06] 15008601 L%d 原文概率/个数越界 ⇒ 不净化", sk.SkillLevel)
		return
	}
	if !e.rollActiveBuffProbabilityLocked(actor, prob, "b03l06:15008601:prob", 0) {
		return
	}
	pool := make([]*CombatFighter, 0, 4)
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range SortedAlivePositions(team) {
		f := team[pos]
		if f == nil || f.IsDead {
			continue
		}
		if t35DebuffCount(f) > 0 {
			pool = append(pool, f)
		}
	}
	if len(pool) == 0 {
		return
	}
	picked := e.chooseRandomFightersLocked(pool, names, "b03l06:15008601:pick", "b03l06:15008601")
	for _, target := range picked {
		if target == nil || target.IsDead {
			continue
		}
		if removed := e.ExecuteDispelLocked(target, 2, int(count)); len(removed) > 0 {
			log.Printf("[b03L06] 小町净化 battleId=%d target=%d p=%d removed=%d",
				e.BattleID, target.Position, prob, len(removed))
		}
	}
}

// ---------------------------------------------------------------------------
// F. 15009401 安杰丽卡 S1：概率解除目标 N 个增益
// ---------------------------------------------------------------------------

// b03L06AngelicaS1DispelLocked「对单体敌方目标造成伤害，有 75/75/75/85/100/100% 的概率解除目标 1 个
// 增益状态」。
//
// 与 lane04 的 15002701 同措辞、同缺口：ParseDispelSpecFromDesc 只认「强化」族措辞，「增益状态」恒
// miss（control_dispel.go:386-420），t199 只服务敌方技能 ⇒ 实测目标身上的增益一个都没被解除。
// 概率走 probabilityRoller（生产 rand，用例可固定），个数逐级取原文；对本次实际伤害目标各自掷骰。
func (e *CombatEngine) b03L06AngelicaS1DispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) {
	if e == nil || actor == nil || sk == nil || actor.IsDead || sk.OverviewID != b03L06AngelS1 || sk.SkillLevel <= 0 {
		return
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06AngelDispel)
	if !ok {
		return
	}
	prob := b03L06Atoi(m[1])
	count := b03L06Atoi(m[2])
	if prob <= 0 || prob > 100 || count <= 0 || count > 5 {
		return
	}
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		if !e.rollActiveBuffProbabilityLocked(t, prob, "b03L06:angelica:s1:dispel", uint16(t.Position)) {
			continue
		}
		if removed := e.ExecuteDispelLocked(t, 1, int(count)); len(removed) > 0 {
			log.Printf("[b03L06] 安杰丽卡驱散 battleId=%d target=%d p=%d removed=%d",
				e.BattleID, t.Position, prob, len(removed))
		}
	}
}

// ---------------------------------------------------------------------------
// G. 15009402 / 15009404：目标血量一半以上 ⇒ 防御力下降；一半以下 ⇒ 击退行动条
// ---------------------------------------------------------------------------

// b03L06AtLeastHalf 判定 hp 是否达到 maxHP 的一半（含恰好一半 ⇒ 走高血分支）。
// 用 int64 比较，避免 hp*2 在 int32 上溢出。
func b03L06AtLeastHalf(hp, maxHP int32) bool {
	return int64(hp)*2 >= int64(maxHP)
}

// b03L06AngelicaS2ConditionalLocked「目标生命值一半以上时，对目标造成〈防御力下降〉状态，持续 2 回合。
// 目标生命值一半以下时，击退目标行动条 25%（觉醒 40%）。」
//
// 为什么必须接管：Desc2 的〈防御力下降〉是无条件载荷（实测目标残血照样被挂），且「一半以下击退」句
// 带条件前缀 ⇒ 通用 t113（EnemyKnockFor）整句拒收（实测行动条不动）。
//
// 判据时点：本条按**本次伤害结算后**的目标血量裁决（原文未写时点，属本实现口径；结算前口径的差异
// 已在报告登记为未知）。目标已死则两分支都不结算。
func (e *CombatEngine) b03L06AngelicaS2ConditionalLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead {
		return
	}
	if sk.OverviewID != b03L06AngelS2 && sk.OverviewID != b03L06AngelS2Awake {
		return
	}
	dur, okDur := b03L06MatchInt(sk, reB03L06AngelDefDownDur, 10)
	knockM, okKnock := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06AngelLowKnock)
	if !okDur && !okKnock {
		return
	}
	defDownState, okState := b03L06StateID(b03L06ItemDefDown, true)
	kick := float32(0)
	if okKnock {
		if v := b03L06Atof(knockM[1]); v > 0 && v <= 100 {
			kick = float32(v) / 100.0
		}
	}
	foes := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
	for _, h := range res.TargetHits {
		if h.Side == actor.Side || h.DmgType == 5 {
			continue
		}
		t := foes[h.PosIndex]
		if t == nil || t.IsDead || t.MaxHP <= 0 {
			continue
		}
		if b03L06AtLeastHalf(t.HP, t.MaxHP) {
			if !okDur || !okState {
				continue
			}
			spec := BuffSpecFromConfig(defDownState, dur)
			if spec == nil {
				continue
			}
			spec.SourceSide = actor.Side
			spec.SourcePos = actor.Position
			spec.Label = "b03L06:" + itoa32(sk.OverviewID)
			if e.applyBuffLocked(t.Side, t.Position, spec) {
				log.Printf("[b03L06] 安杰丽卡高血防御下降 battleId=%d skill=%d target=%d dur=%d",
					e.BattleID, sk.OverviewID, t.Position, dur)
			}
			continue
		}
		if kick > 0 {
			// addProceedingLocked 内自带 5109 束缚免疫、[0,1] 钳制与击退减弱口径。
			e.addProceedingLocked(t, -kick)
			log.Printf("[b03L06] 安杰丽卡低血击退 battleId=%d skill=%d target=%d pct=%.2f",
				e.BattleID, sk.OverviewID, t.Position, float64(kick)*100)
		}
	}
}

// ---------------------------------------------------------------------------
// H. 15009004 / 15009011-914：本次攻击以克制目标的属性判定
// ---------------------------------------------------------------------------

// b03L06CounterSkills 原文含「本次攻击会以克制目标的属性进行判定」的本组技能
// （15009003 无该句 ⇒ 不在列，保持原属性关系）。
var b03L06CounterSkills = map[int32]bool{
	15009004: true, // 觉醒 S3
	15009011: true, // 专武 1
	15009012: true, // 专武 10
	15009013: true, // 专武 20
	15009014: true, // 专武 30
}

// b03L06CounterElement 返回「克制目标」的攻击属性；缺句/无环表 ⇒ false（不改属性关系）。
func b03L06CounterElement(sk *CombatSkill, target *CombatFighter) (int32, bool) {
	if sk == nil || target == nil || target.IsDead || !b03L06CounterSkills[sk.OverviewID] || sk.SkillLevel <= 0 {
		return 0, false
	}
	if !b03L06HasClause(sk.OverviewID, sk.SkillLevel, reB03L06CounterElement) {
		return 0, false
	}
	el, ok := h2CounterElement[target.Element]
	if !ok {
		return 0, false
	}
	return el, true
}

// ---------------------------------------------------------------------------
// I. 15009011-914：自身每 1 点速度 +0.2% 伤害 / 自身速度每比目标高 1 点 +0.25% 伤害
// ---------------------------------------------------------------------------

// b03L06SpeedSkill 专武四档（911/912/913/914）。基座 15009001-004 的同句已由
// skilltext.StatScaleFor→textStatScaleBasePower 通道生效（实测 speedPct=0.00075、
// 速度翻倍伤害比 1.1500），本函数只补专武四档（StatScale applied=false，实测零消费）。
func b03L06SpeedSkill(ovID int32) bool {
	switch ovID {
	case b03L06SiriusS3W1, b03L06SiriusS3W10, b03L06SiriusS3W20, b03L06SiriusS3W30:
		return true
	}
	return false
}

// b03L06SpeedPctMul「自身每 N 点速度，提高 M% 伤害」：dmg × (1 + 速度点数 × M/N%)。
// 速度点数按 t61SpdUnit（千分点）换算，与 t184/t61 同刻度；系数只来自本技能当级原文。
func b03L06SpeedPctMul(actor *CombatFighter, sk *CombatSkill) float64 {
	if actor == nil || sk == nil || sk.SkillLevel <= 0 || !b03L06SpeedSkill(sk.OverviewID) {
		return 1.0
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06SpeedPerPoint)
	if !ok {
		return 1.0
	}
	per := b03L06Atof(m[1])
	pct := b03L06Atof(m[2])
	if per <= 0 || pct <= 0 || pct > 100 {
		return 1.0
	}
	pts := float64(actor.EffectiveSpd()) / t61SpdUnit
	if pts <= 0 {
		return 1.0
	}
	return 1.0 + (pts/per)*pct/100.0
}

// b03L06SpeedDiffMul「自身速度每比目标高 N 点，额外提高 M% 伤害」：逐目标乘区。
// 只有「自身速度高于目标」的部分计算，每点按当级 M%；N/M 逐级取原文（N 恒 1、M 恒 0.25）。
func b03L06SpeedDiffMul(actor *CombatFighter, sk *CombatSkill, target *CombatFighter) float64 {
	if actor == nil || sk == nil || target == nil || sk.SkillLevel <= 0 || !b03L06SpeedSkill(sk.OverviewID) {
		return 1.0
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06SpeedDiff)
	if !ok {
		return 1.0
	}
	per := b03L06Atof(m[1])
	pct := b03L06Atof(m[2])
	if per <= 0 || pct <= 0 || pct > 100 {
		return 1.0
	}
	diff := (float64(actor.EffectiveSpd()) - float64(target.EffectiveSpd())) / t61SpdUnit
	if diff <= 0 {
		return 1.0
	}
	return 1.0 + (diff/per)*pct/100.0
}

// ---------------------------------------------------------------------------
// J. 15009012/913/914 击杀子句 + 15009013/914 隐匿被动
// ---------------------------------------------------------------------------

// b03L06SiriusKillClauseLocked「击杀目标时，延长自身全部增益状态 1 回合（t47 既有实现），赋予除自身外
// 全体己方目标〈速度上升〉状态，持续 1 回合，[并赋予自身 35% 攻击力的防护罩，持续 2 回合]。」
//
// 时点：必须在 t47KillFamilyLocked（延长全部增益）**之后**调用，否则新授予的速度上升/防护罩会被同次
// 「延长 1 回合」多算一回合（原文的延长对象是既有增益）。
func (e *CombatEngine) b03L06SiriusKillClauseLocked(actor *CombatFighter, sk *CombatSkill, directKills int) {
	if e == nil || actor == nil || sk == nil || actor.IsDead || directKills <= 0 {
		return
	}
	switch sk.OverviewID {
	case b03L06SiriusS3W10, b03L06SiriusS3W20, b03L06SiriusS3W30:
	default:
		return
	}
	// 〈速度上升〉：除自身外全体己方，持续回合取原文。
	if dur, okDur := b03L06MatchInt(sk, reB03L06SpdUpOtherAllies, 10); okDur {
		if spdUpState, okState := b03L06StateID(b03L06ItemSpdUp, false); okState {
			for _, ally := range t16AllLivingAllies(e, actor) {
				if ally == nil || ally.IsDead || ally == actor {
					continue
				}
				spec := BuffSpecFromConfig(spdUpState, dur)
				if spec == nil {
					continue
				}
				spec.SourceSide = actor.Side
				spec.SourcePos = actor.Position
				spec.Label = "b03L06kill:" + itoa32(sk.OverviewID)
				if e.applyBuffLocked(ally.Side, ally.Position, spec) {
					log.Printf("[b03L06] 击杀速度上升 battleId=%d skill=%d target=%d dur=%d",
						e.BattleID, sk.OverviewID, ally.Position, dur)
				}
			}
		}
	}
	// 防护罩（仅 15009014）：盾量 = 当级原文「N% 攻击力」，持续回合取同句原文。
	if sk.OverviewID != b03L06SiriusS3W30 {
		return
	}
	m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06ShieldSelf)
	if !ok {
		log.Printf("[b03L06] 15009014 L%d 护盾系数未解析 ⇒ 不上盾", sk.SkillLevel)
		return
	}
	ratio := b03L06Atof(m[1])
	dur := b03L06Atoi(m[2])
	if ratio <= 0 || ratio > 100 || dur <= 0 || dur > 10 {
		return
	}
	shieldState, okState := b03L06StateID(b03L06ItemShield, false)
	if !okState {
		return
	}
	amount := int32(float64(actor.EffectiveAtk()) * ratio / 100.0)
	if amount < 0 {
		amount = 0
	}
	spec := ShieldBuffSpec(shieldState, dur, amount, "b03L06kill:"+itoa32(sk.OverviewID))
	if spec == nil {
		return
	}
	spec.SourceSide = actor.Side
	spec.SourcePos = actor.Position
	if e.applyBuffLocked(actor.Side, actor.Position, spec) {
		log.Printf("[b03L06] 击杀护盾 battleId=%d skill=%d amount=%d dur=%d",
			e.BattleID, sk.OverviewID, amount, dur)
	}
}

// b03L06HiddenPassiveSkills 专武 20/30 的「获得被动能力…」行。
var b03L06HiddenPassiveSkills = map[int32]bool{
	15009013: true,
	15009014: true,
}

// b03L06HiddenPassiveLocked「获得被动能力，攻击后若有敌方目标死亡，则赋予自身〈隐匿〉状态，持续 2
// 回合，该效果每 3 回合可触发 1 次。」
//
// 触发：持有者任意攻击结束后、本次施放确有敌方目标死亡（directKills>0）；
// 节流：t296EveryNRounds(holder, ov, "hidden", M) —— 与原文「每 M 回合可触发」同一语义。
func (e *CombatEngine) b03L06HiddenPassiveLocked(actor *CombatFighter, directKills int) {
	if e == nil || actor == nil || actor.IsDead || directKills <= 0 || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) {
		return
	}
	hiddenState, okState := b03L06StateID(b03L06ItemHidden, false)
	if !okState {
		return
	}
	for _, slot := range sortedSkillSlots(actor) {
		sk := actor.Skills[slot]
		if sk == nil || !b03L06HiddenPassiveSkills[sk.OverviewID] || sk.SkillLevel <= 0 {
			continue
		}
		m, ok := b03L06Match(sk.OverviewID, sk.SkillLevel, reB03L06HiddenPassive)
		if !ok {
			continue
		}
		dur := b03L06Atoi(m[1])
		every := b03L06Atoi(m[2])
		times := b03L06Atoi(m[3])
		if dur <= 0 || dur > 10 || every <= 0 || times <= 0 {
			continue
		}
		if !e.t296EveryNRounds(actor, sk.OverviewID, "hidden", every) {
			continue
		}
		spec := BuffSpecFromConfig(hiddenState, dur)
		if spec == nil {
			continue
		}
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		spec.Label = "b03L06hidden:" + itoa32(sk.OverviewID)
		if e.applyBuffLocked(actor.Side, actor.Position, spec) {
			log.Printf("[b03L06] 专武隐匿 battleId=%d skill=%d dur=%d every=%d",
				e.BattleID, sk.OverviewID, dur, every)
		}
	}
}
