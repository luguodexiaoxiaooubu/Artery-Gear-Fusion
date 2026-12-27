package network

import (
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sort"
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
	migratedBindKey := ""
	if acctBind == nil {
		for _, legacyKey := range legacyPrefixedAccountKeys(canonical, rawAccount, channelID) {
			if b := bindings.Accounts[legacyKey]; b != nil {
				acctBind = b
				migratedBindKey = legacyKey
				break
			}
		}
	}
	if acctBind == nil {
		acctBind = &LoginAccountBindings{}
	}
	if migratedBindKey != "" {
		bindings.Accounts[canonical] = acctBind
		delete(bindings.Accounts, migratedBindKey)
		if err := g.saveBindingsLocked(bindPath, bindings); err != nil {
			log.Printf("[AUTH] failed to migrate device bindings key %s -> %s (%s): %v", migratedBindKey, canonical, bindPath, err)
		}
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

func legacyPrefixedAccountKeys(canonical, rawAccount, channelID string) []string {
	var out []string
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" || k == canonical {
			return
		}
		for _, prev := range out {
			if prev == k {
				return
			}
		}
		out = append(out, k)
	}
	add(rawAccount)
	if ch := strings.TrimSpace(channelID); ch != "" && !strings.HasPrefix(canonical, ch+"_") {
		add(ch + "_" + canonical)
	}
	if !strings.HasPrefix(canonical, "4_") {
		add("4_" + canonical)
	}
	return out
}

