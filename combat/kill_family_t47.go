package combat

// t47：F6「击杀族」17 组 / 48 ID 的真实击杀事件消费。
//
// 【触发点】engine_skill.go 的 post-skill 域（!isExtraAction），在 t12 族 G（15000702 推进行动条）
// 之后、cpGain 之前调用：参数 kills = directKills（本技能本次施放的真实击杀数，engine_skill.go:857），
// 因此「击杀目标时」「若目标被击杀」「使用「X」击杀目标时」三种原文条件的技能自指口径天然成立，
// 不需要额外的击杀归属推导。
//
// 【数值纪律】所有业务数值（能量值、延长回合数、推进/击退百分比、减 CD 回合数、状态持续回合）
// 逐 ID 逐等级**从 skilltext 原文正则解析**（t12SkillTexts = 未掩码原文，JSON lvNDesc 优先、
// I18n 回落），本文件不写死任何业务数值。写死的只有：
//   - 族成员 ID 集合（资格判定，来源见每组注释）；
//   - 「名字 → overviewID」映射（来源 I18nData_Xls 的 Skilloverview_skillName_* / skillActionName_* 行）。
//
// 【17 组台账】（RESIDUAL_TRIGGERS.md §3 组号）
//
//	组1  15004602/06/11/12/13/14/21/22/23/24  击杀目标时额外获得 N 能量值            → #1 实现
//	组2  15009003/04/11/12/13/14              击杀目标时延长自身全部增益状态 N 回合   → #2 实现
//	组3  15002504/11/12/13/14                 击杀目标时重置该技能的冷却时间          → #3 实现
//	组4  15004303/11/12/13/14                 用「宵暗罗刹」击杀时追加使用「胧灭」    → #4 实现（单段追加，实现假设见函数注释）
//	组5  15007002/11/12/13/14                 「击杀目标时提高暴击伤害，最多叠加4次」  → **真缺值**，见 t47CritDmgStackSkills 注释
//	组6  15007703/15007783                    击杀目标时减少「破晓形态」CD N 回合      → #6 实现
//	组7  15006403/15006404                    击杀目标时重置该技能的冷却时间          → #3 实现（同口径）
//	组8  15005903/15005905                    若目标被击杀则对全体敌方造成〈技能干扰〉→ #8 实现（状态取自 Desc2）
//	组9  15007003/15007004                    若目标被击杀则推进自身 N%（部分等级击退全体敌方 N%）→ #9 实现
//	组10 15006603/15006606                    击杀目标时获得追加回合                  → #10 实现
//	组11 15003004                             用「炎锯惊魂」击杀敌人时赋予自身〈持续恢复〉→ #11 实现（HOT 值见 t5 A9 残差）
//	组12 15005703                             击杀目标时赋予自身〈应急装置〉N 回合     → #12 实现
//	组13 15005704                             同上 + 推进自身 N% 行动条               → #12/#13 实现
//	组14 15002502                             击杀目标时重置该技能的冷却时间          → 既有硬编码 + #3 覆盖判定（幂等）
//	组15 15000702                             若「双刃回旋斩」击杀目标推进自身 30%    → 既有 t12 族 G 已实现，本文件不重复
//	组16 15005202                             若目标被击杀则减少自身所有技能 N 回合   → #16 实现
//	组17 15006102                             用「战斧重劈」「旋风猛袭」击败敌人时增加 N 能量值 → #17 实现

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
)

// #1 击杀获得能量（三重震甲族：base / 觉醒 / 各版本 S3 与 S3 觉醒）。
// t114 扩展：傀儡之王妮欧 15000402/15000405/15000406/15000407/15000408/15000409/15000410
// （原文「击杀目标时，额外获得 40 能量值」，逐级同值，reT47Energy 已覆盖该句式）。
var t47EnergyKillSkills = map[int32]bool{
	15004602: true, 15004606: true, 15004611: true, 15004612: true, 15004613: true,
	15004614: true, 15004621: true, 15004622: true, 15004623: true, 15004624: true,
	15000402: true, 15000405: true, 15000406: true, 15000407: true, 15000408: true,
	15000409: true, 15000410: true,
}

// #2 击杀延长自身全部增益状态。
var t47ExtendGainSkills = map[int32]bool{
	15009003: true, 15009004: true, 15009011: true, 15009012: true, 15009013: true, 15009014: true,
}

// #3/#7/#14 击杀重置「该技能」冷却时间。#14 的 15002502 另有一条既有硬编码路径
// （engine_skill.go post-skill switch），两条都把 CurrentCD 归零，结果幂等。
var t47ResetSelfCDSkills = map[int32]bool{
	15002504: true, 15002511: true, 15002512: true, 15002513: true, 15002514: true,
	15006403: true, 15006404: true,
	15002502: true,
	15000404: true, 15001503: true,
}

