package main

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"server/gm"
)

//go:embed web/*
var embeddedDesktopWebFS embed.FS

type desktopApp struct {
	ctrl    *ServerController
	updater *DesktopUpdater

	mu             sync.Mutex
	mainWin        *mygo.Window
	tray           *mygo.Tray
	trayStatusItem *mygo.MenuItem
	trayToggleItem *mygo.MenuItem
	trayGMItem     *mygo.MenuItem
	trayNotified   bool
	iconIdlePNG    []byte
	iconRunningPNG []byte
	quitting       atomic.Bool
	quitInProgress atomic.Bool
}

func main() {
	mygo.App.SetName("AGFNEW_Desktop")
	mygo.Theme.SetSource(mygo.ThemeDark)

	ctrl := NewServerController()
	waitedForOld := handlePostUpdateStartupArgs(os.Args[1:], ctrl.WorkDir())
	setupWritableRuntimePaths(ctrl.WorkDir())

	lockOK := mygo.App.RequestSingleInstanceLock()
	if !lockOK && waitedForOld {
		// Brief retry window in case the exiting pre-update process is still releasing its mutex.
		for i := 0; i < 12 && !lockOK; i++ {
			time.Sleep(250 * time.Millisecond)
			lockOK = mygo.App.RequestSingleInstanceLock()
		}
	}
	if !lockOK {
		return
	}

	app := &desktopApp{
		ctrl:           ctrl,
		updater:        NewDesktopUpdater(ctrl),
		iconIdlePNG:    buildAppIconPNG(false),
		iconRunningPNG: buildAppIconPNG(true),
	}

	desktopWebFS, err := fs.Sub(embeddedDesktopWebFS, "web")
	if err != nil {
		log.Fatalf("failed to open embedded desktop web assets: %v", err)
	}
	if err := mygo.Protocol.Handle("mygo", app.buildRouter(gm.WebFS(), desktopWebFS)); err != nil {
		log.Fatalf("failed to register mygo protocol handler: %v", err)
	}

	app.ctrl.SetOnStateChange(func() {
		app.syncTrayState()
	})

	mygo.App.OnSecondInstance(func(args []string, workingDir string) {
		app.showMainWindow()
	})

	mygo.App.OnWindowAllClosed(func() {
		if app.quitting.Load() {
			mygo.App.Quit()
		}
	})

	mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
		if e.SessionEnding {
			// OS logout/shutdown: must flush SQLite synchronously before returning.
			_ = app.ctrl.Stop(8 * time.Second)
			return
		}
		if app.ctrl.IsRunningOrBusy() {
			e.PreventDefault()
			app.requestSafeQuit()
			return
		}
		app.quitting.Store(true)
	})

	mygo.App.OnQuit(func() {
		app.mu.Lock()
		tray := app.tray
		app.tray = nil
		app.mu.Unlock()
		if tray != nil {
			tray.Destroy()
		}
	})

	mygo.App.WhenReady(func() {
		app.setupTray()
		app.createMainWindow()
		if app.updater != nil && app.updater.AutoCheckEnabled() {
			go func() {
				time.Sleep(1800 * time.Millisecond)
				_, _ = app.updater.CheckNow(context.Background(), true)
			}()
		}
	})

	if err := mygo.App.Run(); err != nil {
		log.Printf("mygo app exited with error: %v", err)
		os.Exit(1)
	}
}

func (a *desktopApp) createMainWindow() {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           "AGFNEW 机动战姬：聚变 — 一体化服务端控制台",
		URL:             "/",
		Width:           1280,
		Height:          820,
		MinWidth:        940,
		MinHeight:       620,
		Hidden:          false,
		AutoHideMenuBar: true,
		BackgroundColor: "light-dark(#e7eef6, #0b111b)",
		StateKey:        "agfnew_desktop_unified_v3",
	})
	_ = win.SetIcon(a.iconIdlePNG)

	win.Page().OnDidFailLoad(func(e *mygo.LoadError) {
		if e != nil {
			a.ctrl.logs.AppendSystem("error", "[GUI] 页面加载失败："+e.Description)
		}
	})

	win.OnClose(func(e *mygo.CloseEvent) {
		if a.quitting.Load() {
			return
		}
		if a.ctrl.IsRunningOrBusy() && a.ctrl.MinimizeToTray() {
			e.PreventDefault()
			win.Hide()
			a.notifyMinimizedToTrayOnce()
			return
		}
		if a.ctrl.IsRunningOrBusy() {
			e.PreventDefault()
			a.requestSafeQuit()
			return
		}
		a.quitting.Store(true)
		go mygo.App.Quit()
	})

	win.OnClosed(func() {
		a.mu.Lock()
		if a.mainWin == win {
			a.mainWin = nil
		}
		a.mu.Unlock()
	})

	a.mu.Lock()
	a.mainWin = win
	a.mu.Unlock()
}

