package combat

import (
	"log"
	"regexp"

	"server/config"
)

// t311：L-BATTLE 剩余明确子句（t275 未覆盖部分）的**通用**生产消费者。
//
// 分工（不碰既有规则）：
//   - t216 B1/B2/B3/B4（能量/推条/减 CD）与 L-ATTACKED ⑤⑥⑦ 原样保留；
//   - t275 B5/B6（护盾/叠层）原样保留；
//   - 本文件只追加：战初可用与 CD 补句、战初状态与首领/电磁条件、
//     每回合/能量/复归禁止周期参数、15901102/15901703/15903709 特殊事件。
//   - 受击减伤与 302 电击不双挂：本文件不实现数值减伤通用 lane（150222 的 20%
//     是该技能自带条件句，走目标侧定点乘区），不碰 attacked_electric 族。
//
// 全部按该技能**该等级原文**（t12Match exact-level）解析；合法等级按配表
// maxLevel 门禁（jsonDescFor 会向前回填，非法高级不得靠回填文本生效）；
// 状态一律取该技能 Desc2 解出的 spec（ActiveBuffSpecsForSkill / f8sSpecByItem），
// 没有载体的不造 state、不猜数值，按 narrow unknown 登记。

// ---- 幂等盐（与 t216 既有键、t275 盐互不冲突）----

const (
	t311SaltUsable      int32 = 111000000
	t311SaltCDReduce    int32 = 112000000
	t311SaltBoss        int32 = 113000000
	t311SaltShield      int32 = 114000000
	t311SaltDodge       int32 = 115000000
	t311SaltSamePos     int32 = 116000000
	t311SaltTasty       int32 = 117000000
	t311SaltLeader      int32 = 118000000
	t311SaltPushDg      int32 = 119000000
	t311SaltThunder     int32 = 120000000
	t311SaltPushCnt     int32 = 121000000
	t311SaltAoe         int32 = 122000000
	t311SaltRevive      int32 = 123000000
	t311SaltCounterBase int32 = 124000000
	t311SaltReviveArm   int32 = 125000000
)

// ---- Desc2 载体键（query_config.py 全 shard 实测，见 REPORT_T311 §2）----

const (
	t311ItemInvincible int32 = 50999501 // 无敌（15014013/14 Desc2）
	t311ItemResistUp   int32 = 50999011 // 状态抵抗上升（15014013/14 Desc2）
	t311ItemShieldHP   int32 = 50999701 // 防护罩（15018304/15021902 族 Desc2）
	t311ItemDodgeUp    int32 = 50999015 // 回避率上升（15019002/15904508/509 Desc2）
	t311ItemDodgeBig   int32 = 50999115 // 回避率大幅上升（15904510 Desc2）
	t311ItemTasty      int32 = 50197310 // 美味速享（15019709 Desc2 首项）
	t311ItemSamePos    int32 = 50192210 // 识藏明锋（15019202/205/206 Desc2 首项）
)

// t311BanReviveInfluence 复归禁止语义键（BuffstateData bsInfluence=5007）。
// 实证：50162210 bsType=1/influence=5007（15022202 Desc2 50999805 解出）。
const t311BanReviveInfluence int32 = 5007

// t311LogOnce 每 key 只打一条日志。
var t311Logged = map[string]bool{}

func t311LogOnce(key, format string, args ...interface{}) {
	if t311Logged[key] {
		return
	}
	t311Logged[key] = true
	log.Printf(format, args...)
}

// ---- 原文正则（exact-level，t12Match）----

