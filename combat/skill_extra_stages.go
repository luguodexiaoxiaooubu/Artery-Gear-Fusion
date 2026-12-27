package combat

import (
	"log"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/pb"
)

func (e *CombatEngine) previewExtraSkillLocked(actor *CombatFighter, req t35ExtraReq) *CombatSkill {
	if actor == nil {
		return nil
	}
	if req.skill != nil {
		return req.skill
	}
	if sk, ok := actor.Skills[req.slot]; ok && sk != nil {
		return sk
	}
	for _, s := range actor.Skills {
		if s != nil && s.OverviewID == req.slot {
			return s
		}
	}
	if req.slot > 10000000 {
		if cfgMgr := config.GetConfigManager(); cfgMgr != nil {
			if rs := cfgMgr.ResolveSkill(req.slot, 1); rs != nil {
				return skillFromResolved(rs)
			}
		}
	}
	return ChooseSkillFor(actor)
}

func (e *CombatEngine) sanitizeExtraTargetPosLocked(actor *CombatFighter, sk *CombatSkill, targetPos int32) (int32, bool) {
	if e == nil || actor == nil || sk == nil {
		return targetPos, true
	}
	if sk.BoxType == 1 {
		living := e.t35FirstLivingEnemyLocked(actor)
		if living == nil {
			return 0, false
		}
		foePool := TargetPoolForBoxType(1, actor.Side, e.Players, e.Enemies)
		if !t35IsAlive(foePool[targetPos]) {
			targetPos = living.Position
		}
		return targetPos, true
	}
	if IsSpecialSkillType(sk.SkillType) {
		return targetPos, true
	}
	if IsSelfOnlySkill(sk) {
		return actor.Position, true
	}
	if ExcludesSelfAllySkill(sk) {
		allyPool := TargetPoolForSkill(sk, actor.Side, actor.Position, e.Players, e.Enemies)
		if targetPos == actor.Position || !t35IsAlive(allyPool[targetPos]) {
			if positions := SortedAlivePositions(allyPool); len(positions) > 0 {
				targetPos = positions[0]
			} else {
				targetPos = 0
			}
		}
		return targetPos, true
	}
	allyPool := TargetPoolForBoxType(sk.BoxType, actor.Side, e.Players, e.Enemies)
	if !t35IsAlive(allyPool[targetPos]) {
		if t35IsAlive(allyPool[actor.Position]) {
			targetPos = actor.Position
		} else if positions := SortedAlivePositions(allyPool); len(positions) > 0 {
			targetPos = positions[0]
		}
	}
	return targetPos, true
}

func (e *CombatEngine) isAttackExtraResultLocked(previewSk *CombatSkill, res *SkillExecutionResult) bool {
	if res == nil {
		return false
	}
	if previewSk != nil {
		return previewSk.BoxType == 1 && !previewSk.Heals && !IsSpecialSkillType(previewSk.SkillType)
	}
	if mgr := config.GetConfigManager(); mgr != nil && res.SkillSumID > 0 {
		if sum, ok := mgr.GetSkillSum(res.SkillSumID); ok && sum != nil {
			return sum.BoxType == 1 && !IsSpecialSkillType(sum.SkillType)
		}
	}
	return false
}

func extraStageHasFriendlyChangesLocked(actorSide UnitSide, postEffects []buffEffectWire, stageAppliances, beforeApplications map[BuffApplicationKey]struct{}) bool {
	for _, eff := range postEffects {
		if eff.Side == string(actorSide) {
			return true
		}
	}
	for key := range stageAppliances {
		if _, existed := beforeApplications[key]; !existed && key.TargetSide == actorSide {
			return true
		}
	}
	return false
}

// These follow-ups resolve in the current cast, even during an active FIFO
// drain. Re-queuing them could merge distinct attempts or delay their effects.
func (e *CombatEngine) executeImmediateFollowUpLocked(actor *CombatFighter, ref SkillFWActorRef, slot, targetPos int32) *SkillExecutionResult {
	if actor == nil || ref == (SkillFWActorRef{}) {
		return nil
	}
	if live, ok := e.SkillFWLiveLocked().LiveActorRefLocked(actor); !ok || live != ref {
		return nil
	}
	return e.executeExtraSkillStageLocked(t35ExtraReq{
		actor: actor.ID, actorRef: ref, actorRefRequired: true, slot: slot, targetPos: targetPos, stageparam: 4,
	})
}

