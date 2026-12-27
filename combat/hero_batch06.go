package combat

// hero_batch06：第六组 5 位战姬（10000068 王牌骑士杰西 / 10000019 先驱者奈莎 /
// 10000129 奶油兔可琳姆 / 10000065 青金骑士奈莫菲拉 / 10000046 三天刃修罗）的真实缺口实现。
//
// 纪律（敏捷实装，不做防御性编程）：
//   - 系数一律从该技能该等级原文现解析，不落硬编码表（skillHealRatios/skillShieldRatios 保持空表，
//     T44 守护不受影响）；解析失败即 fail-closed 不生效，绝不猜值；
//   - 通用消费者（伤害/驱散/状态挂载/护盾记账/击杀能量/回合边界）一律复用既有入口；
//   - 需要公共入口的，本文件只提供 Locked primitive + 精准 hunk（见文件尾 HOOK_B06），
//     由主控串行接入；专属逻辑先在本文件完整实现。

import (
	"log"
	"regexp"
	"strconv"
	"strings"
)

const (
	b06JessieS1    int32 = 15006801
	b06JessieS2    int32 = 15006802
	b06JessieS3    int32 = 15006803
	b06JessieS3B   int32 = 15006804
	b06JessieStand int32 = 15006884
	// 专武 +1/+10/+20/+30 的 S2 版本（ExclusiveweaponlevellinkData skillChange
	// 15006802→15006811→…→15006814；替代槽位 2 的实际技能）。
	b06JessieS2EW1 int32 = 15006811
	b06JessieS2EW2 int32 = 15006812
	b06JessieS2EW3 int32 = 15006813
	b06JessieS2EW4 int32 = 15006814

	b06NashaS1 int32 = 15001901
	b06NashaS2 int32 = 15001902
	b06NashaS3 int32 = 15001903
	// 觉醒 3 技能（AwakeData_Xls agId=10000019 num=3 main=skill mainNum=[15001903,15001904]）。
	b06NashaS3A int32 = 15001904

	b06CorimS1 int32 = 15012901
	b06CorimS2 int32 = 15012902
	b06CorimS3 int32 = 15012903

	b06NemophilaS1 int32 = 15006501
	b06NemophilaS2 int32 = 15006502
	b06NemophilaS3 int32 = 15006503

	b06ShuraS1 int32 = 15004601
	b06ShuraS2 int32 = 15004602
	b06ShuraS3 int32 = 15004603
)

// 本组用到的 Desc2 itemshow 键（配表事实：15006802 lv1Desc2=50999507,50999002；
// 15006803 lv1Desc2=51999001,50999701；15006884/15004612 均含 50999701）。
const (
	b06ItemProtect int32 = 50999507 // 保护（buff_protect，5053 族）
	b06ItemDefUp   int32 = 50999002 // 防御力上升（buff_defup）
	b06ItemShield  int32 = 50999701 // 防护罩（buff_shield，5099 族）
	b06ItemAtkUp   int32 = 50999001 // 攻击力上升（buff_atkup）
	b06ItemExtra   int32 = 51999002 // 追加回合（「再次行动」）

	// b06JessieProtectState 杰西 S2 专武族 lvNPassive 的〈保护〉载荷 state：
	// BuffStateData 50068240 = bsType1 / bsInfluence 5053（援护）/ buffItemShow 50999507 / buff_protect。
	b06JessieProtectState int32 = 50068240
)

// b06ParsePct 文本匹配第一个数值组转分数（10% ⇒ 0.10；越界/非法 false）。
func b06ParsePct(m []string) (float64, bool) {
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
	if err != nil || v <= 0 || v > 100 {
		return 0, false
	}
	return v / 100.0, true
}

// b06LivingAllies 施法者同侧全部存活单位（含施法者，按位置升序）。
func b06LivingAllies(e *CombatEngine, actor *CombatFighter) []*CombatFighter {
	return e.livingAlliesOrderedLocked(actor, false)
}

// b06ShieldSpec 取某技能的护盾 spec（stateID + 通用持续）。
// Desc2 无护盾键时 ok=false（调用方 fail-closed，不自选 state 充数）。
func b06ShieldSpec(ovID, level int32) (stateID, dur int32, ok bool) {
	for _, sp := range ActiveBuffSpecsForSkill(ovID, level) {
		if isShieldBuffState(sp.StateID) {
			d := sp.Duration
			if d <= 0 {
				d = 1
			}
			return sp.StateID, d, true
		}
	}
	return 0, 0, false
}

// b06AlliesExcept 施法者同侧、除自身外的存活单位（按位置升序）。
func b06AlliesExcept(e *CombatEngine, actor *CombatFighter) []*CombatFighter {
	out := make([]*CombatFighter, 0, 5)
	for _, f := range b06LivingAllies(e, actor) {
		if f != nil && f != actor {
			out = append(out, f)
		}
	}
	return out
}

var reB06JessieS2EWShield = regexp.MustCompile(`为除自身外的己方目标赋予\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*自身最大生命值的〈防护罩〉`)

// heroBatch06JessieS2EWShieldAmount 解析杰西 S2 专武 EW10/20/30（15006812..14）的「除自身外 N% 自身最大生命值〈防护罩〉」。
// Lv6..Lv8 的 I18n 原文在防御力上升与防护罩句前存在换行符，导致 t97 首行截断返回 0（使高等级误挂 0 值假盾）；
// 此处按全段精确原文现解析比例并乘以 EffectiveMaxHP，恢复全等级真实 8% 护盾。
func heroBatch06JessieS2EWShieldAmount(actor *CombatFighter, sk *CombatSkill) (int32, bool) {
	if actor == nil || sk == nil {
		return 0, false
	}
	switch sk.OverviewID {
	case b06JessieS2EW2, b06JessieS2EW3, b06JessieS2EW4:
	default:
		return 0, false
	}
	base := actor.EffectiveMaxHP()
	if base <= 0 {
		return 0, false
	}
	lv := sk.SkillLevel
	if lv <= 0 {
		lv = 1
	}
	for _, text := range t12SkillTexts(sk.OverviewID, lv) {
		if ratio, ok := b06ParsePct(reB06JessieS2EWShield.FindStringSubmatch(text)); ok {
			amt := int32(float64(base) * ratio)
			if amt > 0 {
				return amt, true
			}
		}
	}
	return 0, false
}

