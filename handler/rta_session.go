package handler

// ============================================================================
// M25 RTA 房间/选人会话（300001~300018）
//
// 前置事实（客户端真源）：
//   - 300002 匹配成功后，客户端 S1EnterMain.lua:27-30 只认 300005 RTAMatch_S2C_Push
//     才离开 S1EnterMain；该推送必须晚于 RTAMatch_S2C 回包，否则状态机先跳 S3，
//     回包到达时已无人消费。故 RTA 走 tcp_server 的专用 case：先写 rsp，再写 pushes。
//   - 房间阶段由 room.status 唯一驱动（Logic/RTA/RTAClientStatus.lua ServerStatus）：
//     0 ENTER / 1 BAN_1 / 2..11 PICK_1..PICK_10 / 12 BAN_2 / 13 TRIM / 14 START / 15 MAIN / 16 END。
//     S3EnterRoom 只在 status==BAN_1 时进 S4PreBan；S4 只在 PICK_1 进 S5Pick；
//     S5Pick 只在 START 进 S6StartBattle（并触发 UIEvent.BattleStart）。
//   - 禁选面板读的是 ROOMPLAYERINFO 而不是 room：
//     UIRTABanShowCtrl.lua:21-24 读 GetBlueRoomPlayerInfo().banList / GetRedRoomPlayerInfo().banList；
//     UIRTABanPickCtrl.lua 的 BAN_2 与 TRIM 分别读红方/蓝方的 pickList。故两方都必须下发。
//   - PICKAGINFO 字段语义见 Data/RTADataManager.lua:415-426 TransRTAAGInfo：
//     id=战姬实例 GUID、tableId=战姬表 ID、tech=觉醒等级、exclWeapon=0/1 是否装备专武。
//
// 本地影子对手（重要，勿当成"假数据"）：
//   本服只有一台客户端，没有第二方可以匹配。匹配时用玩家自己的机库快照合成红方，
//   其 ban/pick 由服务端按与玩家同一套合法集合代打（绝不凭空造战姬、绝不虚增属性）。
//   该设计在 docs/analysis/startpoint-cn-benchmark_20261104.md 中登记为本地影子会话。
// ============================================================================

import (
	"log"
	"sort"
	"time"

	"server/model"
	"server/pb"
	"server/storage"
)

// RTA 房间阶段（与客户端 ServerStatus 逐值对齐，改一个就会让客户端 UI 卡在错误分支）。
const (
	rtaPhaseEnter int32 = 0
	rtaPhaseBan1  int32 = 1
	rtaPhasePick1 int32 = 2
	rtaPhaseBan2  int32 = 12
	rtaPhaseTrim  int32 = 13
	rtaPhaseStart int32 = 14
	rtaPhaseMain  int32 = 15
	rtaPhaseEnd   int32 = 16

	// rtaPicksPerSide：PICK_1..PICK_10 共 10 步 = 每方 5 选。
	rtaPicksPerSide = 5
	// rtaShadowPoolSize：影子候选池上限（客户端只展示 5 选，多留几个供 BAN 消耗）。
	rtaShadowPoolSize = 10
	// rtaPhaseTimeoutS：每个禁选阶段给客户端的倒计时显示值（秒）。
	rtaPhaseTimeoutS int32 = 30
)

// rtaShadowName 是影子对手的展示名。刻意不伪装成真人，也不占用玩家自己的名字。
const rtaShadowName = "本地影子"

// HandleSession 分派 300001~300018 的房间/选人会话协议。
// 返回 handled=false 表示该 CmdID 不由会话层接管（交给原有 case）。
func (h *RTAHandler) HandleSession(uid int32, cmd pb.CmdEnum, body []byte) (DomainReply, bool) {
	switch cmd {
	case pb.CmdEnum_CmdEnum_RTALogin:
		return h.handleRTALogin(uid, body), true
	case pb.CmdEnum_CmdEnum_RTAMain:
		return h.handleRTAMain(uid), true
	case pb.CmdEnum_CmdEnum_RTAMatch:
		return h.handleRTAMatch(uid), true
	case pb.CmdEnum_CmdEnum_RTACancelMatch:
		return h.handleRTACancelMatch(uid), true
	case pb.CmdEnum_CmdEnum_RTAEnterRoom:
		return h.handleRTAEnterRoom(uid, body), true
	case pb.CmdEnum_CmdEnum_RTAPreBan:
		return h.handleRTAPreBan(uid, body), true
	case pb.CmdEnum_CmdEnum_RTAPick:
		return h.handleRTAPick(uid, body), true
	case pb.CmdEnum_CmdEnum_RTABan:
		return h.handleRTABan(uid, body), true
	case pb.CmdEnum_CmdEnum_RTAChangePosition:
		return h.handleRTAChangePosition(uid, body), true
	case pb.CmdEnum_CmdEnum_Reconnect: // 300017
		return h.handleRTAReconnect(uid), true
	case pb.CmdEnum_CmdEnum_RTAExpression:
		return h.handleRTAExpression(uid, body), true
	case pb.CmdEnum_CmdEnum_GetRTABattleLog:
		return h.handleGetRTABattleLog(uid), true
	case pb.CmdEnum_CmdEnum_GetRTARankList:
		return h.handleGetRTARankList(uid), true
	case pb.CmdEnum_CmdEnum_GetHallOfFame:
		return h.handleGetHallOfFame(uid), true
	case pb.CmdEnum_CmdEnum_Preliminary:
		return h.handleRTAPreliminary(uid, body), true
	}
	return DomainReply{}, false
}

