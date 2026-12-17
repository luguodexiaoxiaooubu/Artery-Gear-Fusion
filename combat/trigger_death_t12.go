package combat

// t12：被动 / 触发链 / 战斗生命周期 —— 有原证的可实施触发族。
//
// 【本文档的取证纪律】
// 每一族都在**全量子句**上枚举，不是抽查：输入是 t1 已复核的 EFFECT_LEDGER
// （10422 条技能×等级×子句，由配表重切并独立复算 37 项 0 失败），按族正则全表扫描后
// 得到的 ID 集合写死在下面的常量里；同族断言由 full_skill_lifecycle_t12_test.go 的
// 「族完备性」用例在**运行时重新扫全表**并比对，配表一变就会红。
//
// 文本来源一律是 skilltext.DescFor(overviewID, level) —— **未掩码原文**。
// 为什么不走 ActiveDescFor：它会经 MaskNumbers 屏蔽数字（t3 C1 / t73 已论证），
// 概率与百分比一个都拿不到。t5 A3 明确 K1 类解析「改用未掩码文本，与 shobu t122 同型」，
// 本文件照此办理，不动 MaskNumbers 的显示层语义。
//
// 【本文件实现的族（全表枚举结果）】
//
//	族 A  敌方倒下 → 减少自身该技能 CD           2 技能 / 12 子句
//	      15000703 15000704（「赤狐超频」，isPassive=0，skillPos=3，lvNCD=4）
//	      原文：每当场上有敌方目标倒下，减少「赤狐超频」冷却时间1回合。
//
//	族 B  己方角色死亡 → 重置自身全部 CD + 自身追加回合   1 技能 / 1 子句
//	      15005384（「异化」，isPassive=1，skillPos=4，maxLevel=1）
//	      原文：己方角色死亡时，重置自身所有技能的冷却时间并使自身追加回合。
//
//	族 C  自身死亡 → 全体己方 CD -N                1 技能 / 1 子句
//	      15102803（「充能」，isPassive=1，skillPos=2，maxLevel=1）
//	      原文：死亡时，为全体己方目标减少技能冷却时间1回合。
//
//	族 D  受击概率反击 + 反击时追击/减 CD            1 技能 / 6 子句（lv1..lv6）
//	      15005502（「以牙还牙」，isPassive=1，skillPos=2，lvNCD=3）
//	      lv1/lv2 20%、lv3/lv4 25%、lv5/lv6 30%（每级原文不同，逐级解析，不取常数）
//	      原文：被攻击时有20%概率反击敌方。反击时若「以牙还牙」不在冷却中，
//	            则使用「以牙还牙」进行追击。反击时若「以牙还牙」在冷却中，
//	            则减少自身所有技能1回合冷却时间。
//
//	族 E  受到伤害后推进自身行动条 50%             7 技能 / 7 子句（含敌侧 7 个）
//	      15500002 15500004 15500006 15500008 15500010 15500012 15500014
//	      （体验用「被动靶机」，isPassive=1，skillPos=2，maxLevel=1）
//
//	族 F  攻击触发暴击时推进自身行动条 20%          1 技能 / 4 子句
//	      15006402（isPassive=1，skillPos=2，maxLevel=4）
//
//	族 G  该技能击杀目标后推进自身行动条 30%        1 技能 / 6 子句
//	      15000702（isPassive=0，skillPos=2）
//
// 【刻意不实现的族（缺原证，见 docs/analysis/complete_skill_repair_v2/lifecycle/）】
//   · 15910102「其他友方目标死亡时，立即使用〈致新世界〉对全体敌方发动攻击…」
//     —— 需要在死亡事件内**同步执行一次完整技能结算**，会改变阶段数/推送顺序，
//        属协议可见变更，须先有 stage 顺序合同；
//   · 15008103/15008104/15008107「自身存在破魔时，敌方回合开始时推进自身行动条10%」
//     —— 「破魔」是状态条件，state id 与判定口径未取证；
//   · 另有 48 个「击杀/击败」、33 个「回合结束」、30 个「回合开始」、18 个「暴击时」
//     技能（合计 129 个 ID / 458 子句）文本形式离散、多数含未定的条件或叠层语义，
//     逐 ID 清单见交付文档 RESIDUAL_TRIGGERS.md，不在此猜测实现。

import (
	"regexp"
	"sync"

	"server/config"
	"server/skilltext"
)

