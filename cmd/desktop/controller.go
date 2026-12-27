package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"server/apprun"
	"server/gm"
)

const (
	modeLocal = "local"
	modeLAN   = "lan"
	modeFRP   = "frp"

	maxLogBufferLines = 2500
)

// LogEntry represents one captured server log line for the desktop console.
type LogEntry struct {
	Seq   int64  `json:"seq"`
	Time  string `json:"time"`
	Level string `json:"level"`
	Text  string `json:"text"`
}

// LogBatch is returned by /api/logs.
type LogBatch struct {
	LatestSeq int64      `json:"latestSeq"`
	Dropped   int64      `json:"dropped"`
	Lines     []LogEntry `json:"lines"`
}

// CheckItem is one diagnostic item in the preflight panel.
type CheckItem struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Status string `json:"status"` // "ok", "warn", "error", "info"
	Detail string `json:"detail"`
}

// PreflightReport summarizes environment readiness before/during server launch.
type PreflightReport struct {
	WorkDir     string         `json:"workDir"`
	WorkDirOK   bool           `json:"workDirOk"`
	Checks      []CheckItem    `json:"checks"`
	Firewall    FirewallStatus `json:"firewall"`
	HasErrors   bool           `json:"hasErrors"`
	HasWarnings bool           `json:"hasWarnings"`
}

// StartRequest carries mode and port parameters from the frontend.
type StartRequest struct {
	Mode          string `json:"mode"` // "local", "lan", "frp"
	HTTPPort      int    `json:"httpPort"`
	TCPPort       int    `json:"tcpPort"`
	GMPort        int    `json:"gmPort"`
	LANIP         string `json:"lanIp"`
	FRPHostInput  string `json:"frpHostInput"` // "host:port"
	FRPTCPPort    int    `json:"frpTcpPort"`
	CustomPubHost string `json:"customPubHost"`
}

// ServerEnvSettings represents user-editable common toggles stored in server.env.
type ServerEnvSettings struct {
	Exists            bool   `json:"exists"`
	Path              string `json:"path"`
	HTTPPort          int    `json:"httpPort"`
	TCPPort           int    `json:"tcpPort"`
	GMPort            int    `json:"gmPort"`
	PublicHost        string `json:"publicHost"`
	OnlineStrict      bool   `json:"onlineStrict"`
	AllowMockRecharge string `json:"allowMockRecharge"` // "", "1", "0"
	AllowMockSDK      string `json:"allowMockSdk"`      // "", "1", "0"
	StrictLegalEquip  bool   `json:"strictLegalEquip"`
	EnableADBBridge   bool   `json:"enableAdbBridge"`
}

// SavedFRPConfig mirrors server/rta_frp.env.
type SavedFRPConfig struct {
	Host     string `json:"host"`
	HTTPPort int    `json:"httpPort"`
	TCPPort  int    `json:"tcpPort"`
}

// LiveMetrics exposes lightweight telemetry while running.
type LiveMetrics struct {
	PlayerCount   int     `json:"playerCount"`
	OnlineCount   int     `json:"onlineCount"`
	ActiveBattles int     `json:"activeBattles"`
	HeapAllocMB   float64 `json:"heapAllocMb"`
	HTTPTotal     uint64  `json:"httpTotal"`
	TCPTotal      uint64  `json:"tcpTotal"`
	Goroutines    int     `json:"goroutines"`
}

// AppState is the full UI snapshot returned by /api/state.
type AppState struct {
	Status          string            `json:"status"` // "stopped", "starting", "running", "stopping", "error"
	Mode            string            `json:"mode"`
	LastError       string            `json:"lastError"`
	Version         string            `json:"version"`
	WorkDir         string            `json:"workDir"`
	WorkDirOK       bool              `json:"workDirOk"`
	StartedAtUnix   int64             `json:"startedAtUnix"`
	UptimeSeconds   int64             `json:"uptimeSeconds"`
	ClientConnect   string            `json:"clientConnect"`
	HTTPDisplay     string            `json:"httpDisplay"`
	TCPDisplay      string            `json:"tcpDisplay"`
	GMURL           string            `json:"gmUrl"`
	MinimizeToTray  bool              `json:"minimizeToTray"`
	EnableWebGM     bool              `json:"enableWebGm"`
	GMReady         bool              `json:"gmReady"`
	Metrics         *LiveMetrics      `json:"metrics,omitempty"`
	LANInterfaces   []LANInterface    `json:"lanInterfaces"`
	SavedFRP        SavedFRPConfig    `json:"savedFrp"`
	EnvSettings     ServerEnvSettings `json:"envSettings"`
	Preflight       PreflightReport   `json:"preflight"`
	LatestLogSeq    int64             `json:"latestLogSeq"`
	ActiveHTTPPort  int               `json:"activeHttpPort"`
	ActiveTCPPort   int               `json:"activeTcpPort"`
	ActiveGMPort    int               `json:"activeGmPort"`
	ActivePublicURL string            `json:"activePublicUrl"`
}

// ringLogWriter captures stdlib log output from apprun.RunServer without ever blocking.
type ringLogWriter struct {
	mu      sync.Mutex
	partial bytes.Buffer
	lines   []LogEntry
	nextSeq int64
	dropped int64
}

func newRingLogWriter() *ringLogWriter {
	return &ringLogWriter{
		lines: make([]LogEntry, 0, 256),
	}
}

func (w *ringLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.partial.Write(p)
	for {
		data := w.partial.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			if w.partial.Len() > 8192 {
				w.appendLocked(w.partial.String())
				w.partial.Reset()
			}
			break
		}
		line := string(data[:idx])
		w.partial.Next(idx + 1)
		w.appendLocked(line)
	}
	return len(p), nil
}

