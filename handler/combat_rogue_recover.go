package handler

import (
	"errors"
	"log"
	"time"

	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

var errRogueRejected = errors.New("rogue rejected")

func appendUniqueInt32(slice []int32, val int32) []int32 {
	if val == 0 || containsInt32(slice, val) {
		return slice
	}
	return append(slice, val)
}

func addClaimed(existing, fresh []int32) []int32 {
	out := existing
	for _, id := range fresh {
		if !containsInt32(out, id) {
			out = append(out, id)
		}
	}
	return out
}

// ---- 350005 GetRoguePointReward ----

// HandleGetRoguePointReward 处理 350005：校验周积分 1802 门槛与防重，按 RoguepointData 14 域发奖并推 10011。
func (h *RogueHandler) HandleGetRoguePointReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	ids, err := pb.GetRoguePointRewardReq(body)
	if err != nil || len(ids) == 0 {
		return pb.BuildRogueRewardS2C(int32(pb.Err_ParamError), nil), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()

	var (
		bizErr   int32
		rewards  []*pb.Reward
		grantRes *storage.GrantResult
	)
	_, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)
		curPoints := h.store.RogueCurrencyBalanceLocked(uid, g.RoguePointCurrency)

		seen := make(map[int32]bool, len(ids))
		fresh := make([]int32, 0, len(ids))
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			if containsInt32(r.ClaimedPoint, id) {
				continue
			}
			row, ok := h.cfg.RoguePointByID(id)
			if !ok || row == nil {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			if curPoints < row.Point {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			fresh = append(fresh, id)
		}
		if len(fresh) == 0 {
			return nil
		}
		for _, id := range fresh {
			row, _ := h.cfg.RoguePointByID(id)
			if row == nil || row.RewardID <= 0 {
				continue
			}
			for _, rr := range h.cfg.RewardPoolRows(row.RewardID) {
				if rr != nil && rr.RewardID > 0 && rr.RewardValue > 0 {
					rewards = append(rewards, &pb.Reward{
						DefId: agInt32(rr.RewardID),
						Count: agInt32(rr.RewardValue),
					})
				}
			}
		}
		r.ClaimedPoint = addClaimed(r.ClaimedPoint, fresh)
		grantRes = h.store.RogueGrantRewardsLocked(h.cfg, uid, rewards)
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildRogueRewardS2C(bizErr, nil), &HandlerSync{}
	}
	return pb.BuildRogueRewardS2C(int32(pb.Err_Success), rewards), rogueRewardSyncFromResult(before, h.store, uid, grantRes)
}

// ---- 350006 GetRogueHandBookReward & 350010 GetRogueHandBook ----

// HandleGetRogueHandBookReward 处理 350006：按 RoguecodexrewardData 校验收集门槛与防重，14 域发奖并推 10011。
func (h *RogueHandler) HandleGetRogueHandBookReward(uid int32, body []byte) ([]byte, *HandlerSync) {
	ids, err := pb.GetRogueHandBookRewardReq(body)
	if err != nil || len(ids) == 0 {
		return pb.BuildRogueRewardS2C(int32(pb.Err_ParamError), nil), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)

	var (
		bizErr   int32
		rewards  []*pb.Reward
		grantRes *storage.GrantResult
	)
	_, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		// 注：不强制往 r.SupportAgs 注入默认项，以尊重测试与玩家实际图鉴状态（见 TestSystemsFull_RogueCodex350006）。
		seen := make(map[int32]bool, len(ids))
		fresh := make([]int32, 0, len(ids))
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			if containsInt32(r.ClaimedHandBook, id) {
				continue
			}
			cr, ok := h.cfg.RogueCodexReward(id)
			if !ok || cr == nil {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			var have int32
			switch cr.CodexType {
			case 1:
				have = int32(len(r.SupportAgs))
			case 2:
				have = int32(len(r.Buffs))
			case 3:
				have = int32(len(r.Cores))
			default:
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			if have < cr.StarCnt {
				bizErr = int32(pb.Err_ParamError)
				return errRogueRejected
			}
			fresh = append(fresh, id)
		}
		if len(fresh) == 0 {
			return nil
		}
		for _, id := range fresh {
			cr, _ := h.cfg.RogueCodexReward(id)
			if cr == nil || cr.RewardID <= 0 {
				continue
			}
			for _, rr := range h.cfg.RewardPoolRows(cr.RewardID) {
				if rr != nil && rr.RewardID > 0 && rr.RewardValue > 0 {
					rewards = append(rewards, &pb.Reward{
						DefId: agInt32(rr.RewardID),
						Count: agInt32(rr.RewardValue),
					})
				}
			}
		}
		r.ClaimedHandBook = addClaimed(r.ClaimedHandBook, fresh)
		grantRes = h.store.RogueGrantRewardsLocked(h.cfg, uid, rewards)
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildRogueRewardS2C(bizErr, nil), &HandlerSync{}
	}
	return pb.BuildRogueRewardS2C(int32(pb.Err_Success), rewards), rogueRewardSyncFromResult(before, h.store, uid, grantRes)
}

