package gm

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"server/config"
	"server/logging"
)

type operationsState struct {
	mu           sync.RWMutex
	startedAt    time.Time
	lastSaveAt   time.Time
	lastBackupAt time.Time
	events       *logging.GMEventStream
}

func newOperationsState() *operationsState {
	return &operationsState{
		startedAt: time.Now().UTC(),
		events:    logging.NewGMEventStream(256),
	}
}

func (s *Server) registerOperations(mux *http.ServeMux) {
	mux.HandleFunc("/api/overview", s.handleOverview)
	mux.HandleFunc("/api/ops/save", s.handleSave)
	mux.HandleFunc("/api/ops/backup", s.handleBackup)
	mux.HandleFunc("/api/catalog/items", s.handleCatalogItems)
	mux.HandleFunc("/api/catalog/operations", s.handleCatalogOperations)
	mux.HandleFunc("/api/operations/state", s.handleOperationState)
	mux.HandleFunc("/api/operations/fleet-plan", s.handleFleetPlanOperation)
	mux.HandleFunc("/api/operations/rta", s.handleRTAOperation)
	mux.HandleFunc("/api/operations/pools/open-all", s.handleOpenAllPools)
	mux.HandleFunc("/api/operations/pools/close-all", s.handleCloseAllPools)
	mux.HandleFunc("/api/operations/activities/open-all", s.handleOpenAllActivities)
	mux.HandleFunc("/api/operations/activities/close-all", s.handleCloseAllActivities)
	mux.HandleFunc("/api/events", s.handleEvents)
}

func (s *Server) auditAction(action string, uid int32, outcome string, details map[string]any) error {
	if s == nil || s.ops == nil || s.ops.events == nil {
		return errors.New("gm operations state is unavailable")
	}
	level := "info"
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "failure", "error", "failed":
		level = "error"
	case "denied", "rejected":
		level = "warn"
	}
	event := logging.GMEvent{
		Time:    time.Now().UTC(),
		Level:   level,
		Action:  action,
		UID:     uid,
		Message: outcome,
	}
	return s.ops.events.Audit(s.options.AuditPath, event, outcome, details)
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}

	playerCount := 0
	if s != nil && s.store != nil {
		playerCount = s.store.PlayerCount()
	}
	onlineCount := 0
	activeBattles := 0
	if s != nil {
		onlineCount = callCount(s.options.OnlineCount)
		activeBattles = callCount(s.options.ActiveBattleCount)
	}

	var memory goruntime.MemStats
	goruntime.ReadMemStats(&memory)
	lastSaveAt, lastBackupAt := (*string)(nil), (*string)(nil)
	now := time.Now().UTC()
	startedAt := now
	recentEvents := make([]logging.GMEvent, 0)
	if s != nil && s.ops != nil {
		lastSaveAt = s.ops.lastSave()
		lastBackupAt = s.ops.lastBackup()
		if !s.ops.startedAt.IsZero() {
			startedAt = s.ops.startedAt.UTC()
		}
		if s.ops.events != nil {
			allRecent := s.ops.events.Recent()
			const maxOverviewEvents = 8
			startIdx := 0
			if len(allRecent) > maxOverviewEvents {
				startIdx = len(allRecent) - maxOverviewEvents
			}
			recentEvents = make([]logging.GMEvent, 0, len(allRecent)-startIdx)
			for i := len(allRecent) - 1; i >= startIdx; i-- {
				recentEvents = append(recentEvents, allRecent[i])
			}
		}
	}
	uptimeSeconds := int64(now.Sub(startedAt).Seconds())
	if uptimeSeconds < 0 {
		uptimeSeconds = 0
	}

	writeJSON(w, http.StatusOK, struct {
		PlayerCount    int               `json:"playerCount"`
		OnlineCount    int               `json:"onlineCount"`
		ActiveBattles  int               `json:"activeBattles"`
		HeapBytes      uint64            `json:"heapBytes"`
		Goroutines     int               `json:"goroutines"`
		LastSaveAt     *string           `json:"lastSaveAt"`
		LastBackupAt   *string           `json:"lastBackupAt"`
		StartedAt      string            `json:"startedAt"`
		UptimeSeconds  int64             `json:"uptimeSeconds"`
		ServerTime     string            `json:"serverTime"`
		BuildVersion   string            `json:"buildVersion"`
		BuildCommit    string            `json:"buildCommit"`
		VersionSummary string            `json:"versionSummary"`
		RecentEvents   []logging.GMEvent `json:"recentEvents"`
	}{
		PlayerCount:    playerCount,
		OnlineCount:    onlineCount,
		ActiveBattles:  activeBattles,
		HeapBytes:      memory.Alloc,
		Goroutines:     goruntime.NumGoroutine(),
		LastSaveAt:     lastSaveAt,
		LastBackupAt:   lastBackupAt,
		StartedAt:      startedAt.UTC().Format(time.RFC3339),
		UptimeSeconds:  uptimeSeconds,
		ServerTime:     now.In(config.CSTLocation()).Format(time.RFC3339),
		BuildVersion:   logging.BuildVersion,
		BuildCommit:    logging.BuildCommit,
		VersionSummary: logging.VersionSummary(),
		RecentEvents:   recentEvents,
	})
}