// executeExtraSkillStageLocked preserves the enclosing cast while settling one extra action.
// The returned stage contains settled HP values; publishing it never applies damage again.
func (e *CombatEngine) executeExtraSkillStageLocked(req t35ExtraReq) *SkillExecutionResult {
	actor, actorOK := e.t35ResolveExtraActorLocked(req)
	if !actorOK {
		return nil
	}
	if req.awake16004Holder != nil {
		holder, target := req.awake16004Holder, req.awake16004Target
		holderValid := actor == holder && t35IsAlive(holder)
		targetValid := t35IsAlive(target) && e.fighterByID(target.ID) == target
		if req.actorRef != (SkillFWActorRef{}) {
			targetRef, targetOK := e.SkillFWLiveLocked().LiveActorRefLocked(target)
			targetValid = targetOK && targetRef != (SkillFWActorRef{}) && t35IsAlive(target)
		}
		if !holderValid || !targetValid || holder.Side == target.Side || !t296Awake16004Ready(holder, req.skill) {
			return nil
		}
	}
	previewSk := e.previewExtraSkillLocked(actor, req)
	sanitizedPos, canCast := e.sanitizeExtraTargetPosLocked(actor, previewSk, req.targetPos)
	if !canCast {
		log.Printf("[COMBAT] 跳过无存活目标的攻击型追加施放 battleId=%d side=%s pos=%d slot=%d",
			e.BattleID, actor.Side, actor.Position, req.slot)
		return nil
	}
	req.targetPos = sanitizedPos

	parentResult := e.LastSkillRes
	parentPreEffects, parentPostEffects := e.stagePreEffects, e.stagePostEffects
	parentPreStates, parentPostStates := e.stagePreStates, e.stagePostStates
	parentApplications := e.stageStateAppliances
	_, beforeApplications := e.buffStateBagsWithAppliancesLocked(true, parentApplications)
	parentSpawned, parentTarget := e.stageSpawned, e.curTargetPos
	parentActor, parentState, parentInStage := e.CurrentActor, e.State, e.inStage
	parentSuppressAssist := e.t125SuppressAssist
	parentExecutingCounter, parentExecutingAssist, parentDamageOnlyCast := e.executingCounter, e.executingAssist, e.damageOnlyCast
	stHA := e.heroAuditStateLocked()
	parentStageParam := stHA.extraActionStageParam
	effStageParam := req.stageparam
	if effStageParam == 0 {
		if req.counter {
			effStageParam = 3
		} else {
			effStageParam = 4
		}
	}
	stHA.extraActionStageParam = effStageParam
	e.executingCounter = parentExecutingCounter || req.counter
	if req.counter {
		e.executingAssist = false
	}
	e.damageOnlyCast = req.damageOnly
	defer func() {
		stHA.extraActionStageParam = parentStageParam
		e.executingCounter, e.executingAssist, e.damageOnlyCast = parentExecutingCounter, parentExecutingAssist, parentDamageOnlyCast
		e.LastSkillRes = parentResult
		e.stagePreEffects, e.stagePostEffects = parentPreEffects, parentPostEffects
		e.stagePreStates, e.stagePostStates = parentPreStates, parentPostStates
		e.stageStateAppliances = parentApplications
		e.stageSpawned, e.curTargetPos = parentSpawned, parentTarget
		e.CurrentActor, e.State, e.inStage = parentActor, parentState, parentInStage
		e.t125SuppressAssist = parentSuppressAssist
	}()
	e.stagePreEffects = nil
	e.stagePostEffects = nil
	e.stagePreStates = nil
	e.stagePostStates = nil
	e.stageStateAppliances = nil
	e.stageSpawned = nil

	input := SkillFWLiveCastInput{
		ActorID: req.actor, SkillIndex: req.slot, TargetPosition: req.targetPos,
		Extra: true, ExtraPaysEnergy: req.spendEnergy, Override: req.skill,
	}
	var res *SkillExecutionResult
	func() {
		if req.t272ForceShock100 {
			defer e.t272EnterForceShock100()()
		}
		if req.actorRef != (SkillFWActorRef{}) {
			res = e.executeSkillInputForActorLocked(actor, input)
		} else {
			res = e.executeSkillInputLocked(input)
		}
	}()
	if res != nil && res.ErrorCode == 0 {
		if req.counter {
			e.bossAuditOnAnyCounterExecutedLocked()
		}
		if holder := req.awake16004Holder; holder != nil {
			live := holder.Skills[req.slot]
			if live == req.skill {
				live.CurrentCD = live.Cooldown
				if entry := buildCdlistEntry(holder, live, e.Players, e.Enemies); entry != nil {
					e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, entry)
				}
			}
		}
		stageparam := req.stageparam
		if stageparam == 0 {
			stageparam = 4 // ADDITION is the named-follow-up and assist channel.
		}
		if len(res.nestedPreEffects) > 0 && len(e.stagePreEffects) == 0 {
			e.stagePreEffects = res.nestedPreEffects
		}
		if len(res.nestedPreStates) > 0 && len(e.stagePreStates) == 0 {
			e.stagePreStates = res.nestedPreStates
		}
		if len(res.nestedPostEffects) > 0 && len(e.stagePostEffects) == 0 {
			e.stagePostEffects = res.nestedPostEffects
		}
		if len(res.nestedStateAppliances) > 0 && len(e.stageStateAppliances) == 0 {
			e.stageStateAppliances = res.nestedStateAppliances
		}
		if len(res.nestedSpawned) > 0 && len(e.stageSpawned) == 0 {
			e.stageSpawned = res.nestedSpawned
		}
		emptyAttackStage := e.isAttackExtraResultLocked(previewSk, res) &&
			len(res.TargetHits) == 0 && len(res.ShareEchoes) == 0 &&
			len(e.stageSpawned) == 0 && len(res.DeadUnits) == 0 &&
			!extraStageHasFriendlyChangesLocked(actor.Side, e.stagePostEffects, e.stageStateAppliances, beforeApplications)
		if emptyAttackStage {
			log.Printf("[COMBAT] 拦截空攻击追加舞台 battleId=%d side=%s pos=%d ov=%d stageparam=%d",
				e.BattleID, res.ActorSide, res.ActorPos, res.SkillOvID, stageparam)
		} else {
			if !e.isProloguePresentationSuppressedLocked() {
				e.stagePostStates = e.buffStateBagsForLocked(true, beforeApplications)
			} else {
				e.stagePostStates = nil
			}
			if e.extraStageAppliances == nil {
				e.extraStageAppliances = make(map[BuffApplicationKey]struct{})
			}
			for key := range e.stageStateAppliances {
				if _, alreadyPresent := beforeApplications[key]; !alreadyPresent {
					e.extraStageAppliances[key] = struct{}{}
				}
			}
			backfillResultDisplayIDsLocked(actor, res)
			if res.SkillSumID <= 0 || res.SkillBranchID <= 0 {
				log.Printf("[COMBAT] 拦截缺失 Skillsumid/Skillbranchid 的追加舞台 battleId=%d side=%s pos=%d ov=%d sum=%d branch=%d stageparam=%d",
					e.BattleID, res.ActorSide, res.ActorPos, res.SkillOvID, res.SkillSumID, res.SkillBranchID, stageparam)
			} else {
				stage := e.extraResultStageLocked(res, stageparam)
				ensureStageMainTarget(stage)
				e.pendingExtraStages = append(e.pendingExtraStages, stage)
				e.pendingExtraCooldowns = append(e.pendingExtraCooldowns, res.CooldownUpdates...)
				if req.t272ForceShock100 {
					t272RecordFollowUp()
				}
				if parentApplications == nil {
					parentApplications = make(map[BuffApplicationKey]struct{})
				}
				for key := range e.stageStateAppliances {
					parentApplications[key] = struct{}{}
				}
			}
		}
	}

	return res
}

