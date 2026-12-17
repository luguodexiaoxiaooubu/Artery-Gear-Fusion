package handler

import (
	"log"
	"slices"

	"google.golang.org/protobuf/proto"

	"server/model"
	"server/pb"
	"server/storage"
)

const defaultNoGuildMaxSupportNum int32 = 3

// GuildPlayerSnapshot captures the authoritative GuildPlayer state of one player
// for before/after delta detection across HTTP and TCP handlers.
type GuildPlayerSnapshot struct {
	UID              int32
	GuildID          int32
	PermissionLevel  int32
	CdTime           int64
	Exp              int64
	StatusGuild      int32
	CbVal            int64
	TotalCbVal       int64
	CbRefreshTime    int64
	BuildIDs         []int32
	BuildRefreshTime int32
	NowSupportNum    int32
	MaxSupportNum    int32
	TodaySupportInit int32
	GuildName        string
}

// Equal reports whether two GuildPlayerSnapshot values represent identical wire state.
func (a GuildPlayerSnapshot) Equal(b GuildPlayerSnapshot) bool {
	return a.UID == b.UID &&
		a.GuildID == b.GuildID &&
		a.PermissionLevel == b.PermissionLevel &&
		a.CdTime == b.CdTime &&
		a.Exp == b.Exp &&
		a.StatusGuild == b.StatusGuild &&
		a.CbVal == b.CbVal &&
		a.TotalCbVal == b.TotalCbVal &&
		a.CbRefreshTime == b.CbRefreshTime &&
		slices.Equal(a.BuildIDs, b.BuildIDs) &&
		a.BuildRefreshTime == b.BuildRefreshTime &&
		a.NowSupportNum == b.NowSupportNum &&
		a.MaxSupportNum == b.MaxSupportNum &&
		a.TodaySupportInit == b.TodaySupportInit &&
		a.GuildName == b.GuildName
}

// SnapshotGuildPlayer reads the current authoritative GuildPlayer snapshot for uid.
func (h *GuildHandler) SnapshotGuildPlayer(uid int32) GuildPlayerSnapshot {
	snap := GuildPlayerSnapshot{
		UID:           uid,
		MaxSupportNum: defaultNoGuildMaxSupportNum,
	}
	if h == nil || h.store == nil || uid <= 0 {
		return snap
	}
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.GuildOf(uid)
		if g == nil {
			snap.CdTime = w.JoinCdUntil(uid)
			return
		}
		m := g.Members[uid]
		if m == nil {
			snap.CdTime = w.JoinCdUntil(uid)
			return
		}
		snap.GuildID = g.ID
		snap.GuildName = g.Name
		snap.PermissionLevel = m.PermissionLevel
		snap.CdTime = m.CdTime
		snap.Exp = m.Exp
		snap.StatusGuild = m.StatusGuild
		snap.CbVal = m.CbVal
		snap.TotalCbVal = m.TotalCbVal
		snap.CbRefreshTime = m.CbRefreshTime
		snap.BuildIDs = append([]int32(nil), m.BuildIDs...)
		snap.BuildRefreshTime = m.BuildRefreshTime
		snap.NowSupportNum = m.NowSupportNum
		snap.MaxSupportNum = m.MaxSupportNum
		snap.TodaySupportInit = m.TodaySupportInit
	})
	return snap
}

// GuildNameOf returns the current guild name of uid, or "" if outside any guild.
func (h *GuildHandler) GuildNameOf(uid int32) string {
	if h == nil || h.store == nil || uid <= 0 {
		return ""
	}
	var name string
	h.store.GuildRead(func(w *storage.GuildWorld) {
		if g := w.GuildOf(uid); g != nil {
			name = g.Name
		}
	})
	return name
}

// WireFromGuildPlayerSnapshot builds a complete GuildPlayerWire (with ChatInfo).
func (h *GuildHandler) WireFromGuildPlayerSnapshot(snap GuildPlayerSnapshot) *pb.GuildPlayerWire {
	pw := &pb.GuildPlayerWire{
		UID:              snap.UID,
		GuildID:          snap.GuildID,
		PermissionLevel:  snap.PermissionLevel,
		CdTime:           snap.CdTime,
		Exp:              snap.Exp,
		StatusGuild:      snap.StatusGuild,
		CbVal:            snap.CbVal,
		TotalCbVal:       snap.TotalCbVal,
		CbRefreshTime:    snap.CbRefreshTime,
		BuildIDs:         append([]int32(nil), snap.BuildIDs...),
		BuildRefreshTime: snap.BuildRefreshTime,
		NowSupportNum:    snap.NowSupportNum,
		MaxSupportNum:    snap.MaxSupportNum,
		TodaySupportInit: snap.TodaySupportInit,
	}
	h.fillPlayerChats(snap.GuildName, []*pb.GuildPlayerWire{pw})
	return pw
}