var (
	reT311UsableEnter = regexp.MustCompile("以此技能可以使用的状态进入战斗")
	reT311UsableA     = regexp.MustCompile("此技能将处于可使用的状态")
	reT311UsableB     = regexp.MustCompile("处于可使用该技能的状态")
	reT311UsableC     = regexp.MustCompile("技能处于可以使用状态")
	reT311CDReduce    = regexp.MustCompile("战斗开始时[^。]*?减少技能的?冷却时间\\s*(\\d+)\\s*回合")
	reT311BossPush    = regexp.MustCompile("战斗开始时[^。]*?自身行动条推进\\s*([\\d.]+)\\s*%[^。]*?技能冷却时间清零")
	reT311SubAtk      = regexp.MustCompile("当部下攻击时[^。]*?推进自身行动条\\s*([\\d.]+)\\s*%")
	reT311SubDeath    = regexp.MustCompile("当部下死亡时[^。]*?技能冷却时间减少\\s*(\\d+)\\s*回合")
	reT311Cleanse     = regexp.MustCompile("在自身回合开始时[^。]*?清除自身\\s*(\\d+)\\s*个减益状态")
	reT311FirstTurn   = regexp.MustCompile("战斗开始后任意角色回合开始时[^。]*?〈无敌〉和〈状态抵抗上升〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311ShieldSt    = regexp.MustCompile("战斗开始时[^。]*?为全体己方目标赋予\\s*([\\d.]+)\\s*%\\s*自身最大生命值的")
	reT311ShieldEnd   = regexp.MustCompile("自身回合结束时[^。]*?为生命比例最低的我方目标赋予\\s*([\\d.]+)\\s*%[^。]*?最大生命值的")
	reT311ShieldDur   = regexp.MustCompile("〈防护罩〉状态[，,]?持续\\s*(\\d+)\\s*回合")
	reT311Dodge       = regexp.MustCompile("战斗开始时及自身每回合结束时[^。]*?有\\s*(\\d+)\\s*%?\\s*的概率赋予自身〈回避率上升〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311DeflEnergy  = regexp.MustCompile("受到攻击产生偏斜时[^。]*?为自身增加\\s*(\\d+)\\s*能量值")
	reT311SamePos     = regexp.MustCompile("战斗开始时赋予自身及敌方与自身相同位置的目标〈识藏明锋〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311Tasty       = regexp.MustCompile("并在战斗开始时为自身赋予〈美味速享〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311Leader      = regexp.MustCompile("战斗开始时[^。]*?赋予首领攻击力上升与防御力上升状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311PushSelf    = regexp.MustCompile("战斗开始时[^。]*?为自身推进行动条\\s*([\\d.]+)\\s*%")
	reT311DodgeUp     = regexp.MustCompile("战斗开始时[^。]*?赋予自身〈回避率上升〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311DodgeBig    = regexp.MustCompile("战斗开始时[^。]*?赋予自身〈回避率大幅上升〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311DeflCD      = regexp.MustCompile("自身受到攻击偏斜时[^。]*?减少自身技能的冷却时间\\s*(\\d+)\\s*回合")
	reT311Thunder     = regexp.MustCompile("战斗开始时若存在电磁属性的目标[^。]*?赋予自身\\s*(隐匿|防御力上升)\\s*状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311PushElem    = regexp.MustCompile("(?:战斗开始及每\\s*2\\s*次自身回合结束时|战斗开始时)[^。]*?根据己方角色中的较多属性数目[^。]*?4\\s*名同属性角色时推进\\s*([\\d.]+)\\s*%[^。]*?3\\s*名同属性角色时推进\\s*([\\d.]+)\\s*%[^。]*?2\\s*名及以下同属性角色时推进\\s*([\\d.]+)\\s*%")
	reT311PushHead    = regexp.MustCompile("(?:战斗开始及每\\s*2\\s*次自身回合结束时|战斗开始时)[^。]*?根据己方角色数目[^。]*?4\\s*名角色时推进\\s*([\\d.]+)\\s*%[^。]*?3\\s*名角色时推进\\s*([\\d.]+)\\s*%[^。]*?2\\s*名及以下角色时推进\\s*([\\d.]+)\\s*%")
	reT311Every2      = regexp.MustCompile("每\\s*2\\s*次自身回合结束")
	reT311DefEnergy   = regexp.MustCompile("根据自身能量为自身提升防御力[^。]*?自身每\\s*1\\s*点能量[^。]*?提升\\s*([\\d.]+)\\s*%\\s*防御力")
	reT311BanGrant    = regexp.MustCompile("自身回合结束时[^。]*?若有敌方目标处于减益状态[^。]*?赋予自身〈复归禁止〉状态[^。]*?持续\\s*(\\d+)\\s*回合")
	reT311DRDown      = regexp.MustCompile("受到攻击伤害降低\\s*([\\d.]+)\\s*%")
	reT311SpdUp       = regexp.MustCompile("自身速度提升\\s*([\\d.]+)\\s*%")
	reT311Aoe         = regexp.MustCompile("战斗开始时[^。]*?对全体敌方目标造成伤害")
	reT311AoePush     = regexp.MustCompile("同时推进己方全体行动条\\s*([\\d.]+)\\s*%")
	reT311Revive      = regexp.MustCompile("战斗开始时[^。]*?复活己方全部")
	reT311Force       = regexp.MustCompile("队友每进行\\s*(\\d+)\\s*次攻击[^。]*?使自身下\\s*1\\s*次受到攻击时必定\\s*偏斜")
)

// t311LegalLevel 合法等级门禁：配表 maxLevel 以内（jsonDescFor 会向前回填，
// 非法高级不得靠回填文本生效）。
func t311LegalLevel(ovID, lv int32) bool {
	if lv <= 0 {
		return false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return false
	}
	ov, ok := mgr.GetSkillOverview(ovID)
	if !ok || ov == nil || ov.MaxLevel <= 0 {
		return false
	}
	return lv <= ov.MaxLevel
}

// t311EachSkill 按槽位升序遍历持有者技能表。
func t311EachSkill(f *CombatFighter, fn func(sk *CombatSkill)) {
	if f == nil {
		return
	}
	for _, slot := range t114SortedSlots(f) {
		if sk := f.Skills[slot]; sk != nil && sk.OverviewID > 0 && sk.SkillLevel > 0 {
			fn(sk)
		}
	}
}

// t311MatchAny 该技能任一可用子句命中。
func t311MatchAny(ovID, lv int32, res ...*regexp.Regexp) ([]string, bool) {
	for _, re := range res {
		if m, ok := t12Match(ovID, lv, re); ok {
			return m, true
		}
	}
	return nil, false
}

// t311GrantByItemLocked 以该技能 Desc2 的指定 Itemshow 状态施加（持续按原文）。
func (e *CombatEngine) t311GrantByItemLocked(holder *CombatFighter, sk *CombatSkill, item int32, dur int32, label string) bool {
	if e == nil || holder == nil || holder.IsDead || sk == nil || dur <= 0 {
		return false
	}
	sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, item)
	if !ok || sp.StateID <= 0 {
		t311LogOnce("t311-noitem:"+itoa32(sk.OverviewID)+":"+itoa32(item),
			"[Combat] t311 Desc2 载体缺失 skill=%d lv=%d item=%d，跳过", sk.OverviewID, sk.SkillLevel, item)
		return false
	}
	spec := BuffSpecFromConfig(sp.StateID, dur)
	if spec == nil {
		return false
	}
	spec.SourceSide = holder.Side
	spec.SourcePos = holder.Position
	spec.Label = label
	return e.applyBuffLocked(holder.Side, holder.Position, spec)
}

// t311GrantAllSpecsLocked 把该技能 Desc2 全部 spec 按原文持续施加。
// 只用于「单 Desc2 项 + 单战斗开始句」技能（15103411 首领攻防、15981871 电磁条件），
// 多载体技能（15019202 等）必须按名点选，不得整批挂载。
func (e *CombatEngine) t311GrantAllSpecsLocked(holder *CombatFighter, sk *CombatSkill, dur int32, label string, targets ...*CombatFighter) {
	if e == nil || holder == nil || holder.IsDead || sk == nil || dur <= 0 {
		return
	}
	dsts := targets
	if len(dsts) == 0 {
		dsts = []*CombatFighter{holder}
	}
	for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if sp.StateID <= 0 {
			continue
		}
		for _, t := range dsts {
			if t == nil || t.IsDead {
				continue
			}
			spec := BuffSpecFromConfig(sp.StateID, dur)
			if spec == nil {
				continue
			}
			spec.SourceSide = holder.Side
			spec.SourcePos = holder.Position
			spec.Label = label
			e.applyBuffLocked(t.Side, t.Position, spec)
		}
	}
}

// t311BanSpec 取复归禁止载体（Influence==5007 的 Desc2 spec，不过载体 item 键）。
func t311BanSpec(ovID, lv int32) (ActiveBuffSpec, bool) {
	mgr := config.GetConfigManager()
	if mgr == nil {
		return ActiveBuffSpec{}, false
	}
	for _, sp := range ActiveBuffSpecsForSkill(ovID, lv) {
		if st, ok := mgr.GetBuffState(sp.StateID); ok && st != nil && st.Influence == t311BanReviveInfluence {
			return sp, true
		}
	}
	return ActiveBuffSpec{}, false
}

// ---- 战斗开始分发（由 t216BattleStartActorLocked 末尾调用）----

func (e *CombatEngine) t311BattleStartActorLocked(f *CombatFighter) {
	if e == nil || f == nil || f.IsDead || e.passivesDisabled {
		return
	}
	e.t311UsableLocked(f)
	e.t311CDReduceLocked(f)
	e.t311BossStartLocked(f)
	e.t311ShieldStartLocked(f)
	e.t311DodgeStartLocked(f)
	e.t311SamePosLocked(f)
	e.t311TastyLocked(f)
	e.t311LeaderLocked(f)
	e.t311PushDodgeLocked(f)
	e.t311ThunderLocked(f)
	e.t311PushCountStartLocked(f)
	// hero-batch05：普莉西亚 S2「关卡开始时，自身获得 40 基础能量值」（RANK3/5 变体 +20）。
	// 必须早于能量快照：t311DefEnergySnapshotLocked 取的就是授予后的 CP（防御加成基数）。
	e.H05PrishiaBattleStartLocked(f)
	e.t311DefEnergySnapshotLocked(f)
	e.h2YuiS2BattleStartLocked(f)
	// b01/t33：15003404 觉醒 S2 开战为己方生命比例最低者上盾（实现见 hero_batch01.go
	// HeroBatch01RoyceAwakeBattleStartLocked，幂等门内）。
	// 15003402（罗伊斯未觉醒 S2）：evidence_missing — 核实 I18nData_Xls.lua:22450-22453、
	// SkilloverviewData_Xls.json、BuffstateData_Xls.json 与 BuffseverData_Xls.json，
	// 开战句「在战斗开始为己方生命比例最低的目标赋予〈防护罩〉状态」与 15003404 同源均无护盾百分比
	// 与持续回合原证，按红线 6 保持 fail-closed 不伪造系数。
	e.HeroBatch01RoyceAwakeBattleStartLocked(f)
	e.phase2bShortSwordBattleStartLocked(f)
	e.phase2bHomuraBattleStartLocked(f)
	// 特殊事件放最后：真实施放会读场上状态（复活→伤害→清除按原文顺序）。
	e.t311AoeStartLocked(f)
	e.t311ReviveStartLocked(f)
	// B02-G06（lane06/t12）：15004213/214「战斗开始时，若敌方存在〈热熔〉属性战姬，则推进自身
	// 行动条 8%」与 15004812-814「战斗开始时…赋予自身〈隐匿〉」——同总线、自带整场一次幂等门。
	e.b02L06BattleStartLocked(f)
	// SP 蕾拉 S2（15021502/05/08/10）：开局初始化基础反击率（20%/35%），确保首次受击前已就绪。
	e.t311CounterBaseLocked(f)
	e.phase3bS02BattleStartActorLocked(f)
	e.phase3bS03BattleStartLocked(f)
}

func (e *CombatEngine) t311CounterBaseLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltCounterBase, 'w') {
			t296RefreshCounterRateForSkillLocked(f, sk, false)
		}
	})
}

