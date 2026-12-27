package network

import (
	"errors"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"server/game"
	"server/handler"
	"server/pb"
	"server/storage"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载通用推送与货币/背包增量（19002/2008/12014/4055/10011）。

var errSessionCancelled = errors.New("tcp session cancelled")

type tcpFrame struct {
	msgID int32
	body  []byte
}

// writeTCPPacketIfSessionActive writes a single framed TCP packet only if
// expectedSession is still the active, uncancelled session for state.
// Lock order: state.writeMu -> state.sessionDoneMu (leaf lock).
func writeTCPPacketIfSessionActive(conn net.Conn, state *tcpConnState, expectedSession <-chan struct{}, msgID int32, body []byte) (int, error) {
	return writeTCPPacketsIfSessionActive(conn, state, expectedSession, tcpFrame{msgID: msgID, body: body})
}

// writeTCPPacketsIfSessionActive encodes one or more framed TCP packets into a
// single contiguous buffer and emits them in one atomic conn.Write while holding
// state.writeMu and verifying expectedSession is still active.
// Coalescing frames is essential whenever sending a zero-body push (8 bytes total)
// such as 6024 ForceEnd_S2C_Push: the original client's AG_Net.CodeFactory.Decode
// checks `LastBytes.Count > 8` (strictly greater than 8), so a standalone 8-byte
// packet would sit stranded in LastBytes until the next unrelated server packet.
func writeTCPPacketsIfSessionActive(conn net.Conn, state *tcpConnState, expectedSession <-chan struct{}, frames ...tcpFrame) (int, error) {
	if conn == nil {
		return 0, net.ErrClosed
	}
	if len(frames) == 0 {
		return 0, nil
	}
	if state != nil {
		state.writeMu.Lock()
		defer state.writeMu.Unlock()
		if !state.isSessionActive(expectedSession) {
			return 0, errSessionCancelled
		}
	} else if expectedSession != nil {
		select {
		case <-expectedSession:
			return 0, errSessionCancelled
		default:
		}
	}
	if _, isWrapped := conn.(*tcpWriteConn); !isWrapped {
		_ = conn.SetWriteDeadline(time.Now().Add(tcpPacketWriteTimeout))
	}
	totalLen := 0
	for _, f := range frames {
		totalLen += 8 + len(f.body)
	}
	bp, buf := acquireWriteBuf(totalLen)
	defer releaseWriteBuf(bp)
	out := buf[:totalLen]
	off := 0
	for _, f := range frames {
		frameLen := 8 + len(f.body)
		encodeTCPPacketInto(out[off:off+frameLen], f.msgID, f.body)
		off += frameLen
	}
	n, err := conn.Write(out)
	if err == nil && n != len(out) {
		err = io.ErrShortWrite
	}
	return n, err
}

// pushPromotionInfoPush 下发 19002 PromotionInfoPush，幂等（每连接最多一次）。
//
// 【载荷不能用 nil —— 2026-10-21 实机归因】客户端 OnPromotionInfoPushCallBack
// （DataManager.lua:4688）第一行就是 msg:ParseFromString(data)：data 为 nil 会直接抛错，
// 而它的日志行在 parse 之后 ⇒ 抛错时零痕迹，表现为「服务端发了但客户端毫无反应」。
// 实测：发 0 字节 body 时 m_SignMainDataList 始终为 nil（该回调末尾会无条件调用
// SignDataManager.InitLeftDataList()，若执行过必然修掉该 nil）。
//
// 【t10 修订 2026-11-06】载荷从「仅补给行 id=17」扩展为「全部 open==1 且当前在时间窗内的
// promotion 行」，字段 params / uiParams / bannerImage 原样透传配表 JSON 文本。
//
// 归因（与 member-4 t13 报告对账一致，此前「19002/19003 已实现」的表述作废）：
// 客户端签到页左侧列表由 SignDataManager.InitLeftDataList（work/device_lua_all/SignDataManager.lua:81-233）
// 按 PromotionInfoManager.GetActivePromotionDatas 的 5 个分支造卡：
//   - template==CONST.PROMOTION_TYPE.SIGN(7) → 不连续签到（读 params.dayCount / params.rewards）
//   - uiParams.isDailySign → 每日签到（id 固定 0）
//   - uiParams.isMonthCard → 月卡（isOpen 取 MonthCardDataMananger.GetDataByMonthID(itemid)）
//   - uiParams.isDrawCard → 招募礼包（isOpen 取 12017 里该 itemid 的 needOpen）
//   - uiParams.isSupplyPack → 每日定点补给（id=uiParams.itemid，依赖 12017 已下发）
//
// 旧载荷只有 id=17（isSupplyPack）⇒ 另外四类卡片在客户端根本不会生成，签到页只剩每日补给。
// 现在下发 id=7/10/11/16/17（当前时间窗内全部），并保留 t243 的 CHAPTER_OPEN 合成项。
// 载荷恒定携带 CDN 元信息（cdnUrl + cdnVersion=167965，与 10002 登录包同源）：19002 线格式
// 恒写 field 3，旧值 0 会把客户端 PlayerDataManager.CdnVersion 覆盖成 0，导致
// UIMainCtrl.lua:2122 拼出 uiatlas_cdnbannerui_0 拉不到 Banner 图集（member-4 t15 取证）。
// 无配置时只发「CDN 元信息 + 0 条活动」，不再有 2 字节 0x18 0x00 的形态。
// 返回 true 表示本次真的发出了包。
func pushPromotionInfoPush(conn net.Conn, state *tcpConnState) bool {
	if conn == nil || state == nil || state.promotionPushSent {
		return false
	}
	payload, err := handler.BuildGMOperationPromotionPush(state.uid, nil)
	if err != nil {
		log.Printf("[TCP] failed to build 19002 PromotionInfoPush: %v", err)
		return false
	}
	if _, err := writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_PromotionInfoPush), payload); err != nil {
		return false
	}
	log.Printf("[TCP] Pushed 19002 PromotionInfoPush bytes=%d", len(payload))
	state.promotionPushSent = true
	return true
}

