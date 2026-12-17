package network

import (
	"sync"

	"server/combat"
	"server/pb"
)

// 本文件由 tcp_server.go 机械切分而来（零语义变更），承载 tcpConnState 结构体与连接态幂等标记。

// tcpConnState tracks per-connection session info
type tcpConnState struct {
	writeMu              sync.Mutex
	sessionDoneMu        sync.Mutex
	sessionDone          chan struct{}
	token                string
	accountID            string
	uid                  int32
	serverType           int32
	gmOperationsRevision uint64
	gmOperationsUID      int32
	gmOperationsToken    string
	gmOperationsPending  *gmOperationBatch
	gmRewardDelivery     gmRewardDelivery
	gmMailDelivery       gmMailDelivery
	gmLive               *gmLiveSession
	curXY                int32
	combatEngine         *combat.CombatEngine

	// lastSectionInfo 是最近一次 6001 EnterSection_S2C 下发给客户端的 info 快照。
	// 6026 EdoTensei（战败复活）回包必须带**完整** info：客户端
	// DataManager.ChangeEnterSectionMsgFunction（client_dump/lua/Data/DataManager.lua:2404）
	// 直接对 _msg.info.sectionId / _msg.info.points / _msg.info.squad.armorGirls 取下标，
	// nil 会当场崩。复活不改变地图内容，只有 reviveTimes/inBattle 需要改写，
	// 因此快照复用 6001 的真实构造结果，而不是另拼一份（另拼必漏字段）。
	lastSectionInfo *pb.BattleSectionInfo

	// sectionID 是本次进图的关卡 id（0 = 尚未进图，按序章旧逻辑处理）。
	sectionID int32
	// battleType 是本次进图的玩法类型（EnumBattle 值：0=prologue, 1=main …），
	// 由 EnterSection 时的 BattleSession.BattleType 缓存，供 6013 构造引擎后
	// 写入 CombatEngine.BattleType，最终决定 6014 push 的 type 字段。
	//
	// 【为什么必须缓存】6013 发生时活动会话可能已被更新，客户端包序是
	// 6004(FightStart) -> 6013(BattleStart)，此刻拿不到 RequestCenter 的 type；
	// 而 6014 的 type 错误会让设备版客户端整段跳过 BattleBorn 出生逻辑
	// （work/device_now/MapRoleControl.lua:327），导致敌人不显示、技能槽全空。
	battleType int32
	// currentEventID 是地图事件游标（MapData.evtGroup 中的事件 id）。
	// 非序章：EnterSection 置为该图的第一个 COMBAT 事件，FightStart 后按
	// evtGroup 顺序推进；序章：保持 0，FightStart 走旧的坐标映射兜底。
	currentEventID int32
	// fightingBattleID 是最近一次 FightStart 下发给客户端的 battleId。
	// 客户端包序是 6004 -> 6013，而 FightStart 已把事件游标推进到下一场，
	// 所以 BattleStart 必须优先用它，不能再去读一次游标（否则会开错战斗）。
	fightingBattleID int32
	// contentBattleID / contentFromConfig 是 6001 进图内容块的 battleID
	// 与来源标记缓存（t52）：塔/暗区/猫球等「无地图事件、单场战斗」内容块
	// currentEventID == 0，6004 的 battleIDFromEvent 恒失败；此时直用这里
	// 缓存的 content.battleID。序章 content 来自 prologueSectionContent
	//（fromConfig=false、battleID=""），缓存恒为空，6004 仍走旧坐标兜底。
	contentBattleID   string
	contentFromConfig bool

	// enterRejected（t88 失败门闩）：本连接最近一次 6001 因伪境坏行被 5017
	// 拒绝后置位；6004/6013 遇闩直接回 5017 不生成战斗；仅下一次 6001
	// 完整验证通过并提交合法进图状态/成功响应时清零，其余失败路径保留。
	enterRejected bool

	// enteredSection（t93 入口门闩）：本连接最近一次6001完整验证通过并即将下发成功响应时置位；6013建引擎成功时消耗，重发怓前必先有新的6001。门闩只做请求生命周期判定，绝不充当持久实例身份。
	enteredSection bool
	// lastStartedBattleID（t22）：本连接最近一次**成功** 6013 的 battleId。
	// 只服务 6013 门闩第三态（同图合法新战斗）的「这一战开过没有」判定：
	// 同一 battleId 的第二次 6013（期间没有新的成功 6001）必须回 5017，
	// 而不是被「战斗属于本关」的配表判据放行。
	// 生命周期：仅成功 6013 覆盖；6001 不清它（新鲜 6001 走第一态放行），
	// 也不参与实例身份与结算幂等（那是 enteredSection / replayBattleID /
	// settledBattles 的职责，四者正交、互不替代）。
	lastStartedBattleID int32
	// sectionQuit 标记本连接是否已退出当前关卡地图探索（6008 QuitSection 或 6003 EXIT）。
	sectionQuit bool

	// playSessionID（t93）：本连接当前战斗绑定的持久化游玩实例SessionID（备查/日志），实例本体在store。
	playSessionID string

	// battleSeedRunSeq（#21）：无游玩实例路径（序章/试用/无 sectionID 上下文）每次
	// 构造战斗引擎时单调递增的种子序号。CombatEngine.SessionID 只作本场 RNG 种子与
	// BuffApplicationKey 的身份，绝不落盘、不参与结算幂等；绑定实例的路径用
	// token|playSessionID（每次 2002 重开换新实例 → 自然 reroll），无实例路径靠该
	// 序号避免同 token 重开同一场次复现同一随机序列。5001 复位块不清它（单调更安全）。
	battleSeedRunSeq int32

	// trialCustomIDs（t3 战姬试用 trail=7）：本次进图的试用队 CustommadeagData id 列表
	// （[会话SquadID(试用战姬)] + CustommadebattleData.ExConfigure 友军），6004 选引擎时用。
	trialCustomIDs []int32

	// foughtBattles 记录**本连接会话内已经下发过**的 battleId
	// （6004 FightStart 下发的、以及 6019 清场后直推 6014 的都算）。
	//
	// 它只服务于 nextBattleAfterClear 的硬护栏：候选「下一场」若已在本会话
	// 打过，绝不再次下发，直接收口走 6021。没有这条护栏，1-2（16100102）
	// 会 23010201 -> 23010202 -> 23010203 -> 23010202 -> … 无限对跳。
	//
	// 【为什么记在连接上，而不是查 store 的胜场】见 storage/battle_win.go
	// HasWonBattle 的注释：关卡允许重复刷，且 store 按实例隔离，
	// 跨会话的胜场集合会把「重刷」误判成「已打过」。
	foughtBattles map[int32]bool

	// ---- t15（2026-11-09）：代理作战胜利回图重复进战 5017 的窄修复状态 ----
	//
	// settledBattles 记录本连接内**已推送 6021 胜利收口**的 battleId。
	// 与 foughtBattles（已下发）的区别：这里只记真正打完并结算的场次。
	// 仅用于判定「客户端回图后再次触发的其实是本链已打完的最后一战」。
	settledBattles map[int32]bool
	// battleEventIDs 是 battleId → 该场对应的地图 COMBAT 事件 id（6004/6014 时记录）。
	// 收口时据此持久化「已清事件」，供重连 6001 的 SaveEventIds。
	battleEventIDs map[int32]int32
	// mapEventAckCursorEventID / mapEventAckCursorBattleID 是本连接当前地图
	// 非战斗事件应答游标及其绑定的真实战斗前沿。
	mapEventAckCursorEventID  int32
	mapEventAckCursorBattleID int32
	// replayBattleID 是 6004 识别出的「已结算战斗重复触发」的 battleId；
	// 6013 只对这个 battleId 放行门闩（合法重放），其余 6013 行为不变。
	replayBattleID int32
	// replaySettlement 在 6013 走合法重放分支时置位；收口时跳过 MOH 结算/奖励
	// （幂等，不重复发奖），仍下发 6021 让客户端退出战斗。
	replaySettlement bool

	// Prologue (Section 16000000) scene transition bookkeeping.
	// 1st MapEvent at curXY=201 is PLOT 20000007 (drama start),
	// 2nd is CHANGESCENE 20000011 (drama end) -> server pushes Transmit_S2C to 102.
	prologueMapEvents          int32
	prologueFirstBattleCleared bool
	prologueSceneSwitched      bool

	// promotionPushSent 保证 19002 PromotionInfoPush 每连接只推一次。
	// 客户端主界面签到模块靠它做一次性初始化；重复 EnterSection 不重发。
	promotionPushSent bool

	// displayPushSent 保证 2012 DisplayPush 每连接只推一次。
	// TCP 只承担登录期这一次全量快照；实时增量走 HTTP 2003/2010/2007 的
	// trailing 推送（TCP 根本没有这三条命令的分支）。
	displayPushSent bool

	// chapterPushSent 保证 2008 ChapterListPush 每连接只推一次。
	// 客户端 ChapterSectionDataManager.SetClientChapterInfo 是**初始化**语义
	// （DataManager.lua:1052），整表推一次即可；大量 SectionInfo 不宜重复下发。
	chapterPushSent bool

	// activityConfigPushSent 保证 12014 ActivityConfigsPush 每连接只推一次。
	//
	// 主路径是 HTTP 侧 10002 响应尾随推送（那里才能保证晚于客户端
	// SignDataManager.Init()）。但纯 TCP 登录的会话（以及 10002 尾部推送
	// 因任何原因没发出去的情况）也需要一次兜底，否则客户端主界面在
	// CardPoolDataMananger.GetShowType -> ActivityManager.GetDrawCardConfig
	// 上会直接对 nil 索引崩溃（2026-10-25 真机 :
	// "attempt to index upvalue 'm_DrawCardData' (a nil value)"）。
	activityConfigPushSent bool

	// signPushSent 保证 12002 SignPush / 12012 SignRewardPush 每连接只推一次。
	//
	// 与 12014 同型：客户端从不主动请求这两包（DataManager.lua:308-310 只有
	// 回调注册），签到列表与「今天可签」红点全靠推送填充；不推则
	// SignDataManager.GetData/GetCanData 全 nil，签到面板为空。
	signPushSent bool

	// passHomePushUID 记录 310000 BattlePassPush（新版舰队计划主页数据；故意不发旧版
	// 15000 NowEventPass 以隐藏旧入口）已经为哪个 uid 主动下发过。
	//
	// 用 uid 而不是 bool 做幂等键：同一条连接可能重登/换号，通行证进度是玩家相关数据，
	// 5001 重登在 resetForRelogin 中清零，换号后必须重发，否则新号会看到旧状态。
	passHomePushUID int32

	// superCatPushSent 保证 4055 AllSuperCatBallPush 每连接最多补推一次。
	// 5001 重登的 state 复位块故意不清它：同连接重登/换号不重复推送
	// （handover_residuals_requirements.md R1.3）。
	superCatPushSent bool

	// heartPushSentUID 记录 4017 ArmorGirlHeartPush 已主动兜底推过的 uid。
	heartPushSentUID int32

	// NP-05：每会话登录尾推幂等/短路缓存（全部在 resetForRelogin 清零）。
	//   loginInfoServedUID      —— 已观测到 s.store.LoginInfoServed(uid)==true 的 uid（避免每包重复查锁）
	//   loginTailCheckedUID     —— 已完成整套登录尾推核验的 uid（后续包直接短路，仅保留无锁跨天检查）
	//   loginDayRecordedKey     —— 已调用 RecordLoginDay 的 05:00 服务日键（跨天时重新触发）
	//   handBookShowPushSentUID —— 已检查/下发 4037 HandBookShowPush 的 uid
	//   alchemyPushSentUID      —— 已检查/下发 12020 AlchemyPush 的 uid
	loginInfoServedUID      int32
	loginTailCheckedUID     int32
	loginDayRecordedKey     string
	handBookShowPushSentUID int32
	alchemyPushSentUID      int32

	// squadSnap / squadPb 是 EnterSection 时定格的「本次进图编队」（t14）。
	//   squadSnap —— 6004 FightStart 造战斗引擎用（非序章），
	//                数值来自玩家存档面板，与 10002 同源；
	//   squadPb   —— 6021 BattleEnd_S2C_Push 的 Squad 字段，与 6001 的 Squad
	//                是同一份数据（否则结算界面显示的是另一队人）。
	// 序章两者都为 nil ⇒ 继续走 buildPrologueSquadForBattle /
	// NewPrologueCombatEngine，逐字节保持旧行为。
	squadSnap *combat.SquadInput
	squadPb   *pb.BattleSquad

	// mapCarryover 是同图跨坐标多遇敌点（主线/困难/迷宫/活动走图）的战后续战快照，
	// 严格绑定 SectionID + PlaySessionID + BattleType；在终战/退关/战败/MOH 轮结算/
	// 新 6001/5001 重登/6026 复活等生命周期边界彻底清零，绝不串关或串轮。
	mapCarryover *combat.SquadCarryoverSnapshot
	// battleStartDeadPos 记录本场 6013 开战时已阵亡的站位集合（用于 6019 收口死亡遥测增量计账，
	// 避免跨遇敌点带入的已阵亡单位被重复计入 RecordBattleChainTelemetry）。
	battleStartDeadPos map[int32]bool

	// autoBattle 是 6022 Cmd_AutoBattle 的「自动战斗开关」权威副本（t32）。
	//
	// 为什么必须由服务端持有：客户端在 10-23 热更后 MapDataControl.GetCombatMsgBlock()
	// 返回 m_AudoSend or m_Audo，自动模式下 OnSelectTarget 整块被跳过、6017 RoundSkill
	// 永不发出（t28 根因档案 combat_autobattle_t28.md）。官方语义即「自动模式下由
	// 服务端代为出手并推 6018，客户端只播演出」，所以本字段驱动 6015 之后的玩家代打。
	//
	// 生命周期：6022 写入并同步落库；6001 合法显式进图复位瞬态后按持久偏好恢复（见下方 foughtBattles 复位块，
	// 重连不清、与 foughtBattles 同作用域）；6013 不复位（6014 无 auto 字段，单方复位会
	// 让客户端仍处在自动 UI 而服务端不再代打，重新死锁）。
	autoBattle bool

	// autoTargetSide/autoTargetPos 是 6025 AutoTarget 最近一次上报的自动选敌标记
	// （side 为客户端阵营串，pos 为点位）。服务端自动回合由 tcpRunPlayerAutoTurn 代打，
	// 需要按玩家选敌出手时读这两个字段；6025 本身无 errorCode，回包就是确认。
	autoTargetSide string
	autoTargetPos  int32

	// pushedCurrency 记录当前单包 dispatch 期间已由业务处理器写入 10011 的货币终值（defID -> count），
	// 供 tcp_server.go handleConn 尾部的通用 CurrencyDelta 跳过已推货币，消除双重 10011 推送。
	pushedCurrency map[int32]int32

	// battleEnded 记录当前战斗是否已推送 6021 终局结算。
	// 收到重复 6019 时回执 ACK 并重传 6020/6021，不重复推进波次/胜场/奖励/状态（幂等性与可靠交付）。
	battleEnded       bool
	lastBattleEndPush *pb.BattleEnd_S2C_Push

	// t19：同一次行动的 6019 去重。
	//
	// 为什么不能直接用 reReq.Round 当幂等键：RoundEnd 请求体只有一个 round
	// 字段（server/pb/ChatAndBattle.pb.go:3972-3977），而客户端的重发与
	// 「下一次行动」在 wire 上同形（CombatMainController.lua:1663-1692 的
	// WaitForServer('end', resend) 会把同一个 round 再发一次），且换波后
	// round 会回到 1，会和上一波的首个 round 撞车。
	//
	// 因此用服务端自持的「本次行动是否已结算」标记：6015 RoundStart（客户端
	// 每个行动开始必发一次）把它清零，6019 成功结算后置位。置位期间再收到
	// 6019 即判定为重发：只回 ACK，不 tick 冷却/buff、不推进排异、不记胜场、
	// 不换波次。
	roundEndSettled      bool
	roundEndSettledRound int32
	// t5：首次6019的稳定结算Key（BattleID/Wave/Round/turnID/actor）；重放复用同一Key，
	// 不按每次网络投递重建新身份。首次请求Key由入口保存。
	skillFWSettlementKey string

	// t2：本次行动的 6018 是否已推（6017 手动结算 / 自动代打出）。
	// 6015 清零；6022 上升沿只在未结算且轮到我方存活单位时补代打，
	// 避免与已发出的 6017 重复结算同一行动。
	actionSkillSettled bool

	// lastRoundSkillPush / lastRoundSkillPushRound（t10 B1）：最近一次真正下发的
	// 6018 原始字节及其回合号。
	//
	// 为什么需要缓存：真机 DataManager.lua:228-252 没有 6017 回调，
	// RoundSkill_S2C.errorCode 客户端根本不读；CombatMainController.OnSelectTarget
	// (:1917-1941) 发 6017 前就把 netsending 置 true，而 netsending 只由 6018 推送
	// (CombatDataManager.lua:289 NetSendCallback) 解除。客户端 WaitForServer(:39-56)
	// 还会把同一次行动重发最多 3 次。所以「重复 6017」既不能二次结算，也不能
	// 什么都不回 —— 必须把上一次的字节原样重放，客户端才会解锁并保持同一份状态。
	//
	// 只有 round 与引擎当前回合相同的缓存才可重放：跨回合重放会把上一回合的
	// 演出/血量塞进本回合的 allCombatFightData[roundnum]。
	skillFWCastKey          string                     // admitted action identity, reset by the next 6015
	roundSkillResponse      *skillFWRoundSkillResponse // frozen manual request/ACK/6018 for this action
	skillFWSupportKey       string
	skillFWSupportAction    int32
	skillFWSupportSeq       uint64
	lastRoundSkillPush      []byte
	lastRoundSkillPushRound int32
}