func lookupAllowAccount(accounts map[string]LoginAllowAccount, canonical, rawAccount, channelID string) (LoginAllowAccount, bool) {
	if len(accounts) == 0 {
		return LoginAllowAccount{}, false
	}
	if rule, ok := accounts[canonical]; ok {
		return rule, true
	}
	for _, alt := range legacyPrefixedAccountKeys(canonical, rawAccount, channelID) {
		if rule, ok := accounts[alt]; ok {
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

// AllowlistAccountSnapshot merges one allowlist account entry with its bound devices for GM views.
type AllowlistAccountSnapshot struct {
	Account             string              `json:"account"`
	Note                string              `json:"note,omitempty"`
	Disabled            bool                `json:"disabled"`
	MaxDevices          *int                `json:"maxDevices,omitempty"`
	EffectiveMaxDevices int                 `json:"effectiveMaxDevices"`
	AllowedDevices      []string            `json:"allowedDevices,omitempty"`
	BoundDevices        []BoundDeviceRecord `json:"boundDevices,omitempty"`
}

// AllowlistSnapshot is a point-in-time GM management view of LoginGate configuration and bindings.
type AllowlistSnapshot struct {
	Configured        bool                           `json:"configured"`
	FilePath          string                         `json:"filePath"`
	BindingsPath      string                         `json:"bindingsPath"`
	OnlineStrict      bool                           `json:"onlineStrict"`
	Posture           string                         `json:"posture"`
	Error             string                         `json:"error,omitempty"`
	Enabled           bool                           `json:"enabled"`
	AllowOpenRegister bool                           `json:"allowOpenRegister"`
	DefaultMaxDevices int                            `json:"defaultMaxDevices"`
	RequireDeviceID   bool                           `json:"requireDeviceId"`
	Accounts          []AllowlistAccountSnapshot     `json:"accounts"`
	UnlistedBindings  map[string][]BoundDeviceRecord `json:"unlistedBindings,omitempty"`
}

func cloneLoginAllowlistConfig(src *LoginAllowlistConfig) *LoginAllowlistConfig {
	out := &LoginAllowlistConfig{
		AllowAccounts: make(map[string]LoginAllowAccount),
	}
	if src == nil {
		return out
	}
	if src.Enabled != nil {
		v := *src.Enabled
		out.Enabled = &v
	}
	if src.AllowOpenRegister != nil {
		v := *src.AllowOpenRegister
		out.AllowOpenRegister = &v
	}
	if src.DefaultMaxDevices != nil {
		v := *src.DefaultMaxDevices
		out.DefaultMaxDevices = &v
	}
	if src.RequireDeviceID != nil {
		v := *src.RequireDeviceID
		out.RequireDeviceID = &v
	}
	for k, rule := range src.AllowAccounts {
		cp := LoginAllowAccount{
			Note:     rule.Note,
			Disabled: rule.Disabled,
		}
		if rule.MaxDevices != nil {
			v := *rule.MaxDevices
			cp.MaxDevices = &v
		}
		if len(rule.AllowedDevices) > 0 {
			cp.AllowedDevices = append([]string(nil), rule.AllowedDevices...)
		}
		out.AllowAccounts[k] = cp
	}
	return out
}

func cloneBindingsFile(src *LoginDeviceBindingsFile) *LoginDeviceBindingsFile {
	out := &LoginDeviceBindingsFile{
		Accounts: make(map[string]*LoginAccountBindings),
	}
	if src == nil {
		return out
	}
	for k, v := range src.Accounts {
		if v == nil || len(v.Devices) == 0 {
			continue
		}
		cp := &LoginAccountBindings{
			Devices: append([]BoundDeviceRecord(nil), v.Devices...),
		}
		out.Accounts[k] = cp
	}
	return out
}

func bindingKeyMatchesAccount(bindingKey, accountKey string) bool {
	bk := strings.TrimSpace(bindingKey)
	ak := strings.TrimSpace(accountKey)
	if bk == "" || ak == "" {
		return false
	}
	if bk == ak {
		return true
	}
	if idx := strings.IndexByte(bk, '_'); idx > 0 && idx+1 < len(bk) {
		if bk[idx+1:] == ak {
			return true
		}
	}
	if idx := strings.IndexByte(ak, '_'); idx > 0 && idx+1 < len(ak) {
		if ak[idx+1:] == bk {
			return true
		}
	}
	return false
}

func (g *LoginGate) buildSnapshotLocked(allowPath string) AllowlistSnapshot {
	snap := AllowlistSnapshot{
		Configured:   allowPath != "",
		FilePath:     allowPath,
		OnlineStrict: IsOnlineStrictMode(),
		Posture:      "disabled",
		Accounts:     make([]AllowlistAccountSnapshot, 0),
	}
	if allowPath == "" {
		return snap
	}
	bindPath := resolveBindingsPath(allowPath)
	snap.BindingsPath = bindPath

	cfg, err := g.loadConfigLocked(allowPath)
	if err != nil {
		snap.Posture = "config_error"
		snap.Error = err.Error()
		return snap
	}

	enabled := cfg.Enabled == nil || *cfg.Enabled
	openReg := isOpenRegister(cfg)
	defMax := defaultLoginMaxDevices
	if cfg.DefaultMaxDevices != nil {
		defMax = *cfg.DefaultMaxDevices
	}
	reqDev := cfg.RequireDeviceID == nil || *cfg.RequireDeviceID

	snap.Enabled = enabled
	snap.AllowOpenRegister = openReg
	snap.DefaultMaxDevices = defMax
	snap.RequireDeviceID = reqDev
	switch {
	case !enabled:
		snap.Posture = "disabled"
	case openReg:
		snap.Posture = "open_register"
	default:
		snap.Posture = "strict"
	}

	bindings, bindErr := g.loadBindingsLocked(bindPath)
	if bindErr != nil {
		snap.Error = "设备绑定文件读取失败: " + bindErr.Error()
		bindings = &LoginDeviceBindingsFile{Accounts: make(map[string]*LoginAccountBindings)}
	}

	keys := make([]string, 0, len(cfg.AllowAccounts))
	for k := range cfg.AllowAccounts {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	matchedBindingKeys := make(map[string]struct{})
	for _, k := range keys {
		rule := cfg.AllowAccounts[k]
		item := AllowlistAccountSnapshot{
			Account:             k,
			Note:                rule.Note,
			Disabled:            rule.Disabled,
			EffectiveMaxDevices: resolveMaxDevices(cfg, rule),
		}
		if rule.MaxDevices != nil {
			v := *rule.MaxDevices
			item.MaxDevices = &v
		}
		if len(rule.AllowedDevices) > 0 {
			item.AllowedDevices = append([]string(nil), rule.AllowedDevices...)
		}
		for bKey, bVal := range bindings.Accounts {
			if bVal == nil || len(bVal.Devices) == 0 {
				continue
			}
			if bindingKeyMatchesAccount(bKey, k) {
				matchedBindingKeys[bKey] = struct{}{}
				item.BoundDevices = append(item.BoundDevices, bVal.Devices...)
			}
		}
		sort.Slice(item.BoundDevices, func(i, j int) bool {
			return item.BoundDevices[i].LastSeenAt > item.BoundDevices[j].LastSeenAt
		})
		snap.Accounts = append(snap.Accounts, item)
	}

	for bKey, bVal := range bindings.Accounts {
		if bVal == nil || len(bVal.Devices) == 0 {
			continue
		}
		if _, ok := matchedBindingKeys[bKey]; ok {
			continue
		}
		if snap.UnlistedBindings == nil {
			snap.UnlistedBindings = make(map[string][]BoundDeviceRecord)
		}
		snap.UnlistedBindings[bKey] = append([]BoundDeviceRecord(nil), bVal.Devices...)
	}
	return snap
}

// GetAllowlistSnapshot returns the current LoginGate allowlist config and device bindings.
func (g *LoginGate) GetAllowlistSnapshot() AllowlistSnapshot {
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if g == nil {
		return AllowlistSnapshot{
			Configured:   allowPath != "",
			FilePath:     allowPath,
			OnlineStrict: IsOnlineStrictMode(),
			Posture:      "disabled",
			Accounts:     make([]AllowlistAccountSnapshot, 0),
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.buildSnapshotLocked(allowPath)
}

// UpdateAllowlistSettings atomically updates global allowlist policy fields.
func (g *LoginGate) UpdateAllowlistSettings(enabled, allowOpenRegister, requireDeviceID *bool, defaultMaxDevices *int) (AllowlistSnapshot, error) {
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("未配置 AGF_LOGIN_ALLOWLIST_FILE 环境变量，无法保存白名单配置")
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	cur, err := g.loadConfigLocked(allowPath)
	if err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("读取白名单文件失败: %w", err)
	}
	next := cloneLoginAllowlistConfig(cur)

	if enabled != nil {
		v := *enabled
		next.Enabled = &v
	}
	if allowOpenRegister != nil {
		v := *allowOpenRegister
		next.AllowOpenRegister = &v
	}
	if requireDeviceID != nil {
		v := *requireDeviceID
		next.RequireDeviceID = &v
	}
	if defaultMaxDevices != nil {
		if *defaultMaxDevices < 0 || *defaultMaxDevices > 100 {
			return g.buildSnapshotLocked(allowPath), fmt.Errorf("默认最大设备数必须在 0~100 之间")
		}
		v := *defaultMaxDevices
		next.DefaultMaxDevices = &v
	}

	if IsOnlineStrictMode() {
		if next.Enabled != nil && !*next.Enabled {
			return g.buildSnapshotLocked(allowPath), fmt.Errorf("当前已开启 AGF_ONLINE_STRICT=1 严苛模式，禁止关闭白名单")
		}
		if isOpenRegister(next) {
			return g.buildSnapshotLocked(allowPath), fmt.Errorf("当前已开启 AGF_ONLINE_STRICT=1 严苛模式，禁止开启开放自动注册")
		}
	}

	if err := g.saveConfigLocked(allowPath, next); err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("保存白名单配置失败: %w", err)
	}
	return g.buildSnapshotLocked(allowPath), nil
}

// UpsertAllowlistAccount adds or updates a single allowlisted account entry atomically.
func (g *LoginGate) UpsertAllowlistAccount(account string, rule LoginAllowAccount) (AllowlistSnapshot, error) {
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("未配置 AGF_LOGIN_ALLOWLIST_FILE 环境变量，无法保存白名单账号")
	}
	acct := strings.TrimSpace(account)
	if acct == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("账号不能为空")
	}
	if len(acct) > 128 || strings.ContainsAny(acct, "\r\n\t\x00") {
		return g.GetAllowlistSnapshot(), fmt.Errorf("账号格式非法或过长")
	}
	if rule.MaxDevices != nil && (*rule.MaxDevices < 0 || *rule.MaxDevices > 100) {
		return g.GetAllowlistSnapshot(), fmt.Errorf("最大设备数必须在 0~100 之间")
	}

	cleanRule := LoginAllowAccount{
		Note:     strings.TrimSpace(rule.Note),
		Disabled: rule.Disabled,
	}
	if len(cleanRule.Note) > 200 {
		cleanRule.Note = cleanRule.Note[:200]
	}
	if rule.MaxDevices != nil {
		v := *rule.MaxDevices
		cleanRule.MaxDevices = &v
	}
	if len(rule.AllowedDevices) > 0 {
		seen := make(map[string]struct{}, len(rule.AllowedDevices))
		for _, dev := range rule.AllowedDevices {
			d := strings.TrimSpace(dev)
			if d == "" {
				continue
			}
			if _, dup := seen[d]; dup {
				continue
			}
			seen[d] = struct{}{}
			cleanRule.AllowedDevices = append(cleanRule.AllowedDevices, d)
		}
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	cur, err := g.loadConfigLocked(allowPath)
	if err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("读取白名单文件失败: %w", err)
	}
	next := cloneLoginAllowlistConfig(cur)
	next.AllowAccounts[acct] = cleanRule

	if err := g.saveConfigLocked(allowPath, next); err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("保存白名单账号失败: %w", err)
	}
	return g.buildSnapshotLocked(allowPath), nil
}

// DeleteAllowlistAccount removes an account from allow_accounts and optionally clears its device bindings.
func (g *LoginGate) DeleteAllowlistAccount(account string, clearBindings bool) (AllowlistSnapshot, error) {
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("未配置 AGF_LOGIN_ALLOWLIST_FILE 环境变量")
	}
	acct := strings.TrimSpace(account)
	if acct == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("账号不能为空")
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	cur, err := g.loadConfigLocked(allowPath)
	if err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("读取白名单文件失败: %w", err)
	}
	if _, exists := cur.AllowAccounts[acct]; !exists {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("白名单中不存在账号 %q", acct)
	}
	next := cloneLoginAllowlistConfig(cur)
	delete(next.AllowAccounts, acct)
	if err := g.saveConfigLocked(allowPath, next); err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("删除白名单账号失败: %w", err)
	}

	if clearBindings {
		bindPath := resolveBindingsPath(allowPath)
		if bindings, bErr := g.loadBindingsLocked(bindPath); bErr == nil {
			nextBindings := cloneBindingsFile(bindings)
			changed := false
			for bKey := range nextBindings.Accounts {
				if bindingKeyMatchesAccount(bKey, acct) {
					delete(nextBindings.Accounts, bKey)
					changed = true
				}
			}
			if changed {
				_ = g.saveBindingsLocked(bindPath, nextBindings)
			}
		}
	}
	return g.buildSnapshotLocked(allowPath), nil
}