// #4 使用「宵暗罗刹」击杀 → 追加使用「胧灭」。
var t47FollowUpSkills = map[int32]bool{
	15004303: true, 15004311: true, 15004312: true, 15004313: true, 15004314: true,
}

// #5「自身任意攻击击杀目标时，提高自身暴击伤害，最多叠加4次」：**真缺值**，不实现。
// 已逐字段查过：SkilloverviewData 5 行的 level1..7（Skillsum 链）/ lvNDesc / lvNDesc2 / lvNPassive /
// skillPos / isPassive / lvNCD，SkillsumData / SkillbranchData / SkillshowData / CombateffectData
// （只有 Prefab 表现行），BuffstateData / BuffeffectData / BuffseverData（无该状态的每层暴伤列）。
// 原文只写「最多叠加4次」而无每层百分比 ⇒ 无值可落；按 1%/层 之类猜值即伪造业务数值，故留空。
var t47CritDmgStackSkills = map[int32]bool{
	15007002: true, 15007011: true, 15007012: true, 15007013: true, 15007014: true,
}

// #6 击杀减「破晓形态」冷却时间。
var t47ReduceNamedCDSkills = map[int32]bool{
	15007703: true, 15007783: true,
}

// t47NamedSkillIDs 名字 → overviewID。来源（work/device_lua_all/I18nData_Xls.lua 行号）：
//
//	破晓形态  Skilloverview_skillName_*：15007702:25985 15007704:26007 15007711:26012
//	          15007712:26017 15007713:26022 15007714:26027 15007782:26037 15007784:26043
//	宵暗罗刹  skillName_15004303:23059 / skillActionName_15004303:23060
//	胧灭      skillName_15004304:23062 / skillActionName_15004304:23063
//
// 名字值里带换行与书名号（如 "忍术\n「胧灭」"），所以匹配一律用 strings.Contains，不用等值比较。
var t47NamedSkillIDs = map[string][]int32{
	"破晓形态": {15007702, 15007704, 15007711, 15007712, 15007713, 15007714, 15007782, 15007784},
	"宵暗罗刹": {15004303, 15004311, 15004312, 15004313, 15004314},
	"胧灭":   {15004304},
}

// #8 若目标被击杀 → 对全体敌方目标造成〈技能干扰〉状态。
var t47InterfereAllEnemySkills = map[int32]bool{
	15005903: true, 15005905: true,
}

// #9 若目标被击杀 → 推进自身行动条 / 击退全体敌方行动条。
var t47KillProceedSkills = map[int32]bool{
	15007003: true, 15007004: true,
}

// #10 击杀目标时获得追加回合（B-P1-06：15006603 为攻城形态 AoE，仅 15006606 特种形态具击杀追加回合）。
var t47KillExtraTurnSkills = map[int32]bool{
	15006606: true,
}

// #11 使用「炎锯惊魂」击杀敌人时赋予自身〈持续恢复〉。
// 炎锯惊魂 = 15003003（skillName:22215）/ 15003004（:22228，本组被动载体）/ 15003083（:22237）。
var t47KillHOTSkills = map[int32]bool{
	15003004: true,
}

var t47HotSkillIDs = map[int32]bool{15003003: true, 15003004: true, 15003083: true}

// #12/#13 击杀赋予自身〈应急装置〉（#13 另推进自身 N% 行动条）。
var t47EmergencyDeviceSkills = map[int32]bool{
	15005703: true, 15005704: true,
}

// #16 若有目标被击杀 → 减少自身所有技能 N 回合冷却时间。
var t47AllCDReduceSkills = map[int32]bool{
	15005202: true,
}

// #17 使用「战斧重劈」「旋风猛袭」击败敌人时增加 N 能量值。
// 战斧重劈 = 15006101:24522 / 15006181:24564；旋风猛袭 = 15006103:24548 / 15006104:24561 / 15006183:24570。
var t47EnergyOnNamedKillSkills = map[int32]bool{
	15006102: true,
}

var t47NamedKillSkillIDs = map[int32]bool{
	15006101: true, 15006181: true,
	15006103: true, 15006104: true, 15006183: true,
}

// 15600103「快速追击」是持有者被动，不参与上面的旧击杀族 ID 台账。
const t47QuickChaseOverviewID int32 = 15600103