// markSettled 记下本会话已推送 6021 胜利的战斗（t15）。
func (st *tcpConnState) markSettled(battleID int32) {
	if st == nil || battleID == 0 {
		return
	}
	if st.settledBattles == nil {
		st.settledBattles = map[int32]bool{}
	}
	st.settledBattles[battleID] = true
}

// isSettled 判断某场战斗是否已在本连接内结算过（t15）。
func (st *tcpConnState) isSettled(battleID int32) bool {
	if st == nil || battleID == 0 {
		return false
	}
	return st.settledBattles[battleID]
}

// noteBattleEvent 记录 battleId 与地图事件 id 的对应关系（t15）。
func (st *tcpConnState) noteBattleEvent(battleID, eventID int32) {
	if st == nil || battleID == 0 || eventID == 0 {
		return
	}
	if st.battleEventIDs == nil {
		st.battleEventIDs = map[int32]int32{}
	}
	st.battleEventIDs[battleID] = eventID
}

// battleEvent 返回某场战斗对应的地图事件 id（0 = 无映射）。
func (st *tcpConnState) battleEvent(battleID int32) int32 {
	if st == nil || st.battleEventIDs == nil {
		return 0
	}
	return st.battleEventIDs[battleID]
}

// markFought 记下本会话已经下发过的 battleId（0 忽略）。
func (st *tcpConnState) markFought(battleID int32) {
	if st == nil || battleID == 0 {
		return
	}
	if st.foughtBattles == nil {
		st.foughtBattles = make(map[int32]bool, 4)
	}
	st.foughtBattles[battleID] = true
}

