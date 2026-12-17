package storage

import (
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

func cloneRogueAGHPList(in []*model.RogueAGHP) []*model.RogueAGHP {
	if in == nil {
		return nil
	}
	out := make([]*model.RogueAGHP, 0, len(in))
	for _, a := range in {
		if a == nil {
			continue
		}
		cp := *a
		out = append(out, &cp)
	}
	return out
}

func cloneRogueEventParams(in []*model.RogueEventParamState) []*model.RogueEventParamState {
	if in == nil {
		return nil
	}
	out := make([]*model.RogueEventParamState, 0, len(in))
	for _, p := range in {
		if p == nil {
			continue
		}
		cp := &model.RogueEventParamState{
			EventID:   p.EventID,
			ParamList: append([]int32(nil), p.ParamList...),
		}
		if len(p.ParamBlessList) > 0 {
			cp.ParamBlessList = make([]*model.RogueBlessBeanState, 0, len(p.ParamBlessList))
			for _, b := range p.ParamBlessList {
				if b == nil {
					continue
				}
				bc := *b
				cp.ParamBlessList = append(cp.ParamBlessList, &bc)
			}
		}
		out = append(out, cp)
	}
	return out
}

func cloneRogueNodeState(in *model.RogueNodeState) *model.RogueNodeState {
	if in == nil {
		return nil
	}
	out := &model.RogueNodeState{
		ID:                in.ID,
		NodeEventID:       in.NodeEventID,
		GroupEventID:      in.GroupEventID,
		GroupParams:       cloneRogueEventParams(in.GroupParams),
		FinishGroup:       append([]int32(nil), in.FinishGroup...),
		BranchID:          in.BranchID,
		FinishBranch:      append([]int32(nil), in.FinishBranch...),
		GroupEventIsValid: in.GroupEventIsValid,
		InRecoverStore:    in.InRecoverStore,
	}
	if len(in.BranchEvents) > 0 {
		out.BranchEvents = make([]*model.RogueBranchState, 0, len(in.BranchEvents))
		for _, br := range in.BranchEvents {
			if br == nil {
				continue
			}
			out.BranchEvents = append(out.BranchEvents, &model.RogueBranchState{
				BranchID:      br.BranchID,
				GroupEventID:  br.GroupEventID,
				GroupParams:   cloneRogueEventParams(br.GroupParams),
				FinishGroup:   append([]int32(nil), br.FinishGroup...),
				BranchIsValid: br.BranchIsValid,
			})
		}
	}
	return out
}

func cloneRogueBattleOutcome(in *model.RogueBattleOutcome) *model.RogueBattleOutcome {
	if in == nil {
		return nil
	}
	out := &model.RogueBattleOutcome{
		EventID:  in.EventID,
		BattleID: in.BattleID,
		IsWin:    in.IsWin,
		Ags:      cloneRogueAGHPList(in.Ags),
	}
	if len(in.Damage) > 0 {
		out.Damage = append([]model.BattleDamageRecord(nil), in.Damage...)
	}
	return out
}

func cloneRogueState(in *model.RogueState) *model.RogueState {
	if in == nil {
		return nil
	}
	v := *in
	v.ChapterStatus = cloneInt32Int32Map(in.ChapterStatus)
	v.RunSectionIDs = append([]int32(nil), in.RunSectionIDs...)
	v.SectionNodes = cloneInt32Int32SliceMap(in.SectionNodes)
	v.CurNode = cloneRogueNodeState(in.CurNode)
	v.BlessTypes = cloneInt32Int32Map(in.BlessTypes)
	v.FinishedNodes = append([]int32(nil), in.FinishedNodes...)
	v.WinSections = append([]int32(nil), in.WinSections...)
	v.WinSectionNodes = cloneInt32Int32Map(in.WinSectionNodes)
	v.Buffs = append([]int32(nil), in.Buffs...)
	v.Cores = append([]int32(nil), in.Cores...)
	v.HandBooks = append([]int32(nil), in.HandBooks...)
	v.BlessList = append([]int32(nil), in.BlessList...)
	v.RunCores = append([]int32(nil), in.RunCores...)
	v.SupportAgs = append([]int32(nil), in.SupportAgs...)
	v.SupportUpgradeIDs = append([]int32(nil), in.SupportUpgradeIDs...)
	v.UpgradedSupportGroups = append([]int32(nil), in.UpgradedSupportGroups...)
	v.Ags = cloneRogueAGHPList(in.Ags)
	v.RecoverStore = cloneRogueAGHPList(in.RecoverStore)
	v.ClaimedPoint = append([]int32(nil), in.ClaimedPoint...)
	v.ClaimedHandBook = append([]int32(nil), in.ClaimedHandBook...)
	v.PendingBattle = cloneRogueBattleOutcome(in.PendingBattle)
	return &v
}

// RogueCurrencyBalanceLocked 在 WithCombat 持写锁回调内读取货币/道具余额。
func (s *Store) RogueCurrencyBalanceLocked(uid, defID int32) int32 {
	return s.currencyBalanceLocked(uid, defID)
}

// RogueDeductCurrencyLocked 在 WithCombat 持写锁回调内扣减货币/道具（失败零修改）。
func (s *Store) RogueDeductCurrencyLocked(uid, defID, amount int32) bool {
	return s.deductCurrencyLocked(uid, defID, amount)
}

// RogueAddItemLockedNoSave 在 WithCombat 持写锁回调内发放单个肉鸽货币/积分（1802/1803）。
func (s *Store) RogueAddItemLockedNoSave(uid, itemID, count int32) {
	if count <= 0 {
		return
	}
	s.addItemLockedNoSave(uid, itemID, count)
}

// RogueResetItemBalanceLocked 在 WithCombat 持写锁回调内清零指定道具/肉鸽货币（如周重置 1802、退局清 1803）。
func (s *Store) RogueResetItemBalanceLocked(uid, itemID int32) {
	if bucket := s.playerItems[uid]; bucket != nil {
		delete(bucket, itemID)
	}
}

// RogueGrantRewardsLocked 在 WithCombat 持写锁回调内按 14 域路由发放奖励（无二次写盘），并返回新增实例供 10011 同步。
func (s *Store) RogueGrantRewardsLocked(cfg *config.ConfigManager, uid int32, rewards []*pb.Reward) *GrantResult {
	out := &GrantResult{}
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		s.grantSingleRewardLocked(uid, rw.GetDefId(), rw.GetCount(), cfg, nil, out)
	}
	return out
}

