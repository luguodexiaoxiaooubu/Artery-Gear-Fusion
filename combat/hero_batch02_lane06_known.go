package combat

// hero_batch02_lane06_known：t12 续接层 —— 组06「原文明确、现状无消费者」逐条接线，
// 以及两处**已证错误**（概率广播 / 互斥）的修正。与 t7 的 hero_batch02_lane06.go 同一车道，
// 只认本组五个技能族，全部 fail-closed：抽不到原文数字就什么都不做。
//
// 逐条（原文与配置列的行号见 lane06/REPORT.md 的「已知缺口闭合」节）：
//   ① 15004202/15004204「延长目标附带的减益状态 1 回合」；15004204「目标身上每有 1 个减益状态，
//      额外击退行动条 10%」——与同句基础击退 30%（skilltext.EnemyKnockFor 已给）叠加。
//   ② 15004212-214「本次攻击不能被反击」——复用 t67 真实 counter gate（reT216NoCounter 已扩写）。
//   ③ 15004305「将目标附带的 1 个增益状态转移至自身」——复用 dispel-steal 的 stealBuffsLocked。
//   ④ 15004303/311-314「若敌方有目标被击倒，使自身获得隐匿状态，持续 1 回合」（任意敌方倒下事件）；
//      15004311-314「使用「宵暗罗刹」击杀目标时，减少必杀技冷却时间 1 回合」；
//      15004313/314「若自身存在隐匿状态，则在攻击后赋予自身〈攻击力上升〉状态，持续 1 回合」；
//      15004314「若自身攻击后触发追加攻击，则减少必杀技冷却时间 1 回合，每回合只能触发 1 次」。
//   ⑤ 15004804/811-814「为自身赋予〈速度上升〉…若自身存在增益状态，则赋予自身〈速度大幅上升〉」
//      ——按**施放前**条件择一，不得双挂；15004811「攻击后若目标没有增益状态，对目标造成〈技能干扰〉
//      1 回合」；15004812-814「战斗开始时及自身使用普通攻击外的技能后，赋予自身〈隐匿〉1 回合」。
//   ⑥ 15004213/214「战斗开始时，若敌方存在〈热熔〉属性战姬，则推进自身行动条 8%」
//      ——条件原文是 <热熔> 富文本 token，config.StripDescTags 会把它当标签剥掉，故本层取
//      skilltext.DescFor 的**原始未清洗** I18n 值判定（只剥 color 标签，见 b02L06RawText）。
//   ⑦ 15004211-213 的 Desc2 三状态概率：原文 50% 只修饰「攻击前清除敌方目标 1 个增益状态」，
//      三个状态句本身无概率词 ⇒ 按原文分句 = 100%。旧「单值广播」把 50% 广播到三条，是已证错误。
//
// 状态 ID 不写死语义：目标态一律取该技能 Desc2 的 spec；本层新增的自身状态取自同族载体行
// （BuffstateData 实查，注释标注 bsIcon/bsInfluence 证据）。
// 未证项（15004802 两版本冲突、15004902/903/904 随机池成员、15004301 L1-L4 数值）
// 在本文件一律不实现，见 REPORT.md。

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

// ---- 本层新增的自身状态载体（buffstate 实查） ----

const (
	b02L06HiddenStateFuma int32 = 50043312 // 隐匿：bsIcon=buff_hidden / bsInfluence=5005 / buffItemShow=50999505（50043 族）
	b02L06AtkUpStateFuma  int32 = 50043322 // 攻击力上升：bsIcon=buff_atkup / bsInfluence=1 / buffItemShow=50999001（50043 族）
)

// 15004804/811-814 Desc2 里的两个速度项（择一）与 15004811 的技能干扰项。
const (
	b02L06ItemSpeedUp    int32 = 50999009
	b02L06ItemSpeedUpBig int32 = 50999109
	b02L06ItemInterfere  int32 = 50999611
)

// 族表（只列本组可达行；专武链由 ExclusiveweaponlevellinkData 决定，见 REPORT §1）。
var (
	// B03-G02(lane02) L02-03：15005603「延长目标所有减益状态 1 回合」同口径延长。
	b02L06ExtendDebuffSkills = map[int32]bool{15004202: true, 15004204: true, 15005603: true}
	b02L06ExtraKnockSkills   = map[int32]bool{15004204: true}
	b02L06TransferSkills     = map[int32]bool{15004305: true}
	b02L06HiddenOnDownSkills = map[int32]bool{
		15004303: true, 15004311: true, 15004312: true, 15004313: true, 15004314: true,
	}
	b02L06KillCDSkills = map[int32]bool{
		15004311: true, 15004312: true, 15004313: true, 15004314: true,
	}
	b02L06HiddenAtkUpSkills = map[int32]bool{15004313: true, 15004314: true}
	b02L06SpeedChoiceSkills = map[int32]bool{
		15004804: true, 15004811: true, 15004812: true, 15004813: true,
	}
	b02L06PostCastHiddenSkills = map[int32]bool{15004812: true, 15004813: true, 15004814: true}
	// 战斗开始句的持有者：15004213/214（元素条件自推）与 15004812-814；其中是否真有
	// 「战斗开始时及」前缀由逐行原文再判（15004812 只有「自身使用普通攻击外的技能后」，故开战不挂）。
	b02L06BattleStartSkills = map[int32]bool{
		15004213: true, 15004214: true,
		15004812: true, 15004813: true, 15004814: true,
	}
)

