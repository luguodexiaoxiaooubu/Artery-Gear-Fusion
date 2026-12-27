package network

// 由 http_gateway.go 按功能域机械切分产生（纯搬运，零语义变更）。
// 承载域：登录 / 注册 / CDKEY / 个人资料与名片（10000-10004、10013-10015、10020、10024-10027、10113-10126 段）
// 共 18 个 case 子句 / 18 个 CmdID。

import (
	"log"
	"strings"
	"time"

	"server/config"
	"server/handler"
	"server/pb"
	"server/storage"

	"google.golang.org/protobuf/proto"
)

func (g *HTTPGateway) checkLoginRateLimit(call *httpCall, action string) bool {
	if g == nil || call == nil {
		return true
	}
	allowed, rpm := g.loginRateLimiter.Allow(call.rRemoteAddr, time.Now())
	if allowed {
		return true
	}
	account := ""
	if call != nil && call.req != nil {
		account = call.req.Account
	}
	log.Printf("[HTTP][AUTH][RATE_LIMIT] %s rejected: ip=%s account=%q rpm=%d",
		action, clientIPFromRemoteAddr(call.rRemoteAddr), account, rpm)
	g.sendError(call.w, int32(pb.ErrorEnum_ErrorEnum_Frequentoperation))
	return false
}

func (g *HTTPGateway) checkLoginGate(call *httpCall, action, rawAccount, channelID, deviceID, deviceModel string) bool {
	if g.loginGate == nil {
		return true
	}
	allowed, reason := g.loginGate.Authorize(rawAccount, channelID, deviceID, deviceModel, call.rRemoteAddr)
	if allowed {
		return true
	}
	log.Printf("[HTTP][AUTH] %s rejected: account=%q channel=%q device_id=%q model=%q ip=%s reason=%s",
		action, rawAccount, channelID, deviceID, deviceModel, extractClientIP(call.rRemoteAddr), reason)
	g.sendError(call.w, int32(pb.ErrorEnum_ErrorEnum_NoWhitelist))
	return false
}

