package combat

// t64：把 t60 的 COUNTER/ADDITION 从“演出伤害数字”接入真实护盾→HP→死亡链。
// 仍使用 t60 的 text-derived 触发/选人/伤害；不重新扩大规则。

import (
	"sort"

	"google.golang.org/protobuf/proto"

	"server/pb"
)

// t64ApplyAuxDamageLocked 与 MAIN 主伤害的护盾/HP/死亡语义同源，但不递归触发
// t52/t60/t61 的任何攻击后钩子。返回实际造成的 HP 损失。
//
// BUG-WIRE-06：本函数专供非 t60 路径的直接追加/反射/回合开始固定伤害（attacked_events_t296.go
// S7/S8、turn_start_f8_impl.go:628；t60TakeStagesSettledLocked 走 t64ApplyAuxDamageWithTypeLocked）。
// 这些调用点没有独立 CombatStageDataBag，因此在此统一通过 51999003 (beInfluence=2)
// 同步真实扣盾/扣血；致死时按段内/回合边界分别入队死亡列表，避免客户端出现幽灵活人。
func (e *CombatEngine) t64ApplyAuxDamageLocked(actor, target *CombatFighter, dmg int32) int32 {
	if e == nil || target == nil {
		return 0
	}
	wasDead := target.IsDead
	lifeBefore := target.Life
	hpLoss, shieldAbsorb, _ := e.t64ApplyAuxDamageDetailLocked(actor, target, dmg, false)
	totalApplied := hpLoss + shieldAbsorb
	if totalApplied <= 0 {
		return hpLoss
	}
	wireHP := target.HP
	wireShield := target.Shield
	if !target.IsDead && target.Life != lifeBefore {
		// changeTarget 转阶段：旧血条归零，新形态随 patchlist 重建（与 buff_tick.go:116 同口径）
		wireHP = 0
		wireShield = 0
	}
	e.queueBuffEffectLocked(buffEffectWire{
		Side:     string(target.Side),
		Pos:      target.Position,
		EffectID: genericHPCostBuffEffectID,
		Param1:   float32(totalApplied),
		Param2:   float32(wireHP),
		Param3:   float32(wireShield),
	})
	if !wasDead && target.IsDead {
		if e.inStage {
			if curRes := e.currentCastResultLocked(); curRes != nil {
				dup := false
				for _, d := range curRes.DeadUnits {
					if d.Side == target.Side && d.Pos == target.Position {
						dup = true
						break
					}
				}
				if !dup {
					curRes.DeadUnits = append(curRes.DeadUnits, DeadUnit{Side: target.Side, Pos: target.Position})
				}
				curRes.AllEnemiesDead = e.checkVictoryLocked()
			} else {
				e.recordBoundaryDeathLocked(target)
			}
		} else {
			e.recordBoundaryDeathLocked(target)
		}
	}
	return hpLoss
}

// t64ApplyAuxDamageDetailLocked 返回 (hpLoss, shieldAbsorb, dodged)。
// checkDodge=true 用于反击/援助/追击等攻击段（支持必闪 5052/5054）；固定伤害可传 false。
func (e *CombatEngine) t64ApplyAuxDamageDetailLocked(actor, target *CombatFighter, dmg int32, checkDodge bool) (int32, int32, bool) {
	return e.t64ApplyAuxDamageWithTypeLocked(actor, target, dmg, DmgTypeOrdinary, checkDodge)
}