// resolveDisplaySkillSpec 查找技能真实展示所需的 SumID、BranchID、SkillPos 与单分支段表。
// 优先从施法单位自身同 OverviewID 技能读取，缺失时回退 config.GetConfigManager().ResolveSkill。
func resolveDisplaySkillSpec(actor *CombatFighter, ovID, lv int32) (sumID, branchID, skillPos int32, rates []float64) {
	if ovID <= 0 {
		return 0, 0, 0, nil
	}
	if actor != nil {
		var fallback *CombatSkill
		for _, owned := range actor.Skills {
			if owned == nil || owned.OverviewID != ovID || owned.SumID <= 0 || owned.BranchID <= 0 {
				continue
			}
			if lv <= 0 || owned.SkillLevel <= 0 || owned.SkillLevel == lv {
				return owned.SumID, owned.BranchID, owned.SkillPos, normalizedBranchRates(owned.SumID, owned.BranchID, owned.SumBranches, owned.Rates)
			}
			if fallback == nil {
				fallback = owned
			}
		}
		if fallback != nil {
			return fallback.SumID, fallback.BranchID, fallback.SkillPos, normalizedBranchRates(fallback.SumID, fallback.BranchID, fallback.SumBranches, fallback.Rates)
		}
	}
	mgr := config.GetConfigManager()
	if mgr == nil {
		return 0, 0, 0, nil
	}
	useLv := lv
	if useLv <= 0 {
		useLv = 1
	}
	rs := mgr.ResolveSkill(ovID, useLv)
	if rs == nil && useLv != 1 {
		rs = mgr.ResolveSkill(ovID, 1)
	}
	if rs == nil {
		return 0, 0, 0, nil
	}
	sumID, branchID, skillPos = rs.SumID, rs.BranchID, rs.SkillPos
	if (sumID <= 0 || branchID <= 0) && len(rs.SumBranches) > 0 {
		for _, br := range rs.SumBranches {
			if br.SumID > 0 && br.BranchID > 0 {
				sumID, branchID = br.SumID, br.BranchID
				break
			}
		}
	}
	return sumID, branchID, skillPos, normalizedBranchRates(sumID, branchID, rs.SumBranches, rs.Rates)
}