// ---- 杰西 S2（15006802）/ S2 专武族（15006811-14）/ S3（15006803-04）收件人修正 ----
//
// 背景：这一族 boxType=1（打敌方池），通用路由「BoxType==1 的非减益一律只挂施法者」
// （active_buffs.go applyActiveSkillBuffsLocked）把原文的群体收件人全部收成杰西一人。
//
// 原文（I18n lvNDesc_15006802 / 15006811-14，全级同句）：
//
//	「自身获得〈保护〉状态，对全体己方战姬生效，持续 1 回合。
//	 为全体己方目标赋予〈防御力上升〉状态，持续 2 回合，
//	 为除自身外的己方目标赋予 8% 自身最大生命值的〈防护罩〉状态，持续 1 回合。」
//
// 〈保护〉= Itemshow 50999507「援护指定目标」（bsInfluence 5053）：状态挂在**被援护者**
// 身上、来源=施法者，受击时 t85ShareDamageLocked 才找得到分担者；若只挂施法者，
// protector==target 会被跳过 ⇒ 整条保护不产生任何效果。故按原文挂全体己方（来源=杰西）。
// 15006802 的 Desc2 只有保护+防御力上升，没有盾句；15006812-814 才有「除自身外」的盾。
// 非本组技能 / 减益 spec 一律 ok=false，不动通用路由。
func heroBatch06JessieRecipients(e *CombatEngine, actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if e == nil || actor == nil || sk == nil || sp.IsDebuff {
		return nil, false
	}
	switch sk.OverviewID {
	case b06JessieS2, b06JessieS2EW1, b06JessieS2EW2, b06JessieS2EW3, b06JessieS2EW4:
		switch {
		case sp.ItemShowID == b06ItemProtect, sp.ItemShowID == b06ItemDefUp:
			return b06LivingAllies(e, actor), true
		case sp.ItemShowID == b06ItemShield || isShieldBuffState(sp.StateID):
			if sk.OverviewID == b06JessieS2 {
				// 基础版无盾句：不走本窄通道，交回通用判定。
				return nil, false
			}
			return b06AlliesExcept(e, actor), true
		}
	case b06JessieS3, b06JessieS3B:
		if sp.ItemShowID != b06ItemShield && !isShieldBuffState(sp.StateID) {
			return nil, false
		}
		if heroBatch06JessieLowHP(actor) {
			return []*CombatFighter{actor}, true
		}
		return b06LivingAllies(e, actor), true
	}
	return nil, false
}

// ---- 奈莎 S3（15001903）与觉醒（15001904）收件人修正 ----
//
// 两技能 boxType=2（己方池）⇒ 通用路由把该技能的**全部**非减益 spec 挂到本次选中的己方目标。
// 原文（I18n lvNDesc_15001903/15001904）：「…赋予 1 名己方目标〈无敌〉状态，持续 1 回合，
// 并为目标恢复 N% 自身攻击力的生命值；并使自身获得〈追加回合〉。」（觉醒追加
// 「为自身赋予〈攻击力上升〉状态，持续 2 回合」。）
// ⇒〈无敌〉(50999501) 留在目标（不改）；〈追加回合〉(51999002) 与觉醒的〈攻击力上升〉
// (50999001) 归一自身，否则绿色图标与 +50% 攻击力会落在被治疗者身上。
func heroBatch06NashaRecipients(actor *CombatFighter, sk *CombatSkill, sp ActiveBuffSpec) ([]*CombatFighter, bool) {
	if actor == nil || sk == nil || sp.IsDebuff {
		return nil, false
	}
	switch sk.OverviewID {
	case b06NashaS3, b06NashaS3A:
		if sp.ItemShowID == b06ItemExtra {
			return []*CombatFighter{actor}, true
		}
		if sk.OverviewID == b06NashaS3A && sp.ItemShowID == b06ItemAtkUp {
			return []*CombatFighter{actor}, true
		}
	}
	return nil, false
}

// ---- 杰西 15006884 受击半血护盾（本场一次） ----
//
// 原文（I18n lv1Desc_15006884，maxLevel=1，被动）：
// 「自身受到攻击后，若当前生命值低于最大生命值的50%，则会清除自身全部减益状态，
// 赋予自身不可解除的〈防护罩〉状态，效果量相当于自身最大生命值40%，
// 此效果本次战斗中只会发动一次。」
// 通用 t97 按条件前缀（受到/若）整条拒收 ⇒ ShieldAmountForSkill 恒 0（text_pct_t97.go:305 有名记录）。
var reB06JessieStand = regexp.MustCompile(`赋予自身[^。]*不可解除[^。]*〈防护罩〉状态，效果量相当于自身最大生命值\s*([0-9]+(?:\.[0-9]+)?)\s*%`)

// b06JessieStandKey 本场一次标记（holder.T225Marks 键，≥900 避让 t225 内部分区）。
const b06JessieStandKey int32 = 961

func heroBatch06JessieStandPct(level int32) (float64, bool) {
	if level <= 0 {
		level = 1
	}
	for _, text := range t12SkillTexts(b06JessieStand, level) {
		if !strings.Contains(text, "不可解除") {
			continue
		}
		if r, ok := b06ParsePct(reB06JessieStand.FindStringSubmatch(text)); ok {
			return r, true
		}
	}
	return 0, false
}

