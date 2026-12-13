// Package auth hashes passwords and issues and verifies access tokens.
package auth

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"
)

// Password length limits. bcrypt only looks at the first 72 bytes, so
// longer passwords are rejected instead of being silently truncated.
const (
	MinPasswordLen = 10
	MaxPasswordLen = 72
)

// ErrWeakPassword is returned for passwords outside the allowed length.
var ErrWeakPassword = fmt.Errorf("password must be %d to %d bytes", MinPasswordLen, MaxPasswordLen)

// ErrBadCredentials means the password does not match.
var ErrBadCredentials = errors.New("invalid email or password")

// bcryptCost is a variable so tests can lower it.
var bcryptCost = 12

// HashPassword validates and hashes a password.
func HashPassword(password string) (string, error) {
	if len(password) < MinPasswordLen || len(password) > MaxPasswordLen {
		return "", ErrWeakPassword
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(h), nil
}

// CheckPassword compares a password with a stored hash.
func CheckPassword(hash, password string) error {
	err := bcrypt.CompareHashAndPassword([]byte(hash), []byte(password))
	if errors.Is(err, bcrypt.ErrMismatchedHashAndPassword) {
		return ErrBadCredentials
	}
	return err
}

// dummyHash is compared against when a login names an unknown email, so
// that response time does not reveal which emails are registered.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("scanhub-timing-equalizer"), bcryptCost)

// CheckPasswordAgainstNothing burns the same time as CheckPassword and
// always returns ErrBadCredentials.
func CheckPasswordAgainstNothing(password string) error {
	_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
	return ErrBadCredentials
}
