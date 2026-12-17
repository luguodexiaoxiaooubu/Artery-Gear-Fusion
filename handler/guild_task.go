package handler

import (
	"sort"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

func (h *GuildHandler) handleTaskList(uid int32, body []byte) []byte {
	var code int32 = errOK
	var tasks []*pb.GuildTaskInfoWire
	now := guildNow()
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		ensureGuildDaily(g, now)
		ensureGuildTasks(g, now)
		tasks = taskWiresForMember(g, uid)
	})
	b := pb.NewWireBuf(256)
	b.Varint(1, int64(code))
	for _, t := range tasks {
		b.Msg(2, pb.MarshalGuildTaskInfo(t))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleTaskReward(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	taskID := f.Int32(1)
	var code int32 = errOK
	var task *pb.GuildTaskInfoWire
	var pairs []guildWirePair
	now := guildNow()
	var rewardsToGrant []*pb.Reward
	var playerCb, guildCb, guildExp int32
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			code = errNotInGuild
			return
		}
		ensureGuildTasks(g, now)
		t := g.Tasks[taskID]
		if t == nil {
			code = errNotFindGuildTask
			return
		}
		switch taskStateForMember(t, uid) {
		case 2:
			code = errGuildTaskReceived
			return
		case 0:
			code = errNotAchievedGuildTask
			return
		}
		if t.ClaimedBy == nil {
			t.ClaimedBy = map[int32]bool{}
		}
		t.ClaimedBy[uid] = true
		// 保持任务本身 State=1（已完成），仅在 ClaimedBy[uid] 记已领，避免一人领取阻断其余同盟成员。
		if t.State < 1 {
			t.State = 1
		}
		if cfgRow, ok := config.GetGuildTask(taskID); ok {
			playerCb = cfgRow.PlayerContribution
			guildCb = cfgRow.GuildContribution
			guildExp = cfgRow.GuildExp
			for _, rw := range cfgRow.Rewards {
				if rw.ItemID > 0 && rw.Count > 0 {
					rewardsToGrant = append(rewardsToGrant, &pb.Reward{DefId: proto.Int32(rw.ItemID), Count: proto.Int32(rw.Count)})
				}
			}
		}
		task = taskStateToWireForMember(t, uid)
	})
	if code == errOK && (len(rewardsToGrant) > 0 || playerCb > 0 || guildCb > 0 || guildExp > 0) {
		h.store.GrantGuildContribAndRewards(uid, playerCb, guildCb, guildExp, config.GetConfigManager(), rewardsToGrant)
	}
	if code == errOK {
		h.store.GuildRead(func(w *storage.GuildWorld) {
			if g := w.GuildOf(uid); g != nil {
				pairs = collectGuildWires([]*model.GuildRecord{g}, true)
			}
		})
	}
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	for _, rw := range rewardsToGrant {
		b.Msg(2, pb.MarshalReward(&pb.RewardWire{DefID: rw.GetDefId(), Count: rw.GetCount()}))
	}
	if task != nil {
		b.Msg(3, pb.MarshalGuildTaskInfo(task))
	}
	if code == errOK && len(pairs) > 0 {
		b.Msg(4, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleGetGuildInfo(uid int32, body []byte) ([]byte, bool) {
	var code int32 = errOK
	var pairs []guildWirePair
	var random []guildWirePair
	var guildID int32
	now := guildNow()
	h.store.GuildTx(func(gw *storage.GuildWorld) {
		g := gw.GuildOf(uid)
		if g == nil {
			// 未入会：成功 + 可加入公会列表（客户端公会大厅）。
			random = collectGuildWires(randomGuilds(gw, 1, 0), false)
			return
		}
		ensureGuildDaily(g, now)
		ensureGuildTasks(g, now)
		guildID = g.ID
	})
	var signRes storage.GuildSignResult
	if guildID > 0 {
		// W4-2：进入公会主页时统一执行每日自动签到 + 当日达标梯级补领，
		// 仅将本次实际发放的条目写入 field6/field7，同日无新梯级重入返回空数组。
		signRes = h.commitGuildAutoSign(uid, now)
		h.store.GuildRead(func(w *storage.GuildWorld) {
			if g := w.Guild(guildID); g != nil {
				pairs = collectGuildWires([]*model.GuildRecord{g}, true)
			}
		})
	}
	h.fillChats(pairs)
	h.fillChats(random)
	b := pb.NewWireBuf(1024)
	b.Varint(1, int64(code))
	if len(pairs) > 0 {
		b.Msg(2, pb.MarshalGuildInfo(pairs[0].info))
	}
	for _, p := range random {
		if p.info != nil {
			b.Msg(3, pb.MarshalGuildInfo(p.info))
		}
	}
	b.Varint(4, int64(guildID))
	// 5 signReward (0=未签/1=已签)；6 signCompletionRateReward / 7 signEverydayReward
	if guildID > 0 {
		var signState int32
		if signRes.SignedToday {
			signState = 1
		}
		b.Varint(5, int64(signState))
		for _, rw := range signRes.Rewards {
			b.Msg(6, pb.MarshalReward(&pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum}))
		}
		for _, rw := range signRes.Everyday {
			b.Msg(7, pb.MarshalReward(&pb.RewardWire{DefID: rw.ItemID, Count: rw.RewardNum}))
		}
	}
	return b.Bytes(), signRes.Mutated
}

func (h *GuildHandler) handleInfoById(uid int32, body []byte) []byte {
	f, err := pb.ParseFields(body)
	if err != nil {
		return errRsp(errOperationNotAllow)
	}
	guildID := f.Int32(1)
	var code int32 = errOK
	var pairs []guildWirePair
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.Guild(guildID)
		if g == nil {
			code = errNotFindGuild
			return
		}
		pairs = collectGuildWires([]*model.GuildRecord{g}, true)
	})
	h.fillChats(pairs)
	b := pb.NewWireBuf(512)
	b.Varint(1, int64(code))
	if len(pairs) > 0 {
		b.Msg(2, pb.MarshalGuildInfo(pairs[0].info))
	}
	return b.Bytes()
}