// 族 A：敌方倒下减自身 CD
const (
	T12EnemyDownCDSkill15000703 int32 = 15000703
	T12EnemyDownCDSkill15000704 int32 = 15000704
)

// 族 B：己方角色死亡 → 重置自身 CD + 追加回合
const T12AllyDeathResetSkill int32 = 15005384

// 族 C：自身死亡 → 全体己方 CD -1
const T12SelfDeathAllyCDSkill int32 = 15102803

// 族 D：受击概率反击（复合被动）
const T12OnHitCounterSkill int32 = 15005502

// 族 E：受到伤害后推进自身行动条 50%
var t12OnHitProceedSkills = map[int32]bool{
	15500002: true, 15500004: true, 15500006: true, 15500008: true,
	15500010: true, 15500012: true, 15500014: true,
}

// 族 F：攻击触发暴击时推进自身行动条 20%
const T12OnCritProceedSkill int32 = 15006402

// 族 G：该技能击杀目标后推进自身行动条 30%
const T12KillProceedSkill int32 = 15000702

// 15910102：塔30层BOSS竖琴师「安魂圆舞曲」——其他友方目标死亡时立即使用「致新世界」
// （Skillsum 11910102）对全体敌方目标发动攻击并有 50% 概率造成攻击力下降 2 回合。
const T12HarpistRequiemSkill int32 = 15910102

var (
	// reT12EnemyDownCD 「每当场上有敌方目标倒下，减少「X」冷却时间N回合」
	reT12EnemyDownCD = regexp.MustCompile("敌方目标倒下.{0,12}?减少.{0,24}?冷却时间\\s*(\\d+)\\s*回合")
	// reT12SelfDeathAllyCD 「死亡时，为全体己方目标减少技能冷却时间N回合」
	reT12SelfDeathAllyCD = regexp.MustCompile("^死亡时.{0,8}?为全体己方目标减少技能冷却时间\\s*(\\d+)\\s*回合")
	// reT12AllyDeathReset 「己方角色死亡时，重置自身所有技能的冷却时间并使自身追加回合」
	reT12AllyDeathReset = regexp.MustCompile("己方角色死亡时.{0,8}?重置自身所有技能的冷却时间")
	// reT12OnHitCounter 「被攻击时有N%概率反击」
	reT12OnHitCounter = regexp.MustCompile("被攻击时有\\s*(\\d+)%\\s*概率\\s*反击")
	// reT12OnHitProceed 「受到伤害后/时推进自身行动条N%」
	reT12OnHitProceed = regexp.MustCompile("受到伤害(?:后|时).{0,16}?推进自身行动条\\s*(\\d+)%")
	// reT12OnCritProceed 「攻击触发暴击时，推进自身行动条N%」
	reT12OnCritProceed = regexp.MustCompile("攻击触发暴击时.{0,8}?推进自身行动条\\s*(\\d+)%")
	// reT12KillProceed 「（若）…击杀了目标…推进…行动条N%」
	reT12KillProceed = regexp.MustCompile("击杀了目标.{0,20}?推进.{0,10}?行动条\\s*(\\d+)%")
)

// t12SkillTexts 取技能某等级的**未掩码原文**候选列表（富文本标签已剥离）。
//
// 为什么是列表而不是单值：配表里文案有两个来源，且覆盖互补——
//  1. SkilloverviewData.lvNDesc（JSON）→ ActiveDescFor(**不掩码**)，
//     全表仅 52% 非空；
//  2. I18nData_Xls 原文 → skilltext.DescFor(**不掩码**，与 shobu t122 同源），
//     只在 JSON 缺失时才被 ActiveDescFor 使用，且那条回落路径会经 MaskNumbers
//     把数字屏蔽掉（所以不能只靠 ActiveDescFor）。
//
// 两个来源都取、依次尝试正则，才能既覆盖 JSON 行也覆盖只有 i18n 的行，
// 同时不触碰 MaskNumbers 的显示层语义（t5 A3）。
//
// t144 修正（根因）：本函数原实现的两个取源层都会**就近填补** ——
// config.ActiveDescFor 在 JSON 缺级时取 ≤n 的最大级、全缺取最小级；其 I18n 层又走
// skilltext.DescForNear（同口径）。于是「overview + 不存在的等级」也能拿到最高级的
// 原文，41 个数值解析点据此读出别的等级的数字（15009302/lv7 maxLevel=6 实测读到
// 20%/16%，15000402/lv6 maxLevel=5 读到 192.9%/50%/40）。
// 现在改为委派 t144ExactTexts：合法等级 + 精确原文，缺则返回空由调用方 fail-closed。
// 语义与证据见 docs/analysis/complete_skill_repair_v2/exact_level_text/。
func t12SkillTexts(overviewID, level int32) []string {
	return t144ExactTexts(overviewID, level)
}

