package config

import (
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
)

const (
	defaultPublicHTTPHost = "10.0.2.2:40080"
	defaultPublicHTTPPort = "40080"
	defaultPublicTCPHost  = "10.0.2.2"
	defaultPublicTCPPort  = int32(40007)
)

var (
	clientPublicHostMu      sync.RWMutex
	clientPublicHosts       = make(map[int32]string)
	clientHTTPProxyHosts    = make(map[int32]string)
	boundHTTPConfiguredPort atomic.Int32
	boundHTTPActualPort     atomic.Int32
	boundTCPActualPort      atomic.Int32
)

// SetBoundHTTPPort records the configured and actually bound HTTP gateway ports
// so /api/get, /path/get, and /hotfix/get advertise fallback ports accurately.
// Passing <= 0 clears any override.
func SetBoundHTTPPort(configuredPort, actualPort int32) {
	if configuredPort < 0 {
		configuredPort = 0
	}
	if actualPort < 1 || actualPort > 65535 {
		boundHTTPConfiguredPort.Store(0)
		boundHTTPActualPort.Store(0)
		return
	}
	boundHTTPConfiguredPort.Store(configuredPort)
	boundHTTPActualPort.Store(actualPort)
}

// SetBoundTCPPort records the actually bound TCP socket server port so /path/get
// and login/battle endpoints advertise fallback ports accurately. Passing <= 0 clears it.
func SetBoundTCPPort(actualPort int32) {
	if actualPort < 1 || actualPort > 65535 {
		boundTCPActualPort.Store(0)
		return
	}
	boundTCPActualPort.Store(actualPort)
}

func replaceEndpointPort(rawHost string, port int32) string {
	if rawHost == "" || port < 1 || port > 65535 {
		return rawHost
	}
	host := ExtractPublicHostname(rawHost)
	if host == "" {
		return rawHost
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port)))
}

// SanitizePublicHost validates and normalizes a Host / host:port string
// (accepting IPv4, IPv6 in brackets, or hostnames with optional port).
// Unspecified addresses (0.0.0.0 / ::) are rejected.
func SanitizePublicHost(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "http://")
	raw = strings.TrimPrefix(raw, "https://")
	raw = strings.TrimRight(raw, "/")
	if raw == "" || strings.HasSuffix(raw, ":") {
		return "", false
	}
	for i := 0; i < len(raw); i++ {
		b := raw[i]
		isAlpha := (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
		isDigit := b >= '0' && b <= '9'
		switch {
		case isAlpha || isDigit:
		case b == '.' || b == '-' || b == '_' || b == ':' || b == '[' || b == ']':
		default:
			return "", false
		}
	}
	u, err := url.Parse("http://" + raw)
	if err != nil || u.User != nil || u.Host != raw || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false
	}
	hostname := u.Hostname()
	if hostname == "" {
		return "", false
	}
	if ip := net.ParseIP(hostname); ip != nil && ip.IsUnspecified() {
		return "", false
	}
	if port := u.Port(); port != "" {
		p, err := strconv.Atoi(port)
		if err != nil || p < 1 || p > 65535 {
			return "", false
		}
	}
	return raw, true
}

// ExtractPublicHostname returns the bare hostname/IP from rawHost if valid, or "".
func ExtractPublicHostname(rawHost string) string {
	clean, ok := SanitizePublicHost(rawHost)
	if !ok {
		return ""
	}
	if h, _, err := net.SplitHostPort(clean); err == nil && h != "" {
		return strings.Trim(h, "[]")
	}
	return strings.Trim(clean, "[]")
}

// RecordClientPublicHost remembers the most recent valid public HTTP host used by uid
// so subsequent handler/TCP responses without *http.Request still target the reachable host.
func RecordClientPublicHost(uid int32, rawHost string) {
	if uid <= 0 {
		return
	}
	clean, ok := SanitizePublicHost(rawHost)
	if !ok {
		return
	}
	clientPublicHostMu.Lock()
	clientPublicHosts[uid] = clean
	clientPublicHostMu.Unlock()
}

// ClientPublicHost returns the last recorded public host for uid, or "".
func ClientPublicHost(uid int32) string {
	if uid <= 0 {
		return ""
	}
	clientPublicHostMu.RLock()
	h := clientPublicHosts[uid]
	clientPublicHostMu.RUnlock()
	return h
}

