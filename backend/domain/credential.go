package domain

import (
	"crypto/sha256"
	"encoding/hex"
)

// CredentialFingerprint returns the lowercase SHA-256 hex digest of a non-empty
// API key, or "" for an empty key. Plaintext credentials are never persisted in
// runtime health state.
func CredentialFingerprint(apiKey string) string {
	if apiKey == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(sum[:])
}
