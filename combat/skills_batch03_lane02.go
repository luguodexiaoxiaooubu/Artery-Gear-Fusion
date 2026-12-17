package combat

// skills_batch03_lane02.go — B03-G02（组02）真实缺口实现。
//
// 归属（ArmorgirlData skillInfo + 觉醒变体；rankAg=0 无 RANK 机体行；无专武；
// exSkill 为远征非战斗；15005811-13 为 EnemyData 20700058/21620058 boss 模板非玩家归属）：
//   10000052 青岚琉璃：15005201/15005202/15005203；觉醒 15005204（S3 觉醒，+攻击上升2回合）。
//   10000055 钢铁挽马德拉：15005501/15005502（被动以牙还牙）/15005503；觉醒 15005504（S3 觉醒，眩晕 25%→35%）。
//   10000056 爪子猫卡西：15005601/15005602/15005603；觉醒 15005604（S2 觉醒，+解除1增益）。
//   10000057 御巫折鹤千羽：15005701/15005702（被动鹤之加护）/15005703；觉醒 15005704（S3 觉醒，+自推50%）。
//   10000058 一天刃千早：15005801/15005802/15005803；觉醒 15005804（S3 觉醒，+暴击追加回合，maxLevel=8）。
//
// 已有通用消费直接覆盖（本文件不重复实现，测试族锁定回归）：
//   伤害倍率走通用配表通道；不可强化/减速/眩晕/电击/速度上升/防御下降/攻击上升走
//   ActiveBuffSpecsForSkill（逐级概率/持续已探针核对）；击杀减 CD/应急装置/自推走 t47；
//   ≥2 暴击追加回合走 t39；15005502 反击走 t12 族 D；15005501 具名减 CD/各自逐掷走 t173；
//   15005701 按伤回血走 t97；15005703/04 击杀应急+推进走 t47（#12/#13）；
//   maxHP 增伤走通用 ScaleByMaxHP。
// 本文件只补通用链没有的 9 个真实缺口（L02-01…L02-09）：
//   L02-01 15005202「以克制目标属性判定」（allowlist 缺 ID）。
//   L02-02 15005602 本体 5% 追击 15005603（t114 只认觉醒 15005604）。
//   L02-03 15005603「延长目标所有减益状态 1 回合」（allowlist 缺 ID + 措辞「所有」）。
//   L02-04 15005604「解除目标 1 个增益状态」（通用 dispel 解析恒 miss）。
//   L02-05 15005702 被动「按已损失生命值提攻击 + 半血以下提速」（无消费点）。
//   L02-06 15005801/15005804「本次攻击暴击伤害增加 N%」（t114CastCritDmgBonusLocked 单 ID 门）。
//   L02-07 15005802「暴击则目标减益延长 1 回合」（无暴击延长消费点）。
//   L02-08 15005802「一天刃攻击暴击则自身全部技能 CD-1」（t221 单 ID 门 + 措辞「所有技能」+ 施放者全技能域）。
//   L02-09 15005703/15005704「消耗自身当前 20% 生命值」（无生命消耗消费点）。
// 另有 3 个通用侧修正（本组接管，不碰他组技能）：
//   M-01 15005601 电击持续 1→2（通用把「额外造成 1 个」的 1 误当持续）。
//   M-02 15005601「若目标处于电击则额外 +1 电击」（条件追加无消费点，接管本技能电击两句）。
//   M-03 15005602「2 至 4 个电击」（通用只落 1 个，接管本技能电击；总数均匀 2/3/4 为推断）。
//   M-04 15005703/04 应急装置通用落子让位（击杀语境状态不得在施放时挂载，t47 只管击杀）。
// 未证保留 partial（见 REPORT）：15005603 电击引爆（51999004 无载体无数值，与 15003103 同口径未知）；
// M-03 总数分布均匀为推断；L02-08「一天刃攻击时」按单位全技能域（S1/S3 暴击同样减 CD）为字面口径。
// 纪律：数值一律从精确级原文解析，失败 fail-closed；接线点见各函数头 HOOK。

import (
	"log"
	"regexp"
	"strconv"

	"server/config"
)

