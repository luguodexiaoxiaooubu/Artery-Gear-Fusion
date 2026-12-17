package gm

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

var (
	iconFilenameRe = regexp.MustCompile(`^[a-zA-Z0-9._-]+\.(webp|png)$`)
	iconPositiveRe = regexp.MustCompile(`^[1-9][0-9]*$`)
	iconSpriteNorm = regexp.MustCompile(`[^a-z0-9_-]+`)
)

type iconManifest struct {
	Version int               `json:"version"`
	ByID    map[string]string `json:"byId"`
	Files   []string          `json:"files"`
}

type iconRegistry struct {
	mu        sync.RWMutex
	closed    bool
	dir       string
	zipPath   string
	zipReader *zip.ReadCloser
	zipFiles  map[string]*zip.File
	byID      map[int32]string
	files     map[string]struct{}
	bySprite  map[string]string
}

func (r *iconRegistry) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil
	}
	r.closed = true
	if r.zipReader != nil {
		err := r.zipReader.Close()
		r.zipReader = nil
		r.zipFiles = nil
		return err
	}
	return nil
}

func (r *iconRegistry) hasSource() bool {
	if r == nil {
		return false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return !r.closed && (r.zipReader != nil || r.dir != "")
}

func (r *iconRegistry) readAsset(filename string) ([]byte, error) {
	if r == nil {
		return nil, os.ErrNotExist
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.closed {
		return nil, os.ErrClosed
	}
	if r.zipReader != nil {
		zf, ok := r.zipFiles[filename]
		if !ok || zf == nil {
			return nil, os.ErrNotExist
		}
		rc, err := zf.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	if r.dir == "" {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(r.dir, filename))
}

func detectDefaultGMDataDirs() []string {
	candidates := make([]string, 0, 6)
	seen := make(map[string]struct{}, 6)
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		clean := filepath.Clean(dir)
		if _, dup := seen[clean]; dup {
			return
		}
		seen[clean] = struct{}{}
		candidates = append(candidates, clean)
	}
	if dataDir := strings.TrimSpace(os.Getenv("AGF_DATA_DIR")); dataDir != "" {
		add(filepath.Join(dataDir, "gm"))
	}
	if exePath, err := os.Executable(); err == nil && strings.TrimSpace(exePath) != "" {
		exeDir := filepath.Dir(exePath)
		add(filepath.Join(exeDir, "data", "gm"))
		add(filepath.Join(exeDir, "..", "data", "gm"))
	}
	add(filepath.Join("data", "gm"))
	add(filepath.Join("..", "data", "gm"))
	add(filepath.Join("server", "data", "gm"))
	return candidates
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

func loadIconRegistryFromZip(zipPath string) *iconRegistry {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return nil
	}

	entries := make(map[string]*zip.File, len(zr.File))
	for _, zf := range zr.File {
		if zf == nil || zf.FileInfo().IsDir() {
			continue
		}
		name := zf.Name
		if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
			continue
		}
		if name == "manifest.json" || isSafeManifestIconFilename(name) {
			entries[name] = zf
		}
	}

	manifestEntry, ok := entries["manifest.json"]
	if !ok {
		_ = zr.Close()
		return nil
	}
	rc, err := manifestEntry.Open()
	if err != nil {
		_ = zr.Close()
		return nil
	}
	raw, readErr := io.ReadAll(rc)
	_ = rc.Close()
	if readErr != nil {
		_ = zr.Close()
		return nil
	}

	var manifest iconManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		_ = zr.Close()
		return nil
	}

	reg := &iconRegistry{
		zipPath:   zipPath,
		zipReader: zr,
		zipFiles:  make(map[string]*zip.File, len(manifest.Files)),
		byID:      make(map[int32]string, len(manifest.ByID)),
		files:     make(map[string]struct{}, len(manifest.Files)),
		bySprite:  make(map[string]string, len(manifest.Files)),
	}

	for _, fn := range manifest.Files {
		if !isSafeManifestIconFilename(fn) {
			continue
		}
		zf, exists := entries[fn]
		if !exists {
			continue
		}
		reg.files[fn] = struct{}{}
		reg.zipFiles[fn] = zf
		stem := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(fn), ".webp"), ".png")
		if stem != "" {
			reg.bySprite[stem] = fn
		}
	}

	for rawID, fn := range manifest.ByID {
		id64, parseErr := strconv.ParseInt(strings.TrimSpace(rawID), 10, 32)
		if parseErr != nil || id64 <= 0 {
			continue
		}
		if _, ok := reg.files[fn]; !ok {
			continue
		}
		reg.byID[int32(id64)] = fn
	}
	return reg
}

func loadIconRegistryFromDir(dir string) *iconRegistry {
	reg := &iconRegistry{
		byID:     make(map[int32]string),
		files:    make(map[string]struct{}),
		bySprite: make(map[string]string),
	}
	if dir == "" {
		return reg
	}

	raw, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return reg
	}
	var manifest iconManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return reg
	}

	reg.dir = dir
	for _, fn := range manifest.Files {
		if !isSafeManifestIconFilename(fn) {
			continue
		}
		info, statErr := os.Stat(filepath.Join(dir, fn))
		if statErr != nil || info.IsDir() {
			continue
		}
		reg.files[fn] = struct{}{}
		stem := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(fn), ".webp"), ".png")
		if stem != "" {
			reg.bySprite[stem] = fn
		}
	}

	for rawID, fn := range manifest.ByID {
		id64, parseErr := strconv.ParseInt(strings.TrimSpace(rawID), 10, 32)
		if parseErr != nil || id64 <= 0 {
			continue
		}
		if _, ok := reg.files[fn]; !ok {
			continue
		}
		reg.byID[int32(id64)] = fn
	}
	return reg
}

