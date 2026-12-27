//go:build android && cgo

package main

/*
#include <stdlib.h>

extern void *agf_jni_attach_current_thread(int *did_attach);
extern void agf_jni_detach_current_thread(int did_attach);
extern void agf_jni_emit_log_bytes(void *env_ptr, const char *data, int len);
extern void agf_jni_notify_stopped(int exit_code, const char *err_msg, int err_len);
extern void agf_jni_emit_update_progress_bytes(const char *data, int len);
*/
import "C"

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"time"
	"unsafe"

	"server/logging"
	"server/updatepkg"
)

type jniServerState struct {
	mu          sync.Mutex
	running     bool
	cancel      context.CancelFunc
	done        chan struct{}
	stagedEnv   map[string]string
	managedKeys map[string]struct{}
}

var jniState = &jniServerState{
	stagedEnv:   make(map[string]string),
	managedKeys: make(map[string]struct{}),
}

// jniLineWriter splits streaming Go log writes into lines and dispatches them via a single
// OS-thread-locked goroutine attached once to the Android JVM.
type jniLineWriter struct {
	mu     sync.Mutex
	buf    bytes.Buffer
	ch     chan string
	closed bool
	wg     sync.WaitGroup
}

func newJNILineWriter() *jniLineWriter {
	w := &jniLineWriter{
		ch: make(chan string, 512),
	}
	w.wg.Add(1)
	go w.dispatchLoop()
	return w
}

func (w *jniLineWriter) dispatchLoop() {
	defer w.wg.Done()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	var didAttach C.int
	envPtr := C.agf_jni_attach_current_thread(&didAttach)
	if envPtr == nil {
		// Drain channel without JNI calls if JVM is unavailable.
		for range w.ch {
		}
		return
	}
	defer C.agf_jni_detach_current_thread(didAttach)

	for line := range w.ch {
		if len(line) == 0 {
			continue
		}
		cstr := C.CString(line)
		C.agf_jni_emit_log_bytes(envPtr, cstr, C.int(len(line)))
		C.free(unsafe.Pointer(cstr))
	}
}

func (w *jniLineWriter) enqueueLocked(line string) {
	if w.closed {
		return
	}
	line = strings.TrimRight(line, "\r\n")
	if line == "" {
		return
	}
	select {
	case w.ch <- line:
	default:
		// Drop oldest line under UI backpressure so Go server logging never deadlocks.
		select {
		case <-w.ch:
		default:
		}
		select {
		case w.ch <- line:
		default:
		}
	}
}

func (w *jniLineWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return len(p), nil
	}
	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		idx := bytes.IndexByte(data, '\n')
		if idx < 0 {
			// Guard against arbitrarily long lines without newline.
			if w.buf.Len() > 8192 {
				w.enqueueLocked(w.buf.String())
				w.buf.Reset()
			}
			break
		}
		line := string(data[:idx])
		w.buf.Next(idx + 1)
		w.enqueueLocked(line)
	}
	return len(p), nil
}

func (w *jniLineWriter) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if w.buf.Len() > 0 {
		w.enqueueLocked(w.buf.String())
		w.buf.Reset()
	}
	w.closed = true
	close(w.ch)
	w.mu.Unlock()
	w.wg.Wait()
}

//export agfJniClearEnvStaging
func agfJniClearEnvStaging() {
	jniState.mu.Lock()
	defer jniState.mu.Unlock()
	jniState.stagedEnv = make(map[string]string)
}

//export agfJniStageEnvPair
func agfJniStageEnvPair(pair *C.char) {
	if pair == nil {
		return
	}
	s := C.GoString(pair)
	eq := strings.IndexByte(s, '=')
	if eq <= 0 {
		return
	}
	key := strings.TrimSpace(s[:eq])
	val := s[eq+1:]
	if key == "" {
		return
	}
	jniState.mu.Lock()
	defer jniState.mu.Unlock()
	jniState.stagedEnv[key] = val
}

func applyStagedEnvLocked() {
	// Unset any previously managed keys absent from the new launch configuration.
	for oldKey := range jniState.managedKeys {
		if _, exists := jniState.stagedEnv[oldKey]; !exists {
			_ = os.Unsetenv(oldKey)
		}
	}
	nextManaged := make(map[string]struct{}, len(jniState.stagedEnv))
	for k, v := range jniState.stagedEnv {
		if v == "" {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, v)
		}
		nextManaged[k] = struct{}{}
	}
	jniState.managedKeys = nextManaged
}

//export agfJniStartServer
func agfJniStartServer() C.int {
	jniState.mu.Lock()
	if jniState.running || jniState.done != nil {
		jniState.mu.Unlock()
		return -1
	}
	applyStagedEnvLocked()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	jniState.running = true
	jniState.cancel = cancel
	jniState.done = done
	jniState.mu.Unlock()

	logWriter := newJNILineWriter()

	go func() {
		var runErr error
		defer func() {
			if rec := recover(); rec != nil {
				runErr = &jniPanicError{val: rec}
			}
			logWriter.Close()

			exitCode := C.int(0)
			errMsg := ""
			if runErr != nil {
				exitCode = C.int(1)
				errMsg = runErr.Error()
			}
			var cErr *C.char
			if errMsg != "" {
				cErr = C.CString(errMsg)
			}
			// Clear running/cancel BEFORE notifying Java so agfJniIsRunning()==0 inside
			// onServerStopped, while keeping jniState.done non-nil until the callback returns
			// so concurrent nativeStart() cannot overlap and nativeStop() still waits on <-done.
			jniState.mu.Lock()
			jniState.running = false
			jniState.cancel = nil
			jniState.mu.Unlock()

			C.agf_jni_notify_stopped(exitCode, cErr, C.int(len(errMsg)))
			if cErr != nil {
				C.free(unsafe.Pointer(cErr))
			}

			jniState.mu.Lock()
			if jniState.done == done {
				jniState.done = nil
			}
			jniState.mu.Unlock()
			close(done)
		}()

		runErr = RunServer(ctx, RunOptions{
			ExtraLogOutput:        logWriter,
			DisableClientBridge:   true,
			FreezeStoreOnShutdown: false,
		})
	}()

	return 0
}

