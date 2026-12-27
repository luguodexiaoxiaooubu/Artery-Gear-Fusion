package network

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"server/config"
	"server/gm"
	"server/storage"
)

//go:embed self_mail.html
var selfMailHTML []byte

const (
	selfMailDefaultSiteTitle     = "AGFNEW 指挥官自助邮件站"
	selfMailDefaultMaxItems      = 20
	selfMailDefaultMaxAmount     = int32(999999)
	selfMailDefaultMaxPerMinute  = 20
	selfMailDefaultMaxMailbox    = 80
	selfMailDefaultMaxFailPerMin = 30
	selfMailFailBurstCap         = 15
	selfMailFailDedupWindow      = 3 * time.Second
	selfMailDefaultExpiresDays   = int32(30)
	selfMailDefaultTitle         = "自助补给邮件"
	selfMailDefaultContent       = "通过指挥官自助邮件站发送的物资补给，请及时在游戏内邮箱领取。"
	selfMailSenderName           = "自助补给站"
	selfMailMaxBodyBytes         = 16 * 1024
	selfMailMaxTitleRunes        = 40
	selfMailMaxContentRunes      = 200
	selfMailSendWindow           = time.Minute
	selfMailNotifyTimeout        = 2 * time.Second
)

// SelfMailOptions wires optional runtime integrations (icon archive, audit file, live TCP mail push).
type SelfMailOptions struct {
	IconDir    string
	AuditPath  string
	NotifyMail func(context.Context, int32) gm.DeliveryResult
}

type selfMailFailBucket struct {
	tokens        float64
	lastRefill    time.Time
	lastFailInput string
	lastFailAt    time.Time
}

type selfMailState struct {
	mu      sync.Mutex
	opts    SelfMailOptions
	catalog *gm.SelfMailCatalog
	uidSend map[int32][]time.Time
	ipSend  map[string][]time.Time
	ipFail  map[string]*selfMailFailBucket
	auditMu sync.Mutex
}

type selfMailConfig struct {
	Enabled             bool
	SiteTitle           string
	MaxItems            int
	MaxAmount           int32
	MaxPerMinute        int
	MaxIPPerMinute      int
	MaxFailPerMinute    int
	MaxMailboxUnclaimed int
	ExpiresDays         int32
}

type selfMailPresetItemSpec struct {
	ID    int32
	Count int32
}

type selfMailPresetSpec struct {
	Key         string
	Name        string
	Description string
	Items       []selfMailPresetItemSpec
}

var selfMailPresetSpecs = []selfMailPresetSpec{
	{Key: "crystal", Name: "锻素结晶", Description: "常用抽卡与兑换资源", Items: []selfMailPresetItemSpec{{ID: 1002, Count: 10000}}},
	{Key: "pure_crystal", Name: "锻素纯体", Description: "稀有高阶结晶资源", Items: []selfMailPresetItemSpec{{ID: 1003, Count: 1000}}},
	{Key: "sp_ticket", Name: "精英招募十连", Description: "特殊任用许可 × 10", Items: []selfMailPresetItemSpec{{ID: 1020, Count: 10}}},
	{Key: "reg_ticket", Name: "常规招募十连", Description: "常规任用许可 × 10", Items: []selfMailPresetItemSpec{{ID: 1018, Count: 10}}},
	{Key: "gold", Name: "作战资金", Description: "资金 × 500,000", Items: []selfMailPresetItemSpec{{ID: 1001, Count: 500000}}},
	{Key: "energy", Name: "备用能源", Description: "体力补充 × 20", Items: []selfMailPresetItemSpec{{ID: 60000030, Count: 20}}},
	{Key: "equip_chips", Name: "强化晶片组", Description: "高级装备/元件晶片各 50", Items: []selfMailPresetItemSpec{{ID: 60000382, Count: 50}, {ID: 60000392, Count: 50}}},
	{Key: "upgrade_mats", Name: "进阶素材组", Description: "机械组件/赤磷源晶体各 20", Items: []selfMailPresetItemSpec{{ID: 60000173, Count: 20}, {ID: 60000153, Count: 20}}},
	{Key: "skip_ticket", Name: "跳过凭证", Description: "监禁之城跳过券 × 50", Items: []selfMailPresetItemSpec{{ID: 1603, Count: 50}}},
}

type selfMailPresetItemView struct {
	ID      int32  `json:"id"`
	Name    string `json:"name"`
	Count   int32  `json:"count"`
	IconURL string `json:"iconUrl,omitempty"`
	Quality int32  `json:"quality"`
}