// ---- 300001 RTALogin ----

// handleRTALogin：记录平台串，回 inRoom；若断线时仍在房间，补一份房间快照。
//
// 客户端 OnRTALogin（DataManager.lua:6568）成功且 GetReconnetType()==2 时，
// 只要 rsp.inRoom 为真就自动 SendMsg_RTAReconnect——重连链路由服务端的 inRoom 决定。
func (h *RTAHandler) handleRTALogin(uid int32, body []byte) DomainReply {
	loginUID, platform, err := pb.RTALoginReq(body)
	if err != nil {
		log.Printf("[RTA] 300001 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTALoginS2C(int32(pb.Err_ParamError), false)}
	}
	if loginUID != 0 && loginUID != uid {
		// 客户端应上报自己的 uid；不一致说明串号，直接拒，避免污染他人存档。
		log.Printf("[RTA] 300001 uid 不一致 uid=%d req=%d，拒绝", uid, loginUID)
		return DomainReply{Rsp: pb.BuildRTALoginS2C(int32(pb.Err_ParamError), false)}
	}
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if platform != "" {
			rta.Platform = platform
		}
		return nil
	}); err != nil {
		log.Printf("[RTA] 300001 写平台串失败 uid=%d err=%v", uid, err)
	}
	if h.liveCoord() != nil {
		return h.liveHandleRTALogin(uid, platform)
	}
	rta, _ := h.rtaSnapshot(uid)
	inRoom := rta != nil && rta.InRoom && rta.RoomID != 0 && rta.RoomStatus < rtaPhaseEnd
	log.Printf("[RTA] 300001 uid=%d platform=%q inRoom=%v", uid, platform, inRoom)
	reply := DomainReply{Rsp: pb.BuildRTALoginS2C(int32(pb.Err_Success), inRoom)}
	if inRoom {
		if push := h.buildRoomPush(uid, rta); push != nil {
			reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: push})
		}
	}
	return reply
}

// ---- 300006 RTAMain ----

// handleRTAMain：回赛季状态。inRoom 为真时客户端会按 CurrentStatus 继续房间流程。
func (h *RTAHandler) handleRTAMain(uid int32) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAMain(uid)
	}
	res := h.resolveRTAState(time.Now().Unix())
	rta, _ := h.rtaSnapshot(uid)
	banList := h.rtaEffectiveBanList(rta, res)
	if rta == nil {
		return DomainReply{Rsp: pb.BuildRTAMainS2CWithWindow(int32(pb.Err_Success), 0, 0, 0, banList, 0, 0, 0, 0, 0, false, 0,
			int32(res.EffectiveStart), int32(res.EffectiveEnd), h.cfg != nil)}
	}
	inRoom := rta.InRoom && rta.RoomID != 0 && rta.RoomStatus < rtaPhaseEnd
	return DomainReply{Rsp: pb.BuildRTAMainS2CWithWindow(int32(pb.Err_Success),
		rta.RepeatedWinNum, rta.WinNum, rta.LoseNum, banList,
		rta.Rank, rta.Score, rta.PlacementNum, rta.PlacementAll, rta.DrawNum,
		inRoom, rta.LastBattleTime,
		int32(res.EffectiveStart), int32(res.EffectiveEnd), h.cfg != nil)}
}

// ---- 300002 RTAMatch ----

// handleRTAMatch：建房间 + 合成影子对手 + 进 BAN_1，回包后推 300005。
//
// 房间推送不在这里发：客户端要等玩家点掉"匹配成功"面板（UIRTAMatchSuccessCtrl.lua:58）
// 才发 300003，若此刻就推 room(BAN_1)，S3EnterRoom 会在面板确认前抢跳到 S4PreBan。
func (h *RTAHandler) handleRTAMatch(uid int32) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAMatch(uid)
	}
	if !h.store.HasPlayer(uid) {
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_ParamError), 0)}
	}
	now := time.Now()
	res := h.resolveRTAState(now.Unix())
	if !res.Open {
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(rtaMatchClosedErrCode(res), 0)}
	}
	rawPool := h.rtaShadowPool(uid)
	pool := make([]model.RTAPick, 0, len(rawPool))
	for _, p := range rawPool {
		if !h.isTableSystemBanned(res.BanList, p.TableID) {
			pool = append(pool, p)
		}
	}
	if len(pool) < rtaPicksPerSide {
		// 机库不足 5 名战姬无法完成 5 选（客户端选人面板会拿不满），如实回错而不是让流程卡死。
		log.Printf("[RTA] 300002 uid=%d 机库战姬不足（%d）无法匹配", uid, len(pool))
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_ParamError), 0)}
	}
	roomID := now.UnixMilli()
	var snap model.RTAState
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		season := res.SeasonID
		if season == 0 {
			season = rta.SeasonID
		}
		if season == 0 {
			if active, ok := h.cfg.ActiveRTASeason(now.Unix()); ok {
				season = active.ID
			}
		}
		*rta = model.RTAState{
			SeasonID:       season,
			Score:          rta.Score,
			Rank:           rta.Rank,
			RepeatedWinNum: rta.RepeatedWinNum,
			WinNum:         rta.WinNum,
			LoseNum:        rta.LoseNum,
			DrawNum:        rta.DrawNum,
			PlacementNum:   rta.PlacementNum,
			PlacementAll:   rta.PlacementAll,
			LastBattleTime: rta.LastBattleTime,
			BanList:        append([]int32(nil), res.BanList...),
			IntDatas:       rta.IntDatas,
			Platform:       rta.Platform,
			InRoom:         true,
			RoomID:         roomID,
			RoomStatus:     rtaPhaseBan1,
			QueueAt:        int32(now.Unix()),
			BotActive:      true,
			Opponent: model.RTAOpponent{
				UID:          uid, // 影子复用同一份存档身份，避免出现本服不存在的 uid
				Server:       rta.Platform,
				Name:         rtaShadowName,
				Head:         p.HeadFrame,
				Icon:         p.Icon,
				Rank:         rta.Rank,
				Score:        rta.Score,
				PlacementNum: rta.PlacementNum,
				Pool:         pool,
			},
		}
		snap = cloneRTA(rta)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300002 建房间失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_ParamError), 0)}
	}
	log.Printf("[RTA] 300002 uid=%d 匹配成功 room=%d 影子候选=%d", uid, roomID, len(pool))
	return DomainReply{
		Rsp: pb.BuildRTAMatchS2C(int32(pb.Err_Success), now.Unix()),
		Pushes: []DomainPush{{
			CmdID: int32(pb.CmdEnum_CmdEnum_RTAMatch_S2C_Push),
			Body:  h.buildMatchPush(uid, &snap),
		}},
	}
}