const (
	b03L02RuriS2      int32 = 15005202
	b03L02KaxiS1      int32 = 15005601
	b03L02KaxiS2      int32 = 15005602
	b03L02KaxiS2Awake int32 = 15005604
	b03L02ChihayaS2   int32 = 15005702
	b03L02ChihayaS3   int32 = 15005703
	b03L02ChihayaS3Aw int32 = 15005704
	b03L02HitoriS1    int32 = 15005801
	b03L02HitoriS2    int32 = 15005802
	b03L02HitoriS3    int32 = 15005803
	b03L02HitoriS3Aw  int32 = 15005804
)

// ---------- L02-01 克制属性判定 ----------

// b03L02CounterElementSkills 含「本次攻击会以克制目标的属性进行判定」的本组名单。
// 原文与 15002504/15009703/15003901 逐字同句（ElementBeats 环 1→3→2→1→…即 map 1:3/2:1/3:2），
// 口径复用 h2CounterElement，不另立环表。
var b03L02CounterElementSkills = map[int32]bool{
	b03L02RuriS2: true,
}

// b03L02CounterElement 返回「克制目标」的攻击属性。
// HOOK：engine_skill.go 伤害链 elemRel 分支（l03/b02L05 之后，互斥改写）。
func b03L02CounterElement(sk *CombatSkill, target *CombatFighter) (int32, bool) {
	if sk == nil || target == nil || target.IsDead || !b03L02CounterElementSkills[sk.OverviewID] {
		return 0, false
	}
	found := false
	for _, text := range t144ExactTexts(sk.OverviewID, sk.SkillLevel) {
		if reL03CounterElement.MatchString(text) {
			found = true
			break
		}
	}
	if !found {
		return 0, false
	}
	el, ok := h2CounterElement[target.Element]
	if !ok || el <= 0 {
		return 0, false
	}
	return el, true
}

// ---------- L02-02 本体追击 ----------

// b03L02ChaseBase 15005602 本体 S2：与觉醒 15005604 同句「同时有 5% 的概率使用
// 「躲不开的喵！」进行追击」，追击目标同为 15005603。
// HOOK：lifecycle_text_t114_turnb.go t114OnPostCastLocked switch 加本 ID；
// t114Chase56Locked 内改按 sk.OverviewID 解析概率（两技能文本同构，觉醒行为不变）。
const b03L02ChaseBase int32 = 15005602

// ---------- L02-03 延长减益 ----------
// 15005603 措辞为「延长目标所有减益状态 1 回合」，既有正则只认「附带的」。
// HOOK：hero_batch02_lane06_known.go 名单 + 正则（非捕获分组，不动捕获序号）。

// ---------- L02-04 觉醒驱散 ----------

var reB03L02KaxiDispel = regexp.MustCompile(`解除目标\s*([0-9]+)\s*个增益状态`)

// b03L02KaxiDispelLocked 15005604「解除目标 1 个增益状态」。
// 时点：伤害之后（与电击落子无关，增益/减益互不干扰）。
// HOOK：engine_skill.go 收尾域 b03L02PostCastLocked（b02L04Erica 同域）。
func (e *CombatEngine) b03L02KaxiDispelLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.OverviewID != b03L02KaxiS2Awake {
		return 0
	}
	n := int32(0)
	for _, text := range t12SkillTexts(sk.OverviewID, sk.SkillLevel) {
		if m := reB03L02KaxiDispel.FindStringSubmatch(stripSkillTextTags(text)); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 10 {
				n = int32(v)
				break
			}
		}
	}
	if n <= 0 {
		return 0
	}
	done := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if len(e.ExecuteDispelLocked(t, 1, int(n))) > 0 {
			done++
		}
	}
	return done
}

// ---------- L02-05 鹤之加护 ----------

var (
	reB03L02LostAtk = regexp.MustCompile(`每损失\s*([\d.]+)\s*%.*?的生命值.*?提升\s*([\d.]+)\s*%.*?的攻击力`)
	reB03L02LowSpd  = regexp.MustCompile(`生命值小于\s*([\d.]+)\s*%.*?提升\s*([\d.]+)\s*%.*?自身速度`)
)