var (
	// ①「延长目标附带的减益状态 N 回合」。
	// B03-G02(lane02) L02-03：「所有」与「附带的」同义（非捕获分组，捕获序号不变）。
	b02L06ReExtendDebuff = regexp.MustCompile("延长目标(?:附带的|所有)?减益状态\\s*([0-9]+)\\s*回合")
	// ①「目标身上每有 1 个减益状态，额外击退行动条 N%」。
	b02L06ReExtraKnockByDebuff = regexp.MustCompile("目标身上每有\\s*([0-9]+)\\s*个减益状态，额外击退行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// ① 同句句首的基础击退「并击退目标行动条 N%」（仅在通用 EnemyKnockFor 拒收该行时由本层补）。
	b02L06ReBaseKnock = regexp.MustCompile("并击退目标行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	// ③「将目标附带的 N 个增益状态转移至自身」（与 15011003 的「转移至全体己方目标」区分）。
	b02L06ReTransferGain = regexp.MustCompile("将目标附带的\\s*([0-9]+)\\s*个增益状态转移至自身")
	// ④「若敌方有目标被击倒，使自身获得隐匿状态，持续 N 回合」。
	b02L06ReHiddenOnDown = regexp.MustCompile("若敌方有目标被击倒[^。；]{0,12}?获得隐匿状态[^。；]{0,8}?持续\\s*([0-9]+)\\s*回合")
	// ④「减少必杀技冷却时间 N 回合」。
	b02L06ReUltCD = regexp.MustCompile("减少必杀技冷却时间\\s*([0-9]+)\\s*回合")
	// ④ 314「若自身攻击后触发追加攻击，则减少必杀技冷却时间 N 回合」。
	b02L06ReChaseCD = regexp.MustCompile("若自身攻击后触发追加攻击[^。；]{0,10}?减少必杀技冷却时间\\s*([0-9]+)\\s*回合")
	// ④「若自身存在隐匿状态，则在攻击后赋予自身〈攻击力上升〉状态，持续 N 回合」。
	b02L06ReHiddenAtkUp = regexp.MustCompile("若自身存在隐匿状态[^。；]{0,12}?赋予自身\\s*[〈<]\\s*攻击力上升\\s*[〉>]\\s*状态[^。；]{0,10}?持续\\s*([0-9]+)\\s*回合")
	// ⑤「赋予自身〈隐匿〉状态，持续 N 回合」。
	b02L06ReGrantHidden = regexp.MustCompile("赋予自身\\s*[〈<]\\s*隐匿\\s*[〉>]\\s*状态[^。；]{0,10}?持续\\s*([0-9]+)\\s*回合")
	// ⑤ 812-814「自身使用普通攻击外的技能后」；814 另有「战斗开始时及」前缀（812/813 没有，逐行原文核对）。
	b02L06ReAfterNonBasicCast = regexp.MustCompile("使用普通攻击外的技能后")
	b02L06ReBattleStartPhrase = regexp.MustCompile("战斗开始时及自身使用普通攻击外的技能后")
	// ⑥ 原始 I18n 里的元素 token：<热熔>属性战姬 + 同段「推进自身行动条 N%」。
	b02L06ReElementToken = regexp.MustCompile("若敌方存在\\s*<([^>]{1,8})>\\s*属性战姬")
	b02L06RePushPct      = regexp.MustCompile("推进自身行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
)

// b02L06ElementByName 元素名 → ArmorgirlData/EnemyData 的 element 编号。
// 真源：ConditionData_Xls 的 AgElement 条件（params={1,..} 热熔核心战姬 / {2,..} 苍晶 / {3,..} 电磁），
// 与 buff_query.go:674-688 的 ElementReduceInfluenceToElement 同一口径。
var b02L06ElementByName = map[string]int32{"热熔": 1, "苍晶": 2, "电磁": 3}

// b02L06RawText 取该技能该等级的**原始未清洗** I18n 文案（只剥 color 标签）。
//
// 为什么不用 t12Match 的语料：那条路径经 config.StripDescTags（正则 <[^>]*> 替换为空），
// 会把元素 token <热熔> 一起当标签剥掉，于是「若敌方存在属性战姬」变成无元素句子——
// 这不是原文缺失，而是解析输入层丢字段（本任务显式禁止据此报 unknown）。
// skilltext.DescFor 返回 Entry.Raw（未清洗），skilltext.StripMarkup 只去 color 标签。
func b02L06RawText(ovID, level int32) string {
	raw, ok := skilltext.DescFor(ovID, level)
	if !ok || strings.TrimSpace(raw) == "" {
		return ""
	}
	return skilltext.StripMarkup(raw)
}

// b02L06HiddenStateFor 取该技能行〈隐匿〉应使用的状态载体：
//   - 优先用该行 Desc2 里 buffItemShow==50999505 解出的 state（幽灵 15004812-814 实测 50033250，
//     这是配表自己给出的〈隐匿〉载体，不需要猜）；
//   - 风魔 15004303/311-314 的 Desc2 没有隐匿项，取同族载体 50043312（50043 族 buff_hidden，
//     与同族被动载体 50043311 相邻；见 REPORT §证据边界）。
func b02L06HiddenStateFor(ovID, level int32) int32 {
	if sp, ok := f8sSpecByItem(ovID, level, 50999505); ok && sp.StateID > 0 {
		return sp.StateID
	}
	return b02L06HiddenStateFuma
}

// b02L06HasHidden 单位是否持有〈隐匿〉状态：按该状态的 bsIcon==buff_hidden 判定
// （BuffstateData 无独立「隐匿」枚举字段；buff_hidden 与 bsInfluence 5005 一一对应）。
func b02L06HasHidden(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Icon == "buff_hidden" {
			return true
		}
	}
	return false
}

// b02L06CountDebuffs 目标身上生效中的减益条数（bsType==2 且 Duration>0，与 t61TargetHasDebuff 同口径）。
func b02L06CountDebuffs(t *CombatFighter) int32 {
	if t == nil || t.IsDead {
		return 0
	}
	return int32(fighterActiveDebuffCount(t))
}

// b02L06GrantSelfStateLocked 给 holder 自身施加一个有限回合状态（常规路径：仅出招舞台内自身行动触发时由 applyBuffLocked 决定是否跳期；战初等非出招阶段不跳期）。
func (e *CombatEngine) b02L06GrantSelfStateLocked(holder *CombatFighter, stateID, dur int32, label string) bool {
	if e == nil || holder == nil || holder.IsDead || stateID <= 0 || dur <= 0 {
		return false
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return false
	}
	spec.SourceSide = holder.Side
	spec.SourcePos = holder.Position
	spec.Label = label
	return e.applyBuffLocked(holder.Side, holder.Position, spec)
}

// b02L06GrantActionSelfStateLocked 自身行动中（击倒/非普攻/隐匿态攻击后）施加给自己正面的内部入口：
// 显式置 SkipFirstTick=true 并经 applyActionSelfBuffLocked 统一门禁判定（CurrentActor==holder 且非生命周期事件）。
func (e *CombatEngine) b02L06GrantActionSelfStateLocked(holder *CombatFighter, stateID, dur int32, label string) bool {
	if e == nil || holder == nil || holder.IsDead || stateID <= 0 || dur <= 0 {
		return false
	}
	spec := BuffSpecFromConfig(stateID, dur)
	if spec == nil {
		return false
	}
	spec.SourceSide = holder.Side
	spec.SourcePos = holder.Position
	spec.Label = label
	spec.SkipFirstTick = true
	return e.applyActionSelfBuffLocked(holder.Side, holder.Position, spec)
}

// b02L06GrantWhitelistedSurvivalStateLocked 仅用于自身行动中击倒/非普攻保命自增益
// （风魔忍 15004303/11~14 击倒 1T 隐匿、幽灵 15004812~14 非普攻后 1T 隐匿）。
// 战初开局隐匿（15004814 battle-start）继续走 b02L06GrantSelfStateLocked，严禁跳期。
func (e *CombatEngine) b02L06GrantWhitelistedSurvivalStateLocked(holder *CombatFighter, stateID, dur int32, label string) bool {
	return e.b02L06GrantActionSelfStateLocked(holder, stateID, dur, label)
}

// ---- ① 15004202/204：延长目标附带的减益状态 ----

// b02L06ExtendTargetDebuffsLocked 延长本次施放目标身上**已有**减益状态的持续回合数。
//
// 与增益延长族（b03KaguraS2ExtendGainsLocked）同一口径但方向相反，并按减益语义收窄：
//   - 只延长 bsType==2（减益），增益/中立状态不碰；
//   - Duration<=0（常驻）不加回合：常驻没有回合数可加，0→1 会把它变成有限状态；
//   - Uses>0（次数型）不碰 Duration：有效期由次数决定，原文没有「次数 + 1」；
//   - 只作用于本次施放的目标集合（原文「目标附带的」），不扩散到其它单位。
//
// 时点：原文句序「造成伤害，延长…减益 1 回合，并击退…」，因此在伤害结算之后、击退（t113）之前调用。
// 返回实际延长条数。
func b02L06ExtendTargetDebuffsLocked(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	return b02L06ExtendTargetDebuffsFilteredLocked(e, actor, sk, targets, nil, nil)
}

// b02L06ExtendTargetDebuffsFilteredLocked 延长本次施放未偏斜/未闪避目标身上的减益持续回合（HERO-P1-32：
// 过滤偏斜/闪避、走状态抵抗门，并兼容 bsType=0 减益如技能干扰/控制/debuff_ 图标族）。
func b02L06ExtendTargetDebuffsFilteredLocked(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, deflected, dodged map[*CombatFighter]bool) int {
	if e == nil || actor == nil || sk == nil || sk.SkillLevel <= 0 {
		return 0
	}
	if !b02L06ExtendDebuffSkills[sk.OverviewID] {
		return 0
	}
	n, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, b02L06ReExtendDebuff)
	if !ok || n <= 0 || n > 10 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	extended := 0
	for i, t := range targets {
		if t == nil || t.IsDead || deflected[t] || dodged[t] {
			continue
		}
		if e.stateResistBlockLocked(actor, t, resistGateSpec{LegacyHostile: true}, "b02L06:extend-debuff:"+itoa32(sk.OverviewID), uint16(i)) != resistNotBlocked {
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(t.Side),
				Pos:      t.Position,
				EffectID: PseudoBuffEffectResist,
			})
			continue
		}
		for _, b := range t.Buffs {
			if b == nil || b.Duration <= 0 || b.Uses > 0 {
				continue
			}
			st, ok := mgr.GetBuffState(b.StateID)
			if !ok || st == nil {
				continue
			}
			if st.Type != 2 && st.Type != 4 && !isControlBuffState(b.StateID) && !isDebuffBuffState(b.StateID) && !strings.HasPrefix(st.Icon, "debuff_") {
				continue
			}
			b.Duration += n
			extended++
		}
	}
	return extended
}

