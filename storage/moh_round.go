package storage

import (
	"log"
	"sort"
	"time"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
)

// t211：代理作战（MOH）轮次驱动 + 自动分解 / 自动退役 / 自动补充能源。
//
// 为什么需要本文件（trigger 变更，见 t210 方案 §2）：
// 代理作战期间客户端**不发 2003**。client_dump/lua/Common/Utility.lua:14751-14753
// 在 MapDataManager.GetServerOfflineBattleEnd() 为真时把结算入口换成 6029，
// 而该标记由 client_dump/lua/Logic/MultipleOnHookControl.lua:151 在 EndOnHook 置 true。
// 于是「每场结算 + 记账」必须由服务端在战斗链收口时自己发起
// （server/network/tcp_cmd_battle.go），不能再等 2003。
//
// 设计边界：
//   - 结算本身仍走 settleBattleLocked（与 2003 完全同一段代码），奖励/星级/体力/
//     任务进度一条不落；本文件只负责「什么时候结算」与「结算后按面板选项后处理」。
//   - 败北轮次**不结算、不扣体力**（用户 m00850 裁决）：只记一条 isWin=false 的流水。
//   - 所有后处理都在结算那一把锁内完成，6029 不可能读到「奖励已发、流水未记」。

// 客户端设置键，见 client_dump/lua/Common/CONST.lua:249-286。
const (
	optKeyOnHookCount     = 3001
	optKeyAgainWhenFailed = 3002
	optKeyStopWhenAGMaxLv = 3003
	optKeyAutoSellEquip   = 3004
	optKeyAutoSellAG      = 3005
	optKeyAutoBuyStrength = 3006
	optKeyMultipleOffline = 3011
	optKeyRewardMul       = 3012
	optKeyAutoSellEquipQ  = 3013
	// optKeyOnHooking 是 3008 = CONST.SETTING_TYPE.IS_MULTIPLE_ONHOOKING
	// （client_dump/lua/Common/CONST.lua:280「是否正在多次挂机」）。
	optKeyOnHooking = 3008
)

// 3006「自动补充能源」的方式，见 CONST.lua:332-369 MOH_AUTO_BUY_STRENGTH_TYPE。
//
// 只有前两种在 PhysicalconversionTable 里有行（1 = 道具 60000030，2 = 结晶 1002）；
// USE_JUMPTICKET(4) 没有兑换行，按「不支持」处理（不补，轮次自然停下）。
const (
	mohBuyPowerItem    = 2
	mohBuyPowerDiamond = 3
)

// OnHookRoundResult 是一次收口处理的结果，供调用方打日志与测试断言。
type OnHookRoundResult struct {
	Recorded bool   // 是否记了一条 history
	Settled  bool   // 是否真的走了结算（败北为 false）
	Stopped  string // 非空 = 本次因该原因封存会话（"defeat"/"max_lv"/"count"/"duration"/"manual"）
	Rounds   int32  // 记完之后的累计轮次
	Cost     int32  // 本轮实际消耗体力
	// Grant 是本轮结算真正入账的东西（货币/道具/装备/战姬），t235。
	//
	// 为什么必须带出去：挂机期间客户端不发 2003，2003 那条 10011（field 3/4/5）
	// 由 serveSettleAccounts 组装，而这里每轮都在服务端内部入账。不补这一帧，
	// history[].reward 里的装备实例 id（Type=11 + Extral）客户端就没见过 ——
	// 战报面板拿它去 EquipDataManager 查，查空后照样解引用
	// （client_dump/lua/Logic/UIGlobal/UIItemSlot.lua:758），异常把
	// PanelManager 的 _CheckClickMask 打断，全屏点击遮罩留在激活态，
	// 面板可见但连「确定」都点不动（实机 00:23:17 现场）。
	Grant *SettleGrantDetail
	// AgExp / Heart / Support 供 TCP 收口同步出战编队 10011.ArmorGirls 与 4017 ArmorGirlHeartPush。
	AgExp   []*pb.AgExp
	Heart   int32
	Support []int32
}

// mohIntOption 读一条 10019 落库的选项（缺省返回 0）。
func mohIntOption(p *model.Player, key int32) int32 {
	if p == nil || p.Options == nil {
		return 0
	}
	raw, ok := p.Options[key]
	if !ok {
		return 0
	}
	n := int32(0)
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c < '0' || c > '9' {
			return n
		}
		n = n*10 + int32(c-'0')
	}
	return n
}

