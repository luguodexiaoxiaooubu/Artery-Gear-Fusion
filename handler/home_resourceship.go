package handler

import (
	"log"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// ---- 14005 / 14006 资源舰 ----

// HandleUpgradeResourceShip 14005 UpgradeResourceShip{} →
// {errorCode, resourceShipInfo}。
func (h *HomeHandler) HandleUpgradeResourceShip(uid int32) []byte {
	var out []byte
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeeded(st)
		now := nowSeconds()
		sh := &st.ResourceShip
		if !sh.Unlock || sh.State != 0 || (sh.MaxLevel > 0 && sh.Level >= sh.MaxLevel) {
			out = pb.MarshalUpgradeResourceShipRsp(int32(pb.Err_Locked), h.shipWireAt(sh, now))
			return errAbort
		}
		nextCfg, ok := h.cfg.GetResourceShipLevel(sh.Level + 1)
		if !ok || nextCfg == nil {
			out = pb.MarshalUpgradeResourceShipRsp(int32(pb.Err_Locked), h.shipWireAt(sh, now))
			return errAbort
		}
		// 升级费与升级耗时均按当前等级行（UIHouseFactoryUpgradeCtrl:401-404、
		// UIHomeMainCtrl:233、UIHouseCatFactoryCtrl:481 及 14006 加速计费同源）。
		cur, cok := h.cfg.GetResourceShipLevel(sh.Level)
		if !cok || cur == nil || !h.store.DeductHomeCostLocked(uid, p, homeItemCost(cur.UpgradeCost)) {
			out = pb.MarshalUpgradeResourceShipRsp(int32(pb.Err_Insufficient), h.shipWireAt(sh, now))
			return errAbort
		}
		sh.State = 1
		sh.UpgradeStartTime = now
		sh.UpgradeEndTime = now + cur.UpgradeSecond
		log.Printf("[HOME][FLEET] 14005 uid=%d resourceShip upgrade start lv=%d->%d dur=%ds end=%d",
			uid, sh.Level, nextCfg.Level, cur.UpgradeSecond, sh.UpgradeEndTime)
		out = pb.MarshalUpgradeResourceShipRsp(int32(pb.Err_Success), h.shipWireAt(sh, now))
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14005 uid=%d: %v", uid, err)
		return pb.MarshalUpgradeResourceShipRsp(int32(pb.Err_TokenError), shipWire(nil))
	}
	return out
}

