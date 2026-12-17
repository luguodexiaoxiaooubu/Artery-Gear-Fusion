package storage

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"server/model"
)

const (
	// DefaultBroadcastRetroactiveDays is the default window during which newly
	// registered or previously missed players automatically receive a broadcast mail.
	DefaultBroadcastRetroactiveDays int32 = 30
	// DefaultBroadcastRetroactiveSec is DefaultBroadcastRetroactiveDays in seconds.
	DefaultBroadcastRetroactiveSec int64 = int64(DefaultBroadcastRetroactiveDays) * 86400
	// MaxBroadcastRetroactiveDays bounds operator-supplied retroactive windows.
	MaxBroadcastRetroactiveDays int32 = gmMaxMailExpiryDays
	maxBroadcastNoteBytes             = 1024
)

var (
	// ErrBroadcastCampaignNotFound is returned when revoking an unknown campaign ID.
	ErrBroadcastCampaignNotFound = errors.New("群发邮件活动不存在")
)

const broadcastMailSQLiteSchema = `
CREATE TABLE IF NOT EXISTS mail_broadcast_campaigns (
	campaign_id TEXT PRIMARY KEY,
	payload TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS mail_broadcast_deliveries (
	uid INTEGER NOT NULL,
	campaign_id TEXT NOT NULL,
	mail_id INTEGER NOT NULL,
	delivered_at INTEGER NOT NULL,
	PRIMARY KEY (uid, campaign_id)
);
CREATE INDEX IF NOT EXISTS idx_mail_broadcast_deliveries_campaign
	ON mail_broadcast_deliveries(campaign_id);
`

// BroadcastMailOptions controls retroactive broadcast campaign behavior for all-server GM mails.
type BroadcastMailOptions struct {
	// RetroactiveWindowSec configures how long (in seconds from CreatedAt) newly registered
	// or previously missed players can still receive this broadcast mail.
	// 0 uses DefaultBroadcastRetroactiveSec, capped by the mail's ExpireAt.
	RetroactiveWindowSec int64 `json:"retroactiveWindowSec,omitempty"`
	// DisableRetroactive restricts delivery strictly to players existing at send time.
	DisableRetroactive bool `json:"disableRetroactive,omitempty"`
	// Note records an optional GM label/memo on the campaign.
	Note string `json:"note,omitempty"`
	// MailTemplateID optionally associates a MailData_Xls template ID (0 for dynamic GM mail).
	MailTemplateID int32 `json:"mailTemplateId,omitempty"`
}

// BroadcastMailCampaign stores one persistent global broadcast mail campaign in agf_save.db.
type BroadcastMailCampaign struct {
	CampaignID           string     `json:"campaignId"`
	RequestID            string     `json:"requestId"`
	SharedMailID         int32      `json:"sharedMailId"`
	MailTemplateID       int32      `json:"mailTemplateId"`
	Title                string     `json:"title"`
	Content              string     `json:"content"`
	Sender               string     `json:"sender"`
	Reason               string     `json:"reason"`
	Note                 string     `json:"note,omitempty"`
	Items                []GMReward `json:"items"`
	CreatedAt            int64      `json:"createdAt"`
	ExpireAt             int64      `json:"expireAt"`
	RetroactiveUntil     int64      `json:"retroactiveUntil"`
	MaxDeliverableAgeSec int64      `json:"maxDeliverableAgeSec"`
	RetroactiveDays      int32      `json:"retroactiveDays"`
	DisableRetroactive   bool       `json:"disableRetroactive"`
	Revoked              bool       `json:"revoked"`
	RevokedAt            int64      `json:"revokedAt,omitempty"`
	DeliveredCount       int        `json:"deliveredCount"`
}

type broadcastMailState struct {
	mu         sync.Mutex
	loaded     bool
	loadedPath string
	campaigns  map[string]*BroadcastMailCampaign
	delivered  map[int32]map[string]int32 // uid -> campaignID -> delivered mailID
	nowFn      func() int64
}

