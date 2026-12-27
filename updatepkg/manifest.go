package updatepkg

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	SchemaVersion = 1
	EncodingRaw   = "raw"
	EncodingGzip  = "gzip"

	// MaxManifestEnvelopeBytes bounds latest.json downloads against memory DoS.
	MaxManifestEnvelopeBytes = 16 << 20
	// MaxSingleArtifactBytes bounds any single incremental artifact (exe/asset).
	MaxSingleArtifactBytes = 256 << 20
)

var (
	hex64Re           = regexp.MustCompile(`^[0-9a-f]{64}$`)
	blobNameRe        = regexp.MustCompile(`^([0-9a-f]{64})(\.gz)?$`)
	cdnDataRelRe      = regexp.MustCompile(`^cdn/go\.OtakuGames\.ArteryGear\.bilibili/files/ag_game/Data/[0-9a-f]{32}$`)
	cdnResourcesRelRe = regexp.MustCompile(`^cdn/go\.OtakuGames\.ArteryGear\.bilibili/files/ag_game/Resources/[A-Za-z0-9._-]+$`)
	cdnSharedRelRe    = regexp.MustCompile(`^cdn/go\.OtakuGames\.ArteryGear\.bilibili/files/UnityCache/Shared/(?:__info|[A-Za-z0-9._-]+_\d+/[A-Za-z0-9._-]+/(?:__data|__info))$`)
	configFileRe      = regexp.MustCompile(`^data/config/[A-Za-z0-9._-]+\.(?:json|lua)$`)
)

// SignedEnvelope is the atomic latest.json file published by the update server.
// Ed25519 signs the exact decoded bytes of PayloadB64 to avoid JSON canonicalization drift.
type SignedEnvelope struct {
	SchemaVersion int    `json:"schema_version"`
	KeyID         string `json:"key_id"`
	PayloadB64    string `json:"payload_b64"`
	SignatureB64  string `json:"signature_b64"`
}

// ExeArtifact describes the signed Windows desktop console executable.
type ExeArtifact struct {
	Filename   string `json:"filename"`
	RawSHA256  string `json:"raw_sha256"`
	RawSize    int64  `json:"raw_size"`
	BlobSHA256 string `json:"blob_sha256"`
	BlobSize   int64  `json:"blob_size"`
	Encoding   string `json:"encoding"` // "gzip" or "raw"
}

// AndroidLibArtifact describes one signed Android JNI shared library (libagfserver.so) for an ABI.
type AndroidLibArtifact struct {
	Filename   string `json:"filename"`
	RawSHA256  string `json:"raw_sha256"`
	RawSize    int64  `json:"raw_size"`
	BlobSHA256 string `json:"blob_sha256"`
	BlobSize   int64  `json:"blob_size"`
	Encoding   string `json:"encoding"` // "gzip" or "raw"
}

// FileArtifact describes one incremental asset file (config JSON/Lua, GM icons.zip, or CDN hotfix).
type FileArtifact struct {
	Path       string `json:"path"`
	RawSHA256  string `json:"raw_sha256"`
	RawSize    int64  `json:"raw_size"`
	BlobSHA256 string `json:"blob_sha256"`
	BlobSize   int64  `json:"blob_size"`
	Encoding   string `json:"encoding"` // "gzip" or "raw"
}

// UpdateManifest is the signed payload inside SignedEnvelope.PayloadB64.
type UpdateManifest struct {
	SchemaVersion          int                           `json:"schema_version"`
	Version                string                        `json:"version"`
	CDNVersion             string                        `json:"cdn_version,omitempty"`
	BuildCommit            string                        `json:"build_commit,omitempty"`
	ReleasedAt             string                        `json:"released_at,omitempty"`
	Notes                  string                        `json:"notes,omitempty"`
	DesktopExe             *ExeArtifact                  `json:"desktop_exe,omitempty"`
	AndroidLibs            map[string]AndroidLibArtifact `json:"android_libs,omitempty"`
	MinAndroidShellVersion int                           `json:"min_android_shell_version,omitempty"`
	AndroidShellNotice     string                        `json:"android_shell_notice,omitempty"`
	Files                  []FileArtifact                `json:"files"`
}