// HandleUpgradeResourceShipFinish 14006 UpgradeResourceShipFinish{?type} →
// {errorCode, resourceShipInfo, rewards, resourceShipGold, resourceShipDiamond}。
//
// 权威规则：
//  1. 先校验 nextCfg 存在（满级 fail-closed，绝不先扣加速钻）；
//  2. 未到点按加速扣钻（RequestCenter.lua:1203 固定发 type=1）；
//  3. 升阶前按旧等级速率结算并自动领取金币/钻石，走 GrantRewardsLocked（网关发 10011），
//     填充 rewards / resourceShipGold / resourceShipDiamond，防止旧周期按新等级速率错算；
//  4. 升至 nextCfg.Level 并把保留余数钳制为 < 新等级最小产出间隔（防 10s→9s 跃变误多产 1 周期）。
func (h *HomeHandler) HandleUpgradeResourceShipFinish(uid int32, body []byte) []byte {
	req, perr := pb.ParseUpgradeResourceShipFinishReq(body)
	if perr != nil {
		log.Printf("[HOME] 14006 uid=%d 解析失败: %v", uid, perr)
		return pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_ParamError), shipWire(nil), nil, 0, 0)
	}
	var out []byte
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeeded(st)
		now := nowSeconds()
		sh := &st.ResourceShip
		if sh.State == 0 {
			out = pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_Locked), h.shipWireAt(sh, now), nil, 0, 0)
			return errAbort
		}
		// fail-closed：先确认存在下一等级配表行，严禁满级先扣加速钻。
		nextCfg, ok := h.cfg.GetResourceShipLevel(sh.Level + 1)
		if !ok || nextCfg == nil {
			out = pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_Locked), h.shipWireAt(sh, now), nil, 0, 0)
			return errAbort
		}
		var speedup bool
		var speedupCost int32
		if sh.UpgradeEndTime > 0 && now < sh.UpgradeEndTime {
			// t11：客户端 14006 发送侧写死 type=1（RequestCenter.lua:1203），故
			// type 无意义，到点即免费完成、未到点一律按加速扣钻完成（费用不足
			// 拒绝且零改动）。与 14003 同一公式（homeSpeedupCost）。
			cur, cok := h.cfg.GetResourceShipLevel(sh.Level)
			if !cok || cur == nil {
				out = pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_Locked), h.shipWireAt(sh, now), nil, 0, 0)
				return errAbort
			}
			coinID, amount, sok := homeSpeedupCost(sh.UpgradeEndTime, cur.UpgradeSecond, cur.FastUpgradeCost, now)
			if !sok {
				out = pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_Locked), h.shipWireAt(sh, now), nil, 0, 0)
				return errAbort
			}
			if !h.store.DeductHomeCostLocked(uid, p, &config.ItemCostConfig{MoneyCost: config.ItemCostEntries{{ItemID: coinID, CostNum: amount}}}) {
				out = pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_Insufficient), h.shipWireAt(sh, now), nil, 0, 0)
				return errAbort
			}
			speedup = true
			speedupCost = amount
		}
		// 升阶前按旧等级结算并自动领取金币/钻石。
		oldLevel := sh.Level
		var rewards []*pb.RewardWire
		var harvestGold, harvestDiamond int32
		if sh.Unlock {
			rewards, harvestGold, harvestDiamond = h.settleResourceShip(sh, now)
			if len(rewards) > 0 {
				grant := make([]*pb.Reward, len(rewards))
				for i, r := range rewards {
					grant[i] = &pb.Reward{DefId: proto32(r.DefID), Count: proto32(r.Count)}
				}
				h.store.GrantRewardsLocked(uid, grant)
			}
		}
		sh.Level = nextCfg.Level
		sh.State = 0
		sh.UpgradeStartTime = 0
		sh.UpgradeEndTime = 0
		if nextInt := h.resourceShipMinInterval(sh.Level); nextInt > 0 && sh.LastReceiveTime > 0 && now-sh.LastReceiveTime >= nextInt {
			sh.LastReceiveTime = now - (nextInt - 1)
		}
		log.Printf("[HOME][ECONOMY] 14006 uid=%d resourceShip upgrade finish lv=%d->%d speedup=%v speedupCost=%d harvestedGold=%d harvestedDiamond=%d",
			uid, oldLevel, sh.Level, speedup, speedupCost, harvestGold, harvestDiamond)
		out = pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_Success), h.shipWireAt(sh, now),
			rewards, uint32(harvestGold), uint32(harvestDiamond))
		_ = req
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14006 uid=%d: %v", uid, err)
		return pb.MarshalUpgradeResourceShipFinishRsp(int32(pb.Err_TokenError), shipWire(nil), nil, 0, 0)
	}
	return out
}

// ---- 14012 收取家园资源 ----

