package combat

import (
	"regexp"
	"strconv"

	"server/skilltext"
)

// B02-G01（t2）：10000001 云雀妮欧 / 10000003 重装兔梅尔 / 10000005 猫球糖糖 /
// 10000006 天鹅玛格特 / 10000007 狐狸零四 的真实战斗归属增量。
//
// 【原文依据（全部 I18n 未屏蔽原文 + 配表，逐条见各函数注释）】
//   - 梅尔 S1 15000301「若自身处于〈福音〉状态，则赋予自身 25% 攻击力的〈防护罩〉」：
//     通用管线把 Desc2 50999701 无条件落子 ⇒ 无福音也挂盾（超发）。本文件在运行时门按福音持有过滤。
//   - 梅尔 S3 族 15000303/15000304/15000311-15000314：
//     「对敌方攻击力最高的目标伤害提升 180%」＋「自身处于福音状态时，伤害提高至 1.2 倍」＋
//     304/311-314「受到攻击的目标少于 4 个时，每减少 1 名敌人，伤害提升 30%」。
//     伤害管线无此三乘区 ⇒ 本文件在 laterAmp 同乘区位补上（与 t227 同位，不进 TotalRate）。
//   - 梅尔 15000313/15000314「使用〈福音重击炮〉击败敌人后，使用〈爆裂赋能炮〉进行 1 次追加攻击」：
//     无击杀追击消费者 ⇒ 本文件在击杀后派发 302 同款合成追击（无节流：原文无节流句）。
//   - 梅尔 15000314 被动「自身使用追加攻击时若处于福音状态，则为除自身外攻击力最高的己方目标
//     赋予〈攻击力上升〉1 回合」：Desc2 50999001 在通用施放管线会被错挂自身 ⇒ 本文件在施放侧抑制，
//     只在追击执行后按原文收件人授予。
//   - 零四 S2 15000702「受到攻击的目标少于 4 个时，每减少 1 名敌人，伤害提高 30%」：同上乘区。
//   - 零四 S3 15000703/15000704「目标每损失 1% 生命值，伤害提高 0.3%」：t227 的 LaterLossAmp 只认
//     15007401/15007403（自身掉血型），本族是目标掉血型 ⇒ 本文件按目标现算。
//   - 零四 S1 15000701「35% 的概率〈烧伤〉2 回合」：载体 Desc2 无数字 ⇒ 通用解析 100%（超发）⇒
//     本文件静态门写回 35（六级恒定，I18n 逐级核对）。
//
// 【明确不做】
//   - 15000312/15000313/15000314 被动「福音时命中率 +30%」：全仓无命中掷骰系统（exclusive_weapon.go:18
//     同结论），无消费者可接 ⇒ 已证实无通道，不实现、不记未知。
//   - 15000105（序章用）、15000681-15000685（航点）、15000791-15000793（敌方版）：
//     非玩家归属（试用/敌方 admission），通用管线覆盖敌方消费，不在本组玩家增量内。
//   - 治疗量公式、护盾量无显式百分比处：沿既有 unknown 口径（机制照挂），不编造数值。

// b02GospelStateID 福音状态（buff_gospel_unchanging，influence 1014）。
// 15000302 追击载体 Desc2 50003220 指向它；t227GrantSelfBuffLocked 的显式授予
// 被无 Mods 缺口门误杀 ⇒ 在该单调用点放行（见 later_cond_t227.go）。
const b02GospelStateID int32 = 50003220

// b02GospelHeld 福音持有判定（influence 1014，control_dispel.go 同键）。
func b02GospelHeld(e *CombatEngine, f *CombatFighter) bool {
	if e == nil || f == nil {
		return false
	}
	_, ok := e.buffStateInfluenceLocked(f, func(inf int32) bool { return inf == buffStateInfluenceGospel })
	return ok
}