// ---- ① 15004204：目标每有 1 个减益状态，额外击退行动条 10% ----

// b02L06ExtraKnockByDebuffLocked 在基础击退（同句 30%，由 skilltext.EnemyKnockFor 结算）之后，
// 按每个目标身上的减益条数额外扣行动条。
//
// 防重：本层只加「额外」部分，基础击退仍由 t113 唯一结算（EnemyKnockFor = all_enemies/30%），
// 两者相加 = 原文「击退 30%，目标身上每有 1 个减益状态，额外击退 10%」。
// 目标域与 t113 同口径：全体技走存活敌全表，单体技走本次目标。
func (e *CombatEngine) b02L06ExtraKnockByDebuffLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) float32 {
	return e.b02L06ExtraKnockByDebuffFilteredLocked(actor, sk, targets, nil, nil)
}

// b02L06ExtraKnockByDebuffFilteredLocked 15004204 额外击退（HERO-P1-32：过滤偏斜/闪避并走状态抵抗门）。
func (e *CombatEngine) b02L06ExtraKnockByDebuffFilteredLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, deflected, dodged map[*CombatFighter]bool) float32 {
	if e == nil || actor == nil || sk == nil || sk.SkillLevel <= 0 {
		return 0
	}
	if !b02L06ExtraKnockSkills[sk.OverviewID] {
		return 0
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, b02L06ReExtraKnockByDebuff)
	if !ok || len(m) < 3 {
		return 0
	}
	per, err := strconv.ParseFloat(m[2], 64)
	if err != nil || per <= 0 || per > 100 {
		return 0
	}
	var list []*CombatFighter
	baseKnock := 0.0
	if _, scope, okK := skilltext.EnemyKnockFor(sk.OverviewID, sk.SkillLevel); okK {
		if scope == "all_enemies" {
			list = t113LivingEnemies(actor, e)
		}
	} else {
		if bm := b02L06ReBaseKnock.FindStringSubmatch(strings.Join(t12SkillTexts(sk.OverviewID, sk.SkillLevel), "\n")); bm != nil {
			if v, err := strconv.ParseFloat(bm[1], 64); err == nil && v > 0 && v <= 100 {
				baseKnock = v / 100.0
			}
		}
	}
	if len(list) == 0 {
		for _, t := range targets {
			if t != nil && !t.IsDead {
				list = append(list, t)
			}
		}
	}
	var total float32
	for i, t := range list {
		if t == nil || t.IsDead || deflected[t] || dodged[t] {
			continue
		}
		if e.stateResistBlockLocked(actor, t, resistGateSpec{LegacyHostile: true}, "b02L06:extra-knock:"+itoa32(sk.OverviewID), uint16(i)) != resistNotBlocked {
			e.queueBuffEffectLocked(buffEffectWire{
				Side:     string(t.Side),
				Pos:      t.Position,
				EffectID: PseudoBuffEffectResist,
			})
			continue
		}
		if baseKnock > 0 {
			e.addProceedingLocked(t, -float32(baseKnock))
			total += float32(baseKnock)
		}
		c := b02L06CountDebuffs(t)
		if c <= 0 {
			continue
		}
		delta := float32(per/100.0) * float32(c)
		e.addProceedingLocked(t, -delta)
		total += delta
	}
	return total
}

