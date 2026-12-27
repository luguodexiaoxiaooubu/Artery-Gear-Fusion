package updatepkg

import (
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	defaultManifestTimeout = 6 * time.Second
	defaultBlobRetryLimit  = 6
)

// Client downloads, verifies, stages, and applies signed incremental updates.
type Client struct {
	BaseURL       string
	PublicKey     ed25519.PublicKey
	ExpectedKeyID string
	HTTPClient    *http.Client
}

// PlannedFile is one asset file whose local content differs from or is missing compared to manifest.
type PlannedFile struct {
	Artifact   FileArtifact
	TargetPath string
	LocalExist bool
}

// Plan summarizes the exact incremental work required to reach Manifest.
type Plan struct {
	Manifest       *UpdateManifest
	WorkDir        string
	CurrentExePath string
	NeedsExeUpdate bool
	PendingFiles   []PlannedFile
	SkippedFiles   int
	DownloadBytes  int64
	RawBytes       int64
}

// NeedsUpdate reports whether either the desktop exe or at least one asset file needs updating.
func (p *Plan) NeedsUpdate() bool {
	if p == nil {
		return false
	}
	return p.NeedsExeUpdate || len(p.PendingFiles) > 0
}

// TotalPendingItems returns the count of blobs to download (assets + optional exe).
func (p *Plan) TotalPendingItems() int {
	if p == nil {
		return 0
	}
	n := len(p.PendingFiles)
	if p.NeedsExeUpdate {
		n++
	}
	return n
}

// Progress reports live download & verification state.
type Progress struct {
	Phase       string  `json:"phase"` // "downloading", "verifying", "applying"
	DoneFiles   int     `json:"doneFiles"`
	TotalFiles  int     `json:"totalFiles"`
	DoneBytes   int64   `json:"doneBytes"`
	TotalBytes  int64   `json:"totalBytes"`
	CurrentFile string  `json:"currentFile"`
	SpeedBps    float64 `json:"speedBps"`
}

// StagedFile binds a fully verified temporary file to its final destination path.
type StagedFile struct {
	RelPath    string
	StagedPath string
	TargetPath string
	RawSHA256  string
	RawSize    int64
}

// StagedUpdate holds all verified staged files ready for atomic application.
type StagedUpdate struct {
	Plan          *Plan
	StagingDir    string
	StagedExePath string
	StagedFiles   []StagedFile
}

// ApplyResult summarizes an applied asset update.
type ApplyResult struct {
	AppliedFiles int
	ExeReplaced  bool
	ExeBackup    string
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{
		Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			MaxIdleConns:          8,
			IdleConnTimeout:       60 * time.Second,
			ResponseHeaderTimeout: 20 * time.Second,
		},
	}
}

func (c *Client) normalizedBaseURL() (string, error) {
	u := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if u == "" {
		return "", errors.New("更新源地址为空")
	}
	if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
		return "", fmt.Errorf("更新源地址必须以 http:// 或 https:// 开头: %q", u)
	}
	return u, nil
}

// FetchManifest fetches the signed update manifest and verifies its Ed25519 signature.
// Dual-track resolution: when BaseURL does not already end with "/v2", it tries
// <BaseURL>/v2/latest.json first (supports Resources/* hotfix bundles) and falls back
// to <BaseURL>/latest.json ONLY on HTTP 404 (legacy servers/mirrors without v2 track).
// Non-404 errors, network errors, and invalid signatures never silently downgrade.
func (c *Client) FetchManifest(ctx context.Context) (*UpdateManifest, error) {
	baseURL, err := c.normalizedBaseURL()
	if err != nil {
		return nil, err
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultManifestTimeout)
		defer cancel()
	}

	var candidates []string
	if strings.HasSuffix(baseURL, "/v2") {
		candidates = []string{baseURL + "/latest.json"}
	} else {
		candidates = []string{baseURL + "/v2/latest.json", baseURL + "/latest.json"}
	}

	for idx, manifestURL := range candidates {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Cache-Control", "no-cache")
		req.Header.Set("User-Agent", "AGFNEW-Desktop-Updater/1")

		resp, err := c.httpClient().Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode == http.StatusNotFound && idx == 0 && len(candidates) > 1 {
			_ = resp.Body.Close()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			return nil, fmt.Errorf("获取更新清单失败：HTTP %d", resp.StatusCode)
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, MaxManifestEnvelopeBytes+1))
		_ = resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("读取更新清单失败: %w", err)
		}
		if len(body) > MaxManifestEnvelopeBytes {
			return nil, errors.New("更新清单超过安全大小上限")
		}
		return VerifyEnvelope(body, c.PublicKey, c.ExpectedKeyID)
	}
	return nil, errors.New("获取更新清单失败：HTTP 404")
}

