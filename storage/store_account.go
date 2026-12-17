package storage

import (
	"strings"
	"time"

	"server/model"
)

// CanonicalAccountID 统一账号身份（t4）：客户端 HTTP 信封 Account 与 TCP
// platformUid 均为 ChannelID_SDKUid 全量形式（如 4_10009），而 10000 body
// AppUid 是裸 SDKUid（如 10009）。含 "_" 视为已全量直接用；裸 ID 用
// channelID 补全为 "channelID_SDKUid"；无 channel 时原样返回。
// 信封优先：调用方应在信封非空时直接用信封，仅归一 body/平台 UID 时调本函数。
func CanonicalAccountID(account, channelID string) string {
	a := strings.TrimSpace(account)
	if a == "" || strings.Contains(a, "_") {
		return a
	}
	if c := strings.TrimSpace(channelID); c != "" {
		return c + "_" + a
	}
	return a
}

// GetOrCreateAccount retrieves or creates an account
func (s *Store) GetOrCreateAccount(accountID, channelID string, sdkType int32) *model.Account {
	s.mu.Lock()
	defer s.mu.Unlock()

	if acc, exists := s.accounts[accountID]; exists {
		acc.LastLoginAt = time.Now()
		return acc
	}

	acc := &model.Account{
		AccountID:         accountID,
		ChannelID:         channelID,
		SDKType:           sdkType,
		Status:            0,
		RoleState:         0, // New
		PrologueCompleted: false,
		UnlockedPlots:     []int32{},
		UnlockedDicts:     []int32{},
		CreatedAt:         time.Now(),
		LastLoginAt:       time.Now(),
	}
	s.accounts[accountID] = acc
	s.saveGlobalLocked()
	return acc
}

// GetAccount retrieves account by ID
func (s *Store) GetAccount(accountID string) (*model.Account, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	acc, ok := s.accounts[accountID]
	return acc, ok
}

// SetAccountToken updates account token
func (s *Store) SetAccountToken(accountID, token string, uid int32) {
	s.mu.Lock()
	defer s.mu.Unlock()

	oldToken := s.accountTokens[accountID]
	tokenChanged := oldToken != token
	linkUID := uid
	if linkUID <= 0 {
		linkUID = s.playerByAccount[accountID]
	}
	if oldToken != "" && oldToken != token {
		delete(s.tokenToUID, oldToken)
	}
	if linkUID > 0 {
		s.dropTempSessionsForAccountLocked(accountID)
	}

	s.accountTokens[accountID] = token
	if acc, ok := s.accounts[accountID]; ok {
		acc.Token = token
	}
	if uid > 0 {
		s.tokenToUID[token] = uid
		if tokenChanged {
			s.ForgetLoginInfoServed(uid)
		}
	}
	if linkUID > 0 {
		s.evictStaleTokensForUIDLocked(linkUID, token)
	}
	s.markGlobalDirtyLocked()
	if linkUID > 0 {
		s.markPlayerDirtyLocked(linkUID)
	}
	s.saveDirtyLocked()
}

// evictStaleTokensForUIDLocked removes any entries in s.tokenToUID pointing to uid
// that are neither keepToken nor the current active accountTokens entry of any account
// bound to uid. Caller must hold s.mu write lock.
func (s *Store) evictStaleTokensForUIDLocked(uid int32, keepToken string) int {
	if uid <= 0 || len(s.tokenToUID) == 0 {
		return 0
	}
	var active map[string]struct{}
	for acct, boundUID := range s.playerByAccount {
		if boundUID != uid {
			continue
		}
		if tok := s.accountTokens[acct]; tok != "" {
			if active == nil {
				active = make(map[string]struct{}, 1)
			}
			active[tok] = struct{}{}
		}
	}
	removed := 0
	for tok, mappedUID := range s.tokenToUID {
		if mappedUID != uid || tok == keepToken {
			continue
		}
		if _, isActive := active[tok]; isActive {
			continue
		}
		delete(s.tokenToUID, tok)
		removed++
	}
	return removed
}

// GetAccountToken gets token for account
func (s *Store) GetAccountToken(accountID string) string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.accountTokens[accountID]
}

// GetPlayerByToken gets player UID by token
func (s *Store) GetPlayerByToken(token string) (int32, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	uid, ok := s.tokenToUID[token]
	return uid, ok
}

// MarkLoginInfoServed records that the HTTP login info response was written.
func (s *Store) MarkLoginInfoServed(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	s.loginInfoMu.Lock()
	defer s.loginInfoMu.Unlock()
	if s.loginInfoServed == nil {
		s.loginInfoServed = make(map[int32]struct{})
	}
	s.loginInfoServed[uid] = struct{}{}
}

// LoginInfoServed reports whether follow-up pushes may be sent to this player.
func (s *Store) LoginInfoServed(uid int32) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.loginInfoMu.RLock()
	defer s.loginInfoMu.RUnlock()
	_, ok := s.loginInfoServed[uid]
	return ok
}

// ForgetLoginInfoServed clears the HTTP-10002 handoff once the gateway no
// longer has any live TCP identity for this uid. This replaces the old
// package-global promotionServed map whose per-store uid sets were never
// collected.
func (s *Store) ForgetLoginInfoServed(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	s.loginInfoMu.Lock()
	delete(s.loginInfoServed, uid)
	delete(s.signPushDay, uid)
	s.loginInfoMu.Unlock()
}

// MarkSignStatePushed records that login sign pushes (12002/19003) were already sent for this service day.
func (s *Store) MarkSignStatePushed(uid int32, day string) {
	if s == nil || uid <= 0 || day == "" {
		return
	}
	s.loginInfoMu.Lock()
	if s.signPushDay == nil {
		s.signPushDay = make(map[int32]string)
	}
	s.signPushDay[uid] = day
	s.loginInfoMu.Unlock()
}