// heroBatch06JessieStandLocked 受击后结算（调用方持 e.mu；调用点见 HOOK_B06 H3）。
// 条件：持有者存活且当前 HP<50%MaxHP 且本场未发动过。效果：清除自身全部减益 +
// 不可解除护盾（Desc2 50999701 的 shield spec 载体，盾量=EffectiveMaxHP×原文比）。
// 原文未给持续回合 ⇒ 沿用通用 spec 持续（缺省 1），见报告未知项。
func (e *CombatEngine) heroBatch06JessieStandLocked(victim *CombatFighter) bool {
	if e == nil || victim == nil || victim.IsDead {
		return false
	}
	sk := t12SkillByOverview(victim, b06JessieStand)
	if sk == nil {
		return false
	}
	if victim.MaxHP <= 0 || victim.HP*2 >= victim.MaxHP {
		return false
	}
	if victim.T225Marks != nil && victim.T225Marks[b06JessieStandKey] != 0 {
		return false
	}
	ratio, ok := heroBatch06JessieStandPct(sk.SkillLevel)
	if !ok {
		return false
	}
	stateID, dur, ok := b06ShieldSpec(b06JessieStand, sk.SkillLevel)
	if !ok {
		return false
	}
	base := victim.EffectiveMaxHP()
	if base <= 0 {
		return false
	}
	amount := int32(float64(base) * ratio)
	if amount <= 0 {
		return false
	}
	e.ExecuteDispelLocked(victim, 2, 0)
	bs := ShieldBuffSpec(stateID, dur, amount, "b06:15006884:stand")
	bs.SourceSide, bs.SourcePos = victim.Side, victim.Position
	if !e.applyBuffLocked(victim.Side, victim.Position, bs) {
		return false
	}
	if victim.T225Marks == nil {
		victim.T225Marks = map[int32]int32{}
	}
	victim.T225Marks[b06JessieStandKey] = 1
	log.Printf("[Combat] b06 15006884 半血护盾 holder=%s pos=%d amount=%d dur=%d", victim.Name, victim.Position, amount, dur)
	return true
}

// ---- 奈莎 S1 按实际伤害回血（生产直连，不经过 AGF_T31_DE_HEAL 开关） ----
//
// 原文（I18n lvNDesc_15001901，六级同句）：
// 「…并为己方生命值比例最低的目标恢复造成伤害量的  10% 的生命值。」
// 旧模板要求「造成伤害量」与数值紧贴，「量」与「10%」之间多一个「的」导致六级全 miss
// （t195/t196 缺口，t207 用 AGF_T31_DE_HEAL 开关隔离）。用户已明确不要开关：
// 本函数只认 15001901 单 ID、无条件句、单值，比例从当级原文现解析；
// 结算复用 t31 同口径（实际 HP 损失基量 → 最低血友方 → 禁疗跳过 → 引擎受疗修正 → 钳制 →
// RecordHeal + dmgType=5 hit），与通用 applyTextDamageHealLocked 不双算
// （res.textDamageHealDone 互斥：任一先结算，另一跳过）。
var (
	reB06NashaS1   = regexp.MustCompile(`为(自身|全体我方目标|全体己方目标|我方生命值比例最低的目标|己方生命值比例最低的目标)恢复造成伤害量(?:的)?\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*的生命值`)
	b06CondMarkers = []string{"击杀", "若", "当", "偏斜", "触发", "每"}
)

// heroBatch06NashaS1Ratio 解析 15001901 当级原文的回血比（分数）。
// 目标恒为最低血友方（原文唯一写法）；多值/条件句/非本 ID 一律 false。
func heroBatch06NashaS1Ratio(level int32) (float64, bool) {
	if level <= 0 {
		level = 1
	}
	seen := 0
	ratio := 0.0
	for _, text := range t12SkillTexts(b06NashaS1, level) {
		for _, sentence := range t31SplitSentences(text) {
			for _, m := range reB06NashaS1.FindAllStringSubmatch(sentence, -1) {
				if len(m) < 3 {
					continue
				}
				if m[1] != "己方生命值比例最低的目标" && m[1] != "我方生命值比例最低的目标" {
					return 0, false
				}
				prefix := sentence[:strings.Index(sentence, m[0])]
				bad := false
				for _, c := range b06CondMarkers {
					if strings.Contains(prefix, c) {
						bad = true
						break
					}
				}
				if bad {
					return 0, false
				}
				v, err := strconv.ParseFloat(strings.TrimSpace(m[2]), 64)
				if err != nil || v <= 0 || v > 100 {
					return 0, false
				}
				ratio = v / 100.0
				seen++
			}
		}
	}
	if seen != 1 {
		return 0, false
	}
	return ratio, true
}

// heroBatch06NashaS1Locked S1 伤害结算后的回血（调用方持 e.mu；调用点见 HOOK_B06 H4）。
// damage = 本次施放破盾后扣血合计（调用方按 t31 口径传入 damageDealtTotal，护盾已剔除、含致死前溢出）。
// res.textDamageHealDone 已置位（通用通道先结算）时直接返回 0，不双算。
func (e *CombatEngine) heroBatch06NashaS1Locked(actor *CombatFighter, sk *CombatSkill, damage int64, res *SkillExecutionResult) int {
	if e == nil || actor == nil || sk == nil || res == nil {
		return 0
	}
	if sk.OverviewID != b06NashaS1 || damage <= 0 {
		return 0
	}
	if res.textDamageHealDone {
		return 0
	}
	ratio, ok := heroBatch06NashaS1Ratio(sk.SkillLevel)
	if !ok {
		return 0
	}
	team := e.teamForSideLocked(actor.Side)
	var best *CombatFighter
	bestRatio := 2.0
	for _, pos := range combatPositions() {
		f := team[pos]
		if f == nil || f.IsDead || f.MaxHP <= 0 {
			continue
		}
		r := float64(f.HP) / float64(f.MaxHP)
		if best == nil || r < bestRatio {
			best, bestRatio = f, r
		}
	}
	if best == nil {
		return 0
	}
	res.textDamageHealDone = true
	amount := boundedCombatInt32(float64(damage) * ratio)
	if amount <= 0 {
		return 0
	}
	actual, _ := e.applyFighterHealLocked(actor, best, sk, amount, "heal")
	if actual <= 0 {
		return 0
	}
	e.ensureDamageTelLocked().RecordHeal(actor, best, int64(actual))
	res.TargetHits = append(res.TargetHits, e.healHit(best, actual))
	log.Printf("[Combat] b06 15001901 按伤害回血 battleId=%d ratio=%.3f damage=%d healed=%d target=%s", e.BattleID, ratio, damage, actual, best.Name)
	return 1
}

