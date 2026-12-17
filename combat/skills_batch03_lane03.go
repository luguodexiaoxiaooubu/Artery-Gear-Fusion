package combat

// skills_batch03_lane03 —— 第三批组03（B03-G03，五位战姬）原文明示但此前无真实消费者的战斗条款。
//
// 【归属（CONTRACTS.md B03-G03，skillInfo 逐字；ArmorgirlData server 源定向行查）】
//   10000060 零天刃出云       skillInfo=[15006001,15006002,15006003] type=1 rankAg=0 open=0
//   10000061 红榴骑士维尔贝娜 skillInfo=[15006101,15006102,15006103] type=1 rankAg=0
//   10000062 白薇骑士伊莎贝尔 skillInfo=[15006201,15006202,15006203] type=1 rankAg=0 open=0
//   10000063 时之魔法少女爱丽丝 skillInfo=[15006301,15006302,15006303] type=1 rankAg=0
//   10000064 急行瞪羚格蕾丝    skillInfo=[15006401,15006402,15006403] type=1 rankAg=0
//   exSkill（176 / [5,72,100] / [25,26,27] / [63,65,66] / [4,5,6]）为远征非战斗，不计入。
//
// 【本文件的判定纪律】
//   - 数值/概率/持续/回合数一律从该技能该等级的 exact-level 原文解析（t144ExactTexts，
//     合法等级 + 精确原文），解析不到即 fail-closed，绝不套用别级或别技能的数字；
//   - 状态 identity 不写死：一律走 ActiveBuffSpecsForSkill / BuffstateData 语义族；
//   - 每条子句只在唯一真实时点消费一次，并写明该时点为什么是它（不新开第二套时序）；
//   - 与既有消费者互斥/让位时显式登记，绝不双扣。
//
// 【已由既有消费者覆盖、本文件不再重复的条款（逐条见 REPORT.md 逐人台账）】
//   - 15006001「赋予自身〈攻击力上升〉持续 1 回合」→ active_buffs 通用 Desc2 管线
//     （spec item=50999001 → state=40102124，BoxType==1 自增益路由到施法者）
//   - 15006002「敌方回合结束时，若自身生命低于 50%，清 2 减益 + 攻升 2 回合，每 2 回合 1 次」
//     → event_round_t225.go t225End06002（t225RoundOVs[15006002]）
//   - 15006101「35/40/50% 防御力下降 2 回合」→ active_buffs 通用 Desc2（40403105）
//   - 15006102「能量值达到 N 消耗全部能量进入〈怪力〉」→ boundary_f7f8_t35.go
//     （t35BoundaryRules[15006102]；阈值 100 取自 I18n 原文。t24 起该规则**默认生效**
//     —— 原文与客户端配表两源一致，不再按「争议默认关」排除；显式 0 可关闭回滚）
//   - 15006102「使用「战斧重劈」和「旋风猛袭」击败敌人时增加 N 能量值」
//     → named_kill_energy_t78.go（I18n 原文优先，60）
//   - 15006102「处于〈怪力〉状态，攻击后使用「凯旋挥击」追击全体」→ residual_named_t182.go
//   - 15006102〈怪力〉Desc2 载体（50061210，持续 3）→ active_buffs 通用 Desc2
//   - 15006201/202/203 Desc2 状态 → active_buffs 通用 Desc2（概率/持续时间逐级已正确）
//   - 15006302「使除自身以外单体己方目标获得〈追加回合〉」→ engine_skill.go
//     extraTurnSingleOtherAlly（applyTextExtraTurnGrantLocked）
//   - 15006303「目标各自有 N% 概率速度下降 2 回合」→ active_buffs Desc2（50000049）
//   - 15006402「攻击触发暴击时推进自身行动条 20%」→ trigger_onhit_t12.go 族 F
//   - 15006403「击杀目标时重置该技能的冷却时间」→ kill_family_t47.go #3
//
// 【本文件新增消费的条款】
//   §1  15006002 单次受到技能伤害上限 90/85/80/75/70%
//   §2  15006003 自身每损失 1% 生命值伤害提高 0.3%（逐施放乘区）
//   §3  15006003 本次攻击偏斜时追加一次「地狱变相」（同次施放至多一次）
//   §4  15006103 〈怪力〉状态下本技能伤害提高 15%
//   §5  15006201 命中时「随机造成三种状态中的 1 种」（三选一，非三条齐挂）
//   §6  15006203 解除目标身上全部〈增益状态〉（全体）
//   §7  15006301 推进随机 1 名我方目标行动条 15%
//   §8  15006302 「；推进自身行动条 N%」
//   §9  15006401 暴击则减少自身全部技能 1 回合冷却（并入 t213 同一解析/投递）
//   §10 15006402 自身暴击率上升 N%（被动派生量，与 t54 的暴击抗性同一处合成）
//   §11 15006403 目标每损失 1% 生命值伤害提高 0.2%（逐目标乘区）

import (
	"log"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"server/skilltext"
)

type b3L03CacheKey struct {
	key  combatSkillTextParseKey
	kind string
}

type b3L03IntBool struct {
	v  int32
	ok bool
}

type b3L03FloatBool struct {
	v  float64
	ok bool
}

type b3L03StepPctResult struct {
	step int32
	pct  float64
	ok   bool
}

type b3L03RandomOneOfResult struct {
	prob  int32
	names []string
	dur   int32
	ok    bool
}

type b3L03DeflectCritResult struct {
	per    int32
	step   float64
	capPct float64
	ok     bool
}

var b3L03ParseCache sync.Map // b3L03CacheKey -> typed result

// ---------------------------------------------------------------------------
// 归属名单（灰度面：置空即回滚全部组03 新增消费）
// ---------------------------------------------------------------------------

// b3L03SkillIDs 是组03 五位战姬的全部自有战斗归属技能 —— 基础 15 条 + 觉醒/专武
// 全部**合法变体**（同一 skillPos 的替换版本），共 28 条。
//
// 【为什么必须收变体】变体不是"另一个技能"，而是**同一技能槽的替代 overviewID**：
//   - 觉醒：AwakeData_Xls 每名战姬第 3 行（main="skill"，mainNum=[基础, 觉醒]）——
//     10000060→15006003/15006004，10000061→15006103/15006104，10000062→15006203/15006204，
//     10000063→15006302/15006304，10000064→15006403/15006404；
//   - 专武：ExclusiveweaponlevellinkData_Xls milestone 行 skillChange=[before,after] 链——
//     武器 1060（agId 10000060）lv1/10/20/30 = 15006004→11→12→13→14，
//     武器 1062（agId 10000062）lv1/10/20/30 = 15006204→11→12→13→14。
//     10000061/10000063/10000064 在 ExclusiveweaponData_Xls **无武器行**（实测 0 条）。
//
// 变体携带的数值条款与基础版**不完全相同**（专武逐阶加"至多提升 N%"上限、偏斜叠暴击伤害、
// 低血吸血、击杀重置 CD），因此只登记基础 15 条会让专武/觉醒形态在引擎内整段 fail-closed。
// 每个解析点仍然逐次按**该 overviewID 该等级**的 exact-level 原文取值，收窄不放宽。
//
// 任何解析函数都先确认 overviewID 在该集合内，再把数值交给原文解析，绝不按 hero id 猜规则。
var b3L03SkillIDs = map[int32]bool{
	// 基础 15 条（skillInfo 逐字）
	15006001: true, 15006002: true, 15006003: true,
	15006101: true, 15006102: true, 15006103: true,
	15006201: true, 15006202: true, 15006203: true,
	15006301: true, 15006302: true, 15006303: true,
	15006401: true, 15006402: true, 15006403: true,
	// 觉醒变体（AwakeData mainNum 第二项）
	15006004: true, 15006104: true, 15006204: true, 15006304: true, 15006404: true,
	// 专武变体（skillChange 链 +1/+10/+20/+30）
	15006011: true, 15006012: true, 15006013: true, 15006014: true,
	15006211: true, 15006212: true, 15006213: true, 15006214: true,
}

// b3L03Texts 取该技能该等级的 exact-level 原文候选（与 t144 同一唯一取源口）。
// 越级/缺级一律返回空 ⇒ 调用方 fail-closed。
func b3L03Texts(ovID, level int32) []string {
	if !b3L03SkillIDs[ovID] {
		return nil
	}
	return t144ExactTexts(ovID, level)
}

// b3L03ParsePctIn 在**同一句**里按 re 取第一个数值（小数也接受）。
// mustContain 把数值限定在正确子句内；不命中返回 ok=false（不猜、不跨句取值）。
func b3L03ParsePctIn(ovID, level int32, re *regexp.Regexp, mustContain string) (float64, bool) {
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				if mustContain != "" && !strings.Contains(sentence, mustContain) {
					continue
				}
				m := re.FindStringSubmatch(sentence)
				if len(m) < 2 {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
				if err != nil {
					continue
				}
				return v, true
			}
		}
	}
	return 0, false
}

