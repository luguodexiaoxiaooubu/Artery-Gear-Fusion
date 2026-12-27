package combat

import (
	"regexp"

	"server/config"
)

// t114 kill 批：t109 逐句核销确认的击杀触发缺口（RULE_CONSUMER_AUDIT v2 + 探针复核）。
// 证据口径：全部数值/目标/次数取自 I18n 原文逐级解析（t12Match/t12MatchInt），
// 状态绑定走 Desc2 通道（t47NamedSpecs），追击走 t35RunExtraLocked 真实追加施放。
// 挂载点（共享文件窄钩，由合并且保留）：
//   - t47KillFamilyLocked 尾部 += e.t114KillFamilyExtraLocked(actor, sk, kills, res)
//   - onUnitDiedLocked 尾部 += e.t114OnAnyUnitDownLocked(dying)
//   - resolveFatalOutcomeLocked 入口 += if e.t114LethalReturnLocked(f) { return }
//   - resolveFatalOutcomeLocked 5002 分支门控 += && !f.T114CoreBroken（G19）

var (
	reT114SoulPush = regexp.MustCompile("\u6709\u654c\u65b9\u76ee\u6807\u6b7b\u4ea1\u65f6\uff0c\u63a8\u8fdb\u81ea\u8eab\u884c\u52a8\u6761\\s*(\\d+)%")
)

var t114BaiWuKillers = map[int32]bool{
	15009703: true, 15009704: true, 15009793: true,
}

var t114KingSwordKillers = map[int32]bool{
	15000203: true, 15000204: true,
	15000211: true, 15000212: true, 15000213: true, 15000214: true,
	// HERO-P0-08: 死亡苏利尔专武 S3（EW+10/+20/+30）「被该技能击败的目标无法复活」，
	// 必须在 finishDeathLocked 之前置位 T114CoreBroken 阻断 5002 急救复活。
	15010212: true, 15010213: true, 15010214: true,
}

// t114LethalReturnFamily carries every S2 variant whose unmasked text contains the
// same fatal-return clause. 418/420 remain separate return-grant carriers.
var t114LethalReturnFamily = []int32{15000402, 15000405, 15000406, 15000407, 15000408, 15000409, 15000410}

const (
	t114StampLethal int32 = 1
	t114StampGuts   int32 = 2
	t114StampHitCD  int32 = 5
	t114StampGamble int32 = 7
)

var (
	reT114ReturnHP   = regexp.MustCompile("\u4ee5\u81ea\u8eab\\s*(\\d+)\\s*%\\s*\u6700\u5927\u751f\u547d\u503c")
	reT114ReturnPush = regexp.MustCompile("\u63a8\u8fdb\u81ea\u8eab\\s*(\\d+)%?\\s*\u884c\u52a8\u6761")
)

func t114StampOK(f *CombatFighter, key int32, interval int32, round int32) bool {
	if f == nil {
		return false
	}
	if f.T114Stamps == nil {
		return true
	}
	last, ok := f.T114Stamps[key]
	if !ok {
		return true
	}
	return round-last >= interval
}

func t114StampSet(f *CombatFighter, key int32, round int32) {
	if f == nil {
		return
	}
	if f.T114Stamps == nil {
		f.T114Stamps = map[int32]int32{}
	}
	f.T114Stamps[key] = round
}

func (e *CombatEngine) currentCastResultLocked() *SkillExecutionResult {
	if e == nil || e.skillFWLive == nil || e.skillFWLive.currentResult == nil {
		return nil
	}
	cur := e.skillFWLive.currentResult
	if cur.Native != nil {
		return cur.Native
	}
	if ctx, ok := cur.Plan.Context.(*skillFWLiveCastContext); ok && ctx != nil {
		return ctx.res
	}
	return nil
}

