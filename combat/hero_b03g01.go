package combat

// hero_b03g01：B03-G01（lane01，t2）五位战姬的真实缺口实现。
//
// 归属（CONTRACTS B03-G01；Skilloverview 全分片存在性已核）：
//   10000002 猎犬蕾拉：15000201/15000202/15000203；觉醒 15000204（S3）；
//     专武 1002：15000204→15000211→15000212→15000213→15000214；
//     15000205 自锐性航弹（额外追击弹药，非槽位技能）；rankAg=0。
//   10000015 巧织夜雀纱卡布拉：15001501/15001502/15001503；觉醒 15001504（S2）；
//     专武 1015：15001504→15001511→15001512→15001513→15001514；
//     15001505-07 航点敌方版非归属；rankAg=0。
//   10000033 幽蓝海蛸梅瑞狄斯：15003301/15003302（被动）/15003303；觉醒 15003304（S3）；无专武。
//   10000050 特异者芙克希：15005001/15005002/15005003；觉醒 15005004（S3）；
//     15005081-85 周回敌方版非归属；无专武。
//   10000051 刀狩行光：15005101/15005102/15005103；觉醒 15005104（S2）；无专武。
//
// 已有通用消费直接覆盖（本文件不重复实现，测试族锁定）：
//   伤害倍率 RateTable+文案；debuff/增益概率持续 ActiveBuffSpecsForSkill（含 batch6/7/8 门）；
//   贯穿 t115（15000203/04/11-14 文案解析）；核心破坏 t114 名单；
//   共感领域 t35（15005103）；卡布拉 S2 阵亡复合 t226（本文件仅扩 ID 族）；
//   卡布拉 S2 能量攻击刷新 t299（本文件仅扩 ID 族）；觉醒开战盾 t275 通用；
//   S3 击杀重置 t47 通用正则；自身速度缩放 stat_scale 通用（15005101）；隐匿 t261。
// 本文件只补通用链没有的真实缺口（见各节 HOOK 注释，接线点见文末）。
// 纪律：数值取自 I18n 精确级原文逐级解析，判不出来 fail-closed（返回零值/1.0），不代填。

import (
	"regexp"
	"strconv"
	"strings"

	"server/config"
	"server/skilltext"
)

// ---------- B03-G01 ID 族 ----------

var b03LeilaS1 = map[int32]bool{15000201: true}

var b03LeilaS2 = map[int32]bool{15000202: true}

var b03LeilaAmmo = int32(15000205) // 自锐性航弹（额外追击/援助/反击弹药）

var b03KabulaS2Family = map[int32]bool{
	15001502: true, 15001504: true,
	15001511: true, 15001512: true, 15001513: true, 15001514: true,
}

// b03KabulaS2Owned 卡布拉 S2 族持有者判定（t226/t299 族扩展用；觉醒/专武版与基座同槽位至多其一）。
func b03KabulaS2Owned(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && b03KabulaS2Family[sk.OverviewID] && sk.SkillLevel > 0 {
			return true
		}
	}
	return false
}

var b03KabulaS3 = map[int32]bool{15001503: true}

var b03MeiS1 = map[int32]bool{15003301: true}
var b03MeiS2 = map[int32]bool{15003302: true}
var b03MeiS3 = map[int32]bool{15003303: true, 15003304: true}

var b03FuxiS1 = map[int32]bool{15005001: true}

var b03XingguangS3 = map[int32]bool{15005103: true}

// b03Desc 取技能某级 I18n 原文；取不到返回空串（调用方 fail-closed）。
func b03Desc(ovID, level int32) string {
	if level <= 0 {
		level = 1
	}
	if text, ok := skilltext.DescFor(ovID, level); ok {
		return text
	}
	return ""
}

func b03Plain(ovID, level int32) string {
	return stripSkillTextTags(b03Desc(ovID, level))
}

