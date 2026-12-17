package handler

// 公会域处理器（t5）：M17 公会（17001-17042）/ M18 公会Boss（20000-20007）/
// M22 公会战（230000-230099），外加同族推广（19003-19006）与客户端配置 18001。
//
// 入口只有一个：HandleGuild(uid, cmd, body)。t10 在 tcp_server.go 的巨型 switch
// 里只需一行 case 调用本入口（本文件不改路由，避免与 t10 串行冲突）。
//
// 语义取向（与 AGENTS.md 第六章一致）：
//   - 公会全部状态在 storage.GuildTx 写锁内读改写，进程内串行 = 官方「公会单点
//     权威」；局域网多端同时操作同一公会时按到达序应用，不做乐观锁（多人兼容语义）。
//   - 未确证的细节一律取「最小可运行兼容值」并就地 MIN-COMPAT 标注；没有任何
//     「空成功包」：每个 S2C 都按客户端 pb.lua 的 required 字段整包构造
//     （字段号见 pb/guild_manual.go 与 client_dump/lua/3rd/pblua/Guild*_pb.lua）。
//   - 奖励道具不伪造：官方 GuildSign_Xls / GuildTask_Xls 未载入时 reward 列表按空
//     返回，但状态机（已签/已领/进度）照实推进，客户端不会出现「点了没反应」。
//   - 未在官方客户端实测：本文件只保证协议承载 + 状态闭环，禁止对外宣称实机通过。