// ---- ③ 15004305：将目标附带的 1 个增益状态转移至自身 ----

// b02L06TransferGainToSelfLocked 把主目标身上 N 个可转移增益真转移给施法者。
//
// 复用 dispel-steal 的 stealBuffsLocked（目标移除 / 自身增加 / 剩余持续保持 / 护盾按实例实际盾量 /
// isUnchangingBuffState 与「不可解除」口径与驱散核心同一处），不另造一套转移规则；
// 原文无概率词 ⇒ 必定触发；不额外驱散（本技能原文没有驱散子句，t199/t248 对「转移」无命中）。
// 「不硬选同名第一个 state」：本层不按状态名挑，资格完全交给 stealBuffsLocked。
func (e *CombatEngine) b02L06TransferGainToSelfLocked(actor *CombatFighter, sk *CombatSkill, liveTargets []*CombatFighter) int {
	if e == nil || actor == nil || sk == nil || sk.SkillLevel <= 0 || actor.IsDead {
		return 0
	}
	if !b02L06TransferSkills[sk.OverviewID] {
		return 0
	}
	count, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, b02L06ReTransferGain)
	if !ok || count <= 0 || count > 10 {
		return 0
	}
	main := b02L06MainTarget(liveTargets)
	if main == nil || main.IsDead {
		return 0
	}
	return e.stealBuffsLocked(actor, main, count, "b02L06-transfer:"+itoa32(sk.OverviewID))
}