type selfMailPresetView struct {
	Key         string                   `json:"key"`
	Name        string                   `json:"name"`
	Description string                   `json:"description"`
	Items       []selfMailPresetItemView `json:"items"`
}

type selfMailSendItemReq struct {
	ID    int32 `json:"id"`
	Count int32 `json:"count"`
}

type selfMailLookupReq struct {
	AccountOrUID string `json:"accountOrUid"`
}

type selfMailSendReq struct {
	AccountOrUID string                `json:"accountOrUid"`
	Nickname     string                `json:"nickname,omitempty"` // Legacy optional field; ignored so cached pages remain compatible.
	Title        string                `json:"title"`
	Content      string                `json:"content"`
	RequestID    string                `json:"requestId"`
	Items        []selfMailSendItemReq `json:"items"`
}

type selfMailAuditRecord struct {
	Time          string                `json:"time"`
	IP            string                `json:"ip"`
	AccountInput  string                `json:"accountInput"`
	UID           int32                 `json:"uid,omitempty"`
	Nickname      string                `json:"nickname,omitempty"`
	RequestID     string                `json:"requestId,omitempty"`
	MailID        int32                 `json:"mailId,omitempty"`
	Title         string                `json:"title,omitempty"`
	Items         []selfMailSendItemReq `json:"items,omitempty"`
	Replayed      bool                  `json:"replayed,omitempty"`
	DeliveredLive bool                  `json:"deliveredLive,omitempty"`
	Outcome       string                `json:"outcome"`
	Detail        string                `json:"detail,omitempty"`
}

// SetSelfMailOptions configures optional runtime hooks for the self-service mail portal.
func (g *HTTPGateway) SetSelfMailOptions(opts SelfMailOptions) {
	if g == nil {
		return
	}
	g.selfMail.mu.Lock()
	g.selfMail.opts = opts
	if g.selfMail.catalog == nil {
		g.selfMail.catalog = gm.NewSelfMailCatalog(opts.IconDir)
	} else {
		g.selfMail.catalog.SetIconDir(opts.IconDir)
	}
	g.selfMail.mu.Unlock()
}

func (g *HTTPGateway) ensureSelfMailCatalog() *gm.SelfMailCatalog {
	g.selfMail.mu.Lock()
	defer g.selfMail.mu.Unlock()
	if g.selfMail.catalog == nil {
		g.selfMail.catalog = gm.NewSelfMailCatalog(g.selfMail.opts.IconDir)
	}
	return g.selfMail.catalog
}

func selfMailRuntimeConfig() selfMailConfig {
	cfg := selfMailConfig{
		Enabled:             isSelfMailEnvTruthy(os.Getenv("AGF_SELF_MAIL_ENABLED")),
		SiteTitle:           strings.TrimSpace(os.Getenv("AGF_SELF_MAIL_SITE_TITLE")),
		MaxItems:            selfMailDefaultMaxItems,
		MaxAmount:           selfMailDefaultMaxAmount,
		MaxPerMinute:        selfMailDefaultMaxPerMinute,
		MaxFailPerMinute:    selfMailDefaultMaxFailPerMin,
		MaxMailboxUnclaimed: selfMailDefaultMaxMailbox,
		ExpiresDays:         selfMailDefaultExpiresDays,
	}
	if cfg.SiteTitle == "" {
		cfg.SiteTitle = selfMailDefaultSiteTitle
	}
	if v, ok := parsePositiveEnvInt("AGF_SELF_MAIL_MAX_ITEMS", 1, 50); ok {
		cfg.MaxItems = v
	}
	if v, ok := parsePositiveEnvInt("AGF_SELF_MAIL_MAX_AMOUNT", 1, 99999999); ok {
		cfg.MaxAmount = int32(v)
	}
	if v, ok := parsePositiveEnvInt("AGF_SELF_MAIL_MAX_PER_MIN", 1, 300); ok {
		cfg.MaxPerMinute = v
	}
	if v, ok := parsePositiveEnvInt("AGF_SELF_MAIL_MAX_FAIL_PER_MIN", 5, 600); ok {
		cfg.MaxFailPerMinute = v
	}
	if v, ok := parsePositiveEnvInt("AGF_SELF_MAIL_MAX_MAILBOX", 10, 500); ok {
		cfg.MaxMailboxUnclaimed = v
	}
	cfg.MaxIPPerMinute = max(60, cfg.MaxPerMinute*3)
	return cfg
}