func (w *ringLogWriter) AppendSystem(level, text string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.nextSeq++
	entry := LogEntry{
		Seq:   w.nextSeq,
		Time:  time.Now().Format("15:04:05"),
		Level: level,
		Text:  text,
	}
	w.pushLocked(entry)
}

func (w *ringLogWriter) appendLocked(raw string) {
	text := strings.TrimRight(raw, "\r\n")
	if strings.TrimSpace(text) == "" {
		return
	}
	w.nextSeq++
	entry := LogEntry{
		Seq:   w.nextSeq,
		Time:  time.Now().Format("15:04:05"),
		Level: classifyLogLine(text),
		Text:  text,
	}
	w.pushLocked(entry)
}

func (w *ringLogWriter) pushLocked(entry LogEntry) {
	if len(w.lines) >= maxLogBufferLines {
		drop := maxLogBufferLines / 5
		copy(w.lines, w.lines[drop:])
		w.lines = w.lines[:len(w.lines)-drop]
		w.dropped += int64(drop)
	}
	w.lines = append(w.lines, entry)
}

func (w *ringLogWriter) Since(sinceSeq int64, limit int) LogBatch {
	w.mu.Lock()
	defer w.mu.Unlock()
	if limit <= 0 || limit > maxLogBufferLines {
		limit = 500
	}
	out := make([]LogEntry, 0, min(limit, len(w.lines)))
	for _, entry := range w.lines {
		if entry.Seq > sinceSeq {
			out = append(out, entry)
		}
	}
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	return LogBatch{
		LatestSeq: w.nextSeq,
		Dropped:   w.dropped,
		Lines:     out,
	}
}

func (w *ringLogWriter) LatestSeq() int64 {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.nextSeq
}

func (w *ringLogWriter) Clear() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lines = w.lines[:0]
}

func classifyLogLine(line string) string {
	upper := strings.ToUpper(line)
	switch {
	case strings.Contains(upper, "[ERROR]") || strings.Contains(upper, "[PORT_ERROR]") || strings.Contains(upper, "PANIC") || strings.Contains(upper, "FAILED"):
		return "error"
	case strings.Contains(upper, "[WARN]") || strings.Contains(upper, "警告"):
		return "warn"
	case strings.Contains(upper, "[GM]"):
		return "gm"
	case strings.Contains(upper, "[STORE]"):
		return "store"
	case strings.Contains(upper, "[TCP]"):
		return "tcp"
	case strings.Contains(upper, "[HTTP]") || strings.Contains(upper, "[CDN]"):
		return "http"
	default:
		return "info"
	}
}

// ServerController manages the in-process apprun.RunServer lifecycle for the desktop GUI.
type ServerController struct {
	mu              sync.Mutex
	workDir         string
	workDirOK       bool
	status          string
	mode            string
	lastError       string
	version         string
	startedAt       time.Time
	cancel          context.CancelFunc
	done            chan struct{}
	managedEnvKeys  map[string]struct{}
	runtimeStatsFn  func() gm.RuntimeStatsSnapshot
	gmHandler       http.Handler
	clientConnect   string
	httpDisplay     string
	tcpDisplay      string
	gmURL           string
	activeHTTPPort  int
	activeTCPPort   int
	activeGMPort    int
	activePublicURL string
	minimizeToTray  bool
	enableWebGM     bool
	lastStartReq    StartRequest

	logs            *ringLogWriter
	onStateChange   func()
	cachedFirewall  FirewallStatus
	firewallChecked time.Time
}

func NewServerController() *ServerController {
	wd, ok := detectServerWorkDir()
	sc := &ServerController{
		workDir:        wd,
		workDirOK:      ok,
		status:         "stopped",
		mode:           modeLocal,
		managedEnvKeys: make(map[string]struct{}),
		minimizeToTray: true,
		logs:           newRingLogWriter(),
	}
	if ok {
		sc.logs.AppendSystem("info", fmt.Sprintf("[GUI] 已定位服务端目录：%s", wd))
	} else {
		sc.logs.AppendSystem("info", fmt.Sprintf("[GUI] 当前目录尚未初始化配表与热更数据（%s），请点击上方「一键初始化并下载」自动拉取运行数据", wd))
	}
	return sc
}

// RefreshWorkDir re-checks whether data/config is now available (e.g. after first-run online bootstrap).
func (c *ServerController) RefreshWorkDir() bool {
	c.mu.Lock()
	curDir := c.workDir
	prevOK := c.workDirOK
	running := c.status == "running" || c.status == "starting" || c.status == "stopping"
	c.mu.Unlock()

	newDir := curDir
	newOK := hasServerConfigDir(curDir)
	if !newOK && !running {
		detectedDir, detectedOK := detectServerWorkDir()
		if detectedOK {
			newDir = detectedDir
			newOK = true
		} else if newDir == "" {
			newDir = detectedDir
		}
	}

	c.mu.Lock()
	c.workDir = newDir
	c.workDirOK = newOK
	c.mu.Unlock()

	if !prevOK && newOK {
		c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 运行数据已就绪（%s），现在可以启动服务端", newDir))
		c.notifyStateChange()
	}
	return newOK
}

func (c *ServerController) SetOnStateChange(fn func()) {
	c.mu.Lock()
	c.onStateChange = fn
	c.mu.Unlock()
}

func (c *ServerController) notifyStateChange() {
	c.mu.Lock()
	fn := c.onStateChange
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (c *ServerController) WorkDir() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.workDir
}

func (c *ServerController) WorkDirOK() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.workDirOK
}