func (s *Store) broadcastState() *broadcastMailState {
	if s == nil {
		return nil
	}
	return &s.broadcastMail
}

// SetMailBroadcastClockForTest injects a deterministic Unix-second clock for broadcast mail tests.
// Pass nil to restore time.Now().Unix().
func (s *Store) SetMailBroadcastClockForTest(fn func() int64) {
	st := s.broadcastState()
	if st == nil {
		return
	}
	st.mu.Lock()
	st.nowFn = fn
	st.mu.Unlock()
}

func (st *broadcastMailState) nowLocked() int64 {
	if st != nil && st.nowFn != nil {
		return st.nowFn()
	}
	return time.Now().Unix()
}

func (s *Store) mailBroadcastNow() int64 {
	st := s.broadcastState()
	if st == nil {
		return time.Now().Unix()
	}
	st.mu.Lock()
	now := st.nowLocked()
	st.mu.Unlock()
	return now
}

func cloneBroadcastCampaign(c *BroadcastMailCampaign) *BroadcastMailCampaign {
	if c == nil {
		return nil
	}
	cp := *c
	if c.Items == nil {
		cp.Items = []GMReward{}
	} else {
		cp.Items = make([]GMReward, len(c.Items))
		copy(cp.Items, c.Items)
	}
	return &cp
}

func formatGMRewardsLogSummary(items []GMReward) string {
	if len(items) == 0 {
		return "none"
	}
	var b strings.Builder
	for i, it := range items {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d:%d", it.ID, it.Count)
	}
	return b.String()
}

func generateBroadcastCampaignID(now int64, mailID int32) string {
	var buf [4]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return fmt.Sprintf("bc_%d_%d", now, mailID)
	}
	return fmt.Sprintf("bc_%d_%d_%s", now, mailID, hex.EncodeToString(buf[:]))
}

func (st *broadcastMailState) ensureLoadedLocked(dbPath string) error {
	clean := cleanDBPath(dbPath)
	if st.loaded && st.loadedPath == clean {
		if st.campaigns == nil {
			st.campaigns = make(map[string]*BroadcastMailCampaign)
		}
		if st.delivered == nil {
			st.delivered = make(map[int32]map[string]int32)
		}
		return nil
	}
	campaigns, delivered, err := loadBroadcastMailStateFromDB(dbPath)
	if err != nil {
		return err
	}
	if campaigns == nil {
		campaigns = make(map[string]*BroadcastMailCampaign)
	}
	if delivered == nil {
		delivered = make(map[int32]map[string]int32)
	}
	st.campaigns = campaigns
	st.delivered = delivered
	st.loaded = true
	st.loadedPath = clean
	return nil
}

func (st *broadcastMailState) maxSharedMailIDLocked() int32 {
	var maxID int32
	for _, c := range st.campaigns {
		if c != nil && c.SharedMailID > maxID {
			maxID = c.SharedMailID
		}
	}
	return maxID
}

func (st *broadcastMailState) hasDeliveredLocked(uid int32, campaignID string) bool {
	bucket := st.delivered[uid]
	if len(bucket) == 0 {
		return false
	}
	_, ok := bucket[campaignID]
	return ok
}

func (st *broadcastMailState) markDeliveredLocked(uid int32, campaignID string, mailID int32) bool {
	if st.delivered == nil {
		st.delivered = make(map[int32]map[string]int32)
	}
	bucket := st.delivered[uid]
	if bucket == nil {
		bucket = make(map[string]int32)
		st.delivered[uid] = bucket
	}
	if _, exists := bucket[campaignID]; exists {
		return false
	}
	bucket[campaignID] = mailID
	return true
}

func (st *broadcastMailState) findCampaignByRequestIDLocked(requestID string) *BroadcastMailCampaign {
	if requestID == "" {
		return nil
	}
	for _, c := range st.campaigns {
		if c != nil && c.RequestID == requestID {
			return c
		}
	}
	return nil
}

