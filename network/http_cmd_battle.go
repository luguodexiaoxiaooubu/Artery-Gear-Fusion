package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：战斗进图与结算 / PvP / 世界Boss / RTA / Roguelike / 章节扫荡（2002-2013、16001、6027-6037、13000-13012、220001-220009、300000-300020、350000-350019）
// 共 17 个 case 子句 / 55 个 CmdID。

import (
	"errors"
	"log"
	"server/game"
	"server/handler"
	"server/model"
	"server/pb"
	"server/storage"

	"google.golang.org/protobuf/proto"
)

// servePve 处理 CmdID 2005。
func (g *HTTPGateway) servePve(call *httpCall) {
	pveReq := &pb.Pve{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, pveReq); err != nil {
			call.logBodyDecodeFail("Pve", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	resp, err := g.pveHandler.HandlePve(uid, pveReq)
	if err != nil {
		log.Printf("[HTTP] HandlePve error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal Pve_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	// t4 异化航点修复：在 2005 Pve 回包尾随下发 3004 StorePush（全量商店货架）。
	// 根因：客户端进入异化航点（UIWeekBossCtrl.lua:116）时同步调用 StoreDataManager.getGoodList(65000001)，
	// 若此前未收到 3004 推送，goodlists 变量仍为 nil，会报 LuaException: :423: attempt to index upvalue 'goodlists' (a nil value)
	// 并中断 InitWeeklyBossList 关卡列表和 CurrentTitle 的渲染，导致异化航点界面大面积白屏、列表与标题空白。
	// 此处附带推送 3004，确保客户端收到 2005 进入副本/周BOSS前其 Store 数据与 goodlists 已完整就绪。
	if g.m03Handler != nil && g.m03Handler.Ext != nil {
		if storeListBody, err := g.m03Handler.Ext.BuildStoreListPush(uid); err == nil && len(storeListBody) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_StorePush)),
				BodyBytes: storeListBody,
			})
		}
	}

	g.finish(call)
}

