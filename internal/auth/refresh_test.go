package auth

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestNewRefreshToken(t *testing.T) {
	a, hashA := NewRefreshToken()
	b, _ := NewRefreshToken()
	if a == b {
		t.Fatal("two refresh tokens are equal")
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != refreshTokenBytes {
		t.Fatalf("token %q: %d bytes, %v", a, len(raw), err)
	}
	if !bytes.Equal(hashA, HashRefreshToken(a)) {
		t.Error("the returned hash does not match HashRefreshToken")
	}
	if bytes.Contains(hashA, []byte(a)) {
		t.Error("the hash contains the token")
	}
}