var (
	// 「击杀目标时，额外获得30能量值」/「…击败敌人时，增加3能量值」
	reT47Energy = regexp.MustCompile("(?:额外获得|增加)\\s*(\\d+)\\s*能量值")
	// 「击杀目标时，延长自身全部增益状态1回合」
	reT47ExtendGain = regexp.MustCompile("击杀目标时.{0,8}?延长自身全部增益状态\\s*(\\d+)\\s*回合")
	// 「击杀目标时重置该技能的冷却时间」（无数字）
	reT47ResetSelfCD = regexp.MustCompile("击杀目标时重置该技能的冷却时间")
	// 「使用「宵暗罗刹」击杀目标时，[减少必杀技冷却时间1回合，]追加使用「胧灭」」（含 15004311..14）
	reT47FollowUp = regexp.MustCompile("使用「(.{1,12}?)」击杀目标时[，,](?:[^。]{0,20}?[，,])?追加使用「(.{1,12}?)」")
	// 「击杀目标时，减少「破晓形态」的冷却时间2回合」
	reT47ReduceNamedCD = regexp.MustCompile("减少「(.{1,12}?)」的冷却时间\\s*(\\d+)\\s*回合")
	// 「若目标被击杀，则对全体敌方目标造成〈技能干扰〉状态，持续 1 回合」
	reT47Interfere = regexp.MustCompile("若目标被击杀.{0,10}?对全体敌方目标造成〈?(.{1,12}?)〉?状态")
	// 「若目标被击杀，则推进自身行动条30%」
	reT47ProceedSelf = regexp.MustCompile("若目标被击杀.{0,12}?推进自身行动条\\s*(\\d+)%")
	// 「若目标被击杀，则击退全体敌方目标行动条 50%」
	reT47ProceedEnemy = regexp.MustCompile("若目标被击杀.{0,12}?击退全体敌方目标行动条\\s*(\\d+)%")
	// 「击杀目标时获得追加回合」
	reT47ExtraTurn = regexp.MustCompile("击杀目标时获得追加回合")
	// 「戴恩使用「炎锯惊魂」击杀敌人时，会赋予自身〈持续恢复〉状态，持续 2 回合」
	reT47HotSelf = regexp.MustCompile("击杀敌人时.{0,10}?赋予自身〈?(.{1,12}?)〉?状态")
	// 「击杀目标时，为自身赋予〈应急装置〉状态，持续 2 回合[，并推进自身 50% 行动条]」
	reT47Emergency = regexp.MustCompile("击杀目标时.{0,4}?为自身赋予〈?(.{1,12}?)〉?状态")
	// 「…持续 N 回合」：击杀子句里的状态持续回合（#8/#11/#12 用；配表 Desc2 的持续解析对这批技能
	// 会落成 1（15005704「持续 2 回合」被解成 1），原文才是真源，故在此按原文解析）。
	reT47Duration = regexp.MustCompile("持续\\s*(\\d+)\\s*回合")
	// 「…持续 2 回合，并推进自身 50% 行动条」（#13 第二子句）
	reT47ProceedSelfAny = regexp.MustCompile("并推进自身\\s*(\\d+)%\\s*行动条")
	// 「若目标被击杀，则减少自身所有技能1回合冷却时间」
	reT47AllCDReduce = regexp.MustCompile("减少自身所有技能\\s*(\\d+)\\s*回合冷却时间")
	// 「消灭敌人时，推进自身行动条100%」
	reT47QuickChase = regexp.MustCompile("消灭敌人时[，,]?\\s*推进自身行动条\\s*(" + t97NumPat + ")\\s*%")
)

// t47KillFamilyLocked 是本族唯一派发点（顺序固定；每组只处理自己的 ID 集合，互不重叠）。
// res 用于把击杀时刻的冷却变更按真实 cdlist 条目下发（与 engine_skill.go 的 15002502 同口径）。
func (e *CombatEngine) t47KillFamilyLocked(actor *CombatFighter, sk, cooldownSkill *CombatSkill, kills int, res *SkillExecutionResult) float32 {
	if e == nil || !t35IsAlive(actor) || sk == nil || kills <= 0 {
		return 0
	}
	postActionProceeding := float32(0)
	e.t47KillEnergyLocked(actor, sk)
	e.t47KillExtendGainLocked(actor, sk)
	e.t47KillResetSelfCDLocked(actor, cooldownSkill, res)
	// B03 组03(t15)：15006014「使用「地狱变相」击杀目标后，重置「地狱变相」的冷却时间」——
	// 措辞是「后」+ 具名自指，t47 #3 的「时」+「该技能」正则结构上吃不到，故在此并挂同一派发点。
	// 与 #3 互斥（名单不重叠），不会双发。
	e.b3L03KillResetOwnCDLocked(actor, cooldownSkill, kills, res)
	e.t47KillFollowUpLocked(actor, sk)
	e.t47KillReduceNamedCDLocked(actor, sk, res)
	e.t47KillInterfereLocked(actor, sk)
	postActionProceeding += e.t47KillProceedLocked(actor, sk)
	e.t47KillExtraTurnLocked(actor, sk)
	e.t47KillHotLocked(actor, sk)
	postActionProceeding += e.t47KillEmergencyDeviceLocked(actor, sk)
	e.t47KillAllCDReduceLocked(actor, sk, res)
	e.t47KillEnergyOnNamedKillLocked(actor, sk)
	e.t114KillFamilyExtraLocked(actor, sk, kills, res)
	return postActionProceeding
}