// serveChoiceSection 处理 CmdID 2002。
func (g *HTTPGateway) serveChoiceSection(call *httpCall) {
	csReq := &pb.ChoiceSection{}
	if err := proto.Unmarshal(call.req.BodyBytes, csReq); err != nil {
		call.logBodyDecodeFail("ChoiceSection", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	beforeCurr, hasBeforeCurr := snapshotFullCurrency(g.store, uid)
	resp, err := g.pveHandler.HandleChoiceSection(uid, csReq)
	if err != nil {
		log.Printf("[HTTP] HandleChoiceSection error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal ChoiceSection_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	// PVE-4：热熔裂缝刺激剂（2002 ChoiceSection.power>0）在进图时原子扣除金币，
	// 此处比对前后货币快照并附带 10011 PlayerChangeInfo，确保客户端在进图及战败/撤退结算后金币余额实时同步。
	if hasBeforeCurr {
		if afterCurr, ok := snapshotFullCurrency(g.store, uid); ok {
			if delta := CurrencyDelta(beforeCurr, afterCurr); len(delta) > 0 {
				pc := &pb.PlayerChangeInfo{Currency: delta}
				if pcBytes, mErr := pb.MarshalPlayerChangeInfo(pc); mErr == nil && len(pcBytes) > 0 {
					call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
						Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
						BodyBytes: pcBytes,
					})
				}
			}
		}
	}

	g.finish(call)
}

// serveSettleAccounts 处理 CmdID 2003。
func (g *HTTPGateway) serveSettleAccounts(call *httpCall) {
	saReq := &pb.SettleAccounts{}
	if err := proto.Unmarshal(call.req.BodyBytes, saReq); err != nil {
		call.logBodyDecodeFail("SettleAccounts", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, uid)
	beforeCurr, _ := snapshotFullCurrency(g.store, uid)
	// t228：指挥官等级经验同样要在结算前打点，用于判断是否要补 10011 的
	// levelInfo 段（客户端只有登录与 10011 两处会更新 playerLevelExp）。
	beforeLv, beforeExp, beforeMax, _ := g.store.PlayerLevelExpSnapshot(uid)

	resp, push, granted, err := g.pveHandler.HandleSettleAccounts(uid, saReq)
	if err != nil {
		log.Printf("[HTTP] HandleSettleAccounts error: %v", err)
		if errors.Is(err, handler.ErrSettleWinNotVerified) || errors.Is(err, handler.ErrSettleSectionMismatch) {
			g.sendError(call.w, int32(pb.ErrorEnum_ErrorEnum_NotFightEnd))
			return
		}
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal SettleAccounts_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendDisplayPush(call, uid)
	// t231：结算成功后补一帧 2006 PvePush。讨伐面板的「已通关 / 下一阶段解锁」
	// 读的是 PveDataManager.counterfeitCopies（客户端 PveDataManager.lua:141-148
	// 按 group.id 合并），而 2003 回包本身不带这一段；不推这一帧，玩家打完
	// 关掉战斗回到讨伐面板看到的仍是战前状态（实机现场 22:42:36 判胜成功、
	// 面板依旧「第一阶段可打、第二阶段起上锁」）。
	g.appendPvePush(call.trailingPushes, uid)
	if push != nil {
		pushBytes, mErr := proto.Marshal(push)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal ChapterListPush (2003): %v", mErr)
		} else if len(pushBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.Cmd_ChapterListPush)),
				BodyBytes: pushBytes,
			})
		}
	}

	// 10011 PlayerChangeInfo trailing push: 同步战斗消耗体力、获得的货币、
	// 通关掉落道具（field 4）与新装备（field 5，t2）。
	//
	// 货币与体力一起进 currencyInfo（1009），并额外附 powerInfo 段（field 6）：
	// 客户端体力条同时监听这两条路径，只发 currency 在个别版本里不会刷新
	// Power 面板的 time/num。powerInfo 用 BuildPowerInfo 统一保证必填字段。
	// 道具/装备来自 SettleBattle 的入包快照 granted（弹窗 rewards 与背包同源）。
	if afterCurr, ok := snapshotFullCurrency(g.store, uid); ok {
		pc := &pb.PlayerChangeInfo{Currency: CurrencyDelta(beforeCurr, afterCurr)}
		if beforeCurr.Power != afterCurr.Power {
			if _, pt, ok2 := g.store.PowerSnapshot(uid); ok2 {
				pc.Power = game.BuildPowerInfo(afterCurr.Power, pt)
			}
		}
		// t228：等级或经验变了就补 levelInfo（客户端只认这一段）。
		// 客户端 SetPlayerLevelExp(msg.levelInfo, msg.powerInfo) 用 tostring(power) 判空，
		// 当体力消耗恰好等于升级回体（limitUp）导致净差为 0 时也必须补发 powerInfo。
		if lv, cur, max, ok3 := g.store.PlayerLevelExpSnapshot(uid); ok3 && (lv != beforeLv || cur != beforeExp || max != beforeMax) {
			pc.LevelInfo = &pb.LevelExp{
				Level:  proto.Int32(lv),
				CurExp: proto.Int32(cur),
				MaxExp: proto.Int32(max),
			}
			if pc.Power == nil {
				if pwCur, pt, ok2 := g.store.PowerSnapshot(uid); ok2 {
					pc.Power = game.BuildPowerInfo(pwCur, pt)
				}
			}
		}
		if granted != nil {
			// CurrencyDelta(beforeCurr, afterCurr) 已产出全部 12 具名货币 + 220 扩展货币的
			// 操作后权威绝对余额终值；granted.Currency 仅承载本次掉落增量（delta），严禁
			// 覆写 pc.Currency[idx].Count（否则客户端 CoinDataManager.SetDataFromPushData
			// 会把主界面金币覆写成单场掉落量）。仅对净差为 0 未出现在 CurrencyDelta 中、
			// 但本次确实发生过发放/扣费的合法币种，从 Store 补拉权威绝对终值。
			seenCurr := make(map[int32]bool, len(pc.Currency))
			for _, cr := range pc.Currency {
				seenCurr[cr.DefID] = true
			}
			ensureCurrBalance := func(defID int32) {
				if defID <= 0 || seenCurr[defID] || !pb.AllowedCurrencyID(defID) {
					return
				}
				seenCurr[defID] = true
				bal := g.store.CurrencyBalance(uid, defID)
				pc.Currency = append(pc.Currency, pb.PlayerChangeReward{
					DefID:      defID,
					Count:      bal,
					UpdateTime: pb.NextSyncUpdateTimeMS(),
				})
				if defID == pb.CoinStrength && pc.Power == nil {
					if _, pt, ok2 := g.store.PowerSnapshot(uid); ok2 {
						pc.Power = game.BuildPowerInfo(bal, pt)
					}
				}
			}
			for _, gcr := range granted.Currency {
				if gcr != nil {
					ensureCurrBalance(gcr.DefID)
				}
			}
			for _, cost := range granted.ConsumedCosts {
				if cost != nil {
					ensureCurrBalance(cost.GetDefId())
				}
			}
			itemIdx := make(map[int32]int, len(granted.Items))
			for _, it := range granted.Items {
				if it == nil || it.ID <= 0 || it.Count < 0 {
					continue
				}
				entry := pb.PlayerChangeItem{
					ID:         it.ID,
					Count:      it.Count,
					UpdateTime: it.UpdateTime,
				}
				if idx, ok := itemIdx[it.ID]; ok {
					pc.Items[idx] = entry
				} else {
					itemIdx[it.ID] = len(pc.Items)
					pc.Items = append(pc.Items, entry)
				}
				ensureCurrBalance(it.ID)
			}
			for _, e := range granted.Equips {
				if e == nil {
					continue
				}
				pc.Equips = append(pc.Equips, storage.EquipToPb(e))
			}
			for _, ag := range granted.ArmorGirls {
				if ag == nil {
					continue
				}
				pc.ArmorGirls = append(pc.ArmorGirls, ag)
			}
			// t25 验收 1：本次获得经验或好感更新的出战战姬用 game.BuildArmorGirlInfo 按落库后
			// 状态重建并追加进 pc.ArmorGirls（granted 里已有的按 guid 去重）。
			if resp != nil {
				pc.ArmorGirls = buildBattleArmorGirlInfos(g.store, uid, pc.ArmorGirls, resp.GetAgExp(), resp.GetHeart())
			}
			for _, scb := range granted.SuperCatBalls {
				if scb != nil {
					pc.SuperCatBalls = append(pc.SuperCatBalls, game.SuperCatBallToWire(scb))
				}
			}
			for _, fid := range granted.Fashions {
				appendArmorGirlFashionDelta(pc, fid)
			}
			pc.HeadIcons = append(pc.HeadIcons, granted.HeadIcons...)
			pc.HeadIconFrames = append(pc.HeadIconFrames, granted.HeadFrames...)
			pc.NameCards = append(pc.NameCards, granted.NameCards...)
			pc.CommanderBGs = append(pc.CommanderBGs, granted.CommanderBGs...)
		}
		if pb.HasPlayerChangeDelta(pc) {
			if pcBytes, err := pb.MarshalPlayerChangeInfo(pc); err == nil && len(pcBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
					BodyBytes: pcBytes,
				})
			}
		}
	}

	// t3：支援解锁 4034 增量推送。granted.NewSupports 仅本次新增（幂等
	// 为空则不发；客户端 AddNewSupportAG 纯追加无去重，禁止发全量）。
	if granted != nil && len(granted.NewSupports) > 0 {
		if supBytes := marshalSupportArmorGirlPush(granted.NewSupports); len(supBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_SupportArmorGirlPush)),
				BodyBytes: supBytes,
			})
		}
	}

	// 支援解锁同步补 10011 图鉴组：4034 只写 AGDataManager 的支援列表，
	// 支援面板“已拥有”读的是 m_HandbookData[5]；缺这一帧时本次结算后面板
	// 仍显示“未获得”。与上面的货币/道具 10011 分开成帧，保证 NewSupports
	// 非空时必定下发（不依赖货币快照是否成功）。
	if granted != nil && len(granted.NewSupports) > 0 && g.handbookHandler != nil {
		if hb := g.handbookHandler.BuildSupportUnlockDelta(granted.NewSupports); hb != nil {
			if hbBytes, err := pb.MarshalPlayerChangeInfo(hb); err == nil && len(hbBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
					BodyBytes: hbBytes,
				})
			}
		}
	}

	if resp != nil && resp.GetIsWin() && resp.GetHeart() > 0 {
		if heartBytes := buildBattleArmorGirlHeartPushBytes(g.store, uid, resp.GetAgExp(), resp.GetSupport()); len(heartBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush)),
				BodyBytes: heartBytes,
			})
		}
	}

	// 2006 PvePush 已在上方 line 120（HandleSettleAccounts 完成后）统一下发单帧最新状态，
	// 此处不再按 Spire/EventQuest/Material/DarkArea 重复追加，避免同包出现两帧重复 2006。
	if resp != nil && resp.GetIsWin() {
		// t8 训练同会话可见：胜利已把本关 PassCount 写进存档，trainingProgress
		// 下次 10028 即为 CanGet；随本包同连补推一帧 10028，客户端
		// DataManager.OnExperiencePushCallBack 直接 InitData（已证实线协议），
		// 无需重启或重发 10002。不新增协议，仅复用登录首推的同一推送。
		if expBytes := g.experienceHandler.BuildExperiencePush(uid); len(expBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ExperiencePush)),
				BodyBytes: expBytes,
			})
		}
		// t9 图鉴：本关若同时是一个图鉴解锁组（组 id == 关卡 sectionId，例如
		// 1-1 = 16100101 → 图鉴事件 10100110），SettleBattle 已把本关写成
		// Pass，这里补一帧 10011（handbook = field 18）让图鉴页 x/y 当次 +1。
		// 客户端 HandbookDataManager.UpdateData(:399-431) → AddData(:435-497)
		// 是纯增量 upsert（m_HandbookData[type][eventID] = time），单组即可；
		// 无对应组时返回 nil，绝不产生空包或未通关的假解锁。
		if g.handbookHandler != nil {
			if hbDelta := g.handbookHandler.BuildSectionUnlockDelta(uid, resp.GetSectionId()); hbDelta != nil {
				if hbBytes, err := pb.MarshalPlayerChangeInfo(hbDelta); err == nil && len(hbBytes) > 0 {
					call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
						Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
						BodyBytes: hbBytes,
					})
				}
			}
		}
	}

	if resp != nil && resp.GetErrorCode() == int32(pb.Err_Success) && g.activityHandler != nil {
		if eventID := g.activityHandler.ResolveActivityEventID(resp.GetSectionId(), resp.GetType1(), resp.GetType2(), 0); eventID > 0 {
			if agBytes := g.activityHandler.BuildActivityGroupPush(uid, eventID); len(agBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ActivityGroupPush)),
					BodyBytes: agBytes,
				})
			}
		}
	}

	g.finish(call)
}

