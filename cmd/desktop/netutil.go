package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// LANInterface describes a candidate local IPv4 address for wireless LAN play.
type LANInterface struct {
	IP          string `json:"ip"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Recommended bool   `json:"recommended"`
	Score       int    `json:"score"`
}

// FirewallStatus reports whether Windows Defender Firewall inbound rules exist for HTTP and TCP ports.
type FirewallStatus struct {
	Supported bool   `json:"supported"`
	HTTPPort  int    `json:"httpPort"`
	TCPPort   int    `json:"tcpPort"`
	HTTPAllow bool   `json:"httpAllow"`
	TCPAllow  bool   `json:"tcpAllow"`
	AllReady  bool   `json:"allReady"`
	Message   string `json:"message"`
}

// FRPResolveResult reports the parsed and DNS-resolved SakuraFrp/tunnel endpoint.
type FRPResolveResult struct {
	Status       string `json:"status"` // "ok", "fakeip", "unresolved", "invalid"
	OriginalHost string `json:"originalHost"`
	ResolvedIP   string `json:"resolvedIp"`
	Port         int    `json:"port"`
	ResolvedVia  string `json:"resolvedVia,omitempty"`
	Message      string `json:"message"`
}

// DetectLANInterfaces enumerates active non-loopback IPv4 addresses and ranks physical Wi-Fi/Ethernet first.
func DetectLANInterfaces() []LANInterface {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]LANInterface, 0, 8)

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		score, category := scoreInterfaceName(iface.Name)
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			ip4 := ip.To4()
			if ip4 == nil {
				continue
			}
			if ip4.IsLoopback() || ip4.IsLinkLocalUnicast() || isFakeIPv4(ip4) {
				continue
			}
			ipStr := ip4.String()
			if _, dup := seen[ipStr]; dup {
				continue
			}
			seen[ipStr] = struct{}{}
			out = append(out, LANInterface{
				IP:       ipStr,
				Name:     iface.Name,
				Category: category,
				Score:    score,
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score < out[j].Score
		}
		return out[i].IP < out[j].IP
	})
	if len(out) > 0 && out[0].Score < 90 {
		out[0].Recommended = true
	}
	return out
}

func scoreInterfaceName(name string) (int, string) {
	lower := strings.ToLower(name)
	virtualHints := []string{
		"vethernet", "hyper-v", "wsl", "vmware", "virtualbox", "vbox",
		"loopback", "tap", "tun", "clash", "mihomo", "wintun", "sing-box",
		"zerotier", "tailscale", "docker", "radmin", "hamachi", "openvpn", "wireguard", "meta",
	}
	for _, h := range virtualHints {
		if strings.Contains(lower, h) {
			return 90, "虚拟网卡"
		}
	}
	wifiHints := []string{"wi-fi", "wifi", "wlan", "无线", "wireless"}
	for _, h := range wifiHints {
		if strings.Contains(lower, h) {
			return 10, "无线 Wi-Fi"
		}
	}
	ethHints := []string{"ethernet", "以太网", "本地连接", "realtek", "intel", "pcie", "gbe"}
	for _, h := range ethHints {
		if strings.Contains(lower, h) {
			return 20, "有线以太网"
		}
	}
	return 50, "局域网"
}

func isFakeIPv4(ip4 net.IP) bool {
	if len(ip4) != 4 {
		return false
	}
	return ip4[0] == 198 && (ip4[1] == 18 || ip4[1] == 19)
}

// IsFakeIPString reports whether raw is a proxy Fake-IP in 198.18.0.0/15.
func IsFakeIPString(raw string) bool {
	ip := net.ParseIP(strings.TrimSpace(raw))
	if ip == nil {
		return false
	}
	return isFakeIPv4(ip.To4())
}

// CheckPortInUse probes 127.0.0.1:port via a short TCP dial to see if something is listening.
func CheckPortInUse(port int) bool {
	if port <= 0 || port > 65535 {
		return false
	}
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 180*time.Millisecond)
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// ParsePortFromAddr extracts a numeric port from ":40080", "127.0.0.1:40090", or "40080".
func ParsePortFromAddr(addr string, fallback int) int {
	s := strings.TrimSpace(addr)
	if s == "" {
		return fallback
	}
	if idx := strings.LastIndex(s, ":"); idx >= 0 {
		s = strings.TrimSpace(s[idx+1:])
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return fallback
	}
	return n
}

func hiddenCmd(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, name, args...)
	if runtime.GOOS == "windows" {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	}
	return cmd
}

// CheckFirewallRules inspects whether Windows Firewall already has AGFNEW inbound allow rules.
func CheckFirewallRules(httpPort, tcpPort int) FirewallStatus {
	st := FirewallStatus{
		Supported: runtime.GOOS == "windows",
		HTTPPort:  httpPort,
		TCPPort:   tcpPort,
	}
	if !st.Supported {
		st.AllReady = true
		st.Message = "非 Windows 环境无需检测防火墙规则"
		return st
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	httpRule := fmt.Sprintf("AGFNEW_Server_HTTP_%d", httpPort)
	tcpRule := fmt.Sprintf("AGFNEW_Server_TCP_%d", tcpPort)

	st.HTTPAllow = hiddenCmd(ctx, "netsh", "advfirewall", "firewall", "show", "rule", "name="+httpRule).Run() == nil
	st.TCPAllow = hiddenCmd(ctx, "netsh", "advfirewall", "firewall", "show", "rule", "name="+tcpRule).Run() == nil
	st.AllReady = st.HTTPAllow && st.TCPAllow
	if st.AllReady {
		st.Message = fmt.Sprintf("已放行 TCP %d 与 %d", httpPort, tcpPort)
	} else {
		st.Message = fmt.Sprintf("尚未放行入站端口（TCP %d / %d），手机无线联机需先放行", httpPort, tcpPort)
	}
	return st
}

// AllowFirewallRulesUAC adds Windows Firewall inbound allow rules, prompting UAC only when needed.
func AllowFirewallRulesUAC(httpPort, tcpPort int) (FirewallStatus, error) {
	if runtime.GOOS != "windows" {
		return CheckFirewallRules(httpPort, tcpPort), nil
	}
	if httpPort < 1 || httpPort > 65535 || tcpPort < 1 || tcpPort > 65535 {
		return FirewallStatus{}, fmt.Errorf("无效端口号: HTTP=%d TCP=%d", httpPort, tcpPort)
	}

	httpRule := fmt.Sprintf("AGFNEW_Server_HTTP_%d", httpPort)
	tcpRule := fmt.Sprintf("AGFNEW_Server_TCP_%d", tcpPort)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// Try direct netsh first (succeeds silently if already running elevated).
	err1 := hiddenCmd(ctx, "netsh", "advfirewall", "firewall", "add", "rule",
		"name="+httpRule, "dir=in", "action=allow", "protocol=TCP", fmt.Sprintf("localport=%d", httpPort)).Run()
	err2 := hiddenCmd(ctx, "netsh", "advfirewall", "firewall", "add", "rule",
		"name="+tcpRule, "dir=in", "action=allow", "protocol=TCP", fmt.Sprintf("localport=%d", tcpPort)).Run()

	if err1 != nil || err2 != nil {
		// Prompt UAC elevation via PowerShell Start-Process -Verb RunAs -Wait.
		argList := fmt.Sprintf(
			"/c netsh advfirewall firewall add rule name=%s dir=in action=allow protocol=TCP localport=%d >nul & netsh advfirewall firewall add rule name=%s dir=in action=allow protocol=TCP localport=%d >nul",
			httpRule, httpPort, tcpRule, tcpPort,
		)
		psCmd := fmt.Sprintf(
			"Start-Process -FilePath 'cmd.exe' -Verb RunAs -WindowStyle Hidden -Wait -ArgumentList '%s'",
			strings.ReplaceAll(argList, "'", "''"),
		)
		if err := hiddenCmd(ctx, "powershell", "-NoProfile", "-Command", psCmd).Run(); err != nil {
			return CheckFirewallRules(httpPort, tcpPort), fmt.Errorf("申请管理员权限失败或已取消: %w", err)
		}
	}

	st := CheckFirewallRules(httpPort, tcpPort)
	if !st.AllReady {
		return st, fmt.Errorf("防火墙规则未生效，请确认已允许 UAC 授权或检查安全软件拦截")
	}
	return st, nil
}

// ResolveFRPEndpoint parses "host:port" and resolves domains while bypassing proxy Fake-IP (198.18.0.0/15).
func ResolveFRPEndpoint(raw string) FRPResolveResult {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "http://")
	s = strings.TrimPrefix(s, "https://")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	colon := strings.LastIndex(s, ":")
	if colon <= 0 {
		return FRPResolveResult{
			Status:  "invalid",
			Message: "格式无效，请填写「节点IP或域名:远程端口」（例如 114.x.x.x:31720）",
		}
	}
	host := strings.TrimSpace(s[:colon])
	portStr := strings.TrimSpace(s[colon+1:])
	port, err := strconv.Atoi(portStr)
	if host == "" || err != nil || port < 1 || port > 65535 {
		return FRPResolveResult{
			Status:  "invalid",
			Message: "主机或端口无效，端口需为 1~65535 整数",
		}
	}

	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil && isFakeIPv4(ip4) {
			return FRPResolveResult{
				Status:       "fakeip",
				OriginalHost: host,
				ResolvedIP:   host,
				Port:         port,
				Message:      "检测到代理 Fake-IP（198.18.0.0/15），请填写 SakuraFrp 日志中的真实节点 IP 或节点域名",
			}
		}
		return FRPResolveResult{
			Status:       "ok",
			OriginalHost: host,
			ResolvedIP:   host,
			Port:         port,
			ResolvedVia:  "direct",
			Message:      fmt.Sprintf("已确认节点地址 %s:%d", host, port),
		}
	}

	// Domain name: try system DNS first, rejecting Fake-IPs.
	sawFake := false
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if ips, err := net.DefaultResolver.LookupIP(ctx, "ip4", host); err == nil {
		for _, ip := range ips {
			ip4 := ip.To4()
			if ip4 == nil {
				continue
			}
			if isFakeIPv4(ip4) {
				sawFake = true
				continue
			}
			return FRPResolveResult{
				Status:       "ok",
				OriginalHost: host,
				ResolvedIP:   ip4.String(),
				Port:         port,
				ResolvedVia:  "system-dns",
				Message:      fmt.Sprintf("已将域名 %s 解析为真实节点 IP：%s", host, ip4.String()),
			}
		}
	}

	// Bypass system DNS (e.g. Clash TUN Fake-IP) via AliDNS DoH.
	if ipStr, ok := resolveViaAliDoH(host); ok {
		return FRPResolveResult{
			Status:       "ok",
			OriginalHost: host,
			ResolvedIP:   ipStr,
			Port:         port,
			ResolvedVia:  "alidns-doh",
			Message:      fmt.Sprintf("已绕过代理 Fake-IP，解析域名 %s → %s", host, ipStr),
		}
	}

	if sawFake {
		return FRPResolveResult{
			Status:       "fakeip",
			OriginalHost: host,
			ResolvedIP:   host,
			Port:         port,
			Message:      "系统 DNS 返回代理 Fake-IP（198.18.0.0/15）且 DoH 绕过失败，请从 SakuraFrp 日志复制真实公网 IP",
		}
	}
	return FRPResolveResult{
		Status:       "unresolved",
		OriginalHost: host,
		ResolvedIP:   host,
		Port:         port,
		Message:      fmt.Sprintf("未能解析域名 %s，将保留原域名继续", host),
	}
}

func resolveViaAliDoH(domain string) (string, bool) {
	client := &http.Client{Timeout: 3 * time.Second}
	endpoint := "https://223.5.5.5/resolve?type=1&name=" + url.QueryEscape(domain)
	resp, err := client.Get(endpoint)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	var payload struct {
		Answer []struct {
			Type int    `json:"type"`
			Data string `json:"data"`
		} `json:"Answer"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", false
	}
	for _, ans := range payload.Answer {
		if ans.Type != 1 {
			continue
		}
		ip := net.ParseIP(strings.TrimSpace(ans.Data))
		if ip == nil {
			continue
		}
		if ip4 := ip.To4(); ip4 != nil && !isFakeIPv4(ip4) {
			return ip4.String(), true
		}
	}
	return "", false
}
