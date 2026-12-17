package logging

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	gmSubscriberBuffer = 64
	gmEventTextLimit   = 512
	gmAuditFieldLimit  = 64
)

// GMEvent is the only structured event shape exposed by the GM event stream.
// Raw application log lines are deliberately not part of this type.
type GMEvent struct {
	Time    time.Time `json:"time"`
	Level   string    `json:"level"`
	Action  string    `json:"action"`
	UID     int32     `json:"uid"`
	Cmd     int32     `json:"cmd"`
	Message string    `json:"message"`
}

// GMEventStream keeps a bounded recent history and non-blocking subscriber
// queues. A slow browser therefore cannot block audit writes or game work.
type GMEventStream struct {
	mu          sync.Mutex
	capacity    int
	recent      []GMEvent
	subscribers map[chan GMEvent]struct{}
	closed      bool
	auditMu     sync.Mutex
}

func NewGMEventStream(capacity int) *GMEventStream {
	if capacity < 16 {
		capacity = 16
	}
	if capacity > 4096 {
		capacity = 4096
	}
	return &GMEventStream{
		capacity:    capacity,
		recent:      make([]GMEvent, 0, capacity),
		subscribers: make(map[chan GMEvent]struct{}),
	}
}

func (s *GMEventStream) Publish(event GMEvent) {
	if s == nil {
		return
	}
	event = normalizeGMEvent(event)

	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.recent) == s.capacity {
		copy(s.recent, s.recent[1:])
		s.recent[len(s.recent)-1] = event
	} else {
		s.recent = append(s.recent, event)
	}
	for subscriber := range s.subscribers {
		select {
		case subscriber <- event:
		default:
		}
	}
}

// ObserveGameEvent is the safe association hook for already-structured server
// events. Callers provide component/level/IDs/message explicitly and never pass
// a complete request, response, token, Cookie, URL, or raw log line.
func (s *GMEventStream) ObserveGameEvent(component, level string, uid, cmd int32, message string) {
	if s == nil {
		return
	}
	s.Publish(GMEvent{
		Time:    time.Now().UTC(),
		Level:   level,
		Action:  component,
		UID:     uid,
		Cmd:     cmd,
		Message: message,
	})
}

func (s *GMEventStream) Subscribe(ctx context.Context) ([]GMEvent, <-chan GMEvent, func()) {
	if s == nil {
		closed := make(chan GMEvent)
		close(closed)
		return nil, closed, func() {}
	}

	s.mu.Lock()
	backlog := append([]GMEvent(nil), s.recent...)
	if s.closed {
		s.mu.Unlock()
		closed := make(chan GMEvent)
		close(closed)
		return backlog, closed, func() {}
	}
	queue := make(chan GMEvent, len(backlog)+gmSubscriberBuffer)
	s.subscribers[queue] = struct{}{}
	s.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.mu.Lock()
			if _, ok := s.subscribers[queue]; ok {
				delete(s.subscribers, queue)
				close(queue)
			}
			s.mu.Unlock()
		})
	}
	stop := context.AfterFunc(ctx, cancel)
	return backlog, queue, func() {
		stop()
		cancel()
	}
}

// Close closes all active event stream subscribers so SSE handlers exit immediately on shutdown.
func (s *GMEventStream) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	s.closed = true
	for subscriber := range s.subscribers {
		delete(s.subscribers, subscriber)
		close(subscriber)
	}
}

func (s *GMEventStream) Recent() []GMEvent {
	if s == nil {
		return []GMEvent{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]GMEvent(nil), s.recent...)
}

// Audit appends one independently encoded slog JSONL record, then publishes the
// safe stream event. The file error returned is the real persistence failure so
// GM write handlers can fail closed when the audit cannot be saved.
func (s *GMEventStream) Audit(path string, event GMEvent, outcome string, details map[string]any) error {
	if s == nil {
		return errors.New("gm event stream is nil")
	}
	if strings.TrimSpace(path) == "" {
		return errors.New("gm audit path is empty")
	}

	event = normalizeGMEvent(event)
	outcome = safeEventText(outcome, gmAuditFieldLimit)
	details = SanitizeAuditDetails(details)

	s.auditMu.Lock()
	err := s.writeAuditRecordLocked(path, event, outcome, details)
	s.auditMu.Unlock()
	if err != nil {
		return err
	}
	LogAudit("action=%s uid=%d outcome=%s msg=%s", event.Action, event.UID, outcome, event.Message)
	s.Publish(event)
	return nil
}

