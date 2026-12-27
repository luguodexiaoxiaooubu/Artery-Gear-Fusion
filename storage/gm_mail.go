package storage

import (
	"errors"
	"fmt"
	"log"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/config"
	"server/model"
	"server/pb"
)

const (
	gmDefaultMailExpiryDays = int32(30)
	gmMaxMailExpiryDays     = int32(3650)
	maxInt32Value           = int64(1<<31 - 1)
)

var ErrGMMailAttachment = errors.New("GM 邮件附件不属于当前可领取范围")

type GMMailSendRequest struct {
	UID         int32
	All         bool
	Title       string
	Content     string
	From        string
	Reason      string
	RequestID   string
	Items       []GMReward
	ExpiresDays int32
}

type GMMailSendResult struct {
	Recipients int    `json:"recipients"`
	MailID     int32  `json:"mailId"`
	CampaignID string `json:"campaignId,omitempty"`
	BackupDir  string `json:"-"`
}

// NormalizeGMMailItems 只允许当前 11002 领奖内核可真实处理的货币与普通背包道具。
// 战姬、装备、猫球、家具等实体域不得伪装成 playerItems 附件。
func (s *Store) NormalizeGMMailItems(items []GMReward, cfg *config.ConfigManager) ([]GMReward, error) {
	normalized, err := NormalizeGMRewardItems(items, true)
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, ErrGMInvalidMutation
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	for _, item := range normalized {
		if !s.IsGMMailAttachmentID(item.ID, cfg) {
			return nil, fmt.Errorf("%w：%d", ErrGMMailAttachment, item.ID)
		}
	}
	return normalized, nil
}

// IsGMMailAttachmentID 与 ClaimMailsAndGrantRewards 的当前真实领奖能力同口径。
func (s *Store) IsGMMailAttachmentID(defID int32, cfg *config.ConfigManager) bool {
	if defID <= 0 {
		return false
	}
	if pb.IsCurrencyDataID(defID) {
		return true
	}
	if cfg == nil {
		cfg = config.GetConfigManager()
	}
	if cfg == nil {
		return false
	}
	_, ok := cfg.GetItemList(defID)
	return ok
}

// SendGMMail 在一个 Store 写锁事务中投递单人或全服邮件。
// all=true 时，beforeCommit 必须在任何邮件写入前完成全库热备份，并自动创建默认
// 30 天（上限不超过邮件有效期）的持久群发活动，供新注册玩家自动追溯领取。
func (s *Store) SendGMMail(
	req GMMailSendRequest,
	cfg *config.ConfigManager,
	beforeCommit func() (string, error),
) (GMMailSendResult, bool, error) {
	return s.SendGMMailWithOptions(req, BroadcastMailOptions{}, cfg, beforeCommit)
}