// ---- 青金骑士 15006502「青金领域」自身回合结束群奶 ----
//
// 原文（I18n lvNDesc_15006502，被动段）：
// 「青金骑士在场时使全体己方目标被暴击时受到的伤害减少 10% ，
// 自身回合结束时，为全体己方目标恢复 5% 目标最大生命值的血量。」
// 前半（被暴击减伤）已由 t50 组 5 实现；后半（回合末群奶）全树无消费者，本函数补齐。
// 每目标回 N% 其自身 MaxHP（「目标最大生命值」）。
var reB06QingjinHeal = regexp.MustCompile(`自身回合结束时，为全体己方目标恢复\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*目标最大生命值的血量`)

func heroBatch06QingjinHealPct(level int32) (float64, bool) {
	if level <= 0 {
		level = 1
	}
	for _, text := range t12SkillTexts(b06NemophilaS2, level) {
		if m := reB06QingjinHeal.FindStringSubmatch(text); m != nil {
			return b06ParsePct(m)
		}
	}
	return 0, false
}

// heroBatch06QingjinTurnEndLocked 自身回合结束时的群奶（调用方持 e.mu；调用点 HOOK_B06 H5）。
// 条件：持有者存活（「在场」）。禁疗/死亡目标跳过；MaxHP 钳制。
// 回合末无 res 通道，只落 HP + 遥测记账（6016 下发可见；绿字 hit 通道由主控在 hook 处定夺，见 H5）。
func (e *CombatEngine) heroBatch06QingjinTurnEndLocked(holder *CombatFighter) int {
	if e == nil || holder == nil || holder.IsDead {
		return 0
	}
	sk := t12SkillByOverview(holder, b06NemophilaS2)
	if sk == nil {
		return 0
	}
	ratio, ok := heroBatch06QingjinHealPct(sk.SkillLevel)
	if !ok {
		return 0
	}
	n := 0
	for _, f := range b06LivingAllies(e, holder) {
		if f.MaxHP <= 0 {
			continue
		}
		amount := int32(float64(f.EffectiveMaxHP()) * ratio)
		if amount <= 0 {
			continue
		}
		if actual, _ := e.applyFighterHealLocked(holder, f, sk, amount, "b06_qingjin_turnend"); actual > 0 {
			e.ensureDamageTelLocked().RecordHeal(holder, f, int64(actual))
			n++
		}
	}
	if n > 0 {
		log.Printf("[Combat] b06 15006502 青金领域回合末群奶 holder=%s healed=%d", holder.Name, n)
	}
	return n
}

// ---- 三天刃修罗：修罗模式判定 / 单次伤害上限 / 受击损失盾 ----
//
// 原文族（I18n）：S2 rank/专武分支 15004611-14/15004621-24 被动段：
// 「获得被动效果，单次受到的技能伤害不会超过自身生命最大值的 99% /70%。
// 自身处于「修罗模式」下受到攻击后，赋予自身 10% /20% 自身已损失生命值的〈防护罩〉状态，持续 2 回合。」
// （11/21：99% 无盾句；12/13/22/23：99%+10% 盾；14/24：70%+20% 盾）
// 通用 t54 只认 15007482，t97 按条件前缀拒收受击盾 ⇒ 本文件补齐。
var (
	reB06ShuraCap    = regexp.MustCompile(`单次受到的技能伤害不会超过自身生命最大值的\s*([0-9]+)\s*%`)
	reB06ShuraShield = regexp.MustCompile(`受到攻击后，赋予自身\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*自身已损失生命值的〈防护罩〉`)
)

// b06ShuraFamily 单次上限+受击盾两句的载体（S2 rank/专武分支）。
var b06ShuraFamily = map[int32]bool{
	15004611: true, 15004612: true, 15004613: true, 15004614: true,
	15004621: true, 15004622: true, 15004623: true, 15004624: true,
}

// b06ShuraForm 修罗模式形态技能（S3 施放后 evolSkill 切换到的技能表成员）。
// HERO-P0-04: 15004607 为变身前觉醒 S3，不属于修罗形态；补全 EW 变身后 S2（15004621..24）。
var b06ShuraForm = map[int32]bool{
	15004604: true, 15004605: true, 15004606: true, 15004608: true,
	15004621: true, 15004622: true, 15004623: true, 15004624: true,
}

// b06ShuraModeIconState 玩家修罗模式 UI 常驻展示状态（bsType=0、bsInfluence=20001、
// buffItemShow=50046310、bsIcon="buff_shyura_unchanging"、bsFloatText="buffstate_text_50046310"）。
// 与 Boss 专用 50046042（bsInfluence=1001 攻+30%/速+20%）及隐形标记 50046310（buffItemShow=0）不同，
// 本行仅作无回合数（Duration=0）纯展示标志，随 CP 归零退出修罗模式时一并移除。
const b06ShuraModeIconState int32 = 50046320

