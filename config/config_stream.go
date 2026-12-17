package config

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"sync"
)

const streamJSONBufSize = 64 * 1024

var (
	jsonBufReaderPool = sync.Pool{
		New: func() any {
			return bufio.NewReaderSize(nil, streamJSONBufSize)
		},
	}
	jsonNullLiteral = []byte("null")
	emptyInt32Slice = []int32{}
)

// structSlab allocates fixed-size contiguous slices of T so large static config
// tables produce hundreds of slab allocations instead of tens of thousands of
// individual heap objects (and pointer-free structs land in GC noscan spans).
type structSlab[T any] struct {
	chunk []T
	idx   int
	next  int
	small bool
}

func newStructSlab[T any](fileSize int64) structSlab[T] {
	if fileSize > 0 && fileSize < 4096 {
		return structSlab[T]{small: true}
	}
	initCap := 32
	if fileSize > 0 {
		est := int(fileSize / 512)
		if est < 16 {
			initCap = 16
		} else if est < 256 {
			initCap = est
		} else {
			initCap = 256
		}
	}
	return structSlab[T]{next: initCap}
}

func (s *structSlab[T]) alloc() *T {
	if s.small {
		return new(T)
	}
	if s.idx >= len(s.chunk) {
		sz := s.next
		if sz <= 0 {
			sz = 32
		}
		s.chunk = make([]T, sz)
		s.idx = 0
		if sz < 256 {
			s.next = sz * 2
			if s.next > 256 {
				s.next = 256
			}
		} else {
			s.next = 256
		}
	}
	p := &s.chunk[s.idx]
	s.idx++
	return p
}

func (s *structSlab[T]) rewind() {
	if !s.small && s.idx > 0 {
		s.idx--
	}
}

func isJSONNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, jsonNullLiteral)
}

func openStreamJSON(path string) (*os.File, int64, *json.Decoder, func(), error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, nil, nil, err
	}
	var size int64
	if fi, statErr := f.Stat(); statErr == nil {
		size = fi.Size()
	}
	br := jsonBufReaderPool.Get().(*bufio.Reader)
	br.Reset(f)
	dec := json.NewDecoder(br)
	cleanup := func() {
		br.Reset(nil)
		jsonBufReaderPool.Put(br)
		_ = f.Close()
	}
	return f, size, dec, cleanup, nil
}

// streamJSONTopObject streams a top-level JSON object `{ "k": v, ... }` from path
// without buffering the entire file in memory. Top-level JSON `null` is treated as
// an empty object (matching encoding/json.Unmarshal into a map).
func streamJSONTopObject(path string, onEntry func(key string, dec *json.Decoder) error) (int64, error) {
	_, size, dec, cleanup, err := openStreamJSON(path)
	if err != nil {
		return 0, err
	}
	defer cleanup()

	tok, err := dec.Token()
	if err != nil {
		return size, err
	}
	if tok == nil {
		// Top-level JSON null -> empty map, matching json.Unmarshal.
		if _, err := dec.Token(); err != io.EOF {
			if err == nil {
				return size, fmt.Errorf("unexpected trailing JSON token after null")
			}
			return size, err
		}
		return size, nil
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return size, fmt.Errorf("expected top-level JSON object '{', got %v", tok)
	}

	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return size, err
		}
		key, ok := ktok.(string)
		if !ok {
			return size, fmt.Errorf("expected JSON object key string, got %T", ktok)
		}
		if err := onEntry(key, dec); err != nil {
			return size, err
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return size, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return size, fmt.Errorf("expected closing JSON object '}', got %v", endTok)
	}
	// Reject trailing garbage after the closing '}' just like json.Unmarshal.
	if extra, err := dec.Token(); err != io.EOF {
		if err != nil {
			return size, err
		}
		return size, fmt.Errorf("unexpected trailing JSON token %v", extra)
	}
	return size, nil
}

func estimateMapCapFromFileSize(size int64) int {
	if size <= 0 {
		return 0
	}
	est := int(size / 512)
	if est < 8 {
		return 8
	}
	if est > 16384 {
		return 16384
	}
	return est
}