// t311UsableLocked 战初可用：命中可用子句的技能 CurrentCD 清零（只动该技能，
// 不碰其它已用 CD；inheritCD 是形态继承口径，清零实例本身不改继承语义）。
var reT311CompletedEnter = regexp.MustCompile(`以\s*(?:完成冷却|技能冷却完毕)\s*的状态进入战斗`)

func (e *CombatEngine) t311UsableLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if _, ok := t311MatchAny(sk.OverviewID, sk.SkillLevel,
			reT311UsableEnter, reT311UsableA, reT311UsableB, reT311UsableC, reT311CompletedEnter); !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltUsable, 'w') {
			sk.CurrentCD = 0
		}
	})
}

// t311CDReduceLocked 战初 CD 补句（15900103/15900603）：全体自身技能 -N。
func (e *CombatEngine) t311CDReduceLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(f, sk, "battle-start", SkillFWOpCD) {
			return
		}
		n, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311CDReduce)
		if !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltCDReduce, 'w') {
			for _, slot := range t114SortedSlots(f) {
				if s2 := f.Skills[slot]; s2 != nil && !s2.IsPassive && s2.CurrentCD > 0 {
					s2.CurrentCD -= n
					if s2.CurrentCD < 0 {
						s2.CurrentCD = 0
					}
				}
			}
		}
	})
}

// t311BossStartLocked 15900405/407/411/412 首句：推 100 + 全技能 CD 清零。
func (e *CombatEngine) t311BossStartLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311BossPush)
		if !ok || len(m) < 2 {
			return
		}
		pct, ok := t216FltOf(sk.OverviewID, sk.SkillLevel, reT311BossPush)
		if !ok || pct <= 0 {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltBoss, 'w') {
			e.addProceedingLocked(f, float32(pct)/100.0)
			for _, slot := range t114SortedSlots(f) {
				if s2 := f.Skills[slot]; s2 != nil && !s2.IsPassive {
					s2.CurrentCD = 0
				}
			}
		}
	})
}