// heroBatch06ShuraInMode 持有者是否处于修罗模式：持有形态技能，或带修罗模式状态
// （t225StAshura=50046310 含永久 Duration=0 及 15004684/85 有限回合，或展示图标 50046320）。
func heroBatch06ShuraInMode(f *CombatFighter) bool {
	if f == nil || f.IsDead {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && b06ShuraForm[sk.OverviewID] {
			return true
		}
	}
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		if b.StateID == t225StAshura || b.StateID == b06ShuraModeIconState {
			return true
		}
	}
	return false
}

// heroBatch06ShuraModeS3Overview 判断技能是否属于玩家修罗 S3（基础/形态/觉醒/觉醒形态）。
func heroBatch06ShuraModeS3Overview(ovID int32) bool {
	switch ovID {
	case b06ShuraS3, 15004604, 15004607, 15004608:
		return true
	}
	return false
}

// heroBatch06FilterShuraS3Specs 运行时过滤 15004603/04/07/08 的 lvNDesc2 误挂项。
// 配表 lvNDesc2="50046310,50999201,50999001,50999509" 包含关键词超链接：
//   - 50046310 会反查到 Boss 版 50046042（1 回合攻速+30%/20%），导致客户端头像下出现 1 回合倒计时；
//   - 50999001（40102124 攻击力上升）与 50999509（贯穿模块）原文只属于回合开始 CP>=80 二选一；
//
// 因此施放 S3 时仅保留对敌方的 50999201〈攻击力下降〉（100%，持续 2 回合）。
// 仅在 applyActiveSkillBuffsLocked 运行时收窄，不动 ActiveBuffSpecsForSkill 以兼容 t338 结构测试。
func heroBatch06FilterShuraS3Specs(ovID int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if !heroBatch06ShuraModeS3Overview(ovID) || len(specs) == 0 {
		return specs
	}
	filtered := make([]ActiveBuffSpec, 0, 1)
	for _, sp := range specs {
		if sp.ItemShowID != 50999201 {
			continue
		}
		sp.Probability = 100
		sp.Duration = 2
		sp.IsDebuff = true
		filtered = append(filtered, sp)
	}
	return filtered
}

// heroBatch06ShuraHolderSkill 取持有者命中的家族技能（槽位升序首个）。
func heroBatch06ShuraHolderSkill(victim *CombatFighter) *CombatSkill {
	if victim == nil {
		return nil
	}
	slots := make([]int32, 0, len(victim.Skills))
	for slot := range victim.Skills {
		slots = append(slots, slot)
	}
	sortInt32s(slots)
	for _, slot := range slots {
		if sk := victim.Skills[slot]; sk != nil && b06ShuraFamily[sk.OverviewID] {
			return sk
		}
	}
	return nil
}

// heroBatch06ShuraCapPct 家族单次伤害上限（99/70，从当级原文现解析）。
func heroBatch06ShuraCapPct(sk *CombatSkill) (int32, bool) {
	if sk == nil {
		return 0, false
	}
	for _, text := range t12SkillTexts(sk.OverviewID, sk.SkillLevel) {
		m := reB06ShuraCap.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		v, err := strconv.Atoi(strings.TrimSpace(m[1]))
		if err != nil || v <= 0 || v > 100 {
			return 0, false
		}
		return int32(v), true
	}
	return 0, false
}

// heroBatch06ShuraCapLocked 单次伤害上限夹取（t54 同口径；调用点 HOOK_B06 H6）。
func (e *CombatEngine) heroBatch06ShuraCapLocked(victim *CombatFighter, dmg int32) (int32, bool) {
	if e == nil || victim == nil || dmg <= 0 {
		return dmg, false
	}
	if e.passivesDisabled || e.fighterHasPassiveLockLocked(victim) {
		return dmg, false
	}
	sk := heroBatch06ShuraHolderSkill(victim)
	if sk == nil {
		return dmg, false
	}
	pct, ok := heroBatch06ShuraCapPct(sk)
	if !ok {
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
	return capValue, true
}

// heroBatch06ShuraShieldPct 受击损失盾比值（10/20，从当级原文现解析；无盾句 false）。
func heroBatch06ShuraShieldPct(sk *CombatSkill) (float64, bool) {
	if sk == nil {
		return 0, false
	}
	for _, text := range t12SkillTexts(sk.OverviewID, sk.SkillLevel) {
		if m := reB06ShuraShield.FindStringSubmatch(text); m != nil {
			return b06ParsePct(m)
		}
	}
	return 0, false
}

// heroBatch06ShuraAttackedShieldLocked 修罗模式下受击损失盾（调用方持 e.mu；调用点 H3）。
// 条件：持有家族技能 + 处于修罗模式 + 存活。盾量=已损失生命值×原文比，持续走通用 spec
// （原文持续 2 回合）。基量用 EffectiveMaxHP-HP（与上限口径一致），下限钳 0。
func (e *CombatEngine) heroBatch06ShuraAttackedShieldLocked(victim *CombatFighter) bool {
	if e == nil || victim == nil || victim.IsDead || e.passivesDisabled || e.fighterHasPassiveLockLocked(victim) {
		return false
	}
	sk := heroBatch06ShuraHolderSkill(victim)
	if sk == nil || !heroBatch06ShuraInMode(victim) {
		return false
	}
	ratio, ok := heroBatch06ShuraShieldPct(sk)
	if !ok {
		return false
	}
	stateID, dur, ok := b06ShieldSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return false
	}
	lost := victim.EffectiveMaxHP() - victim.HP
	if lost < 0 {
		lost = 0
	}
	amount := int32(float64(lost) * ratio)
	if amount <= 0 {
		return false
	}
	bs := ShieldBuffSpec(stateID, dur, amount, "b06:shura:attacked")
	bs.SourceSide, bs.SourcePos = victim.Side, victim.Position
	if !e.applyBuffLocked(victim.Side, victim.Position, bs) {
		return false
	}
	log.Printf("[Combat] b06 修罗受击盾 holder=%s pos=%d lost=%d amount=%d dur=%d", victim.Name, victim.Position, lost, amount, dur)
	return true
}