// BuildPlan inspects local files and returns the exact incremental download plan.
func BuildPlan(manifest *UpdateManifest, workDir, currentExePath string) (*Plan, error) {
	if err := ValidateManifest(manifest); err != nil {
		return nil, err
	}
	plan := &Plan{
		Manifest:       manifest,
		WorkDir:        workDir,
		CurrentExePath: currentExePath,
		PendingFiles:   make([]PlannedFile, 0),
	}

	if manifest.DesktopExe != nil && strings.TrimSpace(currentExePath) != "" {
		curHash, _, err := HashFileSHA256(currentExePath)
		if err != nil || !strings.EqualFold(curHash, manifest.DesktopExe.RawSHA256) {
			plan.NeedsExeUpdate = true
			plan.DownloadBytes += manifest.DesktopExe.BlobSize
			plan.RawBytes += manifest.DesktopExe.RawSize
		}
	}

	for _, f := range manifest.Files {
		targetPath, err := ResolveTargetPath(workDir, f.Path)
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

// StagePlan downloads and verifies all pending blobs into stagingDir BEFORE touching live files.
func (c *Client) StagePlan(ctx context.Context, plan *Plan, stagingDir string, onProgress func(Progress)) (*StagedUpdate, error) {
	if plan == nil || plan.Manifest == nil {
		return nil, errors.New("nil update plan")
	}
	baseURL, err := c.normalizedBaseURL()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建暂存目录失败: %w", err)
	}
	blobsTmpDir := filepath.Join(stagingDir, "_blobs")
	filesTmpDir := filepath.Join(stagingDir, "_files")
	if err := os.MkdirAll(blobsTmpDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filesTmpDir, 0o755); err != nil {
		return nil, err
	}

	staged := &StagedUpdate{
		Plan:        plan,
		StagingDir:  stagingDir,
		StagedFiles: make([]StagedFile, 0, len(plan.PendingFiles)),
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

	// Stage asset files first
	for idx, pf := range plan.PendingFiles {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		a := pf.Artifact
		outPath := filepath.Join(filesTmpDir, fmt.Sprintf("f_%05d.bin", idx))
		err := c.downloadAndVerifyArtifact(
			ctx,
			baseURL,
			blobsTmpDir,
			outPath,
			a.Path,
			a.RawSHA256,
			a.RawSize,
			a.BlobSHA256,
			a.BlobSize,
			a.Encoding,
			func(delta int64) {
				emit("downloading", a.Path, delta)
			},
		)
		if err != nil {
			return nil, fmt.Errorf("下载更新文件 %s 失败: %w", a.Path, err)
		}
		doneBytes += a.BlobSize
		doneFiles++
		emit("downloading", a.Path, 0)

		staged.StagedFiles = append(staged.StagedFiles, StagedFile{
			RelPath:    a.Path,
			StagedPath: outPath,
			TargetPath: pf.TargetPath,
			RawSHA256:  a.RawSHA256,
			RawSize:    a.RawSize,
		})
	}

	// Stage desktop executable if needed
	if plan.NeedsExeUpdate && plan.Manifest.DesktopExe != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		exe := plan.Manifest.DesktopExe
		label := exe.Filename
		if label == "" {
			label = "AGFNEW控制台.exe"
		}
		outPath := filepath.Join(filesTmpDir, "desktop_new.exe")
		err := c.downloadAndVerifyArtifact(
			ctx,
			baseURL,
			blobsTmpDir,
			outPath,
			label,
			exe.RawSHA256,
			exe.RawSize,
			exe.BlobSHA256,
			exe.BlobSize,
			exe.Encoding,
			func(delta int64) {
				emit("downloading", label, delta)
			},
		)
		if err != nil {
			return nil, fmt.Errorf("下载新版客户端 %s 失败: %w", label, err)
		}
		doneBytes += exe.BlobSize
		doneFiles++
		emit("verifying", label, 0)
		staged.StagedExePath = outPath
	}

	return staged, nil
}

func (c *Client) downloadAndVerifyArtifact(
	ctx context.Context,
	baseURL, blobsTmpDir, destRawPath, label string,
	rawSHA string, rawSize int64,
	blobSHA string, blobSize int64,
	encoding string,
	onFileBytes func(int64),
) error {
	// Fast path: if destRawPath already exists from an earlier interrupted run and matches rawSHA, reuse it.
	if existingHash, existingSize, err := HashFileSHA256(destRawPath); err == nil &&
		existingSize == rawSize && strings.EqualFold(existingHash, rawSHA) {
		if onFileBytes != nil {
			onFileBytes(blobSize)
		}
		return nil
	}

	blobName, err := BlobFilename(blobSHA, encoding)
	if err != nil {
		return err
	}
	blobLocalPath := filepath.Join(blobsTmpDir, blobName+".part")
	blobURL := baseURL + "/blobs/" + blobName

	if err := c.downloadBlobWithResume(ctx, blobURL, blobLocalPath, blobSHA, blobSize, onFileBytes); err != nil {
		return err
	}

	if err := unpackAndVerifyBlob(blobLocalPath, destRawPath, encoding, rawSHA, rawSize); err != nil {
		_ = os.Remove(destRawPath)
		return fmt.Errorf("%s 解压校验失败: %w", label, err)
	}
	// Remove verified intermediate blob to save disk space.
	_ = os.Remove(blobLocalPath)
	return nil
}

func (c *Client) downloadBlobWithResume(
	ctx context.Context,
	blobURL, partPath, expectedBlobSHA string,
	expectedBlobSize int64,
	onFileBytes func(int64),
) error {
	// If partPath already equals expectedBlobSize and SHA256 matches, skip HTTP download.
	if fi, err := os.Stat(partPath); err == nil && fi.Size() == expectedBlobSize {
		if h, _, hErr := HashFileSHA256(partPath); hErr == nil && strings.EqualFold(h, expectedBlobSHA) {
			if onFileBytes != nil {
				onFileBytes(expectedBlobSize)
			}
			return nil
		}
		_ = os.Remove(partPath)
	}

	var lastErr error
	for attempt := 0; attempt <= defaultBlobRetryLimit; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		var startOffset int64
		if fi, err := os.Stat(partPath); err == nil {
			if fi.Size() > 0 && fi.Size() < expectedBlobSize {
				startOffset = fi.Size()
			} else if fi.Size() >= expectedBlobSize {
				_ = os.Remove(partPath)
			}
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, blobURL, nil)
		if err != nil {
			return err
		}
		req.Header.Set("User-Agent", "AGFNEW-Desktop-Updater/1")
		if startOffset > 0 {
			req.Header.Set("Range", fmt.Sprintf("bytes=%d-", startOffset))
		}

		resp, err := c.httpClient().Do(req)
		if err != nil {
			lastErr = err
			if !sleepCtx(ctx, retryBackoff(attempt, "")) {
				return ctx.Err()
			}
			continue
		}

		if resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusTooManyRequests {
			retryAfter := resp.Header.Get("Retry-After")
			_ = resp.Body.Close()
			lastErr = fmt.Errorf("服务器限流/繁忙 (HTTP %d)", resp.StatusCode)
			if !sleepCtx(ctx, retryBackoff(attempt, retryAfter)) {
				return ctx.Err()
			}
			continue
		}

		if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
			_ = resp.Body.Close()
			_ = os.Remove(partPath)
			lastErr = fmt.Errorf("断点续传范围失效 (HTTP 416)")
			continue
		}

		if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
			_ = resp.Body.Close()
			return fmt.Errorf("HTTP %d", resp.StatusCode)
		}

		appendMode := resp.StatusCode == http.StatusPartialContent && startOffset > 0
		flags := os.O_CREATE | os.O_WRONLY
		if appendMode {
			flags |= os.O_APPEND
		} else {
			flags |= os.O_TRUNC
			startOffset = 0
		}

		f, openErr := os.OpenFile(partPath, flags, 0o644)
		if openErr != nil {
			_ = resp.Body.Close()
			return openErr
		}

		remaining := expectedBlobSize - startOffset
		written, copyErr := copyWithProgress(f, io.LimitReader(resp.Body, remaining+1), startOffset, onFileBytes)
		closeErr := f.Close()
		_ = resp.Body.Close()

		if copyErr != nil {
			lastErr = copyErr
			if !sleepCtx(ctx, retryBackoff(attempt, "")) {
				return ctx.Err()
			}
			continue
		}
		if closeErr != nil {
			return closeErr
		}

		totalNow := startOffset + written
		if totalNow > expectedBlobSize {
			_ = os.Remove(partPath)
			return fmt.Errorf("下载内容超过预期大小 (%d > %d)", totalNow, expectedBlobSize)
		}
		if totalNow < expectedBlobSize {
			lastErr = fmt.Errorf("连接中断，已下载 %d / %d 字节", totalNow, expectedBlobSize)
			if !sleepCtx(ctx, retryBackoff(attempt, "")) {
				return ctx.Err()
			}
			continue
		}

		gotSHA, gotSize, hashErr := HashFileSHA256(partPath)
		if hashErr != nil {
			return hashErr
		}
		if gotSize != expectedBlobSize || !strings.EqualFold(gotSHA, expectedBlobSHA) {
			_ = os.Remove(partPath)
			return fmt.Errorf("下载校验失败：期望 SHA256 %s (%d B)，实际 %s (%d B)", expectedBlobSHA, expectedBlobSize, gotSHA, gotSize)
		}
		if onFileBytes != nil {
			onFileBytes(expectedBlobSize)
		}
		return nil
	}
	if lastErr == nil {
		lastErr = errors.New("下载重试次数已耗尽")
	}
	return lastErr
}

