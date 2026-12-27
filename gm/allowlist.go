package gm

import (
	"net/http"
	"strings"

	"server/logging"
)

// LoginAllowlistDevice mirrors one bound device record for GM allowlist management.
type LoginAllowlistDevice struct {
	DeviceID    string `json:"deviceId"`
	DeviceModel string `json:"deviceModel,omitempty"`
	BoundAt     string `json:"boundAt"`
	LastSeenAt  string `json:"lastSeenAt"`
	LastIP      string `json:"lastIp,omitempty"`
}

// LoginAllowlistAccountView represents one allowlisted account rule and its bound devices.
type LoginAllowlistAccountView struct {
	Account             string                 `json:"account"`
	Note                string                 `json:"note,omitempty"`
	Disabled            bool                   `json:"disabled"`
	MaxDevices          *int                   `json:"maxDevices,omitempty"`
	EffectiveMaxDevices int                    `json:"effectiveMaxDevices"`
	AllowedDevices      []string               `json:"allowedDevices,omitempty"`
	BoundDevices        []LoginAllowlistDevice `json:"boundDevices,omitempty"`
}

// LoginAllowlistSnapshot is returned by GET /api/allowlist and all allowlist mutations.
type LoginAllowlistSnapshot struct {
	Configured        bool                              `json:"configured"`
	FilePath          string                            `json:"filePath"`
	BindingsPath      string                            `json:"bindingsPath"`
	OnlineStrict      bool                              `json:"onlineStrict"`
	Posture           string                            `json:"posture"`
	Error             string                            `json:"error,omitempty"`
	Enabled           bool                              `json:"enabled"`
	AllowOpenRegister bool                              `json:"allowOpenRegister"`
	DefaultMaxDevices int                               `json:"defaultMaxDevices"`
	RequireDeviceID   bool                              `json:"requireDeviceId"`
	Accounts          []LoginAllowlistAccountView       `json:"accounts"`
	UnlistedBindings  map[string][]LoginAllowlistDevice `json:"unlistedBindings,omitempty"`
}

// LoginAllowlistSettingsRequest updates top-level allowlist policy settings.
type LoginAllowlistSettingsRequest struct {
	Enabled           *bool `json:"enabled"`
	AllowOpenRegister *bool `json:"allowOpenRegister"`
	DefaultMaxDevices *int  `json:"defaultMaxDevices"`
	RequireDeviceID   *bool `json:"requireDeviceId"`
}

// LoginAllowlistAccountRequest adds or updates one account entry in allow_accounts.
type LoginAllowlistAccountRequest struct {
	Account        string   `json:"account"`
	Note           string   `json:"note"`
	Disabled       bool     `json:"disabled"`
	MaxDevices     *int     `json:"maxDevices"`
	AllowedDevices []string `json:"allowedDevices"`
}

type gmDeleteAllowlistAccountRequest struct {
	Account       string `json:"account"`
	ClearBindings bool   `json:"clearBindings"`
}

type gmClearAllowlistDevicesRequest struct {
	Account  string `json:"account"`
	DeviceID string `json:"deviceId"`
}

func (s *Server) registerAllowlist(mux *http.ServeMux) {
	mux.HandleFunc("/api/allowlist", s.handleGetAllowlist)
	mux.HandleFunc("/api/allowlist/settings", s.handleUpdateAllowlistSettings)
	mux.HandleFunc("/api/allowlist/account", s.handleUpsertAllowlistAccount)
	mux.HandleFunc("/api/allowlist/account/delete", s.handleDeleteAllowlistAccount)
	mux.HandleFunc("/api/allowlist/devices/clear", s.handleClearAllowlistDevices)
}

