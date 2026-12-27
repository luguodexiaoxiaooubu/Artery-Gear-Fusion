package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"server/updatepkg"
)

const (
	desktopPrefsFilename   = ".agfnew_desktop_prefs.json"
	desktopVersionFilename = ".agfnew_desktop_version.json"
	windowsSynchronizeMask = 0x00100000
	windowsDetachedFlag    = 0x00000008
)

type desktopUpdatePrefs struct {
	UpdateURL       string `json:"updateUrl"`
	AutoCheckUpdate bool   `json:"autoCheckUpdate"`
}

type desktopInstalledVersion struct {
	Version    string `json:"version"`
	CDNVersion string `json:"cdnVersion"`
	AppliedAt  string `json:"appliedAt"`
}

// UpdateStatusSnapshot is returned to the desktop UI via /_desktop/api/update/status.
type UpdateStatusSnapshot struct {
	Status            string             `json:"status"` // idle, checking, up_to_date, available, downloading, applying, restarting, updated, offline, error
	CurrentVersion    string             `json:"currentVersion"`
	CurrentCDNVersion string             `json:"currentCdnVersion"`
	UpdateURL         string             `json:"updateUrl"`
	AutoCheck         bool               `json:"autoCheck"`
	KeyID             string             `json:"keyId"`
	SignaturePinned   bool               `json:"signaturePinned"`
	SignatureVerified bool               `json:"signatureVerified"`
	LatestVersion     string             `json:"latestVersion"`
	LatestCDNVersion  string             `json:"latestCdnVersion"`
	ReleasedAt        string             `json:"releasedAt"`
	Notes             string             `json:"notes"`
	NeedsUpdate       bool               `json:"needsUpdate"`
	NeedsExeUpdate    bool               `json:"needsExeUpdate"`
	PendingFiles      int                `json:"pendingFiles"`
	SkippedFiles      int                `json:"skippedFiles"`
	DownloadBytes     int64              `json:"downloadBytes"`
	RawBytes          int64              `json:"rawBytes"`
	Progress          updatepkg.Progress `json:"progress"`
	LastCheckedAt     string             `json:"lastCheckedAt"`
	LastError         string             `json:"lastError"`
	Message           string             `json:"message"`
}

// DesktopUpdater coordinates signed incremental checks, downloads, atomic swaps, and self-relaunch.
type DesktopUpdater struct {
	ctrl *ServerController

	mu                sync.Mutex
	status            string
	updateURL         string
	autoCheck         bool
	signatureVerified bool
	plan              *updatepkg.Plan
	progress          updatepkg.Progress
	lastCheckedAt     time.Time
	lastError         string
	message           string
	busy              bool
	cancelOp          context.CancelFunc

	// Optional test-only overrides (zero values always use pinned production key/ID).
	publicKeyOverride     ed25519.PublicKey
	expectedKeyIDOverride string
}

func NewDesktopUpdater(ctrl *ServerController) *DesktopUpdater {
	u := &DesktopUpdater{
		ctrl:      ctrl,
		status:    "idle",
		updateURL: defaultUpdateFeedURL,
		autoCheck: strings.TrimSpace(defaultUpdateFeedURL) != "",
		message:   "尚未配置更新源",
	}
	u.loadPrefs()
	if envURL := strings.TrimSpace(os.Getenv("AGF_UPDATE_URL")); envURL != "" {
		u.updateURL = strings.TrimRight(envURL, "/")
	}
	return u
}

func (u *DesktopUpdater) prefsPath() string {
	wd := u.ctrl.WorkDir()
	if strings.TrimSpace(wd) == "" {
		return ""
	}
	return filepath.Join(wd, desktopPrefsFilename)
}

func (u *DesktopUpdater) versionRecordPath() string {
	wd := u.ctrl.WorkDir()
	if strings.TrimSpace(wd) == "" {
		return ""
	}
	return filepath.Join(wd, desktopVersionFilename)
}