// pushDisplayPush 下发 2012 DisplayPush（章节/关卡可见性全量快照），幂等（每连接最多一次）。
//
// 【为什么必须有、且必须排在 2008 之前】
// 客户端给关卡建格前先问 ChapterSectionConfigDataManager.CheckIsDisplay
// （ChapterSectionConfigDataManager.lua:108-156）：display==0 ⇒ 连格子都不建；
// 查不到条目 ⇒ 默认可见。
// SetUnDisplayData 是整表替换（:12-17）⇒ 每次都是全量快照，不能增量。
// 登录期先给可见性表、再发 2008：2008 到达时客户端重建章节图，已解锁的下一关
// 才会当场出现（先 2008 后 2012 会让新解锁节点在重建那一刻缺失一次）。
// 载荷为 0 字节时不发：客户端回调第一行就是 ParseFromString，nil 会直接抛错。
func pushDisplayPush(conn net.Conn, state *tcpConnState, body []byte) bool {
	if conn == nil || state == nil || state.displayPushSent || len(body) == 0 {
		return false
	}
	writeTCPPacket(conn, state, int32(pb.CmdDisplayPush), body)
	state.displayPushSent = true
	log.Printf("[TCP] Pushed 2012 DisplayPush bytes=%d", len(body))
	return true
}

// pushChapterListPush 下发 2008 ChapterListPush（章节树），幂等（每连接最多一次）。
//
// 为什么需要它：2005 Pve_S2C 只覆盖「日常/资源」分组，章节选关面板的数据来自
// ChapterSectionDataManager.mChapterInfos，而它**只由 2008 / 2003 填充**。
// 登录后一条推送都没有时，选关面板只能在客户端本地表上空转。
//
// 【载荷不能是空 body】客户端 OnChapterListPush（DataManager.lua:1048）第一行
// 就是 msg:ParseFromString(data)，nil/0 字节会直接抛错且无日志（19002 同款事故）。
// 因此这里保证 Info 至少一章；构造不出来（配表异常）就整包不发。
func pushChapterListPush(conn net.Conn, state *tcpConnState, info []*pb.ChapterInfo) bool {
	if conn == nil || state == nil || state.chapterPushSent || len(info) == 0 {
		return false
	}
	push := &pb.ChapterListPush_S2C{Info: info}
	payload, err := proto.Marshal(push)
	if err != nil || len(payload) == 0 {
		log.Printf("[TCP] skip 2008 ChapterListPush: marshal failed (err=%v, len=%d)", err, len(payload))
		return false
	}
	writeTCPPacket(conn, state, int32(pb.Cmd_ChapterListPush), payload)
	state.chapterPushSent = true
	log.Printf("[TCP] Pushed 2008 ChapterListPush chapters=%d bytes=%d", len(info), len(payload))
	return true
}

// pushActivityConfigsPush 下发 12014 ActivityConfigsPush（活动配置全量），
// 幂等（每连接最多一次）。返回 true 表示本次真的发出了包。
//
// 【为什么必须有这一包】
// 客户端**从不主动请求** 12014 —— 全库 grep ActivityConfigsPush 只有回调注册
// （work/device_lua_all/DataManager.lua:307）与函数定义（:3323），没有任何发送点。
// 而主界面初始化链与签到面板都只读 UpdateConfig 建出来的表：
//
//	ActivityManager.UpdateConfig（work/device_lua_all/ActivityManager.lua:421-501）
//	  m_SignData = {} / m_DrawCardData = {}   ← 只有本 Push 会填充
//	消费方：
//	  CardPoolDataMananger.GetShowType -> ActivityManager.GetDrawCardConfig
//	  UISignMainCtrl.GetSignReward -> m_SignData[type].signReward[index]
//	  两者都**没有 nil 守卫**。
//
// 2026-10-25 真机取证（logs/client_runtime.log）：
//
//	":281 attempt to index upvalue 'm_DrawCardData' (a nil value)"
//	  ← GetShowType ← InitValue ← ContrlInit ← _MainPanelShiftStep2
//	紧随其后的 "curTime nil"（UIMainCtrl.ContrlUpdate）只是初始化被中断的连锁。
//
// 载荷为 0 字节时整包不发：客户端 OnActivityConfigsPush 第一行就是
// msg:ParseFromString(data)，nil body 会直接抛错且抛错发生在日志之前（19002 同款事故）。
func pushActivityConfigsPush(conn net.Conn, state *tcpConnState, h *handler.ActivityHandler) bool {
	if conn == nil || state == nil || h == nil || state.activityConfigPushSent {
		return false
	}
	push := h.NewActivityConfigsPush(state.uid)
	if push == nil || len(push.ActivityConfig) == 0 {
		log.Printf("[TCP] skip 12014 ActivityConfigsPush: empty payload (uid=%d)", state.uid)
		return false
	}
	payload, err := pb.MarshalActivityConfigsS2C(push)
	if err != nil || len(payload) == 0 {
		log.Printf("[TCP] skip 12014 ActivityConfigsPush: marshal failed (err=%v, len=%d)", err, len(payload))
		return false
	}
	writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_ActivityConfigsPush), payload)
	state.activityConfigPushSent = true
	log.Printf("[TCP] Pushed 12014 ActivityConfigsPush configs=%d bytes=%d", len(push.ActivityConfig), len(payload))
	return true
}