// t311ShieldStartLocked 15018304 战初全体护盾（MaxHP×N%，持续按原文）。
func (e *CombatEngine) t311ShieldStartLocked(f *CombatFighter) {
	if e.retainedWaveAlly(f) {
		return
	}
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(f, sk, "battle-start", SkillFWOpShield, SkillFWOpApplyStatus) {
			return
		}
		pct, ok := t216FltOf(sk.OverviewID, sk.SkillLevel, reT311ShieldSt)
		if !ok || pct <= 0 {
			return
		}
		dur, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311ShieldDur)
		if !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltShield, 'w') {
			e.t311ShieldGrantLocked(f, sk, pct, dur, e.livingAlliesOrderedLocked(f, false)...)
		}
	})
}

// t311ShieldGrantLocked 护盾落子：载体取 Desc2 护盾族（5099），盾量=持有者 MaxHP×N%。
func (e *CombatEngine) t311ShieldGrantLocked(holder *CombatFighter, sk *CombatSkill, pct float64, dur int32, targets ...*CombatFighter) {
	if e == nil || holder == nil || holder.IsDead || sk == nil || pct <= 0 || dur <= 0 {
		return
	}
	state := int32(0)
	for _, sp := range ActiveBuffSpecsForSkill(sk.OverviewID, sk.SkillLevel) {
		if isShieldBuffState(sp.StateID) {
			state = sp.StateID
			break
		}
	}
	if state == 0 {
		if sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, t311ItemShieldHP); ok && sp.StateID != 0 {
			state = sp.StateID
		}
	}
	if state == 0 {
		t311LogOnce("t311-noshield:"+itoa32(sk.OverviewID),
			"[Combat] t311 护盾载体缺失 skill=%d lv=%d，跳过", sk.OverviewID, sk.SkillLevel)
		return
	}
	amount := int32(float64(holder.MaxHP) * pct / 100.0)
	if amount <= 0 {
		return
	}
	dsts := targets
	if len(dsts) == 0 {
		dsts = []*CombatFighter{holder}
	}
	for _, t := range dsts {
		if t == nil || t.IsDead {
			continue
		}
		e.applyBuffLocked(t.Side, t.Position,
			ShieldBuffSpec(state, dur, amount, "t311:shield:"+itoa32(sk.OverviewID)))
	}
}

// t311DodgeStartLocked 15019002 战初掷骰回避（70-100%，持续按原文）。
func t311HealReceivedPermille(f *CombatFighter) int32 {
	if f == nil {
		return 0
	}
	for _, sk := range f.Skills {
		if sk != nil && sk.OverviewID == 15019002 && t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return 400
		}
	}
	return 0
}

func (e *CombatEngine) t311DodgeStartLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		m, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311Dodge)
		if !ok || len(m) < 3 {
			return
		}
		prob, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311Dodge)
		if !ok {
			return
		}
		dur := parseT12Int(m[2], 0)
		if dur <= 0 {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltDodge, 'w') {
			if e.rollActiveBuffProbabilityLocked(f, prob, "t311:dodge:start:"+itoa32(sk.OverviewID), uint16(f.Position)) {
				e.t311GrantByItemLocked(f, sk, t311ItemDodgeUp, dur, "t311:dodge:"+itoa32(sk.OverviewID))
			}
		}
	})
}

// t311SamePosLocked 15019202/205/206 战初：自身 + 敌方同位 识藏明锋 N 回合。
func (e *CombatEngine) t311SamePosLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		dur, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311SamePos)
		if !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltSamePos, 'w') {
			dsts := []*CombatFighter{f}
			var foeTable map[int32]*CombatFighter
			if f.Side == SideEnemy {
				foeTable = e.Players
			} else {
				foeTable = e.Enemies
			}
			if t := foeTable[f.Position]; t != nil && !t.IsDead {
				dsts = append(dsts, t)
			}
			for _, t := range dsts {
				sp, ok := f8sSpecByItem(sk.OverviewID, sk.SkillLevel, t311ItemSamePos)
				if !ok || sp.StateID <= 0 {
					t311LogOnce("t311-nosamepos:"+itoa32(sk.OverviewID),
						"[Combat] t311 识藏明锋载体缺失 skill=%d lv=%d，跳过", sk.OverviewID, sk.SkillLevel)
					return
				}
				spec := BuffSpecFromConfig(sp.StateID, dur)
				if spec == nil {
					return
				}
				spec.SourceSide = f.Side
				spec.SourcePos = f.Position
				spec.Label = "t311:samepos:" + itoa32(sk.OverviewID)
				e.applyBuffLocked(t.Side, t.Position, spec)
			}
		}
	})
}

// t311TastyLocked 15019709/719 战初美味速享 N 回合。
// 15019719 Desc2 为空，但与 15019709 同 note（SP米尔维斯3技能RANK5）、
// 同 passive 载体 [50197510,50197511]、同句式：共用 50197310（家族载体，非臆造）。
func (e *CombatEngine) t311TastyLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(f, sk, "battle-start", SkillFWOpApplyStatus) {
			return
		}
		dur, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311Tasty)
		if !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltTasty, 'w') {
			if sk.OverviewID == 15019719 {
				spec := BuffSpecFromConfig(t311ItemTasty, dur)
				if spec == nil {
					return
				}
				spec.SourceSide = f.Side
				spec.SourcePos = f.Position
				spec.Label = "t311:tasty:15019719"
				e.applyBuffLocked(f.Side, f.Position, spec)
				return
			}
			e.t311GrantByItemLocked(f, sk, t311ItemTasty, dur, "t311:tasty:"+itoa32(sk.OverviewID))
		}
	})
}