// hasFought 报告本会话是否已经下发过该 battleId。
func (st *tcpConnState) hasFought(battleID int32) bool {
	if st == nil || battleID == 0 {
		return false
	}
	return st.foughtBattles[battleID]
}

// sessionDoneChan returns the cancellation channel for the current login
// session, lazily initializing it so zero-valued tcpConnState structs work safely.
func (st *tcpConnState) sessionDoneChan() <-chan struct{} {
	if st == nil {
		ch := make(chan struct{})
		close(ch)
		return ch
	}
	st.sessionDoneMu.Lock()
	defer st.sessionDoneMu.Unlock()
	if st.sessionDone == nil {
		st.sessionDone = make(chan struct{})
	}
	return st.sessionDone
}

// cancelSession idempotently closes the current session cancellation channel
// so delayed per-session goroutines exit promptly on disconnect.
func (st *tcpConnState) cancelSession() {
	if st == nil {
		return
	}
	st.sessionDoneMu.Lock()
	defer st.sessionDoneMu.Unlock()
	if st.sessionDone == nil {
		ch := make(chan struct{})
		close(ch)
		st.sessionDone = ch
		return
	}
	select {
	case <-st.sessionDone:
	default:
		close(st.sessionDone)
	}
}

// rotateSessionDone cancels any delayed goroutines attached to the previous
// login session and installs a fresh open cancellation channel for the new login.
func (st *tcpConnState) rotateSessionDone() <-chan struct{} {
	if st == nil {
		return nil
	}
	st.sessionDoneMu.Lock()
	defer st.sessionDoneMu.Unlock()
	if st.sessionDone != nil {
		select {
		case <-st.sessionDone:
		default:
			close(st.sessionDone)
		}
	}
	ch := make(chan struct{})
	st.sessionDone = ch
	return ch
}

