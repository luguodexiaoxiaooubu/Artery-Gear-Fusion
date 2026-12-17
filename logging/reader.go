package logging

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	defaultTailMaxLines = 200
	hardTailMaxLines    = 2000
	tailReadChunkBytes  = 64 << 10
)

var tailMaxScanFileBytes int64 = 8 << 20

// CategoryLogTailResult holds the lines returned by ReadCategoryLogTailWithResult
// along with scan boundary metadata indicating whether scanning stopped at the
// configured scan window before reaching the beginning of the log file.
type CategoryLogTailResult struct {
	Lines         []string `json:"lines"`
	Truncated     bool     `json:"truncated"`
	ScannedBytes  int64    `json:"scannedBytes"`
	FileSizeBytes int64    `json:"fileSizeBytes"`
}

// ErrUnknownLogCategory is returned when ReadCategoryLogTail is called with an
// unregistered or invalid category identifier.
var ErrUnknownLogCategory = errors.New("unknown log category")

// CategoryLogInfo describes one registered server log category for GM inspection.
type CategoryLogInfo struct {
	Name        string    `json:"name"`
	Filename    string    `json:"filename"`
	Description string    `json:"description"`
	SizeBytes   int64     `json:"sizeBytes"`
	ModTime     time.Time `json:"modTime"`
	BackupCount int       `json:"backupCount"`
	Active      bool      `json:"active"`
}

// ActiveLogDir returns the directory used by the currently active logging
// Runtime, or the resolved default log directory when no Runtime is active.
func ActiveLogDir() string {
	rt := currentActiveRuntime()
	if rt != nil && rt.dir != "" {
		return rt.dir
	}
	return logDir()
}

// ListCategoryLogs returns metadata for every registered log category in a
// deterministic order. It flushes active runtime buffers so SizeBytes and
// ModTime reflect recently written log entries.
func ListCategoryLogs() []CategoryLogInfo {
	rt := currentActiveRuntime()
	dir := logDir()
	if rt != nil && rt.dir != "" {
		dir = rt.dir
		_ = rt.Flush()
	}

	entries, _ := os.ReadDir(dir)
	backupCounts := countBackupsByFilename(entries)

	out := make([]CategoryLogInfo, 0, len(orderedCategories))
	for _, spec := range orderedCategories {
		fullPath := filepath.Join(dir, spec.Filename)
		var size int64
		var modTime time.Time
		if info, err := os.Lstat(fullPath); err == nil && info.Mode().IsRegular() {
			size = info.Size()
			modTime = info.ModTime().UTC()
		}
		out = append(out, CategoryLogInfo{
			Name:        spec.Name,
			Filename:    spec.Filename,
			Description: spec.Description,
			SizeBytes:   size,
			ModTime:     modTime,
			BackupCount: backupCounts[spec.Filename],
			Active:      rt != nil && rt.isCategoryActive(spec.Name),
		})
	}
	return out
}

func countBackupsByFilename(entries []os.DirEntry) map[string]int {
	counts := make(map[string]int, len(orderedCategories))
	if len(entries) == 0 {
		return counts
	}
	for _, spec := range orderedCategories {
		prefixPrev := spec.Filename + ".prev"
		prefixPrevDot := spec.Filename + ".prev."
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if name == prefixPrev || strings.HasPrefix(name, prefixPrevDot) {
				counts[spec.Filename]++
			}
		}
	}
	return counts
}

// ReadCategoryLogTail reads up to maxLines trailing lines from a registered
// log category, optionally filtering case-insensitively by keyword.
//
// Security: category is strictly resolved through the static whitelist; raw
// input is never joined into a filesystem path, preventing path traversal.
func ReadCategoryLogTail(category string, maxLines int, keyword string) ([]string, error) {
	res, err := ReadCategoryLogTailWithResult(category, maxLines, keyword)
	if err != nil {
		return nil, err
	}
	return res.Lines, nil
}

// ReadCategoryLogTailWithResult reads up to maxLines trailing lines from a
// registered log category and reports whether scanning stopped early due to
// the maximum scan byte window.
func ReadCategoryLogTailWithResult(category string, maxLines int, keyword string) (CategoryLogTailResult, error) {
	spec, ok := lookupCategorySpec(category)
	if !ok {
		return CategoryLogTailResult{}, fmt.Errorf("%w: %q", ErrUnknownLogCategory, category)
	}
	if maxLines <= 0 {
		maxLines = defaultTailMaxLines
	}
	if maxLines > hardTailMaxLines {
		maxLines = hardTailMaxLines
	}
	needle := strings.ToLower(strings.TrimSpace(keyword))

	rt := currentActiveRuntime()
	dir := logDir()
	var rl *rotatingRunLog
	if rt != nil && rt.dir != "" {
		dir = rt.dir
		rl = rt.rotatingLogForCategory(spec.Name)
	}

	fullPath := filepath.Join(dir, spec.Filename)
	if rl != nil {
		_ = rl.Flush()
		rl.rotateMu.RLock()
		defer rl.rotateMu.RUnlock()
	}

	maxScan := tailMaxScanFileBytes
	lines, truncated, scanned, fileSize, err := readTailLinesFromRegularFile(fullPath, maxLines, needle, maxScan)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return CategoryLogTailResult{Lines: []string{}}, nil
		}
		return CategoryLogTailResult{}, err
	}

	// If a mid-run rotation occurred on the active rotating log, the current file
	// was scanned completely (not truncated by the scan cap), and fewer than
	// maxLines entries matched, seamlessly pull remaining entries from the newest
	// backup (.prev) in chronological order. Never jump across an unscanned middle
	// section of the current file to .prev when truncated is true.
	if rl != nil && rl.rotatedCount.Load() > 0 && !truncated && len(lines) < maxLines {
		need := maxLines - len(lines)
		prevPath := fullPath + ".prev"
		if prevLines, prevTruncated, prevScanned, _, perr := readTailLinesFromRegularFile(prevPath, need, needle, maxScan); perr == nil {
			scanned += prevScanned
			if prevTruncated {
				truncated = true
			}
			if len(prevLines) > 0 {
				combined := make([]string, 0, len(prevLines)+len(lines))
				combined = append(combined, prevLines...)
				combined = append(combined, lines...)
				lines = combined
			}
		}
	}

	if lines == nil {
		lines = []string{}
	}
	return CategoryLogTailResult{
		Lines:         lines,
		Truncated:     truncated,
		ScannedBytes:  scanned,
		FileSizeBytes: fileSize,
	}, nil
}