// t311LeaderLocked 15103411 战初：同侧首领（IsBoss，在位存活）攻防上升 N 回合。
// 首领口径：EnemywaveData.bossMark 落到 CombatFighter.IsBoss 的真源（bossmark_test 锁定）。
func (e *CombatEngine) t311LeaderLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		dur, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311Leader)
		if !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltLeader, 'w') {
			var boss *CombatFighter
			for _, pos := range combatPositions() {
				if t := e.teamForSideLocked(f.Side)[pos]; t != nil && !t.IsDead && t.IsBoss {
					boss = t
					break
				}
			}
			if boss == nil {
				t311LogOnce("t311-noboss:"+itoa32(sk.OverviewID),
					"[Combat] t311 首领缺席（同侧无存活 IsBoss）skill=%d，跳过", sk.OverviewID)
				return
			}
			e.t311GrantAllSpecsLocked(f, sk, dur, "t311:leader:"+itoa32(sk.OverviewID), boss)
		}
	})
}

// t311PushDodgeLocked 15904508/509/510 战初推条 + 回避（大幅）N 回合。
func (e *CombatEngine) t311PushDodgeLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		push, ok := t216FltOf(sk.OverviewID, sk.SkillLevel, reT311PushSelf)
		if !ok || push <= 0 {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltPushDg, 'w') {
			if !e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(f, sk, "battle-start", SkillFWOpGauge) {
				e.addProceedingLocked(f, float32(push)/100.0)
			}
			if dur, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311DodgeUp); ok {
				e.t311GrantByItemLocked(f, sk, t311ItemDodgeUp, dur, "t311:pushdg:"+itoa32(sk.OverviewID))
			}
			if dur, ok := t216IntOf(sk.OverviewID, sk.SkillLevel, reT311DodgeBig); ok {
				e.t311GrantByItemLocked(f, sk, t311ItemDodgeBig, dur, "t311:pushdg:"+itoa32(sk.OverviewID))
			}
		}
	})
}

// t311ThunderLocked 15981871-874 战初电磁条件：对侧有存活电磁（Element==3）
// 则赋予自身 Desc2 状态 N 回合（隐匿/防御力上升，单 Desc2 项整批即该对）。
// 目标口径：原文「目标」= 持有者对侧可攻击单位。
func (e *CombatEngine) t311ThunderLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311Thunder)
		if !ok || len(m) < 3 {
			return
		}
		dur := parseT12Int(m[2], 0)
		if dur <= 0 {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltThunder, 'w') {
			var foes map[int32]*CombatFighter
			if f.Side == SideEnemy {
				foes = e.Players
			} else {
				foes = e.Enemies
			}
			found := false
			for _, pos := range combatPositions() {
				if t := foes[pos]; t != nil && !t.IsDead && t.Element == 3 {
					found = true
					break
				}
			}
			if !found {
				return
			}
			e.t311GrantAllSpecsLocked(f, sk, dur, "t311:thunder:"+itoa32(sk.OverviewID), f)
		}
	})
}

// t311PushCountStartLocked 15019102/105/107/108/109 战初按表推条。
func (e *CombatEngine) t311PushCountStartLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltPushCnt, 'w') {
			e.t311PushCountApplyLocked(f, sk)
		}
	})
}

// t311PushCountApplyLocked 按「同属性较多数目 / 己方角色数目」4/3/≤2 推 20/12/5。
func (e *CombatEngine) t311PushCountApplyLocked(f *CombatFighter, sk *CombatSkill) {
	if e == nil || f == nil || f.IsDead || sk == nil {
		return
	}
	pct := 0.0
	if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311PushElem); ok && len(m) >= 4 {
		n := e.t311MaxSameElementLocked(f)
		pct = t311PushBracket(m, n)
	} else if m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311PushHead); ok && len(m) >= 4 {
		n := e.t311LivingAllyCountLocked(f)
		pct = t311PushBracket(m, n)
	} else {
		return
	}
	if pct > 0 {
		e.addProceedingLocked(f, float32(pct)/100.0)
	}
}

// t311PushBracket 4/3/≤2 名档位取数（原文逐字 20/12/5，按解析值取，不写死）。
func t311PushBracket(m []string, n int32) float64 {
	if len(m) < 4 {
		return 0
	}
	p1 := t275Flt(m[1])
	p2 := t275Flt(m[2])
	p3 := t275Flt(m[3])
	switch {
	case n >= 4:
		return p1
	case n == 3:
		return p2
	default:
		return p3
	}
}

// t311MaxSameElementLocked 己方存活单位中「较多属性数目」（含自身，Element 原值）。
func (e *CombatEngine) t311MaxSameElementLocked(f *CombatFighter) int32 {
	counts := map[int32]int32{}
	for _, pos := range combatPositions() {
		if a := e.teamForSideLocked(f.Side)[pos]; a != nil && !a.IsDead {
			counts[a.Element]++
		}
	}
	best := int32(0)
	for _, n := range counts {
		if n > best {
			best = n
		}
	}
	return best
}

// t311LivingAllyCountLocked 己方存活角色数目（含自身）。
func (e *CombatEngine) t311LivingAllyCountLocked(f *CombatFighter) int32 {
	n := int32(0)
	for _, pos := range combatPositions() {
		if a := e.teamForSideLocked(f.Side)[pos]; a != nil && !a.IsDead {
			n++
		}
	}
	return n
}

// t311DefEnergySnapshotLocked 15021902/905/906 战初快照自身能量（回合结束刷新见 turn）。
func (e *CombatEngine) t311DefEnergySnapshotLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if _, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311DefEnergy); !ok {
			return
		}
		f.T311DefEnergy = f.CP
	})
}