// ValidateBlobName validates a content-addressed blob filename (<64-hex>[.gz]).
func ValidateBlobName(name string) (shaHex string, isGzip bool, ok bool) {
	m := blobNameRe.FindStringSubmatch(name)
	if m == nil {
		return "", false, false
	}
	return m[1], m[2] == ".gz", true
}

// BlobFilename returns the server blob filename for an artifact.
func BlobFilename(blobSHA256, encoding string) (string, error) {
	sha := strings.ToLower(strings.TrimSpace(blobSHA256))
	if !hex64Re.MatchString(sha) {
		return "", fmt.Errorf("invalid blob sha256: %q", blobSHA256)
	}
	switch encoding {
	case "", EncodingRaw:
		return sha, nil
	case EncodingGzip:
		return sha + ".gz", nil
	default:
		return "", fmt.Errorf("unsupported blob encoding: %q", encoding)
	}
}

// ValidateTargetRelPath enforces a strict hardcoded allowlist of updateable relative paths.
// Saves, passwords, env files, logs, backups, and arbitrary paths are always rejected even
// inside a valid signed manifest (defense in depth).
func ValidateTargetRelPath(rel string) error {
	if rel == "" {
		return errors.New("empty target path")
	}
	if strings.ContainsAny(rel, "\\\x00") {
		return fmt.Errorf("illegal character in target path: %q", rel)
	}
	if strings.HasPrefix(rel, "/") || strings.Contains(rel, ":") {
		return fmt.Errorf("absolute or drive-qualified target path rejected: %q", rel)
	}
	cleaned := path.Clean(rel)
	if cleaned != rel || cleaned == "." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return fmt.Errorf("non-canonical target path rejected: %q", rel)
	}

	low := strings.ToLower(rel)
	forbiddenSubstrings := []string{
		".db",
		"agf_save",
		"password.json",
		"operations.json",
		"audit.jsonl",
		"server.env",
		"rta_frp.env",
		".agfnew_",
		"backups/",
		"logs/",
		".git",
	}
	for _, bad := range forbiddenSubstrings {
		if strings.Contains(low, bad) {
			return fmt.Errorf("forbidden protected path rejected: %q", rel)
		}
	}

	if configFileRe.MatchString(rel) {
		return nil
	}
	if rel == "data/gm/icons.zip" {
		return nil
	}
	if rel == "cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/version" ||
		rel == "cdn/go.OtakuGames.ArteryGear.bilibili/files/ag_game/files" {
		return nil
	}
	if cdnDataRelRe.MatchString(rel) || cdnSharedRelRe.MatchString(rel) {
		return nil
	}
	if cdnResourcesRelRe.MatchString(rel) && !strings.Contains(path.Base(rel), "..") {
		return nil
	}
	return fmt.Errorf("target path outside strict update allowlist: %q", rel)
}