// mohSettingsLocked 把 p.Options 里的 3001-3013 折叠成一次挂机的规则快照。
//
// Caller must hold s.mu.
func (s *Store) mohSettingsLocked(uid int32) *model.MOHSettings {
	p := s.players[uid]
	st := &model.MOHSettings{
		Count:           mohIntOption(p, optKeyOnHookCount),
		AgainWhenFailed: mohIntOption(p, optKeyAgainWhenFailed) == 1,
		StopAtMaxLv:     mohIntOption(p, optKeyStopWhenAGMaxLv) == 1,
		AutoSellEquip:   mohIntOption(p, optKeyAutoSellEquip),
		AutoSellEquipQ:  mohIntOption(p, optKeyAutoSellEquipQ),
		AutoSellAG:      mohIntOption(p, optKeyAutoSellAG),
		AutoBuyStrength: mohIntOption(p, optKeyAutoBuyStrength),
		RewardMul:       mohIntOption(p, optKeyRewardMul),
		ContinueOffline: mohIntOption(p, optKeyMultipleOffline) == 1,
	}
	// 客户端没传 3001（老版本 / 设置面板未打开）时按服务端硬上限跑，
	// 真正的停止仍由「满级 / 失败 / 3008=0」把控。
	if st.Count <= 0 || st.Count > mohMaxRounds {
		st.Count = mohMaxRounds
	}
	return st
}