// isSessionActive reports whether expected is still the active, uncancelled
// session cancellation channel for st.
func (st *tcpConnState) isSessionActive(expected <-chan struct{}) bool {
	if st == nil || expected == nil {
		return false
	}
	st.sessionDoneMu.Lock()
	defer st.sessionDoneMu.Unlock()
	if st.sessionDone != expected {
		return false
	}
	select {
	case <-st.sessionDone:
		return false
	default:
		return true
	}
}

func (st *tcpConnState) resetForRelogin() {
	if st == nil {
		return
	}
	st.writeMu.Lock()
	defer st.writeMu.Unlock()
	gmLive := st.gmLive
	st.token = ""
	st.accountID = ""
	st.uid = 0
	st.serverType = 0
	st.gmOperationsRevision = 0
	st.gmOperationsUID = 0
	st.gmOperationsToken = ""
	st.gmOperationsPending = nil
	st.gmRewardDelivery = gmRewardDelivery{}
	st.gmMailDelivery = gmMailDelivery{}
	st.gmLive = gmLive
	st.curXY = 0
	st.combatEngine = nil
	st.lastSectionInfo = nil
	st.sectionID = 0
	st.battleType = 0
	st.currentEventID = 0
	st.fightingBattleID = 0
	st.contentBattleID = ""
	st.contentFromConfig = false
	st.enterRejected = false
	st.enteredSection = false
	st.lastStartedBattleID = 0
	st.sectionQuit = false
	st.playSessionID = ""
	st.trialCustomIDs = nil
	st.foughtBattles = nil
	st.settledBattles = nil
	st.battleEventIDs = nil
	st.mapEventAckCursorEventID = 0
	st.mapEventAckCursorBattleID = 0
	st.replayBattleID = 0
	st.replaySettlement = false
	st.prologueMapEvents = 0
	st.prologueFirstBattleCleared = false
	st.prologueSceneSwitched = false
	st.promotionPushSent = false
	st.displayPushSent = false
	st.chapterPushSent = false
	st.activityConfigPushSent = false
	st.signPushSent = false
	st.passHomePushUID = 0
	st.loginInfoServedUID = 0
	st.loginTailCheckedUID = 0
	st.loginDayRecordedKey = ""
	st.handBookShowPushSentUID = 0
	st.alchemyPushSentUID = 0
	// C-P1-2：4055 AllSuperCatBallPush 为每连接最多一次的幂等契约，5001 重登必须保留 superCatPushSent。
	st.squadSnap = nil
	st.squadPb = nil
	st.mapCarryover = nil
	st.battleStartDeadPos = nil
	st.autoBattle = false
	st.autoTargetSide = ""
	st.autoTargetPos = 0
	st.battleEnded = false
	st.lastBattleEndPush = nil
	st.roundEndSettled = false
	st.roundEndSettledRound = 0
	st.skillFWSettlementKey = ""
	st.actionSkillSettled = false
	st.skillFWCastKey = ""
	st.roundSkillResponse = nil
	st.skillFWSupportKey = ""
	st.skillFWSupportAction = 0
	st.skillFWSupportSeq = 0
	st.lastRoundSkillPush = nil
	st.lastRoundSkillPushRound = 0
	st.pushedCurrency = nil
}