func (u *DesktopUpdater) loadPrefs() {
	p := u.prefsPath()
	if p == "" {
		return
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return
	}
	var prefs desktopUpdatePrefs
	if err := json.Unmarshal(raw, &prefs); err != nil {
		return
	}
	if strings.TrimSpace(prefs.UpdateURL) != "" {
		u.updateURL = strings.TrimRight(strings.TrimSpace(prefs.UpdateURL), "/")
	}
	u.autoCheck = prefs.AutoCheckUpdate
}

func (u *DesktopUpdater) savePrefsLocked() error {
	p := u.prefsPath()
	if p == "" {
		return errors.New("未定位服务端目录，无法保存更新设置")
	}
	prefs := desktopUpdatePrefs{
		UpdateURL:       u.updateURL,
		AutoCheckUpdate: u.autoCheck,
	}
	raw, err := json.MarshalIndent(prefs, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(p, append(raw, '\n'), 0o644)
}

func (u *DesktopUpdater) readInstalledVersion() desktopInstalledVersion {
	rec := desktopInstalledVersion{
		Version: desktopBuildVersion,
	}
	if p := u.versionRecordPath(); p != "" {
		if raw, err := os.ReadFile(p); err == nil {
			var saved desktopInstalledVersion
			if json.Unmarshal(raw, &saved) == nil && strings.TrimSpace(saved.Version) != "" {
				rec = saved
			}
		}
	}
	if desktopBuildVersion != "" && desktopBuildVersion != "dev" {
		// Prefer stamped exe version if newer or if no disk record exists.
		if rec.Version == "" || rec.Version == "dev" {
			rec.Version = desktopBuildVersion
		}
	}
	if rec.Version == "" {
		rec.Version = "dev"
	}
	return rec
}

func (u *DesktopUpdater) writeInstalledVersion(version, cdnVersion string) {
	p := u.versionRecordPath()
	if p == "" {
		return
	}
	rec := desktopInstalledVersion{
		Version:    version,
		CDNVersion: cdnVersion,
		AppliedAt:  time.Now().Format(time.RFC3339),
	}
	if raw, err := json.MarshalIndent(rec, "", "  "); err == nil {
		_ = os.WriteFile(p, append(raw, '\n'), 0o644)
	}
}

func readLocalCDNVersion(workDir string) string {
	if strings.TrimSpace(workDir) == "" {
		return ""
	}
	base := updatepkg.ResolveCDNBaseDir(workDir)
	vp := filepath.Join(base, "cdn", "go.OtakuGames.ArteryGear.bilibili", "files", "ag_game", "version")
	raw, err := os.ReadFile(vp)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (u *DesktopUpdater) AutoCheckEnabled() bool {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.autoCheck && strings.TrimSpace(u.updateURL) != ""
}

func (u *DesktopUpdater) UpdateConfig(updateURL *string, autoCheck *bool) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if updateURL != nil {
		trimmed := strings.TrimRight(strings.TrimSpace(*updateURL), "/")
		if trimmed == "" {
			trimmed = defaultUpdateFeedURL
		}
		if trimmed != "" && !strings.HasPrefix(trimmed, "http://") && !strings.HasPrefix(trimmed, "https://") {
			return errors.New("更新源地址必须以 http:// 或 https:// 开头")
		}
		u.updateURL = trimmed
	}
	if autoCheck != nil {
		u.autoCheck = *autoCheck
	}
	return u.savePrefsLocked()
}

func (u *DesktopUpdater) StatusSnapshot() UpdateStatusSnapshot {
	u.mu.Lock()
	defer u.mu.Unlock()

	rec := u.readInstalledVersion()
	curCDN := readLocalCDNVersion(u.ctrl.WorkDir())
	if curCDN == "" {
		curCDN = rec.CDNVersion
	}

	snap := UpdateStatusSnapshot{
		Status:            u.status,
		CurrentVersion:    rec.Version,
		CurrentCDNVersion: curCDN,
		UpdateURL:         u.updateURL,
		AutoCheck:         u.autoCheck,
		KeyID:             defaultUpdateKeyID,
		SignaturePinned:   len(defaultUpdatePublicKey()) > 0,
		SignatureVerified: u.signatureVerified,
		Progress:          u.progress,
		LastError:         u.lastError,
		Message:           u.message,
	}
	if !u.lastCheckedAt.IsZero() {
		snap.LastCheckedAt = u.lastCheckedAt.Format("15:04:05")
	}
	if u.plan != nil && u.plan.Manifest != nil {
		m := u.plan.Manifest
		snap.LatestVersion = m.Version
		snap.LatestCDNVersion = m.CDNVersion
		snap.ReleasedAt = m.ReleasedAt
		snap.Notes = m.Notes
		snap.NeedsUpdate = u.plan.NeedsUpdate()
		snap.NeedsExeUpdate = u.plan.NeedsExeUpdate
		snap.PendingFiles = u.plan.TotalPendingItems()
		snap.SkippedFiles = u.plan.SkippedFiles
		snap.DownloadBytes = u.plan.DownloadBytes
		snap.RawBytes = u.plan.RawBytes
	}
	return snap
}

func (u *DesktopUpdater) clientLocked() *updatepkg.Client {
	pub := defaultUpdatePublicKey()
	keyID := defaultUpdateKeyID
	if len(u.publicKeyOverride) > 0 {
		pub = u.publicKeyOverride
	}
	if strings.TrimSpace(u.expectedKeyIDOverride) != "" {
		keyID = u.expectedKeyIDOverride
	}
	return &updatepkg.Client{
		BaseURL:       u.updateURL,
		PublicKey:     pub,
		ExpectedKeyID: keyID,
	}
}

// validateBootstrapWorkDir ensures a cold-start directory (without data/config yet) is a safe,
// writable user folder rather than a drive root or OS system directory.
func validateBootstrapWorkDir(workDir string) error {
	wd := strings.TrimSpace(workDir)
	if wd == "" {
		return errors.New("未检测到控制台所在目录，请将 AGFNEW控制台.exe 放到新建文件夹（如 D:\\AGFServer）后再试")
	}
	abs, err := filepath.Abs(wd)
	if err != nil {
		return fmt.Errorf("解析工作目录失败：%w", err)
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("目标目录不存在或不可访问：%s", abs)
	}
	if filepath.Dir(abs) == abs {
		return fmt.Errorf("不能直接在磁盘根目录（%s）初始化，请先新建一个子文件夹（如 D:\\AGFServer）并把控制台放进去", abs)
	}
	lowAbs := strings.ToLower(abs)
	for _, envKey := range []string{"WINDIR", "SystemRoot", "ProgramFiles", "ProgramFiles(x86)", "ProgramData"} {
		sysDir := strings.TrimSpace(os.Getenv(envKey))
		if sysDir == "" {
			continue
		}
		if sysAbs, err := filepath.Abs(sysDir); err == nil {
			lowSys := strings.ToLower(filepath.Clean(sysAbs))
			if lowAbs == lowSys || strings.HasPrefix(lowAbs, lowSys+string(os.PathSeparator)) {
				return fmt.Errorf("不能在系统目录（%s）初始化，请先在普通盘新建文件夹（如 D:\\AGFServer）并把控制台放进去", abs)
			}
		}
	}
	probe, err := os.CreateTemp(abs, ".agfnew_write_probe_*")
	if err != nil {
		return fmt.Errorf("当前目录（%s）没有写入权限，请将控制台移到普通文件夹（如 D:\\AGFServer）后再试：%v", abs, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	return nil
}

// CheckNow queries <updateURL>/latest.json, verifies Ed25519 signature, and computes incremental plan.
func (u *DesktopUpdater) CheckNow(ctx context.Context, silent bool) (UpdateStatusSnapshot, error) {
	u.mu.Lock()
	if u.busy {
		snap := u.statusSnapshotUnlocked()
		u.mu.Unlock()
		return snap, errors.New("当前正在执行更新操作，请稍候")
	}
	u.busy = true
	u.status = "checking"
	u.lastError = ""
	u.message = "正在检查增量更新..."
	client := u.clientLocked()
	u.mu.Unlock()

	if strings.TrimSpace(client.BaseURL) == "" {
		err := errors.New("尚未配置更新源地址")
		u.mu.Lock()
		u.busy = false
		u.status = "idle"
		u.lastError = ""
		u.message = "尚未配置更新源"
		snap := u.statusSnapshotUnlocked()
		u.mu.Unlock()
		return snap, err
	}

	defer func() {
		u.mu.Lock()
		u.busy = false
		u.mu.Unlock()
	}()

	timeout := 8 * time.Second
	if silent {
		timeout = 4 * time.Second
	}
	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	manifest, err := client.FetchManifest(reqCtx)
	if err != nil {
		u.mu.Lock()
		u.lastCheckedAt = time.Now()
		u.signatureVerified = false
		if silent && isLikelyNetworkUnavailable(err) {
			u.status = "offline"
			u.lastError = ""
			u.message = "未连接更新源（单机模式不受影响）"
		} else {
			u.status = "error"
			u.lastError = err.Error()
			u.message = "检查更新失败：" + err.Error()
		}
		snap := u.statusSnapshotUnlocked()
		u.mu.Unlock()
		if !silent {
			u.ctrl.logs.AppendSystem("warn", "[UPDATE] 检查更新失败："+err.Error())
		}
		return snap, err
	}

	exePath, _ := os.Executable()
	workDir := u.ctrl.WorkDir()
	plan, err := updatepkg.BuildPlan(manifest, workDir, exePath)
	if err != nil {
		u.mu.Lock()
		u.lastCheckedAt = time.Now()
		u.status = "error"
		u.lastError = err.Error()
		u.message = "分析本地差异失败：" + err.Error()
		snap := u.statusSnapshotUnlocked()
		u.mu.Unlock()
		return snap, err
	}

	u.mu.Lock()
	u.lastCheckedAt = time.Now()
	u.signatureVerified = true
	u.plan = plan
	u.lastError = ""
	if plan.NeedsUpdate() {
		u.status = "available"
		if !u.ctrl.WorkDirOK() {
			u.message = fmt.Sprintf("首次初始化 %s：需在线下载运行数据 %d 项（%.2f MB），完成后即可直接启动服务端",
				manifest.Version, plan.TotalPendingItems(), float64(plan.DownloadBytes)/(1024*1024))
		} else {
			u.message = fmt.Sprintf("发现新版本 %s：需增量下载 %d 项（%.2f MB），已跳过 %d 项未变动文件",
				manifest.Version, plan.TotalPendingItems(), float64(plan.DownloadBytes)/(1024*1024), plan.SkippedFiles)
		}
	} else {
		u.ctrl.RefreshWorkDir()
		u.status = "up_to_date"
		u.message = fmt.Sprintf("当前已是最新版本 %s（Ed25519 签名已校验）", manifest.Version)
	}
	snap := u.statusSnapshotUnlocked()
	u.mu.Unlock()

	if plan.NeedsUpdate() {
		u.ctrl.logs.AppendSystem("info", "[UPDATE] "+snap.Message)
	} else if !silent {
		u.ctrl.logs.AppendSystem("info", "[UPDATE] "+snap.Message)
	}
	return snap, nil
}

func (u *DesktopUpdater) statusSnapshotUnlocked() UpdateStatusSnapshot {
	rec := u.readInstalledVersion()
	curCDN := readLocalCDNVersion(u.ctrl.WorkDir())
	if curCDN == "" {
		curCDN = rec.CDNVersion
	}
	snap := UpdateStatusSnapshot{
		Status:            u.status,
		CurrentVersion:    rec.Version,
		CurrentCDNVersion: curCDN,
		UpdateURL:         u.updateURL,
		AutoCheck:         u.autoCheck,
		KeyID:             defaultUpdateKeyID,
		SignaturePinned:   len(defaultUpdatePublicKey()) > 0,
		SignatureVerified: u.signatureVerified,
		Progress:          u.progress,
		LastError:         u.lastError,
		Message:           u.message,
	}
	if !u.lastCheckedAt.IsZero() {
		snap.LastCheckedAt = u.lastCheckedAt.Format("15:04:05")
	}
	if u.plan != nil && u.plan.Manifest != nil {
		m := u.plan.Manifest
		snap.LatestVersion = m.Version
		snap.LatestCDNVersion = m.CDNVersion
		snap.ReleasedAt = m.ReleasedAt
		snap.Notes = m.Notes
		snap.NeedsUpdate = u.plan.NeedsUpdate()
		snap.NeedsExeUpdate = u.plan.NeedsExeUpdate
		snap.PendingFiles = u.plan.TotalPendingItems()
		snap.SkippedFiles = u.plan.SkippedFiles
		snap.DownloadBytes = u.plan.DownloadBytes
		snap.RawBytes = u.plan.RawBytes
	}
	return snap
}

// StartApplyAsync starts incremental download, verification, safe server stop, atomic swap,
// and automatic relaunch (when exe updated) or automatic server restart (when assets-only).
func (u *DesktopUpdater) StartApplyAsync(onRelaunchQuit func()) error {
	u.mu.Lock()
	if u.busy {
		u.mu.Unlock()
		return errors.New("已有更新任务正在进行中")
	}
	if !u.ctrl.WorkDirOK() {
		if err := validateBootstrapWorkDir(u.ctrl.WorkDir()); err != nil {
			u.mu.Unlock()
			return err
		}
	}
	u.busy = true
	u.status = "downloading"
	u.lastError = ""
	u.progress = updatepkg.Progress{Phase: "downloading"}
	u.message = "正在准备增量更新..."
	ctx, cancel := context.WithCancel(context.Background())
	u.cancelOp = cancel
	client := u.clientLocked()
	cachedPlan := u.plan
	u.mu.Unlock()

	go u.runApply(ctx, client, cachedPlan, onRelaunchQuit)
	return nil
}

func (u *DesktopUpdater) CancelApply() {
	u.mu.Lock()
	cancel := u.cancelOp
	u.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

func (u *DesktopUpdater) runApply(ctx context.Context, client *updatepkg.Client, plan *updatepkg.Plan, onRelaunchQuit func()) {
	defer func() {
		u.mu.Lock()
		u.cancelOp = nil
		if u.status != "restarting" {
			u.busy = false
		}
		u.mu.Unlock()
	}()

	fail := func(msg string) {
		u.mu.Lock()
		u.status = "error"
		u.lastError = msg
		u.message = "更新失败：" + msg
		u.mu.Unlock()
		u.ctrl.logs.AppendSystem("error", "[UPDATE] "+msg)
	}

	workDir := u.ctrl.WorkDir()
	wasColdInit := !u.ctrl.WorkDirOK()
	if wasColdInit {
		if err := validateBootstrapWorkDir(workDir); err != nil {
			fail(err.Error())
			return
		}
	}
	exePath, err := os.Executable()
	if err != nil {
		fail("无法获取当前程序路径：" + err.Error())
		return
	}

	// Refresh manifest & plan right before staging so we never apply a stale signature.
	manifest, err := client.FetchManifest(ctx)
	if err != nil {
		fail("获取或校验签名更新清单失败：" + err.Error())
		return
	}
	plan, err = updatepkg.BuildPlan(manifest, workDir, exePath)
	if err != nil {
		fail("计算本地增量差异失败：" + err.Error())
		return
	}
	u.mu.Lock()
	u.plan = plan
	u.signatureVerified = true
	u.mu.Unlock()

	if !plan.NeedsUpdate() {
		u.ctrl.RefreshWorkDir()
		u.writeInstalledVersion(manifest.Version, manifest.CDNVersion)
		u.mu.Lock()
		u.status = "up_to_date"
		u.message = fmt.Sprintf("本地文件已全部是最新（%s），无需下载", manifest.Version)
		u.mu.Unlock()
		u.ctrl.logs.AppendSystem("info", "[UPDATE] 本地文件已全部最新，无需更新")
		return
	}

	u.ctrl.logs.AppendSystem("info", fmt.Sprintf("[UPDATE] 开始下载增量更新 %s（共 %d 项，%.2f MB）...",
		manifest.Version, plan.TotalPendingItems(), float64(plan.DownloadBytes)/(1024*1024)))

	stagingDir := filepath.Join(workDir, ".agfnew_update_staging", sanitizeVersionDir(manifest.Version))
	staged, err := client.StagePlan(ctx, plan, stagingDir, func(p updatepkg.Progress) {
		u.mu.Lock()
		u.progress = p
		if p.TotalBytes > 0 {
			pct := float64(p.DoneBytes) * 100.0 / float64(p.TotalBytes)
			u.message = fmt.Sprintf("正在下载 (%d/%d · %.1f%% · %.0f KB/s)：%s",
				p.DoneFiles, p.TotalFiles, pct, p.SpeedBps/1024.0, filepath.Base(p.CurrentFile))
		} else {
			u.message = fmt.Sprintf("正在下载 (%d/%d)：%s", p.DoneFiles, p.TotalFiles, filepath.Base(p.CurrentFile))
		}
		u.mu.Unlock()
	})
	if err != nil {
		fail(err.Error())
		return
	}

	// All files downloaded & SHA256 verified! Now stop server cleanly before touching live files.
	u.mu.Lock()
	u.status = "applying"
	u.progress.Phase = "applying"
	u.message = "校验全部通过，正在安全停服并落盘存档..."
	u.mu.Unlock()

	wasRunning := u.ctrl.IsRunningOrBusy()
	lastReq := u.ctrl.LastStartRequest()
	if wasRunning {
		u.ctrl.logs.AppendSystem("info", "[UPDATE] 正在安全停止服务端以确保 SQLite 存档完整落盘...")
		if stopErr := u.ctrl.Stop(15 * time.Second); stopErr != nil {
			fail("停止服务端失败，为保护存档已中止更新：" + stopErr.Error())
			return
		}
	}

	// Apply asset files atomically with automatic rollback on error.
	appliedCount, err := updatepkg.ApplyStagedAssets(staged)
	if err != nil {
		fail("应用资源文件失败（已回滚）：" + err.Error())
		if wasRunning {
			_ = u.ctrl.Start(lastReq)
		}
		return
	}
	u.ctrl.logs.AppendSystem("info", fmt.Sprintf("[UPDATE] 已原子更新 %d 项配表/图标/热更文件", appliedCount))
	u.ctrl.RefreshWorkDir()

	// Replace desktop executable if changed.
	if staged.StagedExePath != "" && manifest.DesktopExe != nil {
		u.mu.Lock()
		u.message = "正在安全替换桌面控制台程序..."
		u.mu.Unlock()

		_, err := updatepkg.ApplyStagedExe(staged.StagedExePath, exePath, manifest.DesktopExe.RawSHA256, manifest.DesktopExe.RawSize)
		if err != nil {
			fail(err.Error())
			return
		}
		u.writeInstalledVersion(manifest.Version, manifest.CDNVersion)
		_ = os.RemoveAll(filepath.Join(workDir, ".agfnew_update_staging"))

		u.mu.Lock()
		u.status = "restarting"
		u.message = fmt.Sprintf("已升级至 %s，正在自动重启控制台...", manifest.Version)
		u.mu.Unlock()
		u.ctrl.logs.AppendSystem("info", fmt.Sprintf("[UPDATE] 已升级至 %s，正在拉起新版程序并退出旧进程...", manifest.Version))

		if spawnErr := spawnRelaunchedExe(exePath, os.Getpid()); spawnErr != nil {
			fail("新版程序已替换成功，但自动拉起失败（请手动重新双击打开）：" + spawnErr.Error())
			return
		}
		time.Sleep(350 * time.Millisecond)
		if onRelaunchQuit != nil {
			onRelaunchQuit()
		}
		return
	}

	// Assets-only update: clean staging, record version, and restore running server if it was active.
	u.writeInstalledVersion(manifest.Version, manifest.CDNVersion)
	_ = os.RemoveAll(filepath.Join(workDir, ".agfnew_update_staging"))

	if wasRunning {
		u.mu.Lock()
		u.message = "资源更新完成，正在重新启动服务端..."
		u.mu.Unlock()
		if startErr := u.ctrl.Start(lastReq); startErr != nil {
			fail("资源更新成功，但自动重启服务端失败：" + startErr.Error())
			return
		}
	}

	u.mu.Lock()
	u.status = "updated"
	u.plan = &updatepkg.Plan{
		Manifest:     manifest,
		WorkDir:      workDir,
		SkippedFiles: len(manifest.Files),
	}
	if wasColdInit {
		u.message = fmt.Sprintf("首次初始化完成（%s，已下载 %d 项运行数据），现在可以点击右上角「启动服务端」", manifest.Version, appliedCount)
	} else {
		u.message = fmt.Sprintf("增量更新完成（%s，共更新 %d 项，存档安全无损）", manifest.Version, appliedCount)
	}
	u.mu.Unlock()
	u.ctrl.logs.AppendSystem("info", "[UPDATE] "+u.message)
}

func sanitizeVersionDir(v string) string {
	var b strings.Builder
	for _, r := range v {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "latest"
	}
	return b.String()
}

func isLikelyNetworkUnavailable(err error) bool {
	if err == nil {
		return false
	}
	s := strings.ToLower(err.Error())
	return strings.Contains(s, "deadline exceeded") ||
		strings.Contains(s, "timeout") ||
		strings.Contains(s, "no such host") ||
		strings.Contains(s, "connectex") ||
		strings.Contains(s, "connection refused") ||
		strings.Contains(s, "unreachable") ||
		strings.Contains(s, "http 404")
}

// handlePostUpdateStartupArgs waits for the exiting pre-update process PID (when relaunched with
// --wait-pid <pid>) so single-instance lock handoff succeeds cleanly, and removes stale .old backups.
func handlePostUpdateStartupArgs(args []string, workDir string) bool {
	waited := false
	for i := 0; i < len(args)-1; i++ {
		if args[i] == "--wait-pid" {
			if pid, err := strconv.Atoi(strings.TrimSpace(args[i+1])); err == nil && pid > 0 {
				waitForParentPIDExit(pid, 10*time.Second)
				waited = true
			}
		}
	}
	if exe, err := os.Executable(); err == nil {
		updatepkg.CleanupLeftovers(exe, workDir)
	}
	return waited
}

func waitForParentPIDExit(pid int, maxWait time.Duration) {
	if pid <= 0 {
		return
	}
	h, err := syscall.OpenProcess(windowsSynchronizeMask, false, uint32(pid))
	if err != nil {
		// Parent already exited.
		return
	}
	defer syscall.CloseHandle(h)
	ms := uint32(maxWait.Milliseconds())
	if ms == 0 {
		ms = 5000
	}
	_, _ = syscall.WaitForSingleObject(h, ms)
	// Brief grace period for Windows handle teardown.
	time.Sleep(150 * time.Millisecond)
}

func spawnRelaunchedExe(exePath string, waitPID int) error {
	cmd := exec.Command(exePath, "--wait-pid", strconv.Itoa(waitPID))
	cmd.Dir = filepath.Dir(exePath)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | windowsDetachedFlag,
	}
	return cmd.Start()
}
