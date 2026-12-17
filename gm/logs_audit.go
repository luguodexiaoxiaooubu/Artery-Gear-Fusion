package gm

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"server/logging"
)

const (
	gmDefaultLogTailLines = 200
	gmMaxLogTailLines     = 2000
	gmMaxLogCategoryLen   = 64
	gmMaxLogKeywordLen    = 128

	gmDefaultAuditLimit = 100
	gmMaxAuditLimit     = 500
	gmMaxAuditReadBytes = 4 << 20 // 4 MiB tail window to bound memory on large audit logs

	gmDefaultUserLogLimit = 200
	gmMaxUserLogLimit     = 500
)

// CategoryLogEntry describes one categorized server log file exposed to GM UI.
type CategoryLogEntry struct {
	Name        string `json:"name"`
	Filename    string `json:"filename"`
	Description string `json:"description"`
	SizeBytes   int64  `json:"sizeBytes"`
	ModTime     string `json:"modTime"`
	BackupCount int    `json:"backupCount"`
	Active      bool   `json:"active"`
}

// UserLogEntry describes one per-player log file under logs/users/<uid>.log.
type UserLogEntry struct {
	UID         int32  `json:"uid"`
	PlayerName  string `json:"playerName,omitempty"`
	Account     string `json:"account,omitempty"`
	Online      bool   `json:"online"`
	Filename    string `json:"filename"`
	SizeBytes   int64  `json:"sizeBytes"`
	ModTime     string `json:"modTime"`
	BackupCount int    `json:"backupCount"`
	Active      bool   `json:"active"`
}

// GMAuditEntry represents one parsed JSONL record from GM's persisted audit log.
type GMAuditEntry struct {
	Time    string         `json:"time"`
	Level   string         `json:"level"`
	Action  string         `json:"action"`
	UID     int32          `json:"uid"`
	Outcome string         `json:"outcome"`
	Details map[string]any `json:"details,omitempty"`
}

func (s *Server) registerLogsAndAudit(mux *http.ServeMux) {
	mux.HandleFunc("/api/logs/categories", s.handleLogCategories)
	mux.HandleFunc("/api/logs/tail", s.handleLogTail)
	mux.HandleFunc("/api/logs/users", s.handleUserLogs)
	mux.HandleFunc("/api/logs/users/tail", s.handleUserLogTail)
	mux.HandleFunc("/api/audit", s.handleAuditHistory)
}

// isValidLogCategoryName strictly allows only [a-zA-Z0-9_-] to prevent any path traversal.
func isValidLogCategoryName(name string) bool {
	if name == "" || len(name) > gmMaxLogCategoryLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
		isDigit := c >= '0' && c <= '9'
		if !isAlpha && !isDigit && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func (s *Server) listCategoryLogs() ([]CategoryLogEntry, bool) {
	if s != nil && s.options.ListCategoryLogs != nil {
		list := callListCategoryLogs(s.options.ListCategoryLogs)
		if list == nil {
			list = make([]CategoryLogEntry, 0)
		}
		return list, true
	}
	return defaultListCategoryLogs()
}

func (s *Server) readCategoryLogTail(category string, maxLines int, keyword string) ([]string, bool, bool, error) {
	if s != nil && s.options.ReadCategoryLogTail != nil {
		lines, err := callReadCategoryLogTail(s.options.ReadCategoryLogTail, category, maxLines, keyword)
		return lines, false, true, err
	}
	return defaultReadCategoryLogTail(category, maxLines, keyword)
}

func callListCategoryLogs(fn func() []CategoryLogEntry) (out []CategoryLogEntry) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	return fn()
}

func callReadCategoryLogTail(fn func(string, int, string) ([]string, error), category string, maxLines int, keyword string) (lines []string, err error) {
	defer func() {
		if recover() != nil {
			lines = nil
			err = errors.New("log tail reader panicked")
		}
	}()
	return fn(category, maxLines, keyword)
}