// t47QuickChaseGaugeLocked consumes a credited kill from the current cast only.
// The holder relationship is actor-local, so an ally's kill cannot trigger it.
// The caller owns landing semantics: normal actions append this after Proceeding
// reset, while extra actions apply it immediately because their tail does not reset.
func (e *CombatEngine) t47QuickChaseGaugeLocked(actor *CombatFighter, kills int) float32 {
	if e == nil || actor == nil || actor.IsDead || kills <= 0 || e.passivesDisabled {
		return 0
	}
	carrier := t12SkillByOverview(actor, t47QuickChaseOverviewID)
	if carrier == nil || !carrier.IsPassive || carrier.SkillLevel != EnemyAdmissionSkillLevel {
		return 0
	}
	match, ok := t12Match(carrier.OverviewID, carrier.SkillLevel, reT47QuickChase)
	if !ok || len(match) < 2 {
		return 0
	}
	numericPct, err := strconv.ParseInt(match[1], 10, 32)
	if err != nil || numericPct <= 0 || numericPct > 100 {
		return 0
	}
	return float32(numericPct) / 100.0
}

// t47AddEnergyLocked 按原文数值充能，夹到 BaseCP（与 t10 cpGain 同口径：BaseCP<=0 时不充能）。
func (e *CombatEngine) t47AddEnergyLocked(actor *CombatFighter, n int32) int32 {
	if actor == nil || n <= 0 || actor.BaseCP <= 0 {
		return 0
	}
	before := actor.CP
	actor.CP += n
	if actor.CP > actor.BaseCP {
		actor.CP = actor.BaseCP
	}
	gained := actor.CP - before
	if gained > 0 && e != nil && actor != e.CurrentActor {
		e.queueNonActorCPSyncLocked(actor)
	}
	return gained
}

// t47LivingFoesLocked 取施法者的全部存活敌方，按站位升序（map 迭代随机，排序保证可复现）。
func (e *CombatEngine) t47LivingFoesLocked(actor *CombatFighter) []*CombatFighter {
	if e == nil || actor == nil {
		return nil
	}
	pool := e.Enemies
	if actor.Side == SideEnemy {
		pool = e.Players
	}
	out := make([]*CombatFighter, 0, len(pool))
	for pos := int32(1); pos <= 6; pos++ {
		if f := pool[pos]; f != nil && !f.IsDead {
			out = append(out, f)
		}
	}
	return out
}

// t47PushCDUpdateLocked 把一次击杀时刻的冷却变更按真实 cdlist 条目下发（t235 的 pos=站位口径）。
func (e *CombatEngine) t47PushCDUpdateLocked(f *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || f == nil || sk == nil || res == nil {
		return
	}
	if entry := buildCdlistEntry(f, sk, e.Players, e.Enemies); entry != nil {
		res.CooldownUpdates = append(res.CooldownUpdates, entry)
	}
}

// #1 击杀额外获得能量（三重震甲族）。
func (e *CombatEngine) t47KillEnergyLocked(actor *CombatFighter, sk *CombatSkill) {
	if !t47EnergyKillSkills[sk.OverviewID] {
		return
	}
	n, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, reT47Energy)
	if !ok {
		return
	}
	e.t47AddEnergyLocked(actor, n)
}

// #2 击杀延长自身全部增益状态 N 回合。
// 「增益」判定只认 BuffstateData.bsType==1（结构化字段，与 buff_apply 的增益口径一致）；
// 永久状态（Duration<=0）不延长——它们的语义是「跟随整场战斗」，加回合无意义。
func (e *CombatEngine) t47KillExtendGainLocked(actor *CombatFighter, sk *CombatSkill) {
	if !t47ExtendGainSkills[sk.OverviewID] {
		return
	}
	n, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, reT47ExtendGain)
	if !ok {
		return
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return
	}
	for _, b := range actor.Buffs {
		if b == nil || b.Duration <= 0 {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil || st.Type != 1 {
			continue
		}
		b.Duration += n
	}
}

// #3/#7/#14 击杀重置「该技能」的冷却时间。
func (e *CombatEngine) t47KillResetSelfCDLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if !t47ResetSelfCDSkills[sk.OverviewID] {
		return
	}
	if _, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT47ResetSelfCD); !ok {
		return
	}
	if sk.CurrentCD == 0 {
		return
	}
	sk.CurrentCD = 0
	e.t47PushCDUpdateLocked(actor, sk, res)
}