// ---- 300008 RTACancelMatch ----

// handleRTACancelMatch：退出队列/放弃房间。回包只有 errorCode。
func (h *RTAHandler) handleRTACancelMatch(uid int32) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTACancelMatch(uid)
	}
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		rta.InRoom = false
		rta.RoomID = 0
		rta.RoomStatus = rtaPhaseEnd
		rta.QueueAt = 0
		rta.SelfPicks = nil
		rta.SelfBans = nil
		rta.BattleOrder = nil
		rta.Opponent = model.RTAOpponent{}
		rta.BotActive = false
		return nil
	}); err != nil {
		log.Printf("[RTA] 300008 清理房间失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	log.Printf("[RTA] 300008 uid=%d 已退出房间", uid)
	return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_Success))}
}

// ---- 300003 RTAEnterRoom ----

// handleRTAEnterRoom：确认进入房间，把阶段推进到 BAN_1 并推房间快照。
func (h *RTAHandler) handleRTAEnterRoom(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAEnterRoom(uid, body)
	}
	roomID, err := pb.RTAEnterRoomReq(body)
	if err != nil {
		log.Printf("[RTA] 300003 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	var snap model.RTAState
	var errCode int32 = int32(pb.Err_Success)
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if !rta.InRoom || rta.RoomID == 0 || rta.RoomID != roomID {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		if rta.RoomStatus < rtaPhaseBan1 {
			rta.RoomStatus = rtaPhaseBan1
		}
		snap = cloneRTA(rta)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300003 进入房间失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(errCode)}
	if errCode == int32(pb.Err_Success) {
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPush(uid, &snap)})
	}
	return reply
}

// ---- 300007 RTAPreBan ----