// SendGMMailWithOptions 投递单人或全服邮件，并允许配置全服邮件的新玩家追溯补发窗口。
// all=true 时，beforeCommit 必须在任何邮件写入前完成全库热备份。
func (s *Store) SendGMMailWithOptions(
	req GMMailSendRequest,
	opts BroadcastMailOptions,
	cfg *config.ConfigManager,
	beforeCommit func() (string, error),
) (GMMailSendResult, bool, error) {
	var empty GMMailSendResult
	if s == nil {
		return empty, false, ErrGMInvalidMutation
	}
	req.Title = strings.TrimSpace(req.Title)
	req.Content = strings.TrimSpace(req.Content)
	req.From = strings.TrimSpace(req.From)
	if req.From == "" {
		req.From = "GM"
	}
	req.Reason = strings.TrimSpace(req.Reason)
	req.RequestID = strings.TrimSpace(req.RequestID)
	opts.Note = strings.TrimSpace(opts.Note)
	if req.Title == "" || req.Content == "" || req.Reason == "" || req.RequestID == "" {
		return empty, false, fmt.Errorf("%w：title、content、reason 和 requestId 不能为空", ErrGMInvalidMutation)
	}
	if len(opts.Note) > maxBroadcastNoteBytes {
		return empty, false, fmt.Errorf("%w：note 不得超过 %d 字节", ErrGMInvalidMutation, maxBroadcastNoteBytes)
	}
	if opts.MailTemplateID < 0 {
		return empty, false, fmt.Errorf("%w：mailTemplateId 不能为负数", ErrGMInvalidMutation)
	}
	if opts.MailTemplateID > 0 {
		checkCfg := cfg
		if checkCfg == nil {
			checkCfg = config.GetConfigManager()
		}
		if checkCfg != nil && checkCfg.IsLoaded() {
			if _, ok := checkCfg.GetMail(opts.MailTemplateID); !ok {
				return empty, false, fmt.Errorf("%w：mailTemplateId %d 不存在于 MailData_Xls", ErrGMInvalidMutation, opts.MailTemplateID)
			}
		}
	}
	if !opts.DisableRetroactive {
		if opts.RetroactiveWindowSec < 0 {
			return empty, false, fmt.Errorf("%w：retroactiveWindowSec 不能为负数", ErrGMInvalidMutation)
		}
		if opts.RetroactiveWindowSec > int64(MaxBroadcastRetroactiveDays)*86400 {
			return empty, false, fmt.Errorf("%w：retroactiveWindowSec 超过最大允许范围", ErrGMInvalidMutation)
		}
	}
	if req.All {
		if req.UID != 0 {
			return empty, false, fmt.Errorf("%w：全服发信不能同时指定 uid", ErrGMInvalidMutation)
		}
	} else if req.UID <= 0 {
		return empty, false, fmt.Errorf("%w：单人发信必须指定 uid", ErrGMInvalidMutation)
	}
	if req.ExpiresDays == 0 {
		req.ExpiresDays = gmDefaultMailExpiryDays
	}
	if req.ExpiresDays < 1 || req.ExpiresDays > gmMaxMailExpiryDays {
		return empty, false, fmt.Errorf("%w：expiresDays 必须在 1..%d", ErrGMInvalidMutation, gmMaxMailExpiryDays)
	}
	items, err := s.NormalizeGMMailItems(req.Items, cfg)
	if err != nil {
		return empty, false, err
	}

	fingerprint := gmFingerprint(
		"mail",
		strconv.FormatBool(req.All),
		strconv.Itoa(int(req.UID)),
		req.Title,
		req.Content,
		req.From,
		req.Reason,
		req.RequestID,
		strconv.Itoa(int(req.ExpiresDays)),
		gmItemsFingerprint(items),
		strconv.FormatInt(opts.RetroactiveWindowSec, 10),
		strconv.FormatBool(opts.DisableRetroactive),
		opts.Note,
		strconv.Itoa(int(opts.MailTemplateID)),
	)

	s.gmMu.Lock()
	defer s.gmMu.Unlock()
	key := "mail:" + req.RequestID
	if receipt, ok, lookupErr := s.lookupGMReceiptLocked(key, fingerprint); lookupErr != nil {
		return empty, false, lookupErr
	} else if ok {
		return receipt.Mail, true, nil
	}

	expiryDelta := int64(req.ExpiresDays) * 86400

	if !req.All {
		return s.sendSingleGMMailLocked(req, opts, items, expiryDelta, key, fingerprint)
	}
	return s.sendBroadcastGMMailLocked(req, opts, items, expiryDelta, key, fingerprint, beforeCommit)
}

