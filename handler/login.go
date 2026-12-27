package handler

import (
	"fmt"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"
	"server/config"
	"server/game"
	"server/model"
	"server/pb"
	"server/storage"
)

// serverTimeZoneHours 是下发给客户端的服务器时区，**单位是小时（不是秒）**。
//
// 【为什么不是 28800】客户端 TimeCenter.SetServerTime(serverTime, serverTimeZone)
// 内部做 mServerTimeZone = serverTimeZone * 3600（work/effective_lua/TimeCenter.lua:120），
// 即它期望收到「小时」。而 OSDateTimeZone 里 clientTimeZone =
// os.difftime(os.time(), os.time(os.date("!*t", os.time())))（:268-271）返回的是**秒**（东八区 28800），
// 两者同单位比较：
//
//	传 8    -> mServerTimeZone = 8*3600 = 28800 秒 -> offset = 28800-28800 = 0 -> 显示正确；
//	传 28800-> mServerTimeZone = 103,680,000 秒   -> offset ≈ +1200 天 -> ServerDate 落到 2030 年。
//
// t25-A 真机复验失败（每日补给卡在 08:30 仍蓝「领取」）正是后者：客户端
// MissionDataManager.CheckMission 用 TimeCenter.ServerDate().hour 判本地窗口，
// 错位后 hour 恒落在窗口内，客户端把 state 0 抬成 1（FINISHED）点亮按钮，
// 而服务端用真实时间判「已出窗」-> 8002 回「无可领任务」。
const ServerTimeZoneHours int32 = 8

// serverTimeZoneHours 是包内简写（同一常量，避免包内每处都写导出名）。
const serverTimeZoneHours = ServerTimeZoneHours

// LoginHandler handles login, registration, and enter game requests
type LoginHandler struct {
	store *storage.Store
}

// NewLoginHandler creates a LoginHandler
func NewLoginHandler(store *storage.Store) *LoginHandler {
	return &LoginHandler{store: store}
}

// HandlePlayerLogin (MsgID: 10000)
func (h *LoginHandler) HandlePlayerLogin(req *pb.PlayerLogin) (*pb.PlayerLogin_S2C, error) {
	return h.HandlePlayerLoginWithHost(req, "")
}