// pushSignState 下发 12002 SignPush（签到状态全量）与 12012 SignRewardPush
// （今日可签提醒），每连接最多一次。
//
// 【为什么必须有】12000 Sign 的回包客户端只判 errorCode，签到面板的卡片、
// 「已领取/可领取」状态与签到红点全部来自这两个推送：
//
//	DataManager.lua:3335-3341  SignPush       -> SignDataManager.SetData
//	DataManager.lua:3343-3354  SignRewardPush -> SetSignData + IsFirst/IsSignBool
//
// 客户端全库无发送点 ⇒ 服务端不推，签到面板必然空白（12002 缺失时
// SignData 为 nil，UISignCtrl.lua:363 的 GetCanData 直接 nil 循环）。
//
// 【精确一次】12012 只在本次调用真实新发放时才生成；重复登录（同一工作日
// 已签，SyncDailySignGrant 返回空）只发 12002 全量状态，避免客户端每次登录
// 执行 Sign_S2C -> SetIsSignBool(true) -> 进主界面重弹签到窗口。
// HTTP 10002 先行并消费发放，TCP 兜底第二次调用天然返回空，不会双推。
func pushSignState(conn net.Conn, state *tcpConnState, h *handler.SignHandler) bool {
	if conn == nil || state == nil || h == nil || state.signPushSent {
		return false
	}
	sent := false
	// 【t8 修订】先结算再推状态：19003 的 day 来自存档，必须先跑
	// SyncPromotionSignGrant，否则本次登录新发的一档要等下次登录才显示。
	// 同服务日内若 HTTP 10002（或前一次 TCP 5001）已推送且本次无跨天新发奖，
	// 直接跳过重复的 19003/12002，避免进出战斗建连时连推十几次。
	today := handler.CurrentSignClaimDay()
	granted := h.SyncDailySignGrant(state.uid)
	granted = append(granted, h.SyncPromotionSignGrant(state.uid)...)
	store := h.Store()
	if store != nil && store.SignStatePushedForDay(state.uid, today) && len(granted) == 0 {
		state.signPushSent = true
		return false
	}
	// 19003：与 12002/12012 同一批登录签到状态，共用 signPushSent 幂等。
	if pushSignPromotionPush(conn, state, h) {
		sent = true
	}
	if payload := h.BuildSignPush(state.uid); len(payload) > 0 {
		writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_SignPush), payload)
		sent = true
		log.Printf("[TCP] Pushed 12002 SignPush bytes=%d", len(payload))
	} else {
		log.Printf("[TCP] skip 12002 SignPush: empty payload (uid=%d)", state.uid)
	}
	for _, rewardPayload := range h.BuildSignRewardPushesFor(granted) {
		writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_SignRewardPush), rewardPayload)
		sent = true
		log.Printf("[TCP] Pushed 12012 SignRewardPush bytes=%d", len(rewardPayload))
	}
	if sent && store != nil {
		store.MarkSignStatePushed(state.uid, today)
	}
	state.signPushSent = sent
	return sent
}

// pushSignPromotionPush 下发 19003 SignPromotionPush（七日/不连续签到全量状态），
// 每连接最多一次（复用 signPushSent 幂等：与 12002 同一批登录状态）。
//
// 【为什么必须有】客户端从不主动请求 19003（DataManager.lua:478 只有回调注册）：
// OnSignPromotionPushCallBack → SetLeftSignDataList → RefreshSignDataList 回填
// SEVEN 卡 day 与 rewardList[].day；缺包则 day 为 nil，UI7DayCell.RefreshCell 的
// index<=day 比较抛错、中断七日网格刷新 ⇒ 右侧空白（2026-11-06 19:56 现场）。
// day 取自 SyncPromotionSignGrant 落库后的存档（t8，一天一档），signInfos
// 保持空 rewards ⇒ hasReward=false 不弹每日窗（保 t3）。
// pushSignPromotionPush 下发 19003 SignPromotionPush（七日/不连续签到全量状态）。
//
// 由 pushSignState 内聚调用（见下）：19003 与 12002/12012 同属「登录签到状态批」，
// 共用 signPushSent 幂等（同一次调用内先发 19003、再走原 12002/12012 流程，
// 不存在谁吞谁；且调用方 tcp_server.go:579 零改动）。
//
// 【为什么必须有】客户端从不主动请求 19003（DataManager.lua:478 只有回调注册）：
// OnSignPromotionPushCallBack → SetLeftSignDataList → RefreshSignDataList 回填
// SEVEN 卡 day 与 rewardList[].day；缺包则 day 为 nil，UI7DayCell.RefreshCell 的
// index<=day 比较抛错、中断七日网格刷新 ⇒ 右侧空白（2026-11-06 19:56 现场）。
// day=0/空 rewards 为如实状态（无领取记录），hasReward=false 不弹每日窗（保 t3）。
func pushSignPromotionPush(conn net.Conn, state *tcpConnState, h *handler.SignHandler) bool {
	if conn == nil || state == nil || h == nil {
		return false
	}
	if payload := h.BuildSignPromotionPush(state.uid); len(payload) > 0 {
		writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_SignPromotionPush), payload)
		log.Printf("[TCP] Pushed 19003 SignPromotionPush bytes=%d", len(payload))
		return true
	}
	log.Printf("[TCP] skip 19003 SignPromotionPush: empty payload (uid=%d)", state.uid)
	return false
}