func copyWithProgress(dst io.Writer, src io.Reader, baseBytes int64, onFileBytes func(int64)) (int64, error) {
	buf := make([]byte, 32*1024)
	var total int64
	lastEmit := time.Time{}
	for {
		n, rErr := src.Read(buf)
		if n > 0 {
			w, wErr := dst.Write(buf[:n])
			total += int64(w)
			if wErr != nil {
				return total, wErr
			}
			if w != n {
				return total, io.ErrShortWrite
			}
			if onFileBytes != nil && time.Since(lastEmit) >= 120*time.Millisecond {
				lastEmit = time.Now()
				onFileBytes(baseBytes + total)
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				if onFileBytes != nil {
					onFileBytes(baseBytes + total)
				}
				return total, nil
			}
			return total, rErr
		}
	}
}

func unpackAndVerifyBlob(blobPath, destRawPath, encoding, expectedRawSHA string, expectedRawSize int64) error {
	src, err := os.Open(blobPath)
	if err != nil {
		return err
	}
	defer src.Close()

	var reader io.Reader = src
	var gz *gzip.Reader
	if encoding == EncodingGzip {
		gz, err = gzip.NewReader(src)
		if err != nil {
			return fmt.Errorf("打开 gzip 流失败: %w", err)
		}
		defer gz.Close()
		reader = gz
	}

	tmpOut := destRawPath + ".tmp"
	out, err := os.OpenFile(tmpOut, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	h := sha256.New()
	limited := io.LimitReader(reader, expectedRawSize+1)
	written, copyErr := io.Copy(io.MultiWriter(out, h), limited)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(tmpOut)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpOut)
		return closeErr
	}
	if gz != nil {
		if err := gz.Close(); err != nil {
			_ = os.Remove(tmpOut)
			return fmt.Errorf("gzip 尾部校验失败: %w", err)
		}
	}
	if written != expectedRawSize {
		_ = os.Remove(tmpOut)
		return fmt.Errorf("解压后大小不符：期望 %d B，实际 %d B", expectedRawSize, written)
	}
	gotSHA := hex.EncodeToString(h.Sum(nil))
	if !strings.EqualFold(gotSHA, expectedRawSHA) {
		_ = os.Remove(tmpOut)
		return fmt.Errorf("文件 SHA256 不符：期望 %s，实际 %s", expectedRawSHA, gotSHA)
	}
	_ = os.Remove(destRawPath)
	if err := os.Rename(tmpOut, destRawPath); err != nil {
		_ = os.Remove(tmpOut)
		return err
	}
	return nil
}