// HandleGetRogueHandBook 处理 350010：读取已解锁的支援战姬/祝福/奇物图鉴列表。
func (h *RogueHandler) HandleGetRogueHandBook(uid int32, _ []byte) []byte {
	st, err := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)
		return nil
	})
	if err != nil || st == nil {
		return pb.BuildGetRogueHandBookS2C(int32(pb.Err_Success), nil, nil, nil)
	}
	return pb.BuildGetRogueHandBookS2C(int32(pb.Err_Success), st.SupportAgs, st.Buffs, st.Cores)
}

// ---- 350011 / 350014 / 350015 / 350016 / 350017 恢复与复活 ----

func (h *RogueHandler) isInRecoverStoreNode(r *model.RogueState) bool {
	if r == nil || r.CurChapterID <= 0 || r.CurNode == nil {
		return false
	}
	if r.CurNode.InRecoverStore {
		return true
	}
	for _, p := range r.CurNode.GroupParams {
		if p == nil || containsInt32(r.CurNode.FinishGroup, p.EventID) {
			continue
		}
		if ev, ok := h.cfg.RogueEvent(p.EventID); ok && ev != nil && ev.EventType == 16 {
			return true
		}
	}
	for _, br := range r.CurNode.BranchEvents {
		if br == nil || !br.BranchIsValid {
			continue
		}
		for _, p := range br.GroupParams {
			if p == nil || containsInt32(br.FinishGroup, p.EventID) {
				continue
			}
			if ev, ok := h.cfg.RogueEvent(p.EventID); ok && ev != nil && ev.EventType == 16 {
				return true
			}
		}
	}
	return false
}

func applyRecoverOrReviveSingle(team []*model.RogueAGHP, agID, operate, reqCost, perc, unitCost int32, isItemCountCost bool) (actualCost int32, errCode int32) {
	var target *model.RogueAGHP
	for _, a := range team {
		if a != nil && a.AgID == agID {
			target = a
			break
		}
	}
	if target == nil {
		return 0, int32(pb.Err_ParamError)
	}
	if operate == 2 { // 复活：仅限阵亡（HP<=0）
		if target.HP > 0 {
			return 0, int32(pb.Err_ParamError)
		}
		return unitCost, 0
	}
	if operate != 1 {
		return 0, int32(pb.Err_ParamError)
	}
	if target.HP <= 0 || target.HP >= 100 || perc <= 0 || unitCost <= 0 {
		return 0, int32(pb.Err_ParamError)
	}
	maxTicks := (100 - target.HP + perc - 1) / perc
	ticks := int32(1)
	if isItemCountCost {
		if reqCost > 0 {
			ticks = reqCost
		}
	} else if reqCost > 0 {
		if reqCost%unitCost != 0 {
			return 0, int32(pb.Err_ParamError)
		}
		ticks = reqCost / unitCost
	}
	if ticks <= 0 {
		ticks = 1
	}
	if ticks > maxTicks {
		ticks = maxTicks
	}
	return ticks * unitCost, 0
}