// pushArmorGirlHeartPush 兜底推送全量 4017 ArmorGirlHeartPush（每 uid 在同连接最多一次）。
func pushArmorGirlHeartPush(conn net.Conn, state *tcpConnState, store *storage.Store) bool {
	if conn == nil || state == nil || store == nil || state.uid <= 0 || state.heartPushSentUID == state.uid {
		return false
	}
	body := handler.BuildLoginArmorGirlHeartPush(state.uid, store)
	state.heartPushSentUID = state.uid
	if len(body) == 0 {
		return false
	}
	writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_ArmorGirlHeartPush), body)
	log.Printf("[TCP] Pushed 4017 ArmorGirlHeartPush uid=%d bytes=%d", state.uid, len(body))
	return true
}

// recordLoginDayIfNeeded records today's 05:00-reset service login day at most
// once per service day per connection session. The common same-day path is
// lock-free (pure time comparison against state.loginDayRecordedKey), while a
// long-lived connection crossing 05:00 CST still records the new day.
func recordLoginDayIfNeeded(state *tcpConnState, h *handler.PassHandler) {
	if state == nil || h == nil || state.uid <= 0 {
		return
	}
	today := handler.CurrentSignClaimDay()
	if state.loginDayRecordedKey == today {
		return
	}
	if res := h.RecordLoginDay(state.uid, time.Now()); res.Recorded {
		log.Printf("[TCP] login day recorded uid=%d day=%s week=%s loginDays=%d weekDays=%d",
			state.uid, res.DayKey, res.WeekKey, res.LoginDays, res.WeekDays)
	}
	state.loginDayRecordedKey = today
}

// pushPassHomePush 下发 310000 BattlePassPush（新版舰队计划主页数据），
// 同一 uid 每连接最多一次。
//
// 【为什么下发 310000】
// 主界面新版通行证按钮显隐 = NewPassportDataManager.GetPassportAvailable()
// （UIMainCtrl.lua:2867-2875），需要 m_PassGroupId 与 m_Config 均有效且在时间窗口内。
// 310000 同时携带 NewPassEnterEntity 与 GetPassNewGroupConfigS2C，
// 且不发 15000 保证旧入口安全隐藏，实现完全无损升级。
func pushPassHomePush(conn net.Conn, state *tcpConnState, h *handler.PassHandler) bool {
	if conn == nil || state == nil || h == nil || state.uid <= 0 {
		return false
	}
	// 真实登录事实（funType=27 每日登录 / funType=37 累计登陆的唯一权威来源）。
	//
	// 必须**先于**下面的 310000 taskList 生成：310000 里带的 CurSchedule/State 就是
	// 按这份事实算出来的，先发后记会让本次登录看到的进度少一天。
	// 只在这条「10002 已服务」的 TCP 成功登录路径记录；失败登录不会走到这里。
	// 幂等交给 storage.PassRecordLoginDay 的服务日键（同服务日 HTTP+TCP 只算一天）。
	recordLoginDayIfNeeded(state, h)
	if state.passHomePushUID == state.uid {
		return false
	}
	payload, ok := h.BuildBattlePassPush(state.uid)
	if !ok || len(payload) == 0 {
		log.Printf("[TCP] skip 310000 BattlePassPush: empty payload / no active group (uid=%d)", state.uid)
		return false
	}
	writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_BattlePassPush), payload)
	state.passHomePushUID = state.uid
	log.Printf("[TCP] Pushed 310000 BattlePassPush uid=%d bytes=%d", state.uid, len(payload))
	return true
}

// pushAllSuperCatBallOnce 下发 4055 AllSuperCatBallPush（猫球背包全量快照），
// 幂等（每连接最多一次）。
//
// 【为什么必须有这一包】主路径是 HTTP 10002 尾随推送（http_gateway.go:573），
// 但纯 TCP 会话（独立单测、无 HTTP 前置的异常重连）从不触发 10002，客户端
// 本地猫球背包 UI 拿不到数据（PROGRESS.md t50 审查结论：不影响战斗权威，
// 仅影响猫球背包 UI）。触发点 = 5001 登录成功回包之后。
//
// 【不加 isGetInfoServed 门控（R1.4）】缺口场景本身就是「10002 未服务」的
// 会话，门控会把缺口原样留空；7004 的门控是测试纯净度门控，不适用此处。
//
// 【重复到达容忍】客户端 OnAllSuperCatBallPushCallBack 是全量快照解析，
// SetSuperCatData 按 id upsert 合并，HTTP 尾推 + TCP 补推双投递完全幂等
// （work/device_lua_all/DataManager.lua:6970-6978、
// EquipDataManager.lua:1079-1088）。
//
// 载荷与 HTTP 尾推同源：同走 SuperCatHandler.BuildAllSuperCatBallPush，
// 不另造编码；0 字节不发（客户端 ParseFromString(nil) 抛错，19002 同款事故），
// 构造失败只记日志、绝不踢线。
func pushAllSuperCatBallOnce(conn net.Conn, state *tcpConnState, h *handler.SuperCatHandler) bool {
	if conn == nil || state == nil || h == nil || state.superCatPushSent {
		return false
	}
	payload, err := h.BuildAllSuperCatBallPush(state.uid)
	if err != nil {
		log.Printf("[TCP] AllSuperCatBallPush (4055) 构造失败 uid=%d: %v", state.uid, err)
		return false
	}
	if len(payload) == 0 {
		log.Printf("[TCP] skip 4055 AllSuperCatBallPush: empty payload (uid=%d)", state.uid)
		return false
	}
	writeTCPPacket(conn, state, int32(pb.CmdEnum_CmdEnum_AllSuperCatBallPush), payload)
	state.superCatPushSent = true
	log.Printf("[TCP] Pushed 4055 AllSuperCatBallPush uid=%d bytes=%d", state.uid, len(payload))
	return true
}