// t311AutoCastLocked 战斗开始真实施放（额外行动：不吃 CD/充能/行动权，
// 伤害与状态走 executeSkillLocked 同一生产链）。
func (e *CombatEngine) t311AutoCastLocked(holder *CombatFighter, ovID int32, targetPos int32) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	slot := int32(0)
	found := false
	for _, s := range t114SortedSlots(holder) {
		if sk := holder.Skills[s]; sk != nil && sk.OverviewID == ovID && !sk.IsPassive {
			slot = s
			found = true
			break
		}
	}
	if !found {
		t311LogOnce("t311-noslot:"+itoa32(ovID),
			"[Combat] t311 自动施放无槽位 skill=%d，跳过", ovID)
		return
	}
	e.executeSkillForActorLocked(holder, slot, targetPos, nil, true, false)
}

// t311AoeStartLocked 15901102 战初：真实施放全体伤害（70% 技能干扰走施放链
// Desc2 概率）+ 己方全体推条 N%。
func (e *CombatEngine) t311AoeStartLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if _, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311Aoe); !ok {
			return
		}
		if _, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311AoePush); !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltAoe, 'w') {
			e.t311AutoCastLocked(f, sk.OverviewID, 1)
			if pct, ok := t216FltOf(sk.OverviewID, sk.SkillLevel, reT311AoePush); ok && pct > 0 {
				for _, pos := range combatPositions() {
					if a := e.teamForSideLocked(f.Side)[pos]; a != nil && !a.IsDead {
						e.addProceedingLocked(a, float32(pct)/100.0)
					}
				}
			}
		}
	})
}

// t311ReviveStartLocked 15901703 战初挂起（原版暗区 5 湛蓝剧场口径）：
// 进场 6014 全员存活满血（不提前在 6014 前静默杀随从/扣玩家血，避免客户端看不到随从扣血与开场技演出，
// 也避免开场全灭时 6014 缺少已阵亡玩家）；为持有者推满初始行动条（对齐 15901704.lv1Passive 150000013），
// 在第 1 回合首动（AdvanceTimeline → onActorTurnStartLocked → 6016）先令己方存活随从扣满血阵亡，
// 再由同一回合 6018 正常施放 15901703（场上仅 Boss 存活 → 全体伤害 + 清敌方增益 → 满血复活全部随从 + 自身减速 1 回合 + 进入满 CD）。
func (e *CombatEngine) t311ReviveStartLocked(f *CombatFighter) {
	t311EachSkill(f, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if _, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311Revive); !ok {
			return
		}
		if e.t216BattleStartStampOnce(f, sk.OverviewID+t311SaltReviveArm, 'w') {
			f.T311PendingReviveStartOvID = sk.OverviewID
			f.T311PendingReviveStartWave = e.Wave
			if f.Proceeding < 1.0 {
				f.Proceeding = 1.0
			}
		}
	})
}

// t311NextPendingReviveOpenerLocked 返回当前波次尚未触发战初 15901703 开场技的存活持有者。
// 由 AdvanceTimelineLocked 在常规 highestCharged 之前优先调度，确保开局首动固定归属该 Boss。
func (e *CombatEngine) t311NextPendingReviveOpenerLocked() *CombatFighter {
	if e == nil || e.passivesDisabled {
		return nil
	}
	for _, team := range []map[int32]*CombatFighter{e.Enemies, e.Players} {
		for _, pos := range combatPositions() {
			if f := team[pos]; f != nil && !f.IsDead &&
				f.T311PendingReviveStartOvID > 0 && f.T311PendingReviveStartWave == e.Wave {
				return f
			}
		}
	}
	return nil
}

// t311TriggerPendingReviveStartLocked 在持有者开局首回合开始边界（6016 打包前）执行：
// 己方其余存活随从扣满血死亡，经 6016.preparebelist (51999003) + 6016.deathlist 下发客户端，
// 并开启本回合的开场技施放窗口（随后 6018 施放 15901703 伤害→清增益→复活随从→自身减速 1 回合→进满 CD）。
func (e *CombatEngine) t311TriggerPendingReviveStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return
	}
	ovID := actor.T311PendingReviveStartOvID
	if ovID <= 0 || actor.T311PendingReviveStartWave != e.Wave {
		return
	}
	actor.T311PendingReviveStartOvID = 0
	if !e.t216BattleStartStampOnce(actor, ovID+t311SaltRevive, 'w') {
		return
	}
	actor.T311OpeningReviveCastOvID = ovID
	team := e.teamForSideLocked(actor.Side)
	for _, pos := range combatPositions() {
		a := team[pos]
		if a == nil || a == actor || a.IsDead {
			continue
		}
		dmg := a.HP
		if dmg <= 0 {
			dmg = a.MaxHP
		}
		a.HP = 0
		e.clearSacrificeShieldsLocked(a)
		a.IsDead = true
		e.queueHPCostWireLocked(a, dmg)
		e.recordBoundaryDeathLocked(a)
	}
}

// ---- 回合开始分发（由 onActorTurnStartLocked 调用）----

func (e *CombatEngine) t311TurnStartLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return
	}
	// 15014013/14：战斗开始后「任意角色回合开始时」首次触发（整场战斗一次，
	// 按 BattleID 区分 LoadBattle 新战斗；AdvanceWave 同 battleId 不重放）。
	if e.T311FirstTurnBattle != e.BattleID {
		e.T311FirstTurnBattle = e.BattleID
		e.t311FirstTurnGrantsLocked()
	}
	e.t311TriggerPendingReviveStartLocked(actor)
	e.t311SelfStartCleanseLocked(actor)
}

// t311FirstTurnGrantsLocked 首个回合开始：持有者无敌 + 状态抵抗上升 N 回合。
// 无敌（5001）与抵抗（11）暂无数值消费点：只落 BuffSeq 存在与持续（见台账）。
func (e *CombatEngine) t311FirstTurnGrantsLocked() {
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead {
				continue
			}
			t311EachSkill(f, func(sk *CombatSkill) {
				if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
					return
				}
				dur, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311FirstTurn)
				if !ok {
					return
				}
				e.t311GrantByItemLocked(f, sk, t311ItemInvincible, dur, "t311:first:"+itoa32(sk.OverviewID))
				e.t311GrantByItemLocked(f, sk, t311ItemResistUp, dur, "t311:first:"+itoa32(sk.OverviewID))
			})
		}
	}
}