// handleRTAPreBan：BAN_1 阶段每方禁掉对方 1 个（数量取自赛季表 preBanNum）。
func (h *RTAHandler) handleRTAPreBan(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAPreBan(uid, body)
	}
	roomID, banIDs, err := pb.RTAPreBanReq(body)
	if err != nil {
		log.Printf("[RTA] 300007 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	preBanNum := int32(1)
	if rta, _ := h.rtaSnapshot(uid); rta != nil {
		if season, ok := h.cfg.RTASeason(rta.SeasonID); ok && season.PreBanNum > 0 {
			preBanNum = season.PreBanNum
		}
	}
	// 写事务外的只读快照：影子要禁谁由「机库星级序」决定，候选在锁外取齐。
	banCandidates := h.rtaGarageGUIDByStrength(uid)
	var snap model.RTAState
	var errCode int32 = int32(pb.Err_Success)
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if !rta.InRoom || rta.RoomID != roomID {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		if rta.RoomStatus != rtaPhaseBan1 {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		if int32(len(banIDs)) != preBanNum {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		// 只能禁对手候选池里的战姬，且不能重复。
		for _, id := range banIDs {
			if !rtaPoolHas(rta.Opponent.Pool, id) || rtaIntsHas(rta.SelfBans, id) {
				errCode = int32(pb.Err_ParamError)
				return nil
			}
		}
		rta.SelfBans = append(rta.SelfBans, banIDs...)
		// 影子代打：从玩家机库里禁掉一个尚未被禁的战姬（星级最高的那个，规则可复现）。
		// 候选序列在进入写事务前就取好——闭包里再调 GetPlayerArmorGirls 会与已持有的
		// 写锁自锁（同 t45：WithXxx 闭包内禁止任何加锁读）。
		h.botBanBestPick(rta, banCandidates)
		rta.RoomStatus = rtaPhasePick1
		snap = cloneRTA(rta)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300007 失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(errCode)}
	if errCode == int32(pb.Err_Success) {
		log.Printf("[RTA] 300007 uid=%d bans=%v → PICK_1", uid, banIDs)
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPush(uid, &snap)})
	}
	return reply
}

// ---- 300009 RTAPick ----

// handleRTAPick：PICK 阶段，玩家提交已选框（客户端一次可能提交多个），服务端逐个校验后
// 让影子立刻补等量的选择，再把阶段推进到 PICK_{2k}，使下一次仍是玩家回合。
func (h *RTAHandler) handleRTAPick(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAPick(uid, body)
	}
	roomID, picks, err := pb.RTAPickReq(body)
	if err != nil {
		log.Printf("[RTA] 300009 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	var snap model.RTAState
	var errCode int32 = int32(pb.Err_Success)
	var accepted int
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if !rta.InRoom || rta.RoomID != roomID {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		if rta.RoomStatus < rtaPhasePick1 || rta.RoomStatus >= rtaPhaseBan2 {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		for _, pick := range picks {
			// 只校验「这是不是一个战姬」：tableId 为 0 才是非法。
			// pick.ID 是战姬实例 GUID，初始存档第一只战姬的 GUID 就是 0；
			// proto2 required int32 允许 0，按 0 拒会把合法选择判死。
			if pick == nil || pick.TableID == 0 {
				errCode = int32(pb.Err_ParamError)
				return nil
			}
			if len(rta.SelfPicks) >= rtaPicksPerSide {
				break
			}
			// SelfBans 是我方对「对方池」的禁用（本地影子与本人共用一个机库，id 会重合），
			// 不构成对我方选择的限制；真正不能选的是对方禁掉的 Opponent.Bans。
			if rtaPickHas(rta.SelfPicks, pick.ID) || rtaIntsHas(rta.Opponent.Bans, pick.ID) {
				errCode = int32(pb.Err_ParamError)
				return nil
			}
			rta.SelfPicks = append(rta.SelfPicks, model.RTAPick{
				ID: pick.ID, TableID: pick.TableID, Level: pick.Level, Star: pick.Star,
				Tech: pick.Tech, ExclWeapon: pick.ExclWeapon, Rank: pick.Rank, FashionID: pick.FashionID,
			})
			accepted++
		}
		// 影子等量补齐（保证回合仍在玩家这边：status = PICK_1 + 已选总数）。
		for i := 0; i < accepted; i++ {
			h.botPickNext(rta)
		}
		total := len(rta.SelfPicks) + len(rta.Opponent.Picks)
		rta.RoomStatus = rtaPhasePick1 + int32(total)
		if total >= rtaPicksPerSide*2 {
			rta.RoomStatus = rtaPhaseBan2
		}
		snap = cloneRTA(rta)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300009 失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(errCode)}
	if errCode == int32(pb.Err_Success) {
		log.Printf("[RTA] 300009 uid=%d 接受 %d 个选择 → status=%d", uid, accepted, snap.RoomStatus)
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPush(uid, &snap)})
	}
	return reply
}

// ---- 300010 RTABan ----

// handleRTABan：BAN_2 阶段，玩家禁掉对手已选中的一个；影子随后禁掉玩家一个，进 TRIM。
func (h *RTAHandler) handleRTABan(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTABan(uid, body)
	}
	roomID, agID, err := pb.RTABanReq(body)
	if err != nil {
		log.Printf("[RTA] 300010 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	var snap model.RTAState
	var errCode int32 = int32(pb.Err_Success)
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if !rta.InRoom || rta.RoomID != roomID || rta.RoomStatus != rtaPhaseBan2 {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		if !rtaPickHas(rta.Opponent.Picks, agID) || rtaIntsHas(rta.SelfBans, agID) {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		rta.SelfBans = append(rta.SelfBans, agID)
		markPickBanned(rta.Opponent.Picks, agID)
		h.botBanSelfPick(uid, rta)
		rta.RoomStatus = rtaPhaseTrim
		snap = cloneRTA(rta)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300010 失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(errCode)}
	if errCode == int32(pb.Err_Success) {
		log.Printf("[RTA] 300010 uid=%d ban=%d → TRIM", uid, agID)
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPush(uid, &snap)})
	}
	return reply
}

// ---- 300014 RTAChangePosition ----

// handleRTAChangePosition：TRIM 阶段提交出战顺序；影子按同样规则排序后进 START。
func (h *RTAHandler) handleRTAChangePosition(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAChangePosition(uid, body)
	}
	roomID, agIDs, err := pb.RTAChangePositionReq(body)
	if err != nil {
		log.Printf("[RTA] 300014 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	var snap model.RTAState
	var errCode int32 = int32(pb.Err_Success)
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if !rta.InRoom || rta.RoomID != roomID || rta.RoomStatus != rtaPhaseTrim {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		if len(agIDs) == 0 || len(agIDs) > rtaPicksPerSide {
			errCode = int32(pb.Err_ParamError)
			return nil
		}
		for _, id := range agIDs {
			if !rtaPickHas(rta.SelfPicks, id) || rtaIntsHas(rta.Opponent.Bans, id) {
				errCode = int32(pb.Err_ParamError)
				return nil
			}
		}
		// BattleOrder 就是客户端送来的出战顺序（客户端在 TRIM 阶段自己排好，服务端原样接受）。
		rta.BattleOrder = append([]int32(nil), agIDs...)
		rta.RoomStatus = rtaPhaseStart
		snap = cloneRTA(rta)
		return nil
	}); err != nil {
		log.Printf("[RTA] 300014 失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAErrorS2C(int32(pb.Err_ParamError))}
	}
	reply := DomainReply{Rsp: pb.BuildRTAErrorS2C(errCode)}
	if errCode == int32(pb.Err_Success) {
		log.Printf("[RTA] 300014 uid=%d order=%v → START", uid, agIDs)
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPush(uid, &snap)})
		// 紧跟一条 MAIN：客户端 S5Pick 收到 START 转 S6StartBattle（触发 UIEvent.BattleStart
		// + 战场加载），S6StartBattle.lua:27-31 只有收到 room.status==MAIN 才会发
		// SocketReqCenter.SendMsg_EnterSection。RTA 对局本体（sectionId==0 的整场战斗）
		// 本服未实现——6001 会走既有 NoReConnect(5017) 分支把客户端安全送回主界面，
		// AbandonStaleRoom 负责清掉房间态。这里不能只发 START：只发 START 客户端会
		// 永久停在战斗加载界面（等不到 MAIN，不发 EnterSection，也就没有任何出口）。
		main := snap
		main.RoomStatus = rtaPhaseMain
		reply.Pushes = append(reply.Pushes, DomainPush{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPush(uid, &main)})
	}
	return reply
}