// Default hooks wired directly to server/logging categorized log APIs.
func defaultListCategoryLogs() ([]CategoryLogEntry, bool) {
	raw := logging.ListCategoryLogs()
	out := make([]CategoryLogEntry, 0, len(raw))
	for _, info := range raw {
		modTime := ""
		if !info.ModTime.IsZero() {
			modTime = info.ModTime.UTC().Format(time.RFC3339)
		}
		out = append(out, CategoryLogEntry{
			Name:        info.Name,
			Filename:    info.Filename,
			Description: info.Description,
			SizeBytes:   info.SizeBytes,
			ModTime:     modTime,
			BackupCount: info.BackupCount,
			Active:      info.Active,
		})
	}
	return out, true
}

func defaultReadCategoryLogTail(category string, maxLines int, keyword string) ([]string, bool, bool, error) {
	res, err := logging.ReadCategoryLogTailWithResult(category, maxLines, keyword)
	return res.Lines, res.Truncated, true, err
}

func (s *Server) listUserLogs() ([]UserLogEntry, bool) {
	if s != nil && s.options.ListUserLogs != nil {
		list := callListUserLogs(s.options.ListUserLogs)
		if list == nil {
			list = make([]UserLogEntry, 0)
		}
		return list, true
	}
	return defaultListUserLogs()
}

func (s *Server) readUserLogTail(uid int32, maxLines int, keyword string) ([]string, bool, bool, error) {
	if s != nil && s.options.ReadUserLogTail != nil {
		lines, err := callReadUserLogTail(s.options.ReadUserLogTail, uid, maxLines, keyword)
		return lines, false, true, err
	}
	return defaultReadUserLogTail(uid, maxLines, keyword)
}

func callListUserLogs(fn func() []UserLogEntry) (out []UserLogEntry) {
	defer func() {
		if recover() != nil {
			out = nil
		}
	}()
	return fn()
}

func callReadUserLogTail(fn func(int32, int, string) ([]string, error), uid int32, maxLines int, keyword string) (lines []string, err error) {
	defer func() {
		if recover() != nil {
			lines = nil
			err = errors.New("user log tail reader panicked")
		}
	}()
	return fn(uid, maxLines, keyword)
}

func defaultListUserLogs() ([]UserLogEntry, bool) {
	raw := logging.ListUserLogs()
	out := make([]UserLogEntry, 0, len(raw))
	for _, info := range raw {
		modTime := ""
		if !info.ModTime.IsZero() {
			modTime = info.ModTime.UTC().Format(time.RFC3339)
		}
		out = append(out, UserLogEntry{
			UID:         info.UID,
			Filename:    info.Filename,
			SizeBytes:   info.SizeBytes,
			ModTime:     modTime,
			BackupCount: info.BackupCount,
			Active:      info.Active,
		})
	}
	return out, true
}

func defaultReadUserLogTail(uid int32, maxLines int, keyword string) ([]string, bool, bool, error) {
	res, err := logging.ReadUserLogTailWithResult(uid, maxLines, keyword)
	return res.Lines, res.Truncated, true, err
}