// MarshalGuildPlayerChangeInfoFromSnapshot encodes the PlayerChangeInfo_S2C.GuildPlayer
// (tag 20) segment from an already captured snapshot.
func (h *GuildHandler) MarshalGuildPlayerChangeInfoFromSnapshot(snap GuildPlayerSnapshot) []byte {
	pw := h.WireFromGuildPlayerSnapshot(snap)
	return pb.NewWireBuf(128).Msg(20, pb.MarshalGuildPlayer(pw)).Bytes()
}

// MarshalGuildPlayerChangeInfo encodes a standalone 10011 PlayerChangeInfo payload
// carrying the latest authoritative GuildPlayer (including GuildId=0 when outside a guild).
func (h *GuildHandler) MarshalGuildPlayerChangeInfo(uid int32) []byte {
	return h.MarshalGuildPlayerChangeInfoFromSnapshot(h.SnapshotGuildPlayer(uid))
}

// BuildProtoGuildPlayer returns a full proto *pb.GuildPlayer backed by the same
// authoritative snapshot as 10011 PlayerChangeInfo.GuildPlayer (for 10002 login).
func (h *GuildHandler) BuildProtoGuildPlayer(uid int32) *pb.GuildPlayer {
	pw := h.WireFromGuildPlayerSnapshot(h.SnapshotGuildPlayer(uid))
	raw := pb.MarshalGuildPlayer(pw)
	out := &pb.GuildPlayer{}
	if err := proto.Unmarshal(raw, out); err != nil {
		return &pb.GuildPlayer{
			Uid:              proto.Int32(pw.UID),
			GuildId:          proto.Int32(pw.GuildID),
			PermissionLevel:  proto.Int32(pw.PermissionLevel),
			CdTime:           proto.Int64(pw.CdTime),
			Exp:              proto.Int64(pw.Exp),
			StatusGuild:      proto.Int32(pw.StatusGuild),
			CbVal:            proto.Int64(pw.CbVal),
			TotalCbVal:       proto.Int64(pw.TotalCbVal),
			CbRefreshTime:    proto.Int64(pw.CbRefreshTime),
			BuildIds:         []int32{},
			BuildRefreshTime: proto.Int32(pw.BuildRefreshTime),
			NowSupportNum:    proto.Int32(pw.NowSupportNum),
			MaxSupportNum:    proto.Int32(pw.MaxSupportNum),
			TodaySupportInit: proto.Int32(pw.TodaySupportInit),
		}
	}
	if out.BuildIds == nil {
		out.BuildIds = []int32{}
	}
	return out
}

// BuildGuildPush 构造 17000 CmdEnum_GuildPush（wire 格式为 Guild_pb.GetGuildInfo_S2C，
// 见 client_dump/protos/Guild.proto:99-107；客户端 DataManager.OnGuildPushCallBack 消费）：
//   - 在盟：errorCode=9、guildInfo（含完整 userInfos）、guildId=g.ID、signReward=(0/1)
//   - 无盟：errorCode=9、randomGuildInfo、guildId=0
func (h *GuildHandler) BuildGuildPush(uid int32) GuildPush {
	return h.buildGuildPushWithSign(uid, -1, nil, nil)
}