type t12MatchCacheKey struct {
	mgr             *config.ConfigManager
	ov              *config.SkillOverviewConfig
	descTbl         *skilltext.DescTable
	textDescEnabled bool
	overviewID      int32
	level           int32
	re              *regexp.Regexp
}

type t12MatchCacheVal struct {
	groups  []string
	matched bool
}

var t12MatchCache sync.Map // t12MatchCacheKey -> t12MatchCacheVal

// t12Match 在候选原文里找第一个命中 re 的文本，返回捕获组。
func t12Match(overviewID, level int32, re *regexp.Regexp) ([]string, bool) {
	return t12MatchWithFlag(overviewID, level, re, skilltext.TextDescEnabled())
}

// t12MatchLocked uses the CombatEngine's per-operation sampled textDescEnabled flag.
func (e *CombatEngine) t12MatchLocked(overviewID, level int32, re *regexp.Regexp) ([]string, bool) {
	return t12MatchWithFlag(overviewID, level, re, e.textDescEnabledLocked())
}

func t12MatchWithFlag(overviewID, level int32, re *regexp.Regexp, textDescEnabled bool) ([]string, bool) {
	if overviewID <= 0 || level <= 0 || re == nil {
		return nil, false
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil, false
	}
	ov, ok := mgr.GetSkillOverview(overviewID)
	if !ok || ov == nil {
		return nil, false
	}
	if !ov.TextLevelLegal(level) {
		t144IllegalLevelQueries.Add(1)
		return nil, false
	}
	descTbl := skilltext.DefaultDescTable()
	key := t12MatchCacheKey{
		mgr:             mgr,
		ov:              ov,
		descTbl:         descTbl,
		textDescEnabled: textDescEnabled,
		overviewID:      overviewID,
		level:           level,
		re:              re,
	}
	if v, hit := t12MatchCache.Load(key); hit {
		res := v.(t12MatchCacheVal)
		return res.groups, res.matched
	}
	var val t12MatchCacheVal
	for _, text := range t144ExactTextsReadOnlyResolved(mgr, ov, descTbl, overviewID, level, textDescEnabled) {
		if m := re.FindStringSubmatch(text); m != nil {
			val = t12MatchCacheVal{groups: m, matched: true}
			break
		}
	}
	t12MatchCache.Store(key, val)
	return val.groups, val.matched
}

// t12MatchInt 取第一个命中文本的第 1 个捕获组并转 int32。
func t12MatchInt(overviewID, level int32, re *regexp.Regexp) (int32, bool) {
	m, ok := t12Match(overviewID, level, re)
	if !ok {
		return 0, false
	}
	v := parseT12Int(m[1], 0)
	if v <= 0 {
		return 0, false
	}
	return v, true
}

// t12SkillByOverview 取单位技能表里指定 overviewID 的技能（没有则 nil）。
// 技能表以 skillPos 为键，因此按槽位升序遍历，保证同一单位出现多个同 overviewID
// 槽位时结果稳定（配表里没有这种行，但顺序稳定性是字节级测试的前提）。
func t12SkillByOverview(f *CombatFighter, overviewID int32) *CombatSkill {
	if f == nil || overviewID <= 0 || len(f.Skills) == 0 {
		return nil
	}
	slots := make([]int32, 0, len(f.Skills))
	for slot := range f.Skills {
		slots = append(slots, slot)
	}
	sortInt32s(slots)
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk != nil && sk.OverviewID == overviewID {
			return sk
		}
	}
	return nil
}

// t12ReduceAllCooldownsLocked 把单位的全部技能 CD 各减 n 回合（下限 0）。
// 只改 CurrentCD，不碰 Cooldown/InitCD —— 后者是配表常量，改了会永久改变技能节奏。
func t12ReduceAllCooldownsLocked(f *CombatFighter, n int32) int {
	if f == nil || n <= 0 {
		return 0
	}
	changed := 0
	for _, sk := range f.Skills {
		if sk == nil || sk.IsPassive || sk.CurrentCD <= 0 {
			continue
		}
		next := sk.CurrentCD - n
		if next < 0 {
			next = 0
		}
		if next != sk.CurrentCD {
			sk.CurrentCD = next
			changed++
		}
	}
	return changed
}

