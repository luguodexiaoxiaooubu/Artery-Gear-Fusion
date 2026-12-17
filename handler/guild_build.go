package handler

import (
	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

func (h *GuildHandler) handleBuild(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	buildID := f.Int32(1)
	if buildID <= 0 {
		return errRsp(errOperationNotAllow)
	}
	cfg, ok := config.GetConfigManager().GetGuildBuildConfig(buildID)
	if !ok || cfg == nil {
		return errRsp(errOperationNotAllow)
	}
	now := guildNow()
	day := guildDayStart(now)

	res := h.store.CommitGuildBuild(uid, buildID, cfg, now, day, errNotInGuild, errGuildBuildRepeat, errNoGold, errLackMaterial)
	if res.Code != errOK {
		return errRsp(res.Code)
	}

	pairs := collectGuildWires([]*model.GuildRecord{res.Guild}, true)
	h.fillChats(pairs)

	b := pb.NewWireBuf(512)
	b.Varint(1, int64(res.Code))
	b.Ints(2, res.BuildIDs)
	b.Varint(3, int64(res.BuildRefreshTime))
	// field 4: repeated REWARD reward（配表真实发放 1074 同盟磁卡）
	for _, rew := range cfg.PlayerReward {
		rewBuf := pb.NewWireBuf(32)
		rewBuf.Varint(1, int64(rew.ItemID))
		rewBuf.Varint(2, int64(rew.RewardNum))
		rewBuf.Varint(5, 2) // Type 2 = Item
		b.Msg(4, rewBuf.Bytes())
	}
	if len(pairs) > 0 {
		b.Msg(5, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

// handleBuildList 对应 17036 GuildBuildList。
//
// 兼容策略：客户端对 17036 的响应只读 errorCode（BaseGuild_S2C），对 17022 读
// BuildGuild_S2C。这里发 BuildGuild_S2C 超集（1+2+3+5），protobuf 忽略未知字段，
// 两种客户端都能解。
func (h *GuildHandler) handleBuildList(uid int32, body []byte) []byte {
	var code int32 = errOK
	var buildIDs []int32
	var refresh int32
	var pairs []guildWirePair
	now := guildNow()
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		ensureGuildDaily(g, now)
		m := g.Members[uid]
		buildIDs = append([]int32(nil), m.BuildIDs...)
		refresh = m.BuildRefreshTime
		pairs = collectGuildWires([]*model.GuildRecord{g}, true)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	b.Ints(2, buildIDs)
	b.Varint(3, int64(refresh))
	if code == errOK && len(pairs) > 0 {
		b.Msg(5, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleSupportList(uid int32, body []byte) []byte {
	var code int32 = errOK
	var infos []*pb.GuildSupportInfoWire
	var guildName string
	now := guildNow()
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		ensureGuildDaily(g, now)
		guildName = g.Name
		infos = supportWires(g, uid)
	})
	for _, info := range infos {
		if info.GuildPlayer != nil {
			info.GuildPlayer.ChatInfo = h.chatInfo(info.GuildPlayer.UID, guildName)
		}
	}
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	for _, info := range infos {
		b.Msg(2, pb.MarshalGuildSupportInfo(info))
	}
	return b.Bytes()
}

func findGuildSupportByItem(itemID int32) (config.GuildSupportEntry, bool) {
	if itemID <= 0 {
		return config.GuildSupportEntry{}, false
	}
	for _, sr := range config.AllGuildSupports() {
		if sr.Item == itemID {
			return sr, true
		}
	}
	return config.GuildSupportEntry{}, false
}

// handleInitSupport 对应 17030 GuildInitSupport：设置当日助战需求。
func (h *GuildHandler) handleInitSupport(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	itemID := f.Int32(1)
	supEntry, validItem := findGuildSupportByItem(itemID)
	var code int32 = errOK
	var info *pb.GuildSupportInfoWire
	var guildName string
	var todayInit int32
	if !validItem {
		code = errOperationNotAllow
	} else {
		now := guildNow()
		h.store.GuildTx(func(gw *storage.GuildWorld) {
			g := gw.GuildOf(uid)
			if g == nil {
				code = errNotInGuild
				return
			}
			ensureGuildDaily(g, now)
			m := g.Members[uid]
			if m == nil {
				code = errNotInGuild
				return
			}
			todayInit = m.TodaySupportInit
			if m.TodaySupportInit != 0 {
				code = errGuildSupportInitRepeat
				return
			}
			supNum := supEntry.SupNum
			if supNum <= 0 {
				supNum = 1
			}
			supMax := guildSupportMaxNum
			if supEntry.MaxNum > 0 {
				supMax = supEntry.MaxNum
			}
			m.TodaySupportInit = 1
			if m.MaxSupportNum <= 0 {
				m.MaxSupportNum = guildSupportMaxNum
			}
			guildName = g.Name
			st := g.SupportState(uid)
			st.RequesterUID = uid
			st.ItemID = itemID
			st.ExclID = supEntry.ID
			st.SingleSupportNum = supNum
			st.SupportNum = 0
			st.SupportMaxNum = supMax
			st.ReceivedNum = 0
			st.State = 0
			st.Supporters = map[int32]bool{}
			st.RefreshTime = now
			infos := supportWires(g, uid)
			for _, i := range infos {
				if i.GuildPlayer != nil && i.GuildPlayer.UID == uid {
					info = i
					break
				}
			}
			todayInit = m.TodaySupportInit
		})
	}
	if info != nil && info.GuildPlayer != nil {
		info.GuildPlayer.ChatInfo = h.chatInfo(uid, guildName)
	}
	b := pb.NewWireBuf(256)
	b.Varint(1, int64(code))
	if info != nil {
		b.Msg(2, pb.MarshalGuildSupportInfo(info))
	}
	b.Varint(3, int64(todayInit))
	return b.Bytes()
}

// handleSupport 对应 17024 GuildSupport：支援公会成员的助战请求（来源 GuildsupportData_Xls）。
func (h *GuildHandler) handleSupport(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	targetOrItemID := f.Int32(1)
	if targetOrItemID <= 0 {
		return errRsp(errOperationNotAllow)
	}

	now := guildNow()
	day := guildDayStart(now)
	res := h.store.CommitGuildSupport(
		uid, targetOrItemID, day,
		guildSupportMaxNum, errNotInGuild, errOperationNotAllow, errGuildSupportTooLarge, errGuildSupportRepeat, errLackMaterial,
	)
	if res.Code != errOK {
		return errRsp(res.Code)
	}

	var info *pb.GuildSupportInfoWire
	var pairs []guildWirePair
	var guildName string
	h.store.GuildRead(func(w *storage.GuildWorld) {
		if g := w.GuildOf(uid); g != nil {
			guildName = g.Name
			for _, i := range supportWires(g, uid) {
				if i.GuildPlayer != nil && i.GuildPlayer.UID == res.TargetUID {
					info = i
					break
				}
			}
			pairs = collectGuildWires([]*model.GuildRecord{g}, true)
		}
	})
	if info != nil && info.GuildPlayer != nil {
		info.GuildPlayer.ChatInfo = h.chatInfo(info.GuildPlayer.UID, guildName)
	}
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(res.Code))
	if info != nil {
		b.Msg(2, pb.MarshalGuildSupportInfo(info))
	}
	if len(pairs) > 0 {
		b.Msg(3, pb.MarshalGuildInfo(pairs[0].info))
	}
	for _, rw := range res.Rewards {
		if rw != nil && rw.GetDefId() > 0 && rw.GetCount() > 0 {
			b.Msg(4, pb.MarshalReward(&pb.RewardWire{DefID: rw.GetDefId(), Count: rw.GetCount()}))
		}
	}
	return b.Bytes()
}