// ValidateManifest validates schema, hashes, sizes, encodings, and target path allowlists.
func ValidateManifest(m *UpdateManifest) error {
	if m == nil {
		return errors.New("nil update manifest")
	}
	if m.SchemaVersion != SchemaVersion {
		return fmt.Errorf("unsupported manifest schema_version=%d (want %d)", m.SchemaVersion, SchemaVersion)
	}
	if strings.TrimSpace(m.Version) == "" {
		return errors.New("manifest missing version")
	}
	if m.DesktopExe != nil {
		if err := validateArtifactMeta("desktop_exe", m.DesktopExe.RawSHA256, m.DesktopExe.RawSize, m.DesktopExe.BlobSHA256, m.DesktopExe.BlobSize, m.DesktopExe.Encoding); err != nil {
			return err
		}
		if m.DesktopExe.Filename != "" {
			if strings.ContainsAny(m.DesktopExe.Filename, `/\:`+"\x00") || !strings.HasSuffix(strings.ToLower(m.DesktopExe.Filename), ".exe") {
				return fmt.Errorf("invalid desktop_exe filename: %q", m.DesktopExe.Filename)
			}
		}
	}
	if m.MinAndroidShellVersion < 0 {
		return fmt.Errorf("invalid min_android_shell_version: %d", m.MinAndroidShellVersion)
	}
	for abi, lib := range m.AndroidLibs {
		if abi != "arm64-v8a" && abi != "armeabi-v7a" {
			return fmt.Errorf("unsupported android_libs ABI: %q", abi)
		}
		if err := validateArtifactMeta("android_libs."+abi, lib.RawSHA256, lib.RawSize, lib.BlobSHA256, lib.BlobSize, lib.Encoding); err != nil {
			return err
		}
		if lib.Filename != "" {
			if strings.ContainsAny(lib.Filename, `/\:`+"\x00") || lib.Filename != "libagfserver.so" {
				return fmt.Errorf("invalid android_libs.%s filename: %q", abi, lib.Filename)
			}
		}
	}
	seen := make(map[string]struct{}, len(m.Files))
	for i := range m.Files {
		f := m.Files[i]
		if err := ValidateTargetRelPath(f.Path); err != nil {
			return fmt.Errorf("manifest files[%d]: %w", i, err)
		}
		if _, dup := seen[f.Path]; dup {
			return fmt.Errorf("manifest duplicate file path: %q", f.Path)
		}
		seen[f.Path] = struct{}{}
		if err := validateArtifactMeta(f.Path, f.RawSHA256, f.RawSize, f.BlobSHA256, f.BlobSize, f.Encoding); err != nil {
			return err
		}
	}
	return nil
}

func validateArtifactMeta(label, rawSHA string, rawSize int64, blobSHA string, blobSize int64, encoding string) error {
	if !hex64Re.MatchString(strings.ToLower(strings.TrimSpace(rawSHA))) {
		return fmt.Errorf("%s: invalid raw_sha256 %q", label, rawSHA)
	}
	if !hex64Re.MatchString(strings.ToLower(strings.TrimSpace(blobSHA))) {
		return fmt.Errorf("%s: invalid blob_sha256 %q", label, blobSHA)
	}
	if rawSize < 0 || rawSize > MaxSingleArtifactBytes {
		return fmt.Errorf("%s: invalid raw_size %d", label, rawSize)
	}
	if blobSize <= 0 || blobSize > MaxSingleArtifactBytes {
		return fmt.Errorf("%s: invalid blob_size %d", label, blobSize)
	}
	if encoding != EncodingRaw && encoding != EncodingGzip {
		return fmt.Errorf("%s: invalid encoding %q", label, encoding)
	}
	if encoding == EncodingRaw && (rawSize != blobSize || !strings.EqualFold(rawSHA, blobSHA)) {
		return fmt.Errorf("%s: raw encoding mismatch between raw and blob digest/size", label)
	}
	return nil
}

// SignManifest serializes and signs an UpdateManifest into a SignedEnvelope.
func SignManifest(m *UpdateManifest, keyID string, priv ed25519.PrivateKey) (*SignedEnvelope, error) {
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("invalid ed25519 private key length %d", len(priv))
	}
	if err := ValidateManifest(m); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	sig := ed25519.Sign(priv, payload)
	return &SignedEnvelope{
		SchemaVersion: SchemaVersion,
		KeyID:         strings.TrimSpace(keyID),
		PayloadB64:    base64.StdEncoding.EncodeToString(payload),
		SignatureB64:  base64.StdEncoding.EncodeToString(sig),
	}, nil
}