// b3L03ParseIntIn 同上，但取整数并校验区间。
func b3L03ParseIntIn(ovID, level int32, re *regexp.Regexp, mustContain string, lo, hi int64) (int32, bool) {
	v, ok := b3L03ParsePctIn(ovID, level, re, mustContain)
	if !ok {
		return 0, false
	}
	n := int64(v)
	if float64(n) != v || n < lo || n > hi {
		return 0, false
	}
	return int32(n), true
}

// ---------------------------------------------------------------------------
// §1 15006002「自身受到单次受到的技能伤害不会超过自身生命最大值的 N%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L5：90 / 85 / 80 / 75 / 70%）：
//
//	自身受到单次受到的技能伤害不会超过自身生命最大值的 90% ；敌方回合结束时，若自身生命比例
//	低于 50% ，则为自身清除 2 个减益状态后，追加使用「苦乐业报」，赋予自身〈攻击力上升〉
//	状态，持续 2 回合。该技能每 2 回合可触发 1 次。
//
// 【为什么此前不下发】全仓「单次受到…不会超过自身生命最大值的 N%」只有两条既有实现：
//   - supplement_t54.go reT54DamageCap：原文是「单次受到的**伤害量**不会超过最大生命值」，
//     载体写死 15007482（豪情）单一技能；
//   - hero_batch06.go reB06ShuraCap：原文与本句完全同构（都限定「技能伤害」），
//     但载体写死修罗 S2 族 b06ShuraFamily（8 个 id）。
//
// 本句措辞与修罗同构却不在任何名单里 ⇒ 生产环境 15006002 持有者对技能伤害**没有上限**。
// 这里不改那两处的名单（那是别的任务的灰度面），只提供**同一 hook 位**的组03 谓词，
// 三处取最小（与 t296/t54「取更小者」同口径）。
//
// 【基量】原文「自身生命最大值」⇒ EffectiveMaxHP()（含 buff 的生命百分比修正），
// 与 t54/t296/b06 三处同口径，不是构建期常量快照。
//
// 【时点】engine_skill.go 受击块：所有乘算减伤之后、护盾吸收之前 —— 与 t54 同点，
// 因为原文限的是「受到的伤害量」，先夹取再吸收才能保证破盾余量不超上限。
// 原文逐字限定「技能伤害」，本 hook 位于技能施放段内，天然满足。

var reB3L03SingleHitCap = regexp.MustCompile(`单次受到的技能伤害不会超过自身生命最大值的\s*([0-9]+)\s*%`)

// b3L03SingleHitCapSkill 返回持有者身上 15006002 的技能槽（没有则 nil）。
func b3L03SingleHitCapSkill(f *CombatFighter) *CombatSkill {
	return t12SkillByOverview(f, 15006002)
}

// b3L03SingleHitCapPct 返回 15006002 该等级的单次技能伤害上限百分比（1..100）。
func b3L03SingleHitCapPct(sk *CombatSkill) (int32, bool) {
	if sk == nil || !b3L03SkillIDs[sk.OverviewID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "singleHitCap"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03IntBool)
		return res.v, res.ok
	}
	pct, ok := b3L03ParseIntIn(sk.OverviewID, sk.SkillLevel, reB3L03SingleHitCap, `单次受到的技能伤害`, 1, 100)
	b3L03ParseCache.Store(ck, b3L03IntBool{v: pct, ok: ok})
	return pct, ok
}

// b3L03CapIncomingHitLocked 对「单次受到的技能伤害」应用 15006002 的百分比上限。
// 返回 (可能被夹取后的伤害, 是否真的夹取过)。dmg<=0 不夹取。调用方必须已持 e.mu。
func (e *CombatEngine) b3L03CapIncomingHitLocked(victim *CombatFighter, dmg int32) (int32, bool) {
	if e == nil || victim == nil || dmg <= 0 {
		return dmg, false
	}
	// 序章（passivesDisabled）不装配被动：本上限同样不生效（与 t54 同口径）。
	if e.passivesDisabled {
		return dmg, false
	}
	sk := b3L03SingleHitCapSkill(victim)
	if sk == nil {
		return dmg, false
	}
	pct, ok := b3L03SingleHitCapPct(sk)
	if !ok {
		log.Printf("[B03L03] 15006002 lv=%d 单次技能伤害上限原文解析失败 ⇒ 不生效", sk.SkillLevel)
		return dmg, false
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
		return dmg, false
	}
	log.Printf("[B03L03] 15006002 单次技能伤害上限生效 side=%s pos=%d pct=%d%% maxhp=%d raw=%d cap=%d",
		victim.Side, victim.Position, pct, maxHP, dmg, capValue)
	return capValue, true
}

// ---------------------------------------------------------------------------
// §2 15006003「自身每损失 1% 生命值，伤害提高 0.3%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L5 逐字同句，只换首段倍率 212/222.6/233.2/254.4/275.6%）：
//
//	对单体敌方目标造成 212% 攻击力的伤害，自身每损失 1% 生命值，伤害提高 0.3% 。
//	本次攻击偏斜时，再次使用「地狱变相」进行 1 次追加攻击，…
//
// 【为什么此前不下发】同句式三条既有消费者都按名单收窄，均不含 15006003：
//   - counter_t35.go reT35LifestealAmp：函数 t35LifestealDamageRates 内部还要求句子含
//     「裂隙箭雨」，15006003 整句不含该名 ⇒ 结构上永不命中；
//   - attacked_reduction_t299.go reT299Loss：是**减伤**不是增伤；
//   - b02_lane01.go / skills_batch02_lane05.go：都是「**目标**每损失 1%」，主语不同。
//
// 【口径】
//   - 损失比例基量 = 自身**有效**最大生命值（EffectiveMaxHP）；
//   - 乘区 = 1 + (损失百分比 / step) × M%，逐目标恒定（施法者属性）；
//   - 位置：engine_skill.go 逐目标乘区（与 t138/t227/b02L05 同层），只乘本段伤害，
//     不动 TotalRate/skillMul/段表。

var reB3L03SelfLostHPAmp = regexp.MustCompile(`自身每损失\s*([0-9]+)\s*%\s*生命值[^。]{0,16}?伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// reB3L03SelfLostHPAmpCap 匹配同一句尾部的「至多提升 N%」上限。
//
// 原文差异（逐字，见 I18n Skilloverview_lv1Desc_*）：
//   - 15006003 ：「…伤害提高 0.3% 。」                    —— **无上限**
//   - 15006004 ：「…伤害提高 0.3 % ， 本次攻击不会被反击 。」 —— **无上限**
//   - 15006012/13/14：「…伤害提高 0.5 % ，至多提升 35% ，…」—— **有上限 35%**
//
// 因此上限必须逐 overviewID 从原文读，不能给所有等级统一夹到某个数，
// 也不能因为基础版没有这个词就认为变体也没有。
var reB3L03SelfLostHPAmpCap = regexp.MustCompile(`至多提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// b3L03SelfLostHPAmpSpec 返回（每损失 step%, 提高 pct%）。缺句/越界 ⇒ ok=false。
func b3L03SelfLostHPAmpSpec(ovID, level int32) (step int32, pct float64, ok bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "selfLostAmp"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03StepPctResult)
		return res.step, res.pct, res.ok
	}
	var res b3L03StepPctResult
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				m := reB3L03SelfLostHPAmp.FindStringSubmatch(sentence)
				if len(m) < 3 {
					continue
				}
				n, err1 := strconv.Atoi(strings.TrimSpace(m[1]))
				v, err2 := strconv.ParseFloat(strings.TrimSpace(m[2]), 64)
				if err1 != nil || err2 != nil || n <= 0 || n > 100 || v <= 0 {
					res = b3L03StepPctResult{}
					break outer
				}
				res = b3L03StepPctResult{step: int32(n), pct: v, ok: true}
				break outer
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.step, res.pct, res.ok
}

// reB3L03CritExtraDmg 匹配「若触发暴击，该技能额外增加 N% 伤害」。
//
// 原文只在觉醒变体 15006404 出现（I18n Skilloverview_lv1Desc_15006404）：
//
//	格蕾丝释放所有的燃烧弹，对全体敌方目标造成 106% 攻击力的伤害，目标每损失 1% 生命值，
//	伤害提高 0.2% 。若触发暴击，该技能额外增加 30% 伤害。 击杀目标时重置该技能的冷却时间 。
//
// 基础版 15006403 逐字无此句（原文是「根据目标的已损失的生命值提高伤害」），
// 因此这里按原文逐 overviewID 判定，不把 30% 写死给整个技能族。
var reB3L03CritExtraDmg = regexp.MustCompile(`若触发暴击[，,]\s*该技能额外增加\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*伤害`)