func broadcastCampaignMatchesRequest(
	c *BroadcastMailCampaign,
	req GMMailSendRequest,
	opts BroadcastMailOptions,
	items []GMReward,
	expiryDelta int64,
) bool {
	if c == nil {
		return false
	}
	if c.Title != req.Title || c.Content != req.Content || c.Sender != req.From ||
		c.Reason != req.Reason || c.Note != opts.Note ||
		c.MailTemplateID != opts.MailTemplateID ||
		c.DisableRetroactive != opts.DisableRetroactive {
		return false
	}
	if c.ExpireAt-c.CreatedAt != expiryDelta {
		return false
	}
	expectedWindow := computeRetroactiveWindowSec(expiryDelta, opts)
	if c.MaxDeliverableAgeSec != expectedWindow {
		return false
	}
	return gmItemsFingerprint(c.Items) == gmItemsFingerprint(items)
}

func computeRetroactiveWindowSec(expiryDelta int64, opts BroadcastMailOptions) int64 {
	if opts.DisableRetroactive {
		return 0
	}
	windowSec := opts.RetroactiveWindowSec
	if windowSec == 0 {
		windowSec = DefaultBroadcastRetroactiveSec
	}
	if expiryDelta > 0 && windowSec > expiryDelta {
		windowSec = expiryDelta
	}
	if windowSec < 0 {
		return 0
	}
	return windowSec
}

func loadBroadcastMailStateFromDB(dbPath string) (map[string]*BroadcastMailCampaign, map[int32]map[string]int32, error) {
	campaigns := make(map[string]*BroadcastMailCampaign)
	delivered := make(map[int32]map[string]int32)

	if strings.TrimSpace(dbPath) == "" {
		return campaigns, delivered, nil
	}
	key := cleanDBPath(dbPath)
	unlock := lockDBPathKey(key)
	defer unlock()

	if _, err := os.Stat(dbPath); err != nil {
		if os.IsNotExist(err) {
			return campaigns, delivered, nil
		}
		return nil, nil, err
	}

	db, _, pooled := getExistingPooledSQLiteLocked(dbPath)
	if !pooled {
		var err error
		db, err = openSQLite(dbPath)
		if err != nil {
			return nil, nil, err
		}
		defer db.Close()
	}

	var tableCheck string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='mail_broadcast_campaigns'").Scan(&tableCheck)
	if err == sql.ErrNoRows {
		return campaigns, delivered, nil
	}
	if err != nil {
		return nil, nil, err
	}

	rows, err := db.Query("SELECT campaign_id, payload FROM mail_broadcast_campaigns")
	if err != nil {
		return nil, nil, err
	}
	for rows.Next() {
		var id, payload string
		if err := rows.Scan(&id, &payload); err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		var camp BroadcastMailCampaign
		if err := json.Unmarshal([]byte(payload), &camp); err != nil {
			_ = rows.Close()
			return nil, nil, fmt.Errorf("decode broadcast campaign %q: %w", id, err)
		}
		if camp.CampaignID == "" {
			camp.CampaignID = id
		}
		if camp.Items == nil {
			camp.Items = []GMReward{}
		}
		campaigns[camp.CampaignID] = &camp
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}

	tableCheck = ""
	err = db.QueryRow("SELECT name FROM sqlite_master WHERE type='table' AND name='mail_broadcast_deliveries'").Scan(&tableCheck)
	if err == sql.ErrNoRows {
		return campaigns, delivered, nil
	}
	if err != nil {
		return nil, nil, err
	}

	countsByCampaign := make(map[string]int, len(campaigns))
	drows, err := db.Query("SELECT uid, campaign_id, mail_id FROM mail_broadcast_deliveries")
	if err != nil {
		return nil, nil, err
	}
	for drows.Next() {
		var uid, mailID int32
		var campaignID string
		if err := drows.Scan(&uid, &campaignID, &mailID); err != nil {
			_ = drows.Close()
			return nil, nil, err
		}
		bucket := delivered[uid]
		if bucket == nil {
			bucket = make(map[string]int32)
			delivered[uid] = bucket
		}
		bucket[campaignID] = mailID
		countsByCampaign[campaignID]++
	}
	if err := drows.Err(); err != nil {
		_ = drows.Close()
		return nil, nil, err
	}
	if err := drows.Close(); err != nil {
		return nil, nil, err
	}

	for id, count := range countsByCampaign {
		if camp := campaigns[id]; camp != nil && count > camp.DeliveredCount {
			camp.DeliveredCount = count
		}
	}
	return campaigns, delivered, nil
}

