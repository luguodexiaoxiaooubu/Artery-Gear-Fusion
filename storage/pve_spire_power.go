package storage

import "sync"

var (
	spireSessionPowerMu sync.RWMutex
	spireSessionPower   = make(map[*Store]map[int32]map[string]int32)
)

// SetBattleSessionSpirePower records (or clears, when power <= 0) the Spire
// stimulant level chosen in ChoiceSection (2002) for a specific (uid, sessionID).
// Stored per-Store instance in memory so concurrent test stores stay isolated.
func (s *Store) SetBattleSessionSpirePower(uid int32, sessionID string, power int32) {
	if s == nil || uid <= 0 || sessionID == "" {
		return
	}
	spireSessionPowerMu.Lock()
	defer spireSessionPowerMu.Unlock()

	if power <= 0 {
		if byUID := spireSessionPower[s]; byUID != nil {
			if bySess := byUID[uid]; bySess != nil {
				delete(bySess, sessionID)
				if len(bySess) == 0 {
					delete(byUID, uid)
				}
			}
			if len(byUID) == 0 {
				delete(spireSessionPower, s)
			}
		}
		return
	}

	byUID := spireSessionPower[s]
	if byUID == nil {
		byUID = make(map[int32]map[string]int32)
		spireSessionPower[s] = byUID
	}
	bySess := byUID[uid]
	if bySess == nil {
		bySess = make(map[string]int32)
		byUID[uid] = bySess
	}
	bySess[sessionID] = power
}

// GetBattleSessionSpirePower returns the Spire stimulant level bound to
// (uid, sessionID), or 0 if none is active.
func (s *Store) GetBattleSessionSpirePower(uid int32, sessionID string) int32 {
	if s == nil || uid <= 0 || sessionID == "" {
		return 0
	}
	spireSessionPowerMu.RLock()
	defer spireSessionPowerMu.RUnlock()

	if byUID := spireSessionPower[s]; byUID != nil {
		if bySess := byUID[uid]; bySess != nil {
			return bySess[sessionID]
		}
	}
	return 0
}

// ClearBattleSessionSpirePower removes the stimulant level bound to (uid, sessionID).
func (s *Store) ClearBattleSessionSpirePower(uid int32, sessionID string) {
	s.SetBattleSessionSpirePower(uid, sessionID, 0)
}

// ClearBattleSessionSpirePowerForUID drops all cached stimulant entries for uid
// on this Store (called when starting a new battle session for the player).
func (s *Store) ClearBattleSessionSpirePowerForUID(uid int32) {
	if s == nil || uid <= 0 {
		return
	}
	spireSessionPowerMu.Lock()
	defer spireSessionPowerMu.Unlock()

	if byUID := spireSessionPower[s]; byUID != nil {
		delete(byUID, uid)
		if len(byUID) == 0 {
			delete(spireSessionPower, s)
		}
	}
}