// ---- ④ 15004303/311-314：敌方有目标被击倒 → 自身获得隐匿 ----

// b02L06OnUnitDownLocked 死亡总线（trigger_death_t12.go）上的组06 消费者。
//
// 原文「若敌方有目标被击倒，使自身获得隐匿状态，持续 1 回合」——只看「敌方有人倒下」这一事实，
// 不看是谁打死的（与 t74/t226 同一条总线语义）；持有者必须持有本族技能。
func (e *CombatEngine) b02L06OnUnitDownLocked(dying *CombatFighter) {
	if e == nil || dying == nil || e.passivesDisabled {
		return
	}
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			h := team[pos]
			if h == nil || h.IsDead || h.Side == dying.Side {
				continue // 「敌方有目标被击倒」：倒下者必须是持有者的敌人
			}
			for _, slot := range t114SortedSlots(h) {
				sk := h.Skills[slot]
				if sk == nil || !b02L06HiddenOnDownSkills[sk.OverviewID] || sk.SkillLevel <= 0 {
					continue
				}
				n, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, b02L06ReHiddenOnDown)
				if !ok || n <= 0 || n > 10 {
					continue
				}
				if e.b02L06GrantWhitelistedSurvivalStateLocked(h, b02L06HiddenStateFor(sk.OverviewID, sk.SkillLevel), n, "b02L06:hidden-down:"+itoa32(sk.OverviewID)) {
					break // 同一持有者同一次倒下事件只发一次
				}
			}
		}
	}
}

// ---- ④ 15004311-314：击杀减少必杀技冷却（+314 追加攻击分支每回合 1 次） ----

// b02L06PostCastKillCDLocked 施放后按击杀事实减「必杀技」冷却。
//
// 时点：必须在 appendCastCooldownLocked **之后**（那时本次施放已把 CurrentCD 写为 Cooldown+1），
// 否则本次施放的 CD 写入会把减 CD 覆盖掉。位置见 engine_skill.go 的接线注释。
// 「必杀技」= 本次施放的这条技能行本身（本族全部 skillPos==3，专武链替换的仍是 3 号槽）。
// 314 的「若自身攻击后触发追加攻击」只认 t47 真实追加（reT47FollowUp + 名字「宵暗罗刹」→「胧灭」），
// 且每回合最多一次（t296OncePerRound），不与上面那条「击杀」子句互相吞并。
func (e *CombatEngine) b02L06PostCastKillCDLocked(actor *CombatFighter, sk *CombatSkill, kills int, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || sk.SkillLevel <= 0 || kills <= 0 || actor.IsDead {
		return
	}
	if !b02L06KillCDSkills[sk.OverviewID] {
		return
	}
	if n, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, b02L06ReUltCD); ok && n > 0 && n <= 10 {
		e.b02L06ReduceUltCDLocked(actor, sk, n, res)
	}
	if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, b02L06ReChaseCD); ok && len(m) >= 2 {
		if fm, fok := t12Match(sk.OverviewID, sk.SkillLevel, reT47FollowUp); fok && len(fm) >= 3 &&
			t47NameMatches(fm[1], "宵暗罗刹") && t47NameMatches(fm[2], "胧灭") &&
			len(t47NamedSkillIDs["胧灭"]) > 0 && config.GetConfigManager().ResolveSkill(t47NamedSkillIDs["胧灭"][0], 1) != nil {
			if n := parseT12Int(m[1], 0); n > 0 && n <= 10 && e.t296OncePerCycleRound(actor, sk.OverviewID, "b02L06-chase-cd") {
				e.b02L06ReduceUltCDLocked(actor, sk, n, res)
			}
		}
	}
}

// b02L06FumaChaseCDLocked 处理 15004314「若自身攻击后触发追加攻击，则减少必杀技冷却时间 1 回合，每回合只能触发 1 次」。
// 覆盖 S1（「胧月」）触发「万天」(15004302) 等自身主动攻击后派发的追加攻击，并与 b02L06PostCastKillCDLocked 共享每回合一次键防重。
func (e *CombatEngine) b02L06FumaChaseCDLocked(actor *CombatFighter, castSk, passiveSk *CombatSkill, isExtraAction bool, res *SkillExecutionResult) {
	if e == nil || !isExtraAction || e.executingCounter || e.passivesDisabled || actor == nil || actor.IsDead {
		return
	}
	if e.CurrentActor != nil && e.CurrentActor != actor {
		return
	}
	if castSk == nil || castSk.Heals || castSk.BoxType != 1 {
		return
	}
	if passiveSk == nil || passiveSk.OverviewID != 15004314 || passiveSk.SkillLevel <= 0 || passiveSk.CurrentCD <= 0 {
		return
	}
	m, ok := t12Match(passiveSk.OverviewID, passiveSk.SkillLevel, b02L06ReChaseCD)
	if !ok || len(m) < 2 {
		return
	}
	n := parseT12Int(m[1], 0)
	if n <= 0 || n > 10 {
		return
	}
	if !e.t296OncePerCycleRound(actor, passiveSk.OverviewID, "b02L06-chase-cd") {
		return
	}
	e.b02L06ReduceUltCDLocked(actor, passiveSk, n, res)
}