// SettleOnHookRound 在「一场战斗链收口」时结算并记账（代理作战专用）。
//
// 无会话 / 已封存 / 已达计划轮次 → 静默返回（普通推图不经过这里：
// 调用方先用 GetActiveBattleSessionByUID 确认存在挂机会话）。
//
// isWin=false 时按用户裁决**不扣体力、不结算**，只记一条失败流水；
// 3002=0（失败后不自动再战）时随后封存会话。
func (s *Store) SettleOnHookRound(uid, sectionID int32, isWin bool, support []int32) (*OnHookRoundResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	pve := s.playerPveStates[uid]
	if pve == nil || pve.MOHSession == nil {
		return &OnHookRoundResult{}, nil
	}
	moh := pve.MOHSession
	if moh.SealedAt != 0 {
		return &OnHookRoundResult{}, nil
	}
	if moh.LegacyPendingStop {
		now := time.Now().Unix()
		moh.SealedAt = now
		moh.ManualStoppedAt = now
		moh.LegacyPendingStop = false
		s.mohClearOnHookingOptionLocked(uid)
		s.savePlayerLocked(uid)
		log.Printf("[MOH] legacy pending stop sealed uid=%d rounds=%d", uid, len(moh.Rounds))
		return &OnHookRoundResult{}, nil
	}

	// t6：先把「会话属于这张图」这件事定下来，再谈记账。
	//
	// 会话 section 未知（3008="1" 在进图前发出）时由第一场真实收口补全；
	// 已知且与本次收口的 section 不同 ⇒ 这条清场不是挂机轮次：
	// **不记账、不发奖、不消耗计划次数、不改会话**，静默交回调用方。
	//
	// 不放行也不"顺手把会话改成本次 section"：会话的 section 决定 6029 面板
	// 归属章（offlineReport.sectionId）与历史战报的关卡文案，因一次错位收口
	// 就暗中改写它，会把玩家真正的挂机线整体挪到另一张图上（旧 PatchMOHSection
	// 只补零值的写法正是同一个坑的另一半：错值永远纠正不回来）。
	if moh.SectionID != 0 && sectionID != 0 && moh.SectionID != sectionID {
		log.Printf("[MOH] round skip uid=%d: section mismatch (session=%d settle=%d)", uid, moh.SectionID, sectionID)
		return &OnHookRoundResult{}, nil
	}

	// 20261130 round2：本轮计费、支援开关、掉落、任务、推荐队与记账必须使用
	// 同一个已解析玩法。双表同号且无会话/账本时在产生任何副作用前收口。
	settleType, typeErr := s.resolveSettlementBattleTypeLocked(uid, sectionID, moh.BattleType)
	if typeErr != nil {
		log.Printf("[MOH] round rejected uid=%d section=%d: %v (moh type=%d)", uid, sectionID, typeErr, moh.BattleType)
		return &OnHookRoundResult{}, typeErr
	}

	// 20261130 final：**先校验、后绑定**。未绑定会话在上面的类型校验通过后才
	// 记住本次 section；拒绝分支（缺类型/缺账本）必须严格零副作用，否则错误的
	// 10110 会被写进 SectionID，随后合法的 10018 轮会被 164 行的「关卡不符」
	// 静默跳过（moh_session 的 Patch 只补零值，错值再也纠正不回来）。
	if moh.SectionID == 0 && sectionID != 0 {
		moh.SectionID = sectionID
	}

	now := time.Now().Unix()
	if now-moh.StartedAt > mohMaxDurationSec {
		moh.SealedAt = now
		res := &OnHookRoundResult{Stopped: "duration", Rounds: int32(len(moh.Rounds))}
		if err := s.freezeMOHFinalReportLocked(uid, pve, moh, res.Stopped); err != nil {
			moh.OfflineActive = false
			s.mohClearOnHookingOptionLocked(uid)
			s.savePlayerLocked(uid)
			return res, err
		}
		moh.OfflineActive = false
		s.mohClearOnHookingOptionLocked(uid)
		s.savePlayerLocked(uid)
		log.Printf("[MOH] round skip uid=%d: session too long (%ds)", uid, now-moh.StartedAt)
		return res, nil
	}

	st := moh.Settings
	if st == nil {
		st = s.mohSettingsLocked(uid)
		moh.Settings = st
	}
	limit := st.Count
	if limit <= 0 || limit > mohMaxRounds {
		limit = mohMaxRounds
	}
	if int32(len(moh.Rounds)) >= limit {
		moh.SealedAt = now
		res := &OnHookRoundResult{Stopped: "count", Rounds: int32(len(moh.Rounds))}
		if err := s.freezeMOHFinalReportLocked(uid, pve, moh, res.Stopped); err != nil {
			moh.OfflineActive = false
			s.mohClearOnHookingOptionLocked(uid)
			s.savePlayerLocked(uid)
			return res, err
		}
		moh.OfflineActive = false
		s.mohClearOnHookingOptionLocked(uid)
		s.savePlayerLocked(uid)
		log.Printf("[MOH] round skip uid=%d: plan reached (%d/%d)", uid, len(moh.Rounds), limit)
		return res, nil
	}
	res := &OnHookRoundResult{}
	var supIDs []int32
	if s.supportsEnabledForBattleLocked(pve, sectionID, settleType) {
		supIDs = mohDedupeIDs(support)
		if len(supIDs) == 0 {
			supIDs = s.supportIDsForSquadLocked(uid, moh.SquadID)
		}
	}
	round := &model.MOHSessionRound{
		IsWin:   isWin,
		Support: supIDs,
		At:      now,
	}

	if isWin {
		if _, isEQ, canEnter := s.eventQuestCanEnterLocked(uid, sectionID, now); isEQ && !canEnter {
			moh.SealedAt = now
			res := &OnHookRoundResult{Stopped: "count", Rounds: int32(len(moh.Rounds))}
			if err := s.freezeMOHFinalReportLocked(uid, pve, moh, res.Stopped); err != nil {
				s.mohClearOnHookingOptionLocked(uid)
				s.savePlayerLocked(uid)
				return res, err
			}
			s.mohClearOnHookingOptionLocked(uid)
			s.savePlayerLocked(uid)
			log.Printf("[MOH] round skip uid=%d: event quest %d out of challenge times", uid, sectionID)
			return res, nil
		}
		activeSubID := moh.Type2
		if activeSubID == 0 && pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
			activeSubID = pve.ActiveSession.Type2
		}
		if p := s.players[uid]; p != nil {
			settlePlayerPowerLocked(p, now)
		}
		// 每轮基础能源与 2003 结算真实扣费同源（t60 + EventQuest + 全活动表 + 目标歼灭 1060 减能凭证）：
		// 必须在 settleBattleLocked 与扣减资源本次数之前按当轮状态计算；券尽自动回退全价体力。
		baseRoundCost := s.requiredPowerCostForBattleLocked(uid, sectionID, activeSubID, settleType, isTrialStageForSettle(pve, sectionID), now)
		wantVoucher := moh.UsePowerItem
		roundCharge := s.resolveCounterfeitHalfEnergyLocked(uid, sectionID, settleType, baseRoundCost, wantVoucher, 1, now)
		roundCost := roundCharge.PowerCost

		// 自动补充能源：体力不足一场时按 3006 现买；若买完仍不足一场真实能耗
		// （零体力或部分体力不足），不得放行结算或钳制为免费/残血轮次，直接封存挂机
		// （Stopped="power"）、清 3008="0" 并冻结终战战报，交网关先推 6030 再收口。
		prevBuyTimes := moh.BuyPowerTimes
		s.mohEnsurePowerLocked(uid, moh, st, roundCost)
		curPower := int32(0)
		if p := s.players[uid]; p != nil {
			curPower = p.Power
		}
		if roundCost > 0 && curPower < roundCost {
			moh.SealedAt = now
			res.Stopped = "power"
			res.Rounds = int32(len(moh.Rounds))
			if err := s.freezeMOHFinalReportLocked(uid, pve, moh, res.Stopped); err != nil {
				s.mohClearOnHookingOptionLocked(uid)
				s.savePlayerLocked(uid)
				return res, err
			}
			s.mohClearOnHookingOptionLocked(uid)
			s.savePlayerLocked(uid)
			log.Printf("[MOH] round skip uid=%d: insufficient power have=%d need=%d rounds=%d",
				uid, curPower, roundCost, len(moh.Rounds))
			return res, nil
		}

		// battleType 取挂机会话自身的记录值（model.MOHSession.BattleType，
		// 开始挂机时由客户端 10019 上报并落库），不硬填常量：挂机会话打的是哪种
		// 玩法，结算就必须走哪种记账分支（t12：周 BOSS=10 与塔层 id 重叠）。
		_, rewards, _, agExpList, granted, err := s.settleBattleLocked(
			uid, sectionID, isWin, nil, 0, settleType,
			settleBattleOptions{
				settledAt:    now,
				battleType:   settleType,
				usePowerItem: wantVoucher,
			},
		)
		if err != nil {
			return nil, err
		}
		_, _, _ = s.tryTakeEventQuestTimesLocked(uid, sectionID, now, false)
		res.Settled = true
		// t235：本轮的入包快照（货币/道具/新装备/战姬）交给网关补 10011，
		// 与 2003 路径（server/network/http_cmd_battle.go）保持同一口径。
		if granted != nil && moh.BuyPowerTimes > prevBuyTimes && moh.BuyPowerItemID > 0 {
			if !pb.AllowedCurrencyID(moh.BuyPowerItemID) {
				granted.Items = append(granted.Items, &model.PlayerItem{
					ID:         moh.BuyPowerItemID,
					Count:      s.itemCountLocked(uid, moh.BuyPowerItemID),
					UpdateTime: pb.NextSyncUpdateTimeMS(),
				})
			}
		}
		res.Grant = granted

		// 实际扣费直接取 settleBattleLocked 权威扣减的 PowerCost（含 1060 折减与低体钳制），
		// 与 ConsumedCosts（含 1060 凭证消耗）一并写入 round.Cost。
		cost := int32(0)
		var extraCosts []*pb.Reward
		if granted != nil {
			cost = granted.PowerCost
			extraCosts = granted.ConsumedCosts
		}
		res.Cost = cost
		if cost > 0 || len(extraCosts) > 0 {
			round.Cost = mohRewardsToDelta(BuildMOHSettleCosts(cost, extraCosts))
		}
		if pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID && pve.ActiveSession.Type2 != 0 {
			activeSubID = pve.ActiveSession.Type2
		}
		round.Exp = s.playerExpForBattleLocked(uid, sectionID, activeSubID, settleType)
		if !isTrialStageForSettle(pve, sectionID) {
			round.Heart = s.sectionHeartForBattleLocked(uid, sectionID, activeSubID, settleType)
		}
		round.Reward = mohRewardsToDelta(BuildMOHSettleRewardList(rewards, granted.Currency))
		round.AgExp = mohFilterAgExpToSquad(agExpList, moh.AgStart)
		res.AgExp = mohFilterAgExpPbToSquad(agExpList, moh.AgStart)
		res.Heart = round.Heart
		res.Support = append([]int32{}, supIDs...)

		// 自动分解装备 / 自动退役战姬：本轮刚入手的低星物件立刻换成资源，
		// 返还算进同一条 history[].reward（面板「合计报酬」才含这部分金币）。
		// 同步把自动分解产生的货币增量与最新背包道具快照补入 granted，确保
		// pushOnHookRoundDelta 在 6021 之前下发的 10011 含分解后的权威终值。
		sold := s.mohAutoSellLocked(uid, st, granted)
		if len(sold) > 0 {
			round.Reward = append(round.Reward, mohRewardsToDelta(sold)...)
			if granted != nil {
				sellTS := pb.NextSyncUpdateTimeMS()
				bucket := s.playerItems[uid]
				for _, rw := range sold {
					if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
						continue
					}
					defID := rw.GetDefId()
					if pb.AllowedCurrencyID(defID) {
						granted.Currency = append(granted.Currency, &pb.PlayerChangeReward{
							DefID:      defID,
							Count:      rw.GetCount(),
							UpdateTime: sellTS,
						})
					}
					if bucket != nil {
						if it := bucket[defID]; it != nil {
							cp := *it
							granted.Items = append(granted.Items, &cp)
						}
					}
				}
			}
		}
	} else {
		// t6：败北轮次补出战编队零经验条目。败北不结算、无 agExpList，
		// 空 history[].agExp 会让客户端 SetReport 按位匹配到 nil 而 :452 崩溃
		// （失败轮次恰是面板「失败 M 次」的计数来源，不可丢弃）。
		round.AgExp = s.mohDefeatAgExpLocked(uid, moh)
	}

	moh.Rounds = append(moh.Rounds, round)
	// 记录实测单轮耗时（仅在在线推进期间更新，避免被离线节流间隔自反馈污染）。
	if !moh.OfflineActive {
		prevAt := moh.LastRoundAt
		if prevAt <= 0 {
			prevAt = moh.StartedAt
		}
		if elapsed := now - prevAt; elapsed >= 5 && elapsed <= 300 {
			if moh.AvgRoundSec <= 0 {
				moh.AvgRoundSec = int32(elapsed)
			} else {
				moh.AvgRoundSec = int32((int64(moh.AvgRoundSec)*2 + elapsed) / 3)
			}
		}
	}
	moh.LastRoundAt = now
	res.Recorded = true
	res.Rounds = int32(len(moh.Rounds))

	stop := ""
	if !isWin && !st.AgainWhenFailed {
		stop = "defeat"
	}
	if stop == "" && st.StopAtMaxLv && s.mohReachedMaxLvLocked(uid, moh) {
		stop = "max_lv"
	}
	if stop == "" && int32(len(moh.Rounds)) >= limit {
		stop = "count"
	}
	if stop == "" && isWin {
		nextSubID := moh.Type2
		if nextSubID == 0 && pve.ActiveSession != nil && pve.ActiveSession.SectionID == sectionID {
			nextSubID = pve.ActiveSession.Type2
		}
		nextBaseCost := s.requiredPowerCostForBattleLocked(uid, sectionID, nextSubID, settleType, isTrialStageForSettle(pve, sectionID), now)
		nextCharge := s.resolveCounterfeitHalfEnergyLocked(uid, sectionID, settleType, nextBaseCost, moh.UsePowerItem, 1, now)
		if nextCharge.PowerCost > 0 {
			remPower := int32(0)
			if p := s.players[uid]; p != nil {
				remPower = p.Power
			}
			if remPower < nextCharge.PowerCost && !s.mohCanAutoBuyPowerLocked(uid, st) {
				stop = "power"
			}
		}
	}
	if stop != "" {
		moh.SealedAt = now
		res.Stopped = stop
		if err := s.freezeMOHFinalReportLocked(uid, pve, moh, stop); err != nil {
			moh.OfflineActive = false
			s.mohClearOnHookingOptionLocked(uid)
			s.savePlayerLocked(uid)
			return res, err
		}
		moh.OfflineActive = false
		// t226：收线时把存档里的 3008 也清回 "0"。
		//
		// 客户端那一份靠 6030 → EndOnHook() 清；服务端这一份若留着 "1"，
		// 客户端下次启动登录时 GetPlayerOptions 会把 "1" 灌回它的 m_optionDic，
		// 形成「幽灵挂机」——之后进任何一张图，收口时都按挂机口径判定
		// （CheckIsOnHookingByCount：计数 0 < 计划 ⇒ 恒真 ⇒ 地图无限 RestartSection），
		// 或者计数已满时直接崩在 MapUIControl.lua:521 的 nil msg 上。
		s.mohClearOnHookingOptionLocked(uid)
	}
	s.savePlayerLocked(uid)
	log.Printf("[MOH] round uid=%d no=%d win=%v cost=%d exp=%d reward=%d agExp=%d support=%d stop=%q",
		uid, len(moh.Rounds), isWin, res.Cost, round.Exp, len(round.Reward), len(round.AgExp), len(round.Support), stop)
	return res, nil
}