// streamJSONMapInto streams a dict<int32, *T> JSON file into dst.
// When skipExisting is true, keys already present in dst have their JSON value
// validated and discarded without allocating or unmarshaling T (primary-wins shard merge).
// When skipNil is true, JSON `null` values are skipped instead of stored as nil pointers.
func streamJSONMapInto[T any](path string, dst *map[int32]*T, skipExisting, skipNil bool) (rawCount, added int, err error) {
	_, size, dec, cleanup, openErr := openStreamJSON(path)
	if openErr != nil {
		return 0, 0, openErr
	}
	defer cleanup()

	tok, err := dec.Token()
	if err != nil {
		return 0, 0, err
	}
	if *dst == nil {
		*dst = make(map[int32]*T, estimateMapCapFromFileSize(size))
	}
	if tok == nil {
		if _, err := dec.Token(); err != io.EOF {
			if err == nil {
				return 0, 0, fmt.Errorf("unexpected trailing JSON token after null")
			}
			return 0, 0, err
		}
		return 0, 0, nil
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return 0, 0, fmt.Errorf("expected top-level JSON object '{', got %v", tok)
	}

	slab := newStructSlab[T](size)
	var discard json.RawMessage
	res := *dst

	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return rawCount, added, err
		}
		k, ok := ktok.(string)
		if !ok {
			return rawCount, added, fmt.Errorf("expected JSON object key string, got %T", ktok)
		}
		rawCount++

		id64, parseErr := strconv.ParseInt(k, 10, 32)
		if parseErr != nil {
			if err := dec.Decode(&discard); err != nil {
				return rawCount, added, err
			}
			continue
		}
		id := int32(id64)
		if skipExisting {
			if _, exists := res[id]; exists {
				if err := dec.Decode(&discard); err != nil {
					return rawCount, added, err
				}
				continue
			}
		}
		// Decode directly into the slab element in a single pass:
		// for JSON `{...}`, encoding/json populates *ptr in place with zero copy;
		// for JSON `null`, encoding/json sets ptr = nil and we rewind the slab slot.
		ptr := slab.alloc()
		if err := dec.Decode(&ptr); err != nil {
			return rawCount, added, err
		}
		if ptr == nil {
			slab.rewind()
			if skipNil {
				continue
			}
			res[id] = nil
			added++
			continue
		}
		res[id] = ptr
		added++
	}

	endTok, err := dec.Token()
	if err != nil {
		return rawCount, added, err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return rawCount, added, fmt.Errorf("expected closing JSON object '}', got %v", endTok)
	}
	if extra, err := dec.Token(); err != io.EOF {
		if err != nil {
			return rawCount, added, err
		}
		return rawCount, added, fmt.Errorf("unexpected trailing JSON token %v", extra)
	}
	return rawCount, added, nil
}