// b02L06ReduceUltCDLocked 减该技能当前冷却并下发 cdlist 条目（与 t47 击杀减 CD 同一形态）。
func (e *CombatEngine) b02L06ReduceUltCDLocked(actor *CombatFighter, sk *CombatSkill, n int32, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || n <= 0 || sk.CurrentCD <= 0 {
		return
	}
	next := sk.CurrentCD - n
	if next < 0 {
		next = 0
	}
	if next == sk.CurrentCD {
		return
	}
	sk.CurrentCD = next
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	e.t47PushCDUpdateLocked(actor, sk, res)
}

// ---- ④ 15004313/314：自身存在隐匿 → 攻击后赋予自身〈攻击力上升〉 ----

// b02L06HiddenAtkUpLocked 攻击后（同一判定域：非额外行动）按隐匿事实授予攻击力上升。
// 状态载体 50043322（buff_atkup，同族 500433xx），持续回合取原文。
func (e *CombatEngine) b02L06HiddenAtkUpLocked(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || actor == nil || sk == nil || sk.SkillLevel <= 0 || actor.IsDead {
		return 0
	}
	if !b02L06HiddenAtkUpSkills[sk.OverviewID] {
		return 0
	}
	dur, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, b02L06ReHiddenAtkUp)
	if !ok || dur <= 0 || dur > 10 {
		return 0
	}
	if !b02L06HasHidden(actor) {
		return 0
	}
	if e.b02L06GrantActionSelfStateLocked(actor, b02L06AtkUpStateFuma, dur, "b02L06:atkup-hidden:"+itoa32(sk.OverviewID)) {
		return int(dur)
	}
	return 0
}

// ---- ⑤ 15004812-814：自身使用普通攻击外的技能后 → 隐匿 ----

// b02L06PostCastHiddenLocked 施放后授予自身隐匿（HERO-P1-14：校验持有者装备 15004812..14 被动
// 且本次施放为非普攻技能，使 S2 15004802 与 S3 15004812..14 均可正常触发隐匿）。
func (e *CombatEngine) b02L06PostCastHiddenLocked(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || actor == nil || sk == nil || sk.IsPassive || actor.IsDead || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) {
		return 0
	}
	// 原文「**普通攻击外**的技能」⇒ 1 号槽（普攻位）施放不触发。
	if sk.SkillPos == 1 {
		return 0
	}
	if _, _, basicOv := t60BasicSkillIDs(actor); basicOv > 0 && sk.OverviewID == basicOv {
		return 0
	}
	var ewSk *CombatSkill
	if b02L06PostCastHiddenSkills[sk.OverviewID] && sk.SkillLevel > 0 {
		ewSk = sk
	} else {
		for _, slot := range t114SortedSlots(actor) {
			held := actor.Skills[slot]
			if held != nil && held.SkillLevel > 0 && b02L06PostCastHiddenSkills[held.OverviewID] {
				ewSk = held
				break
			}
		}
	}
	if ewSk == nil {
		return 0
	}
	if !b02L06ReAfterNonBasicCast.MatchString(strings.Join(t12SkillTexts(ewSk.OverviewID, ewSk.SkillLevel), "\n")) {
		return 0
	}
	dur, ok := t12MatchInt(ewSk.OverviewID, ewSk.SkillLevel, b02L06ReGrantHidden)
	if !ok || dur <= 0 || dur > 10 {
		return 0
	}
	if e.b02L06GrantWhitelistedSurvivalStateLocked(actor, b02L06HiddenStateFor(ewSk.OverviewID, ewSk.SkillLevel), dur, "b02L06:hidden-cast:"+itoa32(ewSk.OverviewID)) {
		return int(dur)
	}
	return 0
}

// ---- ⑤/⑥ 战斗开始：213/214 元素条件自推 + 812-814 隐匿 ----

// b02L06BattleStartLocked 真实战斗开始入口（t311 逐单位分发末端）。
//
// 幂等：t216BattleStartStampOnce('b') 与既有战斗开始消费者同一张表，ctor/LoadBattle/AdvanceWave
// 重放不会重复推条/重复挂隐匿。
func (e *CombatEngine) b02L06BattleStartLocked(holder *CombatFighter) int {
	if e == nil || holder == nil || holder.IsDead || e.passivesDisabled {
		return 0
	}
	done := 0
	for _, slot := range t114SortedSlots(holder) {
		sk := holder.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || !b02L06BattleStartSkills[sk.OverviewID] {
			continue
		}
		if sk.OverviewID == 15004213 || sk.OverviewID == 15004214 {
			// ⑥ 原文「战斗开始时，若敌方存在〈热熔〉属性战姬，则推进自身行动条 8%」。
			raw := b02L06RawText(sk.OverviewID, sk.SkillLevel)
			if raw == "" {
				continue
			}
			em := b02L06ReElementToken.FindStringSubmatch(raw)
			pm := b02L06RePushPct.FindStringSubmatch(raw)
			if em == nil || pm == nil || !strings.Contains(raw, "战斗开始时") {
				continue
			}
			elemID, okName := b02L06ElementByName[strings.TrimSpace(em[1])]
			if !okName || elemID <= 0 {
				continue // 未知元素名 ⇒ 条件不可判，宁可不推（不猜）
			}
			amt, err := strconv.ParseFloat(pm[1], 64)
			if err != nil || amt <= 0 || amt > 100 {
				continue
			}
			if !e.b02L06EnemyHasElementLocked(holder, elemID) {
				continue
			}
			if !e.t216BattleStartStampOnce(holder, sk.OverviewID, 'b') {
				continue
			}
			e.addProceedingLocked(holder, float32(amt/100.0))
			done++
			continue
		}
		if b02L06PostCastHiddenSkills[sk.OverviewID] {
			// ⑤ 原文「战斗开始时及自身使用普通攻击外的技能后，赋予自身〈隐匿〉…」——
			// 只有逐行带「战斗开始时及」前缀的行（15004814）在战斗开始发，812/813 不发。
			if !b02L06ReBattleStartPhrase.MatchString(strings.Join(t12SkillTexts(sk.OverviewID, sk.SkillLevel), "\n")) {
				continue
			}
			dur, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, b02L06ReGrantHidden)
			if !ok || dur <= 0 || dur > 10 {
				continue
			}
			if !e.t216BattleStartStampOnce(holder, sk.OverviewID, 'b') {
				continue
			}
			if e.b02L06GrantSelfStateLocked(holder, b02L06HiddenStateFor(sk.OverviewID, sk.SkillLevel), dur, "b02L06:hidden-start:"+itoa32(sk.OverviewID)) {
				done++
			}
		}
	}
	return done
}