func b03ParseFloat(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

// ---------- 蕾拉 S1：自身行动回合使用闪枪时概率自锐性航弹追加 ----------
//
// 原文（15000201 lv1）：「…在自身行动回合使用「闪枪」时，有 35% 概率使用
// 「自锐性航弹」进行追加攻击。」
// 闪枪 = S1 自身（自指）；自锐性航弹 = 15000205（15000205 note=猎犬蕾拉_3技能额外追击）。
// HOOK：engine_skill.go 施放收尾 !isExtraAction 域（见 b03OnPostCastLocked）。

var b03LeilaChaseRe = regexp.MustCompile(`有\s*([0-9]+(?:\.[0-9]+)?)\s*%\s*概率使用\s*「自锐性航弹」`)

func b03LeilaS1ChaseProb(ovID, level int32) float64 {
	if !b03LeilaS1[ovID] {
		return 0
	}
	m := b03LeilaChaseRe.FindStringSubmatch(b03Plain(ovID, level))
	if m == nil {
		return 0
	}
	p, ok := b03ParseFloat(m[1])
	if !ok || p > 100 {
		return 0
	}
	return p
}

// b03LeilaChaseAmmoSlot 取持有者当前弹药槽位（15000205 已手工装槽时优先沿用）。
func b03LeilaChaseAmmoSlot(f *CombatFighter) (int32, *CombatSkill) {
	if f == nil {
		return 0, nil
	}
	for _, slot := range skillFWLiveFighterSlots(f) {
		sk := f.Skills[slot]
		if sk != nil && sk.OverviewID == b03LeilaAmmo {
			return slot, sk
		}
	}
	return 0, nil
}

// b03LeilaResolveChaseAmmoLocked 解析猎犬蕾拉「自锐性航弹」(15000205) 追击弹药：
//  1. 优先沿用已在槽内的 15000205（兼容手工装槽单测）；
//  2. 若未装槽（正式 ArmorgirlData.skillInfo 仅含 15000201/02/03），检查持有者是否拥有
//     蕾拉 S2(15000202) 或 S1(15000201)，按配置动态构造只读 *CombatSkill 并通过 t35ExtraReq.skill
//     覆盖通道施放，不污染 f.Skills 与 SkillListPb，且不消耗 S2 冷却。
func b03LeilaResolveChaseAmmoLocked(f *CombatFighter) (slot int32, ammo *CombatSkill, override bool) {
	if f == nil {
		return 0, nil, false
	}
	if s, a := b03LeilaChaseAmmoSlot(f); s != 0 && a != nil {
		return s, a, false
	}
	var lv int32
	for _, s := range skillFWLiveFighterSlots(f) {
		sk := f.Skills[s]
		if sk == nil {
			continue
		}
		if b03LeilaS2[sk.OverviewID] {
			lv = sk.SkillLevel
			break
		}
		if b03LeilaS1[sk.OverviewID] && lv == 0 {
			lv = sk.SkillLevel
		}
	}
	if lv <= 0 {
		hasLeila := false
		for _, s := range skillFWLiveFighterSlots(f) {
			sk := f.Skills[s]
			if sk != nil && (b03LeilaS1[sk.OverviewID] || b03LeilaS2[sk.OverviewID]) {
				hasLeila = true
				break
			}
		}
		if !hasLeila {
			return 0, nil, false
		}
		lv = 1
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, nil, false
	}
	if ov, ok := mgr.GetSkillOverview(b03LeilaAmmo); ok && ov != nil && ov.MaxLevel > 0 && lv > ov.MaxLevel {
		lv = ov.MaxLevel
	}
	resolved := mgr.ResolveSkill(b03LeilaAmmo, lv)
	if resolved == nil {
		return 0, nil, false
	}
	built := skillFromResolved(resolved)
	if built == nil {
		return 0, nil, false
	}
	built.Cooldown = 0
	built.CurrentCD = 0
	return 2, built, true
}

func (e *CombatEngine) b03LeilaS1ChaseLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead || sk == nil {
		return
	}
	if !b03LeilaS1[sk.OverviewID] {
		return
	}
	// 自身行动回合：施法者必须是当前行动者（额外行动不篡夺 CurrentActor）。
	if e.CurrentActor != actor {
		return
	}
	prob := b03LeilaS1ChaseProb(sk.OverviewID, sk.SkillLevel)
	if prob <= 0 {
		return
	}
	if !e.rollT52PercentLocked(actor, int32(prob+0.5), "b03:leila:s1:chase", uint16(actor.Position)) {
		return
	}
	slot, ammo, override := b03LeilaResolveChaseAmmoLocked(actor)
	if slot == 0 || ammo == nil {
		return
	}
	target := e.t35FirstLivingEnemyLocked(actor)
	if target == nil {
		return
	}
	var ovSkill *CombatSkill
	if override {
		ovSkill = ammo
	}
	e.t35RunExtraLocked(t35ExtraReq{actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, skill: ovSkill, targetPos: target.Position,
		key: t35EventKey("b03-leila-chase", actor.ID, target.ID)})
}