func (e *CombatEngine) t114LethalReturnLocked(f *CombatFighter) bool {
	if e == nil || e.passivesDisabled || f == nil || f.HP > 0 || !f.IsDead {
		return false
	}
	// HERO-P0-03: 致命「回归战场」属复活被动，受被动封禁(5114)、核心破坏与敌方〈复归禁止〉约束。
	if e.fighterHasPassiveLockLocked(f) || f.T114CoreBroken || e.enemyHasReviveBanLocked(f.Side) {
		return false
	}
	holder := t114HolderSkill(f, t114LethalReturnFamily)
	if holder == nil {
		return false
	}
	if !t114StampOK(f, t114StampLethal, 6, e.Round) {
		return false
	}
	if mgr := config.GetConfigManager(); mgr != nil {
		if ov, ok := mgr.GetSkillOverview(holder.OverviewID); ok && ov != nil && !ov.TextLevelLegal(holder.SkillLevel) {
			t97LogOnce("t114-nio-illegal-lv:"+itoa32(holder.OverviewID)+":"+itoa32(holder.SkillLevel),
				"[Combat] t114LethalReturnLocked illegal skill level")
			return false
		}
	}
	hpPct, ok := h2MatchIntExact(holder.OverviewID, holder.SkillLevel, reT114ReturnHP)
	if !ok || hpPct <= 0 || hpPct > 100 {
		return false
	}
	hp := int32(int64(f.EffectiveMaxHP()) * int64(hpPct) / 100)
	if hp < 1 {
		hp = 1
	}
	e.resetRevivedFighterLocked(f, hp)
	e.wbFieldRuleOnReviveLocked(f)
	if pct, ok := h2MatchIntExact(holder.OverviewID, holder.SkillLevel, reT114ReturnPush); ok && pct > 0 && pct <= 100 {
		e.addProceedingLocked(f, float32(pct)/100.0)
	}
	e.t47AddEnergyLocked(f, 100)
	res := e.currentCastResultLocked()
	resetCD := false
	for _, ov := range []int32{15000402, 15000405, 15000406, 15000407, 15000408, 15000409, 15000410, 15000403, 15000404} {
		if sk := t12SkillByOverview(f, ov); sk != nil && sk.CurrentCD > 0 {
			sk.CurrentCD = 0
			resetCD = true
			if res != nil {
				e.t47PushCDUpdateLocked(f, sk, res)
			}
		}
	}
	if resetCD {
		f.SkillListPb = BuildSkillListPb(f, e.Players, e.Enemies)
	}
	t114StampSet(f, t114StampLethal, e.Round)
	// t226：15000418/420「因〈海妖莺歌〉的被动效果回归战场时，在自身下回合开始时…授予」。
	// 在同一处回归上打一次性标记（不新造事件、不默认复活），由 t226ReturnGrantLocked 在
	// 自身回合开始时结算；未持有 418/420 的单位不置位。
	if t226ReturnProbOK(f) {
		f.T226ReturnPending = true
		f.T226ReturnRound = e.Round
	}
	// t409：15000408/409/410（同槽「海妖莺歌」RANK 形态，逐级文本同为「并在自身下回合开始时，
	// 分别有 N% 的概率为自身赋予〈攻击力上升〉和〈暴击伤害上升〉，持续 2 回合」）在**真实致命回归**
	// 时打一次性自身下回合标记；判定按持有者自身文本，不写死 409 一个 id（410 RANK6 为 50%）。
	// 标记值 = 引擎回合序 e.roundStartTurnID（不按全局 e.Round 猜，见 return_start 文件的时点口径）。
	if _, ok := t409ReturnClauseSkill(f); ok {
		t114StampSet(f, t114StampGamble, int32(e.roundStartTurnID))
	}
	return true
}

func t114HolderSkill(actor *CombatFighter, ids []int32) *CombatSkill {
	if actor == nil {
		return nil
	}
	for _, ov := range ids {
		if sk := t12SkillByOverview(actor, ov); sk != nil {
			return sk
		}
	}
	return nil
}

var t114SoulCollectIDs = []int32{15001302, 15001304, 15001311, 15001312, 15001313, 15001314}

var t114SoulPushIDs = []int32{15001304, 15001311, 15001312, 15001313, 15001314}

func (e *CombatEngine) t114KillFamilyExtraLocked(actor *CombatFighter, sk *CombatSkill, kills int, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || kills <= 0 || actor.IsDead {
		return
	}
	e.t114KillSoulCollectLocked(actor, sk)
	e.t114KillNamedLocked(actor, sk, res)
}

