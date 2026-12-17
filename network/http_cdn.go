package network

// http_cdn.go：CDN / 热更 / 静态资源域（由 http_gateway.go 机械切分而来，纯搬运、零语义变更）。
//
// 承载：cdnVerbose、logCDN200、handleApiGet、handlePathGet、readHotVersion、
// handleHotfixGet、handleLog、handleHot、handleFallback、handleStaticCDN、
// versionedBannerPayload。这些 handler 的路由装配仍留在 NewHTTPGateway。

import (
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"server/config"
)

// cdnVerbose controls per-file CDN success chatter. Default off: a full
// hot-update pulls ~10k files and would drown protocol traffic in the log.
// Set AGF_CDN_VERBOSE=1 to restore per-file 200 lines for debugging.
var cdnVerbose = sync.OnceValue(func() bool {
	v, _ := strconv.ParseBool(os.Getenv("AGF_CDN_VERBOSE"))
	return v
})

func logCDN200(format string, args ...any) {
	if cdnVerbose() {
		log.Printf(format, args...)
	}
}

func resolvePublicHost(r *http.Request) (host string, chatHost string) {
	reqHost := ""
	if r != nil {
		reqHost = r.Host
	}
	host = strings.TrimPrefix(config.PublicHTTPBaseURLForHost(reqHost), "http://")
	chatHost, _ = config.PublicBattleEndpointForHost(reqHost)
	if isLocalProxyTLSRequest(r) {
		host = localTLSProxyHost
	}
	return host, chatHost
}

type apiGetData struct {
	URL      []string `json:"url"`
	APILists []string `json:"ApiLists"`
	Status   int      `json:"status"`
}

type apiGetResponse struct {
	Code     int        `json:"code"`
	Msg      string     `json:"msg"`
	Status   int        `json:"status"`
	URL      []string   `json:"url"`
	APILists []string   `json:"ApiLists"`
	Data     apiGetData `json:"data"`
}

type pathGetResponse struct {
	Status int      `json:"status"`
	Notice string   `json:"notice"`
	URL    []string `json:"url"`
	Chat   string   `json:"chat"`
	Port   int      `json:"port"`
}

type hotfixGetData struct {
	AndroidForceURL   string   `json:"android_forceURl"`
	AndroidVersion    string   `json:"android_version"`
	AndroidHotVersion string   `json:"android_hot_version"`
	AndroidHotURL     []string `json:"android_hot_url"`
}

type hotfixGetResponse struct {
	Code              int           `json:"code"`
	Status            int           `json:"status"`
	AndroidForceURL   string        `json:"android_forceURl"`
	AndroidVersion    string        `json:"android_version"`
	AndroidHotVersion string        `json:"android_hot_version"`
	AndroidHotURL     []string      `json:"android_hot_url"`
	ForceURL          string        `json:"forceURl"`
	ForceVersion      string        `json:"forceVersion"`
	HotVersion        string        `json:"hot_version"`
	HotURL            []string      `json:"hot_url"`
	Data              hotfixGetData `json:"data"`
}