// t311SelfStartCleanseLocked 15900407/412 自身回合开始：清除自身 N 个减益。
func (e *CombatEngine) t311SelfStartCleanseLocked(actor *CombatFighter) {
	t311EachSkill(actor, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		n, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311Cleanse)
		if !ok {
			return
		}
		e.removeFighterBuffsByTypeLocked(actor, 2, int(n))
	})
}

// ---- 回合结束分发（由 onActorTurnEndLocked 调用）----

func (e *CombatEngine) t311TurnEndLocked(actor *CombatFighter) {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return
	}
	// 15018304 自身回合结束：最低生命比例己方盾。
	t311EachSkill(actor, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(actor, sk, "turn-end", SkillFWOpShield, SkillFWOpApplyStatus) {
			return
		}
		pct, ok := e.t216FltOfLocked(sk.OverviewID, sk.SkillLevel, reT311ShieldEnd)
		if !ok || pct <= 0 {
			return
		}
		dur, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311ShieldDur)
		if !ok {
			return
		}
		if t := e.f8sLowestHPRatioAllyLocked(actor); t != nil {
			e.t311ShieldGrantLocked(actor, sk, pct, dur, t)
		}
	})
	// 15019002 自身回合结束：掷骰回避（无 once，每次都掷）。
	t311EachSkill(actor, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		m, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311Dodge)
		if !ok || len(m) < 3 {
			return
		}
		prob, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311Dodge)
		if !ok {
			return
		}
		dur := parseT12Int(m[2], 0)
		if dur <= 0 {
			return
		}
		if e.rollActiveBuffProbabilityLocked(actor, prob, "t311:dodge:end:"+itoa32(sk.OverviewID), uint16(actor.Position)) {
			e.t311GrantByItemLocked(actor, sk, t311ItemDodgeUp, dur, "t311:dodge:"+itoa32(sk.OverviewID))
		}
	})
	// 15019105/107/108/109 每 2 次自身回合结束：计数到 2 推一次。
	t311EachSkill(actor, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if _, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311Every2); !ok {
			return
		}
		if _, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311PushElem); !ok {
			if _, ok2 := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT311PushHead); !ok2 {
				return
			}
		}
		actor.T311OwnEnds++
		if actor.T311OwnEnds%2 == 0 {
			e.t311PushCountApplyLocked(actor, sk)
		}
	})
	// 15022202/205/206 自身回合结束：敌方有减益则复归禁止 N 回合。
	t311EachSkill(actor, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		dur, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311BanGrant)
		if !ok {
			return
		}
		var foes map[int32]*CombatFighter
		if actor.Side == SideEnemy {
			foes = e.Players
		} else {
			foes = e.Enemies
		}
		// 敌方有减益：沿 foe 表直读（BuffstateData Type==2），与
		// hasLivingTeamDebuffLocked 同判据，不拼 UnitSide 反侧。
		foundFoeDebuff := false
		mgr := config.GetConfigManager()
		if mgr != nil {
			for _, pos := range combatPositions() {
				if t := foes[pos]; t != nil && !t.IsDead {
					for _, b := range t.Buffs {
						if b == nil {
							continue
						}
						if st, ok := mgr.GetBuffState(b.StateID); ok && st != nil && st.Type == 2 {
							foundFoeDebuff = true
							break
						}
					}
				}
				if foundFoeDebuff {
					break
				}
			}
		}
		if !foundFoeDebuff {
			return
		}
		sp, ok := t311BanSpec(sk.OverviewID, sk.SkillLevel)
		if !ok || sp.StateID <= 0 {
			t311LogOnce("t311-noban:"+itoa32(sk.OverviewID),
				"[Combat] t311 复归禁止载体缺失 skill=%d lv=%d，跳过", sk.OverviewID, sk.SkillLevel)
			return
		}
		spec := BuffSpecFromConfig(sp.StateID, dur)
		if spec == nil {
			return
		}
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		spec.Label = "t311:ban:" + itoa32(sk.OverviewID)
		e.applyBuffLocked(actor.Side, actor.Position, spec)
	})
	// 15021902/905/906 场上每次回合结束：刷新全体持有者能量快照。
	for _, team := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, f := range team {
			if f == nil || f.IsDead {
				continue
			}
			e.t311DefEnergySnapshotLocked(f)
		}
	}
}

// ---- 受击偏斜分发（engine_skill 偏斜落点调用）----

// t311OnDeflectedLocked 目标被偏斜后：15019002 +N 能量；15904508-510 全技能 -N CD。
func (e *CombatEngine) t311OnDeflectedLocked(victim, attacker *CombatFighter) {
	if e == nil || victim == nil || victim.IsDead || e.passivesDisabled {
		return
	}
	t311EachSkill(victim, func(sk *CombatSkill) {
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if n, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311DeflEnergy); ok {
			victim.CP += n
			if victim.BaseCP > 0 && victim.CP > victim.BaseCP {
				victim.CP = victim.BaseCP
			}
		}
		if n, ok := e.t216IntOfLocked(sk.OverviewID, sk.SkillLevel, reT311DeflCD); ok {
			for _, slot := range t114SortedSlots(victim) {
				if s2 := victim.Skills[slot]; s2 != nil && s2.CurrentCD > 0 {
					s2.CurrentCD -= n
					if s2.CurrentCD < 0 {
						s2.CurrentCD = 0
					}
				}
			}
		}
	})
}