// AbandonStaleRoom 在玩家离开 RTA 战场（6001 sectionId==0）时回收房间态。
//
// 只在 stage>=START 时清理：此时房间已无对手在等（本地影子本就不等），
// 若保留 InRoom=true，客户端下次 300006 会认为仍在房间并把玩家拽回去。
func (h *RTAHandler) AbandonStaleRoom(uid int32) {
	if _, err := h.store.WithCombat(uid, func(c *model.CombatState, p *model.Player) error {
		rta := storage.EnsureRTALocked(p)
		if !rta.InRoom || rta.RoomStatus < rtaPhaseStart {
			return nil
		}
		rta.InRoom = false
		rta.RoomID = 0
		rta.RoomStatus = rtaPhaseEnd
		rta.QueueAt = 0
		rta.SelfPicks = nil
		rta.SelfBans = nil
		rta.BattleOrder = nil
		rta.Opponent = model.RTAOpponent{}
		rta.BotActive = false
		log.Printf("[RTA] 房间回收 uid=%d（RTA 对局本体未实现，t84 最小面）", uid)
		return nil
	}); err != nil {
		log.Printf("[RTA] 房间回收失败 uid=%d err=%v", uid, err)
	}
}

// ---- 300017 Reconnect ----

// handleRTAReconnect：断线重连。
// 客户端 DataManager.lua:6924 仅在 status==0 时回主界面；房间活跃时必须回 status=1 且
// time=当前服务端 Unix 时间戳 now，配合 300004 room.timeout=now+rtaPhaseTimeoutS，
// 让 UIRTABanPickCtrl.lua:1208-1210 算出 room.timeout - reconnect.time == 精确剩余秒数。
func (h *RTAHandler) handleRTAReconnect(uid int32) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAReconnect(uid)
	}
	now := time.Now().Unix()
	rta, _ := h.rtaSnapshot(uid)
	if rta == nil || !rta.InRoom || rta.RoomID == 0 || rta.RoomStatus >= rtaPhaseEnd {
		log.Printf("[RTA] 300017 uid=%d reconnect inactive -> status=0", uid)
		return DomainReply{Rsp: pb.BuildRTAReconnectS2C(0, 0)}
	}
	reply := DomainReply{
		Rsp:    pb.BuildRTAReconnectS2C(1, int32(now)),
		Pushes: []DomainPush{{CmdID: int32(pb.CmdEnum_CmdEnum_RTARoomPush), Body: h.buildRoomPushAt(uid, rta, now)}},
	}
	log.Printf("[RTA] 300017 uid=%d reconnect active status=1 now=%d", uid, now)
	return reply
}

// ---- 300016 RTAExpression ----

// handleRTAExpression：房间表情。客户端只发 name；side 是平台/阵营串
// （CombatDataManager.ReciveRTAExpression 用它区分敌我气泡），本服用登录时的平台串回填。
func (h *RTAHandler) handleRTAExpression(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAExpression(uid, body)
	}
	name, err := pb.RTAExpressionReq(body)
	if err != nil {
		log.Printf("[RTA] 300016 解码失败 uid=%d err=%v", uid, err)
		return DomainReply{Rsp: pb.BuildRTAExpressionS2C("", "")}
	}
	side := "bilibili"
	if rta, _ := h.rtaSnapshot(uid); rta != nil && rta.Platform != "" {
		side = rta.Platform
	}
	return DomainReply{Rsp: pb.BuildRTAExpressionS2C(name, side)}
}

// ---- 300011 GetRTABattleLog ----