// b3L03CritExtraDmgPct 返回该技能该等级「若触发暴击额外增加 N% 伤害」的 N（无 ⇒ ok=false）。
func b3L03CritExtraDmgPct(ovID, level int32) (float64, bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "critExtraDmg"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03FloatBool)
		return res.v, res.ok
	}
	var res b3L03FloatBool
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				m := reB3L03CritExtraDmg.FindStringSubmatch(sentence)
				if len(m) < 2 {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
				if err != nil || v <= 0 || v > 1000 {
					res = b3L03FloatBool{}
					break outer
				}
				res = b3L03FloatBool{v: v, ok: true}
				break outer
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.v, res.ok
}

// b3L03CritExtraDmgMul 返回本次逐目标伤害的「暴击额外增伤」乘区（非暴击/无该句恒 1.0）。
//
// 语义边界（原文没写的部分不补）：
//   - 条件逐字是「若触发暴击」⇒ 只在**该目标**真的判定为暴击时生效（dmgType == DmgTypeCrit），
//     未暴击/偏斜/重击一律 1.0，不是"给暴击率加 30%"也不是"无条件 +30%"；
//   - 「额外增加 30% 伤害」⇒ 独立乘区 ×1.30，与暴击倍率（critMul）连乘，不并入 critMul，
//     否则会被 EffectiveCritMul 的下限与其它暴击加成混淆。
func b3L03CritExtraDmgMul(sk *CombatSkill, dmgType int32) float64 {
	if sk == nil || dmgType != DmgTypeCrit || !b3L03SkillIDs[sk.OverviewID] {
		return 1.0
	}
	pct, ok := b3L03CritExtraDmgPct(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 1.0
	}
	return 1.0 + pct/100.0
}

// b3L03SelfLostHPAmpCapPct 返回该技能该等级原文的「至多提升 N%」上限（无该词 ⇒ ok=false）。
func b3L03SelfLostHPAmpCapPct(ovID, level int32) (float64, bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "selfLostAmpCap"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03FloatBool)
		return res.v, res.ok
	}
	var res b3L03FloatBool
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				m := reB3L03SelfLostHPAmpCap.FindStringSubmatch(sentence)
				if len(m) < 2 {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
				if err != nil || v <= 0 || v > 1000 {
					res = b3L03FloatBool{}
					break outer
				}
				res = b3L03FloatBool{v: v, ok: true}
				break outer
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.v, res.ok
}

// b3L03SelfLostHPMul 返回本次施放的「自身每损失生命增伤」乘区（无则 1.0）。
//
// 上限：原文写「至多提升 N%」时夹到 N%（15006012/13/14 = 35%）；未写该词的基础版与
// 觉醒版（15006003/15006004）按原文**无上限**，不由本函数臆造。夹取作用在**增伤部分**
// （units*pct），不是最终乘区，因此上限 35% ⇒ 乘区上限 1.35。
func b3L03SelfLostHPMul(actor *CombatFighter, sk *CombatSkill) float64 {
	if actor == nil || sk == nil || actor.IsDead || !b3L03SkillIDs[sk.OverviewID] {
		return 1.0
	}
	step, pct, ok := b3L03SelfLostHPAmpSpec(sk.OverviewID, sk.SkillLevel)
	if !ok || step <= 0 {
		return 1.0
	}
	maxHP := actor.EffectiveMaxHP()
	if maxHP <= 0 || actor.HP >= maxHP {
		return 1.0
	}
	lost := maxHP - actor.HP
	if lost <= 0 {
		return 1.0
	}
	lossPercent := float64(lost) * 100.0 / float64(maxHP)
	units := lossPercent / float64(step)
	if units <= 0 {
		return 1.0
	}
	ampPct := units * pct
	if capPct, hasCap := b3L03SelfLostHPAmpCapPct(sk.OverviewID, sk.SkillLevel); hasCap && ampPct > capPct {
		ampPct = capPct
	}
	return 1.0 + ampPct/100.0
}

// ---------------------------------------------------------------------------
// §3 15006003「本次攻击偏斜时，再次使用「地狱变相」进行 1 次追加攻击，
//      进行追加攻击时，「地狱变相」的命中率额外提高 100%，且不会再进行追加攻击」
// ---------------------------------------------------------------------------
//
// 【为什么此前不下发】全仓偏斜相关消费者都是一次性奖励（t311 能量/减 CD、t216 奖励段），
// 没有任何一条派发「追加攻击」段；且「地狱变相」在 SkillIDsByExactName 里 **0 命中**
// （15006003 的 skillName 列为空、I18n 也无 Skilloverview_name_15006003）⇒ 名字无法反解，
// 属**自指本技能**（与 t237「光火流离」同一情形），不能当跨技能具名族处理。
//
// 【口径（工程约定，与原文分开登记）】
//   - 触发条件 = 该目标本次施放真实偏斜（复用段内那次唯一偏斜判定，绝不二次掷骰）；
//   - 追加目标 = 仅追本次 `res.DeflectedUnits` 中仍存活且与施法者异阵营的偏斜目标（按 (Side, Pos) 去重；
//     地狱变相为单体技能，绝不遍历全体存活敌方，偏斜目标已死亡时不改追其他敌人）；
//   - 「且不会再进行追加攻击」⇒ 每次施放**至多一次**追加段（深度门）；
//   - 追加段是 ADDITION（Stageparam=4），倍率 = 首段倍率 × b3L03SelfLostHPMul(actor, sk)
//     （与主施放共用同一「自身每损失生命增伤」乘区，`singleHitDamageWithKindLocked` 自身不重复乘该项），
//     下限 1；由 t60 结算处唯一扣血，本函数不写 HP（与 t182/t125 同口径）；
//   - 「命中率额外提高 100%」**不是**「无落地口径」，此前这里的注释写错了，已按 t13 裁决纠正：
//     t13 §1.1/§5 用一级原证证伪了「命中=偏斜判定」这一等价说法 —— 原句是**同一句内的两个
//     分立事实**：偏斜是**触发条件**，命中率是**追加体自身的独立属性**，二者不可互相替代。
//     ⇒ 真实缺口是**本引擎基础攻击命中检定公式缺原证**（t13 §3 第 2 层仍 pending），
//     而不是「引擎用偏斜表达命中所以无处安放」。因此这里只如实保留 partial：
//     **不实现任何命中掷骰、不伪造概率、不与状态命中（Acc/Res，13% 固定抗性 / 87% 上限）混用**。
//     缺的是原式，不是 Go 入口；一旦原式到位，钩子点是「追加段（Stageparam=4）自身的命中检定」。

var reB3L03DeflectChase = regexp.MustCompile(`本次攻击偏斜时[^。]*?追加攻击`)

// b3L03HasDeflectChase 该技能该等级原文是否逐字写「本次攻击偏斜时…追加攻击」。
func b3L03HasDeflectChase(ovID, level int32) bool {
	if !b3L03SkillIDs[ovID] {
		return false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return false
	}
	ck := b3L03CacheKey{key: textKey, kind: "deflectChase"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
	for _, text := range b3L03Texts(ovID, level) {
		if reB3L03DeflectChase.MatchString(text) {
			found = true
			break
		}
	}
	b3L03ParseCache.Store(ck, found)
	return found
}

// b3L03DeflectChaseLocked 15006003/04/11..14 偏斜追加段派发（仅追 res.DeflectedUnits 中的存活敌方，每次施放至多一次）。
func (e *CombatEngine) b3L03DeflectChaseLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) bool {
	if e == nil || actor == nil || sk == nil || res == nil || actor.IsDead || e.passivesDisabled {
		return false
	}
	if sk.IsPassive || !b3L03HasDeflectChase(sk.OverviewID, sk.SkillLevel) {
		return false
	}
	if e.b3L03ChaseDepth > 0 {
		return false // 「且不会再进行追加攻击」
	}
	if len(res.DeflectedUnits) == 0 {
		return false
	}
	type unitKey struct {
		side UnitSide
		pos  int32
	}
	seen := make(map[unitKey]struct{}, len(res.DeflectedUnits))
	foes := make([]*CombatFighter, 0, len(res.DeflectedUnits))
	for _, d := range res.DeflectedUnits {
		k := unitKey{side: d.Side, pos: d.Pos}
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		target := e.fighterLocked(d.Side, d.Pos)
		if target == nil || target.IsDead || target.Side == actor.Side {
			continue
		}
		foes = append(foes, target)
	}
	if len(foes) == 0 {
		return false
	}
	ratePct, ok := b3L03FirstDamagePct(sk.OverviewID, sk.SkillLevel)
	if !ok || ratePct <= 0 {
		log.Printf("[B03L03] %d lv=%d 首段倍率解析失败 ⇒ 不追加", sk.OverviewID, sk.SkillLevel)
		return false
	}
	rate := (ratePct / 100.0) * b3L03SelfLostHPMul(actor, sk)
	e.b3L03ChaseDepth++
	defer func() { e.b3L03ChaseDepth-- }()
	for _, foe := range foes {
		if foe == nil || foe.IsDead {
			continue
		}
		e.queueSingleHitActionLocked(singleHitActionSpec{
			Stageparam:       4,
			Actor:            actor,
			Target:           foe,
			Skill:            sk,
			Rate:             rate,
			Kind:             oathAttackFollowup,
			NotifySpecialHit: true,
		})
	}
	log.Printf("[B03L03] %d lv=%d 偏斜追加「地狱变相」（自指，1 次）targets=%d", sk.OverviewID, sk.SkillLevel, len(foes))
	return true
}