func isSelfMailEnvTruthy(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func parsePositiveEnvInt(key string, minVal, maxVal int) (int, bool) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return 0, false
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < minVal || v > maxVal {
		return 0, false
	}
	return v, true
}

func setSelfMailSecurityHeaders(w http.ResponseWriter, isHTML bool) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if isHTML {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		w.Header().Set("Cache-Control", "no-store")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
}

func writeSelfMailJSON(w http.ResponseWriter, status int, payload any) {
	setSelfMailSecurityHeaders(w, false)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
}

func writeSelfMailError(w http.ResponseWriter, status int, msg string) {
	writeSelfMailJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

// handleSelfMail dispatches /mail and /mail/* requests. Returns 404 when AGF_SELF_MAIL_ENABLED is off.
func (g *HTTPGateway) handleSelfMail(w http.ResponseWriter, r *http.Request) {
	cfg := selfMailRuntimeConfig()
	if !cfg.Enabled {
		http.NotFound(w, r)
		return
	}

	p := r.URL.Path
	switch {
	case p == "/mail" || p == "/mail/":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			writeSelfMailError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		setSelfMailSecurityHeaders(w, true)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(selfMailHTML)
		}
	case p == "/mail/api/config":
		g.handleSelfMailConfig(w, r, cfg)
	case p == "/mail/api/items":
		g.handleSelfMailItems(w, r)
	case p == "/mail/api/lookup":
		g.handleSelfMailLookup(w, r, cfg)
	case p == "/mail/api/send":
		g.handleSelfMailSend(w, r, cfg)
	case strings.HasPrefix(p, "/mail/icons/"):
		g.ensureSelfMailCatalog().ServeIcon(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (g *HTTPGateway) handleSelfMailConfig(w http.ResponseWriter, r *http.Request, smCfg selfMailConfig) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeSelfMailError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	cfgMgr := config.GetConfigManager()
	cat := g.ensureSelfMailCatalog()
	categories := cat.Categories(cfgMgr, g.store)

	presets := make([]selfMailPresetView, 0, len(selfMailPresetSpecs))
	for _, spec := range selfMailPresetSpecs {
		viewItems := make([]selfMailPresetItemView, 0, len(spec.Items))
		valid := true
		for _, it := range spec.Items {
			if g.store == nil || !g.store.IsGMMailAttachmentID(it.ID, cfgMgr) {
				valid = false
				break
			}
			count := it.Count
			if count > smCfg.MaxAmount {
				count = smCfg.MaxAmount
			}
			info, ok := cat.LookupByID(cfgMgr, g.store, it.ID)
			name := info.Name
			if !ok || strings.TrimSpace(name) == "" {
				name = fmt.Sprintf("道具 #%d", it.ID)
			}
			viewItems = append(viewItems, selfMailPresetItemView{
				ID:      it.ID,
				Name:    name,
				Count:   count,
				IconURL: info.IconURL,
				Quality: info.Quality,
			})
		}
		if valid && len(viewItems) > 0 {
			presets = append(presets, selfMailPresetView{
				Key:         spec.Key,
				Name:        spec.Name,
				Description: spec.Description,
				Items:       viewItems,
			})
		}
	}

	writeSelfMailJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"siteTitle":           smCfg.SiteTitle,
		"defaultTitle":        selfMailDefaultTitle,
		"defaultContent":      selfMailDefaultContent,
		"maxItems":            smCfg.MaxItems,
		"maxAmount":           smCfg.MaxAmount,
		"maxPerMinute":        smCfg.MaxPerMinute,
		"maxMailboxUnclaimed": smCfg.MaxMailboxUnclaimed,
		"expiresDays":         smCfg.ExpiresDays,
		"categories":          categories,
		"presets":             presets,
	})
}

func (g *HTTPGateway) handleSelfMailItems(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		writeSelfMailError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	q := r.URL.Query()
	search := strings.TrimSpace(q.Get("q"))
	if len(search) > 64 {
		writeSelfMailError(w, http.StatusBadRequest, "搜索关键词过长")
		return
	}
	category := strings.TrimSpace(q.Get("category"))
	offset := 0
	if raw := strings.TrimSpace(q.Get("offset")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 0 || v > 100000 {
			writeSelfMailError(w, http.StatusBadRequest, "offset 参数无效")
			return
		}
		offset = v
	}
	limit := 24
	if raw := strings.TrimSpace(q.Get("limit")); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 60 {
			writeSelfMailError(w, http.StatusBadRequest, "limit 必须在 1..60 之间")
			return
		}
		limit = v
	}

	page := g.ensureSelfMailCatalog().Query(config.GetConfigManager(), g.store, search, category, offset, limit)
	writeSelfMailJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"items":      page.Items,
		"total":      page.Total,
		"offset":     page.Offset,
		"limit":      page.Limit,
		"categories": page.Categories,
	})
}