// HandlePlayerLoginWithHost (MsgID: 10000) resolves battle Host/Port using
// the caller's HTTP request host when AGF_TCP_HOST / AGF_PUBLIC_HOST are unset.
func (h *LoginHandler) HandlePlayerLoginWithHost(req *pb.PlayerLogin, publicHost string) (*pb.PlayerLogin_S2C, error) {
	// t4：body AppUid 是裸 SDKUid（如 10009），必须归一为 ChannelID_SDKUid
	// 全量形式（如 4_10009），否则与 10001/10002 信封身份分叉、反复走 Temp。
	// 含 "_" 的老测试/全量账号原样通过（CanonicalAccountID 内保证）。
	appUID := storage.CanonicalAccountID(req.GetAppUid(), req.GetChannelId())
	channelID := req.GetChannelId()
	sdkType := req.GetSdkType()

	acc := h.store.GetOrCreateAccountSnapshot(appUID, channelID, sdkType)
	now := time.Now().Unix()

	// 1. Check ban (read from lock-free value snapshot)
	if acc.Status == 1 && acc.BanEndTime > now {
		return &pb.PlayerLogin_S2C{
			Result:     proto.Int32(int32(pb.Err_BlackList)), // 3
			Now:        proto.Int32(int32(now)),
			BanEndTime: proto.Int32(int32(acc.BanEndTime)),
			TimeZone:   proto.Int32(serverTimeZoneHours),
		}, nil
	}

	// 2. Query player (lock-free value snapshot)
	playerSnap, ok := h.store.GetPlayerLoginSnapshotByAccount(appUID)
	if !ok {
		// New player
		tempSess, tempToken := h.store.CreateTempSession(appUID)
		battleHost, battlePort := config.PublicBattleEndpointForHost(publicHost)
		config.RecordClientPublicHost(tempSess.TempUID, publicHost)
		return &pb.PlayerLogin_S2C{
			Result: proto.Int32(int32(pb.Err_NewPlayer)), // 1
			// 必须与后续 PlayerRegist_S2C 的 uid 同源：客户端 OnLoginCallBack 与
			// OnCreateCallBack 都会 SetUserId(msg.uid)，并据此算 GetNewID()
			// (= plantform..'_'..userid)。早先这里写死 10001，而 CreatePlayer
			// 实际分配 100001+，导致创角后客户端阵营 ID 静默漂移。
			// 占位 uid 走独立段 900000001+，与正式玩家 uid 零重叠。
			Uid:               proto.Int32(tempSess.TempUID),
			Section:           proto.Int32(16000000),
			Host:              proto.String(battleHost),
			Port:              proto.Int32(battlePort),
			Now:               proto.Int32(int32(now)),
			TimeZone:          proto.Int32(serverTimeZoneHours),
			Token:             proto.String(tempToken),
			ServerDataVersion: proto.String("1.0.0"),
		}, nil
	}

	// Existing player: serialize per-uid login state updates (token issuance, profile
	// normalization, task convergence) at the outermost lock hierarchy level.
	defer h.store.LockUID(playerSnap.UID)()

	config.RecordClientPublicHost(playerSnap.UID, publicHost)
	token := storage.GenerateToken(appUID)
	h.store.SetAccountToken(appUID, token, playerSnap.UID)
	if playerSnap.CreatedAt <= 0 {
		h.store.NormalizePlayerHomeProfile(playerSnap.UID)
		if refreshed, ok2 := h.store.GetPlayerLoginSnapshot(playerSnap.UID); ok2 {
			playerSnap = refreshed
		}
	}

	// ---- t29：登录时把任务进度与存量事实对齐 ----
	//
	// 任务进度是「重算型」而不是「累加型」：只要计数器权威，重算就能收敛。
	// 登录是最合适的收敛点 —— 玩家离线期间的所有事实（战姬收集数、章节
	// 通关数）都在这里被抬进计数器，再一次性反映到任务进度上；跨天时
	// 同一入口还会顺带刷新 funType=27 的每日时间窗（见 RecomputeAllTaskProgress）。
	// 失败不影响登录（例如该账号还没有任何任务槽，属正常）。
	h.store.RecomputeAllTaskProgress(playerSnap.UID)

	return &pb.PlayerLogin_S2C{
		Result: proto.Int32(int32(pb.Err_Success)), // 9
		Uid:    proto.Int32(playerSnap.UID),
		Token:  proto.String(token),
		// 已绑定账号：显式下发 section = 0（主城），不要省略字段。
		// 省略时客户端 MapDataManager.sectionId = msg.section 得到 nil 而不是 0，
		// 而 S1EnterMain / UIRTABanPickCtrl 都显式置 0，说明客户端预期这里是数字。
		// 新玩家分支仍下发 16000000（进序章），见上面 !ok 分支。
		Section:           proto.Int32(0),
		Now:               proto.Int32(int32(now)),
		TimeZone:          proto.Int32(serverTimeZoneHours),
		ServerDataVersion: proto.String("1.0.0"),
		RoleName:          proto.String(playerSnap.Name),
		RoleLevel:         proto.Int32(playerSnap.Level),
		RoleCreateTime:    proto.Int32(int32(playerSnap.CreatedAt)),
	}, nil
}

// HandleCDKEYCheck (MsgID: 10025)
func (h *LoginHandler) HandleCDKEYCheck(req *pb.CDKEYCheck) (*pb.CDKEYCheck_S2C, error) {
	return &pb.CDKEYCheck_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Have:      proto.Bool(true),                   // Free pass
	}, nil
}

// HandleCDKEYSet (MsgID: 10024)
func (h *LoginHandler) HandleCDKEYSet(req *pb.CDKEYSet) (*pb.CDKEYSet_S2C, error) {
	return &pb.CDKEYSet_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Can:       proto.Bool(true),
	}, nil
}

// HandleRandomName (MsgID: 10003)
func (h *LoginHandler) HandleRandomName(req *pb.RandomName) (*pb.RandomName_S2C, error) {
	surnames := []string{"云雀", "奥特", "兰德", "零式", "苍蓝", "绯红", "银翼", "星痕"}
	names := []string{"妮欧", "蕾拉", "千早", "苏里尔", "米尔维斯", "莫莉", "爱丽丝", "琉璃"}

	return &pb.RandomName_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Surname:   surnames,
		Name:      names,
	}, nil
}