func retryBackoff(attempt int, retryAfterHeader string) time.Duration {
	if s := strings.TrimSpace(retryAfterHeader); s != "" {
		if secs, err := strconv.Atoi(s); err == nil && secs > 0 && secs <= 30 {
			return time.Duration(secs) * time.Second
		}
	}
	d := time.Duration(attempt+1) * 1200 * time.Millisecond
	if d > 8*time.Second {
		d = 8 * time.Second
	}
	return d
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ApplyStagedAssets atomically installs all staged asset files with rollback on failure.
// Caller MUST stop the in-process game server before calling this function.
func ApplyStagedAssets(staged *StagedUpdate) (int, error) {
	if staged == nil || len(staged.StagedFiles) == 0 {
		return 0, nil
	}

	type appliedRecord struct {
		targetPath string
		backupPath string
		hadOrig    bool
	}
	applied := make([]appliedRecord, 0, len(staged.StagedFiles))

	rollback := func() {
		for i := len(applied) - 1; i >= 0; i-- {
			rec := applied[i]
			_ = os.Remove(rec.targetPath)
			if rec.hadOrig && rec.backupPath != "" {
				_ = os.Rename(rec.backupPath, rec.targetPath)
			}
		}
	}

	for _, sf := range staged.StagedFiles {
		if err := ValidateTargetRelPath(sf.RelPath); err != nil {
			rollback()
			return 0, err
		}
		// Re-verify staged SHA256 immediately prior to swap.
		gotSHA, gotSize, err := HashFileSHA256(sf.StagedPath)
		if err != nil || gotSize != sf.RawSize || !strings.EqualFold(gotSHA, sf.RawSHA256) {
			rollback()
			return 0, fmt.Errorf("应用前复核暂存文件失败 %s", sf.RelPath)
		}
		if err := os.MkdirAll(filepath.Dir(sf.TargetPath), 0o755); err != nil {
			rollback()
			return 0, fmt.Errorf("创建目标目录失败 %s: %w", sf.RelPath, err)
		}

		// Copy/move into same-directory temp file so final rename is atomic on Windows & POSIX.
		sameDirTmp := sf.TargetPath + ".agfnew_upd_tmp"
		if err := copyFileAtomic(sf.StagedPath, sameDirTmp); err != nil {
			rollback()
			return 0, fmt.Errorf("准备替换文件失败 %s: %w", sf.RelPath, err)
		}

		backupPath := sf.TargetPath + ".agfnew_upd_bak"
		_ = os.Remove(backupPath)
		hadOrig := false
		if _, err := os.Stat(sf.TargetPath); err == nil {
			if err := os.Rename(sf.TargetPath, backupPath); err != nil {
				_ = os.Remove(sameDirTmp)
				rollback()
				return 0, fmt.Errorf("备份原文件失败（可能被占用）%s: %w", sf.RelPath, err)
			}
			hadOrig = true
		}

		if err := os.Rename(sameDirTmp, sf.TargetPath); err != nil {
			_ = os.Remove(sameDirTmp)
			if hadOrig {
				_ = os.Rename(backupPath, sf.TargetPath)
			}
			rollback()
			return 0, fmt.Errorf("替换文件失败 %s: %w", sf.RelPath, err)
		}

		applied = append(applied, appliedRecord{
			targetPath: sf.TargetPath,
			backupPath: backupPath,
			hadOrig:    hadOrig,
		})
	}

	// All files swapped cleanly: remove temporary backups.
	for _, rec := range applied {
		if rec.hadOrig && rec.backupPath != "" {
			_ = os.Remove(rec.backupPath)
		}
	}
	return len(applied), nil
}

// ApplyStagedExe replaces a running Windows/POSIX executable safely using rename-to-.old.
// If placing the new executable fails, it rolls back the original executable automatically.
func ApplyStagedExe(stagedExePath, currentExePath, expectedSHA256 string, expectedSize int64) (string, error) {
	if strings.TrimSpace(stagedExePath) == "" || strings.TrimSpace(currentExePath) == "" {
		return "", errors.New("invalid exe paths for self-update")
	}
	gotSHA, gotSize, err := HashFileSHA256(stagedExePath)
	if err != nil || gotSize != expectedSize || !strings.EqualFold(gotSHA, expectedSHA256) {
		return "", fmt.Errorf("新版 exe 复核失败：期望 %s (%d B)", expectedSHA256, expectedSize)
	}

	// Place staged copy in the same directory as currentExePath first so os.Rename is atomic.
	newTmpPath := currentExePath + ".agfnew_new.tmp"
	if err := copyFileAtomic(stagedExePath, newTmpPath); err != nil {
		return "", fmt.Errorf("复制新版 exe 至运行目录失败: %w", err)
	}

	oldPath := currentExePath + ".old"
	_ = os.Remove(oldPath)

	if err := os.Rename(currentExePath, oldPath); err != nil {
		_ = os.Remove(newTmpPath)
		return "", fmt.Errorf("重命名当前运行 exe 失败（可能被杀软锁定）: %w", err)
	}

	if err := os.Rename(newTmpPath, currentExePath); err != nil {
		_ = os.Remove(newTmpPath)
		_ = os.Rename(oldPath, currentExePath)
		return "", fmt.Errorf("落盘新版 exe 失败，已回滚原程序: %w", err)
	}

	// Final on-disk SHA256 verification.
	finalSHA, finalSize, err := HashFileSHA256(currentExePath)
	if err != nil || finalSize != expectedSize || !strings.EqualFold(finalSHA, expectedSHA256) {
		_ = os.Remove(currentExePath)
		_ = os.Rename(oldPath, currentExePath)
		return "", errors.New("落盘后 exe SHA256 校验异常，已回滚原程序")
	}
	return oldPath, nil
}

// CleanupLeftovers removes stale .old executable backups and finished staging directories.
func CleanupLeftovers(currentExePath, workDir string) {
	if strings.TrimSpace(currentExePath) != "" {
		_ = os.Remove(currentExePath + ".old")
		_ = os.Remove(currentExePath + ".agfnew_new.tmp")
	}
	if strings.TrimSpace(workDir) != "" {
		_ = os.RemoveAll(filepath.Join(workDir, ".agfnew_update_staging"))
	}
}

func copyFileAtomic(srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	mode := os.FileMode(0o644)
	if fi, err := src.Stat(); err == nil {
		mode = fi.Mode().Perm()
		if mode == 0 {
			mode = 0o644
		}
	}
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	if err := dst.Sync(); err != nil {
		_ = dst.Close()
		_ = os.Remove(dstPath)
		return err
	}
	return dst.Close()
}