// VerifyEnvelope verifies the Ed25519 signature over raw envelope bytes and validates the manifest.
func VerifyEnvelope(envelopeJSON []byte, pub ed25519.PublicKey, expectedKeyID string) (*UpdateManifest, error) {
	if len(pub) != ed25519.PublicKeySize {
		return nil, fmt.Errorf("invalid ed25519 public key length %d", len(pub))
	}
	if len(envelopeJSON) == 0 || len(envelopeJSON) > MaxManifestEnvelopeBytes {
		return nil, fmt.Errorf("invalid envelope size %d", len(envelopeJSON))
	}
	var env SignedEnvelope
	if err := json.Unmarshal(envelopeJSON, &env); err != nil {
		return nil, fmt.Errorf("decode update envelope: %w", err)
	}
	if env.SchemaVersion != SchemaVersion {
		return nil, fmt.Errorf("unsupported envelope schema_version=%d", env.SchemaVersion)
	}
	if expectedKeyID != "" && env.KeyID != expectedKeyID {
		return nil, fmt.Errorf("unexpected update signing key_id=%q (want %q)", env.KeyID, expectedKeyID)
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.PayloadB64))
	if err != nil {
		return nil, fmt.Errorf("decode payload_b64: %w", err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.SignatureB64))
	if err != nil {
		return nil, fmt.Errorf("decode signature_b64: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return nil, fmt.Errorf("invalid ed25519 signature length %d", len(sig))
	}
	if !ed25519.Verify(pub, payload, sig) {
		return nil, errors.New("Ed25519 签名校验失败：更新清单可能被篡改或密钥不匹配")
	}

	var manifest UpdateManifest
	if err := json.Unmarshal(payload, &manifest); err != nil {
		return nil, fmt.Errorf("decode signed manifest payload: %w", err)
	}
	if err := ValidateManifest(&manifest); err != nil {
		return nil, err
	}
	return &manifest, nil
}

// ResolveCDNBaseDir returns the base directory containing "cdn/".
// In player installs this is workDir itself (<workDir>/cdn).
// In dev workspaces where workDir is <repo>/server and cdn lives at <repo>/cdn,
// it resolves to the parent directory automatically.
func ResolveCDNBaseDir(workDir string) string {
	wd := filepath.Clean(workDir)
	localCDN := filepath.Join(wd, "cdn")
	if fi, err := os.Stat(localCDN); err == nil && fi.IsDir() {
		return wd
	}
	parent := filepath.Dir(wd)
	if parent != wd {
		parentCDN := filepath.Join(parent, "cdn", "go.OtakuGames.ArteryGear.bilibili")
		if fi, err := os.Stat(parentCDN); err == nil && fi.IsDir() {
			return parent
		}
	}
	return wd
}

// ResolveTargetPath maps a validated manifest relative path to an absolute host path.
func ResolveTargetPath(workDir, rel string) (string, error) {
	return ResolveTargetPathWithCDN(workDir, "", rel)
}

// ResolveTargetPathWithCDN maps a validated manifest relative path to an absolute host path.
// When cdnRootDir is non-empty (e.g. Android's "<serverRoot>/cdn_stub"), paths prefixed with
// "cdn/" are mapped under cdnRootDir while preserving the strict ValidateTargetRelPath allowlist
// and directory containment checks.
func ResolveTargetPathWithCDN(workDir, cdnRootDir, rel string) (string, error) {
	if err := ValidateTargetRelPath(rel); err != nil {
		return "", err
	}
	if strings.TrimSpace(workDir) == "" {
		return "", errors.New("empty workDir")
	}
	base := filepath.Clean(workDir)
	mappedRel := rel
	if strings.HasPrefix(rel, "cdn/") {
		if strings.TrimSpace(cdnRootDir) != "" {
			base = filepath.Clean(cdnRootDir)
			mappedRel = strings.TrimPrefix(rel, "cdn/")
		} else {
			base = ResolveCDNBaseDir(base)
		}
	}
	full := filepath.Join(base, filepath.FromSlash(mappedRel))
	// Containment check against base directory.
	relBack, err := filepath.Rel(base, full)
	if err != nil || strings.HasPrefix(relBack, "..") {
		return "", fmt.Errorf("resolved path escapes base dir: %q", rel)
	}
	return full, nil
}

// HashFileSHA256 computes the lowercase hex SHA256 digest and byte size of a file.
func HashFileSHA256(filePath string) (string, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}