func (c *ServerController) LastStartRequest() StartRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.lastStartReq.Mode == "" {
		return StartRequest{Mode: modeLocal}
	}
	return c.lastStartReq
}

func (c *ServerController) IsRunningOrBusy() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status == "running" || c.status == "starting" || c.status == "stopping"
}

func (c *ServerController) Status() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status
}

func (c *ServerController) GMURL() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gmURL
}

func (c *ServerController) GMHandler() http.Handler {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status != "running" {
		return nil
	}
	return c.gmHandler
}

func (c *ServerController) GMReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status == "running" && c.gmHandler != nil
}

func (c *ServerController) EnableWebGM() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enableWebGM
}

func (c *ServerController) SetEnableWebGM(v bool) {
	c.mu.Lock()
	c.enableWebGM = v
	c.mu.Unlock()
}

func (c *ServerController) MinimizeToTray() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.minimizeToTray
}

func (c *ServerController) SetMinimizeToTray(v bool) {
	c.mu.Lock()
	c.minimizeToTray = v
	c.mu.Unlock()
}

func (c *ServerController) LogsSince(sinceSeq int64, limit int) LogBatch {
	return c.logs.Since(sinceSeq, limit)
}

func (c *ServerController) ClearLogs() {
	c.logs.Clear()
}

func (c *ServerController) RefreshFirewallStatus(httpPort, tcpPort int) FirewallStatus {
	if httpPort <= 0 {
		httpPort = 40080
	}
	if tcpPort <= 0 {
		tcpPort = 40007
	}
	st := CheckFirewallRules(httpPort, tcpPort)
	c.mu.Lock()
	c.cachedFirewall = st
	c.firewallChecked = time.Now()
	c.mu.Unlock()
	return st
}

func (c *ServerController) AllowFirewall(httpPort, tcpPort int) (FirewallStatus, error) {
	if httpPort <= 0 {
		httpPort = 40080
	}
	if tcpPort <= 0 {
		tcpPort = 40007
	}
	c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 正在请求放行 Windows 防火墙端口 TCP %d / %d...", httpPort, tcpPort))
	st, err := AllowFirewallRulesUAC(httpPort, tcpPort)
	c.mu.Lock()
	c.cachedFirewall = st
	c.firewallChecked = time.Now()
	c.mu.Unlock()
	if err != nil {
		c.logs.AppendSystem("warn", fmt.Sprintf("[GUI] 防火墙放行未完成：%v", err))
		return st, err
	}
	c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 防火墙规则已生效：TCP %d 与 %d 已放行", httpPort, tcpPort))
	return st, nil
}