func selfMailLookupErrorResponse(status storage.SelfMailLookupStatus) (httpStatus int, outcome string, msg string) {
	switch status {
	case storage.SelfMailLookupNoCharacter:
		return http.StatusForbidden, "recipient_no_character", "该账号已登录过，但尚未在游戏内完成创角，请先登录游戏完成创角后再使用"
	case storage.SelfMailLookupAmbiguous:
		return http.StatusConflict, "recipient_ambiguous", "匹配到多个同名角色/账号，请改用游戏内数字 UID 或角色昵称"
	default:
		return http.StatusForbidden, "recipient_not_found", "未找到对应的游戏角色，请核对游戏 UID、登录账号或角色昵称（新号需先登录完成创角）"
	}
}

func (g *HTTPGateway) handleSelfMailLookup(w http.ResponseWriter, r *http.Request, smCfg selfMailConfig) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeSelfMailError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if g.store == nil {
		writeSelfMailError(w, http.StatusServiceUnavailable, "服务存储未就绪")
		return
	}

	ip := clientIPFromRemoteAddr(r.RemoteAddr)
	now := time.Now()
	if blocked, retrySec := g.selfMail.checkIPFailBlocked(ip, now, smCfg.MaxFailPerMinute); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		g.writeSelfMailAudit(selfMailAuditRecord{IP: ip, Outcome: "rate_limited_fail", Detail: fmt.Sprintf("lookup retry=%ds", retrySec)})
		writeSelfMailError(w, http.StatusTooManyRequests, fmt.Sprintf("核验过于频繁，请 %d 秒后再试", retrySec))
		return
	}

	body, err := readHTTPBody(io.LimitReader(r.Body, selfMailMaxBodyBytes+1), r.ContentLength, selfMailMaxBodyBytes)
	if err != nil {
		writeSelfMailError(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	if len(body) > selfMailMaxBodyBytes {
		writeSelfMailError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	}

	var req selfMailLookupReq
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeSelfMailError(w, http.StatusBadRequest, "请求 JSON 格式错误")
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeSelfMailError(w, http.StatusBadRequest, "请求体只能包含单个 JSON 对象")
		return
	}

	req.AccountOrUID = strings.TrimSpace(req.AccountOrUID)
	if req.AccountOrUID == "" || len(req.AccountOrUID) > 64 {
		writeSelfMailError(w, http.StatusBadRequest, "请填写有效的游戏 UID、登录账号或角色昵称")
		return
	}

	lookup := g.store.LookupSelfMailRecipientDetailed(req.AccountOrUID)
	if lookup.Status != storage.SelfMailLookupFound {
		g.selfMail.recordIPFail(ip, req.AccountOrUID, now, smCfg.MaxFailPerMinute)
		httpStatus, outcome, errMsg := selfMailLookupErrorResponse(lookup.Status)
		g.writeSelfMailAudit(selfMailAuditRecord{
			IP: ip, AccountInput: req.AccountOrUID, Outcome: "lookup_" + outcome,
		})
		writeSelfMailError(w, httpStatus, errMsg)
		return
	}

	g.selfMail.resetIPFail(ip)
	recipient := lookup.Recipient
	displayName := recipient.Nickname
	if displayName == "" {
		displayName = recipient.AccountID
	}
	writeSelfMailJSON(w, http.StatusOK, map[string]any{
		"ok":                  true,
		"recipientUid":        recipient.UID,
		"recipientName":       displayName,
		"matchedBy":           lookup.MatchedBy,
		"unclaimedCount":      recipient.UnclaimedMails,
		"maxMailboxUnclaimed": smCfg.MaxMailboxUnclaimed,
	})
}

