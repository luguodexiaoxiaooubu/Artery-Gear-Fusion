package handler

import (
	"log"
	"sort"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// ---- 14001 猫球工厂升级（地雷：客户端发送函数名错位）----

// HandleCatFactoryUpgrade 14001 UpgradeCatFactory{} →
// UpgradeCatFactory_S2C{errorCode, catFactory}。
//
// 地雷实测结论（验收 B）：client_dump/protos/Home.proto 里 UpgradeCatFactory 与
// UpgradeCatFactory_S2C 两个 message 都存在，DataManager.lua:379 也确实注册了
// DataManager.OnUpgradeCatFactoryCallBack，上下文在 HomeCatFactoryDataManager:294
// 无条件读 msg.catFactory.level —— 所以**空体回包会崩**，必须 catFactory 满构造。
// 客户端发送侧 RequestCenter.lua:1127 的函数名是 SendMsg_UpgradeCatFactory，
// 与 14005 的 SendMsg_UpgradeResourceShip 只差名词，属可读性坑，不影响线格式。
//
// 语义：{} 表示「开始升级」。校验金币/道具后置 state=1 并写 upgradeStartTime /
// upgradeEndTime（配表 upgradeSecond），立即回包满构造 catFactory；真正的完成由
// 14003 UpgradeCatFactoryFinish 收口。
func (h *HomeHandler) HandleCatFactoryUpgrade(uid int32) []byte {
	var out []byte
	out = nil
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeeded(st)
		now := nowSeconds()
		cat := &st.CatFactory
		if !cat.Unlock {
			out = pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_Locked), h.catWireAt(cat, now))
			return errAbort
		}
		if cat.Level >= cat.MaxLevel && cat.MaxLevel > 0 {
			out = pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_Locked), h.catWireAt(cat, now))
			return errAbort
		}
		if cat.State != 0 {
			out = pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_Locked), h.catWireAt(cat, now))
			return errAbort
		}
		nextCfg, ok := h.cfg.GetCatFactoryLevel(cat.Level + 1)
		if !ok || nextCfg == nil {
			out = pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_Locked), h.catWireAt(cat, now))
			return errAbort
		}
		// 升级费与升级耗时均按当前等级行（UIHouseFactoryUpgradeCtrl:364-367、
		// UIHomeMainCtrl:191、UIHouseCatFactoryCtrl:384 及 14003 加速计费同源）。
		cur, cok := h.cfg.GetCatFactoryLevel(cat.Level)
		if !cok || cur == nil || !h.store.DeductHomeCostLocked(uid, p, homeItemCost(cur.UpgradeCost)) {
			out = pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_Insufficient), h.catWireAt(cat, now))
			return errAbort
		}
		cat.State = 1
		cat.UpgradeStartTime = now
		cat.UpgradeEndTime = now + cur.UpgradeSecond
		log.Printf("[HOME][FLEET] 14001 uid=%d catFactory upgrade start lv=%d->%d dur=%ds end=%d",
			uid, cat.Level, nextCfg.Level, cur.UpgradeSecond, cat.UpgradeEndTime)
		out = pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_Success), h.catWireAt(cat, now))
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14001 uid=%d: %v", uid, err)
		return pb.MarshalUpgradeCatFactoryRsp(int32(pb.Err_TokenError), catWire(nil))
	}
	return out
}

// ---- 14003 猫球工厂升级完成 ----