// Start launches apprun.RunServer in-process with the selected mode and parameters.
func (c *ServerController) Start(req StartRequest) error {
	c.mu.Lock()
	if c.status == "running" || c.status == "starting" || c.status == "stopping" {
		cur := c.status
		c.mu.Unlock()
		return fmt.Errorf("服务端当前处于「%s」状态，请稍候或先停止", cur)
	}
	if !c.workDirOK {
		c.mu.Unlock()
		if !c.RefreshWorkDir() {
			wd := c.WorkDir()
			return fmt.Errorf("当前目录（%s）尚未初始化配表数据（data/config），请先点击上方「一键初始化并下载」在线拉取运行数据，或放到完整服务端目录", wd)
		}
		c.mu.Lock()
		if c.status == "running" || c.status == "starting" || c.status == "stopping" {
			cur := c.status
			c.mu.Unlock()
			return fmt.Errorf("服务端当前处于「%s」状态，请稍候或先停止", cur)
		}
	}
	c.lastStartReq = req
	workDir := c.workDir
	c.mu.Unlock()

	envFileMap := loadEnvFileMap(filepath.Join(workDir, "server.env"))
	httpPort := req.HTTPPort
	if httpPort <= 0 {
		httpPort = ParsePortFromAddr(envFileMap["AGF_HTTP_ADDR"], 40080)
	}
	tcpPort := req.TCPPort
	if tcpPort <= 0 {
		tcpPort = ParsePortFromAddr(envFileMap["AGF_TCP_ADDR"], 40007)
	}
	gmPort := req.GMPort
	if gmPort <= 0 {
		gmPort = ParsePortFromAddr(envFileMap["AGF_GM_ADDR"], 40090)
	}

	if CheckPortInUse(httpPort) {
		return fmt.Errorf("本地 HTTP 端口 %d 已被占用（可能已有旧的 server.exe 正在运行），请先关闭旧进程或在高级设置中修改端口", httpPort)
	}
	if CheckPortInUse(tcpPort) {
		return fmt.Errorf("本地 TCP 端口 %d 已被占用（可能已有旧的 server.exe 正在运行），请先关闭旧进程或在高级设置中修改端口", tcpPort)
	}

	mode := strings.TrimSpace(req.Mode)
	if mode != modeLocal && mode != modeLAN && mode != modeFRP {
		mode = modeLocal
	}

	staged := make(map[string]string, len(envFileMap)+10)
	for k, v := range envFileMap {
		staged[k] = v
	}

	// Base runtime paths & listeners
	staged["AGF_WORKDIR"] = workDir
	staged["AGF_DATA_DIR"] = filepath.Join(workDir, "data")
	staged["AGF_HTTP_ADDR"] = fmt.Sprintf(":%d", httpPort)
	staged["AGF_TCP_ADDR"] = fmt.Sprintf(":%d", tcpPort)
	staged["AGF_GM_ADDR"] = fmt.Sprintf("127.0.0.1:%d", gmPort)
	if _, ok := staged["AGF_ENABLE_ADB_BRIDGE"]; !ok {
		staged["AGF_ENABLE_ADB_BRIDGE"] = "0"
	}

	var clientConnect, httpDisplay, tcpDisplay string

	switch mode {
	case modeLocal:
		pubHost := strings.TrimSpace(req.CustomPubHost)
		if pubHost == "" {
			pubHost = strings.TrimSpace(envFileMap["AGF_PUBLIC_HOST"])
		}
		if pubHost == "" {
			pubHost = fmt.Sprintf("10.0.2.2:%d", httpPort)
		}
		staged["AGF_PUBLIC_HOST"] = pubHost
		delete(staged, "AGF_TCP_HOST")
		delete(staged, "AGF_TCP_PORT")
		clientConnect = pubHost
		httpDisplay = fmt.Sprintf("http://%s（本机 :%d）", pubHost, httpPort)
		tcpDisplay = fmt.Sprintf(":%d（跟随 HTTP 主机）", tcpPort)

	case modeLAN:
		lanIP := strings.TrimSpace(req.LANIP)
		if lanIP == "" {
			ifaces := DetectLANInterfaces()
			if len(ifaces) > 0 {
				lanIP = ifaces[0].IP
			}
		}
		if lanIP == "" {
			return errors.New("未检测到可用的局域网 IPv4 地址，请检查 Wi-Fi/网线连接或手动填写局域网 IP")
		}
		if IsFakeIPString(lanIP) {
			return errors.New("所选 IP 属于代理 Fake-IP（198.18.0.0/15），请选择真实的 Wi-Fi 或以太网局域网 IP")
		}
		staged["AGF_PUBLIC_HOST"] = fmt.Sprintf("%s:%d", lanIP, httpPort)
		staged["AGF_TCP_HOST"] = lanIP
		staged["AGF_TCP_PORT"] = fmt.Sprintf("%d", tcpPort)
		clientConnect = fmt.Sprintf("%s:%d", lanIP, httpPort)
		httpDisplay = fmt.Sprintf("http://%s:%d", lanIP, httpPort)
		tcpDisplay = fmt.Sprintf("%s:%d", lanIP, tcpPort)

	case modeFRP:
		res := ResolveFRPEndpoint(req.FRPHostInput)
		if res.Status == "invalid" || res.Status == "fakeip" {
			return errors.New(res.Message)
		}
		frpTCPPort := req.FRPTCPPort
		if frpTCPPort < 1 || frpTCPPort > 65535 {
			return errors.New("无效的 40007 (RTA/战斗) 隧道远程端口，请填写 1~65535 的整数")
		}
		_ = saveFRPConfigFile(filepath.Join(workDir, "rta_frp.env"), SavedFRPConfig{
			Host:     res.ResolvedIP,
			HTTPPort: res.Port,
			TCPPort:  frpTCPPort,
		})
		staged["AGF_PUBLIC_HOST"] = fmt.Sprintf("%s:%d", res.ResolvedIP, res.Port)
		staged["AGF_TCP_HOST"] = res.ResolvedIP
		staged["AGF_TCP_PORT"] = fmt.Sprintf("%d", frpTCPPort)
		clientConnect = fmt.Sprintf("%s:%d", res.ResolvedIP, res.Port)
		httpDisplay = fmt.Sprintf("http://%s:%d → 本机 :%d", res.ResolvedIP, res.Port, httpPort)
		tcpDisplay = fmt.Sprintf("%s:%d → 本机 :%d", res.ResolvedIP, frpTCPPort, tcpPort)
		c.logs.AppendSystem("info", fmt.Sprintf("[GUI][RTA] %s（已保存至 rta_frp.env）", res.Message))
	}

	c.mu.Lock()
	if c.status != "stopped" && c.status != "error" {
		c.mu.Unlock()
		return errors.New("服务端状态已变更，请重试")
	}
	c.applyEnvLocked(staged)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	c.status = "starting"
	c.mode = mode
	c.lastError = ""
	c.cancel = cancel
	c.done = done
	c.clientConnect = clientConnect
	c.httpDisplay = httpDisplay
	c.tcpDisplay = tcpDisplay
	enableWebGM := c.enableWebGM
	if enableWebGM {
		c.gmURL = fmt.Sprintf("http://127.0.0.1:%d", gmPort)
	} else {
		c.gmURL = ""
	}
	c.gmHandler = nil
	c.activeHTTPPort = httpPort
	c.activeTCPPort = tcpPort
	c.activeGMPort = gmPort
	c.activePublicURL = staged["AGF_PUBLIC_HOST"]
	c.runtimeStatsFn = nil
	c.mu.Unlock()

	c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 正在启动服务端（模式：%s，连接地址：%s）...", modeLabel(mode), clientConnect))
	c.notifyStateChange()

	noFallback := false
	disableADB := staged["AGF_ENABLE_ADB_BRIDGE"] != "1" && !strings.EqualFold(staged["AGF_ENABLE_ADB_BRIDGE"], "true")

	go func() {
		var runErr error
		defer func() {
			if rec := recover(); rec != nil {
				runErr = fmt.Errorf("服务端发生未捕获异常: %v", rec)
				c.logs.AppendSystem("error", fmt.Sprintf("[PANIC] %v", rec))
			}

			c.mu.Lock()
			wasStopping := c.status == "stopping"
			if runErr != nil && !wasStopping {
				c.status = "error"
				c.lastError = runErr.Error()
			} else {
				c.status = "stopped"
				if runErr != nil {
					c.lastError = runErr.Error()
				}
			}
			c.cancel = nil
			c.runtimeStatsFn = nil
			c.gmHandler = nil
			c.startedAt = time.Time{}
			if c.done == done {
				c.done = nil
			}
			c.mu.Unlock()

			if runErr != nil {
				c.logs.AppendSystem("error", fmt.Sprintf("[GUI] 服务端异常退出：%v", runErr))
			} else {
				c.logs.AppendSystem("store", "[GUI] 服务端已安全保存 SQLite 存档并停止。")
			}
			close(done)
			c.notifyStateChange()
		}()

		runErr = apprun.RunServer(ctx, apprun.RunOptions{
			ExtraLogOutput:        c.logs,
			DisableClientBridge:   disableADB,
			GMInProcessOnly:       !enableWebGM,
			FreezeStoreOnShutdown: false,
			AllowPortFallback:     &noFallback,
			OnReady: func(info apprun.ServerRuntimeInfo) {
				c.mu.Lock()
				if c.status == "starting" {
					c.status = "running"
				}
				c.startedAt = time.Now()
				c.version = info.Version
				c.runtimeStatsFn = info.RuntimeStats
				c.gmHandler = info.GMHandler
				if info.GMAddr != "" {
					c.gmURL = "http://" + info.GMAddr
					c.activeGMPort = ParsePortFromAddr(info.GMAddr, c.activeGMPort)
				} else {
					c.gmURL = ""
				}
				if info.HTTPPort > 0 {
					c.activeHTTPPort = info.HTTPPort
				}
				if info.TCPPort > 0 {
					c.activeTCPPort = info.TCPPort
				}
				c.mu.Unlock()
				if info.GMAddr != "" {
					c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 服务端就绪！客户端填写：%s | 内置 GM 已就绪（网页端口 http://%s）", clientConnect, info.GMAddr))
				} else {
					c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 服务端就绪！客户端填写：%s | 内置 GM 已就绪（免密直连）", clientConnect))
				}
				c.notifyStateChange()
			},
		})
	}()

	return nil
}