// ---------- 蕾拉 S2：目标防御转伤害 ----------
//
// 原文（15000202 lv1）：「目标每 200 防御力，使本次攻击伤害提高 8%，
// 目标高于 1000 防御力后的每 200 防御力获得伤害提高量翻倍。」
// 乘区 = 1 + 8% ×（min(steps,5) + 2 × max(steps-5,0)），steps = floor(目标防御/200)。
// HOOK：engine_skill.go laterAmp 链（见 b03TargetAmpLocked）。

var (
	reB03LeilaDefStep = regexp.MustCompile(`目标每\s*([0-9]+(?:\.[0-9]+)?)\s*防御力\s*[，,]\s*使本次攻击伤害提高\s*([0-9]+(?:\.[0-9]+)?)\s*%`)
	reB03LeilaDefCap  = regexp.MustCompile(`高于\s*([0-9]+(?:\.[0-9]+)?)\s*防御力后的每\s*([0-9]+(?:\.[0-9]+)?)\s*防御力获得伤害提高量翻倍`)
)

func b03LeilaS2DefAmp(sk *CombatSkill, target *CombatFighter) float64 {
	if sk == nil || target == nil || !b03LeilaS2[sk.OverviewID] {
		return 1.0
	}
	plain := b03Plain(sk.OverviewID, sk.SkillLevel)
	m := reB03LeilaDefStep.FindStringSubmatch(plain)
	if m == nil {
		return 1.0
	}
	stepDef, ok1 := b03ParseFloat(m[1])
	upPct, ok2 := b03ParseFloat(m[2])
	if !ok1 || !ok2 || stepDef <= 0 {
		return 1.0
	}
	def := float64(target.EffectiveDef())
	if def <= 0 {
		return 1.0
	}
	steps := int(def / stepDef)
	if steps <= 0 {
		return 1.0
	}
	plainSteps := steps
	capSteps := 1 << 30
	if c := reB03LeilaDefCap.FindStringSubmatch(plain); c != nil {
		if capDef, ok := b03ParseFloat(c[1]); ok && capDef > 0 {
			capSteps = int(capDef / stepDef)
		}
	}
	if plainSteps > capSteps {
		plainSteps = capSteps
	}
	doubleSteps := steps - plainSteps
	if doubleSteps < 0 {
		doubleSteps = 0
	}
	return 1.0 + upPct/100.0*float64(plainSteps+2*doubleSteps)
}

// ---------- 蕾拉 S2：援助攻击与反击（自锐性航弹本体） ----------
//
// 原文（15000202）：「自身将会使用「自锐性航弹」进行援助攻击和反击。」
// 与 t35 裂隙箭雨族同构（engine_skill.go:1383/1392 同域同点），弹药 15000205。
// HOOK：engine_skill.go:1383 反击域 + :1392 援助域。