// b03L02ChihayaRates 解析 15005702 精确级原文：每损失 1% 生命→提 atkRate% 攻击；
// 生命小于 hpBelow% → 额外提速 spdPct%。I18n L1..L6：0.6/0.63/0.69/0.75/0.81/0.9 + 60%（阈值恒 50%）。
func b03L02ChihayaRates(ovID, level int32) (atkRate, spdPct, hpBelow float64, ok bool) {
	if ovID != b03L02ChihayaS2 || level <= 0 {
		return 0, 0, 0, false
	}
	for _, text := range t12SkillTexts(ovID, level) {
		plain := stripSkillTextTags(text)
		ma := reB03L02LostAtk.FindStringSubmatch(plain)
		ms := reB03L02LowSpd.FindStringSubmatch(plain)
		if ma == nil || ms == nil {
			continue
		}
		a, err1 := strconv.ParseFloat(ma[2], 64)
		s, err2 := strconv.ParseFloat(ms[2], 64)
		h, err3 := strconv.ParseFloat(ms[1], 64)
		if err1 != nil || err2 != nil || err3 != nil || a <= 0 || a > 100 || s <= 0 || s > 1000 || h <= 0 || h >= 100 {
			continue
		}
		return a, s, h, true
	}
	return 0, 0, 0, false
}

// b03L02ChihayaHolder 取持有者身上的鹤之加护技能（读其等级）。
func b03L02ChihayaHolder(f *CombatFighter) *CombatSkill {
	return t12SkillByOverview(f, b03L02ChihayaS2)
}

// b03L02ChihayaAtkMult 鹤之加护攻击乘子（常驻被动，随实时血量）。
// HOOK：buff_query.go EffectiveAtk（t103 转换乘区同串联口径，各乘一次）。
func b03L02ChihayaAtkMult(f *CombatFighter) float64 {
	if f == nil || f.IsDead {
		return 1.0
	}
	sk := b03L02ChihayaHolder(f)
	if sk == nil {
		return 1.0
	}
	rate, _, _, ok := b03L02ChihayaRates(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 1.0
	}
	maxHP := float64(f.EffectiveMaxHP())
	if maxHP <= 0 {
		return 1.0
	}
	lostPct := (maxHP - float64(f.HP)) * 100.0 / maxHP
	if lostPct <= 0 {
		return 1.0
	}
	if lostPct > 100 {
		lostPct = 100
	}
	return 1.0 + lostPct*rate/100.0
}

// b03L02ChihayaSpdMult 鹤之加护速度乘子（生命严格小于阈值才生效）。
// HOOK：buff_query.go EffectiveSpd（t103 减益提速同串联口径）。
func b03L02ChihayaSpdMult(f *CombatFighter) float64 {
	if f == nil || f.IsDead {
		return 1.0
	}
	sk := b03L02ChihayaHolder(f)
	if sk == nil {
		return 1.0
	}
	_, spdPct, hpBelow, ok := b03L02ChihayaRates(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 1.0
	}
	maxHP := float64(f.EffectiveMaxHP())
	if maxHP <= 0 {
		return 1.0
	}
	if float64(f.HP)*100.0 >= maxHP*hpBelow {
		return 1.0
	}
	return 1.0 + spdPct/100.0
}

// ---------- L02-06 暴击伤害 ----------
// t114CastCritDmgBonusLocked 单 ID 门放行本组三技能（正则 reT114CritDmgUp 同构命中，逐级解析）。
// HOOK：lifecycle_text_t114_hitc.go 门条件。
var b03L02CastCritDmgIDs = map[int32]bool{
	b03L02HitoriS1:   true, // 15005801「本次攻击暴击伤害增加 20%」（I18n L1；逐级解析）
	b03L02HitoriS3:   true, // 15005803「本次攻击暴击伤害增加 50%」（L1-8 逐级 50，repair-round-2 补入）
	b03L02HitoriS3Aw: true, // 15005804「本次攻击暴击伤害增加 50%」（逐级解析）
}

// ---------- L02-07 暴击延长减益 ----------

var reB03L02CritProlong = regexp.MustCompile(`若触发暴击.{0,12}?使目标减益状态延长\s*([0-9]+)\s*回合`)

