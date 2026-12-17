package network

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/storage"
)

const (
	defaultLoginMaxDevices    = 2
	deviceSeenRefreshInterval = 5 * time.Minute
)

// LoginAllowlistConfig controls server-side account allowlist and TOFU device binding.
type LoginAllowlistConfig struct {
	Enabled           *bool                        `json:"enabled"`
	AllowOpenRegister *bool                        `json:"allow_open_register,omitempty"`
	DefaultMaxDevices *int                         `json:"default_max_devices"`
	RequireDeviceID   *bool                        `json:"require_device_id"`
	AllowAccounts     map[string]LoginAllowAccount `json:"allow_accounts"`
}

// LoginAllowAccount configures access rules for a single allowlisted account.
type LoginAllowAccount struct {
	Note           string   `json:"note,omitempty"`
	Disabled       bool     `json:"disabled,omitempty"`
	MaxDevices     *int     `json:"max_devices,omitempty"`
	AllowedDevices []string `json:"allowed_devices,omitempty"`
}

// BoundDeviceRecord tracks one device bound to an allowlisted account.
type BoundDeviceRecord struct {
	DeviceID    string `json:"device_id"`
	DeviceModel string `json:"device_model,omitempty"`
	BoundAt     string `json:"bound_at"`
	LastSeenAt  string `json:"last_seen_at"`
	LastIP      string `json:"last_ip,omitempty"`
}

// LoginAccountBindings holds all devices bound to one canonical account ID.
type LoginAccountBindings struct {
	Devices []BoundDeviceRecord `json:"devices"`
}

// LoginDeviceBindingsFile persists account-to-device bindings on disk.
type LoginDeviceBindingsFile struct {
	Accounts map[string]*LoginAccountBindings `json:"accounts"`
}

// LoginGate enforces account allowlist and automatic per-account device binding.
// Config and binding files hot-reload on every login/register request based on mtime/size.
type LoginGate struct {
	mu          sync.Mutex
	cfgPath     string
	cfgModTime  time.Time
	cfgSize     int64
	cfg         *LoginAllowlistConfig
	bindPath    string
	bindModTime time.Time
	bindSize    int64
	bindings    *LoginDeviceBindingsFile
}

// NewLoginGate constructs an empty hot-reloading LoginGate.
func NewLoginGate() *LoginGate {
	return &LoginGate{}
}

var defaultLoginGate = NewLoginGate()

// DefaultLoginGate returns the process-wide hot-reloading LoginGate shared by
// network entrypoints (such as TCP 5001) that do not hold a per-gateway instance.
func DefaultLoginGate() *LoginGate {
	return defaultLoginGate
}

func parseEnvBoolTrue(key string) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return false
	}
	v, err := strconv.ParseBool(raw)
	return err == nil && v
}

// IsOnlineStrictMode reports whether AGF_ONLINE_STRICT is enabled (SEC-01).
func IsOnlineStrictMode() bool {
	return parseEnvBoolTrue("AGF_ONLINE_STRICT")
}

func isAccountFallbackEnvEnabled() bool {
	return parseEnvBoolTrue("AGF_ALLOW_ACCOUNT_FALLBACK")
}

func isSeedTestPlayerEnvEnabled() bool {
	return parseEnvBoolTrue("AGF_SEED_TEST_PLAYER")
}

// IsMockSDKAllowed reports whether the /api/* mock Bilibili SDK routes are allowed.
//   - Explicit AGF_ALLOW_MOCK_SDK=0/false -> disabled.
//   - Explicit AGF_ALLOW_MOCK_SDK=1/true  -> allowed.
//   - Unset: disabled (403) when AGF_ONLINE_STRICT=1, allowed otherwise (local compat).
//   - Unrecognized value -> fail-closed (false).
func IsMockSDKAllowed() bool {
	raw := strings.TrimSpace(os.Getenv("AGF_ALLOW_MOCK_SDK"))
	if raw != "" {
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return false
		}
		return v
	}
	return !IsOnlineStrictMode()
}