// freezeMOHFinalReportLocked 冻结自动封单终战回包。
//
// 调用方已经完成真实结算、自动分解/退役和 Rounds 追加，并已设置
// MOHSession.SealedAt。冻结失败时仍保留封单事实，由 6029 的既有会话回放
// 路径兜底，避免自动战斗状态永远无法收线。
// Caller must hold s.mu.
func (s *Store) freezeMOHFinalReportLocked(
	uid int32,
	pve *model.PlayerPveState,
	moh *model.MOHSession,
	stopped string,
) error {
	final, err := s.captureMOHFinalReportLocked(uid, moh, stopped)
	if err != nil {
		log.Printf("[MOH] final report freeze failed uid=%d instance=%s stop=%s: %v",
			uid, moh.InstanceID, stopped, err)
		return err
	}
	pve.MOHFinalReport = final
	if final != nil {
		log.Printf("[MOH] final report frozen uid=%d instance=%s play_session=%s section=%d stop=%s rounds=%d bytes=%d",
			uid, final.InstanceID, final.PlaySessionID, final.SectionID,
			final.Stopped, len(moh.Rounds), len(final.RspBytes))
	} else {
		log.Printf("[MOH] final report not frozen uid=%d instance=%s stop=%s play_session=%q",
			uid, moh.InstanceID, stopped, moh.PlaySessionID)
	}
	return nil
}