func (h *GuildHandler) buildGuildPushWithSign(uid int32, signRewardOverride int32, completionRewards, everydayRewards [][]byte) GuildPush {
	if h == nil || h.store == nil || uid <= 0 {
		return GuildPush{}
	}
	var pairs []guildWirePair
	var random []guildWirePair
	var guildID int32
	var signedToday bool
	now := guildNow()
	dayKey := guildDayKey(now)
	h.store.GuildRead(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			random = collectGuildWires(randomGuilds(gw, 1, 0), false)
			return
		}
		guildID = g.ID
		if m := g.Members[uid]; m != nil {
			signedToday = m.SignDay == dayKey
		}
		pairs = collectGuildWires([]*model.GuildRecord{g}, true)
	})
	h.fillChats(pairs)
	h.fillChats(random)

	b := pb.NewWireBuf(1024)
	b.Varint(1, int64(errOK))
	if guildID > 0 && len(pairs) > 0 {
		b.Msg(2, pb.MarshalGuildInfo(pairs[0].info))
	}
	for _, p := range random {
		if p.info != nil {
			b.Msg(3, pb.MarshalGuildInfo(p.info))
		}
	}
	b.Varint(4, int64(guildID))
	if guildID > 0 {
		var signState int32
		if signRewardOverride >= 0 {
			signState = signRewardOverride
		} else if signedToday {
			signState = 1
		}
		b.Varint(5, int64(signState))
		for _, raw := range completionRewards {
			if len(raw) > 0 {
				b.Msg(6, raw)
			}
		}
		for _, raw := range everydayRewards {
			if len(raw) > 0 {
				b.Msg(7, raw)
			}
		}
	}
	return GuildPush{
		Cmd:  pb.CmdEnum_CmdEnum_GuildPush,
		Body: b.Bytes(),
	}
}

// BuildLoginPushes 返回登录后公会域需要补的推送（17000 GuildPush + 17035 GuildRedPointPush）。
// 10002 主回包已由 BuildProtoGuildPlayer 提供 GuildPlayer 权威值，客户端注册回调为 17000/17035
// （17027 GuildPlayerPush 在客户端无任何注册回调）。
func buildGuildRedPointPushBytes(m *model.GuildMember, g *model.GuildRecord) []byte {
	if m == nil {
		return nil
	}
	// GuildDataManager.SetGuildRedPointData（GuildDataManager.lua:592-594）：
	// taskRedPoint: 1=有可领取任务奖励，-1=没有任务可领取（0=忽略不覆盖旧值）。
	taskRP := int32(-1)
	var supportRP, applyRP, bossRP int32
	if g != nil {
		for _, t := range g.Tasks {
			if t != nil && taskStateForMember(t, m.UID) == 1 {
				taskRP = 1
				break
			}
		}
		if m.MaxSupportNum == 0 || m.NowSupportNum < m.MaxSupportNum {
			for reqUID, st := range g.Supports {
				if st != nil && supportStateForViewer(reqUID, st, m.UID) == 0 {
					supportRP = 1
					break
				}
			}
		}
		if m.PermissionLevel >= 1 && len(g.Applies) > 0 {
			applyRP = 1
		}
		if g.Boss != nil {
			for _, bt := range g.Boss.Tasks {
				if bt != nil && bt.State == 1 {
					bossRP = 1
					break
				}
			}
		}
	}
	body, err := proto.Marshal(&pb.GuildRedPointPush{
		SignRedPoint:         proto.Int32(int32(redPointSign(m))),
		TaskRedPoint:         proto.Int32(taskRP),
		SupportRedPoint:      proto.Int32(supportRP),
		ApplyMyGuildRedPoint: proto.Int32(applyRP),
		InviteRedPoint:       proto.Int32(0),
		BossTaskRedPoint:     proto.Int32(bossRP),
	})
	if err != nil {
		log.Printf("[Guild] buildGuildRedPointPushBytes marshal failed (uid=%d): %v", m.UID, err)
		return nil
	}
	return body
}

// BuildGuildTaskPush 构造 17028 GuildTaskListPush（Guild.proto:336-338），
// 复用 17034/17029 的 taskStateToWire + pb.MarshalGuildTaskInfo，仅携带本次变更的任务。
func (h *GuildHandler) BuildGuildTaskPush(tasks []*model.GuildTaskState) []byte {
	if len(tasks) == 0 {
		return nil
	}
	b := pb.NewWireBuf(64 * len(tasks))
	wrote := false
	for _, t := range tasks {
		tw := taskStateToWire(t)
		if tw == nil {
			continue
		}
		b.Msg(1, pb.MarshalGuildTaskInfo(tw))
		wrote = true
	}
	if !wrote {
		return nil
	}
	return b.Bytes()
}

// BuildGuildRedPointPush 构造当前公会成员的 17035 GuildRedPointPush（未入会返回 nil）。
func (h *GuildHandler) BuildGuildRedPointPush(uid int32) []byte {
	if h == nil || h.store == nil || uid <= 0 {
		return nil
	}
	var out []byte
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.GuildOf(uid)
		if g == nil {
			return
		}
		m := g.Members[uid]
		if m == nil {
			return
		}
		out = buildGuildRedPointPushBytes(m, g)
	})
	return out
}

