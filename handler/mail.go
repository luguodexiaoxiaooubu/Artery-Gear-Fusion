package handler

import (
	"fmt"
	"log"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"

	"server/config"
	"server/model"
	"server/pb"
	"server/storage"
)

// MailHandler 处理邮件域协议：11000 Mails / 11002 MailGetReward / 11006 DeleteMail。
//
// 邮件列表本身由登录时的 11004 MailPush 下发（见 PlayerHandler.BuildMailPush -> BuildMailsRsp），
// 本 handler 负责列表装配、新玩家全服追溯同步、原子领取与已领邮件删除。
type MailHandler struct {
	store *storage.Store
}

// NewMailHandler 构造邮件 handler。
func NewMailHandler(s *storage.Store) *MailHandler {
	return &MailHandler{store: s}
}

// HandleMailGetReward 领取邮件附件（CmdID 11002）。
//
// 客户端 DataManager.OnGetMailRewardCallBack (work/device_lua_all/DataManager.lua:1506-1519):
//   - Success: MailDataManager.GetRewardCallBack(msg.mailIds) 逐个把本地 status 置 1；
//     UIMailboxCtrl.OnGetReward 读取 msg.rewards[] 弹出领奖面板。
//   - NoTime (11001): MailDataManager.LocalDelete(msg.mailIds) 清理本地过期邮件并弹提示。
//
// 幂等：重复领取已被 status!=0 的邮件过滤掉，回包 mailIds 只含本次真正领取的。
func (h *MailHandler) HandleMailGetReward(uid int32, req *pb.MailGetRewardReq) (*pb.MailGetRewardRsp, error) {
	rsp := &pb.MailGetRewardRsp{ErrorCode: int32(pb.Err_Success)}
	if h == nil || h.store == nil || uid <= 0 {
		return rsp, nil
	}
	h.store.SyncBroadcastMailsForPlayer(uid)

	ids := dedupePositiveMailIDs(req.GetMailId())
	if len(ids) == 0 {
		return rsp, nil
	}

	expiredIDs := h.store.FindExpiredMailIDs(uid, ids)
	claimed, rewards := h.store.ClaimMailsAndGrantRewards(uid, ids)
	if len(claimed) == 0 {
		if len(expiredIDs) > 0 {
			h.store.PruneExpiredDynamicMails(uid)
			rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_NoTime)
			rsp.MailIDs = expiredIDs
			log.Printf("[MAIL] action=claim uid=%d requested=%v expired=%v result=expired_no_time", uid, ids, expiredIDs)
			return rsp, nil
		}
		log.Printf("[MAIL] action=claim uid=%d requested=%v result=noop", uid, ids)
		return rsp, nil
	}
	if len(expiredIDs) > 0 {
		h.store.PruneExpiredDynamicMails(uid)
	}
	rsp.MailIDs = claimed
	rsp.Rewards = rewards
	rsp.IsFirst = true
	rsp.HasIsFirst = true
	log.Printf("[MAIL] [ECONOMY] action=claim uid=%d claimed=%v items=%s rewardCount=%d result=ok",
		uid, claimed, formatPbRewardsLogSummary(rewards), len(rewards))
	return rsp, nil
}

// HandleDeleteMail 删除邮件（CmdID 11006）。
//
// 请求体为空，删哪些由服务端定：只删「已领取」(status!=0) 的邮件，未领取的
// 一律保留 —— 防止客户端一个空请求把未读附件一起抹掉。
// 没有任何可删邮件时回 FAIL 而不是「Success + 空 mailIds」，避免装成功。
func (h *MailHandler) HandleDeleteMail(uid int32, _ *pb.DeleteMailReq) (*pb.DeleteMailRsp, error) {
	rsp := &pb.DeleteMailRsp{ErrorCode: int32(pb.Err_Success)}
	if h == nil || h.store == nil || uid <= 0 {
		rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_FAIL)
		return rsp, nil
	}
	h.store.SyncBroadcastMailsForPlayer(uid)
	h.store.PruneExpiredDynamicMails(uid)

	deleted := dedupePositiveMailIDs(h.store.DeleteMails(uid))
	if len(deleted) == 0 {
		log.Printf("[MAIL] action=delete uid=%d deleted=0 result=no_deletable_mail", uid)
		rsp.ErrorCode = int32(pb.ErrorEnum_ErrorEnum_FAIL)
		return rsp, nil
	}
	rsp.MailIDs = deleted
	log.Printf("[MAIL] action=delete uid=%d deleted=%v count=%d result=ok", uid, deleted, len(deleted))
	return rsp, nil
}