// mohClearOnHookingOptionLocked 把存档里的选项 3008 清回 "0"。
//
// 为什么每次封存都要清：客户端那份靠 6030 → MultipleOnHookControl.EndOnHook() 清，
// 但服务端若留着 "1"，客户端下次启动登录 GetPlayerOptions 会把 "1" 灌回它的
// m_optionDic，形成「幽灵挂机」——之后进任何一张图，收口都按挂机口径判定
// （MultipleOnHookControl.CheckIsOnHookingByCount 恒真 ⇒ 地图无限 RestartSection），
// 若计划计数已满则再次崩在 MapUIControl.lua:521 的 nil msg 上。
// 三条封存路径（超时长 / 计划已满 / 本轮记账后判定）都必须调用它。
func (s *Store) mohClearOnHookingOptionLocked(uid int32) {
	p := s.players[uid]
	if p == nil {
		return
	}
	if p.Options == nil {
		p.Options = make(map[int32]string, 4)
	}
	p.Options[optKeyOnHooking] = "0"
}

// mohEnsurePowerLocked 按 3006 补体力直到够一场（最多补 3 次，防一次性巨量兑换）。
//
// roundCost 是本轮的基础能源（BaseEnergyCost 的结果，t60）：判「够不够一场」
// 必须按真实成本比，旧实现恒用固定 8，目标歼灭一档 33 时会少补 25 点。
//
// Caller must hold s.mu.
func (s *Store) mohEnsurePowerLocked(uid int32, moh *model.MOHSession, st *model.MOHSettings, roundCost int32) {
	if roundCost <= 0 || st == nil {
		return
	}
	var buyType int32
	switch st.AutoBuyStrength {
	case mohBuyPowerItem:
		buyType = 1 // PhysicalconversionTable[1]：60000030 ×1 → +60 体力
	case mohBuyPowerDiamond:
		buyType = 2 // PhysicalconversionTable[2]：1002 ×30 → +60 体力（每日 20 次）
	default:
		return
	}
	for i := 0; i < 3; i++ {
		p := s.players[uid]
		if p == nil || p.Power >= roundCost {
			return
		}
		gained, itemID, err := s.buyPowerLocked(uid, buyType)
		if err != nil {
			// 次数上限 / 道具不足：静默停下（面板会显示 0 次补充）。
			return
		}
		moh.BuyPowerTimes++
		if itemID > 0 {
			moh.BuyPowerItemID = itemID
			// itemNum 记「消耗的道具个数」，一买 = 1 份（PhysicalconversionTable.Cost 恒 1/30 不等，
			// 客户端 itemNum 只做展示，取 1 与 itemAdd 同口径）。
			moh.BuyPowerItemNum++
		}
		log.Printf("[MOH] auto buy power uid=%d type=%d gained=%d item=%d times=%d",
			uid, buyType, gained, itemID, moh.BuyPowerTimes)
	}
}