// serveSettleSpecialSection 处理 CmdID 2010。
func (g *HTTPGateway) serveSettleSpecialSection(call *httpCall) {
	ssReq := &pb.SpecialSectionSettle{}
	if err := proto.Unmarshal(call.req.BodyBytes, ssReq); err != nil {
		call.logBodyDecodeFail("SettleSpecialSection", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// t69 G2 同式：结算前打快照，成功后把货币/道具变化拼成 10011 增量推送。
	// 星奖励走 GrantRewardsLocked 入库（storage 内），差值即真实增量。
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	resp, push, err := g.pveHandler.HandleSettleSpecialSection(uid, ssReq)
	if err != nil {
		log.Printf("[HTTP] HandleSettleSpecialSection error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	// t9 图鉴：剧情关（如 1-ST1 = 16900101 → 事件 10100120）结算成功后同样
	// 补一帧 10011 handbook 增量，图鉴页无需退回大厅重登即可看到进度。
	if g.handbookHandler != nil {
		if hbDelta := g.handbookHandler.BuildSectionUnlockDelta(uid, ssReq.GetId()); hbDelta != nil {
			if hbBytes, err := pb.MarshalPlayerChangeInfo(hbDelta); err == nil && len(hbBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
					BodyBytes: hbBytes,
				})
			}
		}
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal StorySection_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendDisplayPush(call, uid)
	if push != nil {
		pushBytes, mErr := proto.Marshal(push)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal ChapterListPush (2010): %v", mErr)
		} else if len(pushBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.Cmd_ChapterListPush)),
				BodyBytes: pushBytes,
			})
		}
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) && ssReq.GetType1() != 0 && g.activityHandler != nil {
		if chapters := g.activityHandler.BuildActivityGroupChapters(uid, ssReq.GetType1()); len(chapters) > 0 {
			if agBytes := pb.MarshalActivityGroupPush(ssReq.GetType1(), chapters); len(agBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ActivityGroupPush)),
					BodyBytes: agBytes,
				})
			}
		}
	}

	g.finish(call)
}