func withBroadcastDBWrite(dbPath string, fn func(tx *sql.Tx) error) error {
	if strings.TrimSpace(dbPath) == "" {
		return errors.New("broadcast mail db path is empty")
	}
	key := cleanDBPath(dbPath)
	unlock := lockDBPathKey(key)
	defer unlock()

	db, connID, pooled := getExistingPooledSQLiteLocked(dbPath)
	if !pooled {
		var err error
		db, err = openSQLite(dbPath)
		if err != nil {
			return err
		}
	}

	if _, err := db.Exec(broadcastMailSQLiteSchema); err != nil {
		if !pooled {
			_ = db.Close()
		}
		return err
	}

	tx, err := db.Begin()
	if err != nil {
		if !pooled {
			_ = db.Close()
		} else {
			closeSQLitePoolEntryLocked(key)
		}
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		if !pooled {
			_ = db.Close()
		} else {
			closeSQLitePoolEntryLocked(key)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		if !pooled {
			_ = db.Close()
		} else {
			closeSQLitePoolEntryLocked(key)
		}
		return err
	}

	// Keep SQLite row-delta cache aligned because broadcast tables do not touch kv_meta/kv_docs.
	if pooled {
		if cached := getRowCacheKey(key); cached != nil && cached.connID == connID {
			curDV, dvErr := querySQLiteDataVersion(db)
			postFP, fpOK := statDBFingerprint(dbPath)
			if dvErr == nil && fpOK {
				updated := *cached
				updated.dataVersion = curDV
				updated.fingerprint = postFP
				setRowCacheKey(key, &updated)
			} else {
				forgetRowCacheKey(key)
			}
		}
		return nil
	}

	_ = db.Close()
	if cached := getRowCacheKey(key); cached != nil && cached.connID == 0 {
		fp, fpOK := statDBFingerprint(dbPath)
		cc, vvf, hvOK := readSQLiteHeaderVersion(dbPath)
		if fpOK && !fp.walExists && hvOK {
			updated := *cached
			updated.fingerprint = fp
			updated.hasHeaderVer = true
			updated.changeCounter = cc
			updated.versionValidFor = vvf
			setRowCacheKey(key, &updated)
		} else {
			forgetRowCacheKey(key)
		}
	}
	return nil
}

func persistBroadcastCampaignAndDeliveries(
	dbPath string,
	campaigns []*BroadcastMailCampaign,
	deliveries []broadcastDeliveryRecord,
) error {
	return withBroadcastDBWrite(dbPath, func(tx *sql.Tx) error {
		if len(campaigns) > 0 {
			stmt, err := tx.Prepare("INSERT OR REPLACE INTO mail_broadcast_campaigns(campaign_id, payload, created_at) VALUES(?, ?, ?)")
			if err != nil {
				return err
			}
			for _, camp := range campaigns {
				if camp == nil {
					continue
				}
				raw, err := json.Marshal(camp)
				if err != nil {
					_ = stmt.Close()
					return err
				}
				if _, err := stmt.Exec(camp.CampaignID, string(raw), camp.CreatedAt); err != nil {
					_ = stmt.Close()
					return err
				}
			}
			if err := stmt.Close(); err != nil {
				return err
			}
		}
		if len(deliveries) > 0 {
			stmt, err := tx.Prepare("INSERT OR IGNORE INTO mail_broadcast_deliveries(uid, campaign_id, mail_id, delivered_at) VALUES(?, ?, ?, ?)")
			if err != nil {
				return err
			}
			for _, rec := range deliveries {
				if _, err := stmt.Exec(rec.uid, rec.campaignID, rec.mailID, rec.deliveredAt); err != nil {
					_ = stmt.Close()
					return err
				}
			}
			if err := stmt.Close(); err != nil {
				return err
			}
		}
		return nil
	})
}

type broadcastDeliveryRecord struct {
	uid         int32
	campaignID  string
	mailID      int32
	deliveredAt int64
}

// ListBroadcastMailCampaigns returns all persisted global broadcast mail campaigns,
// sorted newest-first (CreatedAt desc, SharedMailID desc, CampaignID desc).
func (s *Store) ListBroadcastMailCampaigns() []BroadcastMailCampaign {
	if s == nil {
		return []BroadcastMailCampaign{}
	}
	st := s.broadcastState()
	dbPath := dbPathFor(snapshotFile())

	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.ensureLoadedLocked(dbPath); err != nil {
		log.Printf("[ERROR] [MAIL] action=list_broadcast_campaigns err=%v", err)
		return []BroadcastMailCampaign{}
	}
	out := make([]BroadcastMailCampaign, 0, len(st.campaigns))
	for _, c := range st.campaigns {
		if c == nil {
			continue
		}
		out = append(out, *cloneBroadcastCampaign(c))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		if out[i].SharedMailID != out[j].SharedMailID {
			return out[i].SharedMailID > out[j].SharedMailID
		}
		return out[i].CampaignID > out[j].CampaignID
	})
	return out
}

