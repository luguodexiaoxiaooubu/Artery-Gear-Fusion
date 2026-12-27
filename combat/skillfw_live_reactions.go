package combat

import (
	"fmt"
	"log"
	"math"
)

// SkillFW live 6017 施法的「被动观察者/反应」阶段（t4）。
// 内容包括：
//   - 每次命中的受击侧观察者族（t52/t16/t60 反击与援助/t12/t216/t239/t280/t50 暴击事件…），
//     它们必须在同一次命中之后立即派发，因此由 Hit 阶段按目标调用本文件的唯一实现；
//   - 施放域反应族（t125 具名追击、t182/t50/t47/t12/t35/t114/b02/b03 族、追加回合、
//     推条与冷却改写），它们依赖「本次施放已发生的击杀/暴击/偏斜」事实，排在收尾之前。
// 这些族全部沿用既有已证 primitive，没有任何一个函数是旧整请求执行器的转载。

// skillFWHitObserverFacts 是一次命中的真实事实（不重掷骰、不重算数值）。
type skillFWHitObserverFacts struct {
	Actor                     *CombatFighter
	Target                    *CombatFighter
	Skill                     *CombatSkill
	Res                       *SkillExecutionResult
	CastCrit                  *t50CastCrit
	HPBefore                  int32
	DmgType                   int32
	Damage                    int32
	DesignTargetAmount        int32
	ConditionalCounterAllowed *bool
	SupportSkill              bool
	HealSkill                 bool
	Landed                    bool
	Dodged                    bool
	Deflected                 bool
	Pierced                   bool
}

// t296AllowCounterLocked 把本命中反击 guard 的 exact 判据抽成一个可复用的 boolean。
// 同一 incoming 一次计算，供旧 :64 guard 与 :103 t296 生产入口共用：
//
//	(!t67SkillNoCounterForActor(actor,sk) || !heroBatch06NoCounterHoldsLocked(actor,sk)) &&
//	!noCounterB02 && !e.executingCounter
//
// 全是既有 primitive，无新 engine 可变 flag、不改概率/倍率/CD。
func (e *CombatEngine) t296AllowCounterLocked(actor *CombatFighter, sk *CombatSkill) bool {
	if e == nil || e.executingCounter {
		return false
	}
	noCounterB02 := sk != nil && b02ShuraS3NoCounter(sk.OverviewID)
	return (!t67SkillNoCounterForActor(actor, sk) || !heroBatch06NoCounterHoldsLocked(actor, sk)) && !noCounterB02 && !e.skillFullCannotBeCounterLocked(actor, sk)
}

// HelpData 100701 grants one normal assist opportunity per basic attack.
func (ctx *skillFWLiveCastContext) canAttemptOrdinaryAssist(f skillFWHitObserverFacts) bool {
	if ctx == nil || ctx.ordinaryAssistAttempted || ctx.nested || ctx.isExtraAction || f.Dodged || f.SupportSkill || f.HealSkill {
		return false
	}
	a, target, sk := f.Actor, f.Target, f.Skill
	if a == nil || target == nil || a.IsDead || target.IsDead || a.Side == target.Side || sk == nil || sk.IsPassive {
		return false
	}
	if sk.SkillPos != 0 {
		return sk.SkillPos == 1
	}
	basic := a.Skills[1]
	return basic != nil && !basic.IsPassive && basic.SkillPos <= 1 && (sk == basic || (sk.OverviewID > 0 && sk.OverviewID == basic.OverviewID))
}