// servePlayerLogin 处理 CmdID 10000。
func (g *HTTPGateway) servePlayerLogin(call *httpCall) {
	if !g.checkLoginRateLimit(call, "PlayerLogin") {
		return
	}
	loginReq := &pb.PlayerLogin{}
	if err := proto.Unmarshal(call.req.BodyBytes, loginReq); err != nil {
		call.logBodyDecodeFail("PlayerLogin", err)
		g.sendError(call.w, 9998)
		return
	}
	if !g.checkLoginGate(call, "PlayerLogin", loginReq.GetAppUid(), loginReq.GetChannelId(), loginReq.GetDeviceInfo().GetDeviceId(), loginReq.GetDeviceInfo().GetDeviceModel()) {
		return
	}
	resp, err := g.loginHandler.HandlePlayerLoginWithHost(loginReq, call.rHost)
	if err != nil {
		log.Printf("[HTTP] PlayerLogin error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.uid = resp.GetUid()
	recordCallEndpoint(call.uid, call)
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal PlayerLogin_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveCmd10025 处理 CmdID 10025。
func (g *HTTPGateway) serveCmd10025(call *httpCall) {
	cdkReq := &pb.CDKEYCheck{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, cdkReq); err != nil {
			call.logBodyDecodeFail("CDKEYCheck", err)
			g.sendError(call.w, 9998)
			return
		}
	}
	resp, _ := g.loginHandler.HandleCDKEYCheck(cdkReq)
	var err error
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal CDKEYCheck_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveCmd10024 处理 CmdID 10024。
func (g *HTTPGateway) serveCmd10024(call *httpCall) {
	cdkSetReq := &pb.CDKEYSet{}
	if err := proto.Unmarshal(call.req.BodyBytes, cdkSetReq); err != nil {
		call.logBodyDecodeFail("CDKEYSet", err)
		g.sendError(call.w, 9998)
		return
	}
	resp, _ := g.loginHandler.HandleCDKEYSet(cdkSetReq)
	var err error
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal CDKEYSet_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveRandomName 处理 CmdID 10003。
func (g *HTTPGateway) serveRandomName(call *httpCall) {
	rnReq := &pb.RandomName{}
	if err := proto.Unmarshal(call.req.BodyBytes, rnReq); err != nil {
		call.logBodyDecodeFail("RandomName", err)
		g.sendError(call.w, 9998)
		return
	}
	resp, _ := g.loginHandler.HandleRandomName(rnReq)
	var err error
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal RandomName_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// serveCheckName 处理 CmdID 10004。
func (g *HTTPGateway) serveCheckName(call *httpCall) {
	cnReq := &pb.CheckName{}
	if err := proto.Unmarshal(call.req.BodyBytes, cnReq); err != nil {
		call.logBodyDecodeFail("CheckName", err)
		g.sendError(call.w, 9998)
		return
	}
	resp, _ := g.loginHandler.HandleCheckName(cnReq)
	var err error
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal CheckName_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// servePlayerRegist 处理 CmdID 10001。
func (g *HTTPGateway) servePlayerRegist(call *httpCall) {
	if !g.checkLoginRateLimit(call, "PlayerRegist") {
		return
	}
	regReq := &pb.PlayerRegist{}
	if err := proto.Unmarshal(call.req.BodyBytes, regReq); err != nil {
		call.logBodyDecodeFail("PlayerRegist", err)
		g.sendError(call.w, 9998)
		return
	}
	// 10001 以信封 Account 归一后的裸账号为准；信封缺失则 fail-closed，
	// 不得用空串建角（否则所有缺信封请求共用 "" 账号）。
	rawAccountID := strings.TrimSpace(call.req.Account)
	if rawAccountID == "" {
		log.Printf("[HTTP] PlayerRegist missing account -> reject (fail-closed)")
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	accountID := storage.CanonicalAccountID(rawAccountID, regReq.GetChannelId())
	if !g.checkLoginGate(call, "PlayerRegist", rawAccountID, regReq.GetChannelId(), regReq.GetDeviceInfo().GetDeviceId(), regReq.GetDeviceInfo().GetDeviceModel()) {
		return
	}
	if g.store != nil {
		nowUnix := time.Now().Unix()
		if g.store.IsAccountBanned(accountID, nowUnix) || (rawAccountID != accountID && g.store.IsAccountBanned(rawAccountID, nowUnix)) {
			log.Printf("[HTTP][AUTH] PlayerRegist rejected: account=%q ip=%s reason=account_banned err=%d",
				accountID, extractClientIP(call.rRemoteAddr), int32(pb.Err_BlackList))
			g.sendError(call.w, int32(pb.Err_BlackList))
			return
		}
	}
	resp, err := g.loginHandler.HandlePlayerRegist(accountID, regReq)
	if err != nil {
		log.Printf("[HTTP] PlayerRegist error: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.uid = resp.GetUid()
	recordCallEndpoint(call.uid, call)
	call.mainMsgBody, err = proto.Marshal(resp)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal PlayerRegist_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	g.finish(call)
}

// servePlayerLoginGetInfo 处理 CmdID 10002。
func (g *HTTPGateway) servePlayerLoginGetInfo(call *httpCall) {
	getInfoReq := &pb.PlayerLoginGetInfo{}
	if len(call.req.BodyBytes) > 0 {
		if err := proto.Unmarshal(call.req.BodyBytes, getInfoReq); err != nil {
			call.logBodyDecodeFail("PlayerLoginGetInfo", err)
			g.sendError(call.w, 9998)
			return
		}
	}

	// Find player strictly via resolveUID (token-first; account fallback gated by AGF_ALLOW_ACCOUNT_FALLBACK).
	uid, ok := g.resolveUID(call.req)
	if !ok || uid <= 0 {
		log.Printf("[HTTP] PlayerLoginGetInfo rejected unknown/expired token account=%q", call.req.Account)
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.uid = uid
	if !g.checkAccountAccessGate(call, "PlayerLoginGetInfo", uid) {
		return
	}
	recordCallEndpoint(uid, call)
	defer g.lockUID(call, uid)()

	// 每日定点补给结算（t10）：必须在 10002 主包体生成之前跑，这样 GrantRewards
	// 改动的货币/道具会直接体现在本次登录的 10002 快照里（否则客户端要等下一次
	// 增量同步才能看到补发的奖励）。SyncAndGrant 是幂等的：同一天重复调用不会再发。
	if g.dailyPackHandler != nil {
		g.dailyPackHandler.SyncAndGrant(uid)
	}

	// 每日签到自动结算（t22）：同样必须在 10002 主包体之前跑。
	//
	// 客户端没有 12000 的发送点（SignDataManager.SendMessageGetShopData 在
	// device_lua_all / effective_lua / client_dump 三份 Lua 全库零调用，详见
	// server/handler/sign.go 里 isAutoDailySignGroup 与 SyncDailySignGrant 的注释），
	// 签到格子的点击回调 UISignMainCtrl.On30DayCellBtnClick（:605-611）只弹物品说明、
	// 不发包 ⇒ 只能由服务端在登录时把当天该领的一档发掉。
	// 落在 10002 之前：本次登录的货币/道具快照直接包含签到奖励；而 12002 的 get
	// 列表与 12012 的红点都从同一批存档记录派生，不会出现「界面说已领、存档没有」。
	// 月卡日结（5 点服务日幂等系统邮件，11002 领奖走 14 域全路由）：在 10002 主包及
	// 11004 邮件推送之前执行，SyncDailySignGrant 见 LastClaimDay==today 自动跳过不重发。
	if g.store != nil {
		g.store.SettleDailyMonthCardRewards(uid, time.Now())
	}

	var loginSignGranted []handler.SignGrantedDay
	if g.signHandler != nil {
		loginSignGranted = g.signHandler.SyncDailySignGrant(uid)
		// 七日签到（promotion template=7）同批结算（t8）：客户端同样没有 12000
		// 发送点，七日格子点击只弹物品说明（UISignMainCtrl.On7DayCellBtnClick
		// work/device_lua_all/UISignMainCtrl.lua:576-582），day 只能由服务端在
		// 登录时推进并落库，19003 再按存档回填。
		loginSignGranted = append(loginSignGranted, g.signHandler.SyncPromotionSignGrant(uid)...)
	}

	infoRes, err := g.loginHandler.HandlePlayerLoginGetInfo(uid, getInfoReq)
	if err != nil {
		log.Printf("[HTTP] HandlePlayerLoginGetInfo error: %v", err)
		g.sendError(call.w, 9998)
		return
	}

	// Main ACK
	call.mainMsgBody, err = proto.Marshal(infoRes.MainACK)
	if err != nil {
		log.Printf("[HTTP] Failed to marshal PlayerLoginGetInfo_S2C: %v", err)
		g.sendError(call.w, 9998)
		return
	}
	call.getInfoServedUID = uid // 响应真正写出后才登记（见本函数末尾）

	// RedPointPush (10016)
	if infoRes.RedPointPush != nil {
		rpBytes, mErr := proto.Marshal(infoRes.RedPointPush)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal RedPointPush(10016): %v", mErr)
		} else {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.Cmd_RedPointPush)),
				BodyBytes: rpBytes,
			})
		}
	}

	// FunctionPush (10023)
	if infoRes.FunctionPush != nil {
		fpBytes, mErr := proto.Marshal(infoRes.FunctionPush)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal FunctionPush(10023): %v", mErr)
		} else {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(10023),
				BodyBytes: fpBytes,
			})
		}
	}

	// ModuleRefreshPush (10112)
	if infoRes.ModuleRefreshPush != nil {
		mrpBytes, mErr := proto.Marshal(infoRes.ModuleRefreshPush)
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal ModuleRefreshPush(10112): %v", mErr)
		} else {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(10112),
				BodyBytes: mrpBytes,
			})
		}
	}

	// RequestUrlPush (10118) - 离线代理开关（默认 true，AGF_OFFLINE_MOH_ENABLED=0 可关）。
	if len(infoRes.RequestUrlPushRaw) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_RequestUrlPush)),
			BodyBytes: infoRes.RequestUrlPushRaw,
		})
	}

	// 离线代理作战在断线期间已自动封单且本次登录未要求重连战斗时，随 10002 尾推 6029 离线战报：
	// 客户端 DataManager.OnOfflineSettleAccountsCallBack 压入 m_offlineReportQuene，
	// 进主界面后 ActivityManager.StartOpen 自动弹出 UIMultipleOnHookEnd 展示完整离线战报。
	if !infoRes.MainACK.GetPlayerInfo().GetIsBattle() && g.store != nil && g.store.HasPendingCompletedOfflineMOHReport(uid) {
		if offlineRsp, oErr := g.offlineHandler.HandleOfflineSettleAccounts(uid); oErr != nil {
			log.Printf("[MOH][OFFLINE] login 6029 build error uid=%d: %v", uid, oErr)
		} else if offlineRsp != nil && offlineRsp.GetErrorCode() == int32(pb.Err_Success) && len(offlineRsp.GetHistory()) > 0 {
			if raw6029, mErr := proto.Marshal(offlineRsp); mErr != nil {
				log.Printf("[MOH][OFFLINE] login 6029 marshal error uid=%d: %v", uid, mErr)
			} else {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_OfflineSettleAccounts)),
					BodyBytes: raw6029,
				})
				log.Printf("[MOH][OFFLINE] login trailing 6029 pushed uid=%d rounds=%d", uid, len(offlineRsp.GetHistory()))
			}
		}
	}

	// FunctionOpenPush (10125) - 功能开放列表（t106；恒时开，openTime=0）。
	// 线束错配登记：Go 生成型 FunctionOpenPush{OpenList} 与客户端 Msg_pb.lua
	// （functionOpen{id,openTime}）及 DataManager.lua:5381-5390 初始化不兼容，
	// 故用手写 MarshalFunctionOpenPushManual（见 server/pb/profile_push_manual.go）。
	if foPush := g.profileHandler.BuildFunctionOpenPush(uid); len(foPush) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_FunctionOpenPush)),
			BodyBytes: foPush,
		})
	}

	// PvPGroupPush (13010) - 演习分组推送（UIMainCtrl.OnPracticeBtnClick / JumpUI_JJCMain 入口唯一数据源）。
	// 缺此推包客户端 m_JJCGroupList 恒空，点击主界面演习必提示「演习场准备中」且不发 13000；
	// OnPvPGroupPushCallBack 无功能开放前置守卫，登录期无条件推一次可保证局内通关 6-3 后免重登即刻进入。
	if g.mCombatHandler != nil {
		if pvpGroupBytes := g.mCombatHandler.BuildPVPLoginGroupPush(); len(pvpGroupBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_PvPGroupPush)),
				BodyBytes: pvpGroupBytes,
			})
		}
	}

	// DisplayPush (2012) —— 必须排在 2008 之前，且每次都是全量快照。
	//
	// 客户端给关卡建格前先问
	// ChapterSectionConfigDataManager.CheckIsDisplay(MainChapter, sectionId)
	// （ChapterSectionConfigDataManager.lua:74-101 / :108-156）：display==0 ⇒
	// 连格子都不建；查不到条目 ⇒ 默认可见。
	// 而 SetUnDisplayData 是整表替换（:12-17）⇒ 2012 必须全量、不能增量。
	// 顺序固定 2012 → 2008：先更新可见性表，再由 2008 触发章节图重建，
	// 已解锁的下一关才会当场出现（2003/2010/2007 的 trailing 同此顺序）。
	// 登录尾包里 2012 只在这里出现一次，下方 gap 循环按 Cmd 去重。
	if body, err := handler.BuildDisplayPush(uid, g.store); err == nil && len(body) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdDisplayPush)),
			BodyBytes: body,
		})
	}

	// ChapterListPush (2008) - Proactive push during login.
	//
	// 章节树改为「配表全集 × 存档进度」（此前只遍历存档里的章节，正常只会有
	// 30010001 一章，选关面板等于空）。登录期推一次即可；
	// 空章节树不推 —— 客户端 ParseFromString(nil) 会直接抛错。
	if clPush := g.pveHandler.BuildChapterListInfo(uid); len(clPush) > 0 {
		clBytes, mErr := proto.Marshal(&pb.ChapterListPush_S2C{Info: clPush})
		if mErr != nil {
			log.Printf("[HTTP] Failed to marshal ChapterListPush(2008): %v", mErr)
		} else if len(clBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.Cmd_ChapterListPush)),
				BodyBytes: clBytes,
			})
		}
	}

	// TaskList_S2C_Push (8003) - 推送初始任务列表
	//
	// 【t13】改由 TaskHandler 直接产出**手写字节**：客户端 TASKINFO
	// （Msg.proto:762-770，1..6 必填 varint + 7 可选）与服务端生成物
	// pb.TaskInfo（field5=repeated REWARD、field6=required string TaskOrder）
	// 线格式不兼容，走 proto.Marshal 会让客户端的 time/type 解成垃圾。
	if tlBytes, _ := g.taskHandler.BuildTaskListPushWithNewly(uid); len(tlBytes) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_TaskListPush)),
			BodyBytes: tlBytes,
		})
	}

	// Experience_S2C_Push (10028) - 规划训练训练树（t13）
	//
	// 客户端从不主动请求 10028，m_ExperienceList / m_RewardList 只由本 Push
	// 填充；ExperienceDataManager.GetStageLock(stage) 直接 `return data.isLock`
	// 且无 nil 守卫 ⇒ 拿不到 Push 时打开训练面板必崩。
	if expBytes := g.experienceHandler.BuildExperiencePush(uid); len(expBytes) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ExperiencePush)),
			BodyBytes: expBytes,
		})
	}

	// AlchemyPush (12020) - 莱莎炼金小游戏初始状态推送（活动 36 开放时下发，防 UIRyzaTravel 空表崩）。
	if g.m12Handler != nil && g.store != nil && config.GetConfigManager().ActivityOpenAt(36, time.Now().Unix()) {
		if alchBytes := g.m12Handler.BuildAlchemyPush(uid, 1); len(alchBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_AlchemyPush)),
				BodyBytes: alchBytes,
			})
		}
	}

	// t99 friend login first-push: four tables (9013/9014/9015/9016).
	for _, p := range g.friendHandler.BuildLoginPushes(uid) {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(p.Cmd)),
			BodyBytes: p.Body,
		})
	}
	// t7 基础域登录尾包：2012展示/10018图鉴推送/10117充值订单（有内容才推，无内容nil不推空包）。
	// 【t3 恢复】10018 GetHandbookPush 已按用户裁定恢复下发（t2 的移除结论作废）。
	// 客户端崩点 "attempt to call field 'GetHandbook_S2C_Push' (a nil value)"
	// （实机 23:26:08 / 23:30:22）根因在客户端自身：DataManager.lua:3233 调用的
	// PlayerAndMall_pb.GetHandbook_S2C_Push 在本版客户端 30 个 _pb.lua 中从未生成
	// （135 message ↔ 135 导出，无遗漏）。服务端保留真实推送语义，由客户端补齐收敛，
	// 禁止用禁用推送 / pcall 掩盖。根因登记见 server/handler/push_gap.go 文件头。
	// 5004/5009/6033/7010只在真实事件到达时由各事件侧构造下发，不在登录期臆造；6030空消息由离线结算触发。
	for _, gp := range handler.BuildGapLoginPushes(uid, g.store, config.GetConfigManager()) {
		if len(gp.Body) == 0 {
			continue
		}
		if int32(gp.Cmd) == int32(pb.CmdDisplayPush) {
			continue // 2012 已在 2008 之前单独下发（见上），此处去重
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(gp.Cmd)),
			BodyBytes: gp.Body,
		})
	}
	if heartBody := handler.BuildLoginArmorGirlHeartPush(uid, g.store); len(heartBody) > 0 {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush)),
			BodyBytes: heartBody,
		})
	}
	// t8 成长域登录尾包：M03商店推送/M04图鉴展示/M08任务推送（各域构造器已做无数据不发空包，这里再守一道空体）。
	for _, ps := range g.m03Handler.BuildM03LoginPushes(uid) {
		if len(ps.Body) == 0 {
			continue
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(ps.CmdID),
			BodyBytes: ps.Body,
		})
	}
	for _, ps := range g.m04Handler.BuildM04LoginPushes(uid) {
		if len(ps.Body) == 0 {
			continue
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(ps.CmdID),
			BodyBytes: ps.Body,
		})
	}
	for _, ps := range g.m08Handler.BuildM08LoginPushes(uid) {
		if len(ps.Body) == 0 {
			continue
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(ps.CmdID),
			BodyBytes: ps.Body,
		})
	}
	// t10 公会域登录尾包：17027成员快照+17035红点（无公会时构造器返回空，不发空包）。
	for _, ps := range g.mGuildHandler.BuildLoginPushes(uid) {
		if len(ps.Body) == 0 {
			continue
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(ps.Cmd)),
			BodyBytes: ps.Body,
		})
	}
	// t14 推广族登录尾包：19003/19005/19006（活动未开启时构造器返回空，不发空包；开启后自动生效）。
	for _, ps := range g.mGuildHandler.BuildPromotionPushes(uid) {
		if len(ps.Body) == 0 {
			continue
		}
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(ps.Cmd)),
			BodyBytes: ps.Body,
		})
	}

	// MailPush_S2C (11004) - 初始邮件仅投递给绑定当前登录令牌的玩家。
	mailPush := &pb.MailPushRsp{}
	if g.store.GMHasCurrentPlayerToken(uid, call.req.Token) {
		mailPush = g.playerHandler.BuildMailPush(uid)
	}
	if mailBytes, err := pb.MarshalMailPushRsp(mailPush); err == nil {
		call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
			Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_MailPush)),
			BodyBytes: mailBytes,
		})
	}

	// ActivityConfigsPush (12014) - 活动配置全量下发。
	//
	// 【为什么必须在这里推，且必须晚于 10002 主包】
	// 客户端**从不主动请求** 12014（全库 grep 只有回调注册 + 函数定义），
	// 它是纯服务端主动 Push；而主界面初始化链
	//   _MainPanelShiftStep2 -> ContrlInit -> CardPoolDataMananger.GetShowType
	//   -> ActivityManager.GetDrawCardConfig
	// 与签到面板 UISignMainCtrl.GetSignReward 都只读 UpdateConfig 建出来的表
	// （m_DrawCardData / m_SignData 只由本 Push 填充）。
	//
	// 2026-10-25 真机取证（logs/client_runtime.log）：
	//   ":281 attempt to index upvalue 'm_DrawCardData' (a nil value)"
	//   紧随其后的 "curTime nil" 只是初始化被中断的连锁。
	// ⇒ 缺这一包，客户端必然卡在主界面切换。
	if g.activityHandler != nil {
		if acPush := g.activityHandler.NewActivityConfigsPush(uid); acPush != nil && len(acPush.ActivityConfig) > 0 {
			if acBytes, err := pb.MarshalActivityConfigsS2C(acPush); err == nil && len(acBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ActivityConfigsPush)),
					BodyBytes: acBytes,
				})
			} else if err != nil {
				log.Printf("[HTTP] skip 12014 ActivityConfigsPush: marshal failed: %v", err)
			}
		}
	}

	// DailyPackPush (12017) - 签到页「每日定点补给」礼包下发。
	//
	// 【为什么在这里推】客户端**从不主动请求** 12017（work/effective_lua 全库
	// grep DailyPack 只有回调注册与函数定义，零发送点），它是纯服务端主动 Push，
	// 与上面 12014 同型；且必须晚于登录初始化包 —— DataManager.lua:4115-4132
	// 的回调第一行 ParseFromString，随后 DailyPackDataMananger.Init 按 id 覆盖写。
	//
	// 【为什么不推会坏】签到页左侧卡片的准入条件是
	// DailyPackDataMananger.CheckDataByID(uiParams.itemid)
	// （work/effective_lua/SignDataManager.lua:263-283），cardpooltable 为 nil 时
	// 该函数直接 false ⇒ 卡片永远不出现。商店页同理（UIStoreCtrl.lua:879 /
	// :2556 / :3451 / :5903 / :5913、UITipStoreCtrl.lua:457）：GROUPBOXGIFT
	// 礼包永远留在 salelist，买过也不消失。
	//
	// 【载荷来源】全部来自配表，不写死：id = PromotionconfigData_Xls id=17 的
	// uiParams.itemid(94000003)，endTime = 该行 endTime(1909370857)，
	// rewards = DailypackData_Xls 94000003 的 dailyReward，overDays = 其 time(7)。
	// needOpen / nextGetTime / GetTime 无证据，一律不下发（详见
	// server/handler/daily_pack.go 的字段裁定表）。
	//
	// 【空载荷必须跳过】客户端 ParseFromString(nil) 会直接抛错（19002 的实机
	// 归因已记录该现象，见 server/network/tcp_server.go:312-331），所以只有
	// 编码结果非空才挂进尾包。
	if g.dailyPackHandler != nil {
		if dpPush := g.dailyPackHandler.NewDailyPackPush(uid); dpPush != nil && len(dpPush.DailyPackReward) > 0 {
			if dpBytes, err := pb.MarshalDailyPackPush(dpPush); err == nil && len(dpBytes) > 0 {
				call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
					Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_DailyPackPush)),
					BodyBytes: dpBytes,
				})
			} else if err != nil {
				log.Printf("[HTTP] skip 12017 DailyPackPush: marshal failed: %v", err)
			}
		}
	}
	// BattlePassPush (310000) - 新版舰队计划主页数据与全量配置（t14）。
	//
	// 【为什么在登录尾包里推】客户端主界面新通行证按钮显隐 =
	// NewPassportDataManager.GetPassportAvailable()（UIMainCtrl.lua:2867-2875），
	// 要求 m_PassGroupId 与 m_Config 均有效且当前时刻处于 openTime ~ endTime 窗口。
	// 310000 下发 NewPassEnterEntity 与 GetPassNewGroupConfigS2C，
	// 既点亮新入口（UIMainPanel.NewPassportObj），又因不推 15000 自然使旧入口
	// PassportDataManager.GetPassportAvailable() 返回 false，实现新旧入口安全互斥。
	// 真实登录事实（funType=27 / funType=37）：必须在 310000 的 taskList 生成之前记录，
	// 否则本次登录看到的任务进度会少算今天。按服务日去重，与 TCP 登录路径同一天只算一次。
	if g.passHandler != nil {
		if res := g.passHandler.RecordLoginDay(uid, time.Now()); res.Recorded {
			log.Printf("[HTTP] login day recorded uid=%d day=%s week=%s loginDays=%d weekDays=%d",
				uid, res.DayKey, res.WeekKey, res.LoginDays, res.WeekDays)
		}
	}
	if g.passHandler != nil {
		if peBytes, ok := g.passHandler.BuildBattlePassPush(uid); ok && len(peBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_BattlePassPush)),
				BodyBytes: peBytes,
			})
		}
	}
	// SignPush (12002) + SignRewardPush (12012) - 签到状态与今日可签提醒。
	//
	// 【为什么在这里推】客户端从不主动请求这两包（DataManager.lua:308-310
	// 只有回调注册），签到面板的卡片/已领/可领状态与签到红点全部来自它们：
	// SignPush -> SignDataManager.SetData；SignRewardPush -> SetSignData +
	// ActivityManager.SetIsFirst/SetIsSignBool。12000 回包客户端只判 errorCode，
	// 不带展示数据，所以不推这两包签到面板就是空白。
	//
	// 【顺序】必须晚于 10002 主包（与 12014 同理），且晚于 12014：12014 建
	// SigninData 配置表（ActivityManager.m_SignData），12002 的 id 才解析得到。
	// 【精确一次】12012 只在本次登录真实新发放（loginSignGranted 非空）时下发；
	// 重复登录只发 12002 全量状态，避免 SetIsSignBool(true) 导致每次进主界面重弹。
	if g.signHandler != nil {
		if spBytes := g.signHandler.BuildSignPush(uid); len(spBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_SignPush)),
				BodyBytes: spBytes,
			})
		}
		for _, srBytes := range g.signHandler.BuildSignRewardPushesFor(loginSignGranted) {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_SignRewardPush)),
				BodyBytes: srBytes,
			})
		}
		// 19003 SignPromotionPush（七日/不连续签到全量状态）：客户端
		// OnSignPromotionPushCallBack → SetLeftSignDataList → RefreshSignDataList
		// 回填 SEVEN 卡 day 与 rewardList[].day；缺包则 day 为 nil，
		// UI7DayCell.RefreshCell 的 index<=day 比较抛错、七日右侧空白
		// （2026-11-06 19:56 现场）。day 取自本次登录 SyncPromotionSignGrant
		// 落库后的存档（t8），signInfos 保持空 rewards ⇒ hasReward=false
		// 不弹每日窗（保 t3）。
		// 顺序：12002/12012 之后即可（SetLeftSignDataList 独立于 SetData）。
		if spmBytes := g.signHandler.BuildSignPromotionPush(uid); len(spmBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_SignPromotionPush)),
				BodyBytes: spmBytes,
			})
		}
		g.store.MarkSignStatePushed(uid, handler.CurrentSignClaimDay())
	}
	if g.superCatHandler != nil {
		if scbBytes, err := g.superCatHandler.BuildAllSuperCatBallPush(uid); err == nil && len(scbBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_AllSuperCatBallPush)),
				BodyBytes: scbBytes,
			})
		}
	}
	// 4039 预设全量推送（登录尾包）：Replace + size。客户端 m_MaxSize 默认 0，
	// 不推则 isSizeFuil 恒真、存档面板永显已满，故只要编码成功即推（空预设也带 size）。
	if g.equipExtHandler != nil {
		if preBytes, err := g.equipExtHandler.BuildEquipPreinstallPush(uid); err == nil && len(preBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_EquipPreinstallPush)),
				BodyBytes: preBytes,
			})
		} else if err != nil {
			log.Printf("[HTTP] skip 4039 EquipPreinstallPush: marshal failed: %v", err)
		}
	}
	// t62：4043 专属武装拥有状态推送（登录尾包）。无拥有状态时字节为空，
	// 跳过推送、不伪造数据（与上面 12017/4055 的空载荷跳过纪律一致）。
	if g.armorGirlWeaponHandler != nil {
		if agwBytes, err := g.armorGirlWeaponHandler.BuildAllArmorGirlWeaponPush(uid); err == nil && len(agwBytes) > 0 {
			call.trailingPushes.PushBodys = append(call.trailingPushes.PushBodys, &pb.PushBody{
				Header:    proto.Int32(int32(pb.CmdEnum_CmdEnum_ArmorGirlWeaponPush)),
				BodyBytes: agwBytes,
			})
		}
	}

	g.finish(call)
}