func (s *Store) sendSingleGMMailLocked(
	req GMMailSendRequest,
	opts BroadcastMailOptions,
	items []GMReward,
	expiryDelta int64,
	receiptKey, fingerprint string,
) (GMMailSendResult, bool, error) {
	var empty GMMailSendResult
	recipients := s.gmMailRecipients(false, req.UID)
	if len(recipients) == 0 {
		return empty, false, ErrGMPlayerNotFound
	}
	now := s.mailBroadcastNow()
	if now > maxInt32Value-expiryDelta {
		return empty, false, fmt.Errorf("%w：邮件过期时间溢出", ErrGMInvalidMutation)
	}
	var minFloor int32
	if st := s.broadcastState(); st != nil {
		st.mu.Lock()
		if err := st.ensureLoadedLocked(dbPathFor(snapshotFile())); err == nil {
			minFloor = st.maxSharedMailIDLocked()
		}
		st.mu.Unlock()
	}
	mail := &model.PlayerMail{
		Type:    model.PlayerMailTypeGM,
		MailID:  opts.MailTemplateID,
		Time:    int32(now + expiryDelta),
		Status:  0,
		Start:   int32(now),
		Receive: 0,
		Rewards: gmMailItemsAsPlayerItems(items),
		Title:   req.Title,
		Content: req.Content,
		From:    req.From,
	}

	s.mu.Lock()
	if s.players[req.UID] == nil {
		s.mu.Unlock()
		return empty, false, ErrGMPlayerNotFound
	}
	var err error
	mail.ID, err = s.nextGMSharedMailIDWithFloorLocked(now, minFloor)
	if err != nil {
		s.mu.Unlock()
		return empty, false, err
	}
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	s.playerMails[req.UID] = append(s.playerMails[req.UID], clonePlayerMail(mail))
	s.enforceMailboxGovernanceLocked(req.UID, now)
	s.markPlayerDirtyLocked(req.UID)
	s.saveDirtyLocked()
	s.mu.Unlock()

	result := GMMailSendResult{
		Recipients: 1,
		MailID:     mail.ID,
	}
	s.rememberGMReceiptLocked(receiptKey, gmReceipt{
		Kind: "mail", Fingerprint: fingerprint, Mail: result, CreatedAt: time.Now(),
	})
	log.Printf("[MAIL] [GM-MAIL] [ECONOMY] action=send_single uid=%d mailId=%d title=%q items=%s expireAt=%d reason=%q result=ok",
		req.UID, mail.ID, req.Title, formatGMRewardsLogSummary(items), mail.Time, req.Reason)
	return result, false, nil
}