func writeJSONResponse(w http.ResponseWriter, payload any) {
	body, err := json.Marshal(payload)
	if err != nil {
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(body)
}

// handleApiGet responds to HealthyUIMono.SendJumpAPI
func (g *HTTPGateway) handleApiGet(w http.ResponseWriter, r *http.Request) {
	log.Printf("[HTTP] Received /api/get request from %s: query=%s", r.RemoteAddr, r.URL.RawQuery)
	host, _ := resolvePublicHost(r)
	apiURL := "http://" + host

	writeJSONResponse(w, apiGetResponse{
		Code:     0,
		Msg:      "ok",
		Status:   1,
		URL:      []string{apiURL},
		APILists: []string{apiURL},
		Data: apiGetData{
			URL:      []string{apiURL},
			APILists: []string{apiURL},
			Status:   1,
		},
	})
}

// handlePathGet responds to UILoginCtrl.CheckStatus
func (g *HTTPGateway) handlePathGet(w http.ResponseWriter, r *http.Request) {
	log.Printf("[HTTP] Received /path/get request from %s: query=%s", r.RemoteAddr, r.URL.RawQuery)
	host, chatHost := resolvePublicHost(r)
	apiURL := "http://" + host

	writeJSONResponse(w, pathGetResponse{
		Status: 1,
		Notice: "机动战姬社区服务器连接成功",
		URL:    []string{apiURL},
		Chat:   chatHost,
		Port:   int(config.PublicTCPPort()),
	})
}

// hotVersionFallback is the safe advertisement when no valid version has ever
// been read: the startup snapshot is corrupt and the version file is
// missing, empty or non-numeric. A corrupt value is never echoed.
const hotVersionFallback = "106009"

// hotWarnMu/hotWarnKey suppress repeat WARNs: only a change of failure status
// (or a new failure after a success) is logged.
var hotWarnMu sync.Mutex
var hotWarnKey string

func noteHotVersionWarn(key, msg string) {
	hotWarnMu.Lock()
	defer hotWarnMu.Unlock()
	if key == "" {
		hotWarnKey = ""
		return
	}
	if key == hotWarnKey {
		return
	}
	hotWarnKey = key
	log.Printf("[HTTP] WARN hot version %s", msg)
}

// readHotVersionStatus reads the same file as readHotVersion and classifies
// the result: ok value with empty status, or a failure status in
// (unreadable, empty, invalid) for WARN diagnostics.
func readHotVersionStatus(cdnRoot string) (value, status string) {
	data, err := os.ReadFile(filepath.Join(cdnRoot, "files", "ag_game", "version"))
	if err != nil {
		return "", "unreadable"
	}
	v := strings.TrimSpace(string(data))
	if v == "" {
		return "", "empty"
	}
	if !isHotVersionNum(v) {
		return v, "invalid"
	}
	return v, ""
}

// isHotVersionNum accepts only non-empty digit strings so a corrupt version
// file can never be advertised; callers retain their last good value instead.
func isHotVersionNum(v string) bool {
	if v == "" {
		return false
	}
	for i := 0; i < len(v); i++ {
		if v[i] < 48 || v[i] > 57 {
			return false
		}
	}
	return true
}

func (g *HTTPGateway) readOverlayHotVersion() string {
	v, status := g.readOverlayHotVersionStatus()
	if status == "" {
		return v
	}
	log.Printf("[HTTP] hot version unreadable across CDN layers, fallback %s (status=%s)", hotVersionFallback, status)
	return hotVersionFallback
}

func (g *HTTPGateway) readOverlayHotVersionStatus() (value, status string) {
	for _, dir := range g.cdnDirs() {
		v, st := readHotVersionStatus(dir)
		if st == "" || st == "empty" || st == "invalid" {
			return v, st
		}
	}
	if idx, release := g.acquireCDNArchiveIndex(); idx != nil {
		data, ok := idx.readSmallFile("/files/ag_game/version")
		release()
		if ok {
			v := strings.TrimSpace(string(data))
			if v == "" {
				return "", "empty"
			}
			if !isHotVersionNum(v) {
				return v, "invalid"
			}
			return v, ""
		}
	}
	return "", "unreadable"
}

// currentHotVersion returns the version advertised by /hotfix/get.
// t39: derived per request from the same CDN layers that serve static files,
// so the advertisement follows every publish without a restart.
// Unreadable/empty/non-numeric content retains the last good value; the startup
// snapshot is used only after the same numeric validation, else the safe fallback.
func (g *HTTPGateway) currentHotVersion() string {
	v, status := g.readOverlayHotVersionStatus()
	if status == "" {
		noteHotVersionWarn("", "")
		g.hotMu.Lock()
		g.hotLastGood = v
		g.hotMu.Unlock()
		return v
	}
	noteHotVersionWarn(status, hotVersionWarnMsg(g.cdnRoot, status, v))
	g.hotMu.Lock()
	defer g.hotMu.Unlock()
	if isHotVersionNum(g.hotLastGood) {
		return g.hotLastGood
	}
	if isHotVersionNum(g.hotVersion) {
		return g.hotVersion
	}
	return hotVersionFallback
}

func hotVersionWarnMsg(cdnRoot, status, v string) string {
	switch status {
	case "empty":
		return "version file empty, retaining last good"
	case "invalid":
		return fmt.Sprintf("version value %q invalid, retaining last good", v)
	default:
		return "version file unreadable (" + cdnRoot + "), retaining last good"
	}
}

func (g *HTTPGateway) handleHotfixGet(w http.ResponseWriter, r *http.Request) {
	log.Printf("[HTTP] Received /hotfix/get request from %s: query=%s", r.RemoteAddr, r.URL.RawQuery)
	host, _ := resolvePublicHost(r)
	cdnBase := "http://" + host + "/files/ag_game"
	// t39: derive the advertised version per request from the same cdnRoot
	// that serves static files, so /hotfix/get can never lag a publish.
	hotVer := g.currentHotVersion()

	// Note: android_version must remain "0" to indicate NO forced APK upgrade;
	// android_hot_version triggers the resource hot-update download!
	writeJSONResponse(w, hotfixGetResponse{
		Code:              0,
		Status:            1,
		AndroidForceURL:   "",
		AndroidVersion:    "0",
		AndroidHotVersion: hotVer,
		AndroidHotURL:     []string{cdnBase},
		ForceURL:          "",
		ForceVersion:      "0",
		HotVersion:        hotVer,
		HotURL:            []string{cdnBase},
		Data: hotfixGetData{
			AndroidForceURL:   "",
			AndroidVersion:    "0",
			AndroidHotVersion: hotVer,
			AndroidHotURL:     []string{cdnBase},
		},
	})
}

func (g *HTTPGateway) handleLog(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"code":0}`))
}

func (g *HTTPGateway) handleHot(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"code":0,"data":{}}`))
}