func (g *HTTPGateway) handleSelfMailSend(w http.ResponseWriter, r *http.Request, smCfg selfMailConfig) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeSelfMailError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if g.store == nil {
		writeSelfMailError(w, http.StatusServiceUnavailable, "服务存储未就绪")
		return
	}

	ip := clientIPFromRemoteAddr(r.RemoteAddr)
	now := time.Now()

	// Gentle token-bucket guard on failed identity verifications (short seconds cooldown, never a 5-min jail).
	if blocked, retrySec := g.selfMail.checkIPFailBlocked(ip, now, smCfg.MaxFailPerMinute); blocked {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		g.writeSelfMailAudit(selfMailAuditRecord{IP: ip, Outcome: "rate_limited_fail", Detail: fmt.Sprintf("retry=%ds", retrySec)})
		writeSelfMailError(w, http.StatusTooManyRequests, fmt.Sprintf("核验失败过于频繁，请 %d 秒后再试", retrySec))
		return
	}

	body, err := readHTTPBody(io.LimitReader(r.Body, selfMailMaxBodyBytes+1), r.ContentLength, selfMailMaxBodyBytes)
	if err != nil {
		writeSelfMailError(w, http.StatusBadRequest, "读取请求体失败")
		return
	}
	if len(body) > selfMailMaxBodyBytes {
		writeSelfMailError(w, http.StatusRequestEntityTooLarge, "请求体过大")
		return
	}

	var req selfMailSendReq
	dec := json.NewDecoder(strings.NewReader(string(body)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		writeSelfMailError(w, http.StatusBadRequest, "请求 JSON 格式错误")
		return
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		writeSelfMailError(w, http.StatusBadRequest, "请求体只能包含单个 JSON 对象")
		return
	}

	req.AccountOrUID = strings.TrimSpace(req.AccountOrUID)
	req.Nickname = strings.TrimSpace(req.Nickname)
	req.RequestID = strings.TrimSpace(req.RequestID)
	req.Title = sanitizeSelfMailText(req.Title, selfMailMaxTitleRunes, false)
	req.Content = sanitizeSelfMailText(req.Content, selfMailMaxContentRunes, true)

	if req.AccountOrUID == "" || len(req.AccountOrUID) > 64 {
		writeSelfMailError(w, http.StatusBadRequest, "请填写有效的游戏 UID、登录账号或角色昵称")
		return
	}
	if req.Title == "" {
		req.Title = selfMailDefaultTitle
	}
	if req.Content == "" {
		req.Content = selfMailDefaultContent
	}
	if req.RequestID == "" {
		req.RequestID = fmt.Sprintf("auto-%d", now.UnixNano())
	}
	if len(req.RequestID) > 64 {
		writeSelfMailError(w, http.StatusBadRequest, "requestId 长度不能超过 64 字符")
		return
	}

	cfgMgr := config.GetConfigManager()
	mergedItems, itemSummaries, itemErr := validateSelfMailItems(req.Items, g.store, cfgMgr, smCfg.MaxItems, smCfg.MaxAmount)
	if itemErr != nil {
		g.writeSelfMailAudit(selfMailAuditRecord{
			IP: ip, AccountInput: req.AccountOrUID, RequestID: req.RequestID, Outcome: "invalid_items", Detail: itemErr.Error(),
		})
		writeSelfMailError(w, http.StatusBadRequest, itemErr.Error())
		return
	}

	// Resolve recipient by login account, numeric UID, legacy FakeUID, or exact nickname.
	lookup := g.store.LookupSelfMailRecipientDetailed(req.AccountOrUID)
	if lookup.Status != storage.SelfMailLookupFound {
		g.selfMail.recordIPFail(ip, req.AccountOrUID, now, smCfg.MaxFailPerMinute)
		httpStatus, outcome, errMsg := selfMailLookupErrorResponse(lookup.Status)
		g.writeSelfMailAudit(selfMailAuditRecord{
			IP: ip, AccountInput: req.AccountOrUID, RequestID: req.RequestID, Outcome: outcome,
		})
		writeSelfMailError(w, httpStatus, errMsg)
		return
	}
	g.selfMail.resetIPFail(ip)
	recipient := lookup.Recipient

	// Mailbox unclaimed cap guard (protects player SQLite shard from unbounded growth).
	if recipient.UnclaimedMails >= smCfg.MaxMailboxUnclaimed {
		g.writeSelfMailAudit(selfMailAuditRecord{
			IP: ip, AccountInput: req.AccountOrUID, UID: recipient.UID, Nickname: recipient.Nickname,
			RequestID: req.RequestID, Outcome: "mailbox_full", Detail: fmt.Sprintf("unclaimed=%d", recipient.UnclaimedMails),
		})
		writeSelfMailError(w, http.StatusConflict, fmt.Sprintf("邮箱未领取邮件已达上限（当前 %d 封 / 上限 %d 封），请先到游戏内领取后再发送", recipient.UnclaimedMails, smCfg.MaxMailboxUnclaimed))
		return
	}

	// Per-IP and per-UID rate limits (checked before sending; replayed requestIds don't consume extra quota).
	if allowed, retrySec, reason := g.selfMail.checkSendQuota(ip, recipient.UID, now, smCfg.MaxIPPerMinute, smCfg.MaxPerMinute); !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(retrySec))
		g.writeSelfMailAudit(selfMailAuditRecord{
			IP: ip, AccountInput: req.AccountOrUID, UID: recipient.UID, Nickname: recipient.Nickname,
			RequestID: req.RequestID, Outcome: "rate_limited_" + reason, Detail: fmt.Sprintf("retry=%ds", retrySec),
		})
		writeSelfMailError(w, http.StatusTooManyRequests, fmt.Sprintf("发送过于频繁，请 %d 秒后再试（每分钟最多 %d 封）", retrySec, smCfg.MaxPerMinute))
		return
	}

	scopedReqID := fmt.Sprintf("selfmail:%d:%s", recipient.UID, req.RequestID)
	sendReq := storage.GMMailSendRequest{
		UID:         recipient.UID,
		All:         false, // Strictly single-recipient only; never broadcast.
		Title:       req.Title,
		Content:     req.Content,
		From:        selfMailSenderName,
		Reason:      "self_mail:" + ip,
		RequestID:   scopedReqID,
		Items:       mergedItems,
		ExpiresDays: smCfg.ExpiresDays,
	}

	unlockUID := g.store.LockUID(recipient.UID)
	res, replayed, sendErr := g.store.SendGMMail(sendReq, cfgMgr, nil)
	unlockUID()

	if sendErr != nil {
		status := http.StatusInternalServerError
		msg := "邮件发送失败，请稍后重试"
		switch {
		case errors.Is(sendErr, storage.ErrGMMailAttachment), errors.Is(sendErr, storage.ErrGMInvalidMutation):
			status = http.StatusBadRequest
			msg = sendErr.Error()
		case errors.Is(sendErr, storage.ErrGMRequestConflict):
			status = http.StatusConflict
			msg = "请求编号冲突，请刷新后重试"
		case errors.Is(sendErr, storage.ErrGMPlayerNotFound):
			status = http.StatusForbidden
			msg = "未找到对应的游戏角色，请核对登录账号或 UID"
		}
		g.writeSelfMailAudit(selfMailAuditRecord{
			IP: ip, AccountInput: req.AccountOrUID, UID: recipient.UID, Nickname: recipient.Nickname,
			RequestID: req.RequestID, Title: req.Title, Items: itemSummaries, Outcome: "send_error", Detail: sendErr.Error(),
		})
		writeSelfMailError(w, status, msg)
		return
	}

	remaining := smCfg.MaxPerMinute
	if !replayed {
		remaining = g.selfMail.recordSendSuccess(ip, recipient.UID, now, smCfg.MaxPerMinute)
	} else {
		remaining = g.selfMail.remainingUIDQuota(recipient.UID, now, smCfg.MaxPerMinute)
	}

	deliveredLive := false
	if !replayed {
		g.selfMail.mu.Lock()
		notifyFn := g.selfMail.opts.NotifyMail
		g.selfMail.mu.Unlock()
		if notifyFn != nil {
			notifyCtx, cancel := context.WithTimeout(r.Context(), selfMailNotifyTimeout)
			delivery := notifyFn(notifyCtx, recipient.UID)
			cancel()
			deliveredLive = delivery.Sent > 0
		}
	}

	g.writeSelfMailAudit(selfMailAuditRecord{
		IP: ip, AccountInput: req.AccountOrUID, UID: recipient.UID, Nickname: recipient.Nickname,
		RequestID: req.RequestID, MailID: res.MailID, Title: req.Title, Items: itemSummaries,
		Replayed: replayed, DeliveredLive: deliveredLive, Outcome: "ok",
	})

	unclaimedAfter := recipient.UnclaimedMails
	if !replayed {
		unclaimedAfter++
	}
	displayName := recipient.Nickname
	if displayName == "" {
		displayName = recipient.AccountID
	}
	writeSelfMailJSON(w, http.StatusOK, map[string]any{
		"ok":                 true,
		"mailId":             res.MailID,
		"replayed":           replayed,
		"recipientUid":       recipient.UID,
		"recipientName":      displayName,
		"deliveredOnline":    deliveredLive,
		"remainingPerMinute": remaining,
		"unclaimedCount":     unclaimedAfter,
		"items":              itemSummaries,
	})
}

