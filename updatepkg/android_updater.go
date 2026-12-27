package updatepkg

import (
	"context"
	"crypto/ed25519"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// DefaultUpdateFeedURL is empty in self-hosted open-source builds; pass a custom feed URL
	// at runtime or override in your own fork/build if you host a signed update feed.
	DefaultUpdateFeedURL = ""

	// DefaultUpdateKeyID and DefaultUpdatePubKeyHex can be overridden in custom builds
	// to pin an Ed25519 signing public key for self-hosted incremental update feeds.
	DefaultUpdateKeyID     = ""
	DefaultUpdatePubKeyHex = ""

	// AndroidShellVersion identifies the Kotlin/Manifest shell contract version built into the APK.
	AndroidShellVersion = 1

	AndroidUpdateStateFile  = "online_update_state.json"
	AndroidNativeUpdatesDir = "native_updates"
	AndroidStagingDirName   = ".agfnew_update_staging"
	AndroidStagedPlanFile   = "android_staged_plan.json"
	AndroidCDNStubDirName   = "cdn_stub"
)

// LegacyRetiredUpdateFeedURLs lists optional retired feed URLs to rewrite to DefaultUpdateFeedURL
// in custom deployments. Empty in pure open-source self-hosted builds.
var LegacyRetiredUpdateFeedURLs = []string{}

// ResolveEffectiveFeedURL trims rawURL and rewrites empty or retired official feed URLs
// to DefaultUpdateFeedURL while preserving any user-configured third-party mirror URL.
func ResolveEffectiveFeedURL(rawURL string) (resolved string, migrated bool) {
	u := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if u == "" {
		return DefaultUpdateFeedURL, false
	}
	for _, legacy := range LegacyRetiredUpdateFeedURLs {
		if strings.EqualFold(u, strings.TrimRight(legacy, "/")) {
			return DefaultUpdateFeedURL, true
		}
	}
	return u, false
}

// RequiredAndroidJNISymbols are exported by every compatible Android libagfserver.so.
// Requiring both the 6 core lifecycle symbols and the 4 updater symbols ensures an online
// kernel update can never downgrade/replace the library with one that loses update capability.
var RequiredAndroidJNISymbols = []string{
	"JNI_OnLoad",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeStart",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeStop",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeIsRunning",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeTrimMemory",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeGetVersion",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeCheckUpdate",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeStageUpdate",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeCommitUpdate",
	"Java_go_OtakuGames_ArteryGear_server_NativeServer_nativeCancelUpdate",
}

// DefaultUpdatePublicKey decodes the pinned Ed25519 public key.
func DefaultUpdatePublicKey() ed25519.PublicKey {
	raw, err := hex.DecodeString(strings.TrimSpace(DefaultUpdatePubKeyHex))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(raw)
}