// ValidateOnlineStrictConfig performs fail-closed startup self-checks when
// AGF_ONLINE_STRICT=1 is enabled. Non-strict mode returns nil to preserve local compatibility.
func ValidateOnlineStrictConfig() error {
	if !IsOnlineStrictMode() {
		return nil
	}
	var violations []string

	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		violations = append(violations, "AGF_LOGIN_ALLOWLIST_FILE is not set")
	} else {
		data, err := os.ReadFile(allowPath)
		if err != nil {
			violations = append(violations, fmt.Sprintf("AGF_LOGIN_ALLOWLIST_FILE (%q) is unreadable: %v", allowPath, err))
		} else {
			var cfg LoginAllowlistConfig
			if err := json.Unmarshal(data, &cfg); err != nil {
				violations = append(violations, fmt.Sprintf("AGF_LOGIN_ALLOWLIST_FILE (%q) is invalid JSON: %v", allowPath, err))
			} else {
				if cfg.Enabled != nil && !*cfg.Enabled {
					violations = append(violations, fmt.Sprintf("allowlist %q has enabled=false", allowPath))
				}
				if isOpenRegister(&cfg) {
					violations = append(violations, fmt.Sprintf("allowlist %q has allow_open_register=true", allowPath))
				}
			}
		}
	}

	if isAccountFallbackEnvEnabled() {
		violations = append(violations, "AGF_ALLOW_ACCOUNT_FALLBACK=1 is forbidden in online strict mode")
	}
	if isSeedTestPlayerEnvEnabled() {
		violations = append(violations, "AGF_SEED_TEST_PLAYER=1 is forbidden in online strict mode")
	}

	if len(violations) > 0 {
		return fmt.Errorf("[SEC] AGF_ONLINE_STRICT=1 startup check failed (fail-closed): %s", strings.Join(violations, "; "))
	}
	return nil
}

// PostureSummary returns a concise allowlist status token for the startup [SEC] banner.
func (g *LoginGate) PostureSummary() string {
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		return "disabled"
	}
	if g == nil {
		return "disabled"
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cfg, err := g.loadConfigLocked(allowPath)
	if err != nil {
		return "config_error"
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		return "disabled"
	}
	if isOpenRegister(cfg) {
		return "open_register"
	}
	return "strict"
}

// IsAccountDisabled reports whether accountID is blocked by the active LoginGate
// allowlist (explicitly Disabled == true, removed from allowlist when not open
// register, or fail-closed on allowlist config load error).
func (g *LoginGate) IsAccountDisabled(accountID string) bool {
	blocked, _ := g.CheckAccountAccess(accountID)
	return blocked
}

// CheckAccountAccess checks whether accountID is currently blocked by the active
// allowlist, hot-reloading the allowlist file on demand.
func (g *LoginGate) CheckAccountAccess(accountID string) (bool, string) {
	return g.CheckAccountAccessWithChannel(accountID, "")
}

// CheckAccountAccessWithChannel checks whether accountID (optionally paired with
// channelID) is currently blocked by the active allowlist.
func (g *LoginGate) CheckAccountAccessWithChannel(accountID, channelID string) (bool, string) {
	if g == nil {
		if IsOnlineStrictMode() {
			log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 active with nil LoginGate -> fail-closed reject account=%q", accountID)
			return true, "strict_allowlist_missing"
		}
		return false, ""
	}
	strict := IsOnlineStrictMode()
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		if strict {
			log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 active but AGF_LOGIN_ALLOWLIST_FILE is unset -> fail-closed reject account=%q", accountID)
			return true, "strict_allowlist_missing"
		}
		return false, ""
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	cfg, err := g.loadConfigLocked(allowPath)
	if err != nil {
		log.Printf("[AUTH] allowlist load failed during session check (%s): %v", allowPath, err)
		return true, "config_error"
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		if strict {
			log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 forbids hot-reloaded enabled=false (%s) -> fail-closed reject account=%q", allowPath, accountID)
			return true, "strict_allowlist_disabled"
		}
		return false, ""
	}
	if strict && isOpenRegister(cfg) {
		log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 forbids hot-reloaded allow_open_register=true (%s) -> fail-closed reject account=%q", allowPath, accountID)
		return true, "strict_open_register_forbidden"
	}

	trimmed := strings.TrimSpace(accountID)
	ch := strings.TrimSpace(channelID)
	canonical := storage.CanonicalAccountID(trimmed, ch)
	if canonical == "" {
		return true, "empty_account"
	}

	rule, found := lookupAllowAccount(cfg.AllowAccounts, canonical, trimmed, ch)
	if !found {
		if idx := strings.IndexByte(canonical, '_'); idx > 0 && idx+1 < len(canonical) {
			derivedCh := canonical[:idx]
			derivedBare := canonical[idx+1:]
			rule, found = lookupAllowAccount(cfg.AllowAccounts, canonical, derivedBare, derivedCh)
		}
	}

	if found && rule.Disabled {
		return true, "account_disabled"
	}
	if !found && !isOpenRegister(cfg) {
		return true, "not_in_allowlist"
	}
	return false, ""
}