// SignStatePushedForDay reports whether login sign pushes were already sent for day.
func (s *Store) SignStatePushedForDay(uid int32, day string) bool {
	if s == nil || uid <= 0 || day == "" {
		return false
	}
	s.loginInfoMu.RLock()
	defer s.loginInfoMu.RUnlock()
	return s.signPushDay[uid] == day
}

// GetPlayerByAccount retrieves player associated with an account
func (s *Store) GetPlayerByAccount(accountID string) (*model.Player, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	uid, ok := s.playerByAccount[accountID]
	if !ok {
		return nil, false
	}
	p, ok := s.players[uid]
	return p, ok
}

// GetPlayer retrieves player by UID
func (s *Store) GetPlayer(uid int32) (*model.Player, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.players[uid]
	return p, ok
}

func cloneInt32Slice(in []int32) []int32 {
	if in == nil {
		return nil
	}
	out := make([]int32, len(in))
	copy(out, in)
	return out
}

func clonePlayerDeep(p *model.Player) *model.Player {
	if p == nil {
		return nil
	}
	cp := *p
	cp.SkillRefreshTimes = cloneInt32Slice(p.SkillRefreshTimes)
	if p.TechTrees != nil {
		trees := make([]*model.TechTreeState, 0, len(p.TechTrees))
		for _, t := range p.TechTrees {
			if t == nil {
				continue
			}
			tcp := *t
			tcp.UnlockID = cloneInt32Slice(t.UnlockID)
			trees = append(trees, &tcp)
		}
		cp.TechTrees = trees
	}
	cp.TechTreeReceivedRewardIDs = cloneInt32Slice(p.TechTreeReceivedRewardIDs)
	cp.PendingRemouldEquip = clonePlayerEquipDeep(p.PendingRemouldEquip)
	cp.OwnNameCards = cloneInt32Slice(p.OwnNameCards)
	cp.OwnCommanderBGs = cloneInt32Slice(p.OwnCommanderBGs)
	cp.HeadIcons = cloneInt32Slice(p.HeadIcons)
	cp.HeadIconFrames = cloneInt32Slice(p.HeadIconFrames)
	cp.OwnFashions = cloneInt32Slice(p.OwnFashions)
	cp.OptionGiftChoices = cloneInt32Int32SliceMap(p.OptionGiftChoices)
	cp.ShowIDs = cloneInt32Slice(p.ShowIDs)
	cp.UnlockedPlots = cloneInt32Slice(p.UnlockedPlots)
	cp.UnlockedDicts = cloneInt32Slice(p.UnlockedDicts)
	cp.Guides = cloneInt32Slice(p.Guides)
	if p.Options != nil {
		opts := make(map[int32]string, len(p.Options))
		for k, v := range p.Options {
			opts[k] = v
		}
		cp.Options = opts
	}
	cp.SectionClearedEvents = cloneInt32Int32SliceMap(p.SectionClearedEvents)
	if p.RechargeOrders != nil {
		orders := make([]*model.RechargeOrder, 0, len(p.RechargeOrders))
		for _, o := range p.RechargeOrders {
			if o == nil {
				continue
			}
			ocp := *o
			orders = append(orders, &ocp)
		}
		cp.RechargeOrders = orders
	}
	if p.SpireFastRecords != nil {
		recs := make(map[int32]*model.SpireFastRecord, len(p.SpireFastRecords))
		for k, r := range p.SpireFastRecords {
			if r == nil {
				continue
			}
			rcp := *r
			recs[k] = &rcp
		}
		cp.SpireFastRecords = recs
	}
	if p.AppliedRecommendTeams != nil {
		teams := make(map[int32][]*model.SquadFormationSnapshot, len(p.AppliedRecommendTeams))
		for k, list := range p.AppliedRecommendTeams {
			if list == nil {
				teams[k] = nil
				continue
			}
			copied := make([]*model.SquadFormationSnapshot, 0, len(list))
			for _, sf := range list {
				if sf == nil {
					continue
				}
				sfcp := *sf
				if sf.Raw != nil {
					raw := make([]byte, len(sf.Raw))
					copy(raw, sf.Raw)
					sfcp.Raw = raw
				}
				copied = append(copied, &sfcp)
			}
			teams[k] = copied
		}
		cp.AppliedRecommendTeams = teams
	}
	cp.Combat = cloneCombatState(p.Combat)
	return &cp
}

// HasPlayer reports whether uid exists in Store without exposing a live *model.Player pointer.
func (s *Store) HasPlayer(uid int32) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.players[uid]
	return ok && p != nil
}

// SnapshotPlayer returns a deep-copied snapshot of player uid under s.mu.RLock().
func (s *Store) SnapshotPlayer(uid int32) (*model.Player, bool) {
	if s == nil || uid <= 0 {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.players[uid]
	if !ok || p == nil {
		return nil, false
	}
	return clonePlayerDeep(p), true
}

// WithPlayerRLocked invokes fn with a read-only view of player uid while holding s.mu.RLock().
// Callers must NOT mutate the passed *model.Player, retain it after fn returns, or call any
// Store method that acquires s.mu.Lock() or LockUID.
func (s *Store) WithPlayerRLocked(uid int32, fn func(*model.Player)) bool {
	if s == nil || uid <= 0 {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	p, ok := s.players[uid]
	if !ok || p == nil {
		return false
	}
	if fn != nil {
		fn(p)
	}
	return true
}

// PlayerCount returns the number of players currently held in the store.
func (s *Store) PlayerCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.players)
}

// CheckNameExists checks if player name is already used
func (s *Store) CheckNameExists(name string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	_, ok := s.playerByName[name]
	return ok
}
