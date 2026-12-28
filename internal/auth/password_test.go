package auth

import (
	"errors"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func init() { BcryptCost = bcrypt.MinCost }

func TestHashAndCheckPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery")
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckPassword(h, "correct horse battery"); err != nil {
		t.Errorf("right password: %v", err)
	}
	if err := CheckPassword(h, "wrong horse battery"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("wrong password: got %v, want ErrBadCredentials", err)
	}
}

func TestHashPasswordEnforcesLength(t *testing.T) {
	for _, pw := range []string{"short", strings.Repeat("a", MaxPasswordLen+1)} {
		if _, err := HashPassword(pw); !errors.Is(err, ErrWeakPassword) {
			t.Errorf("len %d: got %v, want ErrWeakPassword", len(pw), err)
		}
	}
}

func TestNewTemporaryPasswordIsAccepted(t *testing.T) {
	a, b := NewTemporaryPassword(), NewTemporaryPassword()
	if a == b {
		t.Fatalf("got %q twice", a)
	}
	if _, err := HashPassword(a); err != nil {
		t.Errorf("%q: %v", a, err)
	}
}

func TestCheckPasswordAgainstNothing(t *testing.T) {
	if err := CheckPasswordAgainstNothing("anything at all"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("got %v", err)
	}
}