func validateSelfMailItems(
	raw []selfMailSendItemReq,
	store *storage.Store,
	cfg *config.ConfigManager,
	maxItems int,
	maxAmount int32,
) ([]storage.GMReward, []selfMailSendItemReq, error) {
	if len(raw) == 0 {
		return nil, nil, errors.New("请至少选择 1 种补给道具")
	}
	if len(raw) > maxItems*2 {
		return nil, nil, fmt.Errorf("单封邮件最多包含 %d 种道具", maxItems)
	}
	order := make([]int32, 0, len(raw))
	totals := make(map[int32]int64, len(raw))
	for _, it := range raw {
		if it.ID <= 0 {
			return nil, nil, errors.New("道具 ID 必须为正整数")
		}
		if it.Count <= 0 {
			return nil, nil, fmt.Errorf("道具 %d 的数量必须大于 0", it.ID)
		}
		if it.Count > maxAmount {
			return nil, nil, fmt.Errorf("道具 %d 单次发送数量不能超过 %d", it.ID, maxAmount)
		}
		if !store.IsGMMailAttachmentID(it.ID, cfg) {
			return nil, nil, fmt.Errorf("道具 %d 不支持通过邮件领取（战姬/装备/猫球等请勿走邮件）", it.ID)
		}
		if _, exists := totals[it.ID]; !exists {
			order = append(order, it.ID)
		}
		totals[it.ID] += int64(it.Count)
		if totals[it.ID] > int64(maxAmount) {
			return nil, nil, fmt.Errorf("道具 %d 合并后数量超过上限 %d", it.ID, maxAmount)
		}
	}
	if len(order) > maxItems {
		return nil, nil, fmt.Errorf("单封邮件最多包含 %d 种不同道具", maxItems)
	}
	rewards := make([]storage.GMReward, 0, len(order))
	summaries := make([]selfMailSendItemReq, 0, len(order))
	for _, id := range order {
		cnt := int32(totals[id])
		rewards = append(rewards, storage.GMReward{ID: id, Count: cnt})
		summaries = append(summaries, selfMailSendItemReq{ID: id, Count: cnt})
	}
	return rewards, summaries, nil
}