func (a *desktopApp) setupTray() {
	statusItem := &mygo.MenuItem{
		ID:       "status",
		Label:    "状态：已停止",
		Disabled: true,
	}
	toggleItem := &mygo.MenuItem{
		ID:    "toggle",
		Label: "启动服务端（单机模式）",
		Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			go func() {
				if a.ctrl.IsRunningOrBusy() {
					_ = a.ctrl.Stop(15 * time.Second)
				} else {
					_ = a.ctrl.Start(StartRequest{Mode: modeLocal})
				}
			}()
		},
	}
	gmItem := &mygo.MenuItem{
		ID:       "gm",
		Label:    "进入 GM 功能",
		Disabled: true,
		Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
			go a.focusGMOverview()
		},
	}

	menu := mygo.NewMenu([]*mygo.MenuItem{
		statusItem,
		mygo.Separator(),
		{
			Label: "显示控制台窗口",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.showMainWindow()
			},
		},
		toggleItem,
		gmItem,
		mygo.Separator(),
		{
			Label: "安全保存并退出",
			Click: func(_ *mygo.MenuItem, _ *mygo.Window) {
				a.requestSafeQuit()
			},
		},
	})

	tray, err := mygo.NewTray(mygo.TrayOptions{
		ID:      "agfnew-desktop-tray",
		Icon:    a.iconIdlePNG,
		ToolTip: "AGFNEW 服务端控制台（已停止）",
		Menu:    menu,
	})
	if err != nil {
		log.Printf("[GUI] tray init failed: %v", err)
		return
	}
	tray.OnClick(func() {
		a.showMainWindow()
	})

	a.mu.Lock()
	a.tray = tray
	a.trayStatusItem = statusItem
	a.trayToggleItem = toggleItem
	a.trayGMItem = gmItem
	a.mu.Unlock()
}

func (a *desktopApp) syncTrayState() {
	status := a.ctrl.Status()
	busy := status == "starting" || status == "stopping"
	gmReady := a.ctrl.GMReady()

	a.mu.Lock()
	tray := a.tray
	statusItem := a.trayStatusItem
	toggleItem := a.trayToggleItem
	gmItem := a.trayGMItem
	win := a.mainWin
	a.mu.Unlock()

	if tray == nil {
		return
	}

	switch status {
	case "running":
		_ = tray.SetIcon(a.iconRunningPNG, false)
		tray.SetToolTip("AGFNEW 服务端运行中")
		if win != nil {
			_ = win.SetIcon(a.iconRunningPNG)
		}
		if statusItem != nil {
			statusItem.SetLabel("状态：运行中")
		}
		if toggleItem != nil {
			toggleItem.SetLabel("停止服务端（保存存档）")
			toggleItem.SetEnabled(true)
		}
		if gmItem != nil {
			gmItem.SetEnabled(gmReady)
		}
	case "starting":
		tray.SetToolTip("AGFNEW 服务端启动中...")
		if statusItem != nil {
			statusItem.SetLabel("状态：启动中...")
		}
		if toggleItem != nil {
			toggleItem.SetLabel("正在启动...")
			toggleItem.SetEnabled(false)
		}
		if gmItem != nil {
			gmItem.SetEnabled(false)
		}
	case "stopping":
		tray.SetToolTip("AGFNEW 正在保存存档并停止...")
		if statusItem != nil {
			statusItem.SetLabel("状态：保存存档中...")
		}
		if toggleItem != nil {
			toggleItem.SetLabel("正在保存存档...")
			toggleItem.SetEnabled(false)
		}
		if gmItem != nil {
			gmItem.SetEnabled(false)
		}
	default:
		_ = tray.SetIcon(a.iconIdlePNG, false)
		tray.SetToolTip("AGFNEW 服务端控制台（已停止）")
		if win != nil {
			_ = win.SetIcon(a.iconIdlePNG)
		}
		if statusItem != nil {
			if status == "error" {
				statusItem.SetLabel("状态：启动失败 / 异常停止")
			} else {
				statusItem.SetLabel("状态：已停止")
			}
		}
		if toggleItem != nil {
			toggleItem.SetLabel("启动服务端（单机模式）")
			toggleItem.SetEnabled(!busy)
		}
		if gmItem != nil {
			gmItem.SetEnabled(false)
		}
	}
}