// CurrencyState 是玩家六种货币的快照。
//
// 10011 Slice 1 只同步这六个 id —— 客户端 CoinDataManager.lua:94 对未登录下发的
// defId 会 nil 索引崩溃（login.go 下发的正是 1001/1002/1003/1009/1018/1023；1018/1023 由 CurrencyData_Xls Init 播种）。
type CurrencyState struct {
	Gold           int64
	Diamond        int32
	VDiamond       int32
	Power          int32
	Ticket         int32           // t44：1018 常规任用许可（货币域镜像 items[1018]，十连入口契约）
	TrainExp       int32           // t6：1023 训练点数（货币域镜像 items[1023]，规划训练里程碑契约）
	ResearchTicket int32           // t80：1601 深研票据（货币域镜像 Player.ResearchTicket，t69 权威字段；绝不进 items）
	Sample1072     int32           // 周本样本货币镜像，余额仍以 playerItems 为唯一存档源
	SkipTicket1603 int32           // 监禁之城跳过券一等货币，余额以 Player.SkipTicket 为权威源
	SpecialTicket  int32           // t5：1020 特殊任用许可（货币域镜像 items[1020]）
	AgRecruitBook  int32           // t5：1997 AG入伍书（货币域镜像 items[1997]）
	PassExp        int32           // t21：1701 舰队计划经验（货币域镜像 items[1701]，客户端 PAS 唯一来源）
	Extra          map[int32]int32 // 其余 CurrencyData_Xls 货币非零余额快照（升序 ExtraCurrencyIDs）
}

// snapshotCurrency 读取该玩家当前货币；uid 不存在时 ok=false。
//
// 用 Store.CurrencySnapshot 在持锁状态下一次性拷贝四个字段。此前这里是
// GetPlayer 返回的 *Player 指针后逐字段读取——没有写锁保护，若恰好与
// SetPlayerOptions / 战斗结算并发，读到的四个字段可能来自不同版本（撕裂读），
// 10011 会推送一组自相矛盾的增量。
func (s *TCPServer) snapshotCurrency(uid int32) (CurrencyState, bool) {
	if s == nil {
		return CurrencyState{}, false
	}
	return snapshotFullCurrency(s.store, uid)
}

// powerTimeOf 返回玩家体力上次恢复时间戳（秒）；uid 不存在时回 0。
func (s *TCPServer) powerTimeOf(uid int32) int32 {
	if s.store == nil {
		return 0
	}
	_, pt, ok := s.store.PowerSnapshot(uid)
	if !ok {
		return 0
	}
	return pt
}

// CurrencyDelta 计算前后快照之间发生变化的货币（纯函数，便于单测）。
//
// updateTime 用 pb.NextSyncUpdateTimeMS()：客户端按 tonumber(updateTime) >
// lastUpdateTime 判定，必须严格递增且非空，否则静默不生效。
func CurrencyDelta(before, after CurrencyState) []pb.PlayerChangeReward {
	ts := pb.NextSyncUpdateTimeMS()
	out := make([]pb.PlayerChangeReward, 0, 4)
	add := func(id int32, changed bool, v int64) {
		if changed {
			out = append(out, pb.PlayerChangeReward{DefID: id, Count: int32(v), UpdateTime: ts})
		}
	}
	add(pb.CoinGold, before.Gold != after.Gold, after.Gold)
	add(pb.CoinDiamond, before.Diamond != after.Diamond, int64(after.Diamond))
	add(pb.CoinVDiamond, before.VDiamond != after.VDiamond, int64(after.VDiamond))
	add(pb.CoinStrength, before.Power != after.Power, int64(after.Power))
	add(pb.CoinTicket, before.Ticket != after.Ticket, int64(after.Ticket))
	add(pb.CoinTrainingExp, before.TrainExp != after.TrainExp, int64(after.TrainExp))
	add(pb.CoinResearchTicket, before.ResearchTicket != after.ResearchTicket, int64(after.ResearchTicket))
	add(pb.CoinWeeklyBossSample, before.Sample1072 != after.Sample1072, int64(after.Sample1072))
	add(pb.CoinSkipTicket, before.SkipTicket1603 != after.SkipTicket1603, int64(after.SkipTicket1603))
	add(pb.CoinSpecialTicket, before.SpecialTicket != after.SpecialTicket, int64(after.SpecialTicket))
	add(pb.CoinAgRecruitBook, before.AgRecruitBook != after.AgRecruitBook, int64(after.AgRecruitBook))
	add(pb.CoinPassExp, before.PassExp != after.PassExp, int64(after.PassExp))
	for _, cid := range pb.ExtraCurrencyIDs {
		bv := before.Extra[cid]
		av := after.Extra[cid]
		if bv != av {
			out = append(out, pb.PlayerChangeReward{DefID: cid, Count: av, UpdateTime: ts})
		}
	}
	return out
}