func (s *GMEventStream) writeAuditRecordLocked(path string, event GMEvent, outcome string, details map[string]any) error {
	cleanPath := filepath.Clean(path)
	if info, err := os.Lstat(cleanPath); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("gm audit path is not a regular file: %s", cleanPath)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect gm audit path: %w", err)
	}

	dir := filepath.Dir(cleanPath)
	if dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("create gm audit directory: %w", err)
		}
	}
	file, err := os.OpenFile(cleanPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("open gm audit file: %w", err)
	}

	handler := slog.NewJSONHandler(file, &slog.HandlerOptions{Level: slog.LevelInfo})
	record := slog.NewRecord(time.Now().UTC(), slog.LevelInfo, "gm_audit", 0)
	record.AddAttrs(
		slog.String("action", event.Action),
		slog.Int("uid", int(event.UID)),
		slog.String("outcome", outcome),
		slog.Any("details", details),
	)
	writeErr := handler.Handle(context.Background(), record)
	closeErr := file.Close()
	return errors.Join(writeErr, closeErr)
}

// SanitizeAuditDetails keeps only bounded scalar/map/list values and rejects
// credential-shaped keys. It intentionally does not use fmt.Stringer because a
// type's String method may expose secrets or render raw request bodies.
func SanitizeAuditDetails(details map[string]any) map[string]any {
	out := make(map[string]any)
	if len(details) == 0 {
		return out
	}

	keys := make([]string, 0, len(details))
	for key := range details {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if len(out) >= 32 || !safeAuditKey(key) {
			continue
		}
		if value, ok := sanitizeAuditValue(details[key], 0); ok {
			out[key] = value
		}
	}
	return out
}

func sanitizeAuditValue(value any, depth int) (any, bool) {
	if depth > 3 {
		return nil, false
	}
	switch typed := value.(type) {
	case nil:
		return nil, true
	case bool:
		return typed, true
	case string:
		return scrubSecretText(typed), true
	case time.Time:
		return typed.UTC().Format(time.RFC3339Nano), true
	case int:
		return typed, true
	case int8:
		return typed, true
	case int16:
		return typed, true
	case int32:
		return typed, true
	case int64:
		return typed, true
	case uint:
		return typed, true
	case uint8:
		return typed, true
	case uint16:
		return typed, true
	case uint32:
		return typed, true
	case uint64:
		return typed, true
	case float32:
		return typed, true
	case float64:
		return typed, true
	case []string:
		if len(typed) > 32 {
			typed = typed[:32]
		}
		out := make([]string, len(typed))
		for i := range typed {
			out[i] = scrubSecretText(typed[i])
		}
		return out, true
	case []any:
		if len(typed) > 32 {
			typed = typed[:32]
		}
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			if clean, ok := sanitizeAuditValue(item, depth+1); ok {
				out = append(out, clean)
			}
		}
		return out, true
	case map[string]string:
		out := make(map[string]string)
		for key, item := range typed {
			if len(out) >= 32 || !safeAuditKey(key) {
				continue
			}
			out[key] = scrubSecretText(item)
		}
		return out, true
	case map[string]any:
		return SanitizeAuditDetails(typed), true
	default:
		return nil, false
	}
}

func safeAuditKey(key string) bool {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > gmAuditFieldLimit {
		return false
	}
	lower := strings.ToLower(key)
	for _, marker := range []string{
		"authorization", "cookie", "csrf", "pass", "secret", "session", "signature", "token",
	} {
		if strings.Contains(lower, marker) {
			return false
		}
	}
	for _, r := range key {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-' && r != '.' {
			return false
		}
	}
	return true
}

func scrubSecretText(value string) string {
	value = safeEventText(value, gmEventTextLimit)
	lower := strings.ToLower(value)
	for _, marker := range []string{
		"authorization:", "bearer ", "cookie:", "session=", "session:", "signature=", "signature:", "token=", "token:",
	} {
		if strings.Contains(lower, marker) {
			return "[redacted]"
		}
	}
	return value
}

func normalizeGMEvent(event GMEvent) GMEvent {
	if event.Time.IsZero() {
		event.Time = time.Now().UTC()
	} else {
		event.Time = event.Time.UTC()
	}
	event.Level = normalizeGMLevel(event.Level)
	event.Action = safeEventText(event.Action, gmAuditFieldLimit)
	if event.Action == "" {
		event.Action = "event"
	}
	event.Message = scrubSecretText(event.Message)
	return event
}

func normalizeGMLevel(level string) string {
	switch strings.ToLower(strings.TrimSpace(level)) {
	case "debug":
		return "debug"
	case "warn", "warning":
		return "warn"
	case "error", "fatal", "panic":
		return "error"
	default:
		return "info"
	}
}

func safeEventText(value string, limit int) string {
	value = strings.ToValidUTF8(value, "")
	value = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, value)
	value = strings.Join(strings.Fields(value), " ")
	if limit <= 0 || len(value) <= limit {
		return value
	}
	cut := limit
	for cut > 0 && !utf8.ValidString(value[:cut]) {
		cut--
	}
	return value[:cut]
}