func (a *desktopApp) showMainWindow() {
	a.mu.Lock()
	win := a.mainWin
	a.mu.Unlock()
	if win == nil {
		mygo.App.WhenReady(func() {
			a.createMainWindow()
		})
		return
	}
	win.Show()
	win.Focus()
}

func (a *desktopApp) focusGMOverview() {
	a.showMainWindow()
	a.mu.Lock()
	win := a.mainWin
	a.mu.Unlock()
	if win != nil && win.Page() != nil {
		_, _ = win.Page().Eval("window.__agfSelectGM && window.__agfSelectGM()")
	}
}

func (a *desktopApp) notifyMinimizedToTrayOnce() {
	a.mu.Lock()
	if a.trayNotified {
		a.mu.Unlock()
		return
	}
	a.trayNotified = true
	a.mu.Unlock()

	_ = mygo.NewNotification(mygo.NotificationOptions{
		ID:    "agfnew-tray-hint",
		Title: "AGFNEW 服务端仍在后台运行",
		Body:  "窗口已收起到系统托盘，单击托盘图标可重新打开，右键菜单可安全保存并退出。",
	}).Show()
}

func (a *desktopApp) requestSafeQuit() {
	if !a.quitInProgress.CompareAndSwap(false, true) {
		return
	}
	go func() {
		_ = a.ctrl.Stop(15 * time.Second)
		a.quitting.Store(true)
		mygo.App.Quit()
	}()
}

// buildUnifiedIndexHTML reuses server/gm/web/index.html directly and injects our
// desktop control plane stylesheet and controller script into the same DOM.
func buildUnifiedIndexHTML(gmFS fs.FS) ([]byte, error) {
	raw, err := fs.ReadFile(gmFS, "index.html")
	if err != nil {
		return nil, err
	}
	html := string(raw)
	html = strings.Replace(html, "<title>AGFNEW GM</title>", "<title>AGFNEW 机动战姬：聚变 — 一体化服务端控制台</title>", 1)
	injection := "  <link rel=\"stylesheet\" href=\"/_desktop/desktop.css\">\n  <script src=\"/_desktop/desktop.js\" defer></script>\n</head>"
	if idx := strings.Index(html, "</head>"); idx >= 0 {
		html = html[:idx] + injection + html[idx+len("</head>"):]
	} else {
		html += injection
	}
	return []byte(html), nil
}

