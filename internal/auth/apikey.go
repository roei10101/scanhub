package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
)

const (
	// apiKeyPrefix tells API keys from access tokens and gives secret
	// scanners something to match. A JWT cannot start with it: its first
	// character is always "e", from the opening brace of the header.
	apiKeyPrefix = "shk_"
	// apiKeyBytes is the entropy of an API key: 256 bits.
	apiKeyBytes = 32
	// apiKeyHintLen is how much of the random part a hint shows. Four
	// characters tell a user's keys apart and leave 232 bits unknown.
	apiKeyHintLen = 4
)

// APIKey is a new API key. Only Hash and Hint are meant to be stored.
type APIKey struct {
	Secret string // what the client sends; shown to the user once
	Hash   []byte
	Hint   string // the start of the secret, to recognize a key by
}

// NewAPIKey returns a random API key.
func NewAPIKey() APIKey {
	b := make([]byte, apiKeyBytes)
	_, _ = rand.Read(b) // crypto/rand.Read never returns an error
	secret := apiKeyPrefix + base64.RawURLEncoding.EncodeToString(b)
	return APIKey{
		Secret: secret,
		Hash:   HashAPIKey(secret),
		Hint:   secret[:len(apiKeyPrefix)+apiKeyHintLen],
	}
}

// IsAPIKey reports whether a bearer token has the form of an API key. It
// says nothing about whether the key is valid.
func IsAPIKey(token string) bool {
	return strings.HasPrefix(token, apiKeyPrefix)
}

// HashAPIKey returns the stored form of an API key. As with refresh
// tokens, the entropy of the key makes a plain SHA-256 enough.
func HashAPIKey(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