// mohCanAutoBuyPowerLocked 只读检查玩家当前是否仍能按 3006 自动补充至少一次体力。
// Caller must hold s.mu.
func (s *Store) mohCanAutoBuyPowerLocked(uid int32, st *model.MOHSettings) bool {
	if st == nil {
		return false
	}
	var buyType int32
	switch st.AutoBuyStrength {
	case mohBuyPowerItem:
		buyType = 1
	case mohBuyPowerDiamond:
		buyType = 2
	default:
		return false
	}
	row, ok := PhysicalconversionTable[buyType]
	if !ok || row.Specifi <= 0 {
		return false
	}
	if row.ExchangeLimit >= 0 && buyType != 2 && s.powerBuyCountLocked(uid, buyType) >= row.ExchangeLimit {
		return false
	}
	if row.Cost > 0 && !s.costBalanceLocked(uid, row.ItemID, row.Cost) {
		return false
	}
	return true
}

// mohAutoSellLocked 按 3004/3013（装备）与 3005（战姬）退役本轮新入手的物件。
//
// 返回本次换回的资源（金币 + 材料），已由 GrantRewardsLocked 入账。
// Caller must hold s.mu.
func (s *Store) mohAutoSellLocked(uid int32, st *model.MOHSettings, granted *SettleGrantDetail) []*pb.Reward {
	if granted == nil || st == nil {
		return nil
	}
	cfg := config.GetConfigManager()
	if cfg == nil {
		return nil
	}
	out := make([]*pb.Reward, 0, 4)
	out = append(out, s.mohAutoSellEquipsLocked(uid, cfg, st, granted.Equips)...)
	out = append(out, s.mohAutoSellGirlsLocked(uid, st, granted.ArmorGirls)...)
	return out
}

// mohAutoSellEquipsLocked 分解本轮新掉落里「星级 ≤ 3004 且品质 ≤ 3013」的装备。
//
// 口径与 4010（handler/equip_ext.go:163-278）逐条同源：金币 = price * factor[q] / 100，
// 材料来自 ExtrapropdisassembleData[suit.type][star][quality][goldAttrNum].costID。
// Caller must hold s.mu.
func (s *Store) mohAutoSellEquipsLocked(uid int32, cfg *config.ConfigManager, st *model.MOHSettings, equips []*model.PlayerEquip) []*pb.Reward {
	// 3004/3013 的枚举 1 都是「不分解」（CONST.MOH_AUTO_SELL_EQUIP_TYPE.NO）。
	if st.AutoSellEquip < 2 || st.AutoSellEquipQ < 2 || len(equips) == 0 {
		return nil
	}
	factors := mohSaleFactors(cfg)
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil
	}

	ids := make([]int32, 0, len(equips))
	var gold int64
	materialSum := make(map[int32]int32, 4)
	materialOrder := make([]int32, 0, 4)
	for _, e := range equips {
		if e == nil {
			continue
		}
		// 刚掉落的装备必然未穿戴、未锁定；仍按 4010 口径复核一遍防脏数据。
		if e.AgID != 0 || e.IsLock {
			continue
		}
		equipCfg, ok := cfg.GetEquip(e.TableID)
		if !ok || equipCfg == nil {
			continue
		}
		effQuality := e.Quality
		if effQuality <= 0 {
			effQuality = equipCfg.Quality
		}
		if equipCfg.Star > st.AutoSellEquip || effQuality > st.AutoSellEquipQ {
			continue
		}
		factor := int32(100)
		if int(effQuality) >= 1 && int(effQuality) <= len(factors) {
			factor = factors[effQuality-1]
		}
		gold += int64(equipCfg.Price) * int64(factor) / 100
		for _, c := range mohEquipMaterialCost(cfg, growth, e, equipCfg) {
			if c.ItemID <= 0 || c.CostNum <= 0 {
				continue
			}
			if _, had := materialSum[c.ItemID]; !had {
				materialOrder = append(materialOrder, c.ItemID)
			}
			materialSum[c.ItemID] += c.CostNum
		}
		ids = append(ids, e.ID)
	}
	if len(ids) == 0 {
		return nil
	}

	rewards := make([]*pb.Reward, 0, 1+len(materialOrder))
	if gold > 0 {
		rewards = append(rewards, &pb.Reward{
			DefId: proto.Int32(mohCoinGold),
			Count: proto.Int32(int32(gold)),
			Type:  proto.Int32(rewardTypeOf(mohCoinGold)),
		})
	}
	sort.Slice(materialOrder, func(i, j int) bool { return materialOrder[i] < materialOrder[j] })
	for _, itemID := range materialOrder {
		if materialSum[itemID] <= 0 {
			continue
		}
		rewards = append(rewards, &pb.Reward{
			DefId: proto.Int32(itemID),
			Count: proto.Int32(materialSum[itemID]),
			Type:  proto.Int32(rewardTypeOf(itemID)),
		})
	}
	if failure, _, _ := s.commitEquipSaleLocked(uid, ids, rewards); failure != SaleOK {
		log.Printf("[MOH] auto sell equips skipped uid=%d ids=%v failure=%d", uid, ids, failure)
		return nil
	}
	log.Printf("[MOH] auto sell equips uid=%d count=%d gold=%d materialKinds=%d",
		uid, len(ids), gold, len(materialOrder))
	return rewards
}

