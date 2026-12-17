package storage

import (
	"fmt"
	"time"

	"server/model"
)

// CreateTempSession creates a temporary battle session for prologue
func (s *Store) CreateTempSession(accountID string) (*model.TempSession, string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	// A retry of 10000 for the same account is a replacement, not another
	// independent prologue. Remove every legacy entry for this account before
	// installing the new token so the two maps stay bounded at one session.
	oldToken := s.accountTokens[accountID]
	s.dropTempSessionsForAccountLocked(accountID)

	token := GenerateToken(accountID)
	if oldToken != "" && oldToken != token {
		if oldUID, ok := s.tokenToUID[oldToken]; ok {
			delete(s.tokenToUID, oldToken)
			if oldUID > 0 {
				s.markPlayerDirtyLocked(oldUID)
			}
		}
	}
	// 占位 uid 用独立段 900000001+，与正式玩家 uid(100001+)零重叠。
	tempUID := s.allocTempUID()
	session := &model.TempSession{
		Token:          token,
		AccountID:      accountID,
		SectionID:      16000000,
		Wave:           1,
		AllWave:        2,
		BattleID:       fmt.Sprintf("battle_%s_%d", accountID, time.Now().UnixNano()),
		UnlockedPlots:  make(map[int32]int64),
		UnlockedDicts:  make(map[int32]int64),
		CreatedAt:      time.Now(),
		LastActivityAt: time.Now(),
		Completed:      false,
		TempUID:        tempUID,
	}

	s.tempSessions[token] = session
	s.tempSessionsByAccount[accountID] = session
	s.accountTokens[accountID] = token

	if acc, ok := s.accounts[accountID]; ok {
		acc.Token = token
		acc.RoleState = 1 // in prologue
	}

	s.saveGlobalLocked()
	return session, token
}

// dropTempSessionLocked removes one token-indexed session and its inverse
// account index. Caller must hold s.mu.
func (s *Store) dropTempSessionLocked(token string, session *model.TempSession) {
	if token != "" {
		delete(s.tempSessions, token)
		// Temp tokens must never resolve formal-player auth unless this token was
		// legitimately promoted to the newly created player's active account token.
		keepFormal := session != nil &&
			s.playerByAccount[session.AccountID] > 0 &&
			s.accountTokens[session.AccountID] == token &&
			s.tokenToUID[token] == s.playerByAccount[session.AccountID]
		if !keepFormal {
			delete(s.tokenToUID, token)
		}
	}
	if session == nil {
		return
	}
	if current, ok := s.tempSessionsByAccount[session.AccountID]; ok && current == session {
		delete(s.tempSessionsByAccount, session.AccountID)
	}
}

// dropTempSessionsForAccountLocked removes both the current session and any
// stale token entries left by older builds. Caller must hold s.mu.
func (s *Store) dropTempSessionsForAccountLocked(accountID string) {
	if accountID == "" {
		return
	}
	for token, session := range s.tempSessions {
		if session != nil && session.AccountID == accountID {
			s.dropTempSessionLocked(token, session)
		}
	}
	delete(s.tempSessionsByAccount, accountID)
}

// reapCreatedPlayerTempSessionsLocked removes completed prologue sessions as
// soon as a real player row exists. CreatePlayer calls saveLocked after it has
// copied plot/dict ownership from the temp session, which makes this the
// earliest point where deleting the session cannot lose creation data.
// Caller must hold s.mu.
func (s *Store) reapCreatedPlayerTempSessionsLocked() {
	for token, session := range s.tempSessions {
		if session == nil {
			delete(s.tempSessions, token)
			continue
		}
		if _, hasPlayer := s.playerByAccount[session.AccountID]; hasPlayer {
			s.dropTempSessionLocked(token, session)
		}
	}
	for accountID, session := range s.tempSessionsByAccount {
		if session == nil {
			delete(s.tempSessionsByAccount, accountID)
			continue
		}
		if _, hasPlayer := s.playerByAccount[accountID]; hasPlayer {
			delete(s.tempSessionsByAccount, accountID)
		}
	}
}

