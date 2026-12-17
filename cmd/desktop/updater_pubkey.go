package main

import (
	"crypto/ed25519"
	"encoding/hex"
	"strings"
)

const (
	// defaultUpdateFeedURL is empty in self-hosted open-source builds; configure via
	// AGF_UPDATE_URL or the desktop UI if you host your own signed update feed.
	defaultUpdateFeedURL = ""

	// defaultUpdateKeyID and defaultUpdatePubKeyHex can be overridden at build time
	// for custom signed incremental update feeds.
	defaultUpdateKeyID     = ""
	defaultUpdatePubKeyHex = ""
)

// desktopBuildVersion can be stamped at release build time via:
// -ldflags "-X main.desktopBuildVersion=v20261213_1630_cdn106067"
var desktopBuildVersion = "dev"

func defaultUpdatePublicKey() ed25519.PublicKey {
	raw, err := hex.DecodeString(strings.TrimSpace(defaultUpdatePubKeyHex))
	if err != nil || len(raw) != ed25519.PublicKeySize {
		return nil
	}
	return ed25519.PublicKey(raw)
}