func (st *tcpConnState) resetDispatchSyncState() {
	if st == nil {
		return
	}
	st.pushedCurrency = nil
}

func (st *tcpConnState) notePushedCurrency(rewards []pb.PlayerChangeReward) {
	if st == nil || len(rewards) == 0 {
		return
	}
	if st.pushedCurrency == nil {
		st.pushedCurrency = make(map[int32]int32, len(rewards))
	}
	for _, r := range rewards {
		if r.DefID > 0 {
			st.pushedCurrency[r.DefID] = r.Count
		}
	}
}

func (st *tcpConnState) filterUnpushedCurrency(rewards []pb.PlayerChangeReward) []pb.PlayerChangeReward {
	if st == nil || len(st.pushedCurrency) == 0 || len(rewards) == 0 {
		return rewards
	}
	out := make([]pb.PlayerChangeReward, 0, len(rewards))
	for _, r := range rewards {
		if pushedCount, ok := st.pushedCurrency[r.DefID]; ok && pushedCount == r.Count {
			continue
		}
		out = append(out, r)
	}
	return out
}

// clearMapCarryover 彻底清理同图跨遇敌点续战快照与开战阵亡基线。
func (st *tcpConnState) clearMapCarryover() {
	if st == nil {
		return
	}
	st.mapCarryover = nil
	st.battleStartDeadPos = nil
}