// handleGetRTABattleLog：返回存档里真实持久化的 RTA 战报记录。
func (h *RTAHandler) handleGetRTABattleLog(uid int32) DomainReply {
	rta, _ := h.rtaSnapshot(uid)
	var entries []*pb.RTABattleLogEntry
	if rta != nil && len(rta.BattleLogs) > 0 {
		entries = make([]*pb.RTABattleLogEntry, 0, len(rta.BattleLogs))
		for _, rec := range rta.BattleLogs {
			entries = append(entries, &pb.RTABattleLogEntry{
				Enemy: &pb.RTAPlayerLog{
					Server:       rec.EnemyInfo.Server,
					Name:         rec.EnemyInfo.Name,
					GuildName:    rec.EnemyInfo.GuildName,
					Head:         rec.EnemyInfo.Head,
					Icon:         rec.EnemyInfo.Icon,
					UID:          rec.EnemyInfo.UID,
					Rank:         rec.EnemyInfo.Rank,
					Score:        rec.EnemyInfo.Score,
					PlacementNum: rec.EnemyInfo.PlacementNum,
				},
				IsWin:        rec.IsWin,
				IsFirstPick:  rec.IsFirstPick,
				MyTeam:       rtaPicksPB(rec.MyTeam, nil),
				EnemyTeam:    rtaPicksPB(rec.EnemyTeam, nil),
				MyBan:        append([]int32(nil), rec.MyBan...),
				EnemyBan:     append([]int32(nil), rec.EnemyBan...),
				BattleTime:   rec.BattleTime,
				Score:        rec.ScoreDelta,
				PlacementNum: rec.PlacementNum,
			})
		}
	}
	return DomainReply{Rsp: pb.BuildGetBattleLogS2C(int32(pb.Err_Success), entries)}
}

// ---- 300012 GetRTARankList ----

// handleGetRTARankList：双人联机模式返回全服排序榜，离线单人模式保留自己一条。
func (h *RTAHandler) handleGetRTARankList(uid int32) DomainReply {
	if h.liveCoord() != nil {
		list := h.buildSortedLeaderboard()
		return DomainReply{Rsp: pb.BuildGetRTARankListS2C(int32(pb.Err_Success), list)}
	}
	rta, _ := h.rtaSnapshot(uid)
	logRow := h.rtaPlayerLog(uid, rta)
	var list []*pb.RTAPlayerLog
	if logRow != nil {
		list = append(list, logRow)
	}
	return DomainReply{Rsp: pb.BuildGetRTARankListS2C(int32(pb.Err_Success), list)}
}

// ---- 300013 GetHallOfFame ----

// handleGetHallOfFame：回当前赛季的名人堂条目（双人模式返回前排榜单，离线保留自己）。
func (h *RTAHandler) handleGetHallOfFame(uid int32) DomainReply {
	rta, _ := h.rtaSnapshot(uid)
	seasonID := int32(0)
	if rta != nil {
		seasonID = rta.SeasonID
	}
	if seasonID == 0 {
		if season, ok := h.cfg.ActiveRTASeason(time.Now().Unix()); ok {
			seasonID = season.ID
		}
	}
	var seasons []*pb.RTAHallOfFameEntry
	if seasonID != 0 {
		entry := &pb.RTAHallOfFameEntry{SeasonID: seasonID}
		if h.liveCoord() != nil {
			rows := h.buildSortedLeaderboard()
			if len(rows) > 10 {
				rows = rows[:10]
			}
			entry.Players = rows
		} else if row := h.rtaPlayerLog(uid, rta); row != nil {
			entry.Players = append(entry.Players, row)
		}
		seasons = append(seasons, entry)
	}
	return DomainReply{Rsp: pb.BuildGetHallOfFameS2C(int32(pb.Err_Success), seasons)}
}

// ---- 300018 Preliminary ----

// handleRTAPreliminary：预选展示。回包是 Preliminary_S2C_Push 形状（position + agInfo）。
func (h *RTAHandler) handleRTAPreliminary(uid int32, body []byte) DomainReply {
	if h.liveCoord() != nil {
		return h.liveHandleRTAPreliminary(uid, body)
	}
	pick, err := pb.RTAPreliminaryReq(body)
	if err != nil || pick == nil || pick.TableID <= 0 {
		log.Printf("[RTA] 300018 解码失败或非法预选 uid=%d err=%v", uid, err)
		return DomainReply{}
	}
	position := int32(1)
	if rta, _ := h.rtaSnapshot(uid); rta != nil {
		position = int32(len(rta.SelfPicks)) + 1
		if position > rtaPicksPerSide {
			position = rtaPicksPerSide
		}
	}
	return DomainReply{Rsp: pb.BuildRTAPreliminaryPush(position, pick)}
}

// ---- 推送构造 ----

// buildMatchPush 构造 300005（self/opponent/server/uid/roomId 全 required）。
func (h *RTAHandler) buildMatchPush(uid int32, rta *model.RTAState) []byte {
	self := h.rtaPlayerCard(uid)
	opp := &pb.RTAPlayerData{
		Server:       rta.Opponent.Server,
		Name:         rta.Opponent.Name,
		Head:         rta.Opponent.Head,
		Icon:         rta.Opponent.Icon,
		UID:          rta.Opponent.UID,
		Rank:         rta.Opponent.Rank,
		Score:        rta.Opponent.Score,
		PlacementNum: rta.Opponent.PlacementNum,
		PlacementAll: rta.Opponent.PlacementNum,
	}
	host, _ := rtaBattleEndpoint(uid)
	return pb.BuildRTAMatchPush(int32(pb.Err_Success), self, opp, host, uid, rta.RoomID)
}

// buildRoomPush 构造 300004：蓝方=本人（先手），红方=影子；两方 pickList/banList 都要给，
// 否则 BAN_2 / TRIM 面板取不到对方数据（客户端 nil 索引崩溃）。
func (h *RTAHandler) buildRoomPush(uid int32, rta *model.RTAState) []byte {
	return h.buildRoomPushAt(uid, rta, time.Now().Unix())
}

