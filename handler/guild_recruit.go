package handler

import (
	"sort"
	"strings"

	"server/model"
	"server/pb"
	"server/storage"
)

func (h *GuildHandler) handleRandomList(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	page := f.Int32(1)
	if page < 1 {
		page = 1
	}
	var pairs []guildWirePair
	h.store.GuildRead(func(gw *storage.GuildWorld) {
		pairs = collectGuildWires(randomGuilds(gw, page, 0), false)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(errOK))
	for _, p := range pairs {
		if p.info != nil {
			b.Msg(2, pb.MarshalGuildInfo(p.info))
		}
	}
	return b.Bytes()
}

func (h *GuildHandler) handleSearchGuild(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	kw := strings.ToLower(strings.TrimSpace(f.String(1)))
	var pairs []guildWirePair
	h.store.GuildRead(func(w *storage.GuildWorld) {
		var hit []*model.GuildRecord
		for _, g := range w.All() {
			if kw == "" || strings.Contains(strings.ToLower(g.Name), kw) {
				hit = append(hit, g)
				if len(hit) >= guildPageSize {
					break
				}
			}
		}
		pairs = collectGuildWires(hit, false)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(errOK))
	for _, p := range pairs {
		if p.info != nil {
			b.Msg(2, pb.MarshalGuildInfo(p.info))
		}
	}
	return b.Bytes()
}

// ---- 入会申请 ----

func (h *GuildHandler) handleJoinApply(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	ids := f.Int32s(1)
	if len(ids) == 0 {
		return errRsp(errNotFindGuild)
	}
	now := guildNow()
	var code int32 = errOK
	// W4-4：CONST.EnumAuditMethod（mt.lua:2913-2921）及 DataManager.OnGuildJoinApplyCallBack（:5003-5019）：
	// 0=Free 直接入会，1=NeedAudit 写入申请，2=Forbid 禁止加入（不写申请）。
	audit := int32(1)
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		if gw.GuildOf(uid) != nil {
			code = errJoinedOtherGuild
			return
		}
		// t6：踢人/退会冷却期内不能加入任何公会（客户端 i18n 明示 24h）。
		if until := gw.JoinCdUntil(uid); until > now {
			code = errKickCdTime24h
			return
		}
		// FunctionopenData[2]=30：未达同盟解锁等级不得申请入盟。
		if gw.PlayerLevel(uid) < guildCreateMinLevel {
			code = errGuildInsufficientLevel
			return
		}
		appliedAny := false
		for _, gid := range ids {
			g := gw.Guild(gid)
			if g == nil {
				code = errNotFindGuild
				return
			}
			if g.JoinReview != 0 && g.JoinReview != 1 {
				// Forbid(2)（或异常值 fail-closed）：不写入 g.Applies，回 Success + auditMethod=2。
				if !appliedAny {
					audit = 2
				}
				continue
			}
			if g.JoinLevel > 0 && gw.PlayerLevel(uid) < g.JoinLevel {
				code = errGuildInsufficientLevel
				return
			}
			if g.MaxNum > 0 && g.MemberCount() >= g.MaxNum {
				code = errAlreadyFull
				return
			}
			if g.Applies == nil {
				g.Applies = map[int32]*model.GuildApply{}
			}
			if _, dup := g.Applies[uid]; dup {
				code = errApplied
				return
			}
			if g.JoinReview == 0 {
				m := newGuildMember(uid, 0, now, guildDayStart(now))
				gw.AddMember(g, m)
				removeApplies(gw, uid)
				audit = 0
				return
			}
			g.Applies[uid] = &model.GuildApply{UID: uid, GuildID: gid, Time: now}
			appliedAny = true
			audit = 1
		}
	})
	b := pb.NewWireBuf(16)
	b.Varint(1, int64(code))
	if code == errOK {
		b.Varint(2, int64(audit))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleApplyList(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	guildID := f.Int32(1)
	var code int32 = errOK
	var players []*pb.GuildPlayerWire
	var guildName string
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.Guild(guildID)
		if g == nil {
			code = errNotFindGuild
			return
		}
		if !g.IsMember(uid) || g.Members[uid].PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		guildName = g.Name
		uids := make([]int32, 0, len(g.Applies))
		for auid := range g.Applies {
			uids = append(uids, auid)
		}
		sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
		for _, auid := range uids {
			players = append(players, &pb.GuildPlayerWire{UID: auid, GuildID: guildID})
		}
	})
	h.fillPlayerChats(guildName, players)
	b := pb.NewWireBuf(128)
	b.Varint(1, int64(code))
	for _, p := range players {
		b.Msg(2, pb.MarshalGuildPlayer(p))
	}
	return b.Bytes()
}