// appendDisplayPush 把 2012 DisplayPush（章节/关卡可见性表）放进 HTTP
// initialPush 槽位，保证它在主回包之前到达客户端。
//
// 【为什么必须排在主包之前，而不是 2008 之前】
// 客户端是否给某个节点建格子，取决于 2012 里那份 display 表：
//
//	ChapterSectionConfigDataManager.CheckIsDisplay → display == 0 ⇒ return false
//	APK 运行版 LaySectionCell 开头：if not CheckIsDisplay(...) then return end
//
// 2010 主包的回调链是 UpdateChapterInfo → RefreshSectionGrid，刷新是同步的。
// 结算把下一关从 Locked 抬成 Unlock 时，如果 2012 还在 trailingPush，刷新时
// 客户端手里仍是登录时那份 display=0 的旧表，新解锁节点会被 LaySectionCell
// 直接 return —— 跳过剧情后 1-10 不出现就是这个原因。放进 initialPush 后，
// 同一响应内 2012 先于 2010 被消费，display 表已经是新值。
// 2008 继续留在 trailingPush：主包之后更新章节数据即可。
func (g *HTTPGateway) appendDisplayPush(call *httpCall, uid int32) {
	body, err := handler.BuildDisplayPush(uid, g.store)
	if err != nil || len(body) == 0 {
		return
	}
	if call.initialPushes == nil {
		call.initialPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
	}
	call.initialPushes.PushBodys = append(call.initialPushes.PushBodys, &pb.PushBody{
		Header:    proto.Int32(pb.CmdDisplayPush),
		BodyBytes: body,
	})
	log.Printf("[PVE] initial 2012 DisplayPush bytes=%d uid=%d", len(body), uid)
}

// serveGetChestReward 处理 CmdID 2007。
func (g *HTTPGateway) serveGetChestReward(call *httpCall) {
	gcrReq := &pb.GetChestReward{}
	if err := proto.Unmarshal(call.req.BodyBytes, gcrReq); err != nil {
		call.logBodyDecodeFail("GetChestReward", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// t69 G2：领奖前打快照，成功后把「金币/钻石/道具」变化拼成 10011
	// 增量推送。宝箱奖励走 GrantRewardsLocked 入库，因此这里的差值就是
	// 客户端需要同步的真实增量（不靠客户端本地猜）。
	before := g.snapshotPlayerDelta(uid)
	resp, push, err := g.pveHandler.HandleGetChestReward(uid, gcrReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetChestReward error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetChestReward_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	// 2007 只推单章 2008（宝箱状态变化）；2012 仍是全量快照，且必须排在 2008 之前，
	// 与 2003/2010 同序（客户端先更新可见性表，再由 2008 触发章节图重建）。
	g.appendDisplayPush(call, uid)
	if push != nil {
		pushBytes, mErr := proto.Marshal(push)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal ChapterListPush (2007): %v", mErr)
		} else if len(pushBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.Cmd_ChapterListPush)),
				BodyBytes: pushBytes,
			})
		}
	}

	g.finish(call)
}