// Stop triggers graceful shutdown and waits until RunServer flushes SQLite and exits.
func (c *ServerController) Stop(timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	c.mu.Lock()
	cancel := c.cancel
	done := c.done
	if done == nil {
		if c.status != "stopped" && c.status != "error" {
			c.status = "stopped"
		}
		c.mu.Unlock()
		return nil
	}
	c.status = "stopping"
	c.mu.Unlock()

	c.logs.AppendSystem("store", "[GUI] 正在优雅关闭服务端并保存 SQLite 存档，请勿强杀进程...")
	c.notifyStateChange()

	if cancel != nil {
		cancel()
	}

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-done:
		return nil
	case <-timer.C:
		c.logs.AppendSystem("error", "[GUI] 等待服务端停服超时")
		return errors.New("停止服务端超时，请查看日志确认存档状态")
	}
}

// Restart stops any active instance cleanly and starts with the new configuration.
func (c *ServerController) Restart(req StartRequest) error {
	if err := c.Stop(15 * time.Second); err != nil {
		return err
	}
	return c.Start(req)
}

func (c *ServerController) applyEnvLocked(staged map[string]string) {
	for oldKey := range c.managedEnvKeys {
		if _, exists := staged[oldKey]; !exists {
			_ = os.Unsetenv(oldKey)
		}
	}
	nextManaged := make(map[string]struct{}, len(staged))
	for k, v := range staged {
		if strings.TrimSpace(v) == "" {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, v)
		}
		nextManaged[k] = struct{}{}
	}
	c.managedEnvKeys = nextManaged
}

// StateSnapshot gathers the complete frontend state snapshot.
func (c *ServerController) StateSnapshot(forceFirewall bool) AppState {
	c.mu.Lock()
	status := c.status
	mode := c.mode
	lastErr := c.lastError
	version := c.version
	workDir := c.workDir
	workDirOK := c.workDirOK
	startedAt := c.startedAt
	clientConnect := c.clientConnect
	httpDisplay := c.httpDisplay
	tcpDisplay := c.tcpDisplay
	gmURL := c.gmURL
	gmReady := status == "running" && c.gmHandler != nil
	minTray := c.minimizeToTray
	enableWebGM := c.enableWebGM
	statsFn := c.runtimeStatsFn
	activeHTTP := c.activeHTTPPort
	activeTCP := c.activeTCPPort
	activeGM := c.activeGMPort
	activePub := c.activePublicURL
	fw := c.cachedFirewall
	fwTime := c.firewallChecked
	c.mu.Unlock()

	if !workDirOK && workDir != "" && hasServerConfigDir(workDir) {
		workDirOK = c.RefreshWorkDir()
		workDir = c.WorkDir()
	}

	envSettings := loadServerEnvSettings(workDir)
	savedFRP := loadFRPConfigFile(filepath.Join(workDir, "rta_frp.env"))
	lanIfaces := DetectLANInterfaces()

	checkHTTP := activeHTTP
	if checkHTTP <= 0 {
		checkHTTP = envSettings.HTTPPort
	}
	checkTCP := activeTCP
	if checkTCP <= 0 {
		checkTCP = envSettings.TCPPort
	}
	checkGM := activeGM
	if checkGM <= 0 {
		checkGM = envSettings.GMPort
	}

	if forceFirewall || fwTime.IsZero() || fw.HTTPPort != checkHTTP || fw.TCPPort != checkTCP || time.Since(fwTime) > 30*time.Second {
		fw = c.RefreshFirewallStatus(checkHTTP, checkTCP)
	}

	var metrics *LiveMetrics
	if status == "running" && statsFn != nil {
		snap := statsFn()
		metrics = &LiveMetrics{
			PlayerCount:   snap.PlayerCount,
			OnlineCount:   snap.OnlineCount,
			ActiveBattles: snap.ActiveBattles,
			HeapAllocMB:   float64(snap.Memory.HeapAllocBytes) / (1024 * 1024),
			HTTPTotal:     snap.Network.HTTPTotal,
			TCPTotal:      snap.Network.TCPTotal,
			Goroutines:    snap.NumGoroutine,
		}
	}

	var uptime int64
	var startedUnix int64
	if !startedAt.IsZero() && status == "running" {
		startedUnix = startedAt.Unix()
		uptime = int64(time.Since(startedAt).Seconds())
	}

	preflight := buildPreflightReport(workDir, workDirOK, status == "running" || status == "starting", enableWebGM, checkHTTP, checkTCP, checkGM, fw)

	return AppState{
		Status:          status,
		Mode:            mode,
		LastError:       lastErr,
		Version:         version,
		WorkDir:         workDir,
		WorkDirOK:       workDirOK,
		StartedAtUnix:   startedUnix,
		UptimeSeconds:   uptime,
		ClientConnect:   clientConnect,
		HTTPDisplay:     httpDisplay,
		TCPDisplay:      tcpDisplay,
		GMURL:           gmURL,
		MinimizeToTray:  minTray,
		EnableWebGM:     enableWebGM,
		GMReady:         gmReady,
		Metrics:         metrics,
		LANInterfaces:   lanIfaces,
		SavedFRP:        savedFRP,
		EnvSettings:     envSettings,
		Preflight:       preflight,
		LatestLogSeq:    c.logs.LatestSeq(),
		ActiveHTTPPort:  checkHTTP,
		ActiveTCPPort:   checkTCP,
		ActiveGMPort:    checkGM,
		ActivePublicURL: activePub,
	}
}