// RevokeBroadcastMailCampaign stops future retroactive delivery for campaignID.
// Already delivered copies in existing players' mailboxes remain untouched.
func (s *Store) RevokeBroadcastMailCampaign(campaignID string) error {
	if s == nil {
		return ErrGMInvalidMutation
	}
	campaignID = strings.TrimSpace(campaignID)
	if campaignID == "" {
		return fmt.Errorf("%w：campaignId 不能为空", ErrGMInvalidMutation)
	}
	st := s.broadcastState()
	dbPath := dbPathFor(snapshotFile())

	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.ensureLoadedLocked(dbPath); err != nil {
		return fmt.Errorf("加载群发邮件活动失败：%w", err)
	}
	camp := st.campaigns[campaignID]
	if camp == nil {
		return ErrBroadcastCampaignNotFound
	}
	if camp.Revoked {
		return nil
	}
	now := st.nowLocked()
	updated := cloneBroadcastCampaign(camp)
	updated.Revoked = true
	updated.RevokedAt = now
	if err := persistBroadcastCampaignAndDeliveries(dbPath, []*BroadcastMailCampaign{updated}, nil); err != nil {
		log.Printf("[ERROR] [MAIL] [GM-MAIL] action=revoke_broadcast campaign=%s err=%v", campaignID, err)
		return fmt.Errorf("持久化撤回群发邮件活动失败：%w", err)
	}
	if st.campaigns == nil {
		st.campaigns = make(map[string]*BroadcastMailCampaign)
	}
	st.campaigns[campaignID] = updated
	log.Printf("[MAIL] [GM-MAIL] action=revoke_broadcast campaign=%s sharedMailId=%d deliveredCount=%d revokedAt=%d result=ok",
		updated.CampaignID, updated.SharedMailID, updated.DeliveredCount, updated.RevokedAt)
	return nil
}