func sanitizeSelfMailText(s string, maxRunes int, allowNewline bool) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	count := 0
	for _, r := range s {
		if r == '\r' || r == '\t' {
			r = ' '
		} else if r == '\n' {
			if !allowNewline {
				r = ' '
			}
		} else if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
		count++
		if count >= maxRunes {
			break
		}
	}
	out := strings.TrimSpace(b.String())
	if utf8.RuneCountInString(out) > maxRunes {
		return string([]rune(out)[:maxRunes])
	}
	return out
}

func pruneTimestamps(list []time.Time, cutoff time.Time) []time.Time {
	keep := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			keep = append(keep, ts)
		}
	}
	return keep
}

func selfMailFailBucketParams(maxFailPerMin int) (ratePerSec float64, burst float64) {
	if maxFailPerMin < 5 {
		maxFailPerMin = selfMailDefaultMaxFailPerMin
	}
	ratePerSec = float64(maxFailPerMin) / 60.0
	b := selfMailFailBurstCap
	if maxFailPerMin < b {
		b = maxFailPerMin
	}
	return ratePerSec, float64(b)
}

func (s *selfMailState) checkIPFailBlocked(ip string, now time.Time, maxFailPerMin int) (bool, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ipFail == nil {
		return false, 0
	}
	b, ok := s.ipFail[ip]
	if !ok || b == nil {
		return false, 0
	}
	ratePerSec, burst := selfMailFailBucketParams(maxFailPerMin)
	if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
		b.tokens += elapsed * ratePerSec
		if b.tokens >= burst {
			delete(s.ipFail, ip)
			return false, 0
		}
		b.lastRefill = now
	}
	if b.tokens < 1.0 {
		need := 1.0 - b.tokens
		retry := int(need/ratePerSec) + 1
		if retry < 1 {
			retry = 1
		}
		return true, retry
	}
	return false, 0
}