func (a *desktopApp) buildRouter(gmFS, desktopFS fs.FS) http.Handler {
	mux := http.NewServeMux()
	unifiedIndex, err := buildUnifiedIndexHTML(gmFS)
	if err != nil {
		log.Fatalf("failed to build unified desktop index.html: %v", err)
	}
	gmStyles, _ := fs.ReadFile(gmFS, "styles.css")
	gmAppJS, _ := fs.ReadFile(gmFS, "app.js")
	gmFontSaira, _ := fs.ReadFile(gmFS, "fonts/Saira-var.woff2")
	desktopFileSrv := http.StripPrefix("/_desktop/", mygo.FileServer(desktopFS))

	// Direct in-process GM API & icon dispatch (zero network hop, zero password gate)
	dispatchGM := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h := a.ctrl.GMHandler(); h != nil {
			h.ServeHTTP(w, r)
			return
		}
		// Server is stopped: keep GM frontend cleanly idle without auth/network error popups.
		if r.URL.Path == "/api/session" {
			writeJSON(w, http.StatusOK, map[string]any{
				"authenticated": false,
				"setupRequired": false,
			})
			return
		}
		writeErr(w, http.StatusServiceUnavailable, "服务端尚未启动")
	})

	mux.Handle("/api/", dispatchGM)
	mux.Handle("/icons/", dispatchGM)

	// Unified GM base assets
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/", "/index.html":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(unifiedIndex)
		case "/styles.css":
			w.Header().Set("Content-Type", "text/css; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gmStyles)
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gmAppJS)
		case "/fonts/Saira-var.woff2":
			if len(gmFontSaira) == 0 {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "font/woff2")
			w.Header().Set("Cache-Control", "public, max-age=86400")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(gmFontSaira)
		default:
			if bytes.HasPrefix([]byte(r.URL.Path), []byte("/_desktop/")) {
				desktopFileSrv.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		}
	})

	mux.Handle("/_desktop/desktop.css", desktopFileSrv)
	mux.Handle("/_desktop/desktop.js", desktopFileSrv)

	// Desktop control plane APIs
	mux.HandleFunc("/_desktop/api/state", func(w http.ResponseWriter, r *http.Request) {
		forceFW := r.URL.Query().Get("fw") == "1"
		writeJSON(w, http.StatusOK, a.ctrl.StateSnapshot(forceFW))
	})

	mux.HandleFunc("/_desktop/api/logs", func(w http.ResponseWriter, r *http.Request) {
		since, _ := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64)
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		writeJSON(w, http.StatusOK, a.ctrl.LogsSince(since, limit))
	})

	mux.HandleFunc("/_desktop/api/logs/clear", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		a.ctrl.ClearLogs()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/_desktop/api/start", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req StartRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数解析失败: "+err.Error())
			return
		}
		if err := a.ctrl.Start(req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": a.ctrl.StateSnapshot(false)})
	})

	mux.HandleFunc("/_desktop/api/stop", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := a.ctrl.Stop(15 * time.Second); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": a.ctrl.StateSnapshot(false)})
	})

	mux.HandleFunc("/_desktop/api/restart", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req StartRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "请求参数解析失败: "+err.Error())
			return
		}
		if err := a.ctrl.Restart(req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": a.ctrl.StateSnapshot(false)})
	})

	mux.HandleFunc("/_desktop/api/resolve-frp", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Input string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "参数错误")
			return
		}
		writeJSON(w, http.StatusOK, ResolveFRPEndpoint(req.Input))
	})

	mux.HandleFunc("/_desktop/api/firewall/allow", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			HTTPPort int `json:"httpPort"`
			TCPPort  int `json:"tcpPort"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		st, err := a.ctrl.AllowFirewall(req.HTTPPort, req.TCPPort)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error(), "firewall": st})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "firewall": st})
	})

	mux.HandleFunc("/_desktop/api/open-folder", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Target string `json:"target"` // "root", "data", "logs", "cdn"
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		wd := a.ctrl.WorkDir()
		target := wd
		switch req.Target {
		case "data":
			target = filepath.Join(wd, "data")
		case "logs":
			target = filepath.Join(wd, "logs")
		case "cdn":
			cand := filepath.Join(wd, "cdn")
			if _, err := os.Stat(cand); err != nil {
				parent := filepath.Join(wd, "..", "cdn")
				if _, err2 := os.Stat(parent); err2 == nil {
					cand = parent
				}
			}
			target = cand
		}
		if _, err := os.Stat(target); err != nil {
			writeErr(w, http.StatusNotFound, "目录不存在："+target)
			return
		}
		if err := mygo.Shell.OpenPath(target); err != nil {
			writeErr(w, http.StatusInternalServerError, "打开目录失败: "+err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/_desktop/api/copy", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Text string `json:"text"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "参数错误")
			return
		}
		mygo.Clipboard.WriteText(req.Text)
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/_desktop/api/theme", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			Theme string `json:"theme"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		switch req.Theme {
		case "light":
			mygo.Theme.SetSource(mygo.ThemeLight)
		case "system":
			mygo.Theme.SetSource(mygo.ThemeSystem)
		default:
			mygo.Theme.SetSource(mygo.ThemeDark)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	})

	mux.HandleFunc("/_desktop/api/prefs", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			MinimizeToTray *bool `json:"minimizeToTray"`
			EnableWebGM    *bool `json:"enableWebGm"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "参数错误")
			return
		}
		if req.MinimizeToTray != nil {
			a.ctrl.SetMinimizeToTray(*req.MinimizeToTray)
		}
		if req.EnableWebGM != nil {
			a.ctrl.SetEnableWebGM(*req.EnableWebGM)
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": a.ctrl.StateSnapshot(false)})
	})

	mux.HandleFunc("/_desktop/api/env/save", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req ServerEnvSettings
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "参数解析失败: "+err.Error())
			return
		}
		if err := a.ctrl.SaveEnvSettings(req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": a.ctrl.StateSnapshot(false)})
	})

	mux.HandleFunc("/_desktop/api/update/status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, a.updater.StatusSnapshot())
	})

	mux.HandleFunc("/_desktop/api/update/check", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			UpdateURL *string `json:"updateUrl"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.UpdateURL != nil {
			if err := a.updater.UpdateConfig(req.UpdateURL, nil); err != nil {
				writeErr(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		snap, err := a.updater.CheckNow(r.Context(), false)
		if err != nil {
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error(), "update": snap})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "update": snap})
	})

	mux.HandleFunc("/_desktop/api/update/apply", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		if err := a.updater.StartApplyAsync(func() {
			a.quitting.Store(true)
			mygo.App.Quit()
		}); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "update": a.updater.StatusSnapshot()})
	})

	mux.HandleFunc("/_desktop/api/update/cancel", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		a.updater.CancelApply()
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "update": a.updater.StatusSnapshot()})
	})

	mux.HandleFunc("/_desktop/api/update/config", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var req struct {
			UpdateURL *string `json:"updateUrl"`
			AutoCheck *bool   `json:"autoCheck"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "参数解析失败")
			return
		}
		if err := a.updater.UpdateConfig(req.UpdateURL, req.AutoCheck); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "update": a.updater.StatusSnapshot()})
	})

	mux.HandleFunc("/_desktop/api/quit", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		a.requestSafeQuit()
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{
		"ok":    false,
		"error": msg,
	})
}

// setupWritableRuntimePaths chooses a verified writable base folder for WebView2 user-data,
// window state, and crash logs. On Windows machines where AppData/Local or Temp denies writes
// from newly compiled executables, placing WebView2 cache alongside the executable prevents
// msedgewebview2.exe from crashing inside msedge_elf.dll (0x80000003).
func setupWritableRuntimePaths(workDir string) {
	candidates := make([]string, 0, 4)
	if exe, err := os.Executable(); err == nil {
		candidates = append(candidates, filepath.Join(filepath.Dir(exe), ".agfnew_desktop_cache"))
	}
	if strings.TrimSpace(workDir) != "" {
		candidates = append(candidates, filepath.Join(workDir, ".agfnew_desktop_cache"))
	}
	if localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA")); localApp != "" {
		candidates = append(candidates, filepath.Join(localApp, "AGFNEW_Desktop"))
	}
	if tmp := strings.TrimSpace(os.TempDir()); tmp != "" {
		candidates = append(candidates, filepath.Join(tmp, "AGFNEW_Desktop"))
	}

	var base string
	for _, cand := range candidates {
		if ensureWritableDir(cand) {
			base = cand
			break
		}
	}
	if base == "" {
		return
	}

	userDataDir := filepath.Join(base, "userdata")
	cacheDir := filepath.Join(base, "cache")
	logsDir := filepath.Join(base, "logs")
	wvDir := filepath.Join(base, "webview2")

	_ = os.MkdirAll(userDataDir, 0o755)
	_ = os.MkdirAll(cacheDir, 0o755)
	_ = os.MkdirAll(logsDir, 0o755)
	_ = os.MkdirAll(wvDir, 0o755)

	mygo.App.SetPath(mygo.PathUserData, userDataDir)
	mygo.App.SetPath(mygo.PathCache, cacheDir)
	mygo.App.SetPath(mygo.PathLogs, logsDir)
	if strings.TrimSpace(os.Getenv("WEBVIEW2_USER_DATA_FOLDER")) == "" {
		_ = os.Setenv("WEBVIEW2_USER_DATA_FOLDER", wvDir)
	}
}

func ensureWritableDir(dir string) bool {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false
	}
	probe := filepath.Join(dir, ".write_probe.tmp")
	f, err := os.OpenFile(probe, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return false
	}
	_ = f.Close()
	_ = os.Remove(probe)
	return true
}