// ---- 主动技能 lvNPassive 载荷的「自身被动载体」收敛 ----
//
// 15006811-14 与 15004611-14/21-24 的 lvNPassive 列是**自身**被动载体：
//
//	杰西：「获得被动效果：战斗开始时赋予自身〈保护〉状态，对全体己方战姬生效，持续 1 回合」
//	      （50068240 = Itemshow 50999507 保护 / 5053）；
//	修罗：「获得被动效果，单次受到的技能伤害不会超过自身生命最大值的 N%」（50046240/41）
//	      与「…受到攻击后赋予自身 N% 已损失生命值的〈防护罩〉」（50046230/31）；
//	      以及修罗 S3（15004603/04/07/08）的 lvNPassive=[50046310]（「修罗模式」自身状态标记）。
//
// 通用 applySkillPassivesLocked 按 sk.BoxType==1 把载荷挂到**本次命中的敌人**身上，
// 与原文「…自身…」相反：杰西会把可显示的〈保护〉图标刷到敌人头上，修罗 S3 会把 50046310
// 错挂到敌人身上。此处收敛收件人为施法者自身，不改载荷、不改持续。
func heroBatch06PassiveSelfOnly(ovID int32) bool {
	switch ovID {
	case b06JessieS2EW1, b06JessieS2EW2, b06JessieS2EW3, b06JessieS2EW4,
		15004603, 15004604, 15004607, 15004608:
		return true
	}
	return b06ShuraFamily[ovID]
}

// heroBatch06BattleStartPassiveSkill 判断该**主动**技能的 lvNPassive 载荷是否原文写在
// 「战斗开始时」（只有杰西 S2 专武族；修罗两族是常驻上限/受击盾标记，原文无起手句，
// 由上限夹取与受击链各自消费，不在构建期挂载）。
func heroBatch06BattleStartPassiveSkill(ovID int32) bool {
	switch ovID {
	case b06JessieS2EW1, b06JessieS2EW2, b06JessieS2EW3, b06JessieS2EW4:
		return true
	}
	return false
}

// heroBatch06BattleStartPassivesLocked 构建期（=战斗开始时）挂载上述被动载荷。
// 收件人=全体己方（原文「对全体己方战姬生效」；5053 援护靠来源找回施法者），持续 1 回合。
func (e *CombatEngine) heroBatch06BattleStartPassivesLocked(f *CombatFighter, slots []int32) int {
	if e == nil || f == nil || f.IsDead {
		return 0
	}
	applied := 0
	allies := b06LivingAllies(e, f)
	for _, slot := range slots {
		sk := f.Skills[slot]
		if sk == nil || sk.IsPassive || len(sk.Passives) == 0 || !heroBatch06BattleStartPassiveSkill(sk.OverviewID) {
			continue
		}
		for _, stateID := range sk.Passives {
			if stateID <= 0 {
				continue
			}
			spec := BuffSpecFromConfig(stateID, 1) // 原文「持续 1 回合」
			if spec == nil {
				continue
			}
			spec.Label = "b06:start:" + itoa32(sk.OverviewID)
			spec.SourceSide, spec.SourcePos = f.Side, f.Position
			for _, rc := range allies {
				if e.applyBuffLocked(rc.Side, rc.Position, spec) {
					applied++
				}
			}
		}
	}
	return applied
}

// heroBatch06NoCounterHoldsLocked t67「本次攻击不会被反击」的条件收紧。
// 修罗 S1 基础（15004601）与形态（15004605）原文均把该子句放在「处于修罗模式时」下；其余技能无条件成立。
// 依据：SkilloverviewData 15004601/15004605 lv1Desc「…处于修罗模式时，本次攻击不会被反击。」
// （客户端 configs_lua 同行逐字一致）。
func heroBatch06NoCounterHoldsLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if sk == nil {
		return false
	}
	if sk.OverviewID == b06ShuraS1 || sk.OverviewID == 15004605 {
		return heroBatch06ShuraInMode(actor)
	}
	return true
}

// heroBatch06ShuraS2IgnoresResistLocked 判定「修罗模式下『三重震甲』无视目标状态抵抗」。
// 依据：SkilloverviewData / I18nData 15004602/06/11..14/21..24 逐字均含
// 「修罗模式下「三重震甲」无视目标状态抵抗」。
func heroBatch06ShuraS2IgnoresResistLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if actor == nil || sk == nil || !heroBatch06ShuraInMode(actor) {
		return false
	}
	switch sk.OverviewID {
	case b06ShuraS2, 15004606:
		return true
	default:
		return b06ShuraFamily[sk.OverviewID]
	}
}

// ---- 修罗 S3（15004603/04/07/08）能量与修罗模式子句 ----
//
// 原版口径以**真机显示 I18n 原文**为准（work/device_lua_all/Utility.lua:7405
// I18nFormat.GetString('Skilloverview_lv'..lv..'Desc_'..id)，I18nData_Xls.lua:23238）：
//
//	「…自身技能能够获得能量，自身受到攻击时，若受到伤害高于自身最大生命的 40% ，则消耗 20 能量值。
//	  「修罗模式」：进入「修罗模式」，技能效果获得提升。自身回合开始时，若自身能量大于等于 80 ，
//	  消耗 30 能量值，为自身减少冷却时间 1 回合，并随机赋予〈攻击力上升〉或〈贯穿模块〉状态，持续 1 回合；
//	  任意角色回合结束时若自身能量值为 0 ，则结束「修罗模式」。」
//
// 对应 BuffstateData 状态：50046323（攻击力上升 buff_atkup） / 50046324（贯穿模块 50999509）。
// 受击耗能通过 heroBatch06ShuraOnHitCPWithDamageLocked(victim, dmg) 判定实际伤害 > 40% EffectiveMaxHP；
// 回合开始通过 heroBatch06ShuraModeTurnStartLocked(actor) 在修罗模式下判定并结算。
const (
	b06ShuraModeAtkUpState  int32 = 50046323 // BuffstateData: buffItemShow=50999001, buff_atkup
	b06ShuraModePierceState int32 = 50046324 // BuffstateData: buffItemShow=50999509, buff_piercing_unchanging
)