// GetTempSession gets temp session by token
func (s *Store) GetTempSession(token string) (*model.TempSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.tempSessions[token]
	return sess, ok
}

// GetTempSessionByAccount gets temp session by account
func (s *Store) GetTempSessionByAccount(accountID string) (*model.TempSession, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.tempSessionsByAccount[accountID]
	return sess, ok
}

// UnlockPlot records unlocked video plot
func (s *Store) UnlockPlot(token string, plotID int32) {
	if token == "" || plotID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Unix()
	if sess, ok := s.tempSessions[token]; ok && sess != nil {
		if sess.UnlockedPlots == nil {
			sess.UnlockedPlots = make(map[int32]int64)
		}
		sess.UnlockedPlots[plotID] = now
		sess.LastActivityAt = time.Now()
		if acc, ok := s.accounts[sess.AccountID]; ok && acc != nil {
			acc.UnlockedPlots = appendUnique(acc.UnlockedPlots, plotID)
			s.markGlobalDirtyLocked()
			if uid, hasPlayer := s.playerByAccount[sess.AccountID]; hasPlayer && uid > 0 {
				s.markPlayerDirtyLocked(uid)
			}
			s.saveDirtyLocked()
		}
		return
	}
	if uid, ok := s.tokenToUID[token]; ok && uid > 0 {
		if player := s.players[uid]; player != nil {
			prevPLen := len(player.UnlockedPlots)
			player.UnlockedPlots = appendUnique(player.UnlockedPlots, plotID)
			changed := len(player.UnlockedPlots) != prevPLen
			if acc, ok := s.accounts[player.AccountID]; ok && acc != nil {
				prevALen := len(acc.UnlockedPlots)
				acc.UnlockedPlots = appendUnique(acc.UnlockedPlots, plotID)
				if len(acc.UnlockedPlots) != prevALen {
					changed = true
					s.markGlobalDirtyLocked()
				}
			}
			if changed {
				s.savePlayerLocked(uid)
			}
		}
	}
}

// UnlockDict records unlocked drama dialogue
func (s *Store) UnlockDict(token string, dictID int32) {
	if token == "" || dictID <= 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	now := time.Now().Unix()
	if sess, ok := s.tempSessions[token]; ok && sess != nil {
		if sess.UnlockedDicts == nil {
			sess.UnlockedDicts = make(map[int32]int64)
		}
		sess.UnlockedDicts[dictID] = now
		sess.LastActivityAt = time.Now()
		if acc, ok := s.accounts[sess.AccountID]; ok && acc != nil {
			acc.UnlockedDicts = appendUnique(acc.UnlockedDicts, dictID)
			s.markGlobalDirtyLocked()
			if uid, hasPlayer := s.playerByAccount[sess.AccountID]; hasPlayer && uid > 0 {
				s.markPlayerDirtyLocked(uid)
			}
			s.saveDirtyLocked()
		}
		return
	}
	if uid, ok := s.tokenToUID[token]; ok && uid > 0 {
		if player := s.players[uid]; player != nil {
			prevPLen := len(player.UnlockedDicts)
			player.UnlockedDicts = appendUnique(player.UnlockedDicts, dictID)
			changed := len(player.UnlockedDicts) != prevPLen
			if acc, ok := s.accounts[player.AccountID]; ok && acc != nil {
				prevALen := len(acc.UnlockedDicts)
				acc.UnlockedDicts = appendUnique(acc.UnlockedDicts, dictID)
				if len(acc.UnlockedDicts) != prevALen {
					changed = true
					s.markGlobalDirtyLocked()
				}
			}
			if changed {
				s.savePlayerLocked(uid)
			}
		}
	}
}

// CompleteTempSession marks prologue session as completed
func (s *Store) CompleteTempSession(token string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if sess, ok := s.tempSessions[token]; ok {
		sess.Completed = true
		sess.LastActivityAt = time.Now()
		if acc, ok := s.accounts[sess.AccountID]; ok {
			acc.PrologueCompleted = true
			acc.RoleState = 2 // role creating
			s.saveGlobalLocked()
		}
	}
}