func (s *Store) sendBroadcastGMMailLocked(
	req GMMailSendRequest,
	opts BroadcastMailOptions,
	items []GMReward,
	expiryDelta int64,
	receiptKey, fingerprint string,
	beforeCommit func() (string, error),
) (GMMailSendResult, bool, error) {
	var empty GMMailSendResult
	dbPath := dbPathFor(snapshotFile())
	st := s.broadcastState()

	// Check cross-restart persisted campaign idempotency before running hot backup.
	st.mu.Lock()
	if err := st.ensureLoadedLocked(dbPath); err != nil {
		st.mu.Unlock()
		return empty, false, fmt.Errorf("加载群发邮件活动失败：%w", err)
	}
	if existing := st.findCampaignByRequestIDLocked(req.RequestID); existing != nil {
		if !broadcastCampaignMatchesRequest(existing, req, opts, items, expiryDelta) {
			st.mu.Unlock()
			return empty, false, ErrGMRequestConflict
		}
		result := GMMailSendResult{
			Recipients: existing.DeliveredCount,
			MailID:     existing.SharedMailID,
			CampaignID: existing.CampaignID,
		}
		st.mu.Unlock()
		s.rememberGMReceiptLocked(receiptKey, gmReceipt{
			Kind: "mail", Fingerprint: fingerprint, Mail: result, CreatedAt: time.Now(),
		})
		return result, true, nil
	}
	st.mu.Unlock()

	initialRecipients := s.gmMailRecipients(true, 0)
	if len(initialRecipients) == 0 && opts.DisableRetroactive {
		return empty, false, ErrGMPlayerNotFound
	}

	if beforeCommit == nil {
		return empty, false, fmt.Errorf("%w：全服发信缺少备份入口", ErrGMInvalidMutation)
	}
	backupDir, err := beforeCommit()
	if err != nil {
		return empty, false, fmt.Errorf("全服发信热备份失败：%w", err)
	}
	if strings.TrimSpace(backupDir) == "" {
		return empty, false, errors.New("全服发信热备份未返回目录")
	}

	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.ensureLoadedLocked(dbPath); err != nil {
		return empty, false, fmt.Errorf("加载群发邮件活动失败：%w", err)
	}
	now := st.nowLocked()
	if now > maxInt32Value-expiryDelta {
		return empty, false, fmt.Errorf("%w：邮件过期时间溢出", ErrGMInvalidMutation)
	}
	minFloor := st.maxSharedMailIDLocked()

	s.mu.Lock()
	liveRecipients := make([]int32, 0, len(s.players))
	for uid, player := range s.players {
		if player != nil {
			liveRecipients = append(liveRecipients, uid)
		}
	}
	sort.Slice(liveRecipients, func(i, j int) bool { return liveRecipients[i] < liveRecipients[j] })
	if len(liveRecipients) == 0 && opts.DisableRetroactive {
		s.mu.Unlock()
		return empty, false, ErrGMPlayerNotFound
	}
	sharedMailID, err := s.nextGMSharedMailIDWithFloorLocked(now, minFloor)
	s.mu.Unlock()
	if err != nil {
		return empty, false, err
	}

	expireAt := now + expiryDelta
	windowSec := computeRetroactiveWindowSec(expiryDelta, opts)
	retroactiveUntil := int64(0)
	retroactiveDays := int32(0)
	if !opts.DisableRetroactive && windowSec > 0 {
		retroactiveUntil = now + windowSec
		retroactiveDays = int32((windowSec + 86399) / 86400)
	}

	campaignItems := make([]GMReward, len(items))
	copy(campaignItems, items)
	campaign := &BroadcastMailCampaign{
		CampaignID:           generateBroadcastCampaignID(now, sharedMailID),
		RequestID:            req.RequestID,
		SharedMailID:         sharedMailID,
		MailTemplateID:       opts.MailTemplateID,
		Title:                req.Title,
		Content:              req.Content,
		Sender:               req.From,
		Reason:               req.Reason,
		Note:                 opts.Note,
		Items:                campaignItems,
		CreatedAt:            now,
		ExpireAt:             expireAt,
		RetroactiveUntil:     retroactiveUntil,
		MaxDeliverableAgeSec: windowSec,
		RetroactiveDays:      retroactiveDays,
		DisableRetroactive:   opts.DisableRetroactive,
		DeliveredCount:       len(liveRecipients),
	}

	deliveries := make([]broadcastDeliveryRecord, 0, len(liveRecipients))
	for _, uid := range liveRecipients {
		deliveries = append(deliveries, broadcastDeliveryRecord{
			uid:         uid,
			campaignID:  campaign.CampaignID,
			mailID:      sharedMailID,
			deliveredAt: now,
		})
	}
	if err := persistBroadcastCampaignAndDeliveries(dbPath, []*BroadcastMailCampaign{campaign}, deliveries); err != nil {
		log.Printf("[ERROR] [MAIL] [GM-MAIL] action=send_broadcast_persist campaign=%s mailId=%d err=%v",
			campaign.CampaignID, sharedMailID, err)
		return empty, false, fmt.Errorf("持久化全服邮件活动失败：%w", err)
	}

	mail := &model.PlayerMail{
		ID:      sharedMailID,
		Type:    model.PlayerMailTypeGM,
		MailID:  opts.MailTemplateID,
		Time:    int32(expireAt),
		Status:  0,
		Start:   int32(now),
		Receive: 0,
		Rewards: gmMailItemsAsPlayerItems(items),
		Title:   req.Title,
		Content: req.Content,
		From:    req.From,
	}

	s.mu.Lock()
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	delivered := 0
	for _, uid := range liveRecipients {
		if s.players[uid] == nil {
			continue
		}
		s.playerMails[uid] = append(s.playerMails[uid], clonePlayerMail(mail))
		s.enforceMailboxGovernanceLocked(uid, now)
		s.markPlayerDirtyLocked(uid)
		delivered++
	}
	if delivered > 0 {
		s.saveDirtyLocked()
	}
	s.mu.Unlock()

	campaign.DeliveredCount = delivered
	st.campaigns[campaign.CampaignID] = campaign
	for _, uid := range liveRecipients {
		st.markDeliveredLocked(uid, campaign.CampaignID, sharedMailID)
	}

	result := GMMailSendResult{
		Recipients: delivered,
		MailID:     sharedMailID,
		CampaignID: campaign.CampaignID,
		BackupDir:  backupDir,
	}
	s.rememberGMReceiptLocked(receiptKey, gmReceipt{
		Kind: "mail", Fingerprint: fingerprint, Mail: result, CreatedAt: time.Now(),
	})
	log.Printf("[MAIL] [GM-MAIL] [ECONOMY] action=send_broadcast campaign=%s mailId=%d recipients=%d title=%q items=%s retroactiveUntil=%d expireAt=%d disableRetroactive=%v reason=%q result=ok",
		campaign.CampaignID, sharedMailID, delivered, req.Title, formatGMRewardsLogSummary(items),
		campaign.RetroactiveUntil, campaign.ExpireAt, campaign.DisableRetroactive, req.Reason)
	return result, false, nil
}

