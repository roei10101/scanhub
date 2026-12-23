package store_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/roei10101/scanhub/internal/store"
	"github.com/roei10101/scanhub/internal/testdb"
)

func TestCreateUserRejectsDuplicateEmailIgnoringCase(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()

	if _, err := s.CreateUser(ctx, "dana@example.com", "hash"); err != nil {
		t.Fatal(err)
	}
	_, err := s.CreateUser(ctx, "Dana@Example.com", "hash")
	if !errors.Is(err, store.ErrEmailTaken) {
		t.Fatalf("got %v, want ErrEmailTaken", err)
	}
}

func TestUserByEmail(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()

	created, err := s.CreateUser(ctx, "dana@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.UserByEmail(ctx, "DANA@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != created.ID {
		t.Errorf("got user %s, want %s", got.ID, created.ID)
	}
	if _, err := s.UserByEmail(ctx, "nobody@example.com"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("got %v, want ErrNotFound", err)
	}
}

func TestUserByID(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()

	created, err := s.CreateUser(ctx, "dana@example.com", "hash")
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.UserByID(ctx, created.ID)
	if err != nil || got.Email != "dana@example.com" || got.PasswordHash != "hash" {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := s.UserByID(ctx, uuid.New()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("unknown ID: got %v, want ErrNotFound", err)
	}
}

func TestChangePasswordRevokesEveryLogin(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)
	userID := newUserWithToken(t, s, "laptop")
	if err := s.CreateRefreshToken(ctx, userID, uuid.New(), []byte("phone"), exp); err != nil {
		t.Fatal(err)
	}
	other := newUserWithToken(t, s, "other")

	if err := s.ChangePassword(ctx, userID, "hash", "new-hash"); err != nil {
		t.Fatal(err)
	}
	if u, err := s.UserByID(ctx, userID); err != nil || u.PasswordHash != "new-hash" {
		t.Errorf("hash %q, %v", u.PasswordHash, err)
	}
	for _, tok := range []string{"laptop", "phone"} {
		if _, err := s.RotateRefreshToken(ctx, []byte(tok), []byte(tok+"2"), exp); !errors.Is(err, store.ErrRefreshReused) {
			t.Errorf("%s: got %v, want ErrRefreshReused", tok, err)
		}
	}
	if got, err := s.RotateRefreshToken(ctx, []byte("other"), []byte("other2"), exp); err != nil || got != other {
		t.Errorf("another user was logged out: %s, %v", got, err)
	}
}

func TestChangePasswordNeedsTheCurrentHash(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	userID := newUserWithToken(t, s, "a")

	if err := s.ChangePassword(ctx, userID, "stale", "new-hash"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("got %v, want ErrNotFound", err)
	}
	if u, err := s.UserByID(ctx, userID); err != nil || u.PasswordHash != "hash" {
		t.Errorf("hash %q, %v; want it unchanged", u.PasswordHash, err)
	}
	if _, err := s.RotateRefreshToken(ctx, []byte("a"), []byte("b"), time.Now().Add(time.Hour)); err != nil {
		t.Errorf("tokens were revoked by a refused change: %v", err)
	}
}

// A refresh racing with a password change must not leave a working token
// behind, and the two transactions must not deadlock.
func TestChangePasswordRacingRefresh(t *testing.T) {
	s := store.New(testdb.New(t))
	ctx := context.Background()
	exp := time.Now().Add(time.Hour)

	for i := range 50 {
		first, second := fmt.Sprintf("r%d", i), fmt.Sprintf("r%d-next", i)
		userID := newUserWithToken(t, s, first)

		rotated := make(chan error, 1)
		go func() {
			_, err := s.RotateRefreshToken(ctx, []byte(first), []byte(second), exp)
			rotated <- err
		}()
		if err := s.ChangePassword(ctx, userID, "hash", "new-hash"); err != nil {
			t.Fatalf("round %d: change: %v", i, err)
		}
		if err := <-rotated; err != nil && !errors.Is(err, store.ErrRefreshReused) {
			t.Fatalf("round %d: refresh: %v", i, err)
		}
		if _, err := s.RotateRefreshToken(ctx, []byte(second), []byte(second+"2"), exp); err == nil {
			t.Fatalf("round %d: a token issued during the change still works", i)
		}
	}
}
