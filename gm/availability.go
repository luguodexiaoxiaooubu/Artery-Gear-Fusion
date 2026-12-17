package gm

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"server/config"
	"server/storage"
)

type operationStateRequest struct {
	Kind    string  `json:"kind"`
	ID      int32   `json:"id"`
	Mode    string  `json:"mode"`
	Reason  string  `json:"reason"`
	Enabled *bool   `json:"enabled"`
	StartAt *string `json:"startAt"`
	EndAt   *string `json:"endAt"`
	BossID  int32   `json:"bossId"`
}

func (s *Server) handleOperationState(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.cfg == nil {
		writeError(w, http.StatusServiceUnavailable, "运营配置不可用")
		return
	}
	var request operationStateRequest
	if err := readJSON(w, r, &request); err != nil {
		writeReadJSONError(w, err)
		return
	}
	if request.Kind != "pool" && request.Kind != "activity" && request.Kind != "worldboss" {
		writeError(w, http.StatusBadRequest, "kind 必须为 pool、activity 或 worldboss")
		return
	}
	if request.ID <= 0 {
		writeError(w, http.StatusBadRequest, "配置 ID 必须为正整数")
		return
	}
	var schedule config.OperationSchedule
	if request.Enabled != nil {
		if request.Mode != "" {
			writeError(w, http.StatusBadRequest, "排期设置不能同时提交旧版 mode")
			return
		}
		start, err := parseOperationTimestamp(request.StartAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "开始时间"+err.Error())
			return
		}
		end, err := parseOperationTimestamp(request.EndAt)
		if err != nil {
			writeError(w, http.StatusBadRequest, "结束时间"+err.Error())
			return
		}
		if start > 0 && end > 0 && end <= start {
			writeError(w, http.StatusBadRequest, "结束时间必须晚于开始时间")
			return
		}
		if request.Kind != "worldboss" && request.BossID != 0 {
			writeError(w, http.StatusBadRequest, "仅总力作战支持指定 Boss")
			return
		}
		if request.BossID < 0 {
			writeError(w, http.StatusBadRequest, "bossId 不能为负数")
			return
		}
		if request.Kind == "worldboss" && request.BossID > 0 {
			season, ok := s.cfg.WorldBossSeasonByID(request.ID)
			if !ok || season == nil {
				writeError(w, http.StatusNotFound, "总力赛季不存在")
				return
			}
			inGroup := false
			for _, bid := range season.BossGroup {
				if bid == request.BossID {
					inGroup = true
					break
				}
			}
			if !inGroup {
				writeError(w, http.StatusBadRequest, fmt.Sprintf("总力赛季 #%d 不包含 Boss #%d", request.ID, request.BossID))
				return
			}
		}
		schedule = config.OperationSchedule{Enabled: *request.Enabled, StartTime: start, EndTime: end, BossID: request.BossID}
	} else {
		if request.StartAt != nil || request.EndAt != nil || request.BossID != 0 {
			writeError(w, http.StatusBadRequest, "设置排期或指定 Boss 时必须提交 enabled")
			return
		}
		if request.Mode != "auto" && request.Mode != "open" && request.Mode != "closed" {
			writeError(w, http.StatusBadRequest, "请提交启用状态和开放时间")
			return
		}
	}
	request.Reason = strings.TrimSpace(request.Reason)
	if len(request.Reason) > gmReasonLimit {
		writeError(w, http.StatusBadRequest, "操作备注不得超过 256 字节")
		return
	}
	if request.Reason == "" {
		request.Reason = "GM 调整开放模式"
	}
	if !s.operationExists(request.Kind, request.ID) {
		writeError(w, http.StatusNotFound, "卡池或活动不存在")
		return
	}

	s.operationMu.Lock()
	defer s.operationMu.Unlock()
	details := map[string]any{
		"kind": request.Kind, "id": request.ID, "mode": request.Mode,
		"previousMode": s.cfg.OperationMode(request.Kind, request.ID),
		"reason":       request.Reason,
	}
	if request.Enabled != nil {
		details["enabled"] = schedule.Enabled
		details["startTime"] = schedule.StartTime
		details["endTime"] = schedule.EndTime
		details["bossId"] = schedule.BossID
		if previous, ok := s.cfg.OperationSchedule(request.Kind, request.ID); ok {
			details["previousSchedule"] = previous
		}
	}
	const action = "operations.state"
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}
	var saveErr error
	if request.Enabled != nil {
		saveErr = s.cfg.SetOperationSchedule(request.Kind, request.ID, schedule)
	} else {
		saveErr = s.cfg.SetOperationMode(request.Kind, request.ID, request.Mode)
	}
	if saveErr != nil {
		details["error"] = saveErr.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusInternalServerError, "运营设置保存失败，请检查配置路径和审计记录")
		return
	}
	delivery := DeliveryResult{State: "unavailable", ClientApplied: "unknown"}
	if s.options.NotifyOperations != nil {
		delivery = s.options.NotifyOperations(context.WithoutCancel(r.Context()))
		delivery.ClientApplied = "unknown"
	}
	open := s.operationOpen(request.Kind, request.ID, time.Now().Unix())
	appliedSchedule, _ := s.cfg.OperationSchedule(request.Kind, request.ID)
	appliedMode := s.cfg.OperationMode(request.Kind, request.ID)
	details["mode"] = appliedMode
	details["open"] = open
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "设置已保存，结果审计写入失败，请刷新查看实际状态")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Accepted bool           `json:"accepted"`
		Kind     string         `json:"kind"`
		ID       int32          `json:"id"`
		Mode     string         `json:"mode"`
		Open     bool           `json:"open"`
		Enabled  bool           `json:"enabled"`
		StartAt  *string        `json:"startAt"`
		EndAt    *string        `json:"endAt"`
		BossID   int32          `json:"bossId,omitempty"`
		Delivery DeliveryResult `json:"delivery"`
	}{true, request.Kind, request.ID, appliedMode, open, appliedSchedule.Enabled, unixTimeOrNil(appliedSchedule.StartTime), unixTimeOrNil(appliedSchedule.EndTime), appliedSchedule.BossID, delivery})
}