var (
	reB02SilviaTauntProb   = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的概率[^，,。]*?〈?挑衅〉?`)
	reB02SilviaAtkDownProb = regexp.MustCompile(`有\s*([0-9]+)\s*%\s*的概率[^，,。]*?〈?攻击力下降〉?`)
)

// b02StaticProbGate 静态概率门：
//   - 15000701 x 50999803（烧伤 35%，lv1..6 恒定，载体 Desc2 无数字）。
//   - 15001203 / 15001211..14（希尔维娅 S3/专武）：Desc2 顺序为 50999201(攻降),50999607(挑衅)，
//     与正文句序（挑衅在前、攻降在后）相反；按原文状态名逐条绑定精确概率，避免两项概率互换。
func b02StaticProbGate(overviewID, level int32, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if len(specs) == 0 {
		return specs
	}
	if overviewID == 15000701 {
		_ = level
		for i := range specs {
			if specs[i].ItemShowID == 50999803 {
				specs[i].Probability = 35
			}
		}
		return specs
	}
	switch overviewID {
	case 15001203, 15001211, 15001212, 15001213, 15001214:
		for _, text := range t12SkillTexts(overviewID, level) {
			mt := reB02SilviaTauntProb.FindStringSubmatch(text)
			ma := reB02SilviaAtkDownProb.FindStringSubmatch(text)
			if mt == nil || ma == nil {
				continue
			}
			pt, err1 := strconv.Atoi(mt[1])
			pa, err2 := strconv.Atoi(ma[1])
			if err1 != nil || err2 != nil || pt <= 0 || pt > 100 || pa <= 0 || pa > 100 {
				continue
			}
			for i := range specs {
				switch specs[i].ItemShowID {
				case itemShowTaunt:
					specs[i].Probability = int32(pt)
				case itemShowAtkDown:
					specs[i].Probability = int32(pa)
				}
			}
			break
		}
	}
	return specs
}

// b02RuntimeSpecGateLocked 施放运行时规格门（调用方持 e.mu）：
//   - 15000301 的防护罩（50999701）：无福音时整条丢弃（原文「若自身处于福音状态」）。
//   - 15000314 的攻击上升（50999001）：施放侧一律丢弃（它是追击被动子句，见 b02Meier314ChaseBuffLocked）。
func (e *CombatEngine) b02RuntimeSpecGateLocked(actor *CombatFighter, sk *CombatSkill, specs []ActiveBuffSpec) []ActiveBuffSpec {
	if sk == nil || len(specs) == 0 {
		return specs
	}
	switch sk.OverviewID {
	case 15000301:
		if b02GospelHeld(e, actor) {
			return specs
		}
		out := specs[:0]
		for _, sp := range specs {
			if sp.ItemShowID == 50999701 {
				continue
			}
			out = append(out, sp)
		}
		return out
	case 15000314:
		out := specs[:0]
		for _, sp := range specs {
			if sp.ItemShowID == 50999001 {
				continue
			}
			out = append(out, sp)
		}
		return out
	}
	return specs
}

// B02 乘区适用的技能名单。
var (
	// b02HighestAtkFoeSkills 敌方最高攻目标 +180%：303/304/311/312/313/314。
	b02HighestAtkFoeSkills = map[int32]bool{
		15000303: true, 15000304: true,
		15000311: true, 15000312: true, 15000313: true, 15000314: true,
	}
	// b02GospelAmpSkills 福音 1.2 倍：同上六个。
	b02GospelAmpSkills = map[int32]bool{
		15000303: true, 15000304: true,
		15000311: true, 15000312: true, 15000313: true, 15000314: true,
	}
	// b02FewerTargetsSkills 少于 4 目标每少 1 名 +30%：304/311/312/313/314 + 702（303 不含此句）。
	b02FewerTargetsSkills = map[int32]bool{
		15000304: true,
		15000311: true, 15000312: true, 15000313: true, 15000314: true,
		15000702: true,
	}
	// b02TargetLostHPSkills 目标每损失 1% 生命伤害 +0.3%：703/704。
	b02TargetLostHPSkills = map[int32]bool{
		15000703: true, 15000704: true,
	}
	// b02MeierKillChaseSkills 击杀派发爆裂赋能炮追击：313/314。
	b02MeierKillChaseSkills = map[int32]bool{
		15000313: true, 15000314: true,
	}
)

// b02TargetAmpLocked B02 逐目标伤害余项乘区（与 t227ActiveAmpLocked 同乘区位，恒 >= 1）。
// damageTargets 为本次施放的实际受击目标集（施放时快照口径）：fewer-targets 与最高攻都按该集合
// 现算，**不读逐目标结算中的实时 IsDead** —— 同一施放内先死的目标仍计入「受到攻击的目标」，
// 后算目标不因先死者抬乘区（顺序无关、确定性；否则同一次施放的目标顺序会改变倍率）。
func (e *CombatEngine) b02TargetAmpLocked(actor *CombatFighter, sk *CombatSkill, target *CombatFighter, damageTargets []*CombatFighter) float64 {
	amp := 1.0
	if actor == nil || sk == nil || target == nil || actor.IsDead {
		return amp
	}
	ov := sk.OverviewID
	if b02HighestAtkFoeSkills[ov] && len(damageTargets) > 0 {
		maxAtk := int32(0)
		for _, f := range damageTargets {
			if f == nil {
				continue
			}
			if a := f.EffectiveAtk(); a > maxAtk {
				maxAtk = a
			}
		}
		if maxAtk > 0 && target.EffectiveAtk() >= maxAtk {
			amp *= 2.8
		}
	}
	if b02GospelAmpSkills[ov] && b02GospelHeld(e, actor) {
		amp *= 1.2
	}
	if b02FewerTargetsSkills[ov] {
		n := 0
		for _, f := range damageTargets {
			if f != nil {
				n++
			}
		}
		if n > 0 && n < 4 {
			amp *= 1.0 + 0.3*float64(4-n)
		}
	}
	if b02TargetLostHPSkills[ov] && target.MaxHP > 0 && target.HP < target.MaxHP {
		lostPct := int64(target.MaxHP-target.HP) * 100 / int64(target.MaxHP)
		if lostPct > 0 {
			amp *= 1.0 + 0.003*float64(lostPct)
		}
	}
	return amp
}

// b02MeierKillChaseLocked 313/314 击杀派发爆裂赋能炮追击（调用方持 e.mu，!isExtraAction 域）。
// 倍率/推条/福音走 302 同款载体（LaterNamedExtraFor + t227ExtraRate + t227CarrierSpecs 恒 2 回合节流外）：
// 击杀追击原文无节流句 ⇒ 不复用 302 的 2 回合节流，只复用数值载体。
func (e *CombatEngine) b02MeierKillChaseLocked(actor *CombatFighter, sk *CombatSkill, directKills int, postAction *float32) {
	if e == nil || actor == nil || sk == nil || actor.IsDead || directKills <= 0 {
		return
	}
	if !b02MeierKillChaseSkills[sk.OverviewID] {
		return
	}
	if len(e.t47LivingFoesLocked(actor)) == 0 {
		return
	}
	lv := sk.SkillLevel
	if ph := t12SkillByOverview(actor, 15000302); ph != nil && ph.SkillLevel > 0 {
		lv = ph.SkillLevel
	}
	rate, ok := t227ExtraRate(15000302, lv)
	if !ok {
		return
	}
	syn := t227SynSkill(15000302, lv, rate, true, false)
	if syn == nil {
		return
	}
	e.t227RunNamedExtraLocked(actor, syn, 0, "b02-meier-killchase")
	// HERO-P1-01: 15000313/14 击杀追击「爆裂赋能炮」同样执行 15000302 全队推条与自挂〈福音〉，
	// 确保追击后若战前未持福音也能正常触发 15000314 最高攻友方加攻。
	if sp, okSp := skilltext.LaterNamedExtraFor(15000302, lv); okSp && sp.PushAllies > 0 {
		e.t227PushAlliesLocked(actor, actor, sp.PushAllies, postAction)
	}
	e.t227GrantSelfBuffLocked(actor, t227CarrierSpecs(15000302, lv), "b02:15000302")
	e.b02Meier314ChaseBuffLocked(actor)
}

// b02Meier314ChaseBuffLocked 314 被动：自身追击执行后，若处于福音，为除自身外攻击力最高的
// 己方目标赋予攻击上升（40102124）1 回合。调用方持 e.mu。
func (e *CombatEngine) b02Meier314ChaseBuffLocked(holder *CombatFighter) {
	if e == nil || holder == nil || holder.IsDead {
		return
	}
	if t12SkillByOverview(holder, 15000314) == nil {
		return
	}
	if !b02GospelHeld(e, holder) {
		return
	}
	var best *CombatFighter
	for _, f := range skillFullSortedFightersLocked(e.teamForSideLocked(holder.Side)) {
		if f == nil || f.IsDead || f == holder {
			continue
		}
		if best == nil || f.EffectiveAtk() > best.EffectiveAtk() {
			best = f
		}
	}
	if best == nil {
		return
	}
	// 调用方已持 e.mu：必须用 Locked 变体（ApplyBuff 会重入加锁导致死锁）。
	if spec := BuffSpecFromConfig(40102124, 1); spec != nil {
		spec.Label = "b02:15000314"
		spec.SourceSide = holder.Side
		spec.SourcePos = holder.Position
		e.applyBuffLocked(best.Side, best.Position, spec)
	}
}