func (g *HTTPGateway) handleFallback(w http.ResponseWriter, r *http.Request) {
	log.Printf("[HTTP] Fallback hit: Method=%s Path=%s Query=%s from %s", r.Method, r.URL.Path, r.URL.RawQuery, r.RemoteAddr)
	if r.Method == http.MethodPost {
		if strings.Contains(r.URL.Path, "AppInterface") {
			g.handleAppInterface(w, r)
			return
		}
	}
	// For GET or other, check known routes
	lowerPath := strings.ToLower(r.URL.Path)
	if strings.Contains(lowerPath, "api/get") {
		g.handleApiGet(w, r)
		return
	}
	if lowerPath == "/api/health" {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"code":0,"status":1}`))
		return
	}
	if strings.Contains(lowerPath, "path/get") {
		g.handlePathGet(w, r)
		return
	}
	if strings.Contains(lowerPath, "hotfix/get") || strings.Contains(lowerPath, "hotfix") {
		g.handleHotfixGet(w, r)
		return
	}

	// Route Bilibili Game SDK APIs (case-insensitive /api/ guard)
	if strings.HasPrefix(lowerPath, "/api/") {
		if !IsMockSDKAllowed() {
			log.Printf("[HTTP][SEC] mock SDK endpoint disabled: method=%s path=%s ip=%s", r.Method, r.URL.Path, clientIPFromRemoteAddr(r.RemoteAddr))
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.WriteHeader(http.StatusOK)

		switch {
		case strings.Contains(lowerPath, "config/init"):
			w.Write([]byte(`{"code":0,"message":"success","status":1,"data":{"is_force_update":0,"config":{"notice_status":0,"agreement_status":1,"auth_status":0}}}`))
			return
		case strings.Contains(lowerPath, "agreement"):
			w.Write([]byte(`{"code":0,"message":"success","status":1,"data":{"status":1,"agreement_list":[]}}`))
			return
		case strings.Contains(lowerPath, "force_update"):
			w.Write([]byte(`{"code":0,"message":"success","status":1,"data":{"is_force_update":0}}`))
			return
		case strings.Contains(lowerPath, "login") || strings.Contains(lowerPath, "token"):
			w.Write([]byte(`{"code":0,"message":"success","status":1,"data":{"uid":"10001","access_key":"agf_mock_token","username":"指挥官","token":"agf_mock_token"}}`))
			return
		case strings.Contains(lowerPath, "verify_channel") || strings.Contains(lowerPath, "client/config"):
			w.Write([]byte(`{"code":0,"message":"success","status":1,"data":{"status":1}}`))
			return
		default:
			w.Write([]byte(`{"code":0,"message":"success","status":1,"data":{}}`))
			return
		}
	}

	// Versioned banner bundles: {cdnUrl}/{cdnVersion}/Resources/{name}_{cdnVersion}.
	if m := g.versionedBannerPayload(r.URL.Path); m != "" {
		r.URL.Path = m
		g.handleStaticCDN(w, r)
		return
	}

	// Route any file under CDN layers (upper cdnRoot -> fallback dirs -> STORE archives)
	served, forbidden := g.tryServeCDNLayered(w, r, r.URL.RawPath, r.URL.Path, r.URL.Path)
	if forbidden {
		log.Printf("[HTTP-CDN] 403 OutsideRoot: %s %s", r.Method, r.URL.Path)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if served {
		return
	}

	// Binary CDN assets that reached this point do not exist in the mirror.
	// Answering 404 keeps the failure legible: a 200 JSON body makes Unity parse
	// a JSON document as an AssetBundle ("Failed to decompress data for the
	// AssetBundle"), which is what the seven-day sign panel bg hit at 19:32:16.
	if isBinaryAssetPath(r.URL.Path) {
		log.Printf("[HTTP-CDN] 404 MISS asset: %s %s (absent from CDN mirror, JSON fallback suppressed)", r.Method, r.URL.Path)
		w.Header().Set("Content-Type", "application/octet-stream")
		w.WriteHeader(http.StatusNotFound)
		w.Write([]byte("asset not present in local CDN mirror"))
		return
	}

	// Default fallback return JSON
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write([]byte(`{"code":0,"status":1,"data":{}}`))
}

func hasInvalidCDNPathChars(p string) bool {
	if p == "" {
		return false
	}
	segStart := 0
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c == 0 || c == '\\' {
			return true
		}
		if c == '/' {
			if i-segStart == 2 && p[segStart] == '.' && p[segStart+1] == '.' {
				return true
			}
			segStart = i + 1
		}
	}
	return len(p)-segStart == 2 && p[segStart] == '.' && p[segStart+1] == '.'
}

func isSubpath(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false
	}
	return true
}

const maxVerifiedCDNDirs = 16384

type cdnRootCache struct {
	rawRoot  string
	absRoot  string
	realRoot string

	dirMu        sync.RWMutex
	verifiedDirs map[string]string
}

func (c *cdnRootCache) getVerifiedDir(dir string) (string, bool) {
	c.dirMu.RLock()
	realDir, ok := c.verifiedDirs[dir]
	c.dirMu.RUnlock()
	return realDir, ok
}

func (c *cdnRootCache) putVerifiedDir(dir, realDir string) {
	c.dirMu.Lock()
	if len(c.verifiedDirs) >= maxVerifiedCDNDirs {
		// Bounded eviction on overflow: reset map so cache memory stays tiny.
		c.verifiedDirs = make(map[string]string, 256)
	}
	c.verifiedDirs[dir] = realDir
	c.dirMu.Unlock()
}

func (g *HTTPGateway) cdnDirs() []string {
	dirs := make([]string, 0, 1+len(g.cdnFallbackDirs))
	if g.cdnRoot != "" {
		dirs = append(dirs, g.cdnRoot)
	}
	for _, d := range g.cdnFallbackDirs {
		if d != "" && d != g.cdnRoot {
			dirs = append(dirs, d)
		}
	}
	return dirs
}

func buildCDNArchiveSignature(root string, fallbackDirs, archiveDirs, zips []string) string {
	var b strings.Builder
	b.WriteString(root)
	b.WriteByte('|')
	b.WriteString(strings.Join(fallbackDirs, "|"))
	b.WriteByte('|')
	b.WriteString(strings.Join(archiveDirs, "|"))
	for _, zp := range zips {
		b.WriteByte(';')
		b.WriteString(zp)
		if fi, err := os.Stat(zp); err == nil {
			b.WriteByte(':')
			b.WriteString(strconv.FormatInt(fi.Size(), 10))
			b.WriteByte(':')
			b.WriteString(strconv.FormatInt(fi.ModTime().UnixNano(), 10))
		}
	}
	return b.String()
}

func (g *HTTPGateway) loadOrRefreshCDNArchiveLocked() *cdnArchiveIndex {
	now := time.Now()
	if g.cdnArchive != nil && !g.cdnArchiveCheckedAt.IsZero() && cdnArchiveRecheckInterval > 0 && now.Sub(g.cdnArchiveCheckedAt) < cdnArchiveRecheckInterval {
		return g.cdnArchive
	}
	zips := discoverCDNZipPaths(g.cdnRoot, g.cdnFallbackDirs, g.cdnArchiveDirs)
	sig := buildCDNArchiveSignature(g.cdnRoot, g.cdnFallbackDirs, g.cdnArchiveDirs, zips)
	g.cdnArchiveCheckedAt = now
	if g.cdnArchive != nil && g.cdnArchiveKey == sig {
		return g.cdnArchive
	}
	old := g.cdnArchive
	idx := openCDNArchiveIndex(zips)
	g.cdnArchive = idx
	g.cdnArchiveKey = sig
	if old != nil {
		old.release()
	}
	return idx
}

func (g *HTTPGateway) acquireCDNArchiveIndex() (*cdnArchiveIndex, func()) {
	if g == nil {
		return nil, func() {}
	}
	g.cdnArchiveMu.Lock()
	idx := g.loadOrRefreshCDNArchiveLocked()
	ok := idx != nil && idx.retain()
	g.cdnArchiveMu.Unlock()
	if !ok {
		return nil, func() {}
	}
	return idx, idx.release
}

func (g *HTTPGateway) closeCDNArchives() {
	if g == nil {
		return
	}
	g.cdnArchiveMu.Lock()
	old := g.cdnArchive
	g.cdnArchive = nil
	g.cdnArchiveKey = ""
	g.cdnArchiveCheckedAt = time.Time{}
	g.cdnArchiveMu.Unlock()
	if old != nil {
		old.release()
	}
}

func (g *HTTPGateway) getCDNRootCacheFor(root string) (*cdnRootCache, bool) {
	if root == "" {
		return nil, false
	}
	g.cdnCacheMu.RLock()
	var c *cdnRootCache
	if g.cdnRootCaches != nil {
		c = g.cdnRootCaches[root]
	}
	g.cdnCacheMu.RUnlock()
	if c != nil && c.rawRoot == root {
		return c, true
	}

	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, false
	}
	realRoot, errRoot := filepath.EvalSymlinks(absRoot)
	if errRoot != nil {
		// Root does not exist yet or is unreadable; let per-request checks report 404/403 without caching a stale root.
		return &cdnRootCache{rawRoot: root, absRoot: absRoot}, true
	}

	fresh := &cdnRootCache{
		rawRoot:      root,
		absRoot:      absRoot,
		realRoot:     realRoot,
		verifiedDirs: make(map[string]string, 256),
	}
	g.cdnCacheMu.Lock()
	if g.cdnRootCaches == nil {
		g.cdnRootCaches = make(map[string]*cdnRootCache, 4)
	}
	if existing := g.cdnRootCaches[root]; existing == nil || existing.realRoot == "" {
		g.cdnRootCaches[root] = fresh
	}
	c = g.cdnRootCaches[root]
	g.cdnCacheMu.Unlock()
	return c, true
}

func normalizeCleanCDNPath(rawPath, origPath, normPath string) (string, bool) {
	if hasInvalidCDNPathChars(rawPath) || hasInvalidCDNPathChars(origPath) || hasInvalidCDNPathChars(normPath) {
		return "", true
	}
	if rawPath != "" {
		if decoded, err := url.PathUnescape(rawPath); err == nil && hasInvalidCDNPathChars(decoded) {
			return "", true
		}
	}
	if origPath != "" && origPath != rawPath {
		if decoded, err := url.PathUnescape(origPath); err == nil && hasInvalidCDNPathChars(decoded) {
			return "", true
		}
	}
	if normPath != "" {
		// Manifest column 1 is percent-encoded (spaces, #, parens); decode before disk lookup.
		if decoded, err := url.PathUnescape(normPath); err == nil {
			if hasInvalidCDNPathChars(decoded) {
				return "", true
			}
			normPath = decoded
		}
	}
	return path.Clean("/" + strings.TrimPrefix(normPath, "/")), false
}

func (g *HTTPGateway) resolveCDNFilePath(rawPath, origPath, normPath string) (cleanPath, localFilePath string, forbidden bool) {
	if g.cdnRoot == "" {
		return "", "", true
	}
	var bad bool
	cleanPath, bad = normalizeCleanCDNPath(rawPath, origPath, normPath)
	if bad {
		return "", "", true
	}
	localFilePath, forbidden = g.resolveCleanPathInRoot(g.cdnRoot, cleanPath)
	if forbidden {
		return "", "", true
	}
	return cleanPath, localFilePath, false
}

func (g *HTTPGateway) resolveCleanPathInRoot(root, cleanPath string) (localFilePath string, forbidden bool) {
	cache, ok := g.getCDNRootCacheFor(root)
	if !ok {
		return "", true
	}
	absRoot := cache.absRoot
	localFilePath = filepath.Join(absRoot, filepath.FromSlash(cleanPath))
	if !isSubpath(absRoot, localFilePath) {
		return "", true
	}

	// Only check symlink containment when the path exists on disk so missing
	// files keep returning 404 rather than 403.
	lfi, lstatErr := os.Lstat(localFilePath)
	if lstatErr != nil {
		if os.IsNotExist(lstatErr) {
			return localFilePath, false
		}
		return "", true
	}
	if cache.realRoot == "" {
		return "", true
	}

	// Fast path: verify parent directory symlink containment once per directory;
	// if the leaf itself is not a symlink, no full-path EvalSymlinks walk is needed.
	if lfi.Mode()&os.ModeSymlink == 0 {
		parentDir := filepath.Dir(localFilePath)
		realParent, cached := cache.getVerifiedDir(parentDir)
		if !cached {
			rp, errParent := filepath.EvalSymlinks(parentDir)
			if errParent == nil && isSubpath(cache.realRoot, rp) {
				cache.putVerifiedDir(parentDir, rp)
				realParent = rp
				cached = true
			}
		}
		if cached {
			return filepath.Join(realParent, filepath.Base(localFilePath)), false
		}
	}

	realTarget, errTarget := filepath.EvalSymlinks(localFilePath)
	if errTarget == nil {
		if !isSubpath(cache.realRoot, realTarget) {
			return "", true
		}
		localFilePath = realTarget
	} else if !os.IsNotExist(errTarget) {
		return "", true
	}

	return localFilePath, false
}

func (g *HTTPGateway) tryServeCDNLayered(w http.ResponseWriter, r *http.Request, rawPath, origPath, normPath string) (served, forbidden bool) {
	dirs := g.cdnDirs()
	idx, release := g.acquireCDNArchiveIndex()
	defer release()
	if len(dirs) == 0 && (idx == nil || idx.archiveCount == 0) {
		return false, true
	}
	cleanPath, bad := normalizeCleanCDNPath(rawPath, origPath, normPath)
	if bad {
		return false, true
	}

	// 1. Check directory layers in priority order (upper cdnRoot -> fallback dirs).
	for _, root := range dirs {
		localFilePath, fbd := g.resolveCleanPathInRoot(root, cleanPath)
		if fbd {
			return false, true
		}
		if g.tryServeCDNFile(w, r, origPath, cleanPath, localFilePath) {
			return true, false
		}
	}

	// 2. Fallback to zero-copy STORE zip archive entries.
	if entry, ok := idx.lookup(cleanPath); ok && entry.file != nil {
		if rh := r.Header.Get("Range"); rh != "" {
			log.Printf("[HTTP-CDN] RANGE %s %s range=%q size=%d (zip)", r.Method, origPath, rh, entry.size)
		}
		logCDN200("[HTTP-CDN] 200 OK (ZIP): %s %s -> %s (size: %d bytes)", r.Method, origPath, cleanPath, entry.size)
		w.Header().Set("Content-Type", "application/octet-stream")
		sr := io.NewSectionReader(entry.file, entry.offset, entry.size)
		http.ServeContent(w, r, entry.name, entry.modTime, sr)
		return true, false
	}

	return false, false
}

func (g *HTTPGateway) tryServeCDNFile(w http.ResponseWriter, r *http.Request, origPath, cleanPath, localFilePath string) bool {
	f, err := os.Open(localFilePath)
	if err != nil {
		return false
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || fi.IsDir() {
		return false
	}

	g.serveOpenedCDNFile(w, r, origPath, cleanPath, f, fi)
	return true
}

func (g *HTTPGateway) serveOpenedCDNFile(w http.ResponseWriter, r *http.Request, origPath, cleanPath string, f *os.File, fi os.FileInfo) {
	if rh := r.Header.Get("Range"); rh != "" {
		log.Printf("[HTTP-CDN] RANGE %s %s range=%q size=%d", r.Method, origPath, rh, fi.Size())
	}
	logCDN200("[HTTP-CDN] 200 OK: %s %s -> %s (size: %d bytes)", r.Method, origPath, cleanPath, fi.Size())
	// ServeContent honors Range/If-Modified-Since/HEAD natively; interrupted
	// multi-GB UnityCache downloads resume instead of restarting from zero.
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}

func (g *HTTPGateway) handleStaticCDN(w http.ResponseWriter, r *http.Request) {
	origPath := r.URL.Path
	if hasInvalidCDNPathChars(r.URL.RawPath) || hasInvalidCDNPathChars(origPath) {
		log.Printf("[HTTP-CDN] 403 OutsideRoot: %s %s", r.Method, origPath)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if decodedOrig, err := url.PathUnescape(origPath); err == nil && hasInvalidCDNPathChars(decodedOrig) {
		log.Printf("[HTTP-CDN] 403 OutsideRoot: %s %s", r.Method, origPath)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	normPath := origPath

	// Normalize versioned CDN paths to the canonical /files/ag_game/... layout.
	// Clients request two versioned forms:
	//   1. /files/ag_game<version>/...  (e.g. /files/ag_game106009/files)
	//   2. /files/ag_game/<version>/... (e.g. /files/ag_game/106009/version)
	if strings.HasPrefix(origPath, "/files/ag_game") {
		rest := strings.TrimPrefix(origPath, "/files/ag_game")
		if strings.HasPrefix(rest, "/") {
			segs := strings.SplitN(rest[1:], "/", 2)
			if len(segs) == 2 && segs[0] != "" {
				isVer := true
				for _, ch := range segs[0] {
					if ch < '0' || ch > '9' {
						isVer = false
						break
					}
				}
				if isVer {
					normPath = "/files/ag_game/" + segs[1]
					logCDN200("[HTTP-CDN] Normalized version path %s -> %s", origPath, normPath)
				}
			}
		} else if idx := strings.Index(rest, "/"); idx != -1 {
			verPart := rest[:idx]
			if verPart != "" {
				normPath = "/files/ag_game" + rest[idx:]
				logCDN200("[HTTP-CDN] Normalized version path %s -> %s", origPath, normPath)
			}
		}
	}

	// Versioned banner bundles: {cdnUrl}/{cdnVersion}/Resources/{name}_{cdnVersion}
	// served from files/UnityCache/Shared/{name}_{cdnVersion}/{hash}/__data.
	if m := g.versionedBannerPayload(origPath); m != "" {
		normPath = m
		log.Printf("[HTTP-CDN] Banner path %s -> %s", origPath, normPath)
	}

	served, forbidden := g.tryServeCDNLayered(w, r, r.URL.RawPath, origPath, normPath)
	if forbidden {
		log.Printf("[HTTP-CDN] 403 OutsideRoot: %s %s", r.Method, origPath)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	if !served {
		log.Printf("[HTTP-CDN] 404 Not Found: %s %s", r.Method, origPath)
		http.NotFound(w, r)
	}
}

// parseVersionedResourcePath splits /{cdnVersion}/Resources/{base}_{cdnVersion}
// into the requested cdnVersion (all digits) and the bundle base name.
func parseVersionedResourcePath(origPath string) (ver, base string, ok bool) {
	if !strings.HasPrefix(origPath, "/") {
		return "", "", false
	}
	rest := strings.TrimPrefix(origPath, "/")
	segs := strings.SplitN(rest, "/", 3)
	if len(segs) != 3 {
		return "", "", false
	}
	ver, rdir, fname := segs[0], segs[1], segs[2]
	if rdir != "Resources" || ver == "" || fname == "" {
		return "", "", false
	}
	for _, ch := range ver {
		if ch < '0' || ch > '9' {
			return "", "", false
		}
	}
	if !strings.HasSuffix(fname, "_"+ver) {
		return "", "", false
	}
	return ver, strings.TrimSuffix(fname, "_"+ver), true
}

func sharedBundlePayloadInDir(root, fname string) string {
	dir := filepath.Join(root, "files", "UnityCache", "Shared", fname)
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return ""
	}
	hashDir := entries[0].Name()
	for _, e := range entries {
		if e.IsDir() {
			hashDir = e.Name()
			break
		}
	}
	payload := filepath.Join(dir, hashDir, "__data")
	if fi, err := os.Stat(payload); err != nil || fi.IsDir() {
		return ""
	}
	rel, err := filepath.Rel(root, payload)
	if err != nil {
		return ""
	}
	return "/" + filepath.ToSlash(rel)
}

// sharedBundlePayload resolves files/UnityCache/Shared/{fname}/{hash}/__data across all CDN layers.
func (g *HTTPGateway) sharedBundlePayload(fname string) string {
	for _, dir := range g.cdnDirs() {
		if p := sharedBundlePayloadInDir(dir, fname); p != "" {
			return p
		}
	}
	if idx, release := g.acquireCDNArchiveIndex(); idx != nil {
		p, ok := idx.sharedBundles[fname]
		release()
		if ok {
			return p
		}
	}
	return ""
}

// sharedBundlePayloadAnyVersion finds the newest mirrored cdnVersion of the same
// bundle base across all CDN layers (upper cdnRoot -> fallback dirs -> STORE archives).
func (g *HTTPGateway) sharedBundlePayloadAnyVersion(base, exactVer string) (string, string) {
	bestVer := ""
	considerCandidate := func(name string) {
		if !strings.HasPrefix(name, base+"_") {
			return
		}
		ver := strings.TrimPrefix(name, base+"_")
		if ver == "" || ver == exactVer {
			return
		}
		for i := 0; i < len(ver); i++ {
			if ver[i] < '0' || ver[i] > '9' {
				return
			}
		}
		// Prefer the highest version; equal lengths compare lexically = numerically.
		if len(ver) > len(bestVer) || (len(ver) == len(bestVer) && ver > bestVer) {
			if g.sharedBundlePayload(name) != "" {
				bestVer = ver
			}
		}
	}

	for _, dir := range g.cdnDirs() {
		entries, err := os.ReadDir(filepath.Join(dir, "files", "UnityCache", "Shared"))
		if err != nil {
			continue
		}
		for _, e := range entries {
			considerCandidate(e.Name())
		}
	}
	if idx, release := g.acquireCDNArchiveIndex(); idx != nil {
		for name := range idx.sharedBundles {
			considerCandidate(name)
		}
		release()
	}
	if bestVer == "" {
		return "", ""
	}
	return g.sharedBundlePayload(base + "_" + bestVer), bestVer
}

// versionedBannerPayload maps /{cdnVersion}/Resources/{base}_{cdnVersion}
// to the UnityCache Shared bundle payload on disk:
// files/UnityCache/Shared/{base}_{cdnVersion}/{hash}/__data.
func (g *HTTPGateway) versionedBannerPayload(origPath string) string {
	ver, base, ok := parseVersionedResourcePath(origPath)
	if !ok {
		return ""
	}
	if p := g.sharedBundlePayload(base + "_" + ver); p != "" {
		return p
	}
	if p, altVer := g.sharedBundlePayloadAnyVersion(base, ver); p != "" {
		log.Printf("[HTTP-CDN] VERSION-FALLBACK %s: requested cdnVersion=%s, serving mirrored %s", base, ver, altVer)
		return p
	}
	log.Printf("[HTTP-CDN] MISS bundle %s_%s: absent from UnityCache/Shared (no JSON fallback)", base, ver)
	return ""
}

// isBinaryAssetPath reports whether a path addresses a binary hot-update/CDN
// asset rather than a JSON API. Such requests must never receive the JSON
// fallback body: Unity treats any 200 response as an AssetBundle and fails with
// "Failed to decompress data for the AssetBundle ...", which is exactly the
// server_traffic.log 19:32:16 symptom behind the seven-day sign panel hanging
// on "PLEASE WAIT ... LOADING".
func isBinaryAssetPath(p string) bool {
	lp := strings.ToLower(p)
	if strings.Contains(lp, "/resources/") || strings.HasPrefix(lp, "/files/") {
		return true
	}
	for _, ext := range []string{".unity3d", ".ab", ".assetbundle", ".bundle", ".pak", ".bundlemanifest"} {
		if strings.HasSuffix(lp, ext) {
			return true
		}
	}
	return false
}