// skillFWHitObserversLocked 是每次命中的受击侧观察者唯一入口。
func (e *CombatEngine) skillFWHitObserversLocked(ctx *skillFWLiveCastContext, f skillFWHitObserverFacts) {
	actor, target, sk, res := f.Actor, f.Target, f.Skill, f.Res
	e.emitHitReactionLocked(f)
	hpBefore, landedDamage, dmgType := f.HPBefore, f.Landed, f.DmgType
	dodged, deflected, dmg, castCrit := f.Dodged, f.Deflected, f.Damage, f.CastCrit
	// 15000194→191→192：191 反击子施放真实命中后，按原句「目标有减益时追加
	// 云雀追刃(192) 且仅造成伤害」入队；helper 自检 e.executingCounter/191 身份。
	e.skillAllPart04NeoAfter191HitLocked(actor, target, sk, landedDamage)
	e.t52PostHitWithCastLocked(actor, target, f.SupportSkill, f.HealSkill, hpBefore, res)
	// t16 H9：15007785「受到攻击后生命值低于最大生命值的40%时，立刻发动「破晓形态」，
	// 本次战斗一次」——受击结算后判定，真实执行成功才消耗这一次。
	e.t16DawnFormOnDamagedLocked(target)
	// b06 / B-P1-04：15004601 与变体 15004605 的「本次攻击不会被反击」原文均带条件前缀「处于修罗模式时」，
	// t67 的通用文本门只看句子不看条件（会把非模式施放也判成免反击），此处由 t296AllowCounterLocked
	// 经 heroBatch06NoCounterHoldsLocked（覆盖 15004601/15004605）统一收紧。
	// HOOK_B02（组02 t14）：修罗 S3 本次攻击不会被反击（括号收紧，原两项语义不变）。
	allowCounter := e.t296AllowCounterLocked(actor, sk)
	if f.ConditionalCounterAllowed != nil {
		allowCounter = *f.ConditionalCounterAllowed
	}
	if allowCounter {
		// HERO-P0-02: SP 蕾拉反击（裂隙箭雨）改为在 t60QueueCounterForHitLocked 内经真实反击率掷骰
		// 与受控校验后唯一派发，不再在此处绕过反击率无条件必发。
		e.t60QueueCounterForHitLocked(target, actor, landedDamage && dmgType == DmgTypeCrit)
		// t35/D3：t296 正则匹配不到的三族「原文概率反击」（counter_text_t35.go）。
		// 必须与其它反击通道同域同点：既继承 t67SkillNoCounter（「本次攻击不会被反击」），
		// 也保证反击段（Stageparam=3）排在 ADDITION（=4）之前。
		e.t35OnAttackedCounterLocked(target, actor)
		// 15000194 L1：攻击者带 5107 挑衅时，持有者以真实 191 具名反击（guard 内继承
		// t67/noCounter；191 执行期 !e.executingCounter 关闭本域 ⇒ 防反击互链）。
		e.skillAllPart04OnNeoAttackedLocked(target, actor)
		// 猎犬蕾拉 S2（15000202 -> 15000205）与 SP 蕾拉 HERO-P0-02 同构：迁入 t60QueueCounterForHitLocked /
		// t60QueueAdditionLocked 经真实反击率/援护率掷骰与受控/封被动校验后唯一派发，杜绝无条件必反与全队必援。
	}
	// t35：受击不是「援助攻击」。旧实现把被击中的受害者 target 当成援助者传给
	// applyLifestealAdditionLocked(target, actor)，导致 SP 蕾拉一次受击同时打出
	// COUNTER(3) + ADDITION(4) 两段 S2 真实追击（原文只有「反击」一次）。
	// 真正的援助在 t60QueueAdditionLocked 真正选中队友援助者后再以该队友本体结算。
	// b02-lane03 组03：15002501 原文「不会触发援助攻击」，此前两条抑制通道都不含它，
	// 导致该技能会触发援助攻击（与原文相反）。判据按原文逐级取证，同条件位。
	if ctx.canAttemptOrdinaryAssist(f) && !e.executingCounter && !e.executingAssist &&
		!e.t125SuppressAssist && !H05SPClariceSuppressAssist(sk) && !l03SuppressAssist(sk) {
		ctx.ordinaryAssistAttempted = true
		e.t60QueueAdditionLocked(actor, target)
	}
	// t12：受击类被动族（E 行动条推进 / D 概率反击+追击+减冷）。
	// 时点与 t60 反击、t60 协战完全相同（本次段真实命中之后），
	// 只在 landedDamage 且目标存活且异阵营时生效（判据在族实现内部）。
	e.t12OnHitTriggersWithPolicyLocked(target, actor, landedDamage, allowCounter)
	// t225：受击计数子句（通用 N 次/层；unknown 子句内部跳过，不写标记；Phase1B P1-5 必闪不计受击）。
	if !dodged {
		e.t225OnHitCountLocked(target, actor, sk, int(f.DesignTargetAmount))
	}
	// t216 L-ATTACKED：全体己方推条 / 自身推条 / 攻击者无增益时攻击力下降。
	// 同一时点（真实命中、目标存活、异阵营），谓词在实现内部。
	e.t216AttackedLocked(target, actor, landedDamage)
	// B03-G05（t21）：15007711-14「受到攻击时〈过载充能++〉→〈过载充能+〉→〈过载充能〉→
	// 清除，每次降级推进自身 10% 行动条」。只在真实受击落地（伤害>0）时触发。
	if landedDamage {
		e.b03W05OverloadOnAttackedLocked(target)
	}
	// t296：剩余 L-ATTACKED 子句（推条/反击/挑衅/受击自身状态/追加回合）的通用消费者。
	e.t296OnAttackedWithPolicyLocked(target, actor, dmg, allowCounter)
	// 15006696 L1：受击后 20% 概率给攻击者眩晕 1 回合（Phase1B P1-5 必闪不触发）。
	if !dodged {
		e.skillAllPart04OnSpiderAttackedLocked(target, actor)
		// b02 lane05：15003502「当其他己方目标受到单体攻击时，推进其行动条 N%」
		e.b02L05BushidoAllyPushOnAttackedLocked(target, actor, int(f.DesignTargetAmount))
	}
	// b06：15004603/04/07/08「受到伤害高于自身最大生命的 40% 则消耗 20 能量值」——同一时点
	// （真实命中、异阵营），传入实伤 dmg（见 hero_batch06.go）。
	e.heroBatch06ShuraOnHitCPWithDamageLocked(target, dmg)
	// t249：15902005/15902006/15904401 受击后被动治疗（真实 HP + healHit 落线）。
	e.t249OnHitHealLocked(target, actor, landedDamage, res)
	isGroup := f.DesignTargetAmount > 1 || f.DesignTargetAmount == -1
	e.skillFullOnAttackedHitLocked(target, actor, sk, f.Damage, f.DmgType == 3, isGroup, landedDamage, res)
	e.superCatOnAttackedHitLocked(target, actor, sk, f.DmgType == 3, f.Deflected, isGroup, res)
	e.oathOnAttackedHitLocked(target, actor, !f.HealSkill && !f.SupportSkill, f.Dodged, res)
	e.phase2bLilaAllyCritLocked(actor, f.DmgType)
	// t114：15009502 追击条件快照（命中瞬间目标是否有增益；驱散后不可再读）。
	e.t114SnapHitBuffLocked(actor, sk, target, landedDamage)
	// t50：单次命中的真实暴击事件（攻击者/受击者/命中/暴击/偏斜/伤害），
	// 逐目标一次；受击侧「受到暴击」「未被暴击」族在这里消费。
	castCrit.note(target, dmgType, landedDamage)
	e.t50OnHitCritLocked(t50CritHit{
		Attacker: actor, Victim: target,
		SkillOV: skOverviewForT50(sk), SkillLv: skLevelForT50(sk),
		DmgType: dmgType, Landed: landedDamage, Deflected: deflected, Damage: dmg,
		CounterSuppressed: !allowCounter,
	})
	if landedDamage {
		e.t61PostHitWithDeflectLocked(actor, target, deflected)
		e.t67OnHitLocked(target, sk)
		// t239/t280（enemy_passive_dispel 增量按文件合并）：敌人被动受击族，
		// 时点与 t12/t216 相同（真实命中之后、目标存活、异阵营），谓词在族内部。
		// 单体判定用配表设计目标数 sk.TargetAmount（len(targets) 对群体恒为 1，会误触发）。
		e.t239OnHitLocked(target, actor, dmgType == DmgTypeCrit, f.DesignTargetAmount)
		e.t239OnHitGrantSelfLocked(target)
		e.t280OnHitLocked(target, actor, f.DesignTargetAmount, f.Pierced)
	}
}