// b03L02ChihayaCritProlongLocked 15005802「若触发暴击则使目标减益状态延长 1 回合」。
// 只延长 bsType==2 且 Duration>0 的有限状态（与 b02L06 同口径：常驻/次数型不动）。
// HOOK：engine_skill.go t213 暴击减 CD 同域（本次真实暴击，额外行动不触发）。
func (e *CombatEngine) b03L02ChihayaCritProlongLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, crit bool) int {
	if e == nil || actor == nil || actor.IsDead || sk == nil || !crit {
		return 0
	}
	if sk.OverviewID != b03L02HitoriS2 {
		return 0
	}
	n := int32(0)
	for _, text := range t12SkillTexts(sk.OverviewID, sk.SkillLevel) {
		if m := reB03L02CritProlong.FindStringSubmatch(stripSkillTextTags(text)); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v > 0 && v <= 10 {
				n = int32(v)
				break
			}
		}
	}
	if n <= 0 {
		return 0
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0
	}
	extended := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		for _, b := range t.Buffs {
			if b == nil || b.Duration <= 0 || b.Uses > 0 {
				continue
			}
			st, ok := mgr.GetBuffState(b.StateID)
			if !ok || st == nil || st.Type != 2 {
				continue
			}
			b.Duration += n
			b.IsNew = true
			extended++
		}
	}
	return extended
}

// ---------- L02-08 一天刃暴击减 CD ----------

var reB03L02HitoriAllCD = regexp.MustCompile(`减少自身所有技能\s*([0-9]+)\s*回合冷却时间`)

// b03L02HitoriHasS2 持有者是否装配 15005802（读其等级；S1/S2/S3/觉醒任一施放暴击都触发）。
func b03L02HitoriHasS2(f *CombatFighter) *CombatSkill {
	return t12SkillByOverview(f, b03L02HitoriS2)
}

// b03L02HitoriUnitCDLocked 「一天刃」攻击暴击 → 自身全部技能 CD-N（字面单位域）。
// HOOK：crit_cd_t213.go applyCritCooldownReductionLocked 尾部（t221 同判定域/同去重/同下发口径）。
func (e *CombatEngine) b03L02HitoriUnitCDLocked(res *SkillExecutionResult, actor *CombatFighter, crit bool) {
	if e == nil || res == nil || actor == nil || actor.IsDead || !crit {
		return
	}
	holder := b03L02HitoriHasS2(actor)
	if holder == nil {
		return
	}
	n := int32(-1)
	for _, text := range t12SkillTexts(holder.OverviewID, holder.SkillLevel) {
		plain := stripSkillTextTags(text)
		for _, m := range reB03L02HitoriAllCD.FindAllStringSubmatch(plain, -1) {
			if v, err := strconv.Atoi(m[1]); err == nil && v > 0 {
				if n >= 0 && n != int32(v) {
					return // 歧义 fail-closed
				}
				n = int32(v)
			}
		}
	}
	if n <= 0 {
		return
	}
	changed := map[int32]bool{}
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

// ---------- L02-09 自耗生命 ----------

var reB03L02HPCost = regexp.MustCompile(`消耗自身当前\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*生命值`)

// b03L02ChihayaHPCostLocked 15005703/15005704「消耗自身当前 20% 生命值」。
// 按当前生命百分比直接扣减（20% 当前恒不致死，无死亡事件，不走伤害管线）；原文无载体数字时 fail-closed。
// HOOK：engine_skill.go 收尾域 b03L02PostCastLocked。
func (e *CombatEngine) b03L02ChihayaHPCostLocked(actor *CombatFighter, sk *CombatSkill) int32 {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return 0
	}
	if sk.OverviewID != b03L02ChihayaS3 && sk.OverviewID != b03L02ChihayaS3Aw {
		return 0
	}
	pct := -1.0
	for _, text := range t12SkillTexts(sk.OverviewID, sk.SkillLevel) {
		if m := reB03L02HPCost.FindStringSubmatch(stripSkillTextTags(text)); m != nil {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 && v < 100 {
				pct = v
				break
			}
		}
	}
	if pct < 0 {
		return 0
	}
	cost := int32(float64(actor.HP) * pct / 100.0)
	if cost <= 0 {
		return 0
	}
	hpBefore := actor.HP
	actor.HP -= cost
	if actor.HP < 1 {
		actor.HP = 1
	}
	damageTrace{
		Engine: e, Source: "hp_cost", Actor: actor, Target: actor, Skill: sk,
		HpBefore: hpBefore, HpAfter: actor.HP,
	}.emit()
	e.queueHPCostWireLocked(actor, hpBefore-actor.HP)
	log.Printf("[Combat] b03l02 自耗生命 actor=%s skill=%d lv=%d pct=%.1f cost=%d hp=%d",
		actor.Name, sk.OverviewID, sk.SkillLevel, pct, cost, actor.HP)
	return cost
}