// DeliveredBroadcastCampaignIDs returns the sorted campaign IDs already recorded as delivered to uid.
func (s *Store) DeliveredBroadcastCampaignIDs(uid int32) []string {
	if s == nil || uid <= 0 {
		return nil
	}
	st := s.broadcastState()
	dbPath := dbPathFor(snapshotFile())

	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.ensureLoadedLocked(dbPath); err != nil {
		log.Printf("[ERROR] [MAIL] action=list_delivered_campaigns uid=%d err=%v", uid, err)
		return nil
	}
	bucket := st.delivered[uid]
	if len(bucket) == 0 {
		return nil
	}
	out := make([]string, 0, len(bucket))
	for id := range bucket {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// SyncBroadcastMailsForPlayer idempotently delivers any eligible active broadcast mail campaigns
// to uid (newly registered or previously missed players) using the current clock.
// Returns the number of newly delivered broadcast mails.
func (s *Store) SyncBroadcastMailsForPlayer(uid int32) int {
	return s.SyncBroadcastMailsForPlayerAt(uid, s.mailBroadcastNow())
}

// SyncBroadcastMailsForPlayerAt is the explicit-timestamp variant of SyncBroadcastMailsForPlayer.
func (s *Store) SyncBroadcastMailsForPlayerAt(uid int32, now int64) int {
	if s == nil || uid <= 0 {
		return 0
	}
	if now <= 0 {
		now = time.Now().Unix()
	}
	st := s.broadcastState()
	dbPath := dbPathFor(snapshotFile())

	st.mu.Lock()
	defer st.mu.Unlock()
	if err := st.ensureLoadedLocked(dbPath); err != nil {
		log.Printf("[ERROR] [MAIL] action=sync_broadcast_load uid=%d err=%v", uid, err)
		return 0
	}
	if len(st.campaigns) == 0 {
		return 0
	}

	var candidates []*BroadcastMailCampaign
	for _, camp := range st.campaigns {
		if !broadcastCampaignEligibleAt(camp, now) {
			continue
		}
		if st.hasDeliveredLocked(uid, camp.CampaignID) {
			continue
		}
		candidates = append(candidates, camp)
	}
	if len(candidates) == 0 {
		return 0
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].CreatedAt != candidates[j].CreatedAt {
			return candidates[i].CreatedAt < candidates[j].CreatedAt
		}
		if candidates[i].SharedMailID != candidates[j].SharedMailID {
			return candidates[i].SharedMailID < candidates[j].SharedMailID
		}
		return candidates[i].CampaignID < candidates[j].CampaignID
	})

	minSharedID := st.maxSharedMailIDLocked()
	type plannedDelivery struct {
		campaign    *BroadcastMailCampaign
		mailID      int32
		legacyMatch bool
		mail        *model.PlayerMail
	}
	planned := make([]plannedDelivery, 0, len(candidates))

	s.mu.Lock()
	if s.players[uid] == nil {
		s.mu.Unlock()
		return 0
	}
	if s.playerMails == nil {
		s.playerMails = make(map[int32][]*model.PlayerMail)
	}
	existingMails := s.playerMails[uid]
	occupiedIDs := make(map[int32]struct{}, len(existingMails)+len(candidates))
	for _, m := range existingMails {
		if m != nil && m.ID > 0 {
			occupiedIDs[m.ID] = struct{}{}
		}
	}

	newlyAdded := 0
	for _, camp := range candidates {
		if existingID, matched := findLegacyBroadcastMailMatch(existingMails, camp); matched {
			planned = append(planned, plannedDelivery{
				campaign:    camp,
				mailID:      existingID,
				legacyMatch: true,
			})
			continue
		}
		mailID := camp.SharedMailID
		if mailID <= 0 {
			var allocErr error
			mailID, allocErr = s.nextGMSharedMailIDWithFloorLocked(now, minSharedID)
			if allocErr != nil {
				log.Printf("[ERROR] [MAIL] action=retroactive_alloc_id uid=%d campaign=%s err=%v", uid, camp.CampaignID, allocErr)
				continue
			}
			if mailID > minSharedID {
				minSharedID = mailID
			}
		} else if _, taken := occupiedIDs[mailID]; taken {
			var allocErr error
			mailID, allocErr = s.nextGMSharedMailIDWithFloorLocked(now, minSharedID)
			if allocErr != nil {
				log.Printf("[ERROR] [MAIL] action=retroactive_alloc_id uid=%d campaign=%s err=%v", uid, camp.CampaignID, allocErr)
				continue
			}
			if mailID > minSharedID {
				minSharedID = mailID
			}
		}

		mail := buildPlayerMailFromCampaign(camp, mailID, now)
		if mail == nil {
			continue
		}
		occupiedIDs[mail.ID] = struct{}{}
		existingMails = append(existingMails, mail)
		s.playerMails[uid] = existingMails
		planned = append(planned, plannedDelivery{
			campaign: camp,
			mailID:   mail.ID,
			mail:     mail,
		})
		newlyAdded++
	}
	if newlyAdded > 0 {
		s.enforceMailboxGovernanceLocked(uid, now)
		s.markPlayerDirtyLocked(uid)
		s.saveDirtyLocked()
	}
	s.mu.Unlock()

	if len(planned) == 0 {
		return 0
	}

	updatedCampaigns := make([]*BroadcastMailCampaign, 0, newlyAdded)
	deliveryRecords := make([]broadcastDeliveryRecord, 0, len(planned))
	for _, item := range planned {
		deliveryRecords = append(deliveryRecords, broadcastDeliveryRecord{
			uid:         uid,
			campaignID:  item.campaign.CampaignID,
			mailID:      item.mailID,
			deliveredAt: now,
		})
		if !item.legacyMatch {
			updated := cloneBroadcastCampaign(item.campaign)
			updated.DeliveredCount++
			updatedCampaigns = append(updatedCampaigns, updated)
		}
	}

	if err := persistBroadcastCampaignAndDeliveries(dbPath, updatedCampaigns, deliveryRecords); err != nil {
		log.Printf("[ERROR] [MAIL] action=retroactive_persist uid=%d count=%d err=%v", uid, len(deliveryRecords), err)
	}
	if len(updatedCampaigns) > 0 && st.campaigns == nil {
		st.campaigns = make(map[string]*BroadcastMailCampaign)
	}
	for _, updated := range updatedCampaigns {
		st.campaigns[updated.CampaignID] = updated
	}
	for _, item := range planned {
		st.markDeliveredLocked(uid, item.campaign.CampaignID, item.mailID)
		if item.legacyMatch {
			log.Printf("[MAIL] action=retroactive_legacy_mark uid=%d campaign=%s mailId=%d result=skipped_existing",
				uid, item.campaign.CampaignID, item.mailID)
		} else {
			log.Printf("[MAIL] [ECONOMY] action=retroactive_deliver uid=%d campaign=%s mailId=%d title=%q items=%s start=%d expireAt=%d result=ok",
				uid, item.campaign.CampaignID, item.mailID, item.campaign.Title,
				formatGMRewardsLogSummary(item.campaign.Items), item.mail.Start, item.mail.Time)
		}
	}
	return newlyAdded
}