// Authorize checks whether the account and device are allowed to log in or register.
func (g *LoginGate) Authorize(rawAccount, channelID, deviceID, deviceModel, remoteAddr string) (bool, string) {
	strict := IsOnlineStrictMode()
	if g == nil {
		if strict {
			log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 active with nil LoginGate -> fail-closed reject account=%q", rawAccount)
			return false, "strict_allowlist_missing"
		}
		return true, "disabled"
	}
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		if strict {
			log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 active but AGF_LOGIN_ALLOWLIST_FILE is unset -> fail-closed reject account=%q", rawAccount)
			return false, "strict_allowlist_missing"
		}
		return true, "disabled"
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	cfg, err := g.loadConfigLocked(allowPath)
	if err != nil {
		log.Printf("[AUTH] allowlist load failed (%s): %v", allowPath, err)
		return false, "config_error"
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		if strict {
			log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 forbids hot-reloaded enabled=false (%s) -> fail-closed reject account=%q", allowPath, rawAccount)
			return false, "strict_allowlist_disabled"
		}
		return true, "disabled"
	}
	if strict && isOpenRegister(cfg) {
		log.Printf("[AUTH][SEC] AGF_ONLINE_STRICT=1 forbids hot-reloaded allow_open_register=true (%s) -> fail-closed reject account=%q", allowPath, rawAccount)
		return false, "strict_open_register_forbidden"
	}

	canonical := storage.CanonicalAccountID(rawAccount, channelID)
	if canonical == "" {
		return false, "empty_account"
	}

	rule, found := lookupAllowAccount(cfg.AllowAccounts, canonical, rawAccount, channelID)
	openReg := isOpenRegister(cfg)
	if found && rule.Disabled {
		if openReg {
			return false, "account_disabled"
		}
		return false, "not_in_allowlist"
	}
	if !found && !openReg {
		return false, "not_in_allowlist"
	}
	autoEnroll := !found && openReg

	maxDevices := resolveMaxDevices(cfg, rule)
	requireDeviceID := cfg.RequireDeviceID == nil || *cfg.RequireDeviceID
	if maxDevices <= 0 && len(rule.AllowedDevices) == 0 {
		if autoEnroll {
			key := g.autoEnrollAccountLocked(allowPath, cfg, canonical, rawAccount, channelID, deviceModel)
			log.Printf("[AUTH] auto-enrolled account=%s key=%s mode=allowlist_only ip=%s",
				canonical, key, extractClientIP(remoteAddr))
			return true, "auto_enrolled"
		}
		return true, "allowlist_only"
	}

	devID := strings.TrimSpace(deviceID)
	if devID == "" {
		if requireDeviceID {
			return false, "missing_device_id"
		}
		if len(rule.AllowedDevices) == 0 && maxDevices > 0 {
			if autoEnroll {
				key := g.autoEnrollAccountLocked(allowPath, cfg, canonical, rawAccount, channelID, deviceModel)
				log.Printf("[AUTH] auto-enrolled account=%s key=%s mode=empty_device ip=%s",
					canonical, key, extractClientIP(remoteAddr))
				return true, "auto_enrolled"
			}
			return true, "allowlist_only"
		}
		return false, "device_mismatch"
	}

	if containsTrimmedString(rule.AllowedDevices, devID) {
		return true, "pinned_device"
	}
	if maxDevices <= 0 {
		return false, "device_mismatch"
	}

	bindPath := resolveBindingsPath(allowPath)
	bindings, err := g.loadBindingsLocked(bindPath)
	if err != nil {
		log.Printf("[AUTH] bindings load failed (%s): %v", bindPath, err)
		return false, "bindings_error"
	}

	now := time.Now()
	nowStr := now.Format(time.RFC3339)
	clientIP := extractClientIP(remoteAddr)
	model := strings.TrimSpace(deviceModel)

	acctBind := bindings.Accounts[canonical]
	if acctBind == nil {
		acctBind = &LoginAccountBindings{}
	}

	for i := range acctBind.Devices {
		if acctBind.Devices[i].DeviceID != devID {
			continue
		}
		changed := false
		if model != "" && acctBind.Devices[i].DeviceModel != model {
			acctBind.Devices[i].DeviceModel = model
			changed = true
		}
		if clientIP != "" && acctBind.Devices[i].LastIP != clientIP {
			acctBind.Devices[i].LastIP = clientIP
		}
		if shouldRefreshLastSeen(acctBind.Devices[i].LastSeenAt, now) {
			acctBind.Devices[i].LastSeenAt = nowStr
			changed = true
		}
		if changed {
			bindings.Accounts[canonical] = acctBind
			if err := g.saveBindingsLocked(bindPath, bindings); err != nil {
				log.Printf("[AUTH] failed to update device metadata (%s): %v", bindPath, err)
			}
		}
		if autoEnroll {
			key := g.autoEnrollAccountLocked(allowPath, cfg, canonical, rawAccount, channelID, deviceModel)
			log.Printf("[AUTH] auto-enrolled known-device account=%s key=%s device_id=%s ip=%s",
				canonical, key, devID, clientIP)
		}
		return true, "known_device"
	}

	if len(acctBind.Devices) >= maxDevices {
		return false, "device_mismatch"
	}

	acctBind.Devices = append(acctBind.Devices, BoundDeviceRecord{
		DeviceID:    devID,
		DeviceModel: model,
		BoundAt:     nowStr,
		LastSeenAt:  nowStr,
		LastIP:      clientIP,
	})
	bindings.Accounts[canonical] = acctBind
	if err := g.saveBindingsLocked(bindPath, bindings); err != nil {
		log.Printf("[AUTH] bindings save failed (%s): %v", bindPath, err)
		return false, "bindings_error"
	}
	if autoEnroll {
		key := g.autoEnrollAccountLocked(allowPath, cfg, canonical, rawAccount, channelID, deviceModel)
		log.Printf("[AUTH] auto-enrolled account=%s key=%s device_id=%s model=%q slot=%d/%d ip=%s",
			canonical, key, devID, model, len(acctBind.Devices), maxDevices, clientIP)
		return true, "auto_enrolled"
	}
	log.Printf("[AUTH] bound new device account=%s device_id=%s model=%q slot=%d/%d ip=%s",
		canonical, devID, model, len(acctBind.Devices), maxDevices, clientIP)
	return true, "bound_new_device"
}