// pushPlayerChangeCurrency 下发 10011。
//
// rewards 为空直接跳过（无变化）。若 rewards 里含体力(1009)，额外携带
// powerInfo 段（field 6），让客户端的体力面板同时刷新数值与恢复时间。
func pushPlayerChangeCurrency(conn net.Conn, state *tcpConnState, uid int32, rewards []pb.PlayerChangeReward, powerTime int32) bool {
	if conn == nil || len(rewards) == 0 {
		return false
	}
	pc := &pb.PlayerChangeInfo{Currency: rewards}
	for _, r := range rewards {
		if r.DefID == pb.CoinStrength {
			// rewards 携带的是体力终值（见 CurrencyDelta: Count=after.Power）。
			pc.Power = game.BuildPowerInfo(r.Count, powerTime)
			break
		}
	}
	payload, err := pb.MarshalPlayerChangeInfo(pc)
	if err != nil || len(payload) == 0 {
		log.Printf("[TCP] skip 10011 PlayerChangeInfo uid=%d: %v", uid, err)
		return false
	}
	writeTCPPacket(conn, state, pb.CmdPlayerChangeInfo, payload)
	log.Printf("[TCP] Pushed 10011 PlayerChangeInfo uid=%d currency=%v body=% x", uid, rewards, payload)
	return true
}

// pushHandlerSync 把 handler 层的增量结果包成 10011 PlayerChangeInfo 推给客户端。
//
// 语义约定（重要）：PlayerChangeInfo 的 Count 是**余额终值**而不是增量
// （见 CurrencyDelta 与 tcp_server.go:365 的注释）。handler/sync.go 的
// HandlerSync 就是按「操作前快照 -> 操作后差分、Count 填后值」构造的，
// 所以这里可以原样透传，不需要再做累加。
//
// 货币这一段与 handleConn 的统一快照机制重复推送是**良性**的：两者都带终值，
// 客户端 SetData 覆盖式写入。之所以仍然推，是因为 4010 的 reward 里既有金币
// 也有材料，同一个包一次性交给客户端更不容易出现半刷新状态。
//
// F2（t7 复审）：体力(1009) 的 powerInfo.time 必须是存档里真实的「上次恢复
// 时间戳」，早期这里硬编码 0 —— 客户端会把体力恢复计时重置到现在，随后虽然
// 又被 handleConn 外层的统一 10011 修正，但会有一次可见的计时跳变。改为方法
// 后统一取 s.powerTimeOf(uid)，与口径唯一来源保持一致。
// playerItems / itemSyncSince（t26）：8002 的领奖处理器返回客户端 TASKINFO 裸字节
// （见 handler.HandleGetTaskReward 注释），无法自带 HandlerSync，故在 TCP 侧按
// 「领奖前后背包终值差值」补一条 10011，保证客户端背包真实刷新（Count 填后值）。
func (s *TCPServer) playerItems(uid int32) map[int32]pb.PlayerChangeItem {
	out := make(map[int32]pb.PlayerChangeItem)
	list, ok := s.store.PlayerItemSnapshot(uid)
	if !ok {
		return out
	}
	for _, it := range list {
		if it == nil {
			continue
		}
		out[it.ID] = pb.PlayerChangeItem{ID: it.ID, Count: it.Count}
	}
	return out
}

func (s *TCPServer) itemSyncSince(uid int32, before map[int32]pb.PlayerChangeItem) *handler.HandlerSync {
	after := s.playerItems(uid)
	out := &handler.HandlerSync{}
	for id, now := range after {
		if old, ok := before[id]; ok && old.Count == now.Count {
			continue
		}
		now.UpdateTime = pb.NextSyncUpdateTimeMS()
		out.Items = append(out.Items, now)
	}
	for id := range before {
		if _, ok := after[id]; ok {
			continue
		}
		out.Items = append(out.Items, pb.PlayerChangeItem{ID: id, Count: 0, UpdateTime: pb.NextSyncUpdateTimeMS()})
	}
	return out
}

func (s *TCPServer) armorGirlSignatures(uid int32) map[int32]storage.ArmorGirlSignature {
	if s == nil || s.store == nil || uid <= 0 {
		return nil
	}
	return s.store.ArmorGirlSignatures(uid)
}

func (s *TCPServer) changedArmorGirlsSince(uid int32, before map[int32]storage.ArmorGirlSignature, skip []*pb.ArmorGirlInfo) []*pb.ArmorGirlInfo {
	if s == nil || s.store == nil || uid <= 0 || len(before) == 0 {
		return nil
	}
	seen := make(map[int32]bool, len(skip))
	for _, ag := range skip {
		if ag != nil {
			seen[ag.GetId()] = true
		}
	}
	after := s.store.ArmorGirlSignatures(uid)
	var out []*pb.ArmorGirlInfo
	for _, guid := range storage.ChangedArmorGirlGUIDs(before, after) {
		if seen[guid] {
			continue
		}
		if info, ok := s.store.ArmorGirlInfoByGUID(uid, guid); ok && info != nil {
			out = append(out, info)
			seen[guid] = true
		}
	}
	return out
}

func (s *TCPServer) pushHandlerSync(conn net.Conn, state *tcpConnState, uid int32, sync *handler.HandlerSync) bool {
	return s.pushHandlerSyncAndGuild(conn, state, uid, sync, nil)
}