func (e *CombatEngine) t64ApplyAuxDamageWithTypeLocked(actor, target *CombatFighter, dmg, dmgType int32, checkDodge bool) (int32, int32, bool) {
	if e == nil || target == nil || target.IsDead || dmg <= 0 {
		return 0, 0, false
	}
	if dmgType <= 0 {
		dmgType = DmgTypeOrdinary
	}
	if e.supportDamageImmuneLocked(target) {
		return 0, 0, false
	}
	if e.damageNullifiedLocked(target) {
		return 0, 0, false
	}
	// Phase1B P1-8：反击/援助/追击段接入必定闪避（5052/5054），无敌优先不消耗必闪。
	if checkDodge {
		_, markedHit := e.buffStateInfluenceLocked(target, IsMarkInfluence)
		if !markedHit {
			if _, dodged := e.guaranteedDodgeInfluenceLocked(target); dodged && e.consumeGuaranteedDodgeLocked(target) {
				damageTrace{
					Engine: e, Source: "aux", Actor: actor, Target: target,
					DmgType: DmgTypeDodge, Dodged: true,
					HpBefore: target.HP, HpAfter: target.HP,
				}.emit()
				return 0, 0, true
			}
		}
	}
	if capped, applied := e.t54CapIncomingHitLocked(target, dmg); applied {
		dmg = capped
	}
	shieldAbsorb, dmg := e.absorbShieldLocked(target, dmg, "aux")
	if dmg <= 0 {
		if shieldAbsorb > 0 {
			damageTrace{
				Engine: e, Source: "aux", Actor: actor, Target: target,
				DmgType: dmgType, ShieldAbsorb: shieldAbsorb,
				HpBefore: target.HP, HpAfter: target.HP,
			}.emit()
		}
		return 0, shieldAbsorb, false
	}
	hpBefore := target.HP
	lifeBefore := target.Life
	target.HP = settleDamage(target.HP, dmg).After
	if target.HP == 0 {
		wasAlive := !target.IsDead
		target.IsDead = true
		counted := e.registerKillLocked(target, wasAlive)
		e.finishDeathLocked(target, wasAlive, counted)
		if !target.IsDead && target.Life == lifeBefore {
			// B18: aux/counter/chase 致死触发 5004 不屈或 wave2NpBLethalMorphProtectLocked 钳在 HP=1 时，
			// 立刻触发对应 Boss 变身，避免绕过 OnAttackedHit 导致 1-HP 软锁。
			e.wave2NpBCheckLethalProtectMorphLocked(target, actor, e.currentCastResultLocked())
		}
	}
	hpAfterForLoss := target.HP
	if !target.IsDead && target.Life != lifeBefore {
		// B15: changeTarget 转阶段：旧血条全部归零，不能用新形态满血反减产生负 hpLoss
		// （否则 t64ApplyAuxDamageLocked 跳过 51999003，t60TakeStagesSettledLocked 丢弃整段追击/反击 stage）。
		hpAfterForLoss = 0
	}
	hpLoss := hpBefore - hpAfterForLoss
	if hpLoss < 0 {
		// 致死触发免死变身/急救回血导致 target.HP > hpBefore 时，仍应返回正数旧血条压血量。
		hpLoss = hpBefore
	}
	damageTrace{
		Engine: e, Source: "aux", Actor: actor, Target: target,
		DmgType: dmgType, ShieldAbsorb: shieldAbsorb,
		HpBefore: hpBefore, HpAfter: hpAfterForLoss,
	}.emit()
	return hpLoss, shieldAbsorb, false
}

// t60TakeStagesSettledLocked 按 COUNTER(3) → ADDITION(4) 顺序消费 t60 队列，
// 真正扣护盾/HP/死亡，再生成带 deathlist 的 6018 stage。死亡会跳过后续目标失效段。
func (e *CombatEngine) t60TakeStagesSettledLocked(res *SkillExecutionResult) []*pb.CombatStageDataBag {
	if e == nil || len(e.t60Actions) == 0 {
		return nil
	}
	actions := append([]t60Action(nil), e.t60Actions...)
	e.t60Actions = nil
	sort.SliceStable(actions, func(i, j int) bool { return actions[i].Stageparam < actions[j].Stageparam })

	out := make([]*pb.CombatStageDataBag, 0, len(actions))
	var activeBatchKey string
	var activeStage *pb.CombatStageDataBag
	for i := range actions {
		a := &actions[i]
		dmgType := a.damageType()
		actor := e.fighterLocked(a.ActorSide, a.ActorPos)
		target := e.fighterLocked(a.TargetSide, a.TargetPos)
		if actor == nil || actor.IsDead || target == nil || target.IsDead {
			continue // 前一段已打死行动者/目标：本段失效，不生成假包
		}
		lifeBefore := target.Life
		hpLoss, shieldAbsorb, dodged := e.t64ApplyAuxDamageWithTypeLocked(actor, target, a.DamageValue, dmgType, true)
		if dodged {
			a.DmgType = DmgTypeDodge
			a.DamageValue = 0
			a.FinalHp = target.HP
			a.FinalShield = target.Shield
		} else {
			// Phase1B P1-8：护盾全吸（shieldAbsorb>0 && hpLoss==0）时不得丢弃 stage，
			// 必须正常下发并带扣盾后的 FinalShield，否则客户端护盾条与服务端脱节。
			totalApplied := hpLoss + shieldAbsorb
			if totalApplied <= 0 {
				continue
			}
			a.DamageValue = totalApplied
			a.FinalHp = target.HP
			a.FinalShield = target.Shield
			if !target.IsDead && target.Life != lifeBefore {
				a.FinalHp = 0
				a.FinalShield = 0
			}
			if target.IsDead {
				a.DeathList = append(a.DeathList, DeadUnit{Side: target.Side, Pos: target.Position})
			}
		}

		stage := t64StageFromAction(e, *a)
		if a.BatchKey == "" {
			activeBatchKey = ""
			activeStage = nil
			out = append(out, stage)
			continue
		}
		if activeStage != nil && a.BatchKey == activeBatchKey && t64CanMergeStage(activeStage, stage) {
			t64MergeStageInto(activeStage, stage)
			continue
		}
		activeBatchKey = a.BatchKey
		activeStage = stage
		t64DedupeDeathList(activeStage)
		out = append(out, stage)
	}
	if res != nil {
		res.AllEnemiesDead = e.checkVictoryLocked()
	}
	return out
}