func (g *LoginGate) loadConfigLocked(allowPath string) (*LoginAllowlistConfig, error) {
	fi, err := os.Stat(allowPath)
	if err != nil {
		return nil, err
	}
	if g.cfg != nil && g.cfgPath == allowPath && g.cfgModTime.Equal(fi.ModTime()) && g.cfgSize == fi.Size() {
		return g.cfg, nil
	}
	data, err := os.ReadFile(allowPath)
	if err != nil {
		return nil, err
	}
	var cfg LoginAllowlistConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}
	g.cfgPath = allowPath
	g.cfgModTime = fi.ModTime()
	g.cfgSize = fi.Size()
	g.cfg = &cfg
	return g.cfg, nil
}

func (g *LoginGate) loadBindingsLocked(bindPath string) (*LoginDeviceBindingsFile, error) {
	fi, err := os.Stat(bindPath)
	if os.IsNotExist(err) {
		g.bindPath = bindPath
		g.bindModTime = time.Time{}
		g.bindSize = 0
		g.bindings = &LoginDeviceBindingsFile{
			Accounts: make(map[string]*LoginAccountBindings),
		}
		return g.bindings, nil
	}
	if err != nil {
		return nil, err
	}
	if g.bindings != nil && g.bindPath == bindPath && g.bindModTime.Equal(fi.ModTime()) && g.bindSize == fi.Size() {
		return g.bindings, nil
	}
	data, err := os.ReadFile(bindPath)
	if err != nil {
		return nil, err
	}
	var bf LoginDeviceBindingsFile
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &bf); err != nil {
			return nil, err
		}
	}
	if bf.Accounts == nil {
		bf.Accounts = make(map[string]*LoginAccountBindings)
	}
	g.bindPath = bindPath
	g.bindModTime = fi.ModTime()
	g.bindSize = fi.Size()
	g.bindings = &bf
	return g.bindings, nil
}