// ---------- M-01/M-02/M-03 卡西电击 ----------

// b03L02ElectricItem 卡西电击 Desc2（50999802 → state 50000331，通用 spec 同源）。
const b03L02ElectricItem int32 = 50999802

// b03L02OwnsElectricSpec 通用电击落子让位：15005601/15005602 的电击由本组接管
// （M-01 持续修正 + M-02 条件追加 + M-03 数量接管），通用侧跳过。
// HOOK：active_buffs.go 落子循环 heroB04OwnsSpec 同行。
func b03L02OwnsElectricSpec(overviewID, itemShowID int32) bool {
	if itemShowID != b03L02ElectricItem {
		return false
	}
	return overviewID == b03L02KaxiS1 || overviewID == b03L02KaxiS2 || overviewID == b03L02KaxiS2Awake
}

// b03L02ElectricSpec 取该技能该级电击 spec（概率/持续/载体沿通用解析，M-01 在此按原文改持续）。
func b03L02ElectricSpec(overviewID, level int32) (ActiveBuffSpec, bool) {
	for _, sp := range ActiveBuffSpecsForSkill(overviewID, level) {
		if sp.ItemShowID == b03L02ElectricItem && sp.StateID > 0 {
			if d, ok := b03L02ElectricDur(overviewID, level); ok {
				sp.Duration = d
			}
			return sp, true
		}
	}
	return ActiveBuffSpec{}, false
}

var reB03L02ElectricDur = regexp.MustCompile(`[〈「]?\s*电击\s*[〉」]?状态\s*[，,]\s*持续\s*([0-9]+)\s*回合`)

// b03L02ElectricDur 电击持续回合（精确级原文；15005601/02/04 全级 2）。
func b03L02ElectricDur(overviewID, level int32) (int32, bool) {
	for _, text := range t12SkillTexts(overviewID, level) {
		if m := reB03L02ElectricDur.FindStringSubmatch(stripSkillTextTags(text)); m != nil {
			if v, err := strconv.Atoi(m[1]); err == nil && v >= 1 && v <= 20 {
				return int32(v), true
			}
		}
	}
	return 0, false
}

// b03L02HasElectric 目标是否持有生效中电击（载体 state，按 Duration>0 计，不认来源）。
func b03L02HasElectric(f *CombatFighter, stateID int32) bool {
	if f == nil || f.IsDead || stateID <= 0 {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration > 0 {
			return true
		}
	}
	return false
}

// b03L02ApplyElectricLocked 单发挂载（含 t68 固定抵抗 + debuffResisted 单一入口 + -2 表现；
// 来源快照走施法者当前攻击；免疫门由 applyBuffLocked 内建）。调用方负责目标域：
// 15005601（无豁免）由 PostCast 按 res.DeflectedUnits 前置剔除偏斜（t36 对齐）；
// 15005602/04 凭原文「无视命中状态」直落（含偏斜/未命中/必闪）。
func (e *CombatEngine) b03L02ApplyElectricLocked(actor, rc *CombatFighter, sp ActiveBuffSpec, label string) bool {
	if e == nil || actor == nil || rc == nil || rc.IsDead || sp.StateID <= 0 || sp.Duration <= 0 {
		return false
	}
	return e.applyStateWithResistGateLocked(actor, rc, sp.StateID, sp.Probability, sp.Duration, stateApplyOptions{
		ItemShowID:         sp.ItemShowID,
		Cause:              label + ":resist",
		Ordinal:            uint16(rc.Position),
		Label:              label,
		LegacyHostile:      true,
		QueueResistFloat:   true,
		IncludeAtkSnapshot: true,
	})
}