var reB3L03FirstDamage = regexp.MustCompile(`造成\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*攻击力的伤害`)

// b3L03FirstDamagePct 取该技能该等级原文的首段「造成 N% 攻击力的伤害」。
func b3L03FirstDamagePct(ovID, level int32) (float64, bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "firstDamage"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03FloatBool)
		return res.v, res.ok
	}
	var res b3L03FloatBool
	for _, text := range b3L03Texts(ovID, level) {
		if m := reB3L03FirstDamage.FindStringSubmatch(text); len(m) >= 2 {
			v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
			if err == nil && v > 0 {
				res = b3L03FloatBool{v: v, ok: true}
				break
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.v, res.ok
}

// ---------------------------------------------------------------------------
// §4 15006103「若自身处于〈怪力〉状态，则提高「旋风猛袭」15% 的伤害」
// ---------------------------------------------------------------------------
//
// 原文（L1..L6，首段倍率 84.8/89/93.3/93.3/101.8/110.2%，提高量恒 15%）：
//
//	维尔贝娜猛烈地挥舞着手中的双斧，对全体敌方目标造成 84.8% 攻击力的伤害，
//	若自身处于〈怪力〉状态，则提高「旋风猛袭」 15% 的伤害。
//
// 【为什么此前不下发】这是**技能自指**条款（条件=施法者处于〈怪力〉，效果=本技能伤害 +N%）。
// 全仓「提高「X」N% 的伤害」无消费者（t173 只认冷却、t237 只认击杀充能）⇒ 15006103
// 在生产里**永远拿不到这 15%**。
//
// 【〈怪力〉判据】不写死 id：要求施法者身上存在 15006102 该等级的 Desc2 状态
// （正是「进入〈怪力〉状态」的同一载体），复用 t182MonsterStateIDs（t182 追击已用同一判据），
// 不另立第二套。
//
// 【时点】逐目标乘区，条件在**本次施放结算时**求值（原文「若自身处于…」是施放时条件）。

var reB3L03GaugeAmp = regexp.MustCompile(`若自身处于〈[^〉]+〉状态[^。]*?提高\s*「[^」]+」\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*的伤害`)

// b3L03GaugeAmpPct 返回「若自身处于〈X〉，则提高「Y」N% 的伤害」的 N。
func b3L03GaugeAmpPct(ovID, level int32) (float64, bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "gaugeAmp"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03FloatBool)
		return res.v, res.ok
	}
	var res b3L03FloatBool
	for _, text := range b3L03Texts(ovID, level) {
		if m := reB3L03GaugeAmp.FindStringSubmatch(text); len(m) >= 2 {
			v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
			if err == nil && v > 0 {
				res = b3L03FloatBool{v: v, ok: true}
				break
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.v, res.ok
}

// b3L03HoldsRageState 施法者是否处于 15006102 该等级 Desc2 所载的〈怪力〉状态。
func b3L03HoldsRageState(actor *CombatFighter) bool {
	if actor == nil || actor.IsDead {
		return false
	}
	sk := t12SkillByOverview(actor, 15006102)
	if sk == nil {
		return false
	}
	for _, sid := range t182MonsterStateIDs(sk.OverviewID, sk.SkillLevel) {
		if t35HasState(actor, sid) {
			return true
		}
	}
	return false
}

// b3L03GaugeAmpMul 返回 15006103 的〈怪力〉增伤乘区（无则 1.0）。
func b3L03GaugeAmpMul(actor *CombatFighter, sk *CombatSkill) float64 {
	if actor == nil || sk == nil || actor.IsDead || !b3L03SkillIDs[sk.OverviewID] {
		return 1.0
	}
	pct, ok := b3L03GaugeAmpPct(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 1.0
	}
	if !b3L03HoldsRageState(actor) {
		return 1.0
	}
	return 1.0 + pct/100.0
}

// ---------------------------------------------------------------------------
// §5 15006201「有 N% 的概率随机造成〈攻击力下降〉、〈防御力下降〉或〈命中率下降〉
//      状态中的 1 种，持续 2 回合」
// ---------------------------------------------------------------------------
//
// 原文（L1..L6；L1 用「、」连接，L2..L6 用「或」；概率 50/50/60/60/75/75%，持续恒 2）：
//
//	以骑枪贯穿敌人，对单体敌方目标造成 106% 攻击力的伤害，有 50% 的概率随机造成
//	〈攻击力下降〉、〈防御力下降〉或〈命中率下降〉状态中的 1 种，持续 2 回合。
//
// 【为什么此前不下发】Desc2（50999201/50999202/50999214 → 40901302/40403105/50000065）
// 有**三条** spec，通用管线按「一次施放一次掷骰 + 逐条施加」处理 ⇒ 掷中后**三种同时挂上**，
// 与原文「随机…中的 **1 种**」矛盾（实测概率钉死时三个 state 全在）。这是语义错误，
// 必须从三条里**先选一条**再施加。
//
// 【口径】
//   - 状态 identity 不写死：全部来自 ActiveBuffSpecsForSkill，只在「本句列出的三个状态名」
//     与本技能 Desc2 的 spec 集合完全对应时启用择一，否则 fail-closed 回落通用管线；
//   - 概率/持续一律以原句为准；
//   - 择一是**每次施放一次**抽取（原文「随机造成…中的 1 种」），不是逐目标；
//   - 时点与通用管线完全相同（applyActiveSkillBuffsLocked 的 Desc2 落子处），
//     只把「三条」缩成「一条」，绝不第二次挂状态。

var reB3L03RandomOneOf = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的概率随机造成〈([^〉]+)〉[、或]〈([^〉]+)〉[或]〈([^〉]+)〉状态中的\s*1\s*种`)
var reB3L03RandomOneOfDur = regexp.MustCompile(`状态中的\s*1\s*种[，,]\s*持续\s*([0-9]+)\s*回合`)

// b3L03RandomOneOfSkillID 是「随机造成 3 种状态中的 1 种」的组03 技能（15006201 以白薇之名）。
const b3L03RandomOneOfSkillID int32 = 15006201

func cloneStringSlice(src []string) []string {
	if len(src) == 0 {
		return nil
	}
	cp := make([]string, len(src))
	copy(cp, src)
	return cp
}

// b3L03RandomOneOfSpec 返回（概率, 三个状态名, 持续）。缺句/越界 ⇒ ok=false。
func b3L03RandomOneOfSpec(ovID, level int32) (prob int32, names []string, dur int32, ok bool) {
	if ovID != b3L03RandomOneOfSkillID || !b3L03SkillIDs[ovID] {
		return 0, nil, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, nil, 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "randomOneOf"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03RandomOneOfResult)
		return res.prob, cloneStringSlice(res.names), res.dur, res.ok
	}
	var res b3L03RandomOneOfResult
	for _, text := range b3L03Texts(ovID, level) {
		m := reB3L03RandomOneOf.FindStringSubmatch(text)
		if len(m) < 5 {
			continue
		}
		p, err := strconv.Atoi(strings.TrimSpace(m[1]))
		if err != nil || p <= 0 || p > 100 {
			res = b3L03RandomOneOfResult{}
			break
		}
		d := int32(2) // 原文「持续 2 回合」；下面按原文再核一次
		if dm := reB3L03RandomOneOfDur.FindStringSubmatch(text); len(dm) >= 2 {
			dv, err2 := strconv.Atoi(strings.TrimSpace(dm[1]))
			if err2 != nil || dv <= 0 || dv > 10 {
				res = b3L03RandomOneOfResult{}
				break
			}
			d = int32(dv)
		}
		res = b3L03RandomOneOfResult{
			prob:  int32(p),
			names: []string{strings.TrimSpace(m[2]), strings.TrimSpace(m[3]), strings.TrimSpace(m[4])},
			dur:   d,
			ok:    true,
		}
		break
	}
	b3L03ParseCache.Store(ck, res)
	return res.prob, cloneStringSlice(res.names), res.dur, res.ok
}

// b3L03RandomOneOfSpecsLocked 把「三种状态」收敛成「随机一种」。
// 原文缺句或状态名解析不到真实 Desc2 条目 ⇒ 原样返回（回落通用管线，零回归）。
func (e *CombatEngine) b3L03RandomOneOfSpecsLocked(ovID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 {
		return specs
	}
	prob, names, dur, ok := b3L03RandomOneOfSpec(ovID, level)
	if !ok || len(names) == 0 {
		return specs
	}
	wanted := make(map[string]ActiveBuffSpec, len(names))
	for _, nm := range names {
		for _, sp := range specs {
			if b3L03ItemShowName(sp.ItemShowID) == nm {
				wanted[nm] = sp
				break
			}
		}
	}
	if len(wanted) != len(names) {
		// 名字在 Desc2 里找不到 ⇒ 状态集合与通用解析不一致，不接管。
		log.Printf("[B03L03] %d lv=%d 随机三选一状态名未全部命中 Desc2 ⇒ 回落通用管线", ovID, level)
		return specs
	}
	// 不在本句里的条目保持原样，避免吞掉其它合法条款。
	rest := make([]ActiveBuffSpec, 0, len(specs))
	for _, sp := range specs {
		keep := true
		for _, nm := range names {
			if b3L03ItemShowName(sp.ItemShowID) == nm {
				keep = false
				break
			}
		}
		if keep {
			rest = append(rest, sp)
		}
	}
	idx := int(e.rollUniformIndexLocked(nil, int32(len(names)), SkillFWRollAxisTrigger, "b03l03:random-one-of", "b03l03:random-one-of", 0))
	picked := wanted[names[idx]]
	picked.Probability = prob
	picked.Duration = dur
	out := make([]ActiveBuffSpec, 0, len(rest)+1)
	out = append(out, picked)
	out = append(out, rest...)
	return out
}

// b3L03ItemShowName 返回 Desc2 条目对应 Itemshow 的本地化名字（取不到返回空串）。
func b3L03ItemShowName(itemShowID int32) string {
	if itemShowID <= 0 {
		return ""
	}
	if v, ok := skilltext.ItemShowName(itemShowID); ok {
		return v
	}
	return ""
}

// ---------------------------------------------------------------------------
// §6 15006203「解除目标身上全部〈增益状态〉」
// ---------------------------------------------------------------------------
//
// 原文（L1..L6 逐字同句，只换首段倍率 116.6/122.4/134.1/134.1/145.8/163.2%）：
//
//	对全体敌方目标造成 116.6% 攻击力的伤害，解除目标身上全部〈增益状态〉，
//	对目标造成〈不可强化〉状态，持续 2 回合，并有 70% 的概率对目标造成
//	〈防御力下降〉状态，持续 2 回合。
//
// 【为什么此前不下发】通用驱散链（control_dispel.go ParseDispelSpecFromDesc）对本句实测
// IsDispel=false（动词是「解除」而非它认的「驱散/净化」，且带「身上全部」修饰）⇒
// 这一条**全体清增益**生产上 0 次生效，而〈不可强化〉〈防御力下降〉两条 Desc2 正常。
//
// 【口径】
//   - 收件人 = 本次施放的实际命中目标（原文「目标」指被打的全体敌方），全体清空增益；
//   - 「全部」= ExecuteDispelLocked 的 count<=0 语义（0 = 全清）；
//   - 时点：原文句序「造成伤害，解除…，对目标造成〈不可强化〉…」⇒ 清增益在伤害之后、
//     Desc2 落子之前；落点是 applyActiveSkillBuffsLocked 的 Desc2 之前
//     （与 b02-lane03 l03MilvisCleanseGainsLocked 同一位置同一通道，但 overviewID 互斥）；
//   - 无概率词 ⇒ 恒生效（不掷骰）。

var reB3L03DispelAllGains = regexp.MustCompile(`解除目标身上全部〈增益状态〉`)

// b3L03DispelsAllGains 该技能该等级原文是否逐字写「解除目标身上全部〈增益状态〉」。
func b3L03DispelsAllGains(ovID, level int32) bool {
	if !b3L03SkillIDs[ovID] {
		return false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return false
	}
	ck := b3L03CacheKey{key: textKey, kind: "dispelsAllGains"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
	for _, text := range b3L03Texts(ovID, level) {
		if reB3L03DispelAllGains.MatchString(text) {
			found = true
			break
		}
	}
	b3L03ParseCache.Store(ck, found)
	return found
}

// b3L03IberisCleanseAllGainsLocked 15006203 的段前全清增益。返回实际清除条数。
func (e *CombatEngine) b3L03IberisCleanseAllGainsLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	if e == nil || actor == nil || sk == nil || sk.IsPassive || e.passivesDisabled {
		return 0
	}
	if !b3L03DispelsAllGains(sk.OverviewID, sk.SkillLevel) {
		return 0
	}
	total := 0
	for _, t := range targets {
		if t == nil || t.IsDead || t.Side == actor.Side {
			continue
		}
		removed := e.ExecuteDispelLocked(t, 1, 0) // 1 = 解除增益，0 = 全部
		total += len(removed)
	}
	if total > 0 {
		log.Printf("[B03L03] %d lv=%d 解除全体目标全部增益条数=%d", sk.OverviewID, sk.SkillLevel, total)
	}
	return total
}

// ---------------------------------------------------------------------------
// §7 15006301「并推进随机 1 名我方目标行动条 15%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L7，首段倍率 84.8/89/93.3/97.5/106/114.5/127.2%，推条恒 15%）：
//
//	对单体敌方目标造成 84.8% 攻击力的伤害，并推进随机 1 名我方目标行动条 15% 。
//
// 【为什么此前不下发】「随机 N 名我方目标推进自身行动条 M%」的唯一消费者是
// residual_named_t182_g5.go reT182G5RandomAllyPush，其正则要求
// 「随机(N)名**我方目标推进自身行动条** M%」，而本句语序是
// 「推进**随机 1 名我方目标行动条** 15%」⇒ 结构上永不命中（实测 7 级全无命中）。
// SelfGaugePushFor 也因收件人不是施法者而拒收。
//
// 【口径】
//   - 收件人池 = 施法者阵营的**全部存活单位**（含施法者本人）：原文没有「除自身外」，
//     与 15006302 逐字写了「除自身以外」形成对照。**此边界原文未排除自身 ⇒ 推断**，
//     已在 REPORT 标注为推断（不是已证）。
//   - 随机源走 randomTargetsLocked（与 t182G5 同一实现），不另造随机源；
//   - 时点：postActionProceeding（与 t103/t113 同一注入点，常规行动归零之后再生效）。

var reB3L03RandomAllyPush = regexp.MustCompile(`推进随机\s*([0-9一二两三四五六七八九十]+)\s*名我方目标行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// b3L03RandomAllyPushSpec 返回（数量, 推条比例）。缺句/越界 ⇒ ok=false。
func b3L03RandomAllyPushSpec(ovID, level int32) (n int32, pct float64, ok bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "randomAllyPush"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03StepPctResult)
		return res.step, res.pct, res.ok
	}
	var res b3L03StepPctResult
	for _, text := range b3L03Texts(ovID, level) {
		m := reB3L03RandomAllyPush.FindStringSubmatch(text)
		if len(m) < 3 {
			continue
		}
		cnt := t182G5Count(m[1])
		v, err := strconv.ParseFloat(strings.TrimSpace(m[2]), 64)
		if cnt <= 0 || err != nil || v <= 0 || v > 100 {
			res = b3L03StepPctResult{}
			break
		}
		res = b3L03StepPctResult{step: cnt, pct: v, ok: true}
		break
	}
	b3L03ParseCache.Store(ck, res)
	return res.step, res.pct, res.ok
}

// b3L03MarkAliceRandomAllyPush 在施放收尾段登记「本次施放需要随机推友军」的请求。
// 为什么不在当场推进：该推条属**本次行动结算之后**的效果（与 t216「攻击后」同域），
// 当场推进会撞上收尾处的 actor.Proceeding = 0 而被抹掉。这里只登记，实际推进在
// b3L03FlushAliceRandomAllyPush（Proceeding 归零之后）完成 —— 与 t216PostPush 同一范式。
func (e *CombatEngine) b3L03MarkAliceRandomAllyPush(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || sk == nil || actor.IsDead || e.passivesDisabled || sk.IsPassive {
		return
	}
	if _, _, ok := b3L03RandomAllyPushSpec(sk.OverviewID, sk.SkillLevel); !ok {
		return
	}
	e.b3L03AllyPushPending = true
}

// b3L03FlushAliceRandomAllyPush 在 Proceeding 归零之后落地「推进随机 N 名我方目标行动条 M%」。
// 返回实际推进的单位数。幂等：取一次即清标记，绝不跨施放泄漏。
func (e *CombatEngine) b3L03FlushAliceRandomAllyPush(actor *CombatFighter, sk *CombatSkill) int {
	if e == nil || !e.b3L03AllyPushPending {
		return 0
	}
	e.b3L03AllyPushPending = false
	if actor == nil || sk == nil || actor.IsDead || e.passivesDisabled || sk.IsPassive {
		return 0
	}
	n, pct, ok := b3L03RandomAllyPushSpec(sk.OverviewID, sk.SkillLevel)
	if !ok || n <= 0 || pct <= 0 {
		return 0
	}
	pool := e.teamForSideLocked(actor.Side)
	picked := e.randomTargetsLocked(pool, n, actor.Position)
	pushed := 0
	for _, ally := range picked {
		if ally == nil || ally.IsDead {
			continue
		}
		e.addProceedingLocked(ally, float32(pct)/100.0)
		pushed++
	}
	if pushed > 0 {
		log.Printf("[B03L03] %d lv=%d 随机 %d 名我方推条 %.0f%% 命中=%d", sk.OverviewID, sk.SkillLevel, n, pct, pushed)
	}
	return pushed
}

// ---------------------------------------------------------------------------
// §8 15006302「；并推进自身行动条 N%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L4，N = 20 / 30 / 30 / 40%）：
//
//	高举魔杖，使除自身以外单体己方目标获得〈追加回合〉；并推进自身行动条 20% 。
//
// 【为什么此前不下发】SelfGaugePushFor 实测对本技能全级 ok=false（它的门要求
// 「同句无条件、同一句攻击伤害」形态，而本句前半是获得〈追加回合〉，没有伤害段）⇒
// 既有「推进自身」通道整句拒收，15006302 的推条生产上恒为 0。
//
// 【口径】只取「；」之后的独立子句（切分后以「并推进自身」开头），绝不在带条件的前半句
// 里抓数；数值逐级从原文取；注入 postActionProceeding（与 t103/t113 同一注入点）。

var reB3L03SelfGaugeClause = regexp.MustCompile(`^并?推进自身行动条\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// b3L03AliceSelfGaugePct 返回「；并推进自身行动条 N%」的比例（无则 ok=false）。
func b3L03AliceSelfGaugePct(ovID, level int32) (float64, bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "aliceSelfGauge"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03FloatBool)
		return res.v, res.ok
	}
	var res b3L03FloatBool
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			parts := strings.FieldsFunc(line, func(r rune) bool {
				return r == '；' || r == ';' || r == '。'
			})
			for _, part := range parts {
				s := strings.TrimSpace(part)
				m := reB3L03SelfGaugeClause.FindStringSubmatch(s)
				if len(m) < 2 {
					continue
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
				if err != nil || v <= 0 || v > 100 {
					res = b3L03FloatBool{}
					break outer
				}
				res = b3L03FloatBool{v: v, ok: true}
				break outer
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.v, res.ok
}

// b3L03AliceSelfGauge 15006302「；推进自身行动条 N%」的比例（无则 0）。
func b3L03AliceSelfGauge(sk *CombatSkill) float64 {
	if sk == nil || !b3L03SkillIDs[sk.OverviewID] {
		return 0
	}
	v, ok := b3L03AliceSelfGaugePct(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	return v / 100.0
}

// ---------------------------------------------------------------------------
// §9 15006401「若触发暴击，则减少自身全部技能 N 回合冷却时间」
// ---------------------------------------------------------------------------
//
// 原文（L1..L7 逐字同句，只换首段倍率）：
//
//	格蕾丝开枪射击，对单体敌方目标造成 121.9% 攻击力的伤害，若触发暴击，
//	则减少自身全部技能 1 回合冷却时间。
//
// 【为什么此前只差一行】本句与 15002301「光线裂解」**逐字同构**，crit_cd_t213.go 的
// 解析已能读出本句（实测 critCooldownReductionFromText(15006401, lv) 全级 = 1），
// 唯一缺口是该文件的灰度名单 critCooldownReductionSkills 只登记 15002301。
// 这里**不改那份文件**（属 t221 的灰度面），而是用同一解析+同一投递在本文件补一次；
// 两边名单按 overviewID 互斥，绝不会对同一技能双扣。
//
// 【时点/次数/边界】沿用 t213 唯一口径：常规施放域、一次施放至多一次、下界钳 0、
// 只对真实暴击生效、复用段内那次唯一掷骰（不二次掷骰）。

// b3L03CritCooldownSkills 是组03 的「暴击 → 自身全部技能 -N CD」名单。
// 与 t221 的 critCooldownReductionSkills 按 overviewID 互斥（那边是 15002301）。
var b3L03CritCooldownSkills = map[int32]bool{
	15006401: true, // 急行瞪羚格蕾丝 S1「自由开火」
}

// b3L03ApplyCritCooldownLocked 组03 的暴击减 CD（与 t213 同解析/同钳制/同 cdlist 去重）。
func (e *CombatEngine) b3L03ApplyCritCooldownLocked(res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill, crit bool) {
	if e == nil || res == nil || actor == nil || sk == nil || !crit {
		return
	}
	if sk.IsPassive || !b3L03CritCooldownSkills[sk.OverviewID] {
		return
	}
	if critCooldownReductionSkills[sk.OverviewID] {
		return // 已被 t221 名单接管（互斥兜底，正常不会同时命中）
	}
	n, ok := critCooldownReductionFromText(sk.OverviewID, sk.SkillLevel)
	if !ok || n <= 0 {
		return
	}
	changed := make(map[int32]bool, len(actor.Skills))
	for _, slot := range actor.Skills {
		if slot == nil || slot.IsPassive || slot.CurrentCD <= 0 {
			continue
		}
		slot.CurrentCD -= n
		if slot.CurrentCD < 0 {
			slot.CurrentCD = 0
		}
		changed[slot.OverviewID] = true
	}
	if len(changed) == 0 {
		return
	}
	actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	for _, slot := range actor.Skills {
		if slot == nil || slot.IsPassive || !changed[slot.OverviewID] {
			continue
		}
		if critCooldownAlreadyQueued(res, slot.OverviewID) {
			continue
		}
		res.CooldownUpdates = append(res.CooldownUpdates, critCooldownEntry(actor, slot))
	}
}

// ---------------------------------------------------------------------------
// §10 15006402「自身暴击率和暴击抗性上升 N%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L4，N = 30 / 35 / 40 / 50%）：
//
//	自身暴击率和暴击抗性上升 30% ；攻击触发暴击时，推进自身行动条 20% 。
//
// 【为什么此前只接了一半】t54（supplement_t54.go）已实现「暴击抗性」并合成进
// CombatFighter.CritResPassivePermyriad（由 EffectiveCritRes 加和）；但「**暴击率**上升 N%」
// **没有任何消费者** —— 全仓没有被动暴击率派生字段，EffectiveCrit 只读 f.Crit + buff 修正
// ⇒ 15006402 持有者少 N% 暴击率。
//
// 【口径】与暴击抗性**完全同构**：新增派生字段 CritRatePassivePermyriad，由 EffectiveCrit
// 加和；原文数值逐级从文本解析，缺文本 ⇒ 0（fail-closed）。
//   - 不写成 buff：原文没有状态名（不是〈暴击率上升〉），Desc2 也无载体，
//     与东云/t54 一样属派生量，走私有字段不污染下发列表；
//   - 刷新点与 t54 同一处（initCritPassivesLocked），覆盖写、幂等。

var reB3L03CritRateUp = regexp.MustCompile(`自身\s*暴击率\s*和\s*暴击抗性\s*上升\s*([0-9]+)\s*%`)

// b3L03CritRatePassivePermyriad 返回持有者 15006402 给出的被动暴击率（万分比）。
// 非持有者返回 0。与 t54CritResPassivePermyriad 严格同构（同句、同刻度）。
func b3L03CritRatePassivePermyriad(f *CombatFighter) int32 {
	pct, ok := b3L03CarterCritDuoPct(f)
	if !ok {
		return 0
	}
	return pct * 100 // % → 万分比（30 → 3000），与 EffectiveCrit/EffectiveCritRes 同刻度
}

// b3L03CritResPassivePermyriad 返回持有者 15006402 给出的被动暴击抗性（万分比）。
//
// 【为什么这句的抗性一半也必须在这里补】t54（supplement_t54.go）的 reT54CritRes 模板是
// 「自身暴击抗性提升N%」——那是 **15006482（生存本能「周回」）** 的措辞。本句原文写的是
// 「自身暴击率**和**暴击抗性**上升**N%」，动词与连接词都不同 ⇒ 实测 t54 对该句**零命中**
// （15006482 命中、15006402 不命中）。所以 15006402 的抗性一半此前同样没有消费者，
// 与暴击率一半是**同一句的两半、同样缺失**。这里一并按同句数值补上，两者恒等。
func b3L03CritResPassivePermyriad(f *CombatFighter) int32 {
	pct, ok := b3L03CarterCritDuoPct(f)
	if !ok {
		return 0
	}
	return pct * 100
}

// b3L03CarterCritDuoPct 解析 15006402「自身暴击率和暴击抗性上升 N%」的 N（两半同值）。
func b3L03CarterCritDuoPct(f *CombatFighter) (int32, bool) {
	if f == nil || len(f.Skills) == 0 {
		return 0, false
	}
	sk := t12SkillByOverview(f, 15006402)
	if sk == nil {
		return 0, false
	}
	textKey, valid := combatSkillTextKey(sk.OverviewID, sk.SkillLevel)
	if !valid {
		return 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "carterCritDuo"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03IntBool)
		return res.v, res.ok
	}
	pct, ok := b3L03ParseIntIn(sk.OverviewID, sk.SkillLevel, reB3L03CritRateUp, `自身暴击率和暴击抗性上升`, 1, 100)
	b3L03ParseCache.Store(ck, b3L03IntBool{v: pct, ok: ok})
	if !ok {
		log.Printf("[B03L03] 15006402 lv=%d 「暴击率和暴击抗性上升」百分比原文解析失败 ⇒ 不生效", sk.SkillLevel)
		return 0, false
	}
	return pct, true
}

// ---------------------------------------------------------------------------
// §11 15006403「目标每损失 1% 生命值，伤害提高 0.2%」
// ---------------------------------------------------------------------------
//
// 原文（L1..L7 逐字同句，首段倍率 106/111.3/116.6/116.6/121.9/127.2/137.8%）：
//
//	格蕾丝释放所有的燃烧弹，对全体敌方目标造成 106% 攻击力的伤害，目标每损失  1% 生命值，
//	伤害提高  0.2% 。 击杀目标时重置该技能的冷却时间 。
//
// 【为什么此前不下发】本句是「**目标**每损失 1% 生命值 → 伤害提高」主语形态。全仓两条
// 同主语消费者都按名单收窄：b02_lane01.go b02TargetLostHPSkills 只有 15000703/704；
// skills_batch02_lane05.go 只有 15003903/904 —— 均不含 15006403。
// （对照：15006003 是「**自身**每损失」，见 §2；主语不同、乘区基量也不同。）
//
// 【口径】乘区 = 1 + (目标损失百分比 / step) × M%，逐目标独立（与 b02L05TargetLostHPMul
// 同层同语义）；基量用目标**有效**最大生命值；只乘本段伤害。
//
// 「击杀目标时重置该技能的冷却时间」已由 kill_family_t47.go #3 覆盖，本文件不重复。

var reB3L03TargetLostHPAmp = regexp.MustCompile(`目标每损失\s*([0-9]+)\s*%\s*生命值[^。]{0,16}?伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// b3L03TargetLostHPAmpSpec 返回（每损失 step%, 提高 pct%）。
func b3L03TargetLostHPAmpSpec(ovID, level int32) (step int32, pct float64, ok bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "targetLostAmp"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03StepPctResult)
		return res.step, res.pct, res.ok
	}
	var res b3L03StepPctResult
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				m := reB3L03TargetLostHPAmp.FindStringSubmatch(sentence)
				if len(m) < 3 {
					continue
				}
				n, err1 := strconv.Atoi(strings.TrimSpace(m[1]))
				v, err2 := strconv.ParseFloat(strings.TrimSpace(m[2]), 64)
				if err1 != nil || err2 != nil || n <= 0 || n > 100 || v <= 0 {
					res = b3L03StepPctResult{}
					break outer
				}
				res = b3L03StepPctResult{step: int32(n), pct: v, ok: true}
				break outer
			}
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.step, res.pct, res.ok
}

