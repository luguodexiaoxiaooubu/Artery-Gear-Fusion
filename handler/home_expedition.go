package handler

import (
	"log"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// ================= 远征族 14018-14021 =================
//
// 客户端链路（UIHomeExpeditionCtrl + DataManager.OnXxxCallBack）：
//   14018 出发 → 14019 单个结算 → 14020 中断 → 14021 一键重启全部已完成。
//
// 状态真源：storage.ExpeditionMissionState（在 area.Mission 列表里按 missionId 唯一）。
// 任务配表 ExpeditionmissionData_Xls：rolenumlimit[min,max] 出战人数、timeCost 秒、
// expeditionExp 远征舰经验、agExp 每战姬经验、reward/bonusReward 奖励组 id。

// expeditionMissionFromConfig 依配表把一次出发落成状态。
func expeditionMissionFromConfig(mc *config.ExpeditionMissionConfig, req *pb.StartExpeditionMissionReq, now int32) *storage.ExpeditionMissionState {
	leaderID := req.LeaderID
	if leaderID <= 0 && len(req.ArmorGirlID) > 0 {
		leaderID = req.ArmorGirlID[0]
	}
	return &storage.ExpeditionMissionState{
		MissionID:    mc.ID,
		CompleteTime: now + mc.TimeCost,
		Team: &storage.ExpeditionTeamState{
			Slot:        req.SlotID,
			ArmorGirlID: append([]int32(nil), req.ArmorGirlID...),
			LeaderID:    leaderID,
		},
		SlotID: req.SlotID,
		AreaID: req.AreaID,
	}
}

// evaluateExpeditionConditionLocked 按 ConditionData_Xls 原版口径判定一条条件是否满足。
func (h *HomeHandler) evaluateExpeditionConditionLocked(uid, condID int32, st *storage.HomeState, p *model.Player, ags []*model.ArmorGirl) bool {
	if condID <= 0 {
		return true
	}
	cond, ok := config.GetConditionConfig(condID)
	if !ok || cond == nil {
		return false
	}
	param0 := int32(0)
	if len(cond.Params) > 0 {
		param0 = cond.Params[0]
	}
	param1 := int32(1)
	if len(cond.Params) > 1 {
		param1 = cond.Params[1]
	}
	switch cond.Condition {
	case "Void":
		return true
	case "PlayerLevel":
		return p != nil && p.Level >= param0
	case "ExpeditionLevel":
		return st != nil && st.ExpeditionShip.Level >= param0
	case "ExpeditionArea":
		if st == nil || st.FindArea(param0) == nil {
			return false
		}
		if ac, aok := h.cfg.GetExpeditionArea(param0); aok && ac != nil {
			for _, subID := range ac.OpenCondition {
				if subID != condID && !h.evaluateExpeditionConditionLocked(uid, subID, st, p, ags) {
					return false
				}
			}
		}
		return true
	case "Section":
		return h.store.IsSectionClearedLocked(uid, param0)
	case "AgId":
		var cnt int32
		for _, ag := range ags {
			if ag != nil && ag.TableID == param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgElement":
		var cnt int32
		for _, ag := range ags {
			if ag == nil {
				continue
			}
			if meta, mok := config.GetArmorGirlMetaConfig(ag.TableID); mok && meta != nil && meta.Element == param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgCareer":
		var cnt int32
		for _, ag := range ags {
			if ag == nil {
				continue
			}
			if meta, mok := config.GetArmorGirlMetaConfig(ag.TableID); mok && meta != nil && meta.Career == param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgLevel":
		var cnt int32
		for _, ag := range ags {
			if ag != nil && ag.Level >= param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgStar":
		var cnt int32
		for _, ag := range ags {
			if ag != nil && ag.Star >= param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgScienceLevel":
		var cnt int32
		for _, ag := range ags {
			if ag != nil && ag.AwakeLevel >= param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgForce":
		var cnt int32
		for _, ag := range ags {
			if ag == nil {
				continue
			}
			if meta, mok := config.GetArmorGirlMetaConfig(ag.TableID); mok && meta != nil && meta.AgForce == param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "AgTeam":
		var cnt int32
		for _, ag := range ags {
			if ag == nil {
				continue
			}
			if meta, mok := config.GetArmorGirlMetaConfig(ag.TableID); mok && meta != nil && meta.AgTeam == param0 {
				cnt++
			}
		}
		return cnt >= param1
	case "ExSkill":
		var cnt int32
		for _, ag := range ags {
			if ag == nil {
				continue
			}
			if meta, mok := config.GetArmorGirlMetaConfig(ag.TableID); mok && meta != nil && containsInt32(meta.ExSkill, param0) {
				cnt++
			}
		}
		return cnt >= param1
	default:
		return false
	}
}

func (h *HomeHandler) evaluateExpeditionConditionsLocked(uid int32, condIDs []int32, st *storage.HomeState, p *model.Player, ags []*model.ArmorGirl) bool {
	for _, cid := range condIDs {
		if !h.evaluateExpeditionConditionLocked(uid, cid, st, p, ags) {
			return false
		}
	}
	return true
}

func (h *HomeHandler) unlockedExpeditionSlotCapLocked(uid int32, st *storage.HomeState, p *model.Player) int32 {
	slots := h.cfg.ExpeditionSlots()
	if len(slots) == 0 {
		return 1
	}
	var capCount int32
	for _, sl := range slots {
		if sl == nil {
			continue
		}
		if h.evaluateExpeditionConditionsLocked(uid, sl.OpenCondition, st, p, nil) {
			capCount++
		}
	}
	if capCount <= 0 {
		return 1
	}
	return capCount
}

// HandleStartExpeditionMission 14018 StartExpeditionMission{slotId,areaId,missionId,
// armorGirlId[],leaderId} → {errorCode, mission}。
func (h *HomeHandler) HandleStartExpeditionMission(uid int32, body []byte) []byte {
	req, perr := pb.ParseStartExpeditionMissionReq(body)
	if perr != nil {
		log.Printf("[HOME] 14018 uid=%d 解析失败: %v", uid, perr)
		return pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
	}
	var out []byte
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeededForPlayer(uid, st, p)
		areaCfg, aok := h.cfg.GetExpeditionArea(req.AreaID)
		if !aok || areaCfg == nil {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		if !h.evaluateExpeditionConditionsLocked(uid, areaCfg.OpenCondition, st, p, nil) {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
			return errAbort
		}
		mc, ok := h.cfg.GetExpeditionMission(req.MissionID)
		if !ok {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		if mc.AreaID > 0 && mc.AreaID != req.AreaID {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		if !h.evaluateExpeditionConditionsLocked(uid, mc.OpenCondition, st, p, nil) {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
			return errAbort
		}
		area := st.FindArea(req.AreaID)
		if area == nil {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		// 同名任务不可重复出发（客户端以 missionId 为唯一键更新列表）。
		if _, found := st.FindMission(req.MissionID); found != nil {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
			return errAbort
		}
		// 并发槽位与槽位开放条件校验（ExpeditionslotData_Xls，slotId 为 proto required 且须 >=1）。
		if req.SlotID <= 0 {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		slotCfg, sok := h.cfg.GetExpeditionSlot(req.SlotID)
		if !sok || slotCfg == nil {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		if !h.evaluateExpeditionConditionsLocked(uid, slotCfg.OpenCondition, st, p, nil) {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
			return errAbort
		}
		var activeCount int32
		busyAG := make(map[int32]bool)
		for _, ar := range st.ExpeditionShip.Area {
			if ar == nil {
				continue
			}
			for _, m := range ar.Mission {
				if m == nil || m.Settled {
					continue
				}
				activeCount++
				if req.SlotID > 0 && m.SlotID == req.SlotID {
					out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
					return errAbort
				}
				if m.Team != nil {
					for _, gid := range m.Team.ArmorGirlID {
						busyAG[gid] = true
					}
				}
			}
		}
		if activeCount >= h.unlockedExpeditionSlotCapLocked(uid, st, p) {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
			return errAbort
		}
		// 人数上下限照表校验（rolenumlimit = [min,max]）。
		if len(mc.RoleNumLimit) >= 2 {
			n := int32(len(req.ArmorGirlID))
			if n < mc.RoleNumLimit[0] || (mc.RoleNumLimit[1] > 0 && n > mc.RoleNumLimit[1]) {
				out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
				return errAbort
			}
		}
		// 战姬归属、去重与在途排他校验。
		teamAGs, agOK := h.store.ArmorGirlsByGUIDsLocked(uid, req.ArmorGirlID)
		if !agOK {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		for _, gid := range req.ArmorGirlID {
			if busyAG[gid] {
				out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
				return errAbort
			}
			// FL-2：母舰驻留中的战姬不可派遣出征（HelpData 101002 探索舰 desc9）。
			if st.ArmorGirlRoomID(gid) > 0 {
				out = pb.MarshalStartExpeditionMissionRsp(int32(pb.ErrorEnum_ErrorEnum_InRoom), nil)
				return errAbort
			}
		}
		if req.LeaderID > 0 && !containsInt32(req.ArmorGirlID, req.LeaderID) {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_ParamError), nil)
			return errAbort
		}
		// necessaryCondition 必须全部满足才能出发。
		if !h.evaluateExpeditionConditionsLocked(uid, mc.NecessaryCondition, st, p, teamAGs) {
			out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Locked), nil)
			return errAbort
		}
		ms := expeditionMissionFromConfig(mc, req, nowSeconds())
		if len(mc.BonusCondition) > 0 && h.evaluateExpeditionConditionsLocked(uid, mc.BonusCondition, st, p, teamAGs) {
			ms.Bonus = true
		}
		area.Mission = append(area.Mission, ms)
		log.Printf("[HOME][FLEET] 14018 uid=%d start expedition area=%d mission=%d slot=%d team=%v bonus=%v completeAt=%d",
			uid, req.AreaID, mc.ID, req.SlotID, req.ArmorGirlID, ms.Bonus, ms.CompleteTime)
		out = pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_Success), missionWire(ms))
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14018 uid=%d: %v", uid, err)
		return pb.MarshalStartExpeditionMissionRsp(int32(pb.Err_TokenError), nil)
	}
	return out
}

// armorGirlWires 把一批战姬 GUID 转成 ARMORGIRLINFO 的 Raw 列表（复用 4001 族编码器）。
func (h *HomeHandler) armorGirlWires(uid int32, ids []int32) []*pb.ArmorGirlInfoWire {
	if len(ids) == 0 {
		return nil
	}
	byGUID := make(map[int32]*model.ArmorGirl, len(ids))
	for _, ag := range h.store.GetPlayerArmorGirls(uid) {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}
	batch := snapshotArmorGirlBatchDeps(h.store, uid, nil)
	out := make([]*pb.ArmorGirlInfoWire, 0, len(ids))
	for _, id := range ids {
		ag := byGUID[id]
		if ag == nil {
			continue
		}
		raw, err := proto.Marshal(batch.buildInfo(ag))
		if err != nil {
			log.Printf("[HOME] 战姬 %d 编 ARMORGIRLINFO 失败: %v", ag.GUID, err)
			continue
		}
		out = append(out, &pb.ArmorGirlInfoWire{Raw: raw})
	}
	return out
}

// armorGirlWiresFromDeps 用一致快照装配战姬线（14019/14020/14021 写锁外专用）。
//
// 契约：必须在释放 Store 写锁之后调用；内部快照读齐专武/猫球/宿舍房间映射，
// 并与 deps.Equips / deps.Worn 合并走统一 game.BuildArmorGirlInfo 口径。
func (h *HomeHandler) armorGirlWiresFromDeps(uid int32, deps storage.ExpeditionWiresDeps, ids []int32) []*pb.ArmorGirlInfoWire {
	if len(ids) == 0 {
		return nil
	}
	byGUID := make(map[int32]*model.ArmorGirl, len(ids))
	for _, ag := range deps.Girls {
		if ag != nil {
			byGUID[ag.GUID] = ag
		}
	}
	var store *storage.Store
	if h != nil {
		store = h.store
	}
	batch := snapshotArmorGirlBatchDeps(store, uid, deps.Equips)
	out := make([]*pb.ArmorGirlInfoWire, 0, len(ids))
	for _, id := range ids {
		ag := byGUID[id]
		if ag == nil {
			continue
		}
		raw, err := proto.Marshal(batch.buildInfoWithWorn(ag, deps.Worn[id]))
		if err != nil {
			log.Printf("[HOME] 战姬 %d 编 ARMORGIRLINFO 失败: %v", ag.GUID, err)
			continue
		}
		out = append(out, &pb.ArmorGirlInfoWire{Raw: raw})
	}
	return out
}

// homeExpeditionRewards 展开 ExpeditionmissionData.reward/bonusReward 指向的
// ItemcostData 奖励包。它不是随机奖池：itemCost 与 moneyCost 都是确定条目。
// costID=0 表示未配置奖励；非零但表行缺失或没有任何正数条目时 fail-closed。
func homeExpeditionRewards(costID int32) (wire []*pb.RewardWire, grant []*pb.Reward, ok bool) {
	if costID == 0 {
		return nil, nil, true
	}
	row := homeItemCost(costID)
	if row == nil {
		return nil, nil, false
	}
	for _, entries := range []config.ItemCostEntries{row.ItemCost, row.MoneyCost} {
		for _, entry := range entries {
			if entry.ItemID <= 0 || entry.CostNum <= 0 {
				continue
			}
			wire = append(wire, &pb.RewardWire{DefID: entry.ItemID, Count: entry.CostNum})
			grant = append(grant, &pb.Reward{DefId: proto32(entry.ItemID), Count: proto32(entry.CostNum)})
		}
	}
	if len(grant) == 0 {
		return nil, nil, false
	}
	return wire, grant, true
}

// settleExpedition 只结算远征状态与远征舰经验。奖励必须在调用本函数前完成
// 配表展开，避免缺配表时已经把任务标为 Settled、却无法发奖。
func (h *HomeHandler) settleExpedition(st *storage.HomeState, area *storage.ExpeditionAreaState,
	m *storage.ExpeditionMissionState) (exp int32, levelUp bool) {
	mc, ok := h.cfg.GetExpeditionMission(m.MissionID)
	if !ok {
		return 0, false
	}
	m.Settled = true
	// 从进行中挪到 finishedMission（客户端 finishedMission:4 用于「已完成」分页）。
	kept := make([]*storage.ExpeditionMissionState, 0, len(area.Mission))
	for _, x := range area.Mission {
		if x != nil && x.MissionID == m.MissionID {
			continue
		}
		kept = append(kept, x)
	}
	area.Mission = kept
	if !containsInt32(area.FinishedMission, m.MissionID) {
		area.FinishedMission = append(area.FinishedMission, m.MissionID)
	}
	// 远征舰经验按 HomeDataManager.ADDisPatchExp 累计总经验模型对照 ExpeditionlevelData.exp 判定升级。
	before := st.ExpeditionShip.Level
	st.ExpeditionShip.Exp += mc.ExpeditionExp
	exp = mc.ExpeditionExp
	for {
		next, nok := h.cfg.GetExpeditionLevel(st.ExpeditionShip.Level + 1)
		if !nok || next == nil || next.Exp <= 0 {
			break
		}
		if st.ExpeditionShip.Exp >= next.Exp {
			st.ExpeditionShip.Level = next.Level
			continue
		}
		break
	}
	levelUp = st.ExpeditionShip.Level > before
	return exp, levelUp
}

// containsInt32 报告切片是否含 v。
func containsInt32(list []int32, v int32) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// HandleFinishExpeditionMission 14019 FinishExpeditionMission{missionId(tag 3!)} →
// {errorCode, reward[], bonusReward[], missionId, exp, armorGirls[], levelUp}。
func (h *HomeHandler) HandleFinishExpeditionMission(uid int32, body []byte) []byte {
	req, perr := pb.ParseExpeditionMissionIDReq(body)
	if perr != nil {
		log.Printf("[HOME] 14019 uid=%d 解析失败: %v", uid, perr)
		return pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_ParamError), nil, nil, 0, 0, nil, false)
	}
	var out []byte
	var (
		reward, bonus []*pb.RewardWire
		exp           int32
		levelUp       bool
		teamIDs       []int32
		agExpPer      int32
	)
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeededForPlayer(uid, st, p)
		area, m := st.FindMission(req.MissionID)
		if area == nil || m == nil {
			out = pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_ParamError), nil, nil, req.MissionID, 0, nil, false)
			return errAbort
		}
		if m.Settled {
			out = pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_Locked), nil, nil, req.MissionID, 0, nil, false)
			return errAbort
		}
		if m.CompleteTime > 0 && nowSeconds() < m.CompleteTime {
			out = pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_Locked), nil, nil, req.MissionID, 0, nil, false)
			return errAbort
		}
		teamIDs = []int32(nil)
		if m.Team != nil {
			teamIDs = append(teamIDs, m.Team.ArmorGirlID...)
		}
		wasSettled := m.Settled
		mc, mok := h.cfg.GetExpeditionMission(m.MissionID)
		if !mok || mc == nil {
			out = pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_ParamError), nil, nil, req.MissionID, 0, nil, false)
			return errAbort
		}
		agExpPer = mc.AgExp
		var grant []*pb.Reward
		var rewardOK bool
		reward, grant, rewardOK = homeExpeditionRewards(mc.Reward)
		if !rewardOK {
			// 奖励配置不完整时拒绝整个结算，不能把 Settled/经验/计数器先落库。
			out = pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_ParamError), nil, nil, req.MissionID, 0, nil, false)
			return errAbort
		}
		bonus = nil
		bonusMet := false
		if len(mc.BonusCondition) > 0 && mc.BonusReward > 0 {
			if m.Bonus {
				bonusMet = true
			} else if len(teamIDs) > 0 {
				if teamAGs, agOK := h.store.ArmorGirlsByGUIDsLocked(uid, teamIDs); agOK {
					bonusMet = h.evaluateExpeditionConditionsLocked(uid, mc.BonusCondition, st, p, teamAGs)
				}
			}
		}
		if bonusMet {
			bWire, bGrant, bOK := homeExpeditionRewards(mc.BonusReward)
			if !bOK {
				out = pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_ParamError), nil, nil, req.MissionID, 0, nil, false)
				return errAbort
			}
			bonus = bWire
			grant = append(grant, bGrant...)
		}
		exp, levelUp = h.settleExpedition(st, area, m)
		h.store.GrantRoutedRewardsLocked(uid, h.cfg, grant)
		h.store.GrantArmorGirlExpLocked(uid, teamIDs, agExpPer)
		// t209：派遣完成事件 —— 只有「未完成 → Settled」这一真实状态迁移才记 1 次，
		// 它是 funType=59「完成1次派遣」每日任务的唯一权威事实源。
		// 必须用持锁版：本闭包已持有 store 写锁，调 RecordTaskEvents 会二次 Lock 直接自锁死
		// （同 14015 领取处 home.go:494 的注释口径）。
		if !wasSettled && m.Settled {
			events := []storage.TaskEvent{{Key: storage.TaskCounterDispatch, Delta: 1}}
			// t8：按派遣任务 id 分桶（雇佣 funType=85「完成派遣『沦陷区歼灭战』N 次」，
			// parameter[0]=ExpeditionmissionData id）。只在「未完成→Settled」这一
			// 真实状态迁移处记，开始派遣与重复领取都不计。
			if k := storage.TaskCounterExpeditionWinKey(m.MissionID); k != "" {
				events = append(events, storage.TaskEvent{Key: k, Delta: 1})
			}
			h.store.RecordTaskEventsLocked(uid, events)
		}
		log.Printf("[HOME][ECONOMY] 14019 uid=%d finish expedition mission=%d exp=%d agExp=%d bonus=%v rewards=%d bonusRewards=%d level=%d levelUp=%v",
			uid, m.MissionID, exp, agExpPer, bonusMet, len(reward), len(bonus), st.ExpeditionShip.Level, levelUp)
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14019 uid=%d: %v", uid, err)
		return pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_TokenError), nil, nil, 0, 0, nil, false)
	}
	if out != nil {
		return out
	}
	deps := h.store.SnapshotExpeditionWiresDeps(uid, teamIDs)
	return pb.MarshalFinishExpeditionMissionRsp(int32(pb.Err_Success), reward, bonus,
		req.MissionID, exp, h.armorGirlWiresFromDeps(uid, deps, teamIDs), levelUp)
}