// HandleReceiveHomeResource 14012 ReceiveHomeResource{type} →
// {errorCode, resourceShipRewards, catFactoryRewards, resourceShipInfo,
// catFactory, catFactoryExp, resourceShipGold, resourceShipDiamond, ?firstTime}。
//
// type：1 全部 / 2 猫球工厂 / 3 资源舰 / 4 预览不扣（CONST.UIHomeResourceCollectionType）。
// required 1/4/5/6/7/8 全满（验收 A）；firstTime(9) 为 optional，仅首次收取写 true。
//
// 产出与线格式语义（全部照配表与客户端 Lua 核实）：
//   - 资源舰：ResourceshiplevelData.generateStatement → GeneratorData（interval 秒
//     产 count 个，limit 存量上限），自 lastReceiveTime 起按整周期结算，受 limit 截断；
//   - 猫球工厂：Catfactorylevel.generateExpLimit 是离线累计经验上限、perTimesExp 是
//     每次产出经验、perTimes 是周期秒；仅当可兑换出 >=1 个经验猫球时才提交扣除并推进
//     lastReceiveTime（不足 6000 时保留原 lastReceiveTime，不重置客户端储存时间）；
//   - tag 4/5（resourceShipInfo/catFactory）：返回结算后的实时视图（未收取一侧亦带实时累积值）；
//   - tag 6/7/8（catFactoryExp/resourceShipGold/resourceShipDiamond）：返回本次收取/预览的
//     实际兑换经验与金币/钻石数量（供 UIResourceCollectionItem.lua:59-63 展示 "EXP:48000Max"）。
func (h *HomeHandler) HandleReceiveHomeResource(uid int32, body []byte) []byte {
	req, perr := pb.ParseReceiveHomeResourceReq(body)
	if perr != nil {
		log.Printf("[HOME] 14012 uid=%d 解析失败: %v", uid, perr)
		return pb.MarshalReceiveHomeResourceRsp(int32(pb.Err_ParamError), nil, nil, shipWire(nil), catWire(nil), 0, 0, 0, false)
	}
	want := req.Type
	if want < 1 || want > 4 {
		log.Printf("[HOME] 14012 uid=%d 非法 type=%d", uid, want)
		return pb.MarshalReceiveHomeResourceRsp(int32(pb.Err_ParamError), nil, nil, shipWire(nil), catWire(nil), 0, 0, 0, false)
	}
	if want == 4 {
		var out []byte
		_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
			h.ensureHomeSeeded(st)
			now := nowSeconds()
			shCopy := st.ResourceShip
			catCopy := st.CatFactory
			var previewShip []*pb.RewardWire
			var prevGold, prevDia int32
			if shCopy.Unlock {
				previewShip, prevGold, prevDia = h.settleResourceShip(&shCopy, now)
			}
			var previewCat []*pb.RewardWire
			var prevCatExp int32
			if catCopy.Unlock {
				h.settleCatFactory(&catCopy, now)
				previewCat, prevCatExp = h.exchangeCatFactoryExp(&catCopy)
			}
			out = pb.MarshalReceiveHomeResourceRsp(int32(pb.Err_Success),
				previewShip, previewCat, h.shipWireAt(&st.ResourceShip, now), h.catWireAt(&st.CatFactory, now),
				uint32(prevCatExp), uint32(prevGold), uint32(prevDia), false)
			return errAbort
		})
		if err != nil && out == nil {
			log.Printf("[HOME] 14012 uid=%d preview: %v", uid, err)
			return pb.MarshalReceiveHomeResourceRsp(int32(pb.Err_TokenError), nil, nil, shipWire(nil), catWire(nil), 0, 0, 0, false)
		}
		return out
	}
	wantCat := want == 1 || want == 2
	wantShip := want == 1 || want == 3

	var out []byte
	var shipRewards, catRewards []*pb.RewardWire
	var grant []*pb.Reward
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeeded(st)
		now := nowSeconds()
		sh := &st.ResourceShip
		cat := &st.CatFactory
		firstTime := !st.FirstResourceReceived && (wantShip || wantCat)

		var harvestGold, harvestDiamond, harvestCatExp int32
		if wantShip && sh.Unlock {
			if y, hg, hd := h.settleResourceShip(sh, now); len(y) > 0 {
				shipRewards = y
				harvestGold = hg
				harvestDiamond = hd
				for _, r := range y {
					grant = append(grant, &pb.Reward{DefId: proto32(r.DefID), Count: proto32(r.Count)})
				}
			}
		}
		var catGrantIdx []int
		if wantCat && cat.Unlock {
			// 在副本上结算并尝试兑换：仅当真正兑换出 >=1 只经验猫球时才提交，
			// 避免不足 6000 时误推进 LastReceiveTime 把客户端“已储存时间”归零。
			catCopy := *cat
			h.settleCatFactory(&catCopy, now)
			if cr, hexp := h.exchangeCatFactoryExp(&catCopy); len(cr) > 0 {
				*cat = catCopy
				catRewards = cr
				harvestCatExp = hexp
				catGrantIdx = make([]int, len(cr))
				for i, r := range cr {
					catGrantIdx[i] = len(grant)
					grant = append(grant, &pb.Reward{DefId: proto32(r.DefID), Count: proto32(r.Count)})
				}
			}
		}
		if firstTime {
			st.FirstResourceReceived = true
		}
		// 发奖走统一入口（货币直接进 Player，经验猫球铸造入 playerArmorGirls），10011 由网关比对快照发出。
		if len(grant) > 0 {
			h.store.GrantRewardsLocked(uid, grant)
			for i, r := range catRewards {
				if idx := catGrantIdx[i]; idx >= 0 && idx < len(grant) && grant[idx] != nil {
					r.IsNew = grant[idx].GetIsNew()
				}
			}
		}
		// 真的收到了东西，才记任务计数（次数语义，分流至军备舰/补给舰/总家园收取）：
		//   - funType=47「军备舰收取N次猫球」→ TaskCounterHomeCollectCatFactory（仅猫球工厂真兑换出猫球时 +1）；
		//   - funType=48/57「补给舰收取N次资源」→ TaskCounterHomeCollectResourceShip（仅资源舰真产出货币时 +1）；
		//   - funType=62「舰队收取N次资源」→ TaskCounterHomeCollect（单次 14012 至多 +1，AllResource 不双计）。
		// 必须用 RecordTaskEventsLocked（持锁版）：本闭包跑在 WithHomeState 里，已持有 s.mu 写锁。
		var taskEvents []storage.TaskEvent
		if len(catRewards) > 0 {
			taskEvents = append(taskEvents, storage.TaskEvent{Key: storage.TaskCounterHomeCollectCatFactory, Delta: 1})
		}
		if len(shipRewards) > 0 {
			taskEvents = append(taskEvents, storage.TaskEvent{Key: storage.TaskCounterHomeCollectResourceShip, Delta: 1})
		}
		if len(catRewards) > 0 || len(shipRewards) > 0 {
			taskEvents = append(taskEvents, storage.TaskEvent{Key: storage.TaskCounterHomeCollect, Delta: 1})
			h.store.RecordTaskEventsLocked(uid, taskEvents)
		}
		log.Printf("[HOME][ECONOMY] 14012 uid=%d type=%d gold=%d diamond=%d catExp=%d catRewards=%d remCatExp=%d firstTime=%v",
			uid, want, harvestGold, harvestDiamond, harvestCatExp, len(catRewards), cat.Exp, firstTime)
		out = pb.MarshalReceiveHomeResourceRsp(int32(pb.Err_Success),
			shipRewards, catRewards, h.shipWireAt(sh, now), h.catWireAt(cat, now),
			uint32(harvestCatExp), uint32(harvestGold), uint32(harvestDiamond), firstTime)
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14012 uid=%d: %v", uid, err)
		return pb.MarshalReceiveHomeResourceRsp(int32(pb.Err_TokenError), nil, nil, shipWire(nil), catWire(nil), 0, 0, 0, false)
	}
	return out
}