func (h *GuildHandler) handlePassApply(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	target := f.Int32(1)
	now := guildNow()
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if g.Members[uid].PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		if _, ok := g.Applies[target]; !ok {
			code = errOperationNotAllow
			return
		}
		if g.MaxNum > 0 && g.MemberCount() >= g.MaxNum {
			code = errAlreadyFull
			return
		}
		if gw.GuildOf(target) != nil {
			code = errJoinedOtherGuild
			return
		}
		// P2：FunctionopenData[2]=30，未达公会开启等级不得通过申请审批入会。
		if gw.PlayerLevel(target) < guildCreateMinLevel {
			code = errGuildInsufficientLevel
			return
		}
		// t6：冷却期内的玩家不能被审批入会（否则踢人冷却可被会长绕过）。
		if until := gw.JoinCdUntil(target); until > now {
			code = errKickCdTime24h
			return
		}
		delete(g.Applies, target)
		m := newGuildMember(target, 0, now, guildDayStart(now))
		gw.AddMember(g, m)
		removeApplies(gw, target)
		pairs = collectGuildWires([]*model.GuildRecord{g}, true)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code)).Varint(2, int64(target))
	if code == errOK && len(pairs) > 0 {
		b.Msg(3, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleRefuseApply(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	target := f.Int32(1)
	var code int32 = errOK
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if g.Members[uid].PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		delete(g.Applies, target)
	})
	b := pb.NewWireBuf(16)
	b.Varint(1, int64(code)).Varint(2, int64(target))
	return b.Bytes()
}

// ---- 邀请 ----

func (h *GuildHandler) handleInviteMeList(uid int32, body []byte) []byte {
	var pairs []guildWirePair
	h.store.GuildRead(func(w *storage.GuildWorld) {
		var hit []*model.GuildRecord
		for _, g := range w.All() {
			if g.Invites == nil {
				continue
			}
			if _, ok := g.Invites[uid]; ok {
				hit = append(hit, g)
			}
		}
		pairs = collectGuildWires(hit, false)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(errOK))
	for _, p := range pairs {
		if p.info != nil {
			b.Msg(2, pb.MarshalGuildInfo(p.info))
		}
	}
	return b.Bytes()
}

func (h *GuildHandler) handlePassInviteMe(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	guildID := f.Int32(1)
	now := guildNow()
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		if gw.GuildOf(uid) != nil {
			code = errJoinedOtherGuild
			return
		}
		g := gw.Guild(guildID)
		if g == nil {
			code = errNotFindGuild
			return
		}
		if g.Invites == nil || g.Invites[uid] == 0 {
			code = errOperationNotAllow
			return
		}
		// P2：FunctionopenData[2]=30，未达公会开启等级不得通过邀请入会。
		if gw.PlayerLevel(uid) < guildCreateMinLevel {
			code = errGuildInsufficientLevel
			return
		}
		// t6：冷却期内不能通过邀请入会。
		if until := gw.JoinCdUntil(uid); until > now {
			code = errKickCdTime24h
			return
		}
		if g.MaxNum > 0 && g.MemberCount() >= g.MaxNum {
			code = errAlreadyFull
			return
		}
		delete(g.Invites, uid)
		m := newGuildMember(uid, 0, now, guildDayStart(now))
		gw.AddMember(g, m)
		removeApplies(gw, uid)
	})
	var signRes storage.GuildSignResult
	if code == errOK {
		// W4-2：接受邀请入会后客户端直接进入 UIGuildHome，统一执行每日自动签到与达标梯级领奖。
		signRes = h.commitGuildAutoSign(uid, now)
		h.store.GuildRead(func(w *storage.GuildWorld) {
			if g := w.GuildOf(uid); g != nil {
				pairs = collectGuildWires([]*model.GuildRecord{g}, true)
			}
		})
	}
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	if code == errOK && len(pairs) > 0 {
		b.Msg(2, pb.MarshalGuildInfo(pairs[0].info))
		if signRes.SignedToday {
			b.Varint(3, 1)
		}
		for _, rw := range signRes.Rewards {
			b.Msg(4, pb.MarshalReward(&pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum}))
		}
		for _, rw := range signRes.Everyday {
			b.Msg(5, pb.MarshalReward(&pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum}))
		}
	}
	return b.Bytes()
}