func (g *LoginGate) saveBindingsLocked(bindPath string, bf *LoginDeviceBindingsFile) error {
	if err := writeJSONAtomic(bindPath, bf); err != nil {
		return err
	}
	if fi, err := os.Stat(bindPath); err == nil {
		g.bindPath = bindPath
		g.bindModTime = fi.ModTime()
		g.bindSize = fi.Size()
	}
	g.bindings = bf
	return nil
}

func isOpenRegister(cfg *LoginAllowlistConfig) bool {
	return cfg != nil && cfg.AllowOpenRegister != nil && *cfg.AllowOpenRegister
}

func canonicalEnrollKey(canonical, rawAccount, channelID string) string {
	if ch := strings.TrimSpace(channelID); ch != "" {
		prefix := ch + "_"
		if strings.HasPrefix(canonical, prefix) {
			bare := strings.TrimPrefix(canonical, prefix)
			if bare != "" {
				return bare
			}
		}
	}
	if trimmed := strings.TrimSpace(rawAccount); trimmed != "" {
		return trimmed
	}
	return canonical
}

func (g *LoginGate) saveConfigLocked(allowPath string, cfg *LoginAllowlistConfig) error {
	if err := writeJSONAtomic(allowPath, cfg); err != nil {
		return err
	}
	if fi, err := os.Stat(allowPath); err == nil {
		g.cfgPath = allowPath
		g.cfgModTime = fi.ModTime()
		g.cfgSize = fi.Size()
	}
	g.cfg = cfg
	return nil
}

func (g *LoginGate) autoEnrollAccountLocked(allowPath string, cfg *LoginAllowlistConfig, canonical, rawAccount, channelID, deviceModel string) string {
	if cfg.AllowAccounts == nil {
		cfg.AllowAccounts = make(map[string]LoginAllowAccount)
	}
	key := canonicalEnrollKey(canonical, rawAccount, channelID)
	note := "自动注册"
	if m := strings.TrimSpace(deviceModel); m != "" {
		note = "自动注册:" + m
	}
	cfg.AllowAccounts[key] = LoginAllowAccount{Note: note}
	if err := g.saveConfigLocked(allowPath, cfg); err != nil {
		log.Printf("[AUTH] failed to auto-enroll account %s into %s: %v", key, allowPath, err)
	}
	return key
}

func resolveBindingsPath(allowPath string) string {
	if p := strings.TrimSpace(os.Getenv("AGF_LOGIN_DEVICES_FILE")); p != "" {
		return p
	}
	return filepath.Join(filepath.Dir(allowPath), "login_devices.json")
}

func resolveMaxDevices(cfg *LoginAllowlistConfig, rule LoginAllowAccount) int {
	if rule.MaxDevices != nil {
		return *rule.MaxDevices
	}
	if cfg.DefaultMaxDevices != nil {
		return *cfg.DefaultMaxDevices
	}
	return defaultLoginMaxDevices
}

func lookupAllowAccount(accounts map[string]LoginAllowAccount, canonical, rawAccount, channelID string) (LoginAllowAccount, bool) {
	if len(accounts) == 0 {
		return LoginAllowAccount{}, false
	}
	if rule, ok := accounts[canonical]; ok {
		return rule, true
	}
	trimmedRaw := strings.TrimSpace(rawAccount)
	if trimmedRaw != "" {
		if rule, ok := accounts[trimmedRaw]; ok {
			return rule, true
		}
	}
	ch := strings.TrimSpace(channelID)
	if ch != "" {
		prefix := ch + "_"
		if strings.HasPrefix(canonical, prefix) {
			bare := strings.TrimPrefix(canonical, prefix)
			if rule, ok := accounts[bare]; ok {
				return rule, true
			}
		}
	}
	return LoginAllowAccount{}, false
}

func containsTrimmedString(items []string, target string) bool {
	for _, item := range items {
		if strings.TrimSpace(item) == target {
			return true
		}
	}
	return false
}

func shouldRefreshLastSeen(lastSeenStr string, now time.Time) bool {
	if lastSeenStr == "" {
		return true
	}
	prev, err := time.Parse(time.RFC3339, lastSeenStr)
	if err != nil {
		return true
	}
	return now.Sub(prev) >= deviceSeenRefreshInterval
}

func extractClientIP(remoteAddr string) string {
	trimmed := strings.TrimSpace(remoteAddr)
	if trimmed == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(trimmed); err == nil {
		return host
	}
	return trimmed
}

func writeJSONAtomic(path string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".login_gate_*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}
