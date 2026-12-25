package auth

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestNewAPIKey(t *testing.T) {
	a, b := NewAPIKey(), NewAPIKey()
	if a.Secret == b.Secret {
		t.Fatal("two keys are equal")
	}
	if !IsAPIKey(a.Secret) {
		t.Errorf("IsAPIKey(%q) = false", a.Secret)
	}
	if !bytes.Equal(a.Hash, HashAPIKey(a.Secret)) {
		t.Error("Hash does not match HashAPIKey of the secret")
	}
	if !strings.HasPrefix(a.Secret, a.Hint) || len(a.Hint) != 8 {
		t.Errorf("hint %q is not the first 8 characters of the secret", a.Hint)
	}
}

func TestAccessTokenIsNotAnAPIKey(t *testing.T) {
	tok, _, err := NewTokens([]byte(strings.Repeat("k", 32)), time.Hour).Issue(uuid.New())
	if err != nil {
		t.Fatal(err)
	}
	if IsAPIKey(tok) {
		t.Errorf("access token %q taken for an API key", tok)
	}
}