// RogueSetSquadAssistLocked 在 WithCombat 持写锁回调内同步肉鸽编队支援位（不额外写盘，由外层 WithCombat 落盘）。
func (s *Store) RogueSetSquadAssistLocked(uid, squadID, supportID int32) {
	f := s.findFormationLocked(uid, squadID)
	if f == nil {
		f = &model.Formation{
			SquadID:   squadID,
			SquadName: defaultFormationName(squadID),
			Slots:     []*model.FormationSlot{},
			Assist:    []int32{},
		}
		s.playerFormations[uid] = append(s.playerFormations[uid], f)
	}
	if supportID > 0 {
		f.Assist = []int32{supportID}
	} else {
		f.Assist = []int32{}
	}
}

// RogueReconcileSquadAssistLocked 在持 s.mu 写锁内幂等对齐肉鸽 71 号队支援位与 RogueState：
//   - 进行中探索或已选支援战姬且 SupportID > 0 → Assist 对齐为 [SupportID]；
//   - 否则（无进行中探索）→ 若 71 号队已存在且 Assist 非空则清空为 []（不为未开过肉鸽的新号额外造空队）。
//
// 返回是否发生实际修改。
func (s *Store) RogueReconcileSquadAssistLocked(uid, squadID int32, r *model.RogueState) bool {
	wantSupport := int32(0)
	if r != nil && (r.IsSetSupportAG || r.CurChapterID > 0) && r.SupportID > 0 {
		wantSupport = r.SupportID
	}
	f := s.findFormationLocked(uid, squadID)
	if wantSupport > 0 {
		if f != nil && len(f.Assist) == 1 && f.Assist[0] == wantSupport {
			return false
		}
		s.RogueSetSquadAssistLocked(uid, squadID, wantSupport)
		return true
	}
	if f == nil || len(f.Assist) == 0 {
		return false
	}
	f.Assist = []int32{}
	return true
}

// ReconcileRogueSquadAssist 在 10002 登录等写锁外入口幂等对齐肉鸽 71 号队支援位，
// 仅当实际发生变化时刷新 UpdatedAt 并触发分片落盘。
func (s *Store) ReconcileRogueSquadAssist(uid, squadID int32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.players[uid]
	if p == nil {
		return false
	}
	var r *model.RogueState
	if p.Combat != nil {
		r = p.Combat.Rogue
	}
	if !s.RogueReconcileSquadAssistLocked(uid, squadID, r) {
		return false
	}
	p.UpdatedAt = time.Now().Unix()
	s.savePlayerLocked(uid)
	return true
}

// RogueRecordBattleOutcome 记录 6021 肉鸽战斗（battleType=20）的真实胜负、残血与伤害遥测。
func (s *Store) RogueRecordBattleOutcome(uid int32, outcome *model.RogueBattleOutcome) error {
	if outcome == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.players[uid]
	if p == nil {
		return ErrCombatPlayerNotFound
	}
	r := EnsureRogueLocked(p)
	r.PendingBattle = cloneRogueBattleOutcome(outcome)
	p.UpdatedAt = time.Now().Unix()
	s.savePlayerLocked(uid)
	return nil
}

// RogueSetLastWonBattle 为战斗/结算测试或 6021 原子记录肉鸽战斗结果；正常游戏流使用 RogueRecordBattleOutcome。
func (s *Store) RogueSquadAGIDsLocked(uid, squadID int32) []int32 {
	f := s.findFormationLocked(uid, squadID)
	if f == nil || len(f.Slots) == 0 {
		return nil
	}
	out := make([]int32, 0, len(f.Slots))
	for _, sl := range f.Slots {
		if sl != nil && sl.ArmorGirlGUID > 0 {
			out = append(out, sl.ArmorGirlGUID)
		}
	}
	return out
}