// SaveEnvSettings persists edited common settings into <workDir>/server.env while preserving unknown keys.
func (c *ServerController) SaveEnvSettings(in ServerEnvSettings) error {
	workDir := c.WorkDir()
	if workDir == "" {
		return errors.New("未定位服务端工作目录")
	}
	if in.HTTPPort < 1 || in.HTTPPort > 65535 || in.TCPPort < 1 || in.TCPPort > 65535 || in.GMPort < 1 || in.GMPort > 65535 {
		return errors.New("端口号必须为 1~65535 之间的整数")
	}
	envPath := filepath.Join(workDir, "server.env")
	existing := loadEnvFileMap(envPath)
	existing["AGF_HTTP_ADDR"] = fmt.Sprintf(":%d", in.HTTPPort)
	existing["AGF_TCP_ADDR"] = fmt.Sprintf(":%d", in.TCPPort)
	existing["AGF_GM_ADDR"] = fmt.Sprintf("127.0.0.1:%d", in.GMPort)
	if strings.TrimSpace(in.PublicHost) != "" {
		existing["AGF_PUBLIC_HOST"] = strings.TrimSpace(in.PublicHost)
	} else {
		delete(existing, "AGF_PUBLIC_HOST")
	}
	if in.OnlineStrict {
		existing["AGF_ONLINE_STRICT"] = "1"
	} else {
		existing["AGF_ONLINE_STRICT"] = "0"
	}
	if in.AllowMockRecharge == "0" || in.AllowMockRecharge == "1" {
		existing["AGF_ALLOW_MOCK_RECHARGE"] = in.AllowMockRecharge
	} else {
		delete(existing, "AGF_ALLOW_MOCK_RECHARGE")
	}
	if in.AllowMockSDK == "0" || in.AllowMockSDK == "1" {
		existing["AGF_ALLOW_MOCK_SDK"] = in.AllowMockSDK
	} else {
		delete(existing, "AGF_ALLOW_MOCK_SDK")
	}
	if in.StrictLegalEquip {
		existing["AGF_STRICT_LEGAL_EQUIP"] = "1"
	} else {
		delete(existing, "AGF_STRICT_LEGAL_EQUIP")
	}
	if in.EnableADBBridge {
		existing["AGF_ENABLE_ADB_BRIDGE"] = "1"
	} else {
		existing["AGF_ENABLE_ADB_BRIDGE"] = "0"
	}

	var sb strings.Builder
	sb.WriteString("# AGFNEW 服务端环境配置（由桌面控制台保存）\n")
	orderedKeys := []string{
		"AGF_ENABLE_ADB_BRIDGE",
		"AGF_HTTP_ADDR",
		"AGF_TCP_ADDR",
		"AGF_GM_ADDR",
		"AGF_PUBLIC_HOST",
		"AGF_ONLINE_STRICT",
		"AGF_ALLOW_MOCK_RECHARGE",
		"AGF_ALLOW_MOCK_SDK",
		"AGF_STRICT_LEGAL_EQUIP",
	}
	written := make(map[string]struct{}, len(orderedKeys))
	for _, k := range orderedKeys {
		if v, ok := existing[k]; ok && strings.TrimSpace(v) != "" {
			sb.WriteString(k)
			sb.WriteByte('=')
			sb.WriteString(v)
			sb.WriteByte('\n')
			written[k] = struct{}{}
		}
	}
	for k, v := range existing {
		if _, ok := written[k]; ok || strings.TrimSpace(v) == "" {
			continue
		}
		sb.WriteString(k)
		sb.WriteByte('=')
		sb.WriteString(v)
		sb.WriteByte('\n')
	}

	if err := os.WriteFile(envPath, []byte(sb.String()), 0o644); err != nil {
		return fmt.Errorf("写入 server.env 失败: %w", err)
	}
	c.logs.AppendSystem("info", fmt.Sprintf("[GUI] 已保存配置至 %s（重启服务端后生效）", envPath))
	return nil
}

func hasServerConfigDir(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	info, err := os.Stat(filepath.Join(dir, "data", "config", "BattleData_Xls.json"))
	return err == nil && !info.IsDir()
}