func b03LeilaAssistSlot(f *CombatFighter) (int32, *CombatSkill, bool) {
	if f == nil || f.IsDead {
		return 0, nil, false
	}
	for _, slot := range skillFWLiveFighterSlots(f) {
		sk := f.Skills[slot]
		if sk != nil && b03LeilaS2[sk.OverviewID] {
			ammoSlot, ammo, override := b03LeilaResolveChaseAmmoLocked(f)
			if ammoSlot == 0 || ammo == nil {
				return 0, nil, false
			}
			if override {
				return ammoSlot, ammo, true
			}
			return ammoSlot, nil, true
		}
	}
	return 0, nil, false
}

func (e *CombatEngine) b03LeilaCounterLocked(victim, attacker *CombatFighter) bool {
	if e == nil || victim == nil || victim.IsDead || attacker == nil || attacker.IsDead || attacker.Side == victim.Side {
		return false
	}
	slot, ovSkill, ok := b03LeilaAssistSlot(victim)
	if !ok {
		return false
	}
	return e.t35RunExtraLocked(t35ExtraReq{actor: victim.ID, actorRef: t35ActorRefForEngineLocked(e, victim), actorRefRequired: true, slot: slot, skill: ovSkill, targetPos: attacker.Position,
		key: t35EventKey("b03-leila-counter", victim.ID, attacker.ID), stageparam: 3, counter: true})
}

func (e *CombatEngine) b03LeilaAssistLocked(helper, enemy *CombatFighter) bool {
	if e == nil || helper == nil || helper.IsDead || enemy == nil || enemy.IsDead || enemy.Side == helper.Side {
		return false
	}
	slot, ovSkill, ok := b03LeilaAssistSlot(helper)
	if !ok {
		return false
	}
	return e.t35RunExtraLocked(t35ExtraReq{actor: helper.ID, actorRef: t35ActorRefForEngineLocked(e, helper), actorRefRequired: true, slot: slot, skill: ovSkill, targetPos: enemy.Position,
		key: t35EventKey("b03-leila-assist", helper.ID, enemy.ID)})
}

// ---------- 蕾拉 S2：己方任意目标行动 3 回合后下一次行动后追加 ----------
//
// 原文（15000202）：「同时己方任意目标行动 3 回合后，下一次己方任意目标行动后，
// 使用「自锐性航弹」进行 1 次追加攻击。」
// 实现：S2 施放时在持有者身上 armed=3 计数；己方任意目标常规施放收尾时计数递减；
// 计数到 0 后的下一次己方行动收尾触发追加并清 armed。额外行动不计数不触发。
// HOOK：b03OnPostCastLocked（!isExtraAction 域）。

// b03LeilaHasS2 持有者判定（零值 Pending=0 的非持有者首动即归位 -1，不误触发）。
func b03LeilaHasS2(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, sk := range f.Skills {
		if sk != nil && b03LeilaS2[sk.OverviewID] {
			return true
		}
	}
	return false
}

func (e *CombatEngine) b03LeilaS2ArmLocked(actor *CombatFighter, sk *CombatSkill) {
	if actor == nil || sk == nil || !b03LeilaS2[sk.OverviewID] {
		return
	}
	actor.B03LeilaS2Pending = 3
	actor.B03LeilaS2Armed = true
}

