package gm

import (
	"bytes"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"unicode/utf8"
)

const (
	passwordRecordVersion        = 1
	passwordPBKDF2Iter           = 600_000
	passwordSaltBytes            = 16
	passwordDerivedBytes         = sha256.Size
	passwordRecordMaxBytes       = 4 << 10
	passwordVerifyMaxConcurrency = 4
)

var (
	errPasswordAlreadySet = errors.New("GM password is already set")
	errInvalidPassword    = errors.New("invalid GM password")
	derivePasswordFn      = derivePassword
)

type passwordRecord struct {
	Version    int    `json:"version"`
	Salt       string `json:"salt"`
	DerivedKey string `json:"derivedKey"`
}

type passwordStore struct {
	mu         sync.RWMutex
	path       string
	salt       []byte
	derivedKey []byte
	deriveSem  chan struct{}
}

func newPasswordStore(path string) (*passwordStore, error) {
	if path == "" {
		return nil, errors.New("GM credential path is required")
	}

	store := &passwordStore{
		path:      path,
		deriveSem: make(chan struct{}, passwordVerifyMaxConcurrency),
	}
	record, exists, err := readPasswordRecord(path)
	if err != nil {
		return nil, err
	}
	if !exists {
		return store, nil
	}

	store.salt = record.salt
	store.derivedKey = record.derivedKey
	return store, nil
}

func (s *passwordStore) needsSetup() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.needsSetupLocked()
}

func (s *passwordStore) needsSetupLocked() bool {
	return len(s.salt) == 0 || len(s.derivedKey) == 0
}

func (s *passwordStore) setup(password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if !s.needsSetupLocked() {
		return errPasswordAlreadySet
	}
	if !validPassword(password) {
		return fmt.Errorf("%w: use at least 8 Unicode characters and at most 256 UTF-8 bytes", errInvalidPassword)
	}

	salt := make([]byte, passwordSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return fmt.Errorf("generate GM password salt: %w", err)
	}
	derivedKey, err := derivePasswordFn(password, salt)
	if err != nil {
		return err
	}

	record := passwordRecord{
		Version:    passwordRecordVersion,
		Salt:       base64.StdEncoding.EncodeToString(salt),
		DerivedKey: base64.StdEncoding.EncodeToString(derivedKey),
	}
	data, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode GM password credential: %w", err)
	}
	data = append(data, '\n')

	if err := publishPasswordRecord(s.path, data); err != nil {
		if errors.Is(err, errPasswordAlreadySet) {
			s.reloadAfterContentionLocked()
		}
		return err
	}

	s.salt = salt
	s.derivedKey = derivedKey
	return nil
}