func normalizedBranchRates(sumID, branchID int32, branches []config.ResolvedSkillBranch, raw []float64) []float64 {
	for _, br := range branches {
		if br.SumID == sumID && br.BranchID == branchID && len(br.Rates) > 0 && approxUnitSum(br.Rates) {
			return append([]float64(nil), br.Rates...)
		}
	}
	if len(branches) <= 1 && len(raw) > 0 && approxUnitSum(raw) {
		return append([]float64(nil), raw...)
	}
	return nil
}

func approxUnitSum(vals []float64) bool {
	if len(vals) == 0 {
		return false
	}
	sum := 0.0
	for _, v := range vals {
		sum += v
	}
	diff := sum - 1.0
	return diff >= -1e-3 && diff <= 1e-3
}

func applyMissingDisplayIDsLocked(actor *CombatFighter, sk *CombatSkill) {
	if sk == nil || sk.OverviewID <= 0 {
		return
	}
	if sk.SumID > 0 && sk.BranchID > 0 && len(sk.Rates) > 0 {
		return
	}
	sumID, branchID, skillPos, rates := resolveDisplaySkillSpec(actor, sk.OverviewID, sk.SkillLevel)
	if sk.SumID <= 0 && sumID > 0 {
		sk.SumID = sumID
	}
	if sk.BranchID <= 0 && branchID > 0 {
		sk.BranchID = branchID
	}
	if sk.SkillPos <= 0 && skillPos > 0 {
		sk.SkillPos = skillPos
	}
	if len(sk.Rates) == 0 {
		if len(rates) > 0 {
			sk.Rates = rates
		} else {
			sk.Rates = []float64{1.0}
		}
	}
}

func backfillResultDisplayIDsLocked(actor *CombatFighter, res *SkillExecutionResult) {
	if res == nil || res.SkillOvID <= 0 || (res.SkillSumID > 0 && res.SkillBranchID > 0) {
		return
	}
	sumID, branchID, _, _ := resolveDisplaySkillSpec(actor, res.SkillOvID, res.SkillLevel)
	if res.SkillSumID <= 0 && sumID > 0 {
		res.SkillSumID = sumID
	}
	if res.SkillBranchID <= 0 && branchID > 0 {
		res.SkillBranchID = branchID
	}
}