// HandleCheckName (MsgID: 10004)
func (h *LoginHandler) HandleCheckName(req *pb.CheckName) (*pb.CheckName_S2C, error) {
	name := strings.TrimSpace(req.GetName())
	runes := []rune(name)

	// Length check (1~8 characters)
	if len(runes) < 1 || len(runes) > 8 {
		return &pb.CheckName_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_NameIncompatible)), // 10003
		}, nil
	}

	// Sensitive words
	lower := strings.ToLower(name)
	if strings.Contains(lower, "admin") || strings.Contains(lower, "gm") || strings.Contains(lower, "fuck") || strings.Contains(lower, "sb") {
		return &pb.CheckName_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_NameHasBlackWord)), // 10055
		}, nil
	}

	// Duplicate check
	if h.store.CheckNameExists(name) {
		return &pb.CheckName_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_PlayerExists)), // 10001
		}, nil
	}

	return &pb.CheckName_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
	}, nil
}

// HandlePlayerRegist (MsgID: 10001)
func (h *LoginHandler) HandlePlayerRegist(accountID string, req *pb.PlayerRegist) (*pb.PlayerRegist_S2C, error) {
	// 统一剥离渠道前缀（与 HandlePlayerLoginWithHost 保持同源账号键）。
	accountID = storage.CanonicalAccountID(accountID, req.GetChannelId())
	// P0-1 幂等创角：账号已绑定角色时不再回 Err_PlayerExists。
	// 客户端 UICreateRoleCtrl.OnCreateCallBack 只处理 Success/SdkTimeOut，
	// 其它错误码仅打点无 UI 反馈，会导致界面静默卡死；因此这里复用既有
	// 角色的 uid + token 返回成功，且不新建任何 player 数据。
	if accountID != "" {
		if existing, ok := h.store.GetPlayerLoginSnapshotByAccount(accountID); ok {
			token := h.store.GetAccountToken(accountID)
			if token == "" {
				token = storage.GenerateToken(accountID)
				h.store.SetAccountToken(accountID, token, existing.UID)
			}
			log.Printf("[REGIST] idempotent: account=%s already bound to uid=%d (name=%q), return existing role", accountID, existing.UID, existing.Name)
			return &pb.PlayerRegist_S2C{
				ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
				Uid:       proto.Int32(existing.UID),
				Token:     proto.String(token),
			}, nil
		}
	}

	name := strings.TrimSpace(req.GetUName())
	runes := []rune(name)

	if len(runes) < 1 || len(runes) > 8 {
		return &pb.PlayerRegist_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_NameIncompatible)),
		}, nil
	}

	if h.store.CheckNameExists(name) {
		return &pb.PlayerRegist_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_PlayerExists)),
		}, nil
	}

	commanderID := req.GetCommanderId()
	if commanderID == 0 {
		commanderID = 17000002
	}
	player, token, err := h.store.CreatePlayer(accountID, name, commanderID, req.GetChannelId())
	if err != nil {
		// Concurrent duplicate 10001 for the same account: converge idempotently.
		if accountID != "" {
			if existing, ok := h.store.GetPlayerLoginSnapshotByAccount(accountID); ok {
				existingToken := h.store.GetAccountToken(accountID)
				if existingToken == "" {
					existingToken = storage.GenerateToken(accountID)
					h.store.SetAccountToken(accountID, existingToken, existing.UID)
				}
				return &pb.PlayerRegist_S2C{
					ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
					Uid:       proto.Int32(existing.UID),
					Token:     proto.String(existingToken),
				}, nil
			}
		}
		return &pb.PlayerRegist_S2C{
			ErrorCode: proto.Int32(int32(pb.Err_PlayerExists)),
		}, nil
	}

	return &pb.PlayerRegist_S2C{
		ErrorCode: proto.Int32(int32(pb.Err_Success)), // 9
		Uid:       proto.Int32(player.UID),
		Token:     proto.String(token),
	}, nil
}

// equipSnapshotHookForTest 是【仅测试用】的时序钩子：在取完装备快照之后、
// 逐战姬推导与容器组装之前触发，用于确定性复现"快照后被并发新增并穿戴"的
// TOCTOU 时序。
//
// 未导出、生产路径恒为 nil（每请求一次 nil 判空），且**只在同包测试文件
// login_snapshot_test.go 里被赋值** —— 没有任何导出的设置入口。
var equipSnapshotHookForTest func()