// HandleUpgradeCatFactoryFinish 14003 UpgradeCatFactoryFinish{?type} →
// {errorCode, catFactory, rewards, catFactoryExp}。
//
// 客户端 DataManager.OnUpgradeCatFactoryFinishCallBack:4388-4399 将 msg.rewards /
// msg.catFactoryExp 写入 SetCatFactoryInfoupgradedata，并在玩家关闭升级完成弹窗时
// 打开资源收取结算框（UIHouseFactoryUpgradeFinishCtrl.lua:177-188）。
//
// 权威规则：
//  1. 先校验 nextCfg 存在（满级 fail-closed，绝不先扣加速钻再越界）；
//  2. 未到点时 type==0 拒锁，type!=0 按 homeSpeedupCost 扣钻；
//  3. 升阶前先按旧等级速率结算自 LastReceiveTime 至 now 的累积经验并贪心兑换猫球，
//     发奖走 GrantRewardsLocked（网关发 10011），防止旧级离线时长按新级速率串算；
//  4. 升至 nextCfg.Level 并保证余数时间 < 新等级 perTimes。
func (h *HomeHandler) HandleUpgradeCatFactoryFinish(uid int32, body []byte) []byte {
	req, perr := pb.ParseUpgradeCatFactoryFinishReq(body)
	if perr != nil {
		log.Printf("[HOME] 14003 uid=%d 解析失败: %v", uid, perr)
		return pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_ParamError), catWire(nil), nil, 0)
	}
	var out []byte
	_, err := h.store.WithHomeState(uid, func(st *storage.HomeState, p *model.Player) error {
		h.ensureHomeSeeded(st)
		now := nowSeconds()
		cat := &st.CatFactory
		if cat.State == 0 {
			out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Locked), h.catWireAt(cat, now), nil, 0)
			return errAbort
		}
		// fail-closed：必须在扣加速钻前确认存在下一等级配表行，严禁越过 MaxLevel。
		nextCfg, ok := h.cfg.GetCatFactoryLevel(cat.Level + 1)
		if !ok || nextCfg == nil {
			out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Locked), h.catWireAt(cat, now), nil, 0)
			return errAbort
		}
		var speedup bool
		var speedupCost int32
		if cat.UpgradeEndTime > 0 && now < cat.UpgradeEndTime {
			// t11 未到点：type==0 普通领取 → 仍锁定（保持旧语义）；type!=0 为加速
			// （UIHomeFactoryMessageBoxCtrl:222-238 先验钻石再发 Finish(1)），
			// 按客户端公式照分钟扣钻后立即完成；费用不足零改动拒绝。
			if req.Type == 0 {
				// 未到点：不改状态，但回包仍须满构造（客户端无条件读）。
				out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Locked), h.catWireAt(cat, now), nil, 0)
				return errAbort
			}
			cur, cok := h.cfg.GetCatFactoryLevel(cat.Level)
			if !cok || cur == nil {
				out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Locked), h.catWireAt(cat, now), nil, 0)
				return errAbort
			}
			coinID, amount, sok := homeSpeedupCost(cat.UpgradeEndTime, cur.UpgradeSecond, cur.FastUpgradeCost, now)
			if !sok {
				out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Locked), h.catWireAt(cat, now), nil, 0)
				return errAbort
			}
			if !h.store.DeductHomeCostLocked(uid, p, &config.ItemCostConfig{MoneyCost: config.ItemCostEntries{{ItemID: coinID, CostNum: amount}}}) {
				out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Insufficient), h.catWireAt(cat, now), nil, 0)
				return errAbort
			}
			speedup = true
			speedupCost = amount
		}
		// 升阶前按旧等级结算全部整周期产出（即使不足 6000 也将旧级经验入库，防止按新等级速率重算）。
		oldLevel := cat.Level
		var rewards []*pb.RewardWire
		var exchangedExp int32
		if cat.Unlock {
			h.settleCatFactory(cat, now)
			rewards, exchangedExp = h.exchangeCatFactoryExp(cat)
			if len(rewards) > 0 {
				grant := make([]*pb.Reward, len(rewards))
				for i, r := range rewards {
					grant[i] = &pb.Reward{DefId: proto32(r.DefID), Count: proto32(r.Count)}
				}
				h.store.GrantRewardsLocked(uid, grant)
				for i, r := range rewards {
					if grant[i] != nil {
						r.IsNew = grant[i].GetIsNew()
					}
				}
			}
		}
		cat.Level = nextCfg.Level
		cat.State = 0
		cat.UpgradeStartTime = 0
		cat.UpgradeEndTime = 0
		if nextCfg.PerTimes > 0 && cat.LastReceiveTime > 0 && now-cat.LastReceiveTime >= nextCfg.PerTimes {
			cat.LastReceiveTime = now - (nextCfg.PerTimes - 1)
		}
		log.Printf("[HOME][ECONOMY] 14003 uid=%d catFactory upgrade finish lv=%d->%d speedup=%v speedupCost=%d harvestedExp=%d rewards=%d remExp=%d",
			uid, oldLevel, cat.Level, speedup, speedupCost, exchangedExp, len(rewards), cat.Exp)
		out = pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_Success), h.catWireAt(cat, now), rewards, uint32(exchangedExp))
		return nil
	})
	if err != nil && out == nil {
		log.Printf("[HOME] 14003 uid=%d: %v", uid, err)
		return pb.MarshalUpgradeCatFactoryFinishRsp(int32(pb.Err_TokenError), catWire(nil), nil, 0)
	}
	return out
}