func commitRecoverOrReviveSingle(team []*model.RogueAGHP, agID, operate, actualCost, perc, unitCost int32) (int32, bool) {
	for _, a := range team {
		if a == nil || a.AgID != agID {
			continue
		}
		if operate == 2 {
			a.HP = 100
			return a.HP, true
		}
		ticks := actualCost / unitCost
		a.HP += ticks * perc
		if a.HP > 100 {
			a.HP = 100
		}
		return a.HP, true
	}
	return 0, false
}

// HandleRecoverRogueAG 处理 350011：局内恢复商店单体回血/复活（扣 1803 肉鸽币：10% 耗 10，复活耗 80）。
func (h *RogueHandler) HandleRecoverRogueAG(uid int32, body []byte) ([]byte, *HandlerSync) {
	agID, operate, cost, err := pb.RecoverRogueAGReq(body)
	if err != nil || agID <= 0 {
		return pb.BuildRecoverStoreS2C(int32(pb.Err_ParamError), nil), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	var bizErr int32

	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		if !h.isInRecoverStoreNode(r) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
		team := game.RogueBuildRecoverTeamList(r, squadAGs)
		unitCost := g.EventRecoverConsume
		if operate == 2 {
			unitCost = g.EventReviveConsume
		}
		actualCost, code := applyRecoverOrReviveSingle(team, agID, operate, cost, g.EventRecoverPerc, unitCost, false)
		if code != 0 {
			bizErr = code
			return errRogueRejected
		}
		if !h.store.RogueDeductCurrencyLocked(uid, g.RogueCurrency, actualCost) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_RogueCoinNotEnough)
			return errRogueRejected
		}
		if newHP, ok := commitRecoverOrReviveSingle(team, agID, operate, actualCost, g.EventRecoverPerc, unitCost); ok {
			mergeRogueAGHP(r, []*model.RogueAGHP{{AgID: agID, HP: newHP}})
		}
		r.RecoverStore = team
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildRecoverStoreS2C(bizErr, nil), &HandlerSync{}
	}
	return pb.BuildRecoverStoreS2C(int32(pb.Err_Success), rogueAGBeans(st.RecoverStore)), before.diff(h.store, uid)
}

// HandleRecoverRogueAGAll 处理 350014：局内恢复商店一键全员回血（仅伤员，阵亡不复活，扣 1803 币）。
func (h *RogueHandler) HandleRecoverRogueAGAll(uid int32, _ []byte) ([]byte, *HandlerSync) {
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	var bizErr int32

	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		if !h.isInRecoverStoreNode(r) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_NodeEventNotExist)
			return errRogueRejected
		}
		squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
		team := game.RogueBuildRecoverTeamList(r, squadAGs)
		var totalTicks int32
		for _, a := range team {
			if a != nil && a.HP > 0 && a.HP < 100 {
				totalTicks += (100 - a.HP + g.EventRecoverPerc - 1) / g.EventRecoverPerc
			}
		}
		if totalTicks <= 0 {
			r.RecoverStore = team
			return nil
		}
		totalCost := totalTicks * g.EventRecoverConsume
		if !h.store.RogueDeductCurrencyLocked(uid, g.RogueCurrency, totalCost) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_RogueCoinNotEnough)
			return errRogueRejected
		}
		var healed []*model.RogueAGHP
		for _, a := range team {
			if a != nil && a.HP > 0 && a.HP < 100 {
				a.HP = 100
				healed = append(healed, &model.RogueAGHP{AgID: a.AgID, HP: 100})
			}
		}
		mergeRogueAGHP(r, healed)
		r.RecoverStore = team
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildRecoverStoreS2C(bizErr, nil), &HandlerSync{}
	}
	return pb.BuildRecoverStoreS2C(int32(pb.Err_Success), rogueAGBeans(st.RecoverStore)), before.diff(h.store, uid)
}

