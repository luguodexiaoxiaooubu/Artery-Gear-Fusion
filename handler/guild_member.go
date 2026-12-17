package handler

import (
	"strings"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// ---- 建会 / 退会 / 解散 ----

func (h *GuildHandler) handleCreate(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errIllegalGuildName)
	}
	name := strings.TrimSpace(f.String(1))
	typ := f.Int32(2)
	intro := f.String(3)
	joinLevel := f.Int32(4)
	joinReview := f.Int32(5)
	badge := f.Int32(6)
	border := f.Int32(7)
	if name == "" || len([]rune(name)) > guildMaxNameLen {
		return errRsp(errIllegalGuildName)
	}
	if len([]rune(intro)) > guildMaxIntroLen {
		return errRsp(errIntroductionTooLong)
	}
	// t6：joinLevel 白名单（GuildconfigData 2007.data2={0,10,20,30,40,50,60}）。
	// W4-4：joinReview 白名单（GuildconfigData 2008.data2={0,1,2}，CONST.EnumAuditMethod）。
	if !guildJoinLevelAllowed(joinLevel) || !guildJoinReviewAllowed(joinReview) {
		return errRsp(errOperationNotAllow)
	}
	now := guildNow()
	day := guildDayStart(now)
	costs := guildCreateCosts()
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		if gw.GuildOf(uid) != nil {
			code = errJoinedOtherGuild
			return
		}
		// t6：踢人/退会冷却（被踢者在冷却期内不能创建公会）。
		if until := gw.JoinCdUntil(uid); until > now {
			code = errKickCdTime24h
			return
		}
		// t6：建会等级门槛（机制在位；真值未知，见 guildCreateMinLevel 注释）。
		if gw.PlayerLevel(uid) < guildCreateMinLevel {
			code = errGuildInsufficientLevel
			return
		}
		lower := strings.ToLower(name)
		for _, g := range gw.Guilds {
			if g != nil && strings.ToLower(g.Name) == lower {
				code = errExistGuildName
				return
			}
		}
		// t6：建会消耗（GuildconfigData 2001 → ItemcostData 66400001，
		// moneyCost=[{1001,100000}]）。原版只定义金币消耗；出现非金币条目时
		// 服务端没有对应扣道具接口 → 失败关闭，绝不「只建会不扣费」。
		var goldCost int64
		for _, c := range costs {
			if c.ItemID == 1001 {
				goldCost += int64(c.CostNum)
				continue
			}
			code = errLackMaterial
			return
		}
		if !gw.SpendGold(uid, goldCost) {
			code = errNoGold
			return
		}
		id := gw.NewGuild()
		// t6：1 级公会的升级经验/人数上限取 GuildlevelData（id=1: exp=1200/member=15）。
		upLevelExp, maxNum := guildLevelDefaults(1)
		g := &model.GuildRecord{
			ID:              id,
			Name:            name,
			Type:            typ,
			Badge:           badge,
			Border:          border,
			Level:           1,
			UpLevelExp:      upLevelExp,
			MaxNum:          maxNum,
			Bulletin:        "",
			Introduction:    intro,
			JoinLevel:       joinLevel,
			JoinReview:      joinReview,
			PresidentUID:    uid,
			CreateTime:      now,
			SignRefreshTime: day,
			CbRefreshTime:   day,
			Members:         map[int32]*model.GuildMember{},
			Applies:         map[int32]*model.GuildApply{},
			Invites:         map[int32]int64{},
			Tasks:           map[int32]*model.GuildTaskState{},
			Supports:        map[int32]*model.GuildSupportState{},
			Icons:           map[int32]bool{badge: true},
		}
		m := newGuildMember(uid, 1, now, day)
		gw.AddMember(g, m)
		gw.Guilds[id] = g
		removeApplies(gw, uid)
		ensureGuildTasks(g, now)
	})
	var signRes storage.GuildSignResult
	if code == errOK {
		// W4-2：建会后客户端直接进入 UIGuildHome，统一执行每日自动签到并回传刷新后的 guildInfo。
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

func (h *GuildHandler) handleQuit(uid int32, body []byte) []byte {
	var code int32 = errOK
	var pairs []guildWirePair
	now := guildNow()
	kickCd := guildKickCdSeconds()
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if g.PresidentUID == uid && g.MemberCount() > 1 {
			code = errPresidentNotAllowQuit
			return
		}
		gw.RemoveMember(g, uid)
		removeApplies(gw, uid)
		// GP-7：主动退会同样写入 24h 入盟冷却（GuildconfigData[2009].data1=86400）。
		if kickCd > 0 {
			if gw.GuildJoinCd == nil {
				gw.GuildJoinCd = map[int32]int64{}
			}
			gw.GuildJoinCd[uid] = now + kickCd
		}
		if g.MemberCount() == 0 {
			delete(gw.Guilds, g.ID)
		}
		pairs = collectGuildWires(randomGuilds(gw, 1, 0), false)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	for _, p := range pairs {
		if p.info != nil {
			b.Msg(2, pb.MarshalGuildInfo(p.info))
		}
	}
	return b.Bytes()
}

func (h *GuildHandler) handleDisbandWithPeers(uid int32, body []byte) ([]byte, []int32) {
	var code int32 = errOK
	var pairs []guildWirePair
	var player *pb.GuildPlayerWire
	var guildName string
	var peers []int32
	now := guildNow()
	kickCd := guildKickCdSeconds()
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if g.PresidentUID != uid {
			code = errInsufficientAuthority
			return
		}
		guildName = g.Name
		// GP-7：解散同盟写入会长 24h 入盟冷却（UIGuildCreateCtrl.lua:225 GuildconfigData[2009]）。
		cdUntil := int64(0)
		if kickCd > 0 {
			cdUntil = now + kickCd
			if gw.GuildJoinCd == nil {
				gw.GuildJoinCd = map[int32]int64{}
			}
			gw.GuildJoinCd[uid] = cdUntil
		}
		m := g.Members[uid]
		if m != nil {
			cp := *m
			cp.GuildID = 0
			cp.PermissionLevel = 0
			if cdUntil > 0 {
				cp.CdTime = cdUntil
			}
			player = memberToWire(&cp)
		}
		for memberUID := range g.Members {
			delete(gw.PlayerGuild, memberUID)
			if memberUID > 0 && memberUID != uid {
				peers = append(peers, memberUID)
			}
		}
		delete(gw.Guilds, g.ID)
		pairs = collectGuildWires(randomGuilds(gw, 1, 0), false)
	})
	_ = guildName
	h.fillChats(pairs)
	if player != nil {
		// 退会后已不属于任何公会：CHATINFO 不带 guildName。
		h.fillPlayerChats("", []*pb.GuildPlayerWire{player})
	}
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	if player != nil {
		b.Msg(3, pb.MarshalGuildPlayer(player))
	}
	for _, p := range pairs {
		if p.info != nil {
			b.Msg(4, pb.MarshalGuildInfo(p.info))
		}
	}
	if code != errOK {
		peers = nil
	}
	return b.Bytes(), peers
}