// AndroidUpdateState is persisted atomically at <serverRoot>/online_update_state.json
// and read by Kotlin's AndroidUpdateLoader BEFORE System.load() on every :server boot.
type AndroidUpdateState struct {
	SchemaVersion      int    `json:"schema_version"`
	InstalledVersion   string `json:"installed_version,omitempty"`
	CDNVersion         string `json:"cdn_version,omitempty"`
	BuildCommit        string `json:"build_commit,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
	ApkBundleVersion   string `json:"apk_bundle_version,omitempty"`
	ApkLastUpdateMs    int64  `json:"apk_last_update_ms,omitempty"`
	ABI                string `json:"abi,omitempty"`
	ActiveSoPath       string `json:"active_so_path,omitempty"`
	ActiveSoSHA256     string `json:"active_so_sha256,omitempty"`
	ActiveSoSize       int64  `json:"active_so_size,omitempty"`
	ActiveSoVersion    string `json:"active_so_version,omitempty"`
	PendingVerify      bool   `json:"pending_verify,omitempty"`
	DlopenAttempts     int    `json:"dlopen_attempts,omitempty"`
	StartAttempts      int    `json:"start_attempts,omitempty"`
	LastFallbackReason string `json:"last_fallback_reason,omitempty"`
	FailedSoSHA256     string `json:"failed_so_sha256,omitempty"`
}

// AndroidPlanOptions supplies device & local-state inputs for building an Android update plan.
type AndroidPlanOptions struct {
	ServerRoot          string
	ABI                 string // "arm64-v8a" or "armeabi-v7a"
	CurrentSoPath       string // active updated .so or APK built-in nativeLibraryDir/libagfserver.so
	BuiltinSoPath       string // fallback built-in nativeLibraryDir/libagfserver.so
	ShellVersion        int
	IgnoreFailedSoGuard bool
}

// AndroidPlan summarizes the exact incremental work required for an Android server/AIO device.
type AndroidPlan struct {
	Manifest             *UpdateManifest
	ServerRoot           string
	CDNStubRoot          string
	ABI                  string
	CurrentSoPath        string
	NeedsSoUpdate        bool
	SoArtifact           *AndroidLibArtifact
	SoAvailableInFeed    bool
	SoBlockedReason      string
	ShellUpgradeRequired bool
	ShellNotice          string
	PendingFiles         []PlannedFile
	SkippedFiles         int
	DownloadBytes        int64
	RawBytes             int64
}

// NeedsUpdate reports whether either libagfserver.so or at least one data/CDN asset file needs updating.
func (p *AndroidPlan) NeedsUpdate() bool {
	if p == nil {
		return false
	}
	return p.NeedsSoUpdate || len(p.PendingFiles) > 0
}

// TotalPendingItems returns the total number of blobs to download (assets + optional .so).
func (p *AndroidPlan) TotalPendingItems() int {
	if p == nil {
		return 0
	}
	n := len(p.PendingFiles)
	if p.NeedsSoUpdate {
		n++
	}
	return n
}

// AndroidStagedPlan is written to <stagingDir>/android_staged_plan.json after StageAndroidUpdate
// succeeds, allowing CommitStagedAndroidUpdate to run after ServerService stops cleanly.
type AndroidStagedPlan struct {
	SchemaVersion int                 `json:"schema_version"`
	Version       string              `json:"version"`
	CDNVersion    string              `json:"cdn_version,omitempty"`
	BuildCommit   string              `json:"build_commit,omitempty"`
	ReleasedAt    string              `json:"released_at,omitempty"`
	Notes         string              `json:"notes,omitempty"`
	ABI           string              `json:"abi"`
	StagingDir    string              `json:"staging_dir"`
	StagedSoPath  string              `json:"staged_so_path,omitempty"`
	SoArtifact    *AndroidLibArtifact `json:"so_artifact,omitempty"`
	StagedFiles   []StagedFile        `json:"staged_files"`
}

// AndroidCheckRequest is the JSON input passed from Kotlin to nativeCheckUpdate / nativeStageUpdate.
type AndroidCheckRequest struct {
	FeedURL             string `json:"feed_url,omitempty"`
	ServerRoot          string `json:"server_root"`
	ABI                 string `json:"abi"`
	CurrentSoPath       string `json:"current_so_path,omitempty"`
	BuiltinSoPath       string `json:"builtin_so_path,omitempty"`
	CurrentVersion      string `json:"current_version,omitempty"`
	ShellVersion        int    `json:"shell_version,omitempty"`
	TimeoutSec          int    `json:"timeout_sec,omitempty"`
	IgnoreFailedSoGuard bool   `json:"ignore_failed_so_guard,omitempty"`
}

// AndroidCheckResult is returned as UTF-8 JSON to Kotlin for UI display.
type AndroidCheckResult struct {
	OK                   bool   `json:"ok"`
	Error                string `json:"error,omitempty"`
	FeedURL              string `json:"feed_url,omitempty"`
	ABI                  string `json:"abi,omitempty"`
	CurrentVersion       string `json:"current_version,omitempty"`
	LatestVersion        string `json:"latest_version,omitempty"`
	CDNVersion           string `json:"cdn_version,omitempty"`
	BuildCommit          string `json:"build_commit,omitempty"`
	ReleasedAt           string `json:"released_at,omitempty"`
	Notes                string `json:"notes,omitempty"`
	HasUpdate            bool   `json:"has_update"`
	NeedsSoUpdate        bool   `json:"needs_so_update"`
	SoAvailableInFeed    bool   `json:"so_available_in_feed"`
	SoDownloadBytes      int64  `json:"so_download_bytes,omitempty"`
	SoBlockedReason      string `json:"so_blocked_reason,omitempty"`
	PendingFiles         int    `json:"pending_files"`
	SkippedFiles         int    `json:"skipped_files"`
	TotalDownloadBytes   int64  `json:"total_download_bytes"`
	TotalRawBytes        int64  `json:"total_raw_bytes"`
	ShellUpgradeRequired bool   `json:"shell_upgrade_required"`
	ShellNotice          string `json:"shell_notice,omitempty"`
}

// AndroidStageResult is returned after downloading & verifying all update artifacts into staging.
type AndroidStageResult struct {
	OK                   bool   `json:"ok"`
	Error                string `json:"error,omitempty"`
	Version              string `json:"version,omitempty"`
	CDNVersion           string `json:"cdn_version,omitempty"`
	BuildCommit          string `json:"build_commit,omitempty"`
	ABI                  string `json:"abi,omitempty"`
	HasUpdate            bool   `json:"has_update"`
	StagedFiles          int    `json:"staged_files"`
	StagedSo             bool   `json:"staged_so"`
	StagingDir           string `json:"staging_dir,omitempty"`
	ShellUpgradeRequired bool   `json:"shell_upgrade_required"`
	ShellNotice          string `json:"shell_notice,omitempty"`
}

// AndroidCommitRequest is passed from Kotlin AFTER ServerService has gracefully stopped Go server.
type AndroidCommitRequest struct {
	ServerRoot       string `json:"server_root"`
	ApkBundleVersion string `json:"apk_bundle_version,omitempty"`
	ApkLastUpdateMs  int64  `json:"apk_last_update_ms,omitempty"`
}

// AndroidCommitResult summarizes the atomic commit outcome.
type AndroidCommitResult struct {
	OK                  bool   `json:"ok"`
	Error               string `json:"error,omitempty"`
	Version             string `json:"version,omitempty"`
	CDNVersion          string `json:"cdn_version,omitempty"`
	BuildCommit         string `json:"build_commit,omitempty"`
	AppliedFiles        int    `json:"applied_files"`
	SoUpdated           bool   `json:"so_updated"`
	NeedsProcessRestart bool   `json:"needs_process_restart"`
	ActiveSoPath        string `json:"active_so_path,omitempty"`
	ActiveSoSHA256      string `json:"active_so_sha256,omitempty"`
}

// ReadAndroidUpdateState loads <serverRoot>/online_update_state.json if present.
// Missing or unreadable state files return a zero value without error.
func ReadAndroidUpdateState(serverRoot string) (*AndroidUpdateState, error) {
	p := filepath.Join(filepath.Clean(serverRoot), AndroidUpdateStateFile)
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return &AndroidUpdateState{SchemaVersion: SchemaVersion}, nil
		}
		return nil, err
	}
	var st AndroidUpdateState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("parse %s: %w", AndroidUpdateStateFile, err)
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = SchemaVersion
	}
	return &st, nil
}

// WriteAndroidUpdateState atomically persists <serverRoot>/online_update_state.json.
func WriteAndroidUpdateState(serverRoot string, st *AndroidUpdateState) error {
	if strings.TrimSpace(serverRoot) == "" {
		return errors.New("empty serverRoot")
	}
	if st == nil {
		return errors.New("nil AndroidUpdateState")
	}
	if st.SchemaVersion == 0 {
		st.SchemaVersion = SchemaVersion
	}
	root := filepath.Clean(serverRoot)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	dst := filepath.Join(root, AndroidUpdateStateFile)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// ValidateAndroidSharedLibELF verifies that path is a valid ET_DYN ELF shared object matching
// the requested Android ABI and exporting all RequiredAndroidJNISymbols.
func ValidateAndroidSharedLibELF(soPath, abi string) error {
	var wantClass elf.Class
	var wantMachine elf.Machine
	switch abi {
	case "arm64-v8a":
		wantClass = elf.ELFCLASS64
		wantMachine = elf.EM_AARCH64
	case "armeabi-v7a":
		wantClass = elf.ELFCLASS32
		wantMachine = elf.EM_ARM
	default:
		return fmt.Errorf("不支持的 Android ABI: %q", abi)
	}

	f, err := elf.Open(soPath)
	if err != nil {
		return fmt.Errorf("无效的 ELF 动态库: %w", err)
	}
	defer f.Close()

	if f.Data != elf.ELFDATA2LSB {
		return fmt.Errorf("ELF 字节序异常: %v", f.Data)
	}
	if f.Class != wantClass {
		return fmt.Errorf("ELF 位宽不匹配(%s): got %v want %v", abi, f.Class, wantClass)
	}
	if f.Type != elf.ET_DYN {
		return fmt.Errorf("ELF 类型必须为 ET_DYN 共享库: got %v", f.Type)
	}
	if f.Machine != wantMachine {
		return fmt.Errorf("ELF 架构不匹配(%s): got %v want %v", abi, f.Machine, wantMachine)
	}

	syms, err := f.DynamicSymbols()
	if err != nil {
		return fmt.Errorf("读取 ELF 动态符号表失败: %w", err)
	}
	exported := make(map[string]struct{}, len(syms))
	for _, s := range syms {
		if s.Name != "" && s.Section != elf.SHN_UNDEF {
			exported[s.Name] = struct{}{}
		}
	}
	var missing []string
	for _, req := range RequiredAndroidJNISymbols {
		if _, ok := exported[req]; !ok {
			missing = append(missing, req)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("新版 libagfserver.so 缺少必需 JNI 导出符号: %s", strings.Join(missing, ", "))
	}
	return nil
}

// BuildAndroidPlan computes the exact incremental update plan for an Android server / AIO APK.
func BuildAndroidPlan(manifest *UpdateManifest, opts AndroidPlanOptions) (*AndroidPlan, error) {
	if err := ValidateManifest(manifest); err != nil {
		return nil, err
	}
	serverRoot := filepath.Clean(strings.TrimSpace(opts.ServerRoot))
	if serverRoot == "" || serverRoot == "." {
		return nil, errors.New("empty Android serverRoot")
	}
	if opts.ABI != "arm64-v8a" && opts.ABI != "armeabi-v7a" {
		return nil, fmt.Errorf("不支持的 Android ABI: %q", opts.ABI)
	}
	shellVer := opts.ShellVersion
	if shellVer <= 0 {
		shellVer = AndroidShellVersion
	}

	state, _ := ReadAndroidUpdateState(serverRoot)
	if state == nil {
		state = &AndroidUpdateState{SchemaVersion: SchemaVersion}
	}

	curSo := strings.TrimSpace(opts.CurrentSoPath)
	if curSo == "" && state.ActiveSoPath != "" {
		if fi, err := os.Stat(state.ActiveSoPath); err == nil && !fi.IsDir() {
			curSo = state.ActiveSoPath
		}
	}
	if curSo == "" {
		curSo = strings.TrimSpace(opts.BuiltinSoPath)
	}

	cdnStubRoot := filepath.Join(serverRoot, AndroidCDNStubDirName)
	plan := &AndroidPlan{
		Manifest:      manifest,
		ServerRoot:    serverRoot,
		CDNStubRoot:   cdnStubRoot,
		ABI:           opts.ABI,
		CurrentSoPath: curSo,
		PendingFiles:  make([]PlannedFile, 0),
	}

	if manifest.MinAndroidShellVersion > shellVer {
		plan.ShellUpgradeRequired = true
		plan.ShellNotice = strings.TrimSpace(manifest.AndroidShellNotice)
		if plan.ShellNotice == "" {
			plan.ShellNotice = fmt.Sprintf(
				"新版本 %s 需要更新安卓客户端壳（要求壳版本 v%d，当前 v%d），请下载最新一体包/安卓服务端 APK 覆盖安装（同签名覆盖不丢存档）。",
				manifest.Version,
				manifest.MinAndroidShellVersion,
				shellVer,
			)
		}
	}

	if lib, ok := manifest.AndroidLibs[opts.ABI]; ok {
		plan.SoAvailableInFeed = true
		libCopy := lib
		var curHash string
		if curSo != "" {
			curHash, _, _ = HashFileSHA256(curSo)
		}
		if curHash == "" || !strings.EqualFold(curHash, libCopy.RawSHA256) {
			if !opts.IgnoreFailedSoGuard &&
				state.FailedSoSHA256 != "" &&
				strings.EqualFold(state.FailedSoSHA256, libCopy.RawSHA256) {
				reason := strings.TrimSpace(state.LastFallbackReason)
				if reason == "" {
					reason = "该内核版本此前在本机加载失败并已自动回退"
				}
				plan.SoBlockedReason = fmt.Sprintf("当前机型已跳过上次加载失败的内核（%s）；将仅更新配表与热更资源，或请覆盖安装新版 APK。", reason)
			} else {
				plan.NeedsSoUpdate = true
				plan.SoArtifact = &libCopy
				plan.DownloadBytes += libCopy.BlobSize
				plan.RawBytes += libCopy.RawSize
			}
		}
	}

	for _, f := range manifest.Files {
		targetPath, err := ResolveTargetPathWithCDN(serverRoot, cdnStubRoot, f.Path)
		if err != nil {
			return nil, err
		}
		curHash, _, err := HashFileSHA256(targetPath)
		if err == nil && strings.EqualFold(curHash, f.RawSHA256) {
			plan.SkippedFiles++
			continue
		}
		plan.PendingFiles = append(plan.PendingFiles, PlannedFile{
			Artifact:   f,
			TargetPath: targetPath,
			LocalExist: err == nil,
		})
		plan.DownloadBytes += f.BlobSize
		plan.RawBytes += f.RawSize
	}

	return plan, nil
}

// NewDefaultAndroidClient builds a pinned Ed25519 update Client for Android using optional feedURL override.
func NewDefaultAndroidClient(feedURL string) (*Client, error) {
	u, _ := ResolveEffectiveFeedURL(feedURL)
	if strings.TrimSpace(u) == "" {
		return nil, errors.New("未配置更新源地址")
	}
	pub := DefaultUpdatePublicKey()
	if len(pub) != ed25519.PublicKeySize {
		return nil, errors.New("未配置有效的 Ed25519 更新验签公钥")
	}
	return &Client{
		BaseURL:       u,
		PublicKey:     pub,
		ExpectedKeyID: DefaultUpdateKeyID,
	}, nil
}

// CheckAndroidUpdate fetches the signed manifest and computes an incremental update summary.
func CheckAndroidUpdate(ctx context.Context, client *Client, req AndroidCheckRequest) (*AndroidCheckResult, error) {
	if client == nil {
		var err error
		client, err = NewDefaultAndroidClient(req.FeedURL)
		if err != nil {
			return &AndroidCheckResult{OK: false, Error: err.Error()}, err
		}
	}
	if req.TimeoutSec > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.TimeoutSec)*time.Second)
		defer cancel()
	}

	manifest, err := client.FetchManifest(ctx)
	if err != nil {
		return &AndroidCheckResult{
			OK:             false,
			Error:          err.Error(),
			FeedURL:        client.BaseURL,
			ABI:            req.ABI,
			CurrentVersion: req.CurrentVersion,
		}, err
	}

	plan, err := BuildAndroidPlan(manifest, AndroidPlanOptions{
		ServerRoot:          req.ServerRoot,
		ABI:                 req.ABI,
		CurrentSoPath:       req.CurrentSoPath,
		BuiltinSoPath:       req.BuiltinSoPath,
		ShellVersion:        req.ShellVersion,
		IgnoreFailedSoGuard: req.IgnoreFailedSoGuard,
	})
	if err != nil {
		return &AndroidCheckResult{
			OK:             false,
			Error:          err.Error(),
			FeedURL:        client.BaseURL,
			ABI:            req.ABI,
			CurrentVersion: req.CurrentVersion,
		}, err
	}

	res := &AndroidCheckResult{
		OK:                   true,
		FeedURL:              client.BaseURL,
		ABI:                  plan.ABI,
		CurrentVersion:       req.CurrentVersion,
		LatestVersion:        manifest.Version,
		CDNVersion:           manifest.CDNVersion,
		BuildCommit:          manifest.BuildCommit,
		ReleasedAt:           manifest.ReleasedAt,
		Notes:                manifest.Notes,
		HasUpdate:            plan.NeedsUpdate(),
		NeedsSoUpdate:        plan.NeedsSoUpdate,
		SoAvailableInFeed:    plan.SoAvailableInFeed,
		SoBlockedReason:      plan.SoBlockedReason,
		PendingFiles:         len(plan.PendingFiles),
		SkippedFiles:         plan.SkippedFiles,
		TotalDownloadBytes:   plan.DownloadBytes,
		TotalRawBytes:        plan.RawBytes,
		ShellUpgradeRequired: plan.ShellUpgradeRequired,
		ShellNotice:          plan.ShellNotice,
	}
	if plan.SoArtifact != nil {
		res.SoDownloadBytes = plan.SoArtifact.BlobSize
	}
	return res, nil
}

// StageAndroidUpdate downloads and verifies all pending assets + optional libagfserver.so
// into <serverRoot>/.agfnew_update_staging/<version>/ without touching any live runtime file.
func StageAndroidUpdate(
	ctx context.Context,
	client *Client,
	req AndroidCheckRequest,
	onProgress func(Progress),
) (*AndroidStageResult, error) {
	if client == nil {
		var err error
		client, err = NewDefaultAndroidClient(req.FeedURL)
		if err != nil {
			return &AndroidStageResult{OK: false, Error: err.Error()}, err
		}
	}
	baseURL, err := client.normalizedBaseURL()
	if err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}

	manifest, err := client.FetchManifest(ctx)
	if err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}
	plan, err := BuildAndroidPlan(manifest, AndroidPlanOptions{
		ServerRoot:          req.ServerRoot,
		ABI:                 req.ABI,
		CurrentSoPath:       req.CurrentSoPath,
		BuiltinSoPath:       req.BuiltinSoPath,
		ShellVersion:        req.ShellVersion,
		IgnoreFailedSoGuard: req.IgnoreFailedSoGuard,
	})
	if err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}

	if plan.ShellUpgradeRequired {
		err := errors.New(plan.ShellNotice)
		return &AndroidStageResult{
			OK:                   false,
			Error:                err.Error(),
			Version:              manifest.Version,
			CDNVersion:           manifest.CDNVersion,
			BuildCommit:          manifest.BuildCommit,
			ABI:                  plan.ABI,
			ShellUpgradeRequired: true,
			ShellNotice:          plan.ShellNotice,
		}, err
	}

	if !plan.NeedsUpdate() {
		return &AndroidStageResult{
			OK:          true,
			Version:     manifest.Version,
			CDNVersion:  manifest.CDNVersion,
			BuildCommit: manifest.BuildCommit,
			ABI:         plan.ABI,
			HasUpdate:   false,
		}, nil
	}

	stagingRoot := filepath.Join(plan.ServerRoot, AndroidStagingDirName)
	stagingDir := filepath.Join(stagingRoot, sanitizePathToken(manifest.Version))
	blobsTmpDir := filepath.Join(stagingDir, "_blobs")
	filesTmpDir := filepath.Join(stagingDir, "_files")
	if err := os.MkdirAll(blobsTmpDir, 0o755); err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}
	if err := os.MkdirAll(filesTmpDir, 0o755); err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}

	stagedPlan := &AndroidStagedPlan{
		SchemaVersion: SchemaVersion,
		Version:       manifest.Version,
		CDNVersion:    manifest.CDNVersion,
		BuildCommit:   manifest.BuildCommit,
		ReleasedAt:    manifest.ReleasedAt,
		Notes:         manifest.Notes,
		ABI:           plan.ABI,
		StagingDir:    stagingDir,
		StagedFiles:   make([]StagedFile, 0, len(plan.PendingFiles)),
	}

	totalFiles := plan.TotalPendingItems()
	totalBytes := plan.DownloadBytes
	var doneFiles int
	var doneBytes int64
	startedAt := time.Now()

	emit := func(phase, current string, extraBytes int64) {
		if onProgress == nil {
			return
		}
		curDone := doneBytes + extraBytes
		if curDone > totalBytes && totalBytes > 0 {
			curDone = totalBytes
		}
		elapsed := time.Since(startedAt).Seconds()
		speed := 0.0
		if elapsed > 0.05 {
			speed = float64(curDone) / elapsed
		}
		onProgress(Progress{
			Phase:       phase,
			DoneFiles:   doneFiles,
			TotalFiles:  totalFiles,
			DoneBytes:   curDone,
			TotalBytes:  totalBytes,
			CurrentFile: current,
			SpeedBps:    speed,
		})
	}

	emit("downloading", "准备下载增量更新", 0)

	for _, pf := range plan.PendingFiles {
		if err := ctx.Err(); err != nil {
			return &AndroidStageResult{OK: false, Error: "已取消更新"}, err
		}
		destTmp := filepath.Join(filesTmpDir, filepath.FromSlash(pf.Artifact.Path))
		if err := os.MkdirAll(filepath.Dir(destTmp), 0o755); err != nil {
			return &AndroidStageResult{OK: false, Error: fmt.Sprintf("创建暂存目录失败: %v", err)}, err
		}
		if err := client.downloadAndVerifyArtifact(
			ctx,
			baseURL,
			blobsTmpDir,
			destTmp,
			pf.Artifact.Path,
			pf.Artifact.RawSHA256,
			pf.Artifact.RawSize,
			pf.Artifact.BlobSHA256,
			pf.Artifact.BlobSize,
			pf.Artifact.Encoding,
			func(fileDone int64) {
				emit("downloading", pf.Artifact.Path, fileDone)
			},
		); err != nil {
			return &AndroidStageResult{OK: false, Error: err.Error()}, err
		}
		doneBytes += pf.Artifact.BlobSize
		doneFiles++
		emit("downloading", pf.Artifact.Path, 0)

		stagedPlan.StagedFiles = append(stagedPlan.StagedFiles, StagedFile{
			RelPath:    pf.Artifact.Path,
			StagedPath: destTmp,
			TargetPath: pf.TargetPath,
			RawSHA256:  pf.Artifact.RawSHA256,
			RawSize:    pf.Artifact.RawSize,
		})
	}

	if plan.NeedsSoUpdate && plan.SoArtifact != nil {
		if err := ctx.Err(); err != nil {
			return &AndroidStageResult{OK: false, Error: "已取消更新"}, err
		}
		soLabel := "lib/" + plan.ABI + "/libagfserver.so"
		stagedSo := filepath.Join(stagingDir, "libagfserver_"+plan.ABI+".so")
		if err := client.downloadAndVerifyArtifact(
			ctx,
			baseURL,
			blobsTmpDir,
			stagedSo,
			soLabel,
			plan.SoArtifact.RawSHA256,
			plan.SoArtifact.RawSize,
			plan.SoArtifact.BlobSHA256,
			plan.SoArtifact.BlobSize,
			plan.SoArtifact.Encoding,
			func(fileDone int64) {
				emit("downloading", soLabel, fileDone)
			},
		); err != nil {
			return &AndroidStageResult{OK: false, Error: err.Error()}, err
		}
		doneBytes += plan.SoArtifact.BlobSize
		doneFiles++
		emit("verifying", "校验新版 Android JNI 内核 ELF 与符号...", 0)

		if err := ValidateAndroidSharedLibELF(stagedSo, plan.ABI); err != nil {
			_ = os.Remove(stagedSo)
			return &AndroidStageResult{OK: false, Error: err.Error()}, err
		}
		soCopy := *plan.SoArtifact
		stagedPlan.StagedSoPath = stagedSo
		stagedPlan.SoArtifact = &soCopy
	}

	planPath := filepath.Join(stagingRoot, AndroidStagedPlanFile)
	planRaw, err := json.MarshalIndent(stagedPlan, "", "  ")
	if err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}
	planTmp := planPath + ".tmp"
	if err := os.WriteFile(planTmp, append(planRaw, '\n'), 0o644); err != nil {
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}
	if err := os.Rename(planTmp, planPath); err != nil {
		_ = os.Remove(planTmp)
		return &AndroidStageResult{OK: false, Error: err.Error()}, err
	}

	emit("verifying", "全部增量文件与签名校验完成", 0)
	return &AndroidStageResult{
		OK:          true,
		Version:     manifest.Version,
		CDNVersion:  manifest.CDNVersion,
		BuildCommit: manifest.BuildCommit,
		ABI:         plan.ABI,
		HasUpdate:   true,
		StagedFiles: len(stagedPlan.StagedFiles),
		StagedSo:    stagedPlan.StagedSoPath != "",
		StagingDir:  stagingDir,
	}, nil
}

// CommitStagedAndroidUpdate atomically installs staged asset files and optional libagfserver.so,
// marks the installed .so read-only (0444), updates online_update_state.json, and cleans staging.
// Caller MUST stop the in-process Go game server (flushing SQLite) before calling this function.
func CommitStagedAndroidUpdate(req AndroidCommitRequest) (*AndroidCommitResult, error) {
	serverRoot := filepath.Clean(strings.TrimSpace(req.ServerRoot))
	if serverRoot == "" || serverRoot == "." {
		err := errors.New("empty server_root")
		return &AndroidCommitResult{OK: false, Error: err.Error()}, err
	}

	stagingRoot := filepath.Join(serverRoot, AndroidStagingDirName)
	planPath := filepath.Join(stagingRoot, AndroidStagedPlanFile)
	rawPlan, err := os.ReadFile(planPath)
	if err != nil {
		return &AndroidCommitResult{OK: false, Error: fmt.Sprintf("未找到已暂存的更新计划: %v", err)}, err
	}
	var sp AndroidStagedPlan
	if err := json.Unmarshal(rawPlan, &sp); err != nil {
		return &AndroidCommitResult{OK: false, Error: fmt.Sprintf("解析暂存更新计划失败: %v", err)}, err
	}
	if sp.ABI != "arm64-v8a" && sp.ABI != "armeabi-v7a" {
		err := fmt.Errorf("暂存计划 ABI 非法: %q", sp.ABI)
		return &AndroidCommitResult{OK: false, Error: err.Error()}, err
	}

	// Re-bind all target paths strictly inside serverRoot/cdn_stub (defense in depth against tampered staging file).
	cdnStubRoot := filepath.Join(serverRoot, AndroidCDNStubDirName)
	validatedFiles := make([]StagedFile, 0, len(sp.StagedFiles))
	for _, sf := range sp.StagedFiles {
		targetPath, err := ResolveTargetPathWithCDN(serverRoot, cdnStubRoot, sf.RelPath)
		if err != nil {
			return &AndroidCommitResult{OK: false, Error: err.Error()}, err
		}
		sf.TargetPath = targetPath
		validatedFiles = append(validatedFiles, sf)
	}

	// 1. Atomically apply all asset files (config, icons.zip, cdn_stub/*) with full rollback on error.
	appliedFiles := 0
	if len(validatedFiles) > 0 {
		n, err := ApplyStagedAssets(&StagedUpdate{StagedFiles: validatedFiles})
		if err != nil {
			return &AndroidCommitResult{OK: false, Error: err.Error()}, err
		}
		appliedFiles = n
	}

	// 2. Load previous state so we preserve existing fields if this was a data-only update.
	state, err := ReadAndroidUpdateState(serverRoot)
	if err != nil || state == nil {
		state = &AndroidUpdateState{SchemaVersion: SchemaVersion}
	}
	prevActiveSo := state.ActiveSoPath

	// 3. Install new libagfserver.so (if staged) into <serverRoot>/native_updates/<abi>/libagfserver_<sha12>.so
	soUpdated := false
	var installedSoPath, installedSoSHA string
	if sp.StagedSoPath != "" && sp.SoArtifact != nil {
		gotSHA, gotSize, err := HashFileSHA256(sp.StagedSoPath)
		if err != nil || gotSize != sp.SoArtifact.RawSize || !strings.EqualFold(gotSHA, sp.SoArtifact.RawSHA256) {
			err := fmt.Errorf("应用前复核新版 libagfserver.so 失败")
			return &AndroidCommitResult{OK: false, Error: err.Error()}, err
		}
		if err := ValidateAndroidSharedLibELF(sp.StagedSoPath, sp.ABI); err != nil {
			return &AndroidCommitResult{OK: false, Error: err.Error()}, err
		}

		abiDir := filepath.Join(serverRoot, AndroidNativeUpdatesDir, sp.ABI)
		if err := os.MkdirAll(abiDir, 0o755); err != nil {
			return &AndroidCommitResult{OK: false, Error: err.Error()}, err
		}
		shortSHA := strings.ToLower(sp.SoArtifact.RawSHA256[:12])
		dstSo := filepath.Join(abiDir, fmt.Sprintf("libagfserver_%s.so", shortSHA))
		tmpSo := dstSo + ".tmp"
		removeFileEvenIfReadOnly(tmpSo)

		if err := copyFileAtomic(sp.StagedSoPath, tmpSo); err != nil {
			removeFileEvenIfReadOnly(tmpSo)
			return &AndroidCommitResult{OK: false, Error: fmt.Sprintf("复制新版内核失败: %v", err)}, err
		}
		// Android 14+ Safer DCL compliance: mark shared object read-only BEFORE making it visible.
		if err := os.Chmod(tmpSo, 0o444); err != nil {
			removeFileEvenIfReadOnly(tmpSo)
			return &AndroidCommitResult{OK: false, Error: fmt.Sprintf("设置新版内核只读权限失败: %v", err)}, err
		}
		if _, err := os.Stat(dstSo); err == nil {
			removeFileEvenIfReadOnly(dstSo)
		}
		if err := os.Rename(tmpSo, dstSo); err != nil {
			removeFileEvenIfReadOnly(tmpSo)
			return &AndroidCommitResult{OK: false, Error: fmt.Sprintf("切换新版内核文件失败: %v", err)}, err
		}
		// Final on-disk SHA256 verification.
		finalSHA, finalSize, err := HashFileSHA256(dstSo)
		if err != nil || finalSize != sp.SoArtifact.RawSize || !strings.EqualFold(finalSHA, sp.SoArtifact.RawSHA256) {
			removeFileEvenIfReadOnly(dstSo)
			err := errors.New("落盘后内核 SHA256 校验异常")
			return &AndroidCommitResult{OK: false, Error: err.Error()}, err
		}

		soUpdated = true
		installedSoPath = dstSo
		installedSoSHA = strings.ToLower(sp.SoArtifact.RawSHA256)

		state.ActiveSoPath = dstSo
		state.ActiveSoSHA256 = installedSoSHA
		state.ActiveSoSize = sp.SoArtifact.RawSize
		state.ActiveSoVersion = sp.Version
		state.PendingVerify = true
		state.DlopenAttempts = 0
		state.StartAttempts = 0
		state.LastFallbackReason = ""
		state.FailedSoSHA256 = ""

		// Prune older obsolete .so files in abiDir (keep new active .so and immediate previous active .so).
		pruneObsoleteNativeLibs(abiDir, dstSo, prevActiveSo)
	}

	state.SchemaVersion = SchemaVersion
	state.InstalledVersion = sp.Version
	state.CDNVersion = sp.CDNVersion
	state.BuildCommit = sp.BuildCommit
	state.UpdatedAt = time.Now().Format(time.RFC3339)
	state.ABI = sp.ABI
	if strings.TrimSpace(req.ApkBundleVersion) != "" {
		state.ApkBundleVersion = strings.TrimSpace(req.ApkBundleVersion)
	}
	if req.ApkLastUpdateMs > 0 {
		state.ApkLastUpdateMs = req.ApkLastUpdateMs
	}

	if err := WriteAndroidUpdateState(serverRoot, state); err != nil {
		return &AndroidCommitResult{OK: false, Error: fmt.Sprintf("写入更新状态文件失败: %v", err)}, err
	}

	// Clean up finished staging directory to reclaim phone storage.
	_ = os.RemoveAll(stagingRoot)

	return &AndroidCommitResult{
		OK:                  true,
		Version:             sp.Version,
		CDNVersion:          sp.CDNVersion,
		BuildCommit:         sp.BuildCommit,
		AppliedFiles:        appliedFiles,
		SoUpdated:           soUpdated,
		NeedsProcessRestart: soUpdated,
		ActiveSoPath:        installedSoPath,
		ActiveSoSHA256:      installedSoSHA,
	}, nil
}

func sanitizePathToken(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "staging"
	}
	return out
}

func removeFileEvenIfReadOnly(p string) {
	if p == "" {
		return
	}
	_ = os.Chmod(p, 0o644)
	_ = os.Remove(p)
}

func pruneObsoleteNativeLibs(abiDir, keepA, keepB string) {
	entries, err := os.ReadDir(abiDir)
	if err != nil {
		return
	}
	cleanA := filepath.Clean(keepA)
	cleanB := ""
	if strings.TrimSpace(keepB) != "" {
		cleanB = filepath.Clean(keepB)
	}
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		full := filepath.Clean(filepath.Join(abiDir, e.Name()))
		if full == cleanA || (cleanB != "" && full == cleanB) {
			continue
		}
		if strings.HasPrefix(e.Name(), "libagfserver_") && strings.HasSuffix(e.Name(), ".so") {
			removeFileEvenIfReadOnly(full)
		}
	}
}