func (s *Store) gmMailRecipients(all bool, uid int32) []int32 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if !all {
		if s.players[uid] == nil {
			return nil
		}
		return []int32{uid}
	}
	recipients := make([]int32, 0, len(s.players))
	for candidate, player := range s.players {
		if player != nil {
			recipients = append(recipients, candidate)
		}
	}
	sort.Slice(recipients, func(i, j int) bool { return recipients[i] < recipients[j] })
	return recipients
}

func (s *Store) nextGMSharedMailIDWithFloorLocked(now int64, minFloor int32) (int32, error) {
	candidate := int64(s.nextGMMailID)
	if int64(minFloor) > candidate {
		candidate = int64(minFloor)
	}
	for _, mails := range s.playerMails {
		for _, mail := range mails {
			if mail != nil && int64(mail.ID) > candidate {
				candidate = int64(mail.ID)
			}
		}
	}
	if candidate < now {
		candidate = now
	} else {
		candidate++
	}
	if candidate <= 0 || candidate > maxInt32Value {
		return 0, errors.New("GM 邮件实例 ID 已耗尽")
	}
	s.nextGMMailID = int32(candidate)
	return s.nextGMMailID, nil
}

func gmMailItemsAsPlayerItems(items []GMReward) []*model.PlayerItem {
	out := make([]*model.PlayerItem, 0, len(items))
	for _, item := range items {
		out = append(out, &model.PlayerItem{ID: item.ID, Count: item.Count})
	}
	return out
}

func clonePlayerMail(mail *model.PlayerMail) *model.PlayerMail {
	if mail == nil {
		return nil
	}
	copyMail := *mail
	copyMail.Rewards = make([]*model.PlayerItem, 0, len(mail.Rewards))
	for _, item := range mail.Rewards {
		if item == nil {
			continue
		}
		itemCopy := *item
		copyMail.Rewards = append(copyMail.Rewards, &itemCopy)
	}
	return &copyMail
}

func gmMailIsDynamic(mail *model.PlayerMail) bool {
	if mail == nil {
		return false
	}
	return strings.TrimSpace(mail.Title) != "" ||
		strings.TrimSpace(mail.Content) != "" ||
		strings.TrimSpace(mail.From) != ""
}

func gmMailExpiredAt(mail *model.PlayerMail, now int64) bool {
	return gmMailIsDynamic(mail) && mail.Time > 0 && now >= int64(mail.Time)
}