type bulkOperationToggleRequest struct {
	Reason string `json:"reason"`
}

func (s *Server) handleOpenAllPools(w http.ResponseWriter, r *http.Request) {
	s.handleBulkOperationToggle(
		w,
		r,
		"pool",
		"operations.pools.open_all",
		"GM 一键开启全部卡池",
		"批量开启卡池保存失败，请检查配置路径和审计记录",
		func() (int, int, error) { return s.cfg.OpenAllPoolSchedules() },
	)
}

func (s *Server) handleCloseAllPools(w http.ResponseWriter, r *http.Request) {
	s.handleBulkOperationToggle(
		w,
		r,
		"pool",
		"operations.pools.close_all",
		"GM 一键关闭全部卡池",
		"批量关闭卡池保存失败，请检查配置路径和审计记录",
		func() (int, int, error) { return s.cfg.DisableAllPoolSchedules() },
	)
}

func (s *Server) handleOpenAllActivities(w http.ResponseWriter, r *http.Request) {
	s.handleBulkOperationToggle(
		w,
		r,
		"activity",
		"operations.activities.open_all",
		"GM 一键开启全部活动",
		"批量开启活动保存失败，请检查配置路径和审计记录",
		func() (int, int, error) { return s.cfg.OpenAllActivitySchedules() },
	)
}

func (s *Server) handleCloseAllActivities(w http.ResponseWriter, r *http.Request) {
	s.handleBulkOperationToggle(
		w,
		r,
		"activity",
		"operations.activities.close_all",
		"GM 一键关闭全部活动",
		"批量关闭活动保存失败，请检查配置路径和审计记录",
		func() (int, int, error) { return s.cfg.DisableAllActivitySchedules() },
	)
}

func (s *Server) handleBulkOperationToggle(
	w http.ResponseWriter,
	r *http.Request,
	kind string,
	action string,
	defaultReason string,
	saveErrorMessage string,
	apply func() (int, int, error),
) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.cfg == nil {
		writeError(w, http.StatusServiceUnavailable, "运营配置不可用")
		return
	}
	var request bulkOperationToggleRequest
	if r.ContentLength != 0 {
		if err := readJSON(w, r, &request); err != nil {
			writeReadJSONError(w, err)
			return
		}
	}
	request.Reason = strings.TrimSpace(request.Reason)
	if len(request.Reason) > gmReasonLimit {
		writeError(w, http.StatusBadRequest, "操作备注不得超过 256 字节")
		return
	}
	if request.Reason == "" {
		request.Reason = defaultReason
	}

	s.operationMu.Lock()
	defer s.operationMu.Unlock()

	details := map[string]any{
		"kind":   kind,
		"reason": request.Reason,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}
	changed, total, err := apply()
	if err != nil {
		details["error"] = err.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusInternalServerError, saveErrorMessage)
		return
	}
	delivery := DeliveryResult{State: "unavailable", ClientApplied: "unknown"}
	if s.options.NotifyOperations != nil {
		delivery = s.options.NotifyOperations(context.WithoutCancel(r.Context()))
		delivery.ClientApplied = "unknown"
	}
	details["changed"] = changed
	details["total"] = total
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "设置已保存，结果审计写入失败，请刷新查看实际状态")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Accepted bool           `json:"accepted"`
		Changed  int            `json:"changed"`
		Total    int            `json:"total"`
		Delivery DeliveryResult `json:"delivery"`
	}{true, changed, total, delivery})
}

func (s *Server) operationExists(kind string, id int32) bool {
	if kind == "pool" {
		pool, ok := s.cfg.GetCardpool(id)
		return ok && pool != nil
	}
	if kind == "worldboss" {
		season, ok := s.cfg.WorldBossSeasonByID(id)
		return ok && season != nil
	}
	event, ok := s.cfg.GetActivityEvent(id)
	return ok && event != nil
}

func (s *Server) operationOpen(kind string, id int32, now int64) bool {
	if kind == "pool" {
		pool, ok := s.cfg.GetCardpool(id)
		return ok && pool != nil && s.cfg.OperationEnabledAt(kind, id, now, storage.GachaPoolOpenAt(pool, now))
	}
	if kind == "worldboss" {
		return s.cfg.WorldBossSeasonOpenAt(id, now)
	}
	return s.cfg.ActivityOpenAt(id, now)
}

func parseOperationTimestamp(value *string) (int64, error) {
	if value == nil || strings.TrimSpace(*value) == "" {
		return 0, nil
	}
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(*value))
	if err != nil {
		return 0, fmt.Errorf("须为带时区的日期时间")
	}
	if parsed.Nanosecond() != 0 {
		return 0, fmt.Errorf("须精确到秒")
	}
	seconds := parsed.Unix()
	if seconds <= 0 || seconds > 2147483647 {
		return 0, fmt.Errorf("须在 1970-01-01 至 2038-01-19 的可用范围内")
	}
	return seconds, nil
}