func (e *CombatEngine) extraResultStageLocked(res *SkillExecutionResult, stageparam int32) *pb.CombatStageDataBag {
	// #20：本段执行前就已死亡（且非本段击杀）的单位不得写入 Targetlist —— 客户端
	// 演员表里它已被 Kill() 置 nil，追击段带着它下发会触发空舞台压黑。
	// 注意：本段自己打死的单位必须保留（Targetlist 与 Deathlist 都要带），客户端
	// 要播受击与死亡演出。
	deadInStage := make(map[pushUnitKey]bool, len(res.DeadUnits))
	for _, dead := range res.DeadUnits {
		deadInStage[pushUnitKey{side: string(dead.Side), pos: dead.Pos}] = true
	}
	targets := make([]*pb.TargetUnitDataBag, 0, len(res.TargetHits)+len(res.ShareEchoes))
	for _, hit := range res.TargetHits {
		if hit.ViaPostbe && hit.DmgType == 5 {
			continue
		}
		if !deadInStage[pushUnitKey{side: string(hit.Side), pos: hit.PosIndex}] && e.pushFighterGoneLocked(string(hit.Side), hit.PosIndex) {
			log.Printf("[COMBAT] 追加段剔除执行前已死目标 battleId=%d side=%s pos=%d ov=%d",
				e.BattleID, hit.Side, hit.PosIndex, res.SkillOvID)
			continue
		}
		// #25（B6-T1）：追加/反击舞台（stageparam 2/3/4）**不参与**「援护格挡」换位演出
		// —— OrigenIndex 恒等于 PosIndex；TargetHit.OriginPos 即便被未来的生产者带上
		// 也在此回退（5053/5060 的换位白名单只认 MAIN 舞台，见 guardSwapOriginForStageLocked）。
		origen := hit.PosIndex
		if origen <= 0 {
			origen = hit.OriginPos
		}
		targets = append(targets, &pb.TargetUnitDataBag{
			DmgType: proto.Int32(hit.DmgType), FinalValue: proto.Int32(hit.DamageValue),
			PosIndex: proto.Int32(hit.PosIndex), FinalHp: proto.Int32(hit.FinalHp),
			NumSide: proto.String(string(hit.Side)), FinalShield: proto.Int32(hit.FinalShield),
			MainTarget: proto.Bool(hit.MainTarget), OrigenIndex: proto.Int32(origen),
		})
	}
	// BUG-WIRE-04：追加/反击舞台同步投影 res.ShareEchoes（与 MAIN 舞台 engine_push.go:685-704 同口径），
	// 使援护/分摊者在额外行动段中的真实扣血/扣盾同步到客户端；OrigenIndex 恒等于 PosIndex（换位仅限 MAIN）。
	for _, echo := range res.ShareEchoes {
		if !deadInStage[pushUnitKey{side: string(echo.Side), pos: echo.PosIndex}] && e.pushFighterGoneLocked(string(echo.Side), echo.PosIndex) {
			continue
		}
		finalHp, finalShield := echo.FinalHp, echo.FinalShield
		if f := e.fighterLocked(echo.Side, echo.PosIndex); f != nil {
			finalHp, finalShield = f.HP, f.Shield
		}
		targets = append(targets, &pb.TargetUnitDataBag{
			DmgType: proto.Int32(echo.DmgType), FinalValue: proto.Int32(echo.DamageValue),
			PosIndex: proto.Int32(echo.PosIndex), FinalHp: proto.Int32(finalHp),
			NumSide: proto.String(string(echo.Side)), FinalShield: proto.Int32(finalShield),
			MainTarget: proto.Bool(false), OrigenIndex: proto.Int32(echo.PosIndex),
		})
	}
	deaths := make([]*pb.CombatDeathDataBag, 0, len(res.DeadUnits))
	for _, dead := range res.DeadUnits {
		deaths = append(deaths, &pb.CombatDeathDataBag{Side: proto.String(string(dead.Side)), Pos: proto.Int32(dead.Pos)})
	}
	stage := &pb.CombatStageDataBag{
		Stageparam: proto.Int32(stageparam), Actside: proto.String(string(res.ActorSide)), Actpos: proto.Int32(res.ActorPos),
		Skillsumid: proto.Int32(res.SkillSumID), Skillbranchid: proto.Int32(res.SkillBranchID), Skillovid: proto.Int32(res.SkillOvID),
		Targetlist: targets, Deathlist: deaths, Alivelist: e.spawnedUnitBagsLocked(),
		Battleid: proto.Int32(e.BattleID), Waveindex: proto.Int32(e.Wave),
		Supportparam: proto.Int32(0), Supportpt: proto.Int32(e.supportPt), Actorcp: proto.Int32(e.cpOfLocked(res.ActorSide, res.ActorPos)),
	}
	postEffects := e.stagePostEffectsWithNoSegHealsLocked(res, e.stagePostEffects)
	if !e.isProloguePresentationSuppressedLocked() {
		attachBuffEffects(stage, fStagePreBE, e.stagePreEffects)
		attachBuffStates(stage, fStagePreBS, e.stagePreStates)
		attachBuffEffects(stage, fStagePostBE, postEffects)
		attachBuffStates(stage, fStagePostBS, e.stagePostStates)
	}
	return stage
}