// HandleMails handles CmdID 11000 Mails list retrieval via BuildMailsRsp.
func (h *MailHandler) HandleMails(uid int32) (*pb.MailsRsp, error) {
	if h == nil {
		return &pb.MailsRsp{
			ErrorCode: int32(pb.Err_Success),
			Mails:     []*pb.MailInfoItem{},
		}, nil
	}
	return BuildMailsRsp(h.store, uid)
}

// BuildMailsRsp syncs eligible retroactive broadcast mails, reads persisted player mails
// from Store, and builds Mails_S2C (CmdID 11000) / MailPush_S2C (CmdID 11004 via BuildMailPush).
func BuildMailsRsp(s *storage.Store, uid int32) (*pb.MailsRsp, error) {
	rsp := &pb.MailsRsp{
		ErrorCode: int32(pb.Err_Success),
		Mails:     []*pb.MailInfoItem{},
	}
	if s == nil || uid <= 0 {
		return rsp, nil
	}
	s.SyncBroadcastMailsForPlayer(uid)

	mails, ok := s.MailSnapshot(uid)
	if !ok || len(mails) == 0 {
		return rsp, nil
	}
	cfg := config.GetConfigManager()
	items := make([]*pb.MailInfoItem, 0, len(mails))
	for _, m := range mails {
		if m == nil || m.ID <= 0 {
			continue
		}
		var rewards []*pb.Reward
		for _, rw := range m.Rewards {
			if rw == nil || rw.ID <= 0 || rw.Count <= 0 {
				continue
			}
			r := &pb.Reward{
				DefId: proto.Int32(rw.ID),
				Count: proto.Int32(rw.Count),
			}
			if cfg != nil {
				if show, hasShow := cfg.GetItemShow(rw.ID); hasShow && show != nil {
					r.Type = proto.Int32(show.Type)
					r.Quality = proto.Int32(show.Quality)
				}
			}
			rewards = append(rewards, r)
		}
		items = append(items, &pb.MailInfoItem{
			ID:      m.ID,
			Type:    m.Type,
			MailID:  m.MailID,
			Time:    m.Time,
			Status:  m.Status,
			Rewards: rewards,
			Start:   m.Start,
			Receive: m.Receive,
			Params:  gmMailParams(m),
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].ID < items[j].ID })
	rsp.Mails = items
	return rsp, nil
}

func dedupePositiveMailIDs(ids []int32) []int32 {
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int32]struct{}, len(ids))
	out := make([]int32, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

func formatPbRewardsLogSummary(rewards []*pb.Reward) string {
	if len(rewards) == 0 {
		return "none"
	}
	var b strings.Builder
	wrote := 0
	for _, rw := range rewards {
		if rw == nil || rw.GetDefId() <= 0 || rw.GetCount() <= 0 {
			continue
		}
		if wrote > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d:%d", rw.GetDefId(), rw.GetCount())
		wrote++
	}
	if wrote == 0 {
		return "none"
	}
	return b.String()
}

func gmMailParams(mail *model.PlayerMail) []pb.MailParam {
	if mail == nil {
		return nil
	}
	if mail.Title == "" && mail.Content == "" && mail.From == "" {
		return nil
	}
	if mail.Title != "" {
		return []pb.MailParam{
			{Title: "title", Value: mail.Title},
			{Title: "content", Value: mail.Content},
			{Title: "from", Value: mail.From},
		}
	}
	var params []pb.MailParam
	if mail.Content != "" {
		params = append(params, pb.MailParam{Title: "content", Value: mail.Content})
	}
	if mail.From != "" {
		params = append(params, pb.MailParam{Title: "from", Value: mail.From})
	}
	return params
}