// b02L06EnemyHasElementLocked 对侧是否有存活单位属于该 element（ArmorgirlData/EnemyData.element）。
func (e *CombatEngine) b02L06EnemyHasElementLocked(holder *CombatFighter, elem int32) bool {
	if e == nil || holder == nil || elem <= 0 {
		return false
	}
	for _, pos := range combatPositions() {
		var t *CombatFighter
		if holder.Side == SideEnemy {
			t = e.Players[pos]
		} else {
			t = e.Enemies[pos]
		}
		if t != nil && !t.IsDead && t.Element == elem {
			return true
		}
	}
	return false
}

// ---- ⑤ 15004804/811-814：速度上升 vs 速度大幅上升按施放前条件择一 ----

// b02L06NarrowSpecs 在 Desc2 落子**之前**筛掉不该挂的那一条速度状态。
//
// 原文：「为自身赋予〈速度上升〉状态，持续 2 回合，若自身存在增益状态，则赋予自身〈速度大幅上升〉状态，
// 持续 2 回合。」——「则」是替代关系，两者互斥；条件按**本次施放前**的自身增益判定
// （本函数在 spec 循环之前调用，此刻本技能还没落任何状态，不会被自己污染）。
func b02L06NarrowSpecs(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if actor == nil || sk == nil || len(specs) == 0 {
		return specs
	}
	if sk.OverviewID == 15004814 {
		// 15004814（EW30）I18n 原文无条件赋予自身〈速度大幅上升〉2 回合，移除〈速度上升〉与条件择一；
		// 50999505（隐匿）仍交由 b02L06PostCastHiddenLocked / b02L06BattleStartLocked 按真实时点发放。
		out := make([]ActiveBuffSpec, 0, len(specs))
		for _, sp := range specs {
			if sp.ItemShowID == 50999505 || sp.ItemShowID == b02L06ItemSpeedUp {
				continue
			}
			if sp.ItemShowID == b02L06ItemSpeedUpBig {
				sp.Duration = 2
			}
			out = append(out, sp)
		}
		return out
	}
	if !b02L06SpeedChoiceSkills[sk.OverviewID] {
		return specs
	}
	hasBoth := false
	for _, sp := range specs {
		if sp.ItemShowID == b02L06ItemSpeedUp || sp.ItemShowID == b02L06ItemSpeedUpBig {
			hasBoth = true
			break
		}
	}
	if !hasBoth {
		return specs
	}
	hadBuff := t216HasBuffState(actor)
	out := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		// ⑤ 15004812-814 的 Desc2 带 buffItemShow 50999505（〈隐匿〉载体）。原文只允许两个时点：
		// 战斗开始时（仅逐行有「战斗开始时及」前缀的行）与「自身使用普通攻击外的技能后」。
		// 通用 Desc2 落子在每次施放（含普攻/额外行动）都会挂，故由本层摘出，交给
		// b02L06PostCastHiddenLocked / b02L06BattleStartLocked 按真实时点发放（同一 state 载体）。
		if sp.ItemShowID == 50999505 && b02L06PostCastHiddenSkills[sk.OverviewID] {
			continue
		}
		switch sp.ItemShowID {
		case b02L06ItemSpeedUp:
			if hadBuff {
				continue // 有增益 ⇒ 只给「速度大幅上升」
			}
		case b02L06ItemSpeedUpBig:
			if !hadBuff {
				continue // 无增益 ⇒ 只给「速度上升」
			}
		}
		out = append(out, sp)
	}
	return out
}

// ---- SpecAdjust 扩展：⑦ 三状态按原文=100%；⑤ 15004811 目标有增益则不给技能干扰 ----