func readTailLinesFromRegularFile(path string, maxLines int, lowerKeyword string, maxScanBytes int64) ([]string, bool, int64, int64, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, false, 0, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, 0, 0, fmt.Errorf("log path is not a regular file: %s", filepath.Base(path))
	}
	size := info.Size()
	if size == 0 {
		return []string{}, false, 0, 0, nil
	}

	f, err := os.Open(path)
	if err != nil {
		return nil, false, 0, size, err
	}
	defer f.Close()

	// Re-stat the opened descriptor to capture exact current size.
	if fdInfo, statErr := f.Stat(); statErr == nil {
		size = fdInfo.Size()
		if size == 0 {
			return []string{}, false, 0, 0, nil
		}
	}

	offset := size
	var scanned int64
	var carry []byte
	matchedRev := make([]string, 0, min(maxLines, 256))
	firstChunk := true
	asciiNeedle := isASCIIString(lowerKeyword)
	matchLine := func(rawLine []byte) (string, bool) {
		if lowerKeyword == "" {
			return string(rawLine), true
		}
		if asciiNeedle {
			if !containsASCIIFold(rawLine, lowerKeyword) {
				return "", false
			}
			return string(rawLine), true
		}
		line := string(rawLine)
		if !strings.Contains(strings.ToLower(line), lowerKeyword) {
			return "", false
		}
		return line, true
	}

	for offset > 0 && len(matchedRev) < maxLines && (maxScanBytes <= 0 || scanned < maxScanBytes) {
		readSize := int64(tailReadChunkBytes)
		if readSize > offset {
			readSize = offset
		}
		if maxScanBytes > 0 && scanned+readSize > maxScanBytes {
			readSize = maxScanBytes - scanned
		}
		if readSize <= 0 {
			break
		}
		offset -= readSize
		scanned += readSize

		chunk := make([]byte, readSize)
		n, rerr := f.ReadAt(chunk, offset)
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return nil, false, scanned, size, rerr
		}
		chunk = chunk[:n]

		if len(carry) > 0 {
			merged := make([]byte, len(chunk)+len(carry))
			copy(merged, chunk)
			copy(merged[len(chunk):], carry)
			chunk = merged
			carry = nil
		}

		if firstChunk {
			firstChunk = false
			// Strip a single trailing newline at EOF so we don't emit a bogus empty last line.
			if len(chunk) > 0 && chunk[len(chunk)-1] == '\n' {
				chunk = chunk[:len(chunk)-1]
			}
			if len(chunk) > 0 && chunk[len(chunk)-1] == '\r' {
				chunk = chunk[:len(chunk)-1]
			}
		}

		pos := len(chunk)
		for pos > 0 && len(matchedRev) < maxLines {
			nl := bytes.LastIndexByte(chunk[:pos], '\n')
			if nl < 0 {
				// Partial line spanning into the earlier chunk.
				carry = append([]byte(nil), chunk[:pos]...)
				break
			}
			rawLine := chunk[nl+1 : pos]
			if len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\r' {
				rawLine = rawLine[:len(rawLine)-1]
			}
			if line, ok := matchLine(rawLine); ok {
				matchedRev = append(matchedRev, line)
			}
			pos = nl
		}
	}

	if offset == 0 && len(carry) > 0 && len(matchedRev) < maxLines {
		rawLine := carry
		if len(rawLine) > 0 && rawLine[len(rawLine)-1] == '\r' {
			rawLine = rawLine[:len(rawLine)-1]
		}
		if line, ok := matchLine(rawLine); ok {
			matchedRev = append(matchedRev, line)
		}
	}

	truncated := offset > 0 && len(matchedRev) < maxLines

	// Reverse into chronological order (oldest -> newest).
	for i, j := 0, len(matchedRev)-1; i < j; i, j = i+1, j-1 {
		matchedRev[i], matchedRev[j] = matchedRev[j], matchedRev[i]
	}
	return matchedRev, truncated, scanned, size, nil
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}