func dirHasCDNBaseArchives(dir string) bool {
	if strings.TrimSpace(dir) == "" {
		return false
	}
	for _, pat := range []string{
		filepath.Join(dir, "agf_cdn_*.zip"),
		filepath.Join(dir, "cdn", "agf_cdn_*.zip"),
	} {
		if matches, err := filepath.Glob(pat); err == nil && len(matches) > 0 {
			return true
		}
	}
	return false
}

func detectServerWorkDir() (string, bool) {
	envWD := strings.TrimSpace(os.Getenv("AGF_WORKDIR"))
	exeDir := ""
	if exe, err := os.Executable(); err == nil {
		exeDir = filepath.Dir(exe)
	}
	cwd, _ := os.Getwd()
	return detectServerWorkDirFor(envWD, exeDir, cwd)
}

func detectServerWorkDirFor(envWD, exeDir, cwd string) (string, bool) {
	normAbs := func(p string) string {
		p = strings.TrimSpace(p)
		if p == "" {
			return ""
		}
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}

	envWD = normAbs(envWD)
	exeDir = normAbs(exeDir)
	cwd = normAbs(cwd)

	if envWD != "" && hasServerConfigDir(envWD) {
		return envWD, true
	}
	if exeDir != "" && hasServerConfigDir(exeDir) {
		return exeDir, true
	}
	// If the user placed AGFNEW控制台.exe alongside agf_cdn_*.zip base packs in a fresh folder,
	// lock to exeDir for cold bootstrap instead of drifting into an unrelated parent server/ folder.
	if envWD == "" && exeDir != "" && dirHasCDNBaseArchives(exeDir) {
		return exeDir, false
	}

	candidates := make([]string, 0, 16)
	add := func(p string) {
		p = normAbs(p)
		if p != "" {
			candidates = append(candidates, p)
		}
	}

	if envWD != "" {
		add(envWD)
	}
	if exeDir != "" {
		dir := exeDir
		for i := 0; i < 5; i++ {
			add(dir)
			add(filepath.Join(dir, "server"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	if cwd != "" {
		dir := cwd
		for i := 0; i < 5; i++ {
			add(dir)
			add(filepath.Join(dir, "server"))
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}

	for _, cand := range candidates {
		if hasServerConfigDir(cand) {
			return cand, true
		}
	}
	if exeDir != "" {
		return exeDir, false
	}
	return cwd, false
}

func buildPreflightReport(workDir string, workDirOK, selfRunning, enableWebGM bool, httpPort, tcpPort, gmPort int, fw FirewallStatus) PreflightReport {
	checks := make([]CheckItem, 0, 6)
	hasErr, hasWarn := false, false

	// 1. Config tables
	if workDirOK {
		checks = append(checks, CheckItem{
			ID:     "config",
			Label:  "配表目录 data/config",
			Status: "ok",
			Detail: filepath.Join(workDir, "data", "config"),
		})
	} else {
		hasErr = true
		checks = append(checks, CheckItem{
			ID:     "config",
			Label:  "配表目录 data/config",
			Status: "error",
			Detail: "尚未初始化运行数据（data/config），请点击上方「一键初始化并下载」在线拉取，或将控制台放到已有服务端目录",
		})
	}

	// 2. CDN version & base packs
	cdnVerFound, cdnBaseFound := detectCDNState(workDir)
	switch {
	case cdnVerFound && cdnBaseFound:
		checks = append(checks, CheckItem{
			ID:     "cdn",
			Label:  "热更与底包 CDN 资源",
			Status: "ok",
			Detail: "已检测到版本清单与基础资源底包",
		})
	case cdnVerFound && !cdnBaseFound:
		hasWarn = true
		checks = append(checks, CheckItem{
			ID:     "cdn",
			Label:  "热更与底包 CDN 资源",
			Status: "warn",
			Detail: "仅检测到版本文件，未检测到基础资源底包（agf_cdn_*.zip 或 CriWareMedia/Resources）",
		})
	default:
		hasWarn = true
		checks = append(checks, CheckItem{
			ID:     "cdn",
			Label:  "热更与底包 CDN 资源",
			Status: "warn",
			Detail: "未检测到 CDN 版本文件，客户端首次热更可能无法拉取资源",
		})
	}

	// 3. Ports check
	// 运行态下嵌入式服务端由本进程直接托管并已确认监听端口，不再每 1.8 秒对 40007/40080/40090
	// 发起空 TCP 拨号探测（避免在 server_traffic.log 里持续刷出 uid=0 duration_ms=0 reason="eof"）。
	addPortCheck := func(id, label string, port int) {
		if selfRunning && port > 0 {
			checks = append(checks, CheckItem{
				ID:     id,
				Label:  label,
				Status: "ok",
				Detail: fmt.Sprintf("端口 %d 正在由本服务端监听", port),
			})
			return
		}
		inUse := CheckPortInUse(port)
		if inUse {
			hasErr = true
			checks = append(checks, CheckItem{
				ID:     id,
				Label:  label,
				Status: "error",
				Detail: fmt.Sprintf("端口 %d 已被其他进程占用（可能已有旧的 server.exe 运行中）", port),
			})
		} else {
			checks = append(checks, CheckItem{
				ID:     id,
				Label:  label,
				Status: "ok",
				Detail: fmt.Sprintf("端口 %d 空闲可用", port),
			})
		}
	}
	addPortCheck("port_http", "HTTP / 热更端口", httpPort)
	addPortCheck("port_tcp", "TCP 战斗 / 聊天端口", tcpPort)
	if enableWebGM {
		addPortCheck("port_gm", "可选浏览器 GM 端口", gmPort)
	} else {
		checks = append(checks, CheckItem{
			ID:     "port_gm",
			Label:  "GM 管理模块",
			Status: "ok",
			Detail: "已原生内置到本窗口（不占用 40090 端口，免密直连）",
		})
	}

	// 4. Firewall check
	if fw.Supported {
		if fw.AllReady {
			checks = append(checks, CheckItem{
				ID:     "firewall",
				Label:  "Windows 防火墙（无线联机）",
				Status: "ok",
				Detail: fw.Message,
			})
		} else {
			checks = append(checks, CheckItem{
				ID:     "firewall",
				Label:  "Windows 防火墙（无线联机）",
				Status: "info",
				Detail: fw.Message,
			})
		}
	}

	return PreflightReport{
		WorkDir:     workDir,
		WorkDirOK:   workDirOK,
		Checks:      checks,
		Firewall:    fw,
		HasErrors:   hasErr,
		HasWarnings: hasWarn,
	}
}

func detectCDNState(workDir string) (verFound, baseFound bool) {
	fileExists := func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && !info.IsDir()
	}
	dirExists := func(p string) bool {
		info, err := os.Stat(p)
		return err == nil && info.IsDir()
	}
	globExists := func(pattern string) bool {
		matches, err := filepath.Glob(pattern)
		return err == nil && len(matches) > 0
	}

	cdnSub := filepath.Join("cdn", "go.OtakuGames.ArteryGear.bilibili", "files", "ag_game")
	parentCDNSub := filepath.Join("..", cdnSub)

	verFound = fileExists(filepath.Join(workDir, cdnSub, "version")) ||
		fileExists(filepath.Join(workDir, parentCDNSub, "version")) ||
		globExists(filepath.Join(workDir, "cdn", "agf_cdn_*.zip")) ||
		globExists(filepath.Join(workDir, "agf_cdn_*.zip"))

	baseFound = (dirExists(filepath.Join(workDir, cdnSub, "CriWareMedia")) && dirExists(filepath.Join(workDir, cdnSub, "Resources"))) ||
		(dirExists(filepath.Join(workDir, parentCDNSub, "CriWareMedia")) && dirExists(filepath.Join(workDir, parentCDNSub, "Resources"))) ||
		globExists(filepath.Join(workDir, "cdn", "agf_cdn_*.zip")) ||
		globExists(filepath.Join(workDir, "agf_cdn_*.zip")) ||
		globExists(filepath.Join(workDir, "..", "cdn", "agf_cdn_*.zip"))
	return verFound, baseFound
}

func loadEnvFileMap(path string) map[string]string {
	out := make(map[string]string)
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		eq := strings.IndexByte(line, '=')
		if eq <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:eq])
		v := strings.TrimSpace(line[eq+1:])
		if k != "" {
			out[k] = v
		}
	}
	return out
}

func loadServerEnvSettings(workDir string) ServerEnvSettings {
	envPath := filepath.Join(workDir, "server.env")
	_, statErr := os.Stat(envPath)
	m := loadEnvFileMap(envPath)
	return ServerEnvSettings{
		Exists:            statErr == nil,
		Path:              envPath,
		HTTPPort:          ParsePortFromAddr(m["AGF_HTTP_ADDR"], 40080),
		TCPPort:           ParsePortFromAddr(m["AGF_TCP_ADDR"], 40007),
		GMPort:            ParsePortFromAddr(m["AGF_GM_ADDR"], 40090),
		PublicHost:        m["AGF_PUBLIC_HOST"],
		OnlineStrict:      m["AGF_ONLINE_STRICT"] == "1" || strings.EqualFold(m["AGF_ONLINE_STRICT"], "true"),
		AllowMockRecharge: m["AGF_ALLOW_MOCK_RECHARGE"],
		AllowMockSDK:      m["AGF_ALLOW_MOCK_SDK"],
		StrictLegalEquip:  m["AGF_STRICT_LEGAL_EQUIP"] == "1" || strings.EqualFold(m["AGF_STRICT_LEGAL_EQUIP"], "true"),
		EnableADBBridge:   m["AGF_ENABLE_ADB_BRIDGE"] == "1" || strings.EqualFold(m["AGF_ENABLE_ADB_BRIDGE"], "true"),
	}
}

func loadFRPConfigFile(path string) SavedFRPConfig {
	m := loadEnvFileMap(path)
	cfg := SavedFRPConfig{
		Host:     strings.TrimSpace(m["FRP_HOST"]),
		HTTPPort: ParsePortFromAddr(m["FRP_HTTP_PORT"], 0),
		TCPPort:  ParsePortFromAddr(m["FRP_TCP_PORT"], 51264),
	}
	if IsFakeIPString(cfg.Host) {
		cfg.Host = ""
	}
	return cfg
}

func saveFRPConfigFile(path string, cfg SavedFRPConfig) error {
	var sb strings.Builder
	sb.WriteString("# 自动记录的 SakuraFrp RTA 穿透参数（供桌面控制台与 启动RTA穿透服务端.bat 共用）\n")
	sb.WriteString("FRP_HOST=" + cfg.Host + "\n")
	sb.WriteString(fmt.Sprintf("FRP_HTTP_PORT=%d\n", cfg.HTTPPort))
	sb.WriteString(fmt.Sprintf("FRP_TCP_PORT=%d\n", cfg.TCPPort))
	return os.WriteFile(path, []byte(sb.String()), 0o644)
}

func modeLabel(mode string) string {
	switch mode {
	case modeLAN:
		return "无线手机联机"
	case modeFRP:
		return "RTA 穿透联机"
	default:
		return "单机 / 模拟器"
	}
}
