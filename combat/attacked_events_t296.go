package combat

import (
	"regexp"
	"strings"

	"server/config"
)

// t296：L-ATTACKED 剩余受击子句的**通用**生产消费者（推条 / 反击 / 挑衅 / 受击自身状态 / 额外回合）。
//
// 分工（不双挂）：
//   - 216 已落地的 A1「推进全体己方目标行动条」、A2「推进自身行动条」、A3「攻击者无增益则攻击力下降」
//     原样保留，本文件不改它们；
//   - 电击赋予/延长（15008285/15003182/15900911）与统一条件减伤 26 行**不在本文件**，归独立分支；
//   - 本文件按**原文措辞**判定，一条规则覆盖同措辞多 ID；数值/概率/持续逐级从 exact-level I18n 读。

var (
	// 推条
	reT296PushRandomAlly = regexp.MustCompile("自身受到攻击时[，,]为随机\\s*(\\d+)\\s*名友方目标推进行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reT296PushAllyOnAlly = regexp.MustCompile("友军受到单体攻击时[，,]推进其行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reT296PushAllAllies  = regexp.MustCompile("自身受到攻击时[，,]为友方全体推进行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reT296PushAlliesB    = regexp.MustCompile("自身受到攻击时[，,]推进全体友军行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")
	reT296PushSelf       = regexp.MustCompile("受到攻击时增加自身行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%")

	// 反击
	reT296CounterIfDefUp = regexp.MustCompile("受到攻击时[，,]若自身存在\\s*防御力上升\\s*状态[，,]则有\\s*(\\d+)\\s*%?\\s*概率进行\\s*反击")
	reT296CounterNamed   = regexp.MustCompile("受到攻击时有\\s*(\\d+)\\s*%?\\s*概率使用\\s*[「]?([^」\\s]+)[」]?\\s*反击")
	reT296CounterAllyPos = regexp.MustCompile("己方\\s*(\\d+)\\s*号位的友军受到攻击时[，,]自身有\\s*(\\d+)\\s*%?\\s*概率反击")
	reT296CounterAllyLow = regexp.MustCompile("若其受到攻击后生命比例低于\\s*(\\d+)\\s*%\\s*[，,]则使进行反击的概率提升至\\s*(\\d+)\\s*%")
	// 「自身反击时将使用「X」进行反击」：具名反击技能（15014402）。
	reT296CounterSkillName = regexp.MustCompile("自身反击时将使用\\s*[「]?([^」\\s]+)[」]?\\s*进行反击")
	// 15901018：伤害不超过最大生命 N% + 反射 M% + 额外反射暴击伤害 K%。
	reT296HitCap = regexp.MustCompile("自身受到攻击时[，,]伤害不会超过自身最大生命值的\\s*(\\d+)\\s*%[，,]并反射\\s*(\\d+)\\s*%伤害[，,]额外反射暴击伤害\\s*(\\d+)\\s*%")
	// 15901018 第二子句：受伤高于最大生命 T% 时赋予自身命中率上升+防御上升，持续 D 回合。
	reT296HitCapBuff = regexp.MustCompile("受到攻击伤害高于自身最大生命值的\\s*(\\d+)\\s*%时[，,]赋予自身.*?状态[，,]持续\\s*(\\d+)\\s*回合")
	// 强制目标进行反击（15006813/814，主动技能当次条款）。
	reT296ForceCounter = regexp.MustCompile("强制目标进行反击")
	// 下次受击按受伤量追加伤害并贯穿 N% 防御（15006813/814）。
	reT296PendingExtra = regexp.MustCompile("使自身下次受到攻击时[，,]根据自身受到伤害量对(全体敌方目标|攻击者)造成追加伤害\\s*[，,]追加伤害\\s*贯穿\\s*目标\\s*(\\d+)\\s*%\\s*防御力")
	// 反击率提升（15021518）：基础 P%，每损失 M% 生命提升 Q%，最多提升 R%。
	reT296CounterRateBase = regexp.MustCompile("自身反击率提升\\s*(\\d+)\\s*%")
	reT296CounterRateStep = regexp.MustCompile("每损失\\s*(\\d+)\\s*%生命[，,]为自身提升\\s*(\\d+)\\s*%反击率[，,]最多提升\\s*(\\d+)\\s*%")
	// 具名 CD 削减（15008302）。
	reT296NamedCD = regexp.MustCompile("受到攻击时[，,]减少\\s*(\\d+)\\s*回合\\s*[「]?([^」\\s]+)[」]?\\s*的冷却时间[，,]在自己的回合受到攻击减少\\s*(\\d+)\\s*回合")
	// 护盾友军受击具名反击并进 CD（15018302/304）。
	reT296ShieldAllyCounter = regexp.MustCompile("处于防护罩状态的友方目标受到攻击时[，,]若\\s*[「]?([^」\\s]+)[「]?[」]?\\s*不处于冷却中[，,]则使用[^。]{0,24}?进行反击[，,]反击后[^。]{0,24}?将进入冷却")
	// 无敌持有者在其它友军被打时反击（15009382）。
	reT296CounterIfInvincible = regexp.MustCompile("若自身存在[〈「]?无敌[〉」]?状态[，,]己方其他目标受到攻击时自身会进行反击")

	// 挑衅
	reT296TauntAttacker = regexp.MustCompile("受到攻击时[，,]有\\s*(\\d+)\\s*%?\\s*(?:的)?概率对攻击者造成[〈「]?挑衅[〉」]?状态[，,]持续\\s*(\\d+)\\s*回合")

	// 受击自身状态 / 额外回合
	reT296ExtraTurn   = regexp.MustCompile("受到攻击时有\\s*(\\d+)\\s*%?\\s*(?:的)?概率使自身获得[〈「]?追加回合")
	reT296SelfAtkUp   = regexp.MustCompile("自身受到攻击时[，,]赋予自身[〈「]?攻击力上升[〉」]?的状态[，,]持续\\s*(\\d+)\\s*回合[。.]\\s*该技能每\\s*(\\d+)\\s*回合可触发\\s*1\\s*次")
	reT296AtkSpeedLow = regexp.MustCompile("受到攻击时[，,]有\\s*(\\d+)\\s*%?\\s*(?:的)?概率对攻击者造成速度下降状态[，,]持续\\s*(\\d+)\\s*回合")
	reT296DefUpAbsent = regexp.MustCompile("受到攻击时[，,]若自身不存在防御力上升状态时[，,]则为自身赋予[〈「]?防御力上升[〉」]?状态[，,]持续\\s*(\\d+)\\s*回合(?:[，,]推进自身行动条\\s*([0-9]+(?:\\.[0-9]+)?)\\s*%)?[，,]每回合最多触发\\s*1\\s*次")
)

// t296Shot 「下次受到攻击时按本次受到伤害量追加伤害」的预约（15006813/814）。
type t296Shot struct {
	pierce  int32
	allFoes bool
}

// t296InfluenceDefUp 防御力上升的影响族编号（BuffstateData bsInfluence=1002，与 50999002/50999052 一致）。
const t296InfluenceDefUp int32 = 1002

// t296SpecFor 取该技能该等级 Desc2 里唯一的 buff spec；有多个时按影响族挑选（挑不到返回 nil，不猜）。
func t296SpecFor(ovID, level int32, prefer ...int32) *BuffSpec {
	specs := ActiveBuffSpecsForSkill(ovID, level)
	if len(specs) == 0 {
		return nil
	}
	mgr := config.GetConfigManager()
	chosen := -1
	if len(specs) == 1 {
		chosen = 0
	}
	if chosen < 0 && len(prefer) > 0 {
		for i, sp := range specs {
			st, ok := mgr.GetBuffState(sp.StateID)
			if !ok || st == nil {
				continue
			}
			for _, want := range prefer {
				if st.Influence == want {
					chosen = i
					break
				}
			}
			if chosen >= 0 {
				break
			}
		}
	}
	if chosen < 0 {
		return nil
	}
	sp := specs[chosen]
	spec := BuffSpecFromConfig(sp.StateID, sp.Duration)
	if spec == nil {
		return nil
	}
	return spec
}

// t296ApplyAttackedAtkUpLocked 受击族从技能自身 Desc2 载入唯一的攻击力上升载体。
// 状态实例与默认时长沿用 ActiveBuffSpecsForSkill；调用方不得为原文未写明的时长另造值。
func (e *CombatEngine) t296ApplyAttackedAtkUpLocked(victim *CombatFighter, ovID, level int32, label string) bool {
	if e == nil || victim == nil || victim.IsDead {
		return false
	}
	spec := t296SpecFor(ovID, level)
	if spec == nil {
		return false
	}
	spec.Label = label
	spec.SourceSide = victim.Side
	spec.SourcePos = victim.Position
	e.applyBuffLocked(victim.Side, victim.Position, spec)
	return true
}

// t296OncePerRound 同一 (持有者, 技能, 规则) 每回合最多一次。
func (e *CombatEngine) t296OncePerRound(f *CombatFighter, skillID int32, rule string) bool {
	if e.t296Once == nil {
		e.t296Once = map[string]int32{}
	}
	key := actorKey(f) + "|" + itoa32(skillID) + "|" + rule
	if r, ok := e.t296Once[key]; ok && r == e.Round {
		return false
	}
	e.t296Once[key] = e.Round
	return true
}

// t296OncePerCycleRound 同一 (持有者, 技能, 规则) 每个完整整巡（CycleRound）最多一次，
// 避免 6019 单单位行动结束触发的 e.Round++ 在同一轮中过早重置「每回合 1 次」上限。
func (e *CombatEngine) t296OncePerCycleRound(f *CombatFighter, skillID int32, rule string) bool {
	if e.t296Once == nil {
		e.t296Once = map[string]int32{}
	}
	cycleRound := e.currentCycleRoundLocked()
	key := actorKey(f) + "|" + itoa32(skillID) + "|" + rule
	if r, ok := e.t296Once[key]; ok && r == cycleRound {
		return false
	}
	e.t296Once[key] = cycleRound
	return true
}

// t296RoundOnce 一段时间内（每 N 回合）最多一次：记录上次触发的大回合号（currentCycleRoundLocked）。
func (e *CombatEngine) t296EveryNRounds(f *CombatFighter, skillID int32, rule string, n int32) bool {
	if n <= 0 {
		return true
	}
	if e.t296Gate == nil {
		e.t296Gate = map[string]int32{}
	}
	cur := e.currentCycleRoundLocked()
	key := actorKey(f) + "|" + itoa32(skillID) + "|" + rule
	if last, ok := e.t296Gate[key]; ok && cur-last < n {
		return false
	}
	e.t296Gate[key] = cur
	return true
}

// t296HasStateInfluence 自身是否带有某影响族的状态（用于「若自身存在防御力上升」这类前置）。
func t296HasStateInfluence(f *CombatFighter, influences ...int32) bool {
	if f == nil {
		return false
	}
	mgr := config.GetConfigManager()
	for _, b := range f.Buffs {
		if b == nil {
			continue
		}
		st, ok := mgr.GetBuffState(b.StateID)
		if !ok || st == nil {
			continue
		}
		for _, want := range influences {
			if st.Influence == want {
				return true
			}
		}
	}
	return false
}

// t296CapIncomingHitLocked 15901018「伤害不超过自身最大生命值的 N%」的写血前夹取，
// 由 t54CapIncomingHitLocked 在同一层统一调用（覆盖主动命中/反击/追击/t64 全部写血漏斗）。
func (e *CombatEngine) t296CapIncomingHitLocked(victim *CombatFighter, dmg int32) (int32, bool) {
	if e == nil || victim == nil || dmg <= 0 || e.passivesDisabled {
		return dmg, false
	}
	pct := int32(0)
	for _, slot := range t114SortedSlots(victim) {
		sk := victim.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		if m, ok := e.t12MatchLocked(sk.OverviewID, sk.SkillLevel, reT296HitCap); ok {
			if v := parseT12Int(m[1], 0); v > 0 && v < 100 {
				pct = v
			}
		}
	}
	if pct <= 0 {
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

// t296HasShield 是否处于防护罩（bsInfluence=5099 的护盾类状态）。
func t296HasShield(f *CombatFighter) bool {
	if f == nil {
		return false
	}
	for _, b := range f.Buffs {
		if b != nil && isShieldBuffState(b.StateID) {
			return true
		}
	}
	return false
}

// t296AliveAllies 同阵营其他存活单位（按位置升序）。
func (e *CombatEngine) t296AliveAllies(f *CombatFighter, excludeSelf bool) []*CombatFighter {
	return e.livingAlliesOrderedLocked(f, excludeSelf)
}

// t296CounterSkill 取用具名反击技能的载体：优先技能表里的同名技能，缺失时回落该单位 1 号位技能
// （与 t60QueueCounterLocked 同一执行口径），并只记一次日志，不静默吞掉缺载体事实。
func t296CounterSkill(holder *CombatFighter, name string, ov, lv int32) *CombatSkill {
	if holder == nil {
		return nil
	}
	if name == "" {
		return nil
	}
	if sk := f8sSkillByName(holder, name); sk != nil {
		return sk
	}
	// 缺载体不回落：原版没证据说明「具名技能缺失时改用 1 号位技能」，回落属自造规则。
	// 只登记一次日志，由台账标「有原文无载体」。
	t275LogOnce("t296:named:"+itoa32(ov), "[Combat] t296 具名技能不在技能表（不回落，登记为缺载体） skill=%d lv=%d name=%s", ov, lv, name)
	return nil
}

// t296QueueNamedCounter 用具名技能发起一次反击：走 t60Actions 队列（与 t60QueueCounterLocked 同一条执行链，
// 不递归调用 executeSkillLocked），伤害用该具名技能的收招表单次伤害口径。
func (e *CombatEngine) t296QueueNamedCounter(holder, attacker *CombatFighter, sk *CombatSkill) bool {
	// counter 域内（191/192 子施放）禁止 legacy 具名反击再入队，防反击互链；
	// 只挡本 queue 入口，t296 其余受击/CD/buff 效果不受影响。
	if e == nil || e.executingCounter {
		return false
	}
	if holder == nil || attacker == nil || sk == nil || holder.IsDead || attacker.IsDead ||
		IsFighterStunned(holder) || fighterHasSkillLock(holder) || t35CounterQueuedFor(e, holder) {
		return false
	}
	e.queueSingleHitActionLocked(singleHitActionSpec{
		Stageparam:       3,
		Actor:            holder,
		Target:           attacker,
		Skill:            sk,
		Rate:             1.0,
		Kind:             oathAttackCounter,
		NotifySpecialHit: true,
	})
	return true
}

// t296ShieldCounterFullProfile 判定该具名持盾反击是否走「真实技能本体」。
//
// 15018304（觉醒）与 15018302（底座）是同一句原文的同一技能两种授予：ArmorgirlData 10000183 的
// skillInfo=[15018301,15018302,15018303]（18302 是第二槽），AwakeData id=1095 mainNum=[15018302,15018304]
// 才把它换成觉醒版。两者 L1..L6 全级同句（client_dump/configs_lua/I18nData_Xls_1.lua:1015-1020 与
// :1041-1046）：84.8% 攻击力+10.6% 自身最大生命值混伤、〈攻击力下降〉1 回合、推进自身行动条 10%，
// 且自指句「使用「冰点尾刃」进行反击」后**没有**「仅造成伤害」限定 ⇒ 底座同样必须落完整本体，
// 而不是旧 1×ATK 单段。除这两个 ID 外不扩（不搬全 C5，其他 ID 行为保持原样）。
func t296ShieldCounterFullProfile(ov int32) bool { return ov == 15018304 || ov == 15018302 }

// t296QueueFullProfileShieldCounter 用具名技能的真实 profile 发起一次持盾反击（15018304）。
//
// 与旧 t296QueueNamedCounter 的差别：旧实现只入一段 Stageparam=3 的 1×ATK 伤害，会丢掉原文同句
// 就是技能本体的三件事（84.8% 攻击力+10.6% 自身最大生命值混伤、〈攻击力下降〉1 回合、推进自身
// 行动条 10%）。这里改用 t35RunExtraLocked 的 t35ExtraReq（skill 覆盖 + counter 域）：
// executeExtraSkillStageLocked 内经 executeSkillWithOverrideLocked 真实施放，与主施放同一 6018 周期。
//
// 额外行动域本身有两处缺口，按裁决(A)在本文件内显式补偿，不放宽 shared：
//
//	· 技能自身「推进自身行动条 10%」由 t103 的 !isExtraAction 域消费（skillfw_live_reactions.go:151/:288）
//	  ⇒ 这里用同一生产真值源 t103SelfGaugePush 的 float32 原值直接落地（额外行动无 Proceeding 归零，净 +10%）；
//	· 本次施放 CD 不写 res.CooldownUpdates（skillfw_live_cast.go:887 的 !isExtraAction 门）⇒ 由调用点补 Cdlist 条目。
//
// t296Awake16004Ready checks the actual owned slots and the ordinary active-skill lock.
func t296Awake16004Ready(holder *CombatFighter, sk *CombatSkill) bool {
	if holder == nil || holder.IsDead || sk == nil || holder.Skills[2] != sk ||
		sk.OverviewID != 15016004 || sk.SkillLevel <= 0 || sk.CurrentCD > 0 || fighterHasSkillLock(holder) {
		return false
	}
	frost := holder.Skills[3]
	return frost != nil && frost.OverviewID == 15016003 && frost.SkillLevel > 0 && frost.CurrentCD > 0
}

func (e *CombatEngine) t296QueueFullProfileShieldCounter(holder, attacker *CombatFighter, sk *CombatSkill) bool {
	if e == nil || holder == nil || attacker == nil || sk == nil {
		return false
	}
	// 旧 t296QueueNamedCounter 的首检必须原样保留：counter 域内禁止再入队，否则互相反击。
	if e.executingCounter {
		return false
	}
	if holder.IsDead || attacker.IsDead || holder.Side == attacker.Side {
		return false
	}
	// slot 用持有者技能表按槽位升序实找（指针优先，其次同 Overview/Level/Pos），不猜。
	slot := int32(-1)
	for _, i := range skillFWLiveFighterSlots(holder) {
		cand := holder.Skills[i]
		if cand == nil {
			continue
		}
		if cand == sk || (cand.OverviewID == sk.OverviewID && cand.SkillLevel == sk.SkillLevel && cand.SkillPos == sk.SkillPos) {
			slot = i
			break
		}
	}
	if slot < 0 {
		return false
	}
	if !e.t35RunExtraLocked(t35ExtraReq{
		actor: holder.ID, actorRef: t35ActorRefForEngineLocked(e, holder), actorRefRequired: true, slot: slot, targetPos: attacker.Position,
		key:        t35EventKey("t296:shieldfull:"+itoa32(sk.OverviewID), holder.ID, attacker.ID),
		stageparam: 3, counter: true, skill: sk,
	}) {
		return false
	}
	// intrinsic：技能自身的「推进自身行动条 N%」在额外行动域被生产门跳过，这里按同一真值源补一次。
	if p, ok := t103SelfGaugePush(sk); ok {
		e.addProceedingLocked(holder, p)
	}
	return true
}

// t296OnAttackedLocked L-ATTACKED 的 t296 增量。victim 是本次被打到的单位。
// t296OnAttackedLocked 保留旧 3 参默认入口（旧 helper/test 直调不受影响），allowCounter=true。
func (e *CombatEngine) t296OnAttackedLocked(victim, attacker *CombatFighter, landedDamage int32) {
	e.t296OnAttackedWithPolicyLocked(victim, attacker, landedDamage, true)
}

// t296OnAttackedWithPolicyLocked：allowCounter 只门控本次 counter 触发/RNG 前的 6 处分支，
// 推条/施状态/CD/追加回合/挑衅等非 counter 受击效果在 false 时仍全部照常执行。
func (e *CombatEngine) t296OnAttackedWithPolicyLocked(victim, attacker *CombatFighter, landedDamage int32, allowCounter bool) {
	if e == nil || e.passivesDisabled || victim == nil || attacker == nil || victim.IsDead || attacker.IsDead {
		return
	}
	if victim.Side == attacker.Side {
		return
	}
	HeroBatch01LydiaNoteAttacked(victim)
	if passive := t12SkillByOverview(victim, h05ValeriaS2); passive != nil {
		e.H05ValeriaOnAttackedLocked(victim, passive.SkillLevel)
	}
	// ---- 对**持有者本人**的规则 ----
	for _, slot := range t114SortedSlots(victim) {
		sk := victim.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		ov, lv := sk.OverviewID, sk.SkillLevel

		// t16-merge: CONFLICT 段按 donor(R4) 保留（stage 插入的标记，非源码语义）
		// t182 G7：15200297 前半「受到攻击时为自身消除一个减益状态」。
		// 后半「技能冷却时间 1 回合」缺动词/主语 ⇒ 仍 unknown，不在此实现。
		if m, ok := e.t12MatchLocked(ov, lv, reT182G7HitCleanse); ok {
			if n := t182G7Count(m[1]); n > 0 {
				e.t182HitSelfCleanseLocked(victim, n)
			}
		}

		// P1 为随机 N 名友方目标推进自身行动条 P%
		// B02-G04 去重：15002702（t114WeakenKBID）的同一句已由 t114 受击批专项消费
		//（lifecycle_text_t114_hit.go t114ErikaRedirectLocked，同一措辞、同一事件入口），
		// 两处同时结算会让 15002702 每次受击推进两名目标（实测 3 敌存活时 victim+1 名友军各 +10%）。
		// 与 t47「名单内 id 在通用族内跳过，不双充能」同一约定：专项 owner 优先，通用族让位。
		if ov == t114WeakenKBID {
			continue
		}
		if m, ok := e.t12MatchLocked(ov, lv, reT296PushRandomAlly); ok {
			n := parseT12Int(m[1], 0)
			pct := t275Flt(m[2])
			if n > 0 && pct > 0 {
				allies := e.t296AliveAllies(victim, true)
				picked := 0
				for _, ally := range allies {
					if picked >= int(n) {
						break
					}
					e.addProceedingLocked(ally, float32(pct)/100.0)
					picked++
				}
			}
		}
		// P3 为友方全体推进行动条 P%（两种原文写法；A-P0-05：15900707 由 skills_full_mod_part04 OnAttackedHit 独占）
		if ov != 15900707 {
			if pct, ok := e.t216FltOfLocked(ov, lv, reT296PushAllAllies); ok {
				for _, ally := range e.t296AliveAllies(victim, false) {
					e.addProceedingLocked(ally, float32(pct)/100.0)
				}
			} else if pct, ok := e.t216FltOfLocked(ov, lv, reT296PushAlliesB); ok {
				for _, ally := range e.t296AliveAllies(victim, true) {
					e.addProceedingLocked(ally, float32(pct)/100.0)
				}
			}
		}
		// P4 受到攻击时增加自身行动条 P%（与 216 A2「推进自身行动条」措辞不同，各归各的规则；
		// A-P0-05 & B-P1-07：15111703 由 skills_full_mod_part04 按「敌方有处于束缚状态的目标时」独占）
		if ov != 15111703 {
			if pct, ok := e.t216FltOfLocked(ov, lv, reT296PushSelf); ok {
				allowSelfPush := true
				for _, rawTxt := range t144ExactTextsReadOnly(ov, lv, e.textDescEnabledLocked()) {
					if strings.Contains(config.StripDescTags(rawTxt), "敌方有处于束缚状态的目标时") {
						allowSelfPush = false
						for _, foe := range e.t47LivingFoesLocked(victim) {
							if t296HasStateInfluence(foe, 5109) {
								allowSelfPush = true
								break
							}
						}
						break
					}
				}
				if allowSelfPush {
					e.addProceedingLocked(victim, float32(pct)/100.0)
				}
			}
		}
		// C1/C2 同属 counter 域：仅本次 allowCounter 为真时才进 pattern/RNG。
		if allowCounter {
			// C1 存在防御力上升则有 P% 概率反击
			if m, ok := e.t12MatchLocked(ov, lv, reT296CounterIfDefUp); ok {
				// 防御力上升 = BuffstateData influence 1002（turn_start_f8_impl.go:28 f8sItemDefUp 50999002；
				// support_ops.go:51 记 50999052 也是 1002），不用序号猜。
				if p := parseT12Int(m[1], 0); p > 0 && t296HasStateInfluence(victim, t296InfluenceDefUp) {
					if e.rollT296PercentLocked(victim, p, "t296:counter-defup:"+itoa32(ov), uint16(victim.Position)) {
						if csk := t60UsableBasicSkill(victim); csk != nil {
							e.t296QueueNamedCounter(victim, attacker, csk)
						}
					}
				}
			}
			// C2 有 P% 概率使用「X」反击（15005584 由 skills_full_mod_part01 独占执行完整 15005582 本体，避免双反击）
			if ov != 15005584 {
				if m, ok := e.t12MatchLocked(ov, lv, reT296CounterNamed); ok {
					p := parseT12Int(m[1], 0)
					name := strings.TrimSpace(m[2])
					if p > 0 && name != "" {
						if e.rollT296PercentLocked(victim, p, "t296:counter-named:"+itoa32(ov), uint16(victim.Position)) {
							if named := t296CounterSkill(victim, name, ov, lv); named != nil {
								e.t296QueueNamedCounter(victim, attacker, named)
							}
						}
					}
				}
			}
		}
		// T1 有 P% 概率对攻击者造成挑衅 M 回合
		if m, ok := e.t12MatchLocked(ov, lv, reT296TauntAttacker); ok {
			p := parseT12Int(m[1], 0)
			dur := parseT12Int(m[2], 0)
			if p > 0 && dur > 0 && e.rollT296PercentLocked(attacker, p, "t296:taunt:"+itoa32(ov), uint16(attacker.Position)) {
				if spec := t296SpecFor(ov, lv, BuffInfluenceTaunt, BuffInfluenceTauntAreaAll, BuffInfluenceTauntAreaGroup); spec != nil {
					spec.Duration = dur
					spec.Label = "t296:taunt:" + itoa32(ov)
					spec.SourceSide, spec.SourcePos = victim.Side, victim.Position
					e.applyBuffLocked(attacker.Side, attacker.Position, spec)
				} else {
					t275LogOnce("t296:taunt-spec:"+itoa32(ov), "[Combat] t296 挑衅载体缺失 skill=%d lv=%d", ov, lv)
				}
			}
		}
		// S1 P% 概率获得追加回合
		if p, ok := e.t216IntOfLocked(ov, lv, reT296ExtraTurn); ok {
			if e.rollT296PercentLocked(victim, p, "t296:extraturn:"+itoa32(ov), uint16(victim.Position)) {
				e.t39QueueExtraTurnPostLocked(victim)
			}
		}
		// S2 受击赋予自身攻击力上升 M 回合，每 N 回合 1 次
		if m, ok := e.t12MatchLocked(ov, lv, reT296SelfAtkUp); ok {
			dur := parseT12Int(m[1], 0)
			every := parseT12Int(m[2], 0)
			if dur > 0 {
				var gateOK bool
				var passiveCDWrite *CombatSkill
				if ov == 15002602 && every > 0 {
					gateOK = sk.CurrentCD <= 0
					if gateOK {
						passiveCDWrite = sk
					}
				} else {
					gateOK = e.t296EveryNRounds(victim, ov, "selfatkup", every)
				}
				if gateOK {
					if spec := t296SpecFor(ov, lv); spec != nil {
						spec.Duration = dur
						spec.Label = "t296:atkup:" + itoa32(ov)
						spec.SourceSide, spec.SourcePos = victim.Side, victim.Position
						e.applyBuffLocked(victim.Side, victim.Position, spec)
						if passiveCDWrite != nil {
							passiveCDWrite.CurrentCD = every
							victim.SkillListPb = BuildSkillListPb(victim, e.Players, e.Enemies)
							if entry := buildCdlistEntry(victim, passiveCDWrite, e.Players, e.Enemies); entry != nil {
								e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
							}
						}
					}
				}
			}
		}
		// S3 P% 概率对攻击者造成速度下降 M 回合（A-P1-02：SkillAll 已接管受击 ApplyStatus 时让位）
		if !e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(victim, sk, "hit", SkillFWOpApplyStatus) {
			if m, ok := e.t12MatchLocked(ov, lv, reT296AtkSpeedLow); ok {
				p := parseT12Int(m[1], 0)
				dur := parseT12Int(m[2], 0)
				if p > 0 && dur > 0 && e.rollT296PercentLocked(attacker, p, "t296:spddown:"+itoa32(ov), uint16(attacker.Position)) {
					if spec := t296SpecFor(ov, lv); spec != nil {
						spec.Duration = dur
						spec.Label = "t296:spddown:" + itoa32(ov)
						spec.SourceSide, spec.SourcePos = victim.Side, victim.Position
						e.applyBuffLocked(attacker.Side, attacker.Position, spec)
					}
				}
			}
		}
		// S4 不存在防御力上升则赋予防御力上升 M 回合（可带推条），每回合 1 次（A-P1-03：SkillAll 已接管受击 ApplyStatus 时让位，确保单一节流账本）
		if !e.skillFWLive.SkillAllOwnsInstalledEventActionLocked(victim, sk, "hit", SkillFWOpApplyStatus) {
			if m, ok := e.t12MatchLocked(ov, lv, reT296DefUpAbsent); ok {
				dur := parseT12Int(m[1], 0)
				pct := float64(0)
				if len(m) > 2 {
					pct = t275Flt(m[2])
				}
				if dur > 0 && !t296HasStateInfluence(victim, t296InfluenceDefUp) && e.t296OncePerRound(victim, ov, "defup") {
					if spec := t296SpecFor(ov, lv); spec != nil {
						spec.Duration = dur
						spec.Label = "t296:defup:" + itoa32(ov)
						spec.SourceSide, spec.SourcePos = victim.Side, victim.Position
						e.applyBuffLocked(victim.Side, victim.Position, spec)
						if pct > 0 {
							e.addProceedingLocked(victim, float32(pct)/100.0)
						}
					}
				}
			}
		}
		// S5 反击率基础+按损失生命递增（15021502/05/08/10/18）：开局初始化基础值，每次受击刷新。
		e.t296RefreshCounterRateForSkillWithEngineLocked(victim, sk, true)
		// S6 受击减具名技能 CD（15008302）：自己回合受击减免更多回合。
		if m, ok := e.t12MatchLocked(ov, lv, reT296NamedCD); ok {
			n := parseT12Int(m[1], 0)
			name := strings.TrimSpace(m[2])
			if m2 := parseT12Int(m[3], 0); m2 > 0 && e.CurrentActor == victim {
				n = m2
			}
			if n > 0 && name != "" {
				if cd := f8sSkillByName(victim, name); cd != nil && cd.CurrentCD > 0 {
					cd.CurrentCD -= n
					if cd.CurrentCD < 0 {
						cd.CurrentCD = 0
					}
				}
			}
		}
		// S7 上次施放的「下次受击追加伤害」（15006813/814）：本次被击时按自身受到伤害量结算并清空。
		if len(e.t296Shots) > 0 {
			vk := e.actorKeyLocked(victim)
			if shot, ok := e.t296Shots[vk]; ok {
				if landedDamage > 0 {
					var targets []*CombatFighter
					if shot.allFoes {
						targets = e.t47LivingFoesLocked(victim)
					} else if attacker != nil && !attacker.IsDead {
						targets = []*CombatFighter{attacker}
					}
					for _, tgt := range targets {
						extra := landedDamage
						if full := e.singleHitDamageLocked(victim, tgt, landedDamage, 1.0); full.Dmg > 0 && full.Dmg < landedDamage {
							cut := landedDamage - full.Dmg
							pierceCut := cut * (100 - shot.pierce) / 100
							extra = landedDamage - pierceCut
						}
						if extra > 0 {
							e.t64ApplyAuxDamageLocked(victim, tgt, extra)
						}
					}
				}
				delete(e.t296Shots, vk)
			}
		}
		// S8 15901018：反射伤害（基础 N% + 暴击额外 K%）与高伤赋予命中率/防御上升。
		// A-P0-06：若 SkillFullModifierRule.OnAttackedHit 已接管该技能（如 15901018），t296 让位以防双倍反伤与双挂状态。
		if rule, hasFull := lookupSkillFullModifierRule(ov); !hasFull || rule.OnAttackedHit == nil {
			if m, ok := e.t12MatchLocked(ov, lv, reT296HitCap); ok {
				basePct := parseT12Int(m[2], 0)
				critPct := parseT12Int(m[3], 0)
				if landedDamage > 0 && basePct > 0 {
					refl := int32(int64(landedDamage) * int64(basePct) / 100)
					if e.t296LastHitCrit && critPct > 0 {
						refl += int32(int64(landedDamage) * int64(critPct) / 100)
					}
					if refl > 0 {
						e.t64ApplyAuxDamageLocked(victim, attacker, refl)
					}
				}
			}
			if m, ok := e.t12MatchLocked(ov, lv, reT296HitCapBuff); ok {
				thr := parseT12Int(m[1], 0)
				dur := parseT12Int(m[2], 0)
				maxHP := victim.EffectiveMaxHP()
				if thr > 0 && dur > 0 && landedDamage > 0 && maxHP > 0 &&
					int64(landedDamage)*100 > int64(thr)*int64(maxHP) {
					for _, sp := range ActiveBuffSpecsForSkill(ov, lv) {
						spec := BuffSpecFromConfig(sp.StateID, dur)
						if spec == nil {
							continue
						}
						spec.Label = "t296:hitcapbuff:" + itoa32(ov)
						spec.SourceSide, spec.SourcePos = victim.Side, victim.Position
						e.applyBuffLocked(victim.Side, victim.Position, spec)
					}
				}
			}
		}
	}
	// ---- 攻击者当次技能条款（15006813/814）：强制目标反击 + 预约下次受击追加伤害 ----
	var castSk *CombatSkill
	if rt := e.skillFWLive; rt != nil && rt.currentResult != nil {
		if ctx, ok := rt.currentResult.Plan.Context.(*skillFWLiveCastContext); ok && ctx != nil && ctx.actor == attacker {
			castSk = ctx.sk
		}
	}
	for _, slot := range t114SortedSlots(attacker) {
		sk := attacker.Skills[slot]
		if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
			continue
		}
		if castSk != nil && sk != castSk && (sk.OverviewID != castSk.OverviewID || sk.SkillLevel != castSk.SkillLevel) {
			continue
		}
		ov, lv := sk.OverviewID, sk.SkillLevel
		// forceCounter 是 counter 域；PendingExtra 是预约伤害（非 counter）必须照常。
		if allowCounter {
			if _, ok := e.t12MatchLocked(ov, lv, reT296ForceCounter); ok {
				csk := victim.Skills[1]
				if csk == nil || csk.SkillLevel <= 0 || csk.IsPassive || csk.SumID <= 0 || csk.BranchID <= 0 {
					csk = t60UsableBasicSkill(victim)
				}
				if csk != nil && csk.SkillLevel > 0 {
					e.t296QueueNamedCounter(victim, attacker, csk)
				}
			}
		}
		if m, ok := e.t12MatchLocked(ov, lv, reT296PendingExtra); ok {
			if pct := parseT12Int(m[2], 0); pct > 0 {
				if e.t296Shots == nil {
					e.t296Shots = map[string]t296Shot{}
				}
				e.t296Shots[e.actorKeyLocked(attacker)] = t296Shot{
					pierce:  pct,
					allFoes: m[1] == "全体敌方目标",
				}
			}
		}
	}

	// ---- 对**持有者的友军**被打时的规则（持有者 != victim）----
	for _, holder := range e.t296AliveAllies(victim, true) {
		for _, slot := range t114SortedSlots(holder) {
			sk := holder.Skills[slot]
			if sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
				continue
			}
			ov, lv := sk.OverviewID, sk.SkillLevel
			// P2 友军受到单体攻击时推进其行动条 P%
			if pct, ok := e.t216FltOfLocked(ov, lv, reT296PushAllyOnAlly); ok {
				e.addProceedingLocked(victim, float32(pct)/100.0)
			}
			// C3/C5/C4 同属 counter 域，统一在 pattern/RNG 之前按本次 allowCounter 门控；
			// 上方 P2 友军推条（非 counter）已在门外照常执行。
			if allowCounter {
				if ov == 15016004 && t296Awake16004Ready(holder, sk) && !e.executingCounter &&
					attacker != nil && !attacker.IsDead && attacker.Side != holder.Side {
					e.t35RunExtraLocked(t35ExtraReq{actor: holder.ID, actorRef: t35ActorRefForEngineLocked(e, holder), actorRefRequired: true, slot: 2, targetPos: attacker.Position,
						key: t35EventKey("t296:awake16004", holder.ID, attacker.ID), stageparam: 3,
						counter: true, skill: sk, awake16004Holder: holder, awake16004Target: attacker})
				}
				// C3 己方 N 号位的友军受到攻击时有 P% 概率反击（生命比例低于阈值时提升到 Q%）
				if m, ok := e.t12MatchLocked(ov, lv, reT296CounterAllyPos); ok {
					pos := parseT12Int(m[1], 0)
					p := parseT12Int(m[2], 0)
					if pos > 0 && pos == victim.Position && p > 0 {
						if ml, ok2 := e.t12MatchLocked(ov, lv, reT296CounterAllyLow); ok2 {
							// t78：这里不能用 parseT12Int —— 它的上界是 99（t12 的「1 回合」族口径），
							// 会把原文的「提升至 100%」读成 fallback 0，导致 15014402 的低血 100% 分支永远不触发。
							thr, _ := t78ParsePct(ml[1])
							up, _ := t78ParsePct(ml[2])
							if thr > 0 && up > 0 && victim.MaxHP > 0 && victim.HP*100 < thr*victim.MaxHP {
								p = up
							}
						}
						if e.rollT296PercentLocked(holder, p, "t296:counter-allypos:"+itoa32(ov), uint16(holder.Position)) {
							name := ""
							if mn, ok3 := e.t12MatchLocked(ov, lv, reT296CounterSkillName); ok3 {
								name = strings.TrimSpace(mn[1])
							}
							if csk := t296CounterSkill(holder, name, ov, lv); csk != nil {
								e.t296QueueNamedCounter(holder, attacker, csk)
							} else if e.t78QueueNamedActionCounterLocked(holder, attacker, sk, name) {
								// t78：技能表里没有这个具名动作的行，但**同一段原文自带完整参数**
								// （15014402「砰砰咚咚！」）⇒ 文本内具名动作执行，不新造技能行/owner。
							}
						}
					}
				}
				// C5 处于防护罩状态的友军受击 → 用具名技能反击并让该技能进冷却（15018302/304）。
				if m, ok := e.t12MatchLocked(ov, lv, reT296ShieldAllyCounter); ok {
					name := strings.TrimSpace(m[1])
					if name != "" && t296HasShield(victim) {
						csk := f8sSkillByName(holder, name)
						if csk == nil && t296ShieldCounterFullProfile(ov) && sk != nil && sk.OverviewID == ov {
							// 15018304 自指兜底：本技能的配表 skillName 列为空
							// （client_dump/configs_lua/SkilloverviewData_Xls.lua:1217 `skillName=""`），
							// 真显示名只在 I18n「Skilloverview_skillName_15018304 = 冰点尾刃」
							// （client_dump/configs_lua/I18nData_Xls_1.lua:1052），所以 cfg.SkillName 为空 ⇒
							// f8sSkillByName 对本行恒 nil。而本句「使用「冰点尾刃」进行反击」正是本技能行
							// 自指（已证同 ID：AwakeData_Xls id=1095 mainNum=[15018302,15018304]），
							// ⇒ 仅 18304 用「实际 loop sk」解析具名目标；不放宽 f8s 命名框架、不含其它 ID。
							csk = sk
						}
						if csk != nil && csk.CurrentCD <= 0 {
							queued := false
							if t296ShieldCounterFullProfile(csk.OverviewID) {
								// 15018304「冰点尾刃」：原句同段就是本技能本体（无「仅造成伤害」限定），
								// 旧 1×ATK 单段会丢掉混伤/〈攻击力下降〉/自身推条 ⇒ 走真实 profile 施放。
								queued = e.t296QueueFullProfileShieldCounter(holder, attacker, csk)
							} else {
								queued = e.t296QueueNamedCounter(holder, attacker, csk)
							}
							if queued {
								// 原文「反击后该技能将进入冷却」：置为满冷却（与冷却表同口径 Cooldown）。
								csk.CurrentCD = csk.Cooldown
								if t296ShieldCounterFullProfile(csk.OverviewID) {
									// 额外行动域不写本次施放 CD（skillfw_live_cast.go:887 的 !isExtraAction 门），
									// 但原文这句冷却变化必须回显：按既有发布通道补一条 Cdlist 条目
									// （先例 hero_batch02.go:438-439 → engine_push.go:651）。
									if entry := buildCdlistEntry(holder, csk, e.Players, e.Enemies); entry != nil {
										e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
									}
								}
							}
						}
					}
				}
				// C4 自身存在无敌时，其它友军被打则自身反击（15009382）。
				if _, ok := e.t12MatchLocked(ov, lv, reT296CounterIfInvincible); ok {
					if t296HasStateInfluence(holder, BuffInfluenceInvincible) {
						if csk := t60UsableBasicSkill(holder); csk != nil {
							e.t296QueueNamedCounter(holder, attacker, csk)
						}
					}
				}
			}
		}
	}
}

// t296Roll 概率掷骰（统一走生产 t60Roll，测试用 SetProbabilityRollForTest 固定）。
func t296Roll(pct int32) bool {
	if pct >= 100 {
		return true
	}
	if pct <= 0 {
		return false
	}
	return t60Roll(pct)
}

// t296RefreshCounterRateForSkillLocked 刷新「自身反击率提升 P%，每损失 M% 生命提升 Q%，最多 R%」
// （15021502/05/08/10/18）：开局传 includeLostHP=false 初始化基础反击率，受击传 true 按当前损失生命刷新。
func t296RefreshCounterRateForSkillLocked(victim *CombatFighter, sk *CombatSkill, includeLostHP bool) {
	var e *CombatEngine
	e.t296RefreshCounterRateForSkillWithEngineLocked(victim, sk, includeLostHP)
}

func (e *CombatEngine) t296RefreshCounterRateForSkillWithEngineLocked(victim *CombatFighter, sk *CombatSkill, includeLostHP bool) {
	if victim == nil || sk == nil || sk.SkillLevel <= 0 || sk.OverviewID <= 0 {
		return
	}
	ov, lv := sk.OverviewID, sk.SkillLevel
	m, ok := e.t12MatchLocked(ov, lv, reT296CounterRateBase)
	if !ok {
		return
	}
	ms, ok2 := e.t12MatchLocked(ov, lv, reT296CounterRateStep)
	if !ok2 {
		return
	}
	base := parseT12Int(m[1], 0)
	if base <= 0 {
		return
	}
	if !includeLostHP {
		if victim.T114CounterBonus < base*100 {
			victim.T114CounterBonus = base * 100
		}
		return
	}
	per := parseT12Int(ms[1], 0)
	step := parseT12Int(ms[2], 0)
	capV := parseT12Int(ms[3], 0)
	if per > 0 && step > 0 && victim.MaxHP > 0 {
		lostPct := int32(0)
		if victim.HP < victim.MaxHP {
			lostPct = (victim.MaxHP - victim.HP) * 100 / victim.MaxHP
		}
		add := (lostPct / per) * step
		if add > capV {
			add = capV
		}
		// Counter 以 1/10000 为单位（t60QueueCounterLocked 用 /100 得百分比）。
		victim.T114CounterBonus = (base + add) * 100
	}
}