// LoginGetInfoResult bundles main S2C and proactive Push messages
type LoginGetInfoResult struct {
	MainACK           *pb.PlayerLoginGetInfo_S2C
	RedPointPush      *pb.RedPoint_S2C_Push
	FunctionPush      *pb.Function_S2C_Push
	ModuleRefreshPush *pb.ModuleRefreshPush
	// RequestUrlPushRaw 是 10118 RequestUrlPush 手工线束（server/pb/profile_push_manual.go）
	// 恒等占位：cmdIds 空/url 空/offline=false/reward=1，与“从不推送”等效。
	RequestUrlPushRaw []byte
}

// buildSupportGirlPb 把支援库存转成线束形态（t3）：id/showId/favorability
// 三字段必填（客户端 InitSupportAGList 无 nil 守卫，直查双表）。
// 空库存返回空非 nil 切片，与旧行为（空列表）一致。
func buildSupportGirlPb(list []*model.SupportGirl) []*pb.SupportGirl {
	out := make([]*pb.SupportGirl, 0, len(list))
	for _, sg := range list {
		if sg == nil || sg.ID <= 0 {
			continue
		}
		out = append(out, &pb.SupportGirl{
			Id:           proto.Int32(sg.ID),
			ShowId:       proto.Int32(sg.ShowID),
			Favorability: proto.Int32(sg.Favorability),
		})
	}
	return out
}