// mohAutoSellGirlsLocked 退役本轮新入手「星级 ≤ 3005」的战姬。
//
// 返还口径与 4016（handler/armorgirl.go:237-269）同源：
// ArmorgirlData_Xls.rewards → ItemcostData 的 moneyCost + itemCost。
// Caller must hold s.mu.
func (s *Store) mohAutoSellGirlsLocked(uid int32, st *model.MOHSettings, girls []*pb.ArmorGirlInfo) []*pb.Reward {
	// 3005 枚举 1 = 否（CONST.MOH_AUTO_SELL_AG_TYPE.NO）。
	if st.AutoSellAG < 2 || len(girls) == 0 {
		return nil
	}
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return nil
	}
	cfg := config.GetConfigManager()
	ids := make([]int32, 0, len(girls))
	counts := make(map[int32]int32, 4)
	order := make([]int32, 0, 4)
	for _, info := range girls {
		if info == nil || info.GetId() <= 0 {
			continue
		}
		if info.GetStar() > st.AutoSellAG {
			continue
		}
		// 保护经验猫球（Type==6，如 10080010/11/12）与升星素材猫球（Type==2，如 10080029/30），
		// 防止挂机自动退役把刚掉落的猫球直接销毁。
		if cfg != nil {
			if agCfg, ok := cfg.GetArmorGirl(info.GetTableId()); ok && agCfg != nil {
				if agCfg.Type == 6 || agCfg.Type == 2 {
					continue
				}
			}
		}
		meta, ok := growth.Meta(info.GetTableId())
		if !ok || meta == nil || meta.Type == 6 || meta.Type == 2 || meta.Rewards <= 0 {
			continue
		}
		cost, ok := growth.ItemCost(meta.Rewards)
		if !ok || cost == nil {
			continue
		}
		entries := make([]config.ItemCostEntry, 0, len(cost.MoneyCost)+len(cost.ItemCost))
		entries = append(entries, cost.MoneyCost...)
		entries = append(entries, cost.ItemCost...)
		for _, e := range entries {
			if e.ItemID <= 0 || e.CostNum <= 0 {
				continue
			}
			if _, had := counts[e.ItemID]; !had {
				order = append(order, e.ItemID)
			}
			counts[e.ItemID] += e.CostNum
		}
		ids = append(ids, info.GetId())
	}
	if len(ids) == 0 {
		return nil
	}
	rewards := make([]*pb.Reward, 0, len(order))
	for _, itemID := range order {
		if counts[itemID] <= 0 {
			continue
		}
		rewards = append(rewards, &pb.Reward{
			DefId: proto.Int32(itemID),
			Count: proto.Int32(counts[itemID]),
			Type:  proto.Int32(rewardTypeOf(itemID)),
		})
	}
	if failure, deleted := s.commitArmorGirlSaleLocked(uid, ids, rewards); failure != ArmorGirlSaleOK {
		log.Printf("[MOH] auto retire girls skipped uid=%d ids=%v failure=%d", uid, ids, failure)
		return nil
	} else {
		log.Printf("[MOH] auto retire girls uid=%d count=%d ids=%v", uid, len(deleted), deleted)
	}
	return rewards
}

// mohReachedMaxLvLocked 判定编队里是否有战姬「从非满级变成满级」（3003 的停止条件）。
//
// 客户端口径（MultipleOnHookControl.lua:CheckIsOnHooking）比较的是「上一次判定」
// 与「本次判定」的布尔差；服务端没有逐轮布尔快照，等价物是会话起点等级：
// 起点未满级、现在满级 ⇒ 就是本次挂机期间升满的。
//
// Caller must hold s.mu.
func (s *Store) mohReachedMaxLvLocked(uid int32, moh *model.MOHSession) bool {
	growth, err := config.GetAGGrowth()
	if err != nil || growth == nil {
		return false
	}
	for _, ag := range s.mohSquadGirlsLocked(uid, moh.SquadID) {
		if ag == nil {
			continue
		}
		maxLv := growth.MaxLevel(ag.Star)
		if maxLv <= 0 || ag.Level < maxLv {
			continue
		}
		startLv := ag.Level
		if st, ok := moh.AgStart[ag.GUID]; ok && st.Level > 0 {
			startLv = st.Level
		}
		if startLv < maxLv {
			log.Printf("[MOH] max level reached uid=%d ag=%d star=%d lv=%d", uid, ag.GUID, ag.Star, ag.Level)
			return true
		}
	}
	return false
}