func broadcastCampaignEligibleAt(camp *BroadcastMailCampaign, now int64) bool {
	if camp == nil || camp.Revoked || camp.DisableRetroactive {
		return false
	}
	if camp.RetroactiveUntil <= 0 || now > camp.RetroactiveUntil {
		return false
	}
	if camp.ExpireAt > 0 && now >= camp.ExpireAt {
		return false
	}
	return true
}

func findLegacyBroadcastMailMatch(mails []*model.PlayerMail, camp *BroadcastMailCampaign) (int32, bool) {
	if camp == nil {
		return 0, false
	}
	for _, m := range mails {
		if m == nil {
			continue
		}
		if camp.SharedMailID > 0 && m.ID == camp.SharedMailID {
			if m.Title == camp.Title && m.Content == camp.Content {
				return m.ID, true
			}
			if m.Title == "" && m.Content == "" && camp.MailTemplateID > 0 && m.MailID == camp.MailTemplateID {
				return m.ID, true
			}
		}
		if camp.Title != "" &&
			m.Title == camp.Title &&
			m.Content == camp.Content &&
			m.From == camp.Sender &&
			camp.CreatedAt > 0 &&
			int64(m.Start) == camp.CreatedAt {
			return m.ID, true
		}
	}
	return 0, false
}