// accrueCatFactory 纯只读计算猫球工厂截至 now 的累计经验、新增整周期数、未满周期余数秒与满仓标志。
//
// 口径来自 CatfactorylevelData_Xls 与 HomeCatFactoryDataManager.lua:27-99（GetCatFactoryExp）：
//   - 每 perTimes 秒产 perTimesExp 经验，受 generateExpLimit 截断；
//   - 若库内已有经验已达或超过上限，不再增长且视为满仓（capped=true, remSec=0）。
func (h *HomeHandler) accrueCatFactory(cat *storage.CatFactoryState, now int32) (totalExp, cycles, remSec int32, capped bool) {
	if h == nil || h.cfg == nil || cat == nil {
		return 0, 0, 0, false
	}
	base := cat.Exp
	if base < 0 {
		base = 0
	}
	if !cat.Unlock {
		return base, 0, 0, false
	}
	cfgRow, ok := h.cfg.GetCatFactoryLevel(cat.Level)
	if !ok || cfgRow == nil {
		return base, 0, 0, false
	}
	if cfgRow.GenerateExpLimit > 0 && base >= cfgRow.GenerateExpLimit {
		return base, 0, 0, true
	}
	if cfgRow.PerTimes <= 0 || cfgRow.PerTimesExp <= 0 || cat.LastReceiveTime <= 0 {
		return base, 0, 0, false
	}
	elapsed := now - cat.LastReceiveTime
	if elapsed <= 0 {
		return base, 0, 0, false
	}
	cycles = elapsed / cfgRow.PerTimes
	remSec = elapsed % cfgRow.PerTimes
	if cycles <= 0 {
		return base, 0, remSec, false
	}
	total64 := int64(base) + int64(cycles)*int64(cfgRow.PerTimesExp)
	if cfgRow.GenerateExpLimit > 0 && total64 >= int64(cfgRow.GenerateExpLimit) {
		return cfgRow.GenerateExpLimit, cycles, 0, true
	}
	return int32(total64), cycles, remSec, false
}

// catWireAt 返回包含自 LastReceiveTime 至 now 实时产出视图的 CATFACTORYINFO（不改动原状态）。
func (h *HomeHandler) catWireAt(cat *storage.CatFactoryState, now int32) *pb.CatFactoryInfoWire {
	w := catWire(cat)
	if cat != nil && cat.Unlock {
		totalExp, _, _, _ := h.accrueCatFactory(cat, now)
		w.Exp = totalExp
	}
	return w
}

// settleCatFactory 按配表结算猫球工厂经验，累加到 cat.Exp（受 generateExpLimit 截断）。
// 满仓时生产已停摆，将 LastReceiveTime 重置为 now；未满仓时保留未满周期余数秒。
func (h *HomeHandler) settleCatFactory(cat *storage.CatFactoryState, now int32) (capped bool) {
	if cat == nil {
		return false
	}
	if cat.LastReceiveTime <= 0 {
		cat.LastReceiveTime = now
		return false
	}
	if !cat.Unlock {
		return false
	}
	totalExp, cycles, remSec, isCapped := h.accrueCatFactory(cat, now)
	if isCapped {
		cat.Exp = totalExp
		cat.LastReceiveTime = now
		return true
	}
	if cycles > 0 {
		cat.Exp = totalExp
		cat.LastReceiveTime = now - remSec
	}
	return false
}

type catFactoryExchangeTier struct {
	expCost int32
	agID    int32
}

// exchangeCatFactoryExp 按当前等级 CatfactorylevelData_Xls 的 expList / armorGirlList
// 贪心兑换经验猫球，扣减 cat.Exp 并返回对应的 RewardWire 列表与本次实际兑换的经验总量
// （实例铸造由调用方统一走 GrantRewardsLocked）。
func (h *HomeHandler) exchangeCatFactoryExp(cat *storage.CatFactoryState) ([]*pb.RewardWire, int32) {
	if h == nil || h.cfg == nil || cat == nil || cat.Exp <= 0 {
		return nil, 0
	}
	cfgRow, ok := h.cfg.GetCatFactoryLevel(cat.Level)
	if !ok || cfgRow == nil {
		return nil, 0
	}
	n := len(cfgRow.ExpList)
	if len(cfgRow.ArmorGirlList) < n {
		n = len(cfgRow.ArmorGirlList)
	}
	if n <= 0 {
		return nil, 0
	}
	tiers := make([]catFactoryExchangeTier, 0, n)
	for i := 0; i < n; i++ {
		expCost := cfgRow.ExpList[i]
		agID := cfgRow.ArmorGirlList[i]
		if expCost <= 0 || agID <= 0 {
			continue
		}
		if _, exists := h.cfg.GetArmorGirl(agID); !exists {
			continue
		}
		tiers = append(tiers, catFactoryExchangeTier{expCost: expCost, agID: agID})
	}
	if len(tiers) == 0 {
		return nil, 0
	}
	sort.SliceStable(tiers, func(i, j int) bool {
		return tiers[i].expCost > tiers[j].expCost
	})
	var rewards []*pb.RewardWire
	var exchangedExp int32
	for _, tier := range tiers {
		cnt := cat.Exp / tier.expCost
		if cnt <= 0 {
			continue
		}
		spent := cnt * tier.expCost
		cat.Exp -= spent
		exchangedExp += spent
		typ := int32(40)
		qual := int32(1)
		if show, hasShow := h.cfg.GetItemShow(tier.agID); hasShow && show != nil {
			if show.Type > 0 {
				typ = show.Type
			}
			if show.Quality > 0 {
				qual = show.Quality
			}
		}
		rewards = append(rewards, &pb.RewardWire{
			DefID:   tier.agID,
			Count:   cnt,
			Type:    typ,
			Quality: qual,
		})
	}
	return rewards, exchangedExp
}