func (s *Server) handleGetAllowlist(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w, http.MethodGet)
		return
	}
	if s == nil || s.options.GetLoginAllowlist == nil {
		writeJSON(w, http.StatusOK, LoginAllowlistSnapshot{
			Configured: false,
			Posture:    "disabled",
			Accounts:   []LoginAllowlistAccountView{},
		})
		return
	}
	snap := s.options.GetLoginAllowlist()
	if snap.Accounts == nil {
		snap.Accounts = []LoginAllowlistAccountView{}
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleUpdateAllowlistSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.options.UpdateLoginAllowlistSettings == nil {
		writeError(w, http.StatusServiceUnavailable, "当前服务端未接入白名单管理能力")
		return
	}
	var req LoginAllowlistSettingsRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}

	const action = "allowlist.settings"
	details := map[string]any{
		"enabled":           req.Enabled,
		"allowOpenRegister": req.AllowOpenRegister,
		"defaultMaxDevices": req.DefaultMaxDevices,
		"requireDeviceId":   req.RequireDeviceID,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	snap, err := s.options.UpdateLoginAllowlistSettings(req)
	if err != nil {
		details["error"] = err.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if snap.Accounts == nil {
		snap.Accounts = []LoginAllowlistAccountView{}
	}
	details["posture"] = snap.Posture
	logging.LogAudit("action=%s posture=%s enabled=%v open_register=%v default_max_devices=%d require_device_id=%v",
		action, snap.Posture, snap.Enabled, snap.AllowOpenRegister, snap.DefaultMaxDevices, snap.RequireDeviceID)
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleUpsertAllowlistAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.options.UpsertLoginAllowlistAccount == nil {
		writeError(w, http.StatusServiceUnavailable, "当前服务端未接入白名单管理能力")
		return
	}
	var req LoginAllowlistAccountRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	req.Account = strings.TrimSpace(req.Account)
	if req.Account == "" {
		writeError(w, http.StatusBadRequest, "账号不能为空")
		return
	}

	const action = "allowlist.account.upsert"
	details := map[string]any{
		"account":    req.Account,
		"note":       strings.TrimSpace(req.Note),
		"disabled":   req.Disabled,
		"maxDevices": req.MaxDevices,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	snap, err := s.options.UpsertLoginAllowlistAccount(req)
	if err != nil {
		details["error"] = err.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if snap.Accounts == nil {
		snap.Accounts = []LoginAllowlistAccountView{}
	}
	logging.LogAudit("action=%s account=%q disabled=%v note=%q", action, req.Account, req.Disabled, strings.TrimSpace(req.Note))
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleDeleteAllowlistAccount(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.options.DeleteLoginAllowlistAccount == nil {
		writeError(w, http.StatusServiceUnavailable, "当前服务端未接入白名单管理能力")
		return
	}
	var req gmDeleteAllowlistAccountRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	req.Account = strings.TrimSpace(req.Account)
	if req.Account == "" {
		writeError(w, http.StatusBadRequest, "账号不能为空")
		return
	}

	const action = "allowlist.account.delete"
	details := map[string]any{
		"account":       req.Account,
		"clearBindings": req.ClearBindings,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	snap, err := s.options.DeleteLoginAllowlistAccount(req.Account, req.ClearBindings)
	if err != nil {
		details["error"] = err.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if snap.Accounts == nil {
		snap.Accounts = []LoginAllowlistAccountView{}
	}
	logging.LogAudit("action=%s account=%q clear_bindings=%v", action, req.Account, req.ClearBindings)
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) handleClearAllowlistDevices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w, http.MethodPost)
		return
	}
	if s == nil || s.options.ClearLoginAllowlistDevices == nil {
		writeError(w, http.StatusServiceUnavailable, "当前服务端未接入白名单管理能力")
		return
	}
	var req gmClearAllowlistDevicesRequest
	if err := readJSON(w, r, &req); err != nil {
		writeReadJSONError(w, err)
		return
	}
	req.Account = strings.TrimSpace(req.Account)
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	if req.Account == "" {
		writeError(w, http.StatusBadRequest, "账号不能为空")
		return
	}

	const action = "allowlist.devices.clear"
	details := map[string]any{
		"account":  req.Account,
		"deviceId": req.DeviceID,
	}
	if err := s.auditAction(action, 0, "attempt", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}

	snap, err := s.options.ClearLoginAllowlistDevices(req.Account, req.DeviceID)
	if err != nil {
		details["error"] = err.Error()
		_ = s.auditAction(action, 0, "failure", details)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if snap.Accounts == nil {
		snap.Accounts = []LoginAllowlistAccountView{}
	}
	logging.LogAudit("action=%s account=%q device_id=%q", action, req.Account, req.DeviceID)
	if err := s.auditAction(action, 0, "success", details); err != nil {
		writeError(w, http.StatusInternalServerError, "审计写入失败")
		return
	}
	writeJSON(w, http.StatusOK, snap)
}