// b3L03TargetLostHPMul 返回「目标每损失生命增伤」乘区（无则 1.0）。
func b3L03TargetLostHPMul(target *CombatFighter, sk *CombatSkill) float64 {
	if target == nil || sk == nil || !b3L03SkillIDs[sk.OverviewID] {
		return 1.0
	}
	step, pct, ok := b3L03TargetLostHPAmpSpec(sk.OverviewID, sk.SkillLevel)
	if !ok || step <= 0 {
		return 1.0
	}
	maxHP := target.EffectiveMaxHP()
	if maxHP <= 0 || target.HP >= maxHP {
		return 1.0
	}
	lost := maxHP - target.HP
	if lost <= 0 {
		return 1.0
	}
	lossPercent := float64(lost) * 100.0 / float64(maxHP)
	units := lossPercent / float64(step)
	if units <= 0 {
		return 1.0
	}
	return 1.0 + units*pct/100.0
}

// ---------------------------------------------------------------------------
// 只读暴露（供定向用例断言，不改变生产语义）
// ---------------------------------------------------------------------------

// B3L03TextsForTest 暴露 exact-level 原文候选。
func B3L03TextsForTest(ovID, level int32) []string { return b3L03Texts(ovID, level) }

// B3L03SkillIDsForTest 暴露归属名单（用例断言五人十五条无遗漏）。
func B3L03SkillIDsForTest() map[int32]bool {
	out := make(map[int32]bool, len(b3L03SkillIDs))
	for k := range b3L03SkillIDs {
		out[k] = true
	}
	return out
}