// RecordClientHTTPProxyHost remembers (or clears when rawHost is empty) a per-UID
// local HTTP proxy host (e.g. "127.0.0.1:40080") for clients reaching HTTPGateway
// through LocalHttpProxy over TLS, keeping subsequent HTTP/CDN URLs inside the
// local TLS bridge without affecting PublicBattleEndpointForUID.
func RecordClientHTTPProxyHost(uid int32, rawHost string) {
	if uid <= 0 {
		return
	}
	rawHost = strings.TrimSpace(rawHost)
	if rawHost == "" {
		clientPublicHostMu.Lock()
		delete(clientHTTPProxyHosts, uid)
		clientPublicHostMu.Unlock()
		return
	}
	clean, ok := SanitizePublicHost(rawHost)
	if !ok {
		return
	}
	clientPublicHostMu.Lock()
	clientHTTPProxyHosts[uid] = clean
	clientPublicHostMu.Unlock()
}

// ClientHTTPProxyHost returns the recorded local HTTP proxy host for uid, or "".
func ClientHTTPProxyHost(uid int32) string {
	if uid <= 0 {
		return ""
	}
	clientPublicHostMu.RLock()
	h := clientHTTPProxyHosts[uid]
	clientPublicHostMu.RUnlock()
	return h
}

// PublicHTTPPort returns the actually bound HTTP port if set, else AGF_HTTP_ADDR, else "40080".
func PublicHTTPPort() string {
	if actual := boundHTTPActualPort.Load(); actual >= 1 && actual <= 65535 {
		return strconv.Itoa(int(actual))
	}
	if addr := strings.TrimSpace(os.Getenv("AGF_HTTP_ADDR")); addr != "" {
		if _, portStr, err := net.SplitHostPort(addr); err == nil && portStr != "" {
			if p, err := strconv.Atoi(portStr); err == nil && p >= 1 && p <= 65535 {
				return strconv.Itoa(p)
			}
		}
	}
	return defaultPublicHTTPPort
}

// PublicHTTPBaseURL returns the externally advertised HTTP/CDN base URL
// (e.g. "http://10.0.2.2:40080"), derived dynamically from AGF_PUBLIC_HOST.
func PublicHTTPBaseURL() string {
	return PublicHTTPBaseURLForHost("")
}

// PublicHTTPBaseURLForHost resolves the externally advertised HTTP/CDN base URL,
// honoring AGF_PUBLIC_HOST first, then requestHost, then default "10.0.2.2:40080".
func PublicHTTPBaseURLForHost(requestHost string) string {
	var host string
	if envHost := strings.TrimSpace(os.Getenv("AGF_PUBLIC_HOST")); envHost != "" {
		if h, ok := SanitizePublicHost(envHost); ok {
			host = h
		}
	}
	if host == "" && requestHost != "" {
		if h, ok := SanitizePublicHost(requestHost); ok {
			host = h
		}
	}
	if host == "" {
		host = defaultPublicHTTPHost
	}
	if actual := boundHTTPActualPort.Load(); actual >= 1 && actual <= 65535 {
		configured := boundHTTPConfiguredPort.Load()
		if configured > 0 && actual != configured {
			host = replaceEndpointPort(host, actual)
		}
	}
	return "http://" + host
}

// PublicHTTPBaseURLForUID resolves the HTTP/CDN base URL for uid. When the player's
// latest HTTP session used the APK's LocalHttpProxy TLS bridge, keep HTTP/CDN URLs on
// that local HTTP proxy so Unity stays inside the TLS-wrapped tunnel; otherwise fall
// back to the recorded public host / AGF_PUBLIC_HOST.
func PublicHTTPBaseURLForUID(uid int32) string {
	if proxyHost := ClientHTTPProxyHost(uid); proxyHost != "" {
		return "http://" + proxyHost
	}
	return PublicHTTPBaseURLForHost(ClientPublicHost(uid))
}