// handleUnlockIcon / handleUnlockIconFrame：来源 GuildiconData_Xls / GuildiconframeData_Xls。
func (h *GuildHandler) handleUnlockIcon(uid int32, body []byte) []byte {
	var icons []*pb.GuildIconWire
	cfgIcons := config.AllGuildIcons()
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.GuildOf(uid)
		active := int32(0)
		ids := make([]int32, 0, len(cfgIcons)+4)
		ids = append(ids, cfgIcons...)
		if g != nil {
			active = g.Badge
			for id := range g.Icons {
				ids = append(ids, id)
			}
			if g.Badge != 0 {
				ids = append(ids, g.Badge)
			}
		} else if len(ids) == 0 {
			ids = append(ids, 1)
			active = 1
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		seen := map[int32]bool{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			icons = append(icons, &pb.GuildIconWire{ID: id, IsUnLock: true, IsShow: id == active})
		}
	})
	b := pb.NewWireBuf(128)
	b.Varint(1, int64(errOK))
	for _, ic := range icons {
		b.Msg(2, pb.MarshalGuildIcon(ic))
	}
	return b.Bytes()
}

func (h *GuildHandler) handleUnlockIconFrame(uid int32, body []byte) []byte {
	var icons []*pb.GuildIconWire
	cfgFrames := config.AllGuildIconFrames()
	h.store.GuildRead(func(w *storage.GuildWorld) {
		g := w.GuildOf(uid)
		active := int32(0)
		ids := make([]int32, 0, len(cfgFrames)+2)
		ids = append(ids, cfgFrames...)
		if g != nil {
			active = g.Border
			if g.Border != 0 {
				ids = append(ids, g.Border)
			}
		} else if len(ids) == 0 {
			ids = append(ids, 1)
			active = 1
		}
		sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
		seen := map[int32]bool{}
		for _, id := range ids {
			if seen[id] {
				continue
			}
			seen[id] = true
			icons = append(icons, &pb.GuildIconWire{ID: id, IsUnLock: true, IsShow: id == active})
		}
	})
	b := pb.NewWireBuf(128)
	b.Varint(1, int64(errOK))
	for _, ic := range icons {
		b.Msg(2, pb.MarshalGuildIcon(ic))
	}
	return b.Bytes()
}
