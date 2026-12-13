package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

var secret = []byte(strings.Repeat("s", 32))

func TestIssueAndVerify(t *testing.T) {
	tok := NewTokens(secret, time.Hour)
	id := uuid.New()
	s, exp, err := tok.Issue(id)
	if err != nil {
		t.Fatal(err)
	}
	if time.Until(exp) <= 0 {
		t.Errorf("expiry %v is not in the future", exp)
	}
	got, err := tok.Verify(s)
	if err != nil {
		t.Fatal(err)
	}
	if got != id {
		t.Errorf("got %s, want %s", got, id)
	}
}

func TestVerifyRejects(t *testing.T) {
	tok := NewTokens(secret, time.Hour)
	valid, _, _ := tok.Issue(uuid.New())

	expired := NewTokens(secret, time.Hour)
	expired.now = func() time.Time { return time.Now().Add(-2 * time.Hour) }
	old, _, _ := expired.Issue(uuid.New())

	other, _, _ := NewTokens([]byte(strings.Repeat("o", 32)), time.Hour).Issue(uuid.New())

	none, _ := jwt.NewWithClaims(jwt.SigningMethodNone, jwt.RegisteredClaims{
		Issuer: issuer, Subject: uuid.NewString(),
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
	}).SignedString(jwt.UnsafeAllowNoneSignatureType)

	noExp, _ := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Issuer: issuer, Subject: uuid.NewString(),
	}).SignedString(secret)

	cases := map[string]string{
		"expired":      old,
		"wrong secret": other,
		"alg none":     none,
		"no expiry":    noExp,
		"tampered":     valid[:len(valid)-2] + "xx",
		"not a token":  "hello",
	}
	for name, s := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := tok.Verify(s); !errors.Is(err, ErrInvalidToken) {
				t.Errorf("got %v, want ErrInvalidToken", err)
			}
		})
	}
}