// #4 使用「宵暗罗刹」击杀目标时，追加使用「胧灭」。
//
// t35 修复（t47 原「单段合成」实现假设作废）：改为**真实追加施放**「胧灭」本体 ——
// 走锁内 primitive executeSkillLocked（经 t35RunExtraLocked 事件队列，摊平重入、同 settlement
// 幂等），伤害段数/倍率/暴击/命中全部取自该技能真实 profile，不再用 singleHitDamageLocked
// 合成单段，也不再伪造 stageparam=4 条目（原假设的理由与失效点见 T35 交付文档）。
//
// 同时补齐「胧灭」自己的状态条款（t35 取证，config 权威口径）：
//
//	SkilloverviewData 15004304 lv1Desc「…有50%的概率造成电击状态，持续2回合」，
//	lv1Desc2 = "50999802"；BuffstateData 里 50999802 **不是**状态行，而是 Buffitem(显示)ID，
//	真正状态是 50000331（buffItemShow=50999802、bsIcon=debuff_electric、bsInfluence=10002）。
//
// 实测（t35 探针）：标准施放路径不消费 Desc2 状态，15004304 直接施放后敌方没有任何 buff；
// ActiveBuffSpecsForSkill 给出 Probability=50（与原文一致）、Duration=1（与原文「持续2回合」
// 冲突：本表无字段承载该回合数）。因此概率以原文为准（与 spec 交叉校验），回合数按原文 2，
// 逐目标独立掷骰 + 独立抵抗判定；冲突在交付文档显式记录，不静默取短值。
func t47FollowUpNamedRatePct(ovID, level int32, name string) float64 {
	if ovID == 0 || name == "" {
		return 0
	}
	for _, raw := range t12SkillTexts(ovID, level) {
		clean := t125Strip(raw)
		for _, m := range reT125NamedDamage.FindAllStringSubmatch(clean, -1) {
			if t47NameMatches(m[1], name) {
				if v, err := strconv.ParseFloat(m[2], 64); err == nil && v > 0 && v <= 1000 {
					return v
				}
			}
		}
	}
	return 0
}

func (e *CombatEngine) t47KillFollowUpLocked(actor *CombatFighter, sk *CombatSkill) {
	if !t47FollowUpSkills[sk.OverviewID] {
		return
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT47FollowUp)
	if !ok || !t47NameMatches(m[1], "宵暗罗刹") || !t47NameMatches(m[2], "胧灭") {
		return
	}
	followID := t47NamedSkillIDs["胧灭"][0]
	follow := t12SkillByOverview(actor, followID)
	slot := int32(0)
	if follow != nil {
		slot = t47SlotOfSkill(actor, follow.OverviewID)
	} else if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
		// 真实对战中玩家只装载 1~3 号槽技能（15004304 不占主技能槽），需按配置即时解析。
		if rs := cfgMgr.ResolveSkill(followID, 1); rs != nil {
			follow = skillFromResolved(rs)
			slot = follow.OverviewID
		}
	}
	if follow == nil || slot == 0 {
		return
	}
	target := e.t35FirstLivingEnemyLocked(actor)
	if target == nil {
		return
	}
	followCast := skillFWCloneLiveSkill(follow)
	if ratePct := t47FollowUpNamedRatePct(sk.OverviewID, sk.SkillLevel, "胧灭"); ratePct > 0 {
		followCast.TotalRate = ratePct / 100.0
		followCast.TextRateApplied = true
		followCast.TextRatePct = ratePct
	}
	// 真实追加施放「胧灭」本体（锁内 primitive + 事件队列，摊平重入、同 settlement 幂等）。
	// F-36-1：校正前快照本次施放身份——extra-cast 前的 buffApplySeq 水位。
	// 只校正本次施放成功落子的 buff；预存的同源短 buff 在本次掷骰失败/被抵抗后
	// 保持原有时长自然 tick，不做兜底延长。
	seqBefore := e.buffApplySeq
	e.t35RunExtraLocked(t35ExtraReq{
		actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: target.Position,
		skill: followCast,
		key:   t35EventKey("kagura-follow", actor.ID, target.ID),
	})
	// 附带的电击状态条款（原文口径，见函数头注释）。
	e.t47ApplyShockFromTextLocked(actor, followCast, seqBefore)
}

// t47SlotOfSkill 返回技能在持有者技能表里的槽位（0 = 未持有）。
func t47SlotOfSkill(actor *CombatFighter, ovID int32) int32 {
	if actor == nil {
		return 0
	}
	for slot, s := range actor.Skills {
		if s != nil && s.OverviewID == ovID {
			return slot
		}
	}
	return 0
}

// reT47ShockClause 匹配「有 N% 的概率造成〈电击〉状态，持续 M 回合」。
// 同时兼容 config 文案（无空格、无书名号）与 I18n 文案（带空格与〈〉）。
var reT47ShockClause = regexp.MustCompile("有\\s*(" + t97NumPat + ")\\s*%\\s*的概率造成\\s*(?:〈)?\\s*电击\\s*(?:〉)?\\s*状态\\s*[，,]?\\s*持续\\s*(" + t97NumPat + ")\\s*回合")