// ---- 公告 / 刷新 / 权限 / 列表 ----

func (h *GuildHandler) handleBulletin(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	bulletin := f.String(1)
	if len([]rune(bulletin)) > guildMaxBulletinLen {
		return errRsp(errIntroductionTooLong)
	}
	var code int32 = errOK
	var guildID int32
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if m := g.Members[uid]; m == nil || m.PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		g.Bulletin = bulletin
		guildID = g.ID
	})
	b := pb.NewWireBuf(64 + len(bulletin))
	b.Varint(1, int64(code)).Varint(2, int64(guildID)).String(3, bulletin)
	return b.Bytes()
}

func (h *GuildHandler) handleTick(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	target := f.Int32(1)
	if target == 0 {
		target = uid
	}
	now := guildNow()
	kickCd := guildKickCdSeconds()
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		self := g.Members[uid]
		if self == nil {
			code = errNotInGuild
			return
		}
		// 目标不存在 / 不在本会：明确失败，绝不回成功包。
		tm := g.Members[target]
		if tm == nil {
			code = errNotInGuild
			return
		}
		// 不能踢自己（客户端 UI 只为「他人」提供踢人项）。
		if target == uid {
			code = errOperationNotAllow
			return
		}
		// 权限：只有会长(1)/副会长(2)能踢人。
		if self.PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		// 目标权限规则：
		//   - 会长不可被踢（只能走 17026 转让，dead_enum）；
		//   - 副会长只能踢普通成员（客户端 UIGuildOperateTipCtrl.lua:38-46
		//     对副会长只给「转让/降职」，不给踢人）；
		//   - 会长可踢任意非会长成员（含副会长，客户端先降职是 UI 便利，不是协议限制）。
		if tm.PermissionLevel == 1 {
			code = errOperationNotAllow
			return
		}
		if self.PermissionLevel == 2 && tm.PermissionLevel != 0 {
			code = errOperationNotAllow
			return
		}
		ensureGuildDaily(g, now)
		ensureGuildTasks(g, now)
		// t6：真实移除成员 + 清 uid 索引 + 记冷却（GuildconfigData 2009.data1=86400）。
		// 修复前这里只回 GUILDINFO，目标仍在成员表里 —— 客户端按成功刷新后依旧看到被踢者。
		gw.RemoveMember(g, target)
		if g.Applies != nil {
			delete(g.Applies, target)
		}
		if kickCd > 0 {
			gw.GuildJoinCd[target] = now + kickCd
		}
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

func (h *GuildHandler) handlePermissionChange(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	target := f.Int32(1)
	level := f.Int32(2)
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if g.PresidentUID != uid {
			code = errInsufficientAuthority
			return
		}
		if target == uid || !g.IsMember(target) {
			code = errOperationNotAllow
			return
		}
		// GP-6：支持 0=普通成员、2=副会长、1=转让会长（UIGuildOperateTipCtrl.lua:120-145）。
		// 转让会长时把 target 升为 1、原会长降为普通成员 0 并同步 g.PresidentUID。
		if level != 0 && level != 1 && level != 2 {
			code = errOperationNotAllow
			return
		}
		if level == 1 {
			g.Members[target].PermissionLevel = 1
			g.Members[uid].PermissionLevel = 0
			g.PresidentUID = target
		} else {
			g.Members[target].PermissionLevel = level
		}
		pairs = collectGuildWires([]*model.GuildRecord{g}, true)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code)).Varint(2, int64(target)).Varint(3, int64(level))
	if code == errOK && len(pairs) > 0 {
		b.Msg(4, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

// ---- 改会（徽章/边框/简介/门槛） ----

func (h *GuildHandler) handleChangeGuild(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	id := f.Int32(1)
	badge := f.Int32(2)
	border := f.Int32(3)
	intro := f.String(5)
	joinLevel := f.Int32(6)
	joinReview := f.Int32(7)
	if len([]rune(intro)) > guildMaxIntroLen {
		return errRsp(errIntroductionTooLong)
	}
	// t6：17012 的 joinLevel 与 17001 同源（GuildconfigData 2007.data2），一并白名单校验。
	// W4-4：joinReview 仅接受 {0=Free, 1=NeedAudit, 2=Forbid}（GuildconfigData 2008.data2）。
	if !guildJoinLevelAllowed(joinLevel) || !guildJoinReviewAllowed(joinReview) {
		return errRsp(errOperationNotAllow)
	}
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		if id != 0 && id != g.ID {
			code = errNotFindGuild
			return
		}
		if g.Members[uid].PermissionLevel < 1 {
			code = errInsufficientAuthority
			return
		}
		// 徽章/边框允许来自 GuildiconData_Xls / GuildiconframeData_Xls 或建会初始记录。
		if badge != 0 && !g.Icons[badge] && !config.IsValidGuildIcon(badge) {
			code = errBadgeNotUnlock
			return
		}
		if border != 0 && border != g.Border && !config.IsValidGuildIconFrame(border) {
			code = errBorderNotUnlock
			return
		}
		if badge != 0 {
			g.Badge = badge
		}
		if border != 0 {
			g.Border = border
		}
		g.Introduction = intro
		g.JoinLevel = joinLevel
		g.JoinReview = joinReview
		pairs = collectGuildWires([]*model.GuildRecord{g}, true)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	if code == errOK && len(pairs) > 0 {
		b.Msg(2, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

// ---- 签到 / 建设 / 助战 / 任务 / 信息 ----

// commitGuildAutoSign 供 17031 / 17001 / 17017 统一调用每日自动签到与当日达标梯级领奖内核。
func (h *GuildHandler) commitGuildAutoSign(uid int32, now int64) storage.GuildSignResult {
	var tiers []config.GuildSignTier
	var everyday []config.TaskRewardEntry
	if cfg := config.GetConfigManager(); cfg != nil {
		tiers = cfg.GuildSignTiers()
		everyday = cfg.GuildEverydaySignReward()
	}
	return h.store.CommitGuildAutoSign(uid, tiers, everyday, guildDayStart(now), guildDayKey(now))
}

func (h *GuildHandler) handleSign(uid int32, body []byte) []byte {
	now := guildNow()
	day := guildDayStart(now)
	dayKey := guildDayKey(now)
	// W4-2：奖励/贡献唯一真源 = GuildconfigData 2003.data3（1074×10 每日实发）+
	// GuildsigninData_Xls（6 档达成梯级实发奖励与三列贡献/经验），与 17031/17001/17017 共用原子内核。
	var tiers []config.GuildSignTier
	var everyday []config.TaskRewardEntry
	if cfg := config.GetConfigManager(); cfg != nil {
		tiers = cfg.GuildSignTiers()
		everyday = cfg.GuildEverydaySignReward()
	}
	res := h.store.CommitGuildSign(uid, tiers, everyday, day, dayKey, errNotInGuild, errAlreadySign)
	b := pb.NewWireBuf(64)
	b.Varint(1, int64(res.Code))
	// field2 = 本次实发的签到达成度梯级奖励；field3 = 本次实发的每日签到奖励。
	if res.Code == errOK {
		for _, rw := range res.Rewards {
			b.Msg(2, pb.MarshalReward(&pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum}))
		}
		for _, rw := range res.Everyday {
			b.Msg(3, pb.MarshalReward(&pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum}))
		}
	}
	return b.Bytes()
}