func (h *RTAHandler) buildRoomPushAt(uid int32, rta *model.RTAState, now int64) []byte {
	if rta == nil {
		return nil
	}
	players := make([]*pb.RTARoomPlayer, 0, 2)
	pickDone := rta.RoomStatus >= rtaPhaseBan2
	players = append(players, &pb.RTARoomPlayer{
		Player:      h.rtaPlayerCard(uid),
		BanList:     append([]int32(nil), rta.SelfBans...),
		PickList:    rtaPicksPB(rta.SelfPicks, rta.Opponent.Bans),
		BattleList:  h.rtaFormations(uid, rta.BattleOrder),
		IsFirstPick: true,
		IsDone:      pickDone,
	})
	if rta.BotActive {
		players = append(players, &pb.RTARoomPlayer{
			Player: &pb.RTAPlayerData{
				Server:       rta.Opponent.Server,
				Name:         rta.Opponent.Name,
				Head:         rta.Opponent.Head,
				Icon:         rta.Opponent.Icon,
				UID:          rta.Opponent.UID,
				Rank:         rta.Opponent.Rank,
				Score:        rta.Opponent.Score,
				PlacementNum: rta.Opponent.PlacementNum,
				PlacementAll: rta.Opponent.PlacementNum,
			},
			BanList:     append([]int32(nil), rta.Opponent.Bans...),
			PickList:    rtaPicksPB(rta.Opponent.Picks, rta.SelfBans),
			BattleList:  h.rtaFormations(uid, rtaOpponentOrder(rta)),
			IsFirstPick: false,
			IsDone:      pickDone,
		})
	}
	return pb.BuildRTARoomPush(rta.RoomID, rta.RoomStatus, rta.BanList, players, int32(now)+rtaPhaseTimeoutS)
}

// rtaPlayerLog 把本人存档编成 PLAYERLOGINFO（字段号与 RTAPLAYER 不同，见 RTA.proto:172）。
func (h *RTAHandler) rtaPlayerLog(uid int32, rta *model.RTAState) *pb.RTAPlayerLog {
	var name string
	var headFrame, icon int32
	if !h.store.WithPlayerRLocked(uid, func(p *model.Player) {
		name = p.Name
		headFrame = p.HeadFrame
		icon = p.Icon
	}) {
		return nil
	}
	host, _ := rtaBattleEndpoint(uid)
	out := &pb.RTAPlayerLog{Server: host, Name: name, Head: headFrame, Icon: icon, UID: uid}
	if rta != nil {
		out.Rank = rta.Rank
		out.Score = rta.Score
		out.PlacementNum = rta.PlacementNum
	}
	return out
}

// rtaFormations 把出战顺序编成 AGFORMATION（position + 完整 ARMORGIRLINFO）。
func (h *RTAHandler) rtaFormations(uid int32, order []int32) []*pb.RTAAgFormation {
	if len(order) == 0 {
		return nil
	}
	ags := h.store.SnapshotPlayerArmorGirls(uid)
	if len(ags) == 0 {
		return nil
	}
	agByGUID := make(map[int32]*model.ArmorGirl, len(ags))
	for _, ag := range ags {
		if ag != nil && ag.GUID > 0 {
			agByGUID[ag.GUID] = ag
		}
	}
	agDeps := snapshotArmorGirlBatchDeps(h.store, uid, nil)
	out := make([]*pb.RTAAgFormation, 0, len(order))
	for i, agID := range order {
		ag := agByGUID[agID]
		if ag == nil {
			continue
		}
		info := agDeps.buildInfo(ag)
		if info == nil {
			continue
		}
		out = append(out, &pb.RTAAgFormation{Position: int32(i + 1), AgInfo: info})
	}
	return out
}

// ---- 影子对手代打 ----

// rtaShadowPool 用玩家真实机库生成影子候选池（星级→等级→GUID 排序，取前 10）。
func (h *RTAHandler) rtaShadowPool(uid int32) []model.RTAPick {
	sorted := h.store.SnapshotPlayerArmorGirls(uid)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Star != sorted[j].Star {
			return sorted[i].Star > sorted[j].Star
		}
		if sorted[i].Level != sorted[j].Level {
			return sorted[i].Level > sorted[j].Level
		}
		return sorted[i].GUID < sorted[j].GUID
	})
	if len(sorted) > rtaShadowPoolSize {
		sorted = sorted[:rtaShadowPoolSize]
	}
	out := make([]model.RTAPick, 0, len(sorted))
	for _, ag := range sorted {
		out = append(out, h.rtaPickFromModel(uid, ag))
	}
	return out
}

// rtaPickFromModel 把真实战姬转成 PICKAGINFO 快照（语义对齐 TransRTAAGInfo）。
func (h *RTAHandler) rtaPickFromModel(uid int32, ag *model.ArmorGirl) model.RTAPick {
	pick := model.RTAPick{
		ID:        ag.GUID,
		TableID:   ag.TableID,
		Level:     ag.Level,
		Star:      ag.Star,
		Tech:      ag.AwakeLevel,
		Rank:      ag.Rank,
		FashionID: ag.FashionID,
	}
	for _, w := range h.store.GetPlayerArmorGirlWeapons(uid) {
		if w != nil && w.ID == ag.GUID && w.WeaponID > 0 {
			pick.ExclWeapon = 1
			break
		}
	}
	return pick
}