func (h *GuildHandler) BuildLoginPushes(uid int32) []GuildPush {
	if h == nil || h.store == nil || uid <= 0 {
		return nil
	}
	m, gid := h.store.GuildMembership(uid)
	if m == nil || gid == 0 {
		return nil
	}
	guildPush := h.BuildGuildPush(uid)
	redPointBody := h.BuildGuildRedPointPush(uid)
	if len(redPointBody) == 0 {
		redPointBody = buildGuildRedPointPushBytes(m, nil)
	}
	out := make([]GuildPush, 0, 2)
	if len(guildPush.Body) > 0 {
		out = append(out, guildPush)
	}
	if len(redPointBody) > 0 {
		out = append(out, GuildPush{Cmd: pb.Cmd_GuildRedPointPush, Body: redPointBody})
	}
	return out
}

// GuildMemberUIDs 返回指定公会当前全部成员 UID（升序），排除 excludeUIDs。
func (h *GuildHandler) GuildMemberUIDs(guildID int32, excludeUIDs ...int32) []int32 {
	if h == nil || h.store == nil || guildID <= 0 {
		return nil
	}
	var out []int32
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.Guild(guildID)
		if g == nil {
			return
		}
		out = collectFilteredMemberUIDs(g, excludeUIDs)
	})
	return out
}

// OtherGuildMemberUIDs 返回 uid 所在公会除 uid 及 excludeUIDs 外的其他成员 UID（升序）。
func (h *GuildHandler) OtherGuildMemberUIDs(uid int32, excludeUIDs ...int32) []int32 {
	if h == nil || h.store == nil || uid <= 0 {
		return nil
	}
	var out []int32
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.GuildOf(uid)
		if g == nil {
			return
		}
		excluded := make([]int32, 0, len(excludeUIDs)+1)
		excluded = append(excluded, uid)
		excluded = append(excluded, excludeUIDs...)
		out = collectFilteredMemberUIDs(g, excluded)
	})
	return out
}

func collectFilteredMemberUIDs(g *model.GuildRecord, excludeUIDs []int32) []int32 {
	if g == nil || len(g.Members) == 0 {
		return nil
	}
	var skip map[int32]bool
	if len(excludeUIDs) > 0 {
		skip = make(map[int32]bool, len(excludeUIDs))
		for _, ex := range excludeUIDs {
			if ex > 0 {
				skip[ex] = true
			}
		}
	}
	out := make([]int32, 0, len(g.Members))
	for memberUID, m := range g.Members {
		if memberUID <= 0 || m == nil || skip[memberUID] {
			continue
		}
		out = append(out, memberUID)
	}
	slices.Sort(out)
	return out
}

// GuildBroadcastPeerUIDs 返回本次公会操作成功后需要经 TCP 广播 17000 GuildPush 刷新成员列表的
// 同盟其他成员 UID（不含 callerUID 与已在 directPeerUIDs 中收到完整推送的直接目标）。
func (h *GuildHandler) GuildBroadcastPeerUIDs(callerUID int32, cmd pb.CmdEnum, rsp []byte, beforeGuildID int32, directPeerUIDs []int32) []int32 {
	if h == nil || h.store == nil || len(rsp) == 0 {
		return nil
	}
	f, err := pb.ParseFields(rsp)
	if err != nil || f.Int32(1) != errOK {
		return nil
	}
	switch cmd {
	case pb.Cmd_GuildJoinApply:
		// 仅 Free 自由入会（auditMethod == 0）会立即变更成员表。
		if f.Int32(2) != 0 {
			return nil
		}
		return h.OtherGuildMemberUIDs(callerUID)
	case pb.Cmd_GuildPassJoinApply, pb.Cmd_GuildTick, pb.Cmd_GuildPermissionChange:
		return h.OtherGuildMemberUIDs(callerUID, directPeerUIDs...)
	case pb.Cmd_GuildPassInviteMe, pb.Cmd_GuildBulletinChange, pb.Cmd_GuildChange:
		return h.OtherGuildMemberUIDs(callerUID)
	case pb.Cmd_GuildQuit:
		if beforeGuildID <= 0 {
			return nil
		}
		return h.GuildMemberUIDs(beforeGuildID, callerUID)
	default:
		return nil
	}
}

