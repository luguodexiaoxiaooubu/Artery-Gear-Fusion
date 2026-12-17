package gm

import (
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"server/logging"
	"server/storage"
)

const (
	gmMaxCampaignIDLen   = 128
	gmMaxCampaignNoteLen = 256
)

// BroadcastMailItemView enriches a broadcast mail attachment item with display metadata.
type BroadcastMailItemView struct {
	ID      int32  `json:"id"`
	Count   int32  `json:"count"`
	Name    string `json:"name,omitempty"`
	Quality int32  `json:"quality,omitempty"`
	IconURL string `json:"iconUrl,omitempty"`
}

// BroadcastMailCampaignView represents one global broadcast mail campaign for GM management UI.
type BroadcastMailCampaignView struct {
	CampaignID         string                  `json:"campaignId"`
	SharedMailID       int32                   `json:"sharedMailId"`
	MailTemplateID     int32                   `json:"mailTemplateId,omitempty"`
	Title              string                  `json:"title"`
	Content            string                  `json:"content"`
	Sender             string                  `json:"sender"`
	Reason             string                  `json:"reason,omitempty"`
	Note               string                  `json:"note,omitempty"`
	Items              []BroadcastMailItemView `json:"items"`
	CreatedAt          int64                   `json:"createdAt"`
	ExpireAt           int64                   `json:"expireAt"`
	RetroactiveUntil   int64                   `json:"retroactiveUntil"`
	RetroactiveDays    int32                   `json:"retroactiveDays,omitempty"`
	DisableRetroactive bool                    `json:"disableRetroactive,omitempty"`
	Revoked            bool                    `json:"revoked"`
	RevokedAt          int64                   `json:"revokedAt,omitempty"`
	DeliveredCount     int                     `json:"deliveredCount"`
	Status             string                  `json:"status"`
	StatusLabel        string                  `json:"statusLabel"`
}

// BroadcastMailSendParams carries GM mail send parameters plus retroactive broadcast options.
type BroadcastMailSendParams struct {
	SendRequest          storage.GMMailSendRequest
	RetroactiveWindowSec int64
	DisableRetroactive   bool
	Note                 string
}

// BroadcastMailSendOutcome extends GMMailSendResult with the created broadcast CampaignID.
type BroadcastMailSendOutcome struct {
	storage.GMMailSendResult
	CampaignID string `json:"campaignId,omitempty"`
}

type gmRevokeCampaignRequest struct {
	CampaignID string `json:"campaignId"`
	Reason     string `json:"reason"`
}

func (s *Server) registerMailCampaigns(mux *http.ServeMux) {
	mux.HandleFunc("/api/mail/campaigns", s.handleMailCampaignsList)
	mux.HandleFunc("/api/mail/campaigns/revoke", s.handleMailCampaignRevoke)
}

func computeCampaignStatus(c BroadcastMailCampaignView, nowUnix int64) (string, string) {
	if c.Revoked {
		return "revoked", "已撤回/停止补发"
	}
	if c.ExpireAt > 0 && nowUnix >= c.ExpireAt {
		return "expired", "已过期"
	}
	if c.RetroactiveUntil <= 0 {
		return "current_only", "仅当期发放"
	}
	if nowUnix > c.RetroactiveUntil {
		return "retroactive_ended", "补发窗口已结束"
	}
	return "active", "生效补发中"
}

func (s *Server) enrichCampaignView(raw BroadcastMailCampaignView, nowUnix int64) BroadcastMailCampaignView {
	items := make([]BroadcastMailItemView, 0, len(raw.Items))
	for _, it := range raw.Items {
		if it.Name == "" {
			it.Name = resolveGMDisplayName(s.cfg, it.ID)
		}
		if it.Quality == 0 {
			it.Quality = resolveGMItemQuality(s.cfg, it.ID)
		}
		if it.IconURL == "" {
			it.IconURL = s.resolveIconURL(it.ID)
		}
		items = append(items, it)
	}
	raw.Items = items
	raw.Status, raw.StatusLabel = computeCampaignStatus(raw, nowUnix)
	return raw
}

func (s *Server) listBroadcastMailCampaigns() ([]BroadcastMailCampaignView, bool) {
	if s != nil && s.options.ListBroadcastMailCampaigns != nil {
		list := callListBroadcastCampaigns(s.options.ListBroadcastMailCampaigns)
		if list == nil {
			list = make([]BroadcastMailCampaignView, 0)
		}
		return list, true
	}
	return s.defaultListBroadcastMailCampaigns()
}

func (s *Server) revokeBroadcastMailCampaign(campaignID string) (bool, error) {
	if s != nil && s.options.RevokeBroadcastMailCampaign != nil {
		err := callRevokeBroadcastCampaign(s.options.RevokeBroadcastMailCampaign, campaignID)
		return true, err
	}
	return s.defaultRevokeBroadcastMailCampaign(campaignID)
}

func callListBroadcastCampaigns(fn func() []BroadcastMailCampaignView) (out []BroadcastMailCampaignView) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	return fn()
}

func callRevokeBroadcastCampaign(fn func(string) error, campaignID string) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("revoke broadcast mail campaign panicked")
		}
	}()
	return fn(campaignID)
}