func (s *TCPServer) pushHandlerSyncAndGuild(conn net.Conn, state *tcpConnState, uid int32, sync *handler.HandlerSync, guildBytes []byte) bool {
	if conn == nil {
		return false
	}
	var pcBytes []byte
	var pushedCurr []pb.PlayerChangeReward
	var currencyCount, itemsCount, equipsCount, agsCount int
	if sync != nil && !sync.Empty() {
		if pc := buildPlayerChangeFromSync(s.store, uid, sync, nil); pc != nil {
			payload, err := pb.MarshalPlayerChangeInfo(pc)
			if err != nil {
				log.Printf("[TCP] skip 10011 PlayerChangeInfo uid=%d: %v", uid, err)
			} else {
				pcBytes = payload
				pushedCurr = pc.Currency
				currencyCount, itemsCount, equipsCount, agsCount = len(pc.Currency), len(pc.Items), len(pc.Equips), len(pc.ArmorGirls)
			}
		}
	}
	if len(guildBytes) > 0 {
		pcBytes = append(pcBytes, guildBytes...)
	}
	if len(pcBytes) == 0 {
		return false
	}
	writeTCPPacket(conn, state, pb.CmdPlayerChangeInfo, pcBytes)
	state.notePushedCurrency(pushedCurr)
	log.Printf("[TCP] Pushed 10011 (handler sync) uid=%d currency=%d items=%d equips=%d ags=%d guildBytes=%d",
		uid, currencyCount, itemsCount, equipsCount, agsCount, len(guildBytes))
	return true
}

var (
	guildPushHubMu   sync.Mutex
	guildPushServers = make(map[*storage.Store]map[*TCPServer]struct{})
)

func registerGuildPushServer(store *storage.Store, srv *TCPServer) {
	if store == nil || srv == nil {
		return
	}
	guildPushHubMu.Lock()
	defer guildPushHubMu.Unlock()
	bucket := guildPushServers[store]
	if bucket == nil {
		bucket = make(map[*TCPServer]struct{})
		guildPushServers[store] = bucket
	}
	bucket[srv] = struct{}{}
}

func unregisterGuildPushServer(store *storage.Store, srv *TCPServer) {
	if store == nil || srv == nil {
		return
	}
	guildPushHubMu.Lock()
	defer guildPushHubMu.Unlock()
	if bucket := guildPushServers[store]; bucket != nil {
		delete(bucket, srv)
		if len(bucket) == 0 {
			delete(guildPushServers, store)
		}
	}
}

func activeGuildPushServers(store *storage.Store) []*TCPServer {
	if store == nil {
		return nil
	}
	guildPushHubMu.Lock()
	bucket := guildPushServers[store]
	servers := make([]*TCPServer, 0, len(bucket))
	for srv := range bucket {
		if srv != nil {
			servers = append(servers, srv)
		}
	}
	guildPushHubMu.Unlock()
	return servers
}

// splitGuildCallerPushes partitions handler-emitted guild pushes for HTTP/TCP caller parity:
//   - preMain: 230000 GuildGvgPush (emitted before main response)
//   - postDelta: pushes emitted strictly after 10011 PlayerChangeInfo in order 17000 -> 17035 -> others.
//
// For 17031 GetGuildInfo, the main response is already GetGuildInfo_S2C (with auto-sign rewards),
// so redundant 17000 pushes are filtered out to preserve GuildDataManager.SetSignRewardData.
func splitGuildCallerPushes(cmd pb.CmdEnum, pushes []handler.GuildPush) (preMain []handler.GuildPush, postDelta []handler.GuildPush) {
	var guild17000 []handler.GuildPush
	var redPoint17035 []handler.GuildPush
	var other []handler.GuildPush
	for _, gp := range pushes {
		if gp.Cmd == 0 || len(gp.Body) == 0 {
			continue
		}
		switch gp.Cmd {
		case pb.CmdEnum_CmdEnum_GuildGvgPush:
			preMain = append(preMain, gp)
		case pb.CmdEnum_CmdEnum_GuildPush:
			if cmd == pb.Cmd_GetGuildInfo {
				continue
			}
			guild17000 = append(guild17000, gp)
		case pb.Cmd_GuildRedPointPush:
			redPoint17035 = append(redPoint17035, gp)
		default:
			other = append(other, gp)
		}
	}
	postDelta = make([]handler.GuildPush, 0, len(guild17000)+len(redPoint17035)+len(other))
	postDelta = append(postDelta, guild17000...)
	postDelta = append(postDelta, redPoint17035...)
	postDelta = append(postDelta, other...)
	return preMain, postDelta
}

func pushGuildPlayerChangeToStorePeers(store *storage.Store, guildHandler *handler.GuildHandler, peerUIDs []int32) int {
	if store == nil || guildHandler == nil || len(peerUIDs) == 0 {
		return 0
	}
	servers := activeGuildPushServers(store)
	if len(servers) == 0 {
		return 0
	}

	seen := make(map[int32]bool, len(peerUIDs))
	delivered := 0
	for _, uid := range peerUIDs {
		if uid <= 0 || seen[uid] {
			continue
		}
		seen[uid] = true
		body := guildHandler.MarshalGuildPlayerChangeInfo(uid)
		if len(body) == 0 {
			continue
		}
		for _, srv := range servers {
			delivered += srv.pushGuildPlayerChangeToUID(uid, body)
		}
	}
	return delivered
}

func (s *TCPServer) collectGuildPushConns(uid int32) map[net.Conn]*tcpConnState {
	if s == nil || uid <= 0 {
		return nil
	}
	seen := make(map[net.Conn]*tcpConnState)
	s.guildConnMu.Lock()
	for conn, state := range s.guildConns[uid] {
		if conn != nil && (state == nil || state.serverType != 5) {
			seen[conn] = state
		}
	}
	s.guildConnMu.Unlock()

	s.chatMu.Lock()
	if reg := s.chatConns[uid]; reg != nil && reg.conn != nil {
		if reg.state == nil || reg.state.serverType != 5 {
			seen[reg.conn] = reg.state
		}
	}
	s.chatMu.Unlock()
	return seen
}