// HandleInterruptExpeditionMission 14020 InterruptExpeditionMission{missionId(tag 3!)} →
// {errorCode, missionId, armorGirls[]}。
//
// 中断 = 撤队：任务从区域移除、不写 finishedMission、不结算任何经验与奖励。
func (h *HomeHandler) HandleInterruptExpeditionMission(uid int32, body []byte) []byte {
	req, perr := pb.ParseExpeditionMissionIDReq(body)
	if perr != nil {
		log.Printf("[HOME] 14020 uid=%d 解析失败: %v", uid, perr)
		return pb.MarshalInterruptExpeditionMissionRsp(int32(pb.Err_ParamError), 0, nil)
	}
	var out []byte
	var teamIDs []int32
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeededForPlayer(uid, st, p)
		area, m := st.FindMission(req.MissionID)
		if area == nil || m == nil {
			out = pb.MarshalInterruptExpeditionMissionRsp(int32(pb.Err_ParamError), req.MissionID, nil)
			return errAbort
		}
		teamIDs = []int32(nil)
		if m.Team != nil {
			teamIDs = append(teamIDs, m.Team.ArmorGirlID...)
		}
		kept := make([]*storage.ExpeditionMissionState, 0, len(area.Mission))
		for _, x := range area.Mission {
			if x != nil && x.MissionID == req.MissionID {
				continue
			}
			kept = append(kept, x)
		}
		area.Mission = kept
		log.Printf("[HOME][FLEET] 14020 uid=%d interrupt expedition mission=%d team=%v", uid, req.MissionID, teamIDs)
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14020 uid=%d: %v", uid, err)
		return pb.MarshalInterruptExpeditionMissionRsp(int32(pb.Err_TokenError), 0, nil)
	}
	if out != nil {
		return out
	}
	deps := h.store.SnapshotExpeditionWiresDeps(uid, teamIDs)
	return pb.MarshalInterruptExpeditionMissionRsp(int32(pb.Err_Success), req.MissionID,
		h.armorGirlWiresFromDeps(uid, deps, teamIDs))
}