// PublicTCPPort returns the actually bound battle/chat TCP port if set,
// else checking AGF_TCP_PORT first, then the port in AGF_TCP_ADDR, else 40007.
func PublicTCPPort() int32 {
	if actual := boundTCPActualPort.Load(); actual >= 1 && actual <= 65535 {
		return actual
	}
	if raw := strings.TrimSpace(os.Getenv("AGF_TCP_PORT")); raw != "" {
		if p, err := strconv.Atoi(raw); err == nil && p >= 1 && p <= 65535 {
			return int32(p)
		}
	}
	if addr := strings.TrimSpace(os.Getenv("AGF_TCP_ADDR")); addr != "" {
		if _, portStr, err := net.SplitHostPort(addr); err == nil && portStr != "" {
			if p, err := strconv.Atoi(portStr); err == nil && p >= 1 && p <= 65535 {
				return int32(p)
			}
		}
	}
	return defaultPublicTCPPort
}

// PublicBattleEndpoint returns the externally advertised battle/chat TCP host and port.
// Host priority: AGF_TCP_HOST -> hostname part of AGF_PUBLIC_HOST -> "10.0.2.2".
// Port priority: AGF_TCP_PORT -> port part of AGF_TCP_ADDR -> 40007.
func PublicBattleEndpoint() (string, int32) {
	return PublicBattleEndpointForHost("")
}

// PublicBattleEndpointForHost resolves the battle/chat TCP host and port, honoring
// AGF_TCP_HOST and AGF_PUBLIC_HOST first, then requestHost, else "10.0.2.2".
func PublicBattleEndpointForHost(requestHost string) (string, int32) {
	host := strings.TrimSpace(os.Getenv("AGF_TCP_HOST"))
	if host == "" {
		if pub := strings.TrimSpace(os.Getenv("AGF_PUBLIC_HOST")); pub != "" {
			host = ExtractPublicHostname(pub)
		}
	}
	if host == "" && requestHost != "" {
		host = ExtractPublicHostname(requestHost)
	}
	if host == "" {
		host = defaultPublicTCPHost
	}
	return host, PublicTCPPort()
}

// PublicBattleEndpointForUID resolves the battle/chat TCP host and port for uid,
// using the host recorded from the player's latest HTTP/TCP session when env overrides are unset.
func PublicBattleEndpointForUID(uid int32) (string, int32) {
	return PublicBattleEndpointForHost(ClientPublicHost(uid))
}

// ExecutableDir returns the directory containing the running binary, or "" on error.
func ExecutableDir() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	return filepath.Dir(exe)
}

// configDirCandidates returns ordered candidate directories for data/config,
// checking AGF_CONFIG_DIR / AGF_DATA_DIR and the executable's own directory
// before relative CWD fallbacks so launching from shortcuts always works.
func configDirCandidates(dir string) []string {
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		for _, existing := range out {
			if existing == p {
				return
			}
		}
		out = append(out, p)
	}
	if envCfg := strings.TrimSpace(os.Getenv("AGF_CONFIG_DIR")); envCfg != "" {
		add(envCfg)
	}
	if envData := strings.TrimSpace(os.Getenv("AGF_DATA_DIR")); envData != "" {
		add(filepath.Join(envData, "config"))
	}
	if exeDir := ExecutableDir(); exeDir != "" {
		add(filepath.Join(exeDir, "data", "config"))
		if filepath.Base(exeDir) == "build" {
			add(filepath.Join(filepath.Dir(exeDir), "data", "config"))
		}
	}
	if dir != "" {
		add(dir)
		if !filepath.IsAbs(dir) {
			add(filepath.Join("server", dir))
			add(filepath.Join("..", dir))
		}
	}
	add(filepath.Join("data", "config"))
	add(filepath.Join("server", "data", "config"))
	add(filepath.Join("..", "data", "config"))
	add(filepath.Join("..", "..", "data", "config"))
	add(filepath.Join("..", "server", "data", "config"))
	return out
}

// standaloneLuaCandidates returns packaged runtime Lua paths
// (<cfgDir>/<fileName> from online updates, then <cfgDir>/lua/<fileName> from full archives)
// ahead of dev-workspace work/device_lua_all and client_dump/configs_lua paths.
func standaloneLuaCandidates(dir, fileName string) []string {
	var out []string
	add := func(p string) {
		if p == "" {
			return
		}
		for _, existing := range out {
			if existing == p {
				return
			}
		}
		out = append(out, p)
	}
	for _, cfgDir := range configDirCandidates(dir) {
		add(filepath.Join(cfgDir, fileName))
		add(filepath.Join(cfgDir, "lua", fileName))
	}
	if dir != "" {
		add(filepath.Join(dir, fileName))
	}
	return out
}