// streamJSONValues streams a top-level JSON object `{ "<key>": <T>, ... }` and
// invokes fn for each decoded non-null *T (allocated via structSlab) without
// constructing an intermediate map[string]*T or map[int32]*T.
func streamJSONValues[T any](path string, fn func(key string, val *T) error) error {
	_, size, dec, cleanup, err := openStreamJSON(path)
	if err != nil {
		return err
	}
	defer cleanup()

	tok, err := dec.Token()
	if err != nil {
		return err
	}
	if tok == nil {
		if _, err := dec.Token(); err != io.EOF {
			if err == nil {
				return fmt.Errorf("unexpected trailing JSON token after null")
			}
			return err
		}
		return nil
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return fmt.Errorf("expected top-level JSON object '{', got %v", tok)
	}

	slab := newStructSlab[T](size)
	for dec.More() {
		ktok, err := dec.Token()
		if err != nil {
			return err
		}
		k, ok := ktok.(string)
		if !ok {
			return fmt.Errorf("expected JSON object key string, got %T", ktok)
		}
		ptr := slab.alloc()
		if err := dec.Decode(&ptr); err != nil {
			return err
		}
		if ptr == nil {
			slab.rewind()
			continue
		}
		if err := fn(k, ptr); err != nil {
			return err
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return err
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return fmt.Errorf("expected closing JSON object '}', got %v", endTok)
	}
	if extra, err := dec.Token(); err != io.EOF {
		if err != nil {
			return err
		}
		return fmt.Errorf("unexpected trailing JSON token %v", extra)
	}
	return nil
}

// streamJSONIDSetInto streams only the integer keys of a dict<id, row> JSON file
// into dst, discarding row values into a single reusable RawMessage scratch buffer.
func streamJSONIDSetInto(path string, dst *map[int32]bool) (rawCount, added int, err error) {
	var discard json.RawMessage
	size, err := streamJSONTopObject(path, func(key string, dec *json.Decoder) error {
		rawCount++
		if err := dec.Decode(&discard); err != nil {
			return err
		}
		id64, parseErr := strconv.ParseInt(key, 10, 32)
		if parseErr != nil {
			return nil
		}
		if *dst == nil {
			*dst = make(map[int32]bool, 64)
		}
		id := int32(id64)
		if !(*dst)[id] {
			(*dst)[id] = true
			added++
		}
		return nil
	})
	_ = size
	if err != nil {
		return rawCount, added, err
	}
	if *dst == nil {
		*dst = make(map[int32]bool)
	}
	return rawCount, added, nil
}

// parseFastInt32Array parses a clean JSON array of base-10 int32 values
// (e.g. `[]`, `[1, 2, -3]`) without reflection or []json.RawMessage allocation.
// Returns (nil, false) for any non-standard element (float, string, nested array/object,
// overflow) so callers can fall back to their tolerant unmarshaler.
func parseFastInt32Array(b []byte) ([]int32, bool) {
	n := len(b)
	i := 0
	for i < n && isJSONSpace(b[i]) {
		i++
	}
	if i >= n || b[i] != '[' {
		return nil, false
	}
	i++
	for i < n && isJSONSpace(b[i]) {
		i++
	}
	if i >= n {
		return nil, false
	}
	if b[i] == ']' {
		i++
		for i < n && isJSONSpace(b[i]) {
			i++
		}
		if i != n {
			return nil, false
		}
		return emptyInt32Slice, true
	}

	var stackBuf [16]int32
	stackLen := 0
	var heapBuf []int32

	for {
		for i < n && isJSONSpace(b[i]) {
			i++
		}
		if i >= n {
			return nil, false
		}
		neg := false
		if b[i] == '-' {
			neg = true
			i++
			if i >= n {
				return nil, false
			}
		}
		if b[i] < '0' || b[i] > '9' {
			return nil, false
		}
		var v int64
		digits := 0
		for i < n && b[i] >= '0' && b[i] <= '9' {
			v = v*10 + int64(b[i]-'0')
			digits++
			if digits > 10 {
				return nil, false
			}
			i++
		}
		if neg {
			v = -v
		}
		if v < math.MinInt32 || v > math.MaxInt32 {
			return nil, false
		}
		// Reject float/exponent suffixes so tolerant fallback handles them.
		if i < n && (b[i] == '.' || b[i] == 'e' || b[i] == 'E') {
			return nil, false
		}

		if heapBuf != nil {
			heapBuf = append(heapBuf, int32(v))
		} else if stackLen < len(stackBuf) {
			stackBuf[stackLen] = int32(v)
			stackLen++
		} else {
			heapBuf = make([]int32, stackLen+1, 32)
			copy(heapBuf, stackBuf[:])
			heapBuf[stackLen] = int32(v)
		}

		for i < n && isJSONSpace(b[i]) {
			i++
		}
		if i >= n {
			return nil, false
		}
		if b[i] == ',' {
			i++
			continue
		}
		if b[i] == ']' {
			i++
			for i < n && isJSONSpace(b[i]) {
				i++
			}
			if i != n {
				return nil, false
			}
			if heapBuf != nil {
				return heapBuf, true
			}
			out := make([]int32, stackLen)
			copy(out, stackBuf[:stackLen])
			return out, true
		}
		return nil, false
	}
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

// parseFastInt32 parses a clean JSON base-10 int32 token without reflection.
func parseFastInt32(b []byte) (int32, bool) {
	n := len(b)
	i := 0
	for i < n && isJSONSpace(b[i]) {
		i++
	}
	if i >= n {
		return 0, false
	}
	neg := false
	if b[i] == '-' {
		neg = true
		i++
		if i >= n {
			return 0, false
		}
	}
	if b[i] < '0' || b[i] > '9' {
		return 0, false
	}
	var v int64
	digits := 0
	for i < n && b[i] >= '0' && b[i] <= '9' {
		v = v*10 + int64(b[i]-'0')
		digits++
		if digits > 10 {
			return 0, false
		}
		i++
	}
	for i < n && isJSONSpace(b[i]) {
		i++
	}
	if i != n {
		return 0, false
	}
	if neg {
		v = -v
	}
	if v < math.MinInt32 || v > math.MaxInt32 {
		return 0, false
	}
	return int32(v), true
}

func isJSONEmptyObject(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) < 2 || trimmed[0] != '{' || trimmed[len(trimmed)-1] != '}' {
		return false
	}
	return len(bytes.TrimSpace(trimmed[1:len(trimmed)-1])) == 0
}

func isJSONEmptyString(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 2 && trimmed[0] == '"' && trimmed[1] == '"'
}

func decodeTolerantInt32(val json.RawMessage, dst *int32) error {
	if v, ok := parseFastInt32(val); ok {
		*dst = v
		return nil
	}
	if isJSONNull(val) || isJSONEmptyObject(val) || isJSONEmptyString(val) {
		return nil
	}
	if err := json.Unmarshal(val, dst); err == nil {
		return nil
	}
	var f float64
	if err := json.Unmarshal(val, &f); err == nil {
		if !math.IsNaN(f) && !math.IsInf(f, 0) && math.Trunc(f) == f && f >= math.MinInt32 && f <= math.MaxInt32 {
			*dst = int32(f)
			return nil
		}
		return fmt.Errorf("non-integral float for int32 field: %s", string(bytes.TrimSpace(val)))
	}
	return fmt.Errorf("invalid int32 field value: %s", string(bytes.TrimSpace(val)))
}