type jniPanicError struct {
	val any
}

func (e *jniPanicError) Error() string {
	return "panic in native server: " + panicToString(e.val)
}

func panicToString(v any) string {
	if err, ok := v.(error); ok {
		return err.Error()
	}
	if s, ok := v.(string); ok {
		return s
	}
	return "unknown panic"
}

//export agfJniStopServer
func agfJniStopServer(timeoutMs C.longlong) C.int {
	jniState.mu.Lock()
	cancel := jniState.cancel
	done := jniState.done
	jniState.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done == nil {
		return 1
	}
	waitDur := time.Duration(timeoutMs) * time.Millisecond
	if waitDur <= 0 {
		waitDur = 5 * time.Second
	}
	timer := time.NewTimer(waitDur)
	defer timer.Stop()
	select {
	case <-done:
		return 1
	case <-timer.C:
		return 0
	}
}

//export agfJniIsRunning
func agfJniIsRunning() C.int {
	jniState.mu.Lock()
	defer jniState.mu.Unlock()
	if jniState.running {
		return 1
	}
	return 0
}

//export agfJniTrimMemory
func agfJniTrimMemory() {
	runtime.GC()
	debug.FreeOSMemory()
}

//export agfJniGetVersion
func agfJniGetVersion() *C.char {
	return C.CString(logging.VersionSummary())
}

var jniUpdateMu sync.Mutex
var jniUpdateCancel context.CancelFunc

func beginJNIUpdateCtx() (context.Context, func()) {
	jniUpdateMu.Lock()
	if jniUpdateCancel != nil {
		jniUpdateCancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	jniUpdateCancel = cancel
	jniUpdateMu.Unlock()
	return ctx, func() {
		cancel()
		jniUpdateMu.Lock()
		jniUpdateCancel = nil
		jniUpdateMu.Unlock()
	}
}

func marshalJNICString(v any) *C.char {
	raw, err := json.Marshal(v)
	if err != nil {
		return C.CString(`{"ok":false,"error":"marshal json failed"}`)
	}
	return C.CString(string(raw))
}

//export agfJniCancelUpdate
func agfJniCancelUpdate() {
	jniUpdateMu.Lock()
	cancel := jniUpdateCancel
	jniUpdateMu.Unlock()
	if cancel != nil {
		cancel()
	}
}

//export agfJniCheckUpdate
func agfJniCheckUpdate(reqJson *C.char, reqLen C.int) *C.char {
	var req updatepkg.AndroidCheckRequest
	if reqJson != nil && reqLen > 0 {
		raw := C.GoBytes(unsafe.Pointer(reqJson), reqLen)
		if err := json.Unmarshal(raw, &req); err != nil {
			return marshalJNICString(&updatepkg.AndroidCheckResult{OK: false, Error: "解析检查更新请求失败: " + err.Error()})
		}
	}
	ctx, done := beginJNIUpdateCtx()
	defer done()
	res, _ := updatepkg.CheckAndroidUpdate(ctx, nil, req)
	return marshalJNICString(res)
}

//export agfJniStageUpdate
func agfJniStageUpdate(reqJson *C.char, reqLen C.int) *C.char {
	var req updatepkg.AndroidCheckRequest
	if reqJson != nil && reqLen > 0 {
		raw := C.GoBytes(unsafe.Pointer(reqJson), reqLen)
		if err := json.Unmarshal(raw, &req); err != nil {
			return marshalJNICString(&updatepkg.AndroidStageResult{OK: false, Error: "解析下载更新请求失败: " + err.Error()})
		}
	}
	ctx, done := beginJNIUpdateCtx()
	defer done()

	var lastEmit time.Time
	res, _ := updatepkg.StageAndroidUpdate(ctx, nil, req, func(p updatepkg.Progress) {
		now := time.Now()
		if p.Phase == "downloading" && !lastEmit.IsZero() && now.Sub(lastEmit) < 120*time.Millisecond && p.DoneFiles < p.TotalFiles {
			return
		}
		lastEmit = now
		raw, err := json.Marshal(p)
		if err != nil || len(raw) == 0 {
			return
		}
		cstr := C.CString(string(raw))
		C.agf_jni_emit_update_progress_bytes(cstr, C.int(len(raw)))
		C.free(unsafe.Pointer(cstr))
	})
	return marshalJNICString(res)
}

//export agfJniCommitUpdate
func agfJniCommitUpdate(reqJson *C.char, reqLen C.int) *C.char {
	var req updatepkg.AndroidCommitRequest
	if reqJson != nil && reqLen > 0 {
		raw := C.GoBytes(unsafe.Pointer(reqJson), reqLen)
		if err := json.Unmarshal(raw, &req); err != nil {
			return marshalJNICString(&updatepkg.AndroidCommitResult{OK: false, Error: "解析应用更新请求失败: " + err.Error()})
		}
	}
	res, _ := updatepkg.CommitStagedAndroidUpdate(req)
	return marshalJNICString(res)
}