// ClearAccountDeviceBindings removes either one bound device (when deviceID != "") or all bound devices
// matching account from login_devices.json.
func (g *LoginGate) ClearAccountDeviceBindings(account, deviceID string) (AllowlistSnapshot, error) {
	allowPath := strings.TrimSpace(os.Getenv("AGF_LOGIN_ALLOWLIST_FILE"))
	if allowPath == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("未配置 AGF_LOGIN_ALLOWLIST_FILE 环境变量")
	}
	acct := strings.TrimSpace(account)
	if acct == "" {
		return g.GetAllowlistSnapshot(), fmt.Errorf("账号不能为空")
	}
	dev := strings.TrimSpace(deviceID)

	g.mu.Lock()
	defer g.mu.Unlock()

	bindPath := resolveBindingsPath(allowPath)
	bindings, err := g.loadBindingsLocked(bindPath)
	if err != nil {
		return g.buildSnapshotLocked(allowPath), fmt.Errorf("读取设备绑定文件失败: %w", err)
	}
	nextBindings := cloneBindingsFile(bindings)
	removed := 0
	for bKey, bVal := range nextBindings.Accounts {
		if !bindingKeyMatchesAccount(bKey, acct) {
			continue
		}
		if dev == "" {
			removed += len(bVal.Devices)
			delete(nextBindings.Accounts, bKey)
			continue
		}
		kept := bVal.Devices[:0]
		for _, rec := range bVal.Devices {
			if strings.TrimSpace(rec.DeviceID) == dev {
				removed++
				continue
			}
			kept = append(kept, rec)
		}
		if len(kept) == 0 {
			delete(nextBindings.Accounts, bKey)
		} else {
			bVal.Devices = kept
		}
	}
	if removed > 0 {
		if err := g.saveBindingsLocked(bindPath, nextBindings); err != nil {
			return g.buildSnapshotLocked(allowPath), fmt.Errorf("保存设备绑定文件失败: %w", err)
		}
	}
	return g.buildSnapshotLocked(allowPath), nil
}