func (s *Server) handleSave(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if err := readEmptyJSONObject(w, r); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store unavailable")
		return
	}

	saveErr := s.store.Save()
	savedAt := time.Now().UTC()
	outcome := "success"
	details := map[string]any{"at": savedAt}
	if saveErr != nil {
		outcome = "failure"
		details["reason"] = "store save failed"
	} else if s.ops != nil {
		s.ops.markSave(savedAt)
	}
	auditErr := s.auditAction("ops.save", 0, outcome, details)
	if saveErr != nil {
		writeError(w, http.StatusInternalServerError, "save failed")
		return
	}
	if auditErr != nil {
		writeError(w, http.StatusInternalServerError, "audit write failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"saved": true})
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if err := readEmptyJSONObject(w, r); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if s == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "store unavailable")
		return
	}

	backupPath, backupErr := s.store.GMBackup(s.options.BackupDir)
	createdAt := time.Now().UTC()
	name := ""
	if backupErr == nil {
		name = filepath.Base(filepath.Clean(backupPath))
		if info, err := os.Stat(backupPath); err == nil {
			createdAt = info.ModTime().UTC()
		}
	}

	outcome := "success"
	details := map[string]any{"at": createdAt}
	if backupErr != nil {
		outcome = "failure"
		details["reason"] = "backup export failed"
	} else {
		details["name"] = name
		if s.ops != nil {
			s.ops.markBackup(createdAt)
		}
	}
	auditErr := s.auditAction("ops.backup", 0, outcome, details)
	if backupErr != nil {
		writeError(w, http.StatusInternalServerError, "backup failed")
		return
	}
	if auditErr != nil {
		writeError(w, http.StatusInternalServerError, "audit write failed")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Name      string `json:"name"`
		CreatedAt string `json:"createdAt"`
	}{
		Name:      name,
		CreatedAt: createdAt.Format(time.RFC3339Nano),
	})
}

func readEmptyJSONObject(w http.ResponseWriter, r *http.Request) error {
	var body map[string]json.RawMessage
	if err := readJSON(w, r, &body); err != nil {
		return err
	}
	if body == nil || len(body) != 0 {
		return errInvalidJSON
	}
	return nil
}

func writeReadJSONError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, errJSONBodyTooLarge) {
		status = http.StatusRequestEntityTooLarge
	}
	writeError(w, status, "invalid request")
}

func methodNotAllowed(w http.ResponseWriter, allow string) {
	w.Header().Set("Allow", allow)
	writeError(w, http.StatusMethodNotAllowed, "method not allowed")
}

func callCount(count func() int) (value int) {
	if count == nil {
		return 0
	}
	defer func() {
		if recover() != nil {
			value = 0
		}
	}()
	return count()
}

func (s *operationsState) markSave(at time.Time) {
	s.mu.Lock()
	s.lastSaveAt = at.UTC()
	s.mu.Unlock()
}

func (s *operationsState) markBackup(at time.Time) {
	s.mu.Lock()
	s.lastBackupAt = at.UTC()
	s.mu.Unlock()
}

func (s *operationsState) lastSave() *string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return formatOptionalTime(s.lastSaveAt)
}

func (s *operationsState) lastBackup() *string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return formatOptionalTime(s.lastBackupAt)
}

func formatOptionalTime(value time.Time) *string {
	if value.IsZero() {
		return nil
	}
	formatted := value.UTC().Format(time.RFC3339Nano)
	return &formatted
}
