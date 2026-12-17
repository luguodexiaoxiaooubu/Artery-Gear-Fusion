package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

type keyFile struct {
	KeyID        string `json:"key_id"`
	Algorithm    string `json:"algorithm"`
	PublicKeyHex string `json:"public_key_hex"`
	SeedHex      string `json:"seed_hex"`
}

type signedEnvelope struct {
	SchemaVersion int    `json:"schema_version"`
	KeyID         string `json:"key_id"`
	PayloadB64    string `json:"payload_b64"`
	SignatureB64  string `json:"signature_b64"`
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: update_signer <keygen|sign|verify|pubkey> [flags]")
		os.Exit(2)
	}
	sub := os.Args[1]
	switch sub {
	case "keygen":
		cmdKeygen(os.Args[2:])
	case "pubkey":
		cmdPubkey(os.Args[2:])
	case "sign":
		cmdSign(os.Args[2:])
	case "verify":
		cmdVerify(os.Args[2:])
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand %q\n", sub)
		os.Exit(2)
	}
}

func cmdKeygen(args []string) {
	fs := flag.NewFlagSet("keygen", flag.ExitOnError)
	outPath := fs.String("out", "", "path to write private key JSON")
	keyID := fs.String("key-id", "agf-update-2026-ed25519-v1", "key identifier")
	force := fs.Bool("force", false, "overwrite existing key file")
	_ = fs.Parse(args)

	if strings.TrimSpace(*outPath) == "" {
		fatalf("missing -out")
	}
	if !*force {
		if _, err := os.Stat(*outPath); err == nil {
			fatalf("key file already exists (pass -force to overwrite): %s", *outPath)
		}
	}
	seed := make([]byte, ed25519.SeedSize)
	if _, err := rand.Read(seed); err != nil {
		fatalf("generate random seed: %v", err)
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	kf := keyFile{
		KeyID:        strings.TrimSpace(*keyID),
		Algorithm:    "Ed25519",
		PublicKeyHex: hex.EncodeToString(pub),
		SeedHex:      hex.EncodeToString(seed),
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o700); err != nil {
		fatalf("mkdir: %v", err)
	}
	raw, err := json.MarshalIndent(kf, "", "  ")
	if err != nil {
		fatalf("marshal key: %v", err)
	}
	if err := os.WriteFile(*outPath, append(raw, '\n'), 0o600); err != nil {
		fatalf("write key: %v", err)
	}
	out := map[string]string{
		"key_id":         kf.KeyID,
		"public_key_hex": kf.PublicKeyHex,
		"key_path":       *outPath,
	}
	_ = json.NewEncoder(os.Stdout).Encode(out)
}

func loadKeyFile(path string) (keyFile, ed25519.PrivateKey, ed25519.PublicKey) {
	raw, err := os.ReadFile(path)
	if err != nil {
		fatalf("read key file: %v", err)
	}
	var kf keyFile
	if err := json.Unmarshal(raw, &kf); err != nil {
		fatalf("parse key file: %v", err)
	}
	seed, err := hex.DecodeString(strings.TrimSpace(kf.SeedHex))
	if err != nil || len(seed) != ed25519.SeedSize {
		fatalf("invalid seed_hex in key file")
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)
	if kf.PublicKeyHex != "" && !strings.EqualFold(kf.PublicKeyHex, hex.EncodeToString(pub)) {
		fatalf("public_key_hex does not match seed_hex")
	}
	kf.PublicKeyHex = hex.EncodeToString(pub)
	return kf, priv, pub
}

func cmdPubkey(args []string) {
	fs := flag.NewFlagSet("pubkey", flag.ExitOnError)
	keyPath := fs.String("key", "", "private key JSON path")
	_ = fs.Parse(args)
	if strings.TrimSpace(*keyPath) == "" {
		fatalf("missing -key")
	}
	kf, _, _ := loadKeyFile(*keyPath)
	_ = json.NewEncoder(os.Stdout).Encode(map[string]string{
		"key_id":         kf.KeyID,
		"public_key_hex": kf.PublicKeyHex,
	})
}

func cmdSign(args []string) {
	fs := flag.NewFlagSet("sign", flag.ExitOnError)
	keyPath := fs.String("key", "", "private key JSON path")
	inPath := fs.String("in", "", "input manifest payload JSON path")
	outPath := fs.String("out", "", "output signed envelope JSON path")
	_ = fs.Parse(args)

	if *keyPath == "" || *inPath == "" || *outPath == "" {
		fatalf("sign requires -key, -in, and -out")
	}
	kf, priv, _ := loadKeyFile(*keyPath)
	payload, err := os.ReadFile(*inPath)
	if err != nil {
		fatalf("read payload: %v", err)
	}
	// Validate payload is valid JSON
	var check any
	if err := json.Unmarshal(payload, &check); err != nil {
		fatalf("input payload is not valid JSON: %v", err)
	}
	sig := ed25519.Sign(priv, payload)
	env := signedEnvelope{
		SchemaVersion: 1,
		KeyID:         kf.KeyID,
		PayloadB64:    base64.StdEncoding.EncodeToString(payload),
		SignatureB64:  base64.StdEncoding.EncodeToString(sig),
	}
	raw, err := json.MarshalIndent(env, "", "  ")
	if err != nil {
		fatalf("marshal envelope: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*outPath), 0o755); err != nil {
		fatalf("mkdir out: %v", err)
	}
	if err := os.WriteFile(*outPath, append(raw, '\n'), 0o644); err != nil {
		fatalf("write envelope: %v", err)
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"ok":             true,
		"key_id":         kf.KeyID,
		"public_key_hex": kf.PublicKeyHex,
		"payload_bytes":  len(payload),
		"out":            *outPath,
	})
}

func cmdVerify(args []string) {
	fs := flag.NewFlagSet("verify", flag.ExitOnError)
	pubHex := fs.String("pubkey", "", "public key hex (64 chars)")
	keyID := fs.String("key-id", "", "optional expected key_id")
	inPath := fs.String("in", "", "signed envelope JSON path")
	_ = fs.Parse(args)

	if *pubHex == "" || *inPath == "" {
		fatalf("verify requires -pubkey and -in")
	}
	pub, err := hex.DecodeString(strings.TrimSpace(*pubHex))
	if err != nil || len(pub) != ed25519.PublicKeySize {
		fatalf("invalid -pubkey hex")
	}
	raw, err := os.ReadFile(*inPath)
	if err != nil {
		fatalf("read envelope: %v", err)
	}
	var env signedEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		fatalf("parse envelope: %v", err)
	}
	if *keyID != "" && env.KeyID != *keyID {
		fatalf("key_id mismatch: got %q want %q", env.KeyID, *keyID)
	}
	payload, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.PayloadB64))
	if err != nil {
		fatalf("decode payload_b64: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(env.SignatureB64))
	if err != nil || len(sig) != ed25519.SignatureSize {
		fatalf("decode signature_b64 failed")
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), payload, sig) {
		fatalf("Ed25519 signature verification FAILED")
	}
	_ = json.NewEncoder(os.Stdout).Encode(map[string]any{
		"ok":            true,
		"key_id":        env.KeyID,
		"payload_bytes": len(payload),
	})
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "update_signer error: "+format+"\n", args...)
	os.Exit(1)
}