// skillFWCastReactionLocked 是施放域反应阶段。
func (e *CombatEngine) skillFWCastReactionLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	targets, isExtraAction, targetPos := ctx.targets, ctx.isExtraAction, ctx.targetPos
	directKills, castCritOccurred, castCrit := ctx.directKills, ctx.castCritOccurred, ctx.castCrit
	l03StunLanded := ctx.l03StunLanded
	postActionProceeding := ctx.postActionProceeding
	if !isExtraAction && sk != nil {
		// t93：15010801 攻击后自身 + 最低血友方 7% MaxHP 回血（禁疗拦截）。
		if sk.OverviewID == t93PostHealSkill {
			e.t93PostAttackHealLocked(actor, res)
		}
		// HOOK_B02（组02 t14）：修罗 S3 攻击后清空能量；奥妮安攻击结算后挂速度族（常规行动；额外行动不触发，见 REPORT）。
		if sk.OverviewID == b02ShuraS3 && actor != nil && actor.ID == 10000009 {
			b02ShuraS3ConsumeLocked(actor)
		}
		e.b02OnianPostAttackLocked(actor, sk)
		switch sk.OverviewID {

		case 15010802:
			count := e.revivableDeadAlliesLocked(actor)
			postActionProceeding = float32(count) * reviveTargetPullRate(sk.SkillLevel)
		case 15405202:
			if e.hasLivingTeamDebuffLocked(actor.Side) {
				e.t39QueueExtraTurnLocked(actor)
			}
		// t62：猎犬蕾拉版本 S3 击杀 → 全体追加攻击（53%/84.8%，70% 贯穿，不可暴击）。
		case 15000211, 15000212, 15000213, 15000214:
			if directKills > 0 {
				e.applyExclusiveWeaponKillAoELocked(actor, sk, res)
			}
		// t62：重装兔梅尔版本 S3 命中 → 下一次追加攻击 +40%（置位，段内消费）。
		case 15000311, 15000312, 15000313, 15000314:
			if len(res.TargetHits) > 0 {
				actor.GospelChaseBonus = true
			}
		}
		// t39/N7：文案驱动的追加回合。放在硬编码特判之后，保留既有 15021802/
		// 15405202 行为；t39QueueExtraTurnLocked 去重，两条路径不会重复入队。
		e.applyTextExtraTurnGrantLocked(actor, sk, targets, directKills, res)
		// b02-lane03 组03：15002003「成功添加〈眩晕〉状态时赋予自身〈追加回合〉」。
		// 位置与上面文案驱动追加回合同域、紧随其后：两者互斥（15002003 的该句在 t35 里
		// 因「成功添加」被判不可求值而恒不下发），因此不会双发；
		// 条件是本次施放的**真实眩晕落地事实**（l03StunLanded），不是文本推断。
		if e.l03TonyStunExtraTurnLocked(actor, sk, l03StunLanded) {
			// 已入队（t39QueueExtraTurnLocked 自身去重 + 11026 表现）。
		}
		// t221/t213-G2：15002301「光线裂解」本次真实暴击 → 自身全部技能冷却 -N（原文 N=1）。
		// 位置固定在这里：常规冷却赋值（:1076）与硬编码 switch 之后、appendCastCooldownLocked
		// （:1152）之前 ⇒ 减冷却条目先入队，不会被后续 append 覆盖；额外行动因外层守卫不触发。
		e.applyCritCooldownReductionLocked(res, actor, sk, castCritOccurred)
		// B03-G03（lane03）：15006401「若触发暴击，则减少自身全部技能 1 回合冷却时间」——
		// 与上一行 t213 **逐字同构**（同一 reT213 解析、同一钳制、同一 cdlist 去重），
		// 唯一区别是灰度名单互斥（t221=15002301 / 本批=15006401，两表按 overviewID 不重叠），
		// 因此同一技能绝不会被减两次；位置同一收尾域（额外行动不触发）。
		e.b3L03ApplyCritCooldownLocked(res, actor, sk, castCritOccurred)
		// B03-G02(lane02)：15005802 本次真实暴击 → 目标减益延长（L02-07，同判定域）。
		e.b03L02ChihayaCritProlongLocked(actor, sk, targets, castCritOccurred)
		// b02-lane03 组03：15002513/514「释放技能时，使「猛禽的审判」的冷却时间减少 1 回合」。
		// 为什么放这里而不是 applyActiveSkillBuffsLocked 尾部：513/514 的 Desc2 是空的，
		// 通用 buff 管线在 len(specs)==0 时就 return 了，挂在尾部永远不可达（实测漏）。
		// 为什么不是 t173/t47：t173 认「有 N% 概率减少「X」冷却时间 M 回合」（本句无概率词、
		// 语序亦不同，实测 T173NamedCDForTest 全级 ok=false）；t47 具名名单不含 513/514。
		// 时点与 t213 暴击减 CD 同域（常规施放收尾、CD 已写入之后），额外行动不重复触发。
		e.l03ApplyNamedCDByCastLocked(actor, sk)
		// B03-G05（lane05）：15007702 妮娜 S2「破晓形态」原文「重置「最终黎明」的冷却时间」。
		// 与上面 l03 的「释放技能时…减少具名技能 CD」同一时点（常规施放收尾、CD 已写入之后）；
		// t173（需「N% 概率」措辞）/t47#6（击杀时减破晓形态 CD）/t226（队友死亡）都不覆盖本句。
		// 名字→id 走 I18n 技能名真源，只重置持有者自己技能表里命中的技能，解析不到即 fail-closed。
		e.b03L05NamedCDResetLocked(actor, sk, res)
		// B03-G05（t21）：合法专武替换行的施放收尾——过载充能重置 ++（15007713/14）、
		// 随机 2 名/全体己方〈防御力上升〉或〈免疫〉（15007811-14）、苍晶速度到期。
		e.b03W05OnPostCastLocked(actor, sk, res)
		// t12：族 F（攻击触发暴击 → 推进自身行动条 N%）与
		// 族 G（本技能本次施放击杀过目标 → 推进自身行动条 N%）。
		// 位置与 t213 暴击减 CD 同域（!isExtraAction），累加进 postActionProceeding 在行动条归零后补回。
		postActionProceeding += e.t12OnCritProceedDeltaLocked(actor, castCritOccurred)
		if push, ok := heroB04CritSelfPush(actor, sk, castCritOccurred); ok {
			postActionProceeding += push
		}
		e.t35OnCritTriggerLocked(actor, castCritOccurred)
		// t35：普攻后按原文概率（35%/70%）追加「裂隙箭雨」，一次施放只掷一次。
		e.applyLifestealAppendLocked(actor, sk)
		// t114：施放后追击/附加批（15005604 5% 追击 / 15009502 有增益追击 / 15014302 灼心复燃）。
		e.t114OnPostCastLocked(actor, sk, res)
		// B03-G01（lane01/t2）：蕾拉 S1 追击 / S2 计数 / 梅瑞 S1 推条减 CD / 梅瑞 S3 延长冷却。
		e.b03OnPostCastLocked(actor, sk, res)
		// B03-G04：本组原文子句（贝妮 15006901 驱散+「决斗狂热」追击、15006903/904 全体驱散、
		// 菖蒲 15007301 增益态击退 10%）。位置与 t114 追击/附加批同域（常规施放收尾、
		// 额外行动不重复触发）。
		e.b03L04PostCastLocked(actor, sk, targets, res)
		// B03-G04：特种形态持有子句「每次攻击推进自身行动条 5/6/8/10%」
		//（15006605/15006608 载体，数值按形态技能自身等级）。与 t12/t47 推条同域累加。
		postActionProceeding += b03L04PostCastPush(actor, sk)
		// t16-merge: CONFLICT 段按 donor(R4) 保留（stage 插入的标记，非源码语义）
		// t182：15006102 第 4 句「处于〈怪力〉状态，攻击后使用「凯旋挥击」进行追击，对全体敌方目标造成
		// 74.2% 攻击力的伤害」——派发 ADDITION 段到 t60 队列，由结算处唯一扣血（本处不写 HP）。
		e.t182KailinSweepLocked(actor, res)
		// B03-G03（lane03）：15006003「本次攻击偏斜时，再次使用「地狱变相」进行 1 次追加攻击，
		// …且不会再进行追加攻击」。条件 = 本次施放**该目标真实偏斜**（复用 res.DeflectedUnits
		// 这一唯一偏斜事实，绝不二次掷骰），因此放在段循环结束、res 已收全偏斜记录的收尾点；
		// 每次施放至多一次（b3L03ChaseDepth 递归门），追加段只入队（Stageparam=4）由 t60 扣血。
		if len(res.DeflectedUnits) > 0 {
			e.b3L03DeflectChaseLocked(actor, sk, res)
		}
		// t182：G4 共用族 7 条（15004385 万天低血全体追击 / 15100203·15100207·15102908·15107098·
		// 15107198「并有 N% 概率追加使用具名技能」/ 15103003 随机可行动友军援助）。追加段同样只入队。
		e.t182G4AfterCastLocked(actor, sk, targets, res)
		// t182：G5 —— 15103104 25% 嘲讽 1 / 15802601 75% 攻击力下降 1（两者都无 Desc2，
		// 按原文状态名→规范显示→影响族收窄取最小 id）与 15107199 随机一名我方目标推条 10%。
		e.t182G5AfterCastLocked(actor, sk, targets, res)
		// t182 G8：15980201 目标增益>=3 ⇒ 追放同 kit「冥海怒涛」（全体伤害 + 解除全部增益 + 技能干扰 1 回合）。
		e.t182G8AfterCastLocked(actor, sk, targets)
		// t50：F9 剩余有证子句（暴击眩晕 / 暴击追击链 / 暴击减具名技能 CD /
		// 暴击追加使用具名技能 / 自身暴击推条）。与上面两个族同一判定域
		// （常规行动 + 真实暴击），额外行动不重复触发。参数用本树/分支共同的
		// castCrit 汇总对象（t50CastCrit，含本次施放的每次命中记录）而不是 bool：
		// F9 的「本次暴击了 N 次/受击暴击」子句需要命中级载荷，见 trigger_crit_t50.go:102。
		e.t50OnCastCritLocked(castCrit, res)
		postActionProceeding += e.t12KillProceedDeltaLocked(actor, sk, directKills)
		// t47：F6 击杀族（17 组 / 48 ID）的其余真实击杀事件消费。
		// 与 t12 族 G 同一判定域（!isExtraAction、kills=directKills），
		// 因此「击杀目标时」「若目标被击杀」「使用「X」击杀目标时」的技能自指口径一致；
		// 额外行动（反击/援助/追击）不重复触发。
		postActionProceeding += e.t47KillFamilyLocked(actor, sk, ctx.cooldownSkill(), directKills, res)
		// 15600103: holder-scoped credited-kill passive. It is separate from the
		// legacy t47 ID ledger and lands after the normal-action Proceeding reset.
		postActionProceeding += e.t47QuickChaseGaugeLocked(actor, directKills)
		// B03-G06（lane06）：15009012/913/914 击杀子句的〈速度上升〉（除自身外全体己方）与
		// 15009014 的〈防护罩〉；15009013/914 的「攻击后敌方目标死亡 ⇒ 自身〈隐匿〉」被动。
		// 必须排在 t47 的「延长自身全部增益 1 回合」之后，避免新授予的状态被同次延长多算一回合。
		e.b03L06SiriusKillClauseLocked(actor, sk, directKills)
		e.b03L06HiddenPassiveLocked(actor, directKills)
		// B02-G01(t2) / HERO-P1-01b: 313/314 击杀派发爆裂赋能炮追击（同步保留自身推条份额）。
		e.b02MeierKillChaseLocked(actor, sk, directKills, &postActionProceeding)
		// t35/D5：击杀子句的原文驱动充能（t47 名单内的 id 在函数内跳过，不双充能）。
		if ev := e.t35OnKillEnergyWithSkillLocked(actor, sk, directKills); len(ev) > 0 {
			log.Printf("[COMBAT] t35 击杀充能 actor=%d CP=%d/%d ev=%v",
				actor.ID, actor.CP, actor.BaseCP, ev)
		}
		// t103(preserve):文案“造成伤害,推进自身 N% 行动条”(15000301 8/8/11/11/15/15%,
		// 15000401 8/8/8/11/11/15%).累加进 postActionProceeding,由归零后注入统一生效.
		// t156：敌方专属施法同一条原文子句的敌方通道（推进自身 N% / 击退对手 N%）。
		// 与 t103 玩家通道**互斥**：同一句「推进自身 N% 行动条」只能结算一次。
		// 「推进自身」并入 postActionProceeding（归零之后再补，避免被抹掉）。
		selfSkillKey := SkillFWSkillKey{}
		if actor != nil && sk != nil {
			selfSkillKey = SkillFWLiveSkillKey(actor.usesEnemySkillDefinitions(), sk.OverviewID, sk.SkillLevel)
		}
		var legacyPush float64
		var matchedPush bool
		if gauge := e.t156EnemyCastGaugeLocked(actor, sk); gauge > 0 {
			legacyPush, matchedPush = gauge, true
		} else if p, ok := t103SelfGaugePush(sk); ok && sk.OverviewID != h05ClariceS1 && sk.OverviewID != 15009701 {
			legacyPush, matchedPush = float64(p), true
		}
		if matchedPush && !e.skillFWLive.SkillAllOwnsSelfGaugeLocked(selfSkillKey, int64(math.Round(legacyPush*1000))) {
			postActionProceeding += float32(legacyPush)
		}
		// B02-G06（lane06）：15004201「推进自身行动条 N%；目标存在减益状态时…推进行动条效果翻倍」。
		// t103 的严格门对该技能整句拒绝（后段条件词回溯管辖 gauge 效果），故单独接管：
		// 与 t103 分支互斥（本函数只认 15004201，而该 id 的 t103 解析恒为 false），同一句不会双推。
		if p, ok := b02L06SelfGaugePush(sk, targets); ok {
			postActionProceeding += p
		}
		// B03-G03（lane03）：
		//  · 15006302「使除自身以外单体己方目标获得〈追加回合〉；并推进自身行动条 N%」
		//    （20/30/30/40%）—— SelfGaugePushFor 对本技能全级 ok=false（它的门要求同句攻击伤害），
		//    故只取「；」之后的独立子句解析后并入 postActionProceeding（与 t103/t113 同一注入点，
		//    常规行 Proceeding 归零之后再生效；取得〈追加回合〉那半句由 extraTurnSingleOtherAlly 负责，
		//    本函数只补推条，两侧不重复）。
		postActionProceeding += float32(b3L03AliceSelfGauge(sk))
		//  · 15006301「并推进随机 1 名我方目标行动条 15%」——收件人是**别个单位**，
		//    不能并进施法者的 postActionProceeding（那份只作用于施法者自己），
		//    故在下面「Proceeding 归零之后」的同一时点直接落到被抽中的友军（见该处注释）。
		e.markLegacyAlicePushLocked(actor, sk)
		// t113:友方推进/敌方击退/敌方冷却延长(无条件主动施放时).同一判定域
		// (!isExtraAction),额外行动不触发;5109/死亡/开关由被调函数内守卫.
		if sk != nil {
			if p, ok := h2YuiS1PushPct(sk.OverviewID, sk.SkillLevel, castCritOccurred); ok {
				postActionProceeding += p
			}
		}
		// b02-lane03 组03：
		//  · 15002001 第二句「当目标处于〈眩晕〉状态时，额外击退目标行动条 10%」——
		//    EnemyKnockFor 只取第一句的无条件值，条件追加句此前无人消费；判据是本次结算后
		//    目标的真实眩晕状态（伤害已落、晕眩由前面的 t214 段内状态落地）。
		//  · 15002503「；推进自身行动条 30%」——该子句与伤害并列（条件词只辖前半句），
		//    SelfGaugePushFor 因同句条件词整句拒收，故按独立子句解析后并入 postActionProceeding
		//    （与 t103/t113 同一注入点：常规行 Proceeding 归零之后再生效）。
		e.l03TonyStunExtraKnockLocked(actor, sk, targets)
		postActionProceeding += float32(l03MilvisSelfGauge(sk))
		// B02-G06（lane06/t12）/ HERO-P1-32：15004202/204「延长目标附带的减益状态 N 回合」——过滤偏斜/闪避并走抗性门。
		b02L06ExtendTargetDebuffsFilteredLocked(e, actor, sk, targets, ctx.deflectedTargets, ctx.dodgedTargets)
		if sk.OverviewID != 15017603 || e.damageOnlyCast { // Kraken S3 runs before Bind in the hit step.
			t113ApplyCastGaugeCooldownFiltered(e, actor, sk, targets, ctx.deflectedTargets, ctx.dodgedTargets, res, &postActionProceeding)
		}
		e.rosePrincessGaugeAbsorbLocked(actor, sk, targets, ctx.deflectedTargets, ctx.dodgedTargets, &postActionProceeding)
		// B02-G06（lane06/t12）/ HERO-P1-32：15004204「目标身上每有 1 个减益状态，额外击退行动条 10%」——过滤偏斜/闪避并走抗性门。
		e.b02L06ExtraKnockByDebuffFilteredLocked(actor, sk, targets, ctx.deflectedTargets, ctx.dodgedTargets)
		postActionProceeding += e.b03MichelleAfterSkillLocked(actor, sk, targets, res)
		e.heroB04NoBuffKnockLocked(actor, sk, targets, res)
		// B02-G04：15002804「同时击退目标行动条 30%」——通用 t113 因 F1 前向辖域被前句概率条款拦下，
		// 这里按本次实际伤害目标补击退（与 t113/heroB04 同一收尾域，额外行动不触发；函数内对
		// t113 已接管/t216 具名族/15003601 隐匿整套语义显式让位，不双扣）。
		e.b02L04TargetKnockLocked(actor, sk, targets)
		// B02-G04：15002701「有 25% 的概率解除目标 1 个增益状态」——t229 U1 未实现项；
		// 通用 ParseDispelSpecFromDesc 对本句恒 miss，故不与 control_dispel 通用链双驱散。
		e.b02L04EricaS1DispelLocked(actor, sk, targets, res)
		// B03-G02(lane02)：15005604 驱散 / 15005703-04 自耗 / 15005601-02-04 电击（L02-04/09，M-02/03）。
		e.b03L02PostCastLocked(actor, sk, targets, res)
		if sk.OverviewID == 15005301 && len(targets) > 0 {
			postActionProceeding += e.HeroBatch01PavnishS1PushLocked(actor, targets[0])
		}
		if sk.OverviewID == 15003601 {
			hidden := heroB04HasItemShow(actor, HeroBatch01ChloeHideItem)
			for _, target := range targets {
				e.HeroBatch01ChloeKnockLocked(target, hidden)
			}
		}
		if sk.OverviewID == 15003602 {
			e.HeroBatch01ChloeS2FollowupLocked(actor, targetPos)
		}
		if sk.OverviewID == 15008001 {
			e.HeroBatch01IberisS1Locked(actor, sk.SkillLevel)
		}
		if sk.OverviewID == b03KaguraS1 {
			e.b03KaguraS1CleanseLocked(actor)
		}
		// t227:F-passive42 具名追加攻击触发(被动持有者+事件条件+节流).同一判定域
		// (!isExtraAction),额外行动不重复触发;外层行动者推条份额经 postActionProceeding
		// 归位(结算末统一生效,不被 Proceeding 归零吞掉).
		e.t227OnCastLocked(actor, sk, res, &postActionProceeding)
		// t311：常规攻击施放后（15903709 计数 / 15900405 族部下攻击推条），
		// 与 t47 同一判定域（!isExtraAction），额外行动不触发。
		e.t311OnAttackCastLocked(actor, sk)
	}
	// HERO-P1-04b: SP 蕾拉觉醒 S1（15021504）「暴击时造成速度下降 1 回合」——常规与额外行动均生效。
	e.t50CastCritSpeedDownLocked(castCrit)
	// 15600103 has no active-only condition in its original text. Extra actions
	// do not pass through the tail reset above, so their credited kill lands now.
	if isExtraAction {
		if gauge := e.t47QuickChaseGaugeLocked(actor, directKills); gauge > 0 {
			e.addProceedingLocked(actor, gauge)
		}
		// HERO-P2-04: 5 位经典核心战姬原文均未限定常规行动，在额外行动上同样放行：
		// 千早 S2 暴击减 CD/延长、希里乌斯 EW20/30 击杀隐匿、爱丽丝 S1 lv7 随机友军推条、神乐 S1 基础治疗。
		if castCritOccurred {
			if !e.passivesDisabled && !e.fighterHasPassiveLockLocked(actor) {
				e.b03L02HitoriUnitCDLocked(res, actor, true)
			}
			e.b03L02ChihayaCritProlongLocked(actor, sk, targets, true)
			// 掌控卡罗琳 15002301：S2 暴击追击 S1 触发暴击时同样减少自身全技能 CD 1 回合。
			if sk != nil && sk.OverviewID == 15002301 {
				e.applyCritCooldownReductionSkillOnlyLocked(res, actor, sk, true)
			}
		}
		e.b03L06HiddenPassiveLocked(actor, directKills)
		e.markLegacyAlicePushLocked(actor, sk)
		if sk != nil && sk.OverviewID == b03KaguraS1 {
			e.b03KaguraS1CleanseLocked(actor)
		}
	}
	// t125：施放后的原文效果（条件追加施放「万天」/ 条件推进行动条 / 援助者选择与攻击前治疗）。
	// 位置在段循环之后、cpGain 与 CD 之前；条件推进行动条并入 postActionProceeding，
	// 以免被下面「非额外行动 ⇒ Proceeding 归零」抹掉（原文是「推进」，不是重置后归零）。
	if gauge := e.t125PostCastLocked(actor, sk, targets, res, isExtraAction); gauge > 0 {
		postActionProceeding += gauge
	}
	ctx.postActionProceeding = postActionProceeding
	return nil
}