func buildPlayerMailFromCampaign(camp *BroadcastMailCampaign, mailID int32, now int64) *model.PlayerMail {
	if camp == nil || mailID <= 0 {
		return nil
	}
	expireAt := camp.ExpireAt
	if expireAt <= 0 {
		expireAt = now + mailMaxAgeSeconds
	}
	if expireAt <= now {
		return nil
	}
	if expireAt > maxInt32Value {
		expireAt = maxInt32Value
	}
	startAt := camp.CreatedAt
	if startAt <= 0 || startAt > now || startAt > maxInt32Value {
		startAt = now
	}
	if startAt > maxInt32Value {
		startAt = maxInt32Value
	}
	sender := strings.TrimSpace(camp.Sender)
	if sender == "" {
		sender = "GM"
	}
	return &model.PlayerMail{
		ID:      mailID,
		Type:    model.PlayerMailTypeGM,
		MailID:  camp.MailTemplateID,
		Time:    int32(expireAt),
		Status:  0,
		Start:   int32(startAt),
		Receive: 0,
		Rewards: gmMailItemsAsPlayerItems(camp.Items),
		Title:   camp.Title,
		Content: camp.Content,
		From:    sender,
	}
}

// FindExpiredMailIDs returns the subset of requested mailIDs (deduplicated, in request order)
// that currently exist in uid's mailbox and are expired.
func (s *Store) FindExpiredMailIDs(uid int32, mailIDs []int32) []int32 {
	if s == nil || uid <= 0 || len(mailIDs) == 0 {
		return nil
	}
	now := time.Now().Unix()
	s.mu.RLock()
	defer s.mu.RUnlock()
	list := s.playerMails[uid]
	if len(list) == 0 {
		return nil
	}
	byID := make(map[int32]*model.PlayerMail, len(list))
	for _, m := range list {
		if m != nil && m.ID > 0 {
			byID[m.ID] = m
		}
	}
	seen := make(map[int32]struct{}, len(mailIDs))
	var expired []int32
	for _, id := range mailIDs {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		m := byID[id]
		if m != nil && (gmMailExpiredAt(m, now) || mailExpiredForCleanupAt(m, now)) {
			expired = append(expired, id)
		}
	}
	return expired
}

// PruneExpiredDynamicMails removes expired dynamic GM mails and >30d expired mails
// from uid's mailbox and schedules persistence when any entries are removed.
func (s *Store) PruneExpiredDynamicMails(uid int32) int {
	if s == nil || uid <= 0 {
		return 0
	}
	now := time.Now().Unix()
	s.mu.Lock()
	list := s.playerMails[uid]
	if len(list) == 0 {
		s.mu.Unlock()
		return 0
	}
	kept := make([]*model.PlayerMail, 0, len(list))
	removed := 0
	for _, m := range list {
		if m == nil || gmMailExpiredAt(m, now) || mailExpiredForCleanupAt(m, now) {
			removed++
			continue
		}
		kept = append(kept, m)
	}
	if removed > 0 {
		s.playerMails[uid] = kept
		s.savePlayerLocked(uid)
	}
	s.mu.Unlock()
	if removed > 0 {
		log.Printf("[MAIL] action=prune_expired uid=%d removed=%d", uid, removed)
	}
	return removed
}
