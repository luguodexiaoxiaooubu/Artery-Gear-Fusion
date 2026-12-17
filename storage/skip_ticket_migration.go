package storage

import (
	"log"

	"server/pb"
)

// migrateLegacySkipTicketLocked moves the pre-currency playerItems representation
// of 1603 into the authoritative Player field exactly once. Callers must hold s.mu.
func (s *Store) migrateLegacySkipTicketLocked(uid int32) (int32, bool) {
	player := s.players[uid]
	if player == nil || s.playerItems == nil {
		return 0, false
	}
	bucket := s.playerItems[uid]
	if bucket == nil {
		return 0, false
	}
	legacy := bucket[pb.CoinSkipTicket]
	if legacy == nil {
		return 0, false
	}
	if legacy.Count <= 0 {
		return 0, false
	}
	delete(bucket, pb.CoinSkipTicket)
	player.SkipTicket += legacy.Count
	return legacy.Count, true
}

// migrateLegacySkipTicketsLocked runs after all global and shard snapshots have
// been merged. Removing the old item makes this migration naturally idempotent.
// Caller must hold s.mu.
func (s *Store) migrateLegacySkipTicketsLocked() int {
	var moved int
	for uid := range s.playerItems {
		count, found := s.migrateLegacySkipTicketLocked(uid)
		if found && count > 0 {
			moved += int(count)
			s.markPlayerDirtyLocked(uid)
		}
	}
	if moved > 0 {
		s.saveDirtyLocked()
		log.Printf("[STORE] migrated legacy 1603 skip-ticket items into currency balances: %d", moved)
	}
	return moved
}