// resourceShipMinInterval 返回指定等级资源舰启用中产出器的最小周期秒数（无有效产出器返回 0）。
func (h *HomeHandler) resourceShipMinInterval(level int32) int32 {
	if h == nil || h.cfg == nil {
		return 0
	}
	shipCfg, ok := h.cfg.GetResourceShipLevel(level)
	if !ok || shipCfg == nil {
		return 0
	}
	var minInt int32
	for _, genID := range shipCfg.GenerateStatement {
		gen, gok := h.cfg.GetGenerator(genID)
		if !gok || gen == nil || gen.Interval <= 0 || gen.Count <= 0 {
			continue
		}
		if minInt == 0 || gen.Interval < minInt {
			minInt = gen.Interval
		}
	}
	return minInt
}

// accrueResourceShip 纯只读计算资源舰截至 now 的实时存量、未满周期余数秒与满仓标志。
//
// 口径来自 ResourceshiplevelData_Xls / GeneratorData_Xls 与
// HomeCatFactoryDataManager.lua:111-184（GetResourceShipGoldAndDiamond）。
func (h *HomeHandler) accrueResourceShip(sh *storage.ResourceShipState, now int32) (gold, diamond, remSec int32, capped bool) {
	if h == nil || h.cfg == nil || sh == nil {
		return 0, 0, 0, false
	}
	gold = sh.Gold
	if gold < 0 {
		gold = 0
	}
	diamond = sh.Diamond
	if diamond < 0 {
		diamond = 0
	}
	if !sh.Unlock {
		return gold, diamond, 0, false
	}
	shipCfg, ok := h.cfg.GetResourceShipLevel(sh.Level)
	if !ok || shipCfg == nil {
		return gold, diamond, 0, false
	}
	var elapsed int32
	if sh.LastReceiveTime > 0 && now > sh.LastReceiveTime {
		elapsed = now - sh.LastReceiveTime
	}
	activeCount := 0
	cappedCount := 0
	var minLeft int32 = -1
	for _, genID := range shipCfg.GenerateStatement {
		gen, gok := h.cfg.GetGenerator(genID)
		if !gok || gen == nil || gen.Interval <= 0 || gen.Count <= 0 {
			continue
		}
		activeCount++
		var cur int32
		switch gen.ItemID {
		case pb.CoinGold:
			cur = gold
		case pb.CoinDiamond:
			cur = diamond
		default:
			continue
		}
		if gen.Limit > 0 && cur >= gen.Limit {
			cappedCount++
			continue
		}
		if elapsed <= 0 {
			continue
		}
		cycles := elapsed / gen.Interval
		left := elapsed % gen.Interval
		total64 := int64(cur) + int64(cycles)*int64(gen.Count)
		if gen.Limit > 0 && total64 >= int64(gen.Limit) {
			switch gen.ItemID {
			case pb.CoinGold:
				gold = gen.Limit
			case pb.CoinDiamond:
				diamond = gen.Limit
			}
			cappedCount++
			continue
		}
		switch gen.ItemID {
		case pb.CoinGold:
			gold = int32(total64)
		case pb.CoinDiamond:
			diamond = int32(total64)
		}
		if minLeft < 0 || left < minLeft {
			minLeft = left
		}
	}
	if activeCount > 0 && cappedCount == activeCount {
		return gold, diamond, 0, true
	}
	if minLeft < 0 {
		minLeft = 0
	}
	return gold, diamond, minLeft, false
}