// HandlePlayerLoginGetInfo (MsgID: 10002)
func (h *LoginHandler) HandlePlayerLoginGetInfo(uid int32, req *pb.PlayerLoginGetInfo) (*LoginGetInfoResult, error) {
	player, ok := h.store.GetPlayer(uid)
	if !ok {
		return nil, fmt.Errorf("player not found: %d", uid)
	}

	// ---- t4：老档缺队幂等补齐（与 t29 RecomputeAllTaskProgress 同一登录收敛点）----
	// 缺编队存档仅补 1~10 队（1 队填现有所持战姬），已有编队一律不动，
	// 不重复初始角色、不碰 DIY/PVE。补齐后本次 10002 即带全量编队。
	h.store.EnsureDefaultFormations(uid)

	// ---- t29：进大厅前先收敛任务进度 ----
	//
	// 10002 是每次登录（含断线重连）都必经的入口，放在这里比放在 10000
	// 更稳妥：有些客户端路径会复用已签发的 token 直接调 10002 而不重发 10000。
	// RecomputeAllTaskProgress 内部顺序 observe → recompute → refreshDailyTaskWindows
	// 保证「离线攒的事实」先入账，再算进度，最后处理每日时间窗。
	h.store.RecomputeAllTaskProgress(uid)
	// 个人首页字段幂等归一化（CreatedAt 回填 / Birthday 0->-1 / 默认背景 / 展示战姬解锁槽位与 GUID 校验）。
	h.store.NormalizePlayerHomeProfile(uid)
	// 登录时懒结算离线自然恢复体力并持久化真实恢复锚点（PowerTime > 0）。
	settledPower, settledPowerTime, hasSettledPower := h.store.SettlePlayerPower(uid)
	if refreshed, ok2 := h.store.GetPlayer(uid); ok2 && refreshed != nil {
		player = refreshed
	}
	if !hasSettledPower {
		settledPower, settledPowerTime = player.Power, player.PowerTime
	}

	nowUnix := time.Now().Unix()
	if settledPowerTime <= 0 {
		settledPowerTime = int32(nowUnix)
	}
	// t98：同步时戳改用既有 NextSyncUpdateTimeMS 统一时钟（进程严格递增毫秒）。
	// 原 nowUnix*1000 秒截断会与 10011 的严格大于消费规则冲突（同秒内登录
	// 与推送相等致客户端静默丢弃）；同一响应内货币共用此时戳。nowUnix 保留，
	// 仅供 Power.Time 等秒级字段使用。
	nowMsStr := pb.NextSyncUpdateTimeMS()
	nowCST := config.NowCST()
	nowMidnight := time.Date(nowCST.Year(), nowCST.Month(), nowCST.Day(), 0, 0, 0, 0, config.CSTLocation()).Add(24 * time.Hour).Unix()

	// 功能开放只计算一次：PlayerInfo.Func 与 10023 FunctionPush.Id 必须同源。
	// 客户端 FunctionOpenDataManager.Init(m_PlayerInfo.func) 会先清空 m_openDic，
	// 若 Func 为空、仅靠 10023 补回，任何推送时序变化都会让功能重新变锁。
	openIDs := game.FunctionOpenIDs(player.Level, game.CompletedSectionIDs(h.store.PeekPlayerPveState(uid)))
	openIDs = game.ApplyFunctionOpenOverride(openIDs, config.FunctionOpenOverrideIDs())

	// 1. Construct PlayerInfo (Nil-Safety guaranteed)
	guides := player.Guides
	if guides == nil {
		guides = []int32{}
	}
	lv, curExp, maxExp, hasLv := h.store.PlayerLevelExpSnapshot(uid)
	if !hasLv {
		lv, curExp, maxExp = player.Level, player.CurExp, player.MaxExp
	}
	isBattle := false
	battleHost := ""
	var battlePort int32
	if _, activeOffline := h.store.HasActiveOfflineMOHForLogin(uid); activeOffline {
		host, port := pvePublicBattleEndpointForUID(uid)
		if host != "" && port > 0 {
			isBattle = true
			battleHost = host
			battlePort = port
		}
	}
	playerInfo := &pb.PlayerInfo{
		Uid:   proto.Int32(player.UID),
		UName: proto.String(player.Name),
		LevelExp: &pb.LevelExp{
			Level:  proto.Int32(lv),
			CurExp: proto.Int32(curExp),
			MaxExp: proto.Int32(maxExp),
		},
		Icon: proto.Int32(player.Icon),
		Head: proto.Int32(player.HeadFrame),
		Currency: []*pb.Currency{
			{Id: proto.Int32(1001), Num: proto.Int32(int32(player.Gold)), UpdateTime: proto.String(nowMsStr)},
			{Id: proto.Int32(1002), Num: proto.Int32(player.Diamond), UpdateTime: proto.String(nowMsStr)},
			{Id: proto.Int32(1003), Num: proto.Int32(player.VDiamond), UpdateTime: proto.String(nowMsStr)},
			{Id: proto.Int32(1009), Num: proto.Int32(settledPower), UpdateTime: proto.String(nowMsStr)},
			// t44：1018 常规任用许可（CurrencyData_Xls 隐藏货币，客户端 Init 已播种）。
			// 货币域镜像 items[1018] 余额，十连入口 GetCoin(1018)>=10 的契约来源。
			{Id: proto.Int32(pb.CoinTicket), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinTicket)), UpdateTime: proto.String(nowMsStr)},
			// t6：1023 规划训练点数（CurrencyData_Xls 隐藏货币，客户端 CoinDataManager.Init 已播种）。
			// 货币域镜像 items[1023] 余额，规划训练里程碑 ExperienceDataManager.GetExperienceRewardGet 契约来源。
			{Id: proto.Int32(pb.CoinTrainingExp), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinTrainingExp)), UpdateTime: proto.String(nowMsStr)},
			// t91：1601 深研票据（CurrencyData_Xls 货币，客户端 CoinDataManager.Init 全行播种已含 1601）。
			// 货币域镜像 Player.ResearchTicket 权威余额（t69），修复出售后重登显示 0；绝不进 playerItems。
			{Id: proto.Int32(pb.CoinResearchTicket), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinResearchTicket)), UpdateTime: proto.String(nowMsStr)},
			{Id: proto.Int32(pb.CoinWeeklyBossSample), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinWeeklyBossSample)), UpdateTime: proto.String(nowMsStr)},
			{Id: proto.Int32(pb.CoinSkipTicket), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinSkipTicket)), UpdateTime: proto.String(nowMsStr)},
			// t5：1020 特殊任用许可与 1997 AG入伍书（货币域镜像 items 余额，客户端 CoinDataManager.Init 播种）
			{Id: proto.Int32(pb.CoinSpecialTicket), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinSpecialTicket)), UpdateTime: proto.String(nowMsStr)},
			{Id: proto.Int32(pb.CoinAgRecruitBook), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinAgRecruitBook)), UpdateTime: proto.String(nowMsStr)},
			// t21：1701 舰队计划经验货币（BattlepassnewgroupData_Xls.expId=1701）。
			// 客户端 NewPassportDataManager.GetPassLv 读 CoinDataManager.GetCoin(1701)
			// 算 PAS/等级；不随登录下发则 PAS 恒 0/1000、计划升级与等级奖励全锁死。
			{Id: proto.Int32(pb.CoinPassExp), Num: proto.Int32(h.store.CurrencyBalance(uid, pb.CoinPassExp)), UpdateTime: proto.String(nowMsStr)},
		},
		IsBattle: proto.Bool(isBattle),
		Birthday: proto.Int32(player.Birthday),
		RegTime:  proto.Int32(int32(player.CreatedAt)),
		Content:  proto.String(player.Content),
		Power: &pb.Power{
			Power:      proto.Int32(settledPower),
			Time:       proto.Int32(settledPowerTime),
			UpdateTime: proto.String(nowMsStr),
			Id:         proto.Int32(1009),
			Num:        proto.Int32(settledPower),
		},
		CommanderId:        proto.Int32(player.CommanderID),
		ShowId:             append([]int32(nil), player.ShowIDs...),
		Guide:              guides,
		Func:               openIDs,
		DefaultFormation:   proto.Int32(player.DefaultFormation),
		HeadIcon:           player.HeadIcons,
		HeadIconFrame:      player.HeadIconFrames,
		RedPoint:           h.store.RedPointReadIDs(uid),
		ShowDIYGroupId:     proto.Int32(player.ShowDIYGroupID),
		NameCard:           proto.Int32(player.NameCard),
		CommanderBG:        proto.Int32(player.CommanderBG),
		OwnNameCards:       player.OwnNameCards,
		OwncommanderBGs:    player.OwnCommanderBGs,
		SkinBackGroundDIY:  proto.Int32(player.SkinBGDIY),
		PvpSeasonRank:      proto.Int32(player.PVPSeasonRank),
		EquipRemouldEnergy: proto.Int32(h.store.EquipRemouldEnergy(player.UID)),
	}
	if isBattle {
		playerInfo.Host = proto.String(battleHost)
		playerInfo.Port = proto.Int32(battlePort)
	}
	for _, cid := range pb.ExtraCurrencyIDs {
		if bal := h.store.CurrencyBalance(uid, cid); bal > 0 {
			playerInfo.Currency = append(playerInfo.Currency, &pb.Currency{
				Id:         proto.Int32(cid),
				Num:        proto.Int32(bal),
				UpdateTime: proto.String(nowMsStr),
			})
		}
	}

	// 2. Construct ArmorGirls
	//
	// 装备下发（B1）：只输出该战姬【真实穿戴】的装备实例 id。归属的唯一入口是
	// store.WornEquipIDs（含 AgID/ID 双守卫），本处不得自行拼装或二次过滤 ——
	// 4001 走同一个入口，两条路径必须同源。存档 ag.Equips 是 [0,0,0,0,0,0]
	// 占位，而客户端 AGDataManager.CheckEquipAvailable（:1450-1469）对 id=0 没有
	// nil 守卫，GetEquipById(0) 返回 nil 后取 .dataConfig 直接 LuaException。
	// 无穿戴时下发【空 repeated】（不是 nil，也不是 6 个 0）。
	//
	// TOCTOU（reviewer Q2）：容器与每只战姬的 equips 必须来自【同一份快照】。
	// 这里只取一次 playerEquips，逐战姬用纯函数 storage.WornEquipIDsFrom 推导；
	// 绝不再回 Store 重新加锁读 —— 否则并发"新增 + 穿戴"会产出 ag.equips
	// 指向容器里不存在的 id（客户端 GetEquipById 返回 nil，同样崩）。
	playerEquips := h.store.GetPlayerEquips(uid)
	if equipSnapshotHookForTest != nil {
		equipSnapshotHookForTest()
	}
	agDeps := snapshotArmorGirlBatchDeps(h.store, uid, playerEquips)
	agList := h.store.GetPlayerArmorGirls(uid)
	var pbAGs []*pb.ArmorGirlInfo
	if len(agList) > 0 {
		pbAGs = make([]*pb.ArmorGirlInfo, 0, len(agList))
	}
	for _, ag := range agList {
		if ag == nil {
			continue
		}
		// 战姬属性装配统一入口（与 4001/10011 同一口径，含 EquipsAttrs/SuitAttrs/
		// SuperCatBall/ExclusiveWeapon/HomeRoomID/FavorRemouldAttrs）。
		// 穿戴归属与实例查表均在 snapshotArmorGirlBatchDeps 内基于同一份 playerEquips
		// 一次建索引完成，保持 TOCTOU 同源且复杂度为 O(A+E)。
		if pbAG := agDeps.buildInfo(ag); pbAG != nil {
			pbAGs = append(pbAGs, pbAG)
		}
	}

	armorGirlContainer := &pb.ArmorGirlContainer{
		Size:        proto.Int32(h.store.AgBagSize(uid)), // 4007 扩容容量：与存档同源（默认 200/上限 700）
		ArmorGirls:  pbAGs,
		SupportGirl: buildSupportGirlPb(h.store.GetPlayerSupportGirls(uid)),
	}

	// 3. Construct Formations（t91 三写同源：与 1002/1004 共用 squadToPb，见 formation.go）。
	// 序列化前先幂等对齐肉鸽 71 号队支援位：避免老存档在局结束后残留 assist 导致客户端
	// UIRogueTeamInfoCtrl.lua:301 (#assist==0 or GetIsBattle()) 隐藏「出击」按钮卡死。
	h.store.ReconcileRogueSquadAssist(uid, game.RogueDefaultSquadID)
	formations := h.store.GetPlayerFormations(uid)
	var pbFormations []*pb.SquadFormation
	for _, f := range formations {
		pbFormations = append(pbFormations, squadToPb(f))
	}

	// 4. Construct DIY Groups (5 groups)
	diyGroups := h.store.GetPlayerDIYGroups(uid)
	var pbDIYGroups []*pb.DIYGroup
	for _, g := range diyGroups {
		pbDIYGroups = append(pbDIYGroups, &pb.DIYGroup{
			Id:           proto.Int32(g.ID),
			Type:         proto.Int32(g.Type),
			IsLock:       proto.Bool(g.IsLock),
			Live2D:       proto.Bool(g.Live2D),
			ArmorGirlId:  proto.Int32(g.ArmorGirlID),
			FashionId:    proto.Int32(g.FashionID),
			BackgroundId: proto.Int32(g.BackgroundID),
			CgId:         proto.Int32(g.CGID),
			X:            proto.Int32(g.X),
			Y:            proto.Int32(g.Y),
		})
	}

	// 5. 装备容器（B2）：客户端 EquipDataManager 的装备字典完全由这里建立，
	//    留空则即使 ag.equips 里的 id 合法也 GetEquipById 命中不到。
	//    填【全量】（穿戴 + 背包），转换复用 equipToPb（与 4006 同一口径）。
	// 可显示性校验（EquiplistData + ItemshowData 合一，task-13 去重）：
	// 同一件坏装备只报一条日志，且按 equipID 全局去重（重登/多战姬不会刷屏）。
	// 【只告警、不过滤】—— 发射列表保持不变。
	config.GetConfigManager().LogEquipDisplayIssues(uid, "[LOGIN]", playerEquips)

	pbEquips := make([]*pb.Equip, 0, len(playerEquips))
	for _, pe := range playerEquips {
		// 实例 id 为 0 的脏数据不得上线缆：客户端以 id 为字典键，
		// id=0 会与"未穿戴"哨兵/GetEquipById(0)=nil 的语义冲突。
		if pe == nil || pe.ID == 0 {
			continue
		}
		// Q3 的 EquiplistData 校验已并入上面的 LogEquipDisplayIssues（同一条
		// 日志里说明原因），这里只管发射，不做二次判断、不过滤。
		pbEquips = append(pbEquips, equipToPb(pe))
	}

	guideSteps := make([]*pb.GuideStep, 0, len(guides))
	for _, gid := range guides {
		guideSteps = append(guideSteps, &pb.GuideStep{
			GuideId: proto.Int32(gid),
		})
	}

	// 6. Build full PlayerLoginGetInfo_S2C (Nil-Safety guaranteed)
	homeRefreshInfo := NewHomeHandler(h.store).BuildHomeModuleRefreshInfo(player.UID, true)
	if homeRefreshInfo == nil {
		homeRefreshInfo = []*pb.ModuleRefreshInfo{}
	}

	ack := &pb.PlayerLoginGetInfo_S2C{
		ErrorCode:  proto.Int32(int32(pb.Err_Success)), // 9
		PlayerInfo: playerInfo,
		ArmorGirls: armorGirlContainer,
		// 4027 技能重置次数记录（与存档同源，登录不得补满）。
		ArmorGirlContainer:       &pb.ArmorGirlRepository{SkillRefreshTimes: h.store.GetPlayerSkillRefreshTimes(player.UID)},
		SquadFormation:           pbFormations,
		FormationMaxSize:         proto.Int32(10),
		Items:                    BuildLoginItemList(h.store, player.UID),
		Equips:                   &pb.EquipContainer{Size: proto.Int32(h.store.EquipBagSize(player.UID)), Equips: pbEquips},
		PlayerBuff:               []*pb.PlayerBuff{},
		Option:                   h.store.GetPlayerOptions(player.UID),
		RefreshTime:              proto.Int32(int32(nowMidnight)),
		Guides:                   guideSteps,
		AgFashions:               buildPlayerFashionsWithOwned(agList, player.OwnFashions, config.GetConfigManager()),
		ReturnedArmorGirlTableId: []int32{},
		TechTreeInfo:             h.store.TechTreeInfo(player.UID),
		PlayerStat: func() *pb.PlayerStat {
			h.store.BackfillPlayerStat(player.UID)
			return h.store.PlayerStat(player.UID)
		}(),
		ChapterLastSquad: &pb.ChapterLastSquad{
			MainChapter:        proto.Int32(1),
			GuildBossChapter:   proto.Int32(0),
			MaterialChapter:    []*pb.IntEntry{},
			CounterfeitChapter: []*pb.IntEntry{},
		},
		RefreshInfo: homeRefreshInfo,
		DiyGroup:    pbDIYGroups,
		// t9：AG 基线 195 组 + 按通关进度解锁的图鉴事件组（组 id == 关卡 sectionId）。
		// 客户端 DataManager.lua:808 登录处理里直接 HandbookDataManager.UpdateData(data.handbookGroup)，
		// 这是图鉴 x/y 的主通道；未通关的组一律不下发（不能凭空显示已完成）。
		HandbookGroup: buildHandbookGroupsFor(player.UID, h.store, config.GetConfigManager()),
		GuildPlayer:   NewGuildHandler(h.store).BuildProtoGuildPlayer(player.UID),
		GuildBuff:     h.store.GuildBuffsSnapshot(player.UID),
		CdnUrl: []string{
			config.PublicHTTPBaseURLForUID(uid),
		},
		CdnVersion: proto.Int32(167965),
		// 10002 field 32：玩家自定义技能方案名（1008 落库的 playerAutoSkillNames）。
		// 修复前恒发空列表，导致客户端重登后自定义方案名全部重置；
		// 与 1008 写入、1006 回读同源，见 handler/login_autoskill_snapshot.go。
		AgAutoSkillIndexNames: buildAgAutoSkillIndexNames(h.store, uid),
		Question:              []*pb.Question{},
		Day:                   proto.Int32(1),
		Payamount:             proto.Int32(0),
		RtaOpen:               proto.Bool(true),
	}

	// 10023 FunctionPush 复用同一份 openIDs（已在上方计算，禁止二次计算）。
	// 10118 RequestUrlPush 下发离线代理开关（默认开启，可通过 AGF_OFFLINE_MOH_ENABLED=0 关闭）。
	return &LoginGetInfoResult{
		MainACK:           ack,
		RedPointPush:      &pb.RedPoint_S2C_Push{FunctionType: []int32{}},
		FunctionPush:      &pb.Function_S2C_Push{Id: openIDs},
		ModuleRefreshPush: &pb.ModuleRefreshPush{RefreshInfo: homeRefreshInfo},
		RequestUrlPushRaw: pb.MarshalRequestUrlPush(nil, "", IsOfflineMOHEnabled(), 1),
	}, nil
}

// IsOfflineMOHEnabled 报告服务端是否启用「离线代理作战（3011）」后台托管。
// 默认开启；当显式配置环境变量 AGF_OFFLINE_MOH_ENABLED=0/false 时关闭。
func IsOfflineMOHEnabled() bool {
	raw := strings.TrimSpace(os.Getenv("AGF_OFFLINE_MOH_ENABLED"))
	if raw == "" {
		return true
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return true
	}
	return v
}