func gmMailVisibleAt(mail *model.PlayerMail, now int64) bool {
	return mail != nil && !gmMailExpiredAt(mail, now)
}

// SelfMailRecipientInfo summarizes a verified player recipient for the self-service mail portal.
type SelfMailRecipientInfo struct {
	UID            int32
	FakeUID        string
	AccountID      string
	Nickname       string
	TotalMails     int
	UnclaimedMails int
}

// SelfMailLookupStatus classifies the outcome of resolving a self-service mail recipient.
type SelfMailLookupStatus int

const (
	SelfMailLookupNotFound SelfMailLookupStatus = iota
	SelfMailLookupFound
	SelfMailLookupNoCharacter
	SelfMailLookupAmbiguous
)

// SelfMailLookupResult is the structured result of LookupSelfMailRecipientDetailed.
type SelfMailLookupResult struct {
	Recipient SelfMailRecipientInfo
	Status    SelfMailLookupStatus
	MatchedBy string
}

// normalizeSelfMailInput trims spaces, removes invisible copy/paste characters
// (zero-width spaces / BOM), and converts full-width ASCII digits/letters/underscore to half-width.
func normalizeSelfMailInput(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range raw {
		switch r {
		case '\u200b', '\u200c', '\u200d', '\ufeff':
			continue
		}
		if r >= 0xFF10 && r <= 0xFF19 { // full-width 0-9
			r = '0' + (r - 0xFF10)
		} else if r >= 0xFF21 && r <= 0xFF3A { // full-width A-Z
			r = 'A' + (r - 0xFF21)
		} else if r >= 0xFF41 && r <= 0xFF5A { // full-width a-z
			r = 'a' + (r - 0xFF41)
		} else if r == 0xFF3F { // full-width _
			r = '_'
		}
		b.WriteRune(r)
	}
	return strings.TrimSpace(b.String())
}

// LookupSelfMailRecipient resolves a player recipient by login account, numeric UID,
// legacy 9-digit FakeUID, or exact character nickname.
// Read-only; returns ok=false when no unique created player matches.
func (s *Store) LookupSelfMailRecipient(accountOrUID string) (SelfMailRecipientInfo, bool) {
	res := s.LookupSelfMailRecipientDetailed(accountOrUID)
	return res.Recipient, res.Status == SelfMailLookupFound
}