// HandleGetRecoverStore 处理 350015：只读查询恢复界面的战姬当前血量列表（不将未参战 71 号队战姬写入 r.Ags）。
func (h *RogueHandler) HandleGetRecoverStore(uid int32, _ []byte) []byte {
	st, err := h.ensureRogue(uid)
	if err != nil || st == nil || st.CurChapterID <= 0 {
		return pb.BuildRecoverStoreS2C(int32(pb.Err_Success), nil)
	}
	var squadAGs []int32
	if f, ok := h.store.GetFormation(uid, h.rogueSquadID()); ok && f != nil {
		for _, sl := range f.Slots {
			if sl != nil && sl.ArmorGirlGUID > 0 {
				squadAGs = append(squadAGs, sl.ArmorGirlGUID)
			}
		}
	}
	team := game.RogueBuildRecoverTeamList(st, squadAGs)
	return pb.BuildRecoverStoreS2C(int32(pb.Err_Success), rogueAGBeans(team))
}

// HandleRecoverAG 处理 350016：事件外道具恢复/复活（扣 1804 50%回血 / 1805 复活），并推送 10011。
func (h *RogueHandler) HandleRecoverAG(uid int32, body []byte) ([]byte, *HandlerSync) {
	agID, cost, operate, err := pb.RecoverAGReq(body)
	if err != nil || agID <= 0 {
		return pb.BuildRecoverStoreS2C(int32(pb.Err_ParamError), nil), &HandlerSync{}
	}
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	var bizErr int32

	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		if r.CurChapterID <= 0 {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
		team := game.RogueBuildRecoverTeamList(r, squadAGs)
		itemID := g.RecoverItemID
		if operate == 2 {
			itemID = g.ReviveItemID
		}
		actualCount, code := applyRecoverOrReviveSingle(team, agID, operate, cost, g.ItemRecoverPerc, 1, true)
		if code != 0 {
			bizErr = code
			return errRogueRejected
		}
		if !h.store.RogueDeductCurrencyLocked(uid, itemID, actualCount) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_CostNotEnough)
			return errRogueRejected
		}
		if newHP, ok := commitRecoverOrReviveSingle(team, agID, operate, actualCount, g.ItemRecoverPerc, 1); ok {
			mergeRogueAGHP(r, []*model.RogueAGHP{{AgID: agID, HP: newHP}})
		}
		r.RecoverStore = team
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildRecoverStoreS2C(bizErr, nil), &HandlerSync{}
	}
	return pb.BuildRecoverStoreS2C(int32(pb.Err_Success), rogueAGBeans(st.RecoverStore)), before.diff(h.store, uid)
}

// HandleRecoverAllAG 处理 350017：事件外道具一键恢复全员（扣 1804，仅恢复存活伤员），并推送 10011。
func (h *RogueHandler) HandleRecoverAllAG(uid int32, _ []byte) ([]byte, *HandlerSync) {
	before := takeSyncSnapshot(h.store, uid)
	g := h.cfg.RogueGlobal()
	var bizErr int32

	st, storeErr := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		if r.CurChapterID <= 0 {
			bizErr = int32(pb.Err_ParamError)
			return errRogueRejected
		}
		squadAGs := h.store.RogueSquadAGIDsLocked(uid, h.rogueSquadID())
		team := game.RogueBuildRecoverTeamList(r, squadAGs)
		var totalItems int32
		for _, a := range team {
			if a != nil && a.HP > 0 && a.HP < 100 {
				totalItems += (100 - a.HP + g.ItemRecoverPerc - 1) / g.ItemRecoverPerc
			}
		}
		if totalItems <= 0 {
			r.RecoverStore = team
			return nil
		}
		if !h.store.RogueDeductCurrencyLocked(uid, g.RecoverItemID, totalItems) {
			bizErr = int32(pb.ErrorEnum_ErrorEnum_CostNotEnough)
			return errRogueRejected
		}
		var healed []*model.RogueAGHP
		for _, a := range team {
			if a != nil && a.HP > 0 && a.HP < 100 {
				a.HP = 100
				healed = append(healed, &model.RogueAGHP{AgID: a.AgID, HP: 100})
			}
		}
		mergeRogueAGHP(r, healed)
		r.RecoverStore = team
		return nil
	})
	if storeErr != nil {
		if bizErr == 0 {
			bizErr = int32(pb.Err_ParamError)
		}
		return pb.BuildRecoverStoreS2C(bizErr, nil), &HandlerSync{}
	}
	return pb.BuildRecoverStoreS2C(int32(pb.Err_Success), rogueAGBeans(st.RecoverStore)), before.diff(h.store, uid)
}