// guildMutatingCmds 是「会改变公会/成员状态」的请求集合：成功后需要向发起端补一次
// 自同步推送（17000 GuildPush + 17035 GuildRedPointPush），使客户端立即刷新公会视图与红点。
// 跨成员实时同步由网络层按 directPeerUIDs 与 GuildBroadcastPeerUIDs 经 TCP fan-out。
var guildMutatingCmds = map[pb.CmdEnum]bool{
	pb.Cmd_GuildCreate:              true,
	pb.Cmd_GuildQuit:                true,
	pb.Cmd_GuildDisband:             true,
	pb.Cmd_GuildBulletinChange:      true,
	pb.Cmd_GuildPermissionChange:    true,
	pb.Cmd_GuildJoinApply:           true,
	pb.Cmd_GuildPassJoinApply:       true,
	pb.Cmd_GuildRefuseJoinApply:     true,
	pb.Cmd_GuildPassInviteMe:        true,
	pb.Cmd_GuildInvitePlayer:        true,
	pb.Cmd_GuildSign:                true,
	pb.Cmd_GuildBuild:               true,
	pb.Cmd_GuildSupport:             true,
	pb.Cmd_GuildInitSupport:         true,
	pb.Cmd_GuildGetTaskReward:       true,
	pb.Cmd_BuyChallengeCount:        true,
	pb.Cmd_AbandonBoss:              true,
	pb.Cmd_GuildBossTaskReward:      true,
	pb.Cmd_GuildBossTaskAllRewards:  true,
	pb.Cmd_GuildBossSettleAccounts:  true,
	pb.Cmd_GuildGvgChangeFaction:    true,
	pb.Cmd_GuildGvgChangePolicy:     true,
	pb.Cmd_GuildGvgBattleshipConfig: true,
	pb.Cmd_GuildGvgDefensiveSquad:   true,
	pb.Cmd_GuildGvgChoiceSection:    true,
	pb.Cmd_GuildGvgSettleAccounts:   true,
}

// postPushes 在成功返回时补自同步推送（230000 -> 17000 -> 17035）；失败响应不带推送。
func (h *GuildHandler) postPushes(uid int32, cmd pb.CmdEnum, rsp []byte) []GuildPush {
	if len(rsp) == 0 {
		return nil
	}
	f, err := pb.ParseFields(rsp)
	if err != nil || f.Int32(1) != errOK {
		return nil
	}

	var pushes []GuildPush
	if guildGvgBootstrapCommand(cmd) {
		if push, ok := h.BuildGuildGvgBootstrapPush(uid); ok {
			pushes = append(pushes, push)
		}
	}
	if guildMutatingCmds[cmd] {
		switch cmd {
		case pb.Cmd_GuildCreate, pb.Cmd_GuildPassInviteMe:
			// 17001/17017 主回包携带自动签到奖励（fields 3/4/5），透传到 17000 GetGuildInfo_S2C
			// 的 fields 5/6/7，避免 GuildDataManager.SetGuildData 覆盖掉签到奖励弹窗数据。
			if m, gid := h.store.GuildMembership(uid); m != nil && gid > 0 {
				signOverride := int32(-1)
				if f.Has(3) {
					signOverride = f.Int32(3)
				}
				if gp := h.buildGuildPushWithSign(uid, signOverride, f.Msgs(4), f.Msgs(5)); len(gp.Body) > 0 {
					pushes = append(pushes, gp)
				}
				if rp := h.BuildGuildRedPointPush(uid); len(rp) > 0 {
					pushes = append(pushes, GuildPush{Cmd: pb.Cmd_GuildRedPointPush, Body: rp})
				}
			}
		default:
			pushes = append(pushes, h.BuildLoginPushes(uid)...)
		}
	}
	return pushes
}

func guildGvgBootstrapCommand(cmd pb.CmdEnum) bool {
	switch cmd {
	case pb.Cmd_GetGuildInfo, pb.Cmd_GuildCreate, pb.Cmd_GuildJoinApply, pb.Cmd_GuildPassInviteMe:
		return true
	default:
		return false
	}
}

// redPointSign 返回签到红点（今日未签 = 1，已签或未入会 = -1；客户端 GuildDataManager.lua:589 忽略 0）。
func redPointSign(m *model.GuildMember) int64 {
	if m == nil {
		return -1
	}
	if m.SignDay != guildDayKey(guildNow()) {
		return 1
	}
	return -1
}