func (h *GuildHandler) handleRefuseInviteMe(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	guildID := f.Int32(1)
	var code int32 = errOK
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.Guild(guildID)
		if g == nil {
			code = errNotFindGuild
			return
		}
		delete(g.Invites, uid)
	})
	b := pb.NewWireBuf(16)
	b.Varint(1, int64(code)).Varint(2, int64(guildID))
	return b.Bytes()
}

func (h *GuildHandler) handleInvitePlayer(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	target := f.Int32(1)
	now := guildNow()
	var code int32 = errOK
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if g.Members[uid].PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		if target == 0 || target == uid {
			code = errOperationNotAllow
			return
		}
		if gw.GuildOf(target) != nil {
			code = errJoinedOtherGuild
			return
		}
		// P2：FunctionopenData[2]=30，禁止向未达公会开启等级的玩家发送邀请。
		if gw.PlayerLevel(target) < guildCreateMinLevel {
			code = errGuildInsufficientLevel
			return
		}
		if g.MaxNum > 0 && g.MemberCount() >= g.MaxNum {
			code = errAlreadyFull
			return
		}
		if g.Invites == nil {
			g.Invites = map[int32]int64{}
		}
		g.Invites[target] = now
	})
	b := pb.NewWireBuf(16)
	b.Varint(1, int64(code)).Varint(2, int64(target))
	return b.Bytes()
}

// handleSearchUserList 对应 17020 GuildSearchPlayerByNotJoin：按 uid 或名字找「未入会」玩家。
func (h *GuildHandler) handleSearchUserList(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	targetUID := f.Int32(1)
	name := strings.TrimSpace(f.String(2))
	var players []*pb.GuildPlayerWire
	e, ok := h.store.FindFriendCandidate(name, targetUID)
	if ok {
		inGuild := false
		h.store.GuildRead(func(w *storage.GuildWorld) {
			inGuild = w.GuildOf(e.UID) != nil
		})
		if !inGuild {
			players = append(players, &pb.GuildPlayerWire{UID: e.UID})
			guildName := ""
			pw := players[0]
			pw.ChatInfo = h.chatInfo(pw.UID, guildName)
		}
	}
	b := pb.NewWireBuf(128)
	b.Varint(1, int64(errOK))
	for _, p := range players {
		b.Msg(2, pb.MarshalGuildPlayer(p))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleMyApplyList(uid int32, body []byte) []byte {
	var pairs []guildWirePair
	h.store.GuildRead(func(w *storage.GuildWorld) {
		var hit []*model.GuildRecord
		for _, g := range w.All() {
			if g.Applies == nil {
				continue
			}
			if _, ok := g.Applies[uid]; ok {
				hit = append(hit, g)
			}
		}
		pairs = collectGuildWires(hit, false)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(errOK))
	for _, p := range pairs {
		if p.info != nil {
			b.Msg(2, pb.MarshalGuildInfo(p.info))
		}
	}
	return b.Bytes()
}

func (h *GuildHandler) handleRevokeMyApply(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	guildID := f.Int32(1)
	var code int32 = errOK
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.Guild(guildID)
		if g == nil {
			code = errNotFindGuild
			return
		}
		if _, ok := g.Applies[uid]; !ok {
			code = errOperationNotAllow
			return
		}
		delete(g.Applies, uid)
	})
	b := pb.NewWireBuf(16)
	b.Varint(1, int64(code)).Varint(2, int64(guildID))
	return b.Bytes()
}