func (s *selfMailState) recordIPFail(ip, rawInput string, now time.Time, maxFailPerMin int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ipFail == nil {
		s.ipFail = make(map[string]*selfMailFailBucket)
	}
	ratePerSec, burst := selfMailFailBucketParams(maxFailPerMin)
	b, ok := s.ipFail[ip]
	if !ok || b == nil {
		b = &selfMailFailBucket{tokens: burst, lastRefill: now}
		s.ipFail[ip] = b
	} else if elapsed := now.Sub(b.lastRefill).Seconds(); elapsed > 0 {
		b.tokens += elapsed * ratePerSec
		if b.tokens > burst {
			b.tokens = burst
		}
		b.lastRefill = now
	}

	normInput := strings.TrimSpace(rawInput)
	// Deduplicate accidental rapid re-clicks with the exact same wrong input within 3s.
	if normInput != "" && b.lastFailInput == normInput && now.Sub(b.lastFailAt) < selfMailFailDedupWindow {
		return
	}
	b.lastFailInput = normInput
	b.lastFailAt = now
	b.tokens -= 1.0
	if b.tokens < 0 {
		b.tokens = 0
	}

	if len(s.ipFail) > 2048 {
		for k, v := range s.ipFail {
			if v == nil || now.Sub(v.lastRefill).Seconds()*ratePerSec+v.tokens >= burst {
				delete(s.ipFail, k)
			}
		}
	}
}

func (s *selfMailState) resetIPFail(ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ipFail != nil {
		delete(s.ipFail, ip)
	}
}

func (s *selfMailState) checkSendQuota(ip string, uid int32, now time.Time, maxIP, maxUID int) (bool, int, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-selfMailSendWindow)

	if s.uidSend != nil {
		recent := pruneTimestamps(s.uidSend[uid], cutoff)
		if len(recent) == 0 {
			delete(s.uidSend, uid)
		} else {
			s.uidSend[uid] = recent
			if len(recent) >= maxUID {
				retry := int(recent[0].Add(selfMailSendWindow).Sub(now).Seconds()) + 1
				if retry < 1 {
					retry = 1
				}
				return false, retry, "uid"
			}
		}
	}
	if s.ipSend != nil {
		recent := pruneTimestamps(s.ipSend[ip], cutoff)
		if len(recent) == 0 {
			delete(s.ipSend, ip)
		} else {
			s.ipSend[ip] = recent
			if len(recent) >= maxIP {
				retry := int(recent[0].Add(selfMailSendWindow).Sub(now).Seconds()) + 1
				if retry < 1 {
					retry = 1
				}
				return false, retry, "ip"
			}
		}
	}
	return true, 0, ""
}

func (s *selfMailState) recordSendSuccess(ip string, uid int32, now time.Time, maxUID int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	cutoff := now.Add(-selfMailSendWindow)
	if s.uidSend == nil {
		s.uidSend = make(map[int32][]time.Time)
	}
	if s.ipSend == nil {
		s.ipSend = make(map[string][]time.Time)
	}
	uList := append(pruneTimestamps(s.uidSend[uid], cutoff), now)
	s.uidSend[uid] = uList
	s.ipSend[ip] = append(pruneTimestamps(s.ipSend[ip], cutoff), now)
	rem := maxUID - len(uList)
	if rem < 0 {
		rem = 0
	}
	return rem
}

func (s *selfMailState) remainingUIDQuota(uid int32, now time.Time, maxUID int) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.uidSend == nil {
		return maxUID
	}
	uList := pruneTimestamps(s.uidSend[uid], now.Add(-selfMailSendWindow))
	s.uidSend[uid] = uList
	rem := maxUID - len(uList)
	if rem < 0 {
		rem = 0
	}
	return rem
}

func (g *HTTPGateway) writeSelfMailAudit(rec selfMailAuditRecord) {
	rec.Time = time.Now().In(config.CSTLocation()).Format(time.RFC3339)
	log.Printf("[SELF_MAIL] outcome=%s ip=%s account=%q uid=%d mailId=%d replayed=%v live=%v items=%d detail=%q",
		rec.Outcome, rec.IP, rec.AccountInput, rec.UID, rec.MailID, rec.Replayed, rec.DeliveredLive, len(rec.Items), rec.Detail)

	auditPath := strings.TrimSpace(os.Getenv("AGF_SELF_MAIL_AUDIT_PATH"))
	if auditPath == "" {
		g.selfMail.mu.Lock()
		auditPath = strings.TrimSpace(g.selfMail.opts.AuditPath)
		g.selfMail.mu.Unlock()
	}
	if auditPath == "" {
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	g.selfMail.auditMu.Lock()
	defer g.selfMail.auditMu.Unlock()
	if mkErr := os.MkdirAll(filepath.Dir(auditPath), 0755); mkErr != nil {
		return
	}
	f, err := os.OpenFile(auditPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	_, _ = f.Write(append(raw, '\n'))
	_ = f.Close()
}