// t47ShockFromText 从技能原文解析电击条款（概率%、持续回合）；ok=false 表示原文不含该条款。
func t47ShockFromText(ovID, level int32) (probPct int32, turns int32, ok bool) {
	if m, hit := t12Match(ovID, level, reT47ShockClause); hit {
		return parseT12Int(m[1], 0), parseT12Int(m[2], 0), true
	}
	return 0, 0, false
}

// t47ApplyShockFromTextLocked 按原文概率/回合数对每个存活敌方独立施加「电击」状态。
// t47ApplyShockFromTextLocked 校正/补齐「胧灭」的电击状态。
//
// 事实（t35 实测，修正了「标准路径不消费 Desc2」的先前判断）：
//   - 15004304 的真实施放本身**已经**按 Desc2 施加 50000331（概率走 probabilityRoller、
//     时长走 spec.Duration=1）；先前探针看不到 buff，是因为敌方 128 HP 被一击打死、
//     死亡目标不吃状态（正确语义），并非标准路径缺失。
//   - 因此本函数只做一件原文要求、而标准路径没做到的事：
//     **回合数**：原文「持续2回合」⇒ 把本次施放者自己施加的该状态 Duration 提升到原文值（只升不降）。
//   - 【已删除「未施加兜底」】旧版在 present==0 时按原文概率再施加一次，等于在标准路径
//     已掷骰失败/已被抵抗之后再 roll 一遍，实际概率会被改高，违反任务原文概率不可改的约束。
//     现在概率与抵抗**只有标准路径一次**；若标准路径没有施加，本函数什么都不做。
func (e *CombatEngine) t47ApplyShockFromTextLocked(actor *CombatFighter, follow *CombatSkill, seqBefore uint64) {
	if e == nil || actor == nil || follow == nil || actor.IsDead {
		return
	}
	specs := ActiveBuffSpecsForSkill(follow.OverviewID, follow.SkillLevel)
	if len(specs) == 0 {
		return
	}
	spec := specs[0]
	probPct, turns, ok := t47ShockFromText(follow.OverviewID, follow.SkillLevel)
	if !ok {
		// 原文无该条款：不施加、不校正（未取证不臆造状态）。
		return
	}
	if turns <= 0 {
		turns = spec.Duration
	}
	// 概率/抵抗**只由标准施放路径掷一次**：这里绝不再 roll、不再绕过抵抗。
	// （t35 合同原文：任务概率不可改；掷骰失败/被抵抗/免疫/死亡都不是「未施加」的补救理由。）
	if probPct > 0 && spec.Probability > 0 && probPct != spec.Probability {
		t97LogOnce("t47-shock-prob:"+itoa32(follow.OverviewID)+":"+itoa32(follow.SkillLevel),
			"[Combat] 胧灭电击概率原文与 Desc2 解析不一致（仅记录，两处都不改）")
	}
	// 只校正**本次施放成功落子**的该状态时长（F-36-1）：来源坐标一致是必要非充分条件——
	// 预存的同源 buff 在本次掷骰失败/被抵抗/被免疫后仍满足来源门，若只认来源会被误续期。
	// 充分条件是施加身份：Application.Seq 必须大于本次 extra-cast 前的 buffApplySeq 水位
	// （applyBuffLocked 新施加/同名刷新均重赋 Seq；预存 buff 的 Seq 恒小于水位）。
	targets := e.t47LivingFoesLocked(actor)
	for _, target := range targets {
		for _, b := range target.Buffs {
			if b == nil || b.StateID != spec.StateID {
				continue
			}
			if b.SourcePos != actor.Position || b.SourceSide != actor.Side {
				continue
			}
			if b.Application.Seq <= seqBefore {
				continue
			}
			if b.Duration < turns {
				b.Duration = turns
			}
		}
	}
}

// t47NameMatches 名字表键 vs 原文名字：原文名字带「忍术」+换行+「胧灭」这类前后缀，
// 因此一律用包含判定，不做等值比较。
func t47NameMatches(text, name string) bool {
	return strings.Contains(text, name)
}

// #6 击杀减少「破晓形态」N 回合冷却时间。
// 目标技能按名称表（I18n skillName 行）在**持有者自己的技能表**里反查，取第一个命中的槽位；
// 命中后 CurrentCD -= N（下限 0）并下发 cdlist 条目。
func (e *CombatEngine) t47KillReduceNamedCDLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if !t47ReduceNamedCDSkills[sk.OverviewID] {
		return
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT47ReduceNamedCD)
	if !ok || !t47NameMatches(m[1], "破晓形态") {
		return
	}
	n := parseT12Int(m[2], 1)
	if n <= 0 {
		return
	}
	for _, targetID := range t47NamedSkillIDs["破晓形态"] {
		target := t12SkillByOverview(actor, targetID)
		if target == nil || target.CurrentCD <= 0 {
			continue
		}
		next := target.CurrentCD - n
		if next < 0 {
			next = 0
		}
		if next == target.CurrentCD {
			continue
		}
		target.CurrentCD = next
		e.t47PushCDUpdateLocked(actor, target, res)
		return
	}
}