// B3L03SelfLostHPAmpSpecForTest 暴露 §2 解析结果。
func B3L03SelfLostHPAmpSpecForTest(ovID, level int32) (int32, float64, bool) {
	return b3L03SelfLostHPAmpSpec(ovID, level)
}

// B3L03TargetLostHPAmpSpecForTest 暴露 §11 解析结果。
func B3L03TargetLostHPAmpSpecForTest(ovID, level int32) (int32, float64, bool) {
	return b3L03TargetLostHPAmpSpec(ovID, level)
}

// B3L03GaugeAmpPctForTest 暴露 §4 解析结果。
func B3L03GaugeAmpPctForTest(ovID, level int32) (float64, bool) { return b3L03GaugeAmpPct(ovID, level) }

// B3L03RandomOneOfSpecForTest 暴露 §5 解析结果。
func B3L03RandomOneOfSpecForTest(ovID, level int32) (int32, []string, int32, bool) {
	return b3L03RandomOneOfSpec(ovID, level)
}

// B3L03RandomAllyPushSpecForTest 暴露 §7 解析结果。
func B3L03RandomAllyPushSpecForTest(ovID, level int32) (int32, float64, bool) {
	return b3L03RandomAllyPushSpec(ovID, level)
}

// B3L03AliceSelfGaugePctForTest 暴露 §8 解析结果。
func B3L03AliceSelfGaugePctForTest(ovID, level int32) (float64, bool) {
	return b3L03AliceSelfGaugePct(ovID, level)
}