// shipWireAt 返回包含自 LastReceiveTime 至 now 实时产出视图的 RESOURCESHIPINFO（不改动原状态）。
func (h *HomeHandler) shipWireAt(sh *storage.ResourceShipState, now int32) *pb.ResourceShipInfoWire {
	w := shipWire(sh)
	if sh != nil && sh.Unlock {
		g, d, _, _ := h.accrueResourceShip(sh, now)
		w.Gold = g
		w.Diamond = d
	}
	return w
}

// settleResourceShip 按配表结算资源舰产出，返回本轮可领取奖励及实领金钻数，并清零舰仓未领存量。
//
// 满仓时生产已停摆，LastReceiveTime 重置为 now；未满仓时保留未满周期余数秒，避免反复收取吞掉零头；
// 无任何可领产出时原样保留 LastReceiveTime，不丢弃当前周期进度。
func (h *HomeHandler) settleResourceShip(sh *storage.ResourceShipState, now int32) ([]*pb.RewardWire, int32, int32) {
	if sh == nil || !sh.Unlock {
		return nil, 0, 0
	}
	if sh.LastReceiveTime <= 0 {
		sh.LastReceiveTime = now
	}
	gold, diamond, remSec, capped := h.accrueResourceShip(sh, now)
	if gold <= 0 && diamond <= 0 {
		return nil, 0, 0
	}
	var out []*pb.RewardWire
	var harvestGold, harvestDiamond int32
	if gold > 0 {
		out = append(out, &pb.RewardWire{DefID: pb.CoinGold, Count: gold, Type: 1})
		harvestGold = gold
		sh.Gold = 0
	}
	if diamond > 0 {
		out = append(out, &pb.RewardWire{DefID: pb.CoinDiamond, Count: diamond, Type: 1})
		harvestDiamond = diamond
		sh.Diamond = 0
	}
	if capped {
		sh.LastReceiveTime = now
	} else {
		sh.LastReceiveTime = now - remSec
	}
	return out, harvestGold, harvestDiamond
}