// b03L02TopUpElectricLocked 把目标身上电击实例补齐到 want 个（静默追加，不重发飘字）。t26 桥接旧实现已移除，转调共享原语。
// 口径为共享原语（instance_duration_shared_b03.go，05 REPORT S10.3 桥接体）。
// 原版「N 个」下发同 stateid 多条目；服务端 DOT 逐实例结算。补齐只补缺口，不无限叠；
// 次数型（Uses>0）不动；跨次上限未证不编（partial）。
func (e *CombatEngine) b03L02TopUpElectricLocked(t *CombatFighter, want int32, dur int32) int {
	if e == nil || t == nil || t.IsDead || want <= 0 {
		return 0
	}
	refreshed, cloned := e.ensureSameCastStateInstancesLocked(t, SameCastInstanceRequest{
		StateID: buffStateElectric, Want: int(want), Dur: dur, Reason: "b03l02:topup",
	})
	return refreshed + cloned
}

// b03L02KaxiS1ElectricLocked 15005601 两句：50% 电击 2 回合（真实 1 实例）；
// 若目标处于电击则额外 +1 实例（同持续，无二次掷骰，字面状态口径）。
// 先挂后判：首发落地后再检查「处于电击状态」（首发成功时恒成立，额外 +1 确定触发）；
// 首发掷骰未过/被抵抗时，仅当目标预存电击才追加。成功数由返回值载出（命中且干净目标=2）。
// 15005601 无「无视命中状态」豁免：偏斜目标由 PostCast 前置剔除（t36 对齐）。
// HOOK：engine_skill.go 收尾域 b03L02PostCastLocked。
func (e *CombatEngine) b03L02KaxiS1ElectricLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	if e == nil || actor == nil || actor.IsDead || sk == nil || sk.OverviewID != b03L02KaxiS1 {
		return 0
	}
	sp, ok := b03L02ElectricSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	sp.IsDebuff = true
	n := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if sp.Probability < 100 && !e.rollActiveBuffProbabilityLocked(t, sp.Probability, "b03l02:kaxiS1:prob", uint16(t.Position)) {
			// 首发未过：仍按字面检查预存电击。
			if b03L02HasElectric(t, sp.StateID) {
				before := b03L02CountState(t, sp.StateID)
				if e.b03L02ApplyElectricLocked(actor, t, sp, "b03l02:kaxiS1:extra") {
					if b03L02CountState(t, sp.StateID) == before {
						e.b03L02TopUpElectricLocked(t, int32(before)+1, sp.Duration)
					}
					n++
				}
			}
			continue
		}
		if e.b03L02ApplyElectricLocked(actor, t, sp, "b03l02:kaxiS1") {
			n++
		}
		if b03L02HasElectric(t, sp.StateID) {
			before := b03L02CountState(t, sp.StateID)
			if e.b03L02ApplyElectricLocked(actor, t, sp, "b03l02:kaxiS1:extra") {
				if b03L02CountState(t, sp.StateID) == before {
					e.b03L02TopUpElectricLocked(t, int32(before)+1, sp.Duration)
				}
				n++
			}
		}
	}
	return n
}

// b03L02CountRollFn 电击总数掷骰注入点（nil 时走 battle RNG 均匀 2/3/4；测试可注入）。
var b03L02CountRollFn func() int32

// b03L02KaxiS2ElectricLocked 15005602/15005604：「并无视命中状态对目标造成 2 至 4 个
// 〈电击〉状态，持续 2 回合」（L1-8 逐级同句，豁免为原文明示，优先级高于 t36 偏斜剔除；
// 抵抗/免疫门仍保留）。总数按原文掷骰（b03L02CountRollFn 可注入，均匀 2/3/4 为推断）；
// 首发走 t68 固定抵抗 + debuffResisted + 免疫全门（applyBuffLocked），成功后按总数补齐真实实例
// （b03L02TopUpElectricLocked，lane05 t14 同口径）；DOT 逐实例结算，条目数==总数。
// 返回值载出当次施加成功数。HOOK：engine_skill.go 收尾域 b03L02PostCastLocked。
func (e *CombatEngine) b03L02KaxiS2ElectricLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter) int {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return 0
	}
	if sk.OverviewID != b03L02KaxiS2 && sk.OverviewID != b03L02KaxiS2Awake {
		return 0
	}
	sp, ok := b03L02ElectricSpec(sk.OverviewID, sk.SkillLevel)
	if !ok {
		return 0
	}
	sp.IsDebuff = true
	var total int32
	if b03L02CountRollFn != nil {
		total = b03L02CountRollFn()
	} else {
		total = 2 + e.rollUniformIndexLocked(actor, 3, SkillFWRollAxisCount, "b03l02:kaxi-s2:count", "b03l02:kaxi-s2", 0)
	}
	if total < 2 || total > 4 {
		total = 2
	}
	n := 0
	for _, t := range targets {
		if t == nil || t.IsDead {
			continue
		}
		if !e.b03L02ApplyElectricLocked(actor, t, sp, "b03l02:kaxiS2") {
			continue
		}
		e.b03L02TopUpElectricLocked(t, total, sp.Duration)
		n += b03L02CountState(t, sp.StateID)
	}
	return n
}