// SupportIDsForSquad returns owned & enabled support girl IDs for squadID (or fallback formation).
func (s *Store) SupportIDsForSquad(uid, squadID int32) []int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.supportIDsForSquadLocked(uid, squadID)
}

// BuildMOHSupportHeartPb 由「起点好感快照 + 现状」产出 offlineHistory.supportHeart。
//
// 客户端语义（work/device_lua_all/MultipleOnHookDataManager.lua:696-712）：
// id 是支援战姬的 SupportagData id（supportData = AGDataManager.GetSupportAG(id)），
// num/now 是好感原值，面板再用 GetAGHeartCurXls(id, favor) 换成好感等级；
// addCount = now - num 即「♥+N」。
//
// ids 严格为本次会话实际参与轮次的支援 id 并集（保序去重）；为空时直接返回空数组，
// 绝不回退遍历仓库起点快照 start（客户端 SetEndSupportList/InitSupportList 空数组安全渲染 0 行）。
func BuildMOHSupportHeartPb(start map[int32]int32, current map[int32]int32, ids []int32) []*pb.AgExp {
	if len(ids) == 0 {
		return []*pb.AgExp{}
	}
	out := make([]*pb.AgExp, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		last := start[id]
		now := current[id]
		if now < last {
			now = last
		}
		out = append(out, &pb.AgExp{
			Id:  proto.Int32(id),
			Num: proto.Int32(last),
			Now: proto.Int32(now),
		})
	}
	return out
}

// mohSupportHeartStartLocked 快照编队支援位的当前好感（key = 支援战姬 id）。
//
// Caller must hold s.mu.
func (s *Store) mohSupportHeartStartLocked(uid int32) map[int32]int32 {
	girls := s.playerSupportGirls[uid]
	if len(girls) == 0 {
		return nil
	}
	out := make(map[int32]int32, len(girls))
	for _, sg := range girls {
		if sg == nil || sg.ID <= 0 {
			continue
		}
		out[sg.ID] = sg.Favorability
	}
	return out
}

// mohSupportHeartCurrentLocked 读支援战姬当前好感（key = 支援战姬 id）。
//
// Caller must hold s.mu.
func (s *Store) mohSupportHeartCurrentLocked(uid int32) map[int32]int32 {
	return s.mohSupportHeartStartLocked(uid)
}

// mohDedupeIDs 保序去重（丢弃 <=0）。
func mohDedupeIDs(ids []int32) []int32 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int32]bool, len(ids))
	out := make([]int32, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// mohSaleFactors 取装备出售金币的品质系数（SystemconfigData_Xls[99900109].data2）。
// 与 handler/equip_ext.go:163-170 同源，缺行时退回 nil（调用方按 100 = 1.0 倍）。
func mohSaleFactors(cfg *config.ConfigManager) []int32 {
	const sysCfgEquipSellFactor = 99900109
	if sc, ok := cfg.GetSystemConfig(sysCfgEquipSellFactor); ok && sc != nil {
		if arr := sc.Data2Ints(); len(arr) > 0 {
			return arr
		}
	}
	return nil
}

// mohEquipMaterialCost 复算单件装备的可回收材料（照抄 EquipDataManager.GetEquipCastReturn，
// client_dump/lua/Data/EquipDataManager.lua:922-945；与 handler/equip_ext.go:205-227 同源）。
func mohEquipMaterialCost(cfg *config.ConfigManager, growth *config.AGGrowth, e *model.PlayerEquip, equipCfg *config.EquipConfig) []config.ItemCostEntry {
	if e.ExtraQuality != 0 && e.ExtraQuality != equipCfg.Star {
		return nil
	}
	suit, ok := cfg.GetEquipSuit(e.SuitID)
	if !ok || suit == nil {
		return nil
	}
	goldAttrNum := int32(0)
	for _, a := range e.ExtraAttrs {
		if a.Intensify == 5 {
			goldAttrNum++
		}
	}
	row, ok := cfg.GetDisassemble(suit.Type, equipCfg.Star, e.Quality, goldAttrNum)
	if !ok || row == nil {
		return nil
	}
	itemCost, ok := growth.ItemCost(row.CostID)
	if !ok || itemCost == nil {
		return nil
	}
	return itemCost.ItemCost
}

// MOHAutoSellGirlsForTest 暴露挂机自动退役战姬判定（mohAutoSellGirlsLocked）供跨包单测使用。
func (s *Store) MOHAutoSellGirlsForTest(uid int32, autoSellAG int32, girls []*pb.ArmorGirlInfo) []*pb.Reward {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mohAutoSellGirlsLocked(uid, &model.MOHSettings{AutoSellAG: autoSellAG}, girls)
}