// Default adapters wired directly to storage.Store broadcast mail campaign APIs.
func (s *Server) defaultListBroadcastMailCampaigns() ([]BroadcastMailCampaignView, bool) {
	if s == nil || s.store == nil {
		return make([]BroadcastMailCampaignView, 0), false
	}
	raw := s.store.ListBroadcastMailCampaigns()
	out := make([]BroadcastMailCampaignView, 0, len(raw))
	for _, c := range raw {
		items := make([]BroadcastMailItemView, 0, len(c.Items))
		for _, it := range c.Items {
			items = append(items, BroadcastMailItemView{
				ID:    it.ID,
				Count: it.Count,
			})
		}
		out = append(out, BroadcastMailCampaignView{
			CampaignID:         c.CampaignID,
			SharedMailID:       c.SharedMailID,
			MailTemplateID:     c.MailTemplateID,
			Title:              c.Title,
			Content:            c.Content,
			Sender:             c.Sender,
			Reason:             c.Reason,
			Note:               c.Note,
			Items:              items,
			CreatedAt:          c.CreatedAt,
			ExpireAt:           c.ExpireAt,
			RetroactiveUntil:   c.RetroactiveUntil,
			RetroactiveDays:    c.RetroactiveDays,
			DisableRetroactive: c.DisableRetroactive,
			Revoked:            c.Revoked,
			RevokedAt:          c.RevokedAt,
			DeliveredCount:     c.DeliveredCount,
		})
	}
	return out, true
}

func (s *Server) defaultRevokeBroadcastMailCampaign(campaignID string) (bool, error) {
	if s == nil || s.store == nil {
		return false, nil
	}
	return true, s.store.RevokeBroadcastMailCampaign(campaignID)
}

func (s *Server) sendBroadcastMail(
	params BroadcastMailSendParams,
	backup func() (string, error),
) (BroadcastMailSendOutcome, bool, error) {
	if s != nil && s.options.SendBroadcastMail != nil {
		return s.options.SendBroadcastMail(params, backup)
	}
	return s.defaultSendBroadcastMail(params, backup)
}

func (s *Server) defaultSendBroadcastMail(
	params BroadcastMailSendParams,
	backup func() (string, error),
) (BroadcastMailSendOutcome, bool, error) {
	opts := storage.BroadcastMailOptions{
		RetroactiveWindowSec: params.RetroactiveWindowSec,
		DisableRetroactive:   params.DisableRetroactive,
		Note:                 params.Note,
	}
	res, replayed, err := s.store.SendGMMailWithOptions(params.SendRequest, opts, s.cfg, backup)
	return BroadcastMailSendOutcome{
		GMMailSendResult: res,
		CampaignID:       res.CampaignID,
	}, replayed, err
}

func (s *Server) handleMailCampaignsList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	now := time.Now().UTC()
	nowUnix := now.Unix()
	rawList, supported := s.listBroadcastMailCampaigns()
	enriched := make([]BroadcastMailCampaignView, 0, len(rawList))
	for _, item := range rawList {
		enriched = append(enriched, s.enrichCampaignView(item, nowUnix))
	}
	sort.SliceStable(enriched, func(i, j int) bool {
		if enriched[i].CreatedAt != enriched[j].CreatedAt {
			return enriched[i].CreatedAt > enriched[j].CreatedAt
		}
		return enriched[i].CampaignID > enriched[j].CampaignID
	})

	writeJSON(w, http.StatusOK, struct {
		Campaigns  []BroadcastMailCampaignView `json:"campaigns"`
		Supported  bool                        `json:"supported"`
		CapturedAt string                      `json:"capturedAt"`
	}{
		Campaigns:  enriched,
		Supported:  supported,
		CapturedAt: now.Format(time.RFC3339),
	})
}

func (s *Server) handleMailCampaignRevoke(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	var req gmRevokeCampaignRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	campaignID := strings.TrimSpace(req.CampaignID)
	if campaignID == "" || len(campaignID) > gmMaxCampaignIDLen {
		writeError(w, http.StatusBadRequest, "campaignId 无效")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len(reason) > gmReasonLimit {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("撤回原因不能为空且不得超过 %d 字节", gmReasonLimit))
		return
	}

	const action = "mail.campaign.revoke"
	details := map[string]any{
		"campaignId": campaignID,
		"reason":     reason,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	supported, revokeErr := s.revokeBroadcastMailCampaign(campaignID)
	if !supported {
		details["error"] = "broadcast mail campaign revoke unsupported"
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusServiceUnavailable, "当前服务未启用群发邮件活动撤回功能")
		return
	}
	if revokeErr != nil {
		details["error"] = revokeErr.Error()
		_ = s.auditAction(action, 0, "failure", details)
		lower := strings.ToLower(revokeErr.Error())
		switch {
		case errors.Is(revokeErr, storage.ErrBroadcastCampaignNotFound),
			strings.Contains(lower, "not found"),
			strings.Contains(revokeErr.Error(), "不存在"):
			writeError(w, http.StatusNotFound, "指定的群发邮件活动不存在")
		case errors.Is(revokeErr, storage.ErrGMInvalidMutation),
			strings.Contains(lower, "invalid"),
			strings.Contains(lower, "empty"):
			writeError(w, http.StatusBadRequest, revokeErr.Error())
		default:
			writeError(w, http.StatusInternalServerError, "撤回群发邮件活动失败")
		}
		return
	}

	logging.LogAudit("action=%s campaignId=%s reason=%q", action, campaignID, reason)
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	writeJSON(w, http.StatusOK, struct {
		Revoked    bool   `json:"revoked"`
		CampaignID string `json:"campaignId"`
	}{
		Revoked:    true,
		CampaignID: campaignID,
	})
}