// t311ConsumeForceDeflect 15903709：队友 4 攻后的下一次受击必定偏斜。
// 置位在 t311OnAttackCastLocked，命中本函数时消费一次（不新增掷骰）。
func (e *CombatEngine) t311ConsumeForceDeflect(target *CombatFighter) bool {
	if e == nil || target == nil || target.IsDead {
		return false
	}
	if !target.T311ForceDeflect {
		return false
	}
	target.T311ForceDeflect = false
	return true
}

// ---- 攻击施放分发（executeSkillLocked 常规行动尾部调用）----

// t311OnAttackCastLocked 常规攻击施放后：15903709 同侧持有者计数；
// 15900405 族同侧持有者（部下=同侧其它存活单位）推条 N%。
func (e *CombatEngine) t311OnAttackCastLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || e.passivesDisabled {
		return
	}
	if sk.IsPassive || sk.Heals {
		return
	}
	if sk.BoxType != 1 {
		return
	}
	for _, pos := range combatPositions() {
		holder := e.teamForSideLocked(actor.Side)[pos]
		if holder == nil || holder.IsDead || holder == actor {
			continue
		}
		t311EachSkill(holder, func(hsk *CombatSkill) {
			if !t311LegalLevel(hsk.OverviewID, hsk.SkillLevel) {
				return
			}
			if n, ok := e.t216IntOfLocked(hsk.OverviewID, hsk.SkillLevel, reT311Force); ok && n > 0 {
				holder.T311AllyAtk++
				if holder.T311AllyAtk >= n {
					holder.T311AllyAtk = 0
					holder.T311ForceDeflect = true
				}
			}
			if pct, ok := e.t216FltOfLocked(hsk.OverviewID, hsk.SkillLevel, reT311SubAtk); ok && pct > 0 {
				e.addProceedingLocked(holder, float32(pct)/100.0)
			}
		})
	}
}

// ---- 死亡分发（onUnitDiedLocked 末尾调用）----

// t311OnUnitDiedLocked 15900405 族：部下（同侧其它单位）死亡时自身技能 -N CD。
func (e *CombatEngine) t311OnUnitDiedLocked(dying *CombatFighter) {
	if e == nil || dying == nil || e.passivesDisabled {
		return
	}
	for _, pos := range combatPositions() {
		holder := e.teamForSideLocked(dying.Side)[pos]
		if holder == nil || holder.IsDead || holder == dying {
			continue
		}
		t311EachSkill(holder, func(hsk *CombatSkill) {
			if !t311LegalLevel(hsk.OverviewID, hsk.SkillLevel) {
				return
			}
			if n, ok := e.t216IntOfLocked(hsk.OverviewID, hsk.SkillLevel, reT311SubDeath); ok {
				for _, slot := range t114SortedSlots(holder) {
					if s2 := holder.Skills[slot]; s2 != nil && s2.CurrentCD > 0 {
						s2.CurrentCD -= n
						if s2.CurrentCD < 0 {
							s2.CurrentCD = 0
						}
					}
				}
			}
		})
	}
}

// ---- 属性派生（buff_query.go 消费）----

// t311DefEnergyScale 15021902/905/906：防御 ×(1+快照能量×N%)。
func t311DefEnergyScale(f *CombatFighter) float64 {
	if f == nil || f.T311DefEnergy <= 0 {
		return 1.0
	}
	var slotBuf [16]int32
	for _, slot := range combatSortedSkillSlotsInto(f, slotBuf[:0]) {
		sk := f.Skills[slot]
		if sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
			continue
		}
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			continue
		}
		if p, ok := t216FltOf(sk.OverviewID, sk.SkillLevel, reT311DefEnergy); ok && p > 0 {
			return 1.0 + float64(f.T311DefEnergy)*p/100.0
		}
	}
	return 1.0
}

// t311SpdScale 15022202/205/206：未处于复归禁止（5007）时速度 ×(1+N%)。
func t311SpdScale(f *CombatFighter) float64 {
	if f == nil || len(f.Skills) == 0 {
		return 1.0
	}
	var slotBuf [16]int32
	found := false
	pct := 0.0
	for _, slot := range combatSortedSkillSlotsInto(f, slotBuf[:0]) {
		sk := f.Skills[slot]
		if sk == nil || sk.OverviewID <= 0 || sk.SkillLevel <= 0 {
			continue
		}
		switch sk.OverviewID {
		case 15022202, 15022205, 15022206:
		default:
			continue
		}
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			continue
		}
		if _, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT311BanGrant); !ok {
			continue
		}
		if p, ok := t216FltOf(sk.OverviewID, sk.SkillLevel, reT311SpdUp); ok && p > 0 {
			pct = p
			found = true
			break
		}
	}
	if !found {
		return 1.0
	}
	if f8sHasInfluence(f, t311BanReviveInfluence) {
		return 1.0
	}
	return 1.0 + pct/100.0
}

// t311BanReviveDRMul 15022202/205/206：处于复归禁止（5007）时受伤 ×(1-N%)。
// 只在伤害链调用（engine_skill !healSkill 乘区），不与受击减伤 lane 双挂。
func (e *CombatEngine) t311BanReviveDRMul(target *CombatFighter) float64 {
	if e == nil || target == nil || target.IsDead {
		return 1.0
	}
	found := false
	pct := 0.0
	t311EachSkill(target, func(sk *CombatSkill) {
		if found {
			return
		}
		switch sk.OverviewID {
		case 15022202, 15022205, 15022206:
		default:
			return
		}
		if !t311LegalLevel(sk.OverviewID, sk.SkillLevel) {
			return
		}
		if p, ok := e.t216FltOfLocked(sk.OverviewID, sk.SkillLevel, reT311DRDown); ok && p > 0 && p < 100 {
			pct = p
			found = true
		}
	})
	if !found {
		return 1.0
	}
	if !f8sHasInfluence(target, t311BanReviveInfluence) {
		return 1.0
	}
	return 1.0 - pct/100.0
}