func loadIconRegistry(dir string) *iconRegistry {
	dir = strings.TrimSpace(dir)
	if dir != "" {
		// 1. Explicit .zip file path.
		if strings.HasSuffix(strings.ToLower(dir), ".zip") {
			if reg := loadIconRegistryFromZip(dir); reg != nil {
				return reg
			}
			return &iconRegistry{
				byID:     make(map[int32]string),
				files:    make(map[string]struct{}),
				bySprite: make(map[string]string),
			}
		}
		// 2. Explicit GM data dir containing icons.zip (e.g. "<gmDataDir>").
		if zipCandidate := filepath.Join(dir, "icons.zip"); isRegularFile(zipCandidate) {
			if reg := loadIconRegistryFromZip(zipCandidate); reg != nil {
				return reg
			}
		}
		// 3. Explicit icons dir (".../icons") with sibling icons.zip (".../icons.zip").
		if strings.EqualFold(filepath.Base(dir), "icons") {
			if zipCandidate := filepath.Join(filepath.Dir(dir), "icons.zip"); isRegularFile(zipCandidate) {
				if reg := loadIconRegistryFromZip(zipCandidate); reg != nil {
					return reg
				}
			}
		}
		// 4. Fallback to loose directory ("<dir>/manifest.json" or "<dir>/icons/manifest.json").
		if isRegularFile(filepath.Join(dir, "manifest.json")) {
			return loadIconRegistryFromDir(dir)
		}
		if nested := filepath.Join(dir, "icons"); isRegularFile(filepath.Join(nested, "manifest.json")) {
			return loadIconRegistryFromDir(nested)
		}
		return loadIconRegistryFromDir(dir)
	}

	// Default auto-discovery: prefer icons.zip over loose icons/ within each candidate GM data dir.
	for _, base := range detectDefaultGMDataDirs() {
		zipCandidate := filepath.Join(base, "icons.zip")
		if isRegularFile(zipCandidate) {
			if reg := loadIconRegistryFromZip(zipCandidate); reg != nil {
				return reg
			}
		}
		looseDir := filepath.Join(base, "icons")
		if isRegularFile(filepath.Join(looseDir, "manifest.json")) {
			return loadIconRegistryFromDir(looseDir)
		}
	}

	return &iconRegistry{
		byID:     make(map[int32]string),
		files:    make(map[string]struct{}),
		bySprite: make(map[string]string),
	}
}

func isSafeManifestIconFilename(name string) bool {
	if name == "" || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	if filepath.Base(name) != name {
		return false
	}
	return iconFilenameRe.MatchString(name)
}

func (s *Server) registerIcons(mux *http.ServeMux) {
	mux.HandleFunc("/icons/", s.handleIconAsset)
}

func (s *Server) resolveIconURL(id int32) string {
	if s == nil || s.icons == nil || id <= 0 {
		return ""
	}
	fn, ok := s.icons.byID[id]
	if !ok || fn == "" {
		return ""
	}
	return "/icons/" + fn
}

func (s *Server) resolveSpriteIconURL(spriteName string) string {
	if s == nil || s.icons == nil {
		return ""
	}
	stem := strings.Trim(iconSpriteNorm.ReplaceAllString(strings.ToLower(strings.TrimSpace(spriteName)), "_"), "_")
	if stem == "" {
		return ""
	}
	fn, ok := s.icons.bySprite[stem]
	if !ok || fn == "" {
		return ""
	}
	return "/icons/" + fn
}

func hasUnsafeIconRawPath(r *http.Request) bool {
	if r == nil || r.URL == nil {
		return true
	}
	for _, raw := range []string{r.URL.Path, r.URL.RawPath} {
		if raw == "" {
			continue
		}
		lower := strings.ToLower(raw)
		if strings.Contains(raw, "..") ||
			strings.Contains(raw, `\`) ||
			strings.Contains(lower, "%2e") ||
			strings.Contains(lower, "%2f") ||
			strings.Contains(lower, "%5c") ||
			strings.Contains(lower, "%00") {
			return true
		}
	}
	return false
}

func (s *Server) handleIconAsset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if s == nil || s.icons == nil || !s.icons.hasSource() || hasUnsafeIconRawPath(r) {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/icons/") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/icons/")
	if rest == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	var filename string
	if strings.HasPrefix(rest, "by-id/") {
		rawID := strings.TrimPrefix(rest, "by-id/")
		if !iconPositiveRe.MatchString(rawID) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		id64, err := strconv.ParseInt(rawID, 10, 32)
		if err != nil || id64 <= 0 {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		fn, ok := s.icons.byID[int32(id64)]
		if !ok {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		filename = fn
	} else {
		if !isSafeManifestIconFilename(rest) {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		if _, ok := s.icons.files[rest]; !ok {
			writeError(w, http.StatusNotFound, "not found")
			return
		}
		filename = rest
	}

	data, err := s.icons.readAsset(filename)
	if err != nil {
		writeError(w, http.StatusNotFound, "not found")
		return
	}

	contentType := "image/webp"
	if strings.HasSuffix(strings.ToLower(filename), ".png") {
		contentType = "image/png"
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "public, max-age=604800, immutable")
	w.Header().Del("Pragma")
	w.Header().Del("Expires")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}