// t12ResetAllCooldownsLocked 把单位的全部技能 CD 清零（「重置冷却时间」）。
func t12ResetAllCooldownsLocked(f *CombatFighter) int {
	if f == nil {
		return 0
	}
	changed := 0
	for _, sk := range f.Skills {
		if sk == nil || sk.IsPassive || sk.CurrentCD == 0 {
			continue
		}
		sk.CurrentCD = 0
		changed++
	}
	return changed
}

// eachFighterLocked 按「玩家侧→敌方侧、位置升序」遍历，跳过死亡单位。
// 用 combatPositions() 而不是遍历 map：位置口径在本仓是单一定义（weary.go:258），
// 位置 5/6 的处置属 C1 合同、受 t5 A7 前置约束，本文件不另开一套口径。
func (e *CombatEngine) eachFighterLocked(fn func(*CombatFighter)) {
	if e == nil || fn == nil {
		return
	}
	for _, m := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := m[pos]
			if f == nil || f.IsDead {
				continue
			}
			fn(f)
		}
	}
}

// onUnitDiedLocked 是死亡事件总线：由 finishDeathLocked 在「确实死亡」后调用一次。
//
// 派发顺序固定为 A → B → C，且每个 (持有者, 技能) 只处理一次，保证：
//   - 同一次死亡不会让同一个技能 CD 减两次（幂等）；
//   - CD 变更不依赖 map 遍历顺序（可做字节级断言）。
func (e *CombatEngine) onUnitDiedLocked(dying *CombatFighter) {
	if e == nil || dying == nil || !dying.IsDead {
		return
	}
	// BUG-SP-02：阵亡单位不再提供军衔光环，立即重算存活光环并钳位 HP <= EffectiveMaxHP()；
	// 无 RankAura 的单位（如 PVE 敌怪）仅清自身 RankAuraMods，不产生多余日志或开销。
	if len(dying.RankAura) > 0 {
		e.applyRankAuraBuffsCore()
	} else {
		dying.RankAuraMods = nil
	}
	e.superCatOnAnyUnitDiedLocked()

	// 族 A：敌方倒下 → 持有者自身该技能 CD -N。
	// 判据：dying 与持有者**不同阵营**（「场上有敌方目标倒下」以持有者视角定义，
	// 因此敌我双方对称：敌方持有者的「敌方」就是我方）。
	e.eachFighterLocked(func(f *CombatFighter) {
		if f.Side == dying.Side {
			return
		}
		for _, ovID := range []int32{T12EnemyDownCDSkill15000703, T12EnemyDownCDSkill15000704} {
			sk := t12SkillByOverview(f, ovID)
			if sk == nil {
				continue
			}
			n, ok := t12MatchInt(ovID, sk.SkillLevel, reT12EnemyDownCD)
			if !ok {
				continue
			}
			if sk.CurrentCD <= 0 {
				continue // 已经可用，扣到 0 以下无意义（等价于不变）
			}
			next := sk.CurrentCD - n
			if next < 0 {
				next = 0
			}
			sk.CurrentCD = next
		}
	})

	// 族 D（t74）：F6 组5 第二条独立子句「每当场上有目标倒下，击退全体敌人行动条 N%」。
	// 任意 side 的任何真实死亡来源都经过本总线；只看「倒下」这一事实，不看是谁打死的。
	// t226：阵亡事件上的行动条/能量/冷却/治疗/护盾消费者（event_death_t226.go）。
	e.t226OnUnitDiedLocked(dying)
	// t114 死亡事件扩展批（G16b/G29 等，lifecycle_text_t114_kill.go）。
	e.t114OnAnyUnitDownLocked(dying)
	if !e.passivesDisabled {
		e.h2YuiS2OnDeathLocked(dying)
		// B02-G06（lane06/t12）：15004303/311-314「若敌方有目标被击倒，使自身获得隐匿状态，
		// 持续 1 回合」——任意敌方倒下事件，不看击杀者。
		e.b02L06OnUnitDownLocked(dying)
	}
	e.t74OnAnyUnitDownLocked(dying)
	// t114：15021503/15021509「目标被击倒时，为自身减少冷却时间」（每回合 1 次）。
	e.t114OnAnyDownCDLocked(dying)

	// 族 B：己方角色死亡（不含自己）→ 重置自身全部 CD + 自身追加回合。
	// 死亡的单位自身不处理（它已经不能行动，追加回合也进不了队）。
	e.eachFighterLocked(func(f *CombatFighter) {
		if f.Side != dying.Side || f == dying {
			return
		}
		sk := t12SkillByOverview(f, T12AllyDeathResetSkill)
		if sk == nil {
			return
		}
		if _, ok := t12Match(T12AllyDeathResetSkill, sk.SkillLevel, reT12AllyDeathReset); !ok {
			return
		}
		t12ResetAllCooldownsLocked(f)
		// 追加回合走 t39 的唯一文案路径（保留 5115 禁制、死亡边界与队列去重）。
		e.t39QueueExtraTurnLocked(f)
	})

	// 族 C：自身死亡 → 全体己方（存活）CD -N。
	// 持有者就是 dying 本人，因此必须在 dying 已置 IsDead 之后仍然读它的技能表
	// （技能表不随死亡清空），而不是走 eachFighterLocked（会跳过它）。
	if sk := t12SkillByOverview(dying, T12SelfDeathAllyCDSkill); sk != nil {
		if n, ok := t12MatchInt(T12SelfDeathAllyCDSkill, sk.SkillLevel, reT12SelfDeathAllyCD); ok {
			e.eachFighterLocked(func(f *CombatFighter) {
				if f.Side != dying.Side {
					return
				}
				t12ReduceAllCooldownsLocked(f, n)
			})
		}
	}
	// t311：15900405 族部下死亡减 CD（同侧其它存活持有者），同一次死亡只走一次。
	e.t311OnUnitDiedLocked(dying)
	if !e.passivesDisabled {
		e.t12OnAllyDeathHarpistRequiemLocked(dying)
	}
	if e.skillFWLive != nil {
		e.skillFWLive.skillAllEmitDeathLocked(e.CurrentActor, dying)
	}
}

