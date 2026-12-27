package storage

import (
	"log"
	"sort"

	"server/model"
)

// migrateStripAccountChannelPrefixLocked idempotently strips legacy channel prefixes
// (such as "4_") from persisted accounts, player_by_account, account_tokens, and
// Player.AccountID so stored login identities match the bare account name typed by players.
//
// Collision safety: if a bare account key already belongs to a different live UID,
// the legacy entry is preserved and logged rather than overwriting another player.
// Caller must hold s.mu write lock.
func (s *Store) migrateStripAccountChannelPrefixLocked() (migratedAccounts, migratedPlayers, migratedTokens int) {
	if s == nil {
		return 0, 0, 0
	}

	// 1. Migrate playerByAccount (sorted for deterministic conflict handling).
	pbaKeys := make([]string, 0, len(s.playerByAccount))
	for k := range s.playerByAccount {
		pbaKeys = append(pbaKeys, k)
	}
	sort.Strings(pbaKeys)

	for _, oldKey := range pbaKeys {
		uid := s.playerByAccount[oldKey]
		ch := ""
		if acc := s.accounts[oldKey]; acc != nil {
			ch = acc.ChannelID
		}
		bare := CanonicalAccountID(oldKey, ch)
		if bare == "" || bare == oldKey {
			continue
		}
		if existingUID, occupied := s.playerByAccount[bare]; occupied && existingUID > 0 && existingUID != uid {
			log.Printf("[STORE][MIGRATE] skip stripping account prefix %q -> %q (uid=%d conflicts with existing uid=%d)",
				oldKey, bare, uid, existingUID)
			continue
		}

		s.playerByAccount[bare] = uid
		delete(s.playerByAccount, oldKey)

		if p := s.players[uid]; p != nil && p.AccountID != bare {
			p.AccountID = bare
			s.markPlayerDirtyLocked(uid)
			migratedPlayers++
		}
		if acc, ok := s.accounts[oldKey]; ok && acc != nil {
			s.mergeAccountRecordLocked(bare, acc)
			delete(s.accounts, oldKey)
			migratedAccounts++
		}
		if tok, ok := s.accountTokens[oldKey]; ok {
			if s.accountTokens[bare] == "" && tok != "" {
				s.accountTokens[bare] = tok
			}
			delete(s.accountTokens, oldKey)
			migratedTokens++
		}
	}

	// 2. Ensure any Player.AccountID loaded from shards is also stripped.
	for uid, p := range s.players {
		if p == nil || p.AccountID == "" {
			continue
		}
		ch := ""
		if acc := s.accounts[p.AccountID]; acc != nil {
			ch = acc.ChannelID
		}
		bare := CanonicalAccountID(p.AccountID, ch)
		if bare == "" || bare == p.AccountID {
			continue
		}
		if existingUID, occupied := s.playerByAccount[bare]; occupied && existingUID > 0 && existingUID != uid {
			log.Printf("[STORE][MIGRATE] skip stripping Player.AccountID uid=%d %q -> %q (conflicts with uid=%d)",
				uid, p.AccountID, bare, existingUID)
			continue
		}
		oldKey := p.AccountID
		p.AccountID = bare
		s.playerByAccount[bare] = uid
		if s.playerByAccount[oldKey] == uid {
			delete(s.playerByAccount, oldKey)
		}
		s.markPlayerDirtyLocked(uid)
		migratedPlayers++
	}

	// 3. Migrate remaining uncreated/orphan accounts in s.accounts.
	acctKeys := make([]string, 0, len(s.accounts))
	for k := range s.accounts {
		acctKeys = append(acctKeys, k)
	}
	sort.Strings(acctKeys)

	for _, oldKey := range acctKeys {
		acc := s.accounts[oldKey]
		if acc == nil {
			continue
		}
		bare := CanonicalAccountID(oldKey, acc.ChannelID)
		if bare == "" || bare == oldKey {
			continue
		}
		if boundUID, hasBound := s.playerByAccount[oldKey]; hasBound && boundUID > 0 {
			// Kept due to earlier conflict with bare key; do not touch its account record.
			continue
		}
		s.mergeAccountRecordLocked(bare, acc)
		delete(s.accounts, oldKey)
		migratedAccounts++
	}

	// 4. Migrate any remaining accountTokens entries.
	tokKeys := make([]string, 0, len(s.accountTokens))
	for k := range s.accountTokens {
		tokKeys = append(tokKeys, k)
	}
	sort.Strings(tokKeys)

	for _, oldKey := range tokKeys {
		if boundUID, hasBound := s.playerByAccount[oldKey]; hasBound && boundUID > 0 {
			continue
		}
		bare := CanonicalAccountID(oldKey, "")
		if bare == "" || bare == oldKey {
			continue
		}
		tok := s.accountTokens[oldKey]
		if s.accountTokens[bare] == "" && tok != "" {
			s.accountTokens[bare] = tok
		}
		delete(s.accountTokens, oldKey)
		migratedTokens++
	}

	if migratedAccounts > 0 || migratedPlayers > 0 || migratedTokens > 0 {
		s.uidIndexDirty.Store(true)
		s.markGlobalDirtyLocked()
		log.Printf("[STORE] 账号渠道前缀剥离迁移完成: accounts=%d players=%d tokens=%d",
			migratedAccounts, migratedPlayers, migratedTokens)
	}
	return migratedAccounts, migratedPlayers, migratedTokens
}

func (s *Store) mergeAccountRecordLocked(bare string, src *model.Account) {
	if src == nil {
		return
	}
	src.AccountID = bare
	dst, exists := s.accounts[bare]
	if !exists || dst == nil {
		s.accounts[bare] = src
		return
	}
	dst.AccountID = bare
	if dst.ChannelID == "" {
		dst.ChannelID = src.ChannelID
	}
	if dst.SDKType == 0 {
		dst.SDKType = src.SDKType
	}
	if src.Status == 1 && (dst.Status != 1 || src.BanEndTime > dst.BanEndTime) {
		dst.Status = 1
		dst.BanEndTime = src.BanEndTime
	}
	if src.RoleState > dst.RoleState {
		dst.RoleState = src.RoleState
	}
	if src.PrologueCompleted {
		dst.PrologueCompleted = true
	}
	if !src.CreatedAt.IsZero() && (dst.CreatedAt.IsZero() || src.CreatedAt.Before(dst.CreatedAt)) {
		dst.CreatedAt = src.CreatedAt
	}
	if !src.LastLoginAt.IsZero() && (dst.LastLoginAt.IsZero() || src.LastLoginAt.After(dst.LastLoginAt)) {
		dst.LastLoginAt = src.LastLoginAt
	}
	if dst.Token == "" && src.Token != "" {
		dst.Token = src.Token
	}
}