import (
	"sort"
	"time"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// guildLevelDefaults 返回某等级的公会升级经验与人数上限（GuildlevelData 真源）。
// 配表未载入时回退到修复前的最小兼容曲线，只在缺表时生效。
func guildLevelDefaults(level int32) (exp int64, maxNum int32) {
	if cfg := config.GetConfigManager(); cfg != nil {
		if row, ok := cfg.GuildLevelRow(level); ok {
			return row.Exp, row.Member
		}
	}
	return guildUpLevelExpBase * int64(level), guildDefaultMaxNum + guildMaxNumPerLevel*(level-1)
}

// guildCreateCosts 返回建会消耗（GuildconfigData 2001 → ItemcostData，1001×100000）。
func guildCreateCosts() []config.GuildCostEntry {
	if cfg := config.GetConfigManager(); cfg != nil {
		return cfg.GuildCreateCosts()
	}
	return []config.GuildCostEntry{{ItemID: 1001, CostNum: 100000}}
}

// guildKickCdSeconds 返回踢人冷却秒数（GuildconfigData 2009.data1=86400）。
func guildKickCdSeconds() int64 {
	if cfg := config.GetConfigManager(); cfg != nil {
		return cfg.GuildKickCdSeconds()
	}
	return 86400
}

// guildJoinReviewAllowed 报告 joinReview 是否在 GuildconfigData 2008.data2 白名单内
// （0=Free, 1=NeedAudit, 2=Forbid，见 CONST.EnumAuditMethod）。
func guildJoinReviewAllowed(review int32) bool {
	return review == 0 || review == 1 || review == 2
}

// guildJoinLevelAllowed 报告 joinLevel 是否在 GuildconfigData 2007.data2 白名单内。
// 配表未载入时加载器已回退到原版白名单（{0,10,20,30,40,50,60}）。
func guildJoinLevelAllowed(level int32) bool {
	if cfg := config.GetConfigManager(); cfg != nil {
		return cfg.GuildJoinLevelAllowed(level)
	}
	for _, v := range []int32{0, 10, 20, 30, 40, 50, 60} {
		if v == level {
			return true
		}
	}
	return false
}

// 公会域错误码（ErrorEnum，见 server/pb/ErrorDefine.pb.go:196-262）。
const (
	errOK                     = int32(pb.Err_Success) // 9
	errIllegalGuildName       = int32(pb.ErrorEnum_ErrorEnum_IllegalGuildName)
	errExistGuildName         = int32(pb.ErrorEnum_ErrorEnum_ExistGuildName)
	errNotFindGuild           = int32(pb.ErrorEnum_ErrorEnum_NotFindGuild)
	errPresidentNotAllowQuit  = int32(pb.ErrorEnum_ErrorEnum_PresidentNotAllowQuit)
	errInsufficientAuthority  = int32(pb.ErrorEnum_ErrorEnum_InsufficientAuthority)
	errOperationNotAllow      = int32(pb.ErrorEnum_ErrorEnum_OperationNotAllow)
	errAlreadyFull            = int32(pb.ErrorEnum_ErrorEnum_AlreadyFull)
	errAlreadySign            = int32(pb.ErrorEnum_ErrorEnum_AlreadySign)
	errGuildSupportTooLarge   = int32(pb.ErrorEnum_ErrorEnum_GuildSupportTooLarge)
	errGuildSupportRepeat     = int32(pb.ErrorEnum_ErrorEnum_GuildSupportRepeat)
	errGuildBuildRepeat       = int32(pb.ErrorEnum_ErrorEnum_GuildBuildRepeat)
	errNoGold                 = int32(pb.ErrorEnum_ErrorEnum_NoGold)
	errLackMaterial           = int32(pb.ErrorEnum_ErrorEnum_ArmorGirlLackOfMaterial)
	errNotFindGuildTask       = int32(pb.ErrorEnum_ErrorEnum_NotFindGuildTask)
	errNotAchievedGuildTask   = int32(pb.ErrorEnum_ErrorEnum_NotAchievedGuildTask)
	errGuildTaskReceived      = int32(pb.ErrorEnum_ErrorEnum_GuildTaskReceived)
	errGuildSupportInitRepeat = int32(pb.ErrorEnum_ErrorEnum_GuildSupportInitRepeat)
	errJoinedOtherGuild       = int32(pb.ErrorEnum_ErrorEnum_JoinedOtherGuild)
	errIntroductionTooLong    = int32(pb.ErrorEnum_ErrorEnum_IntroductionTooLong)
	errGuildInsufficientLevel = int32(pb.ErrorEnum_ErrorEnum_GuildInsufficientLevel)
	errApplied                = int32(pb.ErrorEnum_ErrorEnum_Applied)
	errBadgeNotUnlock         = int32(pb.ErrorEnum_ErrorEnum_GUILD_BADGE_NOT_UNLOCK)
	errBorderNotUnlock        = int32(pb.ErrorEnum_ErrorEnum_GUILD_BORDER_NOT_UNLOCK)
	errNotInGuild             = int32(pb.ErrorEnum_ErrorEnum_NotInGuild)
	errNotFindBoss
	errBossNotActive          = int32(pb.ErrorEnum_ErrorEnum_GuildBossNotActive)
	errGvgNotFindFaction      = int32(pb.ErrorEnum_ErrorEnum_GuildGvgNotFindFaction)
	errGvgChangeFactionStatus = int32(pb.ErrorEnum_ErrorEnum_GuildGvgChangeFactionNotWarmUpStatus)
	errGvgPosBreak            = int32(pb.ErrorEnum_ErrorEnum_GuildGvgPosBreak)
	errGvgInit                = int32(pb.ErrorEnum_ErrorEnum_GuildGvgInit)
	// t6：踢人冷却（KickCdTime24h=15010）。
	errKickCdTime24h = int32(pb.ErrorEnum_ErrorEnum_KickCdTime24h)
)

// MIN-COMPAT：官方 guild 配表（公会等级/人数上限/建筑/Boss 关卡/GVG 赛季）在
// server/config 中不存在（t1 矩阵已确认），以下为最小可运行兼容常量。
const (
	// t76：以下五个常量按官方配表校正（原本是 t1 阶段的临时占位值）。
	//
	// 每个都有明确的配表/客户端原文依据，不是估计值：
	//   guildMaxNameLen   = 8   ← GuildconfigData_Xls id=2013 data1=8；
	//                             客户端 UIGuildCreateCtrl.lua:345
	//                             `Utility.CountTextLength(_text) <= 8`
	//   guildMaxIntroLen  = 40  ← GuildconfigData_Xls id=2010 data1=40；
	//                             客户端 UIGuildCreateCtrl.lua:215/365
	//   guildDefaultMaxNum= 15  ← GuildlevelData_Xls id=1 member=15（1 级公会人数上限）
	//   guildUpLevelExpBase=1200← GuildlevelData_Xls id=1 exp=1200（1 级升 2 级经验）
	//
	// 旧值（12/200/20/1000）会让服务端比客户端宽松：超长名称/简介客户端直接拦，
	// 但服务端仍接受；人数上限与升级经验偏差会让升级曲线与原版不一致。
	guildMaxNameLen     = 8
	guildMaxBulletinLen = 100
	guildMaxIntroLen    = 40
	// 以下三项只在 GuildlevelData 未载入时作为兜底（t6 起真值一律读表）：
	//   guildDefaultMaxNum  = GuildlevelData id=1 member=15；
	//   guildMaxNumPerLevel = 旧式 15+2*(Level-1) 的斜率（兜底用，真值见 GuildlevelData.member）；
	//   guildUpLevelExpBase = GuildlevelData id=1 exp=1200。
	guildDefaultMaxNum  = 15
	guildMaxNumPerLevel = 2
	guildUpLevelExpBase = 1200
	// guildCreateMinLevel 对齐 FunctionopenData_Xls[2].conditionParam = 30（同盟功能 30 级解锁）。
	guildCreateMinLevel  = 30
	guildPageSize        = 6 // 随机/搜索列表分页大小（客户端一页 6 格）
	guildTaskCount       = 5 // 每日公会任务占位条数
	guildTaskScheduleMax = 5 // 单任务进度上限
)

// GuildPush 是一条待下发的公会域推送（t10 用同一连接下发即可）。
type GuildPush struct {
	Cmd  pb.CmdEnum
	Body []byte
}

// GuildHandler 是公会域处理器。
type GuildHandler struct {
	store *storage.Store
	chat  *ChatHandler
}

// NewGuildHandler 构造公会域处理器。
func NewGuildHandler(s *storage.Store) *GuildHandler {
	return &GuildHandler{store: s, chat: NewChatHandler()}
}

// guildWirePair 是「一条 GUILDINFO 线格式骨架 + 其成员 GUILDPLAYER 骨架」。
//
// 为什么拆两步：CHATINFO 需要 live 档案（storage.FindFriendCandidate 自己加锁），
// 而公会数据必须在 GuildTx/GuildRead 锁内取；Go 的 RWMutex 不可重入（写者排队时
// 递归 RLock 会死锁），所以锁内只填纯标量，锁外再补 CHATINFO。
type guildWirePair struct {
	info    *pb.GuildInfoWire
	players []*pb.GuildPlayerWire
}

// ---- 时间辅助 ----

var guildNowFunc = time.Now

// SetGuildNowFuncForTest 允许单测注入公会时钟，返回恢复函数。
func SetGuildNowFuncForTest(fn func() time.Time) func() {
	prev := guildNowFunc
	if fn != nil {
		guildNowFunc = fn
	} else {
		guildNowFunc = time.Now
	}
	return func() { guildNowFunc = prev }
}

func guildNow() int64 {
	if guildNowFunc != nil {
		return guildNowFunc().Unix()
	}
	return time.Now().Unix()
}

// guildDayKey 返回按北京时间 05:00（COMMON_REFRESH_HOUR=5）日切的业务日键 yyyymmdd。
func guildDayKey(t int64) int32 {
	tm := config.UnixCST(t).Add(-5 * time.Hour)
	return int32(tm.Year()*10000 + int(tm.Month())*100 + tm.Day())
}

// guildDayStart 返回北京时间当天 05:00 的 Unix 秒（对齐 Utility.lua:335 COMMON_REFRESH_HOUR=5 与 Help_content_101203 desc2）。
func guildDayStart(t int64) int64 {
	tm := config.UnixCST(t).Add(-5 * time.Hour)
	return time.Date(tm.Year(), tm.Month(), tm.Day(), 5, 0, 0, 0, config.CSTLocation()).Unix()
}

// ---- 线格式骨架 ----

// newGuildMember 构造带今日刷新基准时间戳的新成员记录。
func newGuildMember(uid, permissionLevel int32, now, day int64) *model.GuildMember {
	return &model.GuildMember{
		UID:              uid,
		PermissionLevel:  permissionLevel,
		CbRefreshTime:    day,
		BuildRefreshTime: int32(day),
		MaxSupportNum:    guildSupportMaxNum,
		JoinTime:         now,
	}
}

// memberToWire 把成员记录转成 GUILDPLAYER 骨架（不含 CHATINFO）。
func memberToWire(m *model.GuildMember) *pb.GuildPlayerWire {
	if m == nil {
		return nil
	}
	return &pb.GuildPlayerWire{
		UID:              m.UID,
		GuildID:          m.GuildID,
		PermissionLevel:  m.PermissionLevel,
		CdTime:           m.CdTime,
		Exp:              m.Exp,
		StatusGuild:      m.StatusGuild,
		CbVal:            m.CbVal,
		TotalCbVal:       m.TotalCbVal,
		CbRefreshTime:    m.CbRefreshTime,
		BuildIDs:         append([]int32(nil), m.BuildIDs...),
		BuildRefreshTime: m.BuildRefreshTime,
		NowSupportNum:    m.NowSupportNum,
		MaxSupportNum:    m.MaxSupportNum,
		TodaySupportInit: m.TodaySupportInit,
	}
}

// collectGuildWires 在锁内把公会记录转成线格式骨架（不含 CHATINFO）。
// withMembers=false 时不附 userInfos（随机列表/搜索结果只需摘要）。
func collectGuildWires(list []*model.GuildRecord, withMembers bool) []guildWirePair {
	out := make([]guildWirePair, 0, len(list))
	for _, g := range list {
		if g == nil {
			continue
		}
		uids := make([]int32, 0, len(g.Members))
		for uid := range g.Members {
			uids = append(uids, uid)
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		players := make([]*pb.GuildPlayerWire, 0, len(uids))
		var president *pb.GuildPlayerWire
		for _, uid := range uids {
			pw := memberToWire(g.Members[uid])
			if pw == nil {
				continue
			}
			players = append(players, pw)
			if uid == g.PresidentUID {
				president = pw
			}
		}
		if president == nil && len(players) > 0 {
			president = players[0]
		}
		if president == nil {
			// GUILDINFO.president 是 required：公会记录异常（无成员）时给空成员占位，
			// 避免整条消息因缺 required 字段被客户端丢弃。
			president = &pb.GuildPlayerWire{UID: g.PresidentUID, GuildID: g.ID, PermissionLevel: 1}
			players = append(players, president)
		}
		w := &pb.GuildInfoWire{
			ID:               g.ID,
			Name:             g.Name,
			Badge:            g.Badge,
			Border:           g.Border,
			NowNum:           int32(len(players)),
			MaxNum:           g.MaxNum,
			Level:            g.Level,
			Exp:              g.Exp,
			Bulletin:         g.Bulletin,
			Introduction:     g.Introduction,
			JoinLevel:        g.JoinLevel,
			JoinReview:       g.JoinReview,
			President:        president,
			SignRefreshTime:  g.SignRefreshTime,
			YesterdaySignNum: g.YesterdaySignNum,
			SignNum:          g.SignNum,
			CbVal:            g.CbVal,
			TotalCbVal:       g.TotalCbVal,
			CbRefreshTime:    g.CbRefreshTime,
			UpLevelExp:       g.UpLevelExp,
		}
		if withMembers {
			w.UserInfos = players
		}
		out = append(out, guildWirePair{info: w, players: players})
	}
	return out
}

// fillChats 在锁外补齐 CHATINFO（每个玩家一条档案快照）。
func (h *GuildHandler) fillChats(pairs []guildWirePair) {
	for _, p := range pairs {
		if p.info == nil {
			continue
		}
		h.fillPlayerChats(p.info.Name, p.players)
	}
}

// fillPlayerChats 给一组 GUILDPLAYER 骨架补 CHATINFO（guildName 为空则不写公会名）。
func (h *GuildHandler) fillPlayerChats(guildName string, players []*pb.GuildPlayerWire) {
	for _, pw := range players {
		if pw == nil {
			continue
		}
		pw.ChatInfo = h.chatInfo(pw.UID, guildName)
	}
}

// chatInfo 构造某 uid 的 CHATINFO 线载荷（档案来自好友域快照，缺档时用兜底名）。
func (h *GuildHandler) chatInfo(uid int32, guildName string) []byte {
	d := ChatInfoData{ID: uid, Name: "指挥官"}
	if e, ok := h.store.FindFriendCandidate("", uid); ok {
		d = ChatInfoData{
			ID:            uid,
			Icon:          e.Icon,
			Level:         e.Level,
			Name:          e.Name,
			LastLoginTime: e.LastLoginTime,
			Star1:         e.Star1,
			Star2:         e.Star2,
			Star3:         e.Star3,
			Star4:         e.Star4,
			Star5:         e.Star5,
			Combat:        e.Combat,
			Birthday:      e.Birthday,
			CreateTime:    e.CreateTime,
			Head:          e.Head,
			NameCard:      e.NameCard,
			CommanderBG:   e.CommanderBG,
			PVPSeasonRank: e.PVPSeasonRank,
		}
		if d.Name == "" {
			d.Name = "指挥官"
		}
	}
	d.GuildName = guildName
	return h.chat.EncodeChatInfo(d)
}

// ---- 通用响应构造 ----

// errRsp 构造只含 errorCode 的失败响应（所有 S2C 的 1 号字段都是 required errorCode）。
func errRsp(code int32) []byte {
	b := pb.NewWireBuf(8)
	b.Varint(1, int64(code))
	return b.Bytes()
}

// ---- 每日/惰性状态维护 ----

// ensureGuildDaily 做公会级每日重置（签到人数/建设值）。
func ensureGuildDaily(g *model.GuildRecord, now int64) {
	day := guildDayStart(now)
	if g.SignRefreshTime < day {
		g.YesterdaySignNum = g.SignNum
		g.SignNum = 0
		g.SignRefreshTime = day
	}
	if g.CbRefreshTime < day {
		g.CbVal = 0
		g.CbRefreshTime = day
	}
	for _, m := range g.Members {
		if m.CbRefreshTime < day {
			m.CbVal = 0
			m.CbRefreshTime = day
			m.NowSupportNum = 0
			m.TodaySupportInit = 0
		}
		// 建筑列表每日刷新（GUILDPLAYER.buildRefreshTime 是 int32 秒）。
		if int64(m.BuildRefreshTime) < day {
			m.BuildIDs = nil
			m.BuildRefreshTime = int32(day)
		}
	}
	for reqUID, st := range g.Supports {
		if st == nil || (st.RefreshTime > 0 && st.RefreshTime < day) {
			delete(g.Supports, reqUID)
		}
	}
}

// ensureGuildTasks 按 GuildtaskData_Xls (1001..1005, fresh=7 周刷新) 惰性初始化公会任务，
// 并幂等迁移旧占位 taskId=1..5。
func ensureGuildTasks(g *model.GuildRecord, now int64) {
	if g.Tasks == nil {
		g.Tasks = map[int32]*model.GuildTaskState{}
	}
	day := guildDayStart(now)
	bizTime := config.UnixCST(now).Add(-5 * time.Hour)
	weekStart := day - int64((bizTime.Weekday()+6)%7)*86400
	rows := config.AllGuildTasks()
	if len(rows) > 0 {
		// 若存在旧占位 1..5 且没有真实 1001，迁回真实配表任务。
		_, hasReal := g.Tasks[rows[0].ID]
		needRefresh := len(g.Tasks) == 0 || g.TaskRefreshTime < weekStart || !hasReal
		if !needRefresh {
			return
		}
		g.Tasks = make(map[int32]*model.GuildTaskState, len(rows))
		for _, r := range rows {
			maxSch := int32(guildTaskScheduleMax)
			if len(r.Parameter) > 0 {
				if v := r.Parameter[len(r.Parameter)-1]; v > 0 {
					maxSch = v
				}
			}
			g.Tasks[r.ID] = &model.GuildTaskState{
				TaskID:      r.ID,
				State:       0,
				CurSchedule: 0,
				MaxSchedule: maxSch,
				RefreshTime: weekStart,
			}
		}
		g.TaskRefreshTime = weekStart
		return
	}
	if g.TaskRefreshTime >= day && len(g.Tasks) >= guildTaskCount {
		return
	}
	g.Tasks = map[int32]*model.GuildTaskState{}
	for i := int32(1); i <= guildTaskCount; i++ {
		g.Tasks[i] = &model.GuildTaskState{
			TaskID:      i,
			State:       0,
			CurSchedule: 0,
			MaxSchedule: guildTaskScheduleMax,
			RefreshTime: day,
		}
	}
	g.TaskRefreshTime = day
}

// taskStateForMember 返回任务对指定成员 uid 的状态：
// 0=未达标 1=已完成可领取 2=本成员已领取（老存档 ClaimedBy==nil 且 State==2 兼容视为已领）。
func taskStateForMember(t *model.GuildTaskState, uid int32) int32 {
	if t == nil {
		return 0
	}
	if uid > 0 && t.ClaimedBy != nil && t.ClaimedBy[uid] {
		return 2
	}
	if len(t.ClaimedBy) == 0 && t.State == 2 {
		return 2
	}
	if t.State >= 1 || (t.MaxSchedule > 0 && t.CurSchedule >= t.MaxSchedule) {
		return 1
	}
	return 0
}

// taskStateToWire 把单条公会任务状态转为 GUILDTASKINFO 线格式载体（17028 推送用）。
func taskStateToWire(t *model.GuildTaskState) *pb.GuildTaskInfoWire {
	return taskStateToWireForMember(t, 0)
}

// taskStateToWireForMember 按成员视角把单条公会任务状态转为 GUILDTASKINFO 线格式载体（17034/17029 共用）。
func taskStateToWireForMember(t *model.GuildTaskState, uid int32) *pb.GuildTaskInfoWire {
	if t == nil {
		return nil
	}
	return &pb.GuildTaskInfoWire{
		TaskID:      t.TaskID,
		State:       taskStateForMember(t, uid),
		CurSchedule: t.CurSchedule,
		MaxSchedule: t.MaxSchedule,
		RefreshTime: t.RefreshTime,
	}
}

// taskWiresForMember 按成员视角把公会任务转成线格式（按 taskId 升序）。
func taskWiresForMember(g *model.GuildRecord, uid int32) []*pb.GuildTaskInfoWire {
	if g == nil || len(g.Tasks) == 0 {
		return nil
	}
	ids := make([]int32, 0, len(g.Tasks))
	for id := range g.Tasks {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	out := make([]*pb.GuildTaskInfoWire, 0, len(ids))
	for _, id := range ids {
		if tw := taskStateToWireForMember(g.Tasks[id], uid); tw != nil {
			out = append(out, tw)
		}
	}
	return out
}

// supportStateForViewer 按客户端 UIGuildBuildCtrl.lua 口径计算指定观察者的状态位：
//   - 3: 自己的支援请求
//   - 1: 请求已满（完成）
//   - 2: 本观察者今日已支援过该请求
//   - 0: 可支援
func supportStateForViewer(reqUID int32, st *model.GuildSupportState, viewerUID int32) int32 {
	if st == nil {
		return 0
	}
	if viewerUID > 0 && reqUID == viewerUID {
		return 3
	}
	if st.SupportMaxNum > 0 && st.SupportNum >= st.SupportMaxNum {
		return 1
	}
	if viewerUID > 0 && st.Supporters != nil && st.Supporters[viewerUID] {
		return 2
	}
	return 0
}

// supportWires 把全公会助战状态按观察者 viewerUID 视角转成线格式（按 uid 升序；每名成员一条）。
func supportWires(g *model.GuildRecord, viewerUID int32) []*pb.GuildSupportInfoWire {
	if g == nil || len(g.Supports) == 0 {
		return nil
	}
	uids := make([]int32, 0, len(g.Supports))
	for uid := range g.Supports {
		uids = append(uids, uid)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	out := make([]*pb.GuildSupportInfoWire, 0, len(uids))
	for _, reqUID := range uids {
		st := g.Supports[reqUID]
		if st == nil {
			continue
		}
		var pw *pb.GuildPlayerWire
		if m, ok := g.Members[reqUID]; ok {
			pw = memberToWire(m)
		} else {
			pw = &pb.GuildPlayerWire{UID: reqUID, GuildID: g.ID}
		}
		out = append(out, &pb.GuildSupportInfoWire{
			ID:               reqUID,
			GuildID:          g.ID,
			GuildPlayer:      pw,
			SupportExclID:    st.ExclID,
			SingleSupportNum: st.SingleSupportNum,
			SupportNum:       st.SupportNum,
			SupportMaxNum:    st.SupportMaxNum,
			State:            supportStateForViewer(reqUID, st, viewerUID),
			ReceivedNum:      st.ReceivedNum,
		})
	}
	return out
}

// ---- 多人兼容 / 公会公共动作 ----

// removeApplies 把 uid 从所有公会的申请列表里摘掉（入会/建会后清理）。
func removeApplies(w *storage.GuildWorld, uid int32) {
	for _, g := range w.Guilds {
		if g == nil || g.Applies == nil {
			continue
		}
		delete(g.Applies, uid)
	}
}

// randomGuilds 挑选可加入公会（未满员、非自己所在），按 id 升序后按 page 分页。
func randomGuilds(w *storage.GuildWorld, page int32, excludeGuildID int32) []*model.GuildRecord {
	cands := make([]*model.GuildRecord, 0, len(w.Guilds))
	for _, g := range w.Guilds {
		if g == nil || g.ID == excludeGuildID {
			continue
		}
		if g.MemberCount() >= g.MaxNum && g.MaxNum > 0 {
			continue
		}
		cands = append(cands, g)
	}
	sort.Slice(cands, func(i, j int) bool { return cands[i].ID < cands[j].ID })
	if page < 1 {
		page = 1
	}
	start := int(page-1) * guildPageSize
	if start >= len(cands) {
		return nil
	}
	end := start + guildPageSize
	if end > len(cands) {
		end = len(cands)
	}
	return cands[start:end]
}