func (s *passwordStore) matches(password string) bool {
	if !validPassword(password) {
		return false
	}
	s.mu.RLock()
	if s.needsSetupLocked() {
		s.mu.RUnlock()
		return false
	}
	salt := append([]byte(nil), s.salt...)
	expected := append([]byte(nil), s.derivedKey...)
	sem := s.deriveSem
	s.mu.RUnlock()

	if sem != nil {
		sem <- struct{}{}
		defer func() { <-sem }()
	}

	actual, err := derivePasswordFn(password, salt)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// verify validates password under a bounded PBKDF2 concurrency semaphore.
// When all derivation slots are occupied, it fails fast with busy=true instead of queueing unbounded CPU work.
func (s *passwordStore) verify(password string) (matched bool, busy bool) {
	if !validPassword(password) {
		return false, false
	}
	s.mu.RLock()
	if s.needsSetupLocked() {
		s.mu.RUnlock()
		return false, false
	}
	salt := append([]byte(nil), s.salt...)
	expected := append([]byte(nil), s.derivedKey...)
	sem := s.deriveSem
	s.mu.RUnlock()

	if sem != nil {
		select {
		case sem <- struct{}{}:
			defer func() { <-sem }()
		default:
			return false, true
		}
	}

	actual, err := derivePasswordFn(password, salt)
	if err != nil {
		return false, false
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1, false
}

func (s *passwordStore) reloadAfterContentionLocked() {
	record, exists, err := readPasswordRecord(s.path)
	if err != nil || !exists {
		return
	}
	s.salt = record.salt
	s.derivedKey = record.derivedKey
}

func validPassword(password string) bool {
	if !utf8.ValidString(password) {
		return false
	}
	return utf8.RuneCountInString(password) >= 8 && len(password) <= 256
}

func derivePassword(password string, salt []byte) ([]byte, error) {
	derivedKey, err := pbkdf2.Key(
		sha256.New,
		password,
		salt,
		passwordPBKDF2Iter,
		passwordDerivedBytes,
	)
	if err != nil {
		return nil, fmt.Errorf("derive GM password: %w", err)
	}
	return derivedKey, nil
}

type decodedPasswordRecord struct {
	salt       []byte
	derivedKey []byte
}

func readPasswordRecord(path string) (decodedPasswordRecord, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return decodedPasswordRecord{}, false, nil
	}
	if err != nil {
		return decodedPasswordRecord{}, false, fmt.Errorf("read GM password credential: %w", err)
	}
	if len(data) == 0 || len(data) > passwordRecordMaxBytes {
		return decodedPasswordRecord{}, false, errors.New("GM password credential has an invalid size")
	}

	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var record passwordRecord
	if err := decoder.Decode(&record); err != nil {
		return decodedPasswordRecord{}, false, fmt.Errorf("decode GM password credential: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return decodedPasswordRecord{}, false, errors.New("GM password credential has trailing data")
		}
		return decodedPasswordRecord{}, false, fmt.Errorf("decode GM password credential trailing data: %w", err)
	}

	if record.Version != passwordRecordVersion {
		return decodedPasswordRecord{}, false, fmt.Errorf("unsupported GM password credential version %d", record.Version)
	}
	salt, err := base64.StdEncoding.DecodeString(record.Salt)
	if err != nil {
		return decodedPasswordRecord{}, false, fmt.Errorf("decode GM password salt: %w", err)
	}
	derivedKey, err := base64.StdEncoding.DecodeString(record.DerivedKey)
	if err != nil {
		return decodedPasswordRecord{}, false, fmt.Errorf("decode GM password derived key: %w", err)
	}
	if len(salt) != passwordSaltBytes || len(derivedKey) != passwordDerivedBytes {
		return decodedPasswordRecord{}, false, errors.New("GM password credential has invalid field lengths")
	}
	return decodedPasswordRecord{salt: salt, derivedKey: derivedKey}, true, nil
}

// linkPasswordFile 可在测试中替换，用于模拟 Android SELinux 禁用 os.Link(linkat) 的场景。
var linkPasswordFile = os.Link

func publishPasswordRecord(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create GM credential directory: %w", err)
	}

	temp, err := os.CreateTemp(dir, ".gm-password-*")
	if err != nil {
		return fmt.Errorf("create temporary GM password credential: %w", err)
	}
	tempPath := temp.Name()
	defer func() {
		_ = temp.Close()
		_ = os.Remove(tempPath)
	}()

	if err := temp.Chmod(0o600); err != nil {
		return fmt.Errorf("secure temporary GM password credential: %w", err)
	}
	written, err := temp.Write(data)
	if err != nil {
		return fmt.Errorf("write temporary GM password credential: %w", err)
	}
	if written != len(data) {
		return io.ErrShortWrite
	}
	if err := temp.Sync(); err != nil {
		return fmt.Errorf("sync temporary GM password credential: %w", err)
	}
	if err := temp.Close(); err != nil {
		return fmt.Errorf("close temporary GM password credential: %w", err)
	}

	if err := linkPasswordFile(tempPath, path); err != nil {
		if _, statErr := os.Lstat(path); statErr == nil {
			return errPasswordAlreadySet
		}
		// Android SELinux（untrusted_app）禁用硬链接 linkat，会返回 EACCES/EPERM；
		// 回退为 O_CREATE|O_EXCL 独占创建，仍保证并发安全与绝不覆盖已有密码。
		return publishPasswordRecordExclusive(path, data)
	}
	return nil
}

func publishPasswordRecordExclusive(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return errPasswordAlreadySet
		}
		return fmt.Errorf("publish GM password credential: %w", err)
	}
	cleanup := true
	defer func() {
		_ = f.Close()
		if cleanup {
			_ = os.Remove(path)
		}
	}()

	written, err := f.Write(data)
	if err != nil {
		return fmt.Errorf("write GM password credential: %w", err)
	}
	if written != len(data) {
		return io.ErrShortWrite
	}
	if err := f.Sync(); err != nil {
		return fmt.Errorf("sync GM password credential: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close GM password credential: %w", err)
	}
	cleanup = false
	return nil
}