func (s *TCPServer) pushGuildPacketsToUID(uid int32, pushes []handler.GuildPush) int {
	if s == nil || uid <= 0 || len(pushes) == 0 {
		return 0
	}
	seen := s.collectGuildPushConns(uid)
	if len(seen) == 0 {
		return 0
	}
	targets := make([]chatBroadcastTarget, 0, len(seen))
	for conn, state := range seen {
		targets = append(targets, chatBroadcastTarget{conn: conn, state: state})
	}
	return fanoutTCPTargets(targets, func(t chatBroadcastTarget) int {
		delivered := 0
		for _, push := range pushes {
			if push.Cmd == 0 || len(push.Body) == 0 {
				continue
			}
			if _, err := writeTCPPacketWithTimeout(t.conn, t.state, int32(push.Cmd), push.Body, tcpBroadcastWriteTimeout); err == nil {
				delivered++
			} else {
				break
			}
		}
		return delivered
	})
}

func (s *TCPServer) pushGuildPacketToUID(uid int32, push handler.GuildPush) int {
	if push.Cmd == 0 || len(push.Body) == 0 {
		return 0
	}
	return s.pushGuildPacketsToUID(uid, []handler.GuildPush{push})
}

func hasOnlineGuildPushConn(servers []*TCPServer, uid int32) bool {
	for _, srv := range servers {
		if len(srv.collectGuildPushConns(uid)) > 0 {
			return true
		}
	}
	return false
}

// pushGuildMutationToStorePeers synchronizes cross-player guild mutations over TCP
// (shared by both HTTP and TCP gateways):
//   - Direct targets (17014/17005/17003/17006):
//   - 17014 approve: 230000 -> 10011 -> 17000 -> 17035
//   - 17006 role change: 10011 -> 17000 -> 17035
//   - 17005 kick / 17003 disband: 10011 -> 17000(guildId=0, randomGuildInfo)
//   - Other online guild peers (17009 Free / 17014 / 17017 / 17002 / 17005 / 17006 / 17004 / 17012):
//   - 17000 GuildPush to refresh UIGuildHomeCtrl member/guild view live.
func pushGuildMutationToStorePeers(
	store *storage.Store,
	guildHandler *handler.GuildHandler,
	callerUID int32,
	cmd pb.CmdEnum,
	rsp []byte,
	beforeGuildID int32,
	directPeerUIDs []int32,
) int {
	if store == nil || guildHandler == nil {
		return 0
	}
	servers := activeGuildPushServers(store)
	if len(servers) == 0 {
		return 0
	}

	delivered := 0
	directSeen := make(map[int32]bool, len(directPeerUIDs))
	for _, uid := range directPeerUIDs {
		if uid <= 0 || directSeen[uid] {
			continue
		}
		directSeen[uid] = true
		if !hasOnlineGuildPushConn(servers, uid) {
			continue
		}
		var packets []handler.GuildPush
		if cmd == pb.Cmd_GuildPassJoinApply {
			if gvgPush, ok := guildHandler.BuildGuildGvgBootstrapPush(uid); ok && len(gvgPush.Body) > 0 {
				packets = append(packets, gvgPush)
			}
		}
		if body := guildHandler.MarshalGuildPlayerChangeInfo(uid); len(body) > 0 {
			packets = append(packets, handler.GuildPush{
				Cmd:  pb.CmdEnum(pb.CmdPlayerChangeInfo),
				Body: body,
			})
		}
		if guildPush := guildHandler.BuildGuildPush(uid); len(guildPush.Body) > 0 {
			packets = append(packets, guildPush)
		}
		if cmd == pb.Cmd_GuildPassJoinApply || cmd == pb.Cmd_GuildPermissionChange {
			if rp := guildHandler.BuildGuildRedPointPush(uid); len(rp) > 0 {
				packets = append(packets, handler.GuildPush{
					Cmd:  pb.Cmd_GuildRedPointPush,
					Body: rp,
				})
			}
		}
		for _, srv := range servers {
			delivered += srv.pushGuildPacketsToUID(uid, packets)
		}
	}

	broadcastUIDs := guildHandler.GuildBroadcastPeerUIDs(callerUID, cmd, rsp, beforeGuildID, directPeerUIDs)
	broadcastSeen := make(map[int32]bool, len(broadcastUIDs))
	for _, uid := range broadcastUIDs {
		if uid <= 0 || uid == callerUID || directSeen[uid] || broadcastSeen[uid] {
			continue
		}
		broadcastSeen[uid] = true
		if !hasOnlineGuildPushConn(servers, uid) {
			continue
		}
		guildPush := guildHandler.BuildGuildPush(uid)
		if len(guildPush.Body) == 0 {
			continue
		}
		for _, srv := range servers {
			delivered += srv.pushGuildPacketToUID(uid, guildPush)
		}
	}
	return delivered
}

// pushGuildGvgToStorePeers synchronizes a newly admitted member's GVG snapshot
// to that member's active TCP connections.
func pushGuildGvgToStorePeers(store *storage.Store, guildHandler *handler.GuildHandler, peerUIDs []int32) int {
	if store == nil || guildHandler == nil || len(peerUIDs) == 0 {
		return 0
	}
	servers := activeGuildPushServers(store)
	if len(servers) == 0 {
		return 0
	}

	seen := make(map[int32]bool, len(peerUIDs))
	delivered := 0
	for _, uid := range peerUIDs {
		if uid <= 0 || seen[uid] {
			continue
		}
		seen[uid] = true
		push, ok := guildHandler.BuildGuildGvgBootstrapPush(uid)
		if !ok {
			continue
		}
		for _, srv := range servers {
			delivered += srv.pushGuildPacketToUID(uid, push)
		}
	}
	return delivered
}