var (
	reB06ShuraHitCP     = regexp.MustCompile(`自身受到攻击时\s*[，,]?\s*若受到伤害高于自身最大生命的\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*[，,]?\s*则消耗\s*([0-9]+)\s*能量值`)
	reB06ShuraTurnStart = regexp.MustCompile(`自身回合开始时\s*[，,]?\s*若自身能量大于等于\s*([0-9]+)\s*[，,]?\s*消耗\s*([0-9]+)\s*能量值\s*[，,]?\s*为自身减少冷却时间\s*([0-9]+)\s*回合[^。]*?随机赋予\s*[〈「]?\s*攻击力上升\s*[〉」]?\s*或\s*[〈「]?\s*贯穿模块\s*[〉」]?\s*状态\s*[，,]?\s*持续\s*([0-9]+)\s*回合`)
	b06ShuraS3Family    = []int32{15004603, 15004604, 15004607, 15004608}
)

// heroBatch06ShuraS3Skill 取持有者的 S3 家族技能（基础/变身后/觉醒/觉醒变身后）。
func heroBatch06ShuraS3Skill(f *CombatFighter) *CombatSkill {
	if f == nil {
		return nil
	}
	for _, ovID := range b06ShuraS3Family {
		if sk := t12SkillByOverview(f, ovID); sk != nil {
			return sk
		}
	}
	return nil
}

// heroBatch06ShuraHitCPThreshold 解析受击耗能子句的伤害阈值百分比与能量消耗量。缺句/越界 fail-closed。
func heroBatch06ShuraHitCPThreshold(ovID, level int32) (thresholdPct float64, cost int32, ok bool) {
	for _, text := range t12SkillTexts(ovID, level) {
		m := reB06ShuraHitCP.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		th, err := strconv.ParseFloat(strings.TrimSpace(m[1]), 64)
		if err != nil || th <= 0 || th > 100 {
			return 0, 0, false
		}
		c, err := strconv.Atoi(strings.TrimSpace(m[2]))
		if err != nil || c <= 0 {
			return 0, 0, false
		}
		return th, int32(c), true
	}
	return 0, 0, false
}

// heroBatch06ShuraHitCP 解析受击耗能子句（消耗量）。缺句/越界 fail-closed。
func heroBatch06ShuraHitCP(ovID, level int32) (int32, bool) {
	_, cost, ok := heroBatch06ShuraHitCPThreshold(ovID, level)
	return cost, ok
}