// skillFWCastCDResetLocked 是计划里 SkillFWOpCD 阶段的真实实现：具名技能的
// 击杀重置（15002502）与支援重置（15021802）都直接改写真实 CombatSkill.CurrentCD，
// 并构造真实的 cdlist 下发条目；同时承接「不在槽位表的合成技能」的 CD 写回。
// definitions 对这类条款目前只给 adopted carrier：本条把 carrier 落到真实业务，
// 不把 carrier / no-op 当成已执行。
func (e *CombatEngine) skillFWCastCDResetLocked(ctx *skillFWLiveCastContext) []SkillFWIssue {
	if ctx.specialDone {
		return nil
	}
	actor, sk, res := ctx.actor, ctx.sk, ctx.res
	isExtraAction, directKills, selectedAlly := ctx.isExtraAction, ctx.directKills, ctx.selectedAlly
	if ctx.cdOutOfSlot && sk != nil && sk.Cooldown > 0 {
		sk.CurrentCD = sk.Cooldown
	}
	if isExtraAction || sk == nil {
		return nil
	}
	switch sk.OverviewID {
	case 15002502:
		if directKills > 0 {
			sk.CurrentCD = 0
			ctx.cooldownSkill().CurrentCD = 0
			actor.SkillListPb = BuildSkillListPb(actor, e.Players, e.Enemies)
			// t235：cdlist 条目的 pos 必须是行动者站位。旧码直接复用 SkillListPb 的条目，
			// 那份的 Pos 是技能槽位键（6014/6016 单位包语义）⇒ 槽位≠站位时条目会落到
			// 隔壁单位身上被客户端静默丢弃（t233 实测 pos=2 而站位=3）。
			if entry := buildCdlistEntry(actor, ctx.cooldownSkill(), e.Players, e.Enemies); entry != nil {
				res.CooldownUpdates = append(res.CooldownUpdates, entry)
			}
		}
	case 15021802, 15021811, 15021812, 15021813, 15021814:
		if selectedAlly != nil {
			for _, targetSkill := range selectedAlly.Skills {
				if targetSkill != nil && !targetSkill.IsPassive {
					targetSkill.CurrentCD = 0
				}
			}
			selectedAlly.SkillListPb = BuildSkillListPb(selectedAlly, e.Players, e.Enemies)
			// t235：被重置的是**友方**的技能，条目 pos 必须是该友方的站位。
			// 旧码按 skillovid 反查友方的 SkillListPb 条目（pos=友方技能槽位）；
			// 现按槽位升序直接构造，条目集合与顺序都与旧实现一致（BuildSkillListPb 同样按槽排序）。
			for _, slot := range sortedSkillSlots(selectedAlly) {
				targetSkill := selectedAlly.Skills[slot]
				if targetSkill == nil || targetSkill.IsPassive {
					continue
				}
				if entry := buildCdlistEntry(selectedAlly, targetSkill, e.Players, e.Enemies); entry != nil {
					res.CooldownUpdates = append(res.CooldownUpdates, entry)
				}
			}
			e.t39QueueExtraTurnLocked(actor)
		}
	}
	return nil
}