// HandleRestartExpeditionMission 14021 RestartExpeditionMission{}（Req 空体）→
// {errorCode, finishInfos[], mission[], beforeLevel, level, levelUp}。
//
// 语义（客户端 DataManager.OnRestartExpeditionMissionCallBack）：
// finishInfos = 本次被结算掉的「已完成远征」逐条；mission = 实际重新出发并落盘的
// 远征逐条（按原完成任务的 missionID 与 teamIDs 校验战姬空闲状态与时长，写入
// area.Mission 且 CompleteTime = now + duration；不满足条件的不启动、不下发）。
func (h *HomeHandler) HandleRestartExpeditionMission(uid int32) []byte {
	var out []byte
	var (
		recs []struct {
			missionID   int32
			areaID      int32
			slotID      int32
			leaderID    int32
			exp         int32
			teamIDs     []int32
			reward      []*pb.RewardWire
			bonusReward []*pb.RewardWire
			levelUp     bool
		}
		missions           []*pb.ExpeditionMissionWire
		beforeLevel, level int32
		levelUp            bool
	)
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeededForPlayer(uid, st, p)
		now := nowSeconds()
		beforeLevel = st.ExpeditionShip.Level
		grantedMission := make(map[int32]bool)
		var allGrant []*pb.Reward
		{
			for _, area := range st.ExpeditionShip.Area {
				if area == nil {
					continue
				}
				kept := make([]*storage.ExpeditionMissionState, 0, len(area.Mission))
				for _, m := range area.Mission {
					if m == nil || m.Settled {
						continue
					}
					if m.CompleteTime <= 0 || m.CompleteTime > now {
						kept = append(kept, m)
						continue
					}
					mc, ok := h.cfg.GetExpeditionMission(m.MissionID)
					if !ok || mc == nil {
						kept = append(kept, m)
						continue
					}
					areaID := m.AreaID
					if areaID <= 0 {
						areaID = area.AreaID
					}
					slotID := m.SlotID
					if slotID <= 0 && m.Team != nil {
						slotID = m.Team.Slot
					}
					rec := struct {
						missionID   int32
						areaID      int32
						slotID      int32
						leaderID    int32
						exp         int32
						teamIDs     []int32
						reward      []*pb.RewardWire
						bonusReward []*pb.RewardWire
						levelUp     bool
					}{missionID: m.MissionID, areaID: areaID, slotID: slotID, exp: mc.ExpeditionExp}
					if m.Team != nil {
						rec.leaderID = m.Team.LeaderID
						rec.teamIDs = append(rec.teamIDs, m.Team.ArmorGirlID...)
					}
					if rec.leaderID <= 0 && len(rec.teamIDs) > 0 {
						rec.leaderID = rec.teamIDs[0]
					}
					if !grantedMission[m.MissionID] {
						grantedMission[m.MissionID] = true
						rWire, rGrant, rOK := homeExpeditionRewards(mc.Reward)
						if !rOK {
							kept = append(kept, m)
							continue
						}
						rec.reward = rWire
						allGrant = append(allGrant, rGrant...)
						bonusMet := false
						if len(mc.BonusCondition) > 0 && mc.BonusReward > 0 {
							if m.Bonus {
								bonusMet = true
							} else if len(rec.teamIDs) > 0 {
								if teamAGs, agOK := h.store.ArmorGirlsByGUIDsLocked(uid, rec.teamIDs); agOK {
									bonusMet = h.evaluateExpeditionConditionsLocked(uid, mc.BonusCondition, st, p, teamAGs)
								}
							}
						}
						if bonusMet {
							bWire, bGrant, bOK := homeExpeditionRewards(mc.BonusReward)
							if bOK {
								rec.bonusReward = bWire
								allGrant = append(allGrant, bGrant...)
							}
						}
						prevLv := st.ExpeditionShip.Level
						st.ExpeditionShip.Exp += mc.ExpeditionExp
						for {
							next, nok := h.cfg.GetExpeditionLevel(st.ExpeditionShip.Level + 1)
							if !nok || next == nil || next.Exp <= 0 {
								break
							}
							if st.ExpeditionShip.Exp >= next.Exp {
								st.ExpeditionShip.Level = next.Level
								continue
							}
							break
						}
						rec.levelUp = st.ExpeditionShip.Level > prevLv
						h.store.GrantArmorGirlExpLocked(uid, rec.teamIDs, mc.AgExp)
					}
					m.Settled = true
					recs = append(recs, rec)
					if !containsInt32(area.FinishedMission, m.MissionID) {
						area.FinishedMission = append(area.FinishedMission, m.MissionID)
					}
				}
				area.Mission = kept
			}
		}
		if len(allGrant) > 0 {
			h.store.GrantRoutedRewardsLocked(uid, h.cfg, allGrant)
		}
		// t209：本批真实归档进 finishInfos 的远征逐条记派遣完成；同一 missionId
		// 在多个区域重复出现时只记 1 次（按 finishInfos 的唯一 id 去重，绝不按条数记）。
		// 持锁版：本闭包已持有 store 写锁。
		{
			seen := make(map[int32]bool, len(recs))
			var events []storage.TaskEvent
			for _, rc := range recs {
				if seen[rc.missionID] {
					continue
				}
				seen[rc.missionID] = true
				events = append(events, storage.TaskEvent{Key: storage.TaskCounterDispatch, Delta: 1})
				// t8：同一 missionId 归档时同步按派遣 id 分桶记一次（同上，去重后计）。
				if k := storage.TaskCounterExpeditionWinKey(rc.missionID); k != "" {
					events = append(events, storage.TaskEvent{Key: k, Delta: 1})
				}
			}
			if len(events) > 0 {
				h.store.RecordTaskEventsLocked(uid, events)
			}
		}
		// 结算完成后按原完成任务的 (missionID, teamIDs) 校验战姬空闲状态与时长，
		// 真正写入 area.Mission 落盘，仅将实际启动成功的任务放入 msg.mission。
		missions = nil
		var activeCount int32
		busyAG := make(map[int32]bool)
		busySlot := make(map[int32]bool)
		for _, ar := range st.ExpeditionShip.Area {
			if ar == nil {
				continue
			}
			for _, m := range ar.Mission {
				if m == nil || m.Settled {
					continue
				}
				activeCount++
				if m.SlotID > 0 {
					busySlot[m.SlotID] = true
				}
				if m.Team != nil {
					for _, gid := range m.Team.ArmorGirlID {
						busyAG[gid] = true
					}
				}
			}
		}
		slotCap := h.unlockedExpeditionSlotCapLocked(uid, st, p)
		restarted := make(map[int32]bool, len(recs))
		for _, rc := range recs {
			if restarted[rc.missionID] || activeCount >= slotCap {
				continue
			}
			mc, mok := h.cfg.GetExpeditionMission(rc.missionID)
			if !mok || mc == nil || mc.TimeCost <= 0 {
				continue
			}
			areaID := rc.areaID
			if areaID <= 0 {
				areaID = mc.AreaID
			}
			if mc.AreaID > 0 && mc.AreaID != areaID {
				continue
			}
			areaCfg, aok := h.cfg.GetExpeditionArea(areaID)
			if !aok || areaCfg == nil {
				continue
			}
			if !h.evaluateExpeditionConditionsLocked(uid, areaCfg.OpenCondition, st, p, nil) {
				continue
			}
			if !h.evaluateExpeditionConditionsLocked(uid, mc.OpenCondition, st, p, nil) {
				continue
			}
			area := st.FindArea(areaID)
			if area == nil {
				continue
			}
			if _, found := st.FindMission(rc.missionID); found != nil {
				continue
			}
			slotID := rc.slotID
			if slotID > 0 {
				slotCfg, sok := h.cfg.GetExpeditionSlot(slotID)
				if !sok || slotCfg == nil || busySlot[slotID] {
					continue
				}
				if !h.evaluateExpeditionConditionsLocked(uid, slotCfg.OpenCondition, st, p, nil) {
					continue
				}
			} else {
				for _, sl := range h.cfg.ExpeditionSlots() {
					if sl == nil || busySlot[sl.ID] {
						continue
					}
					if h.evaluateExpeditionConditionsLocked(uid, sl.OpenCondition, st, p, nil) {
						slotID = sl.ID
						break
					}
				}
				if slotID <= 0 {
					continue
				}
			}
			if len(mc.RoleNumLimit) >= 2 {
				n := int32(len(rc.teamIDs))
				if n < mc.RoleNumLimit[0] || (mc.RoleNumLimit[1] > 0 && n > mc.RoleNumLimit[1]) {
					continue
				}
			} else if len(rc.teamIDs) == 0 {
				continue
			}
			teamAGs, agOK := h.store.ArmorGirlsByGUIDsLocked(uid, rc.teamIDs)
			if !agOK {
				continue
			}
			conflict := false
			for _, gid := range rc.teamIDs {
				if busyAG[gid] || st.ArmorGirlRoomID(gid) > 0 {
					conflict = true
					break
				}
			}
			if conflict {
				continue
			}
			if rc.leaderID > 0 && !containsInt32(rc.teamIDs, rc.leaderID) {
				continue
			}
			if !h.evaluateExpeditionConditionsLocked(uid, mc.NecessaryCondition, st, p, teamAGs) {
				continue
			}
			ms := &storage.ExpeditionMissionState{
				MissionID:    mc.ID,
				CompleteTime: now + mc.TimeCost,
				Team: &storage.ExpeditionTeamState{
					Slot:        slotID,
					ArmorGirlID: append([]int32(nil), rc.teamIDs...),
					LeaderID:    rc.leaderID,
				},
				SlotID: slotID,
				AreaID: areaID,
			}
			if len(mc.BonusCondition) > 0 && h.evaluateExpeditionConditionsLocked(uid, mc.BonusCondition, st, p, teamAGs) {
				ms.Bonus = true
			}
			area.Mission = append(area.Mission, ms)
			restarted[rc.missionID] = true
			activeCount++
			busySlot[slotID] = true
			for _, gid := range rc.teamIDs {
				busyAG[gid] = true
			}
			missions = append(missions, missionWire(ms))
		}
		level = st.ExpeditionShip.Level
		levelUp = level > beforeLevel
		log.Printf("[HOME][ECONOMY] 14021 uid=%d restart expedition settled=%d restarted=%d level=%d->%d grants=%d",
			uid, len(recs), len(missions), beforeLevel, level, len(allGrant))
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14021 uid=%d: %v", uid, err)
		return pb.MarshalRestartExpeditionMissionRsp(int32(pb.Err_TokenError), nil, nil, 0, 0, false)
	}
	if out != nil {
		return out
	}
	union := []int32(nil)
	seenIDs := make(map[int32]bool)
	for _, rc := range recs {
		for _, id := range rc.teamIDs {
			if !seenIDs[id] {
				seenIDs[id] = true
				union = append(union, id)
			}
		}
	}
	deps := h.store.SnapshotExpeditionWiresDeps(uid, union)
	finishInfos := make([]*pb.ExpeditionRestartInfoWire, 0, len(recs))
	for _, rc := range recs {
		finishInfos = append(finishInfos, &pb.ExpeditionRestartInfoWire{
			Reward:      rc.reward,
			BonusReward: rc.bonusReward,
			MissionID:   rc.missionID,
			Exp:         rc.exp,
			ArmorGirls:  h.armorGirlWiresFromDeps(uid, deps, rc.teamIDs),
			LevelUp:     rc.levelUp,
			LeaderID:    rc.leaderID,
		})
	}
	return pb.MarshalRestartExpeditionMissionRsp(int32(pb.Err_Success), finishInfos,
		missions, beforeLevel, level, levelUp)
}