// botPickNext 让影子从候选池里补一个（跳过已被玩家禁用/已选的）。
func (h *RTAHandler) botPickNext(rta *model.RTAState) {
	for _, cand := range rta.Opponent.Pool {
		if rtaPickHas(rta.Opponent.Picks, cand.ID) || rtaIntsHas(rta.SelfBans, cand.ID) {
			continue
		}
		if len(rta.Opponent.Picks) >= rtaPicksPerSide {
			return
		}
		rta.Opponent.Picks = append(rta.Opponent.Picks, cand)
		return
	}
}

// rtaGarageGUIDByStrength 取「星级降序 → GUID 升序」的机库 GUID 序列。
//
// 必须在 WithCombat 之外调用：闭包内任何加锁读都会与已持有的写锁同 goroutine 重入自锁
// （t45 已记录同类事故；ExpeditionWiresDeps 是既有的一致快照范式）。
func (h *RTAHandler) rtaGarageGUIDByStrength(uid int32) []int32 {
	sorted := h.store.SnapshotPlayerArmorGirls(uid)
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].Star != sorted[j].Star {
			return sorted[i].Star > sorted[j].Star
		}
		return sorted[i].GUID < sorted[j].GUID
	})
	out := make([]int32, 0, len(sorted))
	for _, ag := range sorted {
		out = append(out, ag.GUID)
	}
	return out
}

// botBanBestPick 影子在 BAN_1 禁掉玩家机库里星级最高的一个（规则可复现、可解释）。
// candidates 是锁外取好的星级序 GUID；本函数纯内存，不触碰 Store。
func (h *RTAHandler) botBanBestPick(rta *model.RTAState, candidates []int32) {
	for _, id := range candidates {
		if rtaIntsHas(rta.Opponent.Bans, id) || rtaIntsHas(rta.SelfBans, id) {
			continue
		}
		rta.Opponent.Bans = append(rta.Opponent.Bans, id)
		return
	}
}

// botBanSelfPick 影子在 BAN_2 禁掉玩家已选中的第一个未被禁战姬。
func (h *RTAHandler) botBanSelfPick(uid int32, rta *model.RTAState) {
	for _, p := range rta.SelfPicks {
		if p.IsBan || rtaIntsHas(rta.Opponent.Bans, p.ID) {
			continue
		}
		rta.Opponent.Bans = append(rta.Opponent.Bans, p.ID)
		markPickBanned(rta.SelfPicks, p.ID)
		return
	}
}

// rtaOpponentOrder 影子的出战顺序：未禁用的已选战姬按原顺序。
func rtaOpponentOrder(rta *model.RTAState) []int32 {
	out := make([]int32, 0, rtaPicksPerSide)
	for _, p := range rta.Opponent.Picks {
		if p.IsBan || rtaIntsHas(rta.SelfBans, p.ID) {
			continue
		}
		out = append(out, p.ID)
	}
	return out
}

// ---- 小工具 ----

// rtaPicksPB 把存档镜像转 PB 快照；bannedByOther 里的 id 标 IsBan（客户端 TRIM 会过滤掉）。
func rtaPicksPB(picks []model.RTAPick, bannedByOther []int32) []*pb.RTAPickAG {
	if len(picks) == 0 {
		return nil
	}
	out := make([]*pb.RTAPickAG, 0, len(picks))
	for _, p := range picks {
		out = append(out, &pb.RTAPickAG{
			ID: p.ID, TableID: p.TableID, Level: p.Level, Star: p.Star,
			Tech: p.Tech, ExclWeapon: p.ExclWeapon, Rank: p.Rank,
			IsBan: p.IsBan || rtaIntsHas(bannedByOther, p.ID), FashionID: p.FashionID,
		})
	}
	return out
}

func rtaPickHas(picks []model.RTAPick, id int32) bool {
	for _, p := range picks {
		if p.ID == id {
			return true
		}
	}
	return false
}

func rtaPoolHas(pool []model.RTAPick, id int32) bool {
	return rtaPickHas(pool, id)
}

func rtaIntsHas(list []int32, v int32) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func markPickBanned(picks []model.RTAPick, id int32) {
	for i := range picks {
		if picks[i].ID == id {
			picks[i].IsBan = true
		}
	}
}

// cloneRTA 深拷贝房间快照（推送编码在事务外进行，不能持锁读活指针）。
func cloneRTA(rta *model.RTAState) model.RTAState {
	out := *rta
	out.BanList = append([]int32(nil), rta.BanList...)
	out.IntDatas = append([]int32(nil), rta.IntDatas...)
	out.SelfBans = append([]int32(nil), rta.SelfBans...)
	out.BattleOrder = append([]int32(nil), rta.BattleOrder...)
	out.SelfPicks = append([]model.RTAPick(nil), rta.SelfPicks...)
	out.Opponent = rta.Opponent
	out.Opponent.Bans = append([]int32(nil), rta.Opponent.Bans...)
	out.Opponent.Picks = append([]model.RTAPick(nil), rta.Opponent.Picks...)
	out.Opponent.Pool = append([]model.RTAPick(nil), rta.Opponent.Pool...)
	return out
}