// recordBattleStartDeadPlayers 记下本场 6013 开战时我方已阵亡站位，
// 供 6019 收口遥测只累计本场新增阵亡，不重复计账。
func (st *tcpConnState) recordBattleStartDeadPlayers() {
	if st == nil {
		return
	}
	if st.combatEngine == nil {
		st.battleStartDeadPos = nil
		return
	}
	st.battleStartDeadPos = st.combatEngine.PlayerDeadPositions()
}

// squadForBattleEnd 返回 6021 BattleEnd_S2C_Push 要下发的编队（t14）。
//
// 非序章：克隆 EnterSection 定格的那份编队并覆盖战后真实 HP/CP/CD/阵亡/排异，
// 保持与 6001 同源的同时把战后真实状态同步回客户端地图 UI；
// 序章：没有快照，保持 buildPrologueSquadForBattle 的旧行为。
func (st *tcpConnState) squadForBattleEnd(battleID int32) *pb.BattleSquad {
	if st == nil {
		return buildPrologueSquadForBattle(battleID, 0)
	}
	if st.squadPb != nil {
		if st.combatEngine != nil && st.sectionID != prologueSectionID && st.battleType != 0 {
			return combat.BuildBattleEndSquad(st.squadPb, st.combatEngine)
		}
		return st.squadPb
	}
	return buildPrologueSquadForBattle(battleID, st.uid)
}

// supportEnergyForBattleEnd 返回 6021 BattleEnd_S2C_Push 的 Energy 字段。
// 序章保持 defaultSupportGirlEnergy 零变化；非序章从真实战斗引擎导出战后支援能量与支援战姬列表。
func (st *tcpConnState) supportEnergyForBattleEnd() []*pb.SupportGirlEnergy {
	if st == nil {
		return defaultSupportGirlEnergy(0)
	}
	if st.combatEngine != nil && st.sectionID != prologueSectionID && st.battleType != 0 {
		if energy := st.combatEngine.BuildBattleEndSupportEnergy(); len(energy) > 0 {
			return energy
		}
	}
	return defaultSupportGirlEnergy(st.uid)
}