// b02L06KnownSpecAdjust 是本层对通用 Desc2 落的第二批改写，语义与 t7 的 b02L06SpecAdjust 同类，
// 但覆盖**不同技能**，两处表不相交（t7 三技能不在本函数分支内，反之亦然）。
func b02L06KnownSpecAdjust(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec, targets []*CombatFighter) (int32, int32, bool) {
	if sk == nil || actor == nil {
		return 0, 0, false
	}
	// ⑦ 15004211/212/213/214：原文「有 50% 的概率在攻击前清除敌方目标 1 个增益状态。…无视命中状态
	// 对目标造成〈速度下降〉、〈攻击力下降〉和〈命中率下降〉状态，持续 2 回合」——
	// 50% 只修饰**驱散**句（由 t199 驱散通道消费），三条状态句没有概率词 ⇒ 100%。
	// 旧「单值广播」（t9/K1）把 50% 广播到三条，是已证错误，本任务按原文分句纠正。
	if b02L06NoProbDebuffSkills[sk.OverviewID] && b02L06IsDebuffSpec(sp) {
		return 100, sp.Duration, true
	}
	// ⑤ 15004811「攻击后若目标没有增益状态，对目标造成〈技能干扰〉状态，持续 1 回合」：
	// 条件在**攻击后**判定（本层在落子前取目标当前状态），不成立 ⇒ 概率置 0 即不落子。
	if b02L06InterfereCondSkills[sk.OverviewID] && sp.ItemShowID == b02L06ItemInterfere &&
		b02L06ReAfterAttackNoBuff.MatchString(strings.Join(t12SkillTexts(sk.OverviewID, sk.SkillLevel), "\n")) {
		main := b02L06MainTarget(targets)
		dur := sp.Duration
		if dur <= 0 || dur > 10 {
			dur = 1 // 原文「持续 1 回合」；Desc2 无回合列时以原文为准
		}
		if main == nil || t216HasBuffState(main) {
			return 0, 0, true // 0% ⇒ 通用循环的 prob<=0 分支直接跳过该条
		}
		return 100, dur, true
	}
	return 0, 0, false
}

// b02L06IsDebuffSpec 判定一条 Desc2 spec 是否为减益状态。
//
// 不能只看 sp.IsDebuff：本组 15004211-214 的〈速度下降〉载体行 21000031 的 bsType 实为 0
// （influence=109 / bsIcon=debuff_spddown，配表把这一类下行成了中性类型），只看 Type==2 会漏。
// 因此判据 = bsType==2 **或** bsIcon 以 debuff_ 开头（图标族是原版自己的减益标识）。
func b02L06IsDebuffSpec(sp ActiveBuffSpec) bool {
	if sp.IsDebuff {
		return true
	}
	mgr := config.GetConfigManager()
	if mgr == nil || sp.StateID <= 0 {
		return false
	}
	st, ok := mgr.GetBuffState(sp.StateID)
	if !ok || st == nil {
		return false
	}
	return st.Type == 2 || strings.HasPrefix(st.Icon, "debuff_")
}

// b02L06InterfereCondSkills：「攻击后若目标没有增益状态，对目标造成〈技能干扰〉1 回合」的持有者
// （15004811 与 15004812-814 的同一句话；逐行再校验措辞，缺句即不接管）。
var b02L06InterfereCondSkills = map[int32]bool{
	15004811: true, 15004812: true, 15004813: true, 15004814: true,
}

// b02L06ReAfterAttackNoBuff 是该句的最小必要措辞。
var b02L06ReAfterAttackNoBuff = regexp.MustCompile("攻击后若目标没有增益状态")

// b02L06DispelSpecFixup 修正 15004211-214「攻击前清除敌方目标 1 个增益状态」的**句内概率**。
//
// 根因（已证）：通用 ParseDispelSpecFromDesc 吃的是展示串（ActiveDescFor，数字被 MaskNumbers 掩码），
// 这三行的 lvNDesc 为空 ⇒ 走 I18n 回落并掩码，「有 50% 的概率…清除…」的 50 变成占位符 ⇒ 概率解析不到，
// 落到 DispelSpec 默认的「必定」100%，实测玩家施放时无条件驱散。原文（client_dump/configs_lua/
// I18nData_Xls.lua:22996-23014 逐字）明确是「有 50% 的概率在攻击前清除…」，214 才是无条件。
// 这里用 t199 的**精确未掩码原文**解析补齐（同一份语料，不新造正则表），只作用于这四行。
func b02L06DispelSpecFixup(sk *CombatSkill, spec DispelSpec) (DispelSpec, bool) {
	if sk == nil || sk.SkillLevel <= 0 || !b02L06NoProbDebuffSkills[sk.OverviewID] {
		return spec, false
	}
	st := t199ParseDispel(sk.OverviewID, sk.SkillLevel)
	if st.targetType == 0 {
		return spec, false
	}
	out := spec
	out.IsDispel = true
	out.TargetType = st.targetType
	out.Count = st.count
	// DispelSpec 既有语义：0/100 都表示「必定」；原文写了概率就用原文概率。
	if st.probability > 0 {
		out.Probability = st.probability
	} else {
		out.Probability = 100
	}
	return out, true
}

// b02L06NoProbDebuffSkills：三状态句无概率词的洛贝专武族（15004214 本来就是 100%，
// 一并纳入以保证四条专武行同口径；对 214 返回 100 不改变既有解析值）。
var b02L06NoProbDebuffSkills = map[int32]bool{
	15004211: true, 15004212: true, 15004213: true, 15004214: true,
}