// serveChangePlayerName 处理 CmdID 10013。
func (g *HTTPGateway) serveChangePlayerName(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeName(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangePlayerBirthday 处理 CmdID 10014。
func (g *HTTPGateway) serveChangePlayerBirthday(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	before := g.snapshotPlayerDelta(puid)
	call.mainMsgBody = g.profileHandler.HandleChangeBirthday(puid, call.req.BodyBytes)
	if homeOK(call.mainMsgBody) {
		g.appendPlayerDelta(call.trailingPushes, puid, before)
	}

	g.finish(call)
}

// serveChangePlayerContent 处理 CmdID 10015。
func (g *HTTPGateway) serveChangePlayerContent(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeContent(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeShowId 处理 CmdID 10020。
func (g *HTTPGateway) serveChangeShowId(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeShow(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeIcon 处理 CmdID 10027。
func (g *HTTPGateway) serveChangeIcon(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeIcon(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeCommander 处理 CmdID 10120。
func (g *HTTPGateway) serveChangeCommander(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeCommander(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeNameCard 处理 CmdID 10122。
func (g *HTTPGateway) serveChangeNameCard(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeNamecard(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeSkinBackGround 处理 CmdID 10123。
func (g *HTTPGateway) serveChangeSkinBackGround(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeSkinBG(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeDIYGroup 处理 CmdID 10113。
func (g *HTTPGateway) serveChangeDIYGroup(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeDIYGroup(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveChangeShowDIYGroup 处理 CmdID 10114。
func (g *HTTPGateway) serveChangeShowDIYGroup(call *httpCall) {
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleChangeShowDIYGroup(puid, call.req.BodyBytes)

	g.finish(call)
}

// serveSetPlayerAge 处理 CmdID 10126。
func (g *HTTPGateway) serveSetPlayerAge(call *httpCall) {
	// set-only 回显 consumeLevel，无 Delta；maxConsumeLimit/cumulativeRecharge 无真源省略）
	puid, ok := g.resolveUID(call.req)
	if !ok {
		g.sendError(call.w, int32(pb.Err_TokenError))
		return
	}
	call.mainMsgBody = g.profileHandler.HandleSetAge(puid, call.req.BodyBytes)

	g.finish(call)
}