// Snapshot the hit before any legacy observer can mutate the target. The
// committed event runs synchronously before counters and queued extra attacks.
func (e *CombatEngine) emitHitReactionLocked(f skillFWHitObserverFacts) {
	actor, target, res := f.Actor, f.Target, f.Res
	rt := e.SkillFWLiveLocked()
	if rt.currentResult != nil {
		frame := rt.currentResult
		inv := rt.currentInvocation
		event := rt.skillAllCastEvent(frame)
		fact := SkillAllHitFact{Actor: rt.ActorLocked(actor), Target: rt.ActorLocked(target), Skill: frame.Request.Skill, BindingGen: frame.Plan.Binding.BindingGen, HPBefore: f.HPBefore, HPAfter: target.HP, Damage: f.Damage, Attack: frame.Plan.Attack, DesignSingle: frame.Plan.DesignSingle, Landed: f.Landed, Critical: f.DmgType == 3, Deflected: f.Deflected, Dodged: f.Dodged, DirectKill: frame.Plan.Attack && f.HPBefore > 0 && target.IsDead}
		frame.HitFacts = append(frame.HitFacts, fact)
		event.Name, event.Causal = "hit", fmt.Sprintf("%d:%v:%v:%d", inv, fact.Actor, fact.Target, fact.BindingGen)
		event.Actor, event.Target, event.Damage, event.Landed, event.Critical = actor, target, f.Damage, f.Landed, f.DmgType == 3
		event.HPBefore, event.HPAfter, event.DirectKill, event.Hits = fact.HPBefore, fact.HPAfter, fact.DirectKill, []SkillAllHitFact{fact}
		issues := rt.SkillAllEmitLocked(event, res)
		frame.Issues = append(frame.Issues, issues...)
	}
}

// Regular and extra actions reach this handoff at different points. Read
// the live frame here on each visit, preserving lazy initialization.
func (e *CombatEngine) markLegacyAlicePushLocked(actor *CombatFighter, sk *CombatSkill) {
	if !e.SkillFWLiveLocked().skillAllOwnsAliceRandomPushLocked(actor, sk) {
		e.b3L03MarkAliceRandomAllyPush(actor, sk)
	}
}