func (e *CombatEngine) b03LeilaS2TickLocked(actor *CombatFighter, sk *CombatSkill) {
	if e == nil || actor == nil || actor.IsDead {
		return
	}
	// 本次是 S2 施放：armed（不计入本次）。
	if sk != nil && b03LeilaS2[sk.OverviewID] {
		e.b03LeilaS2ArmLocked(actor, sk)
		return
	}
	// 己方（含自身）其它常规施放：各 armed 持有者按站位升序递减；到 0 的下一次触发。
	for _, pool := range []map[int32]*CombatFighter{e.Players, e.Enemies} {
		for _, pos := range combatPositions() {
			f := pool[pos]
			if f == nil || f.IsDead || f.Side != actor.Side {
				continue
			}
			if !b03LeilaHasS2(f) {
				f.B03LeilaS2Pending = -1
				f.B03LeilaS2Armed = false
				continue
			}
			if !f.B03LeilaS2Armed || f.B03LeilaS2Pending < 0 {
				continue
			}
			if f.B03LeilaS2Pending > 0 {
				f.B03LeilaS2Pending--
				continue
			}
			// Pending == 0：下一次己方行动后追加并清零。
			f.B03LeilaS2Pending = -1
			f.B03LeilaS2Armed = false
			slot, ammo, override := b03LeilaResolveChaseAmmoLocked(f)
			if slot == 0 || ammo == nil {
				continue
			}
			target := e.t35FirstLivingEnemyLocked(f)
			if target == nil {
				continue
			}
			var ovSkill *CombatSkill
			if override {
				ovSkill = ammo
			}
			e.t35RunExtraLocked(t35ExtraReq{actor: f.ID, actorRef: t35ActorRefForEngineLocked(e, f), actorRefRequired: true, slot: slot, skill: ovSkill, targetPos: target.Position,
				key: t35EventKey("b03-leila-3act", f.ID, target.ID)})
		}
	}
}

// ---------- 卡布拉 EW10/20/30 S2（15001512/15001513/15001514） ----------
//
// 原文（I18n EW_skillChange_15001512 / 15001514）：
//   - 15001512/13/14: 自身攻击后若能量大于等于 40 点，推进自身行动条 10%。
//   - 15001514: 自身攻击后若能量大于等于 60 点，赋予自身〈暴击伤害上升〉(50015272) 与〈贯穿模块〉(50015273)
//     持续 2 回合，该效果每 3 回合只能触发一次。

const (
	b03StampKabulaEW30       int32 = 102
	b03KabulaEW30CritDmgID   int32 = 50015272
	b03KabulaEW30PierceModID int32 = 50015273
)

func init() {
	RegisterSkillFullModifierPartition("PART01", map[int32]SkillFullModifierRule{
		15001512: b03KabulaS2EWRule(false),
		15001513: b03KabulaS2EWRule(false),
		15001514: b03KabulaS2EWRule(true),
	})
}

func b03KabulaS2EWRule(withEW30Buff bool) SkillFullModifierRule {
	return SkillFullModifierRule{
		HolderPostCastPreSnapshot: func(e *CombatEngine, actor *CombatFighter, castSk, passiveSk *CombatSkill, _ []*CombatFighter, _ int, isExtraAction bool, _ *SkillExecutionResult) {
			if e == nil || e.passivesDisabled || actor == nil || actor.IsDead || castSk == nil || passiveSk == nil || passiveSk.SkillLevel <= 0 {
				return
			}
			if castSk.IsPassive || castSk.Heals || castSk.BoxType != 1 {
				return
			}
			if actor.CP >= 40 {
				part02AddPostActionSelfGaugeLocked(e, actor, 100, isExtraAction)
			}
			if !withEW30Buff || actor.CP < 60 {
				return
			}
			if !t114StampOK(actor, b03StampKabulaEW30, 3, e.Round) {
				return
			}
			applied := false
			for _, stateID := range []int32{b03KabulaEW30CritDmgID, b03KabulaEW30PierceModID} {
				spec := BuffSpecFromConfig(stateID, 2)
				if spec == nil {
					continue
				}
				spec.SourceSide = actor.Side
				spec.SourcePos = actor.Position
				spec.Label = "b03:15001514:ew30"
				if e.applyBuffLocked(actor.Side, actor.Position, spec) {
					applied = true
				}
			}
			if applied {
				t114StampSet(actor, b03StampKabulaEW30, e.Round)
			}
		},
	}
}