// ---------- M-04 应急装置让位 ----------

// b03L02KillGatedSpec 击杀语境状态在施放管线让位（t47 击杀派发唯一负责）。
// HOOK：active_buffs.go 落子循环 heroB04OwnsSpec 同行。
func b03L02KillGatedSpec(overviewID, itemShowID int32) bool {
	if itemShowID != 50999502 {
		return false
	}
	return overviewID == b03L02ChihayaS3 || overviewID == b03L02ChihayaS3Aw
}

// ---------- M-01 持续修正 ----------

// b03L02AdjustSpecs 通用 specs 持续按原文改写（目前只有 15005601 电击 1→2）。
// HOOK：active_buffs.go b02L05AdjustSpecs 同行。
func b03L02AdjustSpecs(ovID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if ovID != b03L02KaxiS1 || len(specs) == 0 {
		return specs
	}
	d, ok := b03L02ElectricDur(ovID, level)
	if !ok {
		return specs
	}
	out := make([]ActiveBuffSpec, len(specs))
	copy(out, specs)
	for i := range out {
		if out[i].ItemShowID == b03L02ElectricItem {
			out[i].Duration = d
		}
	}
	return out
}

// ---------- 收尾统一派发 ----------

// b03L02PostCastLocked 本组收尾统一派发（伤害后时点；增益/减益互不干扰）。
// 目标域按原句精确优先级切分：
//   - 15005601 电击、15005604 驱散（均无豁免）：偏斜目标剔除（t36 对齐，res.DeflectedUnits 为准）；
//     未命中/必闪目标保留（S1 原文无命中门；电击仍过 t41 抵抗门）。
//   - 15005602/15005604 电击：原文「无视命中状态」明示豁免，优先级高于 t36，直落全目标
//     （含偏斜/未命中/必闪；抵抗/免疫门仍保留）。
//
// 自耗为施法者自身行为，不受目标偏斜影响。15005604 的驱散剔除偏斜系按 t36 同口径的工程推断（见 REPORT §5）。
// HOOK：engine_skill.go b02L04EricaS1DispelLocked 同行。
func (e *CombatEngine) b03L02PostCastLocked(actor *CombatFighter, sk *CombatSkill, targets []*CombatFighter, res *SkillExecutionResult) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	effTargets := targets
	if res != nil && len(res.DeflectedUnits) > 0 {
		effTargets = make([]*CombatFighter, 0, len(targets))
		for _, tgt := range targets {
			if tgt == nil {
				continue
			}
			deflected := false
			for _, d := range res.DeflectedUnits {
				if d.Side == tgt.Side && d.Pos == tgt.Position {
					deflected = true
					break
				}
			}
			if !deflected {
				effTargets = append(effTargets, tgt)
			}
		}
	}
	e.b03L02KaxiDispelLocked(actor, sk, effTargets)
	e.b03L02ChihayaHPCostLocked(actor, sk)
	e.b03L02KaxiS1ElectricLocked(actor, sk, effTargets)
	e.b03L02KaxiS2ElectricLocked(actor, sk, targets)
}

// b03L02CountState 统计单位身上指定 state 的生效条数。
// 合并注记（t9）：原定义在 skills_batch03_lane02_test.go（仅测试引用），go build ./...
// 不编译 _test.go 导致 unified 构建缺符号；内容逐字平移至此，行为零变化，lane02 源未动。
func b03L02CountState(f *CombatFighter, stateID int32) int {
	n := 0
	if f == nil {
		return 0
	}
	for _, b := range f.Buffs {
		if b != nil && b.StateID == stateID && b.Duration > 0 {
			n++
		}
	}
	return n
}