// reB3L03DeflectCritDmgStack 匹配专武变体的偏斜叠暴击伤害被动。
//
// 原文（15006011/12/13/14 逐级完全一致，L1..L5 同句）：
//
//	获得被动：战斗开始后，自身攻击每产生 1 次偏斜，则提升自身 20% 暴击伤害，
//	最多提升 60% ，持续至战斗结束。
//
// 【为什么此前没有消费者】全仓「每产生 N 次偏斜 → 提升暴击伤害」0 条实现
// （grep「偏斜.*暴击伤害」= 0）；偏斜落点只有 t311（能量/减 CD）与 t216（奖励段），
// 都不碰暴击伤害。基础版 15006003 与觉醒版 15006004 原文**无此被动**（实测逐级无该句），
// 所以这条必须按变体逐 ID 判定，不能整族下发。
//
// 【口径】
//   - 步长与上限逐字取自原文（20% / 60%），不写死常量；
//   - 计数 = **自身攻击真实产生偏斜**的次数（复用引擎那次唯一偏斜判定，
//     在偏斜落点自增，绝不二次掷骰、也不因同一目标重复计数而多计）；
//   - 上限「最多提升 60%」⇒ 叠满 3 次后不再增长（不是 3 次后重置）；
//   - 「持续至战斗结束」⇒ 不设回合衰减，战斗内单调不减；
//   - 落点 = EffectiveCritMul 的加算项（千分比刻度，+20% ⇒ +200），
//     与「暴击伤害提高 N%」族同刻度，直接加到乘区上。
var reB3L03DeflectCritDmgStack = regexp.MustCompile(`自身攻击每产生\s*([0-9]+)\s*次偏斜[^。]{0,12}?提升自身\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*暴击伤害[^。]{0,12}?最多提升\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// b3L03DeflectCritDmgSpec 返回（每次偏斜计 N 次, 每次提升 pct%, 上限 pct%）。（无该句 ⇒ ok=false）
func b3L03DeflectCritDmgSpec(ovID, level int32) (per int32, step float64, capPct float64, ok bool) {
	if !b3L03SkillIDs[ovID] {
		return 0, 0, 0, false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return 0, 0, 0, false
	}
	ck := b3L03CacheKey{key: textKey, kind: "deflectCritDmg"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		res := v.(b3L03DeflectCritResult)
		return res.per, res.step, res.capPct, res.ok
	}
	var res b3L03DeflectCritResult
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			m := reB3L03DeflectCritDmgStack.FindStringSubmatch(line)
			if len(m) < 4 {
				continue
			}
			n, err1 := strconv.Atoi(strings.TrimSpace(m[1]))
			v, err2 := strconv.ParseFloat(strings.TrimSpace(m[2]), 64)
			c, err3 := strconv.ParseFloat(strings.TrimSpace(m[3]), 64)
			if err1 != nil || err2 != nil || err3 != nil || n <= 0 || v <= 0 || c <= 0 || c < v {
				res = b3L03DeflectCritResult{}
				break outer
			}
			res = b3L03DeflectCritResult{per: int32(n), step: v, capPct: c, ok: true}
			break outer
		}
	}
	b3L03ParseCache.Store(ck, res)
	return res.per, res.step, res.capPct, res.ok
}

// b3L03DeflectCritDmgPermyriad 返回该持有者由偏斜叠加得到的暴击伤害加成（千分比）。
// 无该被动 / 未叠层 ⇒ 0。
func b3L03DeflectCritDmgPermyriad(f *CombatFighter) int32 {
	if f == nil || f.b3L03DeflectCritStacks <= 0 {
		return 0
	}
	sk := b3L03DeflectCritDmgCarrier(f)
	if sk == nil {
		return 0
	}
	_, step, capPct, ok := b3L03DeflectCritDmgSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	pct := float64(f.b3L03DeflectCritStacks) * step
	if pct > capPct {
		pct = capPct
	}
	return int32(pct * 10.0) // % ⇒ 千分比
}

// b3L03DeflectCritDmgCarrier 在持有者技能栏里找携带该被动的槽位（按 overviewID 归属，不按 hero 猜）。
func b3L03DeflectCritDmgCarrier(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	var slotBuf [16]int32
	for _, pos := range combatSortedSkillSlotsInto(f, slotBuf[:0]) {
		sk := f.Skills[pos]
		if sk == nil || !b3L03SkillIDs[sk.OverviewID] {
			continue
		}
		if _, _, _, ok := b3L03DeflectCritDmgSpec(sk.OverviewID, sk.SkillLevel); ok {
			return sk
		}
	}
	return nil
}

// b3L03OnDeflectedCritStackLocked 在**真实偏斜落点**为攻击方叠一层暴击伤害。
// 返回叠层后的层数（0 = 该单位无此被动或未生效）。
func (e *CombatEngine) b3L03OnDeflectedCritStackLocked(actor *CombatFighter) int32 {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled {
		return 0
	}
	sk := b3L03DeflectCritDmgCarrier(actor)
	if sk == nil {
		return 0
	}
	_, step, capPct, ok := b3L03DeflectCritDmgSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	maxStacks := int32(capPct / step)
	if maxStacks <= 0 {
		return 0
	}
	if actor.b3L03DeflectCritStacks >= maxStacks {
		return actor.b3L03DeflectCritStacks // 已满，不再增长也不重置
	}
	actor.b3L03DeflectCritStacks++
	return actor.b3L03DeflectCritStacks
}

// reB3L03NamedKillResetCD 匹配「使用「X」击杀目标后，重置「X」的冷却时间」这一形态。
//
// 原文（15006014 逐字，I18n Skilloverview_lv1Desc_15006014 末行）：
//
//	使用「地狱变相」击杀目标后，重置「地狱变相」的冷却时间。
//
// 【为什么既有链吃不到】t47 #3 的正则是 `击杀目标时重置该技能的冷却时间`，
// 要求**「时」+「该技能」**两处措辞；本条写的是**「后」+ 具名重述**「地狱变相」
// ⇒ 结构上永不命中（实测 t47ResetSelfCDSkills 名单里也没有 15006014）。
//
// 【具名是自指】Skilloverview_skillName_15006003/15006011/15006014 都是「地狱变相」，
// 即本条点的是**本技能自己**（与 t237「光火流离」同一情形），不是跨技能族。
// 因此这里不做名字反解，只要求「两个书名号内名字相同」即可判为自指重置本槽 CD，
// 避免把别的单位的同名技能错连进来。
var reB3L03NamedKillResetCD = regexp.MustCompile(`使用「([^」]+)」击杀目标后[，,]\s*重置「([^」]+)」的冷却时间`)

// b3L03NormName 去书名号与空白后比对技能名（与 skilltext 侧归一化同口径；此处自带一份以免跨包导出）。
func b3L03NormName(s string) string {
	s = strings.TrimSpace(s)
	s = strings.Trim(s, "「」<>〈〉《》")
	s = strings.ReplaceAll(s, " ", "")
	s = strings.ReplaceAll(s, "　", "")
	return s
}

// b3L03NamedKillResetsOwnCD 该技能该等级原文是否写「使用「X」击杀目标后，重置「X」CD」且两名相同。
func b3L03NamedKillResetsOwnCD(ovID, level int32) bool {
	if !b3L03SkillIDs[ovID] {
		return false
	}
	textKey, valid := combatSkillTextKey(ovID, level)
	if !valid {
		return false
	}
	ck := b3L03CacheKey{key: textKey, kind: "namedKillResetCD"}
	if v, hit := b3L03ParseCache.Load(ck); hit {
		return v.(bool)
	}
	found := false
outer:
	for _, text := range b3L03Texts(ovID, level) {
		for _, line := range strings.Split(text, "\n") {
			for _, sentence := range t31SplitSentences(line) {
				m := reB3L03NamedKillResetCD.FindStringSubmatch(sentence)
				if len(m) < 3 {
					continue
				}
				a := b3L03NormName(m[1])
				b := b3L03NormName(m[2])
				if a != "" && a == b {
					found = true
					break outer
				}
			}
		}
	}
	b3L03ParseCache.Store(ck, found)
	return found
}

// b3L03KillResetOwnCDLocked 击杀后把**本技能槽**的冷却归零（原文「重置「地狱变相」的冷却时间」）。
// 与 t47 #3 同口径：只改 CurrentCD 并按真实 cdlist 条目下发，不伪造其它效果。
func (e *CombatEngine) b3L03KillResetOwnCDLocked(actor *CombatFighter, sk *CombatSkill, kills int, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || kills <= 0 || actor.IsDead {
		return
	}
	if !b3L03SkillIDs[sk.OverviewID] || !b3L03NamedKillResetsOwnCD(sk.OverviewID, sk.SkillLevel) {
		return
	}
	if sk.CurrentCD == 0 {
		return
	}
	sk.CurrentCD = 0
	e.t47PushCDUpdateLocked(actor, sk, res)
}

// B3L03SelfLostHPAmpCapPctForTest 暴露「至多提升 N%」上限解析（专武变体才有）。
func B3L03SelfLostHPAmpCapPctForTest(ovID, level int32) (float64, bool) {
	return b3L03SelfLostHPAmpCapPct(ovID, level)
}

// B3L03NamedKillResetsOwnCDForTest 暴露「使用「X」击杀目标后重置「X」CD」句存在性。
func B3L03NamedKillResetsOwnCDForTest(ovID, level int32) bool {
	return b3L03NamedKillResetsOwnCD(ovID, level)
}

// B3L03DeflectCritDmgSpecForTest 暴露专武偏斜叠暴击伤害被动解析。
func B3L03DeflectCritDmgSpecForTest(ovID, level int32) (int32, float64, float64, bool) {
	return b3L03DeflectCritDmgSpec(ovID, level)
}

// B3L03DeflectCritDmgPermyriadForTest 暴露叠层后的暴击伤害加成（千分比）。
func B3L03DeflectCritDmgPermyriadForTest(f *CombatFighter) int32 {
	return b3L03DeflectCritDmgPermyriad(f)
}

// B3L03CritExtraDmgPctForTest 暴露「若触发暴击额外增加 N% 伤害」解析（觉醒 15006404）。
func B3L03CritExtraDmgPctForTest(ovID, level int32) (float64, bool) {
	return b3L03CritExtraDmgPct(ovID, level)
}

// B3L03HasDeflectChaseForTest 暴露 §3 句存在性。
func B3L03HasDeflectChaseForTest(ovID, level int32) bool { return b3L03HasDeflectChase(ovID, level) }

// B3L03DispelsAllGainsForTest 暴露 §6 句存在性。
func B3L03DispelsAllGainsForTest(ovID, level int32) bool { return b3L03DispelsAllGains(ovID, level) }

// B3L03CritRatePassivePermyriadForTest 暴露 §10 派生量。
func B3L03CritRatePassivePermyriadForTest(f *CombatFighter) int32 {
	return b3L03CritRatePassivePermyriad(f)
}

// B3L03ApplyCritCooldownForTest 暴露 §9 减 CD（用例直接驱动同一实现）。
func B3L03ApplyCritCooldownForTest(e *CombatEngine, res *SkillExecutionResult, actor *CombatFighter, sk *CombatSkill, crit bool) {
	e.b3L03ApplyCritCooldownLocked(res, actor, sk, crit)
}

// B3L03SingleHitCapPctForTest 暴露 §1 解析结果。
func B3L03SingleHitCapPctForTest(sk *CombatSkill) (int32, bool) { return b3L03SingleHitCapPct(sk) }

// B3L03FirstDamagePctForTest 暴露首段倍率解析（§3 追加段预算）。
func B3L03FirstDamagePctForTest(ovID, level int32) (float64, bool) {
	return b3L03FirstDamagePct(ovID, level)
}