func (e *CombatEngine) t114KillSoulCollectLocked(actor *CombatFighter, sk *CombatSkill) {
	holder := t114HolderSkill(actor, t114SoulCollectIDs)
	if holder == nil {
		return
	}
	for _, sp := range t47NamedSpecs(holder.OverviewID, holder.SkillLevel, "\u653b\u51fb\u529b\u4e0a\u5347") {
		spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(holder.OverviewID, holder.SkillLevel, sp.Duration))
		if spec == nil {
			continue
		}
		spec.Label = "t114:kill:" + itoa32(holder.OverviewID)
		spec.SourceSide = actor.Side
		spec.SourcePos = actor.Position
		e.applyBuffLocked(actor.Side, actor.Position, spec)
	}
	slot := t47SlotOfSkill(actor, holder.OverviewID)
	if slot == 0 {
		return
	}
	// 灵魂收集追击不是“把被动槽位当普通攻击碰一下”：用原文构造的具名
	// 技能 profile（dkSoulChaseProfile：全体敌方/原文倍率/速度加成载体/
	// 313-314 暴伤由 dkSoulCritBonus 在暴击乘区落实）经共享 t35 队列
	// 真实施放；skill 非空时 drain 走 executeSkillWithOverrideLocked。
	chase := dkSoulChaseProfile(holder)
	if chase == nil {
		return
	}
	target := e.t35FirstLivingEnemyLocked(actor)
	if target == nil {
		return
	}
	e.t35RunExtraLocked(t35ExtraReq{
		actor: actor.ID, actorRef: t35ActorRefForEngineLocked(e, actor), actorRefRequired: true, slot: slot, targetPos: target.Position,
		key:   t35EventKey("soul-collect", actor.ID, holder.OverviewID),
		skill: chase,
	})
}

// t114MarkCoreBreakLocked 在伤害落地致死点调用（主伤害循环内，finishDeathLocked
// 之前）：国王与水晶剑族造成本次击杀 ⇒ 标记目标，压制后续一切复活（G19）。
func (e *CombatEngine) t114MarkCoreBreakLocked(sk *CombatSkill, target *CombatFighter) {
	if e == nil || sk == nil || target == nil {
		return
	}
	if t114KingSwordKillers[sk.OverviewID] {
		target.T114CoreBroken = true
	}
}

func (e *CombatEngine) t114KillNamedLocked(actor *CombatFighter, sk *CombatSkill, res *SkillExecutionResult) {
	if e == nil || actor == nil || sk == nil || res == nil {
		return
	}
	if t114BaiWuKillers[sk.OverviewID] {
		if holder := t12SkillByOverview(actor, 15009704); holder != nil {
			for _, sp := range t47NamedSpecs(holder.OverviewID, holder.SkillLevel, "\u653b\u51fb\u529b\u4e0b\u964d") {
				for _, foe := range e.t47LivingFoesLocked(actor) {
					spec := BuffSpecFromConfig(sp.StateID, t47DurationFor(holder.OverviewID, holder.SkillLevel, sp.Duration))
					if spec == nil {
						continue
					}
					spec.Label = "t114:kill:15009704"
					spec.SourceSide = actor.Side
					spec.SourcePos = actor.Position
					e.applyBuffLocked(foe.Side, foe.Position, spec)
				}
			}
		}
	}
	_ = res
}

func (e *CombatEngine) t114OnAnyUnitDownLocked(dying *CombatFighter) {
	if e == nil || dying == nil || !dying.IsDead {
		return
	}
	var curRes *SkillFWLiveResult
	if e.skillFWLive != nil {
		curRes = e.skillFWLive.currentResult
	}
	e.eachFighterLocked(func(f *CombatFighter) {
		if f == nil || f.IsDead || f.Side == dying.Side {
			return
		}
		for _, ov := range t114SoulPushIDs {
			if sk := t12SkillByOverview(f, ov); sk != nil {
				if pct, ok := t12MatchInt(ov, sk.SkillLevel, reT114SoulPush); ok && pct > 0 && pct <= 100 {
					// 自身常规回合击杀目标时，t114OnAnyUnitDownLocked 运行于行动条清零（Proceeding=0）之前；
					// 若直接写 Proceeding 会被清零吞掉，改暂存至 PendingSelfGauge 在清零后补回。
					// 队友击杀、额外行动或额外回合不执行清零，仍立即写入。
					if curRes != nil && !curRes.SelfGaugeResetDone &&
						!curRes.Request.CastInput.isExtraCast() &&
						curRes.Request.Actor == e.SkillFWLiveLocked().ActorLocked(f) &&
						!e.isCurrentExtraTurnActorLocked(f) {
						curRes.PendingSelfGauge += int64(pct) * 10
						curRes.PendingSelfGaugeActor = curRes.Request.Actor
					} else {
						e.addProceedingLocked(f, float32(pct)/100.0)
					}
				}
			}
		}
	})
}