// #8 若目标被击杀，则对全体敌方目标造成〈技能干扰〉状态。
// 状态 ID 不写死：走技能自己的 Desc2 通道（ActiveBuffSpecsForSkill），
// 再用 ItemshowData 名称与原文〈…〉里的名字对齐，确保「原文说的名字」=「实际挂的状态」。
func (e *CombatEngine) t47KillInterfereLocked(actor *CombatFighter, sk *CombatSkill) {
	if !t47InterfereAllEnemySkills[sk.OverviewID] {
		return
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT47Interfere)
	if !ok {
		return
	}
	name := m[1]
	specs := t47NamedSpecs(sk.OverviewID, sk.SkillLevel, name)
	if len(specs) == 0 {
		return
	}
	recipients := e.t47LivingFoesLocked(actor)
	if len(recipients) == 0 {
		return
	}
	for idx, sp := range specs {
		if sp.Probability <= 0 || !e.rollActiveBuffProbabilityLocked(nil, sp.Probability, "t47:kill:"+itoa32(sk.OverviewID)+":"+itoa32(sp.StateID), uint16(idx)) {
			continue
		}
		spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(sk.OverviewID, sk.SkillLevel, sp.Duration))
		if spec == nil {
			continue
		}
		spec.Label = "t47:kill:" + itoa32(sk.OverviewID)
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		for _, rc := range recipients {
			if rc == nil || rc.IsDead {
				continue
			}
			if e.stateResistBlockLocked(actor, rc, resistGateSpecFromActive(sp, true), "t47:kill:"+itoa32(sk.OverviewID)+":"+itoa32(sp.StateID)+":resist", uint16(rc.Position)) != resistNotBlocked {
				e.queueBuffEffectLocked(buffEffectWire{
					Side: string(rc.Side), Pos: rc.Position, EffectID: PseudoBuffEffectResist,
				})
				continue
			}
			e.applyBuffLocked(rc.Side, rc.Position, spec)
		}
	}
}

// t47DurationFor 取击杀子句里的「持续 N 回合」作为状态时长；抽不到时回落配表解析值。
// 上限 10 与 parseActiveDurations / batch6/7 的时长边界一致（越界视为解析失败）。
func t47DurationFor(overviewID, level int32, fallback int32) int32 {
	if n, ok := t12MatchInt(overviewID, level, reT47Duration); ok && n <= 10 {
		return n
	}
	return fallback
}

// t47NamedSpecs 取某技能某等级的解算状态规格，并只保留 Itemshow 名称与原文名字一致的条目。
func t47NamedSpecs(overviewID, level int32, name string) []ActiveBuffSpec {
	all := ActiveBuffSpecsForSkill(overviewID, level)
	if len(all) == 0 {
		return nil
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return nil
	}
	out := make([]ActiveBuffSpec, 0, len(all))
	for _, sp := range all {
		show, ok := mgr.GetItemShow(sp.ItemShowID)
		if !ok || show == nil {
			continue
		}
		if !strings.Contains(show.Name, name) {
			continue
		}
		out = append(out, sp)
	}
	return out
}

// #9 若目标被击杀 → 推进自身行动条 N%（部分等级写的是「击退全体敌方行动条 N%」）。
// 两种原文都逐等级解析：先试「推进自身」，再试「击退全体敌方」，命中哪个走哪个。
func (e *CombatEngine) t47KillProceedLocked(actor *CombatFighter, sk *CombatSkill) float32 {
	if !t47KillProceedSkills[sk.OverviewID] {
		return 0
	}
	if pct, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, reT47ProceedSelf); ok && pct <= 100 {
		return float32(pct) / 100.0
	}
	if pct, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, reT47ProceedEnemy); ok && pct <= 100 {
		for _, foe := range e.t47LivingFoesLocked(actor) {
			e.addProceedingLocked(foe, -float32(pct)/100.0)
		}
	}
	return 0
}

// #10 击杀目标时获得追加回合。
func (e *CombatEngine) t47KillExtraTurnLocked(actor *CombatFighter, sk *CombatSkill) {
	if !t47KillExtraTurnSkills[sk.OverviewID] {
		return
	}
	if _, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT47ExtraTurn); !ok {
		return
	}
	// 走 t39 唯一文案路径：保留 5115 禁制、死亡边界与队列去重。
	e.t39QueueExtraTurnLocked(actor)
}