// LookupSelfMailRecipientDetailed resolves a player recipient with explicit diagnostic status:
//  1. Exact playerByAccount[input] or canonical stripped account (e.g. "SakuraNight" or "4_SakuraNight")
//  2. Direct positive numeric UID (e.g. "100001")
//  3. Legacy 9-digit (or leading-zero-dropped 8-digit) client FakeUID (e.g. "857571351", "039313195")
//  4. Channel-prefix-stripped or case-insensitive unique match over playerByAccount
//  5. Exact in-game character nickname (playerByName)
//  6. Account-without-character check over s.accounts (SelfMailLookupNoCharacter)
func (s *Store) LookupSelfMailRecipientDetailed(accountOrUID string) SelfMailLookupResult {
	var empty SelfMailLookupResult
	if s == nil {
		return empty
	}
	input := normalizeSelfMailInput(accountOrUID)
	if input == "" {
		return empty
	}
	canonical := CanonicalAccountID(input, "")

	s.mu.RLock()
	defer s.mu.RUnlock()

	buildFound := func(player *model.Player, matchedBy string) SelfMailLookupResult {
		now := s.mailBroadcastNow()
		total, unclaimed := 0, 0
		for _, m := range s.playerMails[player.UID] {
			if !gmMailVisibleAt(m, now) {
				continue
			}
			total++
			if m.Status == 0 && m.Receive == 0 {
				unclaimed++
			}
		}
		return SelfMailLookupResult{
			Recipient: SelfMailRecipientInfo{
				UID:            player.UID,
				FakeUID:        EncodeFakeUID(player.UID),
				AccountID:      player.AccountID,
				Nickname:       strings.TrimSpace(player.Name),
				TotalMails:     total,
				UnclaimedMails: unclaimed,
			},
			Status:    SelfMailLookupFound,
			MatchedBy: matchedBy,
		}
	}

	// 1. Exact account key or channel-stripped canonical account key.
	if uid, ok := s.playerByAccount[input]; ok && uid > 0 {
		if p := s.players[uid]; p != nil {
			return buildFound(p, "account")
		}
	}
	if canonical != "" && canonical != input {
		if uid, ok := s.playerByAccount[canonical]; ok && uid > 0 {
			if p := s.players[uid]; p != nil {
				return buildFound(p, "account")
			}
		}
	}

	// 2. Numeric UID (real internal UID first, then legacy 8/9-digit client FakeUID).
	if uid64, err := strconv.ParseInt(input, 10, 32); err == nil && uid64 > 0 {
		if p := s.players[int32(uid64)]; p != nil {
			return buildFound(p, "uid")
		}
	}
	if decodedUID, ok := DecodeFakeUID(input); ok && decodedUID > 0 {
		if p := s.players[decodedUID]; p != nil {
			return buildFound(p, "legacy_fake_uid")
		}
	}

	// 3. Fallback scan over playerByAccount: strip any "<channel>_" prefix or match case-insensitively.
	matchUIDs := func(fold bool) (matchedUID int32, ambiguous bool) {
		for acctKey, uid := range s.playerByAccount {
			if uid <= 0 || s.players[uid] == nil {
				continue
			}
			cand := acctKey
			if idx := strings.IndexByte(acctKey, '_'); idx > 0 && idx+1 < len(acctKey) {
				cand = acctKey[idx+1:]
			}
			hit := false
			if !fold {
				hit = cand == input || (canonical != "" && cand == canonical)
			} else {
				hit = strings.EqualFold(acctKey, input) ||
					strings.EqualFold(cand, input) ||
					(canonical != "" && (strings.EqualFold(acctKey, canonical) || strings.EqualFold(cand, canonical)))
			}
			if !hit {
				continue
			}
			if matchedUID == 0 {
				matchedUID = uid
			} else if matchedUID != uid {
				return 0, true
			}
		}
		return matchedUID, false
	}
	if uid, amb := matchUIDs(false); amb {
		return SelfMailLookupResult{Status: SelfMailLookupAmbiguous}
	} else if uid > 0 {
		return buildFound(s.players[uid], "account")
	}
	if uid, amb := matchUIDs(true); amb {
		return SelfMailLookupResult{Status: SelfMailLookupAmbiguous}
	} else if uid > 0 {
		return buildFound(s.players[uid], "account")
	}

	// 4. Exact in-game character nickname (server-wide unique).
	if uid, ok := s.playerByName[input]; ok && uid > 0 {
		if p := s.players[uid]; p != nil {
			return buildFound(p, "nickname")
		}
	}

	// 5. Diagnostic: distinguish logged-in account without character from completely unknown input.
	if acc, ok := s.accounts[input]; ok && acc != nil {
		return SelfMailLookupResult{Status: SelfMailLookupNoCharacter}
	}
	if canonical != "" && canonical != input {
		if acc, ok := s.accounts[canonical]; ok && acc != nil {
			return SelfMailLookupResult{Status: SelfMailLookupNoCharacter}
		}
	}
	for acctKey, acc := range s.accounts {
		if acc == nil {
			continue
		}
		cand := acctKey
		if idx := strings.IndexByte(acctKey, '_'); idx > 0 && idx+1 < len(acctKey) {
			cand = acctKey[idx+1:]
		}
		if strings.EqualFold(acctKey, input) || strings.EqualFold(cand, input) ||
			(canonical != "" && (strings.EqualFold(acctKey, canonical) || strings.EqualFold(cand, canonical))) {
			return SelfMailLookupResult{Status: SelfMailLookupNoCharacter}
		}
	}

	return empty
}