// serveRaidSpire 处理 CmdID 2011。
func (g *HTTPGateway) serveRaidSpire(call *httpCall) {
	rsReq := &pb.RaidSpire{}
	if err := proto.Unmarshal(call.req.BodyBytes, rsReq); err != nil {
		call.logBodyDecodeFail("RaidSpire", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.pveHandler.HandleRaidSpire(uid, rsReq)
	if err != nil {
		log.Printf("[HTTP] HandleRaidSpire error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		g.appendPvePush(call.trailingPushes, uid)
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal RaidSpire_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveSkipReward 处理 CmdID 2013。
func (g *HTTPGateway) serveSkipReward(call *httpCall) {
	srReq := &pb.SkipReward{}
	if err := proto.Unmarshal(call.req.BodyBytes, srReq); err != nil {
		call.logBodyDecodeFail("SkipReward", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// 2013 扫荡会扣能源/跳过券并向背包装备：先打快照，成功后补推单帧 10011
	// （appendPlayerDelta 统一涵盖货币/道具/EquipIDs 新增装备/战姬/等级，避免重复推第二帧 10011）。
	g.armFunctionOpenSnapshot(call, uid)
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.pveHandler.HandleSkipReward(uid, srReq)
	if err != nil {
		log.Printf("[HTTP] HandleSkipReward error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal SkipReward_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveGetMopUpReward 处理 CmdID 16001。
func (g *HTTPGateway) serveGetMopUpReward(call *httpCall) {
	mopReq := &pb.GetMopUpReward{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, mopReq); err != nil {
			call.logBodyDecodeFail("GetMopUpReward", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		// P0-2: 未知 token 显式拒绝（1000 TokenError），不再落到 100001 名下执行
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	// t12：16001 现在会真实发奖（GrantRewardsLocked 入账 + 落盘），所以必须
	// 用存档差分补 10011 玩家变更推送 —— 否则扫荡拿到的金币/道具要等下一次
	// 全量同步才可见，实机表现为「弹了扫荡奖励面板但资源数字没变」。
	before := g.snapshotPlayerDelta(uid)
	resp, err := g.pveHandler.HandleGetMopUpReward(uid, mopReq)
	if err != nil {
		log.Printf("[HTTP] HandleGetMopUpReward error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal GetMopUpReward_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if resp.GetErrorCode() == int32(pb.Err_Success) && len(resp.GetRewards()) > 0 {
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		// 扫荡不改 mopup 之外的 pve 结构，但 MopupClaimed 变化后 mopup 应从 1 变 0；
		// 补一帧 2006 PvePush 让主城/页签的红点与「可扫荡」状态立刻收敛，
		// 避免玩家反复点扫荡触发空发放请求。
		g.appendPvePush(call.trailingPushes, uid)
	}

	g.finish(call)
}

// serveQuitButtle 处理 CmdID 2009。
// HOLD-SYS-01：先执行 resolveUID 会话鉴权，中止任何后台离线代理 worker；
// 若存在离线托管代理作战的已完成轮次，先封存并在 initialPushes（主包之前）推送 6029 战报，
// 使客户端 UIMainCtrl.OnQuitButtle 在收到 2009 后立即弹出 UIMultipleOnHookEnd 展示已打轮次；
// 再原子清理活跃战斗会话（ActiveSession / MapCarryover）、残留 MOH 挂机会话与 SectionClearedEvents。
func (g *HTTPGateway) serveQuitButtle(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	if g.store != nil {
		if offlineRsp, hasReport := g.store.SealAndConsumeOfflineMOHForQuit(uid); hasReport && offlineRsp != nil && len(offlineRsp.GetHistory()) > 0 {
			if raw6029, mErr := proto.Marshal(offlineRsp); mErr != nil {
				log.Printf("[MOH][OFFLINE] 2009 initial 6029 marshal failed uid=%d: %v", uid, mErr)
			} else {
				if call.initialPushes == nil {
					call.initialPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
				}
				call.initialPushes.PushBodys = append(call.initialPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_OfflineSettleAccounts)),
					BodyBytes: raw6029,
				})
				g.appendOfflineSettleDeltaSync(call, uid, offlineRsp)
				log.Printf("[MOH][OFFLINE] 2009 QuitButtle sealed & attached initial 6029 uid=%d rounds=%d", uid, len(offlineRsp.GetHistory()))
			}
		}
		g.store.ClearActiveBattleSession(uid)
	}
	quitResp := &pb.QuitButtle_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)),
	}
	var err error
	call.mainMsgBody, err = proto.Marshal(quitResp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal QuitButtle_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveBuyEventQuest 处理 CmdID 6027。
func (g *HTTPGateway) serveBuyEventQuest(call *httpCall) {
	buyReq, err := pb.UnmarshalBuyEventQuestReq(call.req.BodyBytes)
	if err != nil {
		call.logBodyDecodeFail("BuyEventQuest", err)
		g.sendError(call.w, 9998)
		return
	}
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(uid)
	_, _, code := g.store.EventQuestBuyTimes(uid, buyReq.EventQuestGroupID, buyReq.Time)
	rsp := &pb.BuyEventQuestRsp{ErrorCode: code}
	if code == int32(pb.Err_Success) {
		rsp.EventGroup = g.store.EventQuestGroupSnapshot(uid, buyReq.EventQuestGroupID)
	}
	call.mainMsgBody, err = pb.MarshalBuyEventQuestRsp(rsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal BuyEventQuestRsp: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	if code == int32(pb.Err_Success) {
		// 买次数花的是钻石(1002)，必须下发 10011 增量，否则大厅钻石不刷新。
		g.appendPlayerDelta(call.trailingPushes, uid, before)
		// 次数/已买次数落进 PlayerEventQuest，补一帧 2006 PvePush 让资源页签
		// 的「剩余/上限」与加号按钮立即刷新（回包里虽已带 eventGroup，但客户端
		// 走的是 UpdateEventQuestTimes 单组替换；PvePush 与 2005 同源，二者
		// 一致可避免两处渲染不同步）。
		g.appendPvePush(call.trailingPushes, uid)
	}

	g.finish(call)
}

// serveTeamRecommend 处理 CmdID 6034。
func (g *HTTPGateway) serveTeamRecommend(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	if g.spireHandler == nil {
		g.sendError(call.w, 9998)
		return
	}
	rspBytes, err := g.spireHandler.HandleTeamRecommend(uid, call.req.BodyBytes)
	if err != nil {
		log.Printf("[HTTP] HandleTeamRecommend error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = rspBytes

	g.finish(call)
}

// serveApplyRecommendTeam 处理 CmdID 6035。
func (g *HTTPGateway) serveApplyRecommendTeam(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	artRsp, err := g.spireHandler.Handle(uid, pb.CmdEnum(call.req.MsgID), call.req.BodyBytes)
	if err != nil {
		log.Printf("[HTTP] HandleApplyRecommendTeam error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = artRsp

	g.finish(call)
}

// serveSpireRanking 处理 CmdID 6036。
func (g *HTTPGateway) serveSpireRanking(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	srRsp, err := g.spireHandler.Handle(uid, pb.CmdEnum(call.req.MsgID), call.req.BodyBytes)
	if err != nil {
		log.Printf("[HTTP] HandleSpireRanking error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = srRsp

	g.finish(call)
}

// serveSpireFastRanking 处理 CmdID 6037。
func (g *HTTPGateway) serveSpireFastRanking(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	sfrRsp, err := g.spireHandler.Handle(uid, pb.CmdEnum(call.req.MsgID), call.req.BodyBytes)
	if err != nil {
		log.Printf("[HTTP] HandleSpireFastRanking error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = sfrRsp

	g.finish(call)
}

// serveGroup39PvPMain 处理 CmdID 13000, 13001, 13002, 13003, 13004, 13005, 13007, 13008, 13012, 220001, 220002, 220003, 220004, 220005, 220006, 220007, 220008, 220009, 300000, 300019, 300020, 350000, 350001, 350002, 350003, 350004, 350005, 350006, 350007, 350010, 350011, 350012, 350013, 350014, 350015, 350016, 350017, 350018, 350019。
func (g *HTTPGateway) serveGroup39PvPMain(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	isTaskProgressCmd := pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_WorldBossSettleAccounts ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_WorldBossSweep ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_PvPSettleAccounts ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_PvPRefresh ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_PvPChallengeTimesBuy ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_ConfirmEvent ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_RogueBattleSettle ||
		pb.CmdEnum(call.req.MsgID) == pb.CmdEnum_CmdEnum_QuitChapterSettle
	var beforeTasks []*model.PlayerTaskProgress
	if isTaskProgressCmd && g.store != nil && g.taskHandler != nil {
		beforeTasks, _ = g.store.TaskSnapshot(uid)
	}
	combatReply, combatHandled := g.mCombatHandler.Handle(uid, pb.CmdEnum(call.req.MsgID), call.req.BodyBytes)
	if !combatHandled {
		log.Printf("[HTTP] combat unhandled cmd %d", call.req.MsgID)
		g.sendError(call.w, 9998)
		return
	}
	for _, ps := range combatReply.Pushes {
		pushBody := &pb.PushBody{
			Header:    proto.Int32(ps.CmdID),
			BodyBytes: ps.Body,
		}
		if ps.CmdID == int32(pb.CmdEnum_CmdEnum_WorldBossSeasonSettlePush) {
			if call.initialPushes == nil {
				call.initialPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
			}
			call.initialPushes.PushBodys = append(call.initialPushes.PushBodys, pushBody)
			continue
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, pushBody)
	}
	// t90：肉鸽 350005/350006 与 PVP 13002/13003/13008 的 handler 直接返回 Sync（没有 before/after delta），
	// HTTP 侧必须像 TCP handleCombatDomainCmd 一样补推 10011，否则发奖/扣钻后客户端数值不刷新。
	if combatReply.Sync != nil {
		g.appendHandlerSync(call.trailingPushes, uid, combatReply.Sync)
	}
	// 对齐 TCP handleCombatDomainCmd：世界 Boss 结算/扫荡、演习结算/付费刷新/买次数产生任务进度增量时即时推 8003/8006。
	if isTaskProgressCmd && g.store != nil && g.taskHandler != nil {
		afterTasks, _ := g.store.TaskSnapshot(uid)
		newly := g.store.ConsumeNewlyFinishedTaskIDs(uid)
		if len(newly) > 0 || taskProgressListChanged(beforeTasks, afterTasks) {
			tlBytes, extra := g.taskHandler.BuildTaskListPushWithNewly(uid)
			newly = mergeUniqueTaskIDs(newly, extra)
			if len(tlBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_TaskListPush)),
					BodyBytes: tlBytes,
				})
			}
			if push8006 := pb.MarshalFinishTaskPush(newly); len(push8006) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_FinishTaskPush)),
					BodyBytes: push8006,
				})
			}
		}
	}
	call.mainMsgBody = combatReply.Rsp

	g.finish(call)
}

// buildBattleArmorGirlInfos 按 2003 / 6029 / MOH 轮次结算出的 agExp 与 heart，重建受经验或好感影响的出战战姬快照。
func buildBattleArmorGirlInfos(store *storage.Store, uid int32, base []*pb.ArmorGirlInfo, agExp []*pb.AgExp, heart int32) []*pb.ArmorGirlInfo {
	if store == nil || uid <= 0 || len(agExp) == 0 {
		return base
	}
	seenAG := make(map[int32]bool, len(base)+len(agExp))
	for _, ag := range base {
		if ag != nil {
			seenAG[ag.GetId()] = true
		}
	}
	for _, e := range agExp {
		if e == nil || (e.GetNum() <= 0 && heart <= 0) || seenAG[e.GetId()] {
			continue
		}
		if fresh, ok := store.ArmorGirlInfoByGUID(uid, e.GetId()); ok && fresh != nil {
			base = append(base, fresh)
			seenAG[e.GetId()] = true
		}
	}
	return base
}

// buildBattleArmorGirlHeartPushBytes 构造并编码 4017 ArmorGirlHeart_S2C_Push（出战战姬与支援战姬好感）。
func buildBattleArmorGirlHeartPushBytes(store *storage.Store, uid int32, agExp []*pb.AgExp, supportIDs []int32) []byte {
	if store == nil || uid <= 0 {
		return nil
	}
	agH, supH := store.BuildBattleHeartPushData(uid, agExp, supportIDs)
	if len(agH) == 0 && len(supH) == 0 {
		return nil
	}
	push4017 := &handler.ArmorGirlHeartPush{}
	for _, it := range agH {
		push4017.ArmorGirlHeart = append(push4017.ArmorGirlHeart, &handler.ArmorGirlHeartItem{
			ID:      it.ID,
			Value:   it.Value,
			LevelUp: it.LevelUp,
		})
	}
	for _, it := range supH {
		push4017.SupportGirlHeart = append(push4017.SupportGirlHeart, &handler.ArmorGirlHeartItem{
			ID:      it.ID,
			Value:   it.Value,
			LevelUp: it.LevelUp,
		})
	}
	return handler.EncodeArmorGirlHeartPush(push4017)
}

func collectOfflineSettleSyncTargets(store *storage.Store, uid int32, offlineRsp *pb.OfflineSettleAccounts_S2C) ([]*pb.AgExp, []int32, int32) {
	if offlineRsp == nil {
		return nil, nil, 0
	}
	agOrder := make([]int32, 0, 5)
	deltaByAG := make(map[int32]int32, 5)
	seenAG := make(map[int32]bool, 5)
	supOrder := make([]int32, 0, 4)
	seenSup := make(map[int32]bool, 4)
	maxRoundHeart := int32(0)

	addAG := func(id, delta int32) {
		if id <= 0 {
			return
		}
		if !seenAG[id] {
			seenAG[id] = true
			agOrder = append(agOrder, id)
		}
		if delta > 0 {
			deltaByAG[id] += delta
		}
	}
	addSup := func(id int32) {
		if id <= 0 || seenSup[id] {
			return
		}
		seenSup[id] = true
		supOrder = append(supOrder, id)
	}

	for _, h := range offlineRsp.GetHistory() {
		if h == nil || !h.GetIsWin() {
			continue
		}
		if h.GetHeart() > maxRoundHeart {
			maxRoundHeart = h.GetHeart()
		}
		for _, sid := range h.GetSupport() {
			addSup(sid)
		}
		for _, e := range h.GetAgExp() {
			if e == nil || e.GetId() <= 0 || (e.GetNum() <= 0 && h.GetHeart() <= 0) {
				continue
			}
			addAG(e.GetId(), e.GetNum())
		}
	}
	if oh := offlineRsp.GetOfflineHistory(); oh != nil {
		for _, ah := range oh.GetAgHeart() {
			if ah != nil && ah.GetId() > 0 && ah.GetNow() > ah.GetNum() {
				if maxRoundHeart == 0 {
					maxRoundHeart = ah.GetNow() - ah.GetNum()
				}
				addAG(ah.GetId(), 0)
			}
		}
		if maxRoundHeart > 0 {
			for _, sh := range oh.GetSupportHeart() {
				if sh != nil {
					addSup(sh.GetId())
				}
			}
			if len(supOrder) == 0 && store != nil {
				for _, sid := range store.SupportIDsForSquad(uid, offlineRsp.GetOfflineReport().GetSquadId()) {
					addSup(sid)
				}
			}
		}
	}
	agExpSync := make([]*pb.AgExp, 0, len(agOrder))
	for _, id := range agOrder {
		agExpSync = append(agExpSync, &pb.AgExp{
			Id:  proto.Int32(id),
			Num: proto.Int32(deltaByAG[id]),
		})
	}
	return agExpSync, supOrder, maxRoundHeart
}

// serveOfflineSettleAccounts 处理 CmdID 6029。
func (g *HTTPGateway) serveOfflineSettleAccounts(call *httpCall) {
	uid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	offlineRsp, err := g.offlineHandler.HandleOfflineSettleAccounts(uid)
	if err != nil {
		log.Printf("[HTTP] HandleOfflineSettleAccounts error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody, err = proto.Marshal(offlineRsp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal OfflineSettleAccounts_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	g.appendOfflineSettleDeltaSync(call, uid, offlineRsp)

	g.finish(call)
}

func (g *HTTPGateway) appendOfflineSettleDeltaSync(call *httpCall, uid int32, offlineRsp *pb.OfflineSettleAccounts_S2C) {
	if call.trailingPushes == nil {
		call.trailingPushes = &pb.PushMsg2Client{PushBodys: []*pb.PushBody{}}
	}
	if offlineRsp != nil && offlineRsp.GetErrorCode() == int32(pb.Err_Success) && len(offlineRsp.GetHistory()) > 0 {
		// Offline rounds can predate this request. A nonempty, consumed report is
		// the resync boundary for both 6029 and 2009. Login already sends the tree.
		if g.experienceHandler != nil {
			appendTrainingTree(call, call.trailingPushes, g.experienceHandler.BuildExperiencePush(uid))
		}
		agExpSync, supportSync, maxRoundHeart := collectOfflineSettleSyncTargets(g.store, uid, offlineRsp)
		pc := &pb.PlayerChangeInfo{}
		if lv, cur, maxExp, ok3 := g.store.PlayerLevelExpSnapshot(uid); ok3 && lv > 0 {
			pc.LevelInfo = &pb.LevelExp{
				Level:  proto.Int32(lv),
				CurExp: proto.Int32(cur),
				MaxExp: proto.Int32(maxExp),
			}
			if pwCur, pt, ok2 := g.store.PowerSnapshot(uid); ok2 {
				pc.Power = game.BuildPowerInfo(pwCur, pt)
			}
		}
		// 同步本次挂机历史消耗与奖励涉及的货币（含 1060 定向减能凭证、1009 体力、金币等）、
		// 普通道具以及新铸装备权威终值，防止断线重连直达 HTTP 6029 时客户端背包/仓库缺少已入账资产。
		seenCurr := make(map[int32]bool)
		seenItems := make(map[int32]bool)
		seenEquips := make(map[int32]bool)
		var equipIDs []int32
		var itemMap map[int32]int32
		if items, ok := g.store.PlayerItemSnapshot(uid); ok {
			itemMap = make(map[int32]int32, len(items))
			for _, it := range items {
				if it != nil {
					itemMap[it.ID] = it.Count
				}
			}
		}
		syncTS := pb.NextSyncUpdateTimeMS()
		addCurr := func(defID int32) {
			if defID <= 0 || seenCurr[defID] || !pb.AllowedCurrencyID(defID) {
				return
			}
			seenCurr[defID] = true
			bal := g.store.CurrencyBalance(uid, defID)
			pc.Currency = append(pc.Currency, pb.PlayerChangeReward{
				DefID:      defID,
				Count:      bal,
				UpdateTime: syncTS,
			})
			if defID == pb.CoinStrength && pc.Power == nil {
				if _, pt, ok2 := g.store.PowerSnapshot(uid); ok2 {
					pc.Power = game.BuildPowerInfo(bal, pt)
				}
			}
		}
		for _, h := range offlineRsp.GetHistory() {
			for _, c := range h.GetCost() {
				addCurr(c.GetDefId())
			}
			for _, r := range h.GetReward() {
				if r == nil {
					continue
				}
				if r.GetType() == 11 && r.GetExtral() > 0 {
					eid := r.GetExtral()
					if !seenEquips[eid] {
						seenEquips[eid] = true
						equipIDs = append(equipIDs, eid)
					}
					continue
				}
				defID := r.GetDefId()
				if defID <= 0 {
					continue
				}
				if pb.AllowedCurrencyID(defID) {
					addCurr(defID)
					continue
				}
				if !seenItems[defID] && itemMap != nil {
					if cnt, exists := itemMap[defID]; exists {
						seenItems[defID] = true
						pc.Items = append(pc.Items, pb.PlayerChangeItem{
							ID:         defID,
							Count:      cnt,
							UpdateTime: syncTS,
						})
					}
				}
			}
		}
		if len(equipIDs) > 0 {
			pc.Equips = g.store.PlayerEquipsByIDs(uid, equipIDs)
		}
		pc.ArmorGirls = buildBattleArmorGirlInfos(g.store, uid, nil, agExpSync, maxRoundHeart)
		if pb.HasPlayerChangeDelta(pc) {
			if pcBytes, merr := pb.MarshalPlayerChangeInfo(pc); merr == nil && len(pcBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdPlayerChangeInfo)),
					BodyBytes: pcBytes,
				})
			}
		}
		if maxRoundHeart > 0 {
			if heartBytes := buildBattleArmorGirlHeartPushBytes(g.store, uid, agExpSync, supportSync); len(heartBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush)),
					BodyBytes: heartBytes,
				})
			}
		}
	}
}

// serveSetSupportAuto 处理 CmdID 6031。
func (g *HTTPGateway) serveSetSupportAuto(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	g.armFunctionOpenSnapshot(call, puid)
	saReq, saerr := pb.UnmarshalSetSupportAutoReq(call.req.BodyBytes)
	if saerr != nil {
		log.Printf("[HTTP] SetSupportAuto 解码失败: %v", saerr)
		g.sendError(call.w, 9998)
		return
	}
	saRsp, saherr := g.playerHandler.HandleSetSupportAuto(puid, saReq)
	if saherr != nil {
		log.Printf("[HTTP] HandleSetSupportAuto 失败: %v", saherr)
		g.sendError(call.w, 9998)
		return
	}
	saBytes, samerr := pb.MarshalSetSupportAutoRsp(saRsp)
	if samerr != nil {
		log.Printf("[HTTP] SetSupportAuto marshal 失败: %v", samerr)
		g.sendError(call.w, 9998)
		return
	}
	call.mainMsgBody = saBytes

	g.finish(call)
}