// #11 使用「炎锯惊魂」击杀敌人时赋予自身〈持续恢复〉状态。
// 触发条件：本次施放的技能属于「炎锯惊魂」名称族；原文/持续回合取自被动载体 15003004
// （该行是本组唯一带此子句的 overview）。状态与持续回合仍由 Desc2 通道解算（t278 已给出 d=2）。
// 残差：每回合回复量（HOT 值）按 t5 A9 仍未取证，本函数只负责「击杀 → 上状态」，
// 不写任何回复数值。
func (e *CombatEngine) t47KillHotLocked(actor *CombatFighter, sk *CombatSkill) {
	if !t47HotSkillIDs[sk.OverviewID] {
		return
	}
	carrier := sk
	if !t47KillHOTSkills[carrier.OverviewID] {
		if owned := t12SkillByOverview(actor, 15003004); owned != nil {
			carrier = owned
		} else {
			return
		}
	}
	m, ok := t12Match(carrier.OverviewID, carrier.SkillLevel, reT47HotSelf)
	if !ok || !t47NameMatches(m[1], "持续恢复") {
		return
	}
	for _, sp := range t47NamedSpecs(carrier.OverviewID, carrier.SkillLevel, m[1]) {
		spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(carrier.OverviewID, carrier.SkillLevel, sp.Duration))
		if spec == nil {
			continue
		}
		spec.Label = "t47:kill:" + itoa32(carrier.OverviewID)
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		spec.SkipFirstTick = e.CurrentActor == actor
		e.applyBuffLocked(actor.Side, actor.Position, spec)
	}
}

// #12/#13 击杀目标时，为自身赋予〈应急装置〉状态，持续 N 回合（#13 另推进自身 N% 行动条）。
func (e *CombatEngine) t47KillEmergencyDeviceLocked(actor *CombatFighter, sk *CombatSkill) float32 {
	if !t47EmergencyDeviceSkills[sk.OverviewID] {
		return 0
	}
	m, ok := t12Match(sk.OverviewID, sk.SkillLevel, reT47Emergency)
	if !ok {
		return 0
	}
	for _, sp := range t47NamedSpecs(sk.OverviewID, sk.SkillLevel, m[1]) {
		spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(sk.OverviewID, sk.SkillLevel, sp.Duration))
		if spec == nil {
			continue
		}
		spec.Label = "t47:kill:" + itoa32(sk.OverviewID)
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		e.applyBuffLocked(actor.Side, actor.Position, spec)
	}
	// #13：同一条原文里的第二子句「并推进自身 N% 行动条」，数值逐等级解析。
	if pct, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, reT47ProceedSelfAny); ok && pct <= 100 {
		return float32(pct) / 100.0
	}
	return 0
}

// #16 若有目标被击杀，则减少自身所有技能 N 回合冷却时间。
func (e *CombatEngine) t47KillAllCDReduceLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if !t47AllCDReduceSkills[sk.OverviewID] {
		return
	}
	n, ok := t12MatchInt(sk.OverviewID, sk.SkillLevel, reT47AllCDReduce)
	if !ok {
		return
	}
	for _, slot := range sortedSkillSlots(actor) {
		one := actor.Skills[slot]
		if one == nil || one.IsPassive || one.CurrentCD <= 0 {
			continue
		}
		next := one.CurrentCD - n
		if next < 0 {
			next = 0
		}
		if next == one.CurrentCD {
			continue
		}
		one.CurrentCD = next
		e.t47PushCDUpdateLocked(actor, one, res)
	}
}

// #17 使用「战斧重劈」「旋风猛袭」击败敌人时增加 N 能量值（能量值逐等级解析：L1..L6）。
//
// t78 两处口径修正（都只改「值/资格从哪来」，不动句式、不动发放函数）：
//  1. 资格：优先用**原文具名反解**（「战斧重劈」「旋风猛袭」∩ 持有者已装备槽位唯一命中），
//     t47NamedKillSkillIDs 降级为「原文解析不出可用名字」时的兜底，不再作为唯一判据；
//  2. 数值：改用 t78I18nMatchInt（I18n 精确原文优先）。15006102 的配表 JSON 是**已证降级**副本
//     （写「增加3能量值 / 能量值达到5」），I18n 原文是「增加 60 能量值 / 达到 100」。
func (e *CombatEngine) t47KillEnergyOnNamedKillLocked(actor *CombatFighter, sk *CombatSkill) {
	carrier := t12SkillByOverview(actor, 15006102)
	if carrier == nil || !t47EnergyOnNamedKillSkills[carrier.OverviewID] {
		return
	}
	if allow, ok := t78NamedKillAllowedIDs(actor, carrier); ok {
		if !allow[sk.OverviewID] {
			return
		}
	} else if !t47NamedKillSkillIDs[sk.OverviewID] {
		return
	}
	n, ok := t78I18nMatchInt(carrier.OverviewID, carrier.SkillLevel, reT47Energy)
	if !ok {
		return
	}
	e.t47AddEnergyLocked(actor, n)
}