// heroBatch06ShuraOnHitCPWithDamageLocked 受击耗能（调用方持 e.mu；真实命中后同点调用）。
// 对照真机 I18n（I18nData_Xls.lua:23238）：受到伤害严格高于自身最大生命 thresholdPct%（40%）时消耗 cost（20）CP，夹到 0。
func (e *CombatEngine) heroBatch06ShuraOnHitCPWithDamageLocked(victim *CombatFighter, dmg int32) int32 {
	if e == nil || victim == nil || victim.IsDead || dmg <= 0 {
		return 0
	}
	sk := heroBatch06ShuraS3Skill(victim)
	if sk == nil {
		return 0
	}
	thPct, cost, ok := heroBatch06ShuraHitCPThreshold(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	maxHP := victim.EffectiveMaxHP()
	if maxHP <= 0 || float64(dmg)*100.0 <= float64(maxHP)*thPct {
		return 0
	}
	before := victim.CP
	victim.CP -= cost
	if victim.CP < 0 {
		victim.CP = 0
	}
	spent := before - victim.CP
	if spent <= 0 {
		return 0
	}
	// B10：受击目标并非当前行动者，须下发 51999019 (beInfluence=11023) 同步其最新 CP 至客户端。
	e.queueNonActorCPSyncLocked(victim)
	log.Printf("[Combat] b06 15004603 族受击耗能 holder=%s dmg=%d maxHP=%d cost=%d cp=%d", victim.Name, dmg, maxHP, spent, victim.CP)
	return spent
}

// heroBatch06ShuraTurnStartRule 解析「修罗模式」回合开始条目（能量阈值、耗能、减 CD 回合、状态持续）。
func heroBatch06ShuraTurnStartRule(ovID, level int32) (minCP, costCP, cdDown, dur int32, ok bool) {
	for _, text := range t12SkillTexts(ovID, level) {
		m := reB06ShuraTurnStart.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		vMin, err1 := strconv.Atoi(strings.TrimSpace(m[1]))
		vCost, err2 := strconv.Atoi(strings.TrimSpace(m[2]))
		vCD, err3 := strconv.Atoi(strings.TrimSpace(m[3]))
		vDur, err4 := strconv.Atoi(strings.TrimSpace(m[4]))
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil || vMin <= 0 || vCost <= 0 || vCD <= 0 || vDur <= 0 {
			return 0, 0, 0, 0, false
		}
		return int32(vMin), int32(vCost), int32(vCD), int32(vDur), true
	}
	return 0, 0, 0, 0, false
}

// heroBatch06ShuraModeTurnStartLocked 修罗模式下自身回合开始结算（调用方持 e.mu）。
// 若处于修罗模式且持有 15004603 族且自身能量 >= 80：消耗 30 CP，自身全部冷却 >0 的技能减 1 回合，
// 并随机赋予〈攻击力上升〉(50046323) 或〈贯穿模块〉(50046324) 状态，持续 1 回合。
func (e *CombatEngine) heroBatch06ShuraModeTurnStartLocked(actor *CombatFighter) bool {
	if e == nil || actor == nil || actor.IsDead || e.passivesDisabled || e.fighterHasPassiveLockLocked(actor) {
		return false
	}
	if !heroBatch06ShuraInMode(actor) {
		return false
	}
	sk := heroBatch06ShuraS3Skill(actor)
	if sk == nil {
		return false
	}
	minCP, costCP, cdDown, dur, ok := heroBatch06ShuraTurnStartRule(sk.OverviewID, sk.SkillLevel)
	if !ok || actor.CP < minCP {
		return false
	}
	actor.CP -= costCP
	if actor.CP < 0 {
		actor.CP = 0
	}
	cdChanged := false
	for _, slot := range t114SortedSlots(actor) {
		if s := actor.Skills[slot]; s != nil && !s.IsPassive && s.CurrentCD > 0 {
			s.CurrentCD -= cdDown
			if s.CurrentCD < 0 {
				s.CurrentCD = 0
			}
			cdChanged = true
		}
	}
	if cdChanged {
		actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
	}
	stID := b06ShuraModePierceState
	if e.rollActiveBuffProbabilityLocked(actor, 50, "b06:shura:mode_turn_start", 0) {
		stID = b06ShuraModeAtkUpState
	}
	if spec := BuffSpecFromConfig(stID, dur); spec != nil {
		spec.Label = "b06:shura:mode_turnstart"
		spec.SourceSide, spec.SourcePos = actor.Side, actor.Position
		e.applyBuffLocked(actor.Side, actor.Position, spec)
	}
	log.Printf("[Combat] b06 修罗模式回合开始 holder=%s cost=%d cp=%d cdDown=%d state=%d dur=%d",
		actor.Name, costCP, actor.CP, cdDown, stID, dur)
	return true
}

// heroBatch06ShuraS3PreCleanseLocked 觉醒修罗变身后 S3（15004608）施放前清除自身全部减益，
// 与未变身觉醒 S3（15004607，在 morphLocked 变身前自净）保持同口径，保证攻击伤害计算不受
// 施放前挂在自身的〈攻击力下降〉等减益影响；并在 activeDispelExclusiveOwned 独占防止伤害后重复净化。
func (e *CombatEngine) heroBatch06ShuraS3PreCleanseLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.OverviewID != 15004608 {
		return
	}
	if !t286SelfDispelClause(sk.OverviewID, sk.SkillLevel) {
		return
	}
	if removed := e.ExecuteDispelLocked(actor, 2, 0); len(removed) > 0 {
		log.Printf("[Combat] b06 觉醒修罗 S3 施放前自净 battleId=%d side=%s pos=%d skillOv=%d 解除弱化=%d",
			e.BattleID, actor.Side, actor.Position, sk.OverviewID, len(removed))
	}
}

// HOOK_B06（主控串行接入用精准 hunk，专属 primitive 已在本文件/skill_heal_shield.go 实现）：
//
// H1 杰西 S3 盾量：buff.go ShieldAmountForSkill 内 t238 分支之后、unknown 分支之前插入：
//   if amt, ok := heroBatch06ShieldAmountForSkill(actor, sk); ok {
//       return amt, true
//   }
//   （当级文本已含成长，函数内不再乘 ShieldBonus；非 15006803/04 直接 false。）
//
// H2 杰西群增益收件人：active_buffs.go applyActiveSkillBuffsLocked 的非减益 else 分支内，
//   `recipients := liveTargets` 之后插入：
//   if fixed, ok := heroBatch06JessieRecipients(e, actor, sk, sp); ok {
//       recipients = fixed
//   }
//   （15006802 防御力上升→全体己方；S3 护盾常态→全体己方/低血→自身；保护保持自身。）
//
// H3 受击派发：trigger_onhit_t12.go t12OnHitTriggersLocked 尾部（t182 行之后）插入：
//   e.heroBatch06JessieStandLocked(victim)
//   e.heroBatch06ShuraAttackedShieldLocked(victim)
//   （15006884 本场一次 + 修罗模式损失盾；victim=受击者=holder；两函数各自 fail-closed。）
//
// H4 奈莎 S1 回血：engine_skill.go t31 结算块之后（t16H3/applyTextDamageHealLocked 调用处，
//   约 :1317-1326）插入：
//   e.heroBatch06NashaS1Locked(actor, sk, damageDealtTotal, res)
//   （函数内以 res.textDamageHealDone 与通用通道互斥，不双算；damageDealtTotal 同 t31 基量。）
//   可选替代：在 text_pct_t31.go damageHealRulesFromText 内 15001901 单 ID 旁路
//   t31DamageHealReOptionalDe 模板；与本 H4 二选一，不可同上（同上则 H4 因互斥键跳过，无害但冗余）。
//
// H5 青金领域回合末群奶：turn_boundary_t35.go onActorTurnEndLocked 内
//   t35BoundaryDispatchLocked 调用之后插入：
//   e.heroBatch06QingjinTurnEndLocked(actor)
//   （绿字 hit 通道：回合末无 res 可挂，6016 下发 HP 可见；如需 6018 TargetHitermain 绿字，
//   主控另行定夺 push 点，本函数只落 HP + 遥测。）
//
// H6 修罗单次上限：engine_skill.go t54 夹取块之后（约 :1043-1049）插入：
//   if capped, applied := e.heroBatch06ShuraCapLocked(target, dmg); applied {
//       dmg = capped; reported = capped; segValues = t54ScaleSegmentValues(segValues, capped)
//   }
//   （99%/70% 原文值；时点与 t54 同层：全乘算减伤之后、护盾吸收之前。）