// ---- 350013 GetExploreInfo ----

// HandleGetExploreInfo 处理 350013：返回当前探索中的祝福/奇物/支援战姬 ID。
func (h *RogueHandler) HandleGetExploreInfo(uid int32, _ []byte) []byte {
	st, err := h.ensureRogue(uid)
	if err != nil || st == nil {
		return pb.BuildGetExploreInfoS2C(int32(pb.Err_Success), nil, nil, 0)
	}
	return pb.BuildGetExploreInfoS2C(int32(pb.Err_Success), rogueBlessList(st), st.RunCores, st.SupportID)
}

// ---- 350018 QuitChapterSettle ----

func (h *RogueHandler) isRogueAtEnd(r *model.RogueState) bool {
	if r == nil || r.CurChapterID <= 0 || h.cfg == nil {
		return false
	}
	if r.CurNodeID > 0 {
		if n, ok := h.cfg.RogueNode(r.CurNodeID); ok && n != nil && n.NodeType == "rogueEnd" {
			return true
		}
	}
	if r.CurSectionID > 0 {
		for _, nid := range r.SectionNodes[r.CurSectionID] {
			if n, ok := h.cfg.RogueNode(nid); ok && n != nil && n.NodeType == "rogueEnd" {
				return true
			}
		}
		if sec, ok := h.cfg.RogueSection(r.CurSectionID); ok && sec != nil {
			for _, pid := range sec.NodePool {
				for _, nid := range h.cfg.RogueNodesInPool(pid) {
					if n, ok := h.cfg.RogueNode(nid); ok && n != nil && n.NodeType == "rogueEnd" {
						return true
					}
				}
			}
		}
	}
	return false
}

// HandleQuitChapterSettle 处理 350018：退出章节结算，若已抵达 rogueEnd 末节按通关结算（解锁困难章/支援战姬与周常 103024），
// 否则按中途放弃结算；统一清空局内运行态、1803 货币及 71 号队支援位并设 CD=now+300，推 10011。
func (h *RogueHandler) HandleQuitChapterSettle(uid int32, _ []byte) ([]byte, *HandlerSync) {
	before := takeSyncSnapshot(h.store, uid)
	now := time.Unix(nowRogueUnix(), 0)

	var (
		chID    int32
		blesses []*pb.RogueBless
		cores   []int32
		pts     int32
		cleared bool
	)
	st, err := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		h.syncPlayerAndUnlocksLocked(uid, r)
		cleared = h.isRogueAtEnd(r)
		chID, blesses, cores, pts = h.finalizeRunLocked(uid, r, cleared, now)
		return nil
	})
	if err != nil {
		return pb.BuildQuitChapterSettleS2C(int32(pb.Err_ParamError), nil), &HandlerSync{}
	}
	info := &pb.RogueSettleInfo{
		ChapterInfo:   h.chapterInfo(uid, st),
		ChapterID:     chID,
		BlessList:     blesses,
		IncreaseCores: cores,
		Point:         pts,
	}
	log.Printf("[ROGUE] 350018 uid=%d 结算章节 %d cleared=%v CD=%d", uid, chID, cleared, st.CD)
	return pb.BuildQuitChapterSettleS2C(int32(pb.Err_Success), info), before.diff(h.store, uid)
}

// ---- 350019 SetRogueAuto ----

// HandleSetRogueAuto 处理 350019：设置自动战斗开关。
func (h *RogueHandler) HandleSetRogueAuto(uid int32, body []byte) []byte {
	auto, err := pb.SetRogueAutoReq(body)
	if err != nil {
		return pb.BuildSetRogueAutoS2C(int32(pb.Err_ParamError), false)
	}
	st, err := h.withRogueAndPlayer(uid, func(r *model.RogueState, _ *model.Player) error {
		r.Auto = auto
		return nil
	})
	if err != nil {
		return pb.BuildSetRogueAutoS2C(int32(pb.Err_ParamError), false)
	}
	return pb.BuildSetRogueAutoS2C(int32(pb.Err_Success), st.Auto)
}