func parsePositiveLogUID(raw string) (int32, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 10 {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	parsed, err := strconv.ParseInt(trimmed, 10, 32)
	if err != nil || parsed <= 0 {
		return 0, false
	}
	return int32(parsed), true
}

func (s *Server) handleUserLogs(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	values := r.URL.Query()
	query, _, okQ := parseSingleQueryParam(values, "q")
	if !okQ || len(query) > gmSearchQueryLimit {
		writeError(w, http.StatusBadRequest, "搜索词无效或过长")
		return
	}
	queryTrim := strings.TrimSpace(query)
	queryLower := strings.ToLower(queryTrim)

	onlineOnly := false
	if rawOnline, present, okOnline := parseSingleQueryParam(values, "onlineOnly"); present {
		if !okOnline {
			writeError(w, http.StatusBadRequest, "onlineOnly 参数重复")
			return
		}
		switch strings.ToLower(strings.TrimSpace(rawOnline)) {
		case "", "0", "false":
			onlineOnly = false
		case "1", "true":
			onlineOnly = true
		default:
			writeError(w, http.StatusBadRequest, "onlineOnly 必须是 0/1/true/false")
			return
		}
	}

	limit := gmDefaultUserLogLimit
	if rawLimit, present, okLimit := parseSingleQueryParam(values, "limit"); present {
		if !okLimit {
			writeError(w, http.StatusBadRequest, "limit 参数重复")
			return
		}
		trimmed := strings.TrimSpace(rawLimit)
		if trimmed != "" {
			parsed, err := strconv.Atoi(trimmed)
			if err != nil || parsed < 1 || parsed > gmMaxUserLogLimit {
				writeError(w, http.StatusBadRequest, "limit 必须是 1 到 500 的整数")
				return
			}
			limit = parsed
		}
	}

	users, supported := s.listUserLogs()
	if users == nil {
		users = make([]UserLogEntry, 0)
	}
	totalAll := len(users)

	// Enrich with player nickname/account and live online status.
	uids := make([]int32, 0, len(users))
	for _, u := range users {
		if u.UID > 0 {
			uids = append(uids, u.UID)
		}
	}
	briefs := s.store.LookupGMPlayerBriefs(uids)
	onlineMap := s.onlinePlayerMap()

	filtered := make([]UserLogEntry, 0, min(len(users), limit))
	matchedTotal := 0
	for _, entry := range users {
		if brief, ok := briefs[entry.UID]; ok {
			if entry.PlayerName == "" {
				entry.PlayerName = brief.Nickname
			}
			if entry.Account == "" {
				entry.Account = brief.Account
			}
		}
		if _, isOnline := onlineMap[entry.UID]; isOnline {
			entry.Online = true
		}
		if entry.Filename == "" && entry.UID > 0 {
			entry.Filename = strconv.FormatInt(int64(entry.UID), 10) + ".log"
		}
		if onlineOnly && !entry.Online {
			continue
		}
		if queryLower != "" {
			uidStr := strconv.FormatInt(int64(entry.UID), 10)
			if !strings.Contains(uidStr, queryLower) &&
				!strings.Contains(strings.ToLower(entry.PlayerName), queryLower) &&
				!strings.Contains(strings.ToLower(entry.Account), queryLower) {
				continue
			}
		}
		matchedTotal++
		if len(filtered) < limit {
			filtered = append(filtered, entry)
		}
	}

	enabled := logging.UserLogsEnabled()
	if s != nil && s.options.ListUserLogs != nil {
		enabled = true
	}

	writeJSON(w, http.StatusOK, struct {
		Users      []UserLogEntry `json:"users"`
		Total      int            `json:"total"`
		TotalAll   int            `json:"totalAll"`
		Enabled    bool           `json:"enabled"`
		Supported  bool           `json:"supported"`
		CapturedAt string         `json:"capturedAt"`
	}{
		Users:      filtered,
		Total:      matchedTotal,
		TotalAll:   totalAll,
		Enabled:    enabled,
		Supported:  supported,
		CapturedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleUserLogTail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	values := r.URL.Query()
	rawUID, hasUID, okUID := parseSingleQueryParam(values, "uid")
	if !hasUID || !okUID {
		writeError(w, http.StatusBadRequest, "必须指定唯一的 uid 参数")
		return
	}
	uid, validUID := parsePositiveLogUID(rawUID)
	if !validUID {
		writeError(w, http.StatusBadRequest, "uid 必须是正整数")
		return
	}

	maxLines := gmDefaultLogTailLines
	if rawLines, hasLines, okLines := parseSingleQueryParam(values, "lines"); hasLines {
		if !okLines {
			writeError(w, http.StatusBadRequest, "lines 参数重复")
			return
		}
		trimmed := strings.TrimSpace(rawLines)
		if trimmed != "" {
			parsed, err := strconv.Atoi(trimmed)
			if err != nil || parsed < 1 || parsed > gmMaxLogTailLines {
				writeError(w, http.StatusBadRequest, "lines 必须是 1 到 2000 的整数")
				return
			}
			maxLines = parsed
		}
	}

	keyword := ""
	if rawKW, hasKW, okKW := parseSingleQueryParam(values, "keyword"); hasKW {
		if !okKW {
			writeError(w, http.StatusBadRequest, "keyword 参数重复")
			return
		}
		keyword = strings.TrimSpace(rawKW)
		if len(keyword) > gmMaxLogKeywordLen {
			writeError(w, http.StatusBadRequest, "关键词过长")
			return
		}
	}

	lines, truncated, supported, err := s.readUserLogTail(uid, maxLines, keyword)
	if !supported {
		writeError(w, http.StatusServiceUnavailable, "按玩家日志读取服务未就绪")
		return
	}
	if err != nil {
		if errors.Is(err, logging.ErrInvalidLogUID) {
			writeError(w, http.StatusBadRequest, "uid 非法")
			return
		}
		if errors.Is(err, os.ErrNotExist) {
			lines = make([]string, 0)
		} else {
			writeError(w, http.StatusInternalServerError, "读取玩家日志失败")
			return
		}
	}
	if lines == nil {
		lines = make([]string, 0)
	}

	playerName := ""
	if briefs := s.store.LookupGMPlayerBriefs([]int32{uid}); len(briefs) > 0 {
		playerName = briefs[uid].Nickname
	}
	enabled := logging.UserLogsEnabled()
	if s != nil && s.options.ReadUserLogTail != nil {
		enabled = true
	}

	writeJSON(w, http.StatusOK, struct {
		UID        int32    `json:"uid"`
		PlayerName string   `json:"playerName,omitempty"`
		Filename   string   `json:"filename"`
		Lines      []string `json:"lines"`
		Count      int      `json:"count"`
		MaxLines   int      `json:"maxLines"`
		Keyword    string   `json:"keyword"`
		Truncated  bool     `json:"truncated"`
		Enabled    bool     `json:"enabled"`
		CapturedAt string   `json:"capturedAt"`
	}{
		UID:        uid,
		PlayerName: playerName,
		Filename:   strconv.FormatInt(int64(uid), 10) + ".log",
		Lines:      lines,
		Count:      len(lines),
		MaxLines:   maxLines,
		Keyword:    keyword,
		Truncated:  truncated,
		Enabled:    enabled,
		CapturedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleLogCategories(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	categories, supported := s.listCategoryLogs()
	if categories == nil {
		categories = make([]CategoryLogEntry, 0)
	}
	writeJSON(w, http.StatusOK, struct {
		Categories []CategoryLogEntry `json:"categories"`
		Supported  bool               `json:"supported"`
		CapturedAt string             `json:"capturedAt"`
	}{
		Categories: categories,
		Supported:  supported,
		CapturedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func parseSingleQueryParam(values map[string][]string, key string) (string, bool, bool) {
	raw, exists := values[key]
	if !exists {
		return "", false, true
	}
	if len(raw) != 1 {
		return "", true, false
	}
	return raw[0], true, true
}

func (s *Server) handleLogTail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	values := r.URL.Query()
	rawCat, hasCat, okCat := parseSingleQueryParam(values, "category")
	if !hasCat || !okCat {
		writeError(w, http.StatusBadRequest, "必须指定唯一的 category 参数")
		return
	}
	category := strings.TrimSpace(rawCat)
	if !isValidLogCategoryName(category) {
		writeError(w, http.StatusBadRequest, "日志分类名非法")
		return
	}

	maxLines := gmDefaultLogTailLines
	if rawLines, hasLines, okLines := parseSingleQueryParam(values, "lines"); hasLines {
		if !okLines {
			writeError(w, http.StatusBadRequest, "lines 参数重复")
			return
		}
		trimmed := strings.TrimSpace(rawLines)
		if trimmed != "" {
			parsed, err := strconv.Atoi(trimmed)
			if err != nil || parsed < 1 || parsed > gmMaxLogTailLines {
				writeError(w, http.StatusBadRequest, "lines 必须是 1 到 2000 的整数")
				return
			}
			maxLines = parsed
		}
	}

	keyword := ""
	if rawKW, hasKW, okKW := parseSingleQueryParam(values, "keyword"); hasKW {
		if !okKW {
			writeError(w, http.StatusBadRequest, "keyword 参数重复")
			return
		}
		keyword = strings.TrimSpace(rawKW)
		if len(keyword) > gmMaxLogKeywordLen {
			writeError(w, http.StatusBadRequest, "关键词过长")
			return
		}
	}

	// Defense-in-depth: if registered categories are known, enforce allowlist before reading.
	if categories, supported := s.listCategoryLogs(); supported && len(categories) > 0 {
		found := false
		for _, c := range categories {
			if c.Name == category {
				found = true
				break
			}
		}
		if !found {
			writeError(w, http.StatusNotFound, "未知的日志分类")
			return
		}
	}

	lines, truncated, supported, err := s.readCategoryLogTail(category, maxLines, keyword)
	if !supported {
		writeError(w, http.StatusServiceUnavailable, "分类日志读取服务未就绪")
		return
	}
	if err != nil {
		msg := strings.ToLower(err.Error())
		if errors.Is(err, logging.ErrUnknownLogCategory) || strings.Contains(msg, "unknown") || strings.Contains(msg, "invalid") || strings.Contains(msg, "not found") || errors.Is(err, os.ErrNotExist) {
			writeError(w, http.StatusNotFound, "未知的日志分类或日志文件不存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "读取分类日志失败")
		return
	}
	if lines == nil {
		lines = make([]string, 0)
	}

	writeJSON(w, http.StatusOK, struct {
		Category   string   `json:"category"`
		Lines      []string `json:"lines"`
		Count      int      `json:"count"`
		MaxLines   int      `json:"maxLines"`
		Keyword    string   `json:"keyword"`
		Truncated  bool     `json:"truncated"`
		CapturedAt string   `json:"capturedAt"`
	}{
		Category:   category,
		Lines:      lines,
		Count:      len(lines),
		MaxLines:   maxLines,
		Keyword:    keyword,
		Truncated:  truncated,
		CapturedAt: time.Now().UTC().Format(time.RFC3339),
	})
}

func (s *Server) handleAuditHistory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	values := r.URL.Query()
	actionFilter, _, okAction := parseSingleQueryParam(values, "action")
	if !okAction || len(actionFilter) > gmMaxQueryLength {
		writeError(w, http.StatusBadRequest, "action 参数无效")
		return
	}
	actionFilter = strings.ToLower(strings.TrimSpace(actionFilter))

	outcomeFilter, _, okOutcome := parseSingleQueryParam(values, "outcome")
	if !okOutcome || len(outcomeFilter) > gmMaxQueryLength {
		writeError(w, http.StatusBadRequest, "outcome 参数无效")
		return
	}
	outcomeFilter = strings.ToLower(strings.TrimSpace(outcomeFilter))

	keyword, _, okQ := parseSingleQueryParam(values, "q")
	if !okQ || len(keyword) > gmSearchQueryLimit {
		writeError(w, http.StatusBadRequest, "搜索词过长")
		return
	}
	keywordLower := strings.ToLower(strings.TrimSpace(keyword))

	var uidFilter int32
	hasUID := false
	if rawUID, present, okUID := parseSingleQueryParam(values, "uid"); present {
		if !okUID {
			writeError(w, http.StatusBadRequest, "uid 参数无效")
			return
		}
		trimmed := strings.TrimSpace(rawUID)
		if trimmed != "" {
			parsed, err := strconv.ParseInt(trimmed, 10, 32)
			if err != nil || parsed < 0 {
				writeError(w, http.StatusBadRequest, "uid 必须是非负整数")
				return
			}
			uidFilter = int32(parsed)
			hasUID = true
		}
	}

	limit := gmDefaultAuditLimit
	if rawLimit, present, okLimit := parseSingleQueryParam(values, "limit"); present {
		if !okLimit {
			writeError(w, http.StatusBadRequest, "limit 参数无效")
			return
		}
		trimmed := strings.TrimSpace(rawLimit)
		if trimmed != "" {
			parsed, err := strconv.Atoi(trimmed)
			if err != nil || parsed < 1 || parsed > gmMaxAuditLimit {
				writeError(w, http.StatusBadRequest, "limit 必须是 1 到 500 的整数")
				return
			}
			limit = parsed
		}
	}

	entries, actions, totalScanned, err := readGMAuditEntries(s.options.AuditPath)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取审计日志失败")
		return
	}

	matched := make([]GMAuditEntry, 0, min(limit, len(entries)))
	totalMatched := 0
	// entries are in file order (oldest -> newest); scan newest-first.
	for i := len(entries) - 1; i >= 0; i-- {
		entry := entries[i]
		if actionFilter != "" && !strings.Contains(strings.ToLower(entry.Action), actionFilter) {
			continue
		}
		if outcomeFilter != "" && strings.ToLower(entry.Outcome) != outcomeFilter {
			continue
		}
		if hasUID && entry.UID != uidFilter {
			continue
		}
		if keywordLower != "" && !auditEntryMatchesKeyword(entry, keywordLower) {
			continue
		}
		totalMatched++
		if len(matched) < limit {
			matched = append(matched, entry)
		}
	}

	writeJSON(w, http.StatusOK, struct {
		Entries      []GMAuditEntry `json:"entries"`
		TotalMatched int            `json:"totalMatched"`
		TotalScanned int            `json:"totalScanned"`
		Actions      []string       `json:"actions"`
		CapturedAt   string         `json:"capturedAt"`
	}{
		Entries:      matched,
		TotalMatched: totalMatched,
		TotalScanned: totalScanned,
		Actions:      actions,
		CapturedAt:   time.Now().UTC().Format(time.RFC3339),
	})
}

func auditEntryMatchesKeyword(entry GMAuditEntry, keywordLower string) bool {
	if strings.Contains(strings.ToLower(entry.Action), keywordLower) ||
		strings.Contains(strings.ToLower(entry.Outcome), keywordLower) ||
		strings.Contains(strings.ToLower(entry.Time), keywordLower) ||
		strings.Contains(strconv.FormatInt(int64(entry.UID), 10), keywordLower) {
		return true
	}
	if len(entry.Details) > 0 {
		if raw, err := json.Marshal(entry.Details); err == nil {
			if strings.Contains(strings.ToLower(string(raw)), keywordLower) {
				return true
			}
		}
	}
	return false
}

func readGMAuditEntries(auditPath string) ([]GMAuditEntry, []string, int, error) {
	clean := strings.TrimSpace(auditPath)
	if clean == "" {
		return make([]GMAuditEntry, 0), make([]string, 0), 0, nil
	}
	file, err := os.Open(filepath.Clean(clean))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return make([]GMAuditEntry, 0), make([]string, 0), 0, nil
		}
		return nil, nil, 0, err
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return nil, nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return make([]GMAuditEntry, 0), make([]string, 0), 0, nil
	}

	var reader io.Reader = file
	discardFirstLine := false
	if info.Size() > gmMaxAuditReadBytes {
		if _, seekErr := file.Seek(info.Size()-gmMaxAuditReadBytes, io.SeekStart); seekErr == nil {
			discardFirstLine = true
		}
	}
	rawBytes, err := io.ReadAll(io.LimitReader(reader, gmMaxAuditReadBytes+64*1024))
	if err != nil {
		return nil, nil, 0, err
	}

	scanner := bufio.NewScanner(bytes.NewReader(rawBytes))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if discardFirstLine {
		scanner.Scan()
	}

	entries := make([]GMAuditEntry, 0, 128)
	actionSet := make(map[string]struct{})
	totalScanned := 0
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		totalScanned++
		var raw struct {
			Time    string         `json:"time"`
			Level   string         `json:"level"`
			Action  string         `json:"action"`
			UID     int32          `json:"uid"`
			Outcome string         `json:"outcome"`
			Details map[string]any `json:"details"`
		}
		if err := json.Unmarshal(line, &raw); err != nil {
			continue
		}
		if raw.Action == "" && raw.Time == "" {
			continue
		}
		if raw.Action != "" {
			actionSet[raw.Action] = struct{}{}
		}
		entries = append(entries, GMAuditEntry{
			Time:    raw.Time,
			Level:   strings.ToLower(strings.TrimSpace(raw.Level)),
			Action:  raw.Action,
			UID:     raw.UID,
			Outcome: raw.Outcome,
			Details: raw.Details,
		})
	}
	actions := make([]string, 0, len(actionSet))
	for a := range actionSet {
		actions = append(actions, a)
	}
	sort.Strings(actions)
	return entries, actions, totalScanned, nil
}