// t12OnAllyDeathHarpistRequiemLocked wires 15910102 (Tower 30F Boss Harpist 「安魂圆舞曲」):
// when another living ally dies while the holder is alive and passives are enabled,
// immediately execute an AoE extra cast via Skillsum 11910102 against all living enemies
// (with active_buffs applying the 50% resistible 50999201 AtkDown 2t).
func (e *CombatEngine) t12OnAllyDeathHarpistRequiemLocked(dying *CombatFighter) {
	if e == nil || e.passivesDisabled || dying == nil || !dying.IsDead {
		return
	}
	e.eachFighterLocked(func(f *CombatFighter) {
		if f.Side != dying.Side || f == dying || f.IsDead || f.HP <= 0 {
			return
		}
		if len(f.Skills) == 0 {
			return
		}
		slots := make([]int32, 0, len(f.Skills))
		for slot := range f.Skills {
			slots = append(slots, slot)
		}
		sortInt32s(slots)
		var reqSlot int32
		var reqSk *CombatSkill
		for _, slot := range slots {
			if s := f.Skills[slot]; s != nil && s.OverviewID == T12HarpistRequiemSkill {
				reqSlot = slot
				reqSk = s
				break
			}
		}
		if reqSk == nil || reqSk.SumID <= 0 || reqSk.BranchID <= 0 {
			return
		}
		foe := e.t35FirstLivingEnemyLocked(f)
		if foe == nil {
			return
		}
		castSk := *reqSk
		if len(reqSk.Rates) > 0 {
			castSk.Rates = append([]float64(nil), reqSk.Rates...)
		}
		castSk.IsPassive = false
		castSk.Passives = nil
		castSk.BoxType = 1
		castSk.TargetAmount = -1
		castSk.TargetOnly = 0
		castSk.IsAOE = true
		e.t35RunExtraLocked(t35ExtraReq{
			actor:            f.ID,
			actorRef:         t35ActorRefForEngineLocked(e, f),
			actorRefRequired: true,
			slot:             reqSlot,
			targetPos:        foe.Position,
			key:              "t12:15910102:" + actorKey(dying),
			stageparam:       4,
			skill:            &castSk,
		})
	})
}

// parseT12Int 把正则捕获组转成 int32，失败时返回 fallback（调用点都给 1，
// 因为族内所有原文都是「1回合」，fallback 与原文一致，不会引入新数值）。
func parseT12Int(s string, fallback int32) int32 {
	v := int32(0)
	if s == "" {
		return fallback
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return fallback
		}
		v = v*10 + int32(c-'0')
		if v > 99 {
			return fallback
		}
	}
	if v <= 0 {
		return fallback
	}
	return v
}