func t64CanMergeStage(dst, src *pb.CombatStageDataBag) bool {
	if dst == nil || src == nil {
		return false
	}
	return dst.GetStageparam() == src.GetStageparam() &&
		dst.GetActside() == src.GetActside() &&
		dst.GetActpos() == src.GetActpos() &&
		dst.GetSkillsumid() == src.GetSkillsumid() &&
		dst.GetSkillbranchid() == src.GetSkillbranchid() &&
		dst.GetSkillovid() == src.GetSkillovid()
}

func t64MergeStageInto(dst, src *pb.CombatStageDataBag) {
	if dst == nil || src == nil {
		return
	}
	for _, tgt := range src.Targetlist {
		if tgt == nil {
			continue
		}
		tgt.MainTarget = proto.Bool(false)
		dst.Targetlist = append(dst.Targetlist, tgt)
	}
	if len(src.Deathlist) > 0 {
		dst.Deathlist = append(dst.Deathlist, src.Deathlist...)
	}
	t64DedupeDeathList(dst)
	if len(src.Alivelist) > 0 {
		type unitKey struct {
			side string
			pos  int32
		}
		seenAlive := make(map[unitKey]struct{}, len(dst.Alivelist))
		for _, u := range dst.Alivelist {
			if u != nil {
				seenAlive[unitKey{side: u.GetSide(), pos: u.GetPos()}] = struct{}{}
			}
		}
		for _, u := range src.Alivelist {
			if u == nil {
				continue
			}
			k := unitKey{side: u.GetSide(), pos: u.GetPos()}
			if _, ok := seenAlive[k]; ok {
				continue
			}
			seenAlive[k] = struct{}{}
			dst.Alivelist = append(dst.Alivelist, u)
		}
	}
	if len(src.Postbe) > 0 {
		dst.Postbe = append(dst.Postbe, src.Postbe...)
	}
	if len(src.Postbs) > 0 {
		type bsKey struct {
			side string
			pos  int32
		}
		byUnit := make(map[bsKey]*pb.UnitBuffStateDataBag, len(dst.Postbs))
		for _, bs := range dst.Postbs {
			if bs != nil {
				byUnit[bsKey{side: bs.GetSide(), pos: bs.GetPos()}] = bs
			}
		}
		for _, bs := range src.Postbs {
			if bs == nil {
				continue
			}
			k := bsKey{side: bs.GetSide(), pos: bs.GetPos()}
			if existing := byUnit[k]; existing != nil {
				existing.Bufflist = append(existing.Bufflist, bs.Bufflist...)
				continue
			}
			byUnit[k] = bs
			dst.Postbs = append(dst.Postbs, bs)
		}
	}
}

func t64DedupeDeathList(stage *pb.CombatStageDataBag) {
	if stage == nil || len(stage.Deathlist) <= 1 {
		return
	}
	type deathKey struct {
		side string
		pos  int32
	}
	seen := make(map[deathKey]struct{}, len(stage.Deathlist))
	deduped := stage.Deathlist[:0]
	for _, d := range stage.Deathlist {
		if d == nil {
			continue
		}
		k := deathKey{side: d.GetSide(), pos: d.GetPos()}
		if _, ok := seen[k]; ok {
			continue
		}
		seen[k] = struct{}{}
		deduped = append(deduped, d)
	}
	stage.Deathlist = deduped
}

func t64StageFromAction(e *CombatEngine, a t60Action) *pb.CombatStageDataBag {
	var death []*pb.CombatDeathDataBag
	for _, d := range a.DeathList {
		death = append(death, &pb.CombatDeathDataBag{
			Side: proto.String(string(d.Side)),
			Pos:  proto.Int32(d.Pos),
		})
	}
	return &pb.CombatStageDataBag{
		Stageparam:    proto.Int32(a.Stageparam),
		Actside:       proto.String(string(a.ActorSide)),
		Actpos:        proto.Int32(a.ActorPos),
		Skillsumid:    proto.Int32(a.SkillSumID),
		Skillbranchid: proto.Int32(a.SkillBranchID),
		Skillovid:     proto.Int32(a.SkillOvID),
		// #25（B6-T1）：t64 辅助舞台不参与「援护格挡」换位演出，
		// OrigenIndex 恒等于 PosIndex（换位白名单只认 MAIN，见 guardSwapOriginForStageLocked）。
		Targetlist: []*pb.TargetUnitDataBag{{
			DmgType:     proto.Int32(a.damageType()),
			FinalValue:  proto.Int32(a.DamageValue),
			PosIndex:    proto.Int32(a.TargetPos),
			FinalHp:     proto.Int32(a.FinalHp),
			NumSide:     proto.String(string(a.TargetSide)),
			FinalShield: proto.Int32(a.FinalShield),
			MainTarget:  proto.Bool(true),
			OrigenIndex: proto.Int32(a.TargetPos),
		}},
		Deathlist:    death,
		Alivelist:    []*pb.CombatUnitDataBag{},
		Battleid:     proto.Int32(e.BattleID),
		Waveindex:    proto.Int32(e.Wave),
		Supportparam: proto.Int32(0),
		Supportpt:    proto.Int32(e.supportPt),
		Actorcp:      proto.Int32(e.cpOfLocked(a.ActorSide, a.ActorPos)),
	}
}
