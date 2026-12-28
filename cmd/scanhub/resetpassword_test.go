package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/roei10101/scanhub/internal/auth"
	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

func init() { auth.BcryptCost = bcrypt.MinCost }

func TestSetTemporaryPassword(t *testing.T) {
	st := store.New(testdb.New(t))
	ctx := context.Background()
	oldHash, err := auth.HashPassword("forgotten password")
	if err != nil {
		t.Fatal(err)
	}
	u, err := st.CreateUser(ctx, "dana@example.com", oldHash)
	if err != nil {
		t.Fatal(err)
	}
	exp := time.Now().Add(time.Hour)
	if err := st.CreateRefreshToken(ctx, u.ID, uuid.New(), []byte("laptop"), exp); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	if err := setTemporaryPassword(ctx, st, "Dana@Example.com", &out); err != nil {
		t.Fatal(err)
	}

	u, err = st.UserByEmail(ctx, "dana@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := auth.CheckPassword(u.PasswordHash, strings.TrimSuffix(out.String(), "\n")); err != nil {
		t.Errorf("the printed password does not log in: %v", err)
	}
	if err := auth.CheckPassword(u.PasswordHash, "forgotten password"); !errors.Is(err, auth.ErrBadCredentials) {
		t.Errorf("old password: got %v, want ErrBadCredentials", err)
	}
	if _, err := st.RotateRefreshToken(ctx, []byte("laptop"), []byte("next"), exp); err == nil {
		t.Error("a login from before the reset can still be extended")
	}
}

func TestSetTemporaryPasswordNamesUnknownAccount(t *testing.T) {
	st := store.New(testdb.New(t))
	var out bytes.Buffer
	err := setTemporaryPassword(context.Background(), st, "nobody@example.com", &out)
	if err == nil || !strings.Contains(err.Error(), "nobody@example.com") {
		t.Errorf("got %v, want an error naming the email", err)
	}
	if out.Len() != 0 {
		t.Errorf("printed %q for an unknown account", out.String())
	}
}
